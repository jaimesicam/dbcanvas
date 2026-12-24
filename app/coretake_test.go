package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCoreAbortEligible(t *testing.T) {
	cases := []struct {
		name string
		f    coreNodeFacts
		ok   bool
		want string // in the reason
	}{
		{"vm systemd-coredump", coreNodeFacts{VM: true, Engine: "mysql", CoreFile: true, Pattern: "|/usr/lib/systemd/systemd-coredump %P %u %g %s %t %c %h", Limit: "unlimited"}, true, ""},
		{"vm absolute path", coreNodeFacts{VM: true, Engine: "postgres", CoreFile: true, Pattern: "/var/crash/core.%e.%p", Limit: "unlimited"}, true, ""},
		{"vm cores thrown away", coreNodeFacts{VM: true, Engine: "valkey", CoreFile: true, Pattern: "|/bin/false", Limit: "unlimited"}, false, "thrown away"},
		{"vm limit 0", coreNodeFacts{VM: true, Engine: "mongodb", CoreFile: true, Pattern: "core", Limit: "0"}, false, "limit is 0"},
		{"VM, apport", coreNodeFacts{VM: true, Engine: "mysql", CoreFile: true, Pattern: "|/usr/share/apport/apport -p%p", Limit: "unlimited"}, false, "apport"},
		{"mysql without core_file", coreNodeFacts{VM: true, Engine: "mysql", CoreFile: false, Pattern: "core", Limit: "unlimited"}, false, "keepCoreDumps"},
		{"container relative core", coreNodeFacts{Engine: "valkey", CoreFile: true, Pattern: "core", Limit: "unlimited"}, true, ""},
		{"container relative core.%p", coreNodeFacts{Engine: "postgres", CoreFile: true, Pattern: "core.%e.%p", Limit: "18446744073709551615"}, true, ""},
		{"container pipe", coreNodeFacts{Engine: "mysql", CoreFile: true, Pattern: "|/usr/share/apport/apport -p%p", Limit: "unlimited"}, false, "Use a VM node"},
		{"container host path", coreNodeFacts{Engine: "mongodb", CoreFile: true, Pattern: "/tmp/cores/core.%e", Limit: "unlimited"}, false, "Docker host"},
		{"container limit 0", coreNodeFacts{Engine: "valkey", CoreFile: true, Pattern: "core", Limit: "0"}, false, "limit is 0"},
		{"empty pattern", coreNodeFacts{Engine: "valkey", CoreFile: true, Pattern: " ", Limit: "unlimited"}, false, "empty"},
	}
	for _, c := range cases {
		ok, why := coreAbortEligible(c.f)
		if ok != c.ok {
			t.Errorf("%s: ok = %v (%s), want %v", c.name, ok, why, c.ok)
		}
		if c.want != "" && !strings.Contains(why, c.want) {
			t.Errorf("%s: reason %q does not say %q", c.name, why, c.want)
		}
		if ok && why != "" {
			t.Errorf("%s: eligible with a reason %q", c.name, why)
		}
	}
}

func TestCoreTakeWarnings(t *testing.T) {
	pg := coreTakeWarnings("abort", coreNodeFacts{Engine: "postgres", Unit: "postgresql-17.service", Restart: "on-failure", Backend: true}, 0, 0)
	if !strings.Contains(strings.Join(pg, " "), "restart the instance") {
		t.Errorf("PostgreSQL abort must warn that the instance restarts: %q", pg)
	}
	if strings.Contains(strings.Join(pg, " "), "systemd unit") {
		t.Errorf("a backend's abort does not stop the unit: %q", pg)
	}
	my := strings.Join(coreTakeWarnings("abort", coreNodeFacts{Engine: "mysql", Unit: "mysqld.service", Restart: "on-abort"}, 0, 0), " ")
	if !strings.Contains(my, "Restart=on-abort") || !strings.Contains(my, "left failed") {
		t.Errorf("systemd Restart note missing: %q", my)
	}
	no := strings.Join(coreTakeWarnings("abort", coreNodeFacts{Engine: "mysql", Unit: "mysqld.service", Restart: "no"}, 0, 0), " ")
	if !strings.Contains(no, "stays down") {
		t.Errorf("Restart=no note missing: %q", no)
	}
	live := strings.Join(coreTakeWarnings("live", coreNodeFacts{Engine: "mysql", Cluster: true}, 3<<30, 3.8), " ")
	if !strings.Contains(live, "3.00 GiB") || !strings.Contains(live, "evs.inactive_timeout") {
		t.Errorf("live warning should give the size and the Galera eviction: %q", live)
	}
}

func TestCoreTakeNeedsConfirm(t *testing.T) {
	if !coreTakeNeedsConfirm("abort", coreNodeFacts{}, 0) {
		t.Error("abort always asks")
	}
	if coreTakeNeedsConfirm("live", coreNodeFacts{}, 1) {
		t.Error("a short live core on a standalone node does not ask")
	}
	if !coreTakeNeedsConfirm("live", coreNodeFacts{Cluster: true}, 0.1) {
		t.Error("a cluster member asks (D4)")
	}
	if !coreTakeNeedsConfirm("live", coreNodeFacts{}, 30) {
		t.Error("a long pause asks")
	}
}

func TestCoreTakeRequestValidate(t *testing.T) {
	ok := coreTakeRequest{StackID: 3, NodeID: "pxc-1", Kind: "live"}
	if err := ok.validate(); err != nil {
		t.Fatalf("valid request refused: %v", err)
	}
	bad := map[string]coreTakeRequest{
		"kind":     {StackID: 3, NodeID: "pxc-1", Kind: "gcore"},
		"no kind":  {StackID: 3, NodeID: "pxc-1"},
		"stack":    {NodeID: "pxc-1", Kind: "live"},
		"node":     {StackID: 3, Kind: "abort"},
		"node sh":  {StackID: 3, NodeID: "a;rm -rf /", Kind: "live"},
		"node sp":  {StackID: 3, NodeID: "a b", Kind: "live"},
		"neg pid":  {StackID: 3, NodeID: "pg-1", Kind: "abort", PID: -1},
		"node dot": {StackID: 3, NodeID: "../x", Kind: "live"},
	}
	for name, r := range bad {
		if err := r.validate(); err == nil {
			t.Errorf("%s: %+v accepted", name, r)
		}
	}
}

func TestCoreTakeRouteRegistered(t *testing.T) {
	found := false
	for _, rt := range apiRoutes() {
		if rt.Method == "POST" && rt.Path == "/api/gdb/cores/take" {
			found = true
			if rt.Group != gGDB {
				t.Errorf("group %q, want %q", rt.Group, gGDB)
			}
		}
	}
	if !found {
		t.Fatal("POST /api/gdb/cores/take is not in the route table")
	}
}

func TestCoreTakeHandlerRefusesBadRequests(t *testing.T) {
	a := &App{}
	// no user: refused before anything is read
	w := httptest.NewRecorder()
	a.handleCoreTake(w, httptest.NewRequest("POST", "/api/gdb/cores/take", strings.NewReader(`{"stackId":1,"nodeId":"n","kind":"live"}`)))
	if w.Code != http.StatusUnauthorized {
		t.Errorf("no user: %d, want 401", w.Code)
	}
	// a user, but a request that fails validation: 400 before the store is touched
	for _, body := range []string{`{"stackId":1,"nodeId":"n","kind":"gcore"}`, `{"stackId":0,"nodeId":"n","kind":"live"}`,
		`{"stackId":1,"nodeId":"n;id","kind":"abort"}`, `not json`} {
		w = httptest.NewRecorder()
		r := withPrincipal(httptest.NewRequest("POST", "/api/gdb/cores/take", strings.NewReader(body)), principal{User: User{ID: 1}})
		a.handleCoreTake(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", body, w.Code)
		}
	}
}

func TestCoreParseProbe(t *testing.T) {
	out := "pid=812\ntarget=815\npattern=|/usr/lib/systemd/systemd-coredump %P\nlimit=unlimited\nfree=1048576\n" +
		`{"estimate_bytes": 2147483648, "ok": true, "threads": 39}` + "\n"
	kv, est := coreParseProbe(out)
	if kv["pid"] != "812" || kv["target"] != "815" || kv["pattern"] != "|/usr/lib/systemd/systemd-coredump %P" {
		t.Errorf("kv = %v", kv)
	}
	if est["estimate_bytes"].(float64) != 2147483648 {
		t.Errorf("estimate = %v", est)
	}
	if m := coreLastJSON("noise\n{\"ok\": true, \"core\": \"/var/crash/core.mysqld.1.2\"}\n"); m["core"] != "/var/crash/core.mysqld.1.2" {
		t.Errorf("last JSON = %v", m)
	}
	if m := coreLastJSON("gcore failed"); m["ok"] != false {
		t.Errorf("no JSON must be a failure: %v", m)
	}
}

func TestCoreAbortWhere(t *testing.T) {
	if w := coreAbortWhere(coreNodeFacts{Pattern: "core"}, "/var/lib/valkey/data"); w != "/var/lib/valkey/data/core" {
		t.Errorf("relative: %q", w)
	}
	if w := coreAbortWhere(coreNodeFacts{Pattern: "/var/crash/core.%e.%p"}, "/x"); w != "/var/crash/" {
		t.Errorf("absolute: %q", w)
	}
	if w := coreAbortWhere(coreNodeFacts{Pattern: "|/usr/lib/systemd/systemd-coredump %P"}, "/x"); !strings.Contains(w, "systemd") {
		t.Errorf("systemd: %q", w)
	}
}

func TestCoreToolsTarball(t *testing.T) {
	b, err := coreToolsTarball()
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	got := map[string]int{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(tr)
		got[h.Name] = len(data)
	}
	for _, n := range []string{"dbcanvas-corewriter.py", "dbcanvas-core-collect.sh"} {
		if got[n] < 1000 {
			t.Errorf("%s missing or short in the tools tarball: %v", n, got)
		}
	}
	for n, data := range coreKitFiles() {
		if len(data) < 500 {
			t.Errorf("kit file %s is %d bytes", n, len(data))
		}
	}
}

func TestQRGcoreUsesWriter(t *testing.T) {
	s := qrGcoreScript("mysql", false)
	if !strings.Contains(s, "dbcanvas-corewriter.py") || !strings.Contains(s, "--no-cont-if-stopped") {
		t.Error("the Query Runner's live core must use the core writer")
	}
	if !strings.Contains(s, "timeout -s KILL") || !strings.Contains(s, "kill -CONT") {
		t.Error("the gcore fallback must be bounded and let the server go")
	}
}

func TestCoreListPrepView(t *testing.T) {
	tgt := gdbTarget{ContainerID: "cid-view", Product: "ps"}
	if st, _, _, _, _ := corePrepView(tgt, "core.9", 0); st != "new" {
		t.Fatalf("an unprepared, unread core is new: %s", st)
	}
	if st, _, _, _, _ := corePrepView(tgt, "core.9", 2); st != "ready" {
		t.Fatalf("a core the readers read is ready: %s", st)
	}
	ps := newCorePrepState(coreClientPath("core.9"))
	ps.Steps[0].State, ps.Steps[1].State, ps.Steps[2].State = "done", "warn", "running"
	ps.Steps[2].N, ps.Steps[2].M = 1, 2
	corePrepStates.Store("cid-view\x00"+coreClientPath("core.9"), ps)
	defer corePrepStates.Delete("cid-view\x00" + coreClientPath("core.9"))
	st, steps, prog, _, _ := corePrepView(tgt, "core.9", 0)
	if st != "preparing" || prog == nil || *prog != 50 || len(steps) != 5 {
		t.Fatalf("preparing: %s %v %+v", st, prog, steps)
	}
	if steps[0].State != "done" || steps[1].State != "warn" || steps[2].State != "running" || steps[2].Text != "1 of 2" || steps[3].State != "todo" {
		t.Fatalf("step states: %+v", steps)
	}
	ps.Status = "limited"
	ps.SymbolsOnly = true
	if st, _, _, _, w := corePrepView(tgt, "core.9", 0); st != "limited" || len(w) == 0 {
		t.Fatalf("limited: %s %v", st, w)
	}
	if o := coreGDBOptsFor(tgt, "core.9"); !o.SymbolsOnly {
		t.Fatal("the session takes the preparation's rules")
	}
	if o := coreGDBOptsFor(gdbTarget{ContainerID: "x", Product: "psmdb"}, "core.1"); !o.SymbolsOnly {
		t.Fatal("MongoDB is symbols-only without a preparation")
	}
}

func TestCoreAbortOfferAndBeside(t *testing.T) {
	if c := coreAbortOffer(77, "n1", false); !c.OK || !strings.Contains(c.Why, "checked when you take") {
		t.Fatalf("no probe yet: %+v", c)
	}
	coreRememberFacts(77, "n1", coreNodeFacts{Engine: "mysql", CoreFile: true, Pattern: "|/usr/lib/systemd/systemd-coredump %P", Limit: "unlimited"})
	if c := coreAbortOffer(77, "n1", false); c.OK || !strings.Contains(c.Why, "core_pattern") {
		t.Fatalf("a probed container that pipes cores: %+v", c)
	}
	files := parseCoreBeside("120\terror.log\n33\toptions/my.cnf\n9\tproc/fd.txt\n")
	if len(files) != 3 || files[0].Label != "error.log" || !strings.Contains(files[1].Text, "masked") {
		t.Fatalf("%+v", files)
	}
	if !strings.Contains(coreStageScript, `$CORE.beside`) {
		t.Fatal("collecting a core carries its beside directory")
	}
}

// P-9: a PostgreSQL abort without a pid takes a client backend, never an auxiliary process
// (re-test on PG 17.12: it took the logger, 19964); the cluster warning for a PostgreSQL stream
// does not talk about Galera.
func TestCorePGBackendPick(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	dir := t.TempDir()
	// the re-test's children of postmaster 19963, as ps shows them
	procs := map[string]string{"19964": "postgres: logger ", "19965": "postgres: checkpointer ", "19966": "postgres: background writer ",
		"19968": "postgres: walwriter ", "19969": "postgres: autovacuum launcher ", "19970": "postgres: logical replication launcher ",
		"19971": "postgres: archiver last was 000000010000000000000002", "19972": "postgres: autovacuum worker labdb",
		"20078": "postgres: walsender repl 10.112.1.127(41888) streaming 0/3000000",
		"20381": "postgres: postgres postgres [local] idle in transaction",
		"20563": "postgres: main: postgres labdb 10.112.1.10(50122) SELECT"}
	for pid, cmd := range procs {
		_ = os.MkdirAll(dir+"/proc/"+pid, 0o755)
		_ = os.WriteFile(dir+"/proc/"+pid+"/cmdline", []byte(strings.ReplaceAll(cmd, " ", "\x00")), 0o644)
	}
	_ = os.MkdirAll(dir+"/bin", 0o755)
	_ = os.WriteFile(dir+"/bin/pgrep", []byte("#!/bin/bash\nif [ \"$2\" = \"$PID\" ] && [ $# -eq 2 ]; then printf '%s\\n' $KIDS; else echo 19965; fi\n"), 0o755)
	run := func(kids string) (string, bool) {
		cmd := exec.Command("bash", "-c", "T=$PID\n"+corePGBackendPick+"\necho $T")
		cmd.Env = []string{"PATH=" + dir + "/bin:/usr/bin:/bin", "PID=19963", "PROCFS=" + dir + "/proc", "KIDS=" + kids}
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err == nil
	}
	aux := "19964 19965 19966 19968 19969 19970 19971 19972 20078"
	if got, ok := run(aux + " 20381"); !ok || got != "20381" {
		t.Errorf("with a session: %q", got)
	}
	if got, ok := run(aux + " 20563"); !ok || got != "20563" {
		t.Errorf("with cluster_name in the title: %q", got)
	}
	if got, ok := run(aux); ok || !strings.Contains(got, "no client backend") {
		t.Errorf("no session must stop, not take an auxiliary process: %q", got)
	}
	pg := strings.Join(coreTakeWarnings("abort", coreNodeFacts{Engine: "postgres", Cluster: true, Backend: true}, 0, 0), " ")
	if strings.Contains(pg, "Galera") || !strings.Contains(pg, "standbys") {
		t.Errorf("pg-stream warning: %q", pg)
	}
}

// B12: the dry run warns about threads in D state.
func TestCoreTakeWarnsDState(t *testing.T) {
	w := strings.Join(coreTakeWarnings("live", coreNodeFacts{Engine: "mysql", DState: 13}, 1<<30, 1.1), " ")
	if !strings.Contains(w, "13 thread(s) are in uninterruptible sleep") {
		t.Errorf("%q", w)
	}
	if strings.Contains(strings.Join(coreTakeWarnings("live", coreNodeFacts{Engine: "mysql"}, 1<<30, 1.1), " "), "uninterruptible") {
		t.Error("no D threads, no warning")
	}
}

// After an abort, systemd-coredump's record of the core is written beside it (PXC re-test 4:
// coredumpctl.txt, taken before the signal, was empty). A fake coredumpctl answers by pid.
func TestCoreAbortInfoScript(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	bin, b := t.TempDir(), t.TempDir()
	fake := "#!/bin/sh\n[ \"$1\" = --no-pager ] && [ \"$2\" = info ] && [ \"$3\" = 26520 ] && { echo '           PID: 26520 (mysqld)'; echo '        Signal: 6 (ABRT)'; exit 0; }\necho 'No coredumps found.' >&2; exit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "coredumpctl"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bash, "-c", "B='"+b+"'\nP=26520\n"+coreAbortInfoScript)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	got, _ := os.ReadFile(filepath.Join(b, "coredumpctl.txt"))
	if !strings.Contains(string(got), "PID: 26520 (mysqld)") || !strings.Contains(string(got), "Signal: 6") {
		t.Errorf("coredumpctl.txt: %q", got)
	}
	if m := coreSDCName.FindStringSubmatch("core.mysqld.500.0123456789abcdef0123456789abcdef.26520.1797927541000000.zst"); m == nil || m[1] != "26520" {
		t.Errorf("the pid from the systemd-coredump name: %v", m)
	}
}
