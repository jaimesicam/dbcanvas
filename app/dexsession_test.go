package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func dexSay(t *testing.T, a *App, s *dexSession, q string) dexResult {
	t.Helper()
	req := dexQueryRequest{SQL: q, Database: s.DB}
	if s.Engine == dexValkey {
		req = dexQueryRequest{Command: q}
	}
	r := a.dexSessionQuery(context.Background(), s, req)
	if r.Error != nil {
		t.Fatalf("%s: %v", q, r.Error.Display)
	}
	return r
}

func TestDexSessNote(t *testing.T) {
	none, open := dexTxState{State: "none"}, dexTxState{State: "open", Statements: 1}
	for _, c := range []struct {
		stmt       string
		tx         dexTxState
		autocommit string
		state      string
		kind, name string
	}{
		{"begin", none, "on", "open", "", ""},
		{"/* x */ start transaction read only", none, "on", "open", "", ""},
		{"commit", open, "on", "none", "", ""},
		{"COMMIT AND CHAIN", open, "on", "open", "", ""},
		{"rollback to savepoint a", open, "on", "open", "", ""},
		{"alter table t add x int", open, "on", "none", "", ""},
		{"create temporary table `tt` (id int)", open, "on", "open", "temp", "tt"},
		{"select 1", none, "off", "open", "", ""},
		{"select 1", none, "on", "none", "", ""},
		{"set session max_execution_time=5", none, "on", "none", "set", "max_execution_time"},
		{"SET @a := 5", none, "on", "none", "var", "@a"},
		{"set global max_connections=5", none, "on", "none", "", ""},
		{"set names utf8mb4", none, "on", "none", "set", "names"},
		{"set autocommit=1", open, "off", "none", "set", "autocommit"},
		{"set autocommit=1", open, "on", "open", "set", "autocommit"},
		{"set password = 'x'", none, "on", "none", "", ""},
		{"set session transaction isolation level read committed", none, "on", "none", "set", "isolation level"},
		{"use shop;", none, "on", "none", "use", "shop"},
	} {
		tx, ch := dexSessNote(dexMySQL, c.stmt, c.tx, c.autocommit, time.Now())
		k, n := "", ""
		if ch != nil {
			k, n = ch.Kind, ch.Name
		}
		if tx.State != c.state || k != c.kind || n != c.name {
			t.Errorf("%q: %s %s %q, want %s %s %q", c.stmt, tx.State, k, n, c.state, c.kind, c.name)
		}
	}
	if _, ch := dexSessNote(dexPostgres, "set work_mem to '64MB'", none, "", time.Now()); ch == nil || ch.Name != "work_mem" {
		t.Errorf("work_mem: %+v", ch)
	}
	if _, ch := dexSessNote(dexPostgres, "set local work_mem = '64MB'", none, "", time.Now()); ch != nil {
		t.Errorf("SET LOCAL is the transaction's: %+v", ch)
	}
}

func TestDexSessVars(t *testing.T) {
	for stmt, want := range map[string]string{
		"SELECT @x := 5": "@x",
		"SELECT @n := @n + 1 AS n, @`my var` := a FROM t": "@n @my var",
		"SELECT ':=', '@y := 1', @@sql_mode":              "",
		"SELECT /* @z := 1 */ 1":                          "",
		"SELECT id, a INTO @i, @a FROM t WHERE id = 1":    "@i @a",
		"SELECT id FROM t LIMIT 1 INTO @i":                "@i",
		"SET @a = 1, @b := 2":                             "@b @a",
		"SET @@session.sort_buffer_size := 4":             "",
		"UPDATE t SET a = (@last := id)":                  "@last",
		"PREPARE p FROM 'SELECT @x := 1'":                 "",
		"CREATE VIEW v AS SELECT 1":                       "",
	} {
		var got []string
		for _, c := range dexSessVars(stmt) {
			got = append(got, c.Name)
			if c.Kind != "var" || (c.Setup == "") != strings.HasPrefix(stmt, "UPDATE") {
				t.Errorf("%q: %+v", stmt, c)
			}
		}
		if g := strings.Join(got, " "); g != want {
			t.Errorf("%q: %q, want %q", stmt, g, want)
		}
	}
	a, tg := dexLive(t, dexMySQL)
	s := dexLiveSession(t, a, tg, "shop")
	dexSay(t, a, s, "SELECT @close1 := 41")
	if in := s.info(); len(in.Changes) != 1 || in.Changes[0].Kind != "var" || in.Changes[0].Name != "@close1" {
		t.Fatalf("%+v", in.Changes)
	}
}

func TestDexSessionLive(t *testing.T) {
	for _, eng := range []string{dexMySQL, dexPostgres} {
		t.Run(eng, func(t *testing.T) {
			a, tg := dexLive(t, eng)
			s := dexLiveSession(t, a, tg, "shop")
			dexSay(t, a, s, "DROP TABLE IF EXISTS dexs; CREATE TABLE dexs (id int primary key, v int)")
			dexSay(t, a, s, "INSERT INTO dexs VALUES (1,1)")
			dexSay(t, a, s, "BEGIN")
			dexSay(t, a, s, "UPDATE dexs SET v=2")
			if in := s.info(); in.Tx.State != "open" || in.Tx.Statements == 0 || in.ServerID == "" {
				t.Fatalf("after UPDATE: %+v", in)
			}
			dexSay(t, a, s, "ROLLBACK")
			if v := dexStr(dexSay(t, a, s, "SELECT v FROM dexs").Sets[0].Rows[0][0]); v != "1" {
				t.Fatalf("rolled back to %s", v)
			}
			dexSay(t, a, s, "CREATE TEMPORARY TABLE tt (id int)")
			dexSay(t, a, s, "INSERT INTO tt VALUES (7)")
			if in := s.info(); in.Tx.State != "none" || len(in.Changes) != 1 || in.Changes[0].Name != "tt" {
				t.Fatalf("temporary table: %+v", in)
			}
			// A time limit ends the statement on the server, and the session lives.
			ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
			q := "SELECT SLEEP(20)"
			if eng == dexPostgres {
				q = "SELECT pg_sleep(20)"
			}
			from := time.Now()
			r := a.dexSessionQuery(ctx, s, dexQueryRequest{SQL: q, Database: "shop"})
			cancel()
			if time.Since(from) > 5*time.Second {
				t.Fatalf("took %v to stop", time.Since(from))
			}
			// MySQL's SLEEP returns 1 when it is killed rather than an error.
			if eng == dexPostgres && (r.Error == nil || r.Error.Code != "DBX_TIMEOUT") {
				t.Fatalf("want a timeout, got %+v", r.Error)
			}
			if n := dexStr(dexSay(t, a, s, "SELECT count(*) FROM tt").Sets[0].Rows[0][0]); n != "1" {
				t.Fatalf("the temporary table did not survive: %s", n)
			}
			dexSay(t, a, s, "DROP TABLE dexs")
		})
	}
}

func TestDexSessionFailedTx(t *testing.T) {
	a, tg := dexLive(t, dexPostgres)
	s := dexLiveSession(t, a, tg, "shop")
	dexSay(t, a, s, "BEGIN")
	r := a.dexSessionQuery(context.Background(), s, dexQueryRequest{SQL: "SELECT nope", Database: "shop"})
	if r.Error == nil || r.Error.Position != 8 || s.info().Tx.State != "failed" {
		t.Fatalf("%+v %+v", r.Error, s.info().Tx)
	}
	if r := a.dexSessionQuery(context.Background(), s, dexQueryRequest{SQL: "SELECT 1", Database: "postgres"}); r.Error == nil || !strings.Contains(r.Error.Message, "session of its own") {
		t.Fatalf("another database: %+v", r.Error)
	}
	s.end("closed by the test")
	if _, err := dexSessionGet(s.ID); err == nil || !strings.Contains(err.Error(), "closed by the test") {
		t.Fatal(err)
	}
}

func TestDexSessionValkey(t *testing.T) {
	a, tg := dexLive(t, dexValkey)
	s := dexLiveSession(t, a, tg, "3")
	dexSay(t, a, s, "MULTI")
	dexSay(t, a, s, "SET dexs 1")
	if in := s.info(); in.Tx.State != "multi" || in.Tx.Statements != 1 || in.ServerID == "" {
		t.Fatalf("%+v", in)
	}
	dexSay(t, a, s, "EXEC")
	if in := s.info(); in.Tx.State != "none" {
		t.Fatalf("%+v", in)
	}
}

func TestDexSessForget(t *testing.T) {
	had := []dexSessChange{{Kind: "temp", Name: "tt"}, {Kind: "set", Name: "work_mem"}, {Kind: "prepare", Name: "p"}}
	for stmt, left := range map[string]int{"drop temporary table if exists `tt`": 2, "DROP TABLE other": 3, "RESET work_mem": 2, "reset all": 2,
		"deallocate p": 2, "DEALLOCATE PREPARE p": 2, "discard all": 0, "DISCARD TEMP": 2, "select 1": 3} {
		if got := dexSessForget(had, stmt); len(got) != left {
			t.Errorf("%q leaves %+v, want %d", stmt, got, left)
		}
	}
}

// What the session bar does: change the isolation level and autocommit, commit, roll back.
func TestDexSessionBarLive(t *testing.T) {
	a, tg := dexLive(t, dexMySQL)
	s := dexLiveSession(t, a, tg, "")
	dexSay(t, a, s, "SET SESSION TRANSACTION ISOLATION LEVEL READ COMMITTED")
	dexSay(t, a, s, "SET SESSION autocommit = 0; SELECT 1")
	in := s.info()
	if in.Isolation != "READ COMMITTED" || in.Autocommit != "off" || in.Tx.State != "open" || len(in.Changes) != 2 {
		t.Fatalf("%+v", in)
	}
	dexSay(t, a, s, "COMMIT")
	if in := s.info(); in.Tx.State != "none" || in.TxEnd != "commit" {
		t.Fatalf("%+v", in)
	}
	dexSay(t, a, s, "SELECT 1")
	dexSay(t, a, s, "SET SESSION autocommit = 1")
	if in := s.info(); in.Tx.State != "none" || in.Autocommit != "on" {
		t.Fatalf("%+v", in)
	}

	a, tg = dexLive(t, dexPostgres)
	s = dexLiveSession(t, a, tg, "shop")
	dexSay(t, a, s, "SET SESSION CHARACTERISTICS AS TRANSACTION ISOLATION LEVEL REPEATABLE READ")
	if in := s.info(); in.Isolation != "REPEATABLE READ" || in.Standing != "" || len(in.Changes) != 1 {
		t.Fatalf("%+v", in)
	}
	dexSay(t, a, s, "BEGIN")
	time.Sleep(20 * time.Millisecond)
	if in := s.info(); in.Tx.State != "open" || in.Tx.AgeMs < 20 {
		t.Fatalf("%+v", in)
	}
	dexSay(t, a, s, "ROLLBACK")
	if in := s.info(); in.TxEnd != "rollback" {
		t.Fatalf("%+v", in)
	}
}
