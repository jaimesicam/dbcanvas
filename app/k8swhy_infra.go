package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// k8swhy_infra.go: nodes, claims, volumes, Services and budgets.

func whyPhase(it *k3dRawItem) string {
	var st struct{ Phase string }
	json.Unmarshal(it.Status, &st)
	return st.Phase
}

// ---------------------------------------------------------------- claims and volumes

type whyClass struct {
	name, provisioner string
	isDefault, waits  bool
}

func (w *k8sWhyer) classes() []whyClass {
	var out []whyClass
	for _, it := range w.m.ofKind("StorageClass") {
		var s struct{ Provisioner, VolumeBindingMode string }
		json.Unmarshal(it.Raw, &s)
		out = append(out, whyClass{it.Metadata.Name, s.Provisioner,
			it.Metadata.Annotations["storageclass.kubernetes.io/is-default-class"] == "true", s.VolumeBindingMode == "WaitForFirstConsumer"})
	}
	return out
}

var whyNoClassRe = regexp.MustCompile(`storageclass\S* "([^"]+)" not found`)

func (w *k8sWhyer) claim(it *k3dRawItem) *k8sWhy {
	y := &k8sWhy{}
	var spec struct {
		StorageClassName *string
		VolumeName       string
		AccessModes      []string
		Resources        struct{ Requests map[string]string }
	}
	json.Unmarshal(it.Spec, &spec)
	uid := k8sUID(it)
	users := w.related(uid, edgeMounts, "Pod", true)
	switch phase := whyPhase(it); phase {
	case "Bound":
		y.Healthy = true
		y.Lead = "It is bound to its volume."
		if pv := w.m.find("PersistentVolume", "", spec.VolumeName); pv != nil {
			d := ""
			if hosts := k8sVolumeNodes(pv); len(hosts) > 0 {
				d = "It can only be used on " + whyList(hosts, 3)
			}
			y.fact(toneOK, "Volume "+spec.VolumeName, d, "claim spec.volumeName", k8sUID(pv))
		} else {
			y.fact(toneOK, "Volume "+spec.VolumeName, "", "claim spec.volumeName", "")
		}
		for _, c := range whyConditions(it) {
			if c.Status == "True" && strings.Contains(c.Type, "Resiz") {
				y.fact(toneWarn, "It is being made larger", whyCut(c.Message, 200), w.src("claim condition "+c.Type, c.At), "")
			}
		}
		if len(users) > 0 {
			y.fact(toneOK, "Used by "+whyList(whyNames(users), 4), "", "pod volumes", k8sUID(users[0]))
		} else {
			d := "Its data stays until the claim is deleted"
			if sets := w.related(uid, edgeOwns, "StatefulSet", true); len(sets) > 0 {
				if n, ok := whyOrdinal(it.Metadata.Name); ok && n >= whyReplicas(sets[0]).want {
					d = "It is left of a pod that StatefulSet " + sets[0].Metadata.Name + " no longer has. " + d
				}
			}
			c, _ := whyCondition(whyConditions(it), "Unused")
			y.fact("", "No pod uses it", d, w.src("pod volumes", c.At), "")
		}
		var st struct{ Capacity map[string]string }
		json.Unmarshal(it.Status, &st)
		if have, want := st.Capacity["storage"], spec.Resources.Requests["storage"]; have != "" && whyQty("storage", want) > whyQty("storage", have) {
			y.Healthy = false
			y.Lead = "It is bound, and waits to grow from " + have + " to " + want + "."
			y.fact(toneWarn, "It has "+have+", and "+want+" is asked for", "", "claim status.capacity", "")
			for _, e := range w.eventsOf(it) {
				if e.Type == "Warning" && strings.Contains(e.Reason, "Resiz") {
					y.fact(toneBad, whyWords(e.Reason), whyCut(e.Message, 240), w.eventSrc(e), "")
					y.raw(e.Message)
					break
				}
			}
			y.fix("It would be larger if", "its storage driver makes the volume larger. A file system may need its pod to start again")
		}
		return y
	case "Lost":
		y.Lead = "Its volume " + spec.VolumeName + " is gone, and the data on it with it."
		y.fact(toneBad, "Volume "+spec.VolumeName+" does not exist any more", "The claim still names it, so it cannot take another", "claim status", "")
		y.fix("It would have a volume again if", "the claim is deleted and made again, empty, or the volume is put back under its old name")
		return y
	}

	var last *k8sEvent
	for _, e := range w.eventsOf(it) {
		y.raw(e.Message)
		last = &e
		break
	}
	class := ""
	if spec.StorageClassName != nil {
		class = *spec.StorageClassName
	}
	var known *whyClass
	var names []string
	def := ""
	all := w.classes()
	for i, c := range all {
		names = append(names, c.name)
		if c.name == class {
			known = &all[i]
		}
		if c.isDefault {
			def = c.name
		}
	}
	msg, src := "", w.src("claim status, made", it.Metadata.CreationTimestamp)
	if last != nil {
		msg, src = last.Message, w.eventSrc(*last)
	}
	offer := func() string {
		if len(names) == 0 {
			return ""
		}
		d := "The cluster has " + whyList(names, 5)
		if def != "" {
			d += "; " + def + " is the default"
		}
		return d
	}
	have := "a storage class that exists"
	if len(names) > 0 {
		have = "class " + strings.Join(names[:min(len(names), 4)], " or ")
	}
	reason := ""
	if last != nil {
		reason = last.Reason
	}
	switch {
	case whyNoClassRe.MatchString(msg) || (class != "" && known == nil && len(all) > 0 && spec.VolumeName == ""):
		if m := whyNoClassRe.FindStringSubmatch(msg); m != nil {
			class = m[1]
		}
		y.Lead = "It asks for storage class " + class + ", which does not exist."
		y.fact(toneBad, "No storage class "+class, offer(), src, "")
		y.fix("It would get a volume if", "a storage class named "+class+" is made", "the claim is made again with "+have)
	case strings.Contains(msg, "no storage class is set"):
		y.Lead = "It names no storage class, and the cluster has no default one."
		y.fact(toneBad, "No volume fits and no class can make one", offer(), src, "")
		y.fix("It would get a volume if", "a storage class is made the default", "the claim is made again with "+have)
	case reason == "WaitForFirstConsumer" || reason == "WaitForPodScheduled" || (last == nil && known != nil && known.waits):
		w.claimWaits(y, it, users, class, src)
	case reason == "ExternalProvisioning" || reason == "Provisioning":
		by := class
		if known != nil {
			by = known.provisioner
		}
		y.Lead = "It waits for " + by + " to make its volume."
		y.fact(toneWarn, "The volume is being made", "By "+by, src, "")
		y.fix("It would get a volume if", by+" is running and has room")
	case reason == "ProvisioningFailed" || reason == "FailedBinding" || reason == "VolumeMismatch":
		t := strings.ToLower(msg)
		size := spec.Resources.Requests["storage"]
		switch {
		case whyHas(t, "insufficient", "not enough", "no space", "exceed", "capacity", "quota"):
			y.Lead = "The storage has no room for the " + size + " it asks for."
			y.fix("It would get a volume if", "the storage has "+size+" free, or the claim asks for less")
		case whyHas(t, "no persistent volumes available"):
			y.Lead = "No volume fits it, and class " + class + " does not make any."
			y.fix("It would get a volume if", "a volume of "+size+" with class "+class+" is made")
		default:
			y.Lead = "Its volume could not be made" + whyColon(whyCut(msg, 140)) + "."
			y.fix("It would get a volume if", "the storage behind class "+orDefault(class, def)+" can make one")
		}
		y.fact(toneBad, whyWords(reason), whyCut(msg, 240), src, "")
	case spec.VolumeName != "":
		y.Lead = "It asks for volume " + spec.VolumeName + ", which is not bound to it."
		if pv := w.m.find("PersistentVolume", "", spec.VolumeName); pv == nil {
			y.Lead = "It asks for volume " + spec.VolumeName + ", which does not exist."
		} else {
			y.fact(toneWarn, "Volume "+spec.VolumeName+" is "+strings.ToLower(whyPhase(pv)), "", "PersistentVolume status", k8sUID(pv))
		}
		y.fact(toneWarn, "It names its volume itself", "", "claim spec.volumeName", "")
		y.fix("It would get a volume if", "volume "+spec.VolumeName+" exists and is free")
	default:
		y.Lead = "It has no volume yet, and nothing says why."
		y.fact(toneWarn, "No volume yet", "Class "+orDefault(class, "none"), src, "")
	}
	if len(users) > 0 {
		y.fact("", whyList(whyNames(users), 4)+plural(len(users), " needs", " need")+" it", "", "pod volumes", k8sUID(users[0]))
	}
	return y
}

// claimWaits reads a claim whose volume is made only once a pod that uses it has a node.
func (w *k8sWhyer) claimWaits(y *k8sWhy, it *k3dRawItem, users []*k3dRawItem, class, src string) {
	var p *whyPod
	for _, u := range users {
		if q := w.podOf(u); q.st.Phase != "Succeeded" && q.st.Phase != "Failed" {
			p = q
			break
		}
	}
	if p == nil {
		y.Lead = "It waits for a pod: its volume is made when one uses it."
		y.fact(toneWarn, "No pod uses it", "Class "+class+" makes a volume on the node of the first pod that uses the claim", src, "")
		y.fix("It would get a volume if", "a pod that uses it is made")
		return
	}
	if p.spec.NodeName != "" {
		y.Lead = "It waits for its volume to be made for " + p.name + " on " + p.spec.NodeName + "."
		y.fact(toneWarn, p.name+" has its node", p.spec.NodeName, src, p.uid)
		return
	}
	y.Lead = "It waits for " + p.name + " to get a node: its volume is made there."
	y.fact(toneWarn, "Its volume is made on the node of its pod", "Class "+class+" waits for that on purpose", src, "")
	if up := w.why(p.uid); up != nil {
		y.fact(toneWarn, p.name+" has no node", up.Lead, w.src("pod status, made", p.it.Metadata.CreationTimestamp), p.uid)
		y.fix("It would get a volume if", up.Fixes...)
		y.raw(up.Raw...)
	}
}

func (w *k8sWhyer) volume(it *k3dRawItem) *k8sWhy {
	y := &k8sWhy{}
	var spec struct {
		ClaimRef                      *struct{ Namespace, Name string }
		PersistentVolumeReclaimPolicy string
	}
	json.Unmarshal(it.Spec, &spec)
	var st struct{ Phase, Reason, Message, LastPhaseTransitionTime string }
	json.Unmarshal(it.Status, &st)
	src := w.src("volume status", st.LastPhaseTransitionTime)
	claim, to := "", ""
	if spec.ClaimRef != nil {
		claim = spec.ClaimRef.Namespace + "/" + spec.ClaimRef.Name
		to = whyUIDOf(w.m.find("PersistentVolumeClaim", spec.ClaimRef.Namespace, spec.ClaimRef.Name))
	}
	y.raw(st.Message)
	switch st.Phase {
	case "Bound":
		y.Healthy = true
		y.Lead = "It belongs to claim " + claim + "."
		y.fact(toneOK, "Bound to "+claim, "", src, to)
		if hosts := k8sVolumeNodes(it); len(hosts) > 0 {
			y.fact("", "It can only be used on "+whyList(hosts, 3), "The data is on that node's disk", "volume spec.nodeAffinity", "")
		}
	case "Available":
		y.Healthy = true
		y.Lead = "It is free: no claim uses it."
		y.fact(toneOK, "Available", "", src, "")
	case "Released":
		y.Lead = "Its claim " + claim + " is gone, and the volume was kept with its data."
		y.fact(toneWarn, "No new claim can take it as it is", "It still names the old claim", src, "")
		if spec.PersistentVolumeReclaimPolicy != "" {
			y.fact("", "Reclaim policy "+spec.PersistentVolumeReclaimPolicy, map[string]string{"Retain": "The data stays until somebody removes it", "Delete": "The volume should be deleted by its driver"}[spec.PersistentVolumeReclaimPolicy], "volume spec", "")
		}
		y.fix("It could be used again if", "its claimRef is taken out, and a claim of the same size and class is made")
	case "Failed":
		y.Lead = "It could not be cleaned up after its claim was deleted" + whyColon(whyCut(st.Message, 140)) + "."
		y.fact(toneBad, orDefault(whyWords(st.Reason), "Failed"), whyCut(st.Message, 240), src, "")
		for _, e := range w.eventsOf(it) {
			if e.Type == "Warning" {
				y.fact(toneBad, whyWords(e.Reason), whyCut(e.Message, 240), w.eventSrc(e), "")
				y.raw(e.Message)
				break
			}
		}
	default:
		y.Lead = "It is " + strings.ToLower(orDefault(st.Phase, "not ready")) + "."
		y.fact(toneWarn, orDefault(st.Phase, "No phase yet"), "", src, "")
	}
	return y
}

// ---------------------------------------------------------------- nodes

func (w *k8sWhyer) node(it *k3dRawItem) *k8sWhy {
	y := &k8sWhy{}
	n := w.nodeOf(it.Metadata.Name)
	var pressure []whyCond
	for _, c := range n.conds {
		if c.Status == "True" && (strings.HasSuffix(c.Type, "Pressure") || c.Type == "NetworkUnavailable") {
			pressure = append(pressure, c)
		}
	}
	names := whyPodNames(n.pods)
	switch {
	case !n.isReady():
		y.Lead = "It is not ready" + whyColon(whyCut(n.ready.Message, 160)) + "."
		if n.ready.Status == "Unknown" {
			y.Lead = "It has stopped answering: the cluster hears nothing from it any more."
			y.Body = "Its containers may well still run. No Service sends them anything, and nothing on it can be changed until it is back."
		}
		y.fact(toneBad, orDefault(whyWords(n.ready.Reason), "Not ready"), whyCut(n.ready.Message, 240), w.src("node condition Ready", n.ready.At), "")
		if n.ready.Beat != "" && n.ready.Status == "Unknown" {
			y.fact(toneBad, "Last heard from", "", w.src("node condition Ready, last heartbeat", n.ready.Beat), "")
		}
		y.raw(n.ready.Message)
		y.fix(fixReady, "the machine runs, its kubelet runs, and it can reach the API server")
	case len(pressure) > 0:
		var low []string
		for _, c := range pressure {
			low = append(low, map[string]string{"MemoryPressure": "memory", "DiskPressure": "disk space", "PIDPressure": "process numbers", "NetworkUnavailable": "network"}[c.Type])
		}
		y.Lead = "It runs low on " + whyList(low, 4) + ", so it takes no new pods and may stop some."
		if len(pressure) == 1 && pressure[0].Type == "NetworkUnavailable" {
			y.Lead = "Its network is not set up yet, so it takes no pods."
		}
		y.fix("It would be well again if", "it has "+whyList(low, 4)+" to spare")
	case n.cordon:
		w.nodeCordoned(y, n)
	default:
		y.Healthy = true
		y.Lead = "It is ready and takes pods."
		y.fact(toneOK, "Ready", whyCut(n.ready.Message, 160), w.src("node condition Ready", n.ready.At), "")
	}
	for _, c := range pressure {
		y.fact(toneBad, whyWords(c.Type), whyCut(c.Message, 240), w.src("node condition "+c.Type, c.At), "")
		y.raw(c.Message)
	}
	if n.cordon {
		w.cordonFact(y, n)
	}
	for _, t := range n.taints {
		if !strings.HasPrefix(t.Key, "node.kubernetes.io/") {
			y.fact("", "Taint "+t.String(), "Only pods that tolerate it run here", w.src("node spec.taints", t.TimeAdded), "")
		}
	}
	if len(n.pods) > 0 {
		y.fact("", whyCount(len(n.pods), "pod is", "pods are")+" on it", whyList(names, 6), "pod spec.nodeName", "")
	} else {
		y.fact("", "No pod is on it", "", "pod spec.nodeName", "")
	}
	if y.Healthy {
		return y
	}
	var leaving []string
	for _, p := range n.pods {
		if p.it.Metadata.DeletionTimestamp != "" {
			leaving = append(leaving, p.name)
		}
	}
	if len(leaving) > 0 {
		d := whyList(leaving, 6)
		if n.lost() {
			d += ". They stay on the board until the node is back or removed: nobody there can stop them"
		}
		y.fact(toneWarn, whyCount(len(leaving), "pod was", "pods were")+" told to go", d, "pod metadata.deletionTimestamp", "")
	}
	if names, last := w.nodeLeft(n); len(names) > 0 {
		y.fact("", whyCount(len(names), "pod has", "pods have")+" left it", whyList(names, 6), w.src("events", last), "")
	}
	w.nodeWanted(y, n)
	return y
}

// pinned says that a drain leaves the pod where it is: every node has one of a DaemonSet, and
// the node itself runs its static pods.
func (p *whyPod) pinned() bool { o := p.owner(); return o == "DaemonSet" || o == "Node" }

// budgetAgainst is a budget that lets no pod go, over this one.
func (w *k8sWhyer) budgetAgainst(p *whyPod) *k3dRawItem {
	for _, b := range w.related(p.uid, edgeSelects, "PodDisruptionBudget", true) {
		var st struct{ DisruptionsAllowed, ExpectedPods int }
		json.Unmarshal(b.Status, &st)
		if st.DisruptionsAllowed == 0 && st.ExpectedPods > 0 {
			return b
		}
	}
	return nil
}

// nodeCordoned reads a cordoned node: only cordoned, being drained, held up, or empty. A refused
// eviction leaves no trace in the cluster, so a drain that hangs is worked out from the budgets.
func (w *k8sWhyer) nodeCordoned(y *k8sWhy, n *whyNode) {
	var stay []*whyPod
	for _, p := range n.pods {
		if !p.pinned() {
			stay = append(stay, p)
		}
	}
	left, _ := w.nodeLeft(n)
	draining := len(left) > 0
	y.Lead = "It is cordoned: it takes no new pods."
	if draining && len(stay) == 0 {
		y.Lead = "It is cordoned and drained: only pods that belong to every node are left."
	} else if draining {
		y.Lead = "It is cordoned and being drained: " + whyCount(len(stay), "pod has", "pods have") + " still to leave."
	}
	for _, p := range stay {
		b := w.budgetAgainst(p)
		if b == nil {
			continue
		}
		bn := b.Metadata.Name
		if draining {
			y.Lead = "It is cordoned, and a drain of it cannot end: budget " + bn + " does not let " + p.name + " go."
		}
		y.fact(toneWarn, "Budget "+bn+" does not let "+p.name+" go", "An eviction is refused while the budget allows none", w.src("budget status.disruptionsAllowed", ""), k8sUID(b))
		if up := w.why(k8sUID(b)); up != nil {
			y.raw(up.Raw...)
		}
		for _, q := range w.related(k8sUID(b), edgeSelects, "Pod", false) {
			if x := w.podOf(q); !x.ready() && x.spec.NodeName == "" && w.homeOf(x) == n.name {
				y.Body = x.name + " is the pod that is down, and it can only start on this node, because its volume is here. So the drain waits for something that the drain itself prevents."
				y.fix("The drain would end if", "the node is uncordoned until "+x.name+" is ready. A drain after that meets the same wall as long as "+x.name+" has its data here")
			}
		}
		break
	}
	if len(y.Fixes) == 0 {
		y.fix("It would take pods again if", "it is uncordoned")
	}
}

// homeOf is the only node a pod's volumes let it run on, "" when it is free to move.
func (w *k8sWhyer) homeOf(p *whyPod) string {
	for _, c := range w.related(p.uid, edgeMounts, "PersistentVolumeClaim", false) {
		for _, pv := range w.related(k8sUID(c), edgeMounts, "PersistentVolume", false) {
			if hosts := k8sVolumeNodes(pv); len(hosts) == 1 {
				for _, n := range w.allNodes() {
					if n.name == hosts[0] || n.it.Metadata.Labels["kubernetes.io/hostname"] == hosts[0] {
						return n.name
					}
				}
				return hosts[0]
			}
		}
	}
	return ""
}

// nodeLeft lists the pods that left a node: evicted by the node, or stopped since it was cordoned.
func (w *k8sWhyer) nodeLeft(n *whyNode) (names []string, last string) {
	seen := map[string]bool{}
	add := func(name, at string) {
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
		if whyTime(at).After(whyTime(last)) {
			last = at
		}
	}
	for _, it := range w.m.ofKind("Pod") {
		if p := w.podOf(it); p.spec.NodeName == n.name && p.st.Reason == "Evicted" {
			add(p.name, w.podEndedAt(p))
		}
	}
	host := map[string]string{} // pod → the node it was on, from the event of its scheduling
	for _, e := range w.m.Events {
		if e.Reason == "Scheduled" && strings.HasSuffix(e.Message, " to "+n.name) {
			host[e.ObjUID] = e.Name
		}
	}
	for _, e := range w.m.Events {
		switch {
		case !strings.EqualFold(e.Kind, "Pod"):
		case e.Reason == "Evicted" || e.Reason == "TaintManagerEviction" || e.Reason == "EvictionByEvictionAPI":
			if host[e.ObjUID] != "" {
				add(e.Name, e.Last)
			}
		case n.cordon && e.Reason == "Killing" && host[e.ObjUID] != "":
			at, _ := w.cordonedBy(n)
			if at != "" && !whyTime(e.Last).Before(whyTime(at)) {
				add(e.Name, e.Last)
			}
		}
	}
	return names, last
}

// nodeWanted says which pods can go nowhere else.
func (w *k8sWhyer) nodeWanted(y *k8sWhy, n *whyNode) {
	for _, it := range w.m.ofKind("Pod") {
		if p := w.podOf(it); p.spec.NodeName == "" && p.st.Phase == "Pending" && w.homeOf(p) == n.name {
			y.fact(toneWarn, p.name+" waits for this node", "Its volume is here and cannot move", w.src("pod status, made", p.it.Metadata.CreationTimestamp), p.uid)
		}
	}
}

// ---------------------------------------------------------------- Services

func (w *k8sWhyer) service(it *k3dRawItem) *k8sWhy {
	y := &k8sWhy{}
	uid, ns := k8sUID(it), it.Metadata.Namespace
	var spec struct {
		Type, ExternalName       string
		Selector                 map[string]string
		PublishNotReadyAddresses bool
	}
	json.Unmarshal(it.Spec, &spec)
	if spec.Type == "ExternalName" {
		y.Healthy = true
		y.Lead = "It is another name for " + spec.ExternalName + "."
		return y
	}
	slices, ready := false, 0
	for _, s := range w.m.ofKind("EndpointSlice") {
		if s.Metadata.Namespace == ns && s.Metadata.Labels["kubernetes.io/service-name"] == it.Metadata.Name {
			slices = true
			for _, e := range k8sSliceEndpoints(s) {
				if e.Ready {
					ready++
				}
			}
		}
	}
	if len(spec.Selector) == 0 {
		y.Healthy = true
		y.Lead = "It selects no pods itself: its addresses are set by hand or by a controller."
		if slices {
			y.fact("", whyCount(ready, "address", "addresses")+" behind it", "", "EndpointSlices", "")
		}
		return y
	}
	var sel []string
	for _, k := range whySortedKeys(spec.Selector) {
		sel = append(sel, k+"="+spec.Selector[k])
	}
	var pods, bad []*whyPod
	for _, p := range w.related(uid, edgeSelects, "Pod", false) {
		q := w.podOf(p)
		if q.st.Phase == "Succeeded" || q.st.Phase == "Failed" {
			continue
		}
		pods = append(pods, q)
		if !q.ready() || q.it.Metadata.DeletionTimestamp != "" {
			bad = append(bad, q)
		}
	}
	src := "EndpointSlices"
	if !slices { // not in every capture: the pods themselves say it nearly as well
		src, ready = "the pods it selects", len(pods)-len(bad)
		if spec.PublishNotReadyAddresses {
			ready = len(pods)
		}
	}
	if ready > 0 {
		var st struct {
			LoadBalancer struct{ Ingress []any }
		}
		json.Unmarshal(it.Status, &st)
		if spec.Type == "LoadBalancer" && len(st.LoadBalancer.Ingress) == 0 {
			y.Lead = "It has no outside address yet: no load balancer gave it one."
			y.fact(toneWarn, "The outside address is pending", "Inside the cluster it works", w.src("service status, made", it.Metadata.CreationTimestamp), "")
			for _, e := range w.eventsOf(it) {
				if e.Type == "Warning" {
					y.fact(toneWarn, whyWords(e.Reason), whyCut(e.Message, 240), w.eventSrc(e), "")
					y.raw(e.Message)
					break
				}
			}
			y.fix("It would get an address if", "a load balancer in the cluster has a free address for it")
			return y
		}
		y.Healthy = true
		y.Lead = fmt.Sprintf("It sends its traffic to %s.", whyCount(ready, "pod", "pods"))
		y.fact(toneOK, whyCount(ready, "ready address", "ready addresses"), whyList(whyPodNames(pods), 5), src, "")
		return y
	}
	if len(pods) == 0 {
		y.Lead = "It leads nowhere: no pod has " + plural(len(sel), "the label ", "the labels ") + whyList(sel, 4) + "."
		if len(sel) > 2 { // an operator's selectors are long and say little
			y.Lead = "It leads nowhere: no pod matches its selector."
		}
		y.fact(toneBad, "No pod matches its selector", whyList(sel, 8), "service spec.selector", "")
		if lacks := w.nearlySelected(y, ns, spec.Selector); lacks != "" {
			y.Lead = "It leads nowhere: no pod has the label " + lacks + "."
			y.fix(fixServe, "a pod gets the label "+lacks)
			return y
		}
		y.fix(fixServe, "a pod with "+plural(len(sel), "that label", "those labels")+" runs, or its selector names the labels of the pods it should find")
		return y
	}
	y.Lead = w.quote("It leads nowhere: "+map[bool]string{true: "its only pod is not ready", false: fmt.Sprintf("none of its %d pods is ready", len(pods))}[len(pods) == 1], bad)
	y.fact(toneBad, "No ready address", whyCount(len(pods), "pod matches", "pods match")+" its selector", src, "")
	w.podFacts(y, bad, fixServe)
	return y
}

// nearlySelected points out a pod that misses the selector by one label, and returns that label: a
// typing error, or a role that no pod has yet.
func (w *k8sWhyer) nearlySelected(y *k8sWhy, ns string, sel map[string]string) string {
	if len(sel) < 2 {
		return ""
	}
	for _, it := range w.m.ofKind("Pod") {
		if it.Metadata.Namespace != ns {
			continue
		}
		var miss []string
		lacks := ""
		for _, k := range whySortedKeys(sel) {
			if v, ok := it.Metadata.Labels[k]; !ok {
				miss, lacks = append(miss, "it has no "+k), k+"="+sel[k]
			} else if v != sel[k] {
				miss, lacks = append(miss, "it has "+k+"="+v), k+"="+sel[k]
			}
		}
		if len(miss) == 1 {
			y.fact(toneWarn, "Pod "+it.Metadata.Name+" matches all but one label", strings.ToUpper(miss[0][:1])+miss[0][1:], "pod labels", k8sUID(it))
			return lacks
		}
	}
	return ""
}

// ---------------------------------------------------------------- budgets

func (w *k8sWhyer) budget(it *k3dRawItem) *k8sWhy {
	y := &k8sWhy{}
	uid := k8sUID(it)
	var spec struct{ MinAvailable, MaxUnavailable any }
	json.Unmarshal(it.Spec, &spec)
	var st struct{ CurrentHealthy, DesiredHealthy, ExpectedPods, DisruptionsAllowed int }
	json.Unmarshal(it.Status, &st)
	cond, _ := whyCondition(whyConditions(it), "DisruptionAllowed")
	src := w.src("budget status", cond.At)
	rule := ""
	if spec.MinAvailable != nil {
		rule = fmt.Sprintf("At least %v of them must be up", spec.MinAvailable)
	} else if spec.MaxUnavailable != nil {
		rule = fmt.Sprintf("At most %v of them may be down", spec.MaxUnavailable)
	}
	var pods, bad []*whyPod
	for _, p := range w.related(uid, edgeSelects, "Pod", false) {
		q := w.podOf(p)
		if q.st.Phase == "Succeeded" || q.st.Phase == "Failed" {
			continue
		}
		pods = append(pods, q)
		if !q.ready() {
			bad = append(bad, q)
		}
	}
	count := fmt.Sprintf("%d of %d pods healthy, %d needed", st.CurrentHealthy, st.ExpectedPods, st.DesiredHealthy)
	if st.DisruptionsAllowed > 0 {
		y.Healthy = true
		y.Lead = "It lets " + whyCount(st.DisruptionsAllowed, "pod", "pods") + " be taken down now."
		y.fact(toneOK, count, rule, src, "")
		return y
	}
	if st.ExpectedPods == 0 && len(pods) == 0 {
		y.Lead = "It protects nothing: no pod matches its selector."
		y.fact(toneWarn, "No pod counts", rule, src, "")
		y.fix("It would protect pods if", "its selector names the labels of the pods it is for")
		return y
	}
	switch {
	case len(bad) > 0:
		var down []string
		down = append(down, whyCount(len(bad), "is", "are")+" down already")
		if unmade := st.ExpectedPods - len(pods); unmade > 0 {
			down = append(down, whyCount(unmade, "is", "are")+" not made yet")
		}
		y.Lead = w.quote("No pod it covers may be taken down now, because "+whyList(down, 2), bad)
	case len(pods) < st.ExpectedPods:
		unmade := st.ExpectedPods - len(pods)
		y.Lead = "No pod it covers may be taken down now, because " + whyCount(unmade, "is", "are") + " not made yet."
		y.fix(fixAllow, "the missing "+plural(unmade, "pod is", "pods are")+" made and ready")
	case st.DesiredHealthy >= st.ExpectedPods:
		y.Lead = "It never lets a pod be taken down: it wants all " + fmt.Sprint(st.ExpectedPods) + " up."
		if st.ExpectedPods == 1 {
			y.Lead = "It never lets its only pod be taken down."
		}
		y.fix(fixAllow, "there are more pods than it wants up, or it wants fewer")
	default:
		y.Lead = "No pod it covers may be taken down right now."
	}
	tone := toneWarn
	if st.CurrentHealthy < st.DesiredHealthy {
		tone = toneBad
	}
	y.fact(tone, count, rule, src, "")
	w.podFacts(y, bad, fixAllow)
	// Evictions ask the budget; a controller that deletes a pod itself does not.
	var nodes []string
	seen, waits := map[string]bool{}, ""
	for _, p := range pods {
		n := p.spec.NodeName
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		x := w.nodeOf(n)
		if x != nil && x.lost() {
			continue // nobody drains a node that does not answer
		}
		nodes = append(nodes, n)
		if x != nil && x.cordon {
			waits = n
		}
	}
	if len(nodes) > 0 {
		d := "A rolling restart has to wait for the same pod"
		if len(bad) == 0 {
			d = "Kubernetes refuses to evict its pods"
		}
		y.fact(toneWarn, "It holds up a drain of "+whyList(nodes, 4), d, "worked out from where its pods run", "")
	}
	if waits != "" {
		d := "A drain of it would be waiting here"
		for _, p := range bad {
			if p.spec.NodeName == "" && w.homeOf(p) == waits {
				d += ", and for ever: " + p.name + ", the pod that is down, can only start on that node"
			}
		}
		y.fact(toneWarn, waits+" is cordoned and still has one of its pods", d, "node spec.unschedulable", whyUIDOf(w.m.find("Node", "", waits)))
	}
	return y
}

// ---------------------------------------------------------------- stuck

// How long something may stand still before the board says so.
const (
	k8sStuckPending     = 5 * time.Minute  // a pod no node takes, a claim without a volume
	k8sStuckCreating    = 3 * time.Minute  // a pod with a node and no running container
	k8sStuckTerminating = 2 * time.Minute  // past the time it was given to stop
	k8sStuckStopping    = 5 * time.Minute  // asked to stop, however long it was given
	k8sStuckAllReady    = 5 * time.Minute  // not settled though every pod below it is ready
	k8sStuckRollout     = 10 * time.Minute // a workload short of pods with no pod changing
	k8sStuckJob         = time.Minute      // a Job without a pod
	k8sStuckStatus      = 10 * time.Minute // a status not written while the object is not ready
	k8sStuckGeneration  = 2 * time.Minute  // a change to the settings the operator has not taken in

	k8sStatusIntervals    = 5 // this many times its usual interval is long for an operator
	k8sStatusIntervalsMin = 3 // intervals seen before "usual" means anything
	k8sStuckStatusMin     = 2 * time.Minute
)

func (w *k8sWhyer) stuckNotes(out map[string][]k8sNote) {
	writes, moved := w.recentWrites()
	for i := range w.m.Items {
		it := &w.m.Items[i]
		if text, detail := w.stuck(it, writes, moved); text != "" {
			uid := k8sUID(it)
			out[uid] = append(out[uid], k8sNote{Kind: "stuck", Text: text, Detail: detail})
		}
	}
}

// recentWrites reads the journal once: when each object changed by itself, and when anything of
// it changed at all. Both are empty on a capture.
func (w *k8sWhyer) recentWrites() (status map[string][]int64, any map[string]int64) {
	status, any = map[string][]int64{}, map[string]int64{}
	for i := range w.m.Recent {
		e := &w.m.Recent[i]
		if e.UID == "" || (e.Op != jMod && e.Op != jAdd) {
			continue
		}
		any[e.UID] = e.T
		if e.Op == jMod && !e.Spec {
			status[e.UID] = append(status[e.UID], e.T)
		}
	}
	return status, any
}

// stuckFor words one note, "" when it has not been long enough.
func (w *k8sWhyer) stuckFor(what, ts string, limit time.Duration, detail string) (string, string) {
	d, ok := w.since(ts)
	if !ok || d < limit {
		return "", ""
	}
	return what + " for " + whyDur(d), detail
}

func (w *k8sWhyer) stuck(it *k3dRawItem, writes map[string][]int64, moved map[string]int64) (text, detail string) {
	uid, kind := k8sUID(it), strings.ToLower(it.Kind)
	if del := it.Metadata.DeletionTimestamp; del != "" {
		asked, grace := whyAsked(it)
		if over := w.m.At.Sub(whyTime(del)); over < k8sStuckTerminating {
			if d, ok := w.since(asked); !ok || d < k8sStuckStopping {
				return "", ""
			}
			return w.stuckFor("Terminating", asked, 0, "It was given "+whyDur(grace)+" to stop, and is still at it.")
		}
		return w.stuckFor("Terminating", asked, 0, "Its time to stop is over, and it is still here.")
	}
	switch kind {
	case "pod":
		p := w.podOf(it)
		if p.st.Phase != "Pending" || len(p.spec.SchedulingGates) > 0 {
			return "", ""
		}
		c, _ := whyCondition(p.conds, "PodScheduled")
		since := orDefault(c.At, it.Metadata.CreationTimestamp)
		if p.spec.NodeName == "" {
			return w.stuckFor("Pending", since, k8sStuckPending, "No node has taken it in that time.")
		}
		return w.stuckFor("Starting", since, k8sStuckCreating, "It has a node, and its containers do not run yet.")
	case "persistentvolumeclaim":
		if whyPhase(it) != "Pending" {
			return "", ""
		}
		if len(w.related(uid, edgeMounts, "Pod", true)) == 0 {
			for _, e := range w.eventsOf(it) {
				if e.Reason == "WaitForFirstConsumer" {
					return "", "" // it waits for a pod by design
				}
			}
		}
		return w.stuckFor("Pending", it.Metadata.CreationTimestamp, k8sStuckPending, "It has had no volume in that time.")
	case "statefulset", "deployment", "daemonset":
		r := whyReplicas(it)
		if r.want == 0 || (r.ready >= r.want && r.updated >= r.want) {
			return "", ""
		}
		if c, ok := whyCondition(whyConditions(it), "Progressing"); ok && c.Reason == "ProgressDeadlineExceeded" {
			return "Rollout timed out", "Kubernetes itself gave up waiting for this rollout."
		}
		return w.stuckFor("No progress", w.lastMove(it, moved), k8sStuckRollout, "It is short of pods, and none of its pods has changed state in that time.")
	case "job":
		var st struct {
			Active, Succeeded, Failed int
			StartTime, CompletionTime string
		}
		json.Unmarshal(it.Status, &st)
		var spec struct{ Suspend bool }
		json.Unmarshal(it.Spec, &spec)
		if spec.Suspend || st.Active > 0 || st.CompletionTime != "" || st.Succeeded > 0 {
			return "", ""
		}
		for _, c := range whyConditions(it) {
			if c.Status == "True" && (c.Type == "Failed" || c.Type == "Complete") {
				return "", ""
			}
		}
		since := orDefault(st.StartTime, it.Metadata.CreationTimestamp)
		for _, p := range w.podsUnder(uid) { // between two tries it waits on purpose, up to 6 minutes
			if whyTime(w.podEndedAt(p)).After(whyTime(since)) {
				since = w.podEndedAt(p)
			}
		}
		limit := k8sStuckJob
		if st.Failed > 0 {
			limit = 7 * time.Minute
		}
		return w.stuckFor("No pod", since, limit, "The Job has made no pod in that time.")
	}
	// Kubernetes writes a status of its own kinds only when it changes: an old one says nothing.
	if k8sBuiltinGroup(k8sGroupOf(it)) || k8sKindRule(it) != nil || k3dStatelessKinds[kind] {
		return "", ""
	}
	return w.stuckStatus(it, writes[uid])
}

// lastMove is the newest change of a workload or a pod of it: from the journal, or from the
// times the pods themselves carry.
func (w *k8sWhyer) lastMove(it *k3dRawItem, moved map[string]int64) string {
	last := whyTime(it.Metadata.CreationTimestamp)
	see := func(t time.Time) {
		if t.After(last) {
			last = t
		}
	}
	for _, c := range whyConditions(it) {
		see(whyTime(c.At))
		see(whyTime(c.Beat))
	}
	see(whyMilli(moved[k8sUID(it)]))
	for _, p := range w.podsUnder(k8sUID(it)) {
		see(whyTime(p.it.Metadata.CreationTimestamp))
		for _, c := range p.conds {
			// A pod that crashes and starts again moves, but gets nowhere.
			if p.ready() || c.Type == "PodScheduled" || c.Type == "Initialized" {
				see(whyTime(c.At))
			}
		}
	}
	return last.UTC().Format(time.RFC3339Nano)
}

func whyMilli(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

// stuckStatus says that an operator went quiet about an object it has not finished with.
func (w *k8sWhyer) stuckStatus(it *k3dRawItem, writes []int64) (string, string) {
	var st map[string]any
	json.Unmarshal(it.Status, &st)
	at, _ := whyStatusWritten(it)
	if o, _ := st["observedGeneration"].(float64); o > 0 && int64(o) < it.Metadata.Generation {
		if text, d := w.stuckFor("Last change not taken in", whySpecWritten(it), k8sStuckGeneration, "The settings were changed, and the operator has not acted on it."); text != "" {
			return text, d
		}
	}
	if y := w.why(k8sUID(it)); y == nil || y.Healthy || whyPaused(it) {
		return "", "" // a finished object needs no writing
	}
	_, word := whyState(st)
	if t := k3dWordTone(word); t == toneBad || t == toneDone || (t == toneOK && word != "") {
		return "", ""
	}
	if since := w.allReadySince(it); since != "" && len(w.podsUnder(k8sUID(it))) > 0 {
		all := true
		for _, p := range w.podsUnder(k8sUID(it)) {
			all = all && (p.ready() || p.owner() == "Job" || p.st.Phase == "Succeeded")
		}
		if spec := whySpecWritten(it); whyTime(spec).After(whyTime(since)) {
			since = spec
		}
		if all {
			if text, d := w.stuckFor("Not settled", since, k8sStuckAllReady, "It still says "+word+", though every pod below it has been ready all that time."); text != "" {
				return text, d
			}
		}
	}
	limit := k8sStuckStatus
	if n := len(writes); n > k8sStatusIntervalsMin {
		usual := time.Duration((writes[n-1]-writes[0])/int64(n-1)) * time.Millisecond
		limit = whyMin(whyMax(k8sStatusIntervals*usual, k8sStuckStatusMin), k8sStuckStatus)
		if whyMilli(writes[n-1]).After(whyTime(at)) {
			at = whyMilli(writes[n-1]).UTC().Format(time.RFC3339Nano)
		}
	}
	return w.stuckFor("Status not written", at, limit, "It is not ready, and its operator has written nothing about it in that time.")
}
