package engine

import (
	"encoding/json"
	"sort"
	"time"
)

// Progress is the learner's saved progress: progress.json in DBCanvas's data folder.
// DBCanvas writes it; the app only sends it.
type Progress struct {
	Schema int                     `json:"schema"`
	Rev    int64                   `json:"rev"`
	Track  string                  `json:"track,omitempty"`
	Packs  map[string]*PackState   `json:"packs"`
	Skills map[string]LevelsState  `json:"skills"`
	Cards  map[string]*Review      `json:"cards,omitempty"`
	Areas  map[string]int          `json:"areas,omitempty"` // practice events per area
	Days   []string                `json:"days,omitempty"`  // days with activity, YYYY-MM-DD
	Labs   map[string]*LabProgress `json:"labs,omitempty"`  // personal bests per lab
	// Open are lab instances set up on the cluster and not yet reset, so an app restart
	// still owns them.
	Open []OpenLab `json:"open,omitempty"`
	// Settings are the learner's choices; Daily counts today's practice against the goal.
	Settings *Settings `json:"settings,omitempty"`
	Daily    *Daily    `json:"daily,omitempty"`
	// Exams are the last finished mock exams, oldest first.
	Exams     []ExamResult `json:"exams,omitempty"`
	UpdatedAt string       `json:"updated_at,omitempty"`
	// Mode is how the learner plays: course (the skill map) or story; empty until chosen.
	Mode string `json:"mode,omitempty"`
	// Story is the learner's place in a story.
	Story *StoryState `json:"story,omitempty"`
	// Lessons is the learner's place in each level's lesson, by skill|level.
	Lessons map[string]*LessonState `json:"lessons,omitempty"`
	// Unknown keeps fields a newer version wrote.
	extra map[string]json.RawMessage
}

// Settings are the learner's choices, kept with the progress.
type Settings struct {
	// DailyGoal is how many practice steps (cards answered, labs checked, stages finished)
	// make a day's goal; 0 means the default.
	DailyGoal int `json:"daily_goal,omitempty"`
	// Motion is how the concept animations play: normal, slow or off.
	Motion string `json:"motion,omitempty"`
}

// DefaultDailyGoal is the goal when the learner has not chosen one.
const DefaultDailyGoal = 10

// Daily counts one day's practice steps.
type Daily struct {
	Day  string `json:"day"`
	Done int    `json:"done"`
}

// PackState is per-pack state.
type PackState struct {
	ContentVersion string   `json:"content_version"`
	Current        *Current `json:"current,omitempty"`
}

// Current is where the learner is.
type Current struct {
	Skill string `json:"skill"`
	Level string `json:"level"`
	Stage string `json:"stage"`
	Lab   string `json:"lab,omitempty"`
}

// LevelsState is a skill's state per level.
type LevelsState map[string]*LevelState

// LevelState is one level of one skill.
type LevelState struct {
	Status string `json:"status"` // in_progress | mastered | fluent
	Stage  string `json:"stage,omitempty"`
	// Streak counts consecutive correct answers per card while memorizing.
	Streak       map[string]int `json:"streak,omitempty"`
	GuidedPassed bool           `json:"guided_passed,omitempty"`
	Gate         *GatePass      `json:"gate,omitempty"`
	GateAttempts []GateAttempt  `json:"gate_attempts,omitempty"`
	// GateWait is set by a failed gate and cleared by any other activity, so a gate cannot
	// be retried by rapid guessing.
	GateWait     bool     `json:"gate_wait,omitempty"`
	Review       *Review  `json:"review,omitempty"`
	NeedsRefresh bool     `json:"needs_refresh,omitempty"`
	ReviewPasses []string `json:"review_passes,omitempty"` // days of reviews passed from memory under target time
	// CardsHash identifies the know-by-heart answers the gate was passed with; a pack update
	// that changes them marks the level for a refresh.
	CardsHash string `json:"cards_hash,omitempty"`
	// TestOut marks a gate taken directly, by a learner who already knows the skill.
	TestOut bool `json:"test_out,omitempty"`
	// LessonHash identifies the lesson the level was last seen with. When a pack update
	// rewrites a mastered level, mastery stays and NewContent asks the learner to look.
	LessonHash string `json:"lesson_hash,omitempty"`
	NewContent bool   `json:"new_content,omitempty"`
}

// GatePass records a passed gate.
type GatePass struct {
	PassedAt string  `json:"passed_at"`
	Recall   float64 `json:"recall"`
	LabSecs  int     `json:"lab_secs"`
	Hints    int     `json:"hints"`
}

// GateAttempt records a failed gate.
type GateAttempt struct {
	At     string   `json:"at"`
	Failed string   `json:"failed"` // recall | understanding | lab
	Missed []string `json:"missed,omitempty"`
}

// LabProgress is a lab's personal best.
type LabProgress struct {
	Best  int `json:"best,omitempty"`
	Last  int `json:"last,omitempty"`
	Count int `json:"count,omitempty"`
}

// OpenLab is a lab instance still on the cluster.
type OpenLab struct {
	Instance string `json:"instance"`
	Lab      string `json:"lab"`
	Skill    string `json:"skill"`
	Level    string `json:"level"`
	Kind     string `json:"kind"`
}

func newProgress() *Progress {
	return &Progress{Schema: 1, Packs: map[string]*PackState{}, Skills: map[string]LevelsState{},
		Cards: map[string]*Review{}, Areas: map[string]int{}, Labs: map[string]*LabProgress{}}
}

// parseProgress reads progress.json; an empty or unreadable file is a fresh start, and
// fields it does not know are kept.
func parseProgress(raw []byte) (*Progress, error) {
	p := newProgress()
	if len(raw) == 0 || string(raw) == "{}" || string(raw) == "null" {
		return p, nil
	}
	if err := json.Unmarshal(raw, p); err != nil {
		return newProgress(), err
	}
	var all map[string]json.RawMessage
	if json.Unmarshal(raw, &all) == nil {
		for _, k := range []string{"schema", "rev", "track", "packs", "skills", "cards", "areas", "days", "labs", "open", "settings", "daily", "exams", "updated_at", "mode", "story", "lessons"} {
			delete(all, k)
		}
		if len(all) > 0 {
			p.extra = all
		}
	}
	if p.Schema == 0 {
		p.Schema = 1
	}
	if p.Packs == nil {
		p.Packs = map[string]*PackState{}
	}
	if p.Skills == nil {
		p.Skills = map[string]LevelsState{}
	}
	if p.Cards == nil {
		p.Cards = map[string]*Review{}
	}
	if p.Areas == nil {
		p.Areas = map[string]int{}
	}
	if p.Labs == nil {
		p.Labs = map[string]*LabProgress{}
	}
	return p, nil
}

// marshal writes progress.json, with the fields a newer version wrote kept.
func (p *Progress) marshal() json.RawMessage {
	raw, _ := json.Marshal(p)
	if len(p.extra) == 0 {
		return raw
	}
	var m map[string]json.RawMessage
	json.Unmarshal(raw, &m)
	for k, v := range p.extra {
		if _, ok := m[k]; !ok {
			m[k] = v
		}
	}
	out, _ := json.Marshal(m)
	return out
}

func (p *Progress) level(skill, level string) *LevelState {
	ls := p.Skills[skill]
	if ls == nil {
		return nil
	}
	return ls[level]
}

// ensure returns a level's state, creating it in progress at the learn stage.
func (p *Progress) ensure(skill, level string) *LevelState {
	ls := p.Skills[skill]
	if ls == nil {
		ls = LevelsState{}
		p.Skills[skill] = ls
	}
	st := ls[level]
	if st == nil {
		st = &LevelState{Status: "in_progress", Stage: StageLearn}
		ls[level] = st
	}
	return st
}

// count adds a practice step to the day's count.
func (p *Progress) count(day string) {
	if p.Daily == nil || p.Daily.Day != day {
		p.Daily = &Daily{Day: day}
	}
	p.Daily.Done++
}

// goal is the day's goal and the steps done toward it.
func (p *Progress) goal(day string) (goal, done int) {
	goal = DefaultDailyGoal
	if p.Settings != nil && p.Settings.DailyGoal > 0 {
		goal = p.Settings.DailyGoal
	}
	if p.Daily != nil && p.Daily.Day == day {
		done = p.Daily.Done
	}
	return goal, done
}

// touch records a day of activity.
func (p *Progress) touch(day string) {
	for _, d := range p.Days {
		if d == day {
			return
		}
	}
	p.Days = append(p.Days, day)
	sort.Strings(p.Days)
	if len(p.Days) > 400 {
		p.Days = p.Days[len(p.Days)-400:]
	}
}

// streak counts the days in a row with activity up to today; one missed day is forgiven.
func streak(days []string, today time.Time) int {
	have := map[string]bool{}
	for _, d := range days {
		have[d] = true
	}
	n, forgiven := 0, false
	d := today
	if !have[d.Format("2006-01-02")] {
		d = d.AddDate(0, 0, -1) // today not yet practised: count up to yesterday
	}
	for i := 0; i < 400; i++ {
		if have[d.Format("2006-01-02")] {
			n++
		} else if !forgiven && n > 0 && have[d.AddDate(0, 0, -1).Format("2006-01-02")] {
			forgiven = true
		} else {
			break
		}
		d = d.AddDate(0, 0, -1)
	}
	return n
}

// clearGateWaits clears every failed gate's wait: any activity counts as the other one.
func (p *Progress) clearGateWaits() {
	for _, ls := range p.Skills {
		for _, st := range ls {
			st.GateWait = false
		}
	}
}
