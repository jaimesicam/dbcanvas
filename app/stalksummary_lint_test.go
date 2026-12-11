package main

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// The lab corpus (testdata/stalksummary/<case>/<node>.tar.gz, trimmed to the files the page
// reads) with what each capture is known to contain in truth.yaml. Every capture is checked
// against the lint rules and against its truth: a quiet capture
// must raise nothing, and a scenario must raise what it is about at the level stated.
type vsTruth struct {
	Scenario string            `yaml:"scenario"`
	Quiet    bool              `yaml:"quiet"`
	Expect   map[string]string `yaml:"expect"`
	// Allow lists findings that are real in this capture but not what it is about (a busy
	// shared host, the lab's small redo log); anything else raised is a false positive.
	Allow []string `yaml:"allow"`
	// Mode: what the capture anatomy must say it was ("sampled" or "triggered").
	Mode string `yaml:"mode"`
	// Differs: variables this server uses otherwise than the catalogue's class says (another
	// fork), named so that lint S9 does not take them for a wrong class.
	Differs []string `yaml:"differs"`
	// Events: text that must be in the title of an event read from the status file.
	Events []string `yaml:"events"`
	// Unknown: prefixes of status variables this capture has and the catalogue does not
	// (a family named here on purpose; anything else unknown fails lint S8).
	Unknown []string `yaml:"unknown"`
	// Reset: the status counters were reset inside the capture (lint S13).
	Reset bool `yaml:"reset"`
	// Idle: nothing but the capture ran against this server, so every figure "less the
	// capture's own" must come out at zero (lint S12).
	Idle bool `yaml:"idle"`
}

func loadCorpus(t *testing.T) map[string][]string {
	t.Helper()
	dirs, _ := filepath.Glob("testdata/stalksummary/*/truth.yaml")
	if len(dirs) == 0 {
		t.Skip("no pt-stalk corpus")
	}
	out := map[string][]string{}
	for _, tf := range dirs {
		d := filepath.Dir(tf)
		archives, _ := filepath.Glob(filepath.Join(d, "*.tar.gz"))
		out[d] = archives
	}
	return out
}

func findings(m *vsModel) map[string]string {
	f := map[string]string{}
	for k, v := range m.Advisors {
		if v.Level == vsWarn || v.Level == vsCrit {
			f[k] = v.Level
		}
	}
	for _, v := range m.Verdicts {
		if v.Level == vsWarn || v.Level == vsCrit {
			f["verdict:"+v.ID] = v.Level
		}
	}
	return f
}

// vsMedianTaken is a median a rule took: of which series, which metric.
type vsMedianTaken struct {
	s   *vsSeries
	key string
}

func TestStalkCorpusTruth(t *testing.T) {
	// S10 and S11 look at what the rules did: which variables they asked for, of which they
	// took a rate, and of which series they took a median.
	vsStatusTrack = true
	var medians []vsMedianTaken
	vsMedianProbe = func(s *vsSeries, key string) { medians = append(medians, vsMedianTaken{s, key}) }
	defer func() { vsStatusTrack, vsMedianProbe = false, nil }()
	for dir, archives := range loadCorpus(t) {
		var tr vsTruth
		raw, err := os.ReadFile(filepath.Join(dir, "truth.yaml"))
		if err != nil || yaml.Unmarshal(raw, &tr) != nil {
			t.Fatalf("%s: bad truth.yaml", dir)
		}
		for _, a := range archives {
			data, _ := os.ReadFile(a)
			medians = medians[:0]
			m, err := parsePtStalk(data)
			if err != nil {
				t.Errorf("%s: %v", a, err)
				continue
			}
			lintRuleReads(t, filepath.Base(dir)+"/"+filepath.Base(a), m, medians)
			got := findings(m)
			if tr.Mode != "" && (m.Capture == nil || m.Capture.Mode != tr.Mode) {
				t.Errorf("%s: capture mode should be %s", filepath.Base(dir), tr.Mode)
			}
			name := filepath.Base(dir) + "/" + filepath.Base(a)
			// S7: a quiet capture raises nothing.
			if tr.Quiet && len(got) > 0 {
				t.Errorf("S7 %s (%s) is quiet but raised %v", name, tr.Scenario, got)
			}
			for id, lvl := range tr.Expect {
				if got[id] != lvl {
					t.Errorf("%s (%s): want %s=%s, got %q (all: %v)", name, tr.Scenario, id, lvl, got[id], got)
				}
			}
			// Anything raised that the truth does not name is a false positive.
			if !tr.Quiet {
				var extra []string
				for id := range got {
					if _, ok := tr.Expect[id]; !ok && !vsAllowed(tr.Allow, id) {
						extra = append(extra, id+"="+got[id])
					}
				}
				sort.Strings(extra)
				if len(extra) > 0 {
					t.Errorf("%s (%s): raised beyond its truth: %v", name, tr.Scenario, extra)
				}
			}
			// S12: on an idle server, what is left after the capture's own load is nothing.
			if tr.Idle {
				for _, c := range [][2]string{{"qps", "questionsNet"}, {"qps", "selectNet"}, {"handlerReadRndNext", "net"}, {"tmpDiskTables", "net"}, {"connChurn", "connections"}, {"tmpTables", "created"}} {
					s := m.Series[c[0]]
					if s == nil {
						t.Errorf("S12 %s: no %s series", name, c[0])
						continue
					}
					if got, raw := seriesMedian(s, c[1]), seriesMedian(m.Series["qps"], "questions"); got > 2 {
						t.Errorf("S12 %s: %s.%s is %.1f/s on an idle server (%.0f questions/s counted)", name, c[0], c[1], got, raw)
					}
				}
			}
			for _, want := range tr.Events {
				found := false
				for _, e := range m.Events {
					found = found || strings.Contains(e.Title, want)
				}
				if !found {
					t.Errorf("%s (%s): no event %q among %d", name, tr.Scenario, want, len(m.Events))
				}
			}
			// S13: a capture with a reset inside it says so, and takes no rate across it.
			if tr.Reset {
				if m.Capture == nil || len(m.Capture.Resets) == 0 {
					t.Errorf("S13 %s: the reset was not found", name)
				} else {
					at := m.Capture.Resets[0].To
					for _, key := range []string{"qps", "innodbRowOps", "tableCache", "fsyncs", "innodbIO", "networkThroughput", "rowLockWaits",
						"tmpDiskTables", "slowQueries", "abortedConns", "connRefused", "connErrors", "handlerReadRndNext", "writeTrx",
						"connChurn", "readPaths", "tmpTables", "rowsPerChange", "binlogBytes", "storedStmts", "ownLoad"} {
						if s := m.Series[key]; s != nil && vsSeriesAt(s, at) != nil {
							t.Errorf("S13 %s: %s has a point at the reset (%d)", name, key, at)
						}
					}
					if len(m.status.Surprises) > 0 {
						t.Errorf("S13 %s: counters falling at the reset were reported as surprises: %+v", name, m.status.Surprises)
					}
				}
			}
			// On an idle server nothing happened: no events.
			if tr.Idle && len(m.Events) > 0 {
				t.Errorf("%s: events on an idle server: %+v", name, m.Events)
			}
			lintCapture(t, name, m)
			lintStatus(t, name, m.status, tr.Unknown, tr.Differs)
		}
	}
}

// lintCapture applies the lint rules that do not need a truth file.
func lintCapture(t *testing.T, name string, m *vsModel) {
	t.Helper()
	// S2: no two verdicts with the same headline.
	seen := map[string]string{}
	for _, v := range m.Verdicts {
		if v.Headline == "" {
			continue
		}
		if prev, ok := seen[v.Headline]; ok {
			t.Errorf("S2 %s: %s and %s share the headline %q", name, prev, v.ID, v.Headline)
		}
		seen[v.Headline] = v.ID
	}
	// S3: no buffer-pool ratio finding under its activity gate.
	if v, ok := m.Advisors["bufferPoolReads"]; ok && (v.Level == vsWarn || v.Level == vsCrit) {
		if s := m.Series["bufferPool"]; s != nil && seriesMedian(s, "readReqPerSec") < vsActivityReadReqs {
			t.Errorf("S3 %s: miss-ratio finding on %0.f read requests/s", name, seriesMedian(s, "readReqPerSec"))
		}
	}
	// S4: no rule about a role the server does not have.
	if m.Capture != nil {
		if v, ok := m.Advisors["galera"]; ok && (v.Level == vsWarn || v.Level == vsCrit) && m.Capture.Role != "galera" {
			t.Errorf("S4 %s: Galera finding on a %s", name, m.Capture.Role)
		}
		if v, ok := m.Advisors["replicationLag"]; ok && (v.Level == vsWarn || v.Level == vsCrit) && m.Capture.Role != "replica" && m.Replica == nil {
			t.Errorf("S4 %s: replication finding on a %s", name, m.Capture.Role)
		}
	}
	// S5: no negative per-second figure (a rate taken across a restart or a reset).
	for key, s := range m.Series {
		if !strings.HasSuffix(s.Unit, "/s") {
			continue
		}
		for _, p := range s.Points {
			for k, v := range p.V {
				if v < 0 {
					t.Errorf("S5 %s: %s.%s is %.1f at %d", name, key, k, v, p.T)
				}
			}
		}
	}
	// S6: no two pieces of config advice pulling the same variable different ways.
	cfg := map[string]string{}
	for _, c := range m.Config {
		if c.Suggest == "" {
			continue
		}
		if prev, ok := cfg[c.Variable]; ok && prev != c.Suggest {
			t.Errorf("S6 %s: %s advised as both %s and %s", name, c.Variable, prev, c.Suggest)
		}
		cfg[c.Variable] = c.Suggest
	}
	// S1: every finding cites at least one sample, and a timed citation is inside the
	// capture window.
	check := func(id string, v vsVerdict) {
		if v.Level != vsWarn && v.Level != vsCrit {
			return
		}
		if len(v.Cites) == 0 {
			t.Errorf("S1 %s: %s (%s) cites nothing", name, id, v.Headline)
			return
		}
		if v.Confidence == "" {
			t.Errorf("%s: %s has no confidence level", name, id)
		}
		if m.Capture == nil || m.Capture.From == 0 {
			return
		}
		// The window is the status samples'. The collectors that run once when the iteration
		// ends (replica status, InnoDB status) are stamped when they answer, which on a busy
		// server is some seconds after the last status sample (6 s in e2-nopk).
		for _, c := range v.Cites {
			if c.T != 0 && (c.T < m.Capture.From-2 || c.T > m.Capture.To+30) {
				t.Errorf("S1 %s: %s cites %s at %d, outside %d–%d", name, id, c.File, c.T, m.Capture.From, m.Capture.To)
			}
		}
	}
	for k, v := range m.Advisors {
		check(k, v)
	}
	for _, v := range m.Verdicts {
		check("verdict:"+v.ID, v)
	}
}

// vsAvgShown are averages since start-up that a chart shows as they are. Showing is all an
// average may be used for: no rule differences one or judges by one.
var vsAvgShown = map[string]bool{"wsrep_cert_deps_distance": true}

// lintRuleReads is S10 and S11 of the status-variables spec: what the rules read.
func lintRuleReads(t *testing.T, name string, m *vsModel, medians []vsMedianTaken) {
	st := m.status
	if st.N() == 0 {
		return
	}
	noRate := map[string]bool{"level": true, "peak": true, "state": true, "avg": true, "fact": true, "id": true, "time": true, "none": true, "clock": true}
	for v, how := range st.reads {
		c := st.cols[v]
		if c == nil || !c.Known {
			continue
		}
		// S10: no rule reads a variable that is nothing in a global listing, or an average
		// since start-up other than to show it; and no rate is taken of what is not a counter.
		if c.Class == "none" {
			t.Errorf("S10 %s: a rule reads %s, which is class none", name, v)
		}
		if c.Class == "avg" && !vsAvgShown[v] {
			t.Errorf("S10 %s: a rule reads %s, an average since start-up", name, v)
		}
		if how&vsReadRate != 0 && noRate[c.Class] {
			t.Errorf("S10 %s: a rate is taken of %s, which is a %s", name, v, c.Class)
		}
	}
	// S11: no rule takes the median of a counter that should stand still. Its median is 0
	// whatever happened; such a counter is judged by its total, its mean or its seconds.
	seen := map[string]bool{}
	for _, md := range medians {
		v := md.s.src[md.key]
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		if cl := st.Class(v); cl == "event" || cl == "mark" {
			t.Errorf("S11 %s: a rule takes the median of %s (metric %s), which is an %s counter", name, v, md.key, cl)
		}
	}
}

// lintStatus applies the lint of the status-variables spec (section 12) that needs no truth.
func lintStatus(t *testing.T, name string, st *vsStatus, allow, differs []string) {
	if st.N() == 0 {
		return
	}
	// S8: every variable of every corpus capture is in the catalogue, or the truth names it.
	var unk []string
	for _, v := range st.Unknown() {
		named := false
		for _, p := range allow {
			named = named || strings.HasPrefix(v, p)
		}
		if !named {
			unk = append(unk, v)
		}
	}
	if len(unk) > 0 {
		t.Errorf("S8 %s: %d status variables are not in the catalogue: %v", name, len(unk), unk)
	}
	// S9: no catalogued class contradicts the capture.
	// A counter (rate, event, mark, own, peak, pos) that fell with no restart and no reset.
	for _, x := range st.Surprises {
		t.Errorf("S9 %s: %s is a %s but fell from %.0f to %.0f at sample %d", name, x.Var, x.Class, x.From, x.To, x.Sample)
	}
	numeric := map[string]bool{"rate": true, "event": true, "mark": true, "own": true, "level": true, "peak": true, "pos": true, "avg": true, "clock": true}
	still := map[string]bool{"fact": true, "id": true, "none": true}
	for _, v := range st.Names() {
		c := st.Col(v)
		if indexOf(differs, v) >= 0 {
			continue
		}
		// A class that is a number, holding text.
		if numeric[c.Class] && c.IsText() {
			t.Errorf("S9 %s: %s is a %s but holds text (%q)", name, v, c.Class, c.text[0].v)
		}
		// A fact, an identity or an unused variable that moved while the server ran.
		if still[c.Class] && c.num != nil {
			for i := 1; i < st.N(); i++ {
				a, okA := c.at(i - 1)
				b, okB := c.at(i)
				if okA && okB && a != b && !st.Restart(i) {
					t.Errorf("S9 %s: %s is a %s but went from %v to %v at sample %d", name, v, c.Class, a, b, i+1)
					break
				}
			}
		}
		if still[c.Class] && len(c.text) > 1 {
			restarted := false
			for i := 1; i < st.N(); i++ {
				restarted = restarted || st.Restart(i)
			}
			if !restarted {
				t.Errorf("S9 %s: %s is a %s but its text changed (%q to %q)", name, v, c.Class, c.text[0].v, c.text[1].v)
			}
		}
	}
}

func vsAllowed(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
