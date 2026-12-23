package main

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// opdwatchwhy.go: why a pass ran, as far as it can be told from outside.
//
// The queue's item does not say who put it there, so this is inferred: a pass that a change woke
// starts within moments of it, or of the end of the pass that was running when it came. A failed pass
// is tried again after a wait that doubles. One that asked to come back does so after the same
// time, which is learned per controller. Several changes can lead to one pass: the others that fit are
// listed as candidates.

var opdwForced = regexp.MustCompile(`(?i)dbcanvas|force|reconcil|refresh|trigger|restart`)

// opdwRank is how well a change explains a pass.
const (
	opdwRankNone   = iota
	opdwRankUnseen // a kind this controller does not watch
	opdwRankStatus // a status or a counter moved
	opdwRankOwn    // the operator's own change
	opdwRankOther  // a watched object somebody else changed
	opdwRankMain   // the object itself, by somebody else
	opdwRankForced
)

type opdwCause struct {
	rank int
	e    k8sEntry
	text string
}

// causes lists the changes that can have woken a pass, the likeliest first.
func (b *opdwBook) causes(p, prev *opdwPass) (out []opdwCause) {
	from, busyTo := p.lo-opdwPrompt-200, int64(0)
	if prev != nil {
		busyTo = prev.end()
		if prev.run && !prev.traced {
			busyTo = prev.lo + int64(prev.DurMs)
		}
		from = min(from, prev.lo)
	}
	i := sort.Search(len(b.changes), func(i int) bool { return b.changes[i].T >= from })
	kind := orDefault(p.Kind, b.kindOf(p.Controller))
	for ; i < len(b.changes); i++ {
		e := b.changes[i]
		if e.T > p.hi+80 {
			break
		}
		if prev != nil && (e.T < prev.Start-250 || e.Seq == prev.Why.Seq) {
			continue // the pass before it took this one in
		}
		if p.lo-max(e.T, busyTo) > opdwPrompt {
			continue
		}
		if slices.ContainsFunc(p.writes, func(w opdwWrite) bool { return w.e.Seq == e.Seq }) {
			continue
		}
		c := opdwCause{e: e}
		main := e.Kind == kind && (p.Object == "" || p.Object == e.Namespace+"/"+e.Name)
		fields := opdwFields(&e)
		switch {
		case !main && e.Kind == kind, !main && !b.about(p.Object, &e):
			continue
		case !main && !b.watches(p.Controller, e.Kind):
			c.rank = opdwRankUnseen
		case b.made[e.Seq] != "":
			c.rank = opdwRankOwn
		case main && len(fields) > 0 && e.Op == jMod && opdwOnlyForced(fields):
			c.rank = opdwRankForced
		case main && (len(fields) > 0 || e.Op != jMod):
			c.rank = opdwRankMain
		case e.Op == jMod && (len(fields) == 0 && e.Quiet):
			c.rank = opdwRankStatus
		default:
			c.rank = opdwRankOther
		}
		c.text = b.causeText(&c, main)
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].rank != out[j].rank {
			return out[i].rank > out[j].rank
		}
		return out[i].e.T > out[j].e.T // the nearest
	})
	return out
}

func opdwOnlyForced(fields []opdwField) bool {
	for _, f := range fields {
		if !strings.HasPrefix(f.Path, "metadata.annotations") || !opdwForced.MatchString(f.Path) {
			return false
		}
	}
	return true
}

func (b *opdwBook) causeText(c *opdwCause, main bool) string {
	e := &c.e
	what := e.Kind + " " + e.Name
	who := ""
	if e.ByText != "" && c.rank != opdwRankOwn && e.ByText != "Kubernetes" {
		who = " (by " + e.ByText + ")"
	}
	switch {
	case c.rank == opdwRankForced:
		f := opdwFields(e)[0]
		if strings.Contains(strings.ToLower(f.Path), "dbcanvas") {
			return "Forced from DBCanvas (annotation)"
		}
		return "Forced by an annotation: " + strings.TrimPrefix(f.Path, "metadata.annotations.") + who
	case e.Op == jAdd:
		return what + " created" + who
	case e.Op == jDel:
		return what + " deleted"
	case c.rank == opdwRankOwn:
		return "The operator's own change to " + what
	case main && len(opdwFields(e)) > 0:
		return opdwChanged(e) + who
	case len(opdwFields(e)) == 0:
		if ch := opdwChanged(e); ch != "" {
			return what + " changed: " + ch
		}
	}
	return what + " changed" + who
}

// whyOf decides.
func (b *opdwBook) whyOf(p, prev *opdwPass) opdWhy { return b.whyAfter(p, prev, b.failures(p)) }

// whyAt is the same for a pass that is not in the book.
func (b *opdwBook) whyAt(p, prev *opdwPass) opdWhy {
	n := 0
	if prev != nil {
		if n = b.failures(prev); prev.result == "error" || prev.group != nil && prev.group.failed != nil {
			n++
		}
	}
	return b.whyAfter(p, prev, n)
}

func (b *opdwBook) whyAfter(p, prev *opdwPass, fails int) opdWhy {
	w := opdWhy{How: "inferred", Kind: "unknown", Text: "Not known"}
	causes := b.causes(p, prev)
	var top *opdwCause
	if len(causes) > 0 && causes[0].rank > opdwRankUnseen {
		top = &causes[0]
	}
	gap, period := -1.0, b.period(p.Controller)
	failed := false
	if prev != nil {
		gap = math.Max(0, float64(p.Start-prev.end()))
		failed = prev.result == "error" || prev.group != nil && prev.group.failed != nil
	}
	slack := float64(p.hi-p.lo)/2 + 300
	resync := ""
	if prev != nil && !failed && (prev.result == "requeue_after" || prev.result == "" && period > 0) {
		if period > 0 && math.Abs(gap-period) <= slack+period*0.12 {
			resync = "Resync, every " + opdwEvery(period)
		} else if period == 0 && gap >= 900 {
			resync = "Resync, after " + opdwEvery(gap)
		}
	}
	retry := ""
	if failed {
		n := fails
		if wait := opdwBackoff(n); gap <= wait*1.5+slack+1000 {
			if retry = "Retry after an error"; n > 1 {
				retry += fmt.Sprintf(" (%d in a row, waits %s)", n, opdwShortDur(wait))
			}
		}
	}
	take := func(c *opdwCause, kind string) {
		w.Kind, w.Text, w.UID, w.Seq = kind, c.text, c.e.UID, c.e.Seq
	}
	started, up := b.started[p.Controller]
	switch {
	case top != nil && top.rank == opdwRankForced:
		take(top, "forced")
	case top != nil && top.rank == opdwRankMain:
		take(top, "change")
	case up && p.Start >= started-200 && p.Start-started < 5000 && (prev == nil || prev.Start < started):
		w.Kind, w.Text = "start", "The operator started"
	case retry != "":
		w.Kind, w.Text = "retry", retry
	case top != nil && top.rank == opdwRankOther:
		take(top, "change")
	case resync != "" && (top == nil || float64(p.Start-top.e.T) > slack+500):
		w.Kind, w.Text = "requeue", resync
	case top != nil:
		take(top, "change")
	case resync != "":
		w.Kind, w.Text = "requeue", resync
	case prev != nil && prev.result == "requeue":
		w.Kind, w.Text = "requeue", "The pass before it asked to run again"
	case prev != nil && prev.result == "requeue_after" && gap >= 900:
		w.Kind, w.Text = "requeue", "Resync, after "+opdwEvery(gap)
	case b.from > 0 && p.Start < b.from-1000 || b.from == 0:
		w.Text = "Not known: it ran before DBCanvas watched this cluster"
	}
	add := func(s string) {
		if s != "" && s != w.Text && !slices.Contains(w.Candidates, s) && len(w.Candidates) < 6 {
			w.Candidates = append(w.Candidates, s)
		}
	}
	for i := range causes {
		if causes[i].rank > opdwRankUnseen {
			add(causes[i].text)
		}
	}
	add(retry)
	add(resync)
	if w.Kind == "unknown" {
		for i := range causes {
			if c := &causes[i]; c.rank == opdwRankUnseen && c.e.Op != "" {
				add(c.text + ", a kind this controller is not known to watch")
			}
		}
	}
	b.learn(p, prev, gap, top != nil && top.rank > opdwRankOwn || failed)
	return w
}

// learn counts the time from the end of a pass that asked to come back to the next one.
func (b *opdwBook) learn(p, prev *opdwPass, gap float64, woken bool) {
	if prev == nil || p.run != prev.run || prev.run && prev.result != "requeue_after" || !p.run && (p.Class != "quiet" && p.Class != "" || prev.Class != "quiet") {
		return
	}
	if p.learnt || woken || gap < 500 || p.Stopped || prev.Stopped {
		return
	}
	p.learnt = true
	g := append(b.gaps[p.Controller], gap)
	if len(g) > 60 {
		g = g[len(g)-60:]
	}
	b.gaps[p.Controller] = g
}

// period is the learned time between the passes of a controller that nothing woke, in ms; 0 until
// three agree, or two on a round number.
func (b *opdwBook) period(controller string) float64 { return opdwPeriod(b.gaps[controller]) }

func opdwPeriod(gaps []float64) float64 {
	g := slices.Clone(gaps)
	sort.Float64s(g)
	if len(g) == 2 && math.Abs(g[0]-g[1]) <= g[0]*0.12+200 {
		if ms, nice := opdwNice(g[0]/2 + g[1]/2); nice {
			return ms
		}
	}
	bestAt, bestN := 0, 0
	for i := range g {
		n := 0
		for i+n < len(g) && g[i+n] <= g[i]*1.12+400 {
			n++
		}
		if n > bestN {
			bestAt, bestN = i, n
		}
	}
	if bestN < 3 || bestN*3 < len(g) {
		return 0
	}
	ms, _ := opdwNice(g[bestAt+bestN/2])
	return ms
}

// opdwNice is the round number somebody will have set, when there is one near.
func opdwNice(ms float64) (float64, bool) {
	for _, nice := range []float64{1, 2, 3, 5, 10, 15, 20, 30, 60, 120, 300, 600, 1800, 3600} {
		if nice *= 1000; math.Abs(ms-nice) <= nice*0.1+150 {
			return nice, true
		}
	}
	return math.Round(ms/100) * 100, false
}
