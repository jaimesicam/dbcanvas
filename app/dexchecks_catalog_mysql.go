package main

import (
	"fmt"
	"slices"
	"strings"
)

// The checks for the MySQL family: MySQL and Percona Server, PXC and MariaDB. Where the products
// keep a thing in different places a check has a statement for each. Only what was run is in
// Verified; those for 5.7, and the MariaDB ones that need its performance schema, are written from the
// manuals.

var dexOnMySQL80 = []string{"MySQL 8.0", "MySQL 8.4"}

func dexMyFix(verb string) func(dexCheckRow) string {
	return func(r dexCheckRow) string {
		t := dexQuoteIdent(dexMySQL, r["database_name"]) + "." + dexQuoteIdent(dexMySQL, r["table_name"])
		return "ALTER TABLE " + t + " " + dexFillRow(verb, dexCheckRow{"index": dexQuoteIdent(dexMySQL, r["index_name"])}) + ";"
	}
}

var dexChecksMySQL = []dexCheck{
	// ---------------------------------------------------------------- sessions
	{ID: "mysql-long-transactions", Engine: dexMySQL, Category: "Sessions and locks", Title: "Long transactions",
		Answers: "Which transactions have been open the longest, and what are they doing?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT t.trx_mysql_thread_id AS session_id, TIMESTAMPDIFF(SECOND, t.trx_started, NOW()) AS seconds,
       t.trx_state AS state, p.USER AS account, p.HOST AS client, p.COMMAND AS command,
       t.trx_rows_locked AS rows_locked, t.trx_rows_modified AS rows_modified,
       t.trx_isolation_level AS isolation, LEFT(COALESCE(t.trx_query, ''), 500) AS statement
FROM information_schema.INNODB_TRX t
LEFT JOIN information_schema.PROCESSLIST p ON p.ID = t.trx_mysql_thread_id
ORDER BY t.trx_started`}},
		Cols: dexCheckCols("seconds", "How long the transaction has been open.", "state", "RUNNING, or LOCK WAIT while it waits for a row.",
			"command", "Sleep means the client has the transaction open and is not running anything.",
			"rows_locked", "Rows it holds locks on, roughly.", "rows_modified", "Rows it changed, which a rollback would have to undo."),
		Look: dexCheckLooks("seconds > 60", "Open for {seconds} s. Old row versions are kept for as long as it is open, and its locks are held.",
			"rows_modified > 100000", "{rows_modified} rows changed and not committed. A rollback takes about as long as the changes did.")},
	{ID: "mysql-idle-in-transaction", Engine: dexMySQL, Category: "Sessions and locks", Title: "Idle with a transaction open",
		Answers: "Which clients opened a transaction and then stopped sending statements?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT p.ID AS session_id, p.USER AS account, p.HOST AS client, p.TIME AS idle_seconds,
       TIMESTAMPDIFF(SECOND, t.trx_started, NOW()) AS transaction_seconds,
       t.trx_rows_locked AS rows_locked, t.trx_rows_modified AS rows_modified
FROM information_schema.INNODB_TRX t
JOIN information_schema.PROCESSLIST p ON p.ID = t.trx_mysql_thread_id
WHERE p.COMMAND = 'Sleep'
ORDER BY p.TIME DESC`}},
		Cols: dexCheckCols("idle_seconds", "Since the client last sent a statement.", "transaction_seconds", "Since the transaction began.",
			"rows_locked", "Rows other sessions may be waiting for."),
		Look: dexCheckLooks("idle_seconds > 10", "Idle for {idle_seconds} s with a transaction open: usually an application that does something else before it commits.")},
	{ID: "mysql-lock-waits", Engine: dexMySQL, Category: "Sessions and locks", Title: "Sessions waiting on row locks",
		Answers: "Who waits for a row, and which session holds it?",
		Stmts: []dexCheckStmt{
			{Flavor: "mysql", Min: "8.0", Verified: dexOnMySQL80, Text: `SELECT TIMESTAMPDIFF(SECOND, w.trx_wait_started, NOW()) AS waiting_seconds,
       w.trx_mysql_thread_id AS waiting_session, LEFT(COALESCE(w.trx_query, ''), 300) AS waiting_statement,
       b.trx_mysql_thread_id AS blocking_session, LEFT(COALESCE(b.trx_query, ''), 300) AS blocking_statement,
       TIMESTAMPDIFF(SECOND, b.trx_started, NOW()) AS blocking_seconds,
       l.OBJECT_SCHEMA AS database_name, l.OBJECT_NAME AS table_name, l.INDEX_NAME AS index_name,
       l.LOCK_MODE AS lock_mode, l.LOCK_DATA AS lock_data
FROM performance_schema.data_lock_waits d
JOIN information_schema.INNODB_TRX w ON w.trx_id = d.REQUESTING_ENGINE_TRANSACTION_ID
JOIN information_schema.INNODB_TRX b ON b.trx_id = d.BLOCKING_ENGINE_TRANSACTION_ID
JOIN performance_schema.data_locks l ON l.ENGINE_LOCK_ID = d.REQUESTING_ENGINE_LOCK_ID AND l.ENGINE = d.ENGINE
ORDER BY waiting_seconds DESC`},
			{Text: `SELECT TIMESTAMPDIFF(SECOND, w.trx_wait_started, NOW()) AS waiting_seconds,
       w.trx_mysql_thread_id AS waiting_session, LEFT(COALESCE(w.trx_query, ''), 300) AS waiting_statement,
       b.trx_mysql_thread_id AS blocking_session, LEFT(COALESCE(b.trx_query, ''), 300) AS blocking_statement,
       TIMESTAMPDIFF(SECOND, b.trx_started, NOW()) AS blocking_seconds,
       l.lock_table AS table_name, l.lock_index AS index_name, l.lock_mode, l.lock_data
FROM information_schema.INNODB_LOCK_WAITS d
JOIN information_schema.INNODB_TRX w ON w.trx_id = d.requesting_trx_id
JOIN information_schema.INNODB_TRX b ON b.trx_id = d.blocking_trx_id
JOIN information_schema.INNODB_LOCKS l ON l.lock_id = d.requested_lock_id
ORDER BY waiting_seconds DESC`}},
		Cols: dexCheckCols("waiting_statement", "What cannot go on.", "blocking_statement", "What the holder runs now. Empty: it is idle, and the statement that took the lock is over.",
			"lock_mode", "X is exclusive, S shared; GAP locks the space before a row.", "lock_data", "The key of the row."),
		Look: dexCheckLooks("blocking_statement = ", "Session {blocking_session} holds the lock and runs nothing: it has to commit, roll back or be ended.",
			"waiting_seconds > 5", "Waiting for {waiting_seconds} s. It gives up at innodb_lock_wait_timeout (50 s unless changed).")},
	{ID: "mysql-metadata-locks", Engine: dexMySQL, Category: "Sessions and locks", Title: "Metadata lock waits",
		Answers: "Which statements wait for a table's definition, such as an ALTER behind an open transaction?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT w.OBJECT_SCHEMA AS database_name, w.OBJECT_NAME AS table_name,
       wt.PROCESSLIST_ID AS waiting_session, w.LOCK_TYPE AS wants, wt.PROCESSLIST_TIME AS waiting_seconds,
       LEFT(COALESCE(wt.PROCESSLIST_INFO, ''), 300) AS waiting_statement,
       ht.PROCESSLIST_ID AS holding_session, h.LOCK_TYPE AS holds, ht.PROCESSLIST_COMMAND AS holder_command
FROM performance_schema.metadata_locks w
JOIN performance_schema.metadata_locks h ON h.OBJECT_TYPE = w.OBJECT_TYPE AND h.OBJECT_SCHEMA <=> w.OBJECT_SCHEMA
     AND h.OBJECT_NAME <=> w.OBJECT_NAME AND h.LOCK_STATUS = 'GRANTED' AND h.OWNER_THREAD_ID <> w.OWNER_THREAD_ID
JOIN performance_schema.threads wt ON wt.THREAD_ID = w.OWNER_THREAD_ID
JOIN performance_schema.threads ht ON ht.THREAD_ID = h.OWNER_THREAD_ID
WHERE w.LOCK_STATUS = 'PENDING' AND w.OBJECT_TYPE = 'TABLE'
ORDER BY waiting_seconds DESC`}},
		Cols: dexCheckCols("wants", "The lock asked for: EXCLUSIVE for a change of the table.", "holds", "The lock in the way. Any open transaction that read the table has one.",
			"holder_command", "Sleep means the holder is idle in its transaction."),
		Look: dexCheckLooks("", "Everything that uses {database_name}.{table_name} after this one waits as well, reads included.")},
	{ID: "mysql-running-now", Engine: dexMySQL, Category: "Sessions and locks", Title: "Statements running now",
		Answers: "What is the server working on, longest first?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT ID AS session_id, USER AS account, HOST AS client, DB AS database_name, TIME AS seconds,
       STATE AS state, LEFT(INFO, 500) AS statement
FROM information_schema.PROCESSLIST
WHERE COMMAND NOT IN ('Sleep', 'Daemon', 'Binlog Dump', 'Binlog Dump GTID') AND ID <> CONNECTION_ID()
  AND COALESCE(INFO, '') NOT LIKE '%dbcanvas-dex%'
ORDER BY TIME DESC`}},
		Cols: dexCheckCols("seconds", "In the current state. For a replication thread, how far behind it is.", "state", "What the server says it is doing, such as Sending data or Waiting for table metadata lock."),
		Look: dexCheckLooks("seconds > 30 and account != system user and account != event_scheduler", "Running for {seconds} s.",
			"state ~ waiting for", "Not working: {state}.")},
	{ID: "mysql-sessions-by-account", Engine: dexMySQL, Category: "Sessions and locks", Title: "Sessions by account and client",
		Answers: "Who is connected, from where, and how many are only idle?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT USER AS account, SUBSTRING_INDEX(HOST, ':', 1) AS client, COUNT(*) AS sessions,
       SUM(COMMAND = 'Sleep') AS idle, MAX(IF(COMMAND = 'Sleep', TIME, 0)) AS longest_idle_seconds
FROM information_schema.PROCESSLIST
GROUP BY account, client ORDER BY sessions DESC`}},
		Cols: dexCheckCols("sessions", "Connections open now.", "idle", "Of them, how many run nothing.")},
	{ID: "mysql-connection-use", Engine: dexMySQL, Category: "Sessions and locks", Title: "Connections against the limit",
		Answers: "How close has the server been to refusing connections?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT CAST(MAX(IF(s.VARIABLE_NAME = 'Threads_connected', s.VARIABLE_VALUE, 0)) AS UNSIGNED) AS connected,
       CAST(MAX(IF(s.VARIABLE_NAME = 'Threads_running', s.VARIABLE_VALUE, 0)) AS UNSIGNED) AS running,
       CAST(MAX(IF(s.VARIABLE_NAME = 'Max_used_connections', s.VARIABLE_VALUE, 0)) AS UNSIGNED) AS most_ever,
       @@GLOBAL.max_connections AS max_connections,
       ROUND(100 * MAX(IF(s.VARIABLE_NAME = 'Max_used_connections', s.VARIABLE_VALUE, 0)) / @@GLOBAL.max_connections, 1) AS most_ever_percent,
       CAST(MAX(IF(s.VARIABLE_NAME = 'Connection_errors_max_connections', s.VARIABLE_VALUE, 0)) AS UNSIGNED) AS refused
FROM {status} s
WHERE s.VARIABLE_NAME IN ('Threads_connected', 'Threads_running', 'Max_used_connections', 'Connection_errors_max_connections')`}},
		Cols: dexCheckCols("most_ever", "The most at one time since the server started.", "refused", "Connections turned away because the limit was reached."),
		Look: dexCheckLooks("refused > 0", "{refused} connections were refused with \"Too many connections\".",
			"most_ever_percent > 80", "The server has been at {most_ever_percent} % of max_connections.")},
	{ID: "mysql-connection-errors", Engine: dexMySQL, Category: "Sessions and locks", Title: "Failed and dropped connections",
		Answers: "Are clients failing to connect, or leaving without saying so?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT VARIABLE_NAME AS name, CAST(VARIABLE_VALUE AS UNSIGNED) AS value
FROM {status} WHERE VARIABLE_NAME LIKE 'Aborted%' OR VARIABLE_NAME LIKE 'Connection_errors%' ORDER BY name`}},
		Cols: dexCheckCols("value", "Counted since the server started. Aborted_connects never got in; Aborted_clients got in and then vanished."),
		Look: dexCheckLooks("name = Aborted_connects and value > 0", "{value} attempts did not get in: a wrong password, no privilege on the database, or a broken handshake. The error log says which at log_error_verbosity 3.",
			"name = Aborted_clients and value > 0", "{value} clients went without closing: killed, timed out by wait_timeout, or a packet over max_allowed_packet.")},
	{ID: "mysql-xa-prepared", Engine: dexMySQL, Category: "Sessions and locks", Title: "Prepared XA transactions",
		Answers: "Is a distributed transaction prepared and never finished?",
		Stmts:   []dexCheckStmt{{Verified: dexOnMySQL80, Text: `XA RECOVER`}},
		Cols:    dexCheckCols("data", "The transaction's name, for XA COMMIT or XA ROLLBACK."),
		Look:    dexCheckLooks("", "Prepared and waiting for XA COMMIT or XA ROLLBACK. It keeps its locks, over a restart too.")},

	// ---------------------------------------------------------------- statements
	{ID: "mysql-top-statements", Engine: dexMySQL, Category: "Statements", Title: "Top statements by time",
		Answers: "Which statements has the server spent the most time on?",
		Stmts: []dexCheckStmt{
			{Flavor: "mysql", Min: "8.0", Verified: dexOnMySQL80, Text: `SELECT SCHEMA_NAME AS database_name, COUNT_STAR AS runs, ROUND(SUM_TIMER_WAIT / 1e12, 3) AS total_seconds,
       ROUND(AVG_TIMER_WAIT / 1e9, 2) AS average_ms, ROUND(MAX_TIMER_WAIT / 1e9, 2) AS longest_ms,
       SUM_ROWS_EXAMINED AS rows_examined, SUM_ROWS_SENT AS rows_sent, LEFT(DIGEST_TEXT, 500) AS statement, LAST_SEEN AS last_seen
FROM performance_schema.events_statements_summary_by_digest
WHERE DIGEST_TEXT IS NOT NULL AND COALESCE(QUERY_SAMPLE_TEXT, '') NOT LIKE '%dbcanvas-dex%'
ORDER BY SUM_TIMER_WAIT DESC LIMIT 25`},
			{Text: `SELECT SCHEMA_NAME AS database_name, COUNT_STAR AS runs, ROUND(SUM_TIMER_WAIT / 1e12, 3) AS total_seconds,
       ROUND(AVG_TIMER_WAIT / 1e9, 2) AS average_ms, ROUND(MAX_TIMER_WAIT / 1e9, 2) AS longest_ms,
       SUM_ROWS_EXAMINED AS rows_examined, SUM_ROWS_SENT AS rows_sent, LEFT(DIGEST_TEXT, 500) AS statement, LAST_SEEN AS last_seen
FROM performance_schema.events_statements_summary_by_digest
WHERE DIGEST_TEXT IS NOT NULL ORDER BY SUM_TIMER_WAIT DESC LIMIT 25`}},
		Cols: dexCheckCols("total_seconds", "Over every run since the statistics were last cleared.", "rows_examined", "Rows read to find the ones sent.",
			"statement", "With its values taken out, so every run of one statement counts together."),
		Look: dexCheckLooks("average_ms > 1000", "Takes {average_ms} ms on average.")},
	{ID: "mysql-full-scans", Engine: dexMySQL, Category: "Statements", Title: "Statements that read far more than they return",
		Answers: "Which statements examine many rows for each one they send, or use no index?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT SCHEMA_NAME AS database_name, COUNT_STAR AS runs, SUM_NO_INDEX_USED AS runs_without_index,
       ROUND(SUM_ROWS_EXAMINED / COUNT_STAR) AS examined_per_run, ROUND(SUM_ROWS_SENT / COUNT_STAR, 1) AS sent_per_run,
       ROUND(SUM_ROWS_EXAMINED / GREATEST(SUM_ROWS_SENT, 1)) AS examined_per_sent, LEFT(DIGEST_TEXT, 500) AS statement
FROM performance_schema.events_statements_summary_by_digest
WHERE COALESCE(SCHEMA_NAME, '') {db} AND SUM_ROWS_EXAMINED > 0 AND (SUM_NO_INDEX_USED > 0 OR SUM_ROWS_EXAMINED > 100 * GREATEST(SUM_ROWS_SENT, 1))
ORDER BY SUM_ROWS_EXAMINED DESC LIMIT 25`}},
		Cols: dexCheckCols("runs_without_index", "Runs that read a whole table.", "examined_per_sent", "Rows read for each row returned. A COUNT or a SUM reads many by nature."),
		Look: dexCheckLooks("examined_per_run > 10000", "Reads {examined_per_run} rows a run. An index on what it filters by may help; ask for its plan.")},
	{ID: "mysql-disk-temp", Engine: dexMySQL, Category: "Statements", Title: "Statements that write temporary tables to disk",
		Answers: "Which statements sort or group more than fits in memory?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT SCHEMA_NAME AS database_name, COUNT_STAR AS runs, SUM_CREATED_TMP_TABLES AS temporary_tables,
       SUM_CREATED_TMP_DISK_TABLES AS on_disk, SUM_SORT_MERGE_PASSES AS sort_merge_passes, SUM_SORT_ROWS AS rows_sorted,
       LEFT(DIGEST_TEXT, 500) AS statement
FROM performance_schema.events_statements_summary_by_digest
WHERE COALESCE(SCHEMA_NAME, '') {db} AND (SUM_CREATED_TMP_DISK_TABLES > 0 OR SUM_SORT_MERGE_PASSES > 0)
ORDER BY SUM_CREATED_TMP_DISK_TABLES DESC, SUM_SORT_MERGE_PASSES DESC LIMIT 25`}},
		Cols: dexCheckCols("on_disk", "Temporary tables that did not fit in memory. MySQL 8.0's TempTable engine can spill to a mapped file without counting it here.", "sort_merge_passes", "Sorts that did not fit in sort_buffer_size."),
		Look: dexCheckLooks("on_disk > 0", "{on_disk} temporary tables went to disk in {runs} runs.")},
	{ID: "mysql-statement-errors", Engine: dexMySQL, Category: "Statements", Title: "Statements that fail or warn",
		Answers: "Which statements end in an error or a warning, and how often?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT SCHEMA_NAME AS database_name, COUNT_STAR AS runs, SUM_ERRORS AS errors, SUM_WARNINGS AS warnings,
       LEFT(DIGEST_TEXT, 500) AS statement, LAST_SEEN AS last_seen
FROM performance_schema.events_statements_summary_by_digest
WHERE COALESCE(SCHEMA_NAME, '') {db} AND (SUM_ERRORS > 0 OR SUM_WARNINGS > 0)
ORDER BY SUM_ERRORS DESC, SUM_WARNINGS DESC LIMIT 25`}},
		Look: dexCheckLooks("errors > 0", "{errors} of {runs} runs failed. The errors themselves are in the application's log.")},
	{ID: "mysql-scan-counters", Engine: dexMySQL, Category: "Statements", Title: "How rows are being read",
		Answers: "Does the server mostly look rows up, or scan for them?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT VARIABLE_NAME AS name, CAST(VARIABLE_VALUE AS UNSIGNED) AS value FROM {status}
WHERE VARIABLE_NAME IN ('Handler_read_key', 'Handler_read_next', 'Handler_read_rnd', 'Handler_read_rnd_next', 'Handler_read_first',
  'Select_scan', 'Select_full_join', 'Select_range_check', 'Sort_merge_passes', 'Created_tmp_tables', 'Created_tmp_disk_tables')
ORDER BY name`}},
		Cols: dexCheckCols("value", "Since the server started. Handler_read_key is a lookup by an index; Handler_read_rnd_next is the next row of a scan."),
		Look: dexCheckLooks("name = Select_full_join and value > 0", "{value} joins read a whole table for each row of another: an index on the joined column is missing.",
			"name = Select_range_check and value > 0", "{value} joins looked for a usable index again for every row.")},

	// ---------------------------------------------------------------- InnoDB
	{ID: "mysql-buffer-pool", Engine: dexMySQL, Category: "InnoDB", Title: "Buffer pool use",
		Answers: "Is the data that is being read in memory?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT ROUND(@@GLOBAL.innodb_buffer_pool_size / 1048576) AS size_mb,
       ROUND(100 * v.data / NULLIF(v.total, 0), 1) AS data_percent, ROUND(100 * v.dirty / NULLIF(v.total, 0), 1) AS dirty_percent,
       v.requests AS read_requests, v.disk AS read_from_disk, ROUND(100 - 100 * v.disk / NULLIF(v.requests, 0), 3) AS hit_percent, v.waits AS waits_for_free
FROM (SELECT MAX(IF(VARIABLE_NAME = 'Innodb_buffer_pool_pages_data', VARIABLE_VALUE + 0, 0)) AS data,
             MAX(IF(VARIABLE_NAME = 'Innodb_buffer_pool_pages_total', VARIABLE_VALUE + 0, 0)) AS total,
             MAX(IF(VARIABLE_NAME = 'Innodb_buffer_pool_pages_dirty', VARIABLE_VALUE + 0, 0)) AS dirty,
             MAX(IF(VARIABLE_NAME = 'Innodb_buffer_pool_read_requests', VARIABLE_VALUE + 0, 0)) AS requests,
             MAX(IF(VARIABLE_NAME = 'Innodb_buffer_pool_reads', VARIABLE_VALUE + 0, 0)) AS disk,
             MAX(IF(VARIABLE_NAME = 'Innodb_buffer_pool_wait_free', VARIABLE_VALUE + 0, 0)) AS waits
      FROM {status} WHERE VARIABLE_NAME LIKE 'Innodb_buffer_pool%') v`}},
		Cols: dexCheckCols("hit_percent", "Reads answered from memory, since the server started. Low just after a start, whatever the size.", "dirty_percent", "Pages changed and not yet written.",
			"waits_for_free", "Times a statement had to wait for a page to be written out first."),
		Look: dexCheckLooks("waits_for_free > 0", "Statements waited {waits_for_free} times for a free page: writes come faster than pages are flushed.",
			"hit_percent < 95 and read_requests > 1000000", "{hit_percent} % of reads came from memory. The data in use may be larger than the buffer pool.")},
	{ID: "mysql-redo-log", Engine: dexMySQL, Category: "InnoDB", Title: "Redo log",
		Answers: "Is the redo log large enough for the writes?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT VARIABLE_NAME AS name, VARIABLE_VALUE AS value FROM {status}
WHERE VARIABLE_NAME IN ('Innodb_os_log_written', 'Innodb_log_waits', 'Innodb_log_write_requests', 'Innodb_redo_log_capacity_resized', 'Innodb_redo_log_logical_size', 'Uptime')
UNION ALL
SELECT VARIABLE_NAME, VARIABLE_VALUE FROM {variables}
WHERE VARIABLE_NAME IN ('innodb_redo_log_capacity', 'innodb_log_file_size', 'innodb_log_files_in_group', 'innodb_log_buffer_size')`}},
		Cols: dexCheckCols("value", "Innodb_os_log_written is bytes since the start: over Uptime, it is how fast the log fills. innodb_redo_log_capacity replaced the file size and count in 8.0.30."),
		Look: dexCheckLooks("name = Innodb_log_waits and value > 0", "Statements waited {value} times for room in the log buffer (innodb_log_buffer_size).")},
	{ID: "mysql-history-list", Engine: dexMySQL, Category: "InnoDB", Title: "History list length",
		Answers: "Is purge keeping up with old row versions?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT NAME AS name, COUNT AS value
FROM information_schema.INNODB_METRICS WHERE NAME IN ('trx_rseg_history_len', 'purge_del_mark_records', 'purge_dml_delay_usec')`}},
		Cols: dexCheckCols("value", "trx_rseg_history_len: transactions whose old row versions are not removed yet. Reads get slower as it grows."),
		Look: dexCheckLooks("name = trx_rseg_history_len and value > 100000", "{value} transactions are waiting for purge. Look for the oldest open transaction first.")},
	{ID: "mysql-innodb-status", Engine: dexMySQL, Category: "InnoDB", Title: "InnoDB status, by section",
		Answers: "What does the InnoDB monitor say: semaphores, the latest deadlock, transactions, log and buffer pool?",
		Stmts:   []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SHOW ENGINE INNODB STATUS`}}, Shape: "innodb",
		Cols: dexCheckCols("section", "One part of the report.", "text", "As the server wrote it. Open the cell to read it."),
		Look: dexCheckLooks("section ~ DEADLOCK", "The last deadlock only. Set innodb_print_all_deadlocks to have each one in the error log.",
			"section ~ FOREIGN KEY ERROR", "The last statement that broke a foreign key.")},
	{ID: "mysql-table-io", Engine: dexMySQL, Category: "InnoDB", Title: "Busiest tables",
		Answers: "Which tables do reads and writes go to?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT OBJECT_SCHEMA AS database_name, OBJECT_NAME AS table_name, COUNT_READ AS rows_read, COUNT_INSERT AS inserted,
       COUNT_UPDATE AS updated, COUNT_DELETE AS deleted, ROUND(SUM_TIMER_WAIT / 1e12, 3) AS seconds
FROM performance_schema.table_io_waits_summary_by_table
WHERE OBJECT_SCHEMA {db} AND COUNT_STAR > 0 ORDER BY SUM_TIMER_WAIT DESC LIMIT 50`}},
		Cols: dexCheckCols("seconds", "Spent on this table's rows since the statistics began, waits for locks included.")},
	{ID: "mysql-file-io", Engine: dexMySQL, Category: "InnoDB", Title: "Busiest files",
		Answers: "Which files is the server reading and writing?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT SUBSTRING_INDEX(FILE_NAME, '/', -2) AS file, SUBSTRING_INDEX(EVENT_NAME, '/', -1) AS kind, COUNT_READ AS n_reads, ROUND(SUM_NUMBER_OF_BYTES_READ / 1048576, 1) AS read_mb,
       COUNT_WRITE AS n_writes, ROUND(SUM_NUMBER_OF_BYTES_WRITE / 1048576, 1) AS written_mb, COUNT_MISC AS syncs_and_others, ROUND(SUM_TIMER_WAIT / 1e12, 3) AS seconds
FROM performance_schema.file_summary_by_instance WHERE COUNT_STAR > 0 ORDER BY SUM_TIMER_WAIT DESC LIMIT 25`}},
		Cols: dexCheckCols("file", "The last two parts of the path.", "kind", "What the server uses the file for.")},
	{ID: "mysql-memory", Engine: dexMySQL, Category: "InnoDB", Title: "Memory by component",
		Answers: "What holds the server's memory?",
		Stmts: []dexCheckStmt{{Flavor: "mysql", Verified: dexOnMySQL80, Text: `SELECT SUBSTRING_INDEX(EVENT_NAME, 'memory/', -1) AS component, ROUND(CURRENT_NUMBER_OF_BYTES_USED / 1048576, 1) AS used_mb,
       ROUND(HIGH_NUMBER_OF_BYTES_USED / 1048576, 1) AS most_mb, CURRENT_COUNT_USED AS allocations
FROM performance_schema.memory_summary_global_by_event_name
WHERE CURRENT_NUMBER_OF_BYTES_USED > 0 ORDER BY CURRENT_NUMBER_OF_BYTES_USED DESC LIMIT 30`},
			{Flavor: "mariadb", Min: "10.5", Text: `SELECT SUBSTRING_INDEX(EVENT_NAME, 'memory/', -1) AS component, ROUND(CURRENT_NUMBER_OF_BYTES_USED / 1048576, 1) AS used_mb,
       ROUND(HIGH_NUMBER_OF_BYTES_USED / 1048576, 1) AS most_mb, CURRENT_COUNT_USED AS allocations
FROM performance_schema.memory_summary_global_by_event_name
WHERE CURRENT_NUMBER_OF_BYTES_USED > 0 ORDER BY CURRENT_NUMBER_OF_BYTES_USED DESC LIMIT 30`}},
		Needs: "MariaDB counts memory by component from 10.5.",
		Cols:  dexCheckCols("used_mb", "Now. Only what the server's own instruments count, so the process can be larger.", "most_mb", "The most at one time.")},
	{ID: "mysql-table-cache", Engine: dexMySQL, Category: "InnoDB", Title: "Table cache",
		Answers: "Are tables being opened again and again?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT VARIABLE_NAME AS name, VARIABLE_VALUE AS value FROM {status}
WHERE VARIABLE_NAME IN ('Open_tables', 'Opened_tables', 'Table_open_cache_hits', 'Table_open_cache_misses', 'Table_open_cache_overflows', 'Uptime')
UNION ALL SELECT VARIABLE_NAME, VARIABLE_VALUE FROM {variables} WHERE VARIABLE_NAME IN ('table_open_cache', 'table_definition_cache', 'open_files_limit')`}},
		Cols: dexCheckCols("value", "Opened_tables counts since the start; Open_tables is now."),
		Look: dexCheckLooks("name = Table_open_cache_overflows and value > 0", "{value} tables were closed to make room (table_open_cache).")},

	// ---------------------------------------------------------------- schema
	{ID: "mysql-largest-tables", Engine: dexMySQL, Category: "Tables and indexes", Title: "Largest tables",
		Answers: "What takes the space, and is it rows or indexes?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT TABLE_SCHEMA AS database_name, TABLE_NAME AS table_name, ENGINE AS engine, TABLE_ROWS AS rows_estimate,
       ROUND(DATA_LENGTH / 1048576, 1) AS data_mb, ROUND(INDEX_LENGTH / 1048576, 1) AS index_mb, ROUND((DATA_LENGTH + INDEX_LENGTH) / 1048576, 1) AS total_mb
FROM information_schema.TABLES WHERE TABLE_SCHEMA {db} AND TABLE_TYPE = 'BASE TABLE'
ORDER BY DATA_LENGTH + INDEX_LENGTH DESC LIMIT 50`}},
		Cols: dexCheckCols("rows_estimate", "InnoDB's estimate; it can be far off.", "data_mb", "The rows, in primary key order.", "index_mb", "Every other index."),
		Look: dexCheckLooks("index_mb > 1000", "{index_mb} MB of secondary indexes: see which are unused.")},
	{ID: "mysql-database-sizes", Engine: dexMySQL, Category: "Tables and indexes", Title: "Size by database",
		Answers: "How large is each database?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT TABLE_SCHEMA AS database_name, COUNT(*) AS objects, ROUND(SUM(DATA_LENGTH) / 1048576, 1) AS data_mb,
       ROUND(SUM(INDEX_LENGTH) / 1048576, 1) AS index_mb, ROUND(SUM(DATA_FREE) / 1048576, 1) AS free_mb
FROM information_schema.TABLES GROUP BY TABLE_SCHEMA ORDER BY SUM(DATA_LENGTH + INDEX_LENGTH) DESC`}},
		Cols: dexCheckCols("free_mb", "Space inside the files that no row uses. For tables in the shared tablespace every table repeats the same figure.")},
	{ID: "mysql-no-primary-key", Engine: dexMySQL, Category: "Tables and indexes", Title: "Tables without a primary key",
		Answers: "Which tables have no primary key?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT t.TABLE_SCHEMA AS database_name, t.TABLE_NAME AS table_name, t.ENGINE AS engine, t.TABLE_ROWS AS rows_estimate
FROM information_schema.TABLES t
LEFT JOIN information_schema.TABLE_CONSTRAINTS c ON c.TABLE_SCHEMA = t.TABLE_SCHEMA AND c.TABLE_NAME = t.TABLE_NAME AND c.CONSTRAINT_TYPE = 'PRIMARY KEY'
WHERE t.TABLE_TYPE = 'BASE TABLE' AND t.TABLE_SCHEMA {db} AND c.CONSTRAINT_NAME IS NULL
ORDER BY t.TABLE_ROWS DESC`}},
		Look:  dexCheckLooks("", "{database_name}.{table_name} has no primary key."),
		Group: "No primary key", Why: "Row changes on a replica are matched by the primary key; without one a large change can read the whole table for each row. Galera and Group Replication need it to tell which rows two members changed: Galera does not support DELETE without one, and Group Replication refuses the writes.",
		Fix:     dexMyFix("ADD COLUMN `id` BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY"),
		FixNote: "If a column already identifies each row, make that the primary key instead. This rebuilds the table, and an INSERT that names no columns stops working."},
	{ID: "mysql-unused-indexes", Engine: dexMySQL, Category: "Tables and indexes", Title: "Unused indexes",
		Answers: "Which indexes has nothing read since the server started?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT u.OBJECT_SCHEMA AS database_name, u.OBJECT_NAME AS table_name, u.INDEX_NAME AS index_name,
       GROUP_CONCAT(s.COLUMN_NAME ORDER BY s.SEQ_IN_INDEX) AS columns_in_index, MAX(s.CARDINALITY) AS cardinality
FROM performance_schema.table_io_waits_summary_by_index_usage u
JOIN information_schema.STATISTICS s ON s.TABLE_SCHEMA = u.OBJECT_SCHEMA AND s.TABLE_NAME = u.OBJECT_NAME AND s.INDEX_NAME = u.INDEX_NAME
WHERE u.INDEX_NAME IS NOT NULL AND u.INDEX_NAME <> 'PRIMARY' AND u.COUNT_STAR = 0 AND u.OBJECT_SCHEMA {db} AND s.NON_UNIQUE = 1
GROUP BY u.OBJECT_SCHEMA, u.OBJECT_NAME, u.INDEX_NAME ORDER BY 1, 2, 3`}},
		Cols:  dexCheckCols("columns_in_index", "In order. Unique indexes are left out: they keep a rule whether or not they are read."),
		Look:  dexCheckLooks("", "{index_name} on {database_name}.{table_name} ({columns_in_index}) has not been read since the server started."),
		Group: "Unused index", Why: "An index is written on every insert and delete, and takes room in memory. The count starts again at each restart, and it is this server's only: a replica may use the index, a monthly report may need it, and a foreign key needs an index of its own.",
		Fix:     func(r dexCheckRow) string { return dexMyFix("ALTER INDEX {index} INVISIBLE")(r) },
		FixNote: "Making it invisible first (MySQL 8.0) shows what misses it, and is undone at once with VISIBLE. MariaDB calls it IGNORED (10.6). When nothing does, DROP INDEX."},
	{ID: "mysql-duplicate-indexes", Engine: dexMySQL, Category: "Tables and indexes", Title: "Duplicate indexes",
		Answers: "Which indexes are the beginning of another one?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT a.TABLE_SCHEMA AS database_name, a.TABLE_NAME AS table_name, a.INDEX_NAME AS index_name, a.cols AS columns_in_index,
       b.INDEX_NAME AS covered_by, b.cols AS covering_columns
FROM (SELECT TABLE_SCHEMA, TABLE_NAME, INDEX_NAME, MAX(NON_UNIQUE) AS nu, MAX(INDEX_TYPE) AS kind,
             GROUP_CONCAT(CONCAT(COALESCE(COLUMN_NAME, '(expression)'), IF(SUB_PART IS NULL, '', CONCAT('(', SUB_PART, ')'))) ORDER BY SEQ_IN_INDEX) AS cols
      FROM information_schema.STATISTICS WHERE TABLE_SCHEMA {db} GROUP BY TABLE_SCHEMA, TABLE_NAME, INDEX_NAME) a
JOIN (SELECT TABLE_SCHEMA, TABLE_NAME, INDEX_NAME, MAX(NON_UNIQUE) AS nu, MAX(INDEX_TYPE) AS kind,
             GROUP_CONCAT(CONCAT(COALESCE(COLUMN_NAME, '(expression)'), IF(SUB_PART IS NULL, '', CONCAT('(', SUB_PART, ')'))) ORDER BY SEQ_IN_INDEX) AS cols
      FROM information_schema.STATISTICS WHERE TABLE_SCHEMA {db} GROUP BY TABLE_SCHEMA, TABLE_NAME, INDEX_NAME) b
  ON b.TABLE_SCHEMA = a.TABLE_SCHEMA AND b.TABLE_NAME = a.TABLE_NAME AND b.INDEX_NAME <> a.INDEX_NAME AND b.kind = a.kind
WHERE a.INDEX_NAME <> 'PRIMARY' AND a.cols NOT LIKE '%(expression)%'
  AND (a.nu = 1 AND CONCAT(b.cols, ',') LIKE CONCAT(REPLACE(a.cols, '_', '\\_'), ',%') OR a.nu = 0 AND b.nu = 0 AND a.cols = b.cols)
  AND NOT (a.cols = b.cols AND a.nu = b.nu AND b.INDEX_NAME <> 'PRIMARY' AND a.INDEX_NAME < b.INDEX_NAME)
ORDER BY 1, 2, 3`}},
		Cols:  dexCheckCols("index_name", "The one that can go.", "covered_by", "The index that already answers for it."),
		Look:  dexCheckLooks("", "{index_name} ({columns_in_index}) is the beginning of {covered_by} ({covering_columns})."),
		Group: "Duplicate index", Why: "The longer index can do what the shorter one does, so the shorter one is mostly paid for on writes. It is worth keeping only when it is much narrower and read very often.",
		Fix:     dexMyFix("DROP INDEX {index}"),
		FixNote: "A hint that names the index (FORCE INDEX) fails once it is gone."},
	{ID: "mysql-not-innodb", Engine: dexMySQL, Category: "Tables and indexes", Title: "Tables not in InnoDB",
		Answers: "Which tables use another storage engine?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT TABLE_SCHEMA AS database_name, TABLE_NAME AS table_name, ENGINE AS engine, TABLE_ROWS AS rows_estimate
FROM information_schema.TABLES WHERE TABLE_TYPE = 'BASE TABLE' AND TABLE_SCHEMA {db} AND ENGINE <> 'InnoDB' ORDER BY 1, 2`}},
		Look:  dexCheckLooks("", "{database_name}.{table_name} is {engine}."),
		Group: "Not InnoDB", Why: "MyISAM and the like lock the whole table for a write, have no transactions and can be damaged by a crash. Galera copies InnoDB rows only, and Group Replication refuses writes to anything else.",
		Fix: dexMyFix("ENGINE=InnoDB"), FixNote: "This rebuilds the table."},
	{ID: "mysql-key-headroom", Engine: dexMySQL, Category: "Tables and indexes", Title: "Integer keys running out",
		Answers: "How much of its range has each AUTO_INCREMENT column used?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT c.TABLE_SCHEMA AS database_name, c.TABLE_NAME AS table_name, c.COLUMN_NAME AS column_name, c.COLUMN_TYPE AS type,
       t.AUTO_INCREMENT AS next_value, m.max_value, ROUND(100 * t.AUTO_INCREMENT / m.max_value, 2) AS used_percent
FROM information_schema.COLUMNS c
JOIN information_schema.TABLES t ON t.TABLE_SCHEMA = c.TABLE_SCHEMA AND t.TABLE_NAME = c.TABLE_NAME
JOIN (SELECT 'tinyint' AS t, 0 AS u, 127 AS max_value UNION ALL SELECT 'tinyint', 1, 255 UNION ALL SELECT 'smallint', 0, 32767 UNION ALL SELECT 'smallint', 1, 65535
      UNION ALL SELECT 'mediumint', 0, 8388607 UNION ALL SELECT 'mediumint', 1, 16777215 UNION ALL SELECT 'int', 0, 2147483647 UNION ALL SELECT 'int', 1, 4294967295
      UNION ALL SELECT 'bigint', 0, 9223372036854775807 UNION ALL SELECT 'bigint', 1, 18446744073709551615) m
  ON m.t = c.DATA_TYPE AND m.u = (c.COLUMN_TYPE LIKE '%unsigned%')
WHERE c.EXTRA LIKE '%auto_increment%' AND c.TABLE_SCHEMA {db} AND t.AUTO_INCREMENT IS NOT NULL
ORDER BY used_percent DESC LIMIT 100`}},
		Cols:  dexCheckCols("next_value", "What the next row gets. MySQL 8.0 keeps this figure for up to a day (information_schema_stats_expiry), so it can be old.", "used_percent", "Of the largest value the type holds."),
		Look:  dexCheckLooks("used_percent > 60", "{database_name}.{table_name}.{column_name} ({type}) has used {used_percent} % of its range: the next value is {next_value} of {max_value}."),
		Group: "Integer key running out", Why: "When the range is used up every INSERT fails with a duplicate key. Changing the type copies the table, so it is better done long before.",
		Fix: func(r dexCheckRow) string {
			typ := "BIGINT"
			if strings.Contains(r["type"], "unsigned") {
				typ = "BIGINT UNSIGNED"
			}
			return dexMyFix("MODIFY COLUMN " + dexQuoteIdent(dexMySQL, r["column_name"]) + " " + typ + " NOT NULL AUTO_INCREMENT")(r)
		},
		FixNote: "This copies the table and blocks writes while it does. Columns that refer to this one in other tables need the same change."},
	{ID: "mysql-mixed-collations", Engine: dexMySQL, Category: "Tables and indexes", Title: "Mixed collations",
		Answers: "Which columns have the same name and different collations?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT a.TABLE_SCHEMA AS database_name, a.TABLE_NAME AS table_name, a.COLUMN_NAME AS column_name, a.COLUMN_TYPE AS type, a.CHARACTER_SET_NAME AS charset, a.COLLATION_NAME AS collation_name,
       COUNT(*) AS others, MIN(CONCAT(b.TABLE_NAME, ' (', b.COLLATION_NAME, ')')) AS for_example
FROM information_schema.COLUMNS a
JOIN information_schema.COLUMNS b ON b.TABLE_SCHEMA = a.TABLE_SCHEMA AND b.COLUMN_NAME = a.COLUMN_NAME AND b.TABLE_NAME <> a.TABLE_NAME
     AND b.COLLATION_NAME IS NOT NULL AND b.COLLATION_NAME <> a.COLLATION_NAME
WHERE a.COLLATION_NAME IS NOT NULL AND a.TABLE_SCHEMA {db}
GROUP BY a.TABLE_SCHEMA, a.TABLE_NAME, a.COLUMN_NAME, a.COLUMN_TYPE, a.CHARACTER_SET_NAME, a.COLLATION_NAME ORDER BY 1, 3, 2 LIMIT 200`}},
		Cols:  dexCheckCols("others", "Tables whose column of this name has another collation.", "for_example", "One of them."),
		Look:  dexCheckLooks("", "{table_name}.{column_name} is {collation_name}; in {for_example} it is not."),
		Group: "Mixed collations", Why: "Joining two columns with different character sets or collations converts one of them for each row, so its index cannot be used, or the statement fails with \"Illegal mix of collations\". Columns are paired here by name only; whether they are joined is not known.",
		Fix: func(r dexCheckRow) string {
			return fmt.Sprintf("SHOW CREATE TABLE %s.%s;", dexQuoteIdent(dexMySQL, r["database_name"]), dexQuoteIdent(dexMySQL, r["table_name"]))
		},
		FixNote: "Which of them should change is a choice. ALTER TABLE … CONVERT TO CHARACTER SET … COLLATE … changes a whole table and copies it."},
	{ID: "mysql-utf8mb3", Engine: dexMySQL, Category: "Tables and indexes", Title: "Tables still in utf8mb3 or latin1",
		Answers: "Which tables cannot store every character?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT TABLE_SCHEMA AS database_name, TABLE_NAME AS table_name, CHARACTER_SET_NAME AS charset, COUNT(*) AS n_columns
FROM information_schema.COLUMNS WHERE TABLE_SCHEMA {db} AND CHARACTER_SET_NAME IN ('utf8', 'utf8mb3', 'latin1') GROUP BY 1, 2, 3 ORDER BY 1, 2`}},
		Cols: dexCheckCols("charset", "utf8 is another name for utf8mb3, which holds three bytes a character: no emoji, and some names are cut.")},
	{ID: "mysql-stale-statistics", Engine: dexMySQL, Category: "Tables and indexes", Title: "Old index statistics",
		Answers: "When were the statistics the optimizer plans with last gathered?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT s.database_name, s.table_name, s.last_update, TIMESTAMPDIFF(DAY, s.last_update, NOW()) AS days, s.n_rows AS rows_in_statistics, t.UPDATE_TIME AS last_write
FROM mysql.innodb_table_stats s
JOIN information_schema.TABLES t ON t.TABLE_SCHEMA = s.database_name AND t.TABLE_NAME = s.table_name
WHERE s.database_name {db} ORDER BY s.last_update LIMIT 100`}},
		Cols:  dexCheckCols("last_update", "InnoDB gathers them again when about a tenth of the rows have changed.", "last_write", "Empty: no write since the server started."),
		Look:  dexCheckLooks("days > 90 and last_write != ", "Statistics of {database_name}.{table_name} are {days} days old and the table has been written since."),
		Group: "Old statistics", Why: "The optimizer picks indexes by these figures. When the data has moved on and they have not, it can pick a bad one.",
		Fix: func(r dexCheckRow) string {
			return "ANALYZE TABLE " + dexQuoteIdent(dexMySQL, r["database_name"]) + "." + dexQuoteIdent(dexMySQL, r["table_name"]) + ";"
		},
		FixNote: "Quick, but on versions before 8.0.24 it can hold up new statements on the table while a long one runs."},
	{ID: "mysql-free-space", Engine: dexMySQL, Category: "Tables and indexes", Title: "Unused space in tables",
		Answers: "Which tables hold much more file than data?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT TABLE_SCHEMA AS database_name, TABLE_NAME AS table_name, ROUND((DATA_LENGTH + INDEX_LENGTH) / 1048576, 1) AS used_mb, ROUND(DATA_FREE / 1048576, 1) AS free_mb,
       ROUND(100 * DATA_FREE / (DATA_LENGTH + INDEX_LENGTH + DATA_FREE), 1) AS free_percent
FROM information_schema.TABLES
WHERE TABLE_SCHEMA {db} AND TABLE_TYPE = 'BASE TABLE' AND ENGINE = 'InnoDB' AND DATA_FREE > 10485760 AND @@GLOBAL.innodb_file_per_table = 1
ORDER BY DATA_FREE DESC LIMIT 50`}},
		Cols:  dexCheckCols("free_mb", "Whole extents with nothing in them. Pages that are only half full do not count."),
		Look:  dexCheckLooks("free_percent > 30 and free_mb > 100", "{free_mb} MB of {database_name}.{table_name} is free ({free_percent} %)."),
		Group: "Unused space", Why: "Deleted rows leave room that this table can use again, and nothing else can. It only matters when the table will not grow back into it.",
		Fix: dexMyFix("ENGINE=InnoDB"), FixNote: "This rebuilds the table, and needs room for a second copy while it does."},

	// ---------------------------------------------------------------- replication
	{ID: "mysql-replica-status", Engine: dexMySQL, Category: "Replication", Title: "Replica status",
		Answers: "Is this server a replica, does it run, and how far behind is it?",
		Stmts: []dexCheckStmt{
			{Flavor: "mysql", Min: "8.0", Verified: dexOnMySQL80, Text: `SHOW REPLICA STATUS`},
			{Flavor: "mariadb", Text: `SHOW ALL SLAVES STATUS`},
			{Text: `SHOW SLAVE STATUS`}},
		Cols: dexCheckCols("Seconds_Behind_Source", "The age of the event being applied. Empty: not running.", "Last_SQL_Error", "Why applying stopped.", "Last_IO_Error", "Why reading from the source stopped."),
		Look: dexCheckLooks("Replica_SQL_Running = No", "The applier is stopped: {Last_SQL_Error}", "Replica_IO_Running = No", "The receiver is stopped: {Last_IO_Error}",
			"Slave_SQL_Running = No", "The applier is stopped: {Last_SQL_Error}", "Slave_IO_Running = No", "The receiver is stopped: {Last_IO_Error}",
			"Seconds_Behind_Source > 10", "{Seconds_Behind_Source} s behind its source.", "Seconds_Behind_Master > 10", "{Seconds_Behind_Master} s behind its source.")},
	{ID: "mysql-applier-workers", Engine: dexMySQL, Category: "Replication", Title: "Replica applier workers",
		Answers: "Do the applier's workers share the work, and has one failed?",
		Stmts: []dexCheckStmt{{Flavor: "mysql", Min: "8.0", Verified: dexOnMySQL80, Text: `SELECT CHANNEL_NAME AS channel, WORKER_ID AS worker, SERVICE_STATE AS state, APPLYING_TRANSACTION AS applying,
       TIMESTAMPDIFF(SECOND, NULLIF(APPLYING_TRANSACTION_ORIGINAL_COMMIT_TIMESTAMP, 0), NOW()) AS behind_seconds,
       LAST_APPLIED_TRANSACTION AS last_applied, LAST_ERROR_NUMBER AS error_number, LAST_ERROR_MESSAGE AS error
FROM performance_schema.replication_applier_status_by_worker ORDER BY 1, 2`}},
		Needs: "The applier's workers are listed from MySQL 8.0. MariaDB shows them in the process list.",
		Look:  dexCheckLooks("error_number > 0", "Worker {worker} stopped: {error}", "behind_seconds > 10", "Worker {worker} applies something committed {behind_seconds} s ago.")},
	{ID: "mysql-replicas-connected", Engine: dexMySQL, Category: "Replication", Title: "Replicas connected to this server",
		Answers: "Which replicas read this server's binary log?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT ID AS session_id, USER AS account, HOST AS client, COMMAND AS command, TIME AS connected_seconds, STATE AS state
FROM information_schema.PROCESSLIST WHERE COMMAND LIKE 'Binlog Dump%' ORDER BY TIME DESC`}},
		Cols: dexCheckCols("state", "\"has sent all binlog\" means the replica has received everything. It may still be applying it.")},
	{ID: "mysql-binary-logs", Engine: dexMySQL, Category: "Replication", Title: "Binary logs",
		Answers: "Which binary logs are kept, and how large are they?",
		Stmts:   []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SHOW BINARY LOGS`}},
		Cols:    dexCheckCols("File_size", "Bytes. They are removed by age: binlog_expire_logs_seconds, or expire_logs_days on older versions.")},
	{ID: "mysql-gtid", Engine: dexMySQL, Category: "Replication", Title: "GTID state",
		Answers: "What has this server executed, and what can it no longer give a replica?",
		Stmts: []dexCheckStmt{
			{Flavor: "mysql", Verified: dexOnMySQL80, Text: `SELECT VARIABLE_NAME AS name, VARIABLE_VALUE AS value FROM {variables}
WHERE VARIABLE_NAME IN ('gtid_mode', 'enforce_gtid_consistency', 'gtid_executed', 'gtid_purged', 'gtid_owned', 'server_uuid') ORDER BY name`},
			{Flavor: "mariadb", Text: `SELECT VARIABLE_NAME AS name, VARIABLE_VALUE AS value FROM {variables}
WHERE VARIABLE_NAME IN ('GTID_BINLOG_POS', 'GTID_BINLOG_STATE', 'GTID_CURRENT_POS', 'GTID_SLAVE_POS', 'GTID_DOMAIN_ID', 'GTID_STRICT_MODE') ORDER BY name`}},
		Cols: dexCheckCols("value", "gtid_purged is what was executed and is no longer in a binary log here: a new replica has to start from a copy that has it."),
		Look: dexCheckLooks("name = gtid_mode and value = OFF", "GTIDs are off: replicas follow a file and a position.")},
	{ID: "mysql-group-replication", Engine: dexMySQL, Category: "Replication", Title: "Group Replication members",
		Answers: "Is every member online, and who takes writes?",
		Stmts: []dexCheckStmt{{Flavor: "mysql", Min: "8.0", Verified: dexOnMySQL80, Text: `SELECT m.MEMBER_HOST AS host, m.MEMBER_PORT AS port, m.MEMBER_STATE AS state, m.MEMBER_ROLE AS role, m.MEMBER_VERSION AS version,
       s.COUNT_TRANSACTIONS_IN_QUEUE AS waiting_to_check, s.COUNT_TRANSACTIONS_REMOTE_IN_APPLIER_QUEUE AS waiting_to_apply, s.COUNT_CONFLICTS_DETECTED AS conflicts
FROM performance_schema.replication_group_members m
LEFT JOIN performance_schema.replication_group_member_stats s ON s.MEMBER_ID = m.MEMBER_ID AND s.CHANNEL_NAME = m.CHANNEL_NAME
ORDER BY m.MEMBER_ROLE, m.MEMBER_HOST`}},
		Needs: "Group Replication's member list is read here from MySQL 8.0. MariaDB does not have it.",
		Cols:  dexCheckCols("state", "ONLINE is well; RECOVERING is catching up; ERROR and UNREACHABLE are not in the group's work.", "waiting_to_apply", "At 25,000 the whole group is slowed down (flow control), unless changed."),
		Look:  dexCheckLooks("state != ONLINE", "{host} is {state}.", "waiting_to_apply > 1000", "{host} has {waiting_to_apply} transactions to apply.", "conflicts > 0", "{host} has rolled back {conflicts} transactions that changed rows another member changed first.")},
	{ID: "mysql-galera-state", Engine: dexMySQL, Category: "Replication", Title: "Galera state", Galera: true,
		Answers: "Is this member in the cluster, and is it holding the others back?",
		Stmts: []dexCheckStmt{{Verified: []string{"MySQL 8.4"}, Text: `SELECT VARIABLE_NAME AS name, VARIABLE_VALUE AS value FROM {status}
WHERE VARIABLE_NAME IN ('wsrep_cluster_status', 'wsrep_cluster_size', 'wsrep_local_state_comment', 'wsrep_ready', 'wsrep_connected', 'wsrep_flow_control_paused', 'wsrep_flow_control_sent',
  'wsrep_flow_control_recv', 'wsrep_local_recv_queue', 'wsrep_local_recv_queue_avg', 'wsrep_local_send_queue_avg', 'wsrep_cert_deps_distance', 'wsrep_last_committed', 'wsrep_local_cached_downto')
ORDER BY name`}},
		Cols: dexCheckCols("value", "wsrep_flow_control_paused is the part of the time writes were stopped, 0 to 1, since the last FLUSH STATUS or start."),
		Look: dexCheckLooks("name = wsrep_cluster_status and value != Primary", "This member is not in the primary component: it does not answer queries.",
			"name = wsrep_ready and value != ON", "This member refuses queries.", "name = wsrep_local_state_comment and value != Synced", "This member is {value}.",
			"name = wsrep_flow_control_paused and value > 0.05", "Writes were stopped for this part of the time: {value}. The member with the longest receive queue is the one that asked.",
			"name = wsrep_local_recv_queue and value > 100", "{value} write sets are waiting to be applied here.")},
	{ID: "mysql-galera-conflicts", Engine: dexMySQL, Category: "Replication", Title: "Galera write conflicts", Galera: true,
		Answers: "Are transactions being rolled back because two members changed the same rows?",
		Stmts: []dexCheckStmt{{Verified: []string{"MySQL 8.4"}, Text: `SELECT VARIABLE_NAME AS name, CAST(VARIABLE_VALUE AS UNSIGNED) AS value FROM {status}
WHERE VARIABLE_NAME IN ('wsrep_local_cert_failures', 'wsrep_local_bf_aborts', 'wsrep_local_commits', 'wsrep_replicated', 'wsrep_received') ORDER BY name`}},
		Look: dexCheckLooks("name = wsrep_local_cert_failures and value > 0", "{value} transactions failed at commit: another member had changed the same rows.",
			"name = wsrep_local_bf_aborts and value > 0", "{value} local transactions were ended to let a change from another member in.")},

	// ---------------------------------------------------------------- settings
	{ID: "mysql-changed-settings", Engine: dexMySQL, Category: "Settings", Title: "Settings changed from their defaults",
		Answers: "What is set differently from what the server ships with, and where?",
		Stmts: []dexCheckStmt{
			{Flavor: "mysql", Min: "8.0", Verified: dexOnMySQL80, Text: `SELECT i.VARIABLE_NAME AS name, LEFT(g.VARIABLE_VALUE, 500) AS value, i.VARIABLE_SOURCE AS source, i.VARIABLE_PATH AS file, i.SET_TIME AS set_at, i.SET_USER AS set_by
FROM performance_schema.variables_info i JOIN performance_schema.global_variables g ON g.VARIABLE_NAME = i.VARIABLE_NAME
WHERE i.VARIABLE_SOURCE <> 'COMPILED' ORDER BY i.VARIABLE_SOURCE, i.VARIABLE_NAME`},
			{Flavor: "mariadb", Text: `SELECT VARIABLE_NAME AS name, LEFT(GLOBAL_VALUE, 500) AS value, GLOBAL_VALUE_ORIGIN AS source, DEFAULT_VALUE AS default_value
FROM information_schema.SYSTEM_VARIABLES WHERE GLOBAL_VALUE_ORIGIN <> 'COMPILE-TIME' ORDER BY 3, 1`}},
		Needs: "MySQL 5.7 does not say where a setting came from.",
		Cols:  dexCheckCols("source", "GLOBAL, SERVER, EXPLICIT and the like are configuration files; COMMAND_LINE the start command; PERSISTED mysqld-auto.cnf; DYNAMIC or SQL a SET GLOBAL.", "file", "The file it came from."),
		Look:  dexCheckLooks("source = DYNAMIC", "Set while running: the next start forgets it.")},
	{ID: "mysql-unsaved-settings", Engine: dexMySQL, Category: "Settings", Title: "Settings a restart would change",
		Answers: "Which settings were changed with SET GLOBAL and are in no file?",
		Stmts: []dexCheckStmt{
			{Flavor: "mysql", Min: "8.0", Verified: dexOnMySQL80, Text: `SELECT i.VARIABLE_NAME AS name, LEFT(g.VARIABLE_VALUE, 500) AS value, p.VARIABLE_VALUE AS value_persisted, i.SET_TIME AS set_at, i.SET_USER AS set_by
FROM performance_schema.variables_info i JOIN performance_schema.global_variables g ON g.VARIABLE_NAME = i.VARIABLE_NAME
LEFT JOIN performance_schema.persisted_variables p ON p.VARIABLE_NAME = i.VARIABLE_NAME
WHERE i.VARIABLE_SOURCE = 'DYNAMIC' AND NOT (g.VARIABLE_VALUE <=> p.VARIABLE_VALUE) ORDER BY i.SET_TIME DESC`},
			{Flavor: "mariadb", Text: `SELECT VARIABLE_NAME AS name, LEFT(GLOBAL_VALUE, 500) AS value, DEFAULT_VALUE AS default_value FROM information_schema.SYSTEM_VARIABLES WHERE GLOBAL_VALUE_ORIGIN = 'SQL' ORDER BY 1`}},
		Needs: "MySQL 5.7 does not say where a setting came from.",
		Cols:  dexCheckCols("value_persisted", "In mysqld-auto.cnf (SET PERSIST), when it differs from what is running."),
		Look:  dexCheckLooks("", "{name} goes back to what its file says, or to the default, at the next start.")},
	{ID: "mysql-durability", Engine: dexMySQL, Category: "Settings", Title: "What a crash could lose",
		Answers: "Do the settings keep every committed transaction?",
		Stmts: []dexCheckStmt{{Verified: dexOnMySQL80, Text: `SELECT VARIABLE_NAME AS name, VARIABLE_VALUE AS value FROM {variables}
WHERE VARIABLE_NAME IN ('innodb_flush_log_at_trx_commit', 'sync_binlog', 'innodb_doublewrite', 'log_bin', 'innodb_flush_method', 'binlog_format', 'relay_log_recovery', 'innodb_force_recovery', 'innodb_fast_shutdown') ORDER BY name`}},
		Look: dexCheckLooks("name = innodb_flush_log_at_trx_commit and value != 1", "{value} is not 1: up to about a second of commits can be lost.",
			"name = sync_binlog and value != 1", "{value} is not 1: the binary log can miss transactions the tables have, and replicas with it.",
			"name = innodb_doublewrite and value = OFF", "A page half written in a crash cannot be repaired.",
			"name = innodb_force_recovery and value != 0", "Recovery mode {value}: InnoDB skips part of its work, and from 4 refuses writes.")},

	// ---------------------------------------------------------------- accounts and log
	{ID: "mysql-accounts", Engine: dexMySQL, Category: "Accounts", Title: "Accounts and how they sign in",
		Answers: "Which accounts have no password, an old plugin, or can come from anywhere?",
		Stmts: []dexCheckStmt{
			{Flavor: "mysql", Verified: dexOnMySQL80, Text: `SELECT User AS account, Host AS host, plugin, IF(authentication_string = '' OR authentication_string IS NULL, 'no', 'yes') AS has_password, account_locked AS locked,
       password_expired AS expired, Super_priv AS super FROM mysql.user ORDER BY User, Host`},
			{Text: `SELECT User AS account, Host AS host, plugin, IF(authentication_string = '' OR authentication_string IS NULL, 'no', 'yes') AS has_password,
       password_expired AS expired, Super_priv AS super FROM mysql.user ORDER BY User, Host`}},
		Cols: dexCheckCols("plugin", "How the password is checked. mysql_native_password is off in 8.4 and gone in 9.0. A socket, LDAP or certificate plugin needs no password here.", "has_password", "Whether one is stored. The hash itself is never read."),
		Look: dexCheckLooks("has_password = no and plugin ~ password and locked != Y", "'{account}'@'{host}' signs in without a password.",
			"plugin = mysql_native_password", "'{account}'@'{host}' uses mysql_native_password, which 8.4 has off and 9.0 has not.")},
	{ID: "mysql-error-log", Engine: dexMySQL, Category: "Server", Title: "Recent errors and warnings in the log",
		Answers: "What has the server complained about lately?",
		Stmts: []dexCheckStmt{{Flavor: "mysql", Min: "8.0", Verified: dexOnMySQL80, Text: `SELECT LOGGED AS logged, PRIO AS level, ERROR_CODE AS code, SUBSYSTEM AS subsystem, LEFT(DATA, 1000) AS message
FROM performance_schema.error_log WHERE PRIO IN ('Error', 'Warning') ORDER BY LOGGED DESC LIMIT 100`}},
		Needs: "The error log can be read with SQL from MySQL 8.0.22.",
		Look:  dexCheckLooks("level = Error", "{message}")},
}

// dexRanOnMariaDB are the checks whose statement was run on MariaDB 11.4. The others need the
// performance schema, which was off there.
const dexRanOnMariaDB = `long-transactions idle-in-transaction lock-waits running-now sessions-by-account connection-use
	connection-errors xa-prepared scan-counters buffer-pool redo-log history-list innodb-status table-cache largest-tables
	database-sizes no-primary-key duplicate-indexes not-innodb key-headroom mixed-collations utf8mb3 stale-statistics
	free-space replica-status replicas-connected binary-logs gtid changed-settings unsaved-settings durability accounts`

func init() {
	ran := map[string]bool{}
	for _, id := range strings.Fields(dexRanOnMariaDB) {
		ran["mysql-"+id] = true
	}
	for i := range dexChecksMySQL {
		c := &dexChecksMySQL[i]
		if !ran[c.ID] {
			continue
		}
		for j := range c.Stmts {
			st := &c.Stmts[j]
			if (st.Flavor == "" || st.Flavor == "mariadb") &&
				!(st.Min != "" && dexVersionLess(11, 4, st.Min) || st.Max != "" && !dexVersionLess(11, 4, st.Max)) {
				st.Verified = append(slices.Clip(st.Verified), "MariaDB 11.4")
				break
			}
		}
	}
}
