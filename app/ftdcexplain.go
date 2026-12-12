package main

// Every metric, searchable; and "what moved in this window".
//
// A capture of an 8.3 member holds about 7,200 metrics, of which the chosen charts read
// about 150. The other 7,000 are where an unfamiliar problem shows first, and nobody can
// page through them. Two tools make them usable: a catalogue that can be searched and
// knows which metrics ever moved, and a ranking of everything by how unusually it behaved
// in a chosen window.

import (
	"math"
	"sort"
	"strings"
)

// fcEntry is one metric in the catalogue.
type fcEntry struct {
	Name   string  `json:"name"`
	Class  string  `json:"class"`
	Unit   string  `json:"unit,omitempty"`
	First  float64 `json:"first"`
	Last   float64 `json:"last"`
	Min    float64 `json:"min"`
	Max    float64 `json:"max"`
	Moving bool    `json:"moving"`
	// Present is the share of the capture's chunks that carried it.
	Present float64 `json:"present"`
	// Expr is the expression to draw it with: a counter as its rate.
	Expr string `json:"expr"`
}

// fcFamily is a group of metrics under one prefix.
type fcFamily struct {
	Prefix string `json:"prefix"`
	Count  int    `json:"count"`
	Moving int    `json:"moving"`
}

type fcResult struct {
	Total    int        `json:"total"`
	Moving   int        `json:"moving"`
	Matched  int        `json:"matched"`
	Entries  []fcEntry  `json:"entries"`
	Families []fcFamily `json:"families"`
}

func fcExpr(m *fsMetric) string {
	if m.class() == fsClassCounter {
		return "rate(" + fgQ(m.Name) + ")"
	}
	return fgQ(m.Name)
}

func fcFamilyOf(name string) string {
	parts := strings.Split(name, ".")
	n := 2
	if parts[0] == "serverStatus" && len(parts) > 2 {
		n = 2
		if parts[1] == "wiredTiger" || parts[1] == "metrics" || parts[1] == "queues" {
			n = 3
		}
	}
	if parts[0] == "replSetGetStatus" && len(parts) > 2 && parts[1] == "members" {
		n = 3
	}
	if n > len(parts)-1 {
		n = len(parts) - 1
	}
	if n < 1 {
		n = 1
	}
	return strings.Join(parts[:n], ".")
}

// catalogue searches the capture's metrics. Every word of q must appear in the name,
// whatever the case; prefix narrows to a family.
func (c *fsCapture) catalogue(q, prefix string, movingOnly bool, limit int) *fcResult {
	words := strings.Fields(strings.ToLower(q))
	res := &fcResult{Total: len(c.Metrics), Entries: []fcEntry{}}
	fam := map[string]*fcFamily{}
	chunks := float64(len(c.Chunks))
	for i := range c.Metrics {
		m := &c.Metrics[i]
		if m.Name == ftdcTimeKey || m.Name == ftdcEndKey {
			continue
		}
		moving := m.EID >= 0
		if moving {
			res.Moving++
		}
		low := strings.ToLower(m.Name)
		ok := true
		for _, w := range words {
			if !strings.Contains(low, w) {
				ok = false
				break
			}
		}
		if !ok || (movingOnly && !moving) {
			continue
		}
		f := fcFamilyOf(m.Name)
		if fam[f] == nil {
			fam[f] = &fcFamily{Prefix: f}
		}
		fam[f].Count++
		if moving {
			fam[f].Moving++
		}
		if prefix != "" && !strings.HasPrefix(m.Name, prefix) {
			continue
		}
		res.Matched++
		if len(res.Entries) < limit {
			res.Entries = append(res.Entries, fcEntry{Name: m.Name, Class: m.class(), Unit: fsUnit(m.Name),
				First: float64(m.First), Last: float64(m.Last), Min: float64(m.Min), Max: float64(m.Max),
				Moving: moving, Present: float64(m.Chunks) / math.Max(1, chunks), Expr: fcExpr(m)})
		}
	}
	for _, f := range fam {
		res.Families = append(res.Families, *f)
	}
	sort.Slice(res.Families, func(i, j int) bool { return res.Families[i].Prefix < res.Families[j].Prefix })
	return res
}

// feRow is one metric's behaviour in the window against the baseline.
type feRow struct {
	Name   string  `json:"name"`
	Class  string  `json:"class"`
	Unit   string  `json:"unit,omitempty"`
	Expr   string  `json:"expr"`
	Family string  `json:"family"`
	Base   float64 `json:"base"`
	Win    float64 `json:"win"`
	// Change is Win relative to Base: 2 is double, 0.5 is half; 0 when Base is 0.
	Change float64 `json:"change"`
	Sigma  float64 `json:"sigma"`
	Score  float64 `json:"score"`
	// FirstAt is when it first left its baseline inside the window.
	FirstAt float64 `json:"firstAt,omitempty"`
	Up      bool    `json:"up"`
}

type feFamily struct {
	Family string  `json:"family"`
	Count  int     `json:"count"`
	Score  float64 `json:"score"`
	Top    string  `json:"top"`
}

type feResult struct {
	From     float64    `json:"from"`
	To       float64    `json:"to"`
	BaseFrom float64    `json:"baseFrom"`
	BaseTo   float64    `json:"baseTo"`
	Compared int        `json:"compared"`
	Rows     []feRow    `json:"rows"`
	Families []feFamily `json:"families"`
	Note     string     `json:"note,omitempty"`
}

// explain ranks every moving metric by how unusually it behaved in [from, to] compared
// with a baseline. Counters are compared as rates. The score is how many of its own
// baseline deviations a metric moved, times how large the move is relative to the metric
// itself: a metric that never moves does not win by moving a hair, and a noisy one does
// not win by being noisy.
func (c *fsCapture) explain(from, to, baseFrom, baseTo float64, limit int) (*feResult, error) {
	a := c.anatomy()
	if to <= from {
		return nil, errNoWindow
	}
	span := to - from
	if baseTo <= baseFrom {
		// The stretch just before, as long as the window; after it when there is none.
		baseTo = from
		baseFrom = from - math.Max(span, 60)
		if baseFrom < a.From {
			baseFrom = a.From
		}
		if baseTo-baseFrom < math.Min(span, 30) {
			baseFrom, baseTo = to, math.Min(a.To, to+math.Max(span, 60))
		}
	}
	res := &feResult{From: from, To: to, BaseFrom: baseFrom, BaseTo: baseTo, Rows: []feRow{}}
	if baseTo-baseFrom < 5 {
		res.Note = "There is nothing before or after this window in the capture to compare it with."
		return res, nil
	}
	var names []string
	for i := range c.Metrics {
		m := &c.Metrics[i]
		if m.EID >= 0 && m.class() != fsClassTime && m.Name != ftdcTimeKey && m.Name != ftdcEndKey {
			names = append(names, m.Name)
		}
	}
	// One grid over both stretches keeps a rate's first bucket honest.
	lo, hi := math.Min(baseFrom, from), math.Max(baseTo, to)
	step := math.Max(a.Interval, (hi-lo)/240)
	if step <= 0 {
		step = 1
	}
	n := int(math.Ceil((hi - lo) / step))
	if n < 4 {
		n = 4
	}
	ts, bk, err := c.buckets(names, lo, hi, n)
	if err != nil {
		return nil, err
	}
	in := func(t, f, e float64) bool { return t >= f && t <= e }
	for k := range bk {
		b := &bk[k]
		if b.Avg == nil {
			continue
		}
		v := b.Avg
		if b.Rate != nil {
			v = b.Rate
		}
		var bs, ws []float64
		for i, t := range ts {
			if math.IsNaN(v[i]) {
				continue
			}
			if in(t, from, to) {
				ws = append(ws, v[i])
			} else if in(t, baseFrom, baseTo) {
				bs = append(bs, v[i])
			}
		}
		if len(bs) < 3 || len(ws) < 1 {
			continue
		}
		res.Compared++
		bm, bsd := feMeanSD(bs)
		wm, _ := feMeanSD(ws)
		diff := wm - bm
		scale := math.Max(math.Abs(wm), math.Abs(bm))
		if scale == 0 {
			continue
		}
		rel := math.Abs(diff) / scale
		// A floor under the deviation: a metric that was perfectly flat has no noise to
		// measure against, so one percent of its level stands in for it.
		sd := math.Max(bsd, 0.01*math.Abs(bm))
		if sd == 0 {
			sd = 0.01 * scale
		}
		sigma := math.Abs(diff) / sd
		if sigma < 4 || rel < 0.25 {
			continue
		}
		// A counter must have moved by a handful of events over the window: one failed
		// command where there were none is a fact, not a trend.
		if b.Rate != nil && math.Abs(diff)*span < 5 {
			continue
		}
		// Clocks and optimes always "move"; they are not behaviour.
		if scale > 1e14 || strings.Contains(strings.ToLower(b.Name), "timestamp") {
			continue
		}
		// Size: a counter by how many events the move amounts to, a level by how much of
		// the range it has ever covered. Six page evictions where there were none are
		// unusual and unimportant; four hundred more connections are both.
		size := 1.0
		if b.Rate != nil {
			size = math.Min(1, math.Log10(1+math.Abs(diff)*span)/3)
		} else if m := c.metric(b.Name); m != nil && m.Max > m.Min {
			size = math.Min(1, math.Abs(diff)/(0.25*float64(m.Max-m.Min)))
		}
		row := feRow{Name: b.Name, Class: b.Class, Unit: fsUnit(b.Name), Family: fcFamilyOf(b.Name), Base: bm, Win: wm,
			Sigma: math.Min(sigma, 9999), Score: 20 * math.Log10(1+math.Min(sigma, 9999)) * rel * size, Up: diff > 0}
		if bm != 0 {
			row.Change = wm / bm
		}
		row.Expr = fgQ(b.Name)
		if b.Rate != nil {
			row.Expr = "rate(" + fgQ(b.Name) + ")"
			if row.Unit != "" {
				row.Unit += "/s"
			} else {
				row.Unit = "/s"
			}
		}
		for i, t := range ts {
			if in(t, from, to) && !math.IsNaN(v[i]) && math.Abs(v[i]-bm) > 4*sd {
				row.FirstAt = t
				break
			}
		}
		res.Rows = append(res.Rows, row)
	}
	sort.Slice(res.Rows, func(i, j int) bool { return res.Rows[i].Score > res.Rows[j].Score })
	fam := map[string]*feFamily{}
	for _, r := range res.Rows {
		f := fam[r.Family]
		if f == nil {
			f = &feFamily{Family: r.Family, Top: r.Name, Score: r.Score}
			fam[r.Family] = f
		}
		f.Count++
	}
	for _, f := range fam {
		res.Families = append(res.Families, *f)
	}
	sort.Slice(res.Families, func(i, j int) bool { return res.Families[i].Score > res.Families[j].Score })
	if limit > 0 && len(res.Rows) > limit {
		res.Rows = res.Rows[:limit]
	}
	return res, nil
}

func feMeanSD(v []float64) (float64, float64) {
	if len(v) == 0 {
		return math.NaN(), math.NaN()
	}
	sum := 0.0
	for _, x := range v {
		sum += x
	}
	m := sum / float64(len(v))
	ss := 0.0
	for _, x := range v {
		ss += (x - m) * (x - m)
	}
	return m, math.Sqrt(ss / float64(len(v)))
}
