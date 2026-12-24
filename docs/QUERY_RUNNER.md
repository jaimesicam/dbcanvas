# Query Runner

The Query Runner sets up contention experiments on MySQL, Percona Server, PXC and PostgreSQL
nodes: who holds what, who waits, and in which order. You run the experiment and see, second by
second, what each session did, what it waited for and how it failed.

Use it for locking, metadata-lock, online-DDL, deadlock and hot-row experiments. For browsing
results use the Database Explorer; for throughput use Benchmark; for open-loop load and faults
on a whole cluster use Performance Sim.

Open it from **Data tools → Query Runner**, or from a node's menu.

## Cards are sessions

A run is made of **cards**. A card is a group of sessions (its **Threads**) on one server.
Each session holds its own connection for the card's life, so locks, `SET`, temporary tables and
transactions behave as they do in a client.

A card has three scripts:

| Script | Runs |
|---|---|
| **Setup** | Once per session after it connects, before the run's clock starts. Not timed. |
| **Body** | Every iteration. Statements run in order; the iteration is timed as a unit, and each statement on its own. |
| **Teardown** | Once per session at the end, also after a cut or a Stop. |

Other fields:

| Field | Meaning |
|---|---|
| Label | The name shown on the timeline ("holder", "ALTER", "probe"). |
| Server, Database | Where the sessions connect. |
| Threads | Sessions, 1 to 64. |
| Runs | Iterations across all sessions. 0 runs until a stop rule or the time limit. |
| Time limit | 1 to 3600 s, counted from the card's start. A card still waiting to start at its limit ends *not started*. |
| Transaction | None, or one per iteration with an isolation level, ending in COMMIT or ROLLBACK. A failed iteration is rolled back. |
| Pace | A target rate for the card (iterations per second), or a think time after each iteration. The loop is closed: a slow server lowers the rate, it does not queue work. |
| Keep results | Rows affected and the first 50 rows of each statement, for the first N iterations. |
| Leave a cut statement running | See [Cuts](#cuts-and-stop). |

### Account

A card connects with the server's usual account. **Account** picks another that DBCanvas made there,
such as the application's. A scenario file has the name only (`account: app`); the password is
looked up when the run starts. The run's own readings and kills keep the usual account.

### Scripts

- Statements are split on `;`, respecting quotes and comments. The split is done by DBCanvas, so
  `CREATE …; SELECT 1` works on both engines and each statement gets its own timing and error.
- `DELIMITER //` on its own line changes the delimiter, for procedures and triggers.
  `DELIMITER ;` sets it back.
- `-- @sleep 2s` on its own line pauses the session (500ms, 2s, 1m). It holds a lock in the
  middle of a transaction without a server-side sleep. Any other `-- @…` directive is refused.
- Placeholders, replaced by integers: `{{thread}}` (1 to Threads), `{{iteration}}`, and
  `{{rand a b}}` (inclusive). Any other `{{…}}` is refused.

Every statement carries a comment token, `/* dbcanvas-qr-<run>-<card> */`. It shows in the
processlist, `SHOW ENGINE INNODB STATUS`, `performance_schema` and the slow log, so what the
server shows can be tied back to the card.

## Rules

Each card has three rules, edited as sentences from the chips under the card.

**Start**

| Start | Meaning |
|---|---|
| With the run | At 0 s. |
| After N ms | A delay from the run's start. |
| After card X starts / has been running N ms / finishes | Follows another card. A cycle is refused. A card that starts after a skipped card is warned about. |
| When its run condition first opens | Waits for the gate below. |

**Run condition** (the gate). The card runs only while the condition holds, checked before each
iteration. It reads the server's processlist (`performance_schema.processlist`, or
`pg_stat_activity` on PostgreSQL), leaving out the card's own statements:

- a pattern on the statement's text, or on its state (MySQL `STATE`, PostgreSQL state and wait
  event);
- *match* (open while one is running) or *no match* (open while none is);
- a minimum age of the matching statement;
- or a metric: one SQL expression on the server compared to a value, for example
  `Innodb_row_lock_current_waits > 0`.

**Test against now** lists what matches at this moment. One poller per server serves every card
on it.

**Stop** — besides Runs and the time limit:

- when the run condition closes after it had opened ("only while the ALTER runs");
- when card X finishes;
- on the first error, or when errors pass N % over 5 s.

## Cuts and Stop

A statement in flight when its card stops is **ended on the server**: `KILL QUERY <id>` on
MySQL, `pg_cancel_backend(<pid>)` on PostgreSQL. A leftover statement would hold locks the next
run waits on. A statement ended this way counts as **cut**, even a `SLEEP()` that returns
normally when killed.

**Leave a cut statement running** keeps a statement meant to finish, such as an ALTER whose end
you want to observe. The card ends *left running*, and the page, the run's note and the report
name the statement, the server and its id. **Kill it** in the banner ends it later.

Through a proxy (ProxySQL, HAProxy, PgBouncer, MySQL Router) the session id is the proxy's. A cut
then closes the connection, and the statement may go on on the backend; the run says so.

**Stop** in the run bar ends every card the same way.

## Outcomes

A card ends as one of:

| Status | When |
|---|---|
| done | It ran to its Runs or a stop rule. |
| done with errors | Some iterations failed. |
| failed | Every iteration failed, or its connection was lost before any succeeded. |
| cut | Its time limit cut its last statement. |
| left running | A statement was left running. |
| not started | Its start rule never held, or the run could not start. |
| stopped | The run was stopped. |
| skipped | Skipped in this run. |

The run is *done*, *done with errors*, *failed* or *stopped*. Before any card starts, every
server is checked: it must answer, and `max_connections` must leave room for the run's sessions
(the run is refused with the numbers if not, and warns above 80 %). A run whose server or Setup
fails does not start, and says which.

Errors are counted by class:

| Class | MySQL | PostgreSQL |
|---|---|---|
| deadlock | 1213 | 40P01 |
| lock wait timeout | 1205 | 55P03 |
| serialization | — | 40001 |
| duplicate key | 1062 | 23505 |
| connection lost | 2006, 2013 | 08xxx, 57P01 |
| syntax or object | 1064, 1146, 1054 … | 42xxx |
| other | anything else | anything else |

Each class keeps a count per second, its first and last time, and one full message.

## The page

The page is one grid. Each card is a row: its summary on the left, its **lane** on a time axis
shared by every row. The charts under the grid (completed per second, p95, errors per second by
class) use the same axis.

- Before a run, a lane shows the plan: when the card starts and why, with an arrow from the
  card it waits for.
- During and after a run, a lane shows what happened. Solid is running; hatched is waiting
  (to start, or on the server: a metadata lock, a row lock, a PostgreSQL lock, with what it waits
  for); dotted is gated; crossed is cut. A card of many sessions is drawn as one band whose
  height is the share of sessions in each state; open the card to see each session.
- Click a segment, an error tick or a second to open the **drawer** with its statements (start,
  end, outcome, error). Drag across the axis or a chart to select a range: the drawer gives its
  totals and the report covers only that range.
- Cards are read-only while a run lasts. **Edit for next run** opens a draft beside it.
- Leaving the page or reloading reattaches to a running run.
- Keys: ⌘/Ctrl+Enter runs, ⌘/Ctrl+. stops, N adds a card, J/K move between cards, Enter/Esc
  open and close one, ⌘/Ctrl+D duplicates, ← → move the crosshair a second (Shift jumps to the
  next event).
- **History** lists earlier runs: load one into the editor, run it again, or compare two (the
  other run is drawn as ghost lanes and dashed series).
- **Report** gives the run as Markdown: cards and rules, the timeline, per-second figures, error
  classes, Expected vs seen and statements left running.

Latency is kept as a histogram per second (eight buckets per doubling, 1 µs to 10 min), so a
percentile is within about 9 % and every range of seconds has its own.

The Database Explorer's **Loop it in Query Runner** adds cards to the draft: a statement with its
session's setup, transaction and parameters, two sessions in the order they were run by hand, or the
two sides of a lock wait. Nothing starts on arrival. In the other direction, **Open in Database
Explorer** on a card, and **Open in Explorer** on a statement of a run, open it in a tab there without
running it. **Plan and cost** opens a statement ready for its plan; one that failed opens with its
error explained. **Watch in Explorer** follows a run in Activity or Across members, where its
sessions carry their card's name, and **Add this run to a notebook** keeps a finished one.

## Expectations

A scenario may carry `expect:` lines. Each checks one measure of the finished run, of one card
or of the whole run:

```yaml
expect:
  - card: ALTER
    waitedMs: {gt: 3000}
    note: it queues behind the holder's open transaction
  - errors: {class: deadlock, gt: 0}
  - card: probe
    p95Ms: {lt: 50}
  - status: done
```

Measures: `executed`, `completed`, `errors` (with an optional `class`), `waitedMs` (the longest
single wait: to start, at the gate, or inside one statement), `p50Ms`, `p95Ms`, `p99Ms`, `maxMs`,
`ratePerS`, `durationMs`, `status`. Bounds: `lt`, `gt`, `between: [a, b]`. **Expect this** on a
figure in the drawer adds a line with the value seen.

The page lists each line as seen or not. The command line turns them into an exit status.

## Scenarios and presets

A scenario is the whole form as YAML: cards, rules, expectations, a note on what you will see and
a cleanup. **Save**, **Import** and **Export** read and write it. Your scenarios live in
`~/.dbcanvas/queryrun/scenarios/`.

```yaml
name: Metadata-lock pile-up
engines: [mysql]
creates: database qr_lab with table t (3 rows); Cleanup drops the database
note: |
  holder keeps a transaction open; the ALTER waits for it; the probes wait for the ALTER.
cards:
  - id: holder
    label: holder
    setupSQL: |
      CREATE DATABASE IF NOT EXISTS qr_lab;
      CREATE TABLE IF NOT EXISTS qr_lab.t (id INT PRIMARY KEY, v INT NOT NULL DEFAULT 0);
      INSERT IGNORE INTO qr_lab.t (id, v) VALUES (1, 0), (2, 0), (3, 0);
    sql: |
      BEGIN;
      SELECT * FROM qr_lab.t LIMIT 1;
      -- @sleep 8s
      COMMIT;
    threads: 1
    count: 1
    timeLimitS: 30
  - id: alter
    label: ALTER
    sql: ALTER TABLE qr_lab.t ADD COLUMN x INT
    threads: 1
    count: 1
    timeLimitS: 30
    start: {kind: card, card: holder, event: running, minRunningMs: 500}
  - id: probe
    label: probe
    sql: SELECT COUNT(*) FROM qr_lab.t
    threads: 4
    count: 0
    timeLimitS: 20
    start: {kind: card, card: alter, event: starts}
    stop: {afterCard: alter}
cleanupSQL: DROP DATABASE IF EXISTS qr_lab
expect:
  - card: probe
    waitedMs: {gt: 3000}
```

Card keys: `id`, `label`, `stackId`, `nodeId`, `database`, `setupSQL`, `sql`, `teardownSQL`,
`txn {mode: iteration, isolation, end}`, `threads`, `count`, `timeLimitS`,
`pace {perS | thinkMs}`, `start {kind: run|delay|card|gate, delayMs, card, event:
starts|running|finishes, minRunningMs}`, `gate {enabled, on: text|state|metric, pattern,
condition: match|no_match, minAgeMs, metric {sql, op, value}, pollMs}`,
`stop {gateCloses, afterCard, onError, errorPct}`, `keepResults`, `leaveRunning`, `skip`.
Scenario keys: `name`, `note`, `engines`, `creates`, `cards`, `cleanupSQL`, `expect`, `evidence`,
`faults`. An unknown key is refused. A scenario names no server; you choose it when you load it.

**Presets** ship with DBCanvas and are read-only; **Duplicate** makes an editable copy. Each
creates its own `qr_lab` schema and drops it in its cleanup.

| Preset | Engines | What it shows |
|---|---|---|
| Probe during an online ALTER | MySQL | Readers and writers during `ALGORITHM=COPY`; duplicate it for INPLACE and compare |
| Metadata-lock pile-up | MySQL | One open transaction, an ALTER, everything queued behind the ALTER |
| Hot row | MySQL, PostgreSQL | Throughput as sessions pile on one row |
| Deadlock pair | MySQL, PostgreSQL | Opposite lock order; deadlocks per second |
| Lock wait timeout | MySQL | `innodb_lock_wait_timeout` reached behind a held transaction |
| Gap lock insert | MySQL | A REPEATABLE READ range lock blocking inserts |
| Long transaction blocks DDL | PostgreSQL | An ALTER behind an idle-in-transaction session, and the queue behind it |
| Certification conflicts | PXC | The same row updated on two members |
| Redo log too small | MySQL | A bulk insert that outruns `innodb_redo_log_capacity`, and the one warning it leaves |
| Frozen server | MySQL, PostgreSQL | `SIGSTOP` on the server process: clients hang, nothing is logged, then everything resumes |
| Long semaphore wait (crash) | MySQL | The data directory frozen (`fsfreeze`) under writers until InnoDB aborts the server, and the core it leaves. Needs a VM node with the slow disk prepared and **Keep core dumps** on |

The Certification conflicts preset needs its second card pointed at another member of the cluster.
The Frozen server and Long semaphore wait presets ask you to confirm their fault on every run.

## From the command line

```
dbcanvas queryrun presets [--json]
dbcanvas queryrun show NAME
dbcanvas queryrun run FILE|NAME --server STACK/NODE [--card ID=STACK/NODE]... [--quiet] [--json]
```

`run` starts the scenario on the running DBCanvas, prints one line a second, then the report.
`--server` is the server of every card that names none; `--card` sets one card's server.
Ctrl-C stops the run on the server.

| Exit status | Meaning |
|---|---|
| 0 | Every expectation passed. |
| 1 | An expectation failed. |
| 2 | The run could not start, failed or was stopped. |

## Evidence from the server

A run also collects what a DBA would look at, from every server it touches, on the run's clock.
It is on by default; `evidence: {off: true}` turns it off. One connection per server reads it,
with short timeouts, and its own statements are taken out of the counters. Proxy targets are
skipped.

**MySQL family**

| Source | When |
|---|---|
| Status counters (`performance_schema.global_status`) as per-second deltas | Every second |
| Processlist states, counted | Every second |
| `INNODB_TRX` (count, oldest), row-lock waits, pending metadata locks | Every second |
| `INNODB_METRICS` `lock_deadlocks`, `lock_timeouts` | Every second |
| `performance_schema.error_log` rows | Every second |
| Error log file, through the node | Every 5 s and at the end |
| Slow log lines inside the run's window | At the end |
| Processlist, metadata locks, row locks and the `sys` views, transactions, statements, `SHOW ENGINE INNODB STATUS` by section | Each snapshot |
| Settings that change what is seen (`log_error_verbosity`, `innodb_print_all_deadlocks`, timeouts, `long_query_time`) | At the start |

**PostgreSQL**

| Source | When |
|---|---|
| `pg_stat_activity` states and wait events; waiter → blocker pairs from `pg_blocking_pids` | Every second |
| `pg_locks` counts; `pg_stat_database` deltas (commits, rollbacks, deadlocks, conflicts) | Every second |
| Server log (`pg_current_logfile()`), through the node | Every 5 s and at the end |
| Sessions, locks, `pg_stat_statements` | Snapshots; statements at start and end |
| `deadlock_timeout`, `lock_timeout`, `statement_timeout`, `log_lock_waits`, `log_min_duration_statement` | At the start |

**Snapshots** are taken at the run's start and end and at each card's first error, and on the
triggers a scenario adds: a card's start or finish, a counter crossing a value, a session state
seen, an error-log line matching a pattern, or every N seconds. At most one snapshot a second per
server.

**Settings for the run.** `evidence.settings` raises settings for the run's length and puts them
back after, also after a Stop: MySQL global variables, `consumer.<name>` and `instrument.<name>`;
PostgreSQL parameters through `ALTER SYSTEM` and a reload. `innodb_print_all_deadlocks: ON` also
raises `log_error_verbosity` to 3, because below 3 the deadlock dumps are not written. A setting
someone changed during the run is not put back, and the run says so.

The **Evidence** panel shows the sources on the run's axis, says when a source saw nothing, and
gives a reading line for the common causes (probes queued behind an ALTER's pending EXCLUSIVE
lock; row-lock waits that the processlist shows only as `updating`; deadlocks counted by
`lock_deadlocks` against the one InnoDB status shows; an error log read below verbosity 3).
**Open as an investigation** hands the run's evidence over as a new investigation (Diagnose → Investigations) and opens it; a second click opens the same one.

## Stacks, cores and faults

Some causes are only visible from inside the process, or from the disk under it. These act on the
node itself, so each one is asked for explicitly.

| Take | What it does | Cost |
|---|---|---|
| Stacks | `gdb` samples every thread, once or N times, folded into distinct stacks with counts. | Pauses the server for the time gdb takes, usually under a second per sample. |
| Live core | `gcore` writes a core of the running server outside the data directory and collects it for the Core Dump Analyzer. | Pauses the server while it writes about its resident size; needs that much disk. |
| Fatal core | `kill -ABRT`: the server prints its stack, leaves a core if it keeps them, and restarts. | Every session ends; crash recovery runs. |

gdb is installed on the node when you ask. **Needs** checks a node first: VM or container, gdb,
ptrace, `core_file`, `core_pattern` and the data directory's mount. A container's core goes where
the Docker host's `core_pattern` says, often nowhere, so cores are best taken on a VM node with
`keepCoreDumps` on.

**Faults** in a scenario (`faults: [{at, node, kind, holdS, readMs, writeMs}]`):

| Kind | What it does |
|---|---|
| `delay` | Adds read and write latency to the data directory's disk (dm-delay). Needs the slow disk below. |
| `fsfreeze` | Freezes the data directory's filesystem. Refused when the data directory is on `/` or `/var`. |
| `dmsuspend` | Suspends the slow disk's device: I/O stops below the filesystem. Needs the slow disk. |
| `sigstop` | Stops the server process; `SIGCONT` resumes it. |

Each fault is undone after `holdS` seconds, at Stop and at the run's end. A watchdog on the node
undoes it `holdS` + 60 s later whatever happens to DBCanvas. A fault, a fatal core and the slow
disk each need the server's name typed for that run. A scenario file never stores that
confirmation, so a preset never applies a fault on its own. `delay`, `fsfreeze` and `dmsuspend`
are VM-only.

**Slow disk.** *Prepare slow disk* (VM nodes only) puts the data directory on a loop-mounted
image behind dm-delay, at 0 ms to start: it stops the server, copies the data directory, mounts
the new disk in its place with its SELinux labels, sends cores outside it, and starts the server.
*Undo* copies the current data back to the node's own disk. The slow disk does not survive a
reboot of the node.


A fault can end early: `untilLog: MY-012872` undoes it as soon as the server's error log gets a
line holding that text, so a server that aborts restarts at once instead of waiting for the
thaw. The Long semaphore wait preset uses it. Measured on Percona Server 8.4 (VM, data
directory on its own ext4): with `fsfreeze`, the first `MY-012985` long semaphore wait comes
about 240 s after the freeze, then one about every 30 s, and `MY-012872` with the abort about
950 s after it (not 600 s: the monitor must see the same waiter past 600 s for more than ten of
its rounds). `dmsuspend` takes the same time: about 240 s to the first long wait and about 950 s
to the abort. SIGSTOP never gets there: the monitor stops with the server.

## API

| Method, path | Purpose |
|---|---|
| `GET /api/queryrun/targets` | Servers a card can run on. |
| `GET /api/queryrun/accounts?stackId=&nodeId=` | The accounts a card can pick on a server, by name. |
| `POST /api/queryrun/runs` | Start a run: `{v: 2, scenario, cards, cleanupSQL, expect, evidence, faults}`. A 400 lists problems with their `card` and `field`. A body without `v` is read as the first version's `queries`. |
| `GET /api/queryrun/runs?state=running` | Runs in memory; the running ones, to reattach. Without `state`, the runs kept in the database follow (`saved: true`, with their status, cards, expectations and number of takes), after a restart too. |
| `GET /api/queryrun/runs/{id}?since=<s>` | Snapshot: phase, outcome, cards, totals, error classes, and series and segments from second `s`. |
| `POST /api/queryrun/runs/{id}/stop` | Stop; statements in flight are ended on the server. |
| `POST /api/queryrun/runs/{id}/kill` | End a statement a card left running: `{card, session}`. |
| `GET /api/queryrun/runs/{id}/statements?card=&from=&to=&class=` | A card's statement log (ms from the run's start). |
| `GET /api/queryrun/runs/{id}/report.md?from=&to=` | Markdown report, of a range when given. |
| `POST /api/queryrun/gate-test` | Test a run condition now: `{stackId, nodeId, gate}`. |
| `GET /api/queryrun/history` | Earlier runs with their figures. |
| `GET /api/queryrun/scenarios` | Presets and your scenarios. |
| `GET`, `POST`, `DELETE /api/queryrun/scenarios/{name}` | One scenario (`?format=yaml` for the file); save; delete. Presets are refused. |
| `POST /api/queryrun/scenarios` | Save a scenario named from its title. |
| `POST /api/queryrun/scenarios/{name}/duplicate` | An editable copy. |
| `GET /api/queryrun/runs/{id}/evidence?server=&source=` | Evidence lanes, logs, snapshots, settings and readings. |
| `POST /api/queryrun/runs/{id}/evidence/snapshot` | Take a snapshot now, optionally with stacks or a live core. |
| `POST /api/queryrun/runs/{id}/evidence/case` | Hand the evidence to Investigations. |
| `POST /api/queryrun/runs/{id}/take` | Stacks, a live core or a fatal core on a server of the run. |
| `GET /api/queryrun/runs/{id}/takes` | The run's takes and faults, with each core's collected place and `coreId`; a run from before a restart answers from its saved copy. |
| `POST /api/queryrun/nodes/needs` | What a node offers for stacks, cores and faults. |
| `POST /api/queryrun/nodes/prepare-slow-disk`, `…/undo-slow-disk` | Put the data directory on the slow disk, and back. |

## Limits and pitfalls

- 16 cards, 64 sessions a card. Every session is a connection: check `max_connections`.
- `KILL QUERY` needs the server's own session id. Through a proxy, a cut closes the connection
  and the statement may still run on the backend.
- PgBouncer in transaction mode does not keep a session. Setup and transactions across
  statements may land on different server connections; the page warns.
- The processlist shows a row-lock wait as `updating`. The lanes read `INNODB_TRX` to tell it
  apart; a capture without it cannot.
- `sys.schema_table_lock_waits` and `sys.innodb_lock_waits` list every blocker pair, waiters
  included. Follow the queue to the one blocker that is not itself waiting.
- `innodb_print_all_deadlocks` writes nothing below `log_error_verbosity = 3`.
- On PostgreSQL a deadlock is detected after `deadlock_timeout` (1 s by default), so a deadlock
  pair there makes a few deadlocks per second, not hundreds. The preset sets 100 ms for its
  sessions.
- Presets on the same server share the `qr_lab` schema. Run one at a time on a server: one
  run's Cleanup drops what another is using.
- A card ended by a rule (its run condition closed, another card finished) gives its statements
  in flight 2 s to finish before they are cut; a time limit or Stop cuts them at once.
- Stacks and cores pause the server. A core is written to the server's working directory unless
  the kernel sends it elsewhere; with a frozen data directory that write can hang.
- After DBCanvas restarts, a VM node's link to its stack network comes back within seconds; a
  run retries its first connection for about a minute.
- A run in memory is kept until 50 newer ones; finished runs are saved (the 200 newest) with
  their series, segments, statement logs, expectations and takes. A run is also saved at each
  take, so a restart during the run keeps its takes and their link to the cores; such a run is
  then shown as stopped ("DBCanvas restarted while this run went on").
