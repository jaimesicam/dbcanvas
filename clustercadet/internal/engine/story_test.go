package engine

import (
	"encoding/json"
	"testing"
	"time"
)

// testStory: two books. Book one opens q1; site s1 answers it and opens q2, which two sites
// answer together; q2 closes the book. Book two is the finale's book: its question q3 opens
// the finale, which has two steps.
func testStory() Story {
	return Story{ID: "st", Title: "Story", Engine: 1, Nodes: map[string]string{"control_plane": "vh-cp-01", "worker1": "vh-wk-02"},
		Books: []Book{
			{ID: "b1", Title: "One", Days: []int{1, 5}, World: "w1", OpensWith: []string{"q1"}, ClosesWhen: []string{"q2"},
				Chapters: []Chapter{{ID: "c1", Title: "C1"}}},
			{ID: "b2", Title: "Two", Days: []int{6, 10}, World: "w2", OpensWith: []string{"q3"}, ClosesWhen: []string{"q3"},
				Chapters: []Chapter{{ID: "c2", Title: "C2"}}},
		},
		Questions: []Question{{ID: "q1", Book: "b1", Text: "Q1"}, {ID: "q2", Book: "b1", Text: "Q2"}, {ID: "q3", Book: "b2", Text: "Q3"}},
		Sites: []Site{
			{ID: "s1", Chapter: "c1", Lab: "lab-g", Title: "S1", Answers: "q1", Opens: []string{"q2"}, Frame: "f",
				Finding: StoryFinding{ID: "f1", Module: "base/M1", Text: "one"}, Evidence: []EvidenceSpec{{ID: "e1", Label: "E1"}}},
			{ID: "s2", Chapter: "c1", Lab: "lab-x", Title: "S2", Answers: "q2", Frame: "f", Finding: StoryFinding{ID: "f2", Module: "base/M1", Text: "two"}},
			{ID: "s3", Chapter: "c1", Lab: "lab-g", Title: "S3", Answers: "q2", Frame: "f", Finding: StoryFinding{ID: "f3", Module: "base/M1", Text: "three"}},
			{ID: "s4", Chapter: "c2", Lab: "lab-g", Title: "S4", Answers: "q3", Frame: "f", Finding: StoryFinding{ID: "f4", Module: "base/M1", Text: "four"}},
		},
		Mail: []Mail{{ID: "m1", From: "P", Subject: "Brief", When: When{Day: 1}, Body: "b"},
			{ID: "m2", From: "P", Subject: "Noted", When: When{Finding: "f1"}, Body: "b"},
			{ID: "m3", From: "P", Subject: "Book done", When: When{BookDone: "b1"}, Body: "b"}},
		Storms: []Storm{{ID: "storm1", Book: "b1", Title: "Gale", When: When{Question: "q1"}, Factor: 1.5,
			Finding: StoryFinding{ID: "fs", Module: "base/M1", Text: "storm"}}},
		Finale: &Finale{Book: "b2", Opens: "q3", StartClock: "21:10", EndClock: "00:00", Factor: 2,
			Steps: []FinaleStep{{ID: "n1", Lab: "lab-g", Title: "N1", Actor: "snap"}, {ID: "n2", Lab: "lab-x", Title: "N2"}}},
		Actor:  &Actor{User: "admin@vantage", Sequences: []ActorSequence{{ID: "snap", When: When{Finale: "n1"}}}},
		Stages: []Stage{{ID: "w1"}, {ID: "w2"}},
	}
}

func newStoryEngine(t *testing.T) (*Engine, *clock) {
	e := New()
	c := &clock{t: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)}
	e.now = c.now
	cat := testCatalog()
	st := testStory()
	st.Storms[0].Tickets = append(st.Storms[0].Tickets, struct {
		Lab   string `json:"lab"`
		Title string `json:"title"`
	}{Lab: "lab-x"})
	cat.Stories = []Story{st}
	e.Sync(SyncRequest{CatalogHash: "h1"})
	e.Sync(SyncRequest{CatalogHash: "h1", Catalog: cat, Progress: json.RawMessage("{}"),
		Cluster: Cluster{ControlPlane: "kube01", Workers: []string{"kube02", "kube03"}}})
	return e, c
}

// storyLab answers every action as a passing lab with its evidence, and a world that plants.
func storyLab(a Action) Result {
	r := okLab(a)
	switch a.Op {
	case "world":
		r.Health = &Health{OK: true}
	case "check":
		r.Evidence = map[string]string{"e1": "relay 1/1"}
	case "actor":
		r.Actor = []ActorRequest{{Verb: "get", Object: "secrets", Allowed: false}}
	}
	return r
}

func TestStoryPathThroughABook(t *testing.T) {
	e, _ := newStoryEngine(t)
	must := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(e.Act(Move{Do: "story-start", Story: "st"}))
	st := e.prog.Story
	if e.prog.Mode != "story" || st.Book != "b1" || st.Day != 1 || !has(st.Open, "q1") {
		t.Fatalf("start: %+v", st)
	}
	if len(st.Mail) != 1 || st.Mail[0].ID != "m1" {
		t.Fatalf("day-1 mail should be delivered: %+v", st.Mail)
	}
	if _, err := e.Act(Move{Do: "site-enter", Site: "s1"}); err == nil {
		t.Fatal("a site must wait for the world to be planted")
	}
	syncDo(e, storyLab) // the world is planted
	if st.World != "w1" {
		t.Fatalf("world stage not recorded: %q", st.World)
	}
	if _, err := e.Act(Move{Do: "site-enter", Site: "s2"}); err == nil {
		t.Fatal("s2 answers q2, which is not open yet")
	}
	must(e.Act(Move{Do: "site-enter", Site: "s1"}))
	syncDo(e, storyLab) // health, then setup
	syncDo(e, storyLab)
	if e.lab == nil || e.lab.State != "ready" || e.lab.Site != "s1" {
		t.Fatalf("site lab: %+v", e.lab)
	}
	must(e.Act(Move{Do: "lab-check"}))
	syncDo(e, storyLab)
	if e.lab.State != "passed" || e.lab.Finding != "f1" {
		t.Fatalf("site pass: %+v", e.lab)
	}
	if st.finding("f1") == nil || !has(st.Closed, "q1") || !has(st.Open, "q2") {
		t.Fatalf("finding and questions: %+v", st)
	}
	if len(st.Evidence) != 1 || st.Evidence[0].Value != "relay 1/1" {
		t.Fatalf("evidence: %+v", st.Evidence)
	}
	if len(st.Mail) != 2 || !has(st.Pending, "storm1") {
		t.Fatalf("finding mail and the storm should follow: %+v %+v", st.Mail, st.Pending)
	}
	if e.prog.level("base/one", "basic") != nil {
		t.Fatal("a story site must not touch the course's levels")
	}
	syncDo(e, storyLab) // reset
	must(e.Act(Move{Do: "lab-close"}))
	// q2 closes only when both its sites are done.
	for _, s := range []string{"s2", "s3"} {
		must(e.Act(Move{Do: "site-enter", Site: s}))
		syncDo(e, storyLab)
		must(e.Act(Move{Do: "lab-check"}))
		syncDo(e, storyLab)
		if s == "s2" && has(st.Closed, "q2") {
			t.Fatal("q2 closed with one of its two sites")
		}
		syncDo(e, storyLab)
		must(e.Act(Move{Do: "lab-close"}))
	}
	if !has(st.Closed, "q2") || !has(st.Done, "b1") {
		t.Fatalf("the book should be done: %+v", st)
	}
	must(e.Act(Move{Do: "words", ID: "f2", Text: "the second thing"}))
	if st.finding("f2").Own != "the second thing" {
		t.Fatal("own words not kept")
	}
	// The storm runs on the rush engine and writes its finding.
	must(e.Act(Move{Do: "storm-start", ID: "storm1"}))
	if e.exam == nil || e.exam.Kind != "storm" {
		t.Fatalf("storm: %+v", e.exam)
	}
	for i := 0; i < 6 && e.examRunning(); i++ {
		syncDo(e, storyLab)
		if e.lab != nil && e.lab.State == "ready" {
			must(e.Act(Move{Do: "exam-submit"}))
		}
	}
	if e.examRunning() || st.finding("fs") == nil || len(st.Storms) != 1 || len(e.prog.Exams) != 0 {
		t.Fatalf("storm finish: %+v %+v", st.Storms, e.prog.Exams)
	}
	must(e.Act(Move{Do: "day-end"}))
	if st.Day != 2 {
		t.Fatalf("day = %d", st.Day)
	}
}

func TestStoryStandaloneBookAndFinale(t *testing.T) {
	e, c := newStoryEngine(t)
	must := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Starting book two first recaps book one.
	must(e.Act(Move{Do: "story-start", Story: "st", Book: "b2"}))
	st := e.prog.Story
	if !has(st.Recap, "b1") || !has(st.Done, "b1") || st.finding("f1") == nil || !st.finding("f1").Recap || st.Day != 6 {
		t.Fatalf("recap: %+v", st)
	}
	syncDo(e, storyLab)
	if e.finaleOpen(e.storyDef()) {
		t.Fatal("the finale waits for q3")
	}
	must(e.Act(Move{Do: "site-enter", Site: "s4"}))
	syncDo(e, storyLab)
	syncDo(e, storyLab)
	must(e.Act(Move{Do: "lab-check"}))
	syncDo(e, storyLab)
	syncDo(e, storyLab)
	must(e.Act(Move{Do: "lab-close"}))
	if has(st.Done, "b2") {
		t.Fatal("the finale's book ends with the finale")
	}
	must(e.Act(Move{Do: "finale-start"}))
	f := st.Finale
	if f == nil || f.State != "running" || f.Limit != 240 {
		t.Fatalf("finale: %+v", f)
	}
	if v := e.storyView(); v.Clock != "21:10" || v.Finale != "running" {
		t.Fatalf("clock at the start: %+v", v)
	}
	syncDo(e, storyLab)
	syncDo(e, storyLab)
	must(e.Act(Move{Do: "lab-check"}))
	resp := syncDo(e, storyLab)
	if f.Step != 1 {
		t.Fatalf("step 1 should pass: %+v", f)
	}
	for _, a := range resp.Actions {
		if a.Op == "reset" {
			t.Fatal("a finale step stays on the cluster until the night ends")
		}
	}
	syncDo(e, storyLab) // the actor sequence the step set off
	if len(st.Actor) != 1 || !st.Actor[0].Denied {
		t.Fatalf("actor: %+v", st.Actor)
	}
	// The night runs out before step two is done: lost, everything reset.
	must(e.Act(Move{Do: "finale-next"}))
	c.t = c.t.Add(5 * time.Minute)
	e.Tick()
	if f.State != "lost" {
		t.Fatalf("the night should be lost: %+v", f)
	}
	resp = e.Sync(SyncRequest{CatalogHash: "h1"})
	resets, cleanup := 0, false
	for _, a := range resp.Actions {
		switch a.Op {
		case "reset":
			resets++
		case "cleanup":
			cleanup = true
		}
	}
	if resets != 2 || !cleanup {
		t.Fatalf("both steps reset and the cleanup run: %d %v", resets, cleanup)
	}
	syncDo(e, storyLab)
	// Day 30, again: the night restarts and can be won.
	must(e.Act(Move{Do: "finale-start"}))
	if st.Finale.Attempt != 2 {
		t.Fatalf("attempt = %d", st.Finale.Attempt)
	}
	for st.Finale.State == "running" {
		syncDo(e, storyLab)
		syncDo(e, storyLab)
		must(e.Act(Move{Do: "lab-check"}))
		syncDo(e, storyLab)
		if st.Finale.State == "running" {
			must(e.Act(Move{Do: "finale-next"}))
		}
	}
	if st.Finale.State != "won" || !has(st.Done, "b2") || st.Day != StoryDays+1 {
		t.Fatalf("won: %+v %+v", st.Finale, st.Done)
	}
}

func TestStoryProgressRoundTrip(t *testing.T) {
	e, _ := newStoryEngine(t)
	if _, err := e.Act(Move{Do: "story-start", Story: "st"}); err != nil {
		t.Fatal(err)
	}
	raw := e.prog.marshal()
	p, err := parseProgress(raw)
	if err != nil || p.Story == nil || p.Story.Book != "b1" || p.Mode != "story" {
		t.Fatalf("round trip: %v %+v", err, p.Story)
	}
}

func TestStoryRestart(t *testing.T) {
	e, _ := newStoryEngine(t)
	if _, err := e.Act(Move{Do: "story-start", Story: "st"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Act(Move{Do: "story-restart"}); err != nil {
		t.Fatal(err)
	}
	if e.prog.Story != nil || e.prog.Mode != "" {
		t.Fatalf("restart: %+v %q", e.prog.Story, e.prog.Mode)
	}
}

// A story in progress on a cluster this app has not seen (the stack was deployed again) has
// its world checked, and planted where missing, before anything else.
func TestStoryWorldOnArrival(t *testing.T) {
	e, _ := newStoryEngine(t)
	if _, err := e.Act(Move{Do: "story-start", Story: "st"}); err != nil {
		t.Fatal(err)
	}
	syncDo(e, storyLab)
	raw := e.prog.marshal()
	e2 := New()
	cat := testCatalog()
	cat.Stories = []Story{testStory()}
	e2.Sync(SyncRequest{CatalogHash: "h1"})
	resp := e2.Sync(SyncRequest{CatalogHash: "h1", Catalog: cat, Progress: raw,
		Cluster: Cluster{ControlPlane: "kube01", Workers: []string{"kube02", "kube03"}}})
	n := 0
	for _, a := range resp.Actions {
		if a.Op == "world" && a.Stage == "w1" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("the world should be checked once on arrival: %+v", resp.Actions)
	}
}
