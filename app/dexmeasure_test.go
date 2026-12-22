package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestDexReadWrite(t *testing.T) {
	for _, c := range []struct {
		engine, in string
		want       dexWrite
		ok         bool
	}{
		{dexMySQL, "UPDATE shop.orders o SET o.status = 'where ;', n = (SELECT 1 FROM x WHERE y = 2) WHERE o.id IN (1, 2) ORDER BY id LIMIT 5",
			dexWrite{Verb: "UPDATE", Ref: "shop.orders o", Schema: "shop", Name: "orders", Where: "o.id IN (1, 2)", Tail: "ORDER BY id LIMIT 5", Single: true}, true},
		{dexMySQL, "delete ignore from `t 1` where a = 1 -- where b", dexWrite{Verb: "DELETE", Ref: "`t 1`", Name: "t 1", Where: "a = 1 -- where b", Single: true}, true},
		{dexMySQL, "UPDATE a JOIN b ON a.id = b.id SET a.x = 1", dexWrite{}, false},
		{dexMySQL, "DELETE a FROM a JOIN b USING (id)", dexWrite{}, false},
		{dexPostgres, `UPDATE Orders SET x = 1 FROM c WHERE c.id = orders.c RETURNING *`, dexWrite{Verb: "UPDATE", Ref: "Orders", Name: "orders", Where: "c.id = orders.c", Returning: true}, true},
		{dexPostgres, `DELETE FROM ONLY "Orders"`, dexWrite{Verb: "DELETE", Ref: `ONLY "Orders"`, Name: "Orders", Single: true}, true},
		{dexMySQL, "INSERT INTO t (a, b) SELECT a, b FROM u WHERE a > 1", dexWrite{Verb: "INSERT", Ref: "t", Name: "t", Single: true, Select: true}, true},
		{dexPostgres, "INSERT INTO s.t VALUES (1), (2)", dexWrite{Verb: "INSERT", Ref: "s.t", Schema: "s", Name: "t", Single: true}, true},
		{dexPostgres, "WITH x AS (SELECT 1) UPDATE t SET a = 1", dexWrite{}, false},
	} {
		got, ok := dexReadWrite(c.engine, c.in)
		if ok != c.ok || ok && !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s\n got %+v %v\nwant %+v %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestDexTablesAndIdeas(t *testing.T) {
	refs := dexTablesOf(dexPostgres, `WITH recent AS (SELECT * FROM shop.orders o WHERE o.placed > now()) SELECT 'from nowhere' FROM recent r JOIN Customers AS c ON c.id = r.customer_id, "Odd" WHERE EXISTS (SELECT 1 FROM lines)`)
	want := []dexTableRef{{"shop", "orders", "o"}, {"", "Odd", ""}, {"", "customers", "c"}, {"", "lines", ""}}
	if !reflect.DeepEqual(refs, want) {
		t.Fatalf("tables: %+v", refs)
	}
	orders := dexObjectDetail{Columns: []dexColumnInfo{{Name: "id"}, {Name: "customer_id"}, {Name: "status"}, {Name: "placed"}}, PrimaryKey: []string{"id"}}
	custs := dexObjectDetail{Columns: []dexColumnInfo{{Name: "id"}, {Name: "city"}}, PrimaryKey: []string{"id"}}
	ideas := func(stmt string) string {
		var out []string
		r := dexTablesOf(dexMySQL, stmt)
		var d []dexObjectDetail
		for _, x := range r {
			if x.Name == "customers" {
				d = append(d, custs)
			} else {
				d = append(d, orders)
			}
		}
		for _, i := range dexSuggestIndexes(dexMySQL, stmt, r, d) {
			out = append(out, i.Table+"("+strings.Join(i.Columns, ",")+")")
		}
		return strings.Join(out, " ")
	}
	for in, want := range map[string]string{
		"SELECT * FROM orders WHERE placed > '2026-01-01' AND status = 'open' ORDER BY id":                        "orders(status,placed) orders(status,id)",
		"SELECT * FROM orders WHERE id = 5":                                                                       "",
		"SELECT * FROM orders o JOIN customers c ON c.id = o.customer_id WHERE c.city = 'x' ORDER BY placed DESC": "orders(customer_id,placed) customers(id,city)",
		"UPDATE orders SET status = 'x' WHERE customer_id IN (1,2)":                                               "orders(customer_id)",
		"SELECT * FROM orders": "",
	} {
		if got := ideas(in); got != want {
			t.Errorf("%s\n got %q\nwant %q", in, got, want)
		}
	}
	orders.Indexes = []dexIndexInfo{{Name: "x", Columns: []string{"customer_id", "status"}}}
	if got := ideas("SELECT * FROM orders WHERE status = 1 AND customer_id = 2"); got != "" {
		t.Errorf("already indexed, got %q", got)
	}
}

func TestDexWritesAndStats(t *testing.T) {
	w := func(engine, s string) bool { return dexWrites(engine, dexQueryRequest{SQL: s, Command: s}) }
	for s, want := range map[string]bool{
		"SELECT 1": false, "select 1; delete from t": true, "WITH a AS (DELETE FROM t RETURNING *) SELECT * FROM a": true,
		"EXPLAIN UPDATE t SET a=1": false, "EXPLAIN ANALYZE UPDATE t SET a=1": true, "SELECT * INTO x FROM t": true, "CALL p()": true, "SHOW GLOBAL STATUS": false,
	} {
		if w(dexPostgres, s) != want {
			t.Errorf("%s: want %v", s, want)
		}
	}
	for s, want := range map[string]bool{"INFO": false, "config get *": false, "CONFIG SET a b": true, "INCR x": true, "hgetall x": false} {
		if w(dexValkey, s) != want {
			t.Errorf("%s: want %v", s, want)
		}
	}
	st := dexRepeatOf([]float64{90, 4, 1, 3, 2})
	if st.FirstMs != 90 || st.MinMs != 1 || st.MedianMs != 2.5 || st.P95Ms != 4 || st.MaxMs != 4 {
		t.Errorf("stats %+v", st)
	}
	if h := dexCostHeadline(855214, "row", 11, false, 0); h != "Read 855,214 rows to return 11." {
		t.Error(h)
	}
	if v := dexMyVersionOf("10.11.6-MariaDB-log"); !v.Maria || !v.atLeast(10, 6, 0) || v.atLeast(11, 0, 0) {
		t.Errorf("%+v", v)
	}
	var sum dexMongoStats
	var v any
	_ = json.Unmarshal([]byte(`{"shards":{"a":{"stages":[{"$cursor":{"executionStats":{"nReturned":3,"totalDocsExamined":100,"totalKeysExamined":0,"executionTimeMillis":4}}}]},"b":{"executionStats":{"nReturned":2,"totalDocsExamined":50,"executionStages":{"executionStats":{"nReturned":9}}}}}}`), &v)
	if !dexMongoSum(v, &sum) || sum.Docs != 150 || sum.Returned != 5 || sum.Ms != 4 {
		t.Errorf("%+v", sum)
	}
}

// dexPost calls a handler the way the page does, on a session.
func dexPost(t *testing.T, h http.HandlerFunc, body map[string]any) map[string]any {
	t.Helper()
	b, _ := json.Marshal(body)
	r := httptest.NewRequest("POST", "/", bytes.NewReader(b))
	r = withPrincipal(r, principal{})
	w := httptest.NewRecorder()
	h(w, r)
	var out map[string]any
	if json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatalf("answer %d %s", w.Code, w.Body)
	}
	return out
}

func dexMeasureFixture(t *testing.T, engine string) (*App, *dexSession, func(string) dexResult) {
	a, tg := dexLive(t, engine)
	db := "measure_t"
	admin, err := a.dexOpen(context.Background(), tg)
	if err != nil {
		t.Fatal(err)
	}
	run := func(sql, in string) dexResult {
		res, err := admin.Query(context.Background(), dexQueryRequest{SQL: sql, Database: in, Limit: 100})
		if err != nil || res.Error != nil {
			t.Fatalf("%s: %v %v", sql, err, res.Error)
		}
		return res
	}
	home := ""
	drop := "DROP DATABASE IF EXISTS " + db
	if engine == dexPostgres {
		home = "postgres"
		drop += " WITH (FORCE)"
	}
	run(drop, home)
	run("CREATE DATABASE "+db, home)
	t.Cleanup(func() { run(drop, home); admin.Close() })
	if engine == dexMySQL {
		run(`CREATE TABLE orders (id INT AUTO_INCREMENT PRIMARY KEY, customer_id INT, status VARCHAR(20), note VARCHAR(40)) ENGINE=InnoDB;
CREATE TABLE loose (id INT PRIMARY KEY) ENGINE=MyISAM;
SET SESSION cte_max_recursion_depth = 6000;
INSERT INTO orders (customer_id, status, note) WITH RECURSIVE s AS (SELECT 1 n UNION ALL SELECT n + 1 FROM s WHERE n < 5000) SELECT n % 500, IF(n % 10, 'open', 'done'), CONCAT('it''s \\ ', n) FROM s;
ANALYZE TABLE orders`, db)
	} else {
		run(`CREATE TABLE orders (id serial PRIMARY KEY, customer_id int, status text, note text);
INSERT INTO orders (customer_id, status, note) SELECT n % 500, CASE WHEN n % 10 = 0 THEN 'done' ELSE 'open' END, 'it''s \ ' || n FROM generate_series(1, 5000) n;
CREATE EXTENSION pg_stat_statements;
ANALYZE orders`, db)
	}
	s := dexLiveSession(t, a, tg, db)
	return a, s, func(sql string) dexResult { return run(sql, db) }
}

func TestDexMeasureLive(t *testing.T) {
	for _, engine := range []string{dexMySQL, dexPostgres} {
		t.Run(engine, func(t *testing.T) {
			a, s, admin := dexMeasureFixture(t, engine)
			body := func(sql string, more ...any) map[string]any {
				b := map[string]any{"sessionId": s.ID, "database": "measure_t", "sql": sql}
				for i := 0; i+1 < len(more); i += 2 {
					b[more[i].(string)] = more[i+1]
				}
				return b
			}
			cell := func(sql string) string { return dexStr(admin(sql).Sets[0].Rows[0][0]) }
			must := func(out map[string]any) map[string]any {
				t.Helper()
				if out["error"] != nil {
					t.Fatalf("error: %v", out["error"])
				}
				return out
			}

			// cost
			for _, c := range []struct{ sql, want string }{
				{"SELECT * FROM orders WHERE customer_id = 7", "Read 5,000 rows to return 10."},
				{"SELECT * FROM orders WHERE id = 7", "Read 1 row to return 1."},
			} {
				res := a.dexSessionQuery(context.Background(), s, dexQueryRequest{SQL: c.sql, Database: "measure_t", Limit: 500, Measure: true})
				if res.Error != nil {
					t.Fatal(res.Error)
				}
				cost := res.Extra["cost"].(*dexCost)
				if cost.Headline != c.want {
					j, _ := json.Marshal(cost)
					t.Errorf("%s: %s\n%s", c.sql, cost.Headline, j)
				}
				if s.info().Tx.State != "none" {
					t.Errorf("a transaction was left open: %+v", s.info().Tx)
				}
			}
			res := a.dexSessionQuery(context.Background(), s, dexQueryRequest{SQL: "SELECT nope FROM orders", Database: "measure_t", Measure: true})
			if res.Error == nil || s.info().Tx.State != "none" {
				t.Errorf("a failed measured run: %+v %+v", res.Error, s.info().Tx)
			}
			// inside the user's own transaction nothing is committed for them
			a.dexSessionQuery(context.Background(), s, dexQueryRequest{SQL: "BEGIN", Database: "measure_t"})
			res = a.dexSessionQuery(context.Background(), s, dexQueryRequest{SQL: "UPDATE orders SET status = 'x' WHERE id = 7", Database: "measure_t", Measure: true})
			if c, _ := res.Extra["cost"].(*dexCost); c == nil || !strings.Contains(c.Headline, "to change 1") {
				t.Errorf("update cost %+v %+v", c, res.Error)
			}
			if s.info().Tx.State != "open" {
				t.Errorf("the transaction did not survive: %+v", s.info().Tx)
			}
			a.dexSessionQuery(context.Background(), s, dexQueryRequest{SQL: "ROLLBACK", Database: "measure_t"})

			// repeat
			out := must(dexPost(t, a.handleDexRepeat, body("SELECT count(*) FROM orders", "runs", 5)))
			if st := out["repeat"].(map[string]any); st["runs"].(float64) != 5 || st["rows"].(float64) != 1 {
				t.Errorf("repeat %v", st)
			}
			if out = dexPost(t, a.handleDexRepeat, body("UPDATE orders SET note = 'r'", "runs", 5)); out["ask"] == nil || cell("SELECT count(*) FROM orders WHERE note = 'r'") != "0" {
				t.Errorf("a write was repeated without being asked twice: %v", out)
			}
			if out = dexPost(t, a.handleDexSample, body("DELETE FROM orders")); out["error"] == nil {
				t.Error("a sample ran a write")
			}

			// a cancel between short runs ends the repeat and leaves the session alone
			go func() { time.Sleep(200 * time.Millisecond); dexCancelRun("measure-c") }()
			sleep := "SELECT pg_sleep(0.005)"
			if engine == dexMySQL {
				sleep = "SELECT SLEEP(0.005)"
			}
			out = dexPost(t, a.handleDexRepeat, body(sleep, "runs", 1000, "queryId", "measure-c"))
			if st, _ := out["repeat"].(map[string]any); st == nil || st["runs"].(float64) > 500 || out["sessionEnded"] != false {
				t.Errorf("cancelled repeat: %v", out["error"])
			}

			// touch
			for sql, want := range map[string]string{
				"UPDATE orders SET note = 'x' WHERE id = 5":                                     "matches about 1 row by",
				"DELETE FROM orders":                                                            ": the whole of orders",
				"UPDATE orders SET note = 'x' WHERE note = 'zz'":                                "all of orders",
				"INSERT INTO orders (customer_id) SELECT customer_id FROM orders WHERE id < 11": "adds about ",
			} {
				out := must(dexPost(t, a.handleDexTouch, body(sql)))
				if got := dexStr(out["text"]); !strings.Contains(got, want) {
					t.Errorf("touch %s: %q", sql, got)
				}
			}

			// measured plan
			out = must(dexPost(t, a.handleDexPlanMeasure, body("SELECT * FROM orders WHERE customer_id = 7")))
			j, _ := json.Marshal(out["result"])
			if !strings.Contains(string(j), "ctual") {
				t.Errorf("no actual rows in %s", j)
			}
			write := "INSERT INTO orders (customer_id) SELECT 777 FROM orders WHERE id < 11"
			if engine == dexPostgres {
				write = "DELETE FROM orders WHERE id < 100"
			}
			if out = must(dexPost(t, a.handleDexPlanMeasure, body(write))); out["ask"] == nil {
				t.Fatalf("a write was measured without a question: %v", out)
			}
			must(dexPost(t, a.handleDexPlanMeasure, body(write, "confirm", true)))
			if n := cell("SELECT count(*) FROM orders"); n != "5000" {
				t.Errorf("the measured write stayed: %s rows", n)
			}
			if s.info().Tx.State != "none" {
				t.Errorf("transaction %+v", s.info().Tx)
			}

			// index
			q := "SELECT * FROM orders WHERE customer_id = 7"
			out = must(dexPost(t, a.handleDexIndexSuggest, body(q)))
			j, _ = json.Marshal(out["ideas"])
			if !strings.Contains(string(j), `"columns":["customer_id"]`) {
				t.Errorf("ideas %s", j)
			}
			if out = must(dexPost(t, a.handleDexIndexTry, body(q, "table", "orders", "columns", []string{"customer_id"}))); out["ask"] == nil {
				t.Fatalf("an index was built without a question: %v", out)
			}
			for _, measured := range []bool{false, true} {
				out = must(dexPost(t, a.handleDexIndexTry, body(q, "table", "orders", "columns", []string{"customer_id"}, "confirm", true, "measured", measured)))
				if out["used"] != true || out["leftover"] != nil {
					t.Errorf("try index: %v", out)
				}
			}
			ixq := "SELECT count(*) FROM information_schema.statistics WHERE table_schema = 'measure_t' AND index_name LIKE 'dbcanvas%'"
			if engine == dexPostgres {
				ixq = "SELECT count(*) FROM pg_indexes WHERE indexname LIKE 'dbcanvas%'"
			} else if v := dexStr(a.dexSessionQuery(context.Background(), s, dexQueryRequest{SQL: "SELECT CONCAT(@@sql_log_bin, @@optimizer_switch LIKE '%use_invisible_indexes=on%')", Database: "measure_t"}).Sets[0].Rows[0][0]); v != "10" {
				t.Errorf("session settings were not put back: %s", v)
			}
			if n := cell(ixq); n != "0" {
				t.Errorf("%s tried indexes stayed", n)
			}
			if out = dexPost(t, a.handleDexIndexTry, body(q, "table", "orders", "columns", []string{"id); DROP TABLE orders"}, "confirm", true)); out["error"] == nil {
				t.Error("a column that is not one was taken")
			}

			// what the optimizer knew
			out = must(dexPost(t, a.handleDexPlanKnew, body(q, "refresh", true, "trace", true)))
			j, _ = json.Marshal(out["tables"])
			if !strings.Contains(string(j), `"rows":5000`) && engine == dexPostgres || !strings.Contains(string(j), `"gathered":"20`) {
				t.Errorf("knew %s", j)
			}
			if engine == dexMySQL && out["trace"] == nil {
				t.Errorf("no trace: %v", out["traceNote"])
			}

			// try it
			out = must(dexPost(t, a.handleDexTry, body("UPDATE orders SET note = 'tried' WHERE customer_id = 7")))
			tried := out["tried"].(map[string]any)
			rows, _ := tried["rows"].([]any)
			if tried["affected"].(float64) != 10 || len(rows) != 10 {
				t.Fatalf("tried %v", tried)
			}
			r0 := rows[0].(map[string]any)
			if b, af := r0["before"].([]any), r0["after"].([]any); !strings.HasPrefix(b[3].(string), `it's \ `) || af[3] != "tried" {
				t.Errorf("before %v after %v", b, af)
			}
			if s.info().Tx.State != "open" {
				t.Errorf("the transaction is not open: %+v", s.info().Tx)
			}
			h := httptest.NewRequest("GET", "/", nil)
			h.SetPathValue("ses", s.ID)
			hw := httptest.NewRecorder()
			a.handleDexHolding(hw, withPrincipal(h, principal{}))
			if !strings.Contains(hw.Body.String(), `"tablesLocked":`) {
				t.Errorf("holding %s", hw.Body)
			}
			if out = dexPost(t, a.handleDexTry, body("DELETE FROM orders")); out["error"] == nil {
				t.Error("a second try ran in the open transaction")
			}
			a.dexSessionQuery(context.Background(), s, dexQueryRequest{SQL: "ROLLBACK", Database: "measure_t"})
			if n := cell("SELECT count(*) FROM orders WHERE note = 'tried'"); n != "0" {
				t.Errorf("rolled back, yet %s rows changed", n)
			}
			for _, c := range []struct {
				sql string
				n   int
			}{{"INSERT INTO orders (customer_id, note) VALUES (1, 'a'), (2, 'b')", 2}, {"DELETE FROM orders WHERE id = 3", 1}} {
				tried = must(dexPost(t, a.handleDexTry, body(c.sql)))["tried"].(map[string]any)
				if rows, _ := tried["rows"].([]any); int(tried["affected"].(float64)) != c.n || len(rows) != c.n {
					t.Errorf("%s: %v", c.sql, tried)
				}
				a.dexSessionQuery(context.Background(), s, dexQueryRequest{SQL: "ROLLBACK", Database: "measure_t"})
			}
			out = dexPost(t, a.handleDexTry, body("UPDATE orders SET nope = 1"))
			if out["error"] == nil || s.info().Tx.State != "none" {
				t.Errorf("a failed try left %+v", s.info().Tx)
			}
			if engine == dexMySQL {
				if out = dexPost(t, a.handleDexTry, body("INSERT INTO loose VALUES (1)")); !strings.Contains(dexStrAny(out["error"]), "MyISAM") {
					t.Errorf("a MyISAM write was tried: %v", out)
				}
				out = must(dexPost(t, a.handleDexPlanMeasure, body("DELETE FROM orders WHERE customer_id = 7 LIMIT 5")))
				if out["standIn"] != "SELECT * FROM orders WHERE customer_id = 7 LIMIT 5" || !strings.Contains(dexStrAny(out["result"]), "Nothing was changed") {
					t.Errorf("the SELECT in place of a one-table DELETE: %v", out)
				}
			}
			// read-only and not armed
			s.Target.Conn.ReadOnly = true
			for _, h := range []http.HandlerFunc{a.handleDexTry, a.handleDexIndexTry, a.handleDexRepeat, a.handleDexPlanMeasure} {
				if out = dexPost(t, h, body("INSERT INTO orders (note) VALUES ('ro')", "confirm", true, "runs", 2, "table", "orders", "columns", []string{"note"})); out["error"] == nil {
					t.Error("a read-only connection was written to")
				}
			}
			if n := cell("SELECT count(*) FROM orders"); n != "5000" {
				t.Errorf("%s rows at the end", n)
			}
		})
	}
}

func dexStrAny(v any) string { b, _ := json.Marshal(v); return string(b) }
