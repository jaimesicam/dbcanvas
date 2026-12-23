package main

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// opdsrcapi.go: the operator's source over HTTP, and how it gets here: off the cluster's node as one
// tar, from a Repository, or from GitHub for a release nobody runs.

// opdSrcDepRoot is where a cluster's node holds the source of the operator's dependencies: mod/ and
// std/ beneath it, named as in the module cache and in GOROOT/src.
const opdSrcDepRoot = k3dDebugNodeDir + "/src"

type opdSrcSlot struct {
	done chan struct{}
	ix   *opdSourceIndex
	err  error
	used time.Time
}

// opdSrcCache holds the parsed releases, a few megabytes each: the ones used last.
var opdSrcCache = struct {
	sync.Mutex
	m map[string]*opdSrcSlot
}{m: map[string]*opdSrcSlot{}}

const opdSrcKeep = 12

func opdSrcOnce(ctx context.Context, key string, build func(ctx context.Context) (*opdSourceIndex, error)) (*opdSourceIndex, error) {
	c := &opdSrcCache
	c.Lock()
	s := c.m[key]
	if s == nil {
		s = &opdSrcSlot{done: make(chan struct{})}
		c.m[key] = s
		// It goes on when the one who asked first has left: somebody else may wait for it.
		go func() {
			bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 4*time.Minute)
			defer cancel()
			ix, err := func() (ix *opdSourceIndex, err error) {
				defer func() {
					if e := recover(); e != nil {
						err = fmt.Errorf("read the operator's source: %v", e)
					}
				}()
				return build(bctx)
			}()
			c.Lock()
			s.ix, s.err = ix, err
			if err != nil && c.m[key] == s {
				delete(c.m, key) // the next one tries again
			}
			for len(c.m) > opdSrcKeep {
				old := ""
				for k, x := range c.m {
					if k != key && x.ix != nil && (old == "" || x.used.Before(c.m[old].used)) {
						old = k
					}
				}
				if old == "" {
					break
				}
				delete(c.m, old)
			}
			c.Unlock()
			close(s.done)
		}()
	}
	s.used = time.Now()
	c.Unlock()
	select {
	case <-s.done:
		return s.ix, s.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func opdSrcHeld(key string) *opdSourceIndex {
	opdSrcCache.Lock()
	defer opdSrcCache.Unlock()
	if s := opdSrcCache.m[key]; s != nil && s.ix != nil {
		s.used = time.Now()
		return s.ix
	}
	return nil
}

var errOpdNoSource = errors.New("the source of this operator is not on the cluster")

// opdSources returns the index of a target's operator source (parsed once, kept in memory).
func (a *App) opdSources(ctx context.Context, t k3dDebugTarget) (*opdSourceIndex, error) {
	if t.SrcDir == "" || t.ServerID == "" {
		return nil, errOpdNoSource
	}
	key := strings.Join([]string{t.key(), t.ServerID, t.SrcDir, t.OperatorVer}, "|")
	return opdSrcOnce(ctx, key, func(ctx context.Context) (*opdSourceIndex, error) {
		files, err := a.opdSrcFetch(ctx, t.ServerID, t.SrcDir)
		if err != nil {
			return nil, fmt.Errorf("read the operator's source: %w", err)
		}
		ix, err := opdParseSources(t.Operator, t.OperatorVer, files)
		if err != nil {
			return nil, fmt.Errorf("read the operator's source in %s: %w", t.SrcDir, err)
		}
		base := context.WithoutCancel(ctx)
		ix.depDir = func(rel string) (map[string]string, error) {
			ctx, cancel := context.WithTimeout(base, 15*time.Second)
			defer cancel()
			dir, err := opdSrcDepPath(rel)
			if err != nil {
				return nil, err
			}
			res, err := a.engCtx(ctx).Exec(ctx, t.ServerID, []string{"sh", "-c", "cd " + shellQuote(dir) +
				" && ls | grep '\\.go$' | grep -vE '(_test|\\.pb)\\.go$|^zz_generated|^types_swagger_doc' | tar -cf - -T -"}, nil)
			if err != nil {
				return nil, err
			}
			if res.Code != 0 {
				return nil, fmt.Errorf("%s", strings.TrimSpace(res.Stderr))
			}
			return opdSrcUntar(strings.NewReader(res.Stdout), false)
		}
		go ix.warmTags()
		return ix, nil
	})
}

// opdSrcDepPath is where the node holds a dependency's file or directory; "mod:" and "std:" alone
// are the two trees.
func opdSrcDepPath(rel string) (string, error) {
	kind, p, ok := strings.Cut(rel, ":")
	if !ok || (kind != "mod" && kind != "std") {
		return "", fmt.Errorf("%q is not a dependency's path", rel)
	}
	if p == "" {
		return opdSrcDepRoot + "/" + kind, nil
	}
	p, err := k3dDebugCleanRel(p)
	if err != nil {
		return "", err
	}
	return opdSrcDepRoot + "/" + kind + "/" + p, nil
}

// opdSrcFetch reads every Go file under a directory of a node, and go.mod, as one tar.
func (a *App) opdSrcFetch(ctx context.Context, node, dir string) (map[string]string, error) {
	res, err := a.engCtx(ctx).Exec(ctx, node, []string{"sh", "-c",
		"cd " + shellQuote(dir) + " && find . -type d -name vendor -prune -o -type f \\( -name '*.go' -o -name go.mod \\) -print | tar -cf - -T -"}, nil)
	if err == nil && res.Code == 0 {
		if files, err := opdSrcUntar(strings.NewReader(res.Stdout), false); err == nil && len(files) > 0 {
			return files, nil
		}
	}
	// A node whose tar takes no list: the directory whole, as the engine gives it.
	rc, aerr := a.engCtx(ctx).GetArchiveStream(ctx, node, dir)
	if aerr != nil {
		if err == nil && strings.TrimSpace(res.Stderr) != "" {
			err = errors.New(strings.TrimSpace(res.Stderr))
		}
		if err == nil {
			err = aerr
		}
		return nil, err
	}
	defer rc.Close()
	return opdSrcUntar(rc, true)
}

// opdSrcUntar keeps the Go files and go.mod; top drops the archive's own first directory.
func opdSrcUntar(r io.Reader, top bool) (map[string]string, error) {
	out := map[string]string{}
	tr := tar.NewReader(r)
	total := int64(0)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		name := strings.TrimPrefix(h.Name, "./")
		if top {
			_, name, _ = strings.Cut(name, "/")
		}
		if h.Typeflag != tar.TypeReg || h.Size > k3dDebugSourceMax || strings.HasPrefix(name, "vendor/") || strings.Contains(name, "/vendor/") ||
			(!strings.HasSuffix(name, ".go") && path.Base(name) != "go.mod") {
			continue
		}
		if total += h.Size; total > 96<<20 {
			return nil, fmt.Errorf("more than 96 MB of source")
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
		out[name] = string(b)
	}
}

// ---------------------------------------------------------------- other releases

type opdSrcVersion struct {
	Version string `json:"version"`
	Have    bool   `json:"have"` // can be read without a download
	Where   string `json:"where"`

	target  *k3dDebugTarget // a cluster that has it on its node
	repoCID string
}

func opdSrcTarball(op, ver string) string {
	return filepath.Join(filepath.Dir(envOr("DB_PATH", "dbcanvas.db")), "opdebug", "src", op+"-"+ver+".tar.gz")
}

// opdSrcVersionOK keeps a version out of paths and addresses it has no business in.
var opdSrcVersionOK = regexp.MustCompile(`^\d+\.\d+\.\d+([.-][\w.]+)?$`)

// opdSrcVersions lists the releases of an operator whose source can be read, oldest first: the
// running clusters', the Repositories', the ones fetched before, and the rest of the catalogue.
func (a *App) opdSrcVersions(op string) []*opdSrcVersion {
	got := map[string]*opdSrcVersion{}
	add := func(v opdSrcVersion) {
		if old := got[v.Version]; opdSrcVersionOK.MatchString(v.Version) && (old == nil || (!old.Have && v.Have)) {
			got[v.Version] = &v
		}
	}
	stacks, _ := a.store.ListStacks()
	for _, s := range stacks {
		st, err := a.store.GetStack(s.ID)
		var doc designDoc
		if err != nil || json.Unmarshal(st.Design, &doc) != nil {
			continue
		}
		for _, f := range doc.Frames {
			if f.Type != "k3d" && f.Type != "kubeadm" {
				continue
			}
			_, dep, err := a.k8sFrameAndServer(st, doc, f.ID)
			var cfg k3dConfig
			if err != nil || json.Unmarshal(dep.Config, &cfg) != nil || cfg.Operator != op || cfg.OperatorSrc == "" {
				continue
			}
			add(opdSrcVersion{Version: cfg.OperatorVer, Have: true, Where: "on the cluster " + st.Name + " · " + orDefault(f.Label, f.ID),
				target: &k3dDebugTarget{StackID: st.ID, FrameID: f.ID, Operator: op, OperatorVer: cfg.OperatorVer, SrcDir: cfg.OperatorSrc, ServerID: dep.ContainerID}})
		}
		for _, n := range doc.Nodes {
			if n.Type != "repository" {
				continue
			}
			rcfg, rdep, ok := a.repositoryFor(st.ID, n.ID)
			if !ok {
				continue
			}
			for _, o := range rcfg.Contents.Operators {
				if o.Kind == op && o.Error == "" {
					add(opdSrcVersion{Version: o.Version, Have: true, Where: "in the Repository " + orDefault(rcfg.Hostname, n.Label), repoCID: rdep.ContainerID})
				}
			}
		}
	}
	for _, v := range loadOperatorCatalog()[op].Versions {
		e := opdSrcVersion{Version: v, Where: "to download from GitHub"}
		if _, err := os.Stat(opdSrcTarball(op, v)); err == nil {
			e.Have, e.Where = true, "downloaded before"
		}
		add(e)
	}
	out := make([]*opdSrcVersion, 0, len(got))
	for _, v := range got {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return compareVersions(out[i].Version, out[j].Version) < 0 })
	return out
}

// opdRelease is the index of a release by its number, from wherever its source is.
func (a *App) opdRelease(ctx context.Context, op, ver string) (*opdSourceIndex, error) {
	if k3dOperatorRepos[op] == "" {
		return nil, fmt.Errorf("there is no source for the operator %q", op)
	}
	if !opdSrcVersionOK.MatchString(ver) {
		return nil, fmt.Errorf("%q is not a version", ver)
	}
	key := "release|" + op + "|" + ver
	if ix := opdSrcHeld(key); ix != nil {
		return ix, nil
	}
	var at *opdSrcVersion
	for _, v := range a.opdSrcVersions(op) {
		if v.Version == ver {
			at = v
		}
	}
	if at == nil {
		return nil, fmt.Errorf("DBCanvas knows no release %s of this operator", ver)
	}
	if at.target != nil {
		if ix, err := a.opdSources(ctx, *at.target); err == nil {
			return ix, nil
		}
	}
	return opdSrcOnce(ctx, key, func(ctx context.Context) (*opdSourceIndex, error) {
		tgz, err := a.opdSrcRelease(ctx, op, at)
		if err != nil {
			return nil, err
		}
		raw, err := gunzip(tgz)
		if err != nil {
			return nil, fmt.Errorf("unpack the source of %s: %w", ver, err)
		}
		files, err := opdSrcUntar(strings.NewReader(string(raw)), true)
		if err != nil {
			return nil, fmt.Errorf("unpack the source of %s: %w", ver, err)
		}
		return opdParseSources(op, ver, files)
	})
}

func (a *App) opdSrcRelease(ctx context.Context, op string, at *opdSrcVersion) ([]byte, error) {
	kept := opdSrcTarball(op, at.Version)
	if b, err := os.ReadFile(kept); err == nil && len(b) > 0 {
		return b, nil
	}
	if at.repoCID != "" {
		p := fmt.Sprintf("%s/operators/%s/%s/source.tar.gz", repoWWW, op, at.Version)
		if rc, err := a.engCtx(ctx).GetArchiveStream(ctx, at.repoCID, p); err == nil {
			raw, err := io.ReadAll(io.LimitReader(rc, 256<<20))
			rc.Close()
			if tgz, terr := tarFile(raw, "source.tar.gz"); err == nil && terr == nil && len(tgz) > 0 {
				return tgz, nil
			}
		}
	}
	url := fmt.Sprintf(operatorTarballFmt, k3dOperatorRepos[op], at.Version)
	tgz, err := httpGetBytes(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("the source of %s is on none of your clusters, and it could not be downloaded: %w", at.Version, err)
	}
	// Kept, so that it is there without the internet next time. Failing to is no reason to stop.
	if os.MkdirAll(filepath.Dir(kept), 0o755) == nil {
		if tmp, err := os.CreateTemp(filepath.Dir(kept), "get-*"); err == nil {
			_, werr := tmp.Write(tgz)
			if cerr := tmp.Close(); werr != nil || cerr != nil || os.Rename(tmp.Name(), kept) != nil {
				os.Remove(tmp.Name())
			}
		}
	}
	return tgz, nil
}

type opdSrcPiece struct {
	Version string `json:"version"`
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	Text    string `json:"text"`
}

// twin is the function of another release that is this one: by its spec, by its receiver in a
// package that moved, or by a name that is there once. how says which.
func (ix *opdSourceIndex) twin(fn *opdSrcFunc) (got *opdSrcFunc, how string) {
	in := func(p string) string { return strings.TrimPrefix(p, ix.Module) }
	var recv, name []*opdSrcFunc
	for _, o := range ix.named[fn.Name] {
		if o.recv == fn.recv && (o.Pkg == fn.Pkg || (path.Base(o.Pkg) == path.Base(fn.Pkg) && in(o.Pkg) == opdSrcInModule(fn))) {
			return o, "same"
		}
		if o.recv == fn.recv {
			recv = append(recv, o)
		}
		name = append(name, o)
	}
	if len(recv) == 1 {
		return recv[0], "moved"
	}
	for _, o := range recv {
		if path.Base(o.Pkg) == path.Base(fn.Pkg) {
			return o, "moved"
		}
	}
	if len(name) == 1 && fn.recv != "" {
		return name[0], "renamed"
	}
	return nil, ""
}

// opdSrcInModule is a function's package below its module's root.
func opdSrcInModule(fn *opdSrcFunc) string {
	d := path.Dir(fn.File)
	if d == "." {
		return ""
	}
	return "/" + d
}

func (fn *opdSrcFunc) piece(ver string) *opdSrcPiece {
	return &opdSrcPiece{Version: ver, File: fn.File, Line: fn.Line, Text: opdSrcLines(fn.file.src, fn.Line, fn.End)}
}

func opdSrcSame(a, b string) bool {
	flat := func(s string) string {
		l := strings.Split(s, "\n")
		for i := range l {
			l[i] = strings.TrimRight(l[i], " \t\r")
		}
		return strings.Join(l, "\n")
	}
	return flat(a) == flat(b)
}

// ---------------------------------------------------------------- HTTP

type opdSrcReq struct {
	ctx context.Context
	src *k8sSource
	t   k3dDebugTarget
	ix  *opdSourceIndex
}

// opdSrcOf resolves ?src= to its operator's source, or another release's with &version=. With
// &operator= and &version= any source will do. It writes the error itself.
func (a *App) opdSrcOf(w http.ResponseWriter, r *http.Request) (*opdSrcReq, bool) {
	src, ok := a.k8sSource(w, r)
	if !ok {
		return nil, false
	}
	q := &opdSrcReq{ctx: r.Context(), src: src}
	why := ""
	q.t, why = src.debugTarget()
	if _, set := q.ctx.Value(engineKey{}).(Engine); !set && src.StackID != 0 {
		if st, err := a.store.GetStack(src.StackID); err == nil {
			q.ctx = withEngine(q.ctx, a.depEngine(st, src.Dep.NodeID))
		}
	}
	op, ver := orDefault(r.URL.Query().Get("operator"), q.t.Operator), r.URL.Query().Get("version")
	var err error
	switch {
	case ver != "" && (ver != q.t.OperatorVer || op != q.t.Operator || q.t.SrcDir == ""):
		q.ix, err = a.opdRelease(q.ctx, op, ver)
		q.t.SrcDir = ""
	case q.t.SrcDir == "":
		if why == "" {
			why = errOpdNoSource.Error()
		}
		writeErr(w, http.StatusConflict, why)
		return nil, false
	default:
		q.ix, err = a.opdSources(q.ctx, q.t)
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return nil, false
	}
	return q, true
}

// opdSrcExec runs a line in the dependencies' directory of the node.
func (a *App) opdSrcExec(q *opdSrcReq, sh string, limit time.Duration) (string, error) {
	if q.t.SrcDir == "" {
		return "", errors.New("the source of its dependencies is only kept for the release a cluster runs")
	}
	ctx, cancel := context.WithTimeout(q.ctx, limit)
	defer cancel()
	res, err := a.engCtx(ctx).Exec(ctx, q.t.ServerID, []string{"sh", "-c", "cd " + opdSrcDepRoot + " 2>/dev/null || exit 3; " + sh}, nil)
	if ctx.Err() != nil && q.ctx.Err() == nil {
		return "", fmt.Errorf("it took more than %s: look for something longer", limit)
	}
	if err != nil {
		return "", err
	}
	if res.Code == 3 {
		return "", errors.New("the source of the operator's dependencies is not on this cluster. Make debuggable puts it there")
	}
	return res.Stdout, nil
}

func opdSrcIsDep(p string) bool { return strings.HasPrefix(p, "mod:") || strings.HasPrefix(p, "std:") }

// opdSrcDepName turns "./mod/k8s.io/x.go" into "mod:k8s.io/x.go".
func opdSrcDepName(p string) string {
	return strings.Replace(strings.TrimPrefix(p, "./"), "/", ":", 1)
}

func (a *App) handleOpdSourceFiles(w http.ResponseWriter, r *http.Request) {
	q, ok := a.opdSrcOf(w, r)
	if !ok {
		return
	}
	if r.URL.Query().Get("where") == "deps" {
		out, err := a.opdSrcExec(q, "find mod std -type f -name '*.go' ! -name '*_test.go' 2>/dev/null", 20*time.Second)
		if err != nil {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
		files := strings.Fields(out)
		for i, f := range files {
			files[i] = opdSrcDepName(f)
		}
		sort.Strings(files)
		writeJSON(w, http.StatusOK, map[string]any{"files": files})
		return
	}
	start := k3dDebugStartFile[q.ix.Operator]
	if q.ix.files[start] == nil {
		start = q.ix.order[0]
		if l := q.ix.Reconcilers(); len(l) > 0 {
			start = l[0].File
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": q.ix.order, "startFile": start, "operator": q.ix.Operator, "version": q.ix.Version, "buildDir": q.t.BuildDir})
}

func (a *App) handleOpdSourceFile(w http.ResponseWriter, r *http.Request) {
	q, ok := a.opdSrcOf(w, r)
	if !ok {
		return
	}
	p := strings.TrimSpace(r.URL.Query().Get("path"))
	body, own, code, err := a.opdSrcRead(q, p)
	if err != nil {
		writeErr(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": p, "content": body, "own": own, "version": q.ix.Version})
}

func (a *App) opdSrcRead(q *opdSrcReq, p string) (body string, own bool, code int, err error) {
	if opdSrcIsDep(p) {
		if q.t.SrcDir == "" {
			return "", false, http.StatusConflict, errors.New("the source of its dependencies is only kept for the release a cluster runs")
		}
		body, err = a.opdDepRead(q.ctx, q.t, p)
		return body, false, http.StatusConflict, err
	}
	if f := q.ix.files[p]; f != nil {
		return f.src, true, 0, nil
	}
	return "", true, http.StatusNotFound, errOpdNoFile
}

// ---------------------------------------------------------------- search

type opdSrcHit struct {
	Line int    `json:"line"`
	Text string `json:"text"`
	Col  int    `json:"col"` // from 0, in Text
	Len  int    `json:"len"`
	Func string `json:"func,omitempty"`
}

type opdSrcHits struct {
	Path string      `json:"path"`
	Hits []opdSrcHit `json:"hits"`
}

type opdSrcFound struct {
	Files []*opdSrcHits `json:"files"`
	Total int           `json:"total"`
	Cut   bool          `json:"cut"`
}

const opdSrcMaxHits = 500

// opdSrcQuery is what to look for: words in capitals or not, a regular expression as it is written
// ((?i) in front makes it take both). any says that capitals do not matter; pat is it for grep.
func opdSrcQuery(q string, re bool) (rx *regexp.Regexp, any bool, pat string, err error) {
	if !re {
		rx, err = regexp.Compile("(?mi)" + regexp.QuoteMeta(q))
		return rx, true, q, err
	}
	pat, any = strings.CutPrefix(q, "(?i)")
	rx, err = regexp.Compile("(?m)" + q)
	return rx, any, pat, err
}

func opdSrcUTF16(s string) int {
	n := 0
	for _, r := range s {
		if n++; r > 0xffff {
			n++
		}
	}
	return n
}

func opdSrcHitOf(line string, n, from, to int) opdSrcHit {
	line = strings.TrimRight(line, "\r")
	from, to = min(from, len(line)), min(to, len(line))
	if from > 300 { // a long line: what is around the find
		at := from - 100
		line, from, to = "…"+strings.ToValidUTF8(line[at:], ""), from-at+len("…"), to-at+len("…")
	}
	if len(line) > 500 {
		line = strings.ToValidUTF8(line[:500], "") + "…"
		from, to = min(from, len(line)), min(to, len(line))
	}
	return opdSrcHit{Line: n, Text: line, Col: opdSrcUTF16(line[:from]), Len: opdSrcUTF16(line[from:max(from, to)])}
}

// Search looks through the operator's own files, tests last.
func (ix *opdSourceIndex) Search(q string, re bool) (*opdSrcFound, error) {
	rx, _, _, err := opdSrcQuery(q, re)
	if err != nil {
		return nil, err
	}
	out := &opdSrcFound{Files: []*opdSrcHits{}}
	files := make([]*opdSrcFile, 0, len(ix.order))
	for _, test := range []bool{false, true} {
		for _, p := range ix.order {
			if ix.files[p].test == test {
				files = append(files, ix.files[p])
			}
		}
	}
	for _, f := range files {
		var in *opdSrcHits
		line, start := 1, 0 // of the line the last find was in
		last := 0
		for _, m := range rx.FindAllStringIndex(f.src, -1) {
			if m[0] == m[1] {
				continue
			}
			line += strings.Count(f.src[start:m[0]], "\n")
			if i := strings.LastIndexByte(f.src[:m[0]], '\n'); i >= 0 {
				start = i + 1
			}
			if line == last {
				continue // one row a line
			}
			last = line
			out.Total++
			if out.Total > opdSrcMaxHits {
				out.Cut = true
				continue
			}
			if in == nil {
				in = &opdSrcHits{Path: f.path}
				out.Files = append(out.Files, in)
			}
			text, _, _ := strings.Cut(f.src[start:], "\n")
			h := opdSrcHitOf(text, line, m[0]-start, m[1]-start)
			if fn := ix.at(f.path, line); fn != nil {
				h.Func = fn.Spec
			}
			in.Hits = append(in.Hits, h)
		}
	}
	return out, nil
}

// opdSrcSearchDeps runs grep on the node, where the dependencies are.
func (a *App) opdSrcSearchDeps(q *opdSrcReq, text string, re bool, max int) (*opdSrcFound, error) {
	rx, any, pat, err := opdSrcQuery(text, re)
	if err != nil {
		return nil, err
	}
	flags := "-n"
	if any {
		flags += "i"
	}
	if re {
		flags += "E"
	} else {
		flags += "F"
	}
	res, err := a.opdSrcExec(q, fmt.Sprintf("find mod std -type f -name '*.go' ! -name '*_test.go' -print0 2>/dev/null | xargs -0 grep %s -e %s /dev/null 2>/dev/null | head -n %d",
		flags, shellQuote(pat), max+1), 25*time.Second)
	if err != nil {
		return nil, err
	}
	out := &opdSrcFound{Files: []*opdSrcHits{}}
	by := map[string]*opdSrcHits{}
	for _, l := range strings.Split(res, "\n") {
		p := strings.SplitN(l, ":", 3)
		if len(p) != 3 {
			continue
		}
		n, err := strconv.Atoi(p[1])
		if err != nil {
			continue
		}
		if out.Total++; out.Total > max {
			out.Cut = true
			break
		}
		name := opdSrcDepName(p[0])
		in := by[name]
		if in == nil {
			in = &opdSrcHits{Path: name}
			by[name] = in
			out.Files = append(out.Files, in)
		}
		m := rx.FindStringIndex(p[2])
		if m == nil {
			m = []int{0, 0}
		}
		in.Hits = append(in.Hits, opdSrcHitOf(p[2], n, m[0], m[1]))
	}
	return out, nil
}

func (a *App) handleOpdSourceSearch(w http.ResponseWriter, r *http.Request) {
	q, ok := a.opdSrcOf(w, r)
	if !ok {
		return
	}
	text, re := r.URL.Query().Get("q"), r.URL.Query().Get("re") == "1"
	if len(strings.TrimSpace(text)) < 2 {
		writeErr(w, http.StatusBadRequest, "q is what to look for, two characters at least")
		return
	}
	if strings.ContainsAny(text, "\n\r\x00") {
		writeErr(w, http.StatusBadRequest, "look for one line at a time")
		return
	}
	if _, _, _, err := opdSrcQuery(text, re); err != nil {
		writeErr(w, http.StatusBadRequest, "that is not a regular expression: "+strings.TrimPrefix(err.Error(), "error parsing regexp: "))
		return
	}
	var out *opdSrcFound
	var err error
	if r.URL.Query().Get("where") == "deps" {
		out, err = a.opdSrcSearchDeps(q, text, re, opdSrcMaxHits)
	} else {
		out, err = q.ix.Search(text, re)
	}
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// ---------------------------------------------------------------- outline, functions, definition

type opdSrcTypeOut struct {
	Name string `json:"name"`
	Line int    `json:"line"`
	End  int    `json:"end"`
	Kind string `json:"kind"` // struct | interface | func | alias | type
	Doc  string `json:"doc,omitempty"`
}

type opdSrcConst struct {
	Name string `json:"name"`
	Line int    `json:"line"`
	Kind string `json:"kind"` // const | var
}

type opdSrcOutline struct {
	Path    string            `json:"path"`
	Package string            `json:"package"`
	Imports map[string]string `json:"imports"`
	Funcs   []opdFunc         `json:"funcs"`
	Types   []opdSrcTypeOut   `json:"types"`
	Consts  []opdSrcConst     `json:"consts"`
}

// outline lists what a file declares, in its order.
func (ix *opdSourceIndex) outline(f *opdSrcFile) *opdSrcOutline {
	o := &opdSrcOutline{Path: f.path, Imports: map[string]string{}, Funcs: []opdFunc{}, Types: []opdSrcTypeOut{}, Consts: []opdSrcConst{}}
	if f.ast == nil {
		return o
	}
	o.Package = f.ast.Name.Name
	for _, im := range f.ast.Imports {
		p, err := strconv.Unquote(im.Path.Value)
		if err != nil {
			continue
		}
		name := ix.importName(p)
		if im.Name != nil {
			name = im.Name.Name
		}
		if name != "_" && name != "." {
			o.Imports[name] = p
		}
	}
	for _, fn := range f.fns {
		o.Funcs = append(o.Funcs, fn.opdFunc)
	}
	for _, t := range f.pkg.types {
		if t.file == f {
			o.Types = append(o.Types, opdSrcTypeOut{Name: t.name, Line: f.line(t.spec.Pos()), End: f.line(t.spec.End()), Kind: opdSrcKindOf(t.spec), Doc: t.doc})
		}
	}
	for _, v := range f.pkg.vals {
		if v.file == f {
			k := "var"
			if v.konst {
				k = "const"
			}
			o.Consts = append(o.Consts, opdSrcConst{Name: v.name, Line: f.line(v.ident.Pos()), Kind: k})
		}
	}
	sort.Slice(o.Types, func(i, j int) bool { return o.Types[i].Line < o.Types[j].Line })
	sort.Slice(o.Consts, func(i, j int) bool {
		return o.Consts[i].Line < o.Consts[j].Line || (o.Consts[i].Line == o.Consts[j].Line && o.Consts[i].Name < o.Consts[j].Name)
	})
	return o
}

// lone parses a file that is not in the index: a test, or a dependency's generated file.
func (ix *opdSourceIndex) lone(p, src string) *opdSrcFile {
	f := &opdSrcFile{path: p, src: src}
	f.parse()
	if f.ast == nil {
		return f
	}
	ipath := ix.Module + "/" + path.Dir(p)
	if opdSrcIsDep(p) {
		ipath = ix.depImport(path.Dir(p))
	}
	newOpdSrcPkg(ipath, f.ast.Name.Name, !opdSrcIsDep(p)).add(f)
	for _, fn := range f.fns {
		fn.Spec = path.Base(ipath) + "." + opdSrcTail(fn)
	}
	return f
}

func (a *App) handleOpdSourceOutline(w http.ResponseWriter, r *http.Request) {
	q, ok := a.opdSrcOf(w, r)
	if !ok {
		return
	}
	p := strings.TrimSpace(r.URL.Query().Get("path"))
	f := q.ix.fileOf(p)
	if f == nil || f.ast == nil {
		body, _, code, err := a.opdSrcRead(q, p)
		if err != nil {
			writeErr(w, code, err.Error())
			return
		}
		f = q.ix.lone(p, body)
	}
	writeJSON(w, http.StatusOK, q.ix.outline(f))
}

// Funcs finds functions by a piece of their name, the best first: the name itself, its start, the
// capitals of its words (rPV), anywhere in it. "pxc.deploy" and "users.go" narrow by package and file.
func (ix *opdSourceIndex) Funcs(q string, max int) []opdFunc {
	q = strings.TrimSpace(q)
	out := []opdFunc{}
	if q == "" {
		return append(out, ix.Reconcilers()...)
	}
	low := strings.ToLower(q)
	type hit struct {
		fn    *opdSrcFunc
		score int
	}
	var hits []hit
	for _, fn := range ix.funcs {
		name, spec := strings.ToLower(fn.Name), strings.ToLower(fn.Spec)
		s := 0
		switch {
		case fn.Name == q:
			s = 100
		case name == low:
			s = 95
		case strings.HasPrefix(name, low):
			s = 80
		case opdSrcHumps(fn.Name, q):
			s = 70
		case strings.Contains(name, low):
			s = 60
		case strings.Contains(spec, low):
			s = 45
		case strings.Contains(strings.NewReplacer("(*", "", ")", "").Replace(spec), low):
			s = 44
		case strings.Contains(strings.ToLower(fn.File), low):
			s = 20
		default:
			ok := strings.Contains(q, " ") || strings.Contains(q, ".")
			for _, w := range strings.FieldsFunc(low, func(r rune) bool { return r == ' ' || r == '.' }) {
				ok = ok && (strings.Contains(spec, w) || strings.Contains(strings.ToLower(fn.File), w))
			}
			if !ok {
				continue
			}
			s = 40
		}
		if fn.recv != "" {
			s++
		}
		if strings.Contains(fn.File, "controller") {
			s += 2
		}
		if strings.Contains(path.Base(fn.File), "generated") || strings.Contains(fn.File, "versionserviceclient") {
			s -= 30
		}
		hits = append(hits, hit{fn, s*64 - min(63, len(fn.Name))})
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	for _, h := range hits[:min(len(hits), max)] {
		out = append(out, h.fn.opdFunc)
	}
	return out
}

// opdSrcHumps matches "rPV" and "recPersVol" against reconcilePersistentVolumes.
func opdSrcHumps(name, q string) bool {
	if len(q) < 2 || strings.IndexFunc(q[1:], unicode.IsUpper) < 0 {
		return false
	}
	i := 0
	for _, part := range opdSrcHump.FindAllString(q, -1) {
		if i == 0 {
			if !strings.HasPrefix(strings.ToLower(name), strings.ToLower(part)) {
				return false
			}
			i = len(part)
			continue
		}
		j := strings.Index(name[i:], part)
		if j < 0 {
			return false
		}
		i += j + len(part)
	}
	return i > 0
}

var opdSrcHump = regexp.MustCompile(`^[a-z0-9_]+|[A-Z][a-z0-9_]*`)

func (a *App) handleOpdSourceFuncs(w http.ResponseWriter, r *http.Request) {
	if q, ok := a.opdSrcOf(w, r); ok {
		writeJSON(w, http.StatusOK, map[string]any{"funcs": q.ix.Funcs(r.URL.Query().Get("q"), 60)})
	}
}

func (a *App) handleOpdSourceDef(w http.ResponseWriter, r *http.Request) {
	q, ok := a.opdSrcOf(w, r)
	if !ok {
		return
	}
	line, err1 := strconv.Atoi(r.URL.Query().Get("line"))
	col, err2 := strconv.Atoi(orDefault(r.URL.Query().Get("col"), "0"))
	if err1 != nil || err2 != nil || line < 1 || col < 0 {
		writeErr(w, http.StatusBadRequest, "line counts from 1 and col from 0")
		return
	}
	defs, why, err := q.ix.Def(strings.TrimSpace(r.URL.Query().Get("path")), line, col)
	if errors.Is(err, errOpdNoFile) {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		why = "There is no name at that place."
	}
	if defs == nil {
		defs = []opdDef{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"defs": defs, "why": why})
}

func (a *App) handleOpdSourceCallers(w http.ResponseWriter, r *http.Request) {
	q, ok := a.opdSrcOf(w, r)
	if !ok {
		return
	}
	spec := strings.TrimSpace(r.URL.Query().Get("func"))
	callers, calls, fn := q.ix.Callers(spec)
	if fn == nil {
		writeErr(w, http.StatusNotFound, "there is no function "+strconv.Quote(spec)+" in the operator's source")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"func": fn, "callers": callers, "calls": calls})
}

// ---------------------------------------------------------------- from a log line, versions

func (a *App) handleOpdSourceFromLog(w http.ResponseWriter, r *http.Request) {
	var in struct{ Src, Line, Version, Operator string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil || strings.TrimSpace(in.Line) == "" {
		writeErr(w, http.StatusBadRequest, "line is the line of the log to look for")
		return
	}
	// The source may come in the body, as the rest does.
	v := r.URL.Query()
	for k, s := range map[string]string{"src": in.Src, "version": in.Version, "operator": in.Operator} {
		if v.Get(k) == "" && s != "" {
			v.Set(k, s)
		}
	}
	r.URL.RawQuery = v.Encode()
	q, ok := a.opdSrcOf(w, r)
	if !ok {
		return
	}
	found, read := q.ix.FromLog(in.Line)
	note := ""
	if len(found) == 0 || found[0].Kind == "text" || (found[0].Kind == "wrapped" && !read.bare) {
		// Its own message is not the operator's: a library wrote it.
		if read.Caller != "" && q.t.SrcDir != "" {
			if lib := a.opdSrcCallerDeps(q, read.Caller); len(lib) > 0 {
				found, note = append(lib, found...), lib[0].Says
			}
		}
		if note == "" && len(read.Msg) >= 8 && q.t.SrcDir != "" {
			if lib, err := a.opdSrcSearchDeps(q, `"`+strings.Trim(strconv.Quote(read.Msg), `"`)+`"`, false, 6); err == nil {
				for _, f := range lib.Files {
					for _, h := range f.Hits {
						if note == "" {
							note = opdSrcLibraryNote(f.Path)
						}
						m := opdLogMatch{File: f.Path, Line: h.Line, Text: strings.TrimSpace(h.Text), Score: 40, Kind: "library", Says: opdSrcLibraryNote(f.Path)}
						if fn := q.ix.at(f.Path, h.Line); fn != nil {
							m.Func = fn.Spec
						}
						found = append(found, m)
					}
				}
			}
		}
	}
	if len(found) == 0 {
		found = []opdLogMatch{}
		note = "This text is not in the operator's source as it stands. It may come from a library, or be put together as it runs."
	}
	out := map[string]any{"matches": found, "pass": nil, "message": k8sMaskLine(read.Msg), "error": k8sMaskLine(read.Err),
		"reconcileID": read.RID, "note": note, "version": q.ix.Version}
	if read.RID != "" {
		if id := a.opdSrcPass(q.src, read.RID); id != "" {
			out["pass"] = id
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// opdSrcPass is the pass a reconcileID belongs to, watched now or kept.
func (a *App) opdSrcPass(src *k8sSource, rid string) string {
	if wa, err := a.opdWatcherFor(src); err == nil && wa != nil {
		if p := wa.Pass(rid); p != nil {
			return p.ID
		}
	}
	for _, p := range a.opdKeptPasses(src.ID) {
		if p.ReconcileID == rid {
			return p.ID
		}
	}
	return ""
}

func (a *App) handleOpdSourceVersions(w http.ResponseWriter, r *http.Request) {
	src, ok := a.k8sSource(w, r)
	if !ok {
		return
	}
	t, why := src.debugTarget()
	op := orDefault(r.URL.Query().Get("operator"), t.Operator)
	if k3dOperatorRepos[op] == "" {
		writeErr(w, http.StatusConflict, orDefault(why, "there is no source to compare for this operator"))
		return
	}
	list := a.opdSrcVersions(op)
	for _, v := range list {
		if v.Version == t.OperatorVer {
			v.Have, v.Where = true, "running here"
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"operator": op, "current": t.OperatorVer, "versions": list})
}

func (a *App) handleOpdSourceOther(w http.ResponseWriter, r *http.Request) {
	ver, spec := strings.TrimSpace(r.URL.Query().Get("version")), strings.TrimSpace(r.URL.Query().Get("func"))
	if ver == "" || spec == "" {
		writeErr(w, http.StatusBadRequest, "version and func say what to compare")
		return
	}
	v := r.URL.Query()
	v.Del("version") // here it is the other side
	r.URL.RawQuery = v.Encode()
	q, ok := a.opdSrcOf(w, r)
	if !ok {
		return
	}
	fn := q.ix.find(spec)
	if fn == nil {
		writeErr(w, http.StatusNotFound, "there is no function "+strconv.Quote(spec)+" in the operator's source")
		return
	}
	other, err := a.opdRelease(q.ctx, q.ix.Operator, ver)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	out := map[string]any{"version": ver, "func": fn.Spec, "a": fn.piece(q.ix.Version), "b": nil, "how": "", "same": false, "diff": nil,
		"changedIn": a.opdSrcChangedIn(q, fn, ver)}
	if o, how := other.twin(fn); o != nil {
		p := o.piece(ver)
		out["b"], out["how"], out["same"] = p, how, opdSrcSame(p.Text, fn.piece("").Text)
		out["diff"] = opdDiffText(p.Text, fn.piece("").Text)
	}
	writeJSON(w, http.StatusOK, out)
}

// opdSrcChangedIn are the releases whose function is not the one of the release before, among those
// that are at hand and the two that are compared.
func (a *App) opdSrcChangedIn(q *opdSrcReq, fn *opdSrcFunc, ver string) []string {
	var list []string
	for _, v := range a.opdSrcVersions(q.ix.Operator) {
		if v.Have || v.Version == ver || v.Version == q.ix.Version {
			list = append(list, v.Version)
		}
	}
	out := []string{}
	was, have := "", false
	for _, v := range list[max(0, len(list)-12):] {
		ix := q.ix
		if v != q.ix.Version {
			var err error
			if ix, err = a.opdRelease(q.ctx, q.ix.Operator, v); err != nil {
				continue
			}
		}
		now := ""
		if o, _ := ix.twin(fn); o != nil {
			now = o.piece("").Text
		}
		if have && !opdSrcSame(was, now) {
			out = append(out, v)
		}
		was, have = now, true
	}
	return out
}

func opdSrcKindOf(t *ast.TypeSpec) string {
	if t.Assign.IsValid() {
		return "alias"
	}
	switch t.Type.(type) {
	case *ast.StructType:
		return "struct"
	case *ast.InterfaceType:
		return "interface"
	case *ast.FuncType:
		return "func"
	}
	return "type"
}
