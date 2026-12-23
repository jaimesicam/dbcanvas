package main

import (
	"encoding/hex"
	"fmt"
	"math/big"
	"net"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// opdval.go: a Go value as Delve returns it, read as the page shows it. A time is a time, a Quantity
// an amount, an error its message, and a Kubernetes object one line that says how it is.
//
// The other halves: opdvalmask.go (what is hidden), opdvaldoc.go (the value as kubectl or Go would
// write it), opdvalerr.go (errors), opdvaldiff.go (what changed, search, against the cluster).

type opdReadOpts struct {
	Tags   *opdSourceIndex // nil: field names are guessed from Go's
	Reveal bool
	Depth  int // how many levels of Kids to fill; the rest is counted in More
	Now    time.Time

	// Offset is where in the slice the loaded elements start: x[64:128] is loaded with 64.
	Offset int
	// Secret says the value belongs to one that is hidden: pass opdValue.Secret of the parent when its
	// children are loaded on their own, and keep the name it had.
	Secret bool
	// Expr is the expression that names the value. When set, every value below gets its own.
	Expr string
	// Book remembers the secret values seen so far, so that a copy under another name is hidden too.
	// Share one between the calls of one stop. nil: only what this value holds itself.
	Book *opdSecretBook
}

// reflect.Kind as Delve sends it.
const (
	dkBool      = int(reflect.Bool)
	dkInt       = int(reflect.Int)
	dkUintptr   = int(reflect.Uintptr)
	dkFloat32   = int(reflect.Float32)
	dkFloat64   = int(reflect.Float64)
	dkComplex64 = int(reflect.Complex64)
	dkComplex   = int(reflect.Complex128)
	dkArray     = int(reflect.Array)
	dkChan      = int(reflect.Chan)
	dkFunc      = int(reflect.Func)
	dkInterface = int(reflect.Interface)
	dkMap       = int(reflect.Map)
	dkPtr       = int(reflect.Ptr)
	dkSlice     = int(reflect.Slice)
	dkString    = int(reflect.String)
	dkStruct    = int(reflect.Struct)
	dkUnsafe    = int(reflect.UnsafePointer)
	dkUint8     = int(reflect.Uint8)
)

// Delve's flags on a variable.
const (
	dfShadowed = 2
	dfConstant = 4
	dfFakeAddr = 32
)

const (
	opdTextMax   = 200     // characters of a value's line
	opdAbsurdLen = 1 << 36 // a length no value has: the variable is not set yet
)

// ---------------------------------------------------------------- finding one's way in a value

// opdBase is the value behind pointers and interfaces.
type opdBase struct {
	v      *dlvVariable
	ptr    bool // through at least one pointer
	iface  string
	null   bool
	absent bool // there is a value, and it was not loaded
}

func opdFollow(v *dlvVariable) (b opdBase) {
	b.v = v
	for i := 0; i < 8; i++ {
		x := b.v
		if x.Unreadable != "" {
			return b
		}
		switch x.Kind {
		case dkPtr:
			b.ptr = true
			if len(x.Children) == 0 {
				b.null = !x.OnlyAddr && (x.Value == "0" || x.Value == "")
				b.absent = !b.null
				return b
			}
			if x.Value == "0" || x.Children[0].Addr == 0 && opdBare(&x.Children[0]) {
				b.null = true
				return b
			}
			b.v = &x.Children[0]
		case dkInterface:
			b.iface = x.Type
			if len(x.Children) == 0 {
				b.null, b.absent = !x.OnlyAddr, x.OnlyAddr
				return b
			}
			if c := &x.Children[0]; c.Kind == 0 && c.Addr == 0 {
				b.null = true
				return b
			}
			b.v = &x.Children[0]
		default:
			b.absent = opdAbsent(x)
			return b
		}
		if b.v.OnlyAddr && len(b.v.Children) == 0 {
			b.absent = true
			return b
		}
	}
	return b
}

func opdBare(v *dlvVariable) bool { return len(v.Children) == 0 && v.Value == "" && v.Base == 0 }

// opdAbsent: the value has content and none of it was loaded (the depth limit was reached).
func opdAbsent(v *dlvVariable) bool {
	switch v.Kind {
	case dkStruct, dkSlice, dkArray, dkMap:
		return len(v.Children) == 0 && v.Len > 0
	}
	return v.OnlyAddr
}

// opdFieldOf goes down struct fields by their Go names, through pointers and interfaces.
func opdFieldOf(v *dlvVariable, path ...string) *dlvVariable {
	for _, name := range path {
		if v == nil {
			return nil
		}
		b := opdFollow(v)
		if b.null || b.absent || b.v.Kind != dkStruct {
			return nil
		}
		v = nil
		for i := range b.v.Children {
			if b.v.Children[i].Name == name {
				v = &b.v.Children[i]
				break
			}
		}
	}
	return v
}

// opdStr is the string or number at a field, "" when it is not there.
func opdStr(v *dlvVariable, path ...string) string {
	f := opdFieldOf(v, path...)
	if f == nil {
		return ""
	}
	b := opdFollow(f)
	if b.null || b.absent || b.v.Unreadable != "" || opdUnset(b.v) {
		return ""
	}
	return opdNumber(b.v)
}

// opdNumber takes Delve's description of a constant off a number: "net.cacheMaxAge (5000000000)".
func opdNumber(v *dlvVariable) string {
	s := v.Value
	if v.Kind >= dkInt && v.Kind <= dkUintptr && strings.HasSuffix(s, ")") {
		if i := strings.LastIndexByte(s, '('); i >= 0 {
			return s[i+1 : len(s)-1]
		}
	}
	return s
}

func opdInt(v *dlvVariable) int64 {
	if v == nil {
		return 0
	}
	s := opdNumber(opdFollow(v).v)
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		u, _ := strconv.ParseUint(s, 10, 64)
		return int64(u)
	}
	return n
}

// opdUnset sees a variable whose line has not run: its place on the stack still holds something else.
func opdUnset(v *dlvVariable) bool {
	switch v.Kind {
	case dkString, dkSlice:
		return v.Len < 0 || v.Len > opdAbsurdLen || v.Cap < 0
	}
	return false
}

func opdTypeOf(v *dlvVariable) string { return strings.TrimLeft(v.Type, "*") }

func opdIsBytes(v *dlvVariable) bool {
	if v.Kind != dkSlice && v.Kind != dkArray {
		return false
	}
	if len(v.Children) > 0 { // Delve gives every unsigned number the same kind: only the type tells
		c := &v.Children[0]
		return c.Type == "uint8" || c.RealType == "uint8" || c.Kind == dkUint8
	}
	for _, t := range []string{v.Type, v.RealType} {
		if i := strings.IndexByte(t, ']'); strings.HasPrefix(t, "[") && i > 0 && (t[i+1:] == "uint8" || t[i+1:] == "byte") {
			return true
		}
	}
	return false
}

func opdBytesOf(v *dlvVariable) []byte {
	out := make([]byte, 0, len(v.Children))
	for i := range v.Children {
		n, _ := strconv.ParseUint(opdNumber(&v.Children[i]), 10, 8)
		out = append(out, byte(n))
	}
	return out
}

// ---------------------------------------------------------------- types, short

var (
	opdPathType   = regexp.MustCompile(`((?:[\w.~%-]+/)+)([\w%-]+(?:\.[\w%-]+)*?)\.([A-Za-z_(])`)
	opdVersionDir = regexp.MustCompile(`^v\d+((alpha|beta)\d+)?$`)
)

// opdPkgName is the name a package goes by in the operators' own imports: corev1, metav1, pxcv1.
func opdPkgName(imp string) string {
	imp = strings.ReplaceAll(imp, "%2e", ".")
	parts := strings.Split(strings.Trim(imp, "/"), "/")
	last := parts[len(parts)-1]
	if len(parts) == 1 || !opdVersionDir.MatchString(last) {
		if i := strings.LastIndex(last, ".v"); i > 0 { // gopkg.in/inf.v0
			last = last[:i]
		}
		return last
	}
	prev := parts[len(parts)-2]
	switch prev {
	case "pgv2.percona.com":
		return "pgv2"
	case "postgres-operator.crunchydata.com":
		return "crunchy" + last
	}
	if strings.HasPrefix(imp, "k8s.io/") || strings.Contains(imp, "/api/") || strings.Contains(imp, "/apis/") {
		return prev + last
	}
	return prev
}

func opdShortType(t string) string {
	if strings.Contains(t, "/") {
		t = opdPathType.ReplaceAllStringFunc(t, func(m string) string {
			p := opdPathType.FindStringSubmatch(m)
			return opdPkgName(p[1]+p[2]) + "." + p[3]
		})
		if i := strings.Index(t, "[go.shape."); i > 0 {
			t = t[:i] + "[…]" + t[strings.LastIndexByte(t, ']')+1:]
		}
	}
	return strings.ReplaceAll(t, "interface {}", "any")
}

// opdSplitType takes a named type apart: its import path and its name.
func opdSplitType(t string) (imp, name string) {
	t = strings.TrimLeft(t, "*")
	if i := strings.IndexByte(t, '['); i > 0 {
		t = t[:i]
	}
	i := strings.LastIndexByte(t, '.')
	if i < 0 || strings.HasPrefix(t, "[") || strings.HasPrefix(t, "map[") {
		return "", t
	}
	return t[:i], t[i+1:]
}

// ---------------------------------------------------------------- reading

type opdReader struct {
	o    opdReadOpts
	mask opdMasker
	nest int // previews inside previews
}

// opdRead turns one Delve value into what the page draws. Ref is the session's to fill.
func opdRead(v dlvVariable, o opdReadOpts) opdValue {
	r := newOpdReader(o)
	at := opdSpot{name: v.Name, hidden: o.Secret && !o.Reveal}
	r.mask.learn(&v)
	return r.read(&v, at, o.Expr, o.Depth, o.Offset)
}

// opdReadAll reads the values of one frame together: a secret one of them holds is hidden in all.
func opdReadAll(vars []dlvVariable, o opdReadOpts) []opdValue {
	if o.Book == nil {
		o.Book = &opdSecretBook{}
	}
	r := newOpdReader(o)
	for i := range vars {
		r.mask.learn(&vars[i])
	}
	out := make([]opdValue, 0, len(vars))
	for i := range vars {
		e := o.Expr
		if e == "" {
			e = vars[i].Name
		}
		out = append(out, r.read(&vars[i], opdSpot{name: vars[i].Name}, e, o.Depth, 0))
	}
	return out
}

func newOpdReader(o opdReadOpts) *opdReader {
	r := &opdReader{o: o, mask: opdMasker{off: o.Reveal, book: o.Book}}
	if r.mask.book == nil {
		r.mask.book = &opdSecretBook{}
	}
	return r
}

func (r *opdReader) read(v *dlvVariable, at opdSpot, expr string, depth, from int) opdValue {
	b := opdFollow(v)
	x := b.v
	out := opdValue{Name: at.name, Type: opdShortType(v.Type), Expr: expr, Shadowed: v.Flags&dfShadowed != 0, V: x}
	if x.Unreadable != "" && v.Flags&16 != 0 && strings.Contains(x.Unreadable, "interface type") {
		out.Text = "(not set yet)" // a result before the function has written it
		return out
	}
	if x.Unreadable != "" {
		out.Text = "(cannot be read: " + opdCut(x.Unreadable, 120) + ")"
		return out
	}
	if b.iface != "" && !b.null {
		// An interface shows the type of what is in it.
		t := v
		for len(t.Children) > 0 && (t.Kind == dkInterface || t.Kind == dkPtr && t.Children[0].Kind == dkInterface) {
			t = &t.Children[0]
		}
		if t.Type != "" && t.Type != "void" {
			out.Type = opdShortType(t.Type)
		}
	}
	if b.null {
		out.Text, out.Nil = "nil", true
		return out
	}
	if opdUnset(x) {
		out.Text = "(not set yet)"
		return out
	}
	hide := r.mask.hides(x, at)
	if hide == opdHideAll {
		out.Secret, out.Text = true, orDefault(at.as, k8sMasked)
		return out
	}
	if hide == opdHideKids {
		out.Secret, at.hidden = true, true
	}
	if b.absent {
		out.Text, out.More = "(not loaded)", 1
		if x.Kind == dkMap || x.Kind == dkSlice || x.Kind == dkArray {
			out.Text = opdCount(x) + ", not loaded"
		}
		if x.Len > 1 {
			out.More = int(min(x.Len, 1<<31-1))
		}
		return out
	}

	leaf, masked := false, r.mask.masked
	if b.iface == "error" || opdKnownError(x) {
		out.Reader = "error"
		text, layers := opdErrRead(v)
		out.Text = opdCut(r.mask.err(text), 2000)
		if len(layers) > 1 {
			out.Rows = [][]string{{"Message", "Type"}}
			for _, l := range layers {
				out.Rows = append(out.Rows, []string{r.mask.err(l.Name), l.Type})
			}
		}
		leaf = x.Kind != dkStruct && x.Kind != dkSlice
	} else {
		out.Text, out.Reader, leaf = r.special(x, at, &out)
	}
	if out.Text == "" {
		out.Text, leaf = r.plain(x, at, &out)
	}
	if out.Reader == "" && b.ptr {
		out.Reader = "pointer"
	}
	if leaf {
		out.Secret = out.Secret || r.mask.masked > masked // a part of the text is hidden
		out.Edit = !b.ptr && b.iface == "" && !out.Secret && opdEditable(x)
		return out
	}

	kids := r.kidsOf(v, at, expr, from)
	total := len(kids)
	switch x.Kind {
	case dkMap, dkSlice, dkArray:
		total = int(min(x.Len, 1<<31-1))
	case dkStruct:
		total += max(0, int(x.Len)-len(x.Children))
	}
	if depth > 0 {
		for _, k := range kids {
			o := r.read(k.v, k.at, k.expr, depth-1, 0)
			o.Seg = k.seg
			out.Kids = append(out.Kids, o)
		}
	}
	out.More = max(0, total-len(out.Kids)-from)
	return out
}

func opdEditable(v *dlvVariable) bool {
	if v.Addr == 0 || v.Flags&(dfConstant|dfFakeAddr) != 0 || v.Kind == dkString && int64(len(v.Value)) < v.Len {
		return false // a text that was cut would be written back cut
	}
	return v.Kind >= dkBool && v.Kind <= dkFloat64 || v.Kind == dkString
}

// opdKid is one child, in the order opdRead lists them.
type opdKid struct {
	v    *dlvVariable
	at   opdSpot
	seg  string
	expr string
	key  *dlvVariable // of a map
}

func (r *opdReader) kidsOf(v *dlvVariable, at opdSpot, expr string, from int) (out []opdKid) {
	// The expression goes through the same pointers and interfaces.
	x := v
	for i := 0; i < 8 && len(x.Children) > 0 && (x.Kind == dkPtr || x.Kind == dkInterface); i++ {
		if expr != "" {
			if x.Kind == dkInterface {
				expr += ".(data)"
			} else if x.Children[0].Kind != dkStruct {
				expr = "(*" + expr + ")"
			}
		}
		x = &x.Children[0]
	}
	add := func(c *dlvVariable, at opdSpot, seg string, writable bool) {
		k := opdKid{v: c, at: at, seg: seg}
		switch {
		case expr == "":
		case writable:
			k.expr = expr + seg
		case c.Addr != 0 && c.Type != "": // a map key that has no literal: by its address
			k.expr = fmt.Sprintf("*(*%q)(%#x)", c.Type, c.Addr)
		}
		out = append(out, k)
	}
	switch x.Kind {
	case dkStruct:
		spots := r.mask.fields(x, at)
		for i := range x.Children {
			if c := &x.Children[i]; c.Name != "_" {
				add(c, spots[i], "."+c.Name, true)
			}
		}
	case dkSlice, dkArray:
		spots := r.mask.elements(x, at)
		for i := range x.Children {
			n := "[" + strconv.Itoa(from+i) + "]"
			spots[i].name = n
			add(&x.Children[i], spots[i], n, true)
		}
	case dkMap:
		for i := 0; i+1 < len(x.Children); i += 2 {
			key := &x.Children[i]
			k := opdFollow(key).v
			name := opdKeyText(k)
			seg, writable := "["+name+"]", false
			switch {
			case k.Kind == dkString:
				seg, writable = "["+strconv.Quote(k.Value)+"]", int64(len(k.Value)) == k.Len && key.Kind == dkString
			case k.Kind >= dkBool && k.Kind <= dkUintptr:
				seg, writable = "["+opdNumber(k)+"]", key.Kind == k.Kind
			}
			add(&x.Children[i+1], r.mask.entry(x, at, name), seg, writable)
			out[len(out)-1].key = key
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].at.name < out[j].at.name })
	case dkFunc: // what a closure caught
		for i := range x.Children {
			c := &x.Children[i]
			out = append(out, opdKid{v: c, at: opdSpot{name: c.Name}, seg: "." + c.Name, expr: c.Name})
		}
	}
	return out
}

func opdKeyText(k *dlvVariable) string {
	switch {
	case k.Kind == dkString:
		return k.Value
	case k.Kind >= dkBool && k.Kind <= dkFloat64:
		return opdNumber(k)
	case k.Kind == dkStruct:
		if s, _, _ := newOpdReader(opdReadOpts{}).special(k, opdSpot{}, &opdValue{}); s != "" {
			return s
		}
		var parts []string
		for i := range k.Children {
			if s := opdKeyText(opdFollow(&k.Children[i]).v); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "/")
	}
	return opdShortType(k.Type)
}

// ---------------------------------------------------------------- the types with a reading

func (r *opdReader) special(x *dlvVariable, at opdSpot, out *opdValue) (text, reader string, leaf bool) {
	imp, name := opdSplitType(x.Type)
	switch opdTypeOf(x) {
	case "time.Time", "k8s.io/apimachinery/pkg/apis/meta/v1.Time", "k8s.io/apimachinery/pkg/apis/meta/v1.MicroTime":
		tm, ok := opdTimeOf(x)
		switch {
		case !ok:
			return "(not loaded)", "time", true
		case tm.IsZero():
			return "not set", "time", true
		}
		out.Raw = tm.Format(time.RFC3339Nano)
		return tm.Format(time.RFC3339) + r.age(tm), "time", true
	case "time.Duration":
		out.Raw = opdNumber(x)
		return time.Duration(opdInt(x)).String(), "duration", true
	case "k8s.io/apimachinery/pkg/apis/meta/v1.Duration":
		if d := opdFieldOf(x, "Duration"); d != nil {
			out.Raw = opdNumber(d)
			return time.Duration(opdInt(d)).String(), "duration", true
		}
	case "k8s.io/apimachinery/pkg/api/resource.Quantity":
		if q, ok := opdQuantity(x); ok {
			return q, "quantity", true
		}
		return "(not loaded)", "quantity", true
	case "k8s.io/apimachinery/pkg/util/intstr.IntOrString":
		if opdStr(x, "Type") == "1" {
			return strconv.Quote(r.mask.str(at.nameOf(), opdStr(x, "StrVal"), false)), "intstr", true
		}
		return orDefault(opdStr(x, "IntVal"), "0"), "intstr", true
	case "k8s.io/apimachinery/pkg/types.NamespacedName", "sigs.k8s.io/controller-runtime/pkg/reconcile.Request", "k8s.io/client-go/tools/cache.ObjectName":
		n := x
		if f := opdFieldOf(x, "NamespacedName"); f != nil {
			n = f
		}
		if s := opdNSName(opdStr(n, "Namespace"), opdStr(n, "Name")); s != "" {
			return s, "ref", false
		}
		if len(opdFollow(n).v.Children) > 0 {
			return "(no name)", "ref", false
		}
	case "k8s.io/api/core/v1.ObjectReference", "k8s.io/api/core/v1.TypedLocalObjectReference", "k8s.io/api/core/v1.TypedObjectReference",
		"k8s.io/apimachinery/pkg/apis/meta/v1.OwnerReference", "k8s.io/api/autoscaling/v2.CrossVersionObjectReference",
		"github.com/cert-manager/cert-manager/pkg/apis/meta/v1.IssuerReference", "github.com/cert-manager/cert-manager/pkg/apis/meta/v1.ObjectReference":
		if n := opdStr(x, "Name"); n != "" {
			s := strings.TrimSpace(opdStr(x, "Kind") + " " + opdNSName(opdStr(x, "Namespace"), n))
			if opdStr(x, "Controller") == "true" {
				s += ", its controller"
			}
			return s, "ref", false
		}
	case "k8s.io/api/core/v1.LocalObjectReference":
		if n := opdStr(x, "Name"); n != "" {
			return n, "ref", false
		}
	case "k8s.io/api/core/v1.SecretKeySelector", "k8s.io/api/core/v1.ConfigMapKeySelector":
		if k := opdStr(x, "Key"); k != "" {
			return "key " + k + " of " + strings.TrimSuffix(name, "KeySelector") + " " + orDefault(opdStr(x, "LocalObjectReference", "Name"), "(no name)"), "ref", false
		}
	case "k8s.io/apimachinery/pkg/runtime/schema.GroupVersionKind", "k8s.io/apimachinery/pkg/runtime/schema.GroupVersionResource",
		"k8s.io/apimachinery/pkg/runtime/schema.GroupKind", "k8s.io/apimachinery/pkg/runtime/schema.GroupResource", "k8s.io/apimachinery/pkg/runtime/schema.GroupVersion":
		gv := strings.Trim(opdStr(x, "Group")+"/"+opdStr(x, "Version"), "/")
		if s := strings.TrimSpace(orDefault(opdStr(x, "Kind"), opdStr(x, "Resource")) + " " + gv); s != "" {
			return s, "ref", false
		}
	case "sigs.k8s.io/controller-runtime/pkg/reconcile.Result":
		if d := time.Duration(opdInt(opdFieldOf(x, "RequeueAfter"))); d > 0 {
			return "run again in " + d.String(), "", false
		} else if opdStr(x, "Requeue") == "true" {
			return "run again now", "", false
		}
		return "nothing asked for", "", false
	case "k8s.io/api/core/v1.EnvVar":
		n := opdStr(x, "Name")
		if src := opdFieldOf(x, "ValueFrom"); src != nil && !opdFollow(src).null {
			for _, f := range [][2]string{{"SecretKeyRef", "Secret"}, {"ConfigMapKeyRef", "ConfigMap"}} {
				if k := opdStr(src, f[0], "Key"); k != "" {
					return n + " from key " + k + " of " + f[1] + " " + opdStr(src, f[0], "LocalObjectReference", "Name"), "", false
				}
			}
			if p := opdStr(src, "FieldRef", "FieldPath"); p != "" {
				return n + " from " + p, "", false
			}
			return n + " from elsewhere", "", false
		}
		if v := opdFieldOf(x, "Value"); v != nil {
			return opdCut(n+"="+r.mask.str(n, opdStr(x, "Value"), int64(len(v.Value)) < v.Len), opdTextMax), "", false
		}
	case "k8s.io/api/core/v1.Container", "k8s.io/api/core/v1.EphemeralContainerCommon":
		if n := opdStr(x, "Name"); n != "" {
			return strings.TrimSuffix(n+" · "+opdStr(x, "Image"), " · "), "", false
		}
	case "k8s.io/api/core/v1.ContainerStatus":
		s := "ready"
		if opdStr(x, "Ready") != "true" {
			s = orDefault(orDefault(opdStr(x, "State", "Waiting", "Reason"), opdStr(x, "State", "Terminated", "Reason")), "not ready")
		}
		if n := opdStr(x, "RestartCount"); n != "" && n != "0" {
			s += ", " + n + " " + plural(int(opdInt(opdFieldOf(x, "RestartCount"))), "restart", "restarts")
		}
		return opdStr(x, "Name") + " · " + s, "", false
	case "k8s.io/api/core/v1.VolumeMount":
		if p := opdStr(x, "MountPath"); p != "" {
			return opdStr(x, "Name") + " at " + p, "", false
		}
	case "k8s.io/api/core/v1.ContainerPort", "k8s.io/api/core/v1.ServicePort":
		p := orDefault(opdStr(x, "ContainerPort"), opdStr(x, "Port"))
		return strings.TrimSpace(opdStr(x, "Name") + " " + p + "/" + orDefault(opdStr(x, "Protocol"), "TCP")), "", false
	case "k8s.io/api/core/v1.Volume":
		if src := opdFieldOf(x, "VolumeSource"); src != nil {
			kids := opdFollow(src).v.Children
			for i := range kids {
				if c := &kids[i]; !opdFollow(c).null {
					n := orDefault(orDefault(opdStr(c, "SecretName"), opdStr(c, "LocalObjectReference", "Name")), opdStr(c, "ClaimName"))
					return strings.TrimSpace(opdStr(x, "Name") + " from " + c.Name + " " + n), "", false
				}
			}
		}
	case "k8s.io/api/core/v1.ResourceRequirements", "k8s.io/api/core/v1.VolumeResourceRequirements":
		var parts []string
		for _, f := range []string{"Requests", "Limits"} {
			if m := opdFieldOf(x, f); m != nil && m.Len > 0 {
				if len(m.Children) == 0 {
					parts = append(parts, strings.ToLower(f)+" not loaded")
				} else {
					parts = append(parts, strings.ToLower(f)+" "+r.pairs(m, opdSpot{name: f}))
				}
			}
		}
		return orDefault(strings.Join(parts, "; "), "nothing set"), "", false
	case "k8s.io/apimachinery/pkg/apis/meta/v1.LabelSelector":
		var parts []string
		if m := opdFieldOf(x, "MatchLabels"); m != nil && m.Len > 0 {
			parts = append(parts, r.pairs(m, opdSpot{name: "MatchLabels"}))
		}
		if m := opdFieldOf(x, "MatchExpressions"); m != nil && m.Len > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", m.Len, plural(int(m.Len), "expression", "expressions")))
		}
		return orDefault(strings.Join(parts, " and "), "everything"), "labels", false
	case "math/big.Int":
		if n := opdBig(x); n != nil {
			return n.String(), "", true
		}
	case "bytes.Buffer", "strings.Builder":
		if f := opdFieldOf(x, "buf"); f != nil {
			raw, off := opdBytesOf(f), int(opdInt(opdFieldOf(x, "off")))
			if off >= 0 && off <= len(raw) {
				return r.bytesText(raw[off:], f.Len-int64(off), at), "bytes", true
			}
		}
	case "net/url.URL":
		if s := opdStr(x, "Host") + opdStr(x, "Path"); s != "" {
			if sch := opdStr(x, "Scheme"); sch != "" {
				s = sch + "://" + s
			}
			if q := opdStr(x, "RawQuery"); q != "" {
				s += "?" + q
			}
			return r.mask.str("", s, false), "", false
		}
	case "net.TCPAddr", "net.UDPAddr":
		return opdAddrText(x), "", true
	case "github.com/go-logr/logr.Logger":
		return "logger", "", false
	}
	if opdIsBytes(x) {
		raw := opdBytesOf(x)
		if name == "IP" && imp == "net" && (len(raw) == 4 || len(raw) == 16) {
			return net.IP(raw).String(), "bytes", true
		}
		if x.Kind == dkSlice && x.Base == 0 && len(raw) == 0 {
			out.Nil = true
			return "nil", "bytes", true
		}
		return r.bytesText(raw, x.Len, at), "bytes", true
	}
	if imp == "sync" || imp == "internal/sync" || imp == "sync/atomic" {
		return opdSyncText(x, name), "", true
	}
	if imp == "context" && x.Kind == dkStruct {
		return r.contextText(x), "", false
	}
	if ref := opdRefIn(x); ref != nil {
		out.Object = ref
		return opdObjectLine(x, ref, r.o.Tags), "object", false
	}
	if items := opdListItems(x); items != nil {
		s := fmt.Sprintf("%s · %d", name, items.Len)
		if names := opdNames(items); names != "" {
			s += ": " + names
		}
		return opdCut(s, opdTextMax), "object", false
	}
	switch x.Kind {
	case dkSlice, dkArray:
		if rows := r.conditions(x); rows != nil {
			out.Rows = rows
			var parts []string
			for _, c := range rows[1:] {
				parts = append(parts, c[0]+"="+c[1])
			}
			return opdCut(strings.Join(parts, ", "), opdTextMax), "conditions", false
		}
	case dkStruct:
		if opdIsCondition(x) {
			s := opdStr(x, "Type") + "=" + opdStr(x, "Status")
			if s == "=" {
				return "(empty)", "", false
			}
			if why := orDefault(opdStr(x, "Reason"), opdStr(x, "Message")); why != "" {
				s += " · " + r.mask.str("", why, false)
			}
			return opdCut(s, opdTextMax), "", false
		}
	case dkMap:
		if len(x.Children) > 1 && x.Children[0].Kind == dkString && !at.hidden {
			switch {
			case x.Children[1].Kind == dkString:
				return r.pairs(x, at), "labels", false
			case opdTypeOf(&x.Children[1]) == "k8s.io/apimachinery/pkg/api/resource.Quantity":
				return r.pairs(x, at), "quantity", false
			}
		}
	}
	return "", "", false
}

// opdPart is a child by name, of anything: Delve gives a channel its runtime fields.
func opdPart(x *dlvVariable, name string) *dlvVariable {
	for i := range x.Children {
		if x.Children[i].Name == name {
			return &x.Children[i]
		}
	}
	return nil
}

func opdNSName(ns, name string) string {
	if ns == "" {
		return name
	}
	return ns + "/" + name
}

func opdNames(items *dlvVariable) string {
	b := opdFollow(items)
	var names []string
	for i := range b.v.Children {
		if n := opdStr(&b.v.Children[i], "ObjectMeta", "Name"); n != "" {
			names = append(names, n)
		}
	}
	return strings.Join(names, ", ")
}

func (r *opdReader) pairs(m *dlvVariable, at opdSpot) string {
	var parts []string
	for _, k := range r.kidsOf(m, at, "", 0) {
		t := r.read(k.v, k.at, "", 0, 0).Text
		if s, err := strconv.Unquote(t); err == nil && !strings.ContainsAny(s, "\n\r") {
			t = s
		}
		parts = append(parts, k.at.name+"="+t)
	}
	if rest := int(opdFollow(m).v.Len) - len(parts); rest > 0 {
		parts = append(parts, fmt.Sprintf("and %d more", rest))
	}
	return opdCut(strings.Join(parts, ", "), opdTextMax)
}

// ---------------------------------------------------------------- conditions

// opdIsCondition knows a condition by its shape: every operator has its own type of it.
func opdIsCondition(x *dlvVariable) bool {
	if _, name := opdSplitType(x.Type); !strings.HasSuffix(name, "Condition") {
		return false
	}
	return opdFieldOf(x, "Type") != nil && opdFieldOf(x, "Status") != nil
}

func (r *opdReader) conditions(x *dlvVariable) [][]string {
	if len(x.Children) == 0 {
		return nil
	}
	first := opdFollow(&x.Children[0])
	if first.null || first.v.Kind != dkStruct || !opdIsCondition(first.v) {
		return nil
	}
	rows := [][]string{{"Type", "Status", "Reason", "Message", "Since"}}
	for i := range x.Children {
		c := &x.Children[i]
		since := ""
		if t, ok := opdTimeOf(opdFieldOf(c, "LastTransitionTime")); ok && !t.IsZero() {
			since = t.Format(time.RFC3339) + r.age(t)
		}
		rows = append(rows, []string{opdStr(c, "Type"), opdStr(c, "Status"), opdStr(c, "Reason"), r.mask.str("", opdStr(c, "Message"), false), since})
	}
	return rows
}

// ---------------------------------------------------------------- time

const (
	opdWallMono  = uint64(1) << 63
	opdWallNsec  = uint64(1)<<30 - 1
	opdYear1Unix = -62135596800 // seconds from 1970 back to year 1
	opdWall1885  = 59453308800  // seconds from year 1 to 1885
)

// opdTimeOf reads wall and ext as package time does: with the monotonic bit, the seconds since 1885
// are in wall and ext is the process's clock; without it ext is the seconds since year 1.
func opdTimeOf(v *dlvVariable) (time.Time, bool) {
	if v == nil {
		return time.Time{}, false
	}
	b := opdFollow(v)
	if b.null {
		return time.Time{}, true
	}
	if opdTypeOf(b.v) != "time.Time" {
		return opdTimeOf(opdFieldOf(b.v, "Time"))
	}
	w, e := opdFieldOf(b.v, "wall"), opdFieldOf(b.v, "ext")
	if w == nil || e == nil {
		s, _, _ := strings.Cut(b.v.Value, ",")
		t, err := time.Parse(time.RFC3339, s)
		return t.UTC(), err == nil
	}
	wall, err1 := strconv.ParseUint(opdNumber(w), 10, 64)
	sec, err2 := strconv.ParseInt(opdNumber(e), 10, 64)
	if err1 != nil || err2 != nil {
		return time.Time{}, false
	}
	if wall&opdWallMono != 0 {
		sec = opdWall1885 + int64(wall<<1>>31)
	}
	nsec := int64(wall & opdWallNsec)
	if sec == 0 && nsec == 0 {
		return time.Time{}, true
	}
	return time.Unix(sec+opdYear1Unix, nsec).UTC(), true
}

func (r *opdReader) age(t time.Time) string {
	if r.o.Now.IsZero() {
		return ""
	}
	d := r.o.Now.Sub(t)
	switch {
	case d < -time.Second:
		return " (in " + k8sCLIAge(-d) + ")"
	case d < time.Second:
		return " (now)"
	}
	return " (" + k8sCLIAge(d) + " ago)"
}

// ---------------------------------------------------------------- resource.Quantity

func opdBig(v *dlvVariable) *big.Int {
	abs := opdFieldOf(v, "abs")
	if abs == nil || opdAbsent(abs) {
		return nil
	}
	n := new(big.Int)
	for i := len(abs.Children) - 1; i >= 0; i-- {
		w, _ := strconv.ParseUint(opdNumber(&abs.Children[i]), 10, 64)
		n.Lsh(n, 64).Or(n, new(big.Int).SetUint64(w))
	}
	if opdStr(v, "neg") == "true" {
		n.Neg(n)
	}
	return n
}

// opdQuantity writes an amount the way Kubernetes prints it. ok is false when it was not loaded.
func opdQuantity(v *dlvVariable) (string, bool) {
	if s := opdStr(v, "s"); s != "" { // kept from the last time it was printed
		return s, true
	}
	format := opdStr(v, "Format")
	if dec := opdFieldOf(v, "d", "Dec"); dec != nil && !opdFollow(dec).null {
		n := opdBig(opdFieldOf(dec, "unscaled"))
		if n == nil {
			return "", false
		}
		return opdQuantityText(n, -opdInt(opdFieldOf(dec, "scale")), format), true
	}
	val := opdFieldOf(v, "i", "value")
	if val == nil {
		return "", false
	}
	return opdQuantityText(big.NewInt(opdInt(val)), opdInt(opdFieldOf(v, "i", "scale")), format), true
}

func opdQuantityText(n *big.Int, scale int64, format string) string {
	if n.Sign() == 0 {
		return "0"
	}
	n = new(big.Int).Set(n)
	ten, rem := big.NewInt(10), new(big.Int)
	if format == "BinarySI" {
		whole, exact := new(big.Int).Set(n), true
		for s := scale; s > 0; s-- {
			whole.Mul(whole, ten)
		}
		for s := scale; s < 0 && exact; s++ {
			whole.QuoRem(whole, ten, rem)
			exact = rem.Sign() == 0
		}
		k := big.NewInt(1024)
		if exact && new(big.Int).Abs(whole).Cmp(k) >= 0 {
			units, i := []string{"", "Ki", "Mi", "Gi", "Ti", "Pi", "Ei"}, 0
			for i < len(units)-1 {
				q, m := new(big.Int).QuoRem(whole, k, rem)
				if m.Sign() != 0 {
					break
				}
				whole, i = q, i+1
			}
			return whole.String() + units[i]
		}
		format = "DecimalSI" // too small or not whole: shown without losing anything
	}
	for {
		q, m := new(big.Int).QuoRem(n, ten, rem)
		if m.Sign() != 0 {
			break
		}
		n, scale = q, scale+1
	}
	for scale%3 != 0 {
		n, scale = n.Mul(n, ten), scale-1
	}
	if format == "DecimalSI" {
		if u, ok := map[int64]string{-9: "n", -6: "u", -3: "m", 3: "k", 6: "M", 9: "G", 12: "T", 15: "P", 18: "E"}[scale]; ok {
			return n.String() + u
		}
	}
	if scale == 0 {
		return n.String()
	}
	return n.String() + "e" + strconv.FormatInt(scale, 10)
}

// ---------------------------------------------------------------- bytes, locks, contexts

func opdIsText(b []byte, cut bool) bool {
	for i := 0; cut && i < 3 && len(b) > 0 && !utf8.Valid(b); i++ { // the last character may be cut in two
		b = b[:len(b)-1]
	}
	if !utf8.Valid(b) {
		return false
	}
	for _, c := range string(b) {
		if !unicode.IsPrint(c) && c != '\n' && c != '\t' && c != '\r' {
			return false
		}
	}
	return true
}

func (r *opdReader) bytesText(b []byte, n int64, at opdSpot) string {
	size := fmt.Sprintf("%d %s", n, plural(int(n), "byte", "bytes"))
	cut := int64(len(b)) < n
	switch {
	case n == 0:
		return "empty"
	case len(b) == 0:
		return size + ", not loaded"
	case opdIsText(b, cut):
		s := opdCut(strconv.Quote(r.mask.str(at.nameOf(), string(b), cut)), opdTextMax)
		if cut {
			s += " (" + size + ")"
		}
		return s
	case !r.mask.off && strings.Contains(string(b), "Secret"):
		return size + ", not shown: it looks like a Secret"
	}
	more := ""
	if len(b) > 16 || cut {
		b, more = b[:min(16, len(b))], "…"
	}
	return hex.EncodeToString(b) + more + " (" + size + ")"
}

func opdSyncText(x *dlvVariable, name string) string {
	first := func(paths ...string) *dlvVariable {
		for _, p := range paths {
			if f := opdFieldOf(x, strings.Split(p, ".")...); f != nil && f.Kind != dkStruct {
				return f
			}
		}
		return nil
	}
	switch name {
	case "Mutex":
		if opdInt(first("mu.state", "state"))&1 != 0 {
			return "locked"
		}
		return "unlocked"
	case "RWMutex":
		n := opdInt(first("readerCount.v", "readerCount"))
		switch {
		case n < 0:
			return "locked for writing"
		case n > 0:
			return fmt.Sprintf("locked for reading by %d", n)
		}
		return "unlocked"
	case "Once":
		if d := first("done.v", "done"); d != nil && !opdZero(d) {
			return "done"
		}
		return "not run yet"
	case "WaitGroup":
		if f := first("state.v"); f != nil {
			u, _ := strconv.ParseUint(opdNumber(f), 10, 64)
			return fmt.Sprintf("waits for %d", int32(u>>32)&0x7fffffff)
		}
	case "Bool":
		return strconv.FormatBool(opdInt(first("v")) != 0)
	case "Int32", "Int64", "Uint32", "Uint64", "Uintptr":
		if f := first("v"); f != nil {
			return opdNumber(f)
		}
	}
	return opdShortType(x.Type)
}

// contextText: what a context can still do to the pass: when it ends, or why it did.
func (r *opdReader) contextText(x *dlvVariable) string {
	text := "context"
	for i := 0; i < 64 && x != nil; i++ {
		switch _, name := opdSplitType(x.Type); name {
		case "backgroundCtx", "todoCtx", "emptyCtx":
			return text
		case "timerCtx":
			if t, ok := opdTimeOf(opdFieldOf(x, "deadline")); ok && !t.IsZero() && text == "context" {
				text += ", until " + t.Format(time.RFC3339) + r.age(t)
			}
			x = opdFieldOf(x, "cancelCtx")
			continue
		case "cancelCtx":
			e := opdFieldOf(x, "err")
			if v := opdFieldOf(x, "err", "v"); v != nil { // an atomic.Value since Go 1.25
				e = v
			}
			if e != nil {
				if b := opdFollow(e); !b.null && !b.absent && b.v.Kind != dkStruct || b.v != nil && opdKnownError(b.v) {
					return text + ", ended: " + opdErrText(*e)
				}
			}
		}
		n := opdFieldOf(x, "Context")
		if n == nil {
			break
		}
		b := opdFollow(n)
		if b.null || b.absent {
			break
		}
		x = b.v
	}
	return text
}

// ---------------------------------------------------------------- everything else

func (r *opdReader) plain(x *dlvVariable, at opdSpot, out *opdValue) (string, bool) {
	switch k := x.Kind; {
	case k == dkString:
		cut := int64(len(x.Value)) < x.Len
		s := opdCut(strconv.Quote(r.mask.str(at.nameOf(), x.Value, cut)), opdTextMax)
		if cut {
			s += fmt.Sprintf(" (%d characters)", x.Len)
		}
		return s, true
	case k >= dkBool && k <= dkFloat64:
		s := x.Value
		if n := opdNumber(x); n != s { // a constant's name: only when it is one of the value's own type
			d := strings.TrimSpace(s[:strings.LastIndexByte(s, '(')])
			if imp, _ := opdSplitType(x.Type); imp != "" && strings.HasPrefix(d, imp+".") && !strings.Contains(d, "|") {
				n = opdShortType(d) + " (" + n + ")"
			}
			s = n
		}
		return orDefault(s, "(unknown)"), true
	case k == dkComplex64 || k == dkComplex:
		if len(x.Children) == 2 {
			return "(" + x.Children[0].Value + " + " + x.Children[1].Value + "i)", true
		}
	case k == dkFunc:
		if x.Value == "" {
			out.Nil = true
			return "nil", true
		}
		return opdShortType(x.Value), len(x.Children) == 0
	case k == dkChan:
		if x.Base == 0 && len(x.Children) == 0 {
			out.Nil = true
			return "nil", true
		}
		n, of := x.Len, x.Cap
		if q := opdPart(x, "qcount"); q != nil {
			n, of = opdInt(q), opdInt(opdPart(x, "dataqsiz"))
		}
		return fmt.Sprintf("channel, holds %d of %d", n, of), true
	case k == dkUnsafe:
		return "an address", true
	case k == dkMap || k == dkSlice || k == dkArray:
		if k != dkArray && x.Base == 0 && x.Len == 0 {
			out.Nil = true
			return "nil", true
		}
		if x.Len == 0 {
			return "empty", true
		}
		return opdCount(x) + r.preview(x, at), false
	case k == dkStruct:
		if x.Len == 0 && len(x.Children) == 0 {
			return "{}", true
		}
		p := strings.TrimPrefix(r.preview(x, at), ": ")
		if p == "" && !opdZero(x) { // what is set is further down
			p = "…"
		}
		return "{" + p + "}", false
	case k == 0:
		return "nil", true
	}
	return opdShortType(x.Type), true
}

func opdCount(x *dlvVariable) string {
	n, one, many := int(min(x.Len, 1<<31-1)), "item", "items"
	if x.Kind == dkMap {
		one, many = "entry", "entries"
	} else if len(x.Children) > 0 {
		if ref := opdRefIn(opdFollow(&x.Children[0]).v); ref != nil && ref.Kind != "" {
			one, many = ref.Kind, ref.Kind+"s"
		}
	}
	return fmt.Sprintf("%d %s", n, plural(n, one, many))
}

// preview is what a collapsed value shows of its inside: the plain fields that are set.
func (r *opdReader) preview(x *dlvVariable, at opdSpot) string {
	if r.nest >= 2 {
		return ""
	}
	r.nest++
	defer func() { r.nest-- }()
	var parts []string
	size, all := 0, 0
	for _, k := range r.kidsOf(x, at, "", 0) {
		b := opdFollow(k.v)
		if x.Kind == dkStruct && (b.null || b.absent || b.v.Kind == dkFunc || b.v.Unreadable != "" || opdUnset(b.v) || opdZero(b.v)) {
			continue
		}
		if size > opdTextMax-60 { // the line is full: only count
			all++
			continue
		}
		t := ""
		if b.absent && x.Kind != dkMap {
			t = ""
		} else if ref := opdRefIn(b.v); ref != nil && x.Kind != dkStruct {
			t = orDefault(ref.Name, "(no name)")
		} else {
			t = r.read(k.v, k.at, "", 0, 0).Text
		}
		if t == "" || t == "(not loaded)" || x.Kind == dkStruct && (t == "{}" || t == "{…}") {
			continue
		}
		all++
		switch x.Kind {
		case dkStruct:
			t = k.at.name + ": " + t
		case dkMap:
			t = k.at.name + "=" + t
		}
		t = opdCut(t, 80)
		size += len(t) + 2
		parts = append(parts, t)
	}
	if len(parts) == 0 {
		return ""
	}
	if x.Kind == dkSlice && strings.Trim(strings.Join(parts, ""), "{…}") == "" {
		return ""
	}
	s := ": " + strings.Join(parts, ", ")
	if all > len(parts) || x.Kind != dkStruct && int64(all) < x.Len {
		s += ", …"
	}
	return s
}

// opdZero: the value is its type's zero, as far as it was loaded.
func opdZero(v *dlvVariable) bool {
	if v.Unreadable != "" {
		return false
	}
	switch k := v.Kind; {
	case k == dkBool:
		return v.Value != "true"
	case k > dkBool && k <= dkUintptr:
		n := opdNumber(v)
		return n == "0" || n == ""
	case k == dkFloat32 || k == dkFloat64:
		return v.Value == "0" || v.Value == ""
	case k == dkString, k == dkSlice, k == dkMap:
		return v.Len == 0
	case k == dkPtr || k == dkInterface:
		return opdFollow(v).null
	case k == dkChan:
		return v.Base == 0
	case k == dkStruct || k == dkArray:
		if opdAbsent(v) {
			return false
		}
		for i := range v.Children {
			if !opdZero(&v.Children[i]) {
				return false
			}
		}
		return true
	}
	return v.Value == "" || v.Value == "0"
}

func opdCut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
