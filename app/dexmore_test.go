package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
)

func dexMoreInfoOf(t *testing.T, r dexResult) dexMoreInfo {
	t.Helper()
	if r.Error != nil {
		t.Fatalf("a page failed: %v", r.Error)
	}
	return r.Extra["more"].(dexMoreInfo)
}

func dexMoreFirst(r dexResult) string {
	if len(r.Sets) == 0 || len(r.Sets[0].Rows) == 0 {
		return ""
	}
	return dexStr(r.Sets[0].Rows[0][0])
}

func TestDexMoreLive(t *testing.T) {
	dexStageLive(t, func(t *testing.T, a *App, tg dexTarget, db string) {
		ctx := context.Background()
		s := dexLiveSession(t, a, tg, db)
		big := map[string]string{
			dexMySQL:    "INSERT INTO n WITH RECURSIVE x(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM x WHERE i < 1000) SELECT i, REPEAT('y', 100) FROM x",
			dexPostgres: "INSERT INTO n SELECT i, repeat('y', 100) FROM generate_series(1, 1000) i",
		}[tg.Conn.Engine]
		dexStageSQL(t, a, s, db, "CREATE TABLE n (i int PRIMARY KEY, t text)", big, "CREATE TEMPORARY TABLE tmp (i int)", "INSERT INTO tmp VALUES (1),(2),(3),(4),(5)")
		req := func(sql string, have, limit int, cur string) dexMoreRequest {
			return dexMoreRequest{dexQueryRequest: dexQueryRequest{SessionID: s.ID, Database: db, SQL: sql, Limit: limit}, Have: have, Cursor: cur}
		}
		const q = "SELECT i, t FROM n ORDER BY i -- all"
		r := a.dexMoreRead(ctx, s, req(q, 100, 50, ""))
		in := dexMoreInfoOf(t, r)
		want := map[string]string{dexMySQL: "open", dexPostgres: "held"}[tg.Conn.Engine]
		if in.How != want || in.ID == "" || in.From != 0 || len(r.Sets[0].Rows) != 150 || !r.Sets[0].Truncated {
			t.Fatalf("first page: %+v, %d rows", in, len(r.Sets[0].Rows))
		}
		if tg.Conn.Engine == dexPostgres && (in.Total == nil || *in.Total != 1000) {
			t.Fatalf("a stored result knows its size: %+v", in)
		}
		r = a.dexMoreRead(ctx, s, req(q, 150, 800, in.ID))
		if x := dexMoreInfoOf(t, r); x.From != 150 || x.ID != in.ID || dexMoreFirst(r) != "151" || !r.Sets[0].Truncated {
			t.Fatalf("second page: %+v, from %s", x, dexMoreFirst(r))
		}
		r = a.dexMoreRead(ctx, s, req(q, 950, 800, in.ID))
		if x := dexMoreInfoOf(t, r); dexMoreFirst(r) != "951" || len(r.Sets[0].Rows) != 50 || r.Sets[0].Truncated || x.Total == nil || *x.Total != 1000 {
			t.Fatalf("last page: %+v, %d rows", x, len(r.Sets[0].Rows))
		}
		if in := s.info(); in.Tx.State != "none" || in.Closed != "" {
			t.Fatalf("the session was changed: %+v", in)
		}

		// A new statement closes the cursor; its old page then starts over, from one run again.
		first := dexMoreInfoOf(t, a.dexMoreRead(ctx, s, req(q, 10, 10, "")))
		dexStageSQL(t, a, s, db, "SELECT 1")
		if s.more != nil {
			t.Fatal("a new run left the cursor open")
		}
		r = a.dexMoreRead(ctx, s, req(q, 20, 10, first.ID))
		if x := dexMoreInfoOf(t, r); x.From != 0 || x.ID == first.ID || len(r.Sets[0].Rows) != 30 {
			t.Fatalf("a closed cursor: %+v", x)
		}
		// Counting leaves the cursor.
		if n, derr := a.dexMoreCounted(ctx, s, req("SELECT a.i, b.i FROM tmp a JOIN n b ON b.i = a.i", 0, 0, "")); derr != nil || n != 5 {
			if tg.Conn.Engine == dexPostgres || derr == nil || derr.Code != "1137" { // MySQL opens a temporary table once per statement
				t.Fatalf("count: %d %v", n, derr)
			}
		}
		if s.more == nil {
			t.Fatal("counting closed the cursor")
		}

		// The session's own temporary table is not on another connection.
		r = a.dexMoreRead(ctx, s, req("SELECT i FROM tmp ORDER BY i", 2, 2, ""))
		in = dexMoreInfoOf(t, r)
		if tg.Conn.Engine == dexMySQL {
			if in.How != "again" || in.From != 2 || dexMoreFirst(r) != "3" || !r.Sets[0].Truncated || !strings.Contains(in.Note, "temporary table tmp") {
				t.Fatalf("a temporary table: %+v", in)
			}
		} else if in.How != "held" || len(r.Sets[0].Rows) != 4 {
			t.Fatalf("a temporary table: %+v", in)
		}

		// In a transaction: PostgreSQL in it, MySQL again; a failure leaves it open.
		dexStageSQL(t, a, s, db, "BEGIN", "INSERT INTO tmp VALUES (6)")
		r = a.dexMoreRead(ctx, s, req("SELECT i FROM tmp ORDER BY i", 4, 2, ""))
		if in = dexMoreInfoOf(t, r); in.How != map[string]string{dexMySQL: "again", dexPostgres: "transaction"}[tg.Conn.Engine] {
			t.Fatalf("in a transaction: %+v", in)
		}
		if tg.Conn.Engine == dexPostgres {
			r = a.dexMoreRead(ctx, s, req("SELECT i FROM tmp ORDER BY i", 6, 2, in.ID))
			if x := dexMoreInfoOf(t, r); len(r.Sets[0].Rows) != 0 || r.Sets[0].Truncated || x.Total == nil || *x.Total != 6 {
				t.Fatalf("the end in a transaction: %+v %+v", x, r.Sets[0])
			}
		}
		if r = a.dexMoreRead(ctx, s, req("SELECT nope FROM tmp", 1, 2, "")); r.Error == nil || s.info().Tx.State != "open" {
			t.Fatalf("a failure in a transaction: %v, %+v", r.Error, s.info().Tx)
		}
		dexStageSQL(t, a, s, db, "ROLLBACK")

		for _, bad := range []string{"DELETE FROM n", "SELECT 1; SELECT 2", "WITH x AS (DELETE FROM n RETURNING i) SELECT * FROM x"} {
			if r = a.dexMoreRead(ctx, s, req(bad, 0, 2, "")); r.Error == nil || r.Error.Code != "DBX_REREAD" {
				t.Fatalf("%s: %+v", bad, r)
			}
		}
		// The table in the order of its key, where nothing can be held.
		x := req("SELECT * FROM tmp", 2, 2, "")
		x.Again = "SELECT * FROM tmp ORDER BY i LIMIT 5"
		s.Target.Conn.Kind = map[string]string{dexMySQL: "proxysql", dexPostgres: "pgbouncer"}[tg.Conn.Engine]
		r = a.dexMoreRead(ctx, s, x)
		s.Target.Conn.Kind = tg.Conn.Engine
		if in = dexMoreInfoOf(t, r); in.How != "again" || in.From != 0 || len(r.Sets[0].Rows) != 4 || !r.Sets[0].Truncated || !strings.Contains(in.Note, "pooler") {
			t.Fatalf("again: %+v", in)
		}

		// Idle, it is closed on the server.
		r = a.dexMoreRead(ctx, s, req(q, 10, 10, ""))
		m := s.more
		m.idle = 50 * time.Millisecond
		s.rest(m)
		time.Sleep(400 * time.Millisecond)
		if s.more != nil {
			t.Fatal("an idle cursor was kept")
		}
		if tg.Conn.Engine == dexPostgres {
			if r := dexStageSQL(t, a, s, db, "SELECT count(*) FROM pg_cursors WHERE name LIKE 'dbcanvas%'"); dexMoreFirst(r) != "0" {
				t.Fatalf("cursors left: %s", dexMoreFirst(r))
			}
		} else if r := dexStageSQL(t, a, s, db, "SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE INFO LIKE '%dbcanvas-dex-"+s.ID+"%' AND ID <> CONNECTION_ID()"); dexMoreFirst(r) != "0" {
			t.Fatalf("statements left: %s", dexMoreFirst(r))
		}
	})
}

// A result too large to store is left half read, and closing it does not read the rest.
func TestDexMoreLargeLive(t *testing.T) {
	dexStageLive(t, func(t *testing.T, a *App, tg dexTarget, db string) {
		s := dexLiveSession(t, a, tg, db)
		big := map[string]string{
			dexMySQL:    "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 900) SELECT a.i, REPEAT('x', 200) FROM n a, n b, n c",
			dexPostgres: "SELECT generate_series(1, 700000000), repeat('x', 200)",
		}[tg.Conn.Engine]
		dexStageSQL(t, a, s, db, "SET SESSION "+map[string]string{dexMySQL: "group_concat_max_len = 2048", dexPostgres: "work_mem = '8MB'"}[tg.Conn.Engine])
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		r := a.dexMoreRead(ctx, s, dexMoreRequest{dexQueryRequest: dexQueryRequest{SessionID: s.ID, Database: db, SQL: big, Limit: 100}, Have: 100})
		if in := dexMoreInfoOf(t, r); in.How != "open" || len(r.Sets[0].Rows) != 200 {
			t.Fatalf("%+v", in)
		}
		dexStageSQL(t, a, s, db, "SELECT 1")
		if d := time.Since(start); d > 20*time.Second {
			t.Fatalf("it took %s", d)
		}
	})
}

func TestDexMoreAlone(t *testing.T) {
	temp := []dexSessChange{{Kind: "temp", Name: "shop.tmp"}, {Kind: "set", Name: "sql_mode"}}
	for _, x := range []struct {
		engine, kind, stmt, tx string
		alone                  bool
	}{
		{dexMySQL, "pxc", "SELECT * FROM t WHERE a = '@x' -- @y", "none", false},
		{dexMySQL, "pxc", "SELECT @x", "none", true},
		{dexMySQL, "pxc", "SELECT @@version", "none", false},
		{dexMySQL, "pxc", "SELECT * FROM `tmp`", "none", true},
		{dexMySQL, "pxc", "SELECT * FROM tmp2", "none", false},
		{dexMySQL, "pxc", "SELECT LAST_INSERT_ID()", "none", true},
		{dexMySQL, "pxc", "SELECT * FROM t FOR UPDATE", "none", true},
		{dexMySQL, "pxc", "SELECT * FROM t LOCK IN SHARE MODE", "none", true},
		{dexMySQL, "pxc", "SELECT 1", "open", true},
		{dexMySQL, "proxysql", "SELECT 1", "none", true},
		{dexPostgres, "patroni", `SELECT currval('s')`, "none", true},
		{dexPostgres, "patroni", `SELECT * FROM "Tmp" WHERE a = '@b'`, "none", true},
		{dexPostgres, "patroni", `SELECT * FROM t WHERE a @> b`, "none", false},
	} {
		if got := dexMoreAlone(x.engine, x.kind, x.stmt, x.tx, temp); (got != "") != x.alone {
			t.Errorf("%s: %q", x.stmt, got)
		}
	}
}

func TestDexMoreMongo(t *testing.T) {
	docs := func(from, to int) bson.A {
		out := bson.A{}
		for i := from; i < to; i++ {
			out = append(out, bson.D{{Key: "_id", Value: i}})
		}
		return out
	}
	f := &dexWireMongo{set: "rs0"}
	f.answer = func(cmd bson.D) bson.D {
		switch cmd[0].Key {
		case "find":
			return bson.D{{Key: "cursor", Value: bson.D{{Key: "id", Value: int64(77)}, {Key: "ns", Value: "shop.c"}, {Key: "firstBatch", Value: docs(0, 5)}}}}
		case "getMore":
			return bson.D{{Key: "cursor", Value: bson.D{{Key: "id", Value: int64(0)}, {Key: "ns", Value: "shop.c"}, {Key: "nextBatch", Value: docs(5, 9)}}}}
		case "aggregate":
			return bson.D{{Key: "cursor", Value: bson.D{{Key: "id", Value: int64(0)}, {Key: "ns", Value: "shop.c"}, {Key: "firstBatch", Value: bson.A{bson.D{{Key: "n", Value: 9}}}}}}}
		}
		return nil
	}
	a, s := dexWireMongoSession(t, f)
	ctx := context.Background()
	req := dexMoreRequest{dexQueryRequest: dexQueryRequest{SessionID: s.ID, Database: "shop", Command: "db.c.find({a: 1}).sort({_id: 1})", Limit: 2}, Have: 2}
	r := a.dexMoreRead(ctx, s, req)
	in := dexMoreInfoOf(t, r)
	if in.How != "cursor" || len(r.Sets[0].Rows) != 4 || !r.Sets[0].Truncated {
		t.Fatalf("%+v %+v", in, r.Sets)
	}
	if n, derr := a.dexMoreCounted(ctx, s, req); derr != nil || n != 9 {
		t.Fatalf("count: %d %v", n, derr)
	}
	req.Have, req.Cursor, req.Limit = 4, in.ID, 10
	r = a.dexMoreRead(ctx, s, req)
	if in = dexMoreInfoOf(t, r); in.From != 4 || len(r.Sets[0].Rows) != 5 || dexMoreFirst(r) != "4" || r.Sets[0].Truncated || *in.Total != 9 {
		t.Fatalf("%+v %+v", in, r.Sets)
	}
	if got := strings.Join(f.names(), " "); got != "find aggregate getMore" {
		t.Fatalf("commands: %s", got)
	}
	if l := dexMGInt(dexShGet(f.seen[0], "limit")); l < 1<<30 {
		t.Fatalf("the cursor stops at the page's limit: %d", l)
	}
	// A cursor that is left is closed on the server by the next statement.
	req.Have, req.Cursor, req.Limit = 0, "", 1
	a.dexMoreRead(ctx, s, req)
	a.dexSessionQuery(ctx, s, dexQueryRequest{Database: "shop", Command: "db.c.countDocuments({})"})
	if got := strings.Join(f.names(), " "); !strings.HasSuffix(got, "find killCursors aggregate") {
		t.Fatalf("commands: %s", got)
	}
	want := `db.c.aggregate([{"$match":{"a":1}},{"$skip":5},{"$limit":3},{"$count":"n"}])`
	cmd, _, _ := dexShExport("db.c.find({a: 1}).skip(5).limit(3)")
	if got := dexMongoJSON(dexMoreCountMongo(cmd)); !strings.Contains(got, `[{"$match":{"a":1}},{"$skip":5},{"$limit":3},{"$count":"n"}]`) {
		t.Fatalf("%s\nwanted the pipeline of %s", got, want)
	}
}

func TestDexMoreValkeyLive(t *testing.T) {
	a, tg := dexLive(t, dexValkey)
	ctx := context.Background()
	s := dexLiveSession(t, a, tg, "0")
	run := func(cmd string) {
		if r := a.dexSessionQuery(ctx, s, dexQueryRequest{Command: cmd, Database: "0"}); r.Error != nil {
			t.Fatalf("%s: %v", cmd, r.Error)
		}
	}
	run("DEL results:l results:h results:z results:x results:s")
	defer run("DEL results:l results:h results:z results:x results:s")
	for i := 0; i < 700; i++ {
		n := strings.Repeat("0", 3-len(dexStr(int64(i)))) + dexStr(int64(i))
		run("RPUSH results:l v" + n)
		run("HSET results:h f" + n + " v")
		run("SADD results:s m" + n)
		run("ZADD results:z " + n + " m" + n)
		run("XADD results:x 1-" + dexStr(int64(i+1)) + " f v" + n)
	}
	for _, k := range []string{"l", "h", "s", "z", "x"} {
		seen := map[string]bool{}
		have, cur := 100, ""
		for page := 0; page < 20; page++ {
			r := a.dexMoreRead(ctx, s, dexMoreRequest{dexQueryRequest: dexQueryRequest{Database: "0", Limit: 100}, Key: "results:" + k, Have: have, Cursor: cur})
			in := dexMoreInfoOf(t, r)
			if in.From != 0 && in.From != have {
				t.Fatalf("%s: %+v at %d", k, in, have)
			}
			for _, row := range r.Sets[0].Rows {
				seen[dexStr(row[0])] = true
			}
			have, cur = in.From+len(r.Sets[0].Rows), in.ID
			if !r.Sets[0].Truncated {
				break
			}
		}
		if len(seen) != 700 || have != 700 {
			t.Fatalf("%s: %d of 700 read, %d counted", k, len(seen), have)
		}
	}
}
