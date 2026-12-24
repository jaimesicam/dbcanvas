# MongoDB Diagnosis (FTDC, logs and statements)

Every `mongod` and `mongos` writes FTDC (full-time diagnostic data capture) to a
`diagnostic.data` directory. About once a second it records `serverStatus`,
`replSetGetStatus`, WiredTiger statistics and the host's CPU, memory and disk counters, with
no setup needed. MongoDB Diagnosis reads that record for one process or a whole cluster,
together with each process's log and, when they exist, its slow-operation lines and
profiler documents, and says what happened: when, to whom, what caused what, with the
samples to check it against.

Open it from **Diagnose › FTDC** on the rail, at `#diagnose/ftdc`, or with
**Investigate › FTDC** on a MongoDB node.

![MongoDB Diagnosis: the timeline of an uploaded diagnostic.data, what happened, and the headroom of each resource](screenshots/ftdc-summary.png)

> [!NOTE]
> A MongoDB node or cluster, or a Linux Client, can also serve **Big Hole**, a separate
> browser-based FTDC viewer (see [Stacks](STACKS.md#big-hole)). Both read the same files.

## Load something

- **Read a running cluster.** Pick a stack, leave every MongoDB node chosen or click the
  ones you do not want, and click **Read**. Each node's `diagnostic.data` and its log are
  read together: shard members, config servers and routers included. On a router the
  directory sits beside its log (`mongos.log` → `mongos.diagnostic.data`). Nothing is
  changed on the nodes.
- **Bring files.** Drop files or folders on the page, or choose them: `metrics.*` files, a
  whole `diagnostic.data` directory, `mongod` and `mongos` logs, exports of
  `system.profile`, or a `.tar.gz` / `.zip` of any of them, up to 2 GB per upload. Files are sorted into processes
  **by the directory they sit in**, so a folder per host keeps the members apart and puts
  each log with the data beside it. The archive **Download logs and diagnostic data**
  produces on a MongoDB node is read back as it is.
- **A log is checked against its data.** A log whose start line or options name another
  host, port or replica set than the diagnostic data beside it is from another process: it
  is kept in the Logs tab and not read into that process's findings, with a note saying
  what did not match. A log that does not overlap the data in time is read, with a note.
- **Read before.** Workspaces are kept, with their captures indexed on disk and their logs
  beside them, and reopen without the cluster. A workspace reads the same after DBCanvas
  restarts, on a page that was open all along as well as on one opened afterwards.

A capture is decoded once and stored under DBCanvas's data folder (`ftdc/`). Memory in use
while reading is one chunk of about five minutes, whatever the capture's length, and any
window is read again from the store at the width it is drawn: a zoom is never a magnified
copy of a thinned line. The store keeps up to 4 GiB and drops the captures opened longest
ago.

## The page

Everything on the page shows **one window in time**.

- **The timeline** at the top has a row per process: its replica-set state as colour
  (primary, secondary, starting, down), blank where there are no samples, and its findings
  as a line underneath. The lane above the rows is every finding of the window.
  **Drag across it, or across any chart, to zoom everything**; double-click for the whole
  capture; **Back** returns to the window before. Click a process's name to choose it,
  ⌘-click (Ctrl-click) to choose several. Scrolled down the page, the timeline comes with
  you and shows the findings and the chosen process only. Where a process's log was read,
  ticks above its row mark where the log had warnings (amber) or errors (red).
- **What happened** is the account: a few sentences, then the findings, each with its
  span, what it means, what to do, the series it rests on with the span marked, and under
  it the findings it explains. Over a long window the account names the dozen things that
  weigh most (what ended a process, lost writes or cost a majority before what slowed the
  work) and says how many more are in the list.
- **Headroom**, beside the account, is how close each resource of the chosen process came
  to its limit in the window: the host's CPU, memory and busiest disk, connections, the
  cache and its dirty share (against the 20% at which clients must evict), read and write
  tickets, each as its typical level and its peak; and the oplog window, how long a member
  can be away and still catch up (or, until the oplog first fills, how much it holds).
- **Charts** are the chosen charts of the chosen process, each drawn with the band between
  the lowest and highest sample of every bucket, so a two-second dip is visible at any
  zoom. With several processes chosen, a chart that has one line overlays them.
- **Every metric** searches all of them (an 8.x member records about 7,000), draws any of
  them, takes expressions, and ranks **what moved in this window**.
- **Logs** is the log records of the window, of every process or the chosen one, each
  explained; hovering a line marks its moment on every chart.
- **Statements** is the workload by statement shape (below).
- **Cluster and settings** starts with the cluster as the captures saw it over the window:
  the routers, then each replica set with each member's states, and a matrix of how each
  member reached every other (the median heartbeat round trip, how long it was 50 ms or
  more, how long the member was unreachable). When every member found one member slow and
  the others reached one another normally, it says the trouble is that member or its
  network; when one member found every other slow, it says the trouble is on its side.
  Below come the processes, which of them share a host, the settings that differ between
  processes of a kind, and the parameters that changed while the capture ran.

**Marks and reports.** "Note this window", or "Note this" on a finding, keeps a few words on a
stretch of time with the tab and processes it was made in: a flag on the timeline, a
list beside the account, and a saved view that opens where it was made. Marks are kept
with the workspace and carried to the next reading of the same stack. "Copy as a report"
copies the window's account, every finding with what it means, what to do, its statement
and what it led to, and the marks, as Markdown to paste into a case or a ticket (or
download it as a file).

**Keys and links.** The address of the page holds the workspace, the window, the tab and the
chosen processes, so a link or a bookmark opens the same view; **Copy link to this view**
copies it. Keys, when nothing is being typed into: 1 to 6 for the tabs, ← → to move the
window by half its width, + and − to zoom around its middle, ] and [ for the next and
previous finding, Esc for the whole capture, b for the window before, ? for the list.

Times in sentences and on axes follow the time zone chosen in Settings.

## How findings are decided

The rules exist to be quiet on a healthy server and right on a sick one.

- **Start-up is described, not judged.** From a process's start until it is a primary or a
  secondary (plus half a minute), nothing is a finding: the first election of a new set,
  the seconds before it has a configuration and its cache filling are one line of the
  account.
- **Absent is not zero.** A metric is read only where it existed. A member that has not
  joined yet has no lag; a counter that appears is not a spike.
- **A counter is its change in the window**, never its value since start-up.
- **Episodes.** A condition is a finding when it held for its sustain time, with short
  recoveries bridged; one sample past a line is not. Each finding states its span and the
  seconds actually in breach.
- **A ratio needs volume under it**, and a sentinel (2^63-1, -1) is never a measurement.
- **Relative to this capture** where no documented trigger exists: latency, error and
  connection rates are compared with the same server's own usual.
- **Causes.** Where a cause is found over the same span, what it explains is listed under
  it: latency under the slow journal, the journal under the slow disk, the disk under the
  bulk load. A cause is as serious as what it caused.
- **One host, once.** Processes that share a machine (the same kernel boot time and
  memory) are judged for its memory, CPU and disks once, with every witness named. A
  finding that several of them share (they all missed their samples in the same minutes)
  is one finding.
- **One event, once.** An election is stated once for the set with who saw it, and "a
  member was unreachable" is joined to what that member's own capture says: a gap and a
  new process is a member that was down, not cut off.
- **The log names what the metrics time.** When a process's log was read with its data, a
  restart says how the process ended: an orderly shutdown (with the signal), a fatal
  assertion, or a log that stops mid-work with no shutdown line, which is a process killed
  from outside. A killed process records nothing at its end, so the finding gives the last
  thing it is known to have done, in its log or its samples, and says "shortly after".
  Failed commands are named from the log's own error names. A process asked to stop whose
  shutdown never completed (a service manager's stop timeout cut it off) reads as that,
  not as an orderly shutdown or a kill; one whose data ends a minute or more before the
  others' and does not start again is a finding of its own, with how its log ended; a kill
  while its host was out of memory is placed under the shortage, as the kernel's choice.
- **The log says why.** An election says why the member stood (no primary for the election
  timeout, a priority takeover, a catch-up takeover, a step-up request) and a step-down
  says why the primary gave up (a newer term, a `replSetStepDown`, no majority in sight).
  A member that fell behind while it was locked with `fsyncLock` says so, with the times
  it was locked and unlocked.
- **A rollback is a finding.** It often takes under a second and is not in the metrics at
  all. From the log's own summary: how many writes were undone, of what kind, in which
  collections, when they had been written, and where the removed documents were kept. It
  is listed under the restart or the stall that took the member out of the set.
- **The statement behind a finding.** Where the log or the profiler recorded statements
  over a finding's span, the finding names the one it is about: for documents examined,
  the shape that examined most of them, with its share of everything the server examined
  in the span; for an index build, the collection and the key. When that statement scans
  a collection and its filter is one an index can be read off, the index is given (fields
  matched exactly, then the sort, then ranges) as a command to copy. Nothing is named
  when no one shape is most of it, and no index is offered for a filter with an `$or`, an
  expression, a pattern or a negation. On a running stack the collection's indexes are
  listed (read-only) and the advice says what they change: an index that serves the
  filter exists already, one begins the same way and only needs extending, or one holds
  the field but not first and cannot serve it.
- **Statements make findings of their own.** A collection scan that examined a million
  documents or more, a thousand for each one returned, is a finding even when the server's
  counters did not reach one (and is not said twice when a metrics finding names it); a
  statement that ran with two plans, one at least three times slower, is a finding with
  both plans, their costs and when each ran.
- **History held for an old reader.** The storage engine keeps every version written since
  the oldest snapshot anyone may still read. A reader holding one open for five minutes or
  more (a long transaction, a long snapshot query) is a finding with how long, and how much
  the history store on disk grew. A primary keeps five minutes on purpose for snapshot reads
  (minSnapshotHistoryWindowInSeconds), so the whole range is read against the capture's own
  usual level: ten minutes or more beyond it (a majority commit point that fell behind or
  stopped) is another finding. Both are listed as the cause of the cache filling and the
  slowdowns that follow. 6.0 and 7.0 report the ranges directly; 8.x reports the whole range
  under another name and the reader's as a timestamp, and both are read.
- **Delayed members read as configured.** When the logs were read with the data, each
  replica set configuration that came into use ("New replica set config in use") is kept with
  its time. A member configured with secondaryDelaySecs that lags no more than its delay is a
  note that says so, not a lag finding, and what had been placed under its lag moves to the
  commit point. When delayed members hold a majority of the votes, the commit point's finding
  says that majority writes wait for the delay by configuration, and how to give the votes
  back to members that are not delayed.
- **Locks by name.** Every lock counts the time operations waited to acquire it; half an
  operation waiting all the time, for twenty seconds, is a finding that names the lock and
  its mode and says what usually holds it (the global lock, the replication state lock, the
  batch-apply lock of a secondary, the storage engine's schema and handle locks, …). An
  `fsyncLock` reads as writers waiting for the global lock, with the log's lock and unlock
  times and the member's lag under it.
- **One shard doing the work of all.** With two shards or more, the operations each shard
  served are compared: a shard serving 70% or more of them (and over three times its even
  share) for a minute or longer is a finding, with the likely reasons (a shard key whose
  values land in one chunk, a collection that is not sharded, statements that target one
  range).
- **Settings worth knowing.** An open-file limit under 64000, transparent huge pages on, a
  process held to fewer cores than the machine has, a full cache on a host with memory to
  spare, and an oplog holding a quarter or more of the cache are notes. Each is listed as
  the cause of what it leads to when that happens and nothing nearer explains it
  (refused connections under the file limit, disk reads into the cache under the small
  cache), and then takes that finding's level.
- **The caches a host has promised.** Each mongod sizes its cache from the memory it sees,
  so several on one host can be allowed more between them than the host has. That is a
  finding before anything goes wrong, and what the change would be is given: a split of
  60% of the host in proportion to how much of its cache each used at its fullest, none
  below 0.25 GB, as the cacheSizeGB of each.
- **A cause does not follow its effect.** Something that began more than two minutes
  before a restart, a scan or a slow disk is not listed under it.
- **Confidence** is stated: measured, derived from two counters, or inferred. A rule whose
  thresholds have no lab run behind them yet is marked *first threshold*.

Lag is measured as *how long ago the furthest member was where this member is now*. The
plain difference of optimes reads ten to fourteen seconds on an idle set, where a no-op is
written every ten seconds and members hear of one another by heartbeat.

## Every metric, and what moved

- **Search** takes words in any order ("cache dirty", "tcp retrans"); families narrow it.
  A counter is drawn as its rate.
- **Expressions** combine metrics: a name in double quotes is its value, and `rate()`,
  `peak()`, `min()`, `max()`, `sum()` and `+ - * /` work bucket by bucket.
  `rate("serverStatus.opLatencies.reads.latency") / rate("serverStatus.opLatencies.reads.ops") / 1000`
  is the average read latency in milliseconds; `lag(1)` is how far member 1 is behind;
  `pctl("reads", 99)` is the 99th percentile of read latency per interval, from the
  server's own histogram where it records one (8.3 does; 6.0 to 8.0 do not); `gap()` is
  the seconds between one sample and the next, which is what a stall is drawn with.
- **What moved in this window** compares every metric that ever changed between the window
  and the stretch just before it, counters as rates, and ranks them by how far outside
  their own usual range they went and how much that amounts to. *First* is when each left
  its range: an order, not a cause. Open it from a finding with **What else moved**.

## Statements

The metrics count every operation and name none. What names them is the log's
slow-operation lines and the profiler's `system.profile`; both are read into one table by
statement shape (literal values removed): executions, total and mean time, the slowest,
documents examined against returned, plans, and flags for collection scans, in-memory
sorts, spills, write conflicts and statements that mostly waited.

- **Coverage is stated first.** "11 thousand operations recorded. The metrics counted 29.1
  million in the same span: this record is under 0.1% of the operations, 61% of their time
  and 95% of the documents examined." Statements faster than the threshold are not in the
  record at all.
- **A sample can be shown without its data.** "Hide the values" replaces every value in
  the slowest run's text with `?`, keeping its fields and operators, for sharing it.
- **Opening a shape** shows where its time went (queued for admission, waiting for
  locks, waiting for the write concern, evicting from the cache, reading from disk,
  choosing a plan, on the CPU, and what the server does not attribute), its runs over the
  window coloured by plan, the plans it ran with and when it changed, and the same shape
  on each process side by side. When one part is most of the time it is said in words: an
  update that spent 99% of its time waiting for the write concern was waiting for the
  other members, not working.
- **A scan with no index says which index.** A shape that scans a collection and reads a
  hundred documents or more for each one it returns carries the index its filter asks
  for, where one can be read off it.
- **A process's statements come from its log or its profiler, never both.** The same
  operation is in each; the one that recorded more is used and the other is counted.
- **Record statements for a while** lowers the slow-operation threshold (**into the log**:
  nothing is written to the database, and it works on routers) or switches the profiler on
  at level 1, on the chosen nodes, for 1 to 15 minutes, then **puts every setting back**.
  The previous settings are written down before anything is changed; if DBCanvas stops
  mid-way they are restored when it next starts. A threshold of 0 ms is refused without a
  sample rate.
- **Read what the profiler already holds** copies `system.profile` of each node's
  databases into the workspace and changes nothing.

## What the charts show

The chosen charts are grouped: **Workload** (operations, latency, documents examined and
returned, connections, failures), **Admission** (operations waiting for a ticket, tickets
in use), **Replication** (lag of each member, the majority commit point, the apply buffer,
flow control), **Cache** (used, dirty and updates against WiredTiger's triggers; client
threads' time spent evicting or waiting on disk reads; checkpoints), **Storage** (journal
sync time, engine I/O, each disk's service time and busy share), **Host** (CPU, memory,
page faults and swap, network, TCP retransmissions) and **Sharding** (shards a query
touched, stale routing, the pool of connections to shards). A chart whose metrics a
capture does not carry is not drawn. Older servers' names for the same thing (6.0 and 7.0
tickets, for instance) are tried automatically.

## API

Under **MongoDB Diagnosis** in the [API reference](API_REFERENCE.md#ftdc-summary):
`POST /api/mongodiag/open` and `/upload` make a workspace; `GET …/reading` returns the
account, findings and events of a window; `POST …/series` evaluates expressions;
`GET …/catalogue` and `POST …/explain` search and rank metrics; `GET …/statements`,
`GET …/profiling`, `POST …/profile/read` and `POST …/capture` are the statements side. The
older `POST /api/ftdc/upload` and `POST /api/stacks/{id}/nodes/{nid}/ftdc` still return
the single-capture chart model.

See also: [Log Summary](LOG_SUMMARY.md) · [Stacks](STACKS.md)
