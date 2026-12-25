package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
)

type memUpdate struct {
	id  string
	mem int64
}

// resizeEngine is a Docker host whose containers can be given another memory limit.
type resizeEngine struct {
	*helperEngine
	updates []memUpdate
	err     error
}

func (e *resizeEngine) ContainerUpdate(_ context.Context, id string, cpus, mem int64) error {
	if e.err != nil {
		return e.err
	}
	if cpus != 0 {
		return errors.New("the CPUs are not this setting's")
	}
	e.updates = append(e.updates, memUpdate{id, mem})
	return nil
}

func TestCoreClientMemorySizes(t *testing.T) {
	t.Setenv(coreHelperMemEnv, "")
	const gb = int64(1 << 30)
	for _, c := range []struct {
		product string
		host    int64
		setting int
		wantGB  float64
		warn    string
	}{
		{"ps", 32 * gb, 0, 12, ""},
		{"pxc", 27268956160, 0, 12, ""},
		{"ps", 24*gb - 300<<20, 0, 12, ""}, // a 24 GB Docker host reports a little less
		{"ps", 16 * gb, 0, 8, ""},
		{"psmdb", 64 * gb, 0, 8, ""},
		{"ppg", 64 * gb, 0, 4, ""},
		{"ps", 6 * gb, 0, 4, "the Docker host has 6.0 GB"},
		{"ps", 0, 0, 8, ""},
		{"ps", 32 * gb, 20, 20, ""},
		{"ppg", 32 * gb, 20, 20, ""}, // one limit for every client
		{"ps", 32 * gb, 64, 30, ""},  // never more than the Docker host minus 2 GB
		{"ps", 32 * gb, 4, 4, "is set to 4.0 GB"},
		{"ps", 6 * gb, 16, 4, "the Docker host has 6.0 GB"},
	} {
		mb, warn := coreHelperMemory(c.product, c.host, c.setting)
		if mb != int(c.wantGB*1024) || (c.warn == "") != (warn == "") || !strings.Contains(warn, c.warn) {
			t.Errorf("%s on %d, setting %d: %d MB %q, want %v GB %q", c.product, c.host, c.setting, mb, warn, c.wantGB, c.warn)
		}
	}
	t.Setenv(coreHelperMemEnv, "10")
	if mb, _ := coreHelperMemory("ps", 32*gb, 20); mb != 10*1024 {
		t.Errorf("%s is used instead of the setting: %d", coreHelperMemEnv, mb)
	}
	for _, v := range []string{"0", "-3", "lots", "NaN", "Inf"} {
		t.Setenv(coreHelperMemEnv, v)
		if mb, _ := coreHelperMemory("ps", 32*gb, 20); mb != 20*1024 {
			t.Errorf("%s=%s must leave the setting: %d", coreHelperMemEnv, v, mb)
		}
	}
	for in, want := range map[int]int{-1: 0, 0: 0, 1: 2, 2: 2, 12: 12, 5000: maxCoreClientMemoryGB} {
		if got := clampCoreClientMemoryGB(in); got != want {
			t.Errorf("clamp %d = %d, want %d", in, got, want)
		}
	}
}

func memoryTest(t *testing.T) (*App, *resizeEngine, Stack, string) {
	t.Helper()
	app, eng, st := newHelperTest(t)
	re := &resizeEngine{helperEngine: eng}
	coreHelperEng = func(*App) Engine { return re } // newHelperTest's cleanup restores it
	eng.mem = 32 << 30
	c := helperCore(st.ID, "core.1", "8.4.13-13.1", "amd64")
	coreRecordCollected(&c)
	if prep := app.coreHelperRun(context.Background(), st, c, false); prep == nil || prep.Status != "ready" {
		t.Fatalf("prepare: %+v", prep)
	}
	return app, re, st, coreHelperNodeID(coreHelperKeyOf(c))
}

func putMemory(t *testing.T, app *App, body string) SystemSettings {
	t.Helper()
	w := httptest.NewRecorder()
	app.handleUpdateSystemSettings(w, httptest.NewRequest("PUT", "/api/system/settings", strings.NewReader(body)))
	var s SystemSettings
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &s) != nil {
		t.Fatalf("PUT %s: %d %s", body, w.Code, w.Body)
	}
	return s
}

// The setting is kept, a client that sends no such field does not reset it, and it reaches the
// clients that exist: more at once, less when nothing runs on them.
func TestCoreClientMemorySetting(t *testing.T) {
	app, eng, st, nid := memoryTest(t)
	get := func() coreHelper { h, _ := coreHelpers.get(st.ID, nid); return h }
	if h := get(); h.MemoryMB != 12*1024 || eng.specs[0].MemoryMB != 12*1024 {
		t.Fatalf("automatic on 32 GB: %d %d", h.MemoryMB, eng.specs[0].MemoryMB)
	}
	// Somebody watches the session: more memory is given all the same.
	sess := app.gdbSessionFor(gdbTarget{StackID: st.ID, NodeID: nid, Hidden: true})
	sess.subs[1] = make(chan []byte, 1)
	if s := putMemory(t, app, `{"coreClientMemoryGB":20}`); s.CoreClientMemoryGB != 20 {
		t.Fatalf("reply: %+v", s)
	}
	if h := get(); h.MemoryMB != 20*1024 || !strings.Contains(h.Step.Detail, "20.0 GB of memory") || strings.Contains(h.Step.Detail, "12.0 GB") {
		t.Errorf("raised: %d %q", h.MemoryMB, h.Step.Detail)
	}
	if len(eng.updates) != 1 || eng.updates[0].mem != 20<<30 {
		t.Errorf("docker: %+v", eng.updates)
	}
	if s := putMemory(t, app, `{"maxTokenDays":30}`); s.CoreClientMemoryGB != 20 || app.systemSettings("").CoreClientMemoryGB != 20 {
		t.Errorf("a client that does not know the field reset it: %+v", s)
	}
	// Less waits for the session to be left and its gdb to be gone.
	putMemory(t, app, `{"coreClientMemoryGB":4}`)
	if h := get(); h.MemoryMB != 20*1024 || len(eng.updates) != 1 {
		t.Errorf("lowered under a watched session: %d", h.MemoryMB)
	}
	delete(sess.subs, 1)
	sess.status = "loading"
	if n, waiting := app.coreHelpersResize(context.Background()); n != 0 || waiting != 1 {
		t.Errorf("lowered under an open gdb: %d changed, %d waiting", n, waiting)
	}
	sess.status = "idle"
	if n, waiting := app.coreHelpersResize(context.Background()); n != 1 || waiting != 0 {
		t.Errorf("idle: %d changed, %d waiting", n, waiting)
	}
	if h := get(); h.MemoryMB != 4*1024 || !strings.Contains(strings.Join(h.Warnings, "\n"), "is set to 4.0 GB") {
		t.Errorf("lowered: %d %q", h.MemoryMB, h.Warnings)
	}
	// Back to automatic: the warning goes with the small limit.
	putMemory(t, app, `{"coreClientMemoryGB":0}`)
	if h := get(); h.MemoryMB != 12*1024 || strings.Contains(strings.Join(h.Warnings, "\n"), "debug files needs") {
		t.Errorf("automatic again: %d %q", h.MemoryMB, h.Warnings)
	}
	// Docker refuses, or does not answer: the client keeps what it has.
	eng.err = errors.New("refused")
	putMemory(t, app, `{"coreClientMemoryGB":16}`)
	eng.err, eng.mem = nil, 0
	if n, _ := app.coreHelpersResize(context.Background()); n != 0 || get().MemoryMB != 12*1024 {
		t.Errorf("without an answer from Docker: %d changed, %d MB", n, get().MemoryMB)
	}
	eng.mem = 32 << 30
	if n, _ := app.coreHelpersResize(context.Background()); n != 1 || get().MemoryMB != 16*1024 {
		t.Errorf("the next pass: %d changed, %d MB", n, get().MemoryMB)
	}
}

func TestCoreClientMemoryInfo(t *testing.T) {
	app, eng, st, nid := memoryTest(t)
	u, err := app.store.CreateUser("testuser01")
	if err != nil {
		t.Fatal(err)
	}
	info := func() (in coreClientMemoryInfo) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/api/gdb/memory", nil)
		app.handleCoreClientMemory(w, withPrincipal(r, principal{User: u}))
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &in) != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return in
	}
	w := httptest.NewRecorder()
	app.handleCoreClientMemory(w, httptest.NewRequest("GET", "/api/gdb/memory", nil))
	if w.Code != 401 {
		t.Errorf("not signed in: %d", w.Code)
	}
	in := info()
	if in.HostGB != 32 || in.MaxGB != 30 || in.Auto.MySQL != 12 || in.Auto.MongoDB != 8 || in.Auto.Other != 4 || in.EnvGB != 0 || in.Waiting != 0 {
		t.Errorf("%+v", in)
	}
	app.gdbSessionFor(gdbTarget{StackID: st.ID, NodeID: nid, Hidden: true}).status = "loading"
	putMemory(t, app, `{"coreClientMemoryGB":6}`)
	if in := info(); in.SettingGB != 6 || in.Waiting != 1 {
		t.Errorf("waiting: %+v", in)
	}
	t.Setenv(coreHelperMemEnv, "9.5")
	if in := info(); in.EnvGB != 9.5 {
		t.Errorf("environment: %+v", in)
	}
	eng.mem = 0
	if in := info(); in.HostGB != 0 || in.MaxGB != 0 || in.Waiting != 0 {
		t.Errorf("no answer from Docker: %+v", in)
	}
}

// A reader's gdb may use what a large client has, and one stopped for want of memory says how
// much there was and where to change it.
func TestCoreReaderMemory(t *testing.T) {
	app, _, st, nid := memoryTest(t)
	t.Setenv(coreGDBVMemEnv, "")
	tgt := gdbTarget{StackID: st.ID, NodeID: nid, ContainerID: "cid", Hidden: true}
	if gb := coreReaderVMemGB(tgt); gb != 0 {
		t.Errorf("a 12 GB client keeps the usual cap: %d", gb)
	}
	why := coreReaderOOM(tgt, ExecResult{Code: 137}, "")
	for _, want := range []string{"the analysis client ran out of memory (it has 12 GB)", "Memory for core dump analysis in Settings, Administration"} {
		if !strings.Contains(why, want) {
			t.Errorf("%q lacks %q", why, want)
		}
	}
	putMemory(t, app, `{"coreClientMemoryGB":20}`)
	if gb := coreReaderVMemGB(tgt); gb != 20 {
		t.Errorf("a 20 GB client: %d", gb)
	}
	o := coreGDBOpts{}
	for _, e := range o.SessionEnv() {
		if e != "DBC_GDB_VMEM_KB=" && strings.HasPrefix(e, "DBC_GDB_VMEM_KB=") {
			t.Errorf("the interactive session got a cap: %s", e)
		}
	}
	t.Setenv(coreGDBVMemEnv, "6")
	if gb := coreReaderVMemGB(tgt); gb != 0 {
		t.Errorf("%s decides when it is set: %d", coreGDBVMemEnv, gb)
	}
	t.Setenv(coreHelperMemEnv, "10")
	if why := coreMemoryAdvice(tgt); !strings.Contains(why, coreHelperMemEnv) || strings.Contains(why, "Settings") {
		t.Errorf("the environment sets it here: %q", why)
	}
	node := gdbTarget{StackID: st.ID, NodeID: "lc1"}
	if why := coreReaderOOM(node, ExecResult{Code: 137}, ""); strings.Contains(why, "Settings") || !strings.Contains(why, "the node ran out of memory") {
		t.Errorf("a Linux Client of the design: %q", why)
	}
	if why := coreReaderOOM(tgt, ExecResult{Code: 1, Stderr: "virtual memory exhausted: can't allocate 64 bytes"}, "12582912"); !strings.Contains(why, "cap of 12 GB") {
		t.Errorf("the cap: %q", why)
	}
	for _, r := range []ExecResult{{}, {Code: 1, Stderr: "No symbol table"}, {Code: 142}} {
		if why := coreReaderOOM(tgt, r, ""); why != "" {
			t.Errorf("%+v is not out of memory: %q", r, why)
		}
	}
}

// The mark coreRunBatch adds becomes the reader's error.
func TestCoreRunManyOutOfMemory(t *testing.T) {
	reg, err := coreReaders()
	if err != nil {
		t.Fatal(err)
	}
	var rid string
	for _, rd := range reg.byID {
		rid = rd.ID
		break
	}
	cs := &coreRunState{runs: map[string]*coreRun{}, vars: map[string]map[string]string{}}
	cs.runMany([]string{rid}, nil, func(context.Context, []*coreReader, map[string]string) (string, string, error) {
		return "Reading symbols\n" + coreOOMMark + "the analysis client ran out of memory", "", nil
	})
	if r := cs.runs[rid]; r == nil || r.State != "failed" || r.Error != "the analysis client ran out of memory" {
		t.Errorf("%+v", r)
	}
}
