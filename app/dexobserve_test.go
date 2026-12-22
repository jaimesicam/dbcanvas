package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDexObserves(t *testing.T) {
	for stmt, want := range map[string]bool{
		"/* dbcanvas-qr-evidence */ SELECT 1":           true,
		"/* dbcanvas-qr-poll-12ab */ SELECT 1":          true,
		"/* dbcanvas-dex-watch */ SELECT 1":             true,
		"SELECT 1\n/* dbcanvas-dex-check */":            true,
		"SELECT 1\n/* dbcanvas-dex-suggest */":          true,
		"SELECT 1\n/* dbcanvas-dex measure */":          true,
		"SELECT /* dbcanvas-dex */ 1":                   true,
		"dbcanvas-dex":                                  true, // MongoDB's comment, Valkey's name
		"/* dbcanvas-qr-12ab-card1 */ UPDATE t SET a=1": false,
		"SELECT 1\n/* dbcanvas-dex-edc2fcc1cceb62db */": false,
		"dbcanvas-dex-run":                              false,
		"SELECT 'dbcanvas'":                             false,
	} {
		if dexObserves(stmt) != want {
			t.Errorf("dexObserves(%q) is not %v", stmt, want)
		}
	}
}

func TestDexObserverText(t *testing.T) {
	my := func(v string) string { return dexObserverText("{not_tools_digest}", dexCheckServerOf(dexMySQL, v)) }
	if q := my("8.0.36"); !strings.Contains(q, "QUERY_SAMPLE_TEXT") {
		t.Error("8.0 keeps a sample text", q)
	}
	for _, v := range []string{"5.7.44", "11.4.2-MariaDB"} {
		if q := my(v); strings.Contains(q, "QUERY_SAMPLE_TEXT") || !strings.Contains(q, "SCHEMA_NAME") {
			t.Error(v, "has no sample text", q)
		}
	}
	for _, c := range dexCheckCatalog() {
		for _, st := range c.Stmts {
			text := dexCheckText(st.Text, dexCheckServer{Engine: c.Engine, Flavor: c.Engine}, "")
			if strings.Contains(text, "not_tools") {
				t.Error(c.ID, "still has the slot", text)
			}
			if c.Engine == dexMongoDB && c.Run == nil && !json.Valid([]byte(text)) {
				t.Error(c.ID, "is not JSON", text)
			}
		}
	}
}

// The counters: the Explorer's reads are counted only while a run looks, and taken once.
func TestDexObsCount(t *testing.T) {
	ctx, asked := context.Background(), 0
	who := func(context.Context) string { asked++; return "db1:3306" }
	conn := new(int)
	dexObsNote(ctx, conn, dexOwn("SELECT 1"), who)
	if asked != 0 {
		t.Fatal("it asked with no run going")
	}
	dexObsWatch(true)
	dexObsNote(ctx, conn, dexOwn("SELECT 1"), who)
	dexObsNote(ctx, conn, dexTaggedFirst("SHOW STATUS", dexWatchTag), who)
	dexObsNote(ctx, conn, dexTagged("SELECT 2", "dbcanvas-dex-abc123"), who) // a tab's
	if all, sel := dexObsTake("db1:3306"); all != 3 || sel != 2 || asked != 1 {
		t.Fatal(all, sel, asked) // two reads and the question who it is
	}
	if all, _ := dexObsTake("db1:3306"); all != 0 {
		t.Fatal("taken twice")
	}
	dexObsWatch(false)
	if len(dexObsSent.where) != 0 {
		t.Fatal("connections are kept after the run")
	}
}

// dexObsDB is a plain connection beside dexLive's, for what somebody else runs.
func dexObsDB(t *testing.T, engine string) *sql.DB {
	drv, dsn := "mysql", os.Getenv("DEX_TEST_MYSQL")
	if engine == dexPostgres {
		drv, dsn = "pgx", sprintfDSN(os.Getenv("DEX_TEST_PG"), "postgres")
	}
	db, err := sql.Open(drv, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// The Query Runner's gate and evidence, and the checks, on a real server where both tools look and
// a person runs something in a tab and in a card.
func TestDexObserversLive(t *testing.T) {
	for _, engine := range []string{dexMySQL, dexPostgres} {
		t.Run(engine, func(t *testing.T) {
			a, tg := dexLive(t, engine)
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			db := dexObsDB(t, engine)
			sleep := "SELECT SLEEP(3) AS close1_"
			if engine == dexPostgres {
				sleep = "SELECT pg_sleep(3) AS close1_"
			}
			n := 0
			for name, tag := range map[string]string{"watch": dexWatchTag, "evidence": qrEvToken, "poll": qrMarker + "-poll-x", "tab": "dbcanvas-dex-abc123", "card": qrMarker + "-ab12-c1"} {
				// PostgreSQL counts statements that differ only in a name as one, so each has its own
				// number of columns.
				more := strings.Repeat(", 1", n)
				n++
				go func() { _, _ = db.ExecContext(ctx, dexTaggedLook(engine, sleep+name+more, tag)) }()
			}
			time.Sleep(700 * time.Millisecond)

			s := &qrServer{engine: engine, db: db, token: qrMarker + "-poll-y"}
			rows, err := s.readProcesslist(ctx)
			if err != nil {
				t.Fatal(err)
			}
			seen := ""
			for _, r := range rows {
				seen += r.Text + "\n"
			}
			ev := &qrEvServer{engine: engine, srv: s, run: &qrRun{ev: &qrEvidenceState{spec: qrEvidenceSpec{Sources: []string{"status", "processlist", "activity", "database"}}}}, prev: map[string]float64{}}
			if ev.conn, err = db.Conn(ctx); err != nil {
				t.Fatal(err)
			}
			defer ev.conn.Close()
			ev.init()
			lane, _ := ev.mysqlOrPG()
			sleeping := 0
			for st, n := range lane.States {
				if strings.Contains(st, "sleep") || strings.Contains(st, "PgSleep") {
					sleeping += n
				}
			}
			if sleeping != 2 || lane.Err != "" {
				t.Errorf("the lane has %d sleeping sessions, not the tab's and the card's: %+v", sleeping, lane)
			}

			ad, err := a.dexOpen(ctx, tg)
			if err != nil {
				t.Fatal(err)
			}
			defer ad.Close()
			srv, err := dexCheckAsk(ctx, ad, engine)
			if err != nil {
				t.Fatal(err)
			}
			in := "" // the database with pg_stat_statements
			if engine == dexPostgres {
				in = "close1_obs"
				_, _ = db.ExecContext(ctx, "DROP DATABASE IF EXISTS close1_obs")
				if _, err := db.ExecContext(ctx, "CREATE DATABASE close1_obs"); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _, _ = db.Exec("DROP DATABASE IF EXISTS close1_obs WITH (FORCE)") })
				if res, err := ad.Query(ctx, dexQueryRequest{SQL: "CREATE EXTENSION pg_stat_statements", Database: in}); err != nil || res.Error != nil {
					t.Fatal(err, res.Error)
				}
			}
			check := func(id string) string {
				c, _ := dexCheckByID(id)
				res := dexRunCheck(ctx, ad, srv, &c, in, "")
				if res.Result.Error != nil || res.Reason != "" {
					t.Fatal(id, res.Reason, res.Result.Error)
				}
				b, _ := json.Marshal(res.Result.Sets[0].Rows)
				return string(b)
			}
			now := check(map[string]string{dexMySQL: "mysql-running-now", dexPostgres: "pg-running-now"}[engine])
			time.Sleep(3 * time.Second) // until they are in the statistics
			top := check(map[string]string{dexMySQL: "mysql-top-statements", dexPostgres: "pg-top-statements"}[engine])
			for where, text := range map[string]string{"the gate's rows": seen, "running now": now, "top statements": top} {
				for name, want := range map[string]bool{"watch": false, "evidence": false, "poll": false, "tab": true, "card": true} {
					if strings.Contains(text, "close1_"+name) != want {
						t.Errorf("%s: %s is there: %v\n%s", where, name, !want, text)
					}
				}
			}
		})
	}
}

// mysqlOrPG is a lane second of either engine.
func (s *qrEvServer) mysqlOrPG() (qrLaneSecond, []qrEvLogLine) {
	if s.engine == "mysql" {
		return s.mysqlSecond()
	}
	return s.pgSecond()
}

// A second in which only the tools look counts as no load.
func TestDexOwnCountedLive(t *testing.T) {
	a, tg := dexLive(t, dexMySQL)
	ctx := context.Background()
	db := dexObsDB(t, dexMySQL)
	srv := &qrServer{engine: "mysql", db: db, token: qrMarker + "-poll-y"}
	ev := &qrEvServer{engine: "mysql", srv: srv, run: &qrRun{ev: &qrEvidenceState{spec: qrEvidenceSpec{Sources: []string{"status"}}}}}
	var err error
	if ev.conn, err = db.Conn(ctx); err != nil {
		t.Fatal(err)
	}
	defer ev.conn.Close()
	dexObsWatch(true)
	defer dexObsWatch(false)
	ad, err := a.dexOpen(ctx, tg)
	if err != nil {
		t.Fatal(err)
	}
	defer ad.Close()
	ev.init()
	best := 1e9 // others use this server too, so the quietest of a few tries counts
	for i := 0; i < 5; i++ {
		_, _ = ev.mysqlStatus()
		for j := 0; j < 5; j++ {
			if _, err := dexSnapshot(ctx, ad, ""); err != nil {
				t.Fatal(err)
			}
			_, _ = srv.readProcesslist(ctx)
		}
		d, err := ev.mysqlStatus()
		if err != nil {
			t.Fatal(err)
		}
		if d["Com_select"] < best {
			best = d["Com_select"]
		}
	}
	if best > 3 {
		t.Errorf("%v SELECTs are left of what the tools sent", best)
	}
}
