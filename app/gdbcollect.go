package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// gdbcollect.go — bringing a core that a DBCanvas node wrote to the Core dump analyzer.
//
// The analyzer was built for a core from somewhere else: mysqld crashed on a server you cannot
// debug on, so the core and that host's libraries are copied to a directory on the Docker host
// and a Linux Client node mounts them (gdbcore.go). That route is unchanged, and it is still
// the route for every core DBCanvas did not produce.
//
// What it did not cover is the crash you reproduce here. A node of this stack dumps core, and
// the file is then inside that node while the analyzer reads a host directory: getting from one
// to the other took finding the core, collecting the server binary and what `ldd` names, and two
// copies made outside the app. This file is those steps as one job, for every engine a core can
// be taken of (MySQL and PXC, PostgreSQL, MongoDB, Valkey):
//
//  1. find the cores on the node (handleNodeCores),
//  2. on the node, compress the core and pack the server binary (mysqld, postgres, mongod,
//     valkey-server) with its shared libraries, and the files
//     DBCanvas collected beside the core when it took it (<core>.beside/, which lands beside the
//     core again: /coredumps/<core>.beside on the analysis client, where the readers look),
//  3. write both under GDB_MOUNT_ROOT/dbcanvas/<stack>-<host>/{cores,libs} through a helper
//     container that has the root mounted — the app itself never touches a host path,
//  4. say which product, version, OS and architecture the analysis client has to be built for:
//     the series from the node's design, the exact version-release from the package the node
//     has installed, the architecture from the node itself — so the client installs the same
//     build and its symbols match the binary that crashed.
//
// The bytes travel through the app in pieces (exec out of the node, the archive API into the
// helper), because that is the one path that works the same for a container node and a VM node.

const (
	// Where a node keeps what it is handing over, removed when the job ends.
	coreStageDir = "/var/tmp/dbcanvas-core"
	// The subdirectory of GDB_MOUNT_ROOT that collected cores are written under, so they can
	// never be mistaken for, or written over, a directory somebody filled by hand.
	coreCollectSub  = "dbcanvas"
	coreCollectKind = "corecollect"
	// One piece of a transfer. base64 of it has to fit comfortably in an exec's output.
	coreChunkMiB       = 16
	coreCollectTimeout = 40 * time.Minute
)

// nodeCore is a core file found on a node.
type nodeCore struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
	At    int64  `json:"at"` // modification time, epoch seconds
}

// coreCollected is where a collected core is, and what has to read it.
type coreCollected struct {
	CoreDir   string `json:"coreDir"`
	LibDir    string `json:"libDir"`
	Core      string `json:"core"`
	CoreBytes int64  `json:"coreBytes"` // the core as it lies in CoreDir, uncompressed
	Libs      int    `json:"libs"`      // shared libraries unpacked beside the binary
	Engine    string `json:"engine"`    // mysql | postgres | mongodb | valkey
	Product   string `json:"product"`
	Major     string `json:"major"`
	Version   string `json:"version"` // the installed package's version-release, catalogue-shaped
	OS        string `json:"os"`
	OSVersion string `json:"osVersion"`
	Arch      string `json:"arch,omitempty"` // amd64 | arm64
	// Binary is the server binary's file name, Package and PackageVersion the package that
	// installed it on the node, as rpm or dpkg said.
	Binary         string `json:"binary,omitempty"`
	Package        string `json:"package,omitempty"`
	PackageVersion string `json:"packageVersion,omitempty"`
	// Where it came from, and the {core} it is analysed as without a deploy (corehelper.go): the
	// stack's hidden analysis client for this build. Set when the collection is done.
	StackID     int64  `json:"stackId,omitempty"`
	SourceNode  string `json:"sourceNode,omitempty"`
	SourceLabel string `json:"sourceLabel,omitempty"`
	At          string `json:"at,omitempty"`
	ID          string `json:"id,omitempty"`
	// Name is the core's name on the hidden analysis client when it is not its file name: another
	// core of the same name, from another server, is read on that client (coreRecordCollected).
	Name string `json:"name,omitempty"`
	// ServerOS is the system the server ran on, as its os-release says it ("rhel 9.6"), when the
	// bundle or the user said it. OS and OSVersion are the analysis client's (corefit.go).
	ServerOS string `json:"serverOs,omitempty"`
	// WriterAt: the DBCanvas core writer's clock when it took this live core (writer.json beside
	// it), RFC 3339, so the Cores list dates a collected core by when it was taken, not when it
	// was copied, before any reader ran.
	WriterAt string `json:"writerAt,omitempty"`
}

// clientName is the core's name in /coredumps on the hidden analysis client that reads it.
func (c coreCollected) clientName() string { return firstNonEmpty(c.Name, c.Core) }

// coreEngineNames are the process names of an engine's server, for the node's scripts.
const coreEngineNames = `case "${ENGINE:-mysql}" in
  postgres) NAMES="postgres postmaster" ;;
  mongodb) NAMES="mongod mongos" ;;
  valkey) NAMES="valkey-server redis-server" ;;
  *) NAMES="mysqld mariadbd" ;;
esac
`

// coreOwnerFn is ownedcore FILE: whether a core in a directory every program's cores go to is one
// of $NAMES (coreEngineNames). Its name often says so (systemd-coredump's and apport's names hold
// the program), but core_pattern's %e is the name of the thread that crashed: InnoDB's own abort
// leaves core.ib_srv_err.<pid>.<time>. So the core's own list of mapped files is read (NT_FILE, in
// the first segment of a core the kernel wrote): the program that ran is mapped several times,
// while a program that was only given the server's path as an argument names it once.
const coreOwnerFn = `u64() { od -An -tu8 -j"$2" -N8 "$1" 2>/dev/null | tr -d ' '; }
ownedcore() {
  for n in $NAMES; do case "${1##*/}" in *"$n"*) return 0 ;; esac; done
  [ "$(head -c 5 "$1" 2>/dev/null | od -An -tx1 | tr -d ' ')" = 7f454c4602 ] || return 1
  ph=$(u64 "$1" 32); [ -n "$ph" ] && [ "$ph" -lt 1048576 ] || return 1
  [ "$(od -An -tu4 -j"$ph" -N4 "$1" | tr -d ' ')" = 4 ] || return 1
  no=$(u64 "$1" $((ph + 8))); nz=$(u64 "$1" $((ph + 32)))
  [ -n "$no" ] && [ -n "$nz" ] && [ "$nz" -lt 67108864 ] || return 1
  for n in $NAMES; do
    [ "$(tail -c +$((no + 1)) "$1" | head -c "$nz" | tr '\0' '\n' | LC_ALL=C grep -a -c -E "/$n( \(deleted\))?\$")" -ge 2 ] && return 0
  done
  return 1
}
`

// coreListScript prints "<bytes>\t<mtime>\t<path>" for every core file in the places a
// crashing server of $ENGINE (mysql when unset) leaves one: the server's working directory
// (a relative core_pattern: PostgreSQL's data directory, MongoDB's dbPath, Valkey's dir), the
// engine's usual data directories, systemd-coredump's and apport's stores, and /var/crash, where
// Take a core writes.
const coreListScript = coreEngineNames + `D=""
case "${ENGINE:-mysql}" in
  postgres) D="/var/lib/pgsql/*/data /var/lib/postgresql/*/main /var/lib/pgsql/data" ;;
  mongodb) D="/var/lib/mongo /var/lib/mongodb" ;;
  valkey) D="/var/lib/valkey /var/lib/redis" ;;
  *) D="$(my_print_defaults mysqld 2>/dev/null | sed -n 's/^--datadir=//p' | tail -1) /var/lib/mysql" ;;
esac
for n in $NAMES; do p=$(pgrep -o -x "$n" 2>/dev/null) && D="$D $(readlink -f /proc/$p/cwd 2>/dev/null)"; done
for d in $D /var/lib/systemd/coredump /var/lib/apport/coredump /var/crash /var/lib/dbcanvas-crash; do
  [ -d "$d" ] || continue
  find "$d" -maxdepth 1 -type f \( -name core -o -name 'core.*' -o -name 'core-*' -o -name 'core_*' \) -size +1M -printf '%s\t%T@\t%p\n' 2>/dev/null
done | sort -u -t "$(printf '\t')" -k3,3`

// coreStageScript compresses the core and packs the server binary with every library the
// loader resolves for it, dereferencing symlinks so the archive holds the files themselves.
// A core systemd-coredump already compressed is recompressed as gzip, which the helper is
// certain to be able to read.
//
// The binary is the running server's (/proc/<pid>/exe), else the first of the engine's names on
// PATH, else PostgreSQL's versioned bin directory, which is not on PATH. It reports the package
// that installed it and its exact version-release, and the node's architecture: what the
// analysis client has to install for the build ids to match.
const coreStageScript = coreEngineNames + `set -e
T="` + coreStageDir + `"; rm -rf "$T"; mkdir -p "$T"
[ -f "$CORE" ] || { echo "$CORE is not a file on this node"; exit 1; }
case "$CORE" in
  *.zst) zstd -dc "$CORE" | gzip -1 > "$T/core.gz" ;;
  *.lz4) lz4 -dc "$CORE" | gzip -1 > "$T/core.gz" ;;
  *.xz)  xz -dc "$CORE" | gzip -1 > "$T/core.gz" ;;
  *.gz)  cp "$CORE" "$T/core.gz" ;;
  *)     gzip -1 -c "$CORE" > "$T/core.gz" ;;
esac
BIN=""
for n in $NAMES; do p=$(pgrep -o -x "$n" 2>/dev/null) && BIN=$(readlink -f "/proc/$p/exe" 2>/dev/null) && [ -x "$BIN" ] && break; BIN=""; done
if [ -z "$BIN" ]; then for n in $NAMES; do c=$(command -v "$n" 2>/dev/null) && BIN=$(readlink -f "$c") && break; done; fi
if [ -z "$BIN" ] && [ "${ENGINE:-mysql}" = postgres ]; then BIN=$(ls -d /usr/pgsql-*/bin/postgres /usr/lib/postgresql/*/bin/postgres 2>/dev/null | sort -V | tail -1); fi
if [ -z "$BIN" ] && [ "${ENGINE:-mysql}" = mysql ]; then BIN=$(readlink -f /usr/sbin/mysqld 2>/dev/null); fi
[ -n "$BIN" ] && [ -x "$BIN" ] || { echo "the ${ENGINE:-mysql} server binary was not found on this node"; exit 1; }
PKG=""; PV=""
if command -v rpm >/dev/null 2>&1 && rpm -qf "$BIN" >/dev/null 2>&1; then
  PKG=$(rpm -qf --qf '%{NAME}\n' "$BIN" | head -1); PV=$(rpm -qf --qf '%{VERSION}-%{RELEASE}\n' "$BIN" | head -1)
elif command -v dpkg >/dev/null 2>&1; then
  PKG=$(dpkg -S "$BIN" 2>/dev/null | head -1 | cut -d: -f1)
  [ -n "$PKG" ] || PKG=$(dpkg -S "${BIN#/usr}" 2>/dev/null | head -1 | cut -d: -f1)
  [ -n "$PKG" ] && PV=$(dpkg-query -W -f '${Version}' "$PKG" 2>/dev/null)
fi
# ldd prints /lib64/libc.so.6 where the core names /usr/lib64/libc.so.6 (/lib64 is a link on a
# /usr-merged host): each library is packed under the directory's resolved path as well, so gdb's
# sysroot lookup finds it at the path the core names. The core names the real file behind a
# soname link (libssl.so.3.5.5 for libssl.so.3), so that is packed too.
{ echo "$BIN"; ldd "$BIN" 2>/dev/null | awk '{for(i=1;i<=NF;i++) if ($i ~ /^\//) print $i}' | while read -r p; do
    echo "$p"; d=$(readlink -f "${p%/*}" 2>/dev/null) && echo "$d/${p##*/}"
    r=$(readlink -f "$p" 2>/dev/null) && echo "$r" && echo "${p%/*}/${r##*/}"
  done; } | sort -u > "$T/files"
tar -czhf "$T/libs.tgz" -T "$T/files" 2>/dev/null
# What DBCanvas collected beside the core when it took it: <core>.beside/, or for a fatal core the
# .beside directory whose core.txt names this core (the files are taken before the signal).
B="$CORE.beside"
[ -d "$B" ] || B=$(grep -lxF -- "$CORE" /var/crash/*.beside/core.txt 2>/dev/null | head -1)
B=${B%/core.txt}
if [ -n "$B" ] && [ -d "$B" ]; then tar -czf "$T/beside.tgz" -C "$B" . 2>/dev/null || rm -f "$T/beside.tgz"; fi
printf 'core=%s\nlibs=%s\nbin=%s\nbeside=%s\npkg=%s\npkgver=%s\narch=%s\n' "$(stat -c %s "$T/core.gz")" "$(stat -c %s "$T/libs.tgz")" "$BIN" "$(stat -c %s "$T/beside.tgz" 2>/dev/null || echo 0)" "$PKG" "$PV" "$(uname -m)"`

var coreSafePath = regexp.MustCompile(`^/[A-Za-z0-9._/@:+-]+$`)

func coreCollectKey(stackID int64, nodeID string) string {
	return captureKey(stackID, nodeID, coreCollectKind)
}

// coreSourceBuild is what the node runs, from its design: the facts an analysis client has to
// be deployed with for its debug symbols to match. The version is refined from the package the
// node has installed once the core is packed (coreApplyInstalled).
func coreSourceBuild(doc designDoc, nid string) coreCollected {
	out := coreCollected{Engine: "mysql", Product: "ps"}
	for _, n := range doc.Nodes {
		if n.ID != nid {
			continue
		}
		engine := coreTakeEngine(n.Type)
		if engine == "" {
			engine = "mysql"
		}
		out.Engine = engine
		out.Product = coreProductOfEngine(engine, false)
		out.OS, out.OSVersion, out.Arch = n.OS, n.OSVersion, archOr(n.Arch)
		switch engine {
		case "postgres":
			out.Major, out.Version = n.PGMajor, n.PGVersion
		case "mongodb":
			out.Major, out.Version = n.PSMDBMajor, n.PSMDBVersion
		case "valkey":
			out.Major, out.Version = n.ValkeyMajor, n.ValkeyVersion
		default:
			out.Major, out.Version = n.PSMajor, n.PSVersion
		}
		for _, f := range doc.Frames {
			if f.ID != n.FrameID || n.FrameID == "" {
				continue
			}
			switch engine {
			case "postgres":
				if f.PGMajor != "" {
					out.Major, out.Version = f.PGMajor, f.PGVersion
				}
			case "mongodb":
				if f.PSMDBMajor != "" {
					out.Major, out.Version = f.PSMDBMajor, f.PSMDBVersion
				}
			case "valkey":
				if f.ValkeyMajor != "" {
					out.Major, out.Version = f.ValkeyMajor, f.ValkeyVersion
				}
			default:
				out.Major, out.Version = mysqlFrameSeries(f)
				if f.Type == "pxc" {
					out.Product = "pxc"
				}
			}
			if f.OS != "" {
				out.OS, out.OSVersion = f.OS, f.OSVersion
			}
			if f.Arch != "" {
				out.Arch = archOr(f.Arch)
			}
		}
	}
	return out
}

// coreCatalogVersion turns a package's version-release as rpm or dpkg reports it into the
// catalogue's shape, which the install scripts pin with: the epoch and the distribution suffix
// go (1:17.5-1.el9 → 17.5-1, 8.4.13-13.1.el9 → 8.4.13-13.1, 9.1.5-1.noble → 9.1.5-1).
func coreCatalogVersion(vr string) string {
	vr = strings.TrimSpace(vr)
	if i := strings.Index(vr, ":"); i > 0 && i < 4 {
		vr = vr[i+1:]
	}
	return coreDistSuffix.ReplaceAllString(vr, "")
}

var coreDistSuffix = regexp.MustCompile(`[.~+][A-Za-z][A-Za-z0-9._~+]*$`)

// coreArchName is the DBCanvas name (amd64, arm64) of a `uname -m`.
func coreArchName(m string) string {
	switch strings.TrimSpace(m) {
	case "aarch64", "arm64":
		return "arm64"
	case "x86_64", "amd64":
		return "amd64"
	}
	return ""
}

// coreApplyInstalled refines the build from what the node's staging said: the exact installed
// version (the design may say "latest", or name a minor whose release differs), the series it
// belongs to, the architecture the node really runs, and the binary's name.
func coreApplyInstalled(where *coreCollected, kv map[string]string) {
	where.Package, where.PackageVersion = kv["pkg"], kv["pkgver"]
	if v := coreCatalogVersion(kv["pkgver"]); v != "" {
		// What is installed is what crashed, whatever the design asked for.
		where.Version = v
		if m := coreMajorOf(where.Product, v); m != "" {
			where.Major = m
		}
	}
	if a := coreArchName(kv["arch"]); a != "" {
		where.Arch = a
	}
	if b := kv["bin"]; b != "" {
		where.Binary = path.Base(b)
	}
}

// loadRunningCoreNode resolves a running node of an engine a core can be taken of.
func (a *App) loadRunningCoreNode(w http.ResponseWriter, r *http.Request) (Deployment, string, bool) {
	dep, typ, ok := a.loadRunningNodeWhere(w, r, func(typ string) bool { return coreTakeEngine(typ) != "" })
	if !ok {
		return dep, "", false
	}
	return dep, coreTakeEngine(typ), true
}

// handleNodeCores lists the core files on a database node (MySQL, PXC, PostgreSQL, MongoDB,
// Valkey), with the state of a collection running or finished for it.
func (a *App) handleNodeCores(w http.ResponseWriter, r *http.Request) {
	dep, engine, ok := a.loadRunningCoreNode(w, r)
	if !ok {
		return
	}
	res, err := a.engCtx(r.Context()).Exec(r.Context(), dep.ContainerID, []string{"bash", "-c", coreListScript}, []string{"ENGINE=" + engine})
	if err != nil {
		writeErr(w, http.StatusBadGateway, "look for core files: "+err.Error())
		return
	}
	cores := []nodeCore{}
	for _, ln := range strings.Split(res.Stdout, "\n") {
		f := strings.SplitN(strings.TrimSpace(ln), "\t", 3)
		if len(f) != 3 {
			continue
		}
		size, _ := strconv.ParseInt(f[0], 10, 64)
		at, _ := strconv.ParseFloat(f[1], 64)
		cores = append(cores, nodeCore{Path: f[2], Bytes: size, At: int64(at)})
	}
	out := map[string]any{"cores": cores, "mountRoot": gdbMountRoot(), "vm": isLimaID(dep.ContainerID), "engine": engine}
	if v, loaded := a.captures.Load(coreCollectKey(dep.StackID, r.PathValue("nid"))); loaded {
		out["collect"] = v.(*captureState)
	}
	writeJSON(w, http.StatusOK, out)
}

// handleNodeCoreCollect starts the job that brings one core, and the binary and libraries it
// needs, to the analyzer's directory on the Docker host.
func (a *App) handleNodeCoreCollect(w http.ResponseWriter, r *http.Request) {
	dep, _, ok := a.loadRunningCoreNode(w, r)
	if !ok {
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !coreSafePath.MatchString(req.Path) || strings.Contains(req.Path, "..") {
		writeErr(w, http.StatusBadRequest, "path must be the absolute path of a core file on the node")
		return
	}
	st, err := a.store.GetStack(dep.StackID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "stack not found")
		return
	}
	a.startCoreCollect(a.engCtx(r.Context()), st, dep, r.PathValue("nid"), req.Path)
	writeJSON(w, http.StatusAccepted, map[string]any{"status": captureRunning})
}

// coreCollectQueue holds cores taken on a node while one of its cores was being collected.
var (
	coreCollectMu    sync.Mutex
	coreCollectQueue = map[string][]coreCollectPending{}
)

type coreCollectPending struct {
	eng      Engine
	st       Stack
	dep      Deployment
	corePath string
}

// nextCoreCollect starts the next queued collection of the node, if any.
func (a *App) nextCoreCollect(key, nid string) {
	coreCollectMu.Lock()
	q := coreCollectQueue[key]
	if len(q) == 0 {
		coreCollectMu.Unlock()
		return
	}
	p := q[0]
	if len(q) == 1 {
		delete(coreCollectQueue, key)
	} else {
		coreCollectQueue[key] = q[1:]
	}
	coreCollectMu.Unlock()
	a.startCoreCollect(p.eng, p.st, p.dep, nid, p.corePath)
}

// startCoreCollect starts the collection job for one core of a node, unless one is already
// running for that node (then it reports false). The handler and the Query Runner's live
// core share it, so both leave the same trail in Diagnose.
func (a *App) startCoreCollect(eng Engine, st Stack, dep Deployment, nid, corePath string) bool {
	key := coreCollectKey(st.ID, nid)
	coreCollectMu.Lock()
	if v, loaded := a.captures.Load(key); loaded && v.(*captureState).Status == captureRunning {
		// A core taken while another of the node's is being collected waits its turn (PXC test:
		// the second take was never collected).
		for _, p := range coreCollectQueue[key] {
			if p.corePath == corePath {
				coreCollectMu.Unlock()
				return true
			}
		}
		coreCollectQueue[key] = append(coreCollectQueue[key], coreCollectPending{eng: eng, st: st, dep: dep, corePath: corePath})
		coreCollectMu.Unlock()
		return true
	}
	coreCollectMu.Unlock()
	coreCollectClaim(st.ID, nid, corePath) // the armed watch leaves it alone (corearm.go)
	doc := buildDoc(st)
	host := hostnameOf(dep)
	if host == "" {
		host = nid
	}
	where := coreSourceBuild(doc, nid)
	dir := path.Dir(coreCollectDirOf(st, dep, nid)) // coreqrlink.go: a run's take is matched to its core by it
	where.CoreDir, where.LibDir = path.Join(dir, "cores"), path.Join(dir, "libs")
	where.Core = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(path.Base(corePath), ".zst"), ".lz4"), ".xz"), ".gz")

	started := time.Now().UTC().Format(time.RFC3339)
	a.captures.Store(key, &captureState{Status: captureRunning, Started: started, Name: where.Core, Message: "Packing the core on the node"})
	go func() {
		defer a.nextCoreCollect(key, nid)
		ctx, cancel := context.WithTimeout(withEngine(context.Background(), eng), coreCollectTimeout)
		defer cancel()
		progress := func(msg string) {
			a.captures.Store(key, &captureState{Status: captureRunning, Started: started, Name: where.Core, Message: msg})
		}
		state := &captureState{Started: started, Name: where.Core}
		if err := a.collectNodeCore(ctx, eng, a.docker, dep.ContainerID, corePath, &where, progress); err != nil {
			state.Status, state.Message = captureError, lastLines(err.Error(), 400)
			state.Finished = time.Now().UTC().Format(time.RFC3339)
			a.captures.Store(key, state)
			a.notifyStack(st.ID, "capture.error", "error", "Core dump was not collected", host+": "+lastLines(err.Error(), 160), nid)
			return
		}
		where.StackID, where.SourceNode, where.SourceLabel = st.ID, nid, host
		where.At = time.Now().UTC().Format(time.RFC3339)
		coreRecordCollected(&where) // listed at once, with Analyse (corehelper.go)
		js, _ := json.Marshal(where)
		state.Status, state.Message = captureDone, string(js)
		state.Finished = time.Now().UTC().Format(time.RFC3339)
		a.captures.Store(key, state)
		a.notifyStack(st.ID, "capture.done", "success", "Core dump collected",
			fmt.Sprintf("%s: %s (%s) is in %s, with %s and %d libraries. Open Diagnose, Core dump.",
				host, where.Core, humanBytes(float64(where.CoreBytes)), where.CoreDir, where.Binary, where.Libs), nid)
	}()
	return true
}

// collectNodeCore runs the job: stage on the node, carry to a helper that has the mount root,
// unpack there, clean up both ends.
//
// Two engines, because the two ends need not be on the same one: the node may be a VM, and the
// helper is always a container on the Docker host, where the mount root is.
func (a *App) collectNodeCore(ctx context.Context, src, host Engine, nodeID, corePath string, where *coreCollected, progress func(string)) error {
	defer src.Exec(context.WithoutCancel(ctx), nodeID, []string{"bash", "-c", "rm -rf " + coreStageDir}, nil)
	engine := where.Engine
	if engine == "" {
		engine = "mysql"
	}
	out, err := engScript(ctx, src, nodeID, coreStageScript, []string{"CORE=" + corePath, "ENGINE=" + engine})
	if err != nil {
		return fmt.Errorf("pack the core on the node: %w", err)
	}
	kv := map[string]string{}
	sizes := map[string]int64{}
	for _, ln := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(ln), "="); ok {
			kv[k] = v
			sizes[k], _ = strconv.ParseInt(v, 10, 64)
		}
	}
	if sizes["core"] <= 0 || sizes["libs"] <= 0 {
		return fmt.Errorf("the node packed nothing: %s", lastLines(out, 200))
	}
	coreApplyInstalled(where, kv)
	if where.Binary == "" {
		where.Binary = gdbBinaryNameOf(where.Product)
	}

	root := gdbMountRoot()
	rel := strings.TrimPrefix(strings.TrimPrefix(path.Dir(where.CoreDir), root), "/")
	dest := path.Join(gdbProbeMount, rel)
	cid, err := host.ContainerCreate(ctx, ContainerSpec{
		Name:      helperName("corecollect", time.Now().UnixNano()),
		Image:     intranetImage(""),
		Cmd:       []string{"sleep", strconv.Itoa(int(coreCollectTimeout.Seconds()))},
		NoRestart: true,
		Binds:     []string{root + ":" + gdbProbeMount},
	})
	if err != nil {
		return fmt.Errorf("create the helper that writes under %s: %w", root, err)
	}
	defer host.ContainerRemove(context.WithoutCancel(ctx), cid)
	if err := host.ContainerStart(ctx, cid); err != nil {
		return fmt.Errorf("start the helper: %w", err)
	}
	in := path.Join(dest, ".incoming")
	if _, err := engScript(ctx, host, cid, `rm -rf "$IN" && mkdir -p "$IN" "$DEST/cores" "$DEST/libs"`, []string{"IN=" + in, "DEST=" + dest}); err != nil {
		return fmt.Errorf("prepare %s: %w", where.CoreDir, err)
	}
	total := sizes["core"] + sizes["libs"] + sizes["beside"]
	var done int64
	carry := []string{"libs.tgz", "core.gz"}
	if sizes["beside"] > 0 {
		carry = append(carry, "beside.tgz")
	}
	for _, f := range carry {
		size := sizes[strings.SplitN(f, ".", 2)[0]]
		if err := carryFile(ctx, src, nodeID, path.Join(coreStageDir, f), host, cid, in, f, size, func(n int64) {
			done += n
			progress(fmt.Sprintf("Copying: %s of %s", humanBytes(float64(done)), humanBytes(float64(total))))
		}); err != nil {
			return fmt.Errorf("copy %s: %w", f, err)
		}
	}
	progress("Unpacking")
	got, err := engScript(ctx, host, cid, `set -e
gunzip -c "$IN/core.gz" > "$DEST/cores/$NAME"
tar -xzf "$IN/libs.tgz" -C "$DEST/libs"
if [ -f "$IN/beside.tgz" ]; then rm -rf "$DEST/cores/$NAME.beside"; mkdir -p "$DEST/cores/$NAME.beside" && tar -xzf "$IN/beside.tgz" -C "$DEST/cores/$NAME.beside"; fi
rm -rf "$IN"
chmod -R a+rX "$DEST"
printf 'core=%s\nlibs=%s\nbin=%s\n' "$(stat -c %s "$DEST/cores/$NAME")" "$(find "$DEST/libs" -name '*.so*' -type f -exec cksum {} + | awk '{print $1, $2}' | sort -u | wc -l)" "$(find "$DEST/libs" -name "$BINNAME" -type f | wc -l)"
W="$DEST/cores/$NAME.beside/writer.json"
if [ -f "$W" ]; then printf 'writerat=%s\n' "$(sed -n 's/.*"at": *\([0-9.]*\).*/\1/p' "$W" | tail -1)"; fi`,
		[]string{"IN=" + in, "DEST=" + dest, "NAME=" + where.Core, "BINNAME=" + where.Binary})
	if err != nil {
		return fmt.Errorf("unpack under %s: %w", where.CoreDir, err)
	}
	// What arrived is checked, because a job that says "done" over an empty core or a missing
	// binary sends the reader to an analyzer that can only produce a wrong stack.
	arrived := map[string]int64{}
	for _, ln := range strings.Split(got, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(ln), "="); ok {
			arrived[k], _ = strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if k == "writerat" {
				where.WriterAt = coreWriterAtText(v)
			}
		}
	}
	if arrived["core"] <= 0 {
		return fmt.Errorf("the core arrived empty in %s", where.CoreDir)
	}
	if arrived["bin"] == 0 {
		return fmt.Errorf("%s did not arrive in %s", where.Binary, where.LibDir)
	}
	where.CoreBytes, where.Libs = arrived["core"], int(arrived["libs"])
	return nil
}

// coreWriterAtText is writer.json's "at" (unix seconds with a fraction) in RFC 3339, "" when it
// is not a time.
func coreWriterAtText(v string) string {
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || f <= 0 {
		return ""
	}
	return time.UnixMilli(int64(f * 1000)).UTC().Format(time.RFC3339)
}

// carryFile copies one file from a node to a directory in another container, a piece at a
// time: read out of the source as base64, written into the destination through the archive
// API, appended there.
func carryFile(ctx context.Context, src Engine, srcID, srcPath string, dst Engine, dstID, dstDir, name string, size int64, moved func(int64)) error {
	if _, err := engScript(ctx, dst, dstID, `: > "$D/$N"`, []string{"D=" + dstDir, "N=" + name}); err != nil {
		return err
	}
	chunk := int64(coreChunkMiB) << 20
	for off := int64(0); off < size; off += chunk {
		res, err := src.Exec(ctx, srcID, []string{"bash", "-c",
			fmt.Sprintf(`dd if="$F" bs=1M skip=%d count=%d status=none | base64 -w0`, off>>20, coreChunkMiB)},
			[]string{"F=" + srcPath})
		if err != nil {
			return err
		}
		if res.Code != 0 {
			return fmt.Errorf("read %s: %s", srcPath, strings.TrimSpace(res.Stderr))
		}
		data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(res.Stdout))
		if err != nil {
			return fmt.Errorf("decode a piece of %s: %w", srcPath, err)
		}
		if len(data) == 0 {
			break
		}
		if err := dst.CopyFile(ctx, dstID, dstDir, ".part", 0o600, data); err != nil {
			return err
		}
		if _, err := engScript(ctx, dst, dstID, `cat "$D/.part" >> "$D/$N" && rm -f "$D/.part"`, []string{"D=" + dstDir, "N=" + name}); err != nil {
			return err
		}
		moved(int64(len(data)))
	}
	return nil
}

// engScript runs a bash script in a container on a given engine and returns its output, with a
// non-zero exit as an error carrying what the script said.
func engScript(ctx context.Context, eng Engine, id, script string, env []string) (string, error) {
	res, err := eng.Exec(ctx, id, []string{"bash", "-c", script}, env)
	if err != nil {
		return "", err
	}
	if res.Code != 0 {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(res.Stdout)
		}
		return "", fmt.Errorf("%s", msg)
	}
	return res.Stdout, nil
}

// ---------------------------------------------------------------- the collected cores, kept

// collectedCoreDir is one directory under GDB_MOUNT_ROOT/dbcanvas: a core a job brought over.
type collectedCoreDir struct {
	Name    string `json:"name"`
	CoreDir string `json:"coreDir"`
	Bytes   int64  `json:"bytes"`
	// MountedBy names the analysis client that mounts it, when one is deployed. Such a
	// directory is not removed: the client would be left reading files that are gone.
	MountedBy string `json:"mountedBy,omitempty"`
}

var coreDirName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// coreStore runs a script in a throwaway container that has the mount root, with the
// collected-cores directory in $STORE. It is how the app lists and removes what it wrote on
// the Docker host without ever holding a host path of its own.
func (a *App) coreStore(ctx context.Context, script string, env []string) (string, error) {
	root := gdbMountRoot()
	cid, err := a.docker.ContainerCreate(ctx, ContainerSpec{
		Name:      helperName("corestore", time.Now().UnixNano()),
		Image:     intranetImage(""),
		Cmd:       []string{"sleep", "120"},
		NoRestart: true,
		Binds:     []string{root + ":" + gdbProbeMount},
	})
	if err != nil {
		return "", fmt.Errorf("create the helper that reads %s: %w", root, err)
	}
	defer a.docker.ContainerRemove(context.WithoutCancel(ctx), cid)
	if err := a.docker.ContainerStart(ctx, cid); err != nil {
		return "", fmt.Errorf("start the helper: %w", err)
	}
	return engScript(ctx, a.docker, cid, script, append([]string{"STORE=" + path.Join(gdbProbeMount, coreCollectSub)}, env...))
}

// coreMounts maps a collected directory's name to the deployed client that mounts it.
func (a *App) coreMounts() map[string]string {
	out := map[string]string{}
	prefix := path.Join(gdbMountRoot(), coreCollectSub) + "/"
	stacks, _ := a.store.ListStacks()
	for _, s := range stacks {
		st, err := a.store.GetStack(s.ID)
		if err != nil {
			continue
		}
		for _, n := range buildDoc(st).Nodes {
			if n.Type != "linuxclient" || !n.GDBEnabled || !strings.HasPrefix(n.GDBCoreDir, prefix) {
				continue
			}
			if dep, err := a.store.GetDeployment(st.ID, n.ID); err != nil || dep.ContainerID == "" {
				continue
			}
			name, _, _ := strings.Cut(strings.TrimPrefix(n.GDBCoreDir, prefix), "/")
			out[name] = st.Name + " · " + n.Label
		}
	}
	return out
}

// handleCollectedCores lists what the collection jobs have left on the Docker host. A core is
// several hundred megabytes and nothing else removes it, so the page that put it there has to
// be able to show it and take it away.
func (a *App) handleCollectedCores(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	out, err := a.coreStore(ctx, `[ -d "$STORE" ] || exit 0
for d in "$STORE"/*/; do [ -d "$d" ] || continue; printf '%s\t%s\n' "$(du -sb "$d" | cut -f1)" "$(basename "$d")"; done`, nil)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	mounts := a.coreMounts()
	dirs := []collectedCoreDir{}
	for _, ln := range strings.Split(out, "\n") {
		size, name, ok := strings.Cut(strings.TrimSpace(ln), "\t")
		if !ok || !coreDirName.MatchString(name) {
			continue
		}
		n, _ := strconv.ParseInt(size, 10, 64)
		dirs = append(dirs, collectedCoreDir{Name: name, Bytes: n, MountedBy: mounts[name],
			CoreDir: path.Join(gdbMountRoot(), coreCollectSub, name, "cores")})
	}
	writeJSON(w, http.StatusOK, map[string]any{"collected": dirs, "mountRoot": gdbMountRoot()})
}

// handleCollectedCoreDelete removes one collected directory: the core, the binary and the
// libraries. Only a name under GDB_MOUNT_ROOT/dbcanvas, and never one a deployed client mounts.
func (a *App) handleCollectedCoreDelete(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	name := r.PathValue("name")
	if !coreDirName.MatchString(name) || strings.Contains(name, "..") {
		writeErr(w, http.StatusBadRequest, "not the name of a collected core")
		return
	}
	if by := a.coreMounts()[name]; by != "" {
		writeErr(w, http.StatusConflict, "this core is mounted by "+by+": remove or destroy that analysis client first")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	if _, err := a.coreStore(ctx, `[ -d "$STORE/$NAME" ] || { echo "no such collected core"; exit 1; }
rm -rf -- "$STORE/$NAME"`, []string{"NAME=" + name}); err != nil {
		writeErr(w, http.StatusBadGateway, "remove "+name+": "+err.Error())
		return
	}
	a.coreHelpersDropDir(path.Join(gdbMountRoot(), coreCollectSub, name))
	coreUploadForgetStore(name)
	writeJSON(w, http.StatusOK, map[string]any{"removed": name})
}
