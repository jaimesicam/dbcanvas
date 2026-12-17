package engine

import (
	"errors"
	"sort"
	"strings"
	"time"
)

// ---------------------------------------------------------------- lessons

// LessonState is the learner's place in one level's lesson: what each section saw, did,
// skipped or noted, and the section last open, so the page resumes there.
type LessonState struct {
	Sections map[string]*SectionState `json:"sections,omitempty"`
	Last     string                   `json:"last,omitempty"`
}

// SectionState is one section of a lesson.
type SectionState struct {
	Viewed bool `json:"viewed,omitempty"`
	// Done is set when the section's activity was done (an exercise passed, a command run,
	// a question answered); Skipped holds the reason when the learner skipped it.
	Done    bool   `json:"done,omitempty"`
	Skipped string `json:"skipped,omitempty"`
	Note    string `json:"note,omitempty"`
}

func lessonKey(skill, level string) string { return skill + "|" + level }

func (e *Engine) lessonState(skill, level string) *LessonState {
	if e.prog.Lessons == nil {
		e.prog.Lessons = map[string]*LessonState{}
	}
	k := lessonKey(skill, level)
	ls := e.prog.Lessons[k]
	if ls == nil {
		ls = &LessonState{Sections: map[string]*SectionState{}}
		e.prog.Lessons[k] = ls
	}
	if ls.Sections == nil {
		ls.Sections = map[string]*SectionState{}
	}
	return ls
}

// section records something about one section of a lesson. Exercises are never required:
// the learner moves on whenever they choose, and can come back to any section later.
func (e *Engine) section(m Move) error {
	_, l, err := e.levelOf(m.Skill, m.Level)
	if err != nil {
		return err
	}
	if !has(l.sectionIDs(), m.ID) {
		return errors.New("that section is not in the lesson")
	}
	ls := e.lessonState(m.Skill, m.Level)
	ss := ls.Sections[m.ID]
	if ss == nil {
		ss = &SectionState{}
		ls.Sections[m.ID] = ss
	}
	changed := false
	switch m.Kind {
	case "view":
		changed = !ss.Viewed || ls.Last != m.ID
		ss.Viewed, ls.Last = true, m.ID
	case "done":
		if !ss.Done {
			ss.Done, ss.Skipped, changed = true, "", true
			e.practised(m.Skill, m.Level)
			e.event("section", map[string]any{"skill": m.Skill, "level": m.Level, "section": m.ID, "done": true})
		}
	case "skip":
		ss.Skipped, changed = firstNonEmpty(trim(m.Text, 200), "skipped"), true
		e.event("section", map[string]any{"skill": m.Skill, "level": m.Level, "section": m.ID, "skipped": ss.Skipped})
	case "unskip":
		ss.Skipped, changed = "", true
	case "note":
		ss.Note, changed = trim(m.Text, 2000), true
	default:
		return errors.New("unknown section move")
	}
	if changed {
		e.save()
	}
	return nil
}

// sectionOfLab finds the level and section whose lesson holds an exercise.
func (e *Engine) sectionOfLab(lab string) (skill, level, section string) {
	for sid, s := range e.ix.skills {
		for lv, l := range s.Levels {
			if l == nil {
				continue
			}
			for _, sec := range l.Lesson {
				for _, raw := range sec.Blocks {
					if strings.Contains(string(raw), `"lab":"`+lab+`"`) {
						return sid, lv, sec.ID
					}
				}
			}
		}
	}
	return "", "", ""
}

// LessonView is a lesson's state as the page draws it, by lessonKey.
type LessonView = LessonState

// ---------------------------------------------------------------- exercises

// An exercise is a small checked task inside a lesson. It runs in its own cc-learn-*
// namespace, beside (not instead of) a lab, skips the preflight, and is never required.
// Only one exercise is on the cluster at a time: starting another resets the last first.

func (e *Engine) exStart(labID string) error {
	lab := e.ix.labs[labID]
	if lab == nil || lab.Kind != "exercise" {
		return errors.New("that exercise is not in the content packs")
	}
	if e.examRunning() {
		return errors.New("a Friday rush is running: exercises wait until it ends")
	}
	if l := e.lab; l != nil && l.Kind == "gate" && !e.labFinished() {
		return errors.New("a gate lab is running: exercises wait until it ends")
	}
	if !e.online() {
		return errors.New("DBCanvas has not synced lately, so exercises cannot run; is the stack running?")
	}
	if e.cluster.Error != "" {
		return errors.New(e.cluster.Error)
	}
	if x := e.ex; x != nil && x.Lab == labID && (x.State == "setup" || x.State == "ready" || x.State == "waiting") {
		return nil
	}
	skill, level, _ := e.sectionOfLab(labID)
	run := &labRun{ID: randID("cx"), Lab: labID, Skill: skill, Level: level, Kind: "exercise", State: "setup"}
	if lp := e.prog.Labs[labID]; lp != nil {
		run.Best = lp.Best
	}
	prev := e.ex
	e.ex = run
	e.prog.Open = append(e.prog.Open, OpenLab{Instance: run.ID, Lab: labID, Skill: skill, Level: level, Kind: "exercise"})
	e.save()
	if prev != nil && !prev.Resetted && prev.State != "error" {
		// The last exercise may share the namespace: it is reset first, and this one is set
		// up when that is done.
		run.State = "waiting"
		e.exWaitFor = prev.ID
		if prev.State != "resetting" {
			prev.State = "resetting"
			e.ask("reset", prev.Lab, prev.ID, 0)
		}
		return nil
	}
	e.ask("setup", labID, run.ID, e.rng.Int63())
	return nil
}

func (e *Engine) exCheck() error {
	x := e.ex
	if x == nil || x.State != "ready" {
		return errors.New("no exercise is ready to check")
	}
	if x.Checking {
		return nil
	}
	x.Checking, x.passive, x.lastCheck = true, false, e.now()
	x.checkAction = e.ask("check", x.Lab, x.ID, 0)
	return nil
}

func (e *Engine) exHint() (any, error) {
	x := e.ex
	if x == nil || x.View == nil || (x.State != "ready" && x.State != "passed") {
		return nil, errors.New("no exercise is running")
	}
	if x.Hints >= len(x.View.Hints) {
		return nil, errors.New("no more hints: Show me gives the solution")
	}
	x.Hints++
	e.event("hint", map[string]any{"lab": x.Lab, "skill": x.Skill, "level": x.Level, "kind": "exercise", "tier": x.Hints})
	return map[string]any{"hint": x.View.Hints[x.Hints-1], "tier": x.Hints}, nil
}

// exShow shows the solution; the exercise stays open, to be done with it in view.
func (e *Engine) exShow() error {
	x := e.ex
	if x == nil || x.View == nil {
		return errors.New("no exercise is running")
	}
	if !x.Shown {
		x.Shown = true
		e.event("exercise", map[string]any{"lab": x.Lab, "skill": x.Skill, "level": x.Level, "shown": true})
	}
	return nil
}

// exClose resets the exercise and puts it away.
func (e *Engine) exClose() error {
	x := e.ex
	if x == nil {
		return nil
	}
	if !x.Resetted && x.State != "resetting" && x.State != "error" {
		x.State = "resetting"
		e.ask("reset", x.Lab, x.ID, 0)
	}
	if x.State == "error" {
		e.closeOpen(x.ID)
	}
	e.ex = nil
	return nil
}

// exResult takes a result for an exercise instance; it reports whether it was one.
func (e *Engine) exResult(r Result, act *Action) bool {
	if !strings.HasPrefix(act.Instance, "cx") {
		return false
	}
	x := e.ex
	switch r.Op {
	case "reset":
		e.closeOpen(act.Instance)
		if x != nil && x.ID == act.Instance {
			x.Resetted = true
			if x.State == "resetting" {
				x.State = "closed"
			}
		}
		if x != nil && x.State == "waiting" && e.exWaitFor == act.Instance {
			e.exWaitFor = ""
			x.State = "setup"
			e.ask("setup", x.Lab, x.ID, e.rng.Int63())
		}
	case "setup":
		if x == nil || x.ID != act.Instance || x.State != "setup" {
			return true
		}
		if !r.OK || r.Lab == nil {
			x.State, x.Error = "error", firstNonEmpty(r.Error, "the exercise could not be set up")
			e.ask("reset", x.Lab, x.ID, 0)
			return true
		}
		x.State, x.View, x.Started = "ready", r.Lab, e.now()
		for _, n := range r.Lab.Checks {
			x.Checks = append(x.Checks, CheckResult{Name: n})
		}
	case "check":
		if x == nil || x.ID != act.Instance || x.State != "ready" {
			return true
		}
		x.Checking = false
		if len(r.Checks) > 0 {
			x.Checks = r.Checks
		}
		x.Error = ""
		if r.Error != "" && len(r.Checks) == 0 {
			x.Error = r.Error
		}
		if !r.OK {
			if x.passive {
				return true
			}
			e.event("exercise", map[string]any{"lab": x.Lab, "skill": x.Skill, "level": x.Level, "ok": false, "failed": failedNames(r.Checks)})
			return true
		}
		x.Secs = int(e.now().Sub(x.Started).Seconds())
		x.State = "passed"
		lp := e.prog.Labs[x.Lab]
		if lp == nil {
			lp = &LabProgress{}
			e.prog.Labs[x.Lab] = lp
		}
		x.Best = lp.Best
		lp.Last, lp.Count = x.Secs, lp.Count+1
		if lp.Best == 0 || x.Secs < lp.Best {
			lp.Best = x.Secs
		}
		e.event("exercise", map[string]any{"lab": x.Lab, "skill": x.Skill, "level": x.Level, "ok": true, "secs": x.Secs, "hints": x.Hints, "shown": x.Shown})
		if skill, level, sec := e.sectionOfLab(x.Lab); sec != "" {
			ls := e.lessonState(skill, level)
			ss := ls.Sections[sec]
			if ss == nil {
				ss = &SectionState{}
				ls.Sections[sec] = ss
			}
			ss.Done, ss.Skipped = true, ""
		}
		e.practised(x.Skill, x.Level)
		e.save()
	default:
		return false
	}
	return true
}

// ---------------------------------------------------------------- drills

// drillRun is a set of drills: the labs in order, and how each went.
type drillRun struct {
	Mode    string        `json:"mode"` // warmup | weak | area | timed
	Area    string        `json:"area,omitempty"`
	Queue   []string      `json:"queue"`
	Idx     int           `json:"idx"`
	Results []DrillResult `json:"results,omitempty"`
	Started time.Time     `json:"started"`
}

// DrillResult is how one drill of a set went.
type DrillResult struct {
	Lab    string `json:"lab"`
	OK     bool   `json:"ok"`
	Secs   int    `json:"secs,omitempty"`
	Target int    `json:"target,omitempty"`
	Best   bool   `json:"best,omitempty"` // a new personal best
}

// drillSizes is how many drills each mode picks.
var drillSizes = map[string]int{"warmup": 5, "weak": 5, "area": 6, "timed": 10}

// drillPool is every drill on the current track whose skill the learner can reach: its
// module is unlocked at Basic at least (a drill of a locked skill may need what is not
// taught yet), and its capabilities are met.
func (e *Engine) drillPool(area string) []*Lab {
	areas := map[string]bool{}
	if t := e.ix.track; t != nil {
		for _, a := range t.Areas {
			areas[a.ID] = true
		}
	}
	skills := map[string]bool{}
	for _, s := range e.trackSkills() {
		skills[s] = true
	}
	var open, all []*Lab
	for _, l := range e.ix.labs {
		if l.Kind != "drill" || !areas[l.Area] || !skills[l.Skill] || (area != "" && l.Area != area) {
			continue
		}
		s := e.ix.skills[l.Skill]
		if ok, _ := e.needsMet(s); !ok {
			continue
		}
		all = append(all, l)
		if st := e.skillStatus(l.Skill, "basic"); st != StatusLocked && st != StatusNone {
			open = append(open, l)
		}
	}
	sort.Slice(open, func(i, j int) bool { return open[i].ID < open[j].ID })
	sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	if len(open) == 0 {
		return all
	}
	return open
}

// weakness scores a drill for Weak spots: drills tried and never passed, over their target,
// of a skill that needs a refresh, failed a gate, or has lapsed cards.
func (e *Engine) weakness(l *Lab) int {
	n := 0
	if lp := e.prog.Labs[l.ID]; lp != nil {
		if lp.Best == 0 {
			n += 3
		} else if l.TargetTime > 0 && lp.Best > l.TargetTime {
			n += 2
		}
	}
	for _, lv := range Levels {
		st := e.prog.level(l.Skill, lv)
		if st == nil {
			continue
		}
		if st.NeedsRefresh {
			n += 2
		}
		if len(st.GateAttempts) > 0 && !masteredStatus(st.Status) {
			n++
		}
	}
	prefix := l.Skill + "/"
	for id, r := range e.prog.Cards {
		if strings.HasPrefix(id, prefix) && r.Lapses > 0 {
			n++
			break
		}
	}
	return n
}

func (e *Engine) drillSet(mode, area string) error {
	size := drillSizes[mode]
	if size == 0 {
		return errors.New("unknown drill mode")
	}
	if mode != "area" {
		area = ""
	} else if area == "" {
		return errors.New("pick an area")
	}
	if l := e.lab; l != nil && !e.labFinished() {
		return errors.New("a lab is running: finish it or give up first")
	}
	pool := e.drillPool(area)
	if len(pool) == 0 {
		return errors.New("no drills are open yet: start a module on the skill map first")
	}
	e.rng.Shuffle(len(pool), func(i, j int) { pool[i], pool[j] = pool[j], pool[i] })
	if mode == "weak" {
		sort.SliceStable(pool, func(i, j int) bool { return e.weakness(pool[i]) > e.weakness(pool[j]) })
	} else if mode == "warmup" || mode == "timed" {
		// A mix of areas: one drill per area in turn, as far as the pool goes.
		by := map[string][]*Lab{}
		var order []string
		for _, l := range pool {
			if by[l.Area] == nil {
				order = append(order, l.Area)
			}
			by[l.Area] = append(by[l.Area], l)
		}
		var mixed []*Lab
		for len(mixed) < len(pool) {
			for _, a := range order {
				if len(by[a]) > 0 {
					mixed = append(mixed, by[a][0])
					by[a] = by[a][1:]
				}
			}
		}
		pool = mixed
	}
	if len(pool) > size {
		pool = pool[:size]
	}
	d := &drillRun{Mode: mode, Area: area, Started: e.now()}
	for _, l := range pool {
		d.Queue = append(d.Queue, l.ID)
	}
	e.drills = d
	e.lab = nil
	return e.drillStart()
}

// drillStart starts the set's current drill.
func (e *Engine) drillStart() error {
	d := e.drills
	if d == nil || d.Idx >= len(d.Queue) {
		return errors.New("no drill is next")
	}
	if l := e.lab; l != nil && !e.labFinished() {
		return errors.New("a lab is running: finish it or give up first")
	}
	if e.examRunning() {
		return errors.New("a Friday rush is running: finish or end it first")
	}
	if !e.online() {
		return errors.New("DBCanvas has not synced lately, so drills cannot run; is the stack running?")
	}
	if e.cluster.Error != "" {
		return errors.New(e.cluster.Error)
	}
	lab := e.ix.labs[d.Queue[d.Idx]]
	if lab == nil {
		return errors.New("that drill is not in the content packs")
	}
	run := &labRun{ID: randID("cd"), Lab: lab.ID, Skill: lab.Skill, Kind: "drill", State: "preflight"}
	if lp := e.prog.Labs[lab.ID]; lp != nil {
		run.Best = lp.Best
	}
	e.lab = run
	e.prog.Open = append(e.prog.Open, OpenLab{Instance: run.ID, Lab: lab.ID, Skill: lab.Skill, Kind: "drill"})
	e.save()
	// One preflight for a whole set: a recent healthy one is enough.
	if e.health != nil && e.health.OK && e.now().Sub(e.healthAt) < 10*time.Minute {
		run.State = "setup"
		e.ask("setup", lab.ID, run.ID, e.rng.Int63())
	} else {
		e.ask("health", "", "", 0)
	}
	return nil
}

// drillDone records how the set's current drill went: passed or given up.
func (e *Engine) drillDone(l *labRun, ok bool) {
	d := e.drills
	if d == nil || d.Idx >= len(d.Queue) || d.Queue[d.Idx] != l.Lab {
		return
	}
	r := DrillResult{Lab: l.Lab, OK: ok}
	if l.View != nil {
		r.Target = l.View.TargetTime
	}
	if ok {
		r.Secs = l.Secs
		r.Best = l.Best == 0 || l.Secs < l.Best
	} else if e.prog.Labs[l.Lab] == nil {
		// A drill given up before any pass is tried but never done: weak spots put it first.
		e.prog.Labs[l.Lab] = &LabProgress{Count: 1}
	}
	d.Results = append(d.Results, r)
}

// drillNext moves the set on after a drill is closed, and starts the next one.
func (e *Engine) drillNext() error {
	d := e.drills
	if d == nil {
		return errors.New("no drill set is running")
	}
	if l := e.lab; l != nil && l.Kind == "drill" {
		if !e.labFinished() {
			return errors.New("finish the drill or give up first")
		}
		if l.State == "blocked" || l.State == "error" {
			e.closeOpen(l.ID)
		}
		e.lab = nil
	}
	if len(d.Results) > d.Idx {
		d.Idx = len(d.Results)
	} else {
		// Closed without a result (set-up failed): it counts as skipped.
		d.Results = append(d.Results, DrillResult{Lab: d.Queue[d.Idx]})
		d.Idx++
	}
	if d.Idx >= len(d.Queue) {
		e.event("drills", map[string]any{"mode": d.Mode, "area": d.Area, "results": d.Results})
		return nil
	}
	return e.drillStart()
}

func (e *Engine) drillEnd() error {
	if l := e.lab; l != nil && l.Kind == "drill" {
		if !e.labFinished() {
			l.State = "failed"
			e.ask("reset", l.Lab, l.ID, 0)
		}
		e.lab = nil
	}
	if d := e.drills; d != nil && len(d.Results) > 0 && d.Idx < len(d.Queue) {
		e.event("drills", map[string]any{"mode": d.Mode, "area": d.Area, "results": d.Results, "ended": true})
	}
	e.drills = nil
	return nil
}

// ---------------------------------------------------------------- reviews: the most at risk

// atRisk orders due cards with the most overdue, then the least stable, first.
func (e *Engine) atRisk(cards []string) {
	sort.SliceStable(cards, func(i, j int) bool {
		a, b := e.prog.Cards[cards[i]], e.prog.Cards[cards[j]]
		if a.Due != b.Due {
			return a.Due < b.Due
		}
		return a.Stability < b.Stability
	})
}

// ---------------------------------------------------------------- capabilities

var capabilityNames = map[string]string{
	"kernel.apparmor":  "nodes with AppArmor (the VM-node template)",
	"kernel.btf":       "nodes with eBPF and BTF (the VM-node template)",
	"kernel.wireguard": "nodes with WireGuard in the kernel",
	"runtime.runsc":    "nodes that can run gVisor (the VM-node template)",
	"runtime.vm":       "virtual machine nodes, each with its own kernel (the VM-node template)",
	"cni.calico":       "a cluster with the Calico pod network",
	"cni.cilium":       "a cluster with the Cilium pod network",
}

func capabilityName(c string) string {
	if n := capabilityNames[c]; n != "" {
		return n
	}
	return c
}

// ---------------------------------------------------------------- new content in a level

// newCards schedules, for a level already mastered, the know-by-heart cards a pack update
// added: they come up with today's reviews, and the level is marked as having new content.
// Mastery stays.
func (e *Engine) newCards(skill, level string, l *Level, ls *LevelState) bool {
	added := false
	for _, c := range l.KnowByHeart {
		if e.prog.Cards[c.ID] == nil {
			e.prog.Cards[c.ID] = &Review{Due: e.day()}
			added = true
		}
	}
	return added
}
