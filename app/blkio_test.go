package main

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The device a disk limit applies to is the one under the daemon's root directory, and only
// that one: a root that is not on this machine (Docker Desktop's VM) is reported by name, not
// answered with whatever disk DBCanvas's own data folder happens to be on.
func TestThrottleDeviceIsTheDaemonRootsOnly(t *testing.T) {
	// A short path: a temp dir under macOS's /var/folders is too long for a Unix socket.
	dir, err := os.MkdirTemp("/tmp", "dbc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("unix socket: %v", err)
	}
	root := filepath.Join(dir, "no-such-docker-root")
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"DockerRootDir":"` + root + `"}`))
	})}
	go srv.Serve(ln)
	defer srv.Close()
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "dbcanvas.db"))

	_, err = NewDocker(sock).resolveThrottleDevice(context.Background())
	if err == nil || !strings.Contains(err.Error(), root) {
		t.Fatalf("err = %v, want it to name the daemon's root %s", err, root)
	}
}
