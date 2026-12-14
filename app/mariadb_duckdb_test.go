package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The DuckDB plugin exists from one release of each series on, and not at all before 11.4.
func TestMariaDBDuckDBIssues(t *testing.T) {
	for _, c := range []struct {
		major, version string
		wants          string // "" = allowed
	}{
		{"11.4", "", ""},
		{"11.4", "11.4.13", ""},
		{"11.4", "11.4.14", ""},
		{"11.4", "11.4.9", "11.4.13 or newer"},
		{"11.8", "11.8.8", "11.8.9 or newer"},
		{"11.8", "11.8.10", ""},
		{"12.3", "12.3.2", "12.3.3 or newer"},
		{"13.0", "13.0.1", "13.0.2 or newer"},
		{"13.1", "13.1.1", ""},
		{"13.2", "13.2.1", ""},
		{"10.11", "", "10.11 has no DuckDB plugin"},
		{"10.6", "10.6.20", "10.6 has no DuckDB plugin"},
	} {
		got := mariadbDuckDBIssues("MariaDB node m1", c.major, c.version)
		if c.wants == "" {
			if len(got) != 0 {
				t.Errorf("%s %s: unexpected %v", c.major, c.version, got)
			}
			continue
		}
		if len(got) != 1 || got[0].Level != "error" || !strings.Contains(got[0].Message, c.wants) {
			t.Errorf("%s %s: got %v, want an error containing %q", c.major, c.version, got, c.wants)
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
		{Kind: "mariadb", DuckDB: true},
		{Kind: "mariadb-repl", Count: 2, DuckDB: true},
		{Kind: "mariadb-galera", Count: 3, DuckDB: true},
	}})
	if n := nodesOfType(doc, "mariadb"); len(n) != 1 || !n[0].DuckDB {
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

// A node with a memory limit caps DuckDB at half of it; a node without one leaves DuckDB's
// own default.
func TestMariaDBDuckDBCnf(t *testing.T) {
	if got := mariadbDuckDBCnf(0); got != "" {
		t.Errorf("no limit: %q", got)
	}
	if got := mariadbDuckDBCnf(4); got != "loose-duckdb-memory-limit=2147483648\n" {
		t.Errorf("4 GiB: %q", got)
	}
}
