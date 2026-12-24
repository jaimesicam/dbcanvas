package main

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// gdbcore.go — turning a Linux Client node into a core-dump analysis host.
//
// The situation this exists for: mysqld crashed on a production server, you have the core file,
// and you cannot analyse it there. Installing gdb and a few hundred megabytes of debug symbols on
// a production box is not something anyone will sign off, so the core and the origin host's
// shared libraries get copied somewhere else and read with
//
//	gdb -ex "set solib-search-path <libs>" -ex "set sysroot <libs>" \
//	    -ex "set pagination 0" -ex "thread apply all bt" /usr/sbin/mysqld <core>
//
// Three things have to be true for that command to produce anything but hex addresses, and all
// three are what this file arranges:
//
//  1. **The core and the libraries have to be reachable.** They are large — the sample core is
//     811 MB — so they are *mounted*, never copied: two read-only bind mounts onto the node,
//     /coredumps and /sysroot. See gdbBinds.
//
//  2. **The exact matching mysqld and its debug symbols have to be installed.** Not "a" mysqld:
//     the same build, from the same series, for the same OS. That is why the node asks for the
//     product, the major and the pinned minor at deploy time, and why the client's OS has to match
//     the crashed server's — an el8 build and an el9 build of one version have different build-ids
//     and the symbols simply will not apply. See gdbPackages.
//
//  3. **Somebody has to say when 1 or 2 is wrong**, because gdb will not. Point it at the wrong
//     libraries and it prints a backtrace; point it at the wrong build and it prints a backtrace.
//     Both are fiction. gdbCoreProbe answers that before a session is opened.
//
// The mounts are always read-only and always confined to GDB_MOUNT_ROOT: a bind mount is the one
// place in DBCanvas where a string a user typed reaches the Docker daemon as a host path.
//
// And once a core is open the command at the top of this comment is handed back filled in —
// gdbRecipe, below — with the node, the binary, the core and the search path this installation
// actually resolved, so the session can be continued in a terminal or pasted into a ticket.

const (
	// Where the two host directories appear inside the node. /sysroot is gdb's own name for
	// "the root of the target system's filesystem", which is exactly what the copied libraries
	// are a fragment of.
	gdbCoreMount    = "/coredumps"
	gdbSysrootMount = "/sysroot"
	// The host directory every mounted path must live under. A bind mount hands the daemon a
	// path with no sandbox of any kind, so this is the sandbox: without it, anyone who can add
	// a node to a stack can read any directory the daemon can see.
	gdbMountRootEnv = "GDB_MOUNT_ROOT"
	gdbMountRootDef = "/srv/coredumps"
	// Where GDB_MOUNT_ROOT is mounted inside the pre-flight probe container.
	gdbProbeMount = "/probe"
	// How long the pre-flight mount probe gets. It runs `ls` in a throwaway container; a second
	// would do, but an image that has to be pulled first would not.
	gdbProbeTimeout = 60 * time.Second
)

// gdbMountRoot is the host directory the two bind mounts are confined to.
func gdbMountRoot() string {
	return path.Clean(envOr(gdbMountRootEnv, gdbMountRootDef))
}

// gdbCleanHostPath validates one of the two host paths a node asks to mount.
//
// It cannot check that the path *exists*: DBCanvas talks to the daemon over a socket, and the
// daemon may not share this machine's filesystem (on macOS it runs in a VM), so a host path is a
// string this process cannot reliably stat. gdbProbeMounts answers existence later, from the
// daemon's side. What is checkable here is shape and confinement, and both are worth refusing
// early — a design that fails validation costs nothing, a deploy that fails costs minutes.
func gdbCleanHostPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", fmt.Errorf("no path")
	}
	if !strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("%q is not an absolute path", p)
	}
	// A bind spec is colon-separated, so a colon in the path would silently become a mode or a
	// second destination.
	if strings.ContainsAny(p, ":\x00\n") {
		return "", fmt.Errorf("%q contains a character a bind mount cannot carry", p)
	}
	clean := path.Clean(p)
	root := gdbMountRoot()
	if clean != root && !strings.HasPrefix(clean, root+"/") {
		return "", fmt.Errorf("%s is outside %s=%s", clean, gdbMountRootEnv, root)
	}
	return clean, nil
}

// gdbBinds are the two read-only bind mounts a core-dump client gets. Read-only is not politeness:
// gdb writes nothing, and a core file that a session could truncate is a core file you only get to
// read once.
func gdbBinds(coreDir, libDir string) []string {
	return []string{
		coreDir + ":" + gdbCoreMount + ":ro",
		libDir + ":" + gdbSysrootMount + ":ro",
	}
}

// ---------------------------------------------------------------- packages

// gdbProducts are the products whose debug symbols can be installed, in the order the designer
// offers them. Keyed by the same strings the version catalogs use, and by coreDebugPlanFor.
var gdbProducts = []string{"ps", "pxc", "ppg", "psmdb", "valkey"}

// gdbProductLabel names a product the way its own project does.
func gdbProductLabel(p string) string {
	switch p {
	case "ps":
		return "Percona Server for MySQL"
	case "pxc":
		return "Percona XtraDB Cluster"
	case "ppg":
		return "Percona Distribution for PostgreSQL"
	case "psmdb":
		return "Percona Server for MongoDB"
	case "valkey":
		return "Percona Valkey"
	}
	return p
}

// gdbMySQLFamily is true for the products the original MySQL route (gdbPackages,
// gdbInstallRHEL/Debian) installs; the others are installed from their coreDebugPlan.
func gdbMySQLFamily(product string) bool { return product == "" || product == "ps" || product == "pxc" }

// gdbCatalogFor is the version catalogue a product's builds are offered from, per OS image.
func gdbCatalogFor(product string) []PXCImage {
	switch product {
	case "pxc":
		return loadPXCCatalog()
	case "ppg":
		return loadPPGCatalog()
	case "psmdb":
		return loadPSMDBCatalog()
	case "valkey":
		return loadValkeyCatalog()
	}
	return loadPSCatalog()
}

// gdbServerBinaryFor is where a product's package puts the daemon gdb reads, on one OS family.
func gdbServerBinaryFor(product, os, major string) string {
	if p, err := coreDebugPlanFor(product, os, major); err == nil && p.Binary != "" {
		return p.Binary
	}
	return gdbServerBinary
}

// gdbBinaryNameOf is the daemon's file name: what is looked for in the library directory.
func gdbBinaryNameOf(product string) string {
	switch product {
	case "ppg":
		return "postgres"
	case "psmdb":
		return "mongod"
	case "valkey":
		return "valkey-server"
	}
	return "mysqld"
}

// gdbVersionInCatalog says whether a pinned version is one the catalogue lists. A collected core
// carries the exact version-release its node had installed (8.4.13-13.1, 17.5-1), which is a
// catalogue minor (8.4.13-13, 17.5) with more after a "." or "-": that is the same build.
func gdbVersionInCatalog(minors []string, v string) bool {
	for _, m := range minors {
		if v == m || strings.HasPrefix(v, m+".") || strings.HasPrefix(v, m+"-") {
			return true
		}
	}
	return false
}

// gdbVersionNewerThanCatalog says whether a pinned version-release of the major is newer than
// every build the catalogue lists: a collected core's exact version (17.12.1-10.3) from a node that
// installed "newest at deploy" after the catalogue was written. The repository has it, so it is
// kept and installed by that exact version, not refused or swapped for "latest".
func gdbVersionNewerThanCatalog(major string, minors []string, v string) bool {
	v = strings.TrimSpace(v)
	if v == "" || len(minors) == 0 || !(strings.HasPrefix(v, major+".") || strings.HasPrefix(v, major+"-") || v == major) {
		return false
	}
	for _, m := range minors {
		if rpmVerCmp(v, m) <= 0 {
			return false
		}
	}
	return true
}

// gdbPackages is the package list to install for one product, on one OS family, for one series.
//
// The RHEL list has four entries and the third looks redundant. It is not, and getting this wrong
// produces the exact failure this whole feature exists to avoid — a backtrace that resolves to
// nothing, with no error anywhere:
//
//   - percona-server-server-debuginfo carries mysqld's symbols…
//   - …but they are DWZ-compressed, and the common file they refer into ships *separately*, in
//     percona-server-debuginfo. That package is three files and no symbols of its own. Install
//     only the first and gdb has half a symbol table; install only the second (which is what a
//     `dnf install percona-server-debuginfo` gets you, and what was on the sample node) and gdb
//     has none, while `rpm -q` cheerfully reports that debuginfo is installed.
//
// Debian is simpler: one -dbg package. It has its own trap next door — percona-xtradb-cluster-
// server-debug also exists and is a *debug build of the server*, not symbols for the release
// build, so it must never be substituted here.
//
// The *-debugsource package is the fourth, and it is what turns a stack into an explanation. Debug
// symbols give a frame a file and a line number; without the source, `fts0que.cc:2815` is a
// coordinate for a file you do not have. debugsource ships the code those coordinates point into,
// and — the part that makes it free — it installs to exactly the path the DWARF records, e.g.
// /usr/src/debug/percona-server-8.0.30-22.1.el9.x86_64/percona-server-8.0.30-22/sql/item_sum.cc.
// So gdb, and the analyzer's source pane, find it with no configuration at all.
//
// Debian has no equivalent: its -dbg package carries symbols only, and percona-server-source is an
// upstream tarball laid out differently. A Debian client still resolves frames to file and line;
// it just cannot show the line.
//
// Percona Server 5.7 renames every one of these. On EL the packages keep the suffixed spelling the
// series shipped with — Percona-Server-server-57, and debug symbols in Percona-Server-server-57-
// debuginfo / Percona-Server-57-debuginfo / Percona-Server-57-debugsource — so asking for
// percona-server-server there installs nothing at all; on Debian the server is
// percona-server-server-5.7 and the symbols are percona-server-5.7-dbg. Both sets were read off
// repo.percona.com's ps-57 metadata, where the EL -server-debuginfo carries the same exact-version
// Requires on the DWZ common package that the 8.0 one does.
//
// The server package itself is installed for one reason: /usr/sbin/mysqld, the executable gdb
// needs alongside the core. It is never started. Its siblings (client/shared/ICU) come with it,
// and they are listed explicitly because percona-server-server's Requires on them carry no
// version — pinning only the server leaves the rest to resolve to whatever is newest in the repo.
// That is the drift psServerPackages exists to prevent, and reusing it here is what keeps every
// Percona Server package on a core-dump node at the one version the core came from. (PXC needs no
// such list: percona-xtradb-cluster-server has exact-version Requires on its own sub-packages, so
// pinning it cascades — verified in the pxc-80 repository metadata.)
func gdbPackages(product, os, major string) []string {
	debian := isDebianOS(os)
	switch product {
	case "pxc":
		if debian {
			return []string{"percona-xtradb-cluster-server", "percona-xtradb-cluster-dbg"}
		}
		return []string{
			"percona-xtradb-cluster-server",
			"percona-xtradb-cluster-server-debuginfo",
			"percona-xtradb-cluster-debuginfo",
			"percona-xtradb-cluster-debugsource",
		}
	default: // ps
		m := psMajorOf(major)
		pkgs := psServerPackages(os, m)
		switch {
		case debian && m == "5.7":
			return append(pkgs, "percona-server-5.7-dbg")
		case debian:
			return append(pkgs, "percona-server-dbg")
		case m == "5.7":
			return append(pkgs,
				"Percona-Server-server-57-debuginfo",
				"Percona-Server-57-debuginfo",
				"Percona-Server-57-debugsource")
		}
		return append(pkgs,
			"percona-server-server-debuginfo",
			"percona-server-debuginfo",
			"percona-server-debugsource")
	}
}

// gdbReleaseProduct is the percona-release product name that enables the right repository, reusing
// the mappings the database node types already keep for the same series.
func gdbReleaseProduct(product, major string) string {
	if product == "pxc" {
		return pxcProduct(major)
	}
	return psClientProduct(major)
}

// gdbReleaseRepo is the repository for the series percona-release has no working setup alias for
// (see perconaRepoSetup) — the same escape hatch the Percona Server node uses.
func gdbReleaseRepo(product, major string) string {
	if product == "pxc" {
		return pxcRepoName(major)
	}
	return psRepoName(major)
}

// gdbToolPackages are the analysis tools themselves. elfutils is not optional decoration: eu-unstrip
// reading a core's build-id notes is the only way to answer "are these the right libraries?"
// without guessing, and that question is half of what goes wrong here.
// gdbToolPackages: gdb, eu-unstrip (elfutils), readelf (binutils) and file(1), which the cores
// listing checks a core with (MySQL re-test 4: "file(1) is not installed" on every core).
func gdbToolPackages() []string {
	return []string{"gdb", "elfutils", "binutils", "file"}
}

// gdbInstallRHEL / gdbInstallDebian install the tools and the pinned symbol packages.
//
// The server package is installed with its service left alone — dnf does not start anything, and
// nothing here enables it. On a node whose whole purpose is reading a core file, a running mysqld
// would only compete for memory.
//
// Both end by asking the package database whether every required debug package ($DEBUG) is
// there. On the MySQL lab node an install printed done while dnf had said "No match for
// argument" and installed nothing; a missing package now fails the step with its name.
const gdbInstallRHEL = pinInstallRHEL + `set -e
dnf -y -q module disable mysql >/dev/null 2>&1 || true
dnf -y -q install $TOOLS
` + psRepoRHEL + `pin_install $PKGS $(pin_present $OPT)
missing=""; for p in $DEBUG; do rpm -q "$p" >/dev/null 2>&1 || missing="$missing $p"; done
[ -z "$missing" ] || { echo "debug packages not installed:$missing" >&2; exit 78; }
`

const gdbInstallDebian = pinInstallDebian + `set -e
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq >/dev/null
apt-get install -y -qq $TOOLS
` + psRepoDebian + `apt-get update -qq >/dev/null
pin_install $PKGS $(pin_present $OPT)
missing=""; for p in $DEBUG; do dpkg -s "$p" >/dev/null 2>&1 || missing="$missing $p"; done
[ -z "$missing" ] || { echo "debug packages not installed:$missing" >&2; exit 78; }
`

// gdbInstallEnv is the environment the install script reads: which repository to enable, which
// minor to pin to, and the package lists. $OPT is the Percona Server siblings that exist only in
// some builds of a repository — pinned where they exist, skipped where they do not, which is what
// keeps every Percona Server package on the node at the version the core came from
// (psServerPackagesOptional). PXC needs none: its server package pins its own siblings exactly.
func gdbInstallEnv(product, os, major, version string) []string {
	opt := []string{}
	if product != "pxc" {
		opt = psServerPackagesOptional(os, psMajorOf(major))
	}
	return []string{
		"PRODUCT=" + gdbReleaseProduct(product, major),
		"REPO=" + gdbReleaseRepo(product, major),
		"VER=" + version,
		"PKGS=" + strings.Join(gdbPackages(product, os, major), " "),
		"OPT=" + strings.Join(opt, " "),
		"TOOLS=" + strings.Join(gdbToolPackages(), " "),
		"DEBUG=" + strings.Join(gdbRequiredDebug(product, os, major), " "),
	}
}

// gdbRequiredDebug are the debug packages without which the Linux Client has no types — the
// same list the analysis client's preparation verifies (coreDebugPlanFor), so the two cannot
// drift. debugsource is not among them: without it frames still have files and lines.
func gdbRequiredDebug(product, os, major string) []string {
	p, err := coreDebugPlanFor(product, os, major)
	if err != nil {
		return nil
	}
	return p.Debug
}

// gdbServerBinary is where the installed package puts the daemon. It is the *fallback*: the
// binary gdb should read is the one that crashed, and that one usually arrives in the mounted
// library directory alongside the `ldd` output it was copied with. See gdbBinaryProbeScript.
const gdbServerBinary = "/usr/sbin/mysqld"

// ---------------------------------------------------------------- on-node probes

// gdbNodeConfig is the core-dump half of a Linux Client's recorded config: what was mounted, what
// was installed, and what the deploy found once it had. The page reads it instead of re-deriving
// any of it.
type gdbNodeConfig struct {
	Enabled    bool   `json:"gdbEnabled"`
	CoreDir    string `json:"gdbCoreDir"` // the host path, for display
	LibDir     string `json:"gdbLibDir"`  // the host path, for display
	Product    string `json:"gdbProduct"`
	Major      string `json:"gdbMajor"`
	Version    string `json:"gdbVersion"`
	Binary     string `json:"gdbBinary"`     // resolved on the node — the mounted copy when there is one
	BinaryFrom string `json:"gdbBinaryFrom"` // "mounted" | "installed"
	BuildID    string `json:"gdbBuildId"`    // of that binary
	// InstalledID is the build-id of the package's own mysqld, kept only to compare against the
	// mounted copy: they differ exactly when the version or the OS picked for this node is not
	// the one the crashed server ran, which is the one failure that produces a wrong stack
	// rather than no stack.
	InstalledID string `json:"gdbInstalledId,omitempty"`
	HasSyms     bool   `json:"gdbHasSymbols"`
	Status      string `json:"gdbStatus"` // "ready", or why not
	CoreCount   int    `json:"gdbCoreCount"`
}

// gdbProbeMounts checks that both host directories exist *on the Docker host* before the node is
// created, and reports what is in them.
//
// This is not defensive programming, it is the difference between an error and a mystery. Docker
// resolves a bind source on the daemon's side and **creates a missing one as an empty directory**
// rather than failing, so a typo in the core path otherwise produces a node that comes up
// perfectly and an analyzer page reporting an empty directory — with nothing in any log to say the
// path was wrong.
//
// What it does *not* do is bind the two paths themselves, which was the obvious implementation and
// is quietly wrong: the probe's own mount is what makes the daemon create the missing directory.
// The check would still fail correctly, and every failed check would leave a root-owned empty
// directory on the host — one per typo. So the probe binds GDB_MOUNT_ROOT, which the administrator
// created deliberately and every allowed path lives under, and looks *inside* it. One bind, no
// side effects, and a root that does not exist is a single clear failure rather than an accident.
//
// binName is the daemon looked for in the library directory (mysqld, postgres, mongod,
// valkey-server).
func (a *App) gdbProbeMounts(ctx context.Context, image, coreDir, libDir, binName string) (cores, libs, binaries int, err error) {
	root := gdbMountRoot()
	rel := func(p string) (string, bool) {
		if p == root {
			return ".", true
		}
		if !strings.HasPrefix(p, root+"/") {
			return "", false
		}
		return strings.TrimPrefix(p, root+"/"), true
	}
	coreRel, ok1 := rel(coreDir)
	libRel, ok2 := rel(libDir)
	if !ok1 || !ok2 {
		return 0, 0, 0, fmt.Errorf("a path is outside %s=%s", gdbMountRootEnv, root)
	}

	ctx, cancel := context.WithTimeout(ctx, gdbProbeTimeout)
	defer cancel()
	eng := a.engCtx(ctx)
	// The node images declare CMD (not ENTRYPOINT), so overriding the command with a sleep gives
	// a plain container rather than a second systemd — this probe wants a shell, not an init.
	cid, err := eng.ContainerCreate(ctx, ContainerSpec{
		Name:      helperName("gdbprobe", time.Now().UnixNano()),
		Image:     image,
		Cmd:       []string{"sleep", "60"},
		NoRestart: true,
		Binds:     []string{root + ":" + gdbProbeMount + ":ro"},
	})
	if err != nil {
		return 0, 0, 0, fmt.Errorf("create the mount probe: %w", err)
	}
	defer eng.ContainerRemove(context.WithoutCancel(ctx), cid)
	if err := eng.ContainerStart(ctx, cid); err != nil {
		return 0, 0, 0, fmt.Errorf("start the mount probe: %w", err)
	}
	res, err := eng.Exec(ctx, cid, []string{"sh", "-c",
		`C="` + gdbProbeMount + `/$CORE"; L="` + gdbProbeMount + `/$LIBS"
[ -d "$C" ] || { echo "missing=core"; exit 0; }
[ -d "$L" ] || { echo "missing=libs"; exit 0; }
printf 'cores=%s
libs=%s
bin=%s
'   "$(find "$C" -maxdepth 1 -type f 2>/dev/null | wc -l)"   "$(find "$L" -name '*.so*' 2>/dev/null | wc -l)"   "$(find "$L" -maxdepth 5 -name "$BINNAME" -type f 2>/dev/null | wc -l)"`},
		[]string{"CORE=" + coreRel, "LIBS=" + libRel, "BINNAME=" + binName})
	if err != nil {
		return 0, 0, 0, fmt.Errorf("run the mount probe: %w", err)
	}
	for _, ln := range strings.Split(res.Stdout, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(ln), "=")
		if !ok {
			continue
		}
		n, _ := strconv.Atoi(strings.TrimSpace(v))
		switch k {
		case "missing":
			which := map[string]string{"core": coreDir, "libs": libDir}[v]
			return 0, 0, 0, fmt.Errorf("%s does not exist on the Docker host", which)
		case "cores":
			cores = n
		case "libs":
			libs = n
		case "bin":
			binaries = n
		}
	}
	return cores, libs, binaries, nil
}

// gdbResolveBinary picks the executable gdb will read and reports what is known about it. env is
// gdbBinaryEnv: the daemon's file name (mysqld, postgres, mongod, valkey-server) and where its
// package installs it.
func (a *App) gdbResolveBinary(ctx context.Context, id string, env []string) gdbBinaryInfo {
	var info gdbBinaryInfo
	res, err := a.engCtx(ctx).Exec(ctx, id, []string{"sh", "-c", gdbBinaryProbeScript}, env)
	if err != nil || res.Code != 0 {
		return info
	}
	for _, ln := range strings.Split(res.Stdout, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(ln), "=")
		if !ok {
			continue
		}
		switch k {
		case "binary":
			info.Path = v
		case "source":
			info.From = v
		case "buildid":
			info.BuildID = v
		case "debuglink":
			info.DebugLink = v
		case "sameas":
			info.SameAsInstalled = v
		case "syms":
			info.HasSyms = v == "yes"
		}
	}
	return info
}

// gdbBinaryInfo is what the node knows about the executable gdb will read.
type gdbBinaryInfo struct {
	Path      string
	From      string // "mounted" | "installed"
	BuildID   string // usually empty: Percona's mysqld carries no build-id note
	DebugLink string // what .gnu_debuglink names, which is how its symbols are actually found
	HasSyms   bool
	// SameAsInstalled compares the mounted copy with the package's own binary: "yes", "no", or
	// "" when there is nothing to compare against. With no build-id this is the only way to
	// answer "are these symbols for this build?".
	SameAsInstalled string
}

// gdbBinaryProbeScript picks the executable gdb will read, and reports how its debug symbols can
// be found — which for a Percona MySQL package is not the way anyone expects.
//
// **The mounted copy wins.** The recipe this feature automates copies `mysqld` off the crashed host
// together with everything `ldd $(which mysqld)` named, into one directory — so the binary sitting
// next to the libraries *is the one that produced the core*, byte for byte, and no version guess
// can be wrong about it. The installed package is the fallback for a directory that holds only
// libraries.
//
// **There is no build-id.** Every description of how gdb finds separate debug symbols starts with
// the build-id note, and Percona's mysqld does not have one: `readelf -n` shows only
// `.gnu.build.attributes`, and the `.build-id` tree the debuginfo package ships is for its other
// files. What it does have is a `.gnu_debuglink` naming `mysqld-8.0.16-7.1.el8.x86_64.debug` — and
// gdb resolves a debuglink **relative to the directory the binary is in**: `<dir>/<link>`,
// `<dir>/.debug/<link>`, then `/usr/lib/debug/<dir>/<link>`.
//
// That is what makes preferring the mounted copy a trap rather than a free win. The package puts
// its debug file under /usr/lib/debug/usr/sbin/, which is where gdb looks for /usr/sbin/mysqld and
// nowhere near where it looks for /sysroot/mysqld. gdbLinkDebugScript bridges the two; this probe
// checks all three rules, so "symbols" means gdb will actually find them rather than that a
// package is installed.
//
// With no build-id there is also nothing to compare builds *by*, so the two binaries are compared
// directly instead: `cmp` over 80 MB out of the page cache is cheaper than being wrong about which
// build produced the core.
//
// NAME and PKGBIN (gdbBinaryEnv) say which daemon: mysqld at /usr/sbin/mysqld when unset, or
// postgres, mongod, valkey-server at the path their package uses. A collected library directory
// holds the binary at its own path (usr/pgsql-17/bin/postgres), which is $PKGBIN under the mount.
const gdbBinaryProbeScript = `set -e
NAME=${NAME:-mysqld}
PKGBIN=${PKGBIN:-` + gdbServerBinary + `}
M=` + gdbSysrootMount + `
BIN=""
SRC=""
for c in "$M/$NAME" "$M$PKGBIN" "$M/usr/sbin/$NAME" "$M/sbin/$NAME" "$M/usr/bin/$NAME"; do
  [ -f "$c" ] && { BIN="$c"; SRC=mounted; break; }
done
if [ -z "$BIN" ]; then
  for c in "$PKGBIN" "/usr/sbin/$NAME-debug" "/usr/sbin/$NAME" "/usr/bin/$NAME"; do
    [ -x "$c" ] && { BIN="$c"; SRC=installed; break; }
  done
fi
echo "binary=$BIN"
echo "source=$SRC"
[ -n "$BIN" ] || exit 0

ID=$(readelf -n "$BIN" 2>/dev/null | awk '/Build ID:/ { print $3; exit }')
echo "buildid=$ID"

# The debuglink is a NUL-terminated name in its own section; a string dump is the readable way to
# it, and readelf is there because binutils is installed with gdb.
LINK=$(readelf -p .gnu_debuglink "$BIN" 2>/dev/null | awk -F']' '/\.debug/ { gsub(/^ +/, "", $2); print $2; exit }')
echo "debuglink=$LINK"

DIR=$(dirname "$BIN")
SYMS=no
if [ -n "$ID" ]; then
  P="/usr/lib/debug/.build-id/$(echo "$ID" | cut -c1-2)/$(echo "$ID" | cut -c3-).debug"
  [ -e "$P" ] && SYMS=yes
fi
if [ "$SYMS" = no ] && [ -n "$LINK" ]; then
  for p in "$DIR/$LINK" "$DIR/.debug/$LINK" "/usr/lib/debug$DIR/$LINK"; do
    [ -e "$p" ] && { SYMS=yes; break; }
  done
fi
echo "syms=$SYMS"

# Is the mounted copy the same build as the packages installed here? With no build-id to compare,
# the bytes are the comparison.
if [ "$SRC" = mounted ] && [ -f "$PKGBIN" ]; then
  if cmp -s "$BIN" "$PKGBIN"; then echo "sameas=yes"; else echo "sameas=no"; fi
fi
`

// gdbBinaryEnv is the environment gdbBinaryProbeScript and gdbLinkDebugScript read for a product.
func gdbBinaryEnv(product, os, major string) []string {
	return []string{"NAME=" + gdbBinaryNameOf(product), "PKGBIN=" + gdbServerBinaryFor(product, os, major)}
}

// gdbLinkDebugScript makes the package's debug files reachable for a binary that is not where the
// package put it.
//
// gdb searches /usr/lib/debug/<the binary's own directory>/<debuglink>. The package installed its
// debug file under /usr/lib/debug/usr/sbin/; the binary being read is at /sysroot/mysqld. So the
// same files are linked into /usr/lib/debug/sysroot/ as well — symlinks, into a directory on the
// node's own filesystem, leaving the read-only mount untouched. It is two lines, and it is the
// difference between a backtrace with arguments and line numbers and one without.
//
// PKGBIN is where the package put the daemon (/usr/sbin/mysqld when unset), so its debug files
// are under /usr/lib/debug$(dirname PKGBIN). A binary with a build-id needs none of this: gdb
// finds /usr/lib/debug/.build-id/… wherever the binary is.
const gdbLinkDebugScript = `set -e
[ -n "$BIN" ] || exit 0
DIR=$(dirname "$BIN")
PDIR=$(dirname "${PKGBIN:-` + gdbServerBinary + `}")
case "$DIR" in /usr/sbin|/usr/bin|"$PDIR") exit 0 ;; esac
[ -d "/usr/lib/debug$PDIR" ] || exit 0
mkdir -p "/usr/lib/debug$DIR"
for f in "/usr/lib/debug$PDIR"/*.debug; do
  [ -e "$f" ] || continue
  ln -sf "$f" "/usr/lib/debug$DIR/$(basename "$f")"
done
`

// ---------------------------------------------------------------- listing cores

// gdbCore is one file in the mounted core directory, with everything that can be said about it
// before gdb is started.
type gdbCore struct {
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Modified string `json:"modified"`
	// From the core's own notes.
	Executable string `json:"executable"` // what the kernel recorded as the crashed program
	Signal     string `json:"signal"`     // e.g. "SIGSEGV (11)", when readable
	// WriterAt: the DBCanvas core writer's clock when it stopped the process (writer.json beside
	// the core), RFC 3339; "" for a core it did not write.
	WriterAt string `json:"writerAt,omitempty"`
	BuildID  string `json:"buildId"` // the executable's build-id as recorded in the core
	// The verdict. Missing is what makes a backtrace fiction, so it is a list, not a count.
	BuildIDMatch bool     `json:"buildIdMatch"`
	Missing      []string `json:"missing"`
	Resolved     int      `json:"resolved"`
	Note         string   `json:"note,omitempty"` // why the verdict could not be reached
}

// gdbListings holds one gate per node (container id).
var gdbListings sync.Map // id -> *gdbListGate

// gdbListTimeout bounds a listing, which no longer ends with the request that asked for it.
const gdbListTimeout = 60 * time.Second

// gdbListGate runs one listing at a time. Those who ask while one runs share the next one, so
// nobody gets an answer older than the question.
type gdbListGate struct {
	mu      sync.Mutex
	running bool
	next    *gdbListCall
}

type gdbListCall struct {
	run  func() (ExecResult, error)
	done chan struct{}
	res  ExecResult
	err  error
}

func (g *gdbListGate) do(ctx context.Context, list func(context.Context) (ExecResult, error)) (ExecResult, error) {
	g.mu.Lock()
	c := g.next
	if c == nil {
		c = &gdbListCall{done: make(chan struct{}), run: func() (ExecResult, error) {
			lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), gdbListTimeout)
			defer cancel()
			return list(lctx)
		}}
		g.next = c
	}
	if !g.running {
		g.running = true
		go g.loop()
	}
	g.mu.Unlock()
	select {
	case <-c.done:
		return c.res, c.err
	case <-ctx.Done():
		return ExecResult{}, ctx.Err()
	}
}

func (g *gdbListGate) loop() {
	for {
		g.mu.Lock()
		c := g.next
		g.next = nil
		if c == nil {
			g.running = false
			g.mu.Unlock()
			return
		}
		g.mu.Unlock()
		c.res, c.err = c.run()
		close(c.done)
	}
}

// gdbListCores reads the mounted directory and, for each core, asks eu-unstrip which of the objects
// the process had mapped can be found — the question that decides whether the libraries somebody
// copied off the crashed host are the right ones.
//
// One listing runs on a node at a time: eu-unstrip holds several hundred MB for a large core, an
// exec outlives the request that started it, and a few page loads at once would take the memory
// the analysis client's gdb needs.
func (a *App) gdbListCores(ctx context.Context, id, wantBuildID string) ([]gdbCore, error) {
	v, _ := gdbListings.LoadOrStore(id, &gdbListGate{})
	res, err := v.(*gdbListGate).do(ctx, func(ctx context.Context) (ExecResult, error) {
		return a.engCtx(ctx).Exec(ctx, id, []string{"sh", "-c", gdbListCoresScript}, nil)
	})
	if err != nil {
		return nil, fmt.Errorf("list the core files: %w", err)
	}
	if res.Code != 0 && strings.TrimSpace(res.Stdout) == "" {
		return nil, fmt.Errorf("list the core files: %s", lastLines(res.Stderr, 200))
	}
	out := []gdbCore{}
	var cur *gdbCore
	for _, ln := range strings.Split(res.Stdout, "\n") {
		k, v, ok := strings.Cut(ln, "\t")
		if !ok {
			continue
		}
		switch k {
		case "core":
			out = append(out, gdbCore{Name: v})
			cur = &out[len(out)-1]
		case "size":
			if cur != nil {
				cur.Size, _ = strconv.ParseInt(v, 10, 64)
			}
		case "mtime":
			if cur != nil {
				if sec, err := strconv.ParseInt(v, 10, 64); err == nil {
					cur.Modified = time.Unix(sec, 0).UTC().Format(time.RFC3339)
				}
			}
		case "writerat":
			if cur != nil {
				if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && f > 0 {
					cur.WriterAt = time.UnixMilli(int64(f * 1000)).UTC().Format(time.RFC3339)
				}
			}
		case "exe":
			if cur != nil {
				cur.Executable = v
			}
		case "buildid":
			if cur != nil {
				cur.BuildID = v
			}
		case "found":
			if cur != nil {
				cur.Resolved++
			}
		case "missing":
			if cur != nil && v != "" {
				cur.Missing = append(cur.Missing, v)
			}
		case "note":
			if cur != nil {
				cur.Note = v
			}
		}
	}
	for i := range out {
		sort.Strings(out[i].Missing)
		out[i].BuildIDMatch = wantBuildID != "" && out[i].BuildID != "" &&
			strings.EqualFold(out[i].BuildID, wantBuildID)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Modified > out[j].Modified })
	return out, nil
}

// gdbListCoresScript emits a tab-separated record per core file.
//
// eu-unstrip -n --core prints one line per mapped object: address range, build-id, the object
// file it found (or "-"), the separate debug file it found (or "-", "." when the object carries its
// own), and the module name — the path the core names. The object column is the verdict: the debug
// column only says whether debuginfo is installed, and counting that as "missing" listed libc and
// every library of a stripped package even when the right copy was collected.
//
// eu-unstrip looks only at the analysis node's own filesystem, so an object it does not find there
// is looked for in the collected sysroot too: at the path the core names, at its /usr-merged twin
// (the collector copies what ldd prints, /lib64/libc.so.6, while the kernel records the resolved
// /usr/lib64/libc.so.6), and by file name for a flat directory. `file` gives the executable and
// signal from the core's psinfo note without loading the (possibly gigabyte) core into gdb.
const gdbListCoresScript = `set -e
S=` + gdbSysrootMount + `
insysroot() {
  case "$1" in /usr/*) alt=${1#/usr} ;; *) alt=/usr$1 ;; esac
  [ -e "$S$1" ] || [ -e "$S$alt" ] || [ -e "$S/${1##*/}" ]
}
# The dynamic loader is named without its directory in an arm64 core.
loader() {
  for p in "$S/$1" "$S/lib/$1" "$S/lib64/$1" "$S"/usr/lib*/"$1" "$S"/usr/lib/*/"$1" "$S"/lib/*/"$1"; do
    [ -e "$p" ] && return 0
  done
  return 1
}
cd ` + gdbCoreMount + ` 2>/dev/null || exit 0
for f in *; do
  [ -f "$f" ] || continue
  printf 'core\t%s\n' "$f"
  # -L: on the hidden analysis client a core is a link into the mount root (corehelper.go)
  printf 'size\t%s\n' "$(stat -L -c %s "$f" 2>/dev/null)"
  printf 'mtime\t%s\n' "$(stat -L -c %Y "$f" 2>/dev/null)"
  # the core writer's own clock, beside a live core DBCanvas took (B14: the list showed the time
  # the core was collected until a reader had run)
  [ -f "$f.beside/writer.json" ] && printf 'writerat\t%s\n' "$(sed -n 's/.*"at": *\([0-9.]*\).*/\1/p' "$f.beside/writer.json" | tail -1)"
  # file(1) is not on every image: without it, the core is listed and gdb tells.
  desc=$(file -bL "$f" 2>/dev/null || true)
  case "$desc" in
    "") printf 'note\tfile(1) is not installed, so the core is not checked before gdb reads it\n' ;;
    *core\ file*)
      exe=$(printf '%s' "$desc" | sed -n "s/.*execfn: '\\([^']*\\)'.*/\\1/p")
      [ -z "$exe" ] && exe=$(printf '%s' "$desc" | sed -n "s/.*from '\\([^' ]*\\).*/\\1/p")
      printf 'exe\t%s\n' "$exe"
      sig=$(printf '%s' "$desc" | sed -n 's/.*\(SIG[A-Z]*\).*/\1/p')
      [ -n "$sig" ] && printf 'signal\t%s\n' "$sig"
      ;;
    *) printf 'note\tnot an ELF core file\n'; continue ;;
  esac
  if command -v eu-unstrip >/dev/null 2>&1; then
    eu-unstrip -n --core "$f" 2>/dev/null | while read -r _ bid obj _ name; do
      bid=${bid%%@*}
      # [dso], [vdso], [stack]: mappings with no file of their own.
      case "$name" in \[*|"") continue ;; esac
      case "$name" in
        *mysqld*|*/usr/sbin/*|*/postgres|*/postmaster|*/mongod|*/mongos|*/valkey-server|*/redis-server) printf 'buildid\t%s\n' "$bid" ;;
      esac
      if [ "$obj" != "-" ] || { case "$name" in /*) insysroot "$name" ;; ld-*) loader "$name" ;; *) false ;; esac; }; then
        printf 'found\t1\n'
      else
        printf 'missing\t%s\n' "$name"
      fi
    done
  else
    printf 'note\teu-unstrip is not installed, so library coverage is unknown\n'
  fi
done
`

// gdbSolibPath is the solib-search-path gdb is given: the mounted directory itself, plus every
// subdirectory of it that holds a shared object.
//
// Both layouts people arrive with are covered by that. Copying the output of `ldd` gives a flat
// directory of .so files, which only solib-search-path can use; copying /lib64 and /usr/lib64 off
// the host gives a tree, which is what sysroot is for. The hand-written recipe sets both to the
// same path and gets the flat case; walking one level down also gets the tree case, at the cost of
// one `find`.
// gdbFlatSysroot is where a flat library directory is laid out as a tree. gdb looks a library up
// as <sysroot>/<path the core names>, e.g. /sysroot/lib64/libc.so.6, and when the directory is
// flat — the ldd recipe copies every file into one folder — that lookup misses and gdb settles for
// the analysis node's own /lib64 copy: right only when the two hosts' libraries happen to be
// identical, and on any other host a build-id mismatch, an unreadable libc and a stack of ??.
const gdbFlatSysroot = "/var/tmp/dbcanvas-sysroot"

// gdbSysrootScript prints the sysroot gdb should use: the mount itself when it already holds a
// tree (lib64, usr …), else gdbFlatSysroot, rebuilt as links into the mount under every library
// directory a core may name.
const gdbSysrootScript = `set -e
M=` + gdbSysrootMount + `
if [ -d "$M/lib64" ] || [ -d "$M/usr" ] || [ -d "$M/lib" ]; then echo "$M"; exit 0; fi
R=` + gdbFlatSysroot + `
rm -rf "$R"
for d in lib64 lib usr/lib64 usr/lib lib/aarch64-linux-gnu lib/x86_64-linux-gnu usr/lib/aarch64-linux-gnu usr/lib/x86_64-linux-gnu usr/sbin sbin; do
  mkdir -p "$R/$d"
  for f in "$M"/*; do [ -f "$f" ] && ln -sf "$f" "$R/$d/"; done
done
echo "$R"`

// gdbSysroot is the sysroot for a session on node id (see gdbSysrootScript); the mount when it
// cannot tell.
func (a *App) gdbSysroot(ctx context.Context, id string) string {
	res, err := a.engCtx(ctx).Exec(ctx, id, []string{"sh", "-c", gdbSysrootScript}, nil)
	if err != nil || res.Code != 0 {
		return gdbSysrootMount
	}
	if p := strings.TrimSpace(res.Stdout); p != "" {
		return p
	}
	return gdbSysrootMount
}

func (a *App) gdbSolibPath(ctx context.Context, id string) string {
	res, err := a.engCtx(ctx).Exec(ctx, id, []string{"sh", "-c",
		`find -H ` + gdbSysrootMount + ` -name '*.so*' -printf '%h\n' 2>/dev/null | sort -u | head -200`}, nil)
	dirs := []string{gdbSysrootMount}
	if err == nil {
		for _, ln := range strings.Split(res.Stdout, "\n") {
			if d := strings.TrimSpace(ln); d != "" && d != gdbSysrootMount {
				dirs = append(dirs, d)
			}
		}
	}
	return strings.Join(dirs, ":")
}

// ---------------------------------------------------------------- the recipe

// gdbRecipe is the command line that reproduces this session in a terminal.
//
// The page is a better way to read a core than gdb's own prompt, right up to the moment it is not:
// a command this tool does not offer, a colleague who wants the session on their own screen, a
// note in a ticket that has to say what was actually run. That last one is the reason this is
// generated rather than written down anywhere — the recipe in the header of this file is the shape
// of the answer, but the real one carries the paths and the search path THIS node ended up with,
// and a recipe you retype from memory is a recipe that quietly reads different libraries.
//
// It is deliberately the same command DBCanvas runs (gdbStartScript), minus the parts that exist
// only because a machine is on the other end:
//
//   - `--interpreter=mi3` and the `stty`, which are the machine interface itself, and
//   - `set confirm off`, which is right for a program driving gdb and wrong for a person, who
//     should be asked before something is thrown away.
//
// Everything that decides what the backtrace SAYS is kept, because a recipe that produces a
// different answer from the page is worse than none: sysroot, solib-search-path, the debug-file
// directory, the source directories, and `backtrace past-main/past-entry`, which is what keeps the
// bottom of a stack-exhaustion core from being cut off.
func gdbRecipe(container, binary, core, sysroot, solib string, srcDirs []string) string {
	if binary == "" || core == "" {
		return ""
	}
	var b strings.Builder
	if container != "" {
		// The mounts, the symbols and the source only exist inside the node, so the line has to
		// start there. -it because gdb's prompt is interactive.
		b.WriteString("docker exec -it " + gdbShellArg(container) + " ")
	}
	b.WriteString("gdb -nx \\\n")
	for _, ex := range gdbRecipeSettings(sysroot, solib, srcDirs) {
		b.WriteString("  -ex " + strconv.Quote(ex) + " \\\n")
	}
	b.WriteString("  " + gdbShellArg(binary) + " " + gdbShellArg(core) + "\n")
	return b.String()
}

// gdbRecipeSettings is the -ex list, in the order gdbStartScript uses it.
func gdbRecipeSettings(sysroot, solib string, srcDirs []string) []string {
	out := []string{
		"set auto-load off",
		"set startup-with-shell off",
		"set pagination off",
		"set print pretty on",
		"set backtrace past-main on",
		"set backtrace past-entry on",
		"set sysroot " + sysroot,
		"set solib-search-path " + solib,
		"set debug-file-directory /usr/lib/debug",
	}
	if len(srcDirs) > 0 {
		out = append(out, "directory "+strings.Join(srcDirs, " "))
	}
	// The one command everybody types next, and the reason most people opened gdb at all.
	return append(out, "thread apply all bt")
}

// gdbShellArg quotes a path for a shell only when it needs it. Every path here is a mount point or
// a file name from one, so in practice nothing is quoted — and a line full of quotes nobody needs
// is a line people edit before they paste, which defeats the point of handing them an exact one.
func gdbShellArg(s string) string {
	if s == "" {
		return "''"
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
			strings.ContainsRune("_@%+=:,./-", r)) {
			return shellQuote(s)
		}
	}
	return s
}

// ---------------------------------------------------------------- validation

// gdbNodeIssues checks a Linux Client that asked to be a core-dump analysis host.
//
// Every one of these is an error rather than a warning, with one exception, because each describes
// a node that would deploy successfully and then be useless: mounts pointing nowhere, or symbols
// that cannot be installed. A design that fails validation costs nothing; a deploy that produces a
// node you only discover is wrong when a backtrace is full of question marks costs the time it
// took to install several hundred megabytes of packages.
func (a *App) gdbNodeIssues(n designNode, st Stack) []issue {
	var out []issue
	name := "Linux Client " + n.Label

	for label, p := range map[string]string{"core-dump directory": n.GDBCoreDir, "library directory": n.GDBLibDir} {
		if _, err := gdbCleanHostPath(p); err != nil {
			out = append(out, issue{Level: "error", Message: fmt.Sprintf("%s: the %s %s", name, label, err)})
		}
	}
	if cores, libs := path.Clean(n.GDBCoreDir), path.Clean(n.GDBLibDir); cores != "" && cores == libs {
		out = append(out, issue{Level: "warning", Message: name + " mounts the same directory as both the core dumps and the libraries — that works, but the libraries are usually a separate copy of the crashed host's /lib64"})
	}

	product := strings.TrimSpace(n.GDBProduct)
	if product == "" {
		product = "ps"
	}
	if !sliceHas(gdbProducts, product) {
		out = append(out, issue{Level: "error", Message: name + " asks for debug symbols for an unknown product " + strconv.Quote(product)})
		return out
	}
	if strings.TrimSpace(n.GDBMajor) == "" {
		out = append(out, issue{Level: "error", Message: name + " needs the " + gdbProductLabel(product) + " major series the core came from — that is what selects the debug-symbol packages"})
		return out
	}

	// The catalog is per OS image, which is exactly the constraint that matters here: an el8
	// build and an el9 build of one version have different build-ids, so symbols for the wrong
	// OS do not apply to the core at all. Offering only what exists for this node's OS is what
	// keeps that honest, and a version that is not in it is an error rather than a surprise.
	cat := gdbCatalogFor(product)
	var entry *PXCImage
	for i := range cat {
		if cat[i].OS == n.OS && cat[i].OSVersion == n.OSVersion && cat[i].Arch == archOr(n.Arch) {
			entry = &cat[i]
			break
		}
	}
	if entry == nil {
		out = append(out, issue{Level: "error", Message: fmt.Sprintf("%s runs %s %s, which %s publishes no packages for — set the node's OS to the one the crashed server ran",
			name, n.OS, n.OSVersion, gdbProductLabel(product))})
		return out
	}
	minors := entry.Versions[strings.TrimSpace(n.GDBMajor)]
	if len(minors) == 0 {
		out = append(out, issue{Level: "error", Message: fmt.Sprintf("%s asks for %s %s on %s %s, which the catalog has no builds of — pick one from the list, or run `dbcanvas versions update` for a newer catalogue",
			name, gdbProductLabel(product), n.GDBMajor, n.OS, n.OSVersion)})
		return out
	}
	if v := strings.TrimSpace(n.GDBVersion); v != "" && !gdbVersionInCatalog(minors, v) && !gdbVersionNewerThanCatalog(strings.TrimSpace(n.GDBMajor), minors, v) {
		out = append(out, issue{Level: "error", Message: fmt.Sprintf("%s asks for %s %s, which is not in the catalog for %s %s — pick one from the list, or run `dbcanvas versions update` for a newer catalogue",
			name, gdbProductLabel(product), v, n.OS, n.OSVersion)})
	}
	return out
}

// sliceHas is a tiny helper the validation above reads better with.
func sliceHas(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- source

// gdbSourceRootsScript lists the source trees debugsource unpacked, newest first.
//
// Two shapes turn up, and both are handled by simply telling gdb about the roots. A recent build
// records an absolute comp_dir — /usr/src/debug/percona-server-8.0.30-…/percona-server-8.0.30-22/
// — and needs nothing at all; an older one (8.0.16) records a relative
// ../../../percona-server-8.0.16-7/storage/… which gdb resolves against its source path.
const gdbSourceRootsScript = `
[ -d /usr/src/debug ] || exit 0
for d in /usr/src/debug/*/; do
  [ -d "$d" ] || continue
  printf '%s\n' "${d%/}"
  for n in "$d"*/; do [ -d "$n" ] && printf '%s\n' "${n%/}"; done
done
`

// gdbSourceRoots is the list of directories to hand gdb as its source search path.
func (a *App) gdbSourceRoots(ctx context.Context, id string) []string {
	res, err := a.engCtx(ctx).Exec(ctx, id, []string{"sh", "-c", gdbSourceRootsScript}, nil)
	if err != nil {
		return nil
	}
	out := []string{}
	for _, ln := range strings.Split(res.Stdout, "\n") {
		if d := strings.TrimSpace(ln); d != "" {
			out = append(out, d)
		}
	}
	return out
}

// gdbSourceMax caps one source read. Generated code aside (sql_yacc.cc and friends), the largest
// file in the server is a few hundred KiB; anything past this is not source anybody is reading a
// crash in, and a cap has to exist because this crosses a websocket into a browser.
const gdbSourceMax = 2 << 20

// gdbReadSource returns the WHOLE file, and whether the cap above cut it short.
//
// The whole file, not a window around the frame's line, because reading a crash is not reading one
// line: you scroll up to see what the function was given, down to see what it does with it, and
// out to the function above. A window ends exactly where the question you are asking starts —
// twenty-nine lines of fts0que.cc says what the line is and nothing about how it got there — and a
// pane that stops scrolling mid-file reads as broken rather than as bounded.
//
// It is affordable because of what these files are: source on a node that is one exec away, a few
// hundred KiB at worst, read once per frame you click. The Operator Debugger reads the operator's
// source the same way and for the same reason.
//
// Read off the node with head rather than through gdb's `list`: the file is right there, and gdb's
// list output is a format to parse rather than content to show.
func (a *App) gdbReadSource(ctx context.Context, id, file string) ([]string, bool, error) {
	if err := gdbSafeSourcePath(file); err != nil {
		return nil, false, err
	}
	// One byte past the cap, so a file that exactly fills it can be told from one that does not.
	res, err := a.engCtx(ctx).Exec(ctx, id, []string{"sh", "-c",
		fmt.Sprintf("head -c %d %s", gdbSourceMax+1, shellQuote(file))}, nil)
	if err != nil {
		return nil, false, fmt.Errorf("read %s: %w", file, err)
	}
	if res.Code != 0 {
		return nil, false, fmt.Errorf("read %s: %s", file, strings.TrimSpace(res.Stderr))
	}
	out := res.Stdout
	truncated := len(out) > gdbSourceMax
	if truncated {
		out = out[:gdbSourceMax]
		// The cut lands mid-line; drop that line rather than showing half of one as if it were
		// the code. A file this size has no last line worth the confusion.
		if i := strings.LastIndexByte(out, '\n'); i >= 0 {
			out = out[:i]
		}
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil, false, fmt.Errorf("%s is not on this node — install the debugsource package for this version", file)
	}
	return lines, truncated, nil
}

// gdbSafeSourcePath confines a source read to the places source legitimately lives on this node.
// The caller owns the stack and could read any of it through the file manager, so this is not the
// security boundary — it is here so a frame naming a path from the *build* machine cannot turn the
// source pane into a way to cat something unrelated.
func gdbSafeSourcePath(p string) error {
	if !strings.HasPrefix(p, "/") || strings.Contains(p, "\x00") {
		return fmt.Errorf("%q is not an absolute path", p)
	}
	clean := path.Clean(p)
	for _, root := range []string{"/usr/src/debug/", "/usr/include/", "/usr/src/", gdbSysrootMount + "/"} {
		if strings.HasPrefix(clean, root) {
			return nil
		}
	}
	return fmt.Errorf("%s is outside the node's source trees", clean)
}

// ---------------------------------------------------------------- finding the source on the node

// gdbSourceSearchRoots are the places source lives on the node besides the debugsource trees. A
// frame in a system header names a path that only ever existed on the build machine; the same
// header, when the node happens to have it, is under /usr/include.
var gdbSourceSearchRoots = []string{"/usr/include", "/usr/src"}

// gdbSourceCandidates turns the path recorded in the debug information into the paths the file
// could actually have on this node, best guess first.
//
// This is the step that was missing, and it is missing from the command line too — `list` fails
// there for exactly the same reason. What DWARF records is not a path you can open:
//
//	./obj/sql/../../percona-server-8.4.5-5/sql/signal_handler.cc
//
// That is a *relative* name (DW_AT_name) meant to be resolved against the compilation directory,
// and it goes through a directory that no longer exists. Handing it to the kernel — which resolves
// a path one component at a time — fails at `obj`, even though `obj/sql/../..` cancels out to
// nothing. gdb's own source path search concatenates and opens, so it fails the same way, and the
// frame ends up with no `fullname`: a file:line the page could not show.
//
// Cleaning the path *lexically* first is what fixes it. path.Clean collapses the `..` before
// anything touches the filesystem, leaving `percona-server-8.4.5-5/sql/signal_handler.cc`, which
// is exactly how the debugsource package lays the tree out.
//
// The suffix walk after that is for the second shape: an absolute build-machine path, like
//
//	/opt/rh/gcc-toolset-12/root/usr/include/c++/12/bits/fs_dir.h
//
// which is a compiler's own headers, recorded absolutely because that is where they were. Dropping
// leading components one at a time and looking for the rest under each root finds the file
// wherever this node happens to keep it, and finds nothing — rather than the wrong file — when the
// node does not have it, because the suffixes are tried longest first.
func gdbSourceCandidates(file string, roots []string) []string {
	clean := path.Clean(file)
	seen := map[string]bool{}
	out := []string{}
	add := func(p string) {
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	rel := strings.TrimPrefix(clean, "/")
	if strings.HasPrefix(clean, "/") {
		add(clean) // an absolute path that is already right is the common case on a recent build
	}
	search := append(append([]string{}, roots...), gdbSourceSearchRoots...)
	comps := strings.Split(rel, "/")
	// Longest suffix first: `percona-server-8.4.5-5/sql/signal_handler.cc` before `sql/…` before
	// the bare basename, so a root holding two files of the same name cannot answer with the
	// wrong one while the right one is still on the list.
	for i := 0; i < len(comps); i++ {
		suffix := strings.Join(comps[i:], "/")
		for _, r := range search {
			add(path.Clean(r + "/" + suffix))
		}
	}
	return out
}

// gdbFindSource asks the node which of the candidates exists, in one exec rather than one per try.
func (a *App) gdbFindSource(ctx context.Context, id, file string, roots []string) (string, error) {
	cands := gdbSourceCandidates(file, roots)
	if len(cands) == 0 {
		return "", fmt.Errorf("%s has no path this node could hold", file)
	}
	var b strings.Builder
	b.WriteString("for f in")
	for _, c := range cands {
		b.WriteString(" " + shellQuote(c))
	}
	b.WriteString("; do [ -f \"$f\" ] && { printf '%s\\n' \"$f\"; exit 0; }; done; exit 1\n")
	res, err := a.engCtx(ctx).Exec(ctx, id, []string{"sh", "-c", b.String()}, nil)
	if err != nil {
		return "", fmt.Errorf("look for %s: %w", file, err)
	}
	if found := strings.TrimSpace(res.Stdout); found != "" {
		return found, nil
	}
	return "", gdbNoSourceError(file)
}

// gdbNoSourceError says which of the two ways a source file is missing applies, because they want
// different actions from the reader.
func gdbNoSourceError(file string) error {
	base := path.Base(file)
	if strings.Contains(file, "/include/c++/") || strings.Contains(file, "gcc-toolset") {
		return fmt.Errorf("%s is a C++ standard library header from the toolchain the server was "+
			"built with, which is not installed on this node — the frame's arguments and locals on "+
			"the right are what this frame has to show", base)
	}
	// A header of the C library (bits/poll2.h, sysdeps/…): not server source, so no server
	// debugsource package carries it and asking for one sends the reader nowhere.
	if strings.Contains(file, "/usr/include/") || strings.Contains(file, "/sysdeps/") ||
		strings.Contains(file, "glibc") || strings.HasPrefix(file, "../") {
		return fmt.Errorf("%s is a system library header, not server source: it comes from the C "+
			"library's own development files, which are not on this node — the frame's arguments "+
			"and locals on the right are what this frame has to show", base)
	}
	return fmt.Errorf("%s is not on this node — install the debugsource package for this exact "+
		"version (the node installs it at deploy time when the version matches)", base)
}

// gdbReadSourceLines reads a small run of lines out of a file on the node — the few around a
// frame's own line, for the crash summary. The whole-file read above is what the source pane
// wants; a summary that pulled a megabyte across to show one line would be paying for the pane's
// job twice.
func (a *App) gdbReadSourceLines(ctx context.Context, id, file string, from, to int) ([]string, error) {
	if err := gdbSafeSourcePath(file); err != nil {
		return nil, err
	}
	if from < 1 {
		from = 1
	}
	if to < from {
		to = from
	}
	res, err := a.engCtx(ctx).Exec(ctx, id, []string{"sh", "-c",
		fmt.Sprintf("sed -n '%d,%dp' %s", from, to, shellQuote(file))}, nil)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", file, err)
	}
	if res.Code != 0 {
		return nil, fmt.Errorf("read %s: %s", file, strings.TrimSpace(res.Stderr))
	}
	out := strings.Split(strings.TrimRight(res.Stdout, "\n"), "\n")
	if len(out) == 1 && out[0] == "" {
		return nil, fmt.Errorf("%s has no line %d", path.Base(file), to)
	}
	return out, nil
}

// gdbKillStrays ends any MI gdb left running in a node by a session that is gone.
//
// The pattern is the giveaway and the confinement at once: only a gdb started by this tool speaks
// --interpreter=mi3, so an operator's own gdb — from the recipe, in their own terminal — is never
// touched. A failure is ignored: pkill exits non-zero when it matches nothing, which is the
// ordinary case.
func (a *App) gdbKillStrays(ctx context.Context, id string) {
	_, _ = a.engCtx(ctx).Exec(ctx, id, []string{"sh", "-c",
		`pkill -f 'gdb --interpreter=mi3' 2>/dev/null; exit 0`}, nil)
}
