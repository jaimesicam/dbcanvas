package core

// report.go — what a recorded run says, side by side with another, and as a
// page that can be mailed or attached to a ticket.
//
// Both work on Run values only (the JSON a run is kept as), never on the live
// hub, so DBCanvas can hand the sim two runs from its archive — from another
// stack, a week apart, from before a setting changed — and get the same answer
// the sim would give for its own.

import (
	"bytes"
	"fmt"
	"html/template"
	"math"
	"sort"
	"strings"
	"time"
)

// Comparison is run B measured against run A.
type Comparison struct {
	A    RunSummary   `json:"a"`
	B    RunSummary   `json:"b"`
	Rows []CompareRow `json:"rows"`
	// Impacts pairs the stressors of the two runs by id, in order.
	Impacts []ImpactPair `json:"impacts,omitempty"`
	// Notes say what makes the two hard to compare: a different workload,
	// engine, topology or length.
	Notes []string `json:"notes,omitempty"`
}

// CompareRow is one measure in both runs. Better is "a", "b" or "" (equal
// within 5%, or a measure with no better side).
type CompareRow struct {
	Group  string   `json:"group"`
	Name   string   `json:"name"`
	Unit   string   `json:"unit,omitempty"`
	A      *float64 `json:"a"`
	B      *float64 `json:"b"`
	Change *float64 `json:"changePct,omitempty"`
	Better string   `json:"better,omitempty"`
}

// ImpactPair is the same stressor in both runs.
type ImpactPair struct {
	ID    string  `json:"id"`
	Label string  `json:"label"`
	A     *Impact `json:"a,omitempty"`
	B     *Impact `json:"b,omitempty"`
}

// runStats is what both the comparison and the report read off a run.
type runStats struct {
	secs                                   float64
	ops, wq, rq                            float64 // per second, mean
	p50, p95, p99, p999, max               float64
	errs, errPct                           float64
	errKinds                               map[string]float64
	viol                                   float64
	peakLag, meanLag, peakRecvQ, fcMean    float64
	peakConns, peakLockW, peakBacklog      float64
	skipped, rejected, retries, schedLag99 float64
	hasLatHist                             bool
}

func statsOf(r *Run) runStats {
	s := runStats{errKinds: map[string]float64{}}
	n := float64(len(r.Points))
	if n == 0 {
		return s
	}
	s.secs = n
	win := NewHist()
	for i, p := range r.Points {
		s.wq += p.WQ
		s.rq += p.RQ
		s.errs += p.Errs
		for k, v := range p.ErrK {
			s.errKinds[k] += v
		}
		if p.Viol {
			s.viol++
		}
		l := maxOf(p.Lag)
		s.peakLag = math.Max(s.peakLag, l)
		s.meanLag += l
		s.peakRecvQ = math.Max(s.peakRecvQ, maxOf(p.RecvQ))
		s.fcMean += p.FC
		s.peakConns = math.Max(s.peakConns, p.Conns)
		s.peakLockW = math.Max(s.peakLockW, p.LockW)
		s.peakBacklog = math.Max(s.peakBacklog, p.Backlog)
		s.skipped += p.Skip
		s.rejected += p.Rej
		s.retries += p.Retry
		s.schedLag99 = math.Max(s.schedLag99, p.SLag)
		s.max = math.Max(s.max, p.Max)
		if i < len(r.Hists) && r.Hists[i].N > 0 {
			win.Merge(HistFromJSON(r.Hists[i]))
		}
	}
	total := s.wq + s.rq
	s.wq, s.rq, s.ops = s.wq/n, s.rq/n, total/n
	s.meanLag /= n
	s.fcMean /= n
	if total+s.errs > 0 {
		s.errPct = s.errs / (total + s.errs) * 100
	}
	if win.Count() > 0 {
		s.hasLatHist = true
		s.p50, s.p95, s.p99, s.p999 = win.QuantileMs(.5), win.QuantileMs(.95), win.QuantileMs(.99), win.QuantileMs(.999)
		s.max = math.Max(s.max, float64(win.Max())/1000)
	} else if r.Window != nil && r.Window.Ops > 0 {
		s.hasLatHist = true
		s.p50, s.p95, s.p99, s.p999 = r.Window.P50, r.Window.P95, r.Window.P99, r.Window.P999
		s.max = math.Max(s.max, r.Window.Max)
	} else {
		// A run recorded before histograms: the mean of per-second values
		// is the best there is, and the report says so.
		for _, p := range r.Points {
			s.p50 += p.P50 / n
			s.p99 += p.P99 / n
		}
	}
	return s
}

// CompareRuns measures run b against run a.
func CompareRuns(a, b *Run) Comparison {
	sa, sb := statsOf(a), statsOf(b)
	c := Comparison{A: a.RunSummary, B: b.RunSummary}
	// higher: true when more is better; nil: no better side.
	row := func(group, name, unit string, va, vb float64, higher *bool) {
		r := CompareRow{Group: group, Name: name, Unit: unit, A: fptr(va), B: fptr(vb)}
		if va != 0 {
			ch := (vb - va) / math.Abs(va) * 100
			r.Change = fptr(ch)
		}
		if higher != nil && !(va == 0 && vb == 0) {
			rel := math.Abs(vb-va) / math.Max(math.Abs(va), math.Abs(vb))
			if rel > 0.05 {
				if (vb > va) == *higher {
					r.Better = "b"
				} else {
					r.Better = "a"
				}
			}
		}
		c.Rows = append(c.Rows, r)
	}
	up, down := true, false
	row("Throughput", "Operations", "/s", sa.ops, sb.ops, &up)
	row("Throughput", "Writes", "/s", sa.wq, sb.wq, &up)
	row("Throughput", "Reads", "/s", sa.rq, sb.rq, &up)
	row("Latency", "p50", "ms", sa.p50, sb.p50, &down)
	row("Latency", "p95", "ms", sa.p95, sb.p95, &down)
	row("Latency", "p99", "ms", sa.p99, sb.p99, &down)
	row("Latency", "p99.9", "ms", sa.p999, sb.p999, &down)
	row("Latency", "Slowest", "ms", sa.max, sb.max, &down)
	row("Errors", "Errors", "", sa.errs, sb.errs, &down)
	row("Errors", "Error rate", "%", sa.errPct, sb.errPct, &down)
	kinds := map[string]bool{}
	for k := range sa.errKinds {
		kinds[k] = true
	}
	for k := range sb.errKinds {
		kinds[k] = true
	}
	for _, k := range sortedKeys(kinds) {
		row("Errors", "  "+k, "", sa.errKinds[k], sb.errKinds[k], &down)
	}
	row("Errors", "Seconds missing objectives", "s", sa.viol, sb.viol, &down)
	row("Replication", "Peak lag", lagUnit(a), sa.peakLag, sb.peakLag, &down)
	row("Replication", "Mean lag", lagUnit(a), sa.meanLag, sb.meanLag, &down)
	if sa.peakRecvQ > 0 || sb.peakRecvQ > 0 || sa.fcMean > 0 || sb.fcMean > 0 {
		row("Replication", "Peak receive queue", "", sa.peakRecvQ, sb.peakRecvQ, &down)
		row("Replication", "Flow control paused", "%", sa.fcMean*100, sb.fcMean*100, &down)
	}
	row("Server", "Peak connections", "", sa.peakConns, sb.peakConns, nil)
	row("Server", "Peak lock waits", "", sa.peakLockW, sb.peakLockW, &down)
	row("Server", "Peak backlog", "", sa.peakBacklog, sb.peakBacklog, &down)
	if sa.skipped+sa.rejected+sb.skipped+sb.rejected+sa.retries+sb.retries > 0 {
		row("Client", "Skipped (past timeout)", "", sa.skipped, sb.skipped, &down)
		row("Client", "Rejected (queue full)", "", sa.rejected, sb.rejected, &down)
		row("Client", "Retries", "", sa.retries, sb.retries, &down)
	}
	row("Run", "Length", "s", sa.secs, sb.secs, nil)

	// Stressors, paired by id in the order they ran.
	seen := map[string]int{}
	idx := map[string]int{}
	for i := range a.Impacts {
		im := a.Impacts[i]
		key := fmt.Sprintf("%s#%d", im.ID, seen[im.ID])
		seen[im.ID]++
		idx[key] = len(c.Impacts)
		c.Impacts = append(c.Impacts, ImpactPair{ID: im.ID, Label: im.Label, A: &a.Impacts[i]})
	}
	seen = map[string]int{}
	for i := range b.Impacts {
		im := b.Impacts[i]
		key := fmt.Sprintf("%s#%d", im.ID, seen[im.ID])
		seen[im.ID]++
		if j, ok := idx[key]; ok {
			c.Impacts[j].B = &b.Impacts[i]
		} else {
			c.Impacts = append(c.Impacts, ImpactPair{ID: im.ID, Label: im.Label, B: &b.Impacts[i]})
		}
	}

	// What makes them hard to compare.
	if a.Target.Engine != b.Target.Engine || a.Target.Topology != b.Target.Topology {
		c.Notes = append(c.Notes, fmt.Sprintf("Different targets: %s against %s.", describeTarget(a.Target), describeTarget(b.Target)))
	} else if a.Target.Version != b.Target.Version {
		c.Notes = append(c.Notes, fmt.Sprintf("Different server versions: %s and %s.", a.Target.Version, b.Target.Version))
	}
	if wa, wb := workloadLine(a.Workload), workloadLine(b.Workload); wa != wb {
		c.Notes = append(c.Notes, fmt.Sprintf("Different workloads: %s against %s; throughput and latency are not like for like.", wa, wb))
	} else if a.Workload != nil && b.Workload != nil && a.Workload.Seed != b.Workload.Seed {
		c.Notes = append(c.Notes, "Same workload, different seeds: the operations differ in detail but not in kind.")
	}
	if sa.secs > 0 && sb.secs > 0 && math.Max(sa.secs, sb.secs)/math.Min(sa.secs, sb.secs) > 1.5 {
		c.Notes = append(c.Notes, fmt.Sprintf("Different lengths (%s and %s): totals such as errors scale with length.", fmtSecsF(sa.secs), fmtSecsF(sb.secs)))
	}
	if !sa.hasLatHist || !sb.hasLatHist {
		c.Notes = append(c.Notes, "A run recorded before latency histograms: its percentiles are averages of per-second values, not exact.")
	}
	if a.Baseline != nil && !a.Baseline.Stable || b.Baseline != nil && !b.Baseline.Stable {
		c.Notes = append(c.Notes, "A run's baseline was unsteady: impacts measured against it are rough.")
	}
	return c
}

func fptr(v float64) *float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func lagUnit(r *Run) string {
	if galeraTopo(r.Target) {
		return "" // a receive queue, in write sets
	}
	return "s"
}

func describeTarget(t TargetInfo) string {
	s := strings.TrimSpace(t.Engine + " " + t.Flavor + " " + t.Version)
	if t.Topology != "" {
		s += " (" + t.Topology + ")"
	}
	if s == "" {
		return "an unknown target"
	}
	return s
}

func workloadLine(w *WorkloadSpec) string {
	if w == nil {
		return "the default workload"
	}
	prof := w.Profile
	if prof == "" {
		prof = "probe"
	}
	dist := w.Keys.Dist
	if dist == "" {
		dist = "uniform"
	}
	if w.Model == "open" {
		s := fmt.Sprintf("%s, open, %g/s, pool %d, keys %s", prof, w.Rate, w.Pool, dist)
		if w.Shape != nil && w.Shape.Kind != "" && w.Shape.Kind != "constant" {
			s += ", " + w.Shape.Kind
		}
		return s
	}
	return fmt.Sprintf("%s, closed, %d workers, keys %s", prof, w.Threads, dist)
}

// fmtSecsF spells whole seconds as "1m30s".
func fmtSecsF(secs float64) string {
	return (time.Duration(secs) * time.Second).String()
}

// ---------------------------------------------------------------- the page

// RunReportHTML renders one run, or two compared (b against a), as one
// self-contained page: no scripts, no fonts or images from elsewhere, so it
// opens the same from a mail, a ticket or a file share.
func RunReportHTML(a, b *Run) ([]byte, error) {
	d := reportData{Generated: time.Now().UTC().Format("2006-01-02 15:04 UTC"), Version: Version}
	d.Runs = append(d.Runs, reportRun(a, "A"))
	if b != nil {
		d.Runs = append(d.Runs, reportRun(b, "B"))
		cmp := CompareRuns(a, b)
		d.Compare = &cmp
	}
	d.Charts = reportCharts(a, b)
	var buf bytes.Buffer
	if err := reportTmpl.Execute(&buf, d); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type reportData struct {
	Generated string
	Version   string
	Runs      []reportRunData
	Compare   *Comparison
	Charts    []template.HTML
}

type reportRunData struct {
	Tag, Name, When, Length, Target, Workload, Objectives, Result, Why, Seed string
	Stats                                                                    [][2]string
	Impacts                                                                  []Impact
	Expect                                                                   []ExpectResult
	Steps                                                                    []StepResult
	Events                                                                   []Event
	Lag                                                                      string
}

func reportRun(r *Run, tag string) reportRunData {
	s := statsOf(r)
	d := reportRunData{Tag: tag, Name: r.Name, Target: describeTarget(r.Target), Workload: workloadLine(r.Workload), Length: fmtSecsF(s.secs)}
	if r.Start > 0 {
		d.When = time.Unix(r.Start, 0).UTC().Format("2006-01-02 15:04:05 UTC")
	}
	if r.Workload != nil && r.Workload.Seed != 0 {
		d.Seed = fmt.Sprint(r.Workload.Seed)
	}
	if o := r.Objectives; o != nil {
		var parts []string
		if o.P99Ms > 0 {
			parts = append(parts, fmt.Sprintf("p99 under %g ms", o.P99Ms))
		}
		if o.ErrPct > 0 {
			parts = append(parts, fmt.Sprintf("errors under %g%%", o.ErrPct))
		}
		if o.LagS > 0 {
			parts = append(parts, fmt.Sprintf("lag under %g s", o.LagS))
		}
		d.Objectives = strings.Join(parts, ", ")
	}
	d.Result = r.Result
	if sc := r.Scenario; sc != nil {
		d.Result, d.Why, d.Expect, d.Steps = sc.Status, sc.Why, sc.Expect, sc.Steps
	}
	d.Lag = "s"
	if galeraTopo(r.Target) {
		d.Lag = " write sets"
	}
	f := func(v float64, unit string) string { return fmtNum(v) + unit }
	d.Stats = [][2]string{
		{"Operations", f(s.ops, "/s") + fmt.Sprintf(" (%s writes, %s reads)", fmtNum(s.wq), fmtNum(s.rq))},
		{"Latency", fmt.Sprintf("p50 %s · p95 %s · p99 %s · p99.9 %s · slowest %s", f(s.p50, " ms"), f(s.p95, " ms"), f(s.p99, " ms"), f(s.p999, " ms"), f(s.max, " ms"))},
		{"Errors", fmt.Sprintf("%s (%s%%)%s", fmtNum(s.errs), fmtNum(s.errPct), kindsLine(s.errKinds))},
		{"Peak lag", f(s.peakLag, d.Lag)},
	}
	if s.viol > 0 || r.Objectives != nil {
		d.Stats = append(d.Stats, [2]string{"Seconds missing objectives", fmtNum(s.viol)})
	}
	if s.skipped+s.rejected > 0 {
		d.Stats = append(d.Stats, [2]string{"Arrivals not served", fmt.Sprintf("%s skipped past the timeout, %s rejected with the queue full", fmtNum(s.skipped), fmtNum(s.rejected))})
	}
	if b := r.Baseline; b != nil {
		st := "steady"
		if !b.Stable {
			st = "unsteady: " + b.Why
		}
		d.Stats = append(d.Stats, [2]string{"Baseline", fmt.Sprintf("%s ops/s, p99 %s ms (%s)", fmtNum(b.WQ+b.RQ), fmtNum(b.P99), st)})
	}
	d.Impacts = r.Impacts
	for _, e := range r.Events {
		if e.Kind == "stressor" || e.Kind == "scenario" || e.Kind == "workload" || e.Level == "bad" || e.Level == "warn" {
			d.Events = append(d.Events, e)
		}
	}
	if len(d.Events) > 60 {
		d.Events = d.Events[len(d.Events)-60:]
	}
	return d
}

func kindsLine(k map[string]float64) string {
	if len(k) == 0 {
		return ""
	}
	type kv struct {
		k string
		v float64
	}
	var l []kv
	for a, b := range k {
		if b > 0 {
			l = append(l, kv{a, b})
		}
	}
	sort.Slice(l, func(i, j int) bool { return l[i].v > l[j].v })
	var parts []string
	for _, x := range l {
		parts = append(parts, fmt.Sprintf("%s %s", x.k, fmtNum(x.v)))
	}
	if len(parts) == 0 {
		return ""
	}
	return ": " + strings.Join(parts, ", ")
}

// fmtNum keeps three significant figures, which is what a reader compares.
func fmtNum(v float64) string {
	switch {
	case math.IsNaN(v) || math.IsInf(v, 0):
		return "—"
	case v == 0:
		return "0"
	case math.Abs(v) >= 1000:
		return addCommas(fmt.Sprintf("%.0f", v))
	case math.Abs(v) >= 100:
		return fmt.Sprintf("%.0f", v)
	case math.Abs(v) >= 10:
		return fmt.Sprintf("%.1f", v)
	default:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", v), "0"), ".")
	}
}

func addCommas(s string) string {
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

// ---------------------------------------------------------------- charts

type chartSeries struct {
	name  string
	color string
	dash  bool
	ys    []float64
}

// reportCharts draws throughput, p99, errors and lag over time: one run with
// its stressors shaded, or two overlaid from their own starts.
func reportCharts(a, b *Run) []template.HTML {
	get := func(f func(Point) float64) func(*Run) []float64 {
		return func(r *Run) []float64 {
			if r == nil {
				return nil
			}
			out := make([]float64, len(r.Points))
			for i, p := range r.Points {
				out[i] = f(p)
			}
			return out
		}
	}
	type def struct {
		title, unit string
		log         bool
		f           func(*Run) []float64
	}
	defs := []def{
		{"Operations per second", "/s", false, get(func(p Point) float64 { return p.WQ + p.RQ })},
		{"p99 latency", "ms", true, get(func(p Point) float64 { return p.P99 })},
		{"Errors per second", "/s", false, get(func(p Point) float64 { return p.Errs })},
		{"Replication lag (worst member)", lagUnit(a), false, get(func(p Point) float64 { return maxOf(p.Lag) })},
	}
	var out []template.HTML
	for _, d := range defs {
		ya, yb := d.f(a), d.f(b)
		if allZero(ya) && allZero(yb) {
			continue
		}
		var ss []chartSeries
		if b == nil {
			ss = []chartSeries{{name: a.Name, color: "#4f46e5", ys: ya}}
		} else {
			ss = []chartSeries{{name: "A · " + a.Name, color: "#4f46e5", ys: ya}, {name: "B · " + b.Name, color: "#d97706", ys: yb, dash: true}}
		}
		var bands [][2]int
		if b == nil && len(a.Points) > 0 {
			t0 := a.Points[0].T
			for _, bd := range a.Bands {
				end := a.Points[len(a.Points)-1].T
				if bd.End != nil {
					end = *bd.End
				}
				bands = append(bands, [2]int{int(bd.Start - t0), int(end - t0)})
			}
		}
		out = append(out, svgChart(d.title, d.unit, d.log, ss, bands))
	}
	return out
}

func allZero(v []float64) bool {
	for _, x := range v {
		if x != 0 {
			return false
		}
	}
	return true
}

// svgChart is a plain line chart: x is seconds from the run's start.
func svgChart(title, unit string, logScale bool, ss []chartSeries, bands [][2]int) template.HTML {
	const W, H, L, R, T, B = 760.0, 190.0, 56.0, 12.0, 26.0, 26.0
	n := 0
	ymax, ymin := 0.0, math.Inf(1)
	for _, s := range ss {
		n = max(n, len(s.ys))
		for _, y := range s.ys {
			ymax = math.Max(ymax, y)
			if y > 0 {
				ymin = math.Min(ymin, y)
			}
		}
	}
	if n < 2 || ymax <= 0 {
		return ""
	}
	if math.IsInf(ymin, 1) {
		ymin = ymax / 10
	}
	var ylo, yhi float64
	if logScale {
		ylo = math.Pow(10, math.Floor(math.Log10(ymin)))
		yhi = math.Pow(10, math.Ceil(math.Log10(ymax)))
		if yhi <= ylo {
			yhi = ylo * 10
		}
	} else {
		ylo, yhi = 0, niceCeil(ymax*1.05)
	}
	x := func(i int) float64 { return L + float64(i)/float64(n-1)*(W-L-R) }
	y := func(v float64) float64 {
		var f float64
		if logScale {
			if v < ylo {
				v = ylo
			}
			f = (math.Log10(v) - math.Log10(ylo)) / (math.Log10(yhi) - math.Log10(ylo))
		} else {
			f = (v - ylo) / (yhi - ylo)
		}
		return T + (1-f)*(H-T-B)
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<figure class="chart"><svg viewBox="0 0 %.0f %.0f" role="img" aria-label="%s">`, W, H, template.HTMLEscapeString(title))
	fmt.Fprintf(&b, `<text x="%.0f" y="16" class="ct">%s</text>`, L, template.HTMLEscapeString(title))
	for _, bd := range bands {
		x0, x1 := x(clampInt(bd[0], 0, n-1)), x(clampInt(bd[1], 0, n-1))
		fmt.Fprintf(&b, `<rect x="%.1f" y="%.0f" width="%.1f" height="%.0f" class="band"/>`, x0, T, math.Max(1, x1-x0), H-T-B)
	}
	// grid and y labels
	var ticks []float64
	if logScale {
		for v := ylo; v <= yhi*1.0001; v *= 10 {
			ticks = append(ticks, v)
		}
	} else {
		for i := 0; i <= 4; i++ {
			ticks = append(ticks, ylo+(yhi-ylo)*float64(i)/4)
		}
	}
	for _, t := range ticks {
		fmt.Fprintf(&b, `<line x1="%.0f" x2="%.0f" y1="%.1f" y2="%.1f" class="grid"/><text x="%.0f" y="%.1f" class="yl">%s</text>`, L, W-R, y(t), y(t), L-6, y(t)+4, template.HTMLEscapeString(fmtNum(t)+" "+unit))
	}
	// x labels: seconds from start
	for i := 0; i <= 4; i++ {
		idx := (n - 1) * i / 4
		fmt.Fprintf(&b, `<text x="%.1f" y="%.0f" class="xl">%s</text>`, x(idx), H-8, fmtSecsF(float64(idx)))
	}
	for _, s := range ss {
		var pts []string
		for i, v := range s.ys {
			if logScale && v <= 0 {
				continue
			}
			pts = append(pts, fmt.Sprintf("%.1f,%.1f", x(i), y(v)))
		}
		dash := ""
		if s.dash {
			dash = ` stroke-dasharray="5 3"`
		}
		fmt.Fprintf(&b, `<polyline fill="none" stroke="%s" stroke-width="1.5"%s points="%s"/>`, s.color, dash, strings.Join(pts, " "))
	}
	b.WriteString(`</svg>`)
	if len(ss) > 1 {
		b.WriteString(`<figcaption>`)
		for _, s := range ss {
			fmt.Fprintf(&b, `<span><i style="background:%s"></i>%s</span>`, s.color, template.HTMLEscapeString(s.name))
		}
		b.WriteString(`</figcaption>`)
	} else if len(bands) > 0 {
		b.WriteString(`<figcaption><span><i class="bandkey"></i>a stressor was on</span></figcaption>`)
	}
	b.WriteString(`</figure>`)
	return template.HTML(b.String())
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func niceCeil(v float64) float64 {
	if v <= 0 {
		return 1
	}
	p := math.Pow(10, math.Floor(math.Log10(v)))
	for _, m := range []float64{1, 2, 2.5, 5, 10} {
		if m*p >= v {
			return m * p
		}
	}
	return 10 * p
}

var reportFuncs = template.FuncMap{
	"num": fmtNum,
	"nump": func(v *float64) string {
		if v == nil {
			return "—"
		}
		return fmtNum(*v)
	},
	"pct": func(v *float64) string {
		if v == nil {
			return ""
		}
		if math.Abs(*v) < 0.5 {
			return "±0%"
		}
		return fmt.Sprintf("%+.0f%%", *v)
	},
	"clock": func(t int64) string { return time.Unix(t, 0).UTC().Format("15:04:05") },
	"got": func(e ExpectResult) string {
		if e.Err != "" {
			return e.Err
		}
		if math.IsInf(e.Got, 1) {
			return "never"
		}
		return fmtNum(e.Got) + e.Unit
	},
	"recovery": func(v any) string {
		var im *Impact
		switch x := v.(type) {
		case *Impact:
			im = x
		case Impact:
			im = &x
		}
		if im == nil {
			return "—"
		}
		switch {
		case im.On:
			return "still on"
		case im.Recovered:
			return fmtSecsF(float64(im.RecoveredAfter))
		case im.GaveUp:
			return "not recovered"
		}
		return "recovering"
	},
	"kinds": kindsLine,
}

var reportTmpl = template.Must(template.New("report").Funcs(reportFuncs).Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Performance Sim report{{range .Runs}} · {{.Name}}{{end}}</title>
<style>
:root{--ink:#1f2330;--muted:#646b7d;--line:#e3e5ec;--bg:#fff;--soft:#f6f7fb;--good:#15803d;--bad:#b91c1c;--warn:#b45309}
@media (prefers-color-scheme:dark){:root{--ink:#e7e9f0;--muted:#a0a6b8;--line:#343849;--bg:#171923;--soft:#1f2230}}
body{font:14px/1.5 system-ui,-apple-system,Segoe UI,sans-serif;color:var(--ink);background:var(--bg);margin:0 auto;max-width:900px;padding:28px 20px 60px}
h1{font-size:22px;margin:0 0 4px}h2{font-size:17px;margin:28px 0 8px;border-bottom:1px solid var(--line);padding-bottom:4px}h3{font-size:15px;margin:18px 0 6px}
.meta{color:var(--muted);font-size:12.5px}table{border-collapse:collapse;width:100%;margin:6px 0 12px}
td,th{border-bottom:1px solid var(--line);padding:5px 8px;text-align:left;vertical-align:top}th{font-weight:600;color:var(--muted);font-size:12.5px}
td.n{text-align:right;font-variant-numeric:tabular-nums;white-space:nowrap}.better{color:var(--good);font-weight:600}.worse{color:var(--bad)}
.chip{display:inline-block;padding:1px 8px;border-radius:10px;font-size:12px;font-weight:600;background:var(--soft)}
.passed{color:var(--good)}.failed,.aborted{color:var(--bad)}.invalid,.stopped{color:var(--warn)}
.notes{background:var(--soft);border-left:3px solid var(--warn);padding:8px 12px;margin:8px 0}
.chart{margin:10px 0}.chart svg{width:100%;height:auto}.ct{font-size:13px;font-weight:600;fill:var(--ink)}
.grid{stroke:var(--line)}.yl{font-size:10px;fill:var(--muted);text-anchor:end}.xl{font-size:10px;fill:var(--muted);text-anchor:middle}
.band{fill:#f59e0b;opacity:.15}figcaption{font-size:12px;color:var(--muted);display:flex;gap:14px}figcaption i{display:inline-block;width:14px;height:3px;margin-right:5px;vertical-align:middle}
.bandkey{background:#f59e0b;opacity:.35;height:10px!important}.cols{display:grid;grid-template-columns:repeat(auto-fit,minmax(380px,1fr));gap:0 24px}
</style></head><body>
<h1>{{if .Compare}}Comparison: {{(index .Runs 0).Name}} and {{(index .Runs 1).Name}}{{else}}{{(index .Runs 0).Name}}{{end}}</h1>
<div class="meta">Performance Sim {{.Version}} · generated {{.Generated}}</div>

<div class="cols">{{range .Runs}}
<section><h2>{{if $.Compare}}{{.Tag}} · {{end}}{{.Name}} {{if .Result}}<span class="chip {{.Result}}">{{.Result}}</span>{{end}}</h2>
{{if .Why}}<p>{{.Why}}</p>{{end}}
<table>
<tr><th>When</th><td>{{.When}} · {{.Length}}</td></tr>
<tr><th>Target</th><td>{{.Target}}</td></tr>
<tr><th>Workload</th><td>{{.Workload}}{{if .Seed}} · seed {{.Seed}}{{end}}</td></tr>
{{if .Objectives}}<tr><th>Objectives</th><td>{{.Objectives}}</td></tr>{{end}}
{{range .Stats}}<tr><th>{{index . 0}}</th><td>{{index . 1}}</td></tr>{{end}}
</table></section>{{end}}</div>

{{with .Compare}}
<h2>B against A</h2>
{{if .Notes}}<div class="notes">{{range .Notes}}<div>{{.}}</div>{{end}}</div>{{end}}
<table><tr><th>Measure</th><th class="n">A</th><th class="n">B</th><th class="n">Change</th><th>Better</th></tr>
{{range .Rows}}<tr><td>{{.Name}}{{if .Unit}} <span class="meta">({{.Unit}})</span>{{end}}</td><td class="n">{{nump .A}}</td><td class="n">{{nump .B}}</td><td class="n">{{pct .Change}}</td><td>{{if eq .Better "b"}}<span class="better">B</span>{{else if eq .Better "a"}}<span class="worse">A</span>{{end}}</td></tr>{{end}}
</table>
{{if .Impacts}}<h3>Stressors</h3>
<table><tr><th>Stressor</th><th class="n">Peak p99 A</th><th class="n">B</th><th class="n">Lowest ops/s A</th><th class="n">B</th><th class="n">Recovery A</th><th class="n">B</th></tr>
{{range .Impacts}}<tr><td>{{.Label}}</td><td class="n">{{with .A}}{{num .PeakP99}} ms{{else}}—{{end}}</td><td class="n">{{with .B}}{{num .PeakP99}} ms{{else}}—{{end}}</td>
<td class="n">{{with .A}}{{num .LowOps}}{{else}}—{{end}}</td><td class="n">{{with .B}}{{num .LowOps}}{{else}}—{{end}}</td><td class="n">{{recovery .A}}</td><td class="n">{{recovery .B}}</td></tr>{{end}}
</table>{{end}}
{{end}}

<h2>Timeline</h2>
{{range .Charts}}{{.}}{{end}}

{{range .Runs}}
{{if or .Impacts .Expect .Events}}<h2>{{if $.Compare}}{{.Tag}} · {{end}}{{.Name}}: what happened</h2>{{end}}
{{if .Steps}}<h3>Steps</h3><table>{{range .Steps}}<tr><td class="meta">{{.Index}}</td><td>{{.What}}</td><td>{{.Status}}</td><td class="meta">{{.Note}}</td></tr>{{end}}</table>{{end}}
{{if .Expect}}<h3>Expectations</h3><table><tr><th>Where</th><th>Expected</th><th>Got</th><th></th></tr>
{{range .Expect}}<tr><td class="meta">{{if gt .Step 0}}step {{.Step}}{{else}}end{{end}}</td><td>{{.Metric}} {{.Want}}</td><td class="n">{{got .}}</td><td>{{if .OK}}<span class="passed">held</span>{{else}}<span class="failed">did not hold</span>{{end}}</td></tr>{{end}}</table>{{end}}
{{if .Impacts}}<h3>Stressors against the baseline</h3><table><tr><th>Stressor</th><th class="n">Peak lag</th><th class="n">Lowest ops/s</th><th class="n">Peak p99</th><th class="n">Slowest</th><th>Errors</th><th class="n">Recovery</th></tr>
{{range .Impacts}}<tr><td>{{.Label}}</td><td class="n">{{num .BaseLag}} → {{num .PeakLag}}</td><td class="n">{{num .BaseOps}} → {{num .LowOps}}</td><td class="n">{{num .BaseP99}} → {{num .PeakP99}} ms</td><td class="n">{{num .PeakMax}} ms</td><td>{{num .Errors}}{{kinds .ErrKinds}}</td><td class="n">{{recovery .}}</td></tr>{{end}}</table>{{end}}
{{if .Events}}<h3>Events</h3><table>{{range .Events}}<tr><td class="meta">{{clock .T}}</td><td>{{.Text}}</td></tr>{{end}}</table>{{end}}
{{end}}
</body></html>
`))
