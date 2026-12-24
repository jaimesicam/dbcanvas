package main

// logsummary_hang_test.go — a server InnoDB ended itself after a hang, and the long waits before.
//
//	i01-hang-semaphore   Percona Server 8.4 whose disk stopped answering: 28 of the reports it
//	                     wrote, the [FATAL] record, the abort and the restart. Thread ids and
//	                     addresses are replaced and the monitor output is shortened.

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func lsHangBundle(log string) *lsBundle {
	return lsBuild([]lsInput{{Name: "ps-01.err", Origin: "upload", Data: []byte(log)}})
}

func lsWantAll(t *testing.T, what, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("%s does not say %q: %q", what, w, text)
		}
	}
}

func TestLogSummaryHangEndIsInnoDBsOwn(t *testing.T) {
	b := lsLoadScenario(t, "i01-hang-semaphore")
	if e := lsHasLabel(b, lsLabelEndedSilently); e != nil {
		t.Errorf("an end the log records is reported as unrecorded: %q", e.Detail)
	}
	f := lsHasFinding(b, "crash")
	if f == nil {
		t.Fatal("no finding for the end")
	}
	if f.Title != "InnoDB ended a server that had hung" || f.Kind != "recorded" {
		t.Errorf("title %q, kind %q", f.Title, f.Kind)
	}
	lsWantAll(t, "the end", f.Detail, "InnoDB ended the server itself at 24 Dec 09:35:03 UTC", "more than 600 seconds", "signal 6")
	for _, a := range f.Alternatives {
		if strings.Contains(a, "SIGKILL") || strings.Contains(a, "bug") {
			t.Errorf("a recorded end keeps the alternative %q", a)
		}
	}
	incs := lsBuildIncidents(b)
	if len(incs) != 1 {
		t.Fatalf("%d incidents, want the waits and the end as one", len(incs))
	}
	if incs[0].Title != "ps-01 was ended by InnoDB itself after a hang (signal 6) and started again" {
		t.Errorf("incident title %q", incs[0].Title)
	}
	for _, s := range incs[0].Similar {
		if s.Case == "live-ps-repl" {
			t.Error("a hang is likened to a lab case in which the server was killed")
		}
	}
	// In the order it happened: the signal's line is stamped in whole seconds.
	var labels []string
	for _, st := range incs[0].Steps {
		labels = append(labels, st.Label)
	}
	lsWantAll(t, "the steps", strings.Join(labels, " > "),
		lsLabelLongWait+" > "+lsLabelHangEnd+" > "+lsLabelHangAbort+" > Server crashed — signal 6 > Server starting")
	if e := lsHasLabel(b, "Server starting"); e == nil {
		t.Fatal("no start")
	}
	for _, e := range b.Events {
		if e.Label == "Server starting" && e.TS > incs[0].From && !strings.Contains(e.Reading, "after InnoDB ended the hung server itself at 24 Dec 09:35:03 UTC") {
			t.Errorf("the restart reads %q", e.Reading)
		}
	}
	if l := lsLint(b); len(l) > 0 {
		t.Errorf("lint: %+v", l)
	}
	// A signal would write the same end and none of the hang.
	if r := lsReproduce(b, incs[0]); len(r.Actions) != 0 || !strings.Contains(strings.Join(r.Assumptions, " "), "threads hung") {
		t.Errorf("plan: %+v %q", r.Actions, r.Assumptions)
	}
}

func TestLogSummaryLongWaitsFinding(t *testing.T) {
	b := lsLoadScenario(t, "i01-hang-semaphore")
	f := lsHasFinding(b, "innodb-long-waits")
	if f == nil {
		t.Fatal("no finding for the long waits")
	}
	if f.Sev != lsSevBad || f.Kind != "recorded" {
		t.Errorf("sev %q kind %q", f.Sev, f.Kind)
	}
	lsWantAll(t, "the waits", f.Title+" "+f.Detail,
		"waited up to 15.4 min", "28 reports", "first at 24 Dec 09:23:11 UTC", "last at 24 Dec 09:34:33 UTC", "began about 24 Dec 09:19:11 UTC",
		"srv0srv.cc:2243 for an X-lock on the RW-latch created at dict0dict.cc:1032, held by thread 140000000005632 in mode exclusive, last write-locked at dict0stats.cc:2215 (23 reports, up to 922 s)",
		"4 threads waited at srv0tmp.h:293 for the mutex TEMP_POOL_MANAGER, held by thread 140000000017920 (5 reports, up to 717 s)",
		"not themselves reported as waiting", "fsync of the redo log was outstanding in all 4", "stayed at 43575")
	lsWantAll(t, "the advice", f.Advice, "disk", "kernel log", "core file the log says was written")
	if n := lsCountLabel(b, lsLabelLongWait); n != 1 {
		t.Errorf("%d rows for one stretch of waits, want 1", n)
	}
	if len(f.Settle) == 0 || !strings.Contains(f.Settle[0], `--since "2026-12-24 09:17:11 UTC"`) {
		t.Errorf("the commands do not cover the time before the first wait began: %q", f.Settle)
	}
}

// A server that hangs twice in one log is two incidents, each with its own end.
func TestLogSummaryTwoHangs(t *testing.T) {
	second := strings.NewReplacer("T09:", "T11:").Replace(lsHang57 + lsHang57End)
	b := lsHangBundle(lsHang57 + lsHang57End + second[strings.Index(second, "2026-12-24T11:23"):])
	incs := lsBuildIncidents(b)
	if len(incs) != 2 {
		t.Fatalf("%d incidents, want 2", len(incs))
	}
	for i, at := range []string{"24 Dec 09:33:12 UTC", "24 Dec 11:33:12 UTC"} {
		if want := "ps-01: InnoDB ended the server itself at " + at + ", after a semaphore wait of more than 600 seconds (signal 6)"; incs[i].Summary != want {
			t.Errorf("incident %d: %q, want %q", i+1, incs[i].Summary, want)
		}
	}
	lsWantAll(t, "the finding", lsHasFinding(b, "crash").Detail, "24 Dec 09:33:12 UTC", "24 Dec 11:33:12 UTC")
}

// MySQL 5.7 writes the same text with no codes, two spaces before "seconds", and the time of day
// alone on the signal's line. lsHang57 is a run that starts and then hangs: a report every 31 s.
var lsHang57 = func() string {
	s := `2026-12-24T09:16:31.729701Z 0 [Note] mysqld (mysqld 5.7.44-log) starting as process 1233 ...
2026-12-24T09:16:32.104293Z 0 [Note] mysqld: ready for connections.
Version: '5.7.44-log'  socket: '/var/lib/mysql/mysql.sock'  port: 3306  MySQL Community Server (GPL)
`
	first := time.Date(2026, 12, 24, 9, 23, 11, 0, time.UTC)
	for n := 0; n < 19; n++ {
		s += fmt.Sprintf(`%s.473909Z 0 [Warning] InnoDB: A long semaphore wait:
--Thread 140000000001536 has waited at row0ins.cc line 2513 for %d  seconds the semaphore:
S-lock on RW-latch at 0x7f0000001000 created in file dict0dict.cc line 1184
a writer (thread id 140000000005632) has reserved it in mode  exclusive
number of readers 0, waiters flag 1, lock_word: 0
Last time read locked in file row0purge.cc line 865
Last time write locked in file /build/storage/innobase/row/row0mysql.cc line 4285
`, first.Add(time.Duration(n)*31*time.Second).Format("2006-01-02T15:04:05"), 241+31*n)
	}
	return s
}()

const lsHang57End = `2026-12-24T09:33:12.578966Z 0 [ERROR] [FATAL] InnoDB: Semaphore wait has lasted > 600 seconds. We intentionally crash the server because it appears to be hung.
2026-12-24 09:33:12 0x7f0000000600  InnoDB: Assertion failure in thread 140000000009728 in file ut0ut.cc line 921
InnoDB: We intentionally generate a memory trap.
09:33:12 UTC - mysqld got signal 6 ;
This could be because you hit a bug. It is also possible that this binary
Thread pointer: 0x0
2026-12-24T09:33:15.676886Z 0 [Note] /usr/sbin/mysqld (mysqld 5.7.44-log) starting as process 1234 ...
2026-12-24T09:33:16.104293Z 0 [Note] /usr/sbin/mysqld: ready for connections.
`

func TestLogSummaryHangInMySQL57(t *testing.T) {
	b := lsHangBundle(lsHang57 + lsHang57End)
	if lsHasLabel(b, lsLabelEndedSilently) != nil {
		t.Error("5.7: the recorded end is reported as unrecorded")
	}
	f, w := lsHasFinding(b, "crash"), lsHasFinding(b, "innodb-long-waits")
	if f == nil || w == nil {
		t.Fatalf("5.7: findings %+v", b.Finding)
	}
	lsWantAll(t, "5.7 end", f.Detail, "InnoDB ended the server itself at 24 Dec 09:33:12 UTC", "600 seconds", "signal 6")
	lsWantAll(t, "5.7 waits", w.Detail, "row0ins.cc:2513 for an S-lock on the RW-latch created at dict0dict.cc:1184, held by thread 140000000005632 in mode exclusive")
	lsWantAll(t, "5.7 advice", w.Advice, "no core file")
}

func TestLogSummaryLongWaitsWithoutAnEnd(t *testing.T) {
	// The log stops while the server hangs.
	b := lsHangBundle(lsHang57)
	f := lsHasFinding(b, "innodb-long-waits")
	if f == nil || f.Sev != lsSevBad || !strings.Contains(f.Detail, "still being reported") || lsHasFinding(b, "crash") != nil {
		t.Errorf("a hang still going on: %+v", f)
	}
	// The waits end and the server goes on.
	b = lsHangBundle(lsHang57 + "2026-12-24T09:40:00.000000Z 9 [Warning] InnoDB: something else\n")
	f = lsHasFinding(b, "innodb-long-waits")
	if f == nil || f.Sev != lsSevWarn || !strings.Contains(f.Detail, "without InnoDB ending the server") {
		t.Errorf("a hang that ended: %+v", f)
	}
	// Killed while it hung: nothing records that end, so it stays an unrecorded one.
	b = lsHangBundle(lsHang57 + lsHang57End[strings.Index(lsHang57End, "2026-12-24T09:33:15"):])
	if lsHasLabel(b, lsLabelEndedSilently) == nil {
		t.Error("a hung server that was killed has no unrecorded end")
	}
	if f = lsHasFinding(b, "crash"); f == nil || f.Title != "A server stopped abnormally" {
		t.Errorf("a hung server that was killed: %+v", f)
	}
}

// A crash the signal handler recorded is told as that crash; a kill, which records nothing, is
// told as an end without a record.
func TestLogSummaryRecordedCrashIsNotAKill(t *testing.T) {
	for name, node := range map[string]string{"s08-crash-signal11": "pxc-2", "g12-crash-signal11": "gr03", "r07-source-crash": "ps-repl-1", "r08-replica-crash": "ps-repl-2"} {
		b := lsLoadScenario(t, name)
		if lsHasLabel(b, lsLabelEndedSilently) != nil {
			t.Errorf("%s: a recorded crash is also reported as an unrecorded end", name)
		}
		found := false
		for _, in := range lsBuildIncidents(b) {
			found = found || in.Title == node+" crashed (signal 11) and started again"
		}
		if !found {
			t.Errorf("%s: no incident says %s crashed", name, node)
		}
	}
	for _, name := range []string{"s03-crash-kill9", "g04-crash-kill9", "live-pxc-kill", "live-ps-repl"} {
		found := false
		for _, in := range lsBuildIncidents(lsLoadScenario(t, name)) {
			found = found || strings.Contains(in.Title, "ended without a shutdown (killed or lost power)")
		}
		if !found {
			t.Errorf("%s: a kill is no longer told as one", name)
		}
	}
}
