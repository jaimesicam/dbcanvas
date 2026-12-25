// coreFixtures.js — the mockup's data (Core dump mockup, boards Open, Main, Session, Cluster,
// By hand) in the contract's shapes. Used by the render checks, and by the page itself while
// developing: localStorage['dbcanvas.coreFixtures'] = '1' (see coreApi.js). Numbers are
// illustrative, as on the mockup.

const T = (hms) => `2026-12-19T${hms}.000Z`

// ---------------------------------------------------------------- cores (Open)

export const FIX_CORES = {
  cores: [
    { id: 'fx:7412', name: 'core.mysqld.7412', engine: 'mysql', product: 'Percona Server', version: '8.4.13', node: 'ps-01', nodeKind: 'vm', how: 'crash', size: 2.1e9, at: T('10:20:00'), state: 'ready', binary: '/usr/sbin/mysqld',
      verdict: { class: 'hang-abort', line: '41 of 58 threads behind the log flusher, in fsync for 947 s' }, readers: { done: 14, total: 16 } },
    { id: 'fx:2291', name: 'core.mysqld.2291', engine: 'mysql', product: 'PXC', version: '8.0.42', node: 'pxc-02', nodeKind: 'container', how: 'live', size: 1.4e9, at: T('09:58:00'), state: 'ready', binary: '/usr/sbin/mysqld',
      verdict: { class: 'cluster', line: 'lost 2 of 3 peers 41 s before the core; 9 sessions wait for a Primary view' }, readers: { done: 19, total: 19 } },
    { id: 'fx:118', name: 'core.postgres.118', engine: 'postgres', product: 'PostgreSQL', version: '17.5', node: 'pg-01', nodeKind: 'container', how: 'live', size: 212e6, at: T('09:41:00'), state: 'ready', binary: '/usr/pgsql-17/bin/postgres',
      verdict: { class: 'snapshot', line: 'one backend of 34: idle in transaction for 312 s, holds 3 locks, 6 backends queue behind it' }, readers: { done: 9, total: 9 } },
    { id: 'fx:mongod', name: 'core.mongod.1', engine: 'mongodb', product: 'Percona Server for MongoDB', version: '8.0', node: 'rs0-01', nodeKind: 'container', how: 'live', size: 3.8e9, at: T('09:33:00'), state: 'ready', binary: '/usr/bin/mongod',
      verdict: { class: 'snapshot', line: 'PRIMARY · 2 operations wait for a collection lock held by an index build' }, readers: { done: 7, total: 7 } },
    { id: 'fx:valkey', name: 'core.valkey-server.1', engine: 'valkey', product: 'Valkey', version: '8.1', node: 'vk-01', nodeKind: 'container', how: 'live', size: 96e6, at: T('09:27:00'), state: 'ready', binary: '/usr/bin/valkey-server',
      verdict: { class: 'snapshot', line: 'main thread inside a Lua script for 28 s; 112 clients queued; 1 replica 4 MB behind' }, readers: { done: 6, total: 6 } },
    { id: 'fx:5530', name: 'core.mysqld.5530', engine: 'mysql', product: 'Percona Server', version: '8.0.43', node: 'upload from db7', nodeKind: '', how: 'crash', size: 6.2e9, at: T('09:12:00'), state: 'preparing', progress: 60,
      verdict: { class: 'signal', line: 'building the analysis client: debug packages 3 of 5' },
      steps: [
        { id: 'identify', title: 'Identify the build', text: 'mysqld of Percona Server, 8.0.43-34, x86_64', state: 'done' },
        { id: 'needs', title: 'Find what the core needs', text: '41 shared objects mapped, 58 threads', state: 'done' },
        { id: 'install', title: 'Install the same build and its debug packages', text: 'percona-server-server-debuginfo · 3 of 5', state: 'running' },
        { id: 'types', title: 'Prepare the types', state: 'todo' },
        { id: 'check', title: 'Check the core', state: 'todo' },
      ] },
  ],
  nodes: [
    { stackId: 1, nodeId: 'ps-01', label: 'ps-01', stackName: 'lab', engine: 'mysql', nodeKind: 'vm',
      can: { live: { ok: true }, abort: { ok: true, why: 'checked when you take: the core size limit, core_pattern and, for MySQL, core_file' } } },
    { stackId: 1, nodeId: 'pxc-01', label: 'pxc-01', stackName: 'lab', engine: 'mysql', nodeKind: 'container', cluster: 'pxc',
      can: { live: { ok: true }, abort: { ok: false, why: 'kernel.core_pattern is "|/usr/lib/systemd/systemd-coredump %P %u %g %s %t %c %h": the Docker host\'s kernel pipes a crash core to a program on the host, not into this container. Use a VM node for a fatal core; a live core works here' } } },
    { stackId: 1, nodeId: 'pg-01', label: 'pg-01', stackName: 'lab', engine: 'postgres', nodeKind: 'container',
      can: { live: { ok: true }, abort: { ok: true, why: "checked when you take: a container keeps a fatal core only where the Docker host's core_pattern is a plain file name" } } },
    { stackId: 1, nodeId: 'vk-01', label: 'vk-01', stackName: 'lab', engine: 'valkey', nodeKind: 'container',
      can: { live: { ok: true }, abort: { ok: true, why: "checked when you take: a container keeps a fatal core only where the Docker host's core_pattern is a plain file name" } } },
  ],
}

// ---------------------------------------------------------------- the registry (By hand)

// [id, title, engine, needs, cost, view, verified, question, sample output, how it finds it, not in a core]
const R = [
  ['any.process', 'What killed it, when it started, command line, environment (masked)', 'any', 'none', 'seconds', 'overview', ['ps 8.4.13', 'pxc 8.0.42'], 'The signal, who sent it, the process start time and its command line.', 'signal   6 SIGABRT  from the process itself\nstarted  09:12:04\nexe      /usr/sbin/mysqld', 'Reads the core notes: NT_SIGINFO, NT_PRPSINFO, the auxiliary vector.', 'the environment of other processes.'],
  ['any.threads', 'Every thread: name, state, top frames, grouped by identical stack', 'any', 'none', 'seconds', 'stack', ['ps 8.4.13'], 'Every thread with its name and top frames, identical stacks folded.', ' 30 threads  poll ← vio_io_wait ← do_command\n  8 threads  os_event::wait ← log_write_up_to', 'Walks gdb\'s thread list and unwinds each.', '—'],
  ['any.mutexes', 'Who holds each mutex a thread waits for', 'any', 'none', 'seconds', 'waits', ['ps 8.4.13'], 'For every thread in pthread_mutex_lock, the owner LWP.', 'thread 114 → mutex 0x55d0… owner LWP 7533', 'Reads __data.__owner of the mutex in the first argument.', '—'],
  ['any.syscalls', 'Which thread is in which system call, with arguments', 'any', 'none', 'seconds', 'waits', ['ps 8.4.13'], 'For every thread stopped in the kernel: the call and its arguments.', 'thread 37  pwrite64(11, …, 1536, 385536)\nthread 122 write(21, …)', 'The call number and arguments are in each thread\'s saved registers.', 'how long the kernel has been in the call, and why.'],
  ['mysql.threadmap', 'Session ↔ LWP ↔ gdb thread, for every thread', 'mysql', 'debuginfo', 'seconds', 'overview', ['ps 8.4.13'], 'Which session runs on which thread.', '58 of 58 by thread pointer (arm64)', 'current_thd from each thread\'s TLS block.', '—'],
  ['mysql.sessions', 'The processlist: who, what statement, since when, in which state', 'mysql', 'debuginfo', 'seconds', 'sessions', ['ps 8.0.43', 'ps 8.4.13'], 'The processlist the server can no longer give: every session with its user, host, schema, command, state, statement text and start time.', ' id  user  host        db      cmd    time  state\n 97  root  localhost   qr_lab  Sleep  1204  -\n113  app   10.112.4.7  qr_lab  Query   947  waiting for handler commit', 'Walks the session manager\'s list and reads each field by name. "time" is counted back from the newest timestamp in the core.', 'what the client was about to send; rows already sent.'],
  ['mysql.mdl', 'Metadata lock queues: granted, waiting, in order', 'mysql', 'debuginfo', 'seconds', 'locks', ['ps 8.4.13'], 'Every metadata lock with its granted and waiting requests in queue order. Works when performance_schema is off.', 'TABLE qr_lab.t\n  granted  SHARED_READ  session 97\n  waiting  EXCLUSIVE    session 123  600 s', 'Walks the lock map and each lock\'s ticket lists.', 'when each granted lock was taken (inferred from the transaction start).'],
  ['mysql.rowlocks', 'InnoDB transactions, the locks they hold, who waits for whom', 'mysql', 'debuginfo', 'tens', 'locks', ['ps 8.4.13'], 'Transactions with their record and table locks, and for each waiter the transaction that blocks it.', 'trx 48217  session 121  LOCK WAIT 946 s\n  blocked by trx 48211  session 116', 'Walks the transaction list and the waiting lock\'s page.', 'the row itself, unless buffer pool pages are in the core.'],
  ['mysql.innodb.semaphores', 'Which threads wait for which latch, since when, and who holds it', 'mysql', 'debuginfo', 'seconds', 'engine', ['ps 8.4.13'], 'The SEMAPHORES section of SHOW ENGINE INNODB STATUS, from a server that could not print it.', 'session 132  64 s  X-latch srv0tmp.h:293\n  held by session 131', 'Reads the wait array\'s cells.', 'readers of a latch held in shared mode: InnoDB only counts them.'],
  ['mysql.innodb.files', 'InnoDB files by descriptor: redo, tablespaces, temp', 'mysql', 'debuginfo', 'seconds', 'engine', ['ps 8.4.13'], 'Each open InnoDB file with its descriptor.', 'fd 11  #innodb_redo/#ib_redo182\nfd 9   ibdata1', 'Reads fil_system\'s file list.', '—'],
  ['mysql.files', 'The server\'s own files by descriptor', 'mysql', 'symbols', 'seconds', 'server', [], 'The slow log, the general log, the binlog, by descriptor.', 'fd 21  /var/lib/mysql/slow.log', 'Reads my_file_info.', '—'],
  ['mysql.binlog', 'Group commit stages, who leads, who follows; binlog position', 'mysql', 'debuginfo', 'seconds', 'server', [], 'The three commit stages with their leader and queue, plus the binlog file and position.', 'flush stage  leader session 113  followers 114 … 120', 'Reads the stage manager\'s queues.', '—'],
  ['mysql.errorlog', 'The error log\'s last lines, from memory', 'mysql', 'debuginfo', 'seconds', 'server', ['ps 8.4.13'], 'The error log as the server kept it in memory.', '10:18:00 [ERROR] MY-012872 Semaphore wait has lasted > 60 seconds.', 'Reads the ring buffer behind performance_schema.error_log.', 'lines older than the buffer holds.'],
  ['mysql.digests', 'Statement digests: the top statements by time', 'mysql', 'debuginfo', 'minutes', 'server', [], 'performance_schema digests, from memory.', '', '', ''],
  ['mysql.status', 'Status counters', 'mysql', 'debuginfo', 'tens', 'server', [], 'SHOW GLOBAL STATUS, from memory.', '', '', ''],
  ['mysql.rowlocks.record', 'The locked record\'s bytes', 'mysql', 'debuginfo', 'seconds', 'locks', [], 'The row a lock is on, read from its page.', '', '', 'buffer pool pages, by default.'],
  ['galera.state', 'Cluster UUID, position, safe_to_bootstrap: what grastate.dat would say now', 'galera', 'debuginfo', 'seconds', 'cluster', ['pxc 8.0.42', 'pxc 8.4'], 'The node\'s position as it knew it, when the file on disk says -1.', 'cluster_uuid       7d3e9a52-…-c41a\nseqno              48211        (grastate.dat on disk: -1)\nsafe_to_bootstrap  0\nnode_state         SYNCED\nview               id=14 status=non-primary members=1', 'Reads the replicator\'s own copy of the state.', '—'],
  ['galera.view', 'The current view and the one before it', 'galera', 'debuginfo', 'seconds', 'cluster', ['pxc 8.0.42'], 'Views with members and weights.', 'view 14  non-Primary  members pxc-02', 'Reads the group communication\'s current view.', '—'],
  ['galera.gcomm', 'Each peer: link, membership state, last heard, resends', 'galera', 'debuginfo', 'seconds', 'cluster', [], 'Each peer as the group communication layer saw it.', 'pxc-01  inactive  last heard 09:57:19', 'Walks evs::Proto\'s known map.', '—'],
  ['galera.monitors', 'Apply and commit order positions; flow control; receive queue', 'galera', 'debuginfo', 'seconds', 'cluster', [], 'Monitors, flow control and the receive queue.', 'local 48211/48211  apply 48211/48211', 'Reads the replicator\'s monitors.', '—'],
  ['postgres.activity', 'pg_stat_activity for every backend, from one backend\'s core', 'postgres', 'debuginfo', 'seconds', 'sessions', [], 'Every backend from shared memory.', '', 'Reads the PGPROC array and backend status.', ''],
  ['postgres.locks', 'pg_locks: the lock table and its wait queues', 'postgres', 'debuginfo', 'seconds', 'locks', [], '', '', '', ''],
  ['postgres.wal', 'WAL insert, write and flush positions', 'postgres', 'debuginfo', 'seconds', 'engine', [], '', '', '', ''],
  ['mongodb.ops', 'currentOp: every operation with its namespace, command and time', 'mongodb', 'debuginfo', 'seconds', 'sessions', [], '', '', '', ''],
  ['mongodb.wiredtiger', 'WiredTiger cache and checkpoint', 'mongodb', 'debuginfo', 'seconds', 'engine', [], '', '', '', ''],
  ['valkey.clients', 'CLIENT LIST: every client, its command, buffers, blocked or not', 'valkey', 'debuginfo', 'seconds', 'sessions', [], '', '', '', ''],
  ['valkey.persistence', 'RDB and AOF state', 'valkey', 'debuginfo', 'seconds', 'engine', [], '', '', '', ''],
]

export const FIX_REGISTRY = {
  readers: R.map(([id, title, engine, needs, cost, view, verified, question, sample, how, absent]) => ({
    id, title, engine, needs, cost, view, products: [], after: [],
    versions: { verified, read: [] }, question, sample, how, absent,
  })),
}

// ---------------------------------------------------------------- reader states

const ST = (id, state, tookMs, summary, extra = {}) => ({ id, state, took_ms: tookMs, summary, at: T('10:21:00'), ...extra })

export const FIX_READERS = {
  'fx:7412': {
    engine: 'mysql',
    readers: [
      ST('any.process', 'done', 100, 'signal 6 from the process itself'),
      ST('any.threads', 'done', 800, '58 threads, 3 in a system call'),
      ST('any.syscalls', 'done', 400, '3 threads in a system call'),
      ST('any.mutexes', 'done', 300, '9 mutex waits, 2 owners'),
      ST('mysql.threadmap', 'done', 400, '58 of 58 by thread pointer (arm64)'),
      ST('mysql.sessions', 'done', 2100, '14 sessions'),
      ST('mysql.mdl', 'done', 1300, '7 locks, 5 waiting'),
      ST('mysql.rowlocks', 'done', 3800, '3 transactions, 1 waiting'),
      ST('mysql.innodb.semaphores', 'done', 900, '3 waiting cells: TEMP_POOL_MANAGER'),
      ST('mysql.innodb.files', 'done', 1200, 'redo, slow log, temp tablespaces named'),
      ST('mysql.binlog', 'done', 600, 'stages read; position not found in this build', { partial: true, why: 'binlog position not found in this build (spec 17.5)' }),
      ST('mysql.errorlog', 'done', 4000, '20,812 lines in the buffer'),
      ST('mysql.rowlocks.record', 'idle', null, '', { applies: false, why: 'not in this core: buffer pool pages are excluded' }),
      ST('mysql.digests', 'running', null, '', { progress: 40 }),
      ST('mysql.status', 'queued', null, ''),
      ST('galera.state', 'idle', null, '', { applies: false, why: 'not a Galera node' }),
    ],
  },
  'fx:2291': {
    engine: 'mysql',
    readers: [
      ST('any.process', 'done', 100, 'no signal: a live core'),
      ST('mysql.sessions', 'done', 1900, '11 sessions'),
      ST('galera.state', 'done', 300, 'seqno 48,211 in memory; -1 on disk'),
      ST('galera.view', 'done', 200, 'non-Primary · 1 of 3'),
      ST('galera.gcomm', 'done', 900, '2 peers inactive'),
      ST('galera.monitors', 'done', 300, 'nothing in flight'),
    ],
  },
}

// ---------------------------------------------------------------- envelopes

const kv = (label, value, state = 'read', why = '') => ({ label, value, state, ...(why ? { why } : {}) })

export const FIX_ENVELOPES = {
  'any.process': {
    reader: 'any.process', v: 1, ok: true, took_ms: 100,
    sections: [{ title: 'The process', kind: 'kv', items: [
      kv('Signal', '6 SIGABRT, sent by the process itself'),
      kv('Assertion', 'srv0srv.cc: semaphore wait has lasted > 60 seconds'),
      kv('Started', '2026-12-19 09:12:04', 'inferred', 'from the process start in jiffies and the boot time in the core notes'),
      kv('Command line', '/usr/sbin/mysqld --defaults-file=/etc/my.cnf --user=mysql'),
      kv('Environment', '(12 variables, 2 masked)'),
    ] }],
    facts: { signal: { no: 6, name: 'SIGABRT', self: true } },
  },
  'mysql.sessions': {
    reader: 'mysql.sessions', v: 1, ok: true, took_ms: 2100,
    sections: [
      { title: 'Sessions', kind: 'table', columns: [
        { key: 'id', label: 'Id' }, { key: 'who', label: 'Who' }, { key: 'state', label: 'State' },
        { key: 'wait', label: 'Waits on' }, { key: 'statement', label: 'Statement' }, { key: 'time', label: 'For' }],
      rows: [
        { id: 97, who: 'root@localhost', state: 'idle in transaction', wait: 'idle holder', statement: 'SELECT * FROM qr_lab.t LIMIT 1', time: '1,204 s', lwp: 7501,
          trx: '47102 · started 10:00:39 · REPEATABLE READ · read-only so far', holds: 'MDL SHARED_READ on qr_lab.t; oldest read view', connection: 'unix socket · mysql client 8.4.13 · os_user jaime' },
        { id: 113, who: 'app@10.112.4.7', state: 'waiting for handler commit', wait: 'group commit', statement: 'INSERT INTO qr_lab.w (t, pad) VALUES (812, …)', time: '947 s', lwp: 7533,
          trx: '48204 · prepared in engine', holds: 'binlog flush stage (leader) · LOCK_log', connection: 'TCP 10.112.4.7:51822 · TLS 1.3' },
        { id: 121, who: 'app@10.112.4.7', state: 'updating · waiting for a row lock', wait: 'row lock', statement: 'UPDATE qr_lab.w SET t = t + 1 WHERE id = 412', time: '946 s', lwp: 7541,
          trx: '48217 · LOCK WAIT', holds: 'MDL SHARED_WRITE on qr_lab.w', connection: { value: 'TCP 10.112.4.7:51840', state: 'read' } },
        { id: 122, who: 'root@localhost', state: 'executing', wait: 'disk', statement: 'SELECT COUNT(*) FROM qr_lab.big', time: '788 s', lwp: 7552 },
        { id: 123, who: 'root@localhost', state: 'waiting for table metadata lock', wait: 'metadata lock', statement: 'ALTER TABLE qr_lab.t ADD COLUMN x INT', time: '600 s', lwp: 7560 },
        { id: 130, who: 'probe@10.112.4.9', state: 'idle', wait: '', statement: { value: 'SELECT 1', state: 'inferred', why: 'the statement buffer was reused; the digest text matches' }, time: '1 s' },
        { id: 131, who: 'dbcanvas_monitor@10.112.4.2', state: 'creating a temporary tablespace', wait: 'disk', statement: { value: null, state: 'absent', why: 'the statement buffer was freed when the query moved to its temporary table' }, time: '65 s', lwp: 7570 },
      ] },
    ],
    notes: ['Passwords in statements and connection attributes are masked.'],
  },
  'mysql.mdl': {
    reader: 'mysql.mdl', v: 1, ok: true, took_ms: 1300,
    sections: [
      { title: 'Metadata locks', kind: 'table', columns: [
        { key: 'object', label: 'Object' }, { key: 'status', label: 'Status' }, { key: 'type', label: 'Type' },
        { key: 'session', label: 'Session' }, { key: 'duration', label: 'Duration' }, { key: 'since', label: 'Since' }],
      rows: [
        { object: 'TABLE qr_lab.t', status: 'granted', type: 'SHARED_READ', session: 97, duration: 'transaction', since: { value: '10:00:39', state: 'inferred', why: 'from the transaction start: a ticket keeps no time of its own' } },
        { object: 'TABLE qr_lab.t', status: 'waiting', type: 'EXCLUSIVE', session: 123, duration: 'statement', since: '600 s' },
        { object: 'TABLE qr_lab.t', status: 'waiting', type: 'SHARED_READ', session: '124–127', duration: 'transaction', since: '598 s' },
      ] },
      { title: 'Why the SELECTs wait', kind: 'text', text: 'SHARED_READ is compatible with session 97\'s lock, but the EXCLUSIVE request of session 123 is ahead of them in the queue.' },
    ],
  },
  'mysql.rowlocks': {
    reader: 'mysql.rowlocks', v: 1, ok: true, took_ms: 3800,
    sections: [
      { title: 'Row locks', kind: 'table', columns: [
        { key: 'record', label: 'Record' }, { key: 'status', label: 'Status' }, { key: 'mode', label: 'Mode' },
        { key: 'session', label: 'Session' }, { key: 'trx', label: 'Trx' }, { key: 'row', label: 'Row' }],
      rows: [
        { record: 'qr_lab.w · PRIMARY · page 5, heap 87', status: 'granted', mode: 'X, REC_NOT_GAP', session: 116, trx: 48211, row: { value: 'id = 412', state: 'inferred', why: 'from the statement: the record bytes are not in the core' } },
        { record: 'qr_lab.w · PRIMARY · page 5, heap 87', status: 'waiting', mode: 'X, REC_NOT_GAP', session: 121, trx: 48217, row: { value: null, state: 'absent', why: 'buffer pool pages are not in this core (innodb_buffer_pool_in_core_file=OFF)' } },
      ] },
    ],
  },
  'mysql.innodb.semaphores': {
    reader: 'mysql.innodb.semaphores', v: 1, ok: true, took_ms: 900,
    sections: [
      { title: 'Waiting cells', kind: 'table', columns: [
        { key: 'thread', label: 'Waiter' }, { key: 'latch', label: 'Latch' }, { key: 'where', label: 'Asked at' }, { key: 'holder', label: 'Held by' }, { key: 'since', label: 'Since' }],
      rows: [
        { thread: 'session 132', latch: 'TEMP_POOL_MANAGER (X)', where: 'srv0tmp.h:293', holder: 'session 131', since: '64 s', lwp: 7571 },
        { thread: 'session 133', latch: 'TEMP_POOL_MANAGER (X)', where: 'srv0tmp.h:293', holder: 'session 131', since: '63 s' },
        { thread: 'session 134', latch: 'TEMP_POOL_MANAGER (X)', where: 'srv0tmp.h:293', holder: 'session 131', since: '61 s' },
      ] },
    ],
  },
  'mysql.innodb.files': {
    reader: 'mysql.innodb.files', v: 1, ok: true, took_ms: 1200,
    sections: [{ title: 'Files', kind: 'kv', items: [
      kv('fd 11', '#innodb_redo/#ib_redo182'), kv('fd 9', 'ibdata1'), kv('Temporary tablespaces', '20 of 20 in use'),
      kv('Flushed LSN', '596,396,686', 'read'), kv('Pending writes', '1'),
    ] }],
  },
  'mysql.binlog': {
    reader: 'mysql.binlog', v: 1, ok: true, took_ms: 600,
    sections: [{ title: 'Group commit', kind: 'kv', items: [
      kv('Flush stage', 'leader session 113 · followers 114 … 120'), kv('Sync stage', 'empty'), kv('Commit stage', 'empty'),
      kv('Position', null, 'absent', 'not found in this build (spec 17.5)'),
    ] }],
    errors: ['binlog position: no symbol "mysql_bin_log.m_binlog_file" in this build'],
  },
  'mysql.errorlog': {
    reader: 'mysql.errorlog', v: 1, ok: true, took_ms: 4000,
    sections: [{ title: 'Error log (from memory)', kind: 'text', text: '10:05:49 [Warning] MY-012985 A long semaphore wait: …\n10:16:55 [Note] the 20th temporary tablespace was taken\n10:18:00 [ERROR] MY-012872 Semaphore wait has lasted > 60 seconds.' }],
  },
  'galera.state': {
    reader: 'galera.state', v: 1, ok: true, took_ms: 300,
    sections: [
      { title: 'State: memory against the files', kind: 'table', columns: [
        { key: 'what', label: '' }, { key: 'core', label: 'In the core' }, { key: 'grastate', label: 'grastate.dat' }, { key: 'gvwstate', label: 'gvwstate.dat' }, { key: 'reading', label: 'Reading' }],
      rows: [
        { what: 'Cluster UUID', core: '7d3e9a52-…-c41a', grastate: '7d3e9a52-…-c41a', gvwstate: { value: null, state: 'absent', why: 'not kept there' }, reading: 'same' },
        { what: 'Position (seqno)', core: '48,211', grastate: '-1', gvwstate: { value: null, state: 'absent', why: 'not kept there' }, reading: 'file says "running"; memory has the number' },
        { what: 'safe_to_bootstrap', core: '0', grastate: '0', gvwstate: { value: null, state: 'absent', why: 'not kept there' }, reading: 'same' },
        { what: 'View', core: 'non-Primary · id 14 · 1 member', grastate: { value: null, state: 'absent', why: 'not kept there' }, gvwstate: 'Primary · id 13 · 3 members', reading: 'file is one view behind: it is only written for Primary views' },
      ] },
      { title: 'If you must pick a node to bootstrap from', kind: 'text', text: 'This core gives 48,211 without starting the server. Compare with the other nodes\' cores or --wsrep-recover; the highest number wins.' },
    ],
  },
  'galera.view': {
    reader: 'galera.view', v: 1, ok: true, took_ms: 200,
    sections: [{ title: 'Views', kind: 'table', columns: [{ key: 'id', label: 'View' }, { key: 'status', label: 'Status' }, { key: 'since', label: 'Since' }, { key: 'members', label: 'Members' }],
      rows: [
        { id: 14, status: 'non-Primary', since: '09:57:34', members: 'pxc-02 · left without saying goodbye: pxc-01, pxc-03' },
        { id: 13, status: 'Primary', since: '09:12:40 – 09:57:34', members: 'pxc-01, pxc-02, pxc-03 · weights 1 + 1 + 1' },
      ] }],
  },
  'galera.gcomm': {
    reader: 'galera.gcomm', v: 1, ok: true, took_ms: 900,
    sections: [{ title: 'Peers, as the group communication layer saw them', kind: 'table', columns: [
      { key: 'peer', label: 'Peer' }, { key: 'addr', label: 'Address' }, { key: 'link', label: 'Link' }, { key: 'state', label: 'Membership' }, { key: 'heard', label: 'Last heard' }, { key: 'what', label: 'What happened' }],
    rows: [
      { peer: 'pxc-02', addr: 'this node', link: '—', state: 'operational', heard: '—', what: 'member of view 14' },
      { peer: 'pxc-01', addr: '10.112.4.11:4567', link: 'connected, silent', state: 'inactive', heard: { value: '09:57:19 · 41 s before the core', state: 'inferred', why: 'evs::Node::tstamp is a monotonic clock: converted with the pair of clocks the provider keeps' }, what: 'suspected at 09:57:24, inactive at 09:57:34' },
      { peer: 'pxc-03', addr: '10.112.4.13:4567', link: 'reconnecting', state: 'inactive', heard: '09:57:19 · 41 s before the core', what: 'socket closed by the peer at 09:57:36; 4 reconnect attempts' },
    ] }],
  },
  'galera.monitors': {
    reader: 'galera.monitors', v: 1, ok: true, took_ms: 300,
    sections: [{ title: 'This node', kind: 'kv', items: [
      kv('State', 'Synced, not ready for queries (wsrep_ready=OFF)'), kv('Last committed', '48,211'), kv('Receive queue', '0'),
      kv('Flow control', 'not paused · sent 0 · received 2 in the last view'),
      kv('Monitors', 'local 48,211 / 48,211 · apply 48,211 / 48,211 · commit 48,211 / 48,211'),
    ] }],
  },
}

// ---------------------------------------------------------------- the wait graph (Main)

const n = (id, kind, label, sub, extra = {}) => ({ id, kind, label, sub, ...extra })
const e = (from, to, kind, object, since, evidence, extra = {}) => ({ from, to, kind, object, since_s: since, evidence, ...extra })

export const FIX_WAITS = {
  nodes: [
    n('thread:7449', 'thread', 'thread 37', 'log writer', { lwp: 7449, doing: 'pwrite64(11, …, 1536, 385536)' }),
    n('thread:7450', 'thread', 'thread 38', 'log flusher', { lwp: 7450, doing: 'log_flusher → waits for the writer' }),
    n('session:113', 'session', 'session 113', 'app@10.112.4.7', { lwp: 7533, doing: 'INSERT INTO qr_lab.w (t, pad) VALUES (812, …)' }),
    n('session:114', 'session', 'session 114', 'app@10.112.4.7', { doing: 'INSERT …' }),
    n('session:116', 'session', 'session 116', 'app@10.112.4.7', { doing: 'UPDATE qr_lab.w SET t = t + 1 WHERE id = 412' }),
    n('session:121', 'session', 'session 121', 'app@10.112.4.7', { lwp: 7541, doing: 'UPDATE qr_lab.w SET t = t + 1 WHERE id = 412' }),
    n('obj:rec', 'object', 'record in PRIMARY of qr_lab.w', 'page 5, heap 87'),
    n('file:redo', 'file', '#innodb_redo/#ib_redo182', 'fd 11'),
    n('session:122', 'session', 'session 122', 'root@localhost · slow query', { lwp: 7552, doing: 'write(21, …)' }),
    n('session:135', 'session', 'session 135', 'app@10.112.4.7', { doing: 'SELECT … (logging to the slow log)' }),
    n('session:136', 'session', 'session 136', 'app@10.112.4.7', { doing: 'SELECT … (logging to the slow log)' }),
    n('file:slow', 'file', '/var/lib/mysql/slow.log', 'fd 21'),
    n('session:131', 'session', 'session 131', 'dbcanvas_monitor@10.112.4.2', { lwp: 7570, doing: 'openat("./#innodb_temp/temp_21.ibt")' }),
    n('session:132', 'session', 'session 132', 'dbcanvas_monitor', { lwp: 7571, doing: 'SELECT … (needs a temporary table)' }),
    n('session:133', 'session', 'session 133', 'app', { doing: 'SELECT … (needs a temporary table)' }),
    n('session:134', 'session', 'session 134', 'app', { doing: 'SELECT … (needs a temporary table)' }),
    n('file:temp', 'file', './#innodb_temp/temp_21.ibt', 'creating a 21st temporary tablespace'),
    n('session:97', 'session', 'session 97', 'root@localhost · idle in transaction', { lwp: 7501, doing: 'SELECT * FROM qr_lab.t LIMIT 1 (finished)' }),
    n('session:123', 'session', 'session 123', 'root@localhost', { lwp: 7560, doing: 'ALTER TABLE qr_lab.t ADD COLUMN x INT' }),
    n('session:124', 'session', 'session 124', 'app@10.112.4.7', { doing: 'SELECT COUNT(*) FROM qr_lab.t' }),
    n('session:125', 'session', 'session 125', 'app@10.112.4.7', { doing: 'SELECT COUNT(*) FROM qr_lab.t' }),
  ],
  edges: [
    e('thread:7449', 'file:redo', 'disk', '#innodb_redo/#ib_redo182 · fd 11', 791, 'any.syscalls'),
    e('thread:7450', 'thread:7449', 'latch', 'redo written up to LSN 596,396,686', 791, 'mysql.innodb.semaphores'),
    e('session:113', 'thread:7449', 'group commit', 'leader of the flush stage, holds binlog LOCK_log, waits for redo', 790, 'mysql.binlog'),
    e('session:114', 'session:113', 'mutex', 'binlog LOCK_log, owner session 113', 790, 'any.mutexes'),
    e('session:116', 'session:113', 'mutex', 'binlog LOCK_log, owner session 113', 790, 'any.mutexes'),
    e('session:121', 'obj:rec', 'row lock', 'record in PRIMARY of qr_lab.w, held by session 116', 789, 'mysql.rowlocks'),
    e('session:116', 'obj:rec', 'holds', 'X, REC_NOT_GAP', null, 'mysql.rowlocks'),
    e('session:122', 'file:slow', 'disk', '/var/lib/mysql/slow.log · fd 21 · holds the slow log\'s LOCK_log', 788, 'any.syscalls'),
    e('session:135', 'session:122', 'mutex', 'slow log LOCK_log, owner session 122', 786, 'any.mutexes'),
    e('session:136', 'session:122', 'mutex', 'slow log LOCK_log, owner session 122', 786, 'any.mutexes'),
    e('session:131', 'file:temp', 'disk', 'creating a 21st temporary tablespace · holds TEMP_POOL_MANAGER', 65, 'any.syscalls'),
    e('session:132', 'session:131', 'latch', 'TEMP_POOL_MANAGER, srv0tmp.h:293 · locked by session 131', 64, 'mysql.innodb.semaphores'),
    e('session:133', 'session:131', 'latch', 'TEMP_POOL_MANAGER, srv0tmp.h:293 · locked by session 131', 63, 'mysql.innodb.semaphores'),
    e('session:134', 'session:131', 'latch', 'TEMP_POOL_MANAGER, srv0tmp.h:293 · locked by session 131', 61, 'mysql.innodb.semaphores'),
    e('session:123', 'session:97', 'metadata lock', 'EXCLUSIVE on qr_lab.t; session 97 holds SHARED_READ', 600, 'mysql.mdl'),
    e('session:124', 'session:123', 'metadata lock', 'SHARED_READ on qr_lab.t, queued behind the EXCLUSIVE request', 598, 'mysql.mdl'),
    e('session:125', 'session:123', 'metadata lock', 'SHARED_READ on qr_lab.t, queued behind the EXCLUSIVE request', 598, 'mysql.mdl'),
  ],
  roots: [{ id: 'thread:7449', behind: 5 }, { id: 'session:131', behind: 3 }, { id: 'session:97', behind: 3 }, { id: 'session:122', behind: 2 }],
  filters: { kinds: ['disk', 'latch', 'group commit', 'mutex', 'row lock', 'metadata lock'] },
  total: 58,
  idle: 'Not waiting: thread 52 (error monitor, in abort()). Idle: 30 connections waiting for a command, the signal thread, timers.',
}

// ---------------------------------------------------------------- the verdict (Main, Cluster)

export const FIX_VERDICT = {
  'fx:7412': {
    class: 'hang-abort',
    previous: 'assertion',
    paragraph: [
      { text: 'The server was hung on its disk, and it aborted only by accident.' },
      { text: 'Thread 37, the log writer, had been in pwrite64 on #innodb_redo/#ib_redo182 for 791 s with 12 threads behind it,', evidence: 'any.syscalls' },
      { text: 'among them the group-commit leader holding the binlog lock.', evidence: 'mysql.binlog' },
      { text: 'A second writer was stuck in write on slow.log.', evidence: 'mysql.files' },
      { text: 'InnoDB’s semaphore monitor sees neither: on its own the server would have stayed hung.', evidence: 'mysql.innodb.semaphores' },
      { text: 'It aborted (srv0srv.cc, signal 6) because new connections used up the 20 temporary tablespaces;', evidence: 'any.process' },
      { text: 'session 131 blocked creating the 21st while holding the temp-pool latch, and three sessions waited on it past the 60 s threshold.', evidence: 'mysql.innodb.semaphores' },
    ],
    time: {
      now_lower: T('10:18:04'), now_upper: T('10:18:24'),
      sources: [
        { bound: 'lower', ts: T('10:18:04'), source: 'sleep deadlines and the error-log buffer (±0.5 s)', evidence: 'mysql.errorlog' },
        { bound: 'upper', ts: T('10:18:24'), source: 'core written: the abort waited for the frozen disk' },
      ],
      events: [
        { ts: T('09:12:04'), label: 'server started', evidence: 'any.process' },
        { ts: T('10:04:49'), label: 'disk frozen', evidence: 'any.syscalls' },
        { ts: T('10:05:49'), label: 'redo flush stalled 60 s', evidence: 'mysql.errorlog' },
        { ts: T('10:16:55'), label: '20th temporary tablespace taken', evidence: 'mysql.errorlog' },
        { ts: T('10:18:00'), label: 'fatal: wait > 60 s', evidence: 'mysql.errorlog' },
      ],
    },
    tiles: [
      { label: 'Threads', value: '58', sub: '0 running · 22 waiting · 36 idle', evidence: 'any.threads' },
      { label: 'Longest wait', value: '791 s', sub: 'log writer, pwrite64 on the redo log', tone: 'danger', evidence: 'any.syscalls' },
      { label: 'Sessions', value: '14', sub: '9 in commit · 4 on temp pool · 1 idle', evidence: 'mysql.sessions' },
      { label: 'Redo', value: 'flushed LSN still', sub: '596,396,686 for 791 s · 1 write pending', tone: 'warning', evidence: 'mysql.innodb.files' },
      { label: 'History list', value: '1,204', sub: 'oldest read view: session 121', evidence: 'mysql.rowlocks' },
      { label: 'Replication', value: '1 replica', sub: 'sent to binlog.000004:8,812,334', evidence: 'mysql.binlog' },
    ],
    beside: [
      { label: 'Error log', text: 'last 2,000 lines; agrees with the buffer in the core' },
      { label: 'Option files', text: 'my.cnf and 2 includes' },
      { label: 'Journal', text: 'systemd-coredump kept 2.1 GB, not truncated; no OOM kill' },
      { label: '/proc', text: 'none: the process was gone when the core was collected' },
    ],
  },
  'fx:2291': {
    class: 'cluster',
    paragraph: [
      { text: 'This node stopped hearing from pxc-01 and pxc-03 41 s before the core, declared them inactive, and fell to a non-Primary view of 1 of 3.', evidence: 'galera.gcomm' },
      { text: 'It had applied everything it received: position …c41a:48,211, nothing in the receive queue.', evidence: 'galera.monitors' },
      { text: 'Nine sessions wait for a Primary view; none can commit.', evidence: 'mysql.sessions' },
      { text: 'The node is healthy; it is alone. Look at the network between it and the other two, not at this server.' },
    ],
    time: { now_lower: T('09:57:59'), now_upper: T('09:58:00'), sources: [{ bound: 'point', ts: T('09:57:59'), source: 'the provider\'s cached clock' }],
      events: [{ ts: T('09:57:19'), label: 'peers last heard', evidence: 'galera.gcomm' }, { ts: T('09:57:34'), label: 'non-Primary view 14', evidence: 'galera.view' }] },
    tiles: [
      { label: 'View', value: 'non-Primary', sub: 'id 14 · 1 of 3', tone: 'danger', evidence: 'galera.view' },
      { label: 'Position', value: '48,211', sub: 'grastate.dat says -1', evidence: 'galera.state' },
      { label: 'Sessions', value: '11', sub: '6 in commit · 3 waiting to be ready · 2 idle', evidence: 'mysql.sessions' },
    ],
  },
}

// ---------------------------------------------------------------- comparing (GET …/compare)

export const FIX_COMPARE = {
  a: { id: 'fx:2291', name: 'core.mysqld.2291', node: 'pxc-02', source: 'lab-pxc-02', engine: 'mysql', version: '8.0.42', pid: 2291, at: T('09:58:00') },
  b: { id: 'fx:7412', name: 'core.mysqld.7412', node: 'pxc-02', source: 'lab-pxc-02', engine: 'mysql', version: '8.0.42', pid: 2291, at: T('09:58:41') },
  sameBuild: true, sameServer: true, sameProcess: true, between_s: 41,
  summary: [
    { text: 'The later core, core.mysqld.7412, was taken 41 s after core.mysqld.2291 (from their time bounds).', tone: 'info' },
    { text: 'The same root persists: conn 9, with 3 behind it then and 5 now, 41 s later: strong evidence of a hang.', evidence: 'mysql.sessions', tone: 'bad' },
    { text: '3 sessions or threads are still in the same wait 41 s later; the longest: conn 12 still waits on MDL_EXCLUSIVE on shop.orders (on conn 9) 41 s later: 12 s, then 53 s', evidence: 'mysql.sessions', tone: 'warn' },
    { text: 'Nothing moved between the two in mysql.innodb: Current LSN (from log_sys->sn) unchanged at 51200000.', evidence: 'mysql.innodb', tone: 'bad' },
    { text: '1 counter moved: History list length grew from 1200 to 1900 (+700, 17.07/s).', evidence: 'mysql.innodb' },
  ],
  roots: {
    persisting: [{ id: 'session:9', label: 'conn 9', a: { behind: 3 }, b: { behind: 5 }, significant: true, evidence: 'mysql.sessions', text: 'conn 9: 3 behind it, then 5' }],
    new: [], resolved: [{ id: 'thread:7449', label: 'thread 7449', a: { behind: 2 }, significant: false, text: 'thread 7449: 2 behind it in the earlier core, none in the later' }],
  },
  readers: [
    { id: 'mysql.innodb', changes: [
      { kind: 'stuck', what: 'position', subject: 'Redo log › Current LSN (from log_sys->sn)', section: 'Redo log', label: 'Current LSN (from log_sys->sn)', a: 51200000, b: 51200000, text: 'Current LSN (from log_sys->sn) unchanged at 51200000' },
      { kind: 'moved', what: 'counter', subject: 'Transactions, purge, concurrency › History list length', section: 'Transactions, purge, concurrency', label: 'History list length', a: 1200, b: 1900, delta: 700, per_s: 17.07, text: 'History list length grew from 1200 to 1900 (+700, 17.07/s)' },
    ] },
    { id: 'mysql.sessions', changes: [
      { kind: 'still_waiting', what: 'wait', subject: 'session:12', label: 'conn 12', since_a_s: 12, since_b_s: 53, delta: 41, text: 'conn 12 still waits on MDL_EXCLUSIVE on shop.orders (on conn 9) 41 s later: 12 s, then 53 s' },
      { kind: 'appeared', what: 'session', subject: 'session:15', label: 'conn 15', text: 'conn 15 appeared (SELECT * FROM shop.orders)' },
      { kind: 'gone', what: 'session', subject: 'session:20', label: 'conn 20', text: 'conn 20 is gone (INSERT INTO shop.log)' },
    ] },
  ],
  onlyA: [], onlyB: ['mysql.binlog'],
}

const fxMember = (name, at, lc, peers) => ({
  core: { id: `fx:${name}`, name: 'core.mysqld.2291', source: `lab-${name}`, at: T(at) }, name, uuid: '2ede90ae-fb91-11f1-8dbd-672fd645a6bf',
  seqno: -1, safe_to_bootstrap: 0, file_seqno: '-1', last_committed: lc, last_applied: lc, position: lc, position_from: 'last committed',
  view_status: 'non-Primary', view_conf_id: -1, view_size: 1, peers, taken: T(at), taken_from: "the readers' time bounds",
})
const fxPeer = (peer, self, heard) => ({ peer, self, link: self ? 'this node' : 'no link', last_heard: heard, flags: self ? '' : 'partitioned' })
export const FIX_MEMBERS = {
  members: [
    fxMember('pxc-01', '09:58:00', 48211, [fxPeer('pxc-01', true, ''), fxPeer('pxc-02', false, '41.2 s ago'), fxPeer('pxc-03', false, '40.8 s ago')]),
    fxMember('pxc-02', '09:58:02', 48215, [fxPeer('pxc-01', false, '39.9 s ago'), fxPeer('pxc-02', true, ''), fxPeer('pxc-03', false, '40.1 s ago')]),
    fxMember('pxc-03', '09:58:04', 48209, [fxPeer('pxc-01', false, '40.0 s ago'), fxPeer('pxc-02', false, '40.4 s ago'), fxPeer('pxc-03', true, '')]),
  ],
  peers: ['pxc-01', 'pxc-02', 'pxc-03'],
  answer: { text: 'Bootstrap from pxc-02: highest seqno 48215 (from its last committed).', node: 'pxc-02', core: 'fx:pxc-02', seqno: 48215 },
  warnings: ['pxc-02 has safe_to_bootstrap=0: set it to 1 in its grastate.dat before bootstrapping from it.'],
  spread_s: 4,
}

// ---------------------------------------------------------------- Sessions and Locks, per engine

// Envelopes in the readers' own shapes (core_readers/*: the section titles and column keys they
// write), one set per fixture core. FIXTURE_API serves a core's own set before FIX_ENVELOPES.
const tb = (title, cols, rows) => ({ title, kind: 'table', columns: cols.map(([key, label]) => ({ key, label: label || key })), rows })

// MySQL, as mysql.sessions, mysql.mdl and mysql.rowlocks write it (8.4.13 lab): the same story as
// the mockup's, for the render checks of the real shapes.
export const FIX_MYSQL_READERS = {
  'mysql.sessions': { reader: 'mysql.sessions', v: 1, ok: true, took_ms: 2100, sections: [
    tb('Sessions', [['id', 'Id'], ['account', 'Account'], ['peer', 'Peer'], ['conn', 'Connection'], ['tls', 'TLS'], ['fd', 'fd'], ['net', 'Net'], ['db', 'Db'], ['command', 'Command'], ['state', 'State'], ['since', 'Since'], ['time_s', 'Time (s)'], ['query', 'Query'], ['in_trx', 'In trx'], ['autocommit', 'Autocommit'], ['lwp', 'LWP'], ['settings', 'Settings not global']], [
      { id: 97, account: 'root@localhost', peer: 'unix socket', conn: 'socket', tls: false, fd: 58, net: 'reading', db: 'qr_lab', command: 'Sleep', state: '', since: T('10:00:39'), time_s: null, query: 'SELECT * FROM qr_lab.t LIMIT 1', in_trx: true, autocommit: true, lwp: 7501 },
      { id: 113, account: 'app@10.112.4.7', peer: '10.112.4.7:51822', conn: 'TCP/IP', tls: true, fd: 61, net: 'reading', db: 'qr_lab', command: 'Query', state: 'waiting for handler commit', since: T('10:04:49'), time_s: 947, query: "INSERT INTO qr_lab.w (t, pad) VALUES (812, '…')", in_trx: true, autocommit: true, lwp: 7533, settings: 'transaction_isolation=READ-COMMITTED' },
      { id: 116, account: 'app@10.112.4.7', peer: '10.112.4.7:51830', conn: 'TCP/IP', tls: true, fd: 63, net: 'reading', db: 'qr_lab', command: 'Query', state: 'waiting for handler commit', since: T('10:04:50'), time_s: 946, query: 'UPDATE qr_lab.w SET t = t + 1 WHERE id = 412', in_trx: true, autocommit: true, lwp: 7536 },
      { id: 121, account: 'app@10.112.4.7', peer: '10.112.4.7:51840', conn: 'TCP/IP', tls: true, fd: 66, net: 'reading', db: 'qr_lab', command: 'Query', state: 'updating', since: T('10:04:50'), time_s: 946, query: 'UPDATE qr_lab.w SET t = t + 1 WHERE id = 412', in_trx: true, autocommit: true, lwp: 7541 },
      { id: 123, account: 'root@localhost', peer: 'unix socket', conn: 'socket', tls: false, fd: 70, net: 'reading', db: 'qr_lab', command: 'Query', state: 'Waiting for table metadata lock', since: T('10:10:43'), time_s: 600, query: 'ALTER TABLE qr_lab.t ADD COLUMN x INT', in_trx: false, autocommit: true, lwp: 7560, settings: 'lock_wait_timeout=1800' },
      { id: 124, account: 'app@10.112.4.7', peer: '10.112.4.7:51851', conn: 'TCP/IP', tls: true, fd: 71, net: 'reading', db: 'qr_lab', command: 'Query', state: 'Waiting for table metadata lock', since: T('10:10:45'), time_s: 598, query: 'SELECT COUNT(*) FROM qr_lab.t', in_trx: false, autocommit: true, lwp: 7561 },
    ]),
    tb('User variables', [['session'], ['name'], ['type'], ['value']], [{ session: 'conn 97', name: '@run', type: 'STRING_RESULT', value: 'nightly' }]),
    tb('Prepared statements', [['session'], ['id'], ['name'], ['params'], ['sql']], [{ session: 'conn 113', id: 1, name: '', params: 2, sql: 'INSERT INTO qr_lab.w (t, pad) VALUES (?, ?)' }]),
    tb('Temporary tables', [['session'], ['table'], ['path']], []),
    tb('Open tables', [['session'], ['table'], ['alias'], ['lock']], [{ session: 'conn 97', table: 'qr_lab.t', alias: 't', lock: 'READ' }]),
    tb('Statement history (performance_schema, oldest first)', [['session'], ['n'], ['event_id'], ['start'], ['ms'], ['examined'], ['sent'], ['errno'], ['class'], ['sql']], [
      { session: 'conn 97', n: 1, event_id: 12, start: T('10:00:31'), ms: 0.1, examined: 0, sent: 0, errno: 0, class: 'sql/begin', sql: 'START TRANSACTION' },
      { session: 'conn 97', n: 2, event_id: 13, start: T('10:00:39'), ms: 0.4, examined: 1, sent: 1, errno: 0, class: 'sql/select', sql: 'SELECT * FROM qr_lab.t LIMIT 1' },
    ]),
  ], fields: { history_start: { state: 'inferred', why: 'performance_schema timers taken as CLOCK_REALTIME ns' } } },
  'mysql.mdl': { reader: 'mysql.mdl', v: 1, ok: true, took_ms: 1300, sections: [
    tb('Metadata lock waits', [['session'], ['account'], ['wants'], ['object'], ['queue'], ['blocked_by'], ['since'], ['state'], ['query']], [
      { session: 'conn 123', account: 'root@localhost', wants: 'EXCLUSIVE', object: 'TABLE qr_lab.t', queue: 1, blocked_by: 'conn 97 (holds SHARED_READ)', since: T('10:10:43'), state: 'Waiting for table metadata lock', query: 'ALTER TABLE qr_lab.t ADD COLUMN x INT' },
      { session: 'conn 124', account: 'app@10.112.4.7', wants: 'SHARED_READ', object: 'TABLE qr_lab.t', queue: 2, blocked_by: 'conn 123 (pending EXCLUSIVE)', since: T('10:10:45'), state: 'Waiting for table metadata lock', query: 'SELECT COUNT(*) FROM qr_lab.t' },
    ]),
    tb('Locks with waiters, in queue order', [['object'], ['pos'], ['session'], ['type'], ['duration'], ['fast_path']], [
      { object: 'TABLE qr_lab.t', pos: 'granted', session: 'conn 97', type: 'SHARED_READ', duration: 'TRANSACTION', fast_path: 'yes' },
      { object: 'TABLE qr_lab.t', pos: 'granted', session: 'conn 123', type: 'SHARED_UPGRADABLE', duration: 'TRANSACTION', fast_path: '' },
      { object: 'TABLE qr_lab.t', pos: 'waiting #1', session: 'conn 123', type: 'EXCLUSIVE', duration: '', fast_path: '' },
      { object: 'TABLE qr_lab.t', pos: 'waiting #2', session: 'conn 124', type: 'SHARED_READ', duration: '', fast_path: '' },
    ]),
    tb('Roots (block others, wait for no metadata lock)', [['session'], ['behind'], ['state'], ['since'], ['query']], [{ session: 'conn 97', behind: 2, state: '', since: T('10:00:39'), query: 'SELECT * FROM qr_lab.t LIMIT 1' }]),
    tb('Tickets held', [['session'], ['type'], ['ns'], ['object'], ['duration'], ['fast_path']], [
      { session: 'conn 97', type: 'SHARED_READ', ns: 'TABLE', object: 'qr_lab.t', duration: 'TRANSACTION', fast_path: 'yes' },
      { session: 'conn 97', type: 'SHARED', ns: 'USER_LEVEL_LOCK', object: 'nightly-job', duration: 'EXPLICIT', fast_path: '' },
      { session: 'conn 113', type: 'SHARED_WRITE', ns: 'TABLE', object: 'qr_lab.w', duration: 'TRANSACTION', fast_path: 'yes' },
      { session: 'conn 113', type: 'INTENTION_EXCLUSIVE', ns: 'GLOBAL', object: '', duration: 'STATEMENT', fast_path: '' },
      { session: 'conn 121', type: 'SHARED_WRITE', ns: 'TABLE', object: 'qr_lab.w', duration: 'TRANSACTION', fast_path: 'yes' },
      { session: 'conn 123', type: 'SHARED_UPGRADABLE', ns: 'TABLE', object: 'qr_lab.t', duration: 'TRANSACTION', fast_path: '' },
      { session: 'conn 123', type: 'INTENTION_EXCLUSIVE', ns: 'SCHEMA', object: 'qr_lab', duration: 'TRANSACTION', fast_path: '' },
    ]),
  ], fields: { wait_since: { state: 'inferred', why: 'an MDL wait keeps no start time: since_s is the waiter\'s statement start' } } },
  'mysql.rowlocks': { reader: 'mysql.rowlocks', v: 1, ok: true, took_ms: 3800, sections: [
    tb('Row lock waits', [['waiter'], ['wants'], ['kind'], ['table'], ['index'], ['record'], ['since'], ['blocking_trx'], ['all_blockers'], ['query']], [
      { waiter: 'trx 48217 (conn 121)', wants: 'X,REC_NOT_GAP', kind: 'RECORD', table: '`qr_lab`.`w`', index: 'PRIMARY', record: 'space 12 page 5 heap 87', since: T('10:04:50'), blocking_trx: 'trx 48211 (conn 116)', all_blockers: 'trx 48211 (conn 116)', query: 'UPDATE qr_lab.w SET t = t + 1 WHERE id = 412' },
    ]),
    tb('Record lock queues (records with a waiter)', [['record'], ['pos'], ['trx'], ['mode'], ['status']], [
      { record: '`qr_lab`.`w`.PRIMARY space 12 page 5 heap 87', pos: 1, trx: 'trx 48211 (conn 116)', mode: 'X,REC_NOT_GAP', status: 'GRANTED' },
      { record: '`qr_lab`.`w`.PRIMARY space 12 page 5 heap 87', pos: 2, trx: 'trx 48217 (conn 121)', mode: 'X,REC_NOT_GAP', status: 'WAITING' },
    ]),
    tb('Record locks held (every locked record)', [['record'], ['trx'], ['mode'], ['status'], ['note']], [
      { record: '`qr_lab`.`w`.PRIMARY space 12 page 5 heap 87', trx: 'trx 48211 (conn 116)', mode: 'X,REC_NOT_GAP', status: 'GRANTED', note: '' },
      { record: '`qr_lab`.`w`.PRIMARY space 12 page 5 heap 87', trx: 'trx 48217 (conn 121)', mode: 'X,REC_NOT_GAP', status: 'WAITING', note: '' },
      { record: '`qr_lab`.`w`.PRIMARY space 12 page 5 heap 88', trx: 'trx 48211 (conn 116)', mode: 'X,REC_NOT_GAP', status: 'GRANTED', note: '' },
    ]),
    tb('Transactions', [['trx'], ['session'], ['state'], ['started'], ['iso'], ['rows_modified'], ['rec_locks'], ['tables'], ['xid'], ['undo'], ['op'], ['query']], [
      { trx: '47102', session: 'conn 97', state: 'ACTIVE', started: T('10:00:31'), iso: 'REPEATABLE READ', rows_modified: 0, rec_locks: 0, records: 0, tables: '', xid: '', undo: '', op: '', query: '' },
      { trx: '48211', session: 'conn 116', state: 'ACTIVE', started: T('10:04:50'), iso: 'READ COMMITTED', rows_modified: 2, rec_locks: 1, records: 2, tables: '`qr_lab`.`w`(IX)', xid: '', undo: '', op: '', query: 'UPDATE qr_lab.w SET t = t + 1 WHERE id = 412' },
      { trx: '48217', session: 'conn 121', state: 'ACTIVE LOCK WAIT', started: T('10:04:50'), iso: 'READ COMMITTED', rows_modified: 0, rec_locks: 1, records: 1, tables: '`qr_lab`.`w`(IX)', xid: '', undo: '', op: 'starting index read', query: 'UPDATE qr_lab.w SET t = t + 1 WHERE id = 412' },
    ]),
    tb('Read views (oldest last)', [['view'], ['owner'], ['up_limit_id'], ['low_limit_id'], ['low_limit_no'], ['active_ids']], [
      { view: '0x7f3a10', owner: 'trx 47102 (conn 97)', up_limit_id: 47102, low_limit_id: 47105, low_limit_no: 47105, active_ids: '47102, 47103' },
    ]),
    { title: 'InnoDB transactions', kind: 'kv', items: [kv('History list length', 1204), kv('Transactions', 3), kv('Locked records', '2'), kv('Transactions waiting for a lock', 1)] },
  ], facts: { record_locks: { records: 2, listed: 2, not_listed: 0, cap: 2000 } }, fields: { record_locks: { state: 'read' }, lock_data: { state: 'absent', why: 'the locked rows\' key values live in buffer pool pages, which a core taken with innodb_buffer_pool_in_core_file=OFF does not hold' } } },
}

export const FIX_CORE_ENVELOPES = {
  // PostgreSQL 17: one backend idle in transaction holds a row and the table; an ALTER queues
  // behind it, two SELECTs behind the ALTER, an UPDATE on the row it changed.
  'fx:118': {
    'postgres.activity': { reader: 'postgres.activity', v: 1, ok: true, took_ms: 400, sections: [
      tb('Instance: sessions (pg_stat_activity)', [['pid', 'PID'], ['backend_type', 'Type'], ['datid', 'DB oid'], ['usesysid', 'User oid'], ['client', 'Client'], ['application_name', 'Application'], ['state', 'State'], ['wait_event_type', 'Wait type'], ['wait_event', 'Wait event'], ['backend_xid', 'xid'], ['backend_xmin', 'xmin'], ['xact_start', 'Transaction start'], ['query_start', 'Query start'], ['state_change', 'State change'], ['state_for_s', 'In state (s)'], ['query', 'Query']], [
        { pid: 20381, cored: false, backend_type: 'client backend', datid: 5, usesysid: 10, client: '10.112.4.7:40122', application_name: 'holder', state: 'idle in transaction', wait_event_type: 'Client', wait_event: 'ClientRead', backend_xid: 7781, backend_xmin: null, xact_start: T('09:35:41'), query_start: T('09:35:48'), state_change: T('09:35:48'), state_for_s: 312, query: "UPDATE orders SET status = 'held' WHERE id = 12;" },
        { pid: 20451, cored: false, backend_type: 'client backend', datid: 5, usesysid: 10, client: '[local]', application_name: 'psql', state: 'active', wait_event_type: 'Lock', wait_event: 'relation', backend_xid: 7790, backend_xmin: 7781, xact_start: T('09:38:10'), query_start: T('09:38:10'), state_change: T('09:38:10'), state_for_s: 170, query: 'ALTER TABLE orders ADD COLUMN note text;' },
        { pid: 20460, cored: false, backend_type: 'client backend', datid: 5, usesysid: 16384, client: '10.112.4.9:51002', application_name: 'report', state: 'active', wait_event_type: 'Lock', wait_event: 'relation', backend_xid: null, backend_xmin: 7781, xact_start: T('09:38:12'), query_start: T('09:38:12'), state_change: T('09:38:12'), state_for_s: 168, query: 'SELECT count(*) FROM orders;' },
        { pid: 20470, cored: false, backend_type: 'client backend', datid: 5, usesysid: 16384, client: '10.112.4.7:40188', application_name: 'app', state: 'active', wait_event_type: 'Lock', wait_event: 'transactionid', backend_xid: 7795, backend_xmin: 7781, xact_start: T('09:37:02'), query_start: T('09:37:02'), state_change: T('09:37:02'), state_for_s: 238, query: "UPDATE orders SET status = 'paid' WHERE id = 12;" },
        { pid: 20112, cored: true, backend_type: 'client backend', datid: 5, usesysid: 10, client: '[local]', application_name: 'psql', state: 'active', wait_event_type: '', wait_event: '', backend_xid: null, backend_xmin: 7795, xact_start: T('09:40:58'), query_start: T('09:40:58'), state_change: T('09:40:58'), state_for_s: 2, query: 'SELECT pg_sleep(60);' },
      ]),
    ] },
    'postgres.locks': { reader: 'postgres.locks', v: 1, ok: true, took_ms: 500, sections: [
      tb('Instance: locks (pg_locks)', [['pid', 'PID'], ['lock', 'Lock'], ['mode', 'Mode'], ['granted', 'Granted'], ['fastpath', 'Fast path'], ['queue', 'Queue position'], ['waitstart', 'Wait start']], [
        { pid: 20381, lock: 'relation db=5 rel=16390', mode: 'RowExclusiveLock', granted: true, fastpath: false, waitstart: '', queue: null },
        { pid: 20470, lock: 'relation db=5 rel=16390', mode: 'RowExclusiveLock', granted: true, fastpath: false, waitstart: '', queue: null },
        { pid: 20451, lock: 'relation db=5 rel=16390', mode: 'AccessExclusiveLock', granted: false, fastpath: false, waitstart: T('09:38:10'), queue: 1 },
        { pid: 20460, lock: 'relation db=5 rel=16390', mode: 'AccessShareLock', granted: false, fastpath: false, waitstart: T('09:38:12'), queue: 2 },
        { pid: 20381, lock: 'transactionid xid=7781', mode: 'ExclusiveLock', granted: true, fastpath: false, waitstart: '', queue: null },
        { pid: 20470, lock: 'transactionid xid=7781', mode: 'ShareLock', granted: false, fastpath: false, waitstart: T('09:37:02'), queue: 1 },
        { pid: 20470, lock: 'tuple db=5 rel=16390 tuple=(0,12)', mode: 'ExclusiveLock', granted: true, fastpath: false, waitstart: '', queue: null },
        { pid: 20112, lock: 'relation db=5 rel=1259', mode: 'AccessShareLock', granted: true, fastpath: true, waitstart: '', queue: null },
      ]),
      tb('Instance: who blocks whom (pg_blocking_pids)', [['waiter'], ['wants'], ['lock'], ['blocked_by'], ['why'], ['since'], ['for_s']], [
        { waiter: 20451, wants: 'AccessExclusiveLock', lock: 'relation db=5 rel=16390', blocked_by: 20381, why: 'holds RowExclusiveLock', since: T('09:38:10'), for_s: 170 },
        { waiter: 20460, wants: 'AccessShareLock', lock: 'relation db=5 rel=16390', blocked_by: 20451, why: 'waits ahead for AccessExclusiveLock', since: T('09:38:12'), for_s: 168 },
        { waiter: 20470, wants: 'ShareLock', lock: 'transactionid xid=7781', blocked_by: 20381, why: 'holds ExclusiveLock', since: T('09:37:02'), for_s: 238 },
      ]),
    ] },
  },
  // MongoDB 8.0: a compact holds the collection exclusively; an insert and a find queue.
  'fx:mongod': {
    'mongodb.ops': { reader: 'mongodb.ops', v: 1, ok: true, took_ms: 700, sections: [
      tb('Operations (currentOp, 3 of 9 clients)', [['opid', 'Opid'], ['desc', 'Conn'], ['client', 'Client'], ['appName', 'App'], ['ns', 'Namespace'], ['secs_running', 'Secs running'], ['write_concern_wait_s', 'Write-concern wait s'], ['waiting_for_lock', 'Waiting for lock'], ['planSummary', 'Plan'], ['numYields', 'Yields'], ['lsid', 'lsid'], ['txnNumber', 'txn'], ['killed', 'Kill code'], ['command', 'Command']], [
        { opid: 101, desc: 'conn5', client: '10.112.4.2:50110', appName: 'mongosh 2.3.1', driver: 'nodejs|mongosh 6.10', ns: 'lab.orders', secs_running: 214.2, write_concern_wait_s: null, waiting_for_lock: '', planSummary: '', numYields: 0, lsid: '6f1c2e0a-9b11-4c55-8f0e-3a1b2c3d4e5f', txnNumber: null, killed: 0, command: '{"compact": "orders"}' },
        { opid: 102, desc: 'conn7', client: '10.112.4.7:41220', appName: 'orders-api', driver: 'mongo-go-driver v1.17', ns: 'lab.orders', secs_running: 188.5, write_concern_wait_s: null, waiting_for_lock: 'COLLECTION:3218', planSummary: '', numYields: 0, lsid: '1d2e3f40-aaaa-4bbb-8ccc-0123456789ab', txnNumber: 41, killed: 0, command: '{"insert": "orders", "ordered": true, "$db": "lab"}' },
        { opid: 103, desc: 'conn9', client: '10.112.4.9:41300', appName: 'report', driver: 'pymongo 4.10', ns: 'lab.orders', secs_running: 150.0, write_concern_wait_s: null, waiting_for_lock: 'COLLECTION:3218', planSummary: 'COLLSCAN', numYields: 0, lsid: '', txnNumber: null, killed: 0, command: '{"find": "orders", "filter": {"status": "open"}}' },
      ]),
      tb('Idle connections (6)', [['desc', 'Conn'], ['remote', 'Client'], ['appName', 'App'], ['driver', 'Driver'], ['error', 'Not read']], []),
    ], fields: { secs_running: { state: 'inferred', why: 'CurOp start ticks against the newest op start in the core' } } },
    'mongodb.locks': { reader: 'mongodb.locks', v: 1, ok: true, took_ms: 300, sections: [
      tb('Lock manager: requests by resource (lockInfo)', [['resource', 'Resource'], ['state', 'State'], ['mode', 'Mode'], ['position', 'Queue position'], ['holder', 'Locker']], [
        { resource: 'COLLECTION:3218 [lab.orders]', state: 'granted', mode: 'X', position: null, holder: 'opid 101 conn5 ns=lab.orders' },
        { resource: 'COLLECTION:3218 [lab.orders]', state: 'WAITING', mode: 'IX', position: 0, holder: 'opid 102 conn7 ns=lab.orders' },
        { resource: 'COLLECTION:3218 [lab.orders]', state: 'WAITING', mode: 'IS', position: 1, holder: 'opid 103 conn9 ns=lab.orders' },
        { resource: 'DATABASE:771 [lab]', state: 'granted', mode: 'IX', position: null, holder: 'opid 101 conn5 ns=lab.orders' },
        { resource: 'DATABASE:771 [lab]', state: 'granted', mode: 'IX', position: null, holder: 'opid 102 conn7 ns=lab.orders' },
        { resource: 'DATABASE:771 [lab]', state: 'granted', mode: 'IS', position: null, holder: 'opid 103 conn9 ns=lab.orders' },
      ]),
      tb('Lock manager: waits-for', [['waiter'], ['wants'], ['resource'], ['blocked_by'], ['as']], [
        { waiter: 'opid 102 conn7 ns=lab.orders', wants: 'IX', resource: 'COLLECTION:3218 lab.orders', blocked_by: 'opid 101 conn5 ns=lab.orders', as: 'X' },
        { waiter: 'opid 103 conn9 ns=lab.orders', wants: 'IS', resource: 'COLLECTION:3218 lab.orders', blocked_by: 'opid 101 conn5 ns=lab.orders', as: 'X' },
      ]),
    ] },
  },
  // Valkey 8.1: a Lua script runs on the main thread; a client's command waits in its buffer, a
  // worker is blocked on BLPOP.
  'fx:valkey': {
    'valkey.clients': { reader: 'valkey.clients', v: 1, ok: true, took_ms: 200, sections: [
      tb('Clients (CLIENT LIST, 4)', [['id', 'Id'], ['addr', 'Addr'], ['laddr', 'Local'], ['fd', 'fd'], ['name', 'Name'], ['age', 'Age s'], ['idle', 'Idle s'], ['flags', 'Flags'], ['db', 'DB'], ['multi', 'Multi'], ['qbuf', 'Qbuf'], ['obl', 'Obl'], ['oll', 'Oll'], ['omem', 'Omem~'], ['cmd', 'Last cmd'], ['user', 'User'], ['resp', 'RESP'], ['lib_name', 'Lib'], ['lib_ver', 'Lib ver'], ['tot_cmds', 'Commands'], ['executing', 'Executing']], [
        { id: 64, addr: '10.112.4.2:52011', laddr: '10.112.4.20:6379', fd: 12, name: 'busyscript', age: 31, idle: 28, flags: 'N', db: 0, multi: -1, qbuf: 0, obl: 0, oll: 0, omem: 0, cmd: 'eval', user: 'default', resp: 2, lib_name: 'redis-py', lib_ver: '5.2.1', tot_cmds: 3, executing: true },
        { id: 31, addr: '10.112.4.7:40001', laddr: '10.112.4.20:6379', fd: 9, name: 'api', age: 3600, idle: 27, flags: 'N', db: 0, multi: -1, qbuf: 120, obl: 0, oll: 0, omem: 0, cmd: 'get', user: 'app', resp: 3, lib_name: 'go-redis', lib_ver: '9.7.0', tot_cmds: 88213, executing: false },
        { id: 40, addr: '10.112.4.8:40500', laddr: '10.112.4.20:6379', fd: 10, name: 'worker', age: 900, idle: 95, flags: 'b', db: 0, multi: -1, qbuf: 0, obl: 0, oll: 0, omem: 0, cmd: 'blpop', user: 'app', resp: 2, lib_name: '', lib_ver: '', tot_cmds: 412, executing: false },
        { id: 7, addr: '?(not cached)', laddr: '?(not cached)', fd: 8, name: '', age: 7200, idle: 2, flags: 'N', db: 0, multi: 2, qbuf: 0, obl: 0, oll: 0, omem: 0, cmd: 'set', user: 'app', resp: 2, lib_name: '', lib_ver: '', tot_cmds: 51, executing: false },
      ]),
      tb('Clients: what CLIENT LIST does not show', [['id'], ['name'], ['what'], ['detail']], [
        { id: 64, name: 'busyscript', what: 'in-flight command (eval)', detail: 'EVAL "local n=0 while true do n=n+1 end" 1 {bar}k1' },
        { id: 31, name: 'api', what: 'query buffer', detail: '120 bytes, parsed up to 0, head: *2\\r\\n$3\\r\\nGET\\r\\n$9\\r\\nsession:1' },
        { id: 40, name: 'worker', what: 'blocked', detail: 'list, keys [jobs], no timeout (forever)' },
        { id: 7, name: '', what: 'queued[0]', detail: 'SET a 1' },
        { id: 7, name: '', what: 'queued[1]', detail: 'INCR b' },
      ]),
    ] },
  },
}

export const FIX_CORE_WAITS = {
  'fx:118': {
    nodes: [
      n('backend:20381', 'backend', 'pid 20381 holder', 'idle in transaction · Client:ClientRead', { state: 'idle', doing: "UPDATE orders SET status = 'held' WHERE id = 12;" }),
      n('backend:20451', 'backend', 'pid 20451 psql', 'active · Lock:relation', { doing: 'ALTER TABLE orders ADD COLUMN note text;' }),
      n('backend:20460', 'backend', 'pid 20460 report', 'active · Lock:relation', { doing: 'SELECT count(*) FROM orders;' }),
      n('backend:20470', 'backend', 'pid 20470 app', 'active · Lock:transactionid', { doing: "UPDATE orders SET status = 'paid' WHERE id = 12;" }),
    ],
    edges: [
      e('backend:20451', 'backend:20381', 'lock', 'AccessExclusiveLock on relation db=5 rel=16390 (holds RowExclusiveLock)', 170, 'postgres.locks'),
      e('backend:20460', 'backend:20451', 'lock', 'AccessShareLock on relation db=5 rel=16390 (waits ahead for AccessExclusiveLock)', 168, 'postgres.locks'),
      e('backend:20470', 'backend:20381', 'lock', 'ShareLock on transactionid xid=7781 (holds ExclusiveLock)', 238, 'postgres.locks'),
    ],
    roots: [{ id: 'backend:20381', behind: 3 }],
  },
  'fx:mongod': {
    nodes: [
      n('op:101', 'op', 'opid 101 conn5 mongosh 2.3.1', '214.2 s', { doing: 'lab.orders {"compact": "orders"}' }),
      n('op:102', 'op', 'opid 102 conn7 orders-api', 'waits for lock COLLECTION:3218', { doing: 'lab.orders {"insert": "orders"}' }),
      n('op:103', 'op', 'opid 103 conn9 report', 'waits for lock COLLECTION:3218', { doing: 'lab.orders {"find": "orders"}' }),
    ],
    edges: [
      e('op:102', 'op:101', 'lock', 'IX on COLLECTION:3218 lab.orders, held or queued as X', null, 'mongodb.locks'),
      e('op:103', 'op:101', 'lock', 'IS on COLLECTION:3218 lab.orders, held or queued as X', null, 'mongodb.locks'),
    ],
    roots: [{ id: 'op:101', behind: 2 }],
  },
  'fx:valkey': {
    nodes: [
      n('client:64', 'session', 'client 64 busyscript', 'executing EVAL', { state: 'running', lwp: 1, doing: 'EVAL "local n=0 while true do n=n+1 end" 1 {bar}k1' }),
      n('client:31', 'client', 'client 31 api', 'command in its query buffer'),
    ],
    edges: [e('client:31', 'client:64', 'client', 'its GET waits until the script returns', 27, 'valkey.clients')],
    roots: [{ id: 'client:64', behind: 1 }],
  },
}

FIX_READERS['fx:118'] = { engine: 'postgres', readers: [
  ST('postgres.activity', 'done', 400, '5 backends'), ST('postgres.locks', 'done', 500, '8 locks, 3 waiting'), ST('postgres.wal', 'queued', null, ''),
] }
FIX_READERS['fx:mongod'] = { engine: 'mongodb', readers: [
  ST('mongodb.ops', 'done', 700, '3 operations'), { ...ST('mongodb.locks', 'done', 300, '6 requests, 2 waiting'), engine: 'mongodb', view: 'locks' }, ST('mongodb.wiredtiger', 'queued', null, ''),
] }
FIX_READERS['fx:valkey'] = { engine: 'valkey', readers: [
  ST('valkey.clients', 'done', 200, '4 clients'), ST('valkey.persistence', 'queued', null, ''),
] }

// ---------------------------------------------------------------- scripts

export const FIX_SCRIPT = `# Reads the replicator's own copy of the state: what grastate.dat
# would say if it were written now.
# gdb -q -batch -nx -ex 'set pagination off' -x galera_state.py /usr/sbin/mysqld core
import gdb
# @@LIB@@ (helpers inlined by the loader)
def repl():
    ctx = gdb.parse_and_eval('wsrep_provider_handle')
    return ctx['ctx'].cast(gdb.lookup_type('galera::ReplicatorSMM').pointer())
r = repl()
print('cluster_uuid      ', uuid_str(r['state_uuid_']))
print('seqno             ', int(r['commit_monitor_']['last_left_']))
`

// ---------------------------------------------------------------- the fake API

const clone = (x) => JSON.parse(JSON.stringify(x))
const later = (v) => new Promise((res) => setTimeout(() => res(clone(v)), 60))
const known = (core) => (FIX_READERS[core] ? core : 'fx:7412')

export const FIXTURE_API = {
  cores: () => later(FIX_CORES),
  take: (body) => {
    const node = FIX_CORES.nodes.find((x) => x.nodeId === body.nodeId)
    if (body.kind === 'abort' && node?.can?.abort?.ok === false) {
      const err = new Error(node.can?.abort?.why || 'refused: a container')
      err.status = 409
      return Promise.reject(err)
    }
    return later({ message: 'live core written to /var/crash/core.mysqld.4242.1797903322; the server kept running (stopped 1.20 s)' })
  },
  arm: (body) => {
    const node = FIX_CORES.nodes.find((x) => x.nodeId === body.nodeId)
    if (node?.nodeKind === 'container' && node?.can?.abort?.ok === false) {
      const err = new Error(node.can.abort.why.replace('for a fatal core', 'to wait for a crash core'))
      err.status = 409
      return Promise.reject(err)
    }
    return later({ message: `${body.nodeId} is armed: the watcher looks for a new core every 30 s and collects it` })
  },
  disarm: () => later({ disarmed: true, restored: ['the core size limit of pid 4242 is back to 0'] }),
  analyse: (core) => later({ core, state: 'preparing' }),
  registry: () => later(FIX_REGISTRY),
  script: () => later(FIX_SCRIPT),
  readers: (core) => later(FIX_READERS[known(core)]),
  run: (core, rid) => {
    const r = FIX_READERS[known(core)].readers.find((x) => x.id === rid)
    if (r) Object.assign(r, { state: 'done', took_ms: 500 })
    return later({ ok: true })
  },
  runSet: (core) => {
    for (const r of FIX_READERS[known(core)].readers) if (r.applies !== false && r.state !== 'done') Object.assign(r, { state: 'done', took_ms: 700, progress: undefined })
    return later({ ok: true })
  },
  envelope: (core, rid) => { const x = FIX_CORE_ENVELOPES[core]?.[rid] || FIX_ENVELOPES[rid]; return x ? later(x) : Promise.reject(Object.assign(new Error('no result stored'), { status: 404 })) },
  waits: (core) => (FIX_CORE_WAITS[core] ? later(FIX_CORE_WAITS[core]) : known(core) === 'fx:7412' ? later(FIX_WAITS) : later({ nodes: [], edges: [], roots: [] })),
  verdict: (core) => later(FIX_VERDICT[known(core)]),
  // Upload a core: nothing uploaded in the fixtures; an upload is refused with what to do.
  uploads: () => later({ uploads: [], limit: 32 * 2 ** 30, unpackedLimit: 128 * 2 ** 30 }),
  upload: () => Promise.reject(Object.assign(new Error('no such upload'), { status: 404 })),
  correctUpload: (id, build) => later({ id, state: 'done', fields: build, build, fit: { ok: true } }),
  removeUpload: (id) => later({ removed: id }),
  compareMembers: () => later(FIX_MEMBERS),
  memory: () => later({ settingGB: 0, envGB: 0, hostGB: 32, maxGB: 30, auto: { mysql: 12, mongodb: 8, other: 4 }, lowGB: 6, waiting: 0 }),
  clients: () => later([]),
  removeClient: () => later({ state: 'removed' }),
  rebuildClient: () => later({ state: 'building' }),
  compare: (core, other) => later({ ...FIX_COMPARE, a: { ...FIX_COMPARE.a, id: other }, b: { ...FIX_COMPARE.b, id: core } }),
  // Reveal (spec 12): a fixture value, as an admin would get it
  reveal: (core, rid, field) => later({ field, label: 'fixture', value: `fixture-secret-${field}`, showS: 30 }),
  toCase: (core, body) => later({ caseId: body?.caseId || 1, added: ['i1'], skipped: [] }),
}
