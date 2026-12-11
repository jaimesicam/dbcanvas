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
	"strings"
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
		// The logs reach as far as they were read: a server's answer at the read instant
		// (observed) is dated then, after the last record, and is inside what they cover.
		last := b.Summary.LastTS
		for _, s := range b.Sources {
			if e := lsCoverEnd(s); e > last {
				last = e
			}
		}
		if f.At > 0 && b.Summary.FirstTS > 0 && (f.At < b.Summary.FirstTS-lsLintSlack || f.At > last+lsLintSlack) {
			add("I12", "%s is dated %s, outside the logs (%s → %s)", f.ID, lsClock(f.At), lsClock(b.Summary.FirstTS), lsClock(last))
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
	lsLintMore(b, add)
	return out
}

// lsLintEngines says which kinds of cluster a finding's id belongs to: a finding about Galera
// in a bundle with no Galera member is reading the wrong rules (I4).
var lsLintEngines = map[string]string{
	"partition": lsFlavourGalera, "quorum": lsFlavourGalera, "sst": lsFlavourGalera, "ist": lsFlavourGalera,
	"desync": lsFlavourGalera, "bootstrap": lsFlavourGalera, "flow-control": lsFlavourGalera,
}

// lsLintBadState are the states a lane draws as Bad: a running server that serves nothing it
// should. Starting, recovering, joining and a requested stop are the ordinary course of
// things and need no incident.
var lsLintBadState = map[string]bool{lsStateOpen: true, lsStateGRError: true, lsStateBlocked: true}

func lsLintMore(b *lsBundle, add func(rule, format string, args ...any)) {
	member := func(s lsSource) bool {
		return s.Engine != pktEngineHost && s.Engine != pktEngineK8sEvents && s.Engine != pktEngineOperator && s.Engine != pktEngineXtrabackup && s.Engine != pktEnginePgBackRest && s.Engine != pktEnginePgBouncer && s.Engine != pktEngineProxySQL
	}
	// I2: one name per server among the logs of a cluster, unless they are the same server's
	// logs from different times.
	flav := map[string]bool{}
	engines := map[string]bool{}
	for _, s := range b.Sources {
		if s.Engine == pktEngineOperator {
			engines[pktEngineOperator] = true
		}
	}
	for i, s := range b.Sources {
		if !member(s) {
			continue
		}
		flav[s.Flavour], engines[s.Engine] = true, true
		for _, o := range b.Sources[:i] {
			if member(o) && o.Engine == s.Engine && lsNode(b, o.Idx) == lsNode(b, s.Idx) && s.FirstTS <= o.LastTS && o.FirstTS <= s.LastTS {
				add("I2", "%s and %s are both named %s over the same time", o.Name, s.Name, lsNode(b, s.Idx))
			}
		}
	}
	srcOf := map[int]lsSource{}
	for _, s := range b.Sources {
		srcOf[s.Idx] = s
	}
	limits := map[string]int{}
	for _, f := range b.Finding {
		fam := lsFindingFamily(f.ID)
		// I3: a comparison between nodes is made where they all have logs.
		if fam == "disagreement" && f.At > 0 {
			covering := 0
			for _, si := range f.Sources {
				if s := srcOf[si]; s.FirstTS-1 <= f.At && f.At <= s.LastTS+1 {
					covering++
				}
			}
			if covering < 2 {
				add("I3", "%s compares nodes at %s, where fewer than two of its logs have records", f.ID, lsClock(f.At))
			}
		}
		// I4: the finding fits the cluster, and its sources are members.
		if want, ok := lsLintEngines[fam]; ok && !flav[want] {
			add("I4", "%s is a %s finding in a bundle with no %s member", f.ID, want, want)
		}
		// (An operator's log speaks for its engine: CNPG's failover is read from it.)
		if strings.HasPrefix(fam, "mongo-") && !engines[pktEngineMongoDB] || strings.HasPrefix(fam, "pg-") && !engines[pktEnginePostgres] && !engines[pktEngineOperator] ||
			strings.HasPrefix(fam, "vk-") && !engines[pktEngineValkey] {
			add("I4", "%s has no log of its engine in the bundle", f.ID)
		}
		// I7: advice that says the cause is before the log is only true when it is.
		if strings.Contains(f.Advice, "before this log begins") && f.At > 0 {
			for _, si := range f.Sources {
				if s := srcOf[si]; s.FirstTS > 0 && f.At-s.FirstTS > 300 {
					add("I7", "%s says its cause is before the log begins, but %s's log began %s earlier", f.ID, lsNode(b, si), lsDur(f.At-s.FirstTS))
					break
				}
			}
		}
		// I11: one note per blind spot.
		if lsFindingKind[fam] == "note" {
			limits[fam]++
			if limits[fam] == 2 {
				add("I11", "the blind-spot note %s appears more than once", fam)
			}
		}
	}
	// I13: what the server answered when read agrees with how its lane ends, or a finding
	// says it does not.
	for _, s := range b.Sources {
		o := s.Observed
		if o == nil || o.Err != "" || o.Pasted {
			continue
		}
		last := ""
		for _, p := range b.Phases {
			if p.Src == s.Idx {
				last = p.State
			}
		}
		if last == "" || lsStateServes(last) || last == "UNKNOWN" {
			continue
		}
		said := false
		for _, f := range b.Finding {
			said = said || strings.HasPrefix(f.ID, "observed")
		}
		if !said {
			add("I13", "%s answered when read, but its lane ends %s and no finding says why", lsNode(b, s.Idx), last)
		}
	}
	// I5: a stretch of a lane where a member served nothing, longer than 5 s and after the
	// cluster's creation, belongs to an incident.
	clo, chi := lsCreationWindow(b)
	incs := lsBuildIncidents(b)
	for _, p := range b.Phases {
		s := srcOf[p.Src]
		if !member(s) || p.Inferred || !lsLintBadState[p.State] || p.To-p.From <= 5 {
			continue
		}
		if clo != 0 && p.From >= clo && p.To <= chi {
			continue
		}
		in := false
		for _, inc := range incs {
			for _, is := range inc.Sources {
				if is == p.Src && p.From <= inc.To+5 && p.To >= inc.From-5 {
					in = true
				}
			}
		}
		if !in {
			add("I5", "%s was %s for %s from %s, and no incident covers it", lsNode(b, p.Src), p.State, lsDur(p.To-p.From), lsClock(p.From))
		}
	}
}

func lsLintFinding(b *lsBundle, id string) *lsFinding {
	for i := range b.Finding {
		if b.Finding[i].ID == id {
			return &b.Finding[i]
		}
	}
	return nil
}
