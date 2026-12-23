package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// k8swhy_sched.go: a pod that no node can take. The scheduler's message says how many nodes
// each reason ruled out but not which ones, so the same tests are run here on the nodes.

// What rules a node out. The words are ours; the scheduler's differ by version.
const (
	schedCordoned = "cordoned"
	schedNotReady = "notready"
	schedName     = "name"
	schedTaint    = "taint"
	schedLabels   = "labels"
	schedPorts    = "ports"
	schedResource = "resource"
	schedPods     = "pods"
	schedVolume   = "volume"
	schedNoVolume = "novolume"
	schedVolMax   = "volmax"
	schedSpread   = "spread"
	schedAnti     = "anti"
	schedNear     = "near"
	schedOther    = "other"
)

type k8sSchedReason struct {
	N    int
	Kind string
	Arg  string // the resource, or the taint
	Text string // as the scheduler wrote it
}

// k8sSchedMsg is a FailedScheduling message taken apart.
type k8sSchedMsg struct {
	Known       bool // it had the shape "0/3 nodes are available: …"
	Free, Total int
	Reasons     []k8sSchedReason
	Pod         string // a reason about the pod itself, before any node was tried
}

var (
	schedHeadRe  = regexp.MustCompile(`(\d+)/(\d+) nodes? (?:are|is) available:?\s*`)
	schedPartRe  = regexp.MustCompile(`(?:^|[,.]\s+)(\d+) [A-Za-z]`)
	schedTaintRe = regexp.MustCompile(`\{([^}]*)\}`)
	schedClaimRe = regexp.MustCompile(`persistentvolumeclaim "([^"]+)" (not found|is being deleted)`)
)

// k8sParseSched reads the scheduler's message, whichever version wrote it.
func k8sParseSched(msg string) k8sSchedMsg {
	var out k8sSchedMsg
	msg = strings.TrimSpace(msg)
	if strings.HasPrefix(msg, "no nodes available") {
		out.Known = true
		return out
	}
	loc := schedHeadRe.FindStringSubmatchIndex(msg)
	if loc == nil {
		out.Pod = msg
		return out
	}
	out.Known = true
	out.Free, _ = strconv.Atoi(msg[loc[2]:loc[3]])
	out.Total, _ = strconv.Atoi(msg[loc[4]:loc[5]])
	rest := msg[loc[1]:]
	// What evicting others would give says nothing about why the pod does not fit.
	if i := strings.Index(rest, "preemption:"); i >= 0 {
		rest = rest[:i]
	}
	rest = strings.TrimSpace(rest)
	parts := schedPartRe.FindAllStringSubmatchIndex(rest, -1)
	if len(parts) == 0 {
		out.Pod = strings.TrimSuffix(rest, ".")
		return out
	}
	for i, p := range parts {
		end := len(rest)
		if i+1 < len(parts) {
			end = parts[i+1][0]
		}
		n, _ := strconv.Atoi(rest[p[2]:p[3]])
		text := strings.TrimRight(strings.TrimSpace(rest[p[3]:end]), ".,")
		kind, arg := whySchedKind(text)
		out.Reasons = append(out.Reasons, k8sSchedReason{N: n, Kind: kind, Arg: arg, Text: text})
	}
	return out
}

func whyHas(s string, any ...string) bool {
	for _, x := range any {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}

func whySchedKind(text string) (kind, arg string) {
	t := strings.ToLower(text)
	switch {
	case whyHas(t, "unschedulable"):
		return schedCordoned, ""
	case whyHas(t, "taint"):
		if m := schedTaintRe.FindStringSubmatch(text); m != nil {
			k, v, _ := strings.Cut(m[1], ":")
			if v = strings.TrimSpace(v); v != "" {
				k += "=" + v
			}
			if whyLostTaint(k) {
				return schedNotReady, k
			}
			return schedTaint, k
		}
		return schedTaint, ""
	case strings.HasPrefix(t, "insufficient "):
		return schedResource, strings.TrimRight(strings.Fields(text)[1], ".,")
	case whyHas(t, "too many pods"):
		return schedPods, ""
	case whyHas(t, "were not ready", "were unreachable"):
		return schedNotReady, ""
	case whyHas(t, "requested node name", "requested hostname"):
		return schedName, ""
	case whyHas(t, "free ports"):
		return schedPorts, ""
	case whyHas(t, "volume node affinity", "persistentvolume's node affinity", "volume zone"):
		return schedVolume, ""
	case whyHas(t, "max volume count"):
		return schedVolMax, ""
	case whyHas(t, "find available persistent volumes", "enough free storage", "non-existent pv", "no available disk", "disk conflict"):
		return schedNoVolume, ""
	case whyHas(t, "topology spread"):
		return schedSpread, ""
	case whyHas(t, "anti-affinity"):
		return schedAnti, ""
	case whyHas(t, "pod affinity"):
		return schedNear, ""
	case whyHas(t, "node affinity", "node selector", "nodeselector"):
		return schedLabels, ""
	}
	return schedOther, ""
}

func whyLostTaint(key string) bool {
	return strings.HasPrefix(key, "node.kubernetes.io/not-ready") || strings.HasPrefix(key, "node.kubernetes.io/unreachable")
}

// whySchedPhrase finishes "Of 3 nodes, …" for one reason.
func whySchedPhrase(r k8sSchedReason) string {
	is := func(one, many string) string { return whyCount(r.N, one, many) }
	switch r.Kind {
	case schedCordoned:
		return is("is cordoned", "are cordoned")
	case schedNotReady:
		return is("is not ready", "are not ready")
	case schedName:
		return is("is not the node it names", "are not the node it names")
	case schedTaint:
		if r.Arg != "" {
			return is("has", "have") + " the taint " + r.Arg + ", which it does not tolerate"
		}
		return is("has", "have") + " a taint it does not tolerate"
	case schedLabels:
		return is("does not have", "do not have") + " the labels it asks for"
	case schedPorts:
		return is("already uses", "already use") + " the port it needs"
	case schedPods:
		return is("runs as many pods as it may", "run as many pods as they may")
	case schedVolume:
		return fmt.Sprintf("%d cannot reach its volume", r.N)
	case schedNoVolume:
		return is("has", "have") + " no volume for its claim"
	case schedVolMax:
		return is("has as many volumes attached as it may", "have as many volumes attached as they may")
	case schedSpread:
		return fmt.Sprintf("%d would break its rule for spreading pods", r.N)
	case schedAnti:
		return is("already runs", "already run") + " a pod it must not share a node with"
	case schedNear:
		return is("runs", "run") + " none of the pods it must be near"
	}
	return fmt.Sprintf("%d for another reason (%s)", r.N, strings.TrimSpace(strings.TrimPrefix(r.Text, "node(s)")))
}

// whySchedPhrases joins resources with the same count: "3 have too little free CPU and memory".
func whySchedPhrases(rs []k8sSchedReason) []string {
	var out []string
	for i := 0; i < len(rs); i++ {
		if rs[i].Kind != schedResource {
			out = append(out, whySchedPhrase(rs[i]))
			continue
		}
		names := []string{whyResource(rs[i].Arg)}
		for i+1 < len(rs) && rs[i+1].Kind == schedResource && rs[i+1].N == rs[i].N {
			i++
			names = append(names, whyResource(rs[i].Arg))
		}
		out = append(out, whyCount(rs[i].N, "has", "have")+" too little free "+whyList(names, 4))
	}
	return out
}

// ---------------------------------------------------------------- the nodes

type whyTaint struct{ Key, Value, Effect, TimeAdded string }

func (t whyTaint) String() string {
	if t.Value != "" {
		return t.Key + "=" + t.Value
	}
	return t.Key
}

type whyNode struct {
	it     *k3dRawItem
	name   string
	cordon bool
	taints []whyTaint
	ready  whyCond
	conds  []whyCond
	alloc  map[string]int64
	used   map[string]int64 // asked for by the pods on it
	pods   []*whyPod        // that still run
	apart  []*whyPod        // of those, the ones that keep others off their node
}

func (n *whyNode) isReady() bool { return n.ready.Status == "True" }

// lost says that the node reports trouble; a node with no status at all is not judged.
func (n *whyNode) lost() bool { return n.ready.Status != "" && !n.isReady() }

func (n *whyNode) free(res string) int64 { return whyMax(0, n.alloc[res]-n.used[res]) }

// allNodes decodes the nodes once and adds up what the pods on each ask for.
func (w *k8sWhyer) allNodes() []*whyNode {
	if w.nodes != nil {
		return w.nodes
	}
	by := map[string]*whyNode{}
	w.nodes = []*whyNode{}
	for _, it := range w.m.ofKind("Node") {
		var spec struct {
			Unschedulable bool
			Taints        []whyTaint
		}
		json.Unmarshal(it.Spec, &spec)
		var st struct{ Allocatable map[string]string }
		json.Unmarshal(it.Status, &st)
		n := &whyNode{it: it, name: it.Metadata.Name, cordon: spec.Unschedulable, taints: spec.Taints,
			conds: whyConditions(it), alloc: map[string]int64{}, used: map[string]int64{}}
		n.ready, _ = whyCondition(n.conds, "Ready")
		for k, v := range st.Allocatable {
			n.alloc[k] = whyQty(k, v)
		}
		by[n.name] = n
		w.nodes = append(w.nodes, n)
	}
	sort.Slice(w.nodes, func(i, j int) bool { return whyNameLess(w.nodes[i].name, w.nodes[j].name) })
	for _, it := range w.m.ofKind("Pod") {
		p := w.podOf(it)
		n := by[p.spec.NodeName]
		if n == nil || p.st.Phase == "Succeeded" || p.st.Phase == "Failed" {
			continue
		}
		n.pods = append(n.pods, p)
		if len(p.spec.Affinity.PodAntiAffinity.Required) > 0 {
			n.apart = append(n.apart, p)
		}
		for k, v := range p.asks() {
			n.used[k] += v
		}
	}
	return w.nodes
}

func (w *k8sWhyer) nodeOf(name string) *whyNode {
	if name != "" {
		for _, n := range w.allNodes() {
			if n.name == name {
				return n
			}
		}
	}
	return nil
}

type whyReq struct {
	Key      string
	Operator string
	Values   []string
}

func (r whyReq) matches(labels map[string]string) bool {
	v, ok := labels[r.Key]
	in := false
	for _, x := range r.Values {
		in = in || x == v
	}
	switch r.Operator {
	case "In":
		return ok && in
	case "NotIn":
		return !ok || !in
	case "Exists":
		return ok
	case "DoesNotExist":
		return !ok
	case "Gt", "Lt":
		if len(r.Values) == 0 {
			return false
		}
		a, e1 := strconv.ParseInt(v, 10, 64)
		b, e2 := strconv.ParseInt(r.Values[0], 10, 64)
		return e1 == nil && e2 == nil && ((r.Operator == "Gt" && a > b) || (r.Operator == "Lt" && a < b))
	}
	return true
}

func (r whyReq) String() string {
	vals := strings.Join(r.Values, " or ")
	switch r.Operator {
	case "In":
		return r.Key + "=" + vals
	case "NotIn":
		return r.Key + " other than " + vals
	case "Gt":
		return r.Key + " above " + vals
	case "Lt":
		return r.Key + " below " + vals
	}
	return r.Key
}

type whyNodeTerm struct{ MatchExpressions, MatchFields []whyReq }

// misses lists what a node lacks for one term; none means that it matches.
func (t whyNodeTerm) misses(n *whyNode) []string {
	var out []string
	for _, r := range t.MatchExpressions {
		if !r.matches(n.it.Metadata.Labels) {
			out = append(out, r.String())
		}
	}
	for _, r := range t.MatchFields {
		if !r.matches(map[string]string{"metadata.name": n.name}) {
			out = append(out, r.String())
		}
	}
	return out
}

// whyTermsMiss is what stops a node from matching any of the terms: the shortest list.
func whyTermsMiss(terms []whyNodeTerm, n *whyNode) []string {
	var best []string
	for i, t := range terms {
		miss := t.misses(n)
		if len(miss) == 0 {
			return nil
		}
		if i == 0 || len(miss) < len(best) {
			best = miss
		}
	}
	return best
}

func whyVolumeTerms(pv *k3dRawItem) []whyNodeTerm {
	return k8sRemember(pv, "whyterms", func() []whyNodeTerm {
		var s struct {
			NodeAffinity struct {
				Required struct{ NodeSelectorTerms []whyNodeTerm }
			}
		}
		json.Unmarshal(pv.Spec, &s)
		return s.NodeAffinity.Required.NodeSelectorTerms
	})
}

type whyPodTerm struct {
	LabelSelector     *k8sSelector
	Namespaces        []string
	NamespaceSelector *k8sSelector
	TopologyKey       string
}

// covers says whether the rule, held by a pod of namespace ns, is about the other pod.
func (t whyPodTerm) covers(ns string, other *whyPod) bool {
	if t.LabelSelector == nil || !t.LabelSelector.matches(other.it.Metadata.Labels) {
		return false
	}
	if t.NamespaceSelector != nil {
		return true // namespaces are not on the board, so their labels are not known
	}
	if len(t.Namespaces) == 0 {
		return other.ns == ns
	}
	for _, n := range t.Namespaces {
		if n == other.ns {
			return true
		}
	}
	return false
}

func (p *whyPod) tolerates(t whyTaint) bool {
	for _, o := range p.spec.Tolerations {
		if (o.Effect == "" || o.Effect == t.Effect) && (o.Key == "" || o.Key == t.Key) &&
			(o.Operator == "Exists" || (o.Key != "" && o.Value == t.Value)) {
			return true
		}
	}
	return false
}

type whyBlock struct{ Kind, Arg, Text string }

// nodeBlocks runs the scheduler's tests on one node, in the scheduler's order. Empty means that
// nothing found here stops the pod.
func (w *k8sWhyer) nodeBlocks(p *whyPod, n *whyNode) []whyBlock {
	var out []whyBlock
	add := func(kind, arg, text string) { out = append(out, whyBlock{kind, arg, text}) }
	if n.cordon && !p.tolerates(whyTaint{Key: "node.kubernetes.io/unschedulable", Effect: "NoSchedule"}) {
		add(schedCordoned, "", "it is cordoned")
	}
	if n.lost() {
		add(schedNotReady, "", "it is not ready")
	}
	for _, t := range n.taints {
		if (t.Effect == "NoSchedule" || t.Effect == "NoExecute") && t.Key != "node.kubernetes.io/unschedulable" && !whyLostTaint(t.Key) && !p.tolerates(t) {
			add(schedTaint, t.String(), "it has the taint "+t.String())
		}
	}
	var miss []string
	for _, k := range whySortedKeys(p.spec.NodeSelector) {
		if v, ok := n.it.Metadata.Labels[k]; !ok || v != p.spec.NodeSelector[k] {
			miss = append(miss, k+"="+p.spec.NodeSelector[k])
		}
	}
	miss = append(miss, whyTermsMiss(p.spec.Affinity.NodeAffinity.Required.NodeSelectorTerms, n)...)
	if len(miss) > 0 {
		add(schedLabels, strings.Join(miss, ", "), "it has no label "+whyList(miss, 3))
	}
	ports := p.hostPorts()
	for _, q := range n.pods {
		for port := range q.hostPorts() {
			if ports[port] {
				add(schedPorts, "", fmt.Sprintf("%s already uses port %d", q.name, port))
			}
		}
	}
	if limit := n.alloc["pods"]; limit > 0 && int64(len(n.pods)) >= limit {
		add(schedPods, "", fmt.Sprintf("it runs %d pods, as many as it may", len(n.pods)))
	}
	asks := p.asks()
	for _, res := range whySortedKeys(asks) {
		if asks[res] > n.free(res) {
			add(schedResource, res, whyAmount(res, n.free(res))+" free, "+whyAmount(res, asks[res])+" asked for")
		}
	}
	for _, claim := range w.related(p.uid, edgeMounts, "PersistentVolumeClaim", false) {
		for _, pv := range w.related(k8sUID(claim), edgeMounts, "PersistentVolume", false) {
			if whyTermsMiss(whyVolumeTerms(pv), n) != nil {
				add(schedVolume, claim.Metadata.Name, "the volume of claim "+claim.Metadata.Name+" is not here")
			}
		}
	}
	for _, t := range p.spec.Affinity.PodAntiAffinity.Required {
		if q := w.inDomain(p, t, n); q != nil {
			add(schedAnti, q.name, "it already runs "+q.name+", and the pod must not share a node with it")
			return out
		}
	}
	for _, m := range w.allNodes() {
		for _, q := range m.apart {
			for _, t := range q.spec.Affinity.PodAntiAffinity.Required {
				if q != p && whySameDomain(n, m, t.TopologyKey) && t.covers(q.ns, p) {
					add(schedAnti, q.name, "it runs "+q.name+", which does not share its node with this pod")
					return out
				}
			}
		}
	}
	for _, t := range p.spec.Affinity.PodAffinity.Required {
		// The first pod of a group that wants to be together is let through.
		if w.inDomain(p, t, n) == nil && !(t.covers(p.ns, p) && !w.anyCovered(p, t)) {
			add(schedNear, "", "it runs none of the pods this one must be near")
		}
	}
	return out
}

func whySortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func whySameDomain(a, b *whyNode, key string) bool {
	va, oka := a.it.Metadata.Labels[key]
	vb, okb := b.it.Metadata.Labels[key]
	return oka && okb && va == vb
}

// inDomain is a pod the rule covers in the same topology domain as the node.
func (w *k8sWhyer) inDomain(p *whyPod, t whyPodTerm, n *whyNode) *whyPod {
	for _, m := range w.allNodes() {
		if !whySameDomain(n, m, t.TopologyKey) {
			continue
		}
		for _, q := range m.pods {
			if q != p && t.covers(p.ns, q) {
				return q
			}
		}
	}
	return nil
}

func (w *k8sWhyer) anyCovered(p *whyPod, t whyPodTerm) bool {
	for _, n := range w.allNodes() {
		for _, q := range n.pods {
			if q != p && t.covers(p.ns, q) {
				return true
			}
		}
	}
	return false
}

// ---------------------------------------------------------------- the reading

// k8sSchedulerIdle is how long a new pod may wait before "nobody looked at it" is worth saying.
const k8sSchedulerIdle = 30 * time.Second

// podUnplaced reads a pod without a node.
func (w *k8sWhyer) podUnplaced(p *whyPod) *k8sWhy {
	y := &k8sWhy{}
	if n := len(p.spec.SchedulingGates); n > 0 {
		var names []string
		for _, g := range p.spec.SchedulingGates {
			names = append(names, g.Name)
		}
		y.Lead = "It is held back on purpose by the scheduling " + plural(n, "gate ", "gates ") + whyList(names, 3) + "."
		y.fact(toneWarn, "The scheduler does not look at it yet", "Whoever set the "+plural(n, "gate takes it", "gates takes them")+" off when the pod may run", "pod spec.schedulingGates", "")
		y.fix(fixStart, "the "+plural(n, "gate is", "gates are")+" taken off")
		return y
	}
	cond, _ := whyCondition(p.conds, "PodScheduled")
	msg, src := cond.Message, w.src("pod status", cond.At)
	var last *k8sEvent
	tries := 0
	for _, e := range w.eventsOf(p.it) {
		if e.Reason == "FailedScheduling" {
			tries += e.Count
			if last == nil {
				last = &e
			}
		}
	}
	if last != nil {
		msg = orDefault(msg, last.Message)
		last.Count = tries
		src = w.eventSrc(*last)
	}
	y.raw(msg)
	if msg == "" {
		age, _ := w.since(p.it.Metadata.CreationTimestamp)
		if age < k8sSchedulerIdle {
			y.Lead = "It was just made, and the scheduler has not placed it yet."
			return y
		}
		y.Lead = "No scheduler has looked at it yet."
		d := "The cluster's scheduler may not be running"
		if s := p.spec.SchedulerName; s != "" && s != "default-scheduler" {
			d = "It asks for the scheduler " + s + ", which may not be running"
		}
		y.fact(toneWarn, "No attempt to place it is recorded", d, w.src("pod status, made", p.it.Metadata.CreationTimestamp), "")
		y.fix(fixStart, "its scheduler runs")
		return y
	}
	s := k8sParseSched(msg)
	if w.schedClaim(y, p, s, src) {
		return y
	}
	nodes := w.allNodes()
	if s.Known && s.Total == 0 {
		y.Lead = "No node can take it: the cluster has none to offer."
		y.fact(toneBad, "The scheduler found no node", "", src, "")
		y.fix(fixStart, "a node joins the cluster")
		return y
	}
	phrases := whySchedPhrases(s.Reasons)
	text := "The scheduler cannot place it"
	if s.Known {
		text = fmt.Sprintf("Scheduler: %d of %d %s can take it", s.Free, s.Total, plural(s.Total, "node", "nodes"))
	}
	detail := orDefault(whyList(phrases, 6), whyCut(s.Pod, 240))
	y.fact(toneWarn, text, strings.ToUpper(detail[:min(1, len(detail))])+detail[min(1, len(detail)):], src, "")

	blocks := map[*whyNode][]whyBlock{}
	for _, n := range nodes {
		blocks[n] = w.nodeBlocks(p, n)
	}
	if !w.schedVolumeHome(y, p, blocks) {
		y.Lead = w.schedLead(p, s, phrases)
		w.schedFixes(y, p, s, blocks)
	}
	w.schedNodeFacts(y, blocks)
	return y
}

// schedClaim handles the messages about the pod's own claims: the claim's reason is the reason.
func (w *k8sWhyer) schedClaim(y *k8sWhy, p *whyPod, s k8sSchedMsg, src string) bool {
	if m := schedClaimRe.FindStringSubmatch(s.Pod); m != nil {
		c := w.m.find("PersistentVolumeClaim", p.ns, m[1])
		switch {
		case m[2] != "not found":
			y.Lead = "It cannot start because its claim " + m[1] + " is being deleted."
			y.fact(toneBad, "Claim "+m[1]+" is being deleted", "", src, whyUIDOf(c))
			y.fix(fixStart, "a new claim takes the old one's place")
		case c != nil:
			y.Lead = "It waits for the scheduler to try again: claim " + m[1] + " exists now."
			y.fact(toneWarn, "The claim was not there at the last attempt", "", src, k8sUID(c))
		default:
			y.Lead = "It cannot start because claim " + m[1] + " does not exist."
			y.fact(toneBad, "Claim "+m[1]+" does not exist", "The pod names it as a volume", src, "")
			y.fix(fixStart, "a claim named "+m[1]+" is made in namespace "+p.ns)
		}
		return true
	}
	if !strings.Contains(s.Pod, "unbound immediate PersistentVolumeClaim") {
		return false
	}
	y.fact(toneWarn, "The scheduler waits for a claim", "A pod gets a node only when its claims have a volume", src, "")
	for _, c := range w.related(p.uid, edgeMounts, "PersistentVolumeClaim", false) {
		if whyPhase(c) == "Bound" {
			continue
		}
		up := w.why(k8sUID(c))
		if up == nil {
			continue
		}
		y.Lead = "It waits for claim " + c.Metadata.Name + ": " + whyTail(up.Lead) + "."
		y.Body = up.Body
		for _, f := range up.Facts {
			f.To = orDefault(f.To, k8sUID(c))
			y.Facts = append(y.Facts, f)
		}
		y.fix(fixStart, up.Fixes...)
		y.raw(up.Raw...)
		return true
	}
	y.Lead = "It waits for one of its claims to get a volume."
	y.fix(fixStart, "the claim is bound to a volume")
	return true
}

// schedVolumeHome is the commonest case on local volumes: the data is on one node, and that
// node cannot take the pod. Nothing but that node matters then.
func (w *k8sWhyer) schedVolumeHome(y *k8sWhy, p *whyPod, blocks map[*whyNode][]whyBlock) bool {
	for _, claim := range w.related(p.uid, edgeMounts, "PersistentVolumeClaim", false) {
		for _, pv := range w.related(k8sUID(claim), edgeMounts, "PersistentVolume", false) {
			hosts := k8sVolumeNodes(pv)
			if len(hosts) != 1 {
				continue
			}
			home, cname := hosts[0], claim.Metadata.Name
			var n *whyNode
			for _, x := range w.allNodes() {
				if x.name == home || x.it.Metadata.Labels["kubernetes.io/hostname"] == home {
					n = x
				}
			}
			why, fixes := "is no longer in the cluster", []string{"node " + home + " comes back"}
			if n != nil {
				home, fixes = n.name, nil
				bs := blocks[n]
				if len(bs) == 0 {
					continue
				}
				var whys []string
				for _, b := range bs {
					reason, fix := whyHomeBlock(p, home, b)
					whys, fixes = append(whys, reason), append(fixes, fix)
				}
				why = whys[0]
				if len(whys) > 1 {
					fixes = []string{whyList(fixes, 4)}
				}
			}
			y.Lead = "It is Pending because its data lives on " + home + ", which " + why + "."
			y.Body = "Claim " + cname + " is bound to a volume that exists only on that node, so the scheduler may not place the pod anywhere else."
			y.fact(toneWarn, "Claim "+cname+" → volume "+pv.Metadata.Name, "The volume can only be used on "+home, "PersistentVolume "+pv.Metadata.Name+", node affinity", k8sUID(pv))
			if n != nil && n.cordon {
				w.cordonFact(y, n)
			}
			if n != nil && n.lost() {
				w.nodeLostFact(y, n)
			}
			y.fix(fixStart, fixes[0]+". Nothing else works: the volume cannot move")
			return true
		}
	}
	return false
}

// whyHomeBlock finishes "its data lives on X, and X …" and "it would start if …".
func whyHomeBlock(p *whyPod, home string, b whyBlock) (why, fix string) {
	switch b.Kind {
	case schedCordoned:
		return "is cordoned", home + " is uncordoned"
	case schedNotReady:
		return "is not ready", home + " is ready again"
	case schedResource:
		return "has too little free " + whyResource(b.Arg), home + " has " + whyAmount(b.Arg, p.asks()[b.Arg]) + " free"
	case schedTaint:
		return "has the taint " + b.Arg + " that it does not tolerate", "the taint " + b.Arg + " is taken off " + home + " or the pod tolerates it"
	case schedAnti:
		return "already runs " + b.Arg + ", and the two must not share a node", b.Arg + " leaves " + home
	case schedPods:
		return "runs as many pods as it may", "a pod leaves " + home
	case schedPorts:
		return "already uses the port it needs", "the port is free on " + home
	case schedLabels:
		return "has no label " + b.Arg, home + " has the label " + b.Arg
	}
	return "cannot take it", home + " can take it"
}

func (w *k8sWhyer) nodeLostFact(y *k8sWhy, n *whyNode) {
	y.fact(toneBad, n.name+" is not ready", whyCut(n.ready.Message, 200), w.src("node condition Ready", n.ready.At), k8sUID(n.it))
	y.raw(n.ready.Message)
}

// cordonFact says when and by whom a node was cordoned, as far as that is known.
func (w *k8sWhyer) cordonFact(y *k8sWhy, n *whyNode) {
	at, by := w.cordonedBy(n)
	detail := "No new pod is placed on it until it is uncordoned"
	if by != "" {
		detail = "Set by " + by + ". " + detail
	}
	y.fact(toneWarn, n.name+" is cordoned", detail, w.src("node spec.unschedulable", at), k8sUID(n.it))
}

func (w *k8sWhyer) cordonedBy(n *whyNode) (at, by string) {
	for _, t := range n.taints {
		if t.Key == "node.kubernetes.io/unschedulable" {
			at = t.TimeAdded
		}
	}
	for i := len(w.m.Recent) - 1; i >= 0; i-- {
		e := &w.m.Recent[i]
		if e.UID != k8sUID(n.it) || !e.Spec || e.By == "" {
			continue
		}
		for _, c := range e.Changes {
			if strings.Contains(c.Key, "unschedulable") {
				return time.UnixMilli(e.T).UTC().Format(time.RFC3339), e.By
			}
		}
	}
	// Recorded objects keep who wrote and when, not which fields: go by the time.
	for _, mf := range whyManagedFields(n.it) {
		if !strings.HasPrefix(mf.Manager, "kubectl") || at == "" {
			continue
		}
		if d := whyTime(at).Sub(whyTime(mf.Time)); d >= -5*time.Second && d <= 5*time.Second {
			by = mf.Manager
		}
	}
	return at, by
}

// tooLarge lists what the pod asks for more of than any node has at all: then it does not matter
// what else is in the way.
func (w *k8sWhyer) tooLarge(p *whyPod) []string {
	var out []string
	for _, res := range whySortedKeys(p.asks()) {
		large := len(w.allNodes()) == 0
		for _, n := range w.allNodes() {
			large = large || p.asks()[res] <= n.alloc[res]
		}
		if !large {
			out = append(out, whyAmount(res, p.asks()[res]))
		}
	}
	return out
}

func (w *k8sWhyer) schedLead(p *whyPod, s k8sSchedMsg, phrases []string) string {
	if over := w.tooLarge(p); len(over) > 0 {
		return "It asks for " + whyList(over, 4) + ", and no node is that large."
	}
	if len(s.Reasons) == 0 {
		return "No node can take it: " + whyTail(orDefault(whyCut(s.Pod, 160), "the scheduler gives no reason")) + "."
	}
	for _, r := range s.Reasons { // one kind of reason for every node reads better in its own words
		if r.Kind != s.Reasons[0].Kind || r.N != s.Total {
			return "No node can take it: " + whyList(phrases, 5) + "."
		}
	}
	single := s.Total == 1
	switch r := s.Reasons[0]; r.Kind {
	case schedResource:
		var asks []string
		for _, r := range s.Reasons {
			ask := p.asks()[r.Arg]
			if ask == 0 {
				return "No node has enough free " + whyResource(r.Arg) + " for it."
			}
			asks = append(asks, whyAmount(r.Arg, ask))
		}
		return "It asks for " + whyList(asks, 4) + ", and no node has that much free."
	case schedCordoned:
		return "No node can take it: " + map[bool]string{true: "the only node is", false: "all nodes are"}[single] + " cordoned."
	case schedNotReady:
		return "No node can take it: " + map[bool]string{true: "the only node is", false: "all nodes are"}[single] + " not ready."
	case schedLabels:
		if want := p.wantsLabels(); len(want) > 0 {
			return "It may only run on a node with the label " + whyList(want, 3) + ", and no node has " + plural(len(want), "it", "them") + "."
		}
		return "It may only run on nodes with certain labels, and no node has them."
	case schedAnti:
		return "It must not share a node with certain pods, and " + map[bool]string{true: "the only node", false: "every node"}[single] + " already runs one."
	case schedTaint:
		if r.Arg != "" {
			return "It does not tolerate the taint " + r.Arg + ", which " + map[bool]string{true: "the only node", false: "every node"}[single] + " has."
		}
	}
	return "No node can take it: " + whyList(phrases, 5) + "."
}

func (w *k8sWhyer) schedFixes(y *k8sWhy, p *whyPod, s k8sSchedMsg, blocks map[*whyNode][]whyBlock) {
	// A node with one thing against it is the nearest way out; without one, everything counts.
	names := map[string][]string{} // kind → nodes
	args := map[string]string{}
	res := map[string]bool{}
	take := func(node string, b whyBlock) {
		names[b.Kind] = append(names[b.Kind], node)
		if b.Kind == schedResource {
			res[b.Arg] = true
		} else if args[b.Kind] == "" {
			args[b.Kind] = b.Arg
		}
	}
	for _, near := range []bool{true, false} {
		if len(names) > 0 {
			break
		}
		for _, n := range w.allNodes() {
			kinds := map[string]bool{}
			for _, b := range blocks[n] {
				kinds[b.Kind] = true
			}
			if !near || len(kinds) == 1 {
				for _, b := range blocks[n] {
					take(n.name, b)
				}
			}
		}
	}
	if len(names) == 0 { // the nodes did not show it; the scheduler's own words did
		for _, r := range s.Reasons {
			take("a node", whyBlock{Kind: r.Kind, Arg: r.Arg})
		}
	}
	are := func(kind string) string {
		return whyList(names[kind], 3) + plural(len(names[kind]), " is", " are")
	}
	if names[schedCordoned] != nil {
		y.fix(fixStart, are(schedCordoned)+" uncordoned")
	}
	if names[schedNotReady] != nil {
		y.fix(fixStart, are(schedNotReady)+" ready again")
	}
	if len(res) > 0 {
		var what, most []string
		fits := true
		for _, r := range whySortedKeys(res) {
			var top int64
			large := false
			for _, n := range w.allNodes() {
				top = whyMax(top, n.free(r))
				large = large || p.asks()[r] <= n.alloc[r]
			}
			fits = fits && large
			what, most = append(what, whyResource(r)), append(most, whyAmount(r, top))
		}
		y.fix(fixStart, "it asks for less: at most "+whyList(most, 3)+plural(len(most), " is", " are")+" free on one node")
		if fits {
			y.fix(fixStart, "pods leave a node and give back "+whyList(what, 3))
		} else {
			y.fix(fixStart, "a larger node joins the cluster")
		}
	}
	for _, k := range whySortedKeys(names) {
		switch k {
		case schedTaint:
			y.fix(fixStart, "it tolerates the taint "+orDefault(args[k], "of a node")+", or the taint is taken off")
		case schedLabels:
			y.fix(fixStart, "a node has the label "+orDefault(args[k], "it asks for"), "the pod stops asking for it")
		case schedAnti:
			y.fix(fixStart, "another node joins the cluster", "its anti-affinity rule is preferred instead of required")
		case schedNear:
			y.fix(fixStart, "a pod it must be near runs on a node with room")
		case schedSpread:
			y.fix(fixStart, "a node in the emptiest zone can take it, or its spread rule is ScheduleAnyway")
		case schedPorts:
			y.fix(fixStart, "a node has the port free")
		case schedPods:
			y.fix(fixStart, "a node has room for one more pod")
		case schedVolume:
			y.fix(fixStart, "a node that can reach the volume can take the pod")
		case schedNoVolume:
			y.fix(fixStart, "a volume for its claim exists on a node that can take it")
		case schedVolMax:
			y.fix(fixStart, "a node can attach one more volume")
		case schedName:
			y.fix(fixStart, "the node it names exists")
		}
	}
}

// k8sWhyNodeRows is how many nodes get a row of their own.
const k8sWhyNodeRows = 8

// schedNodeFacts says per node what stands against it, with the numbers.
func (w *k8sWhyer) schedNodeFacts(y *k8sWhy, blocks map[*whyNode][]whyBlock) {
	const src = "worked out from the node and the pods on it"
	nodes := w.allNodes()
	for i, n := range nodes {
		if i == k8sWhyNodeRows {
			y.fact("", "And "+whyCount(len(nodes)-i, "more node", "more nodes"), "", src, "")
			break
		}
		if len(blocks[n]) == 0 {
			y.fact("", n.name, "Nothing found here that stops it; the scheduler may know more", src, k8sUID(n.it))
			continue
		}
		var texts []string
		for _, b := range blocks[n] {
			texts = append(texts, b.Text)
		}
		d := strings.Join(texts, "; ")
		y.fact(toneWarn, n.name, strings.ToUpper(d[:1])+d[1:], src, k8sUID(n.it))
	}
}
