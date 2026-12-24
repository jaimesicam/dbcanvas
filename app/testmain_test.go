package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestMain keeps the test run out of the user's own folders: a test's data folder is under
// t.TempDir(), whose path is long enough that the control socket and the Lima folder fall back to
// their short folders (/tmp/dbcanvas-<uid>, ~/.dbcanvas-lima). Both point into one folder of this
// run's, under /tmp (on Windows the user's temporary folder) so the paths stay short, removed at
// the end.
func TestMain(m *testing.M) {
	// Started by a test as a stand-in dbcanvas (selfupdate_test.go), not to run tests.
	if role := os.Getenv("DBCANVAS_TEST_ROLE"); role != "" {
		os.Exit(selfUpdateTestRole(role))
	}
	base, err := os.MkdirTemp(shortTempBase(), "dbct")
	if err != nil {
		fmt.Fprintln(os.Stderr, "TestMain:", err)
		os.Exit(1)
	}
	ctlShortDir = func() string { return filepath.Join(base, "s") }
	limaShortRoot = func() string { return filepath.Join(base, "l") }
	// The readers' host cache, and the analysis-client preparations kept beside it, stay out of
	// the source tree.
	coreReaderCacheDir = func() string { return filepath.Join(base, "core-readers") }
	code := m.Run()
	os.RemoveAll(base)
	os.Exit(code)
}

// shortTempBase is where a test makes folders whose paths must stay short enough for a socket:
// /tmp, as the real short folder is (t.TempDir() on macOS is too long), or on Windows, which has
// no /tmp, the user's temporary folder.
func shortTempBase() string {
	if runtime.GOOS == "windows" {
		return os.TempDir()
	}
	return "/tmp"
}
