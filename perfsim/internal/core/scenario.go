package core

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A scenario is a performance test written down: the workload, what the
// application needs (objectives), the stressors to apply and when, what must be
// seen (expectations), and when to give up (abort conditions). The sim runs it
// unattended and ends with one of:
//
//	passed   every expectation held
//	failed   an expectation did not hold
//	aborted  an abort condition fired; everything was released at once
//	invalid  the run proves nothing: the baseline was not stable, or a stressor
//	         could not be started
//	stopped  someone stopped it
//
// "invalid" matters as much as "failed": a lag test in which nothing lagged
// is not a pass. DBCanvas turns the YAML a person writes into this JSON.
type Scenario struct {
	Name        string            `json:"name"`
	Title       string            `json:"title,omitempty"`
	Description string            `json:"description,omitempty"`
	Seed        uint64            `json:"seed,omitempty"`
	Workload    *WorkloadSpec     `json:"workload,omitempty"`
	Objectives  *Objectives       `json:"objectives,omitempty"`
	Steps       []ScenarioStep    `json:"steps"`
	Abort       []string          `json:"abort,omitempty"`
	Expect      map[string]string `json:"expect,omitempty"`
	// Settle is how long the workload keeps running after the last step and its
	// recoveries, before the end is measured. Default 20 s.
	Settle Dur `json:"settle,omitempty"`
	// MaxDuration ends the scenario as aborted if it runs longer. Default 1 h,
	// at most 6 h.
	MaxDuration Dur `json:"maxDuration,omitempty"`
}

// ScenarioStep is one thing done at a time after the scenario started.
type ScenarioStep struct {
	At Dur `json:"at"`
	// Exactly one of Start, Stop or Do.
	Start   string   `json:"start,omitempty"` // a stressor's id
	Stop    string   `json:"stop,omitempty"`
	Do      string   `json:"do,omitempty"` // baseline | stop-all | wait-recovered | workload | objectives | mark
	Params  Params   `json:"params,omitempty"`
	Members []string `json:"members,omitempty"`
	// Hold is a started stressor's maximum hold; it is released after it.
	Hold Dur `json:"hold,omitempty"`
	// Within is how long to wait for the cluster to recover after a started
	// stressor is released before its expectations are measured (default
	// 300 s), or how long wait-recovered waits.
	Within     Dur           `json:"within,omitempty"`
	Workload   *WorkloadSpec `json:"workload,omitempty"`
	Objectives *Objectives   `json:"objectives,omitempty"`
	// AllowUnstable lets a baseline step go on when the baseline is unstable.
	AllowUnstable bool `json:"allowUnstable,omitempty"`
	// Expect is checked over the stressor's window (from its start until the
	// cluster recovered) for a start step, or over the scenario so far for any
	// other step.
	Expect map[string]string `json:"expect,omitempty"`
	Note   string            `json:"note,omitempty"`
}

// Dur is a duration in seconds that reads 90, "90s", "1m30s" or "500ms".
type Dur float64

func (d *Dur) UnmarshalJSON(b []byte) error {
	var f float64
	if json.Unmarshal(b, &f) == nil {
		*d = Dur(f)
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("a duration is a number of seconds or a string such as \"90s\"")
	}
	if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
		*d = Dur(f)
		return nil
	}
	t, err := time.ParseDuration(strings.TrimSpace(s))
	if err != nil {
		return fmt.Errorf("duration %q: %v", s, err)
	}
	*d = Dur(t.Seconds())
	return nil
}

func (d Dur) D() time.Duration { return time.Duration(float64(d) * float64(time.Second)) }

// StepResult is what happened at one step.
type StepResult struct {
	Index  int    `json:"index"`
	At     int64  `json:"at"` // when it ran, unix seconds
	What   string `json:"what"`
	Status string `json:"status"` // ok | error | waiting | skipped
	Note   string `json:"note,omitempty"`
}

// ExpectResult is one expectation, checked.
type ExpectResult struct {
	Step   int     `json:"step"` // -1 for the scenario's own
	Metric string  `json:"metric"`
	Want   string  `json:"want"`
	Got    float64 `json:"got"`
	Unit   string  `json:"unit,omitempty"`
	OK     bool    `json:"ok"`
	Err    string  `json:"err,omitempty"`
	From   int64   `json:"from"`
	To     int64   `json:"to"`
}

// MarshalJSON writes a value that never came ("recovery" of a member still
// behind is +Inf) as "got": null with "never": true: JSON has no infinity, and
// encoding/json refuses the whole document over one, which used to leave the
// sim's state, the scenario and the run empty.
func (e ExpectResult) MarshalJSON() ([]byte, error) {
	type plain ExpectResult
	out := struct {
		plain
		Got   *float64 `json:"got"`
		Never bool     `json:"never,omitempty"`
	}{plain: plain(e)}
	if math.IsInf(e.Got, 0) || math.IsNaN(e.Got) {
		out.Never = math.IsInf(e.Got, 1)
	} else {
		g := e.Got
		out.Got = &g
	}
	return json.Marshal(out)
}

// UnmarshalJSON reads what MarshalJSON writes back.
func (e *ExpectResult) UnmarshalJSON(b []byte) error {
	type plain ExpectResult
	var in struct {
		plain
		Got   *float64 `json:"got"`
		Never bool     `json:"never"`
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return err
	}
	*e = ExpectResult(in.plain)
	switch {
	case in.Got != nil:
		e.Got = *in.Got
	case in.Never:
		e.Got = math.Inf(1)
	}
	return nil
}

// ScenarioResult is a scenario's progress and, at the end, its outcome.
type ScenarioResult struct {
	Name   string `json:"name"`
	Title  string `json:"title,omitempty"`
	Status string `json:"status"` // running | passed | failed | aborted | invalid | stopped
	// AbortAt is when the abort condition began to hold, with the rate then:
	// on a ramp, the breakpoint.
	AbortAt      int64          `json:"abortAt,omitempty"`
	AbortOps     float64        `json:"abortOps,omitempty"`
	AbortOffered float64        `json:"abortOffered,omitempty"`
	Why          string         `json:"why,omitempty"`
	Start        int64          `json:"start"`
	End          int64          `json:"end,omitempty"`
	Seed         uint64         `json:"seed"`
	Step         int            `json:"step"` // the step being run or waited for
	Steps        []StepResult   `json:"steps"`
	Expect       []ExpectResult `json:"expect"`
	RunID        string         `json:"runId,omitempty"`
	Scenario     *Scenario      `json:"scenario,omitempty"`
}

type scenarioRun struct {
	h      *Hub
	sc     Scenario
	cancel context.CancelFunc
	aborts []abortCond

	mu      sync.Mutex
	res     ScenarioResult
	abortBy string
	stopBy  string

	// The workload and objectives in force before the scenario: put back when
	// it ends, so a ramp to 20,000/s does not go on hammering the host after
	// the test is over.
	prevWork *WorkloadSpec
	prevObj  *Objectives
}

// ---------------------------------------------------------------- validation

var metricRe = regexp.MustCompile(`^([a-z][a-z0-9_]*)(?:\.([a-z0-9]+))?(?:\(([^)]*)\))?$`)
var wantRe = regexp.MustCompile(`^\s*(<=|>=|==|!=|<|>)\s*(-?[0-9.]+)\s*(ms|s|m|min|%)?\s*$`)

type metricRef struct {
	name, agg, arg string
}

func parseMetric(s string) (metricRef, error) {
	m := metricRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return metricRef{}, fmt.Errorf("metric %q: expected name, name.agg or name.agg(member)", s)
	}
	r := metricRef{name: m[1], agg: m[2], arg: m[3]}
	if _, ok := metricUnits[r.name]; !ok {
		return r, fmt.Errorf("unknown metric %q (%s)", r.name, strings.Join(metricNames(), ", "))
	}
	switch r.agg {
	case "", "peak", "max", "min", "avg", "mean", "last", "sum", "total", "pct", "p50", "p95", "p99", "p999":
	default:
		return r, fmt.Errorf("metric %q: unknown aggregate %q (peak, min, avg, last, sum, p50, p95, p99, p999, pct)", s, r.agg)
	}
	return r, nil
}

type want struct {
	op    string
	value float64
	unit  string
}

func parseWant(s string) (want, error) {
	m := wantRe.FindStringSubmatch(s)
	if m == nil {
		return want{}, fmt.Errorf("expected a comparison such as \"< 50ms\", not %q", s)
	}
	v, _ := strconv.ParseFloat(m[2], 64)
	return want{op: m[1], value: v, unit: m[3]}, nil
}

// in converts the wanted value into the metric's own unit.
func (w want) in(unit string) float64 {
	v := w.value
	switch {
	case unit == "ms" && w.unit == "s":
		v *= 1000
	case unit == "ms" && (w.unit == "m" || w.unit == "min"):
		v *= 60000
	case unit == "s" && w.unit == "ms":
		v /= 1000
	case unit == "s" && (w.unit == "m" || w.unit == "min"):
		v *= 60
	}
	return v
}

func (w want) holds(got float64) bool {
	switch w.op {
	case "<":
		return got < w.value
	case "<=":
		return got <= w.value
	case ">":
		return got > w.value
	case ">=":
		return got >= w.value
	case "==":
		return got == w.value
	case "!=":
		return got != w.value
	}
	return false
}

// metricUnits is every metric a scenario can name, with its unit and default
// aggregate.
var metricUnits = map[string][2]string{
	"lag": {"s", "peak"}, "recvq": {"", "peak"}, "rtt": {"ms", "peak"},
	"p50": {"ms", "peak"}, "p95": {"ms", "peak"}, "p99": {"ms", "peak"}, "p999": {"ms", "peak"}, "max": {"ms", "peak"},
	"lat": {"ms", "p99"}, "reads": {"ms", "p99"}, "writes": {"ms", "p99"},
	"wq": {"/s", "avg"}, "rq": {"/s", "avg"}, "ops": {"/s", "avg"}, "tq": {"/s", "avg"},
	"errors": {"", "sum"}, "violations": {"s", "sum"}, "down": {"", "peak"},
	"lockw": {"", "peak"}, "conns": {"", "peak"}, "fc": {"", "peak"}, "backlog": {"", "peak"}, "diskreads": {"/s", "avg"},
	"skipped": {"", "sum"}, "rejected": {"", "sum"}, "retries": {"", "sum"}, "queue": {"", "peak"}, "schedlag": {"ms", "peak"},
	"recovery": {"s", "last"}, "recovered": {"", "last"},
	"simcpu": {"%", "peak"}, "simbusy": {"s", "sum"},
}

func metricNames() []string {
	out := make([]string, 0, len(metricUnits))
	for k := range metricUnits {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// abortCond is "metric op value [for Ns]": the run is aborted when the metric
// meets the condition in every second of the last N (default 1).
type abortCond struct {
	text   string
	metric metricRef
	want   want
	secs   int
}

var abortRe = regexp.MustCompile(`^\s*(\S+)\s*(<=|>=|==|!=|<|>)\s*(-?[0-9.]+)\s*(ms|s|%)?\s*(?:for\s+([0-9]+)\s*s)?\s*$`)

func parseAbort(s string) (abortCond, error) {
	m := abortRe.FindStringSubmatch(s)
	if m == nil {
		return abortCond{}, fmt.Errorf("abort %q: expected \"metric < value [for Ns]\"", s)
	}
	mr, err := parseMetric(m[1])
	if err != nil {
		return abortCond{}, err
	}
	switch mr.name {
	case "recovery", "recovered", "lat", "reads", "writes":
		return abortCond{}, fmt.Errorf("abort %q: %s is measured over a window, not a second", s, mr.name)
	}
	v, _ := strconv.ParseFloat(m[3], 64)
	secs := 1
	if m[5] != "" {
		secs, _ = strconv.Atoi(m[5])
	}
	return abortCond{text: s, metric: mr, want: want{op: m[2], value: v, unit: m[4]}, secs: max(1, secs)}, nil
}

// Validate checks a scenario before anything is done to the cluster.
func (h *Hub) validateScenario(sc *Scenario) ([]abortCond, error) {
	if sc.Name == "" {
		sc.Name = "scenario"
	}
	if len(sc.Steps) == 0 {
		return nil, fmt.Errorf("a scenario needs at least one step")
	}
	if sc.MaxDuration == 0 {
		sc.MaxDuration = 3600
	}
	if sc.MaxDuration < 10 || sc.MaxDuration > 6*3600 {
		return nil, fmt.Errorf("maxDuration must be 10 s – 6 h")
	}
	if sc.Settle == 0 {
		sc.Settle = 20
	}
	if sc.Workload != nil {
		w := *sc.Workload
		if sc.Seed != 0 {
			w.Seed = sc.Seed
		}
		if _, err := w.Normalize(); err != nil {
			return nil, fmt.Errorf("workload: %v", err)
		}
	}
	dials := map[string]Dial{}
	for _, d := range h.allDials() {
		dials[d.ID] = d
	}
	checkExpect := func(where string, m map[string]string) error {
		for k, v := range m {
			if _, err := parseMetric(k); err != nil {
				return fmt.Errorf("%s: %v", where, err)
			}
			if _, err := parseWant(v); err != nil {
				return fmt.Errorf("%s: %s: %v", where, k, err)
			}
		}
		return nil
	}
	if err := checkExpect("expect", sc.Expect); err != nil {
		return nil, err
	}
	last := Dur(-1)
	for i, st := range sc.Steps {
		where := fmt.Sprintf("step %d", i+1)
		if st.At < last {
			return nil, fmt.Errorf("%s: steps must be in order of at", where)
		}
		last = st.At
		n := 0
		for _, s := range []string{st.Start, st.Stop, st.Do} {
			if s != "" {
				n++
			}
		}
		if n != 1 {
			return nil, fmt.Errorf("%s: give exactly one of start, stop or do", where)
		}
		if id := st.Start + st.Stop; id != "" {
			d, ok := dials[id]
			if !ok {
				return nil, fmt.Errorf("%s: no stressor %q on this target", where, id)
			}
			if st.Start != "" && d.Members != "" && len(st.Members) == 0 {
				return nil, fmt.Errorf("%s: %s acts on members; list them", where, id)
			}
		}
		switch st.Do {
		case "", "baseline", "stop-all", "wait-recovered", "mark":
		case "workload":
			if st.Workload == nil {
				return nil, fmt.Errorf("%s: do: workload needs a workload", where)
			}
			if _, err := st.Workload.Normalize(); err != nil {
				return nil, fmt.Errorf("%s: workload: %v", where, err)
			}
		case "objectives":
			if st.Objectives == nil {
				return nil, fmt.Errorf("%s: do: objectives needs objectives", where)
			}
		default:
			return nil, fmt.Errorf("%s: unknown do %q (baseline, stop-all, wait-recovered, workload, objectives, mark)", where, st.Do)
		}
		if err := checkExpect(where+" expect", st.Expect); err != nil {
			return nil, err
		}
	}
	var aborts []abortCond
	for _, a := range sc.Abort {
		c, err := parseAbort(a)
		if err != nil {
			return nil, err
		}
		aborts = append(aborts, c)
	}
	return aborts, nil
}

// ---------------------------------------------------------------- running

// RunScenario validates and starts a scenario. Only one runs at a time.
func (h *Hub) RunScenario(sc Scenario) (*ScenarioResult, error) {
	h.mu.Lock()
	ready, busy := h.ready, h.scen != nil && h.scen.running()
	h.mu.Unlock()
	if !ready {
		return nil, errf("not connected to the database yet")
	}
	if busy {
		return nil, errf("a scenario is already running")
	}
	aborts, err := h.validateScenario(&sc)
	if err != nil {
		return nil, err
	}
	// The seed is chosen now, so the answer to "run" already names it and
	// the same scenario can be run again with exactly these operations.
	if sc.Seed == 0 {
		sc.Seed = rand.Uint64()>>12 | 1
	}
	ctx, cancel := context.WithCancel(h.ctx)
	r := &scenarioRun{h: h, sc: sc, cancel: cancel, aborts: aborts}
	scCopy := sc
	r.res = ScenarioResult{Name: sc.Name, Title: sc.Title, Status: "running", Start: time.Now().Unix(), Seed: sc.Seed, Steps: []StepResult{}, Expect: []ExpectResult{}, Scenario: &scCopy}
	h.mu.Lock()
	h.scen = r
	h.mu.Unlock()
	go r.run(ctx)
	res := r.result()
	return &res, nil
}

// ScenarioState is the running or last scenario.
func (h *Hub) ScenarioState() *ScenarioResult {
	h.mu.Lock()
	r := h.scen
	h.mu.Unlock()
	if r == nil {
		return nil
	}
	res := r.result()
	return &res
}

// StopScenario stops the running scenario and releases everything.
func (h *Hub) StopScenario() error {
	h.mu.Lock()
	r := h.scen
	h.mu.Unlock()
	if r == nil || !r.running() {
		return errf("no scenario is running")
	}
	r.mu.Lock()
	r.stopBy = "stopped by hand"
	r.mu.Unlock()
	r.cancel()
	return nil
}

func (r *scenarioRun) running() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.res.Status == "running"
}

func (r *scenarioRun) result() ScenarioResult {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.res
	out.Steps = append([]StepResult(nil), r.res.Steps...)
	out.Expect = append([]ExpectResult(nil), r.res.Expect...)
	return out
}

func (r *scenarioRun) stepNote(i int, what, status, note string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k := range r.res.Steps {
		if r.res.Steps[k].Index == i && r.res.Steps[k].What == what {
			r.res.Steps[k].Status, r.res.Steps[k].Note = status, note
			return
		}
	}
	r.res.Steps = append(r.res.Steps, StepResult{Index: i, At: time.Now().Unix(), What: what, Status: status, Note: note})
}

// tick is called by the hub every second with the new point: it checks the
// abort conditions.
func (r *scenarioRun) tick(Point) {
	if !r.running() || len(r.aborts) == 0 {
		return
	}
	h := r.h
	h.mu.Lock()
	pts := h.points
	galera := galeraTopo(h.info)
	h.mu.Unlock()
	for _, c := range r.aborts {
		if len(pts) < c.secs {
			continue
		}
		all := true
		for _, p := range pts[len(pts)-c.secs:] {
			if p.T < r.res.Start {
				all = false
				break
			}
			v, unit, _ := pointValue(p, c.metric, galera)
			if !c.want.holdsIn(v, unit) {
				all = false
				break
			}
		}
		if all {
			// Where the condition began is the useful number: on a ramp it is
			// the breakpoint.
			first := pts[len(pts)-c.secs]
			at := fmt.Sprintf(" (it began at %s, at %.0f ops/s completed", time.Unix(first.T, 0).Format("15:04:05"), first.WQ+first.RQ)
			if first.Off > 0 {
				at += fmt.Sprintf(", %.0f/s offered", first.Off)
			}
			at += ")"
			r.mu.Lock()
			if r.abortBy == "" {
				r.abortBy = c.text + at
				r.res.AbortAt = first.T
				r.res.AbortOps = first.WQ + first.RQ
				r.res.AbortOffered = first.Off
			}
			r.mu.Unlock()
			r.cancel()
			return
		}
	}
}

func (w want) holdsIn(got float64, unit string) bool {
	x := w
	x.value = w.in(unit)
	return x.holds(got)
}

type pendingExpect struct {
	step   int
	seq    int // the band of the stressor the step started
	within time.Duration
	expect map[string]string
	start  int64
}

func (r *scenarioRun) run(ctx context.Context) {
	h := r.h
	sc := r.sc
	defer r.cancel()
	deadline := time.Now().Add(sc.MaxDuration.D())
	maxCtx, cancelMax := context.WithDeadline(ctx, deadline)
	defer cancelMax()

	h.eventKind("info", "scenario", fmt.Sprintf("Scenario %q started (%d steps)", sc.Name, len(sc.Steps)))
	prev := h.work.Spec()
	h.mu.Lock()
	prevObj := h.settings.Objectives
	h.mu.Unlock()
	r.prevWork, r.prevObj = &prev, &prevObj
	if sc.Objectives != nil {
		h.SetObjectives(*sc.Objectives)
	}
	spec := h.work.Spec()
	if sc.Workload != nil {
		spec = *sc.Workload
	}
	spec.Seed = sc.Seed
	got, err := h.SetWorkload(spec)
	if err != nil {
		r.finish("invalid", "workload: "+err.Error(), nil)
		return
	}
	r.mu.Lock()
	r.res.Seed = got.Seed
	r.mu.Unlock()

	t0 := time.Now()
	var pending []pendingExpect
	invalid := ""
	for i, st := range sc.Steps {
		r.mu.Lock()
		r.res.Step = i + 1
		r.mu.Unlock()
		if !sleepUntil(maxCtx, t0.Add(st.At.D()), func() { pending = r.resolve(pending, false) }) {
			break
		}
		what := describeStep(st)
		switch {
		case st.Start != "":
			p := Params{}
			for k, v := range st.Params {
				p[k] = v
			}
			if st.Hold > 0 {
				p["hold"] = int(float64(st.Hold))
			}
			if err := h.Start(st.Start, p, st.Members); err != nil {
				r.stepNote(i+1, what, "error", err.Error())
				invalid = fmt.Sprintf("step %d: %s could not start: %v", i+1, st.Start, err)
			} else {
				r.stepNote(i+1, what, "ok", "")
				seq := h.activeSeq(st.Start)
				if st.Hold > 0 && !dialHasHold(h, st.Start) {
					// A stressor with no maximum hold of its own: the scenario's
					// hold releases it.
					id := st.Start
					time.AfterFunc(st.Hold.D(), func() {
						if h.activeSeq(id) == seq {
							h.Stop(id, "hold")
						}
					})
				}
				within := st.Within.D()
				if within == 0 {
					within = recoveryGiveUp * time.Second
				}
				if len(st.Expect) > 0 {
					pending = append(pending, pendingExpect{step: i + 1, seq: seq, within: within, expect: st.Expect, start: time.Now().Unix()})
				}
			}
		case st.Stop != "":
			if err := h.Stop(st.Stop, "user"); err != nil {
				r.stepNote(i+1, what, "error", err.Error())
			} else {
				r.stepNote(i+1, what, "ok", "")
			}
		case st.Do == "baseline":
			b := h.setBaseline(true)
			// A host that is briefly busy (a deploy next door, a cache
			// warming) should not void the run: measure again every 2 s for
			// up to 30 s before calling the baseline unstable. A workload that
			// completes nothing is not waited for: it will not change.
			// Right after the workload changed there may be nothing (or too
			// little) to measure yet: that is waited for even when an
			// unsteady baseline is allowed.
			short := func(b *Baseline) bool { return b == nil || b.Secs < 5 }
			idle := func(b *Baseline) bool { return b != nil && !short(b) && b.WQ+b.RQ == 0 }
			for tries := 0; (short(b) || !b.Stable && !st.AllowUnstable && !idle(b)) && tries < 15; tries++ {
				why := "too little measured since the workload changed"
				if !short(b) {
					why = "unsteady, measuring again: " + b.Why
				}
				r.stepNote(i+1, what, "waiting", why)
				select {
				case <-maxCtx.Done():
				case <-time.After(2 * time.Second):
				}
				if maxCtx.Err() != nil {
					break
				}
				b = h.setBaseline(true)
			}
			// One event for the step, with the baseline it settled on.
			h.SetBaseline()
			if b != nil {
				h.mu.Lock()
				b = h.baseline
				h.mu.Unlock()
			}
			switch {
			case b == nil:
				r.stepNote(i+1, what, "error", "nothing measured yet")
				invalid = fmt.Sprintf("step %d: no baseline could be measured", i+1)
			case !b.Stable && !st.AllowUnstable:
				r.stepNote(i+1, what, "error", b.Why)
				invalid = fmt.Sprintf("step %d: baseline unstable: %s", i+1, b.Why)
			default:
				r.stepNote(i+1, what, "ok", fmt.Sprintf("%.0f ops/s ±%.0f%%, p99 %.1f ms", b.WQ+b.RQ, b.OpsCV*100, b.P99))
			}
		case st.Do == "stop-all":
			n := h.StopAll("all")
			r.stepNote(i+1, what, "ok", fmt.Sprintf("%d released", n))
		case st.Do == "wait-recovered":
			r.stepNote(i+1, what, "waiting", "")
			within := st.Within.D()
			if within == 0 {
				within = recoveryGiveUp * time.Second
			}
			ok := waitFor(maxCtx, within, func() bool {
				pending = r.resolve(pending, false)
				return h.allRecovered()
			})
			if ok {
				r.stepNote(i+1, what, "ok", "")
			} else {
				r.stepNote(i+1, what, "error", "not recovered within "+within.String())
				r.addExpect(ExpectResult{Step: i + 1, Metric: "recovered", Want: "within " + within.String(), OK: false, Err: "the cluster did not recover", To: time.Now().Unix()})
			}
		case st.Do == "workload":
			s := *st.Workload
			if s.Seed == 0 {
				s.Seed = got.Seed
			}
			if _, err := h.SetWorkload(s); err != nil {
				r.stepNote(i+1, what, "error", err.Error())
			} else {
				r.stepNote(i+1, what, "ok", "")
			}
		case st.Do == "objectives":
			h.SetObjectives(*st.Objectives)
			r.stepNote(i+1, what, "ok", "")
		case st.Do == "mark":
			h.eventKind("neutral", "scenario", "Scenario: "+nz(st.Note, "mark"))
			r.stepNote(i+1, what, "ok", st.Note)
		}
		if invalid != "" {
			break
		}
		if st.Start == "" && len(st.Expect) > 0 {
			r.check(i+1, st.Expect, r.res.Start, time.Now().Unix(), 0)
		}
	}

	if invalid == "" && maxCtx.Err() == nil {
		// Wait for every started stressor's window to close, then settle.
		r.mu.Lock()
		r.res.Step = len(sc.Steps) + 1
		r.mu.Unlock()
		waitFor(maxCtx, 2*recoveryGiveUp*time.Second, func() bool {
			pending = r.resolve(pending, false)
			return len(pending) == 0
		})
		sleepUntil(maxCtx, time.Now().Add(sc.Settle.D()), nil)
	}
	pending = r.resolve(pending, true)

	r.mu.Lock()
	abortBy, stopBy := r.abortBy, r.stopBy
	r.mu.Unlock()
	switch {
	case abortBy != "":
		r.finish("aborted", "abort condition: "+abortBy, nil)
	case stopBy != "":
		r.finish("stopped", stopBy, nil)
	case maxCtx.Err() != nil && ctx.Err() == nil:
		r.finish("aborted", "ran longer than maxDuration ("+sc.MaxDuration.D().String()+")", nil)
	case invalid != "":
		r.finish("invalid", invalid, nil)
	default:
		r.check(-1, sc.Expect, r.res.Start, time.Now().Unix(), 0)
		r.finish("", "", nil)
	}
}

// resolve checks the expectations of started stressors whose window has
// closed: released, and recovered or out of time. With force, every one is
// checked now.
func (r *scenarioRun) resolve(pending []pendingExpect, force bool) []pendingExpect {
	if len(pending) == 0 {
		return pending
	}
	h := r.h
	h.mu.Lock()
	var bands []Band
	bands = append(bands, h.bands...)
	pts := h.points
	base := h.baseline
	galera := galeraTopo(h.info)
	h.mu.Unlock()
	now := time.Now().Unix()
	out := pending[:0]
	for _, pe := range pending {
		var band *Band
		for i := range bands {
			if bands[i].Seq == pe.seq {
				band = &bands[i]
			}
		}
		if band == nil {
			r.check(pe.step, pe.expect, pe.start, now, 0)
			continue
		}
		im := impactOf(*band, pts, base, galera, now)
		closed := band.End != nil && (im.Recovered || time.Duration(now-*band.End)*time.Second >= pe.within)
		if !closed && !force {
			out = append(out, pe)
			continue
		}
		to := now
		if band.End != nil && im.Recovered {
			to = *band.End + int64(im.RecoveredAfter)
		}
		r.check(pe.step, pe.expect, band.Start, to, band.Seq)
	}
	return out
}

func (r *scenarioRun) addExpect(e ExpectResult) {
	r.mu.Lock()
	r.res.Expect = append(r.res.Expect, e)
	r.mu.Unlock()
}

// check evaluates expectations over [from, to]; seq, when not 0, is the band
// the recovery metrics refer to.
func (r *scenarioRun) check(step int, exp map[string]string, from, to int64, seq int) {
	keys := make([]string, 0, len(exp))
	for k := range exp {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		e := ExpectResult{Step: step, Metric: k, Want: exp[k], From: from, To: to}
		mr, err1 := parseMetric(k)
		w, err2 := parseWant(exp[k])
		if err1 != nil || err2 != nil {
			e.Err = fmt.Sprint(err1, err2)
			r.addExpect(e)
			continue
		}
		v, unit, err := r.h.windowValue(mr, from, to, seq)
		e.Got, e.Unit = v, unit
		if err != nil {
			e.Err = err.Error()
		} else {
			e.OK = w.holdsIn(v, unit)
		}
		r.addExpect(e)
	}
}

func (r *scenarioRun) finish(status, why string, _ error) {
	h := r.h
	n := h.StopAll("all")
	// A run in which the sim was its own bottleneck measured the sim: say so
	// rather than pass or fail it. Aborts and stops keep their own reason.
	if status == "" || status == "failed" {
		if busy, secs := r.simBusySecs(); secs > 0 && busy*10 > secs {
			status, why = "invalid", fmt.Sprintf("the sim itself was at its limit for %d of %d s (its CPU, or late arrivals): what it measured includes its own delay — lower the load or give the sim more CPU", busy, secs)
		}
	}
	r.mu.Lock()
	if status == "" {
		status = "passed"
		for _, e := range r.res.Expect {
			if !e.OK {
				status, why = "failed", fmt.Sprintf("%s %s (got %s)", e.Metric, e.Want, fmtGot(e))
				break
			}
		}
	}
	r.res.Status, r.res.Why, r.res.End = status, why, time.Now().Unix()
	res := r.res
	r.mu.Unlock()
	level := map[string]string{"passed": "ok", "failed": "bad", "aborted": "bad", "invalid": "warn", "stopped": "warn"}[status]
	msg := fmt.Sprintf("Scenario %q %s", r.sc.Name, status)
	if why != "" {
		msg += ": " + why
	}
	if n > 0 {
		msg += fmt.Sprintf(" (%d stressor(s) released)", n)
	}
	h.eventKind(level, "scenario", msg)
	run := h.buildRun(res.Start, res.End, r.sc.Name)
	run.Result = status
	run.Scenario = &res
	// The run is built with the scenario's workload; now the one from before
	// comes back.
	if r.prevWork != nil {
		if _, err := h.SetWorkload(*r.prevWork); err != nil {
			h.eventKind("warn", "workload", "Could not put back the workload from before the scenario: "+err.Error())
		}
	}
	if r.prevObj != nil {
		h.SetObjectives(*r.prevObj)
	}
	if sum, err := h.saveRun(run); err == nil {
		r.mu.Lock()
		r.res.RunID = sum.ID
		r.mu.Unlock()
	}
}

func fmtGot(e ExpectResult) string {
	if e.Err != "" {
		return e.Err
	}
	if math.IsInf(e.Got, 1) {
		return "never"
	}
	return strconv.FormatFloat(e.Got, 'f', -1, 64) + e.Unit
}

func describeStep(st ScenarioStep) string {
	switch {
	case st.Start != "":
		s := "start " + st.Start
		if len(st.Members) > 0 {
			s += " on " + strings.Join(st.Members, ", ")
		}
		if st.Hold > 0 {
			s += fmt.Sprintf(" for %s", st.Hold.D())
		}
		return s
	case st.Stop != "":
		return "stop " + st.Stop
	}
	return st.Do
}

// sleepUntil waits until t, calling each (if any) every second. It returns
// false when ctx ended first.
func sleepUntil(ctx context.Context, t time.Time, each func()) bool {
	for {
		d := time.Until(t)
		if d <= 0 {
			return ctx.Err() == nil
		}
		sleepCtx(ctx, min(d, time.Second))
		if ctx.Err() != nil {
			return false
		}
		if each != nil {
			each()
		}
	}
}

// waitFor polls cond every second for up to d; it reports whether cond held.
func waitFor(ctx context.Context, d time.Duration, cond func() bool) bool {
	end := time.Now().Add(d)
	for {
		if cond() {
			return true
		}
		if time.Now().After(end) || ctx.Err() != nil {
			return false
		}
		sleepCtx(ctx, time.Second)
	}
}

// activeSeq is the band of a stressor that is on.
func (h *Hub) activeSeq(id string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	if a, ok := h.active[id]; ok {
		return a.band.Seq
	}
	return 0
}

// allRecovered reports whether nothing is on and every ended band recovered.
func (h *Hub) allRecovered() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.active) > 0 {
		return false
	}
	galera := galeraTopo(h.info)
	now := time.Now().Unix()
	for _, b := range h.bands {
		if b.End == nil {
			return false
		}
		if now-*b.End > recoveryGiveUp {
			continue
		}
		if !impactOf(b, h.points, h.baseline, galera, now).Recovered {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------- metrics

// pointValue is one second's value of a metric.
func pointValue(p Point, m metricRef, galera bool) (float64, string, error) {
	unit := metricUnits[m.name][0]
	member := func(mp map[string]float64) float64 {
		if m.arg != "" {
			return mp[m.arg]
		}
		return maxOf(mp)
	}
	switch m.name {
	case "lag":
		if galera && m.arg == "" {
			return maxOf(p.Lag), unit, nil
		}
		return member(p.Lag), unit, nil
	case "recvq":
		return member(p.RecvQ), unit, nil
	case "rtt":
		return p.RTT, unit, nil
	case "p50":
		return p.P50, unit, nil
	case "p95":
		return p.P95, unit, nil
	case "p99":
		return p.P99, unit, nil
	case "p999":
		return p.P999, unit, nil
	case "max":
		return p.Max, unit, nil
	case "wq":
		return p.WQ, unit, nil
	case "rq":
		return p.RQ, unit, nil
	case "tq":
		return p.TQ, unit, nil
	case "ops":
		return p.WQ + p.RQ, unit, nil
	case "errors":
		if m.arg != "" {
			return p.ErrK[m.arg], unit, nil
		}
		if m.agg == "pct" {
			if tot := p.WQ + p.RQ + p.Errs; tot > 0 {
				return p.Errs / tot * 100, "%", nil
			}
			return 0, "%", nil
		}
		return p.Errs, unit, nil
	case "violations":
		if p.Viol {
			return 1, unit, nil
		}
		return 0, unit, nil
	case "down":
		return float64(p.Down), unit, nil
	case "lockw":
		return p.LockW, unit, nil
	case "conns":
		return p.Conns, unit, nil
	case "fc":
		return p.FC, unit, nil
	case "backlog":
		return p.Backlog, unit, nil
	case "diskreads":
		return p.DiskReads, unit, nil
	case "simcpu":
		return p.SimCPU * 100, unit, nil
	case "simbusy":
		if p.SimBusy {
			return 1, unit, nil
		}
		return 0, unit, nil
	case "skipped":
		return p.Skip, unit, nil
	case "rejected":
		return p.Rej, unit, nil
	case "retries":
		return p.Retry, unit, nil
	case "queue":
		return float64(p.Queue), unit, nil
	case "schedlag":
		return p.SLag, unit, nil
	}
	return 0, unit, fmt.Errorf("%s is not a per-second metric", m.name)
}

// windowValue is a metric over [from, to]. seq names the band recovery refers
// to; for a scenario-wide expectation, recovery(id) names the stressor.
func (h *Hub) windowValue(m metricRef, from, to int64, seq int) (float64, string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	galera := galeraTopo(h.info)
	unit, agg := metricUnits[m.name][0], m.agg
	if agg == "" {
		agg = metricUnits[m.name][1]
	}
	switch m.name {
	case "recovery", "recovered":
		var band *Band
		for i := range h.bands {
			b := &h.bands[i]
			if (seq != 0 && b.Seq == seq) || (seq == 0 && m.arg != "" && b.ID == m.arg) {
				band = b
			}
		}
		if band == nil {
			return 0, unit, fmt.Errorf("no stressor window to measure recovery in (name it: recovery(<stressor id>))")
		}
		im := impactOf(*band, h.points, h.baseline, galera, time.Now().Unix())
		if m.name == "recovered" {
			if im.Recovered {
				return 1, unit, nil
			}
			return 0, unit, nil
		}
		if !im.Recovered {
			return math.Inf(1), unit, nil
		}
		return float64(im.RecoveredAfter), unit, nil
	case "lat", "reads", "writes":
		if m.name != "lat" {
			return 0, unit, fmt.Errorf("%s: per-class latency over a window is not kept; use p99 of the per-second series (rp99, wp99 on the timeline)", m.name)
		}
		win := NewHist()
		for i, p := range h.points {
			if p.T >= from && p.T <= to && i < len(h.hists) && h.hists[i] != nil {
				win.Merge(h.hists[i])
			}
		}
		q := map[string]float64{"p50": .5, "p95": .95, "p99": .99, "p999": .999, "max": 1, "peak": 1}[agg]
		if q == 0 {
			return 0, unit, fmt.Errorf("lat takes p50, p95, p99, p999 or max")
		}
		if win.Count() == 0 {
			return 0, unit, fmt.Errorf("no operation completed in the window")
		}
		return win.QuantileMs(q), unit, nil
	}
	var xs []float64
	for _, p := range h.points {
		if p.T < from || p.T > to {
			continue
		}
		v, u, err := pointValue(p, m, galera)
		if err != nil {
			return 0, unit, err
		}
		unit = u
		xs = append(xs, v)
	}
	if len(xs) == 0 {
		return 0, unit, fmt.Errorf("no seconds measured in the window")
	}
	if m.name == "errors" && m.agg == "pct" {
		// The share over the whole window, not the peak second's.
		var errs, tot float64
		for _, p := range h.points {
			if p.T >= from && p.T <= to {
				errs += p.Errs
				tot += p.WQ + p.RQ + p.Errs
			}
		}
		if tot == 0 {
			return 0, "%", nil
		}
		return errs / tot * 100, "%", nil
	}
	return aggregate(xs, agg), unit, nil
}

func aggregate(xs []float64, agg string) float64 {
	switch agg {
	case "peak", "max":
		v := xs[0]
		for _, x := range xs {
			v = math.Max(v, x)
		}
		return v
	case "min":
		v := xs[0]
		for _, x := range xs {
			v = math.Min(v, x)
		}
		return v
	case "avg", "mean":
		s := 0.0
		for _, x := range xs {
			s += x
		}
		return s / float64(len(xs))
	case "last":
		return xs[len(xs)-1]
	case "sum", "total":
		s := 0.0
		for _, x := range xs {
			s += x
		}
		return s
	case "p50", "p95", "p99", "p999":
		q := map[string]float64{"p50": .5, "p95": .95, "p99": .99, "p999": .999}[agg]
		c := append([]float64(nil), xs...)
		sort.Float64s(c)
		return c[int(q*float64(len(c)-1))]
	}
	return xs[len(xs)-1]
}

func dialHasHold(h *Hub, id string) bool {
	for _, d := range h.allDials() {
		if d.ID == id {
			for _, p := range d.Params {
				if p.Key == "hold" {
					return true
				}
			}
		}
	}
	return false
}

// simBusySecs counts the seconds of this run in which the sim was at its own
// limit, and the run's seconds.
func (r *scenarioRun) simBusySecs() (busy, secs int) {
	h := r.h
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, p := range h.points {
		if p.T < r.res.Start {
			continue
		}
		secs++
		if p.SimBusy {
			busy++
		}
	}
	return busy, secs
}
