package main

import (
	"context"
	"fmt"
)

// mariadb_duckdb.go — the DuckDB storage engine on MariaDB nodes: a columnar engine for
// analytical queries, shipped by mariadb.org as a plugin package beside the server
// (mariadb-plugin-duckdb on Debian and Ubuntu, MariaDB-duckdb-engine on EL), at gamma
// maturity. The package drops a duckdb.cnf into the server's config directory that loads
// ha_duckdb.so at startup, so installing it is all a node needs; the default
// plugin_maturity (one level below the server's) lets a gamma plugin load on a stable
// server.
//
// The plugin is built for one server version and requires mariadb-server of exactly that
// version, so it is installed after the server, at the server's own version. The two
// repositories do not keep pace: the apt repository carries a plugin for each server
// release of a series, while the EL repository has, so far, only the first release of
// each series that has one (11.4.13, 11.8.9, 12.3.3, 13.0.2, 13.1.1). A version with no
// plugin fails the install with the versions that have one, rather than with a resolver
// error from dnf.

// mariadbDuckDBMin is the first release of each series with the DuckDB plugin; "" is any
// release of the series. A series not listed (10.6, 10.11) has none.
var mariadbDuckDBMin = map[string]string{
	"11.4": "11.4.13",
	"11.8": "11.8.9",
	"12.3": "12.3.3",
	"13.0": "13.0.2",
	"13.1": "13.1.1",
	"13.2": "",
}

// mariadbDuckDBIssues says why a MariaDB node or cluster cannot have the DuckDB engine:
// its series has no plugin, or the exact version picked is older than the series' first.
func mariadbDuckDBIssues(what, major, version string) []issue {
	major = mariadbMajorOf(major)
	min, ok := mariadbDuckDBMin[major]
	if !ok {
		return []issue{{Level: "error", Message: what + ": the DuckDB engine needs MariaDB 11.4.13, 11.8.9, 12.3.3, 13.0.2, 13.1.1 or a newer release of those series (13.2 included); " + major + " has no DuckDB plugin"}}
	}
	if min != "" && version != "" && compareVersions(version, min) < 0 {
		return []issue{{Level: "error", Message: fmt.Sprintf("%s: the DuckDB engine needs MariaDB %s or newer in the %s series (%s picked)", what, min, major, version)}}
	}
	return nil
}

// mariadbDuckDBInstallRHEL installs MariaDB-duckdb-engine at the installed server's
// version. Its package names its own version the same way the server's does
// (MariaDB-duckdb-engine-11.4.13-1.el9), so the server's VERSION-RELEASE names it.
const mariadbDuckDBInstallRHEL = `set -e
V=$(rpm -q --qf '%{VERSION}' MariaDB-server)
R=$(rpm -q --qf '%{VERSION}-%{RELEASE}' MariaDB-server)
if ! dnf -y -q install "MariaDB-duckdb-engine-$R" >/dev/null 2>&1; then
  HAVE=$(dnf -q repoquery --qf '%{version}' MariaDB-duckdb-engine 2>/dev/null | sort -uV | tr '\n' ' ')
  echo "mariadb.org's repository has no MariaDB-duckdb-engine for MariaDB $V (the plugin needs the server's exact version)."
  if [ -n "$HAVE" ]; then echo "It has the plugin for: $HAVE- set the MariaDB version to one of them."; fi
  exit 1
fi
echo "DuckDB engine installed: MariaDB-duckdb-engine $(rpm -q --qf '%{VERSION}-%{RELEASE}' MariaDB-duckdb-engine)"`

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
  echo "mariadb.org's repository has no mariadb-plugin-duckdb for MariaDB ${UP#*:} (the plugin needs the server's exact version)."
  if [ -n "$HAVE" ]; then echo "It has the plugin for: $HAVE- set the MariaDB version to one of them."; fi
  exit 1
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
mdb_root -N -e "SHOW GLOBAL STATUS LIKE 'Duckdb_version'" 2>/dev/null | awk '{print "DuckDB engine loaded, DuckDB " $2}'`

// mariadbDuckDBCnf caps DuckDB's memory on a node with a memory limit. Left alone, DuckDB
// takes 80% of the physical memory it sees less InnoDB's buffer pool, and in a container
// that is the host's memory, not the container's limit: a large scan would get the server
// killed. Half the limit leaves the rest for InnoDB and the server. loose-, so a server
// whose plugin did not load still starts and the check below says why.
func mariadbDuckDBCnf(memoryGB int) string {
	if memoryGB <= 0 {
		return ""
	}
	return fmt.Sprintf("loose-duckdb-memory-limit=%d\n", int64(memoryGB)<<30/2)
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
