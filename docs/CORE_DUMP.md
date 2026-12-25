# Core dump

The **Core dump** page reads a database server's core: what every thread was doing, who waited
for whom, the sessions and their statements, the engine's and the cluster's state, and a verdict
on what happened, with each sentence naming the evidence it came from. It works for Percona Server
for MySQL, Percona XtraDB Cluster, PostgreSQL, MongoDB and Valkey (see
[Readers per engine](#readers-per-engine) for how far each is verified). The core is read with gdb
on an analysis client in DBCanvas; nothing is installed on the machine that crashed.

Open it from **Diagnose › Core dump** on the rail, at `#diagnose/core-dump`, or with **Open
analyzer** in the panel of a Linux Client set up for it.

![Core dump, the Overview of a live core: the verdict, when the core was taken, the longest wait, who waits on whom, and the readers](screenshots/core-dump-analyzer.png)

## What the page shows

**Cores** is the first view:

- **Take a core**: pick a node of your stacks and how (see [Taking a core](#taking-a-core)).
- **Cores**: every core on your analysis clients, with its product and version, node, size, when
  it was written, and the verdict line its readers reached. Its state is one of:

  | State | Meaning |
  | --- | --- |
  | **Analyse** (new) | Not prepared yet. **Analyse** prepares the analysis client for it and runs the quick readers. It can also be opened as it is. |
  | **Preparing… n %** | The preparation is running; its steps are listed under **Preparing** (see [Preparing the analysis client](#preparing-the-analysis-client)). |
  | **Read** | Prepared, or already read. The number of readers that have a result is shown. |
  | **Read · limited** | Readable without some of what the build needs, for example symbols only. Hover for why. |
  | **Failed** | The analysis client could not be built, or not even the core check could run. The reason is in the row; **Try again** repeats it, and **Correct the build** changes what an uploaded core is read with. |
  | **No fitting client** | An uploaded core from a system or release DBCanvas has no image of. The row says which, and what to do (see [The same system as the server](#the-same-system-as-the-server)). |

- Below, the cores on your database nodes that can be collected to an analysis client, the cores
  already collected, and the mounted directory of the selected analysis client.

Opening a core shows its tabs:

| Tab | What it holds |
| --- | --- |
| **Overview** | The verdict paragraph, when the core was taken (a lower and an upper bound, with their sources), the tiles, the widest waits, every reader with its state, and what was collected beside the core |
| **Waits** | One wait-for graph joined from every reader: who waits on whom, the roots and how many wait behind each, deadlocks |
| **Sessions** | Every session (MySQL), backend (PostgreSQL), operation (MongoDB) or client (Valkey), the longest wait first. Selecting one (arrow keys move through the list) opens its page: a sentence on what it is doing or waiting for and how many wait behind it (from the wait graph, with the verdict's own words about it), its statement, what it **holds** and **wants** (each lock links to its queue on the Locks tab; an InnoDB transaction's record locks are all listed when they block someone, the first 20 others one by one and the rest counted per index and mode), and what was read from it: transaction, read view or snapshot, connection, last statements, changed variables, prepared and temporary tables, and its thread with a link to its stack. Each value is marked read, inferred (focus it for how) or absent (with why). The readers' tables follow |
| **Locks** | One queue per locked object, in order: who holds it (mode, holder, duration, since) and then who waits (mode, waiter, how long). MySQL: metadata locks per table, schema and the global lock, `LOCK TABLES`, user locks (`GET_LOCK`), InnoDB record locks per index, page and heap number (every locked record, read from each transaction's own lock list, whether or not anyone waits for it; `mysql.rowlocks` lists at most 2,000 records, records with a waiter first, and the tab says how many more it counted), and InnoDB table locks; PostgreSQL: relations, tuples and transaction ids; MongoDB: the lock manager's resources. Queues with waiters come first, the longest wait first; **Copy as text** copies them all. Galera and Valkey keep no lock queues, and the tab says so. The readers' tables follow |
| **Engine**, **Cluster**, **Server** | The readers' sections for that subject. **Cluster** appears for Galera cores. **Server** also keeps the one-pass server state described in [Server state](#server-state) |
| **Stack** | The live gdb session: threads, the stack, frame values, source, Evaluate and the gdb console (see [The Stack tab](#the-stack-tab)) |
| **By hand** | Every reader with its question, command line, sample output and script, and the kit for the engine |

**Compare with another core**, above the tabs, compares this core with another of the same engine
(see [Comparing two cores](#comparing-two-cores)).

A reader that needs debug symbols and has none says so and stays off; the others still run.

**Open in Explorer** beside a statement opens it in a [Database Explorer](DATABASE_EXPLORER.md) tab on
the server it came from, without running it.

## Taking a core

**Take a core** offers every running node of your stacks that runs MySQL, PXC, PostgreSQL, MongoDB
or Valkey.

- **Live core, server keeps running.** DBCanvas's own core writer stops the server's threads while
  their memory is copied (about one second per GiB), waits at most two seconds for each thread,
  takes the registers of a thread that will not stop from `/proc`, and always lets the server go
  on, also when it fails. gdb's `gcore` is used only where python3 is missing: it fails on some
  arm64 hosts and on a frozen server it can wait forever and leave the server stopped. Before the
  copy, the page warns about the size and the pause. A cluster member asks for its name typed
  back: a Galera member paused past `evs.inactive_timeout` (15 s) is evicted, a MongoDB primary
  past `electionTimeoutMillis` (10 s) steps down, and a Valkey cluster node past
  `cluster-node-timeout` is failed over.
- **Abort the server now.** SIGABRT: the kernel writes the core and the server dies, so every
  session ends. It always asks for the node's name typed back. For PostgreSQL a backend is
  aborted, not the postmaster: its core holds the instance's shared memory, and the postmaster
  restarts the instance. Without a pid, DBCanvas picks a client backend by its process title
  (`postgres: USER DATABASE HOST ACTIVITY`), never the logger, checkpointer, background writer,
  walwriter, autovacuum, archiver, a walsender or another auxiliary process; when no client is
  connected it asks for a pid. The verdict names such a core as DBCanvas's own abort (the
  `taken-by.txt` record beside it), not as a watchdog's, even when the server's handler
  re-raised the signal and the core says "sent by itself". The list shows it as **abort**, and
  the moment the signal was sent (`sent_ms` in the record) is the lower bound of the core's
  time; the upper bound is the core file's own time (or the signal plus 30 s when nothing else
  bounds it).
- **Wait for the next crash.** Nothing is taken now: the node is set up so that its next crash
  leaves a core, and DBCanvas collects it when it does. See
  [Wait for the next crash](#wait-for-the-next-crash).

**VM or container.** A fatal core is offered only where it is sure to land where it can be
collected:

- On a **VM node**, the node's own kernel writes it: into systemd-coredump's store (Oracle Linux),
  or into `/var/lib/dbcanvas-crash` (Ubuntu, where DBCanvas turns off apport on a database node: it
  keeps no core of a database). Not when the core size limit is 0, the
  `core_pattern` throws cores away, or (MySQL) `core_file` is off (`keepCoreDumps` in the design).
- On a **container node**, the Docker host's kernel decides. An abort is offered only when its
  `core_pattern` is a plain file name (the core lands in the server's working directory inside the
  container) and the core size limit is not 0. A pattern that pipes to a program (`|…`) or names a
  path is refused, with the reason. A live core works on both.

The list says "checked when you take" until DBCanvas has looked at the node; the take itself
checks, and refuses with the reason.

The last part of a core's name is not always the server's: `%e` in `core_pattern` is the name of the
thread that crashed, so the core of InnoDB's own abort is `core.ib_srv_err.28219.…`. DBCanvas
reads from the core itself which program it is of.

**Beside the core.** The collector writes what a core cannot hold into `<core>.beside/` next to it
(`/var/crash` on the node): the error log's last lines, option files with secrets masked,
`grastate.dat` and `gvwstate.dat`, `/proc` of the process (open files, each thread's system call,
limits, maps, `coredump_filter`), `core_pattern`, the kernel log and the journal. For an abort,
these files are taken before the signal, while the process is still there.

A taken core is then collected to the analyzer's directory on the Docker host, with the server
binary (`mysqld`, `postgres`, `mongod` or `valkey-server`), its libraries and the `.beside`
directory, as the Query Runner's cores are. This works for every engine above, live or abort, on
VM and container nodes. An analysis client that mounts that directory lists it. A core that is
already on a node (in the server's working directory, the engine's data directory,
`/var/crash`, or systemd-coredump's or apport's store) is collected the same way from
**Analyse a core from one of your nodes**. The Query Runner can also take a core at
the right moment: add **Live core** or **Fatal core** to a run's evidence.

**A database in a pod.** DBCanvas takes cores only of its own database nodes. For a pod, **Core dump: take a
core** in [Kubernetes States](KUBERNETES_STATES.md#hand-offs) opens this page with the `kubectl` commands
that take one, and where to upload what they bring back.

### Wait for the next crash

For a crash that comes once a week, **Wait for the next crash** (**Prepare … for a crash core**)
arms the node. What it changes:

| What | When it applies |
| --- | --- |
| The running server's core size limit (and its processes': PostgreSQL's backends) is raised to unlimited with `prlimit` (python3 where util-linux is missing). A container's hard limit can only be raised with `CAP_SYS_RESOURCE`: below that the soft limit goes up to the hard one. | now |
| The server's systemd unit gets `LimitCORE=infinity` in `/etc/systemd/system/<unit>.d/dbcanvas-core.conf` | when the unit next starts |
| VM, `core_pattern` pipes to systemd-coredump: `ProcessSizeMax` and `ExternalSizeMax` are raised to 32G in `/etc/systemd/coredump.conf.d/dbcanvas-core.conf` (the 2G default cuts a large server's core) | now |
| VM, `core_pattern` throws cores away (`\|/bin/false`, empty) or hands them to apport: it is set to `/var/lib/dbcanvas-crash/core.%e.%p.%t` while the node is armed. An Ubuntu VM of a database node deployed with DBCanvas 0.1.5 or newer has this from the start | now |
| MySQL, PXC and MariaDB without `core_file`: `core-file` under `[mysqld]` in the option directory (`zz-dbcanvas-core.cnf`); `keepCoreDumps` in the design does the same at deploy | when mysqld next restarts |

PostgreSQL, MongoDB and Valkey need no setting of their own. The armed node shows **armed** with
what was changed now, what waits for the next restart, and why the next crash may still leave no
core (**armed, not ready**: mysqld without `core-file` until it restarts, a limit that could not
be raised). A container node is armed only where the core would land inside it, as for an abort
(`core_pattern` a plain file name); otherwise the arm is refused with the reason, and a VM node
is the way.

While armed, the node is looked at every 30 s with one short script (no gdb). A core of the
server newer than the arm, in the server's working directory, the engine's data directory,
`/var/crash`, `/var/lib/dbcanvas-crash`, systemd-coredump's or apport's store, that has not been
written to for 40 s, and that DBCanvas did not take itself (a live core, an abort or a Query
Runner take), is caught: the files beside it are taken (the error log's last lines hold the
crash's stack trace; the process is gone, so there is no `/proc` of it, and `coredumpctl info`
for a systemd-coredump core), it is collected to the analyzer's directory as any core, the bell
says **Crash core caught**, and the Cores list shows it as **crash** (also when the crash was an
assertion's SIGABRT), its Overview saying "Caught by the armed watch: ps-01 crashed at …". When
the server restarts and no core appears within two minutes, the bell says so: an OOM kill or
SIGKILL leaves none. A restarted server's core limit is raised again at the next look, until its
unit's drop-in applies.

**Stop waiting** puts back what arming changed, from the record kept on the node
(`/var/lib/dbcanvas-corearm/state`, so it works after DBCanvas restarted): the limit of the same
server process, the drop-ins (with `systemctl daemon-reload`), the `core_pattern` and the option
file. A server that restarted while armed keeps the limit it started with until its next
restart. The armed nodes are kept in `core-readers/_armed.json` next to the database file; an arm
whose stack is removed is dropped.

### By hand, and the kit

**By hand** downloads the kit for an engine (`GET /api/gdb/kit?engine=`). It runs on any Linux
machine, without DBCanvas:

| File | Where it runs | What it does |
| --- | --- | --- |
| `dbcanvas-core-collect.sh` | the database host, as root | `--take` takes a live core, `--core FILE` picks up one that is there; collects the files beside it and packs a bundle with the binary and its libraries |
| `dbcanvas-corewriter.py` | the database host, as root | the live core writer the collector uses (python3, standard library only) |
| `read-core.sh` | the analysis machine | runs every reader of an engine against binary and core, one gdb at a time, into `report/` |
| `readers/<engine>/*.py` | the analysis machine | the readers, each a stand-alone gdb script |

```sh
sudo ./dbcanvas-core-collect.sh --take                 # on the database host
./read-core.sh --engine mysql --sysroot b/sysroot --beside b/beside \
    --debug-dir /usr/lib/debug  b/sysroot/usr/sbin/mysqld  b/core.mysqld.4242
```

One reader by hand:

```sh
gdb -q -batch -nx -ex 'set pagination off' [-ex 'py DBC_TEXT=1'] -x <reader>.py /path/to/binary /path/to/core
```

`DBC_TEXT=1` prints tables for people instead of the JSON line. A Valkey reader also needs
`DBC_TYPE_DONOR=<the type donor>` in the environment, and a MongoDB reader that needs types
`-iex 'set debug-file-directory <the reduced debug directory>'`: for a core that was prepared,
the reader's By hand drawer gives the command with the analysis client's real paths
(`/var/cache/dbcanvas/valkey-donor/<version>-<arch>/valkey-server`,
`/var/cache/dbcanvas/mongodb-thin/<build id>`). The core holds whatever the
server had in memory, passwords included. Masking covers the option files only: treat a core and
its bundle like the data.

## The analysis client

The core is read with gdb on an **analysis client**: a container with the OS and architecture of
the server that crashed, its exact server package, gdb and the debug packages.

### The same system as the server

A core is best read on the operating system, the release and the CPU architecture of the server
that wrote it. A core holds the memory of the process and little of its program: gdb takes the
code, the function names and the types from files, and they must be the very ones that ran.

- **The program.** One version is compiled separately for every release: `8.4.13-13.1.el8`,
  `8.4.13-13.1.el9` and `8.4.13-13-1.noble` are three programs, with their functions and structures
  at different places.
- **The libraries.** The C library and the others the process had loaded are the system's own. With
  another release's, a stack that passes through them is wrong or stops there.
- **The debug packages.** They are built with the program and fit that build only, and each system
  installs them from its own repository.
- **The architecture.** Registers, stack layout and program all differ between amd64 and arm64. A
  core of the other one can still be read, by a gdb that runs emulated.

The **build id**, a number the linker writes into every program and library, says whether a file is
the one that ran. The core holds the ids, and DBCanvas compares them.

So the client is built from DBCanvas's image of the server's own system where there is one:

| The server ran | The client runs | Why |
| --- | --- | --- |
| Oracle Linux 8, 9, 10 · Ubuntu 22.04, 24.04 · Debian 12, 13 | the same | |
| RHEL, Rocky Linux, AlmaLinux or CentOS Stream 8, 9, 10 | Oracle Linux of the same major version, as a **stand-in** | They are rebuilds of one system and install the same `el8`, `el9` or `el10` server packages, so the program and its debug files are the same builds. Their own system libraries can differ: those are read from the files that came with the core. The page names the stand-in |
| Another release (Ubuntu 20.04, RHEL 7) or another system | none | There is no image of it, and no other one fits. The page says so before **Analyse**. Read the core on a machine with that system, with [the kit](#by-hand-and-the-kit) |
| Another architecture than the Docker host's | the core's own architecture, emulated | When the Docker host cannot run its containers, the page says so before **Analyse** |

**For a core of one of your nodes, DBCanvas builds it.** A core collected from a node, taken with
**Take a core** or by the Query Runner, appears on the **Cores** list with **Analyse**, and so
does one uploaded as a bundle into a stack. **Analyse** builds the stack's analysis client for
that core's build, or reuses the one it already has, then prepares the core on it. There is no
node to add and nothing to deploy, and the designer and the stacks list do not show it. The
first step under **Preparing** is **Build the analysis client**.

| | |
| --- | --- |
| **One per build** | One client per stack and build: product, version-release, OS and OS version, architecture. A later core of the same build, from any node of the stack, is read on the same client. |
| **What it mounts** | `GDB_MOUNT_ROOT`, read-only. Each core it reads is linked as `/coredumps/<core>`, with `/coredumps/<core>.beside`; `/sysroot` is the first core's library directory. |
| **Cache** | The `dbcanvas-core-cache` volume at `/var/cache/dbcanvas`: the downloaded packages per build (`pkgs/<build>`), gdb's index cache, MongoDB's reduced debug files and Valkey's type donors. A client built again for the same build, in any stack, does not download them again. |
| **Memory** | Set in **Settings › Administration › Memory for core dump analysis** ([below](#memory)). Automatic gives Percona Server and PXC 12 GB when Docker has 24 GB or more and 8 GB otherwise, MongoDB 8 GB and the others 4 GB, never more than the Docker host's memory minus 2 GB. When a MySQL client gets less than 6 GB, the step warns: gdb with MySQL's debug files used 2.5 to 5.8 GB in the lab. |
| **Architecture** | The core's own. An arm64 core on an amd64 Docker host, or the reverse, runs emulated (Docker's platform flag), and the step warns that gdb is several times slower. |
| **Removed** | When the stack is removed, or after `CORE_CLIENT_IDLE` (default `2h`; minutes or a duration such as `90m`; `0` keeps it) with no preparation, no reader queued or running and nobody on its Stack tab. The readers' results stay on the DBCanvas host: the core still opens, shows **Analyse** again, and **Analyse** builds the client again. |

Readers, **Analyse**, **Read with types**, **By hand** and the **Stack** tab all work on it; the
Stack tab's client list names it **Analysis client · *product version* · *OS* · *arch***.

**Analysis clients** on the Core dump page lists them (`GET /api/gdb/clients`; `dbcanvas
coreclient ls`), each with **Remove** and **Rebuild**. **Remove**
(`DELETE /api/stacks/{id}/nodes/{nid}/coreclient`, `dbcanvas coreclient rm STACK CLIENT`) takes
its container away as idle removal does; **Rebuild** (`POST …/coreclient/rebuild`, `dbcanvas
coreclient rebuild`) also builds a new one at once. Both are refused while a reader is queued or
running on one of its cores, or while it is being built. **drop its downloads** (`?dropCache=1`,
`--drop-cache`) also deletes the packages downloaded for its build from the cache volume, so the
next build downloads them again (to check a proxy or a mirror). The build step says **built …**
on the Analyse that built the client, with its image, memory and proxy, and **reused …** on the
others. While readers run, the card disables Remove and Rebuild and says why, and reads the
list again every few seconds. `GET /api/stacks/{id}/nodes/{nid}/diagnose` looks inside one:
its processes; **downloads** (`bytes` is everything in the package caches, the debug tree and
`/tmp` now, the image's included, while the install step's "MB downloaded for this package"
counts only what the current package added); **resolver** (the client's own, labelled as
unused for the repositories when a proxy is set); **resolver (proxy)**, with an Intranet, from
the Intranet node: its hosts line for repo.percona.com, what its DNS answers, and Squid's last
fetches with the address each went to; and the **install log** lines since the client was built.
`dbcanvas exec` and `dbcanvas cp` take its `coreclient-…` id.

A CentOS 7 core gets no built client (there is no image to build one from): add a Linux Client.

## Upload a core from another server

A core from a server DBCanvas does not run comes in through **Upload a core** on the Cores view.
It lands where a collected core lands, in the same layout, so an analysis client mounts it and
**Analyse** prepares it the same way.

**On the database host**, as root, run the collector from the kit (By hand, **Download
the kit**, or `GET /api/gdb/kit?engine=…`):

```sh
sudo ./dbcanvas-core-collect.sh --core /var/lib/mysql/core.4242    # a core that is there
sudo ./dbcanvas-core-collect.sh --take                             # a live core of the running server
sudo ./dbcanvas-core-collect.sh --core /var/lib/systemd/coredump/core.mysqld….zst --engine mysql
```

It prints one JSON line naming `core-bundle-<host>-<time>.tar.zst` (`.tar.gz` where zstd is not
installed) in `/var/tmp/dbcanvas-cores`: the core, the server binary and every library `ldd` lists
(`sysroot/`), their build ids, the package and its exact version-release, the OS and architecture,
and the files beside the core (error log tail, option files, `grastate.dat`, `/proc` of the
process when it is alive). Option files are masked unless `--raw` is given.

**Upload a core** then takes either:

| What | Files |
| --- | --- |
| **Collector bundle** | the `.tar.zst`, `.tar.gz` or `.tar` |
| **Core and binary** | the core (plain, `.zst` or `.gz`) and the server binary that wrote it; optionally a tarball of the libraries (a `sysroot/` tree, a copied tree or a flat `ldd_files/` directory) and the option files |

The file goes in pieces of 32 MiB: a dropped connection is retried from the last piece, and an
upload left unfinished can be resumed by picking the same files again (kept 48 hours). The limit is
**32 GiB** sent (`CORE_UPLOAD_MAX_BYTES`, for example `64G`) and four times that unpacked
(`CORE_UPLOAD_MAX_UNPACKED`). The pieces are kept on the DBCanvas host's disk in `CORE_UPLOAD_DIR`
(by default `core-uploads` beside the database) until the upload is placed, then removed; that disk
needs room for the upload and what it unpacks to.

Then DBCanvas, with the progress on the page:

1. **Unpacks.** Every archive entry is checked: an absolute name, a `..`, or a link or hard link that
   points outside the archive refuses the whole upload; devices and FIFOs are skipped.
2. **Checks the core.** It must be an ELF core; a truncated one is said with how much is missing.
   The binary's build id is compared with the one the core holds for its executable (read from the
   ELF headers the kernel dumps), and every library the core maps is looked for among the uploaded
   files: the result lists the ones **missing** and any whose build differs. A binary of another
   build is kept but flagged: stacks read with it would be wrong.
3. **Masks** the option files and the command line beside the core as the collector does
   (`password = ****(masked, 7 chars)`), whatever the bundle says about its own masking. Their
   contents are never logged.
4. **Works out the build** the analysis client needs: the engine (PXC when Galera is loaded), the
   exact version from the package (`pkgver` in `host.txt`, then `package.txt`, then the binary's
   own version string), the OS from `os-release`, the architecture from the core. What it cannot
   tell it says; give it in **The build, when the bundle cannot say it**, or afterwards with
   **Correct the build**. The OS list offers what a client can be built for.
5. **Places** it under `GDB_MOUNT_ROOT/dbcanvas/upload-<host>-<time>-<id>/`: `cores/<core>`,
   `cores/<core>.beside/` and `libs/` (the crashed host's paths).

The core then appears in **Cores** as *uploaded*, state **Analyse**. **Analyse** reads it on a
Linux Client that mounts that directory when there is one; otherwise it records the core for a
stack (`{"stackId": …}` in the request, else your newest stack) and builds or reuses that stack's
analysis client for its build (see [The analysis client](#the-analysis-client)). With no stack at
all, the page says which product, version, OS and architecture it needs and offers to add that
Linux Client to a stack.

**Correct the build** on the row changes the product, the version, the OS or its release of an
uploaded core, and analyses it again; the core is not uploaded again. What is left on **Detect**
stays as found. What was read with the other build is dropped. It is refused while the core is
being prepared or read, and while a deployed Linux Client mounts it.

Two servers often write cores of the same name (`core.mysqld.7`). When both are read on one client,
the second is listed there as `core.mysqld.7-2`, with its file name below it.

**Remove** on the row deletes the uploaded core and its readers' results
(refused while a deployed Linux Client mounts it; a built client lets it go).

## Setting up an analysis client

This is the route for a core from a server that is not a node of yours, or when you want the
client as a node of the stack. When a Linux Client of the stack already mounts a core's
directory, the core is read there, not on a built client.

An analysis client of your own is a Linux Client deployed for core-dump analysis. It runs in a container,
because it reads the core and the libraries through read-only bind mounts from the Docker host. A
Linux Client set to run as a VM with core-dump analysis ticked is refused when the design is
validated. The server that crashed can run as a VM, or anywhere else.

1. Copy the core file and the crashed host's libraries to the Docker host, under
   **`GDB_MOUNT_ROOT`** (see [Where the files go](#where-the-files-go)). A core DBCanvas collected
   is already there.
2. In **Database Stacks**, add a **Linux Client** and set its OS and architecture to the ones the
   crashed server ran. An el8 and an el9 build of the same version are different binaries with
   different symbols. For a core DBCanvas collected, **or add a Linux Client to the stack** (under
   **Analyse a core from one of your nodes**) fills in the OS, architecture, product and exact
   version from the node the core came from.
3. Tick **Use this client for core-dump analysis** and fill in:

   | Field | Value |
   | --- | --- |
   | **Core dump directory (on the Docker host)** | Directory holding one or more core files |
   | **Library directory (on the Docker host)** | Directory holding the crashed server binary and its libraries |
   | **Product** | **Percona Server**, **PXC**, **PostgreSQL (Percona)**, **Percona Server for MongoDB** or **Percona Valkey** |
   | **Major**, **Version** | The exact version that crashed |

   A collected core's version is the node's installed package version-release (`17.5-1`,
   `8.4.13-13.1`), which the version list keeps: it is the catalogue's build with its release.

4. Deploy. Installing gdb and the debug packages adds a couple of minutes. The server package is
   installed at that exact version, for its binary and symbols, but never started. When the Linux
   Client image has no repository for the product, `percona-release` is installed and the series
   is enabled (`ppg-17`, `psmdb-80`, `valkey-91`, `ps-84-lts` …); on EL8 the AppStream module
   that hides the packages (`mysql`, `postgresql`) is disabled. PostgreSQL, MongoDB and Valkey
   clients are installed with the same steps **Analyse** runs (see
   [Preparing the analysis client](#preparing-the-analysis-client)): the server package, then
   each debug package checked with `rpm -q`. MongoDB's debug package is not installed at deploy
   (the client is ready with symbols only), and Valkey's type donor is built at **Analyse**.

The client's terminal remains a normal shell if you want to run gdb yourself.

### Where the files go

| On the Docker host | In the client | Contents |
| --- | --- | --- |
| Core dump directory | `/coredumps` | One or more core files; optionally `<core>.beside/` beside each |
| Library directory | `/sysroot` | The crashed host's server binary plus every library `ldd` lists for it |

The server binary is `mysqld`, `postgres` (`/usr/pgsql-NN/bin/postgres` on EL,
`/usr/lib/postgresql/NN/bin/postgres` on Debian and Ubuntu), `mongod` or `valkey-server`. In a
copied tree it is found at its own path; in a flat directory, by its name.

Collect the library directory on the crashed host, then copy it to the Docker host (here for
MySQL; use the engine's binary instead of `mysqld`):

```
mkdir -p /tmp/ldd_files
cp /usr/sbin/mysqld /tmp/ldd_files/
ldd /usr/sbin/mysqld | awk '{for (i=1;i<=NF;i++) if ($i ~ /^\//) print $i}' \
  | sort -u | xargs -I{} cp {} /tmp/ldd_files/
```

A flat directory or a copied directory tree both work. The kit's bundle has the same as `sysroot/`.

**Include the binary.** That exact binary is then used, so the result does not depend on the
version you picked. Without it, the package's binary is used, and the version must match exactly.
The version is still needed: a release binary has no debug information, and the debug packages
for that version supply function names, arguments and line numbers. At deploy, DBCanvas compares
the mounted binary with the package's and reports a difference.

**Source code:** on Oracle Linux the debug packages include the source, so the page shows the
crashing line. Debian and Ubuntu debug packages carry symbols only: frames resolve to file and
line, but the source pane cannot show the code.

`GDB_MOUNT_ROOT` (under `env:` in `~/.dbcanvas/config.yaml`, default `/srv/coredumps`) confines
both paths; a path outside it is refused when the design is validated. Before deploying, DBCanvas
checks that both paths exist.

## Preparing the analysis client

**Analyse** prepares the analysis client for one core, then runs the quick readers. The steps
appear under **Preparing**:

1. **Identify the build**: the engine from the core's own notes, and the product, version, OS
   and architecture.
2. **Find what the core needs**: the shared objects the core maps, and its thread count.
3. **Install the same build and its debug packages**, shown as *n of m*, with each finished
   package's outcome ("2 of 4 … installed; 3 of 4 … not in the repository") kept in the step's
   text to the end, so a package that took a second still shows. After each package,
   `rpm -q` (or `dpkg -s` on Debian and Ubuntu) checks that it is installed at the server's
   version-release. A package that is not installed fails the step, whatever `dnf` reported.
   When `dnf` says "No match", the series is enabled with `percona-release` and the install is
   tried again. If that also fails, the exact rpm is downloaded from repo.percona.com.
4. **Prepare the types** (MongoDB and Valkey only, see below).
5. **Check the core**: is it truncated, which memory its `coredump_filter` kept, which mappings
   are missing, and does the client have enough memory.

A step that finished with a warning is marked **!**. The result is **Read** when everything the
build needs is there, **Read · limited** when the core can be read without some of it (symbols
only, no types), and **Failed** only when not even the core check could run. A gdb session
already open on the core, with nobody watching it, is closed so that it opens again with the
debug packages.

| Product | Debug packages (EL) | Notes |
| --- | --- | --- |
| Percona Server 8.x | `percona-server-server-debuginfo`, `percona-server-debuginfo` (+ `-debugsource`) | Both packages are required: the second holds the DWZ file the first refers to |
| PXC 8.x | `percona-xtradb-cluster-server-debuginfo`, `percona-xtradb-cluster-debuginfo` (+ `-debugsource`) | Includes Galera's `libgalera_smm.so` debug file |
| PostgreSQL | `percona-postgresqlNN-server-debuginfo` (+ `-debugsource`) | About 64 MB |
| MongoDB | `percona-server-mongodb-server-debuginfo`, unpacked with `rpm2archive` rather than installed (mongod's debug file is about 10 GB, over cpio's 4 GB limit) | Symbols only by default; **Read with types** on the Cores list builds a reduced debug file once per build id: a 2.9 GB download (several minutes), and the file takes about 2 GB on the client's disk (10 GB apparent, sparse). Without it the frames still show lock-manager and write-concern waiters |
| Valkey | `percona-valkey-debuginfo`, `percona-valkey-debugsource` | The server's own types come from a donor build, made once per version and architecture |

On Debian and Ubuntu, Percona Server and PXC use their `-dbg` package. The other products are
read with symbols only.

### Memory

gdb keeps a large MySQL core's symbols and types in memory, and a reader's gdb runs beside the
session of the Stack tab, so the two together can need more than 8 GB. When a client runs out, the
kernel stops gdb: the session ends, or the reader fails, and the message says how much memory the
client had.

**Settings › Administration › Memory for core dump analysis** is **Automatic** or your own limit
in GB, the same for every analysis client. A change reaches the clients that exist:

- **More** is given at once, also while a core is open on the Stack tab.
- **Less** waits until no reader runs, nobody has the Stack tab open and its gdb has ended.

`CORE_CLIENT_MEMORY_GB`, when set, is used instead, and the setting then shows that value. The
**Analysis clients** list and `dbcanvas coreclient ls` show each client's limit. On Docker Desktop
and Rancher Desktop, Docker's own memory is set in that program's settings.

### gdb on the analysis client

- **One reader gdb at a time per client.** In the lab each gdb with MySQL's debug files used
  2.5 to 5.8 GB; two at once on a small client were both killed.
- **A memory cap**, `ulimit -v`, set by `CORE_GDB_VMEM_GB` (default 12, or the client's memory when
  that is more; `0` turns it off). Batch gdbs always have it. The interactive session (the Stack tab, and the readers run in it) has it
  only when `CORE_GDB_VMEM_GB` is set, so that exploring a large core is not cut off by a default.
- **gdb's index cache** is on and kept under `/var/cache/dbcanvas/gdb-index`, with the reduced
  debug files and type donors, so the second gdb on a build starts in seconds.
- **Symbols only** (`set debug-file-directory /nonexistent`) is the default for MongoDB, and the
  mode used when the debug packages could not be installed. Stacks then come from the binary's
  own symbol table.

For MySQL with debug files, a client with less than 6 GB of memory gets a warning.

### Core facts

The check step writes `core-facts.json` to `<core>.readers/core-facts.json`. If the core's
directory is read-only (the usual mount), it goes to `/var/lib/dbcanvas/cores/<core>.readers/`
instead. A core read without **Analyse** gets the same check before its first reader. Every gdb
gets the file's path in the convenience variable `$dbc_core_facts` and in `DBC_CORE_FACTS`. The
facts come from the core's ELF headers and notes alone, without gdb:

- `truncated`, `size` and `expected_size`
- `threads`, `signal` (number, name, sender, sent by the process itself or not), `exe`, `args`
- `coredump_filter`: from a `DBCANVAS` note in the core, a `coredump_filter` file beside the
  core, or otherwise inferred bit by bit
- `absent`: mappings whose bytes are not in the core. gdb would read these from the file on disk
  as it is now: `galera.cache`, PostgreSQL DSM segments and other shared file mappings
- `excluded`: anonymous memory the kernel left out, such as the InnoDB buffer pool
- `hints`: Galera mapped, the gcache, and whether PostgreSQL's main shared-memory segment is in
  the core

The JSON shape is documented at the top of `app/coreprep_facts.go`.

## Readers per engine

A **reader** asks a core one question. **Verified** means checked field by field against a live
server of that version in the lab; **read** means it ran on a core of that version and its output
was checked, but not every field against a live server. Elsewhere a reader still runs and marks
what it could not read as absent, with the reason.

| Engine | Readers | Verified | Read |
| --- | --- | --- | --- |
| Any process | `any.process` (signal, sender, executable), `any.threads` (stacks, grouped), `any.mutexes` (pthread mutex and rwlock owners), `any.syscalls` (system calls with arguments), `any.fds` (open files, from beside the core) | any build: these read the core's notes, registers and symbols | |
| MySQL, Percona Server | `mysql.mdl`, `mysql.rowlocks`, `mysql.sessions`, `mysql.server`, `mysql.binlog`, `mysql.replication` | 8.4.13 | |
| | `mysql.threadmap`, `mysql.time`, `mysql.innodb`, `mysql.innodb.semaphores`, `mysql.files`, `mysql.errorlog`, `mysql.server.memory` | | 8.4.13 |
| Galera, PXC | `galera.state`, `galera.view`, `galera.gcomm`, `galera.flow`, `galera.monitors`, `galera.sessions`, `galera.errorlog` (and every MySQL reader) | | 8.4.13 |
| PostgreSQL | `postgres.activity`, `postgres.backend`, `postgres.locks`, `postgres.time`, `postgres.settings`, `postgres.shmem`, `postgres.wal` | 17.12.1, 19.0.1 | 13 to 18 (`postgres.wal` 15 to 18) |
| MongoDB | `mongodb.hang`, `mongodb.ops`, `mongodb.locks`, `mongodb.repl`, `mongodb.wiredtiger`, `mongodb.config`, `mongodb.log` | 8.0.40-17 | `mongodb.hang` on 6.0 and 7.0 |
| Valkey | `valkey.clients`, `valkey.hang`, `valkey.info`, `valkey.keyspace`, `valkey.replication`, `valkey.persistence`, `valkey.cluster`, `valkey.time`, `valkey.slowlog` | 9.1.5 | 8.0 to 9.0, and 7.2 for `valkey.time` (varies per reader; the By hand tab lists each) |

Most readers need the build's debug symbols (`needs: debuginfo`). `any.threads`, `any.mutexes`,
`mongodb.hang` and `postgres.backend` work from symbols alone; `any.process`, `any.syscalls` and
`any.fds` need neither. MongoDB is read symbols-only by default, so its type readers run only when
the reduced debug file was built; until then they are **off** ("needs types"), not failed.

## Readers and the API

A reader is a pair of files in `app/core_readers/<engine>/`: a YAML file that says what it is
(id, title, engine, products, needs, cost, versions, after, view, script, and optionally
question, sample, how, absent) and a Python script for gdb. The script prints one line,
`<<DBCANVAS <id>>> {json}`, with the reader's result.

Shared helpers live in `app/core_readers/_lib/`. A script line `# @@LIB@@` is replaced by every
helper that `_lib/ORDER` does not mark `engine`. A line `# @@LIB:a,b@@` is replaced by the
helpers it names and the helpers those need (their `# requires:` lines), in `ORDER` order. The
script served, run and packed in the kit therefore runs alone with plain gdb. Directories whose
names start with `_` (`_lib`, `_kit`, `_tools`, `_corewriter`) and files named `_x.py`, `test_*`
or kept in `tests/` or `testdata/` are not readers. All of these files are built into the
DBCanvas binary.

### Naming a core

`{core}` is `<stackId>~<nodeId>~<core file name>`. The stack and node are the analysis
client's, and the file is the core's name in that client's `/coredumps`, for example
`12~client1~core.mysqld.4242`. The form `12:client1:core.mysqld.4242` is accepted too.
`GET /api/gdb/cores` gives each core's `id` in the first form, and the page uses the same form.
On a built client the node is `coreclient-` and ten hex digits of the build, for example
`12~coreclient-2dcfa96705~core.mysqld.4242`. The id is the same before the client is built,
while it runs and after it was removed, and `/api/stacks/{id}/nodes/{nid}/gdb/…` takes that node
id like any other. An uploaded core that no analysis client reads yet is `upload~<upload id>~<core file>` (`how: uploaded`, with `upload`: the check and the build); Analyse takes it and answers with the core's id on the built client.

### Endpoints

| | |
| --- | --- |
| `GET /api/gdb/cores` | every core on your analysis clients, and every core collected or uploaded that no client reads yet (`id`, engine, build, size, signal, node, `state` new, preparing, ready, limited or failed, with `steps` and `progress` while preparing, the verdict so far and how many readers have run; `client: "hidden"` on a built client, where `node` is the node the core came from), and `nodes`: the nodes a core can be taken of, with `can.live`, `can.abort` and `can.arm` (`{ok, why}`), and `armed` on a node that waits for its next crash (`since`, `ready`, `changed`, `pending`, `warnings`, `corePattern`, `coreLimit`, `checked`, `error`, `restarted`, `caught`: `[{path, bytes, at, collecting, coreDir}]`). A core the armed watch caught has `how: "crash"` and `takenBy.source: "crash"` |
| `GET /api/gdb/targets` | the Linux Clients deployed for core-dump analysis, and the built clients that are running (`hidden: true`) |
| `POST /api/gdb/cores/take` | take a core: `{stackId, nodeId, kind: live\|abort, confirm, pid, dryRun}`. `dryRun` answers with the size, the pause, the warnings and whether an abort is offered |
| `POST /api/gdb/cores/arm` | wait for the next crash on a node: `{stackId, nodeId}` → `{armed, message}`; 409 with the reason on a container whose core would land outside it |
| `DELETE /api/gdb/cores/arm?stackId=&nodeId=` | stop waiting and put back what arming changed (the body `{stackId, nodeId}` works too) → `{disarmed, restored: [...]}`; 404 when the node is not armed |
| `POST /api/gdb/cores/{core}/analyse` | prepare the analysis client for this core, then run the quick readers (202). For a core no client reads yet, the stack's client for its build is built or reused first (the step **Build the analysis client**); while it has no container, the endpoints that need gdb answer 409 with what it is doing, and the reads of results answer from the DBCanvas host. Body `{"withTypes": true}` builds MongoDB's reduced debug file first (a download of about 3 GB; the Cores list's **Read with types** does this). For an uploaded core no client can be built for: 409 with `error` and `fit`. Analyse again runs once more every reader, of any cost, that failed, read nothing or read only part of the core (ok with errors) |
| `GET /api/gdb/readers` | the registry; `?core=` or `?product=` marks which readers apply |
| `GET /api/gdb/readers/{rid}/script` | the stand-alone script, as text (`?download=1` to save it) |
| `GET /api/gdb/kit?engine=` | a `.tar.gz` with every reader for that engine and the kit's own files |
| `GET /api/gdb/cores/{core}/readers` | each reader's state for this core: idle, queued, running, done, failed, or off (it needs types this build's symbols lack: Valkey's type donor, MongoDB's reduced debug file). Asking to run readers on a core that is not on the analysis client answers 404 |
| `POST /api/gdb/cores/{core}/readers?set=cheap` | run the quick readers (cost `seconds`); `set=all` runs them all; `&rerun=1` runs again the readers that already have a result |
| `POST /api/gdb/cores/{core}/readers/{rid}` | run or re-run one reader |
| `DELETE /api/gdb/cores/{core}/readers/{rid}` | cancel a queued or running reader |
| `GET /api/gdb/cores/{core}/readers/{rid}` | the reader's result: its JSON with `state` and `at` added |
| `POST /api/gdb/cores/{core}/readers/{rid}/reveal` | one masked value: `{"field": "s3"}` (the ref the masked text names) → `{field, label, value, showS}`. Admin only, audited (see [Masked values and Reveal](#masked-values-and-reveal)) |
| `POST /api/gdb/cores/{core}/investigation` | send to an investigation: `{caseId, title, node, verdict, sections: [{reader, section}], roots}` → `{caseId, added, skipped}` (see [Send to an investigation](#send-to-an-investigation)) |
| `GET /api/gdb/cores/{core}/waits` | one wait-for graph, joined from every result, with its roots |
| `DELETE /api/stacks/{id}/nodes/{nid}/gdb/session` | close the interactive gdb session (the Stack tab's) on that analysis client |
| `GET /api/gdb/cores/{core}/verdict` | what happened: a class, a paragraph whose sentences name their reader, when the core was taken, tiles, `beside` (the files collected beside the core), and `takenBy` when a Query Runner run took it |
| `GET /api/gdb/compare?cores=a,b,c` | cores of several Galera members at one moment (see [Members of one cluster](#members-of-one-cluster)): `{members: [{core, name, uuid, seqno, safe_to_bootstrap, file_seqno, last_committed, last_applied, position, position_from, view_status, view_conf_id, view_size, view_members, peers, missing, evidence, taken, taken_from, non_primary_since}], peers, answer: {text, node, core, seqno, equal}, warnings, spread_s}`. 2 to 9 cores; 400 for a malformed or repeated core, 422 for a core that is not MySQL/Galera |
| `GET /api/gdb/cores/{core}/compare?with={other}` | two cores of one engine compared (see [Comparing two cores](#comparing-two-cores)): `{a, b, sameBuild, sameServer, sameProcess, between_s, summary: [{text, evidence}], readers: [{id, changes}], roots: {persisting, new, resolved}, onlyA, onlyB}`. 400 when `with` is missing, malformed or the same core; 422 for cores of different engines |
| `POST /api/gdb/cores/upload` | upload a core (see [Upload a core from another server](#upload-a-core-from-another-server)). Multipart in one request: file parts `bundle`, or `core` and `binary` (`libs`, `beside`, `options`, `errorlog` optional), fields `product`, `version`, `os`, `osVersion`, `arch` when the bundle cannot say them; 202 with the upload. Or raw pieces, resumable: the body is one piece, `?part=…&name=…&offset=<bytes of this file already sent>[&upload=<id>][&done=1][&finish=1]`; a piece past what arrived is refused (409) with what did arrive. Over `CORE_UPLOAD_MAX_BYTES`: 413 |
| `GET /api/gdb/uploads`, `GET /api/gdb/uploads/{id}` | the uploads: `state` receiving, queued, unpacking, checking, placing, done or failed, `step`, `progress`, `received` per file, and when checked `check` (`buildIdMatch`, `missing`, `mismatched`, `truncated`, `warnings`), `build` (product, version, OS, architecture, `coreDir`, `libDir`), `notes`, `masked`, `coreId`, and `fit`: whether a client can be built (`ok`, `standIn`, `server`, `client`, `text`). The list also has `systems`: the operating systems and releases a client can be built for |
| `PATCH /api/gdb/uploads/{id}` | correct the build of an uploaded core: `{"product", "version", "os", "osVersion"}`, empty for what was detected → the upload with its new `build`, `fit` and `coreId`. 409 while the core is being prepared or read, or a deployed analysis client mounts it |
| `DELETE /api/gdb/uploads/{id}` | cancel an unfinished upload, or remove an uploaded core and its readers' results (409 while a deployed analysis client mounts it) |

Readers run in their own batch gdb (`gdb -batch`) on exactly the core asked for, never in the
Stack tab's interactive session: in that session the same scripts ran 3 to 17 times slower, and it
holds one core at a time. Cheap readers (cost `seconds`) share one gdb, up to 8, so the load is
paid once; each still prints its own line. One reader gdb runs at a time per analysis client, with
the memory cap and the index cache. Each reader has a time limit set by its cost: 60 s
(`seconds`), 3 minutes (`tens`) or 10 minutes (`minutes`), counted from that reader's own start
(gdb's load of the core is not counted). A reader that overruns ends its gdb; the readers that
had not started yet then run again on their own. The interactive session is only the Stack tab's;
the page's Close core, or the `DELETE …/gdb/session` endpoint, closes it.

Before a script runs, DBCanvas sets `DBC_TEXT = 0`, `DBC_BESIDE` (`/coredumps/<core>.beside`),
`DBC_CORE_FACTS`, `DBC_TYPE_DONOR` (Valkey's donor, also as `VALKEY_TYPES` in the environment),
`DBC_SYMBOLS_ONLY` when the session has no debug files, `DBC_SECRETS = 1` (below), and any `DBC_…` values given in the POST
body (`{"vars": {"DBC_TYPE_DONOR": "…"}}`).

### Where results are kept

- **On the analysis client**, beside the core in `/coredumps/<core>.readers/<rid>.json`. When
  `/coredumps` is read-only (the usual mount), they go to
  `/var/tmp/dbcanvas-core-readers/<core>.readers/` instead.
- **On the DBCanvas host**, in `core-readers/` next to the database file, in one directory per
  core id and build id. A core that is opened again shows its results at once, without gdb.
  Results from another build of the same file name are not reused.

Opening the gdb session through the API needs a token with the `write` scope (see
[HTTP API](API.md)).

### Masked values and Reveal

A core holds what the process had in memory, passwords included. Readers mask secrets by default
(statement literals after `IDENTIFIED BY`, `PASSWORD(…)`, `SOURCE_PASSWORD=`, `SET PASSWORD`,
`AUTH`; option values and environment variables whose names look like secrets; URL passwords;
PostgreSQL settings such as `primary_conninfo`'s password): the page shows that a value is set and
its length, `******** (set, 8 bytes)`. A reader run by hand, or from the kit, prints exactly that
and nothing more (`--raw`, or `DBC_RAW=1`, turns masking off there).

When DBCanvas runs a reader it sets `DBC_SECRETS = 1`. The masked text then names a ref,
`******** (set, 8 bytes, ref s3)`, and before its envelope the reader prints one more line,
`<<DBCANVAS-SECRETS <rid>>> {"s3": {"label": "MYSQL_PWD", "value": "…"}}`, with the values of the
refs that envelope names. DBCanvas takes that line out of gdb's output before anything reads or keeps
it: it is never in the stored envelope (on the host or on the analysis client), in `GET
…/readers/{rid}`, in an error message or in a log. The values are encrypted with the database's key
(the one `encryption: generated a new key` names; `-rotate-encryption-key` re-encrypts them too),
kept per core, reader and ref, and replaced when the reader runs again; removing a core's results
removes them.

**Reveal**, beside a masked value on the page, asks `POST …/readers/{rid}/reveal {"field": "s3"}`.
Only an admin may: the owner's browser, the control socket or a token with the `admin` scope; a
token with `write` and a shared-session guest are refused. Each reveal is written to the audit log
(`GET /api/system/audit`, admin): who (and through which token), when, the core, the reader and the
field, never the value. Admins read it under **Settings → Administration → Audit log**
(`#settings/administration`): newest first, 50 to a page (**Older**, **Newer**), each entry with
who, when (local time, UTC on hover), the action in words (*Revealed a masked value*), the core
(click it to open that core on the Core dump page, at the reader the value was in) and the reader
and field with the value's label. A shared-session guest never sees Settings; a refused read says
*admins only*. Through the API it pages with `?limit=` (default 200, at most 1000) and `?before=`
(an entry id): the answer's `next` is the `before` of the next page, 0 when there is none. The page
shows the value for 30 seconds, then masks it again; it is not kept. Comparing two cores ignores the
refs; copy as text, investigations, kits and scripts carry the mask without them.

A result read on another DBCanvas, by hand or with the kit, or by a version without Reveal, keeps only the
mask (`******** (set, 8 bytes)`, no ref), and a ref whose value is no longer kept answers 404
("that value is not kept on this DBCanvas: run the reader again to reveal it …"). In both cases the
page offers **Run the reader again to reveal** beside the masked value (to whoever may reveal): it
runs just that reader again here, and its new result names refs that Reveal answers.

The readers mask this way, with a length and, in a run by DBCanvas, a ref:

- **MySQL / Percona Server / PXC**: statement literals (`IDENTIFIED BY`, `PASSWORD(…)`,
  `SOURCE_PASSWORD=`, `SET PASSWORD`), option values, environment variables, URL passwords.
- **PostgreSQL**: settings whose names look like secrets, the password in a conninfo
  (`primary_conninfo`, the WAL receiver's conninfo) or a `postgresql://user:…@host` URI, and
  statement literals after `PASSWORD` (`ALTER/CREATE ROLE|USER … PASSWORD '…'`) in queries,
  `debug_query_string` and error messages.
- **Valkey**: `AUTH` and `HELLO … AUTH` arguments, `MIGRATE … AUTH`/`AUTH2`, `ACL SETUSER`
  passwords and hashes (`>…`, `<…`, `#…`, `!…`), `CONFIG SET` of `*pass*`/`*auth*` values, sensitive
  configs (`requirepass`, `masterauth`), `server.requirepass`/`masterauth` in the persistence
  reader's credentials section, and a query buffer or ACL LOG client info that holds
  `AUTH`/`HELLO`/a password (hidden whole, revealable whole).
- **MongoDB**: command and option fields whose names look like secrets (`createUser pwd`,
  `security.keyFile`, `credentials`, SASL `payload`, `storedKey`, `serverKey`, tokens), the same in
  log lines, and passwords in connection strings (`mongodb://user:…@host`).

A script loaded on its own, without the shared helpers (`_lib`), still masks (Valkey `********`,
MongoDB `<masked>`, MySQL `<secret>`, PostgreSQL conninfo and statement passwords `********`),
without a length.

### Send to an investigation

**Send to an investigation**, beside **Compare with another core** above the tabs, puts what the page
shows of a core into an investigation (Investigations, `#diagnose/analysis`), a new one or one of
yours: tick the verdict, the chain of a wait-graph root (what waits on it, directly and through
others) and the readers whose sections to send. Each reader's block has the same button for its
sections (and, when it has more than one, **Send this section** beside each), and on the Waits tab
each root has it for its chain. Each becomes one evidence item of
kind *core dump*: text, masked as the page shows it (Reveal refs removed, revealed values never
included), dated by the core's time bounds (UTC, so it lines up with the investigation's other
evidence) and proposed to the core's node. The item keeps a link to the exact place it came from:
`{kind: "core", core, view, reader, section, root, label}`, where `reader` is the reader a section
came from, `section` the index of the one section sent (absent when the whole reader was), and
`root` the wait-graph root of a chain. Clicking it in the investigation opens the core again at the
view it came from, scrolls to that reader's block, that one section or that root's line on the
Waits tab, and lights it for a few seconds. An item sent before this release, whose link names the
view alone, opens the view; a reader that no longer applies to the core is said so above the tabs. Sending the same text twice is skipped as already there.

## Comparing two cores

Two cores of one server, a few seconds or minutes apart, say what one core cannot: whether the
server was stuck or only slow. **Compare with another core**, above a core's tabs, lists the other
cores of the same engine; pick one and **Compare**. The earlier of the two is always read as
the first, whichever was open.

The comparison uses only the readers that have a result in both cores (run **Read everything** on
each first); the readers only one core has are named at the end. It shows:

- **What changed**, a few sentences, each linked to the reader whose changes it rests on:
  - the time between the cores, from their time bounds (a range when both have a lower and an
    upper bound); without a time bound on both, changes are listed without rates;
  - whether the builds differ, and whether the cores are of different servers, or of one server
    that restarted between them (a different pid): then sessions and waits are not matched,
    because the same id names a different session;
  - **the same root persisting**: a root of the wait graph in both cores with sessions still
    behind it is strong evidence of a hang ("The same root persists: conn 9, with 3 behind it
    then and 5 now, 41 s later");
  - sessions and threads **still in the same wait**, and for how long more ("conn 12 still waits
    on MDL_EXCLUSIVE on shop.orders (on conn 9) 41 s later: 12 s, then 53 s"); waits that began
    or ended; sessions that appeared or went;
  - **positions** that advanced or did not: LSNs, GTID sets (counted in transactions), binary log
    positions, Galera seqnos, PostgreSQL WAL positions, oplog optimes, replication offsets.
    "Nothing moved between the two in mysql.innodb: Current LSN unchanged" means nothing was
    written in between;
  - **counters** that moved, with their rate over the time between the cores; the history list
    length first.
- **Roots of the wait graph**: persisting, new in the later core, resolved since the earlier.
- **By reader**: every change each reader shows, marked still waiting, stuck, advanced, moved,
  appeared, gone, new wait, wait ended or changed.

Between two servers (two members of a cluster), positions say which is **ahead** or **behind**
instead, and counters only that they differ.

Values that always differ (addresses, clocks, uptime) are not compared.

### Members of one cluster

After a whole Galera cluster fails, the question is which node to bootstrap from. Take a core of
each member close in time (or collect the cores they left), run the readers on each (at least
`galera.state`, `galera.view` and `galera.gcomm`), then on the **Cluster** tab choose
**Compare members…** and tick one core per member. The page shows:

- the answer: "Bootstrap from pxc-02: highest seqno 48215", or "All equal at seqno N: any member
  can bootstrap" (naming the one with `safe_to_bootstrap=1`). The position is grastate's seqno in
  memory, or, where that is -1 (a node that was running), the commit monitor's last committed
  seqno, which is what `--wsrep-recover` should find;
- warnings: cores taken more than two minutes apart (not one moment), cluster UUIDs that differ
  (seqnos of different histories do not compare: only the members of the most common UUID are
  weighed), a member whose readers have not run, positions from memory rather than grastate, and
  `safe_to_bootstrap=0` on the node to bootstrap from; a member that was non-Primary while another
  was Primary ("pxc-3 is non-Primary since 08:18:23.630 UTC and 535 behind the highest"), and a
  Primary one further behind than the commits made between the cores; with every member Primary in
  one view, that the differences are those commits, not lag;
- a row per field and a column per member: cluster UUID, seqno and `safe_to_bootstrap` in memory,
  the seqno in the `grastate.dat` collected beside the core, last committed, last applied, the
  position it would rejoin at, its view, when its core was taken;
- how each member saw the others: a row per member and a column per peer, with the link state and
  when it last heard from that peer (its own cell says **this node**).

The picker lists the cores of the open core's cluster on whichever analysis client each is: the
same cluster UUID once `galera.state` has read them, else the Galera cores of the same stack.

### A core taken by a Query Runner run

When a Query Runner run takes a live or a fatal core (the Evidence panel's **Live core…** or
**Fatal core…**, or an evidence trigger with `take`), the take is recorded with the run, its
scenario, the time into the run, the server and the connection ids of each card's sessions. The
core's Overview then says "Taken by Query Runner run … at 41 s into the run: a live core of ps-01",
lists each card's sessions by connection id with what the core shows of them ("conn 12 waits on
MDL_EXCLUSIVE on shop.orders (on conn 9) for 53 s"), and, when the run has expectations, a
table of each expectation, what the run measured (once the run has ended and while DBCanvas holds
it), and what the core shows of the sessions it is about. In the Sessions tab, the run's sessions
are marked **run card: \<label>**. In the
run, the take in the Evidence panel links to the core's Overview once an analysis client mounts
the directory the core was collected to (`GET /api/queryrun/runs/{id}/takes` gives each core's
`coreDir`, `coreName` and `coreId`). The records are kept in
`core-readers/_queryrun-links.json` next to the database file.

### A core taken at a Packets hit

A Packets flight recording can take a core of the server when its trigger fires: tick **Take a
core of the server at the hit** (see [Packets: Record until something happens](PACKETS.md#record-until-something-happens)).
It is a live core, taken as **Take a core** takes one (the core writer, never an abort, never left
stopped), of the recorded database server you pick, else the server the hit was on, else the
first recorded one. A re-arming recording takes one at each hit, up to 3 per recording, and none
while the previous take is still running (the core pauses the server, and a take at every hit of a
busy trigger would change what the next hits record); a hit that gets none says why in the
recording's notes. Each core is collected like any other, and its Overview says "Taken at the
Packets hit "MySQL error 1213 …" (capture …), 2.4 s after it: a live core of ps-01" ("Taken at
Packets hit 2 …" for a later hit), with **Open the capture**. Each hit of the capture says when its
core was taken and opens its Overview (**Open the core**) once the Core dump page lists it. In the
API, the ring's `coreAtHit` and `coreNode` (`{stackId, nodeId}`) ask for it; the capture's
`recorder.cores` answers with one record per core (`state` taking, taken or failed, `label`,
`hit`, `afterMs`, `path`, `coreDir`, `coreName`, `coreId`, `message`), and `recorder.core` is the
latest of them, as it was when a recording took one. The core's `takenBy` has `source:
"packets"`, `captureId`, `hit`, `hitWhat` and `afterHitMs` of its own hit. The record is kept with
the Query Runner's.

## The Stack tab

The Stack tab is the live gdb session on the core. Opening a core starts it on the analysis
client; it stays open for three minutes after you leave the page, so a reload does not reload the
core.

**Pick a core.** The left column lists each core in `/coredumps` with its size, executable and
signal. Two warnings mean the backtrace cannot be trusted:

- **different build**: the binary is not the one that produced the core.
- **N objects missing**: that many libraries the process had loaded are not in the library
  directory.

### Read the verdict

The banner reads the whole stack and states what went wrong, why, and the evidence it used:

| Class | Meaning |
| --- | --- |
| `stack-exhaustion` | A function recursed until the thread ran out of stack |
| `null-deref` | A method was called on a null or near-null object (for example `this = 0x30`: null plus a 48-byte field offset) |
| `heap-corruption` | glibc's allocator detected its own data already broken: a double free, an invalid free or an overrun. Not reported as an assertion |
| `bad-pointer` | A memory fault that is neither a stack overflow nor a null, often a stale pointer to freed or moved memory |
| `assertion` | The server's own check failed and it aborted; the failed condition, file and line are shown |
| `exception` | An uncaught C++ exception (or a direct `std::terminate()`) ended the process |
| `signal` | The process was killed by a signal that matches none of the above |

The readers' verdict on the Overview adds the classes a stack alone cannot tell: `hang`,
`hang-abort` (a server aborted while stuck: by its own long-wait monitor, by another process, or
by DBCanvas's abort take, each named as such), `snapshot` (a live core),
`killed`, `out-of-memory` and `cluster`.

The banner also shows, where available:

- **The culprit frame.** MySQL catches its own fatal signals, so frame 0 is always the signal
  handler. The page opens on the real frame below `<signal handler called>`.
- **The faulting address**, from the core, explained (`0x0` is a null object; an address outside
  the valid range was never a pointer) and matched to the variable that held it.
- **The SQL being run**, read from the crashing thread.
- **The source line** being executed, with the frame's values for the names on it.
- **The size of a recursion** across the whole stack (for example "repeats 212 times, 1,060 of
  1,085 frames"), and the input argument just below it.

If no signal was recorded, the core was probably taken live rather than by a crash, and the
verdict says so.

### Follow the stack

- The signalled thread is first and selected. Other threads are labelled by what they were doing.
- C-runtime frames are dimmed. A repeating cycle of up to eight frames is folded into one row with
  a **×N** count.
- **fold library** (on by default) collapses runs of system-library frames into one band.
- **filter frames** shows only frames whose function matches what you type.
- **jump**: **culprit**, **fault**, and **▲ own** / **▼ own** (previous / next frame in the
  program's own code).
- **This thread** / **All threads**: **All threads** is `thread apply all bt`, with identical
  stacks folded into one row (for example `20×`). Click a thread number to open its stack.
  **Copy** copies every stack as text.
- **full** adds each frame's arguments and locals, like `bt full`, for the top 40 frames.
- When **Server state** has been read, a thread waiting on an InnoDB row lock shows **Blocked.**
  with the holding thread, its query and a link to its stack; the holder shows **Blocking N
  threads**.

### Read the frame and its source

- **Source:** the whole file of the selected frame, scrolled to the crashing line.
- **Frame:** arguments and locals. Click a struct to see its fields, or a pointer to follow it.
  **+** sends a value's expression to **Evaluate**. Pretty-printers are off, so a `std::string`
  shows its readable text first, then its internals.
- **Evaluate:** a C expression in the selected frame (`node->type`, `*state`), re-read when you
  change frames.
- **gdb console:** any other command, such as `info sharedlibrary` or `x/16xb $rsp`. `shell`,
  `python`, `guile`, `source`, `file` and similar commands are refused until you tick **Allow
  shell commands**; the session log records it.
- **Maximize** any panel with the arrows in its corner; **Esc** docks it again.

Opening a C++ value can take tens of seconds the first time, while gdb loads that type's debug
information. A command is given up after five minutes. A core is a dead process: there is no
continue, no breakpoints, and no function calls.

### Run it in your own terminal

Once a core is open, **Run this in your own terminal** holds the gdb command line for this core,
ready to copy. For example:

```sh
docker exec -it dbcanvas-12-linuxclient-01 gdb -nx \
  -ex "set auto-load off" \
  -ex "set startup-with-shell off" \
  -ex "set pagination off" \
  -ex "set print pretty on" \
  -ex "set sysroot /sysroot" \
  -ex "set solib-search-path /sysroot:/sysroot/lib64" \
  -ex "set debug-file-directory /usr/lib/debug" \
  -ex "thread apply all bt" \
  /sysroot/mysqld /coredumps/core.1234
```

## Server state

![Server state: a lock pile-up named in the verdict band, the server tiles, the waiting transactions with the one that blocks them, and the sessions](screenshots/core-dump-server-state.png)

For MySQL and PXC cores open in the Stack tab, the **Server** tab also reads the server's own
structures in one gdb pass. On a large core the first read takes a minute or two; the result is
cached. Each panel offers the gdb commands that produce it.

- **Verdict band:** a PXC node outside the Primary component, a lock pile-up naming the
  transaction everything was queued behind, a fault, or a healthy snapshot.
- **Headline tiles:** server version and start time, session count, binlog file and position,
  InnoDB history-list length, and redo written since the last checkpoint.
- **Lock waits:** each waiting InnoDB transaction and the transaction blocking it, with their SQL.
- **Sessions:** every connection with thread id, account, command, time, database, state and
  query. A running session links to its stack.
- **Error log:** `performance_schema.error_log`'s buffer, oldest first.
- **Galera / PXC cluster:** `wsrep_ready`, cluster status, member count, node name and address,
  provider, `gcomm://` address and SST method.

Not in a core: Galera's gcache (a file mapping the kernel leaves out) and the write-set history.
A PXC node that a cluster evicts after an inconsistency vote leaves without crashing, so it
produces no core.

## Limits

- The **Server** tab reads MySQL and PXC cores only; PostgreSQL, MongoDB and Valkey cores are
  read with their readers.
- A finished preparation is kept on the DBCanvas host, in `core-readers/_prep/` next to the
  readers' cache, so a core stays **Read** or **Read · limited** after DBCanvas restarts. One
  that was being prepared when DBCanvas stopped shows **Analyse** again. An analysis client that
  is deployed again (or built again after being idle) is a new container, and its cores start
  over; their readers' results are kept.
- A built analysis client is kept in `core-readers/_clients.json` with the cores recorded for it.
  A core collected before this release is not recorded: bring it to the analyzer again.
- On Debian and Ubuntu, PostgreSQL, MongoDB and Valkey clients read with symbols only (see the
  table under [Preparing the analysis client](#preparing-the-analysis-client)).

## See also

- [Stacks](STACKS.md): the Linux Client node and its options
- [Query Runner](QUERY_RUNNER.md): take a core during a run
- [Operator Debugger](OPERATOR_DEBUGGER.md): a similar page for a live Kubernetes operator
