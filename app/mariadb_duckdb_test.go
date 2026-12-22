package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A version has the gamma build at its series' first release, the stable plugin from the
// stable release on (not on EL8), and nothing in between or before.
func TestMariaDBDuckDBIssues(t *testing.T) {
	for _, c := range []struct {
		major, version, os, osv string
		run                     bool
		level, wants            string // level "" = no issue
	}{
		{"11.4", "", "oraclelinux", "9", false, "", ""},
		{"11.4", "11.4.14", "oraclelinux", "9", false, "", ""},
		{"11.4", "11.4.15", "ubuntu", "24.04", true, "", ""},
		{"12.3", "", "oraclelinux", "9", true, "", ""},
		{"13.2", "", "oraclelinux", "10", false, "", ""},
		{"13.2", "13.2.1", "ubuntu", "24.04", false, "", ""},
		{"13.1", "13.1.2", "oraclelinux", "9", false, "", ""},
		{"11.4", "11.4.13", "oraclelinux", "9", false, "warning", "gamma build"},
		{"13.0", "", "ubuntu", "24.04", false, "warning", "gamma build"},
		{"11.8", "", "oraclelinux", "8", false, "warning", "gamma build"},
		{"11.4", "11.4.13", "oraclelinux", "9", true, "error", "run_in_duckdb() needs the stable"},
		{"12.3", "", "oraclelinux", "8", true, "error", "run_in_duckdb() needs the stable"},
		{"11.4", "11.4.14", "oraclelinux", "8", false, "error", "exists for 11.4.13 only"},
		{"13.2", "", "oraclelinux", "8", false, "error", "EL9 and EL10, not EL8"},
		{"11.4", "11.4.9", "oraclelinux", "9", false, "error", "exists for 11.4.13 and 11.4.14 or newer only (11.4.9 picked)"},
		{"11.8", "11.8.8", "ubuntu", "22.04", false, "error", "11.8.9 and 11.8.10 or newer"},
		{"13.0", "13.0.1", "oraclelinux", "9", false, "error", "13.0.2 only"},
		{"13.0", "13.0.3", "oraclelinux", "9", false, "error", "13.0.2 only"},
		{"13.2", "13.2.0", "oraclelinux", "9", false, "error", "13.2.1 or newer only"},
		{"10.11", "", "oraclelinux", "9", false, "error", "10.11 has no DuckDB plugin"},
		{"10.6", "10.6.20", "ubuntu", "24.04", false, "error", "10.6 has no DuckDB plugin"},
	} {
		got := mariadbDuckDBIssues("MariaDB node m1", c.major, c.version, c.os, c.osv, c.run)
		if c.level == "" {
			if len(got) != 0 {
				t.Errorf("%s %s %s%s: unexpected %v", c.major, c.version, c.os, c.osv, got)
			}
			continue
		}
		if len(got) != 1 || got[0].Level != c.level || !strings.Contains(got[0].Message, c.wants) {
			t.Errorf("%s %s %s%s run=%v: got %v, want a %s containing %q", c.major, c.version, c.os, c.osv, c.run, got, c.level, c.wants)
		}
	}
}

// duckdb=true reaches the node or the frame; a kind that is not MariaDB refuses it.
func TestComposeDuckDB(t *testing.T) {
	// The shared fixture has no MariaDB; this one adds a series to its EL9 image.
	yaml := strings.Replace(composeVersionsYAML, "    mysql_community:\n", "    mariadb:\n      \"11.8\":\n        - 11.8.9\n    mysql_community:\n", 1)
	path := filepath.Join(t.TempDir(), "versions.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VERSIONS_FILE", path)
	t.Setenv("IMAGES_FILE", path)
	t.Setenv("DOCKER_PLATFORM", "linux/amd64")
	doc, _, _, _ := composeBuild(t, composeSpec{Name: "d", Nodes: []composeNodeSpec{
		{Kind: "mariadb", DuckDB: true, DuckDBRun: true},
		{Kind: "mariadb-repl", Count: 2, DuckDB: true},
		{Kind: "mariadb-galera", Count: 3, DuckDB: true},
	}})
	if n := nodesOfType(doc, "mariadb"); len(n) != 1 || !n[0].DuckDB || !n[0].DuckDBRunInDuckDB {
		t.Errorf("standalone: %+v", n)
	}
	frames := 0
	for _, f := range doc.Frames {
		if f.Type == "mariadbrepl" || f.Type == "mariadbgalera" {
			frames++
			if !f.DuckDB {
				t.Errorf("%s frame %s has no duckdb", f.Type, f.Label)
			}
		}
	}
	if frames != 2 {
		t.Errorf("frames: %d, want 2", frames)
	}
	if _, _, _, _, err := buildCompose(composeSpec{Name: "x", Nodes: []composeNodeSpec{{Kind: "ps", DuckDB: true}}}); err == nil || !strings.Contains(err.Error(), `"duckdb"`) {
		t.Errorf("ps duckdb: err=%v, want a refusal naming duckdb", err)
	}
}

// zz-dbcanvas.cnf turns run_in_duckdb off unless asked, keeps full row images for
// replication, and caps DuckDB at half a node's memory limit.
func TestMariaDBDuckDBCnf(t *testing.T) {
	if got, want := mariadbDuckDBCnf(0, false), "loose-duckdb-allow-run-in-duckdb=OFF\nbinlog_row_image=FULL\n"; got != want {
		t.Errorf("no limit: %q, want %q", got, want)
	}
	if got, want := mariadbDuckDBCnf(4, true), "loose-duckdb-allow-run-in-duckdb=ON\nbinlog_row_image=FULL\nloose-duckdb-memory-limit=2147483648\n"; got != want {
		t.Errorf("4 GiB, run_in_duckdb: %q, want %q", got, want)
	}
}

// The EL scripts know both package names: the stable MariaDB-plugin-duckdb (<server>_<plugin>)
// and the gamma MariaDB-duckdb-engine; a missing plugin ends the step without retries.
func TestMariaDBDuckDBScripts(t *testing.T) {
	for name, script := range map[string]string{
		"pick rhel": mariadbDuckDBPickRHEL, "install rhel": mariadbDuckDBInstallRHEL,
	} {
		for _, want := range []string{"MariaDB-plugin-duckdb", "MariaDB-duckdb-engine", "exit 78"} {
			if !strings.Contains(script, want) {
				t.Errorf("%s: no %q", name, want)
			}
		}
	}
	if !strings.Contains(mariadbDuckDBInstallRHEL, `"MariaDB-plugin-duckdb-${V}_*"`) {
		t.Error("install rhel: the stable package is not matched by the server's version")
	}
	for name, script := range map[string]string{"pick debian": mariadbDuckDBPickDebian, "install debian": mariadbDuckDBInstallDebian} {
		if !strings.Contains(script, "mariadb-plugin-duckdb") || !strings.Contains(script, "exit 78") {
			t.Errorf("%s: package or exit 78 missing", name)
		}
	}
	if !strings.Contains(mariadbInstallRHEL, mariadbDuckDBPickRHEL+"pin_install") || !strings.Contains(mariadbInstallDebian, mariadbDuckDBPickDebian+"pin_install") {
		t.Error("the server install does not pick the DuckDB version before pin_install")
	}
	if !strings.Contains(mariadbDuckDBInstallRHEL, `--repo dbcanvas-mariadb --qf '%{version}' "MariaDB-server-$V"`) {
		t.Error("install rhel: the repository check would also match the installed server")
	}
	for name, script := range map[string]string{"rhel": mariadbDuckDBInstallRHEL, "debian": mariadbDuckDBInstallDebian} {
		if !strings.Contains(script, "is listed but could not be read") {
			t.Errorf("%s: a plugin that is listed for the server's version would not be retried", name)
		}
	}
	if stepNoRetry != 78 {
		t.Errorf("stepNoRetry = %d; the scripts exit 78", stepNoRetry)
	}
}
