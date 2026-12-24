package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// helperEngine is a fake Docker host for the hidden analysis client: it records the containers it
// is asked for, and answers the preparation's scripts as prepEngine does.
type helperEngine struct {
	*prepEngine
	hmu      sync.Mutex
	arch     string
	mem      int64
	specs    []ContainerSpec
	removed  []string
	attached []map[string]string
	setup    int
	dead     map[string]bool
	n        int
	dropEnv  []string // the env coreHelperDropCacheScript last ran with
}

func (e *helperEngine) ImageExists(context.Context, string) (bool, error) { return true, nil }
func (e *helperEngine) HostArch(context.Context) string                   { return e.arch }
func (e *helperEngine) HostResources(context.Context) (int, int64)        { return 8, e.mem }
func (e *helperEngine) VolumeCreate(context.Context, string) error        { return nil }
func (e *helperEngine) ContainerByName(context.Context, string) (string, bool, error) {
	return "", false, nil
}
func (e *helperEngine) ContainerCreate(_ context.Context, spec ContainerSpec) (string, error) {
	e.hmu.Lock()
	defer e.hmu.Unlock()
	e.specs = append(e.specs, spec)
	e.n++
	return "cid-helper-" + string(rune('0'+e.n)), nil
}
func (e *helperEngine) ContainerStart(context.Context, string) error { return nil }
func (e *helperEngine) WaitSystemd(context.Context, string, time.Duration) error {
	return nil
}
func (e *helperEngine) ContainerRemove(_ context.Context, id string) {
	e.hmu.Lock()
	defer e.hmu.Unlock()
	e.removed = append(e.removed, id)
	if e.dead == nil {
		e.dead = map[string]bool{}
	}
	e.dead[id] = true
}
func (e *helperEngine) Exec(ctx context.Context, id string, cmd []string, env []string) (ExecResult, error) {
	script := cmd[len(cmd)-1]
	e.hmu.Lock()
	dead := e.dead[id]
	switch {
	case script == coreHelperAttachScript:
		m := map[string]string{"cid": id}
		for _, kv := range env {
			k, v, _ := strings.Cut(kv, "=")
			m[k] = v
		}
		e.attached = append(e.attached, m)
		e.hmu.Unlock()
		return ExecResult{Stdout: "sysroot=" + m["LIBS"] + "\n"}, nil
	case script == coreHelperSetupScript:
		e.setup++
	case script == coreHelperDropCacheScript:
		e.dropEnv = append([]string(nil), env...)
		e.hmu.Unlock()
		return ExecResult{Stdout: "1048576\n"}, nil
	}
	e.hmu.Unlock()
	if dead {
		return ExecResult{Code: 1}, nil
	}
	return e.prepEngine.Exec(ctx, id, cmd, env)
}

// helperState gives the test its own registry file.
func helperState(t *testing.T) {
	coreHelpers.reset()
	old := coreHelperStatePath
	p := t.TempDir() + "/_clients.json"
	coreHelperStatePath = func() string { return p }
	t.Cleanup(func() { coreHelperStatePath = old; coreHelpers.reset() })
}

func newHelperTest(t *testing.T) (*App, *helperEngine, Stack) {
	t.Helper()
	helperState(t)
	t.Cleanup(coreHelpers.reset)
	t.Setenv(gdbMountRootEnv, "/srv/coredumps")
	t.Setenv(coreHelperIdleEnv, "")
	t.Setenv(coreHelperMemEnv, "")
	store, err := OpenStore(t.TempDir() + "/h.db")
	if err != nil {
		t.Fatal(err)
	}
	app := &App{store: store}
	eng := &helperEngine{arch: "x86_64", mem: 16 << 30, prepEngine: &prepEngine{
		core: pxcTestCore(), memkb: "8000000",
		server: "@@SERVER percona-server-server 8.4.13-13.1.el9\n",
		pkgs: map[string]string{
			"percona-server-server-debuginfo": "@@PKG ok repo-enabled percona-server-server-debuginfo-8.4.13-13.1.el9.x86_64",
			"percona-server-debuginfo":        "@@PKG ok repo-enabled percona-server-debuginfo-8.4.13-13.1.el9.x86_64",
			"percona-server-debugsource":      "@@PKG ok repo-enabled percona-server-debugsource-8.4.13-13.1.el9.x86_64",
		}}}
	old := coreHelperEng
	coreHelperEng = func(*App) Engine { return eng }
	t.Cleanup(func() { coreHelperEng = old })
	st, err := store.CreateStack("lab", "2h", nil, []byte(`{"nodes":[{"id":"ps1","type":"ps","label":"ps1"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	return app, eng, st
}

func helperCore(stackID int64, name, version, arch string) coreCollected {
	return coreCollected{
		CoreDir: "/srv/coredumps/dbcanvas/lab-ps1/cores", LibDir: "/srv/coredumps/dbcanvas/lab-ps1/libs", Core: name,
		Engine: "mysql", Product: "ps", Major: "8.4", Version: version, OS: "oraclelinux", OSVersion: "9", Arch: arch,
		StackID: stackID, SourceNode: "ps1", SourceLabel: "ps1", At: "2026-12-22T10:00:00Z", CoreBytes: 1 << 20,
	}
}

// One client per stack and build: the same product, version-release, OS and architecture share
// it; any of them different is another client.
func TestCoreHelperKeysAndRecord(t *testing.T) {
	helperState(t)
	a := helperCore(7, "core.1", "8.4.13-13.1", "amd64")
	b := helperCore(7, "core.2", "8.4.13-13.1", "amd64")
	b.CoreDir = "/srv/coredumps/dbcanvas/lab-ps2/cores" // another node, the same build
	if coreHelperNodeID(coreHelperKeyOf(a)) != coreHelperNodeID(coreHelperKeyOf(b)) {
		t.Error("the same build must share its client")
	}
	for _, d := range []func(c *coreCollected){
		func(c *coreCollected) { c.Version = "8.4.13-13.2" },
		func(c *coreCollected) { c.OSVersion = "8" },
		func(c *coreCollected) { c.Arch = "arm64" },
		func(c *coreCollected) { c.Product = "pxc" },
	} {
		c := a
		d(&c)
		if coreHelperNodeID(coreHelperKeyOf(c)) == coreHelperNodeID(coreHelperKeyOf(a)) {
			t.Errorf("%+v must not share the client of %+v", coreHelperKeyOf(c), coreHelperKeyOf(a))
		}
	}
	nid := coreHelperNodeID(coreHelperKeyOf(a))
	if !coreIsHelperNode(nid) || coreIsHelperNode("ps1") {
		t.Errorf("node id %q", nid)
	}
	coreRecordCollected(&a)
	if want := "7~" + nid + "~core.1"; a.ID != want {
		t.Errorf("id %q, want %q", a.ID, want)
	}
	if _, err := parseCoreID(a.ID); err != nil {
		t.Errorf("the id must parse: %v", err)
	}
	again := a
	again.CoreBytes = 42
	coreRecordCollected(&again)
	if cs := coreHelpers.collected(); len(cs) != 1 || cs[0].CoreBytes != 42 {
		t.Errorf("a core collected again replaces its record: %+v", cs)
	}
	// Kept across a restart.
	coreHelpers.reset()
	if cs := coreHelpers.collected(); len(cs) != 1 || cs[0].ID != a.ID {
		t.Errorf("records not kept on disk: %+v", cs)
	}
	coreHelpers.forgetStack(7)
	if cs := coreHelpers.collected(); len(cs) != 0 {
		t.Errorf("a removed stack's cores are forgotten: %+v", cs)
	}
}

func TestCoreHelperMemoryAndPlatform(t *testing.T) {
	t.Setenv(coreHelperMemEnv, "")
	if mb, w := coreHelperMemory("ps", 32<<30); mb != 8*1024 || w != "" {
		t.Errorf("MySQL on 32 GB: %d %q", mb, w)
	}
	if mb, w := coreHelperMemory("ps", 6<<30); mb != 4*1024 || !strings.Contains(w, "6 GB") {
		t.Errorf("MySQL on 6 GB must get 4 GB and a warning: %d %q", mb, w)
	}
	if mb, w := coreHelperMemory("ppg", 6<<30); mb != 4*1024 || w != "" {
		t.Errorf("PostgreSQL on 6 GB: %d %q", mb, w)
	}
	if _, w := coreHelperMemory("ps", 0); w != "" {
		t.Error("an unknown host size warns of nothing")
	}
	t.Setenv(coreHelperMemEnv, "12")
	if mb, _ := coreHelperMemory("valkey", 64<<30); mb != 12*1024 {
		t.Errorf("CORE_CLIENT_MEMORY_GB: %d", mb)
	}
	if p, emu := coreHelperPlatform("amd64", "x86_64"); p != "" || emu {
		t.Errorf("same arch: %q %v", p, emu)
	}
	if p, emu := coreHelperPlatform("arm64", "x86_64"); p != "linux/arm64" || !emu {
		t.Errorf("arm64 core on amd64: %q %v", p, emu)
	}
	if p, emu := coreHelperPlatform("amd64", "aarch64"); p != "linux/amd64" || !emu {
		t.Errorf("amd64 core on arm64: %q %v", p, emu)
	}
}

func TestCoreHelperIdleSetting(t *testing.T) {
	for v, want := range map[string]time.Duration{"": 2 * time.Hour, "90": 90 * time.Minute, "45m": 45 * time.Minute, "0": 0, "junk": 2 * time.Hour} {
		t.Setenv(coreHelperIdleEnv, v)
		if got := coreHelperIdle(); got != want {
			t.Errorf("%q: %v, want %v", v, got, want)
		}
	}
}

// The run path on a fake Docker host: built once with the mounts, the cache volume, the memory
// and the platform; the core linked in; the preparation shows the client step first; a second
// core of the build reuses the client; another build gets its own.
func TestCoreHelperRunBuildsAndReuses(t *testing.T) {
	app, eng, st := newHelperTest(t)
	c1 := helperCore(st.ID, "core.1", "8.4.13-13.1", "arm64") // an arm64 node's core on an amd64 host
	coreRecordCollected(&c1)
	prep := app.coreHelperRun(context.Background(), st, c1, false)
	if prep == nil {
		t.Fatal("no preparation")
	}
	if len(eng.specs) != 1 {
		t.Fatalf("containers created: %d", len(eng.specs))
	}
	nid := coreHelperNodeID(coreHelperKeyOf(c1))
	sp := eng.specs[0]
	if sp.Name != containerName(st.ID, nid) {
		t.Errorf("name %q: must carry the stack's prefix so teardown sweeps it", sp.Name)
	}
	if !sliceHas(sp.Binds, "/srv/coredumps:"+coreHelperRoot+":ro") {
		t.Errorf("the mount root must be read-only: %v", sp.Binds)
	}
	if !sliceHas(sp.Binds, corePrepCacheVolume+":"+corePrepCacheDir) {
		t.Errorf("the cache volume is not mounted: %v", sp.Binds)
	}
	if sp.Platform != "linux/arm64" || sp.MemoryMB != 8*1024 || !sp.Privileged {
		t.Errorf("platform %q memory %d privileged %v", sp.Platform, sp.MemoryMB, sp.Privileged)
	}
	if eng.setup != 1 {
		t.Errorf("the package cache setup ran %d times", eng.setup)
	}
	if len(eng.attached) != 1 || eng.attached[0]["REL"] != "dbcanvas/lab-ps1/cores/core.1" ||
		eng.attached[0]["LIBS"] != "dbcanvas/lab-ps1/libs" || eng.attached[0]["ROOT"] != coreHelperRoot {
		t.Errorf("attach: %+v", eng.attached)
	}
	if prep.Steps[0].ID != corePrepClient || prep.Steps[0].State != "warn" || !strings.Contains(prep.Steps[0].Detail, "emulated") {
		t.Errorf("the client step comes first and warns of emulation: %+v", prep.Steps[0])
	}
	// The Analyse that built the client says so, with the build detail (PXC re-test 4: every
	// Analyse said "reused", the builder too).
	if d := prep.Steps[0].Detail; !strings.HasPrefix(d, "built ") || !strings.Contains(d, "GB of memory") || strings.Contains(d, "reused") {
		t.Errorf("the building Analyse: %q", d)
	}
	if prep.Status != "ready" {
		t.Errorf("status %s %+v", prep.Status, prep.Steps)
	}
	h, ok := coreHelpers.get(st.ID, nid)
	if !ok || h.State != "ready" || h.ContainerID == "" || h.Cores["core.1"] == "" || !h.Emulated || h.Sysroot != c1.LibDir {
		t.Fatalf("client %+v", h)
	}
	tg := app.coreHelperTargets()
	if len(tg) != 1 || !tg[0].Hidden || tg[0].NodeID != nid || tg[0].ContainerID != h.ContainerID {
		t.Errorf("targets %+v", tg)
	}

	// A second core of the build, from another node: the same client.
	c2 := helperCore(st.ID, "core.2", "8.4.13-13.1", "arm64")
	c2.CoreDir = "/srv/coredumps/dbcanvas/lab-ps2/cores"
	coreRecordCollected(&c2)
	if p := app.coreHelperRun(context.Background(), st, c2, false); p == nil || p.Steps[0].ID != corePrepClient {
		t.Fatalf("second core: %+v", p)
	} else if d := p.Steps[0].Detail; !strings.HasPrefix(d, "reused "+h.Container+" (built at ") || !strings.Contains(d, "GB of memory") {
		t.Errorf("the reusing Analyse names the client and how it was built: %q", d)
	}
	if len(eng.specs) != 1 {
		t.Errorf("a second core of the build must reuse the client: %d containers", len(eng.specs))
	}
	if len(eng.attached) != 2 || eng.attached[1]["cid"] != h.ContainerID {
		t.Errorf("second attach %+v", eng.attached)
	}

	// Another version: another client.
	c3 := helperCore(st.ID, "core.3", "8.4.14-14.1", "amd64")
	coreRecordCollected(&c3)
	app.coreHelperRun(context.Background(), st, c3, false)
	if len(eng.specs) != 2 || eng.specs[1].Platform != "" {
		t.Errorf("another build gets its own client, native: %+v", eng.specs)
	}

	// A client whose container is gone is built again.
	eng.dead = map[string]bool{h.ContainerID: true}
	app.coreHelperRun(context.Background(), st, c1, false)
	if len(eng.specs) != 3 {
		t.Errorf("a dead client must be built again: %d", len(eng.specs))
	}
}

// Idle removal: a client unused past CORE_CLIENT_IDLE goes (its container removed, its record
// kept as removed), a busy one stays, and its core is offered Analyse again. A removed stack's
// clients go whatever their age.
func TestCoreHelperIdleRemoval(t *testing.T) {
	app, eng, st := newHelperTest(t)
	c := helperCore(st.ID, "core.1", "8.4.13-13.1", "amd64")
	coreRecordCollected(&c)
	app.coreHelperRun(context.Background(), st, c, false)
	nid := coreHelperNodeID(coreHelperKeyOf(c))
	h, _ := coreHelpers.get(st.ID, nid)
	cid := h.ContainerID

	// Let the readers Analyse queued finish (the fake answers nothing; they fail).
	deadline := time.Now().Add(20 * time.Second)
	for app.coreHelperBusy(h) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if got := app.coreHelperReap(context.Background(), time.Now().Add(time.Hour)); len(got) != 0 {
		t.Errorf("an hour is not idle under the default 2 h: %v", got)
	}
	// Busy: a reader queued on one of its cores.
	cs := coreStateFor(coreID{StackID: st.ID, NodeID: nid, Core: "core.1"}, h.BuildID)
	cs.mu.Lock()
	cs.queue = append(cs.queue, "x")
	cs.mu.Unlock()
	if got := app.coreHelperReap(context.Background(), time.Now().Add(3*time.Hour)); len(got) != 0 {
		t.Errorf("a busy client must stay: %v", got)
	}
	cs.mu.Lock()
	cs.queue = nil
	cs.mu.Unlock()
	if got := app.coreHelperReap(context.Background(), time.Now().Add(3*time.Hour)); len(got) != 1 {
		t.Fatalf("an idle client must go: %v", got)
	}
	if !sliceHas(eng.removed, cid) {
		t.Errorf("container not removed: %v", eng.removed)
	}
	h, ok := coreHelpers.get(st.ID, nid)
	if !ok || h.State != "removed" || h.ContainerID != "" || !strings.Contains(h.Removed, "idle for 2 h") {
		t.Errorf("record after removal %+v", h)
	}
	if len(app.coreHelperTargets()) != 0 {
		t.Error("a removed client is not a target")
	}
	es := app.coreHelperPendingEntries(nil, map[string]bool{}, map[string]bool{})
	if len(es) != 1 || es[0].State != "new" || es[0].Client != "hidden" || es[0].Node != "ps1" || es[0].ID != c.ID {
		t.Errorf("the core is offered Analyse again: %+v", es)
	}

	// The stack goes: its client records go.
	app.coreHelperRun(context.Background(), st, c, false)
	if err := app.store.DeleteStack(st.ID); err != nil {
		t.Fatal(err)
	}
	app.coreHelperReap(context.Background(), time.Now())
	if _, ok := coreHelpers.get(st.ID, nid); ok || len(coreHelpers.collected()) != 0 {
		t.Error("a removed stack's client and cores must be forgotten")
	}
}

// The core endpoints reach a hidden client through gdbContext; one removed for being idle still
// answers reads from the host cache and refuses what needs gdb.
func TestCoreHelperContext(t *testing.T) {
	app, _, st := newHelperTest(t)
	c := helperCore(st.ID, "core.1", "8.4.13-13.1", "amd64")
	coreRecordCollected(&c)
	nid := coreHelperNodeID(coreHelperKeyOf(c))
	req := func(method, url string) (*httptest.ResponseRecorder, gdbTarget, bool) {
		r := httptest.NewRequest(method, url, nil)
		r = withPrincipal(r, principal{User: User{ID: 1}})
		r.SetPathValue("id", strings.TrimSpace(strings.Split(c.ID, "~")[0]))
		r.SetPathValue("nid", nid)
		if strings.Contains(url, "coreclient-0000000000") {
			r.SetPathValue("nid", "coreclient-0000000000")
		}
		w := httptest.NewRecorder()
		tgt, ok := app.gdbContext(w, r)
		return w, tgt, ok
	}
	// Never built: reads answer (nothing yet), the session is refused.
	if _, tgt, ok := req("GET", "/api/gdb/cores/"+c.ID+"/readers"); !ok || !tgt.Hidden || tgt.ContainerID != "" || tgt.Product != "ps" {
		t.Errorf("read before the build: %v %+v", ok, tgt)
	}
	if w, _, ok := req("GET", "/api/stacks/1/nodes/"+nid+"/gdb/ws"); ok || w.Code != http.StatusConflict {
		t.Errorf("session before the build: %v %d", ok, w.Code)
	}
	app.coreHelperRun(context.Background(), st, c, false)
	if _, tgt, ok := req("GET", "/api/stacks/1/nodes/"+nid+"/gdb/ws"); !ok || tgt.ContainerID == "" || tgt.Label == "" {
		t.Errorf("session on the built client: %v %+v", ok, tgt)
	}
	if w, _, ok := req("GET", "/api/stacks/1/nodes/coreclient-0000000000/gdb/cores"); ok || w.Code != http.StatusNotFound {
		t.Errorf("an unknown client: %v %d", ok, w.Code)
	}
}

// An uploaded core no client mounts is recorded for a stack's hidden client and analysed there.
func TestCoreHelperUploadHook(t *testing.T) {
	app, eng, st := newHelperTest(t)
	b := helperCore(0, "core.5", "8.0.43-34.1", "amd64")
	b.CoreDir, b.LibDir, b.SourceLabel, b.SourceNode = "/srv/coredumps/dbcanvas/upload-x-1-2/cores", "/srv/coredumps/dbcanvas/upload-x-1-2/libs", "", ""
	r := httptest.NewRequest("POST", "/api/gdb/cores/upload~u1~core.5/analyse", nil)
	r.SetPathValue("core", "upload~u1~core.5")
	w := httptest.NewRecorder()
	if !coreHelperUploadAnalyse(app, w, r, b) || w.Code != http.StatusAccepted {
		t.Fatalf("analyse: %d %s", w.Code, w.Body)
	}
	nid := coreHelperNodeID(coreHelperKeyOf(b))
	if !strings.Contains(w.Body.String(), coreID{StackID: st.ID, NodeID: nid, Core: "core.5"}.String()) {
		t.Errorf("answer %s", w.Body)
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		h, _ := coreHelpers.get(st.ID, nid)
		if s := corePrepSnapshot(h.ContainerID, coreClientPath("core.5")); h.ContainerID != "" && s != nil && s.Status != "running" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	eng.hmu.Lock()
	n := len(eng.attached)
	eng.hmu.Unlock()
	if n != 1 {
		t.Errorf("the uploaded core was not linked into a built client: %d", n)
	}
	if cs := coreHelpers.collected(); len(cs) != 1 || cs[0].StackID != st.ID || cs[0].SourceLabel != "upload" {
		t.Errorf("record %+v", cs)
	}
}

// A hidden client is removed on request (DELETE …/coreclient), refused while readers run on its
// cores, and rebuilt (POST …/coreclient/rebuild) into a new container; dropCache deletes its
// build's packages from the cache volume.
func TestCoreHelperRemoveAndRebuild(t *testing.T) {
	app, eng, st := newHelperTest(t)
	c := helperCore(st.ID, "core.1", "8.4.13-13.1", "amd64")
	coreRecordCollected(&c)
	nid := coreHelperNodeID(coreHelperKeyOf(c))
	call := func(h http.HandlerFunc, method, query string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/stacks/x/nodes/"+nid+"/coreclient"+query, nil)
		r = withPrincipal(r, principal{User: User{ID: 1}})
		r.SetPathValue("id", itoa64(st.ID))
		r.SetPathValue("nid", nid)
		w := httptest.NewRecorder()
		h(w, r)
		return w
	}
	if w := call(app.handleCoreHelperDelete, "DELETE", ""); w.Code != http.StatusNotFound {
		t.Errorf("never built: %d %s", w.Code, w.Body.String())
	}
	app.coreHelperRun(context.Background(), st, c, false)
	h, _ := coreHelpers.get(st.ID, nid)
	if h.State != "ready" || h.ContainerID == "" {
		t.Fatalf("not built: %+v", h)
	}

	// The analysis started its own readers: they end first, so only the ones below are running.
	for end := time.Now().Add(15 * time.Second); coreHelperReadersRunning(h); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the readers the analysis started did not end")
		}
	}

	// Readers running on one of its cores: refused.
	id := coreID{StackID: st.ID, NodeID: nid, Core: "core.1"}
	cs := &coreRunState{id: id, runs: map[string]*coreRun{}, queue: []string{"any.process"}}
	coreRunStates.Store(id.String(), cs)
	defer coreRunStates.Delete(id.String())
	if w := call(app.handleCoreHelperDelete, "DELETE", ""); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "readers") {
		t.Errorf("readers running: %d %s", w.Code, w.Body.String())
	}
	cs.mu.Lock()
	cs.queue = nil
	cs.mu.Unlock()

	// Listed with its state.
	r := httptest.NewRequest("GET", "/api/gdb/clients", nil)
	r = withPrincipal(r, principal{User: User{ID: 1}})
	w := httptest.NewRecorder()
	app.handleCoreHelperList(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"nodeId":"`+nid+`"`) || !strings.Contains(w.Body.String(), `"state":"ready"`) {
		t.Errorf("list: %d %s", w.Code, w.Body.String())
	}

	// Removed, with its build's packages.
	w = call(app.handleCoreHelperDelete, "DELETE", "?dropCache=1")
	if w.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	if !sliceHas(eng.removed, h.ContainerID) {
		t.Errorf("the container was not removed: %v", eng.removed)
	}
	if env := eng.dropEnv; !sliceHas(env, "K="+coreHelperCacheKey(h.Key)) {
		t.Errorf("the cache of the build was not dropped: %v", env)
	}
	h2, _ := coreHelpers.get(st.ID, nid)
	if h2.State != "removed" || h2.ContainerID != "" || h2.Removed != "removed on request" {
		t.Errorf("after delete: %+v", h2)
	}
	// Its core is offered Analyse again.
	if es := app.coreHelperPendingEntries(nil, map[string]bool{}, map[string]bool{}); len(es) != 1 || es[0].State != "new" {
		t.Errorf("pending after delete: %+v", es)
	}

	// Rebuild: a new container for the same build.
	n := len(eng.specs)
	if w := call(app.handleCoreHelperRebuild, "POST", ""); w.Code != http.StatusAccepted {
		t.Fatalf("rebuild: %d %s", w.Code, w.Body.String())
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		h3, _ := coreHelpers.get(st.ID, nid)
		if h3.State == "ready" && h3.ContainerID != "" {
			if len(eng.specs) != n+1 || !strings.HasPrefix(h3.Step.Detail, "built ") {
				t.Errorf("rebuilt: %d specs, %+v", len(eng.specs), h3.Step)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not rebuilt: %+v", h3)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// A Linux Client's id is not a hidden client.
	nid = "lc1"
	if w := call(app.handleCoreHelperDelete, "DELETE", ""); w.Code != http.StatusBadRequest {
		t.Errorf("not a coreclient: %d", w.Code)
	}
}

// A collected live core is dated by the core writer's clock before Analyse, not by when it was
// collected (PXC re-test 4: q1/q2 showed the collection time).
func TestCoreHelperPendingDatedByWriter(t *testing.T) {
	app, _, st := newHelperTest(t)
	c := helperCore(st.ID, "core.mysqld.live.1797927541", "8.4.13-13.1", "amd64")
	c.At = "2026-12-22T08:19:12Z" // collected
	c.WriterAt = coreWriterAtText("1797927542.3")
	coreRecordCollected(&c)
	es := app.coreHelperPendingEntries(nil, map[string]bool{}, map[string]bool{})
	if len(es) != 1 || es[0].At != c.WriterAt || es[0].How != "live" || es[0].At == c.At {
		t.Fatalf("entries %+v (writer %s)", es, c.WriterAt)
	}
	if coreWriterAtText("x") != "" || coreWriterAtText("0") != "" {
		t.Error("not a time")
	}
}
