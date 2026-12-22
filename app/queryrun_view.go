package main

// Query Runner — what the page reads: a run's snapshot, sent as new seconds and
// segments since the last poll, and in full when the run is saved.

import (
	"time"
)

type qrCardView struct {
	ID         string       `json:"id"`
	Label      string       `json:"label"`
	Engine     string       `json:"engine,omitempty"`
	Server     string       `json:"server,omitempty"`
	StackID    int64        `json:"stackId,omitempty"`
	StackName  string       `json:"stackName,omitempty"`
	NodeID     string       `json:"nodeId,omitempty"`
	Database   string       `json:"database,omitempty"`
	Account    string       `json:"account,omitempty"` // when not the server's usual one
	SQL        string       `json:"sql,omitempty"`
	Status     string       `json:"status"`
	Why        string       `json:"why,omitempty"`
	Threads    int          `json:"threads"`
	StartedMs  *int64       `json:"startedMs,omitempty"`
	EndedMs    *int64       `json:"endedMs,omitempty"`
	GateOpen   *bool        `json:"gateOpen,omitempty"`
	GateValue  *float64     `json:"gateValue,omitempty"`
	Totals     qrTotals     `json:"totals"`
	Errors     []qrErrClass `json:"errors,omitempty"`
	Seconds    []qrSecond   `json:"seconds,omitempty"`
	Segments   [][]qrSeg    `json:"segments,omitempty"`
	Left       []qrLeftStmt `json:"left,omitempty"`
	Notes      []string     `json:"notes,omitempty"`
	Results    []qrResult   `json:"results,omitempty"`
	Statements []qrStmtLog  `json:"statements,omitempty"` // only in a saved run
	ServerIDs  []int64      `json:"serverIds,omitempty"`
}

type qrRunView struct {
	V        int    `json:"v"`
	ID       string `json:"id"`
	Scenario string `json:"scenario,omitempty"`
	// Status is running while the run lasts, then its outcome (done, done with errors,
	// failed, stopped), so the first version's History filters keep working.
	Status   string           `json:"status"`
	Phase    string           `json:"phase"`
	Outcome  string           `json:"outcome,omitempty"`
	Message  string           `json:"message,omitempty"`
	Steps    []string         `json:"steps,omitempty"`
	Start    string           `json:"start"`
	End      string           `json:"end,omitempty"`
	NowMs    int64            `json:"nowMs"`
	Since    int              `json:"since"`
	Cards    []qrCardView     `json:"cards"`
	Warnings []qrProblem      `json:"warnings,omitempty"`
	Expect   []qrExpectResult `json:"expectations,omitempty"`
	Note     string           `json:"note,omitempty"`
	Spec     *qrScenario      `json:"scenarioSpec,omitempty"`
	Faults   []qrFaultView    `json:"faults,omitempty"`
	Saved    bool             `json:"saved,omitempty"`
	Evidence *qrEvidenceView  `json:"evidence,omitempty"` // queryrun_evidence.go
	// Takes: the stacks and cores the run took, kept with the saved copy so GET …/takes and the
	// link to the cores answer after a restart (queryrun.go, qrSavedView).
	Takes []qrTakeResult `json:"takes,omitempty"`
	// The first version's runs carry queries; a v2 run fills them for its History row.
	Queries []qrQueryRow `json:"queries,omitempty"`
}

// qrQueryRow is the first version's per-query figures, still read by History.
type qrQueryRow struct {
	Index     int     `json:"index"`
	Label     string  `json:"label"`
	Engine    string  `json:"engine"`
	Status    string  `json:"status"`
	Executed  int64   `json:"executed"`
	Errors    int64   `json:"errors"`
	LastError string  `json:"lastError,omitempty"`
	LatAvgMs  float64 `json:"latAvgMs"`
	LatMaxMs  float64 `json:"latMaxMs"`
	LatP95Ms  float64 `json:"latP95Ms"`
	StackID   int64   `json:"stackId,omitempty"`
	StackName string  `json:"stackName,omitempty"`
	NodeID    string  `json:"nodeId,omitempty"`
	Database  string  `json:"database,omitempty"`
	SQL       string  `json:"sql,omitempty"`
}

// snapshot is the run from second `since` on. full adds what a saved run keeps for
// good: every second and segment, the statement logs and the scenario.
func (run *qrRun) snapshot(since int, full bool) qrRunView {
	run.mu.Lock()
	v := qrRunView{V: 2, ID: run.id, Scenario: run.scenario, Phase: run.phase, Outcome: run.outcome,
		Message: run.message, Steps: append([]string(nil), run.steps...), Warnings: run.warnings,
		Expect: run.checks, Note: run.note, Since: since}
	start, end := run.start, run.end
	run.mu.Unlock()
	if full {
		since = 0
		v.Since = 0
	}
	if since == 0 {
		sc := run.scenarioSpec()
		v.Spec = &sc
	}
	v.Status = "running"
	if v.Phase == "finished" {
		v.Status = v.Outcome
	}
	if !start.IsZero() {
		v.Start = start.Format(time.RFC3339Nano)
		ref := time.Now()
		if !end.IsZero() {
			ref = end
			v.End = end.Format(time.RFC3339Nano)
		}
		v.NowMs = ref.Sub(start).Milliseconds()
	}
	v.Faults = run.faultsView()
	for i, c := range run.cards {
		cv := c.view(since, full)
		v.Cards = append(v.Cards, cv)
		row := qrQueryRow{Index: i, Label: cv.Label, Engine: cv.Engine, Status: cv.Status,
			Executed: cv.Totals.Completed + cv.Totals.Failed + cv.Totals.Cut, Errors: cv.Totals.Failed,
			LatP95Ms: cv.Totals.P95, LatMaxMs: cv.Totals.MaxMs, StackID: cv.StackID, StackName: cv.StackName,
			NodeID: cv.NodeID, Database: cv.Database, SQL: cv.SQL}
		if len(cv.Errors) > 0 {
			row.LastError = cv.Errors[0].Message
		}
		v.Queries = append(v.Queries, row)
	}
	v.Evidence = run.evidenceView(since, full)
	return v
}

func (c *qrCard) view(since int, full bool) qrCardView {
	c.mu.Lock()
	cv := qrCardView{ID: c.spec.ID, Label: c.label, Engine: c.target.engine, Server: c.target.label,
		StackID: c.spec.StackID, StackName: c.target.stackName, NodeID: c.spec.NodeID, Database: c.spec.Database, Account: c.target.as,
		SQL: c.spec.SQL, Status: c.status, Why: c.why, Threads: c.spec.Threads,
		Left: append([]qrLeftStmt(nil), c.left...), Notes: append([]string(nil), c.notes...)}
	if c.rec != nil {
		if !c.startedAt.IsZero() {
			ms := c.rec.ms(c.startedAt)
			cv.StartedMs = &ms
		}
		if !c.endedAt.IsZero() {
			ms := c.rec.ms(c.endedAt)
			cv.EndedMs = &ms
		}
	}
	if since == 0 || full {
		cv.Results = append([]qrResult(nil), c.results...)
	}
	c.mu.Unlock()
	for _, s := range c.sessions {
		cv.ServerIDs = append(cv.ServerIDs, s.serverID)
	}
	if c.spec.Gate.Enabled {
		o := c.gateOpen.Load()
		cv.GateOpen = &o
		if x, ok := c.gateValue.Load().(float64); ok {
			cv.GateValue = &x
		}
	}
	if c.rec == nil {
		return cv
	}
	all := c.rec.seconds(0)
	cv.Totals = qrSumSeconds(all, 0, -1)
	cv.Errors = c.rec.errorClasses()
	// The last second is still filling, so it is sent again on the next poll.
	from := since - 1
	if from < 0 {
		from = 0
	}
	if from < len(all) {
		cv.Seconds = all[from:]
	}
	cv.Segments = c.rec.segments(int64(from) * 1000)
	if full {
		cv.Statements = c.rec.statements(0, 0, "")
	}
	return cv
}
