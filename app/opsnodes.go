package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"
)

// opsnodes.go: "Where everything runs". One column a node with its pods, what they asked of it and may
// use against what it has, and what stands out in the layout. The sums are the scheduler's own
// (k8snodes.go), so the page and Kubernetes States cannot differ.

type opsNodesView struct {
	Nodes []opsNodeCol  `json:"nodes"`
	Note  string        `json:"note"` // the notes as text, one a line
	Notes []opsNodeNote `json:"notes"`
}

// opsNodeNote is something about the layout that is seen without a rule once it is drawn.
type opsNodeNote struct {
	Kind string   `json:"kind"` // node | together | primary-proxy | anti-affinity | no-node | one-node
	Tone string   `json:"tone"` // bad | warn | none
	Text string   `json:"text"`
	Objs []opsRef `json:"objs"`
	Cite *opsCite `json:"cite,omitempty"`
}

func init() {
	opsRoutes = append(opsRoutes,
		apiRoute{Method: "GET", Path: "/api/opsummary/nodes", Group: gOpSum, Handler: m((*App).handleOpsNodes),
			Summary: "Where everything runs: each node with its pods, what is asked of its memory and CPU against what it has, and what stands out: ?src=, ?cluster=."})
}

func (a *App) handleOpsNodes(w http.ResponseWriter, r *http.Request) {
	c, ok := a.opsFor(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, opsNodesViewOf(c, c.opsPick(r)))
}

func opsNodesOf(c *opsCase, pick string) (cols []opsNodeCol, note string) {
	v := opsNodesViewOf(c, pick)
	return v.Nodes, v.Note
}

func opsNodesViewOf(c *opsCase, pick string) *opsNodesView {
	return opsMemo(c, "nodes/"+pick, func() *opsNodesView {
		v := &opsNodesView{Nodes: opsNodeCols(c, pick), Notes: opsNodeNotes(c, pick)}
		lines := make([]string, 0, len(v.Notes))
		for _, n := range v.Notes {
			lines = append(lines, n.Text)
		}
		v.Note = strings.Join(lines, "\n")
		return v
	})
}

// ---------------------------------------------------------------- the columns

func opsNodeCols(c *opsCase, pick string) []opsNodeCol {
	m := c.Moment
	pl := m.placement()
	out := []opsNodeCol{}
	at := map[string]int{}
	for _, n := range pl.nodes {
		col := opsNodeCol{Name: n.name, Short: n.short, Obj: c.byUID[n.uid].Ref(), Ready: n.ready, State: "Ready", Tone: "good", Pods: []opsNodePod{},
			MemHas: n.alloc.Mem, MemAsk: n.req.Mem, MemLimit: n.lim.Mem, CPUHas: n.alloc.CPU, CPUAsk: n.req.CPU, CPULimit: n.lim.CPU,
			Machine: len(pl.nodes) > 1 && strings.HasPrefix(n.name, "k3d-")}
		notes := []string{}
		if n.cordoned {
			col.State, col.Tone = "Cordoned", "warn"
			notes = append(notes, "cordoned: it takes no new pods")
		}
		if len(n.pressure) > 0 {
			col.Tone = "bad"
			notes = append(notes, joinAnd(n.pressure))
		}
		if !n.ready {
			col.State, col.Tone = "Not ready", "bad"
			notes = append([]string{"not ready"}, notes...)
		}
		col.Note = strings.Join(notes, ", ")
		at[n.name] = len(out)
		out = append(out, col)
	}
	un := opsNodeCol{State: "No node", Tone: "warn", Note: "waiting for a node", Pods: []opsNodePod{}}
	for _, p := range pl.pods {
		col := &un
		if p.node != "" {
			i, ok := at[p.node]
			if !ok { // the capture has the pod and not its node
				i = len(out)
				at[p.node] = i
				out = append(out, opsNodeCol{Name: p.node, Short: p.node, State: "Not in the capture", Tone: "none", Note: "the node is not in the capture: only its pods are known", Pods: []opsNodePod{}})
			}
			col = &out[i]
			if pl.nodeAt[p.node] == nil && !p.done {
				col.MemAsk, col.CPUAsk, col.MemLimit, col.CPULimit = col.MemAsk+p.req.Mem, col.CPUAsk+p.req.CPU, col.MemLimit+p.lim.Mem, col.CPULimit+p.lim.CPU
			}
		} else if p.done {
			continue // it never ran anywhere
		}
		o := c.byUID[p.uid]
		if o == nil {
			continue
		}
		if p.lim.Mem == 0 && !p.done {
			col.NoLimit++
		}
		if p.node == "" {
			col.MemAsk, col.CPUAsk = col.MemAsk+p.req.Mem, col.CPUAsk+p.req.CPU
		}
		if !opsIn(c.ClusterOf(o.Ref()), pick) {
			col.Others++
			continue
		}
		col.Pods = append(col.Pods, opsNodePodOf(c, p, o))
	}
	order := map[string]int{"primary": 0, "writer": 0, "replica": 1, "secondary": 1, "member": 1, "arbiter": 2, "mongos": 3, "proxy": 3, "operator": 5, "backup": 6, "restore": 6}
	if un.Others > 0 || len(un.Pods) > 0 {
		out = append(out, un)
	}
	for i := range out {
		pods := out[i].Pods
		sort.SliceStable(pods, func(a, b int) bool {
			x, y := pods[a], pods[b]
			if x.System != y.System {
				return !x.System
			}
			if (x.Tone == "done") != (y.Tone == "done") {
				return x.Tone != "done"
			}
			rx, ry := 4, 4
			if n, ok := order[x.Role]; ok {
				rx = n
			}
			if n, ok := order[y.Role]; ok {
				ry = n
			}
			if rx != ry {
				return rx < ry
			}
			return x.Obj.NS+"/"+x.Obj.Name < y.Obj.NS+"/"+y.Obj.Name
		})
	}
	return out
}

func opsNodePodOf(c *opsCase, p *k8sPodLoad, o *opsObj) opsNodePod {
	r := opsNodePod{Obj: *o.Ref(), System: k8sSystemNS(o.Metadata.Namespace) || isSystemNamespace(o.Metadata.Namespace), Part: opsPartOf(c, o), Role: opsPodRole(c, o)}
	if !p.done {
		r.MemAsk, r.MemLimit, r.CPUAsk, r.CPULimit = p.req.Mem, p.lim.Mem, p.req.CPU, p.lim.CPU
	}
	r.Tone, r.State = opsPodTone(c, p, o)
	if d := opsDBWord(c, o); d != nil && r.Tone == "good" { // ready to Kubernetes, and the database says otherwise
		r.Tone, r.State = d.Tone, r.State+", database: "+d.State
		if r.Role == "writer" || r.Role == "primary" && d.Tone == "bad" {
			r.Role = "member"
		}
	}
	if p.node == "" && !p.done {
		r.Why = k8sFitWhy(c.Moment, p)
		r.State = "No node" + whyColon(r.Why)
		if len(c.Kind("Node")) == 0 {
			r.Why, r.State = "", "No node"
		}
	}
	return r
}

// opsDBWord is what the database says of a pod that is not well, nil when it is well or nothing is known.
func opsDBWord(c *opsCase, o *opsObj) *opsMember {
	return opsMemo(c, "dbwords", func() map[string]*opsMember {
		out := map[string]*opsMember{}
		for _, v := range c.DB() {
			ns := ""
			if cl := c.Cluster(v.Cluster); cl != nil {
				ns = cl.NS
			}
			for i := range v.Members {
				if x := &v.Members[i]; x.State != "" && (x.Tone == "bad" || x.Tone == "warn") {
					name := x.Name
					if x.Obj != nil && x.Obj.Kind == "Pod" {
						ns, name = x.Obj.NS, x.Obj.Name
					}
					out[ns+"/"+name] = x
				}
			}
		}
		return out
	})[o.Metadata.Namespace+"/"+o.Metadata.Name]
}

// opsPodTone: how a pod stood at the capture. A restart that is long over does not count against it.
func opsPodTone(c *opsCase, p *k8sPodLoad, o *opsObj) (tone, state string) {
	job := false
	for _, r := range o.Metadata.OwnerReferences {
		job = job || r.Kind == "Job"
	}
	reason := o.Str("status.reason")
	switch p.phase {
	case "Succeeded":
		return "done", "Finished"
	case "Failed":
		if reason == "" {
			reason = opsEndReason(o)
		}
		state = "Failed" + map[bool]string{true: " (" + reason + ")"}[reason != ""]
		if job {
			return "done", state
		}
		return "bad", state
	}
	if p.gone {
		return "warn", "Being deleted"
	}
	if p.node == "" {
		return "bad", "No node"
	}
	ready, total, restarts, last := 0, 0, 0, int64(0)
	bad, wait := "", ""
	for _, kind := range []string{"initContainerStatuses", "containerStatuses"} {
		for _, st := range opsList(o.Get("status." + kind)) {
			name := opsText1(st["name"])
			if kind == "containerStatuses" {
				total++
				if opsText1(st["ready"]) == "true" {
					ready++
				}
				if n, ok := st["restartCount"].(json.Number); ok {
					i, _ := n.Int64()
					restarts += int(i)
				}
				last = max(last, opsMS(opsText1(opsAt(st, "lastState.terminated.finishedAt"))))
			}
			if w := opsText1(opsAt(st, "state.waiting.reason")); w != "" {
				if k3dBadWaitReasons[w] || strings.HasPrefix(w, "Err") {
					bad = firstNonEmpty(bad, w+" ("+name+")")
				} else {
					wait = firstNonEmpty(wait, map[string]string{"PodInitializing": "Starting", "ContainerCreating": "Starting"}[w], w)
				}
			}
			if code := opsText1(opsAt(st, "state.terminated.exitCode")); code != "" && code != "0" {
				bad = firstNonEmpty(bad, orDefault(opsText1(opsAt(st, "state.terminated.reason")), "Ended")+" ("+name+")")
			}
		}
	}
	again := ""
	if restarts > 0 {
		again = fmt.Sprintf(", restarted %d %s", restarts, plural(restarts, "time", "times"))
	}
	switch {
	case bad != "":
		return "bad", bad + again
	case p.phase == "Pending":
		if what := opsStuckMount(c, o); what != "" {
			return "bad", what
		}
		return "warn", orDefault(wait, "Starting") + again
	case p.phase == "Unknown":
		return "bad", "Unknown: its node does not answer"
	case total > 0 && ready < total:
		return "warn", fmt.Sprintf("%d of %d containers ready%s", ready, total, again)
	case !p.ready:
		return "warn", "Not ready" + again
	case restarts > 0 && last > 0 && c.At.UnixMilli()-last < time.Hour.Milliseconds():
		return "warn", "Ready" + again
	}
	return "good", "Ready" + again
}

// podJob is the Job that a pod is of, nil for none.
func (c *opsCase) podJob(o *opsObj) *opsObj {
	for _, r := range o.Metadata.OwnerReferences {
		if r.Kind == "Job" {
			return c.Obj("Job", o.Metadata.Namespace, r.Name)
		}
	}
	return nil
}

// opsStuckMount says what a pod that has its node still waits for, when the last word on it is that a
// volume could not be mounted.
func opsStuckMount(c *opsCase, o *opsObj) string {
	for _, e := range c.Events(o) { // newest first
		switch e.Reason {
		case "Pulling", "Pulled", "Created", "Started":
			return ""
		case "FailedMount", "FailedAttachVolume", "FailedMapVolume":
			if m := whyMissingRe.FindStringSubmatch(e.Message); m != nil {
				return "Waits for " + whyDataKind(m[1]) + " " + m[2]
			}
			return "Cannot mount a volume"
		}
	}
	return ""
}

func opsEndReason(o *opsObj) string {
	for _, st := range opsList(o.Get("status.containerStatuses")) {
		if r := opsText1(opsAt(st, "state.terminated.reason")); r != "" && r != "Completed" {
			return r
		}
	}
	return ""
}

// opsPartOf is the workload a pod belongs to.
func opsPartOf(c *opsCase, o *opsObj) string {
	if w := k8sWorkloadOf(c.Moment, o.k3dRawItem); w != nil {
		return w.Metadata.Name
	}
	for _, r := range o.Metadata.OwnerReferences {
		if r.Kind != "Node" {
			return r.Name
		}
	}
	return ""
}

func opsPodRole(c *opsCase, o *opsObj) string {
	if r, ok := k8sRolesOf(c.Moment)[k8sUID(o.k3dRawItem)]; ok {
		if r.Writer && r.Role != "primary" {
			return "writer"
		}
		return r.Role
	}
	for _, ct := range opsList(o.Get("spec.containers")) {
		img, _, _ := strings.Cut(opsText1(ct["image"]), "@")
		repo, _ := splitImage(img)
		for _, im := range opsRBACImages {
			if strings.HasSuffix(repo, im.part) && len(o.Metadata.OwnerReferences) > 0 && o.Metadata.OwnerReferences[0].Kind == "ReplicaSet" {
				return "operator"
			}
		}
	}
	l := o.Metadata.Labels
	if n := l["app.kubernetes.io/name"]; l[compLabel] == "proxy" || n == "haproxy" || n == "mysql-router" || n == "router" { // Percona Server's operator from 1.0 on
		return "proxy"
	}
	for k := range l {
		if strings.HasPrefix(k, pgoLabel+"pgbackrest") { // its repository host and its jobs; the value can be empty
			return "backup"
		}
	}
	for _, up := range c.To(c.podJob(o), edgeMadeBy) {
		if strings.HasSuffix(strings.ToLower(up.Kind), "restore") {
			return "restore"
		}
		return "backup"
	}
	if strings.Contains(l[compLabel], "backup") || l["percona.com/backup-name"] != "" || strings.HasPrefix(o.Metadata.Name, "xb-") {
		return "backup"
	}
	return ""
}

// ---------------------------------------------------------------- what stands out

func opsNodeNotes(c *opsCase, pick string) []opsNodeNote {
	m := c.Moment
	pl := m.placement()
	out := []opsNodeNote{}
	ref := func(p *k8sPodLoad) opsRef { return *c.byUID[p.uid].Ref() }
	add := func(kind, tone, text string, objs ...opsRef) {
		out = append(out, opsNodeNote{Kind: kind, Tone: tone, Text: text, Objs: opsSome(objs)})
	}
	name := func(node string) string {
		if n := pl.nodeAt[node]; n != nil {
			return n.short
		}
		return node
	}
	for _, n := range pl.nodes {
		o := c.byUID[n.uid]
		if !n.ready {
			ct := c.Cite(o, "status.conditions[type=Ready].status", "The node is not ready")
			add("node", "bad", "Node "+n.short+" is not ready. What runs there does not answer, or cannot be known.", *o.Ref())
			out[len(out)-1].Cite = &ct
		}
		if len(n.pressure) > 0 {
			ct := c.Cite(o, "status.conditions", "Its conditions")
			add("node", "bad", "Node "+n.short+" is "+joinAnd(n.pressure)+". It may throw pods out.", *o.Ref())
			out[len(out)-1].Cite = &ct
		}
		if n.cordoned {
			ct := c.Cite(o, "spec.unschedulable", "The node is cordoned")
			add("node", "warn", "Node "+n.short+" is cordoned: it takes no new pods.", *o.Ref())
			out[len(out)-1].Cite = &ct
		}
	}
	for _, p := range pl.pods {
		if p.node != "" || p.done || !opsIn(c.ClusterOf(c.byUID[p.uid].Ref()), pick) {
			continue
		}
		why := ""
		if len(pl.nodes) > 0 {
			why = k8sFitWhy(m, p)
		}
		add("no-node", "bad", "Pod "+p.it.Metadata.Name+" has no node"+whyColon(why)+".", ref(p))
	}
	var alone []string
	for _, cr := range k8sCrews(m) {
		if cr.system || len(cr.pods) == 0 || !opsIn(c.ClusterOf(c.byUID[cr.pods[0].uid].Ref()), pick) {
			continue
		}
		on := map[string][]*k8sPodLoad{}
		placed := 0
		for _, p := range cr.pods {
			if p.node != "" {
				on[p.node] = append(on[p.node], p)
				placed++
			}
		}
		if len(on) == 1 && placed > 1 {
			for node, pods := range on {
				if len(pl.nodes) == 1 {
					alone = append(alone, cr.name)
					break
				}
				refs := []opsRef{}
				for _, p := range pods {
					refs = append(refs, ref(p))
				}
				noun := map[bool]string{true: "member", false: "pod"}[cr.data]
				add("together", "warn", "Every "+noun+" of "+cr.name+" that has a node is on "+name(node)+". Losing it takes them all.", refs...)
				if placed == len(cr.pods) {
					out[len(out)-1].Text = "Every " + noun + " of " + cr.name + " is on " + name(node) + ". Losing it takes them all."
				}
			}
		} else if len(pl.nodes) > 1 {
			opsAntiAffinity(c, cr, name, add)
		}
	}
	if len(alone) > 0 {
		add("one-node", "none", "This cluster has one node, so "+joinAnd(alone)+" "+plural(len(alone), "runs", "run")+" on it whole. Losing it takes everything.")
	}
	opsPrimaryProxy(c, pick, name, add)
	return out
}

// opsAntiAffinity notes pods that ask to be kept apart and are not. A required rule is kept by the
// scheduler; a preferred one gives way when there is no room.
func opsAntiAffinity(c *opsCase, cr *k8sCrew, name func(string) string, add func(kind, tone, text string, objs ...opsRef)) {
	pl := c.Moment.placement()
	met := map[string][]opsRef{} // the shared place → the pods there
	key := ""
	for _, p := range cr.pods {
		var s struct {
			Affinity struct {
				PodAntiAffinity struct {
					Required  []k8sPodTerm `json:"requiredDuringSchedulingIgnoredDuringExecution"`
					Preferred []struct {
						Term k8sPodTerm `json:"podAffinityTerm"`
					} `json:"preferredDuringSchedulingIgnoredDuringExecution"`
				} `json:"podAntiAffinity"`
			} `json:"affinity"`
		}
		json.Unmarshal(p.it.Spec, &s)
		terms := s.Affinity.PodAntiAffinity.Required
		for _, w := range s.Affinity.PodAntiAffinity.Preferred {
			terms = append(terms, w.Term)
		}
		n := pl.nodeAt[p.node]
		if n == nil {
			continue
		}
		for _, t := range terms {
			place := n.labels[t.TopologyKey]
			if place == "" {
				continue
			}
			for _, q := range cr.pods {
				o := pl.nodeAt[q.node]
				if q == p || o == nil || o.labels[t.TopologyKey] != place || !pl.wants(&t, p.it.Metadata.Namespace, q.it) {
					continue
				}
				r := *c.byUID[p.uid].Ref()
				if !slices.Contains(met[place], r) {
					met[place] = append(met[place], r)
				}
				key = t.TopologyKey
			}
		}
	}
	places := make([]string, 0, len(met))
	for k := range met {
		places = append(places, k)
	}
	sort.Strings(places)
	for _, k := range places {
		var pods []string
		for _, r := range met[k] {
			pods = append(pods, r.Name)
		}
		where := name(k)
		if key != "kubernetes.io/hostname" {
			where = k + " (" + key + ")"
		}
		add("anti-affinity", "warn", joinAnd(pods)+" ask to be kept apart and are "+map[bool]string{true: "both", false: "all"}[len(pods) == 2]+" on "+where+": their anti-affinity is not met.", met[k]...)
	}
}

// opsPrimaryProxy notes a node that holds the member that takes the writes and every proxy in front of it.
func opsPrimaryProxy(c *opsCase, pick string, name func(string) string, add func(kind, tone, text string, objs ...opsRef)) {
	pl := c.Moment.placement()
	if len(pl.nodes) < 2 {
		return
	}
	type side struct{ first, proxies []*k8sPodLoad }
	at := map[string]*side{}
	var ids []string
	for _, p := range pl.pods {
		o := c.byUID[p.uid]
		id := c.ClusterOf(o.Ref())
		if p.done || p.node == "" || id == "" || !opsIn(id, pick) {
			continue
		}
		s := at[id]
		if s == nil {
			s = &side{}
			at[id] = s
			ids = append(ids, id)
		}
		switch opsPodRole(c, o) {
		case "primary", "writer":
			s.first = append(s.first, p)
		case "proxy", "mongos":
			s.proxies = append(s.proxies, p)
		}
	}
	for _, id := range ids {
		s := at[id]
		for _, w := range s.first {
			var here []*k8sPodLoad
			for _, p := range s.proxies {
				if p.node == w.node {
					here = append(here, p)
				}
			}
			if len(here) == 0 {
				continue
			}
			refs, names := []opsRef{*c.byUID[w.uid].Ref()}, []string{}
			for _, p := range here {
				refs, names = append(refs, *c.byUID[p.uid].Ref()), append(names, p.it.Metadata.Name)
			}
			text := "Node " + name(w.node) + " holds " + w.it.Metadata.Name + ", which takes the writes, and " + plural(len(here), "proxy ", "proxies ") + joinAnd(names) + "."
			if len(here) == len(s.proxies) {
				add("primary-proxy", "warn", text+" There is no other proxy, so losing the node takes both ways in.", refs...)
			} else {
				add("primary-proxy", "none", text+fmt.Sprintf(" %d more %s elsewhere.", len(s.proxies)-len(here), plural(len(s.proxies)-len(here), "proxy is", "proxies are")), refs...)
			}
		}
	}
}
