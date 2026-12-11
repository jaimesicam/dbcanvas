package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// Citations: every finding says which samples it rests on.
//
// A warning that cannot point at the seconds and the lines it came from is asking to be
// trusted; one that can is asking to be checked. After the gates have run, each warning or
// worse gets at least one citation: the file it was read from, the second (where the file has
// seconds), what was looked at, and an excerpt of the lines themselves — the counter values
// at the peak and the sample before it, the replica-status fields at the moment the thread
// stopped, the waiting lock rows. The page shows them under the finding, and opens the file
// at that second in the viewer. Lint S1 (stalksummary_lint_test.go) holds every finding to
// having one inside the capture window.

type vsCite struct {
	File    string `json:"file"`             // archive suffix, e.g. "mysqladmin"
	T       int64  `json:"t,omitempty"`      // the sample's second, when the file has seconds
	Sample  int    `json:"sample,omitempty"` // 1-based sample number in that file, when known
	What    string `json:"what"`             // what was read there
	Excerpt string `json:"excerpt,omitempty"`
	// Vars: the status variables the excerpt quotes, so the page can open them in the
	// Status tab at this second.
	Vars []string `json:"vars,omitempty"`
}

// vsCounterCite: which counters an advisor's series was computed from, and the metric whose
// peak is cited.
type vsCounterCite struct {
	series, metric string
	vars           []string
}

var vsCounterCites = map[string]vsCounterCite{
	"tmpDiskTables":      {"tmpDiskTables", "perSec", []string{"Created_tmp_disk_tables", "Created_tmp_tables"}},
	"threads":            {"threads", "connected", []string{"Threads_connected", "Threads_running", "Max_used_connections", "Connection_errors_max_connections"}},
	"abortedConns":       {"abortedConns", "connects", []string{"Aborted_connects", "Aborted_clients", "Connection_errors_accept", "Connection_errors_internal", "Connection_errors_max_connections", "Connection_errors_peer_address"}},
	"slowQueries":        {"slowQueries", "perSec", []string{"Slow_queries", "Questions"}},
	"rowLockWaits":       {"rowLockWaits", "perSec", []string{"Innodb_row_lock_waits", "Innodb_row_lock_current_waits", "Innodb_row_lock_time"}},
	"bufferPoolReads":    {"bufferPool", "missRatioPct", []string{"Innodb_buffer_pool_read_requests", "Innodb_buffer_pool_reads"}},
	"bufferPoolPages":    {"bufferPool", "dirtyPages", []string{"Innodb_buffer_pool_pages_data", "Innodb_buffer_pool_pages_dirty", "Innodb_buffer_pool_pages_free", "Innodb_buffer_pool_pages_total"}},
	"tableCache":         {"tableCache", "overflows", []string{"Table_open_cache_hits", "Table_open_cache_misses", "Table_open_cache_overflows", "Opened_tables"}},
	"handlerReadRndNext": {"handlerReadRndNext", "perSec", []string{"Handler_read_rnd_next"}},
	"innodbIO":           {"innodbIO", "read", []string{"Innodb_data_read", "Innodb_data_written"}},
	"fsyncs":             {"fsyncs", "data", []string{"Innodb_data_fsyncs", "Innodb_os_log_fsyncs"}},
	"qps":                {"qps", "questions", []string{"Questions", "Com_select", "Com_insert", "Com_update", "Com_delete"}},
	"writeStall":         {"qps", "-insert", []string{"Com_insert", "Com_update", "Com_delete", "Threads_running", "wsrep_local_recv_queue", "wsrep_flow_control_paused_ns"}},
	"innodbRowOps":       {"innodbRowOps", "read", []string{"Innodb_rows_read", "Innodb_rows_inserted", "Innodb_rows_updated", "Innodb_rows_deleted"}},
	"networkThroughput":  {"networkThroughput", "sent", []string{"Bytes_received", "Bytes_sent"}},
	"galera":             {"galera", "flowControlPausedPct", []string{"wsrep_flow_control_paused_ns", "wsrep_local_recv_queue", "wsrep_flow_control_sent", "wsrep_flow_control_recv"}},
	"verdict:bufferPool": {"bufferPool", "missRatioPct", []string{"Innodb_buffer_pool_read_requests", "Innodb_buffer_pool_reads", "Innodb_buffer_pool_pages_free"}},
	"checkpointAge":      {"redo", "pct", []string{"Innodb_checkpoint_age", "Innodb_checkpoint_max_age", "Innodb_redo_log_logical_size", "Innodb_redo_log_capacity_resized", "Innodb_os_log_written"}},
	"verdict:redo":       {"redo", "pct", []string{"Innodb_checkpoint_age", "Innodb_checkpoint_max_age", "Innodb_redo_log_logical_size", "Innodb_redo_log_capacity_resized", "Innodb_os_log_written"}},
	"bufferPoolPressure": {"bpPressure", "waitFree", []string{"Innodb_buffer_pool_wait_free", "Innodb_buffer_pool_pages_made_young", "Innodb_buffer_pool_pages_made_not_young", "Innodb_buffer_pool_pages_free"}},
	"ioPending":          {"ioPending", "reads", []string{"Innodb_data_pending_reads", "Innodb_data_pending_writes", "Innodb_data_pending_fsyncs", "Innodb_os_log_pending_fsyncs"}},
	"purgeLag":           {"purgeLag", "trx", []string{"Innodb_max_trx_id", "Innodb_purge_trx_id", "Innodb_oldest_view_low_limit_trx_id"}},
	"galeraConflicts":    {"galeraConflicts", "certFailures", []string{"wsrep_local_cert_failures", "wsrep_local_bf_aborts", "wsrep_local_commits", "wsrep_last_committed", "Handler_rollback"}},
	"semiSync":           {"semiSync", "notAcked", []string{"Rpl_semi_sync_source_status", "Rpl_semi_sync_source_no_times", "Rpl_semi_sync_source_no_tx", "Rpl_semi_sync_source_yes_tx", "Rpl_semi_sync_source_clients", "Rpl_semi_sync_source_tx_waits", "Rpl_semi_sync_source_tx_wait_time"}},
	"groupReplication":   {"groupRepl", "consensusMs", []string{"Gr_all_consensus_proposals_count", "Gr_all_consensus_time_sum", "Gr_extended_consensus_count", "Gr_data_messages_sent_count", "Gr_data_messages_sent_roundtrip_time_sum"}},
	"threadPool":         {"threadPool", "waiting", []string{"Threadpool_threads", "Threadpool_idle_threads", "Threadpool_requests_waiting_in_queue", "Threadpool_requests_starved_in_queue", "Threadpool_average_queue_wait_us"}},
	"myRocks":            {"myRocks", "stallMs", []string{"rocksdb_stall_micros", "rocksdb_stall_total_stops", "rocksdb_stall_total_slowdowns", "rocksdb_stall_memtable_limit_stops", "rocksdb_stall_l0_file_count_limit_slowdowns", "rocksdb_rows_inserted", "rocksdb_compact_write_bytes", "rocksdb_flush_write_bytes"}},
	"queryCache":         {"queryCache", "prunes", []string{"Qcache_hits", "Qcache_inserts", "Qcache_lowmem_prunes", "Qcache_not_cached", "Qcache_queries_in_cache", "Qcache_free_memory"}},
	"flushing":           {"flushing", "pages", []string{"Innodb_buffer_pool_pages_flushed", "Innodb_buffer_pool_pages_dirty", "Innodb_checkpoint_age"}},
	"applyScan":          {"rowsPerChange", "ratio", []string{"Innodb_rows_read", "Innodb_rows_inserted", "Innodb_rows_updated", "Innodb_rows_deleted", "Handler_read_rnd_next", "Handler_read_key"}},
}

// vsTSCites: findings read from a file with per-second "TS" blocks, and the lines of the
// block worth showing (empty = the block's first lines).
var vsTSCites = map[string]struct {
	suffix, series, metric string
	keep                   []string
}{
	"memory": {"meminfo", "memory", "free", []string{"MemTotal", "MemFree", "MemAvailable", "Cached", "SwapTotal", "SwapFree"}},
	"tcp":    {"netstat_s", "", "", []string{"retrans", "segments"}},
}

func citeFindings(m *vsModel, by map[string][]namedFile, st *vsStatus) {
	cite := func(id string) []vsCite {
		var out []vsCite
		if cc, ok := vsCounterCites[id]; ok {
			if c := vsCiteCounters(m, st, cc); c != nil {
				out = append(out, *c)
			}
		}
		if tc, ok := vsTSCites[id]; ok {
			t := int64(0)
			if s := m.Series[tc.series]; s != nil && tc.metric != "" {
				t = vsPeakT(s, tc.metric)
			}
			if c := vsCiteTSBlock(by[tc.suffix], tc.suffix, t, tc.keep); c != nil {
				out = append(out, *c)
			}
		}
		switch id {
		case "verdict:serverState":
			// The states are read at the last sample: quote them there and at the one before.
			if n := st.N(); n > 0 {
				names := []string{"wsrep_local_state_comment", "wsrep_cluster_status", "wsrep_ready", "wsrep_connected", "wsrep_cluster_size", "wsrep_last_committed",
					"Innodb_redo_log_enabled", "Innodb_redo_log_read_only", "wsrep_evs_evict_list", "wsrep_evs_delayed"}
				var b strings.Builder
				var vars []string
				for j := maxInt(0, n-2); j < n; j++ {
					fmt.Fprintf(&b, "sample %d · %s · Uptime %.0f\n", j+1, vsClockT(st.T(j)), st.Val("Uptime", j))
					for _, name := range names {
						if txt, ok := st.Text(name, j); ok {
							fmt.Fprintf(&b, "  %-36s %s\n", name, vsClip(txt, 60))
						} else if x, ok := vsSeqno(st.cols[name], j); ok {
							fmt.Fprintf(&b, "  %-36s %.0f\n", name, x)
						}
					}
				}
				for _, name := range names {
					if st.Has(name) {
						vars = append(vars, name)
					}
				}
				out = append(out, vsCite{File: "mysqladmin", T: st.T(n - 1), Sample: n, Vars: vars,
					What: "the server's own state at the last status sample and the one before", Excerpt: strings.TrimRight(b.String(), "\n")})
			}
		case "cpu", "verdict:saturation":
			if c := vsCiteOS(by["mpstat"], "mpstat"); c != nil {
				out = append(out, *c)
			}
		case "disk":
			if c := vsCiteOS(by["iostat"], "iostat"); c != nil {
				out = append(out, *c)
			}
		case "swap":
			if c := vsCiteOS(by["vmstat"], "vmstat"); c != nil {
				out = append(out, *c)
			}
		case "replicationLag":
			out = append(out, vsCiteReplica(m, by)...)
		case "diskSpace":
			if len(m.DiskSpace) > 0 {
				x := m.DiskSpace[0]
				if c := vsCiteTSBlock(by["df"], "df", x.PeakAt, []string{x.Mount}); c != nil {
					c.What = "df at the peak of " + x.Mount
					out = append(out, *c)
				}
			}
		case "historyList", "checkpointAge", "verdict:redo", "innodbTrx":
			keys := map[string][]string{
				"historyList": {"History list length"}, "checkpointAge": {"Log sequence number", "Last checkpoint at"},
				"verdict:redo": {"Log sequence number", "Last checkpoint at"}, "innodbTrx": {"---TRANSACTION", "ACTIVE"},
			}[id]
			if c := vsCiteGrep(by, "innodbstatus1", keys, 12); c != nil {
				out = append(out, *c)
			}
		case "metadataLocks":
			if c := vsCitePendingLocks(by["ps-locks-transactions"]); c != nil {
				out = append(out, *c)
			}
		case "errorLog":
			var lines []string
			for _, r := range m.ErrorLog {
				if r["when"] != "" {
					continue
				}
				lines = append(lines, strings.TrimSpace(r["time"]+" "+r["message"]))
				if len(lines) == 8 {
					break
				}
			}
			if len(lines) > 0 {
				out = append(out, vsCite{File: "log_error", What: "lines written during the capture", Excerpt: strings.Join(lines, "\n")})
			}
		case "verdict:scans":
			for _, d := range m.Digests {
				if d["own"] == "" {
					out = append(out, vsCite{File: "digests", What: "the statement with the most rows examined",
						Excerpt: fmt.Sprintf("rows examined %s, rows sent %s, executions %s\n%s", d["rowsExamined"], d["rowsSent"], d["count"], truncate(d["digest"], 400))})
					break
				}
			}
		}
		return out
	}
	for k, v := range m.Advisors {
		if v.Level == vsWarn || v.Level == vsCrit {
			v.Cites = cite(k)
			m.Advisors[k] = v
		}
	}
	for i := range m.Verdicts {
		v := &m.Verdicts[i]
		if v.Level == vsWarn || v.Level == vsCrit {
			v.Cites = cite("verdict:" + v.ID)
		}
	}
}

// vsPeakT is the second at which metric peaked.
func vsPeakT(s *vsSeries, metric string) int64 {
	sign := 1.0
	if strings.HasPrefix(metric, "-") { // the trough instead
		sign, metric = -1, metric[1:]
	}
	best, t := math.Inf(-1), int64(0)
	for _, p := range s.Points {
		if x, ok := p.V[metric]; ok && sign*x > best {
			best, t = sign*x, p.T
		}
	}
	return t
}

// vsCiteCounters quotes the counters at the series' peak and at the sample before it, which
// is the pair a per-second figure is computed from.
func vsCiteCounters(m *vsModel, st *vsStatus, cc vsCounterCite) *vsCite {
	s := m.Series[cc.series]
	n := st.N()
	if s == nil || n == 0 {
		return nil
	}
	t := vsPeakT(s, cc.metric)
	i := sort.Search(n, func(i int) bool { return st.T(i) >= t })
	if i >= n {
		i = n - 1
	}
	var b strings.Builder
	from := i - 1
	if from < 0 {
		from = 0
	}
	for j := from; j <= i; j++ {
		fmt.Fprintf(&b, "sample %d · %s · Uptime %.0f\n", j+1, vsClockT(st.T(j)), st.Val("Uptime", j))
		for _, name := range cc.vars {
			if x, ok := st.Num(name, j); ok {
				fmt.Fprintf(&b, "  %-36s %s\n", name, strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.3f", x), "0"), "."))
			}
		}
	}
	var vars []string
	for _, name := range cc.vars {
		if st.Has(name) {
			vars = append(vars, name)
		}
	}
	return &vsCite{File: "mysqladmin", T: st.T(i), Sample: i + 1, Vars: vars,
		What: fmt.Sprintf("the %s peak, from these counters and the sample before", cc.metric), Excerpt: strings.TrimRight(b.String(), "\n")}
}

func vsClockT(t int64) string { return time.Unix(t, 0).UTC().Format("15:04:05") }

// vsCiteTSBlock quotes the "TS" block of a per-second file nearest t (or the busiest-looking
// first block when t is 0), keeping the lines that contain one of keep (all when empty), at
// most 20.
func vsCiteTSBlock(files []namedFile, suffix string, t int64, keep []string) *vsCite {
	return vsCiteBlock(files, suffix, t, keep, "*** 1. row ***")
}

// vsCiteBlock is vsCiteTSBlock with the line that starts a sample in a file without TS lines.
func vsCiteBlock(files []namedFile, suffix string, t int64, keep []string, start string) *vsCite {
	if len(files) == 0 {
		return nil
	}
	type block struct {
		t     int64
		n     int
		lines []string
	}
	var blocks []block
	for _, f := range files {
		// Files with a "TS" line per sample are timed by it. SHOW REPLICA STATUS from pt-stalk
		// 3.7 has none: each sample starts at "1. row" and is one second after the last,
		// counted from the file's own stamp (as parseReplication does).
		timed := strings.Contains(string(f.data), "\nTS ") || strings.HasPrefix(string(f.data), "TS ")
		idx := 0
		for _, line := range strings.Split(string(f.data), "\n") {
			if mm := tsLineRe.FindStringSubmatch(strings.TrimSpace(line)); mm != nil {
				bt, _ := time.Parse("2006-01-02 15:04:05", mm[1])
				blocks = append(blocks, block{t: bt.UTC().Unix(), n: len(blocks) + 1})
				continue
			}
			if !timed && strings.Contains(line, start) && !f.ts.IsZero() {
				blocks = append(blocks, block{t: f.ts.Add(time.Duration(idx) * time.Second).Unix(), n: len(blocks) + 1})
				idx++
				continue
			}
			if len(blocks) == 0 || strings.TrimSpace(line) == "" {
				continue
			}
			b := &blocks[len(blocks)-1]
			if len(b.lines) < 400 {
				b.lines = append(b.lines, line)
			}
		}
	}
	if len(blocks) == 0 {
		return nil
	}
	pick := blocks[len(blocks)/2]
	if t > 0 {
		best := int64(math.MaxInt64)
		for _, b := range blocks {
			if d := absI64(b.t - t); d < best {
				best, pick = d, b
			}
		}
	}
	var kept []string
	for i, l := range pick.lines {
		if i == 0 || len(keep) == 0 {
			kept = append(kept, l)
		} else {
			for _, k := range keep {
				if strings.Contains(l, k) {
					kept = append(kept, l)
					break
				}
			}
		}
		if len(kept) >= 20 {
			break
		}
	}
	return &vsCite{File: suffix, T: pick.t, Sample: pick.n, What: "the sample at that second", Excerpt: strings.Join(kept, "\n")}
}

func absI64(x int64) int64 {
	if x < 0 {
		return -x
	}
	return x
}

// vsCiteGrep quotes the first lines of a file containing any of keys.
func vsCiteGrep(by map[string][]namedFile, suffix string, keys []string, max int) *vsCite {
	var lines []string
	for _, f := range by[suffix] {
		for _, l := range strings.Split(string(f.data), "\n") {
			for _, k := range keys {
				if strings.Contains(l, k) {
					lines = append(lines, strings.TrimRight(l, " "))
					break
				}
			}
			if len(lines) >= max {
				break
			}
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return &vsCite{File: suffix, What: "lines naming " + strings.Join(keys, ", "), Excerpt: strings.Join(lines, "\n")}
}

// vsCiteReplica quotes SHOW REPLICA STATUS at the first sample a thread was not running, or
// at the peak of the lag.
func vsCiteReplica(m *vsModel, by map[string][]namedFile) []vsCite {
	files := append(append([]namedFile{}, by["replica-status"]...), by["slave-status"]...)
	t := int64(0)
	if m.Replica != nil && m.Replica.StoppedAt > 0 {
		t = m.Replica.StoppedAt
	} else if s := m.Series["replicationLag"]; s != nil {
		t = vsPeakT(s, "seconds")
	}
	suffix := "replica-status"
	if len(by["replica-status"]) == 0 {
		suffix = "slave-status"
	}
	// The file also carries performance_schema tables printed with \G after each SHOW
	// REPLICA STATUS, so a sample starts at its first field, not at "1. row".
	c := vsCiteBlock(files, suffix, t, []string{"_Running:", "Seconds_Behind", "Last_SQL_Errno", "Last_SQL_Error:", "Last_IO_Errno", "Last_IO_Error:", "SQL_Delay"}, "_IO_State:")
	if c == nil {
		return nil
	}
	c.What = "SHOW REPLICA STATUS at that second"
	return []vsCite{*c}
}

// vsCitePendingLocks quotes the metadata-lock rows that were waiting (LOCK_STATUS PENDING)
// and the granted ones on the same objects, a few fields each.
func vsCitePendingLocks(files []namedFile) *vsCite {
	fields := []string{"processlist_id", "OBJECT_SCHEMA", "OBJECT_NAME", "LOCK_TYPE", "LOCK_STATUS"}
	var rows []map[string]string
	pendingOn := map[string]bool{}
	for _, f := range files {
		var cur map[string]string
		for _, l := range strings.Split(string(f.data), "\n") {
			if strings.Contains(l, ". row ***") {
				if cur != nil {
					rows = append(rows, cur)
				}
				cur = map[string]string{}
				continue
			}
			if cur == nil {
				continue
			}
			if k, v, ok := strings.Cut(strings.TrimSpace(l), ":"); ok {
				cur[strings.TrimSpace(k)] = strings.TrimSpace(v)
			} else if strings.TrimSpace(l) == "" || strings.HasPrefix(strings.TrimSpace(l), "select") {
				rows = append(rows, cur)
				cur = nil
			}
		}
		if cur != nil {
			rows = append(rows, cur)
		}
	}
	for _, r := range rows {
		if sch := r["OBJECT_SCHEMA"]; sch == "performance_schema" || sch == "information_schema" || sch == "sys" {
			continue
		}
		if r["LOCK_STATUS"] == "PENDING" {
			pendingOn[r["OBJECT_SCHEMA"]+"."+r["OBJECT_NAME"]] = true
		}
	}
	if len(pendingOn) == 0 {
		return nil
	}
	var lines []string
	seen := map[string]bool{}
	for _, r := range rows {
		if r["LOCK_STATUS"] == "" || !pendingOn[r["OBJECT_SCHEMA"]+"."+r["OBJECT_NAME"]] {
			continue
		}
		var parts []string
		for _, k := range fields {
			parts = append(parts, k+"="+r[k])
		}
		l := strings.Join(parts, " ")
		if seen[l] {
			continue
		}
		seen[l] = true
		lines = append(lines, l)
		if len(lines) >= 10 {
			break
		}
	}
	return &vsCite{File: "ps-locks-transactions", What: "metadata locks on the objects something waited for", Excerpt: strings.Join(lines, "\n")}
}

// vsCiteOS quotes the busiest sample of an operating-system collector. These files have no
// TS lines: mpstat prints one "all" line per second (with per-CPU lines after it), iostat a
// "Device" header per second, vmstat one line per second. The sample number counts those
// lines, which is how the file viewer finds it.
func vsCiteOS(files []namedFile, suffix string) *vsCite {
	type samp struct {
		n     int
		score float64
		lines []string
	}
	var best *samp
	var header string
	n := 0
	for _, f := range files {
		lines := strings.Split(string(f.data), "\n")
		for i := 0; i < len(lines); i++ {
			l := lines[i]
			fs := strings.Fields(l)
			switch suffix {
			case "mpstat":
				if len(fs) >= 3 && fs[1] == "CPU" && header == "" {
					header = l
				}
				if len(fs) >= 12 && fs[1] == "all" {
					n++
					idle := num(fs[len(fs)-1])
					if best == nil || 100-idle > best.score {
						best = &samp{n: n, score: 100 - idle, lines: []string{header, l}}
					}
				}
			case "iostat":
				if len(fs) > 0 && fs[0] == "Device" {
					n++
					// The device lines up to the blank line; score by the slowest await.
					blk := []string{l}
					score := 0.0
					rIdx, wIdx := indexOf(fs, "r_await"), indexOf(fs, "w_await")
					for j := i + 1; j < len(lines) && strings.TrimSpace(lines[j]) != ""; j++ {
						d := strings.Fields(lines[j])
						if strings.HasPrefix(d[0], "loop") {
							continue
						}
						blk = append(blk, lines[j])
						if rIdx > 0 && rIdx < len(d) {
							score = math.Max(score, num(d[rIdx]))
						}
						if wIdx > 0 && wIdx < len(d) {
							score = math.Max(score, num(d[wIdx]))
						}
					}
					if n > 1 && (best == nil || score > best.score) { // the first block is since boot
						best = &samp{n: n, score: score, lines: blk}
					}
				}
			case "vmstat":
				if len(fs) >= 2 && fs[0] == "r" {
					header = l
				}
				if len(fs) >= 16 && fs[0] != "r" && isNumeric(fs[0]) {
					n++
					score := num(fs[6]) + num(fs[7]) // si + so
					if n > 1 && (best == nil || score > best.score) {
						best = &samp{n: n, score: score, lines: []string{header, l}}
					}
				}
			}
		}
	}
	if best == nil {
		return nil
	}
	what := map[string]string{"mpstat": "the busiest second", "iostat": "the second with the slowest requests", "vmstat": "the second with the most swapping"}[suffix]
	return &vsCite{File: suffix, Sample: best.n, What: what, Excerpt: strings.Join(best.lines, "\n")}
}

func indexOf(xs []string, x string) int {
	for i, y := range xs {
		if y == x {
			return i
		}
	}
	return -1
}

func isNumeric(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}
