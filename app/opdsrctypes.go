package main

import (
	"errors"
	"go/ast"
	"go/token"
	"path"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// opdsrctypes.go: what a name means, as far as the text says. A small reader of Go's types follows
// declarations, fields, methods and results through the operator's packages, and through those of
// its dependencies when their source is on the node. What it cannot follow is found by name and
// marked approximate.

// ---------------------------------------------------------------- dependencies

type opdSrcDep struct {
	once sync.Once
	done bool
	at   time.Time
	pkg  *opdSrcPkg
}

const opdSrcDepRetry = time.Minute // the sources may be put on the node later

// opdSrcEscape writes a module's path as the module cache does: capitals become "!" and a small letter.
func opdSrcEscape(p string) string {
	var b strings.Builder
	for _, r := range p {
		if unicode.IsUpper(r) {
			b.WriteByte('!')
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

func opdSrcUnescape(p string) string {
	var b strings.Builder
	up := false
	for _, r := range p {
		if r == '!' {
			up = true
			continue
		}
		if up {
			r, up = unicode.ToUpper(r), false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// depRel is the directory of an import path among the dependencies: "mod:k8s.io/api@v0.36.1/core/v1",
// "std:net/http". "" when go.mod does not know it.
func (ix *opdSourceIndex) depRel(ipath string) string {
	if first, _, _ := strings.Cut(ipath, "/"); !strings.Contains(first, ".") {
		return "std:" + ipath
	}
	for _, m := range ix.mods {
		if ipath == m.path || strings.HasPrefix(ipath, m.path+"/") {
			return "mod:" + opdSrcEscape(m.dir) + "@" + m.version + strings.TrimPrefix(ipath, m.path)
		}
	}
	return ""
}

// depImport is the import path of a dependency's directory.
func (ix *opdSourceIndex) depImport(rel string) string {
	if p, ok := strings.CutPrefix(rel, "std:"); ok {
		return p
	}
	mod, rest, _ := strings.Cut(strings.TrimPrefix(rel, "mod:"), "@")
	mod = opdSrcUnescape(mod)
	for _, m := range ix.mods {
		if m.dir == mod {
			mod = m.path
			break
		}
	}
	_, sub, ok := strings.Cut(rest, "/")
	if !ok {
		return mod
	}
	return mod + "/" + sub
}

// opdSrcSkipDep leaves out what holds no declaration worth reading and most of the bytes.
func opdSrcSkipDep(name string) bool {
	return !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || strings.HasSuffix(name, ".pb.go") ||
		strings.HasPrefix(name, "zz_generated") || name == "types_swagger_doc_generated.go"
}

// dep reads a dependency's package, once. cold does not read: it gives what is there already.
func (ix *opdSourceIndex) dep(rel string, cold bool) *opdSrcPkg {
	if rel == "" || ix.depDir == nil {
		return nil
	}
	ix.depMu.Lock()
	d := ix.deps[rel]
	if d != nil && d.done && d.pkg == nil && time.Since(d.at) > opdSrcDepRetry {
		d = nil
	}
	if d == nil || (cold && !d.done) {
		if cold {
			ix.depMu.Unlock()
			return nil
		}
		if d == nil {
			d = &opdSrcDep{}
			ix.deps[rel] = d
		}
	}
	ix.depMu.Unlock()
	d.once.Do(func() {
		files, err := ix.depDir(rel)
		var p *opdSrcPkg
		if err == nil {
			p = ix.depParse(rel, files)
		}
		ix.depMu.Lock()
		d.pkg, d.done, d.at = p, true, time.Now()
		ix.depMu.Unlock()
	})
	return d.pkg
}

func (ix *opdSourceIndex) depParse(rel string, files map[string]string) *opdSrcPkg {
	var list []*opdSrcFile
	for name, src := range files {
		if !opdSrcSkipDep(name) && !strings.Contains(name, "/") {
			list = append(list, &opdSrcFile{path: rel + "/" + name, src: src})
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].path < list[j].path })
	opdSrcEach(len(list), func(i int) { list[i].parse() })
	var p *opdSrcPkg
	for _, f := range list {
		if f.ast == nil {
			continue
		}
		if p == nil {
			p = newOpdSrcPkg(ix.depImport(rel), f.ast.Name.Name, false)
		}
		if f.ast.Name.Name == p.name {
			p.add(f)
		}
		f.dropBodies()
	}
	if p != nil {
		for _, f := range p.files {
			for _, fn := range f.fns {
				fn.Spec = path.Base(p.path) + "." + opdSrcTail(fn)
			}
		}
	}
	return p
}

func (ix *opdSourceIndex) depFile(p string) *opdSrcFile {
	pkg := ix.dep(path.Dir(p), false)
	if pkg == nil {
		return nil
	}
	for _, f := range pkg.files {
		if f.path == p {
			return f
		}
	}
	return nil
}

func (ix *opdSourceIndex) pkgAt(ipath string, cold bool) *opdSrcPkg {
	if ipath == "" {
		return nil
	}
	if p := ix.pkgs[ipath]; p != nil {
		return p
	}
	return ix.dep(ix.depRel(ipath), cold)
}

// ---------------------------------------------------------------- JSON names

// opdSrcTag is a field's JSON name. Inline fields give theirs to what holds them.
type opdSrcTag struct {
	Name   string
	Inline bool
	Omit   bool // left out when empty
	Skip   bool // json:"-"
}

// Tag is the JSON name of a field: "" for one that is inlined, "-" for one that is not written. ok
// is false when the type's source is not at hand and the name is guessed from Go's.
func (ix *opdSourceIndex) Tag(goType, field string) (string, bool) {
	t, ok := ix.TagOf(goType, field)
	switch {
	case t.Inline:
		return "", ok
	case t.Skip:
		return "-", ok
	}
	return t.Name, ok
}

// TagOf is Tag with all the tag says.
func (ix *opdSourceIndex) TagOf(goType, field string) (opdSrcTag, bool) {
	ipath, name := opdSrcTypeName(goType)
	if name == "" {
		return opdGuessTag(field), false
	}
	if ix != nil {
		key := ipath + "." + name
		v, ok := ix.tags.Load(key)
		if !ok {
			if m, final := ix.structTags(ipath, name); final {
				v, _ = ix.tags.LoadOrStore(key, m)
				ok = true
			}
		}
		if ok {
			if t, ok := v.(map[string]opdSrcTag)[field]; ok {
				return t, true
			}
		}
	}
	return opdKnownTag(ipath, name, field)
}

// opdSrcTypeName splits "*k8s.io/api/apps/v1.StatefulSetSpec".
func opdSrcTypeName(t string) (ipath, name string) {
	t = strings.TrimLeft(strings.TrimSpace(t), "*")
	if strings.HasPrefix(t, "map[") || strings.HasPrefix(t, "[") || strings.HasPrefix(t, "struct") || strings.HasPrefix(t, "func(") {
		return "", ""
	}
	if i := strings.IndexByte(t, '['); i > 0 {
		t = t[:i]
	}
	slash := strings.LastIndexByte(t, '/')
	base, name, ok := strings.Cut(t[slash+1:], ".")
	if !ok || name == "" {
		return "", ""
	}
	return strings.ReplaceAll(t[:slash+1]+base, "%2e", "."), name
}

// structTags reads a struct's tags; final is false when its package could not be read (yet).
func (ix *opdSourceIndex) structTags(ipath, name string) (map[string]opdSrcTag, bool) {
	p := ix.pkgAt(ipath, false)
	if p == nil {
		return nil, false
	}
	out := map[string]opdSrcTag{}
	st, _ := ix.structOf(p, name, 0)
	if st == nil {
		return out, true
	}
	for _, f := range st.Fields.List {
		raw := ""
		if f.Tag != nil {
			raw, _ = strconv.Unquote(f.Tag.Value)
		}
		js, has := reflect.StructTag(raw).Lookup("json")
		jn, opts, _ := strings.Cut(js, ",")
		t := opdSrcTag{Name: jn, Skip: js == "-", Omit: strings.Contains(","+opts+",", ",omitempty,") || strings.Contains(","+opts+",", ",omitzero,")}
		if len(f.Names) == 0 {
			n := opdSrcEmbedName(f.Type)
			// Without a name of its own an embedded struct is inlined, whatever else the tag says.
			t.Inline = !t.Skip && jn == ""
			if n != "" {
				out[n] = t
			}
			continue
		}
		for _, id := range f.Names {
			u := t
			if u.Name == "" && !u.Skip {
				u.Name = id.Name
				u.Inline = has && strings.Contains(","+opts+",", ",inline,")
			}
			out[id.Name] = u
		}
	}
	return out, true
}

func opdSrcEmbedName(e ast.Expr) string {
	if s, ok := e.(*ast.SelectorExpr); ok {
		return s.Sel.Name
	}
	if s, ok := e.(*ast.StarExpr); ok {
		return opdSrcEmbedName(s.X)
	}
	if s, ok := e.(*ast.IndexExpr); ok {
		return opdSrcEmbedName(s.X)
	}
	if id, ok := e.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

// structOf follows a type's name to the struct behind it.
func (ix *opdSourceIndex) structOf(p *opdSrcPkg, name string, depth int) (*ast.StructType, *opdSrcFile) {
	if p == nil || depth > 8 {
		return nil, nil
	}
	t := p.types[name]
	if t == nil {
		return nil, nil
	}
	switch e := t.spec.Type.(type) {
	case *ast.StructType:
		return e, t.file
	case *ast.Ident:
		return ix.structOf(p, e.Name, depth+1)
	case *ast.SelectorExpr:
		if x, ok := e.X.(*ast.Ident); ok {
			return ix.structOf(ix.pkgAt(t.file.importOf(ix, x.Name), false), e.Sel.Name, depth+1)
		}
	}
	return nil, nil
}

// opdKnownTag is a field's name without the source of its type: from the table of Kubernetes' own
// types when it has the package, else a guess.
func opdKnownTag(ipath, name, field string) (opdSrcTag, bool) {
	odd, known := opdSrcOddTags[ipath]
	if known {
		if v, ok := odd[name+"."+field]; ok {
			switch v {
			case "":
				return opdSrcTag{Inline: true}, true
			case "-":
				return opdSrcTag{Name: "-", Skip: true}, true
			}
			return opdSrcTag{Name: v, Omit: true}, true
		}
	}
	return opdGuessTag(field), known
}

func opdGuessTag(field string) opdSrcTag {
	switch field {
	case "TypeMeta":
		return opdSrcTag{Inline: true}
	case "ObjectMeta", "ListMeta":
		return opdSrcTag{Name: "metadata", Omit: true}
	}
	return opdSrcTag{Name: opdSrcJSONName(field), Omit: true}
}

// opdSrcJSONName guesses a field's JSON name from Go's: APIVersion is apiVersion, PodIP is podIP,
// ExternalIPs is externalIPs, UID is uid, IPs is ips.
func opdSrcJSONName(f string) string {
	n := 0
	for n < len(f) && (unicode.IsUpper(rune(f[n])) || (n > 0 && unicode.IsDigit(rune(f[n])))) {
		n++
	}
	if n > 1 && n < len(f) && unicode.IsLower(rune(f[n])) && !(f[n] == 's' && (n+1 == len(f) || unicode.IsUpper(rune(f[n+1])))) {
		n--
	}
	return strings.ToLower(f[:n]) + f[n:]
}

// opdSrcWarm are the packages whose values are on the page at the first stop.
var opdSrcWarm = []string{"k8s.io/api/core/v1", "k8s.io/apimachinery/pkg/apis/meta/v1", "k8s.io/api/apps/v1", "k8s.io/apimachinery/pkg/api/resource",
	"k8s.io/apimachinery/pkg/util/intstr", "k8s.io/api/batch/v1", "k8s.io/api/policy/v1", "k8s.io/apimachinery/pkg/types", "sigs.k8s.io/controller-runtime/pkg/reconcile"}

// warmTags reads them ahead, so that no stop waits for a file.
func (ix *opdSourceIndex) warmTags() {
	for _, p := range opdSrcWarm {
		if ix.pkgAt(p, false) == nil {
			return // none are there
		}
	}
}

// ---------------------------------------------------------------- types, as far as the text says

// opdGoT is a type as written, and the file its names mean something in.
type opdGoT struct {
	e     ast.Expr
	w     *opdSrcWhole
	multi []opdGoT // a call's results, when more than one
	bind  map[string]opdGoT
}

func (t opdGoT) known() bool { return t.e != nil || len(t.multi) > 0 }

type opdTyper struct {
	ix    *opdSourceIndex
	cold  bool // look at no dependency that is not read yet
	depth int
}

func (f *opdSrcFile) unit() *opdSrcWhole { return &opdSrcWhole{file: f, fset: f.fset, ast: f.ast} }

func (ty *opdTyper) of(w *opdSrcWhole, e ast.Expr) opdGoT {
	if ty.depth > 24 || w == nil {
		return opdGoT{}
	}
	ty.depth++
	defer func() { ty.depth-- }()
	switch e := e.(type) {
	case *ast.ParenExpr:
		return ty.of(w, e.X)
	case *ast.Ident:
		return ty.ident(w, e)
	case *ast.BasicLit:
		n := map[token.Token]string{token.STRING: "string", token.INT: "int", token.FLOAT: "float64", token.CHAR: "rune"}[e.Kind]
		return opdGoT{e: ast.NewIdent(n), w: w}
	case *ast.CompositeLit:
		if e.Type != nil {
			return opdGoT{e: e.Type, w: w}
		}
		return ty.elided(w, e)
	case *ast.FuncLit:
		return opdGoT{e: e.Type, w: w}
	case *ast.UnaryExpr:
		switch e.Op {
		case token.AND:
			if t := ty.of(w, e.X); t.e != nil {
				return opdGoT{e: &ast.StarExpr{X: t.e}, w: t.w, bind: t.bind}
			}
			return opdGoT{}
		case token.ARROW:
			if t := ty.under(ty.of(w, e.X)); t.e != nil {
				if c, ok := t.e.(*ast.ChanType); ok {
					return opdGoT{e: c.Value, w: t.w}
				}
			}
			return opdGoT{}
		case token.NOT:
			return opdGoT{e: ast.NewIdent("bool"), w: w}
		}
		return ty.of(w, e.X)
	case *ast.BinaryExpr:
		switch e.Op {
		case token.EQL, token.NEQ, token.LSS, token.GTR, token.LEQ, token.GEQ, token.LAND, token.LOR:
			return opdGoT{e: ast.NewIdent("bool"), w: w}
		}
		return ty.of(w, e.X)
	case *ast.StarExpr:
		t := ty.of(w, e.X)
		if s, ok := t.e.(*ast.StarExpr); ok {
			return opdGoT{e: s.X, w: t.w, bind: t.bind}
		}
		return opdGoT{}
	case *ast.SelectorExpr:
		if id, ok := e.X.(*ast.Ident); ok && !opdSrcLocal(w.ast, id) {
			if ip := w.file.importOf(ty.ix, id.Name); ip != "" {
				return ty.inPkg(ty.ix.pkgAt(ip, ty.cold), e.Sel.Name)
			}
		}
		_, t := ty.member(ty.of(w, e.X), e.Sel.Name, 0)
		return t
	case *ast.IndexExpr:
		x := ty.of(w, e.X)
		if _, ok := x.e.(*ast.FuncType); ok {
			return ty.instance(x, w, []ast.Expr{e.Index})
		}
		return ty.elem(x)
	case *ast.IndexListExpr:
		return ty.instance(ty.of(w, e.X), w, e.Indices)
	case *ast.SliceExpr:
		t := ty.of(w, e.X)
		if a, ok := t.e.(*ast.ArrayType); ok {
			return opdGoT{e: &ast.ArrayType{Elt: a.Elt}, w: t.w, bind: t.bind}
		}
		return t
	case *ast.TypeAssertExpr:
		if e.Type != nil {
			return opdGoT{e: e.Type, w: w}
		}
		return ty.of(w, e.X)
	case *ast.CallExpr:
		return ty.call(w, e)
	}
	return opdGoT{}
}

// isType says whether an expression names a type, so that what looks like a call converts.
func (ty *opdTyper) isType(w *opdSrcWhole, e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.ArrayType, *ast.MapType, *ast.FuncType, *ast.InterfaceType, *ast.StructType, *ast.ChanType:
		return true
	case *ast.ParenExpr:
		return ty.isType(w, e.X)
	case *ast.StarExpr:
		return ty.isType(w, e.X)
	case *ast.Ident:
		if e.Obj != nil && opdSrcLocal(w.ast, e) {
			return e.Obj.Kind == ast.Typ
		}
		if w.file.pkg != nil && w.file.pkg.types[e.Name] != nil {
			return true
		}
		switch e.Name {
		case "string", "bool", "byte", "rune", "error", "any", "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "uintptr", "float32", "float64":
			return true
		}
	case *ast.SelectorExpr:
		if id, ok := e.X.(*ast.Ident); ok && !opdSrcLocal(w.ast, id) {
			p := ty.ix.pkgAt(w.file.importOf(ty.ix, id.Name), ty.cold)
			return p != nil && p.types[e.Sel.Name] != nil
		}
	}
	return false
}

func (ty *opdTyper) call(w *opdSrcWhole, e *ast.CallExpr) opdGoT {
	if ty.isType(w, e.Fun) {
		return opdGoT{e: ast.Unparen(e.Fun), w: w}
	}
	if id, ok := e.Fun.(*ast.Ident); ok && !opdSrcLocal(w.ast, id) && (w.file.pkg == nil || w.file.pkg.funcs[id.Name] == nil) {
		switch id.Name {
		case "new":
			if len(e.Args) == 1 {
				return opdGoT{e: &ast.StarExpr{X: e.Args[0]}, w: w}
			}
		case "make":
			if len(e.Args) > 0 {
				return opdGoT{e: e.Args[0], w: w}
			}
		case "append", "min", "max":
			if len(e.Args) > 0 {
				return ty.of(w, e.Args[0])
			}
		case "len", "cap", "copy":
			return opdGoT{e: ast.NewIdent("int"), w: w}
		}
		return opdGoT{}
	}
	fun := ty.of(w, e.Fun)
	t := ty.under(fun)
	ft, ok := t.e.(*ast.FuncType)
	if !ok || ft.Results == nil {
		return opdGoT{}
	}
	bind := fun.bind
	if ft.TypeParams != nil && bind == nil {
		// What a type parameter stands for is seen from the arguments: T, *T and []T.
		bind = map[string]opdGoT{}
		tp := map[string]bool{}
		for _, f := range ft.TypeParams.List {
			for _, n := range f.Names {
				tp[n.Name] = true
			}
		}
		i := 0
		for _, f := range ft.Params.List {
			for range max(1, len(f.Names)) {
				if i < len(e.Args) {
					p := f.Type
					if v, ok := p.(*ast.Ellipsis); ok {
						p = v.Elt
					}
					a := ty.of(w, e.Args[i])
					if s, ok := p.(*ast.StarExpr); ok {
						p = s.X
						if x, ok := a.e.(*ast.StarExpr); ok {
							a.e = x.X
						} else {
							a = opdGoT{}
						}
					} else if s, ok := p.(*ast.ArrayType); ok {
						p, a = s.Elt, ty.elem(a)
					}
					if id, ok := p.(*ast.Ident); ok && tp[id.Name] && a.e != nil && bind[id.Name].e == nil {
						bind[id.Name] = a
					}
				}
				i++
			}
		}
	}
	var out []opdGoT
	for _, f := range ft.Results.List {
		r := opdGoT{e: f.Type, w: t.w}
		if len(bind) > 0 {
			r = opdSrcBind(r, bind)
		}
		for range max(1, len(f.Names)) {
			out = append(out, r)
		}
	}
	if len(out) == 1 {
		return out[0]
	}
	return opdGoT{multi: out}
}

// opdSrcBind puts what a type parameter stands for in its place: T, *T, []T.
func opdSrcBind(t opdGoT, bind map[string]opdGoT) opdGoT {
	switch e := t.e.(type) {
	case *ast.Ident:
		if b, ok := bind[e.Name]; ok {
			return b
		}
	case *ast.StarExpr:
		if in := opdSrcBind(opdGoT{e: e.X, w: t.w}, bind); in.e != e.X {
			return opdGoT{e: &ast.StarExpr{X: in.e}, w: in.w}
		}
	case *ast.ArrayType:
		if in := opdSrcBind(opdGoT{e: e.Elt, w: t.w}, bind); in.e != e.Elt {
			return opdGoT{e: &ast.ArrayType{Elt: in.e}, w: in.w}
		}
	}
	return t
}

func (ty *opdTyper) instance(t opdGoT, w *opdSrcWhole, args []ast.Expr) opdGoT {
	ft, ok := t.e.(*ast.FuncType)
	if !ok || ft.TypeParams == nil {
		return t
	}
	t.bind = map[string]opdGoT{}
	i := 0
	for _, f := range ft.TypeParams.List {
		for _, n := range f.Names {
			if i < len(args) {
				t.bind[n.Name] = opdGoT{e: args[i], w: w}
			}
			i++
		}
	}
	return t
}

func (ty *opdTyper) ident(w *opdSrcWhole, id *ast.Ident) opdGoT {
	if !opdSrcLocal(w.ast, id) {
		return ty.inPkg(w.file.pkg, id.Name)
	}
	at := func(names []*ast.Ident) int {
		for i, n := range names {
			if n.Name == id.Name {
				return i
			}
		}
		return -1
	}
	switch d := id.Obj.Decl.(type) {
	case *ast.Field:
		if v, ok := d.Type.(*ast.Ellipsis); ok {
			return opdGoT{e: &ast.ArrayType{Elt: v.Elt}, w: w}
		}
		if id.Obj.Kind == ast.Typ {
			return opdGoT{}
		}
		return opdGoT{e: d.Type, w: w}
	case *ast.ValueSpec:
		if d.Type != nil {
			return opdGoT{e: d.Type, w: w}
		}
		return ty.nth(w, d.Values, at(d.Names))
	case *ast.AssignStmt:
		names := make([]*ast.Ident, len(d.Lhs))
		for i, l := range d.Lhs {
			if n, ok := l.(*ast.Ident); ok {
				names[i] = n
			} else {
				names[i] = ast.NewIdent("_")
			}
		}
		i := at(names)
		if len(d.Rhs) == 1 {
			if r, ok := d.Rhs[0].(*ast.UnaryExpr); ok && r.Op == token.RANGE {
				return ty.ranged(ty.of(w, r.X), i)
			}
			if a, ok := d.Rhs[0].(*ast.TypeAssertExpr); ok && a.Type == nil {
				return ty.switched(w, d, id, a)
			}
		}
		return ty.nth(w, d.Rhs, i)
	}
	return opdGoT{}
}

func (ty *opdTyper) nth(w *opdSrcWhole, rhs []ast.Expr, i int) opdGoT {
	if i < 0 || len(rhs) == 0 {
		return opdGoT{}
	}
	if len(rhs) > 1 || i == 0 {
		if i >= len(rhs) {
			return opdGoT{}
		}
		t := ty.of(w, rhs[i])
		if len(t.multi) > 0 {
			return t.multi[0]
		}
		return t
	}
	switch ast.Unparen(rhs[0]).(type) {
	case *ast.TypeAssertExpr, *ast.IndexExpr, *ast.UnaryExpr:
		return opdGoT{e: ast.NewIdent("bool"), w: w}
	}
	if t := ty.of(w, rhs[0]); i < len(t.multi) {
		return t.multi[i]
	}
	return opdGoT{}
}

// switched is the type a type switch's variable has in the clause it is used in.
func (ty *opdTyper) switched(w *opdSrcWhole, d *ast.AssignStmt, id *ast.Ident, a *ast.TypeAssertExpr) opdGoT {
	out := ty.of(w, a.X)
	ast.Inspect(w.ast, func(n ast.Node) bool {
		if n == nil || n.Pos() > id.Pos() || n.End() < id.End() {
			return false
		}
		if s, ok := n.(*ast.TypeSwitchStmt); ok && s.Assign == ast.Stmt(d) {
			for _, c := range s.Body.List {
				if c := c.(*ast.CaseClause); c.Pos() <= id.Pos() && id.End() <= c.End() && len(c.List) == 1 {
					out = opdGoT{e: c.List[0], w: w}
				}
			}
			return false
		}
		return true
	})
	return out
}

func (ty *opdTyper) ranged(t opdGoT, i int) opdGoT {
	t = ty.under(t)
	intT := opdGoT{e: ast.NewIdent("int"), w: t.w}
	switch e := t.e.(type) {
	case *ast.ArrayType:
		if i == 0 {
			return intT
		}
		return opdGoT{e: e.Elt, w: t.w}
	case *ast.MapType:
		if i == 0 {
			return opdGoT{e: e.Key, w: t.w}
		}
		return opdGoT{e: e.Value, w: t.w}
	case *ast.ChanType:
		return opdGoT{e: e.Value, w: t.w}
	case *ast.Ident:
		return intT
	}
	return opdGoT{}
}

func (ty *opdTyper) elem(t opdGoT) opdGoT {
	t = ty.under(t)
	if s, ok := t.e.(*ast.StarExpr); ok {
		t = ty.under(opdGoT{e: s.X, w: t.w})
	}
	switch e := t.e.(type) {
	case *ast.ArrayType:
		return opdGoT{e: e.Elt, w: t.w}
	case *ast.MapType:
		return opdGoT{e: e.Value, w: t.w}
	}
	return opdGoT{}
}

// elided is the type of {…} inside a slice's or map's literal.
func (ty *opdTyper) elided(w *opdSrcWhole, lit *ast.CompositeLit) opdGoT {
	p := opdSrcPath(w.ast, lit.Pos())
	for i, n := range p {
		if n != ast.Node(lit) {
			continue
		}
		for i--; i >= 0; i-- {
			if up, ok := p[i].(*ast.CompositeLit); ok {
				t := ty.elem(ty.of(w, up))
				if s, ok := t.e.(*ast.StarExpr); ok {
					t.e = s.X
				}
				return t
			}
		}
	}
	return opdGoT{}
}

// inPkg is the type of a package's function, variable or constant; of a type, the type.
func (ty *opdTyper) inPkg(p *opdSrcPkg, name string) opdGoT {
	if p == nil {
		return opdGoT{}
	}
	if fn := p.funcs[name]; fn != nil {
		return opdGoT{e: fn.decl.Type, w: fn.file.unit()}
	}
	if v := p.vals[name]; v != nil {
		if v.spec.Type != nil {
			return opdGoT{e: v.spec.Type, w: v.file.unit()}
		}
		return ty.nth(v.file.unit(), v.spec.Values, v.i)
	}
	return opdGoT{}
}

// base takes pointers off and names the type: the package and the name in it.
func (ty *opdTyper) base(t opdGoT) (*opdSrcPkg, string) {
	e := t.e
	for {
		switch x := e.(type) {
		case *ast.StarExpr:
			e = x.X
		case *ast.ParenExpr:
			e = x.X
		case *ast.IndexExpr:
			e = x.X
		case *ast.IndexListExpr:
			e = x.X
		case *ast.Ident:
			if t.w == nil || opdSrcLocal(t.w.ast, x) || t.w.file.pkg == nil || t.w.file.pkg.types[x.Name] == nil {
				return nil, x.Name
			}
			return t.w.file.pkg, x.Name
		case *ast.SelectorExpr:
			id, ok := x.X.(*ast.Ident)
			if !ok || t.w == nil {
				return nil, ""
			}
			return ty.ix.pkgAt(t.w.file.importOf(ty.ix, id.Name), ty.cold), x.Sel.Name
		default:
			return nil, ""
		}
	}
}

// under is what a named type stands for. A pointer stays one.
func (ty *opdTyper) under(t opdGoT) opdGoT {
	for range 8 {
		switch t.e.(type) {
		case *ast.Ident, *ast.SelectorExpr, *ast.IndexExpr, *ast.IndexListExpr, *ast.ParenExpr:
		default:
			return t
		}
		p, name := ty.base(t)
		if p == nil || p.types[name] == nil {
			return t
		}
		t = opdGoT{e: p.types[name].spec.Type, w: p.types[name].file.unit()}
	}
	return t
}

// opdSrcSite is where a name is declared.
type opdSrcSite struct {
	file *opdSrcFile
	line int
	col  int // from 0
	kind string
	fn   *opdSrcFunc
	doc  string
	face bool // in an interface
}

func (w *opdSrcWhole) site(p token.Pos, kind string) *opdSrcSite {
	at := w.fset.Position(p)
	return &opdSrcSite{file: w.file, line: at.Line, col: at.Column - 1, kind: kind}
}

func (fn *opdSrcFunc) site() *opdSrcSite {
	s := fn.file.unit().site(fn.decl.Name.Pos(), "func")
	if fn.recv != "" {
		s.kind = "method"
	}
	s.fn, s.doc = fn, fn.Doc
	return s
}

// member finds a field or method, through what is embedded.
func (ty *opdTyper) member(t opdGoT, name string, depth int) (*opdSrcSite, opdGoT) {
	if t.e == nil || depth > 6 {
		return nil, opdGoT{}
	}
	if s, ok := t.e.(*ast.StarExpr); ok {
		t.e = s.X
	}
	var fields *ast.FieldList
	face := false
	switch e := t.e.(type) {
	case *ast.StructType:
		fields = e.Fields
	case *ast.InterfaceType:
		fields, face = e.Methods, true
	default:
		p, tn := ty.base(t)
		if p == nil || p.types[tn] == nil {
			return nil, opdGoT{}
		}
		if m := p.methods[tn][name]; m != nil {
			return m.site(), opdGoT{e: m.decl.Type, w: m.file.unit()}
		}
		return ty.member(opdGoT{e: p.types[tn].spec.Type, w: p.types[tn].file.unit()}, name, depth+1)
	}
	for _, f := range fields.List {
		for _, n := range f.Names {
			if n.Name == name {
				s := t.w.site(n.Pos(), "field")
				if s.face = face; face {
					s.kind = "method"
				}
				s.doc = opdSrcDoc(f.Doc, f.Comment)
				return s, opdGoT{e: f.Type, w: t.w}
			}
		}
		if len(f.Names) == 0 && !face && opdSrcEmbedName(f.Type) == name {
			return t.w.site(f.Type.Pos(), "field"), opdGoT{e: f.Type, w: t.w}
		}
	}
	for _, f := range fields.List {
		if len(f.Names) == 0 {
			if s, r := ty.member(opdGoT{e: f.Type, w: t.w}, name, depth+1); s != nil {
				return s, r
			}
		}
	}
	return nil, opdGoT{}
}

// opdSrcPath is every node a position is in, the file first.
func opdSrcPath(a *ast.File, p token.Pos) []ast.Node {
	var out []ast.Node
	ast.Inspect(a, func(n ast.Node) bool {
		if n == nil || p < n.Pos() || p >= n.End() {
			return false
		}
		out = append(out, n)
		return true
	})
	return out
}

// ---------------------------------------------------------------- go to definition

type opdDef struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Col    int    `json:"col"`
	Func   string `json:"func,omitempty"` // Delve's spec, for a function or method
	Name   string `json:"name"`
	Kind   string `json:"kind"` // func | method | type | field | const | var | param | import
	Text   string `json:"text"`
	Doc    string `json:"doc,omitempty"`
	Approx bool   `json:"approx,omitempty"` // found by name alone
}

func (s *opdSrcSite) def(name string, approx bool) opdDef {
	d := opdDef{File: s.file.path, Line: s.line, Col: s.col, Name: name, Kind: s.kind, Text: strings.TrimSpace(s.file.lineText(s.line)), Doc: s.doc, Approx: approx}
	if s.fn != nil {
		d.Func = s.fn.Spec
	}
	return d
}

var (
	errOpdNoFile  = errors.New("that file is not in the source")
	errOpdNoIdent = errors.New("there is no name at that place")
)

// Def finds where the name at a place is declared; line from 1, col from 0 as the browser counts.
// why says what stands in the way when nothing is found.
func (ix *opdSourceIndex) Def(file string, line, col int) (defs []opdDef, why string, err error) {
	f := ix.fileOf(file)
	if f == nil {
		return nil, "", errOpdNoFile
	}
	w := ix.body(f)
	if w == nil {
		return nil, "", errOpdNoFile
	}
	tf := w.fset.File(w.ast.FileStart)
	if tf == nil || line < 1 || line > tf.LineCount() {
		return nil, "", errOpdNoIdent
	}
	pos := tf.LineStart(line) + token.Pos(opdSrcBytes(f.lineText(line), col))
	if int(pos)-tf.Base() > tf.Size() {
		return nil, "", errOpdNoIdent
	}
	path := opdSrcPath(w.ast, pos)
	if n := len(path); (n == 0 || !opdSrcIsName(path[n-1])) && pos > tf.Pos(0) {
		path = opdSrcPath(w.ast, pos-1) // just after the name's last letter
	}
	if len(path) == 0 {
		return nil, "", errOpdNoIdent
	}
	ty := &opdTyper{ix: ix}
	last := path[len(path)-1]
	parent := func(i int) ast.Node {
		if len(path) > i {
			return path[len(path)-1-i]
		}
		return nil
	}
	if im, ok := parent(1).(*ast.ImportSpec); ok {
		return ix.defImport(im)
	}
	id, ok := last.(*ast.Ident)
	if !ok {
		return nil, "", errOpdNoIdent
	}
	one := func(s *opdSrcSite) ([]opdDef, string, error) { return []opdDef{s.def(id.Name, false)}, "", nil }
	inPkg := func(ipath string) ([]opdDef, string, error) {
		p := ix.pkgAt(ipath, false)
		if p == nil {
			return nil, "The source of " + ipath + " is not on this cluster.", nil
		}
		if s := p.site(id.Name); s != nil {
			return one(s)
		}
		return nil, id.Name + " is not declared in the files of " + ipath + " that were built.", nil
	}
	if sel, ok := parent(1).(*ast.SelectorExpr); ok && sel.Sel == id {
		if x, ok := sel.X.(*ast.Ident); ok && !opdSrcLocal(w.ast, x) {
			if ip := f.importOf(ix, x.Name); ip != "" {
				return inPkg(ip)
			}
		}
		t := ty.of(w, sel.X)
		if !t.known() && ty.isType(w, sel.X) {
			t = opdGoT{e: sel.X, w: w} // a method expression
		}
		s, _ := ty.member(t, id.Name, 0)
		if s == nil {
			defs = ix.byName(id.Name, nil)
			if len(defs) == 0 {
				why = "What it is called on is not known from the text, and nothing in the operator's own code has this name."
			}
			return defs, why, nil
		}
		defs = []opdDef{s.def(id.Name, false)}
		if s.face { // who implements it
			for _, d := range ix.byName(id.Name, s) {
				if d.Kind == "method" {
					defs = append(defs, d)
				}
			}
		}
		return defs, "", nil
	}
	if kv, ok := parent(1).(*ast.KeyValueExpr); ok && kv.Key == ast.Expr(id) {
		if lit, ok := parent(2).(*ast.CompositeLit); ok {
			t := ty.of(w, lit)
			if s, _ := ty.member(t, id.Name, 0); s != nil {
				return one(s)
			}
			if u := ty.under(t); u.e != nil {
				if _, ok := u.e.(*ast.MapType); !ok && id.Obj == nil {
					return ix.byName(id.Name, nil), "", nil
				}
			} else if id.Obj == nil && f.pkg.site(id.Name) == nil {
				return ix.byName(id.Name, nil), "", nil
			}
		}
	}
	if fd, ok := parent(1).(*ast.FuncDecl); ok && fd.Name == id {
		return one(w.site(id.Pos(), "func"))
	}
	if opdSrcLocal(w.ast, id) {
		kind := "var"
		if _, ok := id.Obj.Decl.(*ast.Field); ok {
			kind = "param"
		}
		switch id.Obj.Kind {
		case ast.Con:
			kind = "const"
		case ast.Typ:
			kind = "type"
		}
		return one(w.site(id.Obj.Pos(), kind))
	}
	if ip := f.importOf(ix, id.Name); ip != "" {
		for _, im := range w.ast.Imports {
			if p, _ := strconv.Unquote(im.Path.Value); p == ip {
				return ix.defImport(im)
			}
		}
	}
	if s := f.pkg.site(id.Name); s != nil {
		return one(s)
	}
	if opdSrcBuiltin[id.Name] {
		return nil, id.Name + " is part of the Go language.", nil
	}
	return ix.byName(id.Name, nil), "", nil
}

func opdSrcIsName(n ast.Node) bool {
	switch n.(type) {
	case *ast.Ident, *ast.BasicLit:
		return true
	}
	return false
}

// opdSrcBytes turns a column as the browser counts (UTF-16) into bytes.
func opdSrcBytes(line string, col int) int {
	n := 0
	for i, r := range line {
		if n >= col {
			return i
		}
		if n++; r > 0xffff {
			n++
		}
	}
	return len(line)
}

func (ix *opdSourceIndex) defImport(im *ast.ImportSpec) ([]opdDef, string, error) {
	ip, _ := strconv.Unquote(im.Path.Value)
	p := ix.pkgAt(ip, false)
	if p == nil || len(p.files) == 0 {
		return nil, "The source of " + ip + " is not on this cluster.", nil
	}
	best := p.files[0]
	for _, f := range p.files {
		if b := path.Base(f.path); b == "doc.go" || b == p.name+".go" {
			best = f
			break
		}
	}
	return []opdDef{best.unit().site(best.ast.Name.Pos(), "import").def(p.name, false)}, "", nil
}

// site is where a package declares a name.
func (p *opdSrcPkg) site(name string) *opdSrcSite {
	if p == nil {
		return nil
	}
	if fn := p.funcs[name]; fn != nil {
		return fn.site()
	}
	if t := p.types[name]; t != nil {
		s := t.file.unit().site(t.spec.Name.Pos(), "type")
		s.doc = t.doc
		return s
	}
	if v := p.vals[name]; v != nil {
		k := "var"
		if v.konst {
			k = "const"
		}
		return v.file.unit().site(v.ident.Pos(), k)
	}
	return nil
}

// byName is every method and field of the operator's own types with a name: all that can be said
// when the type is not known.
func (ix *opdSourceIndex) byName(name string, not *opdSrcSite) []opdDef {
	var out []opdDef
	for _, fn := range ix.named[name] {
		if fn.recv != "" {
			if s := fn.site(); not == nil || s.file != not.file || s.line != not.line {
				out = append(out, s.def(name, true))
			}
		}
	}
	for _, p := range ix.order {
		f := ix.files[p]
		if f.pkg == nil {
			continue
		}
		for _, t := range f.pkg.types {
			if t.file != f {
				continue
			}
			if st, ok := t.spec.Type.(*ast.StructType); ok {
				for _, fl := range st.Fields.List {
					for _, n := range fl.Names {
						if n.Name == name {
							out = append(out, f.unit().site(n.Pos(), "field").def(name, true))
						}
					}
				}
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		return out[i].Line < out[j].Line
	})
	return out[:min(len(out), 20)]
}

// ---------------------------------------------------------------- callers and callees

type opdCallSite struct {
	Func   string `json:"func"` // Delve's spec when it is the operator's own
	File   string `json:"file,omitempty"`
	Line   int    `json:"line,omitempty"`
	At     int    `json:"at,omitempty"` // for what it calls: the line of the call
	Text   string `json:"text,omitempty"`
	Own    bool   `json:"own"`
	Ref    bool   `json:"ref,omitempty"` // handed on, not called there
	Approx bool   `json:"approx,omitempty"`
}

// opdSrcBudget bounds the reading of types for one request; what is left is told by name alone.
const opdSrcBudget = 120 * time.Millisecond

// recvOf is the type a call's receiver has: its package and name, and whether it is an interface.
func (ix *opdSourceIndex) recvOf(fn *opdSrcFunc, c opdSrcCall) (p *opdSrcPkg, typ string, face, known bool) {
	w := ix.body(fn.file)
	if w == nil {
		return nil, "", false, false
	}
	tf := w.fset.File(w.ast.FileStart)
	path := opdSrcPath(w.ast, tf.Pos(int(c.off)))
	if len(path) < 2 {
		return nil, "", false, false
	}
	sel, ok := path[len(path)-2].(*ast.SelectorExpr)
	if !ok {
		return nil, "", false, false
	}
	ty := &opdTyper{ix: ix, cold: true}
	t := ty.of(w, sel.X)
	if t.e == nil {
		return nil, "", false, false
	}
	// The method may come from something embedded: its site says whose it is.
	if s, _ := ty.member(t, c.name, 0); s != nil {
		if s.fn != nil {
			return s.fn.file.pkg, s.fn.recv, false, true
		}
		return nil, "", s.face, true
	}
	p, typ = ty.base(t)
	if typ == "" {
		return nil, "", false, false
	}
	if _, ok := t.e.(*ast.SelectorExpr); ok || p != nil {
		return p, typ, false, true
	}
	if s, ok := t.e.(*ast.StarExpr); ok {
		_, ok = s.X.(*ast.SelectorExpr)
		return p, typ, false, ok // a dependency's type, whose source is not read
	}
	return p, typ, false, false
}

func (ix *opdSourceIndex) Callers(spec string) (callers, calls []opdCallSite, fn *opdFunc) {
	to := ix.find(spec)
	if to == nil {
		return nil, nil, nil
	}
	callers, calls = []opdCallSite{}, []opdCallSite{}
	until := time.Now().Add(opdSrcBudget)
	for _, from := range ix.funcs {
		for _, c := range from.calls {
			if c.name != to.Name {
				continue
			}
			approx := false
			switch {
			case c.plain:
				if to.recv != "" || from.Pkg != to.Pkg {
					continue
				}
			case c.pkg != "":
				if to.recv != "" || c.pkg != to.Pkg {
					continue
				}
			case to.recv == "":
				continue
			case c.own:
				if m := ix.method(from.file.pkg, from.recv, c.name, 0); m != nil && m != to {
					continue
				} else if m == nil {
					approx = true
				}
			default:
				approx = true
				if time.Now().Before(until) {
					if p, typ, face, known := ix.recvOf(from, c); known && !face {
						if p != to.file.pkg || typ != to.recv {
							continue
						}
						approx = false
					}
				}
			}
			callers = append(callers, opdCallSite{Func: from.Spec, File: from.File, Line: int(c.line), Own: true, Ref: c.ref, Approx: approx,
				Text: strings.TrimSpace(from.file.lineText(int(c.line)))})
		}
	}
	sort.SliceStable(callers, func(i, j int) bool { return !callers[i].Approx && callers[j].Approx })
	until = time.Now().Add(opdSrcBudget)
	for _, c := range to.calls {
		s := opdCallSite{At: int(c.line), Ref: c.ref}
		var fn *opdSrcFunc
		name := c.name
		switch {
		case c.plain:
			fn = to.file.pkg.funcs[c.name]
			s.Approx = fn == nil // a variable that holds a function
		case c.pkg != "":
			name = path.Base(c.pkg) + "." + c.name
			if p := ix.pkgAt(c.pkg, true); p != nil {
				fn = p.funcs[c.name]
				name = p.name + "." + c.name
			}
		case c.own:
			if fn = ix.method(to.file.pkg, to.recv, c.name, 0); fn == nil {
				name = c.x + "." + c.name
			}
		default:
			name = c.x + "." + c.name
			s.Approx = true
			if time.Now().Before(until) {
				if p, typ, face, known := ix.recvOf(to, c); known {
					if s.Approx = face; !face {
						if p != nil {
							if fn = p.methods[typ][c.name]; fn == nil {
								name = p.name + "." + typ + "." + c.name
							}
						}
					}
				}
			}
			if fn == nil && s.Approx {
				if own := ix.methodsNamed(c.name); len(own) == 1 {
					fn = own[0]
				}
			}
		}
		s.Func = name
		if fn != nil {
			s.Func, s.File, s.Line, s.Own = fn.Spec, fn.File, fn.Line, fn.file.pkg.own
		}
		calls = append(calls, s)
	}
	return callers, calls, to.out()
}

func (ix *opdSourceIndex) methodsNamed(name string) []*opdSrcFunc {
	var out []*opdSrcFunc
	for _, fn := range ix.named[name] {
		if fn.recv != "" {
			out = append(out, fn)
		}
	}
	return out
}
