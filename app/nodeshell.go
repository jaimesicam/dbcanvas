package main

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// A console opens in a node's container, and the container is there before the node is: it is
// created first and set up after — packages installed, the server configured, the cluster joined.
// So a console is offered as soon as the container runs, not only once the node is "running":
// while it is being set up, and after a set-up that failed, when a shell in it is how you see why.
//
// The deployment record cannot say this by itself. Not every provisioner records the container
// before it finishes, and a failed node's container may have stopped or been removed. Docker can:
// the container is looked up by the node's name, and has to be running.

// shellLessTypes are the node types whose image has no shell to open: the applications, built on
// distroless images, and MClusterAdmin, whose image is one static binary. A console is never
// offered on them, running or not. Mirrored in the designer (NO_SHELL_TYPES in StackDesigner.jsx).
var shellLessTypes = map[string]bool{
	"stocksim": true, "perfsim": true, "pagerpanic": true, "clustercadet": true, "mclusteradmin": true,
}

// stackNodeTypes is each node's type in a stack's design, by node id.
func stackNodeTypes(st Stack) map[string]string {
	types := map[string]string{}
	for _, n := range buildDoc(st).Nodes {
		types[n.ID] = n.Type
	}
	return types
}

// shellEarly says whether a node in this state may have a container worth a console although it
// is not running: waiting or being set up, or failed. A stopped node's container is stopped.
func shellEarly(state string) bool {
	return state == DeployPending || state == DeployProvisioning || state == DeployError
}

// shellContainerName is the container a console on the deployment opens in.
func shellContainerName(d Deployment) string {
	if d.ContainerName != "" {
		return d.ContainerName
	}
	return deploymentContainerName(d)
}

// earlyShellContainer picks the container of a node that is not running, from the containers
// that are (by name): its id, or "" with the reason a console cannot be opened.
func earlyShellContainer(d Deployment, running map[string]string) (id, why string) {
	if !shellEarly(d.State) {
		return "", "node is not running"
	}
	name := shellContainerName(d)
	if name == "" {
		return "", "node has no container yet"
	}
	id, ok := running[name]
	if !ok {
		return "", "the node's container is not running"
	}
	return id, ""
}

// runningCache keeps the last answer of runningContainers for a moment: a stack that is deploying
// is polled every second or two by every page showing it.
type runningCache struct {
	mu    sync.Mutex
	at    time.Time
	names map[string]string
}

const runningCacheFor = 2 * time.Second

// runningContainers is this installation's containers and VMs that are running now, name → id.
// fresh skips the cache, for the one request that acts on the answer.
func (a *App) runningContainers(ctx context.Context, fresh bool) map[string]string {
	if a.docker == nil {
		return nil
	}
	c := &a.running
	c.mu.Lock()
	defer c.mu.Unlock()
	if !fresh && c.names != nil && time.Since(c.at) < runningCacheFor {
		return c.names
	}
	lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	list, err := a.anyEngine().ListManaged(lctx)
	if err != nil {
		return nil
	}
	names := make(map[string]string, len(list))
	for _, ci := range list {
		if ci.State == "running" {
			names[ci.Name] = ci.ID
		}
	}
	c.names, c.at = names, time.Now()
	return names
}

// markContainersUp sets ContainerUp on the deployments that are not running and whose container
// is. Docker is asked only when a stack has such a node.
func (a *App) markContainersUp(ctx context.Context, st Stack, deps []Deployment) {
	var running map[string]string
	var types map[string]string
	for i := range deps {
		if !shellEarly(deps[i].State) {
			continue
		}
		if types == nil {
			types = stackNodeTypes(st)
		}
		if shellLessTypes[types[deps[i].NodeID]] {
			continue
		}
		if running == nil {
			if running = a.runningContainers(ctx, false); running == nil {
				return
			}
		}
		id, _ := earlyShellContainer(deps[i], running)
		deps[i].ContainerUp = id != ""
	}
}

// loadShellNode resolves the stack and the node a console opens on, and stamps the node's engine
// on the request context: a running node (as loadRunningNode), or one that is not running yet
// whose container is. A node whose image has no shell is refused, and told so.
func (a *App) loadShellNode(w http.ResponseWriter, r *http.Request) (Deployment, bool) {
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return Deployment{}, false
	}
	nid := r.PathValue("nid")
	dep, err := a.store.GetDeployment(st.ID, nid)
	if err != nil {
		writeErr(w, http.StatusNotFound, "node is not deployed")
		return Deployment{}, false
	}
	if shellLessTypes[stackNodeTypes(st)[nid]] {
		writeErr(w, http.StatusConflict, "this node's image has no shell, so no console can be opened on it")
		return Deployment{}, false
	}
	a.stampEngine(r, st, nid)
	if dep.State == DeployRunning {
		if dep.ContainerID == "" {
			writeErr(w, http.StatusNotFound, "node is not deployed")
			return Deployment{}, false
		}
		return a.reconcileContainerID(r.Context(), st.ID, nid, dep), true
	}
	id, why := earlyShellContainer(dep, a.runningContainers(r.Context(), true))
	if id == "" {
		writeErr(w, http.StatusConflict, why)
		return Deployment{}, false
	}
	// Not saved: the provisioner owns the record while it works, and writes the id itself.
	dep.ContainerID = id
	return dep, true
}
