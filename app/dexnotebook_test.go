package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestDexMaskText(t *testing.T) {
	for _, c := range []struct{ engine, in, want string }{
		{dexMySQL, `CREATE USER 'a'@'%' IDENTIFIED BY 'S3cr''et'`, `CREATE USER 'a'@'%' IDENTIFIED BY '********'`},
		{dexMySQL, "ALTER USER a IDENTIFIED WITH `mysql_native_password` AS '*2470C0C06DEE42FD1618BB99005ADCA2EC9D1E19' RETAIN CURRENT PASSWORD", "ALTER USER a IDENTIFIED WITH `mysql_native_password` AS '********' RETAIN CURRENT PASSWORD"},
		{dexMySQL, `ALTER USER a IDENTIFIED BY 'new' REPLACE 'old'`, `ALTER USER a IDENTIFIED BY '********'`},
		{dexMySQL, `SET PASSWORD FOR 'u'@'h' = PASSWORD('x1')`, `SET PASSWORD FOR 'u'@'h' = PASSWORD('********'`},
		{dexMySQL, `CHANGE REPLICATION SOURCE TO SOURCE_HOST='ps-1', SOURCE_PASSWORD='p w', SOURCE_PORT=3306`, `CHANGE REPLICATION SOURCE TO SOURCE_HOST='ps-1', SOURCE_PASSWORD='********', SOURCE_PORT=3306`},
		{dexPostgres, `CREATE ROLE a LOGIN PASSWORD 'x' VALID UNTIL 'infinity'`, `CREATE ROLE a LOGIN PASSWORD '********' VALID UNTIL 'infinity'`},
		{dexPostgres, `CREATE SUBSCRIPTION s CONNECTION 'host=pg-1 password=abc user=u' PUBLICATION p`, `CREATE SUBSCRIPTION s CONNECTION 'host=pg-1 password=******** user=u' PUBLICATION p`},
		{dexMongoDB, `db.createUser({"user":"a","pwd":"x"})`, `db.createUser({"user":"a","pwd":"********"})`},
		{dexValkey, `AUTH default s3cret`, `AUTH default ********`},
		{dexValkey, `AUTH s3cret`, `AUTH ********`},
		{dexValkey, `CONFIG SET requirepass s3cret`, `CONFIG SET requirepass ********`},
		{dexValkey, `ACL SETUSER bob on >pw ~* +@all`, `ACL SETUSER bob on >******** ~* +@all`},
		{dexMySQL, `mysql://root:pw@db/x`, `mysql://root:********@db/x`},
		// Nothing to hide here.
		{dexMySQL, `SELECT 'password', 'x' FROM t WHERE c IN ('password','b') AND d = 'z'`, ``},
		{dexMySQL, `SELECT user, password_expired FROM mysql.user WHERE password_lifetime = 5`, ``},
		{dexPostgres, `SELECT * FROM t WHERE password = $1`, ``},
		{dexMySQL, `SET GLOBAL validate_password.length = 8`, ``},
		{dexValkey, `SET user:1 auth`, ``},
	} {
		if c.want == "" {
			c.want = c.in
		}
		got := dexMaskText(c.engine, c.in)
		if !strings.HasPrefix(got, c.want) {
			t.Errorf("%s\n got %s\nwant %s", c.in, got, c.want)
		}
		if again := dexMaskText(c.engine, got); again != got {
			t.Errorf("masking twice changed %s to %s", got, again)
		}
	}
	set := dexResultSet{Columns: []dexColumn{{Name: "user"}, {Name: "authentication_string"}}, Rows: [][]any{{"root", "x"}, {"a", nil}}}
	dexMaskSet(dexMySQL, &set)
	if set.Rows[0][1] != dexMask || set.Rows[1][1] != nil || set.Rows[0][0] != "root" {
		t.Errorf("%v", set.Rows)
	}
}

func TestDexDigest(t *testing.T) {
	for _, group := range [][]string{
		{dexMySQL, "SELECT * FROM t WHERE id = 5", "select *\nfrom `t` where id=17 -- x", "/* y */ SELECT * FROM t WHERE id = 'a;b';"},
		{dexMySQL, "select a from t1 where b in (1,2,3)", "select a from t1 where b in (4)"},
		{dexMySQL, "insert into t values (1,'a'),(2,'b')", "insert into t values (3,'it''s')"},
		{dexPostgres, `select "A" from t limit 10`, `select "A" from t limit 500`},
		{dexMongoDB, `db.o.find({"status":"a","n":5}, {})`, `db.o.find({"status": "bb", "n": 7}, {})`},
		{dexValkey, "GET user:1", "get user:22"},
	} {
		for _, s := range group[2:] {
			if a, b := dexDigest(group[0], group[1]), dexDigest(group[0], s); a != b {
				t.Errorf("%q and %q differ:\n%s\n%s", group[1], s, a, b)
			}
		}
	}
	for _, pair := range [][2]string{
		{"select a from t1", "select a from t2"},
		{"select a from t limit 1", "select a from t"},
	} {
		if dexDigest(dexMySQL, pair[0]) == dexDigest(dexMySQL, pair[1]) {
			t.Errorf("%v are one statement", pair)
		}
	}
	if a, b := dexDigest(dexMongoDB, `db.o.find({"status":"a"}, {})`), dexDigest(dexMongoDB, `db.o.find({"n":"a"}, {})`); a == b {
		t.Errorf("another field is another statement: %s", a)
	}
}

func TestDexHistorySearchGroupPin(t *testing.T) {
	s := newTestApp(t).store
	add := func(stmt string, ms float64, ok bool) int64 {
		id, err := s.DexAddHistory(dexHistoryEntry{ConnectionID: "1~n~a", Connection: "lab · ps_1", Engine: dexMySQL, Statement: stmt, DurationMs: ms, Success: ok, Error: map[bool]string{false: "ERROR 1205"}[ok]})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first := add("select * from t where id = 1", 840, true)
	add("select * from t where id = 2", 2, true)
	add("select * from t where id = 3", 0.4, true)
	add("update t set a = 1", 50000, false)
	add("create user u identified by 'hunter2'", 3, true)

	groups := dexGroupHistory(dexMust(s.DexHistory(100)))
	if len(groups) != 3 {
		t.Fatalf("%d groups", len(groups))
	}
	g := groups[2]
	if g.Count != 3 || g.MedianMs != 2 || g.MinMs != 0.4 || len(g.Trend) != 3 || g.Trend[0].Ms != 840 {
		t.Errorf("%+v", g)
	}
	if groups[1].Failed != 1 || groups[1].MedianMs != 0 {
		t.Errorf("a failed run has no time to compare: %+v", groups[1])
	}
	if e := groups[0].Last; !e.Masked || strings.Contains(e.Statement, "hunter2") {
		t.Errorf("kept with its password: %+v", e)
	}
	for _, c := range []struct {
		f dexHistoryFilter
		n int
	}{
		{dexHistoryFilter{Text: "FROM id"}, 3}, {dexHistoryFilter{Text: "ps_1 1205"}, 1}, {dexHistoryFilter{Text: "psx1"}, 0},
		{dexHistoryFilter{Failed: true}, 1}, {dexHistoryFilter{SlowMs: 100}, 2}, {dexHistoryFilter{Engine: dexPostgres}, 0},
		{dexHistoryFilter{Digest: g.Digest}, 3},
	} {
		if got := dexMust(s.DexHistorySearch(c.f)); len(got) != c.n {
			t.Errorf("%+v: %d entries, want %d", c.f, len(got), c.n)
		}
	}
	if err := s.DexPinHistory(first, true); err != nil {
		t.Fatal(err)
	}
	s.DexClearHistory()
	if left := dexMust(s.DexHistory(10)); len(left) != 1 || left[0].ID != first || !left[0].Pinned {
		t.Errorf("a pinned entry stays: %+v", left)
	}
}

func dexMust[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// A table made before the history was grouped gets its new columns, and its rows read as new ones.
func TestDexHistoryOldTable(t *testing.T) {
	s := newTestApp(t).store
	for _, q := range []string{`CREATE TABLE dex_history (id INTEGER PRIMARY KEY AUTOINCREMENT, at TEXT NOT NULL, connection_id TEXT NOT NULL,
	  connection TEXT NOT NULL, engine TEXT NOT NULL, database TEXT, schema_name TEXT, statement TEXT NOT NULL,
	  duration_ms REAL NOT NULL DEFAULT 0, row_count INTEGER NOT NULL DEFAULT 0, affected_rows INTEGER NOT NULL DEFAULT 0,
	  success INTEGER NOT NULL DEFAULT 1, error TEXT)`,
		`INSERT INTO dex_history (at, connection_id, connection, engine, statement) VALUES ('2026-01-01T00:00:00Z','1~n~a','lab','mysql','select 5')`} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s.DexAddHistory(dexHistoryEntry{Engine: dexMySQL, Statement: "select 6", Success: true})
	if g := dexGroupHistory(dexMust(s.DexHistory(10))); len(g) != 1 || g[0].Count != 2 {
		t.Errorf("%+v", g)
	}
}

func dexNbCall(t *testing.T, a *App, method, path string, body, out any) int {
	t.Helper()
	mux := http.NewServeMux()
	for _, rt := range dexNotebookRoutes() {
		mux.Handle(rt.Pattern(), rt.Handler(a))
	}
	j, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, strings.NewReader(string(j)))
	r = withPrincipal(r, principal{User: User{ID: 1, Username: "owner"}})
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if s, ok := out.(*string); ok {
		*s = w.Body.String()
	} else if out != nil && w.Code < 300 {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
	}
	return w.Code
}

func TestDexNotebookFile(t *testing.T) {
	a := dexNbApp(t)
	var nb dexNotebook
	const api = "/api/dbexplorer/notebooks"
	stmt := `CREATE USER u IDENTIFIED BY 'hunter2'`
	if c := dexNbCall(t, a, "POST", api+"/latest/cells", dexNbCell{Kind: "query", Engine: dexMySQL, Text: stmt}, &nb); c != 200 {
		t.Fatal(c)
	}
	id := nb.ID
	raw := string(dexMust(os.ReadFile(dexNbPath(id))))
	if strings.Contains(raw, "hunter2") || !strings.Contains(raw, dexMask) {
		t.Errorf("the file: %s", raw)
	}
	dexNbCall(t, a, "GET", api+"/"+id, nil, &nb)
	if nb.Cells[0].Text != stmt || nb.Cells[0].Masked {
		t.Errorf("the statement does not come back as typed: %+v", nb.Cells[0])
	}
	// The next save keeps it, and a save of an older copy is refused.
	old := nb
	nb.Title = "Users"
	if c := dexNbCall(t, a, "PUT", api+"/"+id, nb, &nb); c != 200 || nb.Cells[0].Text != stmt || nb.Rev != old.Rev+1 {
		t.Errorf("%d %+v", c, nb)
	}
	if c := dexNbCall(t, a, "PUT", api+"/"+id, old, nil); c != 409 {
		t.Errorf("an older copy was saved: %d", c)
	}
	// Edited by hand, the file wins.
	os.WriteFile(dexNbPath(id), []byte(strings.Replace(string(dexMust(os.ReadFile(dexNbPath(id)))), "USER u", "USER v", 1)), 0o600)
	dexNbCall(t, a, "GET", api+"/"+id, nil, &nb)
	if !nb.Cells[0].Masked || !strings.Contains(nb.Cells[0].Text, "USER v") {
		t.Errorf("%+v", nb.Cells[0])
	}
	var list []dexNbEntry
	if dexNbCall(t, a, "GET", api, nil, &list); len(list) != 1 || list[0].Title != "Users" {
		t.Errorf("%+v", list)
	}
	for _, bad := range []string{"..%2f..%2fetc", "nope"} {
		if c := dexNbCall(t, a, "GET", api+"/"+bad, nil, nil); c != 404 {
			t.Errorf("%s: %d", bad, c)
		}
	}
	if c := dexNbCall(t, a, "DELETE", api+"/"+id, nil, nil); c != 200 || len(dexNbList()) != 0 {
		t.Errorf("not deleted: %d", c)
	}
	if v, _ := a.store.DexState(dexNbState(id)); v != "" {
		t.Error("its statements are still kept")
	}
}

func dexNbApp(t *testing.T) *App {
	t.Helper()
	was := dexNotebookDir
	dexNotebookDir = t.TempDir()
	t.Cleanup(func() { dexNotebookDir = was })
	a := newTestApp(t)
	if _, err := a.store.CreateUser("owner"); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestDexNotebookExport(t *testing.T) {
	a := dexNbApp(t)
	y := 3.0
	nb := dexNotebook{Title: "Lock <wait>", Cells: []dexNbCell{
		{ID: "n1", Kind: "note", Text: "# Why\n\nA **slow** `UPDATE` <script>alert(1)</script>\n\n- one\n- two"},
		{ID: "q1", Kind: "query", Engine: dexMySQL, ConnectionID: "1~n~a", Connection: "lab · ps-1", Text: "CHANGE REPLICATION SOURCE TO SOURCE_HOST='db.customer.corp', SOURCE_PASSWORD='hunter2'",
			Result: &dexNbResult{At: "2026-01-01T00:00:00Z", Connection: "lab · ps-1", Product: "Percona Server", Version: "8.4.3", DurationMs: 12.5, Sets: []dexResultSet{
				{Kind: "rows", RowCount: 1, Columns: []dexColumn{{Name: "a|b"}, {Name: "host"}}, Rows: [][]any{{nil, "10.20.30.40 and 10.20.30.40, 127.0.0.1"}}}}}},
		{ID: "c1", Kind: "chart", Chart: &dexNbChart{From: "q1", Points: []dexNbPoint{{X: "<x>", Y: &y}}}},
		{ID: "r1", Kind: "run", Ref: "7", Run: &dexNbRun{Outcome: "done", Cards: []dexNbRunCard{{Label: "A", Completed: 9, SQL: "select 1"}}}},
	}}
	var md, page string
	if c := dexNbCall(t, a, "POST", "/api/dbexplorer/notebooks/export", dexNbExport{Notebook: nb, Format: "md"}, &md); c != 200 {
		t.Fatalf("%d %s", c, md)
	}
	for _, want := range []string{"# Lock <wait>", "ps-1 | Percona Server 8.4.3", "SOURCE_HOST='host-1'", `a\|b`, "| NULL | address-1 and address-1, 127.0.0.1 |", "### 2. Statement", "The result of 2."} {
		if !strings.Contains(md, want) {
			t.Errorf("no %q in\n%s", want, md)
		}
	}
	for _, bad := range []string{"hunter2", "customer", "10.20.30.40", "12.5"} {
		if strings.Contains(md, bad) {
			t.Errorf("%q left the lab", bad)
		}
	}
	dexNbCall(t, a, "POST", "/api/dbexplorer/notebooks/export", dexNbExport{Notebook: nb, Format: "html", Timings: true}, &page)
	for _, want := range []string{"<strong>slow</strong>", "&lt;script&gt;", "<svg", "12.5 ms", "<li>two</li>", "&lt;x&gt;"} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q in\n%s", want, page)
		}
	}
	for _, bad := range []string{"<script", "hunter2", "src=", "<link"} {
		if strings.Contains(page, bad) {
			t.Errorf("%q in the page", bad)
		}
	}
}

func TestDexNotebookMap(t *testing.T) {
	cells := []dexNbCell{
		{Kind: "query", ConnectionID: "1~n~a", Connection: "one · pxc-1", Engine: dexMySQL},
		{Kind: "query", ConnectionID: "1~n~b", Connection: "one · pxc-2", Engine: dexMySQL},
		{Kind: "query", ConnectionID: "1~n~v", Connection: "one · vk-1", Engine: dexValkey},
	}
	m := dexNbMap(cells, []dexConnection{
		{ID: "2~hap~h~write", Engine: dexMySQL, Label: "haproxy", Preferred: true},
		{ID: "2~n~x", Engine: dexMySQL, Label: "pxc-2"},
		{ID: "2~n~y", Engine: dexMySQL, Label: "other"},
	})
	if m["1~n~b"] == nil || m["1~n~b"].ID != "2~n~x" || m["1~n~a"] == nil || m["1~n~v"] != nil {
		t.Errorf("%+v", m)
	}
	if same := dexNbMap(cells[:1], []dexConnection{{ID: "2~n~z", Engine: dexMySQL, Label: "pxc-1"}, {ID: "2~n~a", Engine: dexMySQL}}); same["1~n~a"].ID != "2~n~a" {
		t.Errorf("a copy of the stack keeps the node's id: %+v", same)
	}
}

func TestDexKeptTabs(t *testing.T) {
	a := dexNbApp(t)
	const api = "/api/dbexplorer/tabs"
	type m = map[string]any
	put := func(active string, closed []string, tabs ...m) (revs map[string]int, copies map[string]string) {
		t.Helper()
		var out struct {
			Revs   map[string]int
			Copies map[string]string
		}
		if c := dexNbCall(t, a, "PUT", api, m{"active": active, "tabs": tabs, "closed": closed}, &out); c != 200 {
			t.Fatal(c)
		}
		return out.Revs, out.Copies
	}
	put("b", nil, m{"id": "a", "title": "x"}, m{"id": "b", "title": "ps-1", "connectionId": "1~n~a", "sql": "select 'hunter2'", "pinned": "select 9",
		"paramTypes": m{"n": "text"}, "armed": true, "result": m{"sets": []any{}}, "session": m{"id": "s"}})
	var out string
	dexNbCall(t, a, "GET", api, nil, &out)
	if !strings.Contains(out, "hunter2") || !strings.Contains(out, "select 9") || !strings.Contains(out, "paramTypes") || !strings.Contains(out, `"active":1`) ||
		strings.Contains(out, "armed") || strings.Contains(out, "session") || strings.Contains(out, "result") {
		t.Errorf("%s", out)
	}
	var stored string
	a.store.db.QueryRow("SELECT data FROM dex_state WHERE key = 'tabs'").Scan(&stored)
	if stored == "" || strings.Contains(stored, "hunter2") {
		t.Errorf("not sealed: %q", stored)
	}

	// Two windows hold a and b at rev 1. Each sends only what it changed.
	if r, c := put("a", nil, m{"id": "a", "rev": 1, "title": "x", "sql": "one"}); r["a"] != 2 || len(c) != 0 {
		t.Errorf("%v %v", r, c)
	}
	_, c := put("a", []string{"b"}, m{"id": "a", "rev": 1, "title": "x", "sql": "two"}, m{"id": "new", "title": "y"})
	var kept dexKeptTabs
	dexNbCall(t, a, "GET", api, nil, &kept)
	texts := map[string]string{}
	for _, k := range kept.Tabs {
		texts[k.ID] = k.SQL
	}
	if len(kept.Tabs) != 3 || texts["a"] != "one" || c["a"] == "" || texts[c["a"]] != "two" || kept.Tabs[kept.Active].ID != c["a"] {
		t.Errorf("both texts are kept, and the closed tab is not: %+v %v", kept, c)
	}
	// The same change from both is one tab.
	if _, c := put("", nil, m{"id": "a", "rev": 1, "title": "x", "sql": "one"}); len(c) != 0 {
		t.Error(c)
	}
	// Tabs kept before they had ids are read, and keep the id they get.
	a.store.DexSetState("tabs", `{"active":0,"tabs":[{"title":"old","sql":"select 1"}]}`)
	var x, y dexKeptTabs
	dexNbCall(t, a, "GET", api, nil, &x)
	dexNbCall(t, a, "GET", api, nil, &y)
	if len(x.Tabs) != 1 || x.Tabs[0].ID == "" || x.Tabs[0].ID != y.Tabs[0].ID {
		t.Errorf("%+v %+v", x, y)
	}
}

func TestDexSavedFolders(t *testing.T) {
	a := dexNbApp(t)
	s := a.store
	q := dexMust(s.DexSaveQuery(dexSavedQuery{Name: "Late orders", Engine: dexMySQL, Statement: "select :n", Folder: "Shop/Orders", Description: "Which wait", Params: json.RawMessage(`{"n":5}`)}))
	q.Name = "Later orders"
	if _, err := s.DexSaveQuery(q); err != nil {
		t.Fatal(err)
	}
	list := dexMust(s.DexSavedQueries())
	if len(list) != 1 || list[0].Name != "Later orders" || list[0].Folder != "Shop/Orders" || string(list[0].Params) != `{"n":5}` || list[0].CreatedAt != q.CreatedAt {
		t.Errorf("%+v", list)
	}
	q.ID = 99
	if _, err := s.DexSaveQuery(q); err == nil {
		t.Error("changed one that is not there")
	}
	// Shell text becomes the command a check holds.
	for in, want := range map[string]string{
		`db.runCommand({serverStatus: 1})`:          `{"serverStatus":1}`,
		`db.orders.find({status: "paid"}).limit(5)`: `"filter":{"status":"paid"}`,
		`db.getSiblingDB("admin").serverStatus()`:   `"serverStatus"`,
	} {
		got, db, err := dexNbCheckText(in)
		if err != nil || !strings.Contains(got, want) || dexCheckReads(dexMongoDB, got) != nil {
			t.Errorf("%s: %s %s %v", in, got, db, err)
		}
	}
	if _, _, err := dexNbCheckText("db.a.find(); db.b.find()"); err == nil {
		t.Error("two statements are not a check")
	}
}

func TestDexNotebookParams(t *testing.T) {
	for _, c := range []struct {
		engine, sql string
		params      map[string]any
		types       map[string]string
		want        string
		missing     string
	}{
		{dexMySQL, "SELECT :a, ':b', `:c`, \":d\", 1 -- :e\n, :f # :g\n/* :h */", map[string]any{"a": 1.0, "f": "x'y\\"}, nil, "SELECT 1, ':b', `:c`, \":d\", 1 -- :e\n, 'x''y\\\\' # :g\n/* :h */", ""},
		{dexPostgres, "SELECT now()::text, a[1:n], E'\\':x', $$ :y $$, :z, @v := 1", map[string]any{"z": "a\\b"}, nil, "SELECT now()::text, a[1:n], E'\\':x', $$ :y $$, 'a\\b', @v := 1", ""},
		{dexMySQL, "WHERE id IN (:ids) AND k = :k AND b = :b AND n = :n", map[string]any{"ids": "1, 'a', b", "k": "007", "b": true}, map[string]string{"ids": "list", "n": "null"},
			"WHERE id IN (1, 'a', 'b') AND k = '007' AND b = TRUE AND n = NULL", ""},
		{dexPostgres, "SELECT 5 -:n, :gone", map[string]any{"n": -3}, nil, "SELECT 5 - -3, :gone", "gone"},
		{dexValkey, "SET a :b", nil, nil, "SET a :b", "b"},
	} {
		got, missing := dexNbFill(&dexNbCell{Engine: c.engine, Text: c.sql, Params: c.params, ParamTypes: c.types})
		if got != c.want || strings.Join(missing, ",") != c.missing {
			t.Errorf("%s\n got %s %v\nwant %s", c.sql, got, missing, c.want)
		}
	}
}

// What a cell holds beside its text is masked in the file, and comes back on this machine.
func TestDexNotebookCellSecrets(t *testing.T) {
	a := dexNbApp(t)
	nb := dexNotebook{Title: "s", Cells: []dexNbCell{
		{ID: "q", Kind: dexCellQuery, Engine: dexMySQL, Text: "SELECT :password", Params: map[string]any{"password": "hunter2", "n": 1.0}},
		{ID: "r", Kind: dexCellRun, Spec: &qrScenario{Name: "x", Cards: []qrCardSpec{{ID: "a", SQL: "CREATE USER u IDENTIFIED BY 'hunter2'"}}}},
		{ID: "k", Kind: dexCellKept, Engine: dexMySQL, Locks: []dexNbLock{{Statement: "SET PASSWORD = 'hunter2'", dexWaitView: dexWaitView{ServerID: "5", Holder: &dexWaitHolder{ID: "6", Statement: "ALTER USER u IDENTIFIED BY 'hunter2'"}}}}},
	}}
	if err := a.dexNbCreate(&nb); err != nil {
		t.Fatal(err)
	}
	if raw := string(dexMust(os.ReadFile(dexNbPath(nb.ID)))); strings.Contains(raw, "hunter2") {
		t.Errorf("in the file: %s", raw)
	}
	back := dexMust(a.dexNbLoad(nb.ID))
	if back.Cells[0].Params["password"] != "hunter2" || back.Cells[0].Masked || !strings.Contains(back.Cells[1].Spec.Cards[0].SQL, "hunter2") || back.Cells[1].Masked {
		t.Errorf("%+v", back.Cells)
	}
	if l := back.Cells[2].Locks[0]; l.Holder.ID != "6" || strings.Contains(l.Statement+l.Holder.Statement, "hunter2") {
		t.Errorf("%+v", l)
	}
	a.store.DexSetState(dexNbState(nb.ID), "") // another machine
	if back = dexMust(a.dexNbLoad(nb.ID)); !back.Cells[0].Masked || !back.Cells[1].Masked {
		t.Errorf("%+v", back.Cells)
	}
}

func TestDexNotebookVertical(t *testing.T) {
	cols := []dexColumn{{Name: "id"}, {Name: "a_longer_name"}}
	rows := [][]any{{1.0, "x"}, {nil, "two\nlines"}}
	if got := dexNbVertical(dexMySQL, cols, rows[:1]); got != "*************************** 1. row ***************************\n           id: 1\na_longer_name: x\n" {
		t.Errorf("%q", got)
	}
	// As psql 16 prints it: SELECT … \\gx
	if got := dexNbVertical(dexPostgres, cols, rows); got != "-[ RECORD 1 ]-+------\nid            | 1\na_longer_name | x\n-[ RECORD 2 ]-+------\nid            |\na_longer_name | two  +\n              | lines\n" {
		t.Errorf("\n%s", got)
	}
	if got := dexNbVertical(dexPostgres, []dexColumn{{Name: "id"}}, [][]any{{1.0}}); got != "-[ RECORD 1 ]\nid | 1\n" {
		t.Errorf("%q", got)
	}
}

func TestDexNotebookSettings(t *testing.T) {
	set := func(stmt string, cols []string, rows ...[]any) dexResultSet {
		s := dexResultSet{Statement: stmt, Rows: rows}
		for _, c := range cols {
			s.Columns = append(s.Columns, dexColumn{Name: c})
		}
		return s
	}
	for _, c := range []struct {
		engine, text string
		sets         []dexResultSet
		want         string
	}{
		{dexMySQL, "SET GLOBAL max_connections = 5, innodb_io_capacity = 100", nil, "max_connections (global)=5 changed; innodb_io_capacity (global)=100 changed"},
		{dexMySQL, "SET @x = 1; SET NAMES utf8mb4; SET @@session.sql_mode = CONCAT(@@sql_mode, ',ANSI')", nil, "sql_mode=CONCAT(@@sql_mode, ',ANSI') changed"},
		{dexMySQL, "SHOW GLOBAL VARIABLES LIKE 'max%'", []dexResultSet{set("SHOW GLOBAL VARIABLES LIKE 'max%'", []string{"Variable_name", "Value"}, []any{"max_a", "1"}, []any{"max_b", "2"})}, "max_a=1 read; max_b=2 read"},
		{dexPostgres, "ALTER SYSTEM SET work_mem = '8MB'; SHOW work_mem", []dexResultSet{set("ALTER SYSTEM SET work_mem = '8MB'", nil), set("SHOW work_mem", []string{"work_mem"}, []any{"4MB"})}, "work_mem='8MB' changed; work_mem=4MB read"},
		{dexPostgres, "SET search_path TO a, b", nil, "search_path=a, b changed"},
		{dexPostgres, "SELECT name, setting FROM pg_settings", []dexResultSet{set("SELECT name, setting FROM pg_settings", []string{"name", "setting"}, []any{"fsync", "on"})}, "fsync=on read"},
		{dexValkey, "CONFIG SET maxmemory 100mb", nil, "maxmemory=100mb changed"},
		{dexMongoDB, "db.adminCommand({setParameter: 1, ttlMonitorSleepSecs: 5})", nil, "ttlMonitorSleepSecs=5 changed"},
		{dexMySQL, "UPDATE t SET a = 1", nil, ""},
	} {
		var got []string
		for _, s := range dexNbSettingsOf(&dexNbCell{Kind: dexCellQuery, Engine: c.engine, Text: c.text, Result: &dexNbResult{Sets: c.sets}}) {
			got = append(got, s.name+"="+s.value+" "+s.did)
		}
		if strings.Join(got, "; ") != c.want {
			t.Errorf("%s: %q, want %q", c.text, strings.Join(got, "; "), c.want)
		}
	}
}

// Locks, marks, pictures and plans kept from other pages are in the write-up.
func TestDexNotebookExportKept(t *testing.T) {
	x := dexNbExport{Notebook: dexNotebook{Title: "k", Cells: []dexNbCell{
		{ID: "1", Kind: dexCellKept, From: "Across members", Result: &dexNbResult{Marks: [][2]int{{0, 1}}, Sets: []dexResultSet{{Columns: []dexColumn{{Name: "Setting"}, {Name: "a"}, {Name: "b"}}, Rows: [][]any{{"x", "1", "2"}}}}}},
		{ID: "2", Kind: dexCellKept, From: "Activity", Engine: dexMySQL, Locks: []dexNbLock{{Statement: "UPDATE t", dexWaitView: dexWaitView{ServerID: "5",
			Thing: &dexWaitThing{Text: "a row in a.t", Index: "PRIMARY"}, Holder: &dexWaitHolder{ID: "6", User: "app", Idle: true, Statement: "DELETE FROM t"}}}}},
		{ID: "3", Kind: dexCellKept, From: "Schema", Lang: "mermaid", Text: "erDiagram", Picture: `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`},
		{ID: "4", Kind: dexCellKept, From: "Explain", Plans: []dexNbPlan{{"Without the index", "Seq Scan"}, {"With it", "Index Scan"}}},
	}}}
	md, page := x.markdown(), x.html()
	for _, w := range []string{"| x | **1** | 2 |", "| 5 | UPDATE t | a row in a.t, index PRIMARY | 6 app | Runs nothing. Its last statement: DELETE FROM t |", "```mermaid\nerDiagram", "With it:\n\n```text\nIndex Scan"} {
		if !strings.Contains(md, w) {
			t.Errorf("no %q in\n%s", w, md)
		}
	}
	if !strings.Contains(page, `<td class="m">1</td>`) || !strings.Contains(page, "data:image/svg+xml;base64,") || strings.Contains(page, "<script") {
		t.Error(page)
	}
}

func TestDexNotebookRunWaits(t *testing.T) {
	v := &qrRunView{Cards: []qrCardView{{ID: "h", Label: "holder", StackID: 1, NodeID: "p", ServerIDs: []int64{10}}, {ID: "w", Label: "waiter", StackID: 1, NodeID: "p", ServerIDs: []int64{11, 12}},
		{ID: "m", Label: "ddl", StackID: 1, NodeID: "y", ServerIDs: []int64{10}}, {ID: "o", StackID: 2, NodeID: "z"},
		{ID: "many", StackID: 3, NodeID: "q", ServerIDs: []int64{20, 21}}, {ID: "quiet", StackID: 3, NodeID: "q", ServerIDs: []int64{22}}},
		Evidence: &qrEvidenceView{Servers: []qrEvServerView{
			{Key: "1/p", Lane: []qrLaneSecond{{}}, Snapshots: []*qrEvSnapshot{{Sections: []qrEvSection{
				{Name: "Sessions", Columns: []string{"pid", "wait_event_type", "wait_event", "blocked_by"}, Rows: [][]string{{"11", "Lock", "transactionid", "{10}"}, {"12", "Lock", "tuple", "{11,10}"}, {"10", "Timeout", "PgSleep", "{}"}}},
			}}}},
			{Key: "1/y", Lane: []qrLaneSecond{{}}, Snapshots: []*qrEvSnapshot{{Sections: []qrEvSection{
				{Name: "sys.schema_table_lock_waits", Columns: []string{"object_schema", "object_name", "waiting_pid", "blocking_pid"}, Rows: [][]string{{"a", "t", "10", "99"}}},
			}}}},
			{Key: "3/q", Lane: []qrLaneSecond{{Values: map[string]float64{"lock_waits": 3}}}, Snapshots: []*qrEvSnapshot{{Sections: []qrEvSection{
				{Name: "sys.innodb_lock_waits", Columns: []string{"waiting_pid", "locked_table", "locked_index", "blocking_pid"}},
				{Name: "Row lock waits", Columns: []string{"REQUESTING_ID", "BLOCKING_ID"}, Rows: [][]string{{"21", "20"}}},
				{Name: "Row locks", Columns: []string{"PROCESSLIST_ID", "OBJECT_SCHEMA", "OBJECT_NAME", "INDEX_NAME", "LOCK_STATUS"}, Rows: [][]string{{"20", "a", "t", "PRIMARY", "GRANTED"}, {"21", "a", "t", "PRIMARY", "WAITING"}}},
			}}}},
		}}}
	got := dexNbRunWaits(v)
	want := map[string]string{"h": "No lock wait was seen", "w": "A row another transaction changed, held by holder; A row others already wait for, held by another of its own sessions",
		"m": "The metadata lock on a.t, held by a session outside the run", "many": "A row lock on a.t, index PRIMARY, held by another of its own sessions",
		"quiet": "No lock wait was seen"}
	if len(got) != len(want) {
		t.Errorf("%v", got)
	}
	for k, x := range want {
		if got[k] != x {
			t.Errorf("%s: %q, want %q", k, got[k], x)
		}
	}
	// Counted by the server, and gone before anybody looked.
	v.Evidence.Servers = v.Evidence.Servers[2:]
	v.Evidence.Servers[0].Snapshots = nil
	if got = dexNbRunWaits(v); got["many"] != "Lock waits were seen on the server, but not whose" {
		t.Errorf("%v", got)
	}
	// A scenario for one engine is not started on another, and one with faults not at all.
	for name, want := range map[string]string{"hot-row-mysql": "written for mysql", "frozen-server": "by hand", "no-such": "no Query Runner scenario"} {
		if _, err := dexNbScenario(&dexNbCell{Kind: dexCellRun, Scenario: name, ConnectionID: "1~n~p", Engine: dexPostgres}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Every check a notebook that ships names is in the catalogue, for its engine.
func TestDexNotebookBuiltins(t *testing.T) {
	list := dexNbBuiltins()
	if len(list) != 4 {
		t.Fatal(len(list))
	}
	for _, nb := range list {
		if nb.Title == "" || nb.Cells[0].Text == "" || len(nb.Cells) < 10 {
			t.Errorf("%+v", nb)
		}
		for _, c := range nb.Cells[1:] {
			if k, ok := dexCheckByID(c.Ref); !ok || k.Engine != c.Engine || c.Title == "" {
				t.Errorf("%s: %s is not a check of %s", nb.Title, c.Ref, c.Engine)
			}
		}
	}
}

// dexAPI answers the calls of a notebook run from the real handlers, for one connection.
type dexAPI struct {
	t     *testing.T
	a     *App
	tg    dexTarget
	calls []string
	ses   *dexSession
}

func (d *dexAPI) do(method, path string, body, out any) error {
	d.calls = append(d.calls, method+" "+path)
	var v any
	switch {
	case path == "/api/dbexplorer/sessions":
		d.ses = dexLiveSession(d.t, d.a, d.tg, body.(map[string]any)["database"].(string))
		v = map[string]any{"session": d.ses.info()}
	case path == "/api/dbexplorer/query":
		var req dexQueryRequest
		j, _ := json.Marshal(body)
		if err := json.Unmarshal(j, &req); err != nil {
			return err
		}
		if req.SessionID != d.ses.ID {
			d.t.Errorf("a cell ran outside the notebook's session")
		}
		res := d.a.dexSessionQuery(context.Background(), d.ses, req)
		d.a.dexRecordHistory(d.tg, req, res, req.SQL)
		in := d.ses.info()
		res.Session = &in
		v = res
	case method == "DELETE":
		return nil
	}
	j, _ := json.Marshal(v)
	return json.Unmarshal(j, out)
}

func TestDexNotebookRunLive(t *testing.T) {
	for _, engine := range []string{dexMySQL, dexPostgres} {
		t.Run(engine, func(t *testing.T) {
			a, tg := dexLive(t, engine)
			api := &dexAPI{t: t, a: a, tg: tg}
			cell := func(id, s string) dexNbCell {
				return dexNbCell{ID: id, Kind: "query", Engine: engine, ConnectionID: tg.Conn.ID, Text: s, Database: map[string]string{dexPostgres: "postgres", dexMySQL: "mysql"}[engine]}
			}
			nb := dexNotebook{Cells: []dexNbCell{
				cell("1", "CREATE TEMPORARY TABLE notebook_t (id int, name varchar(20))"),
				cell("2", "INSERT INTO notebook_t VALUES (1, 'a'), (2, NULL)"),
				{ID: "n", Kind: "note", Text: "between"},
				cell("3", "SELECT id, name FROM notebook_t ORDER BY id DESC"),
				cell("4", "SELECT nope FROM notebook_t"),
				cell("5", "SELECT 1"),
			}}
			var said []string
			ok := dexNbRunCLI(api, &nb, map[string]*dexConnection{tg.Conn.ID: &tg.Conn}, func(s string) { said = append(said, s) })
			if ok || len(said) != 4 {
				t.Fatalf("%v %v", ok, said)
			}
			// The temporary table was there for the later cells: they shared one session.
			r := nb.Cells[3].Result
			if r == nil || len(r.Sets) != 1 || len(r.Sets[0].Rows) != 2 || r.Sets[0].Rows[0][1] != nil || r.Server == "" {
				t.Fatalf("%+v", r)
			}
			if nb.Cells[4].Result == nil || nb.Cells[4].Result.Error == nil || nb.Cells[5].Result != nil {
				t.Error("it stops at the cell that failed")
			}
			if api.calls[len(api.calls)-1] != "DELETE /api/dbexplorer/sessions/"+api.ses.ID {
				t.Errorf("the session is not closed: %v", api.calls)
			}
			h := dexMust(a.store.DexHistory(10))
			if len(h) != 4 || h[0].Success || len(h[1].FirstRow) != 2 || *h[1].FirstRow[0].Value != "2" || h[1].FirstRow[1].Value != nil {
				t.Errorf("history: %+v", h)
			}
		})
	}
}

// What a server says about its accounts is not kept with their hashes.
func TestDexMaskLive(t *testing.T) {
	for engine, q := range map[string]string{
		dexMySQL:    "CREATE USER notebook_u IDENTIFIED WITH mysql_native_password BY 'hunter2'; SHOW CREATE USER notebook_u; SELECT user, authentication_string FROM mysql.user WHERE user = 'notebook_u'; DROP USER notebook_u",
		dexPostgres: "CREATE ROLE notebook_u PASSWORD 'hunter2'; SELECT rolname, rolpassword AS h, rolpassword FROM pg_authid WHERE rolname = 'notebook_u'; DROP ROLE notebook_u",
	} {
		t.Run(engine, func(t *testing.T) {
			a, tg := dexLive(t, engine)
			res := dexSay(t, a, dexLiveSession(t, a, tg, ""), q)
			nb := dexNotebook{Cells: []dexNbCell{{ID: "1", Kind: "query", Engine: engine, Text: q, Result: &dexNbResult{Sets: res.Sets}}}}
			j, _ := json.Marshal(nb)
			if !strings.Contains(string(j), "$A$") && !strings.Contains(string(j), "SCRAM-SHA-256$") && !strings.Contains(string(j), "*") {
				t.Skipf("the server showed no hash")
			}
			json.Unmarshal(j, &nb) // as the page sends it
			if _, err := dexNbTidy(&nb); err != nil {
				t.Fatal(err)
			}
			j, _ = json.Marshal(nb)
			for _, bad := range []string{"hunter2", "SCRAM-SHA-256$", "*58815970BE77B3720276F63DB198B1FA42E5CC02"} {
				if strings.Contains(string(j), bad) {
					t.Errorf("%s is kept: %s", bad, j)
				}
			}
		})
	}
}

func TestCLIPickConnAndTables(t *testing.T) {
	conns := []dexConnection{{ID: "1~hap~h~write", NodeID: "h", Label: "haproxy (write)"}, {ID: "1~n~a", NodeID: "a", Label: "pxc-1"}}
	if c, err := cliPickConn(conns, "PXC-1"); err != nil || c.ID != "1~n~a" {
		t.Error(c, err)
	}
	if c, _ := cliPickConn(conns, "h"); c.ID != "1~hap~h~write" {
		t.Error(c)
	}
	if _, err := cliPickConn(conns, "x"); err == nil || !strings.Contains(err.Error(), "haproxy (write), pxc-1") {
		t.Error(err)
	}
	var b strings.Builder
	body := `{"cluster":{"members":[{"label":"a","role":"primary"},{"label":"b"}]},"rows":[{"name":"x","cells":["1",null],"differs":true,"expected":"its own"},{"name":"same","cells":["1","1"]}]}`
	if err := cliMembersTable(&b, true, []byte(body), false); err != nil || b.String() != "| NAME | a (primary) | b | NOTE |\n| --- | --- | --- | --- |\n| x | 1 | - | its own |\n" {
		t.Errorf("%v %q", err, b.String())
	}
}

// A guest who is not shown secrets reads the notebook without them, and a save of theirs keeps what
// the host typed. Asking whether it changed does not send it.
func TestDexNotebookShared(t *testing.T) {
	a := dexNbApp(t)
	u, _ := a.store.CreateUser("host")
	call := func(guest bool, method, path string, body any, v any) int {
		t.Helper()
		j, _ := json.Marshal(body)
		p := principal{User: u}
		if guest {
			p.Guest = &guestPrincipal{Name: "g", HideSecrets: true, Driving: true}
		}
		r := withPrincipal(httptest.NewRequest(method, path, strings.NewReader(string(j))), p)
		r.SetPathValue("nb", strings.TrimPrefix(strings.Split(r.URL.Path, "?")[0], "/api/dbexplorer/notebooks/"))
		w := httptest.NewRecorder()
		if method == "PUT" {
			a.handleDexNotebookSave(w, r)
		} else {
			a.handleDexNotebook(w, r)
		}
		if err := json.Unmarshal(w.Body.Bytes(), v); err != nil {
			t.Fatalf("%v: %s", err, w.Body)
		}
		return w.Code
	}
	nb := dexNotebook{Title: "s", Cells: []dexNbCell{
		{ID: "a", Kind: dexCellQuery, Engine: dexMySQL, Text: "CREATE USER u IDENTIFIED BY 'hunter2'", Params: map[string]any{"password": "hunter3"}},
		{ID: "b", Kind: dexCellNote, Text: "one"},
	}}
	if err := a.dexNbCreate(&nb); err != nil {
		t.Fatal(err)
	}
	path := "/api/dbexplorer/notebooks/" + nb.ID
	var same map[string]any
	call(false, "GET", path+"?since=1", nil, &same)
	if same["same"] != true || same["cells"] != nil {
		t.Errorf("%v", same)
	}
	var seen dexNotebook
	call(true, "GET", path, nil, &seen)
	if s := fmt.Sprint(seen); strings.Contains(s, "hunter") || !seen.Cells[0].Masked {
		t.Errorf("a guest sees %s", s)
	}
	seen.Cells[0].Params["password"] = secretMask // as the session's own masking sends it
	seen.Cells[1].Text = "two"
	if code := call(true, "PUT", path, seen, &seen); code != 200 || strings.Contains(fmt.Sprint(seen), "hunter") {
		t.Errorf("%d %v", code, seen)
	}
	var back dexNotebook
	call(false, "GET", path+"?since=1", nil, &back)
	if back.Rev != 2 || back.Cells[1].Text != "two" || !strings.Contains(back.Cells[0].Text, "hunter2") || back.Cells[0].Params["password"] != "hunter3" {
		t.Errorf("%+v", back)
	}
	var e map[string]any
	if code := call(false, "PUT", path, nb, &e); code != 409 {
		t.Errorf("an old revision was saved: %d", code)
	}
}
