package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// k8swatch.go: one watcher per cluster, shared by everybody looking at it.
//
// The first viewer starts it. It lists and then watches every kind over one connection to the API
// server (k8sapi.go), keeps the current state, writes each change to the journal and sends
// viewers a board and then what changed on it. When the API server cannot be reached it falls
// back to reading the cluster with kubectl every few seconds and says so.
//
// A stream that ends is opened again from where it was. When that is no longer possible the kind
// is listed again and the time in between is marked as not watched, never drawn across.

const (
	k8sKeepDefault = 2 * time.Hour
	k8sKeepMax     = 48 * time.Hour
)

// Variables, so the tests do not take minutes.
var (
	k8sIdleStop      = 10 * time.Minute       // how long it runs on after the last viewer
	k8sBatch         = 200 * time.Millisecond // changes this close together are one update
	k8sMetricEvery   = 15 * time.Second
	k8sSampleEvery   = 5 * time.Second
	k8sGapAfter      = 3 * time.Second // a reconnect faster than this leaves no mark
	k8sHouseEvery    = 5 * time.Second
	k8sDiscoverEvery = 30 * time.Second
	k8sRetryStep     = time.Second      // between tries, longer each time
	k8sKindRetry     = 30 * time.Second // for one kind that is refused while others are not
	k8sProbeEvery    = 30 * time.Second // while sampling: is the API server back
)

// k8sWatchTarget is what a watcher needs to know about its cluster.
type k8sWatchTarget struct {
	ID        string // live:<stack>/<frame> or kc:<id>
	Label     string
	Operator  string
	Namespace string
	StackID   int64
	FrameID   string
	Dep       Deployment // the server node; empty for a cluster by kubeconfig
	Kubeadm   bool
	Connect   func(ctx context.Context) (*k8sAPI, error)                // the API server
	Kubectl   func(ctx context.Context, args ...string) (string, error) // the fallback; nil when there is none
	Dir       string                                                    // where the recording goes
}

type k8sViewer struct {
	ID   int64  `json:"id"`
	User string `json:"user"`
	UID  string `json:"uid,omitempty"`  // the object they have open
	View string `json:"view,omitempty"` // the view they are in
	ch   chan []byte
}

type k8sRecording struct {
	From      int64  `json:"from"`
	To        int64  `json:"to"`
	Entries   int    `json:"entries"`
	Bytes     int64  `json:"bytes"`
	Keep      bool   `json:"keep"`                // goes on with nobody watching
	KeepUntil int64  `json:"keepUntil,omitempty"` // ms
	Limit     int64  `json:"limitBytes"`
	LimitMs   int64  `json:"limitMs"`
	Failed    string `json:"failed,omitempty"`
}

type k8sWatcher struct {
	a      *App
	t      k8sWatchTarget
	j      *k8sJournal
	cancel context.CancelFunc
	done   chan struct{}
	first  chan struct{} // closed when the first board is ready
	msgs   chan k8sWatchMsg

	mu        sync.Mutex
	api       *k8sAPI
	items     map[string]*k3dRawItem
	events    map[string]k8sEvent
	metrics   *k8sMetrics
	metNote   string
	db        map[string]k8sDBReading
	dbOn      bool
	state     string // watching | sampling | reconnecting
	text      string
	since     time.Time
	lastSeen  time.Time // the last moment the streams were known to be good
	board     *k8sBoard
	moment    *k8sMoment
	sent      map[string]string // section → its last JSON
	sentObj   map[string]string // uid → its last JSON
	viewers   map[int64]*k8sViewer
	nextID    int64
	holds     int // followed log streams: viewers that are sent nothing from here
	idleSince time.Time
	keepUntil time.Time
	started   bool // the recording has its base
	ending    bool // it stops, or has stopped: nobody joins it any more
	resumed   bool // it went on with a recording and has not caught up yet
	gapFrom   int64
	gapTo     int64 // the last time that was marked as not watched, ms
	warnings  map[string]string
	others    []k8sResource   // custom resources of groups not watched by default
	extra     map[string]bool // the ones of those asked for, by plural.group; kept beside the recording
	poke      chan struct{}

	build sync.Mutex // one board at a time, in the order things happened; taken before mu
}

type k8sWatchMsg struct {
	res  k8sResource
	op   string // list | add | del | ready | forget
	raws []json.RawMessage
	at   time.Time
	gap  time.Time     // list: not watched since then
	kind bool          // list: only this kind was not
	base bool          // list: a kind just asked for, whose objects were there all along
	far  time.Duration // list: a gap shorter than this is none
	// ready: what is served and what is watched of it, as Kind.group. What neither holds is gone.
	served, watched map[string]bool
}

func (r k8sResource) kindKey() string { return r.Kind + "." + r.Group }

func k8sKindKey(it *k3dRawItem) string { return it.Kind + "." + k8sGroupOf(it) }

// ---------------------------------------------------------------- the set of watchers

var k8sWatchers = struct {
	sync.Mutex
	m map[string]*k8sWatcher
}{m: map[string]*k8sWatcher{}}

// k8sWatch is the running watcher of a cluster, started when there is none. Asking for it counts
// as looking: it does not stop for being idle just after.
func (a *App) k8sWatch(t k8sWatchTarget) (*k8sWatcher, error) {
	for {
		k8sWatchers.Lock()
		w := k8sWatchers.m[t.ID]
		if w == nil {
			w, err := a.k8sStartWatcher(t)
			k8sWatchers.Unlock()
			return w, err
		}
		k8sWatchers.Unlock()
		w.mu.Lock()
		ending := w.ending
		w.idleSince = time.Now()
		w.mu.Unlock()
		if !ending {
			return w, nil
		}
		<-w.done // it still has the recording open
	}
}

// k8sStartWatcher is called with the set locked.
func (a *App) k8sStartWatcher(t k8sWatchTarget) (*k8sWatcher, error) {
	j, err := openK8sJournal(t.Dir, false)
	if err != nil {
		return nil, fmt.Errorf("the recording could not be opened: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := &k8sWatcher{a: a, t: t, j: j, cancel: cancel, done: make(chan struct{}), first: make(chan struct{}),
		msgs: make(chan k8sWatchMsg, 256), items: map[string]*k3dRawItem{}, events: map[string]k8sEvent{},
		sent: map[string]string{}, sentObj: map[string]string{}, viewers: map[int64]*k8sViewer{}, state: "reconnecting",
		text: "connecting", since: time.Now(), idleSince: time.Now(), warnings: map[string]string{}, extra: k8sLoadKinds(t.Dir), poke: make(chan struct{}, 1)}
	w.resume()
	k8sWatchers.m[t.ID] = w
	go w.run(ctx)
	return w, nil
}

// k8sWatchRunning is the watcher of a cluster if one runs.
func k8sWatchRunning(id string) *k8sWatcher {
	k8sWatchers.Lock()
	defer k8sWatchers.Unlock()
	return k8sWatchers.m[id]
}

// k8sStopWatchers stops every watcher whose id starts with prefix and waits for its files to be
// closed: a stack being destroyed, or DBCanvas stopping.
func k8sStopWatchers(prefix string) {
	k8sWatchers.Lock()
	var list []*k8sWatcher
	for id, w := range k8sWatchers.m {
		if strings.HasPrefix(id, prefix) {
			list = append(list, w)
		}
	}
	k8sWatchers.Unlock()
	for _, w := range list {
		w.mu.Lock()
		w.ending = true
		w.mu.Unlock()
		w.cancel()
	}
	for _, w := range list {
		<-w.done
	}
}

// k8sStopWatcher stops the watcher of one cluster, if it runs.
func k8sStopWatcher(id string) {
	if w := k8sWatchRunning(id); w != nil {
		w.mu.Lock()
		w.ending = true
		w.mu.Unlock()
		w.cancel()
		<-w.done
	}
}

// resume loads what the recording last knew, so a restart of DBCanvas is a gap and not a new start.
func (w *k8sWatcher) resume() {
	if k, ok := k8sReadKeep(w.t.Dir); ok {
		w.keepUntil = time.UnixMilli(k.Until)
		w.j.maxAge = k8sMaxDur(k8sKeepFor, minDur(time.Duration(k.For)*time.Millisecond, k8sKeepMax))
	}
	_, to := w.j.span()
	if to == 0 {
		return
	}
	m := w.j.moment(to)
	for i := range m.Items {
		w.items[k8sUID(&m.Items[i])] = &m.Items[i]
	}
	for _, e := range m.Events {
		w.events[e.UID] = e
	}
	w.started, w.resumed = true, true
	w.lastSeen = time.UnixMilli(to)
	// A quiet cluster was still watched after its last change.
	if h := w.j.history(); len(h) > 0 && h[len(h)-1].At.After(w.lastSeen) {
		w.lastSeen = h[len(h)-1].At
	}
}

// ---------------------------------------------------------------- running

func (w *k8sWatcher) run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	fed := make(chan struct{})
	go func() { defer close(fed); w.feed(ctx) }()
	w.loop(ctx)

	w.mu.Lock()
	w.ending = true
	for _, v := range w.viewers {
		close(v.ch)
	}
	w.viewers = map[int64]*k8sViewer{}
	started := w.started
	w.mu.Unlock()
	cancel()
	<-fed
	if started {
		// Until here it was watched, whether anything changed or not.
		w.j.add(k8sNewEntry{k8sEntry{T: time.Now().UnixMilli(), Op: jMark, Quiet: true, Text: "Recording stopped"}, nil})
	}
	w.j.close()
	// Only now may another one open the same files.
	k8sWatchers.Lock()
	delete(k8sWatchers.m, w.t.ID)
	k8sWatchers.Unlock()
	select {
	case <-w.first:
	default:
		close(w.first)
	}
	close(w.done)
}

// loop takes in what the streams bring until ctx ends or nobody needs it.
func (w *k8sWatcher) loop(ctx context.Context) {
	housekeeping := time.NewTicker(k8sHouseEvery)
	defer housekeeping.Stop()
	var pending []k8sWatchMsg
	var flush <-chan time.Time
	lastBuild, trouble := time.Now(), ""
	wait := k8sBatch
	for {
		select {
		case <-ctx.Done():
			if len(pending) > 0 {
				w.apply(pending)
			}
			return
		case m := <-w.msgs:
			pending = append(pending, m)
			if flush == nil {
				flush = time.After(wait)
			}
		case <-flush:
			flush = nil
			began := time.Now()
			w.apply(pending)
			pending = nil
			lastBuild = time.Now()
			// A cluster of thousands takes a while to draw: at most a third of the time goes there.
			wait = k8sMaxDur(k8sBatch, 2*lastBuild.Sub(began))
		case <-housekeeping.C:
			if w.idle() {
				return
			}
			say := ""
			if err := w.j.trim(time.Now()); err != nil {
				say = "trimming: " + err.Error()
			} else if err := w.j.trouble(); err != nil {
				say = "writing: " + err.Error()
			}
			if say != trouble {
				if trouble = say; say != "" {
					log.Printf("k8s states: the recording of %s: %s", w.t.ID, say)
				}
				w.mu.Lock()
				w.publishLocked(map[string]any{"type": "recording", "recording": w.recordingLocked()})
				w.mu.Unlock()
			}
			// Notes age by themselves: something becomes stuck without anything changing.
			if time.Since(lastBuild) > 15*time.Second {
				w.rebuild(nil)
				lastBuild = time.Now()
			}
		}
	}
}

// idle says whether nobody needs the watcher any more.
func (w *k8sWatcher) idle() bool {
	waiting := w.a.k8sAlarmsWaiting(w.t.ID) // asked first: the alarms have a lock of their own
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now()
	if len(w.viewers) > 0 || w.holds > 0 {
		w.idleSince = now
		return false
	}
	if now.Before(w.keepUntil) || waiting {
		return false
	}
	w.ending = now.Sub(w.idleSince) > k8sIdleStop
	return w.ending
}

// feed connects and keeps the streams going until ctx ends.
func (w *k8sWatcher) feed(ctx context.Context) {
	fails := 0
	for ctx.Err() == nil {
		ready, err := w.connect(ctx)
		if ctx.Err() != nil {
			return
		}
		if ready {
			fails = 0
		}
		fails++
		if fails >= 3 && w.t.Kubectl != nil {
			w.sample(ctx, err)
			fails = 0
			continue
		}
		w.status("reconnecting", "The cluster does not answer: "+k8sPlainErr(err))
		k8sSleep(ctx, time.Duration(min(fails, 10))*k8sRetryStep)
	}
}

// k8sAlive asks an API server whether it is there.
func k8sAlive(ctx context.Context, api *k8sAPI) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	_, err := api.get(ctx, "/version")
	if k8sAPICode(err) == 403 {
		return nil // it answers; this access may not ask that
	}
	return err
}

// connect watches the cluster over one connection until that is lost. ready says whether it got
// as far as a whole board.
func (w *k8sWatcher) connect(ctx context.Context) (ready bool, err error) {
	api, err := w.t.Connect(ctx)
	if err != nil {
		return false, err
	}
	defer api.close()
	if err := k8sAlive(ctx, api); err != nil {
		return false, err
	}
	w.mu.Lock()
	w.api = api
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		w.api = nil
		w.mu.Unlock()
	}()
	return w.stream(ctx, api)
}

func k8sMaxDur(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}

func k8sSleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func k8sPlainErr(err error) string {
	if err == nil {
		return "the connection ended"
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return k8sMaskText(lastLines(err.Error(), 200))
}

// stream watches every kind until the connection itself is lost.
func (w *k8sWatcher) stream(ctx context.Context, api *k8sAPI) (ready bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	lost := make(chan error, 1)
	w.mu.Lock()
	gapFrom := w.lastSeen
	w.mu.Unlock()

	var mu sync.Mutex
	running := map[k8sResource]*k8sStreaming{}
	start := func(r k8sResource, gap time.Time, base bool, listed *sync.WaitGroup) {
		mu.Lock()
		defer mu.Unlock()
		if running[r] != nil {
			return
		}
		kctx, stop := context.WithCancel(ctx)
		me := &k8sStreaming{stop, make(chan struct{})}
		running[r] = me
		wg.Add(1)
		first := func() {}
		if listed != nil {
			listed.Add(1)
			first = sync.OnceFunc(listed.Done)
		}
		go func() {
			defer wg.Done()
			defer first()
			defer close(me.done)
			err := w.watchOne(kctx, api, r, gap, base, first)
			mu.Lock()
			delete(running, r) // not served any more; a later discovery may start it again
			mu.Unlock()
			stop()
			if err != nil && ctx.Err() == nil {
				select {
				case lost <- err:
				default:
				}
			}
		}()
	}
	// discover starts what is new and stops what is no longer asked for.
	var served map[string]bool
	discover := func(gap time.Time, listed *sync.WaitGroup) error {
		known, others, err := api.discover(ctx)
		if err != nil {
			if k8sAPICode(err) == 0 {
				return err
			}
			w.warn("custom resources", "Custom resources are not shown: "+k8sPlainErr(err))
			return nil
		}
		w.warn("custom resources", "")
		served = map[string]bool{}
		for _, r := range known {
			served[r.kindKey()] = true
			start(r, gap, false, listed)
		}
		asked := map[k8sResource]bool{}
		for _, r := range w.asked(others) {
			asked[r] = true
		}
		for _, r := range others {
			served[r.kindKey()] = true
			if asked[r] {
				start(r, gap, listed == nil, listed)
				continue
			}
			mu.Lock()
			s := running[r]
			mu.Unlock()
			if s != nil {
				s.stop()
				<-s.done // what it still sends comes before
				w.send(ctx, k8sWatchMsg{res: r, op: "forget", at: time.Now()})
			}
		}
		w.setOthers(others)
		return nil
	}

	var listed sync.WaitGroup
	for _, r := range k8sWatched {
		start(r, gapFrom, false, &listed)
	}
	if err := discover(gapFrom, &listed); err != nil {
		return false, err
	}
	all := make(chan struct{})
	go func() { listed.Wait(); close(all) }()
	select {
	case <-all:
	case err := <-lost:
		return false, err
	case <-ctx.Done():
		return false, ctx.Err()
	}
	select { // the last one to answer may have been the one that failed
	case err := <-lost:
		return false, err
	default:
	}
	msg := k8sWatchMsg{op: "ready", at: time.Now(), served: served}
	if served != nil {
		msg.watched = map[string]bool{}
		mu.Lock()
		for r := range running {
			msg.watched[r.kindKey()] = true
		}
		mu.Unlock()
	}
	w.send(ctx, msg)
	w.touch()
	w.status("watching", "")

	wg.Add(1)
	go func() { defer wg.Done(); w.readMetrics(ctx, api) }()

	again := time.NewTicker(k8sDiscoverEvery)
	defer again.Stop()
	for {
		select {
		case <-ctx.Done():
			return true, ctx.Err()
		case err := <-lost:
			return true, err
		case <-w.poke:
		case <-again.C:
		}
		// An operator installed since brings kinds of its own.
		if err := discover(time.Time{}, nil); err != nil {
			return true, err
		}
		w.touch()
	}
}

// k8sStreaming is one kind being watched.
type k8sStreaming struct {
	stop context.CancelFunc
	done chan struct{}
}

// asked is the part of others the reader switched on.
func (w *k8sWatcher) asked(others []k8sResource) (out []k8sResource) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, r := range others {
		if w.extra[r.key()] {
			out = append(out, r)
		}
	}
	return out
}

// heard is touch for one stream: while other kinds are still being listed it says nothing about them.
func (w *k8sWatcher) heard() {
	w.mu.Lock()
	if w.state == "watching" {
		w.lastSeen = time.Now()
	}
	w.mu.Unlock()
}

// touch notes that the whole cluster is known up to now.
func (w *k8sWatcher) touch() {
	w.mu.Lock()
	w.lastSeen = time.Now()
	w.mu.Unlock()
}

func (w *k8sWatcher) send(ctx context.Context, m k8sWatchMsg) {
	select {
	case w.msgs <- m:
	case <-ctx.Done():
	}
}

// watchOne lists one kind and follows it. It returns an error only when the connection is gone;
// a kind that is refused on its own is said and tried again, and the others go on.
func (w *k8sWatcher) watchOne(ctx context.Context, api *k8sAPI, r k8sResource, gap time.Time, base bool, listed func()) error {
	fails, gone, oneKind, had := 0, 0, false, false
	for ctx.Err() == nil {
		b, err := api.get(ctx, r.path())
		var list struct {
			Metadata struct {
				ResourceVersion string `json:"resourceVersion"`
			} `json:"metadata"`
			Items []json.RawMessage `json:"items"`
		}
		if err == nil {
			if json.Unmarshal(b, &list) != nil {
				err = &k8sAPIError{http.StatusBadGateway, "the answer cannot be read"}
			}
		}
		if err != nil {
			code := k8sAPICode(err)
			switch {
			case ctx.Err() != nil:
				return nil
			case code == 0 || code == 401:
				return err
			case code == 404:
				// Not served: by this version of Kubernetes, or since its definition was deleted.
				// An API server that just started says so too, for a moment.
				if gone++; gone < 3 && (had || w.shows(r)) {
					k8sSleep(ctx, k8sRetryStep)
					continue
				}
				w.send(ctx, k8sWatchMsg{res: r, op: "list", at: time.Now()})
				w.warn(r.Plural, "")
				return nil
			}
			if fails++; fails < 3 && code != 403 && code != http.StatusRequestEntityTooLarge {
				k8sSleep(ctx, time.Duration(fails)*k8sRetryStep)
				continue
			}
			if code == 403 {
				w.warn(r.Plural, fmt.Sprintf("%s are not shown: this access may not list them.", r.Plural))
			} else {
				w.warn(r.Plural, fmt.Sprintf("%s cannot be read: %s", r.Plural, k8sPlainErr(err)))
			}
			listed()
			if gap.IsZero() {
				gap, oneKind = time.Now(), true
			}
			k8sSleep(ctx, k8sKindRetry)
			continue
		}
		fails, gone, had = 0, 0, true
		w.warn(r.Plural, "")
		w.send(ctx, k8sWatchMsg{res: r, op: "list", raws: list.Items, at: time.Now(), gap: gap, kind: oneKind, base: base, far: k8sGapAfter})
		base = false
		listed()
		good, err := w.follow(ctx, api, r, list.Metadata.ResourceVersion)
		if err != nil || ctx.Err() != nil {
			return err
		}
		gap, oneKind = good, true
	}
	return nil
}

// follow reads watch streams from rv on, one after the other: the server ends each after some
// minutes. It returns when the version it is at is too old to go on from, with the time until
// which nothing was missed, or with an error when the connection is gone.
func (w *k8sWatcher) follow(ctx context.Context, api *k8sAPI, r k8sResource, rv string) (good time.Time, err error) {
	good = time.Now()
	fails := 0
	for ctx.Err() == nil {
		q := url.Values{"watch": {"1"}, "allowWatchBookmarks": {"true"}, "timeoutSeconds": {"290"}, "resourceVersion": {rv}}
		began := time.Now()
		body, err := api.stream(ctx, r.path()+"?"+q.Encode())
		if err != nil {
			code := k8sAPICode(err)
			if code == 429 || code >= 500 {
				code = 0
				if fails > 10 {
					return good, nil // it does answer: ask it for the list again
				}
			} else if fails >= 2 {
				if code != 0 {
					return good, nil
				}
				return good, err
			}
			if code != 0 {
				return good, nil // 410, or 403 and 404, which the list tells apart
			}
			fails++
			k8sSleep(ctx, k8sRetryStep)
			if err := api.again(ctx); err != nil && k8sAPICode(err) == 0 && fails >= 2 {
				return good, err
			}
			continue
		}
		expired := w.readWatch(ctx, body, r, &rv, &good)
		body.Close()
		if time.Since(good) < time.Second {
			fails = 0
		} else if fails++; fails > 2 {
			return good, errors.New("the connection to the API server was lost")
		}
		if d := time.Since(began); d < k8sRetryStep {
			k8sSleep(ctx, k8sRetryStep-d) // a server that ends every stream at once is not asked in a loop
		}
		if expired {
			return good, nil
		}
	}
	return good, nil
}

// readWatch takes in one stream until it ends. A stream that breaks is not told apart from one
// that ends: opening the next says whether the server is there.
func (w *k8sWatcher) readWatch(ctx context.Context, body io.Reader, r k8sResource, rv *string, good *time.Time) (expired bool) {
	*good = time.Now()
	br := bufio.NewReaderSize(body, 32<<10)
	for {
		line, err := br.ReadBytes('\n')
		if err != nil {
			if err == io.EOF {
				*good = time.Now()
			}
			return false // half a line is sent again from the version before it
		}
		*good = time.Now()
		w.heard()
		var ev struct {
			Type   string          `json:"type"`
			Object json.RawMessage `json:"object"`
		}
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		if ev.Type == "ERROR" {
			return true // the version it asked for is too old
		}
		var meta struct {
			Metadata struct {
				ResourceVersion string `json:"resourceVersion"`
			} `json:"metadata"`
		}
		json.Unmarshal(ev.Object, &meta)
		op := map[string]string{"ADDED": "add", "MODIFIED": "add", "DELETED": "del"}[ev.Type]
		if op != "" {
			w.send(ctx, k8sWatchMsg{res: r, op: op, raws: []json.RawMessage{ev.Object}, at: *good})
		}
		if meta.Metadata.ResourceVersion != "" {
			*rv = meta.Metadata.ResourceVersion
		}
	}
}

// shows says whether objects of that kind are on the board.
func (w *k8sWatcher) shows(r k8sResource) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, it := range w.items {
		if k8sKindKey(it) == r.kindKey() {
			return true
		}
	}
	return false
}

// sample is the fallback: read everything with kubectl every few seconds until the API server can
// be reached again.
func (w *k8sWatcher) sample(ctx context.Context, why error) {
	ctx, cancel := context.WithCancel(ctx)
	back := make(chan struct{})
	probed := make(chan struct{})
	defer func() { cancel(); <-probed }()
	go func() {
		defer close(probed)
		for ctx.Err() == nil {
			k8sSleep(ctx, k8sProbeEvery)
			if ctx.Err() != nil {
				return
			}
			if api, err := w.t.Connect(ctx); err == nil {
				err = k8sAlive(ctx, api)
				api.close()
				if err == nil {
					close(back)
					return
				}
			}
		}
	}()
	sampling := "Read every " + k8sSampleEvery.String() + " instead of watched: " + k8sPlainErr(why)
	names := []string{}
	for _, r := range k8sWatched {
		if r.Kind != "Event" {
			names = append(names, r.Plural)
		}
	}
	var crs []k8sResource
	var crsAt time.Time
	for ctx.Err() == nil {
		began := time.Now()
		w.mu.Lock()
		gap := w.lastSeen
		w.mu.Unlock()
		// Which custom resources there are: read every half minute, or when a kind is asked for.
		poked := false
		select {
		case <-w.poke:
			poked = true
		default:
		}
		var left []k8sWatchMsg
		if poked || time.Since(crsAt) > k8sDiscoverEvery {
			if now, gone, err := w.sampleKinds(ctx, crs); err == nil {
				crs, left, crsAt = now, gone, time.Now()
			} else if ctx.Err() == nil {
				w.warn("custom resources", "Custom resources are not shown: "+k8sPlainErr(err))
			}
		}
		msgs, unknown, err := w.sampleOnce(ctx, names, crs, gap)
		msgs = append(left, msgs...)
		switch {
		case ctx.Err() != nil:
			return
		case unknown != "":
			// kubectl reads nothing at all when one of the kinds is not served.
			names = slices.DeleteFunc(names, func(n string) bool { return n == unknown })
			continue
		case err != nil:
			w.status("reconnecting", "The cluster does not answer: "+k8sPlainErr(err))
		default:
			for _, m := range msgs {
				w.send(ctx, m)
			}
			w.touch()
			w.status("sampling", sampling)
		}
		select {
		case <-back:
			return
		case <-ctx.Done():
			return
		case <-time.After(k8sMaxDur(k8sSampleEvery-time.Since(began), k8sSampleEvery/2)):
		}
	}
}

var k8sNoSuchKind = regexp.MustCompile(`the server doesn't have a resource type "([\w.\-]+)"`)

// sampleKinds reads which custom resources to sample, and what to do about the ones of was that
// are not among them any more.
func (w *k8sWatcher) sampleKinds(ctx context.Context, was []k8sResource) (now []k8sResource, left []k8sWatchMsg, err error) {
	out, err := w.t.Kubectl(ctx, "get", "customresourcedefinitions", "-o", "json")
	if err != nil {
		return nil, nil, k8sKubectlErr(err)
	}
	known, others, err := k8sReadCRDs([]byte(out))
	if err != nil {
		return nil, nil, errors.New("kubectl's answer cannot be read")
	}
	w.warn("custom resources", "")
	w.setOthers(others)
	now = append(known, w.asked(others)...)
	for _, r := range was {
		switch {
		case slices.Contains(now, r):
		case slices.Contains(others, r):
			left = append(left, k8sWatchMsg{res: r, op: "forget", at: time.Now()})
		default: // its definition is gone, and its objects with it
			left = append(left, k8sWatchMsg{res: r, op: "list", at: time.Now()})
		}
	}
	return now, left, nil
}

// sampleOnce reads the cluster with kubectl. unknown is a kind it refused to know.
func (w *k8sWatcher) sampleOnce(ctx context.Context, names []string, crs []k8sResource, gap time.Time) (msgs []k8sWatchMsg, unknown string, err error) {
	kubectl := func(args ...string) ([]json.RawMessage, error) {
		out, err := w.t.Kubectl(ctx, args...)
		if err != nil {
			return nil, k8sKubectlErr(err)
		}
		var list struct {
			Items []json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal([]byte(out), &list); err != nil {
			return nil, errors.New("kubectl's answer cannot be read")
		}
		return list.Items, nil
	}
	raws, err := kubectl("get", strings.Join(names, ","), "-A", "--ignore-not-found", "-o", "json")
	if err != nil {
		if m := k8sNoSuchKind.FindStringSubmatch(err.Error()); m != nil && slices.Contains(names, m[1]) {
			return nil, m[1], nil
		}
		return nil, "", err
	}
	at := time.Now()
	// Every kind that was asked for is answered, by nothing when it holds nothing.
	byKind := map[k8sResource][]json.RawMessage{}
	for _, r := range k8sWatched {
		if slices.Contains(names, r.Plural) {
			byKind[r] = nil
		}
	}
	sort := func(raws []json.RawMessage) {
		for _, raw := range raws {
			var k struct{ APIVersion, Kind string }
			json.Unmarshal(raw, &k)
			g, v, ok := strings.Cut(k.APIVersion, "/")
			if !ok {
				g, v = "", g
			}
			r := k8sResource{Group: g, Version: v, Kind: k.Kind}
			for b := range byKind {
				if b.Kind == k.Kind && b.Group == g {
					r = b
					break
				}
			}
			byKind[r] = append(byKind[r], raw)
		}
	}
	sort(raws)
	if len(crs) > 0 {
		var cn []string
		for _, r := range crs {
			cn = append(cn, r.key())
		}
		if raws, err := kubectl("get", strings.Join(cn, ","), "-A", "--ignore-not-found", "-o", "json"); err == nil {
			for _, r := range crs {
				byKind[r] = nil
			}
			sort(raws)
		}
	}
	if raws, err := kubectl("get", "events", "-A", "-o", "json"); err == nil {
		sort(raws)
	}
	for r, raws := range byKind {
		msgs = append(msgs, k8sWatchMsg{res: r, op: "list", raws: raws, at: at, gap: gap, far: k8sMaxDur(3*k8sSampleEvery, k8sGapAfter)})
	}
	slices.SortFunc(msgs, func(a, b k8sWatchMsg) int { return strings.Compare(a.res.kindKey(), b.res.kindKey()) })
	return append(msgs, k8sWatchMsg{op: "ready", at: at}), "", nil
}

// k8sKubectlErr keeps the lines of a failed kubectl that say why. The rest of its output can be
// what it did read: Secrets among it.
func k8sKubectlErr(err error) error {
	var why []string
	for _, l := range strings.Split(err.Error(), "\n") {
		l = strings.TrimSpace(l)
		if i := strings.LastIndex(l, ": error: "); i >= 0 {
			l = l[i+2:]
		} else if i := strings.Index(l, "Error from server"); i >= 0 {
			l = l[i:]
		}
		low := strings.ToLower(l)
		if strings.HasPrefix(low, "error") || strings.HasPrefix(low, "unable to") || strings.HasPrefix(low, "the connection") {
			why = append(why, l)
		}
	}
	if len(why) > 0 {
		return errors.New(strings.Join(why, " "))
	}
	if s := err.Error(); !strings.ContainsAny(s, "{\n") {
		return err
	}
	return errors.New("kubectl failed")
}

func (w *k8sWatcher) readMetrics(ctx context.Context, api *k8sAPI) {
	for ctx.Err() == nil {
		w.mu.Lock()
		m := w.moment
		dbOn := w.dbOn && len(w.viewers) > 0
		w.mu.Unlock()
		if m != nil {
			mctx, cancel := context.WithTimeout(ctx, k8sMaxDur(20*time.Second, k8sMetricEvery))
			met, note := k8sReadMetrics(mctx, api, m)
			var db map[string]k8sDBReading
			if dbOn {
				db = w.a.k8sReadDB(mctx, w.t, m)
			}
			cancel()
			if ctx.Err() != nil {
				return
			}
			if met != nil {
				w.j.addSample(*met)
			}
			w.mu.Lock()
			w.metrics, w.metNote, w.db = met, note, db
			w.mu.Unlock()
			w.rebuild(nil)
			k8sSleep(ctx, k8sMetricEvery)
			continue
		}
		k8sSleep(ctx, 500*time.Millisecond)
	}
}

func (w *k8sWatcher) setOthers(o []k8sResource) {
	sort.Slice(o, func(i, j int) bool {
		if o[i].Kind != o[j].Kind {
			return o[i].Kind < o[j].Kind
		}
		return o[i].Group < o[j].Group
	})
	w.mu.Lock()
	defer w.mu.Unlock()
	same := len(o) == len(w.others)
	for i := 0; same && i < len(o); i++ {
		same = o[i] == w.others[i]
	}
	w.others = o
	if !same {
		w.publishKindsLocked()
	}
}

// publishKindsLocked tells viewers which other kinds there are and which are watched.
func (w *k8sWatcher) publishKindsLocked() {
	w.publishLocked(map[string]any{"type": "kinds", "others": w.others, "extra": sortedBoolKeys(w.extra)})
}

// The kinds switched on are kept with the recording, so they are still on after a restart.
func k8sKindsFile(dir string) string { return filepath.Join(dir, "kinds.json") }

func k8sLoadKinds(dir string) map[string]bool {
	out := map[string]bool{}
	var list []string
	if b, err := os.ReadFile(k8sKindsFile(dir)); err == nil && json.Unmarshal(b, &list) == nil {
		for _, k := range list {
			out[k] = true
		}
	}
	return out
}

// warn shows a line above the board under a key; an empty one takes it away.
func (w *k8sWatcher) warn(key, text string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if text == "" {
		delete(w.warnings, key)
		return
	}
	w.warnings[key] = text
}

func (w *k8sWatcher) status(state, text string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.state == state && w.text == text {
		return
	}
	if w.state != state {
		w.since = time.Now()
	}
	w.state, w.text = state, text
	w.publishLocked(map[string]any{"type": "status", "state": state, "text": text, "since": w.since.UnixMilli()})
}

// ---------------------------------------------------------------- applying

// apply takes a batch of messages into the state, writes the journal and sends the update.
func (w *k8sWatcher) apply(batch []k8sWatchMsg) {
	// Decoding is most of the work and needs no lock: joining viewers do not wait for it.
	decoded := make([][]k3dRawItem, len(batch))
	for i, m := range batch {
		if m.res.Kind == "Event" {
			continue
		}
		for _, raw := range m.raws {
			if it, err := k8sKeepItem(raw, m.res.apiVersion(), m.res.Kind); err == nil && it.Metadata.Name != "" && !k8sSkip(&it) {
				decoded[i] = append(decoded[i], it)
			}
		}
	}
	var fresh []k8sNewEntry
	ready := false
	w.mu.Lock()
	for i, m := range batch {
		switch {
		case m.op == "ready":
			ready = true
			fresh = append(fresh, w.applyServed(m)...)
		case m.op == "forget":
			fresh = append(fresh, w.applyForget(m.res.kindKey(), m.at)...)
		case m.op == "list":
			fresh = append(fresh, w.gapOf(m)...)
			fresh = append(fresh, w.applyList(m, decoded[i])...)
		case m.res.Kind == "Event" && m.op == "add": // one that expires has not unhappened
			for _, raw := range m.raws {
				fresh = append(fresh, w.applyEvent(raw, m.at)...)
			}
		case m.op == "add":
			for _, it := range decoded[i] {
				fresh = append(fresh, w.applyItem(it, m.at)...)
			}
		case m.op == "del":
			for _, it := range decoded[i] {
				fresh = append(fresh, w.applyGone(k8sUID(&it), m.at)...)
			}
		}
	}
	first := false
	select {
	case <-w.first:
	default:
		first = true
	}
	if !w.started && !ready {
		// Before the recording has its base, a new object is not something that appeared.
		w.mu.Unlock()
		return
	}
	if !w.started {
		fresh = w.baseEntries(time.Now().UnixMilli())
		w.started = true
	}
	w.mu.Unlock()
	k8sOrder(fresh)
	added := w.j.add(fresh...)
	// The first board waits until every kind has answered: a board without its pods would read as
	// a cluster without pods.
	if ready || !first {
		w.rebuild(added)
	}
	if first && ready {
		close(w.first)
	}
}

// baseEntries is everything that is there when a recording starts.
func (w *k8sWatcher) baseEntries(now int64) (out []k8sNewEntry) {
	for _, uid := range w.uids() {
		it := w.items[uid]
		out = append(out, k8sNewEntry{k8sEntry{T: now, Op: jBase, UID: uid, Kind: it.Kind, Namespace: it.Metadata.Namespace,
			Name: it.Metadata.Name, Tone: k3dStateOf(*it).Tone}, it.Raw})
	}
	for uid, e := range w.events {
		e.seen = now
		w.events[uid] = e
	}
	for _, e := range w.eventList(now) {
		e := e
		out = append(out, k8sNewEntry{k8sEntry{T: now, Op: jEvent, Kind: e.Kind, Namespace: e.Namespace, Name: e.Name, UID: e.ObjUID, Event: &e, Quiet: true}, nil})
	}
	return out
}

func (w *k8sWatcher) uids() []string {
	uids := make([]string, 0, len(w.items))
	for uid := range w.items {
		uids = append(uids, uid)
	}
	sort.Strings(uids)
	return uids
}

// gapOf marks the time before a list in which nobody watched. After an outage every kind brings
// it; it is one line. Clocks are compared as they are on the wall: a laptop that slept did not watch.
func (w *k8sWatcher) gapOf(m k8sWatchMsg) []k8sNewEntry {
	if m.gap.IsZero() || !w.started {
		return nil
	}
	if w.resumed {
		// However short DBCanvas was away, what is found different now was not seen happening.
		w.resumed = false
		m.far = 0
	}
	from, to, far := m.gap.UnixMilli(), m.at.UnixMilli(), m.far.Milliseconds()
	if from >= w.gapFrom-1000 && from <= w.gapTo {
		from = max64(from, w.gapTo)
	}
	if to-from <= far {
		return nil
	}
	e := k8sEntry{T: from, Op: jGap, Until: to, Text: "not watched"}
	if m.kind {
		e.Kind, e.Text = m.res.Kind, m.res.Plural+" were not watched"
	} else {
		w.gapFrom, w.gapTo = from, to
	}
	return []k8sNewEntry{{e, nil}}
}

// applyServed drops what a connection does not bring any more: the objects of an operator whose
// definitions were deleted while nobody watched.
func (w *k8sWatcher) applyServed(m k8sWatchMsg) (out []k8sNewEntry) {
	if m.watched == nil {
		return nil
	}
	kinds := map[string]bool{}
	for _, it := range w.items {
		kinds[k8sKindKey(it)] = true
	}
	for _, k := range sortedBoolKeys(kinds) {
		if m.watched[k] {
			continue
		}
		if m.served[k] {
			out = append(out, w.applyForget(k, m.at)...)
			continue
		}
		for _, uid := range w.uids() {
			if k8sKindKey(w.items[uid]) == k {
				out = append(out, w.applyGone(uid, m.at)...)
			}
		}
	}
	return out
}

// applyForget takes a kind off the board that is no longer asked for. Nothing was deleted, and
// the lines say so.
func (w *k8sWatcher) applyForget(kind string, at time.Time) (out []k8sNewEntry) {
	for _, uid := range w.uids() {
		if k8sKindKey(w.items[uid]) != kind {
			continue
		}
		for _, e := range w.applyGone(uid, at) {
			e.Quiet, e.Text = true, k8sNotFollowed
			out = append(out, e)
		}
	}
	return out
}

// k8sOrder sorts a batch by time without moving what happened at the same moment.
func k8sOrder(e []k8sNewEntry) {
	sort.SliceStable(e, func(i, j int) bool { return e[i].T < e[j].T })
}

func (w *k8sWatcher) applyList(m k8sWatchMsg, items []k3dRawItem) (out []k8sNewEntry) {
	if m.res.Kind == "Event" {
		for _, raw := range m.raws {
			out = append(out, w.applyEvent(raw, m.at)...)
		}
		return out
	}
	seen := map[string]bool{}
	for i := range items {
		seen[k8sUID(&items[i])] = true
	}
	// What went goes first: its successor often has the same name.
	kind := m.res.kindKey()
	var gone []string
	for uid, it := range w.items {
		if !seen[uid] && k8sKindKey(it) == kind {
			gone = append(gone, uid)
		}
	}
	sort.Strings(gone)
	for _, uid := range gone {
		out = append(out, w.applyGone(uid, m.at)...)
	}
	for _, it := range items {
		for _, e := range w.applyItem(it, m.at) {
			if m.base && e.Op == jAdd {
				e.Op, e.By = jBase, ""
			}
			out = append(out, e)
		}
	}
	return out
}

// k8sSkip leaves out what is only a heartbeat or a store: node leases, Helm's release records.
func k8sSkip(it *k3dRawItem) bool {
	switch it.Kind {
	case "Lease":
		return it.Metadata.Namespace == "kube-node-lease"
	case "Secret":
		return strings.HasPrefix(it.Metadata.Name, "sh.helm.release.")
	case "ConfigMap":
		return it.Metadata.Name == "kube-root-ca.crt"
	}
	return false
}

func (w *k8sWatcher) applyItem(it k3dRawItem, at time.Time) []k8sNewEntry {
	uid := k8sUID(&it)
	was := w.items[uid]
	w.items[uid] = &it
	if was == nil {
		e := k8sEntry{T: at.UnixMilli(), Op: jAdd, UID: uid, Kind: it.Kind, Namespace: it.Metadata.Namespace,
			Name: it.Metadata.Name, Tone: k3dStateOf(it).Tone, By: k8sWrittenBy(nil, &it, at)}
		e.ByText = k8sByText(&e, &it)
		return []k8sNewEntry{{e, it.Raw}}
	}
	if was.Metadata.ResourceVersion == it.Metadata.ResourceVersion && it.Metadata.ResourceVersion != "" {
		return nil
	}
	e, ok := k8sChangesOf(was, &it)
	if !ok {
		return nil
	}
	e.T, e.By = at.UnixMilli(), k8sWrittenBy(was, &it, at)
	e.ByText = k8sByText(&e, &it)
	return []k8sNewEntry{{e, it.Raw}}
}

func (w *k8sWatcher) applyGone(uid string, at time.Time) []k8sNewEntry {
	was := w.items[uid]
	if was == nil {
		return nil
	}
	delete(w.items, uid)
	return []k8sNewEntry{{k8sEntry{T: at.UnixMilli(), Op: jDel, UID: uid, Kind: was.Kind, Namespace: was.Metadata.Namespace,
		Name: was.Metadata.Name, WasTone: k3dStateOf(*was).Tone}, nil}}
}

func (w *k8sWatcher) applyEvent(raw json.RawMessage, at time.Time) []k8sNewEntry {
	e, ok := k8sParseEvent(raw)
	if !ok {
		return nil
	}
	e.Message = k8sMaskText(e.Message)
	e.seen = at.UnixMilli()
	line := k8sEntry{T: at.UnixMilli(), Op: jEvent, UID: e.ObjUID, Kind: e.Kind, Namespace: e.Namespace, Name: e.Name, Event: &e}
	line.ByText = k8sByText(&line, nil)
	was, had := w.events[e.UID]
	if had && was.Count == e.Count && was.Last == e.Last {
		return nil
	}
	w.events[e.UID] = e
	line.Quiet = had
	return []k8sNewEntry{{line, nil}}
}

func k8sSortEvents(e []k8sEvent) {
	sort.Slice(e, func(i, j int) bool {
		if e[i].Last != e[j].Last {
			return e[i].Last < e[j].Last
		}
		return e[i].UID < e[j].UID
	})
}

// eventList is the events seen in the hour before now (ms): what a replay of now shows too.
func (w *k8sWatcher) eventList(now int64) []k8sEvent {
	out := make([]k8sEvent, 0, len(w.events))
	for _, e := range w.events {
		if e.seen >= now-k8sEventMemory.Milliseconds() {
			out = append(out, e)
		}
	}
	k8sSortEvents(out)
	return out
}

// snapshot is the moment that is now.
func (w *k8sWatcher) snapshot(at time.Time) *k8sMoment {
	m := &k8sMoment{At: at, Source: "live", Operator: w.t.Operator, Namespace: w.t.Namespace, Metrics: w.metrics, MetricsNote: w.metNote, DB: w.db}
	if w.metrics != nil && at.Sub(w.metrics.At) > k8sMetricsStale {
		m.Metrics = nil // no reading any more: a bar would be of the past
	}
	uids := w.uids()
	m.Items = make([]k3dRawItem, 0, len(uids))
	for _, uid := range uids {
		m.Items = append(m.Items, *w.items[uid])
	}
	// Kept for longer than they are shown, so one the API server lists again is not a new one.
	old := at.Add(-24 * time.Hour).UnixMilli()
	for uid, e := range w.events {
		if e.seen < old {
			delete(w.events, uid)
		}
	}
	m.Events = w.eventList(at.UnixMilli())
	k8sNameOperator(m)
	return m
}

// rebuild derives the board again and sends viewers what is different.
func (w *k8sWatcher) rebuild(added []k8sEntry) {
	if was, m, added := w.buildBoard(added); m != nil {
		w.a.k8sAlarmsCheck(w, was, m, added)
	}
}

func (w *k8sWatcher) buildBoard(added []k8sEntry) (was, m *k8sMoment, all []k8sEntry) {
	w.build.Lock()
	defer w.build.Unlock()
	w.mu.Lock()
	if !w.started {
		w.mu.Unlock()
		return nil, nil, nil
	}
	now := time.Now()
	m = w.snapshot(now)
	was = w.moment
	w.mu.Unlock()

	m.Recent = w.j.all()
	m.MetricHistory = w.j.history()
	b := k8sBuildBoard(m)

	// A database role that moved is a change like any other.
	if was != nil {
		var roles []k8sNewEntry
		for uid, chs := range k8sRoleChanges(k8sRolesOf(was), b.Roles) {
			if it := m.item(uid); it != nil {
				tone := ""
				if o := m.object(uid); o != nil {
					tone = o.Tone
				}
				roles = append(roles, k8sNewEntry{k8sEntry{T: now.UnixMilli(), Op: jMod, UID: uid, Kind: it.Kind, Namespace: it.Metadata.Namespace,
					Name: it.Metadata.Name, Tone: tone, WasTone: tone, Changes: chs}, it.Raw})
			}
		}
		if len(roles) > 0 {
			sort.Slice(roles, func(i, j int) bool { return roles[i].Name < roles[j].Name })
			added = append(added, w.j.add(roles...)...)
			m.Recent = w.j.all()
			b.Operations = k8sOperationsOf(m)
		}
	}

	w.mu.Lock()
	for _, t := range w.warnings {
		b.Warnings = append(b.Warnings, t)
	}
	sort.Strings(b.Warnings)
	w.moment, w.board = m, b
	delta := w.delta(b)
	if was == nil {
		// Who came before the first board gets it whole, and of the lines what was missed since
		// the last recording; the base of a new one is the board itself.
		w.publishLocked(map[string]any{"type": "board", "board": b})
		w.publishLocked(map[string]any{"type": "recording", "recording": w.recordingLocked()})
		delta = map[string]any{}
		if len(added) > 0 && added[0].Op == jBase {
			added = nil
		}
	}
	if len(added) > 0 {
		delta["entries"] = added
	}
	if len(delta) > 0 {
		delta["type"], delta["at"] = "delta", b.At
		w.publishLocked(delta)
		if len(added) > 0 {
			w.publishLocked(map[string]any{"type": "recording", "recording": w.recordingLocked()})
		}
	}
	w.mu.Unlock()
	return was, m, added
}

// all is the whole recording, as a view that is safe to keep: entries never change.
func (j *k8sJournal) all() []k8sEntry {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.entries[:len(j.entries):len(j.entries)]
}

// delta is what is different from what viewers were last sent.
func (w *k8sWatcher) delta(b *k8sBoard) map[string]any {
	out := map[string]any{}
	var changed []json.RawMessage
	seen := map[string]bool{}
	for i := range b.Objects {
		o := &b.Objects[i]
		seen[o.UID] = true
		j, _ := json.Marshal(o)
		if s := string(j); w.sentObj[o.UID] != s {
			w.sentObj[o.UID] = s
			changed = append(changed, j)
		}
	}
	var gone []string
	for uid := range w.sentObj {
		if !seen[uid] {
			gone = append(gone, uid)
			delete(w.sentObj, uid)
		}
	}
	if len(changed) > 0 {
		out["objects"] = changed
	}
	if len(gone) > 0 {
		out["gone"] = gone
	}
	for key, v := range map[string]any{"edges": b.Edges, "notes": b.Notes, "roles": b.Roles, "usage": b.Usage, "nodes": b.Nodes,
		"risks": b.Risks, "volumes": b.Volumes, "operations": b.Operations, "namespaces": b.Namespaces, "kinds": b.Kinds,
		"operator": b.Operator, "operators": b.Operators, "clusterNamespace": b.Namespace, "metricsAt": b.MetricsAt, "metricsNote": b.MetricsNote, "warnings": b.Warnings} {
		j, _ := json.Marshal(v)
		if s := string(j); w.sent[key] != s {
			w.sent[key] = s
			out[key] = json.RawMessage(j)
		}
	}
	return out
}

// ---------------------------------------------------------------- viewers

func (w *k8sWatcher) recordingLocked() k8sRecording {
	from, to := w.j.span()
	r := k8sRecording{From: from, To: to, Entries: len(w.j.all()), Bytes: w.j.size(), Limit: k8sKeepBytes, LimitMs: k8sKeepFor.Milliseconds()}
	w.j.mu.Lock()
	r.Limit, r.LimitMs = w.j.maxSize, w.j.maxAge.Milliseconds()
	if w.j.failed != nil {
		r.Failed = "The recording cannot be written: " + w.j.failed.Error()
	}
	w.j.mu.Unlock()
	if time.Now().Before(w.keepUntil) {
		r.Keep, r.KeepUntil = true, w.keepUntil.UnixMilli()
	}
	return r
}

func (w *k8sWatcher) viewersLocked() []k8sViewer {
	out := []k8sViewer{}
	for _, v := range w.viewers {
		out = append(out, k8sViewer{ID: v.ID, User: v.User, UID: v.UID, View: v.View})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// join adds a viewer and queues it the hello and the board.
func (w *k8sWatcher) join(user string) *k8sViewer {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.nextID++
	v := &k8sViewer{ID: w.nextID, User: user, ch: make(chan []byte, 512)}
	if w.ending {
		close(v.ch) // it connects again, to the next one
		return v
	}
	w.viewers[v.ID] = v
	v.ch <- mustJSON(map[string]any{"type": "hello", "src": w.t.ID, "label": w.t.Label, "you": v.ID, "state": w.state, "text": w.text,
		"since": w.since.UnixMilli(), "recording": w.recordingLocked(), "viewers": w.viewersLocked(), "dbreads": w.dbOn, "others": w.others, "extra": sortedBoolKeys(w.extra)})
	if w.board != nil {
		v.ch <- mustJSON(map[string]any{"type": "board", "board": w.board})
	}
	w.publishLocked(map[string]any{"type": "viewers", "viewers": w.viewersLocked()})
	return v
}

func (w *k8sWatcher) leave(v *k8sViewer) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.viewers[v.ID] == nil {
		return
	}
	delete(w.viewers, v.ID)
	w.idleSince = time.Now()
	w.publishLocked(map[string]any{"type": "viewers", "viewers": w.viewersLocked()})
}

// publishLocked sends one message to every viewer. One that cannot keep up is let go: it connects
// again and starts from a whole board.
func (w *k8sWatcher) publishLocked(msg map[string]any) {
	if len(w.viewers) == 0 {
		return
	}
	b := mustJSON(msg)
	for id, v := range w.viewers {
		select {
		case v.ch <- b:
		default:
			delete(w.viewers, id)
			close(v.ch)
		}
	}
}

// look records what a viewer has open, for the others to see.
func (w *k8sWatcher) look(v *k8sViewer, uid, view string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	v.UID, v.View = uid, view
	w.publishLocked(map[string]any{"type": "viewers", "viewers": w.viewersLocked()})
}

// keep lets the recording go on with nobody watching, or ends that.
func (w *k8sWatcher) keep(on bool, d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if d <= 0 {
		d = k8sKeepDefault
	}
	if d > k8sKeepMax {
		d = k8sKeepMax
	}
	w.keepUntil = time.Time{}
	if on {
		w.keepUntil = time.Now().Add(d)
	}
	// Asked to keep eight hours, it keeps eight hours; the size limit still holds.
	w.j.mu.Lock()
	w.j.maxAge = k8sKeepFor
	if on && d > k8sKeepFor {
		w.j.maxAge = d
	}
	w.j.mu.Unlock()
	_, age := w.j.limits()
	k8sWriteKeep(w.t, w.keepUntil, age)
	w.publishLocked(map[string]any{"type": "recording", "recording": w.recordingLocked()})
}

// k8sKeepOn is what a recording that goes on with nobody watching is told by, beside its files, so
// it goes on after a restart of DBCanvas too.
type k8sKeepOn struct {
	Src   string `json:"src"`
	Until int64  `json:"until"` // ms
	For   int64  `json:"for"`   // how far back it is kept, ms
}

const k8sKeepFile = "keep.json"

func k8sWriteKeep(t k8sWatchTarget, until time.Time, age time.Duration) {
	name := filepath.Join(t.Dir, k8sKeepFile)
	if until.IsZero() {
		os.Remove(name)
		return
	}
	if err := os.WriteFile(name, mustJSON(k8sKeepOn{t.ID, until.UnixMilli(), age.Milliseconds()}), 0o600); err != nil {
		log.Printf("k8s states: %v", err)
	}
}

func k8sReadKeep(dir string) (k k8sKeepOn, ok bool) {
	b, err := os.ReadFile(filepath.Join(dir, k8sKeepFile))
	if err != nil || json.Unmarshal(b, &k) != nil {
		return k, false
	}
	return k, k.Until > 0
}

// k8sResumeKept starts the recordings again that were to go on when DBCanvas stopped.
func (a *App) k8sResumeKept(ctx context.Context) {
	dirs, _ := filepath.Glob(filepath.Join(k8sStatesDir(), "live", "*"))
	for _, d := range dirs {
		k, ok := k8sReadKeep(d)
		if !ok || time.Now().UnixMilli() > k.Until {
			continue
		}
		s, _, err := a.k8sSourceOf(ctx, k.Src)
		if err == nil && s.target != nil && s.target.Dir == d {
			_, err = a.k8sWatch(*s.target)
		}
		if err != nil {
			log.Printf("k8s states: %s is not recorded any more: %v", k.Src, err)
		}
	}
}

func (w *k8sWatcher) setDBReads(on bool) {
	w.mu.Lock()
	w.dbOn = on
	if !on {
		w.db = nil
	}
	w.publishLocked(map[string]any{"type": "dbreads", "on": on})
	w.mu.Unlock()
	if !on {
		w.rebuild(nil)
	}
}

// k8sNotFollowed is the text of a journal line that takes an object off the board because its
// kind is not followed any more, not because it went.
const k8sNotFollowed = "not followed any more"

// watchKind adds a kind outside the operators' own to what is watched, or takes it off. name is
// "<plural>.<group>", one of others.
func (w *k8sWatcher) watchKind(name string, on bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if on == w.extra[name] {
		return
	}
	if on {
		known := false
		for _, r := range w.others {
			known = known || r.key() == name
		}
		if !known {
			return
		}
		w.extra[name] = true
	} else {
		delete(w.extra, name)
	}
	os.WriteFile(k8sKindsFile(w.t.Dir), mustJSON(sortedBoolKeys(w.extra)), 0o600)
	w.publishKindsLocked()
	select {
	case w.poke <- struct{}{}:
	default:
	}
}

// mark writes a line of DBCanvas's own into the journal: a bookmark, a note, an alarm.
func (w *k8sWatcher) mark(e k8sEntry) k8sEntry {
	now := time.Now().UnixMilli()
	// The journal is in time order; a bookmark on an earlier moment says so in Until.
	if e.T > 0 && e.T < now {
		e.Until = e.T
	}
	e.T = now
	out := w.j.add(k8sNewEntry{e, nil})
	if len(out) == 0 {
		return e
	}
	w.mu.Lock()
	w.publishLocked(map[string]any{"type": "delta", "at": time.Now().UTC().Format(time.RFC3339Nano), "entries": out})
	w.mu.Unlock()
	return out[0]
}

// unmark takes a bookmark or a note out again.
func (w *k8sWatcher) unmark(seq int64) error {
	if err := w.j.remove(seq); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.publishLocked(map[string]any{"type": "delta", "at": time.Now().UTC().Format(time.RFC3339Nano), "dropped": []int64{seq}})
	return nil
}

// now is the board and moment as last built, waiting for the first.
func (w *k8sWatcher) now(ctx context.Context) (*k8sMoment, *k8sBoard, error) {
	select {
	case <-w.first:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	case <-time.After(40 * time.Second):
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.idleSince = time.Now()
	if w.board == nil {
		return nil, nil, errors.New(orDefault(w.text, "the cluster could not be read"))
	}
	return w.moment, w.board, nil
}
