package main

import (
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// k8smoment.go: one moment of a Kubernetes cluster, and the board made from it.
//
// Live, captured and recorded clusters all become a k8sMoment first. Everything the page shows
// beside the objects themselves (relations, reasons, bars, operations, roles) is a pure function
// of a moment, so the three draw one board and each rule is tested from a fixture.
//
// The tone rule of k3dstates.go holds here: nothing in this file or its callers changes an
// object's tone. A reason, a risk or a stuck object is a note beside the card.

// k8sEvent is one Kubernetes event, Normal ones included.
type k8sEvent struct {
	UID       string `json:"uid"`
	Type      string `json:"type"` // Normal | Warning
	Reason    string `json:"reason"`
	Message   string `json:"message"`
	Count     int    `json:"count"`
	First     string `json:"first,omitempty"`
	Last      string `json:"last,omitempty"`
	Source    string `json:"source,omitempty"`  // the component that wrote it
	Host      string `json:"host,omitempty"`    // the node it wrote it on
	Created   string `json:"created,omitempty"` // when the API server stored it, where that is not First
	ObjUID    string `json:"objUid,omitempty"`
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`

	seen int64 // when it was read, ms: how long it stays on a board is counted from here
}

// k8sMoment is what is known about a cluster at one time.
type k8sMoment struct {
	At        time.Time
	Source    string // live | capture | recording
	Operator  string // the frame's operator key, "" when unknown
	Namespace string // the operator's namespace, "" when unknown
	Items     []k3dRawItem
	Events    []k8sEvent
	Metrics   *k8sMetrics              // nil: none could be read (MetricsNote says why)
	DB        map[string]k8sDBReading  // pod UID → what the database said, when asked
	Recent    []k8sEntry               // the journal up to At, oldest first; nil on a capture
	Files     func(name string) []byte // a capture's file by path; nil elsewhere

	FileNames     func() []string // a capture's file names; nil elsewhere
	MetricsNote   string
	MetricHistory []k8sMetrics // the recording's samples up to At, oldest first

	byUID  map[string]int
	byRef  map[string]int
	byKind map[string][]int
	evOf   map[string][]int // events by the uid and by the address of what they are about
	evN    int
	edges  []k8sEdge
	objs   []k3dStateObj
	objAt  map[string]int
	roles  map[string]k8sRole
	place  *k8sPlacement
}

// k8sRefKey is an object's address: "pod/pxc/cluster1-pxc-0".
func k8sRefKey(kind, ns, name string) string {
	return strings.ToLower(kind) + "/" + ns + "/" + name
}

// k8sUID is the key a card has: the object's uid, or its address when it carries none.
func k8sUID(it *k3dRawItem) string {
	if it.Metadata.UID != "" {
		return it.Metadata.UID
	}
	return k8sRefKey(it.Kind, it.Metadata.Namespace, it.Metadata.Name)
}

func (m *k8sMoment) index() {
	if m.byUID != nil {
		return
	}
	m.byUID, m.byRef, m.byKind = make(map[string]int, len(m.Items)), make(map[string]int, len(m.Items)), map[string][]int{}
	for i := range m.Items {
		it := &m.Items[i]
		m.byUID[k8sUID(it)] = i
		k := strings.ToLower(it.Kind)
		m.byKind[k] = append(m.byKind[k], i)
		key := k8sRefKey(it.Kind, it.Metadata.Namespace, it.Metadata.Name)
		if j, taken := m.byRef[key]; taken && !k8sBuiltinGroup(k8sGroupOf(it)) && k8sBuiltinGroup(k8sGroupOf(&m.Items[j])) {
			continue // another API's Service does not hide the cluster's own
		}
		m.byRef[key] = i
	}
	m.indexEvents()
}

func (m *k8sMoment) indexEvents() {
	m.evOf, m.evN = make(map[string][]int, len(m.Events)), len(m.Events)
	for i := range m.Events {
		e := &m.Events[i]
		if e.ObjUID != "" {
			m.evOf[e.ObjUID] = append(m.evOf[e.ObjUID], i)
		}
		ref := k8sRefKey(e.Kind, e.Namespace, e.Name)
		m.evOf[ref] = append(m.evOf[ref], i)
	}
}

// item is the object with that uid, or nil.
func (m *k8sMoment) item(uid string) *k3dRawItem {
	m.index()
	if i, ok := m.byUID[uid]; ok {
		return &m.Items[i]
	}
	return nil
}

// find is the object at that address, or nil. kind in any case; ns "" for a cluster-scoped one.
func (m *k8sMoment) find(kind, ns, name string) *k3dRawItem {
	m.index()
	if i, ok := m.byRef[k8sRefKey(kind, ns, name)]; ok {
		return &m.Items[i]
	}
	return nil
}

// ofKind lists the objects of one kind (any case), in the moment's order.
func (m *k8sMoment) ofKind(kind string) []*k3dRawItem {
	m.index()
	at := m.byKind[strings.ToLower(kind)]
	if len(at) == 0 {
		return nil
	}
	out := make([]*k3dRawItem, len(at))
	for i, n := range at {
		out[i] = &m.Items[n]
	}
	return out
}

// eventsOf lists the events about one object, newest first.
func (m *k8sMoment) eventsOf(it *k3dRawItem) []k8sEvent {
	m.index()
	if m.evN != len(m.Events) {
		m.indexEvents()
	}
	at := m.evOf[k8sRefKey(it.Kind, it.Metadata.Namespace, it.Metadata.Name)]
	if it.Metadata.UID != "" {
		at = append(append([]int(nil), m.evOf[it.Metadata.UID]...), at...)
		sort.Ints(at)
	}
	var out []k8sEvent
	last := -1
	for _, i := range at {
		if i == last {
			continue
		}
		last = i
		e := m.Events[i]
		if (it.Metadata.UID != "" && e.ObjUID == it.Metadata.UID) ||
			(strings.EqualFold(e.Kind, it.Kind) && e.Name == it.Metadata.Name && e.Namespace == it.Metadata.Namespace &&
				(e.ObjUID == "" || it.Metadata.UID == "")) {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Last > out[j].Last })
	return out
}

// objects is every card, toned by k3dstates.go's rules and carrying its warnings.
func (m *k8sMoment) objects() []k3dStateObj {
	if m.objs != nil {
		return m.objs
	}
	warn, starting := map[string][]k3dStateEvent{}, map[string]int{}
	startup, _ := k8sStartupEvents(m, m.Events)
	for _, e := range m.Events {
		if e.Type != "Warning" {
			continue
		}
		ev := k3dStateEvent{Reason: e.Reason, Message: e.Message, Count: e.Count, At: e.Last}
		key := e.ObjUID
		if key == "" || m.item(key) == nil {
			it := m.find(e.Kind, e.Namespace, e.Name)
			if it == nil || (e.ObjUID != "" && it.Metadata.UID != "" && it.Metadata.UID != e.ObjUID) {
				continue
			}
			key = k8sUID(it)
		}
		if startup[e.UID] {
			starting[key] += e.Count
			continue
		}
		warn[key] = append(warn[key], ev)
	}
	objs := make([]k3dStateObj, 0, len(m.Items))
	for _, it := range m.Items {
		o := k3dStateOf(it)
		o.StartupN = starting[o.UID]
		if evs := warn[o.UID]; len(evs) > 0 {
			sort.SliceStable(evs, func(i, j int) bool { return evs[i].At > evs[j].At })
			o.EventsN = len(evs)
			if len(evs) > k3dStateMaxEvents {
				evs = evs[:k3dStateMaxEvents]
			}
			o.Events = evs
		}
		objs = append(objs, o)
	}
	sortK3DStates(objs)
	m.objs = objs
	m.objAt = make(map[string]int, len(objs))
	for i := range objs {
		m.objAt[objs[i].UID] = i
	}
	return objs
}

// object is one card, or nil.
func (m *k8sMoment) object(uid string) *k3dStateObj {
	m.objects()
	if i, ok := m.objAt[uid]; ok {
		return &m.objs[i]
	}
	return nil
}

// ---------------------------------------------------------------- the board

// k8sNote is a chip or a line beside a card. It never changes the card's tone.
type k8sNote struct {
	Kind   string `json:"kind"`             // because | affects | stuck | reason | risk
	Text   string `json:"text"`             // the chip
	Detail string `json:"detail,omitempty"` // the longer line, on hover and in the pane
	To     string `json:"to,omitempty"`     // the uid the chip opens
	N      int    `json:"n,omitempty"`      // affects: how many
}

// k8sRole is a database pod's role line.
type k8sRole struct {
	Role   string `json:"role"`             // primary | replica | member | arbiter | mongos | proxy | …
	Writer bool   `json:"writer,omitempty"` // it receives the writes
	Text   string `json:"text"`             // "Primary · 3 of 3 members", as the card prints it
	Source string `json:"source"`           // where it was read, in words
	At     string `json:"at,omitempty"`     // for a database reading: when

	Pod     string `json:"pod,omitempty"`     // its name
	Cluster string `json:"cluster,omitempty"` // uid of the cluster it belongs to
	Set     string `json:"set,omitempty"`     // the replica set, on a sharded cluster
	Size    int    `json:"size,omitempty"`    // members the cluster has, as this pod or its operator counts them
}

// k8sDBReading is what one database member said about itself.
type k8sDBReading struct {
	At    time.Time         `json:"at"`
	Role  string            `json:"role"`
	Facts map[string]string `json:"facts,omitempty"`
	Err   string            `json:"err,omitempty"`
}

// k8sUsage is one object's consumption: a pod, a node, or a claim (volume only). Bytes and
// millicores; zero limits and requests mean none is set.
type k8sUsage struct {
	CPU      int64 `json:"cpu,omitempty"`
	CPUReq   int64 `json:"cpuReq,omitempty"`
	CPULimit int64 `json:"cpuLimit,omitempty"`
	Mem      int64 `json:"mem,omitempty"`
	MemReq   int64 `json:"memReq,omitempty"`
	MemLimit int64 `json:"memLimit,omitempty"`
	VolUsed  int64 `json:"volUsed,omitempty"`
	VolCap   int64 `json:"volCap,omitempty"`
	// The container nearest its own memory limit: the kernel kills by container, not by pod, and
	// a pod with one unlimited container has no limit of its own.
	Cont         string `json:"cont,omitempty"`
	ContMem      int64  `json:"contMem,omitempty"`
	ContMemLimit int64  `json:"contMemLimit,omitempty"`
	VolShared    bool   `json:"volShared,omitempty"` // the volume is a directory on the node's disk: VolCap is that disk
}

// k8sBoard is everything the page draws for one moment.
type k8sBoard struct {
	At          string               `json:"at"`
	Source      string               `json:"source"`
	Operator    string               `json:"operator,omitempty"`
	Operators   []string             `json:"operators,omitempty"` // every database operator found, Operator first
	Namespace   string               `json:"clusterNamespace,omitempty"`
	Objects     []k3dStateObj        `json:"objects"`
	Namespaces  []string             `json:"namespaces"`
	Kinds       []string             `json:"kinds"`
	Edges       []k8sEdge            `json:"edges"`
	Notes       map[string][]k8sNote `json:"notes"`
	Roles       map[string]k8sRole   `json:"roles"`
	Usage       map[string]k8sUsage  `json:"usage"`
	MetricsAt   string               `json:"metricsAt,omitempty"`
	MetricsNote string               `json:"metricsNote,omitempty"`
	Nodes       []k8sNodeColumn      `json:"nodes"`
	Risks       []k8sRisk            `json:"risks"`
	Volumes     []k8sVolumeRow       `json:"volumes"`
	Operations  []k8sOperation       `json:"operations"`
	Warnings    []string             `json:"warnings,omitempty"`
}

// k8sBuildBoard derives the whole board from a moment.
func k8sBuildBoard(m *k8sMoment) *k8sBoard {
	b := &k8sBoard{
		At: m.At.UTC().Format(time.RFC3339Nano), Source: m.Source, Operator: m.Operator, Namespace: m.Namespace,
		Objects: m.objects(), Edges: m.graph(), Notes: map[string][]k8sNote{}, MetricsNote: m.MetricsNote,
	}
	ns, kinds := map[string]bool{}, map[string]bool{}
	for _, o := range b.Objects {
		if o.Namespace != "" {
			ns[o.Namespace] = true
		}
		kinds[o.Kind] = true
	}
	b.Operators = k8sOperatorsOf(m)
	b.Namespaces, b.Kinds = sortedBoolKeys(ns), sortedBoolKeys(kinds)
	for _, f := range []func(*k8sMoment) map[string][]k8sNote{k8sBecauseNotes, k8sStuckNotes} {
		for uid, notes := range f(m) {
			b.Notes[uid] = append(b.Notes[uid], notes...)
		}
	}
	b.Roles = k8sRolesOf(m)
	b.Usage = k8sUsageOf(m)
	if m.Metrics != nil {
		b.MetricsAt = m.Metrics.At.UTC().Format(time.RFC3339)
	}
	b.Nodes = k8sNodeColumns(m)
	b.Volumes = k8sVolumeRows(m)
	b.Risks = k8sLayoutRisks(m)
	b.Operations = k8sOperationsOf(m)
	return b
}

// k8sParseEvents reads an Event list (core/v1 or events.k8s.io), or one event.
func k8sParseEvents(doc []byte) []k8sEvent {
	var list struct {
		Items []json.RawMessage `json:"items"`
	}
	if json.Unmarshal(doc, &list) != nil || list.Items == nil {
		if e, ok := k8sParseEvent(doc); ok {
			return []k8sEvent{e}
		}
		return nil
	}
	out := make([]k8sEvent, 0, len(list.Items))
	for _, raw := range list.Items {
		if e, ok := k8sParseEvent(raw); ok {
			out = append(out, e)
		}
	}
	return out
}

func k8sParseEvent(raw []byte) (k8sEvent, bool) {
	type ref struct{ UID, Kind, Name, Namespace string }
	var e struct {
		Metadata struct {
			UID, Name, Namespace, CreationTimestamp string
		}
		Type, Reason, Message, Note              string
		Count                                    int
		FirstTimestamp, LastTimestamp, EventTime string
		// events.k8s.io/v1 keeps the older fields under these names.
		DeprecatedFirstTimestamp, DeprecatedLastTimestamp string
		DeprecatedCount                                   int
		DeprecatedSource                                  struct{ Component, Host string }

		InvolvedObject, Regarding ref
		Source                    struct{ Component, Host string }
		ReportingComponent        string
		Series                    struct {
			Count            int
			LastObservedTime string
		}
	}
	if json.Unmarshal(raw, &e) != nil || (e.InvolvedObject.Kind == "" && e.Regarding.Kind == "") {
		return k8sEvent{}, false
	}
	obj := e.InvolvedObject
	if obj.Kind == "" {
		obj = e.Regarding
	}
	e.FirstTimestamp, e.LastTimestamp = orDefault(e.FirstTimestamp, e.DeprecatedFirstTimestamp), orDefault(e.LastTimestamp, e.DeprecatedLastTimestamp)
	e.Count = max(e.Count, e.DeprecatedCount)
	if e.Source.Component == "" {
		e.Source.Component, e.Source.Host = e.DeprecatedSource.Component, orDefault(e.Source.Host, e.DeprecatedSource.Host)
	}
	out := k8sEvent{UID: e.Metadata.UID, Type: e.Type, Reason: e.Reason, Message: orDefault(e.Message, e.Note),
		Count: max(1, max(e.Count, e.Series.Count)), ObjUID: obj.UID, Kind: obj.Kind, Name: obj.Name, Namespace: obj.Namespace,
		Source: orDefault(e.Source.Component, e.ReportingComponent), Host: e.Source.Host}
	for _, t := range []string{e.FirstTimestamp, e.EventTime, e.Metadata.CreationTimestamp} {
		if out.First == "" {
			out.First = t
		}
	}
	if e.Metadata.CreationTimestamp != out.First {
		out.Created = e.Metadata.CreationTimestamp
	}
	for _, t := range []string{e.Series.LastObservedTime, e.LastTimestamp, e.EventTime, out.First} {
		if out.Last == "" {
			out.Last = t
		}
	}
	if out.UID == "" {
		out.UID = "event/" + e.Metadata.Namespace + "/" + e.Metadata.Name
	}
	return out, true
}
