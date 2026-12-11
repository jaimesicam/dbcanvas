package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// vsTestOwnSamples builds samples in which the collectors count themselves: one round a
// second, with what a round costs added to Questions and the other counters, plus the
// workload given for each second.
func vsTestOwnSamples(work []float64, innodbAt, rivalPolls int) string {
	var b strings.Builder
	q, sel, pl, es, ss, tmpd, rnd := 1000.0, 500.0, 10.0, 2.0, 12.0, 40.0, 90000.0
	const nVars = 9.0
	for i := 0; i <= len(work); i++ {
		if i > 0 {
			q += 70 + work[i-1]
			sel += 33 + work[i-1]/2
			pl += 1 + float64(rivalPolls)
			ss++
			tmpd += 2
			rnd += 2*nVars + 116
			if i == innodbAt {
				q, sel, es, ss, tmpd, rnd = q+22, sel+11, es+1, ss+1, tmpd+1, rnd+16
			}
		}
		b.WriteString(vsTestSample("Uptime", fmt.Sprint(5000+i), "Questions", fmt.Sprint(q), "Com_select", fmt.Sprint(sel),
			"Com_show_processlist", fmt.Sprint(pl), "Com_show_engine_status", fmt.Sprint(es), "Com_show_status", fmt.Sprint(ss),
			"Created_tmp_disk_tables", fmt.Sprint(tmpd), "Handler_read_rnd_next", fmt.Sprint(rnd), "Threads_running", "1"))
	}
	return b.String()
}

// The capture's own statements are taken off each sample, including the heavier second in
// which SHOW ENGINE INNODB STATUS also ran; what is left is the workload.
func TestStatusOwnLoadPerSample(t *testing.T) {
	work := []float64{0, 0, 100, 0, 40, 0}
	m, err := parsePtStalk(vsTestArchive(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": vsTestOwnSamples(work, 4, 0)}))
	if err != nil {
		t.Fatal(err)
	}
	qps := m.Series["qps"]
	if qps == nil || len(qps.Points) != len(work) {
		t.Fatalf("qps: %+v", qps)
	}
	for i, p := range qps.Points {
		if got := p.V["questionsNet"]; got != work[i] {
			t.Errorf("second %d: net questions %v, want %v (raw %v)", i+1, got, work[i], p.V["questions"])
		}
		if got := p.V["selectNet"]; got != work[i]/2 {
			t.Errorf("second %d: net selects %v, want %v", i+1, got, work[i]/2)
		}
	}
	if got := qps.Points[3].V["questions"]; got != 92 {
		t.Errorf("the InnoDB-status second counted %v questions, want 92", got)
	}
	for _, key := range []string{"tmpDiskTables", "handlerReadRndNext"} {
		for i, p := range m.Series[key].Points {
			if p.V["net"] != 0 {
				t.Errorf("%s second %d: net %v, want 0 (raw %v)", key, i+1, p.V["net"], p.V["perSec"])
			}
		}
	}
	if m.Capture.OwnQPS != 70 || !strings.Contains(m.Capture.OwnHow, "Com_show_processlist") {
		t.Errorf("own load: %v (%s)", m.Capture.OwnQPS, m.Capture.OwnHow)
	}
	if m.Capture.OtherPolling != 0 {
		t.Errorf("nothing else polls here: %v", m.Capture.OtherPolling)
	}
}

// A second process list every second is somebody else's: it is not taken off as the
// capture's own, and the capture says another monitor is polling.
func TestStatusOtherPolling(t *testing.T) {
	m, err := parsePtStalk(vsTestArchive(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": vsTestOwnSamples([]float64{0, 0, 0, 0, 0, 0}, 0, 2)}))
	if err != nil {
		t.Fatal(err)
	}
	if m.Capture.OwnQPS != 70 {
		t.Errorf("own load must stay one round a second: %v", m.Capture.OwnQPS)
	}
	if m.Capture.OtherPolling != 2 {
		t.Errorf("other polling = %v, want 2/s", m.Capture.OtherPolling)
	}
}

// With no process-list collector the rounds cannot be counted; a status loop's own calls
// are, and the page says the cost is an estimate.
func TestStatusOwnLoadStatusLoopOnly(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 5; i++ {
		b.WriteString(vsTestSample("Uptime", fmt.Sprint(100+i), "Questions", fmt.Sprint(50+i*11), "Com_show_status", fmt.Sprint(7+i)))
	}
	s := vsTestStatus(t, b.String())
	if got := s.OwnOf("Questions", 2); got != 1 {
		t.Errorf("one SHOW STATUS is one question: %v", got)
	}
	if _, net, _, ok := s.Delta(s.Col("Questions"), 2); !ok || net != 10 {
		t.Errorf("net questions = %v %v, want 10", net, ok)
	}
	if !strings.Contains(s.Own().How, "estimated") {
		t.Errorf("how: %s", s.Own().How)
	}
}

// Writes the three classic counters do not see are counted (D2), and the write-stall rule
// reads all of them: a server doing only INSERT ... SELECT that stops is a stall.
func TestStatusEveryWriteStatement(t *testing.T) {
	var b strings.Builder
	ins := 0
	for i := 0; i < 40; i++ {
		if i < 18 || i >= 24 {
			ins += 20
		}
		b.WriteString(vsTestSample("Uptime", fmt.Sprint(900+i), "Questions", fmt.Sprint(1000+i*25), "Com_insert_select", fmt.Sprint(ins),
			"Com_insert", "3", "Com_update", "0", "Com_delete", "0", "Com_select", "0"))
	}
	m, err := parsePtStalk(vsTestArchive(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": b.String()}))
	if err != nil {
		t.Fatal(err)
	}
	p := m.Series["qps"].Points[2]
	if p.V["write"] != 20 || p.V["writeOther"] != 20 || p.V["insert"] != 0 {
		t.Errorf("write statements: %+v", p.V)
	}
	v, ok := m.Advisors["writeStall"]
	if !ok || v.Level != vsCrit {
		t.Errorf("a stop of INSERT ... SELECT must be a write stall: %+v (held %+v)", v, m.Held)
	}
	if !strings.Contains(m.Advisors["qps"].Headline, "other writes") {
		t.Errorf("the mix must name the other writes: %s", m.Advisors["qps"].Headline)
	}
}

// The derived measures come out of the counters they are defined on.
func TestStatusDerivedMeasures(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 6; i++ {
		file := "binlog.000004"
		pos := 1000 + i*500
		if i >= 4 { // a rotation between sample 4 and 5
			file, pos = "binlog.000005", 200+(i-4)*500
		}
		b.WriteString(vsTestSample("Uptime", fmt.Sprint(300+i),
			"Binlog_cache_use", fmt.Sprint(i*8), "Handler_prepare", fmt.Sprint(i*16),
			"Innodb_rows_read", fmt.Sprint(i*5000), "Innodb_rows_inserted", fmt.Sprint(i*1), "Innodb_rows_updated", fmt.Sprint(i*1), "Innodb_rows_deleted", "0",
			"Innodb_row_lock_waits", fmt.Sprint(i*4), "Innodb_row_lock_time", fmt.Sprint(i*600),
			"Connections", fmt.Sprint(i*3), "Threads_created", fmt.Sprint(i*3), "Threads_cached", "0",
			"Binlog_snapshot_position", fmt.Sprint(pos), "Binlog_snapshot_file", file,
			"Handler_read_key", fmt.Sprint(i*90), "Handler_read_rnd_next", fmt.Sprint(i*10),
			"Queries", fmt.Sprint(i*30), "Questions", fmt.Sprint(i*20),
			"Created_tmp_tables", fmt.Sprint(i*10), "Created_tmp_disk_tables", fmt.Sprint(i*1), "TempTable_count_hit_max_ram", fmt.Sprint(i*1)))
	}
	m, err := parsePtStalk(vsTestArchive(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": b.String()}))
	if err != nil {
		t.Fatal(err)
	}
	at := func(key, metric string, k int) float64 {
		s := m.Series[key]
		if s == nil || k >= len(s.Points) {
			t.Fatalf("%s has no point %d: %+v", key, k, s)
		}
		return s.Points[k].V[metric]
	}
	for _, c := range []struct {
		key, metric string
		want        float64
	}{
		{"writeTrx", "perSec", 8}, {"rowsPerChange", "ratio", 2500}, {"rowLockWaits", "avgWaitMs", 150},
		{"connChurn", "connections", 3}, {"connChurn", "threadsCreated", 3}, {"binlogBytes", "perSec", 500},
		{"readPaths", "keyPct", 90}, {"storedStmts", "perSec", 10}, {"tmpTables", "spillPct", 20},
	} {
		if got := at(c.key, c.metric, 0); got != c.want {
			t.Errorf("%s.%s = %v, want %v", c.key, c.metric, got, c.want)
		}
	}
	// The rotation second has no binary-log rate (the position started again), and the
	// table says it was expected.
	if n := len(m.Series["binlogBytes"].Points); n != 4 {
		t.Errorf("binlog bytes/s has %d points, want 4 (5 pairs less the rotation)", n)
	}
	if len(m.status.Surprises) != 0 {
		t.Errorf("a rotation is no surprise: %+v", m.status.Surprises)
	}
}

// On a server where a round of collectors asks less than the measured round, the share is
// fitted to its own quiet seconds: an idle server still comes out at nothing, and the page
// says the round is another size.
func TestStatusOwnLoadFittedToTheServer(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 30; i++ {
		extra := 0
		if i >= 20 {
			extra = (i - 19) * 200 // load arrives in the last ten seconds
		}
		b.WriteString(vsTestSample("Uptime", fmt.Sprint(600+i), "Questions", fmt.Sprint(1000+i*52+extra), "Com_select", fmt.Sprint(i*20),
			"Com_show_processlist", fmt.Sprint(i), "Com_show_engine_status", "0", "Com_show_status", fmt.Sprint(i), "Threads_running", "1"))
	}
	m := vsTestModel(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": b.String()})
	qps := m.Series["qps"].Points
	if got := qps[5].V["questionsNet"]; got != 0 {
		t.Errorf("an idle second on a server whose round asks 52: net %v, want 0", got)
	}
	if got := qps[25].V["questionsNet"]; got != 200 {
		t.Errorf("a loaded second: net %v, want 200", got)
	}
	if m.Capture.OwnQPS != 52 || !strings.Contains(m.Capture.OwnHow, "asks about 52 statements") {
		t.Errorf("own load %v (%s)", m.Capture.OwnQPS, m.Capture.OwnHow)
	}
}

// No buffer-pool verdict is made from variables the file does not have.
func TestStatusNoVerdictFromAbsentVariables(t *testing.T) {
	m := vsTestModel(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": vsTestOwnSamples([]float64{50, 50, 50, 50, 50, 50, 50, 50}, 0, 0)})
	if m.Series["bufferPool"] != nil {
		t.Error("a buffer-pool series from a file with no buffer-pool variables")
	}
	for _, v := range m.Verdicts {
		if v.ID == "bufferPool" || v.ID == "pageCache" {
			t.Errorf("verdict %s from absent variables: %s", v.ID, v.Headline)
		}
	}
	if _, ok := m.Advisors["bufferPoolReads"]; ok {
		t.Error("a buffer-pool advisor from absent variables")
	}
}

// What is left after the capture's own statements is never fewer than the writes counted:
// the capture does not write. (Percona Server 8.0.46 lab: a round costs 52 there, a writer
// made every second read 67, and the fit took all 67 for the capture.)
func TestStatusNetQuestionsNotBelowTheWrites(t *testing.T) {
	raw, err := os.ReadFile("testdata/stalksummary/y-ps80-write/ps-01.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	m, err := parsePtStalk(raw)
	if err != nil {
		t.Fatal(err)
	}
	net, own := vsNetQPS(m)
	if net < 4 || net > 8 || own < 50 || own > 64 {
		t.Errorf("net %.1f, own %.1f; want about 5 and about 62", net, own)
	}
	for _, p := range m.Series["qps"].Points {
		if n, ok := p.V["questionsNet"]; ok && n < p.V["write"] {
			t.Errorf("net %.1f below the writes %.1f at %d", n, p.V["write"], p.T)
		}
	}
	// The idle capture of the same server is still nothing after its own.
	raw, _ = os.ReadFile("testdata/stalksummary/y-ps80-idle/ps-01.tar.gz")
	if m, err = parsePtStalk(raw); err != nil {
		t.Fatal(err)
	}
	if net, _ := vsNetQPS(m); net != 0 {
		t.Errorf("idle Percona Server 8.0: %.1f left after the capture's own", net)
	}
}
