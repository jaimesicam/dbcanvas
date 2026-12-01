#!/usr/bin/env bash
#
# Probe the systemd base images built by `make images` for the Percona Server
# versions installable on each (OS × platform), and record them in
# versions.yaml at the repo root — versions-arm64.yaml when DOCKER_PLATFORM is
# linux/arm64, so the two architectures' catalogs never overwrite each other.
#
# Two files, two jobs: `make images` writes images.yaml (what was built), this
# writes versions.yaml (what can be installed on it). This script reads the image
# matrix out of images.yaml and never writes it, so rebuilding an image no longer
# throws the catalog away — which is why `make images` does not run this at all.
# It is slow (a container and several repository queries per image, hours on a cold
# cache), so it is run deliberately: after building an OS image that is new, or when
# the pickers should offer versions released since the last probe.
#
# For every image listed in images.yaml we spin up a throwaway container and,
# using the percona-release manager that is already baked into the image, ask
# the package manager which percona-server-server builds are available:
#
#   RHEL family (Oracle Linux):
#       percona-release setup ps80     # Percona Server 8.0
#       dnf search percona-server-server --showduplicates
#       percona-release setup ps84lts  # Percona Server 8.4 LTS
#       dnf search percona-server-server --showduplicates
#
#   Debian family (Ubuntu): same products, queried with apt-cache madison.
#
# Results are written back under each image entry as a `percona_server:` map
# keyed by major series ("8.0", "8.4"). A series that the OS has no packages for
# is recorded as an empty list. Re-run: make versions
#
# Querying a non-native platform requires the local Docker to be able to run it
# (e.g. via binfmt/qemu); images that cannot be started are recorded with empty
# version lists and skipped, never aborting the run.

set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
IMAGES="$ROOT/images.yaml"

# Only probe/record the single platform selected by DOCKER_PLATFORM (see
# platform.sh). Image entries on the other platform are skipped — they stay in
# images.yaml, they just get no catalog here — so the host never probes (or
# advertises) an architecture it does not target.
# shellcheck source=platform.sh
. "$(dirname "${BASH_SOURCE[0]}")/platform.sh"
PLATFORM="$(resolve_platform)" || exit 1
echo "==> selected platform: ${PLATFORM}" >&2

# Each platform has its own catalog: versions.yaml for linux/amd64, versions-arm64.yaml
# for linux/arm64. A probe of one never touches the other's.
OUT="$(versions_file "$ROOT" "$PLATFORM")"

if [ ! -f "$IMAGES" ]; then
  # An installation from before images.yaml existed has its image entries in
  # versions.yaml itself; read the matrix from there rather than refusing to run.
  if [ -f "$OUT" ] && grep -qE '^  - os:' "$OUT"; then
    echo "==> no ${IMAGES}; reading the image matrix from ${OUT} (run 'make images' to create it)" >&2
    IMAGES="$OUT"
  else
    echo "ERROR: $IMAGES not found — run 'make images' first." >&2
    exit 1
  fi
fi

# The versions.yaml being replaced, read for the values this run does not measure
# (see carry_section and ONLY). /dev/null on a first run, which reads as "nothing
# recorded yet" everywhere it is used.
PREV="$OUT"
# A platform's first probe starts from the other catalog: the sections that do not depend
# on the architecture (PDPS repositories and the like) are the same, and every per-image
# section is keyed by a tag that names its architecture, so nothing of amd64's is carried
# into an arm64 image.
[ -f "$PREV" ] || PREV="$ROOT/versions.yaml"
[ -f "$PREV" ] || PREV=/dev/null

ts() { date -u +"%Y-%m-%dT%H:%M:%SZ"; }

# When the images were built, recorded here too so a reader can tell at a glance
# whether the catalog predates the images it describes.
GENERATED_AT="$(grep -E '^generated_at:' "$IMAGES" | head -1 | sed -E 's/^generated_at:[[:space:]]*//')"
[ -n "$GENERATED_AT" ] || GENERATED_AT="$(ts)"

# ---- parse the image matrix out of images.yaml: os \t version \t platform \t arch \t tag ----
parse_entries() {
  awk '
    function val(s){ sub(/^[^:]*:[[:space:]]*/,"",s); gsub(/"/,"",s); return s }
    function emit(){ if(seen) print os"\t"version"\t"platform"\t"arch"\t"tag }
    /^  - os:/      { emit(); seen=1; os=val($0); next }
    /^    version:/ { version=val($0); next }
    /^    platform:/{ platform=val($0); next }
    /^    arch:/    { arch=val($0); next }
    /^    tag:/     { tag=val($0); next }
    END           { emit() }
  ' "$IMAGES"
}

# ---- ONLY: probe a subset of the upstreams ----
# ONLY is a comma-separated list of probe groups: "percona" (everything served by
# percona-release) and "upstream" (MariaDB from mariadb.org, MySQL Community from
# repo.mysql.com, MongoDB Community Server from repo.mongodb.org, PGDG PostgreSQL from
# postgresql.org), and "haproxy" (the HAProxy node's percona-haproxy and PGDG builds,
# app/haproxysource.go). Unset means all three.
#
# This exists because the groups fail independently: internet connection issues can
# make one upstream unreachable, and re-probing it would otherwise block recording
# the other. A group that is not probed is not erased — carry_section copies that
# product's existing map out of the current versions.yaml, so a partial run edits
# only what it actually measured.
#
#   ONLY=upstream make versions    # refresh MariaDB + MySQL CE, keep Percona as-is
#   ONLY=haproxy make versions     # refresh only the HAProxy builds
ONLY="${ONLY:-}"
want_probe() {
  [ -z "$ONLY" ] && return 0
  case ",${ONLY}," in *",$1,"*) return 0 ;; esac
  return 1
}
if [ -n "$ONLY" ]; then
  for g in ${ONLY//,/ }; do
    case "$g" in
      percona|upstream|haproxy) ;;
      *) echo "ERROR: unknown ONLY group '${g}' (want: percona, upstream, haproxy)" >&2; exit 1 ;;
    esac
  done
  echo "==> ONLY=${ONLY} — other product groups keep their recorded versions" >&2
fi

# carry_section <tag> <product-key>: reprint one product's existing block for one
# image, verbatim, from the versions.yaml being replaced ($PREV). Returns 1 when the image
# or the product is not in the old file (a newly built image, or a product recorded
# for the first time), which tells the caller to emit an empty map instead.
carry_section() {
  # Tags are compared without their release suffix (-v0.0.14, see image_release): the same OS
  # image rebuilt for a new release is still the image this section describes.
  awk -v tag="$1" -v key="$2" '
    function base(t) { sub(/-v[0-9][0-9A-Za-z.]*$/, "", t); return t }
    /^    tag: / { t = $0; sub(/^    tag: /, "", t); if (base(t) == base(tag)) { inimg = 1; next } }
    inimg && /^  - os:/   { exit }
    inimg && $0 == "    " key ":" { found = 1; print; next }
    inimg && found && /^    [a-z_]+:/ { exit }
    inimg && found { print }
    END { exit !found }
  ' "$PREV"
}

# ---- in-container probe scripts, one per OS family ----
# Each prints version lines (newest first) fenced by @@PS80@@ / @@PS84@@ /
# @@PS57@@ / @@PXC80@@ / @@PXC84@@ / @@PXC97@@ / @@PROXYSQL2@@ / @@PROXYSQL3@@ /
# @@VALKEY91@@ / @@END@@ markers — Percona Server (8.0, 8.4 and the legacy 5.7
# series), Percona XtraDB Cluster (8.0, 8.4 and 9.7), ProxySQL (major series 2 and
# 3, from the proxysql2 / proxysql3 packages), and Valkey (9.1, from the
# percona-valkey-bundle meta-package).

rhel_probe() {
  cat <<'EOS'
set +e
# On EL8 the distro ships default `mysql`, `mariadb` and `postgresql` dnf modules that mask the
# third-party packages of the same name; disabling them makes the upstream versions
# visible. Harmless no-ops on EL9/EL10.
dnf -y -q module disable mysql mariadb postgresql >/dev/null 2>&1
# elsearch <pkg>: exact package versions, normalised (e.g. 8.0.30-22.1).
elsearch() {
  dnf -q search "$1" --showduplicates 2>/dev/null | grep -iE "^$1-[0-9]" \
    | sed -E "s/ .*//; s/^$1-//; s/\.el[0-9]+\.(x86_64|aarch64|noarch)$//"
}
EOS
  want_probe percona && cat <<'EOS'
percona-release setup ps80     >/dev/null 2>&1
echo '@@PS80@@';  elsearch percona-server-server   | grep -E '^8\.0\.' | sort -rV -u
percona-release setup ps84lts  >/dev/null 2>&1
echo '@@PS84@@';  elsearch percona-server-server   | grep -E '^8\.4\.' | sort -rV -u
# Legacy Percona Server 5.7 (EOL) — on EL the package keeps its own suffixed name
# (Percona-Server-server-57), unlike the unsuffixed 8.0/8.4 server package.
percona-release setup ps57     >/dev/null 2>&1
echo '@@PS57@@';  elsearch Percona-Server-server-57 | grep -E '^5\.7\.' | sort -rV -u
# The 9.7 LTS repositories go through `percona-release enable-only <repo> release`, not
# `setup`: percona-release 1.0-33/1.0-34 turn ps97lts into repo.percona.com/ps-97lts/
# (404), and the dashed spelling makes `setup` disable every Percona repo and enable
# nothing while exiting 0. `enable-only` (checked on EL9 and Ubuntu 24.04) works, and is
# what `setup` amounts to for the other series.
percona-release enable-only ps-97-lts release >/dev/null 2>&1
echo '@@PS97@@';  elsearch percona-server-server   | grep -E '^9\.7\.' | sort -rV -u
percona-release setup pxc80    >/dev/null 2>&1
echo '@@PXC80@@'; elsearch percona-xtradb-cluster  | grep -E '^8\.0\.' | sort -rV -u
percona-release setup pxc84lts >/dev/null 2>&1
echo '@@PXC84@@'; elsearch percona-xtradb-cluster  | grep -E '^8\.4\.' | sort -rV -u
percona-release enable-only pxc-97-lts release >/dev/null 2>&1
echo '@@PXC97@@'; elsearch percona-xtradb-cluster  | grep -E '^9\.7\.' | sort -rV -u
# ProxySQL: a single 'proxysql' repo carries both the proxysql2 and proxysql3
# packages; enumerate each separately (proxysql2-2.x.y, proxysql3-3.x.y).
percona-release setup proxysql >/dev/null 2>&1
echo '@@PROXYSQL2@@'; elsearch proxysql2 | grep -E '^2\.' | sort -rV -u
echo '@@PROXYSQL3@@'; elsearch proxysql3 | grep -E '^3\.' | sort -rV -u
# Percona Server for MongoDB: each psmdb-NN repo carries one major series
# (6.0/7.0/8.0/8.3); the percona-server-mongodb meta package is the versioned one.
percona-release setup psmdb-60 >/dev/null 2>&1
echo '@@PSMDB60@@'; elsearch percona-server-mongodb | grep -E '^6\.0\.' | sort -rV -u
percona-release setup psmdb-70 >/dev/null 2>&1
echo '@@PSMDB70@@'; elsearch percona-server-mongodb | grep -E '^7\.0\.' | sort -rV -u
percona-release setup psmdb-80 >/dev/null 2>&1
echo '@@PSMDB80@@'; elsearch percona-server-mongodb | grep -E '^8\.0\.' | sort -rV -u
percona-release setup psmdb-83 >/dev/null 2>&1
echo '@@PSMDB83@@'; elsearch percona-server-mongodb | grep -E '^8\.3\.' | sort -rV -u
# Percona Distribution for PostgreSQL: each ppg-NN repo carries one major series
# (13..19); on EL the versioned meta package is percona-postgresqlNN (no hyphen;
# the server is percona-postgresqlNN-server).
# The PG packages carry an epoch (e.g. percona-postgresql16-1:16.14-2.el9), so
# strip the leading "N:" that elsearch leaves in place before filtering on the
# major series.
percona-release setup ppg-13 >/dev/null 2>&1
echo '@@PPG13@@'; elsearch percona-postgresql13 | sed -E 's/^[0-9]+://' | grep -E '^13\.' | sort -rV -u
percona-release setup ppg-14 >/dev/null 2>&1
echo '@@PPG14@@'; elsearch percona-postgresql14 | sed -E 's/^[0-9]+://' | grep -E '^14\.' | sort -rV -u
percona-release setup ppg-15 >/dev/null 2>&1
echo '@@PPG15@@'; elsearch percona-postgresql15 | sed -E 's/^[0-9]+://' | grep -E '^15\.' | sort -rV -u
percona-release setup ppg-16 >/dev/null 2>&1
echo '@@PPG16@@'; elsearch percona-postgresql16 | sed -E 's/^[0-9]+://' | grep -E '^16\.' | sort -rV -u
percona-release setup ppg-17 >/dev/null 2>&1
echo '@@PPG17@@'; elsearch percona-postgresql17 | sed -E 's/^[0-9]+://' | grep -E '^17\.' | sort -rV -u
percona-release setup ppg-18 >/dev/null 2>&1
echo '@@PPG18@@'; elsearch percona-postgresql18 | sed -E 's/^[0-9]+://' | grep -E '^18\.' | sort -rV -u
percona-release setup ppg-19 >/dev/null 2>&1
echo '@@PPG19@@'; elsearch percona-postgresql19 | sed -E 's/^[0-9]+://' | grep -E '^19\.' | sort -rV -u
# Valkey: percona-valkey-bundle is the meta-package (pulls in the real server
# plus the bloom/json/ldap/search modules); its own version tracks the set.
percona-release enable valkey-91 >/dev/null 2>&1 || percona-release setup -y valkey-91 >/dev/null 2>&1
echo '@@VALKEY91@@'; elsearch percona-valkey-bundle | grep -E '^9\.1\.' | sort -rV -u
# Percona Orchestrator: bundled only in PDPS ("Percona Distribution for MySQL"),
# NOT in PDPXC ("...- PXC") — confirmed live: pdpxc-84-lts carries no
# percona-orchestrator package at all, even though it sounds like the more
# on-the-nose choice for a PXC-adjacent tool. Not versioned per MySQL major
# series, so no grep filter beyond a leading digit. The package carries an
# epoch (e.g. percona-orchestrator-2:3.2.6-22.el9), stripped the same way the
# PG packages are.
percona-release setup pdps-84-lts >/dev/null 2>&1
echo '@@ORCH@@'; elsearch percona-orchestrator | sed -E 's/^[0-9]+://' | sort -rV -u
EOS
  want_probe upstream && cat <<'EOS'
# ---- Non-Percona upstreams: MariaDB and MySQL Community ----
# Neither is managed by percona-release, so their repos are written by hand. Both
# are PER MAJOR (like the ppg-NN repos): one baseurl per series, so every series
# gets its own repo file. They are all left enabled and the series is selected by
# grepping the version — filtering by repo would need dnf config-manager, which
# buys nothing here because the version prefix already identifies the series.
#
# skip_if_unavailable=1 matters: not every series exists for every EL release
# (MySQL 8.0 has no el10 repo, MariaDB has no el10 build before 11.4). Without it
# one 404 aborts the whole dnf transaction and every later probe returns empty.
for V in 10.6 10.11 11.4 11.8 12.3 13.0 13.1 13.2; do
  cat >"/etc/yum.repos.d/dbc-mariadb-$V.repo" <<EOF
[dbc-mariadb-$V]
name=MariaDB $V
baseurl=https://mirror.mariadb.org/yum/$V/rhel/\$releasever/\$basearch
gpgkey=https://mirror.mariadb.org/yum/RPM-GPG-KEY-MariaDB
gpgcheck=1
skip_if_unavailable=1
module_hotfixes=1
EOF
done
# The EL packages are capitalised (MariaDB-server) — the distro's own lowercase
# mariadb-server is a different, older build from AppStream and is NOT what these
# repos install. On EL8 the distro also ships a `mariadb` dnf module that would
# mask the upstream packages, hence the module disable above.
# mirror.mariadb.org sends each request to a mirror of its choosing, and now and then one fails;
# with skip_if_unavailable that reads as a series with no builds. One that comes back empty has
# its metadata fetched again, up to twice, before it is recorded so.
for V in 10.6 10.11 11.4 11.8 12.3 13.0 13.1 13.2; do
  for try in 1 2; do
    dnf -q --showduplicates list available MariaDB-server 2>/dev/null | grep -qE "^MariaDB-server\.[^ ]+ +${V}\." && break
    dnf -q --disablerepo='*' --enablerepo="dbc-mariadb-$V" --refresh makecache >/dev/null 2>&1
  done
done
echo '@@MARIADB106@@';  elsearch MariaDB-server | grep -E '^10\.6\.'  | sort -rV -u
echo '@@MARIADB1011@@'; elsearch MariaDB-server | grep -E '^10\.11\.' | sort -rV -u
echo '@@MARIADB114@@';  elsearch MariaDB-server | grep -E '^11\.4\.'  | sort -rV -u
echo '@@MARIADB118@@';  elsearch MariaDB-server | grep -E '^11\.8\.'  | sort -rV -u
echo '@@MARIADB123@@';  elsearch MariaDB-server | grep -E '^12\.3\.'  | sort -rV -u
echo '@@MARIADB130@@';  elsearch MariaDB-server | grep -E '^13\.0\.'  | sort -rV -u
echo '@@MARIADB131@@';  elsearch MariaDB-server | grep -E '^13\.1\.'  | sort -rV -u
echo '@@MARIADB132@@';  elsearch MariaDB-server | grep -E '^13\.2\.'  | sort -rV -u
# MySQL Community. Note the repo path is mysql-8.4-community on yum but the apt
# component is mysql-8.4-lts — the two are not spelled the same (see debian_probe).
# The signing key MUST be RPM-GPG-KEY-mysql-2025: the widely-cited -2023 file is the
# same key ID (B7B3B788A8D3785C) but its published copy expired 2025-10-22, so
# installs fail the signature check even though metadata downloads fine.
for V in 8.0 8.4 9.7; do
  cat >"/etc/yum.repos.d/dbc-mysqlce-$V.repo" <<EOF
[dbc-mysqlce-$V]
name=MySQL $V Community
baseurl=https://repo.mysql.com/yum/mysql-$V-community/el/\$releasever/\$basearch/
gpgkey=https://repo.mysql.com/RPM-GPG-KEY-mysql-2025
gpgcheck=1
skip_if_unavailable=1
module_hotfixes=1
EOF
done
echo '@@MYSQLCE80@@'; elsearch mysql-community-server | grep -E '^8\.0\.' | sort -rV -u
echo '@@MYSQLCE84@@'; elsearch mysql-community-server | grep -E '^8\.4\.' | sort -rV -u
echo '@@MYSQLCE97@@'; elsearch mysql-community-server | grep -E '^9\.7\.' | sort -rV -u
# ---- MongoDB Community Server (MDB nodes) ----
# One repo per series, like MariaDB's. Metadata only (nothing is installed here), so
# gpgcheck is off; the install checks signatures (app/distribution.go). EL10 has no 6.0
# repo and skip_if_unavailable keeps that 404 from emptying every other list.
for V in 6.0 7.0 8.0 8.2; do
  cat >"/etc/yum.repos.d/dbc-mongodb-$V.repo" <<EOF
[dbc-mongodb-$V]
name=MongoDB Community $V
baseurl=https://repo.mongodb.org/yum/redhat/\$releasever/mongodb-org/$V/\$basearch/
gpgcheck=0
skip_if_unavailable=1
EOF
done
# mongodb-org-server-8.0.34-1.el9 → 8.0.34: the build suffix is always -1.
echo '@@MDB60@@'; elsearch mongodb-org-server | sed -E 's/-[0-9]+$//' | grep -E '^6\.0\.' | sort -rV -u
echo '@@MDB70@@'; elsearch mongodb-org-server | sed -E 's/-[0-9]+$//' | grep -E '^7\.0\.' | sort -rV -u
echo '@@MDB80@@'; elsearch mongodb-org-server | sed -E 's/-[0-9]+$//' | grep -E '^8\.0\.' | sort -rV -u
echo '@@MDB82@@'; elsearch mongodb-org-server | sed -E 's/-[0-9]+$//' | grep -E '^8\.2\.' | sort -rV -u
# ---- PGDG PostgreSQL (the (PGDG) PostgreSQL, Patroni and Replication nodes) ----
# The same repository setup as the install (repmgrInstallRHEL): the repo RPM, the
# releasever fix for Oracle Linux's dnf, and the AppStream module disabled above.
# Recorded as the PostgreSQL version alone (17.11): PGDG rebuilds a release under the
# same version (17.11-1PGDG, -4PGDG), and the server is the same release either way.
dnf -y -q install "https://download.postgresql.org/pub/repos/yum/reporpms/EL-$(rpm -E %rhel)-$(uname -m)/pgdg-redhat-repo-latest.noarch.rpm" >/dev/null 2>&1
if /usr/libexec/platform-python -c 'import sys, dnf.rpm; sys.exit(0 if dnf.rpm.detect_releasevers("/")[2] is None else 1)' 2>/dev/null \
   && [ -f /etc/yum.repos.d/pgdg-redhat-all.repo ]; then
  pgdgtree=$(rpm -E %rhel)
  pgdgos=$(. /etc/os-release 2>/dev/null; echo "$VERSION_ID")
  case "$pgdgos" in *.*)
    curl -fsI "https://download.postgresql.org/pub/repos/yum/common/redhat/rhel-${pgdgos}-$(uname -m)/repodata/repomd.xml" >/dev/null 2>&1 && pgdgtree=$pgdgos ;;
  esac
  sed -i "s/\$releasever_major\.\$releasever_minor/${pgdgtree}/g" /etc/yum.repos.d/pgdg-redhat-all.repo
fi
for M in 13 14 15 16 17 18 19; do
  echo "@@PGDG${M}@@"
  dnf -q --showduplicates list available "postgresql${M}-server" 2>/dev/null \
    | awk -v p="postgresql${M}-server" 'index($1, p".")==1 {print $2}' \
    | sed -E 's/^[0-9]+://; s/-.*$//' | grep -E "^${M}\." | sort -rV -u
done
# ---- ProxySQL from its own repository (repo.proxysql.com, the ProxySQL node's upstream
# sources, app/proxysqlsource.go). One repository per release series; the EL builds are
# labelled AlmaLinux. Recorded by major ("2", "3") as the release alone: 3.0.12-1 → 3.0.12.
for S in 2.4.x 2.5.x 2.6.x 2.7.x 3.0.x; do
  cat >"/etc/yum.repos.d/dbc-proxysql-$S.repo" <<EOF
[dbc-proxysql-$S]
name=ProxySQL $S
baseurl=https://repo.proxysql.com/ProxySQL/proxysql-$S/almalinux/$(rpm -E %rhel)
gpgcheck=0
skip_if_unavailable=1
EOF
done
UPS="$(dnf -q --showduplicates list available proxysql 2>/dev/null | awk '$3 ~ /^dbc-proxysql-/ {print $2}' | sed -E 's/-.*$//')"
echo '@@UPSQL2@@'; printf '%s\n' "$UPS" | grep -E '^2\.' | sort -rV -u
echo '@@UPSQL3@@'; printf '%s\n' "$UPS" | grep -E '^3\.' | sort -rV -u
EOS
  want_probe haproxy && cat <<'EOS'
# ---- HAProxy (the HAProxy node's percona and pgdg sources, app/haproxysource.go) ----
# percona-haproxy is in every ppg-NN repository, each with its own range of builds (2.5 and
# 2.6 only in ppg-13 to ppg-15; ppg-18 starts at 2.8.16), so the list is the union of all seven; the install finds the
# series that has the one asked for. Recorded as the HAProxy release alone: 1:2.8.16-1 → 2.8.16.
: >/tmp/dbc-pha
for S in 13 14 15 16 17 18 19; do
  percona-release setup -y "ppg-$S" >/dev/null 2>&1 || continue
  elsearch percona-haproxy | sed -E 's/^[0-9]+://; s/-[^-]*$//' >>/tmp/dbc-pha
done
echo '@@PHAPROXY@@'; sort -rV -u /tmp/dbc-pha
# PGDG's haproxy is in pgdg-rhelN-extras, disabled by default, and is named haproxy like the
# OS's own — so only the lines from that repository count. The repository setup is the
# install's (haproxyInstallPGDGRHEL).
rpm -q pgdg-redhat-repo >/dev/null 2>&1 || dnf -y -q install "https://download.postgresql.org/pub/repos/yum/reporpms/EL-$(rpm -E %rhel)-$(uname -m)/pgdg-redhat-repo-latest.noarch.rpm" >/dev/null 2>&1
if /usr/libexec/platform-python -c 'import sys, dnf.rpm; sys.exit(0 if dnf.rpm.detect_releasevers("/")[2] is None else 1)' 2>/dev/null \
   && [ -f /etc/yum.repos.d/pgdg-redhat-all.repo ]; then
  pgdgtree=$(rpm -E %rhel)
  pgdgos=$(. /etc/os-release 2>/dev/null; echo "$VERSION_ID")
  case "$pgdgos" in *.*)
    curl -fsI "https://download.postgresql.org/pub/repos/yum/common/redhat/rhel-${pgdgos}-$(uname -m)/repodata/repomd.xml" >/dev/null 2>&1 && pgdgtree=$pgdgos ;;
  esac
  sed -i "s/\$releasever_major\.\$releasever_minor/${pgdgtree}/g" /etc/yum.repos.d/pgdg-redhat-all.repo
fi
X="pgdg-rhel$(rpm -E %rhel)-extras"
echo '@@PGDGHAPROXY@@'
dnf -q --showduplicates --enablerepo="$X" list available haproxy 2>/dev/null \
  | awk -v r="$X" '$3==r {print $2}' | sed -E 's/^[0-9]+://; s/-.*$//' | sort -rV -u
EOS
  echo "echo '@@END@@'"
}

debian_probe() {
  cat <<'EOS'
set +e
# madison <pkg>: exact package versions, with any "N:" epoch prefix and the
# distro codename suffix stripped (PXC carries an epoch, e.g. 1:8.0.45-36-1.noble).
madison() {
  apt-cache madison "$1" 2>/dev/null \
    | awk -F'|' -v p="$1" '{
        gsub(/^[ \t]+|[ \t]+$/,"",$1); gsub(/^[ \t]+|[ \t]+$/,"",$2); gsub(/^[ \t]+|[ \t]+$/,"",$3);
        if ($1==p && $3 ~ /Packages/) print $2
      }' \
    | sed -E 's/^[0-9]+://; s/\.(noble|jammy|focal|bookworm|bullseye|trixie)$//'
}
EOS
  want_probe percona && cat <<'EOS'
percona-release setup ps80     >/dev/null 2>&1; apt-get update >/dev/null 2>&1
echo '@@PS80@@';  madison percona-server-server   | grep -E '^8\.0\.' | sort -rV -u
percona-release setup ps84lts  >/dev/null 2>&1; apt-get update >/dev/null 2>&1
echo '@@PS84@@';  madison percona-server-server   | grep -E '^8\.4\.' | sort -rV -u
# Legacy Percona Server 5.7 (EOL) — on Debian the package is percona-server-server-5.7.
percona-release setup ps57     >/dev/null 2>&1; apt-get update >/dev/null 2>&1
echo '@@PS57@@';  madison percona-server-server-5.7 | grep -E '^5\.7\.' | sort -rV -u
# Percona Server 9.7 LTS through enable-only — `setup` cannot take it (see rhel_probe).
percona-release enable-only ps-97-lts release >/dev/null 2>&1; apt-get update >/dev/null 2>&1
echo '@@PS97@@';  madison percona-server-server   | grep -E '^9\.7\.' | sort -rV -u
percona-release setup pxc80    >/dev/null 2>&1; apt-get update >/dev/null 2>&1
echo '@@PXC80@@'; madison percona-xtradb-cluster  | grep -E '^8\.0\.' | sort -rV -u
percona-release setup pxc84lts >/dev/null 2>&1; apt-get update >/dev/null 2>&1
echo '@@PXC84@@'; madison percona-xtradb-cluster  | grep -E '^8\.4\.' | sort -rV -u
percona-release enable-only pxc-97-lts release >/dev/null 2>&1; apt-get update >/dev/null 2>&1
echo '@@PXC97@@'; madison percona-xtradb-cluster  | grep -E '^9\.7\.' | sort -rV -u
percona-release setup proxysql >/dev/null 2>&1; apt-get update >/dev/null 2>&1
echo '@@PROXYSQL2@@'; madison proxysql2 | grep -E '^2\.' | sort -rV -u
echo '@@PROXYSQL3@@'; madison proxysql3 | grep -E '^3\.' | sort -rV -u
percona-release setup psmdb-60 >/dev/null 2>&1; apt-get update >/dev/null 2>&1
echo '@@PSMDB60@@'; madison percona-server-mongodb | grep -E '^6\.0\.' | sort -rV -u
percona-release setup psmdb-70 >/dev/null 2>&1; apt-get update >/dev/null 2>&1
echo '@@PSMDB70@@'; madison percona-server-mongodb | grep -E '^7\.0\.' | sort -rV -u
percona-release setup psmdb-80 >/dev/null 2>&1; apt-get update >/dev/null 2>&1
echo '@@PSMDB80@@'; madison percona-server-mongodb | grep -E '^8\.0\.' | sort -rV -u
percona-release setup psmdb-83 >/dev/null 2>&1; apt-get update >/dev/null 2>&1
echo '@@PSMDB83@@'; madison percona-server-mongodb | grep -E '^8\.3\.' | sort -rV -u
percona-release setup ppg-13 >/dev/null 2>&1; apt-get update >/dev/null 2>&1
echo '@@PPG13@@'; madison percona-postgresql-13 | grep -E '^13\.' | sort -rV -u
percona-release setup ppg-14 >/dev/null 2>&1; apt-get update >/dev/null 2>&1
echo '@@PPG14@@'; madison percona-postgresql-14 | grep -E '^14\.' | sort -rV -u
percona-release setup ppg-15 >/dev/null 2>&1; apt-get update >/dev/null 2>&1
echo '@@PPG15@@'; madison percona-postgresql-15 | grep -E '^15\.' | sort -rV -u
percona-release setup ppg-16 >/dev/null 2>&1; apt-get update >/dev/null 2>&1
echo '@@PPG16@@'; madison percona-postgresql-16 | grep -E '^16\.' | sort -rV -u
percona-release setup ppg-17 >/dev/null 2>&1; apt-get update >/dev/null 2>&1
echo '@@PPG17@@'; madison percona-postgresql-17 | grep -E '^17\.' | sort -rV -u
percona-release setup ppg-18 >/dev/null 2>&1; apt-get update >/dev/null 2>&1
echo '@@PPG18@@'; madison percona-postgresql-18 | grep -E '^18\.' | sort -rV -u
percona-release setup ppg-19 >/dev/null 2>&1; apt-get update >/dev/null 2>&1
echo '@@PPG19@@'; madison percona-postgresql-19 | grep -E '^19\.' | sort -rV -u
percona-release enable valkey-91 >/dev/null 2>&1 || percona-release setup -y valkey-91 >/dev/null 2>&1; apt-get update >/dev/null 2>&1
echo '@@VALKEY91@@'; madison percona-valkey-bundle | grep -E '^9\.1\.' | sort -rV -u
# Percona Orchestrator: see the matching comment in rhel_probe — PDPS only, not
# versioned per MySQL major series. madison() already strips the epoch/codename.
percona-release setup pdps-84-lts >/dev/null 2>&1; apt-get update >/dev/null 2>&1
echo '@@ORCH@@'; madison percona-orchestrator | sort -rV -u
EOS
  want_probe upstream && cat <<'EOS'
# ---- Non-Percona upstreams: MariaDB and MySQL Community ----
# See the matching block in rhel_probe. Three Debian-specific differences:
#   * MariaDB's apt repo is per major AND per codename, and older series have no
#     build for newer codenames (10.6 has no noble). A missing series makes
#     `apt-get update` print an error for that one list file and carry on, so the
#     other series still resolve — the missing one just yields an empty list.
#   * MySQL's apt components are spelled differently from its yum repo paths:
#     mysql-8.0 but mysql-8.4-lts (yum uses mysql-8.4-community).
#   * Both upstreams split their apt trees by distribution, not just by codename
#     (.../repo/11.4/ubuntu vs .../repo/11.4/debian), so the path comes from
#     os-release's ID — Ubuntu codenames are not served under the Debian tree and
#     vice versa. Percona's own repos need no such split: percona-release writes
#     them itself.
export DEBIAN_FRONTEND=noninteractive
apt-get install -y -qq curl gnupg ca-certificates >/dev/null 2>&1
install -d /etc/apt/keyrings
CODE="$(. /etc/os-release; echo "$VERSION_CODENAME")"
DISTRO="$(. /etc/os-release; echo "$ID")"
curl -fsSL https://mariadb.org/mariadb_release_signing_key.pgp -o /etc/apt/keyrings/dbc-mariadb.pgp 2>/dev/null
# RPM-GPG-KEY-mysql-2025, not -2023: same key, but the -2023 copy is expired.
curl -fsSL https://repo.mysql.com/RPM-GPG-KEY-mysql-2025 2>/dev/null | gpg --batch --yes --dearmor -o /etc/apt/keyrings/dbc-mysql.gpg 2>/dev/null
for V in 10.6 10.11 11.4 11.8 12.3 13.0 13.1 13.2; do
  echo "deb [signed-by=/etc/apt/keyrings/dbc-mariadb.pgp] https://mirror.mariadb.org/repo/$V/$DISTRO $CODE main" \
    >"/etc/apt/sources.list.d/dbc-mariadb-$V.list"
done
echo "deb [signed-by=/etc/apt/keyrings/dbc-mysql.gpg] https://repo.mysql.com/apt/$DISTRO $CODE mysql-8.0" \
  >/etc/apt/sources.list.d/dbc-mysqlce-8.0.list
echo "deb [signed-by=/etc/apt/keyrings/dbc-mysql.gpg] https://repo.mysql.com/apt/$DISTRO $CODE mysql-8.4-lts" \
  >/etc/apt/sources.list.d/dbc-mysqlce-8.4.list
echo "deb [signed-by=/etc/apt/keyrings/dbc-mysql.gpg] https://repo.mysql.com/apt/$DISTRO $CODE mysql-9.7-lts" \
  >/etc/apt/sources.list.d/dbc-mysqlce-9.7.list
apt-get update >/dev/null 2>&1
# mirror.mariadb.org sends each request to a mirror of its choosing, and now and then one fails:
# a series that comes back empty is fetched again, up to twice, before it is recorded as having
# no builds for this release.
for try in 1 2; do
  miss=0
  for S in 10.6 10.11 11.4 11.8 12.3 13.0 13.1 13.2; do
    madison mariadb-server | grep -qE "^${S}\..*\+maria" || miss=1
  done
  [ "$miss" = 0 ] && break
  apt-get update >/dev/null 2>&1
done
# Restrict to the upstream builds (+maria~): Ubuntu's own archive also carries a
# mariadb-server, and offering its version here would advertise a build that the
# configured mariadb.org repo cannot install.
echo '@@MARIADB106@@';  madison mariadb-server | grep -E '^10\.6\..*\+maria'  | sort -rV -u
echo '@@MARIADB1011@@'; madison mariadb-server | grep -E '^10\.11\..*\+maria' | sort -rV -u
echo '@@MARIADB114@@';  madison mariadb-server | grep -E '^11\.4\..*\+maria'  | sort -rV -u
echo '@@MARIADB118@@';  madison mariadb-server | grep -E '^11\.8\..*\+maria'  | sort -rV -u
echo '@@MARIADB123@@';  madison mariadb-server | grep -E '^12\.3\..*\+maria'  | sort -rV -u
echo '@@MARIADB130@@';  madison mariadb-server | grep -E '^13\.0\..*\+maria'  | sort -rV -u
echo '@@MARIADB131@@';  madison mariadb-server | grep -E '^13\.1\..*\+maria'  | sort -rV -u
echo '@@MARIADB132@@';  madison mariadb-server | grep -E '^13\.2\..*\+maria'  | sort -rV -u
echo '@@MYSQLCE80@@'; madison mysql-community-server | grep -E '^8\.0\.' | sort -rV -u
echo '@@MYSQLCE84@@'; madison mysql-community-server | grep -E '^8\.4\.' | sort -rV -u
echo '@@MYSQLCE97@@'; madison mysql-community-server | grep -E '^9\.7\.' | sort -rV -u
# ---- MongoDB Community Server ----
# Ubuntu's tree is multiverse, Debian's main. There is one key per x.0 series, and
# 8.2 is signed with 8.0's (there is no server-8.2.asc). A codename a series was not
# built for may still have a Release file and no packages (Debian 13): an empty list.
case "$DISTRO" in ubuntu) MCOMP=multiverse ;; *) MCOMP=main ;; esac
for V in 6.0 7.0 8.0 8.2; do
  K=$V; [ "$V" = 8.2 ] && K=8.0
  curl -fsSL "https://pgp.mongodb.com/server-$K.asc" 2>/dev/null | gpg --batch --yes --dearmor -o "/etc/apt/keyrings/dbc-mongodb-$K.gpg" 2>/dev/null
  echo "deb [signed-by=/etc/apt/keyrings/dbc-mongodb-$K.gpg] https://repo.mongodb.org/apt/$DISTRO $CODE/mongodb-org/$V $MCOMP" \
    >"/etc/apt/sources.list.d/dbc-mongodb-$V.list"
done
# ---- PGDG PostgreSQL ----
# apt.postgresql.org, as repmgrInstallDebian adds it. Restricted to its own builds
# (pgdg): Debian 13's archive carries postgresql-17 too, and that version is not the
# one the PGDG install would pick.
curl -fsSL https://www.postgresql.org/media/keys/ACCC4CF8.asc 2>/dev/null | gpg --batch --yes --dearmor -o /etc/apt/keyrings/dbc-pgdg.gpg 2>/dev/null
echo "deb [signed-by=/etc/apt/keyrings/dbc-pgdg.gpg] https://apt.postgresql.org/pub/repos/apt ${CODE}-pgdg main" \
  >/etc/apt/sources.list.d/dbc-pgdg.list
apt-get update >/dev/null 2>&1
echo '@@MDB60@@'; madison mongodb-org-server | grep -E '^6\.0\.' | sort -rV -u
echo '@@MDB70@@'; madison mongodb-org-server | grep -E '^7\.0\.' | sort -rV -u
echo '@@MDB80@@'; madison mongodb-org-server | grep -E '^8\.0\.' | sort -rV -u
echo '@@MDB82@@'; madison mongodb-org-server | grep -E '^8\.2\.' | sort -rV -u
for M in 13 14 15 16 17 18 19; do
  echo "@@PGDG${M}@@"
  madison "postgresql-${M}" | grep -E "^${M}\..*pgdg" | sed -E 's/-.*$//' | sort -rV -u
done
# ---- ProxySQL from repo.proxysql.com, as in rhel_probe: a flat apt repository per
# series and codename. Metadata only, so it is trusted rather than keyed here.
for S in 2.4.x 2.5.x 2.6.x 2.7.x 3.0.x; do
  echo "deb [trusted=yes] https://repo.proxysql.com/ProxySQL/proxysql-$S/$CODE/ ./" >"/etc/apt/sources.list.d/dbc-proxysql-$S.list"
done
apt-get update >/dev/null 2>&1
UPS="$(apt-cache madison proxysql 2>/dev/null | awk -F'|' '$3 ~ /repo\.proxysql\.com/ {gsub(/ /,"",$2); print $2}' | sed -E 's/^[0-9]+://; s/-.*$//')"
echo '@@UPSQL2@@'; printf '%s\n' "$UPS" | grep -E '^2\.' | sort -rV -u
echo '@@UPSQL3@@'; printf '%s\n' "$UPS" | grep -E '^3\.' | sort -rV -u
EOS
  want_probe haproxy && cat <<'EOS'
# ---- HAProxy: percona-haproxy, as in rhel_probe. apt.postgresql.org has no HAProxy, so
# there is no PGDG list here. madison() leaves 2.8.18-1; the release is dropped.
: >/tmp/dbc-pha
for S in 13 14 15 16 17 18 19; do
  percona-release setup -y "ppg-$S" >/dev/null 2>&1 || continue
  apt-get update >/dev/null 2>&1
  madison percona-haproxy | sed -E 's/-[^-]*$//' >>/tmp/dbc-pha
done
echo '@@PHAPROXY@@'; sort -rV -u /tmp/dbc-pha
EOS
  echo "echo '@@END@@'"
}

# Extract the lines for one marker section from captured probe output.
section() { awk -v s="$1" '$0=="@@"s"@@"{f=1;next} /^@@/{f=0} f' ; }

# PDPS (Percona Distribution for MySQL using Percona Server) repositories are
# enumerated from the percona-release manager itself. Each repo name (e.g.
# pdps-8.0, pdps-84-lts, pdps-9.7.1) is what you pass to `percona-release enable
# <repo>`; the repo determines the Percona Server major/minor series installed.
# Cross-OS, so discover once from any built image.
#
# Read ONLY the "Available repositories:" section. percona-release prints the same
# set twice, under two headings and in two spellings: "Available setup products"
# is undashed (pdps9.7.1, pdps97lts) and is what `setup` takes, "Available
# repositories" is dashed (pdps-9.7.1, pdps-97-lts) and is what `enable` takes.
# Scraping the whole output mixed both into the picker, and a frame that saved a
# product name failed at deploy with "ERROR: Unknown repository: pdps9.7.1" —
# so only repository names are kept.
pdps_discover() {
  docker run --rm "$1" bash -lc 'percona-release 2>&1 |
    sed -n "/^Available repositories:/,/^Available components:/p" |
    grep -oiE "pdps[a-z0-9._-]*" | sort -u' 2>/dev/null
}

# PMM3 (Percona Monitoring and Management) ships as the percona/pmm-server Docker
# image rather than an OS package, so its installable minor versions come from
# the image registry, not from inside a container. Query Docker Hub for the
# repository's tags and keep the full three-part PMM 3.x.y releases. Prints one
# version per line (ascending); empty output means discovery failed/offline.
PMM_REPO="percona/pmm-server"

# ---- Spock (source-built PostgreSQL + Spock extension) availability ----
# Unlike the package-installed engines, a Spock member compiles PostgreSQL from
# source: the postgresql.org release tag for the chosen minor with the pinned
# Spock patch set applied. So its availability is NOT the Percona package catalog
# — it is (a) the PG majors the pinned Spock ref carries patches for, and (b) the
# postgresql.org release tags (minors) that exist for each. This is OS-independent
# and computed once; it is recorded only against Oracle Linux images because
# `spockPrepareNode` compiles on the RHEL toolchain only. Prints TAB-separated
# "major<TAB>minor,minor,…" lines, newest minor first. Keep SPOCK_REF in sync
# with app/spock.go's spockRef() default. Empty output (offline) → empty section.
SPOCK_REF="${SPOCK_REF:-v5.0.10}"
PG_SRC_REPO="${PG_SRC_REPO:-https://github.com/postgres/postgres}"
SPOCK_SRC_REPO="${SPOCK_SRC_REPO:-https://github.com/pgEdge/spock}"
spock_discover() {
  command -v git >/dev/null 2>&1 || { echo "WARN: git not found; skipping Spock discovery" >&2; return 0; }
  local tmp majors m mins
  tmp="$(mktemp -d)"
  if ! git clone --quiet --depth 1 --branch "$SPOCK_REF" --filter=blob:none --sparse \
        "$SPOCK_SRC_REPO" "$tmp/spock" >/dev/null 2>&1; then
    echo "WARN: could not clone Spock ${SPOCK_REF}; skipping Spock discovery" >&2
    rm -rf "$tmp"; return 0
  fi
  git -C "$tmp/spock" sparse-checkout set patches >/dev/null 2>&1
  # Numeric patch dirs are PG majors (skip non-numeric like "attic").
  majors="$(ls "$tmp/spock/patches" 2>/dev/null | grep -E '^[0-9]+$' | sort -n)"
  rm -rf "$tmp"
  for m in $majors; do
    # postgresql.org release tags REL_<major>_<minor>; keep numeric minors only
    # (drop BETA/RC), newest first, as "<major>.<minor>". A major with no stable
    # release yet (e.g. an in-development series) yields nothing and is omitted.
    mins="$(git ls-remote --tags --refs "$PG_SRC_REPO" "REL_${m}_*" 2>/dev/null \
      | sed -E "s#.*/REL_${m}_##" | grep -E '^[0-9]+$' | sort -rn | sed "s/^/${m}./" | paste -sd, -)"
    [ -n "$mins" ] && printf '%s\t%s\n' "$m" "$mins"
  done
}

# hub_tags <repo> <tag-regex> — list a Docker Hub repository's tags matching the
# regex, newest version first. Anonymous API, no JSON parser: tag names appear as
# "name":"<tag>" and the next page as "next":"<url>". Empty output means discovery
# failed (offline) — every caller treats that as "record nothing", never an error.
hub_tags() {
  local repo="$1" want="$2"
  command -v curl >/dev/null 2>&1 || { echo "WARN: curl not found; skipping ${repo} discovery" >&2; return 0; }
  local url="https://hub.docker.com/v2/repositories/${repo}/tags?page_size=100&ordering=last_updated"
  local page=1 tmp
  tmp="$(mktemp)"
  while [ -n "$url" ] && [ "$page" -le 10 ]; do
    local body
    body="$(curl -fsSL "$url" 2>/dev/null)" || break
    printf '%s' "$body" | grep -oE '"name": *"[^"]+"' | sed -E 's/.*: *"([^"]+)"/\1/' >>"$tmp"
    url="$(printf '%s' "$body" | grep -oE '"next": *"[^"]+"' | head -1 | sed -E 's/.*: *"([^"]+)"/\1/')"
    [ "$url" = "null" ] && url=""
    page=$((page + 1))
  done
  # Newest first so a version picker lists the latest at the top.
  grep -E "$want" "$tmp" 2>/dev/null | sort -rV -u
  rm -f "$tmp"
}

pmm_discover() { hub_tags "$PMM_REPO" '^3\.[0-9]+\.[0-9]+$'; }

# ---- Percona Kubernetes operators ----
# The operators ship as Docker images (and as a git tag carrying deploy/bundle.yaml +
# deploy/cr.yaml, which is what a K3D node actually installs). Their versions are
# therefore image tags, independent of OS and arch — recorded as a top-level section,
# like pmm. The repositories also carry auxiliary tags (…-backup, …-logcollector,
# …-haproxy); the three-part anchor keeps only the operator releases themselves.
OPERATOR_PRODUCTS="pxc ps psmdb pg"
operator_repo() {
  case "$1" in
    pxc)   echo "percona/percona-xtradb-cluster-operator" ;;
    ps)    echo "percona/percona-server-mysql-operator" ;;
    psmdb) echo "percona/percona-server-mongodb-operator" ;;
    pg)    echo "percona/percona-postgresql-operator" ;;
  esac
}
# Image tags are pushed ahead of a release, so an image tag alone does not make a
# version installable: a K3D node fetches the operator from the v<version> git tag's
# source tarball (app/k3d.go). Only versions whose git tag exists on GitHub are kept.
# GITHUB_TOKEN, when set, is sent to lift the anonymous API rate limit.
github_tags() {
  local repo="$1" page=1 body names
  command -v curl >/dev/null 2>&1 || return 1
  local auth="Accept: application/vnd.github+json"
  [ -n "${GITHUB_TOKEN:-}" ] && auth="Authorization: Bearer ${GITHUB_TOKEN}"
  while [ "$page" -le 10 ]; do
    body="$(curl -fsSL -H "$auth" "https://api.github.com/repos/${repo}/tags?per_page=100&page=${page}" 2>/dev/null)" || return 1
    names="$(printf '%s' "$body" | grep -oE '"name": *"[^"]+"' | sed -E 's/.*: *"([^"]+)"/\1/')"
    [ -n "$names" ] || break
    printf '%s\n' "$names"
    page=$((page + 1))
  done
}
operator_discover() {
  local repo hub git
  repo="$(operator_repo "$1")"
  hub="$(hub_tags "$repo" '^[0-9]+\.[0-9]+\.[0-9]+$')"
  if ! git="$(github_tags "$repo")" || [ -z "$git" ]; then
    echo "WARN: could not list ${repo} git tags; keeping image tags unfiltered" >&2
    printf '%s\n' "$hub"
    return 0
  fi
  local v
  while IFS= read -r v; do
    [ -z "$v" ] && continue
    if printf '%s\n' "$git" | grep -qxF "v${v}"; then
      echo "$v"
    else
      echo "    ${1}: skipping ${v} (image tag has no v${v} git tag to install from)" >&2
    fi
  done <<<"$hub"
}

# ---- Helm charts (CloudNativePG and the pieces it can pull in) ----
# A K3D cluster installs these through k3s' bundled helm-controller (a HelmChart object),
# so what matters is the *chart* version, which lives in the repo's index.yaml rather than
# in any image registry. A chart version is not the operator version it ships: the
# CloudNativePG chart's 0.29.0 carries operator 1.30.x. Hence a section of its own.
CHART_PRODUCTS="cloudnative-pg kube-prometheus-stack cert-manager openeverest"
chart_repo_url() {
  case "$1" in
    cloudnative-pg)        echo "https://cloudnative-pg.github.io/charts" ;;
    kube-prometheus-stack) echo "https://prometheus-community.github.io/helm-charts" ;;
    cert-manager)          echo "https://charts.jetstack.io" ;;
    openeverest)           echo "https://openeverest.github.io/helm-charts" ;;
  esac
}

# chart_broken <chart> — releases left out of the catalog because they cannot be used, one per
# line. Kept in step with everestBrokenVersions in app/k3deverest.go, which says why.
chart_broken() {
  case "$1" in
    openeverest) echo "1.15.0" ;;  # the server serves a blank page instead of the UI
  esac
}

# chart_versions <repo-url> <chart> — the chart's versions from index.yaml, newest first.
# index.yaml lists every chart the repo hosts under `entries:`, each a list of releases, so
# the scan has to stay inside the requested chart's block: a 2-space key at the same level
# starts the next chart.
#
# The version is kept verbatim, because it goes straight back into a HelmChart's `version:`
# and repos differ: cloudnative-pg publishes "0.29.0", cert-manager publishes "v1.21.1". The
# regex therefore allows an optional leading v, and rejects prereleases (cert-manager ships
# -alpha/-beta lines a lab has no business installing).
#
# CHART_VERSION_LIMIT caps how many are recorded. Without it kube-prometheus-stack alone
# contributes ~1200 entries, which bloats versions.yaml and makes the picker unusable.
CHART_VERSION_LIMIT="${CHART_VERSION_LIMIT:-40}"
chart_versions() {
  local url="$1" chart="$2"
  command -v curl >/dev/null 2>&1 || { echo "WARN: curl not found; skipping ${chart} chart discovery" >&2; return 0; }
  curl -fsSL --max-time 60 "${url}/index.yaml" 2>/dev/null | awk -v want="$chart" '
    /^  [a-zA-Z0-9_.-]+:[[:space:]]*$/ {
      key = $0; sub(/^  /, "", key); sub(/:[[:space:]]*$/, "", key)
      inchart = (key == want); next
    }
    # Exactly four spaces: that is a release-level key inside `- ` list items under the
    # chart. Any deeper `version:` belongs to a dependency (kube-prometheus-stack lists
    # plenty, including a bare 0.0.0 that would otherwise pass for a chart release).
    inchart && /^    version:[[:space:]]/ {
      v = $0; sub(/^    version:[[:space:]]*/, "", v); gsub(/["\047]/, "", v); print v
    }
  ' | grep -E '^v?[0-9]+\.[0-9]+\.[0-9]+$' | sort -rV -u | head -n "$CHART_VERSION_LIMIT"
}

# ---- images a chart-installed operator is pointed at ----
# CloudNativePG selects its PostgreSQL with spec.imageName, and those images are on ghcr.io,
# not Docker Hub — so hub_tags cannot reach them. Only the bare major tags are recorded
# (13, 14, …): that is what imageName wants, and the full matrix is ~10k tags of
# minor/patch/distro variants.
CNPG_PG_IMAGE="ghcr.io/cloudnative-pg/postgresql"

# ghcr_tags <repo-path> <tag-regex> — list a ghcr.io repository's tags. ghcr needs an
# anonymous pull token first, and paginates through a Link header rather than a body field
# (and the first page is not ordered, so following it is not optional).
ghcr_tags() {
  local repo="$1" want="$2"
  command -v curl >/dev/null 2>&1 || { echo "WARN: curl not found; skipping ${repo} discovery" >&2; return 0; }
  local token
  token="$(curl -fsSL --max-time 30 "https://ghcr.io/token?scope=repository:${repo}:pull&service=ghcr.io" 2>/dev/null \
    | grep -oE '"token":"[^"]+"' | sed 's/.*:"//;s/"//')"
  [ -n "$token" ] || { echo "WARN: no ghcr.io token for ${repo}; skipping" >&2; return 0; }
  local path="/v2/${repo}/tags/list?n=1000" page=1 tmp hdr
  tmp="$(mktemp)"; hdr="$(mktemp)"
  while [ -n "$path" ] && [ "$page" -le 15 ]; do
    curl -fsSL --max-time 60 -D "$hdr" -H "Authorization: Bearer ${token}" "https://ghcr.io${path}" 2>/dev/null \
      | tr ',' '\n' | tr -d '"[]{}' | sed 's/.*: *//' >>"$tmp" || break
    path="$(grep -i '^link:' "$hdr" | sed -E 's@.*<([^>]+)>.*@\1@' | head -1)"
    page=$((page + 1))
  done
  grep -E "$want" "$tmp" 2>/dev/null | sort -rV -u
  rm -f "$tmp" "$hdr"
}
cnpg_pg_discover() { ghcr_tags "${CNPG_PG_IMAGE#ghcr.io/}" '^[0-9]+$'; }

# ---- Crunchy Postgres for Kubernetes (PGO) ----
# PGO is not on a Helm HTTP repository at all: Crunchy publishes the installer chart as an OCI
# artifact in their own registry, so there is no index.yaml to read and chart_versions cannot
# reach it. The registry's tags/list is the chart's version list, and it is the right list to
# offer — the GitHub tags are NOT. v5.8.9 and v6.0.3 are tagged on GitHub but their images
# return 404 ("no longer available from the Crunchy Data Developer Program"), while every tag
# published here pulls anonymously. Chart version == appVersion == the operator image tag.
CRUNCHY_REGISTRY="registry.developers.crunchydata.com"
CRUNCHY_AUTH="https://registry-auth.developers.crunchydata.com/auth?service=docker-registry"
PGO_CHART_REPO="crunchydata/pgo"

# crunchy_token <repository> — an anonymous pull token for the Crunchy developer registry.
crunchy_token() {
  curl -fsSL --max-time 30 "${CRUNCHY_AUTH}&scope=repository:${1}:pull" 2>/dev/null \
    | grep -oE '"token":"[^"]+"' | sed 's/.*:"//;s/"//'
}

# pgo_chart_discover lists the PGO chart versions that can ACTUALLY be installed.
#
# A tag in tags/list is not proof of an installable chart: Crunchy has shipped tags whose
# manifest answers 404, and a K3D frame offered one of those fails at deploy with nothing
# useful to say. So each candidate is confirmed with a manifest request before it is listed.
#
# This check lives here, not in a Go test, because it is a fact about a live registry rather
# than about this codebase. A test naming version strings can only assert what the registries
# said when somebody last ran `make versions`, and the file under test is rewritten every
# time it runs. Checking at generation time is the only way the
# answer can be current.
pgo_chart_discover() {
  command -v curl >/dev/null 2>&1 || { echo "WARN: curl not found; skipping PGO discovery" >&2; return 0; }
  local token; token="$(crunchy_token "$PGO_CHART_REPO")"
  [ -n "$token" ] || { echo "WARN: no ${CRUNCHY_REGISTRY} token; skipping PGO discovery" >&2; return 0; }
  local candidates
  candidates="$(curl -fsSL --max-time 60 -H "Authorization: Bearer ${token}" \
    "https://${CRUNCHY_REGISTRY}/v2/${PGO_CHART_REPO}/tags/list" 2>/dev/null \
    | tr ',' '\n' | tr -d '"[]{}' | sed 's/.*: *//' \
    | grep -E '^[0-9]+\.[0-9]+\.[0-9]+$' | sort -rV -u | head -n "$CHART_VERSION_LIMIT")"
  [ -n "$candidates" ] || return 0
  local v code dropped=0
  while IFS= read -r v; do
    [ -n "$v" ] || continue
    code="$(curl -s -o /dev/null -w '%{http_code}' --max-time 30 \
      -H "Authorization: Bearer ${token}" \
      -H "Accept: application/vnd.oci.image.manifest.v1+json" \
      "https://${CRUNCHY_REGISTRY}/v2/${PGO_CHART_REPO}/manifests/${v}" 2>/dev/null)"
    if [ "$code" = "200" ]; then
      echo "$v"
    else
      dropped=$((dropped + 1))
      echo "    pgo: skipping ${v} — manifest answered ${code}, not installable" >&2
    fi
  done <<<"$candidates"
  [ "$dropped" -eq 0 ] || echo "    pgo: dropped ${dropped} tag(s) with no published chart" >&2
}

# The PostgreSQL majors a PGO release can run are the relatedImages keys in the chart's own
# values.yaml (postgres_15 … postgres_18), which is also exactly what spec.postgresVersion
# accepts. Read them out of the newest chart rather than hardcoding a list that ages.
crunchy_pg_discover() {
  local ver="$1" token digest
  [ -n "$ver" ] || return 0
  command -v curl >/dev/null 2>&1 || return 0
  token="$(crunchy_token "$PGO_CHART_REPO")"
  [ -n "$token" ] || return 0
  digest="$(curl -fsSL --max-time 30 -H "Authorization: Bearer ${token}" \
    -H "Accept: application/vnd.oci.image.manifest.v1+json" \
    "https://${CRUNCHY_REGISTRY}/v2/${PGO_CHART_REPO}/manifests/${ver}" 2>/dev/null \
    | tr ',' '\n' | grep -oE '"digest":"sha256:[a-f0-9]+"' | tail -1 | sed 's/.*:"//;s/"//')"
  [ -n "$digest" ] || return 0
  curl -fsSL --max-time 60 -H "Authorization: Bearer ${token}" \
    "https://${CRUNCHY_REGISTRY}/v2/${PGO_CHART_REPO}/blobs/${digest}" 2>/dev/null \
    | tar xzO --wildcards '*/values.yaml' 2>/dev/null \
    | grep -oE '^  postgres_[0-9]+:' | grep -oE '[0-9]+' | sort -rn -u
}

# ---- k3s (the Kubernetes a K3D cluster runs) ----
# k3d creates k3s containers from rancher/k3s:<tag>. The tag is what fixes the cluster's
# Kubernetes version, so the K3D frame lets you pick it — and pinning matters: k3d's own
# default trails the releases, and an API server too old for an operator's CRDs makes the
# operator uninstallable (the ps-operator's clusterset CRD needs a 1.32+ CEL library).
# Only stable release tags (vX.Y.Z-k3sN); rc/beta and the -rc suffixes are dropped.
K3S_REPO="rancher/k3s"
k3s_discover() { hub_tags "$K3S_REPO" '^v[0-9]+\.[0-9]+\.[0-9]+-k3s[0-9]+$'; }

# ---- Kubernetes (the releases a Kubeadm cluster frame installs) ----
# A Kubeadm frame installs kubeadm, kubelet and kubectl from pkgs.k8s.io, which has one apt
# repository per minor (core:/stable:/vX.Y). The newest minor is dl.k8s.io's stable.txt; the
# catalog keeps it and the three before it, every patch release of each, as vX.Y.Z — enough to
# deploy a minor behind the newest and upgrade it. The package revision (the -1.1 in
# 1.37.2-1.1) is not recorded: it differs between releases and is resolved at deploy.
KUBERNETES_REPO="pkgs.k8s.io/core:/stable"
KUBERNETES_MINORS=4
kubernetes_discover() {
  local stable major minor m i
  stable="$(curl -fsSL --max-time 30 https://dl.k8s.io/release/stable.txt 2>/dev/null)" || return 0
  major="$(printf '%s' "$stable" | sed -nE 's/^v([0-9]+)\.([0-9]+)\..*/\1/p')"
  minor="$(printf '%s' "$stable" | sed -nE 's/^v([0-9]+)\.([0-9]+)\..*/\2/p')"
  [ -n "$major" ] && [ -n "$minor" ] || return 0
  for ((i = 0; i < KUBERNETES_MINORS && minor - i >= 0; i++)); do
    m="v${major}.$((minor - i))"
    curl -fsSL --max-time 60 "https://${KUBERNETES_REPO}:/${m}/deb/Packages" 2>/dev/null \
      | awk '/^Package: /{k = ($2 == "kubeadm")} k && /^Version: /{print $2}' \
      | sed -E 's/-[^-]+$//' | sort -u -V -r | sed 's/^/v/'
  done
}

# ---- write the YAML, enriching each entry with its Percona Server versions ----
TMP="$(mktemp)"
trap 'rm -f "$TMP"; [ -n "${PROBE_DIR:-}" ] && rm -rf "$PROBE_DIR"' EXIT

{
  echo "# Generated by \`make versions\`. Do not edit by hand — regenerate instead."
  echo "# What each image built by \`make images\` can actually install: the Percona,"
  echo "# MariaDB and MySQL Community versions available on it (per OS, per platform),"
  echo "# keyed by major series, newest first, followed by the PMM, operator, Helm"
  echo "# chart and k3s catalogs. The images themselves are images.yaml."
  echo "# Re-run image discovery: make images   Re-run version discovery: make versions"
  echo "images_generated_at: ${GENERATED_AT}"
  echo "versions_generated_at: $(ts)"
  echo "images:"
} >"$TMP"

echo "==> discovering Spock (source-built PostgreSQL) majors/minors from ${SPOCK_REF}" >&2
SPOCK_MAP="$(spock_discover)"
spock_n=$(printf '%s' "$SPOCK_MAP" | grep -c . || true)
echo "    spock: ${spock_n} PG major series (Oracle Linux only)" >&2

# ---- Probe every image at once ----
# Each probe is one container running dnf or apt queries one after another: single-threaded,
# and minutes per repository switch. Run serially they took hours; so every image of this
# platform is probed in parallel first (PROBE_JOBS at a time, the CPU count by default), and the
# loop below reads their output in images.yaml order. A probe Docker could not run at all (the
# daemon gone mid-run) stops the whole run before anything is written, rather than recording
# every image as empty over a good catalog.
probe_key() { printf '%s' "$1" | tr -c 'A-Za-z0-9._-' '_'; }
PROBE_DIR="$(mktemp -d)"
PROBE_JOBS="${PROBE_JOBS:-$(getconf _NPROCESSORS_ONLN 2>/dev/null || echo 4)}"
while IFS=$'\t' read -r os version platform arch tag; do
  [ -n "$tag" ] && [ "$platform" = "$PLATFORM" ] || continue
  case "$os" in
    oraclelinux|rhel|centos|rocky|almalinux) p="$(rhel_probe)" ;;
    ubuntu|debian)                           p="$(debian_probe)" ;;
    *) continue ;;
  esac
  k="$(probe_key "$tag")"
  while [ "$(jobs -rp | wc -l)" -ge "$PROBE_JOBS" ]; do sleep 1; done
  echo "==> starting the probe of ${tag}" >&2
  ( docker run --rm "$tag" bash -lc "$p" >"$PROBE_DIR/$k.out" 2>"$PROBE_DIR/$k.err"
    echo $? >"$PROBE_DIR/$k.rc" ) &
done < <(parse_entries)
wait
if grep -qsE 'error during connect|Cannot connect to the Docker daemon|Is the docker daemon running' "$PROBE_DIR"/*.err; then
  echo "ERROR: Docker became unreachable during the probes; nothing written, ${OUT} left as it was." >&2
  rm -rf "$PROBE_DIR" "$TMP"
  exit 1
fi

count=0
skipped=0
first_tag=""
while IFS=$'\t' read -r os version platform arch tag; do
  [ -n "$tag" ] || continue
  # Not the platform this install targets: skip the entry entirely (do not probe
  # it, do not emit it into versions.yaml).
  if [ "$platform" != "$PLATFORM" ]; then
    echo "==> skipping ${tag} (${platform}) — DOCKER_PLATFORM is ${PLATFORM}" >&2
    skipped=$((skipped + 1))
    continue
  fi
  count=$((count + 1))
  [ -n "$first_tag" ] || first_tag="$tag"

  case "$os" in
    oraclelinux|rhel|centos|rocky|almalinux) probe="$(rhel_probe)" ;;
    ubuntu|debian)                           probe="$(debian_probe)" ;;
    *) echo "WARN: unknown OS family '${os}' for ${tag}; skipping probe" >&2; probe="" ;;
  esac

  echo "==> probing ${tag} (${platform}) for installable versions" >&2

  ps80="" ; ps84="" ; ps97="" ; ps57="" ; pxc80="" ; pxc84="" ; pxc97="" ; psql2="" ; psql3=""
  mdb60="" ; mdb70="" ; mdb80="" ; mdb83=""
  pg13="" ; pg14="" ; pg15="" ; pg16="" ; pg17="" ; pg18="" ; pg19=""
  vk91=""
  orch=""
  md106="" ; md1011="" ; md114="" ; md118="" ; md123="" ; md130="" ; md131="" ; md132=""
  myc80="" ; myc84="" ; myc97=""
  mc60="" ; mc70="" ; mc80="" ; mc82=""
  gd13="" ; gd14="" ; gd15="" ; gd16="" ; gd17="" ; gd18="" ; gd19=""
  pha="" ; gha=""
  ups2="" ; ups3=""
  if [ -n "$probe" ]; then
    k="$(probe_key "$tag")"
    if [ "$(cat "$PROBE_DIR/$k.rc" 2>/dev/null)" = 0 ]; then
      out="$(cat "$PROBE_DIR/$k.out")"
      ps80="$(printf '%s\n' "$out" | section PS80)"
      ps84="$(printf '%s\n' "$out" | section PS84)"
      ps57="$(printf '%s\n' "$out" | section PS57)"
      ps97="$(printf '%s\n' "$out" | section PS97)"
      pxc80="$(printf '%s\n' "$out" | section PXC80)"
      pxc84="$(printf '%s\n' "$out" | section PXC84)"
      pxc97="$(printf '%s\n' "$out" | section PXC97)"
      psql2="$(printf '%s\n' "$out" | section PROXYSQL2)"
      psql3="$(printf '%s\n' "$out" | section PROXYSQL3)"
      mdb60="$(printf '%s\n' "$out" | section PSMDB60)"
      mdb70="$(printf '%s\n' "$out" | section PSMDB70)"
      mdb80="$(printf '%s\n' "$out" | section PSMDB80)"
      mdb83="$(printf '%s\n' "$out" | section PSMDB83)"
      pg13="$(printf '%s\n' "$out" | section PPG13)"
      pg14="$(printf '%s\n' "$out" | section PPG14)"
      pg15="$(printf '%s\n' "$out" | section PPG15)"
      pg16="$(printf '%s\n' "$out" | section PPG16)"
      pg17="$(printf '%s\n' "$out" | section PPG17)"
      pg18="$(printf '%s\n' "$out" | section PPG18)"
      pg19="$(printf '%s\n' "$out" | section PPG19)"
      vk91="$(printf '%s\n' "$out" | section VALKEY91)"
      orch="$(printf '%s\n' "$out" | section ORCH)"
      md106="$(printf '%s\n' "$out" | section MARIADB106)"
      md1011="$(printf '%s\n' "$out" | section MARIADB1011)"
      md114="$(printf '%s\n' "$out" | section MARIADB114)"
      md118="$(printf '%s\n' "$out" | section MARIADB118)"
      md123="$(printf '%s\n' "$out" | section MARIADB123)"
      md130="$(printf '%s\n' "$out" | section MARIADB130)"
      md131="$(printf '%s\n' "$out" | section MARIADB131)"
      md132="$(printf '%s\n' "$out" | section MARIADB132)"
      myc80="$(printf '%s\n' "$out" | section MYSQLCE80)"
      myc84="$(printf '%s\n' "$out" | section MYSQLCE84)"
      myc97="$(printf '%s\n' "$out" | section MYSQLCE97)"
      mc60="$(printf '%s\n' "$out" | section MDB60)"
      mc70="$(printf '%s\n' "$out" | section MDB70)"
      mc80="$(printf '%s\n' "$out" | section MDB80)"
      mc82="$(printf '%s\n' "$out" | section MDB82)"
      gd13="$(printf '%s\n' "$out" | section PGDG13)"
      gd14="$(printf '%s\n' "$out" | section PGDG14)"
      gd15="$(printf '%s\n' "$out" | section PGDG15)"
      gd16="$(printf '%s\n' "$out" | section PGDG16)"
      gd17="$(printf '%s\n' "$out" | section PGDG17)"
      gd18="$(printf '%s\n' "$out" | section PGDG18)"
      gd19="$(printf '%s\n' "$out" | section PGDG19)"
      ups2="$(printf '%s\n' "$out" | section UPSQL2)"
      ups3="$(printf '%s\n' "$out" | section UPSQL3)"
      pha="$(printf '%s\n' "$out" | section PHAPROXY)"
      gha="$(printf '%s\n' "$out" | section PGDGHAPROXY)"
    else
      echo "    FAIL  could not run ${tag} (recording empty version lists)" >&2
    fi
  fi

  n80=$(printf '%s' "$ps80" | grep -c . || true)
  n84=$(printf '%s' "$ps84" | grep -c . || true)
  n57=$(printf '%s' "$ps57" | grep -c . || true)
  px0=$(printf '%s' "$pxc80" | grep -c . || true)
  px4=$(printf '%s' "$pxc84" | grep -c . || true)
  px7=$(printf '%s' "$pxc97" | grep -c . || true)
  pq2=$(printf '%s' "$psql2" | grep -c . || true)
  pq3=$(printf '%s' "$psql3" | grep -c . || true)
  m6=$(printf '%s' "$mdb60" | grep -c . || true)
  m7=$(printf '%s' "$mdb70" | grep -c . || true)
  m8=$(printf '%s' "$mdb80" | grep -c . || true)
  m83=$(printf '%s' "$mdb83" | grep -c . || true)
  g13=$(printf '%s' "$pg13" | grep -c . || true)
  g14=$(printf '%s' "$pg14" | grep -c . || true)
  g15=$(printf '%s' "$pg15" | grep -c . || true)
  g16=$(printf '%s' "$pg16" | grep -c . || true)
  g17=$(printf '%s' "$pg17" | grep -c . || true)
  g18=$(printf '%s' "$pg18" | grep -c . || true)
  g19=$(printf '%s' "$pg19" | grep -c . || true)
  vk9=$(printf '%s' "$vk91" | grep -c . || true)
  orc=$(printf '%s' "$orch" | grep -c . || true)
  d106=$(printf '%s' "$md106" | grep -c . || true)
  d1011=$(printf '%s' "$md1011" | grep -c . || true)
  d114=$(printf '%s' "$md114" | grep -c . || true)
  d118=$(printf '%s' "$md118" | grep -c . || true)
  d123=$(printf '%s' "$md123" | grep -c . || true)
  d130=$(printf '%s' "$md130" | grep -c . || true)
  d131=$(printf '%s' "$md131" | grep -c . || true)
  d132=$(printf '%s' "$md132" | grep -c . || true)
  c80=$(printf '%s' "$myc80" | grep -c . || true)
  c84=$(printf '%s' "$myc84" | grep -c . || true)
  echo "    ps: ${n80}+${n84}+${n57}  pxc: ${px0}+${px4}+${px7}  proxysql: ${pq2}+${pq3}  psmdb: ${m6}+${m7}+${m8}+${m83}  ppg: ${g13}+${g14}+${g15}+${g16}+${g17}+${g18}+${g19}  valkey: ${vk9}  orchestrator: ${orc}" >&2
  cnt() { printf '%s' "$1" | grep -c . || true; }
  echo "    mariadb: ${d106}+${d1011}+${d114}+${d118}+${d123}+${d130}+${d131}+${d132}  mysql_community: ${c80}+${c84}" >&2
  echo "    upstream_proxysql: $(cnt "$ups2")+$(cnt "$ups3")" >&2
  echo "    haproxy: percona $(cnt "$pha")  pgdg $(cnt "$gha")" >&2
  echo "    mongodb_community: $(cnt "$mc60")+$(cnt "$mc70")+$(cnt "$mc80")+$(cnt "$mc82")  pgdg: $(cnt "$gd13")+$(cnt "$gd14")+$(cnt "$gd15")+$(cnt "$gd16")+$(cnt "$gd17")+$(cnt "$gd18")+$(cnt "$gd19")" >&2

  # emit_series <indent-key> <key1> <list1> [<key2> <list2> ...]: emit a major-series
  # map under `key:` with one or more series (e.g. "8.0"/"8.4", "2"/"3", or the three
  # MongoDB series "6.0"/"7.0"/"8.0").
  emit_series() {
    local key="$1"; shift
    echo "    ${key}:"
    while [ "$#" -ge 2 ]; do
      local k="$1" v="$2"; shift 2
      if [ -n "$v" ]; then
        echo "      \"${k}\":"
        while IFS= read -r vv; do [ -n "$vv" ] && echo "        - ${vv}"; done <<<"$v"
      else
        echo "      \"${k}\": []"
      fi
    done
  }

  # emit_group <group> <key> <series...>: emit a product's map when its probe group
  # ran, otherwise carry the recorded map forward unchanged (see carry_section).
  emit_group() {
    local group="$1" key="$2"; shift 2
    if want_probe "$group"; then
      emit_series "$key" "$@"
    elif ! carry_section "$tag" "$key"; then
      emit_series "$key" "$@"   # nothing recorded yet — emit the empty maps
    fi
  }

  # emit_branches <group> <key> <list>: a flat newest-first version list, emitted as a map
  # keyed by release branch (2.8.16 → "2.8"), the shape the app's catalogue parser reads.
  emit_branches() {
    local group="$1" key="$2" list="$3" args=() b
    if ! want_probe "$group"; then
      carry_section "$tag" "$key" || echo "    ${key}: {}"
      return
    fi
    for b in $(printf '%s\n' "$list" | grep . | awk -F. '{print $1"."$2}' | sort -rV -u); do
      args+=("$b" "$(printf '%s\n' "$list" | grep -E "^${b//./\\.}\\.")")
    done
    if [ "${#args[@]}" -eq 0 ]; then
      echo "    ${key}: {}"
    else
      emit_series "$key" "${args[@]}"
    fi
  }

  # emit_spock: the source-built Spock catalog (from SPOCK_MAP), recorded only on
  # Oracle Linux images (Spock compiles on the RHEL toolchain only). Non-OEL images
  # get an empty map so the picker offers Spock exclusively on Oracle Linux.
  emit_spock() {
    echo "    spock:"
    case "$os" in
      oraclelinux|rhel|centos|rocky|almalinux)
        while IFS=$'\t' read -r maj mins; do
          [ -n "$maj" ] || continue
          if [ -n "$mins" ]; then
            echo "      \"${maj}\":"
            local IFS=','; local v
            for v in $mins; do echo "        - ${v}"; done
          else
            echo "      \"${maj}\": []"
          fi
        done <<<"$SPOCK_MAP"
        ;;
    esac
  }

  {
    # os/version/arch identify the image to the app's pickers; tag is what
    # carry_section matches on. base and built_at are build facts and stay in
    # images.yaml — this file is only about what installs on the image.
    echo "  - os: ${os}"
    echo "    version: \"${version}\""
    echo "    platform: ${platform}"
    echo "    arch: ${arch}"
    # Recorded without the release suffix (-v0.0.19, see image_release): the catalog
    # describes the OS image, not one build of it, so a rebuild for a new release
    # leaves this file unchanged.
    echo "    tag: ${tag%-v[0-9]*}"
    emit_group percona  percona_server         "8.0" "$ps80"  "8.4" "$ps84"  "9.7" "$ps97"  "5.7" "$ps57"
    emit_group percona  percona_xtradb_cluster "8.0" "$pxc80" "8.4" "$pxc84" "9.7" "$pxc97"
    emit_group percona  proxysql               "2"   "$psql2" "3"   "$psql3"
    emit_group percona  percona_server_mongodb "6.0" "$mdb60" "7.0" "$mdb70" "8.0" "$mdb80" "8.3" "$mdb83"
    emit_group percona  percona_postgresql     "13" "$pg13" "14" "$pg14" "15" "$pg15" "16" "$pg16" "17" "$pg17" "18" "$pg18" "19" "$pg19"
    emit_group percona  percona_valkey         "9.1" "$vk91"
    emit_group percona  percona_orchestrator   "3"   "$orch"
    emit_group upstream mariadb                "10.6" "$md106" "10.11" "$md1011" "11.4" "$md114" "11.8" "$md118" "12.3" "$md123" "13.0" "$md130" "13.1" "$md131" "13.2" "$md132"
    emit_group upstream mysql_community        "8.0" "$myc80" "8.4" "$myc84" "9.7" "$myc97"
    emit_group upstream mongodb_community      "6.0" "$mc60" "7.0" "$mc70" "8.0" "$mc80" "8.2" "$mc82"
    emit_group upstream pgdg_postgresql        "13" "$gd13" "14" "$gd14" "15" "$gd15" "16" "$gd16" "17" "$gd17" "18" "$gd18" "19" "$gd19"
    emit_group upstream upstream_proxysql      "2"   "$ups2" "3"   "$ups3"
    emit_branches haproxy percona_haproxy "$pha"
    emit_branches haproxy pgdg_haproxy    "$gha"
    emit_spock
  } >>"$TMP"
done < <(parse_entries)

if [ "$count" -eq 0 ]; then
  if [ "$skipped" -gt 0 ]; then
    echo "ERROR: no ${PLATFORM} image entries in ${IMAGES} (skipped ${skipped} on another platform)." >&2
    echo "       Run 'make images' to build them for ${PLATFORM}, or set DOCKER_PLATFORM on the command line." >&2
  else
    echo "ERROR: no image entries found in ${IMAGES}; run 'make images' first." >&2
  fi
  exit 1
fi

# ---- PMM3 minor versions (from the percona/pmm-server registry) ----
echo "==> discovering PMM3 minor versions from ${PMM_REPO}" >&2
pmm_versions="$(pmm_discover)"
pmm_n=$(printf '%s' "$pmm_versions" | grep -c . || true)
# List is newest-first, so the latest is the first line.
pmm_latest="$(printf '%s\n' "$pmm_versions" | head -1)"
echo "    pmm3: ${pmm_n} version(s)${pmm_latest:+, latest ${pmm_latest}}" >&2
{
  echo "# PMM3 (Percona Monitoring and Management) server image versions, discovered"
  echo "# from the ${PMM_REPO} registry. 'default_tag' is the rolling latest-3.x tag"
  echo "# used when no specific minor version is selected. Re-run: make versions"
  echo "pmm:"
  echo "  repository: ${PMM_REPO}"
  echo "  default_tag: \"3\""
  if [ -n "$pmm_latest" ]; then
    echo "  latest: \"${pmm_latest}\""
  else
    echo "  latest: \"\""
  fi
  if [ -n "$pmm_versions" ]; then
    echo "  versions:"
    while IFS= read -r v; do [ -n "$v" ] && echo "    - \"${v}\""; done <<<"$pmm_versions"
  else
    echo "  versions: []"
  fi
} >>"$TMP"

# ---- PDPS repositories (from percona-release, for InnoDB/Group Replication) ----
# The only top-level discovery that talks to the Percona repository, so it honours ONLY
# the same way the per-image product maps do: skipped, the recorded list is reused.
if want_probe percona; then
  echo "==> discovering PDPS repositories from percona-release (${first_tag})" >&2
  pdps_repos="$(pdps_discover "$first_tag")"
else
  pdps_repos="$(awk '/^pdps:/{f=1;next} f && /^  - /{gsub(/^  - "|"$/,""); print; next} f{exit}' "$PREV")"
  echo "==> keeping recorded PDPS repositories (ONLY=${ONLY})" >&2
fi
pdps_n=$(printf '%s' "$pdps_repos" | grep -c . || true)
echo "    pdps: ${pdps_n} repo(s)" >&2
{
  echo "# PDPS (Percona Distribution for MySQL / Percona Server) repositories available"
  echo "# via percona-release — pass a name to 'percona-release enable <repo>'. The repo"
  echo "# determines the Percona Server major/minor series. Re-run: make versions"
  if [ -n "$pdps_repos" ]; then
    echo "pdps:"
    while IFS= read -r r; do [ -n "$r" ] && echo "  - \"${r}\""; done <<<"$pdps_repos"
  else
    echo "pdps: []"
  fi
} >>"$TMP"

# ---- Percona Kubernetes operator versions (from the operator image registries) ----
echo "==> discovering Percona operator versions from Docker Hub" >&2
{
  echo "# Percona Kubernetes operator versions, discovered from the operator image"
  echo "# registries. A K3D cluster node installs an operator from its matching git tag"
  echo "# (deploy/bundle.yaml + deploy/cr.yaml), so these tags are what the K3D frame's"
  echo "# operator picker offers. OS/arch independent. Re-run: make versions"
  echo "operators:"
} >>"$TMP"
op_total=0
for op in $OPERATOR_PRODUCTS; do
  op_repo="$(operator_repo "$op")"
  op_versions="$(operator_discover "$op")"
  op_n=$(printf '%s' "$op_versions" | grep -c . || true)
  op_latest="$(printf '%s\n' "$op_versions" | head -1)"
  op_total=$((op_total + op_n))
  echo "    ${op}: ${op_n} version(s)${op_latest:+, latest ${op_latest}}" >&2
  {
    echo "  ${op}:"
    echo "    repository: ${op_repo}"
    echo "    latest: \"${op_latest}\""
    if [ -n "$op_versions" ]; then
      echo "    versions:"
      while IFS= read -r v; do [ -n "$v" ] && echo "      - \"${v}\""; done <<<"$op_versions"
    else
      echo "    versions: []"
    fi
  } >>"$TMP"
done

# ---- Helm chart versions (from each chart repo's index.yaml) ----
echo "==> discovering Helm chart versions from the chart repositories" >&2
{
  echo "# Helm chart versions, discovered from each chart repository's index.yaml. A K3D"
  echo "# cluster installs these through k3s' bundled helm-controller, so a HelmChart object"
  echo "# pins the *chart* version — which is not the version of the operator it ships (the"
  echo "# cloudnative-pg chart 0.29.0 carries operator 1.30.x). Re-run: make versions"
  echo "charts:"
} >>"$TMP"
chart_total=0
for ch in $CHART_PRODUCTS; do
  ch_url="$(chart_repo_url "$ch")"
  ch_versions="$(chart_versions "$ch_url" "$ch")"
  ch_broken="$(chart_broken "$ch")"
  [ -z "$ch_broken" ] || ch_versions="$(printf '%s\n' "$ch_versions" | grep -vxF "$ch_broken" || true)"
  ch_n=$(printf '%s' "$ch_versions" | grep -c . || true)
  ch_latest="$(printf '%s\n' "$ch_versions" | head -1)"
  chart_total=$((chart_total + ch_n))
  echo "    ${ch}: ${ch_n} version(s)${ch_latest:+, latest ${ch_latest}}" >&2
  {
    echo "  ${ch}:"
    echo "    repository: ${ch_url}"
    echo "    latest: \"${ch_latest}\""
    if [ -n "$ch_versions" ]; then
      echo "    versions:"
      while IFS= read -r v; do [ -n "$v" ] && echo "      - \"${v}\""; done <<<"$ch_versions"
    else
      echo "    versions: []"
    fi
  } >>"$TMP"
done

# PGO's chart is an OCI artifact in Crunchy's own registry, so it is discovered differently
# (pgo_chart_discover) but belongs in the same section: it is still a chart version a HelmChart
# object pins. `repository:` carries the oci:// reference the HelmChart uses as its `chart:`,
# rather than a repo URL — there is no separate chart name to add to it.
echo "==> discovering PGO chart versions from ${CRUNCHY_REGISTRY}" >&2
pgo_versions="$(pgo_chart_discover)"
pgo_n=$(printf '%s' "$pgo_versions" | grep -c . || true)
pgo_latest="$(printf '%s\n' "$pgo_versions" | head -1)"
chart_total=$((chart_total + pgo_n))
echo "    pgo: ${pgo_n} version(s)${pgo_latest:+, latest ${pgo_latest}}" >&2
{
  echo "  pgo:"
  echo "    repository: oci://${CRUNCHY_REGISTRY}/${PGO_CHART_REPO}"
  echo "    latest: \"${pgo_latest}\""
  if [ -n "$pgo_versions" ]; then
    echo "    versions:"
    while IFS= read -r v; do [ -n "$v" ] && echo "      - \"${v}\""; done <<<"$pgo_versions"
  else
    echo "    versions: []"
  fi
} >>"$TMP"

# ---- images a chart-installed operator is pointed at (ghcr.io, not Docker Hub) ----
echo "==> discovering CloudNativePG PostgreSQL image majors from ghcr.io" >&2
cnpg_pg_versions="$(cnpg_pg_discover)"
cnpg_pg_n=$(printf '%s' "$cnpg_pg_versions" | grep -c . || true)
cnpg_pg_latest="$(printf '%s\n' "$cnpg_pg_versions" | head -1)"
echo "    cnpg-postgresql: ${cnpg_pg_n} major(s)${cnpg_pg_latest:+, latest ${cnpg_pg_latest}}" >&2
# The PostgreSQL majors PGO can run, read from the newest chart's own values.yaml. Its
# registry publishes no usable tags/list for the crunchy-postgres image itself, so the chart
# is the only place the supported set is stated — and it is the set spec.postgresVersion takes.
crunchy_pg_versions="$(crunchy_pg_discover "$pgo_latest")"
crunchy_pg_n=$(printf '%s' "$crunchy_pg_versions" | grep -c . || true)
crunchy_pg_latest="$(printf '%s\n' "$crunchy_pg_versions" | head -1)"
echo "    crunchy-postgres: ${crunchy_pg_n} major(s)${crunchy_pg_latest:+, latest ${crunchy_pg_latest}}" >&2
{
  echo "# Container images a chart-installed operator is pointed at, as opposed to the chart"
  echo "# itself. A CloudNativePG Cluster picks its PostgreSQL with spec.imageName; only the"
  echo "# bare major tags are listed, which is what imageName takes (the registry also carries"
  echo "# ~10k minor/patch/distro variants). Re-run: make versions"
  echo "chart_images:"
  echo "  cnpg-postgresql:"
  echo "    repository: ${CNPG_PG_IMAGE}"
  echo "    latest: \"${cnpg_pg_latest}\""
  if [ -n "$cnpg_pg_versions" ]; then
    echo "    versions:"
    while IFS= read -r v; do [ -n "$v" ] && echo "      - \"${v}\""; done <<<"$cnpg_pg_versions"
  else
    echo "    versions: []"
  fi
  echo "  crunchy-postgres:"
  echo "    repository: ${CRUNCHY_REGISTRY}/crunchydata/crunchy-postgres"
  echo "    latest: \"${crunchy_pg_latest}\""
  if [ -n "$crunchy_pg_versions" ]; then
    echo "    versions:"
    while IFS= read -r v; do [ -n "$v" ] && echo "      - \"${v}\""; done <<<"$crunchy_pg_versions"
  else
    echo "    versions: []"
  fi
} >>"$TMP"

# ---- k3s versions (the Kubernetes a K3D cluster runs) ----
echo "==> discovering k3s versions from Docker Hub" >&2
k3s_versions="$(k3s_discover)"
k3s_n=$(printf '%s' "$k3s_versions" | grep -c . || true)
k3s_latest="$(printf '%s\n' "$k3s_versions" | head -1)"
echo "    k3s: ${k3s_n} version(s)${k3s_latest:+, latest ${k3s_latest}}" >&2
{
  echo "# k3s image tags — the Kubernetes version a K3D cluster frame runs. The frame's"
  echo "# picker offers these; \"latest\" means the first entry. Re-run: make versions"
  echo "k3s:"
  echo "  repository: ${K3S_REPO}"
  echo "  latest: \"${k3s_latest}\""
  if [ -n "$k3s_versions" ]; then
    echo "  versions:"
    while IFS= read -r v; do [ -n "$v" ] && echo "    - \"${v}\""; done <<<"$k3s_versions"
  else
    echo "  versions: []"
  fi
} >>"$TMP"

# ---- Kubernetes releases (what a Kubeadm cluster frame installs) ----
echo "==> discovering Kubernetes releases from ${KUBERNETES_REPO}" >&2
kubernetes_versions="$(kubernetes_discover)"
kubernetes_n=$(printf '%s' "$kubernetes_versions" | grep -c . || true)
kubernetes_latest="$(printf '%s\n' "$kubernetes_versions" | head -1)"
echo "    kubernetes: ${kubernetes_n} release(s)${kubernetes_latest:+, latest ${kubernetes_latest}}" >&2
{
  echo "# Kubernetes releases a Kubeadm cluster frame installs from pkgs.k8s.io (newest minor and"
  echo "# the three before it). \"latest\" means the first entry. Re-run: make versions"
  echo "kubernetes:"
  echo "  repository: ${KUBERNETES_REPO}"
  echo "  latest: \"${kubernetes_latest}\""
  if [ -n "$kubernetes_versions" ]; then
    echo "  versions:"
    while IFS= read -r v; do [ -n "$v" ] && echo "    - \"${v}\""; done <<<"$kubernetes_versions"
  else
    echo "  versions: []"
  fi
} >>"$TMP"

mv "$TMP" "$OUT"
[ -n "${PROBE_DIR:-}" ] && rm -rf "$PROBE_DIR"
trap - EXIT

echo "" >&2
echo "==================================================================" >&2
echo "Probed ${count} ${PLATFORM} image(s) + ${pmm_n} PMM3 version(s) + ${op_total} operator version(s) + ${chart_total} chart version(s) + ${cnpg_pg_n} PostgreSQL major(s) + ${k3s_n} k3s version(s) + ${kubernetes_n} Kubernetes release(s) → ${OUT}" >&2
if [ "$skipped" -gt 0 ]; then
  echo "Skipped ${skipped} image(s) not on ${PLATFORM}" >&2
fi
echo "==================================================================" >&2
# The mv above replaces the catalog rather than rewriting it, and a running app's
# single-file bind mount stays on the old one — so its pickers are empty until it restarts.
echo "If DBCanvas is running, restart it so it reads the new catalog:  make restart" >&2
