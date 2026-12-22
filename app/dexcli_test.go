package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The Explorer's commands end to end: the real command functions, over the control socket, against
// an App with all its routes and a stack whose servers are the local ones.

// dexCLIMongo answers for a MongoDB, of which there is none here. It keeps what it was asked.
type dexCLIMongo struct {
	dexAdapter
	asked *[]dexQueryRequest
}

func (m dexCLIMongo) Capabilities() dexCaps                   { return dexCapsFor(dexMongoDB, false) }
func (m dexCLIMongo) Version(context.Context) (string, error) { return "MongoDB 8.0.4", nil }
func (m dexCLIMongo) Close() error                            { return nil }
func (m dexCLIMongo) Query(_ context.Context, r dexQueryRequest) (dexResult, error) {
	*m.asked = append(*m.asked, r)
	return dexResult{Engine: dexMongoDB, Sets: []dexResultSet{{Kind: dexSetRows, RowCount: 1, Columns: []dexColumn{{Name: "_id"}, {Name: "status"}}, Rows: [][]any{{1, "paid"}}}}}, nil
}

func dexCLIService(t *testing.T) (*App, Stack, *[]dexQueryRequest) {
	t.Helper()
	asked := &[]dexQueryRequest{}
	open := map[string]func(context.Context, dexTarget) (dexAdapter, error){}
	dexLive(t, dexMySQL)
	open[dexMySQL] = dexOpenStub
	dexLive(t, dexPostgres)
	open[dexPostgres] = dexOpenStub
	dexLive(t, dexValkey)
	open[dexValkey] = dexOpenStub
	was, wasNb, wasDial := dexOpenStub, dexNotebookDir, qrDialStub
	dexOpenStub = func(ctx context.Context, tg dexTarget) (dexAdapter, error) {
		if tg.Conn.Engine == dexMongoDB {
			return dexCLIMongo{asked: asked}, nil
		}
		return open[tg.Conn.Engine](ctx, tg)
	}
	qrDialStub = func(q *qrTargetConn, db string) (string, string) {
		if q.engine == "postgres" {
			return "pgx", sprintfDSN(os.Getenv("DEX_TEST_PG"), firstNonEmpty(db, "postgres"))
		}
		return "mysql", os.Getenv("DEX_TEST_MYSQL") + db
	}
	dir := t.TempDir()
	t.Setenv("DBCANVAS_DATA", dir)
	dexNotebookDir = filepath.Join(dir, "notebooks")
	t.Cleanup(func() { dexOpenStub, dexNotebookDir, qrDialStub = was, wasNb, wasDial })

	a := newTestApp(t)
	a.docker = NewDocker(filepath.Join(dir, "no-docker.sock")) // node versions are asked for in the background
	design := `{"frames":[{"id":"fr","type":"mysql","label":"repl","rootPassword":"s3cret"},{"id":"fp","type":"patroni","label":"pat"}],
	 "nodes":[{"id":"r1","type":"ps","label":"ps-1","frameId":"fr"},{"id":"r2","type":"ps","label":"ps-2","frameId":"fr","role":"replica"},
	  {"id":"p1","type":"patroni","label":"pg-1","frameId":"fp"},{"id":"p2","type":"patroni","label":"pg-2","frameId":"fp"},
	  {"id":"m1","type":"psm","label":"mg-1"},{"id":"v1","type":"valkey","label":"vk-1"},{"id":"psq","type":"proxysql","label":"psq"}],
	 "edges":[{"id":"e2","type":"directional","from":{"node":"fr"},"to":{"node":"psq"}}]}`
	st, err := a.store.CreateStack("lab", ttlLongest, nil, []byte(design))
	if err != nil {
		t.Fatal(err)
	}
	my, _ := json.Marshal(pxcSecrets{AdminUser: "admin", AdminPassword: "s3cret"})
	pg, _ := json.Marshal(pgSecrets{SuperUser: "postgres", SuperPassword: "s3cret"})
	mo, _ := json.Marshal(mongoSecrets{AdminUser: "admin", AdminPassword: "s3cret"})
	for _, n := range buildDoc(st).Nodes {
		sec := my
		switch n.Type {
		case "patroni":
			sec = pg
		case "psm":
			sec = mo
		case "valkey":
			sec, _ = json.Marshal(map[string]string{"password": "s3cret"})
		}
		b, _ := json.Marshal(map[string]any{"fqdn": n.Label + ".example.net", "role": n.Role, "serverVersion": map[string]string{"r1": "8.0.46-37"}[n.ID]})
		if err := a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n.ID, ContainerID: "c-" + n.ID, State: DeployRunning, Secrets: sec, Config: b}); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	a.registerRoutes(mux)
	serve := httptest.NewUnstartedServer(a.ctlSocketHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/system/docker/check" { // there is no Docker here to be up
			writeJSON(w, 200, dockerHealth{Up: true})
			return
		}
		mux.ServeHTTP(w, r)
	})))
	l, err := listenCtlSocket(dir)
	if err != nil {
		t.Fatal(err)
	}
	serve.Listener.Close()
	serve.Listener = l
	serve.Start()
	t.Cleanup(serve.Close)
	return a, st, asked
}

// dexCLIRun runs a command as the binary does and returns what it printed and its exit status.
func dexCLIRun(t *testing.T, stdin string, f func([]string) error, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	oldOut, oldErr, oldIn := os.Stdout, os.Stderr, os.Stdin
	defer func() { os.Stdout, os.Stderr, os.Stdin = oldOut, oldErr, oldIn }()
	or, ow, _ := os.Pipe()
	er, ew, _ := os.Pipe()
	ir, iw, _ := os.Pipe()
	os.Stdout, os.Stderr, os.Stdin = ow, ew, ir
	go func() { io.WriteString(iw, stdin); iw.Close() }()
	var ob, eb bytes.Buffer
	done := make(chan struct{}, 2)
	go func() { io.Copy(&ob, or); done <- struct{}{} }()
	go func() { io.Copy(&eb, er); done <- struct{}{} }()
	err := f(args)
	ow.Close()
	ew.Close()
	<-done
	<-done
	var ex errExit
	switch {
	case errors.As(err, &ex):
		code = ex.code
	case err != nil:
		code = 1
		eb.WriteString("dbcanvas: " + err.Error())
	}
	return ob.String(), eb.String(), code
}

func dexCLIWant(t *testing.T, what, out string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Errorf("%s: no %q in\n%s", what, w, out)
		}
	}
}

func TestDexCLIQuery(t *testing.T) {
	_, _, asked := dexCLIService(t)
	run := func(stdin string, args ...string) (string, string, int) {
		t.Helper()
		return dexCLIRun(t, stdin, cliQuery, args...)
	}
	out, errs, code := run("", "lab", "ps-1", "SELECT 7 AS n, 'a|b' AS s, NULL AS z")
	if code != 0 || !regexp.MustCompile(`(?m)^n +s +z\n7 +a\|b +NULL\n`).MatchString(out) {
		t.Errorf("query: %d %q %q", code, out, errs)
	}
	out, _, code = run("SELECT 1 AS one, 2 AS two;\n", "lab", "pg-1", "--md")
	if code != 0 || out != "| one | two |\n| --- | --- |\n| 1 | 2 |\n" {
		t.Errorf("stdin as Markdown: %d %q", code, out)
	}
	out, _, code = run("SELECT 5 AS five", "lab", "pg-1", "-", "--json")
	var r dexResult
	if err := json.Unmarshal([]byte(out), &r); err != nil || code != 0 || len(r.Sets) != 1 || dexCellText(r.Sets[0].Rows[0][0]) != "5" {
		t.Errorf("json: %d %v %s", code, err, out)
	}
	out, errs, code = run("", "lab", "ps-1", "SELECT nope")
	if code != 1 || out != "" || !strings.Contains(errs, "Unknown column 'nope'") {
		t.Errorf("a refused statement: %d %q %q", code, out, errs)
	}
	out, _, code = run("", "lab", "ps-1", "SELECT nope", "--json")
	if code != 1 || !strings.Contains(out, "Unknown column") {
		t.Errorf("a refused statement as JSON: %d %q", code, out)
	}
	_, errs, code = run("", "lab", "nobody", "SELECT 1")
	if code != 1 {
		t.Error(code)
	}
	dexCLIWant(t, "no such node", errs, `no database "nobody"`, "ps-1", "mg-1")
	if _, errs, code = run("", "elsewhere", "ps-1", "SELECT 1"); code != 1 || !strings.Contains(errs, "elsewhere") {
		t.Errorf("no such stack: %d %q", code, errs)
	}
	out, _, code = run("", "lab", "ps-1", "SELECT 3 AS n", "--db", "mysql", "--limit", "1", "--all-members")
	if code != 0 {
		t.Error(code)
	}
	dexCLIWant(t, "all members", out, "== ps-1", "== ps-2", "3")
	if out, _, code = run("", "lab", "ps-1", "SELECT 3 AS n, 4 AS m", "--all-members", "--md"); code != 0 {
		t.Error(code)
	}
	dexCLIWant(t, "all members, md", out, "**ps-1**\n\n| n | m |", "**ps-2**")
	out, _, code = run("", "lab", "pg-1", "SELECT 3 AS n", "--all-members", "--json")
	if code != 0 || !json.Valid([]byte(out)) || strings.Contains(out, "s3cret") {
		t.Errorf("all members, json: %d %s", code, out)
	}
	_, errs, code = run("", "lab", "ps-1", "DROP TABLE notebook_none", "--all-members")
	if code != 1 || !strings.Contains(errs, "only reads") {
		t.Errorf("a write on every member: %d %q", code, errs)
	}
	if _, _, code = run("", "lab", "ps-1", "SELECT nope", "--all-members"); code != 1 {
		t.Errorf("refused on every member: %d", code)
	}
	if _, _, code = run("", "lab"); code == 0 {
		t.Error("too few arguments")
	}
	if out, _, code = run("", "lab", "vk-1", "PING"); code != 0 || !strings.Contains(out, "PONG") {
		t.Errorf("valkey: %d %q", code, out)
	}

	// MongoDB takes the shell's text, or a request as JSON.
	out, _, code = run("", "lab", "mg-1", `db.orders.find({status: "paid"}).limit(5)`, "--db", "shop")
	if n := len(*asked); code != 0 || n != 1 || (*asked)[0].Command != `db.orders.find({status: "paid"}).limit(5)` || (*asked)[0].Database != "shop" || !strings.Contains(out, "paid") {
		t.Errorf("mongo text: %d %q %+v", code, out, *asked)
	}
	_, _, code = run(`{"collection":"orders","operation":"find","filter":{"a":1}}`, "lab", "mg-1")
	if n := len(*asked); code != 0 || n != 2 || (*asked)[1].Mongo.Collection != "orders" || string((*asked)[1].Mongo.Filter) != `{"a":1}` {
		t.Errorf("mongo json: %d %+v", code, *asked)
	}
	if _, errs, code = run("", "lab", "mg-1", "{nope"); code != 1 || !strings.Contains(errs, "not valid JSON") {
		t.Errorf("bad mongo json: %d %q", code, errs)
	}
}

func TestDexCLIWatch(t *testing.T) {
	dexCLIService(t)
	// Ctrl-C ends a watch without an error.
	go func() {
		time.Sleep(2600 * time.Millisecond)
		p, _ := os.FindProcess(os.Getpid())
		p.Signal(os.Interrupt)
	}()
	out, _, code := dexCLIRun(t, "", cliQuery, "lab", "ps-1", "SELECT 11 AS n, 12 AS m", "--watch", "1")
	if n := strings.Count("\n"+out, "\n11  "); code != 0 || n < 2 || n > 4 || !regexp.MustCompile(`(?m)^\d\d:\d\d:\d\d$`).MatchString(out) {
		t.Errorf("watch: %d %q", code, out)
	}
}

func TestDexCLICheckMembers(t *testing.T) {
	dexCLIService(t)
	out, _, code := dexCLIRun(t, "", cliCheck, "lab", "ps-1")
	if code != 0 {
		t.Error(code)
	}
	dexCLIWant(t, "check list", out, "NAME", "mysql-connection-use", "Connections against the limit")
	if out, _, code = dexCLIRun(t, "", cliCheck, "lab", "ps-1", "mysql-connection-use", "--md"); code != 0 || !strings.HasPrefix(out, "| ") {
		t.Errorf("check: %d %q", code, out)
	}
	if out, _, code = dexCLIRun(t, "", cliCheck, "lab", "pg-1", "connections against the limit", "--json"); code != 0 || !json.Valid([]byte(out)) || !strings.Contains(out, `"verified"`) {
		t.Errorf("check by title: %d %q", code, out)
	}
	if out, _, code = dexCLIRun(t, "", cliCheck, "lab", "ps-1", "mysql-galera-state"); code != 0 || !strings.Contains(out, "not a Galera cluster member") {
		t.Errorf("a check that does not apply: %d %q", code, out)
	}
	if _, errs, code := dexCLIRun(t, "", cliCheck, "lab", "ps-1", "nope"); code != 1 || !strings.Contains(errs, `no check "nope"`) {
		t.Errorf("no such check: %d %q", code, errs)
	}

	// The cluster by its name on the canvas, or one of its nodes.
	for _, ref := range []string{"repl", "ps-2"} {
		if out, errs, code := dexCLIRun(t, "", cliMembers, "lab", ref, "settings", "--all", "--md"); code != 0 || !strings.Contains(out, "| max_connections |") || !strings.Contains(out, "ps-1") {
			t.Errorf("members %s: %d %.300q %q", ref, code, out, errs)
		}
	}
	if out, errs, code := dexCLIRun(t, "", cliMembers, "lab", "repl", "settings"); code != 0 || !strings.Contains(out, "Nothing differs.") {
		t.Errorf("two names of one server: %d %.300q %q", code, out, errs)
	}
	for _, what := range []string{"state", "users"} {
		if out, errs, code := dexCLIRun(t, "", cliMembers, "lab", "pat", what, "--json"); code != 0 || !json.Valid([]byte(out)) || strings.Contains(out, "SCRAM") {
			t.Errorf("members %s: %d %.300q %q", what, code, out, errs)
		}
	}
	if _, errs, code := dexCLIRun(t, "", cliMembers, "lab", "pat", "schema"); code == 0 || !strings.Contains(errs, "--db") {
		t.Errorf("schema without a database: %d %q", code, errs)
	}
	if out, errs, code := dexCLIRun(t, "", cliMembers, "lab", "repl", "schema", "--db", "mysql", "--all"); code != 0 {
		t.Errorf("schema: %d %.300q %q", code, out, errs)
	}
	if _, errs, code := dexCLIRun(t, "", cliMembers, "lab", "nope", "state"); code != 1 || !strings.Contains(errs, "nope") {
		t.Errorf("no such cluster: %d %q", code, errs)
	}
	if _, errs, code := dexCLIRun(t, "", cliMembers, "lab", "alone", "colours"); code == 0 || !strings.Contains(errs, "settings, state, users or schema") {
		t.Errorf("no such comparison: %d %q", code, errs)
	}
}

func TestDexCLINotebook(t *testing.T) {
	a, st, _ := dexCLIService(t)
	id := func(n string) string { return fmt.Sprintf("%d~n~%s", st.ID, n) }
	q := func(cid, node, engine, text string) dexNbCell {
		return dexNbCell{ID: cid, Kind: dexCellQuery, Engine: engine, ConnectionID: id(node), Connection: "lab · repl · " + node, Text: text, Database: map[string]string{dexPostgres: "postgres"}[engine]}
	}
	db := "notebook_cli"
	nb := dexNotebook{Title: "Everything", Cells: []dexNbCell{
		{ID: "n", Kind: dexCellNote, Text: "Why **this**"},
		q("a", "r1", dexMySQL, "CREATE DATABASE IF NOT EXISTS "+db+"; CREATE TABLE IF NOT EXISTS "+db+".t (id INT PRIMARY KEY, v INT); REPLACE INTO "+db+".t VALUES (1, 0), (2, 0)"),
		q("b", "r1", dexMySQL, "SET SESSION innodb_lock_wait_timeout = 7, sort_buffer_size = 300000"),
		q("c", "r1", dexMySQL, "SELECT @@innodb_lock_wait_timeout, :who AS who, :n + 1 AS n"),
		q("w", "p1", dexPostgres, "SELECT count(*) AS reads, extract(epoch FROM clock_timestamp())::bigint AS t FROM pg_class"),
		{ID: "k", Kind: dexCellCheck, Ref: "mysql-connection-use", ConnectionID: id("r1")},
		{ID: "r", Kind: dexCellRun, Title: "A lock wait", ConnectionID: id("r1"), Engine: dexMySQL, Spec: &qrScenario{Name: "pair", Cards: []qrCardSpec{
			{ID: "holder", Label: "holder", SQL: "UPDATE " + db + ".t SET v = v + 1 WHERE id = 1;\n-- @sleep 3s", Txn: qrTxn{Mode: "iteration", End: "rollback"}, Threads: 1, Count: 1, TimeLimitS: 20},
			{ID: "waiter", Label: "waiter", SQL: "UPDATE " + db + ".t SET v = v + 1 WHERE id = 1", Txn: qrTxn{Mode: "iteration", End: "rollback"}, Threads: 1, Count: 1, TimeLimitS: 20,
				Start: qrStart{Kind: "card", Card: "holder", Event: "running", MinRunningMs: 500}},
		}}},
		q("p", "r1", dexMySQL, "SELECT * FROM "+db+".t WHERE id = :n"),
		q("wide", "r1", dexMySQL, "SELECT * FROM mysql.user LIMIT 1"),
		q("z", "r1", dexMySQL, "DROP DATABASE "+db),
	}}
	nb.Cells[3].Params = map[string]any{"who": "O'Neil", "n": 41}
	nb.Cells[4].Kind, nb.Cells[4].EveryS, nb.Cells[4].ForS = dexCellWatch, 1, 3
	nb.Cells[7].Params, nb.Cells[7].Explain, nb.Cells[7].Measured = map[string]any{"n": 1}, true, true
	file := filepath.Join(t.TempDir(), "nb.json")
	j, _ := json.Marshal(nb)
	os.WriteFile(file, j, 0o600)

	out, errs, code := dexCLIRun(t, "", cliNotebookRun, file, "--timings", "--stack-file")
	if code != 0 {
		t.Fatalf("%d %s\n%s", code, errs, out)
	}
	t.Log(out)
	dexCLIWant(t, "notebook", out, "# Everything", "Why **this**", "## The lab", "| lab | repl · ps-1 | Percona Server for MySQL 8.0.46-37 |", "repl is Percona Server for MySQL: ps-1, ps-2.", "repl is behind psq.",
		"## Settings read or changed", "| innodb_lock_wait_timeout | 7 | changed | lab · repl · ps-1 | 3 |", "| max_connections | 1", "| innodb_lock_wait_timeout | 7 | read |", "| sort_buffer_size | 300000 | changed |",
		"O'Neil | 42", "With :who = 'O''Neil', :n = 41.", "Per second", " | t | ", "row lock on "+db+".t, index PRIMARY, held by holder", "Outcome: done",
		"*************************** 1. row ***************************", "measured by running this", "actual time", "## Make this lab", "```yaml")
	if strings.Contains(out, "s3cret") {
		t.Error("a password left the lab")
	}
	// The stack file in it makes the lab again.
	_, y, _ := strings.Cut(out, "```yaml\n")
	y, _, _ = strings.Cut(y, "\n```")
	sf, err := parseStackFile([]byte(y))
	if err != nil {
		t.Fatalf("the stack file does not read: %v\n%s", err, y)
	}
	d, _, err := stackFileDesign(sf, nil)
	if doc := buildDoc(Stack{Design: d}); err != nil || sf.Name != "lab" || len(doc.Nodes) != 7 || len(doc.Frames) != 2 || len(doc.Edges) != 1 {
		t.Errorf("%v %+v", err, sf)
	}

	// A cell that fails ends the run with 1, and the cells after it are not run.
	bad := dexNotebook{Title: "Stops", Cells: []dexNbCell{q("1", "r1", dexMySQL, "SELECT nope"), q("2", "r1", dexMySQL, "SELECT 2 AS two")}}
	if err := a.dexNbCreate(&bad); err != nil {
		t.Fatal(err)
	}
	if out, errs, code = dexCLIRun(t, "", cliNotebookRun, "stops"); code != 1 || !strings.Contains(errs, "Unknown column") || !strings.Contains(out, "Not run on lab") {
		t.Errorf("stops: %d %q %s", code, errs, out)
	}
	if out, _, code = dexCLIRun(t, "", cliNotebookList); code != 0 || !strings.Contains(out, "Stops") {
		t.Errorf("ls: %d %q", code, out)
	}
	if _, errs, code = dexCLIRun(t, "", cliNotebookRun, "missing"); code != 2 || !strings.Contains(errs, "missing") {
		t.Errorf("missing: %d %q", code, errs)
	}
	// A parameter without a value, and a notebook on standard input written to a file as HTML.
	none, _ := json.Marshal(dexNotebook{Title: "x", Cells: []dexNbCell{q("1", "r1", dexMySQL, "SELECT :a")}})
	if _, errs, code = dexCLIRun(t, string(none), cliNotebookRun, "-"); code != 1 || !strings.Contains(errs, ":a has no value") {
		t.Errorf("no value: %d %q", code, errs)
	}
	one, _ := json.Marshal(dexNotebook{Title: "x", Cells: []dexNbCell{q("1", "r1", dexMySQL, "SELECT 1 AS a, 2 AS b")}})
	page := filepath.Join(t.TempDir(), "x.html")
	if out, errs, code = dexCLIRun(t, string(one), cliNotebookRun, "-", "-o", page); code != 0 || out != "" || !strings.Contains(string(dexMust(os.ReadFile(page))), "<td>2</td>") {
		t.Errorf("html: %d %q %q", code, out, errs)
	}
	// The notebook as it is kept, with its results.
	out, _, code = dexCLIRun(t, string(one), cliNotebookRun, "-", "--json")
	var back dexNotebook
	if err := json.Unmarshal([]byte(out), &back); err != nil || code != 0 || back.Cells[0].Result == nil {
		t.Errorf("json: %d %v", code, err)
	}

	// One that ships, on a stack: it names no server of its own, and says what does not apply.
	for _, e := range []string{"MySQL", "PostgreSQL", "Valkey"} {
		out, errs, code = dexCLIRun(t, "", cliNotebookRun, "Health checks, "+e, "--stack", "lab")
		if strings.Contains(errs, "not running") || strings.Contains(errs, "no connection") || !strings.Contains(out, "# Health checks, "+e) || strings.Contains(out, "Not run") {
			t.Errorf("%s: %d %s\n%s", e, code, errs, out)
		}
		if code != 0 {
			t.Errorf("%s: a check that does not apply is not a failure: %s", e, errs)
		}
	}

	// On another stack: each connection's stand-in is found there, the run's too.
	other, err := a.store.CreateStack("copy", ttlLongest, nil, []byte(`{"nodes":[{"id":"x","type":"ps","label":"only"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	my, _ := json.Marshal(pxcSecrets{AdminUser: "admin", AdminPassword: "s3cret"})
	a.store.UpsertDeployment(Deployment{StackID: other.ID, NodeID: "x", ContainerID: "c-x", State: DeployRunning, Secrets: my, Config: json.RawMessage(`{"fqdn":"only.example.net"}`)})
	two, _ := json.Marshal(dexNotebook{Title: "x", Cells: []dexNbCell{q("1", "r1", dexMySQL, "SELECT 1 AS a, 2 AS b"),
		{ID: "r", Kind: dexCellRun, Spec: &qrScenario{Name: "one", Cards: []qrCardSpec{{ID: "a", SQL: "SELECT 1", StackID: st.ID, NodeID: "r1", Threads: 2, Count: 20, TimeLimitS: 10}}},
			Servers: map[string]dexNbServer{"a": {ConnectionID: id("r1"), Connection: "lab · repl · ps-1", Engine: dexMySQL}}}}})
	if out, errs, code = dexCLIRun(t, string(two), cliNotebookRun, "-", "--stack", "copy"); code != 0 || !strings.Contains(out, "Ran on copy · only") || !regexp.MustCompile(`\| Query 1 \| copy · only \| 2 \| 20 \| 0 \|`).MatchString(out) {
		t.Errorf("another stack: %d %s\n%s", code, errs, out)
	}
	pgOnly, _ := json.Marshal(dexNotebook{Title: "x", Cells: []dexNbCell{q("1", "p1", dexPostgres, "SELECT 1")}})
	if _, errs, code = dexCLIRun(t, string(pgOnly), cliNotebookRun, "-", "--stack", "copy"); code != 2 || !strings.Contains(errs, "nothing to stand in") {
		t.Errorf("no stand-in: %d %q", code, errs)
	}
}

// --watch says how fast each number changed since the last reading, row by row, as the page does.
func TestDexCLIWatchRates(t *testing.T) {
	res := func(a, b any, order ...int) dexResult {
		rows := [][]any{{"Questions", a}, {"Uptime_note", "x"}, {"Threads", b}}
		if len(order) > 0 {
			rows[0], rows[2] = rows[2], rows[0]
		}
		return dexResult{Sets: []dexResultSet{{Columns: []dexColumn{{Name: "Variable_name"}, {Name: "Value"}}, Rows: rows}}}
	}
	w := &cliWatch{last: map[string]cliReading{}}
	show := func(r dexResult, ago time.Duration) string {
		for k, v := range w.last {
			v.at = time.Now().Add(-ago)
			w.last[k] = v
		}
		var b strings.Builder
		cliResult(&b, false, r, w, "pxc-1")
		return b.String()
	}
	if s := show(res("100", "4"), 0); !strings.Contains(s, "per s") || strings.Contains(s, "/s") {
		t.Errorf("the first reading:\n%s", s)
	}
	s := show(res("2100", "4", 1), 10*time.Second)
	if !strings.Contains(s, "+200/s") || strings.Count(s, "/s") != 1 {
		t.Errorf("the second, in another order:\n%s", s)
	}
	doc := func(n string) dexResult {
		return dexResult{Sets: []dexResultSet{{Columns: []dexColumn{{Name: "opcounters"}}, Rows: [][]any{{"{}"}}, Documents: []json.RawMessage{json.RawMessage(`{"opcounters":{"insert":{"$numberLong":"` + n + `"}}}`)}}}}
	}
	show(doc("5"), 0)
	if s := show(doc("0"), 2*time.Second); !strings.Contains(s, "opcounters.insert") || !strings.Contains(s, "-2.5/s") {
		t.Errorf("a document:\n%s", s)
	}
	for v, want := range map[float64]string{0.25: "+0.25/s", 3.14: "+3.1/s", -7: "-7/s", 123.4: "+123/s"} {
		if got := cliRate(v); got != want {
			t.Errorf("%v: %s", v, got)
		}
	}
}
