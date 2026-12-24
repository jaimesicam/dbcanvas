package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// opsproblem_rollout.go: a change that is on its way through the members, which looks like trouble from
// every side and is none yet; and a pod that ran, ended and is coming up again.

// rollingOut: a StatefulSet hands out a new revision, it began less than ten minutes before the capture,
// and the one member that is away is stopping or starting inside its time. One note says all of it. Must
// not fire when a pod of the set has a cause of its own, nor when the capture does not say when it began.
func (b *opsBuild) rollingOut() {
	c := b.c
	for _, f := range b.finds {
		if f.Group != "rollout" || b.explained(f) {
			continue
		}
		o := c.ByRef(f.Obj)
		if o == nil {
			continue
		}
		pods := b.w.podsUnder(k8sUID(o.k3dRawItem))
		r := whyReplicas(o.k3dRawItem)
		if len(pods) == 0 || r.update == "" {
			continue
		}
		var began time.Time
		how := ""
		take := func(t time.Time, say string) {
			if !t.IsZero() && (began.IsZero() || t.Before(began)) {
				began, how = t, say
			}
		}
		ok, away := true, []*whyPod{}
		var old *whyPod
		var cites []opsCite
		for _, p := range pods {
			po := b.obj(p)
			end := whyTime(p.it.Metadata.DeletionTimestamp)
			fresh := p.it.Metadata.Labels["controller-revision-hash"] == r.update
			if !fresh {
				old = p
			}
			switch {
			case b.took[p.uid] != nil:
				ok = false
			case !end.IsZero():
				grace := time.Duration(0)
				if n, has := po.Num("metadata.deletionGracePeriodSeconds"); has {
					grace = time.Duration(n) * time.Second
				}
				ok = ok && c.At.Sub(end) < opsStuckAfter
				take(end.Add(-grace), "when the first pod was told to stop")
				away = append(away, p)
				cites = append(cites, c.Cite(po, "metadata.deletionTimestamp", p.name+" has until then to stop"))
			case fresh:
				take(whyTime(b.w.podScheduledAt(p)), "when the first pod of the new revision came to its node")
				if !p.ready() {
					away = append(away, p)
				}
				cites = append(cites, c.Cite(po, "metadata.labels.controller-revision-hash", p.name+" has the new revision"))
			case !p.ready():
				ok = false // it is down with the old revision: that is no part of a rollout
			}
			ok = ok && !slices.ContainsFunc(p.conts, func(x whyContSt) bool {
				k := b.w.contRank(p, x)
				return k == rankImage || k == rankConfig || !x.init && x.RestartCount > 0 && !x.Ready && end.IsZero()
			})
		}
		if age := c.At.Sub(began); !ok || old == nil || began.IsZero() || age < 0 || age >= 10*time.Minute {
			continue
		}
		cr, name := b.top(o), o.Metadata.Name
		what := "A change"
		if cr != nil && b.newImage(cr, old) {
			what = "An image change"
		}
		so := fmt.Sprintf("%d of %d pods so far", r.updated, r.want)
		ago := whyDur(c.At.Sub(began))
		d := b.draft("rolling-out", "note", o, opsStableName(name))
		d.since(began.UnixMilli(), how)
		d.cause(what+" is being rolled out to "+name+": "+so, "One pod at a time gets the new revision, and the next one waits until it is ready.", o, append(slices.Clone(f.Evidence), cites...)...)
		d.keys[f.ID] = true
		if len(away) > 0 {
			d.upAll(away)
		} else {
			d.upAll(pods[:1])
		}
		d.Title = what + " is being rolled out to " + name + ": " + so + ", begun " + ago + " before the capture"
		d.Detail = "The cluster is short of one member while each of them restarts. That is how a rollout looks."
		d.Severity, d.Stake, d.Rank = "note", opsStakeHygiene, "it began "+ago+" before the capture, and no pod has failed"
		d.Clause = opsMid(what) + " was being rolled out to " + name + ", with " + so
		d.logs = true
		d.alt("The new revision cannot start", "The pod that comes back is not ready after some minutes, or its image cannot be pulled.", opsKubectl(o.Metadata.Namespace)+"get pods -w")
		d.next("Watch it finish", "Each pod takes the time of a restart. Look again when all of them should be through.", opsKubectl(o.Metadata.Namespace)+"rollout status "+strings.ToLower(o.Kind)+"/"+name)
		d.Test = &opsTest{Kind: "rollout-stuck", Args: map[string]string{"kind": o.Kind, "ns": o.Metadata.Namespace, "name": name}}
		d.done()
		for _, p := range pods {
			b.rolling[p.uid] = d
		}
	}
}

// newImage: the resource asks for another image than a pod of the old revision has.
func (b *opsBuild) newImage(cr *opsObj, old *whyPod) bool {
	for _, at := range []string{"spec.pxc.image", "spec.mysql.image", "spec.image", "spec.imageName"} {
		if img := cr.Str(at); img != "" {
			return !slices.ContainsFunc(old.conts, func(x whyContSt) bool { return x.spec.Image == img })
		}
	}
	return false
}

// lastEnd is the container of a pod that ended last, runs or waits now, and is not ready.
func (b *opsBuild) lastEnd(p *whyPod) *whyContSt {
	var best *whyContSt
	for i := range p.conts {
		x := &p.conts[i]
		if x.init || x.Ready || x.RestartCount == 0 || x.LastState.Terminated == nil {
			continue
		}
		if best == nil || x.LastState.Terminated.FinishedAt > best.LastState.Terminated.FinishedAt {
			best = x
		}
	}
	return best
}

// restarted: containers that ran, ended, and are inside the time of a start again. They have started
// before: what is said is how often they ended, with the exit code and the time of the last end.
func (b *opsBuild) restarted() {
	c := b.c
	for _, p := range b.freePods() {
		if !opsLive(p) || p.ready() || isSystemNamespace(p.ns) || b.ofBackup(p) {
			continue
		}
		x := b.lastEnd(p)
		if x == nil {
			continue
		}
		o, t := b.obj(p), x.LastState.Terminated
		end := opsMS(t.FinishedAt)
		if end == 0 {
			continue
		}
		at := "status.containerStatuses[name=" + x.Name + "]"
		d := b.draft("restarted", "warning", o, "")
		d.since(end, "when container "+x.Name+" last ended")
		times := opsTimesWord(x.RestartCount)
		code := fmt.Sprintf("exit code %d", t.ExitCode)
		title := fmt.Sprintf("%s restarted %s and is not ready again yet: the last end was at %s with %s", p.name, times, b.at(end), code)
		var words []string
		if s := opsMS(b.w.podScheduledAt(p)); s > 0 {
			words = append(words, "The pod has been on its node since "+b.at(s)+".")
		}
		if s := opsMS(t.StartedAt); s > 0 && s <= end {
			words = append(words, "The run that ended last took "+whyDur(time.Duration(end-s)*time.Millisecond)+".")
		}
		why := ""
		if t.ExitCode == 0 {
			why = "Exit code 0 is a program that ended in good order: it was told to stop, or had nothing left to do."
		}
		d.cause("Container "+x.Name+" ended "+times+", the last time at "+b.at(end)+" with "+code, why, o,
			c.Cite(o, at+".restartCount", "it has restarted "+times), c.Cite(o, at+".lastState.terminated.exitCode", "its last exit code"), c.Cite(o, at+".lastState.terminated.finishedAt", "when it last ended"))
		if x.State.Running != nil {
			d.then("It runs again since "+b.at(opsMS(x.State.Running.StartedAt))+" and is not ready yet", "", o, c.Cite(o, at+".state.running.startedAt", "the run of now"), c.Cite(o, at+".ready", "it is not ready"))
		}
		for _, e := range b.events(o) {
			if whyHas(e.Reason, "Unhealthy", "Killing") {
				d.then("The node says: "+whyCut(strings.ReplaceAll(k8sMaskText(e.Message), "\n", " "), 160), "", o, c.CiteEvent(e, "what the kubelet wrote"))
				break
			}
		}
		if w := b.lastWords(p, x.Name, 3); len(w) > 0 {
			d.then("The end of its log", "", o, w...)
		}
		d.logs = true
		d.upAll([]*whyPod{p})
		d.Title, d.Detail = title, strings.Join(words, " ")
		d.Clause = fmt.Sprintf("%s restarted %s, last at %s, and was not ready again yet", p.name, times, b.at(end))
		d.alt("It is coming up as it should", "The same pod is ready a minute later, and its restarts no longer count up.", opsKubectl(p.ns)+"get pod "+p.name+" -w")
		d.alt("Its liveness probe ends it", "An event of the pod says that the container failed its liveness probe and will be restarted.", opsDescribe(p))
		d.next("Read the log of the run that ended", "", opsKubectl(p.ns)+"logs "+p.name+" -c "+x.Name+" --previous --tail=50")
		d.Test = &opsTest{Kind: "pod-ready", Args: map[string]string{"ns": p.ns, "pod": p.name}}
		d.done()
	}
}

// recovered: containers that ended a few times and have been ready since. That is worth a note, for the
// next time: the pods of a database and its operator by themselves, those of the system in one.
func (b *opsBuild) recovered(l []opsCrashed) {
	c := b.c
	keys, by := opsGrouped(l, func(x opsCrashed) string {
		o := b.obj(x.p)
		if id := c.ClusterOf(o.Ref()); id != "" {
			return "a" + id
		}
		if opsRunsDatabases(o) {
			return "b" + x.p.ns
		}
		return "c"
	})
	for _, k := range keys {
		g := by[k]
		slices.SortStableFunc(g, func(a, z opsCrashed) int { return z.c.RestartCount - a.c.RestartCount })
		var pods []*whyPod
		var cites []opsCite
		last, code := int64(0), 0
		most := g[0].c.RestartCount
		for _, x := range g {
			o, at := b.obj(x.p), opsContPath(x.c)
			pods = append(pods, x.p)
			cites = append(cites, c.Cite(o, at+".restartCount", x.p.name+" restarted "+opsTimesWord(x.c.RestartCount)))
			if x.t != nil {
				cites = append(cites, opsAtTime(c.Cite(o, at+".lastState.terminated.exitCode", x.p.name+" last ended with "+fmt.Sprint("exit code ", x.t.ExitCode)), x.t.FinishedAt))
				if ms := opsMS(x.t.FinishedAt); ms > last {
					last, code = ms, x.t.ExitCode
				}
			}
		}
		d := b.draft("restarted-earlier", "note", b.obj(g[0].p), map[string]string{"c": "system"}[k])
		d.Now = false
		d.since(last, "when the last of these runs ended")
		times := opsTimesWord(most)
		if len(g) > 1 {
			times = "up to " + times
		}
		d.Title = opsNames(pods) + " restarted " + times + " and " + plural(len(pods), "is", "are") + " ready again"
		end := ""
		if last > 0 {
			end = fmt.Sprintf("The last end was at %s, with exit code %d.", b.at(last), code)
		}
		d.Detail = end
		d.cause(opsNames(pods)+" restarted "+times, end, b.obj(g[0].p), cites...)
		d.pods = pods
		for _, p := range pods {
			d.touch(b.obj(p))
			for _, e := range b.events(b.obj(p)) {
				if e.Reason == "Unhealthy" && strings.HasPrefix(e.Message, "Liveness") {
					d.then("The liveness probe of "+p.name+" had failed", whyCut(whyProbeOutput(k8sMaskText(e.Message)), 160), b.obj(p), c.CiteEvent(e, "what the probe got"))
					break
				}
			}
		}
		d.Severity, d.Stake, d.Rank = "note", opsStakeHygiene, "all of it runs and is ready at the capture"
		d.Clause = opsMid(d.Title)
		d.alt("The machine was short of time for a while", "Several pods restarted within the same minutes, on timeouts, and none has since.", "kubectl get events -A --sort-by=.lastTimestamp | tail -40")
		d.next("See whether the count still goes up", "A number that stays is over.", opsKubectl(g[0].p.ns)+"get pod "+g[0].p.name)
		d.Test = &opsTest{Kind: "pod-ready", Args: map[string]string{"ns": g[0].p.ns, "pod": g[0].p.name}}
		d.done()
	}
}

// membersOf is the set of database members behind a proxy, nil for any other pod.
func (b *opsBuild) membersOf(p *whyPod) *opsPodSet {
	me, ok := k8sDBPodOf(p.it)
	if !ok || me.kind != "proxy" && me.kind != "mongos" {
		return nil
	}
	for _, o := range b.c.Kind("Pod") {
		q := b.w.podOf(o.k3dRawItem)
		if db, ok := k8sDBPodOf(q.it); ok && q.ns == p.ns && db.cluster == me.cluster && b.setOf(q).members() {
			return b.setOf(q)
		}
	}
	return nil
}

// comingUp: a database that lost all of its members at once, a few minutes ago, and has some again: every
// pod of the set is young, it is still short, and none of them has another problem.
func (b *opsBuild) comingUp(s *opsPodSet) bool {
	if len(s.pods) == 0 || s.want-s.ready < 2 { // one that is away is how a restart one by one looks
		return false
	}
	var first time.Time
	for _, q := range s.pods {
		at := whyTime(b.w.podScheduledAt(q))
		if at.IsZero() || b.c.At.Sub(at) > 5*time.Minute || b.took[q.uid] != nil && b.took[q.uid].Rule != "starting" {
			return false
		}
		if first.IsZero() || at.Before(first) {
			first = at
		}
	}
	// A cluster that is being made has young pods too: the resource has to be older than all of them.
	if s.cr == nil {
		return false
	}
	made := opsMS(s.cr.Metadata.CreationTimestamp)
	for _, cd := range whyConditions(s.cr.k3dRawItem) {
		if at := opsMS(cd.At); at > 0 && (made == 0 || at < made) {
			made = at
		}
	}
	// An operator that writes its conditions anew leaves no old time there. The cluster's other pods then
	// tell: on a first start the proxies come after the members.
	id := b.c.ClusterOf(s.cr.Ref())
	for _, o := range b.c.Kind("Pod") {
		p := b.w.podOf(o.k3dRawItem)
		if me, ok := k8sDBPodOf(p.it); !ok || me.kind != "proxy" && me.kind != "mongos" || b.c.ClusterOf(o.Ref()) != id {
			continue
		}
		if at := opsMS(b.w.podScheduledAt(p)); at > 0 && (made == 0 || at < made) {
			made = at
		}
	}
	return made > 0 && first.UnixMilli()-made > (2*time.Minute).Milliseconds()
}

// claimHolds: a pod without a node whose claim has no volume, and nothing in the capture that says more:
// the scheduler's word is not there, or the claim waits for the pod and the pod for the claim. The claim
// is what is said, and no cause is made up for it. Must not fire in the first two minutes of a pod.
func (b *opsBuild) claimHolds() {
	c := b.c
	for _, p := range b.freePods() {
		if p.st.Phase != "Pending" || p.spec.NodeName != "" || isSystemNamespace(p.ns) || b.ofBackup(p) {
			continue
		}
		o := b.obj(p)
		var cl *opsObj
		for _, x := range c.To(o, edgeMounts) {
			if x.Kind == "PersistentVolumeClaim" && x.Str("status.phase") == "Pending" {
				cl = x
				break
			}
		}
		if cl == nil {
			continue
		}
		var from int64
		for _, ts := range []string{p.it.Metadata.CreationTimestamp, b.w.podScheduledAt(p), cl.Metadata.CreationTimestamp} {
			if at := opsMS(ts); at > 0 && (from == 0 || at < from) {
				from = at
			}
		}
		for _, e := range c.Events(cl) {
			if at := opsMS(e.First); at > 0 && (from == 0 || at < from) {
				from = at
			}
		}
		if from > 0 && c.At.UnixMilli()-from < (2*time.Minute).Milliseconds() {
			continue
		}
		class := orDefault(cl.Str("spec.storageClassName"), "(the default)")
		y := b.w.why(k8sUID(cl.k3dRawItem))
		d := b.draft("claim-waits", "critical", cl, "")
		name := cl.Metadata.Name
		cites := []opsCite{c.Cite(cl, "status.phase", "it is Pending")}
		if cl.Str("spec.storageClassName") != "" {
			cites = append(cites, c.Cite(cl, "spec.storageClassName", "the class it asks for"))
		}
		if l := c.Events(cl); len(l) > 0 {
			cites = append(cites, c.CiteEvent(l[0], "the newest event about it"))
		}
		d.cause("Claim "+name+" has no volume", strings.TrimSpace("It asks for storage class "+class+". "+y.Lead), cl, cites...)
		d.then("Pod "+p.name+" is Pending and has no node", "It mounts the claim, and cannot start without its volume.", o, c.Cite(o, "status.phase", p.name+" is Pending"))
		d.since(from, "the oldest time the capture has of the pod or its claim")
		d.upAll([]*whyPod{p})
		d.Title = p.name + " cannot start: its claim " + name + " has no volume"
		d.Detail = "The capture does not say why no volume was made."
		d.Clause = p.name + " cannot start, because its claim " + name + " has no volume"
		d.alt("The storage class was changed, and the class of now cannot give a volume here", "The class of the claim is not the one of the other members' claims, or its provisioner does not run.", opsKubectl(p.ns)+"get pvc && kubectl get storageclass")
		d.alt("The scheduler has not placed the pod for another reason", "A class with WaitForFirstConsumer makes the volume only once the pod has a node. The pod's events then name CPU, memory or a rule.", opsDescribe(p))
		d.next("Ask the claim", "Its events name the provisioner and what it answered.", opsKubectl(p.ns)+"describe pvc "+name)
		d.next("See whether the class exists and its provisioner runs", "", "kubectl get storageclass "+strings.Trim(strings.TrimPrefix(class, "(the default)"), " ")+" -o wide")
		d.ask("the events of claim "+name+" and pod "+p.name, "the capture has none that gives the reason", "why no volume is made", opsKubectl(p.ns)+"describe pvc/"+name+" pod/"+p.name)
		d.Test = &opsTest{Kind: "claim-phase", Args: map[string]string{"ns": p.ns, "claim": name}}
		d.done()
	}
}

var opsNoAnswer = regexp.MustCompile(`(?i)discover cluster|connection refused|no such host|i/o timeout|deadline exceeded|not ready|no route to host|connect to`)

// comesBack words a start as what it is, a whole database that comes up again, and takes the operator's
// "cannot connect" of these minutes with it.
func (b *opsBuild) comesBack(d *opsDraft, s *opsPodSet) {
	if s.cr == nil {
		return
	}
	id := b.c.ClusterOf(s.cr.Ref())
	for _, f := range b.finds {
		if f.Group == "operator" && f.Cluster == id && opsNoAnswer.MatchString(f.Detail) && f.At >= d.Since-(5*time.Minute).Milliseconds() {
			d.keys[f.ID] = true
			d.follows("operator-waits", "The operator could not reach the database", whyCut(f.Detail, 160), nil, f.Evidence...)
		}
	}
	away := 0
	for _, st := range d.Steps {
		if st.Rule == "proxy-no-member" {
			away++
		}
	}
	name := s.cr.Metadata.Name
	d.Title = fmt.Sprintf("%s is coming up again: %d of %d members %s ready", name, s.ready, s.want, plural(s.ready, "is", "are"))
	d.Detail = "All of its pods are new: every member went away at once, a few minutes before the capture."
	d.Clause = fmt.Sprintf("%s was coming up again, with %d of %d members ready", name, s.ready, s.want)
	if away > 0 {
		d.Title += ", and its proxies wait for it"
		d.Stake, d.Rank = opsStakeDown, "it began minutes before the capture, and no client gets through until a proxy is ready"
	}
}

var (
	opsGroupCrashRe = regexp.MustCompile(`FULL_CLUSTER_CRASH:\S+`)
	opsGTIDRe       = regexp.MustCompile(`GTID_EXECUTED[:=]? ?\S+`)
)

// groupDown is galeraDown for Percona Server with group replication: every member stopped, and none
// forms the group again by itself. The operator says so in the resource (FullClusterCrashDetected), or
// every member that runs says it at the end of its log. A member is READY to Kubernetes all the same.
// Must not fire once a member is the primary again.
func (b *opsBuild) groupDown() {
	c := b.c
	for _, cr := range c.Kind("PerconaServerMySQL") {
		id := c.ClusterOf(cr.Ref())
		var s *opsPodSet
		for _, o := range c.Kind("Pod") {
			p := b.w.podOf(o.k3dRawItem)
			if db, ok := k8sDBPodOf(p.it); ok && db.kind == "mysql" && p.ns == cr.Metadata.Namespace && db.cluster == cr.Metadata.Name {
				s = b.setOf(p)
				break
			}
		}
		if s == nil || s.want == 0 || slices.ContainsFunc(s.pods, func(q *whyPod) bool { return b.took[q.uid] != nil }) || b.dbLeads(id, "") {
			continue
		}
		var cites []opsCite
		said := false
		began := int64(0)
		for i, cd := range whyConditions(cr.k3dRawItem) {
			if cd.Reason == "FullClusterCrashDetected" && cd.Status == "True" {
				said = true
				began = opsMS(cd.At)
				cites = append(cites, opsAtTime(c.Cite(cr, fmt.Sprintf("status.conditions[%d].reason", i), "the operator saw that every member is down"), cd.At))
			}
		}
		waits, ran := 0, 0
		for _, q := range s.pods {
			for _, t := range b.logFiles(q, "mysql") {
				if t.Prev || strings.HasSuffix(t.File, "logs.log") {
					continue
				}
				l := c.Text(t.File)
				hit := false
				for n := l.Len() - 1; n >= max(0, l.Len()-400) && !hit; n-- {
					if m := opsGroupCrashRe.FindString(l.Raw(n)); m != "" {
						hit = true
						cites = append(cites, c.CiteLine(t.File, n+1, m, q.name+" says that it is in a full cluster crash"))
					}
				}
				for n := l.Len() - 1; n >= max(0, l.Len()-400) && hit; n-- {
					if m := opsGTIDRe.FindString(l.Raw(n)); m != "" {
						cites = append(cites, c.CiteLine(t.File, n+1, m, "what "+q.name+" has executed"))
						break
					}
				}
				ran++
				if hit {
					waits++
				}
				break
			}
		}
		if !said && (waits < len(s.pods) || ran == 0 || len(s.pods) < s.want) {
			continue
		}
		name := cr.Metadata.Name
		d := b.draft("group-down", "critical", cr, "mysql")
		d.Title = name + " has no primary: every member stopped at once"
		d.cause("Every member of "+name+" stopped, and none may form the group by itself", "Group replication needs a member that is still in the group. After all of them stopped, the group has to be started again from the one with the most transactions.", cr, cites...)
		d.logs = true
		first := int64(0)
		for _, q := range s.pods {
			if at := opsMS(b.w.podScheduledAt(q)); at > 0 && (first == 0 || at < first) {
				first = at
			}
		}
		if first > 0 && (began == 0 || first < began) && len(s.pods) > 0 {
			d.since(first, "when the first of its new pods came to a node")
		} else {
			d.since(began, "when the operator saw it")
		}
		d.upAll(s.pods)
		if !slices.ContainsFunc(d.Steps, func(x opsStep) bool { return x.Rule == "proxy-no-member" }) {
			d.proxies(s)
		}
		if s.ready > 0 {
			var ready []opsCite
			for _, q := range s.pods {
				if q.ready() {
					ready = append(ready, c.Cite(b.obj(q), "status.conditions[type=Ready].status", q.name+" is ready to Kubernetes"))
				}
			}
			d.follows("ready-not-serving", fmt.Sprintf("Kubernetes calls %d of them ready all the same", s.ready), "A member in a full crash runs read-only and outside the group, and its probes are made to pass so that it is left alone.", nil, ready...)
		}
		for _, f := range b.finds {
			switch {
			case f.Group == "operator" && f.Cluster == id && (opsNoAnswer.MatchString(f.Detail) || whyHas(strings.ToLower(f.Detail), "no primary", "topology", "primary not found")):
				d.follows("operator-waits", "The operator finds no primary", whyCut(f.Detail, 160), nil, f.Evidence...)
				d.keys[f.ID] = true
			case f.Group == "cr" && f.Obj != nil && f.Obj.UID == cr.Ref().UID:
				d.keys[f.ID] = true
			}
		}
		slices.SortStableFunc(d.Steps, func(a, z opsStep) int { return opsStepOrder[a.Role] - opsStepOrder[z.Role] })
		d.Severity, d.Stake, d.Rank = "critical", opsStakeDown, "no member is the primary, so nobody takes writes and no proxy lets clients through"
		d.Clause = "every member of " + name + " stopped at once, and the group has no primary yet"
		kc := opsKubectl(cr.Metadata.Namespace)
		if cr.Str("spec.mysql.autoRecovery") == "false" {
			d.step(opsCause, opsRecorded, "", "The operator is told not to start it by itself", "With autoRecovery off, it waits for a person.", cr, c.Cite(cr, "spec.mysql.autoRecovery", "automatic recovery is off"))
			slices.SortStableFunc(d.Steps, func(a, z opsStep) int { return opsStepOrder[a.Role] - opsStepOrder[z.Role] })
			d.next("Compare what the members have", "Start from the one whose GTID_EXECUTED holds all of the others'. Starting from another one loses what only that one has.", kc+"get pods -l "+instLabel+"="+name+","+compLabel+"=database -o name | xargs -I{} "+kc+"logs {} -c mysql --tail=200 | grep -E 'FULL_CLUSTER_CRASH|GTID_EXECUTED'")
			d.next("Start the group from it", "In MySQL Shell on that member. It asks for the password.", kc+"exec -it "+s.pods[0].name+" -c mysql -- mysqlsh --js -u root -p -h localhost -e 'dba.rebootClusterFromCompleteOutage()'")
			d.next("Or let the operator do it", "", opsPatch(cr, "spec.mysql.autoRecovery", true))
		} else {
			d.next("Give the operator some minutes", "spec.mysql.autoRecovery is on. Once every mysql pod runs, the operator starts the group from the member with the most transactions by itself. If the pods do not all come up, put that right first.", kc+"get pods -l "+instLabel+"="+name+" -w")
			d.next("If it is still so after ten minutes, do it by hand", "In MySQL Shell on the member with the most transactions. It asks for the password.", kc+"exec -it "+s.pods[0].name+" -c mysql -- mysqlsh --js -u root -p -h localhost -e 'dba.rebootClusterFromCompleteOutage()'")
		}
		d.alt("The members run and only cannot reach each other", "Their logs name the others as unreachable, and no line says FULL_CLUSTER_CRASH.", kc+"logs "+s.pods[0].name+" -c mysql --tail=50")
		d.alt("It has recovered since", "The Error condition of the resource is False, and its state is ready.", kc+"get "+opsResource(cr)+" "+name)
		d.Test = &opsTest{Kind: "db-primary", Args: map[string]string{"ns": cr.Metadata.Namespace, "cluster": name}}
		d.done()
	}
}
