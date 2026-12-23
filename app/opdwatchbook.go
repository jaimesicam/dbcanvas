package main

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// opdwatchbook.go: the passes of an operator, put together from three things that each know a part.
//
//	its metrics    that a pass ran, how long it took and how it ended, the quiet ones too
//	its log        which object, what it said, the error; grouped by reconcileID
//	the journal    what changed in the cluster and under whose name (Kubernetes States keeps it):
//	               the operator's own changes are what a pass did, the others' why it ran
//
// The book does no input or output and never asks for the time: the watcher feeds it, and so do the
// tests, with what real operators wrote. None of it is safe for two goroutines at once.

const (
	opdwPassMax   = 5000
	opdwLineMax   = 20000
	opdwChangeMax = 4000
	opdwSlack     = 150 // ms: a line or a change may be seen this much off its pass
	opdwLate      = 400 // ms: how late a change comes over the watch
	opdwPrompt    = 1200
)

type opdwPass struct {
	opdPass
	pod    string
	lo, hi int64  // it started between these
	seen   int64  // it was seen to have ended by then; 0: not from metrics
	result string // success | error | requeue | requeue_after | "" unknown
	run    bool   // the metrics counted it
	traced bool
	group  *opdwGroup
	writes []opdwWrite
	learnt bool   // its distance from the pass before it was counted
	said   string // as last sent to viewers
	logged string // traced: an error it logged and went on from
}

// end is when the pass ended, as well as it is known.
func (p *opdwPass) end() int64 {
	if p.DurMs >= 0 {
		return p.Start + int64(p.DurMs)
	}
	if p.group != nil {
		return p.group.last
	}
	return p.Start
}

// opdwWrite is a change in the cluster that the operator made. By is the field manager; sure is
// false when Kubernetes kept no name for it (taking a field away leaves none).
type opdwWrite struct {
	e    k8sEntry
	by   string
	sure bool
}

// opdwGroup is the lines of one pass.
type opdwGroup struct {
	id, controller, object, kind, pod string
	first, last                       int64
	lines                             []*opdwLine
	failed                            *opdwLine // "Reconciler error"
	pass                              *opdwPass
}

type opdwPodSeen struct {
	was   *opdwScrape
	since map[string]*opdwCtlSince
	rate  []opdwRate // readings of the last minute
}

type opdwRate struct {
	at    int64
	count map[string]float64
}

type opdwBook struct {
	ops      []*opdwOperatorDef
	managers map[string]string // field manager → the operator's words
	item     func(uid string) *k3dRawItem
	objects  func(kind string) []string // ns/name of the objects of a kind

	pods    map[string]*opdwPodSeen
	kinds   map[string]map[string]bool // controller → the kinds its log says it watches
	mains   map[string]string          // controller → the kind it reconciles
	started map[string]int64           // controller → when its workers started
	from    int64                      // the journal knows the cluster from here
	halt    int64                      // the debugger holds the operator since then; 0: it runs

	passes  []*opdwPass // by start
	byID    map[string]*opdwPass
	groups  map[string]*opdwGroup
	lines   []*opdwLine
	fresh   []*opdwLine // not sent yet
	changes []k8sEntry
	made    map[int64]string // seq of a change the operator made → its field manager
	pending []opdwWrite
	touched map[*opdwPass]bool
	gaps    map[string][]float64
	gone    []string // passes a traced one took the place of
	metrics bool     // some pod's metrics are read
}

func newOpdwBook() *opdwBook {
	return &opdwBook{managers: map[string]string{}, item: func(string) *k3dRawItem { return nil }, objects: func(string) []string { return nil },
		pods: map[string]*opdwPodSeen{}, kinds: map[string]map[string]bool{}, mains: map[string]string{}, started: map[string]int64{},
		byID: map[string]*opdwPass{}, groups: map[string]*opdwGroup{}, made: map[int64]string{}, touched: map[*opdwPass]bool{},
		gaps: map[string][]float64{}}
}

// operator tells the book about an operator that was found, by its key and its Deployment's name.
func (b *opdwBook) operator(key, deploy string) {
	def := opdwOperatorOf(key)
	if def == nil {
		return
	}
	if !slices.Contains(b.ops, def) {
		b.ops = append(b.ops, def)
	}
	words := "the " + def.Label
	if def.Key == "cnpg" || def.Key == "everest" {
		words = "the " + def.Label + " operator"
	}
	for _, n := range append(append(def.deployNames(), def.Writers...), deploy) {
		if n != "" && b.managers[n] == "" {
			b.managers[n] = words
		}
	}
}

func (b *opdwBook) ctl(name string) *opdwCtlDef {
	for _, o := range b.ops {
		if c := o.ctl(name); c != nil {
			return c
		}
	}
	return nil
}

func (b *opdwBook) kindOf(controller string) string {
	if c := b.ctl(controller); c != nil {
		return c.Kind
	}
	return b.mains[controller]
}

// watches says whether a controller is woken by changes of a kind.
func (b *opdwBook) watches(controller, kind string) bool {
	if m := b.kinds[controller]; len(m) > 0 {
		return m[kind]
	}
	c := b.ctl(controller)
	return c != nil && (c.Kind == kind || slices.Contains(c.Also, kind))
}

// ---------------------------------------------------------------- keeping order

func (b *opdwBook) touch(p *opdwPass) {
	if p != nil {
		b.touched[p] = true
	}
}

// index finds a pass from the newest end, where those that still change are.
func (b *opdwBook) index(p *opdwPass) int {
	for i := len(b.passes) - 1; i >= 0; i-- {
		if b.passes[i] == p {
			return i
		}
	}
	return -1
}

// place puts a pass where its start says, whether it is in the list or not.
func (b *opdwBook) place(p *opdwPass) {
	i := b.index(p)
	if i < 0 {
		b.passes = append(b.passes, p)
		i = len(b.passes) - 1
		b.byID[p.ID] = p
	}
	for ; i > 0 && b.passes[i-1].Start > p.Start; i-- {
		b.passes[i-1], b.passes[i] = b.passes[i], b.passes[i-1]
	}
	for ; i+1 < len(b.passes) && b.passes[i+1].Start < p.Start; i++ {
		b.passes[i+1], b.passes[i] = b.passes[i], b.passes[i+1]
	}
	b.touch(p)
	for k := i + 1; k < len(b.passes) && k < i+40; k++ {
		if q := b.passes[k]; q.Controller == p.Controller && (q.Object == p.Object || q.Object == "" || p.Object == "") {
			b.touch(q) // the pass before it is another now
			break
		}
	}
}

func (b *opdwBook) remove(p *opdwPass) {
	if i := b.index(p); i >= 0 {
		b.passes = slices.Delete(b.passes, i, i+1)
	}
	delete(b.byID, p.ID)
	delete(b.touched, p)
}

// settle sets the start in the middle of what is possible.
func (b *opdwBook) settle(p *opdwPass) {
	if p.traced {
		return
	}
	if p.lo > p.hi {
		p.lo = p.hi
	}
	p.Start = (p.lo + p.hi) / 2
	b.place(p)
}

// before is the pass of the same controller over the same object that ran before p.
func (b *opdwBook) before(p *opdwPass) *opdwPass {
	for i := b.index(p) - 1; i >= 0; i-- {
		if q := b.passes[i]; q.Controller == p.Controller && q.Object == p.Object {
			return q
		}
	}
	return nil
}

// ---------------------------------------------------------------- the metrics

// scrape takes one reading of one pod's metrics.
func (b *opdwBook) scrape(pod string, s *opdwScrape) {
	seen := b.pods[pod]
	if seen == nil {
		seen = &opdwPodSeen{since: map[string]*opdwCtlSince{}}
		b.pods[pod] = seen
	}
	b.metrics = true
	runs := opdwRuns(seen.was, s, seen.since)
	r := opdwRate{at: s.At, count: map[string]float64{}}
	for n, c := range s.C {
		r.count[n] = c.Count
		if seen.was != nil && seen.was.C[n] != nil && c.Count < seen.was.C[n].Count {
			seen.rate = nil // it started again and counts from 0
		}
	}
	seen.rate = append(seen.rate, r)
	for len(seen.rate) > 2 && seen.rate[1].at <= s.At-60_000 {
		seen.rate = seen.rate[1:]
	}
	seen.was = s
	for i := 0; i < len(runs); {
		k := i
		for k < len(runs) && runs[k].Controller == runs[i].Controller {
			k++
		}
		b.ran(pod, runs[i:k])
		i = k
	}
}

// ran takes the passes of one controller that ended between two readings.
func (b *opdwBook) ran(pod string, runs []opdwRun) {
	lo, hi := runs[0].Lo, runs[len(runs)-1].Hi
	var mine []*opdwPass
	for i, r := range runs {
		if p := b.tracedAt(r.Controller, r.Lo-500, r.Hi+500, func(p *opdwPass) bool { return !p.run }); p != nil {
			p.run, p.result, p.seen = true, r.Result, r.At
			b.touch(p)
			continue
		}
		// A marker is reached a while after the pass began when the machine is busy, so the traced pass
		// that covers most of this run is the same one.
		if p := b.tracedAt(r.Controller, r.Lo+int64(r.DurMs/2), r.Hi+int64(r.DurMs/2), func(p *opdwPass) bool { return !p.run }); p != nil {
			p.run, p.result, p.seen = true, r.Result, r.At
			b.touch(p)
			continue
		}
		p := b.openGroupPass(pod, r)
		if p == nil {
			p = &opdwPass{opdPass: opdPass{ID: fmt.Sprintf("m%d.%s.%d", r.At, r.Controller, i), How: "metrics", Controller: r.Controller, DurMs: -1}, pod: pod, lo: r.Lo, hi: r.Hi}
		} else {
			p.lo, p.hi = lo, hi // which of the runs of this second it is, its lines say better
		}
		p.run, p.result, p.seen, p.DurMs = true, r.Result, r.At, math.Round(r.DurMs*1000)/1000
		if p.group != nil {
			b.fit(p, p.group)
		}
		b.settle(p)
		mine = append(mine, p)
	}
	// How the time of several passes is shared out is a guess, and when each failed is known: one
	// cannot have begun before the one before it was over.
	sort.SliceStable(mine, func(i, j int) bool { return mine[i].end() < mine[j].end() })
	for i := len(mine) - 1; i > 0; i-- {
		p, q := mine[i], mine[i-1]
		if over := q.end() - p.Start; over > 0 && p.group != nil && p.group.failed != nil && q.group != nil && q.group.failed != nil && float64(over) < p.DurMs {
			p.DurMs -= float64(over)
			q.DurMs += float64(over)
			b.fit(p, p.group)
			b.fit(q, q.group)
			b.settle(q)
			b.settle(p)
		}
	}
}

// openGroupPass is the pass known only from its log that a run of the metrics is.
func (b *opdwBook) openGroupPass(pod string, r opdwRun) *opdwPass {
	var best, second *opdwPass
	for i := len(b.passes) - 1; i >= 0; i-- {
		p := b.passes[i]
		if p.Start < r.Lo-opdwSlack {
			break
		}
		g := p.group
		if g == nil || p.run || p.traced || p.pod != pod || p.Controller != r.Controller || g.last > r.At+opdwSlack {
			continue
		}
		if (g.failed != nil) == (r.Result == "error") {
			best = p // the oldest that fits: they ended in this order
		} else if g.failed == nil {
			second = p // the line with its error may still be on its way
		}
	}
	if best == nil && r.Result == "error" {
		return second
	}
	return best
}

// fit narrows a pass's start by the lines it wrote.
func (b *opdwBook) fit(p *opdwPass, g *opdwGroup) {
	dur := int64(math.Max(0, p.DurMs))
	p.hi = min(p.hi, g.first)
	p.lo = max(p.lo, g.last-dur)
	if g.failed != nil && p.run {
		p.lo = min(g.failed.At-dur, g.first)
		p.hi = p.lo // it is logged the moment the pass is over
	}
	if p.lo > p.hi {
		p.lo = p.hi
	}
}

// tracedAt is a traced pass of a controller that was running between two times.
func (b *opdwBook) tracedAt(controller string, from, to int64, also func(*opdwPass) bool) *opdwPass {
	for i := len(b.passes) - 1; i >= 0 && i > len(b.passes)-200; i-- {
		p := b.passes[i]
		if p.traced && p.Controller == controller && p.Start <= to && (p.DurMs < 0 || p.end() >= from) && also(p) {
			return p
		}
	}
	return nil
}

// ---------------------------------------------------------------- the log

func (b *opdwBook) line(l *opdwLine) {
	b.lines = append(b.lines, l)
	b.fresh = append(b.fresh, l)
	if n := len(b.lines); n > 1 && b.lines[n-2].At > l.At { // two pods' logs
		sort.SliceStable(b.lines, func(i, j int) bool { return b.lines[i].At < b.lines[j].At })
	}
	if len(b.lines) > opdwLineMax+opdwLineMax/10 {
		b.lines = append([]*opdwLine(nil), b.lines[len(b.lines)-opdwLineMax:]...)
	}
	if l.Controller == "" {
		return
	}
	if l.kind != "" {
		b.mains[l.Controller] = l.kind
	}
	if l.source != "" {
		if b.kinds[l.Controller] == nil {
			b.kinds[l.Controller] = map[string]bool{}
		}
		b.kinds[l.Controller][l.source] = true
	}
	if l.Msg == "Starting workers" {
		b.started[l.Controller] = l.At
	}
	id := l.ReconcileID
	if id == "" {
		if l.Msg != "Reconciler error" {
			return
		}
		id = fmt.Sprintf("e%d", l.At) // a release from before reconcileID
	}
	g := b.groups[id]
	if g == nil {
		g = &opdwGroup{id: id, controller: l.Controller, object: l.Object, kind: l.kind, pod: l.pod, first: l.At, last: l.At}
		b.groups[id] = g
	}
	if len(g.lines) < 500 {
		g.lines = append(g.lines, l)
	}
	g.first, g.last = min(g.first, l.At), max(g.last, l.At)
	if l.Msg == "Reconciler error" {
		g.failed = l
	}
	b.join(g)
}

// join finds the pass a group of lines belongs to, or makes one.
func (b *opdwBook) join(g *opdwGroup) {
	p := g.pass
	if p == nil && g.lines[0].ReconcileID != "" { // the operator's own number is on both
		for i := len(b.passes) - 1; i >= 0; i-- {
			if q := b.passes[i]; q.traced && q.group == nil && q.ReconcileID == g.id {
				q.group, g.pass, p = g, q, q
				break
			}
		}
	}
	if p == nil {
		if p = b.tracedAt(g.controller, g.first-50, g.last+50, func(p *opdwPass) bool {
			return p.group == nil && (p.Object == "" || p.Object == g.object) && g.first >= p.Start-50
		}); p == nil {
			for i := len(b.passes) - 1; i >= 0; i-- {
				q := b.passes[i]
				if q.Start < g.first-600_000 {
					break
				}
				if q.group != nil || !q.run || q.traced || q.pod != g.pod || q.Controller != g.controller || q.Object != "" && q.Object != g.object {
					continue
				}
				if g.first >= q.lo-opdwSlack && g.last <= q.seen+opdwSlack && g.last <= q.hi+int64(q.DurMs)+opdwSlack && (g.failed == nil || q.result == "error") {
					p = q
					break
				}
			}
		}
		if p == nil {
			p = &opdwPass{opdPass: opdPass{ID: "r" + g.id, How: "log", Controller: g.controller, DurMs: -1}, pod: g.pod, lo: g.first, hi: g.first}
		}
		p.group, g.pass = g, p
		p.ReconcileID = ""
		if g.lines[0].ReconcileID != "" {
			p.ReconcileID = g.id
		}
		if p.Object == "" {
			p.Object = g.object
		}
		if !p.traced {
			p.How = "log"
		}
	}
	switch {
	case p.traced:
		b.touch(p)
	case p.run:
		b.fit(p, g)
		b.settle(p)
	default:
		p.lo, p.hi = g.first, g.first
		b.settle(p)
	}
}

// ---------------------------------------------------------------- the journal

// entries takes new entries of the journal, in order.
func (b *opdwBook) entries(es []k8sEntry) {
	for _, e := range es {
		if b.from == 0 {
			b.from = e.T
		}
		if e.Op == jGap {
			continue
		}
		if e.Op != jAdd && e.Op != jMod && e.Op != jDel || e.Kind == "Lease" || e.Kind == "Event" || e.Kind == "Node" {
			continue
		}
		b.changes = append(b.changes, e)
		if n := len(b.changes); n > opdwChangeMax+opdwChangeMax/10 {
			for _, x := range b.changes[:n-opdwChangeMax] {
				delete(b.made, x.Seq)
			}
			b.changes = append([]k8sEntry(nil), b.changes[n-opdwChangeMax:]...)
		}
		if w, ok := b.writeOf(e); ok && !b.attach(w) {
			b.pending = append(b.pending, w)
			if len(b.pending) > 500 {
				b.pending = b.pending[1:]
			}
		}
		for i := len(b.passes) - 1; i >= 0 && b.passes[i].Start > e.T-2000; i-- {
			b.touch(b.passes[i]) // it may be why this one ran
		}
	}
}

// opdwManager is a field manager without what Kubernetes or a node adds to it.
func opdwManager(by string) string { by, _, _ = strings.Cut(by, "@"); return by }

var opdwMade = map[string]bool{"StatefulSet": true, "Deployment": true, "Service": true, "ConfigMap": true, "Secret": true, "PersistentVolumeClaim": true,
	"PodDisruptionBudget": true, "Job": true, "CronJob": true}

// writeOf says whether the operator made a change. Taking a field away leaves no name behind, so a
// nameless change to something the operator makes may be its own: it is if a pass was running.
func (b *opdwBook) writeOf(e k8sEntry) (opdwWrite, bool) {
	by := opdwManager(e.By)
	if b.managers[by] != "" && e.Op != jDel {
		return opdwWrite{e, by, true}, true
	}
	if by == "" && e.Op == jMod && opdwMade[e.Kind] && !e.Quiet && len(opdwFields(&e)) > 0 {
		for _, o := range b.ops {
			for _, c := range o.Ctls {
				for _, obj := range b.objects(c.Kind) {
					if c.Main && b.about(obj, &e) {
						return opdwWrite{e, "", false}, true
					}
				}
			}
		}
	}
	return opdwWrite{}, false
}

// about says whether an object belongs to the one a controller reconciles: it is owned by it, over
// any number of steps, is named after it, or is named in its spec.
func (b *opdwBook) about(object string, e *k8sEntry) bool {
	ns, name, _ := strings.Cut(object, "/")
	if object == "" || e.Namespace != ns && e.Namespace != "" {
		return false
	}
	if e.Name == name || strings.HasPrefix(e.Name, name+"-") {
		return true
	}
	it := b.item(e.UID)
	for i := 0; it != nil && i < 6; i++ {
		var up *k3dRawItem
		for _, r := range it.Metadata.OwnerReferences {
			if r.Name == name {
				return true
			}
			if up == nil {
				up = b.item(r.UID)
			}
		}
		it = up
	}
	if e.Kind == "Secret" || e.Kind == "ConfigMap" {
		for _, o := range b.ops {
			for _, c := range o.Ctls {
				if c.Main {
					if cr := b.item(k8sRefKey(c.Kind, ns, name)); cr != nil && strings.Contains(string(cr.Spec), `"`+e.Name+`"`) {
						return true
					}
				}
			}
		}
	}
	return false
}

// attach gives a change of the operator to the pass that made it.
func (b *opdwBook) attach(w opdwWrite) bool {
	t := w.e.T
	var best *opdwPass
	bestAt := -1
	for i := len(b.passes) - 1; i >= 0 && i > len(b.passes)-400; i-- {
		p := b.passes[i]
		var from, to int64
		switch {
		case p.traced:
			from, to = p.Start-50, p.end()+opdwLate
			if p.DurMs < 0 {
				to = math.MaxInt64
			}
		case p.run:
			from, to = p.lo-50, p.hi+int64(p.DurMs)+opdwLate
		case !b.metrics && p.group != nil:
			from, to = p.group.first-1500, p.group.last+1500
		default:
			continue
		}
		if t < from || t > to {
			continue
		}
		at := 1
		if def := b.ctl(p.Controller); def != nil {
			switch {
			case strings.TrimSuffix(w.by, "-controller") == p.Controller:
				at += 8
			case def.Kind == w.e.Kind:
				at += 6
			case def.Main:
				at += 2
			}
		}
		if p.Object != "" && b.about(p.Object, &w.e) {
			at += 4
		}
		if t >= p.Start && t <= p.end()+100 {
			at++
		}
		if at > bestAt {
			best, bestAt = p, at
		}
	}
	if best == nil {
		return false
	}
	b.made[w.e.Seq] = orDefault(w.by, "?")
	best.writes = append(best.writes, w)
	if best.run && !best.traced {
		best.hi = min(best.hi, max(t, best.lo))
		best.lo = max(best.lo, min(t-opdwLate-int64(best.DurMs), best.hi))
		b.settle(best)
	}
	b.touch(best)
	return true
}

// ---------------------------------------------------------------- traced passes

// takeTraced puts a pass the tracer followed in the place of what was inferred for the same time.
func (b *opdwBook) takeTraced(t opdPass) {
	t.Steps, t.Calls, t.Log, t.Chain = slices.Clone(t.Steps), slices.Clone(t.Calls), slices.Clone(t.Log), slices.Clone(t.Chain)
	p := b.byID[t.ID]
	if p == nil {
		p = &opdwPass{}
	}
	p.opdPass, p.traced = t, true
	for i := len(b.passes) - 1; i >= 0 && b.passes[i].Start > t.Start-600_000; i-- {
		q := b.passes[i]
		if q.traced || q.Controller != t.Controller || q.Object != "" && t.Object != "" && q.Object != t.Object {
			continue
		}
		if t.DurMs < 0 { // it runs: only one that began when it did
			if q.lo > t.Start+opdwSlack || q.hi < t.Start-opdwSlack {
				continue
			}
		} else if mid := q.Start + max(0, q.end()-q.Start)/2; mid < t.Start-opdwSlack || mid > t.Start+int64(t.DurMs)+opdwSlack {
			continue
		}
		p.run, p.result, p.seen, p.pod = p.run || q.run, orDefault(q.result, p.result), max(p.seen, q.seen), q.pod
		p.writes = append(p.writes, q.writes...)
		if q.group != nil && p.group == nil {
			p.group, q.group.pass = q.group, p
		}
		b.gone = append(b.gone, q.ID)
		b.remove(q)
	}
	p.lo, p.hi = t.Start, t.Start
	if p.ReconcileID == "" && p.group != nil {
		p.ReconcileID = p.group.id
	}
	p.said = "" // the viewers hear of every step it takes
	b.place(p)
}

// ---------------------------------------------------------------- once something came in

// finish works out what is new or changed and returns those passes, oldest first.
func (b *opdwBook) finish(now int64) (changed []*opdwPass) {
	left := b.pending[:0]
	for _, w := range b.pending {
		if b.attach(w) || w.e.T < now-20*60_000 {
			continue
		}
		if !b.metrics && w.sure && w.e.T < now-2000 {
			b.passOfWrite(w)
			continue
		}
		left = append(left, w)
	}
	b.pending = left
	todo := make([]*opdwPass, 0, len(b.touched))
	for p := range b.touched {
		todo = append(todo, p)
	}
	clear(b.touched)
	sort.Slice(todo, func(i, j int) bool { return todo[i].Start < todo[j].Start })
	for _, p := range todo {
		b.describe(p)
		if s := string(mustJSON(opdwLight(&p.opdPass))); s != p.said {
			p.said = s
			changed = append(changed, p)
		}
	}
	if n := len(b.passes); n > opdwPassMax+opdwPassMax/10 {
		for _, p := range b.passes[:n-opdwPassMax] {
			delete(b.byID, p.ID)
			if p.group != nil {
				delete(b.groups, p.group.id)
			}
		}
		b.passes = append([]*opdwPass(nil), b.passes[n-opdwPassMax:]...)
	}
	return changed
}

// passOfWrite is a pass known only by what it wrote: the metrics cannot be read and it logged nothing.
func (b *opdwBook) passOfWrite(w opdwWrite) {
	ctl, object := "", ""
	for _, o := range b.ops {
		for _, c := range o.Ctls {
			for _, obj := range b.objects(c.Kind) {
				if (c.Kind == w.e.Kind && obj == w.e.Namespace+"/"+w.e.Name) || (ctl == "" && c.Main && b.about(obj, &w.e)) {
					ctl, object = c.Names[0], obj
				}
			}
		}
	}
	if ctl == "" {
		return
	}
	if q := b.byID[fmt.Sprintf("w%d", w.e.Seq)]; q != nil {
		return
	}
	for i := len(b.passes) - 1; i >= 0 && b.passes[i].Start > w.e.T-3000; i-- {
		if q := b.passes[i]; q.Controller == ctl && q.Object == object && len(q.writes) > 0 && w.e.T-q.writes[len(q.writes)-1].e.T < 1000 {
			q.writes = append(q.writes, w)
			b.made[w.e.Seq] = w.by
			b.touch(q)
			return
		}
	}
	p := &opdwPass{opdPass: opdPass{ID: fmt.Sprintf("w%d", w.e.Seq), How: "log", Controller: ctl, Object: object, DurMs: -1}, lo: w.e.T, hi: w.e.T, writes: []opdwWrite{w}}
	b.made[w.e.Seq] = w.by
	b.settle(p)
}

// ---------------------------------------------------------------- what a pass was

var opdwChatter = regexp.MustCompile(`(?i)\bdeprecated\b|^waiting for |^reconcil(ed|ing) |^starting |^replaced configuration|is not ready$|^skipping |, skipping `)

// tells says whether a line is worth more than that the operator is alive: not one it writes on
// most passes, and not one that says what was left out.
func (b *opdwBook) tells(p *opdwPass, l *opdwLine) bool {
	if l.Level == k8sLevelDebug || opdwChatter.MatchString(l.Msg) {
		return false
	}
	if l.Level != k8sLevelInfo {
		return true
	}
	runs, had := 0, 0
	key := opdwErrorKey(l.Msg)
	for i := len(b.passes) - 1; i >= 0 && runs < 40; i-- {
		q := b.passes[i]
		if q.Controller != p.Controller || !q.run {
			continue
		}
		runs++
		if q.group != nil && slices.ContainsFunc(q.group.lines, func(x *opdwLine) bool { return x.key() == key }) {
			had++
		}
	}
	return runs < 5 || had*10 < runs*6
}

// loggedError is the first error a pass logged that was not what ended it.
func (b *opdwBook) loggedError(p *opdwPass) string {
	if p.group == nil {
		return ""
	}
	for _, l := range p.group.lines {
		if l.Level == k8sLevelError && l != p.group.failed {
			return opdwCut(strings.TrimSuffix(l.Msg+": "+l.Err, ": "), 1500)
		}
	}
	return ""
}

func (b *opdwBook) describe(p *opdwPass) {
	p.Kind = orDefault(p.Kind, b.kindOf(p.Controller))
	if p.Object == "" {
		if p.group != nil {
			p.Object = p.group.object
		} else if objs := b.objects(p.Kind); len(objs) == 1 {
			p.Object = objs[0]
		} else {
			for _, w := range p.writes {
				if w.e.Kind == p.Kind {
					p.Object = w.e.Namespace + "/" + w.e.Name
				}
			}
		}
	}
	prev := b.before(p)
	if p.traced {
		// What was inferred when it started is worked out again: a change is seen a moment late.
		if p.Why.How != "traced" && p.Why.How != "read" {
			p.Why = b.whyOf(p, prev)
		}
		if g := p.group; g != nil && g.failed != nil && g.failed.Err != "" && strings.HasPrefix(p.Err, opdTraceNoEnd) {
			p.Err = g.failed.Err // "panic: runtime error: …": the operator caught it and says so
			p.Did, p.Class, p.Tone = opdwCut(p.Err, 200), "errors", "danger"
		}
		if p.logged = b.loggedError(p); p.logged != "" && p.Class != "errors" {
			p.Class, p.Tone = "errors", "warn"
			p.Did = "Logged an error and went on: " + opdwCut(p.logged, 200) + ". " + p.Did
		}
		if p.Class != "" && p.Tone != "" || p.DurMs < 0 {
			return
		}
	} else {
		p.Why = b.whyOf(p, prev)
	}

	var real, status []opdwWrite
	for _, w := range p.writes {
		if w.e.Quiet {
			continue
		}
		if len(opdwFields(&w.e)) == 0 && w.e.Op == jMod {
			status = append(status, w)
		} else {
			real = append(real, w)
		}
	}
	errText := ""
	var says []string
	warn := false
	if g := p.group; g != nil {
		for _, l := range g.lines {
			switch {
			case l == g.failed:
				errText = orDefault(l.Err, l.Msg)
			case l.Level == k8sLevelError && errText == "":
				errText = strings.TrimSuffix(l.Msg+": "+l.Err, ": ")
			case b.tells(p, l):
				says = append(says, opdwSays(&l.opdLogLine))
				warn = warn || l.Level == k8sLevelWarn || l.Err != ""
			}
		}
	}
	if errText == "" && p.result == "error" {
		errText = "It returned an error. The operator's log does not say which."
	}
	p.Writes = len(real) + len(status)
	p.Err = opdwCut(errText, 1500)
	did := []string{}
	for _, w := range real {
		did = append(did, opdwWrote(&w.e))
	}
	if len(did) == 0 {
		for _, w := range status {
			did = append(did, opdwWrote(&w.e))
		}
	}
	if len(real) == 0 && len(says) > 0 {
		did = says
	}
	if n := len(did); n > 3 {
		did = append(did[:2:2], fmt.Sprintf("and %d more", n-2))
	}
	p.Did = strings.Join(did, "; ")
	failedPass := p.result == "error" || p.group != nil && p.group.failed != nil
	switch {
	case errText != "":
		p.Class, p.Tone = "errors", "danger"
		if !failedPass && p.run {
			p.Tone = "warn" // it logged an error and went on
		}
		p.Did = p.Err
	case p.Writes > 0 || len(says) > 0:
		p.Class, p.Tone = "changes", "ok"
		if warn {
			p.Tone = "warn"
		}
	default:
		p.Class, p.Tone, p.Did = "quiet", "quiet", "No change"
	}
	p.Requeue = ""
	switch {
	case failedPass:
		p.Requeue = "after " + opdwShortDur(opdwBackoff(b.failures(p)+1))
	case p.result == "requeue":
		p.Requeue = "now"
	case p.result == "requeue_after":
		if every := b.period(p.Controller); every > 0 {
			p.Requeue = "after " + opdwShortDur(every)
		} else {
			p.Requeue = "after a while"
		}
	}
	if p.traced {
		return
	}
	p.Calls = opdwCalls(p)
	p.Chain = opdwChainOf(p)
	p.Story = opdwStory(p, b)
}

// failures is how many passes over the same object failed in a row right before p.
func (b *opdwBook) failures(p *opdwPass) (n int) {
	for i := b.index(p) - 1; i >= 0 && n < 30; i-- {
		q := b.passes[i]
		if q.Controller != p.Controller || q.Object != p.Object {
			continue
		}
		if q.result != "error" && (q.group == nil || q.group.failed == nil) {
			break
		}
		n++
	}
	return n
}

// opdwBackoff is how long controller-runtime waits after the nth failure in a row, in ms.
func opdwBackoff(n int) float64 { return math.Min(5*math.Pow(2, float64(max(n, 1)-1)), 1000*1000) }

// opdwShortDur writes ms as Go does: 5s, 40ms, 1m20s.
func opdwShortDur(ms float64) string {
	d := time.Duration(ms * float64(time.Millisecond))
	if d >= 10*time.Second {
		d = d.Round(time.Second)
	} else if d >= time.Second {
		d = d.Round(100 * time.Millisecond)
	} else {
		d = d.Round(time.Millisecond)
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

func opdwEvery(ms float64) string {
	switch s := ms / 1000; {
	case s < 90:
		return fmt.Sprintf("%g s", math.Round(s*10)/10)
	case s < 5400:
		return fmt.Sprintf("%g min", math.Round(s/6)/10)
	default:
		return fmt.Sprintf("%g h", math.Round(s/360)/10)
	}
}

// ---------------------------------------------------------------- a change in words

// opdwField is a value that changed, by its path in the object.
type opdwField struct{ Path, From, To string }

var opdwHashy = regexp.MustCompile(`(?i)hash|checksum|last-applied|last-update|generation`)

// opdwFields lists what somebody asked for in a change: its spec, data and metadata, not its status.
func opdwFields(e *k8sEntry) (out []opdwField) {
	for _, c := range e.Changes {
		k := c.Key
		switch {
		case strings.HasPrefix(k, "labels"), strings.HasPrefix(k, "annotations"), strings.HasPrefix(k, "finalizers"):
			k = "metadata." + k
		case strings.HasPrefix(k, "spec"), strings.HasPrefix(k, "data"), strings.HasPrefix(k, "binaryData"):
		default:
			continue
		}
		out = append(out, opdwField{k, c.From, c.To})
	}
	return out
}

func opdwChange(path, from, to string) string {
	from, to = opdwCut(from, 60), opdwCut(to, 60)
	switch {
	case from == "" && to == "":
		return path
	case from == "":
		return path + " set to " + to
	case to == "":
		return path + " " + from + " removed"
	}
	return path + " " + from + " → " + to
}

// opdwChanged is the most telling values of a change: what was asked for before what followed.
func opdwChanged(e *k8sEntry) string {
	fields := opdwFields(e)
	sort.SliceStable(fields, func(i, j int) bool {
		return !opdwHashy.MatchString(fields[i].Path) && opdwHashy.MatchString(fields[j].Path)
	})
	if len(fields) > 0 {
		s := opdwChange(fields[0].Path, fields[0].From, fields[0].To)
		if n := len(fields) - 1; n > 0 {
			s += fmt.Sprintf(" and %d more", n)
		}
		return s
	}
	for _, c := range e.Changes {
		if c.Key != "" && !c.counts() {
			return opdwChange(c.Key, c.From, c.To)
		}
	}
	return ""
}

// opdwWrote says what the operator did with one object.
func opdwWrote(e *k8sEntry) string {
	what := e.Kind + " " + e.Name
	switch e.Op {
	case jAdd:
		return "Created " + what
	case jDel:
		return "Deleted " + what
	}
	ch := opdwChanged(e)
	if len(opdwFields(e)) == 0 {
		return strings.TrimSuffix("Status of "+what+": "+ch, ": ")
	}
	return strings.TrimSuffix("Updated "+what+": "+ch, ": ")
}

// ---------------------------------------------------------------- one pass, told

func opdwCalls(p *opdwPass) (out []opdCall) {
	for i, w := range p.writes {
		e := &w.e
		c := opdCall{ID: fmt.Sprintf("w%d", i+1), Group: "api", Verb: "Update", Kind: e.Kind, NS: e.Namespace, Name: e.Name, Start: e.T, StartUS: max(0, e.T-p.Start) * 1000, DurUS: -1,
			Kubectl: strings.TrimSpace("kubectl -n " + orDefault(e.Namespace, "default") + " get " + strings.ToLower(e.Kind) + " " + e.Name + " -o yaml --show-managed-fields")}
		switch {
		case e.Op == jAdd:
			c.Verb = "Create"
		case len(opdwFields(e)) == 0:
			c.Verb = "StatusUpdate"
		}
		if !w.sure {
			c.Text = "Kubernetes kept no name for this change. It was made while the pass ran, to an object the operator makes."
		}
		for _, ch := range e.Changes {
			key := ch.Key
			for _, f := range opdwFields(&k8sEntry{Changes: []k8sChange{ch}}) {
				key = f.Path
			}
			if ch.From != "" {
				c.Diff = append(c.Diff, opdDiffLine{"-", key + ": " + ch.From})
			}
			if ch.To != "" {
				c.Diff = append(c.Diff, opdDiffLine{"+", key + ": " + ch.To})
			}
		}
		out = append(out, c)
	}
	return out
}

func opdwChainOf(p *opdwPass) []opdChain {
	out := []opdChain{{Label: p.Why.Text, How: p.Why.How, UID: p.Why.UID}}
	for i, w := range p.writes {
		if w.e.Quiet {
			continue
		}
		how := "read"
		if !w.sure {
			how = "inferred"
		}
		val := opdwChanged(&w.e)
		if w.e.Op == jAdd {
			val = "created"
		}
		out = append(out, opdChain{Label: w.e.Kind + " " + w.e.Name, Value: val, How: how, UID: w.e.UID, Call: fmt.Sprintf("w%d", i+1)})
	}
	if p.Err != "" {
		out = append(out, opdChain{Label: "Error", Value: opdwCut(p.Err, 200), How: "read"})
	}
	return out
}

func opdwStory(p *opdwPass, b *opdwBook) string {
	var s strings.Builder
	fmt.Fprintf(&s, "%s ran for %s", p.Controller, orDefault(p.Object, "an object that is not known"))
	switch p.Why.Kind {
	case "unknown", "":
		s.WriteString(". Why is not known.")
	default:
		s.WriteString(". Reason: " + strings.TrimRight(p.Why.Text, ".") + " (inferred).")
	}
	if p.DurMs >= 0 {
		s.WriteString(" It took " + opdwShortDur(p.DurMs) + ".")
	}
	if p.Class == "quiet" {
		s.WriteString(" It changed nothing.")
	} else if p.Err != "" {
		s.WriteString(" It failed: " + strings.TrimRight(p.Err, ".") + ".")
	} else {
		s.WriteString(" " + strings.TrimRight(p.Did, ".") + ".")
	}
	if p.Requeue != "" {
		s.WriteString(" It runs again " + p.Requeue + ".")
	}
	s.WriteString(" This is read from the operator's metrics, its log and the changes in the cluster. Trace shows each step.")
	return s.String()
}

// opdwLight is a pass as a list has it.
func opdwLight(p *opdPass) *opdPass {
	l := *p
	l.Steps, l.Log, l.Chain, l.By, l.Story, l.Returned = nil, nil, nil, nil, "", ""
	l.Calls = nil
	for _, c := range p.Calls {
		if c.Verb == "Get" || c.Verb == "List" || len(l.Calls) == 20 {
			continue
		}
		c.Before, c.Sent, c.Diff = "", "", nil
		l.Calls = append(l.Calls, c)
	}
	return &l
}

// full is a pass with its log and all.
func (b *opdwBook) full(p *opdwPass) *opdPass {
	out := p.opdPass
	if len(out.Log) == 0 && p.group != nil {
		for _, l := range p.group.lines {
			out.Log = append(out.Log, l.opdLogLine)
		}
	} else if len(out.Log) == 0 {
		// An operator that writes no reconcileID: the lines of its controller while it ran.
		for _, l := range b.logBetween(p.Start-20, p.end()+20, p.Controller, p.Object) {
			if l.ReconcileID == "" && l.Controller != "" {
				out.Log = append(out.Log, l)
			}
		}
	}
	return &out
}

func (b *opdwBook) logBetween(from, to int64, controller, object string) []opdLogLine {
	out := []opdLogLine{}
	i := sort.Search(len(b.lines), func(i int) bool { return b.lines[i].At >= from })
	for ; i < len(b.lines) && b.lines[i].At <= to; i++ {
		l := b.lines[i]
		if controller != "" && l.Controller != "" && l.Controller != controller || object != "" && l.Object != "" && l.Object != object {
			continue
		}
		out = append(out, l.opdLogLine)
	}
	return out
}

// itemsOf gives the book the objects of a moment to look owners up in, by uid and by address.
func (b *opdwBook) itemsOf(m *k8sMoment) {
	b.item = func(uid string) *k3dRawItem {
		if it := m.item(uid); it != nil {
			return it
		}
		if p := strings.SplitN(uid, "/", 3); len(p) == 3 {
			return m.find(p[0], p[1], p[2])
		}
		return nil
	}
	b.objects = func(kind string) (out []string) {
		if kind == "" {
			return nil
		}
		for _, it := range m.ofKind(kind) {
			out = append(out, it.Metadata.Namespace+"/"+it.Metadata.Name)
		}
		return out
	}
}

// ---------------------------------------------------------------- managed fields

// opdwFieldOwners names the field managers that own a path of an object now.
func opdwFieldOwners(raw json.RawMessage, path string) (out []string) {
	var d struct {
		Metadata struct {
			ManagedFields []struct {
				Manager  string
				FieldsV1 map[string]any
			}
		}
	}
	if json.Unmarshal(raw, &d) != nil {
		return nil
	}
	keys := opdwPathKeys(path)
	for _, mf := range d.Metadata.ManagedFields {
		at, ok := any(mf.FieldsV1), len(keys) > 0
		for _, k := range keys {
			m, _ := at.(map[string]any)
			next, there := m["f:"+k]
			if !there {
				next, there = m[`k:{"name":"`+k+`"}`]
			}
			if !there {
				ok = len(m) == 0 && at != nil && m != nil && k != keys[0] // the whole of what is above is owned
				break
			}
			at = next
		}
		if ok && !slices.Contains(out, mf.Manager) {
			out = append(out, mf.Manager)
		}
	}
	return out
}

// opdwPathKeys splits spec.template.metadata.annotations[percona.com/x] into its keys.
func opdwPathKeys(path string) (out []string) {
	for path != "" {
		if path[0] == '[' {
			end := strings.IndexByte(path, ']')
			if end < 0 {
				return append(out, path[1:])
			}
			out = append(out, path[1:end])
			path = strings.TrimPrefix(path[end+1:], ".")
			continue
		}
		i := strings.IndexAny(path, ".[")
		if i < 0 {
			return append(out, path)
		}
		out = append(out, path[:i])
		if path[i] == '.' {
			i++
		}
		path = path[i:]
	}
	return out
}
