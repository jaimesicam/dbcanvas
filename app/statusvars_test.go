package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// vsTestSample writes one SHOW GLOBAL STATUS sample the way mysqladmin prints it.
func vsTestSample(rows ...string) string {
	var b strings.Builder
	b.WriteString("+-----------------+----------+\n| Variable_name   | Value    |\n+-----------------+----------+\n")
	for i := 0; i+1 < len(rows); i += 2 {
		fmt.Fprintf(&b, "| %-40s | %-20s |\n", rows[i], rows[i+1])
	}
	b.WriteString("+-----------------+----------+\n\n")
	return b.String()
}

// vsTestStatus builds the table from one file's samples, stamped 2026-12-11 10:00:00.
func vsTestStatus(t *testing.T, samples ...string) *vsStatus {
	t.Helper()
	p, err := vsReadStatusPart(strings.NewReader(strings.Join(samples, "")), time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	return vsBuildStatus([]*vsStatPart{p})
}

// The catalogue loads, every entry has a known class, and the aliases point at names that
// are not themselves aliases.
func TestStatusCatalogue(t *testing.T) {
	cat := vsStatusCatalogue()
	if len(cat) < 600 {
		t.Fatalf("catalogue has %d variables", len(cat))
	}
	for name, v := range cat {
		if !vsStatusClasses[v.Class] {
			t.Errorf("%s has class %q", name, v.Class)
		}
		if v.Note == "" {
			t.Errorf("%s has no note", name)
		}
	}
	for old, to := range vsStatusAliases {
		if _, again := vsStatusAliases[to]; again {
			t.Errorf("alias %s points at %s, itself an alias", old, to)
		}
		// Where the catalogue has both names (the server lists both), they are one class.
		if a, ok := cat[old]; ok && a.Class != cat[to].Class {
			t.Errorf("%s is %s but %s is %s", old, a.Class, to, cat[to].Class)
		}
	}
	for name := range vsStatusFalls {
		if !vsStatusForward[cat[name].Class] {
			t.Errorf("%s is excused for falling but its class %q may fall anyway", name, cat[name].Class)
		}
	}
	if got := vsStatusClassOf("Com_show_slave_status"); got != "own" {
		t.Errorf("Com_show_slave_status through its alias is %q", got)
	}
	if got := vsStatusClassOf("No_such_variable"); got != "" {
		t.Errorf("an unknown variable has class %q", got)
	}
}

// The row reader accepts exactly what the pattern it replaces accepted.
func TestStatusRowMatchesPattern(t *testing.T) {
	re := regexp.MustCompile(`^\|\s*(\w+)\s*\|\s*([^|]*?)\s*\|$`)
	lines := []string{
		"| Uptime | 12 |", "|Uptime|12|", "| Uptime   |    |", "| Uptime | a b  c |", "| Variable_name | Value |",
		"+-----+-----+", "", "|", "||", "|||", "| | 1 |", "| a b | 1 |", "| a | b | c |", "| a | b", "a | b |",
		"| Ssl_cipher_list |  |", "| wsrep_evs_repl_latency | 0.0003/0.0006/0.0012/0.0002/9 |", "|\tUptime\t|\t5\t|", "| a-b | 1 |",
		"| Uptime | 12 | ", " | Uptime | 12 |", "| Uptime | 12 |\r", "| wsrep_incoming_addresses | 10.0.0.1:3306,10.0.0.2:3306 |",
	}
	// And every line of a real status file.
	if data, err := os.ReadFile("testdata/stalksummary/q-pxc/spx-1.tar.gz"); err == nil {
		if raw, ok := caseTarMemberN(data, "-mysqladmin", 4<<20); ok {
			sc := bufio.NewScanner(bytes.NewReader(raw))
			sc.Buffer(make([]byte, 1<<20), 1<<20)
			for sc.Scan() {
				lines = append(lines, sc.Text())
			}
		}
	}
	if len(lines) < 1000 {
		t.Logf("only %d lines checked (no corpus capture)", len(lines))
	}
	for _, l := range lines {
		want := re.FindStringSubmatch(l)
		name, val, ok := vsStatRow([]byte(l))
		if ok != (want != nil) || (ok && (string(name) != want[1] || string(val) != want[2])) {
			t.Fatalf("line %q: got %q %q %v, the pattern gives %q", l, name, val, ok, want)
		}
	}
}

// caseTarMemberN is caseTarMember with its own size limit, for tests.
func caseTarMemberN(data []byte, suffix string, limit int64) ([]byte, bool) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, false
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err != nil {
			return nil, false
		}
		if strings.Contains(h.Name, suffix) {
			b, _ := io.ReadAll(io.LimitReader(tr, limit))
			return b, true
		}
	}
}

// Numbers are numbers, text is kept by change, a value that never moves is kept once, and a
// variable missing from a sample is missing, not zero.
func TestStatusTypedTable(t *testing.T) {
	s := vsTestStatus(t,
		vsTestSample("Uptime", "100", "Questions", "10", "Max_used_connections", "7", "wsrep_local_state_comment", "Synced", "Ssl_cipher", "", "Late", "1"),
		vsTestSample("Uptime", "101", "Questions", "25", "Max_used_connections", "7", "wsrep_local_state_comment", "Synced", "Ssl_cipher", ""),
		vsTestSample("Uptime", "102", "Questions", "25", "Max_used_connections", "7", "wsrep_local_state_comment", "Donor/Desynced", "Ssl_cipher", "", "Mixed", "ON"),
		vsTestSample("Uptime", "103", "Questions", "31", "Max_used_connections", "7", "wsrep_local_state_comment", "Synced", "Ssl_cipher", "", "Mixed", "4"),
	)
	if s.N() != 4 || len(s.Names()) != 7 {
		t.Fatalf("%d samples, %d variables", s.N(), len(s.Names()))
	}
	if v, ok := s.Num("Questions", 3); !ok || v != 31 {
		t.Errorf("Questions at the last sample = %v %v", v, ok)
	}
	if c := s.Col("Max_used_connections"); !c.Constant() || c.num != nil {
		t.Error("a number that never moves is kept once")
	}
	if c := s.Col("Questions"); c.Constant() {
		t.Error("Questions moved")
	}
	c := s.Col("wsrep_local_state_comment")
	if len(c.text) != 3 {
		t.Errorf("text is kept by change: %d runs, want 3", len(c.text))
	}
	if v, ok := s.Text("wsrep_local_state_comment", 2); !ok || v != "Donor/Desynced" {
		t.Errorf("state at sample 3 = %q %v", v, ok)
	}
	if _, ok := s.Num("wsrep_local_state_comment", 0); ok {
		t.Error("text is not a number")
	}
	if v, ok := s.Text("Ssl_cipher", 3); !ok || v != "" || len(s.Col("Ssl_cipher").text) != 1 {
		t.Error("an empty value is kept, as text, once")
	}
	if _, ok := s.Num("Late", 1); ok {
		t.Error("a variable missing from a sample must read as missing")
	}
	if s.Val("Late", 1) != 0 || s.Val("Late", 0) != 1 {
		t.Error("Val reads 0 where the sample has no number")
	}
	// A variable that is text in one sample and a number in the next is both, each in its sample.
	if v, ok := s.Text("Mixed", 2); !ok || v != "ON" {
		t.Errorf("Mixed at sample 3 = %q %v", v, ok)
	}
	if v, ok := s.Num("Mixed", 3); !ok || v != 4 {
		t.Errorf("Mixed at sample 4 = %v %v", v, ok)
	}
	if _, ok := s.Text("Mixed", 3); ok {
		t.Error("Mixed at sample 4 is a number, not text")
	}
	f := s.Facts()
	if f.Samples != 4 || f.Variables != 7 || f.Text != 3 || f.Constant != 1 {
		t.Errorf("facts: %+v", f)
	}
}

// Uptime, not the count of samples, decides where a sample sits: a restart is marked and
// not differenced across, and a stalled second keeps its true width.
func TestStatusRetimeByUptime(t *testing.T) {
	s := vsTestStatus(t,
		vsTestSample("Uptime", "100", "Questions", "10"), vsTestSample("Uptime", "101", "Questions", "20"),
		vsTestSample("Uptime", "105", "Questions", "60"), vsTestSample("Uptime", "2", "Questions", "3"),
		vsTestSample("Uptime", "3", "Questions", "9"))
	t0 := s.T(0)
	for i, w := range []int64{0, 1, 5, 8, 9} {
		if s.T(i)-t0 != w {
			t.Errorf("sample %d at +%d, want +%d", i, s.T(i)-t0, w)
		}
	}
	if s.Gap(2) == 0 {
		t.Error("a 4 s step should be a gap")
	}
	if !s.Restart(3) || s.Restart(4) {
		t.Error("Uptime falling marks a restart, on the first sample after it only")
	}
	if _, ok := s.Pair(3); ok {
		t.Error("no counter may be differenced across a restart")
	}
	if len(s.Surprises) != 0 {
		t.Errorf("a counter starting again after a restart is no surprise: %+v", s.Surprises)
	}
	rs, ok := s.RateStats("Questions")
	if !ok || rs.N != 3 || rs.Total != 56 || rs.Peak != 10 {
		t.Errorf("rate stats: %+v %v", rs, ok)
	}
}

// Uptime_since_flush_status falling while Uptime rises is a reset of the counters: the pair
// of samples is void, the counter falling there is not a surprise, and the capture says so.
func TestStatusReset(t *testing.T) {
	smp := func(up, fl, q int) string {
		return vsTestSample("Uptime", fmt.Sprint(up), "Uptime_since_flush_status", fmt.Sprint(fl), "Questions", fmt.Sprint(q), "Threads_running", "2")
	}
	text := smp(500, 500, 1000) + smp(501, 501, 1100) + smp(502, 0, 40) + smp(503, 1, 140) + smp(504, 2, 240)
	s := vsTestStatus(t, text)
	if got := s.Resets(); len(got) != 1 || got[0] != 2 {
		t.Fatalf("resets at %v, want sample index 2", got)
	}
	if s.Restart(2) {
		t.Error("a reset is not a restart")
	}
	if _, ok := s.Pair(2); ok {
		t.Error("no counter may be differenced across a reset")
	}
	if len(s.Surprises) != 0 {
		t.Errorf("Questions falling at a reset is no surprise: %+v", s.Surprises)
	}
	rs, _ := s.RateStats("Questions")
	if rs.N != 3 || rs.Total != 300 || rs.Median != 100 {
		t.Errorf("rates must leave the reset out: %+v", rs)
	}

	// Through the whole page: no qps point at the reset, and the capture bar has it.
	m, err := parsePtStalk(vsTestArchive(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": text}))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Capture.Resets) != 1 || !strings.Contains(m.Capture.Resets[0].Note, "from 501 to 0") {
		t.Errorf("capture resets: %+v", m.Capture.Resets)
	}
	qps := m.Series["qps"]
	if qps == nil || len(qps.Points) != 3 {
		t.Fatalf("qps should have 3 points (4 pairs less the reset): %+v", qps)
	}
	for _, p := range qps.Points {
		if p.V["questions"] != 100 {
			t.Errorf("qps at %d = %v, want 100", p.T, p.V["questions"])
		}
	}
	if len(m.Capture.Restarts) != 0 {
		t.Errorf("no restart here: %+v", m.Capture.Restarts)
	}
}

// vsTestArchive packs members into a pt-stalk archive under host "db1".
func vsTestArchive(t *testing.T, members map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range members {
		_ = tw.WriteHeader(&tar.Header{Name: "ptstalk-db1/" + name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(body))
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

// A counter that goes backwards with no restart and no reset is reported; the two
// positions that fall by design (a rotation, no read view) are not.
func TestStatusSurprise(t *testing.T) {
	s := vsTestStatus(t,
		vsTestSample("Uptime", "10", "Questions", "500", "Binlog_snapshot_position", "9000", "Binlog_snapshot_file", "binlog.000007", "Innodb_oldest_view_low_limit_trx_id", "700", "Threads_running", "9"),
		vsTestSample("Uptime", "11", "Questions", "480", "Binlog_snapshot_position", "157", "Binlog_snapshot_file", "binlog.000008", "Innodb_oldest_view_low_limit_trx_id", "0", "Threads_running", "3"),
		vsTestSample("Uptime", "12", "Questions", "490", "Binlog_snapshot_position", "100", "Binlog_snapshot_file", "binlog.000008", "Innodb_oldest_view_low_limit_trx_id", "720", "Threads_running", "1"),
	)
	got := map[string]vsStatSurprise{}
	for _, x := range s.Surprises {
		got[x.Var] = x
	}
	if x, ok := got["Questions"]; !ok || x.Sample != 2 || x.From != 500 || x.To != 480 {
		t.Errorf("Questions falling must be reported: %+v", s.Surprises)
	}
	if x, ok := got["Binlog_snapshot_position"]; !ok || x.Sample != 3 {
		t.Errorf("a binlog position falling inside one file must be reported, the rotation not: %+v", s.Surprises)
	}
	if _, ok := got["Innodb_oldest_view_low_limit_trx_id"]; ok {
		t.Error("the oldest view reading 0 (none open) is not a surprise")
	}
	if _, ok := got["Threads_running"]; ok {
		t.Error("a level may fall")
	}
	if len(s.Surprises) != 2 {
		t.Errorf("want 2 surprises: %+v", s.Surprises)
	}
	if rs, _ := s.RateStats("Questions"); rs.N != 1 || rs.Total != 10 {
		t.Errorf("a fall is left out of the rate, not counted as zero: %+v", rs)
	}
}

// A variable the catalogue does not have is kept, classified from its samples, and listed.
func TestStatusUnknownVariables(t *testing.T) {
	s := vsTestStatus(t,
		vsTestSample("Uptime", "10", "Rocksdb_bytes_read", "100", "Rocksdb_block_cache_usage", "900", "Rocksdb_wal_dir", "/data/wal", "Rocksdb_num_levels", "7"),
		vsTestSample("Uptime", "11", "Rocksdb_bytes_read", "150", "Rocksdb_block_cache_usage", "850", "Rocksdb_wal_dir", "/data/wal", "Rocksdb_num_levels", "7"),
	)
	want := map[string]string{"Rocksdb_bytes_read": "rate", "Rocksdb_block_cache_usage": "level", "Rocksdb_wal_dir": "state", "Rocksdb_num_levels": "fact"}
	for name, cl := range want {
		c := s.Col(name)
		if c == nil || c.Known || c.Class != cl {
			t.Errorf("%s: %+v, want unknown and %s", name, c, cl)
		}
	}
	if c := s.Col("Uptime"); !c.Known || c.Class != "clock" {
		t.Errorf("Uptime: %+v", c)
	}
	if got := s.Unknown(); len(got) != 4 || got[0] != "Rocksdb_block_cache_usage" {
		t.Errorf("unknown: %v", got)
	}
	if len(s.Surprises) != 0 {
		t.Errorf("an unknown variable is never judged: %+v", s.Surprises)
	}
	if f := s.Facts(); f.UnknownN != 4 {
		t.Errorf("facts: %+v", f)
	}
}

// An older server's name is found by the name the catalogue has, and takes its class.
func TestStatusAliases(t *testing.T) {
	s := vsTestStatus(t,
		vsTestSample("Uptime", "10", "Com_show_slave_status", "4", "Rpl_semi_sync_master_clients", "2"),
		vsTestSample("Uptime", "11", "Com_show_slave_status", "5", "Rpl_semi_sync_master_clients", "2"))
	if v, ok := s.Num("Com_show_replica_status", 1); !ok || v != 5 {
		t.Errorf("Com_show_replica_status through its old name = %v %v", v, ok)
	}
	if c := s.Col("Com_show_slave_status"); !c.Known || c.Class != "own" {
		t.Errorf("the old name takes the catalogue's class: %+v", c)
	}
	if v := s.Val("Rpl_semi_sync_source_clients", 1); v != 2 {
		t.Errorf("Rpl_semi_sync_source_clients through the older plugin's name = %v", v)
	}
	// The older semi-sync plugin's names take the catalogue's entries for the new ones.
	if c := s.Col("Rpl_semi_sync_master_clients"); !c.Known || c.Class != "level" {
		t.Errorf("the old plugin's name takes the catalogue's class: %+v", c)
	}
	if got := s.Unknown(); len(got) != 0 {
		t.Errorf("nothing here is unknown: %v", got)
	}
	// With both names in the file, each keeps its own column.
	s = vsTestStatus(t, vsTestSample("Uptime", "10", "Replica_open_temp_tables", "3", "Slave_open_temp_tables", "3"))
	if len(s.Names()) != 3 || s.Val("Replica_open_temp_tables", 0) != 3 {
		t.Errorf("both names kept: %v", s.Names())
	}
}

// Iterations arrive in the archive's order, not in time order; the table is in time order,
// and the wait between two iterations is not a rate.
func TestStatusIterationsOutOfOrder(t *testing.T) {
	day := func(h, m, s int) time.Time { return time.Date(2026, 12, 11, h, m, s, 0, time.UTC) }
	later, _ := vsReadStatusPart(strings.NewReader(
		vsTestSample("Uptime", "160", "Questions", "900", "wsrep_local_state_comment", "Synced", "OnlyLater", "5")+
			vsTestSample("Uptime", "161", "Questions", "950", "wsrep_local_state_comment", "Synced", "OnlyLater", "6")), day(10, 1, 0))
	first, _ := vsReadStatusPart(strings.NewReader(
		vsTestSample("Uptime", "100", "Questions", "10", "wsrep_local_state_comment", "Synced")+
			vsTestSample("Uptime", "101", "Questions", "20", "wsrep_local_state_comment", "Synced")+
			vsTestSample("Uptime", "102", "Questions", "40", "wsrep_local_state_comment", "Joined")), day(10, 0, 0))
	s := vsBuildStatus([]*vsStatPart{later, first})
	if s.N() != 5 || s.Files != 2 {
		t.Fatalf("%d samples from %d files", s.N(), s.Files)
	}
	want := []float64{10, 20, 40, 900, 950}
	for i, w := range want {
		if v := s.Val("Questions", i); v != w {
			t.Errorf("Questions[%d] = %v, want %v", i, v, w)
		}
	}
	if !s.First(0) || !s.First(3) || s.First(4) {
		t.Error("the first sample of each file is marked")
	}
	if s.T(3) != day(10, 1, 0).Unix() {
		t.Error("the second file keeps the clock of its own name")
	}
	if _, ok := s.Pair(3); ok {
		t.Error("the wait between iterations is not a rate")
	}
	if _, ok := s.Num("OnlyLater", 1); ok {
		t.Error("a variable only the later file has is missing from the earlier samples")
	}
	if v, ok := s.Num("OnlyLater", 4); !ok || v != 6 {
		t.Errorf("OnlyLater at the last sample = %v %v", v, ok)
	}
	c := s.Col("wsrep_local_state_comment")
	if len(c.text) != 3 || c.text[2].from != 3 || c.text[2].to != 4 {
		t.Errorf("text runs across files: %+v", c.text)
	}
	rs, _ := s.RateStats("Questions")
	if rs.N != 3 || rs.Total != 940 {
		t.Errorf("three seconds measured; the total spans the wait: %+v", rs)
	}
}

// vsRepeat reads the same block n times.
type vsRepeat struct {
	block []byte
	n     int
	off   int
}

func (r *vsRepeat) Read(p []byte) (int, error) {
	if r.n == 0 {
		return 0, io.EOF
	}
	k := copy(p, r.block[r.off:])
	if r.off += k; r.off == len(r.block) {
		r.off, r.n = 0, r.n-1
	}
	return k, nil
}

// A status file larger than the limit on other members is read to its end.
func TestStatusPastMemberLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("writes 70 MB through gzip")
	}
	var rows []string
	for i := 0; i < 400; i++ {
		rows = append(rows, fmt.Sprintf("Com_filler_%03d", i), strings.Repeat("7", 200))
	}
	block := []byte(vsTestSample(append([]string{"Uptime_marker", "1"}, rows...)...))
	n := int(vsMemberLimit/int64(len(block))) + 40
	size := int64(len(block)) * int64(n)
	var buf bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "ptstalk-db1/2026_12_11_10_00_00-mysqladmin", Mode: 0o644, Size: size, Typeflag: tar.TypeReg})
	if _, err := io.Copy(tw, &vsRepeat{block: block, n: n}); err != nil {
		t.Fatal(err)
	}
	tw.Close()
	gz.Close()
	if size <= vsMemberLimit {
		t.Fatalf("test file is %d bytes, not past the limit", size)
	}
	m, err := parsePtStalk(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if m.status.N() != n {
		t.Errorf("%d samples read of %d", m.status.N(), n)
	}
	if len(m.Capture.Clipped) != 0 {
		t.Errorf("nothing should be read in part: %v", m.Capture.Clipped)
	}
	if m.status.Bytes != size {
		t.Errorf("read %d bytes of %d", m.status.Bytes, size)
	}
}

// An archive cut inside the status file still gives the samples before the cut.
func TestStatusArchiveCut(t *testing.T) {
	var text strings.Builder
	for i := 0; i < 30; i++ {
		text.WriteString(vsTestSample("Uptime", fmt.Sprint(100+i), "Questions", fmt.Sprint(i*i*7919%1000+i*1000), "Pad", strings.Repeat(fmt.Sprint(i*7919%97), 40)))
	}
	whole := vsTestArchive(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": text.String()})
	m, err := parsePtStalk(whole[:len(whole)*2/3])
	if err != nil {
		t.Fatal(err)
	}
	if n := m.status.N(); n == 0 || n >= 30 {
		t.Errorf("%d samples from a cut archive, want some but not all", n)
	}
	if m.Capture.ArchiveCut == "" && len(m.Capture.Clipped) == 0 {
		t.Error("the capture must say the archive ended early")
	}
}

// The table the Status tab gets: a number per sample, one for a constant, text as runs, and
// the samples nothing may be differenced across.
func TestStatusTableForThePage(t *testing.T) {
	s := vsTestStatus(t,
		vsTestSample("Uptime", "100", "Uptime_since_flush_status", "100", "Questions", "10", "Max_used_connections", "7", "wsrep_local_state_comment", "Synced", "Late", "1"),
		vsTestSample("Uptime", "101", "Uptime_since_flush_status", "0", "Questions", "2", "Max_used_connections", "7", "wsrep_local_state_comment", "Joined"),
		vsTestSample("Uptime", "102", "Uptime_since_flush_status", "1", "Questions", "9", "Max_used_connections", "7", "wsrep_local_state_comment", "Joined"))
	tb := s.Table()
	if len(tb.T) != 3 || len(tb.Vars) != 6 || len(tb.Void) != 1 || tb.Void[0] != 1 {
		t.Fatalf("table: %d samples, %d variables, void %v", len(tb.T), len(tb.Vars), tb.Void)
	}
	by := map[string]vsStatusVarJ{}
	for _, v := range tb.Vars {
		by[v.Name] = v
	}
	if v := by["Max_used_connections"]; v.Const == nil || *v.Const != 7 || v.V != nil {
		t.Errorf("a constant is sent once: %+v", v)
	}
	if v := by["Questions"]; len(v.V) != 3 || *v.V[2] != 9 || v.Class != "rate" {
		t.Errorf("Questions: %+v", v)
	}
	if v := by["Late"]; len(v.V) != 3 || v.V[1] != nil || !v.Unknown {
		t.Errorf("a missing sample is null, and an unknown variable is marked: %+v", v)
	}
	if v := by["wsrep_local_state_comment"]; len(v.S) != 2 || v.S[1][2] != "Joined" {
		t.Errorf("text runs: %+v", v)
	}
	if c := vsCatalogueJSON(); len(c["variables"].(map[string]map[string]string)) < 600 || c["classes"] == nil {
		t.Error("the catalogue for the page")
	}
}
