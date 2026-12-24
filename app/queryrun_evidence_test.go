package main

import (
	"database/sql"
	"strings"
	"testing"
	"time"
)

const qrTestInnodbStatus = `
=====================================
2026-12-16 17:40:02 0x7f INNODB MONITOR OUTPUT
=====================================
Per second averages calculated from the last 5 seconds
-----------------
BACKGROUND THREAD
-----------------
srv_master_thread loops: 10 srv_active
----------
SEMAPHORES
----------
OS WAIT ARRAY INFO: reservation count 1
------------------------
LATEST DETECTED DEADLOCK
------------------------
*** (1) TRANSACTION:
TRANSACTION 1, ACTIVE 0 sec starting index read
------------
TRANSACTIONS
------------
Trx id counter 5
---TRANSACTION 2, ACTIVE 3 sec
----------------------------
END OF INNODB MONITOR OUTPUT
============================
`

func TestQRSplitInnodbStatus(t *testing.T) {
	secs := qrSplitInnodbStatus(qrTestInnodbStatus)
	var names []string
	for _, s := range secs {
		names = append(names, s.Name)
	}
	want := "Header|BACKGROUND THREAD|SEMAPHORES|LATEST DETECTED DEADLOCK|TRANSACTIONS"
	if strings.Join(names, "|") != want {
		t.Fatalf("sections = %q", names)
	}
	if !strings.Contains(secs[3].Text, "*** (1) TRANSACTION:") || strings.Contains(secs[4].Text, "END OF INNODB") {
		t.Fatalf("texts = %q / %q", secs[3].Text, secs[4].Text)
	}
	// A transaction's own "---TRANSACTION" line is not a section rule.
	if !strings.Contains(secs[4].Text, "---TRANSACTION 2") {
		t.Fatalf("transactions = %q", secs[4].Text)
	}
}

func TestQREvDeltas(t *testing.T) {
	prev := map[string]float64{"Questions": 100, "Com_select": 50, "Threads_running": 2, "Slow_queries": 7}
	cur := map[string]float64{"Questions": 130, "Com_select": 60, "Threads_running": 8, "Slow_queries": 3, "New": 5}
	d := qrEvDeltas(prev, cur, qrEvMyGauges, map[string]float64{"Questions": 4, "Com_select": 4})
	if d["Questions"] != 26 || d["Com_select"] != 6 {
		t.Fatalf("own statements not subtracted: %v", d)
	}
	if d["Threads_running"] != 8 {
		t.Fatalf("gauge = %v", d["Threads_running"])
	}
	if d["Slow_queries"] != 3 {
		t.Fatalf("a counter that went down counts from zero: %v", d["Slow_queries"])
	}
	if _, ok := d["New"]; ok {
		t.Fatal("a counter seen once has no delta")
	}
	d = qrEvDeltas(map[string]float64{"Questions": 10}, map[string]float64{"Questions": 11}, nil, map[string]float64{"Questions": 5})
	if d["Questions"] != 0 {
		t.Fatalf("a delta never goes negative: %v", d)
	}
}

func TestQREvMDLReading(t *testing.T) {
	ml := &qrEvSection{Name: "Metadata locks",
		Columns: []string{"OBJECT_TYPE", "OBJECT_SCHEMA", "OBJECT_NAME", "LOCK_TYPE", "LOCK_DURATION", "LOCK_STATUS", "PROCESSLIST_ID"},
		Rows: [][]string{
			{"TABLE", "qr_lab", "t", "SHARED_READ", "TRANSACTION", "GRANTED", "336"},
			{"TABLE", "qr_lab", "t", "SHARED_UPGRADABLE", "TRANSACTION", "GRANTED", "334"},
			{"TABLE", "qr_lab", "t", "EXCLUSIVE", "TRANSACTION", "PENDING", "334"},
			{"TABLE", "qr_lab", "t", "SHARED_READ", "TRANSACTION", "PENDING", "340"},
			{"TABLE", "qr_lab", "t", "SHARED_READ", "TRANSACTION", "PENDING", "341"},
		}}
	r := qrEvReadings("mysql", &qrEvSnapshot{Sections: []qrEvSection{*ml}}, nil)
	if len(r) < 1 || !strings.Contains(r[0], "2 session(s) waiting on qr_lab.t queue behind id 334") ||
		!strings.Contains(r[0], "id 336 (SHARED_READ)") {
		t.Fatalf("reading = %q", r)
	}
}

func TestQREvRowLockReading(t *testing.T) {
	lw := qrEvSection{Name: "sys.innodb_lock_waits", Columns: []string{"waiting_pid", "blocking_pid"},
		Rows: [][]string{{"10", "9"}, {"11", "9"}, {"11", "10"}}}
	pl := qrEvSection{Name: "Processlist", Columns: []string{"ID", "STATE"},
		Rows: [][]string{{"9", "User sleep"}, {"10", "updating"}, {"11", "updating"}}}
	r := qrEvReadings("mysql", &qrEvSnapshot{Sections: []qrEvSection{lw, pl}}, nil)
	if len(r) != 2 || !strings.Contains(r[0], "root blocker is id 9") || !strings.Contains(r[1], `"updating" × 2`) {
		t.Fatalf("reading = %q", r)
	}
}

func TestQREvRunReadings(t *testing.T) {
	lane := []qrLaneSecond{{Values: map[string]float64{"lock_deadlocks": 900}}, {Values: map[string]float64{"lock_deadlocks": 600}}}
	r := qrEvRunReadings("mysql", lane, map[string]string{"log_error_verbosity": "2", "innodb_print_all_deadlocks": "1"}, true, 0, 1500, nil)
	all := strings.Join(r, "\n")
	for _, want := range []string{"1500 deadlocks", "only the latest one", "log_error_verbosity is 2", "Error log: no lines"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in %q", want, all)
		}
	}
	r = qrEvRunReadings("postgres", []qrLaneSecond{{Values: map[string]float64{"deadlocks": 3}}}, map[string]string{"log_lock_waits": "off"}, false, 0, 3, nil)
	if !strings.Contains(strings.Join(r, " "), "rose by 3, matching the clients' 3") {
		t.Fatalf("pg reading = %q", r)
	}
}

// A lock wait timeout is read against the limit of the sessions that ran into it, which their
// Setup can have set, not only against the server's.
func TestQREvLockWaitTimeoutReading(t *testing.T) {
	lane := []qrLaneSecond{{Values: map[string]float64{"lock_timeouts": 6}}}
	settings := map[string]string{"innodb_lock_wait_timeout": "50"}
	read := func(limits ...string) string {
		return qrEvRunReadings("mysql", lane, settings, false, 1, 0, limits)[0]
	}
	if r := read(qrEvCardLockWait("waiters", "3", "UPDATE t SET v = 1")); !strings.Contains(r, "(3 s in waiters; the server's own is 50 s)") {
		t.Errorf("reading = %q", r)
	}
	if r := read(qrEvCardLockWait("waiters", "50", "SET innodb_lock_wait_timeout = {{rand 1 5}}; UPDATE t SET v = 1")); !strings.Contains(r, "(set by waiters; the server's own is 50 s)") {
		t.Errorf("reading = %q", r)
	}
	if r := read(); !strings.Contains(r, "(50 s)") {
		t.Errorf("reading = %q", r)
	}
}

func TestQREvPgReading(t *testing.T) {
	sess := qrEvSection{Name: "Sessions", Columns: []string{"pid", "state", "wait_event_type", "xact_s", "blocked_by"},
		Rows: [][]string{
			{"100", "idle in transaction", "Client", "12.5", "{}"},
			{"101", "active", "Lock", "3.0", "{100}"},
			{"102", "active", "Lock", "2.0", "{101}"},
		}}
	r := qrEvReadings("postgres", &qrEvSnapshot{Sections: []qrEvSection{sess}}, nil)
	if len(r) != 2 || !strings.Contains(r[0], "head of the queue is pid 100 (idle in transaction, in its transaction for 12.5 s)") {
		t.Fatalf("reading = %q", r)
	}
}

func TestQREvImpliedVerbosity(t *testing.T) {
	got := qrEvImpliedSettings("mysql", map[string]string{"innodb_print_all_deadlocks": "ON"}, map[string]string{"log_error_verbosity": "2"})
	if got["log_error_verbosity"] != "3" {
		t.Fatalf("settings = %v", got)
	}
	got = qrEvImpliedSettings("mysql", map[string]string{"innodb_print_all_deadlocks": "ON"}, map[string]string{"log_error_verbosity": "3"})
	if _, ok := got["log_error_verbosity"]; ok {
		t.Fatalf("verbosity raised though already 3: %v", got)
	}
}

func TestQREvSnapshotRateLimit(t *testing.T) {
	run := &qrRun{start: time.Now(), ev: &qrEvidenceState{}}
	s := &qrEvServer{run: run, conn: nil}
	// Without a connection nothing is taken; with one marked as just taken, a second
	// trigger waits for the next second with its reason kept.
	s.conn = nil
	s.snapshot("x")
	if len(s.snaps) != 0 {
		t.Fatal("snapshot without a connection")
	}
	s.lastSnap = time.Now()
	s.conn = &sql.Conn{}
	s.snapshot("card a first error")
	s.snapshot("card a first error", "Threads_running > 20")
	if len(s.snaps) != 0 || strings.Join(s.pending, "|") != "card a first error|Threads_running > 20" {
		t.Fatalf("pending = %q, snaps %d", s.pending, len(s.snaps))
	}
}

func TestQREvLineTime(t *testing.T) {
	for _, l := range []string{
		"2026-12-18T12:19:51.674855Z 0 [System] [MY-010931] [Server] ready",
		"2026-12-18 12:19:51.674 UTC [123] LOG:  deadlock detected",
		"2026-12-18T20:19:51.674855+08:00 0 [Note] x",
	} {
		ts, ok := qrEvLineTime(l)
		if !ok || ts.UTC().Format("15:04:05") != "12:19:51" {
			t.Errorf("%q → %v %v", l, ts, ok)
		}
	}
	if _, ok := qrEvLineTime("no time here"); ok {
		t.Fatal("parsed a line without a time")
	}
}

func TestQREvSlowEntries(t *testing.T) {
	from := time.Date(2026, 12, 18, 12, 0, 10, 0, time.UTC)
	text := "# Time: 2026-12-18T12:00:00.000000Z\n# Query_time: 9\nSELECT old;\n" +
		"# Time: 2026-12-18T12:00:15.000000Z\n# Query_time: 10\nSELECT SLEEP(10) /* dbcanvas-qr-x-a */;\n"
	got := qrEvSlowEntries(text, from, from.Add(10*time.Second))
	if len(got) != 1 || got[0].Ms != 5000 || !strings.Contains(got[0].Text, "SLEEP(10)") {
		t.Fatalf("entries = %+v", got)
	}
}

func TestQRValidateEvidence(t *testing.T) {
	cards := []qrCardSpec{qrTestCard("a")}
	ok := &qrEvidenceSpec{Triggers: []qrEvTrigger{{On: "card", Card: "a", Event: "first-error"}, {On: "counter", Counter: "Threads_running", Op: ">", Value: 20},
		{On: "state", State: "metadata lock"}, {On: "log", LogPattern: "MY-012985"}, {On: "every", EveryS: 10}},
		Take: []string{"stacks"}, Settings: map[string]string{"log_error_verbosity": "3", "consumer.events_statements_history_long": "YES"}}
	if p := qrValidateEvidence(ok, cards); len(p) != 0 {
		t.Fatalf("valid spec refused: %v", p)
	}
	bad := &qrEvidenceSpec{Triggers: []qrEvTrigger{{On: "card", Card: "zz", Event: "start"}, {On: "counter", Counter: "x", Op: "~"}, {On: "state", State: "("}, {On: "soon"}},
		Take: []string{"photo"}, Settings: map[string]string{"x; DROP": "1"}}
	if p := qrValidateEvidence(bad, cards); len(p) != 6 {
		t.Fatalf("problems = %d: %v", len(p), p)
	}
}
