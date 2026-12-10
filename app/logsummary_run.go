package main

// logsummary_run.go — Run in DBCanvas: Generate's plan carried out on a lab, and
// the lines it produced compared with the original's, record for record.
//
// The run builds the lab with the stack file Generate wrote, waits for it, performs the
// actions on the lab's nodes at the original's offsets, collects the lab's logs, and reads
// them with the same rules as any bundle. The match report then puts the original incident
// beside the reproduction's: each record the original has, found or not on the same node,
// how far its timing is from the original's, and what the reproduction wrote that the
// original did not. A run that reproduces the incident is kept as a lab case, with the
// actions it performed as its truth: the next upload that looks like it is
// told what was done.
//
// Safety: a run acts only on the stack it built. Commands for any other server
// stay text to copy.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"
)

// lsRunDeployTimeout bounds how long a lab may take to come up.
const lsRunDeployTimeout = 30 * time.Minute

// lsRunSettle is how long the lab is left alone before the first action, and after the last
// one before its logs are read: long enough for a member that was killed and started again
// to rejoin and say so.
var (
	lsRunSettleBefore = 45 * time.Second
	lsRunSettleAfter  = 90 * time.Second
)

type lsRunStep struct {
	TS   float64 `json:"ts"`
	Text string  `json:"text"`
	Err  bool    `json:"err,omitempty"`
}

type lsRunAction struct {
	lsAction
	Undo   bool    `json:"isUndo,omitempty"`
	Ran    float64 `json:"ran,omitempty"` // when it was carried out
	Out    string  `json:"out,omitempty"`
	Err    string  `json:"err,omitempty"`
	Manual bool    `json:"manual,omitempty"` // not something a run can do: left out
}

type lsRunView struct {
	ID       string        `json:"id"`
	Bundle   string        `json:"bundle"`
	Incident string        `json:"incident"`
	Title    string        `json:"title"`
	Stack    string        `json:"stack"`
	StackID  int64         `json:"stackId,omitempty"`
	Phase    string        `json:"phase"` // deploy | settle | actions | settle-after | collect | match | done | failed
	Started  float64       `json:"started"`
	Done     bool          `json:"done"`
	Error    string        `json:"error,omitempty"`
	Log      []lsRunStep   `json:"log"`
	Actions  []lsRunAction `json:"actions"`
	Repro    string        `json:"reproBundle,omitempty"`
	Match    *lsMatch      `json:"match,omitempty"`
	LabCase  string        `json:"labCase,omitempty"`
}

type lsRun struct {
	lsRunView
	mu   sync.Mutex
	plan lsRepro
}

var lsRuns = struct {
	sync.Mutex
	m map[string]*lsRun
}{m: map[string]*lsRun{}}

func (run *lsRun) logf(isErr bool, format string, args ...any) {
	run.mu.Lock()
	defer run.mu.Unlock()
	run.Log = append(run.Log, lsRunStep{TS: lsNow(), Text: fmt.Sprintf(format, args...), Err: isErr})
}

func (run *lsRun) phase(p string) {
	run.mu.Lock()
	run.Phase = p
	run.mu.Unlock()
}

func (run *lsRun) snapshot() lsRunView {
	run.mu.Lock()
	defer run.mu.Unlock()
	cp := run.lsRunView
	cp.Log = append([]lsRunStep{}, run.Log...)
	cp.Actions = append([]lsRunAction{}, run.Actions...)
	return cp
}

func lsNow() float64 { return float64(time.Now().UnixNano()) / 1e9 }

// ------------------------------------------------------------------ the match report

type lsMatchRow struct {
	Label   string   `json:"label"`
	Node    string   `json:"node"`    // in the original
	LabNode string   `json:"labNode"` // in the lab
	Kind    string   `json:"kind"`    // recorded | absent
	OrigEv  int      `json:"origEv"`
	OrigAt  float64  `json:"origAt"` // seconds after the first action
	Found   bool     `json:"found"`
	Ev      int      `json:"ev,omitempty"` // in the reproduction's bundle
	At      *float64 `json:"at,omitempty"`
	Diff    float64  `json:"diff,omitempty"` // |at − origAt|, recorded records only
}

type lsMatchNew struct {
	Label string  `json:"label"`
	Node  string  `json:"node"`
	Ev    int     `json:"ev"`
	At    float64 `json:"at"`
	Sev   string  `json:"sev"`
}

type lsMatch struct {
	Incident      string       `json:"incident"`
	ReproIncident string       `json:"reproIncident,omitempty"`
	ReproTitle    string       `json:"reproTitle,omitempty"`
	Rows          []lsMatchRow `json:"rows"`
	New           []lsMatchNew `json:"new,omitempty"`
	Found         int          `json:"found"`
	Total         int          `json:"total"`
	MaxDiff       float64      `json:"maxDiff"`
	Reproduced    bool         `json:"reproduced"`
	Summary       string       `json:"summary"`
}

// lsMatchTolerance is the share of the original's records a run must write again to count
// as a reproduction.
const lsMatchTolerance = 0.8

// lsMatchIncident compares the original incident with what a run wrote. t0 is the
// original's first action and runT0 the run's; times are compared as offsets from them.
func lsMatchIncident(ob *lsBundle, inc lsIncident, labMap map[string]string, t0 float64, rb *lsBundle, runT0 float64) lsMatch {
	m := lsMatch{Incident: inc.ID}
	// The reproduction's incident: the one that shares most of the original's record kinds,
	// among those that begin after the run started acting.
	sig := lsIncSignature(inc)
	have := map[string]bool{}
	for _, l := range sig {
		have[l] = true
	}
	var best *lsIncident
	bestScore := -1.0
	rincs := lsBuildIncidents(rb)
	for i := range rincs {
		ri := &rincs[i]
		if ri.To < runT0-60 {
			continue
		}
		shared, union := 0, map[string]bool{}
		for _, l := range sig {
			union[l] = true
		}
		for _, l := range lsIncSignature(*ri) {
			union[l] = true
			if have[l] {
				shared++
			}
		}
		if s := float64(shared) / float64(max(len(union), 1)); s > bestScore {
			best, bestScore = ri, s
		}
	}
	if best != nil {
		m.ReproIncident, m.ReproTitle = best.ID, best.Title
	}

	// Each of the original's records, looked for on the same node, in order, nearest to
	// where the original had it.
	used := map[int]bool{}
	for _, st := range inc.Steps {
		node := lsNode(ob, st.Src)
		row := lsMatchRow{Label: st.Label, Node: node, LabNode: lsOr(labMap[node], node), Kind: st.Kind,
			OrigEv: st.Ev, OrigAt: math.Round((st.TS-t0)*10) / 10}
		bestEv, bestD := -1, math.MaxFloat64
		for i := range rb.Events {
			e := &rb.Events[i]
			if used[e.No] || e.Label != st.Label || lsNode(rb, e.Src) != row.LabNode || e.TS < runT0-90 {
				continue
			}
			if d := math.Abs((e.TS - runT0) - row.OrigAt); d < bestD {
				bestEv, bestD = i, d
			}
		}
		if bestEv >= 0 {
			e := &rb.Events[bestEv]
			used[e.No] = true
			at := math.Round((e.TS-runT0)*10) / 10
			row.Found, row.Ev, row.At = true, e.No, &at
			if st.Kind != "absent" {
				row.Diff = math.Round(math.Abs(at-row.OrigAt)*10) / 10
				m.MaxDiff = math.Max(m.MaxDiff, row.Diff)
			}
			m.Found++
		}
		m.Total++
		m.Rows = append(m.Rows, row)
	}
	// What the reproduction's incident has that the original does not.
	if best != nil {
		for _, st := range best.Steps {
			if used[st.Ev] || len(m.New) >= 12 {
				continue
			}
			m.New = append(m.New, lsMatchNew{Label: st.Label, Node: lsNode(rb, st.Src), Ev: st.Ev,
				At: math.Round((st.TS-runT0)*10) / 10, Sev: st.Sev})
		}
	}
	m.Reproduced = m.Total > 0 && float64(m.Found) >= lsMatchTolerance*float64(m.Total)
	verb := "Reproduced"
	if !m.Reproduced {
		verb = "Not reproduced"
	}
	m.Summary = fmt.Sprintf("%s: %d of %d records written again", verb, m.Found, m.Total)
	if m.Found > 0 {
		m.Summary += fmt.Sprintf(", timings within %.0f s", math.Ceil(m.MaxDiff))
	}
	if len(m.New) > 0 {
		m.Summary += fmt.Sprintf("; %d record(s) the original does not have", len(m.New))
	}
	m.Summary += "."
	return m
}

// ------------------------------------------------------------------ carrying it out

// lsRunUnitScript acts on whichever database service is active on the node: the unit name
// differs by engine, OS and role (a PXC member that bootstrapped runs as mysql@bootstrap).
func lsRunUnitScript(verb string) string {
	return `u=$(systemctl list-units --type=service --state=active --no-legend --plain 2>/dev/null | awk '{print $1}' | grep -E '^(mysql|mysqld|mariadb|postgresql|patroni|mongod|valkey|redis)' | head -1)
[ -n "$u" ] || { echo "no active database service" >&2; exit 1; }
systemctl ` + verb + ` "$u" && echo "` + verb + ` $u"`
}

// A partition is not a command in the node: DBCanvas applies it from outside, on the node's
// database and cluster ports, the way a node's own network shaping is applied (netem.go).
const (
	lsRunCut    = "@netem-cut"
	lsRunHeal   = "@netem-heal"
	lsRunSwitch = "@switchover" // DBCanvas's own switchover, to the action's node
)

// lsRunScript is the command a run carries out for an action, and whether it can at all.
func lsRunScript(a lsAction, undo bool) (string, bool) {
	switch a.Do {
	case "kill":
		if undo {
			return perfSimRestartScript, true
		}
		return perfSimKillScript, true
	case "stop":
		return lsRunUnitScript("stop"), true
	case "restart":
		return lsRunUnitScript("restart"), true
	case "start":
		return lsRunUnitScript("start"), true
	case "switchover":
		return lsRunSwitch, !undo
	case "partition":
		if undo {
			return lsRunHeal, true
		}
		return lsRunCut, true
	case "freeze", "stopapplier", "ftwrl":
		if undo {
			return a.Undo, a.Undo != ""
		}
		return a.Cmd, true
	}
	return "", false // dupkey and partition need a second node's part, or a person
}

// lsRunBy says what a run did for an action, in the words a truth file uses.
func lsRunBy(a lsRunAction) string {
	switch {
	case a.Do == "kill" && a.Undo:
		switch {
		case strings.Contains(a.Out, "already running"):
			return "its service manager had already started it again"
		case a.Out == "":
			return "start the killed service again, if its service manager has not"
		}
		return "started the killed service again"
	case a.Do == "kill":
		return "SIGKILL to the database processes"
	case a.Do == "switchover":
		return "DBCanvas switchover to this node"
	case a.Do == "partition" && a.Undo:
		return "the cut ended: its database ports were opened again"
	case a.Do == "partition":
		return "100% packet loss on its database and cluster ports"
	case a.Do == "stop" || a.Do == "restart" || a.Do == "start":
		return "systemctl " + a.Do + " of the database service"
	}
	return strings.SplitN(strings.TrimSpace(a.Cmd), "\n", 2)[0]
}

// lsRunPrincipal is who the run acts as: the requester, with their token's limits.
func (a *App) lsRunRequest(p principal, method, path string, body any) *http.Request {
	var buf bytes.Buffer
	if body != nil {
		json.NewEncoder(&buf).Encode(body)
	}
	req, _ := http.NewRequestWithContext(context.Background(), method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	return withPrincipal(req, p)
}

type lsRecorder struct {
	h    http.Header
	code int
	buf  bytes.Buffer
}

func (r *lsRecorder) Header() http.Header         { return r.h }
func (r *lsRecorder) Write(b []byte) (int, error) { return r.buf.Write(b) }
func (r *lsRecorder) WriteHeader(code int)        { r.code = code }

func lsCall(h func(http.ResponseWriter, *http.Request), req *http.Request) (int, []byte) {
	rec := &lsRecorder{h: http.Header{}, code: http.StatusOK}
	h(rec, req)
	return rec.code, rec.buf.Bytes()
}

func lsAPIError(body []byte) string {
	var e struct {
		Error  string  `json:"error"`
		Issues []issue `json:"issues"`
	}
	if json.Unmarshal(body, &e) == nil {
		if e.Error != "" {
			return e.Error
		}
		var msgs []string
		for _, i := range e.Issues {
			msgs = append(msgs, i.Message)
		}
		if len(msgs) > 0 {
			return strings.Join(msgs, "; ")
		}
	}
	return strings.TrimSpace(string(body))
}

var lsRunNameRe = regexp.MustCompile(`[^a-z0-9-]+`)

func (a *App) lsRunExec(ctx context.Context, st Stack, label, script string, timeout time.Duration, u User) (string, error) {
	doc := buildDoc(st)
	for _, n := range doc.Nodes {
		if n.Label != label {
			continue
		}
		if script == lsRunSwitch {
			c, cancel := context.WithTimeout(ctx, timeout+2*time.Minute)
			defer cancel()
			t, err := a.switchTopology(st, n.ID)
			if err != nil {
				return "", err
			}
			lines, _, err := a.switchPrimary(c, st, t, n.ID, u)
			return strings.Join(lines, "\n"), err
		}
		cid := a.containerOf(st.ID, n.ID)
		if cid == "" {
			return "", fmt.Errorf("%s has no running container", label)
		}
		c, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		eng := a.nodeEngine(st, n.Type)
		switch script {
		case lsRunCut:
			ports := netemPortsFor(n.Type)
			if len(ports) == 0 {
				return "", fmt.Errorf("%s has no database ports DBCanvas can shape", label)
			}
			return applyNetem(c, eng, cid, clampNetem(0, 0, 100, 0, false, ports))
		case lsRunHeal:
			// Back to what the node's own design asks for, which is usually nothing.
			return applyNetem(c, eng, cid, nodeNetemSpec(n))
		}
		res, err := eng.Exec(c, cid, []string{"sh", "-c", script}, nil)
		out := strings.TrimSpace(res.Stdout + "\n" + res.Stderr)
		if err != nil {
			return out, err
		}
		if res.Code != 0 {
			return out, fmt.Errorf("exit status %d", res.Code)
		}
		return out, nil
	}
	return "", fmt.Errorf("the lab has no node called %s", label)
}

func (a *App) lsRunGo(run *lsRun, p principal, orig *lsBundle, inc lsIncident) {
	fail := func(format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		run.logf(true, "%s", msg)
		run.mu.Lock()
		run.Error, run.Phase, run.Done = msg, "failed", true
		run.mu.Unlock()
	}
	plan := run.plan
	ctx := context.Background()

	// 1. The lab.
	run.phase("deploy")
	raw, err := composeStackFile(run.Stack, []string{plan.UpNode}, "4h", nil)
	if err != nil {
		fail("The lab's stack file: %v", err)
		return
	}
	sf, err := parseStackFile(raw)
	if err != nil {
		fail("The lab's stack file: %v", err)
		return
	}
	req := a.lsRunRequest(p, "POST", "/api/stacks/apply", nil)
	if code, why := a.tokenMayApply(req, &sf); why != "" {
		fail("Not allowed to build the lab (%d): %s", code, why)
		return
	}
	sp, err := a.applyStackFile(ctx, sf)
	if err != nil {
		fail("Building the lab: %v", err)
		return
	}
	if !sp.OK {
		var msgs []string
		for _, i := range sp.Issues {
			msgs = append(msgs, i.Message)
		}
		fail("The lab's design has errors: %s", strings.Join(msgs, "; "))
		return
	}
	a.recordStackCreator(req, sp.StackID)
	run.mu.Lock()
	run.StackID = sp.StackID
	run.mu.Unlock()
	run.logf(false, "Stack %s created (%s, 4 h lifetime); deploying.", run.Stack, plan.UpNode)
	dreq := a.lsRunRequest(p, "POST", fmt.Sprintf("/api/stacks/%d/deploy", sp.StackID), nil)
	dreq.SetPathValue("id", fmt.Sprint(sp.StackID))
	if code, body := lsCall(a.handleDeployStack, dreq); code >= 300 {
		fail("Deploying the lab: %s", lsAPIError(body))
		return
	}
	deadline := time.Now().Add(lsRunDeployTimeout)
	for {
		time.Sleep(5 * time.Second)
		st, err := a.store.GetStack(sp.StackID)
		if err != nil {
			fail("The lab's stack disappeared: %v", err)
			return
		}
		deps, _ := a.store.ListDeployments(sp.StackID)
		running, failed, pending := 0, 0, 0
		var errs []string
		for _, d := range deps {
			var pr struct {
				Configuring bool   `json:"configuring"`
				Message     string `json:"message"`
			}
			json.Unmarshal(d.Progress, &pr)
			switch {
			case d.State == DeployRunning && !pr.Configuring:
				running++
			case d.State == DeployError:
				failed++
				errs = append(errs, d.NodeID+": "+pr.Message)
			default:
				pending++
			}
		}
		if len(deps) > 0 && pending == 0 {
			if failed > 0 {
				fail("%d of %d lab nodes failed to deploy: %s", failed, len(deps), strings.Join(errs, "; "))
				return
			}
			run.logf(false, "%s is up: %d node(s) running.", st.Name, running)
			break
		}
		if time.Now().After(deadline) {
			fail("The lab was still deploying after %s (%d node(s) pending).", lsRunDeployTimeout, pending)
			return
		}
	}
	st, _ := a.store.GetStack(sp.StackID)

	// 2. Quiet, then the actions at the original's offsets.
	run.phase("settle")
	run.logf(false, "Leaving the lab alone for %s so the actions' records stand apart from the deploy's.", lsRunSettleBefore)
	time.Sleep(lsRunSettleBefore)

	run.phase("actions")
	var sched []lsRunAction
	for _, act := range plan.Actions {
		if _, ok := lsRunScript(act, false); !ok {
			sched = append(sched, lsRunAction{lsAction: act, Manual: true})
			continue
		}
		sched = append(sched, lsRunAction{lsAction: act})
		if act.Undo != "" && act.Hold > 0 {
			u := act
			u.At += act.Hold
			u.Cmd = act.Undo
			sched = append(sched, lsRunAction{lsAction: u, Undo: true})
		}
	}
	sort.SliceStable(sched, func(i, j int) bool { return sched[i].At < sched[j].At })
	run.mu.Lock()
	run.Actions = sched
	run.mu.Unlock()
	runT0 := lsNow()
	var wg sync.WaitGroup
	for i := range sched {
		if sched[i].Manual {
			run.logf(true, "T+%.0fs %s: %s cannot be done by a run (%s); left out.", sched[i].At, sched[i].Node, sched[i].Do, sched[i].Cmd)
			continue
		}
		if wait := time.Duration((runT0+sched[i].At-lsNow())*1e9) * time.Nanosecond; wait > 0 {
			time.Sleep(wait)
		}
		script, _ := lsRunScript(sched[i].lsAction, sched[i].Undo)
		ran := lsNow()
		run.mu.Lock()
		run.Actions[i].Ran = ran
		run.mu.Unlock()
		what := sched[i].Do
		if sched[i].Undo {
			what = "end of " + what
		}
		run.logf(false, "T+%.0fs %s: %s.", ran-runT0, sched[i].Node, what)
		// On the stack's own timeline too, so the lab's collected bundle shows it in its
		// DBCanvas layer and a reader can tell the run's doing from anything else.
		for _, n := range buildDoc(st).Nodes {
			if n.Label == sched[i].Node {
				a.recordStackEvent(st.ID, n.ID, "action", "warning", fmt.Sprintf("Log Summary run: %s on %s", what, n.Label), lsRunBy(sched[i]), p.User.Username)
			}
		}
		wg.Add(1)
		go func(i int, node, script string, hold float64) {
			defer wg.Done()
			out, err := a.lsRunExec(ctx, st, node, script, time.Duration(hold+60)*time.Second, p.User)
			run.mu.Lock()
			run.Actions[i].Out = out
			if err != nil {
				run.Actions[i].Err = err.Error()
			}
			run.mu.Unlock()
			if err != nil {
				run.logf(true, "%s: %v %s", node, err, out)
			}
		}(i, sched[i].Node, script, sched[i].Hold)
	}
	wg.Wait()

	run.phase("settle-after")
	run.logf(false, "Waiting %s for the lab to settle and say so.", lsRunSettleAfter)
	time.Sleep(lsRunSettleAfter)

	// 3. The lab's logs, read like any bundle.
	run.phase("collect")
	var ids []string
	want := map[string]bool{}
	for _, l := range plan.LabNodes {
		want[l] = true
	}
	for _, n := range buildDoc(st).Nodes {
		if want[n.Label] {
			ids = append(ids, n.ID)
		}
	}
	cctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	inputs, failures := a.lsCollectInputs(cctx, st, ids, lsMaxLines, lsNow())
	cancel()
	if len(inputs) == 0 {
		fail("No logs could be read from the lab: %s", strings.Join(failures, "; "))
		return
	}
	rec := lsNewBundle("Reproduction of "+run.Title, "node", st.ID, st.Name, inputs)
	if len(failures) > 0 {
		rec.Note = "could not read: " + strings.Join(failures, "; ")
	}
	rb := rec.parsed()
	run.mu.Lock()
	run.Repro = rec.ID
	run.mu.Unlock()
	run.logf(false, "Read %d log(s) from the lab.", len(inputs))

	// 4. Record for record.
	run.phase("match")
	t0 := 0.0
	if len(plan.Actions) > 0 {
		t0 = plan.Actions[0].AtTS
	}
	m := lsMatchIncident(orig, inc, plan.LabMap, t0, rb, runT0)
	run.mu.Lock()
	run.Match = &m
	run.mu.Unlock()
	run.logf(!m.Reproduced, "%s", m.Summary)

	// 5. Kept as a lab case when it reproduced.
	if m.Reproduced {
		name, err := lsSaveRunCase(run, plan, inputs, rb, inc.Findings)
		if err != nil {
			run.logf(true, "Could not keep it as a lab case: %v", err)
		} else {
			run.mu.Lock()
			run.LabCase = name
			run.mu.Unlock()
			run.logf(false, "Kept as lab case %s: the next incident that looks like it will show what was done here.", name)
		}
	}
	run.mu.Lock()
	run.Phase, run.Done = "done", true
	run.mu.Unlock()
}

// lsSaveRunCase keeps a reproducing run as a lab case: its logs, its truth, and the case
// the library matches against.
func lsSaveRunCase(run *lsRun, plan lsRepro, inputs []lsInput, rb *lsBundle, expect []string) (string, error) {
	name := "run-" + lsRunNameRe.ReplaceAllString(strings.ToLower(run.Stack), "-")
	tr := lsTruthFile{Case: fmt.Sprintf("%s %s, %d member(s): %s", plan.Kind, plan.Version, len(plan.LabNodes), run.Title), Engine: plan.Engine}
	for _, a := range run.Actions {
		if a.Manual || a.Ran == 0 {
			continue
		}
		do := a.Do
		if a.Undo {
			do = "end-" + a.Do
		}
		ta := lsTruthAction{At: time.Unix(int64(a.Ran), 0).UTC().Format(time.RFC3339), Node: a.Node, Do: do,
			By: "Log Summary Run in DBCanvas: " + lsRunBy(a)}
		if a.Hold > 0 && !a.Undo {
			ta.Hold = fmt.Sprintf("%.0fs", a.Hold)
		}
		if !a.Undo {
			// What the original's reading found is what the lab's must find too: the run's
			// check, in the coverage matrix, of the rules on fresh lines.
			for _, f := range expect {
				if fam := lsFindingFamily(f); !lsHas(ta.Expect, fam) && !strings.HasPrefix(fam, "observed") {
					ta.Expect = append(ta.Expect, fam)
				}
			}
		}
		tr.Actions = append(tr.Actions, ta)
	}
	c := lsLabCaseFrom(name, tr, rb)
	if lsUserLabDir != "" {
		dir := filepath.Join(lsUserLabDir, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
		for _, in := range inputs {
			f := lsRunNameRe.ReplaceAllString(strings.ToLower(in.Name), "-") + ".log"
			if err := os.WriteFile(filepath.Join(dir, f), in.Data, 0o644); err != nil {
				return "", err
			}
		}
		y, _ := yaml.Marshal(tr)
		if err := os.WriteFile(filepath.Join(dir, "truth.yaml"), y, 0o644); err != nil {
			return "", err
		}
		j, _ := json.MarshalIndent(c, "", " ")
		if err := os.WriteFile(filepath.Join(dir, "case.json"), j, 0o644); err != nil {
			return "", err
		}
	}
	lsAddLabCase(c)
	return name, nil
}

// ------------------------------------------------------------------ the API

// handleLogRunStart starts Run in DBCanvas for one incident of a bundle.
func (a *App) handleLogRunStart(w http.ResponseWriter, r *http.Request) {
	rec, ok := a.lsOwned(w, r)
	if !ok {
		return
	}
	u, _ := a.currentUser(r)
	// A run builds and deploys a stack, so it needs what deploying one needs.
	if p, ok := principalOf(r); ok {
		if p.Guest != nil {
			writeErr(w, http.StatusForbidden, "only the host can run a reproduction")
			return
		}
		if p.Token != nil {
			for _, rt := range apiRoutes() {
				if rt.Method == "POST" && rt.Path == "/api/stacks/{id}/deploy" && !scopeAllows(p.Token.Scope, routeScope(rt)) {
					writeErr(w, http.StatusForbidden, scopeRefusal(routeScope(rt), p.Token.Scope))
					return
				}
			}
		}
	}
	var body struct {
		Incident string `json:"incident"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	b := rec.parsed()
	if b == nil {
		writeErr(w, http.StatusNotFound, "no such bundle")
		return
	}
	var inc *lsIncident
	for _, in := range lsBuildIncidents(b) {
		if in.ID == body.Incident {
			in := in
			inc = &in
		}
	}
	if inc == nil {
		writeErr(w, http.StatusNotFound, "no such incident in this bundle")
		return
	}
	plan := lsReproduce(b, *inc)
	runnable := 0
	for _, act := range plan.Actions {
		if _, ok := lsRunScript(act, false); ok {
			runnable++
		}
	}
	if runnable == 0 {
		writeErr(w, http.StatusUnprocessableEntity, "nothing in this incident is an action a run can carry out")
		return
	}
	if plan.UpNode == "" || plan.Kind == "" {
		writeErr(w, http.StatusUnprocessableEntity, "the logs do not say what to build a lab of")
		return
	}
	lsRuns.Lock()
	for _, other := range lsRuns.m {
		o := other.snapshot()
		if o.Bundle == rec.ID && o.Incident == inc.ID && !o.Done {
			lsRuns.Unlock()
			writeErr(w, http.StatusConflict, "this incident is already being run, in "+o.Stack)
			return
		}
	}
	lsRuns.Unlock()
	stamp := time.Now().Format("0102-1504")
	run := &lsRun{plan: plan}
	run.lsRunView = lsRunView{
		ID: fmt.Sprintf("run-%d", time.Now().UnixNano()), Bundle: rec.ID, Incident: inc.ID, Title: inc.Title,
		Stack: lsRunNameRe.ReplaceAllString("repro-"+inc.ID+"-"+stamp, "-"), Phase: "deploy", Started: lsNow(),
		Log: []lsRunStep{}, Actions: []lsRunAction{},
	}
	if a.store.StackIDByName(run.Stack) != 0 {
		a.writeStackNameTaken(w, run.Stack)
		return
	}
	p, ok := principalOf(r)
	if !ok {
		p = principal{User: u}
	}
	lsRuns.Lock()
	lsRuns.m[run.ID] = run
	lsRuns.Unlock()
	go a.lsRunGo(run, p, b, *inc)
	writeJSON(w, http.StatusAccepted, run.snapshot())
}

// handleLogRuns lists the runs, newest first; ?bundle= keeps one bundle's.
func (a *App) handleLogRuns(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	want := r.URL.Query().Get("bundle")
	lsRuns.Lock()
	out := []lsRunView{}
	for _, run := range lsRuns.m {
		if s := run.snapshot(); want == "" || s.Bundle == want {
			out = append(out, s)
		}
	}
	lsRuns.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Started > out[j].Started })
	writeJSON(w, http.StatusOK, out)
}

// handleLogRun is one run, as far as it has got.
func (a *App) handleLogRun(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	lsRuns.Lock()
	run := lsRuns.m[r.PathValue("run")]
	lsRuns.Unlock()
	if run == nil {
		writeErr(w, http.StatusNotFound, "no such run (runs are kept in memory and do not survive an app restart)")
		return
	}
	writeJSON(w, http.StatusOK, run.snapshot())
}
