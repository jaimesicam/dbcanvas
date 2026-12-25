# DBCanvas — Database Interaction Lab

Draw a database topology on a canvas, click **Deploy**, and get running nodes with DNS, TLS,
LDAP, replication, monitoring and backups already set up. Then load them, watch them and
diagnose them with the tools that come with it.

DBCanvas is one program, `dbcanvas`, that drives the Docker you already have. From a terminal it
[deploys stacks from a file](#the-dbcanvas-command), and every feature is also an
[HTTP API](docs/API.md) endpoint for scripts.

Use it for testing, demos, training, troubleshooting, benchmarking and application development.

![The DBCanvas workspace: the icon rail, the top bar, a deployed PXC stack on the canvas in role lanes, a node's live details in the side panel, and a minimised console](docs/screenshots/desktop.png)

▶ [Watch a demonstration of DBCanvas on YouTube](https://www.youtube.com/watch?v=mCqryWedAzk)

## Videos

Each video stands on its own, so start with any of them.

**Build a lab**

- [Design Your Own Database Lab: MySQL Replication and ProxySQL](https://youtu.be/s2bfqmKozxg)
- [Build a Database Lab from the Command Line](https://youtu.be/x-9hXnW7iNU)

**MySQL and Percona XtraDB Cluster**

- [PXC High Availability: Stop a Cluster Node and See What the App Notices](https://youtu.be/j5dFxVzpn4c)
- [One Slow Disk Stalls the Whole PXC Cluster: Flow Control Explained](https://youtu.be/wjCI6WTl6Aw)
- [Read a MySQL Table While the Server Is Down, with innodump](https://youtu.be/6UA4Db_WBoI)

**MongoDB**

- [MongoDB Backup and Restore with Percona Backup for MongoDB (PBM)](https://youtu.be/nxDQSU_eCjU)

**Kubernetes**

- [Delete a Database Pod: How a Kubernetes Operator Repairs a PXC Cluster](https://youtu.be/sxcPp2YSX7Y)
- [Learn Kubernetes Hands-On: a Course and an On-Call Game on a Real Cluster](https://youtu.be/UnUS2bzNfYM)

**Sign-in**

- [Single Sign-On for MySQL, PostgreSQL, MongoDB and PMM with Keycloak (OIDC)](https://youtu.be/_pEzaEXr7CI)

## Simulators and templates

**An application to run against it.** Link a simulator to a stack:

- Stock Market Sim on MySQL, PostgreSQL, MongoDB or Valkey;
- Performance Sim, whose stressors cause replication lag, lock contention, connection storms and
  I/O pressure and chart the effect;
- Pager Panic, an on-call game, and Cluster Cadet, a Kubernetes course with labs, on a Kubeadm
  cluster.

→ [Application simulators](docs/STACKS.md#application-simulators)

Nineteen built-in templates start from a working design, including PXC with ProxySQL and the
Performance Sim, Patroni with HAProxy, sharded PSMDB and the two-cluster PXC operator
replication. All but the four Kubeadm ones come with a PMM server monitoring their databases.

## Database stacks

Every database runs on Oracle Linux 8, 9 or 10 or on Ubuntu 22.04 or 24.04, unless a row says
otherwise. The **compose kind** is what a stack file's `nodes:` entries take.

| Engine | Topologies | Versions | Compose kind |
| --- | --- | --- | --- |
| **Percona Server for MySQL** | Standalone · async or semi-sync replication · InnoDB Cluster / Group Replication | 5.7, 8.0, 8.4, 9.7 | `ps` · `ps-repl` · `innodb` |
| **Percona XtraDB Cluster** | Galera cluster of 1–9 members, optional garbd arbitrator | 8.0, 8.4, 9.7 | `pxc` |
| **MySQL Community** | Standalone · async or semi-sync replication · InnoDB Cluster / Group Replication | 8.0, 8.4, 9.7 | `mysql` · `mysql-repl` · `mysql-innodb` |
| **MariaDB** | Standalone · async or semi-sync replication · Galera | 10.6, 10.11, 11.4, 11.8, 12.3, 13.0, 13.1, 13.2 | `mariadb` · `mariadb-repl` · `mariadb-galera` |
| **Percona Distribution for PostgreSQL** | Standalone · streaming replication · Patroni | 13 – 19 | `pg` · `pg-stream` · `patroni` |
| **PostgreSQL (PGDG)** | Standalone · streaming replication · Patroni · repmgr · Spock active-active (Oracle Linux only) | 13 – 19; Spock 15 – 18 | `pg-pgdg` · `pg-stream-pgdg` · `patroni-pgdg` · `repmgr` · `spock` |
| **Percona Server for MongoDB** | Standalone · replica set · sharded cluster: 1 mongos, 1 config server and 3 single-member shards (5 nodes), or 1 mongos, 3 config servers and 3 shards of 3 (13 nodes) | 6.0, 7.0, 8.0, 8.3 | `psm` · `psmrs` · `psmdb` |
| **MongoDB Community** | Standalone · replica set · sharded cluster (5 or 13 nodes, as for Percona Server for MongoDB) | 6.0, 7.0, 8.0, 8.2 | `mdb` · `mdb-rs` · `mdb-sharded` |
| **Valkey** | Standalone · Valkey Cluster (3–7 shards) · Sentinel | 9.1 | `valkey` · `valkey-cluster` · `valkey-sentinel` |
| **Kubernetes (K3D)** | k3s with one operator: Percona Operator for MySQL based on Percona XtraDB Cluster, Percona Operator for MySQL based on Percona Server, Percona Operator for MongoDB, Percona Operator for PostgreSQL, CloudNativePG, Crunchy Postgres for Kubernetes (PGO) or OpenEverest | k3s releases | `k3d` |
| **Kubernetes (kubeadm)** | Control plane + up to 3 workers, Calico, Flannel or Cilium; ready, initialized, or prepared for a manual init | Kubernetes releases | designer or template |
| **All in One** | Several of the engines above as instances in one node | as above | designer or template |

### What DBCanvas installs and configures

`yes` = set up at deploy from a switch or a line on the canvas. A number refers to the note
under the table.

**Security and monitoring**

| Engine | TLS | PMM 3 | LDAP | Kerberos | OIDC | OpenBao keys |
| --- | :-: | :-: | :-: | :-: | :-: | :-: |
| Percona Server | yes | yes | yes ¹ | — | yes ² | yes ³ |
| PXC | yes | yes | yes | — | yes ⁴ | yes |
| MySQL Community | yes | yes | — | — | — | — |
| MariaDB | yes | yes | — | — | — | — |
| Percona PostgreSQL | yes | yes ⁵ | yes ⁶ | yes ⁶ | yes ¹¹ | yes ⁷ |
| PostgreSQL (PGDG) | yes | yes ⁸ | yes ⁶ | yes ⁶ | — | — |
| PSMDB | yes | yes | yes | yes | yes | yes |
| MongoDB Community | yes | yes | — | — | — | — |
| Valkey | — | yes | yes | — | — | — |
| Kubernetes (K3D) | yes ⁹ | yes | — | — | — | yes ¹⁰ |

1. Standalone and replication; not 5.7.
2. Standalone and replication; 8.4.11-11, 9.7.2-2 or newer.
3. Standalone and replication.
4. 8.4.11-11, 9.7.2-2 or newer.
5. Query Analytics from pg_stat_statements or pg_stat_monitor.
6. Standalone only.
7. pg_tde, WAL included; standalone and Patroni.
8. Query Analytics from pg_stat_statements.
9. Certificates through cert-manager.
10. PXC, MongoDB, and Percona PostgreSQL with pg_tde.
11. Standalone only; PostgreSQL 18.

TLS certificates come from the stack's CA, keys go to OpenBao, sign-in goes to the Intranet's
OpenLDAP or a Samba AD DC (LDAP, Kerberos) or Keycloak (OIDC).

**Backups and what sits in front**

| Engine | Backups to SeaweedFS S3 | In front |
| --- | --- | --- |
| Percona Server | XtraBackup, full + incremental, binlog point-in-time restore (standalone, replication) | ProxySQL, HAProxy, Orchestrator (replication); MySQL Router (InnoDB Cluster / Group Replication) |
| PXC | XtraBackup, full + incremental, binlog point-in-time restore | ProxySQL, HAProxy |
| MySQL Community | XtraBackup, full + incremental, binlog point-in-time restore (standalone, replication) | ProxySQL, HAProxy, Orchestrator (replication); MySQL Router (InnoDB Cluster / Group Replication) |
| MariaDB | — | Orchestrator (replication) |
| Percona PostgreSQL | pgBackRest | HAProxy (clusters), PgBouncer, ProxySQL 3 |
| PostgreSQL (PGDG) | pgBackRest (not Spock); Barman on repmgr | HAProxy (clusters), PgBouncer, ProxySQL 3 |
| PSMDB | PBM (replica set, sharded) | MClusterAdmin |
| MongoDB Community | PBM (replica set, sharded) | MClusterAdmin |
| Valkey | — | — |
| Kubernetes (K3D) | Operator backups; binlog point-in-time recovery on PXC | — |

Also per engine:

- **MySQL family**: GTIDs, InnoDB sizing and durability (`innodb_buffer_pool_size`, redo log,
  `sync_binlog`, `innodb_flush_log_at_trx_commit`), encryption at rest with a keyring file
  (not MariaDB), and innodump, binlogsum, mydumper and
  gcache-inspector on request. Replication between two PXC or Percona Server clusters, one-way
  or both ways.
- **PostgreSQL**: pgvector, pgAudit, set_user, synchronous standbys, `pg_hba` methods
  (scram-sha-256, md5, cert, trust), a pgbench dataset at deploy, and a Patroni cluster as a
  standby cluster of another.
- **MongoDB**: Percona Search (`$search` / `$vectorSearch`) on 8.3.
- **Kubernetes (K3D)**: volumes on k3s local-path or on a Ceph node (RBD, resizable),
  replication between two PXC clusters, and a Percona PostgreSQL cluster as a standby of another.
- **Every database node**: a DNS name, CPU and memory limits, disk throughput limits, added
  latency, jitter, packet loss and bandwidth caps, and a port published on the host.

### Once it is running

| Cluster | Switchover | Rolling restart | Failure drills | Users across members | Config drift | Diagnostics |
| --- | :-: | :-: | :-: | :-: | :-: | --- |
| MySQL, MariaDB replication and Group Replication | yes | yes | yes | yes | yes | Activity, deadlocks, pt-stalk |
| PXC and MariaDB Galera | no | yes | yes | yes | yes | Activity, deadlocks, pt-stalk |
| Patroni | yes | yes | yes | yes | yes | Activity, locks, pg_gather |
| PostgreSQL streaming replication, repmgr | yes | yes | no | yes | yes | Activity, locks, pg_gather |
| Spock | no | no | no | no | yes | Activity, locks, pg_gather |
| MongoDB replica sets and sharded clusters | yes | yes | yes | yes | yes | Activity, FTDC |
| Valkey Cluster and Sentinel | no | no | no | no | yes | Config drift only |
| Kubernetes (K3D) | no | no | no | no | no | Live object board with replay, pod consoles, operator debugger |

Every node also has a console, a file manager, its log, start / stop / restart and rebuild.

## The `dbcanvas` command

The browser and the terminal drive the same stacks. A stack file describes a stack, as one line
per node or as a full canvas design, and `dbcanvas up -f` creates and deploys it:

```yaml
# pxc-lab.yaml
apiVersion: dbcanvas/v1
kind: Stack
name: pxc-lab
ttl: 8h
nodes:
  - pxc:3,version=8.4,os=el9,monitor
  - proxysql
  - pmm
```

```sh
dbcanvas up -f pxc-lab.yaml --wait   # create and deploy
dbcanvas ls                          # your stacks
dbcanvas export pxc-lab -o lab.yaml  # the whole design, to keep or share
dbcanvas down pxc-lab                # remove the containers, keep the design
dbcanvas rm pxc-lab                  # remove everything
```

| Task | Commands |
| --- | --- |
| Open the browser, signed in | `dbcanvas`, `dbcanvas open --print` |
| Stacks | `ls`, `export`, `up -f FILE` or `up NAME --node SPEC… [--ttl 8h]`, with `[--dry-run] [--wait] [--json]`, `down`, `rm` |
| Nodes | `exec STACK NODE -- CMD` (the command's output and exit status), `cp STACK NODE:/path ./file` and back |
| Scripts and other programs | `token create NAME [--scope read\|write\|admin] [--own-stacks] [--label k=v] [--max-ttl 8h]`, `token ls`, `token rm` |
| Passwords | `passwords STACK [NODE]` for the accounts of a stack, `passwords [NAME]` for the settings new nodes use |
| The service | `status`, `stop` |
| Databases | `query`, `check`, `members`, `notebook` |
| Load and captures | `datagen`, `queryrun`, `perfsim`, `packets`, `coreclient` |
| Kubernetes | `k8s`, `operator`, `opsummary` |
| Upkeep | `selfupdate`, `versions [update\|reset]`, `doctor`, `network check`, `rotate-key`, `version` |
| Scripts | `--json` on most commands; `kinds`, `commands --json` |

Everything else is in the [HTTP API](docs/API.md), with a token. → [The `dbcanvas` command](docs/CLI.md)

> [!IMPORTANT]
> **DBCanvas is for testing and learning, not production.** Everything it deploys is disposable:
> the same passwords on every node, containers built for quick setup rather than durability, and
> stacks meant to be torn down.

---

## Install

You need **Docker** and a user that can use it: Docker Engine on Linux, Docker Desktop,
Rancher Desktop or OrbStack on macOS (Apple Silicon included), or Docker Desktop or Rancher
Desktop with the WSL2 backend on Windows 10 (1803 or later) and 11, x64 or Arm.

Download `dbcanvas` for your system from the
[releases page](https://github.com/jaimesicam/dbcanvas/releases), put it on your `PATH`, and run it:

```sh
install -m 0755 dbcanvas-linux-amd64 ~/.local/bin/dbcanvas
dbcanvas
```

On macOS, a binary downloaded in a browser is quarantined, because it is not notarized by Apple:
run `xattr -d com.apple.quarantine ~/.local/bin/dbcanvas` once, or download it with `curl`. On
Windows, the file is `dbcanvas-windows-amd64.exe` or `dbcanvas-windows-arm64.exe`: rename it
`dbcanvas.exe` and put it in a folder on your `PATH`. See
[Install](docs/GETTING_STARTED.md#install), which also shows how to verify a download.

`dbcanvas` starts in the background, opens your browser on it signed in, and returns the prompt.
There is nothing else to install: no containers for DBCanvas itself, no accounts, no services
to enable. It listens on `127.0.0.1:8080` (a free port when that is taken) and answers only you,
the tokens you create and the guests you invite. It stops by itself when no stack is deployed
and nothing has used it for 10 minutes; the next command starts it again.

Node images come from `ghcr.io/jaimesicam` the first time a stack needs them. Its data and
settings are in `~/.dbcanvas` (`%USERPROFILE%\.dbcanvas` on Windows); `dbcanvas doctor` checks the whole setup. To build it from a
checkout instead: `make dbcanvas`, which writes `dist/dbcanvas`.

### Optional: nodes as virtual machines

A node can run as a virtual machine instead of a container, with its own kernel. DBCanvas runs
these VMs with [Lima](https://lima-vm.io); without it, every node runs in a container and nothing
else changes.

```sh
brew install lima        # macOS: limactl 2.0 or newer
brew install qemu        # macOS: only for the other architecture (amd64 VMs on Apple Silicon)
```

On Linux, install Lima from its releases and QEMU from the distribution, and give your user
`/dev/kvm`; see [Install Lima](docs/VM_NODES.md#install-lima). dbcanvas finds `limactl` on the
`PATH` it was started with: after installing Lima, run `dbcanvas stop` so the next command picks
it up. `dbcanvas doctor` reports Lima under *vm nodes*, QEMU under *vm qemu amd64* and
*vm qemu arm64*, and on Linux `/dev/kvm` under *kvm*. Pick **Runs on → Virtual
machine (Lima)** in a design, or `runtime=vm` from the command line and the API:

```sh
dbcanvas up pxc-vm --node intranet --node 'pxc:3,version=8.4,runtime=vm' --wait
```

A VM that stopped without being asked to, after a reboot for example, is started again when
the service starts.

## Upgrade

```sh
dbcanvas selfupdate
```

It shows what is new and asks; then it downloads the latest release, checks it, keeps the previous
version and restarts the service. Running stacks keep running, and a version that does not start is
taken back. **Check for updates**, in your avatar's menu, says whether a newer release exists and what
changed. See [`dbcanvas selfupdate`](docs/CLI.md#dbcanvas-selfupdate).

You can also replace the `dbcanvas` file with the new release yourself. A running service switches to it
once no deploy is running and no browser tab is open; `dbcanvas stop` makes that happen now.

`dbcanvas versions update` refreshes the database versions DBCanvas offers between releases.

**Coming from 0.0.x** (the docker-compose installation): 0.1.0 is a new install, not an
upgrade. It starts with a new database in `~/.dbcanvas` and never reads or changes the 0.0.x
one, so both can stay side by side. To bring a stack along, export it from the 0.0.x
installation as a stack file and apply it with `dbcanvas up -f FILE`.

## Your first stack

1. Open **Stacks** → **New stack**, name it, and pick a template under **Start from**.
2. Press **Validate** to check the design, then **Deploy**.
3. Wait for the nodes to show `running`.

![The New stack dialog with the PXC + ProxySQL + PerfSim template selected](docs/screenshots/getting-started-new-stack.png)

![A deployed stack — Intranet, Percona Server and VNC](docs/screenshots/getting-started-deployed.png)

To build a stack from scratch, add the nodes you want. The first one brings the **Intranet** node
with it, which provides the DNS, certificate authority, LDAP and package proxy that every stack
needs.

Give each stack a **TTL** (time to live). DBCanvas tears the stack down when it expires.

→ [Getting started](docs/GETTING_STARTED.md) covers this end to end.

## Working with nodes

- **Right-click a running node** to open a root console, open a file manager, copy its
  `docker exec` command, start, stop or restart it, or (when DBCanvas runs on another machine) copy an
  `ssh -L` tunnel command. **Investigate** opens its logs, activity, packets, pt-stalk or FTDC
  with the node already picked.
- **Click a node** to see its panel: address, credentials, certificate, and engine-specific
  management such as replication, users, backups and diagnostic captures.
- **Hover any `?`** to see what a field, value or button does.

![The right-click menu on a running node](docs/screenshots/getting-started-node-menu.png)

Ways to connect:

| From | How |
| --- | --- |
| **The browser** | Right-click → *Console*. The database client is already installed. |
| **Another node** | Nodes reach each other by name, for example `mysql -h ps-01.example.net -u root -p`. The **VNC** node gives you a desktop with a browser inside the stack. |
| **Your machine** | Tick *Export … port to the host* before deploying. The node's panel shows the host port. |
| **An SSH tunnel** | When DBCanvas runs on another machine, set `SSH_FORWARDING_HOST` under `env:` in `config.yaml` and copy the command from the node's menu. |

## Around the databases

The [database stacks](#database-stacks) above run alongside these nodes:

**Infrastructure**: Intranet (DNS, mail, OpenLDAP, Squid proxy, certificate authority), PMM,
ProxySQL, HAProxy, PgBouncer, Orchestrator, SeaweedFS (S3), Ceph, Keycloak, OpenBao, Samba AD DC,
a package Repository, MClusterAdmin, a VNC desktop and a Linux Client.

**Simulated load**: the Stock Market Sim, an application that sends realistic traffic to your
databases, and Performance Sim, whose stressors make a server or cluster misbehave on purpose and
show the impact live. Pager Panic and Cluster Cadet run on a Kubeadm cluster.

## Tools

| | |
| --- | --- |
| [**Stacks**](docs/STACKS.md) | Design, deploy and manage stacks, and every node from its panel. |
| [**Data Generator**](docs/DATA_GENERATOR.md) | Fill tables with realistic data. |
| [**Query Runner**](docs/QUERY_RUNNER.md) | Run sessions against each other and see, second by second, who waits for whom: locks, deadlocks, online DDL. |
| [**Database Explorer**](docs/DATABASE_EXPLORER.md) | Query MySQL, PostgreSQL, MongoDB, Valkey, and PMM's internal databases on a session you keep, see what a statement waits for, and compare the members of a cluster. |
| [**Benchmark**](docs/BENCHMARK.md) | Run workloads, directly or through a proxy, and measure throughput and latency; every run is kept to compare. |
| [**Sample Client Code**](docs/SAMPLE_CODE.md) | Generate and run client code for a node in your choice of language and driver. |
| [**Packets**](docs/PACKETS.md) | Capture traffic on one node or along a path of several, and read it as requests, chains and where the time went. |
| [**Log Summary**](docs/LOG_SUMMARY.md) | Several nodes' logs on one timeline, sorted into errors, warnings and the rest. |
| [**Stalk Summary**](docs/STALK_SUMMARY.md) | Charts and recommendations from a pt-stalk capture. |
| [**MongoDB Diagnosis**](docs/FTDC_SUMMARY.md) | MongoDB's diagnostic data (FTDC), logs and statements, for one process or a whole cluster, read together. |
| [**Kubernetes States**](docs/KUBERNETES_STATES.md) | The board of a Kubernetes cluster as it happens: what is broken and why, who depends on it, every change recorded and replayed, logs and events in one stream. |
| [**Operator Summary**](docs/OPERATOR_SUMMARY.md) | What is wrong in a pt-k8s-debug-collector cluster-dump: the cause and what followed, with the lines that say so, what to do and what to ask for; compare two, or build a copy. |
| [**Operator Debugger**](docs/OPERATOR_DEBUGGER.md) | Watch, trace and step through a Kubernetes operator: why it did something, or why it does nothing. |
| [**Core dump**](docs/CORE_DUMP.md) | Take a core of a database server and read it: threads, waits, sessions, locks, the engine and the cluster, and a verdict that names its evidence. |
| **Investigations** | All the evidence about one incident, placed by node and time and read together. |
| **Scratchboard** | A canvas for notes, conversions and inspecting what you paste. |
| [**All in One**](docs/ALL_IN_ONE.md) | Many database instances in one node, side by side. |
| [**Shared Sessions**](docs/SHARED_SESSIONS.md) | Share a live session through a link; others can follow, chat and take control. |
| [**Kanban**](docs/KANBAN.md) | Boards of cards, which can link the stacks, nodes, captures and Scratchboard boards they are about. |
| [**HTTP API**](docs/API.md) | Every feature as an HTTP endpoint, with tokens you create. |
| [**The `dbcanvas` command**](docs/CLI.md) | Stack files, tokens and every command. |

## Documentation

- **[Getting started](docs/GETTING_STARTED.md)**: from install to a running cluster
- [Feature guides](docs/README.md): one page per tool
- [Configuration](docs/CONFIGURATION.md): `~/.dbcanvas`, `config.yaml`, node passwords, troubleshooting
- [Nodes that run as virtual machines](docs/VM_NODES.md): Lima, SELinux and AppArmor, mixed clusters
- [Security model](docs/SECURITY.md): what dbcanvas can do to the host, who can reach it, tokens, guests
- [HTTP API](docs/API.md) and the [API & CLI reference](docs/API_REFERENCE.md)
- [The `dbcanvas` command](docs/CLI.md)
- [Agent Skill](.claude/skills/dbcanvas/SKILL.md) for driving DBCanvas from Claude Code. It loads
  automatically in this checkout. To use it elsewhere:

  ```sh
  mkdir -p ~/.claude/skills/dbcanvas
  cp .claude/skills/dbcanvas/SKILL.md ~/.claude/skills/dbcanvas/
  ```
- [Architecture](docs/ARCHITECTURE.md): for contributors

## Requirements

- **Docker** with access to the daemon socket. DBCanvas uses it to create your stacks, which
  is a privileged capability, so run DBCanvas somewhere you trust.
- Enough CPU, memory and disk for what you deploy. An HA cluster is several containers.
- Linux (recommended), macOS, including Apple Silicon, or Windows 10 and 11 (containers only).
- Optional, for nodes that run as VMs: Lima (`limactl` 2.0 or newer), and QEMU on Linux or for
  the other architecture on macOS. Each VM reserves its memory while it runs, 2 GiB by default.

## License

Copyright © 2026 Jaime Sicam. DBCanvas is free software under the
[GNU General Public License, version 3 only](LICENSE) (GPL-3.0-only), with no warranty.

It bundles third-party software, each component under its own licence — all of them
GPLv3-compatible. [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) lists them. A running
installation publishes the full texts at `/licenses/` (linked from your avatar's menu), and
`~/.dbcanvas/assets/<version>/licenses` holds them on disk.

---

## What's new

Release notes for every version are in [CHANGELOG.md](CHANGELOG.md).
