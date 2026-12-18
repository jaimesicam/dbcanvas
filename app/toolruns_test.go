package main

import (
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func TestToolRunsKeptAcrossReopen(t *testing.T) {
	path := t.TempDir() + "/runs.db"
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		d := benchRunDTO{ID: fmt.Sprintf("r%d", i), Status: "done", TPS: float64(100 + i), StackID: 7,
			Start: base.Add(time.Duration(i) * time.Minute).Format(time.RFC3339), Saved: true,
			Series: []benchPoint{{T: 1, TPS: 99}}}
		if err := s.SaveToolRun("bench", d.ID, 7, base.Add(time.Duration(i)*time.Minute), d); err != nil {
			t.Fatal(err)
		}
	}
	// Saving the same id again replaces it rather than adding a row.
	if err := s.SaveToolRun("bench", "r1", 7, base.Add(time.Minute), benchRunDTO{ID: "r1", TPS: 555, Start: base.Add(time.Minute).Format(time.RFC3339)}); err != nil {
		t.Fatal(err)
	}
	s.SaveToolRun("queryrun", "q1", 7, base, qrRunView{ID: "q1"})
	s.db.Close()

	s, err = OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.db.Close()
	stored, err := s.ToolRuns("bench")
	if err != nil || len(stored) != 3 {
		t.Fatalf("bench runs after reopen = %d, %v; want 3", len(stored), err)
	}
	a := &App{store: s}
	h := a.benchHistory()
	if len(h) != 3 || h[0].ID != "r2" || h[2].ID != "r0" {
		t.Fatalf("history order = %+v", h)
	}
	if h[1].TPS != 555 {
		t.Fatalf("replaced run kept its old figures: %v", h[1].TPS)
	}
	if len(h[0].Series) != 1 || !h[0].Saved || h[0].StackID != 7 {
		t.Fatalf("saved run lost its series or stack: %+v", h[0])
	}
	if q, _ := s.ToolRuns("queryrun"); len(q) != 1 {
		t.Fatalf("query runs = %d, want 1", len(q))
	}
	if err := s.DeleteToolRun("bench", "r0"); err != nil {
		t.Fatal(err)
	}
	if b, _ := s.ToolRuns("bench"); len(b) != 2 {
		t.Fatalf("after delete = %d, want 2", len(b))
	}
}

func TestToolRunsTrimmed(t *testing.T) {
	s, err := OpenStore(t.TempDir() + "/runs.db")
	if err != nil {
		t.Fatal(err)
	}
	defer s.db.Close()
	base := time.Now()
	for i := 0; i < toolRunsKept+5; i++ {
		id := fmt.Sprintf("r%03d", i)
		s.SaveToolRun("bench", id, 1, base.Add(time.Duration(i)*time.Second), benchRunDTO{ID: id})
	}
	got, _ := s.ToolRuns("bench")
	if len(got) != toolRunsKept {
		t.Fatalf("kept %d, want %d", len(got), toolRunsKept)
	}
}

func TestMergeRunsMemoryWins(t *testing.T) {
	live := []benchRunDTO{{ID: "a", Status: "running", Start: "2026-11-02T10:00:00Z"}}
	stored := []any{benchRunDTO{ID: "a", Status: "done", Start: "2026-11-02T10:00:00Z"}, benchRunDTO{ID: "b", Start: "2026-11-03T10:00:00+08:00"}}
	raw := marshalAll(t, stored)
	out := mergeRuns(live, func(r benchRunDTO) string { return r.ID }, func(r benchRunDTO) string { return r.Start }, raw)
	if len(out) != 2 || out[0].ID != "b" || out[1].Status != "running" {
		t.Fatalf("merge = %+v", out)
	}
}

func TestThinSeries(t *testing.T) {
	var s []benchPoint
	for i := 1; i <= 900; i++ {
		s = append(s, benchPoint{T: float64(i), TPS: 10, QPS: 20})
	}
	th := thinSeries(s, benchSeriesMax)
	if len(th) != benchSeriesMax || th[0].TPS != 10 || th[len(th)-1].T != 900 {
		t.Fatalf("thin = %d points, first %+v, last %+v", len(th), th[0], th[len(th)-1])
	}
	if len(thinSeries(s[:5], benchSeriesMax)) != 5 {
		t.Fatal("a short series should be kept whole")
	}
}

func TestSampleSeries(t *testing.T) {
	run := &benchRun{stmts: map[string]*latAcc{}}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { defer close(done); run.sampleSeries(stop, 20*time.Millisecond) }()
	for i := 0; i < 10; i++ {
		atomic.AddInt64(&run.txns, 5)
		time.Sleep(10 * time.Millisecond)
	}
	close(stop)
	<-done
	if len(run.series) < 2 {
		t.Fatalf("series has %d points", len(run.series))
	}
	var sum float64
	for _, p := range run.series {
		sum += p.TPS
	}
	if sum <= 0 {
		t.Fatalf("no throughput sampled: %+v", run.series)
	}
}

func marshalAll(t *testing.T, vs []any) []json.RawMessage {
	t.Helper()
	var out []json.RawMessage
	for _, v := range vs {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, b)
	}
	return out
}
