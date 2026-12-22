package main

// Findings from statements alone.
//
// The metrics can miss what the statements show: a collection scan that ran 120 times is
// a finding even when the documents it examined never pushed the server's own counters
// past a threshold, and a statement that changed plan and became ten times slower is
// invisible to every counter. These read the statements of the window, by shape, and add
// what no metrics finding already names.

import (
	"fmt"
	"math"
	"strings"
)

func mdStatementFindings(ws *mdWorkspace, from, to float64, have []fdFinding) []fdFinding {
	named := map[string]bool{} // node|ns|op already named by a metrics finding
	for _, f := range have {
		if f.Statement != nil {
			named[f.Node+"|"+f.Statement.NS+"|"+f.Statement.Op] = true
		}
	}
	var out []fdFinding
	for _, n := range ws.statements(from, to) {
		if n.Source == "" {
			continue
		}
		src := "its log"
		if n.Source == "profiler" {
			src = "its profiler documents"
		}
		for _, s := range n.Stats.Digest {
			if s.Internal || !msUserNS(s.NS) || s.Ops == 0 {
				continue
			}
			what := msWhat(s.Op, s.NS)
			id := func(rule string) string {
				return fmt.Sprintf("stmt-%s-%s-%x", rule, n.Key, fnv32(s.Key))
			}
			base := func(rule, level, title, detail, action string) fdFinding {
				f := fdFinding{ID: id(rule), Rule: rule, Level: level, Scope: "process", Node: n.Label, Title: title, Detail: detail, Action: action,
					From: math.Max(from, s.FirstTS), To: math.Min(to, math.Max(s.LastTS, s.FirstTS+1)), Confidence: "measured",
					Statement: &fdStatement{Sample: s.Sample, Op: s.Op, NS: s.NS, Shape: s.Shape, Plan: msPlanOf(s), Ops: s.Ops, Millis: s.Millis, MaxMs: s.MaxMs, Docs: s.Docs, Returned: s.Returned, Source: n.Source, Index: s.Index}}
				f.Statement.Sentence = fmt.Sprintf("%s ran %s, %s in all, the longest %s.", what, msTimes(s.Ops), fgMs(float64(s.Millis)), fgMs(float64(s.MaxMs)))
				f.Breach = f.To - f.From
				return f
			}
			// A collection scan the metrics did not call out.
			if s.Collscans > 0 && s.Docs >= 1_000_000 && float64(s.Docs) >= 1000*math.Max(1, float64(s.Returned)) && !named[n.Label+"|"+s.NS+"|"+s.Op] {
				f := base("stmt-scan", "warn",
					fmt.Sprintf("%s scanned the collection %s", what, msTimes(s.Collscans)),
					fmt.Sprintf("From %s: %s documents examined for %s returned, %s in all. The server's own counters did not reach a finding over the same stretch, but the statement is the same mistake at a smaller scale, or one that ran between busier moments.", src, fgNum(float64(s.Docs)), fgNum(float64(s.Returned)), fgMs(float64(s.Millis))),
					"")
				if s.Index != "" {
					f.Action = "An index on " + s.Index + " on " + s.NS + " would let it read only what matches. " + s.IndexNote
				} else {
					f.Action = "Statements of this span shows it whole; explain() says why no index serves it."
				}
				out = append(out, f)
			}
			// A plan that changed and cost several times as much.
			var spans []msPlanSpan
			for _, p := range s.PlanSpans {
				if p.Plan != "EOF" && p.Ops >= 5 {
					spans = append(spans, p)
				}
			}
			if len(spans) >= 2 && s.Ops >= 20 {
				lo, hi := spans[0], spans[0]
				mean := func(p msPlanSpan) float64 { return float64(p.Millis) / float64(p.Ops) }
				for _, p := range spans[1:] {
					if mean(p) < mean(lo) {
						lo = p
					}
					if mean(p) > mean(hi) {
						hi = p
					}
				}
				if mean(hi) >= 3*mean(lo) && mean(hi)-mean(lo) >= 20 {
					f := base("stmt-plan", "warn",
						fmt.Sprintf("%s ran with %d plans, one %s slower", what, len(spans), fmtTimes(mean(hi)/math.Max(mean(lo), 0.001))),
						fmt.Sprintf("From %s: with %s it took %s on average over %d runs; with %s, %s over %d runs. The planner chose between them from the plan cache, which is per process and is cleared by restarts, index changes and data growth.", src, lo.Plan, fgMs(mean(lo)), lo.Ops, hi.Plan, fgMs(mean(hi)), hi.Ops),
						"Statements of this span shows when each plan ran. If the faster plan is always right, an index filter (planCacheSetFilter) or a hint pins it; if it depends on the values, the shape needs an index that suits both.")
					f.From, f.To = math.Max(from, math.Min(lo.First, hi.First)), math.Min(to, math.Max(lo.Last, hi.Last))
					out = append(out, f)
				}
			}
		}
	}
	return out
}

func fmtTimes(x float64) string {
	if x >= 10 {
		return fmt.Sprintf("%.0f times", x)
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", x), ".0") + " times"
}
