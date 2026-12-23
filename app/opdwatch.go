package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// opdwatch.go: the watcher of an operator, the level of the debugger that touches nothing.
//
// One per cluster, shared by every reader. It starts with the first and stops two minutes after
// the last. While it runs it holds the Kubernetes States watcher of the same cluster, whose
// journal says who changed what; it reads each operator pod's metrics every second and follows its
// log. What comes in goes to one goroutine, which keeps the book (opdwatchbook.go) and tells
// the subscribers.
//
// The metrics are read through the API server's pod proxy: it works for a cluster by kubeconfig as
// for one of a stack, and cannot reach the wrong cluster, as a dial to a pod's address can when two
// clusters of one stack use the same addresses. Where the proxy may not be used, DBCanvas dials the
// pod through the cluster's node, as it dials Delve, if this host reaches containers that way.

var (
	opdwIdleStop  = 2 * time.Minute
	opdwScrapeGap = time.Second
	opdwTick      = 250 * time.Millisecond
	opdwRetry     = 2 * time.Second
	opdwFind      = 2 * time.Second
	opdwTilesGap  = 5 * time.Second
)

const opdwLogTail = 4000 // lines of the log read when it starts: the passes of before

// opdwSources is where the watcher reads from and, when it cannot, why.
type opdwSources struct {
	Metrics    bool   `json:"metrics"`
	MetricsWhy string `json:"metricsWhy,omitempty"`
	Log        bool   `json:"log"`
	LogWhy     string `json:"logWhy,omitempty"`
	Pod        string `json:"pod"` // running | restarting | pending | missing | starting
	PodWhy     string `json:"podWhy,omitempty"`
	Changes    bool   `json:"changes"` // the cluster's changes are recorded
	ChangesWhy string `json:"changesWhy,omitempty"`
	Starting   bool   `json:"starting,omitempty"` // the first readings are not in yet
}

// opdwSummary is what goes with the passes; the value of the "passes" event.
type opdwSummary struct {
	Tiles       opdwTiles         `json:"tiles"`
	Errors      []*opdwErrorGroup `json:"errors"`
	Loops       []opdwLoop        `json:"loops"`
	Controllers []opdController   `json:"controllers"`
	Gone        []string          `json:"gone,omitempty"` // passes that a traced one took the place of
}

type opdwIn struct {
	pod    string
	scrape *opdwScrape
	lines  []opdwRawLine
	date   [3]int64 // the answer's Date, when it was asked, when it came; 0: none
	log    *string  // the log's state changed: "" follows, else why not
	metric *string  // the same of the metrics
}

type opdwRawLine struct {
	ns   int64
	text string
}

// opdwFollowed is one pod that is being read.
type opdwFollowed struct {
	opdwPod
	stop    context.CancelFunc
	folder  opdwFolder
	clock   opdwClock
	logWhy  string
	metWhy  string
	logOK   bool
	metOK   bool
	heardAt time.Time
}

type opdWatcher struct {
	a      *App
	id     string
	src    *k8sSource
	wt     *k8sWatcher
	cancel context.CancelFunc
	done   chan struct{}
	first  chan struct{} // closed when the first readings are in
	in     chan opdwIn
	wake   chan struct{}

	mu       sync.Mutex
	book     *opdwBook
	pods     map[string]*opdwFollowed
	found    []opdwPod
	foundAt  time.Time
	seq      int64
	seqT     int64
	subs     map[int]func(kind string, v any)
	nextSub  int
	lastRead time.Time
	ending   bool
	kubeWhy  string
	stopped  int64
	summary  string // as last sent
	queueSig string
}

var opdWatchers = struct {
	sync.Mutex
	m map[string]*opdWatcher
}{m: map[string]*opdWatcher{}}

// opdWatcherFor is the running watcher of a source, started when there is none. Asking counts as reading.
func (a *App) opdWatcherFor(src *k8sSource) (*opdWatcher, error) {
	if src == nil || src.target == nil {
		return nil, errors.New("only a running cluster can be watched")
	}
	for {
		opdWatchers.Lock()
		w := opdWatchers.m[src.ID]
		if w == nil {
			wt, err := a.k8sWatch(*src.target)
			if err != nil {
				opdWatchers.Unlock()
				return nil, err
			}
			ctx, cancel := context.WithCancel(context.Background())
			w = &opdWatcher{a: a, id: src.ID, src: src, wt: wt, cancel: cancel, done: make(chan struct{}), first: make(chan struct{}),
				in: make(chan opdwIn, 256), wake: make(chan struct{}, 1), book: newOpdwBook(), pods: map[string]*opdwFollowed{},
				subs: map[int]func(string, any){}, lastRead: time.Now()}
			opdWatchers.m[src.ID] = w
			go w.run(ctx)
			opdWatchers.Unlock()
			return w, nil
		}
		opdWatchers.Unlock()
		w.mu.Lock()
		ending := w.ending
		w.lastRead = time.Now()
		w.mu.Unlock()
		if !ending {
			return w, nil
		}
		<-w.done
	}
}

func (w *opdWatcher) idle() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.subs) > 0 {
		w.lastRead = time.Now()
	}
	w.ending = w.ending || time.Since(w.lastRead) > opdwIdleStop
	return w.ending
}

func (w *opdWatcher) run(ctx context.Context) {
	release := w.wt.hold()
	// The passes that were traced before DBCanvas started again: the log's past is read now, and its
	// lines belong to them.
	if past := w.a.opdKeptPasses(w.id); len(past) > 0 {
		w.mu.Lock()
		for i := len(past) - 1; i >= 0; i-- {
			if p := past[i]; p.How == "traced" && p.DurMs >= 0 {
				w.book.takeTraced(*p)
			}
		}
		w.mu.Unlock()
	}
	var reading sync.WaitGroup
	defer func() {
		w.mu.Lock()
		w.ending = true
		w.mu.Unlock()
		w.cancel()
		go func() { // what the readers still send is thrown away, so that none waits for ever
			for range w.in {
			}
		}()
		reading.Wait()
		close(w.in)
		release()
		opdWatchers.Lock()
		delete(opdWatchers.m, w.id)
		opdWatchers.Unlock()
		select {
		case <-w.first:
		default:
			close(w.first)
		}
		close(w.done)
	}()
	tick := time.NewTicker(opdwTick)
	defer tick.Stop()
	var looked, told time.Time
	born := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.wt.done: // the stack is being destroyed, or DBCanvas stops
			return
		case x := <-w.in:
			w.take(x)
			for n := len(w.in); n > 0; n-- {
				w.take(<-w.in)
			}
			continue
		case <-tick.C:
		case <-w.wake:
		}
		if w.idle() {
			return
		}
		if time.Since(looked) > opdwFind {
			looked = time.Now()
			w.look(ctx, &reading)
		}
		w.changes()
		always := time.Since(told) > opdwTilesGap
		if w.tell(always) || always {
			told = time.Now()
		}
		select {
		case <-w.first:
		default:
			if s := w.sources(); !s.Starting || time.Since(born) > 45*time.Second {
				close(w.first)
			}
		}
	}
}

// moment is the cluster as last drawn, without waiting for it.
func (w *opdWatcher) moment() *k8sMoment {
	w.wt.mu.Lock()
	defer w.wt.mu.Unlock()
	return w.wt.moment
}

// look finds the operators' pods, starts reading the new ones and stops reading those that went.
func (w *opdWatcher) look(ctx context.Context, reading *sync.WaitGroup) {
	m := w.moment()
	if m == nil {
		w.wt.mu.Lock()
		state, text := w.wt.state, w.wt.text
		w.wt.mu.Unlock()
		w.mu.Lock()
		if w.kubeWhy = ""; state != "watching" {
			w.kubeWhy = text
		}
		w.mu.Unlock()
		return
	}
	pods := opdwPodsOf(m)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.kubeWhy = ""
	w.found, w.foundAt = pods, time.Now()
	w.book.itemsOf(m)
	if w.src.Operator != "" {
		w.book.operator(w.src.Operator, "")
	}
	have := map[string]bool{}
	for _, p := range pods {
		w.book.operator(p.Op, p.Deploy)
		if p.Name == "" {
			continue
		}
		have[p.key()] = true
		if f := w.pods[p.key()]; f != nil {
			f.opdwPod = p
			continue
		}
		if len(w.pods) >= 12 {
			continue
		}
		pctx, cancel := context.WithCancel(ctx)
		f := &opdwFollowed{opdwPod: p, stop: cancel}
		w.pods[p.key()] = f
		reading.Add(2)
		go func() { defer reading.Done(); w.readLog(pctx, p) }()
		go func() { defer reading.Done(); w.readMetrics(pctx, p) }()
	}
	for k, f := range w.pods {
		if !have[k] {
			f.stop()
			delete(w.pods, k)
			delete(w.book.pods, k)
		}
	}
}

// changes takes what is new in the journal.
func (w *opdWatcher) changes() {
	w.mu.Lock()
	from, seq := w.seqT, w.seq
	w.mu.Unlock()
	es := w.wt.j.between(from, 0)
	if len(es) == 0 {
		return
	}
	i := 0
	for i < len(es) && es[i].Seq <= seq {
		i++
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.book.from == 0 {
		w.book.from = es[0].T
	}
	w.book.entries(es[i:])
	last := es[len(es)-1]
	w.seq, w.seqT = max(seq, last.Seq), last.T
}

func (w *opdWatcher) take(x opdwIn) {
	w.mu.Lock()
	defer w.mu.Unlock()
	f := w.pods[x.pod]
	if f == nil {
		return
	}
	if x.date[0] > 0 {
		f.clock.saw(x.date[0], x.date[1], x.date[2])
	}
	if x.log != nil {
		f.logWhy, f.logOK = *x.log, *x.log == ""
	}
	if x.metric != nil {
		if f.metWhy, f.metOK = *x.metric, *x.metric == ""; !f.metOK {
			delete(w.book.pods, x.pod) // the next reading starts anew: no pass is made of the time between
			w.book.metrics = slices.ContainsFunc(opdwValues(w.pods), func(f *opdwFollowed) bool { return f.metOK })
		}
	}
	for _, r := range x.lines {
		if l := f.folder.take(r.ns, r.text); l != nil {
			l.pod = x.pod
			l.At -= f.clock.ahead()
			w.book.line(l)
		}
	}
	if x.scrape != nil {
		w.book.scrape(x.pod, x.scrape)
	}
}

func opdwValues[V any](m map[string]V) []V {
	out := make([]V, 0, len(m))
	for _, k := range opdwKeys(m) {
		out = append(out, m[k])
	}
	return out
}

// tell sends the subscribers what is new and says whether there was anything.
func (w *opdWatcher) tell(always bool) bool {
	type event struct {
		kind string
		v    any
	}
	var out []event
	w.mu.Lock()
	now := time.Now().UnixMilli()
	changed := w.book.finish(now)
	if n := len(changed); n > 0 {
		sort.Slice(changed, func(i, j int) bool { return changed[i].Start < changed[j].Start })
		if n > 200 {
			changed = changed[n-200:] // the log's past, read at the start: a reader asks for those
		}
		for _, p := range changed {
			out = append(out, event{"pass", opdwLight(&p.opdPass)})
		}
	}
	if fresh := w.book.fresh; len(fresh) > 0 {
		fresh = fresh[max(0, len(fresh)-1000):]
		lines := make([]opdLogLine, len(fresh))
		for i, l := range fresh {
			lines[i] = l.opdLogLine
		}
		out = append(out, event{"oplog", lines})
		w.book.fresh = nil
	}
	if q := w.book.queues(); len(q) > 0 {
		if s := string(mustJSON(q)); s != w.queueSig {
			w.queueSig = s
			out = append(out, event{"queues", q})
		}
	}
	if len(changed) > 0 || always {
		sum := w.summaryLocked(now)
		sum.Gone, w.book.gone = w.book.gone, nil
		if s := string(mustJSON(sum)); s != w.summary {
			w.summary = s
			out = append(out, event{"passes", sum})
		}
	}
	subs := make([]func(string, any), 0, len(w.subs))
	for i := 0; i < w.nextSub; i++ {
		if fn := w.subs[i]; fn != nil {
			subs = append(subs, fn)
		}
	}
	w.mu.Unlock()
	for _, e := range out {
		for _, fn := range subs {
			fn(e.kind, e.v)
		}
	}
	return len(changed) > 0
}

func (w *opdWatcher) summaryLocked(now int64) *opdwSummary {
	s := &opdwSummary{Tiles: w.book.tiles(now), Errors: w.book.errors(0), Loops: w.book.loops(now), Controllers: w.controllersLocked()}
	if len(s.Errors) > 100 {
		s.Errors = s.Errors[:100]
	}
	s.Tiles.StoppedMs = w.stopped
	s.Tiles.Sources = w.sourcesLocked()
	return s
}

// controllersLocked is the reconcile map of every operator here, and the controllers that were seen and
// are not in it.
func (w *opdWatcher) controllersLocked() []opdController {
	out := []opdController{}
	have := map[string]bool{}
	done := map[string]bool{}
	for _, p := range w.found {
		if done[p.Op] {
			continue
		}
		done[p.Op] = true
		for _, c := range opdControllersOf(p.Op, p.Version, nil) {
			if !have[c.Name] {
				have[c.Name] = true
				out = append(out, c)
			}
		}
	}
	seen := map[string]bool{}
	for _, pod := range w.book.pods {
		if pod.was != nil {
			for n := range pod.was.C {
				seen[n] = true
			}
		}
	}
	for n := range w.book.mains {
		seen[n] = true
	}
	for _, p := range w.book.passes[max(0, len(w.book.passes)-500):] {
		seen[p.Controller] = true
	}
	for _, n := range opdwKeys(seen) {
		if n == "" || have[n] {
			continue
		}
		def := w.book.ctl(n)
		c := opdController{Name: n, Label: strings.TrimSuffix(n, "-controller"), Kind: w.book.kindOf(n), Steps: []opdStep{}}
		c.Main = def != nil && def.Main
		out = append(out, c)
	}
	return out
}

func (w *opdWatcher) sources() opdwSources {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sourcesLocked()
}

func (w *opdWatcher) sourcesLocked() opdwSources {
	s := opdwSources{Pod: "starting", Changes: w.kubeWhy == "", ChangesWhy: w.kubeWhy}
	if w.foundAt.IsZero() {
		s.Starting = true
		s.PodWhy = orDefault(w.kubeWhy, "The cluster is being read.")
		s.Metrics, s.Log = true, true
		return s
	}
	s.Pod, s.PodWhy = opdwStateOf(w.found)
	said := false
	for _, f := range opdwValues(w.pods) {
		s.Metrics, s.Log = s.Metrics || f.metOK, s.Log || f.logOK
		if !f.metOK && f.metWhy != "" && s.MetricsWhy == "" {
			s.MetricsWhy = f.metWhy
		}
		if !f.logOK && f.logWhy != "" && s.LogWhy == "" {
			s.LogWhy = f.logWhy
		}
		if !f.metOK && f.metWhy == "" || !f.logOK && f.logWhy == "" {
			s.Starting = true
		} else {
			said = true
		}
	}
	if s.Starting && !said {
		s.Metrics, s.Log = true, true // not known to fail
	}
	if s.Metrics {
		s.MetricsWhy = ""
	}
	if s.Log {
		s.LogWhy = ""
	}
	if len(w.pods) == 0 {
		s.MetricsWhy, s.LogWhy = s.PodWhy, s.PodWhy
	}
	return s
}

// ---------------------------------------------------------------- reading one pod

func (w *opdWatcher) send(ctx context.Context, x opdwIn) {
	select {
	case w.in <- x:
	case <-ctx.Done():
	}
}

// readLog follows a pod's log until ctx ends, going on after the last line that was read.
func (w *opdWatcher) readLog(ctx context.Context, p opdwPod) {
	src := k8sLogSrc{Key: p.NS + "/" + p.Name + "/" + p.Container, NS: p.NS, Pod: p.Name, Container: p.Container}
	last, k := int64(0), -1
	said := "?"
	say := func(why string) {
		if why != said {
			said = why
			w.send(ctx, opdwIn{pod: p.key(), log: &why})
		}
	}
	for ctx.Err() == nil {
		api, err := w.src.API(ctx)
		if err == nil {
			v := url.Values{"follow": {"true"}}
			if last > 0 {
				v.Set("sinceTime", time.Unix(0, last).UTC().Format(time.RFC3339))
			} else {
				v.Set("tailLines", strconv.Itoa(opdwLogTail))
			}
			var body io.ReadCloser
			if body, err = api.stream(ctx, k8sLogPath(src, v)); err == nil {
				say("")
				lines := make(chan opdwRawLine, 1024)
				go func() {
					defer close(lines)
					defer body.Close()
					at, n := int64(0), 0
					k8sEachLine(body, 1<<62, func(ns int64, text string) bool {
						if ns != at {
							at, n = ns, 0
						} else {
							n++
						}
						if ns < last || ns == last && n <= k {
							return true
						}
						last, k = ns, n
						select {
						case lines <- opdwRawLine{ns, text}:
							return true
						case <-ctx.Done():
							return false
						}
					}, func(string) {})
				}()
				// Lines come in bursts; they go on together.
				for l, open := <-lines; open; l, open = <-lines {
					batch := []opdwRawLine{l}
					wait := time.NewTimer(60 * time.Millisecond)
				more:
					for len(batch) < 2000 {
						select {
						case l, ok := <-lines:
							if !ok {
								break more
							}
							batch = append(batch, l)
						case <-wait.C:
							break more
						}
					}
					wait.Stop()
					w.send(ctx, opdwIn{pod: p.key(), lines: batch})
				}
			}
		}
		if err != nil && ctx.Err() == nil && !k8sTimedOut(err) {
			_, _, text := k8sLogErr(src, err)
			say(text)
		}
		k8sSleep(ctx, opdwRetry)
	}
}

// opdwNoAnswer is an endpoint that is there and will not answer, or is not there.
type opdwNoAnswer struct{ why string }

func (e *opdwNoAnswer) Error() string { return e.why }

// readMetrics reads a pod's metrics every second until ctx ends.
func (w *opdWatcher) readMetrics(ctx context.Context, p opdwPod) {
	said := "?"
	say := func(why string) {
		if why != said {
			said = why
			w.send(ctx, opdwIn{pod: p.key(), metric: &why})
		}
	}
	if p.NoMetrics != "" {
		say(p.NoMetrics)
		return
	}
	next := 0           // which endpoint
	good := false       // it answered before
	direct := false     // past the API server, through the node
	misses, all := 0, 0 // in a row
	for ctx.Err() == nil {
		began := time.Now()
		ep := p.Metrics[next%len(p.Metrics)]
		// A pod that got its address after it was first seen.
		b, date, err := w.fetch(ctx, w.podNow(p), ep, direct)
		done := time.Now()
		if err == nil {
			s, ok := opdwParseMetrics(b, began.UnixMilli()+done.Sub(began).Milliseconds()/2)
			if ok {
				misses, all, good = 0, 0, true
				say("")
				w.send(ctx, opdwIn{pod: p.key(), scrape: s, date: [3]int64{date, began.UnixMilli(), done.UnixMilli()}})
				k8sSleep(ctx, max(50*time.Millisecond, opdwScrapeGap-time.Since(began)))
				continue
			}
			err = &opdwNoAnswer{why: "Port " + ep.Port + " of the operator answers, but not with a controller's metrics."}
		}
		if ctx.Err() != nil {
			return
		}
		misses++
		if good {
			// It was fine a moment ago: a debugger's stop, a restart. The passes go on where they were.
			if misses >= 3 {
				say("The operator does not answer when its metrics are asked for. It may be stopped by the debugger, or starting again.")
				good = misses < 60
			}
			k8sSleep(ctx, opdwScrapeGap)
			continue
		}
		all++
		if code := k8sAPICode(err); code == http.StatusForbidden && strings.Contains(err.Error(), "forbidden: User") && !direct && w.canDial() {
			direct = true
			continue
		}
		next++
		if all >= len(p.Metrics) {
			var no *opdwNoAnswer
			why := opdwMetricsErr(ep, err)
			if errors.As(err, &no) {
				why = no.why
			}
			say(why)
			k8sSleep(ctx, min(15*time.Second, opdwRetry*time.Duration(all)))
		}
	}
}

// podNow is the pod as it was last seen.
func (w *opdWatcher) podNow(p opdwPod) opdwPod {
	w.mu.Lock()
	defer w.mu.Unlock()
	if f := w.pods[p.key()]; f != nil {
		return f.opdwPod
	}
	return p
}

func (w *opdWatcher) canDial() bool {
	return w.src.StackID != 0 && w.src.Dep.ContainerID != "" && nodeDialMode() == nodeDialTunnel
}

// opdwMetricsErr says in a sentence why an endpoint could not be read.
func opdwMetricsErr(ep opdwEndpoint, err error) string {
	low := strings.ToLower(err.Error())
	switch code := k8sAPICode(err); {
	case strings.Contains(low, "forbidden: user"):
		return "This access to the cluster may not read through a pod's port (pods/proxy), so the operator's metrics cannot be asked for."
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return "The operator's metrics on port " + ep.Port + " ask for a sign-in that DBCanvas does not have."
	case code == http.StatusNotFound:
		return "Port " + ep.Port + " of the operator has no /metrics."
	case strings.Contains(low, "connection refused"):
		return "Nothing listens on port " + ep.Port + " of the operator: its metrics are off, or it is starting."
	case strings.Contains(low, "http response to https"), strings.Contains(low, "malformed http"), strings.Contains(low, "http request to an https"):
		return "Port " + ep.Port + " of the operator does not speak " + ep.Scheme + "."
	case errors.Is(err, context.DeadlineExceeded) || k8sTimedOut(err) || strings.Contains(low, "timeout"):
		return "Port " + ep.Port + " of the operator did not answer in time."
	}
	return "The operator's metrics cannot be read: " + k8sPlainErr(err)
}

const opdwMetricsMax = 16 << 20

// fetch reads the metrics once. date is the answer's Date header in ms, 0 without one.
func (w *opdWatcher) fetch(ctx context.Context, p opdwPod, ep opdwEndpoint, direct bool) (b []byte, date int64, err error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var hc *http.Client
	var req *http.Request
	if direct {
		tr := &http.Transport{DialContext: w.a.stackNodeDial(w.src.StackID, w.src.Dep.ContainerID), DisableKeepAlives: true}
		hc = &http.Client{Transport: tr}
		req, err = http.NewRequestWithContext(ctx, "GET", ep.Scheme+"://"+p.IP+":"+ep.Port+"/metrics", nil)
	} else {
		var api *k8sAPI
		if api, err = w.src.API(ctx); err != nil {
			return nil, 0, err
		}
		name := p.Name + ":" + ep.Port
		if ep.Scheme == "https" {
			name = "https:" + name
		}
		hc = api.hc
		if req, err = http.NewRequestWithContext(ctx, "GET", api.base+"/api/v1/namespaces/"+p.NS+"/pods/"+name+"/proxy/metrics", nil); err == nil && api.bearer != "" {
			req.Header.Set("Authorization", "Bearer "+api.bearer)
		}
	}
	if err != nil {
		return nil, 0, err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if t, terr := http.ParseTime(resp.Header.Get("Date")); terr == nil {
		date = t.UnixMilli()
	}
	b, err = io.ReadAll(io.LimitReader(resp.Body, opdwMetricsMax))
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, 0, &k8sAPIError{resp.StatusCode, opdwCut(orDefault(strings.TrimSpace(string(b)), resp.Status), 600)}
	}
	return b, date, nil
}

// ---------------------------------------------------------------- what the other parts use

// Subscribe calls fn with what is new, from one goroutine and in order, until stop is called.
// fn must not wait. The kinds and their values:
//
//	pass    *opdPass (light): one that is new or known better now
//	passes  *opdwSummary: tiles, errors, loops, controllers
//	oplog   []opdLogLine
//	queues  []opdQueue
func (w *opdWatcher) Subscribe(fn func(kind string, v any)) (stop func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	id := w.nextSub
	w.nextSub++
	w.subs[id] = fn
	w.lastRead = time.Now()
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		delete(w.subs, id)
		w.lastRead = time.Now()
	}
}

// Why infers why a pass that starts at startMs runs.
func (w *opdWatcher) Why(controller, object string, startMs int64) opdWhy {
	w.changes()
	w.mu.Lock()
	defer w.mu.Unlock()
	var prev *opdwPass
	for i := len(w.book.passes) - 1; i >= 0; i-- {
		p := w.book.passes[i]
		if p.Controller != controller || p.Object != object {
			continue
		}
		if p.Start >= startMs-20 {
			if p.traced && p.Start <= startMs+20 && p.Why.Kind != "" {
				return p.Why
			}
			continue
		}
		prev = p
		break
	}
	p := &opdwPass{opdPass: opdPass{Controller: controller, Object: object, Kind: w.book.kindOf(controller), Start: startMs}, lo: startMs, hi: startMs, learnt: true}
	return w.book.whyAt(p, prev)
}

// LogBetween lists the log lines of a time, for one controller and object when they are given. Lines that
// name no controller are in it.
func (w *opdWatcher) LogBetween(from, to int64, controller, object string) []opdLogLine {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.book.logBetween(from, to, controller, object)
}

// Pass is one pass in full, by its id or its reconcileID; nil when it is not in memory.
func (w *opdWatcher) Pass(id string) *opdPass {
	w.mu.Lock()
	defer w.mu.Unlock()
	p := w.book.byID[id]
	if p == nil {
		if g := w.book.groups[id]; g != nil {
			p = g.pass
		}
	}
	if p == nil {
		return nil
	}
	return w.book.full(p)
}

// Traced hands in a pass the tracer followed: when it starts, and again when it ended. It replaces the one
// inferred for the same time, and the subscribers are told.
func (w *opdWatcher) Traced(p *opdPass) {
	if p == nil {
		return
	}
	w.mu.Lock()
	w.book.takeTraced(*p)
	w.lastRead = time.Now()
	w.mu.Unlock()
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

type opdQueue struct {
	Controller string  `json:"controller"`
	Depth      int     `json:"depth"`
	WaitingSec float64 `json:"waitingSec"` // the longest running item
	Workers    int     `json:"workers"`
}

func (w *opdWatcher) Queues() []opdQueue {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.book.queues()
}

// Stopped sets how long a debugger has kept the operator stopped, for the tile. The session knows.
func (w *opdWatcher) Stopped(ms int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stopped = ms
}

// Halted says since when the debugger holds the operator, 0 when it lets it run.
func (w *opdWatcher) Halted(at int64) {
	w.mu.Lock()
	w.book.halt = at
	w.mu.Unlock()
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// PodByIP names the pod with an address; for a Service's address the Service.
func (w *opdWatcher) PodByIP(ip string) (ns, name string) {
	m := w.moment()
	if m == nil || ip == "" {
		return "", ""
	}
	return opdwByIP(m, ip)
}

func opdwByIP(m *k8sMoment, ip string) (ns, name string) {
	for _, it := range m.ofKind("Pod") {
		var st struct {
			PodIP, HostIP, Phase string
			PodIPs               []struct{ IP string }
		}
		if !strings.Contains(string(it.Status), ip) || json.Unmarshal(it.Status, &st) != nil || st.Phase == "Succeeded" || st.Phase == "Failed" || st.PodIP == st.HostIP {
			continue
		}
		if st.PodIP == ip || slices.ContainsFunc(st.PodIPs, func(x struct{ IP string }) bool { return x.IP == ip }) {
			return it.Metadata.Namespace, it.Metadata.Name
		}
	}
	for _, it := range m.ofKind("Service") {
		var sp struct{ ClusterIP string }
		if strings.Contains(string(it.Spec), ip) && json.Unmarshal(it.Spec, &sp) == nil && sp.ClusterIP == ip {
			return it.Metadata.Namespace, it.Metadata.Name
		}
	}
	return "", ""
}

// ---------------------------------------------------------------- endpoints

// opdwState is the state of a page that has no session: the watcher's own part of it.
func (w *opdWatcher) state() map[string]any {
	return map[string]any{"status": "watching", "level": "watch", "watch": w.sources(), "queues": w.Queues()}
}

func (a *App) handleOpdPasses(w http.ResponseWriter, r *http.Request) {
	src, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	wt, err := a.opdWatcherFor(src)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	select {
	case <-wt.first:
	case <-time.After(3 * time.Second): // it just started; what is there is better than waiting
	case <-r.Context().Done():
		return
	}
	q := r.URL.Query()
	f := opdwFilter{Class: q.Get("class"), Controller: q.Get("controller"), Object: q.Get("object"), All: q.Get("all") == "1", Before: k8sAt(r, "before")}
	f.N, _ = strconv.Atoi(q.Get("n"))
	f.N = min(f.N, opdwPassMax)
	kept := a.opdKeptPasses(src.ID)
	wt.mu.Lock()
	passes := make([]*opdPass, 0, len(wt.book.passes)+len(kept))
	for _, p := range wt.book.passes {
		passes = append(passes, &p.opdPass)
	}
	if len(kept) > 0 {
		at := map[string]*opdPass{}
		for _, k := range kept {
			if p := wt.book.byID[k.ID]; p != nil {
				p.Kept = k.Kept
			} else if k.ID != "" && at[k.ID] == nil {
				at[k.ID] = k
				passes = append(passes, k)
			}
		}
		if len(at) > 0 {
			sort.SliceStable(passes, func(i, j int) bool { return passes[i].Start < passes[j].Start })
		}
	}
	rows, folded := opdwList(passes, f)
	sum := wt.summaryLocked(time.Now().UnixMilli())
	body := map[string]any{"passes": rows, "folded": folded, "total": len(passes), "tiles": sum.Tiles, "errors": sum.Errors, "loops": sum.Loops, "controllers": sum.Controllers}
	wt.mu.Unlock()
	body["state"] = wt.state()
	writeJSON(w, http.StatusOK, body)
}

func (a *App) handleOpdPass(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); ok { // a kept pass outlives its cluster
		q := r.URL.Query()
		if _, _, err := a.k8sSourceOf(r.Context(), q.Get("src")); err != nil {
			if p := a.opdKeptPass(q.Get("src"), q.Get("id")); p != nil {
				writeJSON(w, http.StatusOK, p)
				return
			}
		}
	}
	src, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id is missing: the pass to read")
		return
	}
	// A watcher is not started for this: what is not in memory may be on disk.
	opdWatchers.Lock()
	wt := opdWatchers.m[src.ID]
	opdWatchers.Unlock()
	var p *opdPass
	if wt != nil {
		wt.mu.Lock()
		wt.lastRead = time.Now()
		wt.mu.Unlock()
		p = wt.Pass(id)
	}
	if p != nil && p.How == "traced" && p.DurMs < 0 { // still running: as far as it came
		if v, ok := a.debugSessions.Load(src.ID); ok {
			s := v.(*opdSession)
			s.mu.Lock()
			tr := s.tracer
			s.mu.Unlock()
			if tr != nil {
				if now := tr.Get(id); now != nil {
					now.Log, now.Why, now.Kept = p.Log, p.Why, p.Kept
					p = now
				}
			}
		}
	}
	if p == nil || p.How == "traced" && len(p.Steps) == 0 && len(p.Calls) == 0 {
		if k := a.opdKeptPass(src.ID, id); k != nil {
			p = k
		}
	}
	if p == nil {
		writeErr(w, http.StatusNotFound, fmt.Sprintf("pass %q is not in memory and was not kept: the newest %d are held while somebody watches", id, opdwPassMax))
		return
	}
	if !p.Kept && a.opdIsKept(src.ID, p.ID) { // the one in memory does not know
		c := *p
		c.Kept = true
		p = &c
	}
	writeJSON(w, http.StatusOK, p)
}
