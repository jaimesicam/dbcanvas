package main

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"
)

// coreprep_install.go — the install and types steps of corePrepare.

// coreToolSource returns one of the readers' tools by file name, as embedded in the binary
// (app/core_readers/_tools/<name>): "mongodb-thin-debuginfo.py", "valkey-type-donor.sh". The
// readers' loader owns the embedded tree and sets this at init; until it does, the types step
// says the tool is not available and the session stays symbols-only.
var coreToolSource = func(name string) ([]byte, error) {
	return nil, fmt.Errorf("the readers' tool %s is not in this build", name)
}

const (
	coreToolMongoThin   = "mongodb-thin-debuginfo.py"
	coreToolValkeyDonor = "valkey-type-donor.sh"
	corePrepToolDir     = corePrepCacheDir + "/tools"
)

type (
	corePrepBegin func(id, detail string) time.Time
	corePrepEnd   func(id, state, detail string, t0 time.Time)
)

// coreParseAt splits a script's "@@KEY rest" lines.
func coreParseAt(out string) map[string][]string {
	m := map[string][]string{}
	for _, ln := range strings.Split(out, "\n") {
		ln = strings.TrimSpace(ln)
		if !strings.HasPrefix(ln, "@@") {
			continue
		}
		k, v, _ := strings.Cut(ln[2:], " ")
		m[k] = append(m[k], strings.TrimSpace(v))
	}
	return m
}

// parseCorePkgLine reads corePkgRHEL/Debian's answer for one package.
func parseCorePkgLine(name string, required bool, out string) corePkgState {
	ps := corePkgState{Name: name, Required: required, State: "failed"}
	lines := coreParseAt(out)["PKG"]
	if len(lines) == 0 {
		ps.Error = "no answer from the install script: " + lastLines(strings.TrimSpace(out), 200)
		return ps
	}
	f := strings.Fields(lines[len(lines)-1])
	switch {
	case len(f) >= 3 && f[0] == "ok":
		ps.State, ps.From, ps.Installed = "ok", f[1], f[2]
	case len(f) >= 1 && f[0] == "absent":
		ps.State = "absent"
	default:
		ps.Error = strings.TrimSpace(strings.TrimPrefix(lines[len(lines)-1], "failed"))
		if ps.Error == "" {
			ps.Error = "not installed"
		}
	}
	return ps
}

// corePrepTools are the packages the client needs whatever the engine.
func corePrepTools(p coreDebugPlan, debian bool) []string {
	t := gdbToolPackages()
	if !debian {
		t = append(t, "curl")
		if p.Types == "mongodb-thin" {
			t = append(t, "python3", "cpio")
		}
		if p.Types == "valkey-donor" {
			t = append(t, "gcc", "gcc-c++", "make", "openssl-devel", "systemd-devel", "cpio")
		}
	}
	return t
}

var coreInstallLocks sync.Map // analysis client → *sync.Mutex

// coreInstallTurn waits until no other core's packages are being installed on a client; waiting is
// called when it has to. It returns what ends the turn.
func coreInstallTurn(cid string, waiting func()) func() {
	l, _ := coreInstallLocks.LoadOrStore(cid, &sync.Mutex{})
	mu := l.(*sync.Mutex)
	if !mu.TryLock() {
		waiting()
		mu.Lock()
	}
	return mu.Unlock
}

func (a *App) corePrepInstall(ctx context.Context, cid string, st *corePrepState, in corePrepInput,
	begin corePrepBegin, end corePrepEnd, warn func(string), publish func()) {
	p := *st.Plan
	debian := st.Client.Debian || isDebianOS(in.OS)
	debs := append([]string(nil), p.Debug...)
	opt := append([]string(nil), p.DebugOpt...)
	if p.Extract {
		// MongoDB: the debug package is never installed; the types step unpacks one file of it.
		debs, opt = nil, nil
	}
	m := 1 + len(debs) + len(opt)
	t0 := begin(corePrepInstall, strings.Join(append(append([]string{}, p.Server[0]), append(debs, opt...)...), ", "))
	setN := func(n int, detail string) {
		corePrepMu.Lock()
		s := st.step(corePrepInstall)
		s.N, s.M = n, m
		if detail != "" {
			s.Detail = detail
		}
		corePrepMu.Unlock()
		publish()
	}
	// What is being installed, "n of m", and while its script runs the bytes downloaded and the
	// rate (coreInstallExec), so a slow repository shows as slow and a stalled one fails.
	// Every package's outcome stays in the detail: one that took less than a poll still shows
	// (retest 5: "2 of 4" went straight to done).
	current := ""
	var outcomes []string
	withDone := func(d string) string {
		if len(outcomes) == 0 {
			return d
		}
		return d + " — so far: " + strings.Join(outcomes, "; ")
	}
	runFor := func(label string, k int) corePkgRun {
		current = fmt.Sprintf("%s (%d of %d)", label, k, m)
		return corePkgRun{Proxy: in.Proxy, Progress: func(pr coreInstallProgress) {
			setN(k-1, withDone(current+" · "+pr.String()))
		}}
	}
	setN(0, "")

	// One install at a time per client: apt does not wait for its own lock, so the second of two
	// cores prepared at once was left without its debug packages. It finds them installed now.
	defer coreInstallTurn(cid, func() { setN(0, "waits for another core's packages on this analysis client") })()

	// The server and the tools.
	run0 := runFor(p.Server[0]+" and the tools", 1)
	setN(0, current)
	pkg, vr, warns, err := a.coreInstallServer(ctx, cid, p, debian, in.Version, run0)
	if err != nil {
		msg := "the analysis client did not answer: " + err.Error()
		if errors.Is(err, errCoreInstallStalled) {
			msg = p.Server[0] + ": " + err.Error()
		}
		end(corePrepInstall, "failed", msg, t0)
		st.set(func() { st.SymbolsOnly = true })
		return
	}
	for _, w := range warns {
		warn(w)
	}
	if vr != "" {
		corePrepMu.Lock()
		st.Client.ServerPkg, st.Client.ServerVR = pkg, vr
		corePrepMu.Unlock()
	}
	if vr == "" {
		warn(p.Server[0] + " is not installed: the debug packages cannot be pinned to the core's build")
		outcomes = append(outcomes, fmt.Sprintf("1 of %d %s not installed", m, p.Server[0]))
	} else {
		outcomes = append(outcomes, fmt.Sprintf("1 of %d %s %s", m, p.Server[0], vr))
	}
	if want := strings.TrimSuffix(in.Version, "*"); want != "" && vr != "" &&
		!strings.HasPrefix(vr, want) && !strings.HasPrefix(coreCatalogVersion(vr), want) {
		warn(fmt.Sprintf("%s %s is installed but the core is from %s: its symbols would describe another build",
			p.Server[0], vr, in.Version))
	}
	setN(1, "")

	// Each debug package, n of m.
	n, failed := 1, []string{}
	stalled := ""
	run := func(name string, required bool) {
		if stalled != "" {
			return // the repository did not answer for the last one: it will not for this one
		}
		r := runFor(name, n+1)
		setN(n, withDone(current))
		ps := a.coreInstallDebugPkg(ctx, cid, p, debian, *st.Client, vr, name, required, r)
		corePrepMu.Lock()
		st.Packages = append(st.Packages, ps)
		corePrepMu.Unlock()
		if ps.stalled {
			stalled = name + ": " + ps.Error
		}
		if ps.State == "failed" && required {
			failed = append(failed, name)
		}
		n++
		outcomes = append(outcomes, fmt.Sprintf("%d of %d %s %s", n, m, name, corePkgOutcome(ps)))
		setN(n, withDone(fmt.Sprintf("%s · %d of %d", name, n, m)))
	}
	for _, d := range debs {
		run(d, true)
	}
	for _, d := range opt {
		run(d, false)
	}

	each := ""
	if len(outcomes) > 1 {
		each = " (" + strings.Join(outcomes, "; ") + ")"
	}
	switch {
	case stalled != "":
		end(corePrepInstall, "failed", stalled+" — readers that need types will not run; the symbols-only ones will"+each, t0)
		st.set(func() { st.SymbolsOnly = true })
	case len(failed) > 0:
		// Never "done" when a required package is missing: rpm -q said so.
		end(corePrepInstall, "failed", "not installed: "+strings.Join(failed, ", ")+
			" — readers that need types will not run; the symbols-only ones will"+each, t0)
		st.set(func() { st.SymbolsOnly = true })
	case p.Extract:
		end(corePrepInstall, "done", fmt.Sprintf("%s %s; the debug package is used only to build the thin file", p.Server[0], vr), t0)
	case len(debs) == 0:
		end(corePrepInstall, "warn", fmt.Sprintf("%s %s; no debug package for this OS: symbols only", p.Server[0], vr), t0)
		st.set(func() { st.SymbolsOnly = true })
	default:
		end(corePrepInstall, "done", fmt.Sprintf("%s %s and %d debug package(s), verified with %s%s", p.Server[0], vr, len(debs), map[bool]string{true: "dpkg", false: "rpm -q"}[debian], each), t0)
		st.set(func() { st.DebugDir = "/usr/lib/debug" })
	}
	if p.Mode == "symbols" {
		st.set(func() { st.SymbolsOnly = true })
	}
}

// corePkgOutcome is one package's outcome in a few words.
func corePkgOutcome(ps corePkgState) string {
	switch ps.State {
	case "ok":
		if ps.From == "already" {
			return "already installed"
		}
		return "installed"
	case "absent":
		return "not in the repository (optional)"
	}
	if ps.Error != "" {
		return "failed: " + lastLines(ps.Error, 80)
	}
	return "failed"
}

// coreBaseEnv is the environment of corePrepBaseRHEL/Debian for a plan: the tools, the series'
// repository, the server packages pinned to version, and the package whose version-release is
// reported.
func coreBaseEnv(p coreDebugPlan, debian bool, version string) []string {
	return []string{
		"TOOLS=" + strings.Join(corePrepTools(p, debian), " "),
		"REPO=" + p.Repo, "PKGS=" + strings.Join(p.Server, " "), "OPT=" + strings.Join(p.ServerOpt, " "),
		"VER=" + version, "MAIN=" + p.Server[0], "MODULES=" + coreDisableModules(p.Product),
	}
}

// coreDisableModules are the EL8 AppStream modules that hide a product's packages: the mysql
// module hides Percona Server's, the postgresql module the ppg-NN ones (patroni.go disables it
// for the same reason). A no-op where the module does not exist.
func coreDisableModules(product string) string {
	switch product {
	case "ppg":
		return "postgresql"
	case "ps", "pxc":
		return "mysql"
	}
	return ""
}

// corePkgRun is how one install script runs: the proxy its downloads go through (as environment,
// for curl; dnf and apt have it in their own configuration) and who is told of its progress.
type corePkgRun struct {
	Proxy    string
	Progress func(coreInstallProgress)
}

// coreInstallServer installs the tools, percona-release, the series' repository and the server
// packages pinned to version, on the analysis client, and returns the installed server package
// and its exact version-release ("" when it is not installed) with the script's warnings. The
// preparation's install step and the Linux Client's deploy both run it.
func (a *App) coreInstallServer(ctx context.Context, cid string, p coreDebugPlan, debian bool, version string, run corePkgRun) (pkg, vr string, warns []string, err error) {
	script := corePrepBaseRHEL
	if debian {
		script = corePrepBaseDebian
	}
	res, err := a.coreInstallExec(ctx, cid, []string{"bash", "-c", script},
		append(coreBaseEnv(p, debian, version), coreProxyEnv(run.Proxy)...), run.Progress)
	if err != nil {
		return "", "", nil, err
	}
	at := coreParseAt(res.Stdout)
	warns = at["WARN"]
	if s := at["SERVER"]; len(s) > 0 {
		if f := strings.Fields(s[len(s)-1]); len(f) == 2 {
			pkg, vr = f[0], f[1]
		}
	}
	return pkg, vr, warns, nil
}

// coreInstallDebugPkg installs one debug package at the server's version-release (corePkgRHEL:
// the repository, then the series enabled, then the exact rpm by URL) and says what rpm -q found.
func (a *App) coreInstallDebugPkg(ctx context.Context, cid string, p coreDebugPlan, debian bool, cl coreClientInfo, vr, name string, required bool, run corePkgRun) corePkgState {
	script, url := corePkgRHEL, ""
	if debian {
		script = corePkgDebian
	} else {
		url = coreFallbackURL(p.Repo, cl.EL, cl.Arch, name, vr)
	}
	optional := map[bool]string{true: "no", false: "yes"}[required]
	res, err := a.coreInstallExec(ctx, cid, []string{"bash", "-c", script},
		append([]string{"PKG=" + name, "VR=" + vr, "REPO=" + p.Repo, "URL=" + url, "OPTIONAL=" + optional},
			coreProxyEnv(run.Proxy)...), run.Progress)
	if err != nil {
		return corePkgState{Name: name, Required: required, State: "failed", Error: err.Error(), stalled: errors.Is(err, errCoreInstallStalled)}
	}
	return parseCorePkgLine(name, required, res.Stdout)
}

// corePrepTypes builds the per-build type file MongoDB and Valkey need, from cache when it exists.
func (a *App) corePrepTypes(ctx context.Context, cid string, st *corePrepState, in corePrepInput,
	begin corePrepBegin, end corePrepEnd, warn func(string)) {
	p := *st.Plan
	if p.Types == "" {
		corePrepMu.Lock()
		st.step(corePrepTypes).State = "skipped"
		st.step(corePrepTypes).Detail = "not needed: the debug packages carry the types"
		corePrepMu.Unlock()
		return
	}
	if p.Types == "mongodb-thin" && !in.WithTypes {
		// a reduced debug file built for this build id before (another core, an earlier Read
		// with types) is used without asking again
		if res, err := a.engCtx(ctx).Exec(ctx, cid, []string{"bash", "-c", coreMongoThinScript}, []string{
			"BIN=" + p.Binary, "CACHE=" + corePrepCacheDir + "/mongodb-thin", "CHECK_ONLY=1"}); err == nil {
			if t := coreParseAt(res.Stdout)["THIN"]; len(t) > 0 {
				dir := strings.Fields(t[0])[0]
				st.set(func() { st.ThinDebug = dir })
				corePrepMu.Lock()
				st.step(corePrepTypes).State = "done"
				st.step(corePrepTypes).Detail = "reduced debug file already built for this build: " + dir
				corePrepMu.Unlock()
				return
			}
		}
		corePrepMu.Lock()
		st.step(corePrepTypes).State = "skipped"
		st.step(corePrepTypes).Detail = "symbols only (the default for MongoDB); the reduced debug file is built on request, about 2.7 GB to download once per build"
		corePrepMu.Unlock()
		return
	}
	vr := st.Client.ServerVR
	switch p.Types {
	case "mongodb-thin":
		t0 := begin(corePrepTypes, "reduced mongod debug file, once per build id")
		tool, err := a.corePutTool(ctx, cid, coreToolMongoThin)
		if err != nil {
			end(corePrepTypes, "failed", err.Error(), t0)
			return
		}
		url := coreFallbackURL(p.Repo, st.Client.EL, st.Client.Arch, p.Debug[0], vr)
		res, err := a.engCtx(ctx).Exec(ctx, cid, []string{"bash", "-c", coreMongoThinScript}, append([]string{
			"BIN=" + p.Binary, "CACHE=" + corePrepCacheDir + "/mongodb-thin", "PKG=" + p.Debug[0],
			"VR=" + vr, "REPO=" + p.Repo, "URL=" + url, "TOOL=" + tool,
		}, coreProxyEnv(in.Proxy)...))
		if err != nil {
			end(corePrepTypes, "failed", err.Error(), t0)
			return
		}
		at := coreParseAt(res.Stdout)
		if t := at["THIN"]; len(t) > 0 {
			f := strings.Fields(t[0])
			st.set(func() { st.ThinDebug = f[0] })
			end(corePrepTypes, "done", "reduced debug file "+strings.Join(f[1:], " ")+" in "+f[0], t0)
			// Readers run with the thin directory from now on (corePrepState.gdbOpts); the Stack
			// tab's session stays symbols-only (coreGDBOpts.sessionOpts).
			return
		}
		end(corePrepTypes, "failed", strings.Join(at["FAIL"], "; "), t0)
		warn("MongoDB readers that need types will not run: " + strings.Join(at["FAIL"], "; "))
	case "valkey-donor":
		ver := vr
		if ver == "" {
			ver = in.Version
		}
		cache := corePrepCacheDir + "/valkey-donor/" + coreSafeName(ver) + "-" + coreRPMArch(st.Client.Arch)
		t0 := begin(corePrepTypes, "type donor for "+ver+" "+coreRPMArch(st.Client.Arch)+" (about 4 minutes the first time)")
		tool, err := a.corePutTool(ctx, cid, coreToolValkeyDonor)
		if err != nil {
			end(corePrepTypes, "failed", err.Error(), t0)
			return
		}
		res, err := a.engCtx(ctx).Exec(ctx, cid, []string{"bash", "-c", coreValkeyDonorScript},
			append([]string{"CACHE=" + cache, "TOOL=" + tool, "VERSION=" + ver}, coreProxyEnv(in.Proxy)...))
		if err != nil {
			end(corePrepTypes, "failed", err.Error(), t0)
			return
		}
		at := coreParseAt(res.Stdout)
		if d := at["DONOR"]; len(d) > 0 {
			f := strings.Fields(d[0])
			st.set(func() { st.TypeDonor = f[0] })
			end(corePrepTypes, "done", "type donor "+strings.Join(f[1:], " ")+": "+f[0], t0)
			return
		}
		end(corePrepTypes, "failed", strings.Join(at["FAIL"], "; "), t0)
		warn("Valkey readers that need the server's types will not run: " + strings.Join(at["FAIL"], "; "))
	}
}

// corePutTool copies one of the readers' tools to the client and returns its path there.
func (a *App) corePutTool(ctx context.Context, cid, name string) (string, error) {
	b, err := coreToolSource(name)
	if err != nil {
		return "", err
	}
	if _, err := a.engCtx(ctx).Exec(ctx, cid, []string{"mkdir", "-p", corePrepToolDir}, nil); err != nil {
		return "", fmt.Errorf("create %s on the analysis client: %w", corePrepToolDir, err)
	}
	if err := a.engCtx(ctx).CopyFile(ctx, cid, corePrepToolDir, name, 0o755, b); err != nil {
		return "", fmt.Errorf("copy %s to the analysis client: %w", name, err)
	}
	return path.Join(corePrepToolDir, name), nil
}

// coreSafeName keeps a version string usable as one path element.
func coreSafeName(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "unknown"
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			return r
		}
		return '_'
	}, s)
}
