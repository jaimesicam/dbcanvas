#!/usr/bin/env bash
# dbcanvas-core-collect.sh — on the database host: take a live core of the server with the
# DBCanvas core writer, or pick up a core that is already there, collect what lies beside it
# (error log tail, option files with secrets masked, grastate.dat/gvwstate.dat, /proc of the
# process, core_pattern, coredump_filter, build ids), and pack everything into one bundle,
# core-bundle-<host>-<time>.tar.zst, that the Core dump page's Upload takes.
#
# Usage (root):
#   dbcanvas-core-collect.sh --take [--engine E] [--pid PID] [--out DIR]
#   dbcanvas-core-collect.sh --core FILE [--engine E] [--binary PATH] [--out DIR]
# Options:
#   --engine mysql|galera|postgres|mongodb|valkey   found from the running processes if not given
#   --pid PID           the server process (default: the engine's main process)
#   --take              take a live core now with dbcanvas-corewriter.py (next to this script,
#                       or --writer PATH); gdb's gcore only when python3 is missing
#   --core FILE         a core that is already there (.zst/.lz4/.xz from systemd-coredump too)
#   --beside-only NAME  no core: only the beside files, into DIR/NAME.beside (taken just before
#                       a fatal core, while the process is still there to read)
#   --out DIR           where the core, the beside files and the bundle go (default /var/tmp/dbcanvas-cores)
#   --stop-limit S      how long the writer waits for threads to stop (default 2)
#   --no-bundle         leave the core and <core>.beside/ in DIR, do not pack them
#   --no-libs           do not put the binary and its libraries in the bundle
#   --raw               do not mask secrets in option files (they are masked by default)
#   --yes               no question before taking a live core
# The last line printed is JSON: {"core":…,"beside":…,"bundle":…,"writer":{…}}.
#
# The core itself holds whatever the server had in memory, passwords included: masking covers
# the option files only. Treat the bundle like the server's data.
set -u
ENGINE="" PID="" TAKE=0 CORE="" ONLY_BESIDE="" OUT=/var/tmp/dbcanvas-cores STOP=2 BUNDLE=1 LIBS=1 RAW=0 YES=0 WRITER="" BIN=""
HERE=$(cd "$(dirname "$0")" && pwd)
die() { echo "dbcanvas-core-collect: $*" >&2; printf '{"ok":false,"error":"%s"}\n' "$(printf '%s' "$*" | sed 's/["\\]/\\&/g')"; exit 1; }
while [ $# -gt 0 ]; do
  case "$1" in
    --engine) ENGINE=$2; shift ;;
    --pid) PID=$2; shift ;;
    --take) TAKE=1 ;;
    --core) CORE=$2; shift ;;
    --beside-only) ONLY_BESIDE=$2; BUNDLE=0; shift ;;
    --out) OUT=$2; shift ;;
    --stop-limit) STOP=$2; shift ;;
    --writer) WRITER=$2; shift ;;
    --binary) BIN=$2; shift ;;
    --no-bundle) BUNDLE=0 ;;
    --no-libs) LIBS=0 ;;
    --raw) RAW=1 ;;
    --yes|-y) YES=1 ;;
    -h|--help) sed -n '2,29p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) die "unknown option $1" ;;
  esac
  shift
done
[ "$TAKE" = 1 ] || [ -n "$CORE" ] || [ -n "$ONLY_BESIDE" ] || die "say --take, --core FILE or --beside-only NAME"
case "$ONLY_BESIDE" in */*) die "--beside-only takes a name, not a path" ;; esac
umask 077
[ "$(id -u)" = 0 ] || die "run as root (ptrace and the server's files need it)"

# ---- the server ----
oldest() { pgrep -o -x "$1" 2>/dev/null; }
if [ -z "$ENGINE" ]; then
  for e in mysqld:mysql mariadbd:mysql postgres:postgres postmaster:postgres mongod:mongodb valkey-server:valkey redis-server:valkey; do
    if oldest "${e%%:*}" >/dev/null; then ENGINE=${e#*:}; break; fi
  done
fi
case "$ENGINE" in
  mysql|galera) P=$(oldest mysqld || oldest mariadbd) ;;
  postgres) P=$(oldest postgres || oldest postmaster) ;;
  mongodb) P=$(oldest mongod) ;;
  valkey) P=$(oldest valkey-server || oldest redis-server) ;;
  "") P="" ;;
  *) die "engine is mysql, galera, postgres, mongodb or valkey" ;;
esac
[ -n "$PID" ] || PID=${P:-}
if [ "$TAKE" = 1 ]; then
  [ -n "$PID" ] && [ -d "/proc/$PID" ] || die "no running ${ENGINE:-database} server process found (give --pid)"
fi
ALIVE=0; [ -n "$PID" ] && [ -d "/proc/$PID" ] && ALIVE=1
if [ -z "$BIN" ] && [ "$ALIVE" = 1 ]; then BIN=$(readlink -f "/proc/$PID/exe"); fi
if [ -z "$BIN" ]; then
  case "$ENGINE" in
    mysql|galera) BIN=$(command -v mysqld || command -v mariadbd) ;;
    postgres) BIN=$(ls /usr/pgsql-*/bin/postgres /usr/lib/postgresql/*/bin/postgres 2>/dev/null | tail -1) ;;
    mongodb) BIN=$(command -v mongod) ;;
    valkey) BIN=$(command -v valkey-server || command -v redis-server) ;;
  esac
fi
if [ ! -d "$OUT" ]; then mkdir -p "$OUT" || die "cannot write $OUT"; fi
HOST=$(hostname -s 2>/dev/null || hostname)
NOW=$(date -u +%Y%m%dT%H%M%SZ)

# where the engine keeps things
DATADIR="" ERRLOG="" OPTFILES=""
case "$ENGINE" in
  mysql|galera)
    DATADIR=$(my_print_defaults mysqld 2>/dev/null | sed -n 's/^--datadir=//p' | tail -1); DATADIR=${DATADIR:-/var/lib/mysql}
    ERRLOG=$(my_print_defaults mysqld 2>/dev/null | sed -n 's/^--log[-_]error=//p' | tail -1)
    case "$ERRLOG" in ""|stderr) ERRLOG=$(ls /var/log/mysqld.log /var/log/mysql/error.log /var/log/mysql/mysqld.log 2>/dev/null | head -1) ;; /*) ;; *) ERRLOG="$DATADIR/$ERRLOG" ;; esac
    OPTFILES=$(ls /etc/my.cnf /etc/my.cnf.d/*.cnf /etc/mysql/my.cnf /etc/mysql/*.cnf /etc/mysql/conf.d/*.cnf /etc/mysql/mysql.conf.d/*.cnf /etc/percona-*/*.cnf "$DATADIR/mysqld-auto.cnf" 2>/dev/null) ;;
  postgres)
    [ "$ALIVE" = 1 ] && DATADIR=$(tr '\0' ' ' < "/proc/$PID/cmdline" | sed -n 's/.* -D *\([^ ]*\).*/\1/p')
    [ -n "$DATADIR" ] || DATADIR=$(ls -d /var/lib/pgsql/*/data /var/lib/postgresql/*/main 2>/dev/null | head -1)
    ERRLOG=$(ls -t "$DATADIR"/log/* "$DATADIR"/pg_log/* /var/log/postgresql/*.log 2>/dev/null | head -1)
    OPTFILES=$(ls "$DATADIR"/postgresql.conf "$DATADIR"/postgresql.auto.conf "$DATADIR"/pg_hba.conf /etc/postgresql/*/main/*.conf 2>/dev/null) ;;
  mongodb)
    CONF=/etc/mongod.conf
    DATADIR=$(sed -n 's/^ *dbPath: *//p' "$CONF" 2>/dev/null | tr -d '"'"'" | head -1); DATADIR=${DATADIR:-/var/lib/mongo}
    ERRLOG=$(sed -n '/^systemLog:/,/^[^ ]/s/^ *path: *//p' "$CONF" 2>/dev/null | tr -d '"'"'" | head -1); ERRLOG=${ERRLOG:-/var/log/mongo/mongod.log}
    OPTFILES=$(ls "$CONF" 2>/dev/null) ;;
  valkey)
    OPTFILES=$(ls /etc/valkey/*.conf /etc/redis/*.conf /etc/redis*.conf 2>/dev/null)
    ERRLOG=$(awk '$1=="logfile"{gsub(/"/,"",$2); print $2; exit}' $OPTFILES 2>/dev/null)
    [ "$ALIVE" = 1 ] && DATADIR=$(readlink -f "/proc/$PID/cwd") ;;
esac

# ---- the core ----
WJSON="{}"
if [ -n "$ONLY_BESIDE" ]; then
  CORE="$OUT/$ONLY_BESIDE"
elif [ "$TAKE" = 1 ]; then
  [ -n "$WRITER" ] || WRITER="$HERE/dbcanvas-corewriter.py"
  if [ "$YES" != 1 ] && [ -t 0 ]; then
    if command -v python3 >/dev/null && [ -f "$WRITER" ]; then
      EST=$(python3 "$WRITER" "$PID" --estimate | sed -n 's/.*"estimate_bytes": \([0-9]*\).*/\1/p')
      echo "the core of pid $PID will be about $(( ${EST:-0} / 1048576 )) MiB; the server is stopped while it is written (about 1 s per GiB)"
    fi
    printf 'take a live core of pid %s now? [y/N] ' "$PID"; read -r a; case "$a" in y|Y|yes) ;; *) die "not taken" ;; esac
  fi
  if command -v python3 >/dev/null && [ -f "$WRITER" ]; then
    WJSON=$(python3 "$WRITER" "$PID" "$OUT" --stop-limit "$STOP" | tail -1)
    CORE=$(printf '%s' "$WJSON" | sed -n 's/.*"core": "\([^"]*\)".*/\1/p')
    case "$WJSON" in *'"ok": true'*) ;; *) die "the core writer failed: $WJSON" ;; esac
  elif command -v gcore >/dev/null; then
    # second choice: gdb's gcore, bounded, and the process let go whatever happens
    echo "python3 is not installed: using gdb's gcore (it waits for every thread to stop)" >&2
    trap 'kill -CONT "$PID" 2>/dev/null' EXIT
    timeout -s KILL 300 gcore -o "$OUT/core.gcore" "$PID" >/dev/null 2>&1
    kill -CONT "$PID" 2>/dev/null
    CORE="$OUT/core.gcore.$PID"
    [ -s "$CORE" ] || die "gcore wrote no core (ptrace not allowed, or an arm64 CPU gdb cannot read)"
    WJSON='{"ok": true, "writer": "gcore", "core": "'"$CORE"'"}'
  else
    die "neither python3 (for the core writer) nor gdb (gcore) is installed"
  fi
else
  [ -f "$CORE" ] || die "$CORE is not a file"
  case "$CORE" in
    *.zst) zstd -dc "$CORE" > "$OUT/$(basename "${CORE%.zst}")" && CORE="$OUT/$(basename "${CORE%.zst}")" ;;
    *.lz4) lz4 -dc "$CORE" > "$OUT/$(basename "${CORE%.lz4}")" && CORE="$OUT/$(basename "${CORE%.lz4}")" ;;
    *.xz) xz -dc "$CORE" > "$OUT/$(basename "${CORE%.xz}")" && CORE="$OUT/$(basename "${CORE%.xz}")" ;;
  esac
fi
B="$CORE.beside"
mkdir -p "$B" || die "cannot write $B"
printf '%s\n' "$WJSON" > "$B/writer.json"

# ---- beside the core ----
# mask KEY = VALUE, KEY: VALUE and KEY VALUE lines whose key names a secret; keep the length
mask() {
  if [ "$RAW" = 1 ]; then cat; return; fi
  awk '{
    line=$0
    if (match(tolower(line), /^[ \t]*([#;][ \t]*)?[-a-z0-9_.]*(pass|pwd|secret|token|auth|credential|conninfo|keyring|vault|ldap_bind|primaryauth|masterauth|requirepass)[-a-z0-9_.]*[ \t]*(=|:|[ \t])[ \t]*/)) {
      k=substr(line, 1, RLENGTH); v=substr(line, RLENGTH+1)
      if (v != "") { print k "****(masked, " length(v) " chars)"; next }
    }
    print line
  }'
}
{
  echo "host=$HOST"; echo "collected=$NOW"; echo "engine=$ENGINE"; echo "pid=$PID"; echo "binary=$BIN"
  echo "core_pattern=$(cat /proc/sys/kernel/core_pattern 2>/dev/null)"
  echo "kernel=$(uname -r)"; echo "arch=$(uname -m)"
  [ -f /etc/os-release ] && (. /etc/os-release; echo "os=${ID:-} ${VERSION_ID:-}")
  # the package that installed the binary, and its exact version-release (what Upload builds the
  # analysis client as)
  if [ -n "$BIN" ] && command -v rpm >/dev/null 2>&1 && rpm -qf "$BIN" >/dev/null 2>&1; then
    echo "pkg=$(rpm -qf --qf '%{NAME}\n' "$BIN" | head -1)"; echo "pkgver=$(rpm -qf --qf '%{VERSION}-%{RELEASE}\n' "$BIN" | head -1)"
  elif [ -n "$BIN" ] && command -v dpkg >/dev/null 2>&1; then
    P=$(dpkg -S "$BIN" 2>/dev/null | head -1 | cut -d: -f1); [ -n "$P" ] || P=$(dpkg -S "${BIN#/usr}" 2>/dev/null | head -1 | cut -d: -f1)
    [ -n "$P" ] && echo "pkg=$P" && echo "pkgver=$(dpkg-query -W -f '${Version}' "$P" 2>/dev/null)"
  fi
  echo "masked=$([ "$RAW" = 1 ] && echo no || echo yes)"
} > "$B/host.txt"
# names as the readers look for them (core_readers/_lib/beside.py): proc/fd.txt, proc/task-syscall.txt
if [ "$ALIVE" = 1 ]; then
  mkdir -p "$B/proc"
  for f in status limits maps coredump_filter; do cat "/proc/$PID/$f" > "$B/proc/$f.txt" 2>/dev/null; done
  tr '\0' ' ' < "/proc/$PID/cmdline" > "$B/proc/cmdline.txt" 2>/dev/null
  ls -l "/proc/$PID/fd" > "$B/proc/fd.txt" 2>/dev/null
  for t in /proc/$PID/task/*; do printf '%s %s\n' "${t##*/}" "$(cat "$t/syscall" 2>/dev/null)"; done > "$B/proc/task-syscall.txt" 2>/dev/null
  for t in /proc/$PID/task/*; do printf '%s %s %s\n' "${t##*/}" "$(cut -d' ' -f3 "$t/stat" 2>/dev/null)" "$(cat "$t/comm" 2>/dev/null)"; done > "$B/proc/threads.txt" 2>/dev/null
fi
cat /proc/sys/kernel/core_pattern > "$B/core_pattern.txt" 2>/dev/null
if [ -n "$ERRLOG" ] && [ -f "$ERRLOG" ]; then tail -n 3000 "$ERRLOG" > "$B/error.log"; fi
mkdir -p "$B/options"
for f in $OPTFILES; do [ -f "$f" ] && mask < "$f" > "$B/options/$(echo "${f#/}" | tr / _)"; done
for f in grastate.dat gvwstate.dat auto.cnf; do [ -n "$DATADIR" ] && [ -f "$DATADIR/$f" ] && cp "$DATADIR/$f" "$B/$f"; done
dmesg -T 2>/dev/null | tail -n 300 > "$B/dmesg.txt" || true
[ -s "$B/dmesg.txt" ] || rm -f "$B/dmesg.txt"
if command -v journalctl >/dev/null 2>&1; then
  journalctl -q --no-pager --since "-2h" -n 2000 2>/dev/null | grep -iE 'oom|killed process|dumped core|coredump|segfault|mysqld|postgres|mongod|valkey' > "$B/journal.txt" || true
  [ -s "$B/journal.txt" ] || rm -f "$B/journal.txt"
fi
if command -v coredumpctl >/dev/null 2>&1; then coredumpctl --no-pager list 2>&1 | tail -20 > "$B/coredumpctl.txt" || true; fi
command -v rpm >/dev/null 2>&1 && [ -n "$BIN" ] && rpm -qf "$BIN" > "$B/package.txt" 2>/dev/null
command -v dpkg >/dev/null 2>&1 && [ -n "$BIN" ] && [ ! -s "$B/package.txt" ] && dpkg -S "$BIN" > "$B/package.txt" 2>/dev/null
[ -s "$B/package.txt" ] || rm -f "$B/package.txt"
# build ids: the analysis host needs debug packages for exactly these
buildid() { readelf -n "$1" 2>/dev/null | sed -n 's/.*Build ID: *//p' | head -1; }
LIBLIST=""
if [ -n "$BIN" ] && [ -f "$BIN" ]; then
  LIBLIST=$(ldd "$BIN" 2>/dev/null | awk '{for(i=1;i<=NF;i++) if ($i ~ /^\//) print $i}' | sort -u)
  # what the process loaded at run time (dlopen: MySQL's components and plugins) is mapped but
  # not in ldd's list: from the core's NT_FILE note, else from the maps of the running process
  MAPPED=""
  if [ -z "$ONLY_BESIDE" ] && [ -f "$CORE" ] && command -v python3 >/dev/null 2>&1; then
    MAPPED=$(python3 - "$CORE" 2>/dev/null <<'PY' | sort -u
import struct, sys
with open(sys.argv[1], "rb") as f:
    h = f.read(64)
    if h[:4] != b"\x7fELF" or h[4] != 2: sys.exit()
    phoff, = struct.unpack_from("<Q", h, 32); phnum, = struct.unpack_from("<H", h, 56)
    f.seek(phoff); notes = []
    for i in range(phnum):
        t, fl, off, va, pa, fs, ms, al = struct.unpack("<IIQQQQQQ", f.read(56))
        if t == 4: notes.append((off, fs))
    for off, size in notes:
        f.seek(off); d = f.read(size); p = 0
        while p + 12 <= len(d):
            nsz, dsz, typ = struct.unpack_from("<III", d, p); p += 12
            p += (nsz + 3) & ~3; desc = d[p:p + dsz]; p += (dsz + 3) & ~3
            if typ != 0x46494c45 or len(desc) < 16: continue
            n, = struct.unpack_from("<Q", desc, 0)
            for name in desc[16 + 24 * n:].split(b"\0"):
                if name.startswith(b"/") and b".so" in name: print(name.decode("utf-8", "replace"))
PY
)
  fi
  if [ -z "$MAPPED" ] && [ "$ALIVE" = 1 ] && [ -r "/proc/$PID/maps" ]; then
    MAPPED=$(awk '$6 ~ /^\// && $6 ~ /\.so/ {print $6}' "/proc/$PID/maps" | sort -u)
  fi
  for m in $MAPPED; do
    if [ -f "$m" ]; then LIBLIST=$(printf '%s\n%s\n' "$LIBLIST" "$m"); fi
  done
  LIBLIST=$(printf '%s\n' "$LIBLIST" | sed '/^$/d' | sort -u)
  if command -v readelf >/dev/null 2>&1; then
    for f in "$BIN" $LIBLIST; do printf '%s %s\n' "$(buildid "$f")" "$f"; done > "$B/build-ids.txt"
  fi
  ldd "$BIN" > "$B/ldd.txt" 2>&1
fi
# a truncated core (systemd-coredump keeps 1-2 GiB by default) resolves nothing: say so
if [ -z "$ONLY_BESIDE" ] && command -v python3 >/dev/null 2>&1; then
  python3 - "$CORE" > "$B/core-check.txt" 2>&1 <<'PY'
import struct, sys, os
p = sys.argv[1]; size = os.path.getsize(p)
with open(p, "rb") as f:
    h = f.read(64)
    if h[:4] != b"\x7fELF": print("not an ELF core"); sys.exit()
    phoff, = struct.unpack_from("<Q", h, 32); phnum, = struct.unpack_from("<H", h, 56)
    if phnum == 0xffff:
        shoff, = struct.unpack_from("<Q", h, 40); f.seek(shoff + 44); phnum, = struct.unpack("<I", f.read(4))
    f.seek(phoff); end = 0
    for i in range(phnum):
        t, fl, off, va, pa, fs, ms, al = struct.unpack("<IIQQQQQQ", f.read(56)); end = max(end, off + fs)
print("complete" if size >= end else "TRUNCATED: %d bytes, the headers need %d" % (size, end))
PY
fi

# ---- bundle ----
BUNDLE_FILE=""
if [ "$BUNDLE" = 1 ]; then
  S="$OUT/.stage-$NOW"; mkdir -p "$S"
  {
    echo "DBCanvas core bundle: $HOST, $NOW"
    echo "core: $(basename "$CORE")    engine: $ENGINE    binary: $BIN"
    echo "The core holds whatever the server had in memory (statement text, passwords, keys)."
    echo "Option files in beside/options are masked$([ "$RAW" = 1 ] && echo ' NOT (--raw was given)'). Treat this bundle like the server's data."
  } > "$S/MANIFEST"
  ln -s "$CORE" "$S/$(basename "$CORE")"
  ln -s "$B" "$S/beside"
  if [ "$LIBS" = 1 ] && [ -n "$BIN" ]; then
    mkdir -p "$S/sysroot"
    for f in "$BIN" $LIBLIST; do
      [ -f "$f" ] || continue
      d="$S/sysroot$(dirname "$f")"; mkdir -p "$d"; cp -L "$f" "$d/" 2>/dev/null
      r=$(readlink -f "$f"); [ "$r" != "$f" ] && { mkdir -p "$S/sysroot$(dirname "$r")"; cp -L "$f" "$S/sysroot$r" 2>/dev/null; }
    done
  fi
  if command -v zstd >/dev/null 2>&1; then
    BUNDLE_FILE="$OUT/core-bundle-$HOST-$NOW.tar.zst"
    tar -C "$S" -cShf - . | zstd -q -T0 -3 -o "$BUNDLE_FILE"
  else
    BUNDLE_FILE="$OUT/core-bundle-$HOST-$NOW.tar.gz"
    echo "zstd is not installed: the bundle is gzip" >&2
    tar -C "$S" -cSzhf "$BUNDLE_FILE" .
  fi
  rm -rf "$S"
  chmod 600 "$BUNDLE_FILE"
fi
printf '{"ok":true,"core":"%s","beside":"%s","bundle":"%s","engine":"%s","pid":"%s","writer":%s}\n' \
  "$CORE" "$B" "$BUNDLE_FILE" "$ENGINE" "$PID" "$WJSON"
