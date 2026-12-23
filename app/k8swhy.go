package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// k8swhy.go: why an object is not healthy, in one sentence, with what the sentence rests on.
//
// A reading is worked out from the object, its events and what it is related to. It is text
// beside a card and never the card's colour. Every reading keeps the messages it was parsed
// from, because the scheduler, the kubelet and the registries word theirs as they like and
// change them between versions.
//
//	k8swhy.go         the types, the way in, notes, words
//	k8swhy_sched.go   a pod no node can take
//	k8swhy_pod.go     a pod that has a node
//	k8swhy_owner.go   workloads, jobs, custom resources
//	k8swhy_infra.go   nodes, claims, volumes, Services, budgets

type k8sWhyFact struct {
	Text   string `json:"text"`
	Tone   string `json:"tone,omitempty"` // a dot in the pane, not a card's colour
	Detail string `json:"detail,omitempty"`
	Source string `json:"source"`       // where it was read: "event FailedScheduling, 12 s ago", "pod status"
	To     string `json:"to,omitempty"` // uid it is about
}

type k8sWhy struct {
	UID     string       `json:"uid"`
	Lead    string       `json:"lead"` // one short sentence
	Body    string       `json:"body,omitempty"`
	Facts   []k8sWhyFact `json:"facts"`
	Fixes   []string     `json:"fixes,omitempty"`   // "It would start if …", each finishing that sentence
	FixLead string       `json:"fixLead,omitempty"` // "It would start if", "It would become ready if"
	Raw     []string     `json:"raw,omitempty"`     // the messages the reading was parsed from, untouched
	Log     *k8sWhyLog   `json:"log,omitempty"`     // a log to read next
	Healthy bool         `json:"healthy,omitempty"` // nothing to explain: the reading is a calm one
}

type k8sWhyLog struct {
	Namespace string `json:"namespace"`
	Pod       string `json:"pod"`
	Container string `json:"container"`
	Previous  bool   `json:"previous"`
	UID       string `json:"uid,omitempty"` // the pod's
}

const (
	fixStart  = "It would start if"
	fixReady  = "It would become ready if"
	fixDelete = "It would finish deleting if"
	fixFinish = "It would finish if"
	fixAllow  = "It would allow one if"
	fixServe  = "It would serve if"
)

func (y *k8sWhy) fact(tone, text, detail, source, to string) {
	y.Facts = append(y.Facts, k8sWhyFact{Text: text, Tone: tone, Detail: detail, Source: source, To: to})
}

func (y *k8sWhy) fix(lead string, fixes ...string) {
	if y.FixLead == "" {
		y.FixLead = lead
	}
	for _, f := range fixes {
		if f = strings.TrimSuffix(strings.TrimSpace(f), "."); f == "" {
			continue
		}
		seen := false
		for _, g := range y.Fixes {
			seen = seen || g == f
		}
		if !seen {
			y.Fixes = append(y.Fixes, f)
		}
	}
}

func (y *k8sWhy) raw(msgs ...string) {
	for _, s := range msgs {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		seen := false
		for _, g := range y.Raw {
			seen = seen || g == s
		}
		if !seen {
			y.Raw = append(y.Raw, s)
		}
	}
}

// k8sWhyOf reads one object. nil only when the moment has no such object.
func k8sWhyOf(m *k8sMoment, uid string) *k8sWhy { return newK8sWhyer(m).why(uid) }

// k8sReasonLine is the sentence alone, "" for an object with nothing to explain.
func k8sReasonLine(m *k8sMoment, uid string) string {
	if y := k8sWhyOf(m, uid); y != nil && !y.Healthy {
		return y.Lead
	}
	return ""
}

// reasonNotes puts the sentence beside every card that has one. A green card can have one too:
// a Service that leads nowhere, a pod on a node that is gone, a custom resource that still says
// ready while its pods are not. Their own status does not say it.
func (w *k8sWhyer) reasonNotes(out map[string][]k8sNote) {
	for _, o := range w.m.objects() {
		if y := w.why(o.UID); y != nil && !y.Healthy && y.Lead != "" {
			out[o.UID] = append(out[o.UID], k8sNote{Kind: "reason", Text: y.Lead, Detail: y.Body})
		}
	}
}

// k8sStuckNotes are the board's notes of this file: what stood still too long, and the reason
// of every object that is not healthy. One reader serves both, so nothing is read twice.
func k8sStuckNotes(m *k8sMoment) map[string][]k8sNote {
	w := newK8sWhyer(m)
	out := map[string][]k8sNote{}
	w.stuckNotes(out)
	w.reasonNotes(out)
	return out
}

// k8sWhyer reads one moment, keeping what several readings need.
type k8sWhyer struct {
	m       *k8sMoment
	events  map[string][]k8sEvent
	out, in map[string][]k8sEdge
	pods    map[string]*whyPod
	nodes   []*whyNode
	done    map[string]*k8sWhy
	busy    map[string]bool
}

func newK8sWhyer(m *k8sMoment) *k8sWhyer {
	m.index()
	w := &k8sWhyer{m: m, events: map[string][]k8sEvent{}, out: map[string][]k8sEdge{}, in: map[string][]k8sEdge{},
		pods: map[string]*whyPod{}, done: map[string]*k8sWhy{}, busy: map[string]bool{}}
	for _, e := range m.Events {
		if e.ObjUID != "" {
			w.events[e.ObjUID] = append(w.events[e.ObjUID], e)
		}
		ref := "@" + k8sRefKey(e.Kind, e.Namespace, e.Name)
		w.events[ref] = append(w.events[ref], e)
	}
	for _, e := range m.graph() {
		w.out[e.From] = append(w.out[e.From], e)
		w.in[e.To] = append(w.in[e.To], e)
	}
	return w
}

// eventsOf is k8sMoment.eventsOf from the index: newest first.
func (w *k8sWhyer) eventsOf(it *k3dRawItem) []k8sEvent {
	ref := "@" + k8sRefKey(it.Kind, it.Metadata.Namespace, it.Metadata.Name)
	var out []k8sEvent
	if it.Metadata.UID != "" {
		out = append(out, w.events[it.Metadata.UID]...)
	}
	for _, e := range w.events[ref] {
		if e.ObjUID == "" || it.Metadata.UID == "" {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return whyTime(out[i].Last).After(whyTime(out[j].Last)) })
	return out
}

// related lists the objects an edge type leads to (or comes from), of one kind or any.
func (w *k8sWhyer) related(uid, typ, kind string, from bool) []*k3dRawItem {
	edges := w.out[uid]
	if from {
		edges = w.in[uid]
	}
	var out []*k3dRawItem
	for _, e := range edges {
		if e.Type != typ {
			continue
		}
		other := e.To
		if from {
			other = e.From
		}
		if it := w.m.item(other); it != nil && (kind == "" || strings.EqualFold(it.Kind, kind)) {
			out = append(out, it)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return whyNameLess(out[i].Metadata.Name, out[j].Metadata.Name) })
	return out
}

func (w *k8sWhyer) why(uid string) *k8sWhy {
	if y, ok := w.done[uid]; ok {
		return y
	}
	it := w.m.item(uid)
	if it == nil || w.busy[uid] {
		return nil
	}
	w.busy[uid] = true
	y := w.read(it)
	delete(w.busy, uid)
	y.UID = uid
	if y.Facts == nil {
		y.Facts = []k8sWhyFact{}
	}
	if len(y.Fixes) == 0 {
		y.FixLead = ""
	}
	w.done[uid] = y
	return y
}

func (w *k8sWhyer) read(it *k3dRawItem) *k8sWhy {
	kind := strings.ToLower(it.Kind)
	if g := k8sGroupOf(it); it.APIVersion != "" && !k8sBuiltinGroup(g) {
		kind = g + "/" + kind // another API's kind may share a built-in's name
	}
	if it.Metadata.DeletionTimestamp != "" && kind != "pod" {
		return w.terminating(it)
	}
	if f := k8sWhyKinds[kind[strings.LastIndex(kind, "/")+1:]]; f != nil && k8sKindRule(it) != nil {
		return f(w, it)
	}
	switch kind {
	case "pod":
		return w.pod(w.podOf(it))
	case "statefulset", "deployment", "replicaset", "daemonset":
		return w.workload(it)
	case "job":
		return w.job(it)
	case "cronjob":
		return w.cronJob(it)
	case "persistentvolumeclaim":
		return w.claim(it)
	case "persistentvolume":
		return w.volume(it)
	case "service":
		return w.service(it)
	case "poddisruptionbudget":
		return w.budget(it)
	case "node":
		return w.node(it)
	}
	return w.custom(it)
}

// ---------------------------------------------------------------- time and words

func whyTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

// since is how long before the moment something was; ok is false when the time is not known.
func (w *k8sWhyer) since(ts string) (time.Duration, bool) {
	t := whyTime(ts)
	if t.IsZero() || w.m.At.IsZero() {
		return 0, false
	}
	return whyMax(0, w.m.At.Sub(t)), true
}

func whyDur(d time.Duration) string {
	switch s := int(d.Round(time.Second).Seconds()); {
	case s < 1:
		return "1 s"
	case s < 90:
		return fmt.Sprintf("%d s", s)
	case s < 3600:
		return fmt.Sprintf("%d min", s/60)
	case s < 48*3600:
		if m := s / 60 % 60; m > 0 {
			return fmt.Sprintf("%d h %d min", s/3600, m)
		}
		return fmt.Sprintf("%d h", s/3600)
	default:
		return fmt.Sprintf("%d days", s/86400)
	}
}

// ago is "12 s ago", or "" for a time that is not known.
func (w *k8sWhyer) ago(ts string) string {
	d, ok := w.since(ts)
	if !ok {
		return ""
	}
	if d < time.Second {
		return "just now"
	}
	return whyDur(d) + " ago"
}

// src is where a fact was read, with its age.
func (w *k8sWhyer) src(where, ts string) string {
	if a := w.ago(ts); a != "" {
		return where + ", " + a
	}
	return where
}

func (w *k8sWhyer) eventSrc(e k8sEvent) string {
	s := "event " + e.Reason
	if e.Count > 1 {
		s += " ×" + strconv.Itoa(e.Count)
	}
	return w.src(s, e.Last)
}

// whyList is "a", "a and b", "a, b and 3 more".
func whyList(names []string, limit int) string {
	if len(names) > limit {
		return strings.Join(names[:limit], ", ") + fmt.Sprintf(" and %d more", len(names)-limit)
	}
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// whyTail makes a sentence fit after a colon: no capital, no full stop.
func whyTail(s string) string {
	s = strings.TrimSuffix(strings.TrimSpace(s), ".")
	r := []rune(s)
	if len(r) > 1 && unicode.IsUpper(r[0]) && !unicode.IsUpper(r[1]) {
		r[0] = unicode.ToLower(r[0])
	}
	return string(r)
}

func whyCut(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n-1])) + "…"
	}
	return s
}

func whyCount(n int, one, many string) string {
	return fmt.Sprintf("%d %s", n, plural(n, one, many))
}

func whyNames(items []*k3dRawItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Metadata.Name
	}
	return out
}

// whyNameLess orders pod-2 before pod-10.
func whyNameLess(a, b string) bool {
	an, aok := whyOrdinal(a)
	bn, bok := whyOrdinal(b)
	if aok && bok && a[:strings.LastIndex(a, "-")] == b[:strings.LastIndex(b, "-")] {
		return an < bn
	}
	return a < b
}

func whyOrdinal(name string) (int, bool) {
	i := strings.LastIndex(name, "-")
	if i < 0 {
		return 0, false
	}
	n, err := strconv.Atoi(name[i+1:])
	return n, err == nil
}

func whyBytes(b int64) string {
	for _, u := range []struct {
		n int64
		s string
	}{{1 << 40, "TiB"}, {1 << 30, "GiB"}, {1 << 20, "MiB"}, {1 << 10, "KiB"}} {
		if b >= u.n {
			return strings.TrimSuffix(strconv.FormatFloat(float64(b)/float64(u.n), 'f', 1, 64), ".0") + " " + u.s
		}
	}
	return fmt.Sprintf("%d bytes", b)
}

// whyAmount writes a resource amount as k8sWhyQty returns it: "2.5 CPU", "900 GiB of memory".
func whyAmount(res string, v int64) string {
	switch {
	case res == "cpu":
		return strconv.FormatFloat(float64(v)/1000, 'f', -1, 64) + " CPU"
	case res == "memory":
		return whyBytes(v) + " of memory"
	case res == "ephemeral-storage":
		return whyBytes(v) + " of local disk"
	case strings.HasPrefix(res, "hugepages-"):
		return whyBytes(v) + " of " + res
	}
	return fmt.Sprintf("%d %s", v, res)
}

func whyResource(res string) string {
	switch res {
	case "cpu":
		return "CPU"
	case "ephemeral-storage":
		return "local disk"
	}
	return res
}

// whyQty reads a quantity: CPU in millicores, everything else in its own unit.
func whyQty(res, q string) int64 {
	milli := strings.HasSuffix(q, "m")
	v, ok := parseQuantity(strings.TrimSuffix(q, "m"))
	switch {
	case !ok:
		return 0
	case res == "cpu" && milli:
		return v
	case milli:
		return v / 1000
	case res == "cpu":
		f, err := strconv.ParseFloat(q, 64)
		if err != nil {
			return v * 1000
		}
		return int64(f*1000 + 0.5)
	}
	return v
}

type whyManaged struct {
	Manager, Operation, Subresource, Time string
	FieldsV1                              json.RawMessage
}

func whyManagedFields(it *k3dRawItem) []whyManaged {
	return k8sRemember(it, "whymanaged", func() []whyManaged {
		var o struct {
			Metadata struct{ ManagedFields []whyManaged }
		}
		json.Unmarshal(it.Raw, &o)
		return o.Metadata.ManagedFields
	})
}

// ---------------------------------------------------------------- deletion

// whyFinalizers says what each known finalizer waits for and who takes it off.
var whyFinalizers = map[string][2]string{
	"kubernetes.io/pvc-protection":                {"it is kept while a pod uses the claim", "no pod uses the claim any more"},
	"kubernetes.io/pv-protection":                 {"it is kept while a claim is bound to the volume", "the claim bound to it is deleted"},
	"foregroundDeletion":                          {"it goes after everything it owns", "everything it owns is gone"},
	"orphan":                                      {"Kubernetes first lets go of what it owns", ""},
	"batch.kubernetes.io/job-tracking":            {"the Job controller has still to count this pod", "the Job controller counts the pod's result"},
	"service.kubernetes.io/load-balancer-cleanup": {"the load balancer in front of it is still being removed", "the load balancer's controller confirms that it is gone"},
	"delete-pxc-pods-in-order":                    {"the operator stops the database pods one by one, the writer last", "the operator has stopped the database pods"},
	"delete-psmdb-pods-in-order":                  {"the operator stops the database pods one by one, the primary last", "the operator has stopped the database pods"},
	"delete-mysql-pods-in-order":                  {"the operator stops the database pods one by one, the primary last", "the operator has stopped the database pods"},
	"delete-pxc-pvc":                              {"the operator deletes the database's claims with it", "the operator has deleted the claims"},
	"delete-proxysql-pvc":                         {"the operator deletes ProxySQL's claims with it", "the operator has deleted the claims"},
	"delete-psmdb-pvc":                            {"the operator deletes the database's claims with it", "the operator has deleted the claims"},
	"delete-mysql-pvc":                            {"the operator deletes the database's claims with it", "the operator has deleted the claims"},
	"delete-pvc":                                  {"the operator deletes the database's claims with it", "the operator has deleted the claims"},
	"delete-ssl":                                  {"the operator deletes the certificates with it", "the operator has deleted the certificates"},
	"delete-backup":                               {"the operator deletes the backup's files from the storage first", "the operator can delete the files in the backup storage"},
	"delete-s3-backup":                            {"the operator deletes the backup's files from the storage first", "the operator can delete the files in the backup storage"},
}

func whyFinalizer(f string) (waits, done string, known bool) {
	k, ok := whyFinalizers[f]
	if !ok {
		if i := strings.LastIndex(f, "/"); i >= 0 {
			k, ok = whyFinalizers[f[i+1:]]
		}
	}
	return k[0], k[1], ok
}

// finalizerBy is the field manager that put a finalizer on, "" when the object does not say.
func whyFinalizerBy(it *k3dRawItem, f string) string {
	for _, mf := range whyManagedFields(it) {
		var fs struct {
			Meta struct {
				Fin map[string]json.RawMessage `json:"f:finalizers"`
			} `json:"f:metadata"`
		}
		json.Unmarshal(mf.FieldsV1, &fs)
		if _, ok := fs.Meta.Fin[`v:"`+f+`"`]; ok {
			return mf.Manager
		}
	}
	return ""
}

// finalizerFacts adds a row and a fix per finalizer that holds the object.
func (w *k8sWhyer) finalizerFacts(y *k8sWhy, it *k3dRawItem) {
	uid := k8sUID(it)
	for _, f := range it.Metadata.Finalizers {
		waits, done, known := whyFinalizer(f)
		detail := "Kubernetes does not know what it is for: whoever put it there must take it off"
		if known {
			detail = strings.ToUpper(waits[:1]) + waits[1:]
		}
		if by := whyFinalizerBy(it, f); by != "" {
			detail += ". Put on by " + by
		}
		to := ""
		switch f {
		case "kubernetes.io/pvc-protection":
			if users := w.related(uid, edgeMounts, "Pod", true); len(users) > 0 {
				detail += ": " + whyList(whyNames(users), 4)
				done, to = "no pod uses the claim any more ("+whyList(whyNames(users), 4)+plural(len(users), " does", " do")+" now)", k8sUID(users[0])
			}
		case "kubernetes.io/pv-protection":
			if users := w.related(uid, edgeMounts, "PersistentVolumeClaim", true); len(users) > 0 {
				detail += ": " + users[0].Metadata.Name
				to = k8sUID(users[0])
			}
		case "foregroundDeletion":
			if left := w.related(uid, edgeOwns, "", false); len(left) > 0 {
				detail += ". Left: " + whyList(whyNames(left), 5)
				to = k8sUID(left[0])
			}
		}
		y.fact(toneWarn, "Finalizer "+f, detail, w.src(strings.ToLower(it.Kind)+" metadata", ""), to)
		switch {
		case done != "":
			y.fix(fixDelete, done)
		case !known:
			y.fix(fixDelete, "the finalizer "+f+" is taken off, by its owner or by hand when that owner is gone")
		}
	}
	if len(it.Metadata.Finalizers) > 0 {
		for _, op := range w.related(uid, edgeManages, "", true) {
			if r := whyReplicas(op); r.want > 0 && r.ready == 0 {
				y.fact(toneBad, "The operator is not running", op.Metadata.Name+" has no ready pod, so nobody takes the finalizers off",
					"deployment status", k8sUID(op))
				y.fix(fixDelete, "the operator "+op.Metadata.Name+" runs again")
			}
		}
	}
}

// terminating reads an object other than a pod that was deleted and is still here.
func (w *k8sWhyer) terminating(it *k3dRawItem) *k8sWhy {
	y := &k8sWhy{}
	del := it.Metadata.DeletionTimestamp
	switch n := len(it.Metadata.Finalizers); n {
	case 0:
		y.Lead = "It was deleted " + orDefault(w.ago(del), "just now") + " and is about to go."
	case 1:
		y.Lead = "It was deleted, but its finalizer " + it.Metadata.Finalizers[0] + " still holds it."
	default:
		y.Lead = fmt.Sprintf("It was deleted, but %d finalizers still hold it.", n)
	}
	y.fact(toneWarn, "Deleted "+orDefault(w.ago(del), "just now"), "", w.src(strings.ToLower(it.Kind)+" metadata.deletionTimestamp", ""), "")
	w.finalizerFacts(y, it)
	if strings.EqualFold(it.Kind, "Namespace") {
		for _, c := range whyConditions(it) {
			if c.Status == "True" && c.Message != "" {
				y.fact(toneWarn, whyWords(c.Type), c.Message, w.src("namespace condition "+c.Type, c.At), "")
				y.raw(c.Message)
			}
		}
	}
	return y
}

type whyCond struct {
	Type, Status, Reason, Message string
	At, Beat                      string
}

func whyConditions(it *k3dRawItem) []whyCond {
	return k8sRemember(it, "whyconds", func() []whyCond { return whyReadConditions(it) })
}

func whyReadConditions(it *k3dRawItem) []whyCond {
	var st struct {
		Conditions []struct {
			Type, Status, Reason, Message                         string
			LastTransitionTime, LastUpdateTime, LastHeartbeatTime string
		}
	}
	json.Unmarshal(it.Status, &st)
	out := make([]whyCond, len(st.Conditions))
	for i, c := range st.Conditions {
		out[i] = whyCond{c.Type, c.Status, c.Reason, c.Message, c.LastTransitionTime, orDefault(c.LastHeartbeatTime, c.LastUpdateTime)}
	}
	return out
}

func whyCondition(conds []whyCond, typ string) (whyCond, bool) {
	for _, c := range conds {
		if c.Type == typ {
			return c, true
		}
	}
	return whyCond{}, false
}

// whyWords spells a condition type as words: "ReplicasHealthy" is "Replicas healthy".
func whyWords(s string) string {
	var b strings.Builder
	r := []rune(s)
	for i, c := range r {
		if i > 0 && unicode.IsUpper(c) && unicode.IsLower(r[i-1]) {
			b.WriteRune(' ')
			if i+1 < len(r) && unicode.IsLower(r[i+1]) {
				c = unicode.ToLower(c)
			}
		}
		if i == 0 {
			c = unicode.ToUpper(c)
		}
		b.WriteRune(c)
	}
	return b.String()
}

// The package's own max and min are for ints alone.
func whyMax[T int64 | time.Duration](a, b T) T {
	if a > b {
		return a
	}
	return b
}

func whyMin[T int64 | time.Duration](a, b T) T { return -whyMax(-a, -b) }
