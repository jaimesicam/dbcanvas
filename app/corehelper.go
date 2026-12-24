package main

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// corehelper.go — analysing a core without a deploy (spec section 3, gap G12, decision D2).
//
// Analyse on a core that no analysis client mounts builds the stack's hidden analysis client for
// that core's build and prepares it there. The client is a container of the core's node's OS
// image and architecture, with gdb, the exact server package and its debug packages (installed by
// the preparation, coreprep.go). It is not a node of the design: the designer and the stacks list
// never show it, like the collector's helper container. It is:
//
//   - keyed by the build: one per stack and (product, version-release, OS and OS version,
//     architecture), reused for every later core of that build in the stack;
//   - named with the stack's container prefix, so the stack's teardown sweeps it;
//   - given GDB_MOUNT_ROOT read-only at /var/lib/dbcanvas/mountroot. Each core it reads is a link
//     /coredumps/<core> into that mount (and <core>.beside beside it); /sysroot is a link to the
//     first core's library directory (the same build has the same libraries);
//   - given the cache volume (dbcanvas-core-cache) at /var/cache/dbcanvas: the gdb index cache,
//     MongoDB's reduced debug files and Valkey's type donors (all per build id or version), and
//     the downloaded packages under pkgs/<build key>, so a client built again starts warm;
//   - sized: 8 GB of memory for MySQL, PXC and MongoDB, 4 GB for the others (CORE_CLIENT_MEMORY_GB),
//     never more than the Docker host minus 2 GB, with a warning when MySQL gets less than 6 GB;
//   - emulated, with a warning, when the core's architecture is not the Docker host's (the
//     platform flag; gdb then runs several times slower);
//   - removed when idle for CORE_CLIENT_IDLE (default 2 h): no preparation, no reader queued or
//     running, nobody watching its gdb session. Its readers' results stay (they are kept on the
//     DBCanvas host); the core shows Analyse again, which builds it again.
//
// A Linux Client the user added for core-dump analysis keeps working as before, and a core whose
// directory such a client mounts is read there, never on a hidden client.
//
// Cores reach the list through coreRecordCollected: a collection job (gdbcollect.go: a node's
// core, a core taken with Take a core or by the Query Runner) records where the core is and which
// build it is. An uploaded bundle is recorded the same way.

const (
	coreHelperPrefix  = "coreclient-"
	coreHelperRoot    = "/var/lib/dbcanvas/mountroot"
	coreHelperIdleEnv = "CORE_CLIENT_IDLE"
	coreHelperMemEnv  = "CORE_CLIENT_MEMORY_GB"
	coreHelperIdleDef = 2 * time.Hour
	corePrepClient    = "client"
	// What the "Build the analysis client" step is called on the Cores list.
	coreHelperStepTitle = "Build the analysis client"
)

// coreHelperKey is the build a hidden client is for.
type coreHelperKey struct {
	Product   string `json:"product"`
	Version   string `json:"version"` // version-release, catalogue-shaped (8.4.13-13.1)
	OS        string `json:"os"`
	OSVersion string `json:"osVersion"`
	Arch      string `json:"arch"` // amd64 | arm64
}

func (k coreHelperKey) String() string {
	return strings.Join([]string{k.Product, k.Version, k.OS + "-" + k.OSVersion, k.Arch}, "|")
}

// coreHelperKeyOf is the build of a collected core.
func coreHelperKeyOf(w coreCollected) coreHelperKey {
	coreNormalizeOS(&w)
	k := coreHelperKey{Product: w.Product, Version: w.Version, OS: w.OS, OSVersion: w.OSVersion, Arch: archOr(w.Arch)}
	if k.Product == "" {
		k.Product = coreProductOfEngine(w.Engine, false)
	}
	if k.OS == "" {
		k.OS, k.OSVersion = "oraclelinux", "9"
	}
	return k
}

// coreHelperNodeID is the hidden client's node id in a stack: stable for a build, so a core's id
// (<stackId>~<nodeId>~<core>) is the same before the client exists, while it does, and after it
// was removed for being idle (its readers' results are kept under that id).
func coreHelperNodeID(k coreHelperKey) string {
	h := sha1.Sum([]byte(k.String()))
	return coreHelperPrefix + hex.EncodeToString(h[:])[:10]
}

func coreIsHelperNode(nid string) bool { return strings.HasPrefix(nid, coreHelperPrefix) }

// coreHelper is one hidden analysis client.
type coreHelper struct {
	StackID     int64         `json:"stackId"`
	NodeID      string        `json:"nodeId"`
	Key         coreHelperKey `json:"key"`
	Major       string        `json:"major,omitempty"`
	ContainerID string        `json:"containerId,omitempty"`
	Container   string        `json:"container,omitempty"`
	State       string        `json:"state"` // building | ready | failed | removed
	Step        corePrepStep  `json:"step"`
	Why         string        `json:"why,omitempty"`
	Warnings    []string      `json:"warnings,omitempty"`
	Platform    string        `json:"platform,omitempty"`
	Emulated    bool          `json:"emulated,omitempty"`
	MemoryMB    int           `json:"memoryMB,omitempty"`
	Binary      string        `json:"binary,omitempty"`
	BinaryFrom  string        `json:"binaryFrom,omitempty"`
	BuildID     string        `json:"buildId,omitempty"`
	HasSyms     bool          `json:"hasSyms,omitempty"`
	Sysroot     string        `json:"sysroot,omitempty"` // the host library directory /sysroot links to
	// Proxy is the stack's Intranet proxy the client's packages download through, as a Linux
	// Client with useProxy does ("" = straight, the stack has no Intranet running).
	Proxy string `json:"proxy,omitempty"`
	// Cores: core file name → its path under GDB_MOUNT_ROOT (host), for the cores linked in.
	Cores    map[string]string `json:"cores,omitempty"`
	Created  time.Time         `json:"created"`
	LastUsed time.Time         `json:"lastUsed"`
	Removed  string            `json:"removed,omitempty"` // why the container went
}

func (h *coreHelper) key() string { return fmt.Sprintf("%d/%s", h.StackID, h.NodeID) }

func (h coreHelper) copy() coreHelper {
	h.Warnings = append([]string(nil), h.Warnings...)
	cores := make(map[string]string, len(h.Cores))
	for k, v := range h.Cores {
		cores[k] = v
	}
	h.Cores = cores
	return h
}

// coreHelperReg holds the hidden clients and the cores recorded for them, kept in one file beside
// the readers' host cache so both survive a restart.
type coreHelperReg struct {
	mu      sync.Mutex
	loaded  bool
	helpers map[string]*coreHelper
	cores   []coreCollected
	builds  map[string]*sync.Mutex // one build at a time per client
}

var coreHelpers = &coreHelperReg{}

var coreHelperStatePath = func() string { return filepath.Join(coreReaderCacheDir(), "_clients.json") }

type coreHelperFile struct {
	Helpers []*coreHelper   `json:"helpers"`
	Cores   []coreCollected `json:"cores"`
}

// load reads the file once; mu held.
func (g *coreHelperReg) load() {
	if g.loaded {
		return
	}
	g.loaded = true
	g.helpers = map[string]*coreHelper{}
	g.builds = map[string]*sync.Mutex{}
	b, err := os.ReadFile(coreHelperStatePath())
	if err != nil {
		return
	}
	var f coreHelperFile
	if json.Unmarshal(b, &f) != nil {
		return
	}
	for _, h := range f.Helpers {
		if h == nil || h.NodeID == "" {
			continue
		}
		if h.State == "building" {
			// DBCanvas stopped while it was being built: built again by the next Analyse.
			h.State, h.Why = "failed", "DBCanvas stopped while the analysis client was being built"
			h.Step.State, h.Step.Detail = "failed", h.Why
		}
		if _, known := coreELServers[h.Key.OS]; known && h.ContainerID == "" {
			continue // a client of an image there is none of: its cores are read on its stand-in (corefit.go)
		}
		g.helpers[h.key()] = h
	}
	g.cores = f.Cores
	for i := range g.cores {
		if c := &g.cores[i]; coreNormalizeOS(c) {
			c.ID = coreID{StackID: c.StackID, NodeID: coreHelperNodeID(coreHelperKeyOf(*c)), Core: c.clientName()}.String()
		}
	}
}

// save writes the file; mu held.
func (g *coreHelperReg) save() {
	f := coreHelperFile{Cores: g.cores}
	for _, h := range g.helpers {
		f.Helpers = append(f.Helpers, h)
	}
	sort.Slice(f.Helpers, func(i, j int) bool { return f.Helpers[i].key() < f.Helpers[j].key() })
	b, err := json.MarshalIndent(f, "", " ")
	if err != nil {
		return
	}
	p := coreHelperStatePath()
	if os.MkdirAll(filepath.Dir(p), 0o700) != nil {
		return
	}
	tmp := p + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, p)
	}
}

// reset forgets everything in memory (tests).
func (g *coreHelperReg) reset() {
	g.mu.Lock()
	g.loaded, g.helpers, g.cores, g.builds = false, nil, nil, nil
	g.mu.Unlock()
}

func (g *coreHelperReg) get(stackID int64, nid string) (coreHelper, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.load()
	h, ok := g.helpers[fmt.Sprintf("%d/%s", stackID, nid)]
	if !ok {
		return coreHelper{}, false
	}
	return h.copy(), true
}

func (g *coreHelperReg) all() []coreHelper {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.load()
	out := make([]coreHelper, 0, len(g.helpers))
	for _, h := range g.helpers {
		out = append(out, h.copy())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].key() < out[j].key() })
	return out
}

// update changes one client under the lock, creating its record when create is set, and saves.
func (g *coreHelperReg) update(stackID int64, nid string, create bool, f func(h *coreHelper)) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.load()
	k := fmt.Sprintf("%d/%s", stackID, nid)
	h, ok := g.helpers[k]
	if !ok {
		if !create {
			return false
		}
		h = &coreHelper{StackID: stackID, NodeID: nid, State: "building", Created: time.Now().UTC(), LastUsed: time.Now().UTC()}
		g.helpers[k] = h
	}
	f(h)
	g.save()
	return true
}

// touch marks a client used now (the idle clock), without writing the file every time.
func (g *coreHelperReg) touch(stackID int64, nid string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.load()
	if h, ok := g.helpers[fmt.Sprintf("%d/%s", stackID, nid)]; ok {
		h.LastUsed = time.Now().UTC()
	}
}

func (g *coreHelperReg) buildLock(stackID int64, nid string) *sync.Mutex {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.load()
	k := fmt.Sprintf("%d/%s", stackID, nid)
	m, ok := g.builds[k]
	if !ok {
		m = &sync.Mutex{}
		g.builds[k] = m
	}
	return m
}

// drop forgets a client.
func (g *coreHelperReg) drop(stackID int64, nid string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.load()
	delete(g.helpers, fmt.Sprintf("%d/%s", stackID, nid))
	g.save()
}

// forgetStack forgets a removed stack's clients and cores (teardownStack removes the containers:
// they carry the stack's prefix).
func (g *coreHelperReg) forgetStack(stackID int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.load()
	changed := false
	for k, h := range g.helpers {
		if h.StackID == stackID {
			delete(g.helpers, k)
			changed = true
		}
	}
	keep := g.cores[:0]
	for _, c := range g.cores {
		if c.StackID == stackID {
			changed = true
			continue
		}
		keep = append(keep, c)
	}
	g.cores = keep
	if changed {
		g.save()
	}
}

// coreRecordCollected records a core a job brought under GDB_MOUNT_ROOT (or a bundle uploaded
// there), so the Cores list shows it with Analyse, and sets its id: the core on the stack's hidden
// client for its build. A core recorded again (collected again) replaces the record; one of
// another directory whose file name is taken on that client gets a name of its own there
// (core.mysqld.7-2), because the client keeps its cores, and their results, by name.
func coreRecordCollected(w *coreCollected) {
	if w == nil || w.StackID <= 0 || w.Core == "" || w.CoreDir == "" {
		return
	}
	g := coreHelpers
	g.mu.Lock()
	defer g.mu.Unlock()
	g.load()
	nid := coreHelperNodeID(coreHelperKeyOf(*w))
	w.Name = g.nameFor(*w, nid)
	w.ID = coreID{StackID: w.StackID, NodeID: nid, Core: w.clientName()}.String()
	out := g.cores[:0]
	for _, c := range g.cores {
		if c.ID == w.ID || (c.CoreDir == w.CoreDir && c.Core == w.Core) {
			continue
		}
		out = append(out, c)
	}
	g.cores = append(out, *w)
	g.save()
}

// nameFor is the name a core gets on its client when its file name is taken there by a core of
// another directory, else "". The name it was given before is kept. mu held.
func (g *coreHelperReg) nameFor(w coreCollected, nid string) string {
	taken := map[string]bool{}
	for _, c := range g.cores {
		if c.StackID != w.StackID || coreHelperNodeID(coreHelperKeyOf(c)) != nid {
			continue
		}
		if c.CoreDir == w.CoreDir && c.Core == w.Core {
			w.Name = c.Name
			continue
		}
		taken[c.clientName()] = true
	}
	host := path.Join(w.CoreDir, w.Core)
	if h := g.helpers[fmt.Sprintf("%d/%s", w.StackID, nid)]; h != nil {
		for name, p := range h.Cores {
			if p != host {
				taken[name] = true
			}
		}
	}
	if w.Name != "" && !taken[w.Name] {
		return w.Name
	}
	if !taken[w.Core] {
		return ""
	}
	for i := 2; ; i++ {
		if n := fmt.Sprintf("%s-%d", w.Core, i); !taken[n] {
			return n
		}
	}
}

// collected returns the recorded cores (copies).
func (g *coreHelperReg) collected() []coreCollected {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.load()
	return append([]coreCollected(nil), g.cores...)
}

func (g *coreHelperReg) collectedByID(id string) (coreCollected, bool) {
	for _, c := range g.collected() {
		if c.ID == id {
			return c, true
		}
	}
	return coreCollected{}, false
}

// coreHelpersDropDir forgets the cores recorded under a removed collected directory and unlinks
// them from the hidden clients that read them.
func (a *App) coreHelpersDropDir(dir string) {
	g := coreHelpers
	g.mu.Lock()
	g.load()
	keep := g.cores[:0]
	for _, c := range g.cores {
		if c.CoreDir == dir || strings.HasPrefix(c.CoreDir, dir+"/") {
			// and how far its preparation got
			nid, cp := coreHelperNodeID(coreHelperKeyOf(c)), coreClientPath(c.clientName())
			corePrepStates.Delete(coreHelperPendingID(c.StackID, nid) + "\x00" + cp)
			if h := g.helpers[fmt.Sprintf("%d/%s", c.StackID, nid)]; h != nil && h.ContainerID != "" {
				corePrepStates.Delete(h.ContainerID + "\x00" + cp)
				coreFactsSeen.Delete(h.ContainerID + "\x00" + cp)
				coreBesideCache.Delete(h.ContainerID + "\x00" + c.clientName())
			}
			continue
		}
		keep = append(keep, c)
	}
	g.cores = keep
	for k, h := range g.helpers {
		// a client that could not be built, for a core that is gone or is of another build now
		if h.State != "failed" || h.ContainerID != "" {
			continue
		}
		used := false
		for _, c := range g.cores {
			used = used || (c.StackID == h.StackID && coreHelperNodeID(coreHelperKeyOf(c)) == h.NodeID)
		}
		if !used {
			delete(g.helpers, k)
		}
	}
	type unlink struct {
		cid   string
		names []string
	}
	var todo []unlink
	for _, h := range g.helpers {
		u := unlink{cid: h.ContainerID}
		for name, p := range h.Cores {
			if strings.HasPrefix(p, dir+"/") {
				u.names = append(u.names, name)
				delete(h.Cores, name)
			}
		}
		if len(u.names) > 0 && u.cid != "" {
			todo = append(todo, u)
		}
	}
	g.save()
	g.mu.Unlock()
	eng := coreHelperEng(a)
	for _, u := range todo {
		ctx, cancel := context.WithTimeout(withEngine(context.Background(), eng), 20*time.Second)
		args := []string{"sh", "-c", `for n in "$@"; do
  rm -f "/coredumps/$n" "/coredumps/$n.beside"
  rm -rf "/coredumps/$n.readers" "/var/tmp/dbcanvas-core-readers/$n.readers" "` + coreStateDir + `/$n.readers"
done`, "sh"}
		_, _ = eng.Exec(ctx, u.cid, append(args, u.names...), nil)
		cancel()
	}
}

// coreHelperEng is the engine hidden clients run on: the Docker host, where the mount root is.
// A var so tests can give a fake one.
var coreHelperEng = func(a *App) Engine { return a.docker }

// coreHelperIdle is how long a hidden client may sit unused (CORE_CLIENT_IDLE: a Go duration such
// as 90m, or minutes; 0 keeps them).
func coreHelperIdle() time.Duration {
	v := strings.TrimSpace(envOr(coreHelperIdleEnv, ""))
	if v == "" {
		return coreHelperIdleDef
	}
	if n, err := strconv.Atoi(v); err == nil {
		return time.Duration(n) * time.Minute
	}
	if d, err := time.ParseDuration(v); err == nil && d >= 0 {
		return d
	}
	return coreHelperIdleDef
}

// coreHelperMemory is the memory limit a client gets, and a warning when MySQL's debug files will
// not fit (lab 17.5, 17.6: each gdb used 2.5–5.8 GB; one was killed at 2 GB).
func coreHelperMemory(product string, hostBytes int64) (mb int, warn string) {
	wantGB := 4.0
	if gdbMySQLFamily(product) || product == "psmdb" {
		wantGB = 8
	}
	if v, err := strconv.ParseFloat(strings.TrimSpace(envOr(coreHelperMemEnv, "")), 64); err == nil && v > 0 {
		wantGB = v
	}
	hostGB := float64(hostBytes) / (1 << 30)
	if hostBytes > 0 && wantGB > hostGB-2 {
		wantGB = hostGB - 2
		if wantGB < 1 {
			wantGB = hostGB / 2
		}
	}
	mb = int(wantGB * 1024)
	if hostBytes > 0 && gdbMySQLFamily(product) && wantGB < coreMySQLMinMemGB {
		warn = fmt.Sprintf("the Docker host has %.1f GB of memory, so the analysis client gets %.1f GB; gdb with MySQL's debug files "+
			"needs about %d GB (2.5–5.8 GB each in the lab). Readers that need only symbols are safe; the others may be killed",
			hostGB, wantGB, coreMySQLMinMemGB)
	}
	return mb, warn
}

// coreHelperPlatform is the platform flag for a client of arch on a Docker host of hostArch:
// empty when they match, else the core's own, emulated.
func coreHelperPlatform(arch, hostArch string) (platform string, emulated bool) {
	h := coreArchName(hostArch)
	if h == "" {
		h = hostArch
	}
	if arch == "" || h == "" || arch == h {
		return "", false
	}
	return "linux/" + arch, true
}

// coreHelperLabel is how a client is named on the page.
func coreHelperLabel(h coreHelper) string {
	v := strings.TrimSpace(gdbProductLabel(h.Key.Product) + " " + h.Key.Version)
	return fmt.Sprintf("Analysis client · %s · %s %s · %s", v, h.Key.OS, h.Key.OSVersion, h.Key.Arch)
}

// coreHelperTarget is a hidden client as a target of the core endpoints and the gdb session.
func coreHelperTarget(st Stack, h coreHelper) gdbTarget {
	status := "ready"
	if h.State != "ready" {
		status = h.State
	}
	return gdbTarget{
		StackID: st.ID, StackName: st.Name, NodeID: h.NodeID, Label: coreHelperLabel(h), Hostname: h.Container,
		OS: h.Key.OS, OSVersion: h.Key.OSVersion, Product: h.Key.Product, Major: h.Major, Version: h.Key.Version,
		Binary: h.Binary, BinaryFrom: h.BinaryFrom, BuildID: h.BuildID, HasSymbols: h.HasSyms,
		CoreDir: gdbMountRoot(), LibDir: h.Sysroot, Status: status,
		ContainerID: h.ContainerID, Container: h.Container, Hidden: true,
	}
}

// coreHelperTargets are the hidden clients with a container, of the stacks that exist.
func (a *App) coreHelperTargets() []gdbTarget {
	var out []gdbTarget
	for _, h := range coreHelpers.all() {
		if h.ContainerID == "" || h.State != "ready" {
			continue
		}
		st, err := a.store.GetStack(h.StackID)
		if err != nil {
			continue
		}
		out = append(out, coreHelperTarget(st, h))
	}
	return out
}

// coreHelperContext is gdbContext for a hidden client: the caller owns the stack, and the client
// has a container. A client removed for being idle still answers the reads of what its readers
// found (kept on the DBCanvas host); what needs gdb asks for Analyse.
func (a *App) coreHelperContext(w http.ResponseWriter, r *http.Request) (gdbTarget, bool) {
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return gdbTarget{}, false
	}
	nid := r.PathValue("nid")
	h, ok := coreHelpers.get(st.ID, nid)
	if !ok {
		// Never built: a recorded core of this build still has its results (none yet) to read.
		for _, c := range coreHelpers.collected() {
			if c.StackID == st.ID && coreHelperNodeID(coreHelperKeyOf(c)) == nid {
				h, ok = coreHelper{StackID: st.ID, NodeID: nid, Key: coreHelperKeyOf(c), Major: c.Major, State: "removed"}, true
				break
			}
		}
		if !ok {
			writeErr(w, http.StatusNotFound, "no analysis client "+nid+" in this stack")
			return gdbTarget{}, false
		}
	}
	*r = *r.WithContext(withEngine(r.Context(), coreHelperEng(a)))
	tgt := coreHelperTarget(st, h)
	if h.ContainerID != "" && h.State == "ready" {
		coreHelpers.touch(st.ID, nid)
		return tgt, true
	}
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/gdb/") {
		tgt.ContainerID = "" // what was read is on the DBCanvas host
		return tgt, true
	}
	msg := "the analysis client for this build is not running"
	switch {
	case h.State == "building":
		msg = "the analysis client is being built: " + h.Step.Detail
	case h.State == "failed":
		msg = "the analysis client could not be built: " + h.Why + ". Analyse tries again"
	case h.Removed != "":
		msg = "the analysis client was removed (" + h.Removed + "). Analyse builds it again"
	default:
		msg += ": Analyse builds it"
	}
	writeErr(w, http.StatusConflict, msg)
	return gdbTarget{}, false
}

// coreVisibleClientFor is a Linux Client of the stack the user deployed for core-dump analysis
// that mounts dir: the old route, used when there is one.
func (a *App) coreVisibleClientFor(st Stack, dir string) (gdbTarget, bool) {
	for _, n := range buildDoc(st).Nodes {
		if n.Type != "linuxclient" || !n.GDBEnabled || path.Clean(n.GDBCoreDir) != path.Clean(dir) {
			continue
		}
		if tgt, err := a.gdbResolveTarget(st, n); err == nil {
			return tgt, true
		}
	}
	return gdbTarget{}, false
}

// coreHelperPendingID is where a core's preparation state is kept while its client has no
// container yet.
func coreHelperPendingID(stackID int64, nid string) string {
	return fmt.Sprintf("pending:%d/%s", stackID, nid)
}

// coreHelperAnalyse is Analyse for a core recorded for a hidden client: build or reuse the
// client, link the core in, prepare, then run the readers as Analyse does on any client.
func (a *App) coreHelperAnalyse(w http.ResponseWriter, r *http.Request, id coreID) {
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return
	}
	var body struct {
		WithTypes bool `json:"withTypes"`
	}
	if r.Body != nil {
		raw, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
		_ = json.Unmarshal(raw, &body)
		r.Body = io.NopCloser(bytes.NewReader(raw)) // read again by the old route below
	}
	c, ok := coreHelpers.collectedByID(id.String())
	if !ok {
		writeErr(w, http.StatusNotFound, "the core "+id.Core+" is not recorded for analysis in this stack: collect it again")
		return
	}
	// The old route: a Linux Client the user added that mounts this core's directory reads it.
	if tgt, ok := a.coreVisibleClientFor(st, c.CoreDir); ok {
		vid := coreID{StackID: st.ID, NodeID: tgt.NodeID, Core: c.Core}
		r.SetPathValue("core", vid.String())
		a.handleCoreAnalyse(w, r)
		return
	}
	if c.SourceLabel == "upload" {
		if f := a.coreFitNow(r.Context(), c); !f.OK {
			writeJSON(w, http.StatusConflict, map[string]any{"error": f.Text, "fit": f})
			return
		}
	}
	if started := a.coreHelperStart(st, c, body.WithTypes); !started {
		writeJSON(w, http.StatusAccepted, map[string]any{"core": id.String(), "state": "preparing", "already": true})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"core": id.String(), "state": "preparing"})
}

func init() { coreUploadAnalyseHook = coreHelperUploadAnalyse }

// coreHelperUploadAnalyse is Analyse on an uploaded core that no client mounts: it is recorded
// for the hidden analysis client of a stack and analysed there. The stack is the request's
// {"stackId"} (body) or ?stackId=, else the newest stack; with no stack, the answer says to make
// one (an empty stack will do) or to add a Linux Client.
func coreHelperUploadAnalyse(a *App, w http.ResponseWriter, r *http.Request, build coreCollected) bool {
	var body struct {
		StackID   int64 `json:"stackId"`
		WithTypes bool  `json:"withTypes"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body)
	}
	if body.StackID == 0 {
		body.StackID, _ = strconv.ParseInt(r.URL.Query().Get("stackId"), 10, 64)
	}
	var st Stack
	if body.StackID > 0 {
		s, err := a.store.GetStack(body.StackID)
		if err != nil {
			writeErr(w, http.StatusNotFound, "stack not found")
			return true
		}
		st = s
	} else {
		stacks, _ := a.store.ListStacks()
		for _, s := range stacks {
			if s.ID > st.ID {
				st = s
			}
		}
	}
	if st.ID == 0 {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": fmt.Sprintf("%s needs an analysis client for %s %s on %s (%s). Analyse builds one in a stack, and there is no stack: create one (it needs no nodes), or add that Linux Client to a stack",
				build.Core, gdbProductLabel(build.Product), build.Version, coreOSName(build.OS, build.OSVersion), build.Arch),
			"needsClient": true, "where": build})
		return true
	}
	if parts := strings.SplitN(r.PathValue("core"), "~", 3); len(parts) == 3 && build.Core == "" {
		build.Core = parts[2]
	}
	build.StackID, build.SourceLabel, build.SourceNode = st.ID, "upload", ""
	if build.At == "" {
		build.At = time.Now().UTC().Format(time.RFC3339)
	}
	coreRecordCollected(&build)
	if build.ID == "" {
		writeErr(w, http.StatusConflict, "the upload does not say where its core is")
		return true
	}
	// A Linux Client of that stack that mounts the directory reads it (the old route).
	if tgt, ok := a.coreVisibleClientFor(st, build.CoreDir); ok {
		r.SetPathValue("core", coreID{StackID: st.ID, NodeID: tgt.NodeID, Core: build.Core}.String())
		return false
	}
	state := "preparing"
	if !a.coreHelperStart(st, build, body.WithTypes) {
		state = "preparing (already)"
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"core": build.ID, "state": state, "stackId": st.ID})
	return true
}

// coreHelperStart starts building or reusing the client for a recorded core and preparing it.
// false: the core is being prepared already.
func (a *App) coreHelperStart(st Stack, c coreCollected, withTypes bool) bool {
	key := coreHelperKeyOf(c)
	nid := coreHelperNodeID(key)
	cp := coreClientPath(c.clientName())
	corePrepStart.Lock()
	h, _ := coreHelpers.get(st.ID, nid)
	for _, k := range []string{coreHelperPendingID(st.ID, nid), h.ContainerID} {
		if k == "" {
			continue
		}
		if s := corePrepSnapshot(k, cp); s != nil && s.Status == "running" {
			corePrepStart.Unlock()
			return false
		}
	}
	pending := coreHelperPendingID(st.ID, nid)
	ph := newCorePrepState(cp)
	ph.Steps = append([]corePrepStep{{ID: corePrepClient, Title: coreHelperStepTitle, State: "running",
		Detail: "Building the analysis client"}}, ph.Steps...)
	corePrepMu.Lock()
	corePrepStates.Store(pending+"\x00"+cp, ph)
	corePrepMu.Unlock()
	coreHelpers.update(st.ID, nid, true, func(h *coreHelper) {
		h.Key, h.Major = key, c.Major
		h.LastUsed = time.Now().UTC()
	})
	corePrepStart.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(withEngine(context.Background(), coreHelperEng(a)), corePrepTimeout)
		defer cancel()
		a.coreHelperRun(ctx, st, c, withTypes)
	}()
	return true
}

// coreHelperRun is the whole Analyse on a hidden client: build (or reuse), link, prepare, read.
func (a *App) coreHelperRun(ctx context.Context, st Stack, c coreCollected, withTypes bool) *corePrepState {
	ctx = withEngine(ctx, coreHelperEng(a))
	key := coreHelperKeyOf(c)
	nid := coreHelperNodeID(key)
	cp := coreClientPath(c.clientName())
	pending := coreHelperPendingID(st.ID, nid)
	setPending := func(state, detail string) {
		corePrepMu.Lock()
		if v, ok := corePrepStates.Load(pending + "\x00" + cp); ok {
			s := v.(*corePrepState)
			if x := s.step(corePrepClient); x != nil {
				x.State, x.Detail = state, detail
			}
			if state == "failed" {
				s.Status = "failed"
			}
		}
		corePrepMu.Unlock()
	}
	t0 := time.Now()
	cid, built, err := a.coreHelperBuild(ctx, st, c, func(msg string) { setPending("running", msg) })
	if err == nil {
		err = a.coreHelperAttach(ctx, st.ID, nid, cid, c)
	}
	if err != nil {
		setPending("failed", err.Error())
		return nil
	}
	h, _ := coreHelpers.get(st.ID, nid)
	// Built by this Analyse, or reused: decided by the build itself, never by how long the
	// Analyse waited (one waiting on another's build waited as long, and reused it).
	detail := coreHelperReuseDetail(h)
	if built {
		detail = h.Step.Detail
	}
	state := "done"
	if len(h.Warnings) > 0 {
		state, detail = "warn", detail+"; "+strings.Join(h.Warnings, "; ")
	}
	step := corePrepStep{ID: corePrepClient, Title: coreHelperStepTitle, State: state, Detail: detail, TookMs: time.Since(t0).Milliseconds()}
	// Shown as preparing on the container from now; the pending state is done with.
	ph := newCorePrepState(cp)
	ph.Steps = append([]corePrepStep{step}, ph.Steps...)
	corePrepMu.Lock()
	corePrepStates.Store(cid+"\x00"+cp, ph)
	corePrepStates.Delete(pending + "\x00" + cp)
	corePrepMu.Unlock()

	prep := a.corePrepare(ctx, cid, corePrepInput{Core: cp, Product: key.Product, Major: c.Major, Version: key.Version,
		OS: key.OS, Beside: coreBesideDir(c.clientName()), WithTypes: withTypes, Client: &step, Proxy: h.Proxy}, nil)
	a.coreHelperResolveBinary(ctx, st.ID, nid, cid, key, c.Major)
	h, _ = coreHelpers.get(st.ID, nid)
	tgt := coreHelperTarget(st, h)
	a.coreAfterPrepare(tgt, coreID{StackID: st.ID, NodeID: nid, Core: c.clientName()}, prep)
	return prep
}

// coreHelperResolveBinary records which binary gdb reads on the client and whether it has its
// symbols, as a Linux Client's deploy does (linuxClientInstallGDB).
func (a *App) coreHelperResolveBinary(ctx context.Context, stackID int64, nid, cid string, key coreHelperKey, major string) {
	if major == "" {
		major = coreMajorOf(key.Product, key.Version)
	}
	benv := gdbBinaryEnv(key.Product, key.OS, major)
	info := a.gdbResolveBinary(ctx, cid, benv)
	if info.Path != "" && info.From == "mounted" {
		if err := a.runStep(ctx, cid, gdbLinkDebugScript, append([]string{"BIN=" + info.Path}, benv...), func(string) {}); err == nil {
			info = a.gdbResolveBinary(ctx, cid, benv)
		}
	}
	coreHelpers.update(stackID, nid, false, func(h *coreHelper) {
		h.Binary, h.BinaryFrom, h.BuildID, h.HasSyms = info.Path, info.From, info.BuildID, info.HasSyms
	})
}

// coreHelperAlive says whether a client's container answers.
func coreHelperAlive(ctx context.Context, eng Engine, cid string) bool {
	if cid == "" {
		return false
	}
	res, err := eng.Exec(ctx, cid, []string{"true"}, nil)
	return err == nil && res.Code == 0
}

// coreHelperBuild returns the client's container for a core's build, creating it when there is
// none (or it is gone). progress names what it is doing. built is true when this call made the
// container, false when it reused (or restarted) the one there was.
func (a *App) coreHelperBuild(ctx context.Context, st Stack, c coreCollected, progress func(string)) (cid string, built bool, err error) {
	key := coreHelperKeyOf(c)
	nid := coreHelperNodeID(key)
	lock := coreHelpers.buildLock(st.ID, nid)
	lock.Lock()
	defer lock.Unlock()
	eng := coreHelperEng(a)
	ctx = withEngine(ctx, eng)

	h, _ := coreHelpers.get(st.ID, nid)
	if h.ContainerID != "" && h.State == "ready" {
		if coreHelperAlive(ctx, eng, h.ContainerID) {
			return h.ContainerID, false, nil
		}
		// Stopped (the Docker host restarted): started again, its packages and links are in it.
		if eng.ContainerStart(ctx, h.ContainerID) == nil && eng.WaitSystemd(ctx, h.ContainerID, 90*time.Second) == nil &&
			coreHelperAlive(ctx, eng, h.ContainerID) {
			return h.ContainerID, false, nil
		}
	}
	step := func(state, detail string) {
		coreHelpers.update(st.ID, nid, true, func(h *coreHelper) {
			h.Step = corePrepStep{ID: corePrepClient, Title: coreHelperStepTitle, State: state, Detail: detail}
			if state == "running" {
				h.State, h.Why = "building", ""
			}
		})
		if progress != nil {
			progress(detail)
		}
	}
	fail := func(err error) (string, bool, error) {
		coreHelpers.update(st.ID, nid, true, func(h *coreHelper) {
			h.State, h.Why, h.ContainerID = "failed", err.Error(), "" // a failed build removed its container
			h.Step.State, h.Step.Detail = "failed", err.Error()
		})
		return "", false, err
	}
	coreHelpers.update(st.ID, nid, true, func(h *coreHelper) {
		h.Key, h.Major, h.ContainerID, h.Removed, h.Warnings, h.Cores, h.Sysroot = key, c.Major, "", "", nil, nil, ""
	})
	if isEL7OS(key.OS) {
		return fail(errors.New("CentOS 7 has no image an analysis client can be built from: add a Linux Client to the stack for this core"))
	}
	image := pxcImage(key.OS, key.OSVersion, key.Arch)
	step("running", "Building the analysis client: "+image)
	if err := a.ensureImage(ctx, eng, image, func(s string) { step("running", "Building the analysis client: "+s) }); err != nil {
		return fail(fmt.Errorf("the image %s: %w", image, err))
	}
	var warns []string
	platform, emulated := coreHelperPlatform(key.Arch, eng.HostArch(ctx))
	if emulated {
		warns = append(warns, fmt.Sprintf("the core is %s and the Docker host is not: the analysis client runs emulated (%s), and gdb is several times slower", key.Arch, platform))
	}
	_, hostMem := eng.HostResources(ctx)
	memMB, memWarn := coreHelperMemory(key.Product, hostMem)
	if memWarn != "" {
		warns = append(warns, memWarn)
	}
	name := containerName(st.ID, nid)
	if old, ok, _ := eng.ContainerByName(ctx, name); ok {
		eng.ContainerRemove(ctx, old)
	}
	_ = eng.VolumeCreate(ctx, corePrepCacheVolume) // a volume that cannot be made is a slower build
	spec := ContainerSpec{
		Name: name, Image: image, Hostname: "analysis-" + strings.TrimPrefix(nid, coreHelperPrefix), Privileged: true,
		Binds:    []string{gdbMountRoot() + ":" + coreHelperRoot + ":ro", corePrepCacheVolume + ":" + corePrepCacheDir},
		Platform: platform, MemoryMB: memMB,
	}
	// On the stack's network, resolving through its Intranet, with the Intranet's Squid as the
	// package proxy: what a Linux Client with useProxy gets. A repository workaround made on the
	// Intranet (an /etc/hosts line for a mirror) then applies to the analysis client too.
	hnet, nwarn := a.coreHelperNet(ctx, eng, st)
	if nwarn != "" {
		warns = append(warns, nwarn)
	}
	if hnet.proxy != "" {
		spec.Network, spec.DNS, spec.DNSSearch = networkName(st.ID), []string{hnet.intranetIP}, []string{hnet.domain}
	}
	step("running", "Building the analysis client: starting "+name)
	cid, err = eng.ContainerCreate(ctx, spec)
	if err != nil {
		return fail(fmt.Errorf("create the analysis client: %w", err))
	}
	// Known from now, so support can exec into a client whose build is slow (coreHelperExecTarget).
	coreHelpers.update(st.ID, nid, true, func(h *coreHelper) { h.ContainerID, h.Container, h.Proxy = cid, name, hnet.proxy })
	if err := eng.ContainerStart(ctx, cid); err != nil {
		eng.ContainerRemove(context.WithoutCancel(ctx), cid)
		return fail(fmt.Errorf("start the analysis client: %w", err))
	}
	wait := 90 * time.Second
	if emulated {
		wait = 5 * time.Minute
	}
	step("running", "Building the analysis client: waiting for systemd")
	if err := eng.WaitSystemd(ctx, cid, wait); err != nil {
		eng.ContainerRemove(context.WithoutCancel(ctx), cid)
		return fail(fmt.Errorf("the analysis client's systemd did not start: %w", err))
	}
	a.ensureDNFIPv4(ctx, cid, key.OS, func(string) {})
	if hnet.proxy != "" {
		step("running", "Building the analysis client: packages through the Intranet proxy "+hnet.proxy)
		if a.docker != nil { // the Intranet's CA is read on Docker (catrust.go)
			a.trustIntranetCA(ctx, st, cid, key.OS, func(string) {})
		}
		script := pkgProxyRHEL
		if isDebianOS(key.OS) {
			script = pkgProxyDebian
		}
		if _, err := engScript(ctx, eng, cid, script, []string{"PROXY=" + hnet.proxy}); err != nil {
			eng.ContainerRemove(context.WithoutCancel(ctx), cid)
			return fail(fmt.Errorf("configure the package proxy %s: %s", hnet.proxy, lastLines(err.Error(), 160)))
		}
	}
	step("running", "Building the analysis client: the package cache on "+corePrepCacheVolume)
	if _, err := engScript(ctx, eng, cid, coreHelperSetupScript, []string{"CACHE=" + corePrepCacheDir,
		"K=" + coreUnsafePath.ReplaceAllString(key.String(), "_")}); err != nil {
		warns = append(warns, "the package cache is not kept: "+lastLines(err.Error(), 160))
	}
	detail := fmt.Sprintf("built %s from %s", name, image)
	if memMB > 0 {
		detail += fmt.Sprintf(", %.1f GB of memory", float64(memMB)/1024)
	}
	if hnet.proxy != "" {
		detail += ", packages through the Intranet proxy " + hnet.proxy
	} else {
		detail += ", packages straight from the repositories"
	}
	coreHelpers.update(st.ID, nid, true, func(h *coreHelper) {
		h.ContainerID, h.Container, h.State, h.Why, h.Proxy = cid, name, "ready", "", hnet.proxy
		h.Platform, h.Emulated, h.MemoryMB, h.Warnings = platform, emulated, memMB, warns
		h.Step = corePrepStep{ID: corePrepClient, Title: coreHelperStepTitle, State: "done", Detail: detail}
		h.Created, h.LastUsed = time.Now().UTC(), time.Now().UTC()
	})
	return cid, true, nil
}

// coreHelperReuseDetail is the client step of an Analyse that found the client built: which
// one, and how it was built (when, from what image, its memory and proxy).
func coreHelperReuseDetail(h coreHelper) string {
	d := "reused " + coreOr(h.Container, h.NodeID)
	if b := strings.TrimSpace(strings.TrimPrefix(h.Step.Detail, "built "+h.Container)); h.Step.State == "done" && strings.HasPrefix(h.Step.Detail, "built ") {
		b = strings.TrimPrefix(b, " ")
		when := ""
		if !h.Created.IsZero() {
			when = " at " + h.Created.UTC().Format("15:04:05") + " UTC"
		}
		d += " (built" + when + " " + b + ")"
	}
	return d
}

// coreHelperSetupScript keeps the client's downloaded packages on the cache volume, per build.
const coreHelperSetupScript = `set -e
mkdir -p /coredumps "$CACHE/pkgs/$K"
if command -v dnf >/dev/null 2>&1 || command -v yum >/dev/null 2>&1; then
  conf=/etc/dnf/dnf.conf; [ -f "$conf" ] || conf=/etc/yum.conf
  sed -i '/^keepcache=/d;/^cachedir=/d' "$conf"
  sed -i "/^\[main\]/a keepcache=1\ncachedir=$CACHE/pkgs/$K/dnf" "$conf"
elif command -v apt-get >/dev/null 2>&1; then
  mkdir -p "$CACHE/pkgs/$K/apt/partial"
  printf 'Dir::Cache::archives "%s";\nAPT::Keep-Downloaded-Packages "true";\n' "$CACHE/pkgs/$K/apt" > /etc/apt/apt.conf.d/90dbcanvas-core-cache
  rm -f /etc/apt/apt.conf.d/docker-clean
fi`

// coreHelperAttachScript links a core (and what was collected beside it) into /coredumps, and
// /sysroot to its libraries when the client has none that exist.
const coreHelperAttachScript = `set -e
SRC="$ROOT/$REL"
[ -f "$SRC" ] || { echo "the core is not at $HOSTPATH on the Docker host" >&2; exit 1; }
mkdir -p /coredumps
L="/coredumps/$NAME"
if [ -L "$L" ] && [ "$(readlink "$L")" != "$SRC" ]; then
  echo "another core named $NAME is already on this analysis client ($(readlink "$L"))" >&2; exit 1
fi
ln -sfn "$SRC" "$L"
if [ -d "$SRC.beside" ]; then ln -sfn "$SRC.beside" "$L.beside"; fi
if [ -n "$LIBS" ] && [ -d "$ROOT/$LIBS" ] && [ ! -d /sysroot/ ] && { [ -L /sysroot ] || [ ! -e /sysroot ]; }; then
  rm -f /sysroot && ln -sfn "$ROOT/$LIBS" /sysroot && echo "sysroot=$LIBS"
fi
exit 0`

// coreHelperRel is a host path's place under GDB_MOUNT_ROOT, or an error when it is outside.
func coreHelperRel(p string) (string, error) {
	root := gdbMountRoot()
	p = path.Clean(p)
	if p == root || !strings.HasPrefix(p, root+"/") || strings.Contains(p, "/../") {
		return "", fmt.Errorf("%s is not under %s (GDB_MOUNT_ROOT)", p, root)
	}
	return strings.TrimPrefix(p, root+"/"), nil
}

// coreHelperAttach links a recorded core into the client.
func (a *App) coreHelperAttach(ctx context.Context, stackID int64, nid, cid string, c coreCollected) error {
	if err := gdbSafeCoreName(c.clientName()); err != nil {
		return err
	}
	host := path.Join(c.CoreDir, c.Core)
	rel, err := coreHelperRel(host)
	if err != nil {
		return err
	}
	libs := ""
	if c.LibDir != "" {
		if l, err := coreHelperRel(c.LibDir); err == nil {
			libs = l
		}
	}
	eng := coreHelperEng(a)
	out, err := engScript(withEngine(ctx, eng), eng, cid, coreHelperAttachScript,
		[]string{"ROOT=" + coreHelperRoot, "REL=" + rel, "NAME=" + c.clientName(), "LIBS=" + libs, "HOSTPATH=" + host})
	if err != nil {
		return fmt.Errorf("link the core into the analysis client: %w", err)
	}
	coreHelpers.update(stackID, nid, false, func(h *coreHelper) {
		if h.Cores == nil {
			h.Cores = map[string]string{}
		}
		h.Cores[c.clientName()] = host
		if strings.Contains(out, "sysroot=") {
			h.Sysroot = c.LibDir
		}
	})
	return nil
}

// ---------------------------------------------------------------- the list

// coreHelperPendingEntries are the recorded cores no client lists yet: not on a hidden client
// that is running, and not in a directory a Linux Client of the stack mounts. seen holds the ids
// already listed. Each is "new" (Analyse), or "preparing" while its client is built.
func (a *App) coreHelperPendingEntries(reg *coreRegistry, seen map[string]bool, visibleDirs map[string]bool) []coreListEntry {
	var out []coreListEntry
	stacks := map[int64]Stack{}
	for _, c := range coreHelpers.collected() {
		if seen[c.ID] || visibleDirs[path.Clean(c.CoreDir)] {
			continue
		}
		st, ok := stacks[c.StackID]
		if !ok {
			s, err := a.store.GetStack(c.StackID)
			if err != nil {
				continue
			}
			st, stacks[c.StackID] = s, s
		}
		seen[c.ID] = true
		key := coreHelperKeyOf(c)
		nid := coreHelperNodeID(key)
		h, ok := coreHelpers.get(st.ID, nid)
		if !ok {
			h = coreHelper{StackID: st.ID, NodeID: nid, Key: key, Major: c.Major}
		}
		tgt := coreHelperTarget(st, h)
		tgt.ContainerID = coreHelperPendingID(st.ID, nid)
		if s := corePrepSnapshot(tgt.ContainerID, coreClientPath(c.clientName())); s == nil && h.ContainerID != "" {
			tgt.ContainerID = h.ContainerID // linked once, on a client since removed
		}
		// Dated by the core writer's clock (a live core) or systemd-coredump's name, not by when
		// it was collected (PXC re-test 4: q1/q2 showed the collection time before Analyse).
		e := coreListEntryOf(reg, tgt, gdbCore{Name: c.clientName(), Size: c.CoreBytes, Modified: c.At, WriterAt: c.WriterAt, BuildIDMatch: true})
		e.Node, e.Client, e.dir = c.SourceLabel, "hidden", path.Clean(c.CoreDir)
		if e.Node == "" {
			e.Node = c.SourceNode
		}
		if e.State == "ready" || e.State == "limited" {
			// Read before, on a client since removed: its results are here; Analyse builds it again.
			e.State = "new"
			if h.Removed != "" {
				e.Note = "the analysis client was removed (" + h.Removed + "): Analyse builds it again"
			}
		}
		out = append(out, e)
	}
	return out
}

// coreHelperRecord is the record of a core on a hidden client, by its name there. A core that is
// linked in but has no record any more is told by the client's own list: its directory and file.
func coreHelperRecord(stackID int64, nid, name string) (coreCollected, bool) {
	for _, c := range coreHelpers.collected() {
		if c.StackID == stackID && c.clientName() == name && coreHelperNodeID(coreHelperKeyOf(c)) == nid {
			return c, true
		}
	}
	if h, ok := coreHelpers.get(stackID, nid); ok && h.Cores[name] != "" {
		return coreCollected{StackID: stackID, CoreDir: path.Dir(h.Cores[name]), Core: path.Base(h.Cores[name])}, true
	}
	return coreCollected{}, false
}

// ---------------------------------------------------------------- idle removal

// coreHelperReaper removes idle clients, and those of stacks that are gone, every few minutes.
func (a *App) coreHelperReaper(ctx context.Context) {
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.coreHelperReap(ctx, time.Now())
		}
	}
}

// coreHelperBusy: a preparation, a reader queued or running, or somebody watching the session.
func (a *App) coreHelperBusy(h coreHelper) bool {
	if h.State == "building" {
		return true
	}
	for name := range h.Cores {
		if s := corePrepSnapshot(h.ContainerID, coreClientPath(name)); s != nil && s.Status == "running" {
			return true
		}
	}
	if coreHelperReadersRunning(h) {
		return true
	}
	busy := false
	if v, ok := a.gdbSessions.Load(h.key()); ok {
		sess := v.(*gdbSession)
		sess.submu.Lock()
		busy = len(sess.subs) > 0
		sess.submu.Unlock()
	}
	return busy
}

// coreHelperCoreBusy: a recorded core is being prepared, or a reader is queued or running on it.
func (a *App) coreHelperCoreBusy(c coreCollected) bool {
	nid := coreHelperNodeID(coreHelperKeyOf(c))
	h, _ := coreHelpers.get(c.StackID, nid)
	for _, k := range []string{coreHelperPendingID(c.StackID, nid), h.ContainerID} {
		if s := corePrepSnapshot(k, coreClientPath(c.clientName())); k != "" && s != nil && s.Status == "running" {
			return true
		}
	}
	busy := false
	coreRunStates.Range(func(k, v any) bool {
		if ks, _ := k.(string); strings.HasPrefix(ks, c.ID+"@") {
			cs := v.(*coreRunState)
			cs.mu.Lock()
			busy = cs.working || len(cs.queue) > 0
			cs.mu.Unlock()
		}
		return !busy
	})
	return busy
}

// coreHelperReadersRunning: a reader queued or running on one of the client's cores.
func coreHelperReadersRunning(h coreHelper) bool {
	busy := false
	prefix := fmt.Sprintf("%d~%s~", h.StackID, h.NodeID)
	coreRunStates.Range(func(k, v any) bool {
		if ks, _ := k.(string); strings.HasPrefix(ks, prefix) {
			cs := v.(*coreRunState)
			cs.mu.Lock()
			busy = cs.working || len(cs.queue) > 0
			cs.mu.Unlock()
		}
		return !busy
	})
	return busy
}

// coreHelperReap removes the clients idle past CORE_CLIENT_IDLE at now, and forgets those whose
// stack is gone. It returns the keys of the clients removed.
func (a *App) coreHelperReap(ctx context.Context, now time.Time) []string {
	idle := coreHelperIdle()
	eng := coreHelperEng(a)
	var removed []string
	for _, h := range coreHelpers.all() {
		if _, err := a.store.GetStack(h.StackID); err != nil {
			if h.ContainerID != "" {
				eng.ContainerRemove(withEngine(ctx, eng), h.ContainerID)
			}
			coreHelpers.forgetStack(h.StackID)
			removed = append(removed, h.key())
			continue
		}
		if idle == 0 || h.ContainerID == "" || h.State != "ready" {
			continue
		}
		if a.coreHelperBusy(h) {
			coreHelpers.touch(h.StackID, h.NodeID)
			continue
		}
		if now.Sub(h.LastUsed) < idle {
			continue
		}
		a.coreHelperDiscard(ctx, h, "idle for "+coreHelperIdleText(idle))
		removed = append(removed, h.key())
	}
	return removed
}

func coreHelperIdleText(d time.Duration) string {
	if d%time.Hour == 0 {
		return fmt.Sprintf("%d h", int(d/time.Hour))
	}
	return fmt.Sprintf("%d min", int(d/time.Minute))
}
