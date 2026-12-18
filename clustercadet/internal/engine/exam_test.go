package engine

import (
	"strings"
	"testing"
	"time"
)

// examSync answers every pending action until nothing is pending; failLab fails that lab's check.
func examSync(t *testing.T, e *Engine, failLab string) {
	t.Helper()
	for i := 0; i < 10; i++ {
		resp := syncDo(e, func(a Action) Result {
			if a.Op == "check" && a.Lab == failLab {
				return Result{ID: a.ID, Op: a.Op, Done: true, OK: false, Checks: []CheckResult{{Name: "c", OK: false, Detail: "no"}}}
			}
			return okLab(a)
		})
		if len(resp.Actions) == 0 && len(e.pending) == 0 {
			return
		}
	}
}

func TestMockExamRunsTasksInTurn(t *testing.T) {
	e, c := newTestEngine(t)
	if _, err := e.Act(Move{Do: "exam-start", Kind: "huge"}); err == nil {
		t.Fatal("an unknown size should be refused")
	}
	if _, err := e.Act(Move{Do: "exam-start", Kind: "short"}); err != nil {
		t.Fatal(err)
	}
	x := e.exam
	// Two labs per area exist, so a short exam gets four distinct tasks, two per area.
	if len(x.Tasks) != 4 || x.PassMark != ExamPassMark || x.Limit != 4*60*3/2 {
		t.Fatalf("tasks %d, pass %d, limit %d", len(x.Tasks), x.PassMark, x.Limit)
	}
	areas := map[string]int{}
	for _, tk := range x.Tasks {
		areas[tk.Area]++
	}
	if areas["a1"] != 2 || areas["a2"] != 2 {
		t.Fatalf("areas %v", areas)
	}
	if _, err := e.Act(Move{Do: "lab-start", Skill: "base/one", Level: "basic", Kind: "review"}); err == nil {
		t.Fatal("no other lab may start during an exam")
	}
	failLab := x.Tasks[1].Lab
	for i := 0; i < len(x.Tasks); i++ {
		examSync(t, e, failLab)
		if e.lab == nil || e.lab.Kind != "exam" || e.lab.State != "ready" {
			t.Fatalf("task %d: lab %+v", i, e.lab)
		}
		// Passive checks never run in an exam, and the learner cannot check either.
		c.t = c.t.Add(30 * time.Second)
		e.viewer = c.t
		e.Tick()
		if e.lab.Checking {
			t.Fatal("the exam must not check on its own")
		}
		if _, err := e.Act(Move{Do: "lab-check"}); err == nil {
			t.Fatal("lab-check must be refused in an exam")
		}
		if _, err := e.Act(Move{Do: "exam-submit"}); err != nil {
			t.Fatal(err)
		}
		examSync(t, e, failLab)
	}
	if x.State != "done" {
		t.Fatalf("exam state %s", x.State)
	}
	failed := 0
	for _, tk := range x.Tasks {
		if tk.State == "failed" {
			failed++
		}
		if tk.State != "passed" && tk.State != "failed" {
			t.Fatalf("task %s is %s", tk.Lab, tk.State)
		}
	}
	// lab-x appears once per area; failing it fails both of its tasks.
	if failed == 0 || x.Score >= 100 || len(e.prog.Exams) != 1 || e.prog.Exams[0].Score != x.Score {
		t.Fatalf("failed %d, score %d, history %+v", failed, x.Score, e.prog.Exams)
	}
	if len(e.prog.Open) != 0 {
		t.Fatalf("labs left open: %+v", e.prog.Open)
	}
	v, _ := e.View(0)
	if v.Exam == nil || len(v.Exams) != 1 {
		t.Fatal("the view should carry the exam and its history")
	}
	if _, err := e.Act(Move{Do: "exam-close"}); err != nil || e.exam != nil {
		t.Fatal("a finished exam closes")
	}
}

func TestMockExamEndsWhenTimeIsUp(t *testing.T) {
	e, c := newTestEngine(t)
	if _, err := e.Act(Move{Do: "exam-start", Kind: "short"}); err != nil {
		t.Fatal(err)
	}
	x := e.exam
	examSync(t, e, "")
	// Setting up does not use the exam's time; working on the task does.
	if left := e.examLeft(); left != x.Limit {
		t.Fatalf("left %d of %d before any work", left, x.Limit)
	}
	c.t = c.t.Add(time.Duration(x.Limit+1) * time.Second)
	e.Tick()
	if !x.TimeUp || x.State != "grading" {
		t.Fatalf("time up should grade the current task: %+v", x.State)
	}
	examSync(t, e, "")
	if x.State != "done" || x.Tasks[0].State != "passed" {
		t.Fatalf("state %s, first task %s", x.State, x.Tasks[0].State)
	}
	for _, tk := range x.Tasks[1:] {
		if tk.State != "missed" {
			t.Fatalf("an unreached task should be missed: %s", tk.State)
		}
	}
	if x.Passed || x.Used != x.Limit {
		t.Fatalf("one task of four should not pass; used %d of %d", x.Used, x.Limit)
	}
}

func TestMockExamSubmitBeforeSetupMissesTheTask(t *testing.T) {
	e, _ := newTestEngine(t)
	if _, err := e.Act(Move{Do: "exam-start", Kind: "short"}); err != nil {
		t.Fatal(err)
	}
	x := e.exam
	// Submitted while the preflight runs: missed, and the next task starts.
	if _, err := e.Act(Move{Do: "exam-submit"}); err != nil {
		t.Fatal(err)
	}
	if x.Tasks[0].State != "missed" || x.Idx != 1 {
		t.Fatalf("first task %s, idx %d", x.Tasks[0].State, x.Idx)
	}
	examSync(t, e, "")
	if e.lab == nil || e.lab.State != "ready" || e.lab.Lab != x.Tasks[1].Lab {
		t.Fatalf("second task should be ready: %+v", e.lab)
	}
	if _, err := e.Act(Move{Do: "exam-end"}); err != nil {
		t.Fatal(err)
	}
	examSync(t, e, "")
	if x.State != "done" || x.Tasks[1].State != "passed" || x.Tasks[2].State != "missed" {
		t.Fatalf("end: %s, %s, %s", x.State, x.Tasks[1].State, x.Tasks[2].State)
	}
	if len(e.prog.Open) != 0 {
		t.Fatalf("labs left open: %+v", e.prog.Open)
	}
}

// A track's full rush: the ticket count and clock come from the track, fixed variants draw the
// same tickets each time, node tickets are guaranteed, and each ticket's setup names its context.
func TestTrackRush(t *testing.T) {
	e, _ := newTestEngine(t)
	e.ix.track.Rush = &Rush{TicketsMin: 3, TicketsMax: 4, Minutes: 120, Contexts: []string{"k8s-a", "k8s-b"}, MinNodeTickets: 1, FixedVariants: 2}
	for id, l := range e.ix.labs {
		if l.Skill == "track/two" || id == "lab-x" {
			l.Scope = "node"
		}
	}
	draw := func(variant string) []string {
		t.Helper()
		e.exam, e.lab = nil, nil
		if _, err := e.Act(Move{Do: "exam-start", Kind: "full", ID: variant}); err != nil {
			t.Fatal(err)
		}
		x := e.exam
		if n := len(x.Tasks); n < 1 || n > 4 {
			t.Fatalf("%d tickets", n)
		}
		if x.Limit != 120*60 || x.Variant != variant {
			t.Fatalf("limit %d, variant %q", x.Limit, x.Variant)
		}
		var labs []string
		nodes := 0
		for i, tk := range x.Tasks {
			labs = append(labs, tk.Lab)
			if tk.Node {
				nodes++
			}
			if tk.Context == "" || (i > 0 && len(x.Tasks) > 1 && tk.Context == x.Tasks[i-1].Context) {
				t.Fatalf("ticket %d context %q after %q", i, tk.Context, x.Tasks[max(i-1, 0)].Context)
			}
		}
		if nodes < 1 {
			t.Fatalf("no node ticket in %v", labs)
		}
		return labs
	}
	a1, a2 := draw("A"), draw("A")
	if strings.Join(a1, ",") != strings.Join(a2, ",") {
		t.Fatalf("variant A drew %v, then %v", a1, a2)
	}
	if _, err := e.Act(Move{Do: "exam-start", Kind: "full", ID: "C"}); err == nil {
		t.Fatal("variant C does not exist")
	}
	// The first ticket's setup carries its context.
	e.exam, e.lab = nil, nil
	if _, err := e.Act(Move{Do: "exam-start", Kind: "full", ID: "random"}); err != nil {
		t.Fatal(err)
	}
	resp := e.Sync(SyncRequest{CatalogHash: "h1"})
	found := false
	for _, a := range resp.Actions {
		if a.Op == "setup" {
			found = a.Context == e.exam.Tasks[0].Context
		}
	}
	if !found {
		resp = syncDo(e, okLab)
		for _, a := range resp.Actions {
			if a.Op == "setup" {
				found = a.Context == e.exam.Tasks[0].Context
			}
		}
	}
	if !found {
		t.Fatal("the first ticket's setup does not name its context")
	}
}
