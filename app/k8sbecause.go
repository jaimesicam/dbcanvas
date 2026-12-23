package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// k8sbecause.go: which other object an amber or red one is waiting on, and how many wait on it.
//
// The walk goes from an object to what it depends on: a custom resource to its workloads, a
// workload to its pods, a pod to its claim, volume and node. The nearest object on the way that
// is amber or red itself is named. Neither tone changes; both cards get a chip.

// k8sDepRank orders what an object depends on, for a tie at the same distance.
var k8sDepRank = map[string]int{"pod": 0, "statefulset": 1, "deployment": 1, "daemonset": 1, "replicaset": 1, "persistentvolumeclaim": 2,
	"persistentvolume": 3, "node": 4, "job": 6}

type k8sBecause struct {
	m    *k8sMoment
	deps map[string][]string // uid → what it depends on
}

func k8sAlarmed(o *k3dStateObj) bool { return o != nil && (o.Tone == toneWarn || o.Tone == toneBad) }

func k8sBecauseNotes(m *k8sMoment) map[string][]k8sNote {
	b := &k8sBecause{m: m, deps: map[string][]string{}}
	for _, e := range m.graph() {
		switch e.Type {
		case edgeOwns, edgeRunsOn, edgeMounts, edgeUses, edgeSelects:
			b.deps[e.From] = append(b.deps[e.From], e.To)
		case edgeMadeBy: // a backup waits for its Job
			b.deps[e.To] = append(b.deps[e.To], e.From)
		}
	}
	up := map[string]string{}
	for _, o := range m.objects() {
		if o := o; k8sAlarmed(&o) {
			if to := b.upstream(&o); to != "" {
				up[o.UID] = to
			}
		}
	}
	notes, affects := map[string][]k8sNote{}, map[string][]string{}
	for uid, to := range up {
		t := m.object(to)
		notes[uid] = append(notes[uid], k8sNote{Kind: "because", Text: "because of " + t.Name, To: to,
			Detail: fmt.Sprintf("It depends on %s %s, which says: %s.", t.Kind, t.Name, t.Summary)})
		// Everything down the chain waits on it too.
		name := m.object(uid)
		seen := map[string]bool{uid: true}
		for at := to; at != "" && !seen[at]; at = up[at] {
			seen[at] = true
			affects[at] = append(affects[at], name.Kind+" "+name.Name)
		}
	}
	for uid, who := range affects {
		sort.Strings(who)
		n, list := len(who), who
		more := ""
		if n > 8 {
			list, more = who[:8], fmt.Sprintf(" and %d more", n-8)
		}
		notes[uid] = append(notes[uid], k8sNote{Kind: "affects", Text: fmt.Sprintf("affects %d", n), N: n,
			Detail: "These wait on it: " + strings.Join(list, ", ") + more + "."})
	}
	return notes
}

// upstream is the nearest amber or red object the given one depends on, or "".
func (b *k8sBecause) upstream(o *k3dStateObj) string {
	// A Deployment's ReplicaSet only repeats what its pods say, unless there is no such pod.
	if to := b.walk(o, false); to != "" {
		return to
	}
	return b.walk(o, true)
}

func (b *k8sBecause) walk(o *k3dStateObj, sets bool) string {
	if o.Summary == "Terminating" {
		// It is its own finalizers that hold it, except a pod whose node does not answer: nobody
		// can say that it has stopped.
		if n := b.m.find("Node", "", o.Node); strings.EqualFold(o.Kind, "Pod") && n != nil && k8sNodeFailing(n) {
			if t := b.m.object(k8sUID(n)); k8sAlarmed(t) {
				return t.UID
			}
		}
		return ""
	}
	if strings.EqualFold(o.Kind, "Service") && k8sNoAddress(o) {
		return "" // its own missing address: not something below it
	}
	pod := b.m.item(o.UID)
	unplaced := strings.EqualFold(o.Kind, "Pod") && pod != nil && k8sPodSpecOf(pod).NodeName == ""
	seen := map[string]bool{o.UID: true}
	level := []string{o.UID}
	for len(level) > 0 {
		var next, found []string
		for _, from := range level {
			for _, to := range b.deps[from] {
				if seen[to] {
					continue
				}
				seen[to] = true
				t := b.m.object(to)
				if t == nil {
					continue
				}
				if k8sAlarmed(t) && b.counts(t, unplaced) && (sets || !strings.EqualFold(t.Kind, "ReplicaSet")) {
					found = append(found, to)
				} else if b.through(t) {
					next = append(next, to)
				}
			}
		}
		if len(found) > 0 {
			sort.Slice(found, func(i, j int) bool { return k8sDepLess(b.m.object(found[i]), b.m.object(found[j])) })
			return found[0]
		}
		level = next
	}
	if unplaced {
		return b.cordoned(pod)
	}
	return ""
}

func k8sDepLess(x, y *k3dStateObj) bool {
	if x.Tone != y.Tone {
		return k3dToneRank[x.Tone] > k3dToneRank[y.Tone]
	}
	rank := func(o *k3dStateObj) int {
		if r, ok := k8sDepRank[strings.ToLower(o.Kind)]; ok {
			return r
		}
		return 5
	}
	if a, b := rank(x), rank(y); a != b {
		return a < b
	}
	return x.Name < y.Name
}

// counts says whether an amber or red object explains the one that depends on it.
func (b *k8sBecause) counts(t *k3dStateObj, unplaced bool) bool {
	it := b.m.item(t.UID)
	switch strings.ToLower(t.Kind) {
	case "node":
		// A cordon keeps new pods out. A pod already running there is not touched by it.
		return unplaced || k8sNodeFailing(it)
	case "persistentvolumeclaim":
		// Such a claim waits for the pod to be placed, not the other way round.
		evs := b.m.eventsOf(it)
		return len(evs) == 0 || evs[0].Reason != "WaitForFirstConsumer" && evs[0].Reason != "WaitForPodScheduled"
	}
	return true
}

// through says whether the walk may pass a healthy object: a Bound claim leads to its volume's
// node, but a healthy pod leads to nothing that ails its workload.
func (b *k8sBecause) through(t *k3dStateObj) bool {
	switch strings.ToLower(t.Kind) {
	case "persistentvolumeclaim", "persistentvolume", "replicaset":
		return true
	}
	return false
}

// k8sNodeFailing: not Ready or under pressure, as against only cordoned.
func k8sNodeFailing(it *k3dRawItem) bool {
	if it == nil {
		return false
	}
	var st struct {
		Conditions []struct{ Type, Status string } `json:"conditions"`
	}
	json.Unmarshal(it.Status, &st)
	for _, c := range st.Conditions {
		if c.Type == "Ready" && c.Status != "True" || c.Type != "Ready" && c.Status == "True" {
			return true
		}
	}
	return false
}

func k8sNoAddress(o *k3dStateObj) bool {
	for _, p := range o.Props {
		if p.Key == "External IP" && p.Tone == toneWarn {
			return true
		}
	}
	return false
}

// cordoned is the cordoned node a pod could have used, by the scheduler's own message: the pod
// was refused there for the cordon, and was not already refused everywhere before it.
func (b *k8sBecause) cordoned(pod *k3dRawItem) string {
	blocked := false
	for i, e := range b.m.eventsOf(pod) {
		if e.Reason != "FailedScheduling" {
			continue
		}
		off := strings.Contains(e.Message, "were unschedulable") || strings.Contains(e.Message, "was unschedulable")
		if !off && (strings.Contains(e.Message, "node(s)") || strings.Contains(e.Message, "Insufficient")) {
			return ""
		}
		blocked = blocked || off && i == 0
	}
	if !blocked {
		return ""
	}
	for _, n := range b.m.ofKind("Node") {
		var s struct {
			Unschedulable bool `json:"unschedulable"`
		}
		json.Unmarshal(n.Spec, &s)
		if o := b.m.object(k8sUID(n)); s.Unschedulable && k8sAlarmed(o) {
			return o.UID
		}
	}
	return ""
}
