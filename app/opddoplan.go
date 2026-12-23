package main

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// opddoplan.go: what the ten actions are for each operator. Everything here is worked out from
// opdDoFacts alone.

const opdDoForceNote = "dbcanvas-debug"

// ---------------------------------------------------------------- building lines

func (f *opdDoFacts) crPath() string { return f.nsPath(f.Base, f.Def.Plural) + "/" + f.Name }

func (f *opdDoFacts) nsPath(base, plural string) string {
	return base + "/namespaces/" + f.NS + "/" + plural
}

func (f *opdDoFacts) annotate(notes map[string]string) opdDoOp {
	return opdDoOp{Verb: "annotate", Res: f.Def.Res, Path: f.crPath(), NS: f.NS, Name: f.Name, Body: notes}
}

type opdSet struct {
	Path  []any // names and list indexes, from the top of the object
	Value any   // nil takes it out
}

func opdP(path ...any) []any { return path }

// patch changes fields of the custom resource. A merge patch would replace a whole list, so a field
// inside one goes as a JSON patch, which first checks that the item is still the one that was meant.
func (f *opdDoFacts) patch(sets ...opdSet) opdDoOp {
	op := opdDoOp{Verb: "patch", Res: f.Def.Res, Path: f.crPath(), NS: f.NS, Name: f.Name, Type: "merge"}
	inList := false
	for _, s := range sets {
		inList = inList || slices.ContainsFunc(s.Path, func(p any) bool { _, ok := p.(int); return ok })
	}
	if !inList {
		root := map[string]any{}
		for _, s := range sets {
			m := root
			for _, p := range s.Path[:len(s.Path)-1] {
				next, _ := m[p.(string)].(map[string]any)
				if next == nil {
					next = map[string]any{}
					m[p.(string)] = next
				}
				m = next
			}
			m[s.Path[len(s.Path)-1].(string)] = s.Value
		}
		op.Body = root
		return op
	}
	op.Type = "json"
	list := []any{}
	tested := map[string]bool{}
	for _, s := range sets {
		at := ""
		for i, p := range s.Path {
			at += "/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(fmt.Sprint(p))
			_, index := p.(int)
			if name := opdDoStr(f.CR, append(slices.Clone(s.Path[:i+1]), "name")...); index && name != "" && !tested[at] {
				tested[at] = true
				list = append(list, map[string]any{"op": "test", "path": at + "/name", "value": name})
			}
			if i < len(s.Path)-1 && !index && s.Value != nil && opdAt(f.CR, s.Path[:i+1]...) == nil && !tested[at] {
				tested[at] = true
				list = append(list, map[string]any{"op": "add", "path": at, "value": map[string]any{}})
			}
		}
		switch {
		case s.Value != nil:
			list = append(list, map[string]any{"op": "add", "path": at, "value": s.Value})
		case opdAt(f.CR, s.Path...) != nil:
			list = append(list, map[string]any{"op": "remove", "path": at})
		}
	}
	op.Body = list
	return op
}

func (f *opdDoFacts) create(plural, res string, doc map[string]any) opdDoOp {
	return opdDoOp{Verb: "create", Res: res, Path: f.nsPath(f.Base, plural), NS: f.NS, Body: doc}
}

func (f *opdDoFacts) drop(res, name string) opdDoOp {
	return opdDoOp{Verb: "delete", Res: res, Path: "/api/v1/namespaces/" + f.NS + "/" + res + "s/" + name, NS: f.NS, Name: name}
}

// ---------------------------------------------------------------- the list

func (f *opdDoFacts) deleting() bool { return opdDoStr(f.CR, "metadata", "deletionTimestamp") != "" }

func (f *opdDoFacts) actions() []opdDoAction {
	list := []opdDoAction{f.actForce(), f.actSize(), f.actPause(), f.actPod(), f.actPassword(), f.actBackup(), f.actRestore(), f.actConfig(), f.actCerts(), f.actUpgrade()}
	for i := range list {
		if f.deleting() && list[i].ID != "force" {
			list[i].Why = "The cluster is being deleted."
		}
		for _, fd := range list[i].Fields {
			for k, o := range fd.Options {
				if o.Note != "" { // a list shows its labels only
					fd.Options[k].Label += " (" + o.Note + ")"
				}
			}
		}
	}
	return list
}

// plan works one action out. An empty argument takes the default the list shows.
func (f *opdDoFacts) plan(action string, args map[string]string) (*opdDoPlan, error) {
	var act *opdDoAction
	for _, x := range f.actions() {
		if x.ID == action {
			act = &x
		}
	}
	if act == nil {
		return nil, fmt.Errorf("there is no action %q", action)
	}
	if f.deleting() && action != "force" {
		return nil, errors.New(act.Why)
	}
	got := map[string]string{}
	maps.Copy(got, args)
	for _, fd := range act.Fields {
		if got[fd.Name] == "" {
			got[fd.Name] = fd.Default
		}
		if got[fd.Name] == "" && !fd.Optional {
			if act.Why != "" {
				return nil, errors.New(act.Why)
			}
			return nil, fmt.Errorf("%s is missing", strings.ToLower(fd.Label[:1])+fd.Label[1:])
		}
	}
	do := map[string]func(map[string]string) (*opdDoPlan, error){"force": f.planForce, "size": f.planSize, "pause": f.planPause, "pod": f.planPod,
		"password": f.planPassword, "backup": f.planBackup, "restore": f.planRestore, "config": f.planConfig, "certs": f.planCerts, "upgrade": f.planUpgrade}[action]
	p, err := do(got)
	if err != nil {
		return nil, err
	}
	p.Action = action
	for _, o := range p.ops {
		p.Kubectl = append(p.Kubectl, o.line())
	}
	if p.Undo != nil {
		for _, o := range p.back {
			p.Undo.Kubectl = append(p.Undo.Kubectl, o.line())
		}
	}
	for i := range p.Changes {
		p.Changes[i].Was, p.Changes[i].Will = k8sMaskText(p.Changes[i].Was), k8sMaskText(p.Changes[i].Will)
	}
	return p, nil
}

func (f *opdDoFacts) what() string { return f.Def.Kind + " " + f.Name }

// ---------------------------------------------------------------- force

func (f *opdDoFacts) actForce() opdDoAction {
	return opdDoAction{ID: "force", Label: "Force a pass", Says: "Writes an annotation on the cluster's object. Nothing in the database changes; the operator just looks again, now."}
}

func (f *opdDoFacts) planForce(map[string]string) (*opdDoPlan, error) {
	stamp := strconv.FormatInt(f.Now.Unix(), 10)
	return &opdDoPlan{ops: []opdDoOp{f.annotate(map[string]string{opdDoForceNote: stamp})},
		Says:    "Sets the annotation " + opdDoForceNote + " on " + f.what() + " to the time now.",
		Changes: []opdDoChange{{"metadata.annotations." + opdDoForceNote, orDefault(opdDoStr(f.CR, "metadata", "annotations", opdDoForceNote), "not set"), stamp}},
		Then:    []string{"The operator is told that the object changed and starts a pass within a moment. A pass that finds nothing to do writes nothing."},
		did:     "Annotated " + f.what()}, nil
}

// ---------------------------------------------------------------- size

type opdDoPart struct {
	ID, Label string
	Path      []any
	Now       int
	Owner     string // what the operator writes: "StatefulSet x-pxc"
	Min, Max  int
	Odd       bool
	Unsafe    string // the flag that lifts the limits
	DB        bool
}

// parts are the pieces of the cluster that have a size and are in use.
func (f *opdDoFacts) parts() []opdDoPart {
	n := f.Name
	var out []opdDoPart
	add := func(p opdDoPart) {
		p.Now = opdDoInt(f.CR, p.Path...)
		if p.Unsafe != "" && opdOn(f.CR, "spec", "unsafeFlags", p.Unsafe) {
			p.Min, p.Max, p.Odd = 1, 0, false
		}
		out = append(out, p)
	}
	spec := func(p ...any) []any { return append([]any{"spec"}, p...) }
	switch f.Op {
	case "pxc":
		add(opdDoPart{ID: "pxc", Label: "PXC", Path: spec("pxc", "size"), Owner: "StatefulSet " + n + "-pxc", Min: 3, Max: 5, Odd: true, Unsafe: "pxcSize", DB: true})
		for _, x := range [][2]string{{"haproxy", "HAProxy"}, {"proxysql", "ProxySQL"}} {
			if opdOn(f.CR, "spec", x[0], "enabled") {
				add(opdDoPart{ID: x[0], Label: x[1], Path: spec(x[0], "size"), Owner: "StatefulSet " + n + "-" + x[0], Min: 2, Unsafe: "proxySize"})
			}
		}
	case "ps":
		p := opdDoPart{ID: "mysql", Label: "MySQL", Path: spec("mysql", "size"), Owner: "StatefulSet " + n + "-mysql", Min: 3, Max: 8, Odd: true, Unsafe: "mysqlSize", DB: true}
		if opdDoStr(f.CR, "spec", "mysql", "clusterType") == "async" {
			p.Min, p.Max, p.Odd = 2, 0, false
		}
		add(p)
		if opdOn(f.CR, "spec", "proxy", "haproxy", "enabled") {
			add(opdDoPart{ID: "haproxy", Label: "HAProxy", Path: spec("proxy", "haproxy", "size"), Owner: "StatefulSet " + n + "-haproxy", Min: 2, Unsafe: "proxySize"})
		}
		if opdOn(f.CR, "spec", "proxy", "router", "enabled") {
			add(opdDoPart{ID: "router", Label: "MySQL Router", Path: spec("proxy", "router", "size"), Owner: "Deployment " + n + "-router", Min: 2, Unsafe: "proxySize"})
		}
		if opdOn(f.CR, "spec", "orchestrator", "enabled") {
			add(opdDoPart{ID: "orchestrator", Label: "Orchestrator", Path: spec("orchestrator", "size"), Owner: "StatefulSet " + n + "-orc", Min: 3, Odd: true, Unsafe: "orchestratorSize"})
		}
	case "psmdb":
		for i, rs := range opdArr(f.CR, "spec", "replsets") {
			name := opdDoStr(rs, "name")
			add(opdDoPart{ID: name, Label: "Replica set " + name, Path: spec("replsets", i, "size"), Owner: "StatefulSet " + n + "-" + name, Min: 3, Odd: !opdOn(rs, "arbiter", "enabled"), Unsafe: "replsetSize", DB: true})
		}
		if opdOn(f.CR, "spec", "sharding", "enabled") {
			add(opdDoPart{ID: "cfg", Label: "Config servers", Path: spec("sharding", "configsvrReplSet", "size"), Owner: "StatefulSet " + n + "-cfg", Min: 3, Odd: true, Unsafe: "replsetSize", DB: true})
			add(opdDoPart{ID: "mongos", Label: "mongos routers", Path: spec("sharding", "mongos", "size"), Owner: "StatefulSet " + n + "-mongos", Min: 2, Unsafe: "mongosSize"})
		}
	case "pg", "pgo":
		for i, s := range opdArr(f.CR, "spec", "instances") {
			name := orDefault(opdDoStr(s, "name"), fmt.Sprintf("%02d", i))
			add(opdDoPart{ID: name, Label: "PostgreSQL, set " + name, Path: spec("instances", i, "replicas"), Owner: "one StatefulSet for each instance of " + name, Min: 1, DB: true})
		}
		if opdMap(f.CR, "spec", "proxy", "pgBouncer") != nil {
			add(opdDoPart{ID: "pgbouncer", Label: "PgBouncer", Path: spec("proxy", "pgBouncer", "replicas"), Owner: "Deployment " + n + "-pgbouncer", Min: 1})
		}
	case "cnpg":
		add(opdDoPart{ID: "instances", Label: "PostgreSQL", Path: spec("instances"), Owner: "the instance pods (CloudNativePG has no StatefulSet)", Min: 1, DB: true})
	case "everest":
		under := map[string]string{"pxc": "PerconaXtraDBCluster ", "psmdb": "PerconaServerMongoDB ", "pg": "PerconaPGCluster "}[f.Engine] + n
		p := opdDoPart{ID: "engine", Label: "Database", Path: spec("engine", "replicas"), Owner: under, Min: 1, DB: true, Odd: f.Engine != "pg"}
		if f.Engine != "pg" && !opdOn(f.CR, "spec", "allowUnsafeConfiguration") {
			p.Min = 3
		}
		add(p)
		if opdMap(f.CR, "spec", "proxy") != nil && !(f.Engine == "psmdb" && !opdOn(f.CR, "spec", "sharding", "enabled")) {
			add(opdDoPart{ID: "proxy", Label: "Proxy", Path: spec("proxy", "replicas"), Owner: under, Min: 1})
		}
	}
	return out
}

func (f *opdDoFacts) partOptions(list []opdDoPart, now func(opdDoPart) string) []opdDoOption {
	out := []opdDoOption{}
	for _, p := range list {
		out = append(out, opdDoOption{Value: p.ID, Label: p.Label, Note: now(p)})
	}
	return out
}

func opdPods(n int) string {
	if n == 1 {
		return "1 pod"
	}
	return strconv.Itoa(n) + " pods"
}

func (p opdDoPart) limits() string {
	s := []string{}
	switch {
	case p.Min > 1 && p.Max > 0:
		s = append(s, fmt.Sprintf("%d to %d", p.Min, p.Max))
	case p.Min > 1:
		s = append(s, fmt.Sprintf("%d or more", p.Min))
	}
	if p.Odd {
		s = append(s, "an odd number")
	}
	return strings.Join(s, ", ")
}

// other is a size that makes a pass do something and is allowed.
func (p opdDoPart) other() int {
	step := 1
	if p.Odd {
		step = 2
	}
	if n := p.Now + step; p.Max == 0 || n <= p.Max {
		return n
	}
	return max(p.Now-step, p.Min)
}

func (f *opdDoFacts) actSize() opdDoAction {
	a := opdDoAction{ID: "size", Label: "Change the size", Undo: "Put the old size back", Says: "Changes how many pods one part of the cluster has.",
		Danger: "New database pods copy all the data from another one. Taking pods away breaks the connections to them and keeps their volumes."}
	if f.Op == "cnpg" {
		a.Danger = "New database pods copy all the data from another one. Taking pods away breaks the connections to them and deletes their volumes."
	}
	parts := f.parts()
	if len(parts) == 0 {
		a.Why = "Nothing in this cluster has a size."
		return a
	}
	now := []string{}
	for _, p := range parts {
		now = append(now, p.Label+" "+strconv.Itoa(p.Now))
	}
	a.Now = strings.Join(now, " · ")
	if f.paused() {
		a.Why = "The cluster is paused, so no size has an effect. Resume it first."
	}
	a.Fields = []opdDoField{
		{Name: "part", Label: "Part", Type: "select", Default: parts[0].ID, Options: f.partOptions(parts, func(p opdDoPart) string {
			return strings.TrimSuffix(opdPods(p.Now)+" now; "+p.limits(), "; ")
		})},
		{Name: "size", Label: "Pods", Type: "number", Min: 1, Default: strconv.Itoa(parts[0].other()), Hint: "for " + parts[0].Label + ": " + orDefault(parts[0].limits(), "1 or more")},
	}
	return a
}

func (f *opdDoFacts) partOf(list []opdDoPart, id string) (opdDoPart, error) {
	names := []string{}
	for _, p := range list {
		if p.ID == id {
			return p, nil
		}
		names = append(names, p.ID)
	}
	return opdDoPart{}, fmt.Errorf("this cluster has no part %q; it has %s", id, strings.Join(names, ", "))
}

func (f *opdDoFacts) planSize(args map[string]string) (*opdDoPlan, error) {
	p, err := f.partOf(f.parts(), args["part"])
	if err != nil {
		return nil, err
	}
	n, err := strconv.Atoi(args["size"])
	if err != nil || n < 0 || n > 99 {
		return nil, errors.New("the size is a number of pods")
	}
	if n == p.Now {
		return nil, fmt.Errorf("%s has %s already", p.Label, opdPods(n))
	}
	pl := &opdDoPlan{ops: []opdDoOp{f.patch(opdSet{p.Path, n})},
		Says:    fmt.Sprintf("Changes %s of %s from %s to %d.", p.Label, f.what(), opdPods(p.Now), n),
		Changes: []opdDoChange{{opdPathText(p.Path), strconv.Itoa(p.Now), strconv.Itoa(n)}},
		Undo:    &opdDoUndo{Action: "size", Args: map[string]string{"part": p.ID, "size": strconv.Itoa(p.Now)}, Says: fmt.Sprintf("Put %s back to %s", p.Label, opdPods(p.Now))},
		back:    []opdDoOp{f.patch(opdSet{p.Path, p.Now})},
		did:     fmt.Sprintf("Changed %s of %s from %d to %d", p.Label, f.what(), p.Now, n)}
	pl.Then = append(pl.Then, "The operator writes the new number to "+p.Owner+".")
	switch {
	case n > p.Now && p.DB:
		pl.Then = append(pl.Then, map[string]string{
			"pxc":   "Each new node joins the cluster and copies all the data from another one. The state is \"initializing\" until it is synced.",
			"ps":    "Each new pod copies all the data from another one and joins the replication.",
			"psmdb": "The operator adds each new member to the replica set; it copies the data from another member.",
			"pg":    "Each new instance is made from a backup or a copy of the primary and then follows it."}[f.Engine])
	case n < p.Now && p.DB && f.Op == "cnpg":
		pl.Then = append(pl.Then, "The operator stops replicas and keeps the primary. The volume of an instance is deleted with it.")
	case n < p.Now && p.DB:
		pl.Then = append(pl.Then, map[string]string{
			"pxc":   "The last pods stop first and leave the cluster. Their volumes stay.",
			"ps":    "The last pods stop first and leave the replication. Their volumes stay.",
			"psmdb": "The operator takes members out one in each pass, the last pod first. Their volumes stay.",
			"pg":    "The operator stops replicas and keeps the primary. The volume of an instance stays, and the next instance that is added takes it."}[f.Engine])
	}
	bad := ""
	switch {
	case n < p.Min:
		bad = fmt.Sprintf("fewer than %d", p.Min)
	case p.Max > 0 && n > p.Max:
		bad = fmt.Sprintf("more than %d", p.Max)
	case p.Odd && n%2 == 0:
		bad = "an even number"
	}
	if bad != "" {
		w := "The operator does not take " + bad + " for " + p.Label
		if p.Unsafe != "" {
			w += " unless spec.unsafeFlags." + p.Unsafe + " is true: the pass ends with an error, and nothing else is changed until the size is put right"
		}
		pl.Warn = append(pl.Warn, w+".")
	}
	if f.paused() {
		pl.Warn = append(pl.Warn, "The cluster is paused: the size is used when it is resumed.")
	}
	return pl, nil
}

func opdPathText(path []any) string {
	s := ""
	for _, p := range path {
		if i, ok := p.(int); ok {
			s += "[" + strconv.Itoa(i) + "]"
		} else {
			s += "." + fmt.Sprint(p)
		}
	}
	return strings.TrimPrefix(s, ".")
}

// ---------------------------------------------------------------- pause

func (f *opdDoFacts) pausePath() []any {
	switch f.Op {
	case "pgo":
		return opdP("spec", "shutdown")
	case "everest":
		return opdP("spec", "paused")
	}
	return opdP("spec", "pause")
}

const opdCNPGSleep = "cnpg.io/hibernation"

func (f *opdDoFacts) paused() bool {
	if f.Op == "cnpg" {
		return opdDoStr(f.CR, "metadata", "annotations", opdCNPGSleep) == "on"
	}
	return opdOn(f.CR, f.pausePath()...)
}

func (f *opdDoFacts) actPause() opdDoAction {
	a := opdDoAction{ID: "pause", Label: "Pause the cluster", Undo: "Resume it", Now: "running", Says: "Stops every pod of the cluster and keeps the data.",
		Danger: "The database is down until it is resumed."}
	to := "true"
	if f.paused() {
		a.Label, a.Now, a.Says, a.Danger, to = "Resume the cluster", "paused", "Starts the cluster's pods again on their volumes.", "", "false"
		a.Undo = "Pause it again"
	}
	a.Fields = []opdDoField{{Name: "paused", Label: "The cluster is", Type: "select", Default: to, Current: strconv.FormatBool(f.paused()), Options: []opdDoOption{{Value: "true", Label: "Paused"}, {Value: "false", Label: "Running"}}}}
	return a
}

func (f *opdDoFacts) planPause(args map[string]string) (*opdDoPlan, error) {
	on := args["paused"] == "true"
	if !on && args["paused"] != "false" {
		return nil, errors.New("paused is true or false")
	}
	word := map[bool]string{true: "paused", false: "running"}
	if on == f.paused() {
		return nil, errors.New("the cluster is " + word[on] + " already")
	}
	p := &opdDoPlan{Undo: &opdDoUndo{Action: "pause", Args: map[string]string{"paused": strconv.FormatBool(!on)}, Says: map[bool]string{true: "Resume it", false: "Pause it again"}[on]}}
	if f.Op == "cnpg" {
		v := map[bool]string{true: "on", false: "off"}
		p.ops = []opdDoOp{f.annotate(map[string]string{opdCNPGSleep: v[on]})}
		p.back = []opdDoOp{f.annotate(map[string]string{opdCNPGSleep: v[!on]})}
		p.Changes = []opdDoChange{{"metadata.annotations." + opdCNPGSleep, v[!on], v[on]}}
	} else {
		p.ops, p.back = []opdDoOp{f.patch(opdSet{f.pausePath(), on})}, []opdDoOp{f.patch(opdSet{f.pausePath(), !on})}
		p.Changes = []opdDoChange{{opdPathText(f.pausePath()), strconv.FormatBool(!on), strconv.FormatBool(on)}}
	}
	if on {
		p.Says, p.did = "Pauses "+f.what()+". Its pods stop; its volumes and Services stay.", "Paused "+f.what()
		p.Then = []string{"The operator scales the parts of the cluster to 0, the proxies and the database each in their order.", "Nothing answers until it is resumed."}
		if f.Engine == "psmdb" {
			p.Then = append(p.Then, "While a backup runs, it waits for the backup to end before it pauses.")
		}
	} else {
		p.Says, p.did = "Resumes "+f.what()+".", "Resumed "+f.what()
		p.Then = []string{"The operator puts the sizes back. The pods start on the volumes they had.", "The state is \"initializing\" until all of them are ready."}
	}
	return p, nil
}

// ---------------------------------------------------------------- one pod

func (f *opdDoFacts) actPod() opdDoAction {
	a := opdDoAction{ID: "pod", Label: "Restart one pod", Says: "Deletes a pod. It comes back with the same name and the same data.", Danger: "Connections to that pod break."}
	if f.Op == "cnpg" {
		a.Says = "Deletes a pod. The operator makes it again on the same volume."
	}
	def := ""
	for _, p := range f.Pods {
		note := []string{}
		if p.Role != "" {
			note = append(note, p.Role)
		}
		if !p.Ready {
			note = append(note, "not ready")
		}
		if p.DB && p.Role != "primary" {
			def = p.Name // the last one that is not known to be the primary
		}
		o := opdDoOption{Value: p.Name, Label: p.Name, Note: strings.Join(note, ", ")}
		if len(a.Fields) == 0 {
			a.Fields = []opdDoField{{Name: "pod", Label: "Pod", Type: "select"}}
		}
		a.Fields[0].Options = append(a.Fields[0].Options, o)
	}
	if len(f.Pods) == 0 {
		a.Why = "The cluster has no running pod."
		a.Fields = []opdDoField{{Name: "pod", Label: "Pod", Type: "select"}}
		return a
	}
	a.Fields[0].Default = orDefault(def, f.Pods[0].Name)
	return a
}

func (f *opdDoFacts) planPod(args map[string]string) (*opdDoPlan, error) {
	i := slices.IndexFunc(f.Pods, func(p opdDoPod) bool { return p.Name == args["pod"] })
	if i < 0 {
		return nil, fmt.Errorf("the cluster has no running pod %q", args["pod"])
	}
	pod := f.Pods[i]
	p := &opdDoPlan{ops: []opdDoOp{f.drop("pod", pod.Name)}, Says: "Deletes the pod " + pod.Name + ".", did: "Deleted the pod " + pod.Name,
		Changes: []opdDoChange{{"pod " + pod.Name, "running", "deleted, then made again"}}}
	who := "Its StatefulSet"
	switch {
	case f.Op == "cnpg" && pod.DB:
		who = "The operator"
	case pod.Part == "pgbouncer" || pod.Part == "router":
		who = "Its Deployment"
	}
	back := who + " makes the pod again, with the same volume."
	if who == "Its Deployment" {
		back = "Its Deployment makes another pod, with a new name."
	}
	p.Then = []string{back, "The operator notices that a pod is missing and then ready: the status goes to \"initializing\" and back."}
	ready := 0
	for _, x := range f.Pods {
		if x.DB && x.Ready && x.Name != pod.Name {
			ready++
		}
	}
	if pod.Role == "primary" {
		p.Warn = append(p.Warn, "This is the primary: writes stop until another one takes over.")
	}
	if pod.DB && ready == 0 {
		p.Warn = append(p.Warn, "No other database pod is ready, so the database is down until this one is back.")
	}
	return p, nil
}

// ---------------------------------------------------------------- password

var opdMySQLUsers = map[string]string{
	"root": "the administrator", "operator": "the operator signs in with it", "monitor": "health checks and PMM", "xtrabackup": "backups and full copies",
	"replication": "replication between nodes and clusters", "proxyadmin": "ProxySQL's administrator", "heartbeat": "measures the replication lag",
	"orchestrator": "Orchestrator signs in with it", "clusterset": "links clusters of a ClusterSet", "configurator": "applies settings while MySQL runs"}

var opdMongoUsers = map[string]string{
	"MONGODB_BACKUP": "backups", "MONGODB_DATABASE_ADMIN": "the administrator of the databases", "MONGODB_CLUSTER_ADMIN": "the operator signs in with it",
	"MONGODB_CLUSTER_MONITOR": "health checks and PMM", "MONGODB_USER_ADMIN": "the operator manages users with it", "MONGODB_SEARCH": "vector search"}

// usersSecret is the Secret that has the system users' passwords as keys; "" when each user has its own.
func (f *opdDoFacts) usersSecret() string {
	switch f.Op {
	case "pxc", "ps":
		return orDefault(opdDoStr(f.CR, "spec", "secretsName"), f.Name+"-secrets")
	case "psmdb":
		return orDefault(opdDoStr(f.CR, "spec", "secrets", "users"), f.Name+"-secrets")
	case "everest":
		return orDefault(opdDoStr(f.CR, "spec", "engine", "userSecretsName"), "everest-secrets-"+f.Name)
	}
	return ""
}

type opdDoUser struct {
	Name, Note, Secret, Key string
	Verifier                bool // PostgreSQL: the stored verifier goes with the old password
}

func (f *opdDoFacts) sysUsers() []opdDoUser {
	out := []opdDoUser{}
	switch {
	case f.Op == "pg" || f.Op == "pgo":
		for _, u := range sortedKeysOf(f.UserSec) {
			out = append(out, opdDoUser{Name: u, Secret: f.UserSec[u], Key: "password", Verifier: true})
		}
	case f.Op == "cnpg":
		app := orDefault(opdDoStr(f.CR, "spec", "bootstrap", "initdb", "secret", "name"), f.Name+"-app")
		if f.Secrets[app] {
			out = append(out, opdDoUser{Name: orDefault(opdDoStr(f.CR, "spec", "bootstrap", "initdb", "owner"), "app"), Note: "the owner of the application's database", Secret: app, Key: "password"})
		}
		if su := orDefault(opdDoStr(f.CR, "spec", "superuserSecret", "name"), f.Name+"-superuser"); f.Secrets[su] && opdOn(f.CR, "spec", "enableSuperuserAccess") {
			out = append(out, opdDoUser{Name: "postgres", Note: "the superuser", Secret: su, Key: "password"})
		}
	case f.Engine == "psmdb":
		for _, k := range f.Users {
			if id, ok := strings.CutSuffix(k, "_PASSWORD"); ok {
				out = append(out, opdDoUser{Name: id, Note: opdMongoUsers[id], Secret: f.usersSecret(), Key: k})
			}
		}
	default:
		for _, k := range f.Users {
			if !strings.HasPrefix(k, "pmmserver") {
				out = append(out, opdDoUser{Name: k, Note: opdMySQLUsers[k], Secret: f.usersSecret(), Key: k})
			}
		}
	}
	return out
}

func (f *opdDoFacts) actPassword() opdDoAction {
	a := opdDoAction{ID: "password", Label: "Change a system user's password", Says: "Puts a new random password in the users' Secret. It is made for you and never shown; read it from the Secret when you need it.",
		Danger: "Programs that use the old password stop working."}
	fd := opdDoField{Name: "user", Label: "User", Type: "select"}
	for _, u := range f.sysUsers() {
		if fd.Default == "" || u.Name == "monitor" || u.Name == "MONGODB_CLUSTER_MONITOR" {
			fd.Default = u.Name // the one that disturbs least
		}
		fd.Options = append(fd.Options, opdDoOption{Value: u.Name, Label: u.Name, Note: u.Note})
	}
	a.Fields = []opdDoField{fd}
	if len(fd.Options) == 0 {
		a.Why = "The Secret with the users' passwords is not there"
		if n := f.usersSecret(); n != "" {
			a.Why += " (" + n + ")"
		}
		a.Why += "."
	}
	return a
}

func (f *opdDoFacts) planPassword(args map[string]string) (*opdDoPlan, error) {
	users := f.sysUsers()
	i := slices.IndexFunc(users, func(u opdDoUser) bool { return u.Name == args["user"] })
	if i < 0 {
		return nil, fmt.Errorf("the cluster has no system user %q", args["user"])
	}
	u := users[i]
	pass, err := opdDoPassword()
	if err != nil {
		return nil, err
	}
	body := map[string]any{"stringData": map[string]any{u.Key: pass}}
	if u.Verifier {
		body["data"] = map[string]any{"verifier": nil}
	}
	p := &opdDoPlan{Says: "Puts a new password for " + u.Name + " in the Secret " + u.Secret + ".", did: "Changed the password of " + u.Name + " in the Secret " + u.Secret,
		Changes: []opdDoChange{{"Secret " + u.Secret + ", key " + u.Key, opdDoDots, "a new one, " + opdDoDots}},
		ops:     []opdDoOp{{Verb: "patch", Res: "secret", Path: "/api/v1/namespaces/" + f.NS + "/secrets/" + u.Secret, NS: f.NS, Name: u.Secret, Type: "merge", Body: body, Secret: true}}}
	if u.Verifier {
		p.Changes = append(p.Changes, opdDoChange{"Secret " + u.Secret + ", key verifier", opdDoDots, "removed, so that the operator makes it from the new password"})
	}
	switch f.Engine {
	case "pxc", "ps":
		p.Then = []string{"The operator compares the Secret with its own copy (" + "internal-" + f.Name + "), sees another password and runs ALTER USER on the database.",
			"When every pod uses the new one, the old password is dropped and the copy is brought up to date."}
		if u.Name == "monitor" || u.Name == "proxyadmin" || u.Name == "xtrabackup" || u.Name == "operator" {
			p.Then = append(p.Then, "Some pods read this password as they start: they may be restarted, one after another.")
		}
	case "psmdb":
		p.Then = []string{"The operator compares the Secret with its own copy (internal-" + f.Name + "-users), sees another password and changes the user in every replica set.",
			"Containers that read the password as they start are restarted."}
	default:
		p.Then = []string{"The operator changes the password in PostgreSQL and in PgBouncer, and writes the connection strings in the Secret again."}
		if f.Op == "cnpg" {
			p.Then = []string{"The operator changes the password in PostgreSQL."}
		}
	}
	return p, nil
}

// ---------------------------------------------------------------- backup

type opdDoStore struct {
	Name, Note string
	Bad        string // why a backup to it will not work
}

func (f *opdDoFacts) stores() []opdDoStore {
	out := []opdDoStore{}
	switch f.Op {
	case "pxc", "ps", "psmdb":
		all := opdMap(f.CR, "spec", "backup", "storages")
		for _, name := range sortedKeysOf(all) {
			s := opdMap(all, name)
			st := opdDoStore{Name: name, Note: opdDoStr(s, "type")}
			for _, kind := range []string{"s3", "gcs", "minio", "azure"} {
				c := opdMap(s, kind)
				if c == nil {
					continue
				}
				bucket := orDefault(opdDoStr(c, "bucket"), orDefault(opdDoStr(c, "container"), opdDoStr(c, "containerName")))
				if bucket != "" {
					st.Note += ", " + bucket
				}
				if strings.HasSuffix(bucket, "-HERE") {
					st.Bad = "its bucket is still the example of cr.yaml"
				} else if sec := opdDoStr(c, "credentialsSecret"); sec != "" && !f.Secrets[sec] {
					st.Bad = "its credentials Secret " + sec + " is not there"
				}
			}
			out = append(out, st)
		}
	case "pg", "pgo":
		for _, r := range opdArr(f.CR, "spec", "backups", "pgbackrest", "repos") {
			kind := "volume"
			for _, k := range []string{"s3", "gcs", "azure"} {
				if opdMap(r, k) != nil {
					kind = k
				}
			}
			out = append(out, opdDoStore{Name: opdDoStr(r, "name"), Note: kind})
		}
	case "everest":
		for _, s := range f.Stores {
			out = append(out, opdDoStore{Name: s})
		}
	case "cnpg":
		if opdMap(f.CR, "spec", "backup", "barmanObjectStore") != nil {
			out = append(out, opdDoStore{Name: "barmanObjectStore", Note: opdDoStr(f.CR, "spec", "backup", "barmanObjectStore", "destinationPath")})
		}
		for _, p := range opdArr(f.CR, "spec", "plugins") {
			if n := opdDoStr(p, "name"); strings.Contains(n, "barman") {
				out = append(out, opdDoStore{Name: "plugin", Note: n})
			}
		}
		if opdMap(f.CR, "spec", "backup", "volumeSnapshot") != nil {
			out = append(out, opdDoStore{Name: "volumeSnapshot", Note: "a snapshot of the volumes"})
		}
	}
	return out
}

func (f *opdDoFacts) actBackup() opdDoAction {
	a := opdDoAction{ID: "backup", Label: "Take a backup", Says: "Creates a backup object, which its own controller carries out."}
	fd := opdDoField{Name: "storage", Label: "Where to", Type: "select"}
	bad := []string{}
	for _, s := range f.stores() {
		o := opdDoOption{Value: s.Name, Label: s.Name, Note: s.Note, Off: s.Bad != ""}
		if s.Bad != "" {
			o.Note = strings.TrimPrefix(s.Note+": "+s.Bad, ": ")
			bad = append(bad, s.Name+" ("+s.Bad+")")
		} else if fd.Default == "" {
			fd.Default = s.Name
		}
		fd.Options = append(fd.Options, o)
	}
	a.Fields = []opdDoField{fd}
	switch {
	case len(fd.Options) == 0:
		a.Why = "The cluster has no backup storage."
	case fd.Default == "":
		a.Why = "No backup storage can be used: " + strings.Join(bad, "; ") + "."
	case f.Op != "pgo" && f.Op != "cnpg" && f.paused():
		a.Why = "The cluster is paused."
	case (f.Op == "ps" || f.Op == "psmdb") && opdAt(f.CR, "spec", "backup", "enabled") == false:
		a.Why = "Backups are turned off in the cluster's object (spec.backup.enabled)."
	}
	if n := len(f.finished()); n > 0 {
		a.Now = fmt.Sprintf("%d finished", n)
	}
	return a
}

func (f *opdDoFacts) stamp(verb string) string { return k3dBackupObjectName(f.Name, verb, f.Now) }

func (f *opdDoFacts) planBackup(args map[string]string) (*opdDoPlan, error) {
	list := f.stores()
	i := slices.IndexFunc(list, func(s opdDoStore) bool { return s.Name == args["storage"] })
	if i < 0 {
		return nil, fmt.Errorf("the cluster has no backup storage %q", args["storage"])
	}
	st, name := list[i], f.stamp("backup")
	p := &opdDoPlan{}
	meta := map[string]any{"name": name}
	kind := "Backup"
	switch f.Op {
	case "pgo":
		full := []any{"--type=full"}
		note := "postgres-operator.crunchydata.com/pgbackrest-backup"
		p.ops = []opdDoOp{f.patch(opdSet{opdP("spec", "backups", "pgbackrest", "manual"), map[string]any{"repoName": st.Name, "options": full}}), f.annotate(map[string]string{note: name})}
		p.Says = "Asks for a full backup of " + f.what() + " in " + st.Name + " and marks the object to start it."
		p.Changes = []opdDoChange{{"spec.backups.pgbackrest.manual", orDefault(string(opdDoJSON(opdAt(f.CR, "spec", "backups", "pgbackrest", "manual"))), "not set"), "repoName: " + st.Name + ", full"},
			{"metadata.annotations." + note, orDefault(opdDoStr(f.CR, "metadata", "annotations", note), "not set"), name}}
		p.Then = []string{"The operator makes a Job that runs pgBackRest."}
		p.did = "Started a backup of " + f.what() + " in " + st.Name
		return p, nil
	case "cnpg":
		spec := map[string]any{"cluster": map[string]any{"name": f.Name}, "method": st.Name}
		if st.Name == "plugin" {
			spec["pluginConfiguration"] = map[string]any{"name": st.Note}
		}
		p.ops = []opdDoOp{f.create("backups", "backup", map[string]any{"apiVersion": f.Def.Group + "/v1", "kind": kind, "metadata": meta, "spec": spec})}
	case "everest":
		kind = "DatabaseClusterBackup"
		p.ops = []opdDoOp{f.create("databaseclusterbackups", "", map[string]any{"apiVersion": f.Def.Group + "/v1alpha1", "kind": kind, "metadata": meta,
			"spec": map[string]any{"dbClusterName": f.Name, "backupStorageName": st.Name}})}
	default:
		k := k3dBackupKinds[f.Op]
		kind = k.BackupKind
		p.ops = []opdDoOp{f.create(opdBackupPlurals[f.Op], "", map[string]any{"apiVersion": strings.TrimPrefix(f.Base, "/apis/"), "kind": kind, "metadata": meta,
			"spec": map[string]any{k.ClusterField: f.Name, k.StorageField: st.Name}})}
	}
	p.Says = "Creates " + kind + " " + name + " for " + f.Name + ", in the storage " + st.Name + "."
	p.Changes = []opdDoChange{{kind + " " + name, "not there", "created"}}
	p.did = "Created " + kind + " " + name
	p.Then = []string{"The backup controller, not the cluster's, takes it from there: it checks that the cluster is ready and that no other backup runs, then starts it.",
		"While a backup runs, smart update waits."}
	if f.Op == "psmdb" {
		p.Then[0] = "The backup controller asks Percona Backup for MongoDB, which runs beside each member, to take it. There is no Job."
	}
	if st.Bad != "" {
		p.Warn = []string{"This backup will not finish: " + st.Bad + "."}
	}
	return p, nil
}

// ---------------------------------------------------------------- restore

type opdDoBackup struct {
	Name, When, Store, Label string
}

// finished are the backups a restore can start from, the newest first.
func (f *opdDoFacts) finished() []opdDoBackup {
	out := []opdDoBackup{}
	field := map[string]string{"pxc": "pxcCluster", "ps": "clusterName", "psmdb": "clusterName", "pg": "pgCluster", "everest": "dbClusterName"}[f.Op]
	store := orDefault(k3dBackupKinds[f.Op].StorageField, "backupStorageName")
	for _, b := range f.Backups {
		s := strings.ToLower(opdDoStr(b, "status", "state"))
		if opdDoStr(b, "spec", field) != f.Name || (s != "succeeded" && s != "ready") {
			continue
		}
		x := opdDoBackup{Name: opdDoStr(b, "metadata", "name"), When: orDefault(opdDoStr(b, "status", "completed"), opdDoStr(b, "metadata", "creationTimestamp")), Label: opdDoStr(b, "status", "backupName"),
			Store: opdDoStr(b, "spec", store)}
		out = append(out, x)
	}
	slices.SortFunc(out, func(a, b opdDoBackup) int { return strings.Compare(b.When, a.When) })
	return out
}

func (f *opdDoFacts) actRestore() opdDoAction {
	a := opdDoAction{ID: "restore", Label: "Start a restore", Says: "Puts the data of a backup back into this cluster.",
		Danger: "The data written since that backup is lost, and the database is down meanwhile."}
	if f.Op == "cnpg" {
		a.Why = "CloudNativePG does not restore into a running cluster: a restore makes a new Cluster from the backup."
		return a
	}
	fd := opdDoField{Name: "backup", Label: "From", Type: "select"}
	if f.Op == "pgo" {
		for _, s := range f.stores() {
			fd.Options = append(fd.Options, opdDoOption{Value: s.Name, Label: "The newest backup in " + s.Name, Note: s.Note})
		}
	}
	for _, b := range f.finished() {
		fd.Options = append(fd.Options, opdDoOption{Value: b.Name, Label: b.Name, Note: strings.Trim(b.When+", "+b.Store, ", ")})
	}
	if len(fd.Options) == 0 {
		a.Why = "There is no finished backup of this cluster."
	} else {
		fd.Default = fd.Options[0].Value
	}
	a.Fields = []opdDoField{fd}
	return a
}

func (f *opdDoFacts) planRestore(args map[string]string) (*opdDoPlan, error) {
	if f.Op == "cnpg" {
		return nil, errors.New(f.actRestore().Why)
	}
	name := f.stamp("restore")
	p := &opdDoPlan{Warn: []string{"The data written since that backup is lost. There is no undo."}}
	if f.Op == "pgo" {
		if !slices.ContainsFunc(f.stores(), func(s opdDoStore) bool { return s.Name == args["backup"] }) {
			return nil, fmt.Errorf("the cluster has no repository %q", args["backup"])
		}
		note := "postgres-operator.crunchydata.com/pgbackrest-restore"
		p.ops = []opdDoOp{f.patch(opdSet{opdP("spec", "backups", "pgbackrest", "restore"), map[string]any{"enabled": true, "repoName": args["backup"]}}), f.annotate(map[string]string{note: name})}
		p.Says = "Restores " + f.what() + " in place from the newest backup in " + args["backup"] + "."
		p.Changes = []opdDoChange{{"spec.backups.pgbackrest.restore", "not set", "enabled, " + args["backup"]}, {"metadata.annotations." + note, orDefault(opdDoStr(f.CR, "metadata", "annotations", note), "not set"), name}}
		p.Then = []string{"The operator stops the instances, runs pgBackRest and starts them again.", "Set spec.backups.pgbackrest.restore.enabled to false afterwards."}
		p.did = "Started a restore of " + f.what()
		return p, nil
	}
	list := f.finished()
	i := slices.IndexFunc(list, func(b opdDoBackup) bool { return b.Name == args["backup"] })
	if i < 0 {
		return nil, fmt.Errorf("there is no finished backup %q of this cluster", args["backup"])
	}
	b := list[i]
	meta := map[string]any{"name": name}
	kind, plural := "DatabaseClusterRestore", "databaseclusterrestores"
	spec := map[string]any{"dbClusterName": f.Name, "dataSource": map[string]any{"dbClusterBackupName": b.Name}}
	if f.Op != "everest" {
		k := k3dBackupKinds[f.Op]
		kind, plural = k.RestoreKind, k3dStateCRs[f.Op][2]
		spec = map[string]any{k.ClusterField: f.Name, "backupName": b.Name}
		if !k.RestoreByName {
			spec = map[string]any{k.ClusterField: f.Name, k.StorageField: b.Store}
			if b.Label != "" {
				spec["options"] = []any{"--set=" + b.Label, "--type=immediate"}
			}
		}
	}
	p.ops = []opdDoOp{f.create(plural, "", map[string]any{"apiVersion": strings.TrimPrefix(f.Base, "/apis/"), "kind": kind, "metadata": meta, "spec": spec})}
	p.Says = "Creates " + kind + " " + name + ", which puts the backup " + b.Name + " into " + f.Name + "."
	p.Changes = []opdDoChange{{kind + " " + name, "not there", "created"}, {"the data of " + f.Name, "as it is now", "as it was in " + b.Name}}
	p.did = "Created " + kind + " " + name
	p.Then = map[string][]string{
		"pxc":   {"The restore controller pauses the cluster, runs a Job that puts the data on the first node's volume and starts the cluster again.", "The other nodes copy the data from the first one."},
		"ps":    {"The restore controller pauses the cluster, runs a Job that puts the data on the first pod's volume and starts the cluster again.", "The other pods copy the data from the first one."},
		"psmdb": {"The restore controller asks Percona Backup for MongoDB to restore. A logical backup is put back while mongod runs; a physical one replaces the files and restarts the pods."},
		"pg":    {"The restore controller has the PostgresCluster restored in place: the instances stop, pgBackRest runs, the instances start."},
	}[f.Engine]
	return p, nil
}

// ---------------------------------------------------------------- certificates

// certSecrets are the Secrets whose certificates the operator makes again when they are gone.
func (f *opdDoFacts) certSecrets() (names []string, why string) {
	n := f.Name
	own := func(path ...any) string { return opdDoStr(f.CR, append([]any{"spec"}, path...)...) }
	switch {
	case f.Engine == "pxc":
		names = []string{orDefault(own("sslSecretName"), n+"-ssl"), orDefault(own("sslInternalSecretName"), n+"-ssl-internal")}
	case f.Engine == "psmdb":
		names = []string{orDefault(own("secrets", "ssl"), n+"-ssl"), orDefault(own("secrets", "sslInternal"), n+"-ssl-internal")}
		if own("tls", "certManagementPolicy") == "userProvidedOnly" {
			return nil, "This cluster uses the certificates you give it (spec.tls.certManagementPolicy), so the operator would not make new ones."
		}
	case f.Engine == "ps":
		names = []string{orDefault(own("sslSecretName"), n+"-ssl")}
	case f.Op == "cnpg":
		if own("certificates", "serverTLSSecret") != "" {
			return nil, "This cluster uses the certificate you gave it (spec.certificates.serverTLSSecret), so the operator would not make a new one."
		}
		names = []string{n + "-server"}
	default:
		if opdMap(f.CR, "spec", "secrets", "customTLSSecret") != nil || opdMap(f.CR, "spec", "customTLSSecret") != nil {
			return nil, "This cluster uses the certificate you gave it (customTLSSecret), so the operator would not make a new one."
		}
		if own("tls", "certManagementPolicy") == "userProvidedOnly" {
			return nil, "This cluster uses the certificates you give it (spec.tls.certManagementPolicy), so the operator would not make new ones."
		}
		names = []string{n + "-cluster-cert"}
	}
	have := []string{}
	for _, s := range names {
		if f.Secrets[s] && !slices.Contains(have, s) {
			have = append(have, s)
		}
	}
	if len(have) == 0 {
		return nil, "The cluster has no certificate Secret (" + strings.Join(names, ", ") + "): TLS is off, or the certificates are not made yet."
	}
	return have, ""
}

func (f *opdDoFacts) actCerts() opdDoAction {
	a := opdDoAction{ID: "certs", Label: "Renew the certificates", Says: "Deletes the certificate Secrets. The operator, or cert-manager, makes new ones in the next pass.",
		Danger: "New certificates restart the database pods one after another on most versions. A certificate you made yourself is lost."}
	if f.Engine == "pg" {
		a.Danger = "PostgreSQL reads the new certificate without a restart. A certificate you made yourself is lost."
	}
	names, why := f.certSecrets()
	a.Now, a.Why = strings.Join(names, ", "), why
	return a
}

func (f *opdDoFacts) planCerts(map[string]string) (*opdDoPlan, error) {
	names, why := f.certSecrets()
	if why != "" {
		return nil, errors.New(why)
	}
	p := &opdDoPlan{Says: "Deletes " + strings.Join(names, " and ") + ", so that new certificates are made.", did: "Deleted " + map[bool]string{true: "the certificate Secret ", false: "the certificate Secrets "}[len(names) == 1] + strings.Join(names, " and ")}
	for _, s := range names {
		p.ops = append(p.ops, f.drop("secret", s))
		p.Changes = append(p.Changes, opdDoChange{"Secret " + s, "the current certificate", "deleted, then made again"})
	}
	p.ops = append(p.ops, f.annotate(map[string]string{opdDoForceNote: strconv.FormatInt(f.Now.Unix(), 10)}))
	p.Then = []string{"The operator finds the Secrets missing and makes new ones, by cert-manager when it is installed."}
	switch {
	case f.Engine == "pxc":
		p.Then = append(p.Then, "The certificates are part of what the pods are started with, so smart update restarts them one by one.")
		p.Warn = []string{"Without cert-manager the new certificates come from a new authority. While pods with the old and the new one are both there, nodes may refuse each other; pause the cluster first when that matters."}
	case f.Engine == "psmdb":
		p.Then = append(p.Then, "The certificates are part of what the pods are started with, so smart update restarts them one by one.")
		if f.Secrets[f.Name+"-ca-cert"] {
			p.Then = append(p.Then, "The authority stays the same ("+f.Name+"-ca-cert), so old and new pods trust each other.")
		} else {
			p.Warn = []string{"The new certificates may come from a new authority: members with the old and the new one do not trust each other until all have restarted."}
		}
	case f.Engine == "ps":
		p.Then = append(p.Then, "Newer operators have MySQL read them without a restart; older ones restart the pods one by one.")
	default:
		p.Then = append(p.Then, "The authority stays the same. PostgreSQL reads the new certificate while it runs.")
	}
	return p, nil
}
