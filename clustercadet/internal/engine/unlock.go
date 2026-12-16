package engine

// Stages a level goes through.
const (
	StageLearn    = "learn"
	StageMemorize = "memorize"
	StageGuided   = "guided"
	StageGate     = "gate"
)

// Statuses shown for a skill level. Locked, unlocked and none are worked out; the rest
// are saved.
const (
	StatusNone       = "none" // the level has no content yet
	StatusLocked     = "locked"
	StatusUnlocked   = "unlocked"
	StatusInProgress = "in_progress"
	StatusMastered   = "mastered"
	StatusFluent     = "fluent"
	StatusNeeds      = "needs" // the stack lacks something the skill needs
)

func levelIndex(level string) int {
	for i, l := range Levels {
		if l == level {
			return i
		}
	}
	return -1
}

func masteredStatus(s string) bool { return s == StatusMastered || s == StatusFluent }

// skillLevelMastered: a level is mastered once its gate passed (fluent counts, and so does
// a mastered level that needs a refresh).
func (e *Engine) skillLevelMastered(skill, level string) bool {
	st := e.prog.level(skill, level)
	return st != nil && masteredStatus(st.Status)
}

// moduleLevelMastered: every skill of the module that has the level has mastered it. A module
// with no content at that level does not hold anything back.
func (e *Engine) moduleLevelMastered(moduleID, level string) bool {
	m := e.ix.modules[moduleID]
	if m == nil {
		return true
	}
	for _, sid := range m.Skills {
		s := e.ix.skills[sid]
		if s == nil || s.Levels[level] == nil {
			continue
		}
		if !e.skillLevelMastered(sid, level) {
			return false
		}
	}
	return true
}

// moduleHasLevel: some skill of the module has content at the level.
func (e *Engine) moduleHasLevel(moduleID, level string) bool {
	m := e.ix.modules[moduleID]
	if m == nil {
		return false
	}
	for _, sid := range m.Skills {
		if s := e.ix.skills[sid]; s != nil && s.Levels[level] != nil {
			return true
		}
	}
	return false
}

// moduleLevelUnlocked: level N of a module unlocks when level N of every module it requires,
// and level N-1 of the module itself, are mastered.
func (e *Engine) moduleLevelUnlocked(moduleID, level string) bool {
	i := levelIndex(level)
	if i < 0 {
		return false
	}
	for _, r := range e.ix.requires(moduleID) {
		if !e.moduleLevelMastered(r, level) {
			return false
		}
	}
	if i > 0 {
		prev := Levels[i-1]
		if !e.moduleHasLevel(moduleID, prev) || !e.moduleLevelMastered(moduleID, prev) {
			return false
		}
	}
	return true
}

// needsMet says whether the linked cluster has what a skill needs, and if not, what is missing.
func (e *Engine) needsMet(s *Skill) (bool, string) {
	if s.Needs.MinNodes > 0 && 1+len(e.cluster.Workers) < s.Needs.MinNodes && e.cluster.ControlPlane != "" {
		return false, "a cluster of " + itoa(s.Needs.MinNodes) + " or more nodes"
	}
	// A capability blocks only once DBCanvas has probed the cluster and not found it: what
	// the cluster cannot run is not offered.
	if e.cluster.Probed {
		for _, c := range s.Needs.Capabilities {
			if !has(e.cluster.Capabilities, c) {
				return false, capabilityName(c)
			}
		}
	}
	// Add-ons are installed by DBCanvas when a lab first needs them, so they never block.
	return true, ""
}

// skillStatus is a skill level's status as the map shows it.
func (e *Engine) skillStatus(skill, level string) string {
	s := e.ix.skills[skill]
	if s == nil || s.Levels[level] == nil {
		return StatusNone
	}
	if st := e.prog.level(skill, level); st != nil {
		if masteredStatus(st.Status) {
			return st.Status
		}
	}
	if !e.moduleLevelUnlocked(s.Module, level) {
		return StatusLocked
	}
	if ok, _ := e.needsMet(s); !ok {
		return StatusNeeds
	}
	if st := e.prog.level(skill, level); st != nil && st.Status == StatusInProgress {
		return StatusInProgress
	}
	return StatusUnlocked
}

// moduleStatus is a module level's status: none, locked, unlocked, in_progress, mastered or fluent.
func (e *Engine) moduleStatus(moduleID, level string) string {
	if !e.moduleHasLevel(moduleID, level) {
		return StatusNone
	}
	m := e.ix.modules[moduleID]
	all, fluent, any := true, true, false
	locked := true
	for _, sid := range m.Skills {
		st := e.skillStatus(sid, level)
		switch st {
		case StatusNone:
			continue
		case StatusFluent:
			any = true
			locked = false
		case StatusMastered:
			any, fluent = true, false
			locked = false
		case StatusInProgress:
			all, fluent, any, locked = false, false, true, false
		case StatusLocked:
			all, fluent = false, false
		default:
			all, fluent, locked = false, false, false
		}
	}
	switch {
	case all && fluent:
		return StatusFluent
	case all:
		return StatusMastered
	case any:
		return StatusInProgress
	case locked:
		return StatusLocked
	}
	return StatusUnlocked
}
