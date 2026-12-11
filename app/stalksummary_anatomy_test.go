package main

import (
	"strings"
	"testing"
	"time"
)

// Uptime, not the wall clock, decides where a sample sits: a restart is marked and not
// differenced across, and a stalled second keeps its true width.
func TestRetimeByUptime(t *testing.T) {
	mk := func(up float64, first bool) statSnap {
		return statSnap{t: 1000, v: map[string]float64{"Uptime": up}, first: first}
	}
	s := []statSnap{mk(100, true), mk(101, false), mk(105, false), mk(2, false), mk(3, false)}
	s[0].t = 1000
	out := vsRetimeByUptime(s, nil)
	want := []int64{1000, 1001, 1005, 1008, 1009}
	for i, w := range want {
		if out[i].t != w {
			t.Errorf("snap %d at %d, want %d", i, out[i].t, w)
		}
	}
	if out[2].gap == 0 {
		t.Error("a 4 s step should be a gap")
	}
	if !out[3].restart {
		t.Error("Uptime falling must mark a restart")
	}
	if out[4].restart {
		t.Error("only the first sample after a restart is marked")
	}
}

// With a start snapshot, digests are what ran during the capture; a statement that did
// nothing in the window is dropped, and the capture's own statements are marked.
func TestDigestDelta(t *testing.T) {
	hdr := "SCHEMA_NAME\tDIGEST_TEXT\tCOUNT_STAR\tSUM_ROWS_EXAMINED\tSUM_ROWS_SENT\tSUM_NO_INDEX_USED\tSUM_CREATED_TMP_DISK_TABLES\tTOTAL_SEC\tAVG_MS\n"
	start := hdr +
		"app\tSELECT * FROM `t` WHERE `a` = ?\t10\t1000\t10\t0\t0\t1.000\t100\n" +
		"app\tSELECT old\t5\t9000000\t5\t5\t0\t50.000\t10000\n" +
		"NULL\tSHOW GLOBAL STATUS\t10\t5000\t5000\t10\t0\t0.010\t1\n"
	end := hdr +
		"app\tSELECT old\t5\t9000000\t5\t5\t0\t50.000\t10000\n" +
		"app\tSELECT * FROM `t` WHERE `a` = ?\t30\t5000\t30\t0\t0\t3.000\t100\n" +
		"NULL\tSHOW GLOBAL STATUS\t70\t35000\t35000\t70\t0\t0.070\t1\n" +
		"app\tSELECT new\t2\t200\t2\t0\t0\t0.002\t1\n"
	m := &vsModel{Available: map[string]bool{}}
	parseDigests(m, []namedFile{{base: "h/x-digests", data: []byte(end)}})
	vsDigestDelta(m, []namedFile{{base: "h/x-digests0", data: []byte(start)}})
	vsMarkOwnDigests(m)
	if m.DigestsWindow != "capture" {
		t.Fatalf("window = %q", m.DigestsWindow)
	}
	got := map[string]map[string]string{}
	for _, d := range m.Digests {
		got[d["digest"]] = d
	}
	if _, ok := got["SELECT old"]; ok {
		t.Error("a statement that ran nothing in the window must be dropped")
	}
	if r := got["SELECT * FROM `t` WHERE `a` = ?"]; r == nil || r["count"] != "20" || r["rowsExamined"] != "4000" || r["avgMs"] != "100.000" {
		t.Errorf("delta wrong: %v", r)
	}
	if r := got["SELECT new"]; r == nil || r["partial"] != "1" {
		t.Errorf("a statement missing from the start is partial: %v", r)
	}
	if r := got["SHOW GLOBAL STATUS"]; r == nil || r["own"] != "1" {
		t.Errorf("SHOW GLOBAL STATUS is the capture's own: %v", r)
	}
	if m.Digests[0]["digest"] != "SHOW GLOBAL STATUS" {
		t.Errorf("rows are re-sorted by rows examined in the window, first = %s", m.Digests[0]["digest"])
	}
	// The scans verdict must not name the capture's own statement.
	if v := verdictScans(m); v != nil && strings.Contains(v.Headline+v.Detail, "SHOW GLOBAL STATUS") {
		t.Errorf("scans verdict named the capture's own statement: %+v", v)
	}
}

// pt-stalk's `tail -f` prints the last ten lines of the log before following it; those
// were written before the capture and must not count against it.
func TestErrorLogBacklogIsBefore(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 10; i++ {
		b.WriteString("2026-12-10T05:00:00.000000Z 0 [Note] [MY-000000] [Galera] declaring abc inactive\n")
	}
	b.WriteString("2026-12-11T10:50:00.000000Z 7 [Warning] [MY-000000] [Server] Aborted connection 9 to db: 'x'\n")
	m := &vsModel{Available: map[string]bool{}}
	parseErrorLog(m, []namedFile{{base: "h/2026_12_11_10_49_18-log_error", ts: time.Date(2026, 12, 11, 10, 49, 18, 0, time.UTC), data: []byte(b.String())}})
	if num(m.ErrorLogCounts["membership"]) != 0 {
		t.Errorf("backlog membership lines counted: %v", m.ErrorLogCounts)
	}
	if num(m.ErrorLogCounts["before"]) != 10 {
		t.Errorf("before = %v", m.ErrorLogCounts["before"])
	}
	if v := adviseErrorLog(m); v == nil || v.Level == vsCrit {
		t.Errorf("a day-old view change must not be crit: %+v", v)
	}
}

// A replica whose SQL thread stopped reports its lag as NULL; the thread state, not the
// lag line, must decide the verdict. And one second of lag is the counter's resolution.
func TestReplicationStoppedIsCrit(t *testing.T) {
	sample := func(sec, sql, errno string) string {
		return "TS 1 2026-12-11 11:07:1" + sec + "\n*************************** 1. row ***************************\n" +
			"Replica_IO_Running: Yes\nReplica_SQL_Running: " + sql + "\nLast_SQL_Errno: " + errno +
			"\nLast_SQL_Error: dup\nSeconds_Behind_Source: " + map[bool]string{true: "1", false: "NULL"}[sql == "Yes"] + "\n"
	}
	data := sample("0", "Yes", "0") + sample("1", "Yes", "0") + sample("2", "No", "1062") + sample("3", "No", "1062")
	m := &vsModel{Available: map[string]bool{}, Series: map[string]*vsSeries{}}
	parseReplication(m, []namedFile{{base: "h/x-replica-status", data: []byte(data)}})
	v := adviseReplicationLag(m)
	if v == nil || v.Level != vsCrit || !strings.Contains(v.Headline, "1062") {
		t.Fatalf("a stopped SQL thread must be crit with its error: %+v", v)
	}
	m2 := &vsModel{Available: map[string]bool{}, Series: map[string]*vsSeries{}}
	parseReplication(m2, []namedFile{{base: "h/x-replica-status", data: []byte(sample("0", "Yes", "0") + sample("1", "Yes", "0"))}})
	if v := adviseReplicationLag(m2); v == nil || v.Level != vsOK {
		t.Fatalf("1 s of lag is not a warning: %+v", v)
	}
}
