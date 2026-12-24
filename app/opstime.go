package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	yamlv3 "go.yaml.in/yaml/v3"
)

// opstime.go: what a capture remembers, on one clock. A capture is one instant, but its objects carry
// creation times and conditions, its containers their last run, its events an hour, and its logs all
// they have. Every one of them becomes an opsMoment with the line it was read from.
//
//	opstime.go       the moments of the objects, containers, events, backups and certificates
//	opstimeroll.go   rollouts, and what was replaced in place
//	opstimelog.go    the logs, the summaries and the database's own state
//	opstimelane.go   the lanes and their bars
//	opstimeorder.go  what the order shows, and GET /api/opsummary/timeline

// opsTimeRead is a capture's whole timeline, made once.
type opsTimeRead struct {
	c       *opsCase
	x       *opsExtra
	End     int64 // the capture
	moments []opsMoment
	lanes   []*opsLane
	thin    string
	thinAt  int64

	laneBy   map[string]*opsLane
	children map[string][]*opsObj // owner's address → what it owns
	borns    map[*opsObj]opsBorn
	madeBy   map[string]k8sEvent // "ns/name" → the event that says it was made
	extraAt  map[string]int      // address → the line of its creation time in objects.json
	mu       sync.Mutex          // split, once the timeline is made
	split    map[string][]string
	node     *yamlv3.Node // of nodeOf: an object is cited several times in a row
	nodeOf   *opsObj
	clusters map[string]string // address → cluster
	replaced map[string]bool   // ConfigMaps and Secrets whose change is known already
	used     map[string]bool   // ConfigMaps and Secrets the clusters' pods use
	phases   map[string][]opsTimePhase
	spoke    map[string]int64 // "ns/pod" → the last record of its database's log
	said     map[string][]opsTimeSaid
}

type opsTimeHit struct {
	at   int64
	file string
	line int // as CiteLine takes it
}

func opsTimeOf(c *opsCase) *opsTimeRead {
	return opsMemo(c, "timeline", func() *opsTimeRead {
		r := &opsTimeRead{c: c, x: opsExtraOf(c.Files), End: c.At.UnixMilli(), laneBy: map[string]*opsLane{}, children: map[string][]*opsObj{},
			borns: map[*opsObj]opsBorn{}, split: map[string][]string{}, clusters: map[string]string{}, replaced: map[string]bool{},
			used: map[string]bool{}, phases: map[string][]opsTimePhase{}, spoke: map[string]int64{}, said: map[string][]opsTimeSaid{}}
		r.index()
		for _, o := range c.Objs {
			r.object(o)
		}
		for _, o := range c.Kind("StatefulSet", "Deployment") {
			r.rollouts(o)
		}
		r.resourceVersions()
		r.events()
		r.certificates()
		r.logs()
		r.states()
		r.summaries()
		r.finish()
		return r
	})
}

func opsMomentsOf(c *opsCase) []opsMoment { return opsTimeOf(c).moments }

func (r *opsTimeRead) index() {
	c := r.c
	for _, o := range c.Objs {
		for _, w := range o.Metadata.OwnerReferences {
			for _, ns := range []string{o.Metadata.Namespace, ""} {
				up := c.byRef[k8sRefKey(w.Kind, ns, w.Name)]
				if up == nil || (w.UID != "" && up.Metadata.UID != "" && w.UID != up.Metadata.UID) {
					continue
				}
				k := opsAddr(up)
				r.children[k] = append(r.children[k], o)
				break
			}
		}
		if o.Kind == "Pod" && !isSystemNamespace(o.Metadata.Namespace) {
			for _, u := range c.To(o, edgeUses) {
				if u.Kind == "ConfigMap" || u.Kind == "Secret" {
					r.used[opsAddr(u)] = true
				}
			}
		}
	}
	r.madeBy = map[string]k8sEvent{}
	for _, e := range c.Moment.Events {
		m := opsMadeWords.FindStringSubmatch(e.Message)
		if m == nil || !strings.Contains(" ScalingReplicaSet SuccessfulCreate ", " "+e.Reason+" ") {
			continue
		}
		k := e.Namespace + "/" + m[1]
		if old, ok := r.madeBy[k]; !ok || e.Last > old.Last && e.Reason != "ScalingReplicaSet" {
			r.madeBy[k] = e
		}
	}
	if r.x != nil {
		r.extraAt = map[string]int{}
		kind, ns := "", ""
		name := ""
		for i, l := range c.Lines(opsExtraDir + "objects.json") {
			k, v, ok := strings.Cut(strings.TrimSpace(l), ": ")
			if !ok {
				continue
			}
			v = strings.Trim(v, `",`)
			switch k {
			case `"apiVersion"`:
				kind, ns, name = "", "", ""
			case `"kind"`:
				kind = v
			case `"ns"`:
				ns = v
			case `"name"`:
				name = v
			case `"created"`:
				r.extraAt[k8sRefKey(kind, ns, name)] = i + 1
			}
		}
	}
}

var opsMadeWords = regexp.MustCompile(`(?i)(?:scaled up replica set|created pod:|created job|create Claim|create Pod) ([a-z0-9][a-z0-9.\-]*)`)

func opsAddr(o *opsObj) string {
	return k8sRefKey(o.Kind, o.Metadata.Namespace, o.Metadata.Name)
}

// clusterOf is ClusterOf, remembered: a capture has thousands of moments and a few hundred objects.
func (r *opsTimeRead) clusterOf(ref *opsRef) string {
	if ref == nil {
		return ""
	}
	if isSystemNamespace(ref.NS) || ref.Kind == "Node" {
		return ""
	}
	k := k8sRefKey(ref.Kind, ref.NS, ref.Name)
	id, ok := r.clusters[k]
	if !ok {
		id = r.c.ClusterOf(&opsRef{Kind: ref.Kind, NS: ref.NS, Name: ref.Name})
		r.clusters[k] = id
	}
	return id
}

// opsTimeFirst: a record older than this is a clock that was never set.
var opsTimeFirst = time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli()

// opsTimeLate: the collector works for minutes after the newest event it lists.
const opsTimeLate = 15 * 60 * 1000

func (r *opsTimeRead) add(m opsMoment) {
	if m.At < opsTimeFirst || m.At > r.c.At.UnixMilli()+opsTimeLate || m.Lane == "" {
		return
	}
	if m.Trust == "" {
		m.Trust = opsRecorded
	}
	if m.Tone == "" {
		m.Tone = "none"
	}
	if m.End < m.At {
		m.End = 0
	}
	m.cluster = r.clusterOf(m.Obj)
	if m.Cite != nil {
		m.Cite.At = m.At
	}
	r.moments = append(r.moments, m)
}

// ---------------------------------------------------------------- citing

// lineOf is the line of a field, as opsCase.fieldLine finds it, but an object's text is read once.
func (r *opsTimeRead) lineOf(o *opsObj, p string) (int, string) {
	if o.File == "" || o.Line == 0 {
		return 0, ""
	}
	if r.nodeOf != o {
		raw, ok := r.split[o.File]
		if !ok {
			raw = strings.Split(string(r.c.Files[o.File]), "\n")
			r.split[o.File] = raw
		}
		r.node, r.nodeOf = nil, o
		var doc yamlv3.Node
		if o.End <= len(raw) && yamlv3.Unmarshal([]byte(strings.Join(raw[o.Line-1:o.End], "\n")), &doc) == nil && len(doc.Content) > 0 {
			n := doc.Content[0]
			if n.Kind == yamlv3.SequenceNode && len(n.Content) > 0 {
				n = n.Content[0]
			}
			r.node = n
		}
	}
	if r.node == nil {
		return o.Line, ""
	}
	n, key := r.node, r.node
	for _, s := range opsSteps(p) {
		var next, k *yamlv3.Node
		if i, err := strconv.Atoi(strings.Trim(s, "[]")); err == nil && strings.HasPrefix(s, "[") {
			if n.Kind == yamlv3.SequenceNode && i < len(n.Content) {
				next, k = n.Content[i], n.Content[i]
			}
		} else if n.Kind == yamlv3.MappingNode {
			for j := 0; j+1 < len(n.Content); j += 2 {
				if n.Content[j].Value == s {
					k, next = n.Content[j], n.Content[j+1]
				}
			}
		}
		if next == nil {
			break
		}
		n, key = next, k
	}
	if key == r.node {
		return o.Line + opsNameLine(key) - 1, o.Metadata.Name
	}
	if n.Kind == yamlv3.ScalarNode && n != key {
		return o.Line + key.Line - 1, key.Value + ": " + n.Value
	}
	return o.Line + key.Line - 1, key.Value
}

func (r *opsTimeRead) cite(o *opsObj, p, claim string) *opsCite {
	line, mark := r.lineOf(o, p)
	ct := r.c.CiteLine(o.File, line, mark, claim)
	ct.Obj, ct.Path = o.Ref(), p
	return &ct
}

// say is a text of the cluster as it is shown: one line, masked, not endless.
func opsTimeText(s string) string {
	return opsAround(k8sMaskText(k8sMaskLine(strings.Join(strings.Fields(s), " "))), "", 320)
}

// ---------------------------------------------------------------- when an object was made

type opsBorn struct {
	at    int64
	trust string
	text  string
	cite  *opsCite
}

// bornOf is when an object was made. percona-toolkit 3.7 leaves creation times out of every object, so
// what DBCanvas wrote beside it is asked next, then the event that reports its creation, then its node.
func (r *opsTimeRead) bornOf(o *opsObj) opsBorn {
	if b, ok := r.borns[o]; ok {
		return b
	}
	b := opsBorn{trust: opsRecorded, text: "Created"}
	who := opsTimeWho(o)
	if b.at = o.Created(); b.at > 0 {
		b.cite = r.cite(o, "metadata.creationTimestamp", who+" was created")
	} else if x := r.x.Obj(o.Kind, o.Metadata.Namespace, o.Metadata.Name); x != nil && opsMS(x.Created) > 0 {
		b.at = opsMS(x.Created)
		ct := r.c.CiteLine(opsExtraDir+"objects.json", r.extraAt[opsAddr(o)], "", who+" was created")
		ct.Obj = o.Ref()
		b.cite = &ct
	} else if e, ok := r.madeBy[o.Metadata.Namespace+"/"+o.Metadata.Name]; ok && r.madeKind(e, o.Kind) {
		b.at = opsMS(e.Last)
		if e.Reason == "ScalingReplicaSet" {
			b.at = opsMS(e.First)
		}
		ct := r.c.CiteEvent(e, who+" was created")
		b.cite = &ct
	} else if at := opsMS(o.Str("status.startTime")); at > 0 && (o.Kind == "Pod" || o.Kind == "Job") {
		b.at, b.text = at, "Accepted by its node"
		if o.Kind == "Job" {
			b.text = "Started"
		}
		b.cite = r.cite(o, "status.startTime", who+" began")
	}
	r.borns[o] = b
	return b
}

// madeKind: "create Claim data-x Pod x" and "create Pod x" are written by the same StatefulSet.
func (r *opsTimeRead) madeKind(e k8sEvent, kind string) bool {
	switch kind {
	case "Pod":
		return e.Reason == "SuccessfulCreate" && !strings.Contains(strings.ToLower(e.Message), "create claim") && e.Kind != "CronJob"
	case "PersistentVolumeClaim":
		return strings.Contains(strings.ToLower(e.Message), "create claim")
	case "ReplicaSet":
		return e.Reason == "ScalingReplicaSet"
	case "Job":
		return e.Kind == "CronJob"
	}
	return false
}

// ---------------------------------------------------------------- objects

// opsQuietKinds are the cluster's own furniture: when they appeared is told, their conditions are not.
var opsQuietKinds = map[string]bool{"CustomResourceDefinition": true, "APIService": true, "FlowSchema": true, "PriorityLevelConfiguration": true,
	"Lease": true, "EndpointSlice": true, "Endpoints": true, "Namespace": true, "ServiceCIDR": true, "IPAddress": true}

func opsTimeWho(o *opsObj) string {
	if o.Kind == "Pod" || o.Kind == "Node" || k8sIsDatabaseKind(o.Kind) {
		return o.Metadata.Name
	}
	return o.Kind + " " + o.Metadata.Name
}

func opsIsRun(kind string) bool {
	k := strings.ToLower(kind)
	return !k8sIsDatabaseKind(kind) && (strings.Contains(k, "backup") || strings.Contains(k, "restore")) && !strings.Contains(k, "storage")
}

func (r *opsTimeRead) object(o *opsObj) {
	if o.Kind == "Event" {
		return
	}
	lane, who, ref := r.laneOf(o), opsTimeWho(o), o.Ref()
	// A revision is told with the workload it is of.
	if owner := r.ownerOf(o); o.Kind != "ReplicaSet" && o.Kind != "ControllerRevision" || owner == nil {
		if b := r.bornOf(o); b.at > 0 {
			tone := "none"
			switch {
			case isSystemNamespace(o.Metadata.Namespace):
			case k8sIsDatabaseKind(o.Kind), opsIsRun(o.Kind), slices.Contains([]string{"ConfigMap", "Secret", "StatefulSet", "Deployment"}, o.Kind) && o.Metadata.Name != "kube-root-ca.crt":
				tone = "change"
			}
			r.add(opsMoment{At: b.at, Lane: lane, Kind: "created", Tone: tone, Text: b.text, Who: who, Trust: b.trust, Obj: ref, Cite: b.cite, From: "object"})
		}
	}
	if at := opsDeletedAt(o); at > 0 {
		r.add(opsMoment{At: at, Lane: lane, Kind: "state", Tone: "warn", Text: "Asked to be deleted, and still there at the capture", Who: who, Obj: ref,
			Cite: r.cite(o, "metadata.deletionTimestamp", who+" is being deleted"), From: "object"})
	}
	if !opsQuietKinds[o.Kind] {
		r.conditions(o, lane, who)
	}
	switch {
	case o.Kind == "Pod":
		r.containers(o, lane)
	case o.Kind == "Lease":
		r.lease(o)
	case opsIsRun(o.Kind):
		r.run(o, lane, who)
	case o.Kind == "CronJob":
		for _, f := range [][2]string{{"lastScheduleTime", "Last started a Job"}, {"lastSuccessfulTime", "Its Job last succeeded"}} {
			if at := opsMS(o.Str("status." + f[0])); at > 0 {
				r.add(opsMoment{At: at, Lane: lane, Kind: "backup", Tone: "change", Text: f[1], Who: who, Obj: ref, Cite: r.cite(o, "status."+f[0], f[1]), From: "object"})
			}
		}
	case k8sIsDatabaseKind(o.Kind):
		if s := opsCRState(o); s != "" {
			p := "status.state"
			if o.Str(p) == "" {
				if p = "status.status"; o.Str(p) == "" {
					p = "status.phase"
				}
			}
			r.add(opsMoment{At: r.End, Lane: lane, Kind: "state", Tone: opsStateTone(s), Text: "At the capture its state is " + s, Who: who, Obj: ref, Cite: r.cite(o, p, who+" is "+s), From: "object"})
		}
	}
	r.managers(o, lane, who)
}

func opsCRState(o *opsObj) string {
	return firstNonEmpty(o.Str("status.state"), o.Str("status.status"), o.Str("status.phase"))
}

// opsStateTone reads a database resource's word for itself.
func opsStateTone(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	switch {
	case s == "":
		return "none"
	case s == "ready", strings.Contains(s, "healthy") && !strings.Contains(s, "un"), s == "running", s == "up":
		return "good"
	case strings.Contains(s, "error"), strings.Contains(s, "fail"), strings.Contains(s, "unhealthy"), strings.Contains(s, "unrecoverable"):
		return "bad"
	case s == "paused", s == "suspended", s == "unknown", s == "stopped":
		return "none"
	}
	return "warn"
}

// opsStateWords are the conditions by which Percona's operators keep a resource's states.
var opsStateWords = map[string]bool{"ready": true, "initializing": true, "error": true, "stopping": true, "paused": true, "unknown": true, "init": true}

func (r *opsTimeRead) conditions(o *opsObj, lane, who string) {
	born := r.bornOf(o).at
	ready := map[string]string{} // Ready's time and status: ContainersReady repeats it
	list := opsList(o.Get("status.conditions"))
	for _, cd := range list {
		if opsText1(cd["type"]) == "Ready" {
			ready[opsText1(cd["lastTransitionTime"])+opsText1(cd["status"])] = "y"
		}
	}
	for i, cd := range list {
		typ, status, reason := opsText1(cd["type"]), opsText1(cd["status"]), opsText1(cd["reason"])
		field := "lastTransitionTime"
		at := opsMS(opsText1(cd[field]))
		if at == 0 {
			field = "lastUpdateTime"
			at = opsMS(opsText1(cd[field]))
		}
		if at == 0 || typ == "ContainersReady" && ready[opsText1(cd["lastTransitionTime"])+status] != "" || typ == "SuccessCriteriaMet" {
			continue
		}
		tone, text := opsConditionTone(o, typ, status, reason, at-born), typ
		switch {
		case k8sIsDatabaseKind(o.Kind) && opsStateWords[strings.ToLower(typ)] && status == "True":
			text = "State became " + strings.ToLower(typ)
		case k8sIsDatabaseKind(o.Kind) && opsStateWords[strings.ToLower(typ)]:
			text = "State is no longer " + strings.ToLower(typ)
		case status != "":
			text = typ + ": " + status
		}
		if reason != "" && !strings.EqualFold(reason, typ) {
			text += " (" + reason + ")"
		}
		if msg := opsTimeText(opsText1(cd["message"])); msg != "" {
			text += ". " + msg
		}
		r.add(opsMoment{At: at, Lane: lane, Kind: "condition", Tone: tone, Text: text, Who: who, Obj: o.Ref(),
			Cite: r.cite(o, fmt.Sprintf("status.conditions[%d].%s", i, field), strings.TrimSpace(who+": "+typ+" "+status)), From: "condition"})
	}
}

// opsConditionTone: age is how long after the object's creation the condition changed.
func opsConditionTone(o *opsObj, typ, status, reason string, age int64) string {
	t := strings.ToLower(typ)
	yes, no := status == "True", status == "False"
	switch {
	case o.Kind == "Node":
		if typ == "Ready" {
			if yes {
				return "good"
			}
			return "bad"
		}
		if yes {
			return "bad"
		}
		return "none"
	case o.Kind == "Pod":
		switch {
		case reason == "PodCompleted":
			return "none"
		case typ == "PodScheduled" && no:
			return "bad"
		case typ == "Ready" && yes:
			return "good"
		case (typ == "Ready" || typ == "ContainersReady") && no && age > 30e3:
			return "bad"
		case typ == "DisruptionTarget" && yes:
			return "warn"
		}
		return "none"
	case k8sIsDatabaseKind(o.Kind) && opsStateWords[t]:
		if yes {
			return opsStateTone(t)
		}
		if t == "ready" {
			return "warn"
		}
		return "none"
	case yes && (strings.Contains(t, "fail") || strings.Contains(t, "error") || strings.Contains(t, "degraded")):
		return "bad"
	case yes && (t == "ready" || t == "available" || t == "complete" || t == "bound"):
		return "good"
	case no && (t == "ready" || t == "available"), no && t == "progressing":
		return "bad"
	}
	return "none"
}

// containers tells the starts and ends of a pod's containers: the present run and the one before it.
func (r *opsTimeRead) containers(o *opsObj, lane string) {
	pod := o.Metadata.Name
	for _, g := range []string{"initContainerStatuses", "containerStatuses"} {
		for i, cs := range opsList(o.Get("status." + g)) {
			name := opsText1(cs["name"])
			ref := o.Ref()
			ref.Container = name
			word := "Container " + name
			if g == "initContainerStatuses" {
				word = "Init container " + name
			}
			restarts, _ := strconv.Atoi(opsText1(cs["restartCount"]))
			base := fmt.Sprintf("status.%s[%d].", g, i)
			for _, st := range []string{"lastState", "state"} {
				one, _ := cs[st].(map[string]any)
				if run, ok := one["running"].(map[string]any); ok {
					text := word + " started"
					if restarts > 0 {
						text += ", after " + opsTimes(restarts, "restart")
					}
					r.add(opsMoment{At: opsMS(opsText1(run["startedAt"])), Lane: lane, Kind: "start", Text: text, Who: pod, Obj: ref,
						Cite: r.cite(o, base+st+".running.startedAt", word+" of "+pod+" started"), From: "container"})
				}
				if end, ok := one["terminated"].(map[string]any); ok {
					from, to := opsMS(opsText1(end["startedAt"])), opsMS(opsText1(end["finishedAt"]))
					code, reason := opsText1(end["exitCode"]), opsText1(end["reason"])
					r.add(opsMoment{At: from, Lane: lane, Kind: "start", Text: word + " started", Who: pod, Obj: ref,
						Cite: r.cite(o, base+st+".terminated.startedAt", word+" of "+pod+" started"), From: "container"})
					text := word + " ended: " + orDefault(reason, "no reason given") + ", exit code " + code
					if from > 0 && to > from {
						text += ", after " + opsTimeSpan(to-from)
					}
					if msg := opsTimeText(opsText1(end["message"])); msg != "" {
						text += ". " + msg
					}
					r.add(opsMoment{At: to, Lane: lane, Kind: "exit", Tone: opsExitTone(code, reason), Text: text, Who: pod, Obj: ref,
						Cite: r.cite(o, base+st+".terminated.finishedAt", word+" of "+pod+" ended: "+reason), From: "container"})
				}
				if wait, ok := one["waiting"].(map[string]any); ok && st == "state" {
					reason := opsText1(wait["reason"])
					text := word + " is waiting at the capture: " + orDefault(reason, "no reason given")
					if msg := opsTimeText(opsText1(wait["message"])); msg != "" {
						text += ". " + msg
					}
					r.add(opsMoment{At: r.End, Lane: lane, Kind: "state", Tone: opsWaitTone(reason), Text: text, Who: pod, Obj: ref,
						Cite: r.cite(o, base+"state.waiting.reason", word+" of "+pod+" waits: "+reason), From: "container"})
				}
			}
		}
	}
}

func opsExitTone(code, reason string) string {
	switch {
	case code == "0":
		return "none"
	case code == "143" && reason != "OOMKilled": // asked to stop, and it did
		return "warn"
	}
	return "bad"
}

func opsWaitTone(reason string) string {
	if reason == "" || reason == "PodInitializing" || reason == "ContainerCreating" {
		return "warn"
	}
	return "bad"
}

// lease: who leads an operator, and since when.
func (r *opsTimeRead) lease(o *opsObj) {
	at, who := opsMS(o.Str("spec.acquireTime")), o.Str("spec.holderIdentity")
	pod, _, _ := strings.Cut(who, "_")
	p := r.c.Obj("Pod", o.Metadata.Namespace, pod)
	if at == 0 || p == nil || !opsIsOperator(p) {
		return
	}
	r.add(opsMoment{At: at, Lane: r.laneOf(p), Kind: "state", Text: "Took the lease: from here on it is the operator that acts", Who: pod, Obj: p.Ref(),
		Cite: r.cite(o, "spec.acquireTime", pod+" took the lease "+o.Metadata.Name), From: "object"})
}

// ---------------------------------------------------------------- backups and restores

// opsTimeAny reads the times operators write: RFC 3339, and pgBackRest's own.
func opsTimeAny(s string) int64 {
	if at := opsMS(s); at > 0 {
		return at
	}
	for _, l := range []string{"2006-01-02 15:04:05.999999-0700", "2006-01-02 15:04:05-07", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(l, s); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}

type opsTimeRun struct {
	from, to int64 // to 0: when it ended is not written
	state    string
	tone     string
}

func opsRunOf(o *opsObj, born int64) opsTimeRun {
	v := opsTimeRun{state: firstNonEmpty(o.Str("status.state"), o.Str("status.phase"), o.Str("status.status")), tone: "change"}
	for _, f := range []string{"start", "startedAt", "startTime"} {
		if at := opsTimeAny(o.Str("status." + f)); at > 0 && v.from == 0 {
			v.from = at
		}
	}
	if v.from == 0 {
		v.from = born
	}
	for _, f := range opsRunEnds {
		if at := opsTimeAny(o.Str("status." + f)); at > 0 && v.to == 0 {
			v.to = at
		}
	}
	switch s := strings.ToLower(v.state); {
	case s == "succeeded", s == "ready", s == "completed", s == "complete":
		v.tone = "good"
	case strings.Contains(s, "fail"), strings.Contains(s, "error"), s == "rejected":
		v.tone = "bad"
	}
	return v
}

var opsRunEnds = []string{"completed", "completedAt", "stoppedAt", "finishedAt", "completionTime"}

// runOf is a backup or a restore as a stretch of time: when its Job began stands in for its own start.
func (r *opsTimeRead) runOf(o *opsObj) opsTimeRun {
	born := r.bornOf(o).at
	if born == 0 {
		for _, j := range r.c.From(o, edgeMadeBy) {
			if at := r.bornOf(j).at; at > 0 && (born == 0 || at < born) {
				born = at
			}
		}
	}
	return opsRunOf(o, born)
}

func (r *opsTimeRead) run(o *opsObj, lane, who string) {
	v := r.runOf(o)
	word := "Backup"
	if strings.Contains(strings.ToLower(o.Kind), "restore") {
		word = "Restore"
	}
	who = strings.ToLower(word) + " " + o.Metadata.Name
	add := func(f, text, tone string) {
		if at := opsTimeAny(o.Str("status." + f)); at > 0 {
			r.add(opsMoment{At: at, Lane: lane, Kind: "backup", Tone: tone, Text: text, Who: who, Obj: o.Ref(), Cite: r.cite(o, "status."+f, who+": "+text), From: "object"})
		}
	}
	for _, f := range []string{"start", "startedAt", "startTime"} {
		add(f, word+" started", "change")
	}
	why := opsTimeText(firstNonEmpty(o.Str("status.error"), o.Str("status.stateDescription"), o.Str("status.comments"), o.Str("status.message")))
	if why != "" {
		why = ". " + why
	}
	for _, f := range opsRunEnds {
		add(f, word+" ended: "+orDefault(v.state, "no state given")+why, v.tone)
	}
	add("latestRestorableTime", "The newest point it can be restored to", "none")
	if v.to == 0 && v.state != "" {
		text := "At the capture its state is " + v.state + why
		if v.tone == "bad" {
			text += ". When it ended is not written"
		}
		r.add(opsMoment{At: r.End, Lane: lane, Kind: "state", Tone: v.tone, Text: text, Who: who, Obj: o.Ref(), Cite: r.cite(o, "status.state", who+" is "+v.state), From: "object"})
	}
}

// ---------------------------------------------------------------- events

var opsBadReasons = map[string]bool{"BackOff": true, "Failed": true, "FailedScheduling": true, "OOMKilling": true, "SystemOOM": true, "Evicted": true, "FailedMount": true,
	"FailedAttachVolume": true, "FailedCreate": true, "FailedBinding": true, "ProvisioningFailed": true, "NodeNotReady": true, "BackoffLimitExceeded": true,
	"FailedCreatePodSandBox": true, "FullClusterCrashDetected": true, "ErrImageNeverPull": true, "InspectFailed": true, "FailedPostStartHook": true}

func opsEventTone(e k8sEvent) string {
	switch {
	case opsBadReasons[e.Reason] && e.Type == "Warning", e.Reason == "NodeNotReady":
		return "bad"
	case e.Type == "Warning":
		return "warn"
	case e.Reason == "NodeNotSchedulable", e.Reason == "NodeSchedulable", e.Reason == "ScalingReplicaSet", e.Reason == "SuccessfulDelete", e.Reason == "SuccessfulCreate", e.Reason == "Preempted":
		return "change"
	}
	return "none"
}

func (r *opsTimeRead) events() {
	oldest := int64(0)
	for _, e := range r.c.Moment.Events {
		first, last := opsMS(e.First), opsMS(e.Last)
		if first == 0 {
			first = last
		}
		if last > 0 && (oldest == 0 || last < oldest) {
			oldest = last
		}
		ref := &opsRef{Kind: e.Kind, NS: e.Namespace, Name: e.Name, UID: e.ObjUID}
		if o := r.c.ByRef(ref); o != nil {
			ref = o.Ref()
		}
		who := e.Kind + " " + e.Name
		if e.Kind == "Pod" || e.Kind == "Node" || k8sIsDatabaseKind(e.Kind) {
			who = e.Name
		}
		ct := r.c.CiteEvent(e, "event "+e.Reason+" on "+who)
		text := e.Reason + ": " + opsTimeText(e.Message)
		if e.Kind == "Pod" {
			if name := r.eventPart(&ct); name != "" && !strings.Contains(e.Message, name) {
				text = e.Reason + " (" + name + "): " + opsTimeText(e.Message)
			}
		}
		m := opsMoment{At: first, End: last, Lane: r.eventLane(e), Kind: "event", Tone: opsEventTone(e), Text: text, Who: who, Obj: ref, Cite: &ct, From: "event"}
		if e.Count > 1 {
			m.Count = e.Count
		}
		r.add(m)
	}
	begin := r.begin("all", true)
	switch {
	case len(r.c.Moment.Events) == 0:
		r.thin = "There are no Kubernetes events in this capture: only the logs and the objects' own times speak."
	case begin > 0 && oldest-begin > 5*60*1000:
		r.thinAt = oldest
		r.thin = "Before " + opsClock(oldest, r.End) + " only the logs and the objects' own times speak: Kubernetes keeps events for about an hour."
	}
}

var opsFieldPath = regexp.MustCompile(`fieldPath: spec\.(?:initC|c)ontainers\{([^}]+)\}`)

// eventPart is the container an event is about, from the lines around the one that is cited.
func (r *opsTimeRead) eventPart(ct *opsCite) string {
	l := r.c.Lines(ct.File)
	for _, step := range []int{1, -1} {
		for n, k := ct.Line-1, 0; n >= 0 && n < len(l) && k < 40; n, k = n+step, k+1 {
			if m := opsFieldPath.FindStringSubmatch(l[n]); m != nil {
				return m[1]
			}
			if strings.HasPrefix(l[n], "- ") {
				if step < 0 || k > 0 {
					break
				}
			}
		}
	}
	return ""
}

// begin is the first moment that belongs to a cluster (pick, or any). objects leaves the logs out:
// a volume can hold the log of a cluster that was there before.
func (r *opsTimeRead) begin(pick string, objects bool) int64 {
	at := int64(0)
	for _, m := range r.moments {
		if m.cluster == "" || !opsIn(m.cluster, pick) || objects && (m.Kind == "log" || m.Kind == "event" || m.From == "certificate" || m.Who == "ConfigMap kube-root-ca.crt") {
			continue
		}
		if at == 0 || m.At < at {
			at = m.At
		}
	}
	return at
}

// opsClock is a time in a sentence: in UTC, which the page turns into its own zone, with its day when it is not the capture's.
func opsClock(ms, end int64) string {
	t, e := time.UnixMilli(ms).UTC(), time.UnixMilli(end).UTC()
	if t.Format("2006-01-02") == e.Format("2006-01-02") {
		return t.Format("15:04") + " UTC"
	}
	return t.Format("2006-01-02 15:04") + " UTC"
}

// ---------------------------------------------------------------- certificates

var opsCertLineRe = regexp.MustCompile(`^\s*Not (Before|After ?): (.+ GMT)$`)

// certificates are openssl's text, one file per Secret: when each was issued, and those that have ended.
func (r *opsTimeRead) certificates() {
	seen := map[string]bool{}
	for _, ct := range r.c.M.Certs {
		file := ct.Namespace + "/" + ct.Secret
		if seen[file] || isSystemNamespace(ct.Namespace) {
			continue
		}
		seen[file] = true
		ref := &opsRef{Kind: "Secret", NS: ct.Namespace, Name: ct.Secret}
		lane := r.otherLane(r.clusterOf(ref), ct.Namespace)
		entry := ""
		for i, l := range r.c.Lines(file) {
			if t := strings.TrimSpace(l); t != "" && !strings.ContainsAny(t, " :") && strings.HasSuffix(t, ".crt") {
				entry = t
			}
			m := opsCertLineRe.FindStringSubmatch(l)
			if m == nil {
				continue
			}
			t, err := time.Parse("Jan _2 15:04:05 2006 MST", m[2])
			if err != nil {
				continue
			}
			text, tone := "Certificate "+entry+" is valid from here", "none"
			if m[1] != "Before" {
				text, tone = "Certificate "+entry+" ended here", "bad"
			}
			at := t.UnixMilli()
			if at > r.End { // it ends after the capture: the Security tab counts the days
				continue
			}
			cite := r.c.CiteLine(file, i+1, strings.TrimSpace(l), text)
			cite.Obj = ref
			r.add(opsMoment{At: at, Lane: lane, Kind: "state", Tone: tone, Text: text, Who: "Secret " + ct.Secret, Obj: ref, Cite: &cite, From: "certificate"})
		}
	}
}

// ---------------------------------------------------------------- words

func opsTimes(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + one + "s"
}

// opsTimeSpan is a length of time with its second unit: "54 s", "18 min 5 s", "2 h 3 min", "3 d 4 h".
func opsTimeSpan(ms int64) string {
	s := (ms + 500) / 1000
	two := func(a int64, u string, b int64, v string) string {
		if b == 0 {
			return fmt.Sprintf("%d %s", a, u)
		}
		return fmt.Sprintf("%d %s %d %s", a, u, b, v)
	}
	switch {
	case s < 60:
		return fmt.Sprintf("%d s", s)
	case s < 3600:
		return two(s/60, "min", s%60, "s")
	case s < 86400:
		return two(s/3600, "h", s%3600/60, "min")
	}
	return two(s/86400, "d", s%86400/3600, "h")
}

// opsDeletedAt is when somebody asked for an object to be deleted, 0 when nobody did. Kubernetes writes
// the end of the grace period there.
func opsDeletedAt(o *opsObj) int64 {
	at := opsMS(o.Metadata.DeletionTimestamp)
	if n, err := strconv.ParseInt(opsText1(o.Get("metadata.deletionGracePeriodSeconds")), 10, 64); err == nil && at > 0 {
		at -= n * 1000
	}
	return at
}

// finish orders the moments, gives them their numbers and draws the lanes.
func (r *opsTimeRead) finish() {
	at := r.End
	for _, m := range r.moments { // the logs were read after the newest event, and a busy cluster goes on meanwhile
		if slices.Contains([]string{"log", "event", "exit", "condition", "start", "created"}, m.Kind) && m.From != "certificate" {
			r.End = max(r.End, m.At, m.End)
		}
	}
	rank := map[string]int{"rollout": 0, "change": 0, "created": 1, "condition": 2, "start": 3, "exit": 4, "backup": 5, "event": 6, "log": 7, "state": 8}
	for i := range r.moments {
		m := &r.moments[i]
		if m.At == at && m.Kind == "state" && m.From != "certificate" {
			m.At = r.End
			if m.Cite != nil {
				m.Cite.At = r.End
			}
		}
	}
	sort.SliceStable(r.moments, func(i, j int) bool {
		a, b := &r.moments[i], &r.moments[j]
		if a.At != b.At {
			return a.At < b.At
		}
		return rank[a.Kind] < rank[b.Kind]
	})
	for i := range r.moments {
		r.moments[i].N = i
	}
	r.draw()
}

func opsRV(raw json.RawMessage) int64 {
	var h struct {
		Metadata struct{ ResourceVersion string }
	}
	json.Unmarshal(raw, &h)
	n, _ := strconv.ParseInt(h.Metadata.ResourceVersion, 10, 64)
	return n
}
