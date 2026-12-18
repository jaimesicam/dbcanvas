package engine

import (
	"errors"
	"hash/fnv"
	"math"
	mrand "math/rand"
	"sort"
	"time"
)

// A mock exam (shown as a "Friday rush": the product never says exam, score or pass mark) is
// a timed run of tasks drawn from the whole track, weighted by its areas. Tasks run one at a
// time on the one cluster (each is set up, then checked and reset before the next), with no
// hints and no checks until the task is submitted.

// Exam sizes: tasks, and how much of the tasks' target times the clock allows.
var examSizes = map[string]struct {
	Tasks  int
	Factor float64
}{
	"short": {Tasks: 6, Factor: 1.5},
	"full":  {Tasks: 15, Factor: 1.5},
}

// ExamPassMark is the score, in percent, that passes a mock exam.
const ExamPassMark = 66

// examMaxWeight caps a ticket's points.
const examMaxWeight = 8

// examHistory is how many finished exams progress.json keeps.
const examHistory = 20

type examRun struct {
	ID    string `json:"id"`
	Track string `json:"track"`
	Size  string `json:"size"`
	// Variant is a full rush's variant: A, B… (the same tickets each time) or random.
	Variant  string     `json:"variant,omitempty"`
	State    string     `json:"state"` // running | grading | done
	Tasks    []examTask `json:"tasks"`
	Idx      int        `json:"idx"`
	Started  time.Time  `json:"started"`
	Limit    int        `json:"limit"` // seconds of task time: setting up and grading do not count
	Used     int        `json:"used"`  // seconds used by the tasks already submitted
	Ended    time.Time  `json:"ended,omitempty"`
	Score    int        `json:"score"` // percent of the weight passed
	PassMark int        `json:"passMark"`
	Passed   bool       `json:"passed"`
	TimeUp   bool       `json:"timeUp,omitempty"`
	// Kind is rush, or storm for a story's storm (Storm names it).
	Kind  string `json:"kind,omitempty"`
	Storm string `json:"storm,omitempty"`

	ending bool // finish after the current task is graded
}

type examTask struct {
	Lab    string   `json:"lab"`
	Skill  string   `json:"skill"`
	Level  string   `json:"level"`
	Area   string   `json:"area"`
	Title  string   `json:"title"`
	Weight int      `json:"weight"`
	State  string   `json:"state"` // pending | current | passed | failed | missed
	Secs   int      `json:"secs,omitempty"`
	Failed []string `json:"failed,omitempty"`
	Docs   []Link   `json:"docs,omitempty"`
	// Node marks a node-level ticket; Context is the kubeconfig context the ticket works in.
	Node    bool   `json:"node,omitempty"`
	Context string `json:"context,omitempty"`
	started time.Time
}

// ExamResult is a finished mock exam, kept in progress.json.
type ExamResult struct {
	At     string           `json:"at"`
	Track  string           `json:"track"`
	Size   string           `json:"size"`
	Score  int              `json:"score"`
	Passed bool             `json:"passed"`
	Secs   int              `json:"secs"`
	Tasks  []ExamTaskResult `json:"tasks"`
}

// ExamTaskResult is one task of a finished exam.
type ExamTaskResult struct {
	Lab   string `json:"lab"`
	Skill string `json:"skill"`
	Level string `json:"level"`
	Area  string `json:"area"`
	OK    bool   `json:"ok"`
}

// examCandidate is a lab the exam may draw.
type examCandidate struct {
	lab, skill, level, area string
	target                  int
	node                    bool
}

// examCandidates lists every lab of the current track whose skill the stack can run.
func (e *Engine) examCandidates() map[string][]examCandidate {
	out := map[string][]examCandidate{}
	t := e.ix.track
	if t == nil {
		return out
	}
	for _, tm := range t.Modules {
		m := e.ix.modules[tm.Module]
		if m == nil {
			continue
		}
		area := e.ix.area[m.ID]
		if area == AreaNone {
			continue
		}
		for _, sid := range m.Skills {
			s := e.ix.skills[sid]
			if s == nil {
				continue
			}
			if ok, _ := e.needsMet(s); !ok {
				continue
			}
			for _, lv := range Levels {
				l := s.Levels[lv]
				if l == nil {
					continue
				}
				for _, id := range append(append([]string(nil), l.Labs.Gate...), l.Labs.Guided) {
					lab := e.ix.labs[id]
					if id == "" || lab == nil {
						continue
					}
					out[area] = append(out[area], examCandidate{lab: id, skill: sid, level: lv, area: area, target: lab.TargetTime, node: lab.Scope == "node"})
				}
			}
		}
	}
	return out
}

// examPick draws n tasks: each area gets its share (largest remainders first), and within
// an area different skills come before a second lab of the same skill. Basic labs are drawn
// half as often as harder ones, which are closer to the exam.
func (e *Engine) examPick(n int, rng *mrand.Rand, minNode int) []examTask {
	cands := e.examCandidates()
	t := e.ix.track
	type quota struct {
		area string
		n    int
		rem  float64
	}
	var qs []quota
	total := 0
	for _, a := range t.Areas {
		if len(cands[a.ID]) == 0 || a.Share <= 0 {
			continue
		}
		total += a.Share
	}
	if total == 0 {
		return nil
	}
	got := 0
	for _, a := range t.Areas {
		if len(cands[a.ID]) == 0 || a.Share <= 0 {
			continue
		}
		x := float64(n) * float64(a.Share) / float64(total)
		k := int(math.Floor(x))
		qs = append(qs, quota{a.ID, k, x - float64(k)})
		got += k
	}
	sort.SliceStable(qs, func(i, j int) bool { return qs[i].rem > qs[j].rem })
	for i := 0; got < n && len(qs) > 0; i = (i + 1) % len(qs) {
		qs[i].n++
		got++
	}
	var tasks []examTask
	for _, q := range qs {
		pool := append([]examCandidate(nil), cands[q.area]...)
		rng.Shuffle(len(pool), func(i, j int) { pool[i], pool[j] = pool[j], pool[i] })
		// Harder levels first, at twice the weight: a stable sort on a random key.
		key := make(map[int]float64, len(pool))
		for i, c := range pool {
			w := 2.0
			if c.level == "basic" {
				w = 1.0
			}
			key[i] = rng.Float64() / w
		}
		idx := make([]int, len(pool))
		for i := range idx {
			idx[i] = i
		}
		sort.SliceStable(idx, func(a, b int) bool { return key[idx[a]] < key[idx[b]] })
		usedSkill, usedLab := map[string]bool{}, map[string]bool{}
		for pass := 0; pass < 2 && q.n > 0; pass++ {
			for _, i := range idx {
				c := pool[i]
				if q.n == 0 {
					break
				}
				if usedLab[c.lab] || (pass == 0 && usedSkill[c.skill]) {
					continue
				}
				usedLab[c.lab], usedSkill[c.skill] = true, true
				title := c.lab
				if l := e.ix.labs[c.lab]; l != nil && l.Title != "" {
					title = l.Title
				}
				// A point per target minute, from 2 to 8, so no single ticket (a 15-minute
				// capstone, say) decides a rush on its own.
				w := int(math.Round(float64(c.target) / 60))
				w = min(max(w, 2), examMaxWeight)
				tasks = append(tasks, examTask{Lab: c.lab, Skill: c.skill, Level: c.level, Area: c.area, Title: title, Weight: w, State: "pending"})
				q.n--
			}
		}
	}
	e.examNodeTickets(tasks, cands, rng, minNode)
	rng.Shuffle(len(tasks), func(i, j int) { tasks[i], tasks[j] = tasks[j], tasks[i] })
	return tasks
}

// examNodeTickets swaps cluster tickets for node-level ones of the same area until the rush has
// minNode of them (or no area has more to give), as a real exam mixes node work in.
func (e *Engine) examNodeTickets(tasks []examTask, cands map[string][]examCandidate, rng *mrand.Rand, minNode int) {
	used := map[string]bool{}
	have := 0
	for i := range tasks {
		used[tasks[i].Lab] = true
		if l := e.ix.labs[tasks[i].Lab]; l != nil && l.Scope == "node" {
			tasks[i].Node = true
			have++
		}
	}
	order := rng.Perm(len(tasks))
	for _, i := range order {
		if have >= minNode {
			return
		}
		if tasks[i].Node {
			continue
		}
		pool := cands[tasks[i].Area]
		for _, k := range rng.Perm(len(pool)) {
			c := pool[k]
			if !c.node || used[c.lab] {
				continue
			}
			title := c.lab
			if l := e.ix.labs[c.lab]; l != nil && l.Title != "" {
				title = l.Title
			}
			w := min(max(int(math.Round(float64(c.target)/60)), 2), examMaxWeight)
			tasks[i] = examTask{Lab: c.lab, Skill: c.skill, Level: c.level, Area: c.area, Title: title, Weight: w, State: "pending", Node: true}
			used[c.lab] = true
			have++
			break
		}
	}
}

func (e *Engine) examStart(size, variant string) error {
	if size == "" {
		size = "short"
	}
	sz, ok := examSizes[size]
	if !ok {
		return errors.New("a Friday rush is short or full")
	}
	if e.exam != nil && e.exam.State != "done" {
		return errors.New("a Friday rush is already running")
	}
	if e.lab != nil && !e.labFinished() {
		return errors.New("a lab is running: finish it or give up first")
	}
	if !e.online() {
		return errors.New("DBCanvas has not synced lately, so labs cannot run; is the stack running?")
	}
	if e.cluster.Error != "" {
		return errors.New(e.cluster.Error)
	}
	if e.ix.track == nil {
		return errors.New("no track is loaded")
	}
	r := e.ix.track.Rush
	if size != "full" || r == nil {
		tasks := e.examPick(sz.Tasks, e.rng, 0)
		if len(tasks) == 0 {
			return errors.New("this track has no labs this stack can run")
		}
		if err := e.examStartTasks(tasks, sz.Factor, "rush", ""); err != nil {
			return err
		}
		e.exam.Size = size
		return nil
	}
	// The track's full rush: a fixed variant draws from a seed of its own, so it is the same
	// tickets each time (as long as the stack runs the same skills); random draws afresh.
	rng := e.rng
	if variant == "" {
		variant = "random"
	}
	if variant != "random" {
		n := int(variant[0]-'A') + 1
		if len(variant) != 1 || n < 1 || n > r.FixedVariants {
			return errors.New("no such rush variant: " + variant)
		}
		h := fnv.New64a()
		h.Write([]byte(e.ix.track.ID + "/rush/" + variant))
		rng = mrand.New(mrand.NewSource(int64(h.Sum64())))
	}
	n := r.TicketsMin
	if r.TicketsMax > r.TicketsMin {
		n += rng.Intn(r.TicketsMax - r.TicketsMin + 1)
	}
	tasks := e.examPick(n, rng, r.MinNodeTickets)
	if len(tasks) == 0 {
		return errors.New("this track has no labs this stack can run")
	}
	if len(r.Contexts) > 0 {
		// Every context is used, then again; neighbours differ so each ticket starts with a switch.
		order := rng.Perm(len(r.Contexts))
		for i := range tasks {
			tasks[i].Context = r.Contexts[order[i%len(order)]]
		}
	}
	if err := e.examStartTasks(tasks, 0, "rush", ""); err != nil {
		return err
	}
	e.exam.Size, e.exam.Variant = size, variant
	e.exam.Limit = r.Minutes * 60
	return nil
}

// examStartTasks starts a run of the given tasks: a rush, or a story's storm.
func (e *Engine) examStartTasks(tasks []examTask, factor float64, kind, storm string) error {
	if e.exam != nil && e.exam.State != "done" {
		return errors.New("a Friday rush or a storm is already running")
	}
	if e.lab != nil && !e.labFinished() {
		return errors.New("a lab is running: finish it or give up first")
	}
	if !e.online() {
		return errors.New("DBCanvas has not synced lately, so labs cannot run; is the stack running?")
	}
	if e.cluster.Error != "" {
		return errors.New(e.cluster.Error)
	}
	if len(tasks) == 0 {
		return errors.New("there are no tickets this stack can run")
	}
	limit := 0
	for _, t := range tasks {
		if l := e.ix.labs[t.Lab]; l != nil {
			limit += l.TargetTime
		}
	}
	limit = int(math.Ceil(float64(limit)*factor/60)) * 60
	pass := ExamPassMark
	track := ""
	if t := e.ix.track; t != nil {
		track = t.ID
		if t.PassMark > 0 {
			pass = t.PassMark
		}
	}
	e.lab = nil
	e.exam = &examRun{ID: randID("ex"), Track: track, State: "running", Tasks: tasks,
		Started: e.now(), Limit: limit, PassMark: pass, Kind: kind, Storm: storm}
	e.event("exam_start", map[string]any{"track": track, "kind": kind, "storm": storm, "tasks": len(tasks), "limit": limit})
	e.examLaunch()
	return nil
}

// examLaunch sets up the current task's lab.
func (e *Engine) examLaunch() {
	x := e.exam
	t := &x.Tasks[x.Idx]
	t.State, t.started = "current", e.now()
	run := &labRun{ID: randID("cc"), Lab: t.Lab, Skill: t.Skill, Level: t.Level, Kind: "exam", State: "preflight"}
	e.lab = run
	e.prog.Open = append(e.prog.Open, OpenLab{Instance: run.ID, Lab: t.Lab, Skill: t.Skill, Level: t.Level, Kind: "exam"})
	e.save()
	if e.health != nil && e.health.OK && e.now().Sub(e.healthAt) < 10*time.Minute {
		run.State = "setup"
		e.pending[e.ask("setup", run.Lab, run.ID, e.rng.Int63())].Context = t.Context
	} else {
		e.ask("health", "", "", 0)
	}
}

func (e *Engine) examCurrent() (*examRun, *examTask, *labRun) {
	x := e.exam
	if x == nil || x.State == "done" || x.Idx >= len(x.Tasks) {
		return nil, nil, nil
	}
	l := e.lab
	if l == nil || l.Kind != "exam" {
		l = nil
	}
	return x, &x.Tasks[x.Idx], l
}

// examSubmit grades the current task and moves on. A task that never got set up is missed.
func (e *Engine) examSubmit(end bool) error {
	x, t, l := e.examCurrent()
	if x == nil {
		return errors.New("no Friday rush is running")
	}
	if x.State == "grading" {
		x.ending = x.ending || end
		return nil
	}
	x.ending = x.ending || end
	if l != nil && l.State == "ready" {
		x.State = "grading"
		l.Checking, l.passive, l.lastCheck = true, false, e.now()
		l.checkAction = e.ask("check", l.Lab, l.ID, 0)
		return nil
	}
	// Not set up (yet): nothing to grade, and no time used.
	t.State = "missed"
	if l != nil {
		switch l.State {
		case "preflight", "blocked":
			e.closeOpen(l.ID)
			e.examNext()
		case "setup":
			// Its setup result arrives later and is reset then (see examResult).
			x.State = "grading"
		default: // error: its reset was asked when the setup failed
			if l.Resetted {
				e.examNext()
			} else {
				x.State = "grading"
			}
		}
		return nil
	}
	e.examNext()
	return nil
}

// examGraded records the current task's grade and resets its lab; the next task starts
// when the reset is done.
func (e *Engine) examGraded(l *labRun, r Result) {
	x, t, _ := e.examCurrent()
	if x == nil {
		return
	}
	l.Checking = false
	if len(r.Checks) > 0 {
		l.Checks = r.Checks
	}
	from := t.started
	if !l.Started.IsZero() {
		from = l.Started
	}
	t.Secs = int(e.now().Sub(from).Seconds())
	if x.ending && x.TimeUp {
		t.Secs = max(0, x.Limit-x.Used)
	}
	x.Used += t.Secs
	if r.OK {
		t.State, l.State = "passed", "passed"
	} else {
		t.State, l.State = "failed", "failed"
		t.Failed = failedNames(r.Checks)
		if len(t.Failed) == 0 && r.Error != "" {
			t.Failed = []string{r.Error}
		}
	}
	if l.View != nil {
		t.Docs = l.View.Docs
	}
	e.event("exam_task", map[string]any{"exam": x.ID, "lab": t.Lab, "skill": t.Skill, "level": t.Level, "ok": r.OK, "secs": t.Secs})
	e.ask("reset", l.Lab, l.ID, 0)
}

// examNext moves to the next task, or ends the exam.
func (e *Engine) examNext() {
	x := e.exam
	e.lab = nil
	if x.ending || x.Idx+1 >= len(x.Tasks) {
		e.examFinish()
		return
	}
	x.Idx++
	x.State = "running"
	e.examLaunch()
}

func (e *Engine) examFinish() {
	x := e.exam
	for i := range x.Tasks {
		if x.Tasks[i].State == "pending" || x.Tasks[i].State == "current" {
			x.Tasks[i].State = "missed"
		}
		// The debrief names the docs page that would have solved every ticket not passed,
		// including those never set up.
		if x.Tasks[i].State != "passed" && len(x.Tasks[i].Docs) == 0 {
			if l := e.ix.labs[x.Tasks[i].Lab]; l != nil {
				x.Tasks[i].Docs = l.Docs
			}
		}
	}
	got, total := 0, 0
	res := ExamResult{At: e.now().In(e.tz).Format(time.RFC3339), Track: x.Track, Size: x.Size}
	for _, t := range x.Tasks {
		total += t.Weight
		if t.State == "passed" {
			got += t.Weight
		}
		res.Tasks = append(res.Tasks, ExamTaskResult{Lab: t.Lab, Skill: t.Skill, Level: t.Level, Area: t.Area, OK: t.State == "passed"})
	}
	if total > 0 {
		x.Score = int(math.Round(100 * float64(got) / float64(total)))
	}
	x.Passed = x.Score >= x.PassMark
	x.State, x.Ended = "done", e.now()
	res.Score, res.Passed, res.Secs = x.Score, x.Passed, x.Used
	if x.Kind == "storm" {
		e.stormFinished(x)
	} else {
		e.prog.Exams = append(e.prog.Exams, res)
	}
	if n := len(e.prog.Exams); n > examHistory {
		e.prog.Exams = e.prog.Exams[n-examHistory:]
	}
	e.prog.count(e.day())
	e.prog.touch(e.day())
	e.event("exam", map[string]any{"exam": x.ID, "track": x.Track, "size": x.Size, "score": x.Score, "passed": x.Passed, "secs": res.Secs, "timeUp": x.TimeUp})
	e.lab = nil
	e.save()
}

// examResult handles the results of the exam's own lab; it reports whether it did.
func (e *Engine) examResult(r Result, act *Action) bool {
	x, _, l := e.examCurrent()
	if x == nil || l == nil || l.ID != act.Instance {
		return false
	}
	switch r.Op {
	case "setup":
		if x.State == "grading" {
			// Submitted while it was still being set up: reset it, then move on.
			e.ask("reset", l.Lab, l.ID, 0)
			return true
		}
		return false // the usual setup handling
	case "check":
		if x.State != "grading" || l.checkAction != r.ID {
			return true // the exam never checks on its own
		}
		e.examGraded(l, r)
		return true
	case "reset":
		e.closeOpen(act.Instance)
		l.Resetted = true
		if x.State == "grading" {
			e.examNext()
		}
		return true
	}
	return false
}

// examLeft is the task time left: the clock runs only while a task is ready to work on.
func (e *Engine) examLeft() int {
	x := e.exam
	left := x.Limit - x.Used
	if l := e.lab; x.State == "running" && l != nil && l.Kind == "exam" && l.State == "ready" {
		left -= int(e.now().Sub(l.Started).Seconds())
	}
	return left
}

// examTick ends a running exam when its time is up.
func (e *Engine) examTick() {
	x := e.exam
	if x == nil || x.State != "running" || x.TimeUp {
		return
	}
	if e.examLeft() <= 0 {
		x.TimeUp = true
		e.rev++
		e.examSubmit(true)
	}
}

func (e *Engine) examRunning() bool { return e.exam != nil && e.exam.State != "done" }
