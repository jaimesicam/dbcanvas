package main

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// opdtrace.go: passes, put together from the markers' hits.
//
// The operator stands still while a hit is read, so a hit does as little as it can: it notes the
// time, reads the few values the marker names, and for a write the object that is sent and the one
// the cluster has. Everything else (YAML, diffs, sentences, the log) happens after the operator runs
// again, in one background worker that keeps the order.
//
// Times are the operator's: the clock the tracer uses stands still while a marker is being read.

type opdTraceDeps struct {
	Target      k3dDebugTarget
	Sources     *opdSourceIndex
	Controllers []opdController
	Watcher     *opdWatcher
	// Live reads an object from the API server (masked by the tracer, not here).
	Live   func(ctx context.Context, ref opdObjRef) (map[string]any, error)
	OnPass func(p *opdPass)             // started, and again when it ended
	Funcs  func(filter string) []string // the binary's functions matching a regular expression, cached
}

const (
	opdTraceKeep     = 300      // passes in memory
	opdTraceKeepText = 48 << 20 // bytes of YAML, diffs and statements in memory
	opdTraceMaxCalls = 1500     // calls of one pass
	opdTraceMaxSteps = 800
	opdTraceMaxSince = 400
	opdTraceLiveWait = 300 * time.Millisecond
	opdTraceReadMax  = 50 * time.Millisecond
	opdTraceAfterMax = 1500 * time.Millisecond // how long to wait for a write to show up in the live copy
	opdTraceText     = 4000                    // characters of a statement or command
)

// opdTraceArgs loads arguments without following pointers: the receiver holds the client and its caches.
var opdTraceArgs = dlvLoadConfig{FollowPointers: false, MaxVariableRecurse: 0, MaxStringLen: 2000, MaxArrayValues: 64, MaxStructFields: -1}

type opdPassTracer struct {
	deps opdTraceDeps

	mu     sync.Mutex
	groups map[string]bool
	points map[string]opdTracePoint
	order  []string
	steps  map[string]opdStep       // by opdTraceShort of its function
	ctls   map[string]opdController // by opdTraceShort of its Reconcile

	t0     time.Time
	paused time.Duration // all the time the operator stood still for markers
	tick   time.Duration // the clock as last read
	n      int
	passes []*opdTPass // oldest first
	gs     map[int64]*opdTG
	last   *opdTPass // the pass the latest hit ended: its cost comes after it
	since  []opdSinceCall
	lost   int

	pending map[opdTKey][]opdTReason // why an object is in the queue
	queues  map[string]string        // address of a queue: the controller it belongs to
	wrote   map[string]opdTWrote     // resource versions that came out of the operator's own writes
	reqArg  map[string]string        // the name of a Reconcile's request argument
	cached  map[string]bool          // address of a client: it reads from the cache

	jobs  []func()
	works bool
}

type opdTKey struct{ queue, object string }

type opdTReason struct {
	at      time.Time
	kind    string // change | requeue | retry | start | other
	verb    string // added | changed | deleted
	ref     opdObjRef
	uid     string
	oldRV   string
	gen     int64
	oldGen  int64
	after   time.Duration
	err     string
	rateLtd bool
}

type opdTWrote struct {
	pass  string
	start int64
	what  string
}

// opdTPass is a pass while it is put together. p belongs to the tracer: whoever gets it gets a copy.
type opdTPass struct {
	cut bool // its markers went before its end

	p       *opdPass
	v0      time.Duration
	paused0 time.Duration
	marks   map[string]bool
	reasons []opdTReason
	writes  []*opdTWrite
	ended   bool
	told    bool // and put in words
	size    int
	over    int // calls that were not recorded
	guess   bool
}

type opdTG struct {
	pass  *opdTPass
	base  string // for a goroutine a pass started: the step it was started in
	open  []opdTOpen
	event *opdTReason
	done  *opdTPass // the pass that just ended on this goroutine
	child bool
	queue string // for a worker: the queue it takes its objects from
}

type opdTOpen struct {
	fn     string
	step   int // index into the pass's Steps, -1
	call   int // index into its Calls, -1
	folded bool
	write  *opdTWrite
}

type opdSinceCall struct {
	pass *opdTPass
	i    int
}

func newOpdTracer(d opdTraceDeps) opdTracer { return newOpdTrace(d) }

func newOpdTrace(d opdTraceDeps) *opdPassTracer {
	t := &opdPassTracer{deps: d, t0: time.Now()}
	t.clearLocked()
	return t
}

func (t *opdPassTracer) clearLocked() {
	t.passes, t.gs, t.last, t.since = nil, map[int64]*opdTG{}, nil, nil
	t.pending, t.queues, t.wrote = map[opdTKey][]opdTReason{}, map[string]string{}, map[string]opdTWrote{}
	t.reqArg, t.cached = map[string]string{}, map[string]bool{}
}

func (t *opdPassTracer) Clear() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.clearLocked()
}

// Cut ends the passes under way when their markers are taken away or moved: their end would never
// be seen. What was read of them stays.
func (t *opdPassTracer) Cut() {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := opdHit{At: time.Now()}
	for g, s := range t.gs {
		if s.pass != nil && !s.pass.ended && !s.child {
			s.pass.cut = true
			t.passClose(now, s, true)
		}
		delete(t.gs, g)
	}
}

// clock is the operator's own time: the wall clock without the pauses.
// It never goes back: what a pause took is partly an estimate.
func (t *opdPassTracer) clock(at time.Time) time.Duration {
	t.tick = max(t.tick, at.Sub(t.t0)-t.paused)
	return t.tick
}

func (t *opdPassTracer) Paused(g int64, d time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.paused += d
	if t.last != nil { // the hit that ended a pass was part of it
		t.last.p.PausedUS += d.Microseconds()
		t.last = nil
	}
}

// Stood takes the time the operator was stopped at a line out of what its steps took.
func (t *opdPassTracer) Stood(d time.Duration) {
	t.mu.Lock()
	t.paused += d
	t.mu.Unlock()
}

func (t *opdPassTracer) StopInPass(g int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	// Everything stands still, so every pass that is under way has a hole in its times.
	for _, s := range t.gs {
		if s.pass != nil && !s.pass.ended {
			s.pass.p.Stopped = true
		}
	}
}

func (t *opdPassTracer) PassOf(g int64) *opdPass {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.gs[g]
	if s == nil || s.pass == nil || s.pass.ended {
		return nil
	}
	return t.copyLocked(s.pass)
}

func (t *opdPassTracer) LastOf(g int64) *opdPass {
	t.mu.Lock()
	defer t.mu.Unlock()
	if s := t.gs[g]; s != nil && s.pass != nil {
		return t.copyLocked(s.pass)
	}
	return nil
}

func (t *opdPassTracer) SinceStop() []opdCall {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]opdCall, 0, len(t.since))
	for _, s := range t.since {
		out = append(out, s.pass.p.Calls[s.i])
	}
	t.since = nil
	return out
}

func (t *opdPassTracer) List() []*opdPass {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]*opdPass, 0, len(t.passes))
	for i := len(t.passes) - 1; i >= 0; i-- {
		out = append(out, t.copyLocked(t.passes[i]))
	}
	return out
}

func (t *opdPassTracer) Get(id string) *opdPass {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, p := range t.passes {
		if p.p.ID == id {
			return t.copyLocked(p)
		}
	}
	return nil
}

func (t *opdPassTracer) copyLocked(p *opdTPass) *opdPass {
	c := *p.p
	c.Steps, c.Calls, c.Log = slices.Clone(c.Steps), slices.Clone(c.Calls), slices.Clone(c.Log)
	c.Chain, c.By = slices.Clone(c.Chain), slices.Clone(c.By)
	if !p.ended {
		c.PausedUS = (t.paused - p.paused0).Microseconds()
	}
	if !p.told { // over, and not put in words yet: whoever asks sees it a moment later
		c.DurMs = -1
	}
	c.Markers = len(p.marks)
	return &c
}

// ---------------------------------------------------------------- after the operator runs again

// later queues work for the background worker, which takes one thing at a time.
func (t *opdPassTracer) later(fn func()) {
	t.jobs = append(t.jobs, fn)
	if t.works {
		return
	}
	t.works = true
	go func() {
		for {
			t.mu.Lock()
			if len(t.jobs) == 0 {
				t.works = false
				t.mu.Unlock()
				return
			}
			fn := t.jobs[0]
			t.jobs = t.jobs[1:]
			t.mu.Unlock()
			fn()
		}
	}()
}

// ---------------------------------------------------------------- a hit

func (t *opdPassTracer) Hit(ctx context.Context, h opdHit) {
	if h.Marker == nil || h.Thread == nil {
		return
	}
	full := ""
	if h.Thread.Function != nil {
		full = h.Thread.Function.Name
	}
	// A generic method is compiled twice: once per shape, and as a small wrapper that calls that one.
	wrapper := strings.Contains(full, "[") && !strings.Contains(full, "[go.shape")
	t.mu.Lock()
	defer t.mu.Unlock()
	m := h.Marker
	short := opdTraceShort(m.Func)
	pt, isPoint := t.points[m.Func]
	if wrapper && !(isPoint && pt.Group == "why") {
		return
	}
	if isPoint && pt.Group == "why" {
		t.why(h, pt)
		return
	}
	ctl, isPass := t.ctls[short]
	if isPass && m.Return {
		t.passEnd(h, short)
		return
	}
	s := t.goroutine(h)
	if isPass && (s == nil || s.pass == nil || s.pass.ended || s.pass.p.Controller == ctl.Name) {
		t.passStart(h, ctl, short)
		return
	}
	if s == nil || s.pass == nil || s.pass.ended {
		return // not in a pass, or in one that began before the markers were there
	}
	s.pass.marks[m.ID] = true
	step, isStep := t.steps[short]
	switch {
	case isPoint && m.Return:
		t.callEnd(h, s, pt)
	case isPoint:
		t.callStart(h, s, pt)
	case m.Return:
		t.stepEnd(h, s, short)
	case m.Func != "" && (isStep || m.Group == "step" || isPass):
		t.stepStart(h, s, short, step)
	default:
		t.mark(h, s)
	}
}

// goroutine finds the pass a goroutine works for. One the pass started itself is followed by the
// parent the runtime notes in it, which costs one small read the first time it is seen.
func (t *opdPassTracer) goroutine(h opdHit) *opdTG {
	s := t.gs[h.G]
	if s != nil {
		return s
	}
	busy := false
	for _, o := range t.gs {
		busy = busy || o.pass != nil && !o.pass.ended
	}
	if !busy || h.Eval == nil {
		return nil
	}
	s = &opdTG{child: true}
	if v, err := h.Eval("runtime.curg.parentGoid", dlvLoadConfig{}); err == nil {
		if n, err := strconv.ParseInt(opdNumber(&v), 10, 64); err == nil {
			if o := t.gs[n]; o != nil && o.pass != nil && !o.pass.ended {
				s.pass, s.base = o.pass, t.stepNow(o)
			}
		}
	}
	if len(t.gs) > 4000 {
		for g, o := range t.gs {
			if o.pass == nil && o.event == nil {
				delete(t.gs, g)
			}
		}
	}
	t.gs[h.G] = s
	return s
}

// stepNow is the innermost step a goroutine is in.
func (t *opdPassTracer) stepNow(s *opdTG) string {
	for i := len(s.open) - 1; i >= 0; i-- {
		if n := s.open[i].step; n >= 0 {
			return s.pass.p.Steps[n].Step
		}
	}
	return s.base
}

func (t *opdPassTracer) at(p *opdTPass, at time.Time) int64 {
	return max(0, (t.clock(at) - p.v0).Microseconds())
}

// pop closes what is open down to the function that returns. What lies above it did not return: a
// panic went through it, or its marker was switched off meanwhile.
func (s *opdTG) pop(fn string) (opdTOpen, bool) {
	for i := len(s.open) - 1; i >= 0; i-- {
		if s.open[i].fn == fn {
			o := s.open[i]
			s.open = s.open[:i]
			return o, true
		}
	}
	return opdTOpen{}, false
}

// ---------------------------------------------------------------- a pass

// opdTraceNoEnd begins the error of a pass whose return was never seen. The operator's log may know more (opdwatchbook.go).
const opdTraceNoEnd = "the pass did not come to an end"

func (t *opdPassTracer) passStart(h opdHit, ctl opdController, short string) {
	if s := t.gs[h.G]; s != nil && s.pass != nil && !s.pass.ended {
		s.pass.p.Err = opdTraceNoEnd + ": a panic went through it, or the markers were off"
		t.passClose(h, s, true)
	}
	t.n++
	p := &opdTPass{p: &opdPass{ID: fmt.Sprintf("t%x-%d", h.At.UnixMilli(), t.n), How: "traced", Controller: ctl.Name, Kind: ctl.Kind,
		Start: h.At.UnixMilli(), DurMs: -1, Goroutine: h.G, Tone: "quiet", Class: "quiet"},
		v0: t.clock(h.At), paused0: t.paused, marks: map[string]bool{h.Marker.ID: true}}
	ns, name := t.request(h, short)
	p.p.Object = opdNSName(ns, name)
	p.p.ReconcileID = opdTraceReconcileID(h)
	queue := ""
	if s := t.gs[h.G]; s != nil {
		queue = s.queue
	}
	t.gs[h.G] = &opdTG{pass: p, queue: queue}
	t.passes = append(t.passes, p)
	t.boundLocked()
	t.takeReasons(p, queue)
	t.later(func() {
		t.mu.Lock()
		p.p.Why = t.whyText(p)
		guess := p.p.Why.Kind == "unknown"
		ctlName, obj, start := p.p.Controller, p.p.Object, p.p.Start
		t.mu.Unlock()
		if w := t.deps.Watcher; guess && w != nil {
			if y := w.Why(ctlName, obj, start); y.Text != "" {
				if y.How == "" || y.How == "traced" {
					y.How = "inferred"
				}
				t.mu.Lock()
				p.guess, p.p.Why = true, y
				t.mu.Unlock()
			}
		}
		t.mu.Lock()
		over := p.ended
		t.mu.Unlock()
		if !over { // a short pass is told about once
			t.tell(p)
		}
	})
}

func (t *opdPassTracer) tell(p *opdTPass) {
	if t.deps.OnPass == nil {
		return
	}
	t.mu.Lock()
	c := t.copyLocked(p)
	t.mu.Unlock()
	t.deps.OnPass(c)
}

// request reads which object a pass is over. The argument's name is read once per function: asking
// Delve for a name that is not there makes it search every package.
func (t *opdPassTracer) request(h opdHit, short string) (ns, name string) {
	arg := t.reqArg[short]
	if arg == "" {
		for _, a := range t.args(h) {
			if a.Name == "ctx" || a.Flags&16 != 0 || a.Type == "context.Context" || strings.HasPrefix(a.Name, "~") {
				continue
			}
			arg = a.Name // the last one: the receiver stands before it
		}
		if arg == "" {
			return "", ""
		}
		t.reqArg[short] = arg
	}
	if h.Eval == nil {
		return "", ""
	}
	v, err := h.Eval(arg, dlvLoadConfig{FollowPointers: true, MaxVariableRecurse: 2, MaxStringLen: 300, MaxArrayValues: 1, MaxStructFields: 8})
	if err != nil {
		return "", ""
	}
	return opdTraceNS(&v)
}

// opdTraceNS finds the namespace and the name in a reconcile.Request, a NamespacedName or an object.
func opdTraceNS(v *dlvVariable) (ns, name string) {
	for _, path := range [][]string{{"NamespacedName"}, {}, {"ObjectMeta"}} {
		if n := opdStr(v, append(slices.Clone(path), "Name")...); n != "" {
			return opdStr(v, append(slices.Clone(path), "Namespace")...), n
		}
	}
	return "", ""
}

func opdTraceReconcileID(h opdHit) string {
	if h.Eval == nil {
		return ""
	}
	v, err := h.Eval("ctx", dlvLoadConfig{FollowPointers: true, MaxVariableRecurse: 3, MaxStringLen: 64, MaxArrayValues: 0, MaxStructFields: 3})
	if err != nil {
		return ""
	}
	x := &v
	for i := 0; i < 4 && x != nil; i++ {
		if k := opdFieldOf(x, "key"); k != nil && strings.Contains(opdTypeOf(opdFollow(k).v), "reconcileIDKey") {
			return opdStr(x, "val")
		}
		n := opdFieldOf(x, "Context")
		if n == nil {
			if c := opdFieldOf(x, "cancelCtx"); c != nil {
				n = opdFieldOf(c, "Context")
			}
		}
		x = n
	}
	return ""
}

func (t *opdPassTracer) args(h opdHit) []dlvVariable {
	if h.Args != nil {
		if a, err := h.Args(opdTraceArgs); err == nil {
			return a
		}
	}
	if h.Thread.BreakpointInfo != nil {
		return h.Thread.BreakpointInfo.Arguments
	}
	return nil
}

func opdTraceArg(args []dlvVariable, name string) *dlvVariable {
	for i := range args {
		if args[i].Name == name {
			return &args[i]
		}
	}
	return nil
}

// result is the error among a function's results. Only an error that is there is read whole.
func (t *opdPassTracer) result(h opdHit, args []dlvVariable) string {
	for i := len(args) - 1; i >= 0; i-- {
		a := &args[i]
		if a.Flags&16 != 0 && a.Type == "error" {
			return opdTraceErr(h, a)
		}
	}
	return ""
}

func opdTraceErr(h opdHit, a *dlvVariable) string {
	if opdTraceNil(a) {
		return ""
	}
	v := *a
	if c := a.Children; len(c) > 0 && (c[0].Kind == dkPtr || c[0].Kind == dkStruct && c[0].Addr != 0) && h.Eval != nil {
		addr := strconv.FormatUint(c[0].Addr, 10)
		if c[0].Kind == dkPtr {
			if addr = c[0].Value; len(c[0].Children) > 0 && c[0].Children[0].Addr != 0 {
				addr = strconv.FormatUint(c[0].Children[0].Addr, 10)
			}
		}
		x, err := h.Eval(fmt.Sprintf("*(*%q)(%s)", strings.TrimPrefix(c[0].Type, "*"), addr),
			dlvLoadConfig{FollowPointers: true, MaxVariableRecurse: 9, MaxStringLen: 2000, MaxArrayValues: 16, MaxStructFields: -1})
		if err == nil {
			x.Name = ""
			if c[0].Kind == dkPtr {
				ptr := c[0]
				ptr.Children = []dlvVariable{x}
				x = ptr
			}
			v.Children = []dlvVariable{x}
		}
	}
	if s := opdErrText(v); s != "" {
		return opdCut(k8sMaskText(s), opdTraceText)
	}
	return "an error of type " + opdTraceErrType(a)
}

func opdTraceErrType(a *dlvVariable) string {
	if len(a.Children) > 0 {
		return strings.TrimPrefix(a.Children[0].Type, "*")
	}
	return "error"
}

func opdTraceNil(a *dlvVariable) bool {
	if len(a.Children) == 0 {
		return true
	}
	c := &a.Children[0]
	return c.Kind == 0 && c.Addr == 0 || c.Kind == dkPtr && (c.Value == "0" || c.Value == "" && len(c.Children) == 0)
}

func (t *opdPassTracer) passEnd(h opdHit, short string) {
	s := t.gs[h.G]
	if s == nil || s.pass == nil || s.pass.ended {
		return
	}
	p := s.pass
	if c := t.ctls[short]; c.Name != p.p.Controller {
		return
	}
	p.marks[h.Marker.ID] = true
	args := t.args(h)
	p.p.Err = t.result(h, args)
	var res []string
	for i := range args {
		a := &args[i]
		if a.Flags&16 == 0 || a.Kind != dkStruct {
			continue
		}
		if v := opdFieldOf(a, "RequeueAfter"); v != nil {
			if d := time.Duration(opdInt(v)); d > 0 {
				res = append(res, "RequeueAfter: "+opdTraceDur(d))
				p.p.Requeue = "after " + opdTraceDur(d)
			}
		}
		if opdStr(a, "Requeue") == "true" {
			res = append(res, "Requeue: true")
			if p.p.Requeue == "" {
				p.p.Requeue = "now"
			}
		}
	}
	e := "nil"
	if p.p.Err != "" {
		e = p.p.Err
		p.p.Requeue = "" // the result is ignored when there is an error: the queue backs off
	}
	p.p.Returned = "Result{" + strings.Join(res, ", ") + "}, err = " + e
	t.passClose(h, s, false)
}

func (t *opdPassTracer) passClose(h opdHit, s *opdTG, broken bool) {
	p := s.pass
	p.ended = true
	if broken {
		p.p.DurMs = float64(p.lastUS()) / 1000
	} else {
		p.p.DurMs = float64(t.at(p, h.At)) / 1000
	}
	p.p.PausedUS = (t.paused - p.paused0).Microseconds()
	if !broken {
		t.last = p
	}
	for g, o := range t.gs {
		if o.child && o.pass == p {
			delete(t.gs, g)
		}
	}
	s.open, s.done = nil, p
	end := h.At
	t.later(func() { t.finish(p, end) })
}

// lastUS is the latest moment anything was seen in the pass.
func (p *opdTPass) lastUS() (us int64) {
	for i := range p.p.Steps {
		us = max(us, p.p.Steps[i].StartUS+max(0, p.p.Steps[i].DurUS))
	}
	for i := range p.p.Calls {
		us = max(us, p.p.Calls[i].StartUS+max(0, p.p.Calls[i].DurUS))
	}
	return us
}

// boundLocked lets go of the oldest passes, and of more of them when they are heavy.
func (t *opdPassTracer) boundLocked() {
	size := 0
	for _, p := range t.passes {
		size += p.size
	}
	for len(t.passes) > 1 && t.passes[0].ended && (len(t.passes) > opdTraceKeep || size > opdTraceKeepText) {
		size -= t.passes[0].size
		t.passes = slices.Delete(t.passes, 0, 1)
	}
}

// ---------------------------------------------------------------- steps

func (t *opdPassTracer) stepStart(h opdHit, s *opdTG, short string, st opdStep) {
	p := s.pass
	n := -1
	if len(p.p.Steps) < opdTraceMaxSteps {
		depth := 0
		for _, o := range s.open {
			if o.step >= 0 {
				depth++
			}
		}
		n = len(p.p.Steps)
		p.p.Steps = append(p.p.Steps, opdStepRun{Step: orDefault(st.ID, short), Name: orDefault(st.Name, opdTraceFuncName(short)), Func: h.Marker.Func,
			Depth: depth, StartUS: t.at(p, h.At), DurUS: -1, File: orDefault(st.File, t.rel(h.Thread.File)), Line: orZero(st.Line, h.Thread.Line),
			Marker: h.Marker.ID, Values: t.values(h)})
	}
	s.open = append(s.open, opdTOpen{fn: short, step: n, call: -1})
}

func (t *opdPassTracer) stepEnd(h opdHit, s *opdTG, short string) {
	vals := t.values(h)
	o, ok := s.pop(short)
	if !ok || o.step < 0 {
		return
	}
	r := &s.pass.p.Steps[o.step]
	r.DurUS = t.at(s.pass, h.At) - r.StartUS
	r.Err = t.result(h, t.args(h))
	r.Values = append(r.Values, vals...)
}

// mark is a trace marker somebody placed by hand on a line.
func (t *opdPassTracer) mark(h opdHit, s *opdTG) {
	p := s.pass
	if len(p.p.Steps) >= opdTraceMaxSteps {
		return
	}
	depth := 0
	for _, o := range s.open {
		if o.step >= 0 {
			depth++
		}
	}
	m := h.Marker
	file, line := t.rel(h.Thread.File), h.Thread.Line
	name := m.Label
	if name == "" {
		name = fmt.Sprintf("%s:%d", file[strings.LastIndexByte(file, '/')+1:], line)
	}
	fn := ""
	if h.Thread.Function != nil {
		fn = opdTraceShort(h.Thread.Function.Name)
	}
	p.p.Steps = append(p.p.Steps, opdStepRun{Step: orDefault(m.Step, m.ID), Name: name, Func: fn, Depth: depth, StartUS: t.at(p, h.At),
		Values: t.values(h), File: file, Line: line, Marker: m.ID})
}

// values are the expressions somebody asked a marker to read, masked.
func (t *opdPassTracer) values(h opdHit) (out []opdNamed) {
	if h.Thread.BreakpointInfo == nil {
		return nil
	}
	for i, e := range h.Marker.Exprs {
		if i >= len(h.Thread.BreakpointInfo.Variables) {
			break
		}
		v := h.Thread.BreakpointInfo.Variables[i]
		n := opdNamed{Name: e, Type: v.Type}
		if v.Unreadable != "" {
			n.Value = "(" + strings.TrimPrefix(v.Unreadable, "eval error: ") + ")"
		} else {
			v.Name = e[strings.LastIndexByte(e, '.')+1:]
			n.Value = opdRead(v, opdReadOpts{Tags: t.deps.Sources, Now: h.At}).Text
		}
		out = append(out, n)
	}
	return out
}

// expr is one of the marker's expressions as a string, "" when it could not be read.
func opdTraceExpr(h opdHit, name string) string {
	if h.Thread.BreakpointInfo == nil {
		return ""
	}
	for i, e := range h.Marker.Exprs {
		if e == name && i < len(h.Thread.BreakpointInfo.Variables) {
			v := &h.Thread.BreakpointInfo.Variables[i]
			if v.Unreadable != "" {
				return ""
			}
			return opdNumber(opdFollow(v).v)
		}
	}
	return ""
}

func orZero(a, b int) int {
	if a != 0 {
		return a
	}
	return b
}

// opdTraceFuncName is the last part of a function's spec: "reconcileUsers".
func opdTraceFuncName(short string) string { return short[strings.LastIndexByte(short, '.')+1:] }

// rel makes a compiled path relative to the operator's source.
func (t *opdPassTracer) rel(file string) string {
	if d := t.deps.Target.BuildDir; d != "" && strings.HasPrefix(file, strings.TrimSuffix(d, "/")+"/") {
		return file[len(strings.TrimSuffix(d, "/"))+1:]
	}
	if r, ok := opdDepRel(file); ok {
		return r
	}
	return file
}

func (t *opdPassTracer) own(file string) bool {
	if d := t.deps.Target.BuildDir; d != "" {
		return strings.HasPrefix(file, strings.TrimSuffix(d, "/")+"/")
	}
	return strings.HasPrefix(file, "/go/src/")
}

// opdTraceHelper are functions of the operator that only pass a call on: the line that says what
// was meant is the one above them.
func opdTraceHelper(fn string) bool {
	s := opdTraceShort(fn)
	for _, p := range []string{"clientcmd.", "queries.", "users.(*Manager)", "db.(*", "mysqlsh.(*", "orchestrator.", "mongo.", "k8s.", "runtime.", "postgres.Executor.", "util."} {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return strings.HasSuffix(s, ").apply") || strings.HasSuffix(s, ").patch") || strings.HasSuffix(s, ").Create") && strings.Contains(s, "Reconciler")
}

// place fills in the operator's own line behind a call, and the step when no marker told it.
func (t *opdPassTracer) place(h opdHit, s *opdTG, c *opdCall) {
	var frames []dlvStackframe
	if h.Thread.BreakpointInfo != nil {
		frames = h.Thread.BreakpointInfo.Stacktrace
	}
	if len(frames) == 0 && h.Stack != nil {
		frames, _ = h.Stack(40)
	}
	pick := -1
	for i := range frames {
		if !t.own(frames[i].File) {
			continue
		}
		if pick < 0 {
			pick = i
		}
		if !opdTraceHelper(frames[i].fn()) {
			pick = i
			break
		}
	}
	if pick >= 0 {
		f := frames[pick]
		c.File, c.Line, c.Func = t.rel(f.File), f.Line, opdTraceShort(f.fn())
	}
	// The stack is right even when the step's own marker is off. A helper that several steps use is
	// in the map under one of them, so a step that is known to be open is better than its name.
	found := false
	for i := range frames {
		fn := opdTraceShort(frames[i].fn())
		if slices.ContainsFunc(s.open, func(o opdTOpen) bool { return o.fn == fn && o.step >= 0 }) {
			break // stepNow is this one or one inside it
		}
		if st, ok := t.steps[fn]; ok && !found && st.From != "derived" {
			c.Step, found = st.ID, true
		}
	}
}

func opdTraceNum(f float64) string { return strconv.FormatFloat(math.Round(f*100)/100, 'f', -1, 64) }

func opdTraceAnd(s []string) string {
	switch len(s) {
	case 0:
		return ""
	case 1:
		return s[0]
	}
	return strings.Join(s[:len(s)-1], ", ") + " and " + s[len(s)-1]
}

// opdTraceDur is a duration as people write it: 5s, 1m30s, 250ms, 2.31 s.
func opdTraceDur(d time.Duration) string {
	if d%time.Millisecond != 0 {
		d = d.Round(time.Microsecond)
	}
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

func opdTraceMs(us int64) string {
	switch {
	case us < 0:
		return "still running"
	case us >= 1_000_000:
		return fmt.Sprintf("%.2f s", float64(us)/1e6)
	case us >= 10_000:
		return fmt.Sprintf("%d ms", us/1000)
	}
	return fmt.Sprintf("%.1f ms", float64(us)/1000)
}
