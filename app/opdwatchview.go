package main

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
)

// opdwatchview.go: what the page shows of the passes: the list with its quiet stretches folded, the
// numbers above it, the errors by message, and the objects that are changed on every pass.

// ---------------------------------------------------------------- the list

type opdwFilter struct {
	Class, Controller, Object string
	All                       bool  // one row for each pass
	Before                    int64 // only passes that started before this, ms
	N                         int   // rows
}

func (f *opdwFilter) keeps(p *opdPass) bool {
	return (f.Class == "" || f.Class == "all" || p.Class == f.Class) && (f.Controller == "" || p.Controller == f.Controller) &&
		(f.Object == "" || p.Object == f.Object) && (f.Before == 0 || p.Start < f.Before)
}

func opdwFolds(p *opdPass) bool {
	return p.Class == "quiet" && !p.Kept && !p.Stopped && p.Why.Kind != "forced" && (p.DurMs >= 0 || p.How != "traced")
}

func opdwFoldKey(p *opdPass) string {
	why := "routine"
	switch p.Why.Kind {
	case "", "resync", "requeue", "unknown":
	default:
		why = p.Why.Kind + " " + p.Why.Text
	}
	return p.Controller + " " + p.Object + " " + why
}

// opdwList makes the rows, newest first, from passes in the order they started. Quiet passes of one
// controller over one object are one row until something happened to any object, so a fold never
// hides the order of events. The row is the newest of them.
func opdwList(passes []*opdPass, f opdwFilter) (rows []*opdPass, folded int) {
	if f.N <= 0 {
		f.N = 200
	}
	rows = []*opdPass{}
	open := map[string]*opdPass{}
	for i := len(passes) - 1; i >= 0; i-- {
		p := passes[i]
		quiet := opdwFolds(p) && !f.All
		if f.keeps(p) {
			if quiet {
				if row := open[opdwFoldKey(p)]; row != nil {
					if row.Fold == 0 {
						row.Fold, row.FoldIDs = 1, []string{row.ID}
					}
					row.Fold++
					folded++
					row.FoldFrom = p.Start
					if len(row.FoldIDs) < 1000 {
						row.FoldIDs = append(row.FoldIDs, p.ID)
					}
					continue
				}
			}
			if len(rows) == f.N {
				break
			}
			l := opdwLight(p)
			rows = append(rows, l)
			if quiet {
				open[opdwFoldKey(p)] = l
			}
		}
		if !quiet {
			clear(open)
		}
	}
	return rows, folded
}

// ---------------------------------------------------------------- the numbers

type opdwRateOf struct {
	Controller string  `json:"controller"`
	PerMin     float64 `json:"perMin"`
}

type opdwSlow struct {
	Name  string  `json:"name"`
	P95Ms float64 `json:"p95Ms"`
}

type opdwTiles struct {
	PerMin       *float64     `json:"perMin"` // null until there are enough readings, or without metrics
	ByController []opdwRateOf `json:"byController"`
	Errors10m    int          `json:"errors10m"`
	Commonest    string       `json:"commonest,omitempty"`
	SlowStep     *opdwSlow    `json:"slowStep,omitempty"`  // from traced passes; Watch cannot see steps
	PassP95Ms    *float64     `json:"passP95Ms,omitempty"` // the slowest controller's passes
	PassP95Of    string       `json:"passP95Of,omitempty"`
	SlowHint     string       `json:"slowHint,omitempty"`
	Queue        *float64     `json:"queue"`
	LongestSec   float64      `json:"longestSec"`
	Workers      float64      `json:"workers"`
	StoppedMs    int64        `json:"stoppedMs"` // the session fills this
	Sources      opdwSources  `json:"sources"`
}

func opdwP95(v []float64) float64 {
	sort.Float64s(v)
	return v[max(0, int(math.Ceil(float64(len(v))*0.95))-1)]
}

func (b *opdwBook) tiles(now int64) opdwTiles {
	t := opdwTiles{ByController: []opdwRateOf{}}
	rate := map[string]float64{}
	known := false
	depth, live := 0.0, false
	for _, pod := range b.pods {
		if pod.was == nil || now-pod.was.At > 15_000 {
			continue
		}
		live = true
		for _, c := range pod.was.C {
			depth += c.Depth
			t.Workers += c.Workers
			t.LongestSec = math.Max(t.LongestSec, c.Longest)
		}
		if n := len(pod.rate); n > 1 && pod.rate[n-1].at-pod.rate[0].at >= 10_000 {
			known = true
			first, last := pod.rate[0], pod.rate[n-1]
			for c, v := range last.count {
				rate[c] += (v - first.count[c]) * 60_000 / float64(last.at-first.at)
			}
		}
	}
	if live {
		t.Queue = &depth
	}
	if known {
		sum := 0.0
		for c, v := range rate {
			sum += v
			if v > 0 {
				t.ByController = append(t.ByController, opdwRateOf{c, math.Round(v*10) / 10})
			}
		}
		sum = math.Round(sum*10) / 10
		t.PerMin = &sum
		sort.Slice(t.ByController, func(i, j int) bool {
			x, y := t.ByController[i], t.ByController[j]
			return x.PerMin > y.PerMin || x.PerMin == y.PerMin && x.Controller < y.Controller
		})
	}
	durs := map[string][]float64{}
	steps := map[string][]float64{}
	for i := len(b.passes) - 1; i >= 0 && b.passes[i].Start > now-600_000; i-- {
		p := b.passes[i]
		if p.DurMs < 0 || p.Stopped {
			continue
		}
		durs[p.Controller] = append(durs[p.Controller], p.DurMs)
		for _, s := range p.Steps {
			if s.DurUS >= 0 && s.Depth == 0 {
				steps[s.Name] = append(steps[s.Name], float64(s.DurUS)/1000)
			}
		}
	}
	for c, d := range durs {
		if v := math.Round(opdwP95(d)*10) / 10; t.PassP95Ms == nil || v > *t.PassP95Ms || v == *t.PassP95Ms && c < t.PassP95Of {
			t.PassP95Ms, t.PassP95Of = &v, c
		}
	}
	for s, d := range steps {
		if v := math.Round(opdwP95(d)*10) / 10; t.SlowStep == nil || v > t.SlowStep.P95Ms || v == t.SlowStep.P95Ms && s < t.SlowStep.Name {
			t.SlowStep = &opdwSlow{s, v}
		}
	}
	if t.SlowStep == nil {
		t.SlowHint = "Trace times each step"
	}
	groups := b.errors(now - 600_000)
	for _, g := range groups {
		t.Errors10m += g.Count
	}
	if len(groups) > 0 {
		t.Commonest = groups[0].Text
	}
	return t
}

func (b *opdwBook) queues() []opdQueue {
	by := map[string]*opdQueue{}
	for _, pod := range b.pods {
		if pod.was == nil {
			continue
		}
		for name, c := range pod.was.C {
			q := by[name]
			if q == nil {
				q = &opdQueue{Controller: name}
				by[name] = q
			}
			q.Depth += int(c.Depth)
			q.Workers += int(c.Workers)
			q.WaitingSec = math.Max(q.WaitingSec, c.Longest)
		}
	}
	for ctl, n := range b.waiting() {
		if by[ctl] == nil {
			by[ctl] = &opdQueue{Controller: ctl}
		}
		by[ctl].Depth = max(by[ctl].Depth, n)
	}
	out := make([]opdQueue, 0, len(by))
	for _, q := range by {
		out = append(out, *q)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Controller < out[j].Controller })
	return out
}

// waiting counts, while the debugger holds the operator, the objects that wait for a pass by
// controller: a halted operator tells nobody what is in its queues, so it is what changed since. A
// queue holds an object once, however often it changed.
func (b *opdwBook) waiting() map[string]int {
	if b.halt == 0 {
		return nil
	}
	seen := map[string]map[string]bool{}
	i := sort.Search(len(b.changes), func(i int) bool { return b.changes[i].T >= b.halt })
	for ; i < len(b.changes); i++ {
		e := &b.changes[i]
		for _, o := range b.ops {
			for _, c := range o.Ctls {
				for _, obj := range b.objects(c.Kind) {
					if e.Kind == c.Kind && obj != e.Namespace+"/"+e.Name || e.Kind != c.Kind && (!c.Main || !b.watches(c.Names[0], e.Kind) || !b.about(obj, e)) {
						continue
					}
					if seen[c.Names[0]] == nil {
						seen[c.Names[0]] = map[string]bool{}
					}
					seen[c.Names[0]][obj] = true
				}
			}
		}
	}
	out := map[string]int{}
	for ctl, m := range seen {
		out[ctl] = len(m)
	}
	return out
}

// ---------------------------------------------------------------- errors by message

type opdwErrorGroup struct {
	Key        string   `json:"key"`
	Text       string   `json:"text"`   // the variable parts as <n>, <address>, <id>
	Sample     string   `json:"sample"` // the last one, whole
	Count      int      `json:"count"`
	First      int64    `json:"first"`
	Last       int64    `json:"last"`
	Controller string   `json:"controller,omitempty"`
	Object     string   `json:"object,omitempty"` // when it is always the same
	Step       string   `json:"step,omitempty"`   // what Reconcile called
	Func       string   `json:"func,omitempty"`   // the operator's function it came from
	File       string   `json:"file,omitempty"`
	Line       int      `json:"line,omitempty"`
	Passes     []string `json:"passes"` // the newest 50
}

// errors groups what failed since a time, the commonest first.
func (b *opdwBook) errors(since int64) []*opdwErrorGroup {
	by := map[string]*opdwErrorGroup{}
	take := func(at int64, ctl, object, text, pass string, ls ...*opdwLine) {
		k := ctl + " " + opdwErrorKey(text)
		g := by[k]
		if g == nil {
			g = &opdwErrorGroup{Key: k, Controller: ctl, Object: object, First: at, Last: at, Passes: []string{}}
			by[k] = g
		}
		g.Count++
		if g.Object != object {
			g.Object = ""
		}
		g.First = min(g.First, at)
		if at >= g.Last || g.Sample == "" {
			g.Last, g.Sample = at, text
			g.Text = opdwErrorText(text)
		}
		if pass != "" {
			if g.Passes = append(g.Passes, pass); len(g.Passes) > 50 {
				g.Passes = g.Passes[1:]
			}
		}
		for _, l := range ls {
			if g.Func == "" {
				if o := opdwOriginOf(orDefault(l.trace, l.tail)); o.Func != "" {
					g.Step, g.Func, g.File, g.Line = o.Step, o.Func, o.File, o.Line
				}
			}
			g.Step = orDefault(g.Step, l.Logger)
		}
	}
	for _, p := range b.passes {
		if p.Start < since || p.Class != "errors" {
			continue
		}
		var src []*opdwLine // the one that ended the pass first; the others may know where it is from
		if p.group != nil {
			for _, l := range p.group.lines {
				if l == p.group.failed {
					src = append([]*opdwLine{l}, src...)
				} else if l.Level == k8sLevelError {
					src = append(src, l)
				}
			}
		}
		at := p.end()
		if len(src) > 0 {
			at = src[0].At
		}
		take(at, p.Controller, p.Object, orDefault(p.Err, p.logged), p.ID, src...)
	}
	i := sort.Search(len(b.lines), func(i int) bool { return b.lines[i].At >= since })
	for ; i < len(b.lines); i++ {
		// What fails outside a pass: a job the operator runs on a clock, its start.
		if l := b.lines[i]; l.Level == k8sLevelError && b.groups[l.ReconcileID] == nil && l.Msg != "Reconciler error" {
			take(l.At, l.Controller, l.Object, strings.TrimSuffix(l.Msg+": "+l.Err, ": "), "", l)
		}
	}
	out := make([]*opdwErrorGroup, 0, len(by))
	for _, g := range by {
		slices.Reverse(g.Passes)
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Last > out[j].Last || out[i].Last == out[j].Last && out[i].Key < out[j].Key
	})
	return out
}

// ---------------------------------------------------------------- loops

type opdwLoop struct {
	Key        string   `json:"key"`
	Controller string   `json:"controller"`
	Object     string   `json:"object"` // what is reconciled
	Kind       string   `json:"kind"`   // what is changed each time
	NS         string   `json:"ns,omitempty"`
	Name       string   `json:"name"`
	UID        string   `json:"uid,omitempty"`
	Field      string   `json:"field"`
	Fields     []string `json:"fields"`
	Managers   []string `json:"managers"` // field managers: the operator's first
	Count      int      `json:"count"`    // passes that changed it
	Of         int      `json:"of"`       // passes in that time
	First      int64    `json:"first"`
	Last       int64    `json:"last"`
	Text       string   `json:"text"`
	Values     []string `json:"values,omitempty"` // what it goes back and forth between
}

const (
	opdwLoopLeast = 5 // passes with the same change before it is one
	opdwLoopFight = 4 // when somebody else is seen writing the field in between
)

// loops finds the objects that are changed on each of the last passes over something. A pass
// without the change may be among them, two in a row end it.
func (b *opdwBook) loops(now int64) []opdwLoop {
	out := []opdwLoop{}
	type scope struct{ ctl, object string }
	recent := map[scope][]*opdwPass{} // newest first
	order := []scope{}
	for i := len(b.passes) - 1; i >= 0 && b.passes[i].Start > now-15*60_000; i-- {
		p := b.passes[i]
		k := scope{p.Controller, p.Object}
		if p.DurMs < 0 && !(p.group != nil || len(p.writes) > 0) {
			continue
		}
		if recent[k] == nil {
			order = append(order, k)
		}
		if len(recent[k]) < 200 {
			recent[k] = append(recent[k], p)
		}
	}
	type target struct{ uid, field string }
	for _, sc := range order {
		ps := recent[sc]
		seen := map[target]bool{}
		type fought struct {
			loop   opdwLoop
			hashy  bool
			others int
		}
		byObj := map[string][]fought{}
		for _, p := range ps[:min(2, len(ps))] {
			for _, w := range p.writes {
				if w.e.Op != jMod {
					continue
				}
				for _, f := range opdwFields(&w.e) {
					tg := target{w.e.UID, f.Path}
					if seen[tg] {
						continue
					}
					seen[tg] = true
					l := opdwLoop{Controller: sc.ctl, Object: sc.object, Kind: w.e.Kind, NS: w.e.Namespace, Name: w.e.Name, UID: w.e.UID, Field: f.Path}
					mine, by := map[int64]bool{}, w.by
					miss := 0
					for i, q := range ps {
						at := opdwWroteField(q, tg.uid, tg.field)
						if at == nil {
							if miss++; miss == 2 {
								break
							}
							continue
						}
						miss = 0
						l.Count++
						if l.Count == 1 { // what the operator writes, before what the others do
							for _, x := range opdwFields(&at.e) {
								if x.Path == tg.field && x.To != "" {
									l.Values = append(l.Values, x.To)
								}
							}
						}
						l.Of = i + 1
						l.First = at.e.T
						l.Last = max(l.Last, at.e.T)
						mine[at.e.Seq] = true
						by = orDefault(by, at.by)
					}
					if l.Count < opdwLoopFight {
						continue
					}
					others := map[string]int{}
					n := 0
					for _, e := range b.changes {
						if e.UID != tg.uid || e.T < l.First-60_000 || b.made[e.Seq] != "" || e.Op != jMod {
							continue
						}
						for _, x := range opdwFields(&e) {
							if x.Path == tg.field && e.By != "" {
								others[opdwManager(e.By)]++
								n++
								if len(l.Values) < 4 && x.To != "" && !slices.Contains(l.Values, x.To) {
									l.Values = append(l.Values, x.To)
								}
							}
						}
					}
					if n < 2 && l.Count < opdwLoopLeast {
						continue
					}
					if by == "" {
						by = b.operatorName()
					}
					l.Managers = append([]string{by}, opdwByCount(others)...)
					if n == 0 {
						if it := b.item(tg.uid); it != nil {
							for _, m := range opdwFieldOwners(it.Raw, tg.field) {
								if b.managers[opdwManager(m)] == "" && !slices.Contains(l.Managers, m) {
									l.Managers = append(l.Managers, m)
								}
							}
						}
					}
					byObj[tg.uid] = append(byObj[tg.uid], fought{l, opdwHashy.MatchString(f.Path), n})
				}
			}
		}
		for _, uid := range opdwKeys(byObj) {
			fs := byObj[uid]
			sort.SliceStable(fs, func(i, j int) bool {
				if fs[i].hashy != fs[j].hashy {
					return !fs[i].hashy
				}
				return fs[i].others > fs[j].others
			})
			l := fs[0].loop
			for _, f := range fs {
				l.Fields = append(l.Fields, f.loop.Field)
			}
			l.Key = l.Controller + " " + l.Kind + " " + l.NS + "/" + l.Name + " " + l.Field
			l.Text = b.loopText(&l, fs[0].others)
			out = append(out, l)
		}
	}
	return out
}

func (b *opdwBook) loopText(l *opdwLoop, others int) string {
	on := fmt.Sprintf("each of the last %d passes", l.Count)
	if l.Of > l.Count {
		on = fmt.Sprintf("%d of the last %d passes", l.Count, l.Of)
	}
	s := fmt.Sprintf("%s %s has been updated on %s", l.Kind, l.Name, on)
	op := orDefault(b.managers[l.Managers[0]], "the operator")
	switch {
	case len(l.Managers) > 1 && others > 0:
		return s + ": " + op + " and " + strings.Join(l.Managers[1:], ", ") + " are fighting over " + l.Field + "."
	case len(l.Managers) > 1:
		return s + ": " + op + " keeps changing " + l.Field + ", which " + strings.Join(l.Managers[1:], ", ") + " set as well."
	}
	return s + ": " + op + " keeps changing " + l.Field + ". Nobody else was seen writing it."
}

func (b *opdwBook) operatorName() string {
	for _, o := range b.ops {
		if n := o.deployNames(); len(n) > 0 {
			return n[0]
		}
	}
	return "the operator"
}

func opdwWroteField(p *opdwPass, uid, field string) *opdwWrite {
	for i := range p.writes {
		if w := &p.writes[i]; w.e.UID == uid {
			for _, f := range opdwFields(&w.e) {
				if f.Path == field {
					return w
				}
			}
		}
	}
	return nil
}

func opdwByCount(m map[string]int) []string {
	out := opdwKeys(m)
	sort.SliceStable(out, func(i, j int) bool { return m[out[i]] > m[out[j]] })
	return out
}

func opdwKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
