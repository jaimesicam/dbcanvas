package main

import (
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"sigs.k8s.io/yaml"
)

// opscompare.go: two captures of a cluster read together: which problems are new, still there and gone,
// what is different that matters, and which of it changed first. The objects themselves are compared,
// field by field, by Kubernetes States (k8scompare.go); here only what somebody would act on is kept.

// opsComparison is the answer of GET /api/opsummary/compare. A is the earlier capture, B the later one.
type opsComparison struct {
	A         opsCompareSide      `json:"a"`
	B         opsCompareSide      `json:"b"`
	Backwards bool                `json:"backwards,omitempty"` // asked for with the later one first
	Pairs     []opsComparePair    `json:"pairs"`               // every cluster of either capture
	Cluster   string              `json:"cluster"`             // the picked pair's id, or "all"
	Same      string              `json:"same"`                // uid | again | other | mixed | none: how the clusters were matched
	Apart     int64               `json:"apart"`               // ms
	Line      string              `json:"line"`                // "4 hours apart · same cluster (…) · same operator and images"
	Account   []opsCompareText    `json:"account"`
	Plain     string              `json:"plain"`
	New       []opsCompareProblem `json:"new"`
	Still     []opsCompareProblem `json:"still"`
	Gone      []opsCompareProblem `json:"gone"`
	Rows      []opsDiffRow        `json:"rows"`
	Left      int                 `json:"left,omitempty"` // rows not sent
	Settings  int                 `json:"settings"`       // how many settings somebody changed
	FirstSay  string              `json:"firstSay"`       // about the marked row, or why none is marked
	FirstAt   int64               `json:"firstAt,omitempty"`
	Config    []opsConfigDiff     `json:"config"`
	Images    []opsImageDiff      `json:"images"`
	ImagesSay string              `json:"imagesSay"`
	Messages  []opsMsgDiff        `json:"messages"`
	MsgSay    string              `json:"messagesSay"`
	Notes     []string            `json:"notes"` // what the two captures cannot tell
}

type opsCompareSide struct {
	Src  string `json:"src"`
	Name string `json:"name"`
	Note string `json:"note,omitempty"`
	At   int64  `json:"at"`
}

// opsComparePair is a cluster of one capture and what it is in the other.
type opsComparePair struct {
	ID    string `json:"id"` // the later capture's cluster id; the earlier one's for a cluster that is gone
	Label string `json:"label"`
	A     string `json:"a,omitempty"`
	B     string `json:"b,omitempty"`
	How   string `json:"how"` // uid | again (same name, made anew) | name (no uid to compare) | other | new | gone
	Text  string `json:"text"`
}

// opsCompareText is a piece of the account. Src says in which capture its problem is.
type opsCompareText struct {
	opsText
	Src string `json:"src,omitempty"`
}

type opsCompareProblem struct {
	ID       string  `json:"id"`
	Src      string  `json:"src"`
	Sig      string  `json:"sig"`
	Title    string  `json:"title"`
	Detail   string  `json:"detail"`
	Severity string  `json:"severity"`
	Was      string  `json:"was,omitempty"` // its severity before, when that changed
	Since    int64   `json:"since,omitempty"`
	Now      bool    `json:"now"`
	Cluster  string  `json:"cluster,omitempty"`
	Obj      *opsRef `json:"obj,omitempty"`
	Aside    bool    `json:"aside,omitempty"`
	Unsure   bool    `json:"unsure,omitempty"` // the later capture does not hold what would show it
}

// opsDiffRow is one difference that matters.
type opsDiffRow struct {
	ID      string   `json:"id"`
	Cat     string   `json:"cat"`
	State   string   `json:"state"` // changed | new | gone
	Obj     opsRef   `json:"obj"`   // as the later capture names it; the earlier one for what is gone
	Was     string   `json:"was,omitempty"`
	Field   string   `json:"field"`
	In      string   `json:"in,omitempty"` // the file inside a ConfigMap, or the block of settings, it was read from
	A       string   `json:"a"`            // "" when it was not there
	B       string   `json:"b"`
	Tone    string   `json:"tone"`              // good | warn | bad | change | none
	At      int64    `json:"at,omitempty"`      // when it changed
	By      bool     `json:"by,omitempty"`      // At is the latest it can have been, not the moment
	How     string   `json:"how,omitempty"`     // where At was read
	Set     bool     `json:"set,omitempty"`     // a setting somebody changed
	Follows string   `json:"follows,omitempty"` // the row of the setting it was made from
	First   bool     `json:"first,omitempty"`   // the earliest change
	CiteA   *opsCite `json:"citeA,omitempty"`
	CiteB   *opsCite `json:"citeB,omitempty"`

	a, b     *opsObj
	path     string
	grace    int64 // ms a pod has to stop: how long before At the change can have been at work
	rendered bool  // made by the operator
	block    bool  // a whole part of a document
}

type opsConfigDiff struct {
	Title string        `json:"title"`
	Obj   opsRef        `json:"obj"`
	File  string        `json:"file,omitempty"`
	State string        `json:"state"`
	Lines []k8sDiffLine `json:"lines"`
	Cut   bool          `json:"cut,omitempty"`
}

type opsImageDiff struct {
	Obj       opsRef `json:"obj"`
	Container string `json:"container"`
	A         string `json:"a"`
	B         string `json:"b"`
	Digest    bool   `json:"digest,omitempty"` // the same tag, another image behind it
}

type opsMsgDiff struct {
	State   string   `json:"state"` // new | gone | rate
	Level   string   `json:"level"`
	Message string   `json:"message"`
	A       int      `json:"a"`
	B       int      `json:"b"`
	RateA   float64  `json:"rateA,omitempty"` // an hour
	RateB   float64  `json:"rateB,omitempty"`
	First   int64    `json:"first,omitempty"`
	Src     string   `json:"src"` // the capture Cite is of
	Cite    *opsCite `json:"cite,omitempty"`
}

const (
	opsCatConfig   = "Configuration"
	opsCatImage    = "Image"
	opsCatResource = "Resource"
	opsCatWorkload = "Workload"
	opsCatPod      = "Pod"
	opsCatDB       = "Database"
	opsCatOperator = "Operator"
	opsCatBackup   = "Backup"
	opsCatStorage  = "Storage"
	opsCatCert     = "Certificate"
	opsCatNode     = "Node"
)

var opsCmpCatRank = map[string]int{opsCatConfig: 0, opsCatImage: 1, opsCatResource: 2, opsCatWorkload: 3, opsCatPod: 4, opsCatDB: 5,
	opsCatOperator: 6, opsCatBackup: 7, opsCatStorage: 8, opsCatCert: 9, opsCatNode: 10}
var opsCmpToneRank = map[string]int{"bad": 0, "warn": 1, "change": 2, "good": 3, "none": 4}

const opsCmpRowsMax = 400

// ---------------------------------------------------------------- pairing

// opsPairing is the two captures with their objects paired.
type opsPairing struct {
	a, b    *opsCase
	pairs   []opsComparePair
	pick    string
	other   bool        // different clusters: no history joins them
	rename  [][2]string // cluster names, the earlier's and the later's
	nsOf    map[string]string
	partner map[*opsObj]*opsObj // later → earlier
	taken   map[*opsObj]bool    // earlier ones that have a partner
	rows    []*opsDiffRow
	notes   []string
	skip    map[string]bool // kinds only one of the two can hold
	revOf   map[*opsObj]opsCmpWhenRead
}

type opsCmpWhenRead struct {
	at  int64
	by  bool
	how string
}

// opsCmpUIDs are the uids of a capture's objects by address. Newer collectors leave the uid off the object
// itself; what it owns and what is bound to it still name it.
func opsCmpUIDs(c *opsCase) map[string]string {
	return opsMemo(c, "compare.uids", func() map[string]string {
		out := map[string]string{}
		put := func(kind, ns, name, uid string) {
			if name != "" && uid != "" && out[k8sRefKey(kind, ns, name)] == "" {
				out[k8sRefKey(kind, ns, name)] = uid
			}
		}
		for _, o := range c.Objs {
			put(o.Kind, o.Metadata.Namespace, o.Metadata.Name, o.Metadata.UID)
		}
		for _, o := range c.Objs {
			for _, r := range o.Metadata.OwnerReferences {
				ns := o.Metadata.Namespace
				if k8sClusterScoped[r.Kind] {
					ns = ""
				}
				put(r.Kind, ns, r.Name, r.UID)
			}
			if o.Kind == "PersistentVolume" {
				put("PersistentVolumeClaim", o.Str("spec.claimRef.namespace"), o.Str("spec.claimRef.name"), o.Str("spec.claimRef.uid"))
			}
			if o.Kind == "EndpointSlice" {
				for _, e := range opsList(o.Get("endpoints")) {
					t, _ := e["targetRef"].(map[string]any)
					put(opsText1(t["kind"]), opsText1(t["namespace"]), opsText1(t["name"]), opsText1(t["uid"]))
				}
			}
		}
		// Not from the events: those of a name can be of the object that had it before.
		return out
	})
}

func opsCmpUID(c *opsCase, o *opsObj) string {
	return opsCmpUIDs(c)[k8sRefKey(o.Kind, o.Metadata.Namespace, o.Metadata.Name)]
}

// opsCmpBorn is when an object was made. Where the collector left its creation time off, a pod's is when
// it was given its node or first seen by it, and a ReplicaSet's the first of its pods' (by: the latest it can have been).
func opsCmpBorn(c *opsCase, o *opsObj) (at int64, by bool) {
	if at = o.Created(); at > 0 {
		return at, false
	}
	least := func(t int64) {
		if t > 0 && (at == 0 || t < at) {
			at = t
		}
	}
	switch o.Kind {
	case "Pod":
		least(opsMS(o.Str("status.startTime")))
		least(opsMS(o.Str("status.conditions[type=PodScheduled].lastTransitionTime")))
	case "Job":
		return opsMS(o.Str("status.startTime")), false
	case "ReplicaSet":
		for _, pod := range c.Kind("Pod") {
			for _, r := range pod.Metadata.OwnerReferences {
				if r.Kind == "ReplicaSet" && r.Name == o.Metadata.Name && pod.Metadata.Namespace == o.Metadata.Namespace {
					t, _ := opsCmpBorn(c, pod)
					least(t)
				}
			}
		}
		return at, true
	}
	return at, false
}

// opsCmpClusterUID is the uid of a cluster's custom resource, "" when the capture does not hold it.
func opsCmpClusterUID(c *opsCase, cl *opsCluster) string {
	if cl.Obj == nil {
		return ""
	}
	return opsCmpUIDs(c)[k8sRefKey(cl.Obj.Kind, cl.Obj.NS, cl.Obj.Name)]
}

// opsCmpPairClusters matches the clusters of two captures: by the custom resource's uid, then by name, then
// the ones that are left when there is one of an engine on each side.
func opsCmpPairClusters(a, b *opsCase) []opsComparePair {
	out := []opsComparePair{}
	taken := map[string]bool{}
	type want func(x, y *opsCluster) bool
	how := map[string]string{} // later id → how
	with := map[string]*opsCluster{}
	try := func(name string, f want) {
		for i := range b.clusters {
			y := &b.clusters[i]
			if with[y.ID] != nil {
				continue
			}
			for j := range a.clusters {
				x := &a.clusters[j]
				if !taken[x.ID] && f(x, y) {
					taken[x.ID], with[y.ID], how[y.ID] = true, x, name
					break
				}
			}
		}
	}
	try("uid", func(x, y *opsCluster) bool {
		return opsCmpClusterUID(a, x) != "" && opsCmpClusterUID(a, x) == opsCmpClusterUID(b, y)
	})
	try("again", func(x, y *opsCluster) bool {
		return x.ID == y.ID && opsCmpClusterUID(a, x) != "" && opsCmpClusterUID(b, y) != ""
	})
	try("name", func(x, y *opsCluster) bool { return x.ID == y.ID })
	left := func(c *opsCase, free func(string) bool, eng string) (n int) {
		for i := range c.clusters {
			if free(c.clusters[i].ID) && c.clusters[i].Engine == eng && c.clusters[i].Obj != nil {
				n++
			}
		}
		return n
	}
	try("other", func(x, y *opsCluster) bool {
		return x.Obj != nil && y.Obj != nil && x.Engine == y.Engine &&
			left(a, func(id string) bool { return !taken[id] }, x.Engine) == 1 && left(b, func(id string) bool { return with[id] == nil }, x.Engine) == 1
	})
	say := map[string]string{
		"uid":   "the same cluster: the custom resource's uid matches",
		"again": "the same name, and another custom resource: the cluster was deleted and made again, or this is another Kubernetes cluster",
		"name":  "matched by name: the captures do not hold the uid to be sure by",
	}
	for i := range b.clusters {
		y := &b.clusters[i]
		p := opsComparePair{ID: y.ID, Label: y.Label, B: y.ID, How: "new", Text: "not in the earlier capture"}
		if x := with[y.ID]; x != nil {
			p.A, p.How, p.Text = x.ID, how[y.ID], say[how[y.ID]]
			if p.How == "other" {
				p.Text = "a different cluster: " + x.Label + " before, " + y.Label + " after"
			}
		}
		out = append(out, p)
	}
	for i := range a.clusters {
		if x := &a.clusters[i]; !taken[x.ID] {
			out = append(out, opsComparePair{ID: x.ID, Label: x.Label, A: x.ID, How: "gone", Text: "not in the later capture"})
		}
	}
	return out
}

func (p *opsPairing) pairOf(id string) *opsComparePair {
	for i := range p.pairs {
		if q := &p.pairs[i]; q.ID == id || q.A == id || q.B == id {
			return q
		}
	}
	return nil
}

// in says whether an object belongs to what was picked.
func (p *opsPairing) in(c *opsCase, o *opsObj) bool {
	cl := c.pickOf[k8sUID(o.k3dRawItem)]
	q := p.pairOf(p.pick)
	if q == nil || cl == "" {
		return true
	}
	if c == p.a {
		return cl == q.A
	}
	return cl == q.B
}

// asLater writes a name of the earlier capture as the later one would, when the clusters have different names.
func (p *opsPairing) asLater(s string) string {
	for _, r := range p.rename {
		if r[0] == r[1] || !strings.Contains(s, r[0]) {
			continue
		}
		var out strings.Builder
		for {
			i := strings.Index(s, r[0])
			if i < 0 {
				break
			}
			end := i + len(r[0])
			word := func(c byte) bool { return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' }
			whole := (i == 0 || !word(s[i-1])) && (end == len(s) || !word(s[end]))
			out.WriteString(s[:i])
			if whole {
				out.WriteString(r[1])
			} else {
				out.WriteString(r[0])
			}
			s = s[end:]
		}
		s = out.String() + s
	}
	return s
}

func (p *opsPairing) nsLater(ns string) string {
	if to, ok := p.nsOf[ns]; ok {
		return to
	}
	return ns
}

// opsCmpMadeUp is a piece of a name Kubernetes or an operator makes up. The letters are the ones
// Kubernetes picks from: no vowels, no 0, 1 or 3.
var opsCmpMadeUp = regexp.MustCompile(`^[bcdfghjklmnpqrstvwxz2456789]{4,10}$`)

// family names an object by what made it, without the made-up part of its name: the pods of a
// Deployment are one family through every ReplicaSet.
func (c *opsCase) family(o *opsObj) string {
	for _, r := range o.Metadata.OwnerReferences {
		if !r.Controller && len(o.Metadata.OwnerReferences) > 1 {
			continue
		}
		switch r.Kind {
		case "ReplicaSet":
			name := r.Name
			if rs := c.Obj("ReplicaSet", o.Metadata.Namespace, r.Name); rs != nil && len(rs.Metadata.OwnerReferences) > 0 {
				name = rs.Metadata.OwnerReferences[0].Name
			} else if i := strings.LastIndex(name, "-"); i > 0 {
				name = name[:i]
			}
			return o.Kind + " of Deployment " + name
		case "DaemonSet":
			return o.Kind + " of DaemonSet " + r.Name + " on " + o.Str("spec.nodeName")
		case "Deployment":
			return o.Kind + " of Deployment " + r.Name
		}
	}
	parts := strings.Split(o.Metadata.Name, "-")
	for i, s := range parts {
		if i > 0 && opsCmpMadeUp.MatchString(s) {
			parts[i] = "*"
		}
	}
	return o.Kind + " " + strings.Join(parts, "-")
}

// Kinds that say nothing here: they change by themselves, are made from something that is compared,
// or belong to Kubernetes itself.
var opsCmpKindsLeft = func() map[string]bool {
	m := map[string]bool{}
	for _, k := range strings.Fields(`Event Lease Endpoints EndpointSlice ControllerRevision ReplicaSet CSINode CSIDriver CSIStorageCapacity APIService FlowSchema
		PriorityLevelConfiguration ClusterTrustBundle IPAddress ServiceCIDR HelmChart HelmChartConfig Addon ETCDSnapshotFile CustomResourceDefinition ServiceAccount RuntimeClass
		ServiceL2Status ServiceBGPStatus Ipaddress Servicecidr Clustertrustbundle CertificateRequest Order Challenge ReplicationController ComponentStatus
		ValidatingAdmissionPolicy ValidatingAdmissionPolicyBinding PodMetrics NodeMetrics VolumeAttachment`) {
		m[strings.ToLower(k)] = true
	}
	return m
}()

// opsCmpKindsIn are the kinds a capture has a list of, empty or not.
func opsCmpKindsIn(c *opsCase) map[string]bool {
	out := map[string]bool{}
	for _, f := range k3dReadArchiveLayout(c.Files).Resources {
		out[strings.ToLower(k3dResourceKind(f))] = true
	}
	for _, o := range c.Objs {
		out[strings.ToLower(o.Kind)] = true
	}
	return out
}

func opsCmpPair(a, b *opsCase, pick string) *opsPairing {
	p := &opsPairing{a: a, b: b, pairs: opsCmpPairClusters(a, b), pick: "all", nsOf: map[string]string{}, partner: map[*opsObj]*opsObj{},
		taken: map[*opsObj]bool{}, skip: map[string]bool{}, revOf: map[*opsObj]opsCmpWhenRead{}}
	if q := p.pairOf(pick); q != nil {
		p.pick = q.ID
	} else if len(p.pairs) == 1 {
		p.pick = p.pairs[0].ID
	}
	matched := 0
	for _, q := range p.pairs {
		if p.pick != "all" && q.ID != p.pick || q.A == "" || q.B == "" {
			continue
		}
		x, y := a.Cluster(q.A), b.Cluster(q.B)
		if q.How == "uid" || q.How == "name" {
			matched++
		}
		p.nsOf[x.NS] = y.NS
		if x.Obj != nil && y.Obj != nil {
			p.rename = append(p.rename, [2]string{x.Obj.Name, y.Obj.Name})
		}
	}
	p.other = matched == 0

	// What only one of the two captures lists cannot be new or gone.
	ka, kb := opsCmpKindsIn(a), opsCmpKindsIn(b)
	none := func(c *opsCase, k string) bool { return len(c.Kind(k)) == 0 }
	for _, k := range []string{"Node", "StorageClass"} { // a kubeconfig that may not list them leaves an empty file
		if none(a, k) != none(b, k) {
			p.skip[strings.ToLower(k)] = true
		}
	}
	// Older collectors write an empty list for a kind with no object, newer ones no file at all.
	lists := func(c *opsCase, l map[string]bool, k string) bool {
		if l[k] {
			return true
		}
		newer := false
		for f := range c.Files {
			newer = newer || strings.HasPrefix(f, "cluster-scope/")
		}
		said := strings.ToLower(string(c.Files["errors.txt"]))
		return newer && !(strings.Contains(said, "forbidden") && strings.Contains(said, k))
	}
	missing := func(c, oth *opsCase, has, not map[string]bool, which string) {
		var l []string
		for _, o := range c.Objs {
			k := strings.ToLower(o.Kind)
			if (has[k] && !lists(oth, not, k) || p.skip[k] && !none(c, o.Kind)) && !opsCmpKindsLeft[k] && !slices.Contains(l, o.Kind) {
				l = append(l, o.Kind)
				p.skip[k] = true
			}
		}
		if len(l) > 0 {
			sort.Strings(l)
			p.notes = append(p.notes, "The "+which+" capture has no list of "+k8sSomeOf(l, 6)+", so what the other one has of "+plural(len(l), "that kind", "those kinds")+" is not compared.")
		}
	}
	missing(b, a, kb, ka, "earlier")
	missing(a, b, ka, kb, "later")

	// By uid, then by name, then by family. An object that kept its uid is never taken by a namesake.
	join := func(x, y *opsObj) { p.partner[y], p.taken[x] = x, true }
	byUID := map[string]*opsObj{}
	for _, x := range a.Objs {
		if uid := opsCmpUID(a, x); uid != "" && byUID[uid] == nil {
			byUID[uid] = x
		}
	}
	for _, y := range b.Objs {
		if uid := opsCmpUID(b, y); uid != "" {
			if x := byUID[uid]; x != nil && x.Kind == y.Kind && !p.taken[x] {
				join(x, y)
			}
		}
	}
	at := map[string]*opsObj{}
	for _, x := range a.Objs {
		if !p.taken[x] {
			at[k8sRefKey(x.Kind, p.nsLater(x.Metadata.Namespace), p.asLater(x.Metadata.Name))] = x
		}
	}
	for _, y := range b.Objs {
		if p.partner[y] == nil {
			if x := at[k8sRefKey(y.Kind, y.Metadata.Namespace, y.Metadata.Name)]; x != nil && !p.taken[x] {
				join(x, y)
			}
		}
	}
	type fam struct{ a, b []*opsObj }
	fams, order := map[string]*fam{}, []string{}
	put := func(key string) *fam {
		if fams[key] == nil {
			fams[key] = &fam{}
			order = append(order, key)
		}
		return fams[key]
	}
	for _, x := range a.Objs {
		if !p.taken[x] {
			f := put(p.nsLater(x.Metadata.Namespace) + "/" + p.asLater(a.family(x)))
			f.a = append(f.a, x)
		}
	}
	for _, y := range b.Objs {
		if p.partner[y] == nil {
			f := put(y.Metadata.Namespace + "/" + b.family(y))
			f.b = append(f.b, y)
		}
	}
	for _, key := range order {
		f := fams[key]
		for _, l := range [][]*opsObj{f.a, f.b} {
			sort.SliceStable(l, func(i, j int) bool {
				c := a
				if len(f.b) > 0 && l[0] == f.b[0] {
					c = b
				}
				s, _ := opsCmpBorn(c, l[i])
				t, _ := opsCmpBorn(c, l[j])
				return s < t
			})
		}
		for i := 0; i < min(len(f.a), len(f.b)); i++ {
			join(f.a[i], f.b[i])
		}
	}
	if p.other { // the operator can live in another namespace there
		for _, y := range b.Objs {
			if p.partner[y] != nil || !opsIsOperator(y) {
				continue
			}
			for _, x := range a.Objs {
				if !p.taken[x] && x.Kind == y.Kind && (x.Metadata.Name == y.Metadata.Name || a.family(x) == b.family(y)) {
					join(x, y)
					break
				}
			}
		}
	}
	return p
}

// ---------------------------------------------------------------- values

// opsCmpFlatten lists a document's values by path, written as opsObj.Get reads them. A text of several
// lines is taken apart when it is a configuration: its settings are values of their own.
func opsCmpFlatten(path string, v any, out map[string]string) {
	switch t := v.(type) {
	case nil:
	case map[string]any:
		if len(t) == 0 {
			out[path] = "{}"
		}
		for k, x := range t {
			q := k
			if strings.ContainsAny(k, "./[]") {
				q = "[" + k + "]"
			}
			if path != "" && !strings.HasPrefix(q, "[") {
				q = "." + q
			}
			opsCmpFlatten(path+q, x, out)
		}
	case []any:
		if len(t) == 0 {
			out[path] = "[]"
		}
		plain := make([]string, 0, len(t))
		seen := map[string]bool{}
		for i, x := range t {
			m, ok := x.(map[string]any)
			if !ok {
				plain = append(plain, opsText1(x))
				continue
			}
			key := strconv.Itoa(i)
			for _, id := range []string{"name", "type", "mountPath", "containerPort", "key"} {
				if n := opsText1(m[id]); n != "" && !strings.ContainsAny(n, "[]") && !seen[n] {
					key, seen[n] = id+"="+n, true
					break
				}
			}
			opsCmpFlatten(path+"["+key+"]", x, out)
		}
		if len(plain) > 0 { // a word more in a list is one difference, not one for every word after it
			out[path] = strings.Join(plain, ", ")
		}
	default:
		out[path] = opsText1(v)
	}
}

var (
	opsCmpINISection = regexp.MustCompile(`^\s*\[([^\]]+)\]\s*$`)
	opsCmpINIPair    = regexp.MustCompile(`^\s*([A-Za-z_][\w.\-]*)\s*(?:=\s*(.*))?$`)
)

// opsCmpSettings reads a configuration text as settings: my.cnf and its kin, YAML, or lines of name=value.
// nil when it is none of them. The keys carry the section; names holds each as it was written.
func opsCmpSettings(text string) (vals, names map[string]string) {
	lines, pairs, sections := 0, 0, 0
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || l[0] == '#' || l[0] == ';' {
			continue
		}
		lines++
		if opsCmpINISection.MatchString(l) {
			sections++
		} else if m := opsCmpINIPair.FindStringSubmatch(l); m != nil && (strings.Contains(l, "=") || !strings.ContainsAny(l, " :")) {
			pairs++
		}
	}
	if lines == 0 {
		return map[string]string{}, map[string]string{}
	}
	if pairs+sections == lines && (pairs > 0 || sections > 0) && (sections > 0 || strings.Contains(text, "=")) {
		vals, names = map[string]string{}, map[string]string{}
		sec := ""
		for _, l := range strings.Split(text, "\n") {
			t := strings.TrimSpace(l)
			if t == "" || t[0] == '#' || t[0] == ';' {
				continue
			}
			if m := opsCmpINISection.FindStringSubmatch(t); m != nil {
				sec = m[1]
				continue
			}
			m := opsCmpINIPair.FindStringSubmatch(t)
			key := sec + "\x00" + strings.ReplaceAll(m[1], "-", "_") // MySQL reads both as one name
			v := orDefault(m[2], "on")
			if old, twice := vals[key]; twice {
				v = old + ", " + v
			}
			vals[key], names[key] = v, m[1]
		}
		return vals, names
	}
	doc := map[string]any{}
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil || len(doc) == 0 {
		return nil, nil
	}
	flat := map[string]string{}
	opsCmpFlatten("", doc, flat)
	vals, names = map[string]string{}, map[string]string{}
	for k, v := range flat {
		vals["\x00"+k], names["\x00"+k] = v, k
	}
	return vals, names
}

// opsCmpValueDiff is one value that differs, or the settings that do inside a text that holds them.
type opsCmpValueDiff struct {
	path, field, in, a, b string
	block                 bool // a whole part that came or went, told by what is in it
}

func opsCmpTextDiff(path, a, b string) (out []opsCmpValueDiff) {
	one := opsCmpValueDiff{path: path, field: opsCmpFieldText(path), a: a, b: b}
	if !strings.Contains(a+b, "\n") {
		return []opsCmpValueDiff{one}
	}
	va, na := opsCmpSettings(a)
	vb, nb := opsCmpSettings(b)
	if va == nil || vb == nil {
		added, gone, first := 0, 0, [2]string{}
		lines, _ := k8sDiff(a, b)
		for _, l := range lines {
			switch l.Op {
			case "+":
				if added++; first[1] == "" {
					first[1] = strings.TrimSpace(l.Text)
				}
			case "-":
				if gone++; first[0] == "" {
					first[0] = strings.TrimSpace(l.Text)
				}
			}
		}
		if added+gone == 0 { // blank ends of lines
			return nil
		}
		one.a, one.b = first[0], first[1]
		if a != "" && gone == 0 {
			one.a = "without it"
		}
		if b != "" && added == 0 {
			one.b = "without it"
		}
		if n := max(added, gone); n > 1 {
			one.b += fmt.Sprintf(" (and %d more %s)", n-1, plural(n-1, "line", "lines"))
		}
		return []opsCmpValueDiff{one}
	}
	keys := map[string]bool{}
	for k, v := range va {
		if w, ok := vb[k]; !ok || w != v {
			keys[k] = true
		}
	}
	for k := range vb {
		if _, ok := va[k]; !ok {
			keys[k] = true
		}
	}
	for _, k := range sortedBoolKeys(keys) {
		sec, _, _ := strings.Cut(k, "\x00")
		d := opsCmpValueDiff{path: path, field: orDefault(nb[k], na[k]), in: opsCmpFieldText(path), a: va[k], b: vb[k]}
		if sec != "" {
			d.in += " [" + sec + "]"
		}
		out = append(out, d)
	}
	return out
}

var opsCmpFieldKey = regexp.MustCompile(`\[(?:name|type|mountPath|containerPort|key)=([^\]]+)\]`)

// opsCmpFieldText is a path as it is shown: spec.containers[pxc].image.
func opsCmpFieldText(p string) string { return opsCmpFieldKey.ReplaceAllString(p, "[$1]") }

// opsCmpNoise are the fields that always differ, or follow from others: versions, hashes, times,
// addresses, counters that only grow.
var opsCmpNoise = regexp.MustCompile(`(?i)(resourceVersion|observedGeneration|generation|hash|\buid|selfLink|managedFields|last-applied|last-config|lastTransitionTime|lastUpdateTime|` +
	`heartbeat|clusterIPs?\b|podIPs?\b|hostIPs?\b|nodePort|podCIDRs?\b|providerID|volumeName|kube-api-access|template-hash|bound-by|selected-node|storage-provisioner|` +
	`labelSelector|\.selector$|collisionCount|systemIdentifier|imageID|containerID|restartedAt|creationTimestamp|optime|seqno|gtid|\blsn|currentRevision|updateRevision|` +
	`secretsResourceVersion|configMapResourceVersion|caBundle|kopf|leader|heritage|failureThresholdCount|deployment\.kubernetes\.io/revision|config-version|crash-?count)`)

func opsCmpIsTime(s string) bool { return opsMS(s) != 0 }

var opsCmpAmount = regexp.MustCompile(`^\d+(\.\d+)?([KMGTPE]i?|k|m)?$`)

// opsCmpSameAmount says whether two quantities are one: 1024Mi is 1Gi.
func opsCmpSameAmount(path, a, b string) bool {
	return regexp.MustCompile(`(?i)(memory|cpu|storage|size)[^.]*$`).MatchString(path) && opsCmpAmount.MatchString(a) && opsCmpAmount.MatchString(b) && k8sMilli(a) == k8sMilli(b)
}

// diffAt compares one part of two objects and gives what differs, noise left out.
func (p *opsPairing) diffAt(x, y *opsObj, part string) (out []opsCmpValueDiff) {
	fa, fb := map[string]string{}, map[string]string{}
	if x != nil {
		opsCmpFlatten(part, x.Get(part), fa)
	}
	if y != nil {
		opsCmpFlatten(part, y.Get(part), fb)
	}
	keys := map[string]bool{}
	for k, v := range fa {
		if w, ok := fb[k]; !ok || w != v {
			keys[k] = true
		}
	}
	for k := range fb {
		if _, ok := fa[k]; !ok {
			keys[k] = true
		}
	}
	var left []string
	for _, k := range sortedBoolKeys(keys) {
		a, b := p.asLater(fa[k]), fb[k]
		if a == b || opsCmpNoise.MatchString(k) || opsCmpIsTime(a) && (b == "" || opsCmpIsTime(b)) || a == "" && opsCmpIsTime(b) {
			continue
		}
		if (a == "" || a == "{}" || a == "[]") && (b == "" || b == "{}" || b == "[]") {
			continue // empty and not there are the same thing
		}
		if opsCmpSameAmount(k, a, b) {
			continue
		}
		left = append(left, k)
	}
	// A whole block that came or went, a schedule or a storage, is one difference and not one for each of its fields.
	blocks := map[string][]string{}
	blockOf := map[string]string{}
	for _, k := range left {
		_, ina := fa[k]
		_, inb := fb[k]
		if ina == inb || x == nil || y == nil {
			continue
		}
		o := x
		if ina {
			o = y
		}
		at := ""
		for _, s := range opsSteps(k) {
			if at != "" && !strings.HasPrefix(s, "[") {
				at += "."
			}
			if at += s; o.Get(at) == nil {
				break
			}
		}
		if at != k {
			blocks[at] = append(blocks[at], k)
			blockOf[k] = at
		}
	}
	for _, k := range left {
		a, b := p.asLater(fa[k]), fb[k]
		at := blockOf[k]
		if l := blocks[at]; at != "" && (strings.HasSuffix(at, "]") && len(l) > 1 || len(l) > 3) {
			if l[0] != k {
				continue
			}
			var say []string
			from := fb
			if _, was := fa[k]; was {
				from = fa
			}
			for _, f := range l {
				name := strings.TrimPrefix(strings.TrimPrefix(f, at), ".")
				if v := strings.Join(strings.Fields(p.asLater(from[f])), " "); name != "name" && v != "" {
					say = append(say, opsCmpFieldText(name)+" "+opsCmpCut(v, 50))
				}
			}
			d := opsCmpValueDiff{path: at, field: opsCmpFieldText(at), b: strings.Join(say, ", "), block: true}
			if _, was := fa[k]; was {
				d.a, d.b = d.b, ""
			}
			out = append(out, d)
			continue
		}
		out = append(out, opsCmpTextDiff(k, a, b)...)
	}
	// A block that went from nothing to something is told by what is in it.
	return slices.DeleteFunc(out, func(d opsCmpValueDiff) bool {
		return (d.a == "{}" || d.a == "[]") && d.b == "" || (d.b == "{}" || d.b == "[]") && d.a == ""
	})
}

// ---------------------------------------------------------------- when

// inWindow says whether a time is between the two captures.
func (p *opsPairing) inWindow(ms int64) bool {
	return ms > p.a.At.UnixMilli() && ms <= p.b.At.UnixMilli()+5*60*1000
}

// revision is when the template of a workload last changed: its newest revision's own time, or the first
// pod of it, which is the latest it can have been.
func (p *opsPairing) revision(y *opsObj) (w opsCmpWhenRead) {
	if got, ok := p.revOf[y]; ok {
		return got
	}
	defer func() { p.revOf[y] = w }()
	ns := y.Metadata.Namespace
	owned := func(o *opsObj, kind string) bool {
		for _, r := range o.Metadata.OwnerReferences {
			if r.Kind == kind && r.Name == y.Metadata.Name && o.Metadata.Namespace == ns {
				return true
			}
		}
		return false
	}
	switch y.Kind {
	case "Deployment":
		rev := y.Metadata.Annotations["deployment.kubernetes.io/revision"]
		for _, rs := range p.b.Kind("ReplicaSet") {
			if owned(rs, "Deployment") && rev != "" && rs.Metadata.Annotations["deployment.kubernetes.io/revision"] == rev {
				if t, by := opsCmpBorn(p.b, rs); p.inWindow(t) {
					return opsCmpWhenRead{t, by, map[bool]string{false: "its ReplicaSet " + rs.Metadata.Name + " was created then", true: "the first pod of its ReplicaSet " + rs.Metadata.Name + " was created then"}[by]}
				}
			}
		}
	case "StatefulSet":
		rev := y.Str("status.updateRevision")
		if cr := p.b.Obj("ControllerRevision", ns, rev); rev != "" && cr != nil && p.inWindow(cr.Created()) {
			return opsCmpWhenRead{cr.Created(), false, "its revision " + rev + " was made then"}
		}
		for _, pod := range p.b.Kind("Pod") {
			if t, _ := opsCmpBorn(p.b, pod); owned(pod, "StatefulSet") && rev != "" && pod.Metadata.Labels["controller-revision-hash"] == rev && p.inWindow(t) && (w.at == 0 || t < w.at) {
				w = opsCmpWhenRead{t, true, pod.Metadata.Name + ", the first pod with it, was created then"}
			}
		}
	}
	return w
}

// written reads the time of a field from the object's field managers, where the capture has them.
func (p *opsPairing) written(y *opsObj, path string) (w opsCmpWhenRead) {
	for _, m := range opsList(y.Get("metadata.managedFields")) {
		t := opsMS(opsText1(m["time"]))
		if !p.inWindow(t) || t <= w.at {
			continue
		}
		var at any = m["fieldsV1"]
		ok := at != nil
		for _, s := range opsSteps(path) {
			if strings.HasPrefix(s, "[") { // a list keyed by name: the block above it is precise enough
				break
			}
			f, _ := at.(map[string]any)
			if at = f["f:"+s]; at == nil {
				ok = false
				break
			}
		}
		if ok {
			w = opsCmpWhenRead{t, false, "written by " + orDefault(opsText1(m["manager"]), "an unnamed writer") + ", in its field managers"}
		}
	}
	return w
}

// ---------------------------------------------------------------- the rows

func (p *opsPairing) add(r opsDiffRow, x, y *opsObj) *opsDiffRow {
	r.a, r.b = x, y
	o := y
	if o == nil {
		o = x
	}
	if o != nil && r.Obj.Name == "" {
		r.Obj = *o.Ref()
	}
	if x != nil && y != nil && x.Metadata.Name != y.Metadata.Name {
		r.Was = x.Metadata.Name
	}
	if r.State == "" {
		r.State = "changed"
	}
	if r.Tone == "" {
		r.Tone = "change"
	}
	if !p.inWindow(r.At) || p.other {
		r.At, r.By, r.How = 0, false, ""
	}
	r.A, r.B = k8sShort(r.A), k8sShort(r.B)
	r.ID = fmt.Sprintf("d%d", len(p.rows)+1)
	p.rows = append(p.rows, &r)
	return &r
}

var (
	opsCmpBadWord  = regexp.MustCompile(`(?i)(error|fail|crashloop|backoff|oomkilled|errimage|evicted|notready|lost|non-primary|invalid|degraded|disconnected|unhealthy|down\b)`)
	opsCmpGoodWord = regexp.MustCompile(`(?i)^(ready|running|running, ready|running and ready|bound|available|synced|primary|secondary|healthy|succeeded|completed|active|true|cluster in healthy state|streaming|online)\b`)
)

// opsCmpWordTone judges a state in the database's or Kubernetes' own word.
func opsCmpWordTone(s string) string {
	switch {
	case s == "":
		return "none"
	case opsCmpBadWord.MatchString(s):
		return "bad"
	case opsCmpGoodWord.MatchString(s):
		return "good"
	}
	return "warn"
}

func (p *opsPairing) build() {
	system := func(o *opsObj) bool { return isSystemNamespace(o.Metadata.Namespace) }
	nsGone := func(c, in *opsCase, o *opsObj, to func(string) string) bool { // the whole namespace is only in one capture
		ns := o.Metadata.Namespace
		if ns == "" {
			return false
		}
		for _, x := range in.Objs {
			if x.Metadata.Namespace == to(ns) {
				return false
			}
		}
		return true
	}
	id := func(s string) string { return s }
	whole := map[string]bool{}
	only := func(o *opsObj, later bool) {
		k := strings.ToLower(o.Kind)
		if opsCmpKindsLeft[k] || p.skip[k] || system(o) || k == "persistentvolume" || opsCmpIsRun(o) || strings.HasPrefix(o.Metadata.Name, "system:") {
			return
		}
		c, in, to := p.a, p.b, p.nsLater
		if later {
			c, in, to = p.b, p.a, id
			for from, t := range p.nsOf {
				if t == o.Metadata.Namespace {
					to = func(string) string { return from }
				}
			}
		}
		if !p.in(c, o) || o.Kind == "ConfigMap" && o.Metadata.Name == "kube-root-ca.crt" {
			return
		}
		r := opsDiffRow{Cat: opsCmpCatOf(o), Field: "the object", State: "new", B: "created"}
		if !later {
			r.State, r.A, r.B, r.At = "gone", "there", "not there", 0
		} else {
			r.A, r.How = "not there", "its creation time"
			r.At, r.By = opsCmpBorn(p.b, o)
		}
		if nsGone(c, in, o, to) {
			key := fmt.Sprint(later, o.Metadata.Namespace)
			if whole[key] {
				return
			}
			whole[key] = true
			r.Cat, r.Obj, r.At = opsCatResource, opsRef{Kind: "Namespace", Name: o.Metadata.Namespace}, 0
			r.Field = "everything in it"
			if !later {
				r.A, r.B = "there", "not in this capture"
			} else {
				r.A, r.B = "not in this capture", "there"
			}
			p.add(r, nil, nil)
			return
		}
		if o.Kind == "Pod" && opsCmpPodDone(o) {
			return // a finished job's
		}
		if o.Kind == "Pod" || o.Kind == "StatefulSet" || o.Kind == "Deployment" {
			if later {
				r.B = "created, " + strings.ToLower(opsCmpStateOf(p.b, o))
				r.Tone = opsCmpWordTone(opsCmpStateOf(p.b, o))
			} else {
				r.Tone = "warn"
			}
		}
		row := p.add(r, map[bool]*opsObj{false: o}[later], map[bool]*opsObj{true: o}[later])
		row.rendered = p.rendered(c, o)
		row.Set = !row.rendered && row.Cat == opsCatConfig
	}
	for _, y := range p.b.Objs {
		x := p.partner[y]
		if x == nil {
			only(y, true)
			continue
		}
		k := strings.ToLower(y.Kind)
		if opsCmpKindsLeft[k] || p.skip[k] || !p.in(p.b, y) || opsCmpIsRun(y) || strings.HasPrefix(y.Metadata.Name, "system:") {
			continue
		}
		if x.Metadata.DeletionTimestamp == "" && y.Metadata.DeletionTimestamp != "" {
			p.add(opsDiffRow{Cat: opsCmpCatOf(y), Field: "metadata.deletionTimestamp", B: "being deleted", Tone: "warn", At: opsMS(y.Metadata.DeletionTimestamp), By: true, How: "the time it has to be gone by", path: "metadata.deletionTimestamp"}, x, y)
		}
		switch {
		case y.Kind == "Pod":
			p.pod(x, y)
		case y.Kind == "Node":
			p.node(x, y)
		case y.Kind == "PersistentVolume":
		case system(y):
			p.workload(x, y, false)
		case y.Kind == "StatefulSet" || y.Kind == "Deployment" || y.Kind == "DaemonSet":
			p.workload(x, y, true)
		case y.Kind == "PersistentVolumeClaim":
			p.claim(x, y)
		case y.Kind == "Secret":
			p.secret(x, y)
		case y.Kind == "Role" || y.Kind == "ClusterRole":
			if d := p.diffAt(x, y, "rules"); len(d) > 0 {
				p.add(opsDiffRow{Cat: opsCatConfig, Field: "rules", A: k8sCount(len(opsList(x.Get("rules"))), "rule", "rules"),
					B: k8sCount(len(opsList(y.Get("rules"))), "rule", "rules") + ", " + k8sCount(len(d), "difference", "differences"), path: "rules"}, x, y)
			}
		default:
			p.resource(x, y)
		}
	}
	for _, x := range p.a.Objs {
		if !p.taken[x] {
			only(x, false)
		}
	}
	if p.other && len(p.a.Kind("Node")) != len(p.b.Kind("Node")) && !p.skip["node"] {
		p.add(opsDiffRow{Cat: opsCatNode, Obj: opsRef{Kind: "Node", Name: "all nodes"}, Field: "nodes", A: strconv.Itoa(len(p.a.Kind("Node"))), B: strconv.Itoa(len(p.b.Kind("Node"))), Tone: "none"}, nil, nil)
	}
	p.backups()
	p.certs()
	p.database()
}

func opsCmpCatOf(o *opsObj) string {
	switch o.Kind {
	case "Pod":
		return opsCatPod
	case "Node":
		return opsCatNode
	case "StatefulSet", "Deployment", "DaemonSet", "Job":
		return opsCatWorkload
	case "PersistentVolumeClaim", "PersistentVolume", "StorageClass":
		return opsCatStorage
	case "ConfigMap", "Secret", "CronJob", "PodDisruptionBudget", "HorizontalPodAutoscaler", "Service", "Role", "ClusterRole", "RoleBinding", "ClusterRoleBinding", "NetworkPolicy", "ResourceQuota", "LimitRange":
		return opsCatConfig
	}
	return opsCatResource
}

// opsCmpIsRun is a backup, a restore or a job somebody else's object started: they are counted, not listed.
func opsCmpIsRun(o *opsObj) bool {
	if o.Kind == "Job" {
		return len(o.Metadata.OwnerReferences) > 0
	}
	k := strings.ToLower(o.Kind)
	return !k8sIsDatabaseKind(o.Kind) && !strings.HasPrefix(k, "scheduled") && (strings.HasSuffix(k, "backup") || strings.HasSuffix(k, "restore"))
}

func opsCmpPodDone(o *opsObj) bool {
	ph := o.Str("status.phase")
	if ph == "Succeeded" {
		return true
	}
	for _, r := range o.Metadata.OwnerReferences {
		if r.Kind == "Job" {
			return true
		}
	}
	return false
}

// rendered says whether an object is the operator's work: what is in it follows from the custom resource.
func (p *opsPairing) rendered(c *opsCase, o *opsObj) bool {
	if up := c.Owner(o); up != nil && up != o {
		return true
	}
	return len(o.Metadata.OwnerReferences) > 0
}

// opsCmpStateOf is an object's state in a few words.
func opsCmpStateOf(c *opsCase, o *opsObj) string {
	switch o.Kind {
	case "Pod":
		if o.Metadata.DeletionTimestamp != "" {
			return "Terminating"
		}
		for _, l := range []string{"status.initContainerStatuses", "status.containerStatuses"} {
			for _, s := range opsList(o.Get(l)) {
				if r := opsText1(opsAt(s, "state.waiting.reason")); r != "" && r != "PodInitializing" && r != "ContainerCreating" {
					return r
				}
			}
		}
		if r := o.Str("status.reason"); r != "" {
			return r
		}
		ph := orDefault(o.Str("status.phase"), "Unknown")
		if ph == "Running" {
			if o.Str("status.conditions[type=Ready].status") == "True" {
				return "Running, ready"
			}
			return "Running, not ready"
		}
		if ph == "Pending" && o.Str("status.conditions[type=PodScheduled].status") == "False" {
			return "Pending, on no node"
		}
		return ph
	case "StatefulSet", "Deployment", "DaemonSet":
		has, want := opsCmpReplicas(o)
		return fmt.Sprintf("%d of %d ready", has, want)
	}
	return ""
}

func opsCmpReplicas(o *opsObj) (ready, want int) {
	n := func(p string) int { f, _ := o.Num(p); return int(f) }
	if o.Kind == "DaemonSet" {
		return n("status.numberReady"), n("status.desiredNumberScheduled")
	}
	if _, ok := o.Num("spec.replicas"); !ok {
		return n("status.readyReplicas"), 1
	}
	return n("status.readyReplicas"), n("spec.replicas")
}

// pod compares what happened to a pod. What it was told to run is its workload's, unless it has none.
func (p *opsPairing) pod(x, y *opsObj) {
	if opsCmpPodDone(y) && opsCmpPodDone(x) {
		return
	}
	ua, ub := opsCmpUID(p.a, x), opsCmpUID(p.b, y)
	born, _ := opsCmpBorn(p.b, y)
	// Without a uid on each side its start tells: a pod is not started twice.
	was, _ := opsCmpBorn(p.a, x)
	rev := "controller-revision-hash"
	again := ua != "" && ub != "" && ua != ub || (ua == "" || ub == "") && (was > 0 && born > was || x.Metadata.Labels[rev] != y.Metadata.Labels[rev])
	if again && !p.other {
		p.add(opsDiffRow{Cat: opsCatPod, Field: "the pod itself", A: "there", B: "another pod in its place", Tone: "none", At: born, How: "its creation time"}, x, y)
	}
	sa, sb := opsCmpStateOf(p.a, x), opsCmpStateOf(p.b, y)
	if sa != sb {
		r := opsDiffRow{Cat: opsCatPod, Field: "state", A: sa, B: sb, Tone: opsCmpWordTone(sb), path: "status.phase"}
		if sb == "Running, not ready" {
			r.Tone = "warn"
		}
		typ := "Ready"
		if strings.HasPrefix(sb, "Pending") {
			typ = "PodScheduled"
		}
		r.At, r.How = opsMS(y.Str("status.conditions[type="+typ+"].lastTransitionTime")), "its condition "+typ+" changed then"
		p.add(r, x, y)
	}
	if na, nb := x.Str("spec.nodeName"), y.Str("spec.nodeName"); na != nb && na != "" && nb != "" && !p.other {
		p.add(opsDiffRow{Cat: opsCatPod, Field: "node", A: na, B: nb, Tone: "none", At: born, How: "its creation time", path: "spec.nodeName"}, x, y)
	}
	for _, l := range []string{"status.initContainerStatuses", "status.containerStatuses"} {
		for _, s := range opsList(y.Get(l)) {
			name := opsText1(s["name"])
			at := l + "[name=" + name + "]"
			was, _ := x.Num(at + ".restartCount")
			now, _ := y.Num(at + ".restartCount")
			before := was
			if again {
				before = 0
			}
			end := opsMS(y.Str(at + ".lastState.terminated.finishedAt"))
			if now > before && now != was {
				tone := "bad"
				if y.Str(at+".lastState.terminated.exitCode") == "0" {
					tone = "warn"
				}
				p.add(opsDiffRow{Cat: opsCatPod, Field: "restartCount", In: "container " + name, A: strconv.Itoa(int(was)), B: strconv.Itoa(int(now)), Tone: tone,
					At: end, By: now-before > 1, How: "when its last run ended", path: at + ".restartCount"}, x, y)
			}
			said := func(o *opsObj) string {
				r := o.Str(at + ".lastState.terminated.reason")
				if code := o.Str(at + ".lastState.terminated.exitCode"); r != "" && code != "" {
					r += ", exit code " + code
				}
				return r
			}
			if a, b := said(x), said(y); a != b && b != "" {
				tone := opsCmpWordTone(b)
				if strings.HasSuffix(b, "exit code 0") {
					tone = "none"
				}
				p.add(opsDiffRow{Cat: opsCatPod, Field: "lastState.terminated.reason", In: "container " + name, A: a, B: b, Tone: tone,
					At: end, By: now-before > 1, How: "when its last run ended", path: at + ".lastState.terminated.reason"}, x, y)
			}
		}
	}
	if len(y.Metadata.OwnerReferences) == 0 {
		for _, d := range p.diffAt(x, y, "spec") {
			if d.path != "spec.nodeName" {
				p.setting(x, y, d)
			}
		}
	}
}

// setting adds a difference of a spec or of a configuration.
func (p *opsPairing) setting(x, y *opsObj, d opsCmpValueDiff) *opsDiffRow {
	r := opsDiffRow{Cat: opsCatConfig, Field: d.field, In: d.in, A: d.a, B: d.b, path: d.path, block: d.block}
	if d.a == "" {
		r.State = "new"
	} else if d.b == "" {
		r.State = "gone"
	}
	if strings.HasSuffix(d.path, ".image") || strings.HasSuffix(d.path, "imageName") || d.path == "spec.image" {
		r.Cat = opsCatImage
	}
	w := p.written(y, d.path)
	if w.at == 0 && strings.HasPrefix(d.path, "spec.template") {
		w = p.revision(y)
	}
	r.At, r.By, r.How = w.at, w.by, w.how
	if s, ok := y.Num("spec.template.spec.terminationGracePeriodSeconds"); ok {
		r.grace = int64(s) * 1000
	}
	row := p.add(r, x, y)
	row.rendered = p.rendered(p.b, y)
	row.Set = !row.rendered
	return row
}

func (p *opsPairing) workload(x, y *opsObj, spec bool) {
	if y.Kind != "StatefulSet" && y.Kind != "Deployment" && y.Kind != "DaemonSet" {
		return
	}
	if spec {
		for _, d := range p.diffAt(x, y, "spec") {
			p.setting(x, y, d)
		}
	}
	ra, wa := opsCmpReplicas(x)
	rb, wb := opsCmpReplicas(y)
	if ra != rb || wa != wb {
		tone := "good"
		if wb == 0 && wa > 0 {
			tone = "warn"
		}
		if rb < wb {
			if tone = "warn"; rb == 0 {
				tone = "bad"
			}
		}
		path := "status.readyReplicas"
		if y.Kind == "DaemonSet" {
			path = "status.numberReady"
		}
		r := opsDiffRow{Cat: opsCatWorkload, Field: path, A: fmt.Sprintf("%d of %d", ra, wa), B: fmt.Sprintf("%d of %d", rb, wb), Tone: tone, path: path}
		if y.Kind == "Deployment" {
			r.At, r.How = opsMS(y.Str("status.conditions[type=Available].lastTransitionTime")), "its condition Available changed then"
		}
		if ready := opsCmpReadyOver(p.b, y); r.At == 0 && rb < ra && ready > 0 {
			r.At, r.How = ready, "one of its pods stopped being ready then"
		}
		p.add(r, x, y)
	}
	if !spec || y.Kind != "StatefulSet" {
		return
	}
	ua, ub := x.Str("status.updateRevision"), y.Str("status.updateRevision")
	if ua != ub && ua != "" && ub != "" {
		short := func(s string) string { return s[strings.LastIndex(s, "-")+1:] }
		n, _ := y.Num("status.updatedReplicas")
		b, tone := short(ub), "none"
		if ub != y.Str("status.currentRevision") {
			b, tone = fmt.Sprintf("%s (%d of %d updated)", b, int(n), wb), "warn"
		}
		w := p.revision(y)
		r := opsDiffRow{Cat: opsCatWorkload, Field: "status.updateRevision", A: short(ua), B: b, Tone: tone, At: w.at, By: w.by, How: w.how, path: "status.updateRevision"}
		if p.other {
			return // two clusters never share a revision
		}
		if s, ok := y.Num("spec.template.spec.terminationGracePeriodSeconds"); ok {
			r.grace = int64(s) * 1000
		}
		p.add(r, x, y).rendered = true
	}
}

// opsCmpReadyOver is when the first of a workload's pods that are not ready stopped being so.
func opsCmpReadyOver(c *opsCase, w *opsObj) (at int64) {
	for _, pod := range c.Kind("Pod") {
		if pod.Metadata.Namespace != w.Metadata.Namespace || pod.Str("status.conditions[type=Ready].status") != "False" {
			continue
		}
		for _, r := range pod.Metadata.OwnerReferences {
			if t := opsMS(pod.Str("status.conditions[type=Ready].lastTransitionTime")); r.Kind == w.Kind && r.Name == w.Metadata.Name && t > 0 && (at == 0 || t < at) {
				at = t
			}
		}
	}
	return at
}

func (p *opsPairing) node(x, y *opsObj) {
	if p.other && x.Metadata.UID != y.Metadata.UID {
		return
	}
	for _, c := range opsList(y.Get("status.conditions")) {
		typ, now := opsText1(c["type"]), opsText1(c["status"])
		if was := x.Str("status.conditions[type=" + typ + "].status"); was != now && was != "" {
			good := (typ == "Ready") == (now == "True")
			p.add(opsDiffRow{Cat: opsCatNode, Field: typ, A: was, B: now + opsCmpParen(opsText1(c["reason"])), Tone: map[bool]string{true: "good", false: "bad"}[good],
				At: opsMS(opsText1(c["lastTransitionTime"])), How: "the condition's own time", path: "status.conditions[type=" + typ + "].status"}, x, y)
		}
	}
	for _, d := range p.diffAt(x, y, "spec") {
		r := opsDiffRow{Cat: opsCatNode, Field: d.field, A: d.a, B: d.b, path: d.path}
		if d.path == "spec.unschedulable" {
			r.A, r.B, r.Tone = "takes new pods", "cordoned", "warn"
			if d.b != "true" {
				r.A, r.B, r.Tone = r.B, r.A, "good"
			}
			r.At, r.How = opsMS(y.Str("spec.taints[key=node.kubernetes.io/unschedulable].timeAdded")), "the time on its taint"
		}
		if strings.Contains(d.path, "taints[key=node.kubernetes.io/unschedulable]") || strings.HasSuffix(d.path, "timeAdded") {
			continue // the same thing again
		}
		p.add(r, x, y)
	}
	for _, f := range []string{"status.nodeInfo.kubeletVersion", "status.nodeInfo.containerRuntimeVersion", "status.nodeInfo.kernelVersion"} {
		if a, b := x.Str(f), y.Str(f); a != b {
			p.add(opsDiffRow{Cat: opsCatNode, Field: f, A: a, B: b, path: f}, x, y)
		}
	}
	for _, f := range []string{"memory", "cpu", "pods"} {
		a, b := x.Str("status.allocatable."+f), y.Str("status.allocatable."+f)
		qa, qb := float64(k8sMilli(a)), float64(k8sMilli(b))
		if a != b && qa > 0 && math.Abs(qa-qb)/qa > 0.01 { // a kernel update moves it by a few KiB
			p.add(opsDiffRow{Cat: opsCatNode, Field: "status.allocatable." + f, A: a, B: b, Tone: map[bool]string{true: "warn", false: "change"}[qb < qa], path: "status.allocatable." + f}, x, y)
		}
	}
}

func opsCmpParen(s string) string {
	if s == "" {
		return ""
	}
	return " (" + s + ")"
}

func (p *opsPairing) claim(x, y *opsObj) {
	for _, d := range p.diffAt(x, y, "spec") {
		r := p.setting(x, y, d)
		r.Cat = opsCatStorage
	}
	if a, b := x.Str("status.phase"), y.Str("status.phase"); a != b {
		p.add(opsDiffRow{Cat: opsCatStorage, Field: "status.phase", A: a, B: b, Tone: opsCmpWordTone(b), path: "status.phase"}, x, y)
	}
	if a, b := x.Str("status.capacity.storage"), y.Str("status.capacity.storage"); a != b {
		p.add(opsDiffRow{Cat: opsCatStorage, Field: "status.capacity.storage", A: a, B: b, path: "status.capacity.storage"}, x, y).rendered = true
	}
}

// secret compares names only: which keys a Secret has, and whether its values are others.
func (p *opsPairing) secret(x, y *opsObj) {
	keys := func(o *opsObj) string {
		m, _ := o.Get("data").(map[string]any)
		l := []string{}
		for k := range m {
			l = append(l, k)
		}
		sort.Strings(l)
		return strings.Join(l, ", ")
	}
	if a, b := keys(x), keys(y); a != b {
		p.add(opsDiffRow{Cat: opsCatConfig, Field: "keys", A: a, B: b, path: "data"}, x, y).Set = !p.rendered(p.b, y)
	} else if k8sSecretRenewed(x.k3dRawItem, y.k3dRawItem) && !p.other {
		p.add(opsDiffRow{Cat: opsCatConfig, Field: "values", A: "other values", B: "new values (not shown)", path: "data"}, x, y).Set = !p.rendered(p.b, y)
	}
}

// opsCmpGather makes one difference of a file in which the operator worked out many settings anew: the
// whole of it is among the texts. Those that had a value before are named first.
func opsCmpGather(l []opsCmpValueDiff) (out []opsCmpValueDiff) {
	of := map[string][]opsCmpValueDiff{}
	var order []string
	for _, d := range l {
		if of[d.path] == nil {
			order = append(order, d.path)
		}
		of[d.path] = append(of[d.path], d)
	}
	for _, k := range order {
		g := of[k]
		if len(g) <= 6 {
			out = append(out, g...)
			continue
		}
		sort.SliceStable(g, func(i, j int) bool { return g[i].a != "" && g[i].b != "" && (g[j].a == "" || g[j].b == "") })
		var was, now []string
		for _, d := range g[:4] {
			was = append(was, d.field+" "+orDefault(d.a, "not set"))
			now = append(now, d.field+" "+orDefault(d.b, "not set"))
		}
		more := fmt.Sprintf(", and %d more settings", len(g)-4)
		out = append(out, opsCmpValueDiff{path: k, field: opsCmpFieldText(k), a: strings.Join(was, ", ") + more, b: strings.Join(now, ", ") + more})
	}
	return out
}

// Conditions a Percona custom resource keeps as its history: its state says the same.
var opsCmpStateCond = map[string]bool{"initializing": true, "ready": true, "stopping": true, "paused": true, "error": true, "unknown": true, "tls": true, "sharding": true}

// resource compares a custom resource, a ConfigMap or anything else with a spec.
func (p *opsPairing) resource(x, y *opsObj) {
	if y.Kind == "ConfigMap" && y.Metadata.Name == "kube-root-ca.crt" {
		return
	}
	ours := opsEngines[strings.ToLower(y.Kind)] != "" && p.b.ClusterOf(y.Ref()) != ""
	for _, part := range []string{"spec", "data", "binaryData", "parameters", "subsets", "roleRef", "subjects", "reclaimPolicy", "provisioner"} {
		diffs := p.diffAt(x, y, part)
		if y.Kind == "ConfigMap" && p.rendered(p.b, y) {
			diffs = opsCmpGather(diffs)
		}
		for _, d := range diffs {
			if y.Kind == "StorageClass" {
				p.setting(x, y, d).Cat = opsCatStorage
				continue
			}
			p.setting(x, y, d)
		}
	}
	if ours {
		for _, k := range []string{"annotations", "finalizers"} {
			for _, d := range p.diffAt(x, y, "metadata."+k) {
				p.setting(x, y, d)
			}
		}
	}
	// The state, in the operator's word.
	stateAt := ""
	for _, f := range []string{"status.state", "status.status", "status.phase"} {
		if x.Str(f) != "" || y.Str(f) != "" {
			stateAt = f
			break
		}
	}
	last := func(o *opsObj) map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, c := range opsList(o.Get("status.conditions")) {
			out[opsText1(c["type"])] = c // a history: the last of a type counts
		}
		return out
	}
	ca, cb := last(x), last(y)
	if a, b := x.Str(stateAt), y.Str(stateAt); stateAt != "" && a != b {
		p.add(opsDiffRow{Cat: opsCatResource, Field: stateAt, A: a, B: b, Tone: opsCmpWordTone(b), At: opsMS(opsText1(cb[strings.ToLower(b)]["lastTransitionTime"])),
			How: "the time of its condition " + b, path: stateAt}, x, y)
	}
	for _, d := range p.diffAt(x, y, "status") {
		if d.path == stateAt || strings.Contains(d.path, "conditions") || k8sCounter.MatchString(d.path) {
			continue
		}
		if !ours && y.Kind != "PodDisruptionBudget" && y.Kind != "HorizontalPodAutoscaler" {
			continue
		}
		r := opsDiffRow{Cat: opsCatResource, Field: d.field, In: d.in, A: d.a, B: d.b, Tone: "none", path: d.path}
		leaf := d.path[strings.LastIndex(d.path, ".")+1:]
		if y.Kind == "PodDisruptionBudget" {
			if leaf != "disruptionsAllowed" {
				continue // the pods it counts are told of themselves
			}
			r.At, r.How = opsMS(y.Str("status.conditions[type=DisruptionAllowed].lastTransitionTime")), "its condition DisruptionAllowed changed then"
		}
		if strings.Contains(leaf, "message") && opsCmpCounted.ReplaceAllString(d.a, "") == opsCmpCounted.ReplaceAllString(d.b, "") {
			continue // the same words with a longer back-off
		}
		if leaf == "state" && opsCmpNumber.MatchString(d.a+d.b) || d.path == "status.message" && opsCmpPartSays(y) {
			continue // the same is said in words beside it
		}
		na, ea := strconv.Atoi(d.a)
		nb, eb := strconv.Atoi(d.b)
		switch {
		case leaf == "status" || leaf == "state" || leaf == "stateStr" || leaf == "phase":
			r.Tone = opsCmpWordTone(d.b)
		case strings.Contains(leaf, "message"):
			if r.Tone = "warn"; d.b == "" {
				r.Tone = "good"
			}
		case (leaf == "ready" || leaf == "disruptionsAllowed" || leaf == "currentHealthy" || leaf == "readyInstances") && (ea == nil || eb == nil):
			if r.Tone = "good"; nb < na {
				r.Tone = "warn"
			}
			r.A, r.B = orDefault(r.A, "0"), orDefault(r.B, "0")
		}
		p.add(r, x, y)
	}
	for _, typ := range opsCmpSortedKeys(cb) {
		c, was := cb[typ], ca[typ]
		a, b := opsText1(was["status"]), opsText1(c["status"])
		if a == b || a == "" || y.Kind == "PodDisruptionBudget" || opsCmpStateCond[strings.ToLower(typ)] && stateAt != "" {
			continue
		}
		tone := "change"
		if b == "True" && !regexp.MustCompile(`(?i)(fail|progress|error|degraded|pressure)`).MatchString(typ) {
			tone = "good"
		} else if b != "True" {
			tone = "warn"
		}
		p.add(opsDiffRow{Cat: opsCatResource, Field: "condition " + typ, A: a, B: b + opsCmpParen(opsText1(c["reason"])), Tone: tone, At: opsMS(opsText1(c["lastTransitionTime"])),
			How: "the condition's own time", path: "status.conditions[type=" + typ + "].status"}, x, y)
	}
}

var opsCmpCounted = regexp.MustCompile(`\d+`)
var opsCmpNumber = regexp.MustCompile(`^\d+$`)

// opsCmpPartSays says whether a part of the resource carries a message: the resource's own repeats it.
func opsCmpPartSays(o *opsObj) bool {
	st, _ := o.Get("status").(map[string]any)
	for _, v := range st {
		if m, ok := v.(map[string]any); ok && opsText1(m["message"]) != "" {
			return true
		}
	}
	return false
}

func opsCmpSortedKeys[V any](m map[string]V) []string {
	l := make([]string, 0, len(m))
	for k := range m {
		l = append(l, k)
	}
	sort.Strings(l)
	return l
}

// ---------------------------------------------------------------- backups, certificates, the database

// opsRuns counts the backups of what was picked: how many failed, and the newest that did not.
func (p *opsPairing) runs(c *opsCase) (kind string, failed, all int, newest, fail *opsObj, newestAt, failAt int64) {
	since := p.a.At.UnixMilli()
	for _, o := range c.Objs {
		if !opsCmpIsRun(o) || !strings.HasSuffix(strings.ToLower(o.Kind), "backup") || !p.in(c, o) {
			continue
		}
		kind = o.Kind
		all++
		st := firstNonEmpty(o.Str("status.state"), o.Str("status.phase"))
		end := max(opsMS(o.Str("status.completed")), opsMS(o.Str("status.completedAt")), opsMS(o.Str("status.stoppedAt")), opsMS(o.Str("status.lastTransition")), opsMS(o.Str("status.finishedAt")), o.Created())
		switch {
		case opsCmpBadWord.MatchString(st):
			failed++
			if end > since && (failAt == 0 || end < failAt) {
				fail, failAt = o, end
			}
		case regexp.MustCompile(`(?i)^(succeeded|completed|ready)`).MatchString(st):
			if end > newestAt {
				newest, newestAt = o, end
			}
		}
	}
	return
}

func (p *opsPairing) backups() {
	ka, fa, na, newA, _, atA, _ := p.runs(p.a)
	kb, fb, nb, newB, failB, atB, failAt := p.runs(p.b)
	kind := orDefault(kb, ka)
	if kind == "" || p.skip[strings.ToLower(kind)] {
		return
	}
	obj := opsRef{Kind: kind, Name: "all backups"}
	if fa != fb {
		r := opsDiffRow{Cat: opsCatBackup, Obj: obj, Field: "backups that failed", A: fmt.Sprintf("%d of %d", fa, na), B: fmt.Sprintf("%d of %d", fb, nb), Tone: "bad", path: "status"}
		if fb < fa {
			r.Tone = "good"
		}
		if failB != nil {
			r.Obj, r.At, r.How = *failB.Ref(), failAt, "the first of the new failures"
		}
		p.add(r, nil, failB)
	}
	if !p.other && atA != atB && (newB == nil || newA == nil || newA.Metadata.Name != newB.Metadata.Name) {
		r := opsDiffRow{Cat: opsCatBackup, Obj: obj, Field: "newest successful backup", A: "none", B: "none", Tone: "good", path: "status"}
		if newA != nil {
			r.A = p.when(atA)
		}
		if newB != nil {
			r.B, r.Obj, r.At, r.How = p.when(atB), *newB.Ref(), atB, "when it ended"
		} else {
			r.Tone = "bad"
		}
		p.add(r, newA, newB)
	}
}

func (p *opsPairing) certs() {
	type key struct{ ns, secret, entry, subject string }
	was := map[key][]opCert{} // a chain has several in one entry
	for _, c := range p.a.M.Certs {
		k := key{p.nsLater(c.Namespace), p.asLater(c.Secret), c.Entry, p.asLater(c.Subject)}
		was[k] = append(was[k], c)
	}
	nth := map[key]int{}
	for _, c := range p.b.M.Certs {
		k := key{c.Namespace, c.Secret, c.Entry, c.Subject}
		i := nth[k]
		nth[k]++
		if i >= len(was[k]) || was[k][i].NotAfter == c.NotAfter || isSystemNamespace(c.Namespace) || p.other {
			continue
		}
		o := was[k][i]
		r := opsDiffRow{Cat: opsCatCert, Obj: opsRef{Kind: "Secret", NS: c.Namespace, Name: c.Secret}, Field: "valid until", In: strings.TrimSpace(c.Entry + " " + c.Subject),
			A: opsCmpDay(o.NotAfter), B: opsCmpDay(c.NotAfter), Tone: "good"}
		if ta, tb := opsCmpCertTime(o.NotAfter), opsCmpCertTime(c.NotAfter); !tb.After(ta) {
			r.Tone = "warn"
		}
		if cl := p.b.ClusterOf(&r.Obj); !opsIn(cl, p.pickB()) {
			continue
		}
		row := p.add(r, nil, nil)
		row.CiteA = opsCmpPtr(p.a.CiteText(o.Namespace+"/"+o.Secret, o.NotAfter, "The certificate's last day."))
		row.CiteB = opsCmpPtr(p.b.CiteText(c.Namespace+"/"+c.Secret, c.NotAfter, "The certificate's last day."))
	}
}

// opsCmpCertTime reads a time as openssl prints it, or as Kubernetes does.
func opsCmpCertTime(s string) time.Time {
	for _, f := range []string{"Jan _2 15:04:05 2006 MST", "Jan 2 15:04:05 2006 MST", time.RFC3339} {
		if t, err := time.Parse(f, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

func opsCmpPtr[T any](v T) *T { return &v }

func opsCmpDay(s string) string {
	if t := opsCmpCertTime(s); !t.IsZero() {
		return t.Format("2 Jan 2006")
	}
	return s
}

func (p *opsPairing) pickB() string {
	if q := p.pairOf(p.pick); q != nil {
		return orDefault(q.B, "none")
	}
	return "all"
}

// database compares what the database says about itself.
func (p *opsPairing) database() {
	for _, q := range p.pairs {
		if p.pick != "all" && q.ID != p.pick || q.A == "" || q.B == "" {
			continue
		}
		x, y := p.a.DBView(q.A), p.b.DBView(q.B)
		if x == nil || y == nil {
			continue
		}
		obj := opsRef{Kind: "Cluster", Name: orDefault(y.Title, q.Label)}
		if cl := p.b.Cluster(q.B); cl != nil && cl.Obj != nil {
			obj = *cl.Obj
		}
		good := func(v *opsDBView) (n int) {
			for _, m := range v.Members {
				if m.Tone == "good" {
					n++
				}
			}
			return n
		}
		if a, b := good(x), good(y); a != b || len(x.Members) != len(y.Members) {
			tone := "good"
			if b < len(y.Members) {
				if tone = "warn"; b == 0 {
					tone = "bad"
				}
			}
			p.add(opsDiffRow{Cat: opsCatDB, Obj: obj, Field: "members that serve", A: fmt.Sprintf("%d of %d", a, len(x.Members)), B: fmt.Sprintf("%d of %d", b, len(y.Members)), Tone: tone}, nil, nil)
		}
		was := map[string]opsMember{}
		for _, m := range x.Members {
			was[p.asLater(m.Name)] = m
		}
		for _, m := range y.Members {
			o, had := was[m.Name]
			ref := obj
			if ref = (opsRef{Kind: "Pod", NS: obj.NS, Name: m.Name}); m.Obj != nil {
				ref = *m.Obj
			}
			row := func(field, a, b, tone string) {
				if a == b {
					return
				}
				r := p.add(opsDiffRow{Cat: opsCatDB, Obj: ref, Field: field, A: a, B: b, Tone: tone, At: m.At, How: m.How}, nil, nil)
				if len(m.Cites) > 0 {
					r.CiteB = &m.Cites[0]
				}
				if len(o.Cites) > 0 {
					r.CiteA = &o.Cites[0]
				}
			}
			if !had {
				row("member", "", orDefault(m.State, "there"), orDefault(m.Tone, "none"))
				continue
			}
			row("member state", o.State, m.State, orDefault(m.Tone, "none"))
			row("role", o.Role, m.Role, "none")
			row("server version", o.Version, m.Version, "change")
		}
	}
}

// ---------------------------------------------------------------- what the operator said

func (p *opsPairing) messages() (out []opsMsgDiff, say string) {
	out = []opsMsgDiff{}
	type side struct {
		groups map[string]opsMsgGroup
		order  []string
		hours  float64
		errs   int
		lines  int
	}
	read := func(c *opsCase, pick string) side {
		s := side{groups: map[string]opsMsgGroup{}}
		first := int64(0)
		for _, op := range c.OperatorView().Operators {
			for _, g := range op.Groups {
				if g.First > 0 && (first == 0 || g.First < first) {
					first = g.First
				}
				if !opsIn(g.Cluster, pick) {
					continue
				}
				key := g.Level + " " + orDefault(g.Sig, g.Message)
				if c == p.a {
					key = p.asLater(key)
				}
				if old, ok := s.groups[key]; ok {
					old.Count += g.Count
					s.groups[key] = old
				} else {
					s.groups[key] = g
					s.order = append(s.order, key)
				}
				if l := strings.ToLower(g.Level); l == "error" || l == "fatal" {
					s.errs++
					s.lines += g.Count
				}
			}
		}
		if first > 0 {
			s.hours = math.Max(float64(c.At.UnixMilli()-first)/3.6e6, 1.0/60)
		}
		return s
	}
	pa, pb := "all", "all"
	if q := p.pairOf(p.pick); q != nil {
		pa, pb = orDefault(q.A, "none"), orDefault(q.B, "none")
	}
	a, b := read(p.a, pa), read(p.b, pb)
	rate := func(n int, h float64) float64 {
		if h == 0 {
			return 0
		}
		return math.Round(float64(n)/h*10) / 10
	}
	counts := map[string]int{}
	put := func(state string, g opsMsgGroup, na, nb int, c *opsCase) {
		counts[state]++
		out = append(out, opsMsgDiff{State: state, Level: g.Level, Message: g.Message, A: na, B: nb, RateA: rate(na, a.hours), RateB: rate(nb, b.hours), First: g.First, Src: c.Src, Cite: g.Cite})
	}
	for _, k := range b.order {
		g := b.groups[k]
		old, had := a.groups[k]
		if !had {
			put("new", g, 0, g.Count, p.b)
			continue
		}
		ra, rb := rate(old.Count, a.hours), rate(g.Count, b.hours)
		if a.hours == 0 || b.hours == 0 {
			ra, rb = float64(old.Count), float64(g.Count)
		}
		if max(old.Count, g.Count) >= 5 && (rb >= 3*ra || ra >= 3*rb) {
			put("rate", g, old.Count, g.Count, p.b)
		}
	}
	for _, k := range a.order {
		if _, still := b.groups[k]; !still {
			put("gone", a.groups[k], a.groups[k].Count, 0, p.a)
		}
	}
	lv := func(m opsMsgDiff) int { // errors first
		return map[string]int{"fatal": 0, "error": 0, "warn": 1, "warning": 1}[strings.ToLower(m.Level)] + map[bool]int{true: 0, false: 2}[regexp.MustCompile(`(?i)^(fatal|error|warn)`).MatchString(m.Level)]
	}
	st := map[string]int{"new": 0, "rate": 1, "gone": 2}
	sort.SliceStable(out, func(i, j int) bool {
		if st[out[i].State] != st[out[j].State] {
			return st[out[i].State] < st[out[j].State]
		}
		return lv(out[i]) < lv(out[j])
	})
	if len(a.order)+len(b.order) == 0 {
		return out, "Neither capture has messages of the operator."
	}
	if a.errs != b.errs {
		tone := "warn"
		if b.errs < a.errs {
			tone = "good"
		}
		r := opsDiffRow{Cat: opsCatOperator, Obj: opsRef{Kind: "Operator", Name: "log"}, Field: "distinct errors", A: strconv.Itoa(a.errs), B: fmt.Sprintf("%d (%s)", b.errs, k8sCount(b.lines, "line", "lines")), Tone: tone}
		for _, m := range out {
			if m.State == "new" && regexp.MustCompile(`(?i)^(fatal|error)`).MatchString(m.Level) {
				r.At, r.How, r.CiteB = m.First, "the first new error", m.Cite
				break
			}
		}
		p.add(r, nil, nil)
	}
	if len(out) == 0 {
		return out, "The operator says the same things in both, about as often."
	}
	var parts []string
	for _, s := range []struct{ k, one, many string }{{"new", "new message", "new messages"}, {"gone", "no longer there", "no longer there"}, {"rate", "at another rate", "at another rate"}} {
		if n := counts[s.k]; n > 0 {
			parts = append(parts, k8sCount(n, s.one, s.many))
		}
	}
	return out, strings.Join(parts, ", ") + "."
}

// ---------------------------------------------------------------- images and texts

func (p *opsPairing) images() (out []opsImageDiff, say string) {
	out = []opsImageDiff{}
	n := 0
	for _, y := range p.b.Kind("StatefulSet", "Deployment", "DaemonSet") {
		x := p.partner[y]
		if x == nil || isSystemNamespace(y.Metadata.Namespace) || !p.in(p.b, y) {
			continue
		}
		for _, l := range []string{"initContainers", "containers"} {
			for _, c := range opsList(y.Get("spec.template.spec." + l)) {
				name := opsText1(c["name"])
				a, b := x.Str("spec.template.spec."+l+"[name="+name+"].image"), opsText1(c["image"])
				if a == "" {
					continue
				}
				n++
				if a != b {
					out = append(out, opsImageDiff{Obj: *y.Ref(), Container: name, A: a, B: b})
				}
			}
		}
	}
	// The same tag can stand for another image: the pods say which was pulled.
	seen := map[string]bool{}
	for _, y := range p.b.Kind("Pod") {
		x := p.partner[y]
		if x == nil || isSystemNamespace(y.Metadata.Namespace) || !p.in(p.b, y) || opsCmpPodDone(y) {
			continue
		}
		for _, s := range opsList(y.Get("status.containerStatuses")) {
			name := opsText1(s["name"])
			at := "status.containerStatuses[name=" + name + "]."
			digest := func(o *opsObj) string { return o.Str(at + "imageID")[strings.LastIndex(o.Str(at+"imageID"), "@")+1:] }
			tag := func(o *opsObj) string { return o.Str("spec.containers[name=" + name + "].image") }
			a, b := digest(x), digest(y)
			key := tag(y) + b
			if a == b || !strings.HasPrefix(a, "sha256:") || !strings.HasPrefix(b, "sha256:") || tag(x) != tag(y) || seen[key] {
				continue
			}
			seen[key] = true
			born, _ := opsCmpBorn(p.b, y)
			out = append(out, opsImageDiff{Obj: *y.Ref(), Container: name, A: tag(x) + " " + a[:19], B: b[:19], Digest: true})
			p.add(opsDiffRow{Cat: opsCatImage, Field: "the image behind the tag", In: "container " + name, A: a[:19], B: b[:19], At: born, By: true, How: "its creation time", path: at + "imageID"}, x, y)
		}
	}
	if len(out) == 0 {
		if n == 0 {
			return out, "There are no images to compare."
		}
		return out, fmt.Sprintf("The images are the same in both (%s).", k8sCount(n, "container", "containers"))
	}
	return out, k8sCount(len(out), "image is", "images are") + " different."
}

const opsCmpConfigLines = 1200 // of all the texts together

// config is the text of the custom resources' specs and of the ConfigMaps, line by line.
func (p *opsPairing) config() []opsConfigDiff {
	out := []opsConfigDiff{}
	left := opsCmpConfigLines
	put := func(o *opsObj, title, file, a, b string) {
		if a == b || left <= 0 {
			return
		}
		d := opsConfigDiff{Title: title, Obj: *o.Ref(), File: file, State: "changed"}
		if a == "" {
			d.State = "new"
		} else if b == "" {
			d.State = "gone"
		}
		d.Lines, d.Cut = k8sDiff(a, b)
		if len(d.Lines) > left {
			d.Lines, d.Cut = d.Lines[:left], true
		}
		left -= len(d.Lines)
		out = append(out, d)
	}
	spec := func(o *opsObj) string {
		if o == nil {
			return ""
		}
		return k8sYAML(o.Spec, false)
	}
	for _, y := range p.b.Objs {
		if x := p.partner[y]; x != nil && opsEngines[strings.ToLower(y.Kind)] != "" && p.b.ClusterOf(y.Ref()) != "" && p.in(p.b, y) {
			put(y, y.Kind+" "+y.Metadata.Name+", its spec", "", p.asLater(spec(x)), spec(y))
		}
	}
	texts := func(o *opsObj) map[string]string {
		out := map[string]string{}
		if o != nil {
			m, _ := o.Get("data").(map[string]any)
			for k, v := range m {
				out[k] = opsText1(v)
			}
		}
		return out
	}
	maps := func(x, y *opsObj) {
		o := y
		if o == nil {
			o = x
		}
		if isSystemNamespace(o.Metadata.Namespace) || o.Metadata.Name == "kube-root-ca.crt" {
			return
		}
		ta, tb := texts(x), texts(y)
		names := map[string]bool{}
		for k := range ta {
			names[k] = true
		}
		for k := range tb {
			names[k] = true
		}
		for _, k := range sortedBoolKeys(names) {
			if !opsCmpNoise.MatchString(k) {
				put(o, "ConfigMap "+o.Metadata.Name+", "+k, k, p.asLater(ta[k]), tb[k])
			}
		}
	}
	for _, y := range p.b.Kind("ConfigMap") {
		if p.in(p.b, y) {
			maps(p.partner[y], y)
		}
	}
	for _, x := range p.a.Kind("ConfigMap") {
		if !p.taken[x] && p.in(p.a, x) {
			maps(x, nil)
		}
	}
	return out
}

// ---------------------------------------------------------------- settings, and the first change

func opsCmpLeaf(field string) string {
	f := field[strings.LastIndex(field, ".")+1:]
	return strings.ToLower(strings.ReplaceAll(f, "-", "_"))
}

// follow joins what the operator made to the setting it was made from: the same value in a StatefulSet as in
// the custom resource is one change. Then it gives a setting the time of what it brought about.
func (p *opsPairing) follow() {
	var roots []*opsDiffRow
	for _, r := range p.rows {
		if r.Set {
			roots = append(roots, r)
		}
	}
	sameCluster := func(r, s *opsDiffRow) bool {
		cr, cs := p.b.ClusterOf(&r.Obj), p.b.ClusterOf(&s.Obj)
		return cr == cs || cs == ""
	}
	for _, r := range p.rows {
		if r.Set || !r.rendered || r.b == nil {
			continue
		}
		var near *opsDiffRow
		n := 0
		for _, s := range roots {
			if !sameCluster(r, s) {
				continue
			}
			if opsCmpNamed(r, s) || opsCmpWrote(r, s) {
				r.Follows, n = s.ID, 0
				break
			}
			if near = s; opsCmpLeaf(s.Field) == opsCmpLeaf(r.Field) && s.B == r.B && (s.A == r.A || s.A == "" || r.A == "") {
				r.Follows, n = s.ID, 0
				break
			}
			if s.a != nil && s.a.Kind != "ConfigMap" {
				n++
			}
		}
		// Another value, and only one setting it can be from: a buffer pool the operator works out from memory.
		if r.Follows == "" && n == 1 && len(roots) == 1 && (r.Cat == opsCatConfig || r.Cat == opsCatImage || r.Cat == opsCatStorage || strings.Contains(r.Field, "updateRevision")) {
			r.Follows = near.ID
		}
	}
	// Nothing in a custom resource explains it: then the rendered text is the change there is to tell.
	if len(roots) == 0 {
		seen := map[string]*opsDiffRow{}
		order := append([]*opsDiffRow{}, p.rows...)
		sort.SliceStable(order, func(i, j int) bool { // the ConfigMap before the workload that carries it
			cm := func(r *opsDiffRow) bool { return r.Obj.Kind == "ConfigMap" }
			return cm(order[i]) && !cm(order[j])
		})
		for _, r := range order {
			if !r.rendered || r.Cat != opsCatConfig && r.Cat != opsCatImage && r.Cat != opsCatStorage || r.State != "changed" && r.In == "" && r.path == "" {
				continue
			}
			key := opsCmpLeaf(r.Field) + "\x00" + r.A + "\x00" + r.B
			if s := seen[key]; s != nil {
				r.Follows = s.ID
				continue
			}
			seen[key] = r
			r.Set = true
		}
	}
	byID := map[string]*opsDiffRow{}
	for _, r := range p.rows {
		byID[r.ID] = r
	}
	// The time of a setting without one: the first thing that was made from it, or the new revision of a
	// workload of its cluster when it is the only setting that changed.
	give := func(s, r *opsDiffRow) {
		if r.At == 0 || r.Cat == opsCatPod && r.Field != "the object" {
			return
		}
		if s.At == 0 || s.By && r.At < s.At {
			s.At, s.By, s.How, s.grace = r.At, true, r.Obj.Kind+" "+r.Obj.Name+" had it by then: "+r.How, r.grace
		}
	}
	read := map[string]bool{}
	for _, r := range p.rows {
		if r.Set && r.At > 0 {
			read[r.ID] = true
		}
	}
	for _, r := range p.rows {
		if s := byID[r.Follows]; s != nil && !read[s.ID] {
			give(s, r)
		}
	}
	// The settings of a configuration reach a pod with the workload's next revision, which carries their hash.
	for _, y := range p.b.Kind("StatefulSet") {
		x := p.partner[y]
		if x == nil || !p.in(p.b, y) {
			continue
		}
		was, now := x.Get("spec.template.metadata.annotations"), y.Get("spec.template.metadata.annotations")
		ma, _ := was.(map[string]any)
		mb, _ := now.(map[string]any)
		hashed := false
		for k, v := range mb {
			hashed = hashed || strings.Contains(k, "config") && strings.Contains(k, "hash") && opsText1(ma[k]) != opsText1(v)
		}
		w := p.revision(y)
		if !hashed || w.at == 0 || p.other {
			continue
		}
		grace, _ := y.Num("spec.template.spec.terminationGracePeriodSeconds")
		for _, r := range p.rows {
			if r.Set && r.In != "" && !read[r.ID] && sameCluster(r, &opsDiffRow{Obj: *y.Ref()}) && opsCmpPartOf(r, y) {
				give(r, &opsDiffRow{Cat: opsCatConfig, Obj: *y.Ref(), At: w.at, By: w.by, How: w.how, grace: int64(grace) * 1000})
			}
		}
	}
	var sets []*opsDiffRow
	for _, r := range p.rows {
		if r.Set {
			sets = append(sets, r)
		}
	}
	if len(sets) == 1 && sets[0].At == 0 {
		for _, r := range p.rows {
			if r.Field == "status.updateRevision" && sameCluster(r, sets[0]) {
				give(sets[0], r)
			}
		}
	}
}

// opsCmpNamed: an object that is new with a new part of the custom resource carries its name: the pods of an
// instance set, the CronJob of a schedule.
func opsCmpNamed(r, s *opsDiffRow) bool {
	i := strings.LastIndex(s.path, "[name=")
	if i < 0 || !strings.HasSuffix(s.path, "]") || s.State == "changed" || r.State != s.State {
		return false
	}
	name := s.path[i+6 : len(s.path)-1]
	return r.Field == "the object" && strings.Contains("-"+r.Obj.Name+"-", "-"+name+"-")
}

// opsCmpWrote: a ConfigMap that holds the setting's line as it is in the custom resource.
func opsCmpWrote(r, s *opsDiffRow) bool {
	if r.Obj.Kind != "ConfigMap" || s.In == "" || s.B == "" || r.b == nil || r.State == "changed" && r.In == "" {
		return false
	}
	if r.State == "changed" {
		return opsCmpLeaf(r.Field) == opsCmpLeaf(s.Field) && r.B == s.B
	}
	m, _ := r.b.Get("data").(map[string]any)
	for _, v := range m {
		if vals, _ := opsCmpSettings(opsText1(v)); vals != nil {
			for k, w := range vals {
				if _, name, _ := strings.Cut(k, "\x00"); opsCmpLeaf(name) == opsCmpLeaf(s.Field) && w == s.B {
					return true
				}
			}
		}
	}
	return false
}

// opsCmpPartOf says whether a configuration of the custom resource is that of a workload: spec.pxc.configuration
// is of cluster1-pxc, not of cluster1-haproxy.
func opsCmpPartOf(r *opsDiffRow, y *opsObj) bool {
	if r.Obj.Kind == "ConfigMap" {
		return strings.HasPrefix(r.Obj.Name, y.Metadata.Name) || strings.HasSuffix(r.Obj.Name, y.Metadata.Name)
	}
	s := opsSteps(strings.TrimPrefix(r.path, "spec."))
	if len(s) < 2 {
		return true
	}
	part := strings.Trim(s[0], "[]")
	if part == "replsets" && len(s) > 1 {
		_, part, _ = strings.Cut(strings.Trim(s[1], "[]"), "=")
	}
	return strings.HasSuffix(y.Metadata.Name, "-"+part)
}

// first marks the earliest change that has a time.
//
// A setting whose time is only "by then" was at work before that: a pod has its grace period to stop before
// the first one of the new revision is made. And a second between two clocks says nothing about which was first.
func (p *opsPairing) first() *opsDiffRow {
	var m *opsDiffRow
	for _, r := range p.rows {
		if r.At == 0 || r.Cat == opsCatBackup || r.Cat == opsCatOperator || r.Cat == opsCatDB {
			continue
		}
		if m == nil || r.At < m.At || r.At == m.At && r.Set && !m.Set {
			m = r
		}
	}
	if m == nil {
		return nil
	}
	if !m.Set {
		var s *opsDiffRow
		for _, r := range p.rows {
			slack := int64(5000)
			if r.By {
				slack = r.grace + 60_000
			}
			if r.Set && r.At > 0 && r.At-m.At <= slack && (s == nil || r.At < s.At) {
				s = r
			}
		}
		if s != nil {
			m = s
		}
	}
	m.First = true
	for _, r := range p.rows { // several settings that came with one revision are one change
		if m.Set && r.Set && r.At == m.At {
			r.First = true
		}
	}
	return m
}

// ---------------------------------------------------------------- the words

func (p *opsPairing) when(ms int64) string {
	t, a, b := time.UnixMilli(ms).UTC(), p.a.At.UTC(), p.b.At.UTC()
	if d := t.Format("2006-01-02"); d == a.Format("2006-01-02") && d == b.Format("2006-01-02") {
		return t.Format("15:04 UTC")
	}
	return t.Format("2 Jan 15:04 UTC")
}

// opsCmpApart is a length of time in words: "4 hours 4 minutes", "3 days".
func opsCmpApart(ms int64) string {
	if ms < 0 {
		ms = -ms
	}
	m := ms / 60000
	switch {
	case ms < 60000:
		return k8sCount(int(ms/1000), "second", "seconds")
	case m < 60:
		return k8sCount(int(m), "minute", "minutes")
	case m < 48*60:
		s := k8sCount(int(m/60), "hour", "hours")
		if m%60 > 0 {
			s += " " + k8sCount(int(m%60), "minute", "minutes")
		}
		return s
	}
	s := k8sCount(int(m/1440), "day", "days")
	if h := m % 1440 / 60; h > 0 && m < 7*1440 {
		s += " " + k8sCount(int(h), "hour", "hours")
	}
	return s
}

// opsCmpSettingText is what became of a setting, for the middle of a sentence.
func (p *opsPairing) settingText(r *opsDiffRow) string {
	name := strings.TrimPrefix(r.Field, "spec.")
	whose := ""
	if n := 0; r.Obj.Kind != "ConfigMap" {
		for _, q := range p.pairs {
			if p.pick == "all" || q.ID == p.pick {
				n++
			}
		}
		if !k8sIsDatabaseKind(r.Obj.Kind) || n > 1 {
			whose = " of " + r.Obj.Name
		}
	}
	if r.Field == "the object" || r.Obj.Kind == "ConfigMap" && r.In == "" {
		name = r.Obj.Kind + " " + r.Obj.Name
		if r.State != "gone" && r.Field != "the object" {
			return name + " changed"
		}
		return name + map[bool]string{true: " was removed", false: " was added"}[r.State == "gone"]
	}
	if r.Cat == opsCatImage {
		if r.Field == "the image behind the tag" {
			return "the image behind a tag in " + r.Obj.Name + " is another one"
		}
		name = "the image of " + strings.TrimSuffix(strings.TrimSuffix(name, ".image"), "image")
		if strings.HasSuffix(name, " of ") {
			name += r.Obj.Name
		}
	}
	if !strings.HasSuffix(name, whose) {
		name += whose
	}
	switch {
	case strings.Contains(r.A+r.B, k8sMasked):
		return name + " changed (its value is not shown)"
	case r.block:
		return name + map[bool]string{true: " was removed", false: " was added"}[r.B == ""]
	case r.A == "":
		return name + " was set to " + opsCmpCut(r.B, 80)
	case r.B == "":
		return name + " was removed (it was " + opsCmpCut(r.A, 80) + ")"
	}
	return name + " went from " + opsCmpCut(r.A, 80) + " to " + opsCmpCut(r.B, 80)
}

func opsCmpCut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// problems sorts the two lists by signature.
func (p *opsPairing) problems(la, lb []*opsProblem, out *opsComparison) {
	out.New, out.Still, out.Gone = []opsCompareProblem{}, []opsCompareProblem{}, []opsCompareProblem{}
	where := func(id string) string {
		if q := p.pairOf(id); q != nil {
			return q.ID
		}
		return id
	}
	sig := func(c *opsCase, x *opsProblem) string {
		s, _, _ := strings.Cut(x.Sig, "@") // "@cluster" is there only when a capture has several
		if c == p.a {
			s = p.asLater(s)
		}
		return where(x.Cluster) + "\x00" + s
	}
	name := func(c *opsCase, x *opsProblem) string {
		if x.Obj == nil {
			return ""
		}
		if c == p.a {
			return p.asLater(x.Obj.Name)
		}
		return x.Obj.Name
	}
	item := func(c *opsCase, x *opsProblem) opsCompareProblem {
		return opsCompareProblem{ID: x.ID, Src: c.Src, Sig: x.Sig, Title: x.Title, Severity: x.Severity, Since: x.Since, Now: x.Now, Cluster: where(x.Cluster), Obj: x.Obj, Aside: x.Aside != nil}
	}
	used := map[*opsProblem]bool{}
	was := map[*opsProblem]*opsProblem{}
	for _, exact := range []bool{true, false} { // the same object first, then the same signature
		for _, y := range lb {
			if was[y] != nil {
				continue
			}
			for _, x := range la {
				if !used[x] && sig(p.a, x) == sig(p.b, y) && (!exact || name(p.a, x) == name(p.b, y)) {
					used[x], was[y] = true, x
					break
				}
			}
		}
	}
	var first *opsDiffRow
	for _, r := range p.rows {
		if r.First {
			first = r
		}
	}
	for _, y := range lb {
		it := item(p.b, y)
		x := was[y]
		if x == nil {
			switch {
			case p.other:
				it.Detail = "Not in the other cluster's capture."
			case y.Since > 0 && y.Since <= p.a.At.UnixMilli():
				it.Detail = "It dates from " + p.when(y.Since) + ", before the earlier capture, which does not show it."
			case y.Since > 0 && first != nil && first.At > 0 && y.Since >= first.At:
				it.Detail = "Started " + p.when(y.Since) + ", " + opsCmpApart(y.Since-first.At) + " after the first change."
			case y.Since > 0:
				it.Detail = "Started " + p.when(y.Since) + "."
			default:
				it.Detail = "Not in the earlier capture."
			}
			out.New = append(out.New, it)
			continue
		}
		switch {
		case x.Severity != y.Severity:
			it.Was = x.Severity
			it.Detail = "It was a " + x.Severity + " before and is a " + y.Severity + " now."
			if y.Severity == "critical" || y.Severity == "warning" && x.Severity == "note" {
				it.Detail = "Worse: it was a " + x.Severity + " before and is " + y.Severity + " now."
			}
		case x.Now && !y.Now:
			it.Detail = "In both, and over by the later capture."
		case y.Since > 0 && y.Since <= p.a.At.UnixMilli():
			it.Detail = "In both, since " + p.when(y.Since) + "."
		case y.Since > p.a.At.UnixMilli() && !p.other:
			it.Detail = "In both, and it began again " + p.when(y.Since) + "."
		default:
			it.Detail = "The same in both."
		}
		out.Still = append(out.Still, it)
	}
	for _, x := range la {
		if used[x] {
			continue
		}
		it := item(p.a, x)
		it.Detail = "Not in the later capture."
		if x.Obj != nil {
			k := strings.ToLower(x.Obj.Kind)
			held := p.b.Kind(x.Obj.Kind)
			for _, r := range p.rows {
				if r.a != nil && r.a == p.a.ByRef(x.Obj) && (r.Tone == "good" || r.State == "gone") {
					it.Detail = r.Obj.Name + ": " + r.Field + " " + orDefault(r.A, "none") + " before, " + orDefault(r.B, "none") + " now."
					break
				}
			}
			if !strings.EqualFold(k, "Operator") && p.a.ByRef(x.Obj) != nil && len(held) == 0 && p.skip[k] {
				it.Unsure = true
				it.Detail = "The later capture has no list of " + x.Obj.Kind + ", so it cannot show whether this is over."
			}
		}
		out.Gone = append(out.Gone, it)
	}
}

func (p *opsPairing) account(out *opsComparison) {
	say := func(t string, bold bool) {
		out.Account = append(out.Account, opsCompareText{opsText: opsText{T: t, Bold: bold}})
	}
	link := func(x opsCompareProblem) {
		out.Account = append(out.Account, opsCompareText{opsText: opsText{T: x.Title, Prob: x.ID}, Src: x.Src})
	}
	list := func(l []opsCompareProblem, most int) {
		for i, x := range l {
			if i == most {
				say(fmt.Sprintf(" and %d more", len(l)-most), false)
				break
			}
			if i > 0 {
				say("; ", false)
			}
			link(x)
		}
	}
	open := func(l []opsCompareProblem) (o []opsCompareProblem) {
		for _, x := range l {
			if !x.Aside {
				o = append(o, x)
			}
		}
		return o
	}
	var sets []*opsDiffRow
	for _, r := range p.rows {
		if r.Set {
			sets = append(sets, r)
		}
	}
	// What was first is told first.
	sort.SliceStable(sets, func(i, j int) bool { return sets[i].First && !sets[j].First })
	out.Settings = len(sets)
	begin := "Between the two, "
	if p.other {
		begin = "These are two different clusters. Between them, "
	}
	say(begin, false)
	switch n := len(sets); {
	case n == 0 && p.other:
		say("no setting is different", true)
		say(".", false)
	case n == 0:
		say("no setting changed", true)
		say(".", false)
	case n == 1:
		say(map[bool]string{false: "one setting changed", true: "one setting is different"}[p.other], true)
		say(": "+p.settingText(sets[0])+".", false)
	case n <= 3:
		say(fmt.Sprintf(map[bool]string{false: "%d settings changed", true: "%d settings are different"}[p.other], n), true)
		var t []string
		for _, r := range sets {
			t = append(t, p.settingText(r))
		}
		say(": "+strings.Join(t, "; ")+".", false)
	default:
		say(fmt.Sprintf(map[bool]string{false: "%d settings changed", true: "%d settings are different"}[p.other], n), true)
		say(", among them: "+p.settingText(sets[0])+"; "+p.settingText(sets[1])+"; "+p.settingText(sets[2])+".", false)
	}
	var first *opsDiffRow
	for _, r := range p.rows {
		if r.First {
			first = r
		}
	}
	if first != nil && !first.Set && len(out.Rows) > 0 {
		what := first.Field + " went from " + orDefault(first.A, "none") + " to " + orDefault(first.B, "none")
		switch first.Field {
		case "the object":
			what = first.B
		case "the pod itself":
			what = "made again"
		}
		say(" The first change that has a time is "+first.Obj.Kind+" "+first.Obj.Name+": "+what+
			map[bool]string{true: ", by ", false: ", at "}[first.By]+p.when(first.At)+".", false)
	}
	fresh, still, gone := open(out.New), open(out.Still), open(out.Gone)
	if len(fresh) > 0 {
		after := first != nil && first.Set
		for _, x := range fresh {
			after = after && x.Since > 0 && x.Since >= first.At
		}
		// After it, not because of it: that is the problem's own account to say.
		switch {
		case after:
			say(" "+opsCmpTimes(len(fresh), "new problem", "new problems")+" started after it: ", false)
		default:
			say(" "+opsCmpTimes(len(fresh), "new problem", "new problems")+": ", false)
		}
		list(fresh, 3)
		say(".", false)
	} else if len(out.Still)+len(out.Gone) > 0 {
		say(" No new problem.", false)
	}
	if len(still) > 0 {
		say(map[bool]string{true: " In both: ", false: " Already there at " + p.when(p.a.At.UnixMilli()) + ": "}[p.other], false)
		list(still, 3)
		say(".", false)
	}
	if len(gone) > 0 {
		sure, unsure := []opsCompareProblem{}, 0
		for _, x := range gone {
			if x.Unsure {
				unsure++
			} else {
				sure = append(sure, x)
			}
		}
		if len(sure) > 0 {
			say(map[bool]string{true: " Only in the first: ", false: " Gone: "}[p.other], false)
			list(sure, 3)
			say(".", false)
		}
		if unsure > 0 {
			say(" The later capture cannot show whether "+k8sCount(unsure, "other problem is", "other problems are")+" over.", false)
		}
	}
	if len(sets) == 0 && len(fresh)+len(gone)+len(still) == 0 && len(p.rows) == 0 {
		say(" Nothing else that matters is different either.", false)
	}
	var b strings.Builder
	for _, t := range out.Account {
		b.WriteString(t.T)
	}
	out.Plain = b.String()
}

func opsCmpTimes(n int, one, many string) string {
	if n == 1 {
		return "One " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// line is what the two are to each other, under the account's title.
func (p *opsPairing) line(out *opsComparison) {
	parts := []string{opsCmpApart(out.Apart) + " apart"}
	hows := map[string]int{}
	for _, q := range p.pairs {
		if p.pick == "all" || q.ID == p.pick {
			hows[q.How]++
		}
	}
	n := 0
	for range hows {
		n++
	}
	switch {
	case n == 0:
		out.Same = "none"
		parts = append(parts, "no database cluster in either")
	case n == 1 && hows["uid"] > 0:
		out.Same = "uid"
		parts = append(parts, plural(hows["uid"], "same cluster (the custom resource's uid matches)", "the same clusters (the uids of the custom resources match)"))
	case n == 1 && hows["name"] > 0:
		out.Same = "uid"
		parts = append(parts, "matched by name (there is no uid to be sure by)")
	case n == 1 && hows["again"] > 0:
		out.Same = "again"
		parts = append(parts, "the same name, and not the same cluster: the custom resource has another uid")
	case hows["uid"]+hows["name"]+hows["again"] == 0:
		out.Same = "other"
		parts = append(parts, "different clusters")
	default:
		out.Same = "mixed"
		parts = append(parts, fmt.Sprintf("%s matched by uid, %d not", k8sCount(hows["uid"], "cluster", "clusters"), len(p.pairs)-hows["uid"]))
	}
	va, vb := map[string]bool{}, map[string]bool{}
	ver := func(c *opsCase, m map[string]bool, id func(opsComparePair) string) {
		for _, q := range p.pairs {
			if cl := c.Cluster(id(q)); cl != nil && (p.pick == "all" || q.ID == p.pick) && cl.Version != "" {
				m[cl.Version] = true
			}
		}
	}
	ver(p.a, va, func(q opsComparePair) string { return q.A })
	ver(p.b, vb, func(q opsComparePair) string { return q.B })
	x, y := strings.Join(sortedBoolKeys(va), ", "), strings.Join(sortedBoolKeys(vb), ", ")
	switch {
	case x == "" || y == "":
	case x != y:
		parts = append(parts, "operator "+x+" before, "+y+" after")
	case len(out.Images) == 0:
		parts = append(parts, "same operator and images")
	default:
		parts = append(parts, "same operator, "+k8sCount(len(out.Images), "image is", "images are")+" different")
	}
	out.Line = strings.Join(parts, " · ")
}

// ---------------------------------------------------------------- all of it

// opsCompare reads two captures together. la and lb are their problems, with what was set aside.
func opsCompare(a, b *opsCase, pick string, la, lb []*opsProblem) *opsComparison {
	p := opsCmpPair(a, b, pick)
	p.build()
	out := &opsComparison{A: opsCmpSideOf(a), B: opsCmpSideOf(b), Pairs: p.pairs, Cluster: p.pick, Apart: b.At.UnixMilli() - a.At.UnixMilli(), Rows: []opsDiffRow{}}
	out.Images, out.ImagesSay = p.images()
	out.Messages, out.MsgSay = p.messages()
	p.follow()
	var first *opsDiffRow
	if !p.other {
		first = p.first()
	}
	back := out.Apart < 0
	out.Config = p.config()
	q := p.pairOf(p.pick)
	mine := func(c *opsCase, l []*opsProblem) (o []*opsProblem) {
		for _, x := range l {
			id := ""
			if q != nil {
				if id = q.A; c == b {
					id = q.B
				}
				id = orDefault(id, "none")
			}
			if opsIn(x.Cluster, id) {
				o = append(o, x)
			}
		}
		return o
	}
	p.problems(mine(a, la), mine(b, lb), out)

	rows := slices.Clone(p.rows)
	sort.SliceStable(rows, func(i, j int) bool {
		x, y := rows[i], rows[j]
		switch {
		case x.First != y.First:
			return x.First
		case x.Cat != y.Cat:
			return opsCmpCatRank[x.Cat] < opsCmpCatRank[y.Cat]
		case x.Set != y.Set:
			return x.Set
		case x.Tone != y.Tone:
			return opsCmpToneRank[x.Tone] < opsCmpToneRank[y.Tone]
		}
		return x.Obj.Name < y.Obj.Name
	})
	if len(rows) > opsCmpRowsMax {
		out.Left = len(rows) - opsCmpRowsMax
		rows = rows[:opsCmpRowsMax]
	}
	for _, r := range rows {
		if r.path != "" || r.State != "changed" {
			field := orDefault(r.path, "metadata.name")
			if r.a != nil && r.CiteA == nil {
				r.CiteA = opsCmpPtr(a.Cite(r.a, field, r.Field+": "+orDefault(r.A, "not there")))
			}
			if r.b != nil && r.CiteB == nil {
				r.CiteB = opsCmpPtr(b.Cite(r.b, field, r.Field+": "+orDefault(r.B, "not there")))
			}
		}
		if r.path != "" && r.In != "" { // a setting inside a text: the line of the setting itself
			for _, s := range []struct {
				c  *opsCase
				o  *opsObj
				ct *opsCite
			}{{a, r.a, r.CiteA}, {b, r.b, r.CiteB}} {
				if s.o != nil && s.ct != nil && s.ct.Line > 0 {
					if ct := s.c.CiteText(s.o.File, r.Field, s.ct.Claim, s.ct.Line); ct.Line > 0 && ct.Line <= s.o.End {
						s.ct.Line, s.ct.Excerpt = ct.Line, ct.Excerpt
					}
				}
			}
		}
		out.Rows = append(out.Rows, *r)
	}
	p.account(out)
	p.line(out)
	switch {
	case p.other:
		out.FirstSay = "These are two different clusters, so nothing here changed first."
	case first == nil && len(rows) == 0:
		out.FirstSay = ""
	case back:
		out.FirstSay = "Read backwards, no change is marked as the first."
	case first == nil:
		out.FirstSay = "The captures have no time for any of these changes, so none is marked as the first."
	default:
		n := 0
		for _, r := range p.rows {
			if r.First {
				n++
			}
		}
		out.FirstAt = first.At
		at := map[bool]string{false: ", " + p.when(first.At), true: ": " + p.when(first.At) + " at the latest"}[first.By]
		out.FirstSay = plural(n, "The highlighted row is the earliest change that has a time", "The highlighted rows are the earliest changes that have a time") + at + " (" + first.How + ")."
	}
	out.Notes = opsSome(p.notes)
	return out
}

func opsCmpSideOf(c *opsCase) opsCompareSide {
	s := opsCompareSide{Src: c.Src, Name: c.M.Source, At: c.At.UnixMilli()}
	if c.Dump != nil {
		s.Name, s.Note = c.Dump.label(), c.Dump.Note
	}
	return s
}

// handleOpsCompare: ?a=dump:1&b=dump:2, in any order: the earlier one is always "before". &asked=1 keeps
// the order they were given in, for reading a change backwards. &cluster= picks one of the pairs.
func (a *App) handleOpsCompare(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("a") == "" || q.Get("b") == "" {
		writeErr(w, http.StatusBadRequest, "Pick two captures: a and b, each dump:<id>.")
		return
	}
	x, ok := a.opsForSrc(w, r, q.Get("a"))
	if !ok {
		return
	}
	y, ok := a.opsForSrc(w, r, q.Get("b"))
	if !ok {
		return
	}
	if x.Src == y.Src {
		writeErr(w, http.StatusBadRequest, "Both are the same capture. Pick another one to compare it with.")
		return
	}
	later := x.At.After(y.At)
	if later && q.Get("asked") == "" {
		x, y = y, x
		later = false
	}
	out := opsCompare(x, y, q.Get("cluster"), a.opsProblemsFor(x, "all"), a.opsProblemsFor(y, "all"))
	if out.Backwards = later; later {
		out.Notes = append([]string{"This is read backwards: the first of the two is the later capture."}, out.Notes...)
	}
	writeJSON(w, http.StatusOK, out)
}

func init() {
	opsRoutes = append(opsRoutes, apiRoute{Method: "GET", Path: "/api/opsummary/compare", Group: gOpSum, Handler: m((*App).handleOpsCompare),
		Summary: "What changed between two kept captures: the problems that are new, still there and gone, every difference that matters with the earliest marked, configuration, images and the operator's messages. ?a=dump:<id>&b=dump:<id>, ?cluster=; ?asked=1 keeps their order."})
}
