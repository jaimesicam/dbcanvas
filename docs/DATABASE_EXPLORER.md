# Database Explorer

A database client in the browser for the databases your stacks deployed. Browse schemas,
collections and keys; run SQL, MongoDB queries and Valkey commands on a session you keep; see
what a statement waits for; read a whole cluster as one thing. There is nothing to configure:
DBCanvas already knows every node's address and credentials, and no port has to be published to
your host.

Open **Database Explorer** from the rail, or at `#database-explorer`.

![The Database Explorer: every database in one tree, and an UPDATE waiting for a row that another session has locked](screenshots/database-explorer.png)

> [!IMPORTANT]
> It will let you `DROP` a table. Use it only on lab databases.

| Page | For |
| --- | --- |
| **Query** | Tabs with an editor, a session and a result |
| **Activity** | What the server is doing now: sessions, who blocks whom, open transactions, schema changes |
| **Schema** | A picture of the tables, notes on what is unusual, accounts, compare, find |
| **Across members** | One statement on every member of a cluster; its state, settings, accounts and data compared |
| **Checks** | Over a hundred read-only questions, each with the statement that answers it |
| **Notebook** | Notes, statements and what they returned, on one page |
| **History** | Everything you ran |

## What it can reach

Every running database in your stacks:

| Tree heading | Includes |
| --- | --- |
| **MySQL / PXC** | Percona Server, PXC, MySQL Community, MariaDB, Group Replication/InnoDB Cluster members, and the proxies in front of them: HAProxy (write and read ports), ProxySQL (client port), MySQL Router (6446/6447) |
| **PostgreSQL** | Standalone, Patroni, repmgr, PostgreSQL Replication and Spock nodes; HAProxy in front of a cluster; a PgBouncer pool; ProxySQL 3 (its PostgreSQL port, 6133) |
| **MongoDB** | Standalones, a replica set as a whole and each member, a sharded cluster through `mongos`, its shards' members and its config servers (read-only) |
| **Valkey** | Standalones, a cluster as a whole and each of its shards, a Sentinel group through its current primary and each member |
| **PMM Server** | PMM's internal PostgreSQL and its ClickHouse Query Analytics store, read-only — see [PMM Server](#pmm-server) |
| **Kubernetes operators** | Databases created by an operator in a K3D frame — see [Kubernetes clusters](#kubernetes-clusters) |

All-in-One nodes list each database instance inside them separately, and the ports of their ProxySQL
and HAProxy. Nodes that run as
[virtual machines](VM_NODES.md) work like container nodes.

The tree starts with the **entry points**, where an application connects, then the **members** of
each cluster with the role and lag each reports now. A ★ marks the endpoint an application would
use. Click a connection to open a tab on it, or **Use in this tab** to move the open tab there.

The coloured edge of a tab says what a statement typed there reaches: an entry point, a server
that takes writes, one that only reads, or an internal database with writes armed.

The tree loads as you expand it. A node that is stopped or removed disappears on the next click.
**Refresh** re-reads everything. **Find** (`⌘P`, `Ctrl+P`) looks for a table, column, routine or
key by name in one connection or all of them, and in the code of routines and views if asked.

## Run statements

Type a statement and press **Run**. Pick the database and the row limit (100 to 50,000; default
500) above the editor. Each run ends after 30 seconds by default (300 at most).

| Action | How |
| --- | --- |
| Run | `⌘⏎` (`Ctrl+Enter`) |
| Run the selection, or the statement at the cursor | `⌘⇧⏎`, or the mark in the margin beside it |
| Run on every member of the cluster | `⌘⌥⏎`, or **Every member** |
| Cancel | `⌘.` or **Cancel** |
| Show the plan | `⌘E` or **Explain**. The statement is not run. |
| Lay out the SQL | **Format**. Only spaces and line ends change. |
| Keep a query | **Save**, listed under **Saved** |

The `?` button lists every shortcut. Several statements can run together; each gets its own
result. When one fails, the results of those before it are still shown. **Messages** lists what
each did, with the server's warnings.

DBCanvas asks before it runs a statement that removes or changes something for good (`DROP`,
`TRUNCATE`, `DELETE`, `ALTER`, `GRANT`, `SHUTDOWN` and the like), in MongoDB and Valkey too.

### The editor

The editor colours the text, matches brackets, finds and replaces (`⌘F`), comments lines (`⌘/`)
and marks where an error points. Press Escape and then Tab to leave the editor with the keyboard.

- **Completion** opens as you type or with `Ctrl+Space`: databases, tables, columns (after an alias
  too), functions, keywords, `@@` variables and status names, read from the server and kept for five
  minutes. At the start of a statement it also lists snippets, checks and your saved queries, which
  go in as text. A saved query with `:name` in it is a snippet of your own.
- **Hover a name** for what it is: a table, a column, a function, a variable and whether it can
  change while the server runs, a MongoDB collection, field or operator, a Valkey command or key.
  `⌘`-click opens it and shows it in the tree.
- **Several carets.** `⌘D` selects the word and then adds the next place it is in, `⌥`-click adds a
  caret or removes it, and `⌘⌥↑` and `⌘⌥↓` add one on the line above or below. What you type, delete,
  paste, indent or comment happens at each, and one undo takes it back. Escape goes back to one.
- **Scripts.** A statement ends at `;`, at `\G` or `\gx`, or at what a MySQL `DELIMITER` line sets,
  so a script with procedures runs as it does in the client. The Query Runner reads scripts the
  same way.

**Parameters.** Write `:name` where a value goes and give the value above the result. Numbers go in
as they are and text is quoted; pick a type to change that, or **List** for `IN (:ids)`. Strings,
comments and `::casts` are left alone. MongoDB text and Valkey commands take them too: there a value
stands for a whole value of a document, or for one word of a command. Values used before are offered as you type; they are kept
with the history and cleared with it.

The editor sits above the result or beside it: the button at the right of the result's tabs.

## Sessions

A query tab keeps **one server connection**, opened by its first run, so `BEGIN`, `SET SESSION`,
user variables and temporary tables last from one run to the next. The bar above the editor shows
its id on the server, the server and account, the open transaction and its age, the isolation
level, autocommit, and what the session changed. **Commit** and **Roll back** act on it, and
**Reset** replaces it.

A session is closed after 15 minutes idle, or 2 minutes with a transaction open, which the server
then rolls back. The bar warns in the last minute, and **Keep it open** adds 15 minutes. An ended
session says why; it is never replaced without a word.

| Through | A session is |
| --- | --- |
| A node, HAProxy, MySQL Router, a Kubernetes Service with an address | One connection on one server |
| ProxySQL | One client connection. Outside a transaction its rules can send each statement to a different member, so temporary tables and variables may not be there for the next one. |
| PgBouncer | One client connection. With transaction pooling each transaction can run on a different server connection. |
| PMM's databases, a ClusterIP Service, ClickHouse | Not possible. Each run is a connection of its own, and the bar says why. |

**Run as.** Click **as admin** in the bar to sign in as another account DBCanvas made: the
application's, monitoring, replication, or an operator's from its Secrets. The session is replaced,
and everything the tab does uses that account. Activity, Checks, Schema and most of Across members
read the server as the usual account and say so. Through ProxySQL only the accounts it lets through
are offered. PMM's databases and ClusterIP Services have one account only.

**Split** puts two sessions side by side, on the same server or two members, with one list of what
ran in which order. It is enough to make a lock wait, a deadlock or a phantom read by hand. The
split stays after a reload; the sessions in it are new.

**Who answered.** Through a proxy, a set or a Valkey cluster, the result names the server that
answered and how far behind it is, when that is known. **Messages** lists each statement with its
server and, through ProxySQL, the hostgroup and the rule that sent it there. Behind a proxy or a
Service in Kubernetes the server is a pod. Where the proxy does not
say, the Explorer asks right after the statement; outside a transaction that question may go to
another server, so the answer says "probably".

Behind any of them, Cancel, what a statement waits for, what a transaction holds and Activity are
read on the server that has the session, not through the proxy: ProxySQL gives its own number for a
connection, and a `KILL` sent through it does not reach the server.

## What a statement waits for

When a statement takes longer than about a second, a second connection reads its state once a
second, and the result area shows it: the row or lock it wants, the session that holds it, what
that session ran last, and which time limit ends the wait first. **End the session that holds it**
asks first. **Reproduce in Query Runner** sends both statements there as two cards. Afterwards the
result says how much of the time went on waiting.

An error comes with what the server knows about it: both sides of a deadlock, who held the lock,
the row or document that is already there, the missing parent row, where writes go. Access denied
says what the account may do with that object, what it lacks, who owns it and who has more. A full
disk or a lack of memory comes with the node's own figures. **Send to… → Log Summary** opens the
server's log at that time.

**On a Galera cluster** a commit held by flow control names the member that is behind. A transaction
that lost to a write on another member says which table, when, and which member and connection won.
The members write that to their logs only when asked: `SET GLOBAL wsrep_log_conflicts = ON` on each,
and `SET GLOBAL wsrep_provider_options = 'cert.log_conflicts=YES'` to name the winner.

Some details need server settings. Without `performance_schema` (off by default in MariaDB),
metadata locks and an idle session's last statement are not known, and the progress of an `ALTER`
on MySQL needs the `events_stages_current` consumer. The panel says so.

**Activity** shows the same for the whole server, read every two seconds while the page is open:
who blocks whom, open transactions and what they hold back, sessions, and schema changes. Sessions
that belong to an Explorer tab or a Query Runner card are marked. **Explain** draws the plan of a
running statement, a MongoDB operation too, and **open in a tab** takes its text. Valkey keeps only a
running command's name, so its keys are named for the Explorer's own tabs and the page says so for the
rest. Ending a session is confirmed, recorded in the stack's history, and refused on a read-only
connection.

What DBCanvas itself reads to fill these pages is left out of the Query Runner's gates and evidence and
of the checks. What you run in a tab is counted.

## Cost, repeats and plans

- **Measure** stays on for the tab, after a reload too. It gives each run a **Cost** view, starting with a line such as *Read 855,214 rows to
  return 11*. MySQL figures come from the session's counters; page counts are for the whole server.
  PostgreSQL takes pages and WAL from `pg_stat_statements` when it is installed. MongoDB runs the
  operation a second time to measure it.
- **Repeat** runs a statement up to 1,000 times or 60 seconds and gives the first run, fastest,
  median, p95 and slowest. A write asks first.
- **Watch** reruns a read every few seconds and shows what changed and how fast. It stops at its
  time limit or when the page is hidden. It can show one line per member of a cluster. Click a number
  to loop a statement in the Query Runner only while it is above or below a value.
- **Run and measure**, on the Explain tab, runs the statement and shows expected and found rows for
  each step. A write is confirmed first and rolled back; sequence and `AUTO_INCREMENT` values are
  not given back.
- **Compare** puts two kept plans side by side.
- **Hint** shows the plan with and without an index hint, an optimizer setting or a hint you write;
  **Plan it on…** the plan on another server of the stack, such as another version.
- **What the optimizer knew** gives row estimates, the age of the statistics, histograms and how
  selective each index is. **Rewritten statement and trace** shows what the server made of the text;
  on MongoDB, **Rejected plans** and **Plan cache**.
- **Try an index** builds the index hidden (MySQL 8, MariaDB 10.6 and later), in a transaction
  (PostgreSQL), or only describes it (HypoPG). **Keep it** uses the one that was built; **Drop it**
  removes it. Without an answer it is dropped after 10 minutes, or 2 on PostgreSQL, where writes to
  the table wait meanwhile. The question before it says what this does on a cluster or with
  replicas.

Before an `UPDATE` or `DELETE` runs, a line says how many rows its plan expects to touch. The question
before a write that is tried or measured names the triggers it would fire. **Try it
in a transaction** runs it, shows up to 20 of its rows before and after, and waits for **Commit** or
**Roll back**. The rows stay locked meanwhile.

## Browse a table

Click a table to open it in a tab. The first 500 rows load in **Results**, with the `SELECT`
in the editor.

| Tab | Shows |
| --- | --- |
| **Overview** | Estimated row count (marked `~`), size, primary key, engine, owner, foreign keys, constraints, triggers, what is worth a look, the tables around it, and the same table on every member |
| **Results** | The rows |
| **Columns** | Name, type, nullability, key, default, comment |
| **Indexes** | Columns, uniqueness, type, size |
| **DDL** | The table definition. PostgreSQL's is rebuilt from the catalogue, so it describes the table rather than repeating the original statement. |

The link beside a foreign-key value opens the row it names. **Referenced by** counts the rows of
other tables that point at a row, and opens them. The trail above the result leads back.

## Read a result

| View | Shows |
| --- | --- |
| **Grid** | One line per row |
| **Records** | Every row vertically, one after another. The arrow keys or `j` and `k` move between them. |
| **Transposed** | A few rows side by side, one line per column, with what differs marked |

The tab remembers the view, and a one-row result opens in Records. Ending a statement in `\G`
(MySQL) or `\gx` (PostgreSQL) opens that run in Records. Space or a double-click on a row number
opens that row.

Each result in a notebook has the same three views. The choice lasts until the page is loaded again,
and is not part of the notebook.

- **Copy** gives the vertical text exactly as `mysql \G` or `psql \x` prints it, or CSV, TSV, JSON,
  a Markdown table, `INSERT` statements or an `IN` list.
- **Next rows** reads on from one run of the statement: a cursor on PostgreSQL and MongoDB, a second
  connection on MySQL. Where that is not possible, such as through ProxySQL or PgBouncer, the
  statement is run again for each page, so give it an `ORDER BY`. The page says which. What is held
  open closes after 5 minutes idle (2 for a second connection), on the next run and with the session.
  **Count** runs the statement to count its rows.
- **Open in a tab** keeps the result, with where and when it ran, until the page is loaded again.
- **Download → Every row, past the limit** streams the whole result to a CSV, JSON or SQL file.
- **The rows here** and **On the server** say what the filter and a click on a header act on: the rows
  already fetched, where nothing is run, or every row, where the statement is rewritten and run
  again. Where the second is not possible it is off, and says why.
- **Pin** keeps a result beside the next one, and compares the two by key.
- `NULL` shows as `∅`; an empty string shows as nothing. Binary values show as hex, large integers
  keep every digit, and times are written as the client writes them. **Times** switches the
  whole page between UTC and your zone. It goes for columns that hold a moment (`timestamptz`, MySQL's
  `TIMESTAMP`, MongoDB's dates), which name the zone beside their name; other times are as stored.
- A MySQL `VECTOR` value shows as its elements, `[0.1,0.2,0.3]`: the text `TO_VECTOR()` reads.

## Edit data

A row can be edited only when it can be identified exactly: the table has a primary key, or a
unique index on non-nullable columns. Otherwise the grid says why.

Double-click a cell to change it, delete rows, add one, or paste rows from a spreadsheet. Changes
are **staged**: nothing is written until you review the statements and apply them, all in one
transaction. If one change does not find exactly its one row, none is kept. If the tab has a
transaction open, they join it and are kept when you commit. Binary cells take hex or a file, `BIT`
cells 0 and 1, geometry its text and SRID.

| Engine | Editing |
| --- | --- |
| **MySQL, PostgreSQL** | Staged edits, as above. A MySQL `VECTOR` column is edited as its text and written with `TO_VECTOR()`. |
| **MongoDB** | Staged too: fields, whole documents, new ones and deletions, by `_id`. On a replica set or through `mongos` they go in one transaction. A standalone has none, so they are applied one by one and stop at the first that fails. |
| **Valkey** | Staged too: strings, hash fields, list elements, set and sorted-set members, TTLs, deletions. They go in `MULTI`, one per slot on a cluster. A field, member or element that is no longer there when you apply is not made again. In a `MULTI` the tab has open they wait for its `EXEC`, if it is on the same database and shard. |
| **ClickHouse** | No row editing. Use `ALTER TABLE … UPDATE` / `DELETE` in the editor. |

## MongoDB

Type what `mongosh` takes. Several statements run in order.

```js
db.orders.find({ status: "paid" }).sort({ placed_at: -1 }).limit(20)
db.orders.aggregate([{ $group: { _id: "$status", n: { $sum: 1 } } }])
db.runCommand({ serverStatus: 1 })
```

`db.collection` calls, `db.runCommand({…})`, `use` and `show` are read, with unquoted keys,
`ObjectId()`, `ISODate()` and regular expressions. Variables and functions are not: use `mongosh`
for a script. The **form** builds the same text for you.

**Begin a transaction**, in the session bar, makes what runs in the tab one transaction, on a replica
set's primary or through `mongos`. MongoDB ends it at the first operation that fails, and by itself
after 60 seconds by default.

**Stages** runs an aggregation up to each stage and shows the count and a sample after it. It never
runs `$out` or `$merge`. **Documents** shows a result as a collapsible tree, and **Results** as a
table with the top-level fields as columns; documents can also be compared field by field. A collection's columns are inferred from a sample of
100 documents.

## Valkey

The key browser lists keys with `SCAN` (never `KEYS`), filtered by pattern and type. Typing a
prefix such as `users:` searches for `users:*`. Each key shows its type, TTL and size, and opens as
the table its type deserves.

The console takes one command per line, run in order on one connection, stopping at the first that
fails. Lines starting with `#` are notes. The line under the editor explains the command being
typed. `KEYS` is refused, as are commands that turn the connection into a stream (`SUBSCRIBE`,
`PSUBSCRIBE`, `SSUBSCRIBE`, `MONITOR`, `SYNC`, `PSYNC`).

On a cluster's own connection, a command for a key on another shard is sent on to it, and the result
says which shard answered. On one shard's connection, `MOVED` is shown as returned.

## Charts

Any result with a numeric column can be charted from the **Chart** tab: **Bar**, **Horizontal
bar**, **Line**, **Area**, **Pie**, **Donut**, **Scatter** or **Histogram**. DBCanvas suggests one
from the result's columns; change any of it. Grouping, sorting and Top N apply only to the rows
already returned, and the chart header says when they are on. Charts export as SVG.

## Across members

This page works on the cluster the tab's connection belongs to, whether that is a member or a proxy
in front of it: Galera, Group Replication, a source and its replicas, Patroni, repmgr, streaming
replication, a replica set, the shards and config servers behind a `mongos`, a Valkey cluster or
Sentinel group, and an operator's pods. Tick the members to include. Members of a cluster joined by a
replication line take part when you tick them.

| Tab | Answers |
| --- | --- |
| **Run a statement** | The same statement on each member, side by side with the cells that differ marked, or merged into one result |
| **Cluster state** | Galera, replication, Group Replication, streaming, replica set or Valkey cluster state, one row per value |
| **Activity** | Every member's sessions together. Ending one ends it on its own member. |
| **Settings** | What differs, with those that are meant to differ set aside. It also reads each server's configuration file and says when a value was changed and not restarted, or set while running and not in the file. |
| **Users and grants** | Passwords are compared, never shown. MySQL's grants are read for the first 300 accounts, and the page says when there are more. |
| **The proxy's users** | The list in ProxySQL or PgBouncer against the servers' accounts. An operator's proxies are read in their pods; the page says why when one cannot be. |
| **Schema** | Every definition of a database, read as **Schema > Compare** reads two: tables with all that is on them, views, routines, types. Up to 5,000 tables. The page names what is not compared. |
| **Row counts** | Estimated or exact counts |
| **Is the data the same?** | Checksums over ranges of the primary key, down to the rows and columns that differ. MongoDB collections are compared by `dbHash`, then by document. Valkey compares one key. |

A statement runs on a new connection to each member, for reading, so the tab's transaction and
settings do not apply. One that changes data asks which member to run on; a server setting can be
changed on all ticked members.

The data check reads every member at one position: a Galera sequence number, a GTID set or a WAL
position. When writes leave no such moment, each range is read on the writer first and on the others
once they have reached it. The page says which was done. It writes nothing, pauses between ranges,
has a time limit, and reads a range that differs three times before it reports it.

**Watch** and a check can run on every member too.

**Show the queries**, here and on Schema, Checks, Find and the plan's tabs, lists the statements behind
what is shown. Each opens in a tab.

## Schema

- **Picture** draws up to 300 tables with their sizes and foreign keys; a referenced table is to the
  left of the tables that reference it. In a larger database, name a table to draw it and what
  relates to it. MongoDB declares no references, so dashed lines are guesses from field names. Save
  it as SVG or Mermaid text.
- **Notes** looks a database over for tables without a primary key, unused and duplicate indexes,
  keys running out and the like. Each says why it matters and gives the statement that would change
  it, which is never run for you.
- **Users** lists accounts and what was granted, never password hashes. **Who can do what** takes a
  table, collection or key and says for each account whether it may read or change it, and through
  which grant. **Run as another account** opens a tab as an account DBCanvas made on that node.
- **Compare** reads two databases of the same engine, on one server or two, and gives the statements
  that would make one like the other. Rows are not compared, nothing is run, and statements that
  lose data are marked. In MariaDB it covers sequences too, and in PostgreSQL types, foreign tables,
  rules, extended statistics, publications, owners, privileges, policies and whether a trigger is
  on. The notes under the result name what is not compared, such as `DEFINER` in MySQL or event
  triggers and foreign servers in PostgreSQL. A renamed table or column looks like one dropped and one added. **Save a
  snapshot** keeps a schema's definitions, without rows and with passwords masked; either side can be
  a snapshot. One saved by an earlier version is compared in what it holds.

## Checks

A check is a question with the statement that answers it: lock waits, replication, indexes, cache
use, accounts, settings that differ from the configuration file and more, for MySQL, PostgreSQL, MongoDB and Valkey. It runs on the open tab's server,
or on every member of its cluster, and only reads. Rows worth a look carry a note, and the value is always shown.

**Verified on** names versions the statement was actually run on. An error on any other version says
*Not verified here* and is not a finding.

Your own checks are YAML files in the `checks` folder of the [data folder](CONFIGURATION.md):

```yaml
title: Orders waiting too long
engine: mysql
database: shop
statement: SELECT id, TIMESTAMPDIFF(MINUTE, placed_at, NOW()) AS minutes FROM orders WHERE status = 'pending'
look:
  - when: minutes > 60
    note: "Order {id} has waited {minutes} minutes."
```

## Notebook

A notebook is a page of cells, kept with what each returned, where and when: notes, statements,
plans, charts, checks, watches and Query Runner runs. **Add to notebook** on any result, plan, check,
lock picture, comparison or schema picture adds it as it is.

**Run all** goes through the cells in order, on one session for each connection, so a transaction
begun in one cell is open in the next. It stops at the first statement that fails, and can run on
another stack, or on one other connection, to put both results side by side. Write `:name` in a query and the notebook asks for
its value. A Query Runner cell starts a saved scenario, waits for it and shows how each card did and
what it waited for; one that breaks a server on purpose is started in the Query Runner, and its run
added here.

Two people can have the same notebook open: each sees the other's saved cells within a few seconds, and
a cell both changed stays as you have it, with what the other wrote beside it.

**Health checks** notebooks come ready for MySQL, PostgreSQL, MongoDB and Valkey, and open as a copy.

Notebooks are files in `~/.dbcanvas/notebooks`, with passwords masked. The statement as you typed it
is kept encrypted on this machine only, so a copied notebook asks for the password again. Export one
as Markdown or a single HTML file: the servers and their versions, every statement with where it ran,
the settings that were read or changed, and a stack file that makes the lab again if you ask for it.
Passwords, addresses and hosts outside the stack are replaced.

## History

Every run is recorded: time, connection, statement, duration, rows and whether it worked. Runs that
differ only in their values are one statement, with its median time and trend. Search and filter it,
compare two runs, open one again, or pin it. The last 2,000 runs are kept; pinned ones stay when you
clear it. Passwords in statements are masked.

Query tabs come back after a reload with their connection, database and text, in every window. They
are kept encrypted by DBCanvas, not in the browser. Results, sessions and armed writes are not kept.

**Saved** holds queries in folders, each with a description and its parameters. **Promote to a check**
opens the check form with the query filled in.

## The Query Runner

The Explorer runs a statement once, by hand. The [Query Runner](QUERY_RUNNER.md) runs it in a loop,
with more sessions, on a clock.

**Loop it in Query Runner** shows the cards it will send, then adds them to the Query Runner's draft.
Nothing starts until you press Run there. The session's changes become the Setup, an open
transaction becomes one per run, and a whole-number parameter can change on every run. A split sends
both sessions, in the order you ran them. It is not offered for MongoDB, Valkey, ClickHouse, PMM's
databases, or a Kubernetes Service with no address outside its cluster.

A card connects as the tab's account; a scenario file has its name only.

In the other direction, a card or a statement of a run opens in a tab with its text, and offers the
card's Setup. **Plan and cost** opens a statement ready for Explain with Measure on. One that failed
opens with its error and what the server knows about it. A run in progress can be watched in Activity
or Across members, where its sessions carry their card's name.

## The other tools

**Capture in Packets** records the session's traffic at the proxy and the server, runs the statement
once, and opens [Packets](PACKETS.md) on it. You see what is recorded first. An encrypted connection
shows sizes and times only, so the dialog offers one without encryption; it replaces the session and
says what that loses.

**Send to…** also opens the server's log at that time, the statement in PMM Query Analytics, and a
table in Data Generator or Benchmark, filled in and not started. From Activity or a waiting
statement you can take a core of a stuck server. **Keep or send** puts a lock wait, a plan, a
comparison or an error in a notebook, an investigation or the Scratchboard.

**Open in Explorer** stands beside a statement in Log Summary, Stalk Summary, Core dump, Packets,
MongoDB Diagnosis, a node's Activity and Investigations. It opens a tab on the server the statement
came from; nothing runs. A line says where it is from and whether the text is cut or a password is
masked. Placeholders become `:p1`, `:p2`, with the values that were sent when they are known. If the
server is gone, or the source is an uploaded file, pick a running server of the same engine there.

## Command line

```sh
dbcanvas query STACK NODE 'SELECT …' [--all-members] [--watch SECONDS] [--md|--json]
dbcanvas check STACK NODE [NAME]
dbcanvas members STACK CLUSTER settings|state|users|schema
dbcanvas notebook ls
dbcanvas notebook run FILE|NAME [--stack STACK] [-o FILE]
```

With `--watch`, a number that changes is followed by its change per second. `notebook run` exits 0 when every cell ran, 1 when one failed and 2 when it could not run. See
[The `dbcanvas` command](CLI.md).

## Kubernetes clusters

Databases created by an operator inside a K3D frame appear under **Kubernetes operators**, one
entry per Service:

```
Kubernetes operators
├─ k3d-01 · pgBouncer      ★  LoadBalancer 172.20.255.238:5432
├─ k3d-01 · primary           ClusterIP — read through its pod
└─ k3d-01 · replicas          ClusterIP — read through its pod
```

Supported operators: Percona Operator for MySQL (PXC and Percona Server), Percona Operator for
MongoDB, Percona Operator for PostgreSQL, CloudNativePG and Crunchy Postgres for Kubernetes.
Services, pods and credentials are read from the cluster (refreshed at most every 20 seconds);
credentials come from the operator's own Secrets. **Show it in States** opens the Service in [Kubernetes
States](KUBERNETES_STATES.md), with the pods behind it and why one of them does not serve.

> [!NOTE]
> Endpoints have been verified on live Percona Operator for PostgreSQL clusters. For the other
> operators, a Service or Secret named differently in some operator version can leave an
> endpoint missing or failing.

How each Service type is reached:

| Service type | How |
| --- | --- |
| **LoadBalancer** | Connected directly — its address is on the stack's network. |
| **NodePort** | Connected at a k3s node's address. |
| **ClusterIP** | No outside address, so the database's own client runs inside one of its pods (`kubectl exec`). The entry says so. |

The `kubectl exec` route takes roughly 100 ms per statement and cannot cancel a running query.

Which tools can use them:

| Tool | LoadBalancer / NodePort | ClusterIP only |
| --- | --- | --- |
| **Database Explorer** | Yes | Yes |
| **Data Generator** | PostgreSQL primary, MongoDB, and MySQL through HAProxy, ProxySQL or MySQL Router | PostgreSQL primary |
| **Query Runner** | Yes | No — use Expose for tools |
| **Benchmark** | Yes | No — use Expose for tools |

A MySQL cluster's replica Services and its individual pods are not offered to the Data Generator.

### Expose for tools

To give a ClusterIP database an address the Query Runner and Benchmark can use, press **Expose
for tools** on its entry in the tree. DBCanvas adds a Service named `<service>-dbcanvas` next to
the operator's, with the same selector and port — a LoadBalancer, or a NodePort when the
cluster's eight LoadBalancer addresses are used up. The operator's own objects are not changed.

**Exposed — remove** deletes that Service again. Only Services DBCanvas created can be removed
this way.

A Service without a selector (how the PostgreSQL operators publish the primary) cannot be
exposed. Expose another tier, such as the pooler or the replicas, or change the Service type in
the frame's settings and redeploy.

## PMM Server

A PMM Server node shows two of PMM's internal databases:

| Entry | Contents |
| --- | --- |
| **PostgreSQL — PMM Internal** | PMM's inventory (nodes, services, agents, settings) and the `grafana` database (dashboards, users, data sources) |
| **ClickHouse — PMM Query Analytics** | The QAN store; `pmm.metrics` holds every collected query digest with its per-minute metrics |

Both are marked **(read only)** and carry this warning:

> These databases are used internally by PMM. DBCanvas exposes them for inspection and
> troubleshooting. Modifying PMM internal data may corrupt or break the PMM installation.

They listen only on loopback inside the PMM container, so DBCanvas runs the clients inside the
container. Writes are refused by the databases themselves: PostgreSQL statements run in a
read-only transaction (SQLSTATE 25006 on a write), and ClickHouse queries run in read-only mode
(error 164, `READONLY`). DBCanvas also refuses write statements before sending them
(`REFUSED: DROP is not allowed on a read-only connection`) and runs only one statement at a time
on a read-only connection.

### Writing to PMM's databases

Both of these are needed:

1. Turn on **Settings → Writes to internal databases** (off by default; takes
   effect on the next query).
2. You press **Arm writes…** on the query tab's banner and confirm.

While armed, the banner is red, results are badged **ran with writes armed**, and row editing
works on tables with a usable key. **Disarm** ends it; changing the tab's connection also
disarms. Disarm and turn the setting off when you are done — edited PMM data can break PMM's
dashboards.

## Security

- Credentials stay on the server. No request or response carries a host, user or password.
- Every request is re-authorized against the stack's current state and your access to it.
- Results are capped and queries time out.
- A statement that ends another session follows the same rules as a write.
- The statements the Explorer sends of its own carry the comment `dbcanvas-dex`, and are left out of
  its lists.
- Row editing requires an exact row identity, checked on the server.
- PMM's databases are read-only at the database; writing needs the setting and an armed tab.

## TLS

For a node deployed with a certificate, the connection is verified against the stack's own CA
without checking the hostname (PostgreSQL calls this `verify-ca`), because DBCanvas connects by
IP address. A certificate not issued by the stack's CA is rejected. Nodes without a certificate
use encryption when the server offers it.

## Known limitations

- PostgreSQL DDL is rebuilt from the catalogue, not the original statement.
- MongoDB does not name who holds a lock. The holder shown is worked out from the locks each
  operation has.
- An index cannot be tried on MySQL before 8.0, which has no hidden index, or on MongoDB, whose
  planner never uses a hidden one.
- Query Analytics on a server that PMM reads by its slow log holds only statements slower than
  `long_query_time`.
- A shard's member of a cluster deployed before this version cannot be opened directly when none of
  DBCanvas's accounts is on it. Use the `mongos`.
- Packets, Log Summary and Core dump are not offered for Kubernetes pods.
- A ClusterIP Service holds no session, so it has no waiting panel, Cancel or "who answered". Use
  **Expose for tools** on it.
- Behind an operator's ProxySQL the hostgroup and rule are read from its pods, with the `proxyadmin`
  account of the operator's Secret.
- Before ProxySQL 3.0.3 the Query Runner and Benchmark cannot use its PostgreSQL port, which knows no
  prepared statements there. The Explorer and the Data Generator can.
- ClickHouse row estimates are zero for a table that has never been written to.
- On a connection that runs the client inside the container (PMM, Kubernetes ClusterIP),
  cancelling stops the client process; on Kubernetes ClusterIP endpoints, Cancel is not offered.
