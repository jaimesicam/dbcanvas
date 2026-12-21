package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"
)

// dockerstate.go — whether Docker answers, said the same way everywhere.
//
// Docker may be down when dbcanvas starts, or stop while it runs (Docker Desktop quit, the
// daemon stopped). Nothing in the database changes when it does: the stacks are still there,
// and their containers come back with Docker (restart policy unless-stopped). What changes is
// what can be done, so:
//
//   - a connection to Docker that finds nothing listening fails with errDockerDown, whose text
//     says Docker is not running and how to start it on this system, wherever it surfaces (a
//     deploy, a terminal, the file manager, the command line);
//   - the service checks Docker every dockerCheckEvery (watchDocker) and keeps the answer, which
//     the web app's banner and `dbcanvas` read from GET /api/system/docker;
//   - a change, down or back up, is a notification in the bell.

// dockerCheckEvery is how often the service checks that Docker answers.
const dockerCheckEvery = 15 * time.Second

// dockerHint is how to start Docker on this system.
func dockerHint() string {
	switch runtime.GOOS {
	case "darwin":
		return "start Docker Desktop, Rancher Desktop, OrbStack or Colima"
	case "windows":
		return "start Docker Desktop or Rancher Desktop"
	default:
		return "start Docker (sudo systemctl start docker), or Docker Desktop or Rancher Desktop"
	}
}

// errDockerDown is a connection to Docker that found nothing listening at its endpoint.
type errDockerDown struct {
	endpoint string
	err      error
}

func (e *errDockerDown) Error() string {
	return fmt.Sprintf("Docker is not running: nothing answers on %s (%v). %s, then try again",
		e.endpoint, e.err, capitalize(dockerHint()))
}

func (e *errDockerDown) Unwrap() error { return e.err }

// dockerDownErr wraps err when it is a connection that found nothing at endpoint: no socket
// file, no named pipe, or nothing listening on the socket. Anything else (permission denied,
// a timeout) is returned as it is: Docker may well be running.
func dockerDownErr(endpoint string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
		return &errDockerDown{endpoint: endpoint, err: err}
	}
	return err
}

// isDockerDown reports whether err is, or wraps, errDockerDown.
func isDockerDown(err error) bool {
	var d *errDockerDown
	return errors.As(err, &d)
}

func capitalize(s string) string {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return s
	}
	return string(s[0]-'a'+'A') + s[1:]
}

// dockerHealth is the last answer about Docker.
type dockerHealth struct {
	Up        bool   `json:"up"`
	Endpoint  string `json:"endpoint"`
	Message   string `json:"message,omitempty"` // why it is down, the error as it came
	Hint      string `json:"hint,omitempty"`    // how to start it on this system
	Since     string `json:"since,omitempty"`   // when it went down or came up (RFC 3339)
	CheckedAt string `json:"checkedAt,omitempty"`
}

// dockerWatch holds the service's last answer.
type dockerWatch struct {
	mu      sync.Mutex
	h       dockerHealth
	checked bool
}

// checkDocker asks Docker now, keeps the answer, and reports whether it changed since the last
// check (false on the first one). When nothing answers and the endpoint was not set (DOCKER_SOCK,
// DOCKER_HOST, dockerSocket in config.yaml), it looks for Docker where the Docker CLI's context
// says now: Rancher Desktop, for one, takes its context away while it is stopped, so a service
// started then is left looking at /var/run/docker.sock.
func (a *App) checkDocker(ctx context.Context) (dockerHealth, bool) {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := a.docker.Ping(cctx)
	if isDockerDown(err) && !dockerEndpointExplicit() {
		if now := dockerSocket(); now != a.docker.Endpoint() {
			log.Printf("Docker is not on %s; looking for it on %s, where the Docker context points now", a.docker.Endpoint(), now)
			a.docker.setEndpoint(now)
			err = a.docker.Ping(cctx)
		}
	}
	now := nowRFC3339()
	w := &a.dockerWatch
	w.mu.Lock()
	defer w.mu.Unlock()
	h := dockerHealth{Up: err == nil, Endpoint: a.docker.Endpoint(), CheckedAt: now, Since: w.h.Since}
	if err != nil {
		// Docker's own wording when nothing is there, without the HTTP request around it.
		var down *errDockerDown
		if errors.As(err, &down) {
			err = down
		}
		h.Message, h.Hint = err.Error(), dockerHint()
	}
	changed := w.checked && h.Up != w.h.Up
	if !w.checked || changed {
		h.Since = now
	}
	w.h, w.checked = h, true
	return h, changed
}

// dockerState is the last answer, asking first when there is none yet.
func (a *App) dockerState(ctx context.Context) dockerHealth {
	a.dockerWatch.mu.Lock()
	h, ok := a.dockerWatch.h, a.dockerWatch.checked
	a.dockerWatch.mu.Unlock()
	if ok {
		return h
	}
	h, _ = a.checkDocker(ctx)
	return h
}

// watchDocker checks Docker every dockerCheckEvery until ctx ends, and says in the bell when
// it stops answering and when it is back.
func (a *App) watchDocker(ctx context.Context) {
	if h := a.refreshDocker(ctx); !h.Up {
		log.Printf("Docker does not answer on %s: %s", h.Endpoint, h.Message)
	}
	t := time.NewTicker(dockerCheckEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if ctx.Err() == nil {
			a.refreshDocker(ctx)
		}
	}
}

// refreshDocker checks Docker now and, when the answer changed, says so in the bell. Every
// check goes through here, so a change is announced once, whoever saw it. When Docker answers
// and its architecture is not known yet (the service started while it was down), it is asked
// now: Kubernetes nodes must run on the host's own.
func (a *App) refreshDocker(ctx context.Context) dockerHealth {
	h, changed := a.checkDocker(ctx)
	if changed {
		a.notifyDockerChange(h)
	}
	if h.Up && (changed || a.dockerArch() == "") {
		a.detectPlatforms(ctx)
	}
	return h
}

// dockerEndpointExplicit reports whether the Docker endpoint was set rather than found:
// DOCKER_SOCK (dockerSocket in config.yaml) or DOCKER_HOST. A set one is never replaced.
func dockerEndpointExplicit() bool {
	return os.Getenv("DOCKER_SOCK") != "" || os.Getenv("DOCKER_HOST") != ""
}

// notifyDockerChange logs a change and puts it in the bell.
func (a *App) notifyDockerChange(h dockerHealth) {
	if h.Up {
		log.Printf("Docker answers again on %s", h.Endpoint)
		a.notify(Notification{Type: "docker.up", Severity: "success", Title: "Docker is running again",
			Body: "Stacks can be deployed and changed again. Containers with a restart policy start by themselves."})
		return
	}
	log.Printf("Docker stopped answering on %s: %s", h.Endpoint, h.Message)
	a.notify(Notification{Type: "docker.down", Severity: "warning", Title: "Docker stopped",
		Body: "Deploys, terminals and the file manager wait for it. Nothing about your stacks is lost: " + dockerHint() + "."})
}

// handleDockerState answers GET /api/system/docker: the last answer, at most dockerCheckEvery
// old.
func (a *App) handleDockerState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, a.dockerState(r.Context()))
}

// handleDockerCheck answers POST /api/system/docker/check: asks Docker now (Check again).
func (a *App) handleDockerCheck(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, a.refreshDocker(r.Context()))
}

// dockerStoppedLine is msg as a line of its own in a terminal, in the terminal's warning colour.
func dockerStoppedLine(msg string) []byte {
	return []byte("\r\n\x1b[33m" + msg + "\x1b[0m\r\n")
}

// dockerArch is the Docker host's architecture as detectPlatforms found it, or "" when it could
// not ask.
func (a *App) dockerArch() string {
	if p := a.hostArchV.Load(); p != nil {
		return *p
	}
	return ""
}

func (a *App) setDockerArch(arch string) { a.hostArchV.Store(&arch) }
