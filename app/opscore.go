package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	yamlv3 "go.yaml.in/yaml/v3"
)

// opscore.go: one capture, opened. Every part of Operator Summary reads an *opsCase: the files, the
// objects with the line each begins at, their graph, and what the other parts made of them.
//
// Nothing here writes to a cluster, and every text that leaves goes through a mask that keeps the
// line numbers.

type opsCase struct {
	Src    string // dump:<id>
	Dump   *k8sDump
	Files  opFiles
	Moment *k8sMoment
	M      *opModel // what the first parser reads: images, certificates, summaries …
	At     time.Time
	App    *App // nil in a test

	Objs     []*opsObj
	byUID    map[string]*opsObj
	byRef    map[string]*opsObj // k8sRefKey, and the kind alone for cluster-scoped ones
	byFile   map[string][]*opsObj
	clusters []opsCluster
	pickOf   map[string]string // uid → cluster id

	mu    sync.Mutex
	made  map[string]*opsMade
	lines map[string][]string
}

type opsMade struct {
	once sync.Once
	v    any
}

// opsObj is an object of the capture and where it is written.
type opsObj struct {
	*k3dRawItem
	File string
	Line int // the line of its first field
	End  int // the last line
	Doc  map[string]any
}

func (o *opsObj) Ref() *opsRef {
	if o == nil {
		return nil
	}
	return &opsRef{Kind: o.Kind, NS: o.Metadata.Namespace, Name: o.Metadata.Name, UID: k8sUID(o.k3dRawItem)}
}

// Get reads a field by its path: "spec.pxc.resources.limits.memory", "spec.containers[name=pxc].image",
// "status.conditions[type=Ready].status", "spec.tolerations[0]". nil when it is not there.
func (o *opsObj) Get(p string) any {
	if o == nil {
		return nil
	}
	return opsAt(o.Doc, p)
}

// Str is Get as text: "" when it is not there.
func (o *opsObj) Str(p string) string { return opsText1(o.Get(p)) }

// Num is Get as a number.
func (o *opsObj) Num(p string) (float64, bool) {
	switch v := o.Get(p).(type) {
	case float64:
		return v, true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(v, 64)
		return f, err == nil
	}
	return 0, false
}

func (o *opsObj) Created() int64 { return opsMS(o.Metadata.CreationTimestamp) }

func opsText1(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case json.Number:
		return x.String()
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// opsMS reads a Kubernetes time as milliseconds, 0 when it is none.
func opsMS(s string) int64 {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UnixMilli()
	}
	return 0
}

// opsSteps splits a path at its dots, but not inside [ ].
func opsSteps(p string) (out []string) {
	depth, from := 0, 0
	for i, c := range p {
		switch {
		case c == '[':
			if depth == 0 && i > from {
				out = append(out, p[from:i])
				from = i
			}
			depth++
		case c == ']':
			if depth--; depth == 0 {
				out = append(out, p[from:i+1])
				from = i + 1
			}
		case c == '.' && depth == 0:
			if i > from {
				out = append(out, p[from:i])
			}
			from = i + 1
		}
	}
	if from < len(p) {
		out = append(out, p[from:])
	}
	return out
}

func opsAt(v any, p string) any {
	for _, s := range opsSteps(p) {
		if !strings.HasPrefix(s, "[") {
			m, ok := v.(map[string]any)
			if !ok {
				return nil
			}
			v = m[s]
			continue
		}
		l, ok := v.([]any)
		if !ok {
			return nil
		}
		s = strings.Trim(s, "[]")
		if k, want, ok := strings.Cut(s, "="); ok {
			v = nil
			for _, it := range l {
				if m, ok := it.(map[string]any); ok && opsText1(m[k]) == want {
					v = it
					break
				}
			}
			continue
		}
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 || n >= len(l) {
			return nil
		}
		v = l[n]
	}
	return v
}

// ---------------------------------------------------------------- opening

// opsOpen reads a capture. when is its time (RFC 3339), "" to take the newest event's.
func opsOpen(src string, f opFiles, when string) (*opsCase, error) {
	c := &opsCase{Src: src, Files: f, byUID: map[string]*opsObj{}, byRef: map[string]*opsObj{}, byFile: map[string][]*opsObj{},
		pickOf: map[string]string{}, made: map[string]*opsMade{}, lines: map[string][]string{}}
	c.Moment = k8sMomentOfArchive(f, when)
	c.At = c.Moment.At
	if len(c.Moment.Items) == 0 {
		return nil, errors.New("there are no Kubernetes objects in this archive. Is it a pt-k8s-debug-collector cluster-dump?")
	}
	// The moment keeps what it worked out, without a lock: work it out before requests share it.
	c.Moment.graph()
	c.Moment.objects()
	k8sRolesOf(c.Moment)
	c.Moment.placement()
	m, err := parseOpFiles(f, src)
	if err != nil {
		return nil, err
	}
	c.M = m
	c.place()
	c.findClusters()
	if c.At.IsZero() {
		for _, o := range c.Objs {
			if t := o.Created(); t > c.At.UnixMilli() {
				c.At = time.UnixMilli(t)
			}
		}
	}
	return c, nil
}

// opsItemStart is a list item's first line, at the list's own indent.
var opsItemStart = regexp.MustCompile(`^( *)- `)

// opsItemLines gives the first and last line of every item of a Kubernetes List, in order.
func opsItemLines(data []byte) (spans [][2]int) {
	in, indent, from, after := false, -1, 0, false
	n := 0
	for len(data) > 0 {
		var l []byte
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			l, data = data[:i], data[i+1:]
		} else {
			l, data = data, nil
		}
		n++
		if !in {
			in = bytes.HasPrefix(l, []byte("items:"))
			continue
		}
		if len(bytes.TrimSpace(l)) == 0 {
			continue
		}
		lead := len(l) - len(bytes.TrimLeft(l, " "))
		if m := opsItemStart.Find(l); m != nil && (indent < 0 || lead == indent) {
			if from > 0 {
				spans = append(spans, [2]int{from, n - 1})
			}
			indent, from = lead, n
			continue
		}
		if indent >= 0 && lead <= indent && l[lead] != '-' { // "kind: List" after the items
			after = true
			break
		}
	}
	if from > 0 {
		end := n
		if after {
			end = n - 1
		}
		spans = append(spans, [2]int{from, end})
	}
	return spans
}

// place finds the file and the line of every object of the moment.
func (c *opsCase) place() {
	l := k3dReadArchiveLayout(c.Files)
	type at struct {
		file      string
		line, end int
	}
	where := map[string]at{}
	for _, file := range l.Resources {
		data := c.Files[file]
		items := k3dArchiveItems(c.Files, file)
		if len(items) == 0 {
			continue
		}
		spans := opsItemLines(data)
		if len(spans) != len(items) {
			spans = nil
			if len(items) == 1 && !bytes.Contains(data, []byte("\nitems:")) {
				spans = [][2]int{{1, bytes.Count(data, []byte("\n")) + 1}}
			}
		}
		for i, raw := range items {
			var h struct {
				Kind     string `json:"kind"`
				Metadata struct{ Name, Namespace, UID string }
			}
			if json.Unmarshal(raw, &h) != nil {
				continue
			}
			kind := orDefault(h.Kind, k3dResourceKind(file))
			ns := h.Metadata.Namespace
			if dir := path.Dir(file); ns == "" && dir != "." && dir != "cluster-scope" && !strings.Contains(dir, "/") && !k8sClusterScoped[kind] {
				ns = dir
			}
			key := h.Metadata.UID
			if key == "" {
				key = k8sRefKey(kind, ns, h.Metadata.Name)
			}
			if _, ok := where[key]; ok {
				continue // a cluster-scoped object is written under every namespace
			}
			p := at{file: file}
			if spans != nil {
				p.line, p.end = spans[i][0], spans[i][1]
			}
			where[key] = p
		}
	}
	for i := range c.Moment.Items {
		it := &c.Moment.Items[i]
		o := &opsObj{k3dRawItem: it}
		w := where[k8sUID(it)]
		o.File, o.Line, o.End = w.file, w.line, w.end
		dec := json.NewDecoder(bytes.NewReader(it.Raw))
		dec.UseNumber()
		dec.Decode(&o.Doc)
		c.Objs = append(c.Objs, o)
		c.byUID[k8sUID(it)] = o
		c.byRef[k8sRefKey(it.Kind, it.Metadata.Namespace, it.Metadata.Name)] = o
		if o.File != "" {
			c.byFile[o.File] = append(c.byFile[o.File], o)
		}
	}
}

// ---------------------------------------------------------------- objects and relations

func (c *opsCase) Obj(kind, ns, name string) *opsObj {
	if o := c.byRef[k8sRefKey(kind, ns, name)]; o != nil {
		return o
	}
	return c.byRef[k8sRefKey(kind, "", name)]
}

func (c *opsCase) ByRef(r *opsRef) *opsObj {
	if r == nil {
		return nil
	}
	if o := c.byUID[r.UID]; o != nil && r.UID != "" {
		return o
	}
	return c.Obj(r.Kind, r.NS, r.Name)
}

// Kind lists the objects of a kind, in file order.
func (c *opsCase) Kind(kinds ...string) (out []*opsObj) {
	for _, o := range c.Objs {
		for _, k := range kinds {
			if strings.EqualFold(o.Kind, k) {
				out = append(out, o)
			}
		}
	}
	return out
}

// To are the objects o relates to by an edge type (edgeOwns, edgeMounts …); From are the ones that relate to it.
func (c *opsCase) To(o *opsObj, typ string) []*opsObj   { return c.walk(o, typ, true) }
func (c *opsCase) From(o *opsObj, typ string) []*opsObj { return c.walk(o, typ, false) }

func (c *opsCase) walk(o *opsObj, typ string, out bool) (l []*opsObj) {
	if o == nil {
		return nil
	}
	idx := opsMemo(c, "edges", func() map[string][]k8sEdge {
		m := map[string][]k8sEdge{}
		for _, e := range c.Moment.graph() {
			m[">"+e.From] = append(m[">"+e.From], e)
			m["<"+e.To] = append(m["<"+e.To], e)
		}
		return m
	})
	uid := k8sUID(o.k3dRawItem)
	if out {
		for _, e := range idx[">"+uid] {
			if e.Type == typ && c.byUID[e.To] != nil {
				l = append(l, c.byUID[e.To])
			}
		}
		return l
	}
	for _, e := range idx["<"+uid] {
		if e.Type == typ && c.byUID[e.From] != nil {
			l = append(l, c.byUID[e.From])
		}
	}
	return l
}

// Owner is the object at the top of the chain: the custom resource above a pod, or the object itself.
func (c *opsCase) Owner(o *opsObj) *opsObj {
	if o == nil {
		return nil
	}
	if r := c.Moment.rootOwner(o.k3dRawItem); r != nil {
		return c.byUID[k8sUID(r)]
	}
	return o
}

// Events are the ones about an object, oldest first.
func (c *opsCase) Events(o *opsObj) []k8sEvent { return c.Moment.eventsOf(o.k3dRawItem) }

// ---------------------------------------------------------------- clusters

var opsEngines = map[string]string{"perconaxtradbcluster": "pxc", "perconaservermysql": "ps", "perconaservermongodb": "psmdb",
	"perconapgcluster": "pg", "postgrescluster": "pgo", "cluster": "cnpg", "databasecluster": "everest"}

func (c *opsCase) findClusters() {
	taken := map[string]bool{}
	// The resource beneath a DatabaseCluster of OpenEverest. The newer collector writes no uids, so an
	// owner is not always known: then it is the one of the same name and the type that was asked for.
	under := map[string]*opsObj{}
	beneath := map[string]bool{}
	for _, o := range c.Kind("DatabaseCluster") {
		if k := opsEverestChild(c, o); k != nil && k8sGroupOf(o.k3dRawItem) == "everest.percona.com" {
			under[k8sUID(o.k3dRawItem)], beneath[k8sUID(k.k3dRawItem)] = k, true
		}
	}
	for _, o := range c.Objs {
		if beneath[k8sUID(o.k3dRawItem)] {
			continue
		}
		if !k8sIsDatabaseKind(o.Kind) || len(k8sManagedGroups[k8sGroupOf(o.k3dRawItem)]) == 0 {
			continue
		}
		if up := c.Owner(o); up != o && up != nil && k8sIsDatabaseKind(up.Kind) {
			continue // Everest's DatabaseCluster above, or Percona's above Crunchy's
		}
		eng := opsEngines[strings.ToLower(o.Kind)]
		cl := opsCluster{ID: o.Metadata.Namespace + "/" + o.Kind + "/" + o.Metadata.Name, Label: o.Metadata.Namespace + "/" + o.Metadata.Name,
			Engine: eng, Obj: o.Ref(), NS: o.Metadata.Namespace, State: firstNonEmpty(o.Str("status.state"), o.Str("status.status"), o.Str("status.phase"))}
		if k := under[k8sUID(o.k3dRawItem)]; k != nil {
			cl.Under, cl.UnderEngine = k.Ref(), opsEngines[strings.ToLower(k.Kind)]
		}
		c.clusters = append(c.clusters, cl)
		taken[cl.NS] = true
	}
	// A namespace with workloads and no custom resource: read too, or nothing would say so.
	for _, o := range c.Kind("StatefulSet", "Deployment") {
		ns := o.Metadata.Namespace
		if taken[ns] || isSystemNamespace(ns) || opsIsOperator(o) {
			continue
		}
		taken[ns] = true
		c.clusters = append(c.clusters, opsCluster{ID: ns, Label: ns, NS: ns})
	}
	sort.SliceStable(c.clusters, func(i, j int) bool { return c.clusters[i].Label < c.clusters[j].Label })
	byNS := map[string][]string{}
	byUID := map[string]string{}
	for _, cl := range c.clusters {
		byNS[cl.NS] = append(byNS[cl.NS], cl.ID)
		if cl.Obj != nil {
			byUID[cl.Obj.UID] = cl.ID
			if cl.Under != nil {
				byUID[cl.Under.UID] = cl.ID
			}
		}
	}
	for _, o := range c.Objs {
		uid := k8sUID(o.k3dRawItem)
		if id := byUID[k8sUID(c.Owner(o).k3dRawItem)]; id != "" {
			c.pickOf[uid] = id
			continue
		}
		// What acts on a cluster names it; a claim, a Secret or a ConfigMap begins with its name.
		for _, to := range append(c.To(o, edgeActsOn), c.To(o, edgeMadeBy)...) {
			if id := byUID[k8sUID(c.Owner(to).k3dRawItem)]; id != "" {
				c.pickOf[uid] = id
			}
		}
		if c.pickOf[uid] != "" {
			continue
		}
		if ids := byNS[o.Metadata.Namespace]; len(ids) == 1 && !opsIsOperator(o) {
			c.pickOf[uid] = ids[0]
		} else {
			best := ""
			for _, cl := range c.clusters {
				if cl.NS == o.Metadata.Namespace && cl.Obj != nil && (o.Metadata.Labels["app.kubernetes.io/instance"] == cl.Obj.Name ||
					strings.Contains(o.Metadata.Name, cl.Obj.Name)) && len(cl.Obj.Name) > len(best) {
					best, c.pickOf[uid] = cl.Obj.Name, cl.ID
				}
			}
		}
	}
	for i := range c.clusters {
		cl := &c.clusters[i]
		if cl.Obj == nil {
			continue
		}
		o := c.ByRef(cl.Obj)
		managedBy := func(o *opsObj) string {
			for _, dep := range c.From(o, edgeManages) {
				for _, ct := range opsList(dep.Get("spec.template.spec.containers")) {
					if _, tag := splitImage(opsText1(ct["image"])); tag != "" {
						return tag
					}
				}
			}
			return ""
		}
		db := o
		if k := c.ByRef(cl.Under); k != nil {
			db = k
			cl.UnderVersion = firstNonEmpty(managedBy(k), k.Str("spec.crVersion"))
		}
		for _, p := range []string{"spec.pxc.image", "spec.mysql.image", "spec.image", "spec.imageName"} {
			if s := db.Str(p); s != "" {
				_, cl.DB = splitImage(s)
				break
			}
		}
		cl.Version = firstNonEmpty(managedBy(o), o.Str("spec.crVersion"))
	}
}

func opsIsOperator(o *opsObj) bool {
	n := o.Metadata.Name
	for _, g := range k8sManagedGroups {
		for _, w := range g {
			if strings.HasPrefix(n, w) {
				return true
			}
		}
	}
	return false
}

// opsList is a value as a list of objects.
func opsList(v any) (out []map[string]any) {
	l, _ := v.([]any)
	for _, x := range l {
		if m, ok := x.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func (c *opsCase) Clusters() []opsCluster { return c.clusters }

func (c *opsCase) Cluster(id string) *opsCluster {
	for i := range c.clusters {
		if c.clusters[i].ID == id {
			return &c.clusters[i]
		}
	}
	return nil
}

// ClusterOf is the cluster an object belongs to, "" for what serves all of them: nodes, the operator,
// the system's own.
func (c *opsCase) ClusterOf(r *opsRef) string {
	if o := c.ByRef(r); o != nil {
		return c.pickOf[k8sUID(o.k3dRawItem)]
	}
	if r != nil {
		id := ""
		for _, cl := range c.clusters {
			if cl.NS == r.NS {
				if id != "" {
					return ""
				}
				id = cl.ID
			}
		}
		return id
	}
	return ""
}

// In says whether something of a cluster is shown while another is picked. pick "" or "all" shows all.
func opsIn(cluster, pick string) bool {
	return pick == "" || pick == "all" || cluster == "" || cluster == pick
}

// ---------------------------------------------------------------- what the parts make, once

func opsMemo[T any](c *opsCase, key string, f func() T) T {
	c.mu.Lock()
	m := c.made[key]
	if m == nil {
		m = &opsMade{}
		c.made[key] = m
	}
	c.mu.Unlock()
	m.once.Do(func() { m.v = f() })
	return m.v.(T)
}

func (c *opsCase) Findings() []*opsFinding {
	return opsMemo(c, "findings", func() []*opsFinding { return opsFindingsOf(c) })
}
func (c *opsCase) Problems() []*opsProblem {
	return opsMemo(c, "problems", func() []*opsProblem { return opsProblemsOf(c) })
}

// DB is the database's own view, one per cluster that has one.
func (c *opsCase) DB() []*opsDBView {
	return opsMemo(c, "db", func() []*opsDBView { return opsDBOf(c) })
}
func (c *opsCase) DBView(cluster string) *opsDBView {
	for _, v := range c.DB() {
		if v.Cluster == cluster {
			return v
		}
	}
	return nil
}
func (c *opsCase) Lints() []opsLint {
	return opsMemo(c, "lints", func() []opsLint { return opsLintsOf(c) })
}
func (c *opsCase) Backups() *opsBackupView {
	return opsMemo(c, "backups", func() *opsBackupView { return opsBackupsOf(c) })
}
func (c *opsCase) Security() *opsSecurityView {
	return opsMemo(c, "security", func() *opsSecurityView { return opsSecurityOf(c) })
}
func (c *opsCase) OperatorView() *opsOperatorView {
	return opsMemo(c, "operator", func() *opsOperatorView { return opsOperatorOf(c) })
}
func (c *opsCase) Missing() []opsAsk {
	return opsMemo(c, "missing", func() []opsAsk { return opsMissingOf(c) })
}
func (c *opsCase) Moments() []opsMoment {
	return opsMemo(c, "moments", func() []opsMoment { return opsMomentsOf(c) })
}

// Logs are the archive's logs as Log Summary classifies them. An event's source is Sources[Src], whose
// Path is what opLogInputs called it; LogFile gives the archive's own path.
func (c *opsCase) Logs() *lsBundle {
	return opsMemo(c, "logs", func() *lsBundle {
		if c.M.bundle == nil {
			return &lsBundle{}
		}
		return c.M.bundle
	})
}

// LogFile is the archive's file behind a log source's name ("cluster1-pxc-0/pxc", "pxc/events").
func (c *opsCase) LogFile(source string) string {
	return opsMemo(c, "logfiles", func() map[string]string {
		out := map[string]string{}
		for name := range c.Files {
			p := strings.Split(name, "/")
			base := path.Base(name)
			switch {
			case len(p) == 2 && base == "events.yaml":
				out[p[0]+"/events"] = name
			case len(p) == 3 && base == "logs.txt":
				out[p[1]+" (stdout)"] = name
			case opIsContainerLog(p):
				out[p[1]+"/"+strings.TrimSuffix(base, ".log")] = name
			case base == "mysqld-error.log" && len(p) >= 3:
				out[p[1]+"/"+base] = name
			}
		}
		return out
	})[source]
}

// ---------------------------------------------------------------- lines and citations

// Lines is a file as it is shown: masked line by line, so that a line keeps its number.
func (c *opsCase) Lines(name string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if l, ok := c.lines[name]; ok {
		return l
	}
	l := opsMaskLines(name, c.Files[name])
	if len(c.lines) > 60 { // logs are large: the last ones looked at are enough
		clear(c.lines)
	}
	c.lines[name] = l
	return l
}

// opsFileText is a file of which only the lines that are asked for are masked: a log has megabytes, and a
// report quotes a few lines of it. A file whose lines depend on those above (YAML, a private key) is
// masked whole. Lines count from 0 here.
type opsFileText struct {
	c    *opsCase
	name string
	d    *opsFileDoc
	all  []string
}

func (c *opsCase) Text(name string) opsFileText {
	t := opsFileText{c: c, name: name, d: c.opsDoc(name)}
	if t.d.whole {
		t.all = c.Lines(name)
	}
	return t
}

func (t opsFileText) Len() int { return t.d.lines() }

// At is a line as it is shown.
func (t opsFileText) At(i int) string {
	if t.d.whole {
		return t.all[i]
	}
	return t.c.opsLine(t.name, i+1)
}

// Raw is a line as it was written, to look for something in. What is quoted comes from At or CiteLine.
func (t opsFileText) Raw(i int) string { return strings.TrimSuffix(string(t.d.raw(i+1)), "\r") }

var (
	opsPEMBegin = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)
	opsPEMEnd   = regexp.MustCompile(`-----END [A-Z ]*PRIVATE KEY-----`)
	opsYAMLPair = regexp.MustCompile(`^(\s*(?:- )?)("?[\w.\-/]+"?):\s+(\S.*)$`)
)

func opsMaskLines(name string, data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	isYAML := strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml")
	secret := isYAML && (strings.Contains(name, "/secrets/") || path.Base(name) == "secrets.yaml")
	pem, held := false, -1    // held: the indent of a data: block of a Secret
	under, named := -1, false // under: the column of a masked key, whose value may go on; named: an env entry of a secret's name
	for i, l := range lines {
		l = strings.TrimSuffix(l, "\r")
		if !pem && !secret && !named && under < 0 && !opsMayHide(l) { // most lines: nothing any rule looks for
			lines[i] = l
			continue
		}
		switch {
		case pem:
			pem = !opsPEMEnd.MatchString(l)
			lines[i] = k8sMasked
			continue
		case opsPEMBegin.MatchString(l) && !opsPEMEnd.MatchString(l):
			pem = true
			lines[i] = k8sMasked
			continue
		}
		if under >= 0 {
			lead := len(l) - len(strings.TrimLeft(l, " "))
			if lead == len(l) { // an empty line may stand inside the block
				lines[i] = l
				continue
			}
			if lead > under {
				lines[i] = l[:lead] + k8sMasked
				continue
			}
			under = -1
		}
		var m []string
		if isYAML {
			m = opsYAMLPair.FindStringSubmatch(l)
		}
		if m != nil {
			key, v := strings.Trim(m[2], `"`), strings.Trim(m[3], `"'`)
			if !k8sNoSecret(key, v) && (k8sHoldsSecret(key) || named && key == "value") {
				lines[i] = m[1] + m[2] + ": " + k8sMasked
				under, named = len(m[1]), false // a block, or a long value on the lines below
				continue
			}
			named = (key == "name" || key == "key") && k8sHoldsSecret(v)
		} else {
			named = false
		}
		if secret {
			lead := len(l) - len(strings.TrimLeft(l, " "))
			t := strings.TrimSpace(l)
			if held >= 0 && lead > held {
				if k, _, ok := strings.Cut(t, ":"); ok {
					lines[i] = strings.Repeat(" ", lead) + k + ": " + k8sMasked
				} else {
					lines[i] = strings.Repeat(" ", lead) + k8sMasked
				}
				continue
			}
			held = -1
			if t == "data:" || t == "stringData:" {
				held = lead
			}
		}
		lines[i] = k8sMaskLine(l)
	}
	return lines
}

// opsMayHide is false for a line no rule of the mask can change.
func opsMayHide(l string) bool {
	if len(l) < 4 {
		return false
	}
	low := strings.ToLower(l)
	for _, h := range k8sTextHints {
		if strings.Contains(low, h) {
			return true
		}
	}
	return false
}

// CiteLine cites one line of a file, by its place in c.Lines; the cite has the file's own number,
// which is another one after what was left out of a large log (opsarchive.go). mark is the part of it the claim was read from.
func (c *opsCase) CiteLine(file string, line int, mark, claim string) opsCite {
	ct := opsCite{Claim: claim, File: file, Line: c.TrueLine(file, line)}
	l := c.Text(file)
	if line < 1 || line > l.Len() {
		ct.Line = 0
		return ct
	}
	for n := max(1, line-2); n <= min(l.Len(), line+2); n++ {
		t := l.At(n - 1)
		if len(t) > 600 {
			t = opsAround(t, mark, 600)
		}
		x := opsLine{N: c.TrueLine(file, n), Text: t}
		if n == line {
			if x.Mark = mark; mark == "" || !strings.Contains(t, mark) {
				x.Mark = strings.TrimSpace(t)
			}
		}
		ct.Excerpt = append(ct.Excerpt, x)
	}
	return ct
}

// opsAround is the part of a long line around mark.
func opsAround(t, mark string, n int) string {
	i := max(0, strings.Index(t, mark)-n/3)
	for i > 0 && i < len(t) && t[i]&0xC0 == 0x80 {
		i--
	}
	j := min(len(t), i+n)
	for j < len(t) && t[j]&0xC0 == 0x80 {
		j++
	}
	out := t[i:j]
	if i > 0 {
		out = "…" + out
	}
	if j < len(t) {
		out += "…"
	}
	return out
}

// Cite cites a field of an object. Where the field is not there, it cites the object and says so in
// the claim it was given: "no memory limit is set" is a claim about an absence.
func (c *opsCase) Cite(o *opsObj, p, claim string) opsCite {
	if o == nil {
		return opsCite{Claim: claim}
	}
	line, mark := c.fieldLine(o, p)
	ct := c.CiteLine(o.File, line, mark, claim)
	ct.Obj, ct.Path = o.Ref(), p
	return ct
}

// CiteText cites the first line of a file that contains text, from line `from` on.
func (c *opsCase) CiteText(file, text, claim string, from ...int) opsCite {
	at := 1
	if len(from) > 0 {
		at = max(1, from[0])
	}
	l := c.Text(file)
	masked := strings.Contains(text, k8sMasked) // words that were read from a masked line
	for n := at; n <= l.Len(); n++ {
		if !masked && strings.Contains(l.Raw(n-1), text) || masked && strings.Contains(l.At(n-1), text) {
			return c.CiteLine(file, n, text, claim)
		}
	}
	return opsCite{Claim: claim, File: file}
}

// CiteEvent cites a Kubernetes Event by its line in events.yaml.
func (c *opsCase) CiteEvent(e k8sEvent, claim string) opsCite {
	o := c.byUID[e.UID]
	if o == nil {
		at := opsMemo(c, "eventlines", func() map[string][2]any {
			out := map[string][2]any{}
			for _, file := range k3dReadArchiveLayout(c.Files).Events {
				items, spans := k3dArchiveItems(c.Files, file), opsItemLines(c.Files[file])
				if len(items) != len(spans) {
					continue
				}
				for i, raw := range items {
					if ev, ok := k8sParseEvent(raw); ok {
						out[ev.UID] = [2]any{file, spans[i][0]}
					}
				}
			}
			return out
		})[e.UID]
		if at[0] == nil {
			return opsCite{Claim: claim, At: opsMS(e.Last)}
		}
		file, line := at[0].(string), at[1].(int)
		ct := opsCite{Claim: claim, File: file, Line: line}
		for l, n := c.Text(file), line; n <= l.Len() && n < line+200; n++ {
			if t := strings.TrimSpace(l.At(n - 1)); strings.HasPrefix(t, "message:") || strings.HasPrefix(t, "note:") {
				ct = c.CiteLine(file, n, t, claim)
				break
			}
		}
		ct.At = opsMS(e.Last)
		return ct
	}
	ct := c.Cite(o, "message", claim)
	ct.At = opsMS(e.Last)
	return ct
}

// CiteLog cites a record of a classified log.
func (c *opsCase) CiteLog(e lsEvent, claim string) opsCite {
	b := c.Logs()
	if e.Src < 0 || e.Src >= len(b.Sources) {
		return opsCite{Claim: claim}
	}
	file := c.LogFile(b.Sources[e.Src].Name)
	if strings.HasSuffix(file, "events.yaml") { // converted to JSON for the classifier: its lines are not the file's
		ct := c.CiteText(file, strings.TrimSpace(strings.SplitN(e.Message, "\n", 2)[0]), claim)
		ct.At = int64(e.TS * 1000)
		return ct
	}
	ct := c.CiteLine(file, e.Line, "", claim)
	ct.At = int64(e.TS * 1000)
	return ct
}

// fieldLine finds the line of a field inside an object's text. Not found: the object's name.
func (c *opsCase) fieldLine(o *opsObj, p string) (line int, mark string) {
	if o.File == "" || o.Line == 0 {
		return 0, ""
	}
	raw := bytes.Split(c.Files[o.File], []byte("\n"))
	if o.End > len(raw) {
		return o.Line, ""
	}
	chunk := bytes.Join(raw[o.Line-1:o.End], []byte("\n"))
	var doc yamlv3.Node
	if yamlv3.Unmarshal(chunk, &doc) != nil || len(doc.Content) == 0 {
		return o.Line, ""
	}
	n := doc.Content[0]
	if n.Kind == yamlv3.SequenceNode && len(n.Content) > 0 {
		n = n.Content[0]
	}
	root, key := n, n
	for _, s := range opsSteps(p) {
		var next, k *yamlv3.Node
		if strings.HasPrefix(s, "[") {
			s = strings.Trim(s, "[]")
			f, want, by := strings.Cut(s, "=")
			i, err := strconv.Atoi(s)
			for j, it := range n.Content {
				if n.Kind != yamlv3.SequenceNode {
					break
				}
				if !by && err == nil && i == j || by && opsNodeVal(it, f) == want {
					next, k = it, it
					break
				}
			}
		} else if n.Kind == yamlv3.MappingNode {
			for j := 0; j+1 < len(n.Content); j += 2 {
				if n.Content[j].Value == s {
					k, next = n.Content[j], n.Content[j+1]
				}
			}
		}
		if next == nil {
			// The nearest thing above it that is there: "limits:" for a missing memory limit.
			if key == root {
				return o.Line + opsNameLine(root) - 1, o.Metadata.Name
			}
			return o.Line + key.Line - 1, ""
		}
		n, key = next, k
	}
	mark = key.Value
	if n.Kind == yamlv3.ScalarNode && n != key {
		mark = key.Value + ": " + n.Value
	}
	return o.Line + key.Line - 1, mark
}

func opsNodeVal(n *yamlv3.Node, key string) string {
	for i := 0; i+1 < len(n.Content) && n.Kind == yamlv3.MappingNode; i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1].Value
		}
	}
	return ""
}

func opsNameLine(root *yamlv3.Node) int {
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "metadata" {
			md := root.Content[i+1]
			for j := 0; j+1 < len(md.Content); j += 2 {
				if md.Content[j].Value == "name" {
					return md.Content[j].Line
				}
			}
			return root.Content[i].Line
		}
	}
	return 1
}

// ---------------------------------------------------------------- serving

// opsCases keeps the last captures open: every tab asks for the same one.
var opsCases = struct {
	sync.Mutex
	m     map[string]*opsCase
	order []string
}{m: map[string]*opsCase{}}

func opsForget(src string) {
	opsCases.Lock()
	defer opsCases.Unlock()
	delete(opsCases.m, src)
	opsCases.order = slices.DeleteFunc(opsCases.order, func(s string) bool { return s == src })
}

// opsCaseOf opens a kept capture by its id.
func (a *App) opsCaseOf(id int64) (*opsCase, error) {
	d, err := a.store.K8sDump(id)
	if err != nil {
		return nil, errors.New("no such capture")
	}
	src := fmt.Sprintf("dump:%d", id)
	opsCases.Lock()
	c := opsCases.m[src]
	opsCases.Unlock()
	if c != nil {
		c.Dump = &d // its name can have changed
		return c, nil
	}
	f, err := opsReadDump(d)
	if err != nil {
		return nil, err
	}
	if c, err = opsOpen(src, f, d.CapturedAt); err != nil {
		return nil, err
	}
	c.Dump, c.App = &d, a
	opsCases.Lock()
	defer opsCases.Unlock()
	if old := opsCases.m[src]; old != nil {
		return old, nil
	}
	opsCases.m[src] = c
	opsCases.order = append(opsCases.order, src)
	for len(opsCases.order) > 3 {
		delete(opsCases.m, opsCases.order[0])
		opsCases.order = opsCases.order[1:]
	}
	return c, nil
}

// opsFor resolves ?src=dump:<id> of a request and writes the error itself.
func (a *App) opsFor(w http.ResponseWriter, r *http.Request) (*opsCase, bool) {
	return a.opsForSrc(w, r, r.URL.Query().Get("src"))
}

func (a *App) opsForSrc(w http.ResponseWriter, r *http.Request, src string) (*opsCase, bool) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return nil, false
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(src), "dump:"), "upload:"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "src is missing: dump:<id> of a kept capture")
		return nil, false
	}
	c, err := a.opsCaseOf(id)
	if err != nil {
		code := http.StatusBadRequest
		if err.Error() == "no such capture" {
			code = http.StatusNotFound
		}
		writeErr(w, code, err.Error())
		return nil, false
	}
	return c, true
}

// opsPick is ?cluster= checked against the capture: "all" when it is not one of its clusters. With one
// cluster in the capture, that one.
func (c *opsCase) opsPick(r *http.Request) string {
	id := r.URL.Query().Get("cluster")
	if c.Cluster(id) != nil {
		return id
	}
	if id == "" && len(c.clusters) == 1 {
		return c.clusters[0].ID
	}
	return "all"
}
