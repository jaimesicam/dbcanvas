package core

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Hub owns the sim's state: the timeline, the dials that are on, the event log,
// and what the browser polls. Everything the browser can change goes through it,
// so the safety rules live in one place: every hold is enforced here, Stop all
// stops everything here, and shutting down releases everything here.
type Hub struct {
	self       selfLoad    // the sim's own CPU, sampled by tick only
	workSince  int64       // when the workload last changed, plus a moment to settle
	refreshing atomic.Bool // a dataset refresh is running
	eng        Engine
	work       *Workload
	cond       *Conditions
	ctx        context.Context

	mu        sync.Mutex
	ready     bool
	initErr   string
	info      TargetInfo
	dials     []Dial
	points    []Point
	hists     []*Hist // the workload's latency histogram for each point
	members   []Member
	bands     []Band
	events    []Event
	active    map[string]*active
	seq       int
	baseline  *Baseline
	datasets  []Dataset
	prep      *prepState
	tableSets []TableSet
	tsJob     *tableSetJob
	recording *recording
	runs      []RunSummary
	settings  settings
	lastTick  time.Time
	evSeq     int64
	scen      *scenarioRun
	lastErr   string
	runMem    map[string][]byte
	runOrder  []string
}

type active struct {
	dial    Dial
	run     Running
	label   string
	targets []string
	params  Params
	start   time.Time
	hold    int
	band    *Band
	stopped bool
}

type prepState struct {
	Name   string  `json:"name"`
	Bytes  int64   `json:"bytes"`
	PK     bool    `json:"pk"`
	Done   float64 `json:"done"`
	cancel context.CancelFunc
}

type recording struct {
	start time.Time
	name  string
}

// RunWindow is the latency of a whole run, from its histograms: the
// percentiles of every operation in it, not an average of per-second ones.
type RunWindow struct {
	Ops     uint64             `json:"ops"`
	P50     float64            `json:"p50"`
	P95     float64            `json:"p95"`
	P99     float64            `json:"p99"`
	P999    float64            `json:"p999"`
	Max     float64            `json:"max"`
	Errors  float64            `json:"errors"`
	ErrKind map[string]float64 `json:"errKinds,omitempty"`
	ViolSec int                `json:"violSecs"`
}

// RunSummary is one recorded run as the list shows it; the run itself, with its
// timeline, is fetched on demand.
type RunSummary struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Start    int64   `json:"start"`
	End      int64   `json:"end"`
	PeakLag  float64 `json:"peakLag"`
	PeakP99  float64 `json:"peakP99"`
	LowWQ    float64 `json:"lowWq"`
	BaseWQ   float64 `json:"baseWq"`
	Stressor string  `json:"stressors"`
	// MaxMs is the slowest operation of the run. Result is a scenario's outcome
	// (passed, failed, aborted, invalid); "" for a run recorded by hand.
	MaxMs  float64 `json:"maxMs,omitempty"`
	P99    float64 `json:"p99,omitempty"`
	Result string  `json:"result,omitempty"`
}

// Run is a recorded run in full.
type Run struct {
	RunSummary
	Target   TargetInfo        `json:"target"`
	Baseline *Baseline         `json:"baseline,omitempty"`
	Points   []Point           `json:"points"`
	Bands    []Band            `json:"bands"`
	Events   []Event           `json:"events"`
	Params   map[string]Params `json:"params"`
	// Added with the load engine: what ran, what it did, and how it ended.
	Workload   *WorkloadSpec   `json:"workload,omitempty"`
	Objectives *Objectives     `json:"objectives,omitempty"`
	Window     *RunWindow      `json:"window,omitempty"`
	Impacts    []Impact        `json:"impacts,omitempty"`
	Hists      []HistJSON      `json:"hists,omitempty"`
	Scenario   *ScenarioResult `json:"scenario,omitempty"`
	SimVersion string          `json:"simVersion,omitempty"`
}

// settings is what the dashboard remembers across a restart of the sim: the
// workload size and the last values given to each dial. Dials always come back
// off, so a restart never re-applies a lock on its own.
type settings struct {
	Threads    int                 `json:"threads"`
	Params     map[string]Params   `json:"params"`
	Targets    map[string][]string `json:"targets"`
	Workload   *WorkloadSpec       `json:"workload,omitempty"`
	Objectives Objectives          `json:"objectives"`
}

// Version is the sim's build, recorded in every run. Set by main.
var Version = "dev"

const (
	historySeconds = 900
	maxEvents      = 200
	stopTimeout    = 30 * time.Second
)

func NewHub(ctx context.Context, e Engine) *Hub {
	return &Hub{eng: e, work: newWorkload(e), cond: newConditions(), ctx: ctx, active: map[string]*active{},
		settings: settings{Threads: defaultThreads, Params: map[string]Params{}, Targets: map[string][]string{}}}
}

// Run connects, then samples once a second until ctx ends.
func (h *Hub) Run(ctx context.Context) {
	for {
		err := h.eng.Init(ctx)
		if err == nil {
			break
		}
		h.mu.Lock()
		h.initErr = err.Error()
		h.mu.Unlock()
		log.Printf("perfsim: connecting: %v", err)
		sleepCtx(ctx, 3*time.Second)
		if ctx.Err() != nil {
			return
		}
	}
	h.loadSaved(ctx)
	h.mu.Lock()
	h.ready, h.initErr = true, ""
	h.info = h.eng.Info()
	h.dials = h.allDials()
	spec := WorkloadSpec{Threads: h.settings.Threads}
	if h.settings.Workload != nil {
		spec = *h.settings.Workload
		spec.Seed = 0 // a restart is a new run
	}
	h.mu.Unlock()
	h.event("neutral", fmt.Sprintf("Connected to %s (%s %s, %s)", h.info.Name, h.info.Flavor, h.info.Version, h.info.Topology))
	if _, err := h.work.Apply(ctx, spec); err != nil {
		h.event("warn", "Saved workload not applied ("+err.Error()+"); using the default")
		h.work.Apply(ctx, WorkloadSpec{Threads: defaultThreads})
	}
	h.refreshDatasets(ctx)
	h.refreshTableSets(ctx)

	go h.heartbeat(ctx)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	h.lastTick = time.Now()
	n := 0
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			h.tick(ctx, now)
			n++
			// Off the sampling loop: these query the target with a 5 s
			// timeout, and a stalled server would otherwise cost the
			// timeline seconds exactly when it matters.
			if n%10 == 0 && h.refreshing.CompareAndSwap(false, true) {
				go func() {
					defer h.refreshing.Store(false)
					h.refreshDatasets(ctx)
					h.refreshTableSets(ctx)
				}()
			}
			if n%30 == 0 {
				// Topology can change underneath: a failover, a member added.
				h.mu.Lock()
				h.info = h.eng.Info()
				h.dials = h.allDials()
				h.mu.Unlock()
			}
		}
	}
}

func (h *Hub) heartbeat(ctx context.Context) {
	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c, cancel := context.WithTimeout(ctx, 30*time.Second)
			h.eng.Heartbeat(c)
			cancel()
		}
	}
}

func (h *Hub) tick(ctx context.Context, now time.Time) {
	sctx, cancel := context.WithTimeout(ctx, sampleTimeout)
	rtt := make(chan map[string]float64, 1)
	go func() { rtt <- h.ping(sctx) }()
	members, srv := h.eng.Sample(sctx)
	rtts := <-rtt
	cancel()

	h.mu.Lock()
	elapsed := now.Sub(h.lastTick)
	h.lastTick = now
	h.mu.Unlock()
	w := h.work.take(elapsed)

	p := Point{T: now.Unix(), Lag: map[string]float64{}, RecvQ: map[string]float64{},
		WQ: w.WQ, RQ: w.RQ, P50: w.P50, P99: w.P99, Errs: w.Errs,
		P95: w.P95, P999: w.P999, Max: w.Max, RP99: w.ReadP99, WP99: w.WriteP99, TP99: w.TxnP99, TQ: w.TQ,
		Off: w.Offered, Skip: w.Skipped, Rej: w.Rejected, Retry: w.Retries, SLag: w.SchedLagP99, Queue: w.Queue, Infl: w.Inflight,
		LockW: srv.LockWaits, Thr: srv.Threads, Conns: srv.Conns, FC: srv.FC, SendQ: srv.SendQ,
		Backlog: srv.Backlog, DiskReads: srv.DiskReads}
	if len(w.ErrKinds) > 0 {
		p.ErrK = w.ErrKinds
	}
	for i := range members {
		m := &members[i]
		if m.Lag >= 0 {
			p.Lag[m.ID] = m.Lag
		}
		p.RecvQ[m.ID] = m.RecvQ
		if !m.Up {
			p.Down++
		}
		if v, ok := rtts[m.ID]; ok {
			m.RTTms = v
			p.RTT = max(p.RTT, v)
		}
	}

	p.SimCPU = h.self.sample(now)
	p.SimBusy = selfBusy(p)
	if lvl, text := h.self.update(p, now); text != "" {
		h.eventKind(lvl, "sim", text)
	}

	h.mu.Lock()
	if h.settings.Objectives.any() && h.ready {
		p.Viol = h.settings.Objectives.violated(p, galeraTopo(h.info)) != ""
	}
	h.members = members
	h.points = append(h.points, p)
	h.hists = append(h.hists, w.Hist)
	if len(h.points) > historySeconds {
		h.points = h.points[len(h.points)-historySeconds:]
		h.hists = h.hists[len(h.hists)-historySeconds:]
	}
	if w.LastErr != "" {
		h.lastErr = w.LastErr
	}
	scen := h.scen
	var expired, finished []string
	for id, a := range h.active {
		st := a.run.Status()
		if st.Done {
			finished = append(finished, id)
		} else if a.hold > 0 && now.Sub(a.start) >= time.Duration(a.hold)*time.Second {
			expired = append(expired, id)
		}
	}
	h.mu.Unlock()

	for _, id := range expired {
		h.Stop(id, "hold")
	}
	for _, id := range finished {
		h.Stop(id, "done")
	}
	if scen != nil {
		scen.tick(p)
	}
}

// ping times a trivial round trip to every member at once.
func (h *Hub) ping(ctx context.Context) map[string]float64 {
	pg, ok := h.eng.(Pinger)
	if !ok {
		return nil
	}
	h.mu.Lock()
	ids := make([]string, 0, len(h.members))
	for _, m := range h.members {
		ids = append(ids, m.ID)
	}
	h.mu.Unlock()
	out := map[string]float64{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			t := time.Now()
			if pg.Ping(ctx, id) != nil {
				return
			}
			mu.Lock()
			out[id] = float64(time.Since(t).Microseconds()) / 1000
			mu.Unlock()
		}(id)
	}
	wg.Wait()
	return out
}

// Start turns a dial on.
func (h *Hub) Start(id string, p Params, targets []string) error {
	h.mu.Lock()
	if !h.ready {
		h.mu.Unlock()
		return errf("not connected to the database yet")
	}
	if _, on := h.active[id]; on {
		h.mu.Unlock()
		return errf("already on")
	}
	h.mu.Unlock()
	var d Dial
	color := 0
	for i, x := range h.allDials() {
		if x.ID == id {
			d, color = x, i%4
		}
	}
	if d.ID == "" {
		return errf("no such stressor %q", id)
	}
	if !d.Available {
		return errf("%s", d.Why)
	}
	p = withDefaults(d, p)
	if d.Members == "" {
		targets = nil
	} else if len(targets) == 0 {
		return errf("choose at least one member")
	} else if d.Single && len(targets) > 1 {
		targets = targets[:1]
	}

	label := d.Name
	if len(targets) > 0 {
		label += " · " + strings.Join(targets, ", ")
	}
	emit := func(level, text string) { h.event(level, text) }
	var run Running
	if h.cond.owns(id) {
		run = h.cond.start(id, p, targets, p.Int("hold", 0))
	} else {
		var err error
		if run, err = h.eng.Start(h.ctx, id, p, targets, emit); err != nil {
			return err
		}
	}

	h.mu.Lock()
	h.seq++
	band := &Band{Seq: h.seq, ID: id, Label: label, Start: time.Now().Unix(), Color: color}
	h.bands = append(h.bands, *band)
	h.active[id] = &active{dial: d, run: run, label: label, targets: targets, params: p,
		start: time.Now(), hold: p.Int("hold", 0), band: &h.bands[len(h.bands)-1]}
	h.settings.Params[id] = p
	if len(targets) > 0 {
		h.settings.Targets[id] = targets
	}
	if h.baseline == nil {
		h.baseline = h.baselineLocked()
	}
	h.trimBandsLocked()
	h.mu.Unlock()
	h.eventKind("info", "stressor", label+" started")
	h.saveSettings()
	return nil
}

// Update changes the settings of a dial that is on: the next large
// transaction uses the new size, a new maximum hold counts from when the dial
// was turned on. Members cannot change while it runs; turn it off and on.
func (h *Hub) Update(id string, p Params) error {
	h.mu.Lock()
	a, ok := h.active[id]
	if !ok {
		h.mu.Unlock()
		return errf("not on")
	}
	merged := Params{}
	for k, v := range a.params {
		merged[k] = v
	}
	for k, v := range p {
		merged[k] = v
	}
	a.params = withDefaults(a.dial, merged)
	a.hold = a.params.Int("hold", 0)
	h.settings.Params[id] = a.params
	params := a.params
	run := a.run
	h.mu.Unlock()
	if u, ok := run.(interface{ Update(Params) }); ok {
		u.Update(params)
	}
	h.saveSettings()
	return nil
}

// Stop turns a dial off. why is "user", "hold", "done" or "all".
func (h *Hub) Stop(id, why string) error {
	h.mu.Lock()
	a, ok := h.active[id]
	if !ok || a.stopped {
		h.mu.Unlock()
		if !ok {
			return errf("not on")
		}
		return nil
	}
	a.stopped = true
	h.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), stopTimeout)
	err := a.run.Stop(ctx)
	cancel()
	st := a.run.Status()

	h.mu.Lock()
	delete(h.active, id)
	end := time.Now().Unix()
	for i := range h.bands {
		if h.bands[i].Seq == a.band.Seq {
			h.bands[i].End = &end
		}
	}
	h.mu.Unlock()

	switch {
	case err != nil:
		h.eventKind("warn", "stressor", fmt.Sprintf("%s: could not release cleanly: %v", a.label, err))
	case st.Err != "":
		h.eventKind("warn", "stressor", fmt.Sprintf("%s stopped: %s", a.label, st.Err))
	case why == "hold":
		// The hold is what the person (or the scenario) chose: the planned end.
		h.eventKind("info", "stressor", fmt.Sprintf("%s released after its %s hold", a.label, fmtSecs(int(end-a.band.Start))))
	case why == "done":
		h.eventKind("ok", "stressor", a.label+" finished")
	default:
		h.eventKind("info", "stressor", a.label+" stopped")
	}
	return err
}

// StopAll turns every dial off and releases everything they hold.
func (h *Hub) StopAll(why string) int {
	h.mu.Lock()
	ids := make([]string, 0, len(h.active))
	for id := range h.active {
		ids = append(ids, id)
	}
	prep := h.prep
	h.mu.Unlock()
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(id string) { defer wg.Done(); h.Stop(id, why) }(id)
	}
	wg.Wait()
	if why == "shutdown" {
		if prep != nil {
			prep.cancel()
		}
		h.CancelTableSet()
	}
	return len(ids)
}

// Close releases everything on shutdown.
func (h *Hub) Close() {
	if n := h.StopAll("shutdown"); n > 0 {
		log.Printf("perfsim: released %d stressors on shutdown", n)
	}
	h.work.Stop()
	h.eng.Close()
}

// allDials is the engine's stressors followed by the network and disk ones.
func (h *Hub) allDials() []Dial {
	return append(h.eng.Dials(), h.cond.Dials()...)
}

func (h *Hub) SetThreads(n int) {
	h.work.SetThreads(h.ctx, n)
	h.markWorkChanged()
	spec := h.work.Spec()
	h.mu.Lock()
	h.settings.Threads = h.work.Threads()
	h.settings.Workload = &spec
	h.mu.Unlock()
	h.saveSettings()
}

// SetWorkload replaces the workload. The change is an event on the timeline,
// because it changes every number after it.
func (h *Hub) SetWorkload(spec WorkloadSpec) (WorkloadSpec, error) {
	got, err := h.work.Apply(h.ctx, spec)
	if err == nil {
		h.markWorkChanged()
	}
	if err != nil {
		return got, err
	}
	h.mu.Lock()
	h.settings.Workload = &got
	h.settings.Threads = got.Threads
	h.mu.Unlock()
	h.eventKind("info", "workload", "Workload: "+describeWorkload(got))
	h.saveSettings()
	return got, nil
}

func describeWorkload(s WorkloadSpec) string {
	kg, _ := NewKeyGen(s.Keys, WorkloadKeys)
	keys := "uniform"
	if kg != nil {
		keys = kg.Describe()
	}
	var load string
	if s.Model == "open" {
		load = fmt.Sprintf("open, %.0f/s, pool %d", s.Rate, s.Pool)
		if s.Shape != nil && s.Shape.Kind != "constant" {
			load += ", " + s.Shape.Kind
		}
	} else {
		load = fmt.Sprintf("closed, %d workers", s.Threads)
	}
	out := fmt.Sprintf("%s, %s, keys %s, timeout %d ms", s.Profile, load, keys, s.TimeoutMs)
	if s.Retry.Policy != "none" {
		out += fmt.Sprintf(", retries %s ×%d", s.Retry.Policy, s.Retry.Max)
	}
	return out + fmt.Sprintf(", seed %d", s.Seed)
}

// SetObjectives sets what the application needs. Seconds that miss them are
// marked on the timeline and counted per stressor.
func (h *Hub) SetObjectives(o Objectives) error {
	if o.P99Ms < 0 || o.ErrPct < 0 || o.ErrPct > 100 || o.LagS < 0 {
		return errf("objectives must be positive (errPct up to 100)")
	}
	h.mu.Lock()
	h.settings.Objectives = o
	h.mu.Unlock()
	h.saveSettings()
	return nil
}

func maxOf(m map[string]float64) float64 {
	v := 0.0
	for _, x := range m {
		v = math.Max(v, x)
	}
	return v
}

func (h *Hub) event(level, text string) { h.eventKind(level, "", text) }

// eventKind adds an event to the log. Kind says what it is about (stressor,
// workload, scenario, baseline, run); DBCanvas copies the events that have one
// into the stack's history, so what was done to a cluster is on its timeline.
func (h *Hub) eventKind(level, kind, text string) {
	h.mu.Lock()
	h.evSeq++
	h.events = append(h.events, Event{T: time.Now().Unix(), Level: level, Text: text, Kind: kind, Seq: h.evSeq})
	if len(h.events) > maxEvents {
		h.events = h.events[len(h.events)-maxEvents:]
	}
	h.mu.Unlock()
	log.Printf("perfsim: %s", text)
}

// EventsSince returns the events after seq, for DBCanvas's poll.
func (h *Hub) EventsSince(seq int64) []Event {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []Event
	for _, e := range h.events {
		if e.Seq > seq && e.Kind != "" {
			out = append(out, e)
		}
	}
	return out
}

// trimBandsLocked drops bands that ended before the timeline's start.
func (h *Hub) trimBandsLocked() {
	if len(h.points) == 0 {
		return
	}
	first := h.points[0].T
	out := h.bands[:0]
	for _, b := range h.bands {
		if b.End == nil || *b.End >= first {
			out = append(out, b)
		}
	}
	h.bands = out
	for _, a := range h.active {
		for i := range h.bands {
			if h.bands[i].Seq == a.band.Seq {
				a.band = &h.bands[i]
			}
		}
	}
}

// --- datasets ---

func (h *Hub) refreshDatasets(ctx context.Context) {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	ds, err := h.eng.Datasets(c)
	cancel()
	if err != nil {
		return
	}
	h.mu.Lock()
	h.datasets = ds
	h.mu.Unlock()
}

// Prepare builds a table of about the given size in the background.
func (h *Hub) Prepare(gb float64, pk bool) error {
	if gb <= 0 || gb > 200 {
		return errf("size must be between 0.1 and 200 GB")
	}
	h.mu.Lock()
	if h.prep != nil {
		h.mu.Unlock()
		return errf("a table is already being prepared")
	}
	name := fmt.Sprintf("big_%s", sizeName(gb))
	if !pk {
		name = fmt.Sprintf("nopk_%s", sizeName(gb))
	}
	for _, d := range h.datasets {
		if d.Name == name {
			h.mu.Unlock()
			return errf("%s already exists; drop it first to rebuild it", name)
		}
	}
	ctx, cancel := context.WithCancel(h.ctx)
	ps := &prepState{Name: name, Bytes: int64(gb * (1 << 30)), PK: pk, cancel: cancel}
	h.prep = ps
	h.mu.Unlock()
	h.event("neutral", fmt.Sprintf("Preparing %s (%s)", name, fmtBytes(ps.Bytes)))
	go func() {
		err := h.eng.Prepare(ctx, name, ps.Bytes, pk, func(f float64) {
			h.mu.Lock()
			ps.Done = f
			h.mu.Unlock()
		})
		h.mu.Lock()
		h.prep = nil
		h.mu.Unlock()
		switch {
		case ctx.Err() != nil:
			h.event("warn", name+": preparation cancelled; the rows written so far stay")
		case err != nil:
			h.event("warn", fmt.Sprintf("%s: preparation failed: %v", name, err))
		default:
			h.event("ok", name+" is ready")
		}
		h.refreshDatasets(h.ctx)
	}()
	return nil
}

func (h *Hub) CancelPrepare() {
	h.mu.Lock()
	if h.prep != nil {
		h.prep.cancel()
	}
	h.mu.Unlock()
}

func (h *Hub) Drop(name string) error {
	h.mu.Lock()
	for _, a := range h.active {
		if a.params.Str("table", "") == name {
			h.mu.Unlock()
			return errf("%s is in use by %s", name, a.label)
		}
	}
	h.mu.Unlock()
	ctx, cancel := context.WithTimeout(h.ctx, 5*time.Minute)
	defer cancel()
	if err := h.eng.Drop(ctx, name); err != nil {
		return err
	}
	h.event("neutral", name+" dropped")
	h.refreshDatasets(h.ctx)
	return nil
}

func sizeName(gb float64) string {
	if gb < 1 {
		return fmt.Sprintf("%dm", int(gb*1024))
	}
	return fmt.Sprintf("%gg", gb)
}

func fmtBytes(b int64) string {
	if b >= 1<<30 {
		return fmt.Sprintf("%.1f GB", float64(b)/(1<<30))
	}
	return fmt.Sprintf("%d MB", b>>20)
}

// --- sessions ---

func (h *Hub) Sessions(ctx context.Context) ([]Session, error) {
	h.mu.Lock()
	held := map[string][]string{}
	for _, a := range h.active {
		for m, ids := range a.run.Holders() {
			held[m] = append(held[m], ids...)
		}
	}
	h.mu.Unlock()
	return h.eng.Sessions(ctx, held)
}

// --- recording ---

func (h *Hub) RecordStart() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.recording != nil {
		return errf("already recording")
	}
	h.recording = &recording{start: time.Now()}
	return nil
}

func (h *Hub) RecordStop(name string) (*RunSummary, error) {
	h.mu.Lock()
	r := h.recording
	h.recording = nil
	h.mu.Unlock()
	if r == nil {
		return nil, errf("not recording")
	}
	run := h.buildRun(r.start.Unix(), time.Now().Unix(), name)
	return h.saveRun(run)
}

// buildRun gathers everything between start and end into a run.
func (h *Hub) buildRun(start, end int64, name string) Run {
	h.mu.Lock()
	spec := h.work.Spec()
	obj := h.settings.Objectives
	run := Run{Target: h.info, Baseline: h.baseline, Params: map[string]Params{}, Workload: &spec, SimVersion: Version}
	if obj.any() {
		run.Objectives = &obj
	}
	win := NewHist()
	wd := &RunWindow{ErrKind: map[string]float64{}}
	for i, p := range h.points {
		if p.T < start || p.T > end {
			continue
		}
		run.Points = append(run.Points, p)
		if i < len(h.hists) && h.hists[i] != nil {
			win.Merge(h.hists[i])
			run.Hists = append(run.Hists, h.hists[i].JSON())
		} else {
			run.Hists = append(run.Hists, HistJSON{})
		}
		wd.Errors += p.Errs
		for k, v := range p.ErrK {
			wd.ErrKind[k] += v
		}
		if p.Viol {
			wd.ViolSec++
		}
	}
	wd.Ops, wd.P50, wd.P95, wd.P99, wd.P999 = win.Count(), win.QuantileMs(.5), win.QuantileMs(.95), win.QuantileMs(.99), win.QuantileMs(.999)
	wd.Max = float64(win.Max()) / 1000
	for _, p := range run.Points {
		wd.Max = math.Max(wd.Max, p.Max) // an operation that never finished
	}
	run.Window = wd
	var names []string
	galera := galeraTopo(h.info)
	now := time.Now().Unix()
	for _, b := range h.bands {
		if b.Start <= end && (b.End == nil || *b.End >= start) {
			run.Bands = append(run.Bands, b)
			names = append(names, b.Label)
			run.Impacts = append(run.Impacts, impactOf(b, h.points, h.baseline, galera, now))
		}
	}
	for _, e := range h.events {
		if e.T >= start && e.T <= end+1 {
			run.Events = append(run.Events, e)
		}
	}
	for id, p := range h.settings.Params {
		run.Params[id] = p
	}
	h.mu.Unlock()

	if name == "" {
		name = strings.Join(names, " + ")
		if name == "" {
			name = "Workload only"
		}
	}
	run.RunSummary = RunSummary{ID: fmt.Sprintf("%d", start), Name: name, Start: start, End: end, Stressor: strings.Join(names, " + "), LowWQ: -1,
		MaxMs: wd.Max, P99: wd.P99}
	if run.Baseline != nil {
		run.BaseWQ = run.Baseline.WQ
	}
	for _, p := range run.Points {
		run.PeakLag = math.Max(run.PeakLag, maxOf(p.Lag))
		run.PeakP99 = math.Max(run.PeakP99, p.P99)
		if run.LowWQ < 0 || p.WQ < run.LowWQ {
			run.LowWQ = p.WQ
		}
	}
	return run
}

// keptRuns is how many full runs (with histograms) the sim keeps in memory for
// DBCanvas to archive. The copy saved in the target database leaves the
// histograms out: it is a write on the server being measured, and the run must
// not depend on that server being writable — the end of a failover test is
// exactly when it may not be.
const keptRuns = 20

func (h *Hub) saveRun(run Run) (*RunSummary, error) {
	full, _ := json.Marshal(run)
	h.mu.Lock()
	if h.runMem == nil {
		h.runMem = map[string][]byte{}
	}
	h.runMem[run.ID] = full
	h.runOrder = append(h.runOrder, run.ID)
	for len(h.runOrder) > keptRuns {
		delete(h.runMem, h.runOrder[0])
		h.runOrder = h.runOrder[1:]
	}
	h.runs = append([]RunSummary{run.RunSummary}, h.runs...)
	h.mu.Unlock()

	slim := run
	slim.Hists = nil
	b, _ := json.Marshal(slim)
	ctx, cancel := context.WithTimeout(h.ctx, 10*time.Second)
	defer cancel()
	if err := h.eng.Save(ctx, "run:"+run.ID, b); err != nil {
		h.eventKind("warn", "run", fmt.Sprintf("Run %q kept by the sim but not saved in the database: %v", run.Name, err))
	} else {
		h.eventKind("ok", "run", "Run saved: "+run.Name)
	}
	return &run.RunSummary, nil
}

func (h *Hub) RunJSON(ctx context.Context, id string) ([]byte, error) {
	h.mu.Lock()
	b, ok := h.runMem[id]
	h.mu.Unlock()
	if ok {
		return b, nil
	}
	all, err := h.eng.Load(ctx, "run:"+id)
	if err != nil {
		return nil, err
	}
	b, ok = all["run:"+id]
	if !ok {
		return nil, errf("no such run")
	}
	return b, nil
}

// loadRun reads one of this sim's runs.
func (h *Hub) loadRun(ctx context.Context, id string) (*Run, error) {
	if id == "" {
		return nil, errf("no run named")
	}
	b, err := h.RunJSON(ctx, id)
	if err != nil {
		return nil, err
	}
	var run Run
	if err := json.Unmarshal(b, &run); err != nil {
		return nil, err
	}
	return &run, nil
}

func (h *Hub) DeleteRun(ctx context.Context, id string) error {
	if err := h.eng.Delete(ctx, "run:"+id); err != nil {
		return err
	}
	h.mu.Lock()
	out := h.runs[:0]
	for _, r := range h.runs {
		if r.ID != id {
			out = append(out, r)
		}
	}
	h.runs = out
	h.mu.Unlock()
	return nil
}

// --- saved settings ---

func (h *Hub) loadSaved(ctx context.Context) {
	all, err := h.eng.Load(ctx, "")
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if b, ok := all["settings"]; ok {
		var s settings
		if json.Unmarshal(b, &s) == nil {
			if s.Params == nil {
				s.Params = map[string]Params{}
			}
			if s.Targets == nil {
				s.Targets = map[string][]string{}
			}
			h.settings = s
		}
	}
	for k, b := range all {
		if !strings.HasPrefix(k, "run:") {
			continue
		}
		var r Run
		if json.Unmarshal(b, &r) == nil {
			h.runs = append(h.runs, r.RunSummary)
		}
	}
	sort.Slice(h.runs, func(i, j int) bool { return h.runs[i].Start > h.runs[j].Start })
}

func (h *Hub) saveSettings() {
	h.mu.Lock()
	b, _ := json.Marshal(h.settings)
	h.mu.Unlock()
	ctx, cancel := context.WithTimeout(h.ctx, 5*time.Second)
	defer cancel()
	if err := h.eng.Save(ctx, "settings", b); err != nil {
		log.Printf("perfsim: saving settings: %v", err)
	}
}

// withDefaults fills every param the caller left out with the dial's default,
// and keeps every value given inside what the dial offers: a number between its
// smallest and largest step (any value there, not only the steps the dashboard
// shows), a word one of its choices.
func withDefaults(d Dial, p Params) Params {
	out := Params{}
	for _, pr := range d.Params {
		v, ok := p[pr.Key]
		if !ok || v == nil || v == "" {
			out[pr.Key] = pr.Def
			continue
		}
		out[pr.Key] = clampParam(pr, v)
	}
	if v, ok := p["table"]; ok {
		out["table"] = v
	}
	return out
}

func clampParam(pr Param, v any) any {
	lo, hi, numeric := 0.0, 0.0, false
	for i, o := range pr.Opts {
		f, ok := toFloat(o)
		if !ok {
			numeric = false
			break
		}
		if i == 0 || f < lo {
			lo = f
		}
		if i == 0 || f > hi {
			hi = f
		}
		numeric = true
	}
	if numeric {
		f, ok := toFloat(v)
		if !ok {
			return pr.Def
		}
		f = math.Max(lo, math.Min(hi, f))
		if _, isInt := pr.Def.(int); isInt {
			return int(math.Round(f))
		}
		return f
	}
	if len(pr.Opts) > 0 {
		for _, o := range pr.Opts {
			if fmt.Sprint(o) == fmt.Sprint(v) {
				return o
			}
		}
		return pr.Def
	}
	return v
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case float64:
		return x, true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(x, 64)
		return f, err == nil
	}
	return 0, false
}

// Heatmap is the workload's latency distribution second by second: for each
// point, how many operations fell in each latency cell. A p99 line hides a
// bimodal or stalled second; the heat map shows it.
type HeatmapData struct {
	EdgesMs []float64  `json:"edgesMs"`
	T       []int64    `json:"t"`
	Counts  [][]uint64 `json:"counts"`
}

var heatEdges = []float64{0, 0.5, 1, 2, 5, 10, 20, 50, 100, 200, 500, 1000, 2000, 5000, 10000, 30000, 1e12}

func (h *Hub) Heatmap() HeatmapData {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := HeatmapData{EdgesMs: heatEdges[:len(heatEdges)-1]}
	for i, p := range h.points {
		if i >= len(h.hists) || h.hists[i] == nil {
			continue
		}
		out.T = append(out.T, p.T)
		out.Counts = append(out.Counts, h.hists[i].Buckets(heatEdges))
	}
	return out
}

// fmtSecs spells a duration the way the events read: "45 s", "2 min", "1 min 30 s".
func fmtSecs(n int) string {
	switch {
	case n < 60:
		return fmt.Sprintf("%d s", n)
	case n%60 == 0:
		return fmt.Sprintf("%d min", n/60)
	default:
		return fmt.Sprintf("%d min %d s", n/60, n%60)
	}
}

// markWorkChanged starts the baseline over: seconds measured under the old
// workload, and the two seconds it takes the new one to settle, are left out.
func (h *Hub) markWorkChanged() {
	h.mu.Lock()
	h.workSince = time.Now().Unix() + 2
	h.mu.Unlock()
}
