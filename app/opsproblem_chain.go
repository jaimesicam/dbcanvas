package main

import (
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
	"time"
)

// opsproblem_chain.go: what a pod's trouble does to what is above it.

// opsPodSet are the pods that do one job together: a cluster's members, a replica set, its proxies.
type opsPodSet struct {
	kind  string // pxc | mysql | mongo | config | pg | proxy | mongos | operator | job | pitr | repo | "" for something else
	role  string // for the signature: pxc, haproxy, rs0, pgbouncer, operator, or the workload's name
	label string // in a sentence: "cluster1's PXC members"
	want  int
	ready int
	pods  []*whyPod
	works []*opsObj
	cr    *opsObj // the custom resource on top, nil when there is none
}

// members says whether the set holds the data.
func (s *opsPodSet) members() bool {
	switch s.kind {
	case "pxc", "mysql", "mongo", "config", "pg":
		return true
	}
	return false
}

// workOf is what keeps a pod running: the last owner that is not a custom resource.
func (b *opsBuild) workOf(p *whyPod) *opsObj {
	o := b.obj(p)
	for range 6 {
		var up *opsObj
		for _, x := range b.c.From(o, edgeOwns) {
			switch x.Kind {
			case "StatefulSet", "Deployment", "ReplicaSet", "DaemonSet", "Job", "CronJob":
				up = x
			}
		}
		if up == nil {
			break
		}
		o = up
	}
	if o.Kind == "Pod" {
		return nil
	}
	return o
}

// tops are the custom resources above an object, the nearest first: PostgresCluster, PerconaPGCluster.
func (b *opsBuild) tops(o *opsObj) (out []*opsObj) {
	first := o
	defer func() {
		// An older capture leaves the PostgresCluster in the middle out: the label still names the cluster.
		if n := first.Metadata.Labels[pgoLabel+"cluster"]; n != "" && len(out) == 0 {
			for _, k := range []string{"PostgresCluster", "PerconaPGCluster"} {
				if x := b.c.byRef[k8sRefKey(k, first.Metadata.Namespace, n)]; x != nil {
					out = append(out, x)
				}
			}
		}
	}()
	seen := map[*opsObj]bool{}
	for range 8 {
		var up *opsObj
		for _, x := range b.c.From(o, edgeOwns) {
			if up == nil || k8sIsDatabaseKind(x.Kind) {
				up = x
			}
		}
		if up == nil || seen[up] {
			return out
		}
		seen[up] = true
		if len(k8sManagedGroups[k8sGroupOf(up.k3dRawItem)]) > 0 {
			out = append(out, up)
		}
		o = up
	}
	return out
}

// above is OpenEverest's DatabaseCluster that an operator's resource, or anything under it, was made from.
func (b *opsBuild) above(o *opsObj) *opsObj {
	if o == nil {
		return nil
	}
	if cl := b.c.Cluster(b.c.ClusterOf(o.Ref())); cl != nil && cl.Obj != nil && cl.Obj.Kind == "DatabaseCluster" {
		if x := b.c.ByRef(cl.Obj); x != o {
			return x
		}
	}
	// Without uids and owners it is known by its name: OpenEverest gives the resource its own.
	cr := o
	if t := b.top(o); t != nil {
		cr = t
	}
	if x := b.c.Obj("DatabaseCluster", cr.Metadata.Namespace, cr.Metadata.Name); x != nil && x != o && k8sIsDatabaseKind(cr.Kind) {
		return x
	}
	return nil
}

// oneCluster: two ids are the same database, where OpenEverest's resource and the one below it are both
// in the list of clusters.
func (b *opsBuild) oneCluster(x, y string) bool {
	if x == y {
		return true
	}
	of := func(id string) *opsObj {
		cl := b.c.Cluster(id)
		if cl == nil || cl.Obj == nil {
			return nil
		}
		o := b.c.ByRef(cl.Obj)
		if up := b.above(o); up != nil {
			return up
		}
		return o
	}
	o := of(x)
	return o != nil && o == of(y)
}

// top is the custom resource a person changes: the uppermost one that is a database.
func (b *opsBuild) top(o *opsObj) *opsObj {
	if o == nil {
		return nil
	}
	l := b.tops(o)
	if n := len(l); n > 1 && l[n-1].Kind == "DatabaseCluster" { // see above()
		l = l[:n-1]
	}
	for i := len(l) - 1; i >= 0; i-- {
		if k8sIsDatabaseKind(l[i].Kind) {
			return l[i]
		}
	}
	return nil
}

var opsEngineWords = map[string]string{"pxc": "PXC members", "mysql": "MySQL members", "mongo": "members", "config": "config servers", "pg": "PostgreSQL instances", "mongos": "mongos routers"}

func (b *opsBuild) setOf(p *whyPod) *opsPodSet {
	me, o := b.workOf(p), b.obj(p)
	s := &opsPodSet{cr: b.top(o)}
	add := func(q *whyPod) {
		s.pods = append(s.pods, q)
		if k8sPodReady(q.it) {
			s.ready++
		}
		if x := b.workOf(q); x != nil {
			for _, y := range s.works {
				if y == x {
					return
				}
			}
			s.works = append(s.works, x)
			s.want += whyReplicas(x.k3dRawItem).want
		}
	}
	if db, ok := k8sDBPodOf(p.it); ok {
		s.kind, s.role = db.kind, orDefault(db.set, orDefault(db.proxy, db.kind))
		for _, x := range b.c.Kind("Pod") {
			if q, ok := k8sDBPodOf(x.k3dRawItem); ok && x.Metadata.Namespace == p.ns && q.cluster == db.cluster && q.kind == db.kind && q.set == db.set && q.proxy == db.proxy {
				add(b.w.podOf(x.k3dRawItem))
			}
		}
		s.label = db.cluster + "'s " + orDefault(opsEngineWords[db.kind], db.proxy+" pods")
		if db.kind == "mongo" || db.kind == "config" {
			s.label = "replica set " + db.set
		}
		if len(s.works) == 0 || s.members() { // a Deployment has one pod more while it is rolled out
			s.want = max(s.want, len(s.pods))
		}
		if n, ok := s.cr.Num("spec.instances"); ok && len(s.works) == 0 && db.kind == "pg" { // CloudNativePG makes pods, not a StatefulSet
			s.want = max(s.want, int(n))
		}
		return s
	}
	if me == nil {
		s.role, s.label, s.want = p.name, "pod "+p.name, 1
		add(p)
		return s
	}
	for _, q := range b.w.podsUnder(k8sUID(me.k3dRawItem)) {
		if q.st.Phase != "Succeeded" && !(q.st.Phase == "Failed" && me.Kind != "Job") {
			add(q)
		}
	}
	s.want = whyReplicas(me.k3dRawItem).want
	s.role, s.label = opsStableName(me.Metadata.Name), me.Kind+" "+me.Metadata.Name
	n := me.Metadata.Name
	switch {
	case me.Kind == "Job" || me.Kind == "CronJob":
		s.kind, s.role = "job", "job"
	case opsIsOperator(me) || len(b.c.To(me, edgeManages)) > 0:
		s.kind, s.role, s.label = "operator", "operator", "the operator "+n
	case strings.HasSuffix(n, "-pitr") || strings.Contains(n, "binlog-server"):
		s.kind, s.role = "pitr", "pitr"
	case strings.HasSuffix(n, "-repo-host"):
		s.kind, s.role = "repo", "repo-host"
	}
	return s
}

// opsRisked is what a set's state puts at risk, how bad that is, and why it ranks where it does.
type opsRisked struct {
	stake, sev, rank   string
	rule, title, words string // what happens next, "" for nothing worth saying
}

func opsStakeOf(s *opsPodSet) opsRisked {
	of := fmt.Sprintf("%d of %d", s.ready, s.want)
	switch {
	case s.members() && s.ready == 0:
		return opsRisked{stake: opsStakeDown, sev: "critical", rank: "none of " + s.label + " is ready, so the database does not answer"}
	case s.members() && s.ready < s.want:
		left := s.ready - 1
		switch {
		case s.ready == 1:
			return opsRisked{opsStakeRedundancy, "critical", fmt.Sprintf("one of %d members is ready: there is no other to take over", s.want),
				"last-member", "The last member that is ready has nobody to take over from it", "If it stops, the database does not answer."}
		case (s.kind == "pxc" || s.kind == "mysql") && left*2 <= s.ready:
			// The member that left is no longer counted: two are the whole group now.
			return opsRisked{opsStakeRedundancy, "critical", of + " members: one more loss stops writes",
				"quorum", "One more member lost stops writes", fmt.Sprintf("%d members are left. If one of them is lost without stopping cleanly, the other is no majority and refuses queries.", s.ready)}
		case (s.kind == "mongo" || s.kind == "config") && left*2 <= s.want:
			return opsRisked{opsStakeRedundancy, "critical", of + " members: one more loss stops writes",
				"quorum", "One more member lost stops writes", fmt.Sprintf("A replica set of %d needs %d members to have a primary.", s.want, s.want/2+1)}
		}
		return opsRisked{stake: opsStakeRedundancy, sev: "warning", rank: of + " members are ready, and the rest can still lose one"}
	case (s.kind == "proxy" || s.kind == "mongos") && s.ready == 0:
		return opsRisked{stake: opsStakeDown, sev: "critical", rank: "no " + s.role + " pod is ready, so clients that connect through it get no answer"}
	case (s.kind == "proxy" || s.kind == "mongos") && s.ready < s.want:
		return opsRisked{stake: opsStakeRedundancy, sev: "warning", rank: of + " " + s.role + " pods are ready, and clients still get through"}
	case s.kind == "operator" && s.ready < s.want:
		return opsRisked{stake: opsStakeRedundancy, sev: "critical", rank: "while the operator is down nothing is repaired, changed or backed up"}
	case s.kind == "pitr" && s.ready < s.want:
		return opsRisked{stake: opsStakeData, sev: "critical", rank: "changes since the last backup are not saved"}
	case s.kind == "repo" && s.ready < s.want:
		return opsRisked{stake: opsStakeData, sev: "critical", rank: "backups and the write-ahead log have nowhere to go"}
	case s.cr == nil && s.ready < s.want:
		return opsRisked{stake: opsStakeHygiene, sev: "warning", rank: "it is not part of a database cluster"}
	case s.ready < s.want:
		return opsRisked{stake: opsStakeHygiene, sev: "warning", rank: "the database serves without it"}
	}
	if s.ready < len(s.pods) {
		return opsRisked{stake: opsStakeHygiene, sev: "warning", rank: "the pods from before the change still serve"}
	}
	return opsRisked{stake: opsStakeHygiene, sev: "warning", rank: "every pod is ready at the capture"}
}

// upAll follows pods of several jobs upwards, and takes the worst of what they put at risk.
func (d *opsDraft) upAll(pods []*whyPod) {
	var sets []*opsPodSet
	of := map[string][]*whyPod{}
	for _, p := range pods {
		s := d.b.setOf(p)
		if of[s.label] == nil {
			sets = append(sets, s)
		}
		of[s.label] = append(of[s.label], p)
	}
	var worst opsRisked
	risks := map[string]bool{}
	var later []opsRisked
	for i, s := range sets {
		d.up(s, of[s.label]...)
		r := opsStakeOf(s)
		if i == 0 || opsStakeRank[r.stake] < opsStakeRank[worst.stake] || r.stake == worst.stake && opsSeverityRank[r.sev] < opsSeverityRank[worst.sev] {
			worst = r
		}
		if r.title != "" && !risks[r.title] {
			risks[r.title] = true
			later = append(later, r)
		}
		if d.role == "" {
			d.role = s.role
		}
		if s.members() && (s.ready == 0 || d.b.comingUp(s)) {
			d.proxies(s)
		}
	}
	d.heldBackups()
	d.operatorSays()
	for _, r := range later {
		d.risk(r.rule, r.title, r.words)
	}
	if len(sets) > 0 {
		d.Stake, d.Severity, d.Rank = worst.stake, worst.sev, worst.rank
	}
}

// proxies joins the pods in front of a cluster to the problem that keeps all of its members down: their
// probes ask the database. One that has a cause of its own (its image, its place) keeps that.
func (d *opsDraft) proxies(s *opsPodSet) {
	b := d.b
	db, ok := k8sDBPodOf(s.pods[0].it)
	if !ok {
		return
	}
	var pods []*whyPod
	var cites []opsCite
	for _, p := range b.freePods() {
		q, ok := k8sDBPodOf(p.it)
		if !ok || q.kind != "proxy" && q.kind != "mongos" || q.cluster != db.cluster || p.ns != s.pods[0].ns || p.ready() || !opsLive(p) || p.spec.NodeName == "" {
			continue
		}
		if slices.ContainsFunc(p.conts, func(x whyContSt) bool { r := b.w.contRank(p, x); return r == rankImage || r == rankConfig }) {
			continue
		}
		pods = append(pods, p)
		o := b.obj(p)
		cd, _ := whyCondition(p.conds, "Ready")
		cites = append(cites, opsAtTime(b.c.Cite(o, "status.conditions[type=Ready].status", p.name+" is not ready"), cd.At))
		for _, e := range b.events(o) {
			if e.Reason == "Unhealthy" {
				cites = append(cites, b.c.CiteEvent(e, "what the probe of "+p.name+" got"))
				break
			}
		}
	}
	if len(pods) == 0 {
		return
	}
	title := opsNames(pods) + plural(len(pods), " has", " have") + " no member to send clients to"
	if s.ready > 0 {
		title = opsNames(pods) + plural(len(pods), " is", " are") + " not ready again yet"
	}
	d.follows("proxy-no-member", title, "A proxy is ready only while a member behind it answers.", b.obj(pods[0]), cites[:min(6, len(cites))]...)
	p := b.setOf(pods[0])
	d.up(p, pods...)
}

// heldBackups are the backups the operator holds back while the cluster is not ready.
func (d *opsDraft) heldBackups() {
	b, id := d.b, d.b.c.ClusterOf(d.Obj)
	if id == "" || !slices.ContainsFunc(d.Steps, func(s opsStep) bool { return s.Obj != nil && strings.EqualFold(s.Obj.Kind, "PerconaXtraDBCluster") }) {
		return
	}
	var cites []opsCite
	var first *opsObj
	for _, x := range opsBackupsIn(b.c) {
		if !strings.EqualFold(x.b.State, "suspended") || b.c.ClusterOf(x.o.Ref()) != id || b.backupTaken(&opsPbRun{o: x.o}) {
			continue
		}
		at, _ := opsStatePath(x.o)
		first = orObj(first, x.o)
		cites = append(cites, b.c.Cite(x.o, at, "backup "+x.o.Metadata.Name+" is Suspended"))
		for _, f := range b.finds {
			if f.Group == "backup" && f.Obj != nil && f.Obj.Kind == x.o.Kind && f.Obj.Name == x.o.Metadata.Name {
				d.keys[f.ID] = true
			}
		}
	}
	if first != nil {
		d.keysOf("log", "pxcop-backup-unfinished")
		d.follows("backup-held", fmt.Sprintf("%d %s held back", len(cites), plural(len(cites), "backup is", "backups are")), "The operator does not let a backup run while the cluster is not ready.", first, cites...)
	}
}

// up adds what follows from these pods being down, upwards: the workload short, the rollout that
// stopped, the budget, the custom resource, the operator that waits.
func (d *opsDraft) up(s *opsPodSet, pods ...*whyPod) {
	b, c := d.b, d.b.c
	d.pods = append(d.pods, pods...)
	var works, crs, budgets []*opsObj
	push := func(l []*opsObj, o *opsObj) []*opsObj {
		for _, x := range l {
			if x == o {
				return l
			}
		}
		return append(l, o)
	}
	for _, p := range pods {
		o := b.obj(p)
		d.touch(o)
		d.words = append(d.words, p.name)
		for _, x := range c.From(o, edgeOwns) {
			d.touch(x) // the ReplicaSet between
		}
		if x := b.workOf(p); x != nil {
			works = push(works, x)
		}
		for _, x := range b.tops(o) {
			crs = push(crs, x)
		}
		for _, x := range c.From(o, edgeSelects) {
			if x.Kind == "PodDisruptionBudget" {
				budgets = push(budgets, x)
			}
		}
	}
	for _, x := range works {
		r := whyReplicas(x.k3dRawItem)
		if x.Kind == "Job" || r.ready >= r.want {
			d.touch(x)
			if x.Kind == "Deployment" && r.ready > 0 {
				d.then("Deployment "+x.Metadata.Name+" keeps its pods from before the change", "It takes them away only when a new one is ready.", x, c.Cite(x, "status.unavailableReplicas", "a new pod is not available"), c.Cite(x, "status.readyReplicas", fmt.Sprintf("%d ready", r.ready)))
			}
			continue
		}
		cites := opsReadyCites(c, x, r)
		d.then(fmt.Sprintf("%s %s has %d of %d pods ready", x.Kind, x.Metadata.Name, r.ready, r.want), "", x, cites...)
		if opsUnfinished(r) {
			d.then(fmt.Sprintf("Its rollout stopped at %d of %d pods", r.updated, r.want), "The other pods still run what was there before, and get the change when they are next restarted.", x,
				c.Cite(x, "status.updatedReplicas", fmt.Sprintf("%d of %d pods have the new revision", r.updated, r.want)))
		}
	}
	for _, x := range budgets {
		if left, ok := x.Num("status.disruptionsAllowed"); ok && left == 0 {
			d.then("Budget "+x.Metadata.Name+" lets no other pod go", "A node drain waits until the pod is ready again.", x, c.Cite(x, "status.disruptionsAllowed", "no disruption is allowed"))
		}
	}
	if s.role != "" {
		d.comps[s.role] = true
	}
	d.comps[map[string]string{"pg": "postgresql", "config": "configsvr"}[s.kind]] = true
	for _, x := range crs {
		d.resource(x, s)
	}
	if s.kind == "operator" && len(works) > 0 && s.ready == 0 {
		var names []string
		for _, x := range c.To(works[0], edgeManages) {
			if k8sIsDatabaseKind(x.Kind) {
				names = append(names, x.Metadata.Name)
				d.Objs = append(d.Objs, *x.Ref())
			}
		}
		if len(names) > 0 {
			d.follows("operator-down", "Nobody looks after "+whyList(names, 4), "Until the operator runs, no change is carried out, no member is repaired and no backup is started.", works[0])
		}
	}
}

// resource adds a custom resource that is not ready, with what it says about the component.
func (d *opsDraft) resource(x *opsObj, s *opsPodSet) {
	at, word := opsStatePath(x)
	if opsStateGood(word) {
		d.Objs = append(d.Objs, *x.Ref())
		return
	}
	c := d.b.c
	cites := []opsCite{c.Cite(x, at, "its state is "+opsStateSaid(word))}
	// PSMDB keeps one time per condition: one from long before this problem is about another.
	if left := d.b.left(x); left.At != "" && (d.Since == 0 || opsMS(left.At) >= d.Since-(10*time.Minute).Milliseconds()) {
		ct := c.Cite(x, "status.conditions["+fmt.Sprint(left.n)+"].lastTransitionTime", "it left ready")
		ct.At = opsMS(left.At)
		cites = append(cites, ct)
	}
	for _, f := range d.b.finds {
		if f.Group == "cr" && f.Obj != nil && f.Obj.UID == x.Ref().UID && (f.key == "condition" && f.Severity != "note" || d.comps[f.comp] && f.comp != "") {
			cites = append(cites, f.Evidence...)
		}
	}
	title := x.Kind + " " + x.Metadata.Name + " is " + opsStateSaid(word)
	for i := range d.Steps { // said already, for another component
		if d.Steps[i].Title == title {
			d.Steps[i].Evidence = opsUsable(append(d.Steps[i].Evidence, cites...))
			return
		}
	}
	d.then(title, "", x, cites...)
}

// opsStateSaid is a state an operator writes, as it reads after "is".
func opsStateSaid(word string) string {
	if strings.EqualFold(word, "error") {
		return "in state error"
	}
	return word
}

type opsLeft struct {
	At string
	n  int
}

// left is when a resource last stopped being ready, from its conditions. PXC and PSMDB append one per
// change of state; the others have one per kind.
func (b *opsBuild) left(x *opsObj) (out opsLeft) {
	conds := whyConditions(x.k3dRawItem)
	ready := ""
	for _, cd := range conds {
		if strings.EqualFold(cd.Type, "ready") {
			if cd.Status == "False" {
				ready = "" // the condition itself went to False: that is the time
				out = opsLeft{cd.At, 0}
			} else {
				ready = max(ready, cd.At)
			}
		}
	}
	if out.At != "" {
		for i, cd := range conds {
			if strings.EqualFold(cd.Type, "ready") {
				out.n = i
			}
		}
		return out
	}
	if ready == "" {
		return opsLeft{}
	}
	for i, cd := range conds {
		if cd.At > ready && cd.Status == "True" && (strings.EqualFold(cd.Type, "initializing") || strings.EqualFold(cd.Type, "error")) && (out.At == "" || cd.At < out.At) {
			out = opsLeft{cd.At, i}
		}
	}
	return out
}

// operatorSays adds the operator's repeated message about this problem.
func (d *opsDraft) operatorSays() {
	var best *opsFinding
	for _, f := range d.b.finds {
		if f.Group == "operator" && f.Severity != "note" && d.explains(f) && (best == nil || f.live && !best.live || f.live == best.live && f.At > best.At) {
			best = f
		}
	}
	if best == nil || len(best.Evidence) == 0 {
		return
	}
	d.step(opsConsequence, opsRecorded, "", "The operator waits for it, and says so", whyCut(best.Detail, 300), nil, best.Evidence...)
}

// crashSince is when a container's trouble began, as far back as the capture remembers.
func (b *opsBuild) crashSince(o *opsObj, c whyContSt) (int64, string) {
	at, how := int64(0), ""
	take := func(ms int64, say string) {
		if ms > 0 && (at == 0 || ms < at) {
			at, how = ms, say
		}
	}
	for _, t := range []*whyTerm{c.LastState.Terminated, c.State.Terminated} {
		if t != nil {
			take(opsMS(t.FinishedAt), "when its last run ended; Kubernetes keeps only the last one")
		}
	}
	for _, e := range b.events(o) {
		if e.Reason == "BackOff" && strings.Contains(e.Message, c.Name) {
			take(opsMS(e.First), "the first back-off event that Kubernetes still had")
		}
	}
	return at, how
}

// ---------------------------------------------------------------- the end of a log

// opsLogTail is a container's log in the capture: which file, and the lines from the end that say something.
type opsLogTail struct {
	File  string
	Prev  bool // of the run before
	All   bool // every container of the pod in one file
	Lines []opsLine
}

// logFiles are the files that hold what a container said, the most telling first.
func (b *opsBuild) logFiles(p *whyPod, cont string) (out []opsLogTail) {
	base := p.ns + "/" + p.name + "/"
	add := func(name string, prev, all bool) {
		if len(b.c.Files[name]) > 0 {
			out = append(out, opsLogTail{File: name, Prev: prev, All: all})
		}
	}
	add("dbcanvas-extra/previous/"+base+cont+".log", true, false)
	add(base+cont+".log", false, false)
	if cont == "pxc" || cont == "mysql" {
		add(base+"var/lib/mysql/mysqld-error.log", false, false)
	}
	if cont == "database" {
		var l []string
		for name := range b.c.Files {
			if strings.HasPrefix(name, base+"pg_log/") {
				l = append(l, name)
			}
		}
		sort.Strings(l)
		for _, name := range l {
			add(name, false, false)
		}
	}
	if opsIsDBContainer(cont) { // the log collector's copy of the server's own log, as JSON
		add(base+"logs.log", false, false)
	}
	add(base+"logs.txt", false, true)
	return out
}

// lastWords cites the end of a container's log: the errors near the end, or the last lines.
func (b *opsBuild) lastWords(p *whyPod, cont string, n int) (out []opsCite) {
	for _, t := range b.logFiles(p, cont) {
		l := b.c.Text(t.File)
		var bad, any []int
		for i := l.Len() - 1; i >= 0 && i >= l.Len()-80; i-- {
			s := strings.TrimSpace(l.At(i))
			if s == "" || strings.HasPrefix(s, "+ ") || strings.HasPrefix(s, "++ ") {
				continue
			}
			if len(any) < n {
				any = append(any, i+1)
			}
			if len(bad) < n && opsBadLine.MatchString(s) {
				bad = append(bad, i+1)
			}
		}
		if len(bad) == 0 {
			bad = any
		}
		sort.Ints(bad)
		say := "the end of the log of container " + cont
		switch {
		case t.Prev:
			say += ", of the run before"
		case t.All:
			say = "the end of the pod's log, all of its containers in one"
		case path.Base(t.File) != cont+".log":
			say = "the end of " + path.Base(t.File)
		}
		for _, i := range bad {
			out = append(out, b.c.CiteLine(t.File, i, "", say))
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}
