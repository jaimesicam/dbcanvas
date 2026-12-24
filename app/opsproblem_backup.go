package main

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// opsproblem_backup.go: backups that fail, that never succeed, restores, schedules that are off.

// opsBackupRe are the reasons a copy fails for, as the tools write them.
var opsBackupReasons = []struct {
	key  string
	re   *regexp.Regexp
	say  string
	next string
}{
	{"credentials", regexp.MustCompile(`(?i)InvalidAccessKeyId|SignatureDoesNotMatch|Access ?Denied|StatusCode: 403|status code: 403|Forbidden: Forbidden`), "the storage refuses the credentials", "Correct the keys in the storage's Secret, and see that they may write to the bucket."},
	{"bucket", regexp.MustCompile(`(?i)NoSuchBucket|bucket (?:does not exist|not found)|specified bucket does not exist`), "the bucket does not exist", "Make the bucket, or name one that exists in the custom resource."},
	{"tls", regexp.MustCompile(`(?i)x509:|certificate (?:has expired|verify failed|signed by unknown)|SSL certificate problem`), "the storage's certificate is refused", "Trust the storage's CA, or set verifyTLS as the storage needs."},
	{"unreachable", regexp.MustCompile(`(?i)couldn't connect to server|connection refused|no such host|could(?:n't| not) resolve host|could not connect to the endpoint|i/o timeout|no route to host|Probe failed|HostConnectError|unable to find \w+ host`), "the storage cannot be reached", "Look at the storage's endpoint in the custom resource: its name, its port, and whether it answers from the cluster."},
	{"space", regexp.MustCompile(`(?i)no space left on device|QuotaExceeded|EntityTooLarge`), "there is no room for the copy", "Make room in the storage, or keep fewer backups."},
	{"lock", regexp.MustCompile(`(?i)another operation in progress|unable to acquire (?:backup )?lock|concurrent operation`), "another backup was running", "Let that one finish, or end it if it hangs."},
}

// opsBackupReasonIn looks for a reason in the last lines of a log, from the end. A storage that answered was
// reached: what it answered goes before a later line that says a host was not found, since xbcloud asks
// the wrong host when it has no endpoint.
func opsBackupReasonIn(l opsFileText, last int) (line int, key, say, next, mark string) {
	for n := l.Len() - 1; n >= max(0, l.Len()-last); n-- {
		k, s, nx, m := opsBackupReason(l.At(n))
		if s == "" || line > 0 && (k == "unreachable" || k == "lock" || k == "space") {
			continue
		}
		line, key, say, next, mark = n+1, k, s, nx, m
		if k != "unreachable" {
			break
		}
	}
	return line, key, say, next, mark
}

func opsBackupReason(s string) (key, say, next, mark string) {
	for _, r := range opsBackupReasons {
		if m := r.re.FindString(s); m != "" {
			return r.key, r.say, r.next, m
		}
	}
	return "", "", "", ""
}

// opsPbRun is one backup or restore as the rules read it.
type opsPbRun struct {
	o       *opsObj
	b       opBackup
	at      int64
	state   string // succeeded | failed | running | held
	bad     []*whyPod
	pods    int
	cluster string
	stuck   []opsCite // it runs, and the end of its log says that it gets nowhere
	stuckBy string    // the pod whose log that is
	reason  string    // the line
}

func (b *opsBuild) runs(restore bool) (keys []string, by map[string][]*opsPbRun) {
	c := b.c
	var l []*opsPbRun
	for _, y := range opsBackupsIn(c) {
		o, x := y.o, y.b
		if x.Restore != restore {
			continue
		}
		r := &opsPbRun{o: o, b: x, at: opsMS(firstNonEmpty(x.Completed, x.Started)), cluster: c.ClusterOf(o.Ref())}
		r.bad, r.pods = opsBackupPods(c, b.w, o)
		switch s := strings.ToLower(x.State); {
		case backupFailed(s):
			r.state = "failed"
		case s == "succeeded" || s == "ready" || s == "completed" || s == "complete":
			r.state = "succeeded"
		case s == "suspended":
			r.state = "held"
		default:
			r.state = "running"
			b.stuck(r)
		}
		if r.at == 0 { // the newer collector leaves the creation time out: the Job's is there
			for _, j := range append(c.From(o, edgeMadeBy), c.To(o, edgeOwns)...) {
				r.at = max(r.at, opsMS(orDefault(j.Str("status.completionTime"), j.Str("status.startTime"))))
			}
		}
		l = append(l, r)
	}
	keys, by = opsGrouped(l, func(r *opsPbRun) string { return orDefault(r.cluster, r.o.Metadata.Namespace) })
	for _, k := range keys {
		sort.SliceStable(by[k], func(i, j int) bool { return by[k][i].at > by[k][j].at }) // newest first
	}
	return keys, by
}

// stuck reads the logs of a run that is under way: a storage that does not answer is in their last lines
// long before the operator gives up. Only errors within the last lines count.
func (b *opsBuild) stuck(r *opsPbRun) {
	for _, j := range append(b.c.From(r.o, edgeMadeBy), b.c.To(r.o, edgeOwns)...) {
		for _, p := range b.w.podsUnder(k8sUID(j.k3dRawItem)) {
			for _, x := range p.conts {
				if x.init || x.State.Running == nil {
					continue
				}
				for _, t := range b.logFiles(p, x.Name) {
					l := b.c.Text(t.File)
					if n, _, _, _, mark := opsBackupReasonIn(l, 12); n > 0 {
						r.stuck = append(r.stuck, b.c.CiteLine(t.File, n, mark, "what the backup's pod "+p.name+" says now"))
						r.stuckBy, r.reason = p.name, l.At(n-1)
						return
					}
				}
			}
		}
	}
}

// storageDown: the storage these runs write to is a Service of this very cluster, and its pods are down for
// a reason that is already told. The failed backups are then a consequence of that.
func (b *opsBuild) storageDown(bad []*opsPbRun) bool {
	c, r := b.c, bad[0]
	cl := c.Cluster(r.cluster)
	if cl == nil || cl.Obj == nil {
		return false
	}
	cr := c.ByRef(cl.Obj)
	name := orDefault(r.b.Storage, r.o.Str("spec.storageName"))
	field := "spec.backup.storages." + name + ".s3.endpointUrl"
	u, err := url.Parse(cr.Str(field))
	if name == "" || err != nil || u.Hostname() == "" {
		return false
	}
	h := strings.Split(u.Hostname(), ".")
	ns := cl.NS
	if len(h) > 1 {
		ns = h[1]
	}
	svc := c.byRef[k8sRefKey("Service", ns, h[0])]
	var d *opsDraft
	for _, x := range c.To(svc, edgeSelects) {
		if k8sPodReady(x.k3dRawItem) {
			return false
		}
		if t := b.took[k8sUID(x.k3dRawItem)]; t != nil {
			d = t
		}
	}
	if d == nil {
		return false
	}
	d.follows("storage-endpoint", "Backup storage "+name+" of "+cr.Metadata.Name+" does not answer", "Its address is Service "+svc.Metadata.Name+", and none of the pods behind that is ready.", svc,
		c.Cite(cr, field, "the storage's address in the custom resource"), c.Cite(svc, "spec.selector", "the Service's selector"))
	for i, x := range bad {
		if i < 4 {
			at, _ := opsStatePath(x.o)
			_, _, _, why := b.whyFailed(x)
			d.follows("storage-endpoint", "Backup "+x.o.Metadata.Name+" writes to it and gets nowhere", "", x.o, append([]opsCite{c.Cite(x.o, orDefault(at, "metadata.name"), "its state is "+orDefault(x.b.State, "not written"))}, why...)...)
		}
		for _, f := range b.finds {
			if f.Group == "backup" && f.Obj != nil && f.Obj.Kind == x.o.Kind && f.Obj.Name == x.o.Metadata.Name || f.Group == "log" && f.key == "pxcop-backup-unfinished" && f.Cluster == cl.ID {
				if !slices.Contains(d.Explains, f.ID) {
					d.Explains = append(d.Explains, f.ID)
				}
			}
		}
	}
	d.risk("no-backup", "What is written from now on cannot be restored", "Until a backup succeeds, a lost volume or a wrong DELETE loses it.")
	d.Cluster, d.Stake, d.Severity, d.Rank = cl.ID, opsStakeData, "critical", "backups of "+cr.Metadata.Name+" are written to it, and none can be"
	d.Clause += ", and the backups of " + cr.Metadata.Name + " go there"
	return true
}

// why finds a failed run's reason: the operator's own word, its pods' logs, their state.
func (b *opsBuild) whyFailed(r *opsPbRun) (key, say, next string, cites []opsCite) {
	c := b.c
	if r.b.Error != "" {
		cites = append(cites, c.Cite(r.o, "status.error", "the operator's reason: "+whyCut(k8sMaskText(r.b.Error), 160)))
		key, say, next, _ = opsBackupReason(r.b.Error)
	}
	for _, v := range c.Backups().Runs {
		if v.Obj.Name == r.o.Metadata.Name && v.Obj.NS == r.o.Metadata.Namespace && v.Reason != "" && say == "" {
			if key, say, next, _ = opsBackupReason(v.Reason); say == "" {
				say = whyTail(v.Reason)
			}
			cites = append(cites, v.Cites...)
		}
	}
	// MongoDB's backups are made by an agent beside each member, not by a pod of their own. The operator
	// says only that none began in time.
	if key == "" {
		for _, o := range c.Kind("Pod") {
			p := b.w.podOf(o.k3dRawItem)
			if p == nil || p.ns != r.o.Metadata.Namespace || c.ClusterOf(o.Ref()) != r.cluster {
				continue
			}
			l := c.Text(p.ns + "/" + p.name + "/backup-agent.log")
			if n, k, s, nx, m := opsBackupReasonIn(l, 200); n > 0 && k != "lock" {
				return k, s, nx, append(cites, c.CiteLine(p.ns+"/"+p.name+"/backup-agent.log", n, m, "what the backup agent of "+p.name+" said"))
			}
		}
	}
	if len(r.stuck) > 0 && say == "" {
		key, say, next, _ = opsBackupReason(r.reason)
		return key, say, next, append(cites, r.stuck...)
	}
	for _, p := range r.bad {
		for _, x := range p.conts {
			for _, t := range b.logFiles(p, x.Name) {
				l := c.Text(t.File)
				if n, k, s, nx, m := opsBackupReasonIn(l, 200); n > 0 {
					if say == "" || key == "unreachable" && k != key {
						key, say, next = k, s, nx
					}
					return key, say, next, append(cites, c.CiteLine(t.File, n, m, "what the backup's pod "+p.name+" said"))
				}
			}
		}
		cites = append(cites, opsBadPodCite(c, p))
		if words := b.lastWords(p, p.conts[len(p.conts)-1].Name, 3); len(words) > 0 && say == "" {
			return key, say, next, append(cites, words...)
		}
	}
	return key, say, next, cites
}

// failedBackups: the newest finished run of a cluster failed, or a run says that it is running while its
// pods fail. An older failure with a success after it is told as over. Must not fire for a run that is
// under way, nor for one that is held because the cluster is not ready.
func (b *opsBuild) failedBackups() {
	keys, by := b.runs(false)
	for _, k := range keys {
		var bad, good []*opsPbRun
		for _, r := range by[k] {
			switch {
			case b.backupTaken(r):
			case r.state == "failed" || r.state == "running" && (len(r.bad) > 1 || len(r.bad) == 1 && len(good) > 0 || len(r.bad) > 0 && r.pods == len(r.bad) || len(r.stuck) > 0):
				bad = append(bad, r)
			case r.state == "succeeded":
				good = append(good, r)
			}
		}
		if len(bad) == 0 {
			continue
		}
		last := int64(0)
		if len(good) > 0 {
			last = good[0].at
		}
		over := last > 0 && bad[0].at > 0 && last > bad[0].at
		if !over && b.storageDown(bad) {
			continue
		}
		b.backupFails(bad, good, last, over)
	}
	b.noBackup(by)
}

// backupTaken says that another problem already explains a run: its Secret is not there.
func (b *opsBuild) backupTaken(r *opsPbRun) bool {
	for _, d := range b.of {
		if strings.HasPrefix(d.Rule, "secret-") && d.uids[k8sUID(r.o.k3dRawItem)] {
			return true
		}
	}
	return false
}

func (b *opsBuild) backupFails(bad, good []*opsPbRun, last int64, over bool) {
	c, r := b.c, bad[0]
	key, say, next, why := b.whyFailed(r)
	d := b.draft("backup-failing", "critical", r.o, "backup")
	cl := (*opsObj)(nil)
	if x := c.Cluster(r.cluster); x != nil {
		cl = c.ByRef(x.Obj)
	}
	name := r.o.Metadata.Namespace
	if cl != nil {
		name = cl.Metadata.Name
	}
	if say != "" {
		d.role = "backup-" + orDefault(key, "other")
		d.cause(k8sUpper(say), "", r.o, why...)
	} else {
		d.cause("Backup "+r.o.Metadata.Name+" failed", "The capture does not say why in words that are known here.", r.o, why...)
	}
	var cites []opsCite
	since := int64(0)
	at, _ := opsStatePath(r.o)
	for i, x := range bad {
		if last > 0 && x.at < last && !over {
			continue // before the last good one
		}
		if i < 4 {
			p, _ := opsStatePath(x.o)
			ct := c.Cite(x.o, orDefault(p, "metadata.name"), "backup "+x.o.Metadata.Name+": "+orDefault(x.b.State, "no state"))
			ct.At = x.at
			cites = append(cites, ct)
		}
		d.touch(x.o)
		since = x.at
		for _, p := range x.bad {
			d.pods = append(d.pods, p)
			d.touch(b.obj(p))
			if w := b.workOf(p); w != nil {
				d.touch(w)
			}
		}
		for _, f := range b.finds {
			if f.Group == "backup" && f.Obj != nil && f.Obj.Kind == x.o.Kind && f.Obj.Name == x.o.Metadata.Name {
				d.keys[f.ID] = true
			}
		}
	}
	d.keysOf("log", "pxcop-backup-unfinished", "psmdb-backup-failed", "mysql-backups")
	for _, f := range b.finds { // the member the copy was taken from has the tool's log
		if f.Group == "backup" && strings.HasPrefix(f.key, "innobackup.") && f.Cluster == r.cluster {
			d.keys[f.ID] = true
		}
	}
	n := len(cites)
	if r.state == "running" && len(r.bad) == 0 {
		d.then(fmt.Sprintf("Backup %s says %s, and its log shows that it gets nowhere", r.o.Metadata.Name, r.b.State), "", r.o, append([]opsCite{c.Cite(r.o, at, "its state is "+r.b.State)}, r.stuck...)...)
	} else if r.state == "running" {
		d.then(fmt.Sprintf("Backup %s says %s, but %d of its %d %s failed", r.o.Metadata.Name, r.b.State, len(r.bad), r.pods, plural(r.pods, "pod has", "pods have")),
			"The operator tries the job again, so the resource stays in a running state while every attempt fails.", r.o, append([]opsCite{c.Cite(r.o, at, "its state is "+r.b.State)}, opsBadPodCite(c, r.bad[0]))...)
	} else {
		d.then(fmt.Sprintf("%d %s failed", n, plural(n, "backup has", "backups have")), "", r.o, cites...)
	}
	d.since(since, "when the first of these runs ended")
	reason := ""
	if say != "" {
		reason = ", because " + say
	}
	switch {
	case over:
		d.Rule, d.Now, d.Severity = "backup-once", false, "note"
		d.Title = "Backup " + r.o.Metadata.Name + " failed, and a later one worked"
		if r.state == "running" {
			d.Title = "A try of backup " + r.o.Metadata.Name + " failed, and a later backup worked"
		}
		d.Stake, d.Rank = opsStakeHygiene, "a newer backup succeeded"
		d.then("Backup "+good[0].o.Metadata.Name+" worked after it", "", good[0].o, c.Cite(good[0].o, orDefault(at, "status"), "it succeeded"))
		d.Clause = opsMid(strings.Replace(d.Title, ", and", reason+", and", 1))
	case last > 0:
		d.Title = "No backup of " + name + " has succeeded since " + b.at(last) + map[bool]string{true: ": " + say, false: ""}[say != ""]
		d.Stake, d.Rank = opsStakeData, "the newest copy is from "+b.at(last)
		d.then("The newest good backup is "+good[0].o.Metadata.Name, "", good[0].o, c.Cite(good[0].o, orDefault(at, "status"), "it succeeded"))
		d.Clause = "no backup of " + name + " has succeeded since " + b.at(last) + reason
		if len(bad) == 1 && c.At.UnixMilli()-last < (48*time.Hour).Milliseconds() {
			d.Severity = "warning"
		}
	default:
		d.Title = "No backup of " + name + " has succeeded" + map[bool]string{true: ": " + say, false: ""}[say != ""]
		d.Stake, d.Rank = opsStakeData, "the capture has no good backup of it"
		d.Clause = "no backup of " + name + " has succeeded" + reason
	}
	if !over {
		d.risk("no-backup", "What is written from now on cannot be restored", "Until a backup succeeds, a lost volume or a wrong DELETE loses it.")
	}
	storage := orDefault(r.b.Storage, r.o.Str("spec.storageName"))
	if cl != nil && storage != "" {
		if p := "spec.backup.storages." + storage; cl.Get(p) != nil {
			field := p
			for _, f := range []string{".s3.endpointUrl", ".s3.bucket", ".s3.credentialsSecret"} {
				if cl.Get(p+f) != nil {
					field = p + f
					break
				}
			}
			d.Steps[0].Evidence = append(d.Steps[0].Evidence, c.Cite(cl, field, "storage "+storage+" in the custom resource"))
		}
	}
	if say != "" {
		d.Next = append(d.Next, opsNext{Title: "Put the storage right", Text: next, Cmd: "", Doc: opsOpDoc(cl, "")})
	}
	if len(r.bad) > 0 {
		d.next("Read the log of the pod that failed", "", opsKubectl(r.o.Metadata.Namespace)+"logs "+r.bad[0].name+" --all-containers --tail=60")
	} else {
		d.next("Ask the backup what happened", "", opsKubectl(r.o.Metadata.Namespace)+"describe "+opsResource(r.o)+" "+r.o.Metadata.Name)
		d.ask("the log of the backup's pod", "the pod was gone when the capture was taken", "the reason the copy failed", opsKubectl(r.o.Metadata.Namespace)+"describe "+opsResource(r.o)+" "+r.o.Metadata.Name)
	}
	if !over {
		d.next("Then make one by hand and see it end", "A schedule only shows at its next time whether it works again.", opsKubectl(r.o.Metadata.Namespace)+"get "+opsResource(r.o)+" -w")
	}
	switch key {
	case "credentials":
		d.alt("The keys are right and the clock is wrong", "A signature is only good for some minutes around the storage's own time.", "date -u")
	case "unreachable":
		d.alt("The storage was down for a while only", "Its endpoint answers now, from a pod in the cluster.", "")
	default:
		d.alt("The member it copies from went away during the copy", "The member's log has a stop, or a state transfer, at the same time.", opsKubectl(r.o.Metadata.Namespace)+"get pods")
	}
	d.Test = &opsTest{Kind: "backup-newest-success", Args: map[string]string{"kind": r.o.Kind, "ns": r.o.Metadata.Namespace}}
	if cl != nil {
		d.Test.Args["cluster"] = cl.Metadata.Name
	}
	d.MakeIt = "backup-fail"
	d.done()
}

// noBackup: the Backups part says that the newest point that can be restored is too old, or that there
// is none although backups are scheduled, and no failed run explains it. Must not fire for a cluster
// that has no schedule.
func (b *opsBuild) noBackup(by map[string][]*opsPbRun) {
	c := b.c
	for _, n := range c.Backups().Newest {
		if n.Tone != "bad" && n.Tone != "warn" || slices.ContainsFunc(b.out, func(p *opsProblem) bool {
			return p.Cluster == n.Cluster && p.Stake == opsStakeData && (strings.HasPrefix(p.Rule, "backup") || strings.HasPrefix(p.Rule, "secret"))
		}) {
			continue
		}
		cl := c.Cluster(n.Cluster)
		if cl == nil || cl.Obj == nil {
			continue
		}
		o := c.ByRef(cl.Obj)
		scheds := opsList(o.Get("spec.backup.schedule"))
		if len(scheds) == 0 && len(c.ownedCron(o)) == 0 {
			continue
		}
		missed := 0
		for _, r := range c.Backups().Runs {
			if r.Cluster == n.Cluster && r.State == "missed" {
				missed++
			}
		}
		if missed < 2 {
			continue // a cluster that is younger than its first run has missed nothing
		}
		d := b.draft("backup-none", "critical", o, "backup")
		d.Title = "No backup of " + o.Metadata.Name + " has been made on schedule"
		var cites []opsCite
		if n.Cite != nil {
			cites = append(cites, *n.Cite)
		}
		if len(scheds) > 0 {
			cites = append(cites, c.Cite(o, "spec.backup.schedule[0].schedule", "the schedule"))
		}
		d.cause(fmt.Sprintf("%d scheduled runs left no backup", missed), n.Text, o, cites...)
		d.risk("no-backup", "What is written from now on cannot be restored", "")
		d.Stake, d.Rank = opsStakeData, "the schedule is there and its runs are not"
		d.Clause = "no scheduled backup of " + o.Metadata.Name + " has been made"
		if n.At > 0 {
			d.Clause += " since " + b.at(n.At)
			d.since(n.At, "the newest backup in the capture")
		}
		d.alt("They were made and have been cleaned up", "The storage has them, although the cluster lists none.", "")
		d.alt("The operator did not run at those times", "Its pod is younger than the runs.", opsKubectl(o.Metadata.Namespace)+"get pods")
		d.next("See what the operator says about the schedule", "", opsKubectl(o.Metadata.Namespace)+"describe "+opsResource(o)+" "+o.Metadata.Name)
		d.Test = &opsTest{Kind: "cr-field", Args: map[string]string{"kind": o.Kind, "ns": o.Metadata.Namespace, "name": o.Metadata.Name, "path": "spec.backup.schedule", "bad": "-"}}
		for _, x := range c.Objs {
			if k := strings.ToLower(x.Kind); strings.HasSuffix(k, "backup") && k8sGroupOf(x.k3dRawItem) == k8sGroupOf(o.k3dRawItem) {
				d.Test = &opsTest{Kind: "backup-newest-success", Args: map[string]string{"kind": x.Kind, "ns": o.Metadata.Namespace, "cluster": o.Metadata.Name}}
				break
			}
		}
		d.done()
	}
}

func (c *opsCase) ownedCron(o *opsObj) (out []*opsObj) {
	for _, x := range c.Kind("CronJob") {
		if c.ClusterOf(x.Ref()) == c.ClusterOf(o.Ref()) {
			out = append(out, x)
		}
	}
	return out
}

// failedRestores: the newest restore of a cluster failed.
func (b *opsBuild) failedRestores() {
	c := b.c
	keys, by := b.runs(true)
	for _, k := range keys {
		r := by[k][0]
		over := false
		if r.state != "failed" {
			i := slices.IndexFunc(by[k], func(x *opsPbRun) bool { return x.state == "failed" })
			if i < 0 || r.state != "succeeded" {
				continue
			}
			r, over = by[k][i], true
		}
		_, say, next, why := b.whyFailed(r)
		d := b.draft("restore-failed", "critical", r.o, "restore")
		at, _ := opsStatePath(r.o)
		d.Title = "Restore " + r.o.Metadata.Name + " failed" + map[bool]string{true: ": " + say, false: ""}[say != ""]
		if say != "" {
			d.cause(k8sUpper(say), "", r.o, why...)
		}
		d.step(map[bool]string{true: opsConsequence, false: opsCause}[say != ""], opsRecorded, "", "Restore "+r.o.Metadata.Name+" failed", whyCut(k8sMaskText(r.b.Error), 300), r.o, append([]opsCite{c.Cite(r.o, orDefault(at, "metadata.name"), "its state is "+r.b.State)}, why...)...)
		d.since(r.at, "when the restore ended")
		for _, f := range b.finds {
			if f.Group == "backup" && f.Obj != nil && f.Obj.Kind == r.o.Kind && f.Obj.Name == r.o.Metadata.Name {
				d.keys[f.ID] = true
			}
		}
		for _, p := range r.bad {
			d.pods = append(d.pods, p)
			d.touch(b.obj(p))
		}
		d.damaged = true
		d.Stake, d.Rank = opsStakeData, "what is in the database now is neither the old data nor surely the new"
		d.Clause = "restore " + r.o.Metadata.Name + " failed" + map[bool]string{true: ", because " + say, false: ""}[say != ""]
		if over {
			d.Now, d.Severity, d.Stake, d.Rank = false, "note", opsStakeHygiene, "a later restore worked"
		}
		if next != "" {
			d.next("Put right what stopped it", next, "")
		}
		d.next("Ask the restore how far it came", "Do not start a second one before the first has ended and its pods are gone.", opsKubectl(r.o.Metadata.Namespace)+"describe "+opsResource(r.o)+" "+r.o.Metadata.Name)
		d.alt("The backup it was made from is not whole", "The backup's own state is not a success, or its files are gone from the storage.", opsKubectl(r.o.Metadata.Namespace)+"get "+strings.Replace(opsResource(r.o), "restore", "backup", 1))
		d.Test = &opsTest{Kind: "cr-field", Args: map[string]string{"kind": r.o.Kind, "ns": r.o.Metadata.Namespace, "name": r.o.Metadata.Name, "path": orDefault(at, "status.state"), "bad": r.b.State}}
		d.done()
	}
}

// suspended: a CronJob that is switched off starts nothing and says nothing.
func (b *opsBuild) suspended() {
	c := b.c
	for _, f := range b.finds {
		if f.Group != "schedule" || b.explained(f) {
			continue
		}
		o := c.ByRef(f.Obj)
		cl := c.Cluster(c.ClusterOf(o.Ref()))
		// A paused cluster has its schedules off as well.
		if cl != nil && cl.Obj != nil && slices.ContainsFunc(b.out, func(p *opsProblem) bool { return p.Rule == "paused" && p.Cluster == cl.ID }) {
			d := b.of[b.out[slices.IndexFunc(b.out, func(p *opsProblem) bool { return p.Rule == "paused" && p.Cluster == cl.ID })]]
			d.then("Schedule "+o.Metadata.Name+" is off with it", "", o, f.Evidence...)
			d.Explains = append(d.Explains, f.ID)
			continue
		}
		copyJob := whyHas(strings.ToLower(o.Metadata.Name), "backup", "repo", "pitr", "dump")
		d := b.draft("schedule-suspended", "warning", o, opsStableName(o.Metadata.Name))
		d.Title = "Schedule " + o.Metadata.Name + " is switched off"
		d.cause(d.Title, f.Detail, o, f.Evidence...)
		d.Stake, d.Rank = opsStakeHygiene, "it is off until somebody switches it on"
		if copyJob {
			d.Stake, d.Rank = opsStakeData, "no backup is made while it is off"
			d.risk("no-backup", "No backup is made by this schedule", "")
		}
		if t := opsMS(o.Str("status.lastScheduleTime")); t > 0 {
			d.then("It last ran at "+b.at(t), "", o, c.Cite(o, "status.lastScheduleTime", "its last run"))
			d.since(t, "its last run")
		}
		d.Clause = "schedule " + o.Metadata.Name + " is switched off"
		d.alt("It was switched off on purpose, for maintenance", "Ask before you switch it on.", "")
		d.next("Switch it on again", "Where the operator writes it, look in the custom resource first: the operator puts its own value back.", opsKubectl(o.Metadata.Namespace)+"patch cronjob "+o.Metadata.Name+` -p '{"spec":{"suspend":false}}'`)
		d.Test = &opsTest{Kind: "cr-field", Args: map[string]string{"kind": "CronJob", "ns": o.Metadata.Namespace, "name": o.Metadata.Name, "path": "spec.suspend", "bad": "true"}}
		d.done()
	}
}
