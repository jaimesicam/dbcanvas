package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestMain keeps the test run out of the user's own folders: a test's data folder is under
// t.TempDir(), whose path is long enough that the control socket and the Lima folder fall back to
// their short folders (/tmp/dbcanvas-<uid>, ~/.dbcanvas-lima). Both point into one folder of this
// run's, under /tmp so the paths stay short, removed at the end.
func TestMain(m *testing.M) {
	base, err := os.MkdirTemp("/tmp", "dbct")
	if err != nil {
		fmt.Fprintln(os.Stderr, "TestMain:", err)
		os.Exit(1)
	}
	ctlShortDir = func() string { return filepath.Join(base, "s") }
	limaShortRoot = func() string { return filepath.Join(base, "l") }
	code := m.Run()
	os.RemoveAll(base)
	os.Exit(code)
}
