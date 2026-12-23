package main

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

// opdtracecompare.go: two passes side by side. "Why did this pass restart a pod and the one before
// it did not" is a list of what one did and the other did not.

type opdPassDiff struct {
	A, B *opdPass
	Says string           `json:"says"`
	Rows []opdPassDiffRow `json:"rows"`
}

type opdPassDiffRow struct {
	What string `json:"what"` // step | call | value | time | log | result
	Name string `json:"name"`
	A    string `json:"a"`
	B    string `json:"b"`
	Tone string `json:"tone,omitempty"`
}

const opdCompareRows = 60 // of one sort

func opdComparePasses(a, b *opdPass) opdPassDiff {
	d := opdPassDiff{A: a, B: b, Rows: []opdPassDiffRow{}}
	if a == nil || b == nil {
		return d
	}
	count := map[string]int{}
	row := func(what, name, x, y, tone string) {
		if count[what]++; count[what] <= opdCompareRows {
			d.Rows = append(d.Rows, opdPassDiffRow{what, name, x, y, tone})
		}
	}
	const none = "not in this pass"

	// The result, and why each ran.
	if x, y := orDefault(a.Returned, a.Err), orDefault(b.Returned, b.Err); x != y {
		tone := ""
		if (a.Err == "") != (b.Err == "") {
			tone = "danger"
		}
		row("result", "Returned", orDefault(x, "not known"), orDefault(y, "not known"), tone)
	}
	if a.Why.Text != b.Why.Text {
		row("result", "Why it ran", orDefault(a.Why.Text, "not known"), orDefault(b.Why.Text, "not known"), "")
	}
	if a.Did != b.Did {
		row("result", "What it did", a.Did, b.Did, "")
	}

	// Steps.
	type stepSum struct {
		name string
		n    int
		us   int64
		err  string
		vals map[string]string
	}
	steps := func(p *opdPass) (order []string, by map[string]*stepSum) {
		by = map[string]*stepSum{}
		for _, s := range p.Steps {
			x := by[s.Step]
			if x == nil {
				x = &stepSum{name: orDefault(s.Name, s.Step), vals: map[string]string{}}
				by[s.Step] = x
				order = append(order, s.Step)
			}
			x.n++
			x.us += max(0, s.DurUS)
			x.err = orDefault(x.err, s.Err)
			for _, v := range s.Values {
				if _, had := x.vals[v.Name]; !had {
					x.vals[v.Name] = v.Value
				}
			}
		}
		return order, by
	}
	oa, sa := steps(a)
	ob, sb := steps(b)
	both := slices.Clone(oa)
	for _, k := range ob {
		if sa[k] == nil {
			both = append(both, k)
		}
	}
	say := func(s *stepSum) string {
		if s == nil {
			return none
		}
		t := opdTraceMs(s.us)
		if s.n > 1 {
			t += ", " + opdTraceTimes(s.n)
		}
		if s.err != "" {
			t += ", returned an error: " + opdCut(s.err, 160)
		}
		return t
	}
	var onlyA, onlyB []string
	timed := !a.Stopped && !b.Stopped
	for _, k := range both {
		x, y := sa[k], sb[k]
		switch {
		case y == nil:
			onlyA = append(onlyA, x.name)
			row("step", x.name, say(x), none, "warn")
			continue
		case x == nil:
			onlyB = append(onlyB, y.name)
			row("step", y.name, none, say(y), "warn")
			continue
		case (x.err == "") != (y.err == "") || x.n != y.n:
			row("step", x.name, say(x), say(y), "")
		case timed && opdTraceSlower(x.us, y.us):
			row("time", x.name, opdTraceMs(x.us), opdTraceMs(y.us), "")
		}
		var names []string
		for n := range x.vals {
			names = append(names, n)
		}
		for n := range y.vals {
			if _, had := x.vals[n]; !had {
				names = append(names, n)
			}
		}
		slices.Sort(names)
		for _, n := range names {
			if x.vals[n] != y.vals[n] {
				row("value", x.name+": "+n, orDefault(x.vals[n], "not read"), orDefault(y.vals[n], "not read"), "")
			}
		}
	}
	if timed && a.DurMs >= 0 && b.DurMs >= 0 && opdTraceSlower(int64(a.DurMs*1000), int64(b.DurMs*1000)) {
		row("time", "The whole pass", opdTraceMs(int64(a.DurMs*1000)), opdTraceMs(int64(b.DurMs*1000)), "")
	}

	// Calls: the same call is the same verb on the same object, or the same statement on the same host.
	type callSum struct {
		c     *opdCall
		n     int
		noops int
		us    int64
	}
	calls := func(p *opdPass) (order []string, by map[string]*callSum) {
		by = map[string]*callSum{}
		for i := range p.Calls {
			c := &p.Calls[i]
			k := strings.Join([]string{c.Group, c.Verb, c.Kind, c.NS, c.Name}, "|")
			if c.Group != "api" {
				k += "|" + c.Host + "|" + c.Text
			} else if c.Verb == "List" {
				k += "|" + c.Text
			}
			x := by[k]
			if x == nil {
				x = &callSum{c: c}
				by[k] = x
				order = append(order, k)
			}
			x.n++
			x.us += max(0, c.DurUS)
			if c.Noop {
				x.noops++
			} else if opdTraceIsWrite(c) && x.c.Noop {
				x.c = c // the one that changed something is worth showing
			}
		}
		return order, by
	}
	ca, ka := calls(a)
	cb, kb := calls(b)
	all := slices.Clone(ca)
	for _, k := range cb {
		if ka[k] == nil {
			all = append(all, k)
		}
	}
	sayCall := func(x *callSum) string {
		if x == nil {
			return none
		}
		var l []string
		c := x.c
		switch {
		case c.Err != "":
			l = append(l, "failed: "+opdCut(c.Err, 160))
		case opdTraceIsWrite(c) && c.Noop:
			l = append(l, "changed nothing")
		case opdTraceIsWrite(c) && len(c.Diff) > 0 && c.Verb != "Create":
			plus, minus := 0, 0
			for _, q := range c.Diff {
				if q.Op == "+" {
					plus++
				} else if q.Op == "-" {
					minus++
				}
			}
			l = append(l, fmt.Sprintf("changed %s", opdTraceCount(max(plus, minus), "line")))
		}
		if x.n > 1 {
			l = append(l, opdTraceTimes(x.n))
		}
		l = append(l, opdTraceMs(x.us))
		return strings.Join(l, ", ")
	}
	for _, k := range all {
		x, y := ka[k], kb[k]
		c := (&callSum{}).c
		if x != nil {
			c = x.c
		} else {
			c = y.c
		}
		name := opdTraceCallTitle(c)
		write := opdTraceIsWrite(c)
		switch {
		case x == nil || y == nil:
			tone := ""
			if write && !(x != nil && x.c.Noop) && !(y != nil && y.c.Noop) {
				tone = "warn"
			}
			row("call", name, sayCall(x), sayCall(y), tone)
		case (x.c.Err == "") != (y.c.Err == ""):
			row("call", name, sayCall(x), sayCall(y), "danger")
		case write && x.c.Noop != y.c.Noop:
			row("call", name, sayCall(x), sayCall(y), "warn")
		case write && !x.c.Noop && !slices.Equal(x.c.Diff, y.c.Diff) && (len(x.c.Diff) > 0 || len(y.c.Diff) > 0):
			row("value", name, opdTraceDiffText(x.c.Diff), opdTraceDiffText(y.c.Diff), "")
		case timed && x.n == y.n && opdTraceSlower(x.us, y.us):
			row("time", name, opdTraceMs(x.us), opdTraceMs(y.us), "")
		}
	}

	// The log.
	logs := func(p *opdPass) (order []string, by map[string]opdLogLine) {
		by = map[string]opdLogLine{}
		for _, l := range p.Log {
			if _, had := by[l.Msg]; !had {
				by[l.Msg] = l
				order = append(order, l.Msg)
			}
		}
		return order, by
	}
	la, ga := logs(a)
	lb, gb := logs(b)
	tone := func(l opdLogLine) string {
		switch l.Level {
		case "error":
			return "danger"
		case "warn":
			return "warn"
		}
		return ""
	}
	for _, m := range la {
		if _, has := gb[m]; !has {
			row("log", m, orDefault(ga[m].Err, "logged"), "not logged", tone(ga[m]))
		}
	}
	for _, m := range lb {
		if _, has := ga[m]; !has {
			row("log", m, "not logged", orDefault(gb[m].Err, "logged"), tone(gb[m]))
		}
	}
	for what, n := range count {
		if n > opdCompareRows {
			d.Rows = append(d.Rows, opdPassDiffRow{What: what, Name: fmt.Sprintf("and %d more", n-opdCompareRows)})
		}
	}
	slices.SortStableFunc(d.Rows, func(x, y opdPassDiffRow) int { return opdCompareOrder(x.What) - opdCompareOrder(y.What) })
	d.Says = opdCompareSays(a, b, onlyA, onlyB, len(d.Rows))
	return d
}

func opdCompareOrder(what string) int {
	return slices.Index([]string{"result", "step", "call", "value", "time", "log"}, what)
}

// opdTraceSlower: a difference worth a row. Two runs of the same code are never equally fast.
func opdTraceSlower(a, b int64) bool {
	d := math.Abs(float64(a - b))
	return d > 20_000 && d > 0.5*float64(min(a, b))
}

func opdTraceCallTitle(c *opdCall) string {
	switch c.Group {
	case "api":
		return strings.TrimSpace(c.Verb + " " + c.Kind + " " + orDefault(c.Name, c.Text))
	case "db":
		return orDefault(c.Name, orDefault(c.Host, "database")) + ": " + opdCut(c.Text, 160)
	}
	return orDefault(c.Name, "pod") + ": " + opdCut(c.Text, 160)
}

func opdTraceDiffText(l []opdDiffLine) string {
	var out []string
	for _, x := range l {
		if x.Op == "-" || x.Op == "+" {
			out = append(out, x.Op+" "+strings.TrimSpace(x.Text))
		}
		if len(out) == 8 {
			break
		}
	}
	if len(out) == 0 {
		return "changed nothing"
	}
	return strings.Join(out, "\n")
}

func opdCompareSays(a, b *opdPass, onlyA, onlyB []string, rows int) string {
	did := func(p *opdPass) string {
		done, status := opdTraceDone(p, 2)
		switch {
		case p.Err != "":
			return "returned an error (" + opdCut(p.Err, 120) + ")"
		case len(done) > 0:
			return opdTraceAnd(done)
		case len(status) > 0:
			return "wrote only the status of " + opdTraceAnd(status)
		case p.Did != "" && p.Did != "No change":
			return "did this: " + p.Did
		}
		return "changed nothing"
	}
	if rows == 0 {
		return "The two passes did the same."
	}
	var s []string
	x, y := did(a), did(b)
	if x == y {
		s = append(s, "Both passes "+x+".")
	} else {
		s = append(s, "The first pass "+x+", the second "+y+".")
	}
	list := func(l []string) string {
		q := make([]string, 0, 4)
		for _, n := range l[:min(3, len(l))] {
			q = append(q, opdQuoteStep(n))
		}
		if n := len(l) - 3; n > 0 {
			q = append(q, fmt.Sprintf("%d more", n))
		}
		return opdTraceAnd(q)
	}
	if len(onlyA) > 0 {
		s = append(s, "Only the first went through "+list(onlyA)+".")
	}
	if len(onlyB) > 0 {
		s = append(s, "Only the second went through "+list(onlyB)+".")
	}
	if a.Why.Text != b.Why.Text && a.Why.Text != "" && b.Why.Text != "" {
		s = append(s, "They ran for different reasons: "+strings.TrimSuffix(a.Why.Text, ".")+"; and "+strings.TrimSuffix(b.Why.Text, ".")+".")
	}
	if a.Stopped || b.Stopped {
		s = append(s, "One of them was stopped in, so times are not compared.")
	} else if opdTraceSlower(int64(a.DurMs*1000), int64(b.DurMs*1000)) && a.DurMs > 0 && b.DurMs > 0 {
		s = append(s, fmt.Sprintf("They took %s and %s.", opdTraceMs(int64(a.DurMs*1000)), opdTraceMs(int64(b.DurMs*1000))))
	}
	return strings.Join(s, " ")
}
