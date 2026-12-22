package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func dexStageRaw(m map[string]any) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for k, v := range m {
		b, _ := json.Marshal(v)
		out[k] = b
	}
	return out
}

func dexStageSQL(t *testing.T, a *App, s *dexSession, db string, stmts ...string) dexResult {
	t.Helper()
	var r dexResult
	for _, q := range stmts {
		r = a.dexSessionQuery(context.Background(), s, dexQueryRequest{SQL: q, Database: db, Limit: 100})
		if r.Error != nil {
			t.Fatalf("%s: %s", q, r.Error.Display)
		}
	}
	return r
}

// The two live engines with a database of the test's own.
func dexStageLive(t *testing.T, fn func(t *testing.T, a *App, tg dexTarget, db string)) {
	for _, engine := range []string{dexMySQL, dexPostgres} {
		t.Run(engine, func(t *testing.T) {
			a, tg := dexLive(t, engine)
			admin := dexLiveSession(t, a, tg, "")
			const db = "results_go"
			dexStageSQL(t, a, admin, "", "DROP DATABASE IF EXISTS "+db, "CREATE DATABASE "+db)
			t.Cleanup(func() {
				// PostgreSQL keeps a database while a session is in it.
				if engine == dexPostgres {
					dexStageSQL(t, a, admin, "", "DROP DATABASE IF EXISTS "+db+" WITH (FORCE)")
				} else {
					dexStageSQL(t, a, admin, "", "DROP DATABASE IF EXISTS "+db)
				}
			})
			fn(t, a, tg, db)
		})
	}
}

func TestDexStageLive(t *testing.T) {
	dexStageLive(t, func(t *testing.T, a *App, tg dexTarget, db string) {
		ctx := context.Background()
		s := dexLiveSession(t, a, tg, db)
		dexStageSQL(t, a, s, db, "CREATE TABLE t (id bigint PRIMARY KEY, name varchar(20), at timestamp NULL)",
			"INSERT INTO t VALUES (1,'one',NULL),(2,'two',NULL),(9007199254740993,'big',NULL)")
		req := func(ch ...dexStageChange) dexStageRequest {
			return dexStageRequest{SessionID: s.ID, Database: db, Object: "t", Changes: ch}
		}
		up := func(id any, name string) dexStageChange {
			return dexStageChange{Op: "update", Values: dexStageRaw(map[string]any{"name": name}), Identity: dexStageRaw(map[string]any{"id": id})}
		}
		names := func() string {
			r := dexStageSQL(t, a, s, db, "SELECT name FROM t ORDER BY id")
			var out []string
			for _, row := range r.Sets[0].Rows {
				out = append(out, dexStr(row[0]))
			}
			return strings.Join(out, ",")
		}

		p := req(up("1", `O'Neil\`), dexStageChange{Op: "delete", Identity: dexStageRaw(map[string]any{"id": "2"})},
			dexStageChange{Op: "insert", Values: dexStageRaw(map[string]any{"id": "3", "name": nil, "at": "2026-01-02 03:04:05"})})
		p.Preview = true
		r := a.dexStage(ctx, s, p)
		if r.Error != nil || r.Applied || len(r.Statements) != 3 {
			t.Fatalf("preview: %+v", r)
		}
		if names() != "one,two,big" {
			t.Fatal("a preview changed the table")
		}
		p.Preview = false
		if r = a.dexStage(ctx, s, p); r.Error != nil || !r.Applied || r.AffectedRows != 3 || r.Open {
			t.Fatalf("apply: %+v %v", r, r.Error)
		}
		if got := names(); got != `O'Neil\,,big` {
			t.Fatalf("after: %q", got)
		}
		if s.info().Tx.State != "none" {
			t.Fatalf("a transaction was left open: %+v", s.info().Tx)
		}
		// Every digit of a wide key counts, and the statement a preview shows can be run.
		if r = a.dexStage(ctx, s, req(up(map[string]any{"__dbx": "bignum", "text": "9007199254740993"}, "wide"))); r.Error != nil {
			t.Fatal(r.Error)
		}
		// The same value again changes nothing in MySQL and is still the one row.
		if r = a.dexStage(ctx, s, req(up("9007199254740993", "wide"))); r.Error != nil {
			t.Fatalf("an unchanged value: %v", r.Error)
		}
		// One that finds no row takes the others back.
		r = a.dexStage(ctx, s, req(up("1", "lost"), up("77", "nobody")))
		if r.Applied || r.Failed != 2 || r.Error == nil || names() != `O'Neil\,,wide` {
			t.Fatalf("partly applied: %+v %v %s", r, r.Error, names())
		}
		// So does one the server refuses.
		r = a.dexStage(ctx, s, req(up("1", "lost"), dexStageChange{Op: "insert", Values: dexStageRaw(map[string]any{"id": "3"})}))
		if r.Applied || r.Failed != 2 || names() != `O'Neil\,,wide` || s.info().Tx.State != "none" {
			t.Fatalf("a duplicate key: %+v %v", r, r.Error)
		}
		// Inside a transaction the tab has open, nothing is committed, and a refusal keeps it.
		dexStageSQL(t, a, s, db, "BEGIN", "DELETE FROM t WHERE id = 3")
		if r = a.dexStage(ctx, s, req(up("1", "lost"), up("77", "nobody"))); r.Applied || s.info().Tx.State != "open" {
			t.Fatalf("in a transaction: %+v %+v", r, s.info().Tx)
		}
		if r = a.dexStage(ctx, s, req(up("1", "mine"))); !r.Applied || !r.Open || s.info().Tx.State != "open" {
			t.Fatalf("in a transaction: %+v %v", r, r.Error)
		}
		dexStageSQL(t, a, s, db, "ROLLBACK")
		if names() != `O'Neil\,,wide` {
			t.Fatalf("rolled back: %s", names())
		}
		// No key, no edit; and a read-only connection takes none.
		dexStageSQL(t, a, s, db, "CREATE TABLE nokey (a int)")
		q := req(up("1", "x"))
		q.Object = "nokey"
		if r = a.dexStage(ctx, s, q); r.Error == nil || r.Error.Code != "DBX_NO_IDENTITY" {
			t.Fatalf("no key: %+v", r.Error)
		}
		s.Target.Conn.ReadOnly = true
		if r = a.dexStage(ctx, s, req(up("1", "x"))); r.Error == nil || r.Error.Code != "DBX_READONLY" {
			t.Fatalf("read-only: %+v", r.Error)
		}
	})
}

func TestDexStageNoTransactions(t *testing.T) {
	a, tg := dexLive(t, dexMySQL)
	s := dexLiveSession(t, a, tg, "")
	dexStageSQL(t, a, s, "", "DROP DATABASE IF EXISTS results_isam", "CREATE DATABASE results_isam")
	defer dexStageSQL(t, a, s, "", "DROP DATABASE results_isam")
	dexStageSQL(t, a, s, "results_isam", "CREATE TABLE t (id int PRIMARY KEY, n int) ENGINE=MyISAM", "INSERT INTO t VALUES (1,1),(2,2)")
	ch := func(id, n string) dexStageChange {
		return dexStageChange{Op: "update", Values: dexStageRaw(map[string]any{"n": n}), Identity: dexStageRaw(map[string]any{"id": id})}
	}
	req := dexStageRequest{SessionID: s.ID, Database: "results_isam", Object: "t", Changes: []dexStageChange{ch("1", "5"), ch("2", "5")}}
	if r := a.dexStage(context.Background(), s, req); r.Error == nil || r.Error.Code != "DBX_NO_TX" {
		t.Fatalf("two changes: %+v", r)
	}
	req.Changes = req.Changes[:1]
	if r := a.dexStage(context.Background(), s, req); !r.Applied {
		t.Fatalf("one change: %+v", r.Error)
	}
}

func TestDexPageLive(t *testing.T) {
	dexStageLive(t, func(t *testing.T, a *App, tg dexTarget, db string) {
		s := dexLiveSession(t, a, tg, db)
		dexStageSQL(t, a, s, db, "CREATE TEMPORARY TABLE n (i int)", "INSERT INTO n VALUES (1),(2),(3),(4),(5)")
		q := dexQueryRequest{SessionID: s.ID, Database: db, SQL: "SELECT i FROM n ORDER BY i -- all;", Limit: 2, Offset: 2}
		r := a.dexPage(context.Background(), s, q)
		if r.Error != nil || len(r.Sets[0].Rows) != 2 || dexStr(r.Sets[0].Rows[0][0]) != "3" || !r.Sets[0].Truncated {
			t.Fatalf("page 2: %+v %v", r.Sets, r.Error)
		}
		q.Offset = 4
		if r = a.dexPage(context.Background(), s, q); len(r.Sets[0].Rows) != 1 || r.Sets[0].Truncated {
			t.Fatalf("page 3: %+v", r.Sets)
		}
		q.Offset = 50
		if r = a.dexPage(context.Background(), s, q); r.Error != nil || len(r.Sets[0].Rows) != 0 {
			t.Fatalf("past the end: %+v %v", r.Sets, r.Error)
		}
		for _, bad := range []string{"DELETE FROM n", "SELECT 1; SELECT 2", "WITH x AS (DELETE FROM n RETURNING i) SELECT * FROM x"} {
			q.SQL = bad
			if r = a.dexPage(context.Background(), s, q); r.Error == nil || r.Error.Code != "DBX_REREAD" {
				t.Fatalf("%s: %+v", bad, r)
			}
		}
	})
}

func TestDexReferencesLive(t *testing.T) {
	dexStageLive(t, func(t *testing.T, a *App, tg dexTarget, db string) {
		s := dexLiveSession(t, a, tg, db)
		dexStageSQL(t, a, s, db, "CREATE TABLE p (a int, b varchar(10), PRIMARY KEY (a, b))",
			"CREATE TABLE c (id int PRIMARY KEY, x int, y varchar(10), CONSTRAINT c_p FOREIGN KEY (x, y) REFERENCES p (a, b))",
			"INSERT INTO p VALUES (1,'it''s'),(2,'n')", "INSERT INTO c VALUES (1,1,'it''s'),(2,1,'it''s'),(3,2,'n')")
		ad, err := a.dexOpen(context.Background(), tg)
		if err != nil {
			t.Fatal(err)
		}
		defer ad.Close()
		refs, derr := dexReferences(context.Background(), ad, tg.Conn.Engine, db, "", "p")
		if derr != nil || len(refs) != 1 || strings.Join(refs[0].Columns, ",") != "x,y" || strings.Join(refs[0].RefColumns, ",") != "a,b" {
			t.Fatalf("%+v %v", refs, derr)
		}
		dexCountRef(context.Background(), ad, tg.Conn.Engine, db, &refs[0], dexStageRaw(map[string]any{"a": "1", "b": "it's"}))
		if refs[0].Count == nil || *refs[0].Count != 2 {
			t.Fatalf("count: %+v", refs[0])
		}
	})
}

func TestDexExportLive(t *testing.T) {
	dexStageLive(t, func(t *testing.T, a *App, tg dexTarget, db string) {
		s := dexLiveSession(t, a, tg, db)
		mk := map[string]string{
			dexMySQL:    "CREATE TABLE t (id int PRIMARY KEY, s text, b varbinary(8), d datetime(3), f float, n decimal(6,2), j json, w bigint unsigned)",
			dexPostgres: "CREATE TABLE t (id int PRIMARY KEY, s text, b bytea, d timestamp(3), f float4, n decimal(6,2), j jsonb, w numeric(20))",
		}[tg.Conn.Engine]
		bin := map[string]string{dexMySQL: "0x00FF", dexPostgres: `'\x00ff'`}[tg.Conn.Engine]
		dexStageSQL(t, a, s, db, mk, "INSERT INTO t VALUES (1,'a,\"b\"',"+bin+",'2026-01-02 03:04:05.120',0.1,3.50,'{\"k\": 1}',18446744073709551615),(2,'',NULL,NULL,NULL,NULL,NULL,NULL),(3,'it''s',"+bin+",NULL,1,0,NULL,1)")
		get := func(format, stmt string) (string, *dexExport) {
			t.Helper()
			x, err := dexExportPrepare(tg, dexExportRequest{dexQueryRequest: dexQueryRequest{SessionID: s.ID, Database: db, SQL: stmt}, Format: format, Table: "t2"})
			if err != nil {
				t.Fatal(err)
			}
			var b strings.Builder
			if err := a.dexExportRun(context.Background(), x, &b); err != nil {
				t.Fatalf("%s: %v", format, err)
			}
			return b.String(), x
		}
		csv, x := get("csv", "SELECT id, s, b, d, f, n, w FROM t ORDER BY id")
		hx := map[string]string{dexMySQL: "0x00FF", dexPostgres: `\x00ff`}[tg.Conn.Engine]
		frac := map[string]string{dexMySQL: ".120", dexPostgres: ".12"}[tg.Conn.Engine]
		want := "id,s,b,d,f,n,w\n1,\"a,\"\"b\"\"\"," + hx + ",2026-01-02 03:04:05" + frac + ",0.1,3.50,18446744073709551615\n2,\"\",,,,,\n3,it's," + hx + ",,1,0.00,1\n"
		if csv != want || x.rows.Load() != 3 {
			t.Fatalf("csv:\n%s\nwant:\n%s", csv, want)
		}
		js, _ := get("json", "SELECT id, id, f, w, b FROM t ORDER BY id")
		var docs []map[string]any
		if err := json.Unmarshal([]byte(js), &docs); err != nil || len(docs) != 3 || docs[0]["id_2"] != 1.0 || docs[0]["f"] != 0.1 || docs[0]["w"] != "18446744073709551615" || docs[1]["b"] != nil {
			t.Fatalf("json: %v\n%s", err, js)
		}
		if js, _ = get("json", "SELECT id FROM t WHERE id > 100"); json.Unmarshal([]byte(js), &docs) != nil || len(docs) != 0 {
			t.Fatalf("no rows: %q", js)
		}
		// The INSERTs, run, give the same table back.
		ins, _ := get("sql", "SELECT * FROM t")
		dexStageSQL(t, a, s, db, strings.Replace(mk, "TABLE t", "TABLE t2", 1), ins)
		if again, _ := get("csv", "SELECT * FROM t2 ORDER BY id"); again != func() string { c, _ := get("csv", "SELECT * FROM t ORDER BY id"); return c }() {
			t.Fatalf("the INSERTs do not give the rows back:\n%s\n%s", ins, again)
		}
	})
}

// A large export goes out as it is read, and stopping it leaves the session as it was.
func TestDexExportStopsLive(t *testing.T) {
	dexStageLive(t, func(t *testing.T, a *App, tg dexTarget, db string) {
		s := dexLiveSession(t, a, tg, db)
		big := map[string]string{
			dexMySQL:    "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 900) SELECT a.i, REPEAT('x', 200) FROM n a, n b, n c",
			dexPostgres: "SELECT generate_series(1, 700000000), repeat('x', 200)",
		}[tg.Conn.Engine]
		x, err := dexExportPrepare(tg, dexExportRequest{dexQueryRequest: dexQueryRequest{SessionID: s.ID, Database: db, SQL: big}, Format: "csv"})
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			x.cancel = cancel
			if a.dexExportRun(ctx, x, &dexExportWriter{w: w, n: &x.bytes, head: func() {}}) != nil {
				panic(http.ErrAbortHandler)
			}
		}))
		defer srv.Close()
		res, err := http.Get(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		rd := bufio.NewReader(res.Body)
		for i := 0; i < 1000; i++ {
			if _, err := rd.ReadString('\n'); err != nil {
				t.Fatal(err)
			}
		}
		start := time.Now()
		res.Body.Close()
		for s.info().Running && time.Since(start) < 20*time.Second {
			time.Sleep(50 * time.Millisecond)
		}
		if in := s.info(); in.Running || in.Closed != "" {
			t.Fatalf("after %s: %+v", time.Since(start), in)
		}
		dexStageSQL(t, a, s, db, "SELECT 1")
	})
}

func TestDexExportPrepare(t *testing.T) {
	tg := dexTarget{Conn: dexConnection{Engine: dexMySQL, Transport: "network"}}
	for name, q := range map[string]dexExportRequest{
		"a write":      {dexQueryRequest: dexQueryRequest{SQL: "DELETE FROM t"}, Format: "csv"},
		"two":          {dexQueryRequest: dexQueryRequest{SQL: "SELECT 1; SELECT 2"}, Format: "csv"},
		"the format":   {dexQueryRequest: dexQueryRequest{SQL: "SELECT 1"}, Format: "xlsx"},
		"no table":     {dexQueryRequest: dexQueryRequest{SQL: "SELECT 1"}, Format: "sql"},
		"an empty one": {Format: "csv"},
	} {
		if _, err := dexExportPrepare(tg, q); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	tg.Conn.Transport = "exec"
	if _, err := dexExportPrepare(tg, dexExportRequest{dexQueryRequest: dexQueryRequest{SQL: "SELECT 1"}, Format: "csv"}); err == nil {
		t.Error("a connection that cannot be held was accepted")
	}
}

func TestDexShExport(t *testing.T) {
	for text, want := range map[string]string{
		`db.o.find({a: 1}).limit(3)`:            "find",
		`db.o.aggregate([{$match: {}}])`:        "aggregate",
		`db.o.aggregate([{$out: "x"}])`:         "",
		`db.o.deleteMany({})`:                   "",
		`db.o.find({}); db.o.find({})`:          "",
		`db.o.find({}).explain("queryPlanner")`: "",
		`db.o.countDocuments({})`:               "",
	} {
		cmd, _, err := dexShExport(text)
		got := ""
		if err == nil {
			got = cmd[0].Key
		}
		if got != want {
			t.Errorf("%s: %q (%v), want %q", text, got, err, want)
		}
	}
}
