package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// netHelperEngine is the hidden client's fake Docker host with an Intranet on the stack network,
// a node exec that records what it ran, and a server install that can be made slow.
type netHelperEngine struct {
	*helperEngine
	nmu      sync.Mutex
	envs     map[string][]string // script -> the env it last ran with
	execArgv []string
	execCID  string
	// install: when set, the server script blocks until its context ends and the probe answers
	// probeBytes (a func, so a test can make it move or stand still).
	hang       bool
	probeBytes func() int64
	killed     int
}

func (e *netHelperEngine) ContainerIP(_ context.Context, id, network string) (string, error) {
	if id == "cid-intranet" {
		return "172.30.0.2", nil
	}
	return "", errors.New("no such container")
}

func (e *netHelperEngine) Exec(ctx context.Context, id string, cmd []string, env []string) (ExecResult, error) {
	script := cmd[len(cmd)-1]
	e.nmu.Lock()
	if e.envs == nil {
		e.envs = map[string][]string{}
	}
	e.envs[script] = append([]string(nil), env...)
	hang, pb := e.hang, e.probeBytes
	e.nmu.Unlock()
	switch {
	case script == coreInstallProbeScript:
		b := int64(0)
		if pb != nil {
			b = pb()
		}
		return ExecResult{Stdout: "bytes " + itoa64(b) + "\nfiles 2\nproxy http://intranet.example.net:3128\n"}, nil
	case script == coreHelperDiagScript:
		return ExecResult{Stdout: "@@SECTION processes\n1 dnf\n@@SECTION downloads\nbytes 1\n"}, nil
	case script == coreHelperProxyResolverScript && id == "cid-intranet":
		return ExecResult{Stdout: "# the Intranet proxy (" + strings.TrimPrefix(env[0], "PROXY=") + ", Squid on this node) resolves …\nhosts file: 15.204.182.114 repo.percona.com\n"}, nil
	case script == coreInstallKillScript:
		e.nmu.Lock()
		e.killed++
		e.nmu.Unlock()
		return ExecResult{}, nil
	case script == corePrepBaseRHEL && hang:
		<-ctx.Done()
		return ExecResult{}, ctx.Err()
	}
	return e.helperEngine.Exec(ctx, id, cmd, env)
}

func (e *netHelperEngine) ExecInput(_ context.Context, id, _ string, cmd, _ []string, _ []byte) (ExecResult, error) {
	e.nmu.Lock()
	defer e.nmu.Unlock()
	e.execCID, e.execArgv = id, append([]string(nil), cmd...)
	return ExecResult{Stdout: "ok\n"}, nil
}

func (e *netHelperEngine) envOf(script string) []string {
	e.nmu.Lock()
	defer e.nmu.Unlock()
	return e.envs[script]
}

func itoa64(v int64) string { return strconv.FormatInt(v, 10) }

// newNetHelperTest is newHelperTest with the stack's Intranet deployed and running.
func newNetHelperTest(t *testing.T, intranet bool) (*App, *netHelperEngine, Stack) {
	t.Helper()
	app, heng, st := newHelperTest(t)
	eng := &netHelperEngine{helperEngine: heng}
	coreHelperEng = func(*App) Engine { return eng }
	if intranet {
		design := `{"nodes":[{"id":"in1","type":"intranet","label":"intranet"},{"id":"ps1","type":"ps","label":"ps1"}]}`
		if err := app.store.UpdateStack(st.ID, st.Name, []byte(design)); err != nil {
			t.Fatal(err)
		}
		app.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: "in1", ContainerID: "cid-intranet", State: DeployRunning})
		st, _ = app.store.GetStack(st.ID)
	}
	return app, eng, st
}

// (1) With an Intranet, the hidden client is on the stack network, resolves through the
// Intranet and downloads through its Squid proxy, as a Linux Client with useProxy does.
func TestCoreHelperUsesIntranetProxy(t *testing.T) {
	t.Setenv("DOMAIN", "example.net")
	app, eng, st := newNetHelperTest(t, true)
	c := helperCore(st.ID, "core.1", "8.4.13-13.1", "amd64")
	coreRecordCollected(&c)
	prep := app.coreHelperRun(context.Background(), st, c, false)
	if prep == nil || prep.Status != "ready" {
		t.Fatalf("prep %+v", prep)
	}
	sp := eng.specs[0]
	if sp.Network != networkName(st.ID) || !sliceHas(sp.DNS, "172.30.0.2") || !sliceHas(sp.DNSSearch, "example.net") {
		t.Errorf("not on the stack network with the Intranet's DNS: %+v", sp)
	}
	want := "PROXY=http://intranet.example.net:3128"
	if env := eng.envOf(pkgProxyRHEL); !sliceHas(env, want) {
		t.Errorf("dnf proxy not configured: %v", env)
	}
	if env := eng.envOf(corePrepBaseRHEL); !sliceHas(env, "https_proxy=http://intranet.example.net:3128") {
		t.Errorf("the install script's curl is not sent through the proxy: %v", env)
	}
	if env := eng.envOf(corePkgRHEL); !sliceHas(env, "https_proxy=http://intranet.example.net:3128") {
		t.Errorf("the debug package's curl is not sent through the proxy: %v", env)
	}
	h, _ := coreHelpers.get(st.ID, coreHelperNodeID(coreHelperKeyOf(c)))
	if h.Proxy != "http://intranet.example.net:3128" || !strings.Contains(h.Step.Detail, "Intranet proxy") {
		t.Errorf("proxy %q, client step %+v", h.Proxy, h.Step)
	}
}

// Without an Intranet the client is built as before: straight to the repositories.
func TestCoreHelperDirectWithoutIntranet(t *testing.T) {
	app, eng, st := newNetHelperTest(t, false)
	c := helperCore(st.ID, "core.1", "8.4.13-13.1", "amd64")
	coreRecordCollected(&c)
	app.coreHelperRun(context.Background(), st, c, false)
	sp := eng.specs[0]
	if sp.Network != "" || len(sp.DNS) != 0 {
		t.Errorf("no Intranet: default network expected, %+v", sp)
	}
	if eng.envOf(pkgProxyRHEL) != nil {
		t.Error("no proxy to configure without an Intranet")
	}
	for _, kv := range eng.envOf(corePrepBaseRHEL) {
		if strings.HasPrefix(kv, "https_proxy=") {
			t.Errorf("proxy env without an Intranet: %s", kv)
		}
	}
	h, _ := coreHelpers.get(st.ID, coreHelperNodeID(coreHelperKeyOf(c)))
	if h.Proxy != "" {
		t.Errorf("proxy %q", h.Proxy)
	}
}

// An Intranet that is not running: direct, with a warning that says so.
func TestCoreHelperIntranetDown(t *testing.T) {
	app, eng, st := newNetHelperTest(t, true)
	app.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: "in1", ContainerID: "cid-intranet", State: DeployStopped})
	c := helperCore(st.ID, "core.1", "8.4.13-13.1", "amd64")
	coreRecordCollected(&c)
	prep := app.coreHelperRun(context.Background(), st, c, false)
	if eng.specs[0].Network != "" {
		t.Errorf("network %q", eng.specs[0].Network)
	}
	if prep == nil || !strings.Contains(prep.Steps[0].Detail, "Intranet is not running") {
		t.Errorf("client step %+v", prep.Steps[0])
	}
}

// (2) Progress: while a script runs, the bytes and the rate go to the install step's detail.
func TestCoreInstallExecProgress(t *testing.T) {
	old := coreInstallPoll
	coreInstallPoll = 10 * time.Millisecond
	t.Cleanup(func() { coreInstallPoll = old })
	t.Setenv(coreInstallStallEnv, "")
	eng := &netHelperEngine{helperEngine: &helperEngine{prepEngine: &prepEngine{}}, hang: true}
	var mu sync.Mutex
	b := int64(1000)
	eng.probeBytes = func() int64 { mu.Lock(); defer mu.Unlock(); b += 3 << 20; return b }
	app := &App{}
	ctx, cancel := context.WithTimeout(withEngine(context.Background(), eng), 150*time.Millisecond)
	defer cancel()
	var seen []coreInstallProgress
	_, err := app.coreInstallExec(ctx, "cid", []string{"bash", "-c", corePrepBaseRHEL}, nil, func(p coreInstallProgress) {
		mu.Lock()
		seen = append(seen, p)
		mu.Unlock()
	})
	if err == nil || errors.Is(err, errCoreInstallStalled) {
		t.Fatalf("moving downloads must not stall: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) < 2 || seen[len(seen)-1].Downloaded < 3<<20 || seen[len(seen)-1].Rate <= 0 {
		t.Fatalf("progress %+v", seen)
	}
	if s := seen[len(seen)-1].String(); !strings.Contains(s, "MB downloaded") || !strings.Contains(s, "/s") {
		t.Errorf("progress text %q", s)
	}
}

// (2) Stall: nothing moves for CORE_INSTALL_STALL: the package manager is stopped and the install
// step fails naming the repository and the proxy, instead of hanging for half an hour.
func TestCorePrepareInstallStalls(t *testing.T) {
	old := coreInstallPoll
	coreInstallPoll = 10 * time.Millisecond
	t.Cleanup(func() { coreInstallPoll = old })
	t.Setenv(coreInstallStallEnv, "80ms")
	if coreInstallStall() != 80*time.Millisecond {
		t.Fatal(coreInstallStall())
	}
	eng := &netHelperEngine{helperEngine: &helperEngine{prepEngine: &prepEngine{core: pxcTestCore(), memkb: "8000000"}}, hang: true}
	eng.probeBytes = func() int64 { return 5 << 20 }
	app := &App{}
	ctx := withEngine(context.Background(), eng)
	done := make(chan *corePrepState, 1)
	go func() {
		done <- app.corePrepare(ctx, "cid-1", corePrepInput{Core: "/coredumps/core.1", Version: "8.4.13-13", OS: "oraclelinux",
			Proxy: "http://intranet.example.net:3128"}, nil)
	}()
	var st *corePrepState
	select {
	case st = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the install hung")
	}
	s := st.step(corePrepInstall)
	if s.State != "failed" || !strings.Contains(s.Detail, "no package data arrived") ||
		!strings.Contains(s.Detail, "http://intranet.example.net:3128") || !strings.Contains(s.Detail, "slow or not answering") {
		t.Errorf("install step %+v", s)
	}
	if eng.killed == 0 {
		t.Error("the package manager was not stopped")
	}
	if st.Status == "ready" || !st.SymbolsOnly {
		t.Errorf("status %s symbolsOnly %v", st.Status, st.SymbolsOnly)
	}
	if v := []string{"0", "15", "15m", "x"}; true {
		t.Setenv(coreInstallStallEnv, v[0])
		if coreInstallStall() != 0 {
			t.Error("0 never gives up")
		}
		t.Setenv(coreInstallStallEnv, v[1])
		if coreInstallStall() != 15*time.Minute {
			t.Error("minutes")
		}
		t.Setenv(coreInstallStallEnv, v[3])
		if coreInstallStall() != coreInstallStallDef {
			t.Error("default")
		}
	}
}

func TestParseCoreInstallProbe(t *testing.T) {
	p, ok := parseCoreInstallProbe("bytes 12345\nfiles 3\nproxy http://intranet.x:3128\n")
	if !ok || p.Bytes != 12345 || p.Files != 3 || p.Proxy != "http://intranet.x:3128" {
		t.Errorf("%+v %v", p, ok)
	}
	if _, ok := parseCoreInstallProbe(""); ok {
		t.Error("an empty answer is no measurement")
	}
	if coreProxyText("") == coreProxyText("http://p:3128") || !strings.Contains(coreProxyText(""), "no proxy") {
		t.Error("proxy text")
	}
}

// (3) Support reaches the hidden client: node exec by its coreclient id, and diagnose.
func TestCoreHelperExecAndDiagnose(t *testing.T) {
	app, eng, st := newNetHelperTest(t, false)
	c := helperCore(st.ID, "core.1", "8.4.13-13.1", "amd64")
	coreRecordCollected(&c)
	nid := coreHelperNodeID(coreHelperKeyOf(c))
	call := func(h http.HandlerFunc, method, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/stacks/x/nodes/"+nid+"/exec", strings.NewReader(body))
		r = withPrincipal(r, principal{User: User{ID: 1}})
		r.SetPathValue("id", itoa64(st.ID))
		r.SetPathValue("nid", nid)
		w := httptest.NewRecorder()
		h(w, r)
		return w
	}
	// Not built: a clear answer, not "node is not deployed".
	if w := call(app.handleNodeExec, "POST", `{"argv":["ps","-ef"]}`); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "analysis client") {
		t.Errorf("before the build: %d %s", w.Code, w.Body.String())
	}
	app.coreHelperRun(context.Background(), st, c, false)
	h, _ := coreHelpers.get(st.ID, nid)
	w := call(app.handleNodeExec, "POST", `{"argv":["ps","-ef"]}`)
	if w.Code != http.StatusOK || eng.execCID != h.ContainerID || eng.execArgv[len(eng.execArgv)-1] != "-ef" {
		t.Fatalf("exec: %d %s %s %v", w.Code, w.Body.String(), eng.execCID, eng.execArgv)
	}
	w = call(app.handleCoreHelperDiagnose, "GET", "")
	var d coreHelperDiag
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &d) != nil || d.State != "ready" || d.Container == "" {
		t.Fatalf("diagnose: %d %s", w.Code, w.Body.String())
	}
	if _, ok := d.Sections["downloads"]; !ok {
		t.Errorf("diagnose sections %v", d.Sections)
	}
	if d.Install == nil || d.Install.State != "done" {
		t.Errorf("diagnose install %+v", d.Install)
	}
	// A failed build: 409 with why.
	coreHelpers.update(st.ID, nid, false, func(x *coreHelper) { x.ContainerID, x.State, x.Why = "", "failed", "image pull failed" })
	if w := call(app.handleNodeExec, "POST", `{"argv":["true"]}`); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "image pull failed") {
		t.Errorf("failed build: %d %s", w.Code, w.Body.String())
	}
}

func TestSplitDiagSections(t *testing.T) {
	m := splitDiagSections("@@SECTION a\n1\n2\n@@SECTION b\nx\n")
	if m["a"] != "1\n2" || m["b"] != "x" {
		t.Errorf("%q", m)
	}
}

// dbcanvas exec STACK coreclient-… finds the hidden client without looking in the design.
func TestFindNodeHelperID(t *testing.T) {
	n, err := ctl{}.findNode(Stack{ID: 1, Name: "lab"}, "coreclient-d73338c2f8")
	if err != nil || n.ID != "coreclient-d73338c2f8" {
		t.Errorf("%+v %v", n, err)
	}
}

// diagnose's script prints every section: the downloads probe inside it ends with exit 0, which
// once ended the whole script after "downloads" (PXC re-test 4).
func TestCoreHelperDiagScriptPrintsEverySection(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	out, err := exec.Command(sh, "-c", coreHelperDiagScript).Output()
	if err != nil {
		t.Fatalf("the script failed: %v\n%s", err, out)
	}
	m := splitDiagSections(string(out))
	for _, s := range []string{"processes", "downloads", "resolver", "install log"} {
		if _, ok := m[s]; !ok {
			t.Errorf("section %q missing: %q", s, out)
		}
	}
	if !strings.Contains(m["downloads"], "bytes ") {
		t.Errorf("downloads: %q", m["downloads"])
	}
}

type archiveSpyEngine struct {
	*netHelperEngine
	got string
}

func (e *archiveSpyEngine) GetArchiveStream(_ context.Context, id, p string) (io.ReadCloser, error) {
	e.got = id + ":" + p
	return nil, errors.New("spy")
}

// `dbcanvas cp` to a hidden client: the file endpoints take its coreclient id as exec does
// (MySQL re-test 4: "node is not deployed").
func TestCoreHelperFileDownload(t *testing.T) {
	app, eng, st := newNetHelperTest(t, false)
	c := helperCore(st.ID, "core.1", "8.4.13-13.1", "amd64")
	coreRecordCollected(&c)
	app.coreHelperRun(context.Background(), st, c, false)
	nid := coreHelperNodeID(coreHelperKeyOf(c))
	h, _ := coreHelpers.get(st.ID, nid)
	spy := &archiveSpyEngine{netHelperEngine: eng}
	coreHelperEng = func(*App) Engine { return spy }
	r := httptest.NewRequest("GET", "/api/stacks/x/nodes/"+nid+"/fs/download?path=/etc/hosts", nil)
	r = withPrincipal(r, principal{User: User{ID: 1}})
	r.SetPathValue("id", itoa64(st.ID))
	r.SetPathValue("nid", nid)
	w := httptest.NewRecorder()
	app.handleFSDownload(w, r)
	if spy.got != h.ContainerID+":/etc/hosts" {
		t.Errorf("download: %d %s (read %q)", w.Code, w.Body.String(), spy.got)
	}
}

// diagnose's resolver with the Intranet proxy: the client's own getent is labelled as not what
// dnf uses, and the Intranet node is asked how it resolves repo.percona.com (retest 5, R-1).
func TestCoreHelperDiagnoseResolverThroughProxy(t *testing.T) {
	t.Setenv("DOMAIN", "example.net")
	app, _, st := newNetHelperTest(t, true)
	c := helperCore(st.ID, "core.1", "8.4.13-13.1", "amd64")
	coreRecordCollected(&c)
	app.coreHelperRun(context.Background(), st, c, false)
	nid := coreHelperNodeID(coreHelperKeyOf(c))
	r := httptest.NewRequest("GET", "/api/stacks/x/nodes/"+nid+"/diagnose", nil)
	r = withPrincipal(r, principal{User: User{ID: 1}})
	r.SetPathValue("id", itoa64(st.ID))
	r.SetPathValue("nid", nid)
	w := httptest.NewRecorder()
	app.handleCoreHelperDiagnose(w, r)
	var d coreHelperDiag
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &d) != nil {
		t.Fatalf("diagnose: %d %s", w.Code, w.Body.String())
	}
	got := d.Sections["resolver (proxy)"]
	if !strings.Contains(got, "http://intranet.example.net:3128") || !strings.Contains(got, "hosts file: 15.204.182.114 repo.percona.com") {
		t.Errorf("resolver (proxy): %q (sections %v)", got, d.Sections)
	}
	// Without an Intranet there is no proxy section.
	app2, _, st2 := newNetHelperTest(t, false)
	c2 := helperCore(st2.ID, "core.2", "8.4.13-13.1", "amd64")
	coreRecordCollected(&c2)
	app2.coreHelperRun(context.Background(), st2, c2, false)
	nid2 := coreHelperNodeID(coreHelperKeyOf(c2))
	r = withPrincipal(httptest.NewRequest("GET", "/x", nil), principal{User: User{ID: 1}})
	r.SetPathValue("id", itoa64(st2.ID))
	r.SetPathValue("nid", nid2)
	w = httptest.NewRecorder()
	app2.handleCoreHelperDiagnose(w, r)
	d = coreHelperDiag{}
	if json.Unmarshal(w.Body.Bytes(), &d) != nil || d.Sections["resolver (proxy)"] != "" {
		t.Errorf("no proxy: %s", w.Body.String())
	}
}

// The client's resolver section says whether the package manager uses it.
func TestCoreHelperDiagResolverLabel(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	out, err := exec.Command(sh, "-c", coreHelperDiagScript).Output()
	if err != nil {
		t.Fatal(err)
	}
	m := splitDiagSections(string(out))
	if !strings.Contains(m["resolver"], "resolves the repositories' names") {
		t.Errorf("resolver section unlabelled: %q", m["resolver"])
	}
}

// diagnose's install log leaves out the image's old lines (retest 5, R-4).
func TestCoreLogSinceAwk(t *testing.T) {
	awk, err := exec.LookPath("awk")
	if err != nil {
		t.Skip("no awk")
	}
	log := "2026-11-17T09:00:00+0000 DDEBUG Removing file /var/cache/dnf/x\n  continued old\n" +
		"2026-12-22T10:34:30+0000 INFO downloading percona-server-server\n  continued new\n" +
		"Log started: 2026-11-17  09:00:00\nold apt\nLog started: 2026-12-22  10:35:00\nnew apt\n"
	cmd := exec.Command(awk, "-v", "since=2026-12-22T10:33:00", coreLogSinceAwk)
	cmd.Stdin = strings.NewReader(log)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if strings.Contains(got, "old") || !strings.Contains(got, "continued new") || !strings.Contains(got, "new apt") {
		t.Errorf("filtered: %q", got)
	}
	cmd = exec.Command(awk, "-v", "since=", coreLogSinceAwk)
	cmd.Stdin = strings.NewReader(log)
	if out, _ := cmd.Output(); !strings.Contains(string(out), "continued old") {
		t.Errorf("no SINCE keeps everything: %q", out)
	}
}
