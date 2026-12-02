package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// shortSocketDir points the short socket folder at a fresh folder of the test's, so no test
// touches the real /tmp/dbcanvas-<uid>.
func shortSocketDir(t *testing.T) string {
	t.Helper()
	// Under /tmp, as the real one is: t.TempDir() on macOS is too long a path for a socket.
	base, err := os.MkdirTemp("/tmp", "dbct")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	d := filepath.Join(base, "s")
	old := ctlShortDir
	ctlShortDir = func() string { return d }
	t.Cleanup(func() { ctlShortDir = old })
	return d
}

// A data folder deep enough that dbcanvas.sock in it would be too long for a Unix socket.
func deepDataDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), strings.Repeat("a-rather-long-folder-name/", 4))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestCtlSocketPathShortStaysLongMoves(t *testing.T) {
	short := shortSocketDir(t)
	if got := ctlSocketPath("/home/u/.dbcanvas"); got != "/home/u/.dbcanvas/dbcanvas.sock" {
		t.Errorf("a short data folder keeps its socket: %s", got)
	}
	a, b := deepDataDir(t), deepDataDir(t)
	pa, pb := ctlSocketPath(a), ctlSocketPath(b)
	if filepath.Dir(pa) != short || len(pa) > ctlSocketMax {
		t.Errorf("a long data folder's socket: %s", pa)
	}
	if pa == pb {
		t.Error("two data folders share a socket")
	}
	if ctlSocketPath(a) != pa {
		t.Error("the path is not the same each time")
	}
}

// The service listens where the command line looks, from a data folder whose own socket path
// would be too long.
func TestCtlSocketFromADeepDataFolder(t *testing.T) {
	short := shortSocketDir(t)
	dir := deepDataDir(t)
	l, err := listenCtlSocket(dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("[]")) })}
	go srv.Serve(l)
	defer srv.Close()
	if fi, err := os.Stat(short); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("the short folder: %v %v", fi, err)
	}
	if !ctlReachable(dir) {
		t.Fatal("the command line does not reach the service")
	}
	if b, err := (ctl{c: ctlClient(dir)}).raw("GET", "/api/stacks", nil); err != nil || string(b) != "[]" {
		t.Errorf("a request over the socket: %q %v", b, err)
	}
}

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
