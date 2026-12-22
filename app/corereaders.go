package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"embed"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	yaml "go.yaml.in/yaml/v3"
)

// corereaders.go — the registry of core readers (spec section 4).
//
// A reader is one question asked of a core: a YAML file that says what it is, and a stand-alone
// gdb Python script that answers it with one `<<DBCANVAS <id>>> {json}` line. They live in
// app/core_readers/<engine>/ and are embedded in the binary. Shared helpers live in
// app/core_readers/_lib/*.py and are inlined into a script where it says `# @@LIB@@` (all of them)
// or `# @@LIB:a,b@@` (those two, in that order), so the script served, staged on a node, or packed
// into the kit is complete on its own: it runs with plain gdb on a machine with no DBCanvas.
//
// Directories whose name starts with `_` are not readers (_lib, _kit, _tools, _corewriter …).

//go:embed all:core_readers
var coreReadersFS embed.FS

// coreReader is one registry entry, as the API serves it.
type coreReader struct {
	ID       string              `json:"id" yaml:"id"`
	Title    string              `json:"title" yaml:"title"`
	Engine   string              `json:"engine" yaml:"engine"`
	Products []string            `json:"products,omitempty" yaml:"products"`
	Needs    string              `json:"needs" yaml:"needs"`
	Cost     string              `json:"cost" yaml:"cost"`
	Versions map[string][]string `json:"versions,omitempty" yaml:"versions"`
	After    []string            `json:"after,omitempty" yaml:"after"`
	View     string              `json:"view,omitempty" yaml:"view"`
	Script   string              `json:"script" yaml:"script"`
	// Optional, for the By hand panel and the Readers list.
	Question string `json:"question,omitempty" yaml:"question"`
	Sample   string `json:"sample,omitempty" yaml:"sample"`
	How      string `json:"how,omitempty" yaml:"how"`
	Absent   string `json:"absent,omitempty" yaml:"absent"`
	// Hidden keeps a reader out of the list, the sets and the kit; it can still be run by id.
	// Only the test fixture any.example uses it.
	Hidden bool `json:"hidden,omitempty" yaml:"hidden"`

	Dir  string `json:"-" yaml:"-"` // the directory under core_readers, e.g. "mysql"
	yml  string // the yaml's path under core_readers
	body string // the script with helpers inlined
}

// coreRegistry is the parsed, validated set of readers.
type coreRegistry struct {
	Readers []*coreReader
	byID    map[string]*coreReader
	libs    map[string]string // _lib/<name>.py by "<name>", <engine>/_<x>.py by "<engine>/_<x>"
	order   []string          // _lib/ORDER: module names in dependency order
	engine  map[string]bool   // modules ORDER marks "engine": not in a bare @@LIB@@
	src     fs.FS             // rooted at core_readers
}

var coreReaderEngines = map[string]bool{"any": true, "mysql": true, "galera": true, "postgres": true, "mongodb": true, "valkey": true}
var coreReaderNeeds = map[string]bool{"debuginfo": true, "symbols": true, "none": true}
var coreReaderCosts = map[string]bool{"seconds": true, "tens": true, "minutes": true}

// coreReaderTimeout is the per-reader budget, by declared cost.
func coreReaderTimeout(cost string) time.Duration {
	switch cost {
	case "seconds":
		return 60 * time.Second
	case "tens":
		return 180 * time.Second
	default:
		return 600 * time.Second
	}
}

// loadCoreRegistry parses every <engine>/<name>.yaml under root (an fs rooted at core_readers).
func loadCoreRegistry(root fs.FS) (*coreRegistry, error) {
	reg := &coreRegistry{byID: map[string]*coreReader{}, libs: map[string]string{}, src: root}
	if libs, err := fs.Glob(root, "_lib/*.py"); err == nil {
		for _, p := range libs {
			b, err := fs.ReadFile(root, p)
			if err != nil {
				return nil, err
			}
			reg.libs[strings.TrimSuffix(path.Base(p), ".py")] = string(b)
		}
	}
	reg.engine = map[string]bool{}
	if b, err := fs.ReadFile(root, "_lib/ORDER"); err == nil {
		reg.order, reg.engine = parseCoreLibOrder(string(b))
	} else {
		// No ORDER (a small test tree): every module, by name, none engine-only.
		for n := range reg.libs {
			reg.order = append(reg.order, n)
		}
		sort.Strings(reg.order)
	}
	// Per-engine helpers: <engine>/_<x>.py, included by name as `# @@LIB:<engine>/_<x>@@`.
	if local, err := fs.Glob(root, "*/_*.py"); err == nil {
		for _, p := range local {
			if strings.HasPrefix(p, "_") {
				continue
			}
			b, err := fs.ReadFile(root, p)
			if err != nil {
				return nil, err
			}
			reg.libs[strings.TrimSuffix(p, ".py")] = string(b)
		}
	}

	tops, err := fs.ReadDir(root, ".")
	if err != nil {
		return nil, err
	}
	var errs []string
	for _, d := range tops {
		if !d.IsDir() || strings.HasPrefix(d.Name(), "_") || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		files, err := fs.ReadDir(root, d.Name())
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			// Only <engine>/<name>.yaml is a reader: not helpers (_x), not tests (test_x, tests/,
			// testdata/ — subdirectories are never walked).
			if f.IsDir() || !(strings.HasSuffix(f.Name(), ".yaml") || strings.HasSuffix(f.Name(), ".yml")) ||
				strings.HasPrefix(f.Name(), "_") || strings.HasPrefix(f.Name(), ".") || strings.HasPrefix(f.Name(), "test") {
				continue
			}
			p := d.Name() + "/" + f.Name()
			b, err := fs.ReadFile(root, p)
			if err != nil {
				return nil, err
			}
			var rd coreReader
			if err := yaml.Unmarshal(b, &rd); err != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", p, err))
				continue
			}
			rd.Dir, rd.yml = d.Name(), p
			if msg := reg.add(&rd, p); msg != "" {
				errs = append(errs, msg)
			}
		}
	}
	if len(errs) > 0 {
		return reg, fmt.Errorf("core readers: %s", strings.Join(errs, "; "))
	}
	sort.Slice(reg.Readers, func(i, j int) bool { return reg.Readers[i].ID < reg.Readers[j].ID })
	return reg, nil
}

func (reg *coreRegistry) add(rd *coreReader, from string) string {
	switch {
	case rd.ID == "":
		return from + ": no id"
	case reg.byID[rd.ID] != nil:
		return fmt.Sprintf("%s: id %q is already used by %s/%s", from, rd.ID, reg.byID[rd.ID].Dir, reg.byID[rd.ID].Script)
	case !coreReaderEngines[rd.Engine]:
		return fmt.Sprintf("%s: unknown engine %q", from, rd.Engine)
	case rd.Script == "" || strings.Contains(rd.Script, "/"):
		return fmt.Sprintf("%s: script must be a file name beside the yaml", from)
	}
	if rd.Needs == "" {
		rd.Needs = "debuginfo"
	}
	if rd.Cost == "" {
		rd.Cost = "tens"
	}
	if !coreReaderNeeds[rd.Needs] {
		return fmt.Sprintf("%s: unknown needs %q", from, rd.Needs)
	}
	if !coreReaderCosts[rd.Cost] {
		return fmt.Sprintf("%s: unknown cost %q", from, rd.Cost)
	}
	raw, err := fs.ReadFile(reg.src, rd.Dir+"/"+rd.Script)
	if err != nil {
		return fmt.Sprintf("%s: script %s: %v", from, rd.Script, err)
	}
	if strings.HasPrefix(rd.Script, "_") || strings.HasPrefix(rd.Script, "test") {
		return fmt.Sprintf("%s: script %s is a helper or a test, not a reader", from, rd.Script)
	}
	body, err := inlineCoreLibs(string(raw), reg.libs, reg.order, reg.engine)
	if err != nil {
		return fmt.Sprintf("%s: %v", from, err)
	}
	rd.body = body
	reg.byID[rd.ID] = rd
	reg.Readers = append(reg.Readers, rd)
	return ""
}

// validateAfter checks that every `after` names a known reader; returned separately so a typo in
// one reader is reported without dropping the others.
func (reg *coreRegistry) validateAfter() error {
	var bad []string
	for _, rd := range reg.Readers {
		for _, a := range rd.After {
			if reg.byID[a] == nil {
				bad = append(bad, fmt.Sprintf("%s: after %q is not a reader", rd.ID, a))
			}
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("core readers: %s", strings.Join(bad, "; "))
	}
	return nil
}

// The inlining rule is _lib/inline.py's (worker B1's reference implementation), ported exactly:
// `# @@LIB@@` is every module of _lib/ORDER not marked "engine"; `# @@LIB:a,b@@` is the named
// modules plus their `# requires:` lines, transitively; either way emitted in ORDER order, each
// between `# ---- _lib/<name>.py ----` and `# ---- end _lib/<name>.py ----`, joined by newlines.
// One addition: a name with a slash (`galera/_galera`) is an engine directory's own helper file,
// emitted after the _lib modules (inline.py's marker does not accept a slash).
var coreLibMarker = regexp.MustCompile(`(?m)^#\s*@@LIB(?::([A-Za-z0-9_,\s/]+))?@@\s*$`)

var coreLibRequires = regexp.MustCompile(`(?m)^#\s*requires:\s*(.*)$`)

func parseCoreLibOrder(text string) (order []string, engine map[string]bool) {
	engine = map[string]bool{}
	for _, ln := range strings.Split(text, "\n") {
		if k := strings.IndexByte(ln, '#'); k >= 0 {
			ln = ln[:k]
		}
		f := strings.Fields(ln)
		if len(f) == 0 {
			continue
		}
		order = append(order, f[0])
		if len(f) > 1 && f[1] == "engine" {
			engine[f[0]] = true
		}
	}
	return order, engine
}

func coreLibRequiresOf(src string) []string {
	m := coreLibRequires.FindStringSubmatch(src)
	if m == nil {
		return nil
	}
	var out []string
	for _, x := range strings.Split(m[1], ",") {
		x = strings.TrimSpace(x)
		if x != "" && !strings.HasPrefix(x, "(") {
			out = append(out, x)
		}
	}
	return out
}

// coreLibClosure is inline.py's closure(): the names and their requires, in ORDER order, then any
// engine-directory helpers in the order named.
func coreLibClosure(names []string, libs map[string]string, order []string) ([]string, []string) {
	want := map[string]bool{}
	var missing, local []string
	todo := append([]string(nil), names...)
	for len(todo) > 0 {
		n := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if want[n] {
			continue
		}
		src, ok := libs[n]
		if !ok || (!strings.Contains(n, "/") && !containsStr(order, n)) {
			if !containsStr(missing, n) {
				missing = append(missing, n)
			}
			continue
		}
		want[n] = true
		if strings.Contains(n, "/") {
			local = append(local, n)
		}
		todo = append(todo, coreLibRequiresOf(src)...)
	}
	var out []string
	for _, n := range order {
		if want[n] {
			out = append(out, n)
		}
	}
	for i := len(local) - 1; i >= 0; i-- { // popped in reverse: restore the order named
		out = append(out, local[i])
	}
	return out, missing
}

// inlineCoreLibs replaces each marker line with the helpers' text.
func inlineCoreLibs(script string, libs map[string]string, order []string, engine map[string]bool) (string, error) {
	var missing []string
	out := coreLibMarker.ReplaceAllStringFunc(script, func(line string) string {
		m := coreLibMarker.FindStringSubmatch(line)
		var names []string
		if m[1] != "" {
			for _, x := range strings.Split(m[1], ",") {
				if x = strings.TrimSpace(x); x != "" {
					names = append(names, x)
				}
			}
		} else {
			for _, n := range order {
				if !engine[n] {
					names = append(names, n)
				}
			}
		}
		mods, miss := coreLibClosure(names, libs, order)
		missing = append(missing, miss...)
		parts := make([]string, 0, len(mods))
		for _, n := range mods {
			src := "_lib/" + n + ".py"
			if strings.Contains(n, "/") {
				src = n + ".py"
			}
			parts = append(parts, fmt.Sprintf("# ---- %s ----\n%s\n# ---- end %s ----", src, strings.TrimRight(libs[n], "\n"), src))
		}
		return strings.Join(parts, "\n")
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("@@LIB@@ names helpers that do not exist in _lib/ORDER: %s", strings.Join(missing, ", "))
	}
	return out, nil
}

var (
	coreRegOnce sync.Once
	coreReg     *coreRegistry
	coreRegErr  error
)

// coreReaders is the embedded registry, parsed once. An invalid reader is reported (by the API,
// in `errors`) and left out; the others are still served.
func coreReaders() (*coreRegistry, error) {
	coreRegOnce.Do(func() {
		sub, err := fs.Sub(coreReadersFS, "core_readers")
		if err != nil {
			coreRegErr = err
			coreReg = &coreRegistry{byID: map[string]*coreReader{}}
			return
		}
		coreReg, coreRegErr = loadCoreRegistry(sub)
		if coreRegErr == nil {
			coreRegErr = coreReg.validateAfter()
		}
	})
	return coreReg, coreRegErr
}

func (reg *coreRegistry) get(id string) *coreReader { return reg.byID[id] }

// coreEnginesFor maps an analysis target's product to the reader engines that apply to its cores.
// "any" always applies.
func coreEnginesFor(product string) []string {
	switch strings.ToLower(strings.TrimSpace(product)) {
	case "ps", "mysql", "percona-server", "mariadb", "ms":
		return []string{"any", "mysql"}
	case "pxc", "galera", "mariadb-galera":
		return []string{"any", "mysql", "galera"}
	case "pg", "ppg", "postgres", "postgresql":
		return []string{"any", "postgres"}
	case "psmdb", "mongodb", "mongo", "mongod":
		return []string{"any", "mongodb"}
	case "valkey", "redis":
		return []string{"any", "valkey"}
	case "":
		return []string{"any", "mysql"} // today's analysis clients are MySQL-family
	}
	return []string{"any"}
}

// coreEngineOf is the primary engine of a product ("mysql" for pxc: galera is an addition).
func coreEngineOf(product string) string {
	e := coreEnginesFor(product)
	if len(e) > 1 {
		return e[1]
	}
	return "any"
}

// applies reports whether a reader is for a core of this product.
func (rd *coreReader) applies(product string) bool {
	ok := false
	for _, e := range coreEnginesFor(product) {
		if e == rd.Engine {
			ok = true
		}
	}
	if !ok || len(rd.Products) == 0 || product == "" {
		return ok
	}
	p := strings.ToLower(product)
	for _, x := range rd.Products {
		x = strings.TrimSuffix(strings.ToLower(x), "?")
		if x == p || x == "any" || x == "*" {
			return true
		}
	}
	return false
}

// forEngine is every non-hidden reader whose engine is in engines (an explicit engine list: the
// kit for "mysql" takes any + mysql; for "galera" any + mysql + galera).
func (reg *coreRegistry) forEngines(engines []string) []*coreReader {
	want := map[string]bool{}
	for _, e := range engines {
		want[e] = true
	}
	var out []*coreReader
	for _, rd := range reg.Readers {
		if !rd.Hidden && want[rd.Engine] {
			out = append(out, rd)
		}
	}
	return out
}

// orderByAfter sorts readers so each comes after the readers it names in `after` (when they are in
// the list); otherwise by id. A cycle in `after` falls back to id order for its members.
func orderByAfter(rs []*coreReader) []*coreReader {
	in := map[string]*coreReader{}
	for _, r := range rs {
		in[r.ID] = r
	}
	ids := make([]string, 0, len(rs))
	for _, r := range rs {
		ids = append(ids, r.ID)
	}
	sort.Strings(ids)
	done := map[string]bool{}
	visiting := map[string]bool{}
	var out []*coreReader
	var visit func(id string)
	visit = func(id string) {
		if done[id] || visiting[id] {
			return
		}
		visiting[id] = true
		deps := append([]string(nil), in[id].After...)
		sort.Strings(deps)
		for _, d := range deps {
			if in[d] != nil {
				visit(d)
			}
		}
		visiting[id] = false
		done[id] = true
		out = append(out, in[id])
	}
	for _, id := range ids {
		visit(id)
	}
	return out
}

// kitEngines is the engine set a kit for `engine` contains.
func kitEngines(engine string) []string {
	switch engine {
	case "any":
		return []string{"any"}
	case "galera", "pxc":
		return []string{"any", "mysql", "galera"}
	case "":
		return []string{"any", "mysql", "galera", "postgres", "mongodb", "valkey"}
	}
	return []string{"any", engine}
}

// buildCoreKit packs dbcanvas-core-kit-<engine>/: readers/<engine>/<name>.py (helpers inlined) and
// .yaml for every reader of the engine, plus coreKitFiles (read-core.sh, the collector, the core
// writer, README) at the kit's top level.
func (reg *coreRegistry) buildCoreKit(engine string) ([]byte, error) {
	if engine != "" && engine != "pxc" && !coreReaderEngines[engine] {
		return nil, fmt.Errorf("unknown engine %q", engine)
	}
	name := "dbcanvas-core-kit-" + engine
	if engine == "" {
		name = "dbcanvas-core-kit-all"
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	now := time.Now()
	add := func(p string, mode int64, body []byte) error {
		if err := tw.WriteHeader(&tar.Header{Name: name + "/" + p, Mode: mode, Size: int64(len(body)), ModTime: now, Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		_, err := tw.Write(body)
		return err
	}
	var index strings.Builder
	for _, rd := range orderByAfter(reg.forEngines(kitEngines(engine))) {
		// readers/<engine>/<id without the engine>.py: the layout read-core.sh walks, where
		// "<engine>.<file name>" is the reader id again (for --only).
		kp := "readers/" + rd.Dir + "/" + strings.TrimPrefix(rd.ID, rd.Dir+".")
		if err := add(kp+".py", 0o644, []byte(rd.body)); err != nil {
			return nil, err
		}
		if y, err := fs.ReadFile(reg.src, rd.yml); err == nil {
			if err := add(kp+".yaml", 0o644, y); err != nil {
				return nil, err
			}
		}
		fmt.Fprintf(&index, "%s\t%s\t%s\t%s\t%s\n", rd.ID, rd.Engine, rd.Cost, rd.Needs, rd.Title)
	}
	if err := add("readers/INDEX.tsv", 0o644, []byte("# id\tengine\tcost\tneeds\ttitle (in run order)\n"+index.String())); err != nil {
		return nil, err
	}
	if reg.src != nil {
		kit := coreKitFilesFrom(reg.src)
		names := make([]string, 0, len(kit))
		for n := range kit {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, p := range names {
			mode := int64(0o644)
			if strings.HasSuffix(p, ".sh") || strings.HasSuffix(p, ".py") || !strings.Contains(path.Base(p), ".") {
				mode = 0o755
			}
			if strings.HasSuffix(p, "README") || strings.HasSuffix(p, ".md") || strings.HasSuffix(p, ".txt") {
				mode = 0o644
			}
			if err := add(p, mode, kit[p]); err != nil {
				return nil, err
			}
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
