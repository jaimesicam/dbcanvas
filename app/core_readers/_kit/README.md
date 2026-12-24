# DBCanvas core kit

Read a database server's core on any Linux machine with gdb, without DBCanvas; and, on the
database host, take or collect a core with everything that has to travel with it.

| File | Where it runs | What it does |
|---|---|---|
| `dbcanvas-core-collect.sh` | the database host, as root | takes a live core (`--take`) or picks up one that is there (`--core FILE`), collects the files beside it, masks secrets in option files, packs `core-bundle-<host>-<time>.tar.zst` (`.tar.gz` when zstd is not installed) |
| `dbcanvas-corewriter.py` | the database host, as root | the live core writer the collector uses (python3, standard library only, aarch64 and x86_64) |
| `read-core.sh` | the analysis machine | runs every reader of an engine against binary + core, one gdb at a time, into `report/` |
| `readers/<engine>/*.py` | the analysis machine | one question each, stand-alone gdb scripts (`gdb -q -batch -nx -x SCRIPT BINARY CORE`) |

## 1. On the database host

```sh
sudo ./dbcanvas-core-collect.sh --take                  # a live core of the running server, now
sudo ./dbcanvas-core-collect.sh --core /var/lib/mysql/core.12345
sudo ./dbcanvas-core-collect.sh --core /var/lib/systemd/coredump/core.mysqld.27.….zst
```

The bundle (in `/var/tmp/dbcanvas-cores` unless `--out`) holds the core, `beside/` and, unless
`--no-libs`, `sysroot/` with the server binary, every library `ldd` names and every one the
process loaded at run time (MySQL's components and plugins), at their paths.

**A live core and the server.** The writer stops the server's threads for the copy (about one
second per GiB of memory it holds), waits at most two seconds for each thread to stop, takes the
registers of a thread that will not stop (one stuck in the kernel: a frozen or dead disk) from
`/proc/PID/task/TID/syscall`, and always lets the server go on: on its own exit, on a signal, and
through a watchdog if it gets stuck itself. The JSON it prints says which threads' registers were
synthesized. gdb's `gcore` is not used unless python3 is missing: it fails on some arm64 hosts
("Unable to fetch SVE/SSVE vector length") and on a frozen server it waits for ever and can leave
the server stopped. A Galera member paused past `evs.inactive_timeout` (15 s) is evicted, and a
MongoDB primary past `electionTimeoutMillis` (10 s) steps down: check the size first
(`python3 dbcanvas-corewriter.py PID --estimate`).

What is not in a core: InnoDB's buffer pool (`innodb_buffer_pool_in_core_file=OFF`, the default:
`MADV_DONTDUMP`), file mappings, and whatever `/proc/PID/coredump_filter` leaves out. A crash core
written by systemd-coredump is cut at 1-2 GiB by default; `beside/core-check.txt` says
`TRUNCATED` when it is, and such a core resolves nothing.

**Beside the core** (`beside/`): `error.log` (the last 3000 lines), `options/` (option files,
secrets masked: `password`, `*_auth`, `requirepass`, `primaryauth`, `primary_conninfo`, …, with
their length; `--raw` keeps them), `grastate.dat`, `gvwstate.dat`, `auto.cnf`,
`proc/{fd,task-syscall,status,limits,maps,coredump_filter,cmdline,threads}.txt` (while the
process is alive; `proc/task-syscall.txt` is each thread's `/proc/PID/task/TID/syscall` after its TID), `core_pattern.txt`, `dmesg.txt`, `journal.txt` (OOM kills leave no core: look here),
`coredumpctl.txt`, `package.txt`, `build-ids.txt`, `ldd.txt`, `writer.json`, `host.txt`.

**Secrets.** The core holds whatever the server had in memory: statement text, replication and
LDAP passwords, keys. Masking covers the option files only. Treat the bundle like the data.

## 2. On the analysis machine

Same architecture as the host, gdb 12 or newer, the exact server build's debug packages (below).

```sh
mkdir b && tar -C b -xf core-bundle-db1-20261222T101500Z.tar.zst
./read-core.sh --engine mysql --sysroot b/sysroot --beside b/beside \
    --debug-dir /usr/lib/debug  b/sysroot/usr/sbin/mysqld  b/core.mysqld.4242.1797903322
less report/report.txt          # report/<reader>.json is what the page shows
```

`read-core.sh` runs `readers/any/*.py` and `readers/<engine>/*.py` (galera adds mysql's), one
gdb at a time (a server's debug information takes gigabytes), each under `ulimit -v`
(`--mem-mib`, default 8192), with gdb's index cache on. `--only mysql.mdl,any.threads` runs a few;
`--type-donor FILE` gives the Valkey readers their types (below). One reader by hand:

```sh
gdb -q -batch -nx -iex 'set debuginfod enabled off' -ex 'set auto-load off' \
    -ex 'set pagination off' -ex 'set print object off' \
    -iex 'set sysroot b/sysroot' -ex "py DBC_BESIDE='b/beside'" [-ex 'py DBC_TEXT=1'] \
    -x readers/mysql/mdl.py  b/sysroot/usr/sbin/mysqld  b/core.mysqld.4242.1797903322
```

Without debug packages the readers that need only the core's notes and the binary's symbols
(threads, system calls, file descriptors, mutex owners by LWP, mappings, signal, command line)
still answer; the others say what they need.

## 3. Debug packages, per engine

Install the debug packages of exactly the build in `beside/package.txt` (same version and
release); `beside/build-ids.txt` has the build ids to check against
(`/usr/lib/debug/.build-id/xx/yyyy.debug`). Check with `rpm -q …` afterwards: dnf has been seen
to print success while installing nothing.

| Engine | EL (dnf) | Debian/Ubuntu (apt) | Notes |
|---|---|---|---|
| Percona Server 8.x | `percona-server-server-debuginfo percona-server-debuginfo percona-server-debugsource` | `percona-server-dbg` | the `ps-84-lts` repository is **not enabled by default**: `percona-release enable ps-84-lts release` first. `percona-server-debuginfo` is needed too: it holds the `.dwz` supplementary file, without which gdb says "could not find supplementary DWARF file" and resolves no type. About 1.9 GB installed; gdb takes 5-18 s to load it |
| PXC 8.x | `percona-xtradb-cluster-server-debuginfo percona-xtradb-cluster-debuginfo percona-xtradb-cluster-debugsource` | `percona-xtradb-cluster-dbg` | `pxc-84-lts` is **not enabled by default** either (`percona-release enable pxc-84-lts release`). Galera's own debug file (`libgalera_smm.so-….debug`) comes inside `-server-debuginfo`; without it only the wsrep-lib and cached `wsrep_*` values are read |
| PostgreSQL (Percona) | `percona-postgresqlNN-server-debuginfo` (+ `-debuginfo`, `-libs-debuginfo`, `-debugsource` for source lines) | | same repository as the server (`ppg-NN-release`), no debug repo; 64 MB. Statics are "optimized out" on arm64 -O2 builds: the readers take their addresses from the debug file's symbol table |
| PostgreSQL (PGDG) | `postgresqlNN-debuginfo` (from the PGDG debuginfo repository) | `postgresql-NN-dbgsym` | the readers are not verified with these packages |
| MongoDB (PSMDB) | `percona-server-mongodb-server-debuginfo` | | no `-debugsource` exists. 2.7 GB download, 12.3 GB installed, the mongod debug file is 9.9 GB **without an index**: gdb takes more than ten minutes and more than 6 GB on it. Use a **thin debug file** instead (35 compile units, about 104 MB, built in 10 s per build id; DBCanvas builds and caches it; `--debug-dir` the directory holding it). mongod is not stripped: without any debug file, thread lists, stacks with function names and globals by address work |
| Valkey (Percona) | `percona-valkey-debuginfo percona-valkey-debugsource` | | `dnf debuginfo-install valkey` finds nothing. The package has function names but **no types** for the server's own structures (built with `DEBUG=""`): build a **type donor**, an unstripped `valkey-server` from the same source RPM (`make BUILD_TLS=yes USE_SYSTEMD=yes`, about 4 minutes), and give it with `--type-donor`. The readers take addresses from the real binary and only types from the donor, and refuse a donor whose version differs |

## 4. Exit status and files

`read-core.sh` exits 0 when every reader printed its result line. `report/index.tsv` lists each
reader with ok/failed and its time; a failed reader's `.txt` holds the end of gdb's output
(exit 137 under `ulimit -v` means the memory cap: raise `--mem-mib`).
