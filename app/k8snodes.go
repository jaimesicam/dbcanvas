package main

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"
)

// k8snodes.go: where things run. One reading of the nodes, pods and claims of a moment, as the
// scheduler counts them, and the columns, volumes and risks drawn from it. The question "could
// it run here?" is in k8sfit.go.

// k8sPodSched is the part of a pod's spec the scheduler decides by.
type k8sPodSched struct {
	NodeName       string            `json:"nodeName"`
	NodeSelector   map[string]string `json:"nodeSelector"`
	Tolerations    []k8sToleration   `json:"tolerations"`
	Affinity       k8sPodAffinities  `json:"affinity"`
	Overhead       map[string]string `json:"overhead"`
	Resources      k8sSchedRes       `json:"resources"`
	InitContainers []k8sSchedCont    `json:"initContainers"`
	Containers     []k8sSchedCont    `json:"containers"`
	Gates          []struct {
		Name string `json:"name"`
	} `json:"schedulingGates"`
	Spread []struct {
		MaxSkew           int          `json:"maxSkew"`
		TopologyKey       string       `json:"topologyKey"`
		WhenUnsatisfiable string       `json:"whenUnsatisfiable"`
		LabelSelector     *k8sSelector `json:"labelSelector"`
	} `json:"topologySpreadConstraints"`
	Volumes []struct {
		Name                  string `json:"name"`
		PersistentVolumeClaim *struct {
			ClaimName string `json:"claimName"`
		} `json:"persistentVolumeClaim"`
		Ephemeral *struct{} `json:"ephemeral"`
	} `json:"volumes"`
}

type k8sToleration struct {
	Key      string `json:"key"`
	Operator string `json:"operator"`
	Value    string `json:"value"`
	Effect   string `json:"effect"`
}

type k8sTaint struct {
	Key       string `json:"key"`
	Value     string `json:"value"`
	Effect    string `json:"effect"`
	TimeAdded string `json:"timeAdded"`
}

type k8sNodeReq struct {
	Key      string   `json:"key"`
	Operator string   `json:"operator"`
	Values   []string `json:"values"`
}

type k8sNodeTerm struct {
	MatchExpressions []k8sNodeReq `json:"matchExpressions"`
	MatchFields      []k8sNodeReq `json:"matchFields"`
}

type k8sNodeTerms struct {
	NodeSelectorTerms []k8sNodeTerm `json:"nodeSelectorTerms"`
}

type k8sPodTerm struct {
	LabelSelector     *k8sSelector `json:"labelSelector"`
	Namespaces        []string     `json:"namespaces"`
	NamespaceSelector *k8sSelector `json:"namespaceSelector"`
	TopologyKey       string       `json:"topologyKey"`
}

type k8sPodAffinities struct {
	NodeAffinity struct {
		Required *k8sNodeTerms `json:"requiredDuringSchedulingIgnoredDuringExecution"`
	} `json:"nodeAffinity"`
	PodAffinity struct {
		Required []k8sPodTerm `json:"requiredDuringSchedulingIgnoredDuringExecution"`
	} `json:"podAffinity"`
	PodAntiAffinity struct {
		Required []k8sPodTerm `json:"requiredDuringSchedulingIgnoredDuringExecution"`
	} `json:"podAntiAffinity"`
}

type k8sPodLoad struct {
	it     *k3dRawItem
	uid    string
	spec   k8sPodSched
	node   string
	phase  string
	ready  bool
	done   bool // Succeeded or Failed: it holds nothing
	gone   bool // being deleted
	daemon bool
	req    k8sAmount
	lim    k8sAmount
	all    map[string]float64 // every resource asked for
	claims []string
}

type k8sNodeLoad struct {
	it        *k3dRawItem
	uid, name string
	short     string // without the prefix every node here shares
	labels    map[string]string
	taints    []k8sTaint
	cordoned  bool
	ready     bool
	pressure  []string
	version   string
	alloc     k8sAmount
	capacity  k8sAmount
	give      map[string]float64 // every allocatable resource
	req, lim  k8sAmount
	pods      []*k8sPodLoad
}

type k8sClaimLoad struct {
	it     *k3dRawItem
	uid    string
	class  string
	phase  string
	pv     *k3dRawItem
	tied   bool           // its volume names the nodes it can be used from
	on     []*k8sNodeLoad // tied: those nodes, of the ones present
	size   int64
	pods   []*k8sPodLoad // the live pods that mount it
	volume string
}

// k8sPlacement is the moment as the scheduler sees it, read once.
type k8sPlacement struct {
	nodes   []*k8sNodeLoad
	pods    []*k8sPodLoad
	claims  []*k8sClaimLoad
	nodeAt  map[string]*k8sNodeLoad // by name
	podAt   map[string]*k8sPodLoad  // by uid
	claimAt map[string]*k8sClaimLoad
	classes map[string]string // storage class → volumeBindingMode
	nsAt    map[string]map[string]string
}

func (m *k8sMoment) placement() *k8sPlacement {
	if m.place != nil {
		return m.place
	}
	pl := &k8sPlacement{nodeAt: map[string]*k8sNodeLoad{}, podAt: map[string]*k8sPodLoad{},
		claimAt: map[string]*k8sClaimLoad{}, classes: map[string]string{}, nsAt: map[string]map[string]string{}}
	for i := range m.Items {
		it := &m.Items[i]
		switch strings.ToLower(it.Kind) {
		case "node":
			n := k8sReadNode(it)
			pl.nodes, pl.nodeAt[n.name] = append(pl.nodes, n), n
		case "pod":
			p := k8sReadPod(it)
			pl.pods, pl.podAt[p.uid] = append(pl.pods, p), p
		case "storageclass":
			var c struct {
				VolumeBindingMode string `json:"volumeBindingMode"`
			}
			json.Unmarshal(it.Raw, &c)
			pl.classes[it.Metadata.Name] = orDefault(c.VolumeBindingMode, "Immediate")
		case "namespace":
			pl.nsAt[it.Metadata.Name] = it.Metadata.Labels
		}
	}
	sort.SliceStable(pl.nodes, func(i, j int) bool { return pl.nodes[i].name < pl.nodes[j].name })
	k8sShortNodes(pl.nodes)
	for _, it := range m.ofKind("PersistentVolumeClaim") {
		c := pl.readClaim(m, it)
		pl.claims, pl.claimAt[it.Metadata.Namespace+"/"+it.Metadata.Name] = append(pl.claims, c), c
	}
	for _, p := range pl.pods {
		if p.done {
			continue
		}
		if n := pl.nodeAt[p.node]; n != nil {
			n.pods = append(n.pods, p)
			n.req.CPU, n.req.Mem, n.req.Pods = n.req.CPU+p.req.CPU, n.req.Mem+p.req.Mem, n.req.Pods+1
			n.lim.CPU, n.lim.Mem = n.lim.CPU+p.lim.CPU, n.lim.Mem+p.lim.Mem
		}
		for _, name := range p.claims {
			if c := pl.claimAt[p.it.Metadata.Namespace+"/"+name]; c != nil {
				c.pods = append(c.pods, p)
			}
		}
	}
	m.place = pl
	return pl
}

func k8sReadNode(it *k3dRawItem) *k8sNodeLoad {
	n := k8sRemember(it, "nodeload", func() k8sNodeLoad { return *k8sDecodeNode(it) })
	n.it = it
	return &n
}

func k8sDecodeNode(it *k3dRawItem) *k8sNodeLoad {
	n := &k8sNodeLoad{uid: k8sUID(it), name: it.Metadata.Name, short: it.Metadata.Name, labels: it.Metadata.Labels}
	var spec struct {
		Unschedulable bool       `json:"unschedulable"`
		Taints        []k8sTaint `json:"taints"`
	}
	json.Unmarshal(it.Spec, &spec)
	n.cordoned, n.taints = spec.Unschedulable, spec.Taints
	var st struct {
		Allocatable map[string]string `json:"allocatable"`
		Capacity    map[string]string `json:"capacity"`
		Conditions  []struct{ Type, Status string }
		NodeInfo    struct {
			KubeletVersion string `json:"kubeletVersion"`
		} `json:"nodeInfo"`
	}
	json.Unmarshal(it.Status, &st)
	n.version = st.NodeInfo.KubeletVersion
	for _, c := range st.Conditions {
		if c.Type == "Ready" {
			n.ready = c.Status == "True"
		} else if c.Status == "True" {
			if w := map[string]string{"MemoryPressure": "short of memory", "DiskPressure": "short of disk", "PIDPressure": "short of process numbers", "NetworkUnavailable": "no network"}[c.Type]; w != "" {
				n.pressure = append(n.pressure, w)
			}
		}
	}
	n.give = map[string]float64{}
	for k, v := range st.Allocatable {
		n.give[k], _ = k8sNumber(v)
	}
	amount := func(r map[string]string) k8sAmount {
		return k8sAmount{CPU: k8sMilli(r["cpu"]), Mem: k8sBytes(r["memory"]), Vol: k8sBytes(r["ephemeral-storage"]), Pods: k8sBytes(r["pods"])}
	}
	n.alloc, n.capacity = amount(st.Allocatable), amount(st.Capacity)
	return n
}

func k8sReadPod(it *k3dRawItem) *k8sPodLoad {
	p := k8sRemember(it, "podload", func() k8sPodLoad { return *k8sDecodePod(it) })
	p.it = it
	return &p
}

func k8sDecodePod(it *k3dRawItem) *k8sPodLoad {
	p := &k8sPodLoad{uid: k8sUID(it), gone: it.Metadata.DeletionTimestamp != ""}
	json.Unmarshal(it.Spec, &p.spec)
	var st struct {
		Phase      string
		Conditions []struct{ Type, Status string }
	}
	json.Unmarshal(it.Status, &st)
	p.node, p.phase = p.spec.NodeName, st.Phase
	p.done = st.Phase == "Succeeded" || st.Phase == "Failed"
	for _, c := range st.Conditions {
		p.ready = p.ready || (c.Type == "Ready" && c.Status == "True")
	}
	for _, o := range it.Metadata.OwnerReferences {
		p.daemon = p.daemon || o.Kind == "DaemonSet" || o.Kind == "Node"
	}
	p.all = k8sPodRequests(&p.spec)
	p.req = k8sAmount{CPU: k8sRoundUp(p.all["cpu"] * 1000), Mem: k8sRoundUp(p.all["memory"])}
	p.lim.CPU, p.lim.Mem = k8sPodLimits(&p.spec)
	for _, v := range p.spec.Volumes {
		if v.PersistentVolumeClaim != nil {
			p.claims = append(p.claims, v.PersistentVolumeClaim.ClaimName)
		} else if v.Ephemeral != nil {
			p.claims = append(p.claims, it.Metadata.Name+"-"+v.Name)
		}
	}
	return p
}

func (pl *k8sPlacement) readClaim(m *k8sMoment, it *k3dRawItem) *k8sClaimLoad {
	c := &k8sClaimLoad{it: it, uid: k8sUID(it)}
	var s struct {
		VolumeName       string      `json:"volumeName"`
		StorageClassName string      `json:"storageClassName"`
		Resources        k8sSchedRes `json:"resources"`
	}
	json.Unmarshal(it.Spec, &s)
	var st struct {
		Phase    string
		Capacity map[string]string
	}
	json.Unmarshal(it.Status, &st)
	c.class, c.phase, c.volume = s.StorageClassName, st.Phase, s.VolumeName
	c.size = k8sBytes(orDefault(st.Capacity["storage"], s.Resources.Requests["storage"]))
	if s.VolumeName != "" {
		c.pv = m.find("PersistentVolume", "", s.VolumeName)
	}
	if c.pv != nil {
		var v struct {
			NodeAffinity struct {
				Required *k8sNodeTerms `json:"required"`
			} `json:"nodeAffinity"`
		}
		json.Unmarshal(c.pv.Spec, &v)
		if t := v.NodeAffinity.Required; t != nil && len(t.NodeSelectorTerms) > 0 {
			c.tied = true
			for _, n := range pl.nodes {
				if t.match(n) {
					c.on = append(c.on, n)
				}
			}
		}
	}
	return c
}

// use is how full the claim's volume is. A volume of a local class is a directory: the kubelet
// measures the disk it is on, and nothing holds the claim to its size.
func (c *k8sClaimLoad) use(m *k8sMoment) k8sUsage {
	if m.Metrics == nil {
		return k8sUsage{}
	}
	u := m.Metrics.Volumes[c.it.Metadata.Namespace+"/"+c.it.Metadata.Name]
	u.VolShared = c.size > 0 && u.VolCap > 2*c.size
	return u
}

// k8sShortNodes drops the prefix the nodes share, when it is long enough to be in the way: K3D
// calls its nodes k3d-<cluster>-agent-0.
func k8sShortNodes(nodes []*k8sNodeLoad) {
	if len(nodes) < 2 {
		return
	}
	pre := nodes[0].name
	for _, n := range nodes[1:] {
		for !strings.HasPrefix(n.name, pre) {
			pre = pre[:len(pre)-1]
		}
	}
	pre = pre[:strings.LastIndex(pre, "-")+1]
	if len(pre) < 8 {
		return
	}
	for _, n := range nodes {
		n.short = strings.TrimPrefix(n.name, pre)
	}
}

// ---------------------------------------------------------------- matching

func (r k8sNodeReq) match(v string, ok bool) bool {
	in := false
	for _, w := range r.Values {
		in = in || w == v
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
		a, err1 := strconv.ParseInt(v, 10, 64)
		if !ok || err1 != nil || len(r.Values) != 1 {
			return false
		}
		b, err2 := strconv.ParseInt(r.Values[0], 10, 64)
		return err2 == nil && ((r.Operator == "Gt" && a > b) || (r.Operator == "Lt" && a < b))
	}
	return false
}

// match says whether a node satisfies any of the terms. A term with nothing in it matches no node.
func (t *k8sNodeTerms) match(n *k8sNodeLoad) bool {
	for _, term := range t.NodeSelectorTerms {
		ok := len(term.MatchExpressions)+len(term.MatchFields) > 0
		for _, e := range term.MatchExpressions {
			v, has := n.labels[e.Key]
			ok = ok && e.match(v, has)
		}
		for _, e := range term.MatchFields {
			ok = ok && e.Key == "metadata.name" && e.match(n.name, true)
		}
		if ok {
			return true
		}
	}
	return false
}

// words prints the terms: "disk is ssd, or zone is a or b".
func (t *k8sNodeTerms) words() string {
	var terms []string
	for _, term := range t.NodeSelectorTerms {
		var parts []string
		for _, e := range append(append([]k8sNodeReq{}, term.MatchFields...), term.MatchExpressions...) {
			key := e.Key
			if key == "metadata.name" {
				key = "node name"
			}
			vals := strings.Join(e.Values, " or ")
			parts = append(parts, map[string]string{"In": key + "=" + vals, "NotIn": key + " not " + vals, "Exists": "a label " + key,
				"DoesNotExist": "no label " + key, "Gt": key + " over " + vals, "Lt": key + " under " + vals}[e.Operator])
		}
		terms = append(terms, joinAnd(parts))
	}
	return strings.Join(terms, ", or ")
}

// tolerates says whether the pod puts up with a taint.
func (p *k8sPodLoad) tolerates(t k8sTaint) bool {
	for _, x := range p.spec.Tolerations {
		if x.Effect != "" && x.Effect != t.Effect {
			continue
		}
		if x.Key == "" && x.Operator == "Exists" {
			return true
		}
		if x.Key == t.Key && (x.Operator == "Exists" || x.Value == t.Value) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- columns

// k8sNodePod is one pod in a column. Its name, tone and state are the object's own.
type k8sNodePod struct {
	UID    string   `json:"uid"`
	System bool     `json:"system,omitempty"`
	Daemon bool     `json:"daemon,omitempty"` // one per node: a drain leaves it
	Why    string   `json:"why,omitempty"`    // not placed: the test that keeps it out, in two words
	Usage  k8sUsage `json:"usage"`
}

// k8sNodeColumn is one node of the Nodes view, or the column of pods that are on none.
type k8sNodeColumn struct {
	UID         string       `json:"uid"`
	Name        string       `json:"name"`
	Short       string       `json:"short,omitempty"`
	Unplaced    bool         `json:"unplaced,omitempty"`
	State       string       `json:"state"` // "Ready", "Cordoned", "Not ready, cordoned"
	Ready       bool         `json:"ready"`
	Cordoned    bool         `json:"cordoned,omitempty"`
	Since       string       `json:"since,omitempty"`    // when it was cordoned, or the first of the pods began to wait
	Pressure    []string     `json:"pressure,omitempty"` // "short of memory"
	Roles       []string     `json:"roles,omitempty"`
	Version     string       `json:"version,omitempty"`
	Machine     bool         `json:"machine,omitempty"` // a K3D node: it reports the whole machine it shares with the others
	Capacity    k8sAmount    `json:"capacity"`
	Allocatable k8sAmount    `json:"allocatable"`
	Requested   k8sAmount    `json:"requested"` // unplaced: what they ask for together
	Limits      k8sAmount    `json:"limits"`
	Used        *k8sUsage    `json:"used,omitempty"` // nil: not measured
	Pods        []k8sNodePod `json:"pods"`
	Holds       []string     `json:"holds,omitempty"` // claims whose volume is here and whose pod is not
}

// k8sSystemNS says whether a namespace belongs to the cluster rather than to what runs on it.
func k8sSystemNS(ns string) bool {
	return strings.HasPrefix(ns, "kube-") || strings.HasPrefix(ns, "calico-") || map[string]bool{"metallb-system": true,
		"cert-manager": true, "local-path-storage": true, "tigera-operator": true, "ingress-nginx": true, "istio-system": true}[ns]
}

func k8sNodeColumns(m *k8sMoment) []k8sNodeColumn {
	pl := m.placement()
	out := make([]k8sNodeColumn, 0, len(pl.nodes)+1)
	row := func(p *k8sPodLoad) k8sNodePod {
		return k8sNodePod{UID: p.uid, System: k8sSystemNS(p.it.Metadata.Namespace), Daemon: p.daemon, Usage: pl.podUsage(m, p)}
	}
	order := func(pods []k8sNodePod) {
		sort.SliceStable(pods, func(i, j int) bool {
			a, b := pl.podAt[pods[i].UID].it, pl.podAt[pods[j].UID].it
			if a.Metadata.Namespace != b.Metadata.Namespace {
				return a.Metadata.Namespace < b.Metadata.Namespace
			}
			return a.Metadata.Name < b.Metadata.Name
		})
	}
	for _, n := range pl.nodes {
		c := k8sNodeColumn{UID: n.uid, Name: n.name, Short: n.short, Ready: n.ready, Cordoned: n.cordoned, Pressure: n.pressure,
			Version: n.version, Capacity: n.capacity, Allocatable: n.alloc, Requested: n.req, Limits: n.lim, Pods: []k8sNodePod{},
			Machine: len(pl.nodes) > 1 && strings.HasPrefix(n.name, "k3d-")}
		switch {
		case !n.ready && n.cordoned:
			c.State = "Not ready, cordoned"
		case !n.ready:
			c.State = "Not ready"
		case n.cordoned:
			c.State = "Cordoned"
		default:
			c.State = "Ready"
		}
		for _, t := range n.taints {
			if n.cordoned && t.Key == "node.kubernetes.io/unschedulable" {
				c.Since = t.TimeAdded
			}
		}
		for k := range n.labels {
			if r, ok := strings.CutPrefix(k, "node-role.kubernetes.io/"); ok && r != "" && r != "master" {
				c.Roles = append(c.Roles, r)
			}
		}
		sort.Strings(c.Roles)
		if m.Metrics != nil {
			if u, ok := m.Metrics.Nodes[n.name]; ok {
				c.Used = &u
			}
		}
		for _, p := range n.pods {
			c.Pods = append(c.Pods, row(p))
		}
		order(c.Pods)
		for _, x := range pl.claims {
			if len(x.on) != 1 || x.on[0] != n {
				continue
			}
			c.Requested.Vol += x.size
			here := false
			for _, p := range x.pods {
				here = here || p.node == n.name
			}
			if !here {
				c.Holds = append(c.Holds, x.uid)
			}
		}
		out = append(out, c)
	}
	un := k8sNodeColumn{UID: "unplaced", Name: "Not placed", Unplaced: true, Pods: []k8sNodePod{}}
	for _, p := range pl.pods {
		if p.node != "" || p.done {
			continue
		}
		r := row(p)
		if len(un.Pods) < 40 {
			r.Why = k8sFitWhy(m, p)
		}
		un.Pods = append(un.Pods, r)
		un.Requested.CPU, un.Requested.Mem, un.Requested.Pods = un.Requested.CPU+p.req.CPU, un.Requested.Mem+p.req.Mem, un.Requested.Pods+1
		if at := p.it.Metadata.CreationTimestamp; at != "" && (un.Since == "" || at < un.Since) {
			un.Since = at
		}
	}
	if len(un.Pods) > 0 {
		order(un.Pods)
		un.State = strconv.Itoa(len(un.Pods)) + plural(len(un.Pods), " pod", " pods")
		out = append(out, un)
	}
	return out
}

// ---------------------------------------------------------------- volumes

// k8sVolumeRow is one claim: where its volume is and how full.
type k8sVolumeRow struct {
	UID       string   `json:"uid"`
	Name      string   `json:"name"`
	Namespace string   `json:"namespace"`
	Node      string   `json:"node,omitempty"`
	Tied      bool     `json:"tied,omitempty"` // its pod can run on no other node
	Class     string   `json:"class,omitempty"`
	Size      int64    `json:"size,omitempty"` // what the claim was given, or asks for
	Used      int64    `json:"used,omitempty"`
	Cap       int64    `json:"cap,omitempty"`
	Shared    bool     `json:"shared,omitempty"` // a directory on the node's disk: used and cap are that disk's
	Pods      []string `json:"pods,omitempty"`
	Note      string   `json:"note,omitempty"` // why there is no fill to show
}

func k8sVolumeRows(m *k8sMoment) []k8sVolumeRow {
	pl := m.placement()
	out := make([]k8sVolumeRow, 0, len(pl.claims))
	for _, c := range pl.claims {
		u := c.use(m)
		r := k8sVolumeRow{UID: c.uid, Name: c.it.Metadata.Name, Namespace: c.it.Metadata.Namespace, Class: c.class, Size: c.size,
			Used: u.VolUsed, Cap: u.VolCap, Shared: u.VolShared, Tied: len(c.on) == 1}
		if r.Tied {
			r.Node = c.on[0].name
		}
		placed := false
		for _, p := range c.pods {
			r.Pods = append(r.Pods, p.uid)
			placed = placed || p.node != ""
			if r.Node == "" {
				r.Node = p.node
			}
		}
		switch {
		case c.phase == "Lost":
			r.Note = "its volume is gone"
		case c.tied && len(c.on) == 0 && len(pl.nodes) > 0:
			r.Note = "on a node that is not in the cluster"
		case c.volume == "" && c.phase != "Bound":
			r.Note = "no volume yet"
		case !placed:
			r.Note = "not mounted"
		case r.Cap == 0:
			r.Note = "not measured"
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// ---------------------------------------------------------------- risks

// k8sRisk is something the layout would not survive. A note, never a tone.
type k8sRisk struct {
	Kind   string   `json:"kind"` // writes | together | memory | volume | room | budget
	Text   string   `json:"text"`
	Detail string   `json:"detail,omitempty"`
	UIDs   []string `json:"uids,omitempty"`
}

// k8sCrew is the pods that do one job together: a workload's, or a database cluster's members
// when its operator gives each member a workload of its own.
type k8sCrew struct {
	name     string
	ns       string
	want     int  // how many there should be
	quorum   bool // its members take writes only while a majority is there
	data     bool // the pods hold a database
	pods     []*k8sPodLoad
	uids     []string // its workloads
	system   bool
	hasOwner map[string]bool
}

// k8sDBKind is what a database pod's labels say of it: the group it is a member of, whether it
// holds data, and whether that group needs a majority to take writes.
func k8sDBKind(m *k8sMoment, it *k3dRawItem) (group string, data, quorum bool) {
	l := it.Metadata.Labels
	inst, comp := l["app.kubernetes.io/instance"], strings.ToLower(l["app.kubernetes.io/component"])
	switch l["app.kubernetes.io/name"] {
	case "percona-xtradb-cluster":
		if comp == "pxc" {
			return inst + "-pxc", true, true
		}
	case "percona-server-mongodb":
		rs := l["app.kubernetes.io/replset"]
		if rs == "" || comp == "mongos" {
			return "", false, false
		}
		if strings.Contains(comp, "nonvoting") {
			return "", true, false
		}
		return inst + "-" + rs, comp != "arbiter", true
	case "percona-server-mysql", "percona-server":
		if comp != "mysql" && comp != "database" {
			return "", false, false
		}
		var s struct {
			MySQL struct {
				ClusterType string `json:"clusterType"`
			} `json:"mysql"`
		}
		if cr := m.find("PerconaServerMySQL", it.Metadata.Namespace, inst); cr != nil {
			json.Unmarshal(cr.Spec, &s)
		}
		if s.MySQL.ClusterType == "async" {
			return inst + "-mysql", true, false
		}
		return inst + "-mysql", true, true
	}
	if c := l["cnpg.io/cluster"]; c != "" && (l["cnpg.io/podRole"] == "instance" || l["cnpg.io/instanceName"] != "") {
		return c, true, false
	}
	if c := l["postgres-operator.crunchydata.com/cluster"]; c != "" && l["postgres-operator.crunchydata.com/data"] == "postgres" {
		return c, true, false
	}
	return "", false, false
}

// k8sWorkloadOf follows a pod's owners to the object somebody made: a ReplicaSet to its
// Deployment. nil for a pod nothing keeps, and for one-off and one-per-node pods.
func k8sWorkloadOf(m *k8sMoment, it *k3dRawItem) *k3dRawItem {
	for range 4 {
		var up *k3dRawItem
		for _, o := range it.Metadata.OwnerReferences {
			if o.Kind == "DaemonSet" || o.Kind == "Job" || o.Kind == "Node" {
				return nil
			}
			if x := m.item(o.UID); x != nil {
				up = x
			} else if x := m.find(o.Kind, it.Metadata.Namespace, o.Name); x != nil {
				up = x
			}
		}
		if up == nil {
			break
		}
		it = up
		if it.Kind != "ReplicaSet" {
			return it
		}
	}
	if it.Kind == "Pod" {
		return nil
	}
	return it
}

func k8sCrews(m *k8sMoment) []*k8sCrew {
	pl, at := m.placement(), map[string]*k8sCrew{}
	var out []*k8sCrew
	for _, p := range pl.pods {
		if p.done {
			continue
		}
		w := k8sWorkloadOf(m, p.it)
		group, data, quorum := k8sDBKind(m, p.it)
		if w == nil {
			continue
		}
		name := w.Metadata.Name
		key := w.Kind + "/" + p.it.Metadata.Namespace + "/" + name
		if group != "" {
			name, key = group, "db/"+p.it.Metadata.Namespace+"/"+group
		}
		c := at[key]
		if c == nil {
			c = &k8sCrew{name: name, ns: p.it.Metadata.Namespace, system: k8sSystemNS(p.it.Metadata.Namespace), hasOwner: map[string]bool{}}
			at[key] = c
			out = append(out, c)
		}
		c.pods = append(c.pods, p)
		c.data = c.data || data
		c.quorum = c.quorum || quorum
		if uid := k8sUID(w); !c.hasOwner[uid] {
			c.hasOwner[uid] = true
			c.uids = append(c.uids, uid)
			var s struct{ Replicas, Instances *int }
			json.Unmarshal(w.Spec, &s)
			switch {
			case s.Replicas != nil:
				c.want += *s.Replicas
			case s.Instances != nil && strings.EqualFold(w.Kind, "Cluster"):
				c.want += *s.Instances
			}
		}
	}
	for _, c := range out {
		c.want = max(c.want, len(c.pods))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ns+"/"+out[i].name < out[j].ns+"/"+out[j].name })
	return out
}

func k8sLayoutRisks(m *k8sMoment) []k8sRisk {
	pl, crews := m.placement(), k8sCrews(m)
	out := []k8sRisk{}
	add := func(kind, text, detail string, uids ...string) {
		out = append(out, k8sRisk{Kind: kind, Text: text, Detail: detail, UIDs: uids})
	}
	for _, c := range crews {
		if !c.system {
			pl.crewRisks(c, add)
		}
	}
	for _, c := range crews {
		if c.data {
			k8sMemoryRisks(m, c, add)
		}
	}
	pl.volumeRisks(m, crews, add)
	pl.roomRisks(add)
	budgetRisks(m, crews, add)
	return out
}

type k8sAddRisk func(kind, text, detail string, uids ...string)

// crewRisks: what losing one node does to a set of pods.
func (pl *k8sPlacement) crewRisks(c *k8sCrew, add k8sAddRisk) {
	placed, up := map[string]int{}, 0
	upOn := map[string]int{}
	var uids []string
	for _, p := range c.pods {
		uids = append(uids, p.uid)
		if p.node == "" {
			continue
		}
		placed[p.node]++
		if p.ready && !p.gone {
			up++
			upOn[p.node]++
		}
	}
	noun := "pod"
	if c.data {
		noun = "member"
	}
	if len(placed) == 1 && len(c.pods) > 1 {
		for node, n := range placed {
			who := "Every " + noun + " of " + c.name
			if n < len(c.pods) {
				who = "Every " + noun + " of " + c.name + " that has a node"
			}
			detail := "Losing that node takes " + map[bool]string{true: "both", false: "all " + strconv.Itoa(n)}[n == 2] + " at once"
			if n == 1 {
				detail = "Losing that node takes the only one running"
			}
			if c.data {
				detail += ", and the database with " + plural(n, "it", "them")
			}
			detail += "."
			if len(pl.nodes) == 1 {
				detail += " This cluster has one node, so there is nowhere else to put " + plural(n, "it", "them") + "."
			}
			add("together", who+" runs on "+node, detail, append(uids, pl.uidOf(node))...)
		}
		return
	}
	if !c.quorum || up == 0 {
		return
	}
	need := c.want/2 + 1
	var stop []string
	for node, n := range upOn {
		if up >= need && up-n < need {
			stop = append(stop, node)
		}
	}
	if len(stop) == 0 && up >= need {
		return
	}
	sort.Strings(stop)
	are := strconv.Itoa(up) + " of " + strconv.Itoa(c.want) + plural(c.want, " member is ready", " members are ready")
	if c.want > 1 && up == 1 {
		are = "1 of " + strconv.Itoa(c.want) + " members is ready"
	}
	if up < need {
		add("writes", c.name+" is short of a majority", are+", and a majority is "+strconv.Itoa(need)+
			". If the others did not leave cleanly, what is left takes no writes.", uids...)
		return
	}
	where := stop[0]
	if len(stop) > 1 {
		where = "any one of " + k8sNames(stop, 4)
	}
	if len(stop) == 2 {
		where = stop[0] + " or " + stop[1]
	}
	detail := strings.ToUpper(are[:1]) + are[1:] + "."
	if c.want == 1 {
		detail = "It has one member, so nothing takes over."
	} else {
		detail += " Writes need " + strconv.Itoa(need) + ", so there is none to spare."
		if up == c.want {
			detail = "More members run there than the rest can do without: writes need " + strconv.Itoa(need) + " of " + strconv.Itoa(c.want) + "."
		}
	}
	for _, n := range stop {
		uids = append(uids, pl.uidOf(n))
	}
	add("writes", "Losing "+where+" now stops writes to "+c.name, detail, uids...)
}

func (pl *k8sPlacement) uidOf(node string) string {
	if n := pl.nodeAt[node]; n != nil {
		return n.uid
	}
	return ""
}

// k8sMemNear is the share of its limit from which a database container is worth a note.
const k8sMemNear = 0.8

func k8sMemoryRisks(m *k8sMoment, c *k8sCrew, add k8sAddRisk) {
	pl := m.placement()
	for _, p := range c.pods {
		u := pl.podUsage(m, p)
		if u.ContMemLimit == 0 {
			continue
		}
		share := float64(u.ContMem) / float64(u.ContMemLimit)
		trend, known := k8sMemTrendOf(m, p.uid, u.Cont, u.ContMemLimit)
		soon := known && trend.Left > 0 && trend.Left < 2*time.Hour && share > 0.5
		if share < k8sMemNear && !soon {
			continue
		}
		pct := func(v int64) string {
			return strconv.Itoa(int(100*float64(v)/float64(u.ContMemLimit)+0.5)) + " %"
		}
		who := p.it.Metadata.Name
		if k8sRolesOf(m)[p.uid].Writer {
			who += ", the writer,"
		}
		detail := k8sMemText(u.ContMem) + " of " + k8sMemText(u.ContMemLimit) + " in container " + u.Cont + "."
		switch {
		case known && trend.Left > 0:
			detail += " Up from " + pct(trend.From) + " " + k8sSpan(trend.Since) + " earlier. At this rate it reaches the limit in about " + k8sSpan(trend.Left) + ", and the container is killed there."
		case known:
			detail += " It has not grown over the last " + k8sSpan(trend.Since) + "."
		default:
			detail += " At the limit the container is killed. There are not enough samples yet to say whether it is growing."
		}
		add("memory", who+" is at "+pct(u.ContMem)+" of its memory limit", detail, p.uid)
	}
}

// k8sSpan prints a rough length of time: "50 min", "3 h".
func k8sSpan(d time.Duration) string {
	min := int(d.Minutes() + 0.5)
	switch {
	case min < 1:
		return "a minute"
	case min < 20:
		return strconv.Itoa(min) + " min"
	case min < 100:
		return strconv.Itoa((min+2)/5*5) + " min"
	}
	return strconv.Itoa((min+30)/60) + " h"
}

func (pl *k8sPlacement) volumeRisks(m *k8sMoment, crews []*k8sCrew, add k8sAddRisk) {
	for _, c := range pl.claims {
		if c.tied && len(c.on) == 0 && len(pl.nodes) > 0 {
			add("volume", "The volume of "+c.it.Metadata.Name+" is on a node that is not in the cluster",
				"No node here matches what the volume asks for, so a pod that uses it cannot start.", c.uid)
		}
	}
	if len(pl.nodes) < 2 {
		return
	}
	crewOf := map[string]*k8sCrew{}
	for _, c := range crews {
		for _, p := range c.pods {
			crewOf[p.uid] = c
		}
	}
	type held struct {
		name  string
		uids  []string
		nodes map[string]bool
		class string
	}
	at, order := map[string]*held{}, []*held{}
	for _, c := range pl.claims {
		if len(c.on) != 1 || len(c.pods) == 0 {
			continue
		}
		name := c.pods[0].it.Metadata.Name
		if w := crewOf[c.pods[0].uid]; w != nil {
			name = w.name
		}
		key := c.it.Metadata.Namespace + "/" + name
		h := at[key]
		if h == nil {
			h = &held{name: name, nodes: map[string]bool{}, class: c.class}
			at[key] = h
			order = append(order, h)
		}
		h.uids = append(h.uids, c.uid)
		h.nodes[c.on[0].name] = true
	}
	for _, h := range order {
		class := ""
		if h.class != "" {
			class = " (storage class " + h.class + ")"
		}
		if n := len(h.uids); n == 1 {
			add("volume", h.name+" can run only on "+sortedBoolKeys(h.nodes)[0], "Its volume"+class+" exists on that node alone. If the node goes away, the pod waits for it.", h.uids...)
		} else {
			add("volume", "The pods of "+h.name+" cannot change nodes", "Each of their "+strconv.Itoa(n)+" volumes"+class+" exists on one node alone. If that node goes away, the pod waits for it.", h.uids...)
		}
	}
}

// roomRisks: nodes whose pods the others could not take over.
func (pl *k8sPlacement) roomRisks(add k8sAddRisk) {
	if len(pl.nodes) < 2 {
		return
	}
	for _, n := range pl.nodes {
		var ask, free k8sAmount
		for _, p := range n.pods {
			if !p.daemon {
				ask.CPU, ask.Mem, ask.Pods = ask.CPU+p.req.CPU, ask.Mem+p.req.Mem, ask.Pods+1
			}
		}
		others := 0
		for _, o := range pl.nodes {
			if o == n || !o.ready || o.cordoned {
				continue
			}
			others++
			free.CPU, free.Mem, free.Pods = free.CPU+max64(0, o.alloc.CPU-o.req.CPU), free.Mem+max64(0, o.alloc.Mem-o.req.Mem), free.Pods+max64(0, o.alloc.Pods-o.req.Pods)
		}
		if ask.Pods == 0 {
			continue
		}
		if others == 0 {
			add("room", "No other node can take over the pods of "+n.name, "Every other node is cordoned or not ready.", n.uid)
			continue
		}
		var short []string
		if ask.Mem > free.Mem {
			short = append(short, "for "+k8sMemText(ask.Mem)+" of memory, and the others have "+k8sMemText(free.Mem)+" free")
		}
		if ask.CPU > free.CPU {
			short = append(short, "for "+k8sCPUText(ask.CPU)+", and the others have "+k8sCPUText(free.CPU)+" free")
		}
		if ask.Pods > free.Pods {
			short = append(short, "for "+strconv.FormatInt(ask.Pods, 10)+" places, and the others have "+strconv.FormatInt(free.Pods, 10)+" left")
		}
		if len(short) > 0 {
			add("room", "The other nodes could not take over the pods of "+n.name, "They ask "+strings.Join(short, "; ")+".", n.uid)
		}
	}
}

// budgetRisks: workloads a drain may empty.
func budgetRisks(m *k8sMoment, crews []*k8sCrew, add k8sAddRisk) {
	covered := map[string]bool{}
	for _, e := range m.graph() {
		if e.Type == edgeSelects {
			if it := m.item(e.From); it != nil && it.Kind == "PodDisruptionBudget" {
				covered[e.To] = true
			}
		}
	}
	var names, uids []string
	for _, c := range crews {
		if c.system || c.want < 2 {
			continue
		}
		has := false
		for _, p := range c.pods {
			has = has || covered[p.uid]
		}
		if !has {
			names, uids = append(names, c.name), append(uids, c.uids...)
		}
	}
	if len(names) > 0 {
		add("budget", k8sNames(names, 3)+plural(len(names), " has", " have")+" no disruption budget",
			"Nothing stops a node drain from taking several of "+plural(len(names), "its", "their")+" pods at the same time.", uids...)
	}
}
