package main

// logsummary_lint.go — the invariants a reading must keep (plan 4.5, lsLint).
//
// Each is something a reader would take as a contradiction: "no problems" beside a Bad finding,
// a member killed and stopped cleanly at the same moment, a finding that ends before it begins.
// The tests hold every corpus bundle to them; the page shows a violation as "Log Summary's
// reading is inconsistent here", with the rule, so a conflict is never presented as a
// conclusion.

import (
	"fmt"
	"math"
)

type lsLintIssue struct {
	Rule string `json:"rule"` // I1, I6 …
	Text string `json:"text"`
}

// lsLintSlack is how far outside the bundle's window a finding's time may fall: a record's
// stamp rounded, a preamble placed before the first line.
const lsLintSlack = 120

func lsLint(b *lsBundle) []lsLintIssue {
	var out []lsLintIssue
	add := func(rule, format string, args ...any) {
		out = append(out, lsLintIssue{Rule: rule, Text: fmt.Sprintf(format, args...)})
	}
	ids := map[string]bool{}
	worst := ""
	for _, f := range b.Finding {
		// I10: ids are what the page keys on.
		if ids[f.ID] {
			add("I10", "two findings share the id %s", f.ID)
		}
		ids[f.ID] = true
		if f.ID != "healthy" && f.ID != "quiet" && lsSevRank[f.Sev] > lsSevRank[worst] {
			worst = f.Sev
		}
		// I12: a finding does not end before it begins, nor lie outside the logs.
		if f.Until > 0 && f.At > 0 && f.Until < f.At {
			add("I12", "%s ends (%s) before it begins (%s)", f.ID, lsClock(f.Until), lsClock(f.At))
		}
		if f.At > 0 && b.Summary.FirstTS > 0 && (f.At < b.Summary.FirstTS-lsLintSlack || f.At > b.Summary.LastTS+lsLintSlack) {
			add("I12", "%s is dated %s, outside the logs (%s → %s)", f.ID, lsClock(f.At), lsClock(b.Summary.FirstTS), lsClock(b.Summary.LastTS))
		}
	}
	// I1: "no problems" never stands beside a Warning or a Bad finding.
	if (ids["healthy"] || ids["quiet"]) && lsSevRank[worst] >= lsSevRank[lsSevWarn] {
		add("I1", "\"no problems\" stands beside a %s finding", worst)
	}
	// I6: one subject, one reading. A member stopped cleanly and killed or crashed at the
	// same moment is a contradiction.
	clean, broke := lsLintFinding(b, "clean-stop"), []*lsFinding{lsLintFinding(b, "crash"), lsLintFinding(b, "pxcop-probe-restart")}
	if clean != nil {
		for _, o := range broke {
			if o == nil {
				continue
			}
			for _, s := range clean.Sources {
				for _, t := range o.Sources {
					if s == t && math.Abs(clean.At-o.At) < 10 {
						add("I6", "%s is read as both a clean stop and %s at %s", lsNode(b, s), o.ID, lsClock(o.At))
					}
				}
			}
		}
	}
	// I8: a cluster member is never drawn RUNNING on a deduction.
	member := map[int]bool{}
	for _, s := range b.Sources {
		member[s.Idx] = lsFlavourIsMember(s.Flavour)
		// I9: every source is read with a known engine, or says why not.
		if s.Status == "" && s.Engine == "" {
			add("I9", "%s has no engine and no reason", s.Name)
		}
	}
	for _, p := range b.Phases {
		if member[p.Src] && p.State == lsStateUp && p.Inferred {
			add("I8", "%s, a cluster member, is drawn RUNNING from a deduction", lsNode(b, p.Src))
			break
		}
	}
	return out
}

func lsLintFinding(b *lsBundle, id string) *lsFinding {
	for i := range b.Finding {
		if b.Finding[i].ID == id {
			return &b.Finding[i]
		}
	}
	return nil
}
