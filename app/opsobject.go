package main

import (
	"bytes"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// opsobject.go: the Objects and Files tabs, and the drawer: every object of a capture as a row, one
// object with all that is known of it, a file by a window of its lines, and the archive's tree.
//
// Line numbers are the archive's own everywhere. A file is masked on its way out and never cut
// without saying so.

func init() {
	opsRoutes = append(opsRoutes,
		apiRoute{Method: "GET", Path: "/api/opsummary/objects", Group: gOpSum, Handler: m((*App).handleOpsObjects),
			Summary: "Every object of a capture as a row: state, node, creation, problem, and whether it is folded as healthy; and the images with the pods that run them. ?src=, ?cluster=."},
		apiRoute{Method: "GET", Path: "/api/opsummary/object", Group: gOpSum, Handler: m((*App).handleOpsObject),
			Summary: "One object of a capture: where it is written, its events, owners, what it uses, its logs with their last error, its problems and findings. ?src=, ?kind=, ?ns=, ?name=."},
		apiRoute{Method: "GET", Path: "/api/opsummary/file", Group: gOpSum, Handler: m((*App).handleOpsFile),
			Summary: "A window of a file of a capture, masked, with its own line numbers: ?src=, ?path=, ?from=, ?n=. ?q= gives the lines that hold a text; ?whole=1 does not shorten long lines."},
		apiRoute{Method: "GET", Path: "/api/opsummary/files", Group: gOpSum, Handler: m((*App).handleOpsFiles),
			Summary: "The files of a capture with their sizes, what each holds, what read it, and why a file was not read. ?src=."},
	)
}

// opsToneOf turns a card's tone (Kubernetes States) into this page's.
func opsToneOf(t string) string {
	switch t {
	case toneOK:
		return "good"
	case toneWarn:
		return "warn"
	case toneBad:
		return "bad"
	case toneDone:
		return "done"
	}
	return "none"
}

// opsStand is how an object stands: the card of Kubernetes States, and why.
type opsStand struct {
	state, tone string
	why, more   string // why it is not healthy; "" for one with nothing to explain
	note        string // its restarts
}

func (c *opsCase) opsStandOf(o *opsObj) opsStand {
	return opsMemo(c, "stands", func() map[string]opsStand {
		w, out := newK8sWhyer(c.Moment), map[string]opsStand{}
		for _, o := range c.Objs {
			uid := k8sUID(o.k3dRawItem)
			st := opsStand{tone: "none"}
			y := w.why(uid)
			if y != nil && !y.Healthy {
				st.why, st.more = k8sMaskText(y.Lead), k8sMaskText(y.Body)
			}
			s := c.Moment.object(uid)
			if s == nil {
				out[uid] = st
				continue
			}
			st.state, st.tone = s.Summary, opsToneOf(s.Tone)
			// A custom resource that is ready can carry conditions that are False for good, such as a feature
			// that is off. Its own word and its reading decide.
			if len(k8sManagedGroups[k8sGroupOf(o.k3dRawItem)]) > 0 && y != nil {
				if strings.HasSuffix(st.state, " fields") {
					st.state = map[bool]string{true: "ready", false: "not ready"}[y.Healthy]
				}
				if y.Healthy && (st.tone == "warn" || st.tone == "none") && k3dWordTone(st.state) == toneOK && !k3dRunsOnce(o.Kind) {
					st.tone = "good"
				}
			}
			// What has no status has no health either.
			if strings.HasSuffix(st.state, " fields") {
				st.state, st.tone = "", "none"
			}
			if st.tone == "good" && (k3dStatelessKinds[strings.ToLower(o.Kind)] || o.Kind == "CustomResourceDefinition") {
				st.tone = "none"
			}
			// A Service has an address and leads nowhere: its card is green, and it is not well.
			if st.why != "" && st.tone == "good" {
				st.tone = "warn"
			}
			if o.Kind == "Job" && o.Str("status.conditions[type=Complete].status") == "True" {
				st.state, st.tone, st.why, st.more = "Complete", "done", "", ""
				if n, _ := o.Num("status.failed"); n > 0 {
					st.note = fmt.Sprintf("after %d failed %s", int(n), plural(int(n), "try", "tries"))
				}
			}
			// CloudNativePG guards its primary with a budget of its own, and moves the primary before a drain.
			if o.Kind == "PodDisruptionBudget" && strings.HasSuffix(o.Metadata.Name, "-primary") && st.tone == "warn" {
				for _, cl := range c.From(o, edgeOwns) {
					n, _ := cl.Num("status.readyInstances")
					if want, _ := cl.Num("spec.instances"); k8sGroupOf(cl.k3dRawItem) == "postgresql.cnpg.io" && n > 1 && n >= want {
						st.tone, st.why, st.more, st.note = "good", "", "", "made so by CloudNativePG, which moves the primary before a drain"
					}
				}
			}
			// Scaled to 0 is a wish for any other workload. An operator that is away looks after nothing.
			if n, ok := o.Num("spec.replicas"); ok && n == 0 && o.Kind == "Deployment" && opsIsOperator(o) {
				if of := c.To(o, edgeManages); len(of) > 0 && st.why == "" {
					st.tone = "warn"
					st.why = fmt.Sprintf("The operator is scaled to 0, so nothing looks after %s %s%s.", of[0].Kind, of[0].Metadata.Name, map[bool]string{true: " and what else it manages"}[len(of) > 1])
				}
			}
			if s.Restarts > 0 {
				st.note = fmt.Sprintf("%d %s", s.Restarts, plural(s.Restarts, "restart", "restarts"))
				if last := opsLastEnd(o); last > 0 {
					ago := c.At.Sub(time.UnixMilli(last))
					if ago > 0 {
						st.note += ", the last " + whyDur(ago) + " before the capture"
					}
					// A pod that has run well for a while since is not in trouble: the note says that it was.
					// Neither is one that restarted while it was first coming up.
					first := s.Restarts <= 2 && o.Created() > 0 && time.Duration(last-o.Created())*time.Millisecond < opCreationWindow
					if st.tone == "warn" && st.why == "" && k8sPodReady(o.k3dRawItem) && (ago > opsCalmAfter || first || opsIsSystem(o)) {
						st.tone = "good"
					}
				}
			}
			out[uid] = st
		}
		return out
	})[k8sUID(o.k3dRawItem)]
}

// opsSupplement is what DBCanvas wrote beside the collector's files, nil when it wrote nothing.
func (c *opsCase) opsSupplement() *opsExtra {
	return opsMemo(c, "extra", func() *opsExtra { return opsExtraOf(c.Files) })
}

// opsBorn is when an object was made. The newer collector takes creation times out; the first thing recorded
// of an object then says how old it is at least.
func (c *opsCase) opsBorn(o *opsObj) (ms int64, least bool) {
	if t := o.Created(); t > 0 {
		return t, false
	}
	if x := c.opsSupplement().Obj(o.Kind, o.Metadata.Namespace, o.Metadata.Name); x != nil && opsMS(x.Created) > 0 {
		return opsMS(x.Created), false
	}
	if t := opsMS(o.Str("status.startTime")); t > 0 && (o.Kind == "Pod" || o.Kind == "Job") {
		return t, false
	}
	first := func(t int64) {
		if t > 0 && (ms == 0 || t < ms) {
			ms = t
		}
	}
	for _, cd := range opsList(o.Get("status.conditions")) {
		first(opsMS(opsText1(cd["lastTransitionTime"])))
	}
	for _, e := range c.Events(o) {
		first(opsMS(e.First))
	}
	if o.Kind == "StatefulSet" || o.Kind == "ReplicaSet" {
		for _, p := range c.To(o, edgeOwns) {
			first(opsMS(p.Str("status.startTime")))
		}
	}
	return ms, ms > 0
}

// opsCalmAfter is how long a pod must have run since its last restart to be folded with the healthy.
const opsCalmAfter = 5 * time.Minute

// opsLastEnd is when a container of the pod last ended, ms.
func opsLastEnd(o *opsObj) (last int64) {
	for _, s := range opsList(o.Get("status.containerStatuses")) {
		if t := opsMS(opsText1(opsAt(s, "lastState.terminated.finishedAt"))); t > last {
			last = t
		}
	}
	return last
}

// ---------------------------------------------------------------- the table

type opsObjRow struct {
	Obj      opsRef   `json:"obj"`
	State    string   `json:"state"`
	Tone     string   `json:"tone"` // good | warn | bad | done | none (nothing to judge)
	Node     string   `json:"node,omitempty"`
	Created  int64    `json:"created,omitempty"` // ms; the age is counted to the capture
	Least    bool     `json:"least,omitempty"`   // it is at least that old: its creation was not kept
	Note     string   `json:"note,omitempty"`    // what matters for its kind: size and class of a claim, revisions of a workload
	Problem  string   `json:"problem,omitempty"` // in words
	Prob     string   `json:"problemId,omitempty"`
	Severity string   `json:"severity,omitempty"`
	Aside    bool     `json:"aside,omitempty"` // its problem was marked as expected
	Cluster  string   `json:"cluster,omitempty"`
	File     string   `json:"file,omitempty"`
	Line     int      `json:"line,omitempty"`
	Fold     bool     `json:"fold,omitempty"`   // nothing wrong: folded until asked for
	System   bool     `json:"system,omitempty"` // Kubernetes' own
	Images   []string `json:"images,omitempty"`
}

// opsImageRow is one image and the containers that run it.
type opsImageRow struct {
	Image string          `json:"image"`
	Repo  string          `json:"repo"`
	Tag   string          `json:"tag"`
	Tone  string          `json:"tone"`
	Note  string          `json:"note,omitempty"`
	Pods  []opsRef        `json:"pods"` // with the container
	By    map[string]bool `json:"-"`
}

type opsObjects struct {
	At      int64         `json:"at"`
	Rows    []opsObjRow   `json:"rows"`
	Images  []opsImageRow `json:"images"`
	Healthy int           `json:"healthy"` // rows folded
}

// opsBaseRows are the rows without the problems, which can be marked at any time.
func (c *opsCase) opsBaseRows() []opsObjRow {
	return opsMemo(c, "objectrows", func() []opsObjRow {
		rows := make([]opsObjRow, 0, len(c.Objs))
		for _, o := range c.Objs {
			uid := k8sUID(o.k3dRawItem)
			r := opsObjRow{Obj: *o.Ref(), Cluster: c.pickOf[uid], File: o.File, Line: o.Line,
				System: opsIsSystem(o), Node: c.opsNodeOf(o)}
			r.Created, r.Least = c.opsBorn(o)
			st := c.opsStandOf(o)
			r.State, r.Tone, r.Problem, r.Note = st.state, st.tone, st.why, opsJoinWords(st.note, c.opsNoteOf(o))
			if strings.EqualFold(o.Kind, "Pod") {
				for _, ct := range opsContainers(o) {
					if img := opsText1(ct["image"]); img != "" && !slices.Contains(r.Images, img) {
						r.Images = append(r.Images, img)
					}
				}
			}
			rows = append(rows, r)
		}
		sort.SliceStable(rows, func(i, j int) bool { return opsRowLess(rows[i], rows[j]) })
		return rows
	})
}

var opsRowToneRank = map[string]int{"bad": 0, "warn": 1, "good": 2, "done": 3, "none": 4}

// opsKindRank is the order of the table: what a database cluster is made of first.
func opsKindRank(kind string) int {
	switch strings.ToLower(kind) {
	case "statefulset", "deployment", "daemonset":
		return 1
	case "pod":
		return 2
	case "persistentvolumeclaim":
		return 3
	case "job", "cronjob":
		return 4
	case "poddisruptionbudget":
		return 5
	case "node":
		return 6
	case "persistentvolume", "storageclass", "replicaset", "configmap", "secret", "service":
		return 7
	case "clusterrole", "clusterrolebinding", "role", "rolebinding":
		return 9
	}
	if k8sIsDatabaseKind(kind) {
		return 0
	}
	return 8
}

func opsRowLess(a, b opsObjRow) bool {
	if a.System != b.System {
		return b.System
	}
	if x, y := opsKindRank(a.Obj.Kind), opsKindRank(b.Obj.Kind); x != y {
		return x < y
	}
	if a.Obj.Kind != b.Obj.Kind {
		return a.Obj.Kind < b.Obj.Kind
	}
	if a.Obj.NS != b.Obj.NS {
		return a.Obj.NS < b.Obj.NS
	}
	return whyNameLess(a.Obj.Name, b.Obj.Name)
}

func opsIsSystem(o *opsObj) bool {
	if ns := o.Metadata.Namespace; ns != "" {
		return isSystemNamespace(ns)
	}
	n := o.Metadata.Name
	switch o.Kind {
	case "ClusterRole", "ClusterRoleBinding":
		return !strings.Contains(n, "percona") && !strings.Contains(n, "operator") && !strings.Contains(n, "everest") && !strings.Contains(n, "cnpg") && !strings.Contains(n, "pgo")
	case "Namespace":
		return isSystemNamespace(n)
	}
	return false
}

func opsContainers(o *opsObj) []map[string]any {
	return append(opsList(o.Get("spec.initContainers")), opsList(o.Get("spec.containers"))...)
}

func opsJoinWords(l ...string) string {
	return strings.Join(slices.DeleteFunc(l, func(s string) bool { return s == "" }), " · ")
}

// opsNodeOf is where a pod runs, and where a claim's or a volume's data is when it is tied to a node.
func (c *opsCase) opsNodeOf(o *opsObj) string {
	switch strings.ToLower(o.Kind) {
	case "pod":
		return o.Str("spec.nodeName")
	case "persistentvolumeclaim":
		for _, v := range c.To(o, edgeMounts) {
			return c.opsNodeOf(v)
		}
	case "persistentvolume":
		if n := k8sVolumeNodes(o.k3dRawItem); len(n) == 1 {
			return n[0]
		}
	}
	return ""
}

// opsNoteOf is what the old cards said of each kind beside its state.
func (c *opsCase) opsNoteOf(o *opsObj) string {
	switch strings.ToLower(o.Kind) {
	case "pod":
		if r, ok := opsMemo(c, "podroles", func() map[string]k8sRole { return k8sRolesOf(c.Moment) })[k8sUID(o.k3dRawItem)]; ok {
			return r.Role
		}
	case "persistentvolumeclaim":
		size := firstNonEmpty(o.Str("status.capacity.storage"), o.Str("spec.resources.requests.storage"))
		return opsJoinWords(size, o.Str("spec.storageClassName"))
	case "persistentvolume":
		claim := strings.Trim(o.Str("spec.claimRef.namespace")+"/"+o.Str("spec.claimRef.name"), "/")
		if claim != "" {
			claim = "for " + claim
		}
		return opsJoinWords(o.Str("spec.capacity.storage"), o.Str("spec.storageClassName"), claim)
	case "storageclass":
		return opsJoinWords(o.Str("provisioner"), map[bool]string{true: "can grow", false: "cannot grow"}[o.Str("allowVolumeExpansion") == "true"])
	case "deployment", "statefulset":
		return c.opsRollout(o)
	case "poddisruptionbudget":
		s := ""
		if v := o.Str("spec.minAvailable"); v != "" {
			s = "at least " + v + " must stay"
		} else if v := o.Str("spec.maxUnavailable"); v != "" {
			s = "at most " + v + " may be away"
		}
		if n, ok := o.Num("status.disruptionsAllowed"); ok {
			s = opsJoinWords(s, fmt.Sprintf("%d may go now", int(n)))
		}
		return s
	case "cronjob":
		last := ""
		if t := opsMS(o.Str("status.lastScheduleTime")); t > 0 {
			last = "last run " + whyDur(c.At.Sub(time.UnixMilli(t))) + " before the capture"
		}
		return opsJoinWords(o.Str("spec.schedule"), last)
	case "node":
		return opsJoinWords(o.Str("status.nodeInfo.kubeletVersion"), o.Str("status.nodeInfo.osImage"))
	}
	if k8sIsDatabaseKind(o.Kind) {
		return o.Str("spec.crVersion")
	}
	return ""
}

// opsRollout says how far a workload's newest revision is out.
func (c *opsCase) opsRollout(o *opsObj) string {
	if o.Kind == "StatefulSet" {
		now, next := o.Str("status.currentRevision"), o.Str("status.updateRevision")
		if next == "" || now == next {
			return ""
		}
		old := 0
		pods := c.To(o, edgeOwns)
		for _, p := range pods {
			if r := p.Metadata.Labels["controller-revision-hash"]; p.Kind == "Pod" && r != "" && r != next {
				old++
			}
		}
		if old == 0 {
			return ""
		}
		return fmt.Sprintf("%d %s still on the old revision", old, plural(old, "pod", "pods"))
	}
	sets, old := 0, 0
	newest := o.Metadata.Annotations["deployment.kubernetes.io/revision"]
	for _, rs := range c.To(o, edgeOwns) {
		if rs.Kind != "ReplicaSet" {
			continue
		}
		sets++
		if n, _ := rs.Num("status.replicas"); n > 0 && newest != "" && rs.Metadata.Annotations["deployment.kubernetes.io/revision"] != newest {
			old += int(n)
		}
	}
	s := ""
	if sets > 1 {
		s = fmt.Sprintf("%d revisions", sets)
	}
	if old > 0 {
		s = opsJoinWords(s, fmt.Sprintf("%d %s still on an old revision", old, plural(old, "pod", "pods")))
	}
	return s
}

// opsTouches says whether a problem is about an object, or touches it. 2: it is what it is about.
func opsTouches(p *opsProblem, r *opsRef) int {
	same := func(x *opsRef) bool {
		if x == nil {
			return false
		}
		if x.UID != "" && r.UID != "" {
			return x.UID == r.UID
		}
		return strings.EqualFold(x.Kind, r.Kind) && x.NS == r.NS && x.Name == r.Name
	}
	if same(p.Obj) {
		return 2
	}
	for i := range p.Objs {
		if same(&p.Objs[i]) {
			return 1
		}
	}
	for i := range p.Steps {
		if same(p.Steps[i].Obj) {
			return 1
		}
	}
	return 0
}

func opsRefKeys(r *opsRef) []string {
	if r == nil {
		return nil
	}
	k := []string{k8sRefKey(r.Kind, r.NS, r.Name)}
	if r.UID != "" {
		k = append(k, r.UID)
	}
	return k
}

func (a *App) opsObjects(c *opsCase, pick string) *opsObjects {
	type mark struct {
		text, id, sev string
		aside         bool
		rank          int
	}
	on := map[string]mark{}
	put := func(r *opsRef, m mark) {
		for _, k := range opsRefKeys(r) {
			if was, ok := on[k]; !ok || m.rank < was.rank {
				on[k] = m
			}
		}
	}
	for _, p := range a.opsProblemsFor(c, pick) {
		add := 0
		if p.Aside != nil {
			add = 4
		}
		m := mark{p.Title, p.ID, p.Severity, p.Aside != nil, add}
		put(p.Obj, m)
		m.rank++
		for i := range p.Objs {
			put(&p.Objs[i], m)
		}
		for i := range p.Steps {
			put(p.Steps[i].Obj, m)
		}
	}
	for _, f := range c.Findings() {
		put(f.Obj, mark{f.Title, "", f.Severity, false, 3})
	}
	out := &opsObjects{At: c.At.UnixMilli(), Rows: []opsObjRow{}}
	for _, r := range c.opsBaseRows() {
		if !opsIn(r.Cluster, pick) {
			continue
		}
		for _, k := range opsRefKeys(&r.Obj) {
			if m, ok := on[k]; ok {
				r.Problem, r.Prob, r.Severity, r.Aside = m.text, m.id, m.sev, m.aside
				break
			}
		}
		calm := r.Tone != "bad" && r.Tone != "warn"
		r.Fold = r.Aside || calm && r.Problem == ""
		if r.Fold {
			out.Healthy++
		}
		out.Rows = append(out.Rows, r)
	}
	out.Images = c.opsImages(pick)
	return out
}

// opsImages groups the containers by the image they run. Two tags of one repository inside one cluster
// are a half-finished upgrade more often than a wish, and are said.
func (c *opsCase) opsImages(pick string) []opsImageRow {
	by := map[string]*opsImageRow{}
	tags := map[string]map[string]bool{} // cluster + repository → tags
	for _, p := range c.Kind("Pod") {
		cl := c.pickOf[k8sUID(p.k3dRawItem)]
		if !opsIn(cl, pick) || opsIsSystem(p) {
			continue
		}
		for _, ct := range opsContainers(p) {
			img := opsText1(ct["image"])
			if img == "" {
				continue
			}
			r := by[img]
			if r == nil {
				r = &opsImageRow{Image: img, Tone: "good", By: map[string]bool{}}
				r.Repo, r.Tag = splitImage(img)
				by[img] = r
			}
			ref := *p.Ref()
			ref.Container = opsText1(ct["name"])
			r.Pods = append(r.Pods, ref)
			if cl != "" {
				r.By[cl] = true
				key := cl + "\n" + r.Repo
				if tags[key] == nil {
					tags[key] = map[string]bool{}
				}
				tags[key][r.Tag] = true
			}
			for _, st := range opsStatuses(p) {
				if st.Name == ref.Container && st.State.Waiting != nil && strings.Contains(st.State.Waiting.Reason, "Image") {
					r.Tone, r.Note = "bad", "cannot be pulled: "+st.State.Waiting.Reason
				}
			}
		}
	}
	out := []opsImageRow{}
	for _, r := range by {
		for cl := range r.By {
			if l := sortedBoolKeys(tags[cl+"\n"+r.Repo]); len(l) > 1 && r.Tone == "good" {
				r.Tone, r.Note = "warn", "this cluster runs "+strings.Join(l, " and ")+" of it"
			}
		}
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Tone != out[j].Tone {
			return opsRowToneRank[out[i].Tone] < opsRowToneRank[out[j].Tone]
		}
		return out[i].Image < out[j].Image
	})
	return out
}

func opsStatuses(o *opsObj) []k3dContainerStatus {
	st := k8sPodStatusOf(o.k3dRawItem)
	return append(st.InitContainerSt[:len(st.InitContainerSt):len(st.InitContainerSt)], st.ContainerStatuses...)
}

func (a *App) handleOpsObjects(w http.ResponseWriter, r *http.Request) {
	if c, ok := a.opsFor(w, r); ok {
		writeJSON(w, http.StatusOK, a.opsObjects(c, c.opsPick(r)))
	}
}

// ---------------------------------------------------------------- one object

// opsRel is another object and how this one relates to it.
type opsRel struct {
	Obj    opsRef `json:"obj"`
	How    string `json:"how"` // "owns", "runs on", "uses" …
	State  string `json:"state,omitempty"`
	Tone   string `json:"tone"`
	Absent bool   `json:"absent,omitempty"` // named, and not among the objects of the capture
	Note   string `json:"note,omitempty"`   // what its absence means
}

type opsObjEvent struct {
	Type    string `json:"type"` // Normal | Warning
	Reason  string `json:"reason"`
	Message string `json:"message"`
	Count   int    `json:"count"`
	First   int64  `json:"first,omitempty"`
	Last    int64  `json:"last,omitempty"`
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
}

// opsObjLog is a log of a pod: a container's, or a file the collector copied from its disk.
type opsObjLog struct {
	Container string `json:"container,omitempty"`
	Label     string `json:"label"`
	Init      bool   `json:"init,omitempty"`
	Previous  bool   `json:"previous,omitempty"` // of the run before
	State     string `json:"state,omitempty"`
	Tone      string `json:"tone"`
	Restarts  int    `json:"restarts,omitempty"`
	File      string `json:"file,omitempty"` // "": the capture has none
	Bytes     int    `json:"bytes,omitempty"`
	Lines     int    `json:"lines,omitempty"`
	Error     int    `json:"error,omitempty"`   // the line of the last error; 0: none
	Said      string `json:"said,omitempty"`    // that line
	Meaning   string `json:"meaning,omitempty"` // Log Summary's word for it
	Missing   string `json:"missing,omitempty"` // why there is none, and
	Cmd       string `json:"cmd,omitempty"`     // how to get it
}

type opsObjProblem struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Severity string `json:"severity"`
	Main     bool   `json:"main,omitempty"` // it is about this object, not only touching it
	Aside    bool   `json:"aside,omitempty"`
}

type opsObjectView struct {
	Obj      opsRef            `json:"obj"`
	Absent   string            `json:"absent,omitempty"` // it is named and not in the capture: a sentence
	State    string            `json:"state,omitempty"`
	Tone     string            `json:"tone"`
	Created  int64             `json:"created,omitempty"`
	Least    bool              `json:"least,omitempty"`
	At       int64             `json:"at"`
	Node     string            `json:"node,omitempty"`
	Note     string            `json:"note,omitempty"`
	Cluster  string            `json:"cluster,omitempty"`
	File     string            `json:"file,omitempty"`
	Line     int               `json:"line,omitempty"`
	End      int               `json:"end,omitempty"`
	Why      string            `json:"why,omitempty"` // why it is not healthy, as Kubernetes States reads it
	WhyMore  string            `json:"whyMore,omitempty"`
	Facts    []opsFact         `json:"facts"`
	Chain    []opsRel          `json:"chain"` // from the top down to this object
	Below    []opsRel          `json:"below"` // what it owns
	Uses     []opsRel          `json:"uses"`
	UsedBy   []opsRel          `json:"usedBy"`
	Events   []opsObjEvent     `json:"events"` // oldest first
	Logs     []opsObjLog       `json:"logs"`
	Log      int               `json:"log"`   // the one to open on
	Files    []opsFileRow      `json:"files"` // everything else kept of a pod
	Problems []opsObjProblem   `json:"problems"`
	Findings []*opsFinding     `json:"findings"`
	Writers  []opsExtraManager `json:"writers"` // who wrote which fields, where DBCanvas could read it
	Said     []opsMsgGroup     `json:"said"`    // what the operator logged about it
}

const opsRelMax = 300

func (a *App) opsObjectOf(c *opsCase, ref opsRef) *opsObjectView {
	v := &opsObjectView{Obj: ref, Tone: "none", At: c.At.UnixMilli(), Facts: []opsFact{}, Chain: []opsRel{}, Below: []opsRel{}, Uses: []opsRel{}, UsedBy: []opsRel{},
		Events: []opsObjEvent{}, Logs: []opsObjLog{}, Files: []opsFileRow{}, Problems: []opsObjProblem{}, Findings: []*opsFinding{}, Said: []opsMsgGroup{}, Writers: []opsExtraManager{}}
	if x := c.opsSupplement().Obj(ref.Kind, ref.NS, ref.Name); x != nil {
		v.Writers = append(v.Writers, x.Managers...)
	}
	o := c.ByRef(&ref)
	if o == nil {
		return c.opsAbsent(v)
	}
	uid := k8sUID(o.k3dRawItem)
	v.Obj = *o.Ref()
	v.Obj.Container = ref.Container
	v.Created, v.Least = c.opsBorn(o)
	v.Node, v.Cluster, v.File, v.Line, v.End = c.opsNodeOf(o), c.pickOf[uid], o.File, o.Line, o.End
	st := c.opsStandOf(o)
	v.State, v.Tone, v.Why, v.WhyMore, v.Note = st.state, st.tone, st.why, st.more, opsJoinWords(st.note, c.opsNoteOf(o))
	if s := c.Moment.object(uid); s != nil {
		for _, p := range s.Props {
			v.Facts = append(v.Facts, opsFact{Label: p.Key, Value: k8sMaskText(p.Value), Tone: opsToneOf(p.Tone)})
		}
	}
	v.Chain = c.opsChain(o)
	for _, x := range c.To(o, edgeOwns) {
		v.Below = append(v.Below, c.opsRelOf(x, edgeOwns))
	}
	serves := map[*opsObj]bool{} // a Service that sends traffic to a pod selects it too: said once
	for _, typ := range []string{edgeRunsOn, edgeMounts, edgeUses, edgeManages, edgeMadeBy, edgeActsOn, edgeServes, edgeSelects} {
		for _, x := range c.To(o, typ) {
			v.Uses = append(v.Uses, c.opsRelOf(x, typ))
		}
		for _, x := range c.From(o, typ) {
			if typ == edgeServes {
				serves[x] = true
			} else if typ == edgeSelects && serves[x] {
				continue
			}
			v.UsedBy = append(v.UsedBy, c.opsRelOf(x, typ))
		}
	}
	for _, n := range c.opsNames(o) {
		if c.ByRef(&n.ref) == nil {
			v.Uses = append(v.Uses, opsRel{Obj: n.ref, How: "uses", Tone: n.tone, Absent: !n.there, Note: n.note})
		}
	}
	for _, l := range []*[]opsRel{&v.Below, &v.Uses, &v.UsedBy} {
		if len(*l) > opsRelMax {
			*l = (*l)[:opsRelMax]
		}
	}
	evs := c.Events(o)
	slices.Reverse(evs)
	for _, e := range evs {
		ct := c.CiteEvent(e, "")
		v.Events = append(v.Events, opsObjEvent{Type: e.Type, Reason: e.Reason, Message: k8sMaskText(e.Message), Count: max(1, e.Count), First: opsMS(e.First), Last: opsMS(e.Last), File: ct.File, Line: ct.Line})
	}
	if o.Kind == "Pod" {
		v.Logs, v.Files = c.opsPodLogs(o)
		v.Log = opsLogToOpen(v.Logs, ref.Container, o.Metadata.Name)
	}
	a.opsJudged(c, v)
	return v
}

// opsJudged adds what the other parts say of the object.
func (a *App) opsJudged(c *opsCase, v *opsObjectView) {
	for _, p := range a.opsProblemsFor(c, "all") {
		if n := opsTouches(p, &v.Obj); n > 0 {
			v.Problems = append(v.Problems, opsObjProblem{p.ID, p.Title, p.Severity, n == 2, p.Aside != nil})
		}
	}
	key := k8sRefKey(v.Obj.Kind, v.Obj.NS, v.Obj.Name)
	for _, f := range c.Findings() {
		if f.Obj != nil && k8sRefKey(f.Obj.Kind, f.Obj.NS, f.Obj.Name) == key {
			v.Findings = append(v.Findings, f)
		}
	}
	for _, op := range c.OperatorView().Operators {
		for _, g := range op.Groups {
			if g.Obj != nil && k8sRefKey(g.Obj.Kind, g.Obj.NS, g.Obj.Name) == key && len(v.Said) < 12 {
				v.Said = append(v.Said, g)
			}
		}
	}
}

func (c *opsCase) opsRelOf(x *opsObj, how string) opsRel {
	st := c.opsStandOf(x)
	return opsRel{Obj: *x.Ref(), How: how, State: st.state, Tone: st.tone}
}

// opsChain is who owns the object, top first and the object last. What asked for a backup job stands
// above it, as an owner does.
func (c *opsCase) opsChain(o *opsObj) []opsRel {
	out := []opsRel{c.opsRelOf(o, "")}
	seen := map[*opsObj]bool{o: true}
	for x := o; ; {
		var up *opsObj
		how := edgeOwns
		if l := c.From(x, edgeOwns); len(l) > 0 {
			up = l[0]
			for _, ref := range x.Metadata.OwnerReferences {
				for _, p := range l {
					if ref.Controller && ref.UID != "" && ref.UID == p.Metadata.UID {
						up = p
					}
				}
			}
		} else if l := c.To(x, edgeMadeBy); len(l) > 0 {
			up, how = l[0], "asked for"
		} else if refs := x.Metadata.OwnerReferences; len(refs) > 0 {
			// Named, and not in the capture.
			r := opsRef{Kind: refs[0].Kind, NS: x.Metadata.Namespace, Name: refs[0].Name}
			if k8sClusterScoped[r.Kind] {
				r.NS = ""
			}
			return append([]opsRel{{Obj: r, How: edgeOwns, Tone: "none", Absent: true, Note: "It is named as the owner and is not in the capture."}}, out...)
		}
		if up == nil || seen[up] {
			return out
		}
		seen[up] = true
		out = append([]opsRel{c.opsRelOf(up, how)}, out...)
		x = up
	}
}

type opsNamed struct {
	ref        opsRef
	tone, note string
	there      bool // it exists, and only its name and keys are known
}

// opsHasKind says whether the capture lists a kind of a namespace at all: only then is an absent
// object known to be absent.
func (c *opsCase) opsHasKind(kind, ns string) bool {
	return opsMemo(c, "listed", func() map[string]bool {
		out := map[string]bool{}
		for f := range c.Files {
			if strings.HasSuffix(f, ".yaml") {
				out[k3dResourceKind(f)+"/"+path.Dir(f)] = true
			}
		}
		for _, o := range c.Objs {
			out[o.Kind+"/"+o.Metadata.Namespace] = true
		}
		return out
	})[kind+"/"+ns]
}

// opsNames are the objects a pod or a custom resource names: claims, ConfigMaps, Secrets.
func (c *opsCase) opsNames(o *opsObj) (out []opsNamed) {
	ns := o.Metadata.Namespace
	seen := map[string]int{} // its place in out, from 1
	soft := map[string]bool{}
	add := func(kind, name string, optional bool) {
		key := kind + "/" + name
		if name == "" || seen[key] > 0 && !(soft[key] && !optional) { // needed in one place is needed
			return
		}
		soft[key] = optional
		n := opsNamed{ref: opsRef{Kind: kind, NS: ns, Name: name}, tone: "none"}
		x := c.opsSupplement()
		switch {
		case kind == "Secret" && x.Secret(ns, name) != nil:
			k := x.Secret(ns, name).Keys
			n.tone, n.note, n.there = "good", fmt.Sprintf("It is there, with %d %s: %s. Its values are never collected.", len(k), plural(len(k), "key", "keys"), strings.Join(k, ", ")), true
		case !c.opsHasKind(kind, ns) && !(kind == "Secret" && x.Read(opsStepSecrets, ns)):
			n.note = "The capture does not list " + opsPlural(kind) + ", so it cannot say whether this one exists."
		case optional:
			n.note = "It is not there, and the pod does not need it."
		default:
			n.tone, n.note = "bad", "It is named here and is not among the "+opsPlural(kind)+" of "+ns+"."
		}
		if at := seen[key]; at > 0 {
			out[at-1] = n
			return
		}
		out = append(out, n)
		seen[key] = len(out)
	}
	if o.Kind != "Pod" {
		if k8sIsDatabaseKind(o.Kind) || len(k8sManagedGroups[k8sGroupOf(o.k3dRawItem)]) > 0 {
			for _, s := range crSecretRefs(o.Spec) {
				add("Secret", s, false)
			}
		}
		return out
	}
	s := k8sPodSpecOf(o.k3dRawItem)
	is := func(b *bool) bool { return b != nil && *b }
	for _, v := range s.Volumes {
		if v.PersistentVolumeClaim != nil {
			add("PersistentVolumeClaim", v.PersistentVolumeClaim.ClaimName, false)
		}
		if v.ConfigMap != nil {
			add("ConfigMap", v.ConfigMap.Name, is(v.ConfigMap.Optional))
		}
		if v.Secret != nil {
			add("Secret", v.Secret.SecretName, is(v.Secret.Optional))
		}
	}
	// A reference in a projected volume or a variable can be optional too, which the shared reading of
	// the spec does not keep: look in the object.
	for i, v := range opsList(o.Get("spec.volumes")) {
		if v["projected"] == nil {
			continue
		}
		for _, p := range opsList(o.Get(fmt.Sprintf("spec.volumes[%d].projected.sources", i))) {
			for key, kind := range map[string]string{"configMap": "ConfigMap", "secret": "Secret"} {
				if m, ok := p[key].(map[string]any); ok {
					add(kind, opsText1(m["name"]), m["optional"] == true)
				}
			}
		}
	}
	for _, ct := range opsContainers(o) {
		for _, e := range opsList(ct["env"]) {
			from, _ := e["valueFrom"].(map[string]any)
			for key, kind := range map[string]string{"configMapKeyRef": "ConfigMap", "secretKeyRef": "Secret"} {
				if m, ok := from[key].(map[string]any); ok {
					add(kind, opsText1(m["name"]), m["optional"] == true)
				}
			}
		}
		for _, e := range opsList(ct["envFrom"]) {
			for key, kind := range map[string]string{"configMapRef": "ConfigMap", "secretRef": "Secret"} {
				if m, ok := e[key].(map[string]any); ok {
					add(kind, opsText1(m["name"]), m["optional"] == true)
				}
			}
		}
	}
	for _, p := range s.ImagePullSecrets {
		add("Secret", p.Name, true)
	}
	return out
}

func opsPlural(kind string) string {
	switch {
	case strings.HasSuffix(kind, "s"):
		return kind + "es"
	case strings.HasSuffix(kind, "y"):
		return kind[:len(kind)-1] + "ies"
	}
	return kind + "s"
}

// opsAbsent is the view of an object that is named and not in the capture: who names it.
func (c *opsCase) opsAbsent(v *opsObjectView) *opsObjectView {
	for _, o := range c.Kind("Pod") {
		if o.Metadata.Namespace != v.Obj.NS {
			continue
		}
		for _, n := range c.opsNames(o) {
			if n.ref.Kind == v.Obj.Kind && n.ref.Name == v.Obj.Name {
				v.UsedBy = append(v.UsedBy, c.opsRelOf(o, edgeUses))
				v.Tone, v.Absent = n.tone, n.note
			}
		}
	}
	for _, o := range c.Objs {
		if o.Kind == "Pod" || o.Metadata.Namespace != v.Obj.NS {
			continue
		}
		for _, n := range c.opsNames(o) {
			if n.ref.Kind == v.Obj.Kind && n.ref.Name == v.Obj.Name {
				v.UsedBy = append(v.UsedBy, c.opsRelOf(o, edgeUses))
				if v.Absent == "" {
					v.Tone, v.Absent = n.tone, n.note
				}
			}
		}
	}
	for _, e := range c.Moment.Events {
		if strings.EqualFold(e.Kind, v.Obj.Kind) && e.Namespace == v.Obj.NS && e.Name == v.Obj.Name {
			ct := c.CiteEvent(e, "")
			v.Events = append(v.Events, opsObjEvent{Type: e.Type, Reason: e.Reason, Message: k8sMaskText(e.Message), Count: max(1, e.Count), First: opsMS(e.First), Last: opsMS(e.Last), File: ct.File, Line: ct.Line})
		}
	}
	sort.SliceStable(v.Events, func(i, j int) bool { return v.Events[i].Last < v.Events[j].Last })
	if v.Absent == "" && len(v.Events) > 0 {
		v.Absent = "It is not among the objects of the capture, and events speak of it: it was deleted before the capture was taken, or its kind was not collected."
	}
	if v.Absent == "" {
		return nil
	}
	return v
}

// ---------------------------------------------------------------- the logs of a pod

func (c *opsCase) opsPodLogs(o *opsObj) ([]opsObjLog, []opsFileRow) {
	ns, pod := o.Metadata.Namespace, o.Metadata.Name
	logs, files := []opsObjLog{}, []opsFileRow{}
	prefix := ns + "/" + pod + "/"
	taken := map[string]bool{}
	ran := map[string]bool{}
	for _, s := range opsStatuses(o) {
		ran[s.Name] = s.State.Running != nil || s.State.Terminated != nil || s.RestartCount > 0
	}
	read := func(l *opsObjLog, file string) {
		taken[file] = true
		if l.File, l.Bytes, l.Lines = file, len(c.Files[file]), c.opsDoc(file).lines(); l.Lines == 0 {
			l.Missing = "The log is empty: the container has written nothing."
			if l.Container != "" && !ran[l.Container] {
				l.Missing = "The container had not started, so it has written nothing."
			}
			return
		}
		l.Error, l.Said, l.Meaning = c.opsLastError(file)
	}
	st := map[string]k3dContainerStatus{}
	for _, s := range opsStatuses(o) {
		st[s.Name] = s
	}
	kinds := map[string]bool{}
	for _, ct := range opsList(o.Get("spec.initContainers")) {
		kinds[opsText1(ct["name"])] = true
	}
	whole := prefix + "logs.txt"
	_, old := c.Files[whole]
	if old {
		l := opsObjLog{Label: "all containers", Tone: "none"}
		if len(opsContainers(o)) == 1 {
			l.Label = opsText1(opsContainers(o)[0]["name"])
			l.Container = l.Label
		}
		read(&l, whole)
		logs = append(logs, l)
	}
	for _, ct := range append(opsList(o.Get("spec.containers")), opsList(o.Get("spec.initContainers"))...) {
		name := opsText1(ct["name"])
		s, has := st[name]
		l := opsObjLog{Container: name, Label: name, Init: kinds[name], Tone: "none", Restarts: s.RestartCount}
		if has {
			l.State, l.Tone = opsContainerWords(s), opsToneOf(k3dContainerTone(s))
		}
		file := prefix + name + ".log"
		if _, ok := c.Files[file]; ok {
			read(&l, file)
		} else if old {
			if logs[0].Container == name {
				logs[0].State, logs[0].Tone, logs[0].Restarts = l.State, l.Tone, l.Restarts
			}
			// Its lines are in the one log above; its state still belongs in the list.
			if s.RestartCount == 0 || logs[0].Previous {
				continue
			}
		} else {
			switch {
			case has && s.State.Waiting != nil && s.RestartCount == 0:
				l.Missing = "The container had not started, so it has written nothing."
			default:
				l.Missing = "The capture has no log of this container."
				l.Cmd = fmt.Sprintf("kubectl logs %s -n %s -c %s", pod, ns, name)
			}
			logs = append(logs, l)
		}
		if l.File != "" {
			logs = append(logs, l)
		}
		if s.RestartCount > 0 {
			p := opsObjLog{Container: name, Label: name + ", the run before", Init: l.Init, Previous: true, Tone: "none"}
			if f, why := c.opsPreviousLog(ns, pod, name); f != "" {
				read(&p, f)
			} else {
				p.Missing = "The collector keeps the log of the container that runs now. The run that ended is only on the cluster."
				if why != "" {
					p.Missing = "The run before could not be read at the capture: " + k8sMaskText(why)
				}
				p.Cmd = fmt.Sprintf("kubectl logs %s -n %s -c %s --previous", pod, ns, name)
			}
			logs = append(logs, p)
		}
	}
	names := []string{}
	for f := range c.Files {
		if strings.HasPrefix(f, prefix) && !taken[f] || strings.HasPrefix(f, "dbcanvas-extra/") && strings.Contains(f, "/"+pod+"/") && !taken[f] {
			names = append(names, f)
		}
	}
	sort.Slice(names, func(i, j int) bool {
		return k3dPodFileLess(strings.TrimPrefix(names[i], prefix), strings.TrimPrefix(names[j], prefix))
	})
	for _, f := range names {
		if path.Base(f) == "mysqld-error.log" {
			l := opsObjLog{Label: "the server's own error log", Tone: "none"}
			read(&l, f)
			logs = append(logs, l)
			continue
		}
		files = append(files, c.opsFileOf(f))
	}
	return logs, files
}

// opsPreviousLog is the log of the run before, where DBCanvas could read it; else why not.
func (c *opsCase) opsPreviousLog(ns, pod, container string) (file, why string) {
	l := c.opsSupplement().Log(ns, pod, container)
	if l == nil {
		return "", ""
	}
	if _, ok := c.Files[l.File]; ok && l.File != "" {
		return l.File, ""
	}
	return "", l.Error
}

// opsContainerWords is a container's state in words.
func opsContainerWords(s k3dContainerStatus) string {
	switch {
	case s.State.Waiting != nil:
		return firstNonEmpty(s.State.Waiting.Reason, "waiting")
	case s.State.Terminated != nil:
		if s.State.Terminated.ExitCode == 0 {
			return "finished"
		}
		return fmt.Sprintf("%s, exit code %d", firstNonEmpty(s.State.Terminated.Reason, "ended"), s.State.Terminated.ExitCode)
	case s.State.Running != nil && !s.Ready:
		return "running, not ready"
	case s.State.Running != nil:
		return "running"
	}
	return ""
}

// opsLogToOpen is the log to open on: the container asked for, then one that fails, then the one the pod
// is named after.
func opsLogToOpen(logs []opsObjLog, want, pod string) int {
	pick := func(ok func(l opsObjLog) bool) int { return slices.IndexFunc(logs, ok) }
	has := func(l opsObjLog) bool { return l.Lines > 0 }
	for _, f := range []func(l opsObjLog) bool{
		func(l opsObjLog) bool { return want != "" && l.Container == want && !l.Previous },
		func(l opsObjLog) bool { return want != "" && l.Container == "" && l.Label == "all containers" },
		func(l opsObjLog) bool { return l.Tone == "bad" },
		func(l opsObjLog) bool { return l.Tone == "warn" },
		func(l opsObjLog) bool {
			return l.Container != "" && slices.Contains(strings.Split(pod, "-"), l.Container)
		},
		func(l opsObjLog) bool { return has(l) && !l.Init },
		has,
	} {
		if i := pick(f); i >= 0 {
			return i
		}
	}
	return 0
}

// opsErrorLine is a line that says of itself that it is an error, in any of the forms the logs of a
// cluster use. Words are not enough: "0 errors" is not one.
var opsErrorLine = regexp.MustCompile(`\b(ERROR|FATAL|PANIC|CRITICAL|ALERT|EMERG)\b|"level":\s*"(error|fatal|panic|dpanic)"|\\?"s\\?":\s*\\?"[EF]\\?"|\blevel=(error|fatal|panic)\b|^panic: |^(?:error|fatal): |^[EF]\d{4} \d\d:\d\d:\d\d|^\S+ [EF] \[`)

// opsNoError are lines with the word that report none: a tool's option, a setting's name, a proxy that says
// a server is up.
var opsNoError = regexp.MustCompile(`(?i)on.error.stop|log.error.verbosity|log_min_error|\[(ALERT|WARNING|NOTICE)\] .*(backend|server) .* is UP`)

// opsSideError is what the monitoring agent says of an exporter. In a file that holds every container's
// lines it buries the database's own.
var opsSideError = regexp.MustCompile(`^time="[^"]*" level=error msg="ts=`)

var opsErrorHints = [][]byte{[]byte("ERROR"), []byte("FATAL"), []byte("PANIC"), []byte("CRITICAL"), []byte("ALERT"), []byte("EMERG"), []byte("level"), []byte(`"s":"E`), []byte(`"s":"F`), []byte(`"s\":\"E`), []byte(`"s\":\"F`), []byte("panic: "), []byte("error: "), []byte("fatal: "), []byte(" E ["), []byte(" F [")}

func opsSaysError(l []byte) bool {
	hit := len(l) > 1 && (l[0] == 'E' || l[0] == 'F') && l[1] >= '0' && l[1] <= '9'
	for _, h := range opsErrorHints {
		if hit = hit || bytes.Contains(l, h); hit {
			break
		}
	}
	return hit && opsErrorLine.Match(l) && !opsNoError.Match(l)
}

// opsLastError finds the last error of a log: the line, the line's text and what Log Summary calls it.
func (c *opsCase) opsLastError(file string) (line int, said, meaning string) {
	type found struct {
		line          int
		said, meaning string
	}
	last := opsMemo(c, "lasterror:"+file, func() found {
		var f found
		d := c.opsDoc(file)
		for _, e := range c.opsLogEvents(file) {
			if l := d.raw(e.Line); e.Sev == lsSevBad && e.Line > f.line && !bytes.Contains(l, []byte("\tINFO\t")) && !opsSideError.Match(l) {
				f.line, f.meaning = e.Line, firstNonEmpty(e.Label, e.Meaning)
			}
		}
		side := 0
		for n := d.lines(); n > f.line; n-- {
			l := d.raw(n)
			if !opsSaysError(l) {
				continue
			}
			if opsSideError.Match(l) {
				side = max(side, n)
				continue
			}
			f.line, f.meaning = n, ""
			break
		}
		if f.line == 0 {
			f.line = side
		}
		if f.line > 0 {
			f.said = opsCut(strings.TrimSpace(c.opsLine(file, f.line)), 400)
		}
		return f
	})
	return last.line, last.said, last.meaning
}

// opsLogEvents are Log Summary's records of one of the archive's files.
func (c *opsCase) opsLogEvents(file string) []lsEvent {
	src, ok := c.opsLogSources()[file]
	if !ok {
		return nil
	}
	return opsMemo(c, "eventsbysource", func() map[int][]lsEvent {
		out := map[int][]lsEvent{}
		for _, e := range c.Logs().Events {
			out[e.Src] = append(out[e.Src], e)
		}
		return out
	})[src]
}

// opsLogSources is which source of the bundle each file is.
func (c *opsCase) opsLogSources() map[string]int {
	return opsMemo(c, "sourcebyfile", func() map[string]int {
		out := map[string]int{}
		for i, s := range c.Logs().Sources {
			if f := c.LogFile(s.Name); f != "" {
				out[f] = i
			}
		}
		return out
	})
}

func (a *App) handleOpsObject(w http.ResponseWriter, r *http.Request) {
	c, ok := a.opsFor(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	ref := opsRef{Kind: q.Get("kind"), NS: q.Get("ns"), Name: q.Get("name"), Container: q.Get("container")}
	if ref.Kind == "" || ref.Name == "" {
		writeErr(w, http.StatusBadRequest, "say which object: kind, ns and name")
		return
	}
	v := a.opsObjectOf(c, ref)
	if v == nil {
		writeErr(w, http.StatusNotFound, fmt.Sprintf("%s %s is not in this capture, and nothing in it names one", ref.Kind, ref.Name))
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// ---------------------------------------------------------------- a file by its lines

// opsDoc is a file with the place of every line, so that a window of a long log costs its window.
type opsFileDoc struct {
	data  []byte
	at    []int
	whole bool // a line's mask depends on the lines above it
}

func (c *opsCase) opsDoc(name string) *opsFileDoc {
	return opsMemo(c, "doc:"+name, func() *opsFileDoc {
		d := &opsFileDoc{data: bytes.TrimSuffix(c.Files[name], []byte("\n"))}
		if len(c.Files[name]) == 0 {
			return d
		}
		d.at = make([]int, 1, bytes.Count(d.data, []byte("\n"))+1)
		for i := 0; ; {
			j := bytes.IndexByte(d.data[i:], '\n')
			if j < 0 {
				break
			}
			i += j + 1
			d.at = append(d.at, i)
		}
		d.whole = strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml") || bytes.Contains(d.data, []byte("PRIVATE KEY"))
		return d
	})
}

func (d *opsFileDoc) lines() int { return len(d.at) }

// raw is a line as written, 1-based. It is for matching only: what is shown goes through opsLine.
func (d *opsFileDoc) raw(n int) []byte {
	if n < 1 || n > len(d.at) {
		return nil
	}
	end := len(d.data)
	if n < len(d.at) {
		end = d.at[n] - 1
	}
	return d.data[d.at[n-1]:end]
}

// lineAt is the number of the line that holds a byte.
func (d *opsFileDoc) lineAt(off int) int {
	n, ok := slices.BinarySearch(d.at, off)
	if ok {
		return n + 1
	}
	return n
}

// opsLine is one line, masked: the same text as c.Lines(name)[n-1].
func (c *opsCase) opsLine(name string, n int) string {
	d := c.opsDoc(name)
	if d.whole {
		// Kept here rather than in c.Lines, which holds a few files only: a search reads them all.
		if l := opsMemo(c, "masked:"+name, func() []string { return opsMaskLines(name, c.Files[name]) }); n >= 1 && n <= len(l) {
			return l[n-1]
		}
		return ""
	}
	raw := d.raw(n)
	if len(raw) == 0 {
		return ""
	}
	return strings.ToValidUTF8(opsMaskLines(name, raw)[0], "�")
}

// opsCut shortens a text to n bytes at a character's edge.
func opsCut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

type opsFileLine struct {
	N    int    `json:"n"`
	Text string `json:"t"`
	Cut  int    `json:"cut,omitempty"`  // the line's whole length, when it is shortened here
	Tone string `json:"tone,omitempty"` // bad | warn: Log Summary's classes
	Said string `json:"said,omitempty"` // and its word
}

// opsFileObj is an object of the file: the outline of a YAML file.
type opsFileObj struct {
	Obj  opsRef `json:"obj"`
	Line int    `json:"line"`
	End  int    `json:"end"`
	Tone string `json:"tone"`
}

type opsFileView struct {
	opsFileRow
	Lines  int           `json:"lines"`
	From   int           `json:"from"`
	Rows   []opsFileLine `json:"rows"`
	Wide   int           `json:"wide"` // the longest line, in characters as sent
	Error  int           `json:"error,omitempty"`
	Objs   []opsFileObj  `json:"objects"`
	Hits   []int         `json:"hits,omitempty"` // lines that hold ?q=
	Total  int           `json:"total,omitempty"`
	More   bool          `json:"more,omitempty"` // Hits is not all of them
	Binary bool          `json:"binary,omitempty"`
}

const (
	opsWindowMax = 2000
	opsLineMax   = 3000
	opsHitsMax   = 20000
)

func (c *opsCase) opsFileWindow(name string, from, n int, whole bool) *opsFileView {
	d := c.opsDoc(name)
	v := &opsFileView{opsFileRow: c.opsFileOf(name), Lines: d.lines(), Rows: []opsFileLine{}, Objs: []opsFileObj{}}
	head := d.data[:min(len(d.data), 8000)]
	if bytes.IndexByte(head, 0) >= 0 {
		v.Binary = true
		return v
	}
	if n <= 0 {
		n = 400
	}
	n = min(n, opsWindowMax)
	from = max(1, min(from, d.lines()))
	v.From = from
	marks := opsMemo(c, "linemarks:"+name, func() map[int]lsEvent {
		out := map[int]lsEvent{}
		if strings.HasSuffix(name, ".yaml") { // events were converted for the classifier: their lines are not these
			return out
		}
		for _, e := range c.opsLogEvents(name) {
			if (e.Sev == lsSevBad || e.Sev == lsSevWarn) && (out[e.Line].Sev != lsSevBad) {
				out[e.Line] = e
			}
		}
		return out
	})
	for i := from; i < from+n && i <= d.lines(); i++ {
		l := opsFileLine{N: i, Text: strings.ToValidUTF8(c.opsLine(name, i), "�")}
		if e, ok := marks[i]; ok {
			l.Tone, l.Said = e.Sev, firstNonEmpty(e.Label, e.Class)
		}
		if len(l.Text) > opsLineMax && !whole {
			l.Cut = len(l.Text)
			l.Text = opsCut(l.Text, opsLineMax)
		}
		v.Rows = append(v.Rows, l)
	}
	v.Wide = min(opsLineMax, opsMemo(c, "wide:"+name, func() int {
		w := 0
		for i, a := range d.at {
			end := len(d.data)
			if i+1 < len(d.at) {
				end = d.at[i+1] - 1
			}
			w = max(w, end-a)
		}
		return w
	}))
	if opsLooksLog(name) {
		v.Error, _, _ = c.opsLastError(name)
	}
	for _, o := range c.byFile[name] {
		v.Objs = append(v.Objs, opsFileObj{*o.Ref(), o.Line, o.End, c.opsStandOf(o).tone})
	}
	return v
}

func opsLooksLog(name string) bool {
	return strings.HasSuffix(name, ".log") || path.Base(name) == "logs.txt"
}

func (a *App) handleOpsFile(w http.ResponseWriter, r *http.Request) {
	if c, ok := a.opsFor(w, r); ok {
		a.opsServeFile(c, w, r)
	}
}

func (a *App) opsServeFile(c *opsCase, w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	name := strings.TrimPrefix(strings.TrimSpace(q.Get("path")), "/")
	if _, ok := c.Files[name]; !ok { // the archive's own names only: a path that leaves it is none of them
		writeErr(w, http.StatusNotFound, "that file is not in this capture")
		return
	}
	from, _ := strconv.Atoi(q.Get("from"))
	n, _ := strconv.Atoi(q.Get("n"))
	v := c.opsFileWindow(name, from, n, q.Get("whole") == "1")
	if words := opsWords(q.Get("q")); len(words) > 0 && !v.Binary {
		first, _ := strconv.Atoi(q.Get("in"))
		last, _ := strconv.Atoi(q.Get("to"))
		v.Hits, v.Total, v.More = c.opsFind(name, words, first, last, opsHitsMax)
	}
	writeJSON(w, http.StatusOK, v)
}

// ---------------------------------------------------------------- the archive's tree

type opsFileRow struct {
	Path string   `json:"path"`
	Size int      `json:"size"`
	What string   `json:"what"` // what it holds, in words
	Kind string   `json:"kind"` // objects | events | log | database | backup | certificate | collector | extra | copy | other
	By   []string `json:"by"`   // what read it
	Why  string   `json:"why,omitempty"`
	Obj  *opsRef  `json:"obj,omitempty"` // the pod or the Secret it belongs to
	N    int      `json:"n,omitempty"`   // objects in it
}

type opsFileList struct {
	Files  []opsFileRow `json:"files"`
	Bytes  int64        `json:"bytes"`
	Read   int          `json:"read"`
	Unread int          `json:"unread"`
}

// opsFileReader says which part reads the files a name matches. A part that reads one more adds a line.
type opsFileReader struct {
	Match func(p []string, base string) bool // the path in pieces, and its last one
	Kind  string
	What  string
	By    string
}

func opsBaseIs(names ...string) func([]string, string) bool {
	return func(_ []string, base string) bool { return slices.Contains(names, base) }
}

func opsUnder(part string) func([]string, string) bool {
	return func(p []string, _ string) bool { return slices.Contains(p, part) }
}

var opsFileReaders = []opsFileReader{
	{opsBaseIs("grastate.dat"), "database", "Galera's saved state of this member", "Database"},
	{opsBaseIs("gvwstate.dat"), "database", "the members this one last saw", "Database"},
	{opsBaseIs("summary.txt"), "database", "the database's summary of itself", "Database"},
	{opsBaseIs("patronictl-list.log"), "database", "Patroni's list of members", "Database"},
	{opsBaseIs("pgbackrest-info.log"), "backup", "pgBackRest's list of its backups", "Backups"},
	{opsUnder("pg_log"), "database", "PostgreSQL's own log", "Database"},
	{func(_ []string, b string) bool { return strings.HasPrefix(b, "innobackup.") }, "backup", "the log of a copy taken from or into this member", "Backups"},
	{opsBaseIs("errors.txt"), "collector", "what the collector could not get", "What the capture cannot tell you"},
}

func (c *opsCase) opsFileOf(name string) opsFileRow {
	return opsMemo(c, "filerow:"+name, func() opsFileRow { return c.opsReadFile(name) })
}

func (c *opsCase) opsReadFile(name string) opsFileRow {
	p, base := strings.Split(name, "/"), path.Base(name)
	r := opsFileRow{Path: name, Size: len(c.Files[name]), Kind: "other", By: []string{}}
	var pod *opsObj
	if len(p) >= 3 {
		if pod = c.Obj("Pod", p[0], p[1]); pod != nil {
			r.Obj = pod.Ref()
		}
	}
	by := func(kind, what string, who ...string) { r.Kind, r.What, r.By = kind, what, append(r.By, who...) }
	switch {
	case r.Size == 0:
		r.What, r.Why = "an empty file", "It is empty."
		return r
	case strings.HasSuffix(base, ".yaml") && (base == "events.yaml" || strings.HasPrefix(base, "events.")):
		by("events", fmt.Sprintf("the events of %s, kept for about an hour", p[0]), "Objects", "Timeline")
		return r
	case strings.HasSuffix(base, ".yaml") && pod == nil && p[0] != "dbcanvas-extra":
		kind := k3dResourceKind(name)
		if objs := c.byFile[name]; len(objs) > 0 {
			r.N, kind = len(objs), objs[0].Kind
			where := ""
			if ns := objs[0].Metadata.Namespace; ns != "" {
				where = " of " + ns
			}
			names := kind
			if r.N != 1 {
				names = opsPlural(kind)
			}
			by("objects", fmt.Sprintf("%d %s%s", r.N, names, where), "Objects")
			return r
		}
		r.Kind, r.What = "objects", "no "+opsPlural(kind)
		switch {
		case k8sClusterScoped[kind] && len(c.Kind(kind)) > 0:
			r.Kind, r.What = "copy", "the cluster's "+opsPlural(kind)+", once more"
			r.Why = "The same objects are written under every namespace. They were read from " + c.Kind(kind)[0].File + "."
		case len(k3dArchiveItems(c.Files, name)) == 0:
			by("objects", "no "+opsPlural(kind), "Objects")
		default:
			r.Why = "Its objects could not be placed."
		}
		return r
	}
	for _, x := range opsFileReaders {
		if x.Match(p, base) {
			by(x.Kind, x.What, x.By)
		}
	}
	if _, ok := c.opsLogSources()[name]; ok {
		what := "the log of the container " + strings.TrimSuffix(base, ".log")
		switch {
		case base == "logs.txt":
			what = "the log of all its containers together"
		case base == "mysqld-error.log":
			what = "the server's own error log"
		}
		by("log", what, "Log Summary", "Timeline")
		if pod != nil && opsIsOperator(pod) {
			r.By = append(r.By, "Operator")
		}
		return r
	}
	switch {
	case len(r.By) > 0:
	case p[0] == "dbcanvas-extra" && len(p) == 5 && p[1] == "previous":
		by("log", "the log of "+strings.TrimSuffix(base, ".log")+" before its last restart", "Objects")
		if o := c.Obj("Pod", p[2], p[3]); o != nil {
			r.Obj = o.Ref()
		}
	case p[0] == "dbcanvas-extra" && base == "df.txt":
		by("extra", "how full the disks of the pod's claims are", "Database")
		if o := c.Obj("Pod", p[1], p[2]); len(p) == 4 && o != nil {
			r.Obj = o.Ref()
		}
	case p[0] == "dbcanvas-extra":
		by("extra", firstNonEmpty(map[string]string{"capture.json": "how the capture was taken", "services.json": "the Services", "endpointslices.json": "where the Services lead", "objects.json": "creation times, and who wrote which fields",
			"secrets.json": "the Secrets by name, with their keys and no values", "versions.json": "the versions of the cluster and the tools"}[base], "added by DBCanvas")+", written by DBCanvas beside the collector's files", "Objects")
	case base == "describe.txt" && pod != nil:
		r.What, r.Why = "what kubectl describe says of the pod", "Everything in it is read from the pod and its events instead."
	case pod != nil && opsLooksLog(name) && isSystemNamespace(p[0]):
		r.Kind, r.What, r.Why = "log", "a log of Kubernetes' own", "Logs of Kubernetes' own namespaces are not judged. They can be read and searched here."
	case pod != nil && opsLooksLog(name) && len(p) == 3:
		r.Kind, r.What, r.Why = "log", "a log", "The page reads 64 MB of logs, and this one came after them. It can be read and searched here."
		if r.Size < 1<<20 && c.opsLogBytes() < opLogBundleLimit/2 {
			r.Why = "Nothing in it could be read as a log with times. It can be read and searched here."
		}
	case base == "mysqld.post.processing.log":
		r.Kind, r.What, r.Why = "log", "the server the image starts once to prepare the data", "It is not a member of the cluster, so its lines are not judged as one's."
	case pod != nil && opsLooksLog(name):
		r.Kind, r.What, r.Why = "log", "a log from the container's disk", "No tab reads it. It can be read and searched here."
	case len(p) == 2 && bytes.Contains(c.Files[name], []byte("Certificate:")):
		by("certificate", "the certificates of the Secret "+base+", without their keys", "Security")
		r.Obj = &opsRef{Kind: "Secret", NS: p[0], Name: base}
	default:
		r.What, r.Why = "a file the collector copied", "No tab reads it. It can be read and searched here."
	}
	return r
}

func (c *opsCase) opsLogBytes() (n int) {
	for _, s := range c.Logs().Sources {
		n += s.Bytes
	}
	return n
}

// opsFileList is every file of the archive. account's coverage line counts from it.
func (c *opsCase) opsFileList() *opsFileList {
	return opsMemo(c, "filelist", func() *opsFileList {
		out := &opsFileList{Files: make([]opsFileRow, 0, len(c.Files))}
		for _, name := range sortedFileNames(c.Files) {
			r := c.opsFileOf(name)
			out.Bytes += int64(r.Size)
			if len(r.By) > 0 {
				out.Read++
			} else {
				out.Unread++
			}
			out.Files = append(out.Files, r)
		}
		return out
	})
}

func (a *App) handleOpsFiles(w http.ResponseWriter, r *http.Request) {
	if c, ok := a.opsFor(w, r); ok {
		writeJSON(w, http.StatusOK, c.opsFileList())
	}
}
