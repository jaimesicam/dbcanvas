// What was done to the server, and what it did, second by second, read from the status file
// alone: statements that are actions rather than load (ALTER, FLUSH, KILL, backup locks),
// state changes, rotations, refusals, error-log writes. Each is a tick on the timeline and a
// line in the Events card; a finding may cite one as its cause.
package main

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// vsEvent is one thing that happened, with the second it happened in.
type vsEvent struct {
	T int64 `json:"t"`
	// To: the last second of a run, when the same thing went on over consecutive samples.
	To     int64  `json:"to,omitempty"`
	Sample int    `json:"sample"` // 1-based status sample (the later of the two it was seen between)
	Kind   string `json:"kind"`   // marker | galera | binlog | tables | connections | errorlog | innodb | state | clock
	Var    string `json:"var,omitempty"`
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	Level  string `json:"level,omitempty"` // "" (a fact) | warn | crit
	// N is how many (statements, refusals, log events) over the run.
	N float64 `json:"n,omitempty"`
}

// vsEventsMax caps the events sent to the page; a capture has tens, not thousands, unless
// the workload itself is made of marker statements.
const vsEventsMax = 400

// vsMarkTitles names the marker statements whose counter name does not read as the statement.
var vsMarkTitles = map[string]string{
	"Com_alter_db":                  "ALTER DATABASE",
	"Com_create_db":                 "CREATE DATABASE",
	"Com_drop_db":                   "DROP DATABASE",
	"Com_rename_table":              "RENAME TABLE",
	"Com_lock_tables_for_backup":    "LOCK TABLES FOR BACKUP",
	"Com_lock_instance":             "LOCK INSTANCE FOR BACKUP",
	"Com_unlock_instance":           "UNLOCK INSTANCE",
	"Com_change_replication_source": "CHANGE REPLICATION SOURCE",
	"Com_replica_start":             "START REPLICA",
	"Com_replica_stop":              "STOP REPLICA",
	"Com_group_replication_start":   "START GROUP_REPLICATION",
	"Com_group_replication_stop":    "STOP GROUP_REPLICATION",
	"Com_purge":                     "PURGE BINARY LOGS",
	"Com_purge_before_date":         "PURGE BINARY LOGS BEFORE",
	"Com_xa_commit":                 "XA COMMIT",
	"Com_xa_rollback":               "XA ROLLBACK",
}

// vsMarkTitle turns a marker counter's name into the statement it counts.
func vsMarkTitle(name string) string {
	if to, ok := vsStatusCanonical(name); ok {
		name = to
	}
	if t, ok := vsMarkTitles[name]; ok {
		return t
	}
	return strings.ToUpper(strings.ReplaceAll(strings.TrimPrefix(name, "Com_"), "_", " "))
}

// vsStateQuiet are text variables whose changes are not events of their own: numbers in
// text (read as numbers, see Parts), and texts another event already reports.
var vsStateQuiet = map[string]bool{
	"wsrep_evs_repl_latency": true, "wsrep_flow_control_interval": true, "Threadpool_average_queue_wait_us": true,
	"Max_used_connections_time": true, "wsrep_local_state_comment": true, "Binlog_snapshot_file": true,
	"wsrep_cluster_status": true, "wsrep_incoming_addresses": true, "wsrep_evs_state": true,
	"wsrep_connected": true, "wsrep_ready": true, "wsrep_ist_receive_status": true,
	"Binlog_snapshot_gtid_executed": true, "wsrep_last_applied": true, "wsrep_last_committed": true,
	"Innodb_buffer_pool_load_status": true,
	"Rpl_semi_sync_source_status":    true, "Rpl_semi_sync_master_status": true,
	"Rpl_semi_sync_replica_status": true, "Rpl_semi_sync_slave_status": true,
}

// Parts reads a text value that is really several numbers ("0.0003/0.0006/0.0012/0.0002/9",
// "[ 100, 173 ]", "12, 3, 450"): every number in it, in order.
func (s *vsStatus) Parts(name string, i int) ([]float64, bool) {
	txt, ok := s.Text(name, i)
	if !ok {
		return nil, false
	}
	return vsNumbersIn(txt), true
}

// vsNumbersIn pulls the numbers out of a composite text.
func vsNumbersIn(txt string) []float64 {
	var out []float64
	for _, f := range strings.FieldsFunc(txt, func(r rune) bool {
		return !(r >= '0' && r <= '9') && r != '.' && r != '-' && r != 'e' && r != 'E' && r != '+'
	}) {
		if v, err := strconv.ParseFloat(f, 64); err == nil {
			out = append(out, v)
		}
	}
	return out
}

// List reads a text value that is a list ("10.0.0.1:3306,10.0.0.2:3306"): its items.
func (s *vsStatus) List(name string, i int) []string {
	txt, ok := s.Text(name, i)
	if !ok {
		return nil
	}
	var out []string
	for _, f := range strings.Split(txt, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// vsPoolLoadDone reads "Buffer pool(s) load completed at 261211 10:39:21": it returns the server-local time the buffer pool load completed, if it did.
func vsPoolLoadDone(txt string) (time.Time, bool) {
	const key = "completed at "
	k := strings.Index(txt, key)
	if k < 0 {
		return time.Time{}, false
	}
	t, err := time.Parse("060102 15:04:05", strings.TrimSpace(txt[k+len(key):]))
	return t, err == nil
}

// deriveStatusEvents reads the events out of the table.
func deriveStatusEvents(m *vsModel, st *vsStatus) {
	n := st.N()
	if n < 2 {
		return
	}
	evs := append([]vsEvent{}, m.Events...) // what the InnoDB measures already found
	add := func(i int, kind, v, title, detail, level string, count float64) {
		evs = append(evs, vsEvent{T: st.T(i), Sample: i + 1, Kind: kind, Var: v, Title: title, Detail: detail, Level: level, N: count})
	}
	live := func(i int) bool { return !st.Restart(i) && !st.Reset(i) }
	// step calls f for every pair in which a counter rose.
	step := func(name string, f func(i int, d, to float64)) {
		c := st.Col(name)
		if c == nil || c.Constant() {
			return
		}
		for i := 1; i < n; i++ {
			a, okA := c.at(i - 1)
			b, okB := c.at(i)
			if okA && okB && b > a && live(i) {
				f(i, b-a, b)
			}
		}
	}
	// change calls f for every pair in which a text changed.
	change := func(name string, f func(i int, from, to string)) {
		c := st.Col(name)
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

	// The clocks.
	for i := 1; i < n; i++ {
		if st.Restart(i) {
			add(i, "clock", "Uptime", "Server restarted", fmt.Sprintf("Uptime fell from %.0f to %.0f", st.Val("Uptime", i-1), st.Val("Uptime", i)), vsCrit, 0)
		}
		if st.Reset(i) {
			add(i, "clock", "Uptime_since_flush_status", "Status counters reset (FLUSH STATUS)", "No rate is taken across this second; totals since start-up no longer are.", vsWarn, 0)
		}
	}

	// N11: every statement that is an action. A marker with the capture's own or a
	// replica's applier behind it is still a fact about that second.
	for _, name := range st.Names() {
		c := st.cols[name]
		if c.Class != "mark" {
			continue
		}
		// 8.0 lists a renamed statement under both names (Com_slave_stop and
		// Com_replica_stop move together): one marker, from the new name.
		if to, renamed := vsStatusCanonical(name); renamed && st.cols[to] != nil {
			continue
		}
		title := vsMarkTitle(name)
		step(name, func(i int, d, _ float64) {
			t := title
			if d > 1 {
				t += fmt.Sprintf(" ×%.0f", d)
			}
			add(i, "marker", name, t, name+" moved; the statement's text is not in the status file (the general, audit or slow log for this second has it).", "", d)
		})
	}

	// Galera: the member's state, flow control, the view.
	change("wsrep_local_state_comment", func(i int, from, to string) {
		lvl := ""
		if to != "Synced" {
			lvl = vsWarn
		}
		add(i, "galera", "wsrep_local_state_comment", "Galera state: "+from+" → "+to, "", lvl, 0)
	})
	change("wsrep_cluster_status", func(i int, from, to string) {
		lvl := vsCrit
		if to == "Primary" {
			lvl = ""
		}
		add(i, "galera", "wsrep_cluster_status", "Cluster status: "+from+" → "+to, "A member outside the primary component refuses queries.", lvl, 0)
	})
	for _, name := range []string{"wsrep_connected", "wsrep_ready"} {
		nm := name
		change(nm, func(i int, from, to string) {
			lvl := vsCrit
			if to == "ON" {
				lvl = ""
			}
			add(i, "galera", nm, nm+": "+from+" → "+to, "", lvl, 0)
		})
	}
	step("wsrep_desync_count", func(i int, d, to float64) {
		add(i, "galera", "wsrep_desync_count", "Member desynced", fmt.Sprintf("wsrep_desync_count rose to %.0f: this member stopped taking part in flow control (a backup, an RSU schema change, wsrep_desync).", to), vsWarn, d)
	})
	if c := st.Col("wsrep_desync_count"); c != nil && !c.Constant() {
		for i := 1; i < n; i++ {
			if a, b := c.val(i-1), c.val(i); b < a && live(i) {
				add(i, "galera", "wsrep_desync_count", "Member resynced", fmt.Sprintf("wsrep_desync_count fell to %.0f", b), "", 0)
			}
		}
	}
	step("wsrep_flow_control_sent", func(i int, d, _ float64) {
		add(i, "galera", "wsrep_flow_control_sent", "Flow control sent by this member", "This member asked the cluster to pause: its receive queue passed the limit.", vsWarn, d)
	})
	step("wsrep_flow_control_recv", func(i int, d, _ float64) {
		add(i, "galera", "wsrep_flow_control_recv", "Flow control received", "A member (this one or another) asked the cluster to pause.", "", d)
	})
	if c := st.Col("wsrep_cluster_conf_id"); c != nil && !c.Constant() {
		size := st.Col("wsrep_cluster_size")
		for i := 1; i < n; i++ {
			a, okA := c.at(i - 1)
			b, okB := c.at(i)
			if okA && okB && a != b && !st.Restart(i) {
				if b > 1e18 {
					continue // no view at all: this member left, and deriveMembership says so
				}
				lvl := ""
				if size.val(i) < size.val(i-1) {
					lvl = vsWarn
				}
				add(i, "galera", "wsrep_cluster_conf_id", fmt.Sprintf("Cluster view changed: %.0f → %.0f members", size.val(i-1), size.val(i)),
					fmt.Sprintf("wsrep_cluster_conf_id %.0f → %.0f. Members now: %s", a, b, strings.Join(st.List("wsrep_incoming_addresses", i), ", ")), lvl, 0)
			}
		}
	}

	// N17: the binary log rotated.
	change("Binlog_snapshot_file", func(i int, from, to string) {
		if from == "" || to == "" { // not yet read after a start: no rotation
			return
		}
		add(i, "binlog", "Binlog_snapshot_file", "Binary log rotated: "+from+" → "+to,
			fmt.Sprintf("Position %.0f in the old file. A rotation is max_binlog_size reached, FLUSH BINARY LOGS, or a backup taking its position.", st.Val("Binlog_snapshot_position", i-1)), "", 0)
	})

	// N16: tables were flushed.
	flushed := map[int]bool{}
	if c := st.Col("Open_tables"); c != nil && !c.Constant() {
		for i := 1; i < n; i++ {
			if a, b := c.val(i-1), c.val(i); a >= 20 && b <= a/2 && live(i) {
				flushed[i] = true
				add(i, "tables", "Open_tables", fmt.Sprintf("Tables flushed: %.0f open → %.0f", a, b),
					"FLUSH TABLES (alone, WITH READ LOCK, or by a backup tool) closed the open tables; the table-cache misses that follow are the tables being opened again.", "", a-b)
			}
		}
	}
	step("Flush_commands", func(i int, d, _ float64) {
		if !flushed[i] {
			add(i, "tables", "Flush_commands", "FLUSH ran", "Flush_commands moved.", "", d)
		}
	})

	// Connections: refusals, a new record, the thread cache running dry (N14).
	step("Connection_errors_max_connections", func(i int, d, _ float64) {
		add(i, "connections", "Connection_errors_max_connections", fmt.Sprintf("%.0f connections refused at max_connections", d), "", vsCrit, d)
	})
	// A new record of connections at once is worth a line when it is a real share of the
	// limit; on a server that has only ever seen a handful, every one more is a record.
	maxConn, _ := m.varNum("max_connections")
	step("Max_used_connections", func(i int, _, to float64) {
		if to >= math.Max(20, maxConn/2) {
			add(i, "connections", "Max_used_connections", fmt.Sprintf("New connection record: %.0f", to), "More connections at once than at any time since the server started.", "", 0)
		}
	})
	if c := st.Col("Threads_cached"); c != nil && !c.Constant() && st.colMax(st.cols["Threadpool_threads"]) == 0 {
		created := st.Col("Threads_created")
		for i := 1; i < n; i++ {
			if a, b := c.val(i-1), c.val(i); a > 0 && b == 0 && created.val(i) > created.val(i-1) && live(i) {
				add(i, "connections", "Threads_cached", "Thread cache empty",
					fmt.Sprintf("Threads_cached %.0f → 0 with %.0f threads created in the second: a burst of connections outran thread_cache_size.", a, created.val(i)-created.val(i-1)), "", created.val(i)-created.val(i-1))
			}
		}
	}

	// N13: the error log wrote. With no log in the archive this is the only trace of it.
	lane := &vsSeries{Metrics: []string{"perSec"}, Unit: "/s"}
	if c := st.Col("Error_log_buffered_events"); c != nil {
		for i := 1; i < n; i++ {
			if raw, _, dt, ok := st.Delta(c, i); ok {
				lane.Points = append(lane.Points, vsPoint{T: st.T(i), V: map[string]float64{"perSec": raw / dt}})
			}
		}
	}
	if seriesMax(lane, "perSec") > 0 {
		m.Series["errorLogEvents"] = lane
		m.Available["errorLogEvents"] = true
	}
	step("Error_log_buffered_events", func(i int, d, _ float64) {
		add(i, "errorlog", "Error_log_buffered_events", fmt.Sprintf("Error log wrote %.0f event(s)", d), "", "", d)
	})

	// InnoDB's own progress texts.
	change("Innodb_buffer_pool_load_status", func(i int, _, to string) {
		add(i, "innodb", "Innodb_buffer_pool_load_status", "Buffer pool load: "+to, "", "", 0)
	})
	// Every other state text that changed.
	for _, name := range st.Names() {
		c := st.cols[name]
		// Only states the catalogue knows (a variable it does not know is judged by no
		// rule), and only ones that change now and then: a text that is different in most
		// samples is a moving value, not a state.
		if c.Class != "state" || !c.Known || vsStateQuiet[name] || len(c.text) < 2 || len(c.text) > 6 {
			continue
		}
		nm := name
		change(nm, func(i int, from, to string) {
			if from == "" {
				from = "(empty)"
			}
			if to == "" {
				to = "(empty)"
			}
			add(i, "state", nm, nm+": "+vsClip(from, 60)+" → "+vsClip(to, 60), "", "", 0)
		})
	}

	// In time order, runs of the same thing in consecutive samples folded into one.
	sort.SliceStable(evs, func(a, b int) bool { return evs[a].Sample < evs[b].Sample })
	var out []vsEvent
	var ends []int           // the last sample of each event's run
	last := map[string]int{} // kind+var → index in out
	for _, e := range evs {
		key := e.Kind + "\x00" + e.Var
		folds := e.Kind == "marker" || e.Kind == "errorlog" || e.Var == "Connection_errors_max_connections" ||
			e.Var == "wsrep_flow_control_sent" || e.Var == "wsrep_flow_control_recv" ||
			e.Var == "rocksdb_stall_total_stops" || e.Var == "rocksdb_stall_total_slowdowns"
		if k, ok := last[key]; ok && folds && e.Sample-ends[k] <= 1 {
			p := &out[k]
			ends[k] = e.Sample
			p.To = e.T
			p.N += e.N
			switch {
			case e.Kind == "marker":
				p.Title = fmt.Sprintf("%s ×%.0f", vsMarkTitle(e.Var), p.N)
			case e.Kind == "errorlog":
				p.Title = fmt.Sprintf("Error log wrote %.0f event(s)", p.N)
			case e.Var == "Connection_errors_max_connections":
				p.Title = fmt.Sprintf("%.0f connections refused at max_connections", p.N)
			case e.Var == "rocksdb_stall_total_stops":
				p.Title = fmt.Sprintf("MyRocks stopped writes ×%.0f", p.N)
			case e.Var == "rocksdb_stall_total_slowdowns":
				p.Title = fmt.Sprintf("MyRocks slowed down writes ×%.0f", p.N)
			}
			continue
		}
		last[key] = len(out)
		out = append(out, e)
		ends = append(ends, e.Sample)
	}
	if len(out) > vsEventsMax {
		m.EventsDropped = len(out) - vsEventsMax
		out = out[:vsEventsMax]
	}
	m.Events = out
}

func vsClip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

// ---- what the status file says about the server's state (N18, N19, N20) ----

// vsStatusStates is what the capture bar and the verdicts take from states, as against
// events: things that are wrong for as long as they are so.
type vsStatusStates struct {
	// PSLost: performance_schema instruments that dropped data, with how many (N18). The
	// digest and lock panels read performance_schema, so they are incomplete.
	PSLost []string `json:"psLost,omitempty"`
	// CertNotAfter is when the server certificate ends, and CertDays how far that is from
	// the capture (N19).
	CertNotAfter string  `json:"certNotAfter,omitempty"`
	CertDays     float64 `json:"certDays,omitempty"`
	// Abnormal: states that are wrong whenever seen (N20).
	Abnormal []string `json:"abnormal,omitempty"`
	// PoolLoadDone: when the buffer pool load completed, on the server's own clock.
	PoolLoadDone string `json:"poolLoadDone,omitempty"`
}

// vsReadStatusStates reads them at the last sample.
func vsReadStatusStates(st *vsStatus) *vsStatusStates {
	n := st.N()
	if n == 0 {
		return nil
	}
	last := n - 1
	out := &vsStatusStates{}
	for _, name := range st.Names() {
		if strings.HasPrefix(name, "Performance_schema_") && strings.HasSuffix(name, "_lost") {
			if v := st.Val(name, last); v > 0 {
				out.PSLost = append(out.PSLost, fmt.Sprintf("%s %.0f", name, v))
			}
		}
	}
	sort.Strings(out.PSLost)
	if txt, ok := st.Text("Ssl_server_not_after", last); ok && txt != "" {
		// "Dec  9 10:39:20 2036 GMT"
		if t, err := time.Parse("Jan _2 15:04:05 2006 MST", txt); err == nil {
			out.CertNotAfter = t.UTC().Format(time.RFC3339)
			out.CertDays = math.Floor(t.Sub(time.Unix(st.T(last), 0)).Hours() / 24)
		}
	}
	bad := func(name, want, why string) {
		if txt, ok := st.Text(name, last); ok && txt != "" && !strings.EqualFold(txt, want) {
			out.Abnormal = append(out.Abnormal, fmt.Sprintf("%s is %s: %s", name, txt, why))
		}
	}
	bad("Innodb_redo_log_enabled", "ON", "the redo log is disabled (ALTER INSTANCE DISABLE INNODB REDO_LOG); a crash now loses the data directory")
	bad("Innodb_redo_log_read_only", "OFF", "InnoDB cannot write its redo log")
	if vsGaleraLoaded(st) {
		bad("wsrep_ready", "ON", "this member refuses queries")
		bad("wsrep_connected", "ON", "this member is not connected to the cluster")
		bad("wsrep_cluster_status", "Primary", "this member is outside the primary component and refuses queries")
		if txt, ok := st.Text("wsrep_evs_evict_list", last); ok && txt != "" {
			out.Abnormal = append(out.Abnormal, "wsrep_evs_evict_list is not empty: members were evicted from the cluster ("+vsClip(txt, 80)+")")
		}
		if txt, ok := st.Text("wsrep_evs_delayed", last); ok && txt != "" {
			out.Abnormal = append(out.Abnormal, "wsrep_evs_delayed is not empty: the group layer sees members as delayed, a network problem toward them ("+vsClip(txt, 80)+")")
		}
	}
	if txt, ok := st.Text("Innodb_buffer_pool_load_status", last); ok {
		if t, done := vsPoolLoadDone(txt); done {
			out.PoolLoadDone = t.Format("2006-01-02 15:04:05")
		}
	}
	if len(out.PSLost) == 0 && out.CertNotAfter == "" && len(out.Abnormal) == 0 && out.PoolLoadDone == "" {
		return nil
	}
	return out
}

// verdictServerState is N20: states that are wrong whenever seen.
func verdictServerState(m *vsModel) *vsVerdict {
	if m.Capture == nil || m.Capture.States == nil || len(m.Capture.States.Abnormal) == 0 {
		return nil
	}
	ab := m.Capture.States.Abnormal
	v := &vsVerdict{ID: "serverState", Title: "Server state", Level: vsCrit,
		Headline: ab[0],
		Detail: "The server's own status says it is not in a normal state: " + strings.Join(ab, "; ") + ". " +
			"These are states, not rates: they are wrong for as long as they read this way, whatever the load."}
	// A member that left its cluster in the capture's last samples and then stopped
	// answering was shut down: say that, and the position it left at (lab: the same number
	// as in its grastate.dat).
	if mb := m.Capture.Membership; mb != nil && mb.LeftAt > 0 && m.status != nil && m.status.N() > 0 && m.status.T(m.status.N()-1)-mb.LeftAt <= 5 {
		v.Headline = fmt.Sprintf("This member left the cluster at %s with seqno %.0f committed", vsClockT(mb.LeftAt), mb.LeftSeq)
		if m.Capture.StatusEnded > 0 {
			v.Headline += ", then stopped answering: it was shut down"
		}
		v.Detail = fmt.Sprintf("Its last status sample reads Initialized, wsrep_ready OFF and a cluster of no members. When it comes back it needs every write-set from %.0f on: "+
			"by IST if a member's gcache still reaches back that far (wsrep_local_cached_downto at most %.0f on a donor), by a full copy (SST) if none does. "+
			"A capture of the other members at the moment it returns says which, and an investigation joins the two.", mb.LeftSeq+1, mb.LeftSeq+1)
	}
	return v
}
