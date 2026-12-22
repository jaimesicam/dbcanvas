package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDexCheckCatalogue(t *testing.T) {
	seen, n := map[string]bool{}, map[string]int{}
	for _, c := range dexCheckCatalog() {
		if seen[c.ID] {
			t.Errorf("%s is in the catalogue twice", c.ID)
		}
		seen[c.ID] = true
		n[c.Engine]++
		if c.Title == "" || c.Answers == "" || c.Category == "" || len(c.Stmts) == 0 {
			t.Errorf("%s lacks a title, a question, a category or a statement", c.ID)
		}
		for _, l := range c.Look {
			if _, err := dexLookParse(l.When); err != nil {
				t.Errorf("%s: %v", c.ID, err)
			}
			if strings.ContainsRune(l.Note, '\u2014') {
				t.Errorf("%s: em dash in %q", c.ID, l.Note)
			}
		}
		if (c.Why == "") != (c.Group == "") || (c.Why == "") != (c.Fix == nil) {
			t.Errorf("%s: a schema note needs a heading, a reason and a statement", c.ID)
		}
		for _, st := range c.Stmts {
			if c.Run != nil || strings.HasPrefix(st.Text, "XA RECOVER") {
				continue
			}
			if err := dexCheckReads(c.Engine, st.Text); err != nil {
				t.Errorf("%s does not only read: %v", c.ID, err)
			}
		}
	}
	for e, min := range map[string]int{dexMySQL: 25, dexPostgres: 25, dexMongoDB: 10, dexValkey: 10} {
		if n[e] < min {
			t.Errorf("%s has %d checks, want at least %d", e, n[e], min)
		}
	}
}

func TestDexCheckServerAndStatement(t *testing.T) {
	for banner, want := range map[string]string{
		"8.0.46-0ubuntu0.24.04.6 (Ubuntu)": "MySQL 8.0", "10.11.6-MariaDB (MariaDB Server)": "MariaDB 10.11",
		"5.5.5-11.4.2-MariaDB-log": "MariaDB 11.4", "8.4.3-3 (Percona Server (GPL))": "MySQL 8.4",
	} {
		if got := dexCheckServerOf(dexMySQL, banner).Label; got != want {
			t.Errorf("%q is %q, want %q", banner, got, want)
		}
	}
	if got := dexCheckServerOf(dexPostgres, "PostgreSQL 17.2 on x86_64").Label; got != "PostgreSQL 17" {
		t.Error(got)
	}
	pick := func(id, engine, banner string) (string, string) {
		c, ok := dexCheckByID(id)
		if !ok {
			t.Fatal(id)
		}
		s := dexCheckServerOf(engine, banner)
		st, why := c.stmt(s)
		return dexCheckText(st.Text, s, ""), why
	}
	if s, _ := pick("mysql-lock-waits", dexMySQL, "5.7.44"); !strings.Contains(s, "INNODB_LOCK_WAITS") {
		t.Error("5.7 has no data_lock_waits")
	}
	if s, _ := pick("mysql-replica-status", dexMySQL, "11.4.2-MariaDB"); s != "SHOW ALL SLAVES STATUS" {
		t.Error(s)
	}
	if s, _ := pick("mysql-buffer-pool", dexMySQL, "11.4.2-MariaDB"); !strings.Contains(s, "information_schema.global_status") {
		t.Error("MariaDB keeps its status in information_schema")
	}
	if s, _ := pick("pg-checkpoints", dexPostgres, "PostgreSQL 18.1"); !strings.Contains(s, "pg_stat_checkpointer") {
		t.Error("17 moved the checkpoint counters")
	}
	if _, why := pick("pg-io", dexPostgres, "PostgreSQL 14.1"); why == "" {
		t.Error("pg_stat_io is 16 and later")
	}
	if _, why := pick("mysql-galera-state", dexMySQL, "8.0.36"); !strings.Contains(why, "Galera") {
		t.Error(why)
	}
	c, _ := dexCheckByID("mysql-top-statements")
	if _, why := c.stmt(dexCheckServer{Engine: dexMySQL, Flavor: "mariadb", Major: 10, Minor: 11, NoPS: true}); !strings.Contains(why, "performance schema is off") {
		t.Error("an empty table would read as nothing wrong: ", why)
	}
}

func TestDexCheckLooksAndMask(t *testing.T) {
	set := dexTableSet("name", "value", "note")
	set.Rows = [][]any{{"innodb_log_waits", "12", nil}, {"requirepass", "hunter2", nil}, {"primary_conninfo", "host=a password=hunter2 user=r", nil},
		{"q", "CREATE USER a IDENTIFIED BY 'hunter2'", "postgres://u:hunter2@h/db"}}
	c := dexCheck{Look: []dexCheckLook{{"name = Innodb_log_waits and value > 9", "{value} waits"}, {"value > 9", "over nine"}, {"note = ", "no note"}}}
	n := dexCheckNotes(&c, set)
	if len(n) != 5 || n[0].Text != "12 waits" || n[1].Text != "over nine" {
		t.Errorf("%+v", n)
	}
	dexCheckMask(&set)
	if b, _ := json.Marshal(set); strings.Contains(string(b), "hunter2") {
		t.Errorf("a password is shown: %s", b)
	}
	if _, err := dexLookParse("seconds is large"); err == nil {
		t.Error("not a rule")
	}
}

func TestDexCheckReads(t *testing.T) {
	for _, x := range [][2]string{{dexMySQL, "DELETE FROM t"}, {dexMySQL, "SELECT 1; SELECT 2"}, {dexMySQL, "SELECT * FROM t INTO OUTFILE '/tmp/x'"}, {dexPostgres, "WITH x AS (DELETE FROM t RETURNING *) SELECT * FROM x"},
		{dexPostgres, "EXPLAIN ANALYZE DELETE FROM t"}, {dexPostgres, "SELECT * INTO b FROM t"}, {dexValkey, "FLUSHALL"}, {dexValkey, "CONFIG SET maxmemory 1"}, {dexValkey, "ACL LIST"}, {dexMongoDB, `{"drop": "t"}`},
		{dexMongoDB, `{"aggregate": "t", "pipeline": [{"$out": "u"}], "cursor": {}}`}} {
		if dexCheckReads(x[0], x[1]) == nil {
			t.Errorf("%s was let through", x[1])
		}
	}
	for _, x := range [][2]string{{dexMySQL, "SELECT 1;"}, {dexPostgres, "SHOW work_mem"}, {dexValkey, "CONFIG GET maxmemory*"}, {dexMongoDB, `{"serverStatus": 1}`}} {
		if err := dexCheckReads(x[0], x[1]); err != nil {
			t.Error(err)
		}
	}
}

func TestDexCheckMongoShape(t *testing.T) {
	raw := json.RawMessage(`{"set":"rs0","members":[{"name":"a:27017","stateStr":"PRIMARY","health":1.0,"optimeDate":{"$date":"2026-12-22T00:00:00Z"}},{"name":"b:27017","stateStr":"RECOVERING","health":0.0,"lastHeartbeatMessage":"no route"}],"ok":1.0}`)
	c, _ := dexCheckByID("mongodb-replica-set")
	set, err := dexCheckMongoSet(dexResultSet{Documents: []json.RawMessage{raw}}, c.Path, c.Fields)
	if err != nil || len(set.Rows) != 2 || dexStr(set.Rows[0][0]) != "a:27017" {
		t.Fatalf("%v %+v", err, set)
	}
	if n := dexCheckNotes(&c, set); len(n) != 2 || !strings.Contains(n[0].Text, "b:27017 cannot be reached: no route") {
		t.Errorf("%+v", n)
	}
	set, _ = dexCheckMongoSet(dexResultSet{Documents: []json.RawMessage{json.RawMessage(`{"cursor":{"firstBatch":[{"ns":"a.b"}],"id":0},"ok":1}`)}}, "", nil)
	if len(set.Rows) != 1 || set.Columns[0].Name != "ns" {
		t.Errorf("%+v", set)
	}
}

func TestDexOwnChecks(t *testing.T) {
	t.Setenv("DBCANVAS_DATA", t.TempDir())
	a := newTestApp(t)
	post := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		a.handleDexCheckSave(w, dexSigned("POST", "/api/dbexplorer/checks", body))
		return w
	}
	if w := post(`{"title":"Rows per shop","engine":"mysql","statement":"SELECT 1 AS n","look":[{"when":"n > 0","note":"{n} rows"}]}`); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := post(`{"title":"x","engine":"mysql","statement":"DROP TABLE t"}`); w.Code != http.StatusBadRequest {
		t.Errorf("a check that writes was saved: %s", w.Body)
	}
	c, ok := dexCheckByID("own:rows-per-shop")
	if !ok || !c.Own || c.Look[0].Note != "{n} rows" {
		t.Fatalf("%+v", c)
	}
	dir, _ := dexOwnCheckDir()
	_ = os.WriteFile(filepath.Join(dir, "broken.yaml"), []byte("title: b\nengine: mysql\nstatement: DROP TABLE x\n"), 0o600)
	if c, _ := dexCheckByID("own:broken"); c.Problem == "" {
		t.Error("a file edited by hand is held to the same rule")
	}
	r := dexSigned("DELETE", "/api/dbexplorer/checks/own:broken", "")
	r.SetPathValue("check", "own:broken")
	a.handleDexCheckDelete(httptest.NewRecorder(), r)
	if _, ok := dexCheckByID("own:broken"); ok {
		t.Error("it was deleted")
	}
	r.SetPathValue("check", "own:../x")
	w := httptest.NewRecorder()
	if a.handleDexCheckDelete(w, r); w.Code != http.StatusBadRequest {
		t.Error("a path is not an id")
	}
}

func dexSigned(method, path, body string) *http.Request {
	return withPrincipal(httptest.NewRequest(method, path, strings.NewReader(body)), principal{User: User{ID: 1}})
}

// The whole way: a connection of a stack, resolved, asked and answered over HTTP.
func TestDexChecksHTTPLive(t *testing.T) {
	t.Setenv("DBCANVAS_DATA", t.TempDir())
	a, _ := dexLive(t, dexMySQL)
	st, err := a.store.CreateStack("s", ttlLongest, nil, []byte(`{"nodes":[{"id":"n1","type":"ps","label":"db"}],"frames":[],"edges":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: "n1", State: DeployRunning, ContainerID: "c",
		Secrets: json.RawMessage(`{"rootPassword":"r","adminUser":"admin","adminPassword":"p1","appUser":"app","appPassword":"p2"}`)}); err != nil {
		t.Fatal(err)
	}
	id := dexRef{StackID: st.ID, Shape: dexShapeNode, Target: "n1"}.String()
	call := func(h http.HandlerFunc, method, path, body string, out any) {
		t.Helper()
		r := dexSigned(method, path, body)
		r.SetPathValue("cid", id)
		w := httptest.NewRecorder()
		h(w, r)
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), out) != nil {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		if strings.Contains(w.Body.String(), `"p2"`) || strings.Contains(w.Body.String(), `"error":`) {
			t.Errorf("%s: %.400s", path, w.Body)
		}
	}
	var list struct {
		Server dexCheckServer
		Checks []dexCheckInfo
	}
	call(a.handleDexChecks, "GET", "/api/dbexplorer/checks?connectionId="+id, "", &list)
	if list.Server.Label != "MySQL 8.0" || len(list.Checks) < 25 || !list.Checks[0].Here {
		t.Errorf("%+v", list.Server)
	}
	var run dexCheckResult
	call(a.handleDexCheckRun, "POST", "/api/dbexplorer/checks/run", `{"connectionId":"`+id+`","checkId":"mysql-connection-use"}`, &run)
	if len(run.Result.Sets) != 1 || len(run.Result.Sets[0].Rows) != 1 {
		t.Errorf("%+v", run)
	}
	var acc struct {
		Accounts []dexAccount
		Held     []dexHeldAccount
	}
	call(a.handleDexAccess, "GET", "/access", "", &acc)
	// The application's account is held but was not made on this server, so it is not offered.
	if len(acc.Accounts) == 0 || len(acc.Held) != 1 || !acc.Held[0].Current {
		t.Errorf("%+v", acc)
	}
	var ses struct{ Session dexSessInfo }
	call(a.handleDexSessionOpen, "POST", "/api/dbexplorer/sessions", `{"connectionId":"`+id+`","runAs":"app"}`, &ses)
	if ses.Session.User != "app" || ses.Session.RunAs != "app" {
		t.Errorf("%+v", ses)
	}
	if s, err := dexSessionGet(ses.Session.ID); err == nil {
		s.end("the test ended")
	}
}

// A fix is filled from the row, each value quoted for where it goes.
func TestDexFixText(t *testing.T) {
	want := map[string]string{
		"mysql-key-headroom":   "ALTER TABLE `a``b`.`t` MODIFY COLUMN `c` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT;",
		"mysql-no-primary-key": "ALTER TABLE `a``b`.`t` ADD COLUMN `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY;",
		"pg-fk-without-index":  `CREATE INDEX CONCURRENTLY ON "s"."t" ("x", y);`,
		"mongodb-index-use":    `db.getCollection("o\"r").hideIndex("i_1")`,
		"valkey-big-keys":      `UNLINK "a key"`,
	}
	row := dexCheckRow{"database_name": "a`b", "schema_name": "s", "table_name": "t", "column_name": "c", "type": "int unsigned",
		"key_columns": `"x", y`, "collection": `o"r`, "index_name": "i_1", "key": "a key"}
	for _, c := range dexCheckCatalog() {
		if w, ok := want[c.ID]; ok {
			if got := c.Fix(row); got != w {
				t.Errorf("%s: %s, want %s", c.ID, got, w)
			}
			delete(want, c.ID)
		}
		if c.Fix != nil && strings.Contains(c.Fix(dexCheckRow{}), "{") == false && c.Engine != dexMongoDB {
			t.Errorf("%s: the fix names nothing from the row", c.ID)
		}
	}
	if len(want) > 0 {
		t.Errorf("not in the catalogue: %v", want)
	}
}

func dexNamed(set dexResultSet) []string {
	var out []string
	for _, c := range set.Columns {
		out = append(out, strings.ToLower(c.Name))
	}
	return out
}

// Every check runs against the server at hand, and the rules and column notes name columns it has.
func dexRunAllChecks(t *testing.T, engine, database string) {
	a, tg := dexLive(t, engine)
	ctx := context.Background()
	ad, err := a.dexOpen(ctx, tg)
	if err != nil {
		t.Fatal(err)
	}
	defer ad.Close()
	s, err := dexCheckAsk(ctx, ad, engine)
	if err != nil {
		t.Fatal(err)
	}
	t.Log(s.Label)
	// The servers run on this machine, so their files are here.
	dexInNodeStub = func(script string, env []string) (string, error) {
		cmd := exec.Command("sh", "-c", script)
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.Output()
		return string(out), err
	}
	t.Cleanup(func() { dexInNodeStub = nil })
	ctx = a.dexCheckOn(ctx, tg)
	for _, c := range dexCheckCatalog() {
		if c.Engine != engine {
			continue
		}
		if c.Galera { // the statement itself can still be run
			s := s
			s.Galera = true
			if r := dexRunCheck(ctx, ad, s, &c, database, ""); r.Result.Error != nil {
				t.Errorf("%s: %v", c.ID, r.Result.Error)
			}
			continue
		}
		r := dexRunCheck(ctx, ad, s, &c, database, "")
		if r.Result.Error != nil {
			t.Errorf("%s: %v\n%s", c.ID, r.Result.Error, r.Statement)
			continue
		}
		if c.ID == "valkey-cluster" && r.Reason == "This server is not part of a Valkey cluster." {
			continue
		}
		if c.Engine == dexValkey && r.Reason == "The server was started without a configuration file." {
			continue
		}
		if r.Reason != "" {
			t.Errorf("%s: %s", c.ID, r.Reason)
			continue
		}
		if !r.Verified {
			t.Errorf("%s ran on %s and does not say so", c.ID, s.Label)
		}
		set := r.Result.Sets[0]
		if len(set.Columns) == 0 {
			continue
		}
		have := " " + strings.Join(dexNamed(set), " ") + " "
		for _, l := range c.Look {
			conds, _ := dexLookParse(l.When)
			for _, cd := range conds {
				if !strings.Contains(have, " "+cd.col+" ") && !strings.Contains(cd.col, "slave") && cd.col != "seconds_behind_master" {
					t.Errorf("%s: a rule reads %s, which is not among%s", c.ID, cd.col, have)
				}
			}
			for _, m := range dexFillRe.FindAllStringSubmatch(l.Note, -1) {
				if n := strings.ToLower(m[1]); n != "seconds_behind_master" && !strings.Contains(have, " "+n+" ") {
					t.Errorf("%s: a note names %s, which is not among%s", c.ID, m[1], have)
				}
			}
		}
		for _, col := range c.Cols {
			if !strings.Contains(have, " "+strings.ToLower(col.Name)+" ") {
				t.Errorf("%s explains %s, which is not among%s", c.ID, col.Name, have)
			}
		}
		if strings.Contains(r.Statement, "{") {
			t.Errorf("%s: a placeholder is left in %s", c.ID, r.Statement)
		}
	}
}

func TestDexChecksLiveMySQL(t *testing.T) { dexRunAllChecks(t, dexMySQL, "") }

func TestDexChecksLivePostgres(t *testing.T) {
	db := dexPGTestDB(t, "checks_run")
	dexPGDo(t, db, "CREATE EXTENSION pg_stat_statements")
	dexRunAllChecks(t, dexPostgres, "checks_run")
}

func TestDexChecksLiveValkey(t *testing.T) {
	a, tg := dexLive(t, dexValkey)
	ctx := context.Background()
	ad, _ := a.dexOpen(ctx, tg)
	c, derr := ad.(*dexValkeyAdapter).conn(ctx, 9)
	if derr != nil {
		t.Fatal(derr)
	}
	defer c.Close()
	for _, k := range []string{"checks:s:1", "checks:s:2"} {
		_, _ = c.do(ctx, "SET", k, "v")
		defer c.do(ctx, "DEL", k)
	}
	_, _ = c.do(ctx, "EXPIRE", "checks:s:2", "100")
	dexRunAllChecks(t, dexValkey, "9")
	set, err := dexValkeyNoExpiry(ctx, ad, "9")
	if err != nil || len(set.Rows) == 0 || dexStr(set.Rows[0][0]) != "checks:*" || dexStr(set.Rows[0][3]) != "1" {
		t.Errorf("%v %+v", err, set.Rows)
	}
}

func dexPGTestDB(t *testing.T, name string) *sql.DB {
	t.Helper()
	dsn := os.Getenv("DEX_TEST_PG")
	if dsn == "" {
		t.Skip("DEX_TEST_PG is not set")
	}
	adm, err := sql.Open("pgx", sprintfDSN(dsn, "postgres"))
	if err != nil {
		t.Fatal(err)
	}
	dexPGDo(t, adm, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
	dexPGDo(t, adm, "CREATE DATABASE "+name)
	db, _ := sql.Open("pgx", sprintfDSN(dsn, name))
	t.Cleanup(func() {
		db.Close()
		_, _ = adm.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)")
		adm.Close()
	})
	return db
}

func dexPGDo(t *testing.T, db *sql.DB, stmts ...string) {
	t.Helper()
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
}

func dexNotesBy(gs []dexNoteGroup) map[string]string {
	m := map[string]string{}
	for _, g := range gs {
		for _, n := range g.Notes {
			m[g.ID] += n.Text + " | " + n.Fix + "\n"
		}
		if g.Skipped != "" {
			m[g.ID] += "skipped: " + g.Skipped
		}
	}
	return m
}

func dexWant(t *testing.T, m map[string]string, id string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(m[id], w) {
			t.Errorf("%s has no %q in:\n%s", id, w, m[id])
		}
	}
}

func TestDexSchemaNotesLiveMySQL(t *testing.T) {
	a, tg := dexLive(t, dexMySQL)
	ctx := context.Background()
	ad, _ := a.dexOpen(ctx, tg)
	defer ad.Close()
	db := ad.(*dexMySQLAdapter).db
	do := func(ss ...string) {
		for _, s := range ss {
			if _, err := db.Exec(s); err != nil {
				t.Fatalf("%s: %v", s, err)
			}
		}
	}
	do("DROP DATABASE IF EXISTS checks_notes", "CREATE DATABASE checks_notes")
	defer db.Exec("DROP DATABASE checks_notes")
	do("CREATE TABLE checks_notes.nopk (a INT, code VARCHAR(10) CHARACTER SET latin1)",
		"CREATE TABLE checks_notes.dup (id TINYINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY, a_b INT, b INT, code VARCHAR(10) CHARACTER SET utf8mb4, KEY k1 (a_b), KEY k2 (a_b, b), KEY k3 (a_b, b), UNIQUE KEY u (a_b))",
		"INSERT INTO checks_notes.dup (id, a_b) VALUES (200, 1)",
		"CREATE TABLE checks_notes.isam (id INT PRIMARY KEY) ENGINE=MyISAM", "ANALYZE TABLE checks_notes.dup")
	s, _ := dexCheckAsk(ctx, ad, dexMySQL)
	m := dexNotesBy(dexSchemaNotes(ctx, ad, s, "checks_notes", "", ""))
	dexWant(t, m, "mysql-no-primary-key", "nopk", "ALTER TABLE `checks_notes`.`nopk` ADD COLUMN")
	dexWant(t, m, "mysql-duplicate-indexes", "k1 (a_b) is the beginning of", "DROP INDEX `k1`")
	if k := m["mysql-duplicate-indexes"]; strings.Contains(k, "DROP INDEX `k2`") == strings.Contains(k, "DROP INDEX `k3`") || strings.Contains(k, "DROP INDEX `u`") {
		t.Errorf("exactly one of two equal indexes can go, and never a unique one: %s", k)
	}
	dexWant(t, m, "mysql-unused-indexes", "k2", "INVISIBLE")
	dexWant(t, m, "mysql-key-headroom", "78", "BIGINT UNSIGNED")
	dexWant(t, m, "mysql-mixed-collations", "nopk.code is latin1")
	dexWant(t, m, "mysql-not-innodb", "MyISAM")
	m = dexNotesBy(dexSchemaNotes(ctx, ad, s, "checks_notes", "", "isam"))
	dexWant(t, m, "mysql-not-innodb", "isam")
	if m["mysql-no-primary-key"] != "" || m["mysql-duplicate-indexes"] != "" {
		t.Errorf("notes of other tables were kept: %v", m)
	}
}

func TestDexSchemaNotesLivePostgres(t *testing.T) {
	db := dexPGTestDB(t, "checks_notes")
	db.SetMaxOpenConns(1)
	dexPGDo(t, db, `CREATE TABLE nopk (a int)`, `CREATE TABLE parent (id int PRIMARY KEY)`,
		`CREATE TABLE child (id smallint GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, "Parent id" int REFERENCES parent, b int)`,
		`CREATE INDEX c1 ON child (b)`, `CREATE INDEX c2 ON child (b, id)`, `CREATE INDEX c3 ON child (b DESC)`, `SELECT setval(pg_get_serial_sequence('child', 'id'), 30000)`,
		`INSERT INTO nopk SELECT generate_series(1, 5000)`, `DELETE FROM nopk WHERE a < 4000`, `SELECT pg_stat_force_next_flush()`)
	a, tg := dexLive(t, dexPostgres)
	ctx := context.Background()
	ad, _ := a.dexOpen(ctx, tg)
	defer ad.Close()
	s, _ := dexCheckAsk(ctx, ad, dexPostgres)
	var m map[string]string
	for i := 0; i < 20; i++ { // the counters arrive a moment later
		m = dexNotesBy(dexSchemaNotes(ctx, ad, s, "checks_notes", "public", ""))
		if m["pg-dead-rows"] != "" {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	dexWant(t, m, "pg-no-primary-key", "public.nopk", `ALTER TABLE "public"."nopk" ADD COLUMN`)
	dexWant(t, m, "pg-fk-without-index", `CREATE INDEX CONCURRENTLY ON "public"."child" ("Parent id");`)
	dexWant(t, m, "pg-duplicate-indexes", `DROP INDEX CONCURRENTLY "public"."c1"`)
	if strings.Contains(m["pg-duplicate-indexes"], `"c3"`) {
		t.Error("an index in the other order is not a duplicate")
	}
	dexWant(t, m, "pg-key-headroom", "child.id (smallint) has used 91.56 %", "TYPE bigint")
	dexWant(t, m, "pg-dead-rows", "public.nopk")
	if strings.Contains(m["pg-no-primary-key"], "parent") {
		t.Error("parent has one")
	}
}

func TestDexCheckNotVerifiedHere(t *testing.T) {
	a, tg := dexLive(t, dexPostgres)
	ctx := context.Background()
	ad, _ := a.dexOpen(ctx, tg)
	defer ad.Close()
	c := dexCheck{ID: "x", Engine: dexPostgres, Stmts: []dexCheckStmt{{Text: "SELECT nope FROM pg_class", Verified: []string{"PostgreSQL 13"}}}}
	s, _ := dexCheckAsk(ctx, ad, dexPostgres)
	r := dexRunCheck(ctx, ad, s, &c, "postgres", "")
	if r.Result.Error == nil || !strings.HasPrefix(r.Reason, "Not verified here") {
		t.Errorf("%+v", r)
	}
	pgss, _ := dexCheckByID("pg-top-statements")
	r = dexRunCheck(ctx, ad, s, &pgss, "template1", "")
	if !strings.Contains(r.Reason, "CREATE EXTENSION") {
		t.Errorf("%+v", r.Reason)
	}
}

// A real wait, seen by the checks that are about waits.
func TestDexChecksLiveLockWaits(t *testing.T) {
	for _, x := range []struct{ engine, table, drop, waits, idle string }{
		{dexMySQL, "checks_wait.t", "DROP DATABASE IF EXISTS checks_wait", "mysql-lock-waits", "mysql-idle-in-transaction"},
		{dexPostgres, "checks_wait", "DROP TABLE IF EXISTS checks_wait", "pg-blocked", "pg-idle-in-transaction"},
	} {
		t.Run(x.engine, func(t *testing.T) {
			a, tg := dexLive(t, x.engine)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			ad, _ := a.dexOpen(ctx, tg)
			defer ad.Close()
			run := func(s *dexSession, sql string) {
				if r := a.dexSessionQuery(ctx, s, dexQueryRequest{SQL: sql}); r.Error != nil {
					t.Errorf("%s: %v", sql, r.Error)
				}
			}
			h, w := dexLiveSession(t, a, tg, ""), dexLiveSession(t, a, tg, "")
			run(h, x.drop)
			if x.engine == dexMySQL {
				run(h, "CREATE DATABASE checks_wait")
			}
			run(h, "CREATE TABLE "+x.table+" (id INT PRIMARY KEY, a INT)")
			run(h, "INSERT INTO "+x.table+" VALUES (1, 1)")
			run(h, "BEGIN")
			run(h, "UPDATE "+x.table+" SET a = 2")
			done := make(chan struct{})
			go func() { defer close(done); run(w, "UPDATE "+x.table+" SET a = 3 WHERE id = 1") }()
			s, _ := dexCheckAsk(ctx, ad, x.engine)
			c, _ := dexCheckByID(x.waits)
			var r dexCheckResult
			for i := 0; i < 50; i++ {
				if r = dexRunCheck(ctx, ad, s, &c, "", ""); r.Result.Error != nil || len(r.Notes) > 0 {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			if r.Result.Error != nil || len(r.Notes) == 0 || !strings.Contains(r.Notes[0].Text, "runs nothing") {
				t.Errorf("%+v", r)
			}
			c, _ = dexCheckByID(x.idle)
			if r = dexRunCheck(ctx, ad, s, &c, "", ""); r.Result.Error != nil || len(r.Result.Sets[0].Rows) == 0 {
				t.Errorf("%+v", r)
			}
			run(h, "ROLLBACK")
			<-done
			run(h, x.drop)
		})
	}
}

// A reply without the fields a check reads is not a row of nothing.
func TestDexCheckMongoSilent(t *testing.T) {
	set := dexResultSet{Documents: []json.RawMessage{[]byte(`{"ok": 1}`)}}
	if _, err := dexCheckMongoSet(set, "", []string{"cache=wiredTiger.cache"}); err != errDexCheckSilent {
		t.Errorf("got %v", err)
	}
	if out, err := dexCheckMongoSet(set, "", []string{"ok=ok", "cache=wiredTiger.cache"}); err != nil || len(out.Rows) != 1 {
		t.Errorf("got %v %v", out.Rows, err)
	}
}
