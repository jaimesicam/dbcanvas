package main

// Query Runner — scenarios: the whole form as YAML (cards, rules, expectations, a note
// on what to look for, and a cleanup), so an experiment can be saved, shared, shipped
// as a preset and published in an article as it is.

type qrScenario struct {
	Name       string          `json:"name" yaml:"name"`
	Note       string          `json:"note,omitempty" yaml:"note,omitempty"`
	Engines    []string        `json:"engines,omitempty" yaml:"engines,omitempty"`
	Creates    string          `json:"creates,omitempty" yaml:"creates,omitempty"` // what the preset creates, said before it loads
	Cards      []qrCardSpec    `json:"cards" yaml:"cards"`
	CleanupSQL string          `json:"cleanupSQL,omitempty" yaml:"cleanupSQL,omitempty"`
	Expect     []qrExpect      `json:"expect,omitempty" yaml:"expect,omitempty"`
	Evidence   *qrEvidenceSpec `json:"evidence,omitempty" yaml:"evidence,omitempty"`
	Faults     []qrFault       `json:"faults,omitempty" yaml:"faults,omitempty"`
	Preset     bool            `json:"preset,omitempty" yaml:"-"`
}

func (run *qrRun) scenarioSpec() qrScenario {
	run.mu.Lock()
	defer run.mu.Unlock()
	sc := run.sc
	sc.Name, sc.Cards, sc.CleanupSQL, sc.Expect = run.scenario, run.spec, run.cleanup, run.expect
	return sc
}
