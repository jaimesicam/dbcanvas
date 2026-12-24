package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	yamlv3 "go.yaml.in/yaml/v3"
	"sigs.k8s.io/yaml"
)

// opsconfig.go: the Configuration tab (spec 5.2). The custom resource as rows of what was set, beside what
// the release's own cr.yaml has; the ConfigMaps of the cluster with their text; and the settings the
// database itself reported.
//
// A default is claimed only where it was read: in cr.yaml of the release (opsdefaults.yaml), or in the
// custom resource definition when the capture has it. Everything else is "set here".

type opsConfigView struct {
	Clusters []opsConfigOne `json:"clusters"`
}

type opsConfigOne struct {
	Cluster  string           `json:"cluster"`
	Label    string           `json:"label"`
	Obj      *opsRef          `json:"obj,omitempty"`
	Release  string           `json:"release,omitempty"` // of the cr.yaml it is compared with
	Doc      string           `json:"doc,omitempty"`     // that file
	Compared string           `json:"compared"`          // what the values stand beside, in a sentence
	Applied  bool             `json:"applied"`           // the capture has what was last applied with kubectl
	Groups   []opsConfigGroup `json:"groups"`
	Rows     []opsConfigRow   `json:"rows"`
	Maps     []opsConfigMap   `json:"maps"`
	Settings *opsSettings     `json:"settings,omitempty"`
}

type opsConfigGroup struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	N     int    `json:"n"`
}

// States of a row.
const (
	opsRowSame    = "same"    // as cr.yaml of the release has it
	opsRowChanged = "changed" // cr.yaml has another value
	opsRowSet     = "set"     // set here; no default is known
	opsRowAbsent  = "absent"  // cr.yaml has it, and it is not set here
)

type opsConfigRow struct {
	Path    string   `json:"path"` // spec.pxc.size
	Group   string   `json:"group"`
	Value   string   `json:"value,omitempty"`
	Long    bool     `json:"long,omitempty"` // a text of several lines
	State   string   `json:"state"`
	Default string   `json:"default,omitempty"`
	From    string   `json:"from,omitempty"` // where the default was read: "cr.yaml of 1.20.0", "the resource definition"
	Applied string   `json:"applied,omitempty"`
	Later   string   `json:"later,omitempty"` // it is not, or not like this, in what was last applied
	Help    string   `json:"help,omitempty"`
	Cite    *opsCite `json:"cite,omitempty"`  // file and line, without an excerpt
	Lints   []int    `json:"lints,omitempty"` // places in the answer of /lint, for the same cluster
}

type opsConfigMap struct {
	Obj   *opsRef        `json:"obj"`
	Cite  *opsCite       `json:"cite,omitempty"`
	Used  []opsRef       `json:"used"`         // the workloads or pods that mount it
	By    string         `json:"by,omitempty"` // the field of the custom resource it was written from
	Parts []opsConfigKey `json:"parts"`
}

type opsConfigKey struct {
	Name  string    `json:"name"`
	File  string    `json:"file"`
	Line  int       `json:"line"`
	Lines []opsLine `json:"lines"`          // with their numbers in the file; 0 when the text was folded there
	More  int       `json:"more,omitempty"` // lines that are not sent
	Bytes int       `json:"bytes"`
}

const opsConfigKeyLines = 400

// ---------------------------------------------------------------- the custom resource as rows

// opsLeaf is one value of an object, with its path as Get reads it and the path cr.yaml is known by.
type opsLeaf struct {
	Path    string // replsets[name=rs0].size
	Generic string // replsets[].size
	V       any
	Line    int
}

// opsLeaves walks a YAML node: every value with the line it is written at.
func opsLeaves(n *yamlv3.Node, at, generic string, line int, out *[]opsLeaf) {
	leaf := func() {
		var v any
		if n.Decode(&v) == nil {
			*out = append(*out, opsLeaf{at, generic, v, line})
		}
	}
	join := func(p, k string) string {
		if p == "" {
			return k
		}
		return p + "." + k
	}
	last := generic[strings.LastIndex(generic, ".")+1:]
	switch n.Kind {
	case yamlv3.MappingNode:
		if len(n.Content) == 0 || crFormOpaque[last] && last != "affinity" || last == "podAffinityTerm" {
			leaf()
			return
		}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			opsLeaves(n.Content[i+1], join(at, k.Value), join(generic, k.Value), k.Line, out)
		}
	case yamlv3.SequenceNode:
		if len(n.Content) == 0 || n.Content[0].Kind != yamlv3.MappingNode || strings.Contains(generic, "ffinity") || crFormOpaque[last] {
			leaf()
			return
		}
		for i, it := range n.Content {
			id := fmt.Sprintf("[%d]", i)
			if name := opsNodeVal(it, "name"); name != "" && !strings.ContainsAny(name, "[]=") {
				id = "[name=" + name + "]"
			}
			opsLeaves(it, at+id, generic+"[]", it.Line, out)
		}
	default:
		leaf()
	}
}

// opsNodeOf is an object's text as a YAML tree; its lines count from the object's first.
func opsNodeOf(c *opsCase, o *opsObj) *yamlv3.Node {
	raw := bytes.Split(c.Files[o.File], []byte("\n"))
	if o.Line == 0 || o.End > len(raw) {
		return nil
	}
	var doc yamlv3.Node
	if yamlv3.Unmarshal(bytes.Join(raw[o.Line-1:o.End], []byte("\n")), &doc) != nil || len(doc.Content) == 0 {
		return nil
	}
	n := doc.Content[0]
	if n.Kind == yamlv3.SequenceNode && len(n.Content) > 0 {
		n = n.Content[0]
	}
	return n
}

// opsNodeAt is the key and the value under a path of plain names.
func opsNodeAt(n *yamlv3.Node, keys ...string) (k, v *yamlv3.Node) {
	v = n
	for _, key := range keys {
		n, v, k = v, nil, nil
		for i := 0; n != nil && n.Kind == yamlv3.MappingNode && i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == key {
				k, v = n.Content[i], n.Content[i+1]
			}
		}
		if v == nil {
			return nil, nil
		}
	}
	return k, v
}

// opsSpecLeaves are the leaves of an object's spec and its finalizers, with true lines of its file.
func opsSpecLeaves(c *opsCase, o *opsObj) (out []opsLeaf) {
	n := opsNodeOf(c, o)
	if n == nil {
		return nil
	}
	if k, f := opsNodeAt(n, "metadata", "finalizers"); f != nil {
		opsLeaves(f, "metadata.finalizers", "metadata.finalizers", k.Line, &out)
	}
	if k, spec := opsNodeAt(n, "spec"); spec != nil {
		var l []opsLeaf
		opsLeaves(spec, "", "", k.Line, &l)
		for _, x := range l {
			x.Path = "spec." + x.Path
			out = append(out, x)
		}
	}
	for i := range out {
		out[i].Line += o.Line - 1
	}
	return out
}

// opsValueText writes a value for a person, masked. long says it has several lines.
func opsValueText(key string, v any) (s string, long bool) {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v), false
	}
	var plain any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	dec.Decode(&plain)
	switch x := k8sMaskValue(key, plain).(type) {
	case string:
		if strings.Contains(x, "\n") {
			return strings.TrimRight(k8sMaskLog(k8sMaskText(x)), "\n"), true
		}
		return k8sMaskLine(x), false
	case map[string]any, []any:
		if l, ok := x.([]any); ok {
			words := []string{}
			for _, it := range l {
				switch it.(type) {
				case map[string]any, []any:
					words = nil
				}
				if words == nil {
					break
				}
				words = append(words, k8sMaskLine(opsText1(it)))
			}
			if words != nil {
				return strings.Join(words, ", "), false
			}
		}
		if m, ok := x.(map[string]any); ok && len(m) == 0 {
			return "{}", false
		}
		j, _ := json.Marshal(x)
		y, err := yaml.JSONToYAML(j)
		if err != nil {
			return string(j), false
		}
		return k8sMaskLog(strings.TrimRight(string(y), "\n")), true
	default:
		return opsText1(x), false
	}
}

// opsSameValue compares two values as Kubernetes would: 1 and "1", 1Gi and 1024Mi.
func opsSameValue(a, b any) bool {
	canon := func(v any) string {
		j, _ := json.Marshal(v)
		return string(j)
	}
	text := func(v any) (string, bool) {
		switch v.(type) {
		case map[string]any, []any, nil:
			return "", false
		}
		return fmt.Sprint(v), true
	}
	if canon(a) == canon(b) {
		return true
	}
	x, ok1 := text(a)
	y, ok2 := text(b)
	if !ok1 || !ok2 {
		return false
	}
	if x == y {
		return true
	}
	m, ok1 := k8sNumber(x)
	n, ok2 := k8sNumber(y)
	return ok1 && ok2 && m == n
}

// opsSchema is the custom resource definition's schema of a resource's spec, nil when the capture has none.
func opsSchemaOf(c *opsCase, o *opsObj) map[string]any {
	return opsMemo(c, "lint.schema."+o.Kind+"."+k8sGroupOf(o.k3dRawItem), func() map[string]any {
		for _, d := range c.Kind("CustomResourceDefinition") {
			if d.Str("spec.names.kind") != o.Kind || d.Str("spec.group") != k8sGroupOf(o.k3dRawItem) {
				continue
			}
			ver := path.Base(opsText1(o.Doc["apiVersion"]))
			for _, v := range opsList(d.Get("spec.versions")) {
				if opsText1(v["name"]) == ver {
					s, _ := opsAt(v, "schema.openAPIV3Schema.properties.spec").(map[string]any)
					return s
				}
			}
		}
		return nil
	})
}

// opsSchemaAt walks the schema to a field, by its generic path.
func opsSchemaAt(s map[string]any, generic string) map[string]any {
	for _, k := range strings.Split(generic, ".") {
		k, items := strings.CutSuffix(k, "[]")
		next, _ := opsLintMap(s["properties"])[k].(map[string]any)
		if next == nil {
			next = opsLintMap(s["additionalProperties"])
		}
		if items {
			next = opsLintMap(next["items"])
		}
		if next == nil {
			return nil
		}
		s = next
	}
	return s
}

func opsLintMap(v any) map[string]any { m, _ := v.(map[string]any); return m }

// opsAppliedOf is the object as it was last applied with kubectl, from its annotation. It is read from the
// file: the moment's objects leave it out.
func opsAppliedOf(c *opsCase, o *opsObj) map[string]any {
	_, v := opsNodeAt(opsNodeOf(c, o), "metadata", "annotations", "kubectl.kubernetes.io/last-applied-configuration")
	if v == nil {
		return nil
	}
	var m map[string]any
	dec := json.NewDecoder(strings.NewReader(v.Value))
	dec.UseNumber()
	if dec.Decode(&m) != nil {
		return nil
	}
	return m
}

func opsConfigRows(c *opsCase, l *opsLinter, one *opsConfigOne) {
	leaves := opsSpecLeaves(c, l.o)
	def := opsDefaultsOf(l.eng, l.cr, l.op)
	schema := opsSchemaOf(c, l.o)
	applied := opsAppliedOf(c, l.o)
	one.Applied = applied != nil
	switch {
	case def != nil:
		one.Release, one.Doc = def.Release, def.Doc
		one.Compared = "Beside each value stands what deploy/cr.yaml of release " + def.Release + " has."
	case schema != nil:
		one.Compared = "DBCanvas has no cr.yaml of this release. Beside a value stands the default of the resource definition in the capture, where it has one."
	default:
		one.Compared = "DBCanvas has no defaults for this release, so the values are shown as they are set here."
	}
	seen := map[string]bool{}
	row := func(p, generic string, v any, line int) {
		seen[p] = true
		key := p[strings.LastIndex(p, ".")+1:]
		r := opsConfigRow{Path: p, State: opsRowSet, Help: crFormHelpFor(strings.ReplaceAll(generic, "[]", ""), key), Cite: &opsCite{File: l.o.File, Line: line, Path: p}}
		r.Value, r.Long = opsValueText(key, v)
		if s := opsSchemaAt(schema, generic); s != nil && strings.HasPrefix(p, "spec.") {
			if d := opsText1(s["description"]); d != "" {
				r.Help = opsFirstSentence(d)
			}
			if d, ok := s["default"]; ok {
				r.Default, _ = opsValueText(key, d)
				r.From, r.State = "the resource definition", opsRowChanged
				if opsSameValue(v, d) {
					r.State = opsRowSame
				}
			}
		}
		if def != nil && strings.HasPrefix(p, "spec.") {
			if d, ok := def.Set[generic]; ok {
				r.Default, _ = opsValueText(key, d)
				r.From, r.State = "cr.yaml of "+def.Release, opsRowChanged
				if opsSameValue(v, d) {
					r.State = opsRowSame
				}
			}
		}
		if applied != nil {
			switch was := opsAt(applied, p); {
			case was == nil:
				r.Later = "It is not in what was last applied with kubectl: it was changed afterwards, or the operator filled it in."
			case !opsSameValue(v, was) && !r.Long:
				r.Applied, _ = opsValueText(key, was)
				r.Later = "It was applied as " + r.Applied + " and changed afterwards."
			case !opsSameValue(v, was):
				r.Later = "It was applied with another value and changed afterwards."
			}
		}
		one.Rows = append(one.Rows, r)
	}
	for _, x := range leaves {
		row(x.Path, x.Generic, x.V, x.Line)
	}
	// What cr.yaml has and this resource does not say: a request that was taken out is as telling as one set.
	if def != nil {
		items := map[string][]string{} // "replsets" → "replsets[name=rs0]", …
		for _, k := range []string{"replsets", "instances"} {
			for i, it := range opsList(l.o.Get("spec." + k)) {
				id := fmt.Sprintf("%s[%d]", k, i)
				if n := opsText1(it["name"]); n != "" {
					id = k + "[name=" + n + "]"
				}
				items[k] = append(items[k], id)
			}
		}
		for _, g := range whySortedKeys(def.Set) {
			paths := []string{g}
			if k, rest, ok := strings.Cut(g, "[]"); ok {
				paths = nil
				for _, id := range items[k] {
					paths = append(paths, id+rest)
				}
			}
			for _, p := range paths {
				if l.o.Get("spec."+p) != nil {
					continue
				}
				key := g[strings.LastIndex(g, ".")+1:]
				r := opsConfigRow{Path: "spec." + p, State: opsRowAbsent, From: "cr.yaml of " + def.Release, Help: crFormHelpFor(strings.ReplaceAll(g, "[]", ""), key)}
				r.Default, _ = opsValueText(key, def.Set[g])
				one.Rows = append(one.Rows, r)
				seen[r.Path] = true
			}
		}
	}
	// The judgement beside its field; a field that nobody set gets a row for it.
	n := 0
	for _, x := range opsLintAll(c).Lints {
		if x.Cluster != l.cl.ID {
			continue
		}
		i := n
		n++
		if x.Obj == nil || x.Obj.Kind != l.o.Kind || x.Obj.Name != l.o.Metadata.Name || x.Field == "" {
			continue
		}
		at := slices.IndexFunc(one.Rows, func(r opsConfigRow) bool { return r.Path == x.Field })
		if at < 0 {
			at = slices.IndexFunc(one.Rows, func(r opsConfigRow) bool {
				return strings.HasPrefix(r.Path, x.Field+".") || strings.HasPrefix(r.Path, x.Field+"[")
			})
		}
		if at < 0 {
			one.Rows = append(one.Rows, opsConfigRow{Path: x.Field, State: opsRowAbsent})
			at = len(one.Rows) - 1
		}
		one.Rows[at].Lints = append(one.Rows[at].Lints, i)
	}
	opsConfigGroups(l, one)
}

func opsFirstSentence(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if i := strings.Index(s, ". "); i > 0 {
		s = s[:i+1]
	}
	if len(s) > 240 {
		s = s[:strings.LastIndexByte(s[:240], ' ')] + "…"
	}
	return s
}

// opsGroupKeys are the chapters of the resources the custom resource editor does not know.
var opsGroupKeys = map[string][]crFormGroup{
	"cnpg": {
		{ID: "cluster", Label: "Cluster", Sections: []string{"metadata", "imageName", "imageCatalogRef", "imagePullPolicy", "primaryUpdateStrategy", "primaryUpdateMethod", "enablePDB", "affinity", "topologySpreadConstraints",
			"replica", "logLevel", "description", "certificates", "enableSuperuserAccess", "superuserSecret", "managed", "nodeMaintenanceWindow"}},
		{ID: "database", Label: "Database", Sections: []string{"instances", "postgresql", "bootstrap", "resources", "storage", "walStorage", "tablespaces", "probes", "startDelay", "stopDelay", "switchoverDelay", "failoverDelay",
			"smartShutdownTimeout", "immediateShutdownTimeout", "livenessProbeTimeout", "replicationSlots", "minSyncReplicas", "maxSyncReplicas", "postgresUID", "postgresGID"}},
		{ID: "backup", Label: "Backup", Sections: []string{"backup", "plugins", "externalClusters"}},
		{ID: "monitor", Label: "Monitoring", Sections: []string{"monitoring"}},
	},
	"everest": {
		{ID: "cluster", Label: "Cluster", Sections: []string{"metadata", "paused", "allowUnsafeConfiguration", "podSchedulingPolicyName", "dataSource"}},
		{ID: "database", Label: "Database", Sections: []string{"engine", "sharding", "engineFeatures"}},
		{ID: "proxy", Label: "Proxy", Sections: []string{"proxy"}},
		{ID: "backup", Label: "Backup", Sections: []string{"backup"}},
		{ID: "monitor", Label: "Monitoring", Sections: []string{"monitoring"}},
	},
}

// opsConfigGroups puts the rows in chapters, in the order cr.yaml reads. For Percona's resources and
// Crunchy's they are the ones of the custom resource editor.
func opsConfigGroups(l *opsLinter, one *opsConfigOne) {
	top := func(p string) string {
		if !strings.HasPrefix(p, "spec.") {
			return "metadata"
		}
		p = strings.TrimPrefix(p, "spec.")
		if i := strings.IndexAny(p, ".["); i > 0 {
			p = p[:i]
		}
		return p
	}
	keys := map[string]bool{}
	for _, r := range one.Rows {
		if k := top(r.Path); k != "metadata" {
			keys[k] = true
		}
	}
	groups := opsGroupKeys[l.eng]
	if groups == nil {
		groups = crFormGroupsFor(l.eng, keys)
	}
	type place struct {
		id      string
		at, sec int
	}
	where := map[string]place{"metadata": {"cluster", 0, -1}}
	for i, g := range groups {
		for j, k := range g.Sections {
			if _, ok := where[k]; !ok {
				where[k] = place{g.ID, i, j}
			}
		}
	}
	at := func(r opsConfigRow) place {
		if p, ok := where[top(r.Path)]; ok {
			return p
		}
		return place{"other", len(groups), 0}
	}
	for i := range one.Rows {
		one.Rows[i].Group = at(one.Rows[i]).id
	}
	sort.SliceStable(one.Rows, func(i, j int) bool {
		a, b := one.Rows[i], one.Rows[j]
		x, y := at(a), at(b)
		switch {
		case x.at != y.at:
			return x.at < y.at
		case x.sec != y.sec:
			return x.sec < y.sec
		}
		return a.Path < b.Path
	})
	one.Groups = []opsConfigGroup{}
	label := map[string]string{"other": "Other", "cluster": "Cluster"}
	for _, g := range groups {
		label[g.ID] = g.Label
	}
	for _, r := range one.Rows {
		i := slices.IndexFunc(one.Groups, func(g opsConfigGroup) bool { return g.ID == r.Group })
		if i < 0 {
			one.Groups = append(one.Groups, opsConfigGroup{ID: r.Group, Label: label[r.Group]})
			i = len(one.Groups) - 1
		}
		one.Groups[i].N++
	}
}

// ---------------------------------------------------------------- ConfigMaps

func opsConfigMaps(c *opsCase, l *opsLinter) []opsConfigMap {
	out := []opsConfigMap{}
	leaves := opsSpecLeaves(c, l.o)
	for _, o := range c.Kind("ConfigMap") {
		if o.Metadata.Namespace != l.cl.NS || c.pickOf[k8sUID(o.k3dRawItem)] != l.cl.ID || o.Metadata.Name == "kube-root-ca.crt" || o.Metadata.Name == "openshift-service-ca.crt" {
			continue
		}
		ct := &opsCite{File: o.File, Line: o.Line}
		m := opsConfigMap{Obj: o.Ref(), Cite: ct, Used: []opsRef{}, Parts: opsConfigKeys(c, o)}
		for _, u := range c.From(o, edgeUses) {
			for _, up := range c.From(u, edgeOwns) { // the workload says it once for all of its pods
				u = up
			}
			if r := *u.Ref(); !slices.Contains(m.Used, r) {
				m.Used = append(m.Used, r)
			}
		}
		data := opsLintMap(o.Doc["data"])
		if len(m.Parts) == 0 {
			continue
		}
		for _, k := range whySortedKeys(data) {
			t := strings.TrimSpace(opsText1(data[k]))
			for _, x := range leaves {
				if s, ok := x.V.(string); ok && t != "" && strings.Contains(s, "\n") && strings.TrimSpace(s) == t {
					m.By = x.Path
				}
			}
		}
		out = append(out, m)
	}
	// Those that a pod reads first: the rest is the operator's own bookkeeping.
	sort.SliceStable(out, func(i, j int) bool {
		if a, b := len(out[i].Used) > 0, len(out[j].Used) > 0; a != b {
			return a
		}
		return out[i].Obj.Name < out[j].Obj.Name
	})
	return out
}

// opsConfigKeys are the entries of a ConfigMap with their lines as the file has them.
func opsConfigKeys(c *opsCase, o *opsObj) (out []opsConfigKey) {
	_, data := opsNodeAt(opsNodeOf(c, o), "data")
	if data == nil || data.Kind != yamlv3.MappingNode {
		return nil
	}
	shown := c.Lines(o.File)
	for i := 0; i+1 < len(data.Content); i += 2 {
		k, v := data.Content[i], data.Content[i+1]
		x := opsConfigKey{Name: k.Value, File: o.File, Line: o.Line + k.Line - 1, Lines: []opsLine{}, Bytes: len(v.Value)}
		text := strings.Split(strings.TrimSuffix(v.Value, "\n"), "\n")
		literal := v.Style&yamlv3.LiteralStyle != 0
		if v.Value == "" {
			out = append(out, x)
			continue
		}
		masked := strings.Split(k8sMaskLog(k8sMaskText(strings.Join(text, "\n"))), "\n")
		for j := range masked {
			if j == opsConfigKeyLines {
				x.More = len(masked) - j
				break
			}
			ln := opsLine{Text: masked[j]}
			if at := x.Line + 1 + j; literal && at <= len(shown) {
				ln.N = at
				// Both masks have their say: the file's own knows what stands around the line.
				if strings.Contains(shown[at-1], k8sMasked) && !strings.Contains(ln.Text, k8sMasked) {
					ln.Text = strings.TrimSpace(shown[at-1])
				}
			}
			x.Lines = append(x.Lines, ln)
		}
		out = append(out, x)
	}
	return out
}

// ---------------------------------------------------------------- what the database reported

type opsSettings struct {
	Pods   []opsSettingsPod `json:"pods"`
	Rows   []opsSetting     `json:"rows"`
	How    string           `json:"how"`
	Differ int              `json:"differ"` // rows on which the members do not agree
}

type opsSettingsPod struct {
	Name string  `json:"name"`
	Obj  *opsRef `json:"obj,omitempty"`
	File string  `json:"file"`
}

type opsSetting struct {
	Name   string            `json:"name"`
	Group  string            `json:"group,omitempty"`
	Values []opsSettingValue `json:"values"` // one per pod, in their order
	Differ bool              `json:"differ,omitempty"`
}

type opsSettingValue struct {
	V    string `json:"v"`
	Line int    `json:"line,omitempty"`
	From string `json:"from,omitempty"` // the file, or the way it was set
}

// The parts of pt-mysql-summary that are settings, and in them the lines that are not.
var (
	opsSumSections = []string{"InnoDB", "MyISAM", "Binary Logging", "Noteworthy Variables", "Table cache"}
	opsSumState    = map[string]bool{"Version": true, "Buffer Pool Fill": true, "Buffer Pool Dirty": true, "Checkpoint Age": true, "InnoDB Queue": true, "Oldest Transaction": true, "History List Len": true,
		"Read Views": true, "Undo Log Entries": true, "Pending I/O Reads": true, "Pending I/O Writes": true, "Pending I/O Flushes": true, "Transaction States": true, "Pct Used": true, "Unflushed": true, "Usage": true,
		"Binlogs": true, "Zero-Sized": true, "Total Size": true, "Tables Leaked": true, "Table Leaked": true}
	opsSumHead     = regexp.MustCompile(`^# (.+?) #{3,}$`)
	opsSumRow      = regexp.MustCompile(`^\s*(\S.*?) \| ?(.*)$`)
	opsLintSumHost = regexp.MustCompile(`^\s*Hostname \| (\S+)`)
	opsMongoOp     = regexp.MustCompile(`^mongod |^mongos `)
)

type opsRead struct {
	group, name, value, from string
	line                     int
}

func opsReadMySQL(lines []string) (out []opsRead) {
	sec := ""
	for i, l := range lines {
		if m := opsSumHead.FindStringSubmatch(l); m != nil {
			sec = m[1]
			continue
		}
		if !slices.Contains(opsSumSections, sec) {
			continue
		}
		if m := opsSumRow.FindStringSubmatch(l); m != nil && !opsSumState[m[1]] && strings.TrimSpace(m[2]) != "" {
			out = append(out, opsRead{sec, m[1], strings.TrimSpace(m[2]), "", i + 1})
		}
	}
	return out
}

// opsReadPG reads pg_gather's copy of pg_settings: what somebody set, not what PostgreSQL brings.
func opsReadPG(lines []string) (out []opsRead) {
	in := false
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "COPY pg_get_confs "):
			in = true
			continue
		case in && strings.HasPrefix(l, `\.`):
			return out
		case !in:
			continue
		}
		f := strings.Split(l, "\t")
		if len(f) != 4 || f[3] == "default" || f[3] == "client" || f[3] == "session" || f[3] == "database" || f[1] == "" {
			continue
		}
		v := f[1]
		if f[2] != `\N` && f[2] != "" {
			v = opsPGValue(v, f[2])
		}
		from := f[3]
		if strings.HasPrefix(from, "/") {
			from = path.Base(from)
		}
		out = append(out, opsRead{"", f[0], v, from, i + 1})
	}
	return out
}

// opsPGValue writes 16384 of 8kB as 128 MB.
func opsPGValue(v, unit string) string {
	n, ok := k8sNumber(v)
	if !ok || n < 0 {
		return v
	}
	var per float64
	switch unit {
	case "B":
		per = 1
	case "kB":
		per = 1 << 10
	case "8kB":
		per = 8 << 10
	case "16kB":
		per = 16 << 10
	case "MB":
		per = 1 << 20
	case "16MB":
		per = 16 << 20
	default:
		return v + " " + unit
	}
	b := n * per
	for _, u := range []struct {
		size float64
		name string
	}{{1 << 30, "GB"}, {1 << 20, "MB"}, {1 << 10, "kB"}} {
		if b >= u.size && b/u.size == float64(int64(b/u.size)) {
			return fmt.Sprintf("%d %s", int64(b/u.size), u.name)
		}
	}
	return v + " × " + unit
}

func opsReadMongo(lines []string) (host string, out []opsRead) {
	for i, l := range lines {
		if m := opsLintSumHost.FindStringSubmatch(l); m != nil {
			host = m[1]
		}
		if !opsMongoOp.MatchString(l) {
			continue
		}
		words := strings.Fields(l)
		for j := 1; j < len(words); j++ {
			name, v, ok := strings.Cut(words[j], "=")
			if !strings.HasPrefix(name, "--") {
				continue
			}
			if !ok {
				if v = "on"; j+1 < len(words) && !strings.HasPrefix(words[j+1], "--") {
					v = words[j+1]
				}
			}
			out = append(out, opsRead{"", strings.TrimPrefix(name, "--"), v, "command line", i + 1})
		}
	}
	return host, out
}

func opsSettingsOf(c *opsCase, l *opsLinter) *opsSettings {
	s := &opsSettings{Pods: []opsSettingsPod{}, Rows: []opsSetting{}}
	at := map[string]int{}
	for _, p := range l.data() {
		for _, pod := range p.Pods {
			file := pod.Metadata.Namespace + "/" + pod.Metadata.Name + "/summary.txt"
			lines := c.Lines(file)
			if len(lines) == 0 {
				continue
			}
			var read []opsRead
			name, ref := pod.Metadata.Name, pod.Ref()
			switch l.db {
			case "pxc", "ps":
				read, s.How = opsReadMySQL(lines), "From pt-mysql-summary, which asked the running server."
			case "psmdb":
				var host string
				host, read = opsReadMongo(lines)
				s.How = "From pt-mongodb-summary: the options mongod was started with."
				if host != "" && host != name { // it is reached through a Service, and can land on another member
					name, ref = host, (&opsRef{Kind: "Pod", NS: pod.Metadata.Namespace, Name: host})
				}
			default:
				read, s.How = opsReadPG(lines), "From pg_gather, which asked the running server: every setting that is not PostgreSQL's own default."
			}
			if len(read) == 0 || slices.ContainsFunc(s.Pods, func(p opsSettingsPod) bool { return p.Name == name }) {
				continue
			}
			s.Pods = append(s.Pods, opsSettingsPod{name, ref, file})
			for _, r := range read {
				key := r.group + "\x00" + r.name
				i, ok := at[key]
				if !ok {
					i = len(s.Rows)
					at[key] = i
					s.Rows = append(s.Rows, opsSetting{Name: r.name, Group: r.group})
				}
				for len(s.Rows[i].Values) < len(s.Pods) {
					s.Rows[i].Values = append(s.Rows[i].Values, opsSettingValue{})
				}
				s.Rows[i].Values[len(s.Pods)-1] = opsSettingValue{r.value, r.line, r.from}
			}
		}
	}
	if len(s.Pods) == 0 {
		return nil
	}
	for i := range s.Rows {
		r := &s.Rows[i]
		for len(r.Values) < len(s.Pods) {
			r.Values = append(r.Values, opsSettingValue{})
		}
		for _, v := range r.Values[1:] {
			r.Differ = r.Differ || v.V != r.Values[0].V
		}
		if r.Differ && !opsOwnPerMember[r.Name] {
			s.Differ++
		} else {
			r.Differ = false
		}
	}
	return s
}

// opsOwnPerMember are settings that differ from member to member as they should.
var opsOwnPerMember = map[string]bool{"server_id": true, "Auto-Inc Incr/Offset": true, "cluster_name": true, "primary_conninfo": true, "primary_slot_name": true, "synchronous_standby_names": true,
	"in_hot_standby": true, "transaction_read_only": true, "data_directory_mode": true}

// ---------------------------------------------------------------- GET /api/opsummary/config

func opsConfigOf(c *opsCase) *opsConfigView {
	return opsMemo(c, "lint.config", func() *opsConfigView {
		v := &opsConfigView{Clusters: []opsConfigOne{}}
		for _, cl := range c.Clusters() {
			l := opsLinterOf(c, cl)
			if l == nil {
				continue
			}
			one := opsConfigOne{Cluster: cl.ID, Label: cl.Label, Obj: l.o.Ref(), Rows: []opsConfigRow{}, Groups: []opsConfigGroup{}}
			opsConfigRows(c, l, &one)
			one.Maps = opsConfigMaps(c, l)
			one.Settings = opsSettingsOf(c, l)
			v.Clusters = append(v.Clusters, one)
		}
		return v
	})
}

func (a *App) handleOpsConfig(w http.ResponseWriter, r *http.Request) {
	c, ok := a.opsFor(w, r)
	if !ok {
		return
	}
	pick := c.opsPick(r)
	writeJSON(w, http.StatusOK, opsConfigView{Clusters: opsPicked(opsConfigOf(c).Clusters, pick, func(o opsConfigOne) string { return o.Cluster })})
}
