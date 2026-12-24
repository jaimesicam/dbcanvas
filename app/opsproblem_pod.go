package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// opsproblem_pod.go: causes that are found at a pod.

// opsLive says whether a pod is meant to run: not finished, not on its way out.
func opsLive(p *whyPod) bool {
	return p.st.Phase != "Succeeded" && p.st.Phase != "Failed" && p.it.Metadata.DeletionTimestamp == ""
}

// ofBackup says whether a pod does a backup's or a restore's work: those are read with the backups.
func (b *opsBuild) ofBackup(p *whyPod) bool {
	me := b.workOf(p)
	return me != nil && me.Kind == "Job" && (b.backupOf(me) != nil || opsJobOfBackup(me)) // the Job of a backup outlives it
}

// opsJobOfBackup knows such a Job without the backup: by the name Percona's MySQL operators give it, and by
// the label of the PostgreSQL operators.
func opsJobOfBackup(job *opsObj) bool {
	return strings.HasPrefix(job.Metadata.Name, "xb-") || job.Metadata.Labels["postgres-operator.crunchydata.com/pgbackrest-backup"] != ""
}

// backupOf is the backup or restore that asked for a Job.
func (b *opsBuild) backupOf(job *opsObj) *opsObj {
	for _, o := range append(b.c.To(job, edgeMadeBy), b.c.From(job, edgeOwns)...) {
		if opsIsBackupKind(o.Kind) {
			return o
		}
	}
	for _, o := range b.c.Objs {
		if opsIsBackupKind(o.Kind) && o.Metadata.Namespace == job.Metadata.Namespace && strings.HasPrefix(job.Metadata.Name, "xb-"+o.Metadata.Name) {
			return o
		}
	}
	return nil
}

func opsNames(pods []*whyPod) string { return whyList(whyPodNames(pods), 3) }

// newest is the newest event of a pod with one of the reasons.
func (b *opsBuild) newest(p *whyPod, reasons ...string) *k8sEvent {
	for _, e := range b.events(b.obj(p)) {
		if slices.Contains(reasons, e.Reason) {
			return &e
		}
	}
	return nil
}

// started is when a pod last got further: a mount that failed before that has worked since.
func (b *opsBuild) started(p *whyPod) int64 {
	if e := b.newest(p, "Pulled", "Created", "Started"); e != nil {
		return opsMS(e.Last)
	}
	return 0
}

// ---------------------------------------------------------------- nodes

// nodeTrouble: a node whose Ready condition is not True, and the pods on it. Pods that were evicted
// are joined to the node that evicted them. Must not fire for a node that is only cordoned.
func (b *opsBuild) nodeTrouble() {
	for _, n := range b.w.allNodes() {
		o := b.c.Obj("Node", "", n.name)
		var evicted []*whyPod
		for _, p := range b.freePods() {
			if p.spec.NodeName == n.name && p.st.Phase == "Failed" && p.st.Reason == "Evicted" {
				evicted = append(evicted, p)
			}
		}
		var press []whyCond
		for _, cd := range n.conds {
			if cd.Type != "Ready" && cd.Status == "True" && opsNodeTrouble(cd.Type) {
				press = append(press, cd)
			}
		}
		switch {
		case n.lost():
			b.nodeLost(o, n)
		case len(press) > 0 || len(evicted) > 0:
			b.nodeShort(o, n, press, evicted)
		}
	}
}

func (b *opsBuild) nodeLost(o *opsObj, n *whyNode) {
	d := b.draft("node-lost", "critical", o, "node")
	d.logs = true
	d.Title = "Node " + n.name + " is not Ready"
	d.Detail = orDefault(n.ready.Message, "Its kubelet does not report.")
	ct := opsAtTime(b.c.Cite(o, "status.conditions[type=Ready].status", "its Ready condition is "+n.ready.Status), n.ready.At)
	d.cause(d.Title, whyCut(n.ready.Message, 300), o, ct, b.c.Cite(o, "status.conditions[type=Ready].reason", "the reason Kubernetes gives"))
	d.since(opsMS(n.ready.At), "when the node's Ready condition changed")
	var pods []*whyPod
	for _, x := range b.c.Kind("Pod") {
		if p := b.w.podOf(x.k3dRawItem); p.spec.NodeName == n.name && p.st.Phase != "Succeeded" && b.took[p.uid] == nil {
			pods = append(pods, p)
		}
	}
	db := slices.DeleteFunc(slices.Clone(pods), func(p *whyPod) bool { return isSystemNamespace(p.ns) || p.pinned() })
	d.pods = append(d.pods, pods...)
	for _, p := range pods { // coredns and the like: short because of the node, and named with it
		if !slices.Contains(db, p) && !p.pinned() {
			d.touch(b.workOf(p))
		}
		if !slices.Contains(db, p) {
			d.touch(b.obj(p))
		}
	}
	if len(db) > 0 {
		var cites []opsCite
		for _, p := range db[:min(4, len(db))] {
			cites = append(cites, b.c.Cite(b.obj(p), "spec.nodeName", "pod "+p.name+" is on "+n.name))
		}
		d.then(fmt.Sprintf("%d %s on it: %s", len(db), plural(len(db), "pod is", "pods are"), opsNames(db)), "Nobody can say whether they still run.", b.obj(db[0]), cites...)
		var tied []string
		for _, p := range db {
			for _, cl := range b.c.To(b.obj(p), edgeMounts) {
				for _, pv := range b.c.To(cl, edgeMounts) {
					for _, x := range b.c.To(pv, edgeMounts) {
						if x == o && !slices.Contains(tied, cl.Metadata.Name) {
							tied = append(tied, cl.Metadata.Name)
							d.touch(cl)
						}
					}
				}
			}
		}
		d.upAll(db)
		for _, p := range db { // what a member on it leaves behind: the proxies elsewhere lose it too
			if s := b.setOf(p); s.members() {
				d.proxies(s)
				break
			}
		}
		if len(tied) > 0 {
			d.risk("local-volume", "Their data is on that node alone", "The volumes of "+whyList(tied, 4)+" cannot be used from another node, so these pods wait for this one.")
		}
	}
	if d.Stake == "" || len(db) == 0 {
		d.Stake, d.Severity, d.Rank = opsStakeRedundancy, "critical", "no database pod is on it, but what it carried is gone"
	}
	d.Clause = "node " + n.name + " is not Ready" + b.sinceWords(d.Since) + map[bool]string{true: ", with " + fmt.Sprint(len(db)) + " " + plural(len(db), "pod", "pods") + " on it", false: ""}[len(db) > 0]
	d.alt("The node runs and only its way to the API server is cut", "The kubelet's own log on the node goes on, and shows failed calls to the API server.", "journalctl -u kubelet --since '1 hour ago' | tail -50   # on "+n.name)
	d.alt("The machine is off, or its kubelet has stopped", "The node does not answer at all, or its service is not active.", "systemctl status kubelet   # on "+n.name)
	d.next("Look at the node", "The conditions say what the kubelet reported last.", "kubectl describe node "+n.name)
	if len(db) > 0 {
		d.next("Do not force its pods away while it may still run", "Two members with one volume, or one name, damage data. Delete the pods by force only when the machine is certainly off.", "")
	}
	d.Test = &opsTest{Kind: "node-condition", Args: map[string]string{"node": n.name, "type": "Ready"}}
	d.MakeIt = "node-lost"
	d.done()
}

// opsLowRe is what the kubelet says it ran out of when it evicts.
var opsLowRe = regexp.MustCompile(`low on resource: ([\w./-]+)`)

func (b *opsBuild) nodeShort(o *opsObj, n *whyNode, press []whyCond, evicted []*whyPod) {
	d := b.draft("node-pressure", "warning", o, "node")
	what, cites := "", []opsCite{}
	for _, cd := range press {
		what = orDefault(what, cd.Type)
		cites = append(cites, opsAtTime(b.c.Cite(o, "status.conditions[type="+cd.Type+"].status", "the kubelet reports "+cd.Type), cd.At))
		d.since(opsMS(cd.At), "when the node's "+cd.Type+" condition changed")
	}
	low := ""
	for _, p := range evicted {
		if m := opsLowRe.FindStringSubmatch(p.st.Message); m != nil {
			low = strings.TrimSuffix(m[1], ".")
		}
	}
	d.Now = len(press) > 0
	switch {
	case what != "":
		d.Title = "Node " + n.name + " is under " + what
	default:
		d.Title = "Node " + n.name + " ran low on " + orDefault(low, "a resource") + " and evicted pods"
	}
	if len(cites) > 0 {
		d.cause(d.Title, whyCut(press[0].Message, 300), o, cites...)
	}
	var waits []*whyPod
	if len(evicted) > 0 {
		var ev []opsCite
		for _, p := range evicted[:min(4, len(evicted))] {
			ct := b.c.Cite(b.obj(p), "status.message", "the kubelet's reason for evicting "+p.name)
			ct.At = opsMS(b.w.podEndedAt(p))
			ev = append(ev, ct)
			d.since(ct.At, "when the first pod was evicted, of those still listed")
		}
		add := d.then
		if len(cites) == 0 {
			add = d.cause
		}
		add(fmt.Sprintf("It evicted %d %s: %s", len(evicted), plural(len(evicted), "pod", "pods"), opsNames(evicted)), whyCut(evicted[0].st.Message, 240), b.obj(evicted[0]), ev...)
	}
	for _, p := range b.freePods() { // pods that may not come here while the pressure lasts
		if s, ok := b.sched(p); ok && len(press) > 0 && slices.ContainsFunc(s.Reasons, func(r k8sSchedReason) bool { return r.Kind == schedTaint && strings.HasSuffix(r.Arg, "-pressure") }) {
			waits = append(waits, p)
		}
	}
	if len(waits) > 0 {
		cd, _ := whyCondition(waits[0].conds, "PodScheduled")
		d.follows("pressure-taint", opsNames(waits)+plural(len(waits), " finds", " find")+" no node", "A node under pressure takes no new pod.", b.obj(waits[0]),
			opsAtTime(b.c.Cite(b.obj(waits[0]), "status.conditions[type=PodScheduled].message", "what the scheduler said"), cd.At))
	}
	all := append(slices.Clone(evicted), waits...)
	d.Stake, d.Rank = opsStakeHygiene, "nothing is down because of it at the capture"
	if len(all) > 0 {
		d.upAll(all)
	}
	if d.Now && d.Stake == opsStakeHygiene {
		d.Stake, d.Severity, d.Rank = opsStakeDeadline, "warning", "a node under pressure evicts pods until it has room again"
	}
	d.Clause = opsMid(d.Title)
	d.alt("Something outside Kubernetes fills the node", "The pods on it use less than the node says is taken.", "kubectl describe node "+n.name+"; kubectl top pod -A --sort-by=memory")
	d.next("See what fills the node", "Compare what the pods ask for with what they use.", "kubectl describe node "+n.name)
	if len(evicted) > 0 && len(evicted) == len(b.failedStill(evicted)) {
		d.next("Clear the evicted pods", "They are only records: what replaced them runs elsewhere.", opsKubectl(evicted[0].ns)+"delete pod --field-selector=status.phase=Failed")
	}
	if len(press) > 0 {
		d.Test = &opsTest{Kind: "node-condition", Args: map[string]string{"node": n.name, "type": what}}
	}
	d.done()
}

func (b *opsBuild) failedStill(l []*whyPod) (out []*whyPod) {
	for _, p := range l {
		if p.st.Phase == "Failed" {
			out = append(out, p)
		}
	}
	return out
}

// ---------------------------------------------------------------- a Secret or ConfigMap that is not there

type opsMissed struct {
	kind, ns, name, key string
	pod                 *whyPod // nil: the pod is gone, its event is not
	podName             string
	cite                opsCite
	first               int64
	bak                 *opsObj // the backup whose own error says so
	last                int64   // when it was last said: a container that needs it and started later has it
}

// opsMissingOf1 reads "a Secret, a ConfigMap or one of its keys is not there" out of a message.
func opsMissedIn(msg string, p *whyPod) (kind, name, key string, ok bool) {
	if m := whyKeyRe.FindStringSubmatch(msg); m != nil {
		name = strings.TrimRight(m[3], ".,")
		return whyDataKind(m[2]), name[strings.LastIndex(name, "/")+1:], m[1], true
	}
	if m := whyMissingRe.FindStringSubmatch(msg); m != nil {
		return whyDataKind(m[1]), m[2], "", true
	}
	if m := whyKeyRefRe.FindStringSubmatch(msg); m != nil && p != nil {
		if v := whyVolumeRe.FindStringSubmatch(msg); v != nil {
			name = p.volumeData(v[1])
		}
		return whyDataKind(m[1]), name, m[2], name != ""
	}
	return "", "", "", false
}

// missingData: the kubelet says that a Secret, a ConfigMap or a key of one is not there, and the pod
// that needs it has not started since. A Secret that comes a moment after its pod is how every new
// cluster starts: must not fire once the pod has got further, or when the object is in the capture.
func (b *opsBuild) missingData() {
	c := b.c
	var l []opsMissed
	for _, p := range b.freePods() {
		if !opsLive(p) || p.ready() || p.spec.NodeName == "" {
			continue
		}
		o := b.obj(p)
		for _, x := range p.conts {
			if wt := x.State.Waiting; wt != nil {
				if kind, name, key, ok := opsMissedIn(wt.Message, p); ok {
					m := opsMissed{kind: kind, ns: p.ns, name: name, key: key, pod: p, podName: p.name, last: c.At.UnixMilli(),
						cite: c.Cite(o, opsContPath(x)+".state.waiting.message", "container "+x.Name+" cannot be started")}
					for _, e := range b.events(o) {
						if strings.Contains(e.Message, name) && e.Type == "Warning" && (m.first == 0 || opsMS(e.First) < m.first) {
							m.first = opsMS(e.First)
						}
					}
					l = append(l, m)
				}
			}
		}
		if e := b.newest(p, "FailedMount"); e != nil && opsMS(e.Last) >= b.started(p) {
			if kind, name, key, ok := opsMissedIn(e.Message, p); ok {
				l = append(l, opsMissed{kind, p.ns, name, key, p, p.name, c.CiteEvent(*e, "the kubelet could not mount it"), opsMS(e.First), nil, opsMS(e.Last)})
			}
		}
	}
	// A backup's pod is taken away with its Job; the event about it stays for an hour.
	for _, e := range c.Moment.Events {
		if e.Kind != "Pod" || e.Type != "Warning" || c.Obj("Pod", e.Namespace, e.Name) != nil {
			continue
		}
		job := b.ghostJob(e.Namespace, e.Name)
		if job == nil {
			continue
		}
		if done, _ := job.Num("status.succeeded"); done > 0 {
			continue
		}
		if kind, name, key, ok := opsMissedIn(e.Message, nil); ok {
			l = append(l, opsMissed{kind, e.Namespace, name, key, nil, e.Name, c.CiteEvent(e, "the kubelet could not start "+e.Name), opsMS(e.First), nil, opsMS(e.Last)})
		}
	}
	// A backup that the operator, or an instance, makes without a pod of its own.
	for _, x := range opsBackupsIn(c) {
		if kind, name, key, ok := opsMissedIn(x.b.Error, nil); ok && backupFailed(x.b.State) {
			l = append(l, opsMissed{kind, x.b.Namespace, name, key, nil, "", c.Cite(x.o, "status.error", "the reason backup "+x.b.Name+" gives"), opsMS(firstNonEmpty(x.b.Completed, x.b.Started)), x.o, opsMS(firstNonEmpty(x.b.Completed, x.b.Started))})
		}
	}
	l = slices.DeleteFunc(l, func(m opsMissed) bool {
		return m.key == "" && (c.Obj(m.kind, m.ns, m.name) != nil || b.inUse(m.kind, m.ns, m.name, m.last))
	})
	keys, by := opsGrouped(l, func(m opsMissed) string { return m.kind + "/" + m.ns + "/" + m.name + "/" + m.key })
	for _, k := range keys {
		b.missing(by[k])
	}
}

// inUse says that a container which needs this Secret or ConfigMap has started since: then it is there
// now, whatever an older event says. One that started before says nothing.
func (b *opsBuild) inUse(kind, ns, name string, after int64) bool {
	for _, o := range b.c.Kind("Pod") {
		if o.Metadata.Namespace != ns {
			continue
		}
		p, s := b.w.podOf(o.k3dRawItem), k8sPodSpecOf(o.k3dRawItem)
		ran := func(cont string) bool {
			return slices.ContainsFunc(p.conts, func(x whyContSt) bool {
				var at int64
				for _, t := range []string{opsStartOf(x.State), opsStartOf(x.LastState)} {
					at = max(at, opsMS(t))
				}
				return (cont == "" || x.Name == cont) && at > 0 && at >= after
			})
		}
		for _, v := range s.Volumes {
			must := func(opt *bool) bool { return opt == nil || !*opt }
			if (kind == "Secret" && v.Secret != nil && v.Secret.SecretName == name && must(v.Secret.Optional) || kind == "ConfigMap" && v.ConfigMap != nil && v.ConfigMap.Name == name && must(v.ConfigMap.Optional)) && ran("") {
				return true
			}
		}
		for _, x := range append(slices.Clone(s.InitContainers), s.Containers...) {
			for _, e := range x.Env {
				if e.ValueFrom == nil || !ran(x.Name) {
					continue
				}
				if r := e.ValueFrom.SecretKeyRef; kind == "Secret" && r != nil && r.Name == name && !opsOptionalEnv(o, x.Name, e.Name) {
					return true
				}
				if r := e.ValueFrom.ConfigMapKeyRef; kind == "ConfigMap" && r != nil && r.Name == name && !opsOptionalEnv(o, x.Name, e.Name) {
					return true
				}
			}
		}
	}
	return false
}

// opsOptionalEnv says that a variable may be missing: the container then starts without it.
func opsOptionalEnv(o *opsObj, cont, env string) bool {
	for _, k := range []string{"containers", "initContainers"} {
		at := "spec." + k + "[name=" + cont + "].env[name=" + env + "].valueFrom."
		if o.Str(at+"secretKeyRef.optional") == "true" || o.Str(at+"configMapKeyRef.optional") == "true" {
			return true
		}
	}
	return false
}

// ghostJob is the Job that made a pod which is no longer listed.
func (b *opsBuild) ghostJob(ns, pod string) *opsObj {
	i := strings.LastIndex(pod, "-")
	if i < 0 {
		return nil
	}
	return b.c.byRef[k8sRefKey("Job", ns, pod[:i])]
}

func (b *opsBuild) missing(l []opsMissed) {
	c, m := b.c, l[0]
	what := m.kind + " " + m.name
	rule, title := strings.ToLower(m.kind)+"-absent", what+" does not exist"
	if m.key != "" {
		rule, title = strings.ToLower(m.kind)+"-key", what+" has no key "+m.key
	}
	var pods []*whyPod
	var cites []opsCite
	var crs, jobs, baks []*opsObj
	first := int64(0)
	for _, x := range l {
		if x.pod != nil && !slices.Contains(pods, x.pod) {
			pods = append(pods, x.pod)
		}
		cites = append(cites, x.cite)
		if x.first > 0 && (first == 0 || x.first < first) {
			first = x.first
		}
		var job *opsObj
		if x.bak != nil {
			baks = append(baks, x.bak)
		} else if x.pod == nil {
			job = b.ghostJob(x.ns, x.podName)
		} else if me := b.workOf(x.pod); me != nil && me.Kind == "Job" {
			job = me
		}
		if job != nil && !slices.Contains(jobs, job) {
			jobs = append(jobs, job)
		}
	}
	for _, o := range c.Objs {
		if o.Metadata.Namespace == m.ns && k8sIsDatabaseKind(o.Kind) && len(opsFindValue(o, m.name)) > 0 {
			crs = append(crs, o)
		}
	}
	d := b.draft(rule, "critical", nil, "")
	d.Obj = &opsRef{Kind: m.kind, NS: m.ns, Name: m.name}
	d.Objs = append(d.Objs, *d.Obj)
	d.Title = title
	d.words = append(d.words, `"`+m.name+`" not found`, `"`+m.name+`\" not found`)
	d.since(first, map[bool]string{true: "the first backup that failed for it", false: "the first event that says so; Kubernetes keeps events for about an hour"}[len(baks) == len(l)])
	storage := ""
	var cr *opsObj
	field := ""
	if len(crs) > 0 {
		cr = crs[len(crs)-1]
		for _, x := range crs {
			if b.top(x) == nil {
				cr = x
			}
		}
		field = opsFindValue(cr, m.name)[0]
		cites = append(cites, c.Cite(cr, field, cr.Kind+" "+cr.Metadata.Name+" names it"))
		d.Cluster = c.ClusterOf(cr.Ref())
		storage = opsStorageField(cr, field)
	}
	if x := append(slices.Clone(jobs), baks...); d.Cluster == "" && len(x) > 0 {
		d.Cluster = c.ClusterOf(x[0].Ref())
	}
	detail := "Namespace " + m.ns + " has none of that name."
	if m.key != "" {
		detail = "The pod asks for the key by name, and capitals count."
	}
	d.cause(d.Title, detail, nil, cites...).Obj = d.Obj
	d.role = "app"
	d.keysOf("log", map[bool]string{true: "pxcop-backup-unfinished", false: ""}[len(jobs) > 0])
	if len(jobs) > 0 {
		d.backupWaits(jobs, storage, cr)
	}
	for _, x := range baks {
		at, word := opsStatePath(x)
		d.then("Backup "+x.Metadata.Name+" "+word, "", x, c.Cite(x, at, "its state is "+word))
		for _, f := range b.finds {
			if f.Group == "backup" && f.Obj != nil && f.Obj.Kind == x.Kind && f.Obj.Name == x.Metadata.Name {
				d.keys[f.ID] = true
			}
		}
	}
	run := slices.DeleteFunc(slices.Clone(pods), b.ofBackup)
	if len(run) > 0 {
		var ev []opsCite
		for _, p := range run[:min(3, len(run))] {
			ev = append(ev, opsWaitCite(c, b.obj(p), p))
		}
		d.then(opsNames(run)+" cannot start", "", b.obj(run[0]), ev...)
		d.role = ""
		d.upAll(run)
	}
	d.pods = append(d.pods, pods...)
	if storage != "" || len(jobs) > 0 || len(baks) > 0 {
		d.role = "backup"
		if len(run) == 0 {
			d.Stake, d.Severity, d.Rank = opsStakeData, "critical", "no backup can be made"+map[bool]string{true: " to storage " + storage, false: ""}[storage != ""]+" until it exists"
		}
	}
	d.Clause = what + " does not exist"
	if m.key != "" {
		d.Clause = what + " has no key " + m.key
	}
	switch {
	case d.role == "backup":
		d.Clause += ", so no backup can be made" + map[bool]string{true: " to storage " + storage, false: ""}[storage != ""]
	case len(run) > 0:
		d.Clause += ", so " + opsNames(run) + " cannot start"
	}
	if near := b.nearly(m.kind, m.ns, m.name); near != "" {
		d.alt("The name is a slip of the pen", "Something with almost that name is used here: "+near+".", opsKubectl(m.ns)+"get "+strings.ToLower(m.kind)+"s")
	}
	d.alt("It exists in another namespace", "A pod can only use what is in its own namespace, "+m.ns+".", "kubectl get "+strings.ToLower(m.kind)+"s -A --field-selector metadata.name="+m.name)
	if m.key != "" {
		d.alt("The key has another name", "The list of its keys shows it; values are not printed.", opsKubectl(m.ns)+"get "+strings.ToLower(m.kind)+" "+m.name+" -o jsonpath='{.data}' | jq keys")
	}
	switch {
	case m.key != "":
		d.next("Add the key "+m.key+" to "+what, "The kubelet tries again by itself within about two minutes.", opsKubectl(m.ns)+"edit "+strings.ToLower(m.kind)+" "+m.name)
	case strings.Contains(field, "s3.credentialsSecret"):
		d.Next = append(d.Next, opsNext{Title: "Make the Secret", Text: "The operator reads these two keys for an S3 storage. Put your own values in.",
			Cmd: opsKubectl(m.ns) + "create secret generic " + m.name + " --from-literal=AWS_ACCESS_KEY_ID=… --from-literal=AWS_SECRET_ACCESS_KEY=…", Doc: opsOpDoc(cr, "")})
	case strings.Contains(field, "azure.credentialsSecret"):
		d.Next = append(d.Next, opsNext{Title: "Make the Secret", Text: "The operator reads these two keys for an Azure storage. Put your own values in.",
			Cmd: opsKubectl(m.ns) + "create secret generic " + m.name + " --from-literal=AZURE_STORAGE_ACCOUNT_NAME=… --from-literal=AZURE_STORAGE_ACCOUNT_KEY=…", Doc: opsOpDoc(cr, "")})
	case len(opsKeysOf(cr, m.name)) > 0:
		lit := ""
		for _, k := range opsKeysOf(cr, m.name) {
			lit += " --from-literal=" + k + "=…"
		}
		d.Next = append(d.Next, opsNext{Title: "Make the Secret", Text: "The custom resource asks for these keys in it. Put your own values in.", Cmd: opsKubectl(m.ns) + "create secret generic " + m.name + lit, Doc: opsOpDoc(cr, "")})
	default:
		d.next("Make "+what+" in namespace "+m.ns, "With the keys that the pod asks for. If it was there before, put back the same values: new passwords do not fit the data that is already on the volumes.", opsDescribeAny(m))
	}
	if all := opsFindValue(cr, m.name); len(all) > 1 && m.key == "" {
		d.Next = append(d.Next, opsNext{Title: "Or name one that exists", Text: fmt.Sprintf("The custom resource names it %s, first at %s.", opsTimesWord(len(all)), field), Cmd: opsKubectl(cr.Metadata.Namespace) + "edit " + opsResource(cr) + " " + cr.Metadata.Name, Doc: opsOpDoc(cr, "")})
	} else if cr != nil && m.key == "" {
		d.Next = append(d.Next, opsNext{Title: "Or name one that exists", Text: "The custom resource names it at " + field + ".", Cmd: opsPatch(cr, field, "NAME-OF-A-SECRET-THAT-EXISTS"), Doc: opsOpDoc(cr, "")})
	}
	d.Test = &opsTest{Kind: "object-exists", Args: map[string]string{"kind": m.kind, "ns": m.ns, "name": m.name, "want": "present"}}
	if m.kind == "Secret" {
		d.Test = &opsTest{Kind: "secret-exists", Args: map[string]string{"ns": m.ns, "name": m.name}}
		if m.key != "" {
			d.Test.Args["key"] = m.key
		}
	}
	d.MakeIt = "secret-absent"
	d.done()
}

// opsKeysOf are the keys a custom resource asks for in a Secret it names: {name: cnpg-s3, key: id}.
func opsKeysOf(cr *opsObj, name string) (out []string) {
	for _, p := range opsFindValue(cr, name) {
		if at, ok := strings.CutSuffix(p, ".name"); ok {
			if k := cr.Str(at + ".key"); k != "" && !slices.Contains(out, k) {
				out = append(out, k)
			}
		}
	}
	return out
}

func opsDescribeAny(m opsMissed) string {
	if m.pod != nil {
		return opsDescribe(m.pod)
	}
	if m.bak != nil {
		return opsKubectl(m.ns) + "describe " + opsResource(m.bak) + " " + m.bak.Metadata.Name
	}
	return opsKubectl(m.ns) + "get events --field-selector involvedObject.name=" + m.podName
}

// opsWaitCite cites what a pod's container waits for, or the pod itself.
func opsWaitCite(c *opsCase, o *opsObj, p *whyPod) opsCite {
	for _, x := range p.conts {
		if x.State.Waiting != nil && x.State.Waiting.Reason != "" && x.State.Waiting.Reason != "PodInitializing" {
			return c.Cite(o, opsContPath(x)+".state.waiting.reason", "pod "+p.name+": container "+x.Name+" waits: "+x.State.Waiting.Reason)
		}
	}
	return c.Cite(o, "status.phase", "pod "+p.name+" is "+p.st.Phase)
}

// opsStorageField is the backup storage a field of the custom resource belongs to.
func opsStorageField(cr *opsObj, field string) string {
	for _, pre := range []string{"spec.backup.storages.", "spec.backup.storages["} {
		if rest, ok := strings.CutPrefix(field, pre); ok {
			name, _, _ := strings.Cut(rest, ".")
			return strings.Trim(name, "[]")
		}
	}
	return ""
}

// backupWaits adds the backups whose Jobs cannot start, and the schedules that go the same way.
func (d *opsDraft) backupWaits(jobs []*opsObj, storage string, cr *opsObj) {
	b, c := d.b, d.b.c
	for _, j := range jobs {
		d.then("Job "+j.Metadata.Name+" has made no copy", "", j, c.Cite(j, "metadata.name", "the Job that needs it"))
		o := b.backupOf(j)
		if o == nil {
			continue
		}
		at, word := opsStatePath(o)
		st := d.then("Backup "+o.Metadata.Name+" is "+orDefault(word, "without a state"), "", o, c.Cite(o, orDefault(at, "metadata.name"), "its state is "+orDefault(word, "not written")))
		if strings.EqualFold(word, "Suspended") {
			st.Detail = "The operator holds a backup's Job back while the cluster is not ready. When it lets it go, the Job meets the same missing Secret."
		}
		for _, f := range b.finds {
			if f.Group == "backup" && f.Obj != nil && f.Obj.Name == o.Metadata.Name && f.Obj.Kind == o.Kind {
				d.keys[f.ID] = true
			}
		}
	}
	if storage == "" || cr == nil {
		return
	}
	for i, s := range opsList(cr.Get("spec.backup.schedule")) {
		if opsText1(s["storageName"]) == storage {
			d.follows("storage-schedule", "Schedule "+opsText1(s["name"])+" ("+opsText1(s["schedule"])+") writes to the same storage", "Each of its runs fails for the same reason.", cr,
				c.Cite(cr, fmt.Sprintf("spec.backup.schedule[%d].storageName", i), "the schedule's storage"))
		}
	}
}

// nearly is a name that the pods and resources of a namespace use and that differs by a letter or two.
func (b *opsBuild) nearly(kind, ns, name string) string {
	seen := map[string]bool{}
	for _, o := range b.c.Kind(kind) {
		if o.Metadata.Namespace == ns {
			seen[o.Metadata.Name] = true
		}
	}
	for _, s := range b.c.Security().Secrets {
		if kind == "Secret" && s.NS == ns && s.State == "present" {
			seen[s.Name] = true
		}
	}
	for f := range b.c.Files { // certificates are written under their Secret's name
		if d, n, ok := strings.Cut(f, "/"); ok && kind == "Secret" && d == ns && !strings.ContainsAny(n, "/.") {
			seen[n] = true
		}
	}
	for _, n := range whySortedKeys(seen) {
		if n != name && opsDistance(n, name) <= 2 {
			return n
		}
	}
	return ""
}

// opsDistance is how many letters lie between two names.
func opsDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		last := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			last, row[j] = row[j], min(row[j]+1, row[j-1]+1, last+cost)
		}
	}
	return row[len(b)]
}

// ---------------------------------------------------------------- images

// images: a container waits because its image cannot be pulled. All pods with the same image are one
// problem. Must not fire while a pull is still running.
func (b *opsBuild) images() {
	type wants struct {
		p *whyPod
		c whyContSt
	}
	var l []wants
	for _, p := range b.freePods() {
		if !opsLive(p) || p.spec.NodeName == "" {
			continue
		}
		for _, x := range p.conts {
			if x.State.Waiting != nil && b.w.contRank(p, x) == rankImage {
				l = append(l, wants{p, x})
				break
			}
		}
	}
	keys, by := opsGrouped(l, func(x wants) string { return x.p.ns + " " + orDefault(x.c.spec.Image, x.c.Image) })
	for _, k := range keys {
		g := by[k]
		p, x := g[0].p, g[0].c
		o := b.obj(p)
		image := orDefault(x.spec.Image, x.Image)
		var pods []*whyPod
		var cites []opsCite
		y := b.w.why(p.uid)
		d := b.draft("image-pull", "critical", o, "")
		for _, q := range g {
			pods = append(pods, q.p)
			qo := b.obj(q.p)
			cites = append(cites, b.c.Cite(qo, opsContPath(q.c)+".state.waiting.message", "container "+q.c.Name+" of "+q.p.name+" waits for its image"))
			for _, e := range b.events(qo) {
				if e.Type == "Warning" && strings.Contains(e.Message, image) && whyHas(e.Message, "pull image", "parse image", "pull policy") {
					cites = append(cites, b.c.CiteEvent(e, "the node's last try"))
					d.since(opsMS(e.First), "the first pull that failed, by its event")
					break
				}
			}
			d.since(opsMS(b.w.podScheduledAt(q.p)), "when the pod came to its node")
		}
		set := b.setOf(p)
		cr := set.cr
		field := ""
		if at := opsFindValue(cr, image); len(at) > 0 {
			field = at[0]
			cites = append(cites, b.c.Cite(cr, field, "the custom resource asks for this image"))
		}
		d.Title = opsNames(pods) + " cannot start: image " + image + " cannot be pulled"
		d.Detail = y.Lead
		d.cause(strings.TrimSuffix(y.Lead, "."), y.Body, o, cites...)
		d.then("Container "+x.Name+" of "+opsNames(pods)+" does not start", "", o, opsWaitCite(b.c, o, p))
		// What the others run: the image that is known to work here.
		old := ""
		for _, q := range set.pods {
			for _, z := range q.conts {
				if z.Name == x.Name && z.spec.Image != image && z.State.Running != nil {
					old = z.spec.Image
				}
			}
		}
		d.upAll(pods)
		d.Clause = opsNames(pods) + " cannot start, because " + whyTail(strings.TrimSuffix(y.Lead, "."))
		reg := whyRegistry(image)
		switch ans := k8sPullAnswer(x.State.Waiting.Reason + " " + strings.Join(y.Raw, " ")); ans {
		case "tag", "name":
			d.alt("The image exists, but not on "+reg, "A mirror or a private registry has it, and the name leaves the registry out.", "docker manifest inspect "+image)
		case "denied", "login":
			d.alt("The image does not exist at all", "A registry gives one answer for a private image and for none: a pull with a login tells them apart.", "docker login "+reg+" && docker manifest inspect "+image)
		case "limit", "network", "dns", "tls":
			d.alt("The registry was out of reach only for a while", "The kubelet tries again every five minutes at most: a later event says \"Successfully pulled\".", opsKubectl(p.ns)+"get events --field-selector involvedObject.name="+p.name)
		default:
			d.alt("The image is not made for this node's processor", "The manifest lists the platforms it has.", "docker manifest inspect "+image+" | grep architecture")
		}
		d.alt("The node cannot reach the registry", "Another image of the same registry cannot be pulled there either.", "crictl pull "+image+"   # on "+p.spec.NodeName)
		plain := opsKubectl(p.ns) + "set image " + b.workRef(p) + " " + x.Name + "=IMAGE:TAG"
		if old != "" {
			d.setNext("Go back to the image the others run", old+" is what the pods that work have.", cr, p, field, old, strings.Replace(plain, "IMAGE:TAG", old, 1))
		} else {
			d.setNext("Name an image that exists", "Put a tag in that the registry has.", cr, p, field, "IMAGE:TAG", plain)
		}
		d.tryAgain(p, "A pod that hangs in a rolling update is not always replaced by itself. Its data stays on its volume.")
		d.Test = &opsTest{Kind: "image-pullable", Args: map[string]string{"ns": p.ns, "image": image, "kind": "Pod", "name": p.name}}
		d.MakeIt = "image-pull"
		d.done()
	}
}

func (b *opsBuild) workRef(p *whyPod) string {
	if me := b.workOf(p); me != nil {
		return strings.ToLower(me.Kind) + "/" + me.Metadata.Name
	}
	return "pod/" + p.name
}

func (w *k8sWhyer) podScheduledAt(p *whyPod) string {
	cd, _ := whyCondition(p.conds, "PodScheduled")
	return orDefault(cd.At, p.it.Metadata.CreationTimestamp)
}

// ---------------------------------------------------------------- claims

// pendingClaims: a claim that has no volume, the pods that mount it, and so on upwards. A claim of a
// class that waits for its pod has the pod's reason, not one of its own: must not fire for that, nor
// while a volume is being made.
func (b *opsBuild) pendingClaims() {
	c := b.c
	var l []*opsObj
	for _, o := range c.Kind("PersistentVolumeClaim") {
		if ph := o.Str("status.phase"); ph == "" || ph == "Bound" {
			continue
		}
		why, age := "", time.Duration(0)
		for _, e := range c.Events(o) { // newest first
			if why == "" {
				why = e.Reason
			}
			age = max(age, c.At.Sub(whyTime(e.First)))
		}
		_, known := b.class(o)
		switch {
		case why == "WaitForFirstConsumer" || why == "WaitForPodScheduled":
			continue
		case (why == "ExternalProvisioning" || why == "Provisioning") && age < 5*time.Minute:
			continue
		case why == "" && known && o.Str("status.phase") == "Pending":
			continue
		}
		l = append(l, o)
	}
	keys, by := opsGrouped(l, func(o *opsObj) string {
		return c.ClusterOf(o.Ref()) + "|" + o.Metadata.Namespace + "|" + o.Str("status.phase") + "|" + o.Str("spec.storageClassName")
	})
	for _, k := range keys {
		b.claimPending(by[k])
	}
}

// class is a claim's storage class, and whether the capture has it.
func (b *opsBuild) class(o *opsObj) (name string, known bool) {
	name = o.Str("spec.storageClassName")
	all := b.c.Kind("StorageClass")
	if name == "" {
		return "", len(all) > 0
	}
	return name, len(all) == 0 || b.c.Obj("StorageClass", "", name) != nil
}

func (b *opsBuild) claimPending(l []*opsObj) {
	c, o := b.c, l[0]
	y := b.w.why(k8sUID(o.k3dRawItem))
	class, known := b.class(o)
	rule := "claim-pending"
	switch {
	case o.Str("status.phase") == "Lost":
		rule = "claim-lost"
	case !known:
		rule = "storage-class-absent"
	}
	var pods []*whyPod
	var names []string
	var claimCites, cites []opsCite
	d := b.draft(rule, "critical", o, "")
	for _, x := range l {
		names = append(names, x.Metadata.Name)
		claimCites = append(claimCites, c.Cite(x, "status.phase", "claim "+x.Metadata.Name+" is "+x.Str("status.phase")))
		d.touch(x)
		for _, e := range c.Events(x) {
			if e.Type == "Warning" {
				cites = append(cites, c.CiteEvent(e, "what the storage said: "+whyCut(e.Message, 120)))
				d.since(opsMS(e.First), "the first event about the claim")
				break
			}
		}
		for _, p := range c.From(x, edgeMounts) {
			if q := b.w.podOf(p.k3dRawItem); p.Kind == "Pod" && b.took[q.uid] == nil && !slices.Contains(pods, q) {
				pods = append(pods, q)
			}
		}
	}
	cr := b.top(o)
	if cr == nil && len(pods) > 0 {
		cr = b.top(b.obj(pods[0]))
	}
	field := ""
	if class != "" {
		cites = append(cites, c.Cite(o, "spec.storageClassName", "the claim asks for class "+class))
		if at := opsFindValue(cr, class); len(at) > 0 {
			field = at[0]
			cites = append(cites, c.Cite(cr, field, "the custom resource asks for it"))
		}
	}
	var have []string
	def := ""
	for _, s := range c.Kind("StorageClass") {
		have = append(have, s.Metadata.Name)
		if s.Metadata.Annotations["storageclass.kubernetes.io/is-default-class"] == "true" {
			def = s.Metadata.Name
		}
		if rule == "storage-class-absent" {
			cites = append(cites, c.Cite(s, "metadata.name", "a class the cluster has"))
		}
	}
	d.Title = plural(len(names), "Claim ", "Claims ") + whyList(names, 3) + plural(len(names), " has", " have") + " no volume"
	noClass := "storage class " + class + " does not exist"
	if class == "" {
		noClass = "no storage class is named and the cluster has no default"
	}
	if rule == "storage-class-absent" {
		d.Title += ": " + noClass
		detail := ""
		if len(have) > 0 {
			detail = "The cluster has " + whyList(have, 5) + map[bool]string{true: "; " + def + " is the default", false: ""}[def != ""] + "."
		}
		d.cause(k8sUpper(noClass), detail, o, cites...)
		d.then(plural(len(names), "Claim ", "Claims ")+whyList(names, 3)+plural(len(names), " stays", " stay")+" Pending", "", o, claimCites...)
	} else {
		d.cause(strings.TrimSuffix(strings.Replace(y.Lead, "It ", "Claim "+o.Metadata.Name+" ", 1), "."), "", o, append(cites, claimCites...)...)
	}
	d.Detail = y.Lead
	if len(pods) > 0 {
		var ev []opsCite
		for _, p := range pods[:min(3, len(pods))] {
			for i, v := range k8sPodSpecOf(p.it).Volumes {
				if v.PersistentVolumeClaim != nil && slices.Contains(names, v.PersistentVolumeClaim.ClaimName) {
					ev = append(ev, c.Cite(b.obj(p), fmt.Sprintf("spec.volumes[%d].persistentVolumeClaim.claimName", i), "pod "+p.name+" mounts it"))
				}
			}
			cd, _ := whyCondition(p.conds, "PodScheduled")
			if cd.Status != "True" {
				ev = append(ev, opsAtTime(c.Cite(b.obj(p), "status.conditions[type=PodScheduled].message", "what the scheduler says"), cd.At))
			}
		}
		d.then(opsNames(pods)+plural(len(pods), " waits", " wait")+" for it", "", b.obj(pods[0]), ev...)
		d.upAll(pods)
	} else {
		d.Stake, d.Severity, d.Rank = opsStakeHygiene, "warning", "no pod uses the claim"
	}
	d.Clause = whyList(names, 3) + plural(len(names), " has", " have") + " no volume" + map[bool]string{true: ", because " + noClass, false: ""}[rule == "storage-class-absent"]
	if len(pods) > 0 {
		d.Clause += ", so " + opsNames(pods) + " cannot start"
	}
	switch rule {
	case "storage-class-absent":
		want := orDefault(def, "NAME-OF-A-CLASS")
		if def == "" && len(have) > 0 {
			want = have[0]
		}
		if class == "" {
			d.alt("The cluster had a default class and has none now", "Older claims without a class of their own are bound.", "kubectl get storageclass")
		} else {
			d.alt("The class was there and has been taken away", "Older claims of the same class are bound.", "kubectl get pvc -A | grep "+class)
			d.alt("The name is a slip of the pen", "The classes that exist are "+orDefault(whyList(have, 5), "not in the capture")+".", "kubectl get storageclass")
		}
		if cr != nil && field != "" {
			d.setNext("Ask for a class that exists", "", cr, b.anyPod(pods, o), field, want, "")
			d.next("Then take the claim that hangs away", "A claim cannot change its class. This one never had a volume, so no data is on it; the operator makes a new one.",
				opsKubectl(o.Metadata.Namespace)+"delete pvc "+strings.Join(names, " "))
		} else {
			d.next("Make the claim again with a class that exists", "A claim cannot change its class. This one never had a volume, so no data is on it.", opsKubectl(o.Metadata.Namespace)+"delete pvc "+strings.Join(names, " "))
		}
		if class == "" {
			d.next("Or make one of the classes the default", "A claim that names none takes the default, also one that waits already.", "kubectl annotate storageclass "+want+" storageclass.kubernetes.io/is-default-class=true")
		} else {
			d.next("Or make the class "+class, "Its name is what the claim looks for; what is behind it is yours to choose.", "kubectl get storageclass "+want+" -o yaml   # a class to start from")
		}
	case "claim-lost":
		d.alt("The volume is still there under another name", "A volume that was released keeps its data until it is deleted.", "kubectl get pv | grep -i released")
		d.next("Find the volume before anything else", "Deleting the claim gives an empty volume. If another member has the data, that is how the member is filled again; if this was the last one, restore a backup.", "kubectl get pv")
	default:
		d.alt("The storage is only slow", "The claim's newest event says that it is being made, and changes with time.", opsKubectl(o.Metadata.Namespace)+"describe pvc "+o.Metadata.Name)
		d.next("Read what the storage answers", strings.Join(y.Raw[:min(1, len(y.Raw))], ""), opsKubectl(o.Metadata.Namespace)+"describe pvc "+o.Metadata.Name)
		d.next("Look at the storage's own pods", "Whatever makes volumes for class "+orDefault(class, "the default one")+" writes the reason into its log.", "kubectl get pods -A | grep -Ei 'csi|provisioner'")
	}
	d.Test = &opsTest{Kind: "claim-phase", Args: map[string]string{"ns": o.Metadata.Namespace, "claim": o.Metadata.Name}}
	d.MakeIt = "claim-pending"
	d.done()
}

func opsStartOf(s whyContState) string {
	if s.Running != nil {
		return s.Running.StartedAt
	}
	if s.Terminated != nil {
		return s.Terminated.StartedAt
	}
	return ""
}

// anyPod is a pod to speak about; a claim without one still has an owner to name.
func (b *opsBuild) anyPod(pods []*whyPod, o *opsObj) *whyPod {
	if len(pods) > 0 {
		return pods[0]
	}
	return b.w.podOf(o.k3dRawItem)
}

// ---------------------------------------------------------------- no node takes the pod

// sched is what the scheduler said about a pod that has no node.
func (b *opsBuild) sched(p *whyPod) (k8sSchedMsg, bool) {
	cd, _ := whyCondition(p.conds, "PodScheduled")
	if p.spec.NodeName != "" || !opsLive(p) || cd.Status != "False" || cd.Message == "" {
		return k8sSchedMsg{}, false
	}
	return k8sParseSched(cd.Message), true
}

// unplaced: the scheduler says that no node can take a pod. The fit test says for each node why. Must
// not fire for a pod whose claim is the reason, or that was just made.
func (b *opsBuild) unplaced() {
	type item struct {
		p   *whyPod
		s   k8sSchedMsg
		set *opsPodSet
	}
	var l []item
	for _, p := range b.freePods() {
		if s, ok := b.sched(p); ok {
			l = append(l, item{p, s, b.setOf(p)})
		}
	}
	keys, by := opsGrouped(l, func(x item) string {
		k, apart, shut := "", len(x.s.Reasons) > 0, len(x.s.Reasons) > 0
		for _, r := range x.s.Reasons {
			k += "|" + r.Kind + r.Arg
			apart, shut = apart && r.Kind == schedAnti, shut && r.Kind == schedCordoned
		}
		if id := b.c.ClusterOf(b.obj(x.p).Ref()); (apart || shut) && id != "" { // members and proxies alike: there are too few nodes, or they are cordoned
			return x.p.ns + "|" + id + k
		}
		return x.p.ns + "|" + x.set.label + k
	})
	c := b.c
	for _, k := range keys {
		g := by[k]
		slices.SortStableFunc(g, func(a, z item) int { // the database before its proxies
			switch am, zm := a.set.members(), z.set.members(); {
			case am && !zm:
				return -1
			case zm && !am:
				return 1
			}
			return 0
		})
		p, s, set := g[0].p, g[0].s, g[0].set
		o, cr := b.obj(p), set.cr
		part := b.partOf(cr, p)
		var pods []*whyPod
		for _, x := range g {
			pods = append(pods, x.p)
		}
		y := b.w.why(p.uid)
		d := b.draft("unschedulable", "critical", o, "")
		cd, _ := whyCondition(p.conds, "PodScheduled")
		cites := []opsCite{opsAtTime(c.Cite(o, "status.conditions[type=PodScheduled].message", "what the scheduler says"), cd.At)}
		d.since(opsMS(cd.At), "when the scheduler first found no node")
		kinds := map[string]string{}
		for _, r := range s.Reasons {
			kinds[r.Kind] = r.Arg
		}
		cont := ""
		for _, r := range s.Reasons {
			if r.Kind != schedResource {
				continue
			}
			for _, x := range p.spec.Containers { // the container that asks for most of it
				if cont == "" || whyQty(r.Arg, x.Resources.Requests[r.Arg]) > whyQty(r.Arg, opsContReq(p, cont, r.Arg)) {
					cont = x.Name
				}
			}
			cites = append(cites, c.Cite(o, "spec.containers[name="+cont+"].resources.requests."+r.Arg, "container "+cont+" asks for "+whyAmount(r.Arg, whyQty(r.Arg, opsContReq(p, cont, r.Arg)))))
			if part != "" {
				if at := opsRequestPath(cr, part, r.Arg); cr.Get(at) != nil {
					cites = append(cites, c.Cite(cr, at, "the custom resource asks for it"))
				}
			}
			for _, n := range b.w.allNodes()[:min(3, len(b.w.allNodes()))] {
				cites = append(cites, c.Cite(c.Obj("Node", "", n.name), "status.allocatable."+r.Arg, fmt.Sprintf("node %s has %s in all, %s of it not asked for", n.name, whyAmount(r.Arg, n.alloc[r.Arg]), whyAmount(r.Arg, n.free(r.Arg)))))
			}
		}
		if _, ok := kinds[schedCordoned]; ok {
			for _, n := range b.w.allNodes() {
				if n.cordon {
					no := c.Obj("Node", "", n.name)
					cites = append(cites, c.Cite(no, "spec.unschedulable", "node "+n.name+" is cordoned"))
					d.touch(no)
				}
			}
			d.alt("The node is being emptied for maintenance, and the pod is meant to wait", "Whoever cordoned it knows; the pod starts by itself when the node takes pods again.", "kubectl get nodes")
		}
		if _, ok := kinds[schedAnti]; ok {
			cites = append(cites, c.Cite(o, "spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution", "it must not share a node with its like"))
			if at := part + ".affinity.antiAffinityTopologyKey"; part != "" && cr.Get(at) != nil {
				cites = append(cites, c.Cite(cr, at, "the custom resource asks for that"))
			}
		}
		lead := strings.TrimSuffix(b.noRoom(p, s, y.Lead), ".")
		d.Title = opsNames(pods) + plural(len(pods), " has", " have") + " no node: " + strings.TrimPrefix(whyTail(lead), "no node can take it: ")
		if len(pods) > 1 {
			d.Title = strings.Replace(d.Title, "no node: it must not share a node", "no node: they must not share a node", 1)
		}
		d.Detail = lead + "."
		d.cause(lead, "", o, cites...)
		// The fit test: every node, and what keeps the pod off it.
		fit := k8sFitOf(c.Moment, p.uid)
		if fit != nil && len(fit.Nodes) > 0 {
			var say []string
			for _, n := range fit.Nodes {
				var bad []string
				for _, t := range n.Tests {
					if !t.OK && !t.Unknown {
						bad = append(bad, strings.ToLower(t.Label)+": "+t.Text)
					}
				}
				if len(bad) > 0 {
					say = append(say, n.Node+" ("+strings.Join(bad, "; ")+")")
				} else {
					say = append(say, n.Node+" (by the figures of the capture it would fit)")
				}
			}
			d.follows("fit-test", fmt.Sprintf("%d of %d %s can take it", len(slices.DeleteFunc(slices.Clone(fit.Nodes), func(n k8sFitNode) bool { return !n.Fits })), len(fit.Nodes), plural(len(fit.Nodes), "node", "nodes")), whyList(say, 6)+".", nil)
			if fit.Scheduler != nil && !fit.Scheduler.Agrees {
				d.alt("It is over: there is room now", fit.Scheduler.Text, opsKubectl(p.ns)+"get pod "+p.name+" -o wide")
			}
		}
		for _, x := range c.To(o, edgeMounts) { // its claims wait for it, not the other way round
			d.touch(x)
		}
		d.upAll(pods)
		d.Clause = opsNames(pods) + plural(len(pods), " has", " have") + " no node, because " + strings.TrimPrefix(whyTail(lead), "no node can take it: ")
		if len(pods) > 1 {
			d.Clause = strings.Replace(d.Clause, "because it must not share a node", "because they must not share a node", 1)
		}
		if arg, ok := kinds[schedResource]; ok {
			var most int64
			for _, n := range b.w.allNodes() {
				most = max(most, n.free(arg))
			}
			// What the members that run ask for is known to fit; without one, three quarters of what is free.
			val, text := opsLess(arg, most), "At most "+whyAmount(arg, most)+" is free on one node, and other pods need some of it too."
			for _, q := range set.pods {
				if was := opsContReq(q, cont, arg); q.spec.NodeName != "" && was != "" && was != opsContReq(p, cont, arg) {
					val, text = was, was+" is what "+q.name+" asks for, which runs."
				}
			}
			field := ""
			if part != "" {
				field = opsRequestPath(cr, part, arg)
			}
			d.setNext("Ask for less", text, cr, p, field, val,
				opsKubectl(p.ns)+"set resources "+b.workRef(p)+" -c "+cont+" --requests="+arg+"="+val)
			d.next("Or add a node, or make room on one", "A pod is placed by what is asked for, not by what is used.", "kubectl describe nodes | grep -A8 'Allocated resources'")
			d.alt("The request is meant, and the cluster is too small for it", "The other members, once restarted, will ask for the same.", "kubectl describe nodes | grep -A8 'Allocated resources'")
		}
		if _, ok := kinds[schedAnti]; ok {
			d.next("Add a node", "Members are kept apart so that one lost node takes one member. This cluster has fewer nodes than members.", "kubectl get nodes")
			if part != "" && !strings.EqualFold(cr.Kind, "DatabaseCluster") && cr.Get(part+".affinity.antiAffinityTopologyKey") != nil {
				d.setNext("Or let members share a node", "Only for a test: one lost node then takes several members.", cr, p, part+".affinity.antiAffinityTopologyKey", "none", "")
			}
		}
		if _, ok := kinds[schedCordoned]; ok {
			for _, n := range b.w.allNodes() {
				if n.cordon {
					d.next("Let node "+n.name+" take pods again", "Somebody cordoned it, perhaps for maintenance: ask before.", "kubectl uncordon "+n.name)
				}
			}
		}
		if len(d.Next) == 0 {
			fixes := y.Fixes
			if fit != nil && len(fit.Fixes) > 0 {
				fixes = fit.Fixes
			}
			for _, x := range fixes[:min(3, len(fixes))] {
				d.next("It would start if "+x, "", "")
			}
			d.next("See what the scheduler says now", "", opsDescribe(p))
		}
		if len(d.Alts) == 0 {
			d.alt("The nodes have changed since", "The scheduler tries again whenever a node or a pod changes: a later event says that the pod was placed.", opsKubectl(p.ns)+"get pod "+p.name+" -o wide")
		}
		d.Test = &opsTest{Kind: "pod-reason", Args: map[string]string{"ns": p.ns, "pod": p.name, "reason": "Unschedulable"}}
		d.MakeIt = "unschedulable"
		d.done()
	}
}

// noRoom is the sentence for a pod that no node has room for. The States page names the node a volume
// ties it to first; here the amount is the cause, and the node its place.
func (b *opsBuild) noRoom(p *whyPod, s k8sSchedMsg, lead string) string {
	if rest, ok := strings.CutPrefix(lead, "It is Pending because "); ok {
		lead = k8sUpper(rest)
	}
	var asks, tops, frees []string
	large := false
	for _, r := range s.Reasons {
		if r.Kind != schedResource {
			return lead
		}
		ask, top, free := p.asks()[r.Arg], int64(0), int64(0)
		for _, n := range b.w.allNodes() {
			top, free = max(top, n.alloc[r.Arg]), max(free, n.free(r.Arg))
		}
		if ask == 0 || top == 0 {
			return lead
		}
		large = large || ask > top
		asks, tops, frees = append(asks, whyAmount(r.Arg, ask)), append(tops, whyAmount(r.Arg, top)), append(frees, whyAmount(r.Arg, free))
	}
	switch {
	case len(asks) == 0:
		return lead
	case large:
		return "It asks for " + whyList(asks, 3) + ", and no node is that large: the largest has " + whyList(tops, 3)
	}
	return "It asks for " + whyList(asks, 3) + ", and no node has that much free: at most " + whyList(frees, 3)
}

// opsLess is three quarters of what is free, as a quantity.
func opsLess(res string, free int64) string {
	free = free * 3 / 4
	switch {
	case res == "cpu":
		return fmt.Sprintf("%dm", max(free/100*100, 100))
	case free >= 4<<30:
		return fmt.Sprintf("%dGi", free>>30)
	}
	return fmt.Sprintf("%dMi", max(free>>20, 64))
}

func opsContReq(p *whyPod, cont, res string) string {
	for _, x := range p.spec.Containers {
		if x.Name == cont {
			return orDefault(x.Resources.Requests[res], x.Resources.Limits[res])
		}
	}
	return ""
}

// ---------------------------------------------------------------- a volume or a network the node cannot give

// mounts: the kubelet could not mount or attach a volume, or give the pod a network, and the pod has
// not got further since. Every new cluster has a few of these in its first minute: must not fire then.
func (b *opsBuild) mounts() {
	for _, p := range b.freePods() {
		if !opsLive(p) || p.ready() || p.spec.NodeName == "" {
			continue
		}
		e := b.newest(p, "FailedMount", "FailedAttachVolume", "FailedMapVolume", "FailedCreatePodSandBox")
		if e == nil || opsMS(e.Last) < b.started(p) || whyTime(e.Last).Sub(whyTime(e.First)) < time.Minute && b.c.At.Sub(whyTime(e.Last)) < 2*time.Minute {
			continue
		}
		if slices.ContainsFunc(p.conts, func(x whyContSt) bool { return x.State.Running != nil || x.RestartCount > 0 }) {
			continue
		}
		o := b.obj(p)
		y := b.w.why(p.uid)
		rule := "volume-mount"
		if e.Reason == "FailedCreatePodSandBox" {
			rule = "pod-network"
		}
		d := b.draft(rule, "critical", o, "")
		d.Title = p.name + " cannot start: " + strings.TrimSuffix(strings.TrimPrefix(whyTail(y.Lead), "it cannot start because "), ".")
		d.Detail = y.Lead
		d.cause(strings.TrimSuffix(y.Lead, "."), whyCut(e.Message, 300), o, b.c.CiteEvent(*e, "what the kubelet said"))
		d.since(opsMS(e.First), "the first event that says so")
		for _, x := range y.Facts {
			if q := b.c.byUID[x.To]; q != nil && q != o && x.Tone == toneWarn {
				d.then(x.Text, x.Detail, q, b.c.Cite(q, "metadata.name", x.Text))
			}
		}
		d.upAll([]*whyPod{p})
		d.Clause = p.name + " cannot start, because " + strings.TrimSuffix(strings.TrimPrefix(whyTail(y.Lead), "it cannot start because "), ".")
		d.alt("It is over by now", "The kubelet tries again every two minutes at most; a pod that got its volume has a newer event.", opsDescribe(p))
		for _, x := range y.Fixes {
			d.next("It would start if "+x, "", "")
		}
		d.next("Read the events of the pod", "", opsDescribe(p))
		d.Test = &opsTest{Kind: "pod-ready", Args: map[string]string{"ns": p.ns, "pod": p.name}}
		d.done()
	}
}

// refused: a workload has fewer pods than it was asked for, because the API server will not make them:
// a quota, a security rule, a webhook, a service account.
func (b *opsBuild) refused() {
	for _, o := range b.c.Kind("StatefulSet", "Deployment", "Job") {
		r := whyReplicas(o.k3dRawItem)
		if o.Kind != "Job" && (r.ready >= r.want || r.made >= r.want) {
			continue
		}
		if o.Kind == "Job" {
			if n, _ := o.Num("status.active"); n > 0 || o.Get("status.succeeded") != nil {
				continue
			}
		}
		var last *k8sEvent
		at := o
		for _, x := range append([]*opsObj{o}, b.c.To(o, edgeOwns)...) {
			if x.Kind == "Pod" {
				continue
			}
			for _, e := range b.c.Events(x) {
				if e.Reason == "FailedCreate" && (last == nil || e.Last > last.Last) {
					last, at = &e, x
				}
			}
		}
		if last == nil || b.c.At.Sub(whyTime(last.Last)) > time.Hour {
			continue
		}
		why, fix := whyRefusal(last.Message)
		d := b.draft("pod-refused", "critical", o, "")
		d.touch(at)
		d.Title = o.Kind + " " + o.Metadata.Name + " cannot make its pods: " + why
		d.cause("The API server refuses the pod: "+why, whyCut(last.Message, 400), at, b.c.CiteEvent(*last, "what the API server answered"))
		d.since(opsMS(last.First), "the first event that says so")
		if o.Kind != "Job" {
			d.then(fmt.Sprintf("%s %s has %d of %d pods ready", o.Kind, o.Metadata.Name, r.ready, r.want), "", o, opsReadyCites(b.c, o, r)...)
		}
		set := &opsPodSet{role: opsStableName(o.Metadata.Name), label: o.Kind + " " + o.Metadata.Name, want: r.want, ready: r.ready, cr: b.top(o)}
		for _, p := range b.w.podsUnder(k8sUID(o.k3dRawItem)) {
			set = b.setOf(p)
			break
		}
		for _, x := range b.tops(o) {
			d.resource(x, set)
		}
		k := opsStakeOf(set)
		d.role, d.Stake, d.Severity, d.Rank = set.role, k.stake, k.sev, k.rank
		d.Clause = o.Metadata.Name + " cannot make its pods, because " + why
		d.alt("The rule was changed after the pods that run were made", "Pods that exist are not checked again; the same pod made now is refused.", opsKubectl(o.Metadata.Namespace)+"get events --field-selector reason=FailedCreate")
		d.next("It would go on if "+fix, "", opsKubectl(o.Metadata.Namespace)+"describe "+strings.ToLower(o.Kind)+" "+o.Metadata.Name)
		d.Test = &opsTest{Kind: "workload-short", Args: map[string]string{"kind": o.Kind, "ns": o.Metadata.Namespace, "name": o.Metadata.Name}}
		d.done()
	}
}

// ---------------------------------------------------------------- memory

type opsKill struct {
	p *whyPod
	c whyContSt
	t *whyTerm
}

// outOfMemory: a container whose last run, or this one, ended with OOMKilled. The database's own
// setting is named as the cause only when it is at least three quarters of the limit; below that the
// limit is what is recorded and the rest is a question. Must not fire for exit code 137 alone.
func (b *opsBuild) outOfMemory() {
	var l []opsKill
	for _, p := range b.freePods() {
		if p.st.Phase == "Succeeded" {
			continue
		}
		for _, x := range p.conts {
			t := x.State.Terminated
			if t == nil || t.Reason != "OOMKilled" {
				t = x.LastState.Terminated
			}
			if t != nil && t.Reason == "OOMKilled" {
				l = append(l, opsKill{p, x, t})
				break
			}
		}
	}
	keys, by := opsGrouped(l, func(k opsKill) string { return k.p.ns + "|" + b.setOf(k.p).label + "|" + k.c.Name })
	for _, k := range keys {
		b.killed(by[k])
	}
}

func opsIsDBContainer(n string) bool {
	return n == "pxc" || n == "mysql" || n == "mongod" || n == "database" || n == "postgres"
}

func (b *opsBuild) killed(l []opsKill) {
	c := b.c
	sortKills := func(a, z opsKill) int { return z.c.RestartCount - a.c.RestartCount }
	slices.SortStableFunc(l, sortKills)
	k := l[0]
	p, o := k.p, b.obj(k.p)
	set := b.setOf(p)
	cr, part := set.cr, b.partOf(set.cr, p)
	limit := whyQty("memory", k.c.spec.Resources.Limits["memory"])
	d := b.draft("oom", "critical", o, "")
	var pods []*whyPod
	var kills []opsCite
	restarts := 0
	now := false
	for _, x := range l {
		pods = append(pods, x.p)
		xo := b.obj(x.p)
		at := opsContPath(x.c)
		state := ".lastState"
		if x.c.State.Terminated == x.t {
			state = ".state"
		}
		kills = append(kills, opsAtTime(c.Cite(xo, at+state+".terminated.reason", "the last run of container "+x.c.Name+" in "+x.p.name+" was ended by the kernel for memory"), x.t.FinishedAt),
			c.Cite(xo, at+".restartCount", x.p.name+": "+strings.ToLower(whyRestarted(x.c.RestartCount))))
		restarts += x.c.RestartCount
		over := x.c.Ready && !(x.c.RestartCount >= k8sRestartsMany && opsRecent(c, x.t)) || x.c.init && x.c.State.Terminated != nil && x.c.State.Terminated.ExitCode == 0
		now = now || !over
		ms, how := b.crashSince(xo, x.c)
		d.since(ms, how)
	}
	d.Now = now
	// Several containers can be named; one is the usual case.
	who := opsNames(pods)
	var set1 *opsMemSet
	if opsIsDBContainer(k.c.Name) && limit > 0 {
		set1 = b.memory(p)
	}
	fits := set1 == nil || float64(set1.Bytes) < opsOOMShare*float64(limit)
	switch {
	case limit == 0:
		d.role = ""
		d.Title = "A node ran out of memory and " + who + " was killed"
		d.cause("Container "+k.c.Name+" has no memory limit, so its node ran short", "The kernel then ends the process that takes the most.", o,
			c.Cite(o, "spec.containers[name="+k.c.Name+"].resources", "no memory limit is set"))
	case set1 != nil && !fits:
		d.Rule = "oom-setting"
		d.Title = who + plural(len(pods), " is", " are") + " killed for memory: the " + set1.Word + " (" + whyBytes(set1.Bytes) + ") does not fit the limit (" + whyBytes(limit) + ")"
		say := "larger than"
		if set1.Bytes <= limit {
			say = fmt.Sprintf("%d%% of", set1.Bytes*100/limit)
		}
		d.Detail = "The database is told to take " + whyBytes(set1.Bytes) + ", which is " + say + " what its container may use."
		d.cause("The "+set1.Word+" is set to "+whyBytes(set1.Bytes), set1.Name+map[bool]string{true: ", worked out by the operator", false: ""}[set1.Auto], nil, set1.Cites...)
		d.step(opsCause, opsRecorded, "", "The container may use "+whyBytes(limit), "", o, b.limitCites(p, k.c, cr, part)...)
	default:
		d.Title = who + plural(len(pods), " was", " were") + " killed for using more than " + whyBytes(limit) + " of memory"
		text := ""
		if set1 != nil {
			text = fmt.Sprintf("Its %s of %s is %d%% of that, so the setting alone does not explain it.", set1.Word, whyBytes(set1.Bytes), set1.Bytes*100/limit)
			d.Detail = text
		}
		d.cause("Container "+k.c.Name+" may use "+whyBytes(limit)+", and needed more", text, o, b.limitCites(p, k.c, cr, part)...)
		if set1 != nil {
			d.then("Its "+set1.Word+" is "+whyBytes(set1.Bytes), "", nil, set1.Cites...)
		}
	}
	mean := whyRestarted(restarts) + ". Kubernetes keeps the reason of the last end only: " + map[bool]string{true: "OOMKilled", false: "OOMKilled for each of them"}[len(l) == 1] + "."
	if restarts == 0 {
		mean = ""
	}
	if d.Rule == "oom-setting" {
		d.follows("oom-setting", "The kernel kills container "+k.c.Name+" of "+who, mean+" The setting and the limit are both in the capture; that the one leads to the other is the reading.", o, kills...)
	} else {
		d.then("The kernel killed container "+k.c.Name+" of "+who, mean, o, kills...)
	}
	switch {
	case now:
		d.logs = true
		d.upAll(pods)
	default:
		d.Stake, d.Severity, d.Rank = opsStakeHygiene, "warning", "it has not happened again since"
		if k.c.init {
			d.Severity, d.Rank = "note", "the init container finished on a later try"
		}
		d.role = set.role
	}
	d.Clause = who + plural(len(pods), " has", " have") + " been killed for memory"
	if restarts > 1 {
		d.Clause = who + plural(len(pods), " has", " have") + fmt.Sprintf(" restarted %s", opsTimesWord(restarts))
		if now {
			d.Clause += b.sinceWords(d.Since)
		}
		d.Clause += ", the last time killed for memory"
	} else if now {
		d.Clause += b.sinceWords(d.Since)
	}
	if d.Rule == "oom-setting" {
		cmp := "is larger than"
		if set1.Bytes <= limit {
			cmp = "leaves too little of"
		}
		d.Clause += ", because its " + set1.Word + " (" + whyBytes(set1.Bytes) + ") " + cmp + " its container's limit (" + whyBytes(limit) + ")"
	}
	b.killedNext(d, l, set1, fits, limit, cr, part)
	d.done()
}

func (b *opsBuild) limitCites(p *whyPod, x whyContSt, cr *opsObj, part string) []opsCite {
	o := b.obj(p)
	list := "containers"
	if x.init {
		list = "initContainers"
	}
	out := []opsCite{b.c.Cite(o, "spec."+list+"[name="+x.Name+"].resources.limits.memory", "container "+x.Name+" may use "+x.spec.Resources.Limits["memory"])}
	if part != "" && opsIsDBContainer(x.Name) {
		if at := opsLimitPath(cr, part, "memory"); cr.Get(at) != nil {
			out = append(out, b.c.Cite(cr, at, "the custom resource sets it"))
		}
	}
	return out
}

func (b *opsBuild) killedNext(d *opsDraft, l []opsKill, set1 *opsMemSet, fits bool, limit int64, cr *opsObj, part string) {
	k := l[0]
	p := k.p
	field := ""
	if part != "" && (opsIsDBContainer(k.c.Name) || k.c.Name == "haproxy" || k.c.Name == "proxysql" || k.c.Name == "mongos" || k.c.Name == "pgbouncer") {
		field = opsLimitPath(cr, part, "memory")
	}
	more := opsRoomFor(limit)
	if set1 != nil {
		more = max(more, opsRoomFor(set1.Bytes))
	}
	plain := opsKubectl(p.ns) + "set resources " + b.workRef(p) + " -c " + k.c.Name + " --limits=memory=" + opsQtyText(more)
	if limit == 0 {
		d.next("See what the node carries", "Pods that ask for less than they use fill a node without the scheduler knowing.", "kubectl describe node "+p.spec.NodeName)
		d.setNext("Give the container a request and a limit", "The scheduler then keeps room for it.", cr, p, field, "4Gi", plain)
	} else {
		text := ""
		if set1 != nil && !fits {
			text = "That holds a " + set1.Word + " of " + whyBytes(set1.Bytes) + " with a quarter to spare for connections and sorts."
		}
		if !k.c.init {
			d.setNext("Give the container more memory", text, cr, p, field, opsQtyText(more), plain)
		} else {
			d.next("Give init container "+k.c.Name+" more memory", "Its limit is "+whyBytes(limit)+". It finished on a later try, so this is only worth doing if it comes back.", "")
		}
	}
	if set1 != nil && !fits {
		small := int64(float64(limit) * 0.5)
		switch {
		case set1.Path != "" && !set1.Text && !strings.Contains(set1.Path, "["):
			d.setNext("Or make the "+set1.Word+" smaller", "Half of the limit is a common start.", cr, p, set1.Path, opsPGSize(small), "")
		case set1.Path != "" && set1.Text:
			d.Next = append(d.Next, opsNext{Title: "Or take " + set1.Name + " out of the configuration", Text: "It is in " + set1.Path + " of the custom resource. " +
				map[bool]string{true: "With no value set, the operator works one out from the limit.", false: "Or set it to at most half of the limit."}[strings.EqualFold(cr.Kind, "PerconaXtraDBCluster") || strings.EqualFold(cr.Kind, "PerconaServerMySQL")],
				Cmd: opsKubectl(cr.Metadata.Namespace) + "edit " + opsResource(cr) + " " + cr.Metadata.Name, Doc: opsOpDoc(cr, "")})
		default:
			d.next("Or make the "+set1.Word+" smaller", "Half of the limit is a common start.", "")
		}
		d.next("Expect a rolling restart", "The operator restarts the members one at a time to apply either change.", "")
		d.alt("Memory is lost in the server, not set aside", "The kills would come hours after a start and at a regular pace. Here the setting alone is enough to reach the limit.",
			opsKubectl(p.ns)+"exec "+p.name+" -c "+k.c.Name+" -- cat /sys/fs/cgroup/memory.peak")
	} else if limit > 0 {
		d.alt("A burst of connections or large sorts took it", "The database's own counters just before the kill, or its slow log, show it.", opsKubectl(p.ns)+"top pod "+p.name+" --containers")
		d.alt("The limit is simply too small for this program", "It is killed soon after every start, with no load on it.", opsKubectl(p.ns)+"get events --field-selector involvedObject.name="+p.name)
		d.ask("how much memory the container used over time", "a capture holds no usage", "whether it grew slowly or at once", opsKubectl(p.ns)+"top pod "+p.name+" --containers")
	}
	if opsIsDBContainer(k.c.Name) {
		d.alt("The node was short of memory, not the container", "The node's own kernel log says \"Memory cgroup out of memory\" for a limit, and \"Out of memory\" without it for the node.", "dmesg -T | grep -i 'out of memory'   # on "+p.spec.NodeName)
	}
	args := map[string]string{"ns": p.ns, "pod": p.name, "reason": "OOMKilled", "container": k.c.Name}
	d.Test = &opsTest{Kind: "pod-reason", Args: args}
	if me := b.workOf(p); set1 != nil && !fits && me != nil && me.Kind == "StatefulSet" {
		d.Test = &opsTest{Kind: "memory-limit-against-setting", Args: map[string]string{"kind": "StatefulSet", "ns": p.ns, "name": me.Metadata.Name, "container": k.c.Name,
			"setting": strings.TrimPrefix(set1.Name, "--"), "bytes": fmt.Sprint(set1.Bytes)}}
	}
	d.MakeIt = "oom"
}

// opsPGSize is a size as postgresql.conf writes it.
func opsPGSize(n int64) string { return fmt.Sprintf("%dMB", max(n>>20, 1)) }
