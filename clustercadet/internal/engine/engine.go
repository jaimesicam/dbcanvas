package engine

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	mrand "math/rand"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Engine holds one learner's session. All of its state is in memory except the progress,
// which goes to DBCanvas on every sync until DBCanvas says it has written it.
type Engine struct {
	mu  sync.Mutex
	now func() time.Time
	rng *mrand.Rand

	stack    Stack
	nodes    []Node
	cluster  Cluster
	tz       *time.Location
	lastSync time.Time
	viewer   time.Time // the page last polled

	cat      *Catalog
	catHash  string
	catErrs  []string
	ix       *index
	prog     *Progress
	progOK   bool
	progErr  string
	savedRev int64

	pending  map[string]*Action // asked for, no final result yet
	ack      []string
	events   []json.RawMessage
	eventSeq int64

	lab      *labRun
	health   *Health
	healthAt time.Time
	gate     *gateRun
	memo     *memoRun
	review   *reviewRun
	exam     *examRun
	repair   *Repair
	feedback *Feedback
	world    *worldRun
	audit    []string
	// ex is the lesson exercise on the cluster (beside any lab), exWaitFor the reset of the
	// last one it waits for; drills is the drill set in progress.
	ex        *labRun
	exWaitFor string
	drills    *drillRun
	rev       int // bumped on every change the page should redraw for
}

// Feedback is the answer to the learner's last typed card.
type Feedback struct {
	// Mode is where the card was asked (memo, gate or review), so no other page shows it.
	Mode    string `json:"mode"`
	Skill   string `json:"skill,omitempty"`
	Level   string `json:"level,omitempty"`
	Card    string `json:"card"`
	OK      bool   `json:"ok"`
	Typed   string `json:"typed"`
	Answer  string `json:"answer"`
	Source  string `json:"source"`
	Message string `json:"message,omitempty"`
}

// Repair is a Reset to base or a Re-initialize in progress, or its outcome.
type Repair struct {
	Kind    string  `json:"kind"` // base | reinit
	Running bool    `json:"running"`
	OK      bool    `json:"ok"`
	Health  *Health `json:"health,omitempty"`
	Error   string  `json:"error,omitempty"`
	action  string
}

type labRun struct {
	ID       string          `json:"id"`
	Lab      string          `json:"lab"`
	Skill    string          `json:"skill"`
	Level    string          `json:"level"`
	Kind     string          `json:"kind"`  // guided | gate | review
	State    string          `json:"state"` // preflight | setup | ready | passed | failed | blocked | error
	View     *LabView        `json:"view,omitempty"`
	Checks   []CheckResult   `json:"checks,omitempty"`
	Checking bool            `json:"checking"`
	Seen     map[string]bool `json:"seen,omitempty"` // Result.Seen of the last check
	Health   *Health         `json:"health,omitempty"`
	Error    string          `json:"error,omitempty"`
	Hints    int             `json:"hints"`
	Started  time.Time       `json:"started"`
	Secs     int             `json:"secs"`
	Best     int             `json:"best,omitempty"`
	Verdict  string          `json:"verdict,omitempty"`
	Resetted bool            `json:"resetted"`
	// Shown says the solution of an exercise was shown.
	Shown bool `json:"shown,omitempty"`
	// Story and Site make the run a story site (or a finale step); Finding is what it wrote,
	// Evidence what it read off the cluster.
	Story    string            `json:"story,omitempty"`
	Site     string            `json:"site,omitempty"`
	Finding  string            `json:"finding,omitempty"`
	Evidence map[string]string `json:"evidence,omitempty"`

	checkAction string
	lastCheck   time.Time
	passive     bool
	// Step is the sub-step (1-based) the learner asked to check, 0 for the whole lab; a failed
	// step check records only that step's checks as failed.
	Step int `json:"step,omitempty"`
}

type gateRun struct {
	Skill    string   `json:"skill"`
	Level    string   `json:"level"`
	Phase    string   `json:"phase"` // recall | fix | concepts | lab | passed | failed
	Cards    []string `json:"cards"`
	Idx      int      `json:"idx"`
	Correct  int      `json:"correct"`
	Missed   []string `json:"missed,omitempty"`
	Fix      []string `json:"fix,omitempty"`
	Concepts []int    `json:"concepts,omitempty"`
	CIdx     int      `json:"cidx"`
	Recall   float64  `json:"recall"`
	Failed   string   `json:"failed,omitempty"`
	Why      string   `json:"why,omitempty"`
}

type memoRun struct {
	Skill string `json:"skill"`
	Level string `json:"level"`
	Card  string `json:"card"`
	last  string
	// practice is a run over cards that are all memorized already: each is asked until
	// typed right once, and no streak or stage changes.
	practice bool
	queue    []string
}

type reviewRun struct {
	Cards []string `json:"cards"`
	Idx   int      `json:"idx"`
	Done  int      `json:"done"`
	wrong map[string]bool
}

// New returns an engine waiting for its first sync.
func New() *Engine {
	// Event numbers start from the clock, so a restarted app never reuses one DBCanvas has
	// already acknowledged.
	return &Engine{now: time.Now, rng: mrand.New(mrand.NewSource(time.Now().UnixNano())), tz: time.UTC,
		pending: map[string]*Action{}, prog: newProgress(), ix: newIndex(nil, ""), eventSeq: time.Now().UnixMilli() * 1000}
}

func (e *Engine) today() time.Time {
	t := e.now().In(e.tz)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func (e *Engine) day() string { return e.today().Format("2006-01-02") }

func randID(prefix string) string {
	b := make([]byte, 5)
	rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func itoa(n int) string { return strconv.Itoa(n) }

func join(s []string, sep string) string { return strings.Join(s, sep) }

// ---------------------------------------------------------------- sync

// Sync takes what DBCanvas posts and answers with what the app wants done.
func (e *Engine) Sync(req SyncRequest) SyncResponse {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lastSync = e.now()
	e.stack, e.nodes, e.cluster = req.Stack, req.Nodes, req.Cluster
	e.tz = time.FixedZone("dbcanvas", req.TZOffset)
	e.catErrs = req.CatalogErrors
	var resp SyncResponse
	if req.Catalog != nil {
		e.cat, e.catHash = req.Catalog, req.CatalogHash
		e.reindex()
		e.rev++
	} else if req.CatalogHash != e.catHash {
		resp.NeedCatalog = true
	}
	if !e.progOK {
		if req.Progress != nil {
			p, err := parseProgress(req.Progress)
			if err != nil {
				e.progErr = "progress.json could not be read (" + err.Error() + "); starting fresh, and the old file is kept as a backup by DBCanvas"
			}
			if req.ProgressError != "" {
				e.progErr = req.ProgressError
			}
			e.prog, e.progOK, e.savedRev = p, true, p.Rev
			e.reindex()
			e.rev++
		} else {
			resp.NeedProgress = true
		}
	}
	if req.ProgressRev > e.savedRev {
		e.savedRev = req.ProgressRev
	}
	// A newer progress.json than this app's own was written by another Cluster Cadet on the
	// same profile (or restored by hand): load it rather than writing over it.
	if e.progOK && req.ProgressRev > e.prog.Rev && req.Progress == nil {
		e.progOK = false
		resp.NeedProgress = true
	}
	// Events DBCanvas has appended are dropped.
	keep := e.events[:0]
	for _, ev := range e.events {
		var s struct {
			Seq int64 `json:"seq"`
		}
		json.Unmarshal(ev, &s)
		if s.Seq > req.EventsAck {
			keep = append(keep, ev)
		}
	}
	e.events = keep

	for _, r := range req.Results {
		e.result(r)
	}
	e.storyWorldOnArrival()
	resp.Ack = e.ack
	e.ack = nil
	ids := make([]string, 0, len(e.pending))
	for id := range e.pending {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		resp.Actions = append(resp.Actions, *e.pending[id])
	}
	if e.progOK && e.prog.Rev > e.savedRev {
		resp.Progress, resp.ProgressRev = e.prog.marshal(), e.prog.Rev
	}
	resp.Events = append(resp.Events, e.events...)
	resp.Active = []string{}
	if e.progOK {
		for _, o := range e.prog.Open {
			resp.Active = append(resp.Active, o.Instance)
		}
	} else {
		// Until progress is loaded the app cannot know what it owns: claim everything.
		resp.Active = nil
	}
	resp.Soon = e.now().Sub(e.viewer) < 15*time.Second || len(e.pending) > 0
	return resp
}

// reindex rebuilds the lookups after the catalog or the progress changed, and marks for
// refresh any mastered level whose know-by-heart answers changed since it was mastered.
func (e *Engine) reindex() {
	e.ix = newIndex(e.cat, e.prog.Track)
	if e.cat == nil || !e.progOK {
		return
	}
	changed := false
	for _, p := range e.cat.Packs {
		ps := e.prog.Packs[p.ID]
		if ps == nil {
			ps = &PackState{}
			e.prog.Packs[p.ID] = ps
		}
		if ps.ContentVersion == p.Version {
			continue
		}
		// A rewritten level that was mastered stays mastered: its new cards come up with
		// today's reviews, and its page says what is new.
		for _, s := range p.Skills {
			for lv, l := range s.Levels {
				st := e.prog.level(s.ID, lv)
				if st == nil || !masteredStatus(st.Status) || l == nil {
					continue
				}
				if h := cardsHash(l); st.CardsHash != "" && st.CardsHash != h {
					e.newCards(s.ID, lv, l, st)
					st.CardsHash, st.NewContent = h, true
				}
				if h := lessonHash(l); h != "" && st.LessonHash != h {
					if st.LessonHash != "" || len(l.Lesson) > 0 {
						st.NewContent = true
					}
					st.LessonHash = h
				}
			}
		}
		ps.ContentVersion = p.Version
		changed = true
	}
	if e.settleStages() {
		changed = true
	}
	if changed {
		e.save()
	}
}

// settleStages moves a level in progress off a stage it has nothing left to do on: every
// card already typed right twice at Memorize, or the guided lab already passed at Guided.
// Progress saved by an earlier engine can be parked there after a failed gate.
func (e *Engine) settleStages() bool {
	changed := false
	for id, s := range e.ix.skills {
		for lv, l := range s.Levels {
			ls := e.prog.level(id, lv)
			if ls == nil || l == nil || masteredStatus(ls.Status) {
				continue
			}
			st := ls.Stage
			if st == StageMemorize && e.memorized(id, lv, l) {
				st = e.stageAfter(id, lv, l, ls, StageMemorize)
			}
			if st == StageGuided && (ls.GuidedPassed || l.Labs.Guided == "") {
				st = StageGate
			}
			if st != ls.Stage {
				ls.Stage, changed = st, true
			}
		}
	}
	return changed
}

// lessonHash identifies a level's lesson; "" when it has none.
func lessonHash(l *Level) string {
	if len(l.Lesson) == 0 {
		return ""
	}
	raw, _ := json.Marshal(l.Lesson)
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:6])
}

// cardsHash identifies a level's know-by-heart answers.
func cardsHash(l *Level) string {
	h := sha256.New()
	for _, c := range l.KnowByHeart {
		fmt.Fprintf(h, "%s=%s\n", c.ID, c.Answer)
	}
	return hex.EncodeToString(h.Sum(nil)[:6])
}

func (e *Engine) save() {
	// Revisions follow the clock (milliseconds), so the newest write of two apps on one
	// profile is the one kept.
	e.prog.Rev = max(e.prog.Rev+1, e.now().UnixMilli())
	e.prog.UpdatedAt = e.now().In(e.tz).Format(time.RFC3339)
	e.rev++
}

// event queues one line for attempts.jsonl.
func (e *Engine) event(kind string, fields map[string]any) {
	e.eventSeq++
	fields["seq"] = e.eventSeq
	fields["at"] = e.now().In(e.tz).Format(time.RFC3339)
	fields["type"] = kind
	raw, _ := json.Marshal(fields)
	e.events = append(e.events, raw)
	if len(e.events) > 5000 {
		e.events = e.events[len(e.events)-5000:]
	}
}

func (e *Engine) ask(op, lab, instance string, seed int64) string {
	id := randID("a")
	e.pending[id] = &Action{ID: id, Op: op, Lab: lab, Instance: instance, Seed: seed}
	return id
}

// result takes one action's result from DBCanvas.
func (e *Engine) result(r Result) {
	act := e.pending[r.ID]
	if !r.Done {
		return
	}
	e.ack = append(e.ack, r.ID)
	if act == nil {
		return
	}
	delete(e.pending, r.ID)
	e.rev++
	l := e.lab
	if act.Instance != "" && e.exResult(r, act) {
		return
	}
	if act.Instance != "" && e.examResult(r, act) {
		return
	}
	switch r.Op {
	case "health":
		h := r.Health
		if h == nil {
			h = &Health{OK: r.OK}
			if r.Error != "" {
				h.Problems = []string{r.Error}
			}
		}
		e.health, e.healthAt = h, e.now()
		if l != nil && l.State == "preflight" {
			if h.OK {
				l.State = "setup"
				e.askSetup(l)
			} else {
				l.State, l.Health = "blocked", h
			}
		}
	case "setup":
		if l == nil || l.ID != act.Instance {
			return
		}
		if l.State != "setup" {
			// Given up (or the night ended) while it was being set up: its reset is asked.
			return
		}
		if !r.OK || r.Lab == nil {
			l.State, l.Error = "error", firstNonEmpty(r.Error, "the lab could not be set up")
			e.ask("reset", l.Lab, l.ID, 0)
			return
		}
		l.State, l.View, l.Started = "ready", r.Lab, e.now()
		for _, n := range r.Lab.Checks {
			l.Checks = append(l.Checks, CheckResult{Name: n})
		}
	case "check":
		if l == nil || l.ID != act.Instance || l.State != "ready" {
			return
		}
		l.Checking = false
		stepOnly := len(act.Checks) > 0
		if stepOnly {
			// Only the step's checks ran: update those, keep the others as they were.
			byName := map[string]CheckResult{}
			for _, c := range r.Checks {
				byName[c.Name] = c
			}
			for i := range l.Checks {
				if c, ok := byName[l.Checks[i].Name]; ok {
					l.Checks[i] = c
				}
			}
		} else if len(r.Checks) > 0 {
			l.Checks = r.Checks
		}
		if r.Seen != nil {
			l.Seen = r.Seen
		}
		if r.Error != "" && len(r.Checks) == 0 {
			l.Error = r.Error
		} else {
			l.Error = ""
		}
		if r.OK && r.Evidence != nil {
			l.Evidence = r.Evidence
		}
		if r.OK && !stepOnly {
			e.labPassed(l)
		} else if stepOnly {
			if f := failedNames(r.Checks); len(f) > 0 {
				e.event("lab_check", map[string]any{"lab": l.Lab, "skill": l.Skill, "level": l.Level, "kind": l.Kind, "ok": false, "failed": f, "step": l.Step})
			}
		} else if !l.passive {
			e.event("lab_check", map[string]any{"lab": l.Lab, "skill": l.Skill, "level": l.Level, "kind": l.Kind, "ok": false, "failed": stepFailed(l, r.Checks), "step": l.Step})
		}
	case "repair":
		rp := e.repair
		if rp == nil || rp.action != r.ID {
			return
		}
		rp.Running, rp.OK, rp.Health, rp.Error = false, r.OK, r.Health, r.Error
		if r.Health != nil {
			e.health, e.healthAt = r.Health, e.now()
		}
		e.event("repair", map[string]any{"kind": rp.Kind, "ok": r.OK})
		// A lab that was waiting on the cluster tries again.
		if r.OK && l != nil && l.State == "blocked" {
			l.State, l.Health = "preflight", nil
			e.ask("health", "", "", 0)
		}
	case "reset":
		e.closeOpen(act.Instance)
		if l != nil && l.ID == act.Instance {
			l.Resetted = true
		}
	case "world", "actor", "cleanup":
		e.storyResult(r, act)
	case "audit":
		e.audit = r.Lines
	}
}

func allOK(cs []CheckResult) bool {
	if len(cs) == 0 {
		return false
	}
	for _, c := range cs {
		if !c.OK {
			return false
		}
	}
	return true
}

func failedNames(cs []CheckResult) []string {
	var out []string
	for _, c := range cs {
		if !c.OK {
			out = append(out, c.Name)
		}
	}
	return out
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

func (e *Engine) closeOpen(instance string) {
	out := e.prog.Open[:0]
	for _, o := range e.prog.Open {
		if o.Instance != instance {
			out = append(out, o)
		}
	}
	if len(out) != len(e.prog.Open) {
		e.prog.Open = out
		e.save()
	}
}

// Tick runs the passive check of a lab in progress while the page is open.
func (e *Engine) Tick() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.examTick()
	e.finaleTick()
	// An exercise is checked as the learner works too, so it passes the moment it is done.
	if x := e.ex; x != nil && x.State == "ready" && !x.Checking && e.now().Sub(e.viewer) < 15*time.Second &&
		e.now().Sub(x.lastCheck) >= 8*time.Second && e.now().Sub(x.Started) >= 8*time.Second {
		x.lastCheck, x.Checking, x.passive = e.now(), true, true
		x.checkAction = e.ask("check", x.Lab, x.ID, 0)
	}
	l := e.lab
	if l == nil || l.Kind == "exam" || l.State != "ready" || l.Checking {
		return
	}
	if e.now().Sub(e.viewer) > 15*time.Second || e.now().Sub(l.lastCheck) < 8*time.Second || e.now().Sub(l.Started) < 8*time.Second {
		return
	}
	l.lastCheck, l.Checking, l.passive = e.now(), true, true
	l.checkAction = e.ask("check", l.Lab, l.ID, 0)
}

// Online says whether DBCanvas synced lately.
func (e *Engine) online() bool {
	return !e.lastSync.IsZero() && e.now().Sub(e.lastSync) < 20*time.Second
}

// ---------------------------------------------------------------- moves

// Move is one thing the learner does on the page.
type Move struct {
	Do     string   `json:"do"`
	Skill  string   `json:"skill"`
	Level  string   `json:"level"`
	Stage  string   `json:"stage"`
	Kind   string   `json:"kind"`
	Answer string   `json:"answer"`
	Option int      `json:"option"`
	Card   string   `json:"card"`
	Note   string   `json:"note"`
	Rating string   `json:"rating"`
	Track  string   `json:"track"`
	Lines  []string `json:"lines"`
	// Goal and Motion are the settings move's values.
	Goal   int    `json:"goal"`
	Motion string `json:"motion"`
	// Step is the lab sub-step "Check this step" names (1-based), 0 for the whole lab.
	Step int `json:"step"`
	// The story's moves name a mode, a story, a book, a site, a finding or a storm.
	Mode  string `json:"mode"`
	Story string `json:"story"`
	Book  string `json:"book"`
	Site  string `json:"site"`
	ID    string `json:"id"`
	Text  string `json:"text"`
}

var errNotReady = errors.New("Cluster Cadet is waiting for DBCanvas to send the content packs and your progress")

// Act applies one move and returns what the page should show about it.
func (e *Engine) Act(m Move) (any, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.rev++
	if e.cat == nil || !e.progOK {
		if m.Do != "health-check" {
			return nil, errNotReady
		}
	}
	switch m.Do {
	case "open":
		return nil, e.open(m.Skill, m.Level)
	case "stage":
		return nil, e.setStage(m.Skill, m.Level, m.Stage)
	case "learn-done":
		return nil, e.learnDone(m.Skill, m.Level)
	case "memo-start":
		return nil, e.memoStart(m.Skill, m.Level)
	case "memo-answer":
		return e.memoAnswer(m.Answer)
	case "lab-start":
		return nil, e.labStart(m.Skill, m.Level, firstNonEmpty(m.Kind, "guided"))
	case "lab-check":
		return nil, e.labCheck(m.Step)
	case "lab-hint":
		return e.labHint()
	case "lab-giveup":
		return nil, e.labGiveUp()
	case "lab-close":
		return nil, e.labClose()
	case "gate-start":
		return nil, e.gateStart(m.Skill, m.Level)
	case "test-out":
		return nil, e.testOut(m.Skill, m.Level)
	case "gate-answer":
		return e.gateAnswer(m.Answer)
	case "gate-concept":
		return e.gateConcept(m.Option)
	case "memo-close":
		// A finished run is put away, so the level shows the stage it is on.
		if e.memo != nil && e.memo.Card == "" {
			e.memo = nil
			e.dropFeedback("memo")
		}
		return nil, nil
	case "gate-close":
		e.gate = nil
		e.dropFeedback("gate")
		// The gate's lab, once over, goes with it.
		if l := e.lab; l != nil && l.Kind == "gate" && e.labFinished() {
			e.labClose()
		}
		return nil, nil
	case "section":
		return nil, e.section(m)
	case "seen-new":
		if st := e.prog.level(m.Skill, m.Level); st != nil && st.NewContent {
			st.NewContent = false
			e.save()
		}
		return nil, nil
	case "ex-start":
		return nil, e.exStart(m.ID)
	case "ex-check":
		return nil, e.exCheck()
	case "ex-hint":
		return e.exHint()
	case "ex-show":
		return nil, e.exShow()
	case "ex-close":
		return nil, e.exClose()
	case "drill-set":
		return nil, e.drillSet(m.Mode, m.Text)
	case "drill-next":
		return nil, e.drillNext()
	case "drill-end":
		return nil, e.drillEnd()
	case "review-start":
		return nil, e.reviewStart(m.Kind == "ten")
	case "review-answer":
		return e.reviewAnswer(m.Answer)
	case "review-close":
		e.review, e.feedback = nil, nil
		return nil, nil
	case "repair":
		if m.Kind != "base" && m.Kind != "reinit" {
			return nil, fmt.Errorf("repair is base or reinit")
		}
		if e.lab != nil && e.lab.State == "ready" && e.lab.Kind != "exam" {
			return nil, errors.New("give up the running lab first")
		}
		if e.repair != nil && e.repair.Running {
			return nil, errors.New("a repair is already running")
		}
		if !e.online() {
			return nil, errors.New("DBCanvas has not synced lately; is the stack running?")
		}
		e.repair = &Repair{Kind: m.Kind, Running: true}
		e.repair.action = e.ask("repair", m.Kind, "", 0)
		return nil, nil
	case "repair-close":
		if e.repair != nil && !e.repair.Running {
			e.repair = nil
		}
		return nil, nil
	case "health-check":
		if e.lab != nil && (e.lab.State == "blocked") {
			e.lab.State = "preflight"
			e.lab.Health = nil
		}
		e.ask("health", "", "", 0)
		return nil, nil
	case "report":
		e.event("report", map[string]any{"skill": m.Skill, "level": m.Level, "card": m.Card, "note": trim(m.Note, 2000)})
		return nil, nil
	case "history":
		// The commands typed during a lab, for the attempts log (Card names the lab).
		lines := m.Lines
		if len(lines) > 200 {
			lines = lines[len(lines)-200:]
		}
		for i := range lines {
			lines[i] = trim(lines[i], 500)
		}
		e.event("history", map[string]any{"skill": m.Skill, "level": m.Level, "lab": m.Card, "lines": lines})
		return nil, nil
	case "feedback":
		if m.Rating != "too_easy" && m.Rating != "about_right" && m.Rating != "too_hard" {
			return nil, fmt.Errorf("rating is too_easy, about_right or too_hard")
		}
		e.event("feedback", map[string]any{"skill": m.Skill, "level": m.Level, "rating": m.Rating})
		return nil, nil
	case "settings":
		set := Settings{}
		if e.prog.Settings != nil {
			set = *e.prog.Settings
		}
		if m.Goal != 0 {
			if m.Goal < 1 || m.Goal > 200 {
				return nil, errors.New("the daily goal is 1 to 200 steps")
			}
			set.DailyGoal = m.Goal
		}
		if m.Motion != "" {
			if m.Motion != "normal" && m.Motion != "slow" && m.Motion != "off" {
				return nil, errors.New("animations are normal, slow or off")
			}
			set.Motion = m.Motion
		}
		e.prog.Settings = &set
		e.save()
		return nil, nil
	case "exam-start":
		return nil, e.examStart(m.Kind, m.ID)
	case "exam-submit":
		return nil, e.examSubmit(false)
	case "exam-end":
		return nil, e.examSubmit(true)
	case "exam-close":
		if e.exam != nil && e.exam.State == "done" {
			e.exam = nil
		}
		return nil, nil
	case "mode":
		return nil, e.storyMode(m.Mode)
	case "story-start":
		return nil, e.storyStart(m.Story, m.Book)
	case "story-restart":
		return nil, e.storyRestart()
	case "site-enter":
		return nil, e.siteEnter(m.Site)
	case "words":
		return nil, e.storyWords(m.ID, m.Text)
	case "day-end":
		return nil, e.storyEndDay()
	case "mail-read":
		return nil, e.storyMailRead(m.ID)
	case "claim":
		return nil, e.storyClaim(m)
	case "storm-start":
		return nil, e.stormStart(m.ID)
	case "finale-start":
		return nil, e.finaleStart()
	case "finale-next":
		return nil, e.finaleNext()
	case "world":
		def := e.storyDef()
		if def == nil || e.prog.Story == nil {
			return nil, errors.New("no story is running")
		}
		if b := def.book(e.prog.Story.Book); b != nil {
			e.world = nil
			e.storyWorld(def, b.World)
		}
		return nil, nil
	case "audit":
		def := e.storyDef()
		user := ""
		if def != nil && def.Actor != nil {
			user = def.Actor.User
		}
		if m.Kind == "all" {
			user = ""
		}
		e.askAct(Action{Op: "audit", Lab: user})
		return nil, nil
	case "track":
		if e.examRunning() {
			return nil, errors.New("finish the Friday rush before switching tracks")
		}
		if m.Track != "" {
			e.prog.Track = m.Track
			e.reindex()
			e.save()
		}
		return nil, nil
	}
	return nil, fmt.Errorf("unknown move %q", m.Do)
}

func trim(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// level resolves a skill level that has content.
func (e *Engine) levelOf(skill, level string) (*Skill, *Level, error) {
	s := e.ix.skills[skill]
	if s == nil {
		return nil, nil, fmt.Errorf("no skill %q", skill)
	}
	l := s.Levels[level]
	if l == nil {
		return nil, nil, fmt.Errorf("%s has no %s level yet", s.Title, level)
	}
	return s, l, nil
}

func (e *Engine) mustBeOpen(skill, level string) (*Skill, *Level, error) {
	s, l, err := e.levelOf(skill, level)
	if err != nil {
		return nil, nil, err
	}
	switch e.skillStatus(skill, level) {
	case StatusLocked:
		return nil, nil, fmt.Errorf("%s (%s) is locked: master what it requires first", s.Title, level)
	case StatusNeeds:
		_, what := e.needsMet(s)
		return nil, nil, fmt.Errorf("%s needs %s, which this stack does not have", s.Title, what)
	}
	return s, l, nil
}

func (e *Engine) setCurrent(skill, level, stage, lab string) {
	s := e.ix.skills[skill]
	if s == nil {
		return
	}
	ps := e.prog.Packs[s.Pack]
	if ps == nil {
		ps = &PackState{}
		e.prog.Packs[s.Pack] = ps
	}
	ps.Current = &Current{Skill: skill, Level: level, Stage: stage, Lab: lab}
	e.prog.Track = firstNonEmpty(e.prog.Track, e.trackID())
}

func (e *Engine) trackID() string {
	if e.ix.track != nil {
		return e.ix.track.ID
	}
	return ""
}

// practised records a learning event for streaks, area shares and gate waits.
func (e *Engine) practised(skill, level string) {
	e.prog.touch(e.day())
	e.prog.count(e.day())
	if s := e.ix.skills[skill]; s != nil {
		if a := e.ix.area[s.Module]; a != "" && a != AreaNone {
			e.prog.Areas[a]++
		}
	}
	// Anything practised is the "one other thing" a failed gate waits for: the cards or the
	// lab of the level that failed count too, or the first skill of a track, with nothing
	// else unlocked, could never be retried.
	e.prog.clearGateWaits()
}

func (e *Engine) dropFeedback(mode string) {
	if e.feedback != nil && e.feedback.Mode == mode {
		e.feedback = nil
	}
}

func (e *Engine) open(skill, level string) error {
	if _, _, err := e.levelOf(skill, level); err != nil {
		return err
	}
	st := e.skillStatus(skill, level)
	if st == StatusLocked || st == StatusNeeds || st == StatusNone {
		return nil // read-only look ahead
	}
	ls := e.prog.ensure(skill, level)
	e.setCurrent(skill, level, firstNonEmpty(ls.Stage, StageLearn), "")
	e.save()
	return nil
}

// setStage moves back to an earlier stage (or on, once its requirements are met).
func (e *Engine) setStage(skill, level, stage string) error {
	_, l, err := e.mustBeOpen(skill, level)
	if err != nil {
		return err
	}
	ls := e.prog.ensure(skill, level)
	switch stage {
	case StageLearn, StageMemorize:
	case StageGuided:
		if !e.memorized(skill, level, l) {
			return errors.New("memorize every card first: each typed right twice in a row")
		}
	case StageGate:
		if !e.memorized(skill, level, l) || (l.Labs.Guided != "" && !ls.GuidedPassed && !masteredStatus(ls.Status)) {
			return errors.New("the gate opens after the guided lab")
		}
	default:
		return fmt.Errorf("unknown stage %q", stage)
	}
	if !masteredStatus(ls.Status) {
		ls.Stage = stage
	}
	e.setCurrent(skill, level, stage, "")
	e.save()
	return nil
}

func (e *Engine) memorized(skill, level string, l *Level) bool {
	ls := e.prog.level(skill, level)
	if ls == nil {
		return len(l.KnowByHeart) == 0
	}
	if masteredStatus(ls.Status) {
		return true
	}
	for _, c := range l.KnowByHeart {
		if ls.Streak[c.ID] < 2 {
			return false
		}
	}
	return true
}

// nextStage is where a level goes after the stage it finished.
func nextStage(l *Level, after string) string {
	switch after {
	case StageLearn:
		if len(l.KnowByHeart) > 0 {
			return StageMemorize
		}
		fallthrough
	case StageMemorize:
		if l.Labs.Guided != "" {
			return StageGuided
		}
		fallthrough
	default:
		return StageGate
	}
}

// stageAfter is nextStage without the stages the level has behind it already: sent back by
// a failed gate, cards still known and a guided lab already passed are not asked for twice.
func (e *Engine) stageAfter(skill, level string, l *Level, ls *LevelState, after string) string {
	st := nextStage(l, after)
	if st == StageMemorize && e.memorized(skill, level, l) {
		st = nextStage(l, StageMemorize)
	}
	if st == StageGuided && ls.GuidedPassed {
		st = StageGate
	}
	return st
}

func (e *Engine) learnDone(skill, level string) error {
	_, l, err := e.mustBeOpen(skill, level)
	if err != nil {
		return err
	}
	ls := e.prog.ensure(skill, level)
	if !masteredStatus(ls.Status) && ls.Stage == StageLearn {
		ls.Stage = e.stageAfter(skill, level, l, ls, StageLearn)
	}
	e.practised(skill, level)
	e.event("learn", map[string]any{"skill": skill, "level": level})
	e.setCurrent(skill, level, ls.Stage, "")
	e.save()
	if ls.Stage == StageMemorize {
		return e.memoStart(skill, level)
	}
	if e.memo != nil && e.memo.Skill == skill && e.memo.Level == level {
		e.memo = nil
	}
	return nil
}

// ---------------------------------------------------------------- memorize

func (e *Engine) memoStart(skill, level string) error {
	_, l, err := e.mustBeOpen(skill, level)
	if err != nil {
		return err
	}
	if len(l.KnowByHeart) == 0 {
		return errors.New("this level has nothing to memorize")
	}
	e.prog.ensure(skill, level)
	e.memo = &memoRun{Skill: skill, Level: level}
	if e.memorized(skill, level, l) {
		e.memo.practice = true
		for _, c := range l.KnowByHeart {
			e.memo.queue = append(e.memo.queue, c.ID)
		}
		q := e.memo.queue
		e.rng.Shuffle(len(q), func(i, j int) { q[i], q[j] = q[j], q[i] })
	}
	e.feedback = nil
	e.memoNext()
	return nil
}

// memoNext picks the next card under two right answers in a row, not the one just asked
// when another is left.
func (e *Engine) memoNext() {
	m := e.memo
	_, l, err := e.levelOf(m.Skill, m.Level)
	if err != nil {
		e.memo = nil
		return
	}
	if m.practice {
		m.Card = ""
		if len(m.queue) > 0 {
			m.Card, m.queue = m.queue[0], m.queue[1:]
		}
		return
	}
	ls := e.prog.ensure(m.Skill, m.Level)
	var left []string
	for _, c := range l.KnowByHeart {
		if ls.Streak[c.ID] < 2 {
			left = append(left, c.ID)
		}
	}
	if len(left) == 0 {
		m.Card = ""
		return
	}
	pick := left[e.rng.Intn(len(left))]
	if len(left) > 1 {
		for pick == m.last {
			pick = left[e.rng.Intn(len(left))]
		}
	}
	m.Card, m.last = pick, pick
}

func (e *Engine) memoAnswer(typed string) (any, error) {
	m := e.memo
	if m == nil || m.Card == "" {
		return nil, errors.New("no card is being asked")
	}
	ref, ok := e.ix.cards[m.Card]
	if !ok {
		return nil, errors.New("that card is no longer in the pack")
	}
	ls := e.prog.ensure(m.Skill, m.Level)
	if ls.Streak == nil {
		ls.Streak = map[string]int{}
	}
	right := gradeCard(ref.card, typed)
	if m.practice {
		e.feedback = &Feedback{Mode: "memo", Skill: m.Skill, Level: m.Level, Card: m.Card, OK: right, Typed: typed, Answer: ref.card.Answer, Source: ref.card.Source}
		e.practised(m.Skill, m.Level)
		e.event("card", map[string]any{"skill": m.Skill, "level": m.Level, "card": m.Card, "ok": right, "answer": trim(typed, 500), "mode": "practice"})
		if !right {
			m.queue = append(m.queue, m.Card) // asked again at the end
		}
		e.memoNext()
		if m.Card == "" {
			e.feedback.Message = "Practice done: every card typed right."
		}
		e.save()
		return e.feedback, nil
	}
	if right {
		ls.Streak[m.Card]++
	} else {
		ls.Streak[m.Card] = 0
	}
	e.feedback = &Feedback{Mode: "memo", Skill: m.Skill, Level: m.Level, Card: m.Card, OK: right, Typed: typed, Answer: ref.card.Answer, Source: ref.card.Source}
	e.practised(m.Skill, m.Level)
	e.event("card", map[string]any{"skill": m.Skill, "level": m.Level, "card": m.Card, "ok": right, "answer": trim(typed, 500), "mode": "memorize"})
	_, l, _ := e.levelOf(m.Skill, m.Level)
	if e.memorized(m.Skill, m.Level, l) {
		// Every card is now in the review queue.
		for _, c := range l.KnowByHeart {
			if e.prog.Cards[c.ID] == nil {
				e.prog.Cards[c.ID] = schedule(nil, Good, e.today())
			}
		}
		if ls.Stage == StageMemorize {
			ls.Stage = e.stageAfter(m.Skill, m.Level, l, ls, StageMemorize)
		}
		e.feedback.Message = "Every card typed right twice in a row."
		e.setCurrent(m.Skill, m.Level, ls.Stage, "")
		m.Card = ""
	} else {
		e.memoNext()
	}
	e.save()
	return e.feedback, nil
}

// ---------------------------------------------------------------- labs

func (e *Engine) labStart(skill, level, kind string) error {
	_, l, err := e.mustBeOpen(skill, level)
	if err != nil {
		return err
	}
	if e.examRunning() {
		return errors.New("a Friday rush is running: finish or end it first")
	}
	if e.lab != nil && !e.labFinished() {
		return errors.New("a lab is already running: finish it or give up first")
	}
	if !e.online() {
		return errors.New("DBCanvas has not synced lately, so labs cannot run; is the stack running?")
	}
	if e.cluster.Error != "" {
		return errors.New(e.cluster.Error)
	}
	ls := e.prog.ensure(skill, level)
	var lab string
	switch kind {
	case "guided":
		if !e.memorized(skill, level, l) {
			return errors.New("memorize every card first")
		}
		lab = l.Labs.Guided
	case "gate":
		if e.gate == nil || e.gate.Skill != skill || e.gate.Level != level || e.gate.Phase != "lab" {
			return errors.New("a gate lab starts from the gate")
		}
		lab = e.pickLab(l.Labs.Gate)
	case "review":
		if !masteredStatus(ls.Status) {
			return errors.New("reviews are for mastered levels")
		}
		lab = e.pickLab(append(append([]string(nil), l.Labs.Gate...), l.Labs.Guided))
	default:
		return fmt.Errorf("unknown lab kind %q", kind)
	}
	if lab == "" {
		return errors.New("this level has no lab of that kind yet")
	}
	run := &labRun{ID: randID("cc"), Lab: lab, Skill: skill, Level: level, Kind: kind, State: "preflight"}
	if lp := e.prog.Labs[lab]; lp != nil {
		run.Best = lp.Best
	}
	e.lab = run
	e.prog.Open = append(e.prog.Open, OpenLab{Instance: run.ID, Lab: lab, Skill: skill, Level: level, Kind: kind})
	e.setCurrent(skill, level, firstNonEmpty(ls.Stage, StageGuided), lab)
	e.save()
	// The preflight is skipped when the cluster passed one in the last 10 minutes.
	if e.health != nil && e.health.OK && e.now().Sub(e.healthAt) < 10*time.Minute {
		run.State = "setup"
		e.ask("setup", lab, run.ID, e.rng.Int63())
	} else {
		e.ask("health", "", "", 0)
	}
	return nil
}

func (e *Engine) pickLab(ids []string) string {
	var ok []string
	for _, id := range ids {
		if id != "" {
			ok = append(ok, id)
		}
	}
	if len(ok) == 0 {
		return ""
	}
	return ok[e.rng.Intn(len(ok))]
}

func (e *Engine) labFinished() bool {
	l := e.lab
	return l == nil || l.State == "passed" || l.State == "failed" || l.State == "error" || l.State == "blocked"
}

func (e *Engine) labCheck(step int) error {
	l := e.lab
	if l == nil || l.State != "ready" {
		return errors.New("no lab is ready to check")
	}
	if l.Kind == "exam" {
		return errors.New("in a Friday rush, a ticket is checked when you close it")
	}
	if l.Checking && !l.passive {
		return nil
	}
	if l.View == nil || step < 0 || step > len(l.View.Steps) {
		step = 0
	}
	l.Checking, l.passive, l.lastCheck, l.Step = true, false, e.now(), step
	l.checkAction = e.ask("check", l.Lab, l.ID, 0)
	if step > 0 {
		// "Check this step" runs only the step's checks; the lab still passes only on a full check.
		e.pending[l.checkAction].Checks = append([]int(nil), l.View.Steps[step-1].Checks...)
	}
	return nil
}

// stepFailed is the names of the failed checks a lab's check counts against the learner:
// all of them, or only those of the step "Check this step" named.
func stepFailed(l *labRun, cs []CheckResult) []string {
	if l.Step == 0 || l.View == nil || l.Step > len(l.View.Steps) {
		return failedNames(cs)
	}
	var out []string
	for _, n := range l.View.Steps[l.Step-1].Checks {
		if n >= 1 && n <= len(cs) && !cs[n-1].OK {
			out = append(out, cs[n-1].Name)
		}
	}
	return out
}

func (e *Engine) labHint() (any, error) {
	l := e.lab
	if l == nil || l.State != "ready" || l.View == nil {
		return nil, errors.New("no lab is running")
	}
	if l.Kind != "guided" {
		return nil, errors.New("hints are for guided labs; gates and reviews are from memory")
	}
	if l.Hints >= len(l.View.Hints) {
		return nil, errors.New("no more hints: the solution is in the debrief")
	}
	l.Hints++
	e.event("hint", map[string]any{"lab": l.Lab, "skill": l.Skill, "level": l.Level, "tier": l.Hints})
	return map[string]any{"hint": l.View.Hints[l.Hints-1], "tier": l.Hints}, nil
}

func (e *Engine) labPassed(l *labRun) {
	l.Secs = int(e.now().Sub(l.Started).Seconds())
	l.State, l.Checking = "passed", false
	lp := e.prog.Labs[l.Lab]
	if lp == nil {
		lp = &LabProgress{}
		e.prog.Labs[l.Lab] = lp
	}
	l.Best = lp.Best
	lp.Last, lp.Count = l.Secs, lp.Count+1
	if lp.Best == 0 || l.Secs < lp.Best {
		lp.Best = l.Secs
	}
	target := 0
	if l.View != nil {
		target = l.View.TargetTime
	}
	e.practised(l.Skill, l.Level)
	e.event("lab", map[string]any{"lab": l.Lab, "skill": l.Skill, "level": l.Level, "kind": l.Kind, "ok": true, "secs": l.Secs, "hints": l.Hints, "target": target})
	switch l.Kind {
	case "drill":
		e.drillDone(l, true)
		switch {
		case l.Best == 0:
			l.Verdict = "Drill done. That time is your first best."
		case l.Secs < l.Best:
			l.Verdict = "Drill done: a new personal best."
		default:
			l.Verdict = "Drill done."
		}
		if target > 0 && l.Secs > target {
			l.Verdict += " Over the target of " + dur(target) + ": the Faster way below shows where the time goes."
		}
		e.ask("reset", l.Lab, l.ID, 0)
		e.save()
		return
	case "site":
		e.sitePassed(l)
		e.ask("reset", l.Lab, l.ID, 0)
		e.save()
		return
	case "finale":
		// The night's labs stay on the cluster until it ends.
		e.finaleStepPassed(l)
		e.save()
		return
	}
	ls := e.prog.ensure(l.Skill, l.Level)
	s, lv, _ := e.levelOf(l.Skill, l.Level)
	switch l.Kind {
	case "guided":
		ls.GuidedPassed = true
		if !masteredStatus(ls.Status) && ls.Stage == StageGuided {
			ls.Stage = StageGate
		}
		l.Verdict = "Guided lab passed. The gate is open."
	case "gate":
		g := e.gate
		factor := 2.0
		if s != nil && s.Gate.LabTimeFactor > 0 {
			factor = s.Gate.LabTimeFactor
		}
		if g != nil && g.Skill == l.Skill && g.Level == l.Level {
			if l.Hints == 0 && (target == 0 || float64(l.Secs) <= factor*float64(target)) {
				e.gatePassed(g, ls, lv, l)
				l.Verdict = "Gate passed. " + levelTitle(l.Level) + " is mastered."
			} else {
				e.gateFailed(g, ls, "lab", nil, fmt.Sprintf("solved in %s; the gate allows %s", dur(l.Secs), dur(int(factor*float64(target)))))
				l.Verdict = "Solved, but over the gate's time. Back to the guided lab for one more rep."
			}
		}
	case "review":
		g := Good
		if l.Hints > 0 {
			g = Hard
		} else if target > 0 && l.Secs <= target {
			g = Easy
		}
		e.reviewLevel(ls, g, l.Hints == 0 && target > 0 && l.Secs <= target)
		l.Verdict = "Review passed."
	}
	e.ask("reset", l.Lab, l.ID, 0)
	e.save()
}

func dur(secs int) string {
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	return fmt.Sprintf("%d:%02d", secs/60, secs%60)
}

// reviewLevel schedules a mastered level's lab rep. Two lapses make it need a refresh; three
// fast passes from memory over 21 days or more make it fluent.
func (e *Engine) reviewLevel(ls *LevelState, g int, fastFromMemory bool) {
	ls.Review = schedule(ls.Review, g, e.today())
	if g == Again {
		if ls.Review.Lapses >= 2 {
			ls.NeedsRefresh = true
		}
		return
	}
	ls.NeedsRefresh = false
	if fastFromMemory {
		ls.ReviewPasses = append(ls.ReviewPasses, e.day())
		days := ls.ReviewPasses
		if len(days) >= 3 {
			first, _ := time.Parse("2006-01-02", days[0])
			last, _ := time.Parse("2006-01-02", days[len(days)-1])
			if last.Sub(first) >= 21*24*time.Hour {
				ls.Status = StatusFluent
			}
		}
	}
}

func (e *Engine) labGiveUp() error {
	l := e.lab
	if l == nil || e.labFinished() {
		return errors.New("no lab is running")
	}
	if l.Kind == "exam" {
		return errors.New("in a Friday rush, close the ticket (it is checked as it stands) or end the rush")
	}
	l.State, l.Checking = "failed", false
	e.event("lab", map[string]any{"lab": l.Lab, "skill": l.Skill, "level": l.Level, "kind": l.Kind, "ok": false, "gaveUp": true})
	switch l.Kind {
	case "site":
		l.Verdict = "You left the site. Nothing you found is lost; it will be as you left it when you come back."
		e.ask("reset", l.Lab, l.ID, 0)
		e.save()
		return nil
	case "finale":
		e.finaleEnd("lost", "You stopped before midnight. Relay stays on the old cluster.")
		return nil
	case "drill":
		e.drillDone(l, false)
		l.Verdict = "The solution is below. The drill comes back in Weak spots."
		e.ask("reset", l.Lab, l.ID, 0)
		e.save()
		return nil
	}
	ls := e.prog.ensure(l.Skill, l.Level)
	switch l.Kind {
	case "gate":
		if g := e.gate; g != nil && g.Skill == l.Skill && g.Level == l.Level {
			e.gateFailed(g, ls, "lab", nil, "the gate lab was given up")
		}
		l.Verdict = "Back to the guided lab for another rep."
	case "review":
		e.reviewLevel(ls, Again, false)
		l.Verdict = "It comes back sooner now. That is how it sticks."
	default:
		l.Verdict = "The solution is below. Try it again when ready."
	}
	e.ask("reset", l.Lab, l.ID, 0)
	e.save()
	return nil
}

func (e *Engine) labClose() error {
	l := e.lab
	if l == nil {
		return nil
	}
	if l.Kind == "exam" && e.examRunning() {
		return errors.New("the Friday rush moves on by itself when you close a ticket")
	}
	if !e.labFinished() {
		return errors.New("finish the lab or give up first")
	}
	if l.State == "blocked" || l.State == "error" {
		e.closeOpen(l.ID)
	}
	e.lab = nil
	return nil
}

// ---------------------------------------------------------------- gate

func (e *Engine) gateStart(skill, level string) error {
	s, l, err := e.mustBeOpen(skill, level)
	if err != nil {
		return err
	}
	ls := e.prog.ensure(skill, level)
	if masteredStatus(ls.Status) {
		return errors.New("already mastered")
	}
	if ls.Stage != StageGate {
		return errors.New("the gate opens after the guided lab")
	}
	if ls.GateWait {
		return errors.New("do one other thing first (a card, a lab, another skill), then retry the gate")
	}
	g := &gateRun{Skill: skill, Level: level, Phase: "recall"}
	for _, c := range l.KnowByHeart {
		g.Cards = append(g.Cards, c.ID)
	}
	e.rng.Shuffle(len(g.Cards), func(i, j int) { g.Cards[i], g.Cards[j] = g.Cards[j], g.Cards[i] })
	idx := e.rng.Perm(len(l.ConceptChecks))
	if len(idx) > 2 {
		idx = idx[:2]
	}
	g.Concepts = idx
	if len(g.Cards) == 0 {
		g.Phase = "concepts"
		if len(g.Concepts) == 0 {
			g.Phase = "lab"
		}
	}
	_ = s
	e.gate, e.feedback = g, nil
	e.event("gate_start", map[string]any{"skill": skill, "level": level})
	return nil
}

// testOut lets a learner who already knows a Basic level take its gate straight away. A
// failed gate sends them back to the stage that failed, like any other gate.
func (e *Engine) testOut(skill, level string) error {
	if level != Levels[0] {
		return errors.New("only a Basic level can be tested out of")
	}
	if _, _, err := e.mustBeOpen(skill, level); err != nil {
		return err
	}
	ls := e.prog.ensure(skill, level)
	if masteredStatus(ls.Status) {
		return errors.New("already mastered")
	}
	if ls.GateWait {
		return errors.New("do one other thing first (a card, a lab, another skill), then retry the gate")
	}
	ls.Stage, ls.TestOut = StageGate, true
	e.event("test_out", map[string]any{"skill": skill, "level": level})
	e.setCurrent(skill, level, StageGate, "")
	e.save()
	return e.gateStart(skill, level)
}

func (e *Engine) gateAnswer(typed string) (any, error) {
	g := e.gate
	if g == nil || (g.Phase != "recall" && g.Phase != "fix") {
		return nil, errors.New("the gate is not asking for a card")
	}
	var id string
	if g.Phase == "recall" {
		id = g.Cards[g.Idx]
	} else {
		id = g.Fix[0]
	}
	ref, ok := e.ix.cards[id]
	if !ok {
		return nil, errors.New("that card is no longer in the pack")
	}
	right := gradeCard(ref.card, typed)
	e.feedback = &Feedback{Mode: "gate", Skill: g.Skill, Level: g.Level, Card: id, OK: right, Typed: typed, Answer: ref.card.Answer, Source: ref.card.Source}
	e.event("card", map[string]any{"skill": g.Skill, "level": g.Level, "card": id, "ok": right, "answer": trim(typed, 500), "mode": "gate-" + g.Phase})
	if g.Phase == "recall" {
		if right {
			g.Correct++
		} else {
			g.Missed = append(g.Missed, id)
		}
		g.Idx++
		if g.Idx < len(g.Cards) {
			return e.feedback, nil
		}
		g.Recall = float64(g.Correct) / float64(len(g.Cards))
		s, _, _ := e.levelOf(g.Skill, g.Level)
		min := 0.9
		if s != nil && s.Gate.RecallMin > 0 {
			min = s.Gate.RecallMin
		}
		ls := e.prog.ensure(g.Skill, g.Level)
		if g.Recall < min {
			for _, m := range g.Missed {
				if ls.Streak != nil {
					ls.Streak[m] = 0
				}
			}
			e.gateFailed(g, ls, "recall", g.Missed, fmt.Sprintf("%d of %d from memory; the gate needs %.0f%%", g.Correct, len(g.Cards), min*100))
			e.save()
			return e.feedback, nil
		}
		if len(g.Missed) > 0 {
			g.Phase, g.Fix = "fix", append([]string(nil), g.Missed...)
		} else {
			e.gateAfterRecall(g)
		}
		return e.feedback, nil
	}
	// fix: a missed card is retyped until right.
	if right {
		g.Fix = g.Fix[1:]
		if len(g.Fix) == 0 {
			e.gateAfterRecall(g)
		}
	}
	return e.feedback, nil
}

func (e *Engine) gateAfterRecall(g *gateRun) {
	if len(g.Concepts) > 0 {
		g.Phase = "concepts"
	} else {
		g.Phase = "lab"
	}
}

func (e *Engine) gateConcept(option int) (any, error) {
	g := e.gate
	if g == nil || g.Phase != "concepts" {
		return nil, errors.New("the gate is not asking a question")
	}
	_, l, err := e.levelOf(g.Skill, g.Level)
	if err != nil {
		return nil, err
	}
	q := l.ConceptChecks[g.Concepts[g.CIdx]]
	right := option == q.Answer
	e.event("concept", map[string]any{"skill": g.Skill, "level": g.Level, "q": g.Concepts[g.CIdx], "ok": right, "mode": "gate"})
	res := map[string]any{"ok": right, "answer": q.Answer, "why": q.Why}
	if !right {
		ls := e.prog.ensure(g.Skill, g.Level)
		e.gateFailed(g, ls, "understanding", nil, q.Why)
		e.save()
		return res, nil
	}
	g.CIdx++
	if g.CIdx >= len(g.Concepts) {
		g.Phase = "lab"
	}
	return res, nil
}

func (e *Engine) gatePassed(g *gateRun, ls *LevelState, l *Level, lab *labRun) {
	g.Phase = "passed"
	ls.Status, ls.Stage = StatusMastered, ""
	ls.Gate = &GatePass{PassedAt: e.now().In(e.tz).Format(time.RFC3339), Recall: g.Recall, LabSecs: lab.Secs, Hints: lab.Hints}
	if l != nil {
		ls.CardsHash = cardsHash(l)
	}
	ls.Review = schedule(nil, Good, e.today())
	ls.GateWait = false
	ls.Streak = nil
	e.event("gate", map[string]any{"skill": g.Skill, "level": g.Level, "ok": true, "recall": g.Recall, "secs": lab.Secs})
	e.setCurrent(g.Skill, g.Level, "mastered", "")
}

// gateFailed sends the learner back to the stage that failed.
func (e *Engine) gateFailed(g *gateRun, ls *LevelState, what string, missed []string, why string) {
	g.Phase, g.Failed, g.Why = "failed", what, why
	ls.GateAttempts = append(ls.GateAttempts, GateAttempt{At: e.now().In(e.tz).Format(time.RFC3339), Failed: what, Missed: missed})
	if len(ls.GateAttempts) > 20 {
		ls.GateAttempts = ls.GateAttempts[len(ls.GateAttempts)-20:]
	}
	ls.GateWait = true
	switch what {
	case "recall":
		ls.Stage = StageMemorize
	case "understanding":
		ls.Stage = StageLearn
	case "lab":
		// One more guided rep opens the gate again.
		ls.Stage, ls.GuidedPassed = StageGuided, false
	}
	// A memorize run that finished before the gate is not this stage's answer any more.
	if m := e.memo; m != nil && m.Skill == g.Skill && m.Level == g.Level {
		e.memo = nil
	}
	e.event("gate", map[string]any{"skill": g.Skill, "level": g.Level, "ok": false, "failed": what, "missed": missed})
	e.setCurrent(g.Skill, g.Level, ls.Stage, "")
}

// ---------------------------------------------------------------- reviews

// dueCards are the cards due today, of levels still in the map.
func (e *Engine) dueCards() []string {
	today := e.day()
	var out []string
	for id, r := range e.prog.Cards {
		if _, ok := e.ix.cards[id]; ok && due(r, today) {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// reviewStart starts the due cards: up to 20 in a random order, or with ten the ten most at
// risk of being forgotten, so a long backlog can be taken in small bites.
func (e *Engine) reviewStart(ten bool) error {
	cards := e.dueCards()
	if len(cards) == 0 {
		return errors.New("no cards are due")
	}
	n := 20
	if ten {
		e.atRisk(cards)
		n = 10
	} else {
		e.rng.Shuffle(len(cards), func(i, j int) { cards[i], cards[j] = cards[j], cards[i] })
	}
	if len(cards) > n {
		cards = cards[:n]
	}
	if ten {
		e.rng.Shuffle(len(cards), func(i, j int) { cards[i], cards[j] = cards[j], cards[i] })
	}
	e.review, e.feedback = &reviewRun{Cards: cards, wrong: map[string]bool{}}, nil
	return nil
}

func (e *Engine) reviewAnswer(typed string) (any, error) {
	r := e.review
	if r == nil || r.Idx >= len(r.Cards) {
		return nil, errors.New("no review is running")
	}
	id := r.Cards[r.Idx]
	ref, ok := e.ix.cards[id]
	if !ok {
		r.Idx++
		return nil, errors.New("that card is no longer in the pack")
	}
	right := gradeCard(ref.card, typed)
	e.feedback = &Feedback{Mode: "review", Card: id, OK: right, Typed: typed, Answer: ref.card.Answer, Source: ref.card.Source}
	e.event("card", map[string]any{"skill": ref.skill, "level": ref.level, "card": id, "ok": right, "answer": trim(typed, 500), "mode": "review"})
	if !r.wrong[id] {
		g := Good
		if !right {
			g = Again
			r.wrong[id] = true
		}
		e.prog.Cards[id] = schedule(e.prog.Cards[id], g, e.today())
		e.practised(ref.skill, ref.level)
		e.storyCard(id, right)
	}
	r.Idx++
	if right {
		r.Done++
	} else {
		r.Cards = append(r.Cards, id) // typed again at the end, ungraded
	}
	e.save()
	return e.feedback, nil
}

func levelTitle(l string) string {
	if l == "" {
		return l
	}
	return strings.ToUpper(l[:1]) + l[1:]
}
