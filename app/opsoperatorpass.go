package main

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// opsoperatorpass.go: the passes a log shows. A pass is one reconcileID. An operator writes a line only
// when a pass has something to say, so what is counted here are the passes that spoke, and a silence is
// not a stop.

type opsPassSeries struct {
	Controller string          `json:"controller"`
	Obj        *opsRef         `json:"obj,omitempty"`
	Cluster    string          `json:"cluster,omitempty"`
	Passes     int             `json:"passes"`
	Failed     int             `json:"failed"`          // ended in an error
	Erred      int             `json:"erred,omitempty"` // wrote an error and are not known to have ended in one
	First      int64           `json:"first,omitempty"`
	Last       int64           `json:"last,omitempty"`
	LastGood   int64           `json:"lastGood,omitempty"` // the last pass with no error in it
	Every      string          `json:"every,omitempty"`    // how often it is reconciled, in words
	Bars       []int           `json:"bars"`
	BadBars    []int           `json:"badBars"`
	Streaks    []opsPassStreak `json:"streaks,omitempty"` // the same error, pass after pass; newest first
	Gaps       []opsPassGap    `json:"gaps,omitempty"`
	Tone       string          `json:"tone"`
	Text       string          `json:"text"`
	Cite       *opsCite        `json:"cite,omitempty"`
}

type opsPassStreak struct {
	Group   string `json:"group,omitempty"` // the message, among the groups
	Message string `json:"message"`
	Count   int    `json:"count"`
	Since   int64  `json:"since"`
	Last    int64  `json:"last"`
	Backoff string `json:"backoff,omitempty"`
	Pace    string `json:"pace,omitempty"` // fixed | growing
	Now     bool   `json:"now"`            // still so when the capture was taken
	Text    string `json:"text"`
}

type opsPassGap struct {
	From int64  `json:"from"`
	To   int64  `json:"to"`
	Text string `json:"text"`
}

// ---------------------------------------------------------------- how something comes back

type opsPace struct {
	Kind string // fixed | growing | "" (neither, or too few)
	Gap  int64  // ms, the last interval
	Say  string
}

// opsPaceOf reads the intervals between the times something happened, the last run of them: "every 15 s"
// when they are alike, "with a growing delay, 82 s now" when each is about twice the one before, as a
// controller waits after an error. Fewer than four times say nothing.
func opsPaceOf(times []int64) (p opsPace) {
	var gaps []int64
	for i := 1; i < len(times); i++ {
		if d := times[i] - times[i-1]; d > 0 {
			gaps = append(gaps, d)
		}
	}
	// A wait that falls back to a short one began again: only what came after it counts.
	for i := len(gaps) - 1; i > 0; i-- {
		if gaps[i-1] > 2000 && gaps[i] < gaps[i-1]/4 {
			gaps = gaps[i:]
			break
		}
	}
	if len(gaps) < 3 {
		return p
	}
	p.Gap = gaps[len(gaps)-1]
	last := gaps[max(0, len(gaps)-12):]
	grew := 0
	for i := 1; i < len(last); i++ {
		if r := float64(last[i]) / float64(last[i-1]); r >= 1.4 && r <= 3.2 {
			grew++
		}
	}
	if grew >= 2 && float64(grew) >= 0.6*float64(len(last)-1) && last[len(last)-1] >= 4*last[0] {
		p.Kind, p.Say = "growing", p.grown("now")
		return p
	}
	last = gaps[max(0, len(gaps)-8):]
	sorted := append([]int64{}, last...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	mid := sorted[len(sorted)/2]
	room := max(mid/5, min(500, mid/2))
	near := 0
	for _, g := range last {
		if g >= mid-room && g <= mid+room {
			near++
		}
	}
	if float64(near) >= 0.8*float64(len(last)) {
		p.Kind, p.Gap, p.Say = "fixed", mid, "every "+opsLasts(mid)
	}
	return p
}

func (p opsPace) grown(when string) string {
	return "with a growing delay, " + opsLasts(p.Gap) + " " + when
}

// say is Say, or how it was when it stopped before the capture.
func (p opsPace) say(ongoing bool) string {
	if p.Kind == "growing" && !ongoing {
		return p.grown("at the end")
	}
	return p.Say
}

// opsLasts is a length of time in words: 240 ms, 15 s, 4 min 10 s, 2 h 5 min, 3 days.
func opsLasts(ms int64) string {
	two := func(a int64, an string, b int64, bn string) string {
		s := fmt.Sprintf("%d %s", a, an)
		if b > 0 {
			s += fmt.Sprintf(" %d %s", b, bn)
		}
		return s
	}
	switch s := int64(math.Round(float64(ms) / 1000)); {
	case ms < 950:
		return fmt.Sprintf("%d ms", ms)
	case ms < 9950:
		return strings.TrimSuffix(strconv.FormatFloat(float64(ms)/1000, 'f', 1, 64), ".0") + " s"
	case s < 90:
		return fmt.Sprintf("%d s", s)
	case s < 90*60:
		if s >= 600 {
			return fmt.Sprintf("%d min", (s+30)/60)
		}
		return two(s/60, "min", s%60, "s")
	case s < 48*3600:
		return two(s/3600, "h", s%3600/60, "min")
	default:
		return fmt.Sprintf("%d days", (s+43200)/86400)
	}
}

// opsOpClock is a moment in a sentence: "13:14 UTC", with the date when it is not near's.
func opsOpClock(ms int64, near time.Time) string {
	t := time.UnixMilli(ms).UTC()
	if n := near.UTC(); n.Year() != t.Year() {
		return t.Format("2 Jan 2006 15:04 UTC")
	} else if n.YearDay() != t.YearDay() {
		return t.Format("2 Jan 15:04 UTC")
	}
	return t.Format("15:04 UTC")
}

// ---------------------------------------------------------------- passes

type opsOpPass struct {
	from, to int64
	err      string // the key of its last error
	errLine  *opsOpLine
	ended    bool // controller-runtime said it ended in one
}

func opsOpPasses(c *opsCase, op *opsOperatorOne, lines []*opsOpLine) {
	type series struct {
		opsPassSeries
		byID  map[string]*opsOpPass
		order []*opsOpPass
		last  *opsOpLine
	}
	all := map[string]*series{}
	var order []*series
	for _, l := range lines {
		if l.ReconcileID == "" || l.obj == nil {
			continue
		}
		key := l.Controller + "|" + opsOpRefKey(l.obj)
		s := all[key]
		if s == nil {
			s = &series{opsPassSeries: opsPassSeries{Controller: l.Controller, Obj: l.obj, Cluster: c.ClusterOf(l.obj), Bars: make([]int, opsOpBars), BadBars: make([]int, opsOpBars)}, byID: map[string]*opsOpPass{}}
			all[key], order = s, append(order, s)
		}
		p := s.byID[l.ReconcileID]
		if p == nil {
			p = &opsOpPass{from: l.when}
			s.byID[l.ReconcileID] = p
			s.order = append(s.order, p)
		}
		p.to, s.last = l.when, l
		if l.Level == k8sLevelError {
			k, _ := opsOpKey(l)
			// The controller's own line repeats the error; the one before it says where it was.
			if strings.HasPrefix(l.Msg, "Reconciler error") {
				p.ended = true
			}
			p.err, p.errLine = k, l
		}
	}
	end := int64(0)
	if len(lines) > 0 {
		end = lines[len(lines)-1].when
	}
	bar := func(t int64) int {
		if op.To <= op.From {
			return 0
		}
		return min(opsOpBars-1, max(0, int((t-op.From)*opsOpBars/(op.To-op.From))))
	}
	for _, s := range order {
		s.Passes = len(s.order)
		s.First, s.Last = s.order[0].from, s.order[len(s.order)-1].from
		var starts []int64
		for _, p := range s.order {
			starts = append(starts, p.from)
			s.Bars[bar(p.from)]++
			switch {
			case p.ended:
				s.Failed++
				s.BadBars[bar(p.from)]++
			case p.err != "":
				s.Erred++
				s.BadBars[bar(p.from)]++
			}
		}
		for _, p := range opsOpDone(s.order, end) {
			if p.err == "" {
				s.LastGood = max(s.LastGood, p.to)
			}
		}
		s.Every = opsOpOften(starts)
		s.Gaps = opsOpGaps(starts, c.At)
		done := opsOpDone(s.order, end)
		// One error after another, with no other pass between them that spoke.
		for i := 0; i < len(done); {
			j := i
			for j < len(done) && done[i].err != "" && done[j].err == done[i].err {
				j++
			}
			if j-i >= 3 {
				s.Streaks = append(s.Streaks, opsOpStreak(c, op, s.Obj, done[i:j], j < len(done)))
			}
			i = max(j, i+1)
		}
		sort.SliceStable(s.Streaks, func(i, j int) bool { return s.Streaks[i].Last > s.Streaks[j].Last })
		if len(s.Streaks) > 6 {
			s.Streaks = s.Streaks[:6]
		}
		bad := s.Failed + s.Erred
		s.Tone, s.Text = "good", "None of its "+strconv.Itoa(s.Passes)+" passes in the log had an error."
		if s.Passes == 1 {
			s.Text = "Its one pass in the log had no error."
		}
		if bad > 0 {
			s.Tone, s.Text = "warn", fmt.Sprintf("%d of %d passes in the log had an error", bad, s.Passes)
			switch {
			case s.Failed == bad:
				s.Text = fmt.Sprintf("%d of %d passes in the log ended in an error", bad, s.Passes)
			case s.Failed > 0:
				s.Text += fmt.Sprintf(", %d of them ended in it", s.Failed)
			}
			if done[len(done)-1].err == "" {
				s.Text += "; the last one had none"
				s.Tone = "good"
			}
			s.Text += "."
			if len(s.Streaks) > 0 && s.Streaks[0].Now {
				s.Tone, s.Text = "bad", s.Streaks[0].Text
			}
		}
		if s.last != nil {
			ct := op.cite(s.last, s.last.ReconcileID, "The last pass of "+s.Obj.Name+" in the log.")
			s.Cite = &ct
		}
	}
	tones := map[string]int{"bad": 0, "warn": 1, "good": 2}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := order[i], order[j]
		if tones[a.Tone] != tones[b.Tone] {
			return tones[a.Tone] < tones[b.Tone]
		}
		return a.Passes > b.Passes
	})
	for _, s := range order[:min(len(order), 200)] {
		op.Passes = append(op.Passes, s.opsPassSeries)
	}
	switch {
	case len(lines) == 0:
	case len(order) == 0:
		op.PassNote = "The lines of this log carry no pass (reconcileID), so passes cannot be told apart. The messages above still show what comes back, and how often."
	default:
		op.PassNote = "A pass that finds nothing to do usually writes no line. These are the passes that wrote one; a silence is not a stop."
		if len(op.unread) > 0 {
			op.PassNote += " The middle of this large log was not read, so what stands there is not counted."
		}
	}
	op.Failing, op.Waiting = opsOpFailing(op.Passes), opsOpWaiting(c, op.Groups)
}

// opsOpDone leaves out a last pass that the end of the log cut off: the ones before it failed, and it has
// not run for as long as they did before they said so.
func opsOpDone(l []*opsOpPass, end int64) []*opsOpPass {
	n := len(l)
	if n < 2 || l[n-1].err != "" || l[n-2].err == "" {
		return l
	}
	took := int64(0)
	for _, p := range l[:n-1] {
		if p.err == l[n-2].err {
			took = max(took, p.errLine.when-p.from)
		}
	}
	if end-l[n-1].from <= took+took/2+1000 {
		return l[:n-1]
	}
	return l
}

func opsOpStreak(c *opsCase, op *opsOperatorOne, obj *opsRef, l []*opsOpPass, more bool) opsPassStreak {
	times := make([]int64, len(l))
	for i, p := range l {
		times[i] = p.errLine.when
	}
	key, msg := opsOpKey(l[len(l)-1].errLine)
	s := opsPassStreak{Group: opsOpHash(op.ID + "|" + key + "|" + opsOpRefKey(obj)), Message: opdwCut(msg, 400), Count: len(l), Since: times[0], Last: times[len(times)-1]}
	p := opsPaceOf(times)
	s.Pace = p.Kind
	gap := p.Gap
	if gap == 0 {
		gap = times[len(times)-1] - times[len(times)-2]
	}
	// After a growing delay the next one is due after twice the last.
	s.Now = !more && op.To > 0 && s.Last+max(3*gap, 30000) >= op.To
	s.Backoff = p.say(s.Now)
	how := ""
	if s.Backoff != "" {
		how = ", " + s.Backoff
	}
	since := opsOpClock(s.Since, c.At)
	if s.Now {
		s.Text = fmt.Sprintf("The operator has failed the same pass for %s since %s%s.", obj.Name, since, how)
		return s
	}
	if until := opsOpClock(s.Last, c.At); until != since {
		s.Text = fmt.Sprintf("The same pass for %s failed %d times from %s to %s%s.", obj.Name, s.Count, since, until, how)
	} else {
		s.Text = fmt.Sprintf("The same pass for %s failed %d times at %s%s.", obj.Name, s.Count, since, how)
	}
	if more {
		s.Text += " A later pass got past it."
	} else {
		s.Text += " It does not come back after that; a pass that goes well may write nothing."
	}
	return s
}

var opsOpWaits = regexp.MustCompile(`(?i)\b(?:wait|waiting|waits|can't|cannot|can not|not ready|no pod is ready)\b`)

// opsOpWaiting: an operator that waits says so as information, pass after pass, and never fails.
func opsOpWaiting(c *opsCase, groups []opsMsgGroup) (out []string) {
	seen := map[string]bool{}
	for _, g := range groups {
		if !g.Ongoing || g.Level == k8sLevelError || g.Obj == nil || seen[g.Obj.Name] || !opsOpWaits.MatchString(g.Message) || g.Last-g.Since < 60000 {
			continue
		}
		seen[g.Obj.Name] = true
		msg := strings.TrimRight(strings.ReplaceAll(g.Message, "<name>", g.Obj.Name), ". ")
		who := g.Obj.Name
		if !k8sIsDatabaseKind(g.Obj.Kind) {
			who = g.Obj.Kind + " " + who
		}
		out = append(out, fmt.Sprintf("For %s it has said since %s, %s: \u201c%s\u201d.", who, opsOpClock(g.Since, c.At), g.Backoff, opdwCut(msg, 160)))
		if len(out) == 3 {
			break
		}
	}
	return out
}

func opsOpFailing(l []opsPassSeries) string {
	for _, s := range l {
		if len(s.Streaks) > 0 && s.Streaks[0].Now {
			return s.Streaks[0].Text
		}
	}
	return ""
}

// opsOpOften says how often an object's passes come: at a pace when they have one, else on average.
func opsOpOften(starts []int64) string {
	if len(starts) < 3 {
		return ""
	}
	span := starts[len(starts)-1] - starts[0]
	if span <= 0 {
		return ""
	}
	gaps := make([]int64, 0, len(starts))
	for i := 1; i < len(starts); i++ {
		gaps = append(gaps, starts[i]-starts[i-1])
	}
	sort.Slice(gaps, func(i, j int) bool { return gaps[i] < gaps[j] })
	if mid, near := gaps[len(gaps)/2], 0; mid >= 1000 && len(gaps) >= 4 {
		for _, g := range gaps {
			if g >= mid*3/4 && g <= mid*5/4 {
				near++
			}
		}
		if near*10 >= len(gaps)*7 {
			return "every " + opsLasts(mid)
		}
	}
	return "one in " + opsLasts(span/int64(len(starts)-1)) + " on average"
}

// opsOpGaps are the silences of an object that is otherwise reconciled at a steady pace.
func opsOpGaps(starts []int64, near time.Time) (out []opsPassGap) {
	if len(starts) < 10 {
		return nil
	}
	gaps := make([]int64, 0, len(starts))
	for i := 1; i < len(starts); i++ {
		gaps = append(gaps, starts[i]-starts[i-1])
	}
	s := append([]int64{}, gaps...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	usual := s[len(s)*3/4]
	for i, g := range gaps {
		if g > max(8*usual, 120000) {
			out = append(out, opsPassGap{From: starts[i], To: starts[i+1], Text: fmt.Sprintf("No pass wrote a line for %s, from %s to %s.", opsLasts(g), opsOpClock(starts[i], near), opsOpClock(starts[i+1], near))})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].To-out[i].From > out[j].To-out[j].From })
	return out[:min(len(out), 5)]
}
