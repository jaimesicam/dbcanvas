package main

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// corehelper_remove.go — removing a hidden analysis client on request, and building it again.
//
// A hidden client is not a node of the design, so the designer cannot remove it, and one whose
// install hung (PXC re-test 4: 51 minutes downloading straight from a far mirror) used to stay
// until it was idle for CORE_CLIENT_IDLE or the stack went. Now:
//
//   - DELETE /api/stacks/{id}/nodes/{nid}/coreclient removes it: its gdb session ends, its
//     container goes, its readers' results stay (kept on the DBCanvas host), and its cores show
//     Analyse again, which builds it again. Refused (409) while a reader is queued or running on
//     one of its cores, or while it is being built; a preparation in progress fails with it.
//   - POST /api/stacks/{id}/nodes/{nid}/coreclient/rebuild removes it the same way and builds a
//     new one at once (through the stack's Intranet proxy when it has one).
//   - ?dropCache=1 on either also deletes the packages downloaded for its build from the cache
//     volume, so the next build downloads them again (to check a proxy or a mirror).
//   - GET /api/gdb/clients lists every hidden client of the stacks, with what each is doing.
//
// `dbcanvas coreclient ls|rm|rebuild` calls the same endpoints.

// coreHelperDropCacheScript deletes one build's downloaded packages from the cache volume.
const coreHelperDropCacheScript = `case "$K" in ''|*/*|.*) echo "bad build key" >&2; exit 1 ;; esac
if [ -d "$CACHE/pkgs/$K" ]; then du -sb "$CACHE/pkgs/$K" 2>/dev/null | cut -f1; rm -rf "${CACHE:?}/pkgs/$K"; else echo 0; fi`

// coreHelperCacheKey is the directory of a build's packages under pkgs/ on the cache volume.
func coreHelperCacheKey(k coreHelperKey) string {
	return coreUnsafePath.ReplaceAllString(k.String(), "_")
}

// coreHelperDropCache deletes the build's packages from the cache volume: in the client's own
// container when it has one, else in a short-lived helper that mounts the volume. It returns the
// bytes freed.
func (a *App) coreHelperDropCache(ctx context.Context, h coreHelper) (int64, error) {
	eng := coreHelperEng(a)
	ctx = withEngine(ctx, eng)
	env := []string{"CACHE=" + corePrepCacheDir, "K=" + coreHelperCacheKey(h.Key)}
	cid := h.ContainerID
	if cid == "" || !coreHelperAlive(ctx, eng, cid) {
		hid, err := eng.ContainerCreate(ctx, ContainerSpec{
			Name: helperName("corecache", time.Now().UnixNano()), Image: intranetImage(""),
			Cmd: []string{"sleep", "300"}, NoRestart: true, Binds: []string{corePrepCacheVolume + ":" + corePrepCacheDir},
		})
		if err != nil {
			return 0, fmt.Errorf("create a helper on the cache volume: %w", err)
		}
		defer eng.ContainerRemove(context.WithoutCancel(ctx), hid)
		if err := eng.ContainerStart(ctx, hid); err != nil {
			return 0, fmt.Errorf("start the helper on the cache volume: %w", err)
		}
		cid = hid
	}
	out, err := engScript(ctx, eng, cid, coreHelperDropCacheScript, env)
	if err != nil {
		return 0, err
	}
	var n int64
	if f := strings.Fields(out); len(f) > 0 {
		n, _ = strconv.ParseInt(f[len(f)-1], 10, 64)
	}
	return n, nil
}

// coreHelperDiscard removes a client's container and marks it removed (why), its gdb session
// ended. Its record stays: the cores of its build keep their ids and their readers' results.
func (a *App) coreHelperDiscard(ctx context.Context, h coreHelper, why string) {
	eng := coreHelperEng(a)
	if v, ok := a.gdbSessions.Load(h.key()); ok {
		v.(*gdbSession).teardown("the analysis client was removed: " + why)
		a.gdbSessions.Delete(h.key())
	}
	if h.ContainerID != "" {
		eng.ContainerRemove(withEngine(ctx, eng), h.ContainerID)
	}
	coreHelpers.update(h.StackID, h.NodeID, false, func(x *coreHelper) {
		x.ContainerID, x.State, x.Removed, x.Cores, x.Sysroot = "", "removed", why, nil, ""
		x.Step = corePrepStep{ID: corePrepClient, Title: coreHelperStepTitle, State: "pending"}
	})
}

// coreHelperRemovable says why a client cannot be removed now ("" when it can). It holds the
// client's build lock on success: the caller unlocks it.
func coreHelperRemovable(h coreHelper) (string, func()) {
	lock := coreHelpers.buildLock(h.StackID, h.NodeID)
	if !lock.TryLock() {
		return "the analysis client is being built right now: remove it once its build step ends (diagnose shows it)", nil
	}
	if coreHelperReadersRunning(h) {
		lock.Unlock()
		return "readers are queued or running on a core of this analysis client: cancel them or wait for them to end, then remove it", nil
	}
	return "", lock.Unlock
}

// coreHelperFromRequest is the client a /coreclient request names, of a stack the caller owns.
func (a *App) coreHelperFromRequest(w http.ResponseWriter, r *http.Request) (Stack, coreHelper, bool) {
	nid := r.PathValue("nid")
	if !coreIsHelperNode(nid) {
		writeErr(w, http.StatusBadRequest, "not a hidden analysis client: its id starts with "+coreHelperPrefix+" (GET /api/gdb/clients lists them); a Linux Client is removed in the designer")
		return Stack{}, coreHelper{}, false
	}
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return Stack{}, coreHelper{}, false
	}
	h, ok := coreHelpers.get(st.ID, nid)
	if !ok {
		writeErr(w, http.StatusNotFound, "no analysis client "+nid+" in this stack")
		return Stack{}, coreHelper{}, false
	}
	return st, h, true
}

func coreQueryTrue(r *http.Request, name string) bool {
	b, _ := strconv.ParseBool(strings.TrimSpace(r.URL.Query().Get(name)))
	return b
}

// coreHelperRemoveFor removes the client of a request: the checks, the cache when asked, the
// container. It answers the request itself when it fails.
func (a *App) coreHelperRemoveFor(w http.ResponseWriter, r *http.Request, h coreHelper, why string) (map[string]any, bool) {
	msg, unlock := coreHelperRemovable(h)
	if msg != "" {
		writeErr(w, http.StatusConflict, msg)
		return nil, false
	}
	defer unlock()
	out := map[string]any{"nodeId": h.NodeID, "container": h.Container, "removed": h.ContainerID != ""}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if coreQueryTrue(r, "dropCache") {
		n, err := a.coreHelperDropCache(ctx, h)
		if err != nil {
			writeErr(w, http.StatusBadGateway, "the downloaded packages of "+h.Key.String()+" could not be deleted from "+corePrepCacheVolume+": "+lastLines(err.Error(), 200))
			return nil, false
		}
		out["cacheFreed"] = n
	}
	a.coreHelperDiscard(ctx, h, why)
	return out, true
}

// DELETE /api/stacks/{id}/nodes/{nid}/coreclient[?dropCache=1]
func (a *App) handleCoreHelperDelete(w http.ResponseWriter, r *http.Request) {
	_, h, ok := a.coreHelperFromRequest(w, r)
	if !ok {
		return
	}
	out, ok := a.coreHelperRemoveFor(w, r, h, "removed on request")
	if !ok {
		return
	}
	out["state"] = "removed"
	writeJSON(w, http.StatusOK, out)
}

// POST /api/stacks/{id}/nodes/{nid}/coreclient/rebuild[?dropCache=1]
func (a *App) handleCoreHelperRebuild(w http.ResponseWriter, r *http.Request) {
	st, h, ok := a.coreHelperFromRequest(w, r)
	if !ok {
		return
	}
	out, ok := a.coreHelperRemoveFor(w, r, h, "rebuilt on request")
	if !ok {
		return
	}
	coreHelpers.update(st.ID, h.NodeID, false, func(x *coreHelper) {
		x.State, x.Why = "building", ""
		x.Step = corePrepStep{ID: corePrepClient, Title: coreHelperStepTitle, State: "running", Detail: "Building the analysis client again"}
	})
	c := coreCollected{Product: h.Key.Product, Version: h.Key.Version, OS: h.Key.OS, OSVersion: h.Key.OSVersion, Arch: h.Key.Arch, Major: h.Major}
	go func() {
		ctx, cancel := context.WithTimeout(withEngine(context.Background(), coreHelperEng(a)), corePrepTimeout)
		defer cancel()
		_, _, _ = a.coreHelperBuild(ctx, st, c, nil)
	}()
	out["state"] = "building"
	writeJSON(w, http.StatusAccepted, out)
}

// coreHelperListEntry is one hidden client as GET /api/gdb/clients lists it.
type coreHelperListEntry struct {
	StackID   int64         `json:"stackId"`
	StackName string        `json:"stackName"`
	NodeID    string        `json:"nodeId"`
	Label     string        `json:"label"`
	Container string        `json:"container,omitempty"`
	Key       coreHelperKey `json:"key"`
	State     string        `json:"state"` // building | ready | failed | removed
	Step      corePrepStep  `json:"step"`
	Why       string        `json:"why,omitempty"`
	Removed   string        `json:"removed,omitempty"`
	Warnings  []string      `json:"warnings,omitempty"`
	MemoryMB  int           `json:"memoryMB,omitempty"`
	Proxy     string        `json:"proxy,omitempty"`
	Cores     []string      `json:"cores"`
	Created   time.Time     `json:"created"`
	LastUsed  time.Time     `json:"lastUsed"`
	// Readers: a reader is queued or running on one of its cores (it cannot be removed now).
	Readers bool `json:"readers,omitempty"`
}

// GET /api/gdb/clients
func (a *App) handleCoreHelperList(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	out := []coreHelperListEntry{}
	for _, h := range coreHelpers.all() {
		st, err := a.store.GetStack(h.StackID)
		if err != nil {
			continue
		}
		e := coreHelperListEntry{StackID: st.ID, StackName: st.Name, NodeID: h.NodeID, Label: coreHelperLabel(h),
			Container: h.Container, Key: h.Key, State: h.State, Step: h.Step, Why: h.Why, Removed: h.Removed,
			Warnings: h.Warnings, MemoryMB: h.MemoryMB, Proxy: h.Proxy, Cores: []string{}, Created: h.Created,
			LastUsed: h.LastUsed, Readers: coreHelperReadersRunning(h)}
		for name := range h.Cores {
			e.Cores = append(e.Cores, name)
		}
		sort.Strings(e.Cores)
		out = append(out, e)
	}
	writeJSON(w, http.StatusOK, map[string]any{"clients": out})
}
