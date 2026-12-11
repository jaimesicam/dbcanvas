// Families of status variables that only some setups have: semi-synchronous replication,
// Group Replication, the connection_control plugin. Each was measured in a lab of its own
// (MySQL 8.0.46 replication, Percona Server 8.4.13 Group Replication) before a rule read it.
package main

import (
	"fmt"
	"math"
	"strings"
)

// deriveFamilyMeasures builds the series and events of the families a capture has.
func deriveFamilyMeasures(m *vsModel, st *vsStatus) {
	n := st.N()
	if n < 2 {
		return
	}
	col := st.Col
	delta := func(c *vsStatCol, i int) (float64, float64, bool) {
		raw, _, dt, ok := st.Delta(c, i)
		return raw, dt, ok
	}
	ev := func(i int, kind, v, title, detail, level string, count float64) {
		m.Events = append(m.Events, vsEvent{T: st.T(i), Sample: i + 1, Kind: kind, Var: v, Title: title, Detail: detail, Level: level, N: count})
	}
	textChange := func(name string, f func(i int, from, to string)) {
		c := col(name)
		if c == nil || len(c.text) < 2 {
			return
		}
		for i := 1; i < n; i++ {
			a, okA := c.textAt(i - 1)
			b, okB := c.textAt(i)
			if okA && okB && a != b {
				f(i, a, b)
			}
		}
	}

	// Semi-synchronous replication, the source's side. The names are the 8.0.26+ plugin's;
	// the older plugin's Rpl_semi_sync_master_* are found through their alias.
	if yes := col("Rpl_semi_sync_source_yes_tx"); yes != nil {
		s := &vsSeries{Metrics: []string{"acked", "notAcked", "avgWaitMs", "clients"}, Unit: "/s",
			src: map[string]string{"acked": "Rpl_semi_sync_source_yes_tx", "notAcked": "Rpl_semi_sync_source_no_tx"}}
		no, waits, waitT, clients := col("Rpl_semi_sync_source_no_tx"), col("Rpl_semi_sync_source_tx_waits"), col("Rpl_semi_sync_source_tx_wait_time"), col("Rpl_semi_sync_source_clients")
		for i := 1; i < n; i++ {
			y, dt, ok := delta(yes, i)
			if !ok {
				continue
			}
			v := map[string]float64{"acked": y / dt, "clients": clients.val(i)}
			if x, _, ok := delta(no, i); ok {
				v["notAcked"] = x / dt
			}
			w, _, okW := delta(waits, i)
			wt, _, okT := delta(waitT, i)
			if okW && okT && w > 0 {
				v["avgWaitMs"] = math.Round(wt/w/10) / 100
			}
			s.Points = append(s.Points, vsPoint{T: st.T(i), V: v})
		}
		if len(s.Points) > 1 {
			m.Series["semiSync"] = s
			m.Available["semiSync"] = true
		}
		times := col("Rpl_semi_sync_source_no_times")
		for i := 1; i < n; i++ {
			if d, _, ok := delta(times, i); ok && d > 0 {
				ev(i, "replication", "Rpl_semi_sync_source_no_times", "Semi-synchronous replication switched off: no replica acknowledged in time",
					"The source waited rpl_semi_sync_source_timeout for an acknowledgement, got none, and went on committing asynchronously. Commits from here until it switches back are on this server only when they return to the client.", vsCrit, d)
			}
		}
		textChange("Rpl_semi_sync_source_status", func(i int, from, to string) {
			lvl := vsCrit
			if to == "ON" {
				lvl = ""
			}
			ev(i, "replication", "Rpl_semi_sync_source_status", "Semi-sync on the source: "+from+" → "+to, "", lvl, 0)
		})
	}
	textChange("Rpl_semi_sync_replica_status", func(i int, from, to string) {
		lvl := vsWarn
		if to == "ON" {
			lvl = ""
		}
		ev(i, "replication", "Rpl_semi_sync_replica_status", "Semi-sync on this replica: "+from+" → "+to,
			"OFF: this replica's receiver is not connected as a semi-synchronous replica, so it acknowledges nothing. With every replica OFF the source falls back to asynchronous commits after its timeout.", lvl, 0)
	})

	// connection_control: logins being delayed after failed attempts.
	if c := col("Connection_control_delay_generated"); c != nil {
		for i := 1; i < n; i++ {
			if d, _, ok := delta(c, i); ok && d > 0 {
				ev(i, "connections", "Connection_control_delay_generated", fmt.Sprintf("%.0f login(s) delayed after failed attempts", d),
					"The connection_control plugin is throttling a client that keeps failing to log in: a wrong password in an application's configuration, or somebody guessing. The error log (log_error_verbosity=3) has the account and host.", vsWarn, d)
			}
		}
	}

	// Group Replication: how long consensus and a transaction's delivery took, per second.
	if props := col("Gr_all_consensus_proposals_count"); props != nil {
		s := &vsSeries{Metrics: []string{"consensusMs", "deliveryMs", "dataBytes", "transactions"}, Unit: "ms"}
		ptime, dcount, dtime, dbytes := col("Gr_all_consensus_time_sum"), col("Gr_data_messages_sent_count"), col("Gr_data_messages_sent_roundtrip_time_sum"), col("Gr_data_messages_sent_bytes_sum")
		for i := 1; i < n; i++ {
			p, dt, ok := delta(props, i)
			if !ok {
				continue
			}
			v := map[string]float64{}
			if t, _, ok := delta(ptime, i); ok && p > 0 {
				v["consensusMs"] = math.Round(t/p/10) / 100
			}
			if c, _, ok := delta(dcount, i); ok {
				v["transactions"] = c / dt
				if t, _, ok := delta(dtime, i); ok && c > 0 {
					v["deliveryMs"] = math.Round(t/c/10) / 100
				}
			}
			if b, _, ok := delta(dbytes, i); ok {
				v["dataBytes"] = b / dt
			}
			s.Points = append(s.Points, vsPoint{T: st.T(i), V: v})
		}
		if len(s.Points) > 1 {
			m.Series["groupRepl"] = s
			m.Available["groupRepl"] = true
		}
		ext := col("Gr_extended_consensus_count")
		for i := 1; i < n; i++ {
			if d, _, ok := delta(ext, i); ok && d > 0 {
				ev(i, "replication", "Gr_extended_consensus_count", fmt.Sprintf("Group consensus needed all three phases ×%.0f", d),
					"A member was slow to answer a proposal, or the network was. Sustained, it is a member or a link holding the group back.", "", d)
			}
		}
	}

	deriveLabFamilies(m, st, delta, ev)
}

// vsPoolWait reads the Percona thread pool's "avg: 7.822, min: 0.000, max: 1167.000, dev: 38.782,
// cnt: 3189" text: the average wait and the number of requests it is the average of.
func vsPoolWait(txt string) (avg, cnt float64, ok bool) {
	a, okA := vsPoolField(txt, "avg:")
	c, okC := vsPoolField(txt, "cnt:")
	return a, c, okA && okC
}

// vsPoolField reads one "key: number" of that text.
func vsPoolField(txt, key string) (float64, bool) {
	i := strings.Index(txt, key)
	if i < 0 {
		return 0, false
	}
	rest := txt[i+len(key):]
	if j := strings.IndexByte(rest, ','); j >= 0 {
		rest = rest[:j]
	}
	var v float64
	if _, err := fmt.Sscanf(strings.TrimSpace(rest), "%g", &v); err != nil {
		return 0, false
	}
	return v, true
}

// deriveLabFamilies: the families measured in the Percona Server 9.7.4 and MariaDB 11.4.9
// labs of 2026-12-12: the thread pool, the X Protocol, the Audit Log Filter component, the
// query cache and MyRocks. Each gets a series only when the capture has it in use.
func deriveLabFamilies(m *vsModel, st *vsStatus, delta func(*vsStatCol, int) (float64, float64, bool), ev func(int, string, string, string, string, string, float64)) {
	n := st.N()
	col := st.Col
	put := func(id string, s *vsSeries) {
		if len(s.Points) > 1 {
			m.Series[id] = s
			m.Available[id] = true
		}
	}
	moved := func(c *vsStatCol) bool {
		if c == nil {
			return false
		}
		for i := 1; i < n; i++ {
			if d, _, ok := delta(c, i); ok && d > 0 {
				return true
			}
		}
		return false
	}

	// Percona thread pool. (m.Capture is not built yet here; the advisor reads it later.) Lab: Threadpool_threads is 0 with thread_handling=one-thread-per-
	// connection and 8 to 11 with pool-of-threads; Threads_created then counts the pool's
	// threads and Threads_cached stays 0, so the thread-cache readings do not apply.
	if tp := col("Threadpool_threads"); tp != nil && st.colMax(tp) > 0 {
		s := &vsSeries{Metrics: []string{"threads", "idle", "waiting", "queueWaitUs", "requests", "maxWaitUs"}, Unit: ""}
		idle, wq, whp, wait := col("Threadpool_idle_threads"), col("Threadpool_requests_waiting_in_queue"), col("Threadpool_requests_waiting_in_hp_queue"), col("Threadpool_average_queue_wait_us")
		for i := 0; i < n; i++ {
			x, ok := tp.at(i)
			if !ok {
				continue
			}
			v := map[string]float64{"threads": x, "idle": idle.val(i), "waiting": wq.val(i) + whp.val(i)}
			// Across a gap too: a saturated pool makes the status samples themselves wait
			// (lab: 61 s between two samples), and those are the seconds that matter.
			if i > 0 && !st.Restart(i) {
				a, okA := wait.textAt(i - 1)
				b, okB := wait.textAt(i)
				a1, c1, ok1 := vsPoolWait(a)
				a2, c2, ok2 := vsPoolWait(b)
				if okA && okB && ok1 && ok2 && c2 > c1 {
					// The text is an average since start-up; the wait of the requests of this
					// second is the difference of the two totals over the requests between them.
					v["queueWaitUs"] = math.Max(0, math.Round((a2*c2-a1*c1)/(c2-c1)*10)/10)
					v["requests"] = c2 - c1
				}
				if mx, ok := vsPoolField(b, "max:"); ok {
					v["maxWaitUs"] = mx
				}
			}
			s.Points = append(s.Points, vsPoint{T: st.T(i), V: v})
		}
		put("threadPool", s)
		starved := col("Threadpool_requests_starved_in_queue")
		for i := 1; i < n; i++ {
			if d, _, ok := delta(starved, i); ok && d > 0 {
				ev(i, "connections", "Threadpool_requests_starved_in_queue", fmt.Sprintf("%.0f request(s) starved in the thread pool's queue", d),
					"Requests waited in the pool's queue past its starvation limit: the pool's groups were all busy. The thread pool chart has the queue and the wait.", vsWarn, d)
			}
		}
	}

	// X Protocol. Lab: its sessions are counted in Connections and its statements in
	// Questions, so the workload totals already include them; this says how much of it is X.
	if x := col("Mysqlx_stmt_execute_sql"); moved(x) || moved(col("Mysqlx_crud_find")) {
		s := &vsSeries{Metrics: []string{"sql", "crud", "sessions"}, Unit: "/s", src: map[string]string{"sql": "Mysqlx_stmt_execute_sql", "sessions": "Mysqlx_sessions_accepted"}}
		crud := []*vsStatCol{col("Mysqlx_crud_find"), col("Mysqlx_crud_insert"), col("Mysqlx_crud_update"), col("Mysqlx_crud_delete")}
		sess := col("Mysqlx_sessions_accepted")
		for i := 1; i < n; i++ {
			d, dt, ok := delta(x, i)
			if !ok {
				continue
			}
			v := map[string]float64{"sql": d / dt}
			for _, c := range crud {
				if y, _, ok := delta(c, i); ok {
					v["crud"] += y / dt
				}
			}
			if y, _, ok := delta(sess, i); ok {
				v["sessions"] = y / dt
			}
			s.Points = append(s.Points, vsPoint{T: st.T(i), V: v})
		}
		put("xProtocol", s)
	}

	// Audit Log Filter component: events generated and written, and events lost.
	if a := col("Audit_log_filter_events"); a != nil {
		s := &vsSeries{Metrics: []string{"events", "written", "filtered"}, Unit: "/s", src: map[string]string{"events": "Audit_log_filter_events", "written": "Audit_log_filter_events_written"}}
		wr, fl := col("Audit_log_filter_events_written"), col("Audit_log_filter_events_filtered")
		for i := 1; i < n; i++ {
			d, dt, ok := delta(a, i)
			if !ok {
				continue
			}
			v := map[string]float64{"events": d / dt}
			if y, _, ok := delta(wr, i); ok {
				v["written"] = y / dt
			}
			if y, _, ok := delta(fl, i); ok {
				v["filtered"] = y / dt
			}
			s.Points = append(s.Points, vsPoint{T: st.T(i), V: v})
		}
		put("auditLog", s)
		lost := col("Audit_log_filter_events_lost")
		for i := 1; i < n; i++ {
			if d, _, ok := delta(lost, i); ok && d > 0 {
				ev(i, "connections", "Audit_log_filter_events_lost", fmt.Sprintf("%.0f audit event(s) lost", d),
					"The Audit Log Filter component dropped events it could not buffer (an asynchronous strategy with a full buffer). That activity is not in the audit log.", vsWarn, d)
			}
		}
	}

	// Query cache (MariaDB; MySQL up to 5.7), when it is in use.
	if h := col("Qcache_hits"); h != nil && (moved(h) || moved(col("Qcache_inserts"))) {
		s := &vsSeries{Metrics: []string{"hits", "inserts", "prunes", "notCached", "entries"}, Unit: "/s", src: map[string]string{"hits": "Qcache_hits", "inserts": "Qcache_inserts", "prunes": "Qcache_lowmem_prunes"}}
		ins, pr, nc, ent := col("Qcache_inserts"), col("Qcache_lowmem_prunes"), col("Qcache_not_cached"), col("Qcache_queries_in_cache")
		for i := 1; i < n; i++ {
			d, dt, ok := delta(h, i)
			if !ok {
				continue
			}
			v := map[string]float64{"hits": d / dt, "entries": ent.val(i)}
			if y, _, ok := delta(ins, i); ok {
				v["inserts"] = y / dt
			}
			if y, _, ok := delta(pr, i); ok {
				v["prunes"] = y / dt
			}
			if y, _, ok := delta(nc, i); ok {
				v["notCached"] = y / dt
			}
			s.Points = append(s.Points, vsPoint{T: st.T(i), V: v})
		}
		put("queryCache", s)
	}

	// MyRocks, when its tables are being used. Innodb_rows_* do not move for them.
	rocks := []*vsStatCol{col("rocksdb_rows_read"), col("rocksdb_rows_inserted"), col("rocksdb_rows_updated"), col("rocksdb_rows_deleted")}
	if moved(rocks[0]) || moved(rocks[1]) || moved(rocks[2]) || moved(rocks[3]) {
		s := &vsSeries{Metrics: []string{"read", "inserted", "updated", "deleted", "walSyncs", "stallMs", "memtableBytes"}, Unit: "/s"}
		wal, stall, mem := col("rocksdb_wal_synced"), col("rocksdb_stall_micros"), col("rocksdb_memtable_unflushed")
		for i := 1; i < n; i++ {
			d, dt, ok := delta(rocks[0], i)
			if !ok {
				continue
			}
			v := map[string]float64{"read": d / dt, "memtableBytes": mem.val(i)}
			for k, name := range []string{"", "inserted", "updated", "deleted"} {
				if k == 0 {
					continue
				}
				if y, _, ok := delta(rocks[k], i); ok {
					v[name] = y / dt
				}
			}
			if y, _, ok := delta(wal, i); ok {
				v["walSyncs"] = y / dt
			}
			if y, _, ok := delta(stall, i); ok {
				// Milliseconds writers were held in this second, summed over the writers:
				// six writers can be held 6,000 ms in one second.
				v["stallMs"] = math.Round(y / dt / 1e3)
			}
			s.Points = append(s.Points, vsPoint{T: st.T(i), V: v})
		}
		put("myRocks", s)
		for _, e := range []struct{ v, what string }{{"rocksdb_stall_total_stops", "stopped"}, {"rocksdb_stall_total_slowdowns", "slowed down"}} {
			c := col(e.v)
			for i := 1; i < n; i++ {
				if d, _, ok := delta(c, i); ok && d > 0 {
					ev(i, "engine", e.v, fmt.Sprintf("MyRocks %s writes ×%.0f", e.what, d),
						"RocksDB held writers back because memtable flushes or compaction were behind. The MyRocks finding names the limit that was hit and how long writers were held.", vsWarn, d)
				}
			}
		}
		for _, e := range []struct{ v, what string }{{"rocksdb_row_lock_deadlocks", "MyRocks deadlock(s)"}, {"rocksdb_row_lock_wait_timeouts", "MyRocks row-lock wait(s) timed out"}} {
			c := col(e.v)
			for i := 1; i < n; i++ {
				if d, _, ok := delta(c, i); ok && d > 0 {
					ev(i, "locks", e.v, fmt.Sprintf("%.0f %s", d, e.what), "", "", d)
				}
			}
		}
	}
}

// Thread pool thresholds. The lab gives the two ends: a pool keeping up makes a request wait
// 5 to 28 µs, and one thread group idle 20 to 1,000 µs; a pool of 4 threads given 40
// statements of 6 s each made requests wait 1.9 s on average, 60 s at worst, and the
// capture's own status samples 61 s. Where the line between is drawn is a first value.
const (
	vsPoolWaitWarnUs = 100e3 // a request waited 0.1 s on average in some interval
	vsPoolWaitCritUs = 1e6   // 1 s
)

// adviseThreadPool reads the Percona thread pool: how long requests waited in its queue
// before a thread took them. Threadpool_requests_starved_in_queue is not the signal: in
// the lab it stayed 0 while requests waited a minute.
func adviseThreadPool(m *vsModel) *vsVerdict {
	s := m.Series["threadPool"]
	if s == nil {
		return nil
	}
	means := "The thread pool is on (thread_handling=pool-of-threads): statements are run by a fixed set of " +
		"worker threads, and one that cannot start waits in the pool's queue. That queue, not `Threads_running`, " +
		"is the run queue here; `Threads_created` counts the pool's own threads and the thread cache is not used."
	found := fmt.Sprintf("%.0f worker threads", seriesMax(s, "threads"))
	if mx, ok := m.varNum("thread_pool_max_threads"); ok && mx > 0 && mx < 100000 {
		found += fmt.Sprintf(" of at most %.0f (thread_pool_max_threads)", mx)
	}
	waiting, waitingSamples := seriesMax(s, "waiting"), 0
	var reqs, waitSum, worst, worstReqs, maxSeen, maxFirst float64
	var worstT int64
	for i, p := range s.Points {
		if p.V["waiting"] > 0 {
			waitingSamples++
		}
		if r := p.V["requests"]; r > 0 {
			reqs += r
			waitSum += r * p.V["queueWaitUs"]
			if p.V["queueWaitUs"] > worst {
				worst, worstReqs, worstT = p.V["queueWaitUs"], r, p.T
			}
		}
		if mx, ok := p.V["maxWaitUs"]; ok {
			if i == 0 || maxFirst == 0 {
				maxFirst = mx
			}
			maxSeen = math.Max(maxSeen, mx)
		}
	}
	starved := 0.0
	for _, e := range m.Events {
		if e.Var == "Threadpool_requests_starved_in_queue" {
			starved += e.N
		}
	}
	us := func(v float64) string {
		switch {
		case v >= 1e6:
			return fmt.Sprintf("%.1f s", v/1e6)
		case v >= 1e3:
			return fmt.Sprintf("%.0f ms", v/1e3)
		}
		return fmt.Sprintf("%.0f µs", v)
	}
	if reqs > 0 {
		found += fmt.Sprintf(" · %s requests waited %s in the queue on average", compactNum(reqs), us(waitSum/reqs))
	}
	if worst < vsPoolWaitWarnUs && starved == 0 {
		if waiting > 0 {
			return advice(vsInfo, means, fmt.Sprintf("up to %.0f request(s) waiting in the queue at a sample · ", waiting)+found,
				"Requests were queued when sampled, and none waited long.")
		}
		return advice(vsOK, means, found+" · no request was waiting at any sample", "The pool kept up.")
	}
	if worst < vsPoolWaitWarnUs {
		return advice(vsWarn, means, fmt.Sprintf("%.0f request(s) counted as starved in the queue · ", starved)+found,
			"The pool counted requests that waited past its starvation limit, though none of the intervals sampled shows a long wait.")
	}
	lvl := vsWarn
	if worst >= vsPoolWaitCritUs {
		lvl = vsCrit
	}
	head := fmt.Sprintf("requests waited for a thread: %s on average for the %.0f that started in the interval ending %s", us(worst), worstReqs, vsClockT(worstT))
	if waiting > 0 {
		head += fmt.Sprintf(" · up to %.0f waiting at a sample (%d sample(s))", waiting, waitingSamples)
	}
	if maxSeen > maxFirst && maxSeen >= vsPoolWaitWarnUs {
		head += fmt.Sprintf(" · the longest wait since start-up rose to %s", us(maxSeen))
	}
	if starved > 0 {
		head += fmt.Sprintf(" · %.0f counted as starved", starved)
	}
	todo := "Every worker thread was busy and new statements, connections included, waited in the pool's queue. "
	if c := m.Capture; c != nil && len(c.Stalls) > 0 {
		todo += fmt.Sprintf("The capture's own status samples waited there too (%d stretch(es) without a sample): what the page shows for those seconds is thin for that reason. ", len(c.Stalls))
	}
	todo += "Look at what the running statements were doing (the processlist and the lock panels) before raising thread_pool_size, thread_pool_oversubscribe or thread_pool_max_threads: " +
		"more threads help when they wait on something else than the CPU, and make it worse when they do not."
	return advice(lvl, means, head+" · "+found, todo)
}

// vsRocksStallCauses: the counters that say which of RocksDB's limits held writers back.
var vsRocksStallCauses = []struct{ v, what string }{
	{"rocksdb_stall_memtable_limit_stops", "stops at the memtable limit (memtables full and not yet flushed)"},
	{"rocksdb_stall_l0_file_count_limit_stops", "stops at the level-0 file limit"},
	{"rocksdb_stall_pending_compaction_limit_stops", "stops at the pending-compaction limit"},
	{"rocksdb_stall_memtable_limit_slowdowns", "slowdowns at the memtable limit"},
	{"rocksdb_stall_l0_file_count_limit_slowdowns", "slowdowns at the level-0 file limit (files waiting for compaction)"},
	{"rocksdb_stall_pending_compaction_limit_slowdowns", "slowdowns at the pending-compaction limit"},
}

// adviseMyRocks reads MyRocks write stalls. Lab (Percona Server 9.7.4, 256 KB memtables,
// level-0 slowdown at 2 files and stop at 4, six clients inserting): 2,140 slowdowns and 89
// stops in 21 s, writers held 10.3 s in total, 200 to 700 ms in every second, while
// compaction wrote 15 times the bytes the clients did. With default settings and one
// client, none (corpus z-rocks).
func adviseMyRocks(m *vsModel) *vsVerdict {
	s := m.Series["myRocks"]
	st := m.status
	if s == nil || st == nil {
		return nil
	}
	means := "MyRocks writes go to a memtable and are flushed and compacted in the background. When that falls behind, " +
		"RocksDB slows writers down or stops them until it catches up: a write stall. `rocksdb_stall_micros` is the " +
		"time writers were held, summed over the writers."
	var ms, worst, during float64
	secs := 0
	for _, p := range s.Points {
		if x := p.V["stallMs"]; x > 0 {
			ms += x
			secs++
			worst = math.Max(worst, x)
			during += p.V["inserted"] + p.V["updated"] + p.V["deleted"]
		}
	}
	written := seriesMedian(s, "inserted") + seriesMedian(s, "updated") + seriesMedian(s, "deleted")
	found := fmt.Sprintf("%s rows written/s, %s read/s", compactNum(written), compactNum(seriesMedian(s, "read")))
	var causes []string
	for _, c := range vsRocksStallCauses {
		col := st.Col(c.v)
		total := 0.0
		for i := 1; i < st.N(); i++ {
			if d, _, _, ok := st.Delta(col, i); ok && d > 0 {
				total += d
			}
		}
		if total > 0 {
			causes = append(causes, fmt.Sprintf("%.0f %s", total, c.what))
		}
	}
	if len(causes) == 0 {
		// A build without the per-limit counters: the totals still say it happened.
		for _, c := range []struct{ v, what string }{{"rocksdb_stall_total_stops", "stops"}, {"rocksdb_stall_total_slowdowns", "slowdowns"}} {
			col := st.Col(c.v)
			total := 0.0
			for i := 1; i < st.N(); i++ {
				if d, _, _, ok := st.Delta(col, i); ok && d > 0 {
					total += d
				}
			}
			if total > 0 {
				causes = append(causes, fmt.Sprintf("%.0f %s", total, c.what))
			}
		}
	}
	if secs == 0 && len(causes) == 0 {
		return advice(vsOK, means, found+" · no write stall", "Flushes and compaction kept up with the writes.")
	}
	head := fmt.Sprintf("writers were held %.1f s in total over %d s (up to %.0f ms in one second)", ms/1e3, secs, worst)
	if len(causes) > 0 {
		head += ": " + strings.Join(causes, "; ")
	}
	if secs > 0 {
		// The seconds of the stall, not the capture's median: a stall of 20 s in a capture
		// of 60 has a median of nothing.
		found = fmt.Sprintf("%s rows written/s in those seconds", compactNum(during/float64(secs)))
	}
	return advice(vsWarn, means, head+" · "+found,
		"Flushes or compaction could not keep up with the writes, and RocksDB held the writers back. The limits named are the ones that were hit. "+
			"More background work (rocksdb_max_background_jobs), larger memtables (write_buffer_size in rocksdb_default_cf_options) and later level-0 triggers move them; "+
			"a rate limiter set too low, or storage that is itself the limit (the disk charts), cause the same and are not fixed by settings.")
}

// adviseQueryCache reads the query cache when it is in use.
func adviseQueryCache(m *vsModel) *vsVerdict {
	s := m.Series["queryCache"]
	if s == nil {
		return nil
	}
	var hits, ins, prunes float64
	for i, p := range s.Points {
		dt := 1.0
		if i > 0 {
			dt = math.Max(float64(p.T-s.Points[i-1].T), 1)
		}
		hits += p.V["hits"] * dt
		ins += p.V["inserts"] * dt
		prunes += p.V["prunes"] * dt
	}
	means := "The query cache stores the result of a SELECT and returns it for the same text until a table it read " +
		"changes. Every lookup, store and invalidation takes one global lock, and a SELECT answered from it is " +
		"counted in `Qcache_hits`, not `Com_select`."
	found := fmt.Sprintf("%.0f hits, %.0f results stored, %.0f thrown out to make room", hits, ins, prunes)
	if ins >= 20 && prunes >= ins/2 {
		return advice(vsInfo, means, found,
			"Most of what was stored was thrown out for lack of room before it could be used much: the cache is working mainly as overhead. Either it is too small for these results (query_cache_size, query_cache_limit) or the workload does not suit it.")
	}
	return advice(vsOK, means, found, "The cache is being used and is not short of room.")
}

// adviseSemiSync judges semi-synchronous replication on a source.
func adviseSemiSync(m *vsModel) *vsVerdict {
	s := m.Series["semiSync"]
	st := m.status
	if s == nil || st.N() < 2 {
		return nil
	}
	enabled := m.vars["rpl_semi_sync_source_enabled"]
	if enabled == "" {
		enabled = m.vars["rpl_semi_sync_master_enabled"]
	}
	var notAcked, offTimes float64
	offSecs := 0
	status, times := st.Col("Rpl_semi_sync_source_status"), st.Col("Rpl_semi_sync_source_no_times")
	for i := 0; i < st.N(); i++ {
		if txt, ok := status.textAt(i); ok && txt != "ON" {
			offSecs++
		}
		if raw, _, _, ok := st.Delta(times, i); ok {
			offTimes += raw
		}
	}
	for i := 1; i < len(s.Points); i++ {
		notAcked += s.Points[i].V["notAcked"] * math.Max(float64(s.Points[i].T-s.Points[i-1].T), 1)
	}
	if len(s.Points) > 0 {
		notAcked += s.Points[0].V["notAcked"]
	}
	acked, wait := seriesMedian(s, "acked"), seriesMean(s, "avgWaitMs")
	means := "Semi-synchronous replication: a commit returns to the client only after a replica has " +
		"acknowledged receiving it, so that a second copy exists. When no replica answers within the " +
		"timeout the source switches it off and commits asynchronously until one comes back."
	found := fmt.Sprintf("%s commits/s acknowledged; a commit waited %.2f ms for its acknowledgement", compactNum(acked), wait)
	switch {
	case offTimes > 0 || notAcked > 0:
		found = fmt.Sprintf("switched off %.0f time(s) during the capture; %.0f commits were not acknowledged by any replica", offTimes, notAcked)
		if offSecs > 0 {
			found += fmt.Sprintf(" · status read OFF in %d sample(s)", offSecs)
		}
		return advice(vsCrit, means, found,
			"For that stretch, committed transactions existed on this server only: had it failed then, they were lost. Every writer also waited the full timeout once before the switch. "+
				"Find why no replica acknowledged (their receivers stopped, a network cut, replicas too slow to write the relay log) and consider rpl_semi_sync_source_wait_for_replica_count and the timeout.")
	case strings.EqualFold(enabled, "ON") && offSecs == st.N():
		return advice(vsCrit, means, "enabled, and OFF in every sample: no commit is waiting for a replica",
			"Semi-synchronous replication is configured and not in effect. No replica is connected as a semi-synchronous one (the plugin enabled on the replicas, and their receivers restarted since?).")
	case offSecs == st.N():
		return nil // installed and not enabled: nothing to judge
	}
	return advice(vsOK, means, found, "Every commit in the capture was acknowledged by a replica.")
}

// adviseGroupReplication reads Group Replication's own timings.
func adviseGroupReplication(m *vsModel) *vsVerdict {
	s := m.Series["groupRepl"]
	st := m.status
	if s == nil || st.N() < 2 {
		return nil
	}
	throttled := 0
	last := ""
	if c := st.Col("group_replication_flow_control_active"); c != nil {
		for i := 0; i < st.N(); i++ {
			if txt, ok := c.textAt(i); ok && txt != "" {
				last = txt
				if !strings.EqualFold(txt, "DISABLED") && !strings.EqualFold(txt, "OFF") && !strings.EqualFold(txt, "NO") {
					throttled++
				}
			}
		}
	}
	extended := 0.0
	if c := st.Col("Gr_extended_consensus_count"); c != nil {
		for i := 1; i < st.N(); i++ {
			if raw, _, _, ok := st.Delta(c, i); ok {
				extended += raw
			}
		}
	}
	means := "Group Replication's own timings: how long a round of consensus took, and how long a " +
		"transaction sent by this member took to reach a majority, which is what the group adds to a commit."
	found := fmt.Sprintf("a consensus round took %.2f ms (median), %.2f ms at worst", seriesMedian(s, "consensusMs"), seriesMax(s, "consensusMs"))
	if tx := seriesMean(s, "transactions"); tx > 0 {
		found += fmt.Sprintf(" · %s transactions/s sent from here, delivered to a majority in %.2f ms on average", compactNum(tx), seriesMean(s, "deliveryMs"))
	} else {
		found += " · no transaction originated here (a secondary, or an idle primary)"
	}
	if last != "" {
		found += " · flow control " + last
	}
	switch {
	case throttled > 0:
		return advice(vsWarn, means, found+fmt.Sprintf(" (throttling in %d sample(s))", throttled),
			"Flow control was holding writers back for a member that cannot keep up with certification or applying. The member with the largest queues in performance_schema.replication_group_member_stats is the slow one.")
	case extended >= 3:
		return advice(vsWarn, means, found+fmt.Sprintf(" · %.0f rounds needed all three phases", extended),
			"Members were slow to answer proposals several times in the capture: a slow member or an unreliable link. performance_schema.replication_group_communication_information has the suspicions per member.")
	}
	return advice(vsOK, means, found, "The group is agreeing quickly and nothing is being throttled.")
}
