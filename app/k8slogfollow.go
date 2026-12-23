package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// k8slogfollow.go: the stream as it is written, over a WebSocket.
//
// One followed log per container. When a container ends, its log is opened again once the board
// shows it running, from the last line that was read: a restart, or a pod that came back under
// the same name, goes on in the same place. What a slow browser cannot take is counted and left
// out, never queued without end.

const (
	k8sFollowBatch = 250 * time.Millisecond
	k8sFollowQueue = 4000
	k8sFollowWait  = 2 * time.Second
	// Rows of the second before the cursor are sent again: another source may have been late.
	k8sFollowBack = 2 * time.Second
)

type k8sFollowLine struct {
	i    int // the source
	ns   int64
	k    int
	text string
}

type k8sFollower struct {
	s       *k8sSource
	q       *k8sLogQuery
	lines   chan k8sFollowLine
	states  chan map[string]any
	dropped atomic.Int64
	wait    time.Duration
}

// timedOut says that nothing was written for so long that the connection was given up.
func k8sTimedOut(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func (f *k8sFollower) say(ctx context.Context, src, state, note string) {
	msg := map[string]any{"type": "source", "src": src, "state": state}
	if note != "" {
		msg["note"] = note
	}
	select {
	case f.states <- msg:
	case <-ctx.Done():
	}
}

// run follows one container until ctx ends.
func (f *k8sFollower) run(ctx context.Context, i int, from int64) {
	src := f.q.Sources[i]
	last, k := from, -1 // the time and place of the last line read
	state := ""
	tell := func(s, note string) {
		if s != state {
			state = s
			f.say(ctx, src.Key, s, note)
		}
	}
	readID := "" // the run that was read to its end
	for ctx.Err() == nil {
		run, pod := k8sContRun{}, (*k3dRawItem)(nil)
		if w := k8sWatchRunning(f.s.ID); w != nil {
			if m, _, err := w.now(ctx); err == nil {
				pod = m.find("Pod", src.NS, src.Pod)
				run = k8sContainerRun(pod, src.Container)
				if pod == nil {
					tell("gone", src.Pod+" is not in the cluster. Its log goes on here if a pod comes back under this name.")
					k8sSleep(ctx, f.wait)
					continue
				}
			}
		}
		if readID != "" && run.Found && (run.ID == readID || run.State != "running") {
			switch {
			case run.State == "terminated":
				tell("ended", src.Container+" in "+src.Pod+" has ended"+map[bool]string{true: ": " + run.Reason, false: ""}[run.Reason != ""]+".")
			case run.State == "waiting":
				tell("waiting", src.Container+" in "+src.Pod+" is waiting to start again"+map[bool]string{true: ": " + run.Reason, false: ""}[run.Reason != ""]+".")
			}
			k8sSleep(ctx, f.wait)
			if run.ID != readID || run.State != "running" {
				continue
			}
			// Running, and yet its log ended: the node cut the stream.
		}
		api, err := f.s.API(ctx)
		if err == nil {
			v := url.Values{"follow": {"true"}}
			if last > 0 {
				v.Set("sinceTime", time.Unix(0, last).UTC().Format(time.RFC3339))
			} else {
				v.Set("tailLines", "1")
			}
			if run.State == "running" {
				tell("following", "")
			}
			body, serr := api.stream(ctx, k8sLogPath(src, v))
			if err = serr; err == nil {
				tell("following", "")
				at, n := int64(0), 0
				_, err = k8sEachLine(body, 1<<62, func(ns int64, text string) bool {
					if ns != at {
						at, n = ns, 0
					} else {
						n++
					}
					if ns < last || (ns == last && n <= k) {
						return true
					}
					last, k = ns, n
					select {
					case f.lines <- k8sFollowLine{i, ns, n, text}:
					case <-ctx.Done():
						return false
					default:
						f.dropped.Add(1)
					}
					return true
				}, func(string) {})
				body.Close()
				readID = run.ID
			}
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil && !k8sTimedOut(err) {
			st, _, text := k8sLogErr(src, err)
			tell(st, text)
			readID = ""
		}
		k8sSleep(ctx, f.wait)
	}
}

// k8sFollowBoard hands on the journal's new entries as rows.
type k8sFollowBoard struct {
	j    *k8sJournal
	q    *k8sLogQuery
	in   func(uid, kind, ns, name string) bool
	seq  int64
	from int64 // ms
}

func (b *k8sFollowBoard) next() (out []*k8sLogRow) {
	if b.j == nil {
		return nil
	}
	for _, e := range b.j.between(b.from, 0) {
		if e.Seq <= b.seq {
			continue
		}
		b.seq, b.from = e.Seq, e.T
		if e.Op == jEvent {
			if !b.q.Events {
				continue
			}
		} else if !b.q.Changes || (e.Quiet && !b.q.Quiet) {
			continue
		}
		if e.Op != jGap && e.UID != "" && !b.in(e.UID, e.Kind, e.Namespace, e.Name) {
			continue
		}
		if r := k8sEntryRow(e); r != nil && b.q.keeps(r) && (b.q.Match == nil || b.q.Match(r.Text) || b.q.Match(r.Name)) {
			out = append(out, r)
		}
	}
	return out
}

func (a *App) handleK8sStreamWS(w http.ResponseWriter, r *http.Request) {
	s, q, ok := a.k8sLogRequest(w, r)
	if !ok {
		return
	}
	if s.target == nil {
		writeErr(w, http.StatusBadRequest, "only a running cluster is followed; read this one with /api/k8sstates/stream")
		return
	}
	wt, err := a.k8sWatch(*s.target)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true, CompressionMode: websocket.CompressionContextTakeover})
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx := c.CloseRead(r.Context())
	// The watcher has a viewer while the stream is open, so it does not stop under it.
	defer wt.hold()()
	who := a.k8sFollowerOf(r)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go who.untilOut(ctx, cancel)
	k8sFollow(ctx, s, q, wt, k8sFollowWait, func(msg any) error {
		wctx, done := context.WithTimeout(ctx, 20*time.Second)
		defer done()
		return c.Write(wctx, websocket.MessageText, who.shown(mustJSON(msg)))
	})
}

// k8sFollow runs a followed stream, handing each message to send until it fails or ctx ends.
func k8sFollow(ctx context.Context, s *k8sSource, q *k8sLogQuery, wt *k8sWatcher, wait time.Duration, send func(any) error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	from := int64(0)
	if q.After > 0 {
		from = q.After - int64(k8sFollowBack)
	}
	f := &k8sFollower{s: s, q: q, lines: make(chan k8sFollowLine, k8sFollowQueue), states: make(chan map[string]any, 2*k8sLogSources), wait: wait}
	keys := []string{}
	readers := make([]*k8sLogReader, len(q.Sources))
	for i, x := range q.Sources {
		keys = append(keys, x.Key)
		readers[i] = &k8sLogReader{name: x.Pod + "/" + x.Container, now: time.Now()}
	}
	if send(map[string]any{"type": "hello", "sources": keys}) != nil {
		return
	}
	if q.TooMany > 0 && send(map[string]any{"type": "note", "code": "too-many", "n": q.TooMany, "text": fmt.Sprintf("The first %d logs are followed.", k8sLogSources)}) != nil {
		return
	}
	board := &k8sFollowBoard{j: wt.j, q: q}
	m, _, _ := wt.now(ctx)
	board.in = k8sLogScope(q, m)
	if from > 0 {
		board.from = from / 1e6
	} else if es := wt.j.all(); len(es) > 0 {
		board.seq, board.from = es[len(es)-1].Seq, es[len(es)-1].T
	}
	for i := range q.Sources {
		if q.Sources[i].Prev {
			continue // a run that is over says nothing more
		}
		go f.run(ctx, i, from)
	}
	tick := time.NewTicker(k8sFollowBatch)
	defer tick.Stop()
	scoped := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case msg := <-f.states:
			if send(msg) != nil {
				return
			}
			continue
		case <-tick.C:
		}
		var rows []*k8sLogRow
		bySrc := make([][]*k8sLogRow, len(q.Sources))
	drain:
		for n := 0; n < k8sFollowQueue; n++ {
			select {
			case l := <-f.lines:
				src := q.Sources[l.i]
				text, cut := k8sCutLine(l.text)
				bySrc[l.i] = append(bySrc[l.i], &k8sLogRow{ID: src.Key + "@" + strconv.FormatInt(l.ns, 10) + "." + strconv.Itoa(l.k), T: float64(l.ns) / 1e6,
					Src: src.Key, Kind: "log", Text: text, Cut: cut, NS: src.NS, Name: src.Pod, ObjKind: "Pod", ns: l.ns})
			default:
				break drain
			}
		}
		for i, rs := range bySrc {
			if len(rs) == 0 {
				continue
			}
			readers[i].fill(rs)
			uid := ""
			if m, _, err := wt.now(ctx); err == nil {
				if p := m.find("Pod", rs[0].NS, rs[0].Name); p != nil {
					uid = k8sUID(p)
				}
			}
			for _, row := range rs {
				row.UID = uid
				if q.keeps(row) && (q.Match == nil || q.Match(row.Text)) {
					rows = append(rows, row)
				}
			}
		}
		if (q.Events || q.Changes) && time.Since(scoped) > 10*time.Second && q.Scope == "related" {
			scoped = time.Now() // pods come back with other uids
			if m, _, err := wt.now(ctx); err == nil {
				board.in = k8sLogScope(q, m)
			}
		}
		rows = append(rows, board.next()...)
		if len(rows) > 0 {
			sort.SliceStable(rows, func(i, j int) bool { return rows[i].ns < rows[j].ns })
			if send(map[string]any{"type": "rows", "rows": rows}) != nil {
				return
			}
		}
		if n := f.dropped.Swap(0); n > 0 {
			if send(map[string]any{"type": "note", "code": "dropped", "n": n, "text": fmt.Sprintf("%d %s left out: more is written than can be followed. Load the page again to read them.", n, plural(int(n), "line was", "lines were"))}) != nil {
				return
			}
		}
	}
}

// hold counts as a viewer for as long as it is held, without being sent anything.
func (w *k8sWatcher) hold() (release func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.holds++
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.holds--
		w.idleSince = time.Now()
	}
}
