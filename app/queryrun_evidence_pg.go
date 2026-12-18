package main

// Query Runner — evidence on PostgreSQL: sessions and what they wait on, who blocks
// whom, locks, database counters, pg_stat_statements at the start and end, the server
// log, and the run's settings (ALTER SYSTEM, reloaded, and put back after).

import (
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"
)

var qrEvPgGaugeList = []string{"active", "idle_in_txn", "waiting_lock", "locks_waiting", "locks", "xact_oldest_s", "backends"}

var qrEvPgGauges = func() map[string]bool {
	m := map[string]bool{}
	for _, g := range qrEvPgGaugeList {
		m[g] = true
	}
	return m
}()

var qrEvPgSettings = []string{"server_version", "deadlock_timeout", "lock_timeout", "statement_timeout",
	"idle_in_transaction_session_timeout", "log_lock_waits", "log_min_duration_statement", "track_activities",
	"log_line_prefix", "logging_collector", "log_destination", "data_directory", "default_transaction_isolation",
	"max_connections"}

func (s *qrEvServer) pgInit() {
	settings := map[string]string{}
	for _, name := range qrEvPgSettings {
		if v, err := s.one("SELECT current_setting($1, true)", name); err == nil {
			settings[name] = v
		}
	}
	if v, err := s.one("SELECT count(*) FROM pg_extension WHERE extname = 'pg_stat_statements'"); err == nil && v != "0" {
		s.pgStmts = true
	}
	s.dmu.Lock()
	s.settings = settings
	s.dmu.Unlock()
	if f, err := s.one("SELECT pg_current_logfile()"); err == nil && f != "" {
		if !strings.HasPrefix(f, "/") {
			f = path.Join(settings["data_directory"], f)
		}
		s.logFile = f
		if s.canExec {
			if out, err := s.nodeExec(`stat -c %s "$1"`, f); err == nil {
				s.fileOff, _ = strconv.ParseInt(strings.TrimSpace(out), 10, 64)
			} else {
				s.fileOff = -1
			}
		}
	} else {
		s.note("evidence: %s writes no log file (logging_collector is %s), so its server log cannot be read here", s.label, settings["logging_collector"])
	}
	s.prev = map[string]float64{}
	s.pgCounters()
}

// pgCounters is pg_stat_database summed over databases, as deltas, with the collector's
// own transactions taken out of xact_commit.
func (s *qrEvServer) pgCounters() (map[string]float64, error) {
	rows, cancel, err := s.q(`SELECT sum(xact_commit), sum(xact_rollback), sum(deadlocks), sum(conflicts),
		sum(tup_returned), sum(tup_fetched), sum(tup_inserted), sum(tup_updated), sum(tup_deleted),
		sum(temp_files), sum(blks_read), sum(blks_hit) FROM pg_stat_database`)
	if err != nil {
		return nil, err
	}
	names := []string{"xact_commit", "xact_rollback", "deadlocks", "conflicts", "tup_returned", "tup_fetched",
		"tup_inserted", "tup_updated", "tup_deleted", "temp_files", "blks_read", "blks_hit"}
	vals := make([]float64, len(names))
	ptrs := make([]any, len(names))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if rows.Next() {
		rows.Scan(ptrs...)
	}
	rows.Close()
	cancel()
	cur := map[string]float64{}
	for i, n := range names {
		cur[n] = vals[i]
	}
	own := map[string]float64{"xact_commit": float64(s.own)}
	s.own, s.ownSelect = 0, 0
	d := qrEvDeltas(s.prev, cur, nil, own)
	s.prev = cur
	return d, nil
}

func (s *qrEvServer) pgSecond() (qrLaneSecond, []qrEvLogLine) {
	ls := qrLaneSecond{Values: map[string]float64{}, States: map[string]int{}}
	var errs []string
	if s.has("activity") || s.has("processlist") {
		rows, cancel, err := s.q(`SELECT COALESCE(state,''), COALESCE(wait_event_type,''), COALESCE(wait_event,''), count(*),
			COALESCE(max(EXTRACT(EPOCH FROM clock_timestamp() - xact_start)), 0)
			FROM pg_stat_activity WHERE backend_type = 'client backend' AND pid <> pg_backend_pid()
			AND COALESCE(query,'') NOT LIKE $1 GROUP BY 1, 2, 3`, "%"+qrMarker+"-poll-%")
		if err == nil {
			waiting := 0
			for rows.Next() {
				var st, wt, we string
				var n int
				var oldest float64
				if rows.Scan(&st, &wt, &we, &n, &oldest) != nil {
					continue
				}
				key := st
				if wt != "" {
					key += " · " + wt + ":" + we
				}
				if key == "" {
					key = "(no state)"
				}
				if st != "idle" {
					ls.States[key] += n
				}
				ls.Values["backends"] += float64(n)
				switch st {
				case "active":
					ls.Values["active"] += float64(n)
				case "idle in transaction", "idle in transaction (aborted)":
					ls.Values["idle_in_txn"] += float64(n)
				}
				if wt == "Lock" {
					waiting += n
				}
				if oldest > ls.Values["xact_oldest_s"] {
					ls.Values["xact_oldest_s"] = round2(oldest)
				}
			}
			rows.Close()
			cancel()
			ls.Values["waiting_lock"] = float64(waiting)
			if waiting > 0 {
				ls.Blocked = s.pgBlocked()
			}
		} else {
			errs = append(errs, "activity: "+err.Error())
		}
	}
	if s.has("locks") {
		rows, cancel, err := s.q("SELECT count(*) FILTER (WHERE NOT granted), count(*) FROM pg_locks")
		if err == nil {
			var w, n float64
			if rows.Next() {
				rows.Scan(&w, &n)
			}
			rows.Close()
			cancel()
			ls.Values["locks_waiting"], ls.Values["locks"] = w, n
		}
	}
	if s.has("database") || s.has("status") {
		if d, err := s.pgCounters(); err == nil {
			for k, v := range d {
				ls.Values[k] = v
			}
		} else {
			errs = append(errs, "pg_stat_database: "+err.Error())
		}
	}
	if len(errs) > 0 {
		ls.Err = strings.Join(errs, "; ")
	}
	return ls, nil
}

// pgBlocked is each waiting backend with the backends that block it.
func (s *qrEvServer) pgBlocked() [][2]int64 {
	rows, cancel, err := s.q("SELECT pid, unnest(pg_blocking_pids(pid)) FROM pg_stat_activity WHERE wait_event_type = 'Lock' LIMIT 200")
	if err != nil {
		return nil
	}
	defer cancel()
	defer rows.Close()
	var out [][2]int64
	for rows.Next() {
		var a, b int64
		if rows.Scan(&a, &b) == nil {
			out = append(out, [2]int64{a, b})
		}
	}
	return out
}

func (s *qrEvServer) pgSnapshot(why []string) []qrEvSection {
	var out []qrEvSection
	if s.has("activity") || s.has("processlist") {
		out = append(out, s.table("Sessions", `SELECT pid, usename, datname, state, wait_event_type, wait_event,
			backend_xid, round(EXTRACT(EPOCH FROM clock_timestamp() - xact_start)::numeric, 1) AS xact_s,
			round(EXTRACT(EPOCH FROM clock_timestamp() - query_start)::numeric, 1) AS query_s,
			pg_blocking_pids(pid)::text AS blocked_by, query
			FROM pg_stat_activity WHERE backend_type = 'client backend' AND pid <> pg_backend_pid() ORDER BY xact_start NULLS LAST`))
	}
	if s.has("locks") {
		out = append(out, s.table("Locks", `SELECT l.pid, l.locktype, COALESCE(c.relname, l.relation::text) AS relation, l.mode, l.granted,
			l.transactionid::text, l.virtualxid FROM pg_locks l LEFT JOIN pg_class c ON c.oid = l.relation
			WHERE l.pid <> pg_backend_pid() ORDER BY l.granted, l.pid`))
	}
	if s.has("database") || s.has("status") {
		out = append(out, s.table("Database", `SELECT datname, xact_commit, xact_rollback, deadlocks, conflicts, temp_files,
			tup_inserted, tup_updated, tup_deleted FROM pg_stat_database WHERE datname IS NOT NULL`))
	}
	edge := len(why) > 0 && (why[0] == "run start" || why[0] == "run end")
	if s.pgStmts && edge && s.has("statements") {
		out = append(out, s.table("pg_stat_statements", `SELECT calls, round(total_exec_time::numeric, 1) AS total_ms,
			round(mean_exec_time::numeric, 2) AS mean_ms, rows, query FROM pg_stat_statements ORDER BY total_exec_time DESC LIMIT 30`))
	}
	return out
}

// qrEvPgReadings says who is at the head of a lock queue.
func qrEvPgReadings(snap *qrEvSnapshot) []string {
	sess := qrEvFind(snap, "Sessions")
	if sess == nil {
		return nil
	}
	pid, st, wt, by, xs := sess.col("pid"), sess.col("state"), sess.col("wait_event_type"), sess.col("blocked_by"), sess.col("xact_s")
	if pid < 0 || by < 0 || st < 0 {
		return nil
	}
	waiting := map[string]bool{}
	blockers := map[string]bool{}
	for _, r := range sess.Rows {
		b := strings.Trim(r[by], "{}")
		if b == "" || b == "NULL" {
			continue
		}
		waiting[r[pid]] = true
		for _, x := range strings.Split(b, ",") {
			blockers[strings.TrimSpace(x)] = true
		}
	}
	if len(waiting) == 0 {
		return nil
	}
	var roots []string
	for _, r := range sess.Rows {
		if blockers[r[pid]] && !waiting[r[pid]] {
			desc := fmt.Sprintf("pid %s (%s", r[pid], r[st])
			if xs >= 0 && r[xs] != "NULL" {
				desc += ", in its transaction for " + r[xs] + " s"
			}
			roots = append(roots, desc+")")
		}
	}
	out := []string{fmt.Sprintf("%d session(s) wait on locks (wait_event_type Lock); the head of the queue is %s, the blocker that is not itself waiting.",
		len(waiting), strings.Join(roots, ", "))}
	if wt >= 0 {
		for _, r := range sess.Rows {
			if blockers[r[pid]] && !waiting[r[pid]] && strings.HasPrefix(r[st], "idle in transaction") {
				out = append(out, "The blocker is idle in transaction: it holds its locks until it commits or rolls back, though it runs nothing.")
				break
			}
		}
	}
	return out
}

// pgRaise sets a parameter for the run with ALTER SYSTEM and a reload.
func (s *qrEvServer) pgRaise(name, value string) (qrEvSettingChange, error) {
	ch := qrEvSettingChange{Name: name, Set: value}
	if !qrEvSettingName.MatchString(name) {
		return ch, fmt.Errorf("not a parameter name")
	}
	rows, cancel, err := s.q("SELECT setting, context, COALESCE(sourcefile,'') FROM pg_settings WHERE name = $1", name)
	if err != nil {
		return ch, err
	}
	var setting, context, file string
	found := rows.Next()
	if found {
		rows.Scan(&setting, &context, &file)
	}
	rows.Close()
	cancel()
	if !found {
		return ch, fmt.Errorf("no parameter %q", name)
	}
	switch context {
	case "postmaster", "internal":
		return ch, fmt.Errorf("%s needs a restart to change", name)
	}
	ch.Before = setting
	if strings.HasSuffix(file, "postgresql.auto.conf") {
		ch.Before = setting + "\x00auto"
	}
	if err := s.exec("ALTER SYSTEM SET " + name + " = " + qrEvPgLiteral(value)); err != nil {
		return ch, err
	}
	if err := s.exec("SELECT pg_reload_conf()"); err != nil {
		return ch, err
	}
	time.Sleep(300 * time.Millisecond)
	if now, err := s.one("SELECT setting FROM pg_settings WHERE name = $1", name); err == nil {
		ch.Set = now
	}
	return ch, nil
}

// pgRestore puts a parameter back: to its earlier postgresql.auto.conf value, or reset
// when it came from elsewhere. A value changed during the run is left alone.
func (s *qrEvServer) pgRestore(ch *qrEvSettingChange) error {
	now, err := s.one("SELECT setting FROM pg_settings WHERE name = $1", ch.Name)
	if err != nil {
		return err
	}
	if now != ch.Set && now == strings.TrimSuffix(ch.Before, "\x00auto") {
		return qrEvAlreadyBack{}
	}
	if now != ch.Set {
		return fmt.Errorf("left as %s: it was changed during the run", now)
	}
	before, auto := strings.CutSuffix(ch.Before, "\x00auto")
	ch.Before = before
	stmt := "ALTER SYSTEM RESET " + ch.Name
	if auto {
		stmt = "ALTER SYSTEM SET " + ch.Name + " = " + qrEvPgLiteral(before)
	}
	if err := s.exec(stmt); err != nil {
		return err
	}
	return s.exec("SELECT pg_reload_conf()")
}

// qrEvPgLiteral quotes a parameter value.
func qrEvPgLiteral(v string) string {
	return "'" + strings.ReplaceAll(v, "'", "''") + "'"
}
