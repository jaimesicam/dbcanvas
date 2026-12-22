package main

import (
	"context"
	"fmt"
	"strings"
)

// mariadb_duckdb.go — the DuckDB storage engine on MariaDB nodes: a columnar engine for
// analytical queries, shipped by mariadb.org as a plugin package beside the server.
//
// Two generations of the package sit in the same per-series repositories:
//
//   - gamma builds, made with the server and only for the first release of each series that
//     has one (11.4.13, 11.8.9, 12.3.3, 13.0.2, 13.1.1): MariaDB-duckdb-engine on EL (EL8, 9
//     and 10), mariadb-plugin-duckdb on Debian and Ubuntu;
//   - the stable plugin (2.0.1), built separately and published for 11.4.14, 11.8.10, 12.3.4,
//     13.1.2 and 13.2.1 on: MariaDB-plugin-duckdb on EL9 and EL10 only, versioned
//     <server>_<plugin> (12.3.4_2.0.1-1.el9), and mariadb-plugin-duckdb on Debian and Ubuntu,
//     versioned 1:<server>-<plugin>+maria~… . EL8 has no stable build.
//
// Either one requires mariadb-server of exactly the version it was built for, so it is
// installed after the server, at the server's own version; and when the version is left to
// "newest", the server install itself picks the newest release that has a plugin
// (mariadbDuckDBPickRHEL/Debian), since the plugin can trail the server by a release.
//
// The package drops a duckdb.cnf that loads ha_duckdb.so at startup (and sets
// plugin-maturity=gamma for the stable build), and also turns on duckdb-allow-run-in-duckdb,
// which gives any SUPER account DuckDB's file and network access through run_in_duckdb().
// zz-dbcanvas.cnf is read after it and turns that off again unless the node asks for it.

// mariadbDuckDBGamma is the one release of each series with a gamma build.
var mariadbDuckDBGamma = map[string]string{
	"11.4": "11.4.13",
	"11.8": "11.8.9",
	"12.3": "12.3.3",
	"13.0": "13.0.2",
	"13.1": "13.1.1",
}

// mariadbDuckDBStable is the first release of each series with the stable plugin. A series in
// neither table (10.6, 10.11) has no DuckDB plugin.
var mariadbDuckDBStable = map[string]string{
	"11.4": "11.4.14",
	"11.8": "11.8.10",
	"12.3": "12.3.4",
	"13.1": "13.1.2",
	"13.2": "13.2.1",
}

// mariadbDuckDBList names the versions with a plugin, for the messages.
const mariadbDuckDBList = "11.4.13, 11.8.9, 12.3.3, 13.0.2 and 13.1.1 (gamma), or 11.4.14, 11.8.10, 12.3.4, 13.1.2, 13.2.1 and newer releases of those series (stable)"

// mariadbDuckDBBuild says which plugin a MariaDB version gets on an OS: "stable", "gamma", or
// "" with the reason there is none. version "" is the newest release of the series that has a
// plugin, which is what the server install picks.
func mariadbDuckDBBuild(major, version, os, osVersion string) (build, why string) {
	major = mariadbMajorOf(major)
	gamma, hasGamma := mariadbDuckDBGamma[major]
	stable, hasStable := mariadbDuckDBStable[major]
	if !isDebianOS(os) && osVersion == "8" {
		hasStable = false // the stable plugin is built for EL9 and EL10 only
	}
	switch {
	case !hasGamma && !hasStable:
		if _, ok := mariadbDuckDBStable[major]; ok {
			return "", "the DuckDB plugin for " + major + " is built for EL9 and EL10, not EL8"
		}
		return "", "the DuckDB engine needs " + mariadbDuckDBList + "; " + major + " has no DuckDB plugin"
	case version == "" && hasStable:
		return "stable", ""
	case version == "":
		return "gamma", ""
	case hasStable && compareVersions(version, stable) >= 0:
		return "stable", ""
	case hasGamma && version == gamma:
		return "gamma", ""
	}
	var have []string
	if hasGamma {
		have = append(have, gamma)
	}
	if hasStable {
		have = append(have, stable+" or newer")
	}
	where := ""
	if !isDebianOS(os) && osVersion == "8" {
		where = " on EL8"
	}
	return "", fmt.Sprintf("the DuckDB plugin for the %s series%s exists for %s only (%s picked)", major, where, strings.Join(have, " and "), version)
}

// mariadbDuckDBIssues says why a MariaDB node or cluster cannot have the DuckDB engine, or
// what it will get: a gamma build is a warning, and run_in_duckdb needs the stable plugin.
func mariadbDuckDBIssues(what, major, version, os, osVersion string, runInDuckDB bool) []issue {
	build, why := mariadbDuckDBBuild(major, version, os, osVersion)
	if build == "" {
		return []issue{{Level: "error", Message: what + ": " + why}}
	}
	if build == "stable" {
		return nil
	}
	if runInDuckDB {
		return []issue{{Level: "error", Message: what + ": run_in_duckdb() needs the stable DuckDB plugin (" +
			"11.4.14, 11.8.10, 12.3.4, 13.1.2, 13.2.1 or newer, not on EL8); this version gets the gamma build"}}
	}
	return []issue{{Level: "warning", Message: what + ": this version gets the gamma build of the DuckDB plugin; " +
		"the stable plugin starts at 11.4.14, 11.8.10, 12.3.4, 13.1.2 and 13.2.1 (EL9, EL10, Debian and Ubuntu)"}}
}

// mariadbDuckDBPickRHEL runs before the server install on EL when the node has DuckDB and no
// exact version: it sets VER to the newest server release that has a plugin, from either
// package, so a plugin that trails the server does not leave the node without one.
const mariadbDuckDBPickRHEL = `if [ "${DUCKDB:-}" = 1 ] && [ -z "$VER" ]; then
  SV=$(dnf -q repoquery --repo dbcanvas-mariadb --qf '%{version}' MariaDB-server 2>/dev/null | sort -uV | tail -1)
  if [ -z "$SV" ]; then
    echo "could not read mariadb.org's MariaDB $MAJOR repository to find the DuckDB plugin's version"
    exit 1
  fi
  DV=$( { dnf -q repoquery --repo dbcanvas-mariadb --qf '%{version}' MariaDB-plugin-duckdb 2>/dev/null | sed 's/_.*//'
          dnf -q repoquery --repo dbcanvas-mariadb --qf '%{version}' MariaDB-duckdb-engine 2>/dev/null; } | sort -uV | tail -1)
  if [ -z "$DV" ]; then
    echo "mariadb.org's MariaDB $MAJOR repository for this OS has no DuckDB plugin."
    exit 78 # stepNoRetry
  fi
  [ "$DV" != "$SV" ] && echo "note: the DuckDB plugin is built up to MariaDB $DV (the repository has $SV) — installing $DV"
  VER=$DV
fi
`

// mariadbDuckDBInstallRHEL installs the plugin at the installed server's version: the stable
// MariaDB-plugin-duckdb (<server>_<plugin>, newest plugin release) when there is one, else the
// gamma MariaDB-duckdb-engine, which carries the server's own VERSION-RELEASE.
const mariadbDuckDBInstallRHEL = `set -e
V=$(rpm -q --qf '%{VERSION}' MariaDB-server)
R=$(rpm -q --qf '%{VERSION}-%{RELEASE}' MariaDB-server)
P=$(dnf -q repoquery --qf '%{name}-%{version}-%{release}' "MariaDB-plugin-duckdb-${V}_*" 2>/dev/null | sort -V | tail -1)
[ -n "$P" ] || P=$(dnf -q repoquery --qf '%{name}-%{version}-%{release}' "MariaDB-duckdb-engine-$R" 2>/dev/null | tail -1)
# The installed server matches a plain repoquery too, so the repository is asked by name.
if [ -z "$P" ] && [ -z "$(dnf -q repoquery --repo dbcanvas-mariadb --qf '%{version}' "MariaDB-server-$V" 2>/dev/null)" ]; then
  echo "could not read mariadb.org's repository to find the DuckDB plugin for MariaDB $V"
  exit 1
fi
if [ -z "$P" ]; then
  HAVE=$( { dnf -q repoquery --qf '%{version}' MariaDB-plugin-duckdb 2>/dev/null | sed 's/_.*//'
            dnf -q repoquery --qf '%{version}' MariaDB-duckdb-engine 2>/dev/null; } | sort -uV | tr '\n' ' ')
  # A list that has this version means the lookup above failed on the way, not that the
  # plugin is missing: another attempt is worth it.
  case " $HAVE " in *" $V "*) echo "the DuckDB plugin for MariaDB $V is listed but could not be read from the repository"; exit 1 ;; esac
  echo "No DuckDB plugin for MariaDB $V in mariadb.org's repository (it must match the server's exact version)."
  if [ -n "$HAVE" ]; then echo "It has the plugin for: $HAVE- set the MariaDB version to one of them."; fi
  exit 78 # stepNoRetry
fi
dnf -y -q install "$P" >/dev/null
echo "DuckDB engine installed: $(rpm -q MariaDB-plugin-duckdb MariaDB-duckdb-engine 2>/dev/null | grep -v 'not installed')"`

// mariadbDuckDBPickDebian is mariadbDuckDBPickRHEL for apt: the server part of the plugin's
// versions (1:12.3.4-2.0.1+maria~ubu2404 is server 12.3.4) names the release to install.
const mariadbDuckDBPickDebian = `if [ "${DUCKDB:-}" = 1 ] && [ -z "$VER" ]; then
  SV=$(apt-cache madison mariadb-server 2>/dev/null | awk -F'|' '$2 ~ /maria/ {gsub(/ /,"",$2); sub(/^[0-9]+:/,"",$2); sub(/[-+].*/,"",$2); print $2}' | sort -uV | tail -1)
  if [ -z "$SV" ]; then
    echo "could not read mariadb.org's MariaDB $MAJOR repository to find the DuckDB plugin's version"
    exit 1
  fi
  DV=$(apt-cache madison mariadb-plugin-duckdb 2>/dev/null | awk -F'|' '{gsub(/ /,"",$2); sub(/^[0-9]+:/,"",$2); sub(/[-+].*/,"",$2); print $2}' | sort -uV | tail -1)
  if [ -z "$DV" ]; then
    echo "mariadb.org's MariaDB $MAJOR repository for this OS has no DuckDB plugin."
    exit 78 # stepNoRetry
  fi
  [ "$DV" != "$SV" ] && echo "note: the DuckDB plugin is built up to MariaDB $DV (the repository has $SV) — installing $DV"
  VER=$DV
fi
`

// mariadbDuckDBInstallDebian installs mariadb-plugin-duckdb for the installed server. Its
// versions carry the plugin's own release after the server's (1:11.4.14-2.0.1+maria~ubu2404
// for server 1:11.4.14+maria~ubu2404), so the newest whose server part matches is chosen.
const mariadbDuckDBInstallDebian = `set -e
export DEBIAN_FRONTEND=noninteractive
SV=$(dpkg-query -W -f '${Version}' mariadb-server)
UP=${SV%%+*}
PV=$(apt-cache madison mariadb-plugin-duckdb 2>/dev/null | awk -F'|' -v up="$UP" '{gsub(/ /,"",$2)} index($2, up "-")==1 || index($2, up "+")==1 {print $2; exit}')
if [ -z "$PV" ]; then
  HAVE=$(apt-cache madison mariadb-plugin-duckdb 2>/dev/null | awk -F'|' '{gsub(/ /,"",$2); sub(/^[0-9]+:/,"",$2); sub(/[-+].*/,"",$2); print $2}' | sort -uV | tr '\n' ' ')
  case " $HAVE " in *" ${UP#*:} "*) echo "the DuckDB plugin for MariaDB ${UP#*:} is listed but could not be read from the repository"; exit 1 ;; esac
  echo "No DuckDB plugin for MariaDB ${UP#*:} in mariadb.org's repository (it must match the server's exact version)."
  if [ -n "$HAVE" ]; then echo "It has the plugin for: $HAVE- set the MariaDB version to one of them."; fi
  exit 78 # stepNoRetry
fi
apt-get install -y -qq "mariadb-plugin-duckdb=$PV" >/dev/null
echo "DuckDB engine installed: mariadb-plugin-duckdb $PV"`

// mariadbDuckDBCheck confirms the running server loaded the engine. A plugin that is
// installed but did not load (plugin_maturity raised to stable, a missing library) is
// only in the error log, so its last lines are quoted.
const mariadbDuckDBCheck = mdbRootClient + `
S=$(mdb_root -N -e "SELECT SUPPORT FROM information_schema.ENGINES WHERE ENGINE='DUCKDB'" 2>&1 || true)
if [ "$S" != "YES" ] && [ "$S" != "DEFAULT" ]; then
  echo "the DuckDB engine did not load (SHOW ENGINES: ${S:-no DUCKDB row})"
  [ -f "$LOGERR" ] && grep -i duckdb "$LOGERR" | tail -5
  exit 1
fi
mdb_root -N -e "SHOW GLOBAL STATUS LIKE 'Duckdb_version'" 2>/dev/null | awk '{print "DuckDB engine loaded, DuckDB " $2}'
mdb_root -N -e "SHOW GLOBAL VARIABLES LIKE 'duckdb_allow_run_in_duckdb'" 2>/dev/null | awk '{print "run_in_duckdb() allowed: " $2}'`

// mariadbDuckDBCnf is the DuckDB part of zz-dbcanvas.cnf, which is read after the package's
// duckdb.cnf and so overrides it:
//
//   - duckdb_allow_run_in_duckdb is OFF unless the node asks for it. The package turns it on,
//     and with it any SUPER account reaches DuckDB's file and network access.
//   - binlog_row_image=FULL, the server's default, written out because row-based replication
//     into DuckDB tables needs it: a replica refuses a partial-image UPDATE event.
//   - On a node with a memory limit, DuckDB's memory is capped at half of it. Left alone,
//     DuckDB takes 80% of the physical memory it sees less InnoDB's buffer pool, and in a
//     container that is the host's memory, not the container's limit: a large scan would get
//     the server killed. Half leaves the rest for InnoDB and the server.
//
// loose-, so a server whose plugin did not load still starts and the check below says why.
func mariadbDuckDBCnf(memoryGB int, runInDuckDB bool) string {
	cnf := "loose-duckdb-allow-run-in-duckdb=OFF\n"
	if runInDuckDB {
		cnf = "loose-duckdb-allow-run-in-duckdb=ON\n"
	}
	cnf += "binlog_row_image=FULL\n"
	if memoryGB > 0 {
		cnf += fmt.Sprintf("loose-duckdb-memory-limit=%d\n", int64(memoryGB)<<30/2)
	}
	return cnf
}

// installMariaDBDuckDB installs the plugin package on a node whose server is installed.
func (a *App) installMariaDBDuckDB(ctx context.Context, containerID, os string, logln func(string)) error {
	script := mariadbDuckDBInstallRHEL
	if isDebianOS(os) {
		script = mariadbDuckDBInstallDebian
	}
	if err := a.runStep(ctx, containerID, script, nil, logln); err != nil {
		return fmt.Errorf("install the DuckDB engine: %v", err)
	}
	return nil
}

// checkMariaDBDuckDB confirms the started server has the engine.
func (a *App) checkMariaDBDuckDB(ctx context.Context, containerID, os, rootPW string, logln func(string)) error {
	env := []string{"ROOT_PW=" + rootPW, "LOGERR=" + mariadbLogError(os)}
	if err := a.runStep(ctx, containerID, mariadbDuckDBCheck, env, logln); err != nil {
		return fmt.Errorf("check the DuckDB engine: %v", err)
	}
	return nil
}
