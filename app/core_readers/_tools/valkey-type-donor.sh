#!/bin/bash
# valkey-type-donor.sh — build a "type donor" for the DBCanvas Valkey readers.
#
# Percona's valkey debuginfo package has DWARF only for the bundled deps (jemalloc, lua, libvalkey), not
# for Valkey's own src/ (the package builds with DEBUG=""): gdb says "'server' has unknown type". This
# builds an unstripped valkey-server from the SAME source package, with the same build options, so the
# readers can borrow its struct layouts:
#     DBC_TYPE_DONOR=<printed path> gdb -q -batch -x READER.py /usr/bin/valkey-server CORE
# The readers take every address from the packaged binary first and load the donor at an offset
# (add-symbol-file DONOR -o 0x100000000000): only types are borrowed.
#
# Usage: valkey-type-donor.sh [-v VERSION] [-o OUTDIR] [-j JOBS]
#   -v VERSION  version-release of the binary that crashed, e.g. 9.1.5-1.el9 or 9.1.5-1 (default: $VERSION,
#               else the installed percona-valkey's version-release)
#   -o OUTDIR   work and output directory (default $OUT, else /var/tmp/valkey-donor); the donor is
#               OUTDIR/<version-release>.<arch>/valkey-server, reused when present
#   -j JOBS     make jobs (default: nproc)
# Prints the donor's path on the last line. Run as root on an EL node with the percona-valkey repos
# (needs gcc, make, openssl-devel, systemd-devel, cpio; about 4 minutes on 9 vCPU, about 250 MB of disk).
# Cache it per (version, architecture): a donor is sound only for the same source version, the same
# architecture and the same build options (it is NOT sound across versions, or with -DLOG_REQ_RES).
# Exit status: 0 built or reused, 1 bad arguments, 2 source package not found, 3 build failed.
#
# Verified on Oracle Linux 9 aarch64 for percona-valkey 9.1.5-1.el9 (3 min 39 s): 30+ values read through
# the donor's types matched the live server.
set -euo pipefail

OUT="${OUT:-/var/tmp/valkey-donor}"
VER="${VERSION:-}"
JOBS="$(nproc 2>/dev/null || echo 2)"
while getopts "v:o:j:h" opt; do
  case "$opt" in
    v) VER="$OPTARG" ;;
    o) OUT="$OPTARG" ;;
    j) JOBS="$OPTARG" ;;
    h) sed -n '2,26p' "$0"; exit 0 ;;
    *) sed -n '12,18p' "$0" >&2; exit 1 ;;
  esac
done

ARCH="$(uname -m)"
if [ -z "$VER" ]; then
  VER="$(rpm -q --qf '%{VERSION}-%{RELEASE}' percona-valkey 2>/dev/null || true)"
  if [ -z "$VER" ] || [[ "$VER" == *"not installed"* ]]; then
    echo "percona-valkey is not installed: give the version with -v" >&2; exit 1
  fi
fi
DEST="$OUT/$VER.$ARCH"
if [ -x "$DEST/valkey-server" ]; then
  echo "donor already built"
  echo "$DEST/valkey-server"
  exit 0
fi

dnf -y -q install gcc gcc-c++ make openssl-devel systemd-devel cpio >/dev/null
mkdir -p "$DEST/src" && cd "$DEST/src"
# The source rpm's release is not the binary's: Percona builds one "generic" SRPM per version
# (percona-valkey-9.1.5-1.generic.src for percona-valkey-9.1.5-1.el9.aarch64). Try the exact name,
# then the release with its dist tag replaced by "generic", then any source rpm of the same
# version-release prefix.
BASE="$VER"
case "$BASE" in *.el[0-9]*|*.amzn[0-9]*|*.fc[0-9]*|*.generic) BASE="${BASE%.*}" ;; esac
UPV="${BASE%%-*}"
findsrc() {
  local repos name u
  for repos in 'valkey-*-release-sources' '*-sources'; do
    for name in "percona-valkey-$VER.src" "percona-valkey-$BASE.generic.src" "percona-valkey-$BASE.src"; do
      u="$(dnf -q repoquery --enablerepo="$repos" --location "$name" 2>/dev/null | tail -1 || true)"
      [ -n "$u" ] && { echo "$u"; return 0; }
    done
    u="$(dnf -q repoquery --enablerepo="$repos" --arch src --location "percona-valkey-$UPV" 2>/dev/null | grep -F "percona-valkey-$BASE." | tail -1 || true)"
    [ -n "$u" ] && { echo "$u"; return 0; }
  done
  return 1
}
URL="$(findsrc || true)"
if [ -z "$URL" ]; then
  echo "source package percona-valkey-$VER.src (or percona-valkey-$BASE.generic.src) not found in the enabled or *-sources repositories" >&2; exit 2
fi
curl -sSfL -o pv.src.rpm "$URL"
rpm2cpio pv.src.rpm | cpio -idm --quiet
TARBALL="$(ls valkey-*.tar.gz 2>/dev/null | head -1)"
if [ -z "$TARBALL" ]; then echo "no valkey-*.tar.gz in the source package" >&2; exit 2; fi
mkdir -p tree && tar xf "$TARBALL" -C tree --strip-components=1
cd tree
# the package's own options (TLS, systemd, system jemalloc where the spec uses it) keep struct layouts equal;
# no DEBUG="" so the build keeps -g, and no strip
if ! make -j"$JOBS" BUILD_TLS=yes USE_SYSTEMD=yes >"$DEST/build.log" 2>&1; then
  echo "build failed: see $DEST/build.log" >&2; exit 3
fi
cp src/valkey-server "$DEST/valkey-server"
echo "$VER $ARCH $(date -u +%FT%TZ)" > "$DEST/BUILT"
echo "$DEST/valkey-server"
