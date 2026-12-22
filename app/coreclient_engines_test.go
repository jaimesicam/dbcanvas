package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// coreclient_engines_test.go — the analysis client for PostgreSQL, MongoDB and Valkey cores: the
// packages and repositories it installs per engine, the build a collected core asks for, and the
// collect job itself, run for real against local directories.

func envOf(env []string, k string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, k+"="); ok {
			return v
		}
	}
	return ""
}

// Every engine a core can be taken of has a product the Linux Client deploys, and the deploy
// installs each one from its preparation plan: the series' repository, the server package, the
// module EL8 hides it behind, and the tools the types step needs.
func TestCoreClientPackagesAndReposPerEngine(t *testing.T) {
	for _, p := range []string{"ps", "pxc", "ppg", "psmdb", "valkey"} {
		if !sliceHas(gdbProducts, p) {
			t.Errorf("%s is not a product the analysis client deploys", p)
		}
	}
	cases := []struct {
		product, os, major  string
		repo, pkgs, modules string
		tools               []string
		binary, name        string
	}{
		{"ppg", "oraclelinux", "17", "ppg-17", "percona-postgresql17-server", "postgresql", []string{"gdb", "elfutils", "curl"}, "/usr/pgsql-17/bin/postgres", "postgres"},
		{"ppg", "ubuntu", "16", "ppg-16", "percona-postgresql-16", "postgresql", []string{"gdb", "elfutils"}, "/usr/lib/postgresql/16/bin/postgres", "postgres"},
		{"psmdb", "rocky", "8.0", "psmdb-80", "percona-server-mongodb-server", "", []string{"python3", "cpio"}, "/usr/bin/mongod", "mongod"},
		{"psmdb", "oraclelinux", "7.0", "psmdb-70", "percona-server-mongodb-server", "", []string{"python3"}, "/usr/bin/mongod", "mongod"},
		{"valkey", "oraclelinux", "9.1", "valkey-91", "percona-valkey", "", []string{"gcc", "make", "openssl-devel"}, "/usr/bin/valkey-server", "valkey-server"},
		{"valkey", "debian", "9.1", "valkey-91", "percona-valkey-server", "", []string{"gdb"}, "/usr/bin/valkey-server", "valkey-server"},
		{"ps", "oraclelinux", "8.4", "ps-84-lts", "", "mysql", []string{"gdb"}, "/usr/sbin/mysqld", "mysqld"},
	}
	for _, c := range cases {
		plan, err := coreDebugPlanFor(c.product, c.os, c.major)
		if err != nil {
			t.Fatalf("%s %s: %v", c.product, c.os, err)
		}
		env := coreBaseEnv(plan, isDebianOS(c.os), "1.2.3-4")
		if got := envOf(env, "REPO"); got != c.repo {
			t.Errorf("%s %s %s: REPO %q, want %q", c.product, c.os, c.major, got, c.repo)
		}
		if c.pkgs != "" && envOf(env, "PKGS") != c.pkgs {
			t.Errorf("%s %s: PKGS %q, want %q", c.product, c.os, envOf(env, "PKGS"), c.pkgs)
		}
		if envOf(env, "MAIN") != plan.Server[0] || envOf(env, "VER") != "1.2.3-4" {
			t.Errorf("%s: MAIN %q VER %q", c.product, envOf(env, "MAIN"), envOf(env, "VER"))
		}
		if got := envOf(env, "MODULES"); got != c.modules {
			t.Errorf("%s: MODULES %q, want %q", c.product, got, c.modules)
		}
		tools := " " + envOf(env, "TOOLS") + " "
		for _, tl := range c.tools {
			if !strings.Contains(tools, " "+tl+" ") {
				t.Errorf("%s %s: TOOLS %q has no %s", c.product, c.os, tools, tl)
			}
		}
		if got := gdbServerBinaryFor(c.product, c.os, c.major); got != c.binary {
			t.Errorf("%s %s: binary %q, want %q", c.product, c.os, got, c.binary)
		}
		benv := gdbBinaryEnv(c.product, c.os, c.major)
		if envOf(benv, "NAME") != c.name || envOf(benv, "PKGBIN") != c.binary {
			t.Errorf("%s: binary env %v", c.product, benv)
		}
	}
	// The scripts: EL8's AppStream module is disabled per product, and a Debian client without
	// percona-release gets it before the series is enabled.
	if !strings.Contains(corePrepBaseRHEL, `for m in ${MODULES:-mysql}; do dnf -y -q module disable "$m"`) {
		t.Error("the EL base script does not disable $MODULES")
	}
	i, j := strings.Index(corePrepBaseDebian, "percona-release_latest"), strings.Index(corePrepBaseDebian, `percona-release enable "$REPO"`)
	if i < 0 || j < 0 || i > j {
		t.Error("the Debian base script does not install percona-release before enabling the series")
	}
}

// A version a collected core carries is the node's installed version-release: the catalogue
// minor with the package's release after it is the same build, another minor is not.
func TestGDBVersionInCatalog(t *testing.T) {
	minors := []string{"8.4.13-13", "8.4.1-1", "17.5", "9.1.5-1"}
	for v, want := range map[string]bool{
		"8.4.13-13": true, "8.4.13-13.1": true, "17.5-1": true, "17.5.1": true, "9.1.5-1": true,
		"8.4.1-13": false, "8.4.13-1": false, "17.6": false, "9.1.4-1": false, "": false,
	} {
		if got := gdbVersionInCatalog(minors, v); got != want {
			t.Errorf("%q: %v, want %v", v, got, want)
		}
	}
	// P-3 / PXC 3: newer than the catalogue in the same major is kept; older or another major is not
	for v, want := range map[string]bool{
		"17.12.1-10.3": true, "17.12.1-7.1": false, "17.11-1": false, "18.0-1": false, "": false,
	} {
		if got := gdbVersionNewerThanCatalog("17", []string{"17.12.1-7.1", "17.11-2"}, v); got != want {
			t.Errorf("newer %q: %v, want %v", v, got, want)
		}
	}
	if !gdbVersionNewerThanCatalog("8.4", []string{"8.4.11-12.1", "8.4.10-10.1"}, "8.4.13-13.1") {
		t.Error("PXC 8.4.13-13.1")
	}
	for in, want := range map[string]string{
		"17.5-1.el9": "17.5-1", "8.4.13-13.1.el9": "8.4.13-13.1", "1:17.5-1.bookworm": "17.5-1",
		"9.1.5-1.noble": "9.1.5-1", "8.0.12-4.el8_10": "8.0.12-4", "8.0.40-17": "8.0.40-17", "": "",
	} {
		if got := coreCatalogVersion(in); got != want {
			t.Errorf("coreCatalogVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

// The build a collected core asks for: the engine and product from the node's type, the series
// from its design (the frame's when it is a cluster member), then the exact version, the series
// and the architecture from what the node had installed.
func TestCoreSourceBuildPerEngine(t *testing.T) {
	doc := designDoc{
		Nodes: []designNode{
			{ID: "pg1", Type: "pg", OS: "oraclelinux", OSVersion: "9", Arch: "arm64", PGMajor: "17", PGVersion: "17.5"},
			{ID: "m1", Type: "psmdb", FrameID: "rs", OS: "rocky", OSVersion: "8"},
			{ID: "v1", Type: "valkey", OS: "oraclelinux", OSVersion: "9", ValkeyMajor: "9.1"},
			{ID: "x1", Type: "pxc", FrameID: "px", OS: "oraclelinux", OSVersion: "9"},
		},
		Frames: []designFrame{
			{ID: "rs", Type: "psmrs", OS: "oraclelinux", OSVersion: "9", PSMDBMajor: "8.0", PSMDBVersion: "8.0.40-17"},
			{ID: "px", Type: "pxc", OS: "oraclelinux", OSVersion: "9", PXCMajor: "8.4", PXCVersion: "8.4.5-5.1"},
		},
	}
	cases := []struct {
		nid, engine, product, major, version, os string
	}{
		{"pg1", "postgres", "ppg", "17", "17.5", "oraclelinux"},
		{"m1", "mongodb", "psmdb", "8.0", "8.0.40-17", "oraclelinux"},
		{"v1", "valkey", "valkey", "9.1", "", "oraclelinux"},
		{"x1", "mysql", "pxc", "8.4", "8.4.5-5.1", "oraclelinux"},
	}
	for _, c := range cases {
		w := coreSourceBuild(doc, c.nid)
		if w.Engine != c.engine || w.Product != c.product || w.Major != c.major || w.Version != c.version || w.OS != c.os {
			t.Errorf("%s: %+v", c.nid, w)
		}
	}
	if w := coreSourceBuild(doc, "pg1"); w.Arch != "arm64" {
		t.Errorf("pg1: arch %q, want the node's arm64", w.Arch)
	}

	// The design said "latest": what is installed decides, and with it the series.
	w := coreSourceBuild(doc, "v1")
	coreApplyInstalled(&w, map[string]string{"pkg": "percona-valkey", "pkgver": "9.1.5-1.el9", "arch": "aarch64", "bin": "/usr/bin/valkey-server"})
	if w.Version != "9.1.5-1" || w.Major != "9.1" || w.Arch != "arm64" || w.Binary != "valkey-server" || w.Package != "percona-valkey" || w.PackageVersion != "9.1.5-1.el9" {
		t.Errorf("valkey after staging: %+v", w)
	}
	w = coreSourceBuild(doc, "pg1")
	coreApplyInstalled(&w, map[string]string{"pkgver": "17.5-1.el9", "arch": "x86_64", "bin": "/usr/pgsql-17/bin/postgres"})
	if w.Version != "17.5-1" || w.Major != "17" || w.Arch != "amd64" || w.Binary != "postgres" {
		t.Errorf("postgres after staging: %+v", w)
	}
	// Nothing reported: the design stands.
	w = coreSourceBuild(doc, "m1")
	coreApplyInstalled(&w, map[string]string{})
	if w.Version != "8.0.40-17" || w.Major != "8.0" {
		t.Errorf("mongodb with no package answer: %+v", w)
	}
}

// The binary probe finds each engine's daemon in a collected tree at its package path, and falls
// back to the installed package's binary when the mount holds none.
func TestGDBBinaryProbePerEngine(t *testing.T) {
	if _, err := exec.LookPath("readelf"); err != nil {
		t.Skip("readelf is not installed")
	}
	run := func(mount string, env []string) map[string]string {
		script := strings.ReplaceAll(gdbBinaryProbeScript, gdbSysrootMount, mount)
		cmd := exec.Command("sh", "-c", script)
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("probe: %v: %s", err, out)
		}
		kv := map[string]string{}
		for _, ln := range strings.Split(string(out), "\n") {
			if k, v, ok := strings.Cut(ln, "="); ok {
				kv[k] = v
			}
		}
		return kv
	}
	tree := t.TempDir()
	pg := filepath.Join(tree, "usr/pgsql-17/bin/postgres")
	os.MkdirAll(filepath.Dir(pg), 0o755)
	os.WriteFile(pg, []byte("x"), 0o755)
	kv := run(tree, gdbBinaryEnv("ppg", "oraclelinux", "17"))
	if kv["binary"] != pg || kv["source"] != "mounted" {
		t.Errorf("postgres in a collected tree: %v", kv)
	}

	inst := t.TempDir()
	vk := filepath.Join(inst, "valkey-server")
	os.WriteFile(vk, []byte("#!/bin/sh\n"), 0o755)
	kv = run(t.TempDir(), []string{"NAME=valkey-server", "PKGBIN=" + vk})
	if kv["binary"] != vk || kv["source"] != "installed" {
		t.Errorf("valkey from the package: %v", kv)
	}

	flat := t.TempDir()
	os.WriteFile(filepath.Join(flat, "mysqld"), []byte("x"), 0o755)
	kv = run(flat, nil)
	if kv["binary"] != filepath.Join(flat, "mysqld") || kv["source"] != "mounted" {
		t.Errorf("mysqld in a flat directory, no NAME given: %v", kv)
	}
}

// The Linux Client deploy for a PostgreSQL core installs the server pinned to the core's version
// and its debug package, with the same scripts the preparation runs, and says symbols-only only
// where the plan is (MongoDB).
func TestLinuxClientInstallPlan(t *testing.T) {
	app := &App{}
	eng := &prepEngine{
		memkb:  "8000000",
		server: "@@SERVER percona-postgresql17-server 17.5-1.el9\n",
		pkgs: map[string]string{
			"percona-postgresql17-server-debuginfo": "@@PKG ok repo percona-postgresql17-server-debuginfo-17.5-1.el9.aarch64",
			"percona-postgresql17-debugsource":      "@@PKG absent",
		},
	}
	ctx := withEngine(context.Background(), eng)
	var cfg linuxClientConfig
	var log []string
	symbolsOnly, ok := app.linuxClientInstallPlan(ctx, "cid", "oraclelinux", "ppg", "17", "17.5-1", &cfg, func(s string) { log = append(log, s) })
	if !ok || symbolsOnly {
		t.Fatalf("ppg: ok %v symbolsOnly %v status %q log %v", ok, symbolsOnly, cfg.Status, log)
	}
	var base, pkgs int
	for _, s := range eng.scripts {
		switch s {
		case corePrepBaseRHEL:
			base++
		case corePkgRHEL:
			pkgs++
		}
	}
	if base != 1 || pkgs != 2 {
		t.Errorf("ran the base script %d times and the package script %d times, want 1 and 2", base, pkgs)
	}
	if !strings.Contains(strings.Join(log, "\n"), "percona-postgresql17-server-debuginfo-17.5-1.el9.aarch64") {
		t.Errorf("the log does not say what was installed: %v", log)
	}

	// MongoDB: the server only; its debug package is for the thin file at Analyse.
	eng = &prepEngine{memkb: "8000000", server: "@@SERVER percona-server-mongodb-server 8.0.40-17.el9\n", pkgs: map[string]string{}}
	ctx = withEngine(context.Background(), eng)
	symbolsOnly, ok = app.linuxClientInstallPlan(ctx, "cid", "oraclelinux", "psmdb", "8.0", "8.0.40-17", &cfg, func(string) {})
	if !ok || !symbolsOnly {
		t.Errorf("psmdb: ok %v symbolsOnly %v", ok, symbolsOnly)
	}
	for _, s := range eng.scripts {
		if s == corePkgRHEL {
			t.Error("the MongoDB debug package was installed at deploy")
		}
	}

	// The server did not install: not ok, and the status says which package.
	eng = &prepEngine{memkb: "8000000"}
	ctx = withEngine(context.Background(), eng)
	cfg = linuxClientConfig{}
	if _, ok = app.linuxClientInstallPlan(ctx, "cid", "oraclelinux", "valkey", "9.1", "", &cfg, func(string) {}); ok || !strings.Contains(cfg.Status, "percona-valkey") {
		t.Errorf("valkey with no server: ok %v status %q", ok, cfg.Status)
	}
}

// localEngine runs a node's and the helper's scripts on this machine, with the fixed paths they
// use (the node's staging directory, the helper's mount) moved into a test directory.
type localEngine struct {
	Engine
	rep *strings.Replacer
}

func (e *localEngine) Exec(ctx context.Context, _ string, cmd []string, env []string) (ExecResult, error) {
	args := make([]string, len(cmd))
	for i, c := range cmd {
		args[i] = e.rep.Replace(c)
	}
	c := exec.CommandContext(ctx, args[0], args[1:]...)
	c.Env = os.Environ()
	for _, kv := range env {
		c.Env = append(c.Env, e.rep.Replace(kv))
	}
	var so, se bytes.Buffer
	c.Stdout, c.Stderr = &so, &se
	err := c.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code, err = ee.ExitCode(), nil
	}
	return ExecResult{Stdout: so.String(), Stderr: se.String(), Code: code}, err
}

func (e *localEngine) ContainerCreate(context.Context, ContainerSpec) (string, error) {
	return "helper", nil
}
func (e *localEngine) ContainerStart(context.Context, string) error { return nil }
func (e *localEngine) ContainerRemove(context.Context, string)      {}
func (e *localEngine) CopyFile(_ context.Context, _, dir, name string, mode int64, content []byte) error {
	return os.WriteFile(filepath.Join(e.rep.Replace(dir), name), content, os.FileMode(mode))
}

// The collect job for a Valkey core, end to end: the node finds valkey-server, packs it with its
// libraries, the core and the beside directory; the helper unpacks them where the analysis client
// mounts them; the build says valkey-server, the node's architecture, and what arrived.
func TestCoreCollectValkeyCore(t *testing.T) {
	for _, tool := range []string{"ldd", "gzip", "tar", "base64", "dd"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}
	dir := t.TempDir()
	stage, root, bin, crash := filepath.Join(dir, "stage"), filepath.Join(dir, "root"), filepath.Join(dir, "bin"), filepath.Join(dir, "crash")
	for _, d := range []string{root, bin, crash} {
		os.MkdirAll(d, 0o755)
	}
	tr, err := exec.LookPath("true")
	if err != nil {
		t.Skip("no true(1)")
	}
	b, _ := os.ReadFile(tr)
	os.WriteFile(filepath.Join(bin, "valkey-server"), b, 0o755)
	core := filepath.Join(crash, "core.valkey-server.4242")
	data := bytes.Repeat([]byte("core!"), 600_000) // 3 MB
	os.WriteFile(core, data, 0o600)
	os.MkdirAll(core+".beside/proc", 0o755)
	os.WriteFile(core+".beside/proc/maps.txt", []byte("maps"), 0o644)

	t.Setenv("GDB_MOUNT_ROOT", "/srv/coredumps")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	eng := &localEngine{rep: strings.NewReplacer(coreStageDir, stage, gdbProbeMount+"/", root+"/")}
	where := coreCollected{Engine: "valkey", Product: "valkey", Major: "9.1",
		CoreDir: "/srv/coredumps/dbcanvas/lab-v1/cores", LibDir: "/srv/coredumps/dbcanvas/lab-v1/libs", Core: "core.valkey-server.4242"}
	var progress []string
	if err := (&App{}).collectNodeCore(context.Background(), eng, eng, "node", core, &where, func(s string) { progress = append(progress, s) }); err != nil {
		t.Fatal(err)
	}
	if where.Binary != "valkey-server" || where.CoreBytes != int64(len(data)) || where.Libs == 0 || coreArchName(where.Arch) == "" {
		t.Errorf("collected: %+v", where)
	}
	got, err := os.ReadFile(filepath.Join(root, "dbcanvas/lab-v1/cores/core.valkey-server.4242"))
	if err != nil || !bytes.Equal(got, data) {
		t.Errorf("the core did not arrive whole: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(root, "dbcanvas/lab-v1/cores/core.valkey-server.4242.beside/proc/maps.txt")); err != nil || string(b) != "maps" {
		t.Errorf("the beside directory did not arrive: %v", err)
	}
	found := false
	filepath.Walk(filepath.Join(root, "dbcanvas/lab-v1/libs"), func(p string, fi os.FileInfo, _ error) error {
		if fi != nil && !fi.IsDir() && fi.Name() == "valkey-server" {
			found = true
		}
		return nil
	})
	if !found {
		t.Error("valkey-server is not in the library directory")
	}
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Error("the node's staging directory was left behind")
	}

	// The listing finds the core where Take a core puts it, for any engine.
	script := strings.ReplaceAll(coreListScript, "/var/crash", crash)
	cmd := exec.Command("bash", "-c", script)
	cmd.Env = append(os.Environ(), "ENGINE=valkey")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), core) {
		t.Errorf("listing: %v: %s", err, out)
	}
}

// A finished preparation is kept beside the readers' host cache, so a restart keeps "ready"; a
// running one is not kept.
func TestCorePrepStateSurvivesARestart(t *testing.T) {
	old := coreReaderCacheDir
	dir := t.TempDir()
	coreReaderCacheDir = func() string { return dir }
	defer func() { coreReaderCacheDir = old }()

	st := newCorePrepState("/coredumps/core.pg.7")
	st.Status, st.SymbolsOnly, st.DebugDir, st.FactsPath = "ready", false, "/usr/lib/debug", "/var/lib/dbcanvas/cores/core.pg.7.readers/core-facts.json"
	corePrepSave("cid-persist", st)
	defer corePrepStates.Delete("cid-persist\x00/coredumps/core.pg.7")
	if !strings.HasPrefix(corePrepStatePath("cid-persist", st.Core), dir) {
		t.Errorf("kept at %s, not beside the readers' cache %s", corePrepStatePath("cid-persist", st.Core), dir)
	}
	corePrepStates.Delete("cid-persist\x00/coredumps/core.pg.7") // the restart
	got := corePrepSnapshot("cid-persist", "/coredumps/core.pg.7")
	if got == nil || got.Status != "ready" || got.DebugDir != "/usr/lib/debug" || got.FactsPath != st.FactsPath {
		t.Fatalf("after a restart: %+v", got)
	}
	if o := got.gdbOpts(); o.DebugDir != "/usr/lib/debug" || o.SymbolsOnly {
		t.Errorf("gdb options after a restart: %+v", o)
	}
	// Another container (the client deployed again) starts over.
	if corePrepSnapshot("cid-other", "/coredumps/core.pg.7") != nil {
		t.Error("a new client inherited another container's preparation")
	}
	run := newCorePrepState("/coredumps/core.pg.8")
	corePrepSave("cid-persist", run)
	if _, err := os.Stat(corePrepStatePath("cid-persist", run.Core)); !os.IsNotExist(err) {
		t.Error("a running preparation was kept")
	}
}
