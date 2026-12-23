package main

import (
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// k8sfit.go: could this pod run on that node? The scheduler's own tests, worked out from the
// nodes' figures, and held against what the scheduler said.

// k8sFitTest is one test of one node.
type k8sFitTest struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	OK      bool   `json:"ok"`
	Unknown bool   `json:"unknown,omitempty"` // the cluster was not asked for what the test needs
	Text    string `json:"text"`
}

type k8sFitNode struct {
	Node  string       `json:"node"`
	Short string       `json:"short,omitempty"`
	UID   string       `json:"uid"`
	Here  bool         `json:"here,omitempty"` // it runs there now
	Fits  bool         `json:"fits"`
	Tests []k8sFitTest `json:"tests"`
}

// k8sFitWord is what the scheduler said last, and whether the figures say the same.
type k8sFitWord struct {
	Message string `json:"message"`
	At      string `json:"at,omitempty"`
	Agrees  bool   `json:"agrees"`
	Text    string `json:"text"`
}

// k8sFit is the answer for one pod.
type k8sFit struct {
	UID       string       `json:"uid"`
	Pod       string       `json:"pod"`
	Namespace string       `json:"namespace"`
	Node      string       `json:"node,omitempty"` // where it is, "" when on none
	Asks      k8sAmount    `json:"asks"`
	Lead      string       `json:"lead"`
	Nodes     []k8sFitNode `json:"nodes"`
	Fixes     []string     `json:"fixes,omitempty"` // each finishes "It would start if …"
	Scheduler *k8sFitWord  `json:"scheduler,omitempty"`
}

// Test keys, in the order the scheduler applies them: it stops at the first that fails on a node.
const (
	fitSched    = "schedulable"
	fitTaints   = "taints"
	fitAffinity = "affinity"
	fitPorts    = "ports"
	fitMemory   = "memory"
	fitCPU      = "cpu"
	fitOther    = "other"
	fitPods     = "pods"
	fitVolume   = "volume"
	fitSpread   = "spread"
	fitAnti     = "antiAffinity"
)

// k8sFitOrder ranks the tests as the scheduler runs them. Those of one rank are reported together.
var k8sFitOrder = map[string]int{fitSched: 0, fitTaints: 1, fitAffinity: 2, fitPorts: 3,
	fitMemory: 4, fitCPU: 4, fitOther: 4, fitPods: 4, fitVolume: 5, fitSpread: 6, fitAnti: 7}

const taintCordon = "node.kubernetes.io/unschedulable"

// k8sFitter holds what is the same for every node while one pod is tried on them.
type k8sFitter struct {
	m  *k8sMoment
	pl *k8sPlacement
	p  *k8sPodLoad
	// Per topology key and value: pods this one must stay away from, by any rule.
	away map[string]map[string]*k8sPodLoad
	near []k8sNearTerm
	skew []k8sSkew
}

type k8sNearTerm struct {
	key   string
	at    map[string]bool // topology values where a wanted pod is
	any   bool            // some pod matches somewhere
	self  bool            // the pod matches its own term, so the first of its kind may start
	words string
}

type k8sSkew struct {
	key   string
	max   int
	least int
	count map[string]int
	self  int
}

func (pl *k8sPlacement) inScope(t *k8sPodTerm, from, ns string) bool {
	for _, n := range t.Namespaces {
		if n == ns {
			return true
		}
	}
	if t.NamespaceSelector != nil {
		return t.NamespaceSelector.matches(pl.nsAt[ns])
	}
	return len(t.Namespaces) == 0 && from == ns
}

// wants says whether a term written on a pod of namespace from speaks of pod q. A term with no
// selector speaks of none.
func (pl *k8sPlacement) wants(t *k8sPodTerm, from string, q *k3dRawItem) bool {
	return t.LabelSelector != nil && pl.inScope(t, from, q.Metadata.Namespace) && t.LabelSelector.matches(q.Metadata.Labels)
}

func k8sSelectorWords(s *k8sSelector) string {
	if s == nil {
		return "no pod"
	}
	var out []string
	for k, v := range s.MatchLabels {
		out = append(out, k+"="+v)
	}
	for _, e := range s.MatchExpressions {
		out = append(out, strings.TrimSpace(e.Key+" "+strings.ToLower(e.Operator)+" "+strings.Join(e.Values, ", ")))
	}
	sort.Strings(out)
	return joinAnd(out)
}

func newK8sFitter(m *k8sMoment, p *k8sPodLoad) *k8sFitter {
	f := &k8sFitter{m: m, pl: m.placement(), p: p, away: map[string]map[string]*k8sPodLoad{}}
	ns := p.it.Metadata.Namespace
	keep := func(key string, q *k8sPodLoad, n *k8sNodeLoad) {
		if v, ok := n.labels[key]; ok {
			if f.away[key] == nil {
				f.away[key] = map[string]*k8sPodLoad{}
			}
			if f.away[key][v] == nil {
				f.away[key][v] = q
			}
		}
	}
	for i := range p.spec.Affinity.PodAffinity.Required {
		t := &p.spec.Affinity.PodAffinity.Required[i]
		f.near = append(f.near, k8sNearTerm{key: t.TopologyKey, at: map[string]bool{}, self: f.pl.wants(t, ns, p.it), words: k8sSelectorWords(t.LabelSelector)})
	}
	for _, c := range p.spec.Spread {
		if c.WhenUnsatisfiable != "DoNotSchedule" {
			continue
		}
		s := k8sSkew{key: c.TopologyKey, max: max(1, c.MaxSkew), count: map[string]int{}}
		if c.LabelSelector != nil && c.LabelSelector.matches(p.it.Metadata.Labels) {
			s.self = 1
		}
		for _, n := range f.pl.nodes {
			// Nodes the pod's own node rules leave out do not count towards the balance.
			if v, ok := n.labels[c.TopologyKey]; ok && f.nodeRules(n) == "" {
				s.count[v] += 0
			}
		}
		f.skew = append(f.skew, s)
	}
	for _, n := range f.pl.nodes {
		for _, q := range n.pods {
			if q == p {
				continue
			}
			for i := range p.spec.Affinity.PodAntiAffinity.Required {
				if t := &p.spec.Affinity.PodAntiAffinity.Required[i]; f.pl.wants(t, ns, q.it) {
					keep(t.TopologyKey, q, n)
				}
			}
			for i := range q.spec.Affinity.PodAntiAffinity.Required {
				if t := &q.spec.Affinity.PodAntiAffinity.Required[i]; f.pl.wants(t, q.it.Metadata.Namespace, p.it) {
					keep(t.TopologyKey, q, n)
				}
			}
			for i := range f.near {
				if f.pl.wants(&p.spec.Affinity.PodAffinity.Required[i], ns, q.it) {
					f.near[i].any = true
					if v, ok := n.labels[f.near[i].key]; ok {
						f.near[i].at[v] = true
					}
				}
			}
			i := 0
			for _, c := range p.spec.Spread {
				if c.WhenUnsatisfiable != "DoNotSchedule" {
					continue
				}
				if v, ok := n.labels[c.TopologyKey]; ok && !q.gone && q.it.Metadata.Namespace == ns && c.LabelSelector != nil && c.LabelSelector.matches(q.it.Metadata.Labels) {
					if _, counted := f.skew[i].count[v]; counted {
						f.skew[i].count[v]++
					}
				}
				i++
			}
		}
	}
	for i := range f.skew {
		first := true
		for _, n := range f.skew[i].count {
			if first || n < f.skew[i].least {
				f.skew[i].least, first = n, false
			}
		}
	}
	return f
}

// nodeRules is the pod's node selector and required node affinity, "" when the node satisfies them.
func (f *k8sFitter) nodeRules(n *k8sNodeLoad) string {
	var miss []string
	for k, v := range f.p.spec.NodeSelector {
		if got, ok := n.labels[k]; !ok || got != v {
			miss = append(miss, k+"="+v)
		}
	}
	if len(miss) > 0 {
		sort.Strings(miss)
		return "no label " + strings.Join(miss, ", ")
	}
	if t := f.p.spec.Affinity.NodeAffinity.Required; t != nil && !t.match(n) {
		if len(t.NodeSelectorTerms) == 1 && len(t.NodeSelectorTerms[0].MatchFields) == 1 {
			return "meant for " + strings.Join(t.NodeSelectorTerms[0].MatchFields[0].Values, " or ")
		}
		return "wants " + t.words()
	}
	return ""
}

func (f *k8sFitter) on(n *k8sNodeLoad) k8sFitNode {
	p := f.p
	out := k8sFitNode{Node: n.name, Short: n.short, UID: n.uid, Here: p.node == n.name}
	add := func(key, label string, ok bool, text string) {
		out.Tests = append(out.Tests, k8sFitTest{Key: key, Label: label, OK: ok, Text: text})
	}
	switch {
	case !n.ready && !p.tolerates(k8sTaint{Key: "node.kubernetes.io/not-ready", Effect: "NoSchedule"}):
		add(fitSched, "Takes pods", false, "not ready")
	case n.cordoned && !p.tolerates(k8sTaint{Key: taintCordon, Effect: "NoSchedule"}):
		add(fitSched, "Takes pods", false, "cordoned")
	case n.cordoned || !n.ready:
		add(fitSched, "Takes pods", true, "no, but this pod may")
	default:
		add(fitSched, "Takes pods", true, "yes")
	}

	free := k8sAmount{CPU: n.alloc.CPU - n.req.CPU, Mem: n.alloc.Mem - n.req.Mem, Pods: n.alloc.Pods - n.req.Pods}
	if out.Here && !p.done {
		free.CPU, free.Mem, free.Pods = free.CPU+p.req.CPU, free.Mem+p.req.Mem, free.Pods+1
	}
	res := func(key, label string, ask, free, alloc int64, text func(int64) string) {
		left := text(max64(0, free)) + " free"
		switch {
		case alloc == 0:
			out.Tests = append(out.Tests, k8sFitTest{Key: key, Label: label, OK: true, Unknown: true, Text: "not known"})
		case ask == 0:
			add(key, label, true, "asks for none, "+left)
		default:
			add(key, label, ask <= free, "asks "+text(ask)+", "+left)
		}
	}
	res(fitMemory, "Memory", p.req.Mem, free.Mem, n.alloc.Mem, k8sMemText)
	res(fitCPU, "CPU", p.req.CPU, free.CPU, n.alloc.CPU, k8sCPUText)
	f.otherResources(n, add)

	vol := k8sFitTest{Key: fitVolume, Label: "Volume is here"}
	vol.OK, vol.Unknown, vol.Text = f.volumes(n)
	out.Tests = append(out.Tests, vol)

	anti := ""
	for _, key := range slices.Sorted(maps.Keys(f.away)) {
		if q := f.away[key][n.labels[key]]; q != nil && n.labels[key] != "" {
			anti = q.it.Metadata.Name + " is here"
			if key != "kubernetes.io/hostname" && q.node != n.name {
				anti = q.it.Metadata.Name + " is in the same " + key[strings.LastIndex(key, "/")+1:]
			}
			break
		}
	}
	add(fitAnti, "Anti-affinity", anti == "", orDefault(anti, "free"))

	rules := f.nodeRules(n)
	for _, t := range f.near {
		if rules == "" && !t.at[n.labels[t.key]] && !(t.self && !t.any) {
			rules = "wants to be beside a pod with " + t.words
		}
	}
	text := "no rule"
	if len(p.spec.NodeSelector) > 0 || p.spec.Affinity.NodeAffinity.Required != nil || len(f.near) > 0 {
		text = "matches"
	}
	add(fitAffinity, "Node rules", rules == "", orDefault(rules, text))

	var bad []string
	for _, t := range n.taints {
		// These two say again what the first test said.
		if t.Effect == "PreferNoSchedule" || t.Key == taintCordon || (!n.ready && strings.HasPrefix(t.Key, "node.kubernetes.io/not-ready")) || (!n.ready && t.Key == "node.kubernetes.io/unreachable") {
			continue
		}
		if !p.tolerates(t) {
			bad = append(bad, strings.TrimSuffix(t.Key+"="+t.Value, "="))
		}
	}
	add(fitTaints, "Taints", len(bad) == 0, orDefault(strings.Join(bad, ", "), "none in the way"))
	if n.alloc.Pods > 0 {
		add(fitPods, "Pod count", free.Pods >= 1, strconv.FormatInt(n.alloc.Pods-free.Pods, 10)+" of "+strconv.FormatInt(n.alloc.Pods, 10))
	}
	f.ports(n, add)
	if len(f.skew) > 0 {
		worst := ""
		for _, s := range f.skew {
			v, ok := n.labels[s.key]
			if !ok {
				worst = "no label " + s.key
			} else if had := s.count[v]; had+s.self-s.least > s.max {
				worst = strconv.Itoa(had) + " here, " + strconv.Itoa(s.least) + " elsewhere"
			}
		}
		add(fitSpread, "Even spread", worst == "", orDefault(worst, "balanced"))
	}
	out.Fits = true
	for _, t := range out.Tests {
		out.Fits = out.Fits && (t.OK || t.Unknown)
	}
	return out
}

// otherResources: disk, huge pages, devices. A column only for a pod that asks for one.
func (f *k8sFitter) otherResources(n *k8sNodeLoad, add func(key, label string, ok bool, text string)) {
	var names, short []string
	for k, ask := range f.p.all {
		if k == "cpu" || k == "memory" || ask == 0 {
			continue
		}
		names = append(names, k)
		used := 0.0
		for _, q := range n.pods {
			if q != f.p {
				used += q.all[k]
			}
		}
		if ask > n.give[k]-used {
			short = append(short, "not enough "+k)
		}
	}
	if len(names) > 0 {
		sort.Strings(short)
		add(fitOther, "Other resources", len(short) == 0, orDefault(strings.Join(short, ", "), "enough"))
	}
}

// ports: a port on the node itself can be held once.
func (f *k8sFitter) ports(n *k8sNodeLoad, add func(key, label string, ok bool, text string)) {
	type port struct {
		n     int
		proto string
	}
	of := func(p *k8sPodLoad) map[port]string {
		out := map[port]string{}
		for _, c := range p.spec.Containers {
			for _, x := range c.Ports {
				if x.HostPort > 0 {
					ip := x.HostIP
					if ip == "" {
						ip = "0.0.0.0"
					}
					out[port{x.HostPort, orDefault(x.Protocol, "TCP")}] = ip
				}
			}
		}
		return out
	}
	want := of(f.p)
	if len(want) == 0 {
		return
	}
	for _, q := range n.pods {
		if q == f.p {
			continue
		}
		for x, ip := range of(q) {
			if mine, ok := want[x]; ok && (mine == ip || mine == "0.0.0.0" || ip == "0.0.0.0") {
				add(fitPorts, "Node ports", false, strconv.Itoa(x.n)+" is taken by "+q.it.Metadata.Name)
				return
			}
		}
	}
	add(fitPorts, "Node ports", true, "free")
}

// volumes says whether every claim of the pod can be used from the node.
func (f *k8sFitter) volumes(n *k8sNodeLoad) (ok, unknown bool, text string) {
	if len(f.p.claims) == 0 {
		return true, false, "no volume"
	}
	text = "can be attached"
	for _, name := range f.p.claims {
		c := f.pl.claimAt[f.p.it.Metadata.Namespace+"/"+name]
		switch {
		case c == nil:
			return false, false, "claim " + name + " does not exist"
		case c.phase == "Lost":
			return false, false, "the volume of " + name + " is gone"
		case c.volume == "":
			mode, known := f.pl.classes[c.class]
			switch {
			case mode == "WaitForFirstConsumer":
				text = "made where the pod lands"
			case known:
				return false, false, name + " has no volume yet"
			case len(f.pl.classes) == 0:
				unknown, text = true, name+" has no volume yet"
			case c.class == "":
				return false, false, name + " has no volume and no storage class"
			default:
				return false, false, "no storage class " + c.class
			}
		case c.pv == nil:
			unknown, text = true, "not known"
		case c.tied:
			here := false
			for _, x := range c.on {
				here = here || x == n
			}
			if !here {
				switch len(c.on) {
				case 0:
					return false, false, "on a node that is gone"
				case 1:
					return false, false, "volume is on " + c.on[0].short
				}
				return false, false, "volume cannot be used here"
			}
			text = "yes"
		}
	}
	return true, unknown, text
}

// k8sFitOf tries a pod on every node, with itself taken out of the count where it runs. nil when
// there is no such pod.
func k8sFitOf(m *k8sMoment, podUID string) *k8sFit {
	pl := m.placement()
	p := pl.podAt[podUID]
	if p == nil {
		return nil
	}
	f := newK8sFitter(m, p)
	out := &k8sFit{UID: p.uid, Pod: p.it.Metadata.Name, Namespace: p.it.Metadata.Namespace, Node: p.node, Asks: p.req, Nodes: []k8sFitNode{}}
	var fits []string
	for _, n := range pl.nodes {
		r := f.on(n)
		out.Nodes = append(out.Nodes, r)
		if r.Fits && !r.Here {
			fits = append(fits, r.Short)
		}
	}
	switch {
	case p.done:
		out.Lead = "It has finished. These are the nodes it could run on again."
	case p.node != "" && len(fits) > 0:
		out.Lead = "It runs on " + p.node + ", and could also run on " + k8sNames(fits, 4) + "."
	case p.node != "" && len(pl.nodes) == 1:
		out.Lead = "It runs on " + p.node + ", the only node."
	case p.node != "":
		out.Lead = "It runs on " + p.node + ", and could run on no other node as things are."
	case len(pl.nodes) == 0:
		out.Lead = "The nodes of this cluster are not known here."
	case len(p.spec.Gates) > 0:
		out.Lead = "It is held back before the scheduler looks at it."
	case len(fits) > 0:
		out.Lead = "By these figures it fits on " + k8sNames(fits, 4) + "."
	default:
		out.Lead = "No node passes every test."
	}
	if p.node == "" && !p.done {
		for _, g := range p.spec.Gates {
			out.Fixes = append(out.Fixes, "the scheduling gate "+g.Name+" is removed from it")
		}
		if len(fits) == 0 {
			out.Fixes = append(out.Fixes, f.fixes(out.Nodes)...)
		}
		out.Scheduler = f.scheduler(out.Nodes, fits)
	}
	return out
}

// ---------------------------------------------------------------- what would unblock it

// fixes lists what would let the pod start, from the nodes that fail the fewest tests.
func (f *k8sFitter) fixes(nodes []k8sFitNode) []string {
	failing := func(n k8sFitNode) (keys []string) {
		for _, t := range n.Tests {
			if !t.OK && !t.Unknown {
				keys = append(keys, t.Key)
			}
		}
		return keys
	}
	least := 99
	for _, n := range nodes {
		// Asking for too much memory and too much CPU is one thing to change.
		if k := len(k8sFitCauses(failing(n))); k > 0 && k < least {
			least = k
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, n := range nodes {
		keys := failing(n)
		if len(k8sFitCauses(keys)) != least {
			continue
		}
		var parts []string
		for _, cause := range k8sFitCauses(keys) {
			if s := f.fix(cause, keys, n); s != "" {
				parts = append(parts, s)
			}
		}
		if s := strings.Join(parts, ", and "); s != "" && !seen[s] && len(out) < 3 {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// k8sFitCauses folds memory and CPU into one.
func k8sFitCauses(keys []string) []string {
	var out []string
	room := false
	for _, k := range keys {
		if k == fitMemory || k == fitCPU {
			if room {
				continue
			}
			room, k = true, "room"
		}
		out = append(out, k)
	}
	return out
}

func (f *k8sFitter) fix(cause string, keys []string, on k8sFitNode) string {
	n := f.pl.nodeAt[on.Node]
	text := func(key string) string {
		for _, t := range on.Tests {
			if t.Key == key {
				return t.Text
			}
		}
		return ""
	}
	pod := f.p.it.Metadata.Name
	switch cause {
	case fitSched:
		if !n.ready {
			return n.name + " becomes ready"
		}
		return n.name + " is uncordoned"
	case "room":
		// The most any node could give, so that the same sentence stands for all alike.
		var mem, cpu int64
		big := true
		for _, x := range f.pl.nodes {
			mem, cpu = max64(mem, x.alloc.Mem-x.req.Mem), max64(cpu, x.alloc.CPU-x.req.CPU)
			big = big && (f.p.req.Mem > x.alloc.Mem || f.p.req.CPU > x.alloc.CPU)
		}
		var less []string
		for _, k := range keys {
			if k == fitMemory {
				less = append(less, k8sMemText(mem)+" of memory")
			}
			if k == fitCPU {
				less = append(less, k8sCPUText(cpu))
			}
		}
		if big {
			return "it asks for no more than " + joinAnd(less) + ", or a larger node is added: it asks for more than any node here has"
		}
		return "pods leave " + n.name + " to make room, or it asks for no more than " + joinAnd(less)
	case fitVolume:
		t := text(fitVolume)
		switch {
		case strings.HasPrefix(t, "no storage class "):
			return "a storage class named " + strings.TrimPrefix(t, "no storage class ") + " is made, or its claim names one that exists"
		case strings.HasSuffix(t, "does not exist"):
			return t[:len(t)-len("does not exist")] + "is created"
		case strings.HasSuffix(t, "has no volume yet"):
			return "a volume is bound to " + strings.TrimSuffix(t, " has no volume yet")
		case strings.HasSuffix(t, "no storage class"):
			return "its claim names a storage class, or a default one is set"
		case strings.HasPrefix(t, "volume is on "):
			return "it is given a new, empty volume elsewhere: this one cannot leave " + strings.TrimPrefix(t, "volume is on ")
		case t == "on a node that is gone":
			return "the node its volume is on comes back, or it is given a new, empty volume"
		}
		return "its volume can be used from " + n.name
	case fitAnti:
		return "there is a node without a pod it keeps away from, or its anti-affinity is changed from required to preferred"
	case fitAffinity:
		t := text(fitAffinity)
		if rest, ok := strings.CutPrefix(t, "no label "); ok {
			return "a node gets the label " + rest + ", or its node selector is changed"
		}
		if strings.HasPrefix(t, "wants to be beside") {
			return "the pod it wants to be beside runs, or its affinity is changed"
		}
		return "a node matches what it asks for, or its node affinity is changed"
	case fitTaints:
		return "the taint " + text(fitTaints) + " is taken off " + n.name + ", or it tolerates it"
	case fitPods:
		return "a pod leaves " + n.name + ", which is at its count of pods"
	case fitPorts:
		return "port " + strings.Replace(text(fitPorts), "is taken", "is no longer taken", 1)
	case fitSpread:
		return "its pods are spread more evenly, or its spread rule is relaxed"
	case fitOther:
		return n.name + " has more of what it asks for, or " + pod + " asks for less"
	}
	return ""
}

// k8sFitWhy is a word or two for a pod in the not placed column.
func k8sFitWhy(m *k8sMoment, p *k8sPodLoad) string {
	f := newK8sFitter(m, p)
	if len(p.spec.Gates) > 0 {
		return "held back"
	}
	// The test that fails on the most nodes, and of equals the one the scheduler reaches last.
	fails := map[string]int{}
	for _, n := range f.pl.nodes {
		r := f.on(n)
		if r.Fits {
			return "a node has room"
		}
		for _, t := range r.Tests {
			if t.OK || t.Unknown {
				continue
			}
			// A volume that lives on one node settles it: no other node can help.
			if at, ok := strings.CutPrefix(t.Text, "volume is on "); ok && t.Key == fitVolume {
				return "volume on " + at
			}
			fails[t.Key]++
		}
	}
	best := ""
	for k, n := range fails {
		if best == "" || n > fails[best] || (n == fails[best] && k8sFitOrder[k]*100+len(k) > k8sFitOrder[best]*100+len(best)) {
			best = k
		}
	}
	switch best {
	case "":
		return ""
	case fitMemory:
		return "too little memory"
	case fitCPU:
		return "too little CPU"
	case fitAnti:
		return "anti-affinity"
	case fitAffinity:
		return "node rules"
	case fitTaints:
		return "taints"
	case fitSpread:
		return "even spread"
	case fitPods:
		return "nodes are full"
	case fitVolume:
		return "volume not ready"
	case fitSched:
		return "no node takes pods"
	}
	return best
}

// ---------------------------------------------------------------- what the scheduler said

var k8sSchedCount = regexp.MustCompile(`(?:^|, |: )(\d+) `)

// k8sSchedReasons maps the scheduler's phrases to the tests here. The words are those of 1.20 to 1.35.
var k8sSchedReasons = []struct{ has, key string }{
	{"were unschedulable", fitSched}, {"is unschedulable", fitSched}, {"not ready", fitSched},
	{"node.kubernetes.io/unschedulable", fitSched}, {"node.kubernetes.io/not-ready", fitSched}, {"node.kubernetes.io/unreachable", fitSched},
	{"taint", fitTaints},
	{"Insufficient memory", fitMemory}, {"Insufficient cpu", fitCPU}, {"Insufficient ", fitOther}, {"Too many pods", fitPods},
	{"volume node affinity", fitVolume}, {"PersistentVolume's node affinity", fitVolume}, {"persistent volumes to bind", fitVolume},
	{"PersistentVolumeClaim", fitVolume}, {"persistentvolumeclaim", fitVolume}, {"volume", fitVolume},
	{"node affinity", fitAffinity}, {"node selector", fitAffinity}, {"anti-affinity", fitAnti}, {"pod affinity", fitAffinity},
	{"free ports", fitPorts}, {"topology spread", fitSpread},
}

// k8sParseUnschedulable reads "0/3 nodes are available: 1 node(s) were unschedulable, 2
// Insufficient cpu." into nodes per test. A reason given without a count holds for every node.
func k8sParseUnschedulable(msg string) (counts map[string]int, nodes int, unread []string) {
	counts = map[string]int{}
	head, body, ok := strings.Cut(msg, " nodes are available")
	if !ok {
		return nil, 0, nil
	}
	if _, all, ok := strings.Cut(head, "/"); ok {
		nodes, _ = strconv.Atoi(all)
	}
	body = strings.TrimLeft(body, ": ")
	if i := strings.Index(body, " preemption:"); i >= 0 {
		body = body[:i]
	}
	take := func(n int, reason string) {
		reason = strings.Trim(reason, " ,.")
		if reason == "" {
			return
		}
		for _, r := range k8sSchedReasons {
			if strings.Contains(reason, r.has) {
				counts[r.key] += n
				return
			}
		}
		unread = append(unread, reason)
	}
	at := k8sSchedCount.FindAllStringSubmatchIndex(body, -1)
	if len(at) == 0 {
		take(nodes, body)
	}
	for i, x := range at {
		end := len(body)
		if i+1 < len(at) {
			end = at[i+1][0]
		}
		n, _ := strconv.Atoi(body[x[2]:x[3]])
		take(n, body[x[1]:end])
	}
	return counts, nodes, unread
}

// scheduler holds the figures against the last FailedScheduling event. The scheduler stops at a
// node's first failing test, so the comparison does too.
func (f *k8sFitter) scheduler(nodes []k8sFitNode, fits []string) *k8sFitWord {
	var ev *k8sEvent
	for _, e := range f.m.eventsOf(f.p.it) {
		if e.Reason == "FailedScheduling" {
			ev = &e
			break
		}
	}
	if ev == nil {
		return nil
	}
	w := &k8sFitWord{Message: ev.Message, At: ev.Last}
	said, count, unread := k8sParseUnschedulable(ev.Message)
	if said == nil {
		w.Text = "The scheduler's message could not be compared with these figures."
		return w
	}
	ours := map[string]int{}
	for _, n := range nodes {
		first := 99
		for _, t := range n.Tests {
			if !t.OK && !t.Unknown {
				first = min(first, k8sFitOrder[t.Key])
			}
		}
		for _, t := range n.Tests {
			if !t.OK && !t.Unknown && k8sFitOrder[t.Key] == first {
				ours[t.Key]++
			}
		}
	}
	w.Agrees = len(unread) == 0 && count == len(nodes) && len(said) == len(ours)
	for k, n := range said {
		w.Agrees = w.Agrees && ours[k] == n
	}
	// A claim that is not ready is refused before any node is looked at.
	if !w.Agrees && len(said) == 1 && said[fitVolume] == count && count == len(nodes) {
		all := true
		for _, n := range nodes {
			one := false
			for _, t := range n.Tests {
				one = one || (t.Key == fitVolume && !t.OK)
			}
			all = all && one
		}
		w.Agrees = all
	}
	if w.Agrees {
		w.Text = "The scheduler gave the same reasons when it last looked."
		return w
	}
	w.Text = "The scheduler's last message says something else"
	switch changed := k8sLater(f.m, ev.Last); {
	case len(fits) > 0:
		w.Text += ": it found no node, and these figures say " + k8sNames(fits, 3) + plural(len(fits), " passes", " pass")
	case changed != "":
		w.Text += ". It is from before " + changed + ", so it may be out of date"
	case len(unread) > 0:
		w.Text += ": it names a reason that is not tested here (" + strings.Join(unread, "; ") + ")"
	default:
		w.Text += ". The cluster may have changed since, and it tries again by itself"
	}
	w.Text += "."
	return w
}

// k8sLater names a change to the nodes after the scheduler last spoke: a taint carries its time.
func k8sLater(m *k8sMoment, said string) string {
	then, err := time.Parse(time.RFC3339Nano, said)
	if err != nil {
		return ""
	}
	for _, n := range m.placement().nodes {
		for _, t := range n.taints {
			if when, err := time.Parse(time.RFC3339Nano, t.TimeAdded); err == nil && when.After(then) {
				if t.Key == taintCordon {
					return n.name + " was cordoned"
				}
				return n.name + " got a taint"
			}
		}
	}
	return ""
}
