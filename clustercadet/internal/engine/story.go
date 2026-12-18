package engine

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// A story lays the labs out as places in a story: books of chapters of sites. A site is a lab
// framed as a place you go to answer an open question; passing it writes a finding, closes
// the question when every site that answers it is done, and opens the questions the finding
// raises. Nothing else gates anything. Mail, storms (the rush engine with the story's
// tickets), a second person in the cluster (the actor) and a finale against a clock are
// triggered by findings, closed questions, books and days.

// ---------------------------------------------------------------- the story's content

// Story is a story pack as DBCanvas sends it.
type Story struct {
	ID        string            `json:"id"`
	Title     string            `json:"title"`
	Version   string            `json:"version"`
	Engine    int               `json:"engine"`
	Tagline   string            `json:"tagline"`
	Premise   string            `json:"premise"`
	Nodes     map[string]string `json:"nodes"`
	Books     []Book            `json:"books"`
	Questions []Question        `json:"questions"`
	Sites     []Site            `json:"sites"`
	Mail      []Mail            `json:"mail"`
	Storms    []Storm           `json:"storms"`
	Finale    *Finale           `json:"finale,omitempty"`
	Actor     *Actor            `json:"actor,omitempty"`
	Stages    []Stage           `json:"stages"`
	Recaps    map[string]string `json:"recaps"`
	Labs      []Lab             `json:"labs"`
}

// Book is a track's worth of chapters.
type Book struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	Track      string    `json:"track"`
	Days       []int     `json:"days"`
	World      string    `json:"world"`
	OpensWith  []string  `json:"opensWith"`
	ClosesWhen []string  `json:"closesWhen"`
	Opening    string    `json:"opening"`
	Ending     string    `json:"ending"`
	Chapters   []Chapter `json:"chapters"`
}

// Chapter groups sites.
type Chapter struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Intro string `json:"intro"`
}

// Question is an open question.
type Question struct {
	ID     string `json:"id"`
	Book   string `json:"book"`
	Text   string `json:"text"`
	Detail string `json:"detail"`
}

// Site is a lab as a place in the story.
type Site struct {
	ID       string         `json:"id"`
	Chapter  string         `json:"chapter"`
	Lab      string         `json:"lab"`
	Title    string         `json:"title"`
	Place    string         `json:"place"`
	Answers  string         `json:"answers"`
	Opens    []string       `json:"opens"`
	Frame    string         `json:"frame"`
	Task     string         `json:"task,omitempty"`
	Finding  StoryFinding   `json:"finding"`
	Evidence []EvidenceSpec `json:"evidence"`
	TeoKnew  string         `json:"teoKnew"`
	Optional bool           `json:"optional,omitempty"`
}

// StoryFinding is what a site establishes.
type StoryFinding struct {
	ID     string `json:"id"`
	Module string `json:"module"`
	Text   string `json:"text"`
	Detail string `json:"detail,omitempty"`
}

// EvidenceSpec names one thing a site copies out of the cluster.
type EvidenceSpec struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// Mail is one email.
type Mail struct {
	ID          string   `json:"id"`
	From        string   `json:"from"`
	Subject     string   `json:"subject"`
	When        When     `json:"when"`
	Body        string   `json:"body"`
	Attachments []string `json:"attachments,omitempty"`
	Note        string   `json:"note,omitempty"`
}

// When is a trigger.
type When struct {
	Day       int    `json:"day,omitempty"`
	Finding   string `json:"finding,omitempty"`
	Question  string `json:"question,omitempty"`
	BookStart string `json:"bookStart,omitempty"`
	BookDone  string `json:"bookDone,omitempty"`
	Finale    string `json:"finale,omitempty"`
}

// Storm is a rush with the story's tickets.
type Storm struct {
	ID      string  `json:"id"`
	Book    string  `json:"book"`
	Title   string  `json:"title"`
	Intro   string  `json:"intro"`
	When    When    `json:"when"`
	Factor  float64 `json:"factor"`
	Tickets []struct {
		Lab   string `json:"lab"`
		Title string `json:"title"`
	} `json:"tickets"`
	Debrief string       `json:"debrief"`
	Finding StoryFinding `json:"finding"`
}

// Finale is the last night.
type Finale struct {
	Book       string       `json:"book"`
	Title      string       `json:"title"`
	Intro      string       `json:"intro"`
	Opens      string       `json:"opens"`
	StartClock string       `json:"startClock"`
	EndClock   string       `json:"endClock"`
	Factor     float64      `json:"factor"`
	Steps      []FinaleStep `json:"steps"`
	Won        string       `json:"won"`
	Lost       string       `json:"lost"`
	Epilogue   string       `json:"epilogue"`
}

// FinaleStep is one step of the finale.
type FinaleStep struct {
	ID        string         `json:"id"`
	Lab       string         `json:"lab"`
	Title     string         `json:"title"`
	Clock     string         `json:"clock"`
	Task      string         `json:"task,omitempty"`
	Narration string         `json:"narration"`
	Evidence  []EvidenceSpec `json:"evidence"`
	Actor     string         `json:"actor,omitempty"`
}

// Actor is the other person in the cluster.
type Actor struct {
	User      string          `json:"user"`
	Sequences []ActorSequence `json:"sequences"`
}

// ActorSequence is what the actor does at one moment.
type ActorSequence struct {
	ID    string `json:"id"`
	When  When   `json:"when"`
	Steps []struct {
		Verb   string `json:"verb"`
		Object string `json:"object"`
	} `json:"steps"`
	Allowed string `json:"allowed"`
	Denied  string `json:"denied"`
}

// Stage is a world stage.
type Stage struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// ---------------------------------------------------------------- the learner's place

// StoryState is the learner's place in a story, kept in progress.json.
type StoryState struct {
	Story string `json:"story"`
	Book  string `json:"book"`
	Day   int    `json:"day"`
	// Started is each book's start date; Done the books finished; Recap the books whose
	// findings came from a recap because the learner started a later book first.
	Started  map[string]string `json:"started,omitempty"`
	Done     []string          `json:"done,omitempty"`
	Recap    []string          `json:"recap,omitempty"`
	Findings []Finding         `json:"findings,omitempty"`
	Open     []string          `json:"open,omitempty"`
	Closed   []string          `json:"closed,omitempty"`
	Sites    []string          `json:"sites,omitempty"`
	Evidence []Evidence        `json:"evidence,omitempty"`
	Claims   []Claim           `json:"claims,omitempty"`
	Mail     []MailState       `json:"mail,omitempty"`
	Storms   []StormState      `json:"storms,omitempty"`
	Pending  []string          `json:"pending,omitempty"` // storms triggered, not yet weathered
	Actor    []ActorRun        `json:"actor,omitempty"`
	Finale   *FinaleState      `json:"finale,omitempty"`
	World    string            `json:"world,omitempty"` // the last world stage planted
}

// Finding is one thing the learner established.
type Finding struct {
	ID        string `json:"id"`
	Site      string `json:"site,omitempty"`
	Module    string `json:"module,omitempty"`
	Own       string `json:"own,omitempty"` // in the learner's words
	At        string `json:"at"`
	Day       int    `json:"day"`
	Uncertain bool   `json:"uncertain,omitempty"`
	Recap     bool   `json:"recap,omitempty"`
}

// Evidence is something copied out of the cluster.
type Evidence struct {
	ID    string `json:"id"`
	Site  string `json:"site,omitempty"`
	Label string `json:"label"`
	Value string `json:"value"`
	At    string `json:"at"`
}

// Claim is a statement on the evidence board.
type Claim struct {
	ID   string   `json:"id"`
	Text string   `json:"text"`
	Pins []string `json:"pins,omitempty"`
}

// MailState is a delivered email.
type MailState struct {
	ID   string `json:"id"`
	Day  int    `json:"day"`
	Read bool   `json:"read,omitempty"`
}

// StormState is a weathered storm.
type StormState struct {
	ID      string `json:"id"`
	At      string `json:"at"`
	Handled int    `json:"handled"`
	Tickets int    `json:"tickets"`
	Score   int    `json:"score"`
}

// ActorRun is one actor sequence as it went.
type ActorRun struct {
	ID       string         `json:"id"`
	At       string         `json:"at"`
	Requests []ActorRequest `json:"requests,omitempty"`
	Denied   bool           `json:"denied"`
	Error    string         `json:"error,omitempty"`
}

// FinaleState is the finale in progress, or how it ended.
type FinaleState struct {
	Attempt   int       `json:"attempt"`
	State     string    `json:"state"` // running | won | lost
	Step      int       `json:"step"`
	Started   time.Time `json:"started"`
	Limit     int       `json:"limit"` // seconds of real time the night allows
	Ended     time.Time `json:"ended,omitempty"`
	Instances []string  `json:"instances,omitempty"` // steps' labs, reset when the night ends
	Why       string    `json:"why,omitempty"`
}

// StoryDays is the length of the engagement: the lease ends at the end of the last day.
const StoryDays = 30

// ---------------------------------------------------------------- lookups

func (e *Engine) storyDef() *Story {
	st := e.prog.Story
	if e.cat == nil || st == nil {
		return nil
	}
	for i := range e.cat.Stories {
		if e.cat.Stories[i].ID == st.Story {
			return &e.cat.Stories[i]
		}
	}
	return nil
}

func (s *Story) book(id string) *Book {
	for i := range s.Books {
		if s.Books[i].ID == id {
			return &s.Books[i]
		}
	}
	return nil
}

func (s *Story) bookIndex(id string) int {
	for i := range s.Books {
		if s.Books[i].ID == id {
			return i
		}
	}
	return -1
}

func (s *Story) site(id string) *Site {
	for i := range s.Sites {
		if s.Sites[i].ID == id {
			return &s.Sites[i]
		}
	}
	return nil
}

func (s *Story) question(id string) *Question {
	for i := range s.Questions {
		if s.Questions[i].ID == id {
			return &s.Questions[i]
		}
	}
	return nil
}

// siteBook is the book a site's chapter is in.
func (s *Story) siteBook(si *Site) string {
	for _, b := range s.Books {
		for _, c := range b.Chapters {
			if c.ID == si.Chapter {
				return b.ID
			}
		}
	}
	return ""
}

func (s *Story) step(id string) (*FinaleStep, int) {
	if s.Finale == nil {
		return nil, -1
	}
	for i := range s.Finale.Steps {
		if s.Finale.Steps[i].ID == id {
			return &s.Finale.Steps[i], i
		}
	}
	return nil, -1
}

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func addOnce(list []string, s string) []string {
	if has(list, s) {
		return list
	}
	return append(list, s)
}

func remove(list []string, s string) []string {
	out := list[:0]
	for _, x := range list {
		if x != s {
			out = append(out, x)
		}
	}
	return out
}

func (st *StoryState) finding(id string) *Finding {
	for i := range st.Findings {
		if st.Findings[i].ID == id {
			return &st.Findings[i]
		}
	}
	return nil
}

// labLevel finds the skill and level a lab belongs to; a story lab belongs to its skill, at
// the level named (or basic).
func (e *Engine) labLevel(lab, fallbackLevel string) (string, string) {
	for id, s := range e.ix.skills {
		for _, lv := range Levels {
			l := s.Levels[lv]
			if l == nil {
				continue
			}
			if l.Labs.Guided == lab || has(l.Labs.Gate, lab) {
				return id, lv
			}
		}
	}
	if l := e.ix.labs[lab]; l != nil {
		return l.Skill, firstNonEmpty(fallbackLevel, "basic")
	}
	return "", firstNonEmpty(fallbackLevel, "basic")
}

// ---------------------------------------------------------------- moves

// storyMode switches between the course and the story.
func (e *Engine) storyMode(mode string) error {
	if mode != "course" && mode != "story" {
		return errors.New("the mode is course or story")
	}
	if e.examRunning() || (e.lab != nil && !e.labFinished()) {
		return errors.New("finish what is running first")
	}
	e.prog.Mode = mode
	e.save()
	return nil
}

// storyRestart forgets the story: findings, mail, evidence and the night. The course's
// progress is untouched; the profile is back at the choice between the two.
func (e *Engine) storyRestart() error {
	if e.examRunning() || (e.lab != nil && !e.labFinished()) {
		return errors.New("finish what is running first")
	}
	e.prog.Story = nil
	e.prog.Mode = ""
	e.save()
	return nil
}

// storyStart starts (or goes back to) a book. A book started before the ones it follows are
// done begins from their recap: their findings are given, marked as from the recap.
func (e *Engine) storyStart(storyID, bookID string) error {
	if e.cat == nil {
		return errNotReady
	}
	var def *Story
	for i := range e.cat.Stories {
		if e.cat.Stories[i].ID == storyID || storyID == "" {
			def = &e.cat.Stories[i]
			break
		}
	}
	if def == nil {
		return errors.New("no story is loaded")
	}
	if bookID == "" && len(def.Books) > 0 {
		bookID = def.Books[0].ID
	}
	b := def.book(bookID)
	if b == nil {
		return fmt.Errorf("the story has no book %q", bookID)
	}
	if e.examRunning() || (e.lab != nil && !e.labFinished()) {
		return errors.New("finish what is running first")
	}
	e.prog.Mode = "story"
	st := e.prog.Story
	if st == nil || st.Story != def.ID {
		st = &StoryState{Story: def.ID, Started: map[string]string{}}
		e.prog.Story = st
	}
	if st.Started == nil {
		st.Started = map[string]string{}
	}
	fresh := st.Started[b.ID] == ""
	st.Book = b.ID
	if fresh {
		st.Started[b.ID] = e.day()
		// Earlier books not yet done are recapped.
		for i := 0; i < def.bookIndex(b.ID); i++ {
			prev := &def.Books[i]
			if has(st.Done, prev.ID) {
				continue
			}
			e.storyRecap(def, prev)
		}
		if st.Day < b.Days[0] {
			st.Day = b.Days[0]
		}
		for _, q := range b.OpensWith {
			if !has(st.Closed, q) {
				st.Open = addOnce(st.Open, q)
			}
		}
		e.event("story_book", map[string]any{"story": def.ID, "book": b.ID, "day": st.Day})
		e.storyTrigger(def, When{BookStart: b.ID})
		e.storyMailDays(def)
	}
	e.storyWorld(def, b.World)
	e.save()
	return nil
}

// storyRecap gives a book's findings to a learner who starts a later book first.
func (e *Engine) storyRecap(def *Story, b *Book) {
	st := e.prog.Story
	chapters := map[string]bool{}
	for _, c := range b.Chapters {
		chapters[c.ID] = true
	}
	for _, si := range def.Sites {
		if !chapters[si.Chapter] || si.Optional {
			continue
		}
		if st.finding(si.Finding.ID) == nil {
			st.Findings = append(st.Findings, Finding{ID: si.Finding.ID, Site: si.ID, Module: si.Finding.Module,
				At: e.now().In(e.tz).Format(time.RFC3339), Day: st.Day, Recap: true})
		}
		st.Sites = addOnce(st.Sites, si.ID)
		if si.Answers != "" {
			st.Closed = addOnce(st.Closed, si.Answers)
			st.Open = remove(st.Open, si.Answers)
		}
	}
	for _, q := range def.Questions {
		if q.Book == b.ID {
			st.Closed = addOnce(st.Closed, q.ID)
			st.Open = remove(st.Open, q.ID)
		}
	}
	st.Done = addOnce(st.Done, b.ID)
	st.Recap = addOnce(st.Recap, b.ID)
	for _, s := range def.Storms {
		if s.Book == b.ID {
			st.Pending = remove(st.Pending, s.ID)
		}
	}
}

// storyWorld asks DBCanvas to plant the world up to stage, unless it is planting already.
func (e *Engine) storyWorld(def *Story, stage string) {
	if stage == "" {
		return
	}
	if w := e.world; w != nil && w.Running {
		return
	}
	e.world = &worldRun{Stage: stage, Running: true}
	e.world.action = e.askAct(Action{Op: "world", Story: def.ID, Stage: stage})
}

// storyWorldOnArrival checks the world once when this app first meets its cluster with a
// story in progress: the stack may have been deployed again since the story began, and then
// the cluster is new and has no world. The check plants what is missing and nothing else.
func (e *Engine) storyWorldOnArrival() {
	if e.world != nil || !e.progOK || e.cat == nil || e.prog.Story == nil || e.cluster.ControlPlane == "" {
		return
	}
	if e.examRunning() || (e.lab != nil && !e.labFinished()) {
		return
	}
	def := e.storyDef()
	if def == nil {
		return
	}
	for _, b := range def.Books {
		if b.ID == e.prog.Story.Book {
			e.storyWorld(def, b.World)
			e.rev++
		}
	}
}

// worldRun is a world being planted, or how it went.
type worldRun struct {
	Stage    string   `json:"stage"`
	Running  bool     `json:"running"`
	OK       bool     `json:"ok"`
	Problems []string `json:"problems,omitempty"`
	action   string
}

func (e *Engine) askAct(a Action) string {
	a.ID = randID("a")
	e.pending[a.ID] = &a
	return a.ID
}

// siteOpen says whether a site can be entered now, and why not.
func (e *Engine) siteOpen(def *Story, si *Site) (bool, string) {
	st := e.prog.Story
	book := def.siteBook(si)
	if book != st.Book && !has(st.Done, book) {
		return false, "that site is in another book"
	}
	if has(st.Sites, si.ID) {
		return true, "" // done: it can be visited again
	}
	if si.Optional {
		// A deeper site opens with its chapter: once any site of the chapter is done.
		for _, o := range def.Sites {
			if o.Chapter == si.Chapter && !o.Optional && has(st.Sites, o.ID) {
				return true, ""
			}
		}
		return false, "open its chapter first"
	}
	if has(st.Open, si.Answers) {
		return true, ""
	}
	if has(st.Closed, si.Answers) {
		return true, ""
	}
	return false, "nothing you know yet leads there"
}

// siteEnter sets a site's lab up.
func (e *Engine) siteEnter(siteID string) error {
	def := e.storyDef()
	if def == nil {
		return errors.New("no story is running")
	}
	si := def.site(siteID)
	if si == nil {
		return fmt.Errorf("the story has no site %q", siteID)
	}
	if ok, why := e.siteOpen(def, si); !ok {
		return errors.New(why)
	}
	if f := e.prog.Story.Finale; f != nil && f.State == "running" {
		return errors.New("the night is running: finish it first")
	}
	level := ""
	if parts := strings.Split(si.TeoKnew, "/"); len(parts) == 3 {
		level = parts[2]
	}
	skill, lv := e.labLevel(si.Lab, level)
	return e.labLaunch(&labRun{ID: randID("cc"), Lab: si.Lab, Skill: skill, Level: lv, Kind: "site", State: "preflight",
		Story: def.ID, Site: si.ID})
}

// labLaunch starts a lab run that is not part of the skill map: a story site or a finale step.
func (e *Engine) labLaunch(run *labRun) error {
	if e.examRunning() {
		return errors.New("a storm is running: weather it first")
	}
	if e.lab != nil && !e.labFinished() {
		return errors.New("a site is already open: finish it or leave it first")
	}
	if !e.online() {
		return errors.New("DBCanvas has not synced lately, so the cluster cannot be reached; is the stack running?")
	}
	if e.cluster.Error != "" {
		return errors.New(e.cluster.Error)
	}
	if w := e.world; w != nil && w.Running {
		return errors.New("the world is still being planted; give it a minute")
	}
	if lp := e.prog.Labs[run.Lab]; lp != nil {
		run.Best = lp.Best
	}
	e.lab = run
	e.prog.Open = append(e.prog.Open, OpenLab{Instance: run.ID, Lab: run.Lab, Skill: run.Skill, Level: run.Level, Kind: run.Kind})
	e.save()
	if e.health != nil && e.health.OK && e.now().Sub(e.healthAt) < 10*time.Minute {
		run.State = "setup"
		e.askSetup(run)
	} else {
		e.ask("health", "", "", 0)
	}
	return nil
}

// askSetup asks DBCanvas to set a lab run up, as a story site when it is one.
func (e *Engine) askSetup(l *labRun) {
	a := Action{Op: "setup", Lab: l.Lab, Instance: l.ID, Seed: e.rng.Int63(), Story: l.Story, Site: l.Site}
	if _, t, xl := e.examCurrent(); t != nil && xl == l {
		a.Context = t.Context
	}
	e.askAct(a)
}

// sitePassed writes a site's finding and everything it sets off.
func (e *Engine) sitePassed(l *labRun) {
	def := e.storyDef()
	st := e.prog.Story
	if def == nil || st == nil {
		return
	}
	si := def.site(l.Site)
	if si == nil {
		return
	}
	now := e.now().In(e.tz).Format(time.RFC3339)
	for _, ev := range si.Evidence {
		if v, ok := l.Evidence[ev.ID]; ok {
			e.storyEvidence(Evidence{ID: ev.ID, Site: si.ID, Label: ev.Label, Value: v, At: now})
		}
	}
	first := !has(st.Sites, si.ID)
	st.Sites = addOnce(st.Sites, si.ID)
	if f := st.finding(si.Finding.ID); f != nil {
		// Confirmed again: no longer uncertain, and no longer only from the recap.
		f.Uncertain, f.Recap = false, false
	} else {
		st.Findings = append(st.Findings, Finding{ID: si.Finding.ID, Site: si.ID, Module: si.Finding.Module, At: now, Day: st.Day})
	}
	l.Finding = si.Finding.ID
	l.Verdict = si.Finding.Text
	e.event("finding", map[string]any{"story": def.ID, "site": si.ID, "finding": si.Finding.ID, "first": first, "secs": l.Secs})
	if !first {
		return
	}
	for _, q := range si.Opens {
		if !has(st.Closed, q) {
			st.Open = addOnce(st.Open, q)
		}
	}
	e.storyTrigger(def, When{Finding: si.Finding.ID})
	if si.Answers != "" && !has(st.Closed, si.Answers) {
		done := true
		for _, o := range def.Sites {
			if o.Answers == si.Answers && !has(st.Sites, o.ID) {
				done = false
			}
		}
		if done {
			st.Open = remove(st.Open, si.Answers)
			st.Closed = addOnce(st.Closed, si.Answers)
			e.event("question_closed", map[string]any{"story": def.ID, "question": si.Answers})
			e.storyTrigger(def, When{Question: si.Answers})
		}
	}
	e.storyBookDone(def)
}

// storyBookDone finishes the current book when every question it closes on is closed.
func (e *Engine) storyBookDone(def *Story) {
	st := e.prog.Story
	b := def.book(st.Book)
	if b == nil || has(st.Done, b.ID) || len(b.ClosesWhen) == 0 {
		return
	}
	// The finale's book ends with the finale, not with its questions.
	if def.Finale != nil && def.Finale.Book == b.ID {
		return
	}
	for _, q := range b.ClosesWhen {
		if !has(st.Closed, q) {
			return
		}
	}
	st.Done = addOnce(st.Done, b.ID)
	e.event("story_book_done", map[string]any{"story": def.ID, "book": b.ID, "day": st.Day})
	e.storyTrigger(def, When{BookDone: b.ID})
}

func (e *Engine) storyEvidence(ev Evidence) {
	st := e.prog.Story
	for i := range st.Evidence {
		if st.Evidence[i].ID == ev.ID {
			st.Evidence[i] = ev
			return
		}
	}
	st.Evidence = append(st.Evidence, ev)
}

func (w When) matches(x When) bool {
	return (x.Finding != "" && w.Finding == x.Finding) || (x.Question != "" && w.Question == x.Question) ||
		(x.BookStart != "" && w.BookStart == x.BookStart) || (x.BookDone != "" && w.BookDone == x.BookDone) ||
		(x.Finale != "" && w.Finale == x.Finale)
}

// storyTrigger delivers the mail, queues the storms and runs the actor sequences an event
// sets off.
func (e *Engine) storyTrigger(def *Story, x When) {
	st := e.prog.Story
	for _, m := range def.Mail {
		if m.When.matches(x) {
			e.storyDeliver(m.ID)
		}
	}
	for _, s := range def.Storms {
		if s.When.matches(x) && !has(st.Pending, s.ID) && !e.stormDone(s.ID) {
			st.Pending = append(st.Pending, s.ID)
		}
	}
	// A finale step runs its own actor sequence (FinaleStep.Actor).
	if def.Actor != nil && (x.Finale == "" || x.Finale == "won" || x.Finale == "lost") {
		for _, sq := range def.Actor.Sequences {
			if sq.When.matches(x) {
				e.askAct(Action{Op: "actor", Story: def.ID, Seq: sq.ID})
			}
		}
	}
}

func (e *Engine) stormDone(id string) bool {
	for _, s := range e.prog.Story.Storms {
		if s.ID == id {
			return true
		}
	}
	return false
}

func (e *Engine) storyDeliver(id string) {
	st := e.prog.Story
	for _, m := range st.Mail {
		if m.ID == id {
			return
		}
	}
	st.Mail = append(st.Mail, MailState{ID: id, Day: st.Day})
}

// storyMailDays delivers the mail due by today's story day.
func (e *Engine) storyMailDays(def *Story) {
	st := e.prog.Story
	for _, m := range def.Mail {
		if m.When.Day > 0 && m.When.Day <= st.Day {
			// Mail of a book not yet started waits for it.
			started := false
			for _, b := range def.Books {
				if st.Started[b.ID] != "" && m.When.Day >= b.Days[0] {
					started = true
				}
			}
			if started {
				e.storyDeliver(m.ID)
			}
		}
	}
}

// storyEndDay ends the story day: the next session is the next day.
func (e *Engine) storyEndDay() error {
	def := e.storyDef()
	st := e.prog.Story
	if def == nil || st == nil {
		return errors.New("no story is running")
	}
	if e.lab != nil && !e.labFinished() {
		return errors.New("leave the site first")
	}
	if st.Day < StoryDays {
		st.Day++
	}
	e.event("story_day", map[string]any{"story": def.ID, "day": st.Day})
	e.storyMailDays(def)
	e.save()
	return nil
}

// storyResult handles the results of the story's own actions.
func (e *Engine) storyResult(r Result, act *Action) {
	def := e.storyDef()
	switch r.Op {
	case "world":
		w := e.world
		if w == nil || w.action != r.ID {
			return
		}
		w.Running, w.OK = false, r.OK
		if r.Health != nil {
			w.Problems = r.Health.Problems
		}
		if r.Error != "" {
			w.Problems = append(w.Problems, r.Error)
		}
		if r.OK && e.prog.Story != nil {
			e.prog.Story.World = act.Stage
			e.save()
		}
	case "actor":
		if e.prog.Story == nil {
			return
		}
		run := ActorRun{ID: act.Seq, At: e.now().In(e.tz).Format(time.RFC3339), Requests: r.Actor, Error: r.Error}
		for _, q := range r.Actor {
			if !q.Allowed {
				run.Denied = true
			}
		}
		e.prog.Story.Actor = append(e.prog.Story.Actor, run)
		// Every request is evidence for the account.
		for i, q := range r.Actor {
			verdict := "allowed"
			if !q.Allowed {
				verdict = "denied"
			}
			e.storyEvidence(Evidence{ID: fmt.Sprintf("audit-%s-%d", act.Seq, i), Label: fmt.Sprintf("audit · %s · %s %s · %s", def.Actor.User, q.Verb, q.Object, verdict),
				Value: q.Output, At: q.At})
		}
		e.event("actor", map[string]any{"story": act.Story, "seq": act.Seq, "denied": run.Denied})
		e.save()
	case "cleanup":
		// Nothing to record: the finale already has its outcome.
	}
}

// ---------------------------------------------------------------- the learner's words, mail, claims

func (e *Engine) storyWords(findingID, text string) error {
	st := e.prog.Story
	if st == nil {
		return errors.New("no story is running")
	}
	f := st.finding(findingID)
	if f == nil {
		return errors.New("that finding is not in your log")
	}
	f.Own = trim(strings.TrimSpace(text), 400)
	e.save()
	return nil
}

func (e *Engine) storyMailRead(id string) error {
	st := e.prog.Story
	if st == nil {
		return errors.New("no story is running")
	}
	for i := range st.Mail {
		if st.Mail[i].ID == id {
			st.Mail[i].Read = true
			e.save()
			return nil
		}
	}
	return errors.New("no such mail")
}

func (e *Engine) storyClaim(m Move) error {
	st := e.prog.Story
	if st == nil {
		return errors.New("no story is running")
	}
	find := func(id string) int {
		for i := range st.Claims {
			if st.Claims[i].ID == id {
				return i
			}
		}
		return -1
	}
	switch m.Kind {
	case "add":
		text := trim(strings.TrimSpace(m.Answer), 600)
		if text == "" {
			return errors.New("a claim needs words")
		}
		st.Claims = append(st.Claims, Claim{ID: randID("cl"), Text: text})
	case "edit":
		i := find(m.Card)
		if i < 0 {
			return errors.New("no such claim")
		}
		st.Claims[i].Text = trim(strings.TrimSpace(m.Answer), 600)
	case "delete":
		i := find(m.Card)
		if i < 0 {
			return errors.New("no such claim")
		}
		st.Claims = append(st.Claims[:i], st.Claims[i+1:]...)
	case "pin", "unpin":
		i := find(m.Card)
		if i < 0 {
			return errors.New("no such claim")
		}
		found := false
		for _, ev := range st.Evidence {
			if ev.ID == m.Note {
				found = true
			}
		}
		if !found {
			return errors.New("no such evidence")
		}
		if m.Kind == "pin" {
			st.Claims[i].Pins = addOnce(st.Claims[i].Pins, m.Note)
		} else {
			st.Claims[i].Pins = remove(st.Claims[i].Pins, m.Note)
		}
	default:
		return errors.New("a claim is added, edited, deleted, pinned or unpinned")
	}
	e.save()
	return nil
}

// storyCard marks findings uncertain when a card of their module is missed, and certain
// again when it is answered right.
func (e *Engine) storyCard(cardID string, ok bool) {
	st := e.prog.Story
	ref, found := e.ix.cards[cardID]
	if st == nil || !found {
		return
	}
	s := e.ix.skills[ref.skill]
	if s == nil {
		return
	}
	for i := range st.Findings {
		f := &st.Findings[i]
		if f.Module == s.Module && !f.Recap {
			f.Uncertain = !ok
		}
	}
}

// ---------------------------------------------------------------- storms

func (e *Engine) stormStart(id string) error {
	def := e.storyDef()
	st := e.prog.Story
	if def == nil || st == nil {
		return errors.New("no story is running")
	}
	if !has(st.Pending, id) && !e.stormDone(id) && !has(st.Done, st.Book) {
		return errors.New("that storm has not come yet")
	}
	var storm *Storm
	for i := range def.Storms {
		if def.Storms[i].ID == id {
			storm = &def.Storms[i]
		}
	}
	if storm == nil {
		return fmt.Errorf("no storm %q", id)
	}
	var tasks []examTask
	for _, t := range storm.Tickets {
		skill, level := e.labLevel(t.Lab, "")
		lab := e.ix.labs[t.Lab]
		if lab == nil {
			continue
		}
		weight := int(math.Ceil(float64(lab.TargetTime) / 60))
		if weight > examMaxWeight {
			weight = examMaxWeight
		}
		tasks = append(tasks, examTask{Lab: t.Lab, Skill: skill, Level: level, Title: firstNonEmpty(t.Title, lab.Title), Weight: max(1, weight), State: "pending"})
	}
	factor := storm.Factor
	if factor == 0 {
		factor = 1.5
	}
	return e.examStartTasks(tasks, factor, "storm", id)
}

// stormFinished records a weathered storm.
func (e *Engine) stormFinished(x *examRun) {
	def := e.storyDef()
	st := e.prog.Story
	if def == nil || st == nil {
		return
	}
	handled := 0
	for _, t := range x.Tasks {
		if t.State == "passed" {
			handled++
		}
	}
	first := !e.stormDone(x.Storm)
	st.Storms = append(st.Storms, StormState{ID: x.Storm, At: e.now().In(e.tz).Format(time.RFC3339), Handled: handled, Tickets: len(x.Tasks), Score: x.Score})
	st.Pending = remove(st.Pending, x.Storm)
	if !first {
		return
	}
	for _, s := range def.Storms {
		if s.ID == x.Storm && s.Finding.ID != "" && st.finding(s.Finding.ID) == nil {
			st.Findings = append(st.Findings, Finding{ID: s.Finding.ID, Module: s.Finding.Module, At: e.now().In(e.tz).Format(time.RFC3339), Day: st.Day})
			e.storyTrigger(def, When{Finding: s.Finding.ID})
		}
	}
}

// ---------------------------------------------------------------- the finale

// finaleOpen says whether the finale can start.
func (e *Engine) finaleOpen(def *Story) bool {
	st := e.prog.Story
	return def != nil && def.Finale != nil && st != nil && st.Book == def.Finale.Book && has(st.Closed, def.Finale.Opens)
}

func (e *Engine) finaleStart() error {
	def := e.storyDef()
	st := e.prog.Story
	if !e.finaleOpen(def) {
		return errors.New("the night has not come yet")
	}
	if f := st.Finale; f != nil && f.State == "running" {
		return errors.New("the night is already running")
	}
	if e.lab != nil && !e.labFinished() {
		return errors.New("leave the site first")
	}
	fin := def.Finale
	factor := fin.Factor
	if factor == 0 {
		factor = 2
	}
	limit := 0
	for _, s := range fin.Steps {
		if l := e.ix.labs[s.Lab]; l != nil {
			limit += l.TargetTime
		}
	}
	attempt := 1
	if st.Finale != nil {
		attempt = st.Finale.Attempt + 1
	}
	st.Finale = &FinaleState{Attempt: attempt, State: "running", Started: e.now(), Limit: int(float64(limit) * factor)}
	if st.Day < StoryDays {
		st.Day = StoryDays
	}
	e.event("finale_start", map[string]any{"story": def.ID, "attempt": attempt, "limit": st.Finale.Limit})
	e.save()
	return e.finaleLaunch()
}

// finaleLaunch sets up the current step.
func (e *Engine) finaleLaunch() error {
	def := e.storyDef()
	f := e.prog.Story.Finale
	step := def.Finale.Steps[f.Step]
	skill, level := e.labLevel(step.Lab, "")
	run := &labRun{ID: randID("cc"), Lab: step.Lab, Skill: skill, Level: level, Kind: "finale", State: "preflight",
		Story: def.ID, Site: step.ID}
	f.Instances = append(f.Instances, run.ID)
	return e.labLaunch(run)
}

// finaleLeft is the real time the night has left, in seconds.
func (e *Engine) finaleLeft() int {
	f := e.prog.Story.Finale
	return f.Limit - int(e.now().Sub(f.Started).Seconds())
}

// finaleClock maps the time used onto the night's clock (21:10 to 00:00, say).
func (e *Engine) finaleClock(def *Story) string {
	f := e.prog.Story.Finale
	start, err1 := time.Parse("15:04", def.Finale.StartClock)
	end, err2 := time.Parse("15:04", def.Finale.EndClock)
	if err1 != nil || err2 != nil || f.Limit <= 0 {
		return ""
	}
	if end.Before(start) || end.Equal(start) {
		end = end.Add(24 * time.Hour)
	}
	used := float64(e.now().Sub(f.Started).Seconds())
	if f.State != "running" && !f.Ended.IsZero() {
		used = f.Ended.Sub(f.Started).Seconds()
	}
	frac := math.Min(1, used/float64(f.Limit))
	return start.Add(time.Duration(frac * float64(end.Sub(start)))).Format("15:04")
}

// finaleStepPassed moves the night on. The steps' labs stay on the cluster until it ends.
func (e *Engine) finaleStepPassed(l *labRun) {
	def := e.storyDef()
	st := e.prog.Story
	f := st.Finale
	if def == nil || f == nil || f.State != "running" {
		return
	}
	step := def.Finale.Steps[f.Step]
	now := e.now().In(e.tz).Format(time.RFC3339)
	for _, ev := range step.Evidence {
		if v, ok := l.Evidence[ev.ID]; ok {
			e.storyEvidence(Evidence{ID: ev.ID, Site: step.ID, Label: ev.Label, Value: v, At: now})
		}
	}
	l.Verdict = step.Narration
	if step.Actor != "" {
		e.askAct(Action{Op: "actor", Story: def.ID, Seq: step.Actor})
	}
	e.storyTrigger(def, When{Finale: step.ID})
	e.event("finale_step", map[string]any{"story": def.ID, "step": step.ID, "secs": l.Secs})
	f.Step++
	if f.Step >= len(def.Finale.Steps) {
		e.finaleEnd("won", "")
	}
}

// finaleNext opens the next step, once the learner has read the last one's outcome.
func (e *Engine) finaleNext() error {
	f := e.prog.Story.Finale
	if f == nil || f.State != "running" {
		return errors.New("the night is not running")
	}
	if e.lab != nil && !e.labFinished() {
		return errors.New("this step is not done yet")
	}
	e.lab = nil
	return e.finaleLaunch()
}

// finaleEnd ends the night: every step's lab is reset and the story's cleanup runs.
func (e *Engine) finaleEnd(state, why string) {
	def := e.storyDef()
	st := e.prog.Story
	f := st.Finale
	if f == nil || f.State != "running" {
		return
	}
	f.State, f.Ended, f.Why = state, e.now(), why
	if l := e.lab; l != nil && l.Kind == "finale" && !e.labFinished() {
		l.State, l.Checking = "failed", false
		l.Verdict = why
	}
	for i := len(f.Instances) - 1; i >= 0; i-- {
		e.ask("reset", "", f.Instances[i], 0)
	}
	e.askAct(Action{Op: "cleanup", Story: def.ID})
	e.event("finale", map[string]any{"story": def.ID, "attempt": f.Attempt, "state": state})
	e.storyTrigger(def, When{Finale: state})
	if state == "won" {
		st.Done = addOnce(st.Done, def.Finale.Book)
		st.Closed = addOnce(st.Closed, "finale")
		if st.Day < StoryDays+1 {
			st.Day = StoryDays + 1
		}
	}
	e.save()
}

// finaleTick ends the night when its time is up.
func (e *Engine) finaleTick() {
	st := e.prog.Story
	if st == nil || st.Finale == nil || st.Finale.State != "running" {
		return
	}
	if e.finaleLeft() <= 0 {
		e.rev++
		e.finaleEnd("lost", "Midnight. The cage goes dark with relay still on the old cluster.")
	}
}

// ---------------------------------------------------------------- the view

// StoryView is the story as the page shows it: the learner's state, plus what follows.
type StoryView struct {
	State      *StoryState       `json:"state"`
	Sites      map[string]string `json:"sites"`     // site → done | open | locked
	Why        map[string]string `json:"why"`       // site → why it is locked
	Questions  map[string]string `json:"questions"` // question → open | closed
	BookDone   bool              `json:"bookDone"`
	Finale     string            `json:"finale"` // locked | open | running | won | lost
	Clock      string            `json:"clock,omitempty"`
	Left       int               `json:"left,omitempty"`
	World      *worldRun         `json:"world,omitempty"`
	Unread     int               `json:"unread"`
	NextBook   string            `json:"nextBook,omitempty"`
	LeaseLeft  int               `json:"leaseLeft"`
	Nodes      map[string]string `json:"nodes"` // real node name → story name
	Uncertain  int               `json:"uncertain"`
	Pending    []string          `json:"pending,omitempty"`
	FindingsOf map[string]string `json:"-"`
}

func (e *Engine) storyView() *StoryView {
	def := e.storyDef()
	st := e.prog.Story
	if def == nil || st == nil {
		return nil
	}
	v := &StoryView{State: st, Sites: map[string]string{}, Why: map[string]string{}, Questions: map[string]string{},
		World: e.world, Nodes: map[string]string{}, Pending: st.Pending}
	for i := range def.Sites {
		si := &def.Sites[i]
		switch ok, why := e.siteOpen(def, si); {
		case has(st.Sites, si.ID):
			v.Sites[si.ID] = "done"
		case ok:
			v.Sites[si.ID] = "open"
		default:
			v.Sites[si.ID], v.Why[si.ID] = "locked", why
		}
	}
	for _, q := range st.Open {
		v.Questions[q] = "open"
	}
	for _, q := range st.Closed {
		v.Questions[q] = "closed"
	}
	v.BookDone = has(st.Done, st.Book)
	v.Finale = "locked"
	if def.Finale != nil {
		if e.finaleOpen(def) {
			v.Finale = "open"
		}
		if f := st.Finale; f != nil {
			if f.State == "running" {
				v.Finale = "running"
				v.Left = max(0, e.finaleLeft())
			} else {
				v.Finale = f.State
			}
			v.Clock = e.finaleClock(def)
		}
	}
	for _, m := range st.Mail {
		if !m.Read {
			v.Unread++
		}
	}
	if v.BookDone {
		if i := def.bookIndex(st.Book); i >= 0 && i+1 < len(def.Books) {
			v.NextBook = def.Books[i+1].ID
		}
	}
	v.LeaseLeft = max(0, StoryDays-st.Day)
	if def.Nodes != nil {
		if n := def.Nodes["control_plane"]; n != "" && e.cluster.ControlPlane != "" {
			v.Nodes[e.cluster.ControlPlane] = n
		}
		for i, w := range e.cluster.Workers {
			if n := def.Nodes[fmt.Sprintf("worker%d", i+1)]; n != "" {
				v.Nodes[w] = n
			}
		}
	}
	for _, f := range st.Findings {
		if f.Uncertain {
			v.Uncertain++
		}
	}
	sort.Strings(v.Pending)
	return v
}
