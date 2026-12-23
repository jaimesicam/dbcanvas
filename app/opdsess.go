package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// opdsess.go: the session of one operator under Delve, shared by everybody who looks at it.
//
// One goroutine, loop, owns the operator's execution. It is the only one that lets it run, and so
// the only one that knows why it stopped: a trace marker (read, run on), a stop marker (stay), or
// a request of ours (halt, do it, run on). Everything else asks it through with(). Delve serves one
// blocking command at a time and answers nothing else meanwhile, which is why a second owner would
// deadlock rather than merely race.
//
// What the session owes the cluster is unchanged: a stopped operator manages nothing. It is never
// left stopped with nobody watching. Leaving clears the markers on the server and runs it; an idle
// stop resumes itself; and the watchdog in the pod (k3ddebug.go) covers the death of DBCanvas.

const (
	opdIdleDefault = 5 * time.Minute
	opdGrace       = 20 * time.Second
	opdStackDepth  = 100
	opdKeepStops   = 200
	opdLogKeep     = 1000
	opdLongStop    = time.Minute // a stop longer than this is written to Activity
)

const (
	opdWatching  = "watching"
	opdDetached  = "detached"
	opdAttaching = "attaching"
	opdRunning   = "running"
	opdStopped   = "stopped"
)

var errOpdRunning = errors.New("the operator is running: pause it or wait for a stop")
var errOpdDetached = errors.New("not attached to the operator's debugger")

type opdLine struct {
	At   int64  `json:"at"`
	Kind string `json:"kind"` // info | warn | error | output
	Text string `json:"text"`
	By   string `json:"by,omitempty"`
}

type opdViewer struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	You  bool   `json:"you,omitempty"`
}

// opdOp is a request to the loop. fn runs while the operator is halted. resume, when set, says how
// it goes on afterwards; stay keeps it stopped.
type opdOp struct {
	fn   func(ctx context.Context, c *dlvClient) (*opdRun, error)
	stop bool // only makes sense while stopped
	done chan error
}

// opdRun is one resumption: a Delve command, and what to make of the next halt.
type opdRun struct {
	cmd   string // continue | next | step | stepOut
	why   string // for the state: "stepping over"
	g     int64  // the goroutine a step is for
	from  string // function and line the step left, for the skip list
	line  int
	skips int
	depth int          // how deep the goroutine was when the step began
	chase bool         // a marker cut the step short: it is finished by hand
	back  []opdValue   // what the function that was left returned
	temp  []*opdMarker // removed at the next stop
	last  bool         // nobody waits for the next halt: the loop ends once it runs
	// at is asked at the next stop; true lets the operator run on.
	at func(ctx context.Context, c *dlvClient, st *dlvState, stop *opdStop) *opdRun
}

type opdBP struct {
	m  *opdMarker
	bp dlvBreakpoint
}

type opdSession struct {
	a   *App
	src string

	mu     sync.Mutex
	tgt    k3dDebugTarget
	cli    *dlvClient
	ops    chan opdOp
	status string
	level  string
	detail string
	vers   string

	markers []*opdMarker // in the order they were placed
	armed   map[int]*opdBP
	groups  map[string]bool

	stop     *opdStop
	stops    []*opdStop
	stopN    int
	stoppedD time.Duration
	halts    []opdSpan // when it was stopped, the last hundred
	refs     map[int]*opdRefV
	refN     int
	book     *opdSecretBook                       // secret values seen at this stop
	deep     map[int][]opdValue                   // by frame, loaded for a search
	cache    map[int]*opdFrameValues              // by frame, of the current stop
	lastVals map[string][]opdValue                // by function: the previous stop's
	ran      map[string]map[int]map[string]string // inline values: function instance -> line -> name -> text
	stopPC   uint64                               // where the goroutine of the stop stands
	reset    bool                                 // a breakpoint was placed at this stop
	leftAt   map[string]int                       // the line of the last stop, by function instance
	edits    []opdEdit
	undone   []opdEdit

	allowCalls  bool
	stopOnPanic bool
	stopOnError bool
	autoSnap    int
	autoSnapped map[string]bool
	autoSnapAt  time.Time
	idleAfter   time.Duration
	idleTimer   *time.Timer
	resumeAt    time.Time
	graceTimer  *time.Timer
	restTimer   *time.Timer
	skip        []string

	tracer     opdTracer
	budget     *opdBudget
	tripped    string
	floor      opdFloor // of the loop alone
	trippedOff []string
	trippedIn  []string  // the groups of those
	tellLate   bool      // the count of hits is told in a moment
	backAt     time.Time // when they are switched on again
	pausedUS   int64
	setupUS    int64
	told       time.Time     // when the cost was last sent
	lastHit    map[int64]int // goroutine -> the breakpoint it was last read at
	hits       uint64
	started    time.Time
	watcher    *opdWatcher
	unwatch    func()
	ix         *opdSourceIndex
	ctls       []opdController
	fnCache    map[string][]string
	places     map[string]opdAddrs         // function -> addresses in this binary
	objOf      map[int64]string            // goroutine -> object, forgotten when its pass ends
	passHits   map[int64]map[string]uint64 // goroutine -> marker -> hits, likewise

	snaps []*opdSnapshot
	dial  func(ctx context.Context) (*dlvClient, error) // a test's debugger

	submu   sync.Mutex
	subs    map[string]*opdSub
	order   []string
	driver  string
	nextSub int
	log     []opdLine
}

type opdSub struct {
	ch         chan []byte
	name, user string
}

type opdEdit struct {
	name, was, now string
	scope          dlvScope
	expr           string
	addr           uint64
	typ            string
	value          dlvVariable // as it is now
}

func opdSrcOf(t k3dDebugTarget) string { return fmt.Sprintf("live:%d/%s", t.StackID, t.FrameID) }

// opdSessionFor returns the source's session, made on first use. It outlives its viewers: the
// markers and what was recorded are worth keeping.
func (a *App) opdSessionFor(src string, t k3dDebugTarget) *opdSession {
	n := &opdSession{a: a, src: src, tgt: t, status: opdWatching, level: "watch", armed: map[int]*opdBP{},
		groups: map[string]bool{"step": true, "api": true, "db": true, "exec": true, "reads": false},
		refs:   map[int]*opdRefV{}, cache: map[int]*opdFrameValues{}, lastVals: map[string][]opdValue{},
		ran: map[string]map[int]map[string]string{}, leftAt: map[string]int{}, idleAfter: opdIdleDefault, autoSnapped: map[string]bool{},
		subs: map[string]*opdSub{}, fnCache: map[string][]string{}, places: map[string]opdAddrs{}, objOf: map[int64]string{}}
	n.skip = opdSkipDefaults(t.Operator)
	got, loaded := a.debugSessions.LoadOrStore(src, n)
	s := got.(*opdSession)
	if loaded {
		s.retarget(t)
	}
	return s
}

// retarget tells a session what its operator is now: made debuggable, back on its release build, or
// deployed again as another version. It says whether that changed anything.
func (s *opdSession) retarget(t k3dDebugTarget) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cli != nil || s.tgt == t {
		return false
	}
	s.tgt = t
	s.ix, s.ctls, s.fnCache, s.places = nil, nil, map[string][]string{}, map[string]opdAddrs{}
	return true
}

// opdRetarget looks at a source's record again and tells its session, whose viewers may have been
// there since before the change.
func (a *App) opdRetarget(ctx context.Context, src string) {
	v, ok := a.debugSessions.Load(src)
	if !ok || a.store == nil {
		return
	}
	ks, _, err := a.k8sSourceOf(ctx, src)
	if err != nil {
		return
	}
	t, _ := a.opdTargetOf(ks)
	if s := v.(*opdSession); s.retarget(t) {
		s.publish()
		go s.prepareLater()
	}
}

// k3dDebugForget drops a stack's sessions when its clusters are destroyed.
func (a *App) k3dDebugForget(stackID int64) {
	prefix := fmt.Sprintf("live:%d/", stackID)
	a.debugSessions.Range(func(k, v any) bool {
		if key, _ := k.(string); strings.HasPrefix(key, prefix) {
			s := v.(*opdSession)
			s.detach("the stack was destroyed", "")
			s.mu.Lock()
			un := s.unwatch
			s.watcher, s.unwatch = nil, nil
			if s.restTimer != nil {
				s.restTimer.Stop()
			}
			s.mu.Unlock()
			if un != nil {
				un()
			}
			a.debugSessions.Delete(k)
			// Their pages connect again: to the new cluster's session, or to nothing.
			s.submu.Lock()
			for id := range s.subs {
				s.dropLocked(id)
			}
			s.submu.Unlock()
		}
		return true
	})
}

// ---------------------------------------------------------------- viewers

// join adds a viewer. user is who it is, name how it is shown: a script says so behind the name.
func (s *opdSession) join(user, name string) (id string, ch <-chan []byte) {
	s.submu.Lock()
	// Room for the whole log so far: what does not fit is dropped, and the state comes after it.
	sub := &opdSub{ch: make(chan []byte, 256+len(s.log)), name: name, user: user}
	s.nextSub++
	id = fmt.Sprintf("v%d", s.nextSub)
	s.subs[id] = sub
	s.order = append(s.order, id)
	if s.driver == "" {
		s.driver = id
	}
	for _, l := range s.log {
		sub.ch <- mustJSON(map[string]any{"type": "log", "line": l})
	}
	s.submu.Unlock()
	s.mu.Lock()
	if s.graceTimer != nil {
		s.graceTimer.Stop()
		s.graceTimer = nil
	}
	w := s.watcher
	s.mu.Unlock()
	// What the operator wrote before: it writes only when something changes.
	if w != nil {
		if l := w.LogBetween(0, math.MaxInt64, "", ""); len(l) > 0 {
			// By its id: it may have been cut off since, and its channel closed.
			s.pushTo(id, map[string]any{"type": "oplog", "lines": l[max(0, len(l)-1000):], "all": true})
		}
	}
	s.publish()
	return id, sub.ch
}

func (s *opdSession) dropLocked(id string) {
	if sub := s.subs[id]; sub != nil {
		delete(s.subs, id)
		close(sub.ch)
	}
	s.order = slices.DeleteFunc(s.order, func(x string) bool { return x == id })
	if s.driver == id {
		s.driver = ""
		if len(s.order) > 0 {
			s.driver = s.order[0]
		}
	}
}

func (s *opdSession) leave(id string) {
	s.submu.Lock()
	s.dropLocked(id)
	left := len(s.subs)
	s.submu.Unlock()
	if left > 0 {
		s.publish()
		return
	}
	s.mu.Lock()
	stopped, attached := s.status == opdStopped, s.cli != nil
	if s.graceTimer != nil {
		s.graceTimer.Stop()
	}
	if attached && !stopped {
		s.graceTimer = time.AfterFunc(opdGrace, func() {
			if s.viewers() == 0 {
				s.detach("nobody is watching", "")
			}
		})
	}
	s.mu.Unlock()
	if attached && stopped {
		s.detach("the last viewer left while the operator was stopped", "")
	}
	s.restLater()
}

func (s *opdSession) viewers() int {
	s.submu.Lock()
	defer s.submu.Unlock()
	return len(s.subs)
}

func (s *opdSession) take(id string) {
	s.submu.Lock()
	name := ""
	if sub := s.subs[id]; sub != nil {
		s.driver, name = id, sub.name
	}
	s.submu.Unlock()
	if name != "" {
		s.logf("info", name, "took over driving")
	}
	s.publish()
}

func (s *opdSession) drives(id string) bool {
	s.submu.Lock()
	defer s.submu.Unlock()
	return s.driver == id || s.driver == ""
}

// heldFrom refuses somebody without a place in the session, a plain request, while another person
// holds the operator stopped.
func (s *opdSession) heldFrom(user string) error {
	s.mu.Lock()
	stopped := s.stop != nil
	s.mu.Unlock()
	s.submu.Lock()
	defer s.submu.Unlock()
	if d := s.subs[s.driver]; stopped && d != nil && d.user != user {
		return fmt.Errorf("%s has stopped the operator and is stepping through it: wait until it runs, or take over on the page", d.name)
	}
	return nil
}

func (s *opdSession) push(v any) { s.pushEach(func(string) any { return v }) }

func (s *opdSession) pushEach(f func(id string) any) {
	s.submu.Lock()
	defer s.submu.Unlock()
	for id, sub := range s.subs {
		select {
		case sub.ch <- mustJSON(f(id)):
		default:
			s.dropLocked(id) // it cannot keep up; its page connects again
		}
	}
}

func (s *opdSession) logf(kind, by, format string, args ...any) {
	l := opdLine{At: time.Now().UnixMilli(), Kind: kind, By: by, Text: k8sMaskText(fmt.Sprintf(format, args...))}
	s.submu.Lock()
	s.log = append(s.log, l)
	if len(s.log) > opdLogKeep {
		s.log = slices.Clone(s.log[len(s.log)-opdLogKeep:])
	}
	s.submu.Unlock()
	s.push(map[string]any{"type": "log", "line": l})
}

func (s *opdSession) notice(tone, format string, args ...any) {
	s.push(map[string]any{"type": "notice", "tone": tone, "text": fmt.Sprintf(format, args...)})
}

// ---------------------------------------------------------------- state

type opdTraceState struct {
	On        bool     `json:"on"`
	PausedUS  int64    `json:"pausedUs"`
	Hits      uint64   `json:"hits"`
	SharePct  float64  `json:"sharePct"`
	BudgetPct float64  `json:"budgetPct"`
	Tripped   string   `json:"tripped,omitempty"`
	Off       []string `json:"off,omitempty"` // groups that lost a marker to the budget
	Markers   int      `json:"markers"`       // armed now, the ready-made ones too
	SetupUS   int64    `json:"setupUs"`       // placing and removing markers, apart from the hits
}

type opdState struct {
	Status      string          `json:"status"`
	Level       string          `json:"level"`
	Detail      string          `json:"detail,omitempty"`
	Reason      string          `json:"reason,omitempty"`
	Stop        *opdStop        `json:"stop"`
	Stops       []opdStop       `json:"stops"`
	Markers     []opdMarker     `json:"markers"`
	Groups      map[string]bool `json:"groups"`
	Trace       opdTraceState   `json:"trace"`
	IdleSeconds int             `json:"idleSeconds"`
	ResumeAt    int64           `json:"resumeAt,omitempty"`
	StoppedMs   int64           `json:"stoppedMs"`
	AllowCalls  bool            `json:"allowCalls"`
	StopOnPanic bool            `json:"stopOnPanic"`
	StopOnError bool            `json:"stopOnError"`
	AutoSnap    int             `json:"autoSnapshotSec"`
	Queues      []opdQueue      `json:"queues"`
	Halted      []string        `json:"halted,omitempty"`
	Viewers     []opdViewer     `json:"viewers"`
	Driver      string          `json:"driver"`
	Saved       int             `json:"saved"`
	Target      k3dDebugTarget  `json:"target"`
	Version     string          `json:"version,omitempty"`
	Skip        []string        `json:"skip"`
	CanUndo     bool            `json:"canUndo"`
	CanStep     bool            `json:"canStep"` // the operator runs under Delve
}

func (s *opdSession) state() opdState {
	s.mu.Lock()
	st := opdState{Status: s.status, Level: s.level, Detail: s.detail, Stops: []opdStop{}, Markers: []opdMarker{}, Groups: map[string]bool{},
		IdleSeconds: int(s.idleAfter / time.Second), StoppedMs: s.stoppedD.Milliseconds(), AllowCalls: s.allowCalls,
		StopOnPanic: s.stopOnPanic, StopOnError: s.stopOnError, AutoSnap: s.autoSnap, Target: s.tgt, Version: s.vers,
		Skip: append([]string{}, s.skip...), CanUndo: len(s.edits) > 0, CanStep: s.tgt.Status == "listening"}
	for k, v := range s.groups {
		st.Groups[k] = v
	}
	st.Trace = opdTraceState{On: s.level != "watch" && s.cli != nil, PausedUS: s.pausedUS, Hits: s.hits, Tripped: s.tripped, SetupUS: s.setupUS}
	for _, b := range s.armed {
		if b.m.Kind == "trace" {
			st.Trace.Markers++
		}
	}
	if s.tripped != "" {
		st.Trace.Off = slices.Clone(s.trippedIn)
	}
	if s.budget != nil {
		st.Trace.SharePct, st.Trace.BudgetPct = s.budget.Share(time.Now())*100, math.Round(s.budget.Limit()*1000)/10
	}
	for _, m := range s.markers {
		if m.Group == "" || strings.HasPrefix(m.Group, "recipe:") {
			st.Markers = append(st.Markers, *m)
			if s.cli == nil && !m.Off {
				st.Saved++
			}
		}
	}
	if s.stop != nil {
		c := *s.stop
		st.Stop, st.Reason = &c, c.Reason
		if !s.resumeAt.IsZero() {
			st.ResumeAt = s.resumeAt.UnixMilli()
		}
		st.StoppedMs += time.Now().UnixMilli() - c.At
		for _, ct := range s.ctls {
			st.Halted = append(st.Halted, orDefault(ct.Label, ct.Name))
		}
	}
	for _, x := range s.stops {
		c := opdStop{N: x.N, At: x.At, Until: x.Until, Reason: x.Reason, Detail: x.Detail, Marker: x.Marker, By: x.By, Kept: x.Kept, Goroutine: x.Goroutine}
		if len(x.Frames) > 0 {
			c.Frames = x.Frames[:1]
		}
		st.Stops = append(st.Stops, c)
	}
	w := s.watcher
	s.mu.Unlock()
	st.Queues = []opdQueue{}
	if w != nil {
		if q := w.Queues(); q != nil {
			st.Queues = q
		}
	}
	s.submu.Lock()
	st.Driver = s.driver
	for _, id := range s.order {
		st.Viewers = append(st.Viewers, opdViewer{ID: id, Name: s.subs[id].name})
	}
	s.submu.Unlock()
	return st
}

func (s *opdSession) publish() {
	st := s.state()
	vs := st.Viewers
	s.pushEach(func(id string) any {
		c := st
		c.Viewers = slices.Clone(vs)
		for i := range c.Viewers {
			c.Viewers[i].You = c.Viewers[i].ID == id
		}
		return map[string]any{"type": "state", "state": c}
	})
}

// ---------------------------------------------------------------- watching

// watch follows the operator without touching it. It is what every level has beneath it.
func (s *opdSession) watch(src *k8sSource) error {
	s.mu.Lock()
	have, old := false, s.unwatch
	if s.watcher != nil && s.unwatch != nil {
		select {
		case <-s.watcher.done: // it ended by itself: the cluster was down
			s.watcher, s.unwatch = nil, nil
		default:
			have = true
		}
	}
	s.mu.Unlock()
	s.restLater()
	if have {
		return nil
	}
	if old != nil {
		old()
	}
	w, err := s.a.opdWatcherFor(src)
	if err != nil {
		return err
	}
	un := w.Subscribe(func(kind string, v any) {
		switch kind {
		case "pass":
			s.push(map[string]any{"type": "pass", "pass": v})
			if p, ok := v.(*opdPass); ok {
				s.maybeAutoSnap(p)
			}
		case "passes":
			var m map[string]any
			if json.Unmarshal(mustJSON(v), &m) != nil || m == nil {
				return
			}
			m["type"] = "passes"
			s.push(m)
		case "oplog":
			s.push(map[string]any{"type": "oplog", "lines": v})
		case "queues":
			s.push(map[string]any{"type": "queues", "queues": v})
			s.autoSnapQueues()
		}
	})
	s.mu.Lock()
	if s.unwatch != nil {
		s.mu.Unlock()
		un()
		return nil
	}
	s.watcher, s.unwatch = w, un
	s.mu.Unlock()
	return nil
}

// opdHeldMost is longer than anything that is done at one halt takes.
var opdHeldMost = 2 * time.Minute

// opdHealthEvery is how often the debugger is asked whether it is there while the operator runs, and
// how long it may take to say so.
var opdHealthEvery = 10 * time.Second

const opdNoAnswer = "the debugger stopped answering, so its connection was given up. The operator is let go, or started again, within about two minutes. Attach again then"

// opdRest is how long a session goes on that nobody looks at: a script may be between two requests.
var opdRest = 2 * time.Minute

// restLater lets everything go once nobody has looked or asked for a while: the debugger, and the
// watcher, which ends by itself when nobody listens. The markers and the stops stay.
func (s *opdSession) restLater() {
	if s.viewers() > 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.restTimer != nil {
		s.restTimer.Reset(opdRest)
		return
	}
	s.restTimer = time.AfterFunc(opdRest, func() {
		if s.viewers() > 0 {
			return // the last one to leave calls again
		}
		s.mu.Lock()
		attached := s.cli != nil || s.status == opdAttaching
		s.mu.Unlock()
		if attached {
			s.detach("nobody is watching", "") // calls again
			return
		}
		s.mu.Lock()
		un := s.unwatch
		s.watcher, s.unwatch = nil, nil
		s.mu.Unlock()
		if un != nil {
			un()
		}
	})
}

// prepare reads the operator's source once: the reconcile map, the return statements, the tags.
func (s *opdSession) prepare(ctx context.Context) {
	s.mu.Lock()
	t, have := s.tgt, s.ctls != nil
	s.mu.Unlock()
	if have {
		return
	}
	ix, err := s.a.opdSources(ctx, t)
	if err != nil {
		s.logf("warn", "", "the operator's source could not be read: %v", err)
	}
	ctls := opdControllersOf(t.Operator, t.OperatorVer, ix)
	if ctls == nil {
		ctls = []opdController{}
	}
	s.mu.Lock()
	s.ix, s.ctls = ix, ctls
	s.mu.Unlock()
}

// ---------------------------------------------------------------- attach, detach

func (s *opdSession) attach(ctx context.Context, by string) error {
	// On its own time: a page closed halfway must not leave Delve half set up.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	s.a.opdRetarget(ctx, s.src)
	s.mu.Lock()
	if s.cli != nil {
		s.mu.Unlock()
		return nil
	}
	if s.status == opdAttaching {
		s.mu.Unlock()
		return errors.New("already attaching")
	}
	t := s.tgt
	if t.Status != "listening" {
		s.mu.Unlock()
		return errors.New("this operator does not run under the debugger: use Make debuggable first")
	}
	s.status, s.detail = opdAttaching, ""
	s.mu.Unlock()
	s.publish()
	fail := func(err error) error {
		s.mu.Lock()
		s.status, s.detail, s.level = opdDetached, err.Error(), "watch"
		s.mu.Unlock()
		s.logf("error", by, "%v", err)
		s.publish()
		return err
	}
	s.prepare(ctx)
	c, addr, err := s.connect(ctx, t)
	if err != nil {
		return fail(err)
	}
	vctx, vc := context.WithTimeout(ctx, 15*time.Second)
	st, err := c.state(vctx)
	vc()
	if err != nil {
		c.Close()
		return fail(fmt.Errorf("the debugger at %s did not answer: %w", addr, err))
	}
	// Given up halfway, it must not stay halted.
	giveUp := func(err error) error {
		c.send("Command", map[string]any{"name": "continue"})
		c.Close()
		return fail(err)
	}
	// Halted by somebody else (an editor, or a session that died), it is taken over from there. An
	// operator that has just started is let run by its own command line a moment after Delve
	// listens, so a halt counts only when it still holds a little later.
	for still, i := 0, 0; still < 2; i++ {
		if i > 60 {
			return giveUp(errors.New("the operator could not be halted to set the markers"))
		}
		if st.Running {
			if wait, err := c.send("Command", map[string]any{"name": "halt"}); err == nil {
				go wait(ctx, nil)
			}
			still = 0
		} else {
			still++
		}
		time.Sleep(40 * time.Millisecond)
		if st, err = c.state(ctx); err != nil {
			return giveUp(err)
		}
	}
	t0 := time.Now()
	for i := 0; i < 5; i++ {
		c.state(ctx)
	}
	rtt := time.Since(t0) / 5
	budget, vers := opdBudgetFor(rtt), ""
	if v, err := c.version(ctx); err == nil {
		vers, _, _ = strings.Cut(strings.TrimPrefix(v, "Version: "), "\n")
	}
	old, _ := c.listBreakpoints(ctx)
	for _, b := range old {
		if b.ID > 0 {
			c.clearBreakpoint(ctx, b.ID)
		}
	}
	s.mu.Lock()
	s.cli, s.status, s.armed, s.vers = c, opdRunning, map[int]*opdBP{}, vers
	s.ops = make(chan opdOp)
	s.started = time.Now() // what the budget took off stays off until setLevel says otherwise
	s.pausedUS, s.hits, s.setupUS = 0, 0, 0
	if s.budget == nil { // what somebody set stays for the next attach
		s.budget = newOpdBudget()
		s.budget.SetMax(budget)
	}
	s.budget.Reset()
	s.tracer = newOpdTracer(opdTraceDeps{Target: t, Sources: s.ix, Controllers: s.ctls, Watcher: s.watcher,
		Live: s.live, OnPass: s.onPass, Funcs: s.funcs})
	s.objOf, s.lastHit, s.passHits = map[int64]string{}, map[int64]int{}, map[int64]map[string]uint64{}
	ops := s.ops
	s.mu.Unlock()
	go s.loop(c, ops)
	n, err := s.arm(ctx)
	s.restLater() // attached for a script, or for a page that was closed meanwhile
	if err != nil {
		s.publish()
		return err
	}
	if budget > opdBudgetShare && s.budget.Limit() == budget {
		s.logf("info", "", "an answer from the debugger takes %.1f ms on the way here, and every marker waits for one, so the markers may cost %s %% of the operator's time instead of %s",
			float64(rtt.Microseconds())/1000, opdTraceNum(budget*100), opdTraceNum(opdBudgetShare*100))
	}
	s.logf("info", by, "attached to the operator's debugger (Delve %s, answers in %.1f ms); %d markers armed", vers, float64(rtt.Microseconds())/1000, n)
	s.publish()
	return nil
}

func (s *opdSession) connect(ctx context.Context, t k3dDebugTarget) (*dlvClient, string, error) {
	if s.dial != nil {
		c, err := s.dial(ctx)
		return c, "the test's address", err
	}
	addr, err := s.a.k3dDebugDialAddr(ctx, t)
	if err != nil {
		return nil, "", err
	}
	c, err := dlvDial(ctx, s.a.stackDial(t.StackID, t.ServerID), addr)
	if err != nil {
		return nil, addr, fmt.Errorf("the debugger does not answer at %s: %w", addr, err)
	}
	return c, addr, nil
}

func (s *opdSession) onPass(p *opdPass) {
	s.mu.Lock()
	w := s.watcher
	if p.DurMs >= 0 {
		delete(s.objOf, p.Goroutine)
	} else {
		delete(s.passHits, p.Goroutine) // counted until the next pass begins: its return is still this one
	}
	s.mu.Unlock()
	if w != nil {
		w.Traced(p) // it tells the viewers
	} else {
		s.push(map[string]any{"type": "pass", "pass": opdLightPass(p)})
	}
	if p.DurMs >= 0 {
		// A cut pass comes a moment after the detach; of a stack that is destroyed nothing is written.
		if s.a.opdLive(s.src) == s {
			go s.a.opdKeepPass(s.src, p, false)
		}
	} else {
		s.maybeAutoSnap(p)
	}
}

// opdLightPass leaves out what a list does not show.
func opdLightPass(p *opdPass) *opdPass {
	c := *p
	c.Steps, c.Calls, c.Log, c.Chain, c.By, c.Story = nil, nil, nil, nil, nil, ""
	return &c
}

// funcs lists the binary's functions, kept: Delve walks all of them each time. Only called while
// the operator is halted (from arm, or from the tracer's Hit).
func (s *opdSession) funcs(filter string) []string {
	s.mu.Lock()
	got, ok := s.fnCache[filter]
	c := s.cli
	s.mu.Unlock()
	if ok || c == nil {
		return got
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	fs, err := c.functions(ctx, filter)
	if err != nil {
		return nil
	}
	s.mu.Lock()
	s.fnCache[filter] = fs
	s.mu.Unlock()
	return fs
}

// live reads an object as it is in the API server now.
func (s *opdSession) live(ctx context.Context, ref opdObjRef) (map[string]any, error) {
	if s.a.store == nil {
		return nil, errors.New("no cluster")
	}
	src, _, err := s.a.k8sSourceOf(ctx, s.src)
	if err != nil {
		return nil, err
	}
	return s.a.opdLiveObject(ctx, src, ref)
}

// detach takes every marker off the server and lets the operator run, then goes. The markers stay
// in the session and are armed again by the next attach.
func (s *opdSession) detach(why, by string) {
	s.mu.Lock()
	c := s.cli
	s.mu.Unlock()
	if c == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// In one go: between two requests a stop, or the end of a step, could halt it again.
	err := s.do(ctx, false, func(ctx context.Context, c *dlvClient) (*opdRun, error) {
		s.disarmAll(ctx, c)
		c.call(ctx, "CancelNext", map[string]any{}, nil)
		return &opdRun{cmd: "continue", last: true}, nil // a request that comes after it must not halt it again
	})
	if err == nil { // Delve reads in order: once it answers this, it has let the operator go
		if st, serr := c.state(ctx); serr == nil && !st.Running {
			err = errors.New("the operator did not go on")
		}
	}
	s.mu.Lock()
	if s.cli != c { // it was lost meanwhile, and said so
		s.mu.Unlock()
		return
	}
	s.cli = nil
	s.endStopLocked()
	s.stopIdleLocked()
	if s.graceTimer != nil {
		s.graceTimer.Stop()
		s.graceTimer = nil
	}
	s.status, s.detail, s.level = opdDetached, "", "watch"
	s.mu.Unlock()
	c.Close()
	if err != nil {
		s.logf("warn", by, "detached (%s), but the markers could not be cleared: %v. The watchdog in the pod clears them within ten seconds", why, err)
	} else {
		s.logf("info", by, "detached (%s): the markers are off and the operator is running", why)
	}
	s.publish()
	s.restLater()
}

// lost is the end of a connection nobody asked for.
func (s *opdSession) lost(c *dlvClient, why string) {
	c.Close()
	s.mu.Lock()
	live := s.cli == c
	if live {
		s.cli = nil
		s.endStopLocked()
		s.status, s.detail, s.level = opdDetached, why, "watch"
		s.stopIdleLocked()
	}
	s.mu.Unlock()
	if live {
		s.logf("warn", "", "%s", why)
		s.publish()
		s.restLater()
	}
}

func (s *opdSession) setLevel(ctx context.Context, level, by string) error {
	switch level {
	case "watch":
		s.detach("back to Watch", by)
		s.mu.Lock()
		s.level, s.status = "watch", opdWatching
		s.mu.Unlock()
		s.publish()
		return nil
	case "trace", "step":
	default:
		return fmt.Errorf("the levels are watch, trace and step, not %q", level)
	}
	s.mu.Lock()
	was, attached := s.level, s.cli != nil
	s.level = level
	if s.tripped != "" { // asked to go on after the budget stopped it
		was = ""
		s.untripLocked()
		s.budget.Reset()
	}
	s.mu.Unlock()
	if !attached {
		if err := s.attach(ctx, by); err != nil {
			s.mu.Lock()
			if s.cli == nil && s.status != opdAttaching { // refused: nothing is traced or stepped
				s.level = "watch"
			}
			s.mu.Unlock()
			s.publish()
			return err
		}
		return nil
	}
	if was != level {
		_, err := s.arm(ctx)
		s.mu.Lock()
		held := s.stop != nil
		s.mu.Unlock()
		if err == nil && held && level == "trace" { // Trace lets the operator run
			err = s.step(ctx, by, "continue")
		}
		s.publish()
		return err
	}
	return nil
}

// ---------------------------------------------------------------- the loop

// do hands one request to the loop. stop: it only makes sense while the operator is stopped.
func (s *opdSession) do(ctx context.Context, stop bool, fn func(context.Context, *dlvClient) (*opdRun, error)) error {
	s.mu.Lock()
	c, ops := s.cli, s.ops
	s.mu.Unlock()
	if c == nil {
		return errOpdDetached
	}
	op := opdOp{fn: fn, stop: stop, done: make(chan error, 1)}
	select {
	case ops <- op:
	case <-c.Done():
		return errOpdDetached
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-op.done:
		return err
	case <-c.Done():
		return errOpdDetached
	case <-ctx.Done():
		return ctx.Err()
	}
}

// with runs fn while the operator is halted, and leaves it as it was: running or stopped.
func (s *opdSession) with(ctx context.Context, fn func(context.Context, *dlvClient) error) error {
	return s.do(ctx, false, func(ctx context.Context, c *dlvClient) (*opdRun, error) { return nil, fn(ctx, c) })
}

// atStop runs fn only while the operator is stopped.
func (s *opdSession) atStop(ctx context.Context, fn func(context.Context, *dlvClient) error) error {
	s.touch()
	return s.do(ctx, true, func(ctx context.Context, c *dlvClient) (*opdRun, error) { return nil, fn(ctx, c) })
}

func (s *opdSession) loop(c *dlvClient, ops chan opdOp) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		st  dlvState
		err error
	}
	// A halt goes out in order with the rest: one that arrived late would stop the next resumption,
	// and look like somebody else's.
	halt := func() {
		if wait, err := c.send("Command", map[string]any{"name": "halt"}); err == nil {
			go wait(ctx, nil)
		}
	}
	// Whoever asked is answered once the operator has been told to go on: a detach closes the
	// connection next, and would otherwise leave it halted.
	type answer struct {
		op  opdOp
		err error
	}
	var owed []answer
	settle := func() {
		for _, x := range owed {
			x.op.done <- x.err
		}
		owed = nil
	}
	s.floor = opdFloor{}
	run := &opdRun{cmd: "continue"}
	for {
		if run == nil { // stopped: wait for somebody to say how to go on
			settle()
			select {
			case op := <-ops:
				guard := time.AfterFunc(opdHeldMost, func() { c.Close() })
				octx, oc := context.WithTimeout(ctx, 30*time.Second)
				next, err := op.fn(octx, c)
				if err == nil && next != nil && next.cmd != "" {
					s.stepOff(octx, c)
				}
				oc()
				guard.Stop()
				owed = append(owed, answer{op, err})
				if errors.Is(err, context.DeadlineExceeded) && !c.answers(ctx) {
					settle()
					s.lost(c, opdNoAnswer)
					return
				}
				if err == nil && next != nil {
					run = next
					s.resumed(run)
				}
			case <-c.Done():
				s.lost(c, "the debugger connection ended: the operator pod may have restarted")
				return
			}
			continue
		}
		res := make(chan result, 1)
		ran := time.Now()
		in := map[string]any{"name": run.cmd}
		if run.cmd != "continue" {
			in["ReturnInfoLoadConfig"] = opdLoadFrame // what a function left on the way returned
		}
		wait, err := c.send("Command", in)
		if err != nil {
			res <- result{err: err}
		} else {
			go func() {
				var out struct{ State dlvState }
				err := wait(ctx, &out)
				res <- result{out.State, err}
			}()
		}
		settle()
		if run.last {
			return
		}
		var r result
		var asked []opdOp
		again := time.NewTicker(time.Second)
		health := time.NewTicker(opdHealthEvery)
		alive, unwell := make(chan bool, 1), 0
	wait:
		for {
			select {
			case r = <-res:
				break wait
			case <-again.C:
				if len(asked) > 0 { // a halt that came too early to be seen
					halt()
				}
			case <-health.C: // a debugger that hangs looks like an operator that runs
				go func() { alive <- c.answers(ctx) }()
				health.Stop()
			case ok := <-alive:
				if unwell++; ok {
					unwell = 0
				}
				if unwell < 2 {
					health.Reset(opdHealthEvery)
					continue
				}
				again.Stop()
				for _, op := range asked {
					op.done <- errOpdDetached
				}
				s.lost(c, opdNoAnswer)
				return
			case op := <-ops:
				if op.stop {
					op.done <- errOpdRunning
					continue
				}
				asked = append(asked, op)
				if len(asked) == 1 {
					halt()
				}
			case <-c.Done():
				again.Stop()
				health.Stop()
				for _, op := range asked {
					op.done <- errOpdDetached
				}
				s.lost(c, "the debugger connection ended: the operator pod may have restarted")
				return
			}
		}
		again.Stop()
		health.Stop()
		var changed *opdStop
		missed := false
		if r.err != nil {
			if st, stop, ok := s.watchMissed(ctx, c, r.err); ok {
				r, changed, missed = result{st: st}, stop, true
			}
		}
		if r.err != nil || r.st.Exited {
			why := "the operator process ended: its pod is being replaced"
			if r.err != nil && !opdEnded(r.err) {
				why = "the debugger refused to go on: " + r.err.Error()
			} else if err := s.startAgain(ctx, c); err == nil {
				why = "the operator process ended by itself and was started again: its log says why. Attach again to go on"
			} else {
				// Without its debugger the container ends too, and Kubernetes starts both again.
				dctx, dc := context.WithTimeout(ctx, 5*time.Second)
				c.call(dctx, "Detach", map[string]any{"Kill": true}, nil)
				dc()
				why = "the operator process ended by itself: Kubernetes starts it again. Attach again in a moment"
			}
			for _, op := range asked {
				op.done <- errors.New(why)
			}
			s.lost(c, why)
			return
		}
		// Should anything here never come to an end, the connection is given up: the watchdog beside
		// the operator lets it run when nobody is connected, and as long as somebody is it waits.
		guard := time.AfterFunc(opdHeldMost, func() { c.Close() })
		t0 := time.Now()
		if run.cmd == "continue" && len(asked) == 0 && !missed {
			s.floor.add(t0.Sub(ran))
		}
		stop, next := s.halted(ctx, c, &r.st, run, len(asked) > 0 || missed)
		if changed != nil {
			stop, next = changed, nil
		}
		for _, op := range asked {
			if next != nil && next.last {
				owed = append(owed, answer{op, errOpdDetached})
				continue
			}
			octx, oc := context.WithTimeout(ctx, 30*time.Second)
			n, err := op.fn(octx, c)
			oc()
			switch {
			case err != nil || n == nil:
			case n.cmd != "":
				next, stop = n, nil
			case stop == nil: // asked to stay: a pause, unless a marker was reached at that moment
				stop, next = &opdStop{Reason: "pause", Detail: n.why}, nil
			}
			owed = append(owed, answer{op, err})
		}
		if stop != nil {
			next = s.stopped(ctx, c, &r.st, stop, run)
			guard.Stop()
			if next != nil {
				run = next
				continue
			}
			run = nil
			continue
		}
		// It stood still too while its answer came here and while ours goes back.
		s.addPaused(time.Since(t0)+s.floor.cost(c.way()), len(asked) == 0)
		guard.Stop()
		if next == nil {
			next = &opdRun{cmd: "continue", temp: run.temp, at: run.at, why: run.why}
		}
		run = next
	}
}

// stepOff takes the goroutine off the place where it stopped when a marker was set there since. Delve
// passes over the breakpoint it halted at, not over one that was set anew under it, by a changed rule
// or a run to the same line: the operator would stop again without having moved.
func (s *opdSession) stepOff(ctx context.Context, c *dlvClient) {
	s.mu.Lock()
	fresh, pc := s.reset, s.stopPC
	s.reset, s.stopPC = false, 0
	on := false
	for _, b := range s.armed {
		on = on || b.m.Watch == "" && pc != 0 && (b.bp.Addr == pc || slices.Contains(b.bp.Addrs, pc))
	}
	s.mu.Unlock()
	if fresh && on {
		c.command(ctx, "stepInstruction", nil)
	}
}

// opdEnded says that the program is gone, by itself or killed.
func opdEnded(err error) bool {
	return strings.Contains(err.Error(), "has exited") || strings.Contains(err.Error(), "no such process")
}

// startAgain runs the operator anew after its process ended. Delve stays when that happens, so the
// container looks healthy and nothing else would bring the operator back.
func (s *opdSession) startAgain(ctx context.Context, c *dlvClient) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := c.call(ctx, "Restart", map[string]any{}, nil); err != nil {
		return err
	}
	bps, _ := c.listBreakpoints(ctx)
	for _, b := range bps {
		if b.ID > 0 {
			c.clearBreakpoint(ctx, b.ID)
		}
	}
	_, err := c.send("Command", map[string]any{"name": "continue"})
	time.Sleep(200 * time.Millisecond) // it is on its way before the connection goes
	return err
}

// halted looks at why the operator came to a halt. It returns the stop to stay at, or how to go on.
func (s *opdSession) halted(ctx context.Context, c *dlvClient, st *dlvState, run *opdRun, ours bool) (*opdStop, *opdRun) {
	var stop *opdStop
	any := false
	way := s.floor.cost(c.way())
	for i := range st.Threads {
		th := &st.Threads[i]
		if th.Breakpoint == nil {
			continue
		}
		any = true
		s.mu.Lock()
		b := s.armed[th.Breakpoint.ID]
		tr := s.tracer
		// Halted by us before it had moved off a marker it was read at: the same hit, not another.
		again := ours && s.lastHit[th.GoroutineID] == th.Breakpoint.ID
		if len(s.lastHit) > 5000 { // goroutines come and go, and their numbers are never used again
			clear(s.lastHit)
		}
		s.lastHit[th.GoroutineID] = th.Breakpoint.ID
		s.mu.Unlock()
		if again {
			continue
		}
		if b == nil {
			if th.Breakpoint.ID < 0 { // Delve's own: a panic nobody recovered, a fatal error
				stop = &opdStop{Reason: "panic", Detail: strings.TrimPrefix(th.Breakpoint.Name, "runtime-"), Goroutine: th.GoroutineID}
			}
			continue
		}
		if b.m.twin != nil && tr != nil {
			g := th.GoroutineID
			tr.Hit(ctx, s.hit(ctx, c, b.m.twin, th, g))
		}
		if !s.wanted(ctx, c, b, th) {
			continue
		}
		var changed *opdStop
		if b.m.Watch != "" {
			if changed = s.watchHit(ctx, c, b.m, th); changed == nil {
				continue
			}
		}
		s.mu.Lock()
		b.m.Hits++
		s.hits++
		if s.passHits[th.GoroutineID] == nil {
			s.passHits[th.GoroutineID] = map[string]uint64{}
		}
		s.passHits[th.GoroutineID][b.m.ID]++
		s.mu.Unlock()
		if b.m.Kind == "trace" {
			t := time.Now()
			if tr != nil {
				g := th.GoroutineID
				tr.Hit(ctx, s.hit(ctx, c, b.m, th, g))
				tr.Paused(g, time.Since(t)+way)
				way = 0 // once for all that were reached together
			}
			continue
		}
		if stop == nil && changed != nil {
			stop = changed
		} else if stop == nil {
			stop = &opdStop{Reason: opdStopReason(b.m), Marker: b.m.ID, Goroutine: th.GoroutineID, Detail: b.m.Label}
			if b.m.Return {
				stop.Returned = s.results(ctx, c, th.GoroutineID)
			}
		}
	}
	for _, w := range st.WatchOutOfScope {
		if stop == nil {
			stop = &opdStop{Reason: "watch", Detail: "the function that holds " + w.WatchExpr + " returned, so it is not watched any more"}
		}
		s.forgetBP(w.ID)
	}
	if stop != nil {
		return stop, nil
	}
	if run.g != 0 {
		if st.NextInProgress { // a marker another goroutine reached, or our own halt: the step goes on
			n := *run
			n.cmd = "continue"
			return nil, &n
		}
		return s.chaseStep(ctx, c, run, any || ours)
	}
	if any || ours {
		return nil, nil
	}
	// Nobody here asked for it: an editor on the published port, or dlv by hand.
	return &opdStop{Reason: "pause", Detail: "another debugger halted the operator"}, nil
}

// chaseStep ends a step. Delve gives a step up when its goroutine reaches any breakpoint, and with
// trace markers in the operator that is most steps; so the way to where the step was going is walked
// here: out of what was called, and on from there.
func (s *opdSession) chaseStep(ctx context.Context, c *dlvClient, run *opdRun, cut bool) (*opdStop, *opdRun) {
	done := &opdStop{Reason: "step", Goroutine: run.g}
	if !cut && !run.chase || run.depth == 0 {
		return done, nil
	}
	fr, err := c.stacktrace(ctx, run.g, opdStackDepth, nil)
	if err != nil || len(fr) == 0 {
		return done, nil
	}
	n := *run
	n.chase = true
	deep, same := len(fr), fr[0].fn() == run.from && fr[0].Line == run.line
	switch {
	case run.why == "stepOut":
		if deep < run.depth {
			return done, nil
		}
		if deep == run.depth && s.atReturn(fr[0]) {
			// At the return itself the results are in place; Delve would look for them where they
			// were when the function was entered.
			n.back = s.results(ctx, c, run.g)
		}
		n.cmd = "stepOut"
	case deep > run.depth:
		if run.why == "stepIn" && deep == run.depth+1 {
			return done, nil // that is where it was going
		}
		n.cmd = "stepOut"
	case deep < run.depth || !same:
		if cut && deep == run.depth && s.atReturn(fr[0]) {
			n.cmd = "next" // a return marker of this very function: over it
			break
		}
		return done, nil
	case run.why == "stepIn":
		n.cmd = "step"
	default:
		n.cmd = "next"
	}
	return nil, &n
}

// results reads what a function returns, at one of its return instructions.
func (s *opdSession) results(ctx context.Context, c *dlvClient, g int64) []opdValue {
	args, err := c.args(ctx, dlvScope{GoroutineID: g}, opdLoadFrame)
	if err != nil {
		return nil
	}
	return s.readAll(slices.DeleteFunc(args, func(v dlvVariable) bool { return v.Flags&16 == 0 }))
}

// atReturn says whether the place is one of the return markers.
func (s *opdSession) atReturn(f dlvStackframe) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range s.armed {
		if b.m.Return && slices.Contains(b.bp.Addrs, f.PC) {
			return true
		}
	}
	return false
}

func (s *opdSession) hit(ctx context.Context, c *dlvClient, m *opdMarker, th *dlvThread, g int64) opdHit {
	return opdHit{Marker: m, Thread: th, At: time.Now(), G: g,
		Eval: func(expr string, cfg dlvLoadConfig) (dlvVariable, error) {
			return c.eval(ctx, dlvScope{GoroutineID: g}, expr, cfg)
		},
		Stack: func(depth int) ([]dlvStackframe, error) { return c.stacktrace(ctx, g, depth, nil) },
		Args:  func(cfg dlvLoadConfig) ([]dlvVariable, error) { return c.args(ctx, dlvScope{GoroutineID: g}, cfg) }}
}

func opdStopReason(m *opdMarker) string {
	switch {
	case m.Watch != "":
		return "watch"
	case m.Group == "error":
		return "error"
	case m.Group == "panic":
		return "panic"
	}
	return "marker"
}

// stopped settles at a halt: reads the stack, tells everybody. It returns a run when the resumption
// that led here wants to go on (a step into code nobody means, a pass that was to be finished).
func (s *opdSession) stopped(ctx context.Context, c *dlvClient, st *dlvState, stop *opdStop, run *opdRun) *opdRun {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if st.NextInProgress {
		c.call(ctx, "CancelNext", map[string]any{}, nil) // something else stopped the step
	}
	if stop.Goroutine == 0 && st.SelectedGoroutine != nil {
		stop.Goroutine = st.SelectedGoroutine.ID
	}
	if stop.Goroutine == 0 && st.CurrentThread != nil {
		stop.Goroutine = st.CurrentThread.GoroutineID
	}
	if stop.Reason == "pause" && stop.Goroutine <= 0 {
		stop.Goroutine = s.busiest(ctx, c)
	}
	if stop.Goroutine > 0 && (st.SelectedGoroutine == nil || st.SelectedGoroutine.ID != stop.Goroutine) {
		c.command(ctx, "switchGoroutine", map[string]any{"goroutineID": stop.Goroutine})
	}
	frames, err := c.stacktrace(ctx, stop.Goroutine, opdStackDepth, nil)
	if err != nil {
		s.logf("warn", "", "the stack could not be read: %v", err)
	}
	stop.At = time.Now().UnixMilli()
	s.mu.Lock()
	s.book = nil
	s.mu.Unlock()
	stop.Frames = opdRealFrames(s.frames(frames))
	if stop.Reason == "panic" && stop.Marker != "" {
		stop.Detail = opdPanicOf(stop.Frames)
	}
	stop.Cut = len(frames) > 0 && !frames[len(frames)-1].Bottom && len(frames) >= opdStackDepth
	if stop.Reason == "step" && len(stop.Frames) > 0 {
		if n := s.skipped(run, stop.Frames[0]); n != nil {
			return n
		}
	}
	if stop.Reason == "step" || run.cmd != "continue" {
		if th := st.CurrentThread; th != nil && len(th.ReturnValues) > 0 {
			stop.Returned = s.readAll(th.ReturnValues)
		}
		if run.back != nil {
			stop.Returned = run.back
		}
	}
	for _, m := range run.temp {
		s.removeBP(ctx, c, m)
	}
	s.mu.Lock()
	if m := s.markerLocked(stop.Marker); m != nil && m.Kind == "once" {
		s.markers = slices.DeleteFunc(s.markers, func(x *opdMarker) bool { return x == m })
		s.mu.Unlock()
		s.removeBP(ctx, c, m)
		s.mu.Lock()
	}
	tr := s.tracer
	s.mu.Unlock()
	if tr != nil {
		tr.StopInPass(stop.Goroutine)
		stop.Since = tr.SinceStop()
	}
	if stop.Since == nil {
		stop.Since = []opdCall{}
	}
	if run.at != nil {
		if n := run.at(ctx, c, st, stop); n != nil {
			return n
		}
	}
	stop.Pass = s.passCard(ctx, c, stop, frames)
	s.mu.Lock()
	s.stopN++
	stop.N, stop.By = s.stopN, ""
	s.stop, s.status = stop, opdStopped
	s.reset, s.stopPC = false, 0
	if len(frames) > 0 {
		s.stopPC = frames[0].PC
	}
	s.stops = append(s.stops, stop)
	if len(s.stops) > opdKeepStops {
		s.stops = slices.Delete(s.stops, 0, 1)
	}
	s.refs, s.cache, s.edits = map[int]*opdRefV{}, map[int]*opdFrameValues{}, nil
	s.undone = nil
	s.deep = map[int][]opdValue{}
	s.armIdleLocked()
	if s.watcher != nil {
		s.watcher.Halted(stop.At)
	}
	s.mu.Unlock()
	where := "a place with no source"
	if len(stop.Frames) > 0 {
		f := stop.Frames[0]
		where = fmt.Sprintf("%s (%s:%d)", opdShort(f.Name), f.File, f.Line)
	}
	s.logf("info", "", "stopped (%s) at %s", stop.Reason, where)
	s.recordLines(ctx, c, stop)
	s.mu.Lock()
	told := *stop
	s.mu.Unlock()
	s.push(map[string]any{"type": "stop", "stop": &told})
	s.publish()
	return nil
}

// resumed closes the current stop and tells everybody.
func (s *opdSession) resumed(run *opdRun) {
	s.mu.Lock()
	d := s.endStopLocked()
	tr := s.tracer
	s.status = opdRunning
	s.stopIdleLocked()
	stop := s.stops[max(0, len(s.stops)-1):]
	s.mu.Unlock()
	if tr != nil {
		tr.Stood(d)
	}
	if d > opdLongStop && len(stop) > 0 {
		s.a.opdLongStop(s, stop[0], d)
	}
	s.publish()
}

// saveOpenLocked puts what was read at this stop into it: the values of the innermost function that was
// looked at.
func (s *opdSession) saveOpenLocked() {
	at := -1
	for i := range s.cache {
		if at < 0 || i < at {
			at = i
		}
	}
	if s.stop != nil && at >= 0 {
		f := s.cache[at]
		s.stop.Values, s.stop.ValuesOf = append(append([]opdValue{}, f.args...), f.locals...), at
	}
}

// watched notes what a watched expression was at this stop.
func (s *opdSession) watched(v opdValue) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stop == nil {
		return
	}
	s.stop.Watches = append(slices.DeleteFunc(slices.Clone(s.stop.Watches), func(o opdValue) bool { return o.Expr == v.Expr }), v)
}

func (s *opdSession) endStopLocked() (d time.Duration) {
	if s.stop == nil {
		return 0
	}
	now := time.Now().UnixMilli()
	d = time.Duration(now-s.stop.At) * time.Millisecond
	s.stop.Until = now
	s.stoppedD += d
	if s.halts = append(s.halts, opdSpan{s.stop.At, now}); len(s.halts) > 100 {
		s.halts = slices.Delete(s.halts, 0, 1)
	}
	if s.watcher != nil {
		s.watcher.Stopped(s.stoppedD.Milliseconds())
		s.watcher.Halted(0)
	}
	s.saveOpenLocked()
	if s.stop.Kept { // kept while it lasted: now its end and the values that were opened are known
		c := *s.stop
		go s.a.opdKeepStop(s.src, &c, true)
	}
	for i, f := range s.cache {
		if i < len(s.stop.Frames) {
			s.lastVals[s.stop.Frames[i].Name] = append(append([]opdValue{}, f.args...), f.locals...)
		}
	}
	s.stop, s.resumeAt = nil, time.Time{}
	return d
}

func (s *opdSession) addPaused(d time.Duration, hit bool) {
	s.mu.Lock()
	if hit {
		s.pausedUS += d.Microseconds()
	} else {
		s.setupUS += d.Microseconds()
	}
	b := s.budget
	tell := hit && time.Since(s.told) > 2*time.Second
	if tell {
		s.told = time.Now()
	}
	late := hit && !tell && !s.tellLate
	if late {
		s.tellLate = true
	}
	s.mu.Unlock()
	if tell {
		go s.publish()
	}
	if late { // hits come in bursts: what the last of them came to is told as well
		time.AfterFunc(2*time.Second, func() {
			s.mu.Lock()
			s.tellLate = false
			s.told = time.Now()
			s.mu.Unlock()
			s.publish()
		})
	}
	if b == nil || !hit {
		return
	}
	// Counted before the budget takes its own lock: state() asks the budget while it holds the
	// session's, and each would wait for the other for good.
	counts := s.hitCounts()
	off, says := b.Hit(time.Now(), d, func() map[string]uint64 { return counts })
	if len(off) == 0 {
		return
	}
	s.mu.Lock()
	back := b.Back()
	at := time.Now().Add(back)
	s.backAt = at
	says += " " + opdBackSays(back)
	s.tripped, s.trippedOff = says, append(s.trippedOff, off...)
	for _, b := range s.armed {
		if slices.Contains(off, b.m.ID) && b.m.Group != "" && !slices.Contains(s.trippedIn, b.m.Group) {
			s.trippedIn = append(s.trippedIn, b.m.Group)
		}
	}
	for _, m := range s.markers {
		if slices.Contains(off, m.ID) {
			m.Off = true
		}
	}
	s.mu.Unlock()
	s.logf("warn", "", "%s", says)
	s.notice("warn", "%s", says)
	time.AfterFunc(back, func() { s.markersBack(at) })
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		s.with(ctx, func(ctx context.Context, c *dlvClient) error {
			for _, id := range off {
				s.mu.Lock()
				var ms []*opdMarker
				for _, b := range s.armed {
					if b.m.ID == id {
						ms = append(ms, b.m)
					}
				}
				s.mu.Unlock()
				for _, m := range ms {
					s.mu.Lock()
					m.Off = true
					s.mu.Unlock()
					s.removeBP(ctx, c, m)
				}
			}
			return nil
		})
		s.publish()
	}()
}

func (s *opdSession) hitCounts() map[string]uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]uint64{}
	for _, b := range s.armed {
		if b.m.Kind == "trace" {
			out[b.m.ID] = b.m.Hits
		}
	}
	return out
}

// ---------------------------------------------------------------- idle

func (s *opdSession) armIdleLocked() {
	s.stopIdleLocked()
	if s.idleAfter <= 0 {
		return
	}
	s.resumeAt = time.Now().Add(s.idleAfter)
	s.idleTimer = time.AfterFunc(s.idleAfter, func() {
		s.mu.Lock()
		due := s.stop != nil && !s.resumeAt.IsZero() && !time.Now().Before(s.resumeAt.Add(-50*time.Millisecond))
		after := s.idleAfter
		s.mu.Unlock()
		if !due {
			return
		}
		s.logf("warn", "", "nobody touched a stopped operator for %s, so it runs again: a stopped operator manages nothing", after)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := s.do(ctx, true, func(context.Context, *dlvClient) (*opdRun, error) { return &opdRun{cmd: "continue"}, nil }); err != nil {
			s.logf("error", "", "it could not be resumed: %v", err)
		}
	})
}

func (s *opdSession) stopIdleLocked() {
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
	s.resumeAt = time.Time{}
}

// touch says somebody is still there. It never shortens a countdown somebody made longer.
func (s *opdSession) touch() {
	s.mu.Lock()
	if s.stop != nil && s.idleAfter > 0 && time.Until(s.resumeAt) < s.idleAfter {
		s.armIdleLocked()
	}
	s.mu.Unlock()
}

func (s *opdSession) more(d time.Duration) {
	s.mu.Lock()
	if s.stop != nil && s.idleAfter > 0 {
		left := time.Until(s.resumeAt) + d
		was := s.idleAfter
		s.idleAfter = left
		s.armIdleLocked()
		s.idleAfter = was
	}
	s.mu.Unlock()
	s.publish()
}

func (s *opdSession) setIdle(sec int) {
	s.mu.Lock()
	s.idleAfter = time.Duration(sec) * time.Second
	if s.stop != nil {
		s.armIdleLocked()
	}
	s.mu.Unlock()
	s.publish()
}

// ---------------------------------------------------------------- markers

func opdMarkerID(m opdMarker) string {
	at := ""
	if m.Return {
		at = "@return"
	}
	switch {
	case m.Watch != "":
		return "watch:" + m.Watch
	case m.Func != "":
		return "fn:" + m.Func + at
	}
	return fmt.Sprintf("src:%s:%d", m.File, m.Line)
}

func (s *opdSession) markerLocked(id string) *opdMarker {
	if id == "" {
		return nil
	}
	for _, m := range s.markers {
		if m.ID == id {
			return m
		}
	}
	return nil
}

// setMarkers adds markers or changes the ones with the same id.
func (s *opdSession) setMarkers(ctx context.Context, by string, set []opdMarker) error {
	for i := range set {
		m := &set[i]
		m.File = strings.TrimPrefix(strings.TrimSpace(m.File), "/")
		if m.Func == "" && m.Watch == "" && (m.File == "" || m.Line <= 0) {
			return errors.New("a marker needs a function, or a file and a line")
		}
		if m.Kind == "" {
			m.Kind = "stop"
		}
		if !slices.Contains([]string{"stop", "trace", "once"}, m.Kind) {
			return fmt.Errorf("a marker is stop, trace or once, not %q", m.Kind)
		}
		s.mu.Lock()
		allow := s.allowCalls
		s.mu.Unlock()
		for _, e := range append([]string{m.Cond}, m.Exprs...) {
			if !allow && k3dDebugLooksLikeCall(e) {
				return fmt.Errorf("%q calls a function, which runs code in the operator: allow function calls first", e)
			}
		}
		if m.ID == "" {
			m.ID = opdMarkerID(*m)
		}
		m.By, m.Verified, m.Message = by, false, ""
	}
	s.mu.Lock()
	var changed []*opdMarker
	for _, m := range set {
		m := m
		if i := slices.IndexFunc(s.markers, func(x *opdMarker) bool { return x.ID == m.ID }); i >= 0 {
			// Another one in its place: the loop may be reading the old one at this moment.
			m.Hits, m.twin = s.markers[i].Hits, s.markers[i].twin
			s.markers[i] = &m
			changed = append(changed, &m)
		} else {
			s.markers = append(s.markers, &m)
			changed = append(changed, &m)
		}
	}
	attached := s.cli != nil
	s.mu.Unlock()
	var err error
	if attached {
		err = s.with(ctx, func(ctx context.Context, c *dlvClient) error {
			for _, m := range changed {
				s.removeBP(ctx, c, m)
				if !s.place(ctx, c, m) && m.Watch != "" && !m.Off {
					// Of no use later either: the value belongs to a function that runs now.
					s.mu.Lock()
					s.markers = slices.DeleteFunc(s.markers, func(o *opdMarker) bool { return o == m })
					s.mu.Unlock()
					return fmt.Errorf("%s cannot be watched: %s", m.Watch, m.Message)
				}
			}
			s.refill(ctx, c)
			return nil
		})
	}
	s.touch()
	s.publish()
	return err
}

func (s *opdSession) unmark(ctx context.Context, ids []string, all bool) error {
	s.mu.Lock()
	var gone []*opdMarker
	s.markers = slices.DeleteFunc(s.markers, func(m *opdMarker) bool {
		if all && m.Group == "" || slices.Contains(ids, m.ID) {
			gone = append(gone, m)
			return true
		}
		return false
	})
	attached := s.cli != nil
	s.mu.Unlock()
	var err error
	if attached && len(gone) > 0 {
		err = s.with(ctx, func(ctx context.Context, c *dlvClient) error {
			for _, m := range gone {
				s.removeBP(ctx, c, m)
			}
			s.refill(ctx, c)
			return nil
		})
	}
	s.touch()
	s.publish()
	return err
}

// plan is every marker the level, the groups and the switches ask for. A marker placed by hand wins
// over a ready-made one at the same place.
func (s *opdSession) plan() []*opdMarker {
	s.mu.Lock()
	level, tr, ctls := s.level, s.tracer, s.ctls
	groups := map[string]bool{}
	for k, v := range s.groups {
		groups[k] = v
	}
	mine := slices.Clone(s.markers)
	onPanic, onError := s.stopOnPanic, s.stopOnError
	off := map[string]bool{}
	for _, id := range s.trippedOff {
		off[id] = true
	}
	s.mu.Unlock()
	if level == "watch" {
		return nil
	}
	have := map[string]bool{}
	for _, m := range mine {
		// One that stops leaves the ready-made one in: they share the place, and the pass is read too.
		have[m.ID] = !m.Off && m.Kind == "trace"
	}
	var steps []opdStep
	for _, ct := range ctls {
		steps = append(steps, ct.Steps...)
	}
	out := mine
	if tr != nil {
		for _, m := range tr.Markers(groups, steps) {
			m := m
			m.Kind = "trace"
			m.ID = orDefault(m.ID, opdMarkerID(m))
			if !have[m.ID] && !off[m.ID] {
				out = append(out, &m)
			}
		}
	}
	if level == "step" && onPanic {
		out = append(out, &opdMarker{ID: "panic", Kind: "stop", Func: "runtime.gopanic", Group: "panic", Label: "a panic"})
	}
	if level == "step" && onError {
		for _, ct := range ctls {
			if ct.Reconcile == "" {
				continue
			}
			out = append(out, &opdMarker{ID: "error:" + ct.Name, Kind: "stop", Func: ct.Reconcile, Return: true, Group: "error", Label: ct.Label + " returned an error"})
		}
	}
	return out
}

// arm places the plan, a few markers per halt, so that the operator runs in between.
func (s *opdSession) arm(ctx context.Context) (n int, err error) {
	var plan []*opdMarker
	if err = s.with(ctx, func(ctx context.Context, c *dlvClient) error {
		s.disarmAll(ctx, c)
		plan = s.plan() // here: it may list the binary's functions, which a running operator would block
		return nil
	}); err != nil {
		return 0, err
	}
	for len(plan) > 0 && err == nil {
		err = s.with(ctx, func(ctx context.Context, c *dlvClient) error {
			for t := time.Now(); len(plan) > 0 && time.Since(t) < 60*time.Millisecond; plan = plan[1:] {
				if s.place(ctx, c, plan[0]) {
					n++
				}
			}
			return nil
		})
	}
	return n, err
}

// place sets one marker on the server and records what became of it.
func (s *opdSession) place(ctx context.Context, c *dlvClient, m *opdMarker) bool {
	if m.Off {
		return false
	}
	s.mu.Lock()
	level, t := s.level, s.tgt
	for _, b := range s.armed {
		if b.m == m { // set by hand while the rest was still being placed
			s.mu.Unlock()
			return true
		}
	}
	s.mu.Unlock()
	if level == "trace" && m.Kind != "trace" {
		s.mu.Lock()
		m.Verified, m.Message = false, "armed in Step only"
		s.mu.Unlock()
		return false
	}
	// Every marker is a tracepoint to Delve, also the ones that stop: it then keeps a step alive
	// that a marker interrupts, and what to do at a hit is decided here.
	want := dlvBreakpoint{Cond: m.Cond, Variables: m.Exprs, Tracepoint: true}
	var got dlvBreakpoint
	var err error
	switch {
	case m.Watch != "":
		if got, err = s.placeWatch(ctx, c, m); err != nil {
			err = errors.New(opdWatchError(err))
		}
	case m.Return:
		var addrs []uint64
		if addrs, err = s.returnAddrs(ctx, c, m.Func); err == nil {
			if len(addrs) == 0 {
				err = errors.New("the function never returns")
			} else {
				want.Addrs = addrs
				got, err = c.createBreakpoint(ctx, want, "")
			}
		}
	case m.Func != "":
		// By address: a location is looked up once per binary, which costs up to 380 ms when it
		// does not resolve; a breakpoint at an address costs one.
		if want.Addrs, err = s.addrs(ctx, c, m.Func); err == nil {
			got, err = c.createBreakpoint(ctx, want, "")
		}
	default:
		want.File, want.Line = s.compiled(t, m.File), m.Line
		got, err = c.createBreakpoint(ctx, want, "")
		for i := 1; err != nil && i <= 12 && strings.Contains(err.Error(), "could not find statement"); i++ {
			want.Line = m.Line + i // Delve wants a line with a statement: take the next one
			got, err = c.createBreakpoint(ctx, want, "")
		}
	}
	if err != nil && m.twin == nil {
		if held, id := s.occupant(err); held != nil {
			// Delve takes one breakpoint an address. A ready-made trace marker shares it: what it
			// reads is read at the same hit, whatever the other marker does there.
			ready := m.Kind == "trace" && m.Group != "" && !strings.HasPrefix(m.Group, "recipe:")
			if ready && held.twin == nil {
				s.mu.Lock()
				held.twin = m
				m.Verified, m.Message = true, ""
				s.mu.Unlock()
				return true
			}
			if !ready && held.Kind == "trace" && held.twin == nil {
				s.mu.Lock()
				delete(s.armed, id)
				m.twin = held
				s.mu.Unlock()
				c.clearBreakpoint(ctx, id)
				return s.place(ctx, c, m)
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		m.Verified, m.Message = false, opdMarkerError(err)
		return false
	}
	m.Verified, m.Message, m.AtLine = true, "", got.Line
	m.AtFile, _ = opdRel(t.BuildDir, got.File)
	if m.File != "" && got.Line != m.Line {
		m.Message = fmt.Sprintf("moved to line %d, the next line with a statement", got.Line)
	}
	s.armed[got.ID] = &opdBP{m: m, bp: got}
	s.reset = true
	return true
}

var opdExistsRE = regexp.MustCompile(`reakpoint exists at .* at (?:0x)?([0-9a-f]+)`)

// occupant is the marker that has the address a refused one wanted.
func (s *opdSession) occupant(err error) (*opdMarker, int) {
	x := opdExistsRE.FindStringSubmatch(err.Error())
	if x == nil {
		return nil, 0
	}
	at, _ := strconv.ParseUint(x[1], 16, 64)
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, b := range s.armed {
		if b.bp.Addr == at || slices.Contains(b.bp.Addrs, at) {
			return b.m, id
		}
	}
	return nil, 0
}

func opdMarkerError(err error) string {
	t := strings.TrimSpace(err.Error())
	switch {
	case strings.Contains(t, "could not find function"), strings.HasPrefix(t, "location ") && strings.HasSuffix(t, "not found"):
		return "this release has no function of that name"
	case strings.Contains(t, "could not find statement"):
		return "there is no statement here or just below"
	case strings.Contains(t, "could not find file"):
		return "the file is not part of the running program"
	case strings.Contains(t, "ambiguous"):
		return "several functions have that name: add the package"
	case strings.Contains(t, "reakpoint exists"), strings.Contains(t, "already exists"):
		return "another marker is at the same place"
	}
	return t
}

// fullName is a function's complete name in the binary, which the return locations need.
func (s *opdSession) fullName(ctx context.Context, c *dlvClient, spec string) string {
	s.mu.Lock()
	ix := s.ix
	key := "=" + spec
	got := s.fnCache[key]
	s.mu.Unlock()
	if len(got) > 0 {
		return got[0]
	}
	full := spec
	if ix != nil {
		if f := ix.Func(spec); f != nil && f.Pkg != "" {
			short := opdShort(spec)
			full = f.Pkg + short[strings.Index(short, "."):]
		}
	}
	if full == spec {
		if l, err := c.findLocation(ctx, spec); err == nil && len(l) == 1 && l[0].fn() != "" {
			full = l[0].fn()
		}
	}
	s.mu.Lock()
	s.fnCache[key] = []string{full}
	s.mu.Unlock()
	return full
}

type opdAddrs struct {
	at  []uint64
	err error
}

func (s *opdSession) addrs(ctx context.Context, c *dlvClient, spec string) ([]uint64, error) {
	s.mu.Lock()
	got, ok := s.places[spec]
	s.mu.Unlock()
	if ok {
		return got.at, got.err
	}
	l, err := c.findLocation(ctx, spec)
	var at []uint64
	for _, x := range l {
		if len(x.PCs) > 0 {
			at = append(at, x.PCs...)
		} else if x.PC != 0 {
			at = append(at, x.PC)
		}
	}
	if err == nil && len(at) == 0 {
		err = errors.New("could not find function " + spec)
	}
	if ctx.Err() != nil {
		return at, err
	}
	s.mu.Lock()
	s.places[spec] = opdAddrs{at, err}
	s.mu.Unlock()
	return at, err
}

func (s *opdSession) returnAddrs(ctx context.Context, c *dlvClient, spec string) ([]uint64, error) {
	key := "return:" + spec
	s.mu.Lock()
	got, ok := s.places[key]
	s.mu.Unlock()
	if ok {
		return got.at, got.err
	}
	// The RET instructions only: Delve adds the calls that run deferred functions, where the
	// function has not returned yet (updateStatus of PXC runs in one).
	at, err := c.returnLocations(ctx, s.fullName(ctx, c, spec))
	at = opdReturnAddrs(at)
	if ctx.Err() != nil {
		return at, err
	}
	s.mu.Lock()
	s.places[key] = opdAddrs{at, err}
	s.mu.Unlock()
	return at, err
}

func (s *opdSession) removeBP(ctx context.Context, c *dlvClient, m *opdMarker) {
	s.mu.Lock()
	var ids []int
	for id, b := range s.armed {
		if b.m == m || b.m.ID == m.ID {
			// A ready-made trace marker with this id gives way to one that stops, and is put back with it:
			// they share the place, and the pass goes on being read.
			if b.m != m && m.Kind != "trace" && m.twin == nil && b.m.Kind == "trace" && b.m.Group != "" && !strings.HasPrefix(b.m.Group, "recipe:") {
				m.twin = b.m
			}
			ids = append(ids, id)
			delete(s.armed, id)
		}
	}
	s.mu.Unlock()
	for _, id := range ids {
		c.clearBreakpoint(ctx, id)
	}
	if tw := m.twin; tw != nil && len(ids) > 0 {
		s.mu.Lock()
		m.twin = nil
		s.mu.Unlock()
		s.place(ctx, c, tw)
	}
}

// refill puts the ready-made markers back that a marker set by hand had taken the place of: when it
// goes, when it becomes a stop that waits for Step, or beside it when it is a stop.
func (s *opdSession) refill(ctx context.Context, c *dlvClient) {
	for _, m := range opdMissing(s.plan(), s.armedNow()) {
		s.place(ctx, c, m)
	}
}

func (s *opdSession) armedNow() (out []*opdMarker) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range s.armed {
		out = append(out, b.m)
	}
	return out
}

// opdMissing is which ready-made markers of a plan are not armed. One whose place a stop has is given
// to that stop to read along.
func opdMissing(plan, armed []*opdMarker) (out []*opdMarker) {
	for _, m := range plan {
		if m.Kind != "trace" || m.Group == "" || strings.HasPrefix(m.Group, "recipe:") || m.Off {
			continue
		}
		there := false
		for _, a := range armed {
			if a.twin != nil && a.twin.ID == m.ID {
				there = true
			} else if a.ID == m.ID {
				if there = true; a.Kind != "trace" && a.twin == nil {
					a.twin = m
				}
			}
		}
		if !there {
			out = append(out, m)
		}
	}
	return out
}

func (s *opdSession) forgetBP(id int) {
	s.mu.Lock()
	if b := s.armed[id]; b != nil {
		delete(s.armed, id)
		s.markers = slices.DeleteFunc(s.markers, func(m *opdMarker) bool { return m == b.m })
	}
	s.mu.Unlock()
}

func (s *opdSession) disarmAll(ctx context.Context, c *dlvClient) {
	s.mu.Lock()
	tr := s.tracer
	s.mu.Unlock()
	if tr != nil {
		tr.Cut()
	}
	s.mu.Lock()
	ids := make([]int, 0, len(s.armed))
	for id, b := range s.armed {
		ids = append(ids, id)
		b.m.Verified, b.m.twin = false, nil
	}
	s.armed = map[int]*opdBP{}
	s.mu.Unlock()
	for _, id := range ids {
		c.clearBreakpoint(ctx, id)
	}
}

// wanted applies what Delve cannot: the object a pass is over, and an error result.
func (s *opdSession) wanted(ctx context.Context, c *dlvClient, b *opdBP, th *dlvThread) bool {
	m := b.m
	if m.Group == "error" {
		args, err := c.args(ctx, dlvScope{GoroutineID: th.GoroutineID}, dlvLoadConfig{FollowPointers: true, MaxVariableRecurse: 1, MaxStringLen: 200, MaxArrayValues: 1, MaxStructFields: 3})
		if err != nil {
			return false
		}
		for _, v := range args {
			if v.Flags&16 != 0 && v.Type == "error" {
				return !opdNilVar(v)
			}
		}
		return false
	}
	if m.Object != "" && s.objectOf(ctx, c, th.GoroutineID) != m.Object {
		return false
	}
	// Counted here and not by Delve, whose count begins again whenever the markers are set anew.
	m.seen++
	return opdHitOK(m.Hit, m.seen)
}

func opdNilVar(v dlvVariable) bool {
	return (v.Kind == 20 || v.Kind == 22) && (len(v.Children) == 0 || v.Children[0].Kind == 0 && v.Children[0].Addr == 0 ||
		(v.Kind == 20 && v.Children[0].Kind == 22 && len(v.Children[0].Children) == 0 && v.Children[0].Value == "0"))
}

// opdHitOK is Delve's hit condition, for the markers whose hits only the session can count.
func opdHitOK(cond string, n uint64) bool {
	cond = strings.TrimSpace(cond)
	if cond == "" {
		return true
	}
	op := strings.TrimRight(cond, "0123456789 ")
	var v uint64
	if _, err := fmt.Sscan(strings.TrimSpace(strings.TrimPrefix(cond, op)), &v); err != nil {
		return true
	}
	switch op {
	case "", "==":
		return n == v
	case "!=":
		return n != v
	case ">":
		return n > v
	case ">=":
		return n >= v
	case "<":
		return n < v
	case "<=":
		return n <= v
	case "%":
		return v > 0 && n%v == 0
	}
	return true
}

// objectOf is the object the goroutine's pass is over, from controller-runtime's own frame, which
// every operator has whatever its Reconcile looks like.
func (s *opdSession) objectOf(ctx context.Context, c *dlvClient, g int64) string {
	s.mu.Lock()
	got, tr := s.objOf[g], s.tracer
	s.mu.Unlock()
	if tr != nil {
		if p := tr.PassOf(g); p != nil && p.Object != "" {
			return p.Object
		}
	}
	if got != "" {
		return got
	}
	fr, err := c.stacktrace(ctx, g, opdStackDepth, nil)
	if err != nil {
		return ""
	}
	obj, _ := s.objectIn(ctx, c, g, fr)
	return obj
}

func (s *opdSession) objectIn(ctx context.Context, c *dlvClient, g int64, fr []dlvStackframe) (object string, frame int) {
	frame = -1
	for i, f := range fr {
		n := f.fn()
		if !strings.Contains(n, "/internal/controller.(*Controller[") || !strings.HasSuffix(n, "]).reconcileHandler") && !strings.HasSuffix(n, "]).Reconcile") {
			continue
		}
		if frame < 0 {
			frame = i - 1
			for frame > 0 && (strings.HasSuffix(fr[frame].fn(), "-fm") || strings.Contains(fr[frame].fn(), "/controller-runtime/")) {
				frame-- // a method value's wrapper, or controller-runtime's adapter of a typed Reconcile
			}
		}
		for _, e := range []string{"req", "obj"} {
			v, err := c.eval(ctx, dlvScope{GoroutineID: g, Frame: i}, e, dlvLoadConfig{FollowPointers: true, MaxVariableRecurse: 2, MaxStringLen: 300, MaxArrayValues: 1, MaxStructFields: -1})
			if err == nil {
				if o := opdRequestText(v); o != "" {
					return o, frame
				}
			}
		}
	}
	// After a panic the frames above the one that caused it can be wrong on arm64; the pass itself knows.
	if frame >= 0 {
		args, _ := c.args(ctx, dlvScope{GoroutineID: g, Frame: frame}, dlvLoadConfig{FollowPointers: true, MaxVariableRecurse: 2, MaxStringLen: 300, MaxArrayValues: 1, MaxStructFields: -1})
		for _, v := range args {
			if strings.HasSuffix(v.Type, "reconcile.Request") || strings.HasSuffix(v.Type, "types.NamespacedName") {
				if o := opdRequestText(v); o != "" {
					return o, frame
				}
			}
		}
	}
	return "", frame
}

// opdRealFrames leaves out what a stack read wrong adds. A panic by a bad address starts in the middle
// of a function, and on arm64 the frames above that one can come several times, or as no function.
func opdRealFrames(fs []opdFrame) []opdFrame {
	at := slices.IndexFunc(fs, func(f opdFrame) bool { return f.Name == "runtime.sigpanic" })
	if at < 0 {
		return fs
	}
	out := slices.Clone(fs[:at+1])
	for _, f := range fs[at+1:] {
		last := out[len(out)-1]
		if f.Name == "" || f.Line <= 0 || f.Name == last.Name && f.File == last.File && f.Line == last.Line {
			continue
		}
		out = append(out, f)
	}
	return out
}

// opdObjectName is a name Kubernetes accepts, or a namespace: not what is read from the wrong place.
var opdObjectName = regexp.MustCompile(`^[a-zA-Z0-9]([-a-zA-Z0-9_.:]{0,251}[a-zA-Z0-9])?$`)

// opdRequestText reads ns/name out of a reconcile.Request or a types.NamespacedName.
func opdRequestText(v dlvVariable) string {
	ns, name := "", ""
	var walk func(v dlvVariable, d int)
	walk = func(v dlvVariable, d int) {
		for _, k := range v.Children {
			switch {
			case k.Name == "Namespace" && k.Kind == 24:
				ns = k.Value
			case k.Name == "Name" && k.Kind == 24:
				name = k.Value
			case d < 3:
				walk(k, d+1)
			}
		}
	}
	walk(v, 0)
	if !opdObjectName.MatchString(name) || ns != "" && !opdObjectName.MatchString(ns) {
		return ""
	}
	if ns == "" {
		return name
	}
	return ns + "/" + name
}

// markersBack switches on what cost too much, unless somebody did, or more was switched off since.
func (s *opdSession) markersBack(at time.Time) {
	s.mu.Lock()
	if s.tripped == "" || !s.backAt.Equal(at) || s.cli == nil {
		s.mu.Unlock()
		return
	}
	s.untripLocked()
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.rearm(ctx); err != nil {
		s.logf("warn", "", "the trace markers could not be switched on again: %v", err)
		return
	}
	s.logf("info", "", "the trace markers that cost too much are on again")
}

func (s *opdSession) untripLocked() {
	for _, m := range s.markers {
		if slices.Contains(s.trippedOff, m.ID) {
			m.Off = false
		}
	}
	s.tripped, s.trippedOff, s.trippedIn = "", nil, nil
}

func opdBackSays(d time.Duration) string {
	n := int(math.Ceil(d.Minutes()))
	if n <= 1 {
		return "They come back by themselves in a minute."
	}
	return fmt.Sprintf("They come back by themselves in %d minutes.", n)
}

func (s *opdSession) setGroups(ctx context.Context, g map[string]bool) error {
	s.mu.Lock()
	for k, v := range g {
		if _, ok := s.groups[k]; ok {
			s.groups[k] = v
		}
	}
	s.tripped, s.trippedOff, s.trippedIn = "", nil, nil
	if s.budget != nil {
		s.budget.Reset()
	}
	s.mu.Unlock()
	return s.rearm(ctx)
}

func (s *opdSession) rearm(ctx context.Context) error {
	s.mu.Lock()
	attached := s.cli != nil
	s.mu.Unlock()
	var err error
	if attached {
		_, err = s.arm(ctx)
	}
	s.publish()
	return err
}

// opdSetMarkers and opdSetLevel are for the parts that act for a user: recipes, the command line.
func (a *App) opdSetMarkers(ctx context.Context, src *k8sSource, who string, ms []opdMarker) error {
	s, err := a.opdSessionOf(ctx, src)
	if err != nil {
		return err
	}
	return s.setMarkers(ctx, who, ms)
}

func (a *App) opdSetLevel(ctx context.Context, src *k8sSource, who, level string) error {
	s, err := a.opdSessionOf(ctx, src)
	if err != nil {
		return err
	}
	return s.setLevel(ctx, level, who)
}

// opdSessionOf is the session of a source that can at least be watched.
func (a *App) opdSessionOf(ctx context.Context, src *k8sSource) (*opdSession, error) {
	t, _ := a.opdTargetOf(src)
	s := a.opdSessionFor(src.ID, t)
	return s, s.watch(src)
}

// opdTargetOf is the debugger's side of a source. Status is "" when it does not run under Delve,
// and the rest is filled as far as it is known, for Watch.
func (a *App) opdTargetOf(src *k8sSource) (k3dDebugTarget, string) {
	t, why := src.debugTarget()
	if why != "" || t.StackID == 0 {
		t = k3dDebugTarget{StackID: src.StackID, FrameID: src.FrameID, Label: src.Label, Operator: src.Operator, Namespace: src.Namespace}
	}
	return t, why
}

// ---------------------------------------------------------------- places

// opdRel turns a compiled path into the page's: relative for the operator, mod: or std: for the rest.
func opdRel(buildDir, p string) (string, bool) {
	if rel, ok := k3dDebugRelPath(buildDir, p); ok {
		return rel, true
	}
	if rel, ok := opdDepRel(p); ok {
		return rel, false
	}
	return p, false
}

func (s *opdSession) compiled(t k3dDebugTarget, file string) string {
	if p, ok := strings.CutPrefix(file, "mod:"); ok {
		return "/go/pkg/mod/" + p
	}
	if p, ok := strings.CutPrefix(file, "std:"); ok {
		return "/usr/local/go/src/" + p
	}
	return k3dDebugBuildPath(t.BuildDir, file)
}

func (s *opdSession) frames(fr []dlvStackframe) []opdFrame {
	s.mu.Lock()
	dir := s.tgt.BuildDir
	s.mu.Unlock()
	out := make([]opdFrame, 0, len(fr))
	for i, f := range fr {
		file, own := opdRel(dir, f.File)
		out = append(out, opdFrame{I: i, Name: f.fn(), File: file, Line: f.Line, Own: own,
			HasSource: own || strings.HasPrefix(file, "mod:") || strings.HasPrefix(file, "std:")})
	}
	return out
}

// opdShort is a function without its import path: pxc.(*ReconcilePerconaXtraDBCluster).deploy.
func opdShort(name string) string {
	for strings.Contains(name, "[") {
		i, j := strings.LastIndex(name, "["), -1
		if i >= 0 {
			j = strings.Index(name[i:], "]")
		}
		if j < 0 {
			break
		}
		name = name[:i] + name[i+j+1:]
	}
	return name[strings.LastIndex(name, "/")+1:]
}

// busiest is the goroutine a pause shows: a worker inside a pass before anything else.
func (s *opdSession) busiest(ctx context.Context, c *dlvClient) int64 {
	gs, _, err := c.goroutines(ctx, 0, 0)
	if err != nil || len(gs) == 0 {
		return 0
	}
	s.mu.Lock()
	dir := s.tgt.BuildDir
	s.mu.Unlock()
	sort.SliceStable(gs, func(i, j int) bool { return gs[i].ID < gs[j].ID })
	best, rank := gs[0].ID, 9
	for _, g := range gs {
		r := 9
		if _, own := opdRel(dir, g.UserCurrentLoc.File); own {
			r = 3
		}
		if strings.Contains(g.StartLoc.fn(), "/internal/controller.(*Controller[") {
			r = 4
			if fr, err := c.stacktrace(ctx, g.ID, opdStackDepth, nil); err == nil {
				for _, f := range fr {
					if strings.HasSuffix(f.fn(), "]).reconcileHandler") {
						r = 1
					}
				}
			}
		}
		if r < rank {
			best, rank = g.ID, r
		}
	}
	return best
}

func opdWho(a *App, r *http.Request) string {
	if p, ok := principalOf(r); ok && p.Guest != nil { // they act as the host, and are not the host
		return p.Guest.Name + " (guest)"
	}
	u, _ := a.currentUser(r)
	return orDefault(strings.TrimSpace(u.FirstName+" "+u.LastName), orDefault(u.Username, "you"))
}

func (a *App) opdSetGroups(ctx context.Context, src *k8sSource, g map[string]bool) error {
	s, err := a.opdSessionOf(ctx, src)
	if err != nil {
		return err
	}
	return s.setGroups(ctx, g)
}

func (a *App) opdPeek(src *k8sSource) *opdSession {
	if v, ok := a.debugSessions.Load(src.ID); ok {
		v.(*opdSession).restLater() // somebody asks after it, a script that waits for its passes
		return v.(*opdSession)
	}
	t, _ := a.opdTargetOf(src)
	return a.opdSessionFor(src.ID, t)
}

// opdMarkersOf are the markers a source's session holds.
func (a *App) opdMarkersOf(src *k8sSource) []opdMarker { return a.opdPeek(src).state().Markers }

// opdLastSnapshot is the newest snapshot of a source, or nil.
func (a *App) opdLastSnapshot(src *k8sSource) *opdSnapshot {
	l := a.opdPeek(src).snapshots()
	if len(l) == 0 {
		return nil
	}
	return l[len(l)-1]
}

// opdSay puts a line in the session's log, with who did it.
func (a *App) opdSay(src *k8sSource, who, text string) { a.opdPeek(src).logf("info", who, "%s", text) }

// opdPanicOf says what kind of panic it is, by the function of the Go runtime that raised it: the value
// itself cannot be read there, the runtime is built without what Delve needs for it.
func opdPanicOf(fs []opdFrame) string {
	what, of := "a call of panic", ""
	for _, f := range fs {
		n, ok := strings.CutPrefix(f.Name, "runtime.")
		if !ok {
			if f.Own || of == "" {
				of = f.Name[strings.LastIndex(f.Name, "/")+1:]
			}
			if f.Own {
				break
			}
			continue
		}
		if of != "" {
			break
		}
		switch l := strings.ToLower(n); {
		case strings.HasPrefix(l, "panicmem"):
			what = "a nil pointer or a bad address"
		case strings.HasPrefix(l, "gopanicindex"), strings.HasPrefix(l, "panicindex"), strings.HasPrefix(l, "panicbounds"):
			what = "an index out of range"
		case strings.HasPrefix(l, "gopanicslice"), strings.HasPrefix(l, "panicslice"):
			what = "slice bounds out of range"
		case strings.HasPrefix(l, "panicdivide"):
			what = "a division by zero"
		case strings.HasPrefix(l, "panicdottype"), strings.HasPrefix(l, "typeassert"), strings.HasPrefix(l, "panicnildottype"):
			what = "a value of another type than expected"
		case strings.HasPrefix(l, "mapassign"):
			what = "a write to a nil map"
		case strings.HasPrefix(l, "chansend"), strings.HasPrefix(l, "closechan"):
			what = "a closed channel"
		}
	}
	if of == "" {
		return what
	}
	return what + " in " + of
}
