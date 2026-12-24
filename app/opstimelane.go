package main

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// opstimelane.go: a lane per object, and its bars: healthy, degraded, failed, a change that goes on,
// and what nothing records. A bar never says more than the capture does: where a pod's readiness
// before its last change is not written, the bar says so.

var opsLaneGroups = []string{"resource", "configuration", "pods", "database", "operator", "backups", "nodes", "events"}

func (r *opsTimeRead) lane(id, group, label, sub, cluster string, obj *opsRef) string {
	if r.laneBy[id] == nil {
		l := &opsLane{ID: id, Group: group, Label: label, Sub: sub, Cluster: cluster, Obj: obj}
		r.laneBy[id] = l
		r.lanes = append(r.lanes, l)
	}
	return id
}

// refLane is the lane of an object that is perhaps not in the capture: a pod that is gone, a Secret.
func (r *opsTimeRead) refLane(ref *opsRef) string {
	if o := r.c.ByRef(ref); o != nil {
		return r.laneOf(o)
	}
	id := r.clusterOf(ref)
	switch ref.Kind {
	case "ConfigMap", "Secret":
		return r.lane(strings.ToLower(ref.Kind)+"/"+ref.NS+"/"+ref.Name, "configuration", ref.Kind+" "+ref.Name, "configuration", id, ref)
	case "Pod":
		return r.lane("pod/"+ref.NS+"/"+ref.Name, "pods", ref.Name, "pod, gone at the capture", id, ref)
	}
	return r.otherLane(id, ref.NS)
}

func (r *opsTimeRead) laneOf(o *opsObj) string {
	ref, ns := o.Ref(), o.Metadata.Namespace
	id := r.clusterOf(ref)
	addr := opsAddr(o)
	switch {
	case o.Kind == "Node":
		return r.lane(addr, "nodes", o.Metadata.Name, "node", "", ref)
	case isSystemNamespace(ns), k8sClusterScoped[o.Kind], ns == "":
		return r.systemLane()
	}
	if up := r.operatorOf(o); up != nil {
		return r.lane("operator/"+ns+"/"+up.Metadata.Name, "operator", "Operator", up.Metadata.Name, "", up.Ref())
	}
	switch {
	case k8sIsDatabaseKind(o.Kind):
		for _, cl := range r.c.clusters {
			if cl.ID == id && cl.Obj != nil {
				return r.lane("resource/"+id, "resource", cl.Obj.Name, cl.Obj.Kind, id, cl.Obj)
			}
		}
		return r.lane("resource/"+addr, "resource", o.Metadata.Name, o.Kind, id, ref)
	case opsIsRun(o.Kind), o.Kind == "Job", o.Kind == "CronJob", o.Kind == "ScheduledBackup", r.ofJob(o):
		return r.lane("backups/"+orDefault(id, ns), "backups", "Backups and Jobs", "backups, restores and Jobs", id, nil)
	case o.Kind == "Pod":
		sub := "pod"
		if n := o.Str("spec.nodeName"); n != "" {
			sub += " · " + n
		}
		return r.lane(addr, "pods", o.Metadata.Name, sub, id, ref)
	case (o.Kind == "ConfigMap" || o.Kind == "Secret") && r.used[addr] && o.Metadata.Name != "kube-root-ca.crt":
		return r.lane(addr, "configuration", o.Kind+" "+o.Metadata.Name, "configuration", id, ref)
	case o.Kind == "StatefulSet", o.Kind == "Deployment", o.Kind == "DaemonSet":
		return r.lane(addr, "configuration", o.Metadata.Name, o.Kind, id, ref)
	case o.Kind == "ReplicaSet", o.Kind == "ControllerRevision":
		if up := r.ownerOf(o); up != nil && up != o {
			return r.laneOf(up)
		}
	}
	return r.otherLane(id, ns)
}

func (r *opsTimeRead) otherLane(cluster, ns string) string {
	if cluster == "" {
		return r.lane("other/"+ns, "configuration", "Shared in "+ns, "objects of no one cluster", "", nil)
	}
	return r.lane("other/"+cluster, "configuration", "Other objects", "claims, budgets, certificates, access", cluster, nil)
}

func (r *opsTimeRead) systemLane() string {
	return r.lane("system", "events", "Kubernetes itself", "system namespaces and shared objects", "", nil)
}

func (r *opsTimeRead) eventLane(e k8sEvent) string {
	if e.Kind == "Node" {
		if o := r.c.Obj("Node", "", e.Name); o != nil {
			return r.laneOf(o)
		}
	}
	if isSystemNamespace(e.Namespace) || e.Kind == "Node" {
		return r.systemLane()
	}
	return r.lane("events", "events", "Events", "Kubernetes, kept for an hour", "", nil)
}

func (r *opsTimeRead) dbLane(cluster string) string {
	cl := r.c.Cluster(cluster)
	if cl == nil {
		return ""
	}
	label := map[string]string{"pxc": "Galera", "ps": "MySQL replication", "psmdb": "Replica sets", "pg": "Patroni", "pgo": "Patroni", "cnpg": "PostgreSQL"}[cl.Engine]
	if cl.Engine == "ps" && !strings.HasPrefix(r.c.ByRef(cl.Obj).Str("spec.mysql.clusterType"), "async") {
		label = "Group replication"
	}
	return r.lane("database/"+cluster, "database", orDefault(label, "Database"), "from the members' logs", cluster, nil)
}

// operatorOf is the operator's Deployment (or its pod, with none in the capture) when o is a part of it.
func (r *opsTimeRead) operatorOf(o *opsObj) *opsObj {
	switch o.Kind {
	case "Pod", "Deployment", "ReplicaSet":
	default:
		return nil
	}
	if !opsIsOperator(o) {
		return nil
	}
	for up := o; ; {
		next := r.ownerOf(up)
		if next == nil || next == up {
			return up
		}
		up = next
	}
}

func (r *opsTimeRead) ofJob(o *opsObj) bool {
	if o.Kind != "Pod" {
		return false
	}
	for _, w := range o.Metadata.OwnerReferences {
		if w.Kind == "Job" {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- drawing

func opsAddBar(l []opsBar, from, to int64, tone, text string) []opsBar {
	if from <= 0 || to <= from {
		return l
	}
	if n := len(l); n > 0 && l[n-1].Tone == tone && l[n-1].Text == text && from <= l[n-1].To+1000 {
		l[n-1].To = to
		return l
	}
	return append(l, opsBar{From: from, To: to, Tone: tone, Text: text})
}

func (r *opsTimeRead) draw() {
	c := r.c
	for _, o := range c.Objs {
		switch {
		case o.Kind == "Pod" && !isSystemNamespace(o.Metadata.Namespace):
			l := r.laneBy[r.laneOf(o)]
			if l.Group == "pods" || l.Group == "operator" {
				l.Bars = append(l.Bars, r.podBars(o)...)
			}
		case o.Kind == "Node":
			l := r.laneBy[r.laneOf(o)]
			l.Bars = r.nodeBars(o)
		case opsIsRun(o.Kind):
			v := r.runOf(o)
			if v.from > 0 {
				word := "Backup "
				if strings.Contains(strings.ToLower(o.Kind), "restore") {
					word = "Restore "
				}
				to, text := v.to, word+o.Metadata.Name+": "+orDefault(v.state, "no state given")
				if to == 0 && v.tone == "change" {
					to, text = r.End, text+", not finished at the capture"
				}
				l := r.laneBy[r.laneOf(o)]
				l.Bars = opsAddBar(l.Bars, v.from, to, v.tone, text)
			}
		case (o.Kind == "StatefulSet" || o.Kind == "Deployment") && !isSystemNamespace(o.Metadata.Namespace) && r.operatorOf(o) == nil:
			l := r.laneBy[r.laneOf(o)]
			l.Bars = r.rolloutBars(o)
		}
	}
	for _, cl := range c.clusters {
		if cl.Obj != nil {
			if l := r.laneBy["resource/"+cl.ID]; l != nil {
				l.Bars = r.stateBars(c.ByRef(cl.Obj), cl.ID)
			}
			if l := r.laneBy["database/"+cl.ID]; l != nil {
				l.Bars = r.databaseBars(cl.ID)
			}
		}
	}
	if l := r.laneBy["events"]; l != nil && r.thinAt > 0 {
		if b := r.begin("all", true); b > 0 && b < r.thinAt {
			l.Bars = []opsBar{{From: b, To: r.thinAt, Tone: "none", Text: "Not recorded: older events are gone"}}
		}
	}
	for _, l := range r.lanes {
		sort.SliceStable(l.Bars, func(i, j int) bool { return l.Bars[i].From < l.Bars[j].From })
	}
	n := 0
	for _, l := range r.lanes {
		if l.Group == "operator" {
			n++
		}
	}
	db := map[string]bool{} // the members first, then their proxies
	for k := range r.phases {
		db[k] = true
	}
	rank := func(l *opsLane) string {
		k := "1"
		switch {
		case l.Group == "pods" && l.Obj != nil && db[l.Obj.NS+"/"+l.Obj.Name]:
			k = "0"
		case strings.HasPrefix(l.ID, "configmap/"), strings.HasPrefix(l.ID, "secret/"):
			k = "0"
		case strings.HasPrefix(l.ID, "other/"), l.ID == "system":
			k = "9"
		}
		return strconv.Itoa(slices.Index(opsLaneGroups, l.Group)) + k + l.Cluster + " " + opsNatural(l.Label)
	}
	sort.SliceStable(r.lanes, func(i, j int) bool { return rank(r.lanes[i]) < rank(r.lanes[j]) })
}

// opsNatural makes pxc-10 sort after pxc-9.
func opsNatural(s string) string {
	i := strings.LastIndexByte(s, '-')
	if n, err := strconv.Atoi(s[i+1:]); err == nil && i >= 0 {
		return fmt.Sprintf("%s-%06d", s[:i], n)
	}
	return s
}

const opsStartup = 15 * 60 * 1000 // how long a pod that was never ready is still read as coming up

func (r *opsTimeRead) podBars(o *opsObj) []opsBar {
	var l []opsBar
	born, end := r.bornOf(o).at, r.End
	if s := opsMS(o.Str("status.startTime")); born == 0 {
		born = s
	}
	if born == 0 { // no node took it, and nothing says when it was made: its first condition does
		for _, cd := range opsList(o.Get("status.conditions")) {
			if t := opsMS(opsText1(cd["lastTransitionTime"])); t > 0 && (born == 0 || t < born) {
				born = t
			}
		}
	}
	if born == 0 {
		return nil
	}
	var readyAt int64
	ready, why := false, ""
	for _, cd := range opsList(o.Get("status.conditions")) {
		switch opsText1(cd["type"]) {
		case "Ready":
			ready, readyAt = opsText1(cd["status"]) == "True", opsMS(opsText1(cd["lastTransitionTime"]))
		case "PodScheduled":
			if opsText1(cd["status"]) == "False" {
				why = "No node takes it: " + opsTimeText(opsText1(cd["message"]))
			}
		}
	}
	// The container that says most: one that waits, or the one with the most restarts.
	type run struct {
		from, to int64
		how      string
	}
	var runs []run
	restarts, waits, from := 0, "", int64(0)
	var last int64 // the start of the newest container
	for _, g := range []string{"initContainerStatuses", "containerStatuses"} {
		for _, cs := range opsList(o.Get("status." + g)) {
			n, _ := strconv.Atoi(opsText1(cs["restartCount"]))
			var mine []run
			for _, st := range []string{"lastState", "state"} {
				if t := opsMap(opsAt(cs, st+".terminated")); t != nil && (st == "lastState" || g == "containerStatuses") {
					mine = append(mine, run{opsMS(opsText1(t["startedAt"])), opsMS(opsText1(t["finishedAt"])), orDefault(opsText1(t["reason"]), "ended") + ", exit code " + opsText1(t["exitCode"])})
				}
			}
			start := opsMS(opsText1(opsAt(cs, "state.running.startedAt")))
			last = max(last, start)
			if w := opsText1(opsAt(cs, "state.waiting.reason")); w != "" && w != "PodInitializing" && w != "ContainerCreating" && waits == "" {
				waits = opsText1(cs["name"]) + " waits: " + w
			}
			if n > restarts || len(runs) == 0 && len(mine) > 0 {
				runs, restarts, from = mine, n, start
			}
		}
	}
	switch o.Str("status.phase") {
	case "Succeeded", "Failed":
		tone, text := "good", "Ran and finished"
		if o.Str("status.phase") == "Failed" {
			tone, text = "bad", "Failed: "+orDefault(opsTimeText(firstNonEmpty(o.Str("status.reason"), o.Str("status.message"))), "no reason given")
		}
		to := end
		if n := len(runs); n > 0 && runs[n-1].to > born {
			to = runs[n-1].to
		}
		if l = opsAddBar(l, born, to, tone, text); tone == "bad" {
			l = opsAddBar(l, to, end, tone, text)
		}
		return l
	}
	now := "Not ready"
	nowTone := "warn"
	switch {
	case why != "":
		now, nowTone = why, "bad"
	case waits != "":
		now, nowTone = waits, "bad"
	}
	if restarts == 0 {
		switch {
		case ready && readyAt-max(born, last) <= opsStartup || ready && readyAt-born <= opsStartup:
			l = opsAddBar(l, born, readyAt, "warn", "Starting, not ready")
			l = opsAddBar(l, max(born, readyAt), end, "good", "Running, ready")
		case ready:
			l = opsAddBar(l, born, readyAt, "none", "Not recorded: it was not ready just before "+opsClock(readyAt, end)+", and since when is not written")
			l = opsAddBar(l, readyAt, end, "good", "Running, ready")
		case readyAt-born <= 30e3:
			l = opsAddBar(l, born, end, nowTone, now)
		default:
			l = opsAddBar(l, born, readyAt, "good", "Was ready until "+opsClock(readyAt, end)+"; since when is not written")
			l = opsAddBar(l, readyAt, end, nowTone, now)
		}
		return l
	}
	// It restarted. The capture has the last run or two; the ones before are only counted.
	runs = slices.DeleteFunc(runs, func(x run) bool { return x.from == 0 || x.to < x.from })
	sort.Slice(runs, func(i, j int) bool { return runs[i].from < runs[j].from })
	at := born
	for i, x := range runs {
		if i == 0 {
			switch {
			case restarts > len(runs) && r.backOff(o) > at && r.backOff(o) < x.from:
				off := r.backOff(o)
				l = opsAddBar(l, at, off, "warn", "Started, and its first runs ended: when is not written")
				l = opsAddBar(l, off, x.from, "bad", "Restarting over and over since "+opsClock(off, end)+": only the last of "+opsTimes(restarts, "restart")+" is written")
			case restarts > len(runs):
				l = opsAddBar(l, at, x.from, "none", "Not recorded: "+opsTimes(restarts, "restart")+", and only the last run is written")
			default:
				l = opsAddBar(l, at, x.from, "warn", "Starting, not ready")
			}
		} else {
			l = opsAddBar(l, at, x.from, "bad", "Down between two runs")
		}
		tone, text := "warn", "Ran for "+opsTimeSpan(x.to-x.from)+", then "+x.how
		if x.to-x.from >= 10*60*1000 {
			tone, text = "good", "Ran for "+opsTimeSpan(x.to-x.from)+"; whether it was ready is not written"
		}
		l = opsAddBar(l, x.from, x.to, tone, text)
		at = x.to
	}
	how := "Down"
	if n := len(runs); n > 0 {
		how = "Down: " + runs[n-1].how
	}
	if from > at || from == at && from > 0 {
		l = opsAddBar(l, at, from, "bad", how)
		if ready {
			l = opsAddBar(l, from, max(from, readyAt), "warn", "Started again, not ready yet")
			l = opsAddBar(l, max(from, readyAt), end, "good", "Running, ready")
			return l
		}
		return opsAddBar(l, from, end, nowTone, now)
	}
	if waits != "" {
		how += ". " + waits
	}
	return opsAddBar(l, at, end, "bad", how+", after "+opsTimes(restarts, "restart"))
}

// backOff is when the node first held back the restart of a pod's container.
func (r *opsTimeRead) backOff(o *opsObj) int64 {
	at := int64(0)
	for _, e := range r.c.Events(o) {
		if t := opsMS(e.First); e.Reason == "BackOff" && strings.Contains(e.Message, "restarting failed container") && t > 0 && (at == 0 || t < at) {
			at = t
		}
	}
	return at
}

func (r *opsTimeRead) nodeBars(o *opsObj) (l []opsBar) {
	born, tone, text := r.bornOf(o).at, "good", "Ready"
	var at int64
	var under []string
	for _, cd := range opsList(o.Get("status.conditions")) {
		typ, st, t := opsText1(cd["type"]), opsText1(cd["status"]), opsMS(opsText1(cd["lastTransitionTime"]))
		if typ == "Ready" {
			at = t
			if st != "True" {
				tone, text = "bad", "Not ready: "+orDefault(opsText1(cd["reason"]), st)
			}
		} else if st == "True" {
			under = append(under, typ)
		}
	}
	if tone == "good" && o.Str("spec.unschedulable") == "true" {
		under = append(under, "takes no new pods")
	}
	if len(under) > 0 && tone == "good" {
		tone, text = "warn", "Ready, with "+strings.Join(under, ", ")
	}
	if at == 0 {
		return nil
	}
	if born > 0 && at-born > opsStartup {
		if tone == "bad" {
			l = opsAddBar(l, born, at, "good", "Was ready until "+opsClock(at, r.End)+"; since when is not written")
		} else {
			l = opsAddBar(l, born, at, "none", "Not recorded: it was not ready just before "+opsClock(at, r.End)+", and since when is not written")
		}
	} else {
		l = opsAddBar(l, born, at, "warn", "Starting")
	}
	return opsAddBar(l, at, r.End, tone, text)
}

func (r *opsTimeRead) rolloutBars(o *opsObj) []opsBar {
	want, _ := o.Num("spec.replicas")
	done, _ := o.Num("status.updatedReplicas")
	cur, up := o.Str("status.currentRevision"), o.Str("status.updateRevision")
	if done >= want || o.Kind == "StatefulSet" && cur == up {
		return nil
	}
	revs := r.revisions(o)
	if len(revs) < 2 || revs[len(revs)-1].at == 0 {
		return nil
	}
	return opsAddBar(nil, revs[len(revs)-1].at, r.End, "change", fmt.Sprintf("Rollout not finished at the capture: %d of %d pods run the new revision", int(done), int(want)))
}

// stateBars are a database resource's states, from the conditions its operator keeps.
func (r *opsTimeRead) stateBars(o *opsObj, cluster string) (l []opsBar) {
	if o == nil {
		return nil
	}
	type turn struct {
		at    int64
		state string
	}
	var turns []turn
	var newest int64
	for _, cd := range opsList(o.Get("status.conditions")) {
		typ, st, at := strings.ToLower(opsText1(cd["type"])), opsText1(cd["status"]), opsMS(opsText1(cd["lastTransitionTime"]))
		newest = max(newest, at)
		switch {
		case at == 0 || !opsStateWords[typ]:
		case st == "True":
			turns = append(turns, turn{at, typ})
		case typ == "ready":
			turns = append(turns, turn{at, "not ready"})
		}
	}
	sort.SliceStable(turns, func(i, j int) bool { return turns[i].at < turns[j].at })
	now, born := strings.ToLower(opsCRState(o)), r.bornOf(o).at
	if len(turns) == 0 {
		if now == "" {
			return opsAddBar(nil, max(born, r.begin(cluster, true)), r.End, "none", "Not recorded: its resource has no word for its state")
		}
		// PostgreSQL's keeps no state with a time: what is known is that nothing around it changed since.
		for _, p := range r.c.Kind("Pod") {
			if r.clusterOf(p.Ref()) == cluster && !r.ofJob(p) {
				for _, cd := range opsList(p.Get("status.conditions")) {
					if opsText1(cd["type"]) == "Ready" {
						newest = max(newest, opsMS(opsText1(cd["lastTransitionTime"])))
					}
				}
			}
		}
		if born == 0 || born > newest {
			born = r.begin(cluster, true)
		}
		l = opsAddBar(l, born, newest, "none", "Not recorded: its resource keeps no history of its state")
		return opsAddBar(l, newest, r.End, opsStateTone(now), "It says "+now+" at the capture. Nothing around it changed since "+opsClock(newest, r.End))
	}
	if born == 0 {
		born = r.begin(cluster, true)
	}
	if born > 0 && turns[0].at-born > 60e3 {
		l = opsAddBar(l, born, turns[0].at, "none", "Not recorded")
	} else {
		l = opsAddBar(l, born, turns[0].at, "warn", "just created")
	}
	for i, t := range turns {
		to := r.End
		if i+1 < len(turns) {
			to = turns[i+1].at
		}
		if i == len(turns)-1 && now != "" && now != t.state && opsStateTone(now) != opsStateTone(t.state) {
			tone := "none"
			if opsStateTone(now) != "good" && opsStateTone(t.state) != "good" {
				tone = "warn" // being ready again would have left a later time
			}
			l = opsAddBar(l, t.at, to, tone, "It became "+t.state+" at "+opsClock(t.at, r.End)+". At the capture it says "+now+", and since when is not written")
			continue
		}
		l = opsAddBar(l, t.at, to, opsStateTone(t.state), t.state)
	}
	return l
}

// opsShareOf is what a pod is in its cluster: the members of a database share it.
func opsShareOf(p *opsObj) string {
	l := p.Metadata.Labels
	return firstNonEmpty(l["postgres-operator.crunchydata.com/data"], l["cnpg.io/podRole"], l["app.kubernetes.io/component"])
}

// opsServerStart is when the container of the database in a pod last started, 0 while it does not run.
func opsServerStart(p *opsObj) int64 {
	for _, cs := range opsList(p.Get("status.containerStatuses")) {
		if slices.Contains([]string{"pxc", "mysql", "mongod", "mongos", "database", "postgres"}, opsText1(cs["name"])) {
			return opsMS(opsText1(opsAt(cs, "state.running.startedAt")))
		}
	}
	return 0
}

// databaseBars is the state of a cluster as its members' logs tell it: how many served, at any time.
func (r *opsTimeRead) databaseBars(cluster string) (l []opsBar) {
	type member struct {
		name string
		ph   []opsTimePhase
		i    int
	}
	var ms []*member
	parts := map[string]bool{}
	var edges []int64
	for _, p := range r.c.Kind("Pod") {
		k := p.Metadata.Namespace + "/" + p.Metadata.Name
		if ph := r.phases[k]; len(ph) > 0 && r.clusterOf(p.Ref()) == cluster && !r.ofJob(p) {
			ph = slices.Clone(ph)
			// The last state holds until the capture for a member that is ready; for another one, as long as its log goes on.
			z := &ph[len(ph)-1]
			if z.to >= r.End-5*60*1000 {
				z.to = r.End
			}
			last := r.spoke[k]
			if start := opsServerStart(p); start > last && last > 0 && r.End-start > opsRunGap {
				// It was started again and its server has not said a word since: Kubernetes calls it running, and it is no member.
				z.to = max(z.from+1000, min(z.to, start))
				ph = append(ph, opsTimePhase{from: z.to, to: r.End, state: "has written nothing since it was started again at " + opsClock(start, r.End), tone: "bad"})
			} else if p.Str("status.conditions[type=Ready].status") != "True" {
				if last > 0 && z.to > last+opsRunGap {
					z.to = max(z.from+1000, last+opsRunGap)
					ph = append(ph, opsTimePhase{from: z.to, to: r.End, state: "writes nothing more", tone: "warn"})
				}
			}
			ms = append(ms, &member{name: p.Metadata.Name, ph: ph})
			parts[opsShareOf(p)] = true
			for _, x := range ph {
				edges = append(edges, x.from, x.to)
			}
		}
	}
	if len(ms) == 0 {
		return nil
	}
	var silent []*opsObj // members of the same part whose log says nothing of a state
	for _, p := range r.c.Kind("Pod") {
		part := opsShareOf(p)
		if part != "" && parts[part] && r.clusterOf(p.Ref()) == cluster && !r.ofJob(p) && len(r.phases[p.Metadata.Namespace+"/"+p.Metadata.Name]) == 0 {
			silent = append(silent, p)
		}
	}
	all := len(ms) + len(silent)
	bars := map[*opsObj][]opsBar{}
	for _, p := range silent {
		bars[p] = r.podBars(p)
		for _, b := range bars[p] {
			edges = append(edges, b.From, b.To)
		}
	}
	edges = append(edges, r.End)
	slices.Sort(edges)
	edges = slices.Compact(edges)
	if b := r.begin(cluster, true); b > 0 && edges[0]-b > 60e3 {
		l = opsAddBar(l, b, edges[0], "none", "Not recorded: the logs begin later")
	}
	for i := 0; i+1 < len(edges); i++ {
		a, z := edges[i], edges[i+1]
		if z-a < 1000 { // a state it passed through: the marks have it
			if n := len(l); n > 0 {
				l[n-1].To = z
			}
			continue
		}
		ok, known, view, primary := 0, 0, 0, ""
		unknown := 0
		var off []string
		for _, m := range ms {
			for m.i < len(m.ph) && m.ph[m.i].to <= a {
				m.i++
			}
			if m.i == len(m.ph) || m.ph[m.i].from > a {
				unknown++
				continue
			}
			x := m.ph[m.i]
			known++
			if view = max(view, x.members); x.primary != "" && primary != "yes" {
				primary = x.primary
			}
			if x.tone == "good" {
				ok++
			} else {
				off = append(off, m.name+" "+x.state)
			}
		}
		for _, p := range silent {
			unknown++
			for _, b := range bars[p] {
				if b.From <= a && b.To > a && (b.Tone == "bad" || b.Tone == "warn") {
					off = append(off, p.Metadata.Name+" not ready")
					unknown--
				}
			}
		}
		if known == 0 {
			l = opsAddBar(l, a, z, "none", "Not recorded: no member's log says")
			continue
		}
		text := fmt.Sprintf("%d of %s in service", max(ok, min(view, all)*btoi(len(off) == 0)), opsTimes(all, "member"))
		if ok == 0 && unknown > 0 && view == 0 {
			text = "No member is known to serve; the capture does not have what " + opsTimes(unknown, "other") + " said"
		}
		tone := "warn"
		switch {
		case primary == "no", ok == 0 && unknown == 0:
			tone = "bad"
		case ok == all, ok == known && len(off) == 0 && (view >= all || view == 0):
			tone = "good"
		}
		if tone == "good" && unknown > 0 && view < all {
			text = fmt.Sprintf("%s in service. The capture does not have what %s said", opsTimes(ok, "member"), opsTimes(unknown, "other"))
		}
		if primary == "no" {
			text = "Not the primary component: it takes no writes"
		} else if primary == "yes" {
			text = "Primary, " + text
		}
		if len(off) > 0 {
			text += ". " + strings.Join(off, ", ")
		}
		l = opsAddBar(l, a, z, tone, text)
	}
	return l
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
