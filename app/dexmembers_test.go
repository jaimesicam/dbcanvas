package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// membersStack is a stack with one cluster of each shape, its proxies, and a member that is down.
func membersStack(t *testing.T, app *App) Stack {
	t.Helper()
	design := `{"frames":[
	  {"id":"fx","type":"pxc","label":"pxc-a"},{"id":"fr","type":"mysql","label":"repl"},{"id":"fp","type":"patroni","label":"pat"},
	  {"id":"fm","type":"psmdb","label":"shards"},{"id":"fv","type":"valkeycluster","label":"vk"},{"id":"fg","type":"innodb","label":"gr"},
	  {"id":"fs","type":"valkeycluster","label":"sent","valkeyMode":"sentinel"}],
	 "nodes":[
	  {"id":"x1","type":"pxc","label":"pxc-1","frameId":"fx"},{"id":"x2","type":"pxc","label":"pxc-2","frameId":"fx"},{"id":"x3","type":"pxc","label":"pxc-3","frameId":"fx"},
	  {"id":"x4","type":"pxc","label":"garb","frameId":"fx","role":"arbitrator"},
	  {"id":"r1","type":"ps","label":"ps-1","frameId":"fr"},{"id":"r2","type":"ps","label":"ps-2","frameId":"fr","role":"replica"},
	  {"id":"p1","type":"patroni","label":"pg-1","frameId":"fp"},{"id":"p2","type":"patroni","label":"pg-2","frameId":"fp"},
	  {"id":"m0","type":"psmdb","label":"mongos-1","frameId":"fm","role":"mongos"},{"id":"mc","type":"psmdb","label":"cfg-1","frameId":"fm","role":"config"},
	  {"id":"m1","type":"psmdb","label":"s1r1","frameId":"fm","role":"shard"},{"id":"m2","type":"psmdb","label":"s2r1","frameId":"fm","role":"shard","shard":1},
	  {"id":"v1","type":"valkeycluster","label":"vk-1","frameId":"fv"},{"id":"v2","type":"valkeycluster","label":"vk-2","frameId":"fv"},
	  {"id":"s1","type":"valkeycluster","label":"se-1","frameId":"fs"},{"id":"s2","type":"valkeycluster","label":"se-2","frameId":"fs"},
	  {"id":"g1","type":"innodb","label":"gr-1","frameId":"fg"},{"id":"g2","type":"innodb","label":"gr-2","frameId":"fg"},
	  {"id":"solo","type":"ps","label":"alone"},
	  {"id":"hap","type":"haproxy","label":"hap"},{"id":"psq","type":"proxysql","label":"psq"},{"id":"pgb","type":"pgbouncer","label":"pgb"}],
	 "edges":[
	  {"id":"e1","type":"directional","from":{"node":"fx"},"to":{"node":"hap"}},
	  {"id":"e2","type":"directional","from":{"node":"fr"},"to":{"node":"psq"}},
	  {"id":"e3","type":"directional","from":{"node":"fp"},"to":{"node":"pgb"}}]}`
	st, err := app.store.CreateStack("members", ttlLongest, nil, []byte(design))
	if err != nil {
		t.Fatal(err)
	}
	my, _ := json.Marshal(pxcSecrets{AdminUser: "admin", AdminPassword: "s3cret"})
	pg, _ := json.Marshal(pgSecrets{SuperUser: "postgres", SuperPassword: "s3cret"})
	mo, _ := json.Marshal(mongoSecrets{AdminUser: "admin", AdminPassword: "s3cret"})
	for _, n := range buildDoc(st).Nodes {
		state, sec := DeployRunning, my
		cfg := map[string]any{"fqdn": n.Label + ".example.net", "role": n.Role}
		switch n.Type {
		case "patroni":
			sec = pg
		case "psmdb":
			sec = mo
			cfg["replSet"] = map[string]string{"m1": "rs0", "m2": "rs1", "mc": "cfg"}[n.ID]
		}
		if n.ID == "x3" || n.ID == "x4" {
			state = DeployStopped
		}
		b, _ := json.Marshal(cfg)
		if err := app.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: n.ID, ContainerID: "c-" + n.ID, State: state, Secrets: sec, Config: b}); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := app.store.GetStack(st.ID)
	return got
}

func memberLabels(c dexCluster) string {
	var out []string
	for _, m := range c.Members {
		s := m.Label
		if m.Set != "" {
			s += "/" + m.Set
		}
		if m.Router {
			s += "*"
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

func TestDexClusterOfEveryShape(t *testing.T) {
	app := newTestApp(t)
	st := membersStack(t, app)
	ctx := context.Background()
	id := func(shape, target, extra string) string {
		return dexRef{StackID: st.ID, Shape: shape, Target: target, Extra: extra}.String()
	}
	for _, c := range []struct {
		id, want       string
		sharded, multi bool
	}{
		{id("n", "x2", ""), "pxc-1 pxc-2", false, true},
		{id("hap", "hap", "read"), "pxc-1 pxc-2", false, true},
		{id("psq", "psq", ""), "ps-1 ps-2", false, false},
		{id("rtr", "fg", "rw"), "gr-1 gr-2", false, false},
		{id("pgb", "pgb", "pool"), "pg-1 pg-2", false, false},
		{id("n", "p2", ""), "pg-1 pg-2", false, false},
		{id("n", "m0", ""), "mongos-1* s1r1/rs0 s2r1/rs1 cfg-1/cfg", true, false},
		{id("vkc", "fv", ""), "vk-1 vk-2", true, false},
		{id("n", "s1", ""), "se-1 se-2", false, false},
		{id("n", "solo", ""), "alone", false, false},
	} {
		tg, err := app.dexResolve(ctx, c.id)
		if err != nil {
			t.Fatalf("%s: %v", c.id, err)
		}
		got := app.dexClusterOf(ctx, tg)
		if memberLabels(got) != c.want || got.Sharded != c.sharded || got.MultiWriter != c.multi {
			t.Errorf("%s: %q sharded %v multi %v (%s)", c.id, memberLabels(got), got.Sharded, got.MultiWriter, got.Why)
		}
		if (got.Why != "") != (c.want == "alone") {
			t.Errorf("%s: why = %q", c.id, got.Why)
		}
		// Every member is a connection of its own that resolves.
		for _, m := range got.Members {
			if _, err := app.dexResolve(ctx, m.ID); err != nil {
				t.Errorf("%s: member %s: %v", c.id, m.ID, err)
			}
		}
	}
	tg, _ := app.dexResolve(ctx, id("n", "x1", ""))
	c := app.dexClusterOf(ctx, tg)
	if b, _ := json.Marshal(c.Absent); string(b) != `[{"label":"pxc-3","why":"not running"},{"label":"garb","why":"an arbitrator, which holds no data"}]` {
		t.Errorf("absent = %s", b)
	}
	if b, _ := json.Marshal(c); strings.Contains(string(b), "s3cret") {
		t.Error("the cluster carries a password")
	}
	// A member of another cluster is not reachable through this one.
	if err := c.pick([]string{id("n", "r1", "")}); err == nil {
		t.Error("a node of another cluster was accepted as a member")
	}
}

func TestDexDoes(t *testing.T) {
	sql := func(s string) dexQueryRequest { return dexQueryRequest{SQL: s} }
	cmd := func(s string) dexQueryRequest { return dexQueryRequest{Command: s} }
	mongo := func(op, doc string) dexQueryRequest {
		r := dexQueryRequest{}
		r.Mongo.Operation, r.Mongo.Collection = op, "c"
		b, _ := json.Marshal(doc) // the page sends the text of the document
		r.Mongo.Filter, r.Mongo.Pipeline = b, b
		return r
	}
	for _, c := range []struct {
		engine string
		req    dexQueryRequest
		want   string
	}{
		{dexMySQL, sql("SELECT 1; SHOW STATUS"), dexDoesRead},
		{dexMySQL, sql("CHECKSUM TABLE t"), dexDoesRead},
		{dexMySQL, sql("SELECT 1; DROP TABLE t"), dexDoesWrite},
		{dexMySQL, sql("SELECT * FROM t INTO OUTFILE '/tmp/x'"), dexDoesWrite},
		{dexMySQL, sql("SET GLOBAL x = 1"), dexDoesSetting},
		{dexMySQL, sql("SET GLOBAL x = 1; DELETE FROM t"), dexDoesWrite},
		{dexPostgres, sql("WITH x AS (DELETE FROM t RETURNING 1) SELECT * FROM x"), dexDoesWrite},
		{dexPostgres, sql("ALTER SYSTEM SET work_mem = '8MB'"), dexDoesSetting},
		{dexPostgres, sql("ALTER TABLE t ADD c int"), dexDoesWrite},
		{dexValkey, cmd("INFO replication"), dexDoesRead},
		{dexValkey, cmd("config get maxmemory"), dexDoesRead},
		{dexValkey, cmd("CONFIG SET maxmemory 1"), dexDoesSetting},
		{dexValkey, cmd("DEL a"), dexDoesWrite},
		{dexValkey, cmd("GET a\nFLUSHALL"), dexDoesWrite},
		{dexMongoDB, mongo("find", `{}`), dexDoesRead},
		{dexMongoDB, cmd("db.c.find({a: 1}).sort({a: 1})"), dexDoesRead},
		{dexMongoDB, cmd("show collections"), dexDoesRead},
		{dexMongoDB, cmd("db.c.find({}); db.c.deleteMany({})"), dexDoesWrite},
		{dexMongoDB, cmd(`db.runCommand({drop: "c"})`), dexDoesWrite},
		{dexMongoDB, cmd(`db.adminCommand({setParameter: 1, x: 2})`), dexDoesSetting},
		{dexMongoDB, cmd(`db.c.aggregate([{$match: {}}, {$out: "x"}])`), dexDoesWrite},
		{dexMongoDB, mongo("command", `{"serverStatus": 1}`), dexDoesRead},
		{dexMongoDB, mongo("command", `{"drop": "c"}`), dexDoesWrite},
		{dexMongoDB, mongo("command", `{"setParameter": 1, "x": 2}`), dexDoesSetting},
		{dexMongoDB, mongo("aggregate", `[{"$match":{}},{"$out":"x"}]`), dexDoesWrite},
		{dexMongoDB, mongo("aggregate", `[{"$match":{}}]`), dexDoesRead},
	} {
		if got, w := dexDoes(c.engine, c.req); got != c.want {
			t.Errorf("%s %s%s%s: %s (%s), want %s", c.engine, c.req.SQL, c.req.Command, c.req.Mongo.Filter, got, w, c.want)
		}
	}
}

func TestDexSecretsStayHidden(t *testing.T) {
	for name, want := range map[string]bool{"requirepass": true, "masterauth": true, "wsrep_sst_auth": true, "report_password": true,
		"validate_password.length": false, "password_history": false, "tls-key-file-pass": true, "max_connections": false,
		"security.ldap.bind.queryPassword": true, "caching_sha2_password_private_key_path": false} {
		if dexSecretSetting(name) != want {
			t.Errorf("%s: secret = %v", name, !want)
		}
	}
	got := dexHideIn("user=repl password='p w' host=10.0.0.2 and postgres://u:pw@h/db")
	if strings.Contains(got, "p w") || strings.Contains(got, "pw@") || !strings.Contains(got, "10.0.0.2") {
		t.Error(got)
	}
	a, b := "hash1", "hash2"
	r := dexRow{Cells: []*string{&a, &a, &b, nil}, Differs: true}
	dexLetters(&r, "set")
	if *r.Cells[0] != "set (A)" || *r.Cells[1] != "set (A)" || *r.Cells[2] != "set (B)" || r.Cells[3] != nil {
		t.Errorf("%v %v %v", *r.Cells[0], *r.Cells[1], *r.Cells[2])
	}
	who, rules, pw := dexACL("user app on #aabb ~* &* +@all")
	if who != "app" || rules != "on"+" ~* &* +@all" && rules != "~* &* +@all" || pw != "#aabb" {
		t.Error(who, rules, pw)
	}
	if strings.Contains(rules, "#") {
		t.Error("the rules carry a hash")
	}
	g := dexReAuthPart.ReplaceAllString("GRANT USAGE ON *.* TO `a`@`%` IDENTIFIED BY PASSWORD '*ABC' WITH GRANT OPTION", "$2")
	if strings.Contains(g, "ABC") || !strings.Contains(g, "GRANT OPTION") {
		t.Error(g)
	}
}

func TestDexLineUpMarksTheOddOne(t *testing.T) {
	f := func(v string) []dexFact { return []dexFact{{Name: "n", Val: v}} }
	rows := dexLineUp([][]dexFact{f("1"), f("1"), f("2"), nil}, []bool{true, true, true, false})
	if len(rows) != 1 || !rows[0].Differs || fmt.Sprint(rows[0].Odd) != "[2]" {
		t.Errorf("%+v", rows)
	}
	rows = dexLineUp([][]dexFact{f("1"), f("2")}, []bool{true, true})
	if fmt.Sprint(rows[0].Odd) != "[0 1]" {
		t.Errorf("with no majority both are marked: %+v", rows[0].Odd)
	}
	rows = dexLineUp([][]dexFact{f("1"), nil}, []bool{true, false})
	if rows[0].Differs {
		t.Error("a member that was not read makes no difference")
	}
	// Its own host name in a value is expected.
	x, y := "/var/log/pxc-1.log", "/var/log/pxc-2.log"
	r := dexRow{Name: "some_file", Cells: []*string{&x, &y}, Differs: true}
	dexExplainRow(dexMySQL, &r, []dexMember{{Host: "pxc-1.example.net"}, {Host: "pxc-2.example.net"}})
	if r.Expected == "" {
		t.Error("a value that differs by the host name alone was not set aside")
	}
}

func TestDexSettleAndReadings(t *testing.T) {
	pg := func(v map[string]string, writer bool) dexMemberState { return dexMemberState{v: v, Writer: writer} }
	c := dexCluster{Engine: dexPostgres, Kind: "patroni", Members: []dexMember{{Label: "a"}, {Label: "b"}}}
	st := []dexMemberState{pg(map[string]string{"WAL written": "0/3000400"}, true), pg(map[string]string{"WAL replayed": "0/3000000"}, false)}
	ok := []bool{true, true}
	dexSettle(dexPostgres, c, st, ok)
	if st[1].Lag != "1.0 KiB behind" || !st[1].Behind {
		t.Errorf("lag = %q", st[1].Lag)
	}
	if r := dexReadings(c, st, ok); len(r) != 0 {
		t.Errorf("%+v", r)
	}
	st[1].Writer = true
	if r := dexReadings(c, st, ok); len(r) != 1 || !strings.Contains(r[0].Text, "a and b") {
		t.Errorf("two primaries: %+v", r)
	}
	id, slots, of := dexValkeySlots("aa 10.0.0.2:6379@16379,h1 myself,master - 0 0 1 connected 0-5460 [77->-bb]\nbb 10.0.0.3:6379@16379 slave aa 0 0 1 connected")
	if id != "aa" || slots != "0-5460" || of != "" {
		t.Error(id, slots, of)
	}
	q := dexSamePosition([]dexPosition{{"5", true}, {"5", true}}, []dexPosition{{"5", true}, {"5", true}})
	if !q.Level || !q.Still {
		t.Errorf("%+v", q)
	}
	if q := dexSamePosition([]dexPosition{{"5", true}, {"", false}}, []dexPosition{{"5", true}, {"5", true}}); q.Known {
		t.Error("a position that could not be read is not known")
	}
}

func TestDexSumBounds(t *testing.T) {
	d := dexObjectDetail{PrimaryKey: []string{"a", "b"}, Columns: []dexColumnInfo{{Name: "a", Type: "int"}, {Name: "b", Type: "varchar(9)"}}}
	m, _ := dexNewSumTable(dexMySQL, dexObjectRef{Database: "d", Name: "t"}, d)
	if got := m.where([]string{"1", "x'y"}, nil); got != " WHERE ((`a` > 1) OR (`a` = 1 AND `b` > 'x\\'y'))" {
		t.Error(got)
	}
	if got := m.where(nil, []string{"1", "z"}); got != " WHERE ((`a` < 1) OR (`a` = 1 AND `b` <= 'z'))" {
		t.Error(got)
	}
	d.PrimaryKey = nil
	if _, err := dexNewSumTable(dexMySQL, dexObjectRef{Name: "t"}, d); err == nil {
		t.Error("a table without a primary key was accepted")
	}
}

// ---------------------------------------------------------------- against real servers

func membersLive(t *testing.T, engine string) (*App, Stack) {
	app, _ := dexLive(t, engine)
	// The servers under test run on this machine, so their files are here too.
	dexInNodeStub = func(script string, env []string) (string, error) {
		cmd := exec.Command("sh", "-c", script)
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.Output()
		return string(out), err
	}
	t.Cleanup(func() { dexInNodeStub = nil })
	return app, membersStack(t, app)
}

func membersCall(t *testing.T, app *App, method, path, body string) map[string]any {
	t.Helper()
	mux := http.NewServeMux()
	for _, rt := range dexMembersRoutes() {
		mux.Handle(rt.Pattern(), rt.Handler(app))
	}
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, withPrincipal(req, principal{}))
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
	}
	out["status"] = w.Code
	return out
}

func TestDexMembersRunLive(t *testing.T) {
	app, st := membersLive(t, dexMySQL)
	hap := fmt.Sprintf("%d~hap~hap~write", st.ID)
	x1 := fmt.Sprintf("%d~n~x1", st.ID)
	run := func(body string) map[string]any {
		return membersCall(t, app, "POST", "/api/dbexplorer/members/run", `{"connectionId":"`+hap+`",`+body+`}`)
	}
	r := run(`"sql":"SELECT CONNECTION_ID() AS id"`)
	ms, _ := r["members"].([]any)
	if len(ms) != 2 {
		t.Fatalf("%v", r)
	}
	a, b := fmt.Sprint(dexPath(ms[0], "result", "sets")), fmt.Sprint(dexPath(ms[1], "result", "sets"))
	if a == b {
		t.Error("both members answered from one connection")
	}
	// One member's failure is that member's; here both fail alike and the call still answers.
	if r := run(`"sql":"SELECT nope"`); fmt.Sprint(dexPath(r["members"].([]any)[0], "result", "error", "code")) != "1054" {
		t.Errorf("%v", r)
	}
	if r := run(`"sql":"CREATE DATABASE members_no"`); r["confirm"] != dexDoesWrite {
		t.Errorf("a write ran unasked: %v", r)
	}
	if r := run(`"sql":"CREATE DATABASE members_no","writes":true`); r["status"] != 400 {
		t.Errorf("a write ran with no member named: %v", r)
	}
	if r := run(`"sql":"CREATE DATABASE members_no","writes":true,"each":true`); r["status"] != 400 {
		t.Errorf("a write ran everywhere: %v", r)
	}
	r = run(`"sql":"CREATE DATABASE members_yes","writes":true,"writer":"` + x1 + `"`)
	if ms, _ := r["members"].([]any); len(ms) != 1 || dexPath(ms[0], "result", "error") != nil {
		t.Errorf("%v", r)
	}
	r = run(`"sql":"DROP DATABASE members_yes","writes":true,"writer":"` + x1 + `"`)
	if ms, _ := r["members"].([]any); len(ms) != 1 || dexPath(ms[0], "result", "error") != nil {
		t.Errorf("%v", r)
	}
	// The read-only mode holds on the server, not only in the check of the text.
	ctx := context.Background()
	tg, _ := app.dexResolve(ctx, x1)
	ad, _ := app.dexOpen(ctx, tg)
	res, err := app.dexRunOnMember(ctx, tg, ad, dexQueryRequest{SQL: "CREATE TABLE test.members_x (a int)", TimeoutS: 5}, true)
	if err != nil || res.Error == nil || res.Error.Code != "1792" {
		t.Errorf("a write in a read run: %v %+v", err, res.Error)
	}
	if r := run(`"sql":"SELECT 1 FROM information_schema.COLUMNS WHERE SLEEP(0.2) = 1","timeoutS":1`); fmt.Sprint(dexPath(r["members"].([]any)[1], "result", "error", "code")) != "DBX_TIMEOUT" {
		t.Errorf("%v", r)
	}
	if r := run(`"sql":"UPDATE mysql.user SET user = user","explain":true`); dexPath(r["members"].([]any)[0], "result", "error") != nil {
		t.Errorf("the plan of a write: %v", r)
	}
}

func TestDexMembersCompareLive(t *testing.T) {
	for _, c := range []struct{ engine, conn string }{{dexMySQL, "x1"}, {dexPostgres, "p1"}, {dexValkey, "v1"}} {
		t.Run(c.engine, func(t *testing.T) {
			app, st := membersLive(t, c.engine)
			base := fmt.Sprintf("/api/dbexplorer/connections/%d~n~%s/members", st.ID, c.conn)
			for _, p := range []string{"", "/settings", "/users"} {
				r := membersCall(t, app, "GET", base+p, "")
				ms, _ := dexPath(r, "cluster", "members").([]any)
				rows, _ := r["rows"].([]any)
				if len(ms) != 2 || len(rows) == 0 || dexPath(ms[0], "error") != nil || r["error"] != nil {
					t.Fatalf("%s: %d members, %d rows, %v %v", p, len(ms), len(rows), dexPath(ms[0], "error"), r["error"])
				}
				for _, x := range rows {
					if d, _ := dexPath(x, "differs").(bool); d && p != "" {
						t.Errorf("%s: the same server differs from itself: %v", p, x)
					}
				}
				qs, _ := r["queries"].([]any)
				if len(qs) == 0 {
					t.Errorf("%s: the statements behind it are not shown", p)
				}
				for _, q := range qs {
					if s := dexStr(dexPath(q, "text")); s == "" || strings.Contains(s, "dbcanvas-dex") || dexStr(dexPath(q, "connectionId")) == "" {
						t.Errorf("%s: %v", p, q)
					}
				}
				if p == "" && dexStr(dexPath(ms[0], "role")) == "" {
					t.Error("no role")
				}
			}
		})
	}
}

func TestDexMembersDataLive(t *testing.T) {
	for _, engine := range []string{dexMySQL, dexPostgres} {
		t.Run(engine, func(t *testing.T) {
			app, st := membersLive(t, engine)
			ctx := context.Background()
			node := map[string]string{dexMySQL: "x1", dexPostgres: "p1"}[engine]
			tg, err := app.dexResolve(ctx, fmt.Sprintf("%d~n~%s", st.ID, node))
			if err != nil {
				t.Fatal(err)
			}
			plain := dexOpenStub
			own := func(id string) string {
				if strings.HasSuffix(id, "2") {
					return "members_t2"
				}
				return "members_t1"
			}
			sql := func(db string, qs ...string) {
				t.Helper()
				ad, err := plain(ctx, tg)
				if err != nil {
					t.Fatal(err)
				}
				defer ad.Close()
				for _, q := range qs {
					if _, _, err := dexReadText(ctx, ad, db, q); err != nil {
						t.Fatalf("%s: %v", q, err)
					}
				}
			}
			drop := func() { sql("", "DROP DATABASE IF EXISTS members_t1", "DROP DATABASE IF EXISTS members_t2") }
			drop()
			t.Cleanup(drop)
			for _, db := range []string{"members_t1", "members_t2"} {
				sql("", "CREATE DATABASE "+db)
				if engine == dexMySQL {
					sql(db, "CREATE TABLE t (id INT, k VARCHAR(20), n DECIMAL(10,2), b BLOB, at DATETIME(3), j JSON, PRIMARY KEY (id, k))",
						"INSERT INTO t WITH RECURSIVE s(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM s WHERE i < 900) SELECT i, CONCAT('k''', i), i/3, IF(i%5, UNHEX(MD5(i)), NULL), '2026-01-02 03:04:05.678', '{\"a\": 1}' FROM s",
						"INSERT INTO t SELECT id + 900, k, n, b, at, j FROM t", "INSERT INTO t SELECT id + 1800, k, n, b, at, j FROM t")
				} else {
					sql(db, "CREATE TABLE t (id int, k text, n numeric(10,2), b bytea, at timestamptz, j jsonb, PRIMARY KEY (id, k))",
						"INSERT INTO t SELECT i, 'k'''||i, i/3.0, CASE WHEN i%5 > 0 THEN decode(md5(i::text), 'hex') END, '2026-01-02 03:04:05.678+00', '{\"a\": 1}' FROM generate_series(1, 3600) i")
				}
			}
			// pin and DescribeObject look at the concrete adapter, so the stand-in only renames, and the
			// session is opened on the real one.
			dexOpenStub = func(ctx context.Context, x dexTarget) (dexAdapter, error) {
				ad, err := plain(ctx, x)
				if p, ok := ad.(*dexPGAdapter); ok {
					n := p.t.(*dexPGNet)
					dsn := n.dsn
					n.dsn = func(db string) string { return dsn(strings.ReplaceAll(db, "members_t", own(x.Conn.ID))) }
					return ad, err
				}
				return ad, err
			}
			c := app.dexClusterOf(ctx, tg)
			ref := dexObjectRef{Database: "members_t", Schema: "public", Name: "t"}
			if engine == dexMySQL {
				// MySQL names the database in the statement, so the two members are compared by hand.
				testMySQLSums(t, app, tg, sql)
				return
			}
			out, err := app.dexCompareData(ctx, c, ref, 30)
			if err != nil || out.Differ != 0 || out.Read != 3600 || out.Stopped != "" {
				t.Fatalf("%v %+v", err, out)
			}
			sql("members_t2", "DELETE FROM t WHERE id = 7", "UPDATE t SET n = 1 WHERE id = 3000", "INSERT INTO t (id, k) VALUES (9999, 'x')")
			out, err = app.dexCompareData(ctx, c, ref, 30)
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			for _, r := range out.Rows {
				got += fmt.Sprintf("%s|%s|%s|%s\n", r.Name, r.Sub, dexText(r.Cells[0]), dexText(r.Cells[1]))
			}
			want := "id = 7, k = k'7||has the row (A)|\nid = 3000, k = k'3000|n|1000.00|1.00\nid = 9999, k = x|||has the row (A)\n"
			if got != want {
				t.Errorf("got\n%s", got)
			}
			ct := app.dexCompareCounts(ctx, c, "members_t", nil, true)
			if len(ct.Rows) != 1 || ct.Rows[0].Differs || !strings.Contains(ct.Note, "Counted") {
				t.Errorf("%+v", ct)
			}
			sql("members_t2", "ALTER TABLE t ADD extra int", "CREATE INDEX t_n ON t (n)", "CREATE TABLE only2 (a int, b int)")
			r := membersCall(t, app, "GET", "/api/dbexplorer/connections/"+tg.Conn.ID+"/members/schema?database=members_t", "")
			var names []string
			for _, x := range r["rows"].([]any) {
				names = append(names, dexStr(dexPath(x, "name"))+"/"+dexStr(dexPath(x, "sub")))
			}
			if strings.Join(names, " ") != "public.only2/ public.t/column extra public.t/index t_n" {
				t.Errorf("%v", names)
			}
		})
	}
}

// testMySQLSums runs the checksum statements on two databases that stand for two members.
func testMySQLSums(t *testing.T, app *App, tg dexTarget, sql func(db string, qs ...string)) {
	ctx := context.Background()
	s, err := app.dexHoldForSum(ctx, tg.Conn.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.end("done")
	ad, _ := app.dexOpen(ctx, tg)
	defer ad.Close()
	det, err := ad.DescribeObject(ctx, "members_t1", dexObjectRef{Database: "members_t1", Name: "t", Kind: dexKindTable})
	if err != nil {
		t.Fatal(err)
	}
	mk := func(db string) dexSumTable {
		x, err := dexNewSumTable(dexMySQL, dexObjectRef{Database: db, Name: "t"}, det)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	one, two := mk("members_t1"), mk("members_t2")
	sum := func(x dexSumTable, lo, hi []string) string {
		_, r, err := dexReadText(ctx, s.ad, "", x.sumSQL(lo, hi))
		if err != nil {
			t.Fatal(err)
		}
		return dexText(r[0][0]) + " " + dexText(r[0][1])
	}
	_, e, err := dexReadText(ctx, s.ad, "", one.edgeSQL(nil, 1000))
	if err != nil {
		t.Fatal(err)
	}
	edge := []string{dexText(e[0][0]), dexText(e[0][1])}
	if a, b := sum(one, nil, edge), sum(two, nil, edge); a != b || !strings.HasPrefix(a, "1000 ") || strings.HasSuffix(a, " 0-0") {
		t.Errorf("equal ranges: %s and %s", a, b)
	}
	rest := sum(one, edge, nil)
	if !strings.HasPrefix(rest, "2600 ") {
		t.Errorf("the ranges do not meet: %s", rest)
	}
	sql("members_t2", "UPDATE t SET b = NULL WHERE id = 1001")
	if sum(one, nil, edge) != sum(two, nil, edge) || sum(two, edge, nil) == rest {
		t.Error("one changed value was not seen, or was seen in the wrong range")
	}
	// The whole walk, on a cluster whose two members are this one server.
	c := app.dexClusterOf(ctx, tg)
	out, err := app.dexCompareData(ctx, c, dexObjectRef{Database: "members_t1", Name: "t"}, 20)
	if err != nil || out.Differ != 0 || out.Read != 3600 || out.Stopped != "" {
		t.Fatalf("%v %+v", err, out)
	}
	ct := app.dexCompareCounts(ctx, c, "members_t1", nil, true)
	if len(ct.Rows) != 1 || dexText(ct.Rows[0].Cells[0]) != "3600" {
		t.Errorf("%+v", ct.Rows)
	}
	r := membersCall(t, app, "GET", "/api/dbexplorer/connections/"+tg.Conn.ID+"/members/schema?database=members_t1", "")
	if rows, _ := r["rows"].([]any); len(rows) != 0 || r["same"] != float64(1) {
		t.Errorf("%v", r)
	}
}

func TestDexWhoLive(t *testing.T) {
	clear(dexWhoCache.node)
	clear(dexWhoCache.role)
	app, st := membersLive(t, dexMySQL)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ask := func(conn string, sqls ...string) *dexWho {
		t.Helper()
		tg, err := app.dexResolve(ctx, fmt.Sprintf("%d~%s", st.ID, conn))
		if err != nil {
			t.Fatal(err)
		}
		s := dexLiveSession(t, app, tg, "")
		var res dexResult
		for _, q := range sqls {
			req := dexQueryRequest{SQL: q}
			res = app.dexSessionQuery(ctx, s, req)
			app.dexWhoAnswered(ctx, s, req, &res)
			if res.Error != nil {
				t.Fatal(res.Error)
			}
		}
		if w, ok := res.Extra["who"].(dexWho); ok {
			return &w
		}
		return nil
	}
	if w := ask("n~x1", "SELECT 1"); w != nil {
		t.Errorf("a direct connection needs no telling: %+v", w)
	}
	if w := ask("hap~hap~write", "SELECT 1"); w == nil || w.Guess || w.Server == "" {
		t.Errorf("%+v", w)
	}
	if w := ask("psq~psq", "SELECT 1"); w == nil || !w.Guess {
		t.Errorf("%+v", w)
	}
	if w := ask("psq~psq", "BEGIN"); w != nil {
		t.Errorf("asked right after BEGIN: %+v", w)
	}
	if w := ask("psq~psq", "BEGIN", "SELECT 1"); w == nil || w.Guess {
		t.Errorf("%+v", w)
	}
	if !dexSameHost("vk-1.example.net", "vk-1") || dexSameHost("10.0.0.1", "10.0.0.2") {
		t.Error("host names")
	}
}
