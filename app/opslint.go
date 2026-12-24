package main

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// opslint.go: the configuration of each cluster, judged (spec 7.4). A rule reads the custom resource, and
// where the operator could have put something else there, the pods it made. A result is a note: the problem
// view raises it when it is a cause. A rule that cannot be judged on this capture says why, once.
//
// The rules themselves are in opslintrules.go and opslintrules2.go, the support matrix in opslintmatrix.go.

// opsLintRule is one rule.
type opsLintRule struct {
	ID    string
	Topic string // for its documentation
	Says  string // what it looks for, as a sentence
	Run   func(l *opsLinter)
}

// opsLintPart is one group of pods the custom resource describes: the database members, a proxy.
type opsLintPart struct {
	Name      string // "pxc", "replica set rs0", "haproxy"
	Path      string // "spec.pxc", "spec.replsets[name=rs0]"
	Container string // its main container
	SizePath  string
	Size      int  // as asked for; -1 when the resource does not say
	Data      bool // holds the database
	Quorum    bool // its members vote for a primary, or for the cluster to go on
	Arbiters  int
	Hidden    int    // hidden members, which vote
	Limits    string // where its limits are set: "<path>.limits.memory"; for Everest the value itself
	Affinity  string // the field that keeps its pods apart
	Budget    string // where its disruption budget is set, "" when it has no field
	Class     string // the field of its storage class
	Pods      []*opsObj
}

type opsLinter struct {
	c     *opsCase
	cl    opsCluster
	o     *opsObj
	eng   string // of the custom resource: pxc … everest
	db    string // of the database: under Everest the operator that runs it
	op    string // the operator's release, "" when the image does not say
	cr    string // crVersion
	parts []opsLintPart

	rule *opsLintRule
	out  []opsLint
	left map[string]string // rule → why it was not judged
	na   map[string]bool   // rules this operator has no field for
}

// add records a result. claim is what its line says.
func (l *opsLinter) add(x opsLint, claim string) {
	l.addAt(x, l.o, x.Field, claim)
}

// addAt cites another object than the custom resource.
func (l *opsLinter) addAt(x opsLint, o *opsObj, path, claim string) {
	x.ID, x.Severity, x.Cluster = firstNonEmpty(x.ID, l.rule.ID), "note", l.cl.ID
	x.Doc = firstNonEmpty(x.Doc, opsLintDoc(l.rule.Topic, l.eng), opsLintDoc(l.rule.Topic, l.db))
	x.Obj = o.Ref()
	ct := l.c.Cite(o, path, claim)
	x.Cite = &ct
	l.out = append(l.out, x)
}

func (l *opsLinter) skip(why string) { l.left[l.rule.ID] = why }
func (l *opsLinter) none()           { l.na[l.rule.ID] = true }

func (l *opsLinter) str(p string) string { return l.o.Str(p) }
func (l *opsLinter) on(p string) bool    { return l.o.Str(p) == "true" }
func (l *opsLinter) num(p string) int {
	if f, ok := l.o.Num(p); ok {
		return int(f)
	}
	return -1
}

// ---------------------------------------------------------------- the parts of a cluster

func opsLinterOf(c *opsCase, cl opsCluster) *opsLinter {
	o := c.ByRef(cl.Obj)
	if o == nil {
		return nil
	}
	l := &opsLinter{c: c, cl: cl, o: o, eng: cl.Engine, db: cl.Engine, op: opsVersionOf(cl.Version), cr: o.Str("spec.crVersion"), left: map[string]string{}, na: map[string]bool{}}
	if cl.Version == l.cr && len(c.From(o, edgeManages)) == 0 {
		l.op = "" // opsCluster falls back to crVersion: that is not what the operator is
	}
	part := func(p opsLintPart) {
		if p.SizePath != "" && p.Size == 0 {
			p.Size = l.num(p.SizePath)
		}
		p.Pods = l.podsOf(p)
		if p.Size < 0 && len(p.Pods) > 0 {
			p.Size = len(p.Pods)
		}
		l.parts = append(l.parts, p)
	}
	percona := func(name, path, container string, data, quorum bool) opsLintPart {
		return opsLintPart{Name: name, Path: path, Container: container, SizePath: path + ".size", Data: data, Quorum: quorum, Limits: path + ".resources",
			Affinity: path + ".affinity.antiAffinityTopologyKey", Budget: path + ".podDisruptionBudget", Class: path + ".volumeSpec.persistentVolumeClaim.storageClassName"}
	}
	switch l.eng {
	case "pxc":
		part(percona("pxc", "spec.pxc", "pxc", true, true))
		for _, p := range []string{"haproxy", "proxysql"} {
			if l.on("spec." + p + ".enabled") {
				part(percona(p, "spec."+p, p, false, false))
			}
		}
	case "ps":
		part(percona("mysql", "spec.mysql", "mysql", true, l.str("spec.mysql.clusterType") != "async"))
		for _, p := range [][2]string{{"haproxy", "spec.proxy.haproxy"}, {"router", "spec.proxy.router"}, {"orchestrator", "spec.orchestrator"}} {
			if l.on(p[1] + ".enabled") {
				part(percona(p[0], p[1], p[0], false, p[0] == "orchestrator"))
			}
		}
	case "psmdb":
		set := func(name, path string) {
			p := percona(name, path, "mongod", true, true)
			if l.on(path + ".arbiter.enabled") {
				p.Arbiters = max(1, l.num(path+".arbiter.size"))
			}
			if l.on(path + ".hidden.enabled") {
				p.Hidden = max(0, l.num(path+".hidden.size"))
			}
			part(p)
		}
		for i, rs := range opsList(l.o.Get("spec.replsets")) {
			if n := opsText1(rs["name"]); n != "" {
				set("replica set "+n, "spec.replsets[name="+n+"]")
			} else {
				set(fmt.Sprintf("replica set %d", i+1), fmt.Sprintf("spec.replsets[%d]", i))
			}
		}
		if l.on("spec.sharding.enabled") {
			set("config servers", "spec.sharding.configsvrReplSet")
			part(percona("mongos", "spec.sharding.mongos", "mongos", false, false))
		}
	case "pg", "pgo":
		sets := opsList(l.o.Get("spec.instances"))
		for i, s := range sets {
			path, name := fmt.Sprintf("spec.instances[%d]", i), "instance set"
			if n := opsText1(s["name"]); n != "" {
				path, name = "spec.instances[name="+n+"]", "instance set "+n
			}
			p := opsLintPart{Name: name, Path: path, Container: "database", SizePath: path + ".replicas", Data: true, Limits: path + ".resources", Affinity: path + ".affinity.podAntiAffinity",
				Budget: path + ".minAvailable", Class: path + ".dataVolumeClaimSpec.storageClassName"}
			if l.o.Get(p.SizePath) == nil {
				p.Size = 1 // the custom resource definition's own default
			}
			part(p)
		}
		if l.o.Get("spec.proxy.pgBouncer") != nil {
			p := opsLintPart{Name: "pgbouncer", Path: "spec.proxy.pgBouncer", Container: "pgbouncer", SizePath: "spec.proxy.pgBouncer.replicas", Limits: "spec.proxy.pgBouncer.resources",
				Affinity: "spec.proxy.pgBouncer.affinity.podAntiAffinity", Budget: "spec.proxy.pgBouncer.minAvailable"}
			if l.o.Get(p.SizePath) == nil {
				p.Size = 1
			}
			part(p)
		}
	case "cnpg":
		p := opsLintPart{Name: "instances", Path: "spec", Container: "postgres", SizePath: "spec.instances", Data: true, Limits: "spec.resources", Affinity: "spec.affinity.enablePodAntiAffinity",
			Budget: "spec.enablePDB", Class: "spec.storage.storageClass"}
		if l.o.Get(p.SizePath) == nil {
			p.Size = 1
		}
		part(p)
	case "everest":
		typ := l.str("spec.engine.type")
		l.db = map[string]string{"pxc": "pxc", "psmdb": "psmdb", "postgresql": "pg"}[typ]
		cont := map[string]string{"pxc": "pxc", "psmdb": "mongod", "postgresql": "database"}[typ]
		part(opsLintPart{Name: "database", Path: "spec.engine", Container: cont, SizePath: "spec.engine.replicas", Data: true, Quorum: typ != "postgresql", Limits: "spec.engine.resources",
			Affinity: "spec.podSchedulingPolicyName", Class: "spec.engine.storage.class"})
		if l.on("spec.sharding.enabled") {
			part(opsLintPart{Name: "config servers", Path: "spec.sharding.configServer", Container: "mongod", SizePath: "spec.sharding.configServer.replicas", Data: true, Quorum: true, Affinity: "spec.podSchedulingPolicyName"})
		}
		if px := l.str("spec.proxy.type"); px != "" && (px != "mongos" || l.on("spec.sharding.enabled")) {
			part(opsLintPart{Name: px, Path: "spec.proxy", Container: px, SizePath: "spec.proxy.replicas", Limits: "spec.proxy.resources", Affinity: "spec.podSchedulingPolicyName"})
		}
		l.cr = l.str("spec.engine.crVersion")
	}
	return l
}

// podsOf are the running pods of a part: those of the cluster with its container, of its replica set or
// instance set.
func (l *opsLinter) podsOf(p opsLintPart) (out []*opsObj) {
	want, label := "", ""
	switch {
	case strings.Contains(p.Path, "configsvrReplSet") || strings.HasSuffix(p.Path, "configServer"):
		label, want = "app.kubernetes.io/component", "cfg"
	case strings.HasPrefix(p.Path, "spec.replsets[name="):
		label, want = "app.kubernetes.io/replset", strings.TrimSuffix(strings.TrimPrefix(p.Path, "spec.replsets[name="), "]")
	case strings.HasPrefix(p.Path, "spec.instances[name="):
		label, want = "postgres-operator.crunchydata.com/instance-set", strings.TrimSuffix(strings.TrimPrefix(p.Path, "spec.instances[name="), "]")
	}
	for _, o := range l.c.Kind("Pod") {
		if l.c.pickOf[k8sUID(o.k3dRawItem)] != l.cl.ID || p.Container == "" || o.Get("spec.containers[name="+p.Container+"]") == nil {
			continue
		}
		if ph := o.Str("status.phase"); ph == "Succeeded" || ph == "Failed" {
			continue
		}
		if label != "" && o.Metadata.Labels[label] != want {
			continue
		}
		if up := o.Metadata.OwnerReferences; len(up) > 0 && up[0].Kind == "Job" {
			continue
		}
		if p.Path == "spec.engine" && o.Metadata.Labels["app.kubernetes.io/component"] == "cfg" {
			continue
		}
		out = append(out, o)
	}
	return out
}

func (l *opsLinter) data() (out []opsLintPart) {
	for _, p := range l.parts {
		if p.Data {
			out = append(out, p)
		}
	}
	return out
}

// paused says that the cluster was stopped on purpose: what a stopped cluster lacks is no finding.
func (l *opsLinter) paused() string {
	switch l.eng {
	case "pxc", "ps", "psmdb", "pg":
		if l.on("spec.pause") {
			return "spec.pause"
		}
	case "pgo":
		if l.on("spec.shutdown") {
			return "spec.shutdown"
		}
	case "cnpg":
		if l.o.Metadata.Annotations["cnpg.io/hibernation"] == "on" {
			return "metadata.annotations.cnpg.io/hibernation"
		}
	case "everest":
		if l.on("spec.paused") {
			return "spec.paused"
		}
	}
	return ""
}

// ---------------------------------------------------------------- running them

type opsLintSet struct {
	Lints []opsLint
	Rules []opsLintState
}

// opsLintState is what became of a rule on a cluster.
type opsLintState struct {
	ID      string `json:"id"`
	Says    string `json:"says"`
	Cluster string `json:"cluster"`
	State   string `json:"state"` // raised | fine | unjudged | none (the operator has no such field)
	N       int    `json:"n,omitempty"`
	Why     string `json:"why,omitempty"` // it was not judged because …
}

func opsLintAll(c *opsCase) *opsLintSet {
	return opsMemo(c, "lint.all", func() *opsLintSet {
		s := &opsLintSet{Lints: []opsLint{}, Rules: []opsLintState{}}
		for _, cl := range c.Clusters() {
			l := opsLinterOf(c, cl)
			if l == nil {
				continue // a namespace without a custom resource has no configuration to judge
			}
			for i := range opsLintRules {
				l.rule = &opsLintRules[i]
				n := len(l.out)
				l.rule.Run(l)
				st := opsLintState{ID: l.rule.ID, Says: l.rule.Says, Cluster: cl.ID, State: "fine", N: len(l.out) - n, Why: l.left[l.rule.ID]}
				switch {
				case st.N > 0:
					st.State = "raised"
				case st.Why != "":
					st.State = "unjudged"
				case l.na[l.rule.ID]:
					st.State = "none"
				}
				s.Rules = append(s.Rules, st)
			}
			s.Lints = append(s.Lints, l.out...)
		}
		return s
	})
}

func opsLintsOf(c *opsCase) []opsLint { return opsLintAll(c).Lints }

// opsLintsWithProblems fills in the problem that uses a result: one whose evidence reads the same field of
// the same object. A result that is a cause takes the problem's severity.
func opsLintsWithProblems(c *opsCase, lints []opsLint) []opsLint {
	out := slices.Clone(lints)
	for i := range out {
		x := &out[i]
		if x.Field == "" || x.Obj == nil {
			continue
		}
		for _, p := range c.Problems() {
			for _, st := range p.Steps {
				for _, ev := range st.Evidence {
					if ev.Obj == nil || ev.Obj.Kind != x.Obj.Kind || ev.Obj.Name != x.Obj.Name || ev.Obj.NS != x.Obj.NS || ev.Path == "" {
						continue
					}
					if ev.Path != x.Field && !strings.HasPrefix(x.Field, ev.Path+".") && !strings.HasPrefix(ev.Path, x.Field+".") {
						continue
					}
					if x.Prob == "" {
						x.Prob = p.ID
					}
					if st.Role == opsCause {
						x.Prob, x.Severity = p.ID, p.Severity
					}
				}
			}
		}
	}
	rank := map[string]int{"critical": 0, "warning": 1}
	slices.SortStableFunc(out, func(a, b opsLint) int {
		ra, ok := rank[a.Severity]
		if !ok {
			ra = 2
		}
		rb, ok := rank[b.Severity]
		if !ok {
			rb = 2
		}
		return ra - rb
	})
	return out
}

// ---------------------------------------------------------------- GET /api/opsummary/lint

type opsLintView struct {
	Lints  []opsLint      `json:"lints"`
	Rules  []opsLintState `json:"rules"`
	Matrix []opsLintKnown `json:"matrix"`
	Read   string         `json:"read"` // when the matrix was read
}

// opsLintKnown is what the matrix has for a cluster's operator.
type opsLintKnown struct {
	Cluster  string      `json:"cluster"`
	Label    string      `json:"label"`
	Operator string      `json:"operator"` // its release as the capture says it, "" unknown
	Release  *opsRelease `json:"release,omitempty"`
	Page     string      `json:"page,omitempty"`
	Kube     string      `json:"kubernetes,omitempty"` // as the nodes say it
	Image    string      `json:"image,omitempty"`      // the database's
	Say      string      `json:"say"`
}

func opsLintViewOf(c *opsCase, pick string) opsLintView {
	s := opsLintAll(c)
	v := opsLintView{Read: opsMatrix().Read, Rules: opsPicked(s.Rules, pick, func(r opsLintState) string { return r.Cluster }), Matrix: []opsLintKnown{},
		Lints: opsPicked(opsLintsWithProblems(c, s.Lints), pick, func(x opsLint) string { return x.Cluster })}
	kube := opsKubeOf(c)
	for _, cl := range c.Clusters() {
		l := opsLinterOf(c, cl)
		if l == nil || !opsIn(cl.ID, pick) {
			continue
		}
		k := opsLintKnown{Cluster: cl.ID, Label: cl.Label, Operator: l.op, Kube: kube.Full, Release: opsReleaseOf(l.eng, l.op)}
		_, k.Image = l.image()
		switch {
		case l.op == "":
			k.Say = "The capture does not say which release of the operator runs, so nothing is judged against its support matrix."
		case k.Release == nil:
			k.Say = "Release " + l.op + " is not in DBCanvas's support matrix, so nothing is judged against it."
		default:
			k.Page = k.Release.page()
			k.Say = "Read from the release's own files on " + v.Read + "."
		}
		v.Matrix = append(v.Matrix, k)
	}
	return v
}

func (a *App) handleOpsLint(w http.ResponseWriter, r *http.Request) {
	c, ok := a.opsFor(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, opsLintViewOf(c, c.opsPick(r)))
}

func init() {
	opsRoutes = append(opsRoutes,
		apiRoute{Method: "GET", Path: "/api/opsummary/lint", Group: gOpSum, Handler: m((*App).handleOpsLint),
			Summary: "The configuration of a capture's clusters, judged: every setting that is risky or contradicts another, with its line, what is better, and the rules that could not be judged. ?src=, ?cluster=."},
		apiRoute{Method: "GET", Path: "/api/opsummary/config", Group: gOpSum, Handler: m((*App).handleOpsConfig),
			Summary: "The configuration of a capture's clusters: what the custom resource sets beside the release's own cr.yaml, the ConfigMaps with their text, and the settings the database reported. ?src=, ?cluster=."})
}
