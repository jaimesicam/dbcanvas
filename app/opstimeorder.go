package main

import (
	"fmt"
	"math"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// opstimeorder.go: which change was recorded before the first failure, and the timeline's endpoint.

const (
	opsRunUp  = 30 * 60 * 1000 // how far before a failure a change is looked for
	opsNearby = 2 * 60 * 1000  // changes this close are one run of them
	opsTie    = 1000           // the objects' clocks tick in seconds: closer than this has no order
)

type opsTimeOrder struct {
	list []opsMoment
	say  string
	prob string
	at   int64 // the first failure
}

func opsSameObj(a, b *opsRef) bool {
	return a != nil && b != nil && strings.EqualFold(a.Kind, b.Kind) && a.NS == b.NS && a.Name == b.Name
}

// opsOrderOf finds the first change before the first failure. ms and lanes are those of the picked
// cluster; probs are ranked. What failed is the first problem that is still so; with none of those, a
// pod or a resource that does not stand well at the capture.
func (r *opsTimeRead) order(ms []opsMoment, lanes []*opsLane, probs []*opsProblem) opsTimeOrder {
	out := opsTimeOrder{}
	var fail *opsMoment
	for _, p := range probs {
		if p.Aside != nil || !p.Now || p.Severity == "note" {
			continue
		}
		if fail = r.failureOf(p, ms); fail != nil {
			out.prob = p.ID
			break
		}
	}
	if fail == nil {
		if fail = r.failureIn(ms, lanes); fail == nil {
			out.say = "Nothing is failing at the capture, so there is no first failure to look before."
			return out
		}
		for _, p := range probs {
			if p.Now && p.Aside == nil && (opsSameObj(p.Obj, fail.Obj) || slices.ContainsFunc(p.Objs, func(o opsRef) bool { return opsSameObj(&o, fail.Obj) })) {
				out.prob = p.ID
				break
			}
		}
	}
	out.at = fail.At
	// The changes that lead up to it, back to the first of an unbroken run.
	var change, rollout *opsMoment
	for i := len(ms) - 1; i >= 0; i-- {
		m := &ms[i]
		if m.At > fail.At || m.N == fail.N && fail.N >= 0 || m.Tone != "change" || m.Kind == "state" || m.Lane == "system" || m.cluster == "" && m.Kind != "log" && !strings.HasPrefix(m.Lane, "node/") && m.Lane != fail.Lane {
			continue
		}
		if change == nil && fail.At-m.At > opsRunUp || change != nil && change.At-m.At > opsNearby {
			break
		}
		if m.Kind == "event" && strings.HasPrefix(m.Text, "SuccessfulCreate") && change != nil { // it is told as the pod's creation
			continue
		}
		if m.Kind == "rollout" && rollout == nil {
			rollout = m
		}
		change = m
	}
	if change != nil {
		out.list = append(out.list, *change)
		if rollout != nil && rollout != change { // it says what the change was
			out.list = append(out.list, *rollout)
		}
		// What the change did to the object that then failed.
		var step *opsMoment
		for i := range ms {
			m := &ms[i]
			if m.At > fail.At || m.At == fail.At && m.N >= fail.N && fail.N >= 0 {
				break
			}
			if m.At >= change.At && m.N != change.N && opsSameObj(m.Obj, fail.Obj) && (m.Kind == "created" || m.Kind == "start") {
				if step == nil || step.Kind != "created" {
					step = m
				}
			}
		}
		if step != nil && !strings.HasPrefix(change.Text, "SuccessfulCreate") && (rollout == nil || rollout.Trust == opsRecorded || !opsSameObj(step.Obj, fail.Obj)) {
			out.list = append(out.list, *step)
		}
	}
	out.list = append(out.list, *fail)
	if after := opsAfter(ms, fail); after != nil {
		out.list = append(out.list, *after)
	}
	if change == nil {
		out.say = "No change is recorded in the 30 minutes before the first failure."
	} else if gap := fail.At - change.At; gap <= opsTie {
		out.say = "The change and the first failure are recorded within a second of each other. These times count in seconds, so this does not say which came first."
	} else {
		out.say = "The first change of the run-up is recorded " + opsTimeSpan(gap) + " before the first failure. The order is recorded; that one caused the other is not."
	}
	if r.thinAt > 0 && fail.At-r.thinAt < 2*60*1000 && fail.At >= r.thinAt {
		out.say += " The events reach back no further than this, so an earlier failure can be missing."
	}
	return out
}

// failureOf is the first bad moment of a problem's objects since it began, or its own first step.
func (r *opsTimeRead) failureOf(p *opsProblem, ms []opsMoment) *opsMoment {
	objs := []*opsRef{p.Obj}
	var step *opsStep
	for i := range p.Steps {
		s := &p.Steps[i]
		if s.Role == opsRisk {
			continue
		}
		objs = append(objs, s.Obj)
		if s.At > 0 && (step == nil || s.At < step.At) {
			step = s
		}
	}
	since := p.Since
	if since == 0 && step != nil {
		since = step.At
	}
	if since == 0 {
		return nil
	}
	for i := range ms {
		m := &ms[i]
		if m.Tone == "bad" && m.Kind != "log" && m.Kind != "state" && m.At >= since-60e3 && slices.ContainsFunc(objs, func(o *opsRef) bool { return opsSameObj(o, m.Obj) }) {
			return m
		}
	}
	m := &opsMoment{At: since, Kind: "state", Tone: "bad", Text: orDefault(p.Clause, p.Title), Trust: opsRecorded, Obj: p.Obj, N: -1, From: "problem"}
	if step != nil {
		m.Text, m.Trust = step.Title, step.Trust
		if len(step.Evidence) > 0 {
			m.Cite = &step.Evidence[0]
		}
	}
	if m.Obj != nil {
		m.Who = m.Obj.Name
	}
	return m
}

// failureIn: with no problem to go by, the object that does not stand well at the capture, pods first,
// then nodes and resources, the longest failing first.
func (r *opsTimeRead) failureIn(ms []opsMoment, lanes []*opsLane) *opsMoment {
	var best *opsMoment
	rank := 9
	for _, l := range lanes {
		n := len(l.Bars)
		if n == 0 || l.Obj == nil || !slices.Contains([]string{"pods", "nodes", "resource"}, l.Group) {
			continue
		}
		last := l.Bars[n-1]
		k := 0
		switch {
		case last.Tone == "bad" && l.Group == "resource":
			k = 1
		case last.Tone == "bad":
		case last.Tone == "warn" && l.Group == "resource":
			k = 2
		case last.Tone == "warn":
			k = 3
		default:
			continue
		}
		if k > rank {
			continue
		}
		// It failed after it last stood well.
		from := l.Bars[0].From
		for _, b := range l.Bars {
			if b.Tone == "good" {
				from = b.To - 2*60*1000
			}
		}
		var first *opsMoment
		for i := range ms {
			m := &ms[i]
			if m.At >= from && m.Kind != "log" && m.Kind != "state" && opsSameObj(m.Obj, l.Obj) && (m.Tone == "bad" || k > 0 && m.Tone == "warn" && m.Kind == "condition") {
				first = m
				break
			}
		}
		if first != nil && (k < rank || best == nil || first.At < best.At) {
			best, rank = first, k
		}
	}
	return best
}

// opsAfter is what the failure is followed by: the cluster's own resource that turned, or another object's failure.
func opsAfter(ms []opsMoment, fail *opsMoment) *opsMoment {
	var other *opsMoment
	for i := range ms {
		m := &ms[i]
		if m.At < fail.At || m.N == fail.N || m.Kind == "state" || m.Tone != "bad" && m.Tone != "warn" || opsSameObj(m.Obj, fail.Obj) || m.At == fail.At && m.N < fail.N {
			continue
		}
		if m.Kind == "condition" && strings.HasPrefix(m.Lane, "resource/") {
			return m
		}
		if other == nil && m.Tone == "bad" && m.Kind != "log" {
			other = m
		}
	}
	return other
}

// ---------------------------------------------------------------- the answer

var opsWindows = []struct {
	id, label string
	ms        int64
}{{"1h", "1 hour", 3600e3}, {"24h", "24 hours", 86400e3}, {"7d", "7 days", 7 * 86400e3}, {"all", "Since creation", 0}}

const (
	opsMostMoments = 2000 // sent in one answer; the page asks again for a stretch it zooms to
	opsMostAround  = 300
	opsAroundMS    = 30 * 1000
)

type opsTimeAsk struct {
	pick, window string
	from, to, at int64
	only         bool // the records around `at`, and nothing else
}

func (r *opsTimeRead) answer(q opsTimeAsk, probs []*opsProblem) *opsTimeline {
	t := &opsTimeline{End: r.End, Thin: r.thin, ThinAt: r.thinAt, Windows: []opsWindow{}, Lanes: []opsLane{}, Moments: []opsMoment{}, Around: []opsMoment{}}
	ms := r.moments
	if q.pick != "" && q.pick != "all" {
		ms = nil
		for _, m := range r.moments {
			if opsIn(m.cluster, q.pick) {
				ms = append(ms, m)
			}
		}
	}
	probAt := opsProbMarks(probs)
	mark := func(m *opsMoment) {
		if m.Cite != nil && m.Cite.Line > 0 {
			m.Prob = probAt[m.Cite.File+":"+strconv.Itoa(m.Cite.Line)]
		}
		if m.Prob == "" && m.Obj != nil && m.Tone == "bad" {
			m.Prob = probAt[k8sRefKey(m.Obj.Kind, m.Obj.NS, m.Obj.Name)]
		}
	}
	if q.only {
		r.around(t, ms, q.at, mark)
		return t
	}
	var lanes []*opsLane
	for _, l := range r.lanes {
		if opsIn(l.Cluster, q.pick) {
			lanes = append(lanes, l)
		}
	}
	begin := r.begin(q.pick, true)
	if begin == 0 && len(ms) > 0 {
		begin = ms[0].At
	}
	order := r.order(ms, lanes, probs)
	t.OrderSay, t.OrderProb = order.say, order.prob
	for _, m := range order.list {
		if m.Cite != nil {
			ct := *m.Cite
			ct.Excerpt, m.Cite = nil, &ct
		}
		mark(&m)
		t.Order = append(t.Order, m)
	}
	first := func(from int64) int { return sort.Search(len(ms), func(i int) bool { return ms[i].At >= from }) }
	for _, w := range opsWindows {
		x := opsWindow{ID: w.id, Label: w.label, From: r.End - w.ms}
		if w.ms == 0 {
			x.From = begin
		}
		x.N = len(ms) - first(x.From)
		t.Windows = append(t.Windows, x)
	}
	t.At = q.at
	if t.At == 0 {
		if t.At = order.at; t.At == 0 {
			t.At = r.End
			for i := len(ms) - 1; i >= 0; i-- { // the last thing that changed
				if m := ms[i]; m.Tone != "none" && m.Kind != "log" && m.Kind != "state" {
					t.At = m.At
					break
				}
			}
		}
	}
	// The window asked for; without one, the shortest that holds the moment.
	i := slices.IndexFunc(t.Windows, func(w opsWindow) bool { return w.ID == q.window })
	if i < 0 {
		if i = slices.IndexFunc(t.Windows, func(w opsWindow) bool { return t.At >= w.From }); i < 0 {
			i = len(t.Windows) - 1
		}
	}
	t.Window, t.Start = t.Windows[i].ID, t.Windows[i].From
	to := r.End
	if q.from > 0 && q.to > q.from {
		t.Window, t.Start, to = "", q.from, min(q.to, r.End)
	}
	t.From, t.To = t.Start, to
	for _, l := range lanes {
		x := *l
		x.Bars = nil
		for _, b := range l.Bars {
			if b.To >= t.Start && b.From <= to {
				x.Bars = append(x.Bars, b)
			}
		}
		t.Lanes = append(t.Lanes, x)
	}
	var in []opsMoment
	for _, m := range ms {
		if max(m.At, m.End) >= t.Start && m.At <= to {
			in = append(in, m)
		}
	}
	t.Left = max(0, len(in)-opsMostMoments)
	if t.Left > 0 { // the quietest log lines go first, the oldest of them before the newer
		weight := func(m opsMoment) int {
			w := map[string]int{"bad": 0, "change": 1, "warn": 2, "good": 4, "none": 5}[m.Tone]
			if m.Kind == "log" {
				w += 3
			}
			return w
		}
		slices.SortStableFunc(in, func(a, b opsMoment) int {
			if x, y := weight(a), weight(b); x != y {
				return x - y
			}
			return b.N - a.N
		})
		in = in[:opsMostMoments]
		slices.SortFunc(in, func(a, b opsMoment) int { return a.N - b.N })
	}
	for _, m := range in {
		mark(&m)
		if m.Cite != nil { // the page draws these; the lines come with the selected moment
			m.Cite = &opsCite{File: m.Cite.File, Line: m.Cite.Line}
		}
		t.Moments = append(t.Moments, m)
	}
	r.around(t, ms, t.At, mark)
	return t
}

// opsProbMarks: the lines a problem cites, and the object it is about.
func opsProbMarks(probs []*opsProblem) map[string]string {
	at := map[string]string{}
	set := func(k, id string) {
		if at[k] == "" {
			at[k] = id
		}
	}
	for _, p := range probs {
		for _, s := range p.Steps {
			for _, e := range s.Evidence {
				if e.Line > 0 {
					set(e.File+":"+strconv.Itoa(e.Line), p.ID)
				}
			}
		}
		if p.Obj != nil && p.Now {
			set(k8sRefKey(p.Obj.Kind, p.Obj.NS, p.Obj.Name), p.ID)
		}
	}
	return at
}

// around gives every record within 30 s of a moment, in order, each with its lines. What only
// repeated before and after it is told apart.
func (r *opsTimeRead) around(t *opsTimeline, ms []opsMoment, at int64, mark func(*opsMoment)) {
	t.At = at
	near := func(x int64) bool { return x >= at-opsAroundMS && x <= at+opsAroundMS }
	var in, going []opsMoment
	for _, m := range ms {
		if m.At > at+opsAroundMS {
			break
		}
		if m.End < at-opsAroundMS && !near(m.At) {
			continue
		}
		var hit *opsTimeHit
		best := int64(math.MaxInt64)
		for i := range m.hits {
			if d := max(m.hits[i].at-at, at-m.hits[i].at); near(m.hits[i].at) && d < best {
				hit, best = &m.hits[i], d
			}
		}
		switch {
		case hit != nil:
			ct := r.citeLog(hit.file, hit.line, m.Cite.Claim)
			ct.Obj, ct.At = m.Cite.Obj, hit.at
			if m.Cite = &ct; hit.at != m.At {
				m.Then = hit.at
			}
			in = append(in, m)
		case near(m.At):
			in = append(in, m)
		case m.End > 0 && near(m.End):
			m.Then = m.End
			in = append(in, m)
		case m.Count > 1:
			m.Going = true
			going = append(going, m)
		}
	}
	when := func(m *opsMoment) int64 { return max(m.At, m.Then) }
	slices.SortStableFunc(in, func(a, b opsMoment) int { return int(when(&a) - when(&b)) })
	in = append(in, going...)
	t.AroundLeft = max(0, len(in)-opsMostAround)
	if t.AroundLeft > 0 { // those nearest to the moment
		slices.SortStableFunc(in, func(a, b opsMoment) int {
			x, y := when(&a), when(&b)
			return int(max(x-at, at-x)/1000 - max(y-at, at-y)/1000)
		})
		in = in[:opsMostAround]
		slices.SortStableFunc(in, func(a, b opsMoment) int {
			if a.Going != b.Going {
				return btoi(a.Going) - btoi(b.Going)
			}
			return int(when(&a) - when(&b))
		})
	}
	for i := range in {
		mark(&in[i])
	}
	t.Around = append(t.Around, in...)
}

func (a *App) handleOpsTimeline(w http.ResponseWriter, r *http.Request) {
	c, ok := a.opsFor(w, r)
	if !ok {
		return
	}
	v := r.URL.Query()
	num := func(k string) int64 {
		n, err := strconv.ParseFloat(v.Get(k), 64)
		if err != nil || math.IsNaN(n) || math.Abs(n) > 1e15 {
			return 0
		}
		return int64(n)
	}
	q := opsTimeAsk{pick: c.opsPick(r), window: v.Get("window"), from: num("from"), to: num("to"), at: num("at"), only: v.Get("only") == "around"}
	if q.window != "" && !slices.ContainsFunc(opsWindows, func(w struct {
		id, label string
		ms        int64
	}) bool {
		return w.id == q.window
	}) {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("there is no window %q: ask for 1h, 24h, 7d or all", q.window))
		return
	}
	if q.only && q.at == 0 {
		writeErr(w, http.StatusBadRequest, "at is missing: the moment, in milliseconds")
		return
	}
	writeJSON(w, http.StatusOK, opsTimeOf(c).answer(q, a.opsProblemsFor(c, q.pick)))
}

func init() {
	opsRoutes = append(opsRoutes, apiRoute{Method: "GET", Path: "/api/opsummary/timeline", Group: gOpSum, Handler: m((*App).handleOpsTimeline),
		Summary: "What a capture remembers, on one clock: a lane per object with its bars, every recorded moment with its file and line, and what the order shows. ?src=, ?cluster=, ?window=1h|24h|7d|all or ?from=&to=, ?at= (ms) for the records within 30 s of it, ?only=around for those alone."})
}
