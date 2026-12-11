package main

import (
	"fmt"
	"strings"
	"testing"
)

func vsTestModel(t *testing.T, members map[string]string) *vsModel {
	t.Helper()
	m, err := parsePtStalk(vsTestArchive(t, members))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// Redo is judged every second against InnoDB's own limit: three seconds above 90% is
// critical, any above 75% a warning, and the page says what it measured against.
func TestStatusRedoEverySecond(t *testing.T) {
	build := func(pcts []float64) *vsModel {
		var b strings.Builder
		for i, p := range pcts {
			b.WriteString(vsTestSample("Uptime", fmt.Sprint(4000+i), "Innodb_checkpoint_age", fmt.Sprint(p*1e6), "Innodb_checkpoint_max_age", "100000000",
				"Innodb_os_log_written", fmt.Sprint(i*5000000)))
		}
		return vsTestModel(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": b.String()})
	}
	flat := make([]float64, 30)
	for i := range flat {
		flat[i] = 20
	}
	peaks := func(at map[int]float64) []float64 {
		out := append([]float64{}, flat...)
		for i, v := range at {
			out[i] = v
		}
		return out
	}
	for _, c := range []struct {
		name string
		pcts []float64
		want string
	}{
		{"quiet", flat, vsOK},
		{"one second at the limit", peaks(map[int]float64{10: 96}), vsWarn},
		{"above 75", peaks(map[int]float64{10: 80, 11: 82}), vsWarn},
		{"three seconds above 90", peaks(map[int]float64{5: 93, 12: 99, 20: 91}), vsCrit},
	} {
		m := build(c.pcts)
		a := m.Advisors["checkpointAge"]
		if a.Level != c.want {
			t.Errorf("%s: advisor %s, want %s (%s)", c.name, a.Level, c.want, a.Headline)
		}
		var v *vsVerdict
		for i := range m.Verdicts {
			if m.Verdicts[i].ID == "redo" {
				v = &m.Verdicts[i]
			}
		}
		if v == nil || v.Level != c.want {
			t.Errorf("%s: verdict %+v, want %s", c.name, v, c.want)
		}
		if !strings.Contains(m.RedoBasis, "Innodb_checkpoint_max_age") {
			t.Errorf("basis: %s", m.RedoBasis)
		}
		if c.want != vsOK && (len(a.Cites) == 0 || a.Confidence != "measured") {
			t.Errorf("%s: a redo finding cites its counters and is measured: %+v", c.name, a)
		}
	}
	// Without Percona's counters: redo in use against the capacity, and the page says so.
	var b strings.Builder
	for i := 0; i < 25; i++ {
		b.WriteString(vsTestSample("Uptime", fmt.Sprint(100+i), "Innodb_redo_log_logical_size", "95000000", "Innodb_redo_log_capacity_resized", "100000000"))
	}
	m := vsTestModel(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": b.String()})
	if m.Advisors["checkpointAge"].Level != vsCrit || !strings.Contains(m.RedoBasis, "capacity") {
		t.Errorf("redo from the capacity: %+v (%s)", m.Advisors["checkpointAge"], m.RedoBasis)
	}
}

// Threads waiting for a free page, a read view that never closes, and I/O in flight.
func TestStatusInnodbPressure(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 60; i++ {
		b.WriteString(vsTestSample("Uptime", fmt.Sprint(9000+i),
			"Innodb_buffer_pool_wait_free", fmt.Sprint(i*150), "Innodb_buffer_pool_pages_made_young", fmt.Sprint(i*100), "Innodb_buffer_pool_pages_made_not_young", fmt.Sprint(i*9000),
			"Innodb_max_trx_id", fmt.Sprint(500000+i*400), "Innodb_purge_trx_id", "480000", "Innodb_oldest_view_low_limit_trx_id", "480001",
			"Innodb_data_pending_reads", "9", "Innodb_data_pending_writes", "2", "Innodb_data_pending_fsyncs", "0", "Innodb_os_log_pending_fsyncs", "1"))
	}
	m := vsTestModel(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": b.String()})
	if a := m.Advisors["bufferPoolPressure"]; a.Level != vsWarn || !strings.Contains(a.Action, "scans") {
		t.Errorf("150 waits a second for a free page, with pages passed over: %+v", a)
	}
	if a := m.Advisors["purgeLag"]; a.Level != vsWarn || !strings.Contains(a.Headline, "read view stayed open") {
		t.Errorf("a read view open for the whole capture holds purge: %+v", a)
	}
	if a := m.Advisors["ioPending"]; a.Level != vsInfo {
		t.Errorf("12 in flight in every sample: %+v", a)
	}
	// And none of it on a server at rest.
	b.Reset()
	for i := 0; i < 60; i++ {
		b.WriteString(vsTestSample("Uptime", fmt.Sprint(9000+i), "Innodb_buffer_pool_wait_free", "40", "Innodb_max_trx_id", fmt.Sprint(500000+i*400), "Innodb_purge_trx_id", fmt.Sprint(500000+i*400-3),
			"Innodb_oldest_view_low_limit_trx_id", "0", "Innodb_data_pending_reads", "0", "Innodb_os_log_pending_fsyncs", "1"))
	}
	m = vsTestModel(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": b.String()})
	for _, k := range []string{"bufferPoolPressure", "purgeLag", "ioPending"} {
		if a, ok := m.Advisors[k]; !ok || a.Level != vsOK {
			t.Errorf("%s on a server at rest: %+v", k, a)
		}
	}
}

// A large transaction is an event with its size, on the source (the binary log grows) and
// on a replica (the bytes arrive); a replica that then reads thousands of rows per row it
// changes is applying by scanning.
func TestStatusLargeTransactionAndApplyScan(t *testing.T) {
	var b strings.Builder
	recv, pos, read, upd := 1000.0, 1000.0, 0.0, 0.0
	for i := 0; i < 50; i++ {
		recv += 2000
		if i == 5 {
			recv += 80 << 20
		}
		if i == 40 {
			pos += 81 << 20
		}
		if i > 5 && i <= 40 {
			read += 3_000_000
			upd += 900
		}
		b.WriteString(vsTestSample("Uptime", fmt.Sprint(700+i), "Bytes_received", fmt.Sprint(recv), "Binlog_snapshot_position", fmt.Sprint(pos), "Binlog_snapshot_file", "binlog.000002",
			"Binlog_cache_disk_use", fmt.Sprint(map[bool]int{true: 1, false: 0}[i >= 40]), "Innodb_rows_read", fmt.Sprint(read), "Innodb_rows_updated", fmt.Sprint(upd),
			"Innodb_rows_inserted", "0", "Innodb_rows_deleted", "0", "Questions", fmt.Sprint(i), "Com_select", "0"))
	}
	m := vsTestModel(t, map[string]string{
		"2026_12_11_10_00_00-mysqladmin":     b.String(),
		"2026_12_11_10_00_00-variables":      "read_only\tON\n",
		"2026_12_11_10_00_00-replica-status": "Replica_IO_Running: Yes\nReplica_SQL_Running: Yes\nSeconds_Behind_Source: 40\nSource_Host: src\n",
	})
	if m.Capture.Role != "replica" {
		t.Fatalf("role %q", m.Capture.Role)
	}
	var titles []string
	for _, e := range m.Events {
		if e.Kind == "size" {
			titles = append(titles, fmt.Sprintf("%d %s", e.Sample, e.Title))
		}
	}
	if len(titles) != 2 || !strings.Contains(titles[0], "6 Large transaction received: 80 MiB") || !strings.Contains(titles[1], "41 Large transaction written: 81 MiB") {
		t.Errorf("large-transaction events: %v", titles)
	}
	a := m.Advisors["applyScan"]
	if a.Level != vsWarn && a.Level != vsCrit {
		t.Errorf("3,333 rows read per row changed on a replica: %+v", a)
	}
	if !strings.Contains(a.Headline, "3.3k rows read for every row changed") {
		t.Errorf("headline: %s", a.Headline)
	}
}

// TLS handshakes that begin and do not finish are events and are said beside the failed
// connects; flushing is put against innodb_io_capacity_max, and at its ceiling while redo
// fills it is a warning; the seconds left to the redo limit are said.
func TestStatusTLSFlushingAndRedoETA(t *testing.T) {
	var b strings.Builder
	acc, fin, flushed := 0, 0, 0
	for i := 0; i < 40; i++ {
		acc, fin = acc+2, fin+2
		if i >= 10 && i < 14 {
			acc += 3 // three a second begin and never finish
		}
		flushed += 1950
		age := 40_000_000 + i*1_000_000 // rising a megabyte a second toward 100 MB
		b.WriteString(vsTestSample("Uptime", fmt.Sprint(300+i), "Ssl_accepts", fmt.Sprint(acc), "Ssl_finished_accepts", fmt.Sprint(fin),
			"Innodb_buffer_pool_pages_flushed", fmt.Sprint(flushed), "Innodb_checkpoint_age", fmt.Sprint(age), "Innodb_checkpoint_max_age", "100000000",
			"Aborted_connects", fmt.Sprint(acc-fin), "Aborted_clients", "0", "Questions", fmt.Sprint(i*10)))
	}
	m := vsTestModel(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": b.String(), "2026_12_11_10_00_00-variables": "innodb_io_capacity_max\t2000\n"})
	failed := 0.0
	for _, e := range m.Events {
		if strings.Contains(e.Title, "TLS handshake(s) failed") {
			failed += e.N
		}
	}
	if failed != 12 {
		t.Errorf("12 handshakes failed, events say %v: %+v", failed, m.Events)
	}
	if a := m.Advisors["abortedConns"]; !strings.Contains(a.Headline, "12 TLS handshakes failed") {
		t.Errorf("aborted connections: %s", a.Headline)
	}
	fl := m.Advisors["flushing"]
	if fl.Level != vsWarn || !strings.Contains(fl.Headline, "98% of innodb_io_capacity_max") {
		t.Errorf("flushing at its ceiling while redo fills: %+v", fl)
	}
	redo := m.Advisors["checkpointAge"]
	if redo.Level != vsWarn || !strings.Contains(redo.Headline, "the limit was") {
		t.Errorf("redo with its seconds to the limit: %+v", redo)
	}
}

// Flushing far past innodb_io_capacity_max is not paced flushing: the redo log is full and
// InnoDB flushes as fast as it can. The finding takes the redo finding's level and does not
// advise raising the ceiling. (Lab: 4,800 pages a second against a ceiling of 100.)
func TestStatusFlushingPastItsCeiling(t *testing.T) {
	var b strings.Builder
	flushed := 0
	for i := 0; i < 40; i++ {
		age := 99_000_000
		if i < 5 {
			age = 1_000_000
		} else {
			flushed += 4800
		}
		b.WriteString(vsTestSample("Uptime", fmt.Sprint(300+i), "Innodb_buffer_pool_pages_flushed", fmt.Sprint(flushed),
			"Innodb_checkpoint_age", fmt.Sprint(age), "Innodb_checkpoint_max_age", "100000000", "Questions", fmt.Sprint(i*10)))
	}
	m := vsTestModel(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": b.String(), "2026_12_11_10_00_00-variables": "innodb_io_capacity_max\t100\n"})
	fl := m.Advisors["flushing"]
	if fl.Level != vsCrit || !strings.Contains(fl.Headline, "4.8k pages/s flushed in 35 of 39 s, 48 times innodb_io_capacity_max (100)") {
		t.Errorf("flushing past its ceiling: %+v", fl)
	}
	if strings.Contains(fl.Action, "raise innodb_io_capacity_max") || !strings.Contains(fl.Action, "innodb_redo_log_capacity") {
		t.Errorf("the advice is room for the redo log, not a higher ceiling: %s", fl.Action)
	}
}
