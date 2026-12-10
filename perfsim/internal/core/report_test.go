package core

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func fakeRun(name string, ops, p99 float64, errs float64, secs int) *Run {
	r := &Run{RunSummary: RunSummary{ID: name, Name: name, Start: 1000, End: int64(1000 + secs)},
		Target:   TargetInfo{Engine: "mysql", Flavor: "percona", Version: "8.4.13", Topology: "async"},
		Workload: &WorkloadSpec{Model: "closed", Threads: 8, Profile: "oltp", Seed: 7}}
	for i := 0; i < secs; i++ {
		h := NewHist()
		for j := 0; j < 100; j++ {
			us := uint64(p99 * 1000 / 4)
			if j == 99 {
				us = uint64(p99 * 1000)
			}
			h.Record(us)
		}
		r.Points = append(r.Points, Point{T: int64(1000 + i), WQ: ops / 3, RQ: ops * 2 / 3, P99: p99, Errs: errs,
			ErrK: map[string]float64{"deadlock": errs}, Lag: map[string]float64{"r1": float64(i % 5)}})
		r.Hists = append(r.Hists, h.JSON())
	}
	end := int64(1020)
	r.Bands = []Band{{Seq: 1, ID: "hotrow", Label: "Hot rows", Start: 1010, End: &end}}
	r.Impacts = []Impact{{Seq: 1, ID: "hotrow", Label: "Hot rows", Start: 1010, End: &end, PeakP99: p99 * 3, LowOps: ops / 2, Recovered: true, RecoveredAfter: 4}}
	return r
}

func TestCompareRuns(t *testing.T) {
	a := fakeRun("before", 1000, 10, 0, 60)
	b := fakeRun("after", 1500, 5, 1, 60)
	c := CompareRuns(a, b)
	byName := map[string]CompareRow{}
	for _, r := range c.Rows {
		byName[strings.TrimSpace(r.Name)] = r
	}
	if r := byName["Operations"]; r.Better != "b" || r.Change == nil || math.Abs(*r.Change-50) > 0.5 {
		t.Errorf("operations: %+v", r)
	}
	if r := byName["p99"]; r.Better != "b" {
		t.Errorf("p99 should be better in b: %+v a=%v b=%v", r, *r.A, *r.B)
	}
	if r := byName["Errors"]; r.Better != "a" {
		t.Errorf("errors should be better in a: %+v", r)
	}
	if _, ok := byName["deadlock"]; !ok {
		t.Errorf("errors by kind missing")
	}
	if len(c.Impacts) != 1 || c.Impacts[0].A == nil || c.Impacts[0].B == nil {
		t.Errorf("impacts not paired: %+v", c.Impacts)
	}
	if len(c.Notes) != 0 {
		t.Errorf("like for like, but notes: %v", c.Notes)
	}
	// Different workloads and lengths are called out.
	b.Workload = &WorkloadSpec{Model: "open", Rate: 500, Pool: 16, Profile: "ycsb-a"}
	b.Points, b.Hists = b.Points[:20], b.Hists[:20]
	c = CompareRuns(a, b)
	if len(c.Notes) < 2 {
		t.Errorf("notes: %v", c.Notes)
	}
	if _, err := json.Marshal(c); err != nil {
		t.Fatal(err)
	}
}

func TestRunReportHTML(t *testing.T) {
	a := fakeRun("before", 1000, 10, 0, 60)
	a.Scenario = &ScenarioResult{Name: "before", Status: "failed", Why: "recovery < 60s (got never)",
		Expect: []ExpectResult{{Step: 2, Metric: "recovery", Want: "< 60s", Got: math.Inf(1), Unit: "s"}}}
	one, err := RunReportHTML(a, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := string(one)
	for _, want := range []string{"<svg", "Operations per second", "Hot rows", "never", "failed", "a stressor was on"} {
		if !strings.Contains(s, want) {
			t.Errorf("one-run report lacks %q", want)
		}
	}
	if strings.Contains(s, "<script") {
		t.Error("the report must not need scripts")
	}
	two, err := RunReportHTML(a, fakeRun("after <b>", 1500, 5, 1, 60))
	if err != nil {
		t.Fatal(err)
	}
	s = string(two)
	for _, want := range []string{"B against A", "after &lt;b&gt;", "Peak p99 A"} {
		if !strings.Contains(s, want) {
			t.Errorf("comparison lacks %q", want)
		}
	}
}
