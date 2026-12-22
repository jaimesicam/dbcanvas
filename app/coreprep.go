package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// coreprep.go — preparing an analysis client for one core: the right build, its debug packages,
// the per-build type files some engines need, and a check of the core itself.
//
// This is spec section 3 ("Analysis node, without a deploy" and "Without debug symbols") and the
// debug-package findings of the labs (17.1 finding 8, 17.2–17.7), in code. It runs against any
// container that will run gdb on the core — the hidden analysis helper of a stack, or a Linux
// Client set up for core-dump analysis — and never against the node that crashed.
//
// The work is a list of steps, the same list the page draws under "Preparing" (mockup, Open):
//
//	identify  Identify the build          engine, product, version, OS, arch of the client
//	needs     Find what the core needs    the core's own notes: executable, mapped objects
//	install   Install the debug packages  "n of m", each verified with rpm -q, never assumed
//	types     Prepare the types           MongoDB thin debug file / Valkey type donor (only those)
//	check     Check the core              truncated?, coredump_filter, absent mappings, memory
//
// The lab lessons this file exists to keep:
//
//   - **A failed dnf is not a done step.** On the MySQL lab node the debug repository was not
//     enabled, dnf printed "No match for argument", and the install script still said done. Every
//     package here is checked with `rpm -q` at the server's exact version-release afterwards; a
//     package that is not there is "failed" whatever dnf's exit status was.
//   - **"No match" means the repository is off**, not that the package does not exist: the
//     script enables the series with percona-release and asks again, and when the repository
//     still cannot be had it fetches the exact rpm by URL (the PXC lab's route). The URL is the
//     upstream layout; DBCanvas's own repository mirror rewrites that host where it is set up.
//   - **Percona Server and PXC need two debug packages**, -server-debuginfo and -debuginfo (the
//     DWZ common file); with only the first gdb prints "could not find supplementary DWARF file"
//     and resolves no types.
//   - **MongoDB's debug package is never handed to gdb** (9.9 GB, gdb was OOM-killed). The
//     mongod debug file is unpacked once, cut down to the compile units the readers use, cached
//     per build id, and the big file deleted. Sessions are symbols-only by default.
//   - **Valkey's debug package has no types for the server's own structures.** A donor build of
//     the same source rpm supplies them; it is built once per (version, arch) and cached.

// corePrepCacheDir is where everything that outlives one core is kept on the analysis client:
// the gdb index cache, the MongoDB thin debug files, the Valkey type donors, downloaded rpms.
// The helper that creates an analysis client should mount a named volume here
// (corePrepCacheVolume) so a later stack of the same build starts warm.
const (
	corePrepCacheDir    = "/var/cache/dbcanvas"
	corePrepCacheVolume = "dbcanvas-core-cache"
	// Where core facts go when the core's own directory is read-only (the Linux Client mounts
	// /coredumps :ro). See coreFactsPath.
	coreStateDir = "/var/lib/dbcanvas/cores"
	// The memory below which the page warns for MySQL with debug files (lab 17.5, 17.6: gdb was
	// OOM-killed at 2 GB; each gdb used 2.5–5.8 GB on the 1.9 GB debug files).
	coreMySQLMinMemGB = 6
)

// ---------------------------------------------------------------- the plan

// coreDebugPlan is what one product needs on the analysis client: the server package (for the
// exact binary), the debug packages, and how a session uses them.
type coreDebugPlan struct {
	Product string `json:"product"` // ps | pxc | ppg | psmdb | valkey
	Engine  string `json:"engine"`  // mysql | postgres | mongodb | valkey
	Label   string `json:"label"`
	Major   string `json:"major"`
	// Repo is the percona-release repository of the series (ps-84-lts, pxc-84-lts, ppg-17,
	// psmdb-80, valkey-91). The same name is the first path element on repo.percona.com, which is
	// what the URL fallback uses.
	Repo string `json:"repo"`
	// Server packages are pinned together (pin_install), exactly as the node types install them.
	Server    []string `json:"server"`
	ServerOpt []string `json:"serverOptional,omitempty"`
	// Debug are required: the core cannot be read with types without every one of them. Each is
	// verified with rpm -q (dpkg -s on Debian) at the server's version.
	Debug []string `json:"debug"`
	// DebugOpt are installed when the repository has them (source listing); not having one is a
	// note, not a failure.
	DebugOpt []string `json:"debugOptional,omitempty"`
	// Binary is where the server package puts the daemon gdb reads.
	Binary string `json:"binary"`
	// Mode is how a session opens a core of this product by default: "debuginfo" or "symbols"
	// (debug-file-directory /nonexistent: the binary's own symbol table only).
	Mode string `json:"mode"`
	// Types is the per-build type file this engine needs on top of the packages:
	// "mongodb-thin" (reduced mongod debug file per build id) or "valkey-donor" (an unstripped
	// build of the same source rpm per version and arch). Empty for the others.
	Types string `json:"types,omitempty"`
	// Extract: the debug package is downloaded and unpacked for one file, never installed
	// (MongoDB: 2.7 GB download, 12.3 GB installed).
	Extract bool `json:"extract,omitempty"`
	// MinMemGB is the memory below which the client gets a warning (MySQL family).
	MinMemGB int      `json:"minMemGB,omitempty"`
	Notes    []string `json:"notes,omitempty"`
}

// coreProductOfEngine maps an engine (as the core's executable names it) to the Percona product
// whose packages carry it. PXC and Percona Server are both mysqld: the caller knows which, the
// core does not (libgalera_smm in the core's mappings is the hint; see coreFacts.Hints).
func coreProductOfEngine(engine string, galera bool) string {
	switch engine {
	case "mysql":
		if galera {
			return "pxc"
		}
		return "ps"
	case "postgres":
		return "ppg"
	case "mongodb":
		return "psmdb"
	case "valkey":
		return "valkey"
	}
	return ""
}

// coreEngineOfExe names the engine from the executable recorded in the core.
func coreEngineOfExe(exe string) string {
	switch b := path.Base(strings.TrimSpace(exe)); {
	case b == "mysqld", strings.HasPrefix(b, "mysqld-"), b == "mariadbd":
		return "mysql"
	case b == "postgres", b == "postmaster":
		return "postgres"
	case b == "mongod", b == "mongos":
		return "mongodb"
	case b == "valkey-server", b == "valkey-sentinel", b == "redis-server":
		return "valkey"
	}
	return ""
}

// coreValkeyRepo is the percona-release repository of a Valkey series: 9.1 → valkey-91.
func coreValkeyRepo(major string) string {
	parts := strings.SplitN(strings.TrimSpace(major), ".", 3)
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "valkey-91" // the series valkey.go installs
	}
	return "valkey-" + parts[0] + parts[1]
}

// coreMajorOf takes "8.4.13-13" or "8.4" to the series "8.4"; "17.5" to "17" for PostgreSQL.
func coreMajorOf(product, v string) string {
	v = strings.TrimSpace(v)
	if i := strings.IndexAny(v, "-"); i > 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if product == "ppg" {
		return parts[0]
	}
	if len(parts) >= 2 {
		return parts[0] + "." + parts[1]
	}
	return v
}

// coreDebugPlanFor is the plan for one product, series and OS family.
func coreDebugPlanFor(product, os, major string) (coreDebugPlan, error) {
	debian := isDebianOS(os)
	p := coreDebugPlan{Product: product, Major: major, Mode: "debuginfo"}
	switch product {
	case "ps":
		m := psMajorOf(major)
		p.Engine, p.Label, p.Major = "mysql", gdbProductLabel("ps"), m
		p.Repo = psRepoName(m)
		p.Server = psServerPackages(os, m)
		p.ServerOpt = psServerPackagesOptional(os, m)
		p.Binary = gdbServerBinary
		p.MinMemGB = coreMySQLMinMemGB
		switch {
		case debian && m == "5.7":
			p.Debug = []string{"percona-server-5.7-dbg"}
		case debian:
			p.Debug = []string{"percona-server-dbg"}
		case m == "5.7":
			p.Debug = []string{"Percona-Server-server-57-debuginfo", "Percona-Server-57-debuginfo"}
			p.DebugOpt = []string{"Percona-Server-57-debugsource"}
		default:
			// Both, always: the second holds the DWZ common file the first refers into.
			p.Debug = []string{"percona-server-server-debuginfo", "percona-server-debuginfo"}
			p.DebugOpt = []string{"percona-server-debugsource"}
		}
	case "pxc":
		m := psMajorOf(major)
		p.Engine, p.Label, p.Major = "mysql", gdbProductLabel("pxc"), m
		p.Repo = pxcRepoName(m)
		p.Server = []string{"percona-xtradb-cluster-server"}
		p.Binary = gdbServerBinary
		p.MinMemGB = coreMySQLMinMemGB
		if debian {
			p.Debug = []string{"percona-xtradb-cluster-dbg"}
		} else {
			// -server-debuginfo also carries libgalera_smm.so's debug file (lab 17.4).
			p.Debug = []string{"percona-xtradb-cluster-server-debuginfo", "percona-xtradb-cluster-debuginfo"}
			p.DebugOpt = []string{"percona-xtradb-cluster-debugsource"}
		}
		p.Notes = append(p.Notes, "Galera's debug file (libgalera_smm.so) ships inside percona-xtradb-cluster-server-debuginfo")
	case "ppg":
		m := ppgMajorOf(coreMajorOf("ppg", major))
		p.Engine, p.Label, p.Major = "postgres", "Percona Distribution for PostgreSQL", m
		p.Repo = "ppg-" + m
		p.Binary = pgBinDir(os, m) + "/postgres"
		if debian {
			p.Server = []string{"percona-postgresql-" + m}
			p.Mode = "symbols"
			p.Notes = append(p.Notes, "no debug package is known for PostgreSQL on Debian/Ubuntu yet: symbols only")
		} else {
			p.Server = []string{"percona-postgresql" + m + "-server"}
			p.Debug = []string{"percona-postgresql" + m + "-server-debuginfo"}
			p.DebugOpt = []string{"percona-postgresql" + m + "-debugsource"}
		}
	case "psmdb":
		m := coreMajorOf("psmdb", major)
		p.Engine, p.Label, p.Major = "mongodb", "Percona Server for MongoDB", m
		p.Repo = psmdbRepo(m)
		p.Server = []string{"percona-server-mongodb-server"}
		p.Binary = "/usr/bin/mongod"
		// mongod keeps its symbol table: threads, named stacks and globals by address need no
		// debug package. Types come from the thin file only (lab 17.7).
		p.Mode = "symbols"
		if debian {
			p.Notes = append(p.Notes, "the thin debug file is built from the EL debug package only: symbols only on Debian/Ubuntu")
		} else {
			p.Debug = []string{"percona-server-mongodb-server-debuginfo"}
			p.Types = "mongodb-thin"
			p.Extract = true
		}
	case "valkey":
		m := coreMajorOf("valkey", major)
		p.Engine, p.Label, p.Major = "valkey", "Percona Valkey", m
		p.Repo = coreValkeyRepo(m)
		p.Binary = "/usr/bin/valkey-server"
		if debian {
			p.Server = []string{"percona-valkey-server"}
			p.Mode = "symbols"
			p.Notes = append(p.Notes, "the Valkey type donor is built from the EL source rpm only: symbols only on Debian/Ubuntu")
		} else {
			p.Server = []string{"percona-valkey"}
			// The packaged debug file has function names and the deps' types, not the server's:
			// the donor gives those (lab 17.3). dnf debuginfo-install valkey finds nothing.
			p.Debug = []string{"percona-valkey-debuginfo", "percona-valkey-debugsource"}
			p.Types = "valkey-donor"
		}
	default:
		return p, fmt.Errorf("no debug-package plan for product %q", product)
	}
	return p, nil
}

// coreRPMArch is the rpm architecture name for a DBCanvas arch ("arm64", "amd64") or `uname -m`.
func coreRPMArch(arch string) string {
	switch strings.TrimSpace(arch) {
	case "arm64", "aarch64":
		return "aarch64"
	case "", "amd64", "x86_64", "x86-64":
		return "x86_64"
	}
	return arch
}

// coreFallbackURL is where the exact rpm lives on repo.percona.com when the repository cannot be
// configured on the client (PXC lab: pxc-84-lts was not set up; fetched by URL). The layout is
// the upstream one, unchanged: <repo>/yum/release/<el>/RPMS/<arch>/<name>-<version-release>.<arch>.rpm.
// vr must be the server's exact version-release (8.4.13-13.1.el9); without it there is no URL.
func coreFallbackURL(repo, el, arch, pkg, vr string) string {
	if repo == "" || el == "" || pkg == "" || vr == "" {
		return ""
	}
	a := coreRPMArch(arch)
	return "https://" + repoUpstreamHost + "/" + repo + "/yum/release/" + el + "/RPMS/" + a + "/" +
		pkg + "-" + vr + "." + a + ".rpm"
}

// ---------------------------------------------------------------- the steps

// Step ids, in order. The page keys its list on these; titles are for people.
const (
	corePrepIdentify = "identify"
	corePrepNeeds    = "needs"
	corePrepInstall  = "install"
	corePrepTypes    = "types"
	corePrepCheck    = "check"
)

// corePrepStep is one line of the "Preparing" list.
type corePrepStep struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	State  string `json:"state"`            // pending | running | done | warn | failed | skipped
	Detail string `json:"detail,omitempty"` // one line, shown under the title
	N      int    `json:"n,omitempty"`      // install: packages done …
	M      int    `json:"m,omitempty"`      // … of this many
	TookMs int64  `json:"tookMs,omitempty"`
}

// corePkgState is one package after the install step.
type corePkgState struct {
	Name      string `json:"name"`
	Required  bool   `json:"required"`
	State     string `json:"state"`               // ok | failed | absent (optional and not in the repository)
	Installed string `json:"installed,omitempty"` // the NEVRA rpm -q reports
	From      string `json:"from,omitempty"`      // already | repo | repo-enabled | url | extracted
	Error     string `json:"error,omitempty"`
	stalled   bool   // stopped because nothing was downloaded for too long (coreprep_watch.go)
}

// coreClientInfo is what the identify step learns about the analysis client.
type coreClientInfo struct {
	Arch      string  `json:"arch"`               // uname -m
	EL        string  `json:"el,omitempty"`       // rpm --eval %{rhel}
	Debian    bool    `json:"debian,omitempty"`   // dpkg present, rpm not
	MemoryGB  float64 `json:"memoryGB"`           // the smaller of MemTotal and the cgroup limit
	GDB       string  `json:"gdb,omitempty"`      // gdb --version, first line
	Python    bool    `json:"python"`             // python3 present (MongoDB thin file)
	ServerVR  string  `json:"serverVR,omitempty"` // version-release of the installed server package
	ServerPkg string  `json:"serverPkg,omitempty"`
}

// corePrepInput says which core and build to prepare for. Product and Version come from the node
// the core was taken on when DBCanvas took it; empty Product is filled from the core.
type corePrepInput struct {
	Core    string `json:"core"` // the core's path on the analysis client
	Product string `json:"product,omitempty"`
	Major   string `json:"major,omitempty"`
	Version string `json:"version,omitempty"` // catalog minor, e.g. 8.4.13-13; "" = what the repo has (warned)
	OS      string `json:"os,omitempty"`
	// Beside is the directory with what was collected beside the core (coredump_filter, maps,
	// the error log …); "" = look next to the core.
	Beside string `json:"beside,omitempty"`
	// WithTypes builds MongoDB's thin debug file even though sessions are symbols-only by default
	// (it downloads 2.7 GB once per build). Valkey's donor is always built: without it no reader
	// that needs types runs at all.
	WithTypes bool `json:"withTypes,omitempty"`
	// Proxy is the proxy the client's downloads go through ("" = straight): set in the
	// environment of the install and types scripts, for curl (dnf and apt have it configured).
	Proxy string `json:"proxy,omitempty"`
	// Client is the step that built the hidden analysis client (corehelper.go), shown first.
	Client *corePrepStep `json:"-"`
}

// corePrepState is the whole preparation, re-sent on every change. Facts is the core check.
type corePrepState struct {
	Core     string          `json:"core"`
	Status   string          `json:"status"` // running | ready | limited | failed
	Steps    []corePrepStep  `json:"steps"`
	Plan     *coreDebugPlan  `json:"plan,omitempty"`
	Client   *coreClientInfo `json:"client,omitempty"`
	Packages []corePkgState  `json:"packages,omitempty"`
	// What a gdb on this core should be started with — coreGDBOpts says how.
	SymbolsOnly bool       `json:"symbolsOnly"`
	DebugDir    string     `json:"debugDir,omitempty"`  // debug-file-directory when not symbols-only
	TypeDonor   string     `json:"typeDonor,omitempty"` // Valkey: the donor binary (VALKEY_TYPES)
	ThinDebug   string     `json:"thinDebug,omitempty"` // MongoDB: the directory with the thin file
	Facts       *coreFacts `json:"facts,omitempty"`
	FactsPath   string     `json:"factsPath,omitempty"` // where core-facts.json was written on the client
	Warnings    []string   `json:"warnings,omitempty"`
	StartedAt   time.Time  `json:"startedAt"`
}

func newCorePrepState(core string) *corePrepState {
	return &corePrepState{
		Core: core, Status: "running", StartedAt: time.Now(),
		Steps: []corePrepStep{
			{ID: corePrepIdentify, Title: "Identify the build", State: "pending"},
			{ID: corePrepNeeds, Title: "Find what the core needs", State: "pending"},
			{ID: corePrepInstall, Title: "Install the same build and its debug packages", State: "pending"},
			{ID: corePrepTypes, Title: "Prepare the types", State: "pending"},
			{ID: corePrepCheck, Title: "Check the core", State: "pending"},
		},
	}
}

func (s *corePrepState) step(id string) *corePrepStep {
	for i := range s.Steps {
		if s.Steps[i].ID == id {
			return &s.Steps[i]
		}
	}
	return nil
}

// gdbOpts is how a reader gdb on this core should be started (see coreprep_gdb.go). MongoDB's
// preparation is symbols-only (its debug package is not installed), but once the reduced debug
// file exists for the build it is what the readers get: types on, the thin directory as the
// debug-file-directory (re-test N-3: it was built and never used).
func (s *corePrepState) gdbOpts() coreGDBOpts {
	o := coreGDBOpts{SymbolsOnly: s.SymbolsOnly, DebugDir: s.DebugDir, TypeDonor: s.TypeDonor, FactsPath: s.FactsPath}
	if s.ThinDebug != "" {
		o.SymbolsOnly, o.DebugDir = false, s.ThinDebug
	}
	return o
}

// sessionOpts is gdbOpts for the interactive Stack-tab session: MongoDB's reduced debug file
// costs 1.1 to 1.6 GB of gdb memory, which the session would hold beside the readers' gdb, so
// the session stays symbols-only there.
func (o coreGDBOpts) sessionOpts() coreGDBOpts {
	if strings.Contains(o.DebugDir, "/mongodb-thin/") {
		o.SymbolsOnly, o.DebugDir = true, ""
	}
	return o
}

// corePrepStates keeps the latest state per (container, core) so the page can poll it while the
// preparation runs; the API owner serves it.
var corePrepStates sync.Map // key container+"\x00"+core -> *corePrepState (copies under corePrepMu)
var corePrepMu sync.Mutex

// corePrepSnapshot returns the last published state for a core on a client, or nil. A state
// that is not in memory is looked for on disk (corePrepSave), so a core that was prepared before
// DBCanvas restarted is still "ready".
func corePrepSnapshot(container, core string) *corePrepState {
	v, ok := corePrepStates.Load(container + "\x00" + core)
	if !ok {
		st := corePrepLoad(container, core)
		if st == nil {
			return nil
		}
		v, _ = corePrepStates.LoadOrStore(container+"\x00"+core, st)
	}
	corePrepMu.Lock()
	defer corePrepMu.Unlock()
	cp := *v.(*corePrepState)
	cp.Steps = append([]corePrepStep(nil), cp.Steps...)
	cp.Packages = append([]corePkgState(nil), cp.Packages...)
	cp.Warnings = append([]string(nil), cp.Warnings...)
	return &cp
}

// corePrepStatePath is where a finished preparation is kept on the DBCanvas host: next to the
// readers' host cache (coreReaderCacheDir), one file per analysis client container and core. A
// client deployed again is a new container, so its cores start over, as their packages do.
func corePrepStatePath(container, core string) string {
	return filepath.Join(coreReaderCacheDir(), "_prep",
		coreUnsafePath.ReplaceAllString(container, "_")+"@"+coreUnsafePath.ReplaceAllString(strings.TrimPrefix(core, "/"), "_")+".json")
}

// corePrepSave keeps a finished preparation (ready, limited or failed) on disk. A running one is
// not kept: after a restart it was interrupted, and the core shows Analyse again.
func corePrepSave(container string, st *corePrepState) {
	if st == nil || st.Status == "running" || container == "" {
		return
	}
	corePrepMu.Lock()
	b, err := json.Marshal(st)
	corePrepMu.Unlock()
	if err != nil {
		return
	}
	p := corePrepStatePath(container, st.Core)
	if os.MkdirAll(filepath.Dir(p), 0o700) != nil {
		return
	}
	tmp := p + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, p)
	}
}

// corePrepLoad reads a kept preparation, or nil.
func corePrepLoad(container, core string) *corePrepState {
	if container == "" || core == "" {
		return nil
	}
	b, err := os.ReadFile(corePrepStatePath(container, core))
	if err != nil {
		return nil
	}
	var st corePrepState
	if json.Unmarshal(b, &st) != nil || st.Core != core || st.Status == "running" || st.Status == "" {
		return nil
	}
	return &st
}

// ---------------------------------------------------------------- running it

// corePrepare runs the steps on an analysis client. report is called after every change with the
// whole state (it may be nil). The returned state's Status is "ready" when everything the plan
// needs is there, "limited" when the core can be read without some of it (symbols only, no types)
// and "failed" only when not even the core check could be done.
func (a *App) corePrepare(ctx context.Context, cid string, in corePrepInput, report func(*corePrepState)) *corePrepState {
	st := newCorePrepState(in.Core)
	if in.Client != nil {
		st.Steps = append([]corePrepStep{*in.Client}, st.Steps...)
	}
	key := cid + "\x00" + in.Core
	publish := func() {
		corePrepMu.Lock()
		corePrepStates.Store(key, st)
		corePrepMu.Unlock()
		if report != nil {
			report(corePrepSnapshot(cid, in.Core))
		}
	}
	begin := func(id, detail string) time.Time {
		corePrepMu.Lock()
		if s := st.step(id); s != nil {
			s.State, s.Detail = "running", detail
		}
		corePrepMu.Unlock()
		publish()
		return time.Now()
	}
	end := func(id, state, detail string, t0 time.Time) {
		corePrepMu.Lock()
		if s := st.step(id); s != nil {
			s.State, s.Detail, s.TookMs = state, detail, time.Since(t0).Milliseconds()
		}
		corePrepMu.Unlock()
		publish()
	}
	warn := func(w string) {
		corePrepMu.Lock()
		st.Warnings = append(st.Warnings, w)
		corePrepMu.Unlock()
	}

	// 1. identify: the client, and the engine from the core's own notes when not given.
	t0 := begin(corePrepIdentify, "")
	cl, err := a.coreClientProbe(ctx, cid)
	if err != nil {
		end(corePrepIdentify, "failed", err.Error(), t0)
		st.set(func() { st.Status = "failed" })
		publish()
		return st
	}
	st.set(func() { st.Client = &cl })
	facts, ferr := a.coreFactsRemote(ctx, cid, in.Core, in.Beside)
	if ferr != nil {
		warn("the core's notes could not be read: " + ferr.Error())
	}
	product := in.Product
	if product == "" && facts != nil {
		product = coreProductOfEngine(coreEngineOfExe(facts.Exe), facts.Hints.Galera)
	}
	if product == "" {
		end(corePrepIdentify, "failed", "the core does not name a server DBCanvas has packages for", t0)
		// Still a core gdb can read without symbols: the check runs below.
		st.set(func() { st.SymbolsOnly = true })
	} else {
		major := in.Major
		if major == "" {
			major = coreMajorOf(product, in.Version)
		}
		plan, perr := coreDebugPlanFor(product, in.OS, major)
		if perr != nil {
			end(corePrepIdentify, "failed", perr.Error(), t0)
			st.set(func() { st.SymbolsOnly = true })
		} else {
			st.set(func() { st.Plan = &plan })
			ver := in.Version
			if ver == "" {
				ver = "version not given: the newest build in " + plan.Repo
				warn("no version was given for this core: the newest " + plan.Label + " " + plan.Major +
					" build is installed, and its symbols apply only if that is the build that crashed")
			}
			d := fmt.Sprintf("%s, %s, %s", plan.Label, ver, cl.Arch)
			if facts != nil && facts.Exe != "" {
				d = path.Base(facts.Exe) + " of " + d
			}
			end(corePrepIdentify, "done", d, t0)
		}
	}

	// 2. needs: what the core maps (from NT_FILE), which of those objects this client has.
	t0 = begin(corePrepNeeds, "")
	if facts == nil {
		end(corePrepNeeds, "warn", "the core's notes could not be read", t0)
	} else {
		n := facts.Objects
		d := fmt.Sprintf("%d shared objects mapped, %d threads", n, facts.Threads)
		if facts.Hints.Galera {
			d += "; libgalera_smm.so is mapped (Galera)"
		}
		end(corePrepNeeds, "done", d, t0)
	}

	// 3. install: server, then each debug package with "n of m".
	if st.Plan == nil {
		corePrepMu.Lock()
		st.step(corePrepInstall).State = "skipped"
		st.step(corePrepTypes).State = "skipped"
		corePrepMu.Unlock()
	} else {
		a.corePrepInstall(ctx, cid, st, in, begin, end, warn, publish)
		a.corePrepTypes(ctx, cid, st, in, begin, end, warn)
	}

	// 4. check: the core itself, and the client's memory.
	t0 = begin(corePrepCheck, "")
	if facts == nil {
		end(corePrepCheck, "failed", "the core could not be read: "+errText(ferr), t0)
	} else {
		st.set(func() { st.Facts = facts })
		if p, err := a.coreFactsStore(ctx, cid, in.Core, facts); err == nil {
			st.set(func() { st.FactsPath = p })
		} else {
			warn("core facts were not written on the client: " + err.Error())
		}
		state, d := "done", facts.Summary()
		if facts.Truncated || len(facts.Absent) > 0 {
			state = "warn"
		}
		end(corePrepCheck, state, d, t0)
	}
	if w := coreMemoryWarning(st.Plan, st.Client, st.SymbolsOnly); w != "" {
		warn(w)
	}

	switch {
	case st.Facts == nil:
		st.set(func() { st.Status = "failed" })
	case st.Plan == nil || (st.SymbolsOnly && st.ThinDebug == "") || st.stepState(corePrepInstall) != "done" ||
		(st.Plan.Types != "" && st.stepState(corePrepTypes) != "done"):
		st.set(func() { st.Status = "limited" })
	default:
		st.set(func() { st.Status = "ready" })
	}
	publish()
	corePrepSave(cid, st)
	return st
}

// set changes the state under the lock the snapshots are taken with.
func (s *corePrepState) set(f func()) {
	corePrepMu.Lock()
	f()
	corePrepMu.Unlock()
}

func (s *corePrepState) stepState(id string) string {
	if x := s.step(id); x != nil {
		return x.State
	}
	return ""
}

func errText(err error) string {
	if err == nil {
		return "unknown error"
	}
	return err.Error()
}

// coreMemoryWarning is the lab's 6 GB rule for MySQL with debug files. It does not switch the
// session to symbols-only by itself: a person may still want one reader with types and accept
// the wait; the page offers the symbols-only readers first.
func coreMemoryWarning(p *coreDebugPlan, c *coreClientInfo, symbolsOnly bool) string {
	if p == nil || c == nil || p.MinMemGB == 0 || symbolsOnly || c.MemoryGB <= 0 {
		return ""
	}
	if c.MemoryGB >= float64(p.MinMemGB) {
		return ""
	}
	return fmt.Sprintf("this analysis client has %.1f GB of memory; gdb with %s's debug files needs about %d GB "+
		"(each gdb used 2.5–5.8 GB in the lab, and one was killed for lack of memory at 2 GB). "+
		"Readers that need only symbols are safe; give the client more memory before running the others",
		c.MemoryGB, p.Label, p.MinMemGB)
}

// coreClientProbe reads the analysis client's architecture, OS family, memory and tools.
func (a *App) coreClientProbe(ctx context.Context, cid string) (coreClientInfo, error) {
	var c coreClientInfo
	res, err := a.engCtx(ctx).Exec(ctx, cid, []string{"sh", "-c", coreClientProbeScript}, nil)
	if err != nil {
		return c, fmt.Errorf("probe the analysis client: %w", err)
	}
	return parseCoreClientProbe(res.Stdout), nil
}

// parseCoreClientProbe reads coreClientProbeScript's key=value lines.
func parseCoreClientProbe(out string) coreClientInfo {
	var c coreClientInfo
	var memKB, cgBytes float64
	for _, ln := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(ln), "=")
		if !ok {
			continue
		}
		switch k {
		case "arch":
			c.Arch = v
		case "el":
			c.EL = v
		case "debian":
			c.Debian = v == "yes"
		case "memkb":
			memKB, _ = strconv.ParseFloat(v, 64)
		case "cgmax":
			if v != "max" {
				cgBytes, _ = strconv.ParseFloat(v, 64)
			}
		case "gdb":
			c.GDB = v
		case "python":
			c.Python = v == "yes"
		}
	}
	gb := memKB / (1 << 20)
	// cgroup v1 reports "no limit" as a huge number; anything above the host's memory is no limit.
	if cg := cgBytes / (1 << 30); cg > 0 && (gb == 0 || cg < gb) {
		gb = cg
	}
	c.MemoryGB = float64(int(gb*10+0.5)) / 10
	return c
}

const coreClientProbeScript = `echo "arch=$(uname -m)"
if command -v rpm >/dev/null 2>&1; then echo "el=$(rpm --eval '%{rhel}' 2>/dev/null)"; fi
command -v dpkg >/dev/null 2>&1 && ! command -v rpm >/dev/null 2>&1 && echo "debian=yes"
echo "memkb=$(awk '/^MemTotal:/ {print $2}' /proc/meminfo)"
if [ -r /sys/fs/cgroup/memory.max ]; then echo "cgmax=$(cat /sys/fs/cgroup/memory.max)";
elif [ -r /sys/fs/cgroup/memory/memory.limit_in_bytes ]; then echo "cgmax=$(cat /sys/fs/cgroup/memory/memory.limit_in_bytes)"; fi
command -v gdb >/dev/null 2>&1 && echo "gdb=$(gdb --version 2>/dev/null | head -1)"
command -v python3 >/dev/null 2>&1 && echo "python=yes"
exit 0
`
