package main

// coreprep_scripts.go — the shell the preparation runs on the analysis client, one Exec per
// step or package so the page's "n of m" moves as each one finishes.
//
// Every script answers on stdout with lines starting "@@" that the Go side parses; anything else
// is log. A script never decides that a package is installed from dnf's exit status alone: it
// asks rpm (dpkg on Debian) afterwards, at the exact version-release.

// corePrepBaseRHEL installs the tools and percona-release, enables the series, and pins the
// server packages (so /usr/sbin/mysqld & co. are the build of the core). It then prints the
// server's exact version-release, which every debug package is pinned to.
//
// Environment: TOOLS, REPO, PKGS, OPT, VER (catalog minor or ""), MAIN (the package whose
// version-release is reported), MODULES (EL8 AppStream modules to disable: mysql, postgresql).
const corePrepBaseRHEL = pinInstallRHEL + `set -u
dnf -y -q install $TOOLS >/dev/null 2>&1 || echo "@@WARN some tools did not install: $TOOLS"
if ! rpm -q percona-release >/dev/null 2>&1; then
  dnf -y -q install https://repo.percona.com/yum/percona-release-latest.noarch.rpm >/dev/null 2>&1 \
    || echo "@@WARN percona-release did not install"
fi
for m in ${MODULES:-mysql}; do dnf -y -q module disable "$m" >/dev/null 2>&1 || true; done
[ -n "$REPO" ] && { percona-release enable "$REPO" release >/dev/null 2>&1 || percona-release setup -y "$REPO" >/dev/null 2>&1 || true; }
if ! rpm -q "$MAIN" >/dev/null 2>&1; then
  out=$(pin_install $PKGS $(pin_present $OPT) 2>&1) || echo "@@WARN the server packages did not install: $(printf '%s' "$out" | tail -2 | tr '\n' ' ')"
fi
vr=$(rpm -q --qf '%{VERSION}-%{RELEASE}' "$MAIN" 2>/dev/null) && echo "@@SERVER $MAIN $vr"
exit 0
`

const corePrepBaseDebian = pinInstallDebian + `set -u
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq >/dev/null 2>&1
apt-get install -y -qq $TOOLS >/dev/null 2>&1 || echo "@@WARN some tools did not install: $TOOLS"
if ! command -v percona-release >/dev/null 2>&1; then
  apt-get install -y -qq curl gnupg lsb-release >/dev/null 2>&1
  curl -fsSL --retry 3 -o /tmp/percona-release.deb "https://repo.percona.com/apt/percona-release_latest.$(lsb_release -sc)_all.deb" \
    && apt-get install -y -qq /tmp/percona-release.deb >/dev/null 2>&1 || echo "@@WARN percona-release did not install"
  rm -f /tmp/percona-release.deb
fi
if command -v percona-release >/dev/null 2>&1 && [ -n "$REPO" ]; then
  percona-release enable "$REPO" release >/dev/null 2>&1 || percona-release setup -y "$REPO" >/dev/null 2>&1 || true
  apt-get update -qq >/dev/null 2>&1
fi
if ! dpkg -s "$MAIN" >/dev/null 2>&1; then
  out=$(pin_install $PKGS $(pin_present $OPT) 2>&1) || echo "@@WARN the server packages did not install: $(printf '%s' "$out" | tail -2 | tr '\n' ' ')"
fi
vr=$(dpkg-query -W -f '${Version}' "$MAIN" 2>/dev/null) && [ -n "$vr" ] && echo "@@SERVER $MAIN $vr"
exit 0
`

// corePkgRHEL installs one debug package at the server's version-release, in up to three tries:
//
//  1. dnf from the repositories already configured;
//  2. when dnf failed or said "No match for argument" (the MySQL lab's silent failure): enable
//     the series with percona-release and ask again;
//  3. when that still did not put it there: download the exact rpm from $URL and install it.
//
// Then rpm -q decides. Prints "@@PKG ok <how> <nevra>", "@@PKG absent" (optional and not
// published at this version), or "@@PKG failed <reason>".
//
// Environment: PKG, VR ("" = any version), REPO, URL ("" = no fallback), OPTIONAL (yes|no).
const corePkgRHEL = `set -u
have() {
  if [ -n "$VR" ]; then
    rpm -q --qf '%{NAME}-%{VERSION}-%{RELEASE}.%{ARCH}\n' "$PKG" 2>/dev/null | grep -F -- "-$VR." | head -1
  else
    rpm -q --qf '%{NAME}-%{VERSION}-%{RELEASE}.%{ARCH}\n' "$PKG" 2>/dev/null | grep -v 'not installed' | head -1
  fi
}
n=$(have); [ -n "$n" ] && { echo "@@PKG ok already $n"; exit 0; }
spec="$PKG"; [ -n "$VR" ] && spec="$PKG-$VR"
out=$(dnf -y install "$spec" 2>&1); rc=$?
how=repo
if [ $rc -ne 0 ] || printf '%s' "$out" | grep -q 'No match for argument'; then
  if [ -n "$REPO" ]; then
    percona-release enable "$REPO" release >/dev/null 2>&1 || percona-release setup -y "$REPO" >/dev/null 2>&1 || true
    out=$(dnf -y install "$spec" 2>&1); rc=$?
    how=repo-enabled
  fi
fi
n=$(have); [ -n "$n" ] && { echo "@@PKG ok $how $n"; exit 0; }
if [ -n "$URL" ]; then
  tmp=$(mktemp -d)
  f="$tmp/$(basename "$URL")"
  if curl -fsSL --retry 3 --connect-timeout 20 -o "$f" "$URL" 2>"$tmp/err"; then
    out=$(dnf -y install "$f" 2>&1)
    # A debug package has nothing to run: when dnf will not take it, rpm can.
    [ -n "$(have)" ] || out=$(rpm -ivh --nodeps "$f" 2>&1)
  else
    out="download of $URL failed: $(tail -1 "$tmp/err")"
  fi
  rm -rf "$tmp"
  n=$(have); [ -n "$n" ] && { echo "@@PKG ok url $n"; exit 0; }
fi
if [ "$OPTIONAL" = yes ] && printf '%s' "$out" | grep -q -e 'No match for argument' -e 'download of'; then
  echo "@@PKG absent"; exit 0
fi
echo "@@PKG failed $(printf '%s' "$out" | grep -v '^$' | tail -2 | tr '\n' ' ' | cut -c1-300)"
exit 0
`

const corePkgDebian = `set -u
export DEBIAN_FRONTEND=noninteractive
have() {
  v=$(dpkg-query -W -f '${Status} ${Version}' "$PKG" 2>/dev/null) || return 0
  case "$v" in "install ok installed "*) ;; *) return 0 ;; esac
  v=${v#install ok installed }
  if [ -z "$VR" ] || [ "$v" = "$VR" ]; then echo "$PKG=$v"; fi
}
n=$(have); [ -n "$n" ] && { echo "@@PKG ok already $n"; exit 0; }
spec="$PKG"; [ -n "$VR" ] && spec="$PKG=$VR"
out=$(apt-get install -y -qq "$spec" 2>&1)
n=$(have); [ -n "$n" ] && { echo "@@PKG ok repo $n"; exit 0; }
if [ "$OPTIONAL" = yes ] && printf '%s' "$out" | grep -q -e 'Unable to locate' -e 'not found'; then
  echo "@@PKG absent"; exit 0
fi
echo "@@PKG failed $(printf '%s' "$out" | grep -v '^$' | tail -2 | tr '\n' ' ' | cut -c1-300)"
exit 0
`

// coreMongoThinScript builds MongoDB's thin debug file once per mongod build id (lab 17.7,
// D12): the debug rpm is downloaded (dnf download, or $URL), only mongod's debug file is
// unpacked, the thin copy is written by the readers' tool, and the 9.9 GB file is deleted. The
// full file is never given to gdb.
//
// Environment: BIN (mongod), CACHE (the per-build-id cache root), PKG, VR, REPO, URL, TOOL (the
// path the tool script was copied to). Prints "@@THIN <dir>" or "@@FAIL <reason>".
const coreMongoThinScript = `set -u
BID=$(readelf -n "$BIN" 2>/dev/null | awk '/Build ID:/ { print $3; exit }')
[ -n "$BID" ] || { echo "@@FAIL $BIN has no build id"; exit 0; }
OUT="$CACHE/$BID"
F="$OUT/.build-id/$(echo "$BID" | cut -c1-2)/$(echo "$BID" | cut -c3-).debug"
[ -s "$F" ] && { echo "@@THIN $OUT cached"; exit 0; }
[ -n "${CHECK_ONLY:-}" ] && { echo "@@NONE no reduced debug file for $BID yet"; exit 0; }
command -v python3 >/dev/null 2>&1 || dnf -y -q install python3 >/dev/null 2>&1
command -v rpm2archive >/dev/null 2>&1 || command -v rpm2cpio >/dev/null 2>&1 && command -v cpio >/dev/null 2>&1 || dnf -y -q install cpio rpm tar gzip >/dev/null 2>&1
# a new client has no cache directory yet (re-test: "no room under …mongodb-thin" with 417 GB free)
mkdir -p "$CACHE" || { echo "@@FAIL cannot create $CACHE"; exit 0; }
# at the peak the 3 GB rpm and the 10 GB debug file it holds are both on disk
NEED_KB=${NEED_KB:-14000000}
FREE_KB=$(df -Pk "$CACHE" 2>/dev/null | awk 'NR==2 { print $4 }')
[ -z "$FREE_KB" ] || [ "$FREE_KB" -ge "$NEED_KB" ] || { echo "@@FAIL $((FREE_KB / 1048576)) GB free under $CACHE, $((NEED_KB / 1048576)) GB needed: the debug rpm and the 10 GB file it holds are on disk at once"; exit 0; }
W=$(mktemp -d "$CACHE/.work.XXXXXX") || { echo "@@FAIL cannot create a work directory under $CACHE"; exit 0; }
trap 'rm -rf "$W"' EXIT
cd "$W" || exit 1
spec="$PKG"; [ -n "$VR" ] && spec="$PKG-$VR"
dnf -q download "$spec" >/dev/null 2>&1 || {
  [ -n "$REPO" ] && percona-release enable "$REPO" release >/dev/null 2>&1
  dnf -q download "$spec" >/dev/null 2>&1
} || { [ -n "$URL" ] && curl -fsSL --retry 3 -O "$URL"; } || { echo "@@FAIL $spec could not be downloaded"; exit 0; }
R=$(ls "$W"/*.rpm 2>/dev/null | head -1)
[ -n "$R" ] || { echo "@@FAIL $spec could not be downloaded"; exit 0; }
# mongod's debug file is ~10 GB: cpio cannot hold a file over 4 GB ("use rpm2archive instead")
if command -v rpm2archive >/dev/null 2>&1; then
  rpm2archive - < "$R" 2>"$W/x.err" | tar xzf - --wildcards './usr/lib/debug/usr/bin/mongod*.debug' 2>>"$W/x.err"
else
  rpm2cpio "$R" 2>"$W/x.err" | cpio -idm --quiet './usr/lib/debug/usr/bin/mongod*.debug' 2>>"$W/x.err"
fi
rm -f "$R"
D=$(ls "$W"/usr/lib/debug/usr/bin/mongod*.debug 2>/dev/null | head -1)
[ -n "$D" ] || { E=$(grep -v '^$' "$W/x.err" 2>/dev/null | tail -2 | tr '\n' ' '); echo "@@FAIL mongod's debug file was not unpacked from $(basename "$R")${E:+: $E}"; exit 0; }
mkdir -p "$OUT"
python3 -I "$TOOL" build "$D" "$OUT" >"$W/log" 2>&1 || { echo "@@FAIL $(tail -1 "$W/log")"; exit 0; }
[ -s "$F" ] || F=$(find "$OUT" -name '*.debug' -size +0 | head -1)
[ -n "$F" ] && [ -s "$F" ] || { echo "@@FAIL the thin file was not written"; exit 0; }
echo "@@THIN $OUT built"
`

// coreValkeyDonorScript builds (or finds) the Valkey type donor for one version and arch (lab
// 17.3): an unstripped valkey-server of the same source rpm, whose types the readers borrow
// (VALKEY_TYPES). It runs the readers' tool with -v VERSION -o CACHE/build; the tool prints the
// donor's path on its last line (OUTDIR/<version>.<arch>/valkey-server), which is copied to
// CACHE/valkey-server. The tool finds the "generic" source rpm (percona-valkey-9.1.5-1.generic.src
// for 9.1.5-1.el9).
//
// Environment: CACHE (…/valkey-donor/<version>-<arch>), TOOL, VERSION. Prints "@@DONOR <path>"
// or "@@FAIL <reason>".
const coreValkeyDonorScript = `set -u
mkdir -p "$CACHE" || { echo "@@FAIL cannot create $CACHE"; exit 0; }
[ -x "$CACHE/valkey-server" ] && { echo "@@DONOR $CACHE/valkey-server cached"; exit 0; }
cd "$CACHE" || exit 1
V=""; [ -n "${VERSION:-}" ] && V="-v $VERSION"
OUT="$CACHE" VERSION="${VERSION:-}" bash "$TOOL" $V -o "$CACHE/build" >"$CACHE/build.log" 2>&1 || { echo "@@FAIL $(tail -1 "$CACHE/build.log")"; exit 0; }
P="$(tail -1 "$CACHE/build.log")"
for c in "$P" "$CACHE"/build/*/valkey-server "$CACHE/valkey-server" "$CACHE/src/valkey-server" "$CACHE/tree/src/valkey-server"; do
  if [ -n "$c" ] && [ -f "$c" ] && [ -x "$c" ]; then
    [ "$c" = "$CACHE/valkey-server" ] || cp -f "$c" "$CACHE/valkey-server"
    echo "@@DONOR $CACHE/valkey-server built"; exit 0
  fi
done
echo "@@FAIL the donor build left no valkey-server"
`
