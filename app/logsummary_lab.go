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
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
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
	// Checks are the truth's expectations against the reading: for each action, the findings
	// it should produce and those that did not appear. They colour the coverage matrix.
	Checks []lsLabCheck `json:"checks,omitempty"`
}

type lsLabCheck struct {
	Do      string   `json:"do"`
	Node    string   `json:"node"`
	Expect  []string `json:"expect,omitempty"`
	Missing []string `json:"missing,omitempty"`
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

// lsTruthFile is a lab case's truth.yaml: what was done, to which node, when and by whom.
type lsTruthFile struct {
	Case    string          `yaml:"case" json:"case"`
	Engine  string          `yaml:"engine" json:"engine"`
	Actions []lsTruthAction `yaml:"actions" json:"actions"`
}

type lsTruthAction struct {
	At     string   `yaml:"at" json:"at"` // RFC 3339, UTC
	Node   string   `yaml:"node" json:"node"`
	Do     string   `yaml:"do" json:"do"`
	Hold   string   `yaml:"hold,omitempty" json:"hold,omitempty"`
	By     string   `yaml:"by" json:"by"`
	Expect []string `yaml:"expect,omitempty" json:"expect,omitempty"`
}

// lsLabCaseFrom reduces a lab case's bundle to what similar-case matching needs: each
// incident's signature, and the actions it is the result of.
func lsLabCaseFrom(name string, tr lsTruthFile, b *lsBundle) lsLabCase {
	c := lsLabCase{Case: name, Title: tr.Case, Engine: tr.Engine}
	for _, s := range b.Sources {
		if s.Engine == tr.Engine && c.Flavour == "" {
			c.Flavour = s.Flavour
		}
	}
	for _, a := range tr.Actions {
		line := fmt.Sprintf("%s %s on %s", a.At, a.Do, a.Node)
		if a.Hold != "" {
			line += " for " + a.Hold
		}
		c.Truth = append(c.Truth, line+": "+a.By)
	}
	for _, a := range tr.Actions {
		ch := lsLabCheck{Do: a.Do, Node: a.Node, Expect: a.Expect}
		for _, want := range a.Expect {
			found := false
			for _, f := range b.Finding {
				found = found || f.ID == want || strings.HasPrefix(f.ID, want+"-")
			}
			if !found {
				ch.Missing = append(ch.Missing, want)
			}
		}
		c.Checks = append(c.Checks, ch)
	}
	for _, in := range lsBuildIncidents(b) {
		li := lsLabIncident{Title: in.Title, Labels: lsIncSignature(in), Findings: in.Findings}
		// The actions this incident is the result of: those within its span, give or
		// take the time a failure takes to be noticed.
		for i, a := range tr.Actions {
			at, err := time.Parse(time.RFC3339, a.At)
			if err != nil {
				continue
			}
			ts := float64(at.Unix())
			if ts >= in.From-90 && ts <= in.To+30 {
				li.Truth = append(li.Truth, c.Truth[i])
			}
		}
		c.Incidents = append(c.Incidents, li)
	}
	return c
}

var (
	lsLabOnce sync.Once
	lsLab     []lsLabCase
	lsLabMu   sync.Mutex
	// lsUserLabDir is where runs that reproduced an incident are kept as lab cases
	// (<data folder>/logsummary/labcases); "" keeps them in memory only.
	lsUserLabDir string
)

// lsLabCases is the shipped library plus the cases saved from runs in this data folder.
func lsLabCases() []lsLabCase {
	lsLabOnce.Do(func() {
		_ = json.Unmarshal(lsLabJSON, &lsLab)
		if lsUserLabDir == "" {
			return
		}
		dirs, _ := os.ReadDir(lsUserLabDir)
		for _, d := range dirs {
			raw, err := os.ReadFile(filepath.Join(lsUserLabDir, d.Name(), "case.json"))
			var c lsLabCase
			if err == nil && json.Unmarshal(raw, &c) == nil && c.Case != "" {
				lsLab = append(lsLab, c)
			}
		}
	})
	lsLabMu.Lock()
	defer lsLabMu.Unlock()
	return append([]lsLabCase(nil), lsLab...)
}

// lsAddLabCase makes a case part of the library from now on.
func lsAddLabCase(c lsLabCase) {
	lsLabCases()
	lsLabMu.Lock()
	defer lsLabMu.Unlock()
	for i := range lsLab {
		if lsLab[i].Case == c.Case {
			lsLab[i] = c
			return
		}
	}
	lsLab = append(lsLab, c)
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
	for _, p := range []string{"replication-stopped", "source-empty", "source-unrecognised", "pgperf", "mysql-redo-pressure"} {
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
			// A server that InnoDB ended after a hang and one that was killed restart with the
			// same records: what they share says nothing about what was done.
			if have[lsLabelHangEnd] != slices.Contains(li.Labels, lsLabelHangEnd) {
				continue
			}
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

// ------------------------------------------------------------------ coverage and provenance

// lsLabTopology names a flavour the way the matrix's rows do.
var lsLabTopology = map[string]string{
	lsFlavourGalera: "PXC (Galera)", "mysql": "MySQL replication", lsFlavourGroupRepl: "Group Replication",
	lsFlavourMongoRS: "MongoDB replica set", lsFlavourPGStream: "PostgreSQL streaming", lsFlavourPatroni: "Patroni",
	lsFlavourValkeyRepl: "Valkey replication / Sentinel", lsFlavourValkeyCluster: "Valkey Cluster",
}

type lsCoverCell struct {
	Topology string   `json:"topology"`
	Do       string   `json:"do"`
	Status   string   `json:"status"` // right | partial | seen
	Cases    []string `json:"cases"`
	Missing  []string `json:"missing,omitempty"`
}

type lsCoverage struct {
	Topologies []string            `json:"topologies"`
	Kinds      []string            `json:"kinds"`
	Cells      []lsCoverCell       `json:"cells"`
	Rules      map[string][]string `json:"rules"` // record kind or finding → the cases that exercise it
	Cases      []lsLabCase         `json:"cases"`
}

// lsLabCoverage is the matrix of section 8 (engine and topology against what was done) and
// each rule's provenance, from the lab cases: shipped and saved from runs alike.
func lsLabCoverage() lsCoverage {
	cases := lsLabCases()
	cov := lsCoverage{Rules: map[string][]string{}, Cases: cases}
	cells := map[[2]string]*lsCoverCell{}
	topo, kinds := map[string]bool{}, map[string]bool{}
	for _, c := range cases {
		t := lsOr(lsLabTopology[c.Flavour], c.Engine+" "+c.Flavour)
		topo[t] = true
		for _, ch := range c.Checks {
			if strings.HasPrefix(ch.Do, "end-") {
				continue
			}
			kinds[ch.Do] = true
			k := [2]string{t, ch.Do}
			cell := cells[k]
			if cell == nil {
				cell = &lsCoverCell{Topology: t, Do: ch.Do, Status: "seen"}
				cells[k] = cell
			}
			if !lsHas(cell.Cases, c.Case) {
				cell.Cases = append(cell.Cases, c.Case)
			}
			switch {
			case len(ch.Expect) > 0 && len(ch.Missing) == 0 && cell.Status != "partial":
				cell.Status = "right"
			case len(ch.Missing) > 0:
				cell.Status = "partial"
				cell.Missing = append(cell.Missing, ch.Missing...)
			}
		}
		for _, in := range c.Incidents {
			for _, l := range in.Labels {
				if !lsHas(cov.Rules[l], c.Case) {
					cov.Rules[l] = append(cov.Rules[l], c.Case)
				}
			}
		}
	}
	for t := range topo {
		cov.Topologies = append(cov.Topologies, t)
	}
	for k := range kinds {
		cov.Kinds = append(cov.Kinds, k)
	}
	sort.Strings(cov.Topologies)
	sort.Strings(cov.Kinds)
	for _, c := range cells {
		cov.Cells = append(cov.Cells, *c)
	}
	sort.Slice(cov.Cells, func(i, j int) bool {
		return cov.Cells[i].Topology+cov.Cells[i].Do < cov.Cells[j].Topology+cov.Cells[j].Do
	})
	return cov
}

func lsHas(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// handleLogLab serves the lab: its cases, the coverage matrix and each rule's provenance.
func (a *App) handleLogLab(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	writeJSON(w, http.StatusOK, lsLabCoverage())
}
