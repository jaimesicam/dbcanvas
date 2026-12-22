# Core dump

The **Core dump** page reads a database server's core: what every thread was doing, who waited
for whom, the sessions and their statements, the engine's and the cluster's state, and a verdict
on what happened, with each sentence naming the evidence it came from. It works for Percona Server
for MySQL, Percona XtraDB Cluster, PostgreSQL, MongoDB and Valkey (see
[Readers per engine](#readers-per-engine) for how far each is verified). The core is read with gdb
on an analysis client in DBCanvas; nothing is installed on the machine that crashed.

Open it from **Diagnose › Core dump** on the rail, at `#diagnose/core-dump`, or with **Open
analyzer** in the panel of a Linux Client set up for it.

![Core dump: the verdict, the crashing thread's stack and the selected frame's arguments and locals](screenshots/core-dump-analyzer.png)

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
  | **Failed** | Not even the core check could run. Hover for why. |

- Below, the cores on your database nodes that can be collected to an analysis client, the cores
  already collected, and the mounted directory of the selected analysis client.

Opening a core shows its tabs:

| Tab | What it holds |
| --- | --- |
| **Overview** | The verdict paragraph, when the core was taken (a lower and an upper bound, with their sources), the tiles, the widest waits, every reader with its state, and what was collected beside the core |
| **Waits** | One wait-for graph joined from every reader: who waits on whom, the roots and how many wait behind each, deadlocks |
| **Sessions**, **Locks**, **Engine**, **Cluster**, **Server** | The readers' sections for that subject. **Cluster** appears for Galera cores. **Server** also keeps the one-pass server state described in [Server state](#server-state) |
| **Stack** | The live gdb session: threads, the stack, frame values, source, Evaluate and the gdb console (see [The Stack tab](#the-stack-tab)) |
| **By hand** | Every reader with its question, command line, sample output and script, and the kit for the engine |

A reader that needs debug symbols and has none says so and stays off; the others still run.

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
  `taken-by.txt` record beside it), not as a watchdog's.

**VM or container.** A fatal core is offered only where it is sure to land where it can be
collected:

- On a **VM node**, the node's own kernel writes it, unless the core size limit is 0, the
  `core_pattern` throws cores away, or (MySQL) `core_file` is off (`keepCoreDumps` in the design).
- On a **container node**, the Docker host's kernel decides. An abort is offered only when its
  `core_pattern` is a plain file name (the core lands in the server's working directory inside the
  container) and the core size limit is not 0. A pattern that pipes to a program (`|…`) or names a
  path is refused, with the reason. A live core works on both.

The list says "checked when you take" until DBCanvas has looked at the node; the take itself
checks, and refuses with the reason.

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

## Setting up an analysis client

An analysis client is a Linux Client deployed for core-dump analysis. It runs in a container,
because it reads the core and the libraries through read-only bind mounts from the Docker host. A
Linux Client set to run as a VM with core-dump analysis ticked is refused when the design is
validated. The server that crashed can run as a VM, or anywhere else.

1. Copy the core file and the crashed host's libraries to the Docker host, under
   **`GDB_MOUNT_ROOT`** (see [Where the files go](#where-the-files-go)). A core DBCanvas collected
   is already there.
2. In **Database Stacks**, add a **Linux Client** and set its OS and architecture to the ones the
   crashed server ran. An el8 and an el9 build of the same version are different binaries with
   different symbols. For a core DBCanvas collected, **Add the analysis client to the stack** fills
   in the OS, architecture, product and exact version from the node the core came from.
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
3. **Install the same build and its debug packages**, shown as *n of m*. After each package,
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
| MongoDB | `percona-server-mongodb-server-debuginfo`, unpacked with `rpm2archive` rather than installed (mongod's debug file is about 10 GB, over cpio's 4 GB limit) | Symbols only by default; **Read with types** on the Cores list builds a reduced debug file once per build id: a 2.9 GB download (7 to 9 minutes in the test), and the file takes about 2 GB on the client's disk (10 GB apparent, sparse). Without it the frames still show lock-manager and write-concern waiters |
| Valkey | `percona-valkey-debuginfo`, `percona-valkey-debugsource` | The server's own types come from a donor build, made once per version and architecture |

On Debian and Ubuntu, Percona Server and PXC use their `-dbg` package. The other products are
read with symbols only.

### gdb on the analysis client

- **One reader gdb at a time per client.** In the lab each gdb with MySQL's debug files used
  2.5 to 5.8 GB; two at once on a small client were both killed.
- **A memory cap**, `ulimit -v`, set by `CORE_GDB_VMEM_GB` (default 12; `0` turns it off). Batch
  gdbs always have it. The interactive session (the Stack tab, and the readers run in it) has it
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
| Valkey | `valkey.clients`, `valkey.hang`, `valkey.info`, `valkey.keyspace`, `valkey.replication`, `valkey.persistence`, `valkey.cluster`, `valkey.time`, `valkey.slowlog` | 9.1.5 | 8.0 to 9.0 (varies per reader; the By hand tab lists each) |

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

### Endpoints

| | |
| --- | --- |
| `GET /api/gdb/cores` | every core on your analysis clients (`id`, engine, build, size, signal, node, `state` new, preparing, ready, limited or failed, with `steps` and `progress` while preparing, the verdict so far and how many readers have run), and `nodes`: the nodes a core can be taken of, with `can.live` and `can.abort` (`{ok, why}`) |
| `POST /api/gdb/cores/take` | take a core: `{stackId, nodeId, kind: live\|abort, confirm, pid, dryRun}`. `dryRun` answers with the size, the pause, the warnings and whether an abort is offered |
| `POST /api/gdb/cores/{core}/analyse` | prepare the analysis client for this core, then run the quick readers (202). Body `{"withTypes": true}` builds MongoDB's reduced debug file first (a download of about 3 GB; the Cores list's **Read with types** does this). Analyse again runs once more every reader, of any cost, that failed, read nothing or read only part of the core (ok with errors) |
| `GET /api/gdb/readers` | the registry; `?core=` or `?product=` marks which readers apply |
| `GET /api/gdb/readers/{rid}/script` | the stand-alone script, as text (`?download=1` to save it) |
| `GET /api/gdb/kit?engine=` | a `.tar.gz` with every reader for that engine and the kit's own files |
| `GET /api/gdb/cores/{core}/readers` | each reader's state for this core: idle, queued, running, done, failed, or off (it needs types this build's symbols lack: Valkey's type donor, MongoDB's reduced debug file). Asking to run readers on a core that is not on the analysis client answers 404 |
| `POST /api/gdb/cores/{core}/readers?set=cheap` | run the quick readers (cost `seconds`); `set=all` runs them all; `&rerun=1` runs again the readers that already have a result |
| `POST /api/gdb/cores/{core}/readers/{rid}` | run or re-run one reader |
| `DELETE /api/gdb/cores/{core}/readers/{rid}` | cancel a queued or running reader |
| `GET /api/gdb/cores/{core}/readers/{rid}` | the reader's result: its JSON with `state` and `at` added |
| `GET /api/gdb/cores/{core}/waits` | one wait-for graph, joined from every result, with its roots |
| `DELETE /api/stacks/{id}/nodes/{nid}/gdb/session` | close the interactive gdb session (the Stack tab's) on that analysis client |
| `GET /api/gdb/cores/{core}/verdict` | what happened: a class, a paragraph whose sentences name their reader, when the core was taken, tiles, and `beside` (the files collected beside the core) |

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
`DBC_SYMBOLS_ONLY` when the session has no debug files, and any `DBC_…` values given in the POST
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

![Server state: the verdict, the server tiles, the sessions at the crash and the error log](screenshots/core-dump-server-state.png)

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
  is deployed again is a new container, and its cores start over.
- On Debian and Ubuntu, PostgreSQL, MongoDB and Valkey clients read with symbols only (see the
  table under [Preparing the analysis client](#preparing-the-analysis-client)).

## See also

- [Stacks](STACKS.md): the Linux Client node and its options
- [Query Runner](QUERY_RUNNER.md): take a core during a run
- [Operator Debugger](OPERATOR_DEBUGGER.md): a similar page for a live Kubernetes operator
