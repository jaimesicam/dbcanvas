package main

import (
	"fmt"
	"strings"
	"testing"
)

// Semi-synchronous replication that switches off is critical, with the commits that went
// unacknowledged; acknowledged throughout is ok; installed and not enabled is not judged.
// The older plugin's names are read through their alias.
func TestStatusSemiSync(t *testing.T) {
	build := func(enabled string, f func(i int) (status string, yes, no, times int)) *vsModel {
		var b strings.Builder
		var y, n, tm int
		for i := 0; i < 30; i++ {
			st, dy, dn, dt := f(i)
			y, n, tm = y+dy, n+dn, tm+dt
			b.WriteString(vsTestSample("Uptime", fmt.Sprint(800+i), "Rpl_semi_sync_master_status", st, "Rpl_semi_sync_master_yes_tx", fmt.Sprint(y),
				"Rpl_semi_sync_master_no_tx", fmt.Sprint(n), "Rpl_semi_sync_master_no_times", fmt.Sprint(tm), "Rpl_semi_sync_master_clients", "2",
				"Rpl_semi_sync_master_tx_waits", fmt.Sprint(y), "Rpl_semi_sync_master_tx_wait_time", fmt.Sprint(y*300), "Com_insert", fmt.Sprint(y+n), "Questions", fmt.Sprint((y+n)*2)))
		}
		return vsTestModel(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": b.String(), "2026_12_11_10_00_00-variables": "rpl_semi_sync_master_enabled\t" + enabled + "\n"})
	}
	m := build("ON", func(i int) (string, int, int, int) {
		switch {
		case i == 12:
			return "OFF", 0, 3, 1
		case i > 12 && i < 20:
			return "OFF", 0, 5, 0
		}
		return "ON", 5, 0, 0
	})
	a := m.Advisors["semiSync"]
	if a.Level != vsCrit || !strings.Contains(a.Headline, "switched off 1 time(s)") || !strings.Contains(a.Headline, "38 commits were not acknowledged") {
		t.Errorf("fallback: %+v", a)
	}
	var titles []string
	for _, e := range m.Events {
		titles = append(titles, e.Title)
	}
	if all := strings.Join(titles, " | "); !strings.Contains(all, "Semi-synchronous replication switched off") || !strings.Contains(all, "Semi-sync on the source: OFF → ON") {
		t.Errorf("events: %s", all)
	}
	if m.status.Class("Rpl_semi_sync_master_no_tx") != "event" || len(m.status.Unknown()) != 0 {
		t.Errorf("the old names take the catalogue's classes: %v", m.status.Unknown())
	}
	m = build("ON", func(int) (string, int, int, int) { return "ON", 5, 0, 0 })
	if a := m.Advisors["semiSync"]; a.Level != vsOK || !strings.Contains(a.Headline, "waited 0.30 ms") {
		t.Errorf("acknowledged throughout: %+v", a)
	}
	m = build("ON", func(int) (string, int, int, int) { return "OFF", 0, 0, 0 })
	if a := m.Advisors["semiSync"]; a.Level != vsCrit || !strings.Contains(a.Headline, "OFF in every sample") {
		t.Errorf("enabled and never on: %+v", a)
	}
	m = build("OFF", func(int) (string, int, int, int) { return "OFF", 0, 0, 0 })
	if a, ok := m.Advisors["semiSync"]; ok {
		t.Errorf("installed and not enabled is not judged: %+v", a)
	}
}

// Group Replication's timings come out of its counters, flow control throttling is a
// warning, and logins delayed by connection_control are events.
func TestStatusGroupReplicationAndConnectionControl(t *testing.T) {
	build := func(fc string) *vsModel {
		var b strings.Builder
		for i := 0; i < 30; i++ {
			delayed := 0
			if i >= 10 {
				delayed = 4
			}
			b.WriteString(vsTestSample("Uptime", fmt.Sprint(800+i), "Gr_all_consensus_proposals_count", fmt.Sprint(i*4), "Gr_all_consensus_time_sum", fmt.Sprint(i*4*2500),
				"Gr_data_messages_sent_count", fmt.Sprint(i*10), "Gr_data_messages_sent_roundtrip_time_sum", fmt.Sprint(i*10*1200), "Gr_data_messages_sent_bytes_sum", fmt.Sprint(i*9000),
				"Gr_extended_consensus_count", "7", "group_replication_flow_control_active", fc, "Connection_control_delay_generated", fmt.Sprint(delayed), "Questions", fmt.Sprint(i*30)))
		}
		return vsTestModel(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": b.String(),
			"2026_12_11_10_00_00-variables": "group_replication_single_primary_mode\tON\ngroup_replication_group_name\taaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa\n"})
	}
	m := build("DISABLED")
	a := m.Advisors["groupReplication"]
	if a.Level != vsOK || !strings.Contains(a.Headline, "a consensus round took 2.50 ms") || !strings.Contains(a.Headline, "delivered to a majority in 1.20 ms") {
		t.Errorf("group replication: %+v", a)
	}
	found := false
	for _, e := range m.Events {
		found = found || strings.Contains(e.Title, "4 login(s) delayed after failed attempts")
	}
	if !found {
		t.Errorf("connection_control: %+v", m.Events)
	}
	if a := build("ACTIVE").Advisors["groupReplication"]; a.Level != vsWarn || !strings.Contains(a.Headline, "throttling in 30 sample(s)") {
		t.Errorf("flow control throttling: %+v", a)
	}
}

// A statement 8.0 lists under its old name and its new one is one marker.
func TestStatusRenamedMarkerOnce(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 6; i++ {
		n := 0
		if i >= 3 {
			n = 1
		}
		b.WriteString(vsTestSample("Uptime", fmt.Sprint(50+i), "Com_slave_stop", fmt.Sprint(n), "Com_replica_stop", fmt.Sprint(n), "Questions", fmt.Sprint(i)))
	}
	m := vsTestModel(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": b.String()})
	if len(m.Events) != 1 || m.Events[0].Title != "STOP REPLICA" {
		t.Errorf("want one STOP REPLICA marker: %+v", m.Events)
	}
}

// Two iterations that overlap keep each second once, and a restart between two iterations
// is a restart: neither is a counter going backwards. (Lab: pt-stalk --run-time=15 --sleep=14
// made the first; --run-time=12 --sleep=40 with a restart 18 s in made the second.)
func TestStatusOverlapAndRestartBetweenIterations(t *testing.T) {
	file := func(up0, q0, n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			b.WriteString(vsTestSample("Uptime", fmt.Sprint(up0+i), "Questions", fmt.Sprint(q0+i*70), "Com_select", fmt.Sprint(q0/2+i*30)))
		}
		return b.String()
	}
	// The second file starts in the last second of the first.
	m := vsTestModel(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": file(767, 1000, 15), "2026_12_11_10_00_14-mysqladmin": file(781, 1000+14*70-5, 8)})
	st := m.status
	if st.Overlap != 1 || st.N() != 22 {
		t.Fatalf("overlap %d, samples %d; want 1 and 22", st.Overlap, st.N())
	}
	if f := st.Facts(); f.SurpriseN != 0 || f.Overlap != 1 {
		t.Errorf("an overlap is not a counter going backwards: %+v", f)
	}
	if len(m.Capture.Restarts) != 0 {
		t.Errorf("an overlap is not a restart: %+v", m.Capture.Restarts)
	}
	// A restart between the iterations: Uptime starts again below the time that passed.
	m = vsTestModel(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": file(303, 1000, 12), "2026_12_11_10_00_40-mysqladmin": file(21, 51, 12)})
	st = m.status
	if st.Overlap != 0 || len(m.Capture.Restarts) != 1 || st.Facts().SurpriseN != 0 {
		t.Fatalf("restart between iterations: overlap %d restarts %+v surprises %d", st.Overlap, m.Capture.Restarts, st.Facts().SurpriseN)
	}
	for _, p := range m.Series["qps"].Points {
		if p.V["questions"] < 0 || p.V["questions"] > 200 {
			t.Errorf("a rate was taken across the restart: %+v", p)
		}
	}
}

// The families measured in the Percona Server 9.7.4 and MariaDB labs: the thread pool's
// queue wait is read from its text, a starved request is a warning, the thread cache is not
// read under the pool; the query cache throwing out most of what it stores is said; MyRocks
// rows are named beside InnoDB's; lost audit events and X Protocol statements are shown.
func TestStatusLabFamilies(t *testing.T) {
	var b strings.Builder
	cnt, sum := 100.0, 800.0
	for i := 0; i < 30; i++ {
		// Each second 100 requests wait 10 µs each, on top of 100 that waited 8 µs before.
		if i > 0 {
			cnt, sum = cnt+100, sum+1000
		}
		starved := 0
		if i >= 20 {
			starved = (i - 19) * 2
		}
		cached := 4
		if i == 10 {
			cached = 0
		}
		b.WriteString(vsTestSample("Uptime", fmt.Sprint(900+i), "Questions", fmt.Sprint(i*200), "Threadpool_threads", "9", "Threadpool_idle_threads", "7",
			"Threadpool_requests_waiting_in_queue", "0", "Threadpool_requests_waiting_in_hp_queue", "0", "Threadpool_requests_starved_in_queue", fmt.Sprint(starved),
			"Threadpool_average_queue_wait_us", fmt.Sprintf("avg: %.3f, min: 0.000, max: 160.000, dev: 1.000, cnt: %.0f", sum/cnt, cnt),
			"Threads_cached", fmt.Sprint(cached), "Threads_created", fmt.Sprint(9+i), "Connections", fmt.Sprint(i*20),
			"Mysqlx_stmt_execute_sql", fmt.Sprint(i*15), "Mysqlx_sessions_accepted", fmt.Sprint(i*5),
			"Audit_log_filter_events", fmt.Sprint(i*700), "Audit_log_filter_events_written", fmt.Sprint(i*90), "Audit_log_filter_events_lost", fmt.Sprint(i/25*3),
			"Qcache_hits", fmt.Sprint(i*14), "Qcache_inserts", fmt.Sprint(i*14), "Qcache_lowmem_prunes", fmt.Sprint(i*11), "Qcache_not_cached", "0", "Qcache_queries_in_cache", "77",
			"rocksdb_rows_read", fmt.Sprint(i*4000), "rocksdb_rows_inserted", fmt.Sprint(i*900), "rocksdb_rows_updated", fmt.Sprint(i*50), "rocksdb_rows_deleted", fmt.Sprint(i*50),
			"rocksdb_stall_micros", "0", "rocksdb_stall_total_stops", fmt.Sprint(i/28), "Innodb_rows_read", "5", "Innodb_rows_inserted", "0", "Innodb_rows_updated", "0", "Innodb_rows_deleted", "0"))
	}
	m := vsTestModel(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": b.String()})
	if u := m.status.Unknown(); len(u) != 0 {
		t.Errorf("unknown: %v", u)
	}
	tp := m.Series["threadPool"]
	if tp == nil || tp.Points[5].V["queueWaitUs"] != 10 || tp.Points[5].V["requests"] != 100 {
		t.Fatalf("thread pool queue wait of the second: %+v", tp)
	}
	if a := m.Advisors["threadPool"]; a.Level != vsWarn || !strings.Contains(a.Headline, "20 request(s) counted as starved") || !strings.Contains(a.Headline, "waited 10 µs") {
		t.Errorf("thread pool: %+v", a)
	}
	if a := m.Advisors["queryCache"]; a.Level != vsInfo || !strings.Contains(a.Headline, "406 hits, 406 results stored, 319 thrown out") {
		t.Errorf("query cache: %+v", a)
	}
	if a := m.Advisors["innodbRowOps"]; !strings.Contains(a.Headline, "MyRocks tables, not counted here: 4.0k rows read/s, 1.0k written/s") {
		t.Errorf("row operations name MyRocks: %+v", a)
	}
	if x := m.Series["xProtocol"]; x == nil || x.Points[3].V["sql"] != 15 || x.Points[3].V["sessions"] != 5 {
		t.Errorf("X Protocol: %+v", x)
	}
	if a := m.Series["auditLog"]; a == nil || a.Points[3].V["events"] != 700 || a.Points[3].V["written"] != 90 {
		t.Errorf("audit log: %+v", a)
	}
	var titles []string
	for _, e := range m.Events {
		titles = append(titles, e.Title)
	}
	all := strings.Join(titles, " | ")
	if a := m.Advisors["myRocks"]; a.Level != vsWarn || !strings.Contains(a.Headline, "1 stops") {
		t.Errorf("a MyRocks stop is a warning: %+v", a)
	}
	for _, want := range []string{"request(s) starved in the thread pool's queue", "3 audit event(s) lost", "MyRocks stopped writes ×1"} {
		if !strings.Contains(all, want) {
			t.Errorf("no event %q in: %s", want, all)
		}
	}
	if strings.Contains(all, "Thread cache empty") {
		t.Errorf("the thread cache is not read under the thread pool: %s", all)
	}
	if a, c, ok := vsPoolWait("avg: 7.822, min: 0.000, max: 1167.000, dev: 38.782, cnt: 3189"); !ok || a != 7.822 || c != 3189 {
		t.Errorf("vsPoolWait: %v %v %v", a, c, ok)
	}
}

// A saturated thread pool is judged by how long requests waited for a thread, across the
// gaps its own status samples have for the same reason; the starvation counter is not the
// signal (lab: 0 while requests waited a minute). MyRocks stalls name the limit that was hit.
func TestStatusThreadPoolSaturatedAndMyRocksStall(t *testing.T) {
	var b strings.Builder
	cnt, sum, up := 300.0, 3000.0, 900
	stops, slow, micros := 0, 0, 0
	for i := 0; i < 20; i++ {
		waiting := 0
		switch {
		case i == 8: // the sample that got through after a minute: 100 requests waited 12 s each
			up += 60
			cnt, sum, waiting = cnt+100, sum+100*12e6, 46
		case i > 0:
			up++
			cnt, sum = cnt+80, sum+80*60
		}
		if i >= 10 {
			stops, slow, micros = stops+2, slow+100, micros+500000
		}
		b.WriteString(vsTestSample("Uptime", fmt.Sprint(up), "Questions", fmt.Sprint(i*100), "Threadpool_threads", "4", "Threadpool_idle_threads", "3",
			"Threadpool_requests_waiting_in_queue", fmt.Sprint(waiting), "Threadpool_requests_waiting_in_hp_queue", "0", "Threadpool_requests_starved_in_queue", "0",
			"Threadpool_average_queue_wait_us", fmt.Sprintf("avg: %.3f, min: 0.000, max: %d, dev: 1.000, cnt: %.0f", sum/cnt, map[bool]int{false: 224, true: 60021602}[i >= 8], cnt),
			"rocksdb_rows_read", "0", "rocksdb_rows_inserted", fmt.Sprint(i*60000), "rocksdb_rows_updated", "0", "rocksdb_rows_deleted", "0",
			"rocksdb_stall_micros", fmt.Sprint(micros), "rocksdb_stall_total_stops", fmt.Sprint(stops), "rocksdb_stall_total_slowdowns", fmt.Sprint(slow),
			"rocksdb_stall_memtable_limit_stops", fmt.Sprint(stops), "rocksdb_stall_l0_file_count_limit_slowdowns", fmt.Sprint(slow)))
	}
	m := vsTestModel(t, map[string]string{"2026_12_11_10_00_00-mysqladmin": b.String(), "2026_12_11_10_00_00-variables": "thread_pool_max_threads\t4\n"})
	a := m.Advisors["threadPool"]
	if a.Level != vsCrit || !strings.Contains(a.Headline, "requests waited for a thread: 12.0 s on average for the 100") ||
		!strings.Contains(a.Headline, "up to 46 waiting at a sample") || !strings.Contains(a.Headline, "the longest wait since start-up rose to 60.0 s") ||
		!strings.Contains(a.Headline, "4 worker threads of at most 4 (thread_pool_max_threads)") {
		t.Errorf("saturated pool: %+v", a)
	}
	r := m.Advisors["myRocks"]
	if r.Level != vsWarn || !strings.Contains(r.Headline, "writers were held 5.0 s in total over 10 s (up to 500 ms in one second)") ||
		!strings.Contains(r.Headline, "20 stops at the memtable limit") || !strings.Contains(r.Headline, "1000 slowdowns at the level-0 file limit") {
		t.Errorf("MyRocks stall: %+v", r)
	}
	n := 0
	for _, e := range m.Events {
		if strings.HasPrefix(e.Title, "MyRocks stopped writes") {
			n++
			if e.Title != "MyRocks stopped writes ×20" {
				t.Errorf("the seconds of one stall are one event: %s", e.Title)
			}
		}
	}
	if n != 1 {
		t.Errorf("%d stop events, want 1", n)
	}
}
