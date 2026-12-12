package main

// Reading a capture: anatomy first, then rules of evidence, then findings.
//
// The page this replaces asked sixty charts for an opinion each. On two healthy clusters,
// twenty minutes old and lightly loaded, that produced five to thirteen raised findings per
// process, one to four of them critical: a first election reported as a lost primary, a
// "distance to a shard member" of 2^63 milliseconds, quorum "lost" for the two seconds in
// which the set did not exist yet, tickets "fell to 2" on a pool that resizes itself, and
// eleven page faults a second flagged on every process of a host that was starting sixteen
// of them. Every one of those came from the same few mistakes, and this file exists to make
// them impossible to repeat rather than to correct them one at a time:
//
//   - A value is read only where the metric existed. Absent is not zero.
//   - A counter is read as its change inside the window, never as its value.
//   - The process's own start-up is described in one line and raises nothing.
//   - A condition is a finding only when it held: an episode with a start, an end and the
//     seconds it was in breach. One sample past a line is not an episode.
//   - A ratio needs a volume under it.
//   - A sentinel (2^63-1, -1) is never a measurement.
//   - Where a cause is found over the same span, what it explains is listed under it and
//     not beside it.

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// fdRef is one line of evidence: an expression the page can draw, with the finding's span
// marked on it. See ftdcexpr.go for the language.
type fdRef struct {
	Label string `json:"label"`
	Expr  string `json:"expr"`
	Unit  string `json:"unit,omitempty"`
}

// fdFinding is one statement about the capture.
type fdFinding struct {
	ID    string `json:"id"`
	Rule  string `json:"rule"`
	Level string `json:"level"` // crit | warn | info
	// Scope is whose problem it is: process, host, set, cluster.
	Scope   string  `json:"scope"`
	Subject string  `json:"subject,omitempty"`
	Node    string  `json:"node,omitempty"`
	Title   string  `json:"title"`
	Detail  string  `json:"detail,omitempty"`
	Action  string  `json:"action,omitempty"`
	From    float64 `json:"from"`
	To      float64 `json:"to"`
	// Breach is the seconds the condition actually held inside [From, To].
	Breach float64 `json:"breach,omitempty"`
	// Peak is the episode's worst value, in the rule's own unit, where later passes compare it.
	Peak float64 `json:"peak,omitempty"`
	// Confidence is measured (the server counted it), derived (computed from two
	// counters) or inferred (a cause consistent with what is seen).
	Confidence string  `json:"confidence"`
	Evidence   []fdRef `json:"evidence,omitempty"`
	// Cause is the finding that explains this one; Explains is the reverse.
	Cause    string   `json:"cause,omitempty"`
	Explains []string `json:"explains,omitempty"`
	// Witnesses are the other members that saw the same thing.
	Witnesses []string `json:"witnesses,omitempty"`
	// Unconfirmed marks a rule whose thresholds have no lab run behind them yet.
	Unconfirmed bool `json:"unconfirmed,omitempty"`
	// Worst is the most serious level among this finding and everything it explains: a
	// bulk load is a note, a bulk load that made writes slow is where to look.
	Worst string `json:"worst,omitempty"`
	// Statement is the statement shape the finding is put down to, where the log or the
	// profiler recorded it over the same span.
	Statement *fdStatement `json:"statement,omitempty"`
}

// fdEvent is something with a moment.
type fdEvent struct {
	T      float64 `json:"t"`
	Kind   string  `json:"kind"`
	Level  string  `json:"level"` // info | warn | crit
	Title  string  `json:"title"`
	Detail string  `json:"detail,omitempty"`
	Node   string  `json:"node,omitempty"`
	Scope  string  `json:"scope,omitempty"`
}

// fdSpell is a stretch of one replica-set state.
type fdSpell struct {
	From  float64 `json:"from"`
	To    float64 `json:"to"`
	State int     `json:"state"`
	Name  string  `json:"name"`
}

// fdMember is one member of the set as this process saw it.
type fdMember struct {
	Idx    int       `json:"idx"`
	ID     int       `json:"id"`
	Self   bool      `json:"self"`
	Name   string    `json:"name,omitempty"`
	Spells []fdSpell `json:"spells,omitempty"`
}

// fdAnatomy is what a capture is, read before anything is judged.
type fdAnatomy struct {
	Kind    string  `json:"kind"` // mongod | mongos
	Role    string  `json:"role,omitempty"`
	Host    string  `json:"host,omitempty"`
	ReplSet string  `json:"replSet,omitempty"`
	Version string  `json:"version,omitempty"`
	From    float64 `json:"from"`
	To      float64 `json:"to"`
	Samples int64   `json:"samples"`
	Metrics int     `json:"metrics"`
	Moving  int     `json:"moving"`
	Bytes   int64   `json:"bytes"`
	// Starts are the times a mongod process began inside the capture.
	Starts []float64 `json:"starts,omitempty"`
	// StartupEnd is when the process that began at Starts[i] had joined and settled.
	StartupEnd []float64 `json:"startupEnd,omitempty"`
	// Gaps are stretches with no samples: [from, to].
	Gaps    [][2]float64 `json:"gaps,omitempty"`
	Spells  []fdSpell    `json:"spells,omitempty"`
	Members []fdMember   `json:"members,omitempty"`
	Cores   int          `json:"cores,omitempty"`
	MemMB   float64      `json:"memMB,omitempty"`
	CacheMB float64      `json:"cacheMB,omitempty"`
	// PerDay is how many bytes of diagnostic data a day costs at this capture's rate.
	PerDay float64 `json:"perDay,omitempty"`
	// Interval is the usual seconds between samples.
	Interval float64 `json:"interval"`
	// Disks are the block devices that did I/O.
	Disks []string `json:"disks,omitempty"`
}

var fdStateNames = map[int]string{
	0: "STARTUP", 1: "PRIMARY", 2: "SECONDARY", 3: "RECOVERING", 5: "STARTUP2", 6: "UNKNOWN",
	7: "ARBITER", 8: "DOWN", 9: "ROLLBACK", 10: "REMOVED",
}

func fdStateName(s int) string {
	if n, ok := fdStateNames[s]; ok {
		return n
	}
	return "state " + strconv.Itoa(s)
}

// fsPoint is one change of a state-like metric.
type fsPoint struct {
	T float64
	V int64
	// Absent marks the metric ceasing to exist at T.
	Absent bool
}

// changes returns every change of a metric over the whole capture: its first value, each
// new value with the time it was first seen, and where it stopped existing. It reads the
// chunk records and decodes only the chunks in which the metric moved, so a state that
// changed four times in a week costs four chunks.
func (c *fsCapture) changes(name string) []fsPoint {
	g, ok := c.byName[name]
	if !ok || len(c.Chunks) == 0 {
		return nil
	}
	rows, err := c.readRows(0, len(c.Chunks)-1, []int32{g})
	if err != nil {
		return nil
	}
	var out []fsPoint
	have := false
	var cur int64
	for i, r := range rows[0] {
		ch := c.Chunks[i]
		if r.N == 0 {
			if have {
				out = append(out, fsPoint{T: ch.T0, Absent: true})
				have = false
			}
			continue
		}
		if r.Min == r.Max {
			if !have || r.Min != cur {
				out = append(out, fsPoint{T: ch.T0, V: r.Min})
				cur, have = r.Min, true
			}
			continue
		}
		full, err := c.readFull(i, i, []int32{g})
		if err != nil {
			continue
		}
		for s, v := range full.Cols[0].Vals {
			if !have || v != cur {
				out = append(out, fsPoint{T: full.TS[s], V: v})
				cur, have = v, true
			}
		}
	}
	return out
}

// valueAt is a metric's value at time t from its change list.
func fsValueAt(pts []fsPoint, t float64) (int64, bool) {
	i := sort.Search(len(pts), func(i int) bool { return pts[i].T > t }) - 1
	if i < 0 || pts[i].Absent {
		return 0, false
	}
	return pts[i].V, true
}

func fdSpells(pts []fsPoint, end float64) []fdSpell {
	var out []fdSpell
	for i, p := range pts {
		to := end
		if i+1 < len(pts) {
			to = pts[i+1].T
		}
		if p.Absent {
			continue
		}
		out = append(out, fdSpell{From: p.T, To: to, State: int(p.V), Name: fdStateName(int(p.V))})
	}
	return out
}

// anatomy reads what the capture is. It is computed once per capture.
func (c *fsCapture) anatomy() *fdAnatomy {
	c.mu.Lock()
	if c.anat != nil {
		a := c.anat
		c.mu.Unlock()
		return a
	}
	c.mu.Unlock()
	a := &fdAnatomy{Kind: "mongod", Host: c.Meta["host"], ReplSet: c.Meta["replSet"], Version: c.Meta["version"],
		Samples: c.Samples, Metrics: len(c.Metrics), Moving: len(c.eids), Bytes: c.Bytes}
	a.From, a.To = c.window()
	if !c.has("serverStatus.wiredTiger.cache.bytes currently in the cache") && (c.has("connPoolStats.totalInUse") || c.has("serverStatus.metrics.mongos.cursor.totalOpened")) {
		a.Kind = "mongos"
		a.Role = "router"
	} else {
		switch {
		case c.Meta["clusterRole"] == "configsvr":
			a.Role = "config server"
		case c.Meta["clusterRole"] == "shardsvr":
			a.Role = "shard member"
		case c.has("replSetGetStatus.myState"):
			a.Role = "replica-set member"
		default:
			a.Role = "standalone"
		}
	}
	if n, err := strconv.Atoi(c.Meta["coresAvailable"]); err == nil && n > 0 {
		a.Cores = n
	} else if n, err := strconv.Atoi(c.Meta["cores"]); err == nil {
		a.Cores = n
	}
	if m := c.metric("systemMetrics.memory.MemTotal_kb"); m != nil {
		a.MemMB = float64(m.Last) / 1024
	}
	if m := c.metric("serverStatus.wiredTiger.cache.maximum bytes configured"); m != nil {
		a.CacheMB = float64(m.Last) / (1 << 20)
	}
	if span := a.To - a.From; span > 0 {
		a.PerDay = float64(c.Bytes) / span * 86400
		a.Interval = span / math.Max(1, float64(c.Samples-1))
	}
	// Gaps between chunks: the process was down, or the collector could not run.
	for i := 1; i < len(c.Chunks); i++ {
		if d := c.Chunks[i].T0 - c.Chunks[i-1].T1; d > math.Max(5, 4*a.Interval) {
			a.Gaps = append(a.Gaps, [2]float64{c.Chunks[i-1].T1, c.Chunks[i].T0})
		}
	}
	// Gaps inside a chunk show as one large step of the clock.
	if g, ok := c.byName[ftdcTimeKey]; ok {
		if rows, err := c.readRows(0, len(c.Chunks)-1, []int32{g}); err == nil {
			for i, r := range rows[0] {
				if float64(r.DMax)/1000 > math.Max(5, 4*a.Interval) && r.N > 1 {
					if full, err := c.readFull(i, i, nil); err == nil {
						for s := 1; s < len(full.TS); s++ {
							if d := full.TS[s] - full.TS[s-1]; d > math.Max(5, 4*a.Interval) {
								a.Gaps = append(a.Gaps, [2]float64{full.TS[s-1], full.TS[s]})
							}
						}
					}
				}
			}
		}
	}
	sort.Slice(a.Gaps, func(i, j int) bool { return a.Gaps[i][0] < a.Gaps[j][0] })
	// Process starts: uptime at the first sample, and every time uptime fell.
	up := c.changesCoarse("serverStatus.uptime")
	if len(up) > 0 {
		if first := up[0]; float64(first.V) < 3600*24*400 {
			start := first.T - float64(first.V)
			if first.V <= 120 {
				a.Starts = append(a.Starts, start)
			}
		}
		for i := 1; i < len(up); i++ {
			if up[i].V < up[i-1].V {
				a.Starts = append(a.Starts, up[i].T-float64(up[i].V))
			}
		}
	}
	// Replica-set state.
	state := c.changes("replSetGetStatus.myState")
	a.Spells = fdSpells(state, a.To)
	for idx := 0; idx < 64; idx++ {
		p := "replSetGetStatus.members." + strconv.Itoa(idx) + "."
		if !c.has(p + "state") {
			break
		}
		m := fdMember{Idx: idx, ID: idx}
		if mm := c.metric(p + "_id"); mm != nil {
			m.ID = int(mm.Last)
		}
		if mm := c.metric(p + "self"); mm != nil && mm.Last == 1 {
			m.Self = true
			m.Name = a.Host
		}
		m.Spells = fdSpells(c.changes(p+"state"), a.To)
		a.Members = append(a.Members, m)
	}
	// Start-up ends when the member is PRIMARY or SECONDARY for the first time after a
	// start, plus half a minute for the first heartbeats and the initial index builds; a
	// router or a standalone gets a minute.
	for _, st := range a.Starts {
		end := st + 60
		if len(state) > 0 {
			end = st + 600
			for _, p := range state {
				if p.T >= st && !p.Absent && (p.V == 1 || p.V == 2) {
					end = p.T + 30
					break
				}
			}
			if end >= st+600 {
				// No transition seen: the first sample after the start may already be in
				// its final state.
				end = st + 600
				for _, dt := range []float64{5, 15, 30, 60, 120, 300} {
					if v, ok := fsValueAt(state, st+dt); ok && (v == 1 || v == 2) {
						end = st + dt + 30
						break
					}
				}
			}
		}
		a.StartupEnd = append(a.StartupEnd, end)
	}
	a.Disks = fgDisks(c)
	c.mu.Lock()
	c.anat = a
	c.mu.Unlock()
	return a
}

// changesCoarse is the value of a steadily rising metric at each chunk boundary, with the
// exact sample wherever it fell: enough to find restarts without decoding the capture.
func (c *fsCapture) changesCoarse(name string) []fsPoint {
	g, ok := c.byName[name]
	if !ok || len(c.Chunks) == 0 {
		return nil
	}
	rows, err := c.readRows(0, len(c.Chunks)-1, []int32{g})
	if err != nil {
		return nil
	}
	var out []fsPoint
	for i, r := range rows[0] {
		if r.N == 0 {
			continue
		}
		ch := c.Chunks[i]
		if r.DMin < 0 {
			if full, err := c.readFull(i, i, []int32{g}); err == nil {
				for s, v := range full.Cols[0].Vals {
					if s == 0 || v < full.Cols[0].Vals[s-1] {
						out = append(out, fsPoint{T: full.TS[s], V: v})
					}
				}
				continue
			}
		}
		// The record holds the last value; the first is not kept, so take the chunk's
		// end and work back from it for uptime-like metrics.
		out = append(out, fsPoint{T: ch.T1, V: r.Last})
	}
	// Make the first point the capture's first sample.
	if len(out) > 0 && out[0].T > c.Chunks[0].T0 {
		if full, err := c.readFull(0, 0, []int32{g}); err == nil && len(full.TS) > 0 {
			out = append([]fsPoint{{T: full.TS[0], V: full.Cols[0].Vals[0]}}, out...)
		}
	}
	return out
}

// ---------------------------------------------------------------------------------------
// The grid: every metric a rule reads, over the window, at one resolution.

type fg struct {
	c     *fsCapture
	a     *fdAnatomy
	from  float64
	to    float64
	step  float64
	n     int
	t     []float64
	dry   bool
	want  map[string]bool
	cols  map[string]*fsBuckets
	nan   []float64
	mask  []bool // start-up: nothing is judged here
	warm  []bool // mask plus cache warm-up
	label string
}

// fgMaxBuckets bounds the grid. Up to half an hour is read second by second.
const fgMaxBuckets = 1800

func fgNew(c *fsCapture, from, to float64) *fg {
	a := c.anatomy()
	if from < a.From {
		from = a.From
	}
	if to > a.To || to <= 0 {
		to = a.To
	}
	if to <= from {
		to = from + 1
	}
	iv := a.Interval
	if iv <= 0 {
		iv = 1
	}
	n := int(math.Ceil((to - from) / iv))
	if n > fgMaxBuckets {
		n = fgMaxBuckets
	}
	if n < 1 {
		n = 1
	}
	g := &fg{c: c, a: a, from: from, to: to, n: n, step: (to - from) / float64(n),
		want: map[string]bool{}, cols: map[string]*fsBuckets{}}
	g.nan = make([]float64, n)
	for i := range g.nan {
		g.nan[i] = math.NaN()
	}
	g.t = make([]float64, n)
	for i := range g.t {
		g.t[i] = from + (float64(i)+0.5)*g.step
	}
	g.mask = make([]bool, n)
	g.warm = make([]bool, n)
	cover := func(dst []bool, lo, hi float64) {
		for i := range dst {
			if t0, t1 := from+float64(i)*g.step, from+float64(i+1)*g.step; t1 > lo && t0 < hi {
				dst[i] = true
			}
		}
	}
	for i, st := range a.Starts {
		cover(g.mask, st-10, a.StartupEnd[i])
		cover(g.warm, st-10, math.Max(a.StartupEnd[i], st+600))
	}
	for i := range g.warm {
		g.warm[i] = g.warm[i] || g.mask[i]
	}
	return g
}

func (g *fg) col(name string) *fsBuckets {
	if g.dry {
		g.want[name] = true
		return nil
	}
	return g.cols[name]
}

func (g *fg) load() error {
	names := make([]string, 0, len(g.want))
	for n := range g.want {
		if g.c.has(n) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	_, out, err := g.c.buckets(names, g.from, g.to, g.n)
	if err != nil {
		return err
	}
	for i := range out {
		if out[i].Avg != nil {
			g.cols[out[i].Name] = &out[i]
		}
	}
	return nil
}

// has reports whether the capture carries the metric at all.
func (g *fg) has(name string) bool { return g.c.has(name) }

// first returns the first of the names the capture carries.
func (g *fg) first(names ...string) string {
	for _, n := range names {
		if g.c.has(n) {
			return n
		}
	}
	return names[0]
}

// avg is a gauge's mean per bucket; NaN where absent.
func (g *fg) avg(name string) []float64 {
	if c := g.col(name); c != nil {
		return c.Avg
	}
	return g.nan
}

func (g *fg) max(name string) []float64 {
	if c := g.col(name); c != nil {
		return c.Max
	}
	return g.nan
}

func (g *fg) min(name string) []float64 {
	if c := g.col(name); c != nil {
		return c.Min
	}
	return g.nan
}

// rate is a counter's change per second per bucket. A metric the store classed as a gauge
// (it fell) is differenced here from its bucket means instead, with falls ignored.
func (g *fg) rate(name string) []float64 {
	c := g.col(name)
	if c == nil {
		return g.nan
	}
	if c.Rate != nil {
		return c.Rate
	}
	out := make([]float64, g.n)
	prev := math.NaN()
	for i, v := range c.Max {
		out[i] = math.NaN()
		if !math.IsNaN(v) && !math.IsNaN(prev) && v >= prev {
			out[i] = (v - prev) / g.step
		}
		if !math.IsNaN(v) {
			prev = v
		}
	}
	c.Rate = out
	return out
}

// sumRates adds several counters' rates; a bucket is NaN only when all are.
func (g *fg) sumRates(names ...string) []float64 {
	out := make([]float64, g.n)
	for i := range out {
		out[i] = math.NaN()
	}
	for _, n := range names {
		for i, v := range g.rate(n) {
			if math.IsNaN(v) {
				continue
			}
			if math.IsNaN(out[i]) {
				out[i] = 0
			}
			out[i] += v
		}
	}
	return out
}

// fgDiv divides bucket by bucket, NaN where the denominator is below floor.
func fgDiv(num, den []float64, floor float64) []float64 {
	out := make([]float64, len(num))
	for i := range out {
		if math.IsNaN(num[i]) || math.IsNaN(den[i]) || den[i] <= floor {
			out[i] = math.NaN()
			continue
		}
		out[i] = num[i] / den[i]
	}
	return out
}

func fgScale(v []float64, k float64) []float64 {
	out := make([]float64, len(v))
	for i, x := range v {
		out[i] = x * k
	}
	return out
}

// fgQuantile is the qth quantile of the values outside the mask, or NaN.
func fgQuantile(v []float64, mask []bool, q float64) float64 {
	var s []float64
	for i, x := range v {
		if !math.IsNaN(x) && (mask == nil || !mask[i]) {
			s = append(s, x)
		}
	}
	if len(s) == 0 {
		return math.NaN()
	}
	sort.Float64s(s)
	return s[int(q*float64(len(s)-1))]
}

func fgMean(v []float64, mask []bool, from, to int) float64 {
	sum, n := 0.0, 0
	for i := from; i < to && i < len(v); i++ {
		if !math.IsNaN(v[i]) && (mask == nil || !mask[i]) {
			sum += v[i]
			n++
		}
	}
	if n == 0 {
		return math.NaN()
	}
	return sum / float64(n)
}

// fgSpan is an episode: a condition that held.
type fgSpan struct {
	From, To float64
	Breach   float64
	Peak     float64
	PeakT    float64
	Mean     float64
	i0, i1   int
}

// episodes finds where cond held outside the mask. Runs closer than tolerance seconds are
// one episode; an episode counts only if it was in breach for sustain seconds in total.
func (g *fg) episodes(v []float64, mask []bool, cond func(x float64) bool, sustain, tolerance float64) []fgSpan {
	if g.dry {
		return nil
	}
	var out []fgSpan
	var cur *fgSpan
	sum := 0.0
	nb := 0
	flush := func() {
		if cur == nil {
			return
		}
		need := sustain
		if need < g.step {
			need = g.step
		}
		if cur.Breach+1e-9 >= need {
			cur.Mean = sum / float64(nb)
			out = append(out, *cur)
		}
		cur = nil
	}
	for i, x := range v {
		if math.IsNaN(x) || (mask != nil && mask[i]) || !cond(x) {
			continue
		}
		t0 := g.from + float64(i)*g.step
		if cur != nil && t0-cur.To > tolerance+1e-9 {
			flush()
		}
		if cur == nil {
			cur = &fgSpan{From: t0, Peak: x, PeakT: g.t[i], i0: i}
			sum, nb = 0, 0
		}
		cur.To = t0 + g.step
		cur.i1 = i
		cur.Breach += g.step
		sum += x
		nb++
		if math.Abs(x) > math.Abs(cur.Peak) {
			cur.Peak, cur.PeakT = x, g.t[i]
		}
	}
	flush()
	return out
}

// ---------------------------------------------------------------------------------------
// Wording.

// fgClock writes a time of day into a sentence as a token, {{t:<epoch>}}, which the page
// replaces with the time in the reader's chosen zone. A sentence composed on the server in
// UTC beside an axis drawn in local time is two clocks on one page. fdPlain resolves the
// tokens to UTC for anything that is not the page.
func fgClock(t float64) string { return "{{t:" + strconv.FormatInt(int64(t), 10) + "}}" }

func fgDay(t float64) string { return "{{d:" + strconv.FormatInt(int64(t), 10) + "}}" }

// fdPlain writes a sentence's times out in UTC.
func fdPlain(s string) string {
	for {
		i := strings.Index(s, "{{")
		if i < 0 {
			return s
		}
		j := strings.Index(s[i:], "}}")
		if j < 0 || j < 5 {
			return s
		}
		tok := s[i+2 : i+j]
		sec, err := strconv.ParseInt(tok[2:], 10, 64)
		if err != nil {
			return s
		}
		layout := "15:04:05"
		if tok[0] == 'd' {
			layout = "2006-01-02 15:04:05"
		}
		s = s[:i] + time.Unix(sec, 0).UTC().Format(layout) + s[i+j+2:]
	}
}

func fgDur(s float64) string {
	switch {
	case s < 0.95:
		return fmt.Sprintf("%.0f ms", s*1000)
	case s < 90:
		return fmt.Sprintf("%.0f s", s)
	case s < 5400:
		m := int(s) / 60
		if r := int(s) % 60; r >= 5 && m < 10 {
			return fmt.Sprintf("%d min %d s", m, r)
		}
		return fmt.Sprintf("%.0f min", s/60)
	case s < 48*3600:
		return fmt.Sprintf("%.1f h", s/3600)
	}
	return fmt.Sprintf("%.1f days", s/86400)
}

func fgNum(v float64) string {
	a := math.Abs(v)
	switch {
	case math.IsNaN(v):
		return "n/a"
	case a >= 1e9:
		return fmt.Sprintf("%.1f billion", v/1e9)
	case a >= 1e6:
		return fmt.Sprintf("%.1f million", v/1e6)
	case a >= 10000:
		return fmt.Sprintf("%.0f thousand", v/1000)
	case a >= 100, v == math.Trunc(v):
		return fmt.Sprintf("%.0f", v)
	case a >= 10:
		return fmt.Sprintf("%.1f", v)
	case a >= 1:
		return fmt.Sprintf("%.2g", v)
	case a == 0:
		return "0"
	}
	return fmt.Sprintf("%.2g", v)
}

func fgBytes(v float64) string {
	a := math.Abs(v)
	switch {
	case a >= 1<<30:
		return fmt.Sprintf("%.1f GiB", v/(1<<30))
	case a >= 1<<20:
		return fmt.Sprintf("%.0f MiB", v/(1<<20))
	case a >= 1<<10:
		return fmt.Sprintf("%.0f KiB", v/(1<<10))
	}
	return fmt.Sprintf("%.0f B", v)
}

// fgMs words a duration given in milliseconds.
func fgMs(ms float64) string {
	switch {
	case math.IsNaN(ms):
		return "n/a"
	case ms >= 10000:
		return fmt.Sprintf("%.0f s", ms/1000)
	case ms >= 1000:
		return fmt.Sprintf("%.1f s", ms/1000)
	case ms >= 10:
		return fmt.Sprintf("%.0f ms", ms)
	case ms >= 1:
		return fmt.Sprintf("%.1f ms", ms)
	}
	return fmt.Sprintf("%.0f µs", ms*1000)
}

func fgPct(f float64) string {
	if f < 0.1 {
		return fmt.Sprintf("%.1f%%", f*100)
	}
	return fmt.Sprintf("%.0f%%", f*100)
}

func fgQ(name string) string { return strconv.Quote(name) }

// span words an episode: "00:12:05 to 00:14:10 (2 min 5 s)".
func (s fgSpan) words() string {
	return fgClock(s.From) + " to " + fgClock(s.To) + " (" + fgDur(s.To-s.From) + ")"
}

// ---------------------------------------------------------------------------------------
// The reading.

// fdReading is what the rules produced for one capture over one window.
type fdReading struct {
	Anatomy  *fdAnatomy  `json:"anatomy"`
	From     float64     `json:"from"`
	To       float64     `json:"to"`
	Step     float64     `json:"step"`
	Findings []fdFinding `json:"findings"`
	Events   []fdEvent   `json:"events"`
	// Load is the window's workload in a few numbers, for the account.
	Load map[string]float64 `json:"load,omitempty"`
	// Quiet is true when nothing above information level was found.
	Quiet bool `json:"quiet"`
}

type fgRun struct {
	g      *fg
	out    []fdFinding
	events []fdEvent
	load   map[string]float64
	seq    int
}

func (r *fgRun) add(f fdFinding) {
	if r.g.dry {
		return
	}
	r.seq++
	f.ID = f.Rule + "-" + strconv.Itoa(r.seq)
	if f.Confidence == "" {
		f.Confidence = "measured"
	}
	if f.Scope == "" {
		f.Scope = "process"
	}
	f.Node = r.g.label
	r.out = append(r.out, f)
}

func (r *fgRun) event(e fdEvent) {
	if r.g.dry || e.T < r.g.from || e.T > r.g.to {
		return
	}
	e.Node = r.g.label
	if e.Level == "" {
		e.Level = "info"
	}
	r.events = append(r.events, e)
}

// read runs every rule over [from, to] of a capture.
func (c *fsCapture) read(from, to float64, label string) (*fdReading, error) {
	g := fgNew(c, from, to)
	g.label = label
	run := &fgRun{g: g, load: map[string]float64{}}
	g.dry = true
	for _, rule := range fgRules {
		rule(run)
	}
	g.dry = false
	if err := g.load(); err != nil {
		return nil, err
	}
	for _, rule := range fgRules {
		rule(run)
	}
	fdGate(run.out)
	run.out = fdOrder(run.out)
	sort.SliceStable(run.events, func(i, j int) bool { return run.events[i].T < run.events[j].T })
	rd := &fdReading{Anatomy: g.a, From: g.from, To: g.to, Step: g.step, Findings: run.out, Events: run.events, Load: run.load, Quiet: true}
	for _, f := range rd.Findings {
		if f.Level != "info" {
			rd.Quiet = false
		}
	}
	if rd.Findings == nil {
		rd.Findings = []fdFinding{}
	}
	if rd.Events == nil {
		rd.Events = []fdEvent{}
	}
	return rd, nil
}

func fdLevelRank(l string) int {
	switch l {
	case "crit":
		return 3
	case "warn":
		return 2
	case "info":
		return 1
	}
	return 0
}

// fdGates says which rule explains which. A finding whose cause was found over the same
// span is listed under the cause.
var fdGates = map[string][]string{
	"memory":      {"restart", "stopped", "stall", "faults", "checkpoint", "checkpoint-slow", "member-down", "no-majority", "latency", "queue", "disk", "iowait", "journal", "cpu", "lag", "commit-lag", "flow-control", "ping", "errors", "timeouts"},
	"swap":        {"faults", "latency", "stall", "queue"},
	"stall":       {"locks", "latency", "queue", "lag", "commit-lag", "ping"},
	"restart":     {"locks", "election", "member-down", "no-majority", "lag", "errors", "latency", "conn-storm"},
	"scan":        {"cache-read", "cpu", "latency", "queue", "disk", "evict-app", "iowait", "cache-dirty"},
	"index-build": {"locks", "lag", "cache-dirty", "disk", "cpu", "latency", "sort-spill", "checkpoint-slow", "journal", "queue"},
	"bulk-write":  {"lag", "cache-dirty", "disk", "journal", "flow-control", "commit-lag", "checkpoint", "checkpoint-slow", "latency", "evict-app", "iowait"},
	"disk":        {"journal", "checkpoint", "checkpoint-slow", "cache-dirty", "evict-app", "latency", "queue", "lag", "commit-lag", "iowait", "flow-control"},
	"cache-read":  {"disk", "latency", "queue", "evict-app", "iowait"},
	"cache-dirty": {"evict-app", "latency", "queue"},
	"evict-app":   {"latency", "queue"},
	"conn-storm":  {"queue", "latency", "cpu", "listen"},
	"conflicts":   {"latency", "cpu", "errors"},
	"locks":       {"latency", "queue", "errors", "timeouts"},
	"cpu":         {"latency", "queue"},
	"faults":      {"latency", "queue", "stall"},
	"net-retrans": {"lag", "latency", "ping"},
	"no-majority": {"member-down", "election", "errors", "latency", "history"},
	"member-down": {"lag", "commit-lag", "flow-control", "election", "history"},
	"lag":         {"commit-lag", "flow-control", "history"},
	"history":     {"cache-dirty", "cache-full", "evict-app", "cache-read", "latency", "disk"},
	"queue":       {"latency", "connections"},
	"election":    {"locks", "errors", "latency"},
	"journal":     {"latency"},
	// Settings explain only what nothing nearer explains: they are tried last.
	"setting-fds":   {"connections", "listen", "conn-storm"},
	"setting-cache": {"cache-read", "evict-app", "disk", "iowait"},
	"setting-oplog": {"cache-read", "evict-app"},
	"setting-cores": {"cpu"},
}

// fdGateOrder is the order causes are tried in: the earliest link of a chain first.
var fdGateOrder = []string{"setting-fds", "setting-cache", "setting-oplog", "setting-cores", "memory", "swap", "restart", "stall", "scan", "index-build", "bulk-write", "disk", "cache-read", "cache-dirty", "evict-app",
	"conn-storm", "conflicts", "locks", "cpu", "faults", "net-retrans", "no-majority", "member-down", "lag", "history", "queue", "election", "journal"}

func fdGate(fs []fdFinding) {
	defer func() {
		byID := map[string]*fdFinding{}
		for i := range fs {
			byID[fs[i].ID] = &fs[i]
		}
		for i := range fs {
			f := &fs[i]
			if f.Rule == "latency" && f.Cause == "" && !strings.Contains(f.Detail, "What else moved") {
				f.Detail += " None of the rules found a cause for it over the same span. That is not the same as there being none: \"What else moved\" ranks every metric over this stretch, and the statements of these seconds name what was running."
			}
			if c := byID[f.Cause]; f.Rule == "restart" && c != nil && c.Rule == "memory" && !strings.Contains(f.Detail, "OOM") {
				f.Confidence = "inferred"
				f.Detail = strings.TrimSpace(f.Detail + " The host was out of memory when it stopped, and a process that ends with no warning on such a host has usually been killed by the kernel's OOM killer. The kernel log (dmesg, journalctl -k) and systemctl status mongod on the host say so in one line.")
			}
		}
	}()
	overlap := func(a, b *fdFinding) bool {
		// What began well before a thing is not caused by it. Memory is the exception
		// just below: it is felt before it is low enough to be named.
		if a.Rule != "memory" && b.From < a.From-120 {
			return false
		}
		lo, hi := math.Max(a.From, b.From), math.Min(a.To, b.To)
		if hi-lo <= 0 {
			// Memory running out is seen first as faults and slow operations, a minute
			// before it is low enough to be called out of memory.
			if a.Rule == "memory" && b.To <= a.From && a.From-b.To < 90 {
				return true
			}
			// A cause may end a few seconds before its consequence shows.
			return b.From >= a.From && b.From-a.To < 30
		}
		short := math.Min(a.To-a.From, b.To-b.From)
		return hi-lo >= 0.3*short || hi-lo >= 30
	}
	byID := map[string]*fdFinding{}
	for i := range fs {
		byID[fs[i].ID] = &fs[i]
	}
	// The nearest cause first: latency belongs under the slow journal, the journal under
	// the slow disk, the disk under the bulk load, and not all three under the load.
	for gi := len(fdGateOrder) - 1; gi >= 0; gi-- {
		cause := fdGateOrder[gi]
		explains := fdGates[cause]
		for i := range fs {
			a := &fs[i]
			if a.Rule != cause {
				continue
			}
			for j := range fs {
				b := &fs[j]
				// Work somebody asked for is never a consequence.
				if i == j || b.Cause != "" || b.Rule == "bulk-write" || b.Rule == "index-build" {
					continue
				}
				ok := false
				for _, e := range explains {
					if b.Rule == e {
						ok = true
					}
				}
				if !ok || !overlap(a, b) {
					continue
				}
				// Never a cycle: a finding does not explain its own cause.
				cyc := false
				for p := a; p != nil && p.Cause != ""; p = byID[p.Cause] {
					if p.Cause == b.ID {
						cyc = true
						break
					}
				}
				if cyc {
					continue
				}
				b.Cause = a.ID
				a.Explains = append(a.Explains, b.ID)
			}
		}
	}
	// A cause is as serious as what it caused, all the way up, except work somebody
	// asked for: a bulk load stays a bulk load.
	for pass := 0; pass < 6; pass++ {
		for i := range fs {
			p := byID[fs[i].Cause]
			if p != nil && fdLevelRank(fs[i].Level) > fdLevelRank(p.Level) && p.Rule != "bulk-write" && p.Rule != "index-build" {
				p.Level = fs[i].Level
			}
		}
	}
}

func refRate(label, name string) fdRef {
	return fdRef{Label: label, Expr: "rate(" + fgQ(name) + ")"}
}

func refVal(label, name, unit string) fdRef {
	return fdRef{Label: label, Expr: fgQ(name), Unit: unit}
}

// fdOrder puts findings in reading order: causes by seriousness then time, each followed
// by what it explains, in time order.
func fdOrder(fs []fdFinding) []fdFinding {
	byID := map[string]int{}
	for i := range fs {
		byID[fs[i].ID] = i
	}
	var roots []int
	kids := map[string][]int{}
	for i := range fs {
		if _, ok := byID[fs[i].Cause]; ok && fs[i].Cause != "" {
			kids[fs[i].Cause] = append(kids[fs[i].Cause], i)
		} else {
			roots = append(roots, i)
		}
	}
	var worst func(i int) string
	worst = func(i int) string {
		w := fs[i].Level
		for _, j := range kids[fs[i].ID] {
			if k := worst(j); fdLevelRank(k) > fdLevelRank(w) {
				w = k
			}
		}
		fs[i].Worst = w
		return w
	}
	for _, i := range roots {
		worst(i)
	}
	sort.SliceStable(roots, func(x, y int) bool {
		a, b := fs[roots[x]], fs[roots[y]]
		if la, lb := fdLevelRank(a.Worst), fdLevelRank(b.Worst); la != lb {
			return la > lb
		}
		return a.From < b.From
	})
	out := make([]fdFinding, 0, len(fs))
	var walk func(i int)
	walk = func(i int) {
		out = append(out, fs[i])
		k := kids[fs[i].ID]
		sort.SliceStable(k, func(x, y int) bool { return fs[k[x]].From < fs[k[y]].From })
		for _, j := range k {
			walk(j)
		}
	}
	for _, i := range roots {
		walk(i)
	}
	return out
}
