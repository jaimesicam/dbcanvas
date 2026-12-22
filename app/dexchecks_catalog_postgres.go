package main

import "strings"

// The checks for PostgreSQL 13 to 18. The catalogue is per database, so a check about tables
// answers for the database it runs in. pg_stat_statements is an extension: where it is not
// installed the server says so, and that is the answer.

var dexOnPG16 = []string{"PostgreSQL 16", "PostgreSQL 17"}

const dexNeedsPGSS = "relation \"pg_stat_statements\" does not exist"

func dexPGTable(r dexCheckRow) string {
	return dexQuoteIdent(dexPostgres, r["schema_name"]) + "." + dexQuoteIdent(dexPostgres, r["table_name"])
}

func dexPGIndex(r dexCheckRow) string {
	return dexQuoteIdent(dexPostgres, r["schema_name"]) + "." + dexQuoteIdent(dexPostgres, r["index_name"])
}

var dexChecksPostgres = []dexCheck{
	// ---------------------------------------------------------------- sessions
	{ID: "pg-long-transactions", Engine: dexPostgres, Category: "Sessions and locks", Title: "Long transactions",
		Answers: "Which transactions have been open the longest?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT pid, extract(epoch FROM now() - xact_start)::bigint AS seconds, state, usename AS account, datname AS database_name, application_name,
       host(client_addr) AS client, age(backend_xmin) AS holds_back, wait_event_type, wait_event, left(query, 500) AS statement
FROM pg_stat_activity WHERE xact_start IS NOT NULL AND pid <> pg_backend_pid() AND query NOT LIKE '%dbcanvas-dex%' ORDER BY xact_start`}},
		Cols: dexCheckCols("seconds", "Since the transaction began.", "holds_back", "Transactions since its snapshot. VACUUM cannot remove rows deleted after it, in any table of the database.",
			"state", "idle in transaction means it runs nothing.", "statement", "The one running, or the last one."),
		Look: dexCheckLooks("seconds > 60", "Open for {seconds} s. VACUUM cannot clear rows that died since.")},
	{ID: "pg-idle-in-transaction", Engine: dexPostgres, Category: "Sessions and locks", Title: "Idle with a transaction open",
		Answers: "Which clients opened a transaction and then stopped sending statements?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT pid, usename AS account, datname AS database_name, application_name, state, extract(epoch FROM now() - state_change)::bigint AS idle_seconds,
       extract(epoch FROM now() - xact_start)::bigint AS transaction_seconds,
       (SELECT count(*) FROM pg_locks l WHERE l.pid = a.pid AND l.locktype = 'relation') AS tables_locked, left(query, 500) AS last_statement
FROM pg_stat_activity a WHERE state LIKE 'idle in transaction%' ORDER BY state_change`}},
		Cols: dexCheckCols("tables_locked", "Tables and indexes it holds a lock on."),
		Look: dexCheckLooks("idle_seconds > 10", "Idle for {idle_seconds} s with a transaction open. idle_in_transaction_session_timeout can end such sessions.",
			"state ~ aborted", "A statement failed and the client has not rolled back.")},
	{ID: "pg-blocked", Engine: dexPostgres, Category: "Sessions and locks", Title: "Sessions waiting on locks",
		Answers: "Who waits for a lock, and which session is in the way?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT w.pid AS waiting_pid, extract(epoch FROM now() - w.query_start)::bigint AS seconds, w.wait_event AS waits_for, left(w.query, 300) AS waiting_statement,
       b.pid AS blocking_pid, b.state AS blocking_state, b.usename AS blocking_account, left(b.query, 300) AS blocking_statement
FROM pg_stat_activity w CROSS JOIN LATERAL unnest(pg_blocking_pids(w.pid)) AS p(pid) JOIN pg_stat_activity b ON b.pid = p.pid
ORDER BY seconds DESC`}},
		Cols: dexCheckCols("seconds", "Since the statement began, not since the wait did.", "waits_for", "transactionid: a row another transaction changed. relation: a table lock.",
			"blocking_statement", "The holder's latest statement, which need not be the one that took the lock."),
		Look: dexCheckLooks("blocking_state ~ idle in transaction", "Process {blocking_pid} runs nothing: it has to commit, roll back or be ended.",
			"waits_for = relation", "A lock on a whole table: every later statement on it queues behind this one.")},
	{ID: "pg-running-now", Engine: dexPostgres, Category: "Sessions and locks", Title: "Statements running now",
		Answers: "What is the server working on, longest first?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT pid, extract(epoch FROM now() - query_start)::numeric(12,1) AS seconds, usename AS account, datname AS database_name, application_name, backend_type,
       wait_event_type, wait_event, left(query, 500) AS statement
FROM pg_stat_activity WHERE state = 'active' AND pid <> pg_backend_pid() AND query NOT LIKE '%dbcanvas-dex%' ORDER BY query_start`}},
		Cols: dexCheckCols("wait_event", "What it waits for at this moment. Empty: it is using the processor."),
		Look: dexCheckLooks("seconds > 30 and backend_type = client backend", "Running for {seconds} s.")},
	{ID: "pg-sessions-by-state", Engine: dexPostgres, Category: "Sessions and locks", Title: "Sessions by account and state",
		Answers: "Who is connected, and how many are only idle?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT usename AS account, datname AS database_name, application_name, state, count(*) AS sessions, max(extract(epoch FROM now() - state_change))::bigint AS longest_seconds
FROM pg_stat_activity WHERE backend_type = 'client backend' GROUP BY 1, 2, 3, 4 ORDER BY 5 DESC`}},
		Cols: dexCheckCols("longest_seconds", "The longest any of them has been in this state.")},
	{ID: "pg-connection-use", Engine: dexPostgres, Category: "Sessions and locks", Title: "Connections against the limit",
		Answers: "How close is the server to refusing connections?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT count(*) AS connected, count(*) FILTER (WHERE state = 'active') AS active, count(*) FILTER (WHERE state = 'idle') AS idle,
       current_setting('max_connections')::int AS max_connections, current_setting('superuser_reserved_connections')::int AS kept_for_superusers,
       round(100.0 * count(*) / current_setting('max_connections')::int, 1) AS used_percent
FROM pg_stat_activity WHERE backend_type = 'client backend'`}},
		Look: dexCheckLooks("used_percent > 80", "{connected} of {max_connections} connections are in use.")},
	{ID: "pg-wait-events", Engine: dexPostgres, Category: "Sessions and locks", Title: "What sessions wait for now",
		Answers: "Is the server waiting for disk, for locks, or for its clients?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT coalesce(wait_event_type, 'using the processor') AS kind, wait_event, state, count(*) AS sessions
FROM pg_stat_activity WHERE pid <> pg_backend_pid() GROUP BY 1, 2, 3 ORDER BY 4 DESC`}},
		Cols: dexCheckCols("kind", "Client: waiting for the application. Lock: another session. IO: disk. LWLock: something inside the server. Activity: a background process with nothing to do."),
		Look: dexCheckLooks("kind = Lock", "{sessions} sessions wait for a lock another session holds.")},
	{ID: "pg-prepared-transactions", Engine: dexPostgres, Category: "Sessions and locks", Title: "Prepared transactions",
		Answers: "Is a two-phase transaction prepared and never finished?",
		Stmts:   []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT gid, owner AS account, database AS database_name, prepared, extract(epoch FROM now() - prepared)::bigint AS seconds, age(transaction) AS holds_back FROM pg_prepared_xacts ORDER BY prepared`}},
		Look:    dexCheckLooks("", "Prepared {seconds} s ago. Until COMMIT PREPARED or ROLLBACK PREPARED it holds its locks and holds VACUUM back, over a restart too.")},

	// ---------------------------------------------------------------- statements
	{ID: "pg-top-statements", Engine: dexPostgres, Category: "Statements", Title: "Top statements by time",
		Answers: "Which statements has the server spent the most time on?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT d.datname AS database_name, s.calls, round((s.total_exec_time / 1000)::numeric, 3) AS total_seconds, round(s.mean_exec_time::numeric, 2) AS average_ms,
       round(s.max_exec_time::numeric, 2) AS longest_ms, round(s.stddev_exec_time::numeric, 2) AS spread_ms, s.rows, left(s.query, 500) AS statement
FROM pg_stat_statements s LEFT JOIN pg_database d ON d.oid = s.dbid
WHERE s.query NOT LIKE '%dbcanvas-dex%' ORDER BY s.total_exec_time DESC LIMIT 25`}},
		Cols: dexCheckCols("total_seconds", "Over every run since the statistics were cleared. Planning is not in it.", "spread_ms", "How much the runs differ. Large beside the average: the same statement is sometimes quick and sometimes not.",
			"statement", "With its values taken out."),
		Look: dexCheckLooks("average_ms > 1000", "Takes {average_ms} ms on average.")},
	{ID: "pg-statement-io", Engine: dexPostgres, Category: "Statements", Title: "Statements that read the most from disk",
		Answers: "Which statements read blocks that were not in shared buffers, or write temporary files?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT d.datname AS database_name, s.calls, s.shared_blks_read AS blocks_read, s.shared_blks_hit AS blocks_in_memory,
       round(100.0 * s.shared_blks_hit / nullif(s.shared_blks_hit + s.shared_blks_read, 0), 1) AS hit_percent, s.temp_blks_written AS temporary_blocks_written, left(s.query, 500) AS statement
FROM pg_stat_statements s LEFT JOIN pg_database d ON d.oid = s.dbid
WHERE s.query NOT LIKE '%dbcanvas-dex%' AND s.shared_blks_read + s.temp_blks_written > 0 ORDER BY s.shared_blks_read + s.temp_blks_written DESC LIMIT 25`}},
		Cols: dexCheckCols("blocks_read", "8 kB each. They may still have come from the operating system's cache.", "temporary_blocks_written", "Sorts and hashes that did not fit in work_mem."),
		Look: dexCheckLooks("temporary_blocks_written > 0", "Writes temporary files: {temporary_blocks_written} blocks over {calls} runs.")},
	{ID: "pg-seq-scans", Engine: dexPostgres, Category: "Statements", Title: "Tables read from end to end",
		Answers: "Which tables are mostly read by sequential scans?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT schemaname AS schema_name, relname AS table_name, seq_scan AS sequential_scans, seq_tup_read AS rows_read_by_them, seq_tup_read / nullif(seq_scan, 0) AS rows_per_scan,
       idx_scan AS index_scans, n_live_tup AS rows_estimate, round(pg_relation_size(relid) / 1048576.0, 1) AS table_mb
FROM pg_stat_user_tables WHERE seq_scan > 0 AND schemaname {db} ORDER BY seq_tup_read DESC LIMIT 50`}},
		Cols: dexCheckCols("rows_per_scan", "On a small table a scan is the quickest way."),
		Look: dexCheckLooks("rows_per_scan > 10000 and sequential_scans > 50", "{sequential_scans} scans read {rows_per_scan} rows each.")},

	// ---------------------------------------------------------------- the server
	{ID: "pg-database-stats", Engine: dexPostgres, Category: "Memory and disk", Title: "Databases: cache, temporary files and deadlocks",
		Answers: "How does each database use memory, and what goes wrong in it?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT datname AS database_name, xact_commit AS commits, xact_rollback AS rollbacks, round(100.0 * blks_hit / nullif(blks_hit + blks_read, 0), 2) AS hit_percent,
       temp_files AS temporary_files, round(temp_bytes / 1048576.0, 1) AS temporary_mb, deadlocks, conflicts, stats_reset AS since
FROM pg_stat_database WHERE datname IS NOT NULL ORDER BY xact_commit DESC`}},
		Cols: dexCheckCols("hit_percent", "Blocks found in shared buffers. A block from the operating system's cache counts as a miss.", "conflicts", "Statements ended on a standby because the primary's changes could not wait.", "since", "Empty: never cleared."),
		Look: dexCheckLooks("deadlocks > 0", "{deadlocks} deadlocks in {database_name}. The server's log has each one.", "temporary_mb > 1000", "{temporary_mb} MB of temporary files: sorts and hashes that did not fit in work_mem.",
			"conflicts > 0", "{conflicts} statements were ended here to let replication go on.")},
	{ID: "pg-checkpoints", Engine: dexPostgres, Category: "Memory and disk", Title: "Checkpoints",
		Answers: "Are checkpoints started by the clock, or by too much WAL?",
		Stmts: []dexCheckStmt{
			{Max: "17", Verified: dexOnPG16, Text: `SELECT checkpoints_timed AS by_time, checkpoints_req AS by_request, round(100.0 * checkpoints_req / nullif(checkpoints_timed + checkpoints_req, 0), 1) AS by_request_percent,
       round((checkpoint_write_time / 1000)::numeric, 1) AS write_seconds, round((checkpoint_sync_time / 1000)::numeric, 1) AS sync_seconds, buffers_checkpoint AS buffers_written,
       current_setting('checkpoint_timeout') AS checkpoint_timeout, current_setting('max_wal_size') AS max_wal_size, stats_reset AS since FROM pg_stat_bgwriter`},
			{Min: "17", Text: `SELECT num_timed AS by_time, num_requested AS by_request, round(100.0 * num_requested / nullif(num_timed + num_requested, 0), 1) AS by_request_percent,
       round((write_time / 1000)::numeric, 1) AS write_seconds, round((sync_time / 1000)::numeric, 1) AS sync_seconds, buffers_written,
       current_setting('checkpoint_timeout') AS checkpoint_timeout, current_setting('max_wal_size') AS max_wal_size, stats_reset AS since FROM pg_stat_checkpointer`}},
		Cols: dexCheckCols("by_request", "Started because max_wal_size was reached, or by a CHECKPOINT command or a backup."),
		Look: dexCheckLooks("by_request_percent > 50 and by_request > 10", "{by_request_percent} % of checkpoints did not wait for the clock: max_wal_size may be small for the writes.")},
	{ID: "pg-wal", Engine: dexPostgres, Category: "Memory and disk", Title: "WAL written",
		Answers: "How much write-ahead log is made, and how much of it is whole pages?",
		Stmts: []dexCheckStmt{{Min: "14", Verified: dexOnPG16, Text: `SELECT wal_records AS records, wal_fpi AS full_pages, round(wal_bytes / 1048576.0, 1) AS wal_mb, wal_buffers_full AS buffers_full,
       round((wal_bytes / 1048576.0 / nullif(extract(epoch FROM now() - stats_reset), 0) * 60)::numeric, 2) AS mb_per_minute, stats_reset AS since FROM pg_stat_wal`}},
		Needs: "These counters came with PostgreSQL 14.",
		Cols:  dexCheckCols("full_pages", "Pages written whole because it was their first change after a checkpoint. Checkpoints further apart make fewer.", "buffers_full", "Times WAL was written out because wal_buffers was full."),
		Look:  dexCheckLooks("buffers_full > 1000", "wal_buffers was full {buffers_full} times.")},
	{ID: "pg-io", Engine: dexPostgres, Category: "Memory and disk", Title: "Reads and writes by who did them",
		Answers: "Which kind of process reads and writes the data files?",
		Stmts: []dexCheckStmt{{Min: "16", Verified: dexOnPG16, Text: `SELECT backend_type, object, context, reads, writes, extends, hits, evictions, fsyncs FROM pg_stat_io
WHERE coalesce(reads, 0) + coalesce(writes, 0) + coalesce(extends, 0) + coalesce(hits, 0) > 0 ORDER BY coalesce(reads, 0) + coalesce(writes, 0) DESC`}},
		Needs: "This view came with PostgreSQL 16.",
		Cols:  dexCheckCols("context", "normal is shared buffers; bulkread, bulkwrite and vacuum use a small ring of their own.", "evictions", "Blocks pushed out of shared buffers to make room."),
		Look:  dexCheckLooks("backend_type = client backend and fsyncs > 0", "Client sessions had to flush files themselves {fsyncs} times: the checkpointer does not keep up.")},
	{ID: "pg-archiver", Engine: dexPostgres, Category: "Memory and disk", Title: "WAL archiving",
		Answers: "Is WAL being archived, and has it failed?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT current_setting('archive_mode') AS archive_mode, archived_count AS archived, last_archived_wal, last_archived_time, failed_count AS failed, last_failed_wal, last_failed_time,
       (last_failed_time > coalesce(last_archived_time, '-infinity')) AS failing_now FROM pg_stat_archiver`}},
		Look: dexCheckLooks("failing_now = true", "Archiving fails on {last_failed_wal}. WAL is kept until it works, and can fill the disk.")},

	// ---------------------------------------------------------------- schema
	{ID: "pg-largest-tables", Engine: dexPostgres, Category: "Tables and indexes", Title: "Largest tables",
		Answers: "What takes the space, and is it rows, indexes or long values?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT n.nspname AS schema_name, c.relname AS table_name, c.reltuples::bigint AS rows_estimate, round(pg_relation_size(c.oid) / 1048576.0, 1) AS rows_mb,
       round(pg_indexes_size(c.oid) / 1048576.0, 1) AS index_mb, round((pg_table_size(c.oid) - pg_relation_size(c.oid)) / 1048576.0, 1) AS toast_and_maps_mb, round(pg_total_relation_size(c.oid) / 1048576.0, 1) AS total_mb
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'm') AND n.nspname {db} ORDER BY pg_total_relation_size(c.oid) DESC LIMIT 50`}},
		Cols: dexCheckCols("rows_estimate", "From the last VACUUM or ANALYZE. -1: neither has run.", "toast_and_maps_mb", "Long values kept outside the row, and the maps VACUUM uses.")},
	{ID: "pg-database-sizes", Engine: dexPostgres, Category: "Tables and indexes", Title: "Size by database",
		Answers: "How large is each database?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT datname AS database_name, pg_get_userbyid(datdba) AS owner, pg_encoding_to_char(encoding) AS encoding, datcollate AS collation_name,
       round(pg_database_size(oid) / 1048576.0, 1) AS size_mb FROM pg_database WHERE datallowconn ORDER BY pg_database_size(oid) DESC`}}},
	{ID: "pg-no-primary-key", Engine: dexPostgres, Category: "Tables and indexes", Title: "Tables without a primary key",
		Answers: "Which tables have no primary key?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT n.nspname AS schema_name, c.relname AS table_name, c.reltuples::bigint AS rows_estimate,
       CASE c.relreplident WHEN 'd' THEN 'default' WHEN 'n' THEN 'nothing' WHEN 'f' THEN 'full' ELSE 'index' END AS replica_identity
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p') AND NOT c.relispartition AND n.nspname {db} AND NOT EXISTS (SELECT 1 FROM pg_constraint k WHERE k.conrelid = c.oid AND k.contype = 'p')
ORDER BY c.reltuples DESC`}},
		Cols:  dexCheckCols("replica_identity", "How logical replication tells rows apart. default uses the primary key, so here it has nothing."),
		Look:  dexCheckLooks("", "{schema_name}.{table_name} has no primary key."),
		Group: "No primary key", Why: "Nothing stops two rows from being the same, and one of them cannot be changed alone. Logical replication refuses UPDATE and DELETE on such a table unless its replica identity is set.",
		Fix: func(r dexCheckRow) string {
			return "ALTER TABLE " + dexPGTable(r) + " ADD COLUMN id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY;"
		},
		FixNote: "If a column already identifies each row, make that the primary key instead. This rewrites the table and locks it while it does."},
	{ID: "pg-unused-indexes", Engine: dexPostgres, Category: "Tables and indexes", Title: "Unused indexes",
		Answers: "Which indexes has nothing read since the statistics began?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT s.schemaname AS schema_name, s.relname AS table_name, s.indexrelname AS index_name, round(pg_relation_size(s.indexrelid) / 1048576.0, 2) AS index_mb, pg_get_indexdef(s.indexrelid) AS definition,
       coalesce((SELECT stats_reset FROM pg_stat_database WHERE datname = current_database())::text, 'the statistics began') AS since
FROM pg_stat_user_indexes s JOIN pg_index i ON i.indexrelid = s.indexrelid
WHERE s.idx_scan = 0 AND NOT i.indisunique AND i.indisvalid AND s.schemaname {db} AND NOT EXISTS (SELECT 1 FROM pg_constraint c WHERE c.conindid = s.indexrelid)
ORDER BY pg_relation_size(s.indexrelid) DESC`}},
		Cols:  dexCheckCols("since", "When this database's counters were last cleared.", "index_mb", "Unique indexes are left out: they keep a rule whether or not they are read."),
		Look:  dexCheckLooks("", "{index_name} on {schema_name}.{table_name} ({index_mb} MB) has not been read since {since}."),
		Group: "Unused index", Why: "An index is written on inserts and on most updates, and can stop an update from staying on its page. The count is this server's only: a standby may use the index, and a monthly report may need it.",
		Fix:     func(r dexCheckRow) string { return "DROP INDEX CONCURRENTLY " + dexPGIndex(r) + ";" },
		FixNote: "Keep the definition to make it again. CONCURRENTLY does not block writes, and cannot run inside a transaction or on a partitioned index."},
	{ID: "pg-duplicate-indexes", Engine: dexPostgres, Category: "Tables and indexes", Title: "Duplicate indexes",
		Answers: "Which indexes are the beginning of another one?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT n.nspname AS schema_name, t.relname AS table_name, ca.relname AS index_name, pg_get_indexdef(a.indexrelid) AS definition, cb.relname AS covered_by, pg_get_indexdef(b.indexrelid) AS covering_definition,
       round(pg_relation_size(a.indexrelid) / 1048576.0, 2) AS index_mb
FROM pg_index a JOIN pg_index b ON a.indrelid = b.indrelid AND a.indexrelid <> b.indexrelid
JOIN pg_class ca ON ca.oid = a.indexrelid JOIN pg_class cb ON cb.oid = b.indexrelid JOIN pg_class t ON t.oid = a.indrelid JOIN pg_namespace n ON n.oid = t.relnamespace
WHERE n.nspname {db} AND ca.relam = cb.relam AND (SELECT amname FROM pg_am WHERE oid = ca.relam) = 'btree' AND a.indexprs IS NULL AND b.indexprs IS NULL AND a.indpred IS NOT DISTINCT FROM b.indpred
  AND NOT a.indisprimary AND (NOT a.indisunique OR a.indisunique AND b.indisunique AND a.indnkeyatts = b.indnkeyatts AND a.indkey::text = b.indkey::text) AND b.indisvalid
  AND a.indnatts = a.indnkeyatts AND a.indnkeyatts <= b.indnkeyatts
  AND (a.indkey::int2[])[0:a.indnkeyatts - 1] = (b.indkey::int2[])[0:a.indnkeyatts - 1] AND (a.indclass::oid[])[0:a.indnkeyatts - 1] = (b.indclass::oid[])[0:a.indnkeyatts - 1]
  AND (a.indcollation::oid[])[0:a.indnkeyatts - 1] = (b.indcollation::oid[])[0:a.indnkeyatts - 1] AND (a.indoption::int2[])[0:a.indnkeyatts - 1] = (b.indoption::int2[])[0:a.indnkeyatts - 1]
  AND NOT (a.indkey::text = b.indkey::text AND a.indisunique = b.indisunique AND NOT b.indisprimary AND a.indexrelid < b.indexrelid)
ORDER BY 1, 2, 3`}},
		Cols:  dexCheckCols("index_name", "The one that can go.", "covered_by", "The index that already answers for it."),
		Look:  dexCheckLooks("", "{index_name} is the beginning of {covered_by}, or the same."),
		Group: "Duplicate index", Why: "The longer index can do what the shorter one does, so the shorter one is mostly paid for on writes. It is worth keeping only when it is much smaller and read very often.",
		Fix:     func(r dexCheckRow) string { return "DROP INDEX CONCURRENTLY " + dexPGIndex(r) + ";" },
		FixNote: "An index that belongs to a unique constraint is dropped with ALTER TABLE … DROP CONSTRAINT instead."},
	{ID: "pg-invalid-indexes", Engine: dexPostgres, Category: "Tables and indexes", Title: "Invalid indexes",
		Answers: "Did a CREATE INDEX CONCURRENTLY fail and leave something behind?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT n.nspname AS schema_name, t.relname AS table_name, c.relname AS index_name, pg_get_indexdef(i.indexrelid) AS definition, i.indisready AS written_to
FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid JOIN pg_class t ON t.oid = i.indrelid JOIN pg_namespace n ON n.oid = t.relnamespace
WHERE NOT i.indisvalid AND n.nspname {db} AND NOT EXISTS (SELECT 1 FROM pg_locks l WHERE l.relation = i.indexrelid)`}},
		Cols:  dexCheckCols("written_to", "true: every write still pays for it, though no query can use it."),
		Look:  dexCheckLooks("", "{index_name} on {schema_name}.{table_name} is not valid: no query uses it."),
		Group: "Invalid index", Why: "CREATE INDEX CONCURRENTLY stopped half way, by an error or a deadlock. Queries cannot use the index, and writes may still have to keep it.",
		Fix:     func(r dexCheckRow) string { return "REINDEX INDEX CONCURRENTLY " + dexPGIndex(r) + ";" },
		FixNote: "Or drop it. If it was to be unique, look for duplicate rows first: they are the usual reason."},
	{ID: "pg-fk-without-index", Engine: dexPostgres, Category: "Tables and indexes", Title: "Foreign keys without an index",
		Answers: "Which foreign keys make a delete in the parent read the whole child table?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT n.nspname AS schema_name, c.relname AS table_name, k.conname AS constraint_name,
       (SELECT string_agg(quote_ident(a.attname), ', ' ORDER BY x.ord) FROM unnest(k.conkey) WITH ORDINALITY x(num, ord) JOIN pg_attribute a ON a.attrelid = k.conrelid AND a.attnum = x.num) AS key_columns,
       k.confrelid::regclass::text AS refers_to, c.reltuples::bigint AS rows_estimate
FROM pg_constraint k JOIN pg_class c ON c.oid = k.conrelid JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE k.contype = 'f' AND n.nspname {db} AND k.conparentid = 0 AND NOT EXISTS (
  SELECT 1 FROM pg_index i WHERE i.indrelid = k.conrelid AND i.indisvalid AND i.indpred IS NULL AND (i.indkey::int2[])[0:array_length(k.conkey, 1) - 1] @> k.conkey)
ORDER BY c.reltuples DESC`}},
		Look:  dexCheckLooks("", "{constraint_name} on {schema_name}.{table_name} ({key_columns}) has no index. It refers to {refers_to}."),
		Group: "Foreign key without an index", Why: "PostgreSQL does not make one by itself. Each delete of a parent row, and each change of its key, then reads the whole child table, holding its lock while it does.",
		Fix: func(r dexCheckRow) string {
			return "CREATE INDEX CONCURRENTLY ON " + dexPGTable(r) + " (" + r["key_columns"] + ");"
		},
		FixNote: "Not needed when parent rows are never deleted. CONCURRENTLY does not block writes, and cannot run inside a transaction or on a partitioned table."},
	{ID: "pg-key-headroom", Engine: dexPostgres, Category: "Tables and indexes", Title: "Integer keys running out",
		Answers: "How much of its range has each sequence, and the column it fills, used?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT sn.nspname AS schema_name, tc.relname AS table_name, a.attname AS column_name, format_type(a.atttypid, NULL) AS type, sc.relname AS sequence_name, s.last_value,
       least(s.max_value, CASE a.atttypid WHEN 'int2'::regtype THEN 32767 WHEN 'int4'::regtype THEN 2147483647 ELSE s.max_value END) AS max_value,
       round(100.0 * s.last_value / least(s.max_value, CASE a.atttypid WHEN 'int2'::regtype THEN 32767 WHEN 'int4'::regtype THEN 2147483647 ELSE s.max_value END), 2) AS used_percent
FROM pg_class sc JOIN pg_namespace ssn ON ssn.oid = sc.relnamespace JOIN pg_sequences s ON s.schemaname = ssn.nspname AND s.sequencename = sc.relname
JOIN pg_depend d ON d.objid = sc.oid AND d.classid = 'pg_class'::regclass AND d.refclassid = 'pg_class'::regclass AND d.deptype IN ('a', 'i')
JOIN pg_class tc ON tc.oid = d.refobjid JOIN pg_namespace sn ON sn.oid = tc.relnamespace JOIN pg_attribute a ON a.attrelid = d.refobjid AND a.attnum = d.refobjsubid
WHERE sc.relkind = 'S' AND s.last_value IS NOT NULL AND sn.nspname {db} ORDER BY used_percent DESC LIMIT 100`}},
		Cols:  dexCheckCols("max_value", "The smaller of what the sequence and the column's type allow. serial makes a bigint sequence for an integer column on old versions."),
		Look:  dexCheckLooks("used_percent > 60", "{schema_name}.{table_name}.{column_name} ({type}) has used {used_percent} % of its range: {last_value} of {max_value}."),
		Group: "Integer key running out", Why: "When the range is used up every INSERT fails. Changing the type rewrites the table, so it is better done long before.",
		Fix: func(r dexCheckRow) string {
			return "ALTER TABLE " + dexPGTable(r) + " ALTER COLUMN " + dexQuoteIdent(dexPostgres, r["column_name"]) + " TYPE bigint;"
		},
		FixNote: "This rewrites the table and its indexes under a lock that stops reads too. The sequence, and columns that refer to this one, may need the same change."},
	{ID: "pg-never-analyzed", Engine: dexPostgres, Category: "Vacuum and bloat", Title: "Tables without fresh statistics",
		Answers: "Which tables has ANALYZE never seen, or not since many changes?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT schemaname AS schema_name, relname AS table_name, n_live_tup AS rows_estimate, n_mod_since_analyze AS changes_since, greatest(last_analyze, last_autoanalyze) AS last_analyzed,
       CASE WHEN greatest(last_analyze, last_autoanalyze) IS NULL THEN 'yes' ELSE 'no' END AS never,
       round(100.0 * n_mod_since_analyze / greatest(n_live_tup, 1), 1) AS changed_percent
FROM pg_stat_user_tables WHERE schemaname {db} AND n_mod_since_analyze > 0 ORDER BY n_mod_since_analyze DESC LIMIT 100`}},
		Cols:  dexCheckCols("changes_since", "Rows inserted, changed or deleted since.", "never", "yes: no ANALYZE is on record. The record is lost in a crash."),
		Look:  dexCheckLooks("never = yes and rows_estimate > 100", "{schema_name}.{table_name} has never been analysed (about {rows_estimate} rows).", "never = no and changed_percent > 20 and rows_estimate > 1000", "{changed_percent} % of {schema_name}.{table_name} has changed since it was last analysed."),
		Group: "No fresh statistics", Why: "The planner guesses how many rows a condition matches from these statistics. Without them it uses fixed guesses, and can pick a slow plan.",
		Fix: func(r dexCheckRow) string { return "ANALYZE " + dexPGTable(r) + ";" }, FixNote: "It samples the table, and does not block reads or writes."},
	{ID: "pg-dead-rows", Engine: dexPostgres, Category: "Vacuum and bloat", Title: "Dead rows",
		Answers: "Which tables carry many rows that are deleted and not yet cleared?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT schemaname AS schema_name, relname AS table_name, n_live_tup AS live_rows, n_dead_tup AS dead_rows, round(100.0 * n_dead_tup / nullif(n_live_tup + n_dead_tup, 0), 1) AS dead_percent,
       round(pg_relation_size(relid) / 1048576.0, 1) AS table_mb, last_vacuum, last_autovacuum, autovacuum_count AS autovacuums
FROM pg_stat_user_tables WHERE schemaname {db} AND n_dead_tup > 0 ORDER BY n_dead_tup DESC LIMIT 100`}},
		Cols:  dexCheckCols("dead_rows", "An estimate. Autovacuum starts at 50 rows plus 20 % of the table, unless changed."),
		Look:  dexCheckLooks("dead_percent > 20 and dead_rows > 1000", "{dead_rows} dead rows in {schema_name}.{table_name} ({dead_percent} %)."),
		Group: "Dead rows", Why: "Every scan steps over them, and the table grows instead of using their room. If autovacuum has run and they are still there, something holds it back: a long transaction, a replication slot or a prepared transaction.",
		Fix: func(r dexCheckRow) string { return "VACUUM (VERBOSE, ANALYZE) " + dexPGTable(r) + ";" }, FixNote: "It does not block reads or writes. It makes the room usable again; it seldom makes the file smaller."},
	{ID: "pg-bloat", Engine: dexPostgres, Category: "Vacuum and bloat", Title: "Estimated table bloat",
		Answers: "Which tables are much larger than their rows need?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT schema_name, table_name, table_mb, round(greatest(table_mb - expected_mb, 0), 1) AS bloat_mb, round(100 * greatest(table_mb - expected_mb, 0) / nullif(table_mb, 0), 1) AS bloat_percent, fillfactor
FROM (SELECT n.nspname AS schema_name, c.relname AS table_name, round(pg_relation_size(c.oid) / 1048576.0, 1) AS table_mb,
             coalesce((SELECT split_part(o, '=', 2)::int FROM unnest(c.reloptions) o WHERE o LIKE 'fillfactor=%'), 100) AS fillfactor,
             (ceil(c.reltuples * (28 + s.width) / ((8192 - 24) * coalesce((SELECT split_part(o, '=', 2)::int FROM unnest(c.reloptions) o WHERE o LIKE 'fillfactor=%'), 100) / 100.0)) * 8192 / 1048576.0)::numeric AS expected_mb
      FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
      JOIN LATERAL (SELECT sum((1 - st.null_frac) * st.avg_width) + 4 AS width, count(*) AS cols FROM pg_stats st WHERE st.schemaname = n.nspname AND st.tablename = c.relname) s ON s.cols > 0
      WHERE c.relkind = 'r' AND c.reltuples > 0 AND n.nspname {db}) x
WHERE table_mb > 1 ORDER BY bloat_mb DESC LIMIT 50`}},
		Cols:  dexCheckCols("bloat_mb", "An estimate from the statistics: the size less what the rows should need. Padding between columns makes it too high. pgstattuple measures it.", "fillfactor", "Room left on purpose for updates counts as needed."),
		Look:  dexCheckLooks("bloat_percent > 40 and bloat_mb > 50", "About {bloat_mb} MB of {schema_name}.{table_name} ({bloat_percent} %) may be empty."),
		Group: "Bloat", Why: "Scans read the empty pages too, and they take room in memory and in backups. This is an estimate; pgstattuple gives the true figure.",
		Fix: func(r dexCheckRow) string { return "VACUUM (FULL, VERBOSE) " + dexPGTable(r) + ";" }, FixNote: "VACUUM FULL writes the table again and blocks reads while it does. pg_repack does the same work with short locks."},
	{ID: "pg-vacuum-progress", Engine: dexPostgres, Category: "Vacuum and bloat", Title: "Vacuums running now",
		Answers: "What is being vacuumed, and how far is it?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT p.pid, p.datname AS database_name, CASE WHEN p.datid = (SELECT oid FROM pg_database WHERE datname = current_database()) THEN p.relid::regclass::text ELSE p.relid::text END AS table_name, p.phase, a.backend_type,
       extract(epoch FROM now() - a.xact_start)::bigint AS seconds, round(100.0 * p.heap_blks_scanned / nullif(p.heap_blks_total, 0), 1) AS scanned_percent, p.index_vacuum_count AS index_passes, left(a.query, 200) AS statement
FROM pg_stat_progress_vacuum p JOIN pg_stat_activity a ON a.pid = p.pid ORDER BY seconds DESC`}},
		Cols: dexCheckCols("index_passes", "Times it had to go over the indexes. More than one: the list of dead rows did not fit in maintenance_work_mem.", "statement", "\"(to prevent wraparound)\" is one that will not give way to other sessions."),
		Look: dexCheckLooks("index_passes > 1", "{index_passes} passes over the indexes: maintenance_work_mem is small for this table.", "statement ~ wraparound", "This one has to finish: it stops the transaction ids from running out.")},
	{ID: "pg-wraparound", Engine: dexPostgres, Category: "Vacuum and bloat", Title: "Transaction id age by database",
		Answers: "How far is each database from running out of transaction ids?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT datname AS database_name, age(datfrozenxid) AS age, round(100.0 * age(datfrozenxid) / 2147483648, 2) AS used_percent, mxid_age(datminmxid) AS multixact_age,
       current_setting('autovacuum_freeze_max_age')::bigint AS autovacuum_starts_at FROM pg_database ORDER BY age(datfrozenxid) DESC`}},
		Cols: dexCheckCols("age", "Transactions since the oldest row that is not frozen. Past two thousand million the server stops taking writes."),
		Look: dexCheckLooks("used_percent > 25", "{database_name} has used {used_percent} % of its transaction ids since the last freeze.")},
	{ID: "pg-wraparound-tables", Engine: dexPostgres, Category: "Vacuum and bloat", Title: "Transaction id age by table",
		Answers: "Which tables hold the database's age back?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT n.nspname AS schema_name, c.relname AS table_name, greatest(age(c.relfrozenxid), age(t.relfrozenxid)) AS age,
       round(100.0 * greatest(age(c.relfrozenxid), age(t.relfrozenxid)) / 2147483648, 2) AS used_percent, round(pg_table_size(c.oid) / 1048576.0, 1) AS table_mb
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace LEFT JOIN pg_class t ON t.oid = c.reltoastrelid
WHERE c.relkind IN ('r', 'm') AND n.nspname {db} ORDER BY 3 DESC LIMIT 50`}},
		Look:  dexCheckLooks("used_percent > 25", "{schema_name}.{table_name} has used {used_percent} % of the transaction id range."),
		Group: "Old transaction ids", Why: "Rows have to be frozen before the ids run out, or the server stops taking writes. Autovacuum does it from 200 million transactions on, unless something holds it back.",
		Fix: func(r dexCheckRow) string { return "VACUUM (FREEZE, VERBOSE) " + dexPGTable(r) + ";" }, FixNote: "It reads the whole table once, and does not block reads or writes."},

	// ---------------------------------------------------------------- replication
	{ID: "pg-replicas", Engine: dexPostgres, Category: "Replication", Title: "Standbys connected to this server",
		Answers: "Which standbys follow, and how far behind is each?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT application_name, host(client_addr) AS client, state, sync_state, pg_wal_lsn_diff(sent_lsn, write_lsn)::bigint AS not_written_bytes, pg_wal_lsn_diff(write_lsn, flush_lsn)::bigint AS not_flushed_bytes,
       pg_wal_lsn_diff(flush_lsn, replay_lsn)::bigint AS not_replayed_bytes, extract(epoch FROM replay_lag)::numeric(12,3) AS replay_lag_seconds FROM pg_stat_replication ORDER BY application_name`}},
		Cols: dexCheckCols("not_replayed_bytes", "On its disk and not yet visible to its queries.", "replay_lag_seconds", "Empty when the standby has caught up and nothing is written."),
		Look: dexCheckLooks("replay_lag_seconds > 10", "{application_name} is {replay_lag_seconds} s behind.", "state != streaming", "{application_name} is in state {state}.")},
	{ID: "pg-replication-slots", Engine: dexPostgres, Category: "Replication", Title: "Replication slots",
		Answers: "Does a slot keep WAL, or old rows, for someone who does not read it?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT slot_name, slot_type, database AS database_name, active, wal_status, round(pg_wal_lsn_diff(CASE WHEN pg_is_in_recovery() THEN pg_last_wal_receive_lsn() ELSE pg_current_wal_lsn() END, restart_lsn) / 1048576.0, 1) AS kept_mb,
       round(safe_wal_size / 1048576.0, 1) AS left_mb, age(xmin) AS holds_back, age(catalog_xmin) AS holds_catalog_back FROM pg_replication_slots ORDER BY kept_mb DESC NULLS LAST`}},
		Cols: dexCheckCols("kept_mb", "WAL kept because this slot has not read it.", "wal_status", "lost: what the slot needs is gone, and its reader has to start over.", "left_mb", "Until the slot is lost. Empty: max_slot_wal_keep_size sets no limit."),
		Look: dexCheckLooks("active = false", "Nobody reads {slot_name}. It keeps {kept_mb} MB of WAL, and more all the time, until it is dropped.", "wal_status = lost", "{slot_name} has lost WAL it needs: its reader has to be built again.")},
	{ID: "pg-receiver", Engine: dexPostgres, Category: "Replication", Title: "This server as a standby",
		Answers: "Is this server a standby, and how old is what it shows?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT pg_is_in_recovery() AS standby, r.status, r.sender_host, r.sender_port, r.slot_name, pg_last_wal_receive_lsn()::text AS received, pg_last_wal_replay_lsn()::text AS replayed,
       pg_wal_lsn_diff(pg_last_wal_receive_lsn(), pg_last_wal_replay_lsn())::bigint AS not_replayed_bytes,
       extract(epoch FROM now() - pg_last_xact_replay_timestamp())::numeric(12,1) AS last_change_seconds FROM (SELECT 1) one LEFT JOIN pg_stat_wal_receiver r ON true`}},
		Cols: dexCheckCols("last_change_seconds", "Since the newest change shown here was committed. It grows on a quiet primary as well, so read it with not_replayed_bytes."),
		Look: dexCheckLooks("standby = true and status = ", "This is a standby and it is not connected to its primary.", "not_replayed_bytes > 16777216", "{not_replayed_bytes} bytes are received and not replayed. A long query here can hold replay up.")},
	{ID: "pg-subscriptions", Engine: dexPostgres, Category: "Replication", Title: "Logical subscriptions",
		Answers: "Do subscriptions run, and do they fail?",
		Stmts: []dexCheckStmt{
			{Min: "15", Verified: dexOnPG16, Text: `SELECT s.subname AS subscription, s.subenabled AS enabled, w.pid, w.received_lsn::text AS received, extract(epoch FROM now() - w.last_msg_receipt_time)::numeric(12,1) AS last_message_seconds,
       e.apply_error_count AS apply_errors, e.sync_error_count AS copy_errors
FROM pg_subscription s LEFT JOIN pg_stat_subscription w ON w.subid = s.oid AND w.relid IS NULL LEFT JOIN pg_stat_subscription_stats e ON e.subid = s.oid`},
			{Text: `SELECT s.subname AS subscription, s.subenabled AS enabled, w.pid, w.received_lsn::text AS received, extract(epoch FROM now() - w.last_msg_receipt_time)::numeric(12,1) AS last_message_seconds
FROM pg_subscription s LEFT JOIN pg_stat_subscription w ON w.subid = s.oid AND w.relid IS NULL`}},
		Look: dexCheckLooks("enabled = true and pid = ", "{subscription} is enabled and nothing applies it: the server's log says why.", "apply_errors > 0", "{subscription} failed {apply_errors} times while applying.", "enabled = false", "{subscription} is off.")},

	// ---------------------------------------------------------------- settings
	{ID: "pg-changed-settings", Engine: dexPostgres, Category: "Settings", Title: "Settings changed from their defaults",
		Answers: "What is set differently from what the server ships with, and where?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT name, setting AS value, unit, boot_val AS default_value, source, sourcefile AS file, pending_restart FROM pg_settings
WHERE source NOT IN ('default', 'override', 'client', 'session') AND setting IS DISTINCT FROM boot_val ORDER BY source, name`}},
		Cols: dexCheckCols("source", "configuration file, command line, database, user, and so on.", "pending_restart", "true: the file has a new value that waits for a restart."),
		Look: dexCheckLooks("pending_restart = true", "The file has another value for {name}: it needs a restart.")},
	{ID: "pg-settings-files", Engine: dexPostgres, Category: "Settings", Title: "Settings that differ from the files",
		Answers: "Which lines of the configuration files are not in effect?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT f.name, f.setting AS value_in_file, s.setting AS value_running, s.unit, s.source, f.sourcefile AS file, f.sourceline AS line, f.applied, f.error
FROM pg_file_settings f LEFT JOIN pg_settings s ON s.name = f.name WHERE NOT f.applied OR f.error IS NOT NULL ORDER BY f.name, f.seqno`}},
		Cols: dexCheckCols("applied", "false: a later line sets it again, the value is wrong, or it needs a restart.", "error", "What the server would say on reading it."),
		Look: dexCheckLooks("error != ", "{name}: {error}")},
	{ID: "pg-role-settings", Engine: dexPostgres, Category: "Settings", Title: "Settings for one role or database",
		Answers: "Does an account or a database run with settings of its own?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT coalesce(r.rolname, 'every role') AS account, coalesce(d.datname, 'every database') AS database_name, unnest(s.setconfig) AS setting
FROM pg_db_role_setting s LEFT JOIN pg_roles r ON r.oid = s.setrole LEFT JOIN pg_database d ON d.oid = s.setdatabase ORDER BY 1, 2, 3`}},
		Cols: dexCheckCols("setting", "Used from the account's next connection.")},
	{ID: "pg-durability", Engine: dexPostgres, Category: "Settings", Title: "What a crash could lose",
		Answers: "Do the settings keep every committed transaction?",
		Stmts:   []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT name, setting AS value FROM pg_settings WHERE name IN ('fsync', 'synchronous_commit', 'full_page_writes', 'wal_level', 'data_checksums', 'synchronous_standby_names', 'autovacuum', 'zero_damaged_pages') ORDER BY name`}},
		Look: dexCheckLooks("name = fsync and value = off", "A crash of the machine can damage the whole cluster.", "name = full_page_writes and value = off", "A page half written in a crash cannot be repaired.",
			"name = synchronous_commit and value = off", "The last commits before a crash can be lost, without damage.", "name = autovacuum and value = off", "Nothing clears dead rows or gathers statistics.",
			"name = zero_damaged_pages and value = on", "Damaged pages are emptied instead of reported.", "name = data_checksums and value = off", "Damage on disk is not noticed when a page is read.")},
	{ID: "pg-extensions", Engine: dexPostgres, Category: "Settings", Title: "Extensions",
		Answers: "What is installed in this database, and is it older than its files?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT e.extname AS name, n.nspname AS schema_name, e.extversion AS installed, a.default_version AS available, (e.extversion IS DISTINCT FROM a.default_version) AS differs
FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace LEFT JOIN pg_available_extensions a ON a.name = e.extname ORDER BY 1`}},
		Look: dexCheckLooks("differs = true", "{name} is {installed}; the files are {available}. ALTER EXTENSION … UPDATE brings it up.")},
	{ID: "pg-collation-versions", Engine: dexPostgres, Category: "Settings", Title: "Collation versions",
		Answers: "Did the operating system's sort order change under the indexes?",
		Stmts: []dexCheckStmt{{Min: "15", Verified: dexOnPG16, Text: `SELECT datname AS database_name, datcollate AS collation_name, datcollversion AS made_with, pg_database_collation_actual_version(oid) AS now_is,
       (datcollversion IS DISTINCT FROM pg_database_collation_actual_version(oid)) AS differs FROM pg_database WHERE datallowconn ORDER BY 1`}},
		Needs: "A database's collation version is kept from PostgreSQL 15.",
		Look:  dexCheckLooks("differs = true", "{database_name} was made with version {made_with} and the system has {now_is}. Text indexes may be in the wrong order: REINDEX, then ALTER DATABASE … REFRESH COLLATION VERSION.")},

	// ---------------------------------------------------------------- accounts
	{ID: "pg-roles", Engine: dexPostgres, Category: "Accounts", Title: "Roles that can do more than most",
		Answers: "Which roles are superusers, skip row security, or can replicate?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT rolname AS account, rolcanlogin AS can_log_in, rolsuper AS superuser, rolcreaterole AS creates_roles, rolcreatedb AS creates_databases, rolreplication AS replication, rolbypassrls AS skips_row_security, rolvaliduntil AS valid_until
FROM pg_roles WHERE rolname !~ '^pg_' AND (rolsuper OR rolcreaterole OR rolcreatedb OR rolreplication OR rolbypassrls) ORDER BY rolsuper DESC, rolname`}},
		Look: dexCheckLooks("superuser = true and can_log_in = true and account != postgres", "{account} can log in and is a superuser: no privilege check applies to it.")},
	{ID: "pg-public-grants", Engine: dexPostgres, Category: "Accounts", Title: "What everyone may do",
		Answers: "Which tables are open to every role?",
		Stmts: []dexCheckStmt{{Verified: dexOnPG16, Text: `SELECT n.nspname AS schema_name, c.relname AS table_name, string_agg(x.privilege_type, ', ' ORDER BY x.privilege_type) AS privileges
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace CROSS JOIN LATERAL aclexplode(c.relacl) x
WHERE x.grantee = 0 AND c.relkind IN ('r', 'p', 'v', 'm', 'f') AND n.nspname {db} GROUP BY 1, 2 ORDER BY 1, 2`}},
		Look: dexCheckLooks("privileges ~ INSERT", "Every role may write to {schema_name}.{table_name}.", "privileges ~ DELETE", "Every role may delete from {schema_name}.{table_name}.")},
}

// dexPGNoExtension says why a check on pg_stat_statements has no answer: the extension is not in
// this database, or the server was not started with it.
func dexPGNoExtension(e *dexError) string {
	switch {
	case e == nil:
	case strings.Contains(e.Message, dexNeedsPGSS):
		return "pg_stat_statements is not in this database. CREATE EXTENSION pg_stat_statements adds it; the server also has to load it (shared_preload_libraries)."
	case strings.Contains(e.Message, "must be loaded via"):
		return "pg_stat_statements is in this database but the server does not load it: it has to be in shared_preload_libraries, and that needs a restart."
	}
	return ""
}
