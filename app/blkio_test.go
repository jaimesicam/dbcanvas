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
// that one: when the root is not on this machine and the lookup on the daemon's machine fails
// too, the root is reported by name, not answered with whatever disk DBCanvas's own data
// folder happens to be on.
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

	d := NewDocker(sock)
	_, err = d.resolveThrottleDevice(context.Background(), "helper:image")
	if err == nil || !strings.Contains(err.Error(), root) {
		t.Fatalf("err = %v, want it to name the daemon's root %s", err, root)
	}
	if d.throttleOK {
		t.Fatal("a failed lookup was kept")
	}
}

// The lookup on the daemon's machine answers "<path> <major> <minor>"; anything else is an
// error, never a device with zero numbers.
func TestParseProbedDevice(t *testing.T) {
	dev, err := parseProbedDevice("/dev/vda 253 0\n")
	if err != nil || dev != (throttleDevice{Path: "/dev/vda", Major: 253, Minor: 0}) {
		t.Fatalf("got %+v, %v", dev, err)
	}
	for _, bad := range []string{"", "/dev/vda", "vda 253 0", "/dev/vda x 0", "/dev/vda 253 y", "/dev/vda 253 0 extra"} {
		if _, err := parseProbedDevice(bad); err == nil {
			t.Errorf("parseProbedDevice(%q) = nil error", bad)
		}
	}
}
