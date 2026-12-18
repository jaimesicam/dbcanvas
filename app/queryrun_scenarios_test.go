package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Every shipped preset parses (with no field unknown) and validates, apart from its
// servers, which are chosen when it is loaded; and every preset has expectations and
// cleans up after itself.
func TestQRPresetsParseAndValidate(t *testing.T) {
	entries, err := fs.ReadDir(qrPresetFS, "queryrun_scenarios")
	if err != nil || len(entries) < 10 {
		t.Fatalf("presets: %d, %v", len(entries), err)
	}
	for _, e := range entries {
		b, _ := qrPresetFS.ReadFile("queryrun_scenarios/" + e.Name())
		sc, err := qrParseScenario(b)
		if err != nil {
			t.Errorf("%s: %v", e.Name(), err)
			continue
		}
		if p := qrScenarioProblems(sc, false); p.blocking() {
			t.Errorf("%s: %v", e.Name(), p)
		}
		if len(sc.Expect) == 0 || strings.TrimSpace(sc.Note) == "" || len(sc.Engines) == 0 || sc.Creates == "" {
			t.Errorf("%s: a preset needs a note, engines, creates and expectations", e.Name())
		}
		if !strings.Contains(sc.CleanupSQL, "DROP") {
			t.Errorf("%s: no cleanup", e.Name())
		}
		for _, c := range sc.Cards {
			if c.StackID != 0 || c.NodeID != "" {
				t.Errorf("%s: card %s names a server", e.Name(), c.ID)
			}
			if strings.Contains(c.SQL, "/*") {
				t.Errorf("%s: card %s builds its order from comment markers", e.Name(), c.ID)
			}
		}
		if d := qrScenarioDuration(sc.Cards); d <= 0 || d > 3600 {
			t.Errorf("%s: duration %d s", e.Name(), d)
		}
	}
}

func TestQRScenarioUnknownFieldRefused(t *testing.T) {
	if _, err := qrParseScenario([]byte("name: x\ncards:\n  - id: a\n    sql: SELECT 1\n    thread: 4\n")); err == nil {
		t.Fatal("a misspelled field was accepted")
	}
}

func TestQRScenarioStorage(t *testing.T) {
	dir := t.TempDir()
	old := qrScenarioDir
	qrScenarioDir = filepath.Join(dir, "scenarios")
	defer func() { qrScenarioDir = old }()
	qrInstallPresets()
	if _, err := os.Stat(filepath.Join(qrPresetDir(), "mdl-pileup.yaml")); err != nil {
		t.Fatalf("presets not installed: %v", err)
	}
	if err := qrSaveScenario("mdl-pileup", qrScenario{Name: "x"}); err == nil {
		t.Fatal("saving over a preset was accepted")
	}
	sc, preset, err := qrReadScenarioFile("mdl-pileup")
	if err != nil || !preset || len(sc.Cards) != 3 {
		t.Fatalf("read preset: %+v %v %v", sc.Name, preset, err)
	}
	sc.Name = "My MDL"
	if err := qrSaveScenario(qrSlug(sc.Name), sc); err != nil {
		t.Fatal(err)
	}
	list := qrListScenarios()
	var mine *qrScenarioEntry
	for i := range list {
		if list[i].Name == "my-mdl" {
			mine = &list[i]
		}
	}
	if mine == nil || mine.Preset || mine.CardCount != 3 || list[0].Preset != true {
		t.Fatalf("list = %+v", list)
	}
	back, preset, err := qrReadScenarioFile("my-mdl")
	if err != nil || preset || back.Cards[1].Start.Card != "holder" || len(back.Expect) != 3 {
		t.Fatalf("round trip: %+v %v %v", back, preset, err)
	}
	if !qrScenarioNameRe.MatchString(qrSlug("Probe during an online ALTER!")) {
		t.Fatal("slug")
	}
}

func TestQRScenarioDuration(t *testing.T) {
	a := qrTestCard("a")
	a.TimeLimitS = 10
	b := qrTestCard("b")
	b.TimeLimitS = 5
	b.Start = qrStart{Kind: "card", Card: "a", Event: "finishes"}
	c := qrTestCard("c")
	c.TimeLimitS = 3
	c.Start = qrStart{Kind: "delay", DelayMs: 1500}
	if d := qrScenarioDuration([]qrCardSpec{a, b, c}); d != 15 {
		t.Fatalf("duration = %d, want 15", d)
	}
}

// The report renders a run built by hand: its cards, lanes, figures, errors,
// expectations and what was left running.
func TestQRReportRenders(t *testing.T) {
	t0 := time.Now()
	r := newQRRecorder(t0, 1)
	r.started(t0)
	r.done(t0.Add(200*time.Millisecond), 3*time.Millisecond, "ok", "")
	r.done(t0.Add(1200*time.Millisecond), 2*time.Millisecond, "error", qrClassDeadlock)
	r.errorSeen(t0.Add(1200*time.Millisecond), qrClassDeadlock, "1213", "Deadlock found when trying to get lock", "UPDATE t")
	r.sample(t0.Add(1500*time.Millisecond), 1, 0, 0, 0, 0)
	secs := r.seconds(0)
	spec := qrCardSpec{ID: "a", Label: "holder", SQL: "UPDATE t SET v=v+1 | x", Threads: 2, TimeLimitS: 5,
		Start: qrStart{Kind: "delay", DelayMs: 500}, Stop: qrStop{OnError: true}}
	v := qrRunView{V: 2, ID: "r1", Scenario: "Deadlock pair", Status: "done with errors", Phase: "finished",
		Outcome: "done with errors", Start: t0.Format(time.RFC3339Nano), NowMs: 2000,
		Spec: &qrScenario{Name: "Deadlock pair", Note: "Two sessions.", Cards: []qrCardSpec{spec}, CleanupSQL: "DROP DATABASE qr_lab"},
		Cards: []qrCardView{{ID: "a", Label: "holder", Server: "ps-01", SQL: spec.SQL, Status: "done with errors", Threads: 2,
			Totals: qrSumSeconds(secs, 0, -1), Errors: r.errorClasses(), Seconds: secs,
			Left: []qrLeftStmt{{Session: 1, Server: "ps-01", ServerID: 42, SQL: "ALTER TABLE t ADD x INT"}}}},
		Expect: []qrExpectResult{{Line: "run deadlock errors > 0", Seen: 1, Pass: true}, {Line: "holder p95 ms < 1", Seen: 3.1, Pass: false}},
	}
	md := qrReportMarkdown(v, 0, -1)
	for _, want := range []string{"# Deadlock pair", "done with errors", "### holder", "starts 500 ms after the run",
		"stops when the first error", "```sql\nUPDATE t SET v=v+1 | x", "## Timeline", "holder  █x", "| 1 | holder |",
		"deadlock 1213: 1", "| ✓ | run deadlock errors > 0", "| ✗ | holder p95 ms < 1", "## Left running", "id 42", "DROP DATABASE qr_lab"} {
		if !strings.Contains(md, want) {
			t.Errorf("report lacks %q:\n%s", want, md)
		}
	}
	// A range keeps the seconds inside it.
	if rg := qrReportMarkdown(v, 1000, 1999); !strings.Contains(rg, "Range: 1.0 s") || strings.Contains(rg, "| 0 | holder |") {
		t.Errorf("range report:\n%s", rg)
	}
	if p, f := qrExpectSummary(v.Expect); p != 1 || f != 1 {
		t.Fatal("summary")
	}
}
