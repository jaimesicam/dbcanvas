# Stacks
A stack is a topology you draw on a canvas and deploy as real nodes — Docker containers. Add nodes and cluster **frames**, connect them, give the stack a **TTL**
(time to live), and deploy. Every deployed node gets a management panel with a web terminal,
credentials, certificates, users and backups.

> [!IMPORTANT]
> Stacks are **disposable lab infrastructure**, built for fast setup rather than durability or
> security, and meant to be torn down. Do not deploy production infrastructure with DBCanvas.

![The stack list — every stack, its lifetime and its state](screenshots/stacks-list.png)

New to DBCanvas? [Getting started](GETTING_STARTED.md) walks through install, first stack,
deploy and connect. This page is the reference behind it.

## The Stacks page
DBCanvas opens on **Stacks** (`#stacks`). The summary line counts the running stacks, their nodes,
those that need attention and the drafts. **New stack** starts one, empty or from a template;
**Import stack file** reads a stack file (YAML or JSON, as `dbcanvas up -f` takes) and asks
before it replaces the design of a stack of the same name.

A stack's **lifetime** (TTL) is picked when it is created: 2, 4, 8 or 24 hours, 2 weeks or 30
days, or **Custom…** for any lifetime from 30 minutes to 30 days, typed as `6h`, `90m`, `3d` or
`2w`. Every stack expires. The canvas's lifetime chip extends it by one of those, or by a custom
lifetime typed in its menu, never further than 30 days from now.

Each row is one stack:

| Column | What it shows |
| --- | --- |
| **Stack** | A status dot (it pulses while every node is up), the name, a status pill (*Running*, *n/m running*, *n issues*, *Draft*, *Expired*), what is on it and its labels (click the pencil to edit them) |
| **Engines** | A tile per product on it |
| **Nodes** | Running of total, and how many failed |
| **Load · 1h** | Summed CPU over the last hour, from the history sampler (a dash when it is off or the stack is not running) |
| **Expires** | A ring of the lifetime left and the time; amber under a quarter |

The row's button is the one action that fits: **Open**, **Investigate** (open alerts or failed
nodes), **Deploy** (a draft), **Extend** (by 2 hours, under a quarter of its lifetime left) or
**Design** (an empty draft). An expired stack has no button; its **⋯** has **Redeploy**, which builds it
again from its design, without its old data. **⋯** has Open, Extend by 2 or 24 hours, **Export stack file** and
**Delete…** (asked first). Tick rows to extend or delete several at once. While the pointer is over
the list its rows keep their places — an extended stack moves in the expiry order only once the
pointer leaves — so the next click lands on the stack you meant.

Filter by name, engine or label, or with the chips: **All**, **Running**, **Drafts**, **Needs
attention**, **Expiring soon**. **List** and **Cards** switch the layout (kept per browser). Under the
list, **This machine** shows the containers' CPU and memory against the Docker host, and the disk the
data folder is on. **Start from a template** shows every template, the built-in ones first and then
those saved here (marked *saved*); click one to start a stack from it. **Manage templates** imports,
exports and deletes them.

The side column lists what **needs attention** (open alerts and failed nodes, each with
**Investigate**) and **Recent activity** (the latest notifications; one about a stack opens it).

## Build and deploy a stack

1. **Start with the Intranet, or with any node.** Every stack has one Intranet: it provides the
   stack's DNS, a certificate authority (CA) every node trusts, OpenLDAP, mail (Roundcube webmail)
   and a Squid proxy that caches package downloads. Add it from **Core → Intranet**, or add another
   node first and the Intranet is added with it.
2. **Add nodes.** Right-click empty canvas (or press **A**) and the add menu opens, ready for
   typing. It starts with **Suggested for this stack** — two or three entries, each with the reason
   this stack wants it (ProxySQL when replication clusters have no proxy, Orchestrator for their
   failover, PMM for their metrics) — then the lanes with how much each has to offer: Access &
   Infra, Identity & Secrets, Data, Storage & Backup, Observability, then Proxies & HA and Apps &
   test workloads. Entries a
   stack holds once that are already placed fold into one **N on the canvas already** line.
   Right-clicking inside a lane opens that lane directly. **Data** asks for the engine first
   (MySQL family, MongoDB, PostgreSQL, Valkey, Kubernetes, All in One), then its topology and
   distribution, the number of nodes and the version, with defaults matching what the stack already
   has ("Matches psrepl-00"), a one-line preview, **Add to canvas** (↵) and **More options** (adds
   it and opens its settings). **Add again: like psrepl-00** adds another of the last database
   cluster, the same size and version. Typing searches everything, templates too, as one flat list
   with each result's path (*Data › MySQL family › Galera*); a result's description shows on the
   highlighted row; ↵ adds it with defaults and → opens its options. Simulators and demos are under
   **Apps & test workloads**. The **Infrastructure Library** column on the left has the same
   catalog, with a search box and what you used recently; to hide it, set **Settings → Adding
   nodes** to *Canvas menu*.
3. **Add clusters.** A cluster is a **frame**: a dashed box that owns its members. The frame's
   panel sets what is true of the whole cluster (name, version, replication mode); each member's
   panel sets what is true of that node.
4. **Connect nodes.** Drag from one node's port to another's. An **association line** (no
   arrow) relates two things — a ProxySQL fronting a cluster, a simulator driving a database. A
   **replication link** (with an arrow) between two cluster members, or between two Kubernetes
   frames, sets up cross-cluster replication from source to replica; a head at each end means
   bidirectional. Between two Patroni frames, or two K3D frames running the Percona Operator for
   PostgreSQL, the link makes the frame the arrow points at a
   [standby cluster](#patroni-standby-cluster). Monitoring (PMM), backup targets, directories and key stores are picked from
   fields in the database's own panel.
5. **Set options** in the side panel on the right, on its **Settings** tab. Every field has a **?** that says
   what it does and when to change it.
6. Click **Validate** — a dry run that reports missing links, impossible topologies and host-port
   clashes without building anything. The results are listed at the top of the side panel; click
   one to select the node, cluster or connection it is about, which the canvas brings into view
   and outlines. A result about the whole stack has nothing to show and is plain text.
7. Click **Deploy**. Nodes are provisioned in dependency order, with every step in the deployment
   console. A node that fails leaves the others running so you can get into it and look.

**Missing images.** A node image that is not on the Docker host is pulled at deploy from the image
registry (`imageRegistry` in `~/.dbcanvas/config.yaml`, default `ghcr.io/jaimesicam`). When one is
missing, Validate says so and offers a **Build** button under the error. The demo applications
build only from a DBCanvas source checkout, with `make <name>-image` (for example
`make stocksim-image`).

## What you can put on the canvas

### Operating systems

| Node | OS choices |
| --- | --- |
| Percona products (PXC, Percona Server, PSMDB, PostgreSQL, Patroni, repmgr, PostgreSQL Replication, Valkey, ProxySQL, HAProxy, PgBouncer, Orchestrator), MariaDB, MySQL Community, All in One | Oracle Linux 8, 9, 10; Ubuntu 22.04, 24.04 — only those the installed version catalog has packages for |
| Spock | Oracle Linux 8, 9, 10 |
| Linux Client | Oracle Linux 8, 9, 10; Ubuntu 22.04, 24.04; Debian 12, 13; CentOS 7 with `EOL=on` |
| Intranet, OpenBao | Oracle Linux 9 |
| Samba AD DC, VNC, Repository, Kubeadm Cluster | Ubuntu 24.04 |
| PMM, Keycloak, SeaweedFS, Ceph, MClusterAdmin, simulators | A fixed container image; no OS choice |

Debian is for the Linux Client only; Validate rejects it on any
other node. A Debian or CentOS 7 Linux Client runs in a container, never as a virtual machine.
The version pickers list what the version catalogue records for each OS;
`dbcanvas versions update` downloads a newer catalogue.

### Library at a glance

| Category | Entries |
| --- | --- |
| Core | Intranet |
| All in One | All in One |
| MySQL (Percona) | PXC · Percona Server · Percona Server Replication · Percona Server InnoDB / GR |
| MySQL (Community) | MySQL · MySQL Replication · MySQL InnoDB / GR |
| MariaDB | MariaDB · MariaDB Replication · MariaDB Galera |
| MongoDB (Percona) | PSMDB Sharded · PSMDB Replica Set · PSMDB |
| MongoDB (Community) | MDB Sharded · MDB Replica Set · MDB |
| MongoDB Tools | MClusterAdmin |
| PostgreSQL (Percona) | PostgreSQL · Patroni Cluster · PostgreSQL Replication |
| PostgreSQL (PGDG) | PostgreSQL (PGDG) · Patroni Cluster (PGDG) · PostgreSQL Replication (PGDG) · repmgr Cluster · Spock Cluster |
| Valkey | Valkey Cluster · Valkey Sentinel · Valkey |
| Kubernetes | K3D Cluster · Kubeadm Cluster |
| Proxies & HA | ProxySQL · ProxySQL Cluster · HAProxy · PgBouncer · Orchestrator |
| Monitoring | PMM 3 · PMM 2 (`EOL=on` only) |
| Identity & Secrets | Samba AD DC · Keycloak · OpenBao |
| Storage & Clients | SeaweedFS · Ceph · VNC · Linux Client · Repository |
| App Simulators | Stock Market Sim · Performance Sim · Pager Panic · Cluster Cadet |

One per stack: Intranet, Samba AD DC, Keycloak, OpenBao and VNC.

### MySQL (Percona)

| Type | What you get | Members |
| --- | --- | --- |
| **PXC** | Percona XtraDB Cluster: synchronous multi-writer replication. Members can be data nodes or `garbd` arbitrators. | 1–9, default 3 |
| **Percona Server** | A standalone server, 5.7 / 8.0 / 8.4 / 9.7. | — |
| **Percona Server Replication** | Async or semi-sync replication: one primary, read-only secondaries. Can be watched by an Orchestrator node. | 2–9, default 3 |
| **Percona Server InnoDB / GR** | Group Replication, as an InnoDB Cluster (MySQL Shell) or raw GR, with optional MySQL Router on every member. | 1–9, default 3 |

Options shared by these: GTIDs, PMM monitoring, an Intranet-CA certificate, XtraBackup to
SeaweedFS, LDAP and Keycloak sign-in (below), OpenBao encryption (below), MySQL tools (below),
InnoDB and binary log settings (below) and resource limits.

### MySQL (Community) and MariaDB

| Type | What you get | Members |
| --- | --- | --- |
| **MySQL** | Oracle's MySQL Community from repo.mysql.com, 8.0 / 8.4 / 9.7. | — |
| **MySQL Replication** | Async or semi-sync replication. Can be watched by an Orchestrator node, and fronted by ProxySQL or HAProxy. | 2–9, default 3 |
| **MySQL InnoDB / GR** | Group Replication, as InnoDB Cluster (MySQL Shell + MySQL Router) or raw GR. | 3–9, default 3 |
| **MariaDB** | MariaDB from mariadb.org, 10.6 / 10.11 / 11.4 / 11.8 / 12.3 / 13.0 / 13.1 / 13.2. | — |
| **MariaDB Replication** | Async or semi-sync replication using MariaDB GTIDs. Can be watched by an Orchestrator node. | 2–9, default 3 |
| **MariaDB Galera** | Galera cluster with `mariabackup` state transfers. | 3–9, default 3 |

These do not offer OpenBao encryption (Oracle's packages have no vault keyring); MySQL and MySQL
Replication offer a keyring file instead. They all offer the MySQL tools.

**DuckDB engine** (MariaDB, MariaDB Replication and MariaDB Galera, under the version): installs
mariadb.org's DuckDB storage engine plugin, so a table created with `ENGINE=DuckDB` is stored in
DuckDB's columnar format and its queries run in DuckDB. The stable plugin (2.0.1) is built for
MariaDB 11.4.14, 11.8.10, 12.3.4, 13.1.2 and 13.2.1 and later, on Oracle Linux 9 and 10
(`MariaDB-plugin-duckdb`) and Ubuntu (`mariadb-plugin-duckdb`), but not Oracle Linux 8. An earlier
gamma build exists for 11.4.13, 11.8.9, 12.3.3, 13.0.2 and 13.1.1 only (on Oracle Linux 8 too). The
designer warns about the gamma build and refuses a version with no plugin, as well as 10.6 and
10.11. The plugin must match the server's exact version. With no exact version picked, the deploy
installs the newest release that has the plugin, which can be one release behind the newest server
(the deploy log says so). The deploy checks that the engine is loaded (`information_schema.ENGINES`).

The plugin package turns on `duckdb_allow_run_in_duckdb`, which lets any account with `SUPER` run
SQL in DuckDB through `run_in_duckdb()`, with DuckDB's file and network access. DBCanvas turns it
off again unless **Allow run_in_duckdb()** is ticked, which needs the stable plugin.
`binlog_row_image` is set to `FULL`, since row-based replication into DuckDB tables needs full row
images. On a node with a memory limit, `duckdb_memory_limit` is set to half of it, since DuckDB
otherwise sizes its memory from the host's. On **MariaDB Galera**, the `CREATE TABLE` reaches every
member but Galera replicates InnoDB rows only, so a DuckDB table's rows stay on the member that
wrote them. On **MariaDB Replication**, a replica does not detect missing or conflicting rows in a
DuckDB table, and replication into DuckDB tables is not crash-safe. In a
[compose entry](CLI.md#compose-entries) they are `duckdb=true` and `duckdbRunInDuckdb=true`.

**MySQL** and **MySQL Replication** also offer XtraBackup to SeaweedFS, with the same backups,
restores and point-in-time recovery as Percona Server, and a keyring file (below). Oracle's packages do not include
XtraBackup, so the series that matches the server (8.0, 8.4 or 9.7) is installed from Percona's
repository: at deploy when backups are on, or by the first backup when they are turned on later.

### MySQL tools
Every Percona Server, PXC, MySQL and MariaDB node or cluster can have offline file readers
installed into `/usr/local/bin`, and mydumper into `/usr/bin`, from each project's latest GitHub
release with its checksum verified:

| Option | Tool | On |
| --- | --- | --- |
| Install innodump | [`innodump`](https://github.com/PrzemekMalkowski/innodump): a table's definition and rows from its `.ibd`, `.MYD` or MyRocks files | every server |
| Install binlogsum | [`binlogsum`](https://github.com/PrzemekMalkowski/binlogsum): a summary of a binary log from `mysqlbinlog` output | every server |
| Install gcache-inspector | [`gcache-inspector`](https://github.com/PrzemekMalkowski/gcache-inspector): the write-sets in `galera.cache` | PXC and MariaDB Galera |
| Install mydumper | [`mydumper` and `myloader`](https://github.com/mydumper/mydumper): parallel logical backup and restore | every server |

mydumper is installed from the package its release builds for the server's OS release and
architecture, checked against the SHA-256 digest GitHub publishes for it. Ubuntu 22.04 has no
arm64 package; there the install fails and the notification says so.

On a cluster the option is on the cluster and installs on every data member (not on `garbd`
arbitrators). The tools are installed once each server is running, at the end of the deploy, and
a notification says what was installed. They are chosen in the design: a deployed node's form
does not offer them.

### InnoDB and binary log settings
Every Percona Server, PXC, MySQL and MariaDB server or cluster can set four server options,
written into its `my.cnf` at deploy — on a cluster, every member's. A field left empty writes
nothing, so the server keeps its own default; once deployed they are locked.

| Option | Written as |
| --- | --- |
| innodb_buffer_pool_size | `innodb_buffer_pool_size`, a size such as `512M` or `2G` |
| Redo log size | `innodb_redo_log_capacity` on MySQL 8.0.30 and later; `innodb_log_file_size` (each of the two redo files) on 5.7 and earlier 8.0 minors; `innodb_log_file_size` (the single redo file) on MariaDB |
| sync_binlog | `sync_binlog`: 0, 1 or N |
| innodb_flush_log_at_trx_commit | `innodb_flush_log_at_trx_commit`: 0, 1 or 2 |

A deploy refuses a value the server would not start with, and warns when the buffer pool is not
smaller than the server's memory limit.

**Keep core dumps**, under them, writes `core_file`, so a crash leaves a core for
[Core dump](CORE_DUMP.md). On a VM node the node's own kernel keeps it. A container shares the
Docker host's kernel, which decides where cores go, and usually none is written.

### MongoDB

| Type | What you get | Members |
| --- | --- | --- |
| **PSMDB** | Percona Server for MongoDB, standalone. LDAP, Kerberos or Keycloak OIDC sign-in, and OpenBao encryption. | — |
| **PSMDB Replica Set** | A replica set; the frame's label is the set name. PBM backups to SeaweedFS, optional [vector search](#vector-search-on-mongodb-mongot). LDAP, Kerberos or Keycloak OIDC sign-in and OpenBao encryption on every member. | 1–9, default 3 |
| **PSMDB Sharded** | One mongos, a config-server replica set and three shards. LDAP, Kerberos or Keycloak OIDC sign-in on every member and on mongos, and OpenBao encryption on every mongod. | 5 or 13, default 13 |
| **MDB** | MongoDB Community Server from repo.mongodb.org, standalone: 6.0, 7.0, 8.0 or 8.2, where the image has them. | — |
| **MDB Replica Set** | A Community Server replica set. PBM backups to SeaweedFS work as on PSMDB. | 1–9, default 3 |
| **MDB Sharded** | A Community Server sharded cluster, in the same two topologies. | 5 or 13, default 13 |
| **MClusterAdmin** | A third-party MongoDB web administration panel ([below](#mclusteradmin)). | — |

![A PSMDB replica set's Security section — LDAP and Kerberos from Samba AD and encryption keys in OpenBao, each drawn as a line](screenshots/psmdb-cluster-security.png)

**PSMDB or MDB.** The MDB entries are the same node types running MongoDB's own Community Server
instead of Percona's build, with their own version list (`GET /api/catalog/psmdb?distribution=community`).
The Community Server has no LDAP, Kerberos or Keycloak OIDC sign-in and no encryption at rest — those
are MongoDB Enterprise features that PSMDB includes — and no vector search here (that is Percona's
`mongot`), so the MDB forms leave them out and say why. PMM, PBM, TLS, MClusterAdmin and everything
that reads a running MongoDB work the same. Which series each image has: Oracle Linux 8 and 9 and
Ubuntu 22.04 all four; Ubuntu 24.04 8.0 and 8.2; Oracle Linux 10 7.0 and 8.0.

Every MongoDB node has **Download diagnostic.data with mongod.log** on its right-click menu
(mongos.log on a router): one `.tar.gz` containing a `<hostname>_log_diagnostic_data`
directory, ready for [FTDC Summary](FTDC_SUMMARY.md) or [Big Hole](#big-hole).

### PostgreSQL

| Type | What you get | Members |
| --- | --- | --- |
| **PostgreSQL** | Percona Distribution for PostgreSQL 13–19, standalone. | — |
| **Patroni Cluster** | Percona PostgreSQL with Patroni and etcd: a leader, streaming replicas, automatic failover. | 3–7, default 3 |
| **repmgr Cluster** | PGDG PostgreSQL with repmgr and repmgrd. | 3–7, default 3 |
| **PostgreSQL Replication** | Percona PostgreSQL with PostgreSQL's own physical streaming replication and no failover manager: member 1 is the primary, the others hot standbys made with `pg_basebackup`. | 2–9, default 3 |
| **Spock Cluster** | Active-active (multi-master) PostgreSQL with pgEdge Spock; every member is writable. | 2–7, default 3 |
| **PostgreSQL (PGDG)** | The PostgreSQL Global Development Group's packages (download.postgresql.org, apt.postgresql.org), standalone. | — |
| **Patroni Cluster (PGDG)** | PGDG PostgreSQL and Patroni. etcd comes from PGDG's extras repository on Oracle Linux, and from the etcd project's release (3.5) on Ubuntu, whose own etcd is built without the HTTP gateway Patroni needs. | 3–7, default 3 |
| **PostgreSQL Replication (PGDG)** | PostgreSQL Replication on PGDG's packages. | 2–9, default 3 |

**Percona or PGDG.** The (PGDG) entries are the same node types on PGDG's packages, with PGDG's
version list (`GET /api/catalog/ppg?distribution=pgdg`). The layout, the services and every
feature that works on a running server are the same. What a PGDG node does not offer: pg_tde,
*pg_stat_monitor* (it gets **Enable pg_stat_statements**, as repmgr does), pgAudit and set_user
(installed from Percona's repository here) and Keycloak sign-in (Percona's pg_oidc_validator).
pgBackRest is PGDG's `pgbackrest` package. repmgr has always used PGDG, and Spock builds its own
PostgreSQL from source; both sit in the PGDG group.

Options on the standalone node and Patroni (Percona packages): pgBackRest backups, PMM Query
Analytics extension (*pg_stat_statements* or *pg_stat_monitor*), pgAudit, set_user, pgbench data at
deploy, and pg_tde encryption. repmgr and Spock offer **Enable pg_stat_statements** instead. All
five offer [pgvector](#pgvector-on-postgresql) and [client authentication](#client-authentication-on-postgresql-pg_hba).
Only the standalone node offers LDAP, Kerberos and Keycloak sign-in.

**PostgreSQL Replication** sets up PostgreSQL's own streaming replication as the documentation describes it, and nothing on top:

| Setting | What the frame does |
| --- | --- |
| Replication role | `replicator`, with `REPLICATION`, and a `pg_hba` rule for it. Its password is `REPL_PASSWORD` (`dbcanvas passwords`). |
| Standbys | `pg_basebackup -X stream` from the primary, then `standby.signal` and a `primary_conninfo` whose `application_name` is the standby's hostname. |
| Replication slots | One physical slot per standby on the primary, named after the standby. Untick **A replication slot for every standby** to rely on `wal_keep_size` (512MB) alone. |
| **Synchronous standbys** | `0` is asynchronous. `N` sets `synchronous_standby_names = 'ANY N (every standby)'` on the primary once the standbys stream, with `synchronous_commit` set to **on**, **remote_write** or **remote_apply**. |
| Failover | None. A stopped primary stays stopped; promote a standby with **Replication role** on its right-click menu, or `pg_promote()` by hand. |
| **Back up with pgBackRest** | pgBackRest to a SeaweedFS node with S3 TLS on: configured on every member, the same `archive_command` everywhere (only the primary archives, so archiving follows a switchover), the stanza created when the primary starts and a full backup at the end of the deploy. The **Backup** tab has **Backup now** and the restore commands. Barman is not offered: it is not among Percona's packages. |

The frame also offers PMM with either Query Analytics extension, pgvector, pgbench data on the
primary, Intranet-CA TLS and client authentication. A switchover shuts the primary down cleanly,
reads where it stopped (its shutdown checkpoint, from `pg_controldata`), waits until the candidate
has replayed past that point, promotes it, and re-points the old primary and every other standby
at it (the old primary is rewound with `pg_rewind` if it cannot follow). If the candidate does not
get there within a minute, the old primary is started again and nothing changes. With HAProxy in
front, each member answers its health check on port 9200 from the `pgrolechk` socket unit. Each member's **Replication** tab has the queries for
`pg_stat_replication`, `pg_stat_wal_receiver` and the slots, and the commands for a manual promotion
and a manual rebuild. Compose kind `pg-stream`; `syncStandbys=N` makes it synchronous, and
`backup` turns on pgBackRest (the entry serves the SeaweedFS node's S3 over HTTPS for it).

### Patroni standby cluster

Draw a link from one Patroni frame to another and pick the direction: the frame the arrow points
at becomes a **standby cluster** of the other (Patroni's `standby_cluster`). Its leader, the
*standby leader*, streams from the source and its own members replicate from it, so the standby is
a read-only copy with its own failover. Nothing is written to it except what arrives from the source.

| Setting | What the link does |
| --- | --- |
| Source hosts | Every source member, as libpq's host list (`standby_cluster.host`). Any member serves a base backup and streams WAL, so a failover on the source does not break the standby. |
| First copy | `pg_basebackup` from the source when the standby cluster is created. A frame deployed with the link is created as a standby. |
| WAL kept for it | The standby streams without a replication slot, so the source keeps `wal_keep_size = 512MB` (set on it if it has none). |
| Credentials | The `replicator` user and `REPL_PASSWORD` (`dbcanvas passwords`), which both clusters already use. |
| Chains | A standby can be the source of another standby. A loop is refused. |

Both frames need the same PostgreSQL major and the same build (Percona or PGDG). The standby
cannot use pgBackRest (its leader is read-only, so it cannot create a stanza or take a backup),
and pg_tde is not available on either end. pgbench data, pgvector and other extensions are
created on the source and arrive on the standby by replication.

On each Deploy the standby is compared with the link:

- **A link to a standby that is already deployed** without it (or with another source) rebuilds
  it: Patroni is stopped, the cluster's keys are removed from etcd, the data directories are
  emptied and the cluster starts again as a standby. **Its data is replaced.**
- **Deleting the link** promotes the standby: `standby_cluster` is removed and its leader takes writes.

**Promote** on the link's properties panel promotes the standby at once and deletes the link.
Each member's panel shows *Standby leader* or *Replica* and the cluster it follows. In a
[stack file](CLI.md#compose-entries), `standbyOf=<name>` on a `patroni` or `patroni-pgdg` entry draws the link.

### Valkey

| Type | What you get | Members |
| --- | --- | --- |
| **Valkey** | Standalone Valkey 9.1 from Percona. Optional OpenLDAP authentication (Oracle Linux only) and PMM. | — |
| **Valkey Sentinel** | One primary (the first member), the others its replicas, and Valkey Sentinel on every member (port 26379). When the primary fails, a majority of the Sentinels agree and promote a replica. Compose kind `valkey-sentinel`. | 3–9, default 3 |
| **Valkey Cluster** | A Valkey Cluster of 3–7 shards. **Replicas per shard** (0–2, locked once deployed) gives each shard a primary and that many replicas; with replicas, + and − add or remove a whole shard. | 3–7 with no replicas; 6 or 8 with 1; 9 with 2 |

A Valkey node, Valkey Sentinel or Valkey Cluster can have
[`reval-summary`](https://github.com/nam255199/reval-summary) installed into `/usr/local/bin`:
**Install reval-summary**, under **Valkey tools**. It is a summary and health check for Valkey
and Redis OSS that prints a text report and writes an HTML one with findings and
recommendations, reading the running server through the node's `valkey-cli`. What is installed
is the script as it is at the project's latest GitHub release tag; the project publishes no
checksum, so none is verified. On a cluster the option is on the cluster and installs on every
member. It is installed once each server is running, at the end of the deploy, and a
notification says what was installed. It is chosen in the design: a deployed node's form does
not offer it. In a compose entry it is `opt.installRevalSummary=true`.

The HTML report is readable only by the account that ran the script (mode 0600), because it shows the
server's configuration. To open a copy as another account, such as in the VNC desktop's browser, run
`chmod 644` on the copy first.

### Kubernetes

| Type | What you get | Members |
| --- | --- | --- |
| **K3D Cluster** | A k3s cluster on the stack network, with MetalLB LoadBalancer addresses, optionally running a database operator. See [Kubernetes (K3D)](#kubernetes-k3d). | 1–3 k3s nodes, default 1 |
| **Kubeadm Cluster** | Kubernetes built with kubeadm on Ubuntu 24.04 nodes: a control plane that is also the console, and workers. Taken as far as a ready cluster, an initialized one without a pod network, or only prepared. See [Kubernetes (kubeadm)](#kubernetes-kubeadm). | 1–4 nodes, default 3 |

### Proxies and HA

| Type | What you get |
| --- | --- |
| **ProxySQL** / **ProxySQL Cluster** | ProxySQL in front of a PXC, Percona Server replication or MySQL replication cluster. A cluster frame (1–9 nodes) shares one configuration. **ProxySQL source** picks Percona's or the upstream package (see below). |
| **HAProxy** | TCP load balancer in front of exactly one Patroni, repmgr, PostgreSQL Replication, Spock, PXC, Percona Server replication or MySQL replication cluster. Writes on 5000, reads on 5001, stats on 7000. **Package source** picks where HAProxy comes from (see below). |
| **PgBouncer** | Connection pooler on 6432 in front of one PostgreSQL node or cluster. See [PgBouncer](#pool-postgresql-connections-with-pgbouncer). |
| **Orchestrator** | Percona Orchestrator: topology discovery and failure detection for MySQL replication. A replication frame points at it with **Monitored by (Orchestrator)**. |

#### ProxySQL source

| Source | Package | PXC backend configured by | Notes |
| --- | --- | --- | --- |
| Percona (default) | `proxysql2` / `proxysql3` from the percona-release `proxysql` repository | the `proxysql-admin` the package bundles | |
| Upstream + proxysql-admin | `proxysql` from repo.proxysql.com | `proxysql-admin` installed from a [percona/proxysql-admin-tool](https://github.com/percona/proxysql-admin-tool) release (v2.7.3 for 2.x, v3.0.6 for 3.x) | No PXC 9.x: no released `proxysql-admin` reads that client |
| Upstream, native configuration | `proxysql` from repo.proxysql.com | ProxySQL's own Galera support (`mysql_galera_hostgroups`), over the admin interface | No client-version limit |

The upstream repository has every release: 2.4.2 to 2.7.4 and 3.0.1 to 3.0.12 on Oracle Linux 9
(3.0 only on Oracle Linux 10; 2.6.4 and later on Ubuntu 24.04). Both upstream options set up the same
host groups and rules as `proxysql-admin`: writer 10, reader 11, backup writer 12, offline 13. In
`singlewrite` there is one writer, its backups also take reads, and the app user's `SELECT`s go to the
readers. In `loadbal` every member is a writer. A MySQL replication backend is configured the same way
for all three sources. The running node shows where its package came from. In a
[stack file](CLI.md#compose-entries): `nodes: ["proxysql,os=el9,source=upstream-native,version=3.0.12"]`.

**PostgreSQL behind ProxySQL.** Upstream ProxySQL 3 also fronts PostgreSQL: link one PostgreSQL node
or Patroni, repmgr, PostgreSQL Replication or Spock cluster directly to a standalone ProxySQL node
(not a ProxySQL Cluster). Clients connect on 6133 with the PostgreSQL superuser; the admin interface
answers PostgreSQL on 6132 as well as MySQL on 6032. ProxySQL's monitor sorts the members with
`pg_is_in_recovery()` into writer group 10 and reader group 20, so a switchover or failover moves
them. **Implementation mode** is `rwsplit` (plain `SELECT`s to the readers, `SELECT … FOR
UPDATE/SHARE` and everything else to the primary) or `primary`.

#### HAProxy package source

| Source | Package | Versions | Operating systems |
| --- | --- | --- | --- |
| OS repository (default) | `haproxy` from AppStream or the Ubuntu archive | the one the OS release ships | all |
| Percona | `percona-haproxy` from a `ppg-NN` repository | the 2.8 LTS line; on amd64, `ppg-13` to `ppg-15` also have 2.5 and 2.6 | Oracle Linux, Ubuntu |
| PGDG | `haproxy` from PGDG's `pgdg-rhelN-extras` repository | 2.7 to 3.x (3.2 and later on Oracle Linux 10, and on arm64 Oracle Linux 9) | Oracle Linux only; apt.postgresql.org has no HAProxy |

With Percona or PGDG, **HAProxy version** picks a build, or leaves it on the newest. Each `ppg-NN`
repository carries its own range of builds. The install tries the linked PostgreSQL cluster's series
first, then the others, newest first, until one has the build. All three install the same
`haproxy.service` and `/etc/haproxy/haproxy.cfg`. The running node shows the repository it was
installed from. In a [stack file](CLI.md#compose-entries): `nodes: ["haproxy,os=el9,source=pgdg,version=3.2"]`.
The version lists come from the version catalogue.

### Monitoring

| Type | What you get |
| --- | --- |
| **PMM 3** | Percona Monitoring and Management 3. Databases that pick it register themselves. Serves HTTPS with a certificate from the Intranet CA (on by default), so **Open in VNC Browser › PMM (HTTPS)** opens without a certificate warning; with it off, PMM keeps its own self-signed certificate until **Generate from Intranet CA** in its panel replaces it. A composed `pmm` entry gets the same default; `opt.generateCert=false` (or `"options": {"generateCert": false}`) turns it off. Optional LDAP or Keycloak sign-in to Grafana. |
| **PMM 2** | A PMM 2 server, 2.25.0 to 2.44.1, offered only with `EOL=on`. Login `admin` / `PMM_ADMIN_PASSWORD`. Nothing can be pointed at it, and it gets no Intranet certificate, SMTP, LDAP or Keycloak. amd64 only. |

![A PMM node's panel — the server, its components, and two ways into it](screenshots/pmm-node.png)

![Percona Monitoring & Management, already watching the services that registered with it](screenshots/pmm-web.png)

### Identity and secrets

| Type | What you get |
| --- | --- |
| **Samba AD DC** | Active Directory domain controller: LDAP and Kerberos for database sign-in. |
| **Keycloak** | OpenID Connect identity provider. Needs a VNC node, because its admin console is reachable only from inside the stack: right-click the node, or use its panel, and choose **Open in VNC Browser** to open the console in Firefox on the desktop. |
| **OpenBao** | Vault-compatible secrets manager, used as the key store for data-at-rest encryption. Initialized and unsealed at deploy; its 5 unseal keys and root token are on its panel, which can re-unseal it after a restart with one click. Optional **PKI** mount for signing certificates. |

### Storage and clients

| Type | What you get |
| --- | --- |
| **SeaweedFS** | S3-compatible backup store with 1–10 buckets, optional HTTPS (**S3 TLS**). See [S3 backups](#browse-and-manage-s3-backups-seaweedfs). |
| **Ceph** | Block storage for K3D volumes (RBD images that can grow). OSD size 5–1000 GB, default 20. |
| **VNC** | XFCE desktop over web VNC with Firefox and Percona clients (MySQL client 8.4 with the OpenID Connect plugin, `psql` 19 with OAuth sign-in, `mongosh`). **Open the desktop** (its menu or its panel) shows it in a window at about 90% of the page (one click fills the page), connected, with the remote desktop resized to the window rather than scaled down, and without noVNC's own control bar; **Copy VNC password** is in the window's header and the password is under the button in its panel. **Open the desktop in a new tab** is beside it. |
| **Linux Client** | A bare host with nothing installed. Optional database clients, Kubernetes tools and core-dump analysis. See [Linux Client](#linux-client). |
| **Repository** | A yum/apt mirror of Percona repositories plus a container registry. See [Repository](#mirror-packages-and-images-with-a-repository-node). |

![The VNC desktop, querying a database node by name with the pre-installed client](screenshots/vnc-desktop.png)

### All in One
One container running many database instances side by side — Percona Server, MySQL Community or
MariaDB (one MySQL flavour per node), PXC, PostgreSQL, Patroni, repmgr, Spock, PSMDB, Valkey,
ProxySQL, HAProxy and Orchestrator — each with its own port, data directory and systemd unit.
Relationships (PMM, the instance a proxy fronts) are drop-downs on each instance, not lines. See
[All in One](ALL_IN_ONE.md).

### Application simulators

Each simulator runs continuous load against the database it is linked to and publishes a live
dashboard on a host port. Draw an association line from the simulator to its target.

| Simulator | Workload | Link it to |
| --- | --- | --- |
| **Stock Market Sim** | A stock-exchange app you operate. See below. | Any database (see below) |
| **Performance Sim** | Stressors that cause replication lag, contention and load, with a live timeline of their effect. See below. | MySQL-family, PostgreSQL, MongoDB or Valkey, on the canvas or in Kubernetes |
| **Pager Panic** | An on-call game: tickets arrive over a 60-minute shift, and you fix them on the cluster's nodes from a terminal while DBCanvas checks the result. Tickets cover cluster repairs (a stopped kubelet, a broken static pod, an etcd snapshot), application teams' requests (Jobs, autoscaling, rollouts, Helm, Ingress), configuration and security, observability, hardening and supply chain. Arcade, Marathon and Practice modes, and a debrief with each ticket's solution. | A Kubeadm Cluster of 3 or more nodes at the Ready stage, used only by the game. The AppArmor, Falco and kube-bench tickets need the Kubeadm nodes to run as VMs. |
| **Cluster Cadet** | Learn Kubernetes skill by skill on a skill map, in three tracks (Cluster Operator, App Builder, Cluster Guardian), each skill at Basic, Intermediate and Advanced level. Right-clicking a module on the map (or Shift+F10 on a focused one) lists its Basic, Intermediate and Advanced levels with where each stands, each one opening that level, and links to its Kubernetes documentation. Each level has short visual concept cards with step-by-step animations, the commands to know by heart memorized by typing them, a guided lab on the real cluster, and a gate (recall, scenario questions, a timed lab without hints) before what depends on it unlocks. Mastered skills come back as spaced reviews, and a timed Friday rush draws tickets from a whole track (no hints or checks until each ticket is closed). Every claim links to the Kubernetes documentation. Progress is kept in DBCanvas's data folder (`clustercadet/`), so the stack can be destroyed and deployed again without losing it. Its terminals sit in a dock at the bottom of the page; **A−** and **A+** in the dock's bar change the text size, shared with DBCanvas's own terminals. | One Kubeadm Cluster at the Ready stage, used only by Cluster Cadet; 3 nodes recommended, one minor release behind the newest for the upgrade module. |

**Stock Market Sim** runs the same application on MySQL, PostgreSQL, MongoDB or Valkey, with
create/edit/delete for securities, portfolios and orders, a printable report and CSV exports.

- **Connection:** *linked* (an association line to any database node, cluster frame, K3D frame
  with a database operator, or a proxy in front of one cluster), *All in One* (pick an instance on
  an All in One node), or *manual* (host, port, user, password and database — including databases
  outside the stack — with a **Test connection** button).
- **Kubernetes targets** must be reachable from the stack network: set the proxy, router, pooler
  or database Service on the frame to **LoadBalancer** or **NodePort**. Validate warns if none is.
- **Send reads to HAProxy's read port** (behind an HAProxy node): display-only reads go to 5001,
  writes stay on 5000.
- **Load:** at the *High* level it grows the dataset to **dataset size** (default 5 GiB) and keeps
  a **working set** (default 50%) under random read, so cache sizing is measurable. **Database
  threads** defaults to 4.
- **Lab problems**, each only on engines that support it: an idle transaction (up to 24 h), extra
  tables (up to 5,000), temporary-table queries (memory or disk), lock contention (light or heavy,
  with real deadlocks), scan queries, and write pressure (*commits* or *redo*).

**Performance Sim** makes a linked MySQL-family, PostgreSQL, MongoDB or Valkey server or cluster misbehave on purpose and shows
what each stressor does, to the cluster and to an application running against it. The node has
no options of its own: link it, deploy it, and choose everything on its dashboard.

- **Link:** an association line to a Percona Server, MySQL or MariaDB server or cluster frame
  (asynchronous replication, Group Replication, PXC, MariaDB Galera), a PostgreSQL node or a Patroni,
  repmgr, PostgreSQL Replication or Spock cluster, a PS MongoDB node, PSMDB replica set or sharded cluster, a Valkey node,
  Valkey Cluster or Valkey Sentinel, an HAProxy, ProxySQL or PgBouncer node in front of one, or a
  Kubernetes frame running one of the database operators (see below). A stack file builds one with
  `nodes: ["perfsim,to=<name>"]`. The sim connects to every data member (MySQL as `admin@'%'`,
  PostgreSQL as the superuser, MongoDB as the admin user, Valkey with the default user's password)
  and runs its workload through the write endpoint.
- **Connection:** *linked* (the association line, above), *All in One* (an instance on an All in One
  node: every member of a cluster instance is one of the sim's members, so the lag stressors work), or
  *manual* (one server by address, inside the stack or outside it — `host.docker.internal` is the
  Docker host — with a **Test connection** button, and on PostgreSQL an optional database to work in
  for an account that cannot create one). Network and disk conditions need members that are canvas
  nodes, so in the last two modes they say why they are unavailable. Linked to an HAProxy node,
  **send reads to the read port** balances the workload's reads across the replicas.
- **Sharded MongoDB:** the workload goes through mongos and the members are the shards' mongods
  (mongos and the config servers are left out). Lag is measured per shard: the sim shards its
  heartbeat collection on a numeric `_id` and pins one document to each shard with a zone, so each
  shard's secondaries are measured against their own primary. A shard has no admin user of its own,
  so DBCanvas creates one there for the sim (with `directShardOperations` on 8.0 and later).
- **Spock:** every member takes writes; the sim treats the first as the writer and measures every
  other member's apply lag from the heartbeat written there. Spock replicates one database
  (`spockdemo`) and no DDL, so the sim works in a `perfsim` schema there, creates its tables on
  every member and adds the heartbeat, `orders` and prepared tables to the `default` replication
  set. *Pause* disables the chosen members' subscriptions; the table rewrite, standby-conflict and
  delay stressors act on WAL replay, which logical replication does not have, and say so.
- **Kubernetes:** linked to a K3D frame, the sim drives the database its operator runs (PXC,
  Percona Server, PSMDB, Percona PostgreSQL, Crunchy PGO or CloudNativePG). Each database pod
  needs an address the sim can reach: a pod the operator already published keeps its own, and any
  other gets a companion LoadBalancer Service selecting just that pod (a NodePort when MetalLB's
  pool is used up), labelled `dbcanvas.io/exposed-for-tools` like the ones the Expose control
  creates and marked as the sim's. Removing the sim removes them (and on MongoDB its user), except
  what another sim on the same frame still uses; a Service the Expose control made stays. The workload goes through the front door (HAProxy, ProxySQL, MySQL Router, mongos or
  CloudNativePG's read/write Service), exposed the same way, or directly to the member taking
  writes when there is none, following it to the new primary after a failover. On MongoDB DBCanvas creates a `perfsim` user with the operator's user
  administrator, because no operator account can both reconfigure the replica set and write the
  sim's data. Network and disk conditions need a container DBCanvas runs, so they are unavailable
  on pods; on the PostgreSQL operators, pausing or delaying replay would be undone by the
  operator, and those stressors say so.
- **Replication lag stressors, MySQL family:**

  | Stressor | What it does | Where |
  | --- | --- | --- |
  | Large transactions | One large UPDATE on a prepared table at a fixed interval | All topologies |
  | No-op ALTER TABLE | Rebuilds a prepared table; on Galera, TOI (whole cluster) or RSU (one node) | All topologies |
  | FLUSH TABLES WITH READ LOCK | Holds the global read lock on chosen replicas. On Galera, one node, which desyncs and falls behind while the cluster keeps committing | All topologies |
  | Stop the applier | Stops the SQL thread; the receiver keeps going | Async replication |
  | Writes to a table without a primary key | Changes rows the replica has to search for | Async replication |
  | Single-threaded applier | One applier worker (one `wsrep` applier thread on Galera) | Async, Galera |
  | Delayed replica | A fixed `SOURCE_DELAY` (`MASTER_DELAY` on MariaDB) | Async replication |
  | Open transaction blocking DDL | Holds a table's metadata lock on chosen replicas, so a replicated ALTER waits | Async, Group Replication |

  A stressor the topology cannot support is listed with the reason.
- **Replication lag stressors, PostgreSQL** (Patroni, repmgr, PostgreSQL Replication):

  | Stressor | What it does |
  | --- | --- |
  | Large transactions | One large UPDATE on a prepared table at a fixed interval |
  | Table rewrite | `VACUUM FULL` of a prepared table, replayed in full by the standbys |
  | Pause WAL replay | `pg_wal_replay_pause()` on chosen standbys |
  | Conflicting standby query | A transaction on chosen standbys that replay has to wait for, up to `max_standby_streaming_delay`, before cancelling it |
  | Delayed standby | `recovery_min_apply_delay` on chosen standbys |

  On PostgreSQL the sim uses its own `perfsim` database. On Patroni, a replay pause puts the cluster
  in maintenance mode while it holds (Patroni would otherwise resume replay), which turns off
  automatic failover until it is released; the delay is set in Patroni's configuration and applies
  to every standby.
- **Replication lag stressors, MongoDB** (replica sets):

  | Stressor | What it does |
  | --- | --- |
  | Bulk writes | One large `updateMany` on a prepared collection at a fixed interval |
  | Index build | Builds an index on a prepared collection, on every member at once |
  | fsyncLock on secondaries | `db.fsyncLock()` on chosen secondaries |
  | Delayed secondary | Makes chosen secondaries delayed members (priority 0, hidden, `secondaryDelaySecs`) in one reconfiguration, restored on release |

  Writes use the default `w: "majority"`, so locking or delaying a majority of members also stalls
  them. The sim uses its own `perfsim` database.
- **Replication lag stressors, Valkey** (Valkey Cluster or Valkey Sentinel; lag is measured with one
  heartbeat key per shard, so every replica is measured against its own primary; with Sentinel the
  workload asks Sentinel for the primary, so it follows a failover):

  | Stressor | What it does |
  | --- | --- |
  | Large values | Writes multi-megabyte values at a fixed rate through every replica's stream |
  | Delete a big key | Builds a set of millions of members and deletes it with `DEL`, blocking the primary and then each replica; *blocking* turns `lazyfree-lazy-user-del` off on that primary for the one delete |
  | DEBUG SLEEP on replicas | Blocks chosen replicas' event loop repeatedly; offered only where `enable-debug-command` allows it |
  | Sentinel failover | Asks Sentinel to promote a replica (`SENTINEL FAILOVER`), to watch writes ride through the switch; Valkey Sentinel only. *Coordinated* (Valkey 9.0 and later, the default there) pauses writes on the old primary until the replica takes over; *forced* acts as if the primary had failed, so the old primary keeps taking writes until Sentinel demotes it and loses them when it resyncs. A probe counts the acknowledged writes that did not survive, and the dial reports how long the old primary stayed a primary |

  Valkey needs no prepared tables; the sim's keys start with `perfsim:`. Give the Valkey Cluster
  replicas (**Replicas per shard**) for there to be lag to cause; on an all-primary cluster the
  large-value and delete stressors still show their effect on the primaries' latency.
- **Connection, lock, I/O, CPU and memory stressors.** They act on the writer (the primary), so a
  standalone server has them too:

  | Stressor | What it does | Where |
  | --- | --- | --- |
  | Connection storm | Opens connections and holds them idle, up to the number chosen; past `max_connections` (`maxclients` on Valkey) the refusals show on the dial | All |
  | Idle connections | Opens 5, 10, 20 (the default), 50, 100 or 200 connections and leaves them open and idle until the dial is turned off, as an application's pool does between requests; they run nothing but count against `max_connections` (`maxclients` on Valkey). On MongoDB, a driver pool kept at that size | All |
  | Hot-row contention | Workers update the same few rows in short transactions, optionally in opposite orders to cause deadlocks. On MongoDB, multi-document transactions on the same documents, counting write conflicts | MySQL family, PostgreSQL; MongoDB replica sets |
  | Long-running transaction | Holds a consistent snapshot open; the history list length (MySQL) or the oldest snapshot's age (PostgreSQL) climbs while it holds | MySQL family, PostgreSQL |
  | Commit storm | Many single-row autocommit writes from many workers; on MongoDB with `w: "majority", j: true` | MySQL family, PostgreSQL, MongoDB |
  | CPU-heavy queries | Hashing queries that touch no data (`BENCHMARK`, `md5` over `generate_series`); on Valkey, a Lua script that spins on the single thread for a set time | MySQL family, PostgreSQL, Valkey |
  | Working set larger than memory | Random point reads across a prepared table, or the first 10–50% of it (*working set*); when what is read is larger than the buffer pool, `shared_buffers` or the WiredTiger cache, most of them read from disk | MySQL family, PostgreSQL, MongoDB |
  | Many tables | Creates up to 5,000 small tables (collections on MongoDB) and reads one row from each in turn, about 100 a second; on MySQL the dial shows `Opened_tables` per second. Kept after it stops unless *drop them* is chosen | MySQL family, PostgreSQL, MongoDB |
  | Temporary tables | A rollup over orders that cannot use an index, with `tmp_table_size` (MySQL) or `work_mem` (PostgreSQL) set for the session so it spills to disk every time, or never; the dial counts the queries that spilled | MySQL family, PostgreSQL |
  | Full table scans | Queries on a prepared table's unindexed column, so every row is read; the dial shows rows read by scans per second | MySQL family, PostgreSQL, MongoDB |
  | Redo / WAL pressure | Transactions that each rewrite thousands of rows of orders, back to back; the dial shows MB of redo or WAL per second | MySQL family, PostgreSQL |

  A **Server internals** chart shows what these move: history list length and buffer pool reads
  from disk (MySQL family), oldest snapshot age and blocks read outside `shared_buffers`
  (PostgreSQL), pages read into the WiredTiger cache (MongoDB).
- **Network and disk stressors** on chosen members: added latency (with jitter), packet loss (100%
  cuts the member off), a bandwidth cap, and write bandwidth, write IOPS or read bandwidth caps.
  DBCanvas applies them with the same `tc netem` and `io.max` code as a node's own limits, and
  polls the sim every two seconds for what it wants. They are applied only to the members it
  resolved for that sim, each releases at its maximum hold, and all of them are cleared if the sim
  stops answering for 20 seconds or is removed; clearing restores the node's own canvas settings.
  Disk limits need a Docker host on cgroup v2; the dashboard says when one cannot be set. A slow
  disk on one Galera node is the reliable way to make the cluster send flow control.
- **Datasets:** the large tables these need are prepared on the dashboard (500 MB to 50 GB, with or
  without a primary key) in 20,000-row batches, in the `perfsim` schema.
- **Process faults** on chosen members: **Freeze the database process** (`SIGSTOP` on mysqld,
  postgres, mongod or valkey-server for 5 to 120 seconds: it keeps its connections and answers
  nothing, then carries on where it stopped), **Crash the database process** (`SIGKILL`, as a
  crash or an OOM kill: its service manager may restart it, and when the hold ends DBCanvas starts
  any database service that is still down, a Galera node that bootstrapped the cluster joining it
  rather than bootstrapping again), **CPU limit** (0.1 to 2 CPUs) and **memory limit**
  (128 MB to 4 GB, so a server sized for more is killed or swaps). DBCanvas applies them through
  the same poll, releases them at their hold, and restores the node's own canvas limits. They need
  members that are containers DBCanvas runs; on a VM node the limits say why they are unavailable.
- **The workload.** Every stressor is measured against an application workload the sim runs all
  the time, set in the **Application workload** group:
  - **Model.** *Closed loop*: a number of workers, each waiting for its last operation, which slows
    down with the server and so under-reports a stall. *Open (arrival rate)*: operations arrive at
    a fixed rate whatever the server does, through a pool of connections, and each is timed from
    when it was due, so a 30-second stall shows as 30 seconds of latency for everything that
    arrived meanwhile, as real users see it. Arrivals that wait longer than the client timeout are
    counted as skipped, and past a full queue as rejected; the **Arrivals** chart shows them.
  - **Mix:** *probe* (the old point read, range read and update), *OLTP* (a third of operations a
    two-row transaction), YCSB A, B, C and E, or *write-only*. **Keys:** uniform, zipfian, a hot
    set (1% of keys taking 90% of operations), the latest written, or sequential. **Retries:** none,
    immediate, or backoff with jitter, up to a maximum. The client timeout, a rate shape (ramp,
    step, spike or wave, from the API or a scenario) and a seed complete it, so the same settings
    and seed give the same operations.
  - **Objectives:** the p99, error rate and lag the application needs. Seconds that miss them are
    counted on the timeline and on each stressor's impact card.
- **What it shows:** lag per member, measured with a heartbeat row the sim writes every 250 ms (so a
  stopped applier, a delayed replica and a Galera node are measured the same way); on Galera, each
  node's receive queue and flow control; each member's round trip from the sim. The workload's
  throughput and its latency as p50, p99, p99.9 and the slowest operation (an operation still
  running counts with its age so far, so a stall shows while it lasts), errors per second by kind
  (timeout, lock wait, deadlock, serialization failure, too many connections, connection lost,
  read-only, other), the writer's lock waits, threads and connections, a topology view, live
  sessions with blockers and waiters, each member's replication status, and the Server internals
  chart. Latencies come from histograms kept per second, so a run's p99 is the p99 of every
  operation in it, not an average of seconds.
- **Impact and recovery.** **Set baseline** measures the last 20 seconds and says when they were
  too unsteady to compare against (throughput varying more than 10%). Each stressor gets a card
  with its peak lag, lowest throughput, peak p99 and slowest operation, errors by kind and seconds
  missing objectives, and when it is released, how long the system took to come back near the
  baseline, or **not recovered** if it is still away from it five minutes later.
- **Scenarios.** A scenario is a test that runs unattended: the workload and objectives, the steps
  (set a baseline, start or stop a stressor with its settings, members and hold, change the
  workload, wait for recovery, mark a moment), what must be seen, at a step or at the end
  (`lag.peak(replica-2) >= 40s`, `lat.p99 < 50ms`, `errors(deadlock).total > 0`, `recovery < 60s`),
  and when to give up (`errors.pct > 50 for 30s`; an abort says when its condition began and at what
rate, which on the breakpoint ramp is the answer). It ends **passed**, **failed**, **aborted** or
  **invalid** (it proves nothing: a stressor could not start, or the baseline was unsteady), stops
  everything it started, puts back the workload and objectives it replaced, and is kept with the
  recorded runs. DBCanvas ships a library of them
  (`dbcanvas perfsim scenarios`): healthy under load, a stopped or single-threaded applier, a
  desynced Galera node, hot-row deadlocks, a connection storm, a long transaction, a retry storm, a
  frozen member, a breakpoint ramp, a CPU squeeze and a slow network to one member. Run one with
  `dbcanvas perfsim run STACK --scenario NAME --set member=pg-01 --wait`; the exit status says
  how it ended, so it works in a script or CI. The dashboard's **Scenarios** tab runs one pasted
  as JSON and shows the current one's steps and expectations.
- **Find the breakpoint** (Scenarios tab): ramps arrivals of the workload's mix from almost nothing
  to a top rate and stops when p99 stays above a limit for 10 seconds; the rate at that moment is
  the breakpoint. If it never gives up, the target took the top rate.
- **The sim's own limit.** The sim measures its own CPU every second. When it is near its limit, or
  sends arrivals late with nothing queued, it says so in an event, since what it measures then
  includes its own delay, and a scenario in which that lasted more than a tenth of the run ends
  **invalid** rather than passed or failed (metrics `simcpu` and `simbusy` in a scenario).
- **Safety:** every lock, pause, freeze and setting has a maximum hold and releases itself; **Stop
  all** releases everything; stopping the sim releases everything. Changes to a replica's settings
  are recorded in the `perfsim` schema first, so a sim that was killed undoes them when it starts
  again.
- **Record run** keeps a stretch of the timeline with its stressors, settings, workload, impacts,
  per-second histograms and events, exported as JSON. Settings and runs are kept in the `perfsim`
  schema and survive a redeploy; DBCanvas also keeps a copy of each finished run in its data folder,
  so a run survives the stack being destroyed (`dbcanvas perfsim runs` and `export`). **Report**
draws a run as a self-contained HTML page to send or keep, and two runs compared
(before and after a setting, one version against another) as a table of what got better or worse,
with the same stressors side by side (`dbcanvas perfsim report` and `compare`).
- **On the stack's timeline:** what the sim does (a stressor started or released, the workload
  changed, a scenario's result) appears in the stack's history as a *Performance Sim* event, next
  to what the watcher saw.
- Its image is pulled at deploy; in a source checkout, `make perfsim-image` builds it.

### Resource limits and network conditions
Database nodes and cluster members can be limited on **CPU** and **memory**, **disk** read and
write rate (MB/s), and **network**: added latency, jitter, packet loss and a bandwidth cap.
Network shaping applies only to the node's database and cluster ports (unless you tick shaping
all traffic), is applied once the node is provisioned (after the cluster forms, for a cluster
member), and can be changed and redeployed without recreating the node. Disk limits apply to
containers only; a node that runs as a virtual machine ([Nodes as virtual
machines](VM_NODES.md)) takes the CPU, memory and network ones.

### Where a node runs
A node runs in a container by default. The database, proxy and tool nodes DBCanvas installs from
packages can run as a Lima VM instead, with a kernel, SELinux or AppArmor of its own, on
the same stack network: the MySQL, MariaDB, PostgreSQL, MongoDB and Valkey nodes and clusters,
ProxySQL, HAProxy, PgBouncer, Orchestrator, OpenBao, Samba AD DC, All in One, the Linux Client
and Kubeadm clusters. Nodes that arrive as ready-made images (Intranet, PMM, Keycloak, SeaweedFS,
Ceph, the simulators, MClusterAdmin), VNC, the Repository and K3D clusters always run in
containers. A VM node on Oracle Linux has a **SELinux mode** (enforcing or permissive); see
[Nodes as virtual machines](VM_NODES.md#selinux-mode).

**Architecture.** Every node and frame has an **Architecture** field: *Automatic* (the Docker
host's own, so a design follows the host it is deployed on), **amd64** or **arm64**. The one that
is not the host's runs under emulation, more slowly, and is labelled *emulated*. A cluster member
runs on its cluster's architecture, Kubernetes nodes (K3D and Kubeadm) on the host's own, and PMM 2
and MClusterAdmin on amd64 only. A deployed node keeps the architecture it was built with. The
field is under **Platform**, at the foot of a node's or cluster's settings, with **Runs on**.

## Sign in with a directory or single sign-on

Pick a directory or identity provider in the database's panel and it is wired at deploy:

| Method | Provider | Available on |
| --- | --- | --- |
| **LDAP** | Intranet OpenLDAP or Samba AD DC | Percona Server (not 5.7), Percona Server Replication, PXC, PostgreSQL, PSMDB (standalone, Replica Set and Sharded), PMM. Valkey: Intranet OpenLDAP, Oracle Linux only. |
| **Kerberos (GSSAPI)** | Samba AD DC | PostgreSQL, PSMDB (standalone, Replica Set and Sharded) |
| **Keycloak OIDC** | Keycloak | PMM; PostgreSQL 18; PSMDB (standalone, Replica Set and Sharded); Percona Server and PXC 8.4.11-11 / 9.7.2-2 or newer |

The designer greys out combinations an engine cannot run: PostgreSQL cannot combine LDAP and
OIDC, and MongoDB cannot combine OIDC with LDAP or Kerberos. MySQL can mix LDAP and OIDC accounts
on one server.

**LDAP and Kerberos on a PSMDB Replica Set or Sharded cluster.** The settings are in the
cluster's **Security** section and apply to every member: each member's `mongod.conf`, and
`mongos.conf` on a sharded cluster, gets the directory before the member first starts, and with
Kerberos each member and the router gets its own `mongodb/<host>` keytab from the Samba AD DC.
Directory accounts are `$external` users: create them on the replica set's primary, or through
the mongos router on a sharded cluster, and log in through the router there. Each member's
**Directory Login** tab shows the commands.

**Keycloak OIDC on a PSMDB Replica Set or Sharded cluster.** **Keycloak OIDC authentication
(MONGODB-OIDC)** in the cluster's **Security** section has the standalone node's fields (Keycloak
node, realm, client ID, group claim) and applies to every member and to mongos. The deploy creates
the realm, the client, the groups `dbadmins` and `developers` and the sample users alice and bob
on Keycloak, and the `keycloak/dbadmins` and `keycloak/developers` roles on the cluster (or, with
the group claim off, the two sample `$external` users). Each member's **Keycloak SSO** tab shows
the `mongosh` command; on a sharded cluster it connects through the mongos router. As on the
standalone node, Keycloak OIDC is not combined with LDAP or Kerberos.

**One realm.** New nodes and clusters of every engine use the realm `dbcanvas`, so one Keycloak user
can sign in to all of them; what the user may do is still decided by its groups on each. A MongoDB
design from before 0.1.5 keeps the realm `mongodb` until you change **Realm** before a deploy.

**Keycloak SSO on Percona Server.** Turning it on keeps a 9.7 node on 9.7 and moves any other to
the latest 8.4. The deploy creates a realm and a public `mysql` client, sample users `jane` and
`john` in an `accounting` group, MySQL accounts bound to them, and an `oidc_demo` schema only
that group's role can read. The node's **Keycloak SSO** tab shows how to log in; the
`oidc-login` command on the node fetches a token and starts `mysql` with it. Activate the role
with `SET ROLE`. The connection must be encrypted (a Unix socket, or TCP with
`--ssl-mode=REQUIRED`).

**When the sign-in could not be set up.** A database runs even when Keycloak or the directory was
not ready for it: its card shows **⚠**, and its panel and the **Deployment** panel say what is
missing and how to finish it. On a standalone Percona Server, PostgreSQL or PMM node (and for a
directory on a standalone PSMDB), **Deploy** again sets up only the skipped sign-in and keeps the
node and its data. The dialog before the deploy lists it.

## Encrypt data at rest with OpenBao

Add an **OpenBao** node, then tick *Encrypt with OpenBao* (or the equivalent encryption option)
on a supported database. Each database gets its own KV mount and a token scoped to it, and
verifies OpenBao with the Intranet CA. Encryption is a deploy-time choice: it cannot be turned on
later without recreating the data.

| Target | How it is encrypted |
| --- | --- |
| Percona Server | `component_keyring_vault` on 8.4 / 9.7; the `keyring_vault` plugin on 5.7 / 8.0. |
| Percona Server Replication, PXC (frame) | Every member, each with its own mount; `default_table_encryption=ON`. |
| PSMDB (standalone) | `security.vault` |
| PSMDB Replica Set, PSMDB Sharded (frame) | `security.vault` on every mongod member, each with its own mount (`mongodb-<host>`) and key, written before the member first starts. The mongos router stores no data and is not keyed. |
| PostgreSQL, Patroni | `pg_tde`, PostgreSQL 17, 18 or 19 only. Tables use `tde_heap` by default (also in `template1`). Optional **Encrypt WAL too**. A Patroni cluster shares one key. |

Not offered on MariaDB, MySQL Community or MongoDB Community Server (MDB).

**Encrypted PXC clusters also encrypt cluster traffic** (`pxc_encrypt_cluster_traffic=ON`), with
one Intranet-CA certificate shared by every member; *Generate per-node certificates* has no
effect on such a cluster. SST uses `xtrabackup-v2`.

The deploy checks every member has its keyring loaded and creates an encrypted test table; a
member that cannot fails instead of coming up unencrypted. The node's **Encryption** tab shows
the result.

## Encrypt data at rest with a keyring file

Without an OpenBao node, tick *Encrypt with a keyring file* on a Percona Server node, a Percona
Server Replication or PXC frame, or a MySQL or MySQL Replication (Community) node or frame. The
keyring is a file on each server, staged before the server first starts:

| Series | Keyring | Master keys in |
| --- | --- | --- |
| 8.4, 9.7 | `component_keyring_file` (global manifest beside `mysqld`, config in `plugin_dir`) | `/var/lib/mysql-keyring/component_keyring_file` |
| 5.7, 8.0 | `keyring_file` plugin (`early-plugin-load`, `keyring_file_data`) | `/var/lib/mysql-keyring/keyring` |

`default_table_encryption=ON` is set where the server has it (8.0.16 and later); on 5.7 tables
are encrypted with an explicit `ENCRYPTION='Y'`. Every cluster member gets a keyring of its own.
A PXC cluster encrypts its cluster traffic exactly as it does with OpenBao, with one shared
Intranet-CA certificate.

A server has one keyring, so the keyring file and OpenBao exclude each other. The InnoDB Cluster /
Group Replication frames and MariaDB do not offer it. The deploy runs the same check as for
OpenBao (keyring loaded, an encrypted test table, and a non-empty keyring file), and the
**Encryption** tab names the keyring file. The file sits on the same disk as the data, so it
protects a copied data directory rather than the host; back it up apart from the data (the
Encryption tab downloads it).

### More than tables

With either keyring, a MySQL-family server can also encrypt:

| Option | Server variables | Where |
| --- | --- | --- |
| *Encrypt binary and relay logs* | `binlog_encryption` | 8.0.14 and later |
| *Encrypt redo and undo logs* | `innodb_redo_log_encrypt`, `innodb_undo_log_encrypt` | 8.0 and later |
| *Encrypt temporary tablespaces* | `innodb_temp_tablespace_encrypt` | Percona Server and PXC, 8.0.16 and later (MySQL Community has no such option) |

Each is written into the config before the server first starts, and the deploy checks it reads
ON. An option the server's release does not have is greyed out with the reason, from the same
table validation uses (`GET /api/catalog/mysql-features`). Binary log encryption and XtraBackup
point-in-time restore exclude each other: the restore replays the shipped binary logs with
`mysqlbinlog`, which cannot read an encrypted binary log file.

### The Encryption tab

A running MySQL-family server with a keyring shows its keyring as it is now: the keyring file
(size, owner, last written), how many keys it holds, the encrypted tablespaces, the encryption
variables and when the master key was last rotated. **Rotate master key** runs `ALTER INSTANCE
ROTATE INNODB MASTER KEY` (and `ROTATE BINLOG MASTER KEY` with binary log encryption on); every
cluster member has a keyring of its own, so it rotates that member only. **Download keyring file**
saves a copy of a keyring file; take a new one after each rotation.

### XtraBackup on an encrypted server

XtraBackup backs up a server with either keyring. The backup carries its tablespace keys under a
random transition key that DBCanvas keeps (sealed, with the stack's other secrets) rather than in
the bucket, and an incremental uses its base's. A restore decrypts with it and writes a new master
key into each restored member's own keyring (`--generate-new-master-key`), so a replica restored
from the primary's backup, or a PXC member restored from another's, needs no copy of anybody
else's keyring. Deleting a backup forgets its transition key.

## Kubernetes (K3D)

Add a **K3D Cluster** frame to run k3s on the stack network. Pods resolve the Intranet DNS and
reach PMM and SeaweedFS by name, and **MetalLB** hands out LoadBalancer addresses from the stack
subnet (8 per cluster, so several clusters can share a stack).

![A K3D cluster node's panel beside a console listing the pods the operator built](screenshots/k3d-cluster.png)

> *A one-node K3D cluster running the Percona Operator for MySQL (PXC), with `kubectl get pods
> -A` in its console: the PXC and HAProxy pods, MetalLB and the operator.*

### Frame options

| Option | Choices |
| --- | --- |
| Nodes | 1–3 k3s nodes (the first is the server) |
| Kubernetes version | Any k3s release in the catalog; newest by default |
| CPU / memory | A total split across the nodes; default 4 CPU / 8 GiB. Validate warns when it is too small (more for sharded MongoDB, async Percona Server or OpenEverest) |
| Disk limits | Read/write MB/s per k3s node |
| Operator | none, **PXC**, **Percona Server**, **MongoDB (PSMDB)**, **PostgreSQL** (Percona), **CloudNativePG**, **Crunchy PGO**, or **OpenEverest** |
| Operator version | Any catalogued release; latest by default |
| Namespace | Defaults to the operator's name |
| Shape | PXC: HAProxy or ProxySQL. Percona Server: group replication (HAProxy or MySQL Router) or async with Orchestrator (HAProxy). MongoDB: replica set or sharded. PostgreSQL: Patroni behind pgBouncer. CloudNativePG: 1–5 instances, optional PgBouncer pooler and kube-prometheus-stack monitoring. Crunchy PGO: 1–5 instances, optional pgMonitor |
| Expose | ClusterIP, NodePort or LoadBalancer per tier (database, proxy/router/pooler) |
| Volumes | k3s local-path, or **Ceph** (needs a Ceph node; volumes can grow); size per pod |
| Backups | A SeaweedFS node and bucket. Percona PostgreSQL and Crunchy PGO need **S3 TLS** on the SeaweedFS node |
| PMM | A PMM node; DBCanvas creates a service token (default lifetime 365 days) so the pmm-client sidecars register |
| Cluster add-ons | **cert-manager** (with version picker) |
| Debugging | *Run the operator under Delve* (Percona operators) |

Database users and their passwords are the node account passwords (`dbcanvas passwords`), like
every other DBCanvas database.

**Operator-specific options** (shown only when the selected operator version supports them):

| Operator | Option |
| --- | --- |
| PXC | Point-in-time recovery (binlog collector) with its own bucket; data-at-rest encryption with OpenBao |
| MongoDB | Data-at-rest encryption (1.13.0+); vector search with mongot (1.23.0+, tech preview); ClusterSync from a PSMDB frame on the canvas (1.23.0+) |
| Percona PostgreSQL | pgvector (2.6.0+); logical replicas, 0–3 (3.1.0+); persistent logging, on by default (3.1.0+); transparent data encryption with optional WAL encryption (3.1.0+, needs OpenBao). Logical replicas and encryption cannot be combined. |
| CloudNativePG, Crunchy PGO | pgvector (created in the application database at bootstrap) |

**OpenEverest** installs the OpenEverest platform from its Helm chart and the Percona operators you
tick (PXC, MongoDB, PostgreSQL; all three by default) through OLM. It creates no database — use
Everest's UI for that, including its backups and PMM. Open it with **Open OpenEverest** on the
panel and sign in as `admin` with `EVEREST_PASSWORD` (`dbcanvas passwords`). Give the frame at least 6 CPU /
10 GiB.

### cert-manager and certificate issuers
Tick **cert-manager** under **Cluster add-ons** to install it before the operator, so the operator
issues database certificates through it instead of self-signing. The k3s node's panel shows
whether cert-manager is actually present.

With cert-manager on, a PXC, Percona Server, MongoDB (1.23.0+) or PostgreSQL (3.1.0+) frame
offers a **Certificate issuer**:

- **Operator's own self-signed CA** (default).
- **Intranet CA** — trusted by every node, pod and the VNC desktop.
- **OpenBao PKI** — a Vault Issuer signing with the Intranet CA through OpenBao (needs an OpenBao
  node). Certificates stop renewing while OpenBao is sealed.

**Host names in the certificates and the Intranet DNS** puts `<service>.<domain>` names in the
certificates and publishes every LoadBalancer Service in the Intranet DNS, so clients outside
Kubernetes can verify host names (`VERIFY_IDENTITY`, `verify-full`). The panel marks each name
**in cert** or **DNS only**.

| Operator | Names | How they reach the certificate |
| --- | --- | --- |
| PXC | `<cluster>-haproxy`, `-haproxy-replicas`, `-proxysql`, `-pxc-N` | `tls.SANs` |
| Percona Server | `<cluster>-mysql-primary`, `-haproxy`, `-router`, `-mysql-N` | `tls.SANs` |
| MongoDB | `<cluster>-rs0-N` | Split horizons (1.22.0+, replica set on a LoadBalancer). Not mongos. |
| PostgreSQL | `<cluster>-ha`, `-replicas`, `-pgbouncer` | Server, replication and pgBouncer certificates issued from the certificate issuer before `cr.yaml`, set as `spec.secrets.customTLSSecret`, `customReplicationTLSSecret` and `proxy.pgBouncer.customTLSSecret`. Needs the Intranet CA or OpenBao issuer; with the operator's own CA the names are in DNS only. The operator then signs its in-cluster Patroni and pgBackRest certificates with its own CA; without Host names, every certificate comes from the issuer. |

### Work with a running cluster
The k3s server node's panel has these tabs (some depend on the operator):

| Tab | What it does |
| --- | --- |
| **Overview** | Operator, namespace, endpoints, cert-manager and issuer |
| **kubectl** | Run kubectl against the cluster |
| **Kubeconfig** | Copyable admin kubeconfig that works from any node in the stack |
| **Users** | Create Kubernetes users (X.509 client certificates) bound to `view`, `edit` or `admin` in a namespace, or `cluster-admin`, and copy their kubeconfig |
| **Operator** | Operator details; with Delve published, an IDE `launch.json` and clone command |
| **cr.yaml** | Edit the live custom resource as a form built from the cluster's CRD. **Review patch**, **Check** (server-side dry run) and **Apply** |
| **Secrets & configs** | View and edit Secrets and ConfigMaps. Values are masked until revealed; every change is dry-run first |
| **Certificates** | Every TLS Secret parsed and checked (dates, chain to `ca.crt`, strict `openssl verify`, key match), refreshed every 30 s |
| **ClusterSync** | Start, pause, resume and finalize a MongoDB ClusterSync |
| **Backups** | Backups, restores, bucket contents and manifests. See [Operator backups](OPERATOR_BACKUPS.md) |
| **Storage** | Volume sizes and use; grow volumes on Ceph |
| **Replication** | State of a cross-cluster replication link, and **Re-seed** |
| **Logical replicas** | Add, remove and re-seed Percona PostgreSQL logical replicas |
| **Diagnostics** | Capture the cluster with `pt-k8s-debug-collector` (pulls its image at the first capture) |

Also:

- **Pod console** (right-click the k3s server node, **Open**): pick a namespace, pod and container,
  then a shell or the database client (`mysql`, `psql` or `mongosh`) already logged in as an
  administrator. The list is read live each time. From a terminal:
  `docker exec -it <k3s server container> kubectl exec -it -n <namespace> <pod> -- bash`.
- **[Kubernetes States](KUBERNETES_STATES.md)**: every pod, workload, claim, service and custom
  resource as a live card, with why something is not healthy and a recording of every change.
- **[Operator Debugger](OPERATOR_DEBUGGER.md)**: what the operator does, pass by pass, and why. Watching
  works on every operator. To read values inside it or stop it, tick *Run the operator under Delve*
  (Percona operators), or make it debuggable later from the page. *Also publish the debugger to the
  host* is only for an external IDE: it opens Delve on a host port (40000 by default), and two such
  clusters need different ports.

### A custom resource of your own

A K3D frame writes its custom resource from the operator's shipped `cr.yaml` and the frame's
options. In a stack file, `k3dCrSpec` gives the whole spec instead: what stands under `spec:`.
DBCanvas fills in what only the deploy knows (the Secrets it made, the SeaweedFS storage
`seaweedfs`, PMM, the certificate issuer), and a field the operator's release does not have is left
out and named in the deploy log. On OpenEverest it is the spec of a `DatabaseCluster` to create.

Operator Summary's **Deploy a copy** writes such a file from a captured cluster, with every change
it made and why at the top. `k3dCopyOf` names the capture; **Make it happen** works only on a
cluster that was deployed with it.

### Replicate one PXC cluster into another
Draw a link between two K3D frames that both run the **PXC operator** and pick the direction.
Both frames need a SeaweedFS backup store. On Deploy:

1. The source's database pods get LoadBalancer addresses.
2. Both clusters deploy.
3. A backup of the source is taken and restored onto the replica.
4. The replica's replication channel is attached.

The **Replication** tab shows the channel state and last error, and **Re-seed** restores the
replica again. Deploy never re-seeds. Removing the link stops the channel and keeps the data.
Replication is one-way only. Start from the *Kubernetes — PXC operator, two clusters replicating*
template.

**Replicate from … over SSL**, on the replica's frame, encrypts the channel; both clusters then take
their certificates from the Intranet CA. **Skip certificate verification** leaves out the host name
check only.

**Point-in-time recovery** (PXC) needs its own bucket. On the replica end it is turned on only
after replication is running.

### Run a PostgreSQL cluster as a standby of another

Draw a link between two K3D frames that both run the **Percona Operator for PostgreSQL** and pick
the direction. The frame the arrow points at is created as a standby cluster (`spec.standby`) of
the other, which the operator runs read-only. On Deploy:

1. The source's primary Service becomes a LoadBalancer.
2. The standby waits for the source to report ready.
3. The source's root CA secret is copied into the standby's namespace, so both clusters'
   certificates chain to it and the standby's replication certificate is accepted. When both
   frames use the Intranet CA or OpenBao as the certificate issuer, nothing is copied: both
   already chain to the Intranet CA. Both frames must make the same choice.
4. The standby's `cr.yaml` gets `spec.standby` with the source's primary address and port 5432.
5. When both frames back up to the **same bucket of the same SeaweedFS node**, the standby's
   `repo1` is the source's repository and `spec.standby.repoName` is set too. The standby is then
   created from the source's backup and can catch up from its archived WAL. Otherwise it streams only.

A standby frame that is already deployed is **deleted with its volumes and created again** as a
standby. Deleting the link promotes it (`spec.standby.enabled: false`), and **Promote** on the
link's panel does that at once and deletes the link. The cluster panel shows the source, the
address it streams from and the repository it reads. pg_tde and logical replicas are not available
on a standby link.

## Kubernetes (kubeadm)

Add a **Kubeadm Cluster** frame for Kubernetes built the way kubeadm builds it. Each node is an
Ubuntu 24.04 container with systemd, containerd, and kubeadm, kubelet and kubectl from
`pkgs.k8s.io` at the release you pick. The kubelet and containerd are systemd units, the control
plane is static pods under `/etc/kubernetes/manifests`, and `apt-mark hold` keeps the packages
where they are — so `systemctl`, `journalctl -u kubelet`, `crictl` and the manifests all behave as
they do on a machine. Its nodes, the control plane included, can run as virtual machines
instead ([Nodes as virtual machines](VM_NODES.md)), on their own kernel, alone or beside container
nodes.

The first node by label is the **control plane**, and it is also the console. Open its terminal:
`kubectl` works as root, `etcdctl` and `etcdutl` match the cluster's etcd, and `ssh <worker>`
reaches every worker without a password. The other nodes are workers.

The nodes need their image, pulled at deploy, or built with the **Build** button Validate shows
when it is missing (`make kubeadm-image` in a source checkout). Kubeadm nodes always run on the
Docker host's own architecture (`arm64` on Apple Silicon).

### Frame options

| Option | Choices |
| --- | --- |
| Nodes | 1–4, default 3: a control plane and up to three workers. With one node, pods run on the control plane |
| Kubernetes version | Any release in the catalog (the newest minor and the three before it); newest by default |
| Stage | **Ready**, **Initialized** or **Prepared** — see below |
| Pod network | **Calico** (enforces NetworkPolicy), **Flannel** (does not) or **Cilium** (eBPF; enforces NetworkPolicy and CiliumNetworkPolicy); Ready only |
| CPU / memory | Per node, on the node's own form. kubeadm wants 2 CPUs on the control plane and 2 GB per node |

### Stages

| Stage | What the deploy does | What is left |
| --- | --- | --- |
| Ready | `kubeadm init`, every worker joined, the pod network installed, every node Ready | Workloads |
| Initialized | `kubeadm init` and the joins, no pod network | Installing one: the nodes are NotReady and CoreDNS is Pending until you do |
| Prepared | Packages, containerd, `/root/kubeadm-config.yaml` and the SSH keys | `kubeadm init --config /root/kubeadm-config.yaml`, then the join command it prints on each worker |

At every stage the control plane has `/root/kubeadm-config.yaml`, the configuration a Ready or
Initialized cluster was built from. It holds three settings a container node needs, explained in
the file: the kubelet does not insist on swap being off, it resolves through the stack's DNS
rather than Docker's, and kube-proxy leaves the host-wide connection-tracking table alone. Build a
Prepared cluster from it (edit it first to change anything else) and the workers pick the kubelet
settings up when they join.

Pick a release a minor behind the newest to upgrade the cluster (**newest of the previous minor**
in the version list, `"kubeadmVersion": "previous"` in a design, follows the catalog: the Cluster
Cadet template uses it): change the apt repository in
`/etc/apt/sources.list.d/kubernetes.list` to the next minor, then follow kubeadm's upgrade
procedure — the control plane first, then each worker drained, upgraded and uncordoned.

The control plane's panel has **Watch Kubernetes states**, which opens [Kubernetes
States](KUBERNETES_STATES.md) on the cluster, and **Open root console**. A [Linux Client](#linux-client)
in the stack can take the cluster's admin kubeconfig as a context named after the frame, pointing at
`https://<control plane FQDN>:6443`, and installs a kubectl matching the frame's release.

Adding a node to a running cluster builds it as a worker and, when the cluster was initialized,
joins it with a new token; the rest of the cluster keeps running. Pods use `10.244.0.0/16` and
Services `10.96.0.0/12`; a deploy refuses a stack network that overlaps either.

## Linux Client

A bare host joined to the stack's DNS and CA, with nothing installed. Use its terminal to install
whatever you need, or tick tools to have them installed at deploy:

| Option | What is installed |
| --- | --- |
| Install kubectl | kubectl matching the K3D frame's Kubernetes version |
| Install Helm | Helm 3 |
| Install cmctl | cert-manager's CLI |
| Install cfssl and cfssljson | `cfssl` and `cfssljson` |
| Install innodump | [`innodump`](https://github.com/PrzemekMalkowski/innodump), which reads InnoDB, MyISAM and MyRocks table files offline |
| Install binlogsum | [`binlogsum`](https://github.com/PrzemekMalkowski/binlogsum), which summarizes a binary log from `mysqlbinlog` output |
| Install gcache-inspector | [`gcache-inspector`](https://github.com/PrzemekMalkowski/gcache-inspector), which reads a Galera `galera.cache` offline |
| Install mydumper | [`mydumper` and `myloader`](https://github.com/mydumper/mydumper), parallel logical backup and restore, from the package for the node's release (none for arm64 Ubuntu 22.04 or CentOS 7) |
| Install reval-summary | [`reval-summary`](https://github.com/nam255199/reval-summary), a summary and health check for Valkey and Redis OSS with an HTML report: the script at the latest release tag. The node has no `valkey-cli` unless you install one, so it builds the reports from a collected directory (`reval-summary --from-dir DIR`) |
| MySQL client / MySQL Shell | Percona Server client and `mysqlsh`, series 8.0, 8.4 or 9.7 (8.4 / 9.7 on Debian 13) |
| mongosh | From Percona Server for MongoDB |
| psql | Percona Distribution for PostgreSQL client, 13–19 |
| ClusterSync | Percona ClusterSync for MongoDB (`pcsm`), installed but not started |
| Use this client for core-dump analysis | See [Core dump](CORE_DUMP.md#setting-up-an-analysis-client). Host directories must be under `GDB_MOUNT_ROOT`. The client runs in a container (it reads the core through bind mounts from the Docker host); the server that crashed can run as a VM |

After deploy, the panel also has:

- **Kubeconfig** — **Copy to /root/.kube/config** merges every running cluster's kubeconfig into
  the node, one context per frame, K3D and Kubeadm alike (a Prepared Kubeadm cluster is skipped
  until `kubeadm init` has run); **Current context** switches between them. Contexts you added
  yourself are kept.
- **Sample Client Code** (also on the right-click menu) — generates and runs a client program for
  any database in the stack. See [Sample Client Code](SAMPLE_CODE.md).

**CentOS 7** (`EOL=on` only): pick `centos (end of life)` / `7`. Yum points at
vault.centos.org and `percona-release` is installed. It has no systemd, so services do not run;
the terminal, file drops, Sample Client Code, kubectl/Helm/cmctl and the database clients
(MySQL 8.0, psql 13, no ClusterSync) work. No core-dump analysis. See
[Sample Client Code](SAMPLE_CODE.md#centos-7).

## Vector search on MongoDB (mongot)

Tick **Vector search** on a **PSMDB Replica Set** or **PSMDB Sharded** frame to enable
`$vectorSearch` and `$search`. DBCanvas runs one mongot (Percona Search for MongoDB) per replica
set, on its first member; a sharded cluster gets one per shard.

- Needs PSMDB 8.3 or later; ticking the box moves the frame to 8.3.
- Needs Oracle Linux 8 or 9, or Ubuntu 22.04 or 24.04.
- Not on a standalone node — use a one-member replica set.
- If the member running mongot stops, `$vectorSearch` fails while ordinary queries keep working.
- Search indexes are not part of a backup; mongot rebuilds them.

On a K3D frame with the MongoDB operator 1.23.0 or later, the same box enables the operator's
mongot. It is a **tech preview**. With search on, a replica set exposed as LoadBalancer gets an
extra LoadBalancer Service per member and one for mongot's metrics (9946) and health (8080).

## pgvector on PostgreSQL

Tick **pgvector (vector similarity search)** on a PostgreSQL node or a Patroni, repmgr, PostgreSQL Replication or Spock
frame. Every member gets the `vector` type, the distance operators `<->`, `<=>` and `<#>`, and
HNSW and IVFFlat indexes. The extension is created in `postgres` and `template1`, so databases
created later have it. The deploy log reports the pgvector version.

On a K3D frame it is available for the Percona PostgreSQL operator (2.6.0+), CloudNativePG and
Crunchy PGO.

## Pool PostgreSQL connections with PgBouncer

A **PgBouncer** node pools connections for exactly one PostgreSQL node or Patroni, repmgr,
PostgreSQL Replication or Spock cluster. Draw an association line from the backend to the PgBouncer node. Clients connect
on port **6432** and select a pool by database name. The node's **Pooling** tab has admin-console
commands (`SHOW POOLS`, `SHOW SERVERS`). A running PgBouncer appears in Database Explorer and
Sample Code.

| Option | What it does |
| --- | --- |
| `pool_mode` | transaction (default), session or statement |
| `max_client_conn`, `default_pool_size`, `min_pool_size`, `reserve_pool_size`, `max_db_connections`, `server_idle_timeout` | Pool sizing; defaults 500, 20, 0, 0, 0, 0 |
| `ignore_startup_parameters` | Default `extra_float_digits,options,search_path` |
| `auth_type` | `scram-sha-256` (default), `md5`, `cert` or `trust`. `cert` needs **Generate certificate from Intranet CA**, disables the admin console over the Unix socket, cannot be used by simulators, and makes auth_query ineffective |
| auth_query | On by default: any PostgreSQL role can connect without being listed in `userlist.txt` |
| Routing | `rw` (a pool on the writable member), `rw-ro` (adds `<database>_ro` on a standby; Patroni, repmgr, PostgreSQL Replication), `mesh` (one pool per member; Spock). Blank follows the backend |
| Pooled database | What the named pools open |
| Follow the writable member | On by default: re-points the pool after a failover without dropping clients |
| Probe interval | Seconds between checks; default 5 |
| `server_tls_sslmode` | How the pool connects to PostgreSQL; default `prefer` |

In a [stack file](CLI.md#compose-entries): kind `pgbouncer` (`to=` the backend, `mode=` the pool mode).

## Client authentication on PostgreSQL (pg_hba)

Every PostgreSQL node and Patroni, repmgr, PostgreSQL Replication or Spock frame has **Client authentication**: the
password method (`scram-sha-256` by default, `md5`, `trust` or none), and **Also accept client
certificates**, which adds a certificate rule above it:

```
hostssl all all 0.0.0.0/0 cert
host    all all 0.0.0.0/0 scram-sha-256
```

The form previews the rules in order. With the certificate rule on, every client connecting over
TLS must present a certificate, including a PgBouncer in front (DBCanvas gives it one). The option
needs the node's own certificate turned on.

## Back up and restore

**SeaweedFS targets.** Databases that back up to SeaweedFS pick a bucket on it. pgBackRest needs
the SeaweedFS node's **S3 TLS** on; Barman cloud works over plain HTTP.

**PostgreSQL Backup tab.** A PostgreSQL node or cluster with a backup store gets a **Backup** tab
with **Backup now** and, under *How to back up and restore*, ready-to-paste commands for listing,
checking WAL archiving, incremental backups, retention and point-in-time restore. Standalone and
Patroni use pgBackRest, and so does a PostgreSQL Replication frame. A **repmgr** frame's **Backups** setting chooses *pgBackRest* or *Barman
cloud*; it is a deploy-time choice, and either keeps working after a switchover.

**Query Analytics.** PMM's QAN needs `pg_stat_statements` or `pg_stat_monitor`. On a PostgreSQL
node, Patroni frame or PostgreSQL Replication frame with PMM picked, choose one under **Query Analytics extension**.

**Operating repmgr.** Every repmgr member has a **repmgr** tab with ready-to-paste commands for
`cluster show`, `node check`, switchover (with `--dry-run` first), manual promote/follow/rejoin,
and starting or stopping repmgrd. Switchover works because the deploy sets up SSH between the
members of each repmgr cluster.

## Browse and manage S3 backups (SeaweedFS)

A running SeaweedFS node's panel browses its buckets, so you can confirm a backup landed without
opening a shell. Backups nest under prefixes such as `pbm/<cluster>/` and
`pgbackrest/<cluster>/repo1/`.

**Files…** (or **Bucket file manager** on the right-click menu) opens a two-pane manager:
download, upload (drag and drop), delete, and copy objects between buckets, on the same or another
SeaweedFS node. Deleting a folder asks first.

![The SeaweedFS node's Buckets tab — a browser over what the databases wrote](screenshots/seaweedfs-buckets.png)

> *A PBM snapshot of a replica set in `mongo-backups/pbm/psmrs-00`.*

## Mirror packages and images with a Repository node

A **Repository** node mirrors the Percona package repositories and runs a container registry, so
nodes and K3D frames install from it instead of repo.percona.com and Docker Hub. Use it to
rehearse an air-gapped site or to avoid downloading the same packages repeatedly. It holds only
what you list:

| Setting | What it holds |
| --- | --- |
| OS releases and architectures | Any of Oracle Linux 8/9/10, Ubuntu 22.04/24.04, Debian 12/13; amd64 and/or arm64 |
| Package repositories | By repo.percona.com name (`ps-84-lts`, `ppg-17`, `psmdb-80`…), optionally pinned to versions and narrowed to package names or globs. Dependencies in the same repository come along. Without a version, only the newest build |
| Operator releases | PXC, PS, PSMDB, PG: source, manifests rewritten for this registry, their images, and Helm charts under `/charts` |
| Extra images | Any registry |
| Debug symbols | Off by default |
| Download from | **Auto** (default): HTTPS, falling back to HTTP for a file HTTPS fails or stalls on. Or **HTTPS only** / **HTTP only**. Can be changed on a running Repository; the next sync uses it |

**Stalled downloads recover.** A download that slows below 1 KiB/s for 30 seconds is dropped and
resumed from where it stopped, from the same origin or (in Auto) the other one, up to five rounds.
Each retry is a line in the Sync log. Before, one connection that went silent mid-file hung the
whole sync, and every node waiting on the mirror with it.

**Use it from a node.** Nodes and frames that install from Percona have a **Repository** field.
By default anything the Repository does not carry still comes from repo.percona.com. Tick
**Strict** on the Repository node and the nodes using it disable the upstream Percona
repositories, so a missing package fails the install and is named, which shows whether a mirror
is complete. OS repositories are left alone. Repositories added later are used on a node's next
install.

**Use it from a K3D frame.** The frame's Repository field makes k3s pull images through the
registry. Tick the architecture k3s runs on the Repository; Validate warns if they differ.

The panel has **Overview** (contents, disk use, *Re-sync from upstream*), **How to use**
(copyable steps for yum/dnf, apt, operators and Docker), **Add packages** and **Sync log**. The
registry is on port 5000 inside the stack and on a published host port outside it. The first
deploy includes the first sync, so a long list makes a slow first deploy.

## MClusterAdmin

A node running [MClusterAdmin](https://github.com/PrzemekMalkowski/mclusteradmin), a web panel for
MongoDB topology, sharding, current operations, slow queries, indexes, users and oplog. Its UI is
published on a host port. It draws no lines: enter the connection URI in its own UI. amd64 image
(emulated on arm64).

Tick **Add MClusterAdmin credentials** on a MongoDB node or cluster to create two accounts
(SCRAM-SHA-256) on it, including every shard of a sharded cluster:

| Account | Roles | Default password |
| --- | --- | --- |
| `madmin` | `clusterMonitor`, `clusterManager`, `hostManager`, `dbAdminAnyDatabase`, `readAnyDatabase`, `userAdminAnyDatabase`, `read` on `local` | `MCLUSTERADMIN_PASSWORD` |
| `madmin-ro` | `clusterMonitor`, `readAnyDatabase`, `read` on `local` | `MCLUSTERADMIN_RO_PASSWORD` |

The passwords can be overridden on the MClusterAdmin node, whose panel shows them.
**Read-only panel** disables every write in the UI; sign in as `madmin-ro` to match.

## Big Hole

[Big Hole](https://github.com/zelmario/Big-hole) is a browser-only viewer for MongoDB
`diagnostic.data`: drag a folder or support tarball onto the page and it charts every metric. It
connects to nothing; nothing you open leaves your browser.

It is an install option, like the other tools: **Install Big Hole** on a MongoDB node, on a replica
set or sharded cluster (every mongod member serves it; mongos does not), or on a Linux Client (not
CentOS 7). nginx serves it from the node on port 8070, published to the host, and the node's panel
links to it. The files are built into the `dbcanvas` binary at a pinned upstream commit, so there is
no image to build.

> [!NOTE]
> Open it on `localhost`. Over plain HTTP on another host name the browser denies the storage it
> needs and decoding fails partway. When you browse DBCanvas remotely, the panel gives you the
> `ssh -L` command to use.

[FTDC Summary](FTDC_SUMMARY.md) reads the same files and gives verdicts and findings instead of
every chart.

## Work with deployed nodes

![A deployed PXC node's panel — what it is, where it is, and how to open a console](screenshots/node-panel.png)

> *A deployed node's panel: version, image, ports, container, credentials, certificate, and a root
> console.*

**Settings fixed at deploy.** Once a node or cluster is deployed, the settings only a deploy
applies are locked in its form: its name (host names come from it), version, GTID, package proxy,
certificate and its lifetime, replication mode, port export and the like. Settings the panel can
apply to the running servers stay editable, with their own apply button: PMM monitoring on a PXC
cluster and the Orchestrator link on a replication cluster.

**Re-issue a certificate.** A database node's **Certificate** tab shows its server certificate
and re-issues it from the Intranet CA, valid for the minutes, hours or days you enter — a short
lifetime is how to test expiry. The files are replaced where they are installed and the server
keeps running. MySQL-family servers serve the new certificate after `ALTER INSTANCE RELOAD TLS`
(`FLUSH SSL` on MariaDB) or a restart, PostgreSQL after `SELECT pg_reload_conf()` or a restart,
MongoDB after `db.adminCommand({ rotateCertificates: 1 })` or a restart.

### Every password of a stack

**Passwords** in the stack's toolbar lists every account of the stack with its password, by node or
cluster. Members of a cluster that have the same accounts are one entry.

![The Passwords panel beside the canvas, with every password hidden](screenshots/stack-passwords.png)

- A password is hidden until you press **Show**. **Copy** works without showing it.
- **Command** copies a command that signs in and asks for the password; it never contains the
  password. **Link** opens the page to sign in on.
- **Show all** hides everything again after 30 seconds. **Copy all** copies what is listed as text.
- Accounts that only DBCanvas or an operator uses, such as replication and monitoring, are behind
  **N more**. Search finds them too.
- **Open node** opens the node's own panel.

The passwords are those the node was deployed with, so they stay right when a
[password setting](CONFIGURATION.md#node-passwords) changes later. A password you change inside a
database is not known to DBCanvas. On a node deployed by an older version, a few accounts were not
recorded, such as PMM's own account on a MySQL, PostgreSQL or Valkey server: those come from the
settings, and say so. A node that is not deployed yet has none to show.

**Kubernetes clusters** are read when you open the panel, because the operators generate and
change passwords themselves; nothing read is stored. Each entry names the Secret it came from:

| Operator | What is listed |
| --- | --- |
| Percona for MySQL (PXC, PS) and MongoDB | The system users in the cluster's Secret, and the users you declare under `spec.users` |
| Percona for PostgreSQL, Crunchy PGO | One account for each user Secret, those you add later included |
| CloudNativePG | The application's account, the superuser when it is enabled, and the `spec.managed.roles` that have a password Secret |
| OpenEverest | The first admin password, and the accounts of each database it created |

A cluster that is stopped or does not answer within 10 seconds says so, with **Try again**, and
the rest of the list is there meanwhile. On a [kubeadm cluster](#kubernetes-kubeadm) DBCanvas does
not know which databases you installed, so their accounts are not listed.

In a [shared session](SHARED_SESSIONS.md#hide-secrets) with **Hide secrets**, guests see the accounts
without the passwords. From a terminal: [`dbcanvas passwords STACK`](CLI.md#the-accounts-of-a-stack).

### The canvas
**Lanes.** The canvas arranges itself by role, in lanes from left to right: **Access & Infra**
(Intranet, VNC, Linux Client, Repository), **Identity & Secrets**, **Apps & Clients** (simulators,
MClusterAdmin), **Proxies & HA**, **Data** (databases, clusters, Kubernetes), **Storage & Backup**
and **Observability** (PMM). A cluster is one block in its lane, its members rows one under another
(name, role, state), so a cluster grows down rather than across and every lane fits; a lane with
more than four blocks, or whose blocks would stand taller than a window, wraps into another column,
so two clusters in one lane stand side by side. Within a lane, a card linked to cards in the next
lane stands level with them (a cluster's SeaweedFS beside that cluster), so the lines between two
lanes do not cross. It re-arranges whenever a card changes size, so nothing overlaps. Drag a card or
a cluster up or down its own lane to change its place there (it cannot leave its lane, and it drops
into the slot nearest where you let go); it then shows a pin, and **Tidy layout** — in the canvas
tools while any card is placed by hand, and under **View** — puts every card back in order by role,
then by links, exactly as a new stack is laid out, and fits the stack. Undo puts the hand-placed order back. A stack opens fitted to the
canvas, or where you left it if that view shows every node.

**Connections.** Only real relationships are lines. Links you draw and relationships set in
properties are drawn the same way and counted together ("Saved · 10 nodes · 6 connections"; hover
for links and relationships apart). Lines find their way round the cards: through the gaps between
lanes, between the columns of a lane that has wrapped, and above or below them — never through a
card they do not join. A line takes few bends; lines from different cards that share a stretch run
side by side instead of on top of each other, and lines from one card to several share a trunk
before they part. A line's label goes on a stretch of it where the pill covers no card and no other
label. They run in the
direction of the request (client → server; PMM → what it monitors), and attach to a cluster rather
than one member. Once the stack is deploying, each line shows its state: grey dashed **waiting**,
orange moving **configuring**, green **ready**, red **failed** (click a failed line for its node's
deployment log). Click a line for what it is in the side panel. A line's label is a word (**LDAP**,
**keys**, **backup**, **SSO**); hover it for the whole sentence. When several lines from one card, or
into one card, say the same thing, only the first carries the label. Two clusters in one lane, one
above the other, are joined straight across the gap between them (replication between them, with its
label there). The side panel's **Connections** tab lists
what the selected card or cluster is connected to; while it is in front, the canvas lights those
connections and fades the lines and cards they do not touch (a faded card keeps its status dot and
live figures), and "Showing pg-01's connections" says so on the canvas, with **Show all**. On the
panel's other tabs the canvas is not faded.

The implied relationships are badges, not lines: the Intranet's **DNS · CA for all N nodes**, a
**PMM** badge on each monitored cluster's title bar (and under a monitored card), **Repo** under a
card that installs from a Repository, and "monitors 2 targets" under PMM; hover a badge for the
whole sentence. Their lines are drawn, dotted and without a label, only for the selected node or
cluster.

**Connect by dragging.** A service and what uses it can be connected by drawing a line between
them, from either end: from a cluster's or a node's handle onto a service's card, or from the
service's handle onto the cluster or node. The services are PMM (monitoring), Orchestrator
(topology management), Keycloak (single sign-on), Samba AD and the Intranet (LDAP logins, the
Intranet through its OpenLDAP), OpenBao (encryption keys), a Repository (package and image
mirror), SeaweedFS (backups) and Ceph (a K3D cluster's volumes). A line to the Intranet sets it as
the LDAP directory of a Percona Server, PXC, PostgreSQL, PSMDB or PMM node or cluster (a PSMDB
Replica Set or Sharded cluster included), and turns
on LDAP authentication on a Valkey node or cluster (Oracle Linux only); Kerberos is offered with
Samba AD only. While you drag, everything that can take the connection is outlined; next to the pointer,
a label says what the drop would do ("pxc-01 keeps its encryption keys in bao-01"), or why the
card under it cannot take it ("proxysql-01 (ProxySQL) can't log in through Keycloak"), outlined in red.

Dropping opens a box beside the drop with what DBCanvas sets up for that connection at deploy (the
OpenBao mount and keyring plugin, the PMM user and its Query Analytics source, the LDAP bind, …),
the choices the settings panel offers with it (Kerberos with LDAP on PostgreSQL and PSMDB, WAL
encryption with OpenBao on PostgreSQL), and what else it changes (it replaces another PMM server,
or turns the keyring file off). **Apply** (or Enter) fills in the same setting the panel has, and
opens the panel on it; **Cancel** (or Esc) leaves the stack as it was. Dropping onto an existing
connection offers **Disconnect**. A deployed cluster or node is changed in its panel, which says
what can still be applied to it; the box says so and offers **Open settings**. A connection the
panel does not offer is refused for the same reason the panel gives, such as LDAP on MySQL 5.7, or
Keycloak and Samba AD on the same PostgreSQL or PSMDB node.

**Connect to**, in a node's or a cluster's right-click menu, lists the services on the canvas it
can use and opens the same box for the one picked, without dragging.

**Live and Health.** Once a stack is deployed (or deploying) its cards show their live figures (a quiet "…" until a node's first sample, and "not running" only for a node that is not), and
the **Health** badge ("No alerts", "2 alerts") opens the alerts, timeline and trends: on **Alerts**
when any are open, else on **Trends**. Each deploy is on the **Timeline**, its start (and who asked
for it) and how it ended, among the failovers and alerts it may explain, and marked under the Trends
charts. **View** sets the refresh interval, card detail (strips, or strips and a table per cluster),
**Tidy layout** and **Fit stack** (every lane, its whole band, with a margin all round in the free
area — below the stack's header, beside the side panel when it is open, above the minimap —
zoomed out from 100% as far as 50% when it needs to be;
double-clicking empty canvas does the same). Opening a stack fits it the same way. The fitted view
follows the canvas when the browser window is resized or the side panel opens or closes; once you
pan or zoom, the view stays where you put it, with the selection kept in it. Once the stack is
deployed, the legend at the bottom left explains the line styles.

**Keyboard.** Tab reaches the canvas like any control; it starts on the top-left card. The arrow
keys move to the nearest card in that direction, Enter (or the menu key) opens the selected
node's or cluster's menu, and **]** and **[** step through the selected node's connections, each
shown in the side panel. Escape goes from a connection back to its node, from a cluster member to
its cluster, then clears the selection. Delete asks first, naming what goes, for a node, a
cluster or a connection alike. A screen reader hears each card as it is reached: its name, type
and state.

**Clusters have a menu too.** Right-click a cluster's title bar for the same kind of menu as a
node's: its name and type, **Settings** (its panel), **Console** on any running member, the
cluster's own operations (switchover, rebuild, rolling restart and the rest, as a member's
**Cluster** group has them) and **Delete cluster…**, which asks first.

**Minimap.** The map at the bottom left shows the whole canvas; click or drag in it to move the
view. It never covers the design: while a card or cluster is under its corner it folds to a
**Map** button by itself and opens again once the view moves them clear (click **Map** to see it
anyway). Its **−** folds it on purpose, remembered in this browser.

**One toolbar.** The stack toolbar is the same in Canvas and Table: in the table, what only the
canvas has (card detail, re-arranging) stays where it is, greyed, with "On the canvas only" under
it. The tools along the bottom are **Add**, which opens the Add menu in either view, and, on the
canvas, zoom out, zoom in and **Fit stack**. **Export** takes the stack out as a **Stack file** or a template,
**Insert template…** merges a saved template into the canvas, and sharing the live session is
**Share** in the top bar. Canvas or Table is remembered for each stack. **Destroy…** asks first,
in a dialog that names the stack and how many nodes it removes.

**The side panel.** Everything about the selection is in the column on the right, and nothing about
a node opens over the canvas. It is there only while something is selected: click a card, a cluster
or a line, and **✕** or Esc closes it; the canvas ends where it begins and refits to the space left.
Its header is the selection's name and state (**not deployed**, **configuring**, **running**,
**running, not complete**, **stopped**, **failed**),
the pin and **✕**. Under it is what can be done to the selection, as buttons that say so: **Console**,
**Files** and **Restart** on a running node (**Start** on a stopped one), and **More** for the rest —
**Investigate** (Logs, Activity, pt-stalk, Packets, FTDC, those its engine has), the copy commands,
**Stop** — with **Delete…** last, after a rule; a cluster has **Delete cluster…**. Both ask first, and
while a deploy runs they are greyed with the reason under them. The tabs follow: **Settings** — or
**Manage**, once a node with a manager is running (its Overview, Credentials and the rest); for a
running node **Live details** (its role, problems, CPU, memory, disk, I/O and network, with links
into PMM and the tail of its error log), which the panel opens on, and for a database or proxy
**Activity**; and **Connections** — what it is connected to, the drawn lines first and then the
implied ones, each one a click away. The pin keeps the panel on that node while you select others;
click it again to follow the selection. The column is as wide as you drag its left edge (360 px to
start with, 440 px for a manager or a cluster) and keeps that width on every tab but Activity, whose
tables grow it over the canvas without moving the canvas. A node's own tabs (Overview,
Credentials, Backup, …) stay on one row; those that do not fit are under **More**, which shows the
open tab's name when it is one of them. A cluster's settings are in sections, in the same order for
every engine: **General**, **Replication**, **Security**, **Backup**, **Monitoring** and **Tuning**.
Each heading says what the section holds now ("PMM: pmm-01", "Certificates · LDAP", "Defaults");
click it to fold the section, which stays folded for every cluster in this browser. The
**Deployment** panel is the bottom of the same column: while a deploy runs it opens with the node
being built at the top, and the selection's part folds to its header. A row has a console button
once that node's container runs. A cluster's nodes run before the
cluster is finished: until an operator has built its database, the panel and the stack's status say
**configuring** and what they wait for. While a deploy runs, nodes and
clusters cannot be added or removed (the right-click menus, templates and a cluster's +/− say it
waits until the deploy finishes); settings, lines and positions can still change.

**Canvas or Table.** The switch in a stack's toolbar shows the same stack as a table: one row per
node, grouped by cluster with the primary first, with its role, status, address, what it connects
to and, once deployed, its CPU, memory, disk, QPS/TPS, connections and lag. **Columns** chooses
what is shown. Click a row to show it in the side panel; double-click to find it on the canvas.
The [Stacks page](#the-stacks-page) lists every stack with its state, load and lifetime.

**Addresses.** Once deployed, each Docker node shows the IP address Docker gave its container on
the stack network, on its card and in the table. A K3D cluster lists, under its frame, the
LoadBalancer addresses its Services took from the cluster's pool, with their ports.

**Kubernetes clusters show their database.** A K3D cluster's members on the canvas are its k3s
nodes; once it is deployed, the database the operator runs on them is listed under the frame as
**Database pods**, one per pod in the operator's namespace (the operator's own pod and finished
backup jobs left out). Each says its name and how many of its containers are ready, and is
coloured by its health: green ready, amber starting or not ready, red failed. Click any of them,
or the strip's header, to open the cluster in Kubernetes States. The list follows the Live
refresh interval.

**Deployed versions.** A running node records the exact version it deployed (`PS 8.4.10-10`,
`PMM 3.3.1`). It is in the node's properties and in the card's tooltip.

**Web terminals.** Open a root (or service) shell on any node in the browser. Each opens as a tab
of a [working window](#working-windows), and keeps running while you are elsewhere. A console needs
the node's container, not the node: **Console** is offered as soon as the container runs — while
packages are being installed and the server configured, and after a set-up that failed — in the
side panel, the right-click menu, the Table view and on the node's row of the **Deployment** panel.
The set-up may restart or replace the container, which closes the console; open it again. Nodes
whose image has no shell have no console, file manager or upload: Stock Sim, Performance Sim,
Pager Panic, Cluster Cadet and MClusterAdmin.

![A live per-node web terminal, querying the cluster it is running on](screenshots/terminal.png)

**Copy files onto a node.** Drag files or a folder from your desktop over the canvas: every running
node that can take them is outlined, and the one under the pointer says where a drop goes
("Drop to copy 2 files → pg-01:/tmp"). Drop, and a card in the bottom-right corner shows the
copy: what is copied and where, and how far it got; **Cancel** stops it while it is still
uploading, before anything is written to the node. **Upload files…** in the node's right-click menu
(beside **Files**) does the same without a drag. Files land in `/tmp`. When the copy is done, the
card says so and offers **Show in Files**, which opens `/tmp` in the file manager to move them on;
it goes by itself after a few seconds (not while the pointer is on it). A failed copy's card says
why and stays until you close it. The card stays on screen while you go to other pages.

![Dragging a file onto a node](screenshots/file-drop.png)

**File manager.** Right-click a running node and choose **Files** to browse, upload,
download, create, rename, change permissions, delete and edit files. **Split** opens a second
pane on another node for copying between them. **Go to…** beside the node lists the engine's
data, log and configuration directories that exist on that node, plus `/var/log` and `/etc`.

![The File Manager browsing a node's filesystem](screenshots/file-manager.png)

**Reach a node from your own machine.** When `CONTAINER_BIND_IP` keeps published ports on the
server's loopback, set `SSH_FORWARDING_HOST` under `env:` in `~/.dbcanvas/config.yaml` to the server's SSH address (`10.0.0.7` or
`10.0.0.7:2222`). Right-clicking a running node then offers **SSH tunnel command** under *Copy*, an
`ssh -L` line forwarding every port the node publishes:

```
ssh -L 8443:127.0.0.1:8443 -L 8080:127.0.0.1:8080 dbuser@10.0.0.7 -p 22
```

Without `user@` in the setting, the login is your user name on the DBCanvas machine. Ports are read when you
click, since they change when a container restarts.

**Open a shell on a VM node from the host.** Right-clicking a running node that runs as a virtual
machine offers **limactl shell command** under *Copy*: a `LIMA_HOME=… limactl shell <instance> sudo -i`
line for a root shell from the DBCanvas machine.

**Add DNS records.** The Intranet's **DNS** tab adds custom **A** (including wildcards such as
`*.apps`), **CNAME** and **PTR** records. A custom record replaces the automatic one with the
same name or address, survives redeploys, and is removed with the stack. Each has a copyable
`dig` command.

**Diagnostics captures.** From a running node's **Diagnostics** tab, capture and download
**pg_gather** (`GatherReport.html`) on PostgreSQL, **pt-stalk** with `pt-summary` and
`pt-mysql-summary` on MySQL/PXC, or a **pt-k8s-debug-collector** dump on a K3D server node. Open
a pt-stalk archive in [Stalk Summary](STALK_SUMMARY.md) and a cluster-dump in
[Operator Summary](OPERATOR_SUMMARY.md).

## Templates — save a topology, deploy it again

A **template** is a saved canvas design — nodes, clusters, links and options — that you can reuse.

**Built-in templates:**

| Category | Template |
| --- | --- |
| Getting started | Starter — Percona Server |
| MySQL | PXC + ProxySQL + PerfSim · Percona Server replication + Orchestrator · InnoDB Cluster |
| PostgreSQL | Patroni + HAProxy · PostgreSQL + pgBackRest |
| MongoDB | PSMDB replica set + PBM · PSMDB sharded cluster |
| Valkey | Valkey Cluster |
| Kubernetes | Kubernetes — Percona Operator for MySQL (PXC) · Kubernetes — PXC operator, debuggable · Kubernetes — PXC operator, two clusters replicating · Kubernetes — Percona Operator for PostgreSQL · Kubernetes — Percona Operator for MongoDB · Kubernetes (kubeadm) + Pager Panic · Kubernetes (kubeadm) + Cluster Cadet · Kubernetes (kubeadm, VM nodes) + Cluster Cadet · Kubernetes (kubeadm, Cilium) + Cluster Cadet |
| All in One | All-in-One playground |

Every one except the four Kubernetes (kubeadm) templates (Pager Panic, Cluster Cadet) includes a PMM server monitoring its databases.
They do not pin minor versions, so they deploy with whatever this installation's catalog offers.
Built-in templates can be applied and exported but not edited or deleted.

**Use a template:**
- **New stack → Start from** seeds a new stack.
- **Insert template** in the designer merges one into the current canvas. Ids are renewed,
  one-per-stack nodes (Intranet, Keycloak, VNC…) are not duplicated, clashing labels get a
  suffix (`pxc-1` → `pxc-1-2`), and the block is placed clear of existing nodes. Any change is
  reported.

**Save a template:** **Export → Save as template…** in the designer toolbar (**Export → Stack
file** downloads the stack itself instead). Passwords and secrets, host
paths and fixed host ports are not saved; they fall back to this installation's node
passwords and auto-assigned ports.

**Share:** any template can be **exported** to `.json` and **imported** into another installation.

## Around the stacks

### Scratchboard
Boards of cards for notes, conversions and reading pasted output. Paste or drop text on a board
and it opens in the card that reads it: a certificate in the TLS Inspector, an EXPLAIN in the
EXPLAIN reader. When it is clearly one thing the card opens at once, with **Open as something
else** for a moment after; when it could be several, the board asks which. Right-click to add any
card; select text in a card to open it in another. ⌘K finds every card by name and opens a new
one.

- **Boards:** **+** adds one, double-click a tab to rename, **×** removes. "Send to Scratchboard"
  lands on the open board.
- **Cards:** grow with content until resized; double-click a title bar to collapse; the palette
  sets colours.
- **Arrows:** drag the dot on a card's right edge onto another card; click an arrow to remove it.
- **Undo** (Ctrl/⌘+Z) restores a closed card, cleared board or removed arrow.
- **Search** finds text on every board.
- **Board → Export / Import** saves a board as `.json` (Secrets included). **Download as
  Markdown** and **Copy as Markdown** give its text.

| Card | What it does |
| --- | --- |
| **Quick Note** | Text with Markdown preview |
| **Checklist** | Steps to tick off |
| **Transformer** | JSON pretty-print, minify, sort keys; JSON ↔ YAML; Base64 and URL encoding |
| **TLS Inspector** | A PEM bundle, CSR or Kubernetes TLS Secret: fields, plain-English summary, chain and key checks, host-name coverage |
| **Text Diff** | Side by side or inline; optionally JSON/YAML by meaning |
| **Certificate Compare** | Two certificates with differences highlighted |
| **Secret decoder** | Every key of a Secret decoded, masked until shown |
| **GTID sets** | Union, differences (errant transactions), containment, counts |
| **Log time** | Epoch, ISO 8601, MySQL, PostgreSQL and mongod timestamps converted, in any time zone |
| **Database units** | Decimal and binary byte sizes, `my.cnf` suffixes, page counts, durations |
| **MongoDB values** | ObjectId creation time and Extended JSON wrappers |
| **Connection URI** | A MySQL, PostgreSQL or MongoDB URI (or libpq string) split into parts, password masked, TLS behaviour explained |
| **Log filter** | Keep or drop lines by text or `/regex/`; collapse near-duplicate lines |
| **Query digest** | A MySQL slow log summarized as pt-query-digest 3.x does |
| **Redactor** | Masks addresses, host names, e-mails, user names, secrets and more, consistently; a mapping table shows originals on demand |
| **JWT / OIDC decoder** | Header and claims with times, Keycloak roles, signature check against a pasted key, and warnings |
| **Replication status** | MySQL `SHOW REPLICA STATUS`, MongoDB `rs.status()` and PostgreSQL replication views read into a verdict per channel or member |
| **Config compare** | Two `my.cnf`, `SHOW VARIABLES`, `postgresql.conf`, `pg_settings` or `mongod.conf` compared by meaning |
| **EXPLAIN reader** | MySQL or PostgreSQL EXPLAIN as a tree with findings |
| **InnoDB status reader** | `SHOW ENGINE INNODB STATUS`: deadlocks, semaphores, history list, buffer pool, LSN |

**Send to Scratchboard** is available from the K3D **Certificates** tab (certificates only, never
`tls.key`), **Secrets & configs**, the **cr.yaml** form, and Log Summary. The Database Explorer's
**Explain** tab has **Read it in Scratchboard**, which opens the plan in an EXPLAIN reader card.

**Privacy.** Boards are temporary: closing or reloading the browser drops them. The pin on a tab keeps
that board: it is saved to your account, encrypted, on the DBCanvas server. **Settings → Preferences →
Scratchboard → Temporary only** turns keeping off and deletes kept boards. Card content is
never written to browser storage, and every card runs in the browser. In a shared session cards
are hidden from guests unless you click the eye on a card.

### Notifications
The bell shows when a deployment starts and how it ends: **Deployment complete**, or **Deployment
failed** with the nodes that failed, once every node is running or has failed. It also shows data
generation results, stacks destroyed or **expiring soon**, completed backups and high resource
usage. Click a notice about a stack to open that stack. **Recent activity**, beside the stacks list
on the Stacks page, lists the same notices, with the same links.

### The workspace
DBCanvas is one window: an **icon rail** down the left, a **top bar**, and the page you are on.

The rail has **Stacks**, **Database Explorer**, **Data tools** (Data Generator, Query Runner,
Benchmark, Sample Client Code), **Diagnose**, **Scratchboard** and **Kanban**, with **API** and
**Settings** at the bottom. Data tools opens a menu of its pages; the arrow keys move through it and
Escape closes it. Hover a rail icon for its name.

**Diagnose** is one page with a tab per tool: **Log Summary**, **Stalk Summary**, **FTDC**,
**Packets**, **Core dump**, **Investigations**, then the Kubernetes tools, **States**, **Operator
Summary** and **Operator debugger**. It opens on the tab you used last, each at its own address (`#diagnose/logs`,
`#diagnose/ftdc`, …), and each tab keeps its work while another is shown. A tab that cannot read
the node you are working on is greyed, with the reason under the tabs (FTDC reads MongoDB only,
Stalk Summary MySQL only); it still opens, for an uploaded file.

The top bar shows where you are (**Stacks / my-stack**; click **Stacks** to go back to the list),
**Refresh** for pages that read from the server, the **search** box, who is in a shared session,
**Share**, notifications, and your avatar's menu (theme, Profile, Sign out). ⌘K (Ctrl+K) finds a
page, a Diagnose tab (by its tab name too: "ftdc" finds **Diagnose › FTDC**), a Scratchboard card,
a stack, a node or a deployment template from anywhere: Enter opens a page or a stack, a card opens
a new one on the Scratchboard, a node opens its stack with the node selected, and a template opens
**New stack** with it chosen. It also runs commands, listed first under **Commands**: for the stack
on screen **Deploy**, **Validate**, **Add a node**, **Health and history**, **Destroy…**, Table or
Canvas and **Fit**; anywhere **New stack**, the theme, **Share a live session**, **Keyboard
shortcuts** and **What's new**. A command that cannot run now says why on the canvas.
Press **?** (outside a text field) for the keyboard shortcuts; your avatar's menu has the same list.

A page you leave keeps its state (scroll position, filters, a run in progress) and stops polling
while it is not on screen. The address names the page (`#benchmark`), so a link or a reload opens it.
A stack has an address of its own, `#stacks/6`, and a selected node adds its id
(`#stacks/6/ps-01`): copy it to share or bookmark exactly what you are looking at. `#stacks` (and
the rail's **Stacks** button) is always the list.

### The node you are working on
Every tool picks what it runs against with the same picker: stacks, then their clusters and nodes,
with whole clusters and proxies listed as such. Type to narrow it; a target a tool cannot use is
greyed with the reason. The node you pick last, in any tool, is the one the others start on: pick
ps-01 in Benchmark and Query Runner, Packets, pt-stalk and the Database Explorer open on ps-01 too.
A tool you have already pointed somewhere keeps its choice; picking a proxy or a whole cluster
leaves the shared node as it is. It is kept for the browser tab, so a reload keeps it and a new
window starts fresh.

A running node's **Investigate** — in its right-click menu, and as an icon in its properties
panel's header — opens **Logs**, **Activity**, **pt-stalk**, **Packets** or **FTDC**, those its
engine has, with that node picked there and in every other tool. Investigate writes the node into
the address (`#diagnose/logs?target=6/ps-01`); any tool's address takes `?target=<stack>/<node>`,
so a link opens the tool on that node.

### Working windows
Terminals, file managers, node web UIs and VNC desktops open in **windows** that float inside the
page, right of the rail and below the top bar. Drag a window by its tab strip; drag any edge or
corner to resize it (its outline lights up when the pointer is on one); double-click the strip's
empty space (or **□**) to fill the page. **Snap** puts it on the left or right half, the bottom half
or the whole page; dragging the edge two snapped halves share resizes both, and dragging any other
edge of a snapped window frees it at the new size. Each kind of window opens where and as big as you last left
one, in this browser: a file manager first opens at about 70% of the page, a web page or a desktop at
about 90%.

Consoles share a window: a new one joins the front terminal window as a tab. A node has one console
tab, and opening its console again goes back to it; **New console** in the tab's header opens
another session, on the same node or any other running node of the stack. A console takes the
keyboard when it opens and when you choose its tab. A console's tab is its node's name and a status
dot (a second session on the node is "galera02 (2)"; hover for the user and session number); tabs
shrink to fit, and those that do not fit are under **N more**, which lists every tab — the tab you
are on is always in view. Drag a tab along the strip to reorder it, or out
of the strip to give it a window of its own; drag a tab, or a whole window, onto another window's tab
strip to merge them where you drop it ("Release to merge into this window"). **Ctrl+PgUp** /
**Ctrl+PgDn** (or **Ctrl+Shift+[** / **]**) move between the tabs of the window you are typing in.
**Split** shows two tabs side by side in the strip's order, each under its name, the one with the
keyboard marked; click in a pane to type there. Web pages and desktops share a window the same way;
each file manager has its own. Terminals follow the theme, light in Light and dark in Dark, unless
**Terminal** in Settings keeps them always dark; their colours are tuned for each, so yellow and
white stay readable on a light background. **Text size** (the **T** in a terminal window's strip)
makes the text in every terminal smaller or larger, from 10 to 24 px (13 by default); it is kept in
this browser, and Cluster Cadet's terminals use the same size. File managers and web pages follow
the theme.

A window belongs to where it was opened: the page, and on Stacks the stack. Leaving a stack hides its
windows, and coming back shows them as you left them — the sessions keep running and a web page
keeps its page. Closing a window of several tabs asks first, naming them; one tab closes at once.
**–** minimises a window to a pill at the bottom of the page (its last tab's name and
how many more it holds, "galera02 +5"; hover to list them, click to bring it back). The top bar's
**Open windows** list counts windows and lists every one — here first, then the rest under the stack
or page they belong to, a window of several tabs as one row with its tabs under it, a minimised one
marked so — and brings back whichever you pick, with the keyboard in it. It also brings back the
session panel when it is hidden.

### Settings
**Settings** has two tabs. **Preferences** are your own, saved to your account so they follow you to
another browser:

| Setting | Choices |
| --- | --- |
| Theme | System (default: follows your computer's setting), Light, or Dark |
| Terminal | Follow the theme (default) or always dark |
| Tooltips | Shown (default) or hidden |
| Times | Local time (default) or UTC; hover any time to see it in the other |
| Adding nodes | Docked library (default) or canvas menu only |
| Scratchboard | Allow keeping boards (default) or temporary only |

**Administration** is what the installation allows: who can get in (shared sessions, API token
lifetime) and the system settings (uploads, writes to internal databases, stack history and
alerts, memory for core dump analysis); see [Configuration](CONFIGURATION.md#settings-in-the-app). `#settings/preferences` and
`#settings/administration` open each.

The theme can also be changed from your avatar's menu in the top bar. The typefaces
(Geist and Geist Mono) ship with DBCanvas, so a lab with no internet access looks the same.

---

See also: [Configuration & commands](CONFIGURATION.md) · [Architecture](ARCHITECTURE.md)
