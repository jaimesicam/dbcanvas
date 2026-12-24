# Benchmark

The **Benchmark** page loads a test dataset into a database and drives it with a workload,
reporting throughput and latency. It can also run a CRUD mix against one of your own tables or
collections. Open **Benchmark** from the rail's **Data tools** menu, or at `#benchmark`.

![An OLTP benchmark mid-run, with live throughput and per-statement latency](screenshots/benchmark.png)

## Run a benchmark

1. Pick a **Server** — any running MySQL-family, PostgreSQL-family or MongoDB node you can
   access (see [Targets](#targets)).
2. Set the **Database**. **Create it if missing** (on by default) creates the database when it does not exist.
3. Pick a **Workload**.
4. Set **Scale**, **Threads**, **Duration (s)** and **Warmup (s)**.
5. Press **Run benchmark**. **Stop** ends the run early and keeps what was measured.

A run goes through four phases: load the dataset (or reuse it), warm up, measure, clean up.

## Workloads

| Workload | What it runs | Headline metric |
| --- | --- | --- |
| **OLTP** | Short mixed transactions, about 70% reads / 30% writes: point reads, a range read, an update, an insert and a delete. | TPS |
| **OLAP** | One analytical query per iteration: revenue by category, monthly revenue, top customers, average order value by country and segment, top products in a recent window. | QPS |
| **Read-Write** | Write-heavy transactions: an order insert, updates, a delete and a couple of reads. | TPS |
| **Read-Only** | Point and range reads only. Safe against a replica. | QPS |
| **CRUD** | Inserts, updates, deletes and selects against an **existing** table or collection, in the proportions you set. | TPS |
| **Vector** | k-nearest-neighbour searches on an HNSW vector index, with an optional share of inserts. Percona Server for MySQL 9.7.4-4 or newer only. | TPS, and recall@k |

## The dataset

The OLTP, OLAP, Read-Write and Read-Only workloads use a generated e-commerce dataset. Everything
the benchmark creates starts with `bench_`.

- **MySQL and PostgreSQL:** a star schema — `bench_customer`, `bench_product`, `bench_order`,
  `bench_order_item`, plus `bench_meta`. Foreign keys are enforced (order → customer, order item →
  order with `ON DELETE CASCADE`, order item → product).
- **MongoDB:** collections `bench_customers`, `bench_products`, `bench_orders` and `bench_meta`.
  Each order embeds its line items and the customer and product fields the analytical queries need,
  so every aggregation runs on one collection. Operations are single-document (no multi-document
  transactions).

**Scale 1** is about 10,000 customers, 1,000 products, 100,000 orders and about 250,000 order items (one to four per order).

## Vector search

The **Vector** workload measures vector search on Percona Server for MySQL 9.7.4-4 or newer, where
InnoDB has HNSW vector indexes (a tech preview in that release). It is offered for MySQL-family
servers, and a run on a server without vector indexes stops at once and says so.

The run loads `bench_vector` (a `BIGINT UNSIGNED` key, a cluster number and a `VECTOR(N) NOT NULL`
column) with **Scale** × 10,000 embeddings, then builds the index once the rows are in
(`CREATE VECTOR INDEX … TYPE hnsw (metric = …)`, with the server's default `M` and
`ef_construction`) and runs `ANALYZE TABLE`, which the optimizer needs before it picks the index.
The embeddings are scattered around a few dozen centres, as real embeddings are, and each search
asks for the neighbours of a new point drawn the same way:

```sql
SELECT id FROM bench_vector ORDER BY DISTANCE(embedding, TO_VECTOR(?), 'COSINE') LIMIT 10
```

| Field | Meaning | Default |
| --- | --- | --- |
| **Dimensions** | The length of each embedding, `N` in `VECTOR(N)` (2 to 2048). | 128 |
| **Metric** | The index's metric, and the one the searches use: **cosine** or **euclidean**. | cosine |
| **k (neighbours)** | The `LIMIT` of each search (1 to 100). | 10 |
| **ef_search** | `innodb_hnsw_ef_search` for the run's sessions: higher finds more of the true neighbours and costs time. **0** keeps the server's value. | 0 |
| **Inserts (%)** | The share of operations that insert a new vector instead of searching. | 0 |

The statement table shows `vector_knn` and `vector_insert`. The result adds:

- **Index used**: whether `EXPLAIN FORMAT=TREE` showed *Vector index search* before the run. If it
  did not, the run measured exact search over the whole table, and the page says so.
- **Recall@k**: after the measured window, 20 searches are run both ways, through the index and
  as exact search (`IGNORE INDEX`), and recall is the share of the true *k* nearest the index
  returned. An HNSW index is approximate; raising **ef_search** raises recall.

**Keep data after run** keeps `bench_vector` and `bench_vector_meta`, and a later run reuses them
when the scale, seed, dimensions and metric match. The workload's own tables never touch the
`bench_*` star schema.

## CRUD on your own table

Choosing **CRUD** replaces the dataset options with:

| Field | Meaning |
| --- | --- |
| **Table** / **Collection** | The existing table or collection to run against. Rows or documents are added and removed. |
| **Operation weights** | Relative weights for insert, update, delete and select (default 25 each). |
| **Filter columns** / **Filter fields** | Update, delete and select match on a random subset of these. Default: the primary key (`_id` on MongoDB). A table with no primary key needs at least one picked. |

CRUD never creates the database, never loads data and never drops your table.

## Options

| Option | Meaning | Default | Limit |
| --- | --- | --- | --- |
| **Server** | The node to benchmark. | — | — |
| **Database** | Where the `bench_*` objects (or your CRUD table) live. **Create it if missing** creates the database when it does not exist. | `dbcanvas_bench` | letters, digits, underscore |
| **Workload** | See [Workloads](#workloads). | OLTP | — |
| **Scale** | Dataset size factor (not shown for CRUD); 10,000 vectors each for **Vector**. | 1 | 50 |
| **Threads** | Concurrent workers. | 8 | 128 |
| **Duration (s)** | Length of the measured phase. | 30 | 3600 |
| **Warmup (s)** | Unmeasured run before recording starts. | 5 | 600 |
| **Keep data after run** | See below (not shown for CRUD). | off | — |
| **Seed (0 = random)** | Fixes the generated data and the access pattern. | 0 | — |

**Keep data after run**

- **Off:** the dataset is loaded fresh and the `bench_*` objects are dropped afterwards.
- **On:** the `bench_*` objects are left in place. A later run that also has it on, at the same
  scale and seed, reuses them and skips the load.

The database itself is never dropped.

## Results

While a run is active the page shows the headline metric (TPS or QPS), transaction and query
counts, elapsed time, transaction latency p50/p95/p99, and a per-operation table (count, errors,
avg/p95/p99 ms), with a chart of the headline metric for each second of the measured window.

Every finished run is kept under **History**, across reloads and restarts, with the stack and
server it ran on: the 200 newest are kept. When the list holds runs from more than one stack, it
can be narrowed to one; it starts on the stack of the node you are working on. Tick two runs to
compare them: each figure side by side, with how it moved (▲ better, ▼ worse, = about the same),
and both runs' throughput on one chart, second by second from their start.

## Targets

| Engine | Nodes offered |
| --- | --- |
| MySQL family | Percona Server, PXC, InnoDB Cluster / GR, MySQL Community, MariaDB — standalone or clustered |
| PostgreSQL family | PostgreSQL, Patroni, repmgr, PostgreSQL Replication, Spock |
| MongoDB | PSMDB or MDB standalone, replica set members, and the **mongos** router of a sharded cluster (config servers and shard members are not offered) |

Also offered:

- **All-in-One instances**, listed as `<node> / <instance>` — see [All in One](ALL_IN_ONE.md).
- **Databases deployed by an operator in a K3D frame**, when they have a LoadBalancer or NodePort
  Service. A ClusterIP-only database is not listed; use **Expose for tools** in the
  [Database Explorer](DATABASE_EXPLORER.md#expose-for-tools) to give it an address.
- **Proxies in front of a MySQL or PostgreSQL cluster** — an HAProxy write port, ProxySQL's
  client port, a PgBouncer pool, a MySQL Router port — marked **proxy** in the picker. The load
  then goes through the proxy, which is how an application would see the cluster. HAProxy's read
  port is left out, because a run loads its data before it measures anything, and **CRUD** is not
  offered through a proxy: it reads the table's layout from a database node.

Nodes that run as [virtual machines](VM_NODES.md) work like container nodes.

It lists the nodes in your stacks. The **Server** picker is the one every tool uses: it starts on
the node you picked last in any of them (see [Working with nodes](STACKS.md#the-node-you-are-working-on)).

## Notes

- The run connects as the node's admin account: `admin` on MySQL and MongoDB, the superuser on
  PostgreSQL. Through a proxy it uses the account the [Database Explorer](DATABASE_EXPLORER.md)
  opens that proxy with: the cluster's admin account through HAProxy, PgBouncer and MySQL Router,
  the application account ProxySQL lets through.
- Only `bench_`-prefixed objects are created or dropped, so the benchmark can share a database
  with other tables.
- On a MongoDB replica set, pick the primary for any workload that writes.
