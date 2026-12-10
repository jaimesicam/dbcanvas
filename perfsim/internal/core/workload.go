package core

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"sync"
	"time"
)

// Workload is the steady application traffic whose latency the dashboard shows:
// the "what would users notice" view next to the server's own numbers.
//
// It runs one of two models.
//
// Closed (the default): a fixed number of workers, each running an operation,
// pausing briefly and running the next. Gentle and self-limiting — when the
// database slows, the load slows with it. That is also its weakness: a closed
// loop sends nothing while the server is stuck, so the worst moments are never
// sampled ("coordinated omission"). To keep a stall visible, the oldest
// operation still in flight counts as a latency sample every second.
//
// Open: operations arrive on a schedule (Poisson at the chosen rate, or a
// shape over time) whatever the server does, take a connection from a bounded
// pool, wait in a bounded queue when none is free, and are timed from the
// moment they were due. That is how real traffic behaves, and it is what makes
// queues, timeouts and retry storms possible — the way a slow database becomes
// an outage. Response time is completion minus the scheduled time; schedule lag
// is how long an operation waited for a connection.
type Workload struct {
	eng Engine

	mu       sync.Mutex
	spec     WorkloadSpec
	mix      mixer
	keys     KeyGen
	cancel   []context.CancelFunc // closed: one per worker; open: [scheduler+pool]
	runCtx   context.Context
	queue    chan arrival
	shapeT0  time.Time
	seedNext uint64

	// The current second's accounting.
	hist     *Hist
	cls      map[string]*Hist
	lagHist  *Hist
	reads    int
	writes   int
	txns     int
	errs     map[string]int
	offered  int
	started  int
	skipped  int
	rejected int
	retries  int
	inflight map[int]time.Time
	nextID   int
	lastErr  string
}

// WorkloadSpec is everything that shapes the workload. The zero value is the
// original probe: 8 closed-loop workers, 5 ms apart.
type WorkloadSpec struct {
	Model   string  `json:"model,omitempty"`   // closed | open
	Threads int     `json:"threads"`           // closed: workers
	PauseMs *int    `json:"pauseMs,omitempty"` // closed: think time between operations (default 5)
	Rate    float64 `json:"rate,omitempty"`    // open: operations a second
	Pool    int     `json:"pool,omitempty"`    // open: connections the application may use at once
	Queue   int     `json:"queue,omitempty"`   // open: operations that may wait for a connection
	// TimeoutMs is the client's timeout, measured from when the operation was
	// due. Default 30 s.
	TimeoutMs int        `json:"timeoutMs,omitempty"`
	Retry     RetrySpec  `json:"retry,omitempty"`
	Profile   string     `json:"profile,omitempty"`
	Keys      KeySpec    `json:"keys,omitempty"`
	Shape     *ShapeSpec `json:"shape,omitempty"`
	// Seed fixes key choice and arrival times. 0 picks one, which is then
	// reported, so any run can be repeated.
	Seed uint64 `json:"seed,omitempty"`
}

// RetrySpec is what the application does when an operation fails.
// Immediate retries after a stall are what keep an overloaded database
// overloaded once the stall is over; backoff with jitter is the usual fix.
type RetrySpec struct {
	Policy string `json:"policy,omitempty"` // none | immediate | backoff
	Max    int    `json:"max,omitempty"`    // attempts after the first (default 3)
}

// ShapeSpec varies the open model's rate over time, from when it was applied.
type ShapeSpec struct {
	Kind   string  `json:"kind"`             // constant | ramp | step | spike | wave
	To     float64 `json:"to,omitempty"`     // ramp, step: the rate it goes to
	Secs   int     `json:"secs,omitempty"`   // ramp: over how long; step: after how long
	Factor float64 `json:"factor,omitempty"` // spike: rate × factor …
	For    int     `json:"for,omitempty"`    // … for this many seconds …
	Every  int     `json:"every,omitempty"`  // … every this many (0 = once, after Secs)
	Period int     `json:"period,omitempty"` // wave: seconds per cycle between Rate and To
}

const (
	defaultThreads = 8
	maxThreads     = 64
	maxPool        = 64
	maxRate        = 50000
	defaultPause   = 5
	defaultTimeout = 30000
)

type arrival struct {
	due time.Time
}

func newWorkload(e Engine) *Workload {
	w := &Workload{eng: e, inflight: map[int]time.Time{}}
	w.resetSecond()
	return w
}

func (w *Workload) resetSecond() {
	w.hist, w.lagHist = NewHist(), NewHist()
	w.cls = map[string]*Hist{"read": NewHist(), "write": NewHist(), "txn": NewHist()}
	w.errs = map[string]int{}
	w.reads, w.writes, w.txns = 0, 0, 0
	w.offered, w.started, w.skipped, w.rejected, w.retries = 0, 0, 0, 0, 0
}

// Normalize fills defaults and checks limits. It returns the spec as it will run.
func (s WorkloadSpec) Normalize() (WorkloadSpec, error) {
	switch s.Model {
	case "", "closed":
		s.Model = "closed"
	case "open":
	default:
		return s, fmt.Errorf("model must be closed or open, not %q", s.Model)
	}
	if s.Threads < 0 || s.Threads > maxThreads {
		return s, fmt.Errorf("threads must be 0–%d", maxThreads)
	}
	if s.PauseMs != nil && (*s.PauseMs < 0 || *s.PauseMs > 10000) {
		return s, fmt.Errorf("pauseMs must be 0–10000")
	}
	if s.Model == "open" {
		if s.Rate < 0 || s.Rate > maxRate {
			return s, fmt.Errorf("rate must be 0–%d operations a second", maxRate)
		}
		if s.Pool == 0 {
			s.Pool = 16
		}
		if s.Pool < 1 || s.Pool > maxPool {
			return s, fmt.Errorf("pool must be 1–%d", maxPool)
		}
		if s.Queue == 0 {
			s.Queue = 1000
		}
		if s.Queue < 1 || s.Queue > 100000 {
			return s, fmt.Errorf("queue must be 1–100000")
		}
	}
	if s.TimeoutMs == 0 {
		s.TimeoutMs = defaultTimeout
	}
	if s.TimeoutMs < 10 || s.TimeoutMs > 600000 {
		return s, fmt.Errorf("timeoutMs must be 10–600000")
	}
	switch s.Retry.Policy {
	case "", "none":
		s.Retry.Policy = "none"
	case "immediate", "backoff":
		if s.Retry.Max == 0 {
			s.Retry.Max = 3
		}
		if s.Retry.Max < 0 || s.Retry.Max > 20 {
			return s, fmt.Errorf("retry.max must be 0–20")
		}
	default:
		return s, fmt.Errorf("retry.policy must be none, immediate or backoff")
	}
	if _, err := profileByName(s.Profile); err != nil {
		return s, err
	}
	if s.Profile == "" {
		s.Profile = "probe"
	}
	if _, err := NewKeyGen(s.Keys, WorkloadKeys); err != nil {
		return s, err
	}
	if sh := s.Shape; sh != nil {
		if s.Model != "open" {
			return s, fmt.Errorf("a shape needs the open model: it varies the arrival rate")
		}
		switch sh.Kind {
		case "constant":
		case "ramp", "step":
			if sh.To < 0 || sh.To > maxRate || sh.Secs < 0 {
				return s, fmt.Errorf("%s needs to (0–%d) and secs", sh.Kind, maxRate)
			}
		case "spike":
			if sh.Factor <= 0 || sh.Factor > 100 || sh.For <= 0 {
				return s, fmt.Errorf("spike needs factor (0–100) and for")
			}
		case "wave":
			if sh.Period < 10 || sh.To < 0 || sh.To > maxRate {
				return s, fmt.Errorf("wave needs period (≥ 10 s) and to")
			}
		default:
			return s, fmt.Errorf("shape must be constant, ramp, step, spike or wave")
		}
	}
	return s, nil
}

// rateAt is the open model's arrival rate t after the shape started.
func (s WorkloadSpec) rateAt(t time.Duration) float64 {
	sh, sec := s.Shape, t.Seconds()
	if sh == nil {
		return s.Rate
	}
	switch sh.Kind {
	case "ramp":
		if sh.Secs <= 0 || sec >= float64(sh.Secs) {
			return sh.To
		}
		return s.Rate + (sh.To-s.Rate)*sec/float64(sh.Secs)
	case "step":
		if sec >= float64(sh.Secs) {
			return sh.To
		}
	case "spike":
		if sec >= float64(sh.Secs) {
			x := sec - float64(sh.Secs)
			if sh.Every > 0 {
				x = math.Mod(x, float64(sh.Every))
			}
			if x < float64(sh.For) && (sh.Every > 0 || sec-float64(sh.Secs) < float64(sh.For)) {
				return s.Rate * sh.Factor
			}
		}
	case "wave":
		mid, amp := (s.Rate+sh.To)/2, (sh.To-s.Rate)/2
		return mid - amp*math.Cos(2*math.Pi*sec/float64(sh.Period))
	}
	return s.Rate
}

// Spec is the workload as it runs now.
func (w *Workload) Spec() WorkloadSpec {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.spec
}

// Threads is the closed model's worker count (or the open model's pool).
func (w *Workload) Threads() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.spec.Model == "open" {
		return w.spec.Pool
	}
	return w.spec.Threads
}

// SetThreads changes the closed model's worker count while it runs.
func (w *Workload) SetThreads(ctx context.Context, n int) {
	n = max(0, min(n, maxThreads))
	w.mu.Lock()
	if w.spec.Model == "open" {
		w.mu.Unlock()
		s := w.Spec()
		s.Pool = max(1, n)
		w.Apply(ctx, s)
		return
	}
	if w.mix.total == 0 {
		w.mu.Unlock()
		s := w.Spec()
		s.Threads = n
		w.Apply(ctx, s)
		return
	}
	for len(w.cancel) < n {
		c, cancel := context.WithCancel(ctx)
		w.cancel = append(w.cancel, cancel)
		go w.closedWorker(c, w.rngLocked())
	}
	for len(w.cancel) > n {
		w.cancel[len(w.cancel)-1]()
		w.cancel = w.cancel[:len(w.cancel)-1]
	}
	w.spec.Threads = n
	w.mu.Unlock()
}

func (w *Workload) rngLocked() *rand.Rand {
	w.seedNext++
	return rand.New(rand.NewPCG(w.spec.Seed, w.seedNext))
}

// Apply replaces the workload with spec, which must have been normalized.
func (w *Workload) Apply(ctx context.Context, spec WorkloadSpec) (WorkloadSpec, error) {
	spec, err := spec.Normalize()
	if err != nil {
		return spec, err
	}
	if spec.Seed == 0 {
		spec.Seed = rand.Uint64()>>12 | 1
	}
	prof, _ := profileByName(spec.Profile)
	keys, _ := NewKeyGen(spec.Keys, WorkloadKeys)

	w.mu.Lock()
	for _, c := range w.cancel {
		c()
	}
	w.cancel = nil
	w.spec, w.mix, w.keys = spec, newMixer(prof), keys
	w.seedNext = 0
	w.shapeT0 = time.Now()
	w.runCtx = ctx
	switch spec.Model {
	case "open":
		c, cancel := context.WithCancel(ctx)
		w.cancel = []context.CancelFunc{cancel}
		q := make(chan arrival, spec.Queue)
		w.queue = q
		go w.scheduler(c, q, rand.New(rand.NewPCG(spec.Seed, 1<<40)))
		for i := 0; i < spec.Pool; i++ {
			go w.poolWorker(c, q, w.rngLocked())
		}
	default:
		w.queue = nil
		for i := 0; i < spec.Threads; i++ {
			c, cancel := context.WithCancel(ctx)
			w.cancel = append(w.cancel, cancel)
			go w.closedWorker(c, w.rngLocked())
		}
	}
	w.mu.Unlock()
	return spec, nil
}

// Stop ends every worker.
func (w *Workload) Stop() {
	w.mu.Lock()
	for _, c := range w.cancel {
		c()
	}
	w.cancel = nil
	w.mu.Unlock()
}

func (w *Workload) nextOp(r *rand.Rand) Op {
	w.mu.Lock()
	m, kg := w.mix, w.keys
	w.mu.Unlock()
	op := Op{Kind: m.pick(r), Key: kg.Next(r), Customer: r.IntN(10000), Amount: float64(r.IntN(50000)) / 100}
	if op.Kind == OpTxn {
		op.Key2 = kg.Next(r)
		if op.Key2 == op.Key {
			op.Key2 = op.Key%WorkloadKeys + 1
		}
		// Rows are locked in key order, as a careful application does: the
		// workload is the yardstick, so it must not deadlock with itself on
		// skewed keys. Deadlocks are the hot-row stressor's job.
		if op.Key2 < op.Key {
			op.Key, op.Key2 = op.Key2, op.Key
		}
	}
	if op.Kind.Write() {
		if l, ok := kg.(*latestKeys); ok {
			l.Advance()
		}
	}
	return op
}

func (w *Workload) closedWorker(ctx context.Context, r *rand.Rand) {
	for ctx.Err() == nil {
		op := w.nextOp(r)
		w.mu.Lock()
		pause := defaultPause
		if w.spec.PauseMs != nil {
			pause = *w.spec.PauseMs
		}
		timeout := time.Duration(w.spec.TimeoutMs) * time.Millisecond
		w.mu.Unlock()
		due := time.Now()
		kind := w.run(ctx, r, op, due, due, timeout)
		if kind != "" {
			// Do not spin on a target that refuses everything.
			sleepCtx(ctx, 500*time.Millisecond)
			continue
		}
		if pause > 0 {
			sleepCtx(ctx, time.Duration(pause)*time.Millisecond)
		}
	}
}

// scheduler emits arrivals on a Poisson schedule. It never waits for the
// database: an arrival that finds the queue full is rejected and counted.
func (w *Workload) scheduler(ctx context.Context, q chan arrival, r *rand.Rand) {
	next := time.Now()
	for ctx.Err() == nil {
		w.mu.Lock()
		rate := w.spec.rateAt(time.Since(w.shapeT0))
		w.mu.Unlock()
		if rate <= 0 {
			sleepCtx(ctx, 100*time.Millisecond)
			next = time.Now()
			continue
		}
		next = next.Add(time.Duration(r.ExpFloat64() / rate * float64(time.Second)))
		if d := time.Until(next); d > 0 {
			sleepCtx(ctx, d)
		} else if d < -5*time.Second {
			// The sim itself was starved (a paused laptop): do not burst five
			// seconds of arrivals at once.
			next = time.Now()
		}
		w.mu.Lock()
		w.offered++
		w.mu.Unlock()
		select {
		case q <- arrival{due: next}:
		default:
			w.mu.Lock()
			w.rejected++
			w.mu.Unlock()
		}
	}
}

func (w *Workload) poolWorker(ctx context.Context, q chan arrival, r *rand.Rand) {
	for {
		var a arrival
		select {
		case <-ctx.Done():
			return
		case a = <-q:
		}
		w.mu.Lock()
		timeout := time.Duration(w.spec.TimeoutMs) * time.Millisecond
		w.mu.Unlock()
		start := time.Now()
		if start.Sub(a.due) >= timeout {
			// Already past the client's timeout: the application gave up on it
			// before a connection was free. Not sent (pgbench calls these skipped).
			w.mu.Lock()
			w.skipped++
			w.errs["timeout"]++
			w.hist.Record(uint64(start.Sub(a.due).Microseconds()))
			w.mu.Unlock()
			continue
		}
		w.mu.Lock()
		w.started++
		w.lagHist.Record(uint64(start.Sub(a.due).Microseconds()))
		w.mu.Unlock()
		w.run(ctx, r, w.nextOp(r), a.due, start, timeout)
	}
}

// run executes one operation with the retry policy, accounts for it, and
// returns the error kind ("" on success).
func (w *Workload) run(ctx context.Context, r *rand.Rand, op Op, due, start time.Time, timeout time.Duration) string {
	w.mu.Lock()
	id := w.nextID
	w.nextID++
	w.inflight[id] = due
	policy, maxRetries := w.spec.Retry.Policy, w.spec.Retry.Max
	w.mu.Unlock()

	deadline := due.Add(timeout)
	kind, msg := "", ""
	for attempt := 0; ; attempt++ {
		octx, cancel := context.WithDeadline(ctx, deadline)
		err := w.eng.Exec(octx, op)
		cancel()
		if err == nil || ctx.Err() != nil {
			kind = ""
			break
		}
		kind, msg = w.classify(err), err.Error()
		if time.Now().After(deadline) {
			kind = "timeout"
		}
		if policy == "none" || attempt >= maxRetries || !retryable(kind) || !time.Now().Before(deadline) {
			break
		}
		w.mu.Lock()
		w.retries++
		w.mu.Unlock()
		if policy == "backoff" {
			d := time.Duration(float64(50*time.Millisecond) * math.Pow(2, float64(attempt)) * r.Float64())
			d = min(d, 2*time.Second, time.Until(deadline))
			sleepCtx(ctx, d)
		}
	}
	done := time.Now()

	w.mu.Lock()
	delete(w.inflight, id)
	if ctx.Err() == nil {
		us := uint64(done.Sub(due).Microseconds())
		w.hist.Record(us)
		if kind != "" {
			w.errs[kind]++
			w.lastErr = msg
		} else {
			w.cls[op.Kind.Class()].Record(us)
			switch {
			case op.Kind == OpTxn:
				w.txns++
				w.writes++
			case op.Kind.Write():
				w.writes++
			default:
				w.reads++
			}
		}
	}
	w.mu.Unlock()
	return kind
}

func (w *Workload) classify(err error) string {
	if k, ok := w.eng.(ErrorKinder); ok {
		if s := k.ErrorKind(err); s != "" {
			return s
		}
	}
	return ClassifyError(err)
}

// second is one second of the workload, as measured.
type second struct {
	WQ, RQ, TQ                float64
	P50, P95, P99, P999, Max  float64
	ReadP99, WriteP99, TxnP99 float64
	Errs                      float64
	ErrKinds                  map[string]float64
	Offered, Started, Skipped float64
	Rejected, Retries         float64
	SchedLagP99               float64
	Queue, Inflight           int
	Hist                      *Hist
	LastErr                   string
}

// take returns the last second's numbers and starts the next second.
func (w *Workload) take(elapsed time.Duration) second {
	sec := elapsed.Seconds()
	if sec <= 0 {
		sec = 1
	}
	w.mu.Lock()
	var oldest float64
	now := time.Now()
	for _, t := range w.inflight {
		if ms := float64(now.Sub(t).Microseconds()) / 1000; ms > oldest {
			oldest = ms
		}
	}
	s := second{
		WQ: float64(w.writes) / sec, RQ: float64(w.reads) / sec, TQ: float64(w.txns) / sec,
		P50: w.hist.QuantileMs(.5), P95: w.hist.QuantileMs(.95), P99: w.hist.QuantileMs(.99), P999: w.hist.QuantileMs(.999),
		Max:     float64(w.hist.Max()) / 1000,
		ReadP99: w.cls["read"].QuantileMs(.99), WriteP99: w.cls["write"].QuantileMs(.99), TxnP99: w.cls["txn"].QuantileMs(.99),
		ErrKinds: map[string]float64{},
		Offered:  float64(w.offered) / sec, Started: float64(w.started) / sec, Skipped: float64(w.skipped) / sec,
		Rejected: float64(w.rejected) / sec, Retries: float64(w.retries) / sec,
		SchedLagP99: w.lagHist.QuantileMs(.99), Inflight: len(w.inflight),
		Hist: w.hist, LastErr: w.lastErr,
	}
	if w.queue != nil {
		s.Queue = len(w.queue)
	}
	total := 0
	for k, n := range w.errs {
		s.ErrKinds[k] = float64(n) / sec
		total += n
	}
	s.Errs = float64(total) / sec
	w.resetSecond()
	w.mu.Unlock()

	// A statement that never finishes would never be counted, which would make
	// a stalled cluster look fast: the oldest one in flight is a sample too.
	if oldest > s.P99 {
		s.P99 = oldest
	}
	if oldest > s.P999 {
		s.P999 = oldest
	}
	if oldest > s.Max {
		s.Max = oldest
	}
	if oldest > s.P95 && s.Hist.Count() == 0 {
		s.P95 = oldest
	}
	if s.Hist.Count() == 0 && oldest > 0 {
		s.P50 = oldest
	}
	return s
}

func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
