package main

// Query Runner — expectations: checks a scenario carries, read against the finished
// run ("Expected vs seen"). They make a preset check itself and give the CLI its exit
// status.

import (
	"fmt"
	"strings"
)

type qrBound struct {
	Lt      *float64  `json:"lt,omitempty" yaml:"lt,omitempty"`
	Gt      *float64  `json:"gt,omitempty" yaml:"gt,omitempty"`
	Between []float64 `json:"between,omitempty" yaml:"between,omitempty"`
}

// qrExpect is one line of `expect:`. Exactly one measure is set.
type qrExpect struct {
	Card       string      `json:"card,omitempty" yaml:"card,omitempty"` // id or label; empty = every card together
	Executed   *qrBound    `json:"executed,omitempty" yaml:"executed,omitempty"`
	Completed  *qrBound    `json:"completed,omitempty" yaml:"completed,omitempty"`
	Errors     *qrErrBound `json:"errors,omitempty" yaml:"errors,omitempty"`
	WaitedMs   *qrBound    `json:"waitedMs,omitempty" yaml:"waitedMs,omitempty"`
	P50Ms      *qrBound    `json:"p50Ms,omitempty" yaml:"p50Ms,omitempty"`
	P95Ms      *qrBound    `json:"p95Ms,omitempty" yaml:"p95Ms,omitempty"`
	P99Ms      *qrBound    `json:"p99Ms,omitempty" yaml:"p99Ms,omitempty"`
	MaxMs      *qrBound    `json:"maxMs,omitempty" yaml:"maxMs,omitempty"`
	RatePerS   *qrBound    `json:"ratePerS,omitempty" yaml:"ratePerS,omitempty"`
	DurationMs *qrBound    `json:"durationMs,omitempty" yaml:"durationMs,omitempty"`
	Status     string      `json:"status,omitempty" yaml:"status,omitempty"` // the card's (or run's) final status
	Note       string      `json:"note,omitempty" yaml:"note,omitempty"`
}

type qrErrBound struct {
	Class   string    `json:"class,omitempty" yaml:"class,omitempty"`
	Lt      *float64  `json:"lt,omitempty" yaml:"lt,omitempty"`
	Gt      *float64  `json:"gt,omitempty" yaml:"gt,omitempty"`
	Between []float64 `json:"between,omitempty" yaml:"between,omitempty"`
}

type qrExpectResult struct {
	Line string  `json:"line"`
	Card string  `json:"card,omitempty"`
	Seen float64 `json:"seen"`
	Text string  `json:"text,omitempty"` // a status seen
	Pass bool    `json:"pass"`
	Note string  `json:"note,omitempty"`
}

func (b qrBound) check(v float64) bool {
	if b.Lt != nil && !(v < *b.Lt) {
		return false
	}
	if b.Gt != nil && !(v > *b.Gt) {
		return false
	}
	if len(b.Between) == 2 && (v < b.Between[0] || v > b.Between[1]) {
		return false
	}
	return true
}

func (b qrBound) String() string {
	var p []string
	if b.Gt != nil {
		p = append(p, fmt.Sprintf("> %g", *b.Gt))
	}
	if b.Lt != nil {
		p = append(p, fmt.Sprintf("< %g", *b.Lt))
	}
	if len(b.Between) == 2 {
		p = append(p, fmt.Sprintf("between %g and %g", b.Between[0], b.Between[1]))
	}
	return strings.Join(p, " and ")
}

// qrValidateExpect checks an expectation's shape against the scenario's cards.
func qrValidateExpect(ex []qrExpect, cards []qrCardSpec) qrProblems {
	var p qrProblems
	for i, e := range ex {
		field := fmt.Sprintf("expect[%d]", i)
		n := 0
		for _, set := range []bool{e.Executed != nil, e.Completed != nil, e.Errors != nil, e.WaitedMs != nil,
			e.P50Ms != nil, e.P95Ms != nil, e.P99Ms != nil, e.MaxMs != nil, e.RatePerS != nil, e.DurationMs != nil, e.Status != ""} {
			if set {
				n++
			}
		}
		if n != 1 {
			p = append(p, qrProblem{Field: field, Message: "each line checks exactly one measure"})
		}
		if e.Card != "" && qrFindSpec(cards, e.Card) == nil {
			p = append(p, qrProblem{Field: field, Message: fmt.Sprintf("no card %q", e.Card)})
		}
		if e.Errors != nil && e.Errors.Class != "" {
			switch e.Errors.Class {
			case qrClassDeadlock, qrClassLockTimeout, qrClassSerialize, qrClassDuplicate, qrClassConnLost, qrClassSyntax, qrClassOther:
			default:
				p = append(p, qrProblem{Field: field, Message: fmt.Sprintf("unknown error class %q", e.Errors.Class)})
			}
		}
	}
	return p
}

func qrFindSpec(cards []qrCardSpec, ref string) *qrCardSpec {
	for i := range cards {
		if cards[i].ID == ref || strings.EqualFold(qrLabelOf(cards[i]), ref) {
			return &cards[i]
		}
	}
	return nil
}

// checkExpectations reads every expectation against the finished run.
func (run *qrRun) checkExpectations() {
	if len(run.expect) == 0 {
		return
	}
	var out []qrExpectResult
	for _, e := range run.expect {
		var cards []*qrCard
		if e.Card == "" {
			cards = run.cards
		} else if s := qrFindSpec(run.spec, e.Card); s != nil {
			cards = []*qrCard{run.cardByID(s.ID)}
		}
		var tot qrTotals
		var waited, dur float64
		status := ""
		for _, c := range cards {
			if c == nil || c.rec == nil {
				continue
			}
			t := qrSumSeconds(c.rec.seconds(0), 0, -1)
			tot.Started += t.Started
			tot.Completed += t.Completed
			tot.Failed += t.Failed
			tot.Cut += t.Cut
			for k, v := range t.Errors {
				if tot.Errors == nil {
					tot.Errors = map[string]int64{}
				}
				tot.Errors[k] += v
			}
			if t.P50 > tot.P50 {
				tot.P50 = t.P50
			}
			if t.P95 > tot.P95 {
				tot.P95 = t.P95
			}
			if t.P99 > tot.P99 {
				tot.P99 = t.P99
			}
			if t.MaxMs > tot.MaxMs {
				tot.MaxMs = t.MaxMs
			}
			tot.RatePerS += t.RatePerS
			if w := float64(c.waitedMs()); w > waited {
				waited = w
			}
			c.mu.Lock()
			if !c.startedAt.IsZero() && !c.endedAt.IsZero() {
				if d := float64(c.endedAt.Sub(c.startedAt).Milliseconds()); d > dur {
					dur = d
				}
			}
			status = c.status
			c.mu.Unlock()
		}
		if e.Card == "" {
			status = run.outcome
			dur = float64(run.end.Sub(run.start).Milliseconds())
		}
		who := e.Card
		if who == "" {
			who = "run"
		}
		r := qrExpectResult{Card: e.Card, Note: e.Note}
		measure := func(name string, b *qrBound, v float64) {
			r.Line = fmt.Sprintf("%s %s %s", who, name, b.String())
			r.Seen, r.Pass = round2(v), b.check(v)
		}
		switch {
		case e.Executed != nil:
			measure("executed", e.Executed, float64(tot.Completed+tot.Failed+tot.Cut))
		case e.Completed != nil:
			measure("completed", e.Completed, float64(tot.Completed))
		case e.WaitedMs != nil:
			measure("waited ms", e.WaitedMs, waited)
		case e.P50Ms != nil:
			measure("p50 ms", e.P50Ms, tot.P50)
		case e.P95Ms != nil:
			measure("p95 ms", e.P95Ms, tot.P95)
		case e.P99Ms != nil:
			measure("p99 ms", e.P99Ms, tot.P99)
		case e.MaxMs != nil:
			measure("max ms", e.MaxMs, tot.MaxMs)
		case e.RatePerS != nil:
			measure("rate /s", e.RatePerS, tot.RatePerS)
		case e.DurationMs != nil:
			measure("duration ms", e.DurationMs, dur)
		case e.Errors != nil:
			var n int64
			if e.Errors.Class == "" {
				n = tot.Failed
			} else {
				n = tot.Errors[e.Errors.Class]
			}
			b := qrBound{Lt: e.Errors.Lt, Gt: e.Errors.Gt, Between: e.Errors.Between}
			name := "errors"
			if e.Errors.Class != "" {
				name = e.Errors.Class + " errors"
			}
			measure(name, &b, float64(n))
		case e.Status != "":
			r.Line = fmt.Sprintf("%s ends %s", who, e.Status)
			r.Text, r.Pass = status, status == e.Status
		}
		out = append(out, r)
	}
	run.mu.Lock()
	run.checks = out
	run.mu.Unlock()
}

// waitedMs is how long the card's sessions waited for anything — to start, at its
// gate, or on the server inside a statement — as the longest single wait: the
// longest segment that was not plain running, or the longest statement.
func (c *qrCard) waitedMs() int64 {
	if c.rec == nil {
		return 0
	}
	var best int64
	for _, l := range c.rec.segments(0) {
		for _, s := range l {
			if s.State == "waiting" || s.State == "gated" {
				if s.End-s.Start > best {
					best = s.End - s.Start
				}
			}
		}
	}
	for _, l := range c.rec.statements(0, 0, "") {
		if l.Part == "body" && l.End-l.Start > best {
			best = l.End - l.Start
		}
	}
	return best
}
