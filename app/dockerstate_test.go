package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A socket that is not there is "Docker is not running", with the endpoint and how to start
// it; an error that is not about nothing listening is left as it was.
func TestDockerDownErr(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "docker.sock")
	_, err := dialDocker(context.Background(), sock)
	if !isDockerDown(err) {
		t.Fatalf("a missing socket: %v, want errDockerDown", err)
	}
	if msg := err.Error(); !strings.Contains(msg, "Docker is not running") || !strings.Contains(msg, sock) || !strings.Contains(msg, capitalize(dockerHint())) {
		t.Errorf("message: %s", msg)
	}
	other := errors.New("permission denied")
	if got := dockerDownErr(sock, other); got != other {
		t.Errorf("permission denied wrapped: %v", got)
	}
	if dockerDownErr(sock, nil) != nil {
		t.Error("no error became one")
	}
}

// fakeDockerAt serves /_ping on a Unix socket at sock until the test ends or stop is called.
func fakeDockerAt(t *testing.T, sock string) (stop func()) {
	t.Helper()
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("OK"))
	})}
	go srv.Serve(l)
	stop = func() { srv.Close(); os.Remove(sock) }
	t.Cleanup(stop)
	return stop
}

// Docker found down, then up, then down again: each change is one, and is in the bell; the
// first answer is not a change.
func TestCheckDockerTransitions(t *testing.T) {
	base, err := os.MkdirTemp(shortTempBase(), "dbct")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	sock := filepath.Join(base, "d.sock")
	a := newTestApp(t)
	a.docker = NewDocker(sock)
	ctx := context.Background()

	h, changed := a.checkDocker(ctx)
	if h.Up || changed || h.Endpoint != sock || h.Hint == "" || h.Since == "" {
		t.Fatalf("first check, nothing there: %+v changed=%v", h, changed)
	}
	stop := fakeDockerAt(t, sock)
	if h, changed = a.checkDocker(ctx); !h.Up || !changed || h.Message != "" {
		t.Fatalf("Docker started: %+v changed=%v", h, changed)
	}
	if _, changed = a.checkDocker(ctx); changed {
		t.Error("still up counted as a change")
	}
	a.notifyDockerChange(h)
	stop()
	h, changed = a.checkDocker(ctx)
	if h.Up || !changed || !strings.Contains(h.Message, "Docker is not running") {
		t.Fatalf("Docker stopped: %+v changed=%v", h, changed)
	}
	a.notifyDockerChange(h)
	if got := a.dockerState(ctx); got.Up || got.CheckedAt == "" {
		t.Errorf("dockerState: %+v", got)
	}
	ns, err := a.store.ListNotifications(10)
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, n := range ns {
		types = append(types, n.Type)
	}
	if got := strings.Join(types, ","); !strings.Contains(got, "docker.down") || !strings.Contains(got, "docker.up") {
		t.Errorf("notifications: %s", got)
	}
}

// The command line stops a command that needs Docker with how to start it, and goes on when
// Docker answers or when the service cannot say.
func TestDockerGate(t *testing.T) {
	answer := func(code int, h dockerHealth) ctl {
		return ctl{c: &http.Client{Transport: handlerTransport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.URL.Path != "/api/system/docker/check" {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(code)
			json.NewEncoder(w).Encode(h)
		})}}}
	}
	down := dockerHealth{Up: false, Endpoint: "/var/run/docker.sock", Hint: dockerHint()}
	err := dockerGate(answer(200, down))
	if err == nil || !strings.Contains(err.Error(), "Docker is not running: nothing answers on /var/run/docker.sock") ||
		!strings.Contains(err.Error(), capitalize(dockerHint())) {
		t.Errorf("down: %v", err)
	}
	if err := dockerGate(answer(200, dockerHealth{Up: true})); err != nil {
		t.Errorf("up: %v", err)
	}
	if err := dockerGate(answer(404, dockerHealth{})); err != nil {
		t.Errorf("a service without the check: %v", err)
	}
}
