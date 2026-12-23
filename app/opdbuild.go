package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"bytes"
)

// opdbuild.go: the debug build of an operator, its cache, and the source of what it was built from.
//
// A build is three things: the operator compiled with the optimiser off, a dlv from the same
// toolchain, and the Go files of every package that went into the operator (its modules' and the
// standard library's). The last is what lets a frame in controller-runtime, client-go, a database
// driver or the runtime open in the source pane: the container that held the module cache is gone
// by then.
//
// Builds are kept as files beside the database (opdebug-builds/<key>/), not in a volume: they are
// streamed to the nodes through DBCanvas either way, and a volume would need a container to read it.

const (
	// opdBuildRecipe goes into the cache key: raise it when the build script changes what it makes.
	opdBuildRecipe = "2"
	// The cache is bounded by both; the build used longest ago goes first. One is 60 to 90 MB.
	opdBuildKeepMax   = 8
	opdBuildKeepBytes = 1500 << 20
	// opdDepOut is where the build container gathers the source; the archive's top entry is "src",
	// so it unpacks into k3dDebugNodeDir as src/{mod,std}.
	opdDepOut = "/dbcanvas-src/src"
	// opdDepDir is where a cluster's server node holds it.
	opdDepDir = k3dDebugNodeDir + "/src"
)

// opdProg takes the progress of a build and an install: a node's deploy log, or the job of an
// operator made debuggable later.
type opdProg interface {
	phase(what string, percent int)
	logln(line string)
}

// ---------------------------------------------------------------- a build and its key

type opdBuildMeta struct {
	Operator string `json:"operator"`
	Version  string `json:"version"`
	Arch     string `json:"arch"`
	Go       string `json:"go"`
	Delve    string `json:"delve"` // as asked for: a version, or "latest"
	Source   string `json:"source"`
	Built    int64  `json:"built"` // unix ms
	Seconds  int    `json:"seconds"`
	Says     string `json:"says,omitempty"` // what the build printed: the Delve version it got
	Deps     int    `json:"deps"`           // dependency files, 0 when there are none
}

// key names a build's directory. The source's hash is in it, so a tag that was moved, or source
// edited on the node, builds again instead of showing lines that are not the binary's.
func (m opdBuildMeta) key() string {
	h := sha256.Sum256([]byte(strings.Join([]string{opdBuildRecipe, m.Operator, m.Version, m.Arch, m.Go, m.Delve, m.Source}, "|")))
	clean := regexp.MustCompile(`[^A-Za-z0-9._-]+`)
	return clean.ReplaceAllString(m.Operator+"-"+m.Version+"-"+m.Arch, "_") + "-" + hex.EncodeToString(h[:6])
}

// opdBuild is a build on this machine's disk.
type opdBuild struct {
	Dir    string
	Meta   opdBuildMeta
	Cached bool // it was there already
}

func (b *opdBuild) open(name string) (io.ReadCloser, error) {
	f, err := os.Open(filepath.Join(b.Dir, name))
	if err != nil {
		return nil, err
	}
	zr, err := gzip.NewReader(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	return struct {
		io.Reader
		io.Closer
	}{zr, f}, nil
}

// Bin is the archive for every node: dbcanvas-debug/{dlv,<operator>}.
func (b *opdBuild) Bin() (io.ReadCloser, error) { return b.open("bin.tar.gz") }

// Src is the archive for the server node: src/{mod,std}.
func (b *opdBuild) Src() (io.ReadCloser, error) { return b.open("src.tar.gz") }

func opdBuildsDir() string {
	return filepath.Join(filepath.Dir(envOr("DB_PATH", "dbcanvas.db")), "opdebug-builds")
}

// opdSourceHash is the content of an operator's source that a build depends on. deploy/ is left
// out: DBCanvas writes the cluster's own cr.yaml and secrets.yaml into it on the node.
func opdSourceHash(tarball []byte, srcDir string) (string, error) {
	sums := map[string]string{}
	tr := tar.NewReader(bytes.NewReader(tarball))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("read the operator source: %w", err)
		}
		rel, ok := strings.CutPrefix(strings.TrimPrefix(h.Name, "./"), srcDir+"/")
		if h.Typeflag != tar.TypeReg || !ok || strings.HasPrefix(rel, "deploy/") {
			continue
		}
		sum := sha256.New()
		if _, err := io.Copy(sum, tr); err != nil {
			return "", err
		}
		sums[rel] = hex.EncodeToString(sum.Sum(nil))
	}
	if len(sums) == 0 {
		return "", fmt.Errorf("the operator source has no %s/", srcDir)
	}
	names := make([]string, 0, len(sums))
	for n := range sums {
		names = append(names, n)
	}
	sort.Strings(names)
	all := sha256.New()
	for _, n := range names {
		fmt.Fprintf(all, "%s %s\n", n, sums[n])
	}
	return hex.EncodeToString(all.Sum(nil))[:16], nil
}

// ---------------------------------------------------------------- the cache

// opdBuilding keeps two deploys of one release from building it twice: the second waits and finds
// it made. A build held by anybody is not thrown out.
var opdBuilding = struct {
	sync.Mutex
	locks map[string]*sync.Mutex
	held  map[string]int
}{locks: map[string]*sync.Mutex{}, held: map[string]int{}}

func opdBuildHold(key string) (release func()) {
	opdBuilding.Lock()
	opdBuilding.held[key]++
	opdBuilding.Unlock()
	return func() {
		opdBuilding.Lock()
		if opdBuilding.held[key]--; opdBuilding.held[key] <= 0 {
			delete(opdBuilding.held, key)
		}
		opdBuilding.Unlock()
	}
}

func opdBuildLock(key string) *sync.Mutex {
	opdBuilding.Lock()
	defer opdBuilding.Unlock()
	l := opdBuilding.locks[key]
	if l == nil {
		l = &sync.Mutex{}
		opdBuilding.locks[key] = l
	}
	return l
}

// opdBuildCached finds a finished build and marks it as used now. meta.json is written last, so a
// directory without one is a build that was cut short.
func opdBuildCached(root, key string) *opdBuild {
	dir := filepath.Join(root, key)
	raw, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		return nil
	}
	b := &opdBuild{Dir: dir, Cached: true}
	if json.Unmarshal(raw, &b.Meta) != nil {
		return nil
	}
	for _, f := range []string{"bin.tar.gz", "src.tar.gz"} {
		if st, err := os.Stat(filepath.Join(dir, f)); err != nil || st.Size() == 0 {
			return nil
		}
	}
	now := time.Now()
	os.Chtimes(filepath.Join(dir, "meta.json"), now, now)
	return b
}

type opdBuildEntry struct {
	Key  string
	Size int64
	Used time.Time
}

// opdBuildsToDrop says which builds go: the ones used longest ago, until both bounds hold. A held
// one stays, and so does the newest, however large.
func opdBuildsToDrop(all []opdBuildEntry, held map[string]int, maxN int, maxBytes int64) []string {
	list := append([]opdBuildEntry(nil), all...)
	sort.Slice(list, func(i, j int) bool { return list[i].Used.After(list[j].Used) })
	var drop []string
	n, size := 0, int64(0)
	for i, e := range list {
		if i == 0 || held[e.Key] > 0 || (n < maxN && size+e.Size <= maxBytes) {
			n++
			size += e.Size
			continue
		}
		drop = append(drop, e.Key)
	}
	return drop
}

// opdBuildsPrune applies the bounds, and removes what a build cut short by a restart left behind.
func opdBuildsPrune(root string) {
	dirs, _ := os.ReadDir(root)
	var all []opdBuildEntry
	for _, d := range dirs {
		dir := filepath.Join(root, d.Name())
		st, err := os.Stat(filepath.Join(dir, "meta.json"))
		if err != nil {
			// Being written, or abandoned: no build takes a day.
			if fi, err := d.Info(); err == nil && time.Since(fi.ModTime()) > 24*time.Hour {
				os.RemoveAll(dir)
			}
			continue
		}
		e := opdBuildEntry{Key: d.Name(), Used: st.ModTime()}
		files, _ := os.ReadDir(dir)
		for _, f := range files {
			if fi, err := f.Info(); err == nil {
				e.Size += fi.Size()
			}
		}
		all = append(all, e)
	}
	opdBuilding.Lock()
	defer opdBuilding.Unlock()
	for _, k := range opdBuildsToDrop(all, opdBuilding.held, opdBuildKeepMax, opdBuildKeepBytes) {
		os.RemoveAll(filepath.Join(root, k))
	}
}

// ---------------------------------------------------------------- building

// opdBuildFor returns the operator's debug build, from the cache when it holds it. release lets the
// cache drop it again; call it when the files have been read.
func (a *App) opdBuildFor(ctx context.Context, st Stack, tarball []byte, cfg *k3dConfig, pr opdProg) (b *opdBuild, release func(), err error) {
	release = func() {}
	repo, ok := k3dOperatorRepos[cfg.Operator]
	if !ok {
		return nil, release, fmt.Errorf("no source repository for operator %q", cfg.Operator)
	}
	prof, ok := k3dDebugProfiles[cfg.Operator]
	if !ok {
		return nil, release, fmt.Errorf("no debug profile for operator %q", cfg.Operator)
	}
	srcDir := fmt.Sprintf("%s-%s", repo, cfg.OperatorVer) // the tarball's own top directory
	m := opdBuildMeta{Operator: cfg.Operator, Version: cfg.OperatorVer, Arch: k3dDebugGOARCH(), Delve: envOr("DLV_VERSION", "latest")}
	if m.Go, err = k3dDebugGoVersion(tarball, srcDir); err != nil {
		return nil, release, err
	}
	if m.Source, err = opdSourceHash(tarball, srcDir); err != nil {
		return nil, release, err
	}
	key, root := m.key(), opdBuildsDir()
	release = opdBuildHold(key)
	fail := func(err error) (*opdBuild, func(), error) {
		release()
		return nil, func() {}, err
	}
	lock := opdBuildLock(key)
	if !lock.TryLock() {
		pr.logln("the same build is being made for another cluster: waiting for it")
		lock.Lock()
	}
	defer lock.Unlock()
	if b := opdBuildCached(root, key); b != nil {
		pr.logln(fmt.Sprintf("debug build of %s %s for linux/%s taken from the cache (made %s)", repo, m.Version, m.Arch,
			time.UnixMilli(b.Meta.Built).UTC().Format("2006-01-02 15:04 UTC")))
		return b, release, nil
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return fail(fmt.Errorf("keep the debug build: %w", err))
	}
	tmp, err := os.MkdirTemp(root, "."+key+"-")
	if err != nil {
		return fail(fmt.Errorf("keep the debug build: %w", err))
	}
	defer os.RemoveAll(tmp)
	started := time.Now()
	if err := a.opdBuildRun(ctx, st, tarball, srcDir, prof, repo, &m, tmp, pr); err != nil {
		return fail(err)
	}
	m.Built, m.Seconds = time.Now().UnixMilli(), int(time.Since(started).Seconds())
	raw, _ := json.MarshalIndent(m, "", "  ")
	if err := os.WriteFile(filepath.Join(tmp, "meta.json"), raw, 0o644); err != nil {
		return fail(err)
	}
	dir := filepath.Join(root, key)
	os.RemoveAll(dir)
	if err := os.Rename(tmp, dir); err != nil {
		return fail(fmt.Errorf("keep the debug build: %w", err))
	}
	os.Chmod(dir, 0o755)
	opdBuildsPrune(root)
	return &opdBuild{Dir: dir, Meta: m}, release, nil
}

// opdBuildRun compiles in a throwaway golang container and writes bin.tar.gz and src.tar.gz to dir.
//
// The builder runs on the *daemon's own* architecture and cross-compiles to the cluster's
// (GOARCH from k8sPlatform), rather than running an emulated builder: a K3D frame can target
// linux/amd64 on an arm64 host, and a Go cross-compile is free while qemu is not. dlv is static, and
// so is every operator but PostgreSQL's, see opdBuildScript. Nothing goes into the pod besides the
// two binaries; the image they run in is the operator's own.
func (a *App) opdBuildRun(ctx context.Context, st Stack, tarball []byte, srcDir string, prof k3dDebugProfile, repo string, m *opdBuildMeta, dir string, pr opdProg) error {
	pr.logln("debug build: " + prof.Pkg + " with go " + m.Go + " → linux/" + m.Arch + " (optimiser off: -gcflags=all=-N -l)")
	eng := a.engCtx(ctx)
	if err := eng.EnsureImage(ctx, "golang", m.Go, ""); err != nil {
		return fmt.Errorf("pull golang:%s: %w", m.Go, err)
	}
	// Best-effort: a cache volume that cannot be created just means a slower build.
	eng.VolumeCreate(ctx, k3dDebugModCache)
	eng.VolumeCreate(ctx, k3dDebugBuildCache)

	// The builder idles and is driven by Exec, like the io.max helper in blkio.go: a container
	// whose *command* is the build would be restarted by the default restart policy the moment
	// it finished, and its exit code is easier to read from an exec than from a wait.
	cid, err := eng.ContainerCreate(ctx, ContainerSpec{
		Name:      fmt.Sprintf("%s%d", opdBuilderPrefix(st.ID), time.Now().UnixNano()),
		Image:     "golang:" + m.Go,
		Cmd:       []string{"sleep", "3600"},
		NoRestart: true,
		Binds: []string{
			k3dDebugModCache + ":/go/pkg/mod",
			k3dDebugBuildCache + ":/root/.cache/go-build",
		},
	})
	if err != nil {
		return fmt.Errorf("create the build container: %w", err)
	}
	defer eng.ContainerRemove(context.WithoutCancel(ctx), cid)
	if err := eng.ContainerStart(ctx, cid); err != nil {
		return fmt.Errorf("start the build container: %w", err)
	}
	buildDir := k3dDebugBuildDir(m.Operator)
	parent := buildDir[:strings.LastIndex(buildDir, "/")]
	if res, err := eng.Exec(ctx, cid, []string{"mkdir", "-p", parent}, nil); err != nil {
		return err
	} else if res.Code != 0 {
		return fmt.Errorf("mkdir %s: %s", parent, strings.TrimSpace(res.Stderr))
	}
	if err := eng.PutArchive(ctx, cid, parent, tarball); err != nil {
		return fmt.Errorf("copy the operator source into the build container: %w", err)
	}
	started := time.Now()
	res, err := eng.Exec(ctx, cid, []string{"sh", "-c", opdBuildScript}, []string{
		"SRC=" + parent + "/" + srcDir,
		"DST=" + buildDir,
		"OUT=" + k3dDebugPodMount,
		"DEPS=" + opdDepOut,
		"BIN=" + repo,
		"PKG=" + prof.Pkg,
		"CGO=" + map[bool]string{true: "1", false: "0"}[prof.CGO],
		"DLV=" + m.Delve,
		"GOOS=linux", "GOARCH=" + m.Arch,
	})
	if err != nil {
		return fmt.Errorf("run the debug build: %w", err)
	}
	if res.Code != 0 {
		return fmt.Errorf("the debug build failed: %s", k3dDebugTail(res.Stderr+res.Stdout))
	}
	m.Says, m.Deps = opdBuildSays(res.Stdout)
	pr.logln("debug build finished in " + time.Since(started).Round(time.Second).String() + ": " + m.Says)
	if m.Deps == 0 {
		pr.logln("the source of the operator's dependencies could not be gathered: their frames will have no source")
	}

	// The binaries' archive has a single top-level entry, the basename of OUT, which is also the
	// basename of k3dDebugNodeDir: that is what lets it unpack straight into /opt on each node.
	n, err := opdSpool(ctx, eng, cid, k3dDebugPodMount, filepath.Join(dir, "bin.tar.gz"))
	if err != nil {
		return fmt.Errorf("read the debug binaries out of the build container: %w", err)
	}
	s, err := opdSpool(ctx, eng, cid, opdDepOut, filepath.Join(dir, "src.tar.gz"))
	if err != nil {
		return fmt.Errorf("read the dependencies' source out of the build container: %w", err)
	}
	pr.logln(fmt.Sprintf("debug binaries: %s and dlv (%d MiB); source of %d dependency files (%d MiB)", repo, n>>20, m.Deps, s>>20))
	return nil
}

// opdBuilderPrefix names the build containers of a stack: torn down with it like any other.
func opdBuilderPrefix(stackID int64) string { return stackContainerPrefix(stackID) + "dlvbuild-" }

// opdSpool writes a path of a container to a file as a compressed tar and returns its size before.
func opdSpool(ctx context.Context, eng Engine, cid, path, file string) (int64, error) {
	rc, err := eng.GetArchiveStream(ctx, cid, path)
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	f, err := os.Create(file)
	if err != nil {
		return 0, err
	}
	zw, _ := gzip.NewWriterLevel(f, gzip.BestSpeed)
	n, err := io.Copy(zw, rc)
	return n, errors.Join(err, zw.Close(), f.Close())
}

// opdBuildSays splits what the script printed: the line about Delve, and the count of dependency files.
func opdBuildSays(out string) (says string, deps int) {
	for _, ln := range strings.Split(out, "\n") {
		ln = strings.TrimSpace(ln)
		if n, ok := strings.CutPrefix(ln, "deps "); ok {
			fmt.Sscan(n, &deps)
		} else if strings.HasPrefix(ln, "dlv ") {
			says = ln
		}
	}
	return says, deps
}

// opdBuildScript builds both binaries into $OUT and gathers the source of what the operator was
// built from in $DEPS/{mod,std}.
//
// dlv is always static (CGO_ENABLED=0); the operator takes the profile's setting, because one of
// the four does not compile without cgo. A cgo build for an architecture other than the builder's
// needs that architecture's C toolchain, which is what the apt-get is for: the same one the
// operator's own Dockerfile installs, and skipped entirely in the usual case where the cluster and
// the daemon are the same architecture.
//
// dlv is built rather than `go install`ed because GOBIN's interaction with a cross-compile is not
// worth relying on: `go build -o` puts the binary exactly where it is told, whatever GOARCH says.
// For the same reason the version reported at the end comes from the module graph and not from
// running the binary: on an arm64 daemon building for an amd64 cluster it would not run here.
// It is built with the operator's toolchain, unless the Delve release wants a newer Go than the operator
// was made for: then Go fetches that one, for Delve alone (the golang image switches this off by
// default). Delve reads programs of older Go releases, and --check-go-version=false at run time covers
// the ones it no longer lists.
//
// The dependencies' files are the ones the build used, by `go list -deps` with the build's own
// GOARCH and cgo setting: no tests, no other platforms, no unused packages. Assembly comes along
// because every goroutine's stack ends in it. Failing there does not fail the build.
const opdBuildScript = `set -e
mkdir -p "$OUT"
mv "$SRC" "$DST"
cd "$DST"
if [ "$CGO" = "1" ] && [ "$GOARCH" != "$(go env GOHOSTARCH)" ]; then
  case "$GOARCH" in
    amd64) cross=gcc-x86-64-linux-gnu; CC=x86_64-linux-gnu-gcc ;;
    arm64) cross=gcc-aarch64-linux-gnu; CC=aarch64-linux-gnu-gcc ;;
    *) echo "no cross C toolchain for GOARCH=$GOARCH" >&2; exit 1 ;;
  esac
  export CC
  apt-get update -qq && apt-get install -y -qq --no-install-recommends "$cross"
fi
CGO_ENABLED=$CGO go build -gcflags="all=-N -l" -o "$OUT/$BIN" "$PKG"
` + opdDepScript + `
mkdir -p /tmp/dlvbuild
cd /tmp/dlvbuild
export GOTOOLCHAIN=auto
go mod init dbcanvas-dlv >/dev/null
go get github.com/go-delve/delve/cmd/dlv@$DLV
CGO_ENABLED=0 go build -o "$OUT/dlv" github.com/go-delve/delve/cmd/dlv
echo "dlv $(go list -m -f '{{.Version}}' github.com/go-delve/delve)"
`

// opdDepScript runs in the operator's source. Env: DEPS, PKG, CGO.
const opdDepScript = `mkdir -p "$DEPS/mod" "$DEPS/std"
deps() {
  t=$(mktemp -d) &&
  CGO_ENABLED=$CGO go list -deps -f '{{$d := .Dir}}{{range .GoFiles}}{{$d}}/{{.}}
{{end}}{{range .CgoFiles}}{{$d}}/{{.}}
{{end}}{{range .SFiles}}{{$d}}/{{.}}
{{end}}' "$PKG" > "$t/all" &&
  root="$(go env GOROOT)/src/" && mod="$(go env GOMODCACHE)/" &&
  awk -v p="$root" 'index($0, p) == 1 { print substr($0, length(p) + 1) }' "$t/all" > "$t/std" &&
  awk -v p="$mod" -v q="$root" 'index($0, p) == 1 && index($0, q) != 1 { print substr($0, length(p) + 1) }' "$t/all" > "$t/mod" &&
  [ -s "$t/std" ] && [ -s "$t/mod" ] &&
  tar -C "$root" -cf - -T "$t/std" | tar -C "$DEPS/std" -xf - &&
  tar -C "$mod" -cf - -T "$t/mod" | tar -C "$DEPS/mod" -xf - &&
  chmod -R u+rwX,go+rX "$DEPS" &&
  echo "deps $(cat "$t/std" "$t/mod" | wc -l)"
}
deps || echo "the dependencies' source could not be gathered" >&2
`

// ---------------------------------------------------------------- the drop

// opdMakeNode is one node of a cluster, as the engine knows it.
type opdMakeNode struct {
	Name string
	ID   string
}

func opdPut(ctx context.Context, eng Engine, cid, dir string, open func() (io.ReadCloser, error)) error {
	// The k3s image is busybox, but mkdir is there, and /opt does not exist in it.
	if res, err := eng.Exec(ctx, cid, []string{"mkdir", "-p", dir}, nil); err != nil {
		return err
	} else if res.Code != 0 {
		return errors.New(strings.TrimSpace(res.Stderr))
	}
	rc, err := open()
	if err != nil {
		return err
	}
	defer rc.Close()
	return eng.PutArchiveStream(ctx, cid, dir, rc)
}

// opdDropBinaries unpacks the binaries into /opt on every node of the cluster.
//
// Every node, not just the one the operator happens to be scheduled on: a hostPath the node does
// not have leaves the pod stuck in ContainerCreating, and 150 MB per node is cheap next to pinning
// the operator to the server with a nodeSelector it would not otherwise have.
func (a *App) opdDropBinaries(ctx context.Context, b *opdBuild, nodes []opdMakeNode, pr opdProg) error {
	parent := k3dDebugNodeDir[:strings.LastIndex(k3dDebugNodeDir, "/")]
	for _, n := range nodes {
		if err := opdPut(ctx, a.engCtx(ctx), n.ID, parent, b.Bin); err != nil {
			return fmt.Errorf("copy the debug binaries to %s: %w", n.Name, err)
		}
	}
	pr.logln(fmt.Sprintf("debug binaries in %s on all %d node(s)", k3dDebugNodeDir, len(nodes)))
	return nil
}

// opdDropSources unpacks the dependencies' source on the server node, where the page reads it.
// Never fatal: without it those frames show no source, and everything else works.
func (a *App) opdDropSources(ctx context.Context, b *opdBuild, serverID string, pr opdProg) bool {
	if b.Meta.Deps == 0 {
		return false
	}
	if err := opdPut(ctx, a.engCtx(ctx), serverID, k3dDebugNodeDir, b.Src); err != nil {
		pr.logln("the dependencies' source was not copied to the node: " + err.Error())
		return false
	}
	pr.logln(fmt.Sprintf("source of the operator's dependencies in %s on the first node (%d files)", opdDepDir, b.Meta.Deps))
	return true
}

// opdRemoveBuilders removes build containers a stopped DBCanvas left behind for a stack.
func (a *App) opdRemoveBuilders(ctx context.Context, stackID int64) {
	eng := a.engCtx(ctx)
	ids, err := eng.ContainersByNamePrefix(ctx, opdBuilderPrefix(stackID))
	if err != nil {
		return
	}
	for _, id := range ids {
		log.Printf("stack %d: removing a debug build container left by the last run", stackID)
		eng.ContainerRemove(ctx, id)
	}
}

// ---------------------------------------------------------------- reading the dependencies

const (
	opdDepModPrefix = "/go/pkg/mod/"
	opdDepStdPrefix = "/usr/local/go/src/"
)

// opdDepRel turns a compiled path into the name of a dependency's or the standard library's file:
// "mod:sigs.k8s.io/controller-runtime@v0.23.1/pkg/…" or "std:runtime/proc.go". ok is false for the
// operator's own files and for what has no file (Go's generated code).
func opdDepRel(compiled string) (rel string, ok bool) {
	p := strings.TrimSpace(compiled)
	kind := ""
	if r, is := strings.CutPrefix(p, opdDepStdPrefix); is {
		kind, p = "std:", r
	} else if r, is := strings.CutPrefix(p, opdDepModPrefix); is {
		kind, p = "mod:", r
		// A toolchain Go fetched for itself lives in the module cache, standard library and all.
		if t, is := strings.CutPrefix(p, "golang.org/toolchain@"); is {
			if _, r, is := strings.Cut(t, "/src/"); is {
				kind, p = "std:", r
			}
		}
	}
	if kind == "" {
		return "", false
	}
	if _, err := k3dDebugCleanRel(p); err != nil {
		return "", false
	}
	return kind + p, true
}

// opdDepNodePath is where the server node holds a file opdDepRel named.
func opdDepNodePath(rel string) (string, error) {
	kind, p, ok := strings.Cut(rel, ":")
	if !ok || (kind != "mod" && kind != "std") {
		return "", fmt.Errorf("%q is not a dependency's file", rel)
	}
	p, err := k3dDebugCleanRel(p)
	if err != nil {
		return "", err
	}
	return opdDepDir + "/" + kind + "/" + p, nil
}

// errOpdNoDeps is a cluster whose debug build brought no dependency source.
var errOpdNoDeps = errors.New("the source of the operator's dependencies is not on this cluster: it was made debuggable by an older DBCanvas. " +
	"Make debuggable adds it without restarting the operator")

// opdDepRead reads one of those files from the cluster's server node.
func (a *App) opdDepRead(ctx context.Context, t k3dDebugTarget, rel string) (string, error) {
	full, err := opdDepNodePath(rel)
	if err != nil {
		return "", err
	}
	if t.Status != "listening" {
		return "", errors.New("the source of the operator's dependencies is not on this cluster. Make debuggable puts it there")
	}
	res, err := a.engCtx(ctx).Exec(ctx, t.ServerID, []string{"sh", "-c",
		fmt.Sprintf("[ -d %s ] || exit 3; [ -f %s ] || exit 4; head -c %d %s", opdDepDir, shellQuote(full), k3dDebugSourceMax, shellQuote(full))}, nil)
	switch {
	case err != nil:
		return "", fmt.Errorf("read %s: %w", rel, err)
	case res.Code == 3:
		return "", errOpdNoDeps
	case res.Code == 4:
		return "", fmt.Errorf("%s was not part of this build", rel)
	case res.Code != 0:
		return "", fmt.Errorf("read %s: %s", rel, strings.TrimSpace(res.Stderr))
	}
	return res.Stdout, nil
}
