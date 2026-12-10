package core

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"math/rand/v2"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ---------------------------------------------------------------- histograms

func TestHistQuantilesWithinBucketError(t *testing.T) {
	h := NewHist()
	for v := uint64(1); v <= 100000; v++ {
		h.Record(v)
	}
	for _, c := range []struct {
		q    float64
		want float64
	}{{.5, 50000}, {.9, 90000}, {.99, 99000}, {.999, 99900}} {
		got := float64(h.Quantile(c.q))
		if math.Abs(got-c.want)/c.want > 0.035 {
			t.Errorf("q%.3f = %.0f, want %.0f ±3.5%%", c.q, got, c.want)
		}
	}
	if h.Max() != 100000 || h.Quantile(1) != 100000 || h.Count() != 100000 {
		t.Errorf("max %d, q1 %d, count %d", h.Max(), h.Quantile(1), h.Count())
	}
	// Small values are exact.
	s := NewHist()
	for _, v := range []uint64{3, 3, 7, 60} {
		s.Record(v)
	}
	if s.Quantile(.5) != 3 || s.Quantile(.99) != 60 {
		t.Errorf("small: q50 %d q99 %d", s.Quantile(.5), s.Quantile(.99))
	}
}

// A window's percentile is the percentile of its operations, which adding
// per-second histograms gives exactly — and averaging per-second p99s does not.
func TestHistMergeIsTheWindow(t *testing.T) {
	a, b, all := NewHist(), NewHist(), NewHist()
	for i := uint64(0); i < 990; i++ {
		a.Record(1000)
		all.Record(1000)
	}
	for i := uint64(0); i < 10; i++ {
		b.Record(5_000_000) // one bad second: ten 5 s operations
		all.Record(5_000_000)
	}
	m := NewHist()
	m.Merge(a)
	m.Merge(b)
	if m.Quantile(.995) != all.Quantile(.995) || m.Count() != 1000 || m.Max() != 5_000_000 {
		t.Fatalf("merge differs: %d vs %d", m.Quantile(.995), all.Quantile(.995))
	}
	j := HistFromJSON(m.JSON())
	if j.Quantile(.99) != m.Quantile(.99) || j.Max() != m.Max() {
		t.Error("JSON round trip changed the histogram")
	}
	cells := m.Buckets([]float64{0, 2, 10000})
	if cells[0] != 990 || cells[1] != 10 {
		t.Errorf("heat map cells %v", cells)
	}
}

// ---------------------------------------------------------------- keys

func share(kg KeyGen, top int, n int) float64 {
	r := rand.New(rand.NewPCG(1, 2))
	count := map[int]int{}
	for i := 0; i < n; i++ {
		count[kg.Next(r)]++
	}
	var cs []int
	for _, c := range count {
		cs = append(cs, c)
	}
	// sort descending
	for i := range cs {
		for j := i + 1; j < len(cs); j++ {
			if cs[j] > cs[i] {
				cs[i], cs[j] = cs[j], cs[i]
			}
		}
	}
	s := 0
	for i := 0; i < top && i < len(cs); i++ {
		s += cs[i]
	}
	return float64(s) / float64(n)
}

func TestKeyDistributions(t *testing.T) {
	u, _ := NewKeyGen(KeySpec{}, 10000)
	z, _ := NewKeyGen(KeySpec{Dist: "zipfian"}, 10000)
	hs, _ := NewKeyGen(KeySpec{Dist: "hotset", HotKeysPct: 1, HotOpsPct: 90}, 10000)
	if s := share(u, 100, 50000); s > 0.03 {
		t.Errorf("uniform: the busiest 1%% of keys took %.0f%%", s*100)
	}
	if s := share(z, 100, 50000); s < 0.4 {
		t.Errorf("zipfian 0.99: the busiest 1%% of keys took only %.0f%%", s*100)
	}
	if s := share(hs, 100, 50000); s < 0.85 || s > 0.95 {
		t.Errorf("hotset 1%%/90%%: the busiest 1%% of keys took %.0f%%", s*100)
	}
	for _, kg := range []KeyGen{u, z, hs} {
		r := rand.New(rand.NewPCG(9, 9))
		for i := 0; i < 10000; i++ {
			if k := kg.Next(r); k < 1 || k > 10000 {
				t.Fatalf("%s: key %d out of range", kg.Describe(), k)
			}
		}
	}
	// The same seed gives the same keys.
	r1, r2 := rand.New(rand.NewPCG(5, 6)), rand.New(rand.NewPCG(5, 6))
	for i := 0; i < 100; i++ {
		if z.Next(r1) != z.Next(r2) {
			t.Fatal("zipfian is not reproducible from a seed")
		}
	}
	if _, err := NewKeyGen(KeySpec{Dist: "pareto"}, 10); err == nil {
		t.Error("an unknown distribution was accepted")
	}
}

// ---------------------------------------------------------------- errors

func TestClassifyError(t *testing.T) {
	for msg, want := range map[string]string{
		"Error 1213 (40001): Deadlock found when trying to get lock":                  "deadlock",
		"Error 1205: Lock wait timeout exceeded; try restarting transaction":          "lockwait",
		"Error 1040: Too many connections":                                            "conns",
		"FATAL: sorry, too many clients already":                                      "conns",
		"Error 1290: The MySQL server is running with the --read-only option":         "readonly",
		"(NotWritablePrimary) not primary":                                            "readonly",
		"dial tcp 10.0.0.2:3306: connect: connection refused":                         "connection",
		"ERROR: could not serialize access due to concurrent update (SQLSTATE 40001)": "serialization",
		"something else entirely":                                                     "other",
	} {
		if got := ClassifyError(errors.New(msg)); got != want {
			t.Errorf("%q: %s, want %s", msg, got, want)
		}
	}
	if ClassifyError(context.DeadlineExceeded) != "timeout" {
		t.Error("a deadline is a timeout")
	}
}

// ---------------------------------------------------------------- workload

// stubEngine runs operations in a fixed time, and can be stalled.
type stubEngine struct {
	Engine
	service time.Duration
	stalled atomic.Bool
	fail    func(op Op) error
	execs   atomic.Int64
	mu      sync.Mutex
	stall   chan struct{}
}

func newStub(service time.Duration) *stubEngine {
	return &stubEngine{service: service, stall: make(chan struct{})}
}

func (s *stubEngine) Exec(ctx context.Context, op Op) error {
	s.execs.Add(1)
	if s.stalled.Load() {
		s.mu.Lock()
		ch := s.stall
		s.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if s.fail != nil {
		if err := s.fail(op); err != nil {
			return err
		}
	}
	select {
	case <-time.After(s.service):
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

func (s *stubEngine) setStall(on bool) {
	if on {
		s.mu.Lock()
		s.stall = make(chan struct{})
		s.mu.Unlock()
		s.stalled.Store(true)
		return
	}
	s.stalled.Store(false)
	s.mu.Lock()
	close(s.stall)
	s.mu.Unlock()
}

// The open model keeps sending while the server is stuck and times every
// operation from when it was due, so a 1.5 s stall shows as at least 1.5 s of
// response time and as schedule lag — the samples a closed loop never takes.
func TestOpenModelMeasuresTheStall(t *testing.T) {
	eng := newStub(time.Millisecond)
	w := newWorkload(eng)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	spec, err := w.Apply(ctx, WorkloadSpec{Model: "open", Rate: 200, Pool: 4, Queue: 5000, TimeoutMs: 10000, Seed: 7})
	if err != nil {
		t.Fatal(err)
	}
	if spec.Seed != 7 || spec.Model != "open" {
		t.Fatalf("spec %+v", spec)
	}
	time.Sleep(1 * time.Second)
	before := w.take(time.Second)
	if before.WQ+before.RQ < 100 || before.Max > 300 {
		t.Fatalf("steady second: %.0f ops, max %.1f ms", before.WQ+before.RQ, before.Max)
	}
	eng.setStall(true)
	time.Sleep(1500 * time.Millisecond)
	during := w.take(1500 * time.Millisecond)
	eng.setStall(false)
	time.Sleep(700 * time.Millisecond)
	after := w.take(700 * time.Millisecond)

	if during.Max < 1400 {
		t.Errorf("during the stall the oldest operation was not counted: max %.0f ms", during.Max)
	}
	if during.Queue < 50 {
		t.Errorf("arrivals did not queue during the stall: queue %d", during.Queue)
	}
	if after.Max < 1400 || after.P99 < 1000 {
		t.Errorf("operations that waited out the stall were not timed from when they were due: p99 %.0f max %.0f", after.P99, after.Max)
	}
	if after.SchedLagP99 < 300 {
		t.Errorf("schedule lag after the stall %.0f ms", after.SchedLagP99)
	}
	if during.Offered < 120 {
		t.Errorf("the schedule slowed down with the server: %.0f offered/s", during.Offered)
	}
	w.Stop()
}

// The closed model sends nothing while stuck; the in-flight rule still shows
// the stall as latency.
func TestClosedModelInFlightRule(t *testing.T) {
	eng := newStub(time.Millisecond)
	w := newWorkload(eng)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := w.Apply(ctx, WorkloadSpec{Threads: 4, Seed: 3}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	w.take(300 * time.Millisecond)
	eng.setStall(true)
	time.Sleep(1200 * time.Millisecond)
	s := w.take(time.Second)
	eng.setStall(false)
	if s.WQ+s.RQ > 8 {
		t.Errorf("a stalled closed loop completed %.0f ops", s.WQ+s.RQ)
	}
	if s.P99 < 1000 || s.Max < 1000 {
		t.Errorf("p99 %.0f max %.0f: the stall did not show", s.P99, s.Max)
	}
	w.Stop()
}

// With retries the failures an application would have retried are retried
// and counted; with none they are errors, by kind.
func TestRetriesAndErrorKinds(t *testing.T) {
	var n atomic.Int64
	eng := newStub(0)
	eng.fail = func(Op) error {
		if n.Add(1)%3 != 0 {
			return errors.New("Error 1213: Deadlock found when trying to get lock")
		}
		return nil
	}
	w := newWorkload(eng)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := w.Apply(ctx, WorkloadSpec{Threads: 1, Retry: RetrySpec{Policy: "immediate", Max: 3}, Seed: 1}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	s := w.take(300 * time.Millisecond)
	if s.Retries == 0 || s.Errs > 0 {
		t.Errorf("immediate retries: %.0f retries/s, %.0f errors/s", s.Retries, s.Errs)
	}
	w.Apply(ctx, WorkloadSpec{Threads: 1, Seed: 1})
	time.Sleep(1200 * time.Millisecond)
	s = w.take(time.Second)
	if s.ErrKinds["deadlock"] == 0 || s.Retries != 0 {
		t.Errorf("no retries: kinds %v, retries %.0f", s.ErrKinds, s.Retries)
	}
	w.Stop()
}

func TestWorkloadSpecChecks(t *testing.T) {
	bad := []WorkloadSpec{
		{Model: "fast"},
		{Threads: 500},
		{Model: "open", Rate: 1e9},
		{Model: "open", Rate: 10, Pool: 1000},
		{Profile: "tpcc"},
		{Keys: KeySpec{Dist: "zipfian", Theta: 5}},
		{Retry: RetrySpec{Policy: "forever"}},
		{Shape: &ShapeSpec{Kind: "ramp", To: 10}}, // a shape needs the open model
		{Model: "open", Rate: 10, Shape: &ShapeSpec{Kind: "spike"}},
	}
	for _, s := range bad {
		if _, err := s.Normalize(); err == nil {
			t.Errorf("accepted %+v", s)
		}
	}
	s, err := WorkloadSpec{Model: "open", Rate: 100}.Normalize()
	if err != nil || s.Pool != 16 || s.Queue != 1000 || s.TimeoutMs != defaultTimeout || s.Profile != "probe" || s.Retry.Policy != "none" {
		t.Errorf("defaults %+v %v", s, err)
	}
}

func TestShapes(t *testing.T) {
	ramp := WorkloadSpec{Model: "open", Rate: 100, Shape: &ShapeSpec{Kind: "ramp", To: 300, Secs: 10}}
	if r := ramp.rateAt(5 * time.Second); math.Abs(r-200) > 0.01 {
		t.Errorf("ramp at 5 s: %.1f", r)
	}
	if r := ramp.rateAt(20 * time.Second); r != 300 {
		t.Errorf("ramp after: %.1f", r)
	}
	spike := WorkloadSpec{Model: "open", Rate: 100, Shape: &ShapeSpec{Kind: "spike", Factor: 3, For: 5, Every: 20, Secs: 10}}
	for sec, want := range map[int]float64{5: 100, 12: 300, 16: 100, 31: 300, 36: 100} {
		if r := spike.rateAt(time.Duration(sec) * time.Second); r != want {
			t.Errorf("spike at %d s: %.0f, want %.0f", sec, r, want)
		}
	}
	wave := WorkloadSpec{Model: "open", Rate: 100, Shape: &ShapeSpec{Kind: "wave", To: 300, Period: 60}}
	if r := wave.rateAt(0); math.Abs(r-100) > 0.01 {
		t.Errorf("wave at 0: %.1f", r)
	}
	if r := wave.rateAt(30 * time.Second); math.Abs(r-300) > 0.01 {
		t.Errorf("wave at half period: %.1f", r)
	}
}

func TestMixerFollowsWeights(t *testing.T) {
	p, _ := profileByName("ycsb-b")
	m := newMixer(p)
	r := rand.New(rand.NewPCG(1, 1))
	reads := 0
	for i := 0; i < 20000; i++ {
		if m.pick(r) == OpPoint {
			reads++
		}
	}
	if f := float64(reads) / 20000; f < 0.93 || f > 0.97 {
		t.Errorf("ycsb-b read share %.3f", f)
	}
}

// ---------------------------------------------------------------- params

func TestParamsClampedToWhatTheDialOffers(t *testing.T) {
	d := Dial{Params: []Param{
		{Key: "conns", Opts: []any{100, 250, 500}, Def: 250},
		{Key: "mode", Opts: []any{"off", "on"}, Def: "off"},
	}}
	p := withDefaults(d, Params{"conns": 300.0, "mode": "on"})
	if p.Int("conns", 0) != 300 || p.Str("mode", "") != "on" {
		t.Errorf("in range: %v", p)
	}
	p = withDefaults(d, Params{"conns": 9000.0, "mode": "sideways"})
	if p.Int("conns", 0) != 500 || p.Str("mode", "") != "off" {
		t.Errorf("out of range: %v", p)
	}
}

// ---------------------------------------------------------------- impact

func mkPoints(t0 int64, n int, f func(i int, p *Point)) []Point {
	var out []Point
	for i := 0; i < n; i++ {
		p := Point{T: t0 + int64(i), Lag: map[string]float64{"r1": 0.2}, RecvQ: map[string]float64{}, WQ: 300, RQ: 700, P99: 5, Max: 8}
		f(i, &p)
		out = append(out, p)
	}
	return out
}

func TestImpactAndRecovery(t *testing.T) {
	t0 := int64(1_000_000)
	pts := mkPoints(t0, 120, func(i int, p *Point) {
		switch {
		case i >= 30 && i < 60: // the stressor: lag grows, writes stall
			p.Lag["r1"] = float64(i - 29)
			p.WQ, p.P99, p.Max = 20, 400, 900
			p.Errs, p.ErrK = 2, map[string]float64{"lockwait": 2}
		case i >= 60 && i < 75: // catching up
			p.Lag["r1"] = float64(75 - i)
		}
	})
	b := baselineOf(pts[:30], 0)
	if !b.Stable || math.Abs(b.WQ-300) > 0.01 {
		t.Fatalf("baseline %+v", b)
	}
	end := t0 + 59
	im := impactOf(Band{Seq: 1, ID: "stopapplier", Start: t0 + 30, End: &end}, pts, b, false, t0+119)
	if im.PeakLag != 30 || im.LowWQ != 20 || im.PeakMax != 900 {
		t.Errorf("impact %+v", im)
	}
	if !im.Recovered || im.RecoveredAfter < 12 || im.RecoveredAfter > 16 {
		t.Errorf("recovery: %+v", im)
	}
	if im.Errors != 60 || im.ErrKinds["lockwait"] != 60 {
		t.Errorf("errors %.0f %v", im.Errors, im.ErrKinds)
	}
	// Still degraded long after release: not recovered, and given up on.
	stuck := mkPoints(t0, 500, func(i int, p *Point) {
		if i >= 30 {
			p.WQ, p.RQ = 10, 10
		}
	})
	end2 := t0 + 60
	im2 := impactOf(Band{Seq: 2, ID: "x", Start: t0 + 30, End: &end2}, stuck, baselineOf(stuck[:30], 0), false, t0+499)
	if im2.Recovered || !im2.GaveUp {
		t.Errorf("a system that never came back was reported recovered: %+v", im2)
	}
}

func TestUnstableBaselineIsSaid(t *testing.T) {
	pts := mkPoints(0, 20, func(i int, p *Point) {
		if i%2 == 0 {
			p.WQ, p.RQ = 50, 50
		}
	})
	if b := baselineOf(pts, 0); b.Stable || b.Why == "" {
		t.Errorf("a rate swinging 10× was called stable: %+v", b)
	}
}

// ---------------------------------------------------------------- expectations

func TestWantUnits(t *testing.T) {
	w, err := parseWant("< 2s")
	if err != nil || !w.holdsIn(1500, "ms") || w.holdsIn(2500, "ms") {
		t.Errorf("2s against ms: %+v %v", w, err)
	}
	w, _ = parseWant(">= 500ms")
	if !w.holdsIn(0.6, "s") || w.holdsIn(0.4, "s") {
		t.Error("500ms against s")
	}
	for _, bad := range []string{"about 5", "<", "< five"} {
		if _, err := parseWant(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for _, good := range []string{"lag.peak(ps-repl-2)", "lat.p99", "errors.pct", "errors(deadlock)", "recovery(singlethread)"} {
		if _, err := parseMetric(good); err != nil {
			t.Errorf("%s: %v", good, err)
		}
	}
	if _, err := parseMetric("latency.p99"); err == nil {
		t.Error("an unknown metric was accepted")
	}
	a, err := parseAbort("errors.pct > 50 for 20s")
	if err != nil || a.secs != 20 || a.want.op != ">" {
		t.Errorf("abort %+v %v", a, err)
	}
}

// ---------------------------------------------------------------- scenario

// scenEngine is enough of an engine for the hub: a replica whose lag a
// stressor makes grow while it is on.
type scenEngine struct {
	*stubEngine
	lagOn atomic.Bool
	lag   atomic.Int64
	saved sync.Map
}

func (e *scenEngine) Init(context.Context) error { return nil }
func (e *scenEngine) Info() TargetInfo {
	return TargetInfo{Name: "t", Engine: "mysql", Topology: "async", Writer: "src"}
}
func (e *scenEngine) Heartbeat(context.Context) error { return nil }
func (e *scenEngine) Sample(context.Context) ([]Member, ServerSample) {
	if e.lagOn.Load() {
		e.lag.Add(1)
	} else if e.lag.Load() > 0 {
		e.lag.Store(0)
	}
	return []Member{{ID: "src", Role: "source", Up: true, Lag: 0}, {ID: "r1", Role: "replica", Up: true, Lag: float64(e.lag.Load())}}, ServerSample{}
}
func (e *scenEngine) Dials() []Dial {
	return []Dial{{ID: "stopapplier", Name: "Stop the applier", Kind: "toggle", Members: "replicas", Available: true,
		Params: []Param{{Key: "hold", Opts: []any{1, 600}, Def: 60}}}}
}

type scenJob struct{ e *scenEngine }

func (j scenJob) Stop(context.Context) error   { j.e.lagOn.Store(false); return nil }
func (j scenJob) Status() RunStatus            { return RunStatus{} }
func (j scenJob) Holders() map[string][]string { return nil }

func (e *scenEngine) Start(ctx context.Context, id string, p Params, targets []string, emit func(string, string)) (Running, error) {
	e.lagOn.Store(true)
	return scenJob{e}, nil
}
func (e *scenEngine) Datasets(context.Context) ([]Dataset, error) { return nil, nil }
func (e *scenEngine) Save(ctx context.Context, k string, v []byte) error {
	e.saved.Store(k, v)
	return nil
}
func (e *scenEngine) Load(context.Context, string) (map[string][]byte, error) { return nil, nil }
func (e *scenEngine) Delete(context.Context, string) error                    { return nil }
func (e *scenEngine) Close()                                                  {}

func runHub(t *testing.T, e Engine) (*Hub, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	h := NewHub(ctx, e)
	go h.Run(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for {
		h.mu.Lock()
		ok := h.ready && len(h.points) > 0
		h.mu.Unlock()
		if ok {
			return h, cancel
		}
		if time.Now().After(deadline) {
			t.Fatal("hub never became ready")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func waitScenario(t *testing.T, h *Hub, d time.Duration) ScenarioResult {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if s := h.ScenarioState(); s != nil && s.Status != "running" {
			return *s
		}
		time.Sleep(200 * time.Millisecond)
	}
	s := h.ScenarioState()
	b, _ := json.Marshal(s)
	t.Fatalf("scenario did not finish: %s", b)
	return ScenarioResult{}
}

func TestScenarioPassesFailsAndKeepsTheRun(t *testing.T) {
	if testing.Short() {
		t.Skip("runs for several seconds")
	}
	e := &scenEngine{stubEngine: newStub(time.Millisecond)}
	h, cancel := runHub(t, e)
	defer cancel()
	if _, err := h.SetWorkload(WorkloadSpec{Threads: 3, Profile: "probe"}); err != nil {
		t.Fatal(err)
	}
	sc := Scenario{
		Name: "lag", Seed: 11,
		Workload: &WorkloadSpec{Threads: 2},
		Steps: []ScenarioStep{
			{At: 2, Do: "baseline", AllowUnstable: true},
			{At: 3, Start: "stopapplier", Members: []string{"r1"}, Hold: 3, Within: 10,
				Expect: map[string]string{"lag.peak(r1)": ">= 2", "recovered": "== 1"}},
		},
		Expect: map[string]string{"lag.peak": "< 100s", "errors": "== 0"},
		Settle: 1,
	}
	if _, err := h.RunScenario(sc); err != nil {
		t.Fatal(err)
	}
	if _, err := h.RunScenario(sc); err == nil {
		t.Error("a second scenario started while one runs")
	}
	res := waitScenario(t, h, 30*time.Second)
	if w := h.work.Spec(); w.Threads != 3 {
		t.Errorf("the workload from before the scenario was not put back: %+v", w)
	}
	if res.Status != "passed" {
		t.Fatalf("status %s (%s): %+v", res.Status, res.Why, res.Expect)
	}
	if res.Seed != 11 || len(res.Expect) != 4 || res.RunID == "" {
		t.Errorf("result %+v", res)
	}
	run, err := h.RunJSON(context.Background(), res.RunID)
	if err != nil || len(run) == 0 {
		t.Fatalf("run not kept: %v", err)
	}
	if _, ok := e.saved.Load("run:" + res.RunID); !ok {
		t.Error("run not saved in the database")
	}

	// The same stressor, expected to do what it cannot: failed, with why.
	sc.Steps[1].Expect = map[string]string{"lag.peak(r1)": "> 1000"}
	if _, err := h.RunScenario(sc); err != nil {
		t.Fatal(err)
	}
	res = waitScenario(t, h, 30*time.Second)
	if res.Status != "failed" || res.Why == "" {
		t.Errorf("status %s (%s)", res.Status, res.Why)
	}

	// An abort condition that fires at once: aborted, everything released.
	sc.Steps[1].Expect = nil
	sc.Abort = []string{"lag(r1) >= 1"}
	if _, err := h.RunScenario(sc); err != nil {
		t.Fatal(err)
	}
	res = waitScenario(t, h, 30*time.Second)
	if res.Status != "aborted" || e.lagOn.Load() {
		t.Errorf("status %s (%s), stressor still on: %v", res.Status, res.Why, e.lagOn.Load())
	}
	if res.AbortAt == 0 || !strings.Contains(res.Why, "it began at") {
		t.Errorf("an abort should say when it began: %+v", res)
	}

	// A baseline that must be stable on a workload that does nothing: invalid.
	h.SetWorkload(WorkloadSpec{Threads: 0})
	sc2 := Scenario{Name: "idle", Workload: &WorkloadSpec{Threads: 0}, Steps: []ScenarioStep{{At: 1, Do: "baseline"}}}
	if _, err := h.RunScenario(sc2); err != nil {
		t.Fatal(err)
	}
	res = waitScenario(t, h, 20*time.Second)
	if res.Status != "invalid" {
		t.Errorf("status %s (%s)", res.Status, res.Why)
	}
}

func TestScenarioValidation(t *testing.T) {
	e := &scenEngine{stubEngine: newStub(time.Millisecond)}
	h := NewHub(context.Background(), e)
	for name, sc := range map[string]Scenario{
		"no steps":     {Name: "x"},
		"unknown dial": {Steps: []ScenarioStep{{Start: "nope"}}},
		"no members":   {Steps: []ScenarioStep{{Start: "stopapplier"}}},
		"two actions":  {Steps: []ScenarioStep{{Start: "stopapplier", Do: "baseline", Members: []string{"r1"}}}},
		"out of order": {Steps: []ScenarioStep{{At: 10, Do: "baseline"}, {At: 5, Do: "baseline"}}},
		"bad expect":   {Steps: []ScenarioStep{{Do: "baseline", Expect: map[string]string{"lag": "small"}}}},
		"bad abort":    {Steps: []ScenarioStep{{Do: "baseline"}}, Abort: []string{"lat.p99 > 5"}},
		"bad workload": {Workload: &WorkloadSpec{Model: "warp"}, Steps: []ScenarioStep{{Do: "baseline"}}},
		"unknown do":   {Steps: []ScenarioStep{{Do: "reboot"}}},
	} {
		if _, err := h.validateScenario(&sc); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// A baseline leaves out the seconds before the workload changed, and an open
// model is judged by how well completions keep up with arrivals, not by the
// arrivals' own variation.
func TestBaselineAfterWorkloadChange(t *testing.T) {
	var pts []Point
	for i := 0; i < 30; i++ {
		p := Point{T: int64(100 + i), WQ: 900, RQ: 1800, P99: 1}
		if i >= 12 {
			off := 1000.0
			if i%2 == 0 {
				off = 800 // bursty arrivals
			}
			p = Point{T: int64(100 + i), WQ: off / 3, RQ: off * 2 / 3, Off: off, P99: 1}
		}
		pts = append(pts, p)
	}
	if b := baselineOf(pts, 0); b.Stable {
		t.Fatalf("a window straddling the change should be unstable: %+v", b)
	}
	b := baselineOf(pts, 113)
	if !b.Stable || b.Secs != 16 {
		t.Fatalf("after the change: %+v", b)
	}
	if b := baselineOf(pts, 125); b.Stable || !strings.Contains(b.Why, "since the workload changed") {
		t.Fatalf("too short: %+v", b)
	}
}

// An expectation whose value never came (+Inf) must not break the JSON of the
// state, the scenario or the run.
func TestExpectResultJSON(t *testing.T) {
	in := ScenarioResult{Name: "x", Expect: []ExpectResult{
		{Metric: "recovery", Want: "< 60s", Got: math.Inf(1), Unit: "s"},
		{Metric: "errors.pct", Want: "< 1", Got: math.NaN()},
		{Metric: "lag.peak", Want: ">= 40s", Got: 45, Unit: "s", OK: true},
	}}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"never":true`) {
		t.Errorf("no never in %s", b)
	}
	var out ScenarioResult
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if !math.IsInf(out.Expect[0].Got, 1) || out.Expect[2].Got != 45 || !out.Expect[2].OK || out.Expect[0].Metric != "recovery" {
		t.Errorf("round trip: %+v", out.Expect)
	}
}
