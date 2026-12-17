package engine

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// testCatalog: two packs, a track whose second module requires the first, both with a
// basic level, the first also with an intermediate one.
func testCatalog() *Catalog {
	lvl := func(cards ...Card) *Level {
		return &Level{Title: "t", Card: []Block{{Kind: "text", Text: "x", Source: "https://kubernetes.io/docs/"}},
			KnowByHeart: cards,
			ConceptChecks: []ConceptCheck{{Q: "q1", Options: []string{"a", "b"}, Answer: 1, Why: "w"},
				{Q: "q2", Options: []string{"a", "b"}, Answer: 0, Why: "w"}},
			Labs: LevelLabs{Guided: "lab-g", Gate: []string{"lab-x"}}}
	}
	return &Catalog{Engine: 1,
		Packs: []Pack{
			{ID: "base", Version: "1", Modules: []Module{{ID: "base/M1", Code: "M1", Title: "One", Area: "a1", Skills: []string{"base/one"}}},
				Skills: []Skill{{ID: "base/one", Pack: "base", Module: "base/M1", Title: "One",
					Levels: map[string]*Level{"basic": lvl(Card{ID: "base/one/c1", Kind: "flag", Prompt: "p", Answer: "--dry-run=client -o yaml"}), "intermediate": lvl()},
					Gate:   GateRule{RecallMin: 0.9, LabTimeFactor: 2}}},
				Labs: []Lab{{ID: "lab-g", Skill: "base/one", TargetTime: 60}, {ID: "lab-x", Skill: "base/one", TargetTime: 60}}},
			{ID: "track", Version: "1", Modules: []Module{{ID: "track/M2", Code: "M2", Title: "Two", Area: "a2", Skills: []string{"track/two"}}},
				Skills: []Skill{{ID: "track/two", Pack: "track", Module: "track/M2", Title: "Two", Levels: map[string]*Level{"basic": lvl()}}}},
		},
		Tracks: []Track{{ID: "t", Pack: "track", Title: "T", Areas: []Area{{ID: "a1", Share: 50}, {ID: "a2", Share: 50}},
			Modules: []TrackModule{{Module: "base/M1"}, {Module: "track/M2", Requires: []string{"base/M1"}}}}},
	}
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newTestEngine(t *testing.T) (*Engine, *clock) {
	e := New()
	c := &clock{t: time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)}
	e.now = c.now
	resp := e.Sync(SyncRequest{CatalogHash: "h1"})
	if !resp.NeedCatalog || !resp.NeedProgress {
		t.Fatalf("first sync should ask for the catalog and progress: %+v", resp)
	}
	e.Sync(SyncRequest{CatalogHash: "h1", Catalog: testCatalog(), Progress: json.RawMessage("{}"),
		Cluster: Cluster{ControlPlane: "kube01", Workers: []string{"kube02", "kube03"}}})
	return e, c
}

// syncDo runs one sync and answers every pending action with fn.
func syncDo(e *Engine, fn func(a Action) Result) SyncResponse {
	resp := e.Sync(SyncRequest{CatalogHash: "h1"})
	var res []Result
	for _, a := range resp.Actions {
		res = append(res, fn(a))
	}
	return e.Sync(SyncRequest{CatalogHash: "h1", Results: res})
}

func okLab(a Action) Result {
	switch a.Op {
	case "health":
		return Result{ID: a.ID, Op: a.Op, Done: true, OK: true, Health: &Health{OK: true}}
	case "setup":
		return Result{ID: a.ID, Op: a.Op, Done: true, OK: true, Lab: &LabView{Lab: a.Lab, Instance: a.Instance, Task: "do it", TargetTime: 60, Hints: []string{"h1"}, Checks: []string{"c"}}}
	case "check":
		return Result{ID: a.ID, Op: a.Op, Done: true, OK: true, Checks: []CheckResult{{Name: "c", OK: true}}}
	}
	return Result{ID: a.ID, Op: a.Op, Done: true, OK: true}
}

func TestUnlockFollowsTheTrack(t *testing.T) {
	e, _ := newTestEngine(t)
	if s := e.skillStatus("base/one", "basic"); s != StatusUnlocked {
		t.Fatalf("root basic = %s", s)
	}
	if s := e.skillStatus("track/two", "basic"); s != StatusLocked {
		t.Fatalf("M2 basic before M1 is mastered = %s", s)
	}
	if s := e.skillStatus("base/one", "intermediate"); s != StatusLocked {
		t.Fatalf("intermediate before basic = %s", s)
	}
	e.prog.ensure("base/one", "basic").Status = StatusMastered
	if s := e.skillStatus("track/two", "basic"); s != StatusUnlocked {
		t.Fatalf("M2 basic after M1 basic = %s", s)
	}
	if s := e.skillStatus("base/one", "intermediate"); s != StatusUnlocked {
		t.Fatalf("intermediate after basic = %s", s)
	}
	// M2 has no intermediate content, so it holds nothing back, and its own is "none".
	if s := e.skillStatus("track/two", "intermediate"); s != StatusNone {
		t.Fatalf("missing level = %s", s)
	}
}

func TestFullPathToMastery(t *testing.T) {
	e, c := newTestEngine(t)
	must := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(nil, e.open("base/one", "basic"))
	if _, err := e.Act(Move{Do: "lab-start", Skill: "base/one", Level: "basic"}); err == nil {
		t.Fatal("the guided lab must wait for memorizing")
	}
	must(e.Act(Move{Do: "learn-done", Skill: "base/one", Level: "basic"}))
	if e.memo == nil || e.memo.Card != "base/one/c1" {
		t.Fatalf("memorize should ask the card: %+v", e.memo)
	}
	// Flag order and the space form of a flag do not matter.
	must(e.Act(Move{Do: "memo-answer", Answer: "-o yaml --dry-run client"}))
	if !e.feedback.OK {
		t.Fatal("reordered flags should be accepted")
	}
	must(e.Act(Move{Do: "memo-answer", Answer: "--dry-run=client -o yaml"}))
	ls := e.prog.level("base/one", "basic")
	if ls.Stage != StageGuided || e.prog.Cards["base/one/c1"] == nil {
		t.Fatalf("after two right answers: stage %s, card review %v", ls.Stage, e.prog.Cards["base/one/c1"])
	}
	must(e.Act(Move{Do: "lab-start", Skill: "base/one", Level: "basic", Kind: "guided"}))
	syncDo(e, okLab) // health -> setup queued
	syncDo(e, okLab) // setup
	if e.lab.State != "ready" {
		t.Fatalf("lab state %s", e.lab.State)
	}
	c.t = c.t.Add(30 * time.Second)
	must(e.Act(Move{Do: "lab-check"}))
	syncDo(e, okLab)
	if e.lab.State != "passed" || ls.Stage != StageGate {
		t.Fatalf("guided lab: %s, stage %s", e.lab.State, ls.Stage)
	}
	syncDo(e, okLab) // reset
	if len(e.prog.Open) != 0 {
		t.Fatalf("the reset should close the instance: %+v", e.prog.Open)
	}
	must(e.Act(Move{Do: "lab-close"}))

	must(e.Act(Move{Do: "gate-start", Skill: "base/one", Level: "basic"}))
	must(e.Act(Move{Do: "gate-answer", Answer: "--dry-run=client -o yaml"}))
	if e.gate.Phase != "concepts" {
		t.Fatalf("after recall: %s", e.gate.Phase)
	}
	for e.gate.Phase == "concepts" {
		_, l, _ := e.levelOf("base/one", "basic")
		must(e.Act(Move{Do: "gate-concept", Option: l.ConceptChecks[e.gate.Concepts[e.gate.CIdx]].Answer}))
	}
	must(e.Act(Move{Do: "lab-start", Skill: "base/one", Level: "basic", Kind: "gate"}))
	syncDo(e, okLab) // setup (health is recent)
	c.t = c.t.Add(90 * time.Second)
	must(e.Act(Move{Do: "lab-check"}))
	syncDo(e, okLab)
	if e.gate.Phase != "passed" || ls.Status != StatusMastered || ls.Review == nil {
		t.Fatalf("gate: %s, status %s", e.gate.Phase, ls.Status)
	}
	if s := e.skillStatus("track/two", "basic"); s != StatusUnlocked {
		t.Fatalf("the next module should unlock: %s", s)
	}
	// The progress goes to DBCanvas until it says it wrote it.
	resp := e.Sync(SyncRequest{CatalogHash: "h1"})
	if resp.ProgressRev == 0 || len(resp.Progress) == 0 {
		t.Fatal("progress not sent")
	}
	var last struct {
		Seq int64 `json:"seq"`
	}
	json.Unmarshal(resp.Events[len(resp.Events)-1], &last)
	resp = e.Sync(SyncRequest{CatalogHash: "h1", ProgressRev: resp.ProgressRev, EventsAck: last.Seq})
	if len(resp.Progress) != 0 || len(resp.Events) != 0 {
		t.Fatal("written progress and events must not be resent")
	}
}

func TestGateRecallFailureGoesBackToMemorize(t *testing.T) {
	e, _ := newTestEngine(t)
	ls := e.prog.ensure("base/one", "basic")
	ls.Stage = StageGate
	ls.Streak = map[string]int{"base/one/c1": 2}
	if _, err := e.Act(Move{Do: "gate-start", Skill: "base/one", Level: "basic"}); err != nil {
		t.Fatal(err)
	}
	e.Act(Move{Do: "gate-answer", Answer: "--dry-run=server"})
	if e.gate.Phase != "failed" || e.gate.Failed != "recall" || ls.Stage != StageMemorize || !ls.GateWait {
		t.Fatalf("gate %+v, stage %s, wait %v", e.gate, ls.Stage, ls.GateWait)
	}
	ls.Stage = StageGate
	if _, err := e.Act(Move{Do: "gate-start", Skill: "base/one", Level: "basic"}); err == nil {
		t.Fatal("a retry must wait for one other activity")
	}
}

func TestGradeCard(t *testing.T) {
	for _, tc := range []struct {
		kind, want, typed string
		ok                bool
	}{
		{"path", "/etc/kubernetes/manifests", " /etc/kubernetes/manifests/ ", true},
		{"path", "/etc/kubernetes/manifests", "/etc/kubernetes/manifest", false},
		{"command", "kubectl drain kube02 --ignore-daemonsets --delete-emptydir-data", "kubectl drain kube02 --delete-emptydir-data --ignore-daemonsets", true},
		{"command", "kubectl create deploy web --image=nginx", "kubectl create deploy web --image nginx", true},
		{"command", "kubectl create deploy web --image=nginx", "kubectl deploy create web --image=nginx", false},
		{"command", "kubectl get pods", "kubectl  get   pods", true},
		{"flag", "--dry-run=client -o yaml", "–dry-run=client -o yaml", true},
	} {
		if got := gradeCard(&Card{Kind: tc.kind, Answer: tc.want}, tc.typed); got != tc.ok {
			t.Errorf("%s %q vs %q = %v", tc.kind, tc.want, tc.typed, got)
		}
	}
}

func TestScheduleGrowsAndLapses(t *testing.T) {
	d := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r := schedule(nil, Good, d)
	if r.Due <= "2026-01-01" {
		t.Fatalf("a new Good card is due later: %+v", r)
	}
	d2, _ := time.Parse("2006-01-02", r.Due)
	r2 := schedule(r, Good, d2)
	if r2.Stability <= r.Stability {
		t.Fatalf("stability should grow: %v -> %v", r.Stability, r2.Stability)
	}
	r3 := schedule(r2, Again, d2.AddDate(0, 0, 10))
	if r3.Lapses != 1 || r3.Stability >= r2.Stability || !strings.HasPrefix(r3.Due, "2026") {
		t.Fatalf("a lapse: %+v", r3)
	}
}

func TestStreakForgivesOneDay(t *testing.T) {
	today := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	if n := streak([]string{"2026-11-27", "2026-11-28", "2026-11-30"}, today); n != 3 {
		t.Fatalf("streak with one missed day = %d", n)
	}
	if n := streak([]string{"2026-11-25", "2026-11-26"}, today); n != 0 {
		t.Fatalf("an old streak = %d", n)
	}
}

func TestUnknownProgressFieldsAreKept(t *testing.T) {
	p, err := parseProgress([]byte(`{"schema":1,"rev":4,"skills":{},"future":{"x":1}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(p.marshal()), `"future":{"x":1}`) {
		t.Fatalf("lost a field: %s", p.marshal())
	}
}

// A pack update that rewrites a mastered level keeps the mastery: the level's cards it has
// not reviewed come due today, and the level says it has new content.
func TestContentChangeKeepsMasteryAndSchedulesNewCards(t *testing.T) {
	e, _ := newTestEngine(t)
	ls := e.prog.ensure("base/one", "basic")
	ls.Status, ls.CardsHash = StatusMastered, "stale"
	cat := testCatalog()
	cat.Packs[0].Version = "2"
	e.Sync(SyncRequest{CatalogHash: "h2", Catalog: cat})
	if ls.NeedsRefresh || ls.Status != StatusMastered || !ls.NewContent {
		t.Fatalf("status %s refresh %v new %v", ls.Status, ls.NeedsRefresh, ls.NewContent)
	}
	if r := e.prog.Cards["base/one/c1"]; r == nil || !due(r, e.day()) {
		t.Fatalf("the level's card is not due: %+v", r)
	}
	if _, err := e.Act(Move{Do: "seen-new", Skill: "base/one", Level: "basic"}); err != nil || ls.NewContent {
		t.Fatalf("seen-new: %v %v", err, ls.NewContent)
	}
}

func TestTestOutGoesStraightToTheGate(t *testing.T) {
	e, _ := newTestEngine(t)
	if _, err := e.Act(Move{Do: "test-out", Skill: "base/one", Level: "intermediate"}); err == nil {
		t.Fatal("only Basic can be tested out of")
	}
	if _, err := e.Act(Move{Do: "test-out", Skill: "base/one", Level: "basic"}); err != nil {
		t.Fatal(err)
	}
	if e.gate == nil || e.gate.Phase != "recall" || !e.prog.level("base/one", "basic").TestOut {
		t.Fatalf("gate %+v", e.gate)
	}
}

func TestRepairUnblocksTheLab(t *testing.T) {
	e, _ := newTestEngine(t)
	e.open("base/one", "basic")
	e.prog.ensure("base/one", "basic").Streak = map[string]int{"base/one/c1": 2}
	if _, err := e.Act(Move{Do: "lab-start", Skill: "base/one", Level: "basic", Kind: "guided"}); err != nil {
		t.Fatal(err)
	}
	syncDo(e, func(a Action) Result {
		return Result{ID: a.ID, Op: a.Op, Done: true, Health: &Health{OK: false, Problems: []string{"node kube02 is NotReady"}}}
	})
	if e.lab.State != "blocked" {
		t.Fatalf("lab %s", e.lab.State)
	}
	if _, err := e.Act(Move{Do: "repair", Kind: "base"}); err != nil {
		t.Fatal(err)
	}
	syncDo(e, okLab) // repair ok -> health asked
	if e.repair.Running || !e.repair.OK || e.lab.State != "preflight" {
		t.Fatalf("repair %+v lab %s", e.repair, e.lab.State)
	}
	syncDo(e, okLab) // health -> setup
	syncDo(e, okLab)
	if e.lab.State != "ready" {
		t.Fatalf("after the repair the lab should set up: %s", e.lab.State)
	}
}

// Settings are kept with the progress; each practice step counts toward the day's goal.
func TestSettingsAndDailyGoal(t *testing.T) {
	e, c := newTestEngine(t)
	v, _ := e.View(0)
	if v.Settings.DailyGoal != DefaultDailyGoal || v.Settings.Motion != "normal" || v.Today.Goal != DefaultDailyGoal || v.Today.GoalDone != 0 {
		t.Fatalf("defaults: %+v %+v", v.Settings, v.Today)
	}
	if _, err := e.Act(Move{Do: "settings", Goal: 500}); err == nil {
		t.Fatal("a goal of 500 should be refused")
	}
	if _, err := e.Act(Move{Do: "settings", Motion: "fast"}); err == nil {
		t.Fatal("motion fast should be refused")
	}
	if _, err := e.Act(Move{Do: "settings", Goal: 3, Motion: "off"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Act(Move{Do: "open", Skill: "base/one", Level: "basic"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Act(Move{Do: "learn-done", Skill: "base/one", Level: "basic"}); err != nil {
		t.Fatal(err)
	}
	v, _ = e.View(0)
	if v.Settings.DailyGoal != 3 || v.Settings.Motion != "off" || v.Today.Goal != 3 || v.Today.GoalDone < 1 {
		t.Fatalf("after: %+v %+v", v.Settings, v.Today)
	}
	raw := e.prog.marshal()
	if !strings.Contains(string(raw), `"settings":{"daily_goal":3,"motion":"off"}`) {
		t.Fatalf("settings are not in progress.json: %s", raw)
	}
	// A new day starts the count again.
	c.t = c.t.Add(24 * time.Hour)
	v, _ = e.View(0)
	if v.Today.GoalDone != 0 {
		t.Fatalf("a new day should start at 0: %+v", v.Today)
	}
}

// Another app on the same profile wrote newer progress: this one loads it instead of
// writing over it.
func TestNewerProgressOnDiskIsLoaded(t *testing.T) {
	e, _ := newTestEngine(t)
	if _, err := e.Act(Move{Do: "settings", Goal: 7}); err != nil {
		t.Fatal(err)
	}
	resp := e.Sync(SyncRequest{CatalogHash: "h1"})
	if resp.ProgressRev == 0 {
		t.Fatal("the settings change should be sent")
	}
	mine := resp.ProgressRev
	e.Sync(SyncRequest{CatalogHash: "h1", ProgressRev: mine})
	other := `{"schema":1,"rev":` + itoa(int(mine+5000)) + `,"settings":{"daily_goal":30}}`
	resp = e.Sync(SyncRequest{CatalogHash: "h1", ProgressRev: mine + 5000})
	if !resp.NeedProgress {
		t.Fatal("a newer revision on disk should be asked for")
	}
	resp = e.Sync(SyncRequest{CatalogHash: "h1", ProgressRev: mine + 5000, Progress: json.RawMessage(other)})
	v, _ := e.View(0)
	// It may be written back (the pack states are filled in), but with the other app's content.
	if v.Settings.DailyGoal != 30 || resp.NeedProgress || (len(resp.Progress) != 0 && !strings.Contains(string(resp.Progress), `"daily_goal":30`)) {
		t.Fatalf("the other app's progress should be loaded: goal %d, %s", v.Settings.DailyGoal, resp.Progress)
	}
}

// atGate puts base/one basic at the gate the way a learner gets there: the card typed right
// twice (which leaves a finished memorize run behind) and the guided lab passed.
func atGate(t *testing.T) (*Engine, *LevelState) {
	t.Helper()
	e, _ := newTestEngine(t)
	for _, m := range []Move{{Do: "open", Skill: "base/one", Level: "basic"}, {Do: "learn-done", Skill: "base/one", Level: "basic"},
		{Do: "memo-answer", Answer: "--dry-run=client -o yaml"}, {Do: "memo-answer", Answer: "--dry-run=client -o yaml"}} {
		if _, err := e.Act(m); err != nil {
			t.Fatalf("%s: %v", m.Do, err)
		}
	}
	ls := e.prog.level("base/one", "basic")
	ls.GuidedPassed, ls.Stage = true, StageGate
	return e, ls
}

func passConcepts(t *testing.T, e *Engine) {
	t.Helper()
	_, l, _ := e.levelOf("base/one", "basic")
	for e.gate.Phase == "concepts" {
		if _, err := e.Act(Move{Do: "gate-concept", Option: l.ConceptChecks[e.gate.Concepts[e.gate.CIdx]].Answer}); err != nil {
			t.Fatal(err)
		}
	}
}

// A failed recall sends the learner back to Memorize with the missed cards to type again:
// the run finished before the gate must not show as done, and typing them opens the gate.
func TestGateRecallFailureAsksTheMissedCardsAgain(t *testing.T) {
	e, ls := atGate(t)
	if v, _ := e.View(0); v.Memo == nil || !v.Memo.Done {
		t.Fatalf("the finished memorize run should show as done before the gate: %+v", v.Memo)
	}
	e.Act(Move{Do: "gate-start", Skill: "base/one", Level: "basic"})
	e.Act(Move{Do: "gate-answer", Answer: "nope"})
	if e.gate.Failed != "recall" || ls.Stage != StageMemorize {
		t.Fatalf("gate %+v, stage %s", e.gate, ls.Stage)
	}
	if v, _ := e.View(0); v.Memo != nil {
		t.Fatalf("after a failed recall no memorize run may show as done: %+v", v.Memo)
	}
	e.Act(Move{Do: "gate-close"})
	if v, _ := e.View(0); v.Feedback != nil {
		t.Fatalf("the gate's last answer must not follow the learner to Memorize: %+v", v.Feedback)
	}
	if _, err := e.Act(Move{Do: "memo-start", Skill: "base/one", Level: "basic"}); err != nil {
		t.Fatal(err)
	}
	if e.memo.Card != "base/one/c1" || e.memo.practice {
		t.Fatalf("the missed card should be asked: %+v", e.memo)
	}
	e.Act(Move{Do: "memo-answer", Answer: "--dry-run=client -o yaml"})
	e.Act(Move{Do: "memo-answer", Answer: "--dry-run=client -o yaml"})
	// The guided lab was passed already, so the level is back at the gate, and typing the
	// cards was the "one other thing" the retry waits for.
	if ls.Stage != StageGate || ls.GateWait {
		t.Fatalf("after retyping: stage %s, wait %v", ls.Stage, ls.GateWait)
	}
	if _, err := e.Act(Move{Do: "gate-start", Skill: "base/one", Level: "basic"}); err != nil {
		t.Fatalf("the gate should open again: %v", err)
	}
}

// A wrong answer in the understanding part sends the learner back to the card; reading it
// again leads to the gate, not to a Memorize stage with nothing left to type.
func TestGateUnderstandingFailureComesBackToTheGate(t *testing.T) {
	e, ls := atGate(t)
	e.Act(Move{Do: "gate-start", Skill: "base/one", Level: "basic"})
	e.Act(Move{Do: "gate-answer", Answer: "--dry-run=client -o yaml"})
	_, l, _ := e.levelOf("base/one", "basic")
	e.Act(Move{Do: "gate-concept", Option: 1 - l.ConceptChecks[e.gate.Concepts[0]].Answer})
	if e.gate.Failed != "understanding" || ls.Stage != StageLearn || !ls.GateWait {
		t.Fatalf("gate %+v, stage %s", e.gate, ls.Stage)
	}
	e.Act(Move{Do: "gate-close"})
	if _, err := e.Act(Move{Do: "learn-done", Skill: "base/one", Level: "basic"}); err != nil {
		t.Fatal(err)
	}
	if ls.Stage != StageGate || ls.GateWait {
		t.Fatalf("after reading the card again: stage %s, wait %v", ls.Stage, ls.GateWait)
	}
	if v, _ := e.View(0); v.Memo != nil {
		t.Fatalf("no memorize run should be open: %+v", v.Memo)
	}
}

// A gate lab given up asks for one more guided rep, so the guided lab no longer counts as
// passed and the gate stays shut until it is.
func TestGateLabFailureAsksForOneMoreRep(t *testing.T) {
	e, ls := atGate(t)
	e.Act(Move{Do: "gate-start", Skill: "base/one", Level: "basic"})
	e.Act(Move{Do: "gate-answer", Answer: "--dry-run=client -o yaml"})
	passConcepts(t, e)
	if _, err := e.Act(Move{Do: "lab-start", Skill: "base/one", Level: "basic", Kind: "gate"}); err != nil {
		t.Fatal(err)
	}
	syncDo(e, okLab)
	syncDo(e, okLab)
	if _, err := e.Act(Move{Do: "lab-giveup"}); err != nil {
		t.Fatal(err)
	}
	if e.gate.Failed != "lab" || ls.Stage != StageGuided || ls.GuidedPassed {
		t.Fatalf("gate %+v, stage %s, guided passed %v", e.gate, ls.Stage, ls.GuidedPassed)
	}
	if _, err := e.Act(Move{Do: "stage", Skill: "base/one", Level: "basic", Stage: StageGate}); err == nil {
		t.Fatal("the gate must wait for the guided rep")
	}
	// Closing the gate puts its finished lab away too.
	e.Act(Move{Do: "gate-close"})
	if e.gate != nil || e.lab != nil {
		t.Fatalf("gate %+v, lab %+v", e.gate, e.lab)
	}
}

// Practising memorized cards again asks each one and changes neither streaks nor the stage.
func TestPractiseAgainChangesNothing(t *testing.T) {
	e, ls := atGate(t)
	if _, err := e.Act(Move{Do: "memo-start", Skill: "base/one", Level: "basic"}); err != nil {
		t.Fatal(err)
	}
	if e.memo.Card != "base/one/c1" || !e.memo.practice {
		t.Fatalf("a practice run should ask the card: %+v", e.memo)
	}
	e.Act(Move{Do: "memo-answer", Answer: "wrong"})
	if e.memo.Card != "base/one/c1" || ls.Streak["base/one/c1"] != 2 || ls.Stage != StageGate {
		t.Fatalf("a miss in practice: card %q, streak %d, stage %s", e.memo.Card, ls.Streak["base/one/c1"], ls.Stage)
	}
	e.Act(Move{Do: "memo-answer", Answer: "--dry-run=client -o yaml"})
	if v, _ := e.View(0); v.Memo == nil || !v.Memo.Done || !v.Memo.Practice {
		t.Fatalf("the practice run should be done: %+v", v.Memo)
	}
	e.Act(Move{Do: "memo-close"})
	if e.memo != nil {
		t.Fatal("a finished run is put away")
	}
}

// Progress saved by an earlier engine can sit on Memorize with every card typed, or on
// Guided with the lab passed, after a failed gate: loading it moves the level on.
func TestParkedProgressIsSettled(t *testing.T) {
	e := New()
	c := &clock{t: time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)}
	e.now = c.now
	e.Sync(SyncRequest{CatalogHash: "h1"})
	prog := `{"skills":{"base/one":{"basic":{"status":"in_progress","stage":"memorize","streak":{"base/one/c1":2},"guided_passed":true,"gate_wait":true}}}}`
	e.Sync(SyncRequest{CatalogHash: "h1", Catalog: testCatalog(), Progress: json.RawMessage(prog)})
	ls := e.prog.level("base/one", "basic")
	if ls == nil || ls.Stage != StageGate {
		t.Fatalf("parked level: %+v", ls)
	}
}

func TestStepCheckCountsOnlyItsChecks(t *testing.T) {
	l := &labRun{View: &LabView{Steps: []LabStep{{Title: "a", Checks: []int{1}}, {Title: "b", Checks: []int{2, 3}}}}}
	cs := []CheckResult{{Name: "one"}, {Name: "two", OK: true}, {Name: "three"}}
	if got := stepFailed(l, cs); len(got) != 2 {
		t.Fatalf("whole lab: %v", got)
	}
	l.Step = 2
	if got := stepFailed(l, cs); len(got) != 1 || got[0] != "three" {
		t.Fatalf("step 2: %v", got)
	}
	l.Step = 9
	if got := stepFailed(l, cs); len(got) != 2 {
		t.Fatalf("out of range: %v", got)
	}
}
