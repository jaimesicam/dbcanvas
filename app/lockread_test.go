package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestLockPGFold(t *testing.T) {
	var list []lockPGSession
	decodeNum(json.RawMessage(`[{"id": 11, "cmd": "idle in transaction", "wtype": "Client", "wait": "ClientRead", "trxAge": 12.346, "blockedBy": []},
		{"id": 12, "cmd": "active", "wtype": "Lock", "wait": "transactionid", "trxAge": 3, "blockedBy": [11]},
		{"id": 13, "cmd": "active", "wtype": "Lock", "wait": "tuple", "trxAge": 2, "blockedBy": [12, 11]},
		{"id": 14, "cmd": "active", "wtype": null, "wait": null, "trxAge": -0.001, "blockedBy": []},
		{"id": 15, "cmd": "idle", "wtype": "Client", "wait": "ClientRead", "trxAge": null, "blockedBy": []}]`), &list)
	ls := qrLaneSecond{Values: map[string]float64{}, States: map[string]int{}}
	qrEvPgFold(&ls, list)
	got, _ := json.Marshal(ls)
	want := `{"t":0,"states":{"active":1,"active · Lock:transactionid":1,"active · Lock:tuple":1,"idle in transaction · Client:ClientRead":1},` +
		`"values":{"active":3,"backends":5,"idle_in_txn":1,"waiting_lock":2,"xact_oldest_s":12.35},"blocked":[[12,11],[13,12],[13,11]]}`
	if string(got) != want {
		t.Errorf("%s", got)
	}
	if p := lockPairs(list, 2); len(p) != 2 {
		t.Error("no limit", p)
	}
}

// A row lock seen by all three readers: the evidence, Activity over a connection, and the gate.
func TestLockReadersAgreeLive(t *testing.T) {
	for _, engine := range []string{dexMySQL, dexPostgres} {
		t.Run(engine, func(t *testing.T) {
			a, tg := dexLive(t, engine)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			db := dexObsDB(t, engine)
			table, me := "close1_lock", "SELECT CONNECTION_ID()"
			if engine == dexMySQL {
				_, _ = db.Exec("CREATE DATABASE IF NOT EXISTS close1_db")
				table = "close1_db.close1_lock"
			} else {
				me = "SELECT pg_backend_pid()"
			}
			for _, q := range []string{"DROP TABLE IF EXISTS " + table, "CREATE TABLE " + table + " (id int primary key, a int)", "INSERT INTO " + table + " VALUES (1, 1)"} {
				if _, err := db.Exec(q); err != nil {
					t.Fatal(q, err)
				}
			}
			t.Cleanup(func() {
				_, _ = db.Exec("DROP TABLE IF EXISTS " + table)
				if engine == dexMySQL {
					_, _ = db.Exec("DROP DATABASE close1_db")
				}
			})
			var id [2]int64
			hold, _ := db.Conn(ctx)
			wait, _ := db.Conn(ctx)
			defer hold.Close()
			defer wait.Close()
			_ = hold.QueryRowContext(ctx, me).Scan(&id[0])
			_ = wait.QueryRowContext(ctx, me).Scan(&id[1])
			_, _ = hold.ExecContext(ctx, "BEGIN")
			if _, err := hold.ExecContext(ctx, "UPDATE "+table+" SET a = 2 WHERE id = 1"); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { _, err := wait.ExecContext(ctx, "UPDATE "+table+" SET a = 3 WHERE id = 1"); done <- err }()
			time.Sleep(700 * time.Millisecond)

			srv := &qrServer{engine: engine, db: db, token: qrMarker + "-poll-y"}
			ev := &qrEvServer{engine: engine, srv: srv, run: &qrRun{ev: &qrEvidenceState{}}, prev: map[string]float64{}}
			ev.conn, _ = db.Conn(ctx)
			defer ev.conn.Close()
			ev.init()
			lane, _ := ev.mysqlOrPG()
			sections := map[string]*qrEvSection{}
			snap := ev.pgSnapshot
			if engine == dexMySQL {
				snap = ev.mysqlSnapshot
			}
			for _, s := range snap([]string{"test"}) {
				sections[s.Name] = &s
			}
			pair := fmt.Sprint(id[1], " ", id[0])
			// The names below are what evidence files have always had.
			if engine == dexMySQL {
				s := sections["Row lock waits"]
				if s == nil || strings.Join(s.Columns, ",") != "REQUESTING_ENGINE_TRANSACTION_ID,BLOCKING_ENGINE_TRANSACTION_ID,REQUESTING_ID,BLOCKING_ID" {
					t.Fatalf("%+v", s)
				}
				found := false
				for _, r := range s.Rows {
					found = found || r[2]+" "+r[3] == pair
				}
				if !found || lane.Values["lock_waits"] < 1 {
					t.Errorf("evidence: %+v, %v", s.Rows, lane.Values["lock_waits"])
				}
				if s := sections["Row locks"]; s == nil || strings.Join(s.Columns, ",") != "ENGINE_TRANSACTION_ID,PROCESSLIST_ID,OBJECT_SCHEMA,OBJECT_NAME,INDEX_NAME,LOCK_TYPE,LOCK_MODE,LOCK_STATUS,LOCK_DATA" || len(s.Rows) == 0 {
					t.Errorf("%+v", s)
				}
			} else {
				s := sections["Sessions"]
				if s == nil || strings.Join(s.Columns, ",") != "pid,usename,datname,state,wait_event_type,wait_event,backend_xid,xact_s,query_s,blocked_by,query" {
					t.Fatalf("%+v", s)
				}
				found := false
				for _, r := range s.Rows {
					found = found || r[0] == fmt.Sprint(id[1]) && r[9] == fmt.Sprintf("{%d}", id[0])
				}
				if !found || !strings.Contains(fmt.Sprint(lane.Blocked), fmt.Sprintf("[%d %d]", id[1], id[0])) || lane.Values["waiting_lock"] < 1 || lane.Values["idle_in_txn"] < 1 {
					t.Errorf("evidence: %+v, %+v", s.Rows, lane)
				}
			}
			ad, err := a.dexOpen(ctx, tg)
			if err != nil {
				t.Fatal(err)
			}
			defer ad.Close()
			for _, watching := range []bool{false, true} {
				got, err := dexSnapshotOf(ctx, ad, "", watching)
				if err != nil {
					t.Fatal(err)
				}
				found := false
				for _, w := range got.Waits {
					if w.Waiter+" "+w.Blocker == pair {
						found = strings.Contains(w.Object, "close1_lock")
					}
				}
				if !found {
					t.Errorf("Activity: %+v", got.Waits)
				}
			}
			rows, err := srv.readProcesslist(ctx)
			state := ""
			for _, r := range rows {
				if r.ID == id[1] {
					state = r.State
				}
			}
			if err != nil || !qrWaitState(engine, state) {
				t.Errorf("the gate sees %q, %v", state, err)
			}
			_, _ = hold.ExecContext(ctx, "ROLLBACK")
			if err := <-done; err != nil {
				t.Error(err)
			}
		})
	}
}

// A wait for a whole table, in Activity and in the evidence, which read it through one set of statements.
func TestLockTableWaitLive(t *testing.T) {
	for _, engine := range []string{dexMySQL, dexPostgres} {
		t.Run(engine, func(t *testing.T) {
			a, tg := dexLive(t, engine)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			db := dexObsDB(t, engine)
			table, me := "fixa_mdl", "SELECT pg_backend_pid()"
			if engine == dexMySQL {
				_, _ = db.Exec("CREATE DATABASE IF NOT EXISTS fixa_db")
				table, me = "fixa_db.fixa_mdl", "SELECT CONNECTION_ID()"
			}
			for _, q := range []string{"DROP TABLE IF EXISTS " + table, "CREATE TABLE " + table + " (id int primary key, a int)"} {
				if _, err := db.Exec(q); err != nil {
					t.Fatal(q, err)
				}
			}
			t.Cleanup(func() {
				_, _ = db.Exec("DROP TABLE IF EXISTS " + table)
				if engine == dexMySQL {
					_, _ = db.Exec("DROP DATABASE fixa_db")
				}
			})
			var id [2]int64
			hold, _ := db.Conn(ctx)
			wait, _ := db.Conn(ctx)
			defer hold.Close()
			defer wait.Close()
			_ = hold.QueryRowContext(ctx, me).Scan(&id[0])
			_ = wait.QueryRowContext(ctx, me).Scan(&id[1])
			_, _ = hold.ExecContext(ctx, "BEGIN")
			var n int
			_ = hold.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&n)
			done := make(chan error, 1)
			go func() { _, err := wait.ExecContext(ctx, "ALTER TABLE "+table+" ADD COLUMN b int"); done <- err }()
			time.Sleep(700 * time.Millisecond)

			ad, err := a.dexOpen(ctx, tg)
			if err != nil {
				t.Fatal(err)
			}
			defer ad.Close()
			got, err := dexSnapshotOf(ctx, ad, "", false)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, w := range got.Waits {
				found = found || w.Waiter == fmt.Sprint(id[1]) && w.Blocker == fmt.Sprint(id[0]) && strings.Contains(w.Object, "fixa_mdl")
			}
			if !found {
				t.Errorf("Activity: %+v", got.Waits)
			}
			ev := &qrEvServer{engine: engine, srv: &qrServer{engine: engine, db: db, token: qrMarker + "-poll-z"}, run: &qrRun{ev: &qrEvidenceState{}}, prev: map[string]float64{}}
			ev.conn, _ = db.Conn(ctx)
			defer ev.conn.Close()
			ev.init()
			snap, name, want := ev.pgSnapshot, "Locks", "pid,locktype,relation,mode,granted,transactionid,virtualxid"
			if engine == dexMySQL {
				snap, name, want = ev.mysqlSnapshot, "Metadata locks", "OBJECT_TYPE,OBJECT_SCHEMA,OBJECT_NAME,LOCK_TYPE,LOCK_DURATION,LOCK_STATUS,PROCESSLIST_ID,SOURCE"
			}
			seen := false
			for _, s := range snap([]string{"test"}) {
				if s.Name == name {
					seen = strings.Join(s.Columns, ",") == want && strings.Contains(fmt.Sprint(s.Rows), "fixa_mdl")
				}
			}
			if !seen {
				t.Error("the evidence does not hold the lock")
			}
			if engine == dexPostgres {
				if lane, _ := ev.mysqlOrPG(); lane.Values["locks_waiting"] < 1 {
					t.Errorf("%+v", lane.Values)
				}
			}
			_, _ = hold.ExecContext(ctx, "ROLLBACK")
			if err := <-done; err != nil {
				t.Error(err)
			}
		})
	}
}
