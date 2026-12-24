package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/coder/websocket"
)

// handleNodeTerminal upgrades to a WebSocket and bridges it to an interactive
// `bash` exec (TTY) in the node's container. Browser → container: binary frames
// are raw keystrokes; text frames are control messages (`{"type":"resize",...}`).
// Container → browser: raw pty output as binary frames.
func (a *App) handleNodeTerminal(w http.ResponseWriter, r *http.Request) {
	// Auth + resolve a node whose container is up: a running node, or one still being set up
	// (writes an HTTP error pre-upgrade on failure).
	dep, ok := a.loadShellNode(w, r)
	if !ok {
		return
	}

	cmd, env, user, status, perr := nodeShellSpec(r, dep)
	if perr != nil {
		writeErr(w, status, perr.Error())
		return
	}

	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// Same-origin in production; relaxed so the Vite dev proxy works too.
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(1 << 20)

	st, _ := a.store.GetStack(dep.StackID)
	ctx, cancel := context.WithCancel(withEngine(context.Background(), a.depEngine(st, dep.NodeID)))
	defer cancel()

	stream, err := a.engCtx(ctx).HijackExec(ctx, dep.ContainerID, cmd, env, user)
	if err != nil {
		if isDockerDown(err) {
			c.Write(ctx, websocket.MessageBinary, dockerStoppedLine("Docker is not running, so no terminal can open: "+dockerHint()+"."))
			c.Close(websocket.StatusTryAgainLater, "Docker is not running")
			return
		}
		c.Close(websocket.StatusInternalError, "exec failed")
		return
	}
	defer stream.Close()

	// container → browser
	go func() {
		defer cancel()
		buf := make([]byte, 4096)
		for {
			n, err := stream.Read(buf)
			if n > 0 {
				if werr := c.Write(ctx, websocket.MessageBinary, buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				// The shell ended. When it ended because Docker stopped, say so in the
				// terminal rather than leave it silent.
				wctx, wcancel := context.WithTimeout(context.Background(), 3*time.Second)
				if h := a.refreshDocker(wctx); !h.Up {
					c.Write(wctx, websocket.MessageBinary, dockerStoppedLine("Docker stopped, and this terminal with it. Open it again once Docker runs: "+dockerHint()+"."))
				}
				wcancel()
				return
			}
		}
	}()

	// browser → container
	for {
		typ, data, err := c.Read(ctx)
		if err != nil {
			break
		}
		if typ == websocket.MessageText {
			var msg struct {
				Type       string `json:"type"`
				Cols, Rows int
			}
			if json.Unmarshal(data, &msg) == nil && msg.Type == "resize" {
				a.engCtx(ctx).ResizeExec(ctx, stream.ExecID, msg.Cols, msg.Rows)
				continue
			}
		}
		if _, err := stream.Write(data); err != nil {
			break
		}
	}
}

// nodeShellSpec is what a node terminal execs, from the request's query: an
// interactive shell in the node, or — with ?pod= — a console one layer further in,
// inside a pod of the Kubernetes cluster the node runs. Shared with the shared-session
// terminals (shareterm.go), so both open exactly the same shell. The returned status
// is the HTTP code for err.
func nodeShellSpec(r *http.Request, dep Deployment) (cmd, env []string, user string, status int, err error) {
	// ?pod= turns this into a *pod* console: the same protocol and the same exec, one
	// layer further in — the shell lands inside a container of a pod in the Kubernetes
	// cluster this node runs, by way of the node's own kubectl (see k3dpods.go).
	// Resolved before the upgrade, so a malformed request is an HTTP error with a
	// readable body rather than a socket that opens and immediately closes.
	ns, pod, container, shell, podConsole, perr := k3dPodConsoleRequest(r)
	if perr != nil {
		return nil, nil, "", http.StatusBadRequest, perr
	}
	if podConsole {
		var cfg k3dConfig
		if json.Unmarshal(dep.Config, &cfg) != nil || cfg.Role != "server" {
			return nil, nil, "", http.StatusConflict, errors.New("a pod console is opened through a Kubernetes server node")
		}
	}

	// Prefer bash, but fall back to sh for minimal images (e.g. the alpine-based
	// SeaweedFS node) that don't ship bash. Detect with `command -v` first — never
	// `exec` a possibly-missing binary, since a failed exec makes the shell exit
	// (the `|| exec sh` is never reached) and the terminal dies blank. `-i` forces
	// an interactive shell so busybox sh actually prints a prompt.
	// Optional ?user=<uid|name> override (e.g. user=0 for a root console on images
	// whose default exec user is unprivileged, like the PMM server which runs as pmm).
	// It starts in the user's home, as a login would, on a container and on a VM node.
	cmd = []string{"/bin/sh", "-c", "cd ~ 2>/dev/null; if command -v bash >/dev/null 2>&1; then exec bash -i; else exec /bin/sh -i; fi"}
	env = []string{"TERM=xterm-256color"}
	user = r.URL.Query().Get("user")
	if podConsole {
		// The exec is still into this container — it is kubectl that crosses into the
		// pod, reading the cluster's own admin kubeconfig. ?user names a user of the
		// k3s node's image, which is not the identity anything here runs as, so it is
		// ignored rather than quietly applied to the wrong side.
		cmd = k3dPodExecCmd(ns, pod, container, shell)
		env = append(env, "KUBECONFIG="+k3dKubeconfig)
		user = ""
	}
	return cmd, env, user, 0, nil
}
