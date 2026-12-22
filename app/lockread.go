package main

// Reading sessions and lock waits: the one set of statements and row readers.
//
// Three places read them. A node's Activity (activity.go) asks through the client inside the node,
// the Database Explorer's Activity and waiting panel (dexwait_read.go) over their connection, and
// the Query Runner's evidence (queryrun_evidence_mysql.go, _pg.go) over its own. What a wait is,
// which sessions count and how a blocker is found are written here once, so that the three agree.
// The evidence keeps the servers' own column names in its snapshots, since its files are read long
// after the run; only the tables, joins and conditions are common there.

import "strconv"

// ---------------------------------------------------------------- MySQL family

const (
	// Row lock waits, 8.0 and later: w the wait, rt and bt the threads that wait and hold.
	lockMyWaits     = `performance_schema.data_lock_waits w`
	lockMyWaitsFrom = lockMyWaits + `
		LEFT JOIN performance_schema.threads rt ON rt.THREAD_ID = w.REQUESTING_THREAD_ID
		LEFT JOIN performance_schema.threads bt ON bt.THREAD_ID = w.BLOCKING_THREAD_ID`
	// … with the lock each is about: rl the one asked for, bl the one held.
	lockMyWaitsLocks = lockMyWaitsFrom + `
		JOIN performance_schema.data_locks rl ON rl.ENGINE_LOCK_ID = w.REQUESTING_ENGINE_LOCK_ID AND rl.ENGINE = w.ENGINE
		JOIN performance_schema.data_locks bl ON bl.ENGINE_LOCK_ID = w.BLOCKING_ENGINE_LOCK_ID AND bl.ENGINE = w.ENGINE`
	// Before 8.0, and MariaDB: r and b the transactions that wait and hold.
	lockMyWaitsOld = `information_schema.INNODB_LOCK_WAITS w
		JOIN information_schema.INNODB_TRX r ON r.trx_id = w.requesting_trx_id
		JOIN information_schema.INNODB_TRX b ON b.trx_id = w.blocking_trx_id`

	lockReadMyWaitCount = `SELECT COUNT(*) FROM ` + lockMyWaits
	lockReadMyWaits     = `SELECT REQUESTING_ENGINE_TRANSACTION_ID, BLOCKING_ENGINE_TRANSACTION_ID,
		rt.PROCESSLIST_ID AS REQUESTING_ID, bt.PROCESSLIST_ID AS BLOCKING_ID FROM ` + lockMyWaitsFrom
	// Every row lock, which can be millions: only for a snapshot, which keeps the first few hundred.
	lockReadMyLocks = `SELECT l.ENGINE_TRANSACTION_ID, t.PROCESSLIST_ID, l.OBJECT_SCHEMA, l.OBJECT_NAME, l.INDEX_NAME,
		l.LOCK_TYPE, l.LOCK_MODE, l.LOCK_STATUS, l.LOCK_DATA FROM performance_schema.data_locks l
		LEFT JOIN performance_schema.threads t ON t.THREAD_ID = l.THREAD_ID`
	lockReadMyWaiting = `SELECT trx_mysql_thread_id FROM information_schema.INNODB_TRX WHERE trx_state = 'LOCK WAIT'`

	// Statements running, with what each has read so far. More conditions go after it.
	lockReadMyRunning = `SELECT t.PROCESSLIST_ID, e.EVENT_NAME, ROUND(e.TIMER_WAIT/1e9, 1) AS ms,
		ROUND(e.LOCK_TIME/1e9, 1) AS lock_ms, e.ROWS_EXAMINED, e.ROWS_AFFECTED, e.SQL_TEXT
		FROM performance_schema.events_statements_current e JOIN performance_schema.threads t ON t.THREAD_ID = e.THREAD_ID
		WHERE t.PROCESSLIST_ID IS NOT NULL AND e.SQL_TEXT IS NOT NULL`
	// Metadata locks: m the lock, t the thread that has or wants it.
	lockMyMDL       = `performance_schema.metadata_locks m`
	lockMyMDLThread = `performance_schema.threads t ON t.THREAD_ID = m.OWNER_THREAD_ID`
	// … of every kind, with the session of each. The conditions go after it.
	lockReadMyMDL = `SELECT m.OBJECT_TYPE, m.OBJECT_SCHEMA, m.OBJECT_NAME, m.LOCK_TYPE, m.LOCK_DURATION, m.LOCK_STATUS,
		t.PROCESSLIST_ID, m.SOURCE FROM ` + lockMyMDL + `
		LEFT JOIN ` + lockMyMDLThread
	// … and those on the tables that somebody waits for, as Activity reads them.
	lockReadMyMDLWaits = `SELECT JSON_OBJECT('k','mdl','v', JSON_ARRAYAGG(JSON_OBJECT(
  't', t.PROCESSLIST_ID, 'obj', CONCAT_WS('.', m.OBJECT_SCHEMA, m.OBJECT_NAME), 'type', m.LOCK_TYPE, 'status', m.LOCK_STATUS)))
  FROM ` + lockMyMDL + ` JOIN ` + lockMyMDLThread + `
  WHERE m.OBJECT_TYPE = 'TABLE' AND t.PROCESSLIST_ID IS NOT NULL AND (m.OBJECT_SCHEMA, m.OBJECT_NAME) IN
  (SELECT OBJECT_SCHEMA, OBJECT_NAME FROM performance_schema.metadata_locks WHERE LOCK_STATUS = 'PENDING' AND OBJECT_TYPE = 'TABLE')`
	lockReadMyInnoDB = "SHOW ENGINE INNODB STATUS"
)

// ---------------------------------------------------------------- PostgreSQL

const (
	// The clients' sessions, but the one asking.
	lockPGClients = `pg_stat_activity a WHERE a.pid <> pg_backend_pid() AND a.backend_type = 'client backend'`
	// Whom a session waits for. The lock manager is asked for each session it is written for.
	lockPGBlockers = `pg_blocking_pids(a.pid)`
	// The same, asked only for a session that says it waits for a lock. A parallel query whose worker
	// waits says otherwise, so this is for reading often, or on a server with many connections.
	lockPGBlockersFew = `CASE WHEN a.wait_event_type = 'Lock' THEN ` + lockPGBlockers + ` ELSE '{}'::int[] END`

	// What a session is doing, as lockPGSession reads it.
	lockPGState = `'id', a.pid, 'cmd', a.state, 'wtype', a.wait_event_type, 'wait', a.wait_event,
    'trxAge', extract(epoch from now() - a.xact_start), 'blockedBy', `
	// … and who it is.
	lockPGWho = `, 'user', a.usename, 'host', coalesce(a.client_addr::text, a.client_hostname, 'local'), 'db', a.datname,
    'time', extract(epoch from now() - coalesce(a.state_change, a.backend_start)),
    'qtime', extract(epoch from now() - a.query_start), 'info', left(a.query, 4000), 'app', a.application_name`

	lockReadPGSessions = `SELECT coalesce(json_agg(json_build_object(` + lockPGState + lockPGBlockers + lockPGWho + `)), '[]')
   FROM ` + lockPGClients
	// For every second of a run: without the texts.
	lockReadPGStates = `SELECT coalesce(json_agg(json_build_object(` + lockPGState + lockPGBlockersFew + `)), '[]')
   FROM ` + lockPGClients

	lockPGLocks = `pg_locks l`
	// A row wait in PostgreSQL is a wait on the writer's transaction id, so the lock's object
	// names the table the waiter is writing to. A table of another database than the one this is asked
	// in is only a number here: it comes as {database/number}, for pgNameRelations.
	lockReadPGWaits = `SELECT coalesce(json_agg(json_build_object('pid', l.pid, 'type', l.locktype, 'mode', l.mode,
    'object', coalesce(CASE n.nspname WHEN 'public' THEN '' ELSE n.nspname || '.' END || c.relname, '{' || d.datname || '/' || l.relation || '}',
      (SELECT 'a row in ' || string_agg(DISTINCT coalesce(CASE n2.nspname WHEN 'public' THEN '' ELSE n2.nspname || '.' END || c2.relname, '{' || d2.datname || '/' || l2.relation || '}'), ', ') || ' (transaction ' || l.transactionid || ')'
         FROM pg_locks l2 JOIN pg_database d2 ON d2.oid = l2.database
         LEFT JOIN pg_class c2 ON c2.oid = l2.relation AND d2.datname = current_database()
         LEFT JOIN pg_namespace n2 ON n2.oid = c2.relnamespace
        WHERE l2.pid = l.pid AND l2.granted AND l2.locktype = 'relation' AND coalesce(c2.relkind, 'r') IN ('r', 'p')
          AND l2.mode IN ('RowExclusiveLock', 'RowShareLock')),
      'transaction ' || l.transactionid, l.virtualxid))), '[]')
   FROM ` + lockPGLocks + ` LEFT JOIN pg_database d ON d.oid = l.database
   LEFT JOIN pg_class c ON c.oid = l.relation AND (l.database = 0 OR d.datname = current_database())
   LEFT JOIN pg_namespace n ON n.oid = c.relnamespace WHERE NOT l.granted`
	lockReadPGLockCount = `SELECT count(*) FILTER (WHERE NOT l.granted), count(*) FROM ` + lockPGLocks
	// Every lock but the asking session's own, for a snapshot.
	lockReadPGLocks = `SELECT l.pid, l.locktype, COALESCE(c.relname, l.relation::text) AS relation, l.mode, l.granted,
			l.transactionid::text, l.virtualxid FROM ` + lockPGLocks + ` LEFT JOIN pg_class c ON c.oid = l.relation
			WHERE l.pid <> pg_backend_pid() ORDER BY l.granted, l.pid`

	// The evidence's snapshot of the sessions.
	lockReadPGSnapshot = `SELECT a.pid, a.usename, a.datname, a.state, a.wait_event_type, a.wait_event,
			a.backend_xid, round(EXTRACT(EPOCH FROM clock_timestamp() - a.xact_start)::numeric, 1) AS xact_s,
			round(EXTRACT(EPOCH FROM clock_timestamp() - a.query_start)::numeric, 1) AS query_s,
			` + lockPGBlockers + `::text AS blocked_by, a.query
			FROM ` + lockPGClients + ` ORDER BY a.xact_start NULLS LAST`
)

// lockPGSession is one session of lockReadPGSessions or lockReadPGStates.
type lockPGSession struct {
	ID, Time, Qtime, TrxAge                     jnum
	User, Host, DB, Cmd, Wtype, Wait, Info, App string
	BlockedBy                                   []jnum
}

// lockPairs is each waiting session with the sessions that block it, at most max pairs.
func lockPairs(list []lockPGSession, max int) [][2]int64 {
	var out [][2]int64
	for _, s := range list {
		w, err := strconv.ParseInt(s.ID.String(), 10, 64)
		for _, b := range s.BlockedBy {
			h, herr := strconv.ParseInt(b.String(), 10, 64)
			if err == nil && herr == nil && len(out) < max {
				out = append(out, [2]int64{w, h})
			}
		}
	}
	return out
}
