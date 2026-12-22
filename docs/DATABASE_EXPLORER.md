# Database Explorer

A database client in the browser for the databases your stacks deployed. Browse schemas,
collections and keys; run SQL, MongoDB queries and Valkey commands on a session you keep; see
what a statement waits for; read a whole cluster as one thing. There is nothing to configure:
DBCanvas already knows every node's address and credentials, and no port has to be published to
your host.

Open **Database Explorer** from the rail, or at `#database-explorer`.

![The Database Explorer — every database on the canvas in one tree, with an editor and results beside it](screenshots/database-explorer.png)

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
| **PostgreSQL** | Standalone, Patroni, repmgr, PostgreSQL Replication and Spock nodes; HAProxy in front of a cluster; a PgBouncer pool |
| **MongoDB** | Standalones, a replica set as a whole and each member, a sharded cluster through `mongos` |
| **Valkey** | Standalones, a cluster as a whole, and each of its shards |
| **PMM Server** | PMM's internal PostgreSQL and its ClickHouse Query Analytics store, read-only — see [PMM Server](#pmm-server) |
| **Kubernetes operators** | Databases created by an operator in a K3D frame — see [Kubernetes clusters](#kubernetes-clusters) |

All-in-One nodes list each database instance inside them separately. Nodes that run as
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
and marks where an error points. **Completion** opens as you type or with `Ctrl+Space`: databases,
tables, columns (after an alias too), functions, keywords, `@@` variables and status names, read
from the server and kept for five minutes. Hover a name for what it is; `⌘`-click a table to open
it. Press Escape and then Tab to leave the editor with the keyboard.

**Parameters.** Write `:name` where a value goes and give the value above the result. Numbers go in
as they are and text is quoted; pick a type to change that, or **List** for `IN (:ids)`. Strings,
comments and `::casts` are left alone.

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
| A node, HAProxy, MySQL Router | One connection on one server |
| ProxySQL | One client connection. Outside a transaction its rules can send each statement to a different member, so temporary tables and variables may not be there for the next one. |
| PgBouncer | One client connection. With transaction pooling each transaction can run on a different server connection. |
| PMM's databases, a ClusterIP Service, ClickHouse | Not possible. Each run is a connection of its own, and the bar says why. |

**Split** puts two sessions side by side, on the same server or two members, with one list of what
ran in which order. It is enough to make a lock wait, a deadlock or a phantom read by hand.

**Who answered.** Through a proxy, a set or a Valkey cluster, the result names the server that
answered and how far behind it is, when that is known. Through ProxySQL and PgBouncer the Explorer
asks right after the statement; outside a transaction that question may go to another server, so
the answer says "probably".

## What a statement waits for

When a statement takes longer than about a second, a second connection reads its state once a
second, and the result area shows it: the row or lock it wants, the session that holds it, what
that session ran last, and which time limit ends the wait first. **End the session that holds it**
asks first. **Reproduce in Query Runner** sends both statements there as two cards. Afterwards the
result says how much of the time went on waiting.

An error comes with what the server knows about it: both sides of a deadlock, who held the lock,
the row that is already there, the missing parent row, where writes go, the account's grants.

Some details need server settings. Without `performance_schema` (off by default in MariaDB),
metadata locks and an idle session's last statement are not known, and the progress of an `ALTER`
on MySQL needs the `events_stages_current` consumer. The panel says so.

**Activity** shows the same for the whole server, read every two seconds while the page is open:
who blocks whom, open transactions and what they hold back, sessions, and schema changes. Sessions
that belong to an Explorer tab or a Query Runner card are marked. Ending one is confirmed, recorded
in the stack's history, and refused on a read-only connection.

## Cost, repeats and plans

- **Measure** gives each run a **Cost** view, starting with a line such as *Read 855,214 rows to
  return 11*. MySQL figures come from the session's counters; page counts are for the whole server.
  PostgreSQL takes pages and WAL from `pg_stat_statements` when it is installed. MongoDB runs the
  operation a second time to measure it.
- **Repeat** runs a statement up to 1,000 times or 60 seconds and gives the first run, fastest,
  median, p95 and slowest. A write asks first.
- **Watch** reruns a read every few seconds and shows what changed and how fast. It stops at its
  time limit or when the page is hidden.
- **Run and measure**, on the Explain tab, runs the statement and shows expected and found rows for
  each step. A write is confirmed first and rolled back; sequence and `AUTO_INCREMENT` values are
  not given back.
- **Compare** puts two kept plans side by side.
- **Try an index** shows the plan with and without it, then removes the index. PostgreSQL uses
  HypoPG when it is installed, or a transaction that is rolled back; MySQL 8 an invisible index;
  MariaDB 10.6 and later an ignored one. On a Galera cluster it is built on every member and writes
  wait while it is.

Before an `UPDATE` or `DELETE` runs, a line says how many rows its plan expects to touch. **Try it
in a transaction** runs it, shows up to 20 of its rows before and after, and waits for **Commit** or
**Roll back**. The rows stay locked meanwhile.

## Browse a table

Click a table to open it in a tab. The first 500 rows load in **Results**, with the `SELECT`
in the editor.

| Tab | Shows |
| --- | --- |
| **Overview** | Estimated row count (marked `~`), size, primary key, engine, owner, foreign keys, constraints, triggers |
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

- **Copy** gives the vertical text exactly as `mysql \G` or `psql \x` prints it, or CSV, TSV, JSON,
  a Markdown table, `INSERT` statements or an `IN` list.
- **Next rows** reads past the limit. A table is read in the order of its key; any other statement
  is run again, so give it an `ORDER BY`.
- **Download → Every row, past the limit** streams the whole result to a CSV, JSON or SQL file.
- **Where** and sorting can run on the server, or only on the rows here.
- **Pin** keeps a result beside the next one, and compares the two by key.
- `NULL` shows as `∅`; an empty string shows as nothing. Binary values show as hex, large integers
  keep every digit, and times are written as the client writes them.
- A MySQL `VECTOR` value shows as its elements, `[0.1,0.2,0.3]`: the text `TO_VECTOR()` reads.
- **Send to…** takes a result to the Scratchboard, an investigation, Packets, Log Summary, PMM and
  other tools, on the same server.

## Edit data

A row can be edited only when it can be identified exactly: the table has a primary key, or a
unique index on non-nullable columns. Otherwise the grid says why.

Double-click a cell to change it, delete rows, add one, or paste rows from a spreadsheet. Changes
are **staged**: nothing is written until you review the statements and apply them, all in one
transaction. If one change does not find exactly its one row, none is kept. If the tab has a
transaction open, they join it and are kept when you commit.

| Engine | Editing |
| --- | --- |
| **MySQL, PostgreSQL** | Staged edits, as above. A MySQL `VECTOR` column is edited as its text and written with `TO_VECTOR()`. |
| **MongoDB** | Insert, replace and delete documents by `_id`, one at a time. |
| **Valkey** | Set a string, set a hash field, push or replace a list element, add or remove a set member, add a sorted-set member with a score, set or clear a TTL, delete a key. |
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

**Stages** runs an aggregation up to each stage and shows the count and a sample after it. It never
runs `$out` or `$merge`. **Documents** shows a result as a collapsible tree, and **Results** as a
table with the top-level fields as columns. A collection's columns are inferred from a sample of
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
in front of it. Tick the members to include.

| Tab | Answers |
| --- | --- |
| **Run a statement** | The same statement on each member, side by side with the cells that differ marked, or merged into one result |
| **Cluster state** | Galera, replication, Group Replication, streaming, replica set or Valkey cluster state, one row per value |
| **Settings** | What differs. Settings that are meant to differ are set aside. |
| **Users and grants** | Passwords are compared, never shown |
| **Schema**, **Row counts** | Tables missing or different, estimated or exact counts |
| **Is the data the same?** | Checksums over ranges of the primary key (MySQL and PostgreSQL), down to the rows and columns that differ |

A statement runs on a new connection to each member, for reading, so the tab's transaction and
settings do not apply. One that changes data asks which member to run on; a server setting can be
changed on all ticked members. The data check writes nothing, reads the whole table with pauses and
a time limit, and reads a range that differs three times before it reports it. The page says
whether writes went on meanwhile.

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
  lose data are marked. A renamed table or column looks like one dropped and one added.

## Checks

A check is a question with the statement that answers it: lock waits, replication, indexes, cache
use, accounts and more, for MySQL, PostgreSQL, MongoDB and Valkey. It runs on the open tab's server
and only reads. Rows worth a look carry a note, and the value is always shown.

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

A notebook is a page of cells: notes, statements, charts, checks and Query Runner runs, kept with
what each returned, where and when. **Add to notebook** over a result adds a cell. Statements run in
order, each connection on one session, so a transaction begun in one cell is open in the next.
**Run all** stops at the first cell that fails, and can run on another stack to put both results side
by side.

Notebooks are files in `~/.dbcanvas/notebooks`, with passwords masked. The statement as you typed it
is kept encrypted on this machine only, so a copied notebook asks for the password again. Export one
as Markdown or a single HTML file: passwords, addresses and hosts outside the stack are replaced.

## History

Every run is recorded: time, connection, statement, duration, rows and whether it worked. Runs that
differ only in their values are one statement, with its median time and trend. Search and filter it,
compare two runs, open one again, or pin it. The last 2,000 runs are kept; pinned ones stay when you
clear it. Passwords in statements are masked.

Query tabs come back after a reload with their connection, database and text. They are kept
encrypted by DBCanvas, not in the browser. Results, sessions and armed writes are not kept.

## The Query Runner

The Explorer runs a statement once, by hand. The [Query Runner](QUERY_RUNNER.md) runs it in a loop,
with more sessions, on a clock.

**Loop it in Query Runner** shows the cards it will send, then adds them to the Query Runner's draft.
Nothing starts until you press Run there. The session's changes become the Setup, an open
transaction becomes one per run, and a whole-number parameter can change on every run. A split sends
both sessions, in the order you ran them. It is not offered for MongoDB, Valkey, ClickHouse, PMM's
databases, or a Kubernetes Service with no address outside its cluster.

In the other direction, **Open in Database Explorer** on a card, or on a statement of a run, opens a
tab with the text and offers the card's Setup. It is not run.

## Command line

```sh
dbcanvas query STACK NODE 'SELECT …' [--all-members] [--watch SECONDS] [--md|--json]
dbcanvas check STACK NODE [NAME]
dbcanvas members STACK CLUSTER settings|state|users|schema
dbcanvas notebook ls
dbcanvas notebook run FILE|NAME [--stack STACK] [-o FILE]
```

`notebook run` exits 0 when every cell ran, 1 when one failed and 2 when it could not run. See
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
credentials come from the operator's own Secrets.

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
| **Data Generator** | PostgreSQL primary and MongoDB | PostgreSQL primary |
| **Query Runner** | Yes | No — use Expose for tools |
| **Benchmark** | Yes | No — use Expose for tools |

MySQL clusters inside Kubernetes are not offered to the Data Generator.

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
- The editor has one caret: no multiple cursors.
- Next rows runs a statement again unless it is a table with a key, as MySQL has no cursor to hold.
- Across members does not open config servers or pods, and compares the rows of MySQL and PostgreSQL
  only.
- MongoDB does not say who holds a lock, so sessions with an open transaction are listed as possible
  holders.
- Checks and accounts for sharded MongoDB clusters have not been run on one yet.
- ClickHouse row estimates are zero for a table that has never been written to.
- On a connection that runs the client inside the container (PMM, Kubernetes ClusterIP),
  cancelling stops the client process; on Kubernetes ClusterIP endpoints, Cancel is not offered.
