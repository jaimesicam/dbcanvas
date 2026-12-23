package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// opdsrc.go: one operator release's source, parsed with go/parser. There is no toolchain and no
// type checker here: what cannot be known from the text alone is said to be approximate.
//
// The whole tree is read and parsed once. Function bodies are walked for calls and log texts and
// then let go (they are most of the memory); what needs a body again parses that one file.

// opdSourceIndex is one operator release's source, parsed. Build it once per target and version.
type opdSourceIndex struct {
	Operator string
	Version  string
	Module   string
	Built    time.Duration

	files map[string]*opdSrcFile // by path relative to the source
	order []string
	pkgs  map[string]*opdSrcPkg // by import path
	mods  []opdSrcMod           // go.mod, longest path first
	funcs []*opdSrcFunc
	named map[string][]*opdSrcFunc
	texts []*opdLogText
	kinds map[string]string // the resource a Reconcile handles -> its package

	// depDir reads one directory of a dependency ("mod:k8s.io/api@v0.36.1/core/v1", "std:net/http");
	// nil when there are none at hand.
	depDir func(rel string) (map[string]string, error)

	mu    sync.Mutex
	whole []*opdSrcWhole // files parsed with their bodies, last used first
	depMu sync.Mutex
	deps  map[string]*opdSrcDep
	tags  sync.Map // type -> map[string]opdSrcTag
}

// opdFunc is a function as the page and the other parts know it.
type opdFunc struct {
	Spec string `json:"spec"` // as Delve takes it: pxc.(*ReconcilePerconaXtraDBCluster).deploy
	Name string `json:"name"`
	Recv string `json:"recv,omitempty"`
	Pkg  string `json:"pkg"` // import path
	File string `json:"file"`
	Line int    `json:"line"`
	End  int    `json:"end"`
	Doc  string `json:"doc,omitempty"` // first sentence
}

// opdSrcMod is a required module; dir is where it is kept when go.mod replaces it.
type opdSrcMod struct{ path, dir, version string }

type opdSrcFile struct {
	path string // relative, or mod: / std:
	src  string
	pkg  *opdSrcPkg
	fset *token.FileSet
	ast  *ast.File // without bodies
	fns  []*opdSrcFunc
	test bool
}

type opdSrcPkg struct {
	path    string // import path
	name    string
	own     bool
	files   []*opdSrcFile
	types   map[string]*opdSrcType
	funcs   map[string]*opdSrcFunc
	methods map[string]map[string]*opdSrcFunc
	vals    map[string]*opdSrcVal
}

type opdSrcType struct {
	name string
	spec *ast.TypeSpec
	file *opdSrcFile
	doc  string
}

type opdSrcVal struct {
	name  string
	ident *ast.Ident
	spec  *ast.ValueSpec
	i     int
	file  *opdSrcFile
	konst bool
}

type opdSrcFunc struct {
	opdFunc
	file  *opdSrcFile
	decl  *ast.FuncDecl
	recv  string // the receiver's type, without a star
	ptr   bool
	calls []opdSrcCall
}

// opdSrcCall is one call as written.
type opdSrcCall struct {
	name  string
	x     string // what stands before the dot
	pkg   string // import path, when x is a package
	off   int32  // of the called name
	line  int32
	own   bool // x is the receiver of the function it stands in
	plain bool // no x
	ref   bool // named, not called
	late  bool // deferred
	del   bool // only while the object is being deleted
}

type opdSrcWhole struct {
	file *opdSrcFile
	fset *token.FileSet
	ast  *ast.File
}

// ---------------------------------------------------------------- building

// opdParseSources builds the index from path -> content, go.mod among them.
func opdParseSources(operator, version string, files map[string]string) (*opdSourceIndex, error) {
	began := time.Now()
	ix := &opdSourceIndex{Operator: operator, Version: version, files: map[string]*opdSrcFile{}, pkgs: map[string]*opdSrcPkg{},
		named: map[string][]*opdSrcFunc{}, deps: map[string]*opdSrcDep{}, kinds: map[string]string{}}
	ix.readMod(files["go.mod"])
	if ix.Module == "" {
		ix.Module = "github.com/percona/" + k3dOperatorRepos[operator]
	}
	for p := range files {
		if strings.HasSuffix(p, ".go") {
			ix.order = append(ix.order, p)
		}
	}
	if len(ix.order) == 0 {
		return nil, fmt.Errorf("there is no Go source in it")
	}
	sort.Strings(ix.order)
	list := make([]*opdSrcFile, len(ix.order))
	for i, p := range ix.order {
		list[i] = &opdSrcFile{path: p, src: files[p], test: strings.HasSuffix(p, "_test.go")}
		ix.files[p] = list[i]
	}
	opdSrcEach(len(list), func(i int) {
		if !list[i].test { // tests are not in the binary: they are read and searched, not indexed
			list[i].parse()
		}
	})
	for _, f := range list {
		if f.ast == nil {
			continue
		}
		dir := path.Dir(f.path)
		ipath := ix.Module
		if dir != "." {
			ipath += "/" + dir
		}
		p := ix.pkgs[ipath]
		if p == nil {
			p = newOpdSrcPkg(ipath, f.ast.Name.Name, true)
			ix.pkgs[ipath] = p
		}
		p.add(f)
		for _, fn := range f.fns {
			ix.funcs = append(ix.funcs, fn)
			ix.named[fn.Name] = append(ix.named[fn.Name], fn)
		}
	}
	ix.specs()
	// The packages are known: what a body calls and says can be read now, then the body goes.
	texts := make([][]*opdLogText, len(list))
	opdSrcEach(len(list), func(i int) {
		f := list[i]
		if f.pkg == nil {
			return
		}
		for _, fn := range f.fns {
			ix.readCalls(fn)
		}
		texts[i] = ix.readTexts(f)
	})
	for _, fn := range ix.funcs {
		if fn.Name == "Reconcile" && fn.recv != "" && fn.decl.Body != nil {
			body := fn.file.src[fn.file.off(fn.decl.Body.Pos()):fn.file.off(fn.decl.Body.End())]
			if m := opdSrcKind.FindStringSubmatch(body); m != nil {
				ix.kinds[m[1]] = fn.Pkg
			}
		}
	}
	for i, f := range list {
		ix.texts = append(ix.texts, texts[i]...)
		f.dropBodies()
	}
	ix.Built = time.Since(began)
	return ix, nil
}

// opdSrcKind is the first resource a Reconcile names.
var opdSrcKind = regexp.MustCompile(`\b\w+\.((?:Percona|Postgres|Crunchy|PG)[A-Z]\w+)\b`)

func opdSrcEach(n int, do func(i int)) {
	var wg sync.WaitGroup
	next := make(chan int)
	for range max(2, runtime.GOMAXPROCS(0)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				do(i)
			}
		}()
	}
	for i := range n {
		next <- i
	}
	close(next)
	wg.Wait()
}

func (f *opdSrcFile) parse() {
	f.fset = token.NewFileSet()
	// A file that does not parse whole still gives what came before the error.
	a, _ := parser.ParseFile(f.fset, f.path, f.src, parser.ParseComments)
	if a == nil || a.Name == nil || a.Name.Name == "" {
		return
	}
	f.ast = a
}

func (f *opdSrcFile) dropBodies() {
	if f.ast == nil {
		return
	}
	for _, d := range f.ast.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok {
			fd.Body = nil
		}
	}
	f.ast.Comments, f.ast.Unresolved = nil, nil
}

func (f *opdSrcFile) line(p token.Pos) int { return f.fset.Position(p).Line }
func (f *opdSrcFile) off(p token.Pos) int  { return f.fset.Position(p).Offset }

// lineText is one line of the file, 1-based.
func (f *opdSrcFile) lineText(n int) string { return opdSrcLines(f.src, n, n) }

// opdSrcLines are the lines from..to, 1-based.
func opdSrcLines(src string, from, to int) string {
	at := 0
	for n := 1; n < from; n++ {
		i := strings.IndexByte(src[at:], '\n')
		if i < 0 {
			return ""
		}
		at += i + 1
	}
	end := at
	for n := from; n <= to; n++ {
		i := strings.IndexByte(src[end:], '\n')
		if i < 0 {
			return src[at:]
		}
		end += i + 1
	}
	return strings.TrimRight(src[at:end], "\r\n")
}

func newOpdSrcPkg(ipath, name string, own bool) *opdSrcPkg {
	return &opdSrcPkg{path: ipath, name: name, own: own, types: map[string]*opdSrcType{}, funcs: map[string]*opdSrcFunc{},
		methods: map[string]map[string]*opdSrcFunc{}, vals: map[string]*opdSrcVal{}}
}

// opdSrcRecv is the receiver's type name and whether it is a pointer.
func opdSrcRecv(e ast.Expr) (name string, ptr bool) {
	for {
		switch x := e.(type) {
		case *ast.StarExpr:
			ptr, e = true, x.X
		case *ast.ParenExpr:
			e = x.X
		case *ast.IndexExpr:
			e = x.X
		case *ast.IndexListExpr:
			e = x.X
		case *ast.Ident:
			return x.Name, ptr
		default:
			return "", ptr
		}
	}
}

// opdSrcDoc is a comment's first sentence.
func opdSrcDoc(gs ...*ast.CommentGroup) string {
	for _, g := range gs {
		if g == nil {
			continue
		}
		t, _, _ := strings.Cut(strings.TrimSpace(g.Text()), "\n\n")
		t = strings.Join(strings.Fields(t), " ")
		for i := 0; i+2 < len(t); i++ {
			if t[i] == '.' && t[i+1] == ' ' && unicode.IsUpper(rune(t[i+2])) {
				t = t[:i+1]
				break
			}
		}
		if len(t) > 240 {
			t = strings.ToValidUTF8(t[:240], "") + "…"
		}
		if t != "" {
			return t
		}
	}
	return ""
}

func (p *opdSrcPkg) add(f *opdSrcFile) {
	f.pkg = p
	p.files = append(p.files, f)
	for _, d := range f.ast.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			fn := &opdSrcFunc{file: f, decl: d, opdFunc: opdFunc{Name: d.Name.Name, Pkg: p.path, File: f.path,
				Line: f.line(d.Type.Func), End: f.line(d.End()), Doc: opdSrcDoc(d.Doc)}}
			if d.Recv != nil && len(d.Recv.List) > 0 {
				fn.recv, fn.ptr = opdSrcRecv(d.Recv.List[0].Type)
				fn.Recv = fn.recv
				if fn.ptr {
					fn.Recv = "*" + fn.recv
				}
				m := p.methods[fn.recv]
				if m == nil {
					m = map[string]*opdSrcFunc{}
					p.methods[fn.recv] = m
				}
				m[fn.Name] = fn
			} else if fn.Name != "init" && fn.Name != "_" {
				p.funcs[fn.Name] = fn
			}
			f.fns = append(f.fns, fn)
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					p.types[s.Name.Name] = &opdSrcType{name: s.Name.Name, spec: s, file: f, doc: opdSrcDoc(s.Doc, d.Doc)}
				case *ast.ValueSpec:
					for i, id := range s.Names {
						if id.Name != "_" {
							p.vals[id.Name] = &opdSrcVal{name: id.Name, ident: id, spec: s, i: i, file: f, konst: d.Tok == token.CONST}
						}
					}
				}
			}
		}
	}
}

// opdSrcTail is a function's name after its package, as Delve writes it.
func opdSrcTail(fn *opdSrcFunc) string {
	switch {
	case fn.recv == "":
		return fn.Name
	case fn.ptr:
		return "(*" + fn.recv + ")." + fn.Name
	}
	return fn.recv + "." + fn.Name
}

// specs names every function the way Delve finds it: the package's last path element, and as many
// more as it takes to be the only one.
func (ix *opdSourceIndex) specs() {
	inits := map[string]int{}
	for _, fn := range ix.funcs {
		tail := opdSrcTail(fn)
		if fn.recv == "" && fn.Name == "init" {
			tail = fmt.Sprintf("init.%d", inits[fn.Pkg])
			inits[fn.Pkg]++
		}
		if fn.file.pkg.name == "main" {
			fn.Spec = "main." + tail
			continue
		}
		parts := strings.Split(fn.Pkg, "/")
		n := 1
		for ; n < len(parts); n++ {
			q := "/" + strings.Join(parts[len(parts)-n:], "/")
			alone := true
			for _, o := range ix.named[fn.Name] {
				if o != fn && o.recv == fn.recv && o.Pkg != fn.Pkg && strings.HasSuffix(o.Pkg, q) {
					alone = false
					break
				}
			}
			if alone {
				break
			}
		}
		fn.Spec = strings.Join(parts[len(parts)-n:], "/") + "." + tail
	}
}

func (ix *opdSourceIndex) readMod(s string) {
	repl := map[string]opdSrcMod{}
	block := ""
	for _, ln := range strings.Split(s, "\n") {
		ln, _, _ = strings.Cut(ln, "//")
		f := strings.Fields(ln)
		if len(f) == 0 {
			continue
		}
		if f[0] == ")" {
			block = ""
			continue
		}
		verb := block
		if verb == "" {
			verb, f = f[0], f[1:]
			if len(f) == 1 && f[0] == "(" {
				block = verb
				continue
			}
		}
		switch {
		case verb == "module" && len(f) > 0:
			ix.Module = strings.Trim(f[0], `"`)
		case verb == "require" && len(f) >= 2:
			ix.mods = append(ix.mods, opdSrcMod{f[0], f[0], f[1]})
		case verb == "replace":
			for i, w := range f {
				if w == "=>" && i > 0 && i+2 < len(f) {
					repl[f[0]] = opdSrcMod{f[0], f[i+1], f[i+2]}
				}
			}
		}
	}
	for i, m := range ix.mods {
		if r, ok := repl[m.path]; ok {
			ix.mods[i] = r
		}
	}
	sort.SliceStable(ix.mods, func(i, j int) bool { return len(ix.mods[i].path) > len(ix.mods[j].path) })
}

// ---------------------------------------------------------------- calls

// importOf is the import path a name stands for in a file, "" when it is no package.
func (f *opdSrcFile) importOf(ix *opdSourceIndex, name string) string {
	if f.ast == nil {
		return ""
	}
	for _, im := range f.ast.Imports {
		p, err := strconv.Unquote(im.Path.Value)
		if err != nil {
			continue
		}
		if im.Name != nil {
			if im.Name.Name == name {
				return p
			}
			continue
		}
		if ix.importName(p) == name {
			return p
		}
	}
	return ""
}

func (ix *opdSourceIndex) importName(p string) string {
	if own := ix.pkgs[p]; own != nil {
		return own.name
	}
	return opdSrcPkgName(p)
}

var opdSrcMajor = regexp.MustCompile(`^v\d+$`)

// opdSrcPkgName is the name a package most likely has: gopkg.in/yaml.v3 is yaml, klog/v2 is klog.
func opdSrcPkgName(p string) string {
	base := path.Base(p)
	if opdSrcMajor.MatchString(base) && !strings.HasPrefix(p, "k8s.io/api/") && !strings.Contains(p, "/apis/") && !strings.Contains(p, "/api/") {
		base = path.Base(path.Dir(p))
	}
	if i := strings.LastIndex(base, ".v"); i > 0 {
		base = base[:i]
	}
	base = strings.TrimSuffix(strings.TrimPrefix(base, "go-"), "-go")
	return strings.ReplaceAll(base, "-", "")
}

// opdSrcLocal says whether an identifier was declared inside a function: go/parser resolves those.
func opdSrcLocal(a *ast.File, id *ast.Ident) bool {
	return id.Obj != nil && (a.Scope == nil || a.Scope.Lookup(id.Name) != id.Obj)
}

func (ix *opdSourceIndex) readCalls(fn *opdSrcFunc) {
	if fn.decl.Body == nil {
		return
	}
	f, pkg := fn.file, fn.file.pkg
	var me *ast.Object
	if fn.recv != "" && len(fn.decl.Recv.List[0].Names) > 0 {
		me = fn.decl.Recv.List[0].Names[0].Obj
	}
	done := map[ast.Node]bool{} // looked at as part of what holds it
	var stack []ast.Node
	add := func(c opdSrcCall, id *ast.Ident) {
		pos := f.fset.Position(id.Pos())
		c.name, c.off, c.line = id.Name, int32(pos.Offset), int32(pos.Line)
		for _, n := range stack {
			switch n := n.(type) {
			case *ast.DeferStmt:
				c.late = true
			case *ast.IfStmt:
				if id.Pos() >= n.Body.Pos() && id.Pos() < n.Body.End() && opdSrcWhenDeleted(f, n) {
					c.del = true
				}
			}
		}
		fn.calls = append(fn.calls, c)
	}
	see := func(e ast.Expr, ref bool) {
		switch x := e.(type) {
		case *ast.Ident:
			if opdSrcLocal(f.ast, x) || pkg.types[x.Name] != nil || (pkg.funcs[x.Name] == nil && (ref || opdSrcBuiltin[x.Name])) {
				return
			}
			add(opdSrcCall{plain: true, ref: ref}, x)
		case *ast.SelectorExpr:
			c := opdSrcCall{ref: ref}
			if id, ok := x.X.(*ast.Ident); ok {
				c.x = id.Name
				if me != nil && id.Obj == me {
					c.own = true
				} else if !opdSrcLocal(f.ast, id) {
					c.pkg = f.importOf(ix, id.Name)
				}
			} else if s := f.src[f.off(x.X.Pos()):f.off(x.X.End())]; len(s) < 60 && !strings.Contains(s, "\n") {
				c.x = s
			} else {
				c.x = "…"
			}
			if ref {
				own := ix.pkgs[c.pkg]
				if !(c.own && pkg.methods[fn.recv][x.Sel.Name] != nil) && (own == nil || own.funcs[x.Sel.Name] == nil) {
					return
				}
			} else if own := ix.pkgs[c.pkg]; own != nil && own.types[x.Sel.Name] != nil {
				return // a conversion
			}
			add(c, x.Sel)
		}
	}
	ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		switch x := n.(type) {
		case *ast.CallExpr:
			fun := ast.Unparen(x.Fun)
			switch g := fun.(type) { // a generic function with its types written out
			case *ast.IndexExpr:
				fun = g.X
			case *ast.IndexListExpr:
				fun = g.X
			}
			done[fun] = true
			see(fun, false)
		case *ast.SelectorExpr:
			done[x.Sel] = true
			if !done[x] {
				see(x, true)
			}
		case *ast.KeyValueExpr:
			done[x.Key] = true
		case *ast.Ident:
			if !done[x] {
				see(x, true)
			}
		}
		stack = append(stack, n)
		return true
	})
	sort.SliceStable(fn.calls, func(i, j int) bool { return fn.calls[i].off < fn.calls[j].off })
}

var opdSrcBuiltin = map[string]bool{"append": true, "cap": true, "clear": true, "close": true, "complex": true, "copy": true, "delete": true,
	"imag": true, "len": true, "make": true, "max": true, "min": true, "new": true, "panic": true, "print": true, "println": true, "real": true, "recover": true,
	"string": true, "bool": true, "byte": true, "rune": true, "error": true, "any": true, "int": true, "int8": true, "int16": true, "int32": true, "int64": true,
	"uint": true, "uint8": true, "uint16": true, "uint32": true, "uint64": true, "uintptr": true, "float32": true, "float64": true,
	"nil": true, "true": true, "false": true, "iota": true, "_": true, "comparable": true}

func opdSrcWhenDeleted(f *opdSrcFile, n *ast.IfStmt) bool {
	c := f.src[f.off(n.Cond.Pos()):f.off(n.Cond.End())]
	if !strings.Contains(c, "DeletionTimestamp") {
		return false
	}
	return strings.Contains(c, "!= nil") || (strings.Contains(c, "IsZero()") && strings.HasPrefix(c, "!"))
}

// ---------------------------------------------------------------- finding functions

// opdSrcSplit takes a function's name apart, Delve's spec or the full name in the binary: the
// package, and what follows it ("(*T)", "M", "func1").
func opdSrcSplit(s string) (pkg string, rest []string) {
	s = strings.TrimSpace(s)
	if strings.Contains(s, "[") { // a generic's instance: pkg.(*T[go.shape…]).M
		var b strings.Builder
		depth := 0
		for _, r := range s {
			switch {
			case r == '[':
				depth++
			case r == ']':
				depth--
			case depth == 0:
				b.WriteRune(r)
			}
		}
		s = b.String()
	}
	slash := strings.LastIndex(s, "/")
	head, tail := s[:slash+1], s[slash+1:]
	if strings.HasPrefix(tail, "(") {
		return "", strings.Split(tail, ".")
	}
	base, after, ok := strings.Cut(tail, ".")
	if !ok {
		return "", []string{tail}
	}
	return strings.ReplaceAll(head+base, "%2e", "."), strings.Split(after, ".")
}

func (ix *opdSourceIndex) find(spec string) *opdSrcFunc {
	if ix == nil || spec == "" {
		return nil
	}
	pkg, r := opdSrcSplit(spec)
	pick := func(pkg, recv, name string) *opdSrcFunc {
		name, _, _ = strings.Cut(name, "-") // M-fm, M-range1
		var got []*opdSrcFunc
		for _, fn := range ix.named[name] {
			if fn.recv != recv {
				continue
			}
			if fn.Pkg == pkg {
				return fn
			}
			isMain := fn.file.pkg.name == "main"
			if pkg == "" || (isMain && pkg == "main") || (!isMain && (strings.HasSuffix(fn.Pkg, "/"+pkg) || fn.file.pkg.name == pkg)) {
				got = append(got, fn)
			}
		}
		if len(got) == 1 {
			return got[0]
		}
		var last []*opdSrcFunc
		for _, fn := range got {
			if pkg == "main" && "./"+path.Dir(fn.File) == k3dDebugProfiles[ix.Operator].Pkg {
				return fn
			}
			if strings.HasSuffix(fn.Pkg, "/"+pkg) {
				last = append(last, fn)
			}
		}
		if len(last) == 1 {
			return last[0]
		}
		return nil // the same name in two places: a guess would open the wrong one
	}
	if strings.HasPrefix(r[0], "(") {
		if len(r) < 2 {
			return nil
		}
		return pick(pkg, strings.Trim(r[0], "(*)"), r[1])
	}
	if len(r) > 1 {
		if r[0] == "init" {
			for _, fn := range ix.named["init"] {
				if (fn.Pkg == pkg || strings.HasSuffix(fn.Pkg, "/"+pkg) || pkg == "main") && strings.HasSuffix(fn.Spec, ".init."+r[1]) {
					return fn
				}
			}
			return nil
		}
		if fn := pick(pkg, r[0], r[1]); fn != nil {
			return fn
		}
	}
	if fn := pick(pkg, "", r[0]); fn != nil {
		return fn
	}
	if len(r) == 1 && !strings.Contains(pkg, "/") {
		if pkg != "" { // T.M without its package
			return pick("", pkg, r[0])
		}
		if l := ix.named[r[0]]; len(l) == 1 { // a bare name, a method when there is only one
			return l[0]
		}
	}
	return nil
}

func (fn *opdSrcFunc) out() *opdFunc {
	if fn == nil {
		return nil
	}
	f := fn.opdFunc
	return &f
}

// Func finds a function by its Delve spec or its full name in the binary. A closure is the function
// it was written in.
func (ix *opdSourceIndex) Func(spec string) *opdFunc { return ix.find(spec).out() }

func (ix *opdSourceIndex) at(file string, line int) *opdSrcFunc {
	f := ix.fileOf(file)
	if f == nil {
		return nil
	}
	i := sort.Search(len(f.fns), func(i int) bool { return f.fns[i].End >= line })
	if i < len(f.fns) && f.fns[i].Line <= line {
		return f.fns[i]
	}
	return nil
}

func (ix *opdSourceIndex) FuncAt(file string, line int) *opdFunc { return ix.at(file, line).out() }

// Reconcilers are the operator's controllers: the methods named Reconcile with a context and a request.
func (ix *opdSourceIndex) Reconcilers() []opdFunc {
	if ix == nil {
		return nil
	}
	var out []opdFunc
	for _, fn := range ix.named["Reconcile"] {
		if fn.recv != "" && fn.decl.Type.Params.NumFields() == 2 {
			out = append(out, fn.opdFunc)
		}
	}
	return out
}

func (ix *opdSourceIndex) fileOf(p string) *opdSrcFile {
	if ix == nil {
		return nil
	}
	if f := ix.files[p]; f != nil {
		return f
	}
	if strings.HasPrefix(p, "mod:") || strings.HasPrefix(p, "std:") {
		return ix.depFile(p)
	}
	return nil
}

// body parses one file again with its bodies.
func (ix *opdSourceIndex) body(f *opdSrcFile) *opdSrcWhole {
	if f == nil {
		return nil
	}
	ix.mu.Lock()
	defer ix.mu.Unlock()
	for i, w := range ix.whole {
		if w.file == f {
			copy(ix.whole[1:i+1], ix.whole[:i])
			ix.whole[0] = w
			return w
		}
	}
	w := &opdSrcWhole{file: f, fset: token.NewFileSet()}
	w.ast, _ = parser.ParseFile(w.fset, f.path, f.src, 0)
	if w.ast == nil {
		return nil
	}
	ix.whole = append([]*opdSrcWhole{w}, ix.whole[:min(len(ix.whole), 23)]...)
	return w
}

func (w *opdSrcWhole) line(p token.Pos) int { return w.fset.Position(p).Line }
func (w *opdSrcWhole) off(p token.Pos) int  { return w.fset.Position(p).Offset }

// funcAt is the declaration a line is in.
func (w *opdSrcWhole) funcAt(line int) *ast.FuncDecl {
	if w == nil {
		return nil
	}
	for _, d := range w.ast.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && w.line(fd.Type.Func) <= line && line <= w.line(fd.End()) {
			return fd
		}
	}
	return nil
}

// ---------------------------------------------------------------- the reconcile map, derived

// opdSrcWrapper: Reconcile hands the whole pass to one of these, whose steps are the pass's own.
var opdSrcWrapper = regexp.MustCompile(`^(?i:(do|run|inner|handle)?reconcile(internal|inner|loop)?)$`)

// StepsOf are the calls a function makes on its own receiver, in the order they are written, each
// with its own one level down. Deferred calls come last, as they run. A step that only runs while
// the object is being deleted says so.
func (ix *opdSourceIndex) StepsOf(reconcile string) []opdStep {
	fn := ix.find(reconcile)
	if fn == nil {
		return nil
	}
	return ix.steps(fn, "", 2, map[*opdSrcFunc]bool{fn: true})
}

func (ix *opdSourceIndex) steps(fn *opdSrcFunc, under string, depth int, above map[*opdSrcFunc]bool) []opdStep {
	type at struct {
		fn    *opdSrcFunc
		calls []int
		del   bool
	}
	// A controller without methods of its own is written as functions of its package.
	mine := func(c opdSrcCall) *opdSrcFunc {
		if c.own {
			return ix.method(fn.file.pkg, fn.recv, c.name, 0)
		}
		return nil
	}
	if depth > 1 && !slices.ContainsFunc(fn.calls, func(c opdSrcCall) bool { return mine(c) != nil }) {
		mine = func(c opdSrcCall) *opdSrcFunc {
			if to := fn.file.pkg.funcs[c.name]; c.plain && !c.ref && to != nil && opdSrcTakesContext(to) {
				return to
			}
			return nil
		}
	}
	var order, late []*at
	seen := map[*opdSrcFunc]*at{}
	var walk func(fn *opdSrcFunc, del bool)
	walk = func(fn *opdSrcFunc, del bool) {
		for _, c := range fn.calls {
			to, del := mine(c), del || c.del
			if to == nil || above[to] {
				continue
			}
			if to.recv == fn.recv && opdSrcWrapper.MatchString(to.Name) {
				above[to] = true
				walk(to, del)
				continue
			}
			s := seen[to]
			if s != nil && s.del && !del {
				// First seen in the branch for a deletion, and here in every pass: here is its place.
				for i, o := range order {
					if o == s {
						order = append(order[:i], order[i+1:]...)
						break
					}
				}
				s = nil
			}
			if s == nil {
				s = &at{fn: to, del: del}
				seen[to] = s
				if c.late {
					late = append([]*at{s}, late...)
				} else {
					order = append(order, s)
				}
			}
			if n := len(s.calls); n == 0 || s.calls[n-1] != int(c.line) {
				s.calls = append(s.calls, int(c.line))
			}
		}
	}
	walk(fn, false)
	out := make([]opdStep, 0, len(order)+len(late))
	for _, s := range append(order, late...) {
		st := opdStep{ID: under + s.fn.Name, Name: opdSrcTitle(s.fn.Name), Func: s.fn.Spec, Hint: opdSrcHint(s.fn), File: s.fn.File, Line: s.fn.Line,
			From: "derived", Calls: s.calls}
		if s.del {
			st.Hint = strings.TrimSpace("Only while the object is being deleted. " + st.Hint)
		}
		if depth > 1 {
			above[s.fn] = true
			st.Steps = ix.steps(s.fn, st.ID+"/", depth-1, above)
			delete(above, s.fn)
		}
		out = append(out, st)
	}
	return out
}

// opdSrcTakesContext tells a step from a helper: what works on the cluster is given a context.
func opdSrcTakesContext(fn *opdSrcFunc) bool {
	l := fn.decl.Type.Params.List
	if len(l) == 0 {
		return false
	}
	s, ok := l[0].Type.(*ast.SelectorExpr)
	return ok && s.Sel.Name == "Context"
}

// opdSrcHint is the first sentence of the function's comment, without its own name in front.
func opdSrcHint(fn *opdSrcFunc) string {
	d := fn.Doc
	if d == "" || strings.HasPrefix(d, "+") || strings.HasPrefix(d, "TODO") || strings.HasPrefix(d, "nolint") {
		return ""
	}
	if r, ok := strings.CutPrefix(d, fn.Name+" "); ok && r != "" {
		d = r
	}
	return strings.ToUpper(d[:1]) + d[1:]
}

// method finds a method on a type, through what the type embeds in the operator's own code.
func (ix *opdSourceIndex) method(p *opdSrcPkg, typ, name string, depth int) *opdSrcFunc {
	if p == nil || depth > 4 {
		return nil
	}
	if m := p.methods[typ][name]; m != nil {
		return m
	}
	t := p.types[typ]
	if t == nil {
		return nil
	}
	st, ok := t.spec.Type.(*ast.StructType)
	if !ok {
		return nil
	}
	for _, f := range st.Fields.List {
		if len(f.Names) > 0 {
			continue
		}
		e := f.Type
		if s, ok := e.(*ast.StarExpr); ok {
			e = s.X
		}
		in := p
		if s, ok := e.(*ast.SelectorExpr); ok {
			if x, ok := s.X.(*ast.Ident); ok {
				in, e = ix.pkgs[t.file.importOf(ix, x.Name)], s.Sel
			}
		}
		if id, ok := e.(*ast.Ident); ok {
			if m := ix.method(in, id.Name, name, depth+1); m != nil {
				return m
			}
		}
	}
	return nil
}

// Names with capitals of their own, a longer one before what it starts with.
var opdSrcBrands = []string{"PerconaXtraDB", "PerconaServerMySQL", "PerconaPGCluster", "PostgresCluster", "PostgreSQL", "MongoDB", "MySQL", "ProxySQL",
	"HAProxy", "PgBouncer", "PGBouncer", "PGBackRest", "PgBackRest", "PGMonitor", "PGAdmin", "StatefulSets", "StatefulSet", "ConfigMaps", "ConfigMap",
	"ReplicaSets", "InnoDB", "PVCs", "CRDs", "STS"}

// opdSrcTitle reads a function's name as words: reconcilePersistentVolumes is "Persistent volumes".
func opdSrcTitle(name string) string {
	s := name
	if len(s) > 9 && strings.EqualFold(s[:9], "reconcile") && unicode.IsUpper(rune(s[9])) {
		s = s[9:]
	}
	upper := func(i int) bool { return i < len(s) && unicode.IsUpper(rune(s[i])) }
	lower := func(i int) bool { return i < len(s) && unicode.IsLower(rune(s[i])) }
	var words []string
next:
	for s != "" {
		for _, b := range opdSrcBrands {
			if strings.HasPrefix(s, b) && !lower(len(b)) {
				words, s = append(words, b), s[len(b):]
				continue next
			}
		}
		n := 1
		if upper(0) {
			for upper(n) {
				n++
			}
			plural := n < len(s) && s[n] == 's' && !lower(n+1)
			if n > 1 && lower(n) && !plural {
				n-- // PVCName: the N starts the next word
				words, s = append(words, s[:n]), s[n:]
				continue
			}
		}
		for n < len(s) && !upper(n) && s[n] != '_' {
			n++
		}
		w := s[:n]
		s = strings.TrimLeft(s[n:], "_")
		if len(w) == 1 || !unicode.IsUpper(rune(w[1])) {
			w = strings.ToLower(w)
		}
		words = append(words, w)
	}
	if len(words) == 0 {
		return name
	}
	words[0] = strings.ToUpper(words[0][:1]) + words[0][1:]
	return strings.Join(words, " ")
}

// ---------------------------------------------------------------- returns, statements, identifiers

func (ix *opdSourceIndex) bodyOf(spec string) (*opdSrcWhole, *ast.FuncDecl) {
	fn := ix.find(spec)
	if fn == nil {
		return nil, nil
	}
	w := ix.body(fn.file)
	return w, w.funcAt(fn.Line)
}

// Results are the names of a function's results, "" for one without a name.
func (ix *opdSourceIndex) Results(spec string) []string {
	fn := ix.find(spec)
	if fn == nil || fn.decl.Type.Results == nil {
		return nil
	}
	var out []string
	for _, f := range fn.decl.Type.Results.List {
		if len(f.Names) == 0 {
			out = append(out, "")
		}
		for _, n := range f.Names {
			out = append(out, n.Name)
		}
	}
	return out
}

// ErrReturns are the lines of the return statements that can carry an error: the last result is an
// error and what is returned for it is not a plain nil. Closures inside have returns of their own.
func (ix *opdSourceIndex) ErrReturns(spec string) []int {
	w, fd := ix.bodyOf(spec)
	if fd == nil || fd.Body == nil || fd.Type.Results.NumFields() == 0 {
		return nil
	}
	res := fd.Type.Results.List
	if id, ok := res[len(res)-1].Type.(*ast.Ident); !ok || id.Name != "error" {
		return nil
	}
	want := fd.Type.Results.NumFields()
	var out []int
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			if len(n.Results) == want {
				if id, ok := ast.Unparen(n.Results[want-1]).(*ast.Ident); ok && id.Name == "nil" {
					return true
				}
			}
			if l := w.line(n.Pos()); len(out) == 0 || out[len(out)-1] != l {
				out = append(out, l)
			}
		}
		return true
	})
	return out
}

// head is the lines of a statement before the first block in it.
func (w *opdSrcWhole) head(s ast.Stmt) (from, to int) {
	from, to = w.line(s.Pos()), w.line(s.End())
	switch s := s.(type) {
	case *ast.CaseClause:
		return from, w.line(s.Colon)
	case *ast.CommClause:
		return from, w.line(s.Colon)
	case *ast.LabeledStmt:
		return from, w.line(s.Colon)
	}
	ast.Inspect(s, func(m ast.Node) bool {
		if b, ok := m.(*ast.BlockStmt); ok {
			to = min(to, w.line(b.Lbrace))
			return false
		}
		return true
	})
	return from, to
}

// Passed are the lines from one on which were certainly gone through on the way to another line of the
// same function: a block that the line is not in (the body of an if, a closure) may not have run.
func (ix *opdSourceIndex) Passed(file string, from, to int) []int {
	w := ix.body(ix.fileOf(file))
	fd := w.funcAt(to)
	if fd == nil || fd.Body == nil {
		return nil
	}
	skip := map[int]bool{}
	leave := func(a, b int) {
		for l := a; l <= b; l++ {
			skip[l] = true
		}
	}
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		a, b := w.line(n.Pos()), w.line(n.End())
		in := a <= to && to <= b
		switch n := n.(type) {
		case *ast.BlockStmt:
			if !in {
				leave(a+1, b-1)
			}
		case *ast.CaseClause:
			if !in {
				leave(w.line(n.Colon)+1, b)
			}
		case *ast.CommClause:
			if !in {
				leave(w.line(n.Colon)+1, b)
			}
		}
		return true
	})
	var out []int
	for l := from; l < to; l++ {
		if !skip[l] {
			out = append(out, l)
		}
	}
	return out
}

// Statement is the lines of the statement a line belongs to. Of one with a block (if, for, a call
// with a closure) it is the head, not the block.
func (ix *opdSourceIndex) Statement(file string, line int) (from, to int) {
	from, to = line, line
	w := ix.body(ix.fileOf(file))
	fd := w.funcAt(line)
	if fd == nil || fd.Body == nil {
		return
	}
	if l := w.line(fd.Body.Lbrace); line <= l {
		return w.line(fd.Type.Func), l
	}
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		if n == nil || w.line(n.Pos()) > line || w.line(n.End()) < line {
			return false
		}
		if s, ok := n.(ast.Stmt); ok {
			if _, ok := s.(*ast.BlockStmt); !ok {
				if a, b := w.head(s); a <= line && line <= b {
					from, to = a, b
				} else {
					from, to = line, line
				}
			}
		}
		return true
	})
	return from, to
}

// Idents are the variables read or written on a line, as expressions Delve can evaluate: local
// names, parameters, and plain selectors on them (cr.Spec.Pause). Not calls, packages, types or
// constants. In the order they are written.
func (ix *opdSourceIndex) Idents(file string, line int) []string {
	w := ix.body(ix.fileOf(file))
	fd := w.funcAt(line)
	if fd == nil {
		return nil
	}
	var out []string
	seen := map[string]bool{"_": true}
	add := func(s string) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	// plain spells a selector chain on a local variable, "" for anything else.
	var plain func(e ast.Expr) string
	plain = func(e ast.Expr) string {
		switch e := e.(type) {
		case *ast.Ident:
			if opdSrcLocal(w.ast, e) && e.Obj.Kind == ast.Var {
				return e.Name
			}
		case *ast.SelectorExpr:
			if x := plain(e.X); x != "" {
				return x + "." + e.Sel.Name
			}
		}
		return ""
	}
	var see func(n ast.Node) bool
	see = func(n ast.Node) bool {
		if n == nil || w.line(n.Pos()) > line || w.line(n.End()) < line {
			return false
		}
		switch n := n.(type) {
		case *ast.CallExpr:
			// What is called is no value; what it is called on is.
			if s, ok := ast.Unparen(n.Fun).(*ast.SelectorExpr); ok {
				ast.Inspect(s.X, see)
			} else if _, ok := ast.Unparen(n.Fun).(*ast.Ident); !ok {
				ast.Inspect(n.Fun, see)
			}
			for _, a := range n.Args {
				ast.Inspect(a, see)
			}
			return false
		case *ast.KeyValueExpr:
			if id, ok := n.Key.(*ast.Ident); !ok || opdSrcLocal(w.ast, id) {
				ast.Inspect(n.Key, see)
			}
			ast.Inspect(n.Value, see)
			return false
		case *ast.SelectorExpr:
			if s := plain(n); s != "" && w.line(n.Sel.Pos()) == line {
				add(s)
				return false
			}
			ast.Inspect(n.X, see)
			return false
		case *ast.Ident:
			if s := plain(n); s != "" && w.line(n.Pos()) == line {
				add(s)
			}
		case *ast.FuncType, *ast.StructType, *ast.InterfaceType:
			if n != ast.Node(fd.Type) {
				return false
			}
		}
		return true
	}
	ast.Inspect(fd, see)
	return out
}
