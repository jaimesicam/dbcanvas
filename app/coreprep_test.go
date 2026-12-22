package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCoreDebugPlanPerProduct(t *testing.T) {
	cases := []struct {
		product, os, major string
		repo               string
		debug, opt         []string
		mode, types        string
		binary             string
		minMem             int
	}{
		{"ps", "oraclelinux", "8.4", "ps-84-lts",
			[]string{"percona-server-server-debuginfo", "percona-server-debuginfo"}, []string{"percona-server-debugsource"},
			"debuginfo", "", "/usr/sbin/mysqld", 6},
		{"ps", "rocky", "8.0.43-34", "ps-80",
			[]string{"percona-server-server-debuginfo", "percona-server-debuginfo"}, []string{"percona-server-debugsource"},
			"debuginfo", "", "/usr/sbin/mysqld", 6},
		{"ps", "oraclelinux", "5.7", "ps-57",
			[]string{"Percona-Server-server-57-debuginfo", "Percona-Server-57-debuginfo"}, []string{"Percona-Server-57-debugsource"},
			"debuginfo", "", "/usr/sbin/mysqld", 6},
		{"ps", "ubuntu", "8.4", "ps-84-lts", []string{"percona-server-dbg"}, nil, "debuginfo", "", "/usr/sbin/mysqld", 6},
		{"pxc", "oraclelinux", "8.4", "pxc-84-lts",
			[]string{"percona-xtradb-cluster-server-debuginfo", "percona-xtradb-cluster-debuginfo"},
			[]string{"percona-xtradb-cluster-debugsource"}, "debuginfo", "", "/usr/sbin/mysqld", 6},
		{"pxc", "oraclelinux", "8.0", "pxc-80",
			[]string{"percona-xtradb-cluster-server-debuginfo", "percona-xtradb-cluster-debuginfo"},
			[]string{"percona-xtradb-cluster-debugsource"}, "debuginfo", "", "/usr/sbin/mysqld", 6},
		{"ppg", "oraclelinux", "19.0.1", "ppg-19", []string{"percona-postgresql19-server-debuginfo"},
			[]string{"percona-postgresql19-debugsource"}, "debuginfo", "", "/usr/pgsql-19/bin/postgres", 0},
		{"ppg", "rocky", "17", "ppg-17", []string{"percona-postgresql17-server-debuginfo"},
			[]string{"percona-postgresql17-debugsource"}, "debuginfo", "", "/usr/pgsql-17/bin/postgres", 0},
		{"psmdb", "oraclelinux", "8.0.40-17", "psmdb-80", []string{"percona-server-mongodb-server-debuginfo"}, nil,
			"symbols", "mongodb-thin", "/usr/bin/mongod", 0},
		{"psmdb", "oraclelinux", "7.0", "psmdb-70", []string{"percona-server-mongodb-server-debuginfo"}, nil,
			"symbols", "mongodb-thin", "/usr/bin/mongod", 0},
		{"psmdb", "ubuntu", "8.0", "psmdb-80", nil, nil, "symbols", "", "/usr/bin/mongod", 0},
		{"valkey", "oraclelinux", "9.1.5", "valkey-91", []string{"percona-valkey-debuginfo", "percona-valkey-debugsource"}, nil,
			"debuginfo", "valkey-donor", "/usr/bin/valkey-server", 0},
		{"valkey", "oraclelinux", "8.1", "valkey-81", []string{"percona-valkey-debuginfo", "percona-valkey-debugsource"}, nil,
			"debuginfo", "valkey-donor", "/usr/bin/valkey-server", 0},
	}
	for _, c := range cases {
		major := c.major
		if c.product == "ps" || c.product == "pxc" {
			major = coreMajorOf(c.product, c.major)
		}
		p, err := coreDebugPlanFor(c.product, c.os, major)
		if err != nil {
			t.Fatalf("%s %s %s: %v", c.product, c.os, c.major, err)
		}
		name := c.product + " " + c.os + " " + c.major
		if p.Repo != c.repo {
			t.Errorf("%s: repo %q, want %q", name, p.Repo, c.repo)
		}
		if strings.Join(p.Debug, " ") != strings.Join(c.debug, " ") {
			t.Errorf("%s: debug %v, want %v", name, p.Debug, c.debug)
		}
		if strings.Join(p.DebugOpt, " ") != strings.Join(c.opt, " ") {
			t.Errorf("%s: optional %v, want %v", name, p.DebugOpt, c.opt)
		}
		if p.Mode != c.mode || p.Types != c.types || p.Binary != c.binary || p.MinMemGB != c.minMem {
			t.Errorf("%s: mode %s types %s binary %s mem %d", name, p.Mode, p.Types, p.Binary, p.MinMemGB)
		}
		if len(p.Server) == 0 {
			t.Errorf("%s: no server package", name)
		}
	}
	// MongoDB's debug package is never installed: only unpacked for the thin file.
	if p, _ := coreDebugPlanFor("psmdb", "oraclelinux", "8.0"); !p.Extract {
		t.Error("MongoDB's debug package must be extracted, not installed")
	}
	if _, err := coreDebugPlanFor("mariadb", "oraclelinux", "11"); err == nil {
		t.Error("an unknown product must be refused")
	}
}

func TestCoreFallbackURL(t *testing.T) {
	got := coreFallbackURL("ps-84-lts", "9", "arm64", "percona-server-server-debuginfo", "8.4.13-13.1.el9")
	want := "https://repo.percona.com/ps-84-lts/yum/release/9/RPMS/aarch64/percona-server-server-debuginfo-8.4.13-13.1.el9.aarch64.rpm"
	if got != want {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
	got = coreFallbackURL("pxc-84-lts", "8", "x86_64", "percona-xtradb-cluster-debuginfo", "8.4.5-5.1.el8")
	if !strings.HasSuffix(got, "/pxc-84-lts/yum/release/8/RPMS/x86_64/percona-xtradb-cluster-debuginfo-8.4.5-5.1.el8.x86_64.rpm") {
		t.Errorf("%s", got)
	}
	if coreFallbackURL("ps-80", "9", "x86_64", "p", "") != "" {
		t.Error("without the exact version-release there is no URL")
	}
}

func TestCoreEngineAndProductOfExe(t *testing.T) {
	for exe, want := range map[string]string{"/usr/sbin/mysqld": "mysql", "mysqld": "mysql", "/usr/pgsql-17/bin/postgres": "postgres",
		"/usr/bin/mongod": "mongodb", "/usr/bin/valkey-server": "valkey", "/bin/bash": ""} {
		if g := coreEngineOfExe(exe); g != want {
			t.Errorf("%s: %q want %q", exe, g, want)
		}
	}
	if coreProductOfEngine("mysql", true) != "pxc" || coreProductOfEngine("mysql", false) != "ps" ||
		coreProductOfEngine("postgres", false) != "ppg" || coreProductOfEngine("mongodb", false) != "psmdb" {
		t.Error("product of engine")
	}
	if coreValkeyRepo("9.1") != "valkey-91" || coreValkeyRepo("") != "valkey-91" || coreValkeyRepo("8.1.4") != "valkey-81" {
		t.Error("valkey repo")
	}
}

func TestParseCorePkgLine(t *testing.T) {
	ok := parseCorePkgLine("percona-server-debuginfo", true, "noise\n@@PKG ok url percona-server-debuginfo-8.4.13-13.1.el9.aarch64\n")
	if ok.State != "ok" || ok.From != "url" || !strings.Contains(ok.Installed, "8.4.13-13.1") {
		t.Errorf("%+v", ok)
	}
	f := parseCorePkgLine("percona-server-server-debuginfo", true, "@@PKG failed No match for argument: percona-server-server-debuginfo-8.4.13-13.1.el9\n")
	if f.State != "failed" || !strings.Contains(f.Error, "No match") {
		t.Errorf("%+v", f)
	}
	// A script that printed nothing (killed, or dnf hung) is a failure, never a success.
	if n := parseCorePkgLine("x", true, "Complete!\n"); n.State != "failed" {
		t.Errorf("%+v", n)
	}
	if a := parseCorePkgLine("x", false, "@@PKG absent\n"); a.State != "absent" {
		t.Errorf("%+v", a)
	}
}

func TestParseCoreClientProbe(t *testing.T) {
	c := parseCoreClientProbe("arch=aarch64\nel=9\nmemkb=2009000\ncgmax=max\ngdb=GNU gdb (GDB) Red Hat Enterprise Linux 16.3-2.el9\npython=yes\n")
	if c.Arch != "aarch64" || c.EL != "9" || c.MemoryGB != 1.9 || !c.Python || !strings.Contains(c.GDB, "16.3") {
		t.Errorf("%+v", c)
	}
	// A cgroup limit below the host's memory is the one that counts.
	c = parseCoreClientProbe("arch=x86_64\nmemkb=32000000\ncgmax=4294967296\n")
	if c.MemoryGB != 4 {
		t.Errorf("cgroup limit: %+v", c)
	}
	// cgroup v1's "unlimited" is a huge number, not a limit.
	c = parseCoreClientProbe("memkb=8000000\ncgmax=9223372036854771712\n")
	if c.MemoryGB < 7.5 || c.MemoryGB > 7.7 {
		t.Errorf("v1 unlimited: %+v", c)
	}
}

func TestCoreMemoryWarning(t *testing.T) {
	ps, _ := coreDebugPlanFor("ps", "oraclelinux", "8.4")
	pg, _ := coreDebugPlanFor("ppg", "oraclelinux", "17")
	small := &coreClientInfo{MemoryGB: 1.9}
	if w := coreMemoryWarning(&ps, small, false); !strings.Contains(w, "1.9 GB") || !strings.Contains(w, "6 GB") {
		t.Errorf("MySQL on 1.9 GB: %q", w)
	}
	if coreMemoryWarning(&ps, &coreClientInfo{MemoryGB: 8}, false) != "" {
		t.Error("8 GB is enough")
	}
	if coreMemoryWarning(&ps, small, true) != "" {
		t.Error("symbols-only needs no warning")
	}
	if coreMemoryWarning(&pg, small, false) != "" {
		t.Error("PostgreSQL's 64 MB of debug files need no warning")
	}
}

func TestCoreGDBOpts(t *testing.T) {
	t.Setenv(coreGDBVMemEnv, "")
	o := coreGDBOpts{}
	if o.debugDir() != "/usr/lib/debug" || o.vmemKB() != "12582912" {
		t.Errorf("defaults: %s %s", o.debugDir(), o.vmemKB())
	}
	// The interactive session is capped only when the cap is set explicitly.
	if env := strings.Join(o.SessionEnv(), " "); !strings.Contains(env, "DBC_GDB_VMEM_KB= ") && !strings.HasSuffix(env, "DBC_GDB_VMEM_KB=") {
		t.Errorf("session capped by default: %s", env)
	}
	t.Setenv(coreGDBVMemEnv, "4")
	if env := strings.Join(o.SessionEnv(), " "); !strings.Contains(env, "DBC_GDB_VMEM_KB=4194304") {
		t.Errorf("session not capped when set: %s", env)
	}
	t.Setenv(coreGDBVMemEnv, "")
	so := coreGDBOpts{SymbolsOnly: true, DebugDir: "/var/cache/dbcanvas/mongodb-thin/abc"}
	args := strings.Join(so.InitArgs(), " ")
	for _, want := range []string{"set debug-file-directory /nonexistent", "set index-cache enabled on",
		"set index-cache directory " + coreGDBIndexDir, "set debuginfod enabled off"} {
		if !strings.Contains(args, want) {
			t.Errorf("init args lack %q: %s", want, args)
		}
	}
	thin := coreGDBOpts{DebugDir: "/var/cache/dbcanvas/mongodb-thin/abc", TypeDonor: "/d/valkey-server", FactsPath: "/c.readers/core-facts.json"}
	if !strings.Contains(strings.Join(thin.InitArgs(), " "), "debug-file-directory /var/cache/dbcanvas/mongodb-thin/abc") {
		t.Error("thin directory not used")
	}
	env := strings.Join(thin.Env(), " ")
	if !strings.Contains(env, "VALKEY_TYPES=/d/valkey-server") || !strings.Contains(env, "DBC_CORE_FACTS=/c.readers/core-facts.json") {
		t.Errorf("env %s", env)
	}
	cmd := thin.BatchCommand("/r/mysql.mdl.py", "/usr/sbin/mysqld", "/coredumps/core.1")
	if !strings.Contains(cmd, `ulimit -v "$DBC_GDB_VMEM_KB"`) || !strings.Contains(cmd, "-batch") ||
		!strings.HasSuffix(strings.TrimSpace(cmd), "-x /r/mysql.mdl.py /usr/sbin/mysqld /coredumps/core.1") {
		t.Errorf("batch command:\n%s", cmd)
	}
	t.Setenv(coreGDBVMemEnv, "0")
	if (coreGDBOpts{}).vmemKB() != "" {
		t.Error("0 must mean no cap")
	}
	t.Setenv(coreGDBVMemEnv, "12")
	if (coreGDBOpts{}).vmemKB() != "12582912" {
		t.Error("configured cap")
	}
	// The interactive session uses the same rules.
	for _, want := range []string{"ulimit -v", "set index-cache enabled on", "debug-file-directory $DEBUGDIR"} {
		if !strings.Contains(gdbStartScript, want) {
			t.Errorf("gdbStartScript lacks %q", want)
		}
	}
}

func TestCoreGDBAcquireOneAtATime(t *testing.T) {
	ctx := context.Background()
	rel, err := coreGDBAcquire(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	// A second reader on the same client waits …
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := coreGDBAcquire(short, "c1"); err == nil {
		t.Fatal("two gdbs at once on one client")
	}
	// … another client does not.
	rel2, err := coreGDBAcquire(ctx, "c2")
	if err != nil {
		t.Fatal(err)
	}
	rel2()
	rel()
	rel() // releasing twice is harmless
	rel3, err := coreGDBAcquire(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	rel3()
}

// prepEngine answers the preparation's Execs by what each script is.
type prepEngine struct {
	Engine
	mu      sync.Mutex
	core    []byte
	pkgs    map[string]string // package -> the @@PKG line to answer
	server  string            // @@SERVER line ("" = server did not install)
	memkb   string
	stored  []byte
	scripts []string
}

func (e *prepEngine) Exec(_ context.Context, _ string, cmd []string, env []string) (ExecResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	script := cmd[len(cmd)-1]
	e.scripts = append(e.scripts, script)
	get := func(k string) string {
		for _, kv := range env {
			if strings.HasPrefix(kv, k+"=") {
				return kv[len(k)+1:]
			}
		}
		return ""
	}
	switch {
	case script == coreClientProbeScript:
		return ExecResult{Stdout: "arch=aarch64\nel=9\nmemkb=" + e.memkb + "\n"}, nil
	case strings.HasPrefix(script, "stat -L"):
		return ExecResult{Stdout: strconv.Itoa(len(e.core)) + "\n"}, nil
	case strings.HasPrefix(script, "tail -c"):
		off := prepAtoi(get("OFF")) - 1
		n := prepAtoi(get("N"))
		if off > len(e.core) {
			off = len(e.core)
		}
		end := off + n
		if end > len(e.core) {
			end = len(e.core)
		}
		return ExecResult{Stdout: base64.StdEncoding.EncodeToString(e.core[off:end])}, nil
	case strings.Contains(script, "coredump_filter"):
		return ExecResult{}, nil
	case script == corePrepBaseRHEL:
		return ExecResult{Stdout: e.server}, nil
	case script == corePkgRHEL:
		return ExecResult{Stdout: e.pkgs[get("PKG")] + "\n"}, nil
	}
	return ExecResult{}, nil
}

func (e *prepEngine) ExecInput(_ context.Context, _, _ string, cmd, env []string, stdin []byte) (ExecResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stored = append([]byte(nil), stdin...)
	for _, kv := range env {
		if strings.HasPrefix(kv, "P2=") {
			return ExecResult{Stdout: kv[3:] + "\n"}, nil
		}
	}
	return ExecResult{Code: 1}, nil
}

// The MySQL lab's failure: dnf said "No match", the debug package never landed. The step must
// say failed, the session must go symbols-only, and nothing may claim "ready".
func TestCorePrepareNeverDoneWhenDNFFailed(t *testing.T) {
	eng := &prepEngine{
		core:   pxcTestCore(),
		memkb:  "2009000",
		server: "@@SERVER percona-xtradb-cluster-server 8.4.13-13.1.el9\n",
		pkgs: map[string]string{
			"percona-xtradb-cluster-server-debuginfo": "@@PKG ok url percona-xtradb-cluster-server-debuginfo-8.4.13-13.1.el9.aarch64",
			"percona-xtradb-cluster-debuginfo":        "@@PKG failed No match for argument: percona-xtradb-cluster-debuginfo-8.4.13-13.1.el9",
			"percona-xtradb-cluster-debugsource":      "@@PKG absent",
		},
	}
	app := &App{}
	ctx := withEngine(context.Background(), eng)
	var seen []string
	st := app.corePrepare(ctx, "cid-1", corePrepInput{Core: "/coredumps/core.1", Version: "8.4.13-13", OS: "oraclelinux"},
		func(s *corePrepState) {
			if x := s.step(corePrepInstall); x != nil && x.State == "running" && x.M > 0 {
				seen = append(seen, strconv.Itoa(x.N)+"/"+strconv.Itoa(x.M))
			}
		})
	if st.Plan == nil || st.Plan.Product != "pxc" {
		t.Fatalf("the product must come from the core (libgalera mapped): %+v", st.Plan)
	}
	if s := st.step(corePrepInstall); s.State != "failed" || !strings.Contains(s.Detail, "percona-xtradb-cluster-debuginfo") {
		t.Errorf("install step %+v", s)
	}
	if st.Status == "ready" || !st.SymbolsOnly {
		t.Errorf("status %s symbolsOnly %v", st.Status, st.SymbolsOnly)
	}
	if len(seen) == 0 || seen[len(seen)-1] != "4/4" {
		t.Errorf("n of m progress: %v", seen)
	}
	// every package's outcome stays in the step's detail, a quick one too (retest 5: 2 of 4,
	// then done)
	if d := st.step(corePrepInstall).Detail; !strings.Contains(d, "2 of 4 percona-xtradb-cluster-server-debuginfo installed") ||
		!strings.Contains(d, "3 of 4 percona-xtradb-cluster-debuginfo failed") ||
		!strings.Contains(d, "4 of 4 percona-xtradb-cluster-debugsource not in the repository") {
		t.Errorf("install detail does not name each package: %q", d)
	}
	if st.Facts == nil || st.Facts.Hints.GaleraCache == nil || st.FactsPath == "" || len(eng.stored) == 0 {
		t.Errorf("core facts not computed or not stored: %+v %q", st.Facts, st.FactsPath)
	}
	if s := st.step(corePrepCheck); s.State != "warn" || !strings.Contains(s.Detail, "galera.cache") {
		t.Errorf("check step %+v", s)
	}
	warned := false
	for _, w := range st.Warnings {
		warned = warned || strings.Contains(w, "1.9 GB")
	}
	if warned {
		t.Error("symbols-only after a failed install: no memory warning expected")
	}
	if !bytes.Contains(eng.stored, []byte(`"galera_cache"`)) {
		t.Error("stored facts lack the gcache hint")
	}
}

func TestCorePrepareReadyAndMemoryWarning(t *testing.T) {
	eng := &prepEngine{
		core:   pxcTestCore(),
		memkb:  "2009000",
		server: "@@SERVER percona-server-server 8.4.13-13.1.el9\n",
		pkgs: map[string]string{
			"percona-server-server-debuginfo": "@@PKG ok repo-enabled percona-server-server-debuginfo-8.4.13-13.1.el9.aarch64",
			"percona-server-debuginfo":        "@@PKG ok repo-enabled percona-server-debuginfo-8.4.13-13.1.el9.aarch64",
			"percona-server-debugsource":      "@@PKG ok repo-enabled percona-server-debugsource-8.4.13-13.1.el9.aarch64",
		},
	}
	app := &App{}
	st := app.corePrepare(withEngine(context.Background(), eng), "cid-2",
		corePrepInput{Core: "/coredumps/core.2", Product: "ps", Version: "8.4.13-13", OS: "oraclelinux"}, nil)
	if st.Status != "ready" || st.SymbolsOnly || st.DebugDir != "/usr/lib/debug" {
		t.Errorf("status %s symbolsOnly %v debugDir %s steps %+v", st.Status, st.SymbolsOnly, st.DebugDir, st.Steps)
	}
	warned := false
	for _, w := range st.Warnings {
		warned = warned || strings.Contains(w, "1.9 GB")
	}
	if !warned {
		t.Errorf("MySQL with debug files on 1.9 GB must warn: %v", st.Warnings)
	}
	if s := st.step(corePrepTypes); s.State != "skipped" {
		t.Errorf("types step %+v", s)
	}
	if snap := corePrepSnapshot("cid-2", "/coredumps/core.2"); snap == nil || snap.Status != "ready" {
		t.Errorf("snapshot %+v", snap)
	}
	o := st.gdbOpts()
	if o.SymbolsOnly || o.FactsPath == "" {
		t.Errorf("gdb opts %+v", o)
	}
}

func prepAtoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// The scripts must at least parse.
func TestCorePrepScriptsParse(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	for name, s := range map[string]string{"baseRHEL": corePrepBaseRHEL, "baseDebian": corePrepBaseDebian,
		"pkgRHEL": corePkgRHEL, "pkgDebian": corePkgDebian, "mongoThin": coreMongoThinScript,
		"valkeyDonor": coreValkeyDonorScript, "probe": coreClientProbeScript, "gdbStart": gdbStartScript,
		"gdbInstallRHEL": gdbInstallRHEL, "batch": coreGDBOpts{}.BatchCommand("/s.py", "/b", "/c")} {
		cmd := exec.Command("bash", "-n")
		cmd.Stdin = strings.NewReader(s)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s does not parse: %v\n%s", name, err, out)
		}
	}
}

// corePkgRHEL against fake dnf/rpm/percona-release/curl: the package counts as installed only when
// rpm -q says so at the version-release, whatever dnf printed or returned.
func TestCorePkgRHELScenarios(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	const fakeRPM = `#!/bin/bash
# rpm -q --qf FMT PKG | rpm -ivh --nodeps FILE
p="${@: -1}"
if [ "$1" = -ivh ]; then [ "$RPM_IVH" = yes ] && { touch "$STATE/inst.$PKG"; exit 0; }; echo "error: failed"; exit 1; fi
if [ -f "$STATE/inst.$p" ]; then echo "$p-$VRFAKE.aarch64"; exit 0; fi
echo "package $p is not installed"; exit 1
`
	// DNF_MODE: nomatch-then-ok (needs the repo enabled), silent (exit 0, prints No match,
	// installs nothing), fail, local-ok (only a downloaded file installs).
	const fakeDNF = `#!/bin/bash
last="${@: -1}"
case "$DNF_MODE" in
  nomatch-then-ok)
    if [ -f "$STATE/enabled" ]; then touch "$STATE/inst.$PKG"; echo Complete!; exit 0; fi
    echo "No match for argument: $last"; exit 1 ;;
  silent) echo "No match for argument: $last"; exit 0 ;;
  local-ok)
    case "$last" in /*.rpm) touch "$STATE/inst.$PKG"; exit 0 ;; esac
    echo "No match for argument: $last"; exit 1 ;;
  *) echo "Error: something"; exit 1 ;;
esac
`
	const fakePR = `#!/bin/bash
touch "$STATE/enabled"
`
	const fakeCurl = `#!/bin/bash
# curl ... -o FILE URL
out=""; while [ $# -gt 1 ]; do [ "$1" = -o ] && out="$2"; shift; done
echo "$1" > "$STATE/url"
[ "$CURL_OK" = yes ] && { : > "$out"; exit 0; }
echo "curl: (22) 404" >&2; exit 22
`
	cases := []struct {
		mode, curl, url, ivh, want, from string
	}{
		{"nomatch-then-ok", "no", "", "no", "ok", "repo-enabled"},
		{"silent", "no", "", "no", "failed", ""},
		{"silent", "yes", "https://repo.percona.com/ps-84-lts/yum/release/9/RPMS/aarch64/x.rpm", "no", "failed", ""},
		{"silent", "yes", "https://repo.percona.com/ps-84-lts/yum/release/9/RPMS/aarch64/x.rpm", "yes", "ok", "url"},
		{"fail", "no", "https://repo.percona.com/x.rpm", "yes", "failed", ""},
		{"local-ok", "yes", "https://repo.percona.com/ps-84-lts/yum/release/9/RPMS/aarch64/x.rpm", "no", "ok", "url"},
	}
	for _, c := range cases {
		dir := t.TempDir()
		bin := dir + "/bin"
		state := dir + "/state"
		_ = os.MkdirAll(bin, 0o755)
		_ = os.MkdirAll(state, 0o755)
		for n, body := range map[string]string{"rpm": fakeRPM, "dnf": fakeDNF, "percona-release": fakePR, "curl": fakeCurl} {
			if err := os.WriteFile(bin+"/"+n, []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("bash", "-c", corePkgRHEL)
		cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "STATE=" + state, "DNF_MODE=" + c.mode, "CURL_OK=" + c.curl, "RPM_IVH=" + c.ivh,
			"PKG=percona-server-debuginfo", "VR=8.4.13-13.1.el9", "VRFAKE=8.4.13-13.1.el9", "REPO=ps-84-lts",
			"URL=" + c.url, "OPTIONAL=no"}
		out, _ := cmd.CombinedOutput()
		ps := parseCorePkgLine("percona-server-debuginfo", true, string(out))
		if ps.State != c.want || ps.From != c.from {
			t.Errorf("%s/curl=%s/ivh=%s: %+v\n%s", c.mode, c.curl, c.ivh, ps, out)
		}
	}
}

// V-1: the Valkey donor for a 9.1.5-1.el9 core. Percona's source rpm is
// percona-valkey-9.1.5-1.generic.src (not …-1.el9.src), the wrapper must hand the version to the
// tool with -v, and must find the binary where the tool leaves it (OUTDIR/<ver>.<arch>/).
func TestCoreValkeyDonorGenericSRPM(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	tool, err := os.ReadFile("core_readers/_tools/valkey-type-donor.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bin, state, cache := dir+"/bin", dir+"/state", dir+"/cache"
	_ = os.MkdirAll(bin, 0o755)
	_ = os.MkdirAll(state, 0o755)
	fakes := map[string]string{
		// only the generic source rpm exists in the repositories
		"dnf": `#!/bin/bash
echo "$*" >> "$STATE/dnf"
[ "$1" = -y ] && exit 0
for a in "$@"; do [ "$a" = percona-valkey-9.1.5-1.generic.src ] && { echo https://repo/percona-valkey-9.1.5-1.generic.src.rpm; exit 0; }; done
exit 0
`,
		"curl":     "#!/bin/bash\nout=\"\"; while [ $# -gt 1 ]; do [ \"$1\" = -o ] && out=\"$2\"; shift; done\necho \"$1\" > \"$STATE/url\"; : > \"$out\"\n",
		"rpm2cpio": "#!/bin/bash\nexit 0\n",
		"cpio":     "#!/bin/bash\nmkdir -p t/valkey-9.1.5/src && tar czf valkey-9.1.5.tar.gz -C t valkey-9.1.5\n",
		"make":     "#!/bin/bash\nmkdir -p src && printf '#!/bin/true\\n' > src/valkey-server && chmod +x src/valkey-server\n",
		"rpm":      "#!/bin/bash\necho 'package percona-valkey is not installed'; exit 1\n",
	}
	for n, body := range fakes {
		if err := os.WriteFile(bin+"/"+n, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(dir+"/tool.sh", tool, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func() string {
		cmd := exec.Command("bash", "-c", coreValkeyDonorScript)
		cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "STATE=" + state, "CACHE=" + cache, "TOOL=" + dir + "/tool.sh", "VERSION=9.1.5-1.el9"}
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	out := run()
	if !strings.Contains(out, "@@DONOR "+cache+"/valkey-server built") {
		log, _ := os.ReadFile(cache + "/build.log")
		t.Fatalf("no donor: %s\n%s", out, log)
	}
	if u, _ := os.ReadFile(state + "/url"); !strings.Contains(string(u), "9.1.5-1.generic.src.rpm") {
		t.Errorf("downloaded %q", u)
	}
	if out := run(); !strings.Contains(out, "cached") {
		t.Errorf("second run: %s", out)
	}
}

// MongoDB re-test N-2/N-3: the thin build creates its cache directory and checks the room there,
// a build already done is found without building, and once it exists the readers get types.
func TestCoreMongoThinCacheAndUse(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	dir := t.TempDir()
	bin := dir + "/bin"
	_ = os.MkdirAll(bin, 0o755)
	_ = os.WriteFile(bin+"/readelf", []byte("#!/bin/bash\necho '    Build ID: 55506bda7b2559d9656ac1cbc36d0de1ce187c33'\n"), 0o755)
	_ = os.WriteFile(bin+"/dnf", []byte("#!/bin/bash\nexit 1\n"), 0o755)
	cache := dir + "/var/cache/dbcanvas/mongodb-thin" // does not exist, as on a new client
	run := func(extra ...string) string {
		cmd := exec.Command("bash", "-c", coreMongoThinScript)
		cmd.Env = append([]string{"PATH=" + bin + ":/usr/bin:/bin", "BIN=/usr/bin/mongod", "CACHE=" + cache, "PKG=percona-server-mongodb-server-debuginfo",
			"VR=8.0.40-17.el9", "REPO=", "URL=", "TOOL=/nonexistent"}, extra...)
		out, _ := cmd.CombinedOutput()
		return strings.TrimSpace(string(out))
	}
	if out := run("CHECK_ONLY=1"); !strings.Contains(out, "@@NONE") {
		t.Errorf("check only, nothing built: %q", out)
	}
	if out := run("NEED_KB=999999999999"); !strings.Contains(out, "GB needed") {
		t.Errorf("room check: %q", out)
	}
	if fi, err := os.Stat(cache); err != nil || !fi.IsDir() {
		t.Fatalf("the cache directory was not created: %v", err)
	}
	if out := run("NEED_KB=1"); strings.Contains(out, "no room") || strings.Contains(out, "work directory") || !strings.Contains(out, "could not be downloaded") {
		t.Errorf("a new client's build must get past the work directory: %q", out)
	}
	thinDir := cache + "/55506bda7b2559d9656ac1cbc36d0de1ce187c33"
	f := thinDir + "/.build-id/55/506bda7b2559d9656ac1cbc36d0de1ce187c33.debug"
	_ = os.MkdirAll(path.Dir(f), 0o755)
	_ = os.WriteFile(f, []byte("x"), 0o644)
	if out := run("CHECK_ONLY=1"); out != "@@THIN "+thinDir+" cached" {
		t.Errorf("check only, built: %q", out)
	}
	// the preparation is symbols-only for MongoDB; the thin file turns types on for the readers
	st := &corePrepState{SymbolsOnly: true, ThinDebug: thinDir, Status: "limited"}
	o := st.gdbOpts()
	if o.SymbolsOnly || o.DebugDir != thinDir || !strings.Contains(strings.Join(o.InitArgs(), " "), "debug-file-directory "+thinDir) {
		t.Errorf("readers do not get the thin file: %+v", o)
	}
	if s := o.sessionOpts(); !s.SymbolsOnly {
		t.Errorf("the Stack session should stay symbols-only: %+v", s)
	}
	in := coreReaderInfoFor(&coreReader{ID: "mongodb.ops", Engine: "mongodb", Needs: "debuginfo"}, "psmdb", o)
	if !strings.Contains(in.Command, "set debug-file-directory "+thinDir+"'") {
		t.Errorf("by hand: %s", in.Command)
	}
	if o := (&corePrepState{SymbolsOnly: true}).gdbOpts(); !o.SymbolsOnly {
		t.Error("no thin file: still symbols only")
	}
}
