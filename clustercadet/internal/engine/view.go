package engine

import (
	"encoding/json"
	"sort"
	"time"
)

// View is everything the page draws, apart from the catalog itself (CatalogJSON).
type View struct {
	Rev         int        `json:"rev"`
	Ready       bool       `json:"ready"`
	Online      bool       `json:"online"`
	Stack       Stack      `json:"stack"`
	Nodes       []Node     `json:"nodes"`
	Cluster     Cluster    `json:"cluster"`
	CatalogHash string     `json:"catalogHash"`
	Problems    []string   `json:"problems,omitempty"`
	Track       *TrackView `json:"track,omitempty"`
	// Skills holds every skill's status and stage per level.
	Skills   map[string]map[string]SkillLevelView `json:"skills"`
	Today    TodayView                            `json:"today"`
	Lab      *labRun                              `json:"lab,omitempty"`
	Gate     *GateView                            `json:"gate,omitempty"`
	Memo     *CardPrompt                          `json:"memo,omitempty"`
	Review   *CardPrompt                          `json:"review,omitempty"`
	Feedback *Feedback                            `json:"feedback,omitempty"`
	Health   *Health                              `json:"health,omitempty"`
	Repair   *Repair                              `json:"repair,omitempty"`
	Labs     map[string]*LabProgress              `json:"labs,omitempty"`
	Current  *Current                             `json:"current,omitempty"`
	Settings Settings                             `json:"settings"`
	Exam     *examRun                             `json:"exam,omitempty"`
	Exams    []ExamResult                         `json:"exams,omitempty"`
	Now      time.Time                            `json:"now"`
	// Mode is course or story (empty until chosen); Story the story's state when one runs;
	// Audit the last audit lines asked for.
	Mode  string     `json:"mode"`
	Story *StoryView `json:"story,omitempty"`
	Audit []string   `json:"audit,omitempty"`
	// Ex is the lesson exercise on the cluster; Drills the drill set in progress; Lessons
	// the learner's place in each lesson, by skill|level.
	Ex      *labRun                 `json:"ex,omitempty"`
	Drills  *drillRun               `json:"drills,omitempty"`
	Lessons map[string]*LessonState `json:"lessons,omitempty"`
}

// TrackView is the skill map.
type TrackView struct {
	ID      string       `json:"id"`
	Title   string       `json:"title"`
	Story   string       `json:"story,omitempty"`
	Areas   []AreaView   `json:"areas"`
	Modules []ModuleView `json:"modules"`
	Tracks  []Link       `json:"tracks"` // every track: Title, URL holds the ID
	// PassMark is the mock exam's pass mark on this track, in percent.
	PassMark int `json:"passMark"`
	// Rush is the track's full rush, when it shapes one.
	Rush *Rush `json:"rush,omitempty"`
}

// AreaView is an area with its mastered count.
type AreaView struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Mastered int    `json:"mastered"`
	Total    int    `json:"total"`
}

// ModuleView is one chip of the map.
type ModuleView struct {
	ID       string            `json:"id"`
	Code     string            `json:"code"`
	Title    string            `json:"title"`
	Area     string            `json:"area"`
	Col      int               `json:"col"`
	Requires []string          `json:"requires"`
	Levels   map[string]string `json:"levels"`
	Skills   []string          `json:"skills"`
}

// SkillLevelView is a skill level's place in the progression.
type SkillLevelView struct {
	Status       string         `json:"status"`
	Stage        string         `json:"stage,omitempty"`
	Needs        string         `json:"needs,omitempty"`
	Streak       map[string]int `json:"streak,omitempty"`
	GuidedPassed bool           `json:"guidedPassed,omitempty"`
	GateWait     bool           `json:"gateWait,omitempty"`
	NeedsRefresh bool           `json:"needsRefresh,omitempty"`
	NewContent   bool           `json:"newContent,omitempty"`
	Gate         *GatePass      `json:"gate,omitempty"`
	LastFail     *GateAttempt   `json:"lastFail,omitempty"`
	Due          string         `json:"due,omitempty"`
}

// TodayView is the Today panel.
type TodayView struct {
	Next     *NextUp  `json:"next,omitempty"`
	DueCards int      `json:"dueCards"`
	DueLabs  []NextUp `json:"dueLabs,omitempty"`
	Streak   int      `json:"streak"`
	Goal     int      `json:"goal"`
	GoalDone int      `json:"goalDone"`
	Mastered int      `json:"mastered"`
	Total    int      `json:"total"`
	Resume   string   `json:"resume,omitempty"`
}

// NextUp is what the learner should do next.
type NextUp struct {
	Kind  string `json:"kind"` // refresh | cards | review | continue | start | done
	Skill string `json:"skill,omitempty"`
	Level string `json:"level,omitempty"`
	Stage string `json:"stage,omitempty"`
	Text  string `json:"text"`
}

// CardPrompt is a card being asked.
type CardPrompt struct {
	Skill  string `json:"skill"`
	Level  string `json:"level"`
	Card   string `json:"card"`
	Kind   string `json:"kind"`
	Prompt string `json:"prompt"`
	Source string `json:"source"`
	Left   int    `json:"left"`
	Total  int    `json:"total"`
	Done   bool   `json:"done"`
	// Practice marks a memorize run over cards that are all memorized already.
	Practice bool `json:"practice,omitempty"`
}

// GateView is a gate attempt.
type GateView struct {
	gateRun
	Prompt  *CardPrompt   `json:"prompt,omitempty"`
	Concept *ConceptCheck `json:"concept,omitempty"`
}

// CatalogJSON is the catalog as the page loads it.
func (e *Engine) CatalogJSON() ([]byte, string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cat == nil {
		return []byte("null"), ""
	}
	raw, _ := json.Marshal(e.cat)
	return raw, e.catHash
}

// View returns what the page shows. since lets the page skip an unchanged view.
func (e *Engine) View(since int) (View, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.viewer = e.now()
	if since != 0 && since == e.rev && e.lab == nil && e.ex == nil && !e.examRunning() {
		return View{Rev: e.rev}, false
	}
	v := View{Rev: e.rev, Ready: e.cat != nil && e.progOK, Online: e.online(), Stack: e.stack, Nodes: e.nodes,
		Cluster: e.cluster, CatalogHash: e.catHash, Health: e.health, Lab: e.lab, Feedback: e.feedback, Repair: e.repair,
		Exam: e.exam, Now: e.now()}
	v.Problems = append(v.Problems, e.catErrs...)
	if e.progErr != "" {
		v.Problems = append(v.Problems, e.progErr)
	}
	if !v.Ready {
		return v, true
	}
	v.Labs = e.prog.Labs
	v.Mode = e.prog.Mode
	v.Ex, v.Drills, v.Lessons = e.ex, e.drills, e.prog.Lessons
	v.Story = e.storyView()
	v.Audit = e.audit
	if n := len(e.prog.Exams); n > 0 {
		v.Exams = e.prog.Exams[max(0, n-5):]
	}
	v.Skills = map[string]map[string]SkillLevelView{}
	for id, s := range e.ix.skills {
		lv := map[string]SkillLevelView{}
		for _, l := range Levels {
			if s.Levels[l] == nil {
				continue
			}
			sv := SkillLevelView{Status: e.skillStatus(id, l)}
			if sv.Status == StatusNeeds {
				_, sv.Needs = e.needsMet(s)
			}
			if st := e.prog.level(id, l); st != nil {
				sv.Stage, sv.Streak, sv.GuidedPassed, sv.GateWait, sv.NeedsRefresh, sv.Gate = st.Stage, st.Streak, st.GuidedPassed, st.GateWait, st.NeedsRefresh, st.Gate
				sv.NewContent = st.NewContent
				if n := len(st.GateAttempts); n > 0 && !masteredStatus(st.Status) {
					sv.LastFail = &st.GateAttempts[n-1]
				}
				if st.Review != nil {
					sv.Due = st.Review.Due
				}
			}
			lv[l] = sv
		}
		v.Skills[id] = lv
	}
	v.Track = e.trackView()
	v.Today = e.todayView()
	if e.prog.Settings != nil {
		v.Settings = *e.prog.Settings
	}
	if v.Settings.DailyGoal == 0 {
		v.Settings.DailyGoal = DefaultDailyGoal
	}
	if v.Settings.Motion == "" {
		v.Settings.Motion = "normal"
	}
	if t := e.ix.track; t != nil {
		if ps := e.prog.Packs[t.Pack]; ps != nil {
			v.Current = ps.Current
		}
	}
	if m := e.memo; m != nil {
		v.Memo = e.prompt(m.Skill, m.Level, m.Card)
		if v.Memo != nil {
			_, l, _ := e.levelOf(m.Skill, m.Level)
			st := e.prog.level(m.Skill, m.Level)
			v.Memo.Total = len(l.KnowByHeart)
			for _, c := range l.KnowByHeart {
				if st == nil || st.Streak[c.ID] < 2 {
					v.Memo.Left++
				}
			}
			if m.practice {
				v.Memo.Practice, v.Memo.Left = true, len(m.queue)
				if m.Card != "" {
					v.Memo.Left++
				}
			}
			v.Memo.Done = m.Card == ""
			// A run with no card left to ask, of a level that is not memorized, is stale.
			if v.Memo.Done && !m.practice && v.Memo.Left > 0 {
				v.Memo = nil
			}
		}
	}
	if r := e.review; r != nil {
		if r.Idx < len(r.Cards) {
			ref := e.ix.cards[r.Cards[r.Idx]]
			v.Review = e.prompt(ref.skill, ref.level, r.Cards[r.Idx])
		} else {
			v.Review = &CardPrompt{Done: true}
		}
		if v.Review != nil {
			v.Review.Total, v.Review.Left = len(r.Cards), len(r.Cards)-r.Idx
		}
	}
	if g := e.gate; g != nil {
		gv := &GateView{gateRun: *g}
		switch g.Phase {
		case "recall":
			gv.Prompt = e.prompt(g.Skill, g.Level, g.Cards[g.Idx])
			if gv.Prompt != nil {
				gv.Prompt.Total, gv.Prompt.Left = len(g.Cards), len(g.Cards)-g.Idx
			}
		case "fix":
			gv.Prompt = e.prompt(g.Skill, g.Level, g.Fix[0])
			if gv.Prompt != nil {
				gv.Prompt.Total, gv.Prompt.Left = len(g.Missed), len(g.Fix)
			}
		case "concepts":
			if _, l, err := e.levelOf(g.Skill, g.Level); err == nil {
				q := l.ConceptChecks[g.Concepts[g.CIdx]]
				q.Answer, q.Why = -1, ""
				gv.Concept = &q
			}
		}
		v.Gate = gv
	}
	return v, true
}

func (e *Engine) prompt(skill, level, card string) *CardPrompt {
	ref, ok := e.ix.cards[card]
	if !ok {
		if card == "" {
			return &CardPrompt{Skill: skill, Level: level}
		}
		return nil
	}
	return &CardPrompt{Skill: skill, Level: level, Card: card, Kind: ref.card.Kind, Prompt: ref.card.Prompt, Source: ref.card.Source}
}

func (e *Engine) trackView() *TrackView {
	t := e.ix.track
	if t == nil {
		return nil
	}
	tv := &TrackView{ID: t.ID, Title: t.Title, Story: t.Story, PassMark: t.PassMark, Rush: t.Rush}
	if tv.PassMark == 0 {
		tv.PassMark = ExamPassMark
	}
	for _, tr := range e.cat.Tracks {
		tv.Tracks = append(tv.Tracks, Link{Title: tr.Title, URL: tr.ID})
	}
	// A module's column is one more than the furthest module it requires.
	col := map[string]int{}
	var colOf func(id string, depth int) int
	colOf = func(id string, depth int) int {
		if c, ok := col[id]; ok {
			return c
		}
		if depth > 64 {
			return 0
		}
		c := 0
		for _, r := range e.ix.requires(id) {
			if _, on := e.ix.area[r]; on {
				if rc := colOf(r, depth+1) + 1; rc > c {
					c = rc
				}
			}
		}
		col[id] = c
		return c
	}
	counts := map[string]*AreaView{}
	for _, a := range t.Areas {
		av := AreaView{ID: a.ID, Title: a.Title}
		tv.Areas = append(tv.Areas, av)
	}
	for i := range tv.Areas {
		counts[tv.Areas[i].ID] = &tv.Areas[i]
	}
	for _, tm := range t.Modules {
		m := e.ix.modules[tm.Module]
		if m == nil {
			continue
		}
		mv := ModuleView{ID: m.ID, Code: m.Code, Title: m.Title, Area: e.ix.area[m.ID], Col: colOf(m.ID, 0),
			Requires: e.ix.requires(m.ID), Levels: map[string]string{}, Skills: m.Skills}
		for _, l := range Levels {
			mv.Levels[l] = e.moduleStatus(m.ID, l)
		}
		for _, sid := range m.Skills {
			s := e.ix.skills[sid]
			if s == nil {
				continue
			}
			for _, l := range Levels {
				if s.Levels[l] == nil {
					continue
				}
				if a := counts[e.ix.area[m.ID]]; a != nil {
					a.Total++
					if e.skillLevelMastered(sid, l) {
						a.Mastered++
					}
				}
			}
		}
		tv.Modules = append(tv.Modules, mv)
	}
	return tv
}

// todayView picks Next up: refreshes and due reviews first, then the current skill's next
// stage, then an unlocked skill (the lowest level first, from the area furthest below its
// practice share).
func (e *Engine) todayView() TodayView {
	tv := TodayView{DueCards: len(e.dueCards()), Streak: streak(e.prog.Days, e.today())}
	today := e.day()
	tv.Goal, tv.GoalDone = e.prog.goal(today)
	var refresh, reviews []NextUp
	for _, sid := range e.trackSkills() {
		s := e.ix.skills[sid]
		for _, l := range Levels {
			if s.Levels[l] == nil {
				continue
			}
			tv.Total++
			st := e.prog.level(sid, l)
			if st == nil || !masteredStatus(st.Status) {
				continue
			}
			tv.Mastered++
			if st.NeedsRefresh {
				refresh = append(refresh, NextUp{Kind: "refresh", Skill: sid, Level: l, Text: "Refresh " + s.Title + " (" + l + "): a short lab"})
			} else if due(st.Review, today) {
				reviews = append(reviews, NextUp{Kind: "review", Skill: sid, Level: l, Text: "Review lab: " + s.Title + " (" + l + ")"})
			}
		}
	}
	tv.DueLabs = append(refresh, reviews...)
	switch {
	case len(refresh) > 0:
		n := refresh[0]
		tv.Next = &n
	case tv.DueCards > 0:
		tv.Next = &NextUp{Kind: "cards", Text: itoa(tv.DueCards) + " card(s) due"}
	case len(reviews) > 0:
		n := reviews[0]
		tv.Next = &n
	}
	cur := e.currentInProgress()
	if tv.Next == nil && cur != nil {
		s := e.ix.skills[cur.Skill]
		tv.Next = &NextUp{Kind: "continue", Skill: cur.Skill, Level: cur.Level, Stage: cur.Stage, Text: "Continue " + s.Title + " (" + cur.Level + "): " + stageText(cur.Stage)}
	}
	if tv.Next == nil {
		if sid, l := e.pickNew(); sid != "" {
			tv.Next = &NextUp{Kind: "start", Skill: sid, Level: l, Text: "Start " + e.ix.skills[sid].Title + " (" + l + ")"}
		} else if tv.Total > 0 {
			tv.Next = &NextUp{Kind: "done", Text: "Everything unlocked is mastered. New content arrives with pack updates."}
		}
	}
	if cur != nil {
		s := e.ix.skills[cur.Skill]
		tv.Resume = "Welcome back. You were on " + s.Title + " (" + cur.Level + "), " + stageText(cur.Stage) + "."
		if tv.DueCards > 0 {
			tv.Resume += " " + itoa(tv.DueCards) + " card(s) are due."
		}
	}
	return tv
}

func stageText(s string) string {
	switch s {
	case StageLearn:
		return "learning the concept"
	case StageMemorize:
		return "memorizing"
	case StageGuided:
		return "the guided lab"
	case StageGate:
		return "the gate"
	}
	return s
}

func (e *Engine) currentInProgress() *Current {
	t := e.ix.track
	if t == nil {
		return nil
	}
	var best *Current
	for _, ps := range e.prog.Packs {
		c := ps.Current
		if c == nil || e.ix.skills[c.Skill] == nil {
			continue
		}
		st := e.prog.level(c.Skill, c.Level)
		if st == nil || masteredStatus(st.Status) {
			continue
		}
		if s := e.skillStatus(c.Skill, c.Level); s == StatusLocked || s == StatusNeeds {
			continue
		}
		cc := *c
		cc.Stage = st.Stage
		if best == nil || c.Skill == e.lastCurrentSkill() {
			best = &cc
		}
	}
	return best
}

func (e *Engine) lastCurrentSkill() string {
	if t := e.ix.track; t != nil {
		if ps := e.prog.Packs[t.Pack]; ps != nil && ps.Current != nil {
			return ps.Current.Skill
		}
	}
	return ""
}

// trackSkills lists the track's skills in map order.
func (e *Engine) trackSkills() []string {
	var out []string
	if e.ix.track == nil {
		return out
	}
	for _, tm := range e.ix.track.Modules {
		if m := e.ix.modules[tm.Module]; m != nil {
			for _, sid := range m.Skills {
				if e.ix.skills[sid] != nil {
					out = append(out, sid)
				}
			}
		}
	}
	return out
}

func (e *Engine) pickNew() (string, string) {
	type cand struct {
		skill, level string
		li, order    int
		deficit      float64
	}
	share := map[string]float64{}
	total := 0
	for _, a := range e.ix.track.Areas {
		share[a.ID] = float64(a.Share)
	}
	for _, n := range e.prog.Areas {
		total += n
	}
	var cs []cand
	for i, sid := range e.trackSkills() {
		s := e.ix.skills[sid]
		for li, l := range Levels {
			if e.skillStatus(sid, l) != StatusUnlocked {
				continue
			}
			got := 0.0
			if total > 0 {
				got = float64(e.prog.Areas[e.ix.area[s.Module]]) / float64(total) * 100
			}
			cs = append(cs, cand{sid, l, li, i, share[e.ix.area[s.Module]] - got})
			break
		}
	}
	if len(cs) == 0 {
		return "", ""
	}
	sort.SliceStable(cs, func(i, j int) bool {
		if cs[i].li != cs[j].li {
			return cs[i].li < cs[j].li
		}
		if cs[i].deficit != cs[j].deficit {
			return cs[i].deficit > cs[j].deficit
		}
		return cs[i].order < cs[j].order
	})
	return cs[0].skill, cs[0].level
}
