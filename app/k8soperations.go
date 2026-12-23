package main

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// k8soperations.go: what is happening, in words. A drain, a rolling update, a backup or a failover
// each reach the board as a dozen changes; here they are read back as the one thing they are, from
// the journal and from what the objects themselves say.
//
// An operation is a guess from the order of things until the change that defines it was seen
// (Seen). It never hides or replaces the changes it was read from.

const k8sOpKeep = 10 * time.Minute // how long one that ended stays listed

// Operation kinds.
const (
	k8sOpDrain    = "drain"
	k8sOpUpdate   = "update"
	k8sOpVersion  = "version"
	k8sOpScale    = "scale"
	k8sOpStart    = "start"
	k8sOpBackup   = "backup"
	k8sOpRestore  = "restore"
	k8sOpFailover = "failover"
	k8sOpLoop     = "restarts"
	k8sOpResize   = "resize"
	k8sOpCert     = "certificate"
)

type k8sOperation struct {
	ID     string             `json:"id"` // stable while it runs: "drain/<node uid>/<start>"
	Kind   string             `json:"kind"`
	Title  string             `json:"title"`
	Since  int64              `json:"since"`           // ms; 0 when it began before anything known
	Ended  int64              `json:"ended,omitempty"` // ms
	Seen   bool               `json:"seen"`            // the defining change was seen; false reads "looks like"
	Wait   string             `json:"wait,omitempty"`  // one line: what it waits for
	Steps  []k8sOperationStep `json:"steps"`
	UID    string             `json:"uid,omitempty"`  // the object it is about
	UIDs   []string           `json:"uids,omitempty"` // everything it touches
	Failed bool               `json:"failed,omitempty"`

	Name      string `json:"name,omitempty"` // of that object
	Namespace string `json:"namespace,omitempty"`
	Step      string `json:"step,omitempty"`     // "pod 2 of 3", "4 evicted, 2 not placed"
	Progress  int    `json:"progress,omitempty"` // percent
	Stuck     bool   `json:"stuck,omitempty"`    // it stands still for something named in Wait
	From      string `json:"from,omitempty"`     // image, size or writer before
	To        string `json:"to,omitempty"`
	Past      string `json:"past,omitempty"`  // "Earlier runs took 31 min."
	GapMs     int64  `json:"gapMs,omitempty"` // failover: how long no member took writes
}

type k8sOperationStep struct {
	Text  string `json:"text"`
	State string `json:"state"` // done | now | todo | failed
	UID   string `json:"uid,omitempty"`
	Note  string `json:"note,omitempty"`
}

// k8sOperationsOf is what is happening at the moment, and what ended in the ten minutes before it.
func k8sOperationsOf(m *k8sMoment) []k8sOperation {
	return k8sOperationsWithin(m, k8sOpKeep)
}

func k8sOperationsWithin(m *k8sMoment, keep time.Duration) []k8sOperation {
	if m == nil {
		return nil
	}
	o := newK8sOps(m)
	o.restores()
	o.backups()
	o.drains()
	o.updates()
	o.scales()
	o.failovers()
	o.loops()
	o.resizes()
	o.certificates()
	out := []k8sOperation{}
	for _, op := range o.out {
		if op.Ended > 0 && o.now-op.Ended > keep.Milliseconds() {
			continue
		}
		if op.Steps == nil {
			op.Steps = []k8sOperationStep{}
		}
		op.Progress = min(100, max(0, op.Progress))
		op.UIDs = k8sUnique(op.UIDs)
		out = append(out, op)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if (a.Ended == 0) != (b.Ended == 0) {
			return a.Ended == 0
		}
		if a.Ended != b.Ended {
			return a.Ended > b.Ended
		}
		if a.Since != b.Since {
			return a.Since > b.Since
		}
		return a.ID < b.ID
	})
	return out
}

// k8sOperationSeen says whether an operation of that kind on that object was seen, in all the
// journal holds, and since when: what a lab step asks ("drain node-c").
func k8sOperationSeen(m *k8sMoment, kind, name string) (seen bool, since int64) {
	for _, op := range k8sOperationsWithin(m, 1000*time.Hour) {
		same := op.Kind == kind || kind == k8sOpUpdate && op.Kind == k8sOpVersion
		if same && op.Seen && (name == "" || op.Name == name) && op.Since >= since {
			seen, since = true, op.Since
		}
	}
	return seen, since
}

// ---------------------------------------------------------------- the working set

type k8sOps struct {
	m     *k8sMoment
	now   int64
	out   []k8sOperation
	by    map[string][]*k8sEntry   // uid → its changes, oldest first
	owned map[string][]*k3dRawItem // owner uid → what it owns
	pods  []*k3dRawItem
	roles map[string]k8sRole

	restoring map[string][2]int64 // "ns/cluster" → from, to (0: still going)
	backing   map[string]string   // "ns/cluster" → the backup that runs
	planned   map[string][]k8sPlanned
	adds      map[string][]*k8sEntry // "ns/pod name" → each time one of that name appeared
}

// k8sPlanned is a time in which a cluster's writer moves because the operator moves it: a rolling
// update, a restore, a stop. op is the operation it belongs to, -1 for none.
type k8sPlanned struct {
	from, to int64 // to 0: still going
	op       int
}

func newK8sOps(m *k8sMoment) *k8sOps {
	o := &k8sOps{m: m, now: m.At.UnixMilli(), by: map[string][]*k8sEntry{}, owned: map[string][]*k3dRawItem{},
		pods: m.ofKind("Pod"), roles: k8sRolesOf(m), restoring: map[string][2]int64{}, backing: map[string]string{},
		planned: map[string][]k8sPlanned{}, adds: map[string][]*k8sEntry{}}
	for i := range m.Recent {
		e := &m.Recent[i]
		if e.UID == "" || e.Quiet || e.T > o.now {
			continue
		}
		switch e.Op {
		case jAdd, jMod, jDel:
			o.by[e.UID] = append(o.by[e.UID], e)
			if e.Op == jAdd && e.Kind == "Pod" {
				key := e.Namespace + "/" + e.Name
				o.adds[key] = append(o.adds[key], e)
			}
		}
	}
	for i := range m.Items {
		for _, r := range m.Items[i].Metadata.OwnerReferences {
			if r.UID != "" {
				o.owned[r.UID] = append(o.owned[r.UID], &m.Items[i])
			}
		}
	}
	return o
}

func (o *k8sOps) add(op k8sOperation) {
	if op.UID != "" {
		op.UIDs = append([]string{op.UID}, op.UIDs...)
	}
	o.out = append(o.out, op)
}

// k8sSeen is one change of one object, with when.
type k8sSeen struct {
	k8sChange
	T int64
}

// changes lists an object's changes whose key passes, oldest first.
func (o *k8sOps) changes(uid string, want func(key string) bool) (out []k8sSeen) {
	for _, e := range o.by[uid] {
		if e.Op != jMod {
			continue
		}
		for _, c := range e.Changes {
			if want(c.Key) {
				out = append(out, k8sSeen{c, e.T})
			}
		}
	}
	return out
}

func k8sKeyIs(keys ...string) func(string) bool {
	return func(k string) bool {
		for _, w := range keys {
			if k == w {
				return true
			}
		}
		return false
	}
}

func k8sKeyUnder(prefix string) func(string) bool {
	return func(k string) bool { return strings.HasPrefix(k, prefix) }
}

func k8sMs(rfc string) int64 {
	if t, err := time.Parse(time.RFC3339Nano, rfc); err == nil {
		return t.UnixMilli()
	}
	return 0
}

func k8sUnique(in []string) []string {
	seen, out := map[string]bool{}, []string(nil)
	for _, s := range in {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// k8sOpSpan is a length of time in words: "40 s", "17 min", "2 h 5 min".
func k8sOpSpan(ms int64) string {
	s := max(0, ms/1000)
	switch {
	case s < 90:
		return fmt.Sprintf("%d s", s)
	case s < 90*60:
		return fmt.Sprintf("%d min", (s+30)/60)
	case s < 48*3600:
		if mins := s % 3600 / 60; mins > 0 {
			return fmt.Sprintf("%d h %d min", s/3600, mins)
		}
		return fmt.Sprintf("%d h", s/3600)
	}
	return fmt.Sprintf("%d days", s/86400)
}

func k8sCount(n int, one, many string) string { return fmt.Sprintf("%d %s", n, plural(n, one, many)) }

// k8sOpNames joins names, the first few of many.
func k8sOpNames(names []string) string {
	if len(names) > 3 {
		return strings.Join(names[:3], ", ") + fmt.Sprintf(" and %d more", len(names)-3)
	}
	return joinAnd(names)
}

func k8sOwnerOf(it *k3dRawItem) (kind, name, uid string) {
	for i, r := range it.Metadata.OwnerReferences {
		if i == 0 || r.Controller {
			kind, name, uid = r.Kind, r.Name, r.UID
		}
	}
	return
}

// k8sReadySince is when a pod last became ready, 0 when it is not.
func k8sReadySince(it *k3dRawItem) int64 {
	if it.Metadata.DeletionTimestamp != "" {
		return 0
	}
	return k8sBecameReady(it)
}

// k8sBecameReady is the same of a pod that may be stopping by now.
func k8sBecameReady(it *k3dRawItem) int64 {
	for _, c := range whyConditions(it) {
		if c.Type == "Ready" && c.Status == "True" {
			return max(k8sMs(c.At), 1)
		}
	}
	return 0
}

func k8sPodDone(it *k3dRawItem) bool {
	switch k8sPodStatusOf(it).Phase {
	case "Succeeded", "Failed":
		return true
	}
	return false
}

// podWaits is what a pod that is not ready waits for, "" when it is ready.
func (o *k8sOps) podWaits(p *k3dRawItem) string {
	name := p.Metadata.Name
	if p.Metadata.DeletionTimestamp != "" {
		return name + " is stopping"
	}
	if k8sPodReady(p) {
		return ""
	}
	spec, st := k8sPodSpecOf(p), k8sPodStatusOf(p)
	for _, v := range spec.Volumes {
		if v.PersistentVolumeClaim == nil {
			continue
		}
		c := o.m.find("PersistentVolumeClaim", p.Metadata.Namespace, v.PersistentVolumeClaim.ClaimName)
		if c == nil {
			return name + " waits for its claim " + v.PersistentVolumeClaim.ClaimName + ", which does not exist"
		}
		// A claim that waits for its first consumer is not the cause while the pod has no node.
		if k8sClaimPhase(c) != "Bound" && spec.NodeName != "" {
			return name + " waits for its claim " + c.Metadata.Name + " to be bound"
		}
	}
	if spec.NodeName == "" {
		if !o.unplaced(p) {
			return name + " is being placed on a node"
		}
		return name + " has no node to go to"
	}
	for i, list := range [][]k3dContainerStatus{st.InitContainerSt, st.ContainerStatuses} {
		for _, c := range list {
			if w := c.State.Waiting; w != nil && k3dBadWaitReasons[w.Reason] {
				return fmt.Sprintf("%s cannot start: its container %s is in %s", name, c.Name, w.Reason)
			}
			if i == 0 && c.State.Running != nil && !c.Ready {
				return name + " is preparing (init container " + c.Name + ")"
			}
		}
	}
	for _, c := range st.ContainerStatuses {
		if c.State.Waiting != nil {
			return name + " is starting"
		}
	}
	for _, c := range st.ContainerStatuses {
		if !c.Ready && c.State.Running != nil {
			return name + " runs, and its container " + c.Name + " is not ready yet"
		}
	}
	return name + " is not ready yet"
}

// unplaced says that the scheduler refused a pod, and not just a moment ago: a pod whose volume is
// being made is refused for a second or two as well.
func (o *k8sOps) unplaced(p *k3dRawItem) bool {
	if k8sPodSpecOf(p).NodeName != "" {
		return false
	}
	if at := k8sMs(p.Metadata.CreationTimestamp); at > 0 && o.now-at < 15_000 {
		return false
	}
	for _, c := range k8sPodStatusOf(p).Conditions {
		if c.Type == "PodScheduled" {
			return c.Status == "False"
		}
	}
	return true
}

func k8sClaimPhase(c *k3dRawItem) string {
	var st struct{ Phase string }
	if c != nil {
		json.Unmarshal(c.Status, &st)
	}
	return st.Phase
}

// k8sStands says whether a pod's wait is one that does not end by itself.
func k8sStands(wait string) bool {
	return strings.Contains(wait, "no node to go to") || strings.Contains(wait, "cannot start") || strings.Contains(wait, "does not exist")
}

// ---------------------------------------------------------------- node drain

func (o *k8sOps) drains() {
	for _, n := range o.m.ofKind("Node") {
		var spec struct {
			Unschedulable bool `json:"unschedulable"`
			Taints        []struct{ Key, TimeAdded string }
		}
		json.Unmarshal(n.Spec, &spec)
		// Cordoned and uncordoned, as the journal saw it: [from, to].
		var spans [][2]int64
		tainted := int64(0) // when a cordon from before the recording was, for the one that ends in it
		for _, c := range o.changes(k8sUID(n), k8sKeyUnder("spec.taints")) {
			if strings.HasSuffix(c.Key, ".timeAdded") && c.From != "" && tainted == 0 {
				tainted = k8sMs(c.From)
			}
		}
		for _, t := range spec.Taints {
			if t.Key == "node.kubernetes.io/unschedulable" && tainted == 0 {
				tainted = k8sMs(t.TimeAdded)
			}
		}
		for _, e := range o.by[k8sUID(n)] {
			for _, c := range e.Changes {
				if c.Key != "spec.unschedulable" {
					continue
				}
				if c.To == "true" {
					spans = append(spans, [2]int64{e.T, 0})
				} else if len(spans) > 0 && spans[len(spans)-1][1] == 0 {
					spans[len(spans)-1][1] = e.T
				} else if len(spans) == 0 && tainted > 0 && tainted < e.T {
					spans = append(spans, [2]int64{tainted, e.T})
				}
			}
		}
		if spec.Unschedulable && (len(spans) == 0 || spans[len(spans)-1][1] != 0) {
			at := int64(0)
			for _, t := range spec.Taints {
				if t.Key == "node.kubernetes.io/unschedulable" {
					at = k8sMs(t.TimeAdded)
				}
			}
			spans = append(spans, [2]int64{at, 0})
		}
		for _, s := range spans {
			o.drain(n, s[0], s[1])
		}
	}
}

type k8sEvicted struct {
	uid, ns, name string
	at            int64
}

// evictedFrom lists the pods that went from a node between two times: the kubelet's "Stopping
// container" and, where the journal knows a pod's node, its deletion.
func (o *k8sOps) evictedFrom(node string, from, to int64) []k8sEvicted {
	by := map[string]*k8sEvicted{}
	take := func(uid, ns, name string, at int64) {
		if uid == "" || at < from-1000 || to > 0 && at > to {
			return
		}
		if p := o.m.item(uid); p != nil {
			// Still there and not on its way out: a container was restarted, the pod did not go. On its
			// way without the mark of an eviction: somebody deleted it.
			if p.Metadata.DeletionTimestamp == "" || k8sDisruption(p) == "" {
				return
			}
		} else if ch := o.changes(uid, k8sKeyIs("deletionTimestamp", "Disruption")); len(ch) == 1 && ch[0].Key == "deletionTimestamp" {
			return
		}
		if e := by[uid]; e == nil {
			by[uid] = &k8sEvicted{uid, ns, name, at}
		} else if at < e.at {
			e.at = at
		}
	}
	event := func(e *k8sEvent) {
		if e.Reason == "Killing" && e.Kind == "Pod" && e.Host == node && strings.HasPrefix(e.Message, "Stopping container") {
			take(e.ObjUID, e.Namespace, e.Name, k8sMs(e.Last))
		}
	}
	for i := range o.m.Events {
		event(&o.m.Events[i])
	}
	on := map[string]string{}
	for i := range o.m.Recent {
		e := &o.m.Recent[i]
		if e.T > o.now {
			break
		}
		switch {
		case e.Op == jEvent && e.Event != nil:
			event(e.Event)
			if e.Event.Reason == "Scheduled" && strings.HasSuffix(e.Event.Message, " to "+node) {
				on[e.UID] = node
			}
		case e.Kind != "Pod":
		case e.Op == jMod:
			for _, c := range e.Changes {
				if c.Key == "Node" && c.To != "" {
					on[e.UID] = c.To
				}
			}
		case e.Op == jDel && on[e.UID] == node:
			take(e.UID, e.Namespace, e.Name, e.T)
		}
	}
	for _, p := range o.pods {
		if p.Metadata.DeletionTimestamp != "" && k8sPodSpecOf(p).NodeName == node {
			// The timestamp is when it will be killed; the eviction was earlier.
			take(k8sUID(p), p.Metadata.Namespace, p.Metadata.Name, min(k8sMs(p.Metadata.DeletionTimestamp), o.now))
		}
	}
	out := make([]k8sEvicted, 0, len(by))
	for _, e := range by {
		if p := o.m.item(e.uid); p != nil {
			if kind, _, _ := k8sOwnerOf(p); kind == "DaemonSet" || kind == "Node" {
				continue
			}
		}
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].at != out[j].at {
			return out[i].at < out[j].at
		}
		return out[i].uid < out[j].uid
	})
	return out
}

// k8sBaseName is a pod's name without what makes it one of several. An ordinal stays: a
// StatefulSet's pod comes back under the same name.
func k8sBaseName(name string) string {
	if k8sOrdinal(name) >= 0 {
		return name
	}
	if i := strings.LastIndexByte(name, '-'); i > 0 {
		return name[:i]
	}
	return name
}

func (o *k8sOps) drain(n *k3dRawItem, from, to int64) {
	node := n.Metadata.Name
	op := k8sOperation{Kind: k8sOpDrain, UID: k8sUID(n), Name: node, Since: from, ID: fmt.Sprintf("drain/%s/%d", k8sUID(n), from)}
	gone := o.evictedFrom(node, from, to)
	op.Steps = append(op.Steps, k8sOperationStep{Text: "Cordoned", State: "done", UID: op.UID, Note: "takes no new pods"})

	used := map[string]bool{}
	replaced, stopping := 0, 0
	var unplaced, starting []string
	var last int64
	for _, g := range gone {
		last = max(last, g.at)
		op.UIDs = append(op.UIDs, g.uid)
		if o.m.item(g.uid) != nil {
			stopping++
			op.Steps = append(op.Steps, k8sOperationStep{Text: g.name, State: "now", UID: g.uid, Note: "stopping"})
			continue
		}
		var next *k3dRawItem
		for _, p := range o.pods {
			uid := k8sUID(p)
			if !used[uid] && p.Metadata.Namespace == g.ns && k8sBaseName(p.Metadata.Name) == k8sBaseName(g.name) &&
				k8sMs(p.Metadata.CreationTimestamp) >= g.at-5000 {
				next, used[uid] = p, true
				break
			}
		}
		st := k8sOperationStep{Text: g.name, State: "done", UID: g.uid, Note: "evicted"}
		if next != nil {
			st.UID = k8sUID(next)
			op.UIDs = append(op.UIDs, st.UID)
			if at := k8sPodSpecOf(next).NodeName; at == "" && !o.unplaced(next) {
				starting = append(starting, next.Metadata.Name)
				st.State, st.Note = "now", "evicted, its replacement is being placed"
			} else if at == "" {
				unplaced = append(unplaced, next.Metadata.Name)
				st.State, st.Note = "now", "evicted, its replacement has no node"
			} else {
				replaced++
				st.Note = "now on " + at
				if ready := k8sReadySince(next); ready == 0 && !k8sPodDone(next) {
					starting = append(starting, next.Metadata.Name)
					st.State, st.Note = "now", "starting on "+at
				} else {
					last = max(last, ready)
				}
			}
		}
		op.Steps = append(op.Steps, st)
	}
	op.Seen = len(gone) > 0

	// What the drain still has to move. Pods of a DaemonSet and static pods stay by design.
	var left, never []*k3dRawItem
	for _, p := range o.pods {
		kind, _, _ := k8sOwnerOf(p)
		if k8sPodSpecOf(p).NodeName != node || kind == "DaemonSet" || kind == "Node" || p.Metadata.Annotations["kubernetes.io/config.mirror"] != "" ||
			p.Metadata.DeletionTimestamp != "" || k8sPodDone(p) {
			continue
		}
		left = append(left, p)
		if k8sMs(p.Metadata.CreationTimestamp) < from {
			never = append(never, p)
		}
	}
	var blocked []string
	if to == 0 {
		for _, p := range left {
			st := k8sOperationStep{Text: p.Metadata.Name, State: "todo", UID: k8sUID(p), Note: "still here"}
			if why, budget := o.budgetBlocks(p); why != "" {
				st.State, st.Note = "now", "blocked by the budget "+budget.Metadata.Name
				blocked = append(blocked, fmt.Sprintf("%s cannot be evicted: %s", p.Metadata.Name, why))
				op.UIDs = append(op.UIDs, k8sUID(budget))
			}
			op.Steps = append(op.Steps, st)
			op.UIDs = append(op.UIDs, k8sUID(p))
		}
	}

	parts := []string{fmt.Sprintf("%d evicted", len(gone))}
	if replaced > 0 {
		parts = append(parts, fmt.Sprintf("%d replaced", replaced))
	}
	if len(unplaced) > 0 {
		parts = append(parts, fmt.Sprintf("%d not placed", len(unplaced)))
	}
	if to == 0 && len(left) > 0 {
		parts = append(parts, fmt.Sprintf("%d left", len(left)))
	}
	op.Step = strings.Join(parts, ", ")
	if total := len(gone) + len(left); total > 0 {
		op.Progress = 100 * (len(gone) - len(unplaced) - stopping) / total
	}

	switch {
	case to > 0:
		if len(gone) == 0 {
			return // cordoned and let go again, nothing moved
		}
		// Afterwards its pods live lives of their own: only what left is still the drain's.
		op.Ended, op.Step, op.Progress = to, fmt.Sprintf("%d evicted", len(gone)), 100
		op.Title = node + " was drained and takes pods again"
		if len(never) > 0 {
			var names []string
			for _, p := range never {
				names = append(names, p.Metadata.Name)
				op.Steps = append(op.Steps, k8sOperationStep{Text: p.Metadata.Name, State: "todo", UID: k8sUID(p), Note: "never left"})
			}
			op.Title = node + " takes pods again, its drain did not finish"
			op.Wait = k8sOpNames(names) + " never left it."
			op.Progress = 100 * len(gone) / (len(gone) + len(never))
		}
	case len(gone) == 0:
		// A node cordoned a week ago is not being drained; one cordoned just now may be about to.
		if from == 0 || o.now-from > k8sOpKeep.Milliseconds() || len(left) == 0 {
			return
		}
		op.Title = node + " is about to be drained"
		op.Wait = "The node takes no new pods. Nothing was evicted from it yet."
		if len(blocked) > 0 {
			op.Wait = "Nothing was evicted yet. " + blocked[0] + "."
		}
	default:
		op.Title = node + " is being drained"
		var w []string
		if len(unplaced) > 0 {
			w = append(w, fmt.Sprintf("%s %s no node to go to", k8sOpNames(unplaced), plural(len(unplaced), "has", "have")))
		}
		if len(blocked) > 0 {
			w = append(w, blocked[0])
			if len(blocked) > 1 {
				w = append(w, k8sCount(len(blocked)-1, "more pod is", "more pods are")+" blocked by a budget")
			}
		}
		op.Stuck = len(w) > 0
		switch {
		case op.Stuck:
			op.Wait = strings.Join(w, ". ") + "."
			if still := o.now - last; still > 60_000 {
				op.Wait = "Stuck for " + k8sOpSpan(still) + ": " + op.Wait
			}
		case stopping > 0:
			op.Wait = "Waiting for " + k8sCount(stopping, "pod", "pods") + " to stop."
		case len(left) > 0:
			op.Wait = k8sCount(len(left), "pod is", "pods are") + " left to evict."
		case len(starting) > 0:
			op.Wait = "Every pod has left. " + k8sOpNames(starting) + plural(len(starting), " is", " are") + " starting elsewhere."
		default:
			op.Title, op.Ended, op.Step = node+" is drained", max(last, 1), fmt.Sprintf("%d evicted", len(gone))
			op.Wait = "It takes no new pods until it is uncordoned."
		}
	}
	o.add(op)
}

// budgetBlocks says why a pod may not be evicted now, "" when it may.
func (o *k8sOps) budgetBlocks(p *k3dRawItem) (string, *k3dRawItem) {
	for _, b := range o.m.ofKind("PodDisruptionBudget") {
		if b.Metadata.Namespace != p.Metadata.Namespace {
			continue
		}
		var s struct {
			Selector *k8sSelector `json:"selector"`
		}
		var st struct{ DisruptionsAllowed, DesiredHealthy, ExpectedPods int }
		json.Unmarshal(b.Spec, &s)
		json.Unmarshal(b.Status, &st)
		if s.Selector == nil || st.DisruptionsAllowed > 0 || !s.Selector.matches(p.Metadata.Labels) {
			continue
		}
		var down []string
		for _, q := range o.pods {
			if q != p && q.Metadata.Namespace == b.Metadata.Namespace && s.Selector.matches(q.Metadata.Labels) && !k8sPodReady(q) && !k8sPodDone(q) {
				down = append(down, q.Metadata.Name)
			}
		}
		why := fmt.Sprintf("the budget %s allows no disruption", b.Metadata.Name)
		switch {
		case len(down) > 0:
			why += " while " + k8sOpNames(down) + plural(len(down), " is", " are") + " not ready"
		case st.ExpectedPods > 0 && st.DesiredHealthy >= st.ExpectedPods:
			why += fmt.Sprintf(", because it asks for %s to stay up", plural(st.ExpectedPods, "its only pod", fmt.Sprintf("all %d of its pods", st.ExpectedPods)))
		}
		return why, b
	}
	return "", nil
}

// ---------------------------------------------------------------- rolling update, version change

// k8sUpdateSet is a group of pods that is restarted one after another.
type k8sUpdateSet struct {
	it      *k3dRawItem // what the operation is about
	name    string
	uids    []string // the workloads whose template says what the pods become
	pods    []*k3dRawItem
	want    int
	updated func(p *k3dRawItem) bool
	image   func(container string) string // what the template asks for
	changes [][]k8sSeen                   // of each of uids
	id      string                        // "" is the first of uids
	gone    []k8sGoneSet                  // PostgreSQL: instances deleted since, or made anew by a restore
	names   func(start int64) []string    // the pods to replace, where a StatefulSet's numbers do not say
	old     []*k3dRawItem                 // Deployment: pods of older ReplicaSets
	missing int                           // Deployment: new pods not created yet
	going   bool                          // the custom resource says it goes on
	says    string                        // its words
	managed bool                          // an operator restarts the pods, and takes the writer last
	manual  bool                          // OnDelete with nobody to delete them
	hold    int                           // partition: pods below it stay
	stalled string
}

var k8sImageKeyRe = regexp.MustCompile(`^spec\.template\.spec\.(?:initContainers|containers)\[(.+)\]\.image$`)

type k8sGoneSet struct{ uid, name string }

// goneSets adds the instances of PostgreSQL clusters that are not there any more to the update they
// were in: what it did does not change when one is removed, or when a restore makes them all anew.
func (o *k8sOps) goneSets(groups map[string]*k8sUpdateSet) (sets []*k8sUpdateSet) {
	var gone []*k8sEntry
	for _, es := range o.by {
		if e := es[len(es)-1]; e.Op == jDel && e.Kind == "StatefulSet" {
			gone = append(gone, e)
		}
	}
	sort.Slice(gone, func(i, j int) bool { return gone[i].Seq < gone[j].Seq })
	for _, e := range gone {
		ch := o.changes(e.UID, k8sKeyUnder("spec.template"))
		if len(ch) == 0 {
			continue
		}
		for _, kind := range []string{"PerconaPGCluster", "PostgresCluster"} {
			var cr *k3dRawItem
			for _, it := range o.m.ofKind(kind) {
				if it.Metadata.Namespace == e.Namespace && k8sPodNamed(it, e.Name+"-0") && (cr == nil || len(it.Metadata.Name) > len(cr.Metadata.Name)) {
					cr = it
				}
			}
			if cr == nil {
				continue
			}
			name := cr.Metadata.Name
			set := e.Name[len(name)+1 : strings.LastIndexByte(e.Name, '-')]
			key := e.Namespace + "/" + name + "/" + set
			u := groups[key]
			if u == nil {
				u = &k8sUpdateSet{it: cr, id: k8sUID(cr) + "/" + set, name: name + " " + set, managed: true, updated: func(*k3dRawItem) bool { return true }, image: func(string) string { return "" }}
				groups[key] = u
				sets = append(sets, u)
			}
			theirs, uid := u.updated, e.UID
			u.updated = func(p *k3dRawItem) bool {
				_, _, own := k8sOwnerOf(p)
				return own == uid || theirs(p) // its last pod may stop a moment later
			}
			u.uids, u.changes, u.gone = append(u.uids, e.UID), append(u.changes, ch), append(u.gone, k8sGoneSet{e.UID, e.Name})
			break
		}
	}
	return
}

type k8sWorkloadSpec struct {
	Replicas       *int `json:"replicas"`
	UpdateStrategy struct {
		Type          string
		RollingUpdate struct{ Partition int }
	} `json:"updateStrategy"`
	Template struct {
		Spec k8sPodSpec `json:"spec"`
	} `json:"template"`
}

type k8sWorkloadStatus struct {
	ReadyReplicas          int `json:"readyReplicas"`
	Replicas               int
	UpdateRevision         string
	DesiredNumberScheduled int
	Conditions             []struct{ Type, Status, Reason, Message string }
}

func k8sOpWorkload(it *k3dRawItem) (s k8sWorkloadSpec, st k8sWorkloadStatus) {
	s = k8sRemember(it, "opspec", func() (s k8sWorkloadSpec) { json.Unmarshal(it.Spec, &s); return s })
	st = k8sRemember(it, "opstatus", func() (st k8sWorkloadStatus) { json.Unmarshal(it.Status, &st); return st })
	return
}

func k8sTemplateImage(s k8sPodSpec) func(string) string {
	return func(name string) string {
		for _, list := range [][]k8sPodCont{s.Containers, s.InitContainers} {
			for _, c := range list {
				if c.Name == name {
					return c.Image
				}
			}
		}
		return ""
	}
}

func (o *k8sOps) podsOf(uid string) (out []*k3dRawItem) {
	for _, it := range o.owned[uid] {
		if it.Kind == "Pod" {
			out = append(out, it)
		}
	}
	return
}

func (o *k8sOps) updates() {
	groups := map[string]*k8sUpdateSet{}
	var sets []*k8sUpdateSet
	for _, it := range o.m.ofKind("StatefulSet") {
		if o.starting(it) {
			continue
		}
		s, st := k8sOpWorkload(it)
		uid := k8sUID(it)
		kind, _, owner := k8sOwnerOf(it)
		u := &k8sUpdateSet{it: it, name: it.Metadata.Name, uids: []string{uid}, pods: o.podsOf(uid), want: 1, image: k8sTemplateImage(s.Template.Spec),
			changes: [][]k8sSeen{o.changes(uid, k8sKeyUnder("spec.template"))}, managed: kind != "" && s.UpdateStrategy.Type == "OnDelete",
			hold: s.UpdateStrategy.RollingUpdate.Partition}
		u.manual = s.UpdateStrategy.Type == "OnDelete" && !u.managed
		if s.Replicas != nil {
			u.want = *s.Replicas
		}
		rev := st.UpdateRevision
		u.updated = func(p *k3dRawItem) bool { return rev == "" || p.Metadata.Labels["controller-revision-hash"] == rev }
		// The PostgreSQL operators give each instance a StatefulSet of its own: one update is all of them.
		if set := it.Metadata.Labels[pgoLabel+"instance-set"]; set != "" {
			key := it.Metadata.Namespace + "/" + it.Metadata.Labels[pgoLabel+"cluster"] + "/" + set
			mine := u.updated
			if g := groups[key]; g != nil {
				g.uids, g.pods, g.want = append(g.uids, uid), append(g.pods, u.pods...), g.want+u.want
				g.changes = append(g.changes, u.changes...)
				theirs := g.updated
				g.updated = func(p *k3dRawItem) bool {
					if _, _, own := k8sOwnerOf(p); own == uid {
						return mine(p)
					}
					return theirs(p)
				}
				continue
			}
			u.managed, u.manual, u.name = true, false, it.Metadata.Labels[pgoLabel+"cluster"]+" "+set
			if cr := o.m.item(owner); cr != nil {
				u.it = cr
			}
			u.id = k8sUID(u.it) + "/" + set
			groups[key] = u
		}
		sets = append(sets, u)
	}
	sets = append(sets, o.goneSets(groups)...)
	for _, it := range o.m.ofKind("Deployment") {
		if u := o.deploymentSet(it); u != nil {
			sets = append(sets, u)
		}
	}
	for _, it := range o.m.ofKind("DaemonSet") {
		s, st := k8sOpWorkload(it)
		uid, gen := k8sUID(it), it.Metadata.Annotations["deprecated.daemonset.template.generation"]
		if gen == "" {
			continue
		}
		sets = append(sets, &k8sUpdateSet{it: it, name: it.Metadata.Name, uids: []string{uid}, pods: o.podsOf(uid), want: st.DesiredNumberScheduled,
			image: k8sTemplateImage(s.Template.Spec), changes: [][]k8sSeen{o.changes(uid, k8sKeyUnder("spec.template"))},
			manual:  s.UpdateStrategy.Type == "OnDelete",
			updated: func(p *k3dRawItem) bool { return p.Metadata.Labels["pod-template-generation"] == gen }})
	}
	for _, it := range o.m.ofKind("Cluster") {
		if k8sGroupOf(it) != "postgresql.cnpg.io" {
			continue
		}
		var s struct {
			ImageName string `json:"imageName"`
			Instances int    `json:"instances"`
		}
		json.Unmarshal(it.Spec, &s)
		if u := o.cnpgSet(it, s.ImageName, s.Instances); u != nil {
			sets = append(sets, u)
		}
	}
	for _, u := range sets {
		o.update(u)
	}
}

// deploymentSet is a Deployment's pods with the ReplicaSet each belongs to, nil when it never had
// a second one.
func (o *k8sOps) deploymentSet(it *k3dRawItem) *k8sUpdateSet {
	const rev = "deployment.kubernetes.io/revision"
	uid, at := k8sUID(it), it.Metadata.Annotations[rev]
	if n, _ := strconv.Atoi(at); n < 2 {
		return nil
	}
	s, st := k8sOpWorkload(it)
	u := &k8sUpdateSet{it: it, name: it.Metadata.Name, uids: []string{uid}, want: 1, image: k8sTemplateImage(s.Template.Spec),
		changes: [][]k8sSeen{o.changes(uid, k8sKeyUnder("spec.template"))}}
	if s.Replicas != nil {
		u.want = *s.Replicas
	}
	var newest *k3dRawItem
	for _, rs := range o.owned[uid] {
		if rs.Kind != "ReplicaSet" {
			continue
		}
		if rs.Metadata.Annotations[rev] == at {
			newest = rs
			u.pods = o.podsOf(k8sUID(rs))
		} else {
			u.old = append(u.old, o.podsOf(k8sUID(rs))...)
		}
	}
	if newest == nil {
		return nil
	}
	own := k8sUID(newest)
	u.updated = func(p *k3dRawItem) bool { _, _, by := k8sOwnerOf(p); return by == own }
	// The first pods of the new ReplicaSet, as many as were asked for then.
	u.names = func(start int64) []string {
		var came []*k8sEntry
		for _, list := range o.adds {
			for _, e := range list {
				if e.Namespace == it.Metadata.Namespace && e.T >= start-1000 && strings.HasPrefix(e.Name, newest.Metadata.Name+"-") {
					came = append(came, e)
				}
			}
		}
		sort.Slice(came, func(i, j int) bool {
			if came[i].T != came[j].T {
				return came[i].T < came[j].T
			}
			return came[i].Name < came[j].Name
		})
		var out []string
		for _, e := range came {
			out = append(out, e.Name)
		}
		if out == nil {
			for _, p := range u.pods {
				out = append(out, p.Metadata.Name)
			}
		}
		n := o.sizeAt(uid, u.want, start)
		u.missing = max(0, n-len(out))
		return out[:min(n, len(out))]
	}
	for _, c := range st.Conditions {
		if c.Type == "Progressing" && c.Status == "False" {
			u.stalled = orDefault(c.Message, c.Reason)
		}
	}
	return u
}

// fullAt is the first change after from that left a workload with every pod it asks for ready, and how
// many those were; 0 when the journal has none. What happens to its pods later is something else.
// With updated, only changes since the last pod of the old version had its replacement count.
func (o *k8sOps) fullAt(uid string, from int64, updated bool) (at int64, n int) {
	for _, e := range o.by[uid] {
		if e.T < from || e.Op != jMod {
			continue
		}
		for _, c := range e.Changes {
			if c.Key == "Updated" {
				updated = c.To != ""
			}
		}
		for _, c := range e.Changes {
			var ready, want int
			if c.Key != "Ready" || updated {
				continue
			}
			if k, _ := fmt.Sscanf(c.To, "%d/%d", &ready, &want); k == 2 && want > 0 && ready >= want {
				return e.T, want
			}
		}
	}
	return 0, 0
}

// k8sPodNamed is true for a name the pods of that workload have: a StatefulSet web has web-0, not web-api-0.
func k8sPodNamed(it *k3dRawItem, pod string) bool {
	rest, ok := strings.CutPrefix(pod, it.Metadata.Name+"-")
	switch {
	case !ok:
		return false
	case it.Kind == "StatefulSet" || it.Kind == "Cluster":
		return k8sOrdinal(pod) >= 0 && !strings.Contains(rest, "-")
	case it.Kind == "Deployment":
		return strings.Count(rest, "-") == 1
	case it.Kind == "PerconaPGCluster" || it.Kind == "PostgresCluster":
		return k8sPGPodRe.MatchString(rest) && !strings.HasPrefix(rest, "repo-host-")
	}
	return true
}

var k8sPGPodRe = regexp.MustCompile(`^.+-[a-z0-9]{4}-0$`)

// removed is the pods of a workload that went, oldest first. With before, only pods that were there then.
func (o *k8sOps) removed(it *k3dRawItem, from, before int64) (out []*k8sEntry) {
	for _, es := range o.by {
		e, first := es[len(es)-1], es[0]
		if e.Op != jDel || e.Kind != "Pod" || e.Namespace != it.Metadata.Namespace || e.T < from || !k8sPodNamed(it, e.Name) {
			continue
		}
		if before > 0 && first.Op == jAdd && first.T >= before {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].T < out[j].T })
	return out
}

// cnpgSet is a rolling update of a CloudNativePG cluster. It has no StatefulSet and no revisions: a new
// image shows on the pods, anything else only in the cluster's phase, "Upgrading cluster".
func (o *k8sOps) cnpgSet(it *k3dRawItem, image string, instances int) *k8sUpdateSet {
	uid, name := k8sUID(it), it.Metadata.Name
	var st struct{ Phase, PhaseReason string }
	json.Unmarshal(it.Status, &st)
	u := &k8sUpdateSet{it: it, name: name, uids: []string{uid}, want: instances, managed: true, image: func(string) string { return image }}
	for _, p := range o.podsOf(uid) {
		if p.Metadata.Labels["cnpg.io/podRole"] == "instance" {
			u.pods = append(u.pods, p)
		}
	}
	img := func(p *k3dRawItem) bool {
		for _, c := range k8sPodSpecOf(p).Containers {
			if c.Name == "postgres" {
				return image == "" || c.Image == image
			}
		}
		return true
	}
	// It begins with the change of the cluster that the phase follows.
	start, asked := int64(0), o.changes(uid, k8sKeyUnder("spec."))
	var burst []k8sSeen
	for _, c := range o.changes(uid, k8sKeyIs("Phase")) {
		if c.To != "Upgrading cluster" || start > 0 && c.T-start < 60_000 {
			continue
		}
		if start > 0 {
			end := c.T
			for _, h := range o.changes(uid, k8sKeyIs("Phase")) {
				if h.T > start && h.T < end && h.To == "Cluster in healthy state" {
					end = h.T
				}
			}
			key := it.Metadata.Namespace + "/" + name
			o.planned[key] = append(o.planned[key], k8sPlanned{start - 2000, end, -1})
		}
		start, burst = c.T, nil
		for _, a := range asked {
			if a.T <= c.T && c.T-a.T < 60_000 {
				burst, start = append(burst, a), min(start, a.T)
			}
		}
		burst = append(burst, c)
		u.changes = append(u.changes, burst)
	}
	busy := st.Phase == "Upgrading cluster" || strings.HasPrefix(st.Phase, "Primary instance is being")
	u.updated = img
	if start == 0 {
		u.going, u.says = busy, k8sSentence(st.PhaseReason)
		if !busy {
			for _, p := range u.pods {
				if !img(p) {
					return u
				}
			}
			return nil
		}
		return u
	}
	u.changes = u.changes[len(u.changes)-1:]
	u.updated = func(p *k3dRawItem) bool { return img(p) && k8sMs(p.Metadata.CreationTimestamp) >= start-1000 }
	healthy := false
	for _, c := range o.changes(uid, k8sKeyIs("Phase")) {
		healthy = healthy || c.T > start && c.To == "Cluster in healthy state"
	}
	u.going, u.says = !healthy, k8sSentence(orDefault(st.PhaseReason, st.Phase))
	u.names = func(int64) (out []string) {
		there := map[string]bool{}
		for i := range o.m.Recent {
			e := &o.m.Recent[i]
			if e.T >= start {
				break
			}
			if e.Kind != "Pod" || e.Namespace != it.Metadata.Namespace || k8sOrdinal(e.Name) < 0 || e.Name != fmt.Sprintf("%s-%d", name, k8sOrdinal(e.Name)) {
				continue
			}
			switch e.Op {
			case jAdd, jBase, jMod:
				there[e.Name] = true
			case jDel:
				delete(there, e.Name)
			}
		}
		for n := range there {
			// Healthy again without it: it was not one to replace.
			if came, _ := o.firstReady(it.Metadata.Namespace, n, start); came || !healthy {
				out = append(out, n)
			}
		}
		sort.Strings(out)
		return
	}
	return u
}

// k8sBursts splits the changes of one workload's template into updates: a pause of two minutes, or
// the same value changing once more, begins the next.
func k8sBursts(ch []k8sSeen) (out [][]k8sSeen) {
	seen := map[string]bool{}
	for i, c := range ch {
		if i == 0 || c.T-ch[i-1].T > 120_000 || seen[c.Key] && c.T != ch[i-1].T {
			out = append(out, nil)
			clear(seen)
		}
		seen[c.Key] = true
		out[len(out)-1] = append(out[len(out)-1], c)
	}
	return
}

// firstReady is the pod of that name that came first after start, and when it was first ready (0:
// not yet). Later restarts of the pod are not the update's any more.
func (o *k8sOps) firstReady(ns, name string, start int64) (came bool, ready int64) {
	for _, e := range o.adds[ns+"/"+name] {
		if e.T < start-1000 {
			continue
		}
		full := func(v string) bool { a, b, ok := strings.Cut(v, "/"); return ok && a == b && a != "0" }
		for i, c := range o.changes(e.UID, k8sKeyIs("Ready")) {
			if i == 0 && full(c.From) {
				return true, e.T // ready when it was first seen
			}
			if full(c.To) {
				return true, c.T
			}
		}
		came = true
		if e.Tone == "ok" {
			return true, e.T
		}
		if p := o.m.item(e.UID); p != nil {
			return true, k8sBecameReady(p)
		}
		// It went before it was ever ready: the next of its name stands in for it.
	}
	if came {
		return true, 0
	}
	if p := o.m.find("Pod", ns, name); p != nil && k8sMs(p.Metadata.CreationTimestamp) >= start-1000 {
		return true, k8sBecameReady(p)
	}
	return false, 0
}

// sizeAt is how many pods a workload was asked for at a time.
func (o *k8sOps) sizeAt(uid string, now int, at int64) int {
	for _, c := range o.changes(uid, k8sKeyIs("spec.replicas")) {
		if n, err := strconv.Atoi(c.From); err == nil && c.T > at {
			return n
		}
	}
	return now
}

// updateNames are the pods an update that began at start has to replace, by name.
func (o *k8sOps) updateNames(u *k8sUpdateSet, start int64) []string {
	if u.names != nil {
		return u.names(start)
	}
	var out []string
	for _, uid := range u.uids {
		it := o.m.item(uid)
		if it == nil || it.Kind != "StatefulSet" || k8sMs(it.Metadata.CreationTimestamp) > start {
			continue
		}
		s, _ := k8sOpWorkload(it)
		n := 1
		if s.Replicas != nil {
			n = *s.Replicas
		}
		for i := range o.sizeAt(uid, n, start) {
			out = append(out, fmt.Sprintf("%s-%d", it.Metadata.Name, i))
		}
	}
	ns := u.it.Metadata.Namespace
	for _, g := range u.gone {
		_, ready := o.firstReady(ns, g.name+"-0", start)
		if name := g.name + "-0"; !slices.Contains(out, name) && (ready > 0 || o.m.find("StatefulSet", ns, g.name) != nil) {
			out = append(out, name)
		}
	}
	if out == nil {
		for _, p := range u.pods {
			out = append(out, p.Metadata.Name)
		}
	}
	return out
}

// updateEnd is until when an earlier update explains that the writer moved: its last pod was ready and
// the operator had looked again. An update whose end was not seen lasts until the next.
func (o *k8sOps) updateEnd(u *k8sUpdateSet, start int64) int64 {
	if u.names != nil {
		return math.MaxInt64
	}
	end := int64(0)
	for _, name := range o.updateNames(u, start) {
		_, ready := o.firstReady(u.it.Metadata.Namespace, name, start)
		if ready == 0 {
			return math.MaxInt64
		}
		end = max(end, ready)
	}
	if end == 0 {
		return math.MaxInt64
	}
	return end + 20_000
}

func (o *k8sOps) update(u *k8sUpdateSet) {
	// The last update of each workload; of several that form one, those that began together.
	ns := u.it.Metadata.Namespace
	cluster := ns + "/" + o.clusterName(u.it)
	var burst []k8sSeen
	start := int64(0)
	for _, ch := range u.changes {
		all := k8sBursts(ch)
		for i, b := range all {
			if i < len(all)-1 {
				// An earlier one is over; it still explains why the writer moved then.
				o.planned[cluster] = append(o.planned[cluster], k8sPlanned{b[0].T - 2000, min(o.updateEnd(u, b[0].T), all[i+1][0].T), -1})
				continue
			}
			switch at := b[0].T; {
			case start == 0 || at-start > 120_000:
				burst, start = b, at
			case start-at <= 120_000:
				burst, start = append(burst, b...), min(start, at)
			}
		}
	}
	var done, cur, todo []*k3dRawItem
	missing, came, ended := 0, false, int64(0)
	var removed int
	if start > 0 {
		for _, name := range o.updateNames(u, start) {
			p := o.m.find("Pod", ns, name)
			new, ready := o.firstReady(ns, name, start)
			came = came || new
			switch {
			case p != nil && !u.updated(p) && p.Metadata.DeletionTimestamp != "":
				cur = append(cur, p)
			case p != nil && !u.updated(p):
				todo = append(todo, p)
			case ready > 0:
				ended = max(ended, ready)
				if p != nil {
					done = append(done, p)
				} else {
					removed++
				}
			case p != nil:
				cur = append(cur, p)
			default:
				missing++
			}
		}
		if u.missing > 0 {
			missing += u.missing
		}
		for _, p := range u.old {
			if p.Metadata.DeletionTimestamp != "" {
				cur = append(cur, p)
			} else {
				todo = append(todo, p)
			}
		}
	} else {
		for _, p := range append(append([]*k3dRawItem{}, u.pods...), u.old...) {
			switch {
			case !u.updated(p) && p.Metadata.DeletionTimestamp == "":
				todo = append(todo, p)
			case u.updated(p) && k8sPodReady(p):
				done = append(done, p)
			case u.updated(p) || p.Metadata.DeletionTimestamp != "":
				cur = append(cur, p)
			}
		}
	}
	running := len(todo) > 0 || start > 0 && came && (len(cur) > 0 || missing > 0) || start > 0 && len(cur) > 0 && !u.updated(cur[0]) || u.going
	if !running && (start == 0 || !came) {
		return
	}
	if u.want == 0 && running {
		// Stopped in the middle of it: whatever moved the writer until then was still the update.
		o.planned[cluster] = append(o.planned[cluster], k8sPlanned{start - 2000, max(ended, start) + 20_000, -1})
		return
	}

	// The writer last: the operators move the writes away once, at the end.
	writer := func(p *k3dRawItem) bool {
		r := o.roles[k8sUID(p)]
		return u.managed && (r.Writer || r.Role == "primary")
	}
	up := u.managed && (u.it.Kind == "PerconaPGCluster" || u.it.Kind == "PostgresCluster" || u.it.Metadata.Labels[compLabel] == "database" || u.it.Metadata.Labels[compLabel] == "mysql")
	sort.SliceStable(todo, func(i, j int) bool {
		p, q := todo[i], todo[j]
		if a, b := writer(p), writer(q); a != b {
			return b
		}
		// Seen in the lab: the operators for MySQL and PostgreSQL go up, everything else down.
		if a, b := k8sOrdinal(p.Metadata.Name), k8sOrdinal(q.Metadata.Name); a != b {
			return (a < b) == up
		}
		return p.Metadata.Name < q.Metadata.Name
	})
	sort.SliceStable(done, func(i, j int) bool {
		return k8sMs(done[i].Metadata.CreationTimestamp) < k8sMs(done[j].Metadata.CreationTimestamp)
	})

	op := k8sOperation{Kind: k8sOpUpdate, UID: k8sUID(u.it), Name: u.it.Metadata.Name, Namespace: ns, Since: start, Seen: true,
		UIDs: append([]string(nil), u.uids...), ID: fmt.Sprintf("update/%s/%d", orDefault(u.id, u.uids[0]), start)}
	if start == 0 {
		// No journal: the first pod of the new revision is as near to the start as can be told.
		for _, p := range append(append([]*k3dRawItem{}, done...), cur...) {
			if t := k8sMs(p.Metadata.CreationTimestamp); u.updated(p) && t > 0 && (op.Since == 0 || t < op.Since) {
				op.Since = t
			}
		}
	}

	what := ""
	if from, to := o.imageChange(u, burst, todo); from != "" && to != "" && from != to {
		op.Kind, op.From, op.To = k8sOpVersion, from, to
		a, b := k8sImageWords(from, to)
		what = " from " + a + " to " + b
	}
	name := u.name
	if u.it.Kind == "Deployment" && k8sIsOperator(u.it) {
		name = "The operator " + name
	}
	op.Past = k8sUpdateReason(burst)

	rolling := u.it.Kind == "Deployment"
	step := func(p *k3dRawItem, state, note string) {
		if note == "" && o.roles[k8sUID(p)].Writer {
			note = "takes the writes"
		}
		op.Steps = append(op.Steps, k8sOperationStep{Text: p.Metadata.Name, State: state, UID: k8sUID(p), Note: note})
		op.UIDs = append(op.UIDs, k8sUID(p))
	}
	for _, p := range done {
		step(p, "done", "")
	}
	for _, p := range cur {
		step(p, "now", strings.TrimPrefix(strings.TrimSpace(strings.TrimPrefix(o.podWaits(p), p.Metadata.Name)), "is "))
	}
	held := 0
	for _, p := range todo {
		note := ""
		switch {
		case rolling:
			note = "old, goes when a new one is ready"
		case writer(p):
			note = "takes the writes, so it goes last"
		case u.hold > 0 && k8sOrdinal(p.Metadata.Name) < u.hold:
			held++
			note = "held by the partition"
		}
		step(p, "todo", note)
	}
	ready := len(done) + removed
	total := max(ready+len(cur)+len(todo)+missing, 1)
	if rolling {
		total = u.want
	}
	plan := k8sPlanned{start - 2000, 0, len(o.out)}
	if start == 0 {
		plan.from = 0
	}

	if !running {
		op.Ended = max(ended, start)
		if rolling {
			for _, e := range o.removed(u.it, start, start) {
				op.Ended = max(op.Ended, e.T) // the last of the old ones
			}
		}
		op.Title = name + " was restarted pod by pod"
		if what != "" {
			op.Title = name + " was updated" + what
		}
		op.Step, op.Progress = k8sCount(ready, "pod", "pods")+" done", 100
		plan.to = op.Ended + 20_000 // the operator's word on who is primary comes later
		o.planned[cluster] = append(o.planned[cluster], plan)
		o.add(op)
		return
	}
	o.planned[cluster] = append(o.planned[cluster], plan)

	op.Title = name + " is being restarted pod by pod"
	if what != "" {
		op.Title = name + " is being updated" + what
	}
	op.Progress = 100 * min(ready, total) / total
	op.Step = fmt.Sprintf("pod %d of %d", min(ready+1, total), total)
	if rolling {
		op.Step = fmt.Sprintf("%d of %d new pods ready", min(ready, total), total)
	}
	sort.SliceStable(cur, func(i, j int) bool { return u.updated(cur[i]) && !u.updated(cur[j]) })
	switch {
	case u.stalled != "":
		op.Wait, op.Stuck, op.Failed = "It does not progress: "+strings.TrimSuffix(u.stalled, ".")+".", true, true
		if len(cur) > 0 && u.updated(cur[0]) {
			op.Wait += " " + o.podWaits(cur[0]) + "."
		}
	case len(cur) > 0:
		w := o.podWaits(cur[0])
		if w == "" {
			w = "the operator goes on"
		}
		op.Wait, op.Stuck = "Waiting: "+w+".", k8sStands(w)
		if t := k8sMs(cur[0].Metadata.CreationTimestamp); op.Stuck && t > 0 && o.now-t > 60_000 {
			op.Wait = "Stuck for " + k8sOpSpan(o.now-t) + ": " + w + "."
		}
	case missing > 0:
		op.Wait = "Waiting for the next pod to be created."
	case held > 0 && held == len(todo):
		op.Wait, op.Stuck = fmt.Sprintf("Held by its partition: pods below number %d keep the old version until it is lowered.", u.hold), true
	case u.manual:
		op.Wait, op.Stuck = "Its update strategy is OnDelete: each pod takes the change when somebody deletes it.", true
	case len(todo) > 0:
		op.Wait = "Next is " + todo[0].Metadata.Name + "."
		if !u.managed {
			break
		}
		if b := o.backing[cluster]; b != "" {
			op.Wait, op.Stuck = "The operator restarts "+todo[0].Metadata.Name+" when the backup "+b+" has finished.", true
			break
		}
		for _, p := range todo {
			if !k8sPodReady(p) {
				op.Wait, op.Stuck = "The operator goes on when every pod is ready: "+o.podWaits(p)+".", true
				break
			}
		}
	default:
		op.Wait = orDefault(u.says, "Waiting for the operator to say that it is done.")
	}
	o.add(op)
}

// clusterName is the database cluster a workload belongs to.
func (o *k8sOps) clusterName(it *k3dRawItem) string {
	for _, k := range []string{"cnpg.io/cluster", pgoLabel + "cluster", instLabel} {
		if v := it.Metadata.Labels[k]; v != "" {
			return v
		}
	}
	return o.m.rootOwner(it).Metadata.Name
}

// k8sMainContainers are the containers whose version is the one to name, over a sidecar's.
var k8sMainContainers = []string{"pxc", "mysql", "mongod", "mongos", "database", "postgres", "haproxy", "proxysql", "router", "pgbouncer", "manager"}

func (o *k8sOps) imageChange(u *k8sUpdateSet, burst []k8sSeen, todo []*k3dRawItem) (from, to string) {
	rank := func(c string) int {
		for i, n := range k8sMainContainers {
			if n == c {
				return i
			}
		}
		return len(k8sMainContainers)
	}
	best := math.MaxInt
	for _, c := range burst {
		name := "postgres"
		if m := k8sImageKeyRe.FindStringSubmatch(c.Key); m != nil {
			name = m[1]
		} else if c.Key != "spec.imageName" {
			continue
		}
		r := rank(name)
		if strings.Contains(c.Key, "initContainers") {
			r += 100
		}
		switch {
		case c.From == "" || c.To == "":
		case r < best:
			best, from, to = r, c.From, c.To
		case r == best: // changed again before it was through: the last word counts, and an undo is one
			if to = c.To; from == to {
				from = c.From
			}
		}
	}
	if from != "" || len(todo) == 0 {
		return
	}
	for _, c := range k8sPodSpecOf(todo[0]).Containers {
		want := u.image(c.Name)
		if r := rank(c.Name); want != "" && want != c.Image && r < best && (u.it.Kind != "Cluster" || c.Name == "postgres") {
			best, from, to = r, c.Image, want
		}
	}
	return
}

// k8sImageWords are two images as they differ: by tag when that is all.
func k8sImageWords(from, to string) (string, string) {
	ra, ta := splitImage(from)
	rb, tb := splitImage(to)
	if ra == rb && ta != "" && tb != "" {
		return ta, tb
	}
	short := func(s string) string { return s[strings.LastIndexByte(s, '/')+1:] }
	return short(from), short(to)
}

func k8sIsOperator(it *k3dRawItem) bool {
	name, inst := it.Metadata.Name, it.Metadata.Labels["app.kubernetes.io/name"]
	for _, names := range k8sManagedGroups {
		for _, n := range names {
			if name == n || inst == n || strings.HasSuffix(name, "-"+n) {
				return true
			}
		}
	}
	return false
}

// k8sUpdateReason says what in the template changed, when that is not the image.
func k8sUpdateReason(burst []k8sSeen) string {
	for _, r := range []struct{ has, text string }{
		{".image", ""}, {"spec.imageName", ""}, {"ssl", "To use a new certificate."}, {"tls", "To use a new certificate."},
		{"restartedAt", "Somebody asked for a restart."}, {"configuration-hash", "To use a new configuration."},
		{"config-hash", "To use a new configuration."}, {".resources.", "For new CPU or memory settings."},
		{"affinity", "For new rules of where pods may run."}, {".env[", "For a changed environment variable."}} {
		for _, c := range burst {
			if strings.Contains(c.Key, r.has) && !strings.Contains(c.Key, ".imagePull") {
				return r.text
			}
		}
	}
	return ""
}

// ---------------------------------------------------------------- scale

var k8sInstancesRe = regexp.MustCompile(`^spec\.instances(?:\[.+\]\.replicas)?$`)

// k8sProxySet are the components that stand in front of a database and never take the writes.
var k8sProxySet = map[string]bool{"haproxy": true, "proxysql": true, "router": true, "orchestrator": true, "pgbouncer": true}

// firstFull is when a workload first had every pod ready, whatever their revision; 0 when it was not seen.
func (o *k8sOps) firstFull(uid string) int64 {
	for _, e := range o.by[uid] {
		if c := e.change("Ready"); e.Op == jMod && c != nil {
			var ready, want int
			if n, _ := fmt.Sscanf(c.To, "%d/%d", &ready, &want); n == 2 && want > 0 && ready >= want {
				return e.T
			}
		}
	}
	return 0
}

// firstStart is the time from a StatefulSet's creation until it first had all its pods (0: not
// yet), when the recording saw it created.
func (o *k8sOps) firstStart(it *k3dRawItem) (from, to int64, ok bool) {
	if it.Kind != "StatefulSet" {
		return 0, 0, false
	}
	uid := k8sUID(it)
	to = o.firstFull(uid)
	from = k8sMs(it.Metadata.CreationTimestamp)
	if to == 0 {
		return from, 0, o.starting(it)
	}
	for _, e := range o.by[uid] {
		if e.Op == jAdd {
			return from, to + 20_000, true
		}
	}
	// It was already coming up when the recording began.
	return from, to + 20_000, to-from < 15*60_000
}

// starting says whether a StatefulSet never had all its pods yet. An operator still settling a new
// one changes its template and its number, which is neither an update nor growth.
func (o *k8sOps) starting(it *k3dRawItem) bool {
	// One instance of a PostgreSQL cluster is a set of its own; those are told as one.
	if it.Kind != "StatefulSet" || it.Metadata.Labels[pgoLabel+"instance-set"] != "" {
		return false
	}
	s, st := k8sOpWorkload(it)
	want := 1
	if s.Replicas != nil {
		want = *s.Replicas
	}
	if want == 0 || st.ReadyReplicas >= want {
		return false
	}
	uid := k8sUID(it)
	if o.firstFull(uid) > 0 {
		return false
	}
	known := false // the recording saw it from its first moment
	for _, e := range o.by[uid] {
		known = known || e.Op == jAdd
	}
	return known || o.m.At.Sub(time.UnixMilli(k8sMs(it.Metadata.CreationTimestamp))) < 15*time.Minute
}

func (o *k8sOps) scales() {
	for _, kind := range []string{"StatefulSet", "Deployment"} {
		for _, it := range o.m.ofKind(kind) {
			s, st := k8sOpWorkload(it)
			uid, want := k8sUID(it), 1
			if s.Replicas != nil {
				want = *s.Replicas
			}
			pods := o.podsOf(uid)
			for _, rs := range o.owned[uid] {
				if rs.Kind == "ReplicaSet" {
					pods = append(pods, o.podsOf(k8sUID(rs))...)
				}
			}
			was, since, seen := -1, int64(0), false
			if from, to, ok := o.firstStart(it); ok && !k8sProxySet[it.Metadata.Labels["app.kubernetes.io/component"]] {
				// The writer that comes and goes while a new cluster settles is no failover.
				key := it.Metadata.Namespace + "/" + o.clusterName(it)
				o.planned[key] = append(o.planned[key], k8sPlanned{from, to, -1})
			}
			if o.starting(it) {
				o.scale(it, 0, want, k8sMs(it.Metadata.CreationTimestamp), true, pods, true)
				continue
			}
			if ch := o.changes(uid, k8sKeyIs("spec.replicas")); len(ch) > 0 {
				key := it.Metadata.Namespace + "/" + o.clusterName(it)
				for i, c := range ch[:len(ch)-1] {
					if c.To == "0" { // stopped earlier, and started again
						o.planned[key] = append(o.planned[key], k8sPlanned{c.T - 2000, ch[i+1].T, -1})
					}
				}
				// 5 > 4 > 3 a moment apart is one step down.
				i := len(ch) - 1
				for i > 0 && ch[i].T-ch[i-1].T < 60_000 && ch[i-1].To == ch[i].From && (k8sLess(ch[i-1]) == k8sLess(ch[i])) {
					i--
				}
				since, seen = ch[i].T, true
				if n, err := strconv.Atoi(ch[i].From); err == nil {
					was = n
				}
			} else if kind == "StatefulSet" && it.Metadata.Generation > 1 {
				// Without the change itself: a workload that is not new and has another number than asked for.
				was = st.Replicas
			}
			if was >= 0 {
				o.scale(it, was, want, since, seen, pods, kind == "StatefulSet")
			}
		}
	}
	// The PostgreSQL operators have no StatefulSet that grows: the number is in the custom resource.
	for _, kind := range []string{"Cluster", "PerconaPGCluster", "PostgresCluster"} {
		for _, it := range o.m.ofKind(kind) {
			if g := k8sGroupOf(it); g == "upstream.pgv2.percona.com" || kind == "Cluster" && g != "postgresql.cnpg.io" {
				continue
			}
			ch := o.changes(k8sUID(it), k8sInstancesRe.MatchString)
			if len(ch) == 0 {
				continue
			}
			c := ch[len(ch)-1]
			was, err1 := strconv.Atoi(c.From)
			want, err2 := strconv.Atoi(c.To)
			if err1 != nil || err2 != nil {
				continue
			}
			set := ""
			if i := strings.IndexByte(c.Key, '['); i > 0 {
				set = c.Key[i+1 : strings.IndexByte(c.Key, ']')]
			}
			var pods []*k3dRawItem
			for _, p := range o.pods {
				if d, ok := k8sDBPodOf(p); ok && d.kind == "pg" && d.cluster == it.Metadata.Name && p.Metadata.Namespace == it.Metadata.Namespace &&
					(set == "" || p.Metadata.Labels[pgoLabel+"instance-set"] == set) {
					pods = append(pods, p)
				}
			}
			o.scale(it, was, want, c.T, true, pods, false)
		}
	}
}

func k8sLess(c k8sSeen) bool {
	a, _ := strconv.Atoi(c.From)
	b, _ := strconv.Atoi(c.To)
	return b < a
}

func (o *k8sOps) scale(it *k3dRawItem, was, want int, since int64, seenIt bool, pods []*k3dRawItem, set bool) {
	uid := k8sUID(it)
	op := k8sOperation{Kind: k8sOpScale, UID: uid, Name: it.Metadata.Name, Namespace: it.Metadata.Namespace, Since: since, Seen: seenIt}
	if was == want {
		return
	}
	cluster := it.Metadata.Namespace + "/" + o.clusterName(it)
	// A restore stops and starts the cluster; that is its own operation. PostgreSQL's comes back
	// after the restore says it is done.
	if r, ok := o.restoring[cluster]; ok && since >= r[0]-60_000 && (r[1] == 0 || since <= r[1]+120_000) {
		return
	}
	if want == 0 {
		o.planned[cluster] = append(o.planned[cluster], k8sPlanned{since - 2000, 0, -1})
	} else if was == 0 {
		o.planned[cluster] = append(o.planned[cluster], k8sPlanned{0, since, -1})
	}
	first := o.starting(it)
	if first {
		op.Kind = k8sOpStart
	}
	op.ID = fmt.Sprintf("%s/%s/%d", op.Kind, uid, op.Since)
	op.From, op.To = strconv.Itoa(was), strconv.Itoa(want)

	sort.Slice(pods, func(i, j int) bool {
		a, b := k8sOrdinal(pods[i].Metadata.Name), k8sOrdinal(pods[j].Metadata.Name)
		if a != b {
			return a < b
		}
		return pods[i].Metadata.Name < pods[j].Metadata.Name
	})
	live := 0
	for _, p := range pods {
		op.UIDs = append(op.UIDs, k8sUID(p))
		if p.Metadata.DeletionTimestamp == "" {
			live++
		}
	}
	var last int64
	finished := false
	reached := func(p *k3dRawItem) int64 {
		_, at := o.firstReady(p.Metadata.Namespace, p.Metadata.Name, op.Since)
		return at
	}
	if want > was {
		op.Title = fmt.Sprintf("%s grows from %d to %d", it.Metadata.Name, was, want)
		if first {
			op.Title = it.Metadata.Name + " starts for the first time"
		}
		done, wait := 0, ""
		full, _ := o.fullAt(uid, op.Since, false)
		seen := map[int]bool{}
		for _, p := range pods {
			n := k8sOrdinal(p.Metadata.Name)
			if set && n < was || !set && k8sMs(p.Metadata.CreationTimestamp) < op.Since-1000 {
				continue
			}
			if full > 0 && k8sMs(p.Metadata.CreationTimestamp) > full {
				continue // made after it had grown: the replacement of another
			}
			seen[n] = true
			step := k8sOperationStep{Text: p.Metadata.Name, UID: k8sUID(p), State: "done", Note: o.claimNote(p)}
			if at := reached(p); at > 0 { // whatever happened to it since
				done++
				last = max(last, at)
			} else {
				step.State = "now"
				wait = orDefault(wait, o.podWaits(p))
			}
			op.Steps = append(op.Steps, step)
		}
		for n := was; set && n < want && full == 0; n++ {
			if !seen[n] {
				op.Steps = append(op.Steps, k8sOperationStep{Text: fmt.Sprintf("%s-%d", it.Metadata.Name, n), State: "todo", Note: "not created yet"})
			}
		}
		add := want - was
		if full > 0 && op.Seen && done < add {
			// One of them went since: it had grown before that.
			done, wait, last = add, "", full
			for i := range op.Steps {
				op.Steps[i].State = "done"
			}
		} else if done >= add {
			wait = ""
		}
		op.Progress, op.Step = 100*done/add, fmt.Sprintf("%d of %d new pods ready", min(done, add), add)
		switch {
		case wait != "":
			op.Wait, op.Stuck = "Waiting: "+wait+".", k8sStands(wait)
		case done < add:
			op.Wait = "Waiting for the next pod to be created."
		default:
			finished = true
		}
	} else {
		op.Title = fmt.Sprintf("%s shrinks from %d to %d", it.Metadata.Name, was, want)
		if want == 0 {
			op.Title = it.Metadata.Name + " is being stopped"
		}
		less := was - want
		if set {
			by := map[int]*k3dRawItem{}
			for _, p := range pods {
				by[k8sOrdinal(p.Metadata.Name)] = p
			}
			for n := was - 1; n >= want; n-- {
				step := k8sOperationStep{Text: fmt.Sprintf("%s-%d", it.Metadata.Name, n), State: "done", Note: "removed"}
				if p := by[n]; p != nil {
					step.UID, step.State, step.Note = k8sUID(p), "todo", ""
					if p.Metadata.DeletionTimestamp != "" {
						step.State, step.Note = "now", "stopping"
					}
				}
				op.Steps = append(op.Steps, step)
			}
		}
		var went []*k8sEntry
		if op.Seen {
			for _, e := range o.removed(it, op.Since, 0) {
				if !set || k8sOrdinal(e.Name) >= want { // the others are restarted meanwhile
					went = append(went, e)
				}
			}
		}
		gone := max(0, less-max(0, len(pods)-want))
		if len(went) >= less {
			gone = less
		}
		op.Progress, op.Step = 100*gone/less, fmt.Sprintf("%d of %d pods removed", gone, less)
		if finished = gone >= less; !finished {
			op.Wait = "Waiting for " + k8sCount(less-gone, "pod", "pods") + " to stop."
		}
		if len(went) > 0 {
			last = went[min(len(went), less)-1].T
		}
	}
	if finished {
		if !op.Seen {
			return
		}
		op.Ended, op.Progress = max(last, op.Since), 100
		op.Title = strings.NewReplacer(" grows ", " grew ", " shrinks ", " shrank ", " is being ", " was ").Replace(op.Title)
	}
	o.add(op)
}

// claimNote says how the claims of a new pod stand.
func (o *k8sOps) claimNote(p *k3dRawItem) string {
	bound, n := 0, 0
	for _, v := range k8sPodSpecOf(p).Volumes {
		if v.PersistentVolumeClaim == nil {
			continue
		}
		n++
		if k8sClaimPhase(o.m.find("PersistentVolumeClaim", p.Metadata.Namespace, v.PersistentVolumeClaim.ClaimName)) == "Bound" {
			bound++
		}
	}
	switch {
	case n == 0:
		return ""
	case bound == n:
		return plural(n, "claim bound", "claims bound")
	}
	return plural(n, "claim not bound yet", fmt.Sprintf("%d of %d claims bound", bound, n))
}

// ---------------------------------------------------------------- backup and restore

// k8sRun is a backup or restore resource, whichever operator it belongs to.
type k8sRun struct {
	it             *k3dRawItem
	cluster, state string
	storage, err   string
	start, end     int64
	done, failed   bool
}

func k8sRunOf(it *k3dRawItem) k8sRun {
	var s struct {
		ClusterName, PXCCluster, PGCluster, StorageName, RepoName string
		Cluster                                                   struct{ Name string }
	}
	var st struct {
		State, Phase, Error, Comments, StateDescription string
		StorageName, Start, StartedAt                   string
		Completed, CompletedAt, StoppedAt               string
	}
	json.Unmarshal(it.Spec, &s)
	json.Unmarshal(it.Status, &st)
	r := k8sRun{it: it, cluster: firstNonEmpty(s.ClusterName, s.PXCCluster, s.PGCluster, s.Cluster.Name), state: firstNonEmpty(st.State, st.Phase),
		storage: firstNonEmpty(st.StorageName, s.StorageName, s.RepoName), err: firstNonEmpty(st.Error, st.StateDescription, st.Comments),
		start: k8sMs(firstNonEmpty(st.Start, st.StartedAt)), end: k8sMs(firstNonEmpty(st.Completed, st.CompletedAt, st.StoppedAt))}
	if r.start == 0 {
		r.start = k8sMs(it.Metadata.CreationTimestamp)
	}
	switch strings.ToLower(r.state) {
	case "succeeded", "ready", "completed", "complete":
		r.done = true
	case "rejected":
		r.failed = true
	default:
		r.failed = backupFailed(r.state)
	}
	return r
}

// runs lists the resources of one sort. OpenEverest's own are left out where they stand for an
// operator's.
func (o *k8sOps) runs(suffix string) (out []k8sRun) {
	seen := map[string]bool{}
	for pass := range 2 {
		for i := range o.m.Items {
			it := &o.m.Items[i]
			if !strings.HasSuffix(it.Kind, suffix) || k8sGroupOf(it) == "" || strings.HasPrefix(it.Kind, "Scheduled") {
				continue
			}
			everest := k8sGroupOf(it) == "everest.percona.com"
			key := it.Metadata.Namespace + "/" + it.Metadata.Name
			if everest != (pass == 1) || everest && seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, k8sRunOf(it))
		}
	}
	return
}

// jobFor is the Job that does the work of a backup or restore, nil for none yet.
func (o *k8sOps) jobFor(run *k3dRawItem) *k3dRawItem {
	uid := k8sUID(run)
	for _, it := range o.owned[uid] {
		if it.Kind == "Job" {
			return it
		}
	}
	var st struct{ JobName string }
	json.Unmarshal(run.Status, &st)
	if st.JobName != "" {
		if j := o.m.find("Job", run.Metadata.Namespace, st.JobName); j != nil {
			return j
		}
	}
	for _, e := range o.m.graph() {
		if e.Type == edgeMadeBy && e.To == uid {
			return o.m.item(e.From)
		}
	}
	return nil
}

func k8sJobEnd(j *k3dRawItem) (done, failed bool, at int64) {
	var st struct {
		CompletionTime string
		Conditions     []struct{ Type, Status, LastTransitionTime string }
	}
	json.Unmarshal(j.Status, &st)
	for _, c := range st.Conditions {
		if c.Status == "True" && (c.Type == "Complete" || c.Type == "Failed") {
			return c.Type == "Complete", c.Type == "Failed", max(k8sMs(st.CompletionTime), k8sMs(c.LastTransitionTime))
		}
	}
	return false, false, 0
}

// doneAt is when a run ended: what its status says, or when the journal saw its final state.
func (o *k8sOps) doneAt(r k8sRun) int64 {
	if r.end > 0 {
		return r.end
	}
	for _, c := range o.changes(k8sUID(r.it), k8sKeyIs("State", "Phase", "Status")) {
		if strings.EqualFold(c.To, r.state) {
			return c.T
		}
	}
	if j := o.jobFor(r.it); j != nil {
		if _, _, at := k8sJobEnd(j); at > 0 {
			return at
		}
	}
	return max(r.start, 1)
}

// finish closes a run's operation: every step done, or the one it failed in marked so.
func (op *k8sOperation) finish(at int64, failed bool, step int, why string) {
	op.Ended, op.Wait, op.Stuck, op.Progress = max(at, 1), "", false, 100
	for i := range op.Steps {
		op.Steps[i].State = "done"
	}
	if failed {
		op.Failed, op.Wait = true, k8sSentence(why)
		op.Steps = append(op.Steps[:min(step, len(op.Steps)-1)], k8sOperationStep{Text: "Failed", State: "failed", UID: op.UID})
	}
}

func (o *k8sOps) backups() {
	runs := o.runs("Backup")
	claimed, unstarted := map[string]bool{}, map[string]bool{} // unstarted: namespaces with a backup that has no Job yet
	for _, r := range runs {
		uid, name := k8sUID(r.it), r.it.Metadata.Name
		job := o.jobFor(r.it)
		if job != nil {
			claimed[k8sUID(job)] = true
		} else if !r.done && !r.failed {
			unstarted[r.it.Metadata.Namespace] = true
		}
		op := k8sOperation{Kind: k8sOpBackup, UID: uid, Name: name, Namespace: r.it.Metadata.Namespace, Since: r.start, Seen: true,
			ID: "backup/" + uid, Title: "Backup " + name + " is running"}
		// Earlier runs of the same cluster, to say how long this one may take.
		usual, n := int64(0), 0
		for _, q := range runs {
			if q.done && q.cluster == r.cluster && q.it.Kind == r.it.Kind && q.it.Metadata.Namespace == r.it.Metadata.Namespace && q.start < r.start {
				if d := o.doneAt(q) - q.start; d > 1000 {
					usual += d
					n++
				}
			}
		}
		if n > 0 {
			usual /= int64(n)
			op.Past = plural(n, "The earlier run took ", "Earlier runs took ") + k8sOpSpan(usual) + "."
		}
		dest := "Copying the data"
		if r.storage != "" {
			dest += " to " + r.storage
		}
		at := 0
		if job != nil {
			op.UIDs = append(op.UIDs, k8sUID(job))
			at = 1
			for _, p := range o.podsOf(k8sUID(job)) {
				op.UIDs = append(op.UIDs, k8sUID(p))
				if ph := k8sPodStatusOf(p).Phase; ph == "Running" || ph == "Succeeded" {
					at = 2
				} else if w := o.podWaits(p); w != "" && !k8sPodDone(p) {
					op.Wait, op.Stuck = "Waiting: "+w+".", k8sStands(w)
				}
			}
			op.Steps = k8sStepList(at, "Job created", "Pod running", dest, "Completed")
		} else {
			if s := strings.ToLower(r.state); s == "running" || s == "started" {
				at = 1
			}
			op.Steps = k8sStepList(at, "Asked for", dest, "Completed")
			if at == 0 {
				op.Wait = "The operator has not started it yet."
				// It says nothing when it refuses; the cluster's own state is the usual reason.
				if cr := o.crOf(r); cr != "" && r.state == "" && o.now-r.start > 30_000 {
					op.Wait, op.Stuck = "The operator has not started it. The cluster is "+cr+", and a backup waits until it is ready.", true
				}
			}
		}
		if op.Wait == "" {
			op.Wait = dest + "."
		}
		if job != nil && k8sSuspended(job) {
			op.Wait, op.Stuck = "It is suspended until the cluster is ready again.", true
		}
		if r.done || r.failed {
			op.finish(o.doneAt(r), r.failed, at, r.err)
			op.Title = "Backup " + name + map[bool]string{true: " failed", false: " finished"}[r.failed]
		} else {
			o.backing[r.it.Metadata.Namespace+"/"+r.cluster] = name
			op.Progress = 100 * at / len(op.Steps)
			if usual > 0 {
				op.Progress = int(min(95, 100*(o.now-r.start)/usual))
			}
		}
		op.Step = k8sStepWords(op)
		o.add(op)
	}
	// A backup Job with no resource behind it: the first backup of the PostgreSQL operators, a
	// CronJob somebody wrote.
	for _, j := range o.m.ofKind("Job") {
		uid, name := k8sUID(j), j.Metadata.Name
		owner, _, _ := k8sOwnerOf(j)
		if claimed[uid] || !k8sBackupJob(j) || strings.HasSuffix(owner, "Restore") || strings.HasSuffix(owner, "Backup") {
			continue
		}
		if owner == "" && unstarted[j.Metadata.Namespace] && o.now-k8sMs(j.Metadata.CreationTimestamp) < 10_000 {
			continue // most likely that backup's: the operator says so a moment later
		}
		op := k8sOperation{Kind: k8sOpBackup, UID: uid, Name: name, Namespace: j.Metadata.Namespace, ID: "backup/" + uid,
			Since: k8sMs(j.Metadata.CreationTimestamp), Title: "Backup job " + name + " is running", Wait: "Copying the data.", Seen: true}
		dest := "Copying the data"
		if repo := j.Metadata.Labels[pgoLabel+"pgbackrest-repo"]; repo != "" {
			dest += " to " + repo
			op.Wait = dest + "."
		}
		at := 1
		for _, p := range o.podsOf(uid) {
			op.UIDs = append(op.UIDs, k8sUID(p))
			if ph := k8sPodStatusOf(p).Phase; ph == "Running" || ph == "Succeeded" {
				at = 2
			} else if w := o.podWaits(p); w != "" && at == 1 && !k8sPodDone(p) {
				op.Wait, op.Stuck = "Waiting: "+w+".", k8sStands(w)
			}
		}
		op.Steps, op.Progress = k8sStepList(at, "Job created", "Pod running", dest, "Completed"), 25*at
		if done, failed, end := k8sJobEnd(j); done || failed {
			op.finish(end, failed, at, "")
			op.Title = "Backup job " + name + map[bool]string{true: " failed", false: " finished"}[failed]
		}
		op.Step = k8sStepWords(op)
		o.add(op)
	}
}

// crOf is the state of the cluster a backup is for, "" when it is ready or unknown.
func (o *k8sOps) crOf(r k8sRun) string {
	for _, kinds := range k8sCRNames {
		for _, k := range kinds {
			if cr := o.m.find(k, r.it.Metadata.Namespace, r.cluster); cr != nil {
				var st struct{ State string }
				json.Unmarshal(cr.Status, &st)
				if st.State != "ready" {
					return st.State
				}
			}
		}
	}
	return ""
}

func k8sSuspended(job *k3dRawItem) bool {
	var s struct{ Suspend bool }
	json.Unmarshal(job.Spec, &s)
	return s.Suspend
}

func k8sBackupJob(j *k3dRawItem) bool {
	for k := range j.Metadata.Labels {
		if strings.Contains(k, "pgbackrest-backup") {
			return true
		}
	}
	n := strings.ToLower(j.Metadata.Name)
	return (strings.HasPrefix(n, "xb-") || strings.Contains(n, "backup")) && !strings.Contains(n, "restore") && !strings.Contains(n, "delete")
}

// k8sStepList marks a fixed list of steps: those before at are done, at is now.
func k8sStepList(at int, texts ...string) []k8sOperationStep {
	out := make([]k8sOperationStep, len(texts))
	for i, t := range texts {
		out[i] = k8sOperationStep{Text: t, State: "todo"}
		if i < at {
			out[i].State = "done"
		} else if i == at {
			out[i].State = "now"
		}
	}
	return out
}

func k8sStepWords(op k8sOperation) string {
	if op.Failed {
		return "failed"
	}
	if op.Ended > 0 {
		return "done"
	}
	for i, s := range op.Steps {
		if s.State == "now" {
			return fmt.Sprintf("step %d of %d", i+1, len(op.Steps))
		}
	}
	return ""
}

func k8sSentence(s string) string {
	if s = strings.TrimSpace(s); s == "" {
		return ""
	}
	return strings.TrimSuffix(k8sUpper(truncate(s, 240)), ".") + "."
}

func (o *k8sOps) restores() {
	for _, r := range o.runs("Restore") {
		uid, name := k8sUID(r.it), r.it.Metadata.Name
		into := orDefault(r.cluster, "the cluster")
		op := k8sOperation{Kind: k8sOpRestore, UID: uid, Name: name, Namespace: r.it.Metadata.Namespace, Since: r.start, Seen: true, ID: "restore/" + uid,
			Title: k8sUpper(into) + " is being restored (" + name + ")"}
		if r.cluster != "" {
			op.Title = into + " is being restored (" + name + ")"
		}
		steps := []string{"Cluster paused", "Pods stopped", "Restore job", "Cluster started again"}
		waits := []string{"The operator has not started it yet.", "Waiting for the cluster's pods to stop.", "Copying the backup back.", "Waiting for the cluster to be ready."}
		job := o.jobFor(r.it)
		state, at := strings.ToLower(r.state), 0
		if strings.HasPrefix(r.it.Kind, "PerconaServerMongoDB") {
			// The backup agents in the members do it: no job, and a logical one stops nothing.
			steps = []string{"Asked for", "Copying the backup back", "Completed"}
			waits = []string{"The operator has not started it yet.", "Copying the backup back."}
			if state == "running" {
				state, at = "", 1
			} else {
				state = ""
			}
		}
		switch {
		case strings.Contains(state, "start") && strings.Contains(state, "cluster"):
			at = 3
		case strings.Contains(state, "stopping"):
			at = 1
		case strings.Contains(state, "restoring"), strings.Contains(state, "running"), strings.Contains(state, "prepar"), strings.Contains(state, "point"), job != nil:
			at = 2
		}
		if job != nil {
			op.UIDs = append(op.UIDs, k8sUID(job))
			for _, p := range o.podsOf(k8sUID(job)) {
				op.UIDs = append(op.UIDs, k8sUID(p))
				if k8sPodStatusOf(p).Phase == "Running" || k8sPodDone(p) {
					continue
				}
				if w := o.podWaits(p); w != "" && at == 2 {
					op.Wait, op.Stuck = "Waiting: "+w+".", k8sStands(w)
				}
			}
			if done, _, _ := k8sJobEnd(job); done && at == 2 && (state == "running" || state == "restoring") && !strings.HasPrefix(r.it.Kind, "PerconaXtraDB") {
				at = 3
			}
		}
		op.Steps, op.Progress = k8sStepList(at, steps...), 100*at/len(steps)
		if op.Wait == "" {
			op.Wait = waits[at]
			if strings.Contains(state, "prepar") {
				op.Wait = "Preparing the restored data."
			}
		}
		if r.done || r.failed {
			op.finish(o.doneAt(r), r.failed, at, r.err)
			op.Title = strings.Replace(op.Title, " is being ", " was ", 1)
			if r.failed {
				op.Title = "The restore " + name + " of " + into + " failed"
			}
		}
		op.Step = k8sStepWords(op)
		o.addRestore(op, r.it.Metadata.Namespace+"/"+r.cluster)
	}
	for _, it := range o.m.ofKind("PostgresCluster") {
		if k8sGroupOf(it) == "postgres-operator.crunchydata.com" {
			o.pgoRestore(it)
		}
	}
	for _, it := range o.m.ofKind("Cluster") {
		if k8sGroupOf(it) == "postgresql.cnpg.io" {
			o.cnpgRestore(it)
		}
	}
}

// addRestore lists a restore and keeps what the cluster does for it out of the other operations.
func (o *k8sOps) addRestore(op k8sOperation, cluster string) {
	if r, ok := o.restoring[cluster]; !ok || op.Since > r[0] {
		o.restoring[cluster] = [2]int64{op.Since, op.Ended}
	}
	p := k8sPlanned{op.Since - 5000, 0, len(o.out)}
	if op.Ended > 0 {
		p.to = op.Ended + 60_000
	}
	o.planned[cluster] = append(o.planned[cluster], p)
	o.add(op)
}

// pgoRestore is a restore of Crunchy's operator, which has no resource for one: the cluster's
// status says it.
func (o *k8sOps) pgoRestore(it *k3dRawItem) {
	var st struct {
		PGBackRest struct {
			Restore struct {
				ID                        string
				Active, Succeeded, Failed int
				Finished                  bool
				StartTime, CompletionTime string
			}
		}
		Conditions []struct{ Type, Status, Message, LastTransitionTime string }
	}
	json.Unmarshal(it.Status, &st)
	r, name := st.PGBackRest.Restore, it.Metadata.Name
	if r.ID == "" {
		return
	}
	uid := k8sUID(it)
	op := k8sOperation{Kind: k8sOpRestore, UID: uid, Name: name, Namespace: it.Metadata.Namespace, Since: k8sMs(r.StartTime), Seen: true, ID: "restore/" + uid + "/" + r.ID,
		Title: name + " is being restored (" + r.ID + ")"}
	at := 0
	if r.Active > 0 {
		at = 2
	}
	for _, c := range st.Conditions {
		if c.Type == "PGBackRestoreProgressing" && c.Status == "True" {
			op.Past = k8sSentence(c.Message)
			if t := k8sMs(c.LastTransitionTime); t > 0 && (op.Since == 0 || t < op.Since) {
				op.Since = t
			}
			if at == 0 {
				at = 1
			}
		}
	}
	if op.Since == 0 {
		return
	}
	op.Steps, op.Progress = k8sStepList(at, "Asked for", "Pods stopped", "Restore job", "Cluster started again"), 25*at
	op.Wait = []string{"The operator has not started it yet.", "Waiting for the cluster's pods to stop.", "Copying the backup back."}[at]
	if r.Finished {
		op.finish(k8sMs(r.CompletionTime), r.Failed > 0 && r.Succeeded == 0, 2, "the restore job failed")
		op.Title, op.Past = strings.Replace(op.Title, " is being ", " was ", 1), ""
		if op.Failed {
			op.Title = "The restore " + r.ID + " of " + name + " failed"
		}
	}
	op.Step = k8sStepWords(op)
	o.addRestore(op, it.Metadata.Namespace+"/"+name)
}

// cnpgRestore is a CloudNativePG cluster made from a backup: there a restore is a new cluster.
func (o *k8sOps) cnpgRestore(it *k3dRawItem) {
	var s struct {
		Bootstrap struct {
			Recovery *struct {
				Backup struct{ Name string }
				Source string
			}
		}
	}
	var st struct{ Phase, PhaseReason, CurrentPrimary string }
	json.Unmarshal(it.Spec, &s)
	json.Unmarshal(it.Status, &st)
	if s.Bootstrap.Recovery == nil {
		return
	}
	uid, name, since := k8sUID(it), it.Metadata.Name, k8sMs(it.Metadata.CreationTimestamp)
	from := orDefault(s.Bootstrap.Recovery.Backup.Name, s.Bootstrap.Recovery.Source)
	op := k8sOperation{Kind: k8sOpRestore, UID: uid, Name: name, Namespace: it.Metadata.Namespace, Since: since, Seen: true, ID: "restore/" + uid,
		Title: name + " is being restored from " + orDefault(from, "a backup")}
	at := 0
	for _, p := range o.podsOf(uid) {
		op.UIDs = append(op.UIDs, k8sUID(p))
		at = 1
	}
	for _, j := range o.owned[uid] {
		if j.Kind == "Job" {
			op.UIDs = append(op.UIDs, k8sUID(j))
			at = max(at, 1)
			if done, _, _ := k8sJobEnd(j); done {
				at = 2
			}
		}
	}
	if st.CurrentPrimary != "" {
		at = 2
	}
	op.Steps, op.Progress = k8sStepList(at, "New cluster made", "Copying the backup back", "Database started"), 100*at/3
	op.Wait = []string{"The operator has not started it yet.", "Copying the backup back.", "Waiting for the cluster to be ready."}[at]
	switch {
	case strings.Contains(st.Phase, "unrecoverable"):
		end := since
		for _, c := range o.changes(uid, k8sKeyIs("Phase")) {
			if c.To == st.Phase {
				end = c.T
			}
		}
		op.finish(end, true, at, orDefault(st.PhaseReason, st.Phase))
		op.Title = "The restore of " + name + " from " + orDefault(from, "a backup") + " failed"
	case strings.HasPrefix(st.Phase, "Cluster in healthy") || at == 2:
		end := int64(0)
		for _, c := range o.changes(uid, k8sKeyIs("Phase")) {
			if end == 0 && strings.HasPrefix(c.To, "Cluster in healthy") {
				end = c.T
			}
		}
		if end == 0 && strings.HasPrefix(st.Phase, "Cluster in healthy") {
			return // it was restored before anything known
		}
		if end > 0 {
			op.finish(end, false, 0, "")
			op.Title = strings.Replace(op.Title, " is being ", " was ", 1)
		}
	}
	op.Step = k8sStepWords(op)
	o.add(op)
}

// ---------------------------------------------------------------- failover

func (o *k8sOps) failovers() {
	var all []*k8sOperation
	for i := range o.m.Items {
		it := &o.m.Items[i]
		uid := k8sUID(it)
		open := map[string]*k8sOperation{} // by the change's key: one writer per replica set
		blank := func(c k8sSeen) *k8sOperation {
			op := &k8sOperation{Kind: k8sOpFailover, UID: uid, Name: it.Metadata.Name, Namespace: it.Metadata.Namespace, Since: c.T, Seen: true, From: c.From,
				ID: fmt.Sprintf("failover/%s/%s/%d", uid, c.Key, c.T)}
			all = append(all, op)
			return op
		}
		for _, c := range o.writerMoves(it) {
			who := it.Metadata.Name
			if set, ok := strings.CutPrefix(c.Key, "Writer of "); ok {
				who += " " + set
			}
			op := open[c.Key]
			switch {
			case c.To == k8sNoWriter:
				op = blank(c)
				op.Title = "No member of " + who + " takes writes"
				op.GapMs = max(0, o.now-c.T)
				op.Wait, op.Stuck, op.Step = "Writes have had nowhere to go for "+k8sOpSpan(op.GapMs)+".", true, "no writer"
				op.Steps = []k8sOperationStep{{Text: c.From + " took the writes", State: "done"}, {Text: "A new writer", State: "now"}}
				open[c.Key] = op
				continue
			case op == nil && c.From == k8sNoWriter:
				continue // the cluster's first writer: it came up
			case op == nil:
				op = blank(c)
				op.Wait = "No moment without a writer was seen."
			default:
				op.GapMs = c.T - op.Since
				op.Wait = "Writes had nowhere to go for " + k8sOpSpan(op.GapMs) + "."
				if op.GapMs < 1000 {
					op.Wait = "Writes had nowhere to go for less than a second."
				}
			}
			delete(open, c.Key)
			op.To, op.Ended, op.Stuck, op.Progress, op.Step = c.To, c.T, false, 100, "done"
			op.Title = fmt.Sprintf("The writer of %s moved from %s to %s", who, op.From, c.To)
			if op.From == c.To {
				op.Title = c.To + " takes the writes of " + who + " again"
			} else if prev := all[max(0, len(all)-2)]; prev != op && prev.UID == uid && prev.From == op.To && prev.To == op.From {
				op.Title = fmt.Sprintf("The writer of %s moved back from %s to %s", who, op.From, c.To)
			}
			op.Steps = []k8sOperationStep{{Text: op.From + " took the writes", State: "done"}, {Text: c.To + " takes the writes", State: "done"}}
		}
		busy := false
		for _, p := range o.planned[it.Metadata.Namespace+"/"+it.Metadata.Name] {
			busy = busy || p.to == 0 || p.to >= o.now
		}
		if len(open) == 0 && !busy {
			if op := o.cnpgSwitch(it); op != nil {
				all = append(all, op)
			}
		}
	}
	for _, op := range all {
		for uid, r := range o.roles {
			if r.Cluster != op.UID || r.Pod != op.From && r.Pod != op.To {
				continue
			}
			op.UIDs = append(op.UIDs, uid)
			for i := range op.Steps {
				if strings.HasPrefix(op.Steps[i].Text, r.Pod+" ") {
					op.Steps[i].UID = uid
				}
			}
		}
		sort.Strings(op.UIDs)
		o.add(*op)
	}
}

// writerMoves are the changes of a cluster's writer that nobody planned. One inside a rolling update,
// a restore or a stop belongs to that, and is said there.
func (o *k8sOps) writerMoves(it *k3dRawItem) (out []k8sSeen) {
	ch := o.changes(k8sUID(it), k8sKeyUnder("Writer"))
	if len(ch) == 0 {
		return nil
	}
	plans := o.planned[it.Metadata.Namespace+"/"+it.Metadata.Name]
	type move struct {
		op            int
		from, to, via string // via: who took them in between
		gone, gap     int64  // gone: since when nobody takes them, 0 when somebody does
		until         int64  // the end of the plan it is in, 0: still going
		left          k8sSeen
	}
	var moves []*move
	open := map[string]*move{} // by the change's key: the one whose writer is away
	for i := 0; i < len(ch); i++ {
		c := ch[i]
		plan := (*k8sPlanned)(nil)
		for k := range plans {
			if p := &plans[k]; c.T >= p.from && (p.to == 0 || c.T <= p.to) {
				plan = p
				if p.op >= 0 {
					break
				}
			}
		}
		away := open[c.Key]
		if plan == nil && away != nil && c.From == k8sNoWriter {
			delete(open, c.Key)
			if o.out[away.op].Kind == k8sOpRestore {
				// The database starts after the restore said it was done.
				away.gap, away.gone, away.to = away.gap+c.T-away.gone, 0, c.To
				continue
			}
			// It went at the end of the update and stayed away: more than the update's own switch.
			away.gone = 0
			out = append(out, away.left, c)
			continue
		}
		if plan == nil {
			// The pod is back under its name before the operator looked again: still away, then moved.
			if c.From == k8sNoWriter && i+1 < len(ch) && ch[i+1].From == c.To && ch[i+1].To != k8sNoWriter && ch[i+1].T-c.T < 10_000 && len(out) > 0 && out[len(out)-1].To == k8sNoWriter {
				ch[i+1].From = k8sNoWriter
				continue
			}
			out = append(out, c)
			continue
		}
		if plan.op < 0 {
			continue
		}
		var m *move
		for _, x := range moves {
			if x.op == plan.op && x.left.Key == c.Key {
				m = x
			}
		}
		if m == nil {
			m = &move{op: plan.op, from: c.From, left: c}
			moves = append(moves, m)
		}
		m.until = plan.to
		if c.To == k8sNoWriter {
			m.gone, m.left, open[c.Key] = c.T, c, m
			continue
		}
		if m.gone > 0 {
			m.gap, m.gone = m.gap+c.T-m.gone, 0
			delete(open, c.Key)
		}
		if m.to != "" && m.to != c.To {
			m.via = m.to
		}
		m.to = c.To
	}
	for _, m := range moves {
		op := &o.out[m.op]
		if m.gone > 0 && m.until > 0 && o.now > m.until && op.Kind != k8sOpRestore {
			out = append(out, m.left)
			m.gone = 0
		}
		step := k8sOperationStep{State: "done"}
		away := m.gap
		switch {
		case m.gone > 0:
			away += o.now - m.gone
			step.Text, step.State, step.Note = "No member takes writes", "now", "for "+k8sOpSpan(away)
		case m.to == "" || m.from == k8sNoWriter:
			continue
		case m.from == m.to && m.via != "":
			step.Text = m.via + " took the writes while " + m.to + " was away"
		case m.from == m.to:
			step.Text = m.to + " takes the writes again"
		default:
			step.Text = "The writes moved from " + m.from + " to " + m.to
		}
		say := step.Text + "."
		if m.gone > 0 {
			say = "No member takes writes, " + step.Note + " now."
		} else if away >= 1000 {
			step.Note = "nowhere to go for " + k8sOpSpan(away)
			say = step.Text + ", and had " + step.Note + "."
			if m.from == m.to && m.via == "" {
				say = step.Text + " after " + k8sOpSpan(away) + "."
			}
		}
		op.GapMs = max(op.GapMs, away)
		op.Past = strings.TrimSpace(op.Past + " " + say)
		// It stands after what was done until now.
		at := len(op.Steps)
		for i := range op.Steps {
			if op.Steps[i].State != "done" {
				at = i
				break
			}
		}
		op.Steps = slices.Insert(op.Steps, at, step)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].T < out[j].T })
	return out
}

// cnpgSwitch is a change of primary CloudNativePG says it is making: the target is not the current one.
func (o *k8sOps) cnpgSwitch(it *k3dRawItem) *k8sOperation {
	if it.Kind != "Cluster" || k8sGroupOf(it) != "postgresql.cnpg.io" {
		return nil
	}
	var st struct{ CurrentPrimary, TargetPrimary, TargetPrimaryTimestamp string }
	json.Unmarshal(it.Status, &st)
	if st.CurrentPrimary == "" || st.TargetPrimary == "" || st.CurrentPrimary == st.TargetPrimary {
		return nil
	}
	at := k8sMs(st.TargetPrimaryTimestamp)
	op := &k8sOperation{Kind: k8sOpFailover, UID: k8sUID(it), Name: it.Metadata.Name, Namespace: it.Metadata.Namespace, Since: at, Seen: true,
		ID: fmt.Sprintf("failover/%s/%d", k8sUID(it), at), From: st.CurrentPrimary, To: st.TargetPrimary, Step: "step 2 of 2", Progress: 50}
	if st.TargetPrimary == "pending" {
		op.To = ""
		op.Title, op.Wait = "The writer of "+it.Metadata.Name+" moves away from "+st.CurrentPrimary, "The operator has not chosen the next primary yet."
		op.Steps = k8sStepList(1, st.CurrentPrimary+" gives up the writes", "A new writer")
		return op
	}
	op.Title = fmt.Sprintf("The writer of %s moves from %s to %s", it.Metadata.Name, st.CurrentPrimary, st.TargetPrimary)
	op.Wait = "Waiting for " + st.TargetPrimary + " to be promoted."
	op.Steps = k8sStepList(1, st.CurrentPrimary+" gives up the writes", st.TargetPrimary+" takes the writes")
	return op
}

// ---------------------------------------------------------------- restart loop

var k8sBackoffRe = regexp.MustCompile(`back-off (\S+) restarting`)

type k8sTerminated struct {
	Reason     string `json:"reason"`
	ExitCode   int    `json:"exitCode"`
	FinishedAt string `json:"finishedAt"`
}

type k8sLoopStatus struct {
	Name         string `json:"name"`
	RestartCount int    `json:"restartCount"`
	State        struct {
		Waiting    *struct{ Reason, Message string } `json:"waiting"`
		Terminated *k8sTerminated                    `json:"terminated"`
	} `json:"state"`
	LastState struct {
		Terminated *k8sTerminated `json:"terminated"`
	} `json:"lastState"`
}

type k8sLoop struct {
	pods            []*k3dRawItem
	count           int
	since, last     int64
	backoff, reason string
	waiting         bool
}

func (o *k8sOps) loops() {
	by := map[string]*k8sLoop{}
	var order []string
	for _, p := range o.pods {
		type loopStatus struct {
			ContainerStatuses     []k8sLoopStatus `json:"containerStatuses"`
			InitContainerStatuses []k8sLoopStatus `json:"initContainerStatuses"`
			StartTime             string          `json:"startTime"`
		}
		st := k8sRemember(p, "loops", func() (st loopStatus) {
			json.Unmarshal(p.Status, &st)
			st.InitContainerStatuses = slices.Clip(st.InitContainerStatuses)
			return st
		})
		uid := k8sUID(p)
		one := k8sLoop{}
		for _, c := range append(st.InitContainerStatuses, st.ContainerStatuses...) {
			one.count += c.RestartCount
			if c.RestartCount == 0 {
				continue
			}
			if w := c.State.Waiting; w != nil && w.Reason == "CrashLoopBackOff" && c.RestartCount >= 2 {
				one.waiting = true
				if m := k8sBackoffRe.FindStringSubmatch(w.Message); m != nil {
					one.backoff = k8sBackoffWords(m[1])
				}
			}
			// Between a crash and the next wait it is just over; twice is a loop.
			if c.State.Terminated != nil && c.RestartCount >= 2 && !k8sPodDone(p) {
				one.waiting = true
			}
			for _, t := range []*k8sTerminated{c.LastState.Terminated, c.State.Terminated} {
				if t == nil {
					continue
				}
				if at := k8sMs(t.FinishedAt); at >= one.last {
					one.last, one.reason = at, c.Name+" "+o.exitWords(p, c.Name, t)
				}
			}
		}
		rises := o.changes(uid, k8sKeyIs("Restarts"))
		// Two restarts seen, or the kubelet itself holding it back.
		if !one.waiting && len(rises) < 2 {
			continue
		}
		if one.since = k8sMs(st.StartTime); len(rises) > 0 && (rises[0].From == "" || rises[0].From == "0") {
			one.since = rises[0].T // else it had begun before the recording
		}
		key := uid
		if _, _, own := k8sOwnerOf(p); own != "" {
			key = own
		}
		l := by[key]
		if l == nil {
			l = &k8sLoop{since: one.since}
			by[key] = l
			order = append(order, key)
		}
		l.pods, l.count, l.waiting, l.since = append(l.pods, p), l.count+one.count, l.waiting || one.waiting, min(l.since, one.since)
		if one.last >= l.last {
			l.last, l.reason, l.backoff = one.last, one.reason, orDefault(one.backoff, l.backoff)
		}
	}
	for _, key := range order {
		l := by[key]
		p := l.pods[0]
		who, verb := p.Metadata.Name, " keeps restarting"
		if len(l.pods) > 1 {
			_, owner, _ := k8sOwnerOf(p)
			who, verb = fmt.Sprintf("%d pods of %s", len(l.pods), owner), " keep restarting"
		}
		op := k8sOperation{Kind: k8sOpLoop, UID: k8sUID(p), Name: p.Metadata.Name, Namespace: p.Metadata.Namespace, Since: l.since, Seen: true,
			ID: "restarts/" + key, Title: who + verb, Failed: true, Stuck: true, Step: k8sCount(l.count, "restart", "restarts")}
		up := int64(math.MaxInt64)
		ready := int64(0)
		for _, q := range l.pods {
			op.UIDs = append(op.UIDs, k8sUID(q))
			r := k8sReadySince(q)
			up, ready = min(up, r), max(ready, r)
		}
		text := "In the last run, the reason was not kept"
		if l.reason != "" {
			text = "In the last run, " + l.reason
		}
		op.Wait = text + "."
		op.Steps = []k8sOperationStep{{Text: text, State: "failed", UID: op.UID}}
		next := k8sOperationStep{Text: "Ready again", State: "now", UID: op.UID}
		switch {
		case l.waiting:
			if l.backoff != "" {
				op.Wait += " Kubernetes waits " + l.backoff + " before the next try."
			}
			next.Text = "Waiting to try again"
		case l.last > 0 && o.now-l.last > 600_000:
			// It has run for ten minutes, as long as Kubernetes itself asks: if it is not ready now, that is another story.
			op.Title, op.Ended, op.Failed, op.Stuck, op.Progress = who+" stopped restarting", l.last, false, false, 100
			next.State = "done"
		case up > 0 && o.now-ready > 120_000:
			op.Title, op.Ended, op.Failed, op.Stuck, op.Progress = who+" stopped restarting", ready, false, false, 100
			next.State = "done"
		case up > 0:
			op.Stuck = false
			op.Wait += " Ready again for " + k8sOpSpan(o.now-ready) + "."
		default:
			next.Text = "Not ready yet"
		}
		op.Steps = append(op.Steps, next)
		o.add(op)
	}
}

// exitWords says how a container's run ended, and that a failed probe ended it when the kubelet said so.
func (o *k8sOps) exitWords(p *k3dRawItem, container string, t *k8sTerminated) string {
	if t.ExitCode == 137 || t.ExitCode == 143 {
		for _, e := range o.m.eventsOf(p) {
			if rest, ok := strings.CutPrefix(e.Message, "Container "+container+" failed "); ok && e.Reason == "Killing" {
				if probe, _, ok := strings.Cut(rest, " probe"); ok && t.Reason != "OOMKilled" {
					return "was killed because its " + probe + " probe failed"
				}
			}
		}
	}
	return k8sExitWords(t.Reason, t.ExitCode)
}

func k8sExitWords(reason string, code int) string {
	switch {
	case reason == "OOMKilled":
		return "was killed for using more memory than its limit"
	case reason == "StartError":
		return "could not be started: its command does not run"
	case code == 137:
		return "was killed (exit code 137)"
	case code == 0:
		return "ended by itself (exit code 0)"
	case reason == "" || reason == "Error":
		return fmt.Sprintf("ended with exit code %d", code)
	}
	return fmt.Sprintf("ended with exit code %d (%s)", code, reason)
}

func k8sBackoffWords(s string) string {
	if d, err := time.ParseDuration(s); err == nil {
		return k8sOpSpan(d.Milliseconds())
	}
	return s
}

// ---------------------------------------------------------------- volume resize

type k8sResize struct {
	it             *k3dRawItem
	from, to, note string
	since, end     int64
}

func (o *k8sOps) resizeOf(it *k3dRawItem) (c k8sResize, ok bool) {
	uid := k8sUID(it)
	var s struct {
		Resources struct{ Requests map[string]string }
	}
	var st struct {
		Phase      string
		Capacity   map[string]string
		Conditions []struct{ Type, Status, LastTransitionTime string }
	}
	json.Unmarshal(it.Spec, &s)
	json.Unmarshal(it.Status, &st)
	want, _ := parseQuantity(s.Resources.Requests["storage"])
	have, _ := parseQuantity(st.Capacity["storage"])
	c = k8sResize{it: it, from: st.Capacity["storage"], to: s.Resources.Requests["storage"]}
	ch := o.changes(uid, k8sKeyIs("spec.resources.requests.storage"))
	if len(ch) > 0 {
		c.since, c.from = ch[len(ch)-1].T, orDefault(ch[len(ch)-1].From, c.from)
	}
	if st.Phase != "Bound" || len(ch) == 0 && want <= have {
		return c, false
	}
	if want <= have {
		c.end, c.note = c.since, "now "+c.to
		for _, g := range o.changes(uid, k8sKeyIs("Capacity")) {
			c.end = max(c.end, g.T)
		}
		return c, true
	}
	c.note = "asked for, not started"
	for _, k := range st.Conditions {
		if k.Status != "True" {
			continue
		}
		switch k.Type {
		case "Resizing":
			c.note = "the volume is growing"
		case "FileSystemResizePending":
			c.note = "the volume has grown, the file system on it not yet"
		default:
			continue
		}
		if c.since == 0 {
			c.since = k8sMs(k.LastTransitionTime)
		}
	}
	for _, e := range o.m.eventsOf(it) {
		if e.Reason == "VolumeResizeFailed" {
			c.note = "it failed: " + strings.TrimSuffix(truncate(e.Message, 160), ".")
			break
		}
	}
	return c, true
}

func (o *k8sOps) resizes() {
	by := map[string][]k8sResize{}
	var order []string
	for _, it := range o.m.ofKind("PersistentVolumeClaim") {
		c, ok := o.resizeOf(it)
		if !ok {
			continue
		}
		key := k8sUID(it)
		if set := o.m.claimSet(it); set != nil {
			key = k8sUID(set)
		}
		if by[key] == nil {
			order = append(order, key)
		}
		by[key] = append(by[key], c)
	}
	for _, key := range order {
		cs := by[key]
		about, name := cs[0].it, "Claim "+cs[0].it.Metadata.Name
		if set := o.m.item(key); set != nil && set.Kind == "StatefulSet" {
			about, name = set, plural(len(cs), "The volume of ", "The volumes of ")+set.Metadata.Name
		}
		op := k8sOperation{Kind: k8sOpResize, UID: k8sUID(about), Name: about.Metadata.Name, Namespace: about.Metadata.Namespace, From: cs[0].from, To: cs[0].to, Seen: true}
		done := 0
		for _, c := range cs {
			op.UIDs = append(op.UIDs, k8sUID(c.it))
			if op.Since == 0 || c.since > 0 && c.since < op.Since {
				op.Since = c.since
			}
			step := k8sOperationStep{Text: c.it.Metadata.Name, UID: k8sUID(c.it), State: "now", Note: c.note}
			if c.end > 0 {
				done++
				step.State = "done"
				op.Ended = max(op.Ended, c.end)
			} else {
				if op.Wait == "" {
					op.Wait = c.it.Metadata.Name + ": " + c.note + "."
				}
				if strings.HasPrefix(c.note, "it failed") {
					step.State, op.Stuck, op.Failed = "failed", true, true
				}
			}
			op.Steps = append(op.Steps, step)
		}
		verb := " grew"
		if done < len(cs) {
			op.Ended, verb = 0, plural(len(cs), " grows", " grow")
		}
		op.Step, op.Progress = fmt.Sprintf("%d of %d done", done, len(cs)), 100*done/len(cs)
		op.Title = fmt.Sprintf("%s%s from %s to %s", name, verb, op.From, op.To)
		op.ID = fmt.Sprintf("resize/%s/%s", key, op.To)
		o.add(op)
	}
}

// ---------------------------------------------------------------- certificate renewal

func k8sTLSSecret(it *k3dRawItem) bool {
	var raw struct{ Type string }
	json.Unmarshal(it.Raw, &raw)
	if raw.Type == "kubernetes.io/tls" {
		return true
	}
	n := strings.ToLower(it.Metadata.Name)
	return strings.HasSuffix(n, "-ssl") || strings.HasSuffix(n, "-ssl-internal") || strings.HasSuffix(n, "-tls") || strings.HasSuffix(n, "-cert") || strings.HasSuffix(n, "-ca")
}

func (o *k8sOps) certificates() {
	// A Secret deleted and made again under its name is a replaced one.
	gone := map[string]int64{}
	for i := range o.m.Recent {
		if e := &o.m.Recent[i]; e.Kind == "Secret" && e.Op == jDel && e.T <= o.now {
			gone[e.Namespace+"/"+e.Name] = e.T
		}
	}
	var users map[string][]string
	for _, s := range o.m.ofKind("Secret") {
		uid := k8sUID(s)
		if len(o.by[uid]) == 0 || !k8sTLSSecret(s) {
			continue
		}
		at := int64(0)
		for _, c := range o.changes(uid, k8sKeyUnder("data")) {
			at = c.T
		}
		for _, e := range o.by[uid] {
			if e.Op == jAdd && gone[e.Namespace+"/"+e.Name] > 0 {
				at = max(at, e.T)
			}
		}
		if at == 0 {
			continue
		}
		if users == nil {
			users = map[string][]string{}
			for _, e := range o.m.graph() {
				if e.Type == edgeUses {
					users[e.To] = append(users[e.To], e.From)
				}
			}
		}
		op := k8sOperation{Kind: k8sOpCert, UID: uid, Name: s.Metadata.Name, Namespace: s.Metadata.Namespace, Since: at, Seen: true,
			ID: fmt.Sprintf("certificate/%s/%d", uid, at), Title: "Certificate " + s.Metadata.Name + " was renewed"}
		op.Steps = []k8sOperationStep{{Text: "Secret replaced", State: "done", UID: uid}}
		end, done, old, going := at, 0, 0, ""
		var pods []*k3dRawItem
		for _, u := range users[uid] {
			if p := o.m.item(u); p != nil && p.Kind == "Pod" && !k8sPodDone(p) {
				pods = append(pods, p)
			}
		}
		sort.Slice(pods, func(i, j int) bool { return pods[i].Metadata.Name < pods[j].Metadata.Name })
		for _, p := range pods {
			op.UIDs = append(op.UIDs, k8sUID(p))
			step := k8sOperationStep{Text: p.Metadata.Name, UID: k8sUID(p), State: "todo", Note: "not restarted since"}
			if k8sMs(p.Metadata.CreationTimestamp) < at-1000 {
				old++
			} else if r := k8sReadySince(p); r > 0 {
				step.State, step.Note = "done", "restarted with it"
				done++
				end = max(end, r)
			} else {
				step.State, step.Note = "now", "restarting"
				going = orDefault(going, o.podWaits(p))
			}
			op.Steps = append(op.Steps, step)
		}
		if len(pods) > 0 {
			op.Progress = 100 * done / len(pods)
			op.Step = fmt.Sprintf("%d of %d pods restarted", done, len(pods))
		}
		switch {
		case done == len(pods):
			op.Ended, op.Progress = end, 100
		case going != "":
			op.Wait = "Waiting: " + going + "."
		case done > 0:
			op.Wait = k8sCount(old, "pod has", "pods have") + " not restarted since."
		default:
			// Nobody restarts for it: the server may read the new one by itself.
			op.Wait = "No pod has restarted since. Some servers read a new certificate without a restart."
			if o.now-at > k8sOpKeep.Milliseconds() {
				op.Ended = at
			}
		}
		o.add(op)
	}
}
