package main

import (
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"go/format"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"sigs.k8s.io/yaml"
)

// opdvaldoc.go: a value as somebody else would write it: the YAML kubectl prints, JSON, a Go literal.

// opdGap stands in a document for what was not loaded. It prints as its text, and a comparison
// passes over it.
type opdGap string

const opdNotLoaded = opdGap("(not loaded)")

// ---------------------------------------------------------------- JSON names

//go:embed opdval_tags.txt
var opdTagText string

// opdTag is what encoding/json does with a field.
type opdTag struct {
	name         string
	inline, skip bool
	always, zero bool // printed when empty; an empty struct is left out too
}

// opdTagTable holds the exceptions of the API types DBCanvas knows (testdata/opdebug/val/gen).
var opdTagTable = sync.OnceValue(func() map[string]map[string]opdTag {
	out := map[string]map[string]opdTag{}
	imp := ""
	for _, l := range strings.Split(opdTagText, "\n") {
		if strings.HasPrefix(l, "#") {
			imp = l[1:]
			continue
		}
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		tags := map[string]opdTag{}
		for _, x := range f[1:] {
			var t opdTag
			end := len(x)
			for end > 0 {
				switch x[end-1] {
				case '~':
					t.inline = true
				case '-':
					t.skip = true
				case '!':
					t.always = true
				case '?':
					t.zero = true
				default:
					goto done
				}
				end--
			}
		done:
			field, name, ok := strings.Cut(x[:end], "=")
			if t.name = name; !ok {
				t.name = opdLower1(field)
			}
			tags[field] = t
		}
		out[imp+"."+f[0]] = tags
	}
	return out
})

func opdLower1(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

// opdTagFor: the operator's own source first (its release), then the table, then a guess.
func opdTagFor(ix *opdSourceIndex, typ string, f *dlvVariable) opdTag {
	typ = strings.TrimLeft(typ, "*")
	tags, known := opdTagTable()[typ]
	t, ok := tags[f.Name]
	if known && !ok {
		t.name = opdLower1(f.Name)
	}
	if ix != nil {
		if name, found := ix.Tag(typ, f.Name); found {
			t.name, t.inline, t.skip = name, name == "", name == "-"
			return t
		}
	}
	if known {
		return t
	}
	switch f.Name {
	case "TypeMeta", "ListMeta":
		if f.Name == "TypeMeta" {
			return opdTag{inline: true}
		}
		return opdTag{name: "metadata"}
	case "ObjectMeta":
		return opdTag{name: "metadata"}
	}
	if strings.HasPrefix(typ, "k8s.io/") || strings.Contains(typ, "/api/") || strings.Contains(typ, "/apis/") {
		return opdTag{name: opdGuessName(f.Name)}
	}
	return opdTag{name: f.Name, always: true} // a plain Go struct is written with its own names
}

// opdGuessName lowers the first word: TLSConfig is tlsConfig, UID uid.
func opdGuessName(s string) string {
	r := []rune(s)
	n := 0
	for n < len(r) && unicode.IsUpper(r[n]) {
		n++
	}
	if n > 1 && n < len(r) && unicode.IsLower(r[n]) {
		n--
	}
	return strings.ToLower(string(r[:n])) + string(r[n:])
}

// ---------------------------------------------------------------- which object it is

var opdAPIGroups = map[string]string{
	"core": "", "apps": "apps", "batch": "batch", "policy": "policy", "autoscaling": "autoscaling", "networking": "networking.k8s.io",
	"rbac": "rbac.authorization.k8s.io", "storage": "storage.k8s.io", "coordination": "coordination.k8s.io", "discovery": "discovery.k8s.io",
	"events": "events.k8s.io", "scheduling": "scheduling.k8s.io", "admissionregistration": "admissionregistration.k8s.io",
	"certificates": "certificates.k8s.io", "authentication": "authentication.k8s.io", "authorization": "authorization.k8s.io", "node": "node.k8s.io",
}

// opdAPIVersionOf finds group and version in a Go type's import path.
func opdAPIVersionOf(imp string) string {
	parts := strings.Split(imp, "/")
	if len(parts) < 2 {
		return ""
	}
	ver, dir := parts[len(parts)-1], parts[len(parts)-2]
	if !opdVersionDir.MatchString(ver) {
		return ""
	}
	group := ""
	switch {
	case strings.HasPrefix(imp, "k8s.io/api/"):
		g, ok := opdAPIGroups[dir]
		if !ok {
			g = dir + ".k8s.io"
		}
		if group = g; g == "" {
			return ver
		}
	case strings.Contains(dir, "."):
		group = dir
	case strings.Contains(imp, "apiextensions-apiserver"):
		group = "apiextensions.k8s.io"
	case strings.Contains(imp, "/cert-manager/"):
		group = map[string]string{"certmanager": "cert-manager.io", "acme": "acme.cert-manager.io"}[dir]
	case strings.Contains(imp, "external-snapshotter"):
		group = "snapshot.storage.k8s.io"
	case strings.Contains(imp, "percona-server-mysql-operator"):
		group = "ps.percona.com"
	case strings.Contains(imp, "cloudnative-pg"):
		group = "postgresql.cnpg.io"
	case strings.Contains(imp, "everest-operator"):
		group = "everest.percona.com"
	case strings.Contains(imp, "github.com/percona/"):
		group = dir + ".percona.com"
	}
	if group == "" {
		return ""
	}
	return group + "/" + ver
}

// opdRefOf is the object a value is, through pointers and interfaces.
func opdRefOf(v dlvVariable) *opdObjRef {
	b := opdFollow(&v)
	if b.null || b.absent {
		return nil
	}
	return opdRefIn(b.v)
}

func opdRefIn(x *dlvVariable) *opdObjRef {
	if x.Kind != dkStruct || x.Unreadable != "" {
		return nil
	}
	imp, name := opdSplitType(x.Type)
	if name == "Unstructured" && strings.HasSuffix(imp, "/unstructured") {
		doc, _ := (&opdDocer{r: newOpdReader(opdReadOpts{})}).unstructured(x).(map[string]any)
		return opdRefOfDoc(doc)
	}
	var meta *dlvVariable
	for i := range x.Children {
		if c := &x.Children[i]; c.Name == "ObjectMeta" && opdTypeOf(c) == "k8s.io/apimachinery/pkg/apis/meta/v1.ObjectMeta" {
			meta = c
		}
	}
	if meta == nil || name == "PodTemplateSpec" || name == "PersistentVolumeClaimTemplate" || name == "VolumeClaimTemplate" || name == "JobTemplateSpec" {
		return nil
	}
	ref := &opdObjRef{APIVersion: opdStr(x, "TypeMeta", "APIVersion"), Kind: opdStr(x, "TypeMeta", "Kind"),
		NS: opdStr(meta, "Namespace"), Name: opdStr(meta, "Name"), RV: opdStr(meta, "ResourceVersion")}
	if ref.Kind == "" && opdFieldOf(x, "TypeMeta") != nil {
		ref.Kind = name
		if strings.Contains(imp, "percona-server-mysql-operator/pkg/") { // type Exposer apiv1.PerconaServerMySQL
			ref.Kind, imp = "PerconaServerMySQL", "github.com/percona/percona-server-mysql-operator/api/v1"
		}
		if ref.APIVersion == "" {
			ref.APIVersion = opdAPIVersionOf(imp)
		}
	}
	if ref.Kind == "" {
		return nil
	}
	return ref
}

func opdRefOfDoc(doc map[string]any) *opdObjRef {
	kind, _ := doc["kind"].(string)
	if kind == "" {
		return nil
	}
	meta, _ := doc["metadata"].(map[string]any)
	s := func(m map[string]any, k string) string { v, _ := m[k].(string); return v }
	return &opdObjRef{APIVersion: s(doc, "apiVersion"), Kind: kind, NS: s(meta, "namespace"), Name: s(meta, "name"), RV: s(meta, "resourceVersion")}
}

// opdListItems is the Items of a PodList and its like.
func opdListItems(x *dlvVariable) *dlvVariable {
	if _, name := opdSplitType(x.Type); x.Kind != dkStruct || !strings.HasSuffix(name, "List") {
		return nil
	}
	if opdFieldOf(x, "ListMeta") == nil && opdFieldOf(x, "Object") == nil {
		return nil
	}
	if f := opdFieldOf(x, "Items"); f != nil && f.Kind == dkSlice {
		return f
	}
	return nil
}

// opdObjectLine says an object in one line: "Pod cluster1-pxc-2 · Running". The state is the one its
// card has in Kubernetes States.
func opdObjectLine(x *dlvVariable, ref *opdObjRef, tags *opdSourceIndex) string {
	name := ref.Name
	if name == "" {
		if g := opdStr(x, "ObjectMeta", "GenerateName"); g != "" {
			name = g + "…"
		} else {
			name = "(no name)"
		}
	}
	line := ref.Kind + " " + name
	if ref.Kind == "Secret" || ref.Kind == "ConfigMap" {
		n := int64(0)
		for _, f := range []string{"Data", "StringData", "BinaryData"} {
			if m := opdFieldOf(x, f); m != nil {
				n += m.Len
			}
		}
		return fmt.Sprintf("%s · %d %s", line, n, plural(int(n), "key", "keys"))
	}
	d := &opdDocer{r: newOpdReader(opdReadOpts{Tags: tags, Reveal: true}), tags: tags, lenient: true}
	doc, _ := d.val(x, opdSpot{}).(map[string]any)
	if doc == nil {
		return line
	}
	for _, f := range []string{"Spec", "Status"} {
		if v := opdFieldOf(x, f); v != nil && opdFollow(v).absent {
			return line
		}
	}
	if s := opdObjectState(doc, ref); s != "" {
		line += " · " + s
	}
	return line
}

func opdObjectState(doc map[string]any, ref *opdObjRef) string {
	doc["kind"], doc["apiVersion"] = ref.Kind, ref.APIVersion
	raw, err := json.Marshal(doc)
	if err != nil {
		return ""
	}
	var it k3dRawItem
	if json.Unmarshal(raw, &it) != nil {
		return ""
	}
	it.Raw = raw
	st := k3dStateOf(it)
	s := st.Summary
	if ref.Kind == "Pod" && k8sBuiltinGroup(k8sGroupOf(&it)) {
		// "2/3 Running" on a card; in a line the count only matters when some are not ready.
		if n, word, ok := strings.Cut(s, " "); ok {
			if a, b, ok := strings.Cut(n, "/"); ok {
				s = word
				if a != b && b != "0" && word == "Running" {
					s += ", " + n + " ready"
				}
			}
		}
		if status, _ := doc["status"].(map[string]any); len(status) == 0 {
			s = "not sent yet"
		}
	}
	switch {
	case s == "—", s == "no status":
		return ""
	case strings.HasSuffix(s, " fields") || strings.HasSuffix(s, " field"):
		status, _ := doc["status"].(map[string]any)
		conds, _ := status["conditions"].([]any)
		for _, c := range conds {
			if m, _ := c.(map[string]any); m["type"] == "Ready" {
				if m["status"] == "True" {
					return "ready"
				}
				return "not ready"
			}
		}
		return ""
	}
	return s
}

// ---------------------------------------------------------------- the document

type opdDocer struct {
	r       *opdReader
	tags    *opdSourceIndex
	lenient bool // leave out what was not loaded instead of saying so
}

// opdDoc turns a loaded value into plain maps, slices and scalars with JSON field names, empty fields
// left out as omitempty does. Secrets are hidden; what was not loaded is an opdGap.
func opdDoc(v dlvVariable, tags *opdSourceIndex) any { return opdDocOf(v, tags, false) }

// opdDocReveal is opdDoc with everything readable: for a reveal, and to compare before masking.
func opdDocReveal(v dlvVariable, tags *opdSourceIndex) any { return opdDocOf(v, tags, true) }

func opdDocOf(v dlvVariable, tags *opdSourceIndex, reveal bool) any {
	d := &opdDocer{r: newOpdReader(opdReadOpts{Tags: tags, Reveal: reveal}), tags: tags}
	doc := d.val(&v, opdSpot{name: v.Name})
	if m, ok := doc.(map[string]any); ok {
		if ref := opdRefOf(v); ref != nil {
			m["kind"] = ref.Kind
			if ref.APIVersion != "" {
				m["apiVersion"] = ref.APIVersion
			}
		}
	}
	return doc
}

// opdDocCut says whether something in a document was not loaded.
func opdDocCut(doc any) bool {
	switch t := doc.(type) {
	case opdGap:
		return true
	case map[string]any:
		for _, x := range t {
			if opdDocCut(x) {
				return true
			}
		}
	case []any:
		for _, x := range t {
			if opdDocCut(x) {
				return true
			}
		}
	}
	return false
}

func (d *opdDocer) gap(s opdGap) any {
	if d.lenient {
		return nil
	}
	return s
}

func (d *opdDocer) unstructured(x *dlvVariable) any {
	return d.val(opdFieldOr(x, "Object"), opdSpot{})
}

func opdFieldOr(v *dlvVariable, name string) *dlvVariable {
	if f := opdFieldOf(v, name); f != nil {
		return f
	}
	return &dlvVariable{}
}

func (d *opdDocer) val(v *dlvVariable, at opdSpot) any {
	b := opdFollow(v)
	x := b.v
	switch {
	case x.Unreadable != "":
		return d.gap("(cannot be read)")
	case b.null || x.Kind == 0:
		return nil
	case opdUnset(x):
		return d.gap("(not set yet)")
	}
	switch d.r.mask.hides(x, at) {
	case opdHideAll:
		return orDefault(at.as, k8sMasked)
	case opdHideKids:
		at.hidden = true
	}
	if b.absent {
		return d.gap(opdNotLoaded)
	}
	if b.iface == "error" || opdKnownError(x) {
		return d.r.mask.err(opdErrRaw(v))
	}
	switch opdTypeOf(x) {
	case "time.Time":
		if t, ok := opdTimeOf(x); ok {
			return t.Format(time.RFC3339Nano)
		}
		return d.gap(opdNotLoaded)
	case "k8s.io/apimachinery/pkg/apis/meta/v1.Time", "k8s.io/apimachinery/pkg/apis/meta/v1.MicroTime":
		t, ok := opdTimeOf(x)
		if !ok {
			return d.gap(opdNotLoaded)
		}
		if t.IsZero() {
			return nil
		}
		if strings.HasSuffix(x.Type, "MicroTime") {
			return t.Format("2006-01-02T15:04:05.000000Z07:00")
		}
		return t.Format(time.RFC3339)
	case "k8s.io/apimachinery/pkg/apis/meta/v1.Duration":
		if f := opdFieldOf(x, "Duration"); f != nil {
			return time.Duration(opdInt(f)).String()
		}
	case "k8s.io/apimachinery/pkg/api/resource.Quantity":
		if q, ok := opdQuantity(x); ok {
			return q
		}
		return d.gap(opdNotLoaded)
	case "k8s.io/apimachinery/pkg/util/intstr.IntOrString":
		if opdStr(x, "Type") == "1" {
			return d.r.mask.str(at.nameOf(), opdStr(x, "StrVal"), false)
		}
		return opdInt(opdFieldOf(x, "IntVal"))
	case "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured.Unstructured":
		return d.unstructured(x)
	case "math/big.Int":
		if n := opdBig(x); n != nil {
			return json.Number(n.String())
		}
	case "k8s.io/apimachinery/pkg/runtime.RawExtension", "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1.JSON", "k8s.io/apimachinery/pkg/apis/meta/v1.FieldsV1":
		if f := opdFieldOf(x, "Raw"); f != nil && f.Len > 0 {
			return d.raw(f)
		}
		if f := opdFieldOf(x, "Object"); f != nil {
			return d.val(f, at)
		}
		return nil
	case "encoding/json.RawMessage":
		return d.raw(x)
	}
	switch k := x.Kind; {
	case k == dkBool:
		return x.Value == "true"
	case k >= dkInt && k <= dkUintptr:
		n := opdNumber(x)
		if i, err := strconv.ParseInt(n, 10, 64); err == nil {
			return i
		}
		if u, err := strconv.ParseUint(n, 10, 64); err == nil {
			return u
		}
		return n
	case k == dkFloat32 || k == dkFloat64:
		if f, err := strconv.ParseFloat(x.Value, 64); err == nil && f-f == 0 { // no Inf, no NaN in JSON
			return f
		}
		return x.Value
	case k == dkString:
		cut := int64(len(x.Value)) < x.Len
		s := d.r.mask.str(at.nameOf(), x.Value, cut)
		if cut {
			return d.gap(opdGap(fmt.Sprintf("%s… (%d more bytes not loaded)", s, x.Len-int64(len(x.Value)))))
		}
		return s
	case opdIsBytes(x):
		raw := opdBytesOf(x)
		if imp, name := opdSplitType(x.Type); imp == "net" && name == "IP" {
			return net.IP(raw).String()
		}
		if !d.r.mask.off && opdIsText(raw, true) {
			// Masked as a text; whoever decodes it reads the same as on the page.
			if t := d.r.mask.str(at.nameOf(), string(raw), int64(len(raw)) < x.Len); t != string(raw) {
				return k8sMasked
			}
		} else if !d.r.mask.off && strings.Contains(string(raw), "Secret") {
			return k8sMasked
		}
		if int64(len(raw)) < x.Len {
			return d.gap(opdGap(fmt.Sprintf("(%d of %d bytes loaded)", len(raw), x.Len)))
		}
		return base64.StdEncoding.EncodeToString(raw)
	case k == dkSlice || k == dkArray:
		out := make([]any, 0, len(x.Children))
		for _, k := range d.r.kidsOf(x, at, "", 0) {
			out = append(out, d.val(k.v, k.at))
		}
		if n := x.Len - int64(len(x.Children)); n > 0 && !d.lenient {
			out = append(out, opdGap(fmt.Sprintf("(%d more not loaded)", n)))
		}
		return out
	case k == dkMap:
		out := map[string]any{}
		for _, k := range d.r.kidsOf(x, at, "", 0) {
			out[k.at.name] = d.val(k.v, k.at)
		}
		if n := x.Len - int64(len(x.Children)/2); n > 0 && !d.lenient {
			out["…"] = opdGap(fmt.Sprintf("(%d more not loaded)", n))
		}
		return out
	case k == dkStruct:
		return d.object(x, at)
	}
	return nil
}

func (d *opdDocer) raw(f *dlvVariable) any {
	b := opdBytesOf(opdFollow(f).v)
	if int64(len(b)) < f.Len {
		return d.gap(opdNotLoaded)
	}
	var doc any
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.UseNumber()
	if dec.Decode(&doc) != nil {
		return d.r.mask.str("", string(b), false)
	}
	if !d.r.mask.off {
		doc = opdMaskDoc(doc)
	}
	return doc
}

func (d *opdDocer) object(x *dlvVariable, at opdSpot) any {
	out := map[string]any{}
	exported := false
	for i := range x.Children {
		if n := x.Children[i].Name; n != "" && unicode.IsUpper(rune(n[0])) {
			exported = true
		}
	}
	for _, k := range d.r.kidsOf(x, at, "", 0) {
		n := k.v.Name
		if n == "" || exported && !unicode.IsUpper(rune(n[0])) {
			continue
		}
		if n == "ManagedFields" && opdTypeOf(x) == "k8s.io/apimachinery/pkg/apis/meta/v1.ObjectMeta" {
			continue
		}
		tag := opdTagFor(d.tags, x.Type, k.v)
		if tag.skip {
			continue
		}
		b := opdFollow(k.v)
		switch b.v.Kind {
		case dkFunc, dkChan, dkUnsafe, dkComplex, dkComplex64:
			continue
		}
		if imp, _ := opdSplitType(b.v.Type); imp == "sync" || imp == "sync/atomic" || imp == "internal/sync" {
			continue
		}
		if !tag.always && opdOmit(k.v, tag.zero) {
			continue
		}
		val := d.val(k.v, k.at)
		if val == nil && !(tag.always && b.null) {
			continue
		}
		if tag.inline {
			if m, ok := val.(map[string]any); ok {
				for key, v := range m {
					if _, had := out[key]; !had {
						out[key] = v
					}
				}
			} else if val != nil {
				out["…"] = val // an inline part that was not loaded
			}
			continue
		}
		out[tag.name] = val
	}
	return out
}

// opdOmit is encoding/json's idea of empty: a struct never is, unless the tag has omitzero.
func opdOmit(v *dlvVariable, zero bool) bool {
	switch v.Kind {
	case dkStruct:
		return zero && opdZero(v)
	case dkArray:
		return v.Len == 0
	}
	return opdZero(v)
}

// ---------------------------------------------------------------- masking a document

// opdMaskDoc returns a masked copy of a document: whole objects by the rules for them, the rest by
// names and texts.
func opdMaskDoc(doc any) any {
	c := opdCopyDoc(doc)
	return opdMaskIn("", c)
}

func opdCopyDoc(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			out[k] = opdCopyDoc(x)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = opdCopyDoc(x)
		}
		return out
	case map[string]string:
		out := make(map[string]any, len(t))
		for k, x := range t {
			out[k] = x
		}
		return out
	case []string:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = x
		}
		return out
	}
	return v
}

func opdMaskIn(key string, v any) any {
	switch t := v.(type) {
	case map[string]any:
		opdMaskGaps(key, t)
		_, kind := t["kind"].(string)
		meta, _ := t["metadata"].(map[string]any)
		if items, ok := t["items"].([]any); ok && kind {
			for i := range items {
				items[i] = opdMaskIn(key, items[i])
			}
			return t
		}
		if kind && meta != nil {
			k8sKeep(t)
			delete(meta, "managedFields")
			return t
		}
		if meta != nil { // an object that does not say its kind: a Secret has data and a type
			if data, ok := t["data"].(map[string]any); ok && t["type"] != nil {
				for k := range data {
					data[k] = k8sMasked
				}
			}
			delete(meta, "managedFields")
		}
		return k8sMaskValue(key, t)
	case []any:
		for i := range t {
			if m, ok := t[i].(map[string]any); ok && m["kind"] != nil {
				t[i] = opdMaskIn(key, m)
			}
		}
		opdMaskGaps(key, t)
		return k8sMaskValue(key, t)
	case opdGap:
		return opdMaskGap(key, t)
	}
	return k8sMaskValue(key, v)
}

func opdMaskGap(key string, g opdGap) opdGap {
	return opdGap(opdMaskString(key, string(g), strings.Contains(string(g), "… (")))
}

func opdMaskGaps(key string, v any) {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			if g, ok := x.(opdGap); ok {
				t[k] = opdMaskGap(k, g)
			} else {
				opdMaskGaps(k, x)
			}
		}
	case []any:
		for i, x := range t {
			if g, ok := x.(opdGap); ok {
				t[i] = opdMaskGap(key, g)
			} else {
				opdMaskGaps(key, x)
			}
		}
	}
}

// opdYAMLOf prints a document as `kubectl get -o yaml` does: masked, names in alphabetical order.
func opdYAMLOf(doc any) string { return opdYAMLReveal(opdMaskDoc(doc)) }

// opdYAMLReveal prints a document as it is.
func opdYAMLReveal(doc any) string {
	if doc == nil {
		return ""
	}
	b, err := yaml.Marshal(doc)
	if err != nil {
		return ""
	}
	return string(b)
}

// opdJSONOf prints a document as JSON, masked.
func opdJSONOf(doc any) string {
	b, err := json.MarshalIndent(opdMaskDoc(doc), "", "  ")
	if err != nil {
		return ""
	}
	return string(b)
}

// ---------------------------------------------------------------- a Go literal

type opdGoWriter struct {
	b strings.Builder
	r *opdReader
}

// opdGoLiteral writes a value as Go source, secrets hidden: what a test would build it with. Fields
// that have their type's zero are left out.
func opdGoLiteral(v dlvVariable) string { return opdGoLiteralOf(v, false) }

func opdGoLiteralOf(v dlvVariable, reveal bool) string {
	w := &opdGoWriter{r: newOpdReader(opdReadOpts{Reveal: reveal})}
	w.val(&v, opdSpot{name: v.Name}, false)
	src := w.b.String()
	if b, err := format.Source([]byte("package p\n\nvar x = " + src + "\n")); err == nil {
		return strings.TrimSpace(strings.TrimPrefix(string(b), "package p\n\nvar x = "))
	}
	return src
}

func (w *opdGoWriter) put(s string) { w.b.WriteString(s) }

func opdGoType(t string) string {
	switch t = opdShortType(t); t {
	case "[]uint8":
		return "[]byte"
	}
	return strings.ReplaceAll(t, "[]uint8", "[]byte")
}

// val writes one value. short leaves the type off where the list around it says it.
func (w *opdGoWriter) val(v *dlvVariable, at opdSpot, short bool) {
	b := opdFollow(v)
	x := b.v
	switch {
	case x.Unreadable != "":
		w.put("nil /* cannot be read */")
		return
	case b.null || x.Kind == 0:
		w.put("nil")
		return
	case opdUnset(x):
		w.put("nil /* not set yet */")
		return
	}
	amp := ""
	if b.ptr {
		amp = "&"
	}
	scalar := x.Kind == dkString || x.Kind >= dkBool && x.Kind <= dkFloat64
	if b.ptr && scalar {
		w.put("ptr.To(")
		defer w.put(")")
	}
	named := ""
	if scalar && (b.ptr || b.iface != "") { // a constant would take another type here
		switch x.Type {
		case "string", "bool", "int", "float64":
		default:
			named = opdGoType(x.Type)
		}
	}
	hide := w.r.mask.hides(x, at)
	if hide == opdHideAll {
		switch {
		case opdIsBytes(x):
			w.put("[]byte(\"" + k8sMasked + "\")")
		case x.Kind == dkString:
			w.put(strconv.Quote(orDefault(at.as, k8sMasked)))
		default:
			w.put("nil /* " + k8sMasked + " */")
		}
		return
	}
	if hide == opdHideKids {
		at.hidden = true
	}
	if b.absent {
		w.put(amp + opdGoType(x.Type) + "{ /* not loaded */ }")
		return
	}
	if b.iface == "error" || opdKnownError(x) {
		w.put("errors.New(" + strconv.Quote(w.r.mask.err(opdErrRaw(v))) + ")")
		return
	}
	switch opdTypeOf(x) {
	case "time.Time", "k8s.io/apimachinery/pkg/apis/meta/v1.Time", "k8s.io/apimachinery/pkg/apis/meta/v1.MicroTime":
		t, _ := opdTimeOf(x)
		lit := fmt.Sprintf("time.Date(%d, %d, %d, %d, %d, %d, %d, time.UTC)", t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond())
		if t.IsZero() {
			lit = "time.Time{}"
		}
		switch _, name := opdSplitType(x.Type); {
		case opdTypeOf(x) == "time.Time" && b.ptr:
			lit = "ptr.To(" + lit + ")"
		case opdTypeOf(x) != "time.Time":
			lit = amp + "metav1." + name + "{Time: " + lit + "}"
		}
		w.put(lit)
		return
	case "time.Duration":
		w.put(opdGoDuration(opdInt(x)))
		return
	case "k8s.io/apimachinery/pkg/apis/meta/v1.Duration":
		w.put(amp + "metav1.Duration{Duration: " + opdGoDuration(opdInt(opdFieldOf(x, "Duration"))) + "}")
		return
	case "k8s.io/apimachinery/pkg/api/resource.Quantity":
		q, ok := opdQuantity(x)
		if !ok {
			q = "0"
		}
		lit := "resource.MustParse(" + strconv.Quote(q) + ")"
		if b.ptr {
			lit = "ptr.To(" + lit + ")"
		}
		if !ok {
			lit += " /* not loaded */"
		}
		w.put(lit)
		return
	case "k8s.io/apimachinery/pkg/util/intstr.IntOrString":
		lit := "intstr.FromInt32(" + orDefault(opdStr(x, "IntVal"), "0") + ")"
		if opdStr(x, "Type") == "1" {
			lit = "intstr.FromString(" + strconv.Quote(w.r.mask.str(at.nameOf(), opdStr(x, "StrVal"), false)) + ")"
		}
		if b.ptr {
			lit = "ptr.To(" + lit + ")"
		}
		w.put(lit)
		return
	case "math/big.Int":
		if n := opdBig(x); n != nil && n.IsInt64() {
			w.put("big.NewInt(" + n.String() + ")")
			return
		}
	}
	switch k := x.Kind; {
	case scalar:
		lit := opdNumber(x)
		if k == dkString {
			lit = strconv.Quote(w.r.mask.str(at.nameOf(), x.Value, int64(len(x.Value)) < x.Len))
			if int64(len(x.Value)) < x.Len {
				lit += " /* cut */"
			}
		}
		if named != "" {
			lit = named + "(" + lit + ")"
		}
		w.put(orDefault(lit, "nil"))
	case opdIsBytes(x):
		raw := opdBytesOf(x)
		if opdIsText(raw, false) && k == dkSlice {
			w.put("[]byte(" + strconv.Quote(w.r.mask.str(at.nameOf(), string(raw), int64(len(raw)) < x.Len)) + ")")
			return
		}
		w.put(opdGoType(x.Type) + "{ /* " + w.r.bytesText(raw, x.Len, at) + " */ }")
	case k == dkSlice || k == dkArray || k == dkMap:
		if !short {
			w.put(amp + opdGoType(x.Type))
		}
		w.put("{")
		kids := w.r.kidsOf(x, at, "", 0)
		elem := ""
		if t := x.Type; k != dkMap && strings.Contains(t, "]") {
			elem = t[strings.IndexByte(t, ']')+1:]
		}
		for i, kid := range kids {
			if i > 0 || len(kids) > 1 || k == dkMap {
				w.put("\n")
			}
			if k == dkMap {
				w.val(kid.key, opdSpot{}, false)
				w.put(": ")
			}
			w.val(kid.v, kid.at, opdElided(kid.v, elem))
			w.put(",")
		}
		if n := x.Len - int64(len(kids)); n > 0 {
			fmt.Fprintf(&w.b, "\n// %d more, not loaded\n", n)
		} else if len(kids) > 1 || k == dkMap && len(kids) > 0 {
			w.put("\n")
		}
		w.put("}")
	case k == dkStruct:
		if !short {
			w.put(amp + opdGoType(x.Type))
		}
		w.put("{")
		hidden, any := 0, false
		imp, _ := opdSplitType(x.Type)
		for _, kid := range w.r.kidsOf(x, at, "", 0) {
			n := kid.v.Name
			fb := opdFollow(kid.v)
			if opdZero(kid.v) || fb.v.Kind == dkFunc || fb.v.Kind == dkChan || fb.v.Kind == dkUnsafe {
				continue
			}
			if n == "" || !unicode.IsUpper(rune(n[0])) && imp != "main" {
				hidden++
				continue
			}
			if n == "ManagedFields" {
				continue
			}
			w.put("\n" + n + ": ")
			any = true
			w.val(kid.v, kid.at, false)
			w.put(",")
		}
		if hidden > 0 {
			fmt.Fprintf(&w.b, "\n// %d unexported %s\n", hidden, plural(hidden, "field", "fields"))
		} else if any {
			w.put("\n")
		}
		w.put("}")
	default:
		w.put("nil /* " + opdShortType(x.Type) + " */")
	}
}

// opdElided: Go lets an element leave its type off when the list has it.
func opdElided(v *dlvVariable, elem string) bool {
	return elem != "" && v.Kind != dkInterface && v.Type == elem
}

func opdGoDuration(n int64) string {
	for _, u := range []struct {
		n    int64
		name string
	}{{int64(time.Hour), "time.Hour"}, {int64(time.Minute), "time.Minute"}, {int64(time.Second), "time.Second"},
		{int64(time.Millisecond), "time.Millisecond"}, {int64(time.Microsecond), "time.Microsecond"}} {
		if n != 0 && n%u.n == 0 {
			if n == u.n {
				return u.name
			}
			return strconv.FormatInt(n/u.n, 10) + " * " + u.name
		}
	}
	return "time.Duration(" + strconv.FormatInt(n, 10) + ")"
}
