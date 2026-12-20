//go:build !windows

package main

import (
	"os"
	"strings"
	"testing"
)

// The short folder is shared ground: a link, or one open to others, is refused by both sides.
func TestCtlSocketShortFolderMustBeOurs(t *testing.T) {
	short := shortSocketDir(t)
	dir := deepDataDir(t)

	os.Mkdir(short, 0o755)
	if _, err := listenCtlSocket(dir); err == nil || !strings.Contains(err.Error(), "open to other users") {
		t.Errorf("an open folder: %v", err)
	}
	if ctlReachable(dir) {
		t.Error("the command line used an open folder")
	}
	os.Remove(short)

	elsewhere := t.TempDir()
	os.Chmod(elsewhere, 0o700)
	if err := os.Symlink(elsewhere, short); err != nil {
		t.Fatal(err)
	}
	if _, err := listenCtlSocket(dir); err == nil || !strings.Contains(err.Error(), "not a folder") {
		t.Errorf("a link: %v", err)
	}
	if _, err := (ctl{c: ctlClient(dir)}).raw("GET", "/api/stacks", nil); err == nil || !strings.Contains(err.Error(), "not a folder") {
		t.Errorf("the client over a link: %v", err)
	}
}
