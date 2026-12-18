package main

// Query Runner — evidence on MySQL, Percona Server, PXC and MariaDB: the per-second
// lane, the snapshot sources, the error and slow logs, and the run's settings.

import (
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The global status counters every lane carries. Gauges are kept as read; the rest
// become per-second deltas.
var qrEvMyCounters = []string{
	"Questions", "Com_select", "Com_insert", "Com_update", "Com_delete", "Com_commit", "Com_rollback",
	"Slow_queries", "Innodb_row_lock_waits", "Innodb_row_lock_time", "Innodb_rows_read", "Innodb_rows_inserted",
	"Innodb_rows_updated", "Innodb_rows_deleted", "Innodb_log_waits", "Innodb_data_fsyncs", "Created_tmp_disk_tables",
	"Aborted_clients", "Aborted_connects", "Threads_created", "Handler_rollback",
	"wsrep_local_cert_failures", "wsrep_local_bf_aborts", "wsrep_flow_control_paused_ns",
	// Gauges.
	"Threads_running", "Threads_connected", "Innodb_row_lock_current_waits", "Innodb_row_lock_time_max",
	"Innodb_buffer_pool_pages_dirty", "wsrep_local_recv_queue", "wsrep_local_send_queue",
}

// qrEvMyGaugeList is the lane values that are read as they are, not as deltas.
var qrEvMyGaugeList = []string{"Threads_running", "Threads_connected", "Innodb_row_lock_current_waits",
	"Innodb_row_lock_time_max", "Innodb_buffer_pool_pages_dirty", "wsrep_local_recv_queue", "wsrep_local_send_queue",
	"trx", "trx_oldest_s", "lock_waits", "mdl_pending"}

var qrEvMyGauges = func() map[string]bool {
	m := map[string]bool{}
	for _, g := range qrEvMyGaugeList {
		m[g] = true
	}
	return m
}()

// The settings that change what is seen, read at the start.
var qrEvMySettings = []string{"version", "version_comment", "log_error", "datadir", "log_error_verbosity",
	"innodb_print_all_deadlocks", "innodb_lock_wait_timeout", "lock_wait_timeout", "long_query_time",
	"slow_query_log", "slow_query_log_file", "performance_schema", "innodb_deadlock_detect", "log_timestamps",
	"innodb_status_output", "innodb_status_output_locks", "transaction_isolation"}

var qrEvSettingName = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

// init reads the settings and sets the starting marks for the logs.
func (s *qrEvServer) init() {
	if s.engine != "mysql" {
		s.pgInit()
		return
	}
	s.exec("SET SESSION time_zone = '+00:00'")
	settings := map[string]string{}
	for _, name := range qrEvMySettings {
		v, err := s.one("SELECT @@GLOBAL." + name)
		if err == nil {
			settings[name] = v
		}
	}
	if sec := s.table("consumers", "SELECT NAME, ENABLED FROM performance_schema.setup_consumers"); sec.Error == "" {
		for _, r := range sec.Rows {
			settings["consumer."+r[0]] = r[1]
		}
	}
	if v, err := s.one("SELECT ENABLED FROM performance_schema.setup_instruments WHERE NAME = 'wait/lock/metadata/sql/mdl'"); err == nil && v != "" {
		settings["instrument.wait/lock/metadata/sql/mdl"] = v
	}
	s.dmu.Lock()
	s.settings = settings
	s.dmu.Unlock()
	// The error log: the newest row now, and the file's end.
	if v, err := s.one("SELECT MAX(LOGGED) FROM performance_schema.error_log"); err == nil && v != "" {
		if t, err := time.Parse("2006-01-02 15:04:05.999999", v); err == nil {
			s.logMark = t
		} else if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
			s.logMark = t.UTC()
		}
	}
	if s.logMark.IsZero() {
		s.logMark = s.run.start.UTC().Add(-time.Second)
	}
	if f := settings["log_error"]; f != "" && f != "stderr" {
		if !strings.HasPrefix(f, "/") {
			f = path.Join(settings["datadir"], f)
		}
		s.logFile = f
		s.fileOff = 0
		if s.canExec {
			if out, err := s.nodeExec(`stat -c %s "$1"`, f); err == nil {
				s.fileOff, _ = strconv.ParseInt(strings.TrimSpace(out), 10, 64)
			} else {
				s.fileOff = -1
			}
		}
	}
	if qrEvOn(settings["slow_query_log"]) {
		f := settings["slow_query_log_file"]
		if f != "" && !strings.HasPrefix(f, "/") {
			f = path.Join(settings["datadir"], f)
		}
		s.slowFile = f
	}
	s.prev = map[string]float64{}
	s.mysqlStatus() // the first read, which has no delta
	// And the InnoDB metrics' baseline, so the first second's deadlocks count too.
	if cur, err := s.pairs("SELECT NAME, COUNT FROM information_schema.INNODB_METRICS WHERE NAME IN ('lock_deadlocks','lock_timeouts')"); err == nil {
		s.prevMet = cur
	}
}

// mysqlStatus reads the lane's global status counters as deltas since the last read,
// with the collector's own statements taken out of Questions and Com_select.
func (s *qrEvServer) mysqlStatus() (map[string]float64, error) {
	names := append([]string(nil), qrEvMyCounters...)
	names = append(names, s.run.evState().spec.EverySecond...)
	var quoted []string
	for _, n := range names {
		if qrEvSettingName.MatchString(n) {
			quoted = append(quoted, "'"+n+"'")
		}
	}
	cur, err := s.pairs("SELECT VARIABLE_NAME, VARIABLE_VALUE FROM performance_schema.global_status WHERE VARIABLE_NAME IN (" + strings.Join(quoted, ",") + ")")
	if err != nil {
		return nil, err
	}
	own := map[string]float64{"Questions": float64(s.own), "Com_select": float64(s.ownSelect)}
	s.own, s.ownSelect = 0, 0
	d := qrEvDeltas(s.prev, cur, qrEvMyGauges, own)
	s.prev = cur
	return d, nil
}

// mysqlSecond is one lane second on MySQL.
func (s *qrEvServer) mysqlSecond() (qrLaneSecond, []qrEvLogLine) {
	var ls qrLaneSecond
	var errs []string
	ls.Values = map[string]float64{}
	if s.has("status") {
		if d, err := s.mysqlStatus(); err == nil {
			for k, v := range d {
				ls.Values[k] = v
			}
		} else {
			errs = append(errs, "status: "+err.Error())
		}
	}
	if s.has("processlist") {
		rows, cancel, err := s.q("SELECT COALESCE(NULLIF(STATE,''),'(no state)'), COUNT(*) FROM performance_schema.processlist WHERE COMMAND NOT IN ('Sleep','Daemon','Binlog Dump','Binlog Dump GTID') AND COALESCE(INFO,'') NOT LIKE ? AND COALESCE(INFO,'') NOT LIKE ? GROUP BY 1", "%"+qrEvToken+"%", "%"+qrMarker+"-poll-%")
		if err == nil {
			ls.States = map[string]int{}
			for rows.Next() {
				var st string
				var n int
				if rows.Scan(&st, &n) == nil {
					ls.States[st] = n
				}
			}
			rows.Close()
			cancel()
		} else {
			errs = append(errs, "processlist: "+err.Error())
		}
	}
	if s.has("trx") {
		rows, cancel, err := s.q("SELECT COUNT(*), COALESCE(MAX(TIMESTAMPDIFF(MICROSECOND, trx_started, NOW(6))),0)/1e6 FROM information_schema.INNODB_TRX")
		if err == nil {
			var n, oldest float64
			if rows.Next() {
				rows.Scan(&n, &oldest)
			}
			rows.Close()
			cancel()
			ls.Values["trx"], ls.Values["trx_oldest_s"] = n, round2(oldest)
		}
	}
	if s.has("locks") {
		if v, err := s.one("SELECT COUNT(*) FROM performance_schema.data_lock_waits"); err == nil {
			ls.Values["lock_waits"], _ = strconv.ParseFloat(v, 64)
		}
	}
	if s.has("mdl") {
		if v, err := s.one("SELECT COUNT(*) FROM performance_schema.metadata_locks WHERE LOCK_STATUS = 'PENDING'"); err == nil {
			ls.Values["mdl_pending"], _ = strconv.ParseFloat(v, 64)
		}
	}
	if s.has("metrics") {
		cur, err := s.pairs("SELECT NAME, COUNT FROM information_schema.INNODB_METRICS WHERE NAME IN ('lock_deadlocks','lock_timeouts')")
		if err == nil {
			// Kept apart from prev, which the status read replaces every second.
			if s.prevMet != nil {
				for k, v := range qrEvDeltas(s.prevMet, cur, nil, nil) {
					ls.Values[k] = v
				}
			}
			s.prevMet = cur
		}
	}
	var lines []qrEvLogLine
	if s.has("errorlog") {
		lines = s.mysqlErrorLog()
	}
	if len(errs) > 0 {
		ls.Err = strings.Join(errs, "; ")
	}
	return ls, lines
}

// mysqlErrorLog reads performance_schema.error_log rows newer than the last read.
func (s *qrEvServer) mysqlErrorLog() []qrEvLogLine {
	rows, cancel, err := s.q("SELECT LOGGED, PRIO, ERROR_CODE, SUBSYSTEM, DATA FROM performance_schema.error_log WHERE LOGGED > ? ORDER BY LOGGED LIMIT 500", s.logMark.Format("2006-01-02 15:04:05.999999"))
	if err != nil {
		return nil
	}
	defer cancel()
	defer rows.Close()
	var out []qrEvLogLine
	for rows.Next() {
		var logged, prio, code, sub, data string
		if rows.Scan(&logged, &prio, &code, &sub, &data) != nil {
			continue
		}
		t, err := time.Parse("2006-01-02 15:04:05.999999", logged)
		if err != nil {
			t, _ = time.Parse(time.RFC3339Nano, logged)
		}
		if t.After(s.logMark) {
			s.logMark = t
		}
		out = append(out, qrEvLogLine{Ms: t.Sub(s.run.start).Milliseconds(), Source: "error_log", Prio: prio, Code: code,
			Text: qrClip(fmt.Sprintf("[%s] [%s] [%s] %s", prio, code, sub, data), 2000)})
	}
	return out
}

// mysqlSnapshot is every snapshot source on MySQL.
func (s *qrEvServer) mysqlSnapshot(why []string) []qrEvSection {
	var out []qrEvSection
	add := func(src string, sec qrEvSection) {
		if s.has(src) {
			out = append(out, sec)
		}
	}
	add("processlist", s.table("Processlist",
		"SELECT ID, USER, HOST, DB, COMMAND, TIME, STATE, INFO FROM performance_schema.processlist WHERE COMMAND <> 'Daemon' ORDER BY TIME DESC"))
	add("mdl", s.table("Metadata locks", `SELECT m.OBJECT_TYPE, m.OBJECT_SCHEMA, m.OBJECT_NAME, m.LOCK_TYPE, m.LOCK_DURATION, m.LOCK_STATUS,
		t.PROCESSLIST_ID, m.SOURCE FROM performance_schema.metadata_locks m
		LEFT JOIN performance_schema.threads t ON t.THREAD_ID = m.OWNER_THREAD_ID
		WHERE m.OBJECT_TYPE <> 'USER LEVEL LOCK' AND COALESCE(m.OBJECT_SCHEMA,'') NOT IN ('performance_schema','information_schema','sys','mysql')
		ORDER BY m.OBJECT_SCHEMA, m.OBJECT_NAME, m.LOCK_STATUS`))
	add("mdl", s.table("sys.schema_table_lock_waits", "SELECT * FROM sys.schema_table_lock_waits"))
	add("locks", s.table("Row locks", `SELECT l.ENGINE_TRANSACTION_ID, t.PROCESSLIST_ID, l.OBJECT_SCHEMA, l.OBJECT_NAME, l.INDEX_NAME,
		l.LOCK_TYPE, l.LOCK_MODE, l.LOCK_STATUS, l.LOCK_DATA FROM performance_schema.data_locks l
		LEFT JOIN performance_schema.threads t ON t.THREAD_ID = l.THREAD_ID`))
	add("locks", s.table("Row lock waits", `SELECT REQUESTING_ENGINE_TRANSACTION_ID, BLOCKING_ENGINE_TRANSACTION_ID,
		rt.PROCESSLIST_ID AS REQUESTING_ID, bt.PROCESSLIST_ID AS BLOCKING_ID FROM performance_schema.data_lock_waits w
		LEFT JOIN performance_schema.threads rt ON rt.THREAD_ID = w.REQUESTING_THREAD_ID
		LEFT JOIN performance_schema.threads bt ON bt.THREAD_ID = w.BLOCKING_THREAD_ID`))
	add("locks", s.table("sys.innodb_lock_waits", `SELECT wait_started, wait_age_secs, locked_table, locked_index, locked_type,
		waiting_trx_id, waiting_pid, waiting_query, waiting_lock_mode, blocking_trx_id, blocking_pid, blocking_query,
		blocking_lock_mode, sql_kill_blocking_query FROM sys.innodb_lock_waits`))
	add("trx", s.table("Transactions", `SELECT trx_id, trx_state, trx_started, trx_wait_started, trx_mysql_thread_id,
		trx_operation_state, trx_tables_locked, trx_lock_structs, trx_rows_locked, trx_rows_modified, trx_isolation_level, trx_query
		FROM information_schema.INNODB_TRX ORDER BY trx_started`))
	add("statements", s.table("Statements running", `SELECT t.PROCESSLIST_ID, e.EVENT_NAME, ROUND(e.TIMER_WAIT/1e9, 1) AS ms,
		ROUND(e.LOCK_TIME/1e9, 1) AS lock_ms, e.ROWS_EXAMINED, e.ROWS_AFFECTED, e.SQL_TEXT
		FROM performance_schema.events_statements_current e JOIN performance_schema.threads t ON t.THREAD_ID = e.THREAD_ID
		WHERE t.PROCESSLIST_ID IS NOT NULL AND e.SQL_TEXT IS NOT NULL`))
	add("statements", s.table("Statements recent", `SELECT t.PROCESSLIST_ID, e.EVENT_NAME, ROUND(e.TIMER_WAIT/1e9, 1) AS ms,
		e.MYSQL_ERRNO, e.ROWS_EXAMINED, e.ROWS_AFFECTED, e.SQL_TEXT
		FROM performance_schema.events_statements_history e JOIN performance_schema.threads t ON t.THREAD_ID = e.THREAD_ID
		WHERE t.PROCESSLIST_ID IS NOT NULL AND e.SQL_TEXT LIKE ? ORDER BY e.TIMER_START DESC LIMIT 200`, "%"+qrMarker+"-"+s.run.id+"%"))
	if s.has("innodb") {
		sec := s.table("InnoDB status", "SHOW ENGINE INNODB STATUS")
		text := ""
		if sec.Error == "" && len(sec.Rows) > 0 {
			if i := sec.col("Status"); i >= 0 {
				text = sec.Rows[0][i]
			}
		}
		if sec.Error != "" {
			out = append(out, qrEvSection{Name: "InnoDB status", Error: sec.Error})
		} else {
			for _, p := range qrSplitInnodbStatus(text) {
				out = append(out, qrEvSection{Name: "InnoDB status: " + p.Name, Text: p.Text})
			}
		}
	}
	return out
}

// qrSplitInnodbStatus splits SHOW ENGINE INNODB STATUS into its sections: a title
// line between two lines of dashes starts one.
func qrSplitInnodbStatus(text string) []qrEvSection {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	isRule := func(l string) bool {
		l = strings.TrimSpace(l)
		return len(l) >= 4 && strings.Trim(l, "-") == ""
	}
	var out []qrEvSection
	cur := qrEvSection{Name: "Header"}
	var body []string
	flush := func() {
		t := strings.Trim(strings.Join(body, "\n"), "\n")
		if t != "" || cur.Name != "Header" {
			cur.Text = t
			out = append(out, cur)
		}
	}
	for i := 0; i < len(lines); i++ {
		if i+2 < len(lines) && isRule(lines[i]) && isRule(lines[i+2]) && strings.TrimSpace(lines[i+1]) != "" && !isRule(lines[i+1]) {
			flush()
			cur = qrEvSection{Name: strings.TrimSpace(lines[i+1])}
			body = nil
			i += 2
			continue
		}
		body = append(body, lines[i])
	}
	flush()
	// The closing "END OF INNODB MONITOR OUTPUT" banner is not a section.
	var kept []qrEvSection
	for _, s := range out {
		if strings.HasPrefix(s.Name, "END OF INNODB MONITOR OUTPUT") || strings.HasPrefix(s.Text, "END OF INNODB MONITOR OUTPUT") && s.Name == "Header" {
			continue
		}
		s.Text = strings.TrimSuffix(strings.TrimRight(s.Text, "=\n "), "END OF INNODB MONITOR OUTPUT")
		s.Text = strings.TrimRight(s.Text, "=\n ")
		kept = append(kept, s)
	}
	return kept
}

// mysqlRaise sets one setting for the run and says what it was.
func (s *qrEvServer) mysqlRaise(name, value string) (qrEvSettingChange, error) {
	ch := qrEvSettingChange{Name: name, Set: value}
	switch {
	case strings.HasPrefix(name, "consumer."):
		n := strings.TrimPrefix(name, "consumer.")
		before, err := s.one("SELECT ENABLED FROM performance_schema.setup_consumers WHERE NAME = ?", n)
		if err != nil || before == "" {
			return ch, fmt.Errorf("no consumer %q", n)
		}
		ch.Before, ch.Set = before, qrEvYesNo(value)
		return ch, s.exec("UPDATE performance_schema.setup_consumers SET ENABLED = ? WHERE NAME = ?", ch.Set, n)
	case strings.HasPrefix(name, "instrument."):
		n := strings.TrimPrefix(name, "instrument.")
		before, err := s.one("SELECT ENABLED FROM performance_schema.setup_instruments WHERE NAME = ?", n)
		if err != nil || before == "" {
			return ch, fmt.Errorf("no instrument %q", n)
		}
		ch.Before, ch.Set = before, qrEvYesNo(value)
		return ch, s.exec("UPDATE performance_schema.setup_instruments SET ENABLED = ? WHERE NAME = ?", ch.Set, n)
	}
	if !qrEvSettingName.MatchString(name) {
		return ch, fmt.Errorf("not a variable name")
	}
	before, err := s.one("SELECT @@GLOBAL." + name)
	if err != nil {
		return ch, err
	}
	ch.Before = before
	if err := s.exec("SET GLOBAL "+name+" = ?", qrEvSQLValue(value)); err != nil {
		return ch, err
	}
	// What the server took it as, so the restore can tell whether anyone changed it since.
	if now, err := s.one("SELECT @@GLOBAL." + name); err == nil {
		ch.Set = now
	}
	return ch, nil
}

// mysqlRestore puts a setting back, unless it is no longer what the run set.
func (s *qrEvServer) mysqlRestore(ch *qrEvSettingChange) error {
	var now string
	var err error
	switch {
	case strings.HasPrefix(ch.Name, "consumer."):
		n := strings.TrimPrefix(ch.Name, "consumer.")
		if now, err = s.one("SELECT ENABLED FROM performance_schema.setup_consumers WHERE NAME = ?", n); err != nil {
			return err
		}
		if now != ch.Set && now == ch.Before {
			return qrEvAlreadyBack{}
		}
		if now != ch.Set {
			return fmt.Errorf("left as %s: it was changed during the run", now)
		}
		return s.exec("UPDATE performance_schema.setup_consumers SET ENABLED = ? WHERE NAME = ?", ch.Before, n)
	case strings.HasPrefix(ch.Name, "instrument."):
		n := strings.TrimPrefix(ch.Name, "instrument.")
		if now, err = s.one("SELECT ENABLED FROM performance_schema.setup_instruments WHERE NAME = ?", n); err != nil {
			return err
		}
		if now != ch.Set && now == ch.Before {
			return qrEvAlreadyBack{}
		}
		if now != ch.Set {
			return fmt.Errorf("left as %s: it was changed during the run", now)
		}
		return s.exec("UPDATE performance_schema.setup_instruments SET ENABLED = ? WHERE NAME = ?", ch.Before, n)
	}
	if now, err = s.one("SELECT @@GLOBAL." + ch.Name); err != nil {
		return err
	}
	if now != ch.Set && now == ch.Before {
		return qrEvAlreadyBack{}
	}
	if now != ch.Set {
		return fmt.Errorf("left as %s: it was changed during the run", now)
	}
	return s.exec("SET GLOBAL "+ch.Name+" = ?", qrEvSQLValue(ch.Before))
}

func qrEvYesNo(v string) string {
	if qrEvOn(v) {
		return "YES"
	}
	return "NO"
}

// qrEvSQLValue sends a number as a number, so SET GLOBAL x = ? takes it.
func qrEvSQLValue(v string) any {
	if i, err := strconv.ParseInt(v, 10, 64); err == nil {
		return i
	}
	if f, err := strconv.ParseFloat(v, 64); err == nil {
		return f
	}
	return v
}

// mysqlSlowLog reads the slow log entries inside the run's window (from the file's
// last 4 MiB).
func (s *qrEvServer) mysqlSlowLog() []qrEvLogLine {
	if s.slowFile == "" || !s.has("slowlog") {
		return nil
	}
	out, err := s.nodeExec(`[ -r "$1" ] || exit 3; tail -c 4194304 "$1"`, s.slowFile)
	if err != nil {
		s.note("evidence: cannot read the slow log %s: %v", s.slowFile, err)
		return nil
	}
	return qrEvSlowEntries(out, s.run.start, time.Now())
}

// qrEvSlowEntries splits a slow log into entries ("# Time:" starts one) and keeps those
// inside [from-1s, to+1s].
func qrEvSlowEntries(text string, from, to time.Time) []qrEvLogLine {
	var out []qrEvLogLine
	var cur []string
	var at time.Time
	flush := func() {
		if len(cur) == 0 || at.IsZero() {
			return
		}
		if at.Before(from.Add(-time.Second)) || at.After(to.Add(time.Second)) {
			return
		}
		if len(out) < 500 {
			out = append(out, qrEvLogLine{Ms: at.Sub(from).Milliseconds(), Source: "slow", Text: qrClip(strings.Join(cur, "\n"), 4000)})
		}
	}
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, "# Time: ") {
			flush()
			cur = []string{l}
			at = time.Time{}
			if t, ok := qrEvLineTime(strings.TrimPrefix(l, "# Time: ")); ok {
				at = t
			}
			continue
		}
		if cur != nil {
			cur = append(cur, l)
		}
	}
	flush()
	sort.SliceStable(out, func(i, j int) bool { return out[i].Ms < out[j].Ms })
	return out
}
