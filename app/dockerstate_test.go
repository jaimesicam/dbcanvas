package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

// fakeDockerAt serves /_ping, and /info as an arm64 host, on a Unix socket at sock until the test
// ends or stop is called.
func fakeDockerAt(t *testing.T, sock string) (stop func()) {
	t.Helper()
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/info" {
			w.Write([]byte(`{"Architecture":"aarch64"}`))
			return
		}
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
	// Set, so the check never goes looking for the Docker of the machine running the test.
	t.Setenv("DOCKER_SOCK", sock)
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

// shortDir is a folder of the test's with a path short enough for a socket.
func shortDir(t *testing.T) string {
	t.Helper()
	base, err := os.MkdirTemp(shortTempBase(), "dbct")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	return base
}

// dockerContextAt makes the Docker CLI's current context, in a configuration folder of the test's,
// point at sock: as Rancher Desktop sets it when it starts.
func dockerContextAt(t *testing.T, sock string) {
	t.Helper()
	cfg := t.TempDir()
	t.Setenv("DOCKER_CONFIG", cfg)
	t.Setenv("DOCKER_CONTEXT", "lab")
	sum := sha256.Sum256([]byte("lab"))
	dir := filepath.Join(cfg, "contexts", "meta", hex.EncodeToString(sum[:]))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	meta := `{"Name":"lab","Endpoints":{"docker":{"Host":"unix://` + sock + `"}}}`
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte(meta), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Started while Docker was down, the service looked where there was no context to say; once
// Docker starts and its context points elsewhere, the next check finds it there, and asks it
// for its architecture.
func TestDockerFoundWhereTheContextPointsNow(t *testing.T) {
	t.Setenv("DOCKER_SOCK", "")
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("DOCKER_PLATFORM", "linux/amd64")
	t.Setenv("K8S_PLATFORM", "linux/amd64")
	old := platformsSet
	platformsSet = soloPlatforms{}
	t.Cleanup(func() { platformsSet = old })

	base := shortDir(t)
	first, real := filepath.Join(base, "none.sock"), filepath.Join(base, "rd.sock")
	a := newTestApp(t)
	a.docker = NewDocker(first)
	ctx := context.Background()
	dockerContextAt(t, filepath.Join(base, "not-yet.sock"))
	if h := a.refreshDocker(ctx); h.Up || a.dockerArch() != "" {
		t.Fatalf("nothing anywhere: %+v arch=%q", h, a.dockerArch())
	}

	fakeDockerAt(t, real)
	dockerContextAt(t, real)
	h := a.refreshDocker(ctx)
	if !h.Up || h.Endpoint != real || a.docker.Endpoint() != real {
		t.Fatalf("Docker started where the context points: %+v, client on %s", h, a.docker.Endpoint())
	}
	if a.dockerArch() != "arm64" || os.Getenv("K8S_PLATFORM") != "linux/arm64" || os.Getenv("DOCKER_PLATFORM") != "linux/arm64" {
		t.Errorf("architecture not asked again: %q, K8S_PLATFORM=%s", a.dockerArch(), os.Getenv("K8S_PLATFORM"))
	}
}

// An endpoint that was set is kept, even when the Docker context points somewhere that answers.
func TestDockerEndpointSetIsKept(t *testing.T) {
	base := shortDir(t)
	set, other := filepath.Join(base, "set.sock"), filepath.Join(base, "other.sock")
	t.Setenv("DOCKER_SOCK", set)
	fakeDockerAt(t, other)
	dockerContextAt(t, other)
	a := newTestApp(t)
	a.docker = NewDocker(set)
	if h := a.refreshDocker(context.Background()); h.Up || h.Endpoint != set || a.docker.Endpoint() != set {
		t.Errorf("the endpoint set was replaced: %+v, client on %s", h, a.docker.Endpoint())
	}
}
