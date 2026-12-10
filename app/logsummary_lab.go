package main

// logsummary_lab.go — the lab cases, and "this looks like a case we know".
//
// A lab case is a fixture captured on a DBCanvas stack where the incident was caused on
// purpose, with a truth.yaml saying what was done, to which node, when and by whom. Its
// incidents are reduced to signatures (the kinds of record each one is made of) and shipped
// in logsummary_lab.json, built by TestLogSummaryLabLibrary from the fixtures. An incident in
// any bundle, uploaded or collected, is matched against them: the case whose records it
// shares most is shown with its truth, so a reader sees what the same lines meant when the
// cause was known.

import (
	_ "embed"
	"encoding/json"
	"sort"
	"sync"
)

//go:embed logsummary_lab.json
var lsLabJSON []byte

type lsLabIncident struct {
	Title    string   `json:"title"`
	Truth    []string `json:"truth,omitempty"` // the case's actions that fall in this incident
	Labels   []string `json:"labels"`
	Findings []string `json:"findings"`
}

type lsLabCase struct {
	Case      string          `json:"case"`  // fixture name
	Title     string          `json:"title"` // what the stack was
	Engine    string          `json:"engine"`
	Flavour   string          `json:"flavour"`
	Truth     []string        `json:"truth"` // what was done, one line per action
	Incidents []lsLabIncident `json:"incidents"`
}

type lsSimilar struct {
	Case    string   `json:"case"`
	Title   string   `json:"title"`
	Matched string   `json:"matched"` // the lab incident it matched
	Truth   []string `json:"truth"`
	Score   float64  `json:"score"`
	Shared  int      `json:"shared"`
	Total   int      `json:"total"`
	Missing []string `json:"missing,omitempty"` // records the lab case had that this incident lacks
}

var (
	lsLabOnce sync.Once
	lsLab     []lsLabCase
)

func lsLabCases() []lsLabCase {
	lsLabOnce.Do(func() { _ = json.Unmarshal(lsLabJSON, &lsLab) })
	return lsLab
}

// lsIncSignature is the set of record kinds an incident is made of.
func lsIncSignature(inc lsIncident) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range inc.Steps {
		if !seen[s.Label] {
			seen[s.Label] = true
			out = append(out, s.Label)
		}
	}
	for _, f := range inc.Findings {
		k := "finding:" + lsFindingFamily(f)
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// lsFindingFamily strips a finding id of its node and its counter: replication-stopped-ps-repl-2
// and replication-stopped-db3 are the same kind of finding.
func lsFindingFamily(id string) string {
	for _, p := range []string{"replication-stopped", "source-empty", "source-unrecognised", "pgperf"} {
		if len(id) >= len(p) && id[:len(p)] == p {
			return p
		}
	}
	return id
}

// lsFindSimilar ranks the lab incidents by how many record kinds they share with this one
// (Jaccard over the signatures), same engine only, and keeps the best two worth showing.
func lsFindSimilar(engine string, inc lsIncident, skipCase string) []lsSimilar {
	sig := lsIncSignature(inc)
	have := map[string]bool{}
	for _, l := range sig {
		have[l] = true
	}
	var out []lsSimilar
	for _, c := range lsLabCases() {
		if c.Engine != engine || c.Case == skipCase {
			continue
		}
		best := lsSimilar{}
		for _, li := range c.Incidents {
			shared := 0
			union := map[string]bool{}
			var missing []string
			for _, l := range sig {
				union[l] = true
			}
			for _, l := range li.Labels {
				union[l] = true
				if have[l] {
					shared++
				} else if len(l) < 9 || l[:8] != "finding:" {
					missing = append(missing, l)
				}
			}
			score := float64(shared) / float64(len(union))
			if score > best.Score {
				truth := li.Truth
				if len(truth) == 0 {
					truth = c.Truth
				}
				best = lsSimilar{Case: c.Case, Title: c.Title, Matched: li.Title, Truth: truth,
					Score: score, Shared: shared, Total: len(li.Labels), Missing: missing}
			}
		}
		if best.Score >= 0.35 {
			out = append(out, best)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	if len(out) > 2 {
		out = out[:2]
	}
	return out
}
