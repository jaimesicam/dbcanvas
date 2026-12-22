package main

// Query Runner — HTTP handlers + target resolution. Targets are restricted to the
// caller's canvas-provisioned DB nodes (admins see all); a run points each query at
// a node picked from a dropdown, and the node's network coordinates + credentials
// are resolved server-side (passwords never reach the browser). See queryrun_engine.go
// for the execution engine and docs/QUERY_RUNNER.md for usage.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// dialEngine resolves the provisioning engine of the node whose deployment carries
// containerID in the given stack. The network-dial tools (Query Runner, Benchmark,
// Mongo Data Generator) run their work on background contexts that aren't
// engine-stamped, so they must resolve the engine explicitly rather than via
// engCtx(ctx) — otherwise a VM (Vagrant) node is looked up on the Docker engine,
// whose ContainerIP can't see it ("could not resolve node address"). Falls back to
// Docker when the stack or deployment can't be resolved.
func (a *App) dialEngine(stackID int64, containerID string) Engine {
	st, err := a.store.GetStack(stackID)
	if err != nil {
		return a.docker
	}
	deps, err := a.store.ListDeployments(stackID)
	if err != nil {
		return a.docker
	}
	for _, dep := range deps {
		if dep.ContainerID == containerID {
			return a.depEngine(st, dep.NodeID)
		}
	}
	return a.docker
}

// qrTarget is a running MySQL/PXC or PostgreSQL node the runner may point at.
type qrTarget struct {
	StackID   int64  `json:"stackId"`
	StackName string `json:"stackName"`
	NodeID    string `json:"nodeId"`
	Label     string `json:"label"`
	Engine    string `json:"engine"` // mysql | postgres
	Type      string `json:"type"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	// Via is what a proxy target fronts ("HAProxy → PXC"); empty for a database node.
	Via string `json:"via,omitempty"`
	// ReadOnly is a proxy port that refuses writes (HAProxy's read port).
	ReadOnly bool `json:"readOnly,omitempty"`
}

func qrNewID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// listSQLTargets returns the running MySQL/PXC + PostgreSQL nodes the user may target
// (owner-scoped; admins see all). Shared by the Query Runner and Benchmark.
func (a *App) listSQLTargets() []qrTarget {
	stacks, _ := a.store.ListStacks()
	out := []qrTarget{}
	for _, s := range stacks {
		st, err := a.store.GetStack(s.ID)
		if err != nil {
			continue
		}
		doc := buildDoc(st)
		for _, n := range doc.Nodes {
			// An All-in-One node is many targets, not one: each instance has its
			// own engine, port and schema. Emit them individually.
			if n.Type == "aio" {
				dep, err := a.store.GetDeployment(st.ID, n.ID)
				if err != nil || dep.State != DeployRunning {
					continue
				}
				for _, m := range aioTargetableInstances(dep) {
					eng, port, _, _ := aioInstanceCreds(dep, m)
					if eng == "" || eng == "mongodb" {
						continue // SQL-only, as below
					}
					out = append(out, qrTarget{
						StackID: st.ID, StackName: st.Name,
						NodeID: aioJoinTarget(n.ID, m.Inst),
						Label:  aioTargetLabel(n.Label, m),
						Engine: eng, Type: m.Kind, Port: port,
						Host: fqdnOf(m.Inst, envOr("DOMAIN", "example.net")),
					})
				}
				continue
			}
			engine := engineForType(n.Type)
			if engine == "" || engine == "mongodb" {
				continue // the Query Runner is SQL-only; MongoDB has its own target list (benchmark)
			}
			if dep, err := a.store.GetDeployment(st.ID, n.ID); err != nil || dep.State != DeployRunning {
				continue
			}
			port := 3306
			if engine == "postgres" {
				port = 5432
			}
			out = append(out, qrTarget{
				StackID: st.ID, StackName: st.Name, NodeID: n.ID, Label: n.Label,
				Engine: engine, Type: n.Type, Port: port,
				Host: fqdnOf(stackHostnames(doc)[n.ID], envOr("DOMAIN", "example.net")),
			})
		}
	}
	return out
}

// resolveNodeCreds validates ownership + that the node is a running supported SQL
// target, returning its engine, container id, label, and network-account credentials
// (MySQL admin@'%', Postgres superuser). Shared by the Query Runner and Benchmark.
func (a *App) resolveNodeCreds(stackID int64, target string) (engine, containerID, label, user, pass string, err error) {
	e2, c, l, us, pw, _, err := a.resolveNodeCredsPort(stackID, target)
	return e2, c, l, us, pw, err
}

// resolveNodeCredsPort is resolveNodeCreds plus the port to dial. An ordinary
// node uses its engine's default; an All-in-One instance uses its slot port,
// which is never a default — so the port has to travel with the credentials
// rather than being inferred at dial time.
func (a *App) resolveNodeCredsPort(stackID int64, target string) (engine, containerID, label, user, pass string, port int, err error) {
	if connID, ok := proxySplitTarget(target); ok {
		return a.resolveProxyTarget(stackID, connID)
	}
	nodeID, inst := aioSplitTarget(target)
	st, e := a.store.GetStack(stackID)
	if e != nil {
		return "", "", "", "", "", 0, fmt.Errorf("target stack not found")
	}
	if inst != "" {
		dep, e2 := a.store.GetDeployment(stackID, nodeID)
		if e2 != nil || dep.State != DeployRunning || dep.ContainerID == "" {
			return "", "", "", "", "", 0, fmt.Errorf("node is not running")
		}
		m, ok := aioFindInstance(dep, inst)
		if !ok {
			return "", "", "", "", "", 0, fmt.Errorf("instance %q not found on this node", inst)
		}
		eng, p, us, pw := aioInstanceCreds(dep, m)
		if eng == "" {
			return "", "", "", "", "", 0, fmt.Errorf("instance %q is not a supported target", inst)
		}
		nodeLabel := inst
		for _, n := range buildDoc(st).Nodes {
			if n.ID == nodeID {
				nodeLabel = aioTargetLabel(n.Label, m)
			}
		}
		return eng, dep.ContainerID, nodeLabel, us, pw, p, nil
	}
	engine, containerID, label, user, pass, err = a.resolveClassicNodeCreds(st, nodeID)
	if err != nil {
		return "", "", "", "", "", 0, err
	}
	port = 3306
	if engine == "postgres" {
		port = 5432
	} else if engine == "mongodb" {
		port = 27017
	}
	return engine, containerID, label, user, pass, port, nil
}

// resolveClassicNodeCreds is the original one-product-per-node resolution.
func (a *App) resolveClassicNodeCreds(st Stack, nodeID string) (engine, containerID, label, user, pass string, err error) {
	stackID := st.ID
	var node designNode
	found := false
	for _, n := range buildDoc(st).Nodes {
		if n.ID == nodeID {
			node, found = n, true
			break
		}
	}
	if !found {
		return "", "", "", "", "", fmt.Errorf("node not found in stack")
	}
	engine = engineForType(node.Type)
	if engine == "" {
		return "", "", "", "", "", fmt.Errorf("node type %q is not a supported target", node.Type)
	}
	dep, e2 := a.store.GetDeployment(stackID, nodeID)
	if e2 != nil || dep.State != DeployRunning || dep.ContainerID == "" {
		return "", "", "", "", "", fmt.Errorf("node is not running")
	}
	label, containerID = node.Label, dep.ContainerID
	if engine == "mongodb" {
		var s mongoSecrets
		json.Unmarshal(dep.Secrets, &s)
		user, pass = s.AdminUser, s.AdminPassword
		if user == "" {
			user = "admin"
		}
	} else if engine == "mysql" {
		var s pxcSecrets
		json.Unmarshal(dep.Secrets, &s)
		user, pass = s.AdminUser, s.AdminPassword
		if user == "" {
			user = "admin"
		}
	} else {
		var s pgSecrets
		json.Unmarshal(dep.Secrets, &s)
		user, pass = s.Super(), s.SuperPassword
	}
	return engine, containerID, label, user, pass, nil
}

// handleQueryRunTargets lists the running DB nodes the caller may target.
func (a *App) handleQueryRunTargets(w http.ResponseWriter, r *http.Request) {
	_, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	// The nodes on the canvas, plus the databases an operator deployed inside a
	// Kubernetes frame that a driver can actually reach. The second list is separate
	// because the Packet Inspector shares listSQLTargets and cannot capture on a
	// Service — see k8sqrtarget.go.
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	out := a.listSQLTargets()
	for _, t := range a.listK8sSQLTargets(ctx) {
		// listK8sSQLTargets is shared with the Benchmark, which does dial MongoDB.
		// This tool does not, and refuses one at Run — so offering it here would put
		// a target in the picker whose only possible outcome is that refusal.
		if t.Engine == "mongodb" {
			continue
		}
		out = append(out, t)
	}
	// And the proxies in front of them (proxyqrtarget.go), read ports included: a
	// SELECT through one is a fair question.
	out = append(out, a.listProxySQLTargets(ctx)...)
	writeJSON(w, http.StatusOK, out)
}

// qrRunRequest is a run: `v: 2` with cards, or the first version's queries.
type qrRunRequest struct {
	V          int             `json:"v"`
	Scenario   string          `json:"scenario"`
	Cards      []qrCardSpec    `json:"cards"`
	CleanupSQL string          `json:"cleanupSQL"`
	Expect     []qrExpect      `json:"expect"`
	Evidence   *qrEvidenceSpec `json:"evidence"`
	Faults     []qrFault       `json:"faults"`
	Queries    []qrQuerySpec   `json:"queries"`
}

// qrWriteProblems answers 400 with every problem, each addressed to its card and field.
func qrWriteProblems(w http.ResponseWriter, p qrProblems) {
	writeJSON(w, http.StatusBadRequest, map[string]any{"error": p.Error(), "problems": p})
}

// handleQueryRunStart validates and resolves every card, then starts the run.
func (a *App) handleQueryRunStart(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var req qrRunRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if req.V < 2 && len(req.Cards) == 0 {
		req.Cards = qrFromV1(req.Queries)
	}
	run, problems := a.qrNewRun(qrScenario{Name: req.Scenario, Cards: req.Cards, CleanupSQL: req.CleanupSQL, Expect: req.Expect, Evidence: req.Evidence, Faults: req.Faults})
	if problems.blocking() {
		qrWriteProblems(w, problems)
		return
	}
	qrRegister(run)
	run.launch()
	writeJSON(w, http.StatusOK, map[string]any{"runId": run.id, "warnings": problems})
}

// qrNewRun validates a scenario and resolves its cards' targets, without connecting.
func (a *App) qrNewRun(sc qrScenario) (*qrRun, qrProblems) {
	problems := qrValidate(sc.Cards)
	problems = append(problems, qrValidateExpect(sc.Expect, sc.Cards)...)
	problems = append(problems, qrValidateEvidence(sc.Evidence, sc.Cards)...)
	if _, err := qrParseScript(sc.CleanupSQL); err != nil {
		problems = append(problems, qrProblem{Field: "cleanupSQL", Message: err.Error()})
	}
	if problems.blocking() {
		return nil, problems
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &qrRun{id: qrNewID(), app: a, phase: "starting", ctx: ctx, cancel: cancel,
		servers: map[string]*qrServer{}, scenario: sc.Name, spec: sc.Cards, cleanup: sc.CleanupSQL, expect: sc.Expect, sc: sc}
	for i := range sc.Cards {
		spec := sc.Cards[i]
		c := &qrCard{spec: spec, run: run, label: qrLabelOf(spec), token: qrMarker + "-" + run.id + "-" + spec.ID,
			stopCh: make(chan struct{}), finishedCh: make(chan struct{}), status: "pending"}
		if spec.Label == "" {
			c.label = fmt.Sprintf("Query %d", i+1)
		}
		if !spec.Skip {
			t, err := a.qrResolveTarget(spec)
			if err != nil {
				problems = append(problems, qrProblem{Card: spec.ID, Field: "server", Message: err.Error()})
				continue
			}
			if err := a.qrSetAccount(&t, spec); err != nil {
				problems = append(problems, qrProblem{Card: spec.ID, Field: "account", Message: err.Error()})
				continue
			}
			c.target = t
			c.setup, _ = qrParseScriptFor(t.engine, spec.SetupSQL)
			c.body, _ = qrParseScriptFor(t.engine, spec.SQL)
			c.teardown, _ = qrParseScriptFor(t.engine, spec.TeardownSQL)
			if spec.Gate.Enabled && spec.Gate.On != "metric" {
				c.gateRe = regexp.MustCompile(spec.Gate.Pattern)
			}
			problems = append(problems, qrTargetWarnings(spec, t)...)
		}
		run.cards = append(run.cards, c)
	}
	// Faults name a card's server and carry this run's confirmation (queryrun_faults.go).
	if !problems.blocking() {
		problems = append(problems, run.qrCheckFaults()...)
	}
	if problems.blocking() {
		cancel()
		return nil, problems
	}
	return run, problems
}

// qrTargetWarnings are the problems that do not stop a run but change what it shows.
func qrTargetWarnings(spec qrCardSpec, t qrTargetConn) qrProblems {
	var p qrProblems
	lower := strings.ToLower(t.label)
	sessionful := strings.TrimSpace(spec.SetupSQL) != "" || spec.Txn.Mode == "iteration"
	if t.proxy && strings.Contains(lower, "pgbouncer") && sessionful {
		p = append(p, qrProblem{Card: spec.ID, Field: "server", Warning: true,
			Message: "PgBouncer in transaction mode does not keep a session: Setup and transactions across statements may land on different server connections"})
	}
	if t.proxy {
		p = append(p, qrProblem{Card: spec.ID, Field: "server", Warning: true,
			Message: "through a proxy, a cut closes the session; the statement may still run on the backend"})
	}
	return p
}

// qrResolveTarget gathers what a card needs to dial its target; the dial itself
// happens at run start, off the request path.
func (a *App) qrResolveTarget(spec qrCardSpec) (qrTargetConn, error) {
	t := qrTargetConn{key: fmt.Sprintf("%d/%s", spec.StackID, spec.NodeID), stackID: spec.StackID, stackName: a.stackNameOf(spec.StackID)}
	if _, isK8s := k8sSplitTarget(spec.NodeID); isK8s {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		e, err := a.k8sResolveTarget(ctx, spec.StackID, spec.NodeID)
		if err != nil {
			return t, err
		}
		dt := e.dialTarget()
		t.engine, t.label, t.k8s = e.Engine, dt.Label, &dt
	} else {
		engine, containerID, label, user, pass, port, err := a.resolveNodeCredsPort(spec.StackID, spec.NodeID)
		if err != nil {
			return t, err
		}
		t.engine, t.containerID, t.label, t.user, t.pass, t.port = engine, containerID, label, user, pass, port
		_, t.proxy = proxySplitTarget(spec.NodeID)
	}
	switch t.engine {
	case "mysql":
		t.driver = "mysql"
	case "postgres":
		t.driver = "pgx"
	default:
		return t, fmt.Errorf("the Query Runner is SQL-only; use the Benchmark for MongoDB")
	}
	return t, nil
}

// qrDialStub replaces the address of a target in tests that have a database server but no stack.
var qrDialStub func(t *qrTargetConn, database string) (driver, dsn string)

// dial resolves a target's address and DSN (run start, off the HTTP handler).
func (run *qrRun) dial(ctx context.Context, t *qrTargetConn) error {
	var db string
	for _, c := range run.cards {
		if &c.target == t {
			db = c.spec.Database
		}
	}
	if qrDialStub != nil {
		t.driver, t.dsn = qrDialStub(t, db)
		t.cardDSN = t.dsn
		return nil
	}
	if t.k8s != nil {
		d := db
		if d == "" {
			d = t.k8s.Database
		}
		driver, dsn, err := run.app.dialAddrDSN(ctx, t.stackID, t.engine, t.k8s.User, t.k8s.Pass, d, t.k8s.Addr, t.k8s.Port, t.k8s.TLS)
		if err != nil {
			return err
		}
		t.driver, t.dsn, t.cardDSN = driver, dsn, dsn
		return nil
	}
	port := t.port
	if (t.engine == "mysql" && port == 3306) || (t.engine == "postgres" && port == 5432) {
		port = 0
	}
	driver, dsn, err := run.app.dialNodeDSNPort(ctx, t.stackID, t.containerID, t.engine, t.user, t.pass, db, port)
	if err != nil {
		return err
	}
	t.driver, t.dsn, t.cardDSN = driver, dsn, dsn
	if t.as != "" {
		if _, t.cardDSN, err = run.app.dialNodeDSNPort(ctx, t.stackID, t.containerID, t.engine, t.as, t.asPass, db, port); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) qrOwnedRun(w http.ResponseWriter, r *http.Request) (*qrRun, bool) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return nil, false
	}
	run := qrGet(r.PathValue("id"))
	if run == nil {
		writeErr(w, http.StatusNotFound, "run not found")
		return nil, false
	}
	return run, true
}

// handleQueryRunStatus is a run's snapshot from second ?since= on. A run no longer in
// memory is answered from its saved copy.
func (a *App) handleQueryRunStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	since, _ := strconv.Atoi(r.URL.Query().Get("since"))
	if run := qrGet(r.PathValue("id")); run != nil {
		writeJSON(w, http.StatusOK, run.snapshot(since, false))
		return
	}
	if v := a.qrSavedView(r.PathValue("id")); v != nil {
		writeJSON(w, http.StatusOK, v)
		return
	}
	writeErr(w, http.StatusNotFound, "run not found")
}

func (a *App) qrSaved(id string) json.RawMessage {
	if a.store == nil {
		return nil
	}
	stored, _ := a.store.ToolRuns("queryrun")
	for _, raw := range stored {
		var head struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &head) == nil && head.ID == id {
			return raw
		}
	}
	return nil
}

// qrSavedView is a run's saved copy, or nil. A copy saved while the run went on (a take is
// kept at once) and never finished is a run the app's restart ended: it says so.
func (a *App) qrSavedView(id string) *qrRunView {
	raw := a.qrSaved(id)
	if raw == nil {
		return nil
	}
	var v qrRunView
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	qrMarkInterrupted(&v)
	return &v
}

func qrMarkInterrupted(v *qrRunView) {
	if v.Status == "running" || (v.Phase != "" && v.Phase != "finished") {
		v.Status, v.Phase, v.Outcome = "stopped", "finished", "stopped"
		if v.Message == "" {
			v.Message = "DBCanvas restarted while this run went on: it ended there; what it had taken is kept"
		}
	}
}

// handleQueryRunList lists runs: ?state=running gives the running ones, for a page
// that reloads to reattach. Without it, the runs kept in the database (from before a restart)
// follow the ones in memory.
func (a *App) handleQueryRunList(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	qrRuns.Lock()
	runs := make([]*qrRun, 0, len(qrRuns.order))
	for i := len(qrRuns.order) - 1; i >= 0; i-- {
		if run := qrRuns.m[qrRuns.order[i]]; run != nil {
			runs = append(runs, run)
		}
	}
	qrRuns.Unlock()
	out := []map[string]any{}
	seen := map[string]bool{}
	for _, run := range runs {
		if r.URL.Query().Get("state") == "running" && !run.isRunning() {
			continue
		}
		run.mu.Lock()
		out = append(out, map[string]any{"id": run.id, "scenario": run.scenario, "phase": run.phase,
			"start": run.start.Format(time.RFC3339Nano), "spec": run.spec, "cleanupSQL": run.cleanup, "expect": run.expect})
		run.mu.Unlock()
		seen[run.id] = true
	}
	if r.URL.Query().Get("state") != "running" && a.store != nil {
		stored, _ := a.store.ToolRuns("queryrun")
		for _, raw := range stored {
			var v qrRunView
			if json.Unmarshal(raw, &v) != nil || v.ID == "" || seen[v.ID] {
				continue
			}
			seen[v.ID] = true
			qrMarkInterrupted(&v)
			var cards []qrCardSpec
			var expect []qrExpect
			cleanup := ""
			if v.Spec != nil {
				cards, expect, cleanup = v.Spec.Cards, v.Spec.Expect, v.Spec.CleanupSQL
			}
			out = append(out, map[string]any{"id": v.ID, "scenario": v.Scenario, "phase": v.Phase, "start": v.Start,
				"end": v.End, "status": v.Status, "saved": true, "spec": cards, "cleanupSQL": cleanup, "expect": expect,
				"expectations": v.Expect, "takes": len(v.Takes)})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// handleQueryRunStop stops a run; every statement it has running is ended on the
// server, except those of a card that leaves them running.
func (a *App) handleQueryRunStop(w http.ResponseWriter, r *http.Request) {
	run, ok := a.qrOwnedRun(w, r)
	if !ok {
		return
	}
	run.stopAll()
	writeJSON(w, http.StatusOK, run.snapshot(0, false))
}

// handleQueryRunKillLeft ends a statement a card left running.
func (a *App) handleQueryRunKillLeft(w http.ResponseWriter, r *http.Request) {
	run, ok := a.qrOwnedRun(w, r)
	if !ok {
		return
	}
	var body struct {
		Card    string `json:"card"`
		Session int    `json:"session"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := run.killLeft(body.Card, body.Session); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleQueryRunStatements is a card's statement log for the drawer.
func (a *App) handleQueryRunStatements(w http.ResponseWriter, r *http.Request) {
	run, ok := a.qrOwnedRun(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	c := run.cardByID(q.Get("card"))
	if c == nil || c.rec == nil {
		writeErr(w, http.StatusNotFound, "no such card in this run")
		return
	}
	from, _ := strconv.ParseInt(q.Get("from"), 10, 64)
	to, _ := strconv.ParseInt(q.Get("to"), 10, 64)
	list := c.rec.statements(from, to, q.Get("class"))
	if len(list) > 2000 {
		list = list[len(list)-2000:]
	}
	writeJSON(w, http.StatusOK, list)
}

// handleQueryRunGateTest is "Test against now": what a run condition matches on a
// server at this moment.
func (a *App) handleQueryRunGateTest(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var body struct {
		StackID int64    `json:"stackId"`
		NodeID  string   `json:"nodeId"`
		Gate    qrGateV2 `json:"gate"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	body.Gate.Enabled = true
	spec := qrCardSpec{ID: "test", StackID: body.StackID, NodeID: body.NodeID, SQL: "SELECT 1", Threads: 1, TimeLimitS: 1, Gate: body.Gate}
	if p := qrValidate([]qrCardSpec{spec}); p.blocking() {
		qrWriteProblems(w, p)
		return
	}
	t, err := a.qrResolveTarget(spec)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	run := &qrRun{id: qrNewID(), app: a, ctx: ctx, cancel: cancel}
	run.cards = []*qrCard{{spec: spec, target: t}}
	if err := run.dial(ctx, &run.cards[0].target); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	t = run.cards[0].target
	db, err := a.openStackDB(t.stackID, t.containerID, t.driver, qrDSNWithoutDB(t))
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	defer db.Close()
	s := &qrServer{engine: t.engine, db: db, token: qrMarker + "-test-" + run.id}
	type match struct {
		ID    int64  `json:"id"`
		Text  string `json:"text"`
		State string `json:"state"`
		AgeMs int64  `json:"ageMs"`
	}
	out := map[string]any{"matches": []match{}}
	if body.Gate.On == "metric" {
		v, err := s.metric(ctx, body.Gate.Metric.SQL)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		out["value"] = v
		out["open"] = qrCompare(v, body.Gate.Metric.Op, body.Gate.Metric.Value)
		writeJSON(w, http.StatusOK, out)
		return
	}
	rows, err := s.readProcesslist(ctx)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	var ms []match
	for _, m := range qrGateMatches(body.Gate, regexp.MustCompile(body.Gate.Pattern), "", rows) {
		ms = append(ms, match{ID: m.ID, Text: qrClip(m.Text, 200), State: m.State, AgeMs: m.AgeMs})
	}
	if ms == nil {
		ms = []match{}
	}
	out["matches"] = ms
	open := len(ms) > 0
	if body.Gate.Condition == "no_match" {
		open = !open
	}
	out["open"] = open
	writeJSON(w, http.StatusOK, out)
}

// handleQueryRunHistory lists this session's runs and the saved ones, newest first,
// without their seconds and segments (History needs the figures only).
func (a *App) handleQueryRunHistory(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	qrRuns.Lock()
	ids := append([]string(nil), qrRuns.order...)
	runs := make([]*qrRun, 0, len(ids))
	for i := len(ids) - 1; i >= 0; i-- {
		if run := qrRuns.m[ids[i]]; run != nil {
			runs = append(runs, run)
		}
	}
	qrRuns.Unlock()
	live := make([]qrRunView, 0, len(runs))
	for _, run := range runs {
		live = append(live, qrSlim(run.snapshot(0, false)))
	}
	var stored []json.RawMessage
	if a.store != nil {
		stored, _ = a.store.ToolRuns("queryrun")
	}
	all := mergeRuns(live, func(r qrRunView) string { return r.ID },
		func(r qrRunView) string { return r.Start }, stored)
	for i := range all {
		all[i] = qrSlim(all[i])
	}
	writeJSON(w, http.StatusOK, all)
}

// qrSlim drops what a History row does not show.
func qrSlim(v qrRunView) qrRunView {
	for i := range v.Cards {
		v.Cards[i].Seconds, v.Cards[i].Segments, v.Cards[i].Statements, v.Cards[i].Results = nil, nil, nil, nil
	}
	v.Steps = nil
	return v
}
