package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"

	"sigs.k8s.io/yaml"
)

// opsrbac.go: what an operator may do, against what its release needs.
//
// What it needs is data, opsrbac.yaml: the rules of the Role that a release brings, one entry a
// release. A release that is not in it gets no judgement. What the logs say was refused is told
// whatever the release.

//go:embed opsrbac.yaml
var opsRBACData []byte

type opsRBACTable struct {
	Releases []opsRBACRelease `json:"releases"`
	Optional []opsRBACWhen    `json:"optional"`
	Breaks   []opsRBACBreak   `json:"breaks"`
}

type opsRBACRelease struct {
	Operator string        `json:"operator"` // pxc | ps | psmdb | pg | pgo | cnpg | everest
	Release  string        `json:"release"`
	Source   string        `json:"source"`
	Rules    []opsRBACRule `json:"rules"`
}

type opsRBACRule struct {
	APIGroups       []string `json:"apiGroups"`
	Resources       []string `json:"resources"`
	Verbs           []string `json:"verbs"`
	ResourceNames   []string `json:"resourceNames,omitempty"`
	NonResourceURLs []string `json:"nonResourceURLs,omitempty"`
}

// opsRBACWhen is an API group that is needed only by some.
type opsRBACWhen struct {
	Group string `json:"group"`
	When  string `json:"when"`
}

type opsRBACBreak struct {
	Operator string `json:"operator,omitempty"`
	Group    string `json:"group,omitempty"`
	Resource string `json:"resource"` // path.Match against "secrets", "pods/exec"
	Text     string `json:"text"`
}

// opsRBACView is one operator and what it may do.
type opsRBACView struct {
	Obj      *opsRef          `json:"obj,omitempty"` // its Deployment
	Operator string           `json:"operator"`
	Name     string           `json:"name"`
	Release  string           `json:"release,omitempty"`
	Known    bool             `json:"known"` // the release is in the table and its bindings are in the capture
	Tone     string           `json:"tone"`
	Say      string           `json:"say"`
	Source   string           `json:"source,omitempty"` // where the release's needs were read
	Account  string           `json:"account"`          // "<ns>/<service account>"
	Watches  []string         `json:"watches"`
	All      bool             `json:"all,omitempty"` // it watches every namespace
	Roles    []opsRBACRole    `json:"roles"`
	Missing  []opsRBACMissing `json:"missing"`
	Wild     []opsRBACWild    `json:"wild"`
	Denied   []opsRBACDenied  `json:"denied"`
}

type opsRBACRole struct {
	Obj     opsRef   `json:"obj"`
	Binding opsRef   `json:"binding"`
	Where   string   `json:"where"` // the namespace it holds in, "" for all of them
	Rules   int      `json:"rules"`
	Gone    bool     `json:"gone,omitempty"` // the binding names a role that is not there
	Cite    *opsCite `json:"cite,omitempty"`
}

type opsRBACMissing struct {
	NS       string    `json:"ns"` // "" for every namespace
	Group    string    `json:"group"`
	Resource string    `json:"resource"`
	Verbs    []string  `json:"verbs"`
	Breaks   string    `json:"breaks"`
	Optional string    `json:"optional,omitempty"` // when it is needed, for what only some need
	Cites    []opsCite `json:"cites"`
}

type opsRBACWild struct {
	Role opsRef   `json:"role"`
	Rule string   `json:"rule"`
	Text string   `json:"text"`
	Cite *opsCite `json:"cite,omitempty"`
}

// opsRBACDenied is a refusal that a log or a status holds.
type opsRBACDenied struct {
	Account  string  `json:"account"`
	Verb     string  `json:"verb"`
	Group    string  `json:"group"`
	Resource string  `json:"resource"`
	NS       string  `json:"ns,omitempty"`
	Count    int     `json:"count"`
	Breaks   string  `json:"breaks,omitempty"`
	Now      string  `json:"now"` // no | yes | unknown: may it, by the roles in the capture
	Cite     opsCite `json:"cite"`
}

func opsRBACTableOf() *opsRBACTable {
	t := &opsRBACTable{}
	if err := yaml.UnmarshalStrict(opsRBACData, t); err != nil {
		panic("opsrbac.yaml: " + err.Error()) // embedded, and read by a test
	}
	return t
}

func (t *opsRBACTable) release(op, rel string) *opsRBACRelease {
	for i := range t.Releases {
		if t.Releases[i].Operator == op && t.Releases[i].Release == rel {
			return &t.Releases[i]
		}
	}
	return nil
}

func (t *opsRBACTable) breaks(op, group, res string) string {
	for _, b := range t.Breaks {
		if ok, _ := path.Match(b.Resource, res); ok && (b.Operator == "" || b.Operator == op) && (b.Group == "" || b.Group == group) {
			return b.Text
		}
	}
	return ""
}

func (t *opsRBACTable) when(group string) string {
	for _, w := range t.Optional {
		if w.Group == group {
			return w.When
		}
	}
	return ""
}

// ---------------------------------------------------------------- what it may do

// opsGrant is a rule that holds for the operator, in a namespace or ("") in all.
type opsGrant struct {
	where string
	rule  opsRBACRule
	role  *opsObj
	n     int // its place in the role
}

func (g opsRBACRule) allows(verb, group, res string) bool {
	if len(g.ResourceNames) > 0 { // for these objects only: not for the kind
		return false
	}
	has := func(l []string, w string) bool { return slices.Contains(l, "*") || slices.Contains(l, w) }
	_, sub, isSub := strings.Cut(res, "/")
	return has(g.Verbs, verb) && has(g.APIGroups, group) && (has(g.Resources, res) || isSub && slices.Contains(g.Resources, "*/"+sub))
}

func opsAllowed(grants []opsGrant, ns, verb, group, res string) bool {
	return slices.ContainsFunc(grants, func(g opsGrant) bool { return (g.where == "" || g.where == ns) && g.rule.allows(verb, group, res) })
}

func opsRulesOf(o *opsObj) (out []opsRBACRule) {
	b, _ := json.Marshal(o.Get("rules"))
	json.Unmarshal(b, &out)
	return out
}

type opsBinding struct {
	RoleRef struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	} `json:"roleRef"`
	Subjects []struct {
		Kind      string `json:"kind"`
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
	} `json:"subjects"`
}

// opsGrantsOf follows a service account through its bindings to the rules that hold for it.
func opsGrantsOf(c *opsCase, ns, sa string) (grants []opsGrant, roles []opsRBACRole, known bool) {
	bindings := c.Kind("RoleBinding", "ClusterRoleBinding")
	roles = []opsRBACRole{}
	for _, b := range bindings {
		var d opsBinding
		if json.Unmarshal(b.Raw, &d) != nil {
			continue
		}
		where := b.Metadata.Namespace
		is := false
		for _, s := range d.Subjects {
			switch s.Kind {
			case "ServiceAccount": // without a namespace: the binding's own
				is = is || s.Name == sa && orDefault(s.Namespace, where) == ns
			case "Group":
				is = is || s.Name == "system:serviceaccounts" || s.Name == "system:serviceaccounts:"+ns || s.Name == "system:authenticated" && !strings.HasPrefix(d.RoleRef.Name, "system:")
			case "User":
				is = is || s.Name == "system:serviceaccount:"+ns+":"+sa
			}
		}
		if !is {
			continue
		}
		rns := where
		if d.RoleRef.Kind == "ClusterRole" {
			rns = ""
		}
		o := c.byRef[k8sRefKey(d.RoleRef.Kind, rns, d.RoleRef.Name)]
		r := opsRBACRole{Obj: opsRef{Kind: d.RoleRef.Kind, NS: rns, Name: d.RoleRef.Name}, Binding: *b.Ref(), Where: where}
		if o == nil {
			r.Gone = true
			ct := c.Cite(b, "roleRef.name", b.Kind+" "+b.Metadata.Name+" gives it "+d.RoleRef.Kind+" "+d.RoleRef.Name)
			r.Cite = &ct
			roles = append(roles, r)
			continue
		}
		rules := opsRulesOf(o)
		ct := c.Cite(o, "metadata.name", "Its role")
		r.Rules, r.Cite, r.Obj = len(rules), &ct, *o.Ref()
		roles = append(roles, r)
		for i, x := range rules {
			grants = append(grants, opsGrant{where: where, rule: x, role: o, n: i})
		}
	}
	return grants, roles, len(bindings) > 0
}

// opsWatched is the namespaces an operator watches; all of them when nothing limits it.
func opsWatched(dep *opsObj) (ns []string, all bool) {
	own := dep.Metadata.Namespace
	for _, ct := range opsList(dep.Get("spec.template.spec.containers")) {
		for _, e := range opsList(ct["env"]) {
			if n := opsText1(e["name"]); n != "WATCH_NAMESPACE" && n != "WATCH_NAMESPACES" {
				continue
			}
			v := opsText1(e["value"])
			if f := opsText1(opsAt(e, "valueFrom.fieldRef.fieldPath")); f == "metadata.namespace" {
				v = own
			} else if k, ok := strings.CutPrefix(f, "metadata.annotations['"); ok { // installed by OLM
				if m, ok := dep.Get("spec.template.metadata.annotations").(map[string]any); ok {
					v = opsText1(m[strings.TrimSuffix(k, "']")])
				}
			}
			for _, n := range strings.Split(v, ",") {
				if n = strings.TrimSpace(n); n != "" && !slices.Contains(ns, n) {
					ns = append(ns, n)
				}
			}
			return ns, len(ns) == 0
		}
	}
	return nil, true
}

var opsReleaseTag = regexp.MustCompile(`^(?:ubi\d+-)?v?(\d+\.\d+\.\d+)(?:-\d+)?$`)

// opsRBACImages: which operator an image is.
var opsRBACImages = []struct{ part, op, name string }{
	{"percona-xtradb-cluster-operator", "pxc", "Percona Operator for MySQL (PXC)"},
	{"percona-server-mysql-operator", "ps", "Percona Operator for MySQL (Percona Server)"},
	{"percona-server-mongodb-operator", "psmdb", "Percona Operator for MongoDB"},
	{"percona-postgresql-operator", "pg", "Percona Operator for PostgreSQL"},
	{"cloudnative-pg", "cnpg", "CloudNativePG"},
	{"postgres-operator", "pgo", "Crunchy Postgres for Kubernetes"},
	{"everest-operator", "everest", "OpenEverest"},
}

// opsOperators are the operator Deployments of the capture, with the operator and the release each runs.
type opsOperatorDep struct {
	o               *opsObj
	op, name, tag   string
	account, saName string
}

func opsOperatorDeps(c *opsCase) (out []opsOperatorDep) {
	for _, o := range c.Kind("Deployment") {
	images:
		for _, ct := range opsList(o.Get("spec.template.spec.containers")) {
			img, _, _ := strings.Cut(opsText1(ct["image"]), "@") // "name:1.20.0@sha256:…": the tag still names the release
			repo, tag := splitImage(img)
			for _, im := range opsRBACImages {
				if !strings.HasSuffix(repo, im.part) {
					continue
				}
				sa := orDefault(firstNonEmpty(o.Str("spec.template.spec.serviceAccountName"), o.Str("spec.template.spec.serviceAccount")), "default")
				out = append(out, opsOperatorDep{o: o, op: im.op, name: im.name, tag: tag, saName: sa, account: o.Metadata.Namespace + "/" + sa})
				break images
			}
		}
	}
	return out
}

// opsNeeds checks the rules of a release against what holds in a namespace.
func opsNeeds(t *opsRBACTable, rel *opsRBACRelease, grants []opsGrant, ns string, only func(group, res string) bool) (out []opsRBACMissing) {
	at := map[string]int{}
	for _, need := range rel.Rules {
		for _, g := range need.APIGroups {
			for _, res := range need.Resources {
				if !only(g, res) {
					continue
				}
				for _, v := range need.Verbs {
					if opsAllowed(grants, ns, v, g, res) {
						continue
					}
					k := g + "/" + res
					i, ok := at[k]
					if !ok {
						i = len(out)
						at[k] = i
						out = append(out, opsRBACMissing{NS: ns, Group: g, Resource: res, Verbs: []string{}, Breaks: t.breaks(rel.Operator, g, res), Optional: t.when(g), Cites: []opsCite{}})
					}
					if !slices.Contains(out[i].Verbs, v) {
						out[i].Verbs = append(out[i].Verbs, v)
					}
				}
			}
		}
	}
	return out
}

func opsRBACOf(c *opsCase) (views []opsRBACView, rest []opsRBACDenied) {
	t := opsRBACTableOf()
	views = []opsRBACView{}
	denied := opsDeniedIn(c)
	taken := map[string]bool{}
	for _, d := range opsOperatorDeps(c) {
		ns := d.o.Metadata.Namespace
		v := opsRBACView{Obj: d.o.Ref(), Operator: d.op, Name: d.name, Release: d.tag, Account: d.account, Tone: "none", Missing: []opsRBACMissing{}, Wild: []opsRBACWild{}, Denied: []opsRBACDenied{}}
		if m := opsReleaseTag.FindStringSubmatch(d.tag); m != nil {
			v.Release = m[1]
		}
		v.Watches, v.All = opsWatched(d.o)
		v.Watches = opsSome(v.Watches)
		grants, roles, known := opsGrantsOf(c, ns, d.saName)
		v.Roles = roles
		v.Wild = append(v.Wild, opsWildRules(c, grants)...)
		for _, x := range denied {
			if x.Account == d.account {
				x.Breaks = t.breaks(d.op, x.Group, x.Resource)
				x.Now = "unknown"
				if known {
					x.Now = map[bool]string{true: "yes", false: "no"}[opsAllowed(grants, x.NS, x.Verb, x.Group, x.Resource)]
				}
				v.Denied = append(v.Denied, x)
			}
		}
		taken[d.account] = true
		rel := t.release(d.op, v.Release)
		if known && rel != nil {
			v.Known, v.Source = true, rel.Source
			lease := func(g, r string) bool {
				// OpenEverest's election role, for its own namespace, holds these two as well.
				return g == "coordination.k8s.io" || d.op == "everest" && g == "" && (r == "configmaps" || r == "events")
			}
			spaces := v.Watches
			if v.All {
				spaces = []string{""}
			}
			for _, n := range spaces {
				v.Missing = append(v.Missing, opsNeeds(t, rel, grants, n, func(g, r string) bool { return !lease(g, r) })...)
			}
			v.Missing = append(v.Missing, opsNeeds(t, rel, grants, ns, lease)...) // it takes its lease where it runs
			for i := range v.Missing {
				v.Missing[i].Cites = opsMissingCites(c, grants, v.Missing[i], roles)
			}
			sort.SliceStable(v.Missing, func(i, j int) bool { return v.Missing[i].Optional == "" && v.Missing[j].Optional != "" })
		}
		opsRBACSay(&v, known, rel != nil, d.tag)
		views = append(views, v)
	}
	rest = []opsRBACDenied{}
	for _, x := range denied {
		if !taken[x.Account] {
			x.Now = "unknown"
			if ns, sa, ok := strings.Cut(x.Account, "/"); ok {
				if g, _, known := opsGrantsOf(c, ns, sa); known {
					x.Now = map[bool]string{true: "yes", false: "no"}[opsAllowed(g, x.NS, x.Verb, x.Group, x.Resource)]
				}
			}
			rest = append(rest, x)
		}
	}
	return views, rest
}

func opsRBACSay(v *opsRBACView, known, inTable bool, tag string) {
	need := 0
	for _, m := range v.Missing {
		if m.Optional == "" {
			need++
		}
	}
	refused, was := 0, 0
	for _, d := range v.Denied {
		if d.Now == "yes" {
			was++
		} else {
			refused++
		}
	}
	gone := []string{}
	for _, r := range v.Roles {
		if r.Gone {
			gone = append(gone, r.Obj.Kind+" "+r.Obj.Name)
		}
	}
	switch {
	case !known:
		v.Say = "The capture holds no role bindings, so what the operator may do is not known."
	case len(v.Roles) == 0:
		v.Tone, v.Say = "bad", "No role is bound to its account "+v.Account+", so it may do nothing in this cluster."
	case need > 0:
		v.Tone, v.Say = "bad", fmt.Sprintf("It lacks %d %s that release %s has in its own role.", need, plural(need, "permission", "permissions"), v.Release)
	case v.Known && len(v.Missing) > 0:
		v.Tone, v.Say = "good", "It has what release "+v.Release+" needs. What it lacks is needed only by some."
	case v.Known:
		v.Tone, v.Say = "good", "It has everything that release "+v.Release+" has in its own role."
	case inTable:
		v.Say = "What it may do could not be compared."
	default:
		v.Say = "What release " + orDefault(tag, "(not named)") + " needs is not in DBCanvas's table, so there is no judgement. Its roles are listed."
	}
	if len(gone) > 0 {
		v.Tone = "bad"
		v.Say += " " + joinAnd(gone) + ", which " + plural(len(gone), "is", "are") + " bound to it, " + plural(len(gone), "is", "are") + " not in the capture."
	}
	if refused > 0 {
		v.Tone = "bad"
		v.Say += fmt.Sprintf(" The logs hold %d %s to it.", refused, plural(refused, "refusal", "refusals"))
	} else if was > 0 {
		v.Say += " The logs hold refusals of what it may do now."
	}
}

// opsMissingCites shows the rule that has the resource without the verb, or else the role.
func opsMissingCites(c *opsCase, grants []opsGrant, m opsRBACMissing, roles []opsRBACRole) []opsCite {
	for _, g := range grants {
		if (g.where == "" || g.where == m.NS) && slices.Contains(g.rule.APIGroups, m.Group) && slices.Contains(g.rule.Resources, m.Resource) {
			return []opsCite{c.Cite(g.role, fmt.Sprintf("rules[%d].verbs", g.n), "Its rule for "+m.Resource+" has not "+joinAnd(m.Verbs))}
		}
	}
	for _, r := range roles {
		if r.Cite != nil && (r.Where == "" || r.Where == m.NS) {
			ct := *r.Cite
			ct.Claim = r.Obj.Kind + " " + r.Obj.Name + " has no rule for " + m.Resource
			return []opsCite{ct}
		}
	}
	return []opsCite{}
}

func opsWildRules(c *opsCase, grants []opsGrant) (out []opsRBACWild) {
	seen := map[string]bool{}
	for _, g := range grants {
		if len(g.rule.Resources) == 0 { // addresses of the API server, not objects
			continue
		}
		var any []string
		if slices.Contains(g.rule.Verbs, "*") {
			any = append(any, "every action")
		}
		if slices.Contains(g.rule.Resources, "*") {
			any = append(any, "every kind")
		}
		if slices.Contains(g.rule.APIGroups, "*") {
			any = append(any, "every API group")
		}
		if len(any) == 0 {
			continue
		}
		where := "in namespace " + g.where
		if g.where == "" {
			where = "in the whole cluster"
		}
		k := fmt.Sprint(g.role.Kind, g.role.Metadata.Name, g.n, g.where)
		if seen[k] {
			continue
		}
		seen[k] = true
		w := opsRBACWild{Role: *g.role.Ref(), Rule: strings.Join(g.rule.Verbs, ", ") + " on " + strings.Join(g.rule.Resources, ", ")}
		w.Text = "It allows " + joinAnd(any) + " " + where + ", also what the operator has no use for."
		if len(any) == 3 {
			w.Text = "It allows everything " + where + ", Secrets included, like an administrator."
		}
		ct := c.Cite(g.role, fmt.Sprintf("rules[%d].verbs", g.n), "The rule with a *")
		w.Cite = &ct
		out = append(out, w)
	}
	return out
}

// ---------------------------------------------------------------- what was refused

var opsForbidden = regexp.MustCompile(`User \\*"system:serviceaccount:([^:"\\]+):([^"\\]+)\\*" cannot (\w+) resource \\*"([^"\\]+)\\*" in API group \\*"([^"\\]*)\\*"(?: in the namespace \\*"([^"\\]+)\\*")?`)

// opsDeniedIn finds the API server's refusals in the logs, the events and the statuses.
func opsDeniedIn(c *opsCase) []opsRBACDenied {
	at, out := map[string]int{}, []opsRBACDenied{}
	files := make([]string, 0, len(c.Files))
	for name := range c.Files {
		files = append(files, name)
	}
	sort.Strings(files)
	for _, name := range files {
		data := string(c.Files[name])
		if !strings.Contains(data, "system:serviceaccount:") || !strings.Contains(data, " cannot ") {
			continue
		}
		for from, line := 0, 1; ; {
			i := strings.Index(data[from:], " cannot ")
			if i < 0 {
				break
			}
			i += from
			b := strings.LastIndexByte(data[:i], '\n') + 1
			e := strings.IndexByte(data[i:], '\n')
			if e < 0 {
				e = len(data)
			} else {
				e += i
			}
			line += strings.Count(data[min(from, b):b], "\n")
			for _, m := range opsForbidden.FindAllStringSubmatch(data[b:e], -1) {
				d := opsRBACDenied{Account: m[1] + "/" + m[2], Verb: m[3], Resource: m[4], Group: m[5], NS: m[6]}
				k := fmt.Sprint(d.Account, "|", d.Verb, "|", d.Group, "|", d.Resource, "|", d.NS)
				j, ok := at[k]
				if !ok {
					j = len(out)
					at[k] = j
					d.Cite = c.CiteLine(name, line, "cannot "+d.Verb+" resource", "The API server refused it")
					out = append(out, d)
				}
				out[j].Count++
			}
			if e >= len(data) {
				break
			}
			from, line = e+1, line+1
		}
	}
	return out
}
