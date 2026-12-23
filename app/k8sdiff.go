package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"sigs.k8s.io/yaml"
)

// k8sdiff.go: one line of the journal explained: the object before and after, who wrote it, and
// what happened to the objects around it next. And the same for one object over time.

// k8sDiffLine is a line of a YAML diff. Op "fold" stands for N unchanged lines.
type k8sDiffLine struct {
	Op   string `json:"op"` // " " | "-" | "+" | "fold"
	Text string `json:"text"`
	N    int    `json:"n"`
}

const (
	k8sDiffContext = 3
	k8sDiffMax     = 4000
	k8sDiffCells   = 6 << 20 // the largest table the comparison may take
)

// k8sDiff compares two texts by line. "" on a side means there was nothing there.
func k8sDiff(before, after string) (out []k8sDiffLine, cut bool) {
	split := func(s string) []string {
		if s == "" {
			return nil
		}
		return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	}
	a, b := split(before), split(after)
	var all []k8sDiffLine
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		all = append(all, k8sDiffLine{" ", b[head], head + 1})
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	ma, mb := a[head:len(a)-tail], b[head:len(b)-tail]
	if len(ma)*len(mb) <= k8sDiffCells {
		// Longest common run of lines, the plain way: objects are a few hundred lines.
		w := len(mb) + 1
		lcs := make([]int32, (len(ma)+1)*w)
		for i := len(ma) - 1; i >= 0; i-- {
			for j := len(mb) - 1; j >= 0; j-- {
				if ma[i] == mb[j] {
					lcs[i*w+j] = lcs[(i+1)*w+j+1] + 1
				} else {
					lcs[i*w+j] = lcs[i*w+j+1]
					if d := lcs[(i+1)*w+j]; d > lcs[i*w+j] {
						lcs[i*w+j] = d
					}
				}
			}
		}
		i, j := 0, 0
		for i < len(ma) || j < len(mb) {
			switch {
			case i < len(ma) && j < len(mb) && ma[i] == mb[j]:
				all = append(all, k8sDiffLine{" ", mb[j], head + j + 1})
				i, j = i+1, j+1
			case j == len(mb) || (i < len(ma) && lcs[(i+1)*w+j] >= lcs[i*w+j+1]):
				all = append(all, k8sDiffLine{"-", ma[i], head + i + 1})
				i++
			default:
				all = append(all, k8sDiffLine{"+", mb[j], head + j + 1})
				j++
			}
		}
	} else {
		for i, l := range ma {
			all = append(all, k8sDiffLine{"-", l, head + i + 1})
		}
		for j, l := range mb {
			all = append(all, k8sDiffLine{"+", l, head + j + 1})
		}
	}
	for i := len(b) - tail; i < len(b); i++ {
		all = append(all, k8sDiffLine{" ", b[i], i + 1})
	}

	out = []k8sDiffLine{}
	for i := 0; i < len(all); {
		if all[i].Op != " " {
			out = append(out, all[i])
			i++
			continue
		}
		end := i
		for end < len(all) && all[end].Op == " " {
			end++
		}
		from, to := i+k8sDiffContext, end-k8sDiffContext
		if i == 0 {
			from = 0
		}
		if end == len(all) {
			to = end
		}
		if to-from < 2 { // one line folded is longer than the line
			from, to = end, end
		}
		out = append(out, all[i:from]...)
		if to > from {
			out = append(out, k8sDiffLine{"fold", fmt.Sprintf("%d lines the same", to-from), to - from})
		}
		out = append(out, all[to:end]...)
		i = end
	}
	if len(out) > k8sDiffMax {
		return out[:k8sDiffMax], true
	}
	return out, false
}

// k8sYAML prints an object. lean leaves out what every write changes and nobody means.
func k8sYAML(raw json.RawMessage, lean bool) string {
	if len(raw) == 0 {
		return ""
	}
	if lean {
		var d map[string]any
		if json.Unmarshal(raw, &d) != nil {
			return ""
		}
		if meta, ok := d["metadata"].(map[string]any); ok {
			delete(meta, "managedFields")
			delete(meta, "resourceVersion")
		}
		raw, _ = json.Marshal(d)
	}
	b, err := yaml.JSONToYAML(raw)
	if err != nil {
		return ""
	}
	return string(b)
}

// ---------------------------------------------------------------- who wrote it

var k8sWriterNames = map[string]string{
	"kubelet":                         "the kubelet",
	"kube-scheduler":                  "the scheduler",
	"default-scheduler":               "the scheduler",
	"kube-apiserver":                  "the API server",
	"cloud-controller-manager":        "the cloud controller",
	"k3s":                             "Kubernetes",
	"k3s-cloud-controller-manager":    "Kubernetes",
	"Helm":                            "Helm",
	"helm":                            "Helm",
	"helm-controller":                 "K3s",
	"deploy":                          "K3s",
	"k3s-supervisor":                  "K3s",
	"local-path-provisioner":          "the local path provisioner",
	"percona-xtradb-cluster-operator": "the PXC operator",
	"pxc-operator":                    "the PXC operator",
	"percona-server-mysql-operator":   "the MySQL operator",
	"ps-operator":                     "the MySQL operator",
	"percona-server-mongodb-operator": "the MongoDB operator",
	"psmdb-operator":                  "the MongoDB operator",
	"percona-postgresql-operator":     "the PostgreSQL operator",
	"perconapgcluster-controller":     "the PostgreSQL operator",
	"postgrescluster-controller":      "the PostgreSQL operator",
	"postgres-operator":               "the PostgreSQL operator",
	"pgo":                             "the PostgreSQL operator",
	"cloudnative-pg":                  "the CloudNativePG operator",
	"everest-operator":                "the Everest operator",
	"Patroni":                         "Patroni",
	"kopf":                            "an operator",
	"metallb-controller":              "MetalLB",
	"metallb-speaker":                 "MetalLB",
}

// k8sControllerNames are the parts of Kubernetes' controller manager.
var k8sControllerNames = map[string]string{
	"statefulset-controller": "the StatefulSet controller", "deployment-controller": "the Deployment controller",
	"replicaset-controller": "the ReplicaSet controller", "daemonset-controller": "the DaemonSet controller",
	"job-controller": "the Job controller", "cronjob-controller": "the CronJob controller",
	"persistentvolume-controller": "the volume controller", "attachdetach-controller": "the volume controller",
	"controllermanager": "the disruption controller", "node-controller": "the node controller",
	"taint-eviction-controller": "the node controller", "endpoint-controller": "the endpoints controller",
	"endpoint-slice-controller": "the endpoints controller", "horizontal-pod-autoscaler": "the autoscaler",
}

// k8sByText says in words who made a change. it is the object after it, or nil. K3s runs every
// part of Kubernetes in one process under one name, so there only a pod's status has a sure writer.
func k8sByText(e *k8sEntry, it *k3dRawItem) string {
	by := e.By
	if e.Op == jEvent && e.Event != nil {
		by = e.Event.Source
	}
	by, _, _ = strings.Cut(by, "@") // k3s adds the node: deploy@server-0
	status := e.Op == jMod && !e.Spec && strings.EqualFold(e.Kind, "Pod")
	if status && by == "k3s" && e.change("Unschedulable") != nil {
		return "the scheduler"
	}
	switch {
	case by == "":
		return ""
	case strings.HasPrefix(by, "kubectl"):
		return "kubectl"
	case strings.HasPrefix(strings.ToLower(by), "dbcanvas"):
		return "DBCanvas"
	case strings.HasPrefix(by, "cert-manager"):
		return "cert-manager"
	case by == "k3s" && status:
		return "the kubelet"
	case by == "kube-controller-manager":
		return k8sControllerOf(e, it)
	case by == "manager" || by == "controller":
		return k8sManagerOf(e, it)
	case strings.HasPrefix(by, "postgrescluster-"):
		return "the PostgreSQL operator"
	}
	if s := k8sWriterNames[by]; s != "" {
		return s
	}
	if s := k8sControllerNames[by]; s != "" {
		return s
	}
	if s, ok := strings.CutSuffix(by, "-operator"); ok {
		return "the " + s + " operator"
	}
	if s, ok := strings.CutSuffix(by, "-controller"); ok {
		return "the " + s + " controller"
	}
	return by
}

// k8sControllerOf is the part of the controller manager that writes this kind.
func k8sControllerOf(e *k8sEntry, it *k3dRawItem) string {
	if e.Op == jAdd && it != nil {
		for _, ref := range it.Metadata.OwnerReferences {
			switch ref.Kind {
			case "StatefulSet", "Deployment", "ReplicaSet", "DaemonSet", "Job", "CronJob":
				return "the " + ref.Kind + " controller"
			}
		}
	}
	switch e.Kind {
	case "StatefulSet", "Deployment", "ReplicaSet", "DaemonSet", "Job", "CronJob":
		return "the " + e.Kind + " controller"
	case "Node", "Pod":
		return "the node controller"
	case "PersistentVolumeClaim", "PersistentVolume":
		return "the volume controller"
	case "PodDisruptionBudget":
		return "the disruption controller"
	case "Service", "Endpoints", "EndpointSlice":
		return "the endpoints controller"
	case "HorizontalPodAutoscaler":
		return "the autoscaler"
	}
	return "Kubernetes"
}

// k8sManagerOf reads the default name operators are built with from whose object it is.
func k8sManagerOf(e *k8sEntry, it *k3dRawItem) string {
	if it == nil {
		return "an operator"
	}
	marks := []string{k8sGroupOf(it), it.Metadata.Name}
	for _, set := range []map[string]string{it.Metadata.Labels, it.Metadata.Annotations} {
		for k, v := range set {
			marks = append(marks, k, v)
		}
	}
	for _, ref := range it.Metadata.OwnerReferences {
		marks = append(marks, ref.Kind)
	}
	all := strings.Join(marks, " ")
	for _, m := range []struct{ in, name string }{
		{"cnpg.io", "the CloudNativePG operator"}, {"metallb", "MetalLB"}, {"psmdb.percona.com", "the MongoDB operator"},
		{"PerconaServerMongoDB", "the MongoDB operator"}, {"PerconaServerMySQL", "the MySQL operator"}, {"percona-server", "the MySQL operator"},
		{"ps.percona.com", "the MySQL operator"}, {"pxc.percona.com", "the PXC operator"}, {"PerconaXtraDBCluster", "the PXC operator"},
		{"pgv2.percona.com", "the PostgreSQL operator"}, {"postgres-operator.crunchydata.com", "the PostgreSQL operator"}, {"everest", "the Everest operator"},
	} {
		if strings.Contains(all, m.in) {
			return m.name
		}
	}
	if e.By == "controller" && e.Kind == "Service" {
		return "MetalLB" // the only one that writes a Service under this name in clusters DBCanvas makes
	}
	return "an operator"
}

// ---------------------------------------------------------------- an entry in words

// k8sEntryWords is what an entry says happened, without the object's name.
func k8sEntryWords(e *k8sEntry) string {
	switch e.Op {
	case jAdd:
		return "created"
	case jDel:
		return "deleted"
	case jBase:
		return "already there"
	case jGap:
		return orDefault(e.Text, "not watched")
	case jEvent:
		if e.Event == nil {
			return "event"
		}
		return strings.TrimSpace(e.Event.Reason + ": " + e.Event.Message)
	case jMod:
		// The card's own properties say it best; spec paths come after them.
		var parts []string
		for _, spec := range []bool{false, true} {
			for _, c := range e.Changes {
				if strings.HasPrefix(c.Key, "spec") != spec || (spec && len(parts) > 0) {
					continue
				}
				switch {
				case c.From == "" && c.To == "":
					parts = append(parts, c.Key)
				case c.From == "":
					parts = append(parts, c.Key+" "+c.To)
				case c.To == "":
					parts = append(parts, c.Key+" "+c.From+" removed")
				default:
					parts = append(parts, c.Key+" "+c.From+" → "+c.To)
				}
			}
		}
		if len(parts) > 4 {
			parts = append(parts[:4], fmt.Sprintf("and %d more", len(parts)-4))
		}
		return strings.Join(parts, "; ")
	}
	return e.Text
}

func k8sEntryText(e *k8sEntry) string {
	t := k8sEntryWords(e)
	if e.Name == "" {
		return t
	}
	switch e.Op {
	case jAdd, jDel, jBase:
		return e.Kind + " " + e.Name + " " + t
	}
	return e.Kind + " " + e.Name + ": " + t
}

// ---------------------------------------------------------------- what followed

// k8sFollowed is a change to something related, soon after.
type k8sFollowed struct {
	Entry    k8sEntry `json:"entry"`
	After    int64    `json:"after"` // ms
	Relation string   `json:"relation"`
	Text     string   `json:"text"`
}

const (
	k8sFollowFor = 60 * 1000 // ms
	k8sFollowMax = 200
)

// k8sEdgeWords says what the other end of a relation is to an object: from its From, from its To.
var k8sEdgeWords = map[string][2]string{
	edgeOwns:    {"owned by", "owns"},
	edgeRunsOn:  {"runs", "runs on"},
	edgeMounts:  {"mounted by", "mounts"},
	edgeUses:    {"used by", "uses"},
	edgeSelects: {"selected by", "selects"},
	edgeServes:  {"gets traffic from", "sends traffic to"},
	edgeManages: {"managed by", "manages"},
	edgeMadeBy:  {"asked for", "made for"},
}

// k8sRelated names every object within two steps of uid, across the given moments. Two objects
// are not related by sitting on one node or using one storage class.
func k8sRelated(uid string, moments ...*k8sMoment) map[string]string {
	type step struct{ to, word string }
	near := map[string][]step{}
	name, hub := map[string]string{}, map[string]bool{}
	for _, m := range moments {
		for i := range m.Items {
			it := &m.Items[i]
			id := k8sUID(it)
			name[id] = it.Kind + " " + it.Metadata.Name
			hub[id] = it.Kind == "Node" || it.Kind == "StorageClass"
		}
		for _, e := range m.graph() {
			w, ok := k8sEdgeWords[e.Type]
			if !ok {
				w = [2]string{"related to", "related to"}
			}
			near[e.From] = append(near[e.From], step{e.To, w[0]})
			near[e.To] = append(near[e.To], step{e.From, w[1]})
		}
	}
	out := map[string]string{}
	for _, s := range near[uid] {
		if _, had := out[s.to]; !had && s.to != uid {
			out[s.to] = s.word + " it"
		}
	}
	var first []string
	for id := range out {
		first = append(first, id)
	}
	sort.Slice(first, func(i, j int) bool { return name[first[i]] < name[first[j]] })
	for _, mid := range first {
		if hub[mid] {
			continue
		}
		for _, s := range near[mid] {
			if _, had := out[s.to]; !had && s.to != uid {
				out[s.to] = s.word + " " + name[mid]
			}
		}
	}
	return out
}

// k8sFollowedBy lists the changes to related objects in the minute after an entry.
func k8sFollowedBy(j *k8sJournal, e k8sEntry) (out []k8sFollowed, more int) {
	out = []k8sFollowed{}
	if e.UID == "" {
		return out, 0
	}
	t := e.moment()
	next := j.between(t, t+k8sFollowFor)
	if len(next) == 0 {
		return out, 0
	}
	// Something deleted is only in the moment before, something made since only in the one after.
	related := k8sRelated(e.UID, j.moment(t-1), j.moment(t), j.moment(t+k8sFollowFor))
	for _, n := range next {
		if n.UID == e.UID || n.Quiet || (n.T == e.T && n.Seq <= e.Seq) {
			continue
		}
		switch n.Op {
		case jAdd, jMod, jDel:
		case jEvent:
			if n.Event == nil || n.Event.Type != "Warning" {
				continue
			}
		default:
			continue
		}
		word := related[n.UID]
		if n.Kind == e.Kind && n.Name == e.Name && n.Namespace == e.Namespace && e.Name != "" {
			word = "in its place"
		}
		if word == "" && n.Op == jAdd {
			// Made and gone within the minute: no moment holds it, but it names its owner.
			if it := j.decoded(n); it != nil {
				for _, ref := range it.Metadata.OwnerReferences {
					if ref.UID == e.UID {
						word = "owned by it"
					} else if related[ref.UID] != "" {
						word = "owned by " + ref.Kind + " " + ref.Name
					}
				}
			}
			if word != "" {
				related[n.UID] = word
			}
		}
		if word == "" {
			continue
		}
		if len(out) == k8sFollowMax {
			more++
			continue
		}
		out = append(out, k8sFollowed{n, n.T - t, word, k8sEntryText(&n)})
	}
	return out, more
}

// ---------------------------------------------------------------- endpoints

// k8sTimed is the source's recording; it answers for a source that has none.
func (a *App) k8sTimed(w http.ResponseWriter, r *http.Request) (*k8sSource, *k8sJournal, bool) {
	s, ok := a.k8sSource(w, r)
	if !ok {
		return nil, nil, false
	}
	j := s.Journal()
	if j == nil {
		if s.hasTime() {
			writeErr(w, http.StatusServiceUnavailable, "the recording could not be opened")
		} else {
			writeErr(w, http.StatusConflict, "a capture is one moment: it has no journal")
		}
		return nil, nil, false
	}
	return s, j, true
}

type k8sEntryView struct {
	Entry         k8sEntry      `json:"entry"`
	Before        string        `json:"before"`
	After         string        `json:"after"`
	Diff          []k8sDiffLine `json:"diff"`
	DiffCut       bool          `json:"diffCut,omitempty"`
	By            string        `json:"by"`
	ByText        string        `json:"byText"`
	Wrote         []string      `json:"wrote"`
	ChangesBefore int           `json:"changesBefore"`
	Followed      []k8sFollowed `json:"followed"`
	FollowedCut   int           `json:"followedCut,omitempty"`
}

// k8sExplain is everything the journal knows about one of its lines.
func k8sExplain(j *k8sJournal, seq int64) (*k8sEntryView, error) {
	list := j.all()
	at := -1
	for i := range list {
		if list[i].Seq == seq {
			at = i
			break
		}
	}
	if at < 0 {
		return nil, errK8sNoEntry
	}
	e := list[at]
	v := &k8sEntryView{Entry: e, By: e.By, ByText: e.ByText, Diff: []k8sDiffLine{}, Wrote: []string{}}
	carries := e.Op == jAdd || e.Op == jMod || e.Op == jDel || e.Op == jBase
	if carries {
		now := j.decoded(e)
		var was *k3dRawItem
		for i := at - 1; i >= 0 && was == nil && e.Op != jBase; i-- {
			if p := &list[i]; p.UID == e.UID && p.Len > 0 {
				was = j.decoded(*p)
			} else if p.UID == e.UID && p.Op == jDel {
				break
			}
		}
		if v.ByText == "" {
			v.ByText = k8sByText(&e, now)
		}
		var a, b string
		if was != nil {
			v.Before, a = k8sYAML(was.Raw, false), k8sYAML(was.Raw, true)
		}
		if now != nil {
			v.After, b = k8sYAML(now.Raw, false), k8sYAML(now.Raw, true)
		}
		if e.Op != jBase {
			v.Diff, v.DiffCut = k8sDiff(a, b)
		}
		for _, c := range e.Changes {
			if c.Key == "spec" || strings.HasPrefix(c.Key, "spec.") || strings.HasPrefix(c.Key, "spec[") {
				v.Wrote = append(v.Wrote, c.Key)
			}
		}
		for i := at - 1; i >= 0 && list[i].T > e.T-2*60*1000; i-- {
			if p := &list[i]; !p.Quiet && (p.Op == jAdd || p.Op == jMod || p.Op == jDel) {
				v.ChangesBefore++
			}
		}
	} else if v.ByText == "" {
		v.ByText = k8sByText(&e, nil)
	}
	v.Followed, v.FollowedCut = k8sFollowedBy(j, e)
	return v, nil
}

func (a *App) handleK8sEntry(w http.ResponseWriter, r *http.Request) {
	_, j, ok := a.k8sTimed(w, r)
	if !ok {
		return
	}
	seq, err := strconv.ParseInt(r.URL.Query().Get("seq"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "seq is missing")
		return
	}
	v, err := k8sExplain(j, seq)
	if err != nil {
		writeErr(w, http.StatusNotFound, "that line is not in the recording any more")
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// ---------------------------------------------------------------- one object over time

type k8sHistory struct {
	UID         string          `json:"uid"`
	Kind        string          `json:"kind"`
	Namespace   string          `json:"ns"`
	Name        string          `json:"name"`
	Entries     []k8sEntry      `json:"entries"`
	Moments     []int64         `json:"moments"`
	Restarts    []k8sRestarts   `json:"restarts"`
	Generations []k8sGeneration `json:"generations"`
	First       int64           `json:"first"`
	Last        int64           `json:"last"`
	Deleted     int64           `json:"deleted,omitempty"`
	Others      []k8sLife       `json:"others"`
}
type k8sRestarts struct {
	T int64 `json:"t"`
	N int   `json:"n"`
}
type k8sGeneration struct {
	T          int64 `json:"t"`
	Generation int64 `json:"generation"`
	Observed   int64 `json:"observed"`
}
type k8sLife struct {
	UID     string `json:"uid"`
	First   int64  `json:"first"`
	Last    int64  `json:"last"`
	Deleted int64  `json:"deleted,omitempty"`
}

func k8sHistoryOf(j *k8sJournal, uid string) *k8sHistory {
	list := j.all()
	if len(list) == 0 {
		return nil
	}
	end := list[len(list)-1].T
	h := &k8sHistory{UID: uid, Entries: []k8sEntry{}, Moments: []int64{}, Restarts: []k8sRestarts{}, Generations: []k8sGeneration{}, Others: []k8sLife{}}
	found := false
	for _, e := range list {
		if e.UID != uid {
			continue
		}
		h.Entries = append(h.Entries, e)
		switch e.Op {
		case jAdd, jMod, jBase:
			if !found {
				h.Kind, h.Namespace, h.Name, h.First, found = e.Kind, e.Namespace, e.Name, e.T, true
			}
			h.Last, h.Deleted = end, 0
			h.Moments = append(h.Moments, e.T)
			it := j.decoded(e)
			if it == nil {
				continue
			}
			if e.Kind == "Pod" {
				n := k3dStateOf(*it).Restarts
				if k := len(h.Restarts); k == 0 || h.Restarts[k-1].N != n {
					h.Restarts = append(h.Restarts, k8sRestarts{e.T, n})
				}
			}
			var d struct {
				Metadata struct{ Generation int64 }
				Status   struct{ ObservedGeneration int64 }
			}
			json.Unmarshal(it.Raw, &d)
			g := k8sGeneration{e.T, d.Metadata.Generation, d.Status.ObservedGeneration}
			if k := len(h.Generations); g.Generation > 0 && (k == 0 || h.Generations[k-1].Generation != g.Generation || h.Generations[k-1].Observed != g.Observed) {
				h.Generations = append(h.Generations, g)
			}
		case jDel:
			h.Last, h.Deleted = e.T, e.T
		}
	}
	if !found {
		return nil
	}
	lives := map[string]*k8sLife{}
	var order []string
	for _, e := range list {
		if e.UID == uid || e.UID == "" || e.Kind != h.Kind || e.Name != h.Name || e.Namespace != h.Namespace {
			continue
		}
		l := lives[e.UID]
		switch e.Op {
		case jAdd, jMod, jBase:
			if l == nil {
				l = &k8sLife{UID: e.UID, First: e.T}
				lives[e.UID] = l
				order = append(order, e.UID)
			}
			l.Last, l.Deleted = end, 0
		case jDel:
			if l != nil {
				l.Last, l.Deleted = e.T, e.T
			}
		}
	}
	for _, id := range order {
		h.Others = append(h.Others, *lives[id])
	}
	return h
}

func (a *App) handleK8sHistory(w http.ResponseWriter, r *http.Request) {
	_, j, ok := a.k8sTimed(w, r)
	if !ok {
		return
	}
	h := k8sHistoryOf(j, r.URL.Query().Get("uid"))
	if h == nil {
		writeErr(w, http.StatusNotFound, "the recording never held that object")
		return
	}
	writeJSON(w, http.StatusOK, h)
}

// ---------------------------------------------------------------- bookmarks and notes

const (
	k8sBookmarkMax = 200
	k8sMarkMax     = 2000
)

func (a *App) handleK8sBookmark(w http.ResponseWriter, r *http.Request) {
	a.k8sWriteMark(w, r, jBookmark)
}
func (a *App) handleK8sNote(w http.ResponseWriter, r *http.Request) { a.k8sWriteMark(w, r, jNote) }

func (a *App) k8sWriteMark(w http.ResponseWriter, r *http.Request, op string) {
	s, j, ok := a.k8sTimed(w, r)
	if !ok {
		return
	}
	var req struct {
		At   int64  `json:"at"`
		UID  string `json:"uid"`
		Text string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad body: "+err.Error())
		return
	}
	limit := k8sMarkMax
	if op == jBookmark {
		limit = k8sBookmarkMax
		req.UID = ""
	}
	req.Text = strings.TrimSpace(req.Text)
	switch n := len([]rune(req.Text)); {
	case n == 0:
		writeErr(w, http.StatusBadRequest, "write something first")
		return
	case n > limit:
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("that is longer than %d characters", limit))
		return
	}
	from, to := j.span()
	if req.At != 0 && req.At < from {
		writeErr(w, http.StatusConflict, "that moment is no longer in the recording")
		return
	}
	u, _ := a.currentUser(r)
	e := k8sEntry{T: req.At, Op: op, Text: req.Text, By: u.Username, ByText: u.Username}
	if req.UID != "" {
		// Who it is about, as it was named at that moment, or last.
		h := k8sHistoryOf(j, req.UID)
		if h == nil {
			writeErr(w, http.StatusNotFound, "the recording never held that object")
			return
		}
		e.UID, e.Kind, e.Namespace, e.Name = h.UID, h.Kind, h.Namespace, h.Name
	}
	if wt := s.Watcher(); wt != nil {
		if now := time.Now().UnixMilli(); e.T > now {
			e.T = now
		}
		writeJSON(w, http.StatusCreated, wt.mark(e))
		return
	}
	if e.T == 0 {
		e.T = to
	}
	out, err := j.insert(e)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "the recording could not be written: "+err.Error())
		return
	}
	a.k8sKeptTouched(s, j)
	writeJSON(w, http.StatusCreated, out)
}

func (a *App) handleK8sEntryDelete(w http.ResponseWriter, r *http.Request) {
	s, j, ok := a.k8sTimed(w, r)
	if !ok {
		return
	}
	seq, err := strconv.ParseInt(r.URL.Query().Get("seq"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "seq is missing")
		return
	}
	if wt := s.Watcher(); wt != nil {
		err = wt.unmark(seq)
	} else if err = j.remove(seq); err == nil {
		a.k8sKeptTouched(s, j)
	}
	switch {
	case errors.Is(err, errK8sNoEntry):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, errK8sNotAWrite):
		writeErr(w, http.StatusConflict, err.Error())
	case err != nil:
		writeErr(w, http.StatusInternalServerError, err.Error())
	default:
		writeJSON(w, http.StatusOK, map[string]any{"deleted": seq})
	}
}
