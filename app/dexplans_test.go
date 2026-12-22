package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
)

// dexPlansFixture is a database of its own with one table, and calls on a session in it.
func dexPlansFixture(t *testing.T, engine string) (a *App, s *dexSession, admin func(string) dexResult, body func(string, ...any) map[string]any) {
	a, tg := dexLive(t, engine)
	const db = "plans_t"
	ad, err := a.dexOpen(context.Background(), tg)
	if err != nil {
		t.Fatal(err)
	}
	run := func(sql, in string) dexResult {
		t.Helper()
		res, err := ad.Query(context.Background(), dexQueryRequest{SQL: sql, Database: in, Limit: 100})
		if err != nil || res.Error != nil {
			t.Fatalf("%s: %v %v", sql, err, res.Error)
		}
		return res
	}
	home, drop := "", "DROP DATABASE IF EXISTS "+db
	if engine == dexPostgres {
		home, drop = "postgres", drop+" WITH (FORCE)"
	}
	run(drop, home)
	run("CREATE DATABASE "+db, home)
	t.Cleanup(func() { run(drop, home); ad.Close() })
	if engine == dexMySQL {
		run(`CREATE TABLE orders (id INT AUTO_INCREMENT PRIMARY KEY, customer_id INT, status VARCHAR(20), KEY by_status (status));
CREATE TABLE copied (id INT PRIMARY KEY, status VARCHAR(20));
SET SESSION cte_max_recursion_depth = 6000;
INSERT INTO orders (customer_id, status) WITH RECURSIVE s AS (SELECT 1 n UNION ALL SELECT n + 1 FROM s WHERE n < 5000) SELECT n % 500, IF(n % 10, 'open', 'done') FROM s;
ANALYZE TABLE orders`, db)
	} else {
		run(`CREATE TABLE orders (id serial PRIMARY KEY, customer_id int, status text);
CREATE INDEX by_status ON orders (status);
CREATE TABLE copied (id int PRIMARY KEY, status text);
CREATE SCHEMA sales; CREATE TABLE sales.lines (id int PRIMARY KEY, n int); INSERT INTO sales.lines VALUES (1, 1);
INSERT INTO orders (customer_id, status) SELECT n % 500, CASE WHEN n % 10 = 0 THEN 'done' ELSE 'open' END FROM generate_series(1, 5000) n;
ANALYZE orders`, db)
	}
	s = dexLiveSession(t, a, tg, db)
	body = func(sql string, more ...any) map[string]any {
		b := map[string]any{"sessionId": s.ID, "database": db, "sql": sql}
		for i := 0; i+1 < len(more); i += 2 {
			b[more[i].(string)] = more[i+1]
		}
		return b
	}
	return a, s, func(sql string) dexResult { t.Helper(); return run(sql, db) }, body
}

func dexNoErr(t *testing.T, out map[string]any) map[string]any {
	t.Helper()
	if out["error"] != nil {
		t.Fatalf("error: %v", out["error"])
	}
	return out
}

func TestDexPlansLive(t *testing.T) {
	for _, engine := range []string{dexMySQL, dexPostgres} {
		t.Run(engine, func(t *testing.T) {
			a, s, admin, body := dexPlansFixture(t, engine)
			my := engine == dexMySQL
			cell := func(sql string) string { t.Helper(); return dexStr(admin(sql).Sets[0].Rows[0][0]) }
			q := "SELECT * FROM orders WHERE customer_id = 7"

			// behind a plan
			out := dexNoErr(t, dexPost(t, a.handleDexPlanBehind, body(q)))
			if my && (!strings.Contains(dexStr(out["rewritten"]), "`plans_t`.`orders`") || out["trace"] == nil) {
				t.Errorf("rewritten %v, trace %v", out["rewritten"], out["traceNote"])
			}
			if !my && !strings.Contains(dexStr(out["verbose"]), "Output: id, customer_id, status") {
				t.Errorf("verbose %v", out["verbose"])
			}

			// hints
			out = dexNoErr(t, dexPost(t, a.handleDexPlanHint, body(q)))
			if !strings.Contains(dexStrAny(out["tables"]), "by_status") {
				t.Errorf("choices %v", out)
			}
			by := "SELECT * FROM orders WHERE status = 'done'"
			if my {
				out = dexNoErr(t, dexPost(t, a.handleDexPlanHint, body(by, "hint", map[string]any{"kind": "noindex", "table": "orders", "index": "by_status"})))
				if !strings.Contains(dexStr(out["before"]), `"key": "by_status"`) || strings.Contains(dexStr(out["after"]), `"key": "by_status"`) || !strings.Contains(dexStr(out["hinted"]), "NO_INDEX") {
					t.Errorf("without the index: %v", out)
				}
				out = dexNoErr(t, dexPost(t, a.handleDexPlanHint, body("UPDATE orders o SET status = 'x' WHERE o.status = 'done'", "measured", true, "hint", map[string]any{"kind": "text", "text": "NO_INDEX(o by_status)"})))
				if out["standIn"] == "" || !strings.Contains(dexStr(out["after"]), "Table scan") || cell("SELECT COUNT(*) FROM orders WHERE status = 'x'") != "0" {
					t.Errorf("a measured write with a hint: %v", out)
				}
				dexNoErr(t, dexPost(t, a.handleDexPlanHint, body(by, "hint", map[string]any{"kind": "settings", "text": "index_merge=off"})))
				if v := dexStr(dexSay(t, a, s, "SELECT @@optimizer_switch LIKE '%index_merge=on%'").Sets[0].Rows[0][0]); v != "1" {
					t.Error("the switch was not put back")
				}
			} else {
				out = dexNoErr(t, dexPost(t, a.handleDexPlanHint, body(by, "hint", map[string]any{"kind": "settings", "text": "enable_bitmapscan = off, enable_indexscan = off"})))
				if strings.Contains(dexStr(out["before"]), "Seq Scan") || !strings.Contains(dexStr(out["after"]), "Seq Scan") || s.info().Tx.State != "none" {
					t.Errorf("settings: %v", out)
				}
				if v := dexStr(dexSay(t, a, s, "SHOW enable_indexscan").Sets[0].Rows[0][0]); v != "on" {
					t.Error("the setting stayed")
				}
				if out = dexPost(t, a.handleDexPlanHint, body(by, "hint", map[string]any{"kind": "index", "table": "orders", "index": "by_status"})); !strings.Contains(dexStrAny(out["error"]), "pg_hint_plan") {
					t.Errorf("an index hint without the extension: %v", out)
				}
			}

			// what the optimizer knew
			if my {
				admin("ANALYZE TABLE orders UPDATE HISTOGRAM ON customer_id WITH 20 BUCKETS")
			} else {
				admin("CREATE STATISTICS both_cols ON customer_id, status FROM orders")
			}
			out = dexNoErr(t, dexPost(t, a.handleDexPlanKnew, body(by+" AND customer_id = 5", "refresh", true)))
			var knew []dexKnewTable
			_ = json.Unmarshal([]byte(dexStrAny(out["tables"])), &knew)
			if len(knew) != 1 || knew[0].AgeS == nil || *knew[0].AgeS > 60 {
				t.Fatalf("knew %v", out["tables"])
			}
			for _, ix := range knew[0].Indexes {
				if ix.Name == "by_status" && (!ix.Candidate || len(ix.Distinct) != 1 || ix.Distinct[0] != 2) {
					t.Errorf("index %+v", ix)
				}
			}
			hist := false
			for _, c := range knew[0].Columns {
				hist = hist || c.Name == "customer_id" && c.Hist && c.Buckets > 0
			}
			if !hist && my || !my && len(knew[0].Extended) != 1 {
				t.Errorf("histograms %+v %v", knew[0].Columns, knew[0].Extended)
			}

			// an index that is kept, and one that is dropped, without a second build
			count := "SELECT COUNT(*) FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = 'plans_t' AND TABLE_NAME = 'orders' AND INDEX_NAME NOT IN ('PRIMARY', 'by_status')"
			if !my {
				count = "SELECT count(*) FROM pg_indexes WHERE tablename = 'orders' AND indexname NOT IN ('orders_pkey', 'by_status')"
			}
			hold := []any{"table", "orders", "columns", []string{"customer_id"}, "confirm", true, "hold", true}
			out = dexNoErr(t, dexPost(t, a.handleDexIndexTry, body(q, hold...)))
			if out["held"] != true || out["used"] != true {
				t.Fatalf("held %v", out)
			}
			if my && cell(count) != "1" || !my && s.info().Tx.State != "open" {
				t.Errorf("not waiting: %s %+v", cell(count), s.info().Tx)
			}
			dexNoErr(t, dexPost(t, a.handleDexIndexDrop, body("", "tried", out["tried"])))
			if n := cell(count); n != "0" || s.info().Tx.State != "none" {
				t.Errorf("%s indexes after the drop, %+v", n, s.info().Tx)
			}
			out = dexNoErr(t, dexPost(t, a.handleDexIndexTry, body(q, hold...)))
			out = dexNoErr(t, dexPost(t, a.handleDexIndexKeep, body("", "tried", out["tried"])))
			if out["kept"] != "idx_orders_customer_id" || cell(count) != "1" {
				t.Errorf("kept %v", out)
			}
			if my && cell("SELECT IS_VISIBLE FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = 'plans_t' AND INDEX_NAME = 'idx_orders_customer_id'") != "YES" {
				t.Error("the kept index is hidden")
			}
			if out = dexPost(t, a.handleDexIndexKeep, body("", "tried", "nope")); out["error"] == nil {
				t.Error("an index nobody tried was kept")
			}
			if my {
				admin("ALTER TABLE orders ADD INDEX dbcanvas_try_old (status, customer_id) INVISIBLE")
				out = dexNoErr(t, dexPost(t, a.handleDexIndexSuggest, body(q)))
				if !strings.Contains(dexStrAny(out["leftovers"]), "dbcanvas_try_old") {
					t.Errorf("leftovers %v", out)
				}
				dexNoErr(t, dexPost(t, a.handleDexIndexDrop, body("", "table", "orders", "tableSchema", "plans_t", "index", "dbcanvas_try_old")))
				if out = dexPost(t, a.handleDexIndexDrop, body("", "table", "orders", "tableSchema", "plans_t", "index", "by_status")); out["error"] == nil {
					t.Error("another index was dropped")
				}
			}

			// INSERT ... SELECT with keys of its own, over a row that is there already
			admin("INSERT INTO copied VALUES (3, 'was')")
			ins := "INSERT INTO copied (status, id) SELECT status, id FROM orders WHERE id < 6 ON DUPLICATE KEY UPDATE status = 'now'"
			if !my {
				ins = "INSERT INTO copied (status, id) SELECT status, id FROM orders WHERE id < 6 ON CONFLICT (id) DO UPDATE SET status = 'now'"
			}
			out = dexNoErr(t, dexPost(t, a.handleDexTry, body(ins)))
			tried := out["tried"].(map[string]any)
			if rows, _ := tried["rows"].([]any); len(rows) != 5 || my && !strings.Contains(dexStrAny(rows), `"before":["3","was"]`) && !strings.Contains(dexStrAny(rows), `"before":[3,"was"]`) {
				t.Errorf("INSERT ... SELECT: %v", dexStrAny(tried))
			}
			hold2 := map[string]any{}
			a.dexHolding(context.Background(), s, s.info(), hold2)
			if hold2["unknown"] != nil || hold2["tablesLocked"] == nil || my && dexIntOr(hold2["rowsLocked"]) < 1 {
				t.Errorf("holding %v", hold2)
			}
			dexSay(t, a, s, "ROLLBACK")

			// Watch does not count as using the tab while a transaction is open
			dexSay(t, a, s, "BEGIN")
			dexSay(t, a, s, "SELECT count(*) FROM orders")
			s.mu.Lock()
			s.last = time.Now().Add(-90 * time.Second)
			was := s.last
			s.mu.Unlock()
			dexNoErr(t, dexPost(t, a.handleDexSample, body("SELECT count(*) FROM orders")))
			s.mu.Lock()
			if !s.last.Equal(was) {
				t.Error("a watched reading kept the transaction alive")
			}
			s.last = time.Now().Add(-121 * time.Second)
			s.mu.Unlock()
			if out = dexPost(t, a.handleDexSample, body("SELECT 1")); out["error"] == nil || !strings.Contains(s.info().Closed, "2 minutes") {
				t.Errorf("past its limit: %v", out)
			}
		})
	}
}

// The hypothetical index, against the real extension.
func TestDexHypoLive(t *testing.T) {
	a, s, admin, body := dexPlansFixture(t, dexPostgres)
	if len(admin("SELECT 1 FROM pg_available_extensions WHERE name = 'hypopg'").Sets[0].Rows) == 0 {
		t.Skip("hypopg is not installed here")
	}
	admin("CREATE EXTENSION hypopg")
	q := []any{"table", "orders", "columns", []string{"customer_id", "id DESC"}, "hold", true}
	out := dexNoErr(t, dexPost(t, a.handleDexIndexTry, body("SELECT * FROM orders WHERE customer_id = 7", q...)))
	if out["how"] != "hypothetical" || !strings.Contains(dexStr(out["ask"]), "Nothing is built") {
		t.Fatalf("ask %v", out)
	}
	out = dexNoErr(t, dexPost(t, a.handleDexIndexTry, body("SELECT * FROM orders WHERE customer_id = 7", append(q, "confirm", true)...)))
	if out["used"] != true || dexIntOr(out["indexBytes"]) <= 0 || out["held"] != nil || strings.Contains(dexStr(out["before"]), "btree") {
		t.Errorf("tried %v", out)
	}
	if n := dexStr(dexSay(t, a, s, "SELECT count(*) FROM hypopg_list_indexes").Sets[0].Rows[0][0]); n != "0" {
		t.Errorf("%s hypothetical indexes stayed", n)
	}
	count := "SELECT count(*) FROM pg_indexes WHERE indexname LIKE 'idx_orders%'"
	if n := dexStr(admin(count).Sets[0].Rows[0][0]); n != "0" {
		t.Error("something was built")
	}
	out = dexNoErr(t, dexPost(t, a.handleDexIndexKeep, body("", "build", true, "table", "orders", "tableSchema", "public", "columns", []string{"customer_id", "id DESC"})))
	if out["kept"] != "idx_orders_customer_id_id" || dexStr(admin(count).Sets[0].Rows[0][0]) != "1" {
		t.Errorf("built %v", out)
	}
	if out = dexPost(t, a.handleDexIndexKeep, body("", "build", true, "table", "orders", "tableSchema", "public", "columns", []string{"nope"})); out["error"] == nil {
		t.Error("a column that is not there")
	}
}

// The wait is read by a connection whose own database is another one (postgres).
func TestDexWaitOtherDatabase(t *testing.T) {
	a, holder, _, _ := dexPlansFixture(t, dexPostgres)
	_, tg := dexLive(t, dexPostgres)
	waiter := dexLiveSession(t, a, tg, "plans_t")
	dexSay(t, a, holder, "BEGIN")
	dexSay(t, a, holder, "UPDATE sales.lines SET n = 2 WHERE id = 1")
	done := make(chan dexResult, 1)
	go func() {
		done <- a.dexSessionQuery(context.Background(), waiter, dexQueryRequest{SQL: "UPDATE sales.lines SET n = 3 WHERE id = 1", Database: "plans_t"})
	}()
	v := dexWaitUntil(t, waiter, func(v *dexWaitView) bool { return v.waiting() && v.Holder != nil })
	if v.Thing.Text != "a row in sales.lines" || !strings.HasPrefix(v.Thing.Data, "ctid") {
		t.Errorf("the row: %+v", v.Thing)
	}
	ad, err := a.dexOpen(context.Background(), tg)
	if err != nil {
		t.Fatal(err)
	}
	defer ad.Close()
	for _, db := range []string{"postgres", "", "plans_t"} { // the page of a tab that is elsewhere
		act, err := dexActivity(context.Background(), ad, tg, db)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, w := range act.Waits {
			found = found || strings.HasPrefix(w.Object, "a row in sales.lines (transaction ")
		}
		if !found {
			t.Errorf("Activity in %q: %+v", db, act.Waits)
		}
	}
	dexSay(t, a, holder, "COMMIT")
	res := <-done
	if sum, _ := res.Extra["wait"].(*dexWaitSummary); sum == nil || !strings.Contains(sum.Sentence, "sales.lines") {
		t.Errorf("summary %+v", res.Extra["wait"])
	}
	// a lock wait timeout: the error's help has the name too
	dexSay(t, a, holder, "BEGIN")
	dexSay(t, a, holder, "LOCK TABLE sales.lines")
	dexSay(t, a, waiter, "SET lock_timeout = '1500ms'")
	res = a.dexSessionQuery(context.Background(), waiter, dexQueryRequest{SQL: "SELECT * FROM sales.lines", Database: "plans_t"})
	if res.Error == nil {
		t.Fatal("it did not wait")
	}
	h, err := a.dexErrorHelp(context.Background(), dexErrorRequest{SessionID: waiter.ID, Error: *res.Error})
	if err != nil || h.Wait == nil || h.Wait.Last.Thing.Text != "the table sales.lines" {
		t.Errorf("help %v %s", err, dexStrAny(h))
	}
	dexSay(t, a, holder, "ROLLBACK")
}

func TestDexPGNamed(t *testing.T) {
	names := map[string]pgRelName{"shop/5": {name: "s.t"}, "shop/6": {}}
	for in, want := range map[string]string{
		"a row in {shop/5}, {shop/6} (transaction 9)": "a row in s.t (transaction 9)",
		"a row in {shop/7} (transaction 9)":           "a row in table 7 of database shop (transaction 9)",
		"{shop/5}":                                    "s.t", "{shop/7}": "table 7 of database shop", "orders": "orders",
	} {
		if got := pgNamed(in, names); got != want {
			t.Errorf("%s: %q", in, got)
		}
	}
}

// The progress of statements PostgreSQL reports on, and the shared, bounded reading.
func TestDexProgressPGLive(t *testing.T) {
	a, s, admin, _ := dexPlansFixture(t, dexPostgres)
	admin("CREATE TABLE big AS SELECT n, md5(n::text) AS h, repeat('x', 100) AS pad FROM generate_series(1, 900000) n")
	for _, q := range []string{"CREATE INDEX big_h ON big (h, pad)", "CLUSTER big USING big_h"} {
		done := make(chan dexResult, 1)
		go func() {
			done <- a.dexSessionQuery(context.Background(), s, dexQueryRequest{SQL: q, Database: "plans_t"})
		}()
		seen := ""
	loop:
		for {
			select {
			case r := <-done:
				if r.Error != nil {
					t.Fatal(r.Error)
				}
				break loop
			case <-time.After(50 * time.Millisecond):
				s.mu.Lock()
				if s.watch != nil && s.watch.view != nil && s.watch.view.Total != nil {
					seen = s.watch.view.Phase
				}
				s.mu.Unlock()
			}
		}
		if seen == "" {
			t.Logf("%s ended before it was seen", q)
		} else if !strings.Contains(seen, ":") {
			t.Errorf("%s: %q", q, seen)
		}
	}
	raw := dexReader{ad: s.side, db: "plans_t"}
	if s.side == nil {
		t.Skip("no second connection was needed")
	}
	set, err := raw.read(context.Background(), dexTrimIdle(activityPGSQL))
	if err != nil || len(set.Rows) != 1 {
		t.Fatalf("the narrowed reading: %v", err)
	}
	if dexTrimIdle(activityPGSQL) == activityPGSQL || strings.Contains(dexTrimIdle(activityPGSQL), "'blockedBy', pg_blocking_pids") {
		t.Error("nothing was narrowed")
	}
}

func TestDexTrimMySQLLive(t *testing.T) {
	a, tg := dexLive(t, dexMySQL)
	ad, err := a.dexOpen(context.Background(), tg)
	if err != nil {
		t.Fatal(err)
	}
	defer ad.Close()
	r, err := dexReaderOn(context.Background(), ad, "")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for _, k := range []string{"sessions", "sessions_is"} {
		q := dexTrimIdle(dexMySQLSections()[k])
		if !strings.Contains(q, "trx_id IS NOT NULL") {
			t.Errorf("%s is not narrowed", k)
		}
		if k == "sessions_is" {
			q = strings.Replace(q, "p.TID", "NULL", 1)
		}
		if _, err := r.read(context.Background(), q); err != nil {
			t.Errorf("%s: %v", k, err)
		}
	}
}

func TestDexSharedSnapshot(t *testing.T) {
	n := 0
	read := func() (*actSnapshot, error) { n++; time.Sleep(20 * time.Millisecond); return &actSnapshot{}, nil }
	since := time.Now().Add(-time.Second)
	done := make(chan bool)
	for i := 0; i < 20; i++ {
		go func() { _, _ = dexSharedSnapshot(context.Background(), "plans-test", since, read); done <- true }()
	}
	for i := 0; i < 20; i++ {
		<-done
	}
	if n != 1 {
		t.Errorf("read %d times for 20 watchers", n)
	}
	if _, _ = dexSharedSnapshot(context.Background(), "plans-test", time.Now(), read); n != 2 {
		t.Error("a statement was given a reading older than itself")
	}
}

func TestDexSessionTruthLive(t *testing.T) {
	a, s, _, _ := dexPlansFixture(t, dexPostgres)
	has := func(want string) {
		t.Helper()
		var got []string
		for _, c := range s.info().Changes {
			got = append(got, c.Kind+" "+c.Name)
		}
		if strings.Join(got, ", ") != want {
			t.Errorf("changes %q, want %q", strings.Join(got, ", "), want)
		}
	}
	dexSay(t, a, s, "BEGIN")
	dexSay(t, a, s, "SET work_mem = '8MB'")
	has("set work_mem")
	dexSay(t, a, s, "ROLLBACK")
	has("")
	dexSay(t, a, s, "SELECT set_config('statement_timeout', '9000', false)")
	dexSay(t, a, s, "CREATE TEMP TABLE scratch (id int)")
	dexSay(t, a, s, "PREPARE p AS SELECT 1")
	dexSay(t, a, s, "LISTEN news")
	dexSay(t, a, s, "SELECT pg_advisory_lock(5)")
	has("listen news, lock advisory, prepare p, set statement_timeout, temp scratch")
	for _, c := range s.info().Changes {
		if c.Kind == "temp" && !strings.HasPrefix(c.Setup, "CREATE TEMP") {
			t.Errorf("setup %q", c.Setup)
		}
	}
	dexSay(t, a, s, "DISCARD ALL")
	has("")

	b, tg := dexLive(t, dexValkey)
	v := dexLiveSession(t, b, tg, "0")
	dexSay(t, b, v, "SELECT 4")
	if v.info().Database != "4" {
		t.Errorf("selected %q", v.info().Database)
	}
	dexSay(t, b, v, "MULTI")
	dexSay(t, b, v, "SELECT 5")
	if in := v.info(); in.Database != "4" || in.Tx.Statements != 1 {
		t.Errorf("in MULTI: %+v", in)
	}
	dexSay(t, b, v, "EXEC")
	if v.info().Database != "5" {
		t.Errorf("after EXEC %q", v.info().Database)
	}
}

// An account of its own, on the session and beside it.
func TestDexRunAsLive(t *testing.T) {
	a, tg := dexLive(t, dexValkey)
	inner := dexOpenStub
	dexOpenStub = func(ctx context.Context, x dexTarget) (dexAdapter, error) {
		ad, err := inner(ctx, x)
		if v, ok := ad.(*dexValkeyAdapter); ok {
			v.user, v.pass = x.User, x.Pass
		}
		return ad, err
	}
	admin := dexLiveSession(t, a, tg, "0")
	dexSay(t, a, admin, "ACL SETUSER plans_ro on >plans_pw ~* +@read +client +role +select +ping")
	defer dexSay(t, a, admin, "ACL DELUSER plans_ro")
	as := tg
	as.User, as.Pass = "plans_ro", "plans_pw"
	s := dexLiveSession(t, a, as, "0")
	s.setRunAs("plans_ro")
	if r := a.dexSessionQuery(context.Background(), s, dexQueryRequest{Command: "SET plans_k 1"}); r.Error == nil || r.Error.Name != "NOPERM" {
		t.Errorf("it wrote: %+v", r.Error)
	}
	peer, err := a.dexSessionPeer(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := peer.Query(context.Background(), dexQueryRequest{Command: "ACL WHOAMI"}); r.Error == nil {
		t.Error("the second connection is not the same account: it may do what plans_ro may not")
	}
	as.Pass = "wrong"
	if _, err := a.dexSessionOpen(context.Background(), as, "0", false); err == nil || strings.Contains(err.Error(), "wrong ") {
		t.Errorf("a wrong password: %v", err)
	}
}

func TestDexHeldKinds(t *testing.T) {
	a := newTestApp(t)
	ctx := context.Background()
	held, _ := a.dexHeldAccounts(ctx, dexTarget{User: "root", K8s: &k8sEndpoint{Engine: dexMySQL, Accounts: k8sSecretAccounts("pxc", map[string]string{"root": "a", "monitor": "b", "proxyadmin": "c", "pmmserverkey": "d"})}, Conn: dexConnection{Engine: dexMySQL, Transport: "network"}})
	if len(held) != 2 || !held[0].Current || held[1].Name != "monitor" {
		t.Errorf("operator %+v", held)
	}
	if got := k8sSecretAccounts("psmdb", map[string]string{"MONGODB_BACKUP_USER": "backup", "MONGODB_BACKUP_PASSWORD": "x", "MONGODB_USER_ADMIN_USER": "ua"}); len(got) != 1 || got[0].User != "backup" {
		t.Errorf("psmdb %+v", got)
	}
	creds := map[string]k8sCred{"admin": {User: "postgres", Pass: "1"}, "app": {User: "shop", Pass: "2"}}
	if got := k8sAccountsFor(k8sEndpoint{Engine: dexPostgres, Kind: "pgbouncer-app"}, creds, nil); len(got) != 1 || got[0].User != "shop" {
		t.Errorf("a pooler %+v", got)
	}
	if got := k8sAccountsFor(k8sEndpoint{Engine: dexPostgres, Kind: "primary"}, creds, nil); len(got) != 2 {
		t.Errorf("the primary %+v", got)
	}
	held, why := a.dexHeldAccounts(ctx, dexTarget{Conn: dexConnection{Engine: dexPostgres, Policy: dexPMMPolicy, Transport: "exec"}})
	if len(held) != 0 || !strings.Contains(why, "PMM") {
		t.Errorf("PMM %v %q", held, why)
	}
	st, err := a.store.CreateStack("s", "2h", nil, []byte(defaultDesign))
	if err != nil {
		t.Fatal(err)
	}
	dep := func(id, cfg, sec string) {
		if err := a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: id, State: DeployRunning, ContainerID: "c", Config: json.RawMessage(cfg), Secrets: json.RawMessage(sec)}); err != nil {
			t.Fatal(err)
		}
	}
	dep("v1", `{"monitoredBy":"pmm.example.net"}`, `{"password":"vk"}`)
	vk := dexTarget{Stack: st, DialNodeID: "v1", User: "default", Pass: "vk", Conn: dexConnection{StackID: st.ID, Engine: dexValkey, Transport: "network", Kind: "valkey"}}
	if held, _ = a.dexHeldAccounts(ctx, vk); len(held) != 2 || held[1].Name != "pmm" {
		t.Errorf("Valkey %+v", held)
	}
	dep("aio", `{}`, `{"adminUser":"admin","adminPassword":"p1","appUser":"app","appPassword":"p2"}`)
	aio := dexTarget{Stack: st, DialNodeID: "aio", User: "admin", Pass: "p1", Conn: dexConnection{ID: fmt.Sprintf("%d~aio~aio~my1", st.ID), StackID: st.ID, Engine: dexMySQL, Transport: "network"}}
	if held, _ = a.dexHeldAccounts(ctx, aio); len(held) != 2 || held[1].Name != "app" {
		t.Errorf("All-in-One %+v", held)
	}
	pg := pgFamilySecrets()
	aio.User, aio.Pass, aio.Conn.Engine = pg.Super(), pg.SuperPassword, dexPostgres
	if held, _ = a.dexHeldAccounts(ctx, aio); len(held) != 2 {
		t.Errorf("All-in-One PostgreSQL %+v", held)
	}
	if _, err := a.dexRunAs(ctx, vk, "nobody"); err == nil || !strings.HasPrefix(err.Error(), "not run as nobody") {
		t.Error(err)
	}
}

func TestDexHintSQL(t *testing.T) {
	my80, my57, ma := dexMyVersion{Major: 8, Patch: 36}, dexMyVersion{Major: 5, Minor: 7, Patch: 40}, dexMyVersion{Maria: true, Major: 11, Minor: 4}
	o := dexTableRef{Name: "orders", Alias: "o"}
	for _, c := range []struct {
		v          dexMyVersion
		stmt, kind string
		want       string
	}{
		{my80, "SELECT * FROM orders o", "index", "SELECT /*+ INDEX(`o` `ix`) */ * FROM orders o"},
		{my80, "WITH a AS (SELECT 1) SELECT /*+ MAX_EXECUTION_TIME(5) */ * FROM orders o", "noindex", "WITH a AS (SELECT 1) SELECT /*+ NO_INDEX(`o` `ix`) MAX_EXECUTION_TIME(5) */ * FROM orders o"},
		{my57, "SELECT 'from orders o' FROM c JOIN shop.orders AS o ON 1", "index", "SELECT 'from orders o' FROM c JOIN shop.orders AS o FORCE INDEX (`ix`) ON 1"},
		{ma, "UPDATE orders o SET a = 1", "noindex", "UPDATE orders o IGNORE INDEX (`ix`) SET a = 1"},
		{ma, "DELETE FROM orders WHERE a = 1", "index", ""},
		{ma, "SELECT 1 FROM orders o", "text", ""},
	} {
		got, err := dexHintSQL(dexMySQL, c.v, c.stmt, dexHint{Kind: c.kind, Index: "ix", Text: "BKA()"}, o, false)
		if c.want == "" && err == nil || c.want != "" && got.Stmt != c.want {
			t.Errorf("%s\n got %q %v\nwant %q", c.stmt, got.Stmt, err, c.want)
		}
	}
	for _, bad := range []string{"work_mem = '1'; DROP TABLE x", "log_statement = all", ""} {
		if _, err := dexHintSQL(dexPostgres, dexMyVersion{}, "SELECT 1", dexHint{Kind: "settings", Text: bad}, o, false); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
	if _, err := dexHintSQL(dexMySQL, my80, "SELECT 1", dexHint{Kind: "text", Text: "x */ DROP"}, o, false); err == nil {
		t.Error("the comment was closed")
	}
	if got, _ := dexHintSQL(dexPostgres, dexMyVersion{}, "SELECT 1 FROM orders o", dexHint{Kind: "index", Index: "ix"}, o, true); got.Lead != "/*+ IndexScan(o ix) */ " {
		t.Errorf("%+v", got)
	}
}

func TestDexIndexCost(t *testing.T) {
	for want, got := range map[string]string{
		"runs on every member at once":   dexIndexCost(dexMySQL, dexIndexTopo{Galera: true, LogBin: true}, false),
		"only this server builds it":     dexIndexCost(dexMySQL, dexIndexTopo{Replicas: 2, LogBin: true}, true),
		"The other 2 members":            dexIndexCost(dexMySQL, dexIndexTopo{Group: 3, LogBin: true}, false),
		"on another member meanwhile":    dexIndexCost(dexMySQL, dexIndexTopo{Group: 3, Multi: true}, false),
		"1 replica builds it too":        dexIndexCost(dexMySQL, dexIndexTopo{Replicas: 1}, false),
		"2 standbys get the whole index": dexIndexCost(dexPostgres, dexIndexTopo{Replicas: 2}, false),
		"is written to the binary log":   dexIndexCost(dexMySQL, dexIndexTopo{LogBin: true}, false),
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in %q", want, got)
		}
	}
}

func TestDexWsrep(t *testing.T) {
	v := &dexWaitView{State: "wsrep: replicating and certifying write set"}
	dexWsrepFrom(v, map[string]string{"wsrep_flow_control_status": "OFF", "wsrep_flow_control_paused": "0.0312", "wsrep_local_recv_queue": "7", "wsrep_cluster_status": "Primary"}, false)
	if v.Kind != "cluster" || !v.waiting() || !strings.Contains(v.Sentence, "the other members") || len(v.Facts) != 2 || !strings.HasPrefix(v.Facts[0].Value, "3.1%") {
		t.Errorf("%+v", v)
	}
	dexWsrepFrom(v, map[string]string{"wsrep_flow_control_status": "ON"}, false)
	if v.Thing.Text != "flow control" {
		t.Errorf("%+v", v.Thing)
	}
	for s, want := range map[string]bool{"wsrep: in pre-commit stage": true, "Waiting for certification": true, "acquiring total order isolation for DDL": true, "Sending data": false} {
		if dexWsrepState(s) != want {
			t.Error(s)
		}
	}
	if b := dexFurthest([]dexWaitBehind{{Label: "a", Paused: 4}, {Label: "b", Queue: 90}, {Label: "c"}}); b == nil || b.Label != "b" {
		t.Errorf("%+v", b)
	}
	if dexFurthest([]dexWaitBehind{{Label: "a"}}) != nil {
		t.Error("nobody is behind")
	}
	if p, d, _, ok := dexMariaStage([]string{"1", "2", "43.5"}, "copy to tmp table"); !ok || d != 43.5 || p != "copy to tmp table (stage 1 of 2)" {
		t.Error(p, d)
	}
	if m := dexReDDLTable.FindStringSubmatch("ALTER TABLE IF EXISTS `shop`.`orders` ADD x INT"); m == nil || dexBare(m[1]) != "orders" {
		t.Error(m)
	}
}

func TestDexMongoHolders(t *testing.T) {
	wait := bson.M{"opid": int32(9), "op": "command", "ns": "d.c", "active": true, "waitingForLock": true, "locks": bson.M{"Collection": "W", "Database": "w"}, "command": bson.M{"collMod": "c"}}
	idle := bson.M{"lsid": bson.M{"id": map[string]any{"Subtype": 4, "Data": []byte{1, 2}}}, "ns": "d.c", "locks": bson.M{"Collection": "w", "Database": "w"}, "transaction": bson.M{"timeOpenMicros": int64(5e6)}}
	other := bson.M{"opid": int32(3), "op": "query", "ns": "d.x", "active": true, "locks": bson.M{"Collection": "r"}, "command": bson.M{"find": "x"}}
	v := dexMongoWaitFrom(wait, []bson.M{wait, idle, other})
	if v.Holder == nil || v.Holder.ID != "lsid:0102" {
		t.Errorf("%s", dexStrAny(v))
	}
	read := bson.M{"opid": int32(9), "op": "query", "ns": "d.c", "active": true, "waitingForLock": true, "locks": bson.M{"Collection": "r"}, "command": bson.M{"find": "c"}}
	if ids, sure := dexMongoHolders(read, []bson.M{read, idle}); sure || len(ids) != 1 {
		t.Error(ids, sure)
	}
	ddl := bson.M{"opid": int32(4), "op": "command", "ns": "d.c", "active": true, "client": "c:3", "locks": bson.M{"Collection": "W"}, "command": bson.M{"drop": "c"}}
	if v = dexMongoWaitFrom(read, []bson.M{read, idle, ddl}); v.Holder == nil || v.Holder.ID != "4" {
		t.Errorf("%s", dexStrAny(v))
	}
}

func TestDexPlanCost(t *testing.T) {
	c := dexPlanCost(dexPostgres, `[{"Plan":{"Node Type":"ModifyTable","Actual Rows":0,"Shared Hit Blocks":9,"Temp Written Blocks":4,"WAL Records":3,"WAL Bytes":500,"Plans":[{"Node Type":"Seq Scan","Relation Name":"t","Actual Rows":5,"Actual Loops":2,"Rows Removed by Filter":95}]}}]`)
	if c == nil || c.Headline != "Read 200 rows to change 10." || len(c.Groups) != 2 || c.Groups[1].Items[0].Value != 500 {
		t.Errorf("%s", dexStrAny(c))
	}
	if dexPlanCost(dexPostgres, `[{"Plan":{"Node Type":"Seq Scan"}}]`) != nil {
		t.Error("an estimate has no cost to add up")
	}
	c = dexPlanCost(dexMySQL, `{"query_block":{"r_loops":1,"nested_loop":[{"table":{"table_name":"a","r_loops":1,"r_rows":100,"r_engine_stats":{"pages_accessed":12,"pages_read_count":2}}},{"table":{"table_name":"b","r_loops":100,"r_rows":2.5}},{"table":{"table_name":"<derived2>","r_loops":1,"r_rows":9}}]}}`)
	if c == nil || c.Headline != "Read 350 rows from tables." || c.Groups[1].Items[0].Value != 12 {
		t.Errorf("%s", dexStrAny(c))
	}
}

func TestDexInsertSelect(t *testing.T) {
	sel, cols := dexInsertSelect("INSERT INTO t (`a`, b) SELECT x, (SELECT 1) FROM u ON DUPLICATE KEY UPDATE a = 'on duplicate'")
	if sel != "SELECT x, (SELECT 1) FROM u" || strings.Join(cols, ",") != "a,b" {
		t.Errorf("%q %v", sel, cols)
	}
	if sel, cols = dexInsertSelect("INSERT INTO t SELECT * FROM u;"); sel != "SELECT * FROM u" || cols != nil {
		t.Errorf("%q %v", sel, cols)
	}
}

// The same statement planned on two connections through the API, as the page does for another
// member or another version.
func TestDexPlanOnAnother(t *testing.T) {
	a, s, _, body := dexPlansFixture(t, dexMySQL)
	b := body("SELECT * FROM orders WHERE customer_id = 7", "explain", true)
	one := dexPost(t, a.handleDexQuery, b)
	_, tg := dexLive(t, dexMySQL)
	other := dexLiveSession(t, a, tg, "plans_t")
	b["sessionId"] = other.ID
	two := dexPost(t, a.handleDexQuery, b)
	for _, r := range []map[string]any{one, two} {
		if r["error"] != nil || !strings.Contains(dexStrAny(r["sets"]), "query_block") {
			t.Errorf("%v", r)
		}
	}
	_ = s
	r := httptest.NewRequest("GET", "/", nil)
	if dexWithRunAs(r, "").Context().Value(dexRunAsKey{}) != nil || dexWithRunAs(r, "app").Context().Value(dexRunAsKey{}) != "app" {
		t.Error("the account of a request")
	}
}
