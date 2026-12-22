#!/usr/bin/env bash
# read-core.sh — run every DBCanvas reader of an engine against a core, one gdb at a time, and
# write report/<reader>.json (the reader's envelope), report/<reader>.txt (readable) and
# report/report.txt (all of them), on any machine with gdb: no DBCanvas needed.
#
# Usage:
#   read-core.sh --engine mysql|galera|postgres|mongodb|valkey [options] BINARY CORE
# Options:
#   --readers DIR      the readers (default: readers/ beside this script): DIR/any/*.py and
#                      DIR/<engine>/*.py (galera also runs mysql's)
#   --only ID[,ID]     only these readers (ids as printed, e.g. mysql.mdl)
#   --out DIR          where report/ goes (default: ./report)
#   --debug-dir DIR    gdb's debug-file-directory (where the debuginfo packages put .debug files)
#   --sysroot DIR      the libraries as the crashed host had them (a bundle's sysroot/)
#   --beside DIR       the files collected beside the core (a bundle's beside/): DBC_BESIDE
#   --type-donor FILE  a binary with the types the packaged one lacks (Valkey): DBC_TYPE_DONOR
#   --mem-mib N        cap on each gdb's address space, ulimit -v (default 8192; 0 = none)
#   --timeout S        per reader (default 900)
#   --raw              show secrets the readers mask by default
# Exit status: 0 when every reader printed its line, 1 otherwise.
set -u
HERE=$(cd "$(dirname "$0")" && pwd)
ENGINE="" READERS="$HERE/readers" ONLY="" OUT="./report" DEBUGDIR="" SYSROOT="" BESIDE="" DONOR="" MEM=8192 TMO=900 RAW=0
die() { echo "read-core: $*" >&2; exit 2; }
while [ $# -gt 0 ]; do
  case "$1" in
    --engine) ENGINE=$2; shift ;;
    --readers) READERS=$2; shift ;;
    --only) ONLY=$2; shift ;;
    --out) OUT=$2; shift ;;
    --debug-dir) DEBUGDIR=$2; shift ;;
    --sysroot) SYSROOT=$2; shift ;;
    --beside) BESIDE=$2; shift ;;
    --type-donor) DONOR=$2; shift ;;
    --mem-mib) MEM=$2; shift ;;
    --timeout) TMO=$2; shift ;;
    --raw) RAW=1 ;;
    -h|--help) sed -n '2,23p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    -*) die "unknown option $1" ;;
    *) break ;;
  esac
  shift
done
[ $# -eq 2 ] || die "usage: read-core.sh --engine E [options] BINARY CORE"
BIN=$1 CORE=$2
[ -f "$BIN" ] || die "$BIN is not a file"
[ -f "$CORE" ] || die "$CORE is not a file"
command -v gdb >/dev/null 2>&1 || die "gdb is not installed"
case "$ENGINE" in
  mysql) DIRS="any mysql" ;;
  galera) DIRS="any mysql galera" ;;
  postgres|mongodb|valkey) DIRS="any $ENGINE" ;;
  any) DIRS="any" ;;
  *) die "--engine is mysql, galera, postgres, mongodb or valkey" ;;
esac
[ -d "$READERS" ] || die "no readers in $READERS (give --readers)"
mkdir -p "$OUT" || die "cannot write $OUT"
TMP=$(mktemp -d) || die "mktemp failed"
trap 'rm -rf "$TMP"' EXIT
# one gdb at a time on this machine: gdb on a big server binary takes gigabytes
LOCK=${TMPDIR:-/tmp}/dbcanvas-read-core.lock
if command -v flock >/dev/null 2>&1; then exec 9>"$LOCK" && flock 9; fi

GDBARGS=(-q -batch -nx -iex "set debuginfod enabled off" -ex "set auto-load off" -ex "set pagination off"
  -ex "set print object off" -ex "set confirm off")
[ -n "$DEBUGDIR" ] && GDBARGS+=(-iex "set debug-file-directory $DEBUGDIR")
if [ -n "$SYSROOT" ]; then
  GDBARGS+=(-iex "set sysroot $SYSROOT")
  SOLIB=$(find "$SYSROOT" -name '*.so*' -printf '%h\n' 2>/dev/null | sort -u | tr '\n' ':')
  [ -n "$SOLIB" ] && GDBARGS+=(-iex "set solib-search-path ${SOLIB%:}")
fi
# index cache: MongoDB's debug file has no index and gdb rebuilds it on every start without one
GDBARGS+=(-iex "set index-cache directory ${XDG_CACHE_HOME:-$HOME/.cache}/dbcanvas-gdb-index" -iex "set index-cache enabled on")
export DBC_BESIDE="$BESIDE" DBC_TYPE_DONOR="$DONOR"
FLAGS=()
[ -n "$BESIDE" ] && FLAGS+=(-ex "py import os as _o; DBC_BESIDE=_o.environ['DBC_BESIDE']")
[ -n "$DONOR" ] && FLAGS+=(-ex "py import os as _o; DBC_TYPE_DONOR=_o.environ['DBC_TYPE_DONOR']")
[ "$RAW" = 1 ] && FLAGS+=(-ex "py DBC_RAW=1")

# a readable rendering of an envelope (sections → tables), for report.txt
render() {
  python3 - "$1" <<'PY' 2>/dev/null || cat "$1"
import json, sys
e = json.load(open(sys.argv[1]))
print("== %s  (%s, %s ms)" % (e.get("reader"), "ok" if e.get("ok") else "FAILED", e.get("took_ms", "?")))
for s in e.get("sections", []):
    print("\n-- " + s.get("title", ""))
    k = s.get("kind")
    if k == "table":
        cols = s.get("columns", [])
        rows = [[str(r.get(c["key"], "")) for c in cols] for r in s.get("rows", [])]
        w = [max([len(c.get("label", c["key"]))] + [len(r[i]) for r in rows]) for i, c in enumerate(cols)]
        w = [min(x, 60) for x in w]
        print("  ".join(c.get("label", c["key"]).ljust(w[i]) for i, c in enumerate(cols)))
        for r in rows:
            print("  ".join(v[:60].ljust(w[i]) for i, v in enumerate(r)))
    elif k == "kv":
        for it in s.get("items", []):
            st = it.get("state", "")
            print("  %s: %s%s%s" % (it.get("label"), it.get("value"), "" if st in ("", "read") else "  [%s]" % st,
                                     "  (%s)" % it["why"] if it.get("why") else ""))
    else:
        print(s.get("text", ""))
for n in e.get("notes", []):
    print("note: " + n)
for n in e.get("errors", []):
    print("error: " + n)
print()
PY
}

FAIL=0 N=0
: > "$OUT/report.txt"
INDEX="$OUT/index.tsv"; printf 'reader\tstatus\ttook_s\tscript\n' > "$INDEX"
for d in $DIRS; do
  for s in "$READERS/$d"/*.py; do
    [ -f "$s" ] || continue
    base=$(basename "$s" .py)
    rid="$d.$base"
    if [ -n "$ONLY" ] && ! printf ',%s,' "$ONLY" | grep -q ",$rid,"; then continue; fi
    run="$s"
    if grep -q '^# *@@LIB' "$s"; then
      # a reader from the source tree: inline its helpers like the served script
      [ -f "$READERS/_lib/inline.py" ] || { echo "$rid: needs _lib helpers (use the kit's served scripts)" >&2; FAIL=1; continue; }
      run="$TMP/$base.py"
      python3 "$READERS/_lib/inline.py" "$s" -o "$run" || { FAIL=1; continue; }
    fi
    N=$((N + 1))
    t0=$(date +%s)
    (
      [ "$MEM" != 0 ] && ulimit -v $((MEM * 1024))
      timeout -k 10 "$TMO" gdb "${GDBARGS[@]}" "${FLAGS[@]}" -x "$run" "$BIN" "$CORE"
    ) > "$TMP/out" 2> "$TMP/err"
    rc=$?
    t1=$(date +%s)
    line=$(grep -m1 '^<<DBCANVAS ' "$TMP/out")
    if [ -n "$line" ]; then
      id=$(printf '%s' "$line" | sed -n 's/^<<DBCANVAS \([^>]*\)>>.*/\1/p'); id=${id:-$rid}
      printf '%s\n' "${line#*>> }" > "$OUT/$id.json"
      render "$OUT/$id.json" > "$OUT/$id.txt"
      status=ok
    else
      id=$rid
      { echo "== $rid: no result line (gdb exit $rc$([ $rc = 124 ] && echo ', timed out')$([ $rc = 137 ] && echo ', killed: memory cap?'))"
        tail -n 30 "$TMP/err"; tail -n 10 "$TMP/out"; } > "$OUT/$id.txt"
      status=failed; FAIL=1
    fi
    cat "$OUT/$id.txt" >> "$OUT/report.txt"
    printf '%s\t%s\t%s\t%s\n' "$id" "$status" "$((t1 - t0))" "$s" >> "$INDEX"
    echo "$id: $status ($((t1 - t0)) s)" >&2
  done
done
[ "$N" -gt 0 ] || die "no reader scripts for $ENGINE in $READERS"
echo "report: $OUT/report.txt ($N readers)" >&2
exit $FAIL
