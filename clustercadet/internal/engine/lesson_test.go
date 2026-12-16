package engine

import (
	"encoding/json"
	"testing"
)

// lessonCatalog is testCatalog with a lesson on base/one basic (two sections, the second
// with an exercise), and two drills in the track's areas.
func lessonCatalog() *Catalog {
	c := testCatalog()
	l := c.Packs[0].Skills[0].Levels["basic"]
	l.Lesson = []Section{
		{ID: "why", Title: "Why", Blocks: []json.RawMessage{json.RawMessage(`{"kind":"text","text":"x"}`)}},
		{ID: "do", Title: "Do", Blocks: []json.RawMessage{json.RawMessage(`{"kind":"exercise","lab":"ex-1"}`)}},
	}
	c.Packs[0].Labs = append(c.Packs[0].Labs,
		Lab{ID: "ex-1", Skill: "base/one", TargetTime: 60, Kind: "exercise"},
		Lab{ID: "ex-2", Skill: "base/one", TargetTime: 60, Kind: "exercise"},
		Lab{ID: "dr-1", Skill: "base/one", TargetTime: 30, Kind: "drill", Area: "a1"},
		Lab{ID: "dr-2", Skill: "base/one", TargetTime: 30, Kind: "drill", Area: "a1"})
	return c
}

func newLessonEngine(t *testing.T) (*Engine, *clock) {
	e, c := newTestEngine(t)
	e.Sync(SyncRequest{CatalogHash: "h1", Catalog: lessonCatalog(), Cluster: Cluster{ControlPlane: "kube01"}})
	e.View(0) // the page is open: passive checks run
	return e, c
}

func TestSectionMovesAreKept(t *testing.T) {
	e, _ := newLessonEngine(t)
	for _, m := range []Move{{Do: "section", Skill: "base/one", Level: "basic", ID: "why", Kind: "view"},
		{Do: "section", Skill: "base/one", Level: "basic", ID: "do", Kind: "skip", Text: "I know this"},
		{Do: "section", Skill: "base/one", Level: "basic", ID: "why", Kind: "note", Text: "remember --overwrite"}} {
		if _, err := e.Act(m); err != nil {
			t.Fatal(err)
		}
	}
	ls := e.prog.Lessons[lessonKey("base/one", "basic")]
	if ls.Last != "why" || !ls.Sections["why"].Viewed || ls.Sections["do"].Skipped != "I know this" || ls.Sections["why"].Note == "" {
		t.Fatalf("lesson state: %+v %+v %+v", ls, ls.Sections["why"], ls.Sections["do"])
	}
	if _, err := e.Act(Move{Do: "section", Skill: "base/one", Level: "basic", ID: "nope", Kind: "view"}); err == nil {
		t.Fatal("a section not in the lesson was accepted")
	}
	// Learn is never held back by the exercises (D4).
	if _, err := e.Act(Move{Do: "learn-done", Skill: "base/one", Level: "basic"}); err != nil {
		t.Fatalf("learn-done with an exercise not done: %v", err)
	}
}

func TestExerciseRunsBesideALabAndMarksItsSection(t *testing.T) {
	e, _ := newLessonEngine(t)
	if _, err := e.Act(Move{Do: "ex-start", ID: "ex-1"}); err != nil {
		t.Fatal(err)
	}
	if !openHas(e, e.ex.ID) || e.ex.State != "setup" {
		t.Fatalf("exercise not owned or not setting up: %+v", e.ex)
	}
	syncDo(e, okLab) // set up, no preflight
	if e.ex.State != "ready" || e.ex.View == nil {
		t.Fatalf("exercise state %s", e.ex.State)
	}
	if r, err := e.Act(Move{Do: "ex-hint"}); err != nil || r.(map[string]any)["hint"] != "h1" {
		t.Fatalf("hint: %v %v", r, err)
	}
	if _, err := e.Act(Move{Do: "ex-check"}); err != nil {
		t.Fatal(err)
	}
	syncDo(e, okLab)
	if e.ex.State != "passed" || !e.prog.Lessons[lessonKey("base/one", "basic")].Sections["do"].Done {
		t.Fatalf("passed exercise: %s %+v", e.ex.State, e.prog.Lessons)
	}
	if e.prog.Labs["ex-1"] == nil || e.prog.Labs["ex-1"].Count != 1 {
		t.Fatalf("exercise not counted: %+v", e.prog.Labs["ex-1"])
	}
	// Another exercise waits for the reset of the last, then is set up.
	if _, err := e.Act(Move{Do: "ex-start", ID: "ex-2"}); err != nil {
		t.Fatal(err)
	}
	if e.ex.State != "waiting" {
		t.Fatalf("second exercise should wait for the reset: %s", e.ex.State)
	}
	syncDo(e, okLab) // the reset
	if e.ex.State != "setup" {
		t.Fatalf("after the reset: %s", e.ex.State)
	}
	syncDo(e, okLab)
	if e.ex.State != "ready" {
		t.Fatalf("second exercise: %s", e.ex.State)
	}
	if _, err := e.Act(Move{Do: "ex-close"}); err != nil || e.ex != nil {
		t.Fatalf("close: %v", err)
	}
	syncDo(e, okLab)
	if len(e.prog.Open) != 0 {
		t.Fatalf("instances left open: %+v", e.prog.Open)
	}
}

func openHas(e *Engine, id string) bool {
	for _, o := range e.prog.Open {
		if o.Instance == id {
			return true
		}
	}
	return false
}

func TestDrillSetRunsInOrderAndKeepsBests(t *testing.T) {
	e, c := newLessonEngine(t)
	if _, err := e.Act(Move{Do: "drill-set", Mode: "nope"}); err == nil {
		t.Fatal("an unknown mode was accepted")
	}
	if _, err := e.Act(Move{Do: "drill-set", Mode: "area", Text: "a1"}); err != nil {
		t.Fatal(err)
	}
	if e.drills == nil || len(e.drills.Queue) != 2 || e.lab == nil || e.lab.Kind != "drill" {
		t.Fatalf("drill set: %+v lab %+v", e.drills, e.lab)
	}
	syncDo(e, okLab) // health
	syncDo(e, okLab) // setup
	c.t = c.t.Add(20e9)
	e.Act(Move{Do: "lab-check"})
	syncDo(e, okLab)
	if e.lab.State != "passed" || len(e.drills.Results) != 1 || !e.drills.Results[0].OK || !e.drills.Results[0].Best {
		t.Fatalf("first drill: %s %+v", e.lab.State, e.drills.Results)
	}
	if _, err := e.Act(Move{Do: "drill-next"}); err != nil {
		t.Fatal(err)
	}
	syncDo(e, okLab)
	if e.drills.Idx != 1 || e.lab == nil || e.lab.State != "ready" {
		t.Fatalf("second drill: idx %d lab %+v", e.drills.Idx, e.lab)
	}
	if _, err := e.Act(Move{Do: "lab-giveup"}); err != nil {
		t.Fatal(err)
	}
	if len(e.drills.Results) != 2 || e.drills.Results[1].OK {
		t.Fatalf("given-up drill: %+v", e.drills.Results)
	}
	if _, err := e.Act(Move{Do: "drill-next"}); err != nil || e.drills.Idx != 2 {
		t.Fatalf("end of set: %v idx %d", err, e.drills.Idx)
	}
	// Weak spots now put the given-up drill first.
	first := e.drills.Queue[1]
	e.Act(Move{Do: "drill-end"})
	syncDo(e, okLab)
	if _, err := e.Act(Move{Do: "drill-set", Mode: "weak"}); err != nil {
		t.Fatal(err)
	}
	if e.drills.Queue[0] != first {
		t.Fatalf("weak spots start with %s, not the given-up %s", e.drills.Queue[0], first)
	}
}

func TestCapabilityNeedsBlockOnlyOnceProbed(t *testing.T) {
	e, _ := newLessonEngine(t)
	s := e.ix.skills["base/one"]
	s.Needs.Capabilities = []string{"kernel.apparmor"}
	if ok, _ := e.needsMet(s); !ok {
		t.Fatal("a capability blocked before the cluster was probed")
	}
	e.cluster.Probed = true
	if ok, why := e.needsMet(s); ok || why == "" {
		t.Fatal("a missing capability did not block")
	}
	e.cluster.Capabilities = []string{"kernel.apparmor"}
	if ok, _ := e.needsMet(s); !ok {
		t.Fatal("a present capability blocked")
	}
}

func TestDoTenTakesTheMostAtRisk(t *testing.T) {
	e, _ := newLessonEngine(t)
	for i := 0; i < 15; i++ {
		id := "base/one/c1"
		if i > 0 {
			id = "base/one/x" + itoa(i)
			e.ix.cards[id] = cardRef{skill: "base/one", level: "basic", card: &Card{ID: id}}
		}
		e.prog.Cards[id] = &Review{Stability: float64(i + 1), Due: "2026-11-" + itoa(10+i)}
	}
	if _, err := e.Act(Move{Do: "review-start", Kind: "ten"}); err != nil {
		t.Fatal(err)
	}
	if len(e.review.Cards) != 10 {
		t.Fatalf("%d cards", len(e.review.Cards))
	}
	for _, id := range e.review.Cards {
		if r := e.prog.Cards[id]; r.Due > "2026-11-19" {
			t.Fatalf("a less overdue card was taken: %s due %s", id, r.Due)
		}
	}
}

// Tracks are independent: a requirement on a module another track holds is ignored.
func TestRequirementOffTrackIsIgnored(t *testing.T) {
	e, _ := newTestEngine(t)
	m := e.ix.modules["track/M2"]
	m.Requires = []string{"elsewhere/X9"}
	defer func() { m.Requires = nil }()
	for _, r := range e.ix.requires("track/M2") {
		if r == "elsewhere/X9" {
			t.Fatal("a module off the track is still required")
		}
	}
	if got := e.ix.requires("track/M2"); len(got) != 1 || got[0] != "base/M1" {
		t.Fatalf("on-track requirement lost: %v", got)
	}
}
