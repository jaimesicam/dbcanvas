package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// opdtracecalls.go: what a pass read and wrote, read at the functions that do it.

// opdTWrite is a write that is still to be turned into YAML and a diff, after the operator runs.
type opdTWrite struct {
	i       int // index into the pass's Calls
	verb    string
	how     string // full | apply | merge | json
	status  bool
	ref     opdObjRef
	obj     *dlvVariable // the object sent
	from    *dlvVariable // for a merge patch: the copy it was made against
	data    string       // for a raw patch: what was sent
	partial bool         // the object was not read whole
	liveCh  chan map[string]any
	live    map[string]any
	afterRV string
	err     string
	changes []opdTraceChange
	rev     string // the StatefulSet's revision that came of it
}

func (t *opdPassTracer) callStart(h opdHit, s *opdTG, pt opdTracePoint) {
	p := s.pass
	fn := opdTraceShort(h.Marker.Func)
	// Inside another call it is the same call one floor down. It may know more about where it went.
	for i := len(s.open) - 1; i >= 0; i-- {
		if n := s.open[i].call; n >= 0 {
			if pt.Kind == "exec" {
				c := &p.p.Calls[n]
				if c.Name == "" {
					ns, pod, _, _ := t.execArgs(h)
					c.Kind, c.NS, c.Name = "Pod", ns, pod
				}
			}
			s.open = append(s.open, opdTOpen{fn: fn, step: -1, call: -1, folded: true})
			return
		}
	}
	if pt.Group == "exec" && !t.groups["exec"] { // only there to name the pod of a statement
		return
	}
	if len(p.p.Calls) >= opdTraceMaxCalls {
		p.over++
		return
	}
	c := opdCall{Group: pt.Group, Verb: pt.Verb, Start: h.At.UnixMilli(), StartUS: t.at(p, h.At), DurUS: -1, Step: t.stepNow(s)}
	if c.Group == "reads" {
		c.Group = "api"
	}
	c.ID = strconv.Itoa(len(p.p.Calls) + 1)
	t.place(h, s, &c)
	w := t.readCall(h, pt, &c)
	if c.Verb == "" {
		s.open = append(s.open, opdTOpen{fn: fn, step: -1, call: -1, folded: true})
		return
	}
	p.p.Calls = append(p.p.Calls, c)
	if w != nil {
		w.i = len(p.p.Calls) - 1
		p.writes = append(p.writes, w)
	}
	s.open = append(s.open, opdTOpen{fn: fn, step: -1, call: len(p.p.Calls) - 1, write: w})
	t.since = append(t.since, opdSinceCall{p, len(p.p.Calls) - 1})
	if n := len(t.since) - opdTraceMaxSince; n > 0 {
		t.since = slices.Delete(t.since, 0, n)
	}
}

func (t *opdPassTracer) callEnd(h opdHit, s *opdTG, pt opdTracePoint) {
	o, ok := s.pop(opdTraceShort(h.Marker.Func))
	if !ok || o.call < 0 {
		return
	}
	p := s.pass
	c := &p.p.Calls[o.call]
	c.DurUS = t.at(p, h.At) - c.StartUS
	c.Err = t.result(h, t.args(h))
	w := o.write
	if w == nil {
		return
	}
	w.err = c.Err
	if c.Err == "" && len(pt.After) > 0 {
		if w.afterRV = opdTraceExpr(h, pt.After[0]); w.afterRV == "" && h.Eval != nil {
			w.afterRV = opdTraceRV(h)
		}
		// A write that changed nothing answers with the version there was, which may be somebody else's.
		if w.afterRV != "" && w.afterRV != w.ref.RV && w.afterRV != opdTraceDocRV(w.live) {
			if len(t.wrote) > 5000 {
				t.wrote = map[string]opdTWrote{}
			}
			t.wrote[w.afterRV] = opdTWrote{pass: p.p.ID, start: p.p.Start, what: c.Verb}
		}
		if c.Name == "" { // generateName: the API server chose it
			c.Name = opdTraceObjName(h)
			w.ref.Name = c.Name
		}
	}
	t.later(func() { t.settle(p, w) })
}

func opdTraceRV(h opdHit) string { // an unstructured object
	v, err := h.Eval(`obj.Object["metadata"]`, dlvLoadConfig{FollowPointers: true, MaxVariableRecurse: 2, MaxStringLen: 200, MaxArrayValues: 32, MaxStructFields: -1})
	if err != nil {
		return ""
	}
	m, _ := opdDocReveal(v, nil).(map[string]any)
	s, _ := m["resourceVersion"].(string)
	return s
}

func opdTraceObjName(h opdHit) string {
	if h.Eval == nil {
		return ""
	}
	v, err := h.Eval("obj.ObjectMeta.Name", dlvLoadConfig{MaxStringLen: 300})
	if err != nil {
		return ""
	}
	return opdNumber(&v)
}

func (t *opdPassTracer) readCall(h opdHit, pt opdTracePoint, c *opdCall) *opdTWrite {
	args := t.args(h)
	str := func(name string) string {
		if a := opdTraceArg(args, name); a != nil && a.Kind == dkString {
			return a.Value
		}
		return ""
	}
	switch pt.Kind {
	case "write", "patch", "delete", "apply":
		return t.readWrite(h, pt, c, args)
	case "deleteall":
		ref := opdTraceTypeRef(opdTraceArg(args, "obj"))
		c.Kind = ref.Kind
		c.NS, c.Text = t.listOpts(h)
		c.Text = strings.TrimSpace("all " + c.Text)
		c.Kubectl = strings.TrimSpace("kubectl delete " + opdTraceKubeKind(ref) + opdTraceKubeNS(c.NS) + opdTraceSelector(c.Text))
	case "get":
		ref := opdTraceTypeRef(opdTraceArg(args, "obj"))
		if k := opdTraceArg(args, "key"); k != nil {
			c.NS, c.Name = opdStr(k, "Namespace"), opdStr(k, "Name")
		}
		if ref.Kind == "" {
			ref = t.unstructuredRef(h, "obj")
		}
		c.Kind = ref.Kind
		c.Text = t.fromCache(h, args)
		c.Kubectl = "kubectl get " + opdTraceKubeKind(ref) + " " + c.Name + opdTraceKubeNS(c.NS) + " -o yaml"
	case "list":
		ref := opdTraceTypeRef(orArg(opdTraceArg(args, "obj"), opdTraceArg(args, "out")))
		if ref.Kind == "" || ref.Kind == "UnstructuredList" {
			ref = t.unstructuredRef(h, "obj")
		}
		ref.Kind = strings.TrimSuffix(ref.Kind, "List")
		c.Kind = ref.Kind
		sel := ""
		c.NS, sel = t.listOpts(h)
		c.Text = strings.TrimSpace(sel + " " + t.fromCache(h, args))
		c.Kubectl = "kubectl get " + opdTraceKubeKind(ref) + orDefault(opdTraceKubeNS(c.NS), " -A") + opdTraceSelector(sel)
	case "sql", "sqlping":
		c.Host = t.host(opdTraceExpr(h, h.Marker.Exprs[0]))
		if pt.Kind == "sqlping" {
			c.Text = "ping"
			break
		}
		c.Text = t.sqlText(h, str("query"))
		c.Kubectl = opdTraceMySQL(c.Host, c.Text)
	case "mongo":
		t.mongo(h, c)
	case "mysql":
		c.Kind, c.NS, c.Name = "Pod", opdTraceExpr(h, "d.pod.ObjectMeta.Namespace"), opdTraceExpr(h, "d.pod.ObjectMeta.Name")
		c.Host = t.host(opdTraceExpr(h, "d.host"))
		c.Text = opdTraceStmt(opdTraceFirstText(h, args))
		c.Kubectl = "kubectl exec -it " + c.Name + opdTraceKubeNS(c.NS) + " -c mysql -- mysql -uoperator -p -h " + opdTraceHostOnly(c.Host) + " -e " + opdTraceQuote(c.Text)
	case "mysqlsh":
		c.Text = opdTraceStmt(opdTraceFirstText(h, args))
	case "orc":
		c.Kind, c.NS, c.Name = "Pod", opdTraceExpr(h, opdPodExprs[0]), opdTraceExpr(h, opdPodExprs[1])
		c.Text = "orchestrator: " + opdTraceStmt(str("endpoint"))
	case "psql":
		c.Text = t.psql(h)
	case "exec":
		ns, pod, container, cmd := t.execArgs(h)
		c.Kind, c.NS, c.Name = "Pod", ns, pod
		c.Text = opdTraceCommand(cmd)
		c.Host = container
		c.Kubectl = "kubectl exec " + pod + opdTraceKubeNS(ns) + " -c " + container + " -- " + c.Text
	}
	return nil
}

func orArg(a, b *dlvVariable) *dlvVariable {
	if a != nil {
		return a
	}
	return b
}

// ---------------------------------------------------------------- the API

// opdTraceTypeRef is the kind of an object by its Go type, without loading it.
func opdTraceTypeRef(a *dlvVariable) opdObjRef {
	for i := 0; a != nil && i < 4 && (a.Kind == dkInterface || a.Kind == dkPtr) && len(a.Children) > 0; i++ {
		a = &a.Children[0]
	}
	if a == nil {
		return opdObjRef{}
	}
	imp, name := opdSplitType(strings.TrimLeft(a.Type, "*"))
	if name == "Unstructured" || name == "UnstructuredList" || strings.HasPrefix(name, "PartialObjectMetadata") {
		return opdObjRef{}
	}
	if strings.Contains(imp, "percona-server-mysql-operator/pkg/") {
		imp, name = "github.com/percona/percona-server-mysql-operator/api/v1", "PerconaServerMySQL"
	}
	return opdObjRef{APIVersion: opdAPIVersionOf(imp), Kind: strings.TrimSuffix(name, "ApplyConfiguration")}
}

func (t *opdPassTracer) unstructuredRef(h opdHit, arg string) opdObjRef {
	if h.Eval == nil {
		return opdObjRef{}
	}
	s := func(key string) string {
		v, err := h.Eval(fmt.Sprintf("%s.Object[%q]", arg, key), dlvLoadConfig{FollowPointers: true, MaxVariableRecurse: 1, MaxStringLen: 200, MaxStructFields: 4})
		if err != nil {
			return ""
		}
		return opdNumber(opdFollow(&v).v)
	}
	if k := s("kind"); k != "" {
		return opdObjRef{APIVersion: s("apiVersion"), Kind: k}
	}
	v, err := h.Eval(arg+".TypeMeta", dlvLoadConfig{MaxStringLen: 200, MaxStructFields: -1})
	if err != nil {
		return opdObjRef{}
	}
	return opdObjRef{APIVersion: opdStr(&v, "APIVersion"), Kind: opdStr(&v, "Kind")}
}

// fromCache says where a read was answered: a client without a cache asks the API server each time.
func (t *opdPassTracer) fromCache(h opdHit, args []dlvVariable) string {
	c := opdTraceArg(args, "c")
	if c == nil || h.Eval == nil || strings.Contains(c.Type, "informerCache") {
		return "from the cache"
	}
	key := c.Value
	cached, had := t.cached[key]
	if !had {
		v, err := h.Eval("c.cache", dlvLoadConfig{})
		cached = err == nil && !opdTraceNil(&v)
		t.cached[key] = cached
	}
	if cached {
		return "from the cache"
	}
	return "from the API server"
}

func (t *opdPassTracer) listOpts(h opdHit) (ns, sel string) {
	if h.Eval == nil {
		return "", ""
	}
	v, err := h.Eval("opts", dlvLoadConfig{FollowPointers: true, MaxVariableRecurse: 6, MaxStringLen: 300, MaxArrayValues: 16, MaxStructFields: 8})
	if err != nil {
		return "", ""
	}
	var sels []string
	for i := range v.Children {
		b := opdFollow(&v.Children[i])
		if b.null || b.v.Unreadable != "" {
			continue
		}
		_, name := opdSplitType(opdTypeOf(b.v))
		switch name {
		case "InNamespace":
			ns = b.v.Value
		case "MatchingLabels", "HasLabels":
			sels = append(sels, opdTracePairs(b.v)...)
		case "MatchingFields":
			sels = append(sels, opdTracePairs(b.v)...)
		case "ListOptions", "DeleteAllOfOptions":
			ns = orDefault(opdStr(b.v, "Namespace"), ns)
			sels = append(sels, opdTraceReqs(opdFieldOf(b.v, "LabelSelector"))...)
			if n := opdFieldOf(b.v, "ListOptions"); n != nil {
				ns = orDefault(opdStr(n, "Namespace"), ns)
				sels = append(sels, opdTraceReqs(opdFieldOf(n, "LabelSelector"))...)
			}
		case "MatchingLabelsSelector":
			sels = append(sels, opdTraceReqs(opdFieldOf(b.v, "Selector"))...)
		}
	}
	return ns, strings.Join(sels, ",")
}

func opdTracePairs(m *dlvVariable) (out []string) {
	if m.Kind == dkSlice {
		for i := range m.Children {
			out = append(out, m.Children[i].Value)
		}
		return out
	}
	for i := 0; i+1 < len(m.Children); i += 2 {
		out = append(out, m.Children[i].Value+"="+m.Children[i+1].Value)
	}
	slices.Sort(out)
	return out
}

// opdTraceReqs reads a labels.Selector: a list of requirements {key, operator, strValues}.
func opdTraceReqs(v *dlvVariable) (out []string) {
	if v == nil {
		return nil
	}
	l := opdFollow(v).v
	for i := range l.Children {
		r := &l.Children[i]
		key, op := opdStr(r, "key"), opdStr(r, "operator")
		var vals []string
		if x := opdFieldOf(r, "strValues"); x != nil {
			for j := range x.Children {
				vals = append(vals, x.Children[j].Value)
			}
		}
		switch {
		case key == "":
		case op == "exists":
			out = append(out, key)
		case op == "!":
			out = append(out, "!"+key)
		case (op == "=" || op == "==" || op == "in") && len(vals) == 1:
			out = append(out, key+"="+vals[0])
		default:
			out = append(out, key+" "+op+" ("+strings.Join(vals, ",")+")")
		}
	}
	return out
}

func opdTraceKubeKind(r opdObjRef) string {
	k := strings.ToLower(r.Kind)
	if g, _, ok := strings.Cut(r.APIVersion, "/"); ok && strings.Contains(g, ".") && !strings.HasSuffix(g, ".k8s.io") {
		k += "." + g
	}
	return k
}

func opdTraceKubeNS(ns string) string {
	if ns == "" {
		return ""
	}
	return " -n " + ns
}

func opdTraceSelector(s string) string {
	s = strings.TrimSpace(strings.TrimPrefix(s, "all"))
	if s == "" {
		return ""
	}
	return " -l " + opdTraceQuote(s)
}

func opdTraceQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./=:,@%+", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (t *opdPassTracer) readWrite(h opdHit, pt opdTracePoint, c *opdCall, args []dlvVariable) *opdTWrite {
	w := &opdTWrite{verb: pt.Verb, how: "full", status: pt.Status}
	obj := opdTraceArg(args, "obj")
	w.ref = opdTraceTypeRef(obj)
	w.ref.NS, w.ref.Name, w.ref.RV = opdTraceExpr(h, opdObjExprs[0]), opdTraceExpr(h, opdObjExprs[1]), opdTraceExpr(h, opdObjExprs[2])
	if pt.Status { // status is by far the commonest subresource; scale and eviction exist too
		if v, err := t.eval(h, "sc.subResource", dlvLoadConfig{MaxStringLen: 60}); err == nil && v.Value != "" && v.Value != "status" {
			w.status = false
			c.Verb = strings.TrimPrefix(c.Verb, "Status")
			c.Text = "subresource " + v.Value
		}
	}
	if w.ref.Kind == "" { // unstructured, or an apply configuration: the object itself says what it is
		doc := t.unstructuredMeta(h)
		w.ref = opdObjRef{APIVersion: doc.APIVersion, Kind: doc.Kind, NS: orDefault(w.ref.NS, doc.NS), Name: orDefault(w.ref.Name, doc.Name), RV: orDefault(w.ref.RV, doc.RV)}
	} else if pt.Kind == "apply" {
		for f, dst := range map[string]*string{"Name": &w.ref.Name, "Namespace": &w.ref.NS} {
			if v, err := t.eval(h, "obj."+f, dlvLoadConfig{FollowPointers: true, MaxStringLen: 300}); err == nil {
				*dst = opdNumber(opdFollow(&v).v)
			}
		}
	}
	c.Kind, c.NS, c.Name = w.ref.Kind, w.ref.NS, w.ref.Name
	// The object as it is now, before the call reaches the API server: read beside the memory.
	if t.deps.Live != nil && w.ref.Name != "" && c.Verb != "Create" {
		w.liveCh = make(chan map[string]any, 1)
		ref := w.ref
		ref.RV = ""
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), opdTraceLiveWait)
			defer cancel()
			d, err := t.deps.Live(ctx, ref)
			if err != nil {
				d = nil
			}
			w.liveCh <- d
		}()
	}
	if pt.Kind != "delete" && h.Eval != nil {
		t.readSent(h, pt, w, args)
	}
	if w.liveCh != nil {
		select {
		case w.live = <-w.liveCh:
		case <-time.After(max(0, opdTraceLiveWait-time.Since(h.At))):
		}
	}
	return w
}

func (t *opdPassTracer) eval(h opdHit, expr string, cfg dlvLoadConfig) (dlvVariable, error) {
	if h.Eval == nil {
		return dlvVariable{}, fmt.Errorf("no way to read %s", expr)
	}
	v, err := h.Eval(expr, cfg)
	if err == nil && v.Unreadable != "" {
		err = fmt.Errorf("%s: %s", expr, v.Unreadable)
	}
	return v, err
}

// bytesText reads a []byte that holds text. A slice begins like a string, with an address and a
// length, so it is read as one: Delve's own string(x) takes every byte on its own, 26 kB in 30 ms.
func (t *opdPassTracer) bytesText(h opdHit, expr string, most int) (s string, whole bool) {
	v, err := t.eval(h, expr, dlvLoadConfig{})
	if err != nil || v.Kind != dkSlice || v.Len <= 0 {
		return "", false
	}
	if v.Addr == 0 || v.Flags&dfFakeAddr != 0 {
		v, err = t.eval(h, "string("+expr+")", dlvLoadConfig{MaxStringLen: most})
	} else {
		v, err = t.eval(h, fmt.Sprintf("*(*%q)(%d)", "string", v.Addr), dlvLoadConfig{MaxStringLen: most})
	}
	if err != nil {
		return "", false
	}
	return v.Value, int64(len(v.Value)) >= v.Len
}

func (t *opdPassTracer) unstructuredMeta(h opdHit) opdObjRef {
	ref := t.unstructuredRef(h, "obj")
	v, err := t.eval(h, `obj.Object["metadata"]`, dlvLoadConfig{FollowPointers: true, MaxVariableRecurse: 2, MaxStringLen: 300, MaxArrayValues: 32, MaxStructFields: -1})
	if err == nil {
		if m, ok := opdDocReveal(v, nil).(map[string]any); ok {
			s := func(k string) string { x, _ := m[k].(string); return x }
			ref.NS, ref.Name, ref.RV = s("namespace"), s("name"), s("resourceVersion")
		}
	}
	return ref
}

// readSent loads what a write carries.
func (t *opdPassTracer) readSent(h opdHit, pt opdTracePoint, w *opdTWrite, args []dlvVariable) {
	end := time.Now().Add(opdTraceReadMax)
	if pt.Kind == "patch" {
		pv := opdTraceArg(args, "patch")
		typ := ""
		if pv != nil && len(pv.Children) > 0 {
			typ = pv.Children[0].Type
		}
		switch {
		case strings.HasSuffix(typ, "client.patch"): // RawPatch: the very bytes
			w.how = "apply"
			if v, err := t.eval(h, "patch.patchType", dlvLoadConfig{MaxStringLen: 100}); err == nil {
				switch {
				case strings.Contains(v.Value, "json-patch"):
					w.how = "json"
				case strings.Contains(v.Value, "merge"):
					w.how = "merge"
				}
			}
			if s, whole := t.bytesText(h, "patch.data", 1<<20); s != "" {
				w.data, w.partial = s, !whole
				return
			}
		case strings.HasSuffix(typ, "client.mergeFromPatch"):
			w.how = "merge"
			if f, cut := t.object(h, "patch.from", w, end); f != nil {
				w.from, w.partial = f, cut
			}
		default: // client.Apply: the object itself is the patch
			w.how = "apply"
		}
	} else if pt.Kind == "apply" {
		w.how = "apply"
	}
	o, cut := t.object(h, "obj", w, end)
	w.obj, w.partial = o, w.partial || cut
}

var opdTraceDeep = dlvLoadConfig{FollowPointers: true, MaxVariableRecurse: 20, MaxStringLen: 1 << 16, MaxArrayValues: 250, MaxStructFields: -1}

// object loads a Kubernetes object field by field, so that what nobody compares is not read: the
// managed fields, a Secret's bytes, the status when the write does not touch it, the spec when it is
// the status that is written. Fields that are left when the time is up are said to be missing.
func (t *opdPassTracer) object(h opdHit, expr string, w *opdTWrite, end time.Time) (*dlvVariable, bool) {
	top, err := t.eval(h, expr, dlvLoadConfig{FollowPointers: true, MaxVariableRecurse: 0, MaxStringLen: 1 << 16, MaxArrayValues: 0, MaxStructFields: -1})
	if err != nil {
		return nil, true
	}
	b := opdFollow(&top)
	if b.null || b.v.Kind != dkStruct {
		return nil, true
	}
	x, cut := b.v, false
	kids := x.Children[:0:0]
	for _, k := range x.Children {
		cfg := opdTraceDeep
		switch k.Name {
		case "Status":
			if !w.status {
				continue
			}
		case "Spec":
			if w.status {
				continue
			}
		case "TypeMeta":
			cfg = dlvLoadConfig{MaxStringLen: 200, MaxStructFields: -1}
		case "ObjectMeta":
			cfg = dlvLoadConfig{FollowPointers: true, MaxVariableRecurse: 1, MaxStringLen: 1 << 16, MaxArrayValues: 250, MaxStructFields: -1}
		case "Data", "BinaryData", "StringData":
			if w.ref.Kind == "Secret" || k.Name == "BinaryData" {
				cfg = dlvLoadConfig{FollowPointers: true, MaxVariableRecurse: 1, MaxStringLen: 8, MaxArrayValues: 64, MaxStructFields: -1}
			}
		}
		if k.Kind != dkStruct && k.Kind != dkMap && k.Kind != dkSlice && k.Kind != dkPtr && k.Kind != dkInterface ||
			k.Kind != dkStruct && k.Kind != dkPtr && k.Len == 0 {
			kids = append(kids, k)
			continue
		}
		if time.Now().After(end) {
			cut = true
			continue
		}
		v, err := t.eval(h, expr+"."+k.Name, cfg)
		if err != nil {
			cut = true
			continue
		}
		v.Name = k.Name
		if k.Name == "ObjectMeta" {
			own := v.Children[:0:0]
			for _, f := range v.Children {
				if f.Name == "ManagedFields" {
					continue
				}
				if f.Name == "OwnerReferences" && f.Len > 0 {
					if o, err := t.eval(h, expr+".ObjectMeta.OwnerReferences", dlvLoadConfig{FollowPointers: true, MaxVariableRecurse: 4, MaxStringLen: 300, MaxArrayValues: 16, MaxStructFields: -1}); err == nil {
						o.Name = f.Name
						f = o
					}
				}
				own = append(own, f)
			}
			v.Children, v.Len = own, int64(len(own))
		}
		kids = append(kids, v)
	}
	x.Children, x.Len = kids, int64(len(kids))
	return &top, cut
}

// ---------------------------------------------------------------- databases

// host names the pod behind an address, or keeps a Service's short name.
func (t *opdPassTracer) host(addr string) string {
	if addr == "" {
		return ""
	}
	h, port, err := net.SplitHostPort(addr)
	if err != nil {
		h, port = addr, ""
	}
	if ip := net.ParseIP(h); ip != nil {
		if t.deps.Watcher != nil {
			if _, name := t.deps.Watcher.PodByIP(h); name != "" {
				h = name
			}
		}
	} else {
		h = strings.TrimSuffix(strings.TrimSuffix(h, ".cluster.local"), ".svc")
	}
	if port != "" {
		return h + ":" + port
	}
	return h
}

func opdTraceHostOnly(h string) string {
	if a, _, err := net.SplitHostPort(h); err == nil {
		return a
	}
	return h
}

var (
	opdTraceSpaces = regexp.MustCompile(`\s+`)
	opdTraceVerif  = regexp.MustCompile(`SCRAM-SHA-256\$[^'"\s]+|\bmd5[0-9a-f]{32}\b|\$A\$005\$[^'"]*`)
	opdTraceSQLPwd = regexp.MustCompile(`(?i)\b(identified\b[^';]*?\bby|(?:source_|master_)?password\s*(?:=|\()?|\bAS)\s*'(?:[^'\\]|\\.|'')*'`)
	opdTraceIsPwd  = regexp.MustCompile(`(?i)identified|password|passwd|secret|private.?key`)
)

// opdTraceStmt is a statement on one line, without its passwords.
func opdTraceStmt(s string) string {
	s = strings.TrimSpace(opdTraceSpaces.ReplaceAllString(s, " "))
	s = opdTraceVerif.ReplaceAllString(s, k8sMasked)
	if opdTraceIsPwd.MatchString(s) {
		s = opdTraceSQLPwd.ReplaceAllString(s, "${1} '"+k8sMasked+"'")
	}
	return opdCut(k8sMaskText(s), opdTraceText)
}

// sqlText puts the parameters into a statement, unless it is about a password.
func (t *opdPassTracer) sqlText(h opdHit, q string) string {
	if strings.Contains(q, "?") && !opdTraceIsPwd.MatchString(q) {
		if v, err := t.eval(h, "args", dlvLoadConfig{FollowPointers: true, MaxVariableRecurse: 1, MaxStringLen: 200, MaxArrayValues: 32}); err == nil {
			for i := range v.Children {
				b := opdFollow(&v.Children[i])
				x := opdNumber(b.v)
				if b.v.Kind == dkString {
					x = "'" + strings.ReplaceAll(b.v.Value, "'", "''") + "'"
				}
				if b.null || b.v.Unreadable != "" || x == "" {
					break
				}
				if j := strings.IndexByte(q, '?'); j >= 0 {
					q = q[:j] + strings.ReplaceAll(x, "?", "\x00") + q[j+1:]
				}
			}
			q = strings.ReplaceAll(q, "\x00", "?")
		}
	}
	return opdTraceStmt(q)
}

func opdTraceMySQL(host, stmt string) string {
	if host == "" || stmt == "" {
		return ""
	}
	h, port, err := net.SplitHostPort(host)
	if err != nil {
		h, port = host, "3306"
	}
	return "mysql -uoperator -p -h " + h + " -P " + port + " -e " + opdTraceQuote(stmt)
}

// opdTraceFirstText is the first text among the arguments: the statement, whatever it is called.
func opdTraceFirstText(h opdHit, args []dlvVariable) string {
	for i := range args {
		a := &args[i]
		if a.Flags&16 != 0 {
			continue
		}
		if a.Kind == dkString && a.Value != "" {
			if int64(len(a.Value)) < a.Len && h.Eval != nil {
				if v, err := h.Eval(a.Name, dlvLoadConfig{MaxStringLen: 2 * opdTraceText}); err == nil {
					return v.Value
				}
			}
			return a.Value
		}
		if a.Kind == dkSlice && strings.HasSuffix(a.Type, "[]string") && a.Len > 0 && h.Eval != nil {
			if v, err := h.Eval(a.Name, dlvLoadConfig{MaxVariableRecurse: 1, MaxStringLen: 2000, MaxArrayValues: 64}); err == nil {
				var ss []string
				for j := range v.Children {
					ss = append(ss, v.Children[j].Value)
				}
				return strings.Join(ss, " ")
			}
		}
	}
	return ""
}

// psql reads the statements that go to psql's standard input: a strings.Reader, a bytes.Reader or a
// bytes.Buffer.
func (t *opdPassTracer) psql(h opdHit) string {
	v, err := t.eval(h, "sql", dlvLoadConfig{FollowPointers: true, MaxVariableRecurse: 1, MaxStringLen: 2 * opdTraceText, MaxArrayValues: 0, MaxStructFields: -1})
	if err != nil {
		return "psql"
	}
	b := opdFollow(&v)
	switch opdTypeOf(b.v) {
	case "strings.Reader":
		return opdTraceStmt(opdStr(b.v, "s"))
	case "bytes.Reader":
		if s, _ := t.bytesText(h, "sql.s", 2*opdTraceText); s != "" {
			return opdTraceStmt(s)
		}
	case "bytes.Buffer":
		if s, _ := t.bytesText(h, "sql.buf", 2*opdTraceText); s != "" {
			return opdTraceStmt(s)
		}
	}
	return "psql"
}

func (t *opdPassTracer) mongo(h opdHit, c *opdCall) {
	if v, err := t.eval(h, "c.deployment.cfg.SeedList", dlvLoadConfig{FollowPointers: true, MaxVariableRecurse: 1, MaxStringLen: 300, MaxArrayValues: 8}); err == nil {
		var hs []string
		for i := range v.Children {
			hs = append(hs, t.host(v.Children[i].Value))
		}
		c.Host = strings.Join(hs, ",")
	} else { // on a single connection: the driver's own handshake and login
		c.Verb = ""
		return
	}
	db := ""
	if v, err := t.eval(h, "c.database", dlvLoadConfig{MaxStringLen: 100}); err == nil {
		db = v.Value
	}
	c.Text = "a command"
	if v, err := t.eval(h, "c.command", dlvLoadConfig{MaxVariableRecurse: 1, MaxArrayValues: 700}); err == nil {
		if doc := opdTraceBSON(opdBytesOf(&v)); doc != "" {
			c.Text = doc
		}
	}
	c.Text = opdCut(k8sMaskText(c.Text), opdTraceText)
	if db != "" {
		if hs := strings.Split(c.Host, ","); hs[0] != "" && strings.HasPrefix(c.Text, "{") {
			c.Kubectl = "mongosh -u clusterAdmin -p --host " + hs[0] + " --eval " + opdTraceQuote("db.getSiblingDB(\""+db+"\").runCommand("+c.Text+")")
		}
		c.Text = db + ": " + c.Text
	}
}

// opdTraceBSON prints a command as mongosh would take it, as far as its bytes were read, with the
// values of fields that hold a secret hidden.
func opdTraceBSON(b []byte) string {
	s, _ := opdTraceBSONDoc(b, false, 0)
	return s
}

func opdTraceBSONDoc(b []byte, list bool, depth int) (string, bool) {
	if len(b) < 5 || depth > 12 {
		return "", false
	}
	i, whole := 4, true
	n32 := func(at int) int {
		if at+4 > len(b) {
			return -1
		}
		return int(int32(uint32(b[at]) | uint32(b[at+1])<<8 | uint32(b[at+2])<<16 | uint32(b[at+3])<<24))
	}
	n64 := func(at int) int64 {
		var u uint64
		for k := 0; k < 8; k++ {
			u |= uint64(b[at+k]) << (8 * k)
		}
		return int64(u)
	}
	var parts []string
	for i < len(b) && b[i] != 0 {
		typ := b[i]
		e := slices.Index(b[i+1:], 0)
		if e < 0 {
			whole = false
			break
		}
		key := string(b[i+1 : i+1+e])
		i += e + 2
		val, size := "", 0
		switch typ {
		case 0x01, 0x09, 0x11, 0x12:
			size = 8
			if i+8 > len(b) {
				break
			}
			switch typ {
			case 0x01:
				val = opdTraceBSONFloat(uint64(n64(i)))
			case 0x09:
				val = "ISODate(" + strconv.Quote(time.UnixMilli(n64(i)).UTC().Format(time.RFC3339)) + ")"
			case 0x11:
				u := uint64(n64(i))
				val = fmt.Sprintf("Timestamp(%d, %d)", u>>32, uint32(u))
			default:
				val = strconv.FormatInt(n64(i), 10)
			}
		case 0x02, 0x0D, 0x0E:
			n := n32(i)
			if n < 1 {
				return "", false
			}
			size = 4 + n
			if i+size <= len(b) {
				val = strconv.Quote(string(b[i+4 : i+3+n]))
			}
		case 0x03, 0x04:
			size = n32(i)
			if size < 5 {
				return "", false
			}
			val, _ = opdTraceBSONDoc(b[i:min(len(b), i+size)], typ == 0x04, depth+1)
		case 0x05:
			n := n32(i)
			if n < 0 {
				return "", false
			}
			size, val = 5+n, "BinData()"
		case 0x07:
			size = 12
			if i+12 <= len(b) {
				val = fmt.Sprintf("ObjectId(\"%x\")", b[i:i+12])
			}
		case 0x08:
			size = 1
			if i < len(b) {
				val = strconv.FormatBool(b[i] == 1)
			}
		case 0x10:
			size = 4
			if i+4 <= len(b) {
				val = strconv.Itoa(n32(i))
			}
		case 0x0A, 0x06:
			val = "null"
		default:
			return strings.Join(parts, ", "), false
		}
		if i+size > len(b) {
			whole = false
		}
		if val == "" {
			val = "…"
		}
		if !list && (opdHoldsSecret(key) || key == "pwd") && typ == 0x02 {
			val = strconv.Quote(k8sMasked)
		}
		if list {
			parts = append(parts, val)
		} else if opdTracePlainKey(key) {
			parts = append(parts, key+": "+val)
		} else {
			parts = append(parts, strconv.Quote(key)+": "+val)
		}
		if i += size; !whole {
			parts = append(parts, "…")
			break
		}
	}
	if list {
		return "[" + strings.Join(parts, ", ") + "]", whole
	}
	return "{" + strings.Join(parts, ", ") + "}", whole
}

func opdTracePlainKey(k string) bool {
	return k != "" && strings.IndexFunc(k, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || r >= '0' && r <= '9')
	}) < 0
}

// ---------------------------------------------------------------- exec

func (t *opdPassTracer) execArgs(h opdHit) (ns, pod, container string, cmd []string) {
	args := t.args(h)
	str := func(names ...string) string {
		for _, n := range names {
			if a := opdTraceArg(args, n); a != nil && a.Kind == dkString {
				return a.Value
			}
		}
		return ""
	}
	ns, pod = opdTraceExpr(h, opdPodExprs[0]), opdTraceExpr(h, opdPodExprs[1])
	if pod == "" {
		ns, pod = str("namespace"), str("pod", "podName")
	}
	container = str("containerName", "container")
	if h.Eval != nil {
		if v, err := h.Eval("command", dlvLoadConfig{MaxVariableRecurse: 1, MaxStringLen: 2000, MaxArrayValues: 64}); err == nil {
			for i := range v.Children {
				cmd = append(cmd, v.Children[i].Value)
			}
		}
	}
	return ns, pod, container, cmd
}

var opdTraceArgPwd = regexp.MustCompile(`^(--?(?:p|password|pwd|passwd)=?)(.+)$`)

// opdTraceCommand is a command as one would type it, without its passwords.
func opdTraceCommand(cmd []string) string {
	out := make([]string, len(cmd))
	hide := false
	for i, a := range cmd {
		switch m := opdTraceArgPwd.FindStringSubmatch(a); {
		case hide:
			a, hide = k8sMasked, false
		case i > 0 && m != nil && (m[1] == "-p" && opdTraceDBClient(cmd[0]) || strings.HasPrefix(m[1], "--") && strings.HasSuffix(m[1], "=")):
			a = m[1] + k8sMasked
		case i > 0 && (a == "--password" || a == "-p" && strings.Contains(cmd[0], "mongo")):
			hide = true
		default:
			a = opdTraceStmtKeep(a)
		}
		out[i] = opdTraceQuote(a)
	}
	return opdCut(k8sMaskText(strings.Join(out, " ")), opdTraceText)
}

func opdTraceStmtKeep(s string) string {
	s = opdTraceVerif.ReplaceAllString(s, k8sMasked)
	if opdTraceIsPwd.MatchString(s) {
		s = opdTraceSQLPwd.ReplaceAllString(s, "${1} '"+k8sMasked+"'")
	}
	return k8sMaskText(s)
}

func opdTraceDBClient(prog string) bool {
	prog = prog[strings.LastIndexByte(prog, '/')+1:]
	return strings.HasPrefix(prog, "mysql") || strings.HasPrefix(prog, "maria") || strings.HasPrefix(prog, "xtrabackup") || strings.HasPrefix(prog, "pt-")
}

func opdTraceJSON(s string) any {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var d any
	if dec.Decode(&d) != nil {
		return nil
	}
	return d
}

func opdTraceBSONFloat(bits uint64) string {
	return strconv.FormatFloat(math.Float64frombits(bits), 'g', -1, 64)
}
