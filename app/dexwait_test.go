package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
)

func TestDexMySQLSections(t *testing.T) {
	got := dexMySQLSections()
	for _, k := range []string{"sessions", "sessions_is", "waits", "waits_is", "mdl", "history", "stages"} {
		q := got[k]
		if !strings.HasPrefix(q, "SELECT JSON_OBJECT(") || strings.Contains(q, "JSON_ARRAYAGG") || strings.Count(q, "(") != strings.Count(q, ")") {
			t.Errorf("%s: %s", k, q)
		}
	}
}

func TestDexMaskStmt(t *testing.T) {
	for in, want := range map[string]string{
		"CREATE USER a IDENTIFIED BY 'secret'":                             "CREATE USER a IDENTIFIED BY '********'",
		"ALTER USER a IDENTIFIED WITH mysql_native_password BY 'se''cret'": "ALTER USER a IDENTIFIED WITH mysql_native_password BY '********'",
		"SET PASSWORD FOR a = 'x'":                                         "SET PASSWORD FOR a = '********'",
		"CREATE ROLE r LOGIN PASSWORD 'x'":                                 "CREATE ROLE r LOGIN PASSWORD '********'",
		"CHANGE REPLICATION SOURCE TO SOURCE_PASSWORD='x', SOURCE_PORT=1":  "CHANGE REPLICATION SOURCE TO SOURCE_PASSWORD='********', SOURCE_PORT=1",
		"CREATE SUBSCRIPTION s CONNECTION 'host=a password=x dbname=b'":    "CREATE SUBSCRIPTION s CONNECTION 'host=a password=******** dbname=b'",
		"select 'mongodb://u:p@h/'":                                        "select 'mongodb://u:********@h/'",
		"SELECT REPLACE('a', 'b', 'c') FROM t":                             "SELECT REPLACE('a', 'b', 'c') FROM t",
	} {
		if got := dexMaskText("", in); got != want {
			t.Errorf("%s\n got %s", in, got)
		}
	}
}

func TestDexWatchSummary(t *testing.T) {
	at := time.Now()
	w := &dexWatch{since: at}
	wait := func(data string, server int64) *dexWaitView {
		return &dexWaitView{Kind: "row", Thing: &dexWaitThing{Text: "a row in t", Data: data}, serverWaitMs: server}
	}
	w.add(&dexWaitView{Kind: "run"}, at.Add(time.Second))
	w.add(wait("1", 0), at.Add(2*time.Second))
	w.add(wait("1", 0), at.Add(4*time.Second))
	w.add(wait("2", 500), at.Add(5*time.Second))
	w.add(&dexWaitView{Kind: "run"}, at.Add(6*time.Second))
	s := w.summary(at.Add(10 * time.Second))
	// 2 to 5 on the first row, 4.5 (the server's word) to 6 on the second.
	if s.LockMs != 4500 || s.TotalMs != 10000 || s.Last.Thing.Data != "2" {
		t.Errorf("%+v", s)
	}
	if (&dexWatch{since: at}).summary(at) != nil {
		t.Error("a run that never waited has a summary")
	}
}

// MariaDB with performance_schema off: INNODB_LOCK_WAITS names the row, nothing names what the
// holder ran.
func TestDexWaitFromMariaDB(t *testing.T) {
	s := parseMySQLActivity(`{"k":"sessions_is","v":[{"id":5,"user":"app","cmd":"Query","state":"Updating","time":6,"info":"update t set a=1 /* dbcanvas-dex-abc */"},{"id":7,"user":"app","cmd":"Sleep","time":40,"trxAge":41}]}
{"k":"waits_is","v":[{"waiter":5,"blocker":7,"kind":"record","mode":"X","object":"` + "`d`.`t`" + `","index":"PRIMARY","data":"1","wait":6}]}`)
	s.Notes = nil
	dexSnapshotTidy(s)
	x := dexFindMine(s, "abc", "")
	if x == nil || x.ID != "5" || strings.Contains(x.Statement, "dbcanvas") {
		t.Fatalf("%+v", x)
	}
	v := dexWaitFrom(s, x)
	if v.Kind != "row" || v.Thing.Text != "a row in d.t" || v.Thing.Data != "1" || v.Holder.ID != "7" || !v.Holder.Idle || v.serverWaitMs != 6000 {
		t.Errorf("%+v %+v %+v", v, v.Thing, v.Holder)
	}
}

func TestDexMongoWaitFrom(t *testing.T) {
	ops := []bson.M{
		{"opid": int32(9), "op": "update", "ns": "d.c", "active": true, "client": "a:1", "writeConflicts": int64(12), "command": bson.M{"update": "c"}},
		{"desc": "conn3", "client": "b:2", "transaction": bson.M{"timeOpenMicros": int64(5e6)}, "lsid": bson.M{"id": map[string]any{"Subtype": 4, "Data": []byte{1, 2}}}},
	}
	v := dexMongoWaitFrom(ops[0], ops)
	if v.Kind != "row" || len(v.Maybe) != 1 || v.Maybe[0].ID != "lsid:0102" {
		b, _ := json.Marshal(v)
		t.Errorf("%s", b)
	}
	if !dexMongoOpID.MatchString("shard01:-55") || dexMongoOpID.MatchString("1; drop") {
		t.Error("operation ids")
	}
}

func dexWaitDB(t *testing.T, a *App, tg dexTarget) *dexSession {
	t.Helper()
	db := ""
	if tg.Conn.Engine == dexPostgres {
		db = "postgres"
	}
	s := dexLiveSession(t, a, tg, db)
	if tg.Conn.Engine == dexMySQL {
		dexSay(t, a, s, "CREATE DATABASE IF NOT EXISTS waits")
	}
	drop := "DROP TABLE IF EXISTS waits_child, waits_t"
	if tg.Conn.Engine == dexMySQL {
		drop = "DROP DATABASE IF EXISTS waits"
	}
	t.Cleanup(func() {
		c := dexLiveSession(t, a, tg, db)
		a.dexSessionQuery(context.Background(), c, dexQueryRequest{SQL: drop, Database: db})
	})
	name := "waits_t"
	if tg.Conn.Engine == dexMySQL {
		name = "waits.waits_t"
	}
	dexSay(t, a, s, "DROP TABLE IF EXISTS "+strings.Replace(name, "_t", "_child", 1)+", "+name)
	dexSay(t, a, s, "CREATE TABLE "+name+" (id int primary key, a int, b int, unique (a, b))")
	dexSay(t, a, s, "INSERT INTO "+name+" VALUES (1,1,1),(2,2,2)")
	return s
}

// dexWaitUntil polls a session's latest reading until it is a wait.
func dexWaitUntil(t *testing.T, s *dexSession, ok func(*dexWaitView) bool) *dexWaitView {
	t.Helper()
	var last *dexWaitView
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		s.mu.Lock()
		last = nil
		if s.watch != nil && !s.watch.ended {
			last = s.watch.view
			if s.watch.err != "" {
				t.Log(s.watch.err)
			}
		}
		if last != nil && ok(last) {
			s.mu.Unlock()
			return last
		}
		s.mu.Unlock()
	}
	b, _ := json.Marshal(last)
	t.Fatalf("no such reading; the last was %s", b)
	return nil
}

func TestDexWaitRow(t *testing.T) {
	for _, engine := range []string{dexMySQL, dexPostgres} {
		t.Run(engine, func(t *testing.T) {
			a, tg := dexLive(t, engine)
			holder := dexWaitDB(t, a, tg)
			table := map[string]string{dexMySQL: "waits.waits_t", dexPostgres: "waits_t"}[engine]
			mine := dexLiveSession(t, a, tg, holder.DB)
			dexSay(t, a, mine, map[string]string{dexMySQL: "SET innodb_lock_wait_timeout = 3", dexPostgres: "SET lock_timeout = '3s'"}[engine])
			dexSay(t, a, holder, "BEGIN")
			dexSay(t, a, holder, "UPDATE "+table+" SET b = 9 WHERE id = 1")
			got := make(chan dexResult, 1)
			q := dexQueryRequest{SQL: "UPDATE " + table + " SET b = 8 WHERE id = 1", Database: mine.DB}
			go func() { got <- a.dexSessionQuery(context.Background(), mine, q) }()
			v := dexWaitUntil(t, mine, func(v *dexWaitView) bool { return v.waiting() })
			b, _ := json.Marshal(v)
			if v.Kind != "row" || v.Holder == nil || v.Holder.ID != holder.serverID || !v.Holder.Idle || !strings.HasPrefix(v.Holder.Statement, "UPDATE "+table+" SET b = 9") ||
				v.Holder.Owner == nil || v.Holder.Owner.Session != holder.ID || !strings.Contains(v.Thing.Text, "waits_t") || v.Thing.Data == "" ||
				v.Timeout == nil || v.Timeout.Seconds != 3 || v.Timeout.LeftMs > 3000 {
				t.Errorf("%s", b)
			}
			res := <-got
			sum, _ := res.Extra["wait"].(*dexWaitSummary)
			if res.Error == nil || dexErrorKind(*res.Error) != "wait" || sum == nil || sum.LockMs < 2000 || sum.LockMs > sum.TotalMs {
				t.Fatalf("%+v %+v", res.Error, sum)
			}
			h, err := a.dexErrorHelp(context.Background(), dexErrorRequest{SessionID: mine.ID, Error: *res.Error})
			if err != nil || h.Wait == nil || h.Wait.Last.Holder.ID != holder.serverID {
				t.Errorf("%v %+v", err, h)
			}

			// Ending the holder lets the next one through, and is refused where nothing may be written.
			mine.Target.Conn.ReadOnly = true
			if _, err := a.dexKillRun(context.Background(), dexKillRequest{SessionID: mine.ID, ID: holder.serverID, Mode: "session"}); err == nil || !strings.Contains(err.Error(), "read-only") {
				t.Errorf("read-only: %v", err)
			}
			mine.Target.Conn.ReadOnly = false
			go func() { got <- a.dexSessionQuery(context.Background(), mine, q) }()
			dexWaitUntil(t, mine, func(v *dexWaitView) bool { return v.waiting() })
			if _, err := a.dexKillRun(context.Background(), dexKillRequest{SessionID: mine.ID, ID: holder.serverID, Mode: "session", Server: "elsewhere:1"}); err == nil {
				t.Error("ended on a server the list did not come from")
			}
			if _, err := a.dexKillRun(context.Background(), dexKillRequest{SessionID: mine.ID, ID: holder.serverID, Mode: "session", Server: mine.server}); err != nil {
				t.Fatal(err)
			}
			if res := <-got; res.Error != nil || res.Extra["wait"] == nil {
				t.Errorf("after the kill: %+v %v", res.Error, res.Extra)
			}
		})
	}
}

func TestDexWaitTable(t *testing.T) {
	for _, engine := range []string{dexMySQL, dexPostgres} {
		t.Run(engine, func(t *testing.T) {
			a, tg := dexLive(t, engine)
			holder := dexWaitDB(t, a, tg)
			table := map[string]string{dexMySQL: "waits.waits_t", dexPostgres: "waits_t"}[engine]
			mine := dexLiveSession(t, a, tg, holder.DB)
			dexSay(t, a, holder, "BEGIN")
			dexSay(t, a, holder, "SELECT * FROM "+table)
			ctx, cancel := context.WithCancel(context.Background())
			got := make(chan dexResult, 1)
			go func() {
				got <- a.dexSessionQuery(ctx, mine, dexQueryRequest{SQL: "ALTER TABLE " + table + " ADD c int", Database: mine.DB})
			}()
			v := dexWaitUntil(t, mine, func(v *dexWaitView) bool { return v.waiting() })
			if want := map[string]string{dexMySQL: "metadata", dexPostgres: "table"}[engine]; v.Kind != want || v.Holder == nil || v.Holder.ID != holder.serverID || !strings.Contains(v.Thing.Text, "waits_t") {
				b, _ := json.Marshal(v)
				t.Errorf("%s", b)
			}
			// Activity sees the same, and knows both tabs.
			act, err := dexActivity(context.Background(), mine.side, tg, "")
			if err != nil {
				t.Fatal(err)
			}
			own := map[string]string{}
			for _, x := range act.Sessions {
				if x.Owner != nil {
					own[x.ID] = x.Owner.Session
				}
				if (x.ID == holder.serverID || x.ID == mine.serverID) && strings.Contains(x.Statement, "dbcanvas") {
					t.Errorf("a tag is shown: %s", x.Statement)
				}
			}
			if own[holder.serverID] != holder.ID || own[mine.serverID] != mine.ID || len(act.Waits) == 0 || len(act.Held) == 0 {
				t.Errorf("%v %+v %+v", own, act.Waits, act.Held)
			}
			cancel()
			from := time.Now()
			if res := <-got; res.Error == nil || res.Error.Code != "DBX_CANCELED" || time.Since(from) > 5*time.Second {
				t.Errorf("%+v", res.Error)
			}
			dexSay(t, a, holder, "ROLLBACK")
		})
	}
}

func TestDexWaitNamedLockAndSleep(t *testing.T) {
	a, tg := dexLive(t, dexMySQL)
	holder, mine := dexLiveSession(t, a, tg, ""), dexLiveSession(t, a, tg, "")
	dexSay(t, a, holder, "SELECT GET_LOCK('waits_l', 1)")
	done := make(chan dexResult, 1)
	go func() {
		done <- a.dexSessionQuery(context.Background(), mine, dexQueryRequest{SQL: "SELECT GET_LOCK('waits_l', 3)"})
	}()
	v := dexWaitUntil(t, mine, func(v *dexWaitView) bool { return v.waiting() })
	if v.Kind != "lock" || v.Holder == nil || v.Holder.ID != holder.serverID || v.Thing.Data != "waits_l" || v.Timeout != nil && v.Timeout.Name == "lock_wait_timeout" {
		b, _ := json.Marshal(v)
		t.Errorf("%s", b)
	}
	<-done
	go func() {
		done <- a.dexSessionQuery(context.Background(), mine, dexQueryRequest{SQL: "SELECT SLEEP(2)"})
	}()
	dexWaitUntil(t, mine, func(v *dexWaitView) bool { return strings.HasPrefix(v.Sentence, "Sleeping") })
	if r := <-done; r.Extra["wait"] != nil {
		t.Errorf("sleeping is not a lock wait: %+v", r.Extra["wait"])
	}
}

func TestDexWaitValkey(t *testing.T) {
	a, tg := dexLive(t, dexValkey)
	mine, other := dexLiveSession(t, a, tg, "0"), dexLiveSession(t, a, tg, "0")
	done := make(chan dexResult, 1)
	go func() {
		done <- a.dexSessionQuery(context.Background(), mine, dexQueryRequest{Command: "BLPOP waits:q 10"})
	}()
	v := dexWaitUntil(t, mine, func(v *dexWaitView) bool { return v.Kind == "key" })
	if v.Thing.Text != "waits:q" {
		t.Errorf("%+v", v.Thing)
	}
	act, err := dexActivity(context.Background(), other.ad, tg, "")
	if err != nil || len(act.Waits) == 0 {
		t.Errorf("%v %+v", err, act)
	}
	dexSay(t, a, other, "RPUSH waits:q x")
	if r := <-done; r.Error != nil {
		t.Error(r.Error)
	}
}

func dexFail(t *testing.T, a *App, s *dexSession, q string) (dexError, *dexErrorHelp) {
	t.Helper()
	req := dexQueryRequest{SQL: q, Database: s.DB}
	if s.Engine == dexMySQL {
		req.Database = "waits"
	}
	r := a.dexSessionQuery(context.Background(), s, req)
	if r.Error == nil {
		t.Fatalf("%s did not fail", q)
	}
	h, err := a.dexErrorHelp(context.Background(), dexErrorRequest{SessionID: s.ID, Database: req.Database, Statement: q, Error: *r.Error})
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return *r.Error, h
}

func TestDexErrorHelpRows(t *testing.T) {
	for _, engine := range []string{dexMySQL, dexPostgres} {
		t.Run(engine, func(t *testing.T) {
			a, tg := dexLive(t, engine)
			s := dexWaitDB(t, a, tg)
			db := map[string]string{dexMySQL: "waits.", dexPostgres: ""}[engine]
			dexSay(t, a, s, "CREATE TABLE "+db+"waits_child (id int primary key, pid int, CONSTRAINT waits_fk FOREIGN KEY (pid) REFERENCES "+db+"waits_t (id))")
			dexSay(t, a, s, "INSERT INTO "+db+"waits_child VALUES (1, 2)")
			if e, h := dexFail(t, a, s, "INSERT INTO waits_t VALUES (1, 5, 5)"); h.Rows == nil || dexStr(h.Rows.Rows[0][0]) != "1" {
				t.Errorf("duplicate key: %+v %+v", e, h)
			}
			if e, h := dexFail(t, a, s, "INSERT INTO waits_t VALUES (7, 2, 2)"); h.Rows == nil || dexStr(h.Rows.Rows[0][0]) != "2" {
				t.Errorf("duplicate in a key of two columns: %+v %+v", e, h)
			}
			if e, h := dexFail(t, a, s, "INSERT INTO waits_t VALUES (8, 8, 8), (8, 9, 9)"); h.Rows != nil || !strings.Contains(strings.Join(h.Points, " "), "No committed row") {
				t.Errorf("duplicate within the statement: %+v %+v", e, h)
			}
			if e, h := dexFail(t, a, s, "INSERT INTO waits_child VALUES (2, 99)"); !strings.Contains(strings.Join(h.Points, " "), "99") {
				t.Errorf("missing parent: %+v %+v", e, h)
			}
			if e, h := dexFail(t, a, s, "DELETE FROM waits_t WHERE id = 2"); h.Rows == nil || !strings.Contains(h.Rows.Title, "waits_child") {
				t.Errorf("children: %+v %+v", e, h)
			}
			if engine == dexMySQL {
				q := "SELECT 1;\nSELECT a FORM waits_t WHERE b = 1"
				if _, h := dexFail(t, a, s, q); h.Position != strings.Index(q, "waits_t")+1 {
					t.Errorf("syntax: %+v", h)
				}
			}
		})
	}
}

func TestDexErrorHelpDeadlock(t *testing.T) {
	for _, engine := range []string{dexMySQL, dexPostgres} {
		t.Run(engine, func(t *testing.T) {
			a, tg := dexLive(t, engine)
			one := dexWaitDB(t, a, tg)
			table := map[string]string{dexMySQL: "waits.waits_t", dexPostgres: "waits_t"}[engine]
			two := dexLiveSession(t, a, tg, one.DB)
			up := func(id string) string { return "UPDATE " + table + " SET b = b + 1 WHERE id = " + id }
			for s, id := range map[*dexSession]string{one: "1", two: "2"} {
				dexSay(t, a, s, "BEGIN")
				dexSay(t, a, s, up(id))
			}
			type end struct {
				s   *dexSession
				q   string
				res dexResult
			}
			got := make(chan end, 2)
			for s, id := range map[*dexSession]string{one: "2", two: "1"} {
				go func() {
					got <- end{s, up(id), a.dexSessionQuery(context.Background(), s, dexQueryRequest{SQL: up(id), Database: s.DB})}
				}()
			}
			v := <-got
			if v.res.Error == nil {
				dexSay(t, a, v.s, "ROLLBACK")
				v = <-got
			}
			if v.res.Error == nil {
				t.Fatal("no deadlock")
			}
			h, err := a.dexErrorHelp(context.Background(), dexErrorRequest{SessionID: v.s.ID, Statement: v.q, Error: *v.res.Error})
			if err != nil || h.Deadlock == nil || len(h.Deadlock.Txs) != 2 || h.You != v.s.serverID {
				t.Fatalf("%v %+v", err, h)
			}
			b, _ := json.Marshal(h)
			if strings.Contains(string(b), "dbcanvas-dex") || !strings.Contains(string(b), "UPDATE") {
				t.Errorf("%s", b)
			}
			// Both transactions end here, or the table could not be dropped.
			one.end("the test ended")
			two.end("the test ended")
		})
	}
}

func TestDexExplainRunning(t *testing.T) {
	a, tg := dexLive(t, dexPostgres)
	s := dexLiveSession(t, a, tg, "postgres")
	side, err := a.dexSessionSide(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if p, err := dexExplainRunning(context.Background(), side, "1", "SELECT 1", "postgres"); err != nil || !strings.Contains(p, "Result") {
		t.Errorf("%q %v", p, err)
	}
	for _, q := range []string{"ANALYZE SELECT 1", "/* x */ (ANALYZE) DELETE FROM t", "SELECT 1; SELECT 2", "SELECT $1"} {
		if _, err := dexExplainRunning(context.Background(), side, "1", q, "postgres"); err == nil {
			t.Errorf("%s was explained", q)
		}
	}
}
