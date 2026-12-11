package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Three members' captures of a TOI schema change, and nothing else: each capture fixes its
// own clock, one capture names every member, the stall on one member is explained by the
// ALTER TABLE seen in another's counters, and the gap list asks for the statement's text.
func TestCaseStatusFileAlone(t *testing.T) {
	c := caseFromFiles(t, "testdata/stalksummary/x-toi/spx-1.tar.gz", "testdata/stalksummary/x-toi/spx-2.tar.gz", "testdata/stalksummary/x-toi/spx-3.tar.gz")
	if len(c.Nodes) != 3 || len(c.Frames) != 1 {
		t.Fatalf("want one frame of three nodes, got %d frames, %d nodes", len(c.Frames), len(c.Nodes))
	}
	for _, it := range c.Items {
		if !it.Clock.Fixed || it.Clock.Offset != 0 || !strings.Contains(it.Clock.How, "TS lines") {
			t.Errorf("%s: clock %+v", it.Name, it.Clock)
		}
		if it.Facts.DataDir == "" || it.Facts.SeqTo <= it.Facts.SeqFrom {
			t.Errorf("%s: data directory %q, sequence %d to %d", it.Name, it.Facts.DataDir, it.Facts.SeqFrom, it.Facts.SeqTo)
		}
		if !strings.Contains(strings.Join(it.Facts.Notes, "\n"), "cluster of 3") {
			t.Errorf("%s: notes %v", it.Name, it.Facts.Notes)
		}
	}
	out := caseRead(&c)
	byID := map[string]caseReading{}
	events := 0
	for _, r := range out.Readings {
		byID[r.ID] = r
		if r.Kind == "event" {
			events++
		}
	}
	if events < 3 {
		t.Errorf("each member's ALTER TABLE is an event reading: %d", events)
	}
	explained := 0
	for _, r := range out.Readings {
		if r.Kind != "finding" || r.Topic != "stall" || r.ExplainedBy == "" {
			continue
		}
		ev := byID[r.ExplainedBy]
		if ev.Kind == "event" && strings.Contains(ev.Title, "ALTER TABLE") && ev.Items[0] != r.Items[0] {
			explained++
			if ev.Incident == 0 || ev.Incident != r.Incident {
				t.Errorf("the event belongs to the incident it explains: %d vs %d", ev.Incident, r.Incident)
			}
		}
	}
	if explained == 0 {
		t.Errorf("a member's stall should be explained by ALTER TABLE on another member")
	}
	asked := false
	for _, g := range out.Gaps {
		asked = asked || strings.Contains(g.Text, "ALTER TABLE ran on")
	}
	if !asked {
		t.Errorf("the gaps should ask for the statement's text: %+v", out.Gaps)
	}
}

// Two members in the same seconds: the one holding a global read lock is behind the other
// by what wsrep_last_committed says.
func TestCaseGaleraBehindInTransactions(t *testing.T) {
	c := caseFromFiles(t, "testdata/stalksummary/x-ftwrl/spx-3.tar.gz", "testdata/stalksummary/x-ftwrl-other/spx-2.tar.gz")
	out := caseRead(&c)
	var seq *caseReading
	for i, r := range out.Readings {
		if strings.HasPrefix(r.ID, "seq:") {
			seq = &out.Readings[i]
		}
	}
	if seq == nil || !strings.HasPrefix(seq.Title, "spx-3 was ") || !strings.Contains(seq.Title, "transactions behind spx-2") {
		t.Fatalf("want spx-3 behind spx-2: %+v", seq)
	}
	var n float64
	fmt.Sscanf(strings.TrimPrefix(seq.Title, "spx-3 was "), "%f", &n)
	if n < 200 || n > 300 {
		t.Errorf("behind by %v transactions, the lab's queue reached 277", n)
	}
	if seq.Incident == 0 {
		t.Errorf("it belongs to the incident on spx-3: %+v", seq)
	}
}

// caseTestWrite stores a built archive under a name and returns its path.
func caseTestWrite(t *testing.T, dir, name string, members map[string]string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, vsTestArchive(t, members), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// A capture's clock is fixed from pt-stalk's TS lines when it has them and from the status
// file's UTC timestamp when it does not; a source and its replica in the same second give
// the lag in bytes; and a node whose redo log UUID changed was rebuilt.
func TestCaseClockAndBytesBehind(t *testing.T) {
	dir := t.TempDir()
	local := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC) // the hosts' wall clock, UTC+2
	epoch := local.Unix() - 7200
	ts := func(i int) string {
		return fmt.Sprintf("TS %d.001 %s\n", epoch+int64(i), local.Add(time.Duration(i)*time.Second).Format("2006-01-02 15:04:05"))
	}
	var src, rep, repStatus, plist strings.Builder
	for i := 0; i < 30; i++ {
		src.WriteString(vsTestSample("Uptime", fmt.Sprint(5000+i), "Binlog_snapshot_file", "binlog.000003", "Binlog_snapshot_position", fmt.Sprint(100_000_000+i*4_000_000),
			"Innodb_redo_log_uuid", "111", "Questions", fmt.Sprint(i*50)))
		rep.WriteString(vsTestSample("Uptime", fmt.Sprint(900+i), "Innodb_redo_log_uuid", "222", "Questions", fmt.Sprint(i*5),
			"Deprecated_use_i_s_processlist_last_timestamp", fmt.Sprint((epoch+int64(i))*1_000_000+250_000)))
		plist.WriteString(ts(i) + "*** 1. row ***\n")
		repStatus.WriteString(ts(i) + fmt.Sprintf("Source_Host: src1\nSource_Log_File: binlog.000003\nRead_Source_Log_Pos: %d\nRelay_Source_Log_File: binlog.000003\nReplica_IO_Running: Yes\nReplica_SQL_Running: Yes\nExec_Source_Log_Pos: %d\nSeconds_Behind_Source: 3\n",
			100_000_000+i*4_000_000-1_000_000, 100_000_000+i*1_000_000))
	}
	stamp := "2026_12_11_10_00_00-"
	a := caseTestWrite(t, dir, "src1-capture.tar.gz", map[string]string{stamp + "mysqladmin": src.String(), stamp + "processlist": plist.String(),
		stamp + "variables": "hostname\tsrc1\nserver_uuid\t11111111-1111-1111-1111-111111111111\n"})
	// The replica's capture has no per-second file with a TS line except the replica status.
	b := caseTestWrite(t, dir, "rep1-capture.tar.gz", map[string]string{stamp + "mysqladmin": rep.String(), stamp + "replica-status": repStatus.String(),
		stamp + "variables": "hostname\trep1\nserver_uuid\t22222222-2222-2222-2222-222222222222\nread_only\tON\n"})
	c := caseFromFiles(t, a, b)
	for _, it := range c.Items {
		if !it.Clock.Fixed || it.Clock.Offset != -7200 || it.Clock.Zone != "+02:00" {
			t.Errorf("%s: clock %+v (%s)", it.Name, it.Clock, it.Clock.How)
		}
		want := "TS lines"
		if strings.HasPrefix(it.Name, "rep1") {
			want = "Deprecated_use_i_s_processlist_last_timestamp"
		}
		if !strings.Contains(it.Clock.How, want) {
			t.Errorf("%s: clock fixed by %q, want %s", it.Name, it.Clock.How, want)
		}
	}
	out := caseRead(&c)
	var bytes *caseReading
	for i, r := range out.Readings {
		if strings.HasPrefix(r.ID, "bytes:") {
			bytes = &out.Readings[i]
		}
	}
	if bytes == nil || !strings.Contains(bytes.Title, "rep1 was 83 MiB of binary log behind src1") {
		t.Fatalf("bytes behind: %+v", bytes)
	}
	if !strings.Contains(bytes.Text, "Not yet received: 977 KiB") {
		t.Errorf("received against applied: %s", bytes.Text)
	}

	// The same node later, with another redo log UUID.
	var again strings.Builder
	for i := 0; i < 5; i++ {
		again.WriteString(vsTestSample("Uptime", fmt.Sprint(40+i), "Innodb_redo_log_uuid", "999", "Questions", fmt.Sprint(i)))
	}
	later := "2026_12_12_09_00_00-"
	d := caseTestWrite(t, dir, "rep1-later.tar.gz", map[string]string{later + "mysqladmin": again.String(),
		later + "variables": "hostname\trep1\nserver_uuid\t22222222-2222-2222-2222-222222222222\n"})
	c = caseFromFiles(t, b, d)
	out = caseRead(&c)
	rebuilt := false
	for _, r := range out.Readings {
		rebuilt = rebuilt || (strings.HasPrefix(r.ID, "datadir:") && strings.Contains(r.Text, "222") && strings.Contains(r.Text, "999"))
	}
	if !rebuilt {
		t.Errorf("a changed redo log UUID on one node should be said: %+v", out.Readings)
	}
}

// The error-log writes a capture saw are lines its node's log must have: found in the same
// second they tie the two; missing from a log that covers those seconds they are a conflict.
func TestCaseLogWriteAnchor(t *testing.T) {
	// The lab's replica that hit an apply error: the capture saw the log being written.
	c := caseFromFiles(t, "testdata/stalksummary/f-replica-write/sps-2.tar.gz", "testdata/stalksummary/f-replica-write/sps-2.log")
	var writes, agree int
	for _, it := range c.Items {
		writes += len(it.Facts.LogWrites)
	}
	for _, a := range c.Anchors {
		if a.Kind == "log-write" {
			agree++
			if a.Conflict {
				t.Errorf("the lab's own log and capture agree: %s", a.Note)
			}
		}
	}
	if writes == 0 || agree != 1 {
		t.Fatalf("%d error-log writes seen, %d log-write anchors: %+v", writes, agree, c.Anchors)
	}

	// A capture that saw two writes, and a log for the same host and the same minutes with
	// no line in those seconds.
	dir := t.TempDir()
	base := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	var st strings.Builder
	for i := 0; i < 20; i++ {
		w := base.Unix() + 3
		if i >= 12 {
			w = base.Unix() + 12
		}
		st.WriteString(vsTestSample("Uptime", fmt.Sprint(900+i), "Questions", fmt.Sprint(i), "Error_log_latest_write", fmt.Sprint(w*1_000_000+5)))
	}
	capt := caseTestWrite(t, dir, "db9-capture.tar.gz", map[string]string{"2026_12_11_10_00_00-mysqladmin": st.String(),
		"2026_12_11_10_00_00-processlist": fmt.Sprintf("TS %d.001 2026-12-11 10:00:00\n", base.Unix()),
		"2026_12_11_10_00_00-variables":   "hostname\tdb9\n"})
	var lg strings.Builder
	for _, sec := range []int{-60, 1, 7, 18, 90} {
		lg.WriteString(base.Add(time.Duration(sec)*time.Second).Format("2006-01-02T15:04:05.000000Z") + " 0 [Warning] [MY-010055] [Server] IP address '10.0.0.9' could not be resolved: Name or service not known\n")
	}
	logp := filepath.Join(dir, "db9.err")
	if err := os.WriteFile(logp, []byte(lg.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	c = caseFromFiles(t, capt, logp)
	conflict := false
	for _, a := range c.Anchors {
		conflict = conflict || (a.Kind == "log-write" && a.Conflict && strings.Contains(a.Note, "0 of the 1"))
	}
	if !conflict {
		for _, it := range c.Items {
			t.Logf("%s on %q medium %s writes %v own %d..%d clock %+v", it.Name, it.NodeID, it.Medium, it.Facts.LogWrites, it.Facts.OwnFrom, it.Facts.OwnTo, it.Clock)
		}
		t.Errorf("a log with no line in the seconds the capture saw it written is a conflict: %+v", c.Anchors)
	}
}
