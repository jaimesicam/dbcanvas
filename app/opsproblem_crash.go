package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// opsproblem_crash.go: containers that end by themselves, that are not ready, that are starting, and
// pods that do not go away.

// opsReason is something a program says in its log before it gives up, and what it means.
type opsReason struct {
	key  string
	re   *regexp.Regexp
	say  func(m []string) string // finishes "because …"
	text string
	data bool // the data itself may be damaged
}

func opsSay(s string) func([]string) string { return func([]string) string { return s } }

// opsReasons, the most telling first: a server that is refused its configuration also says "aborting".
var opsReasons = []opsReason{
	{"config", regexp.MustCompile(`unknown variable '([^'=]+)`), func(m []string) string { return "the server does not know the setting " + m[1] },
		"A setting that this version does not have stops the server from starting.", false},
	{"config", regexp.MustCompile(`(?:unrecognized configuration parameter|invalid value for parameter) "([^"]+)"`), func(m []string) string { return "the server does not accept the setting " + m[1] },
		"A setting with a wrong name or value stops the server from starting.", false},
	{"config", regexp.MustCompile(`Unrecognized option: (\S+)|Error parsing (?:YAML|INI) config`), func(m []string) string {
		if m[1] != "" {
			return "mongod does not know the option " + m[1]
		}
		return "mongod cannot read its configuration"
	}, "A wrong option stops mongod from starting.", false},
	{"version", regexp.MustCompile(`Invalid MySQL server (?:downgrade|upgrade)|database files are incompatible with server|UPGRADE PROBLEM|Wrong mongod version|Data Dictionary upgrade prohibited`),
		opsSay("the data was written by another version of the server"), "A server does not open the data of a newer version, nor of one that is too old.", false},
	{"corrupt", regexp.MustCompile(`Database page corruption|invalid page in block|WT_PANIC|checksum mismatch|could not read block|WiredTiger library panic|page \[page id: [^]]*\] (?:is|appears to be) corrupted`),
		opsSay("the server reports damaged data"), "The files on the volume do not hold what the server wrote.", true},
	{"locked", regexp.MustCompile(`Unable to lock \./?ibdata1|DBPathInUse|lock file "postmaster\.pid" already exists|Another process with pid`),
		opsSay("another process holds its data directory"), "Two servers on one volume would damage it, so the second does not start.", true},
	{"tls", regexp.MustCompile(`certificate has expired|certificate is expired or not yet valid|certificate is not yet valid|x509: \S.*|SSL_CTX_set_default_verify_paths failed|Failed to set up SSL|Unable to get certificate`),
		opsSay("its TLS certificate is refused"), "The two ends do not agree on a certificate.", false},
	{"login", regexp.MustCompile(`Access denied for user '([^']+)'|password authentication failed for user "([^"]+)"|SCRAM authentication failed|Authentication failed`), func(m []string) string {
		if u := orDefault(m[1], m[2]); u != "" {
			return "the database refuses the password of " + u
		}
		return "the database refuses its password"
	}, "The password in the Secret and the one in the database are not the same.", false},
	{"transfer", regexp.MustCompile(`Will never receive state|SST (?:script|process) (?:aborted|failed)|Failed to (?:prepare for|start) '?\w*'? ?SST|State transfer (?:to|from) .* failed|Process completed with error: wsrep_sst`),
		opsSay("it could not copy the data from another member"), "A member that was away too long takes a whole copy from a donor, and that copy failed.", false},
	{"permission", regexp.MustCompile(`(?i)permission denied|Operation not permitted`), opsSay("it may not read or write one of its files"), "The files on the volume belong to another user, or the volume is read-only.", false},
	{"unreachable", regexp.MustCompile(`(?i)(?:no such host|could not translate host name|unknown mysql server host|name or service not known)[^\n]{0,80}`), opsSay("it cannot find a host by its name"), "", false},
	{"unreachable", regexp.MustCompile(`(?i)(?:cannot reach|can't connect to|could not connect to|failed to connect to|dial tcp)\s+(?:mysql server on |server on |server at )?['"]?([\w.:-]+)[^\n]*(?:refused|timed? ?out|unreachable|\(111\)|\(113\))`), func(m []string) string {
		return "it cannot reach " + strings.TrimRight(m[1], ":.")
	}, "What it connects to does not answer.", false},
}

// reason looks for one of them at the end of a container's log.
func (b *opsBuild) reason(p *whyPod, cont string) (*opsReason, []string, opsCite) {
	for _, t := range b.logFiles(p, cont) {
		t0 := b.c.Text(t.File)
		from := max(0, t0.Len()-120)
		l := make([]string, 0, 120)
		for n := from; n < t0.Len(); n++ {
			l = append(l, t0.At(n))
		}
		for i := range opsReasons {
			r := &opsReasons[i]
			for n := len(l) - 1; n >= 0; n-- {
				if m := r.re.FindStringSubmatch(l[n]); m != nil {
					return r, m, b.c.CiteLine(t.File, from+n+1, m[0], "what container "+cont+" said")
				}
			}
		}
	}
	return nil, nil, opsCite{}
}

type opsCrashed struct {
	p    *whyPod
	c    whyContSt
	t    *whyTerm
	r    *opsReason
	m    []string
	cite opsCite
}

// crashes: a container that ends again and again by itself, or is ended by its liveness probe. The
// end of its log is read for a cause that is known. One restart hours ago is a finding, not a
// problem: must not fire for a container that has been well since.
func (b *opsBuild) crashes() {
	var l, well []opsCrashed
	for _, p := range b.freePods() {
		if p.st.Phase == "Succeeded" || p.it.Metadata.DeletionTimestamp != "" || b.ofBackup(p) || p.st.Reason == "Evicted" {
			continue
		}
		var pick *opsCrashed
		rank := 0
		for _, x := range p.conts {
			t := x.State.Terminated
			if t == nil {
				t = x.LastState.Terminated
			}
			r := 0
			switch {
			case b.w.contRank(p, x) == rankCrash:
				r = 3
			case p.st.Phase == "Failed" && t != nil && t.ExitCode != 0:
				r = 3
			case b.w.contRank(p, x) == rankConfig:
				r = 4
			case x.RestartCount >= k8sRestartsMany && x.LastState.Terminated != nil:
				r = 1
			}
			if r > rank {
				rank, pick = r, &opsCrashed{p: p, c: x, t: t}
			}
		}
		if pick != nil && rank == 1 && p.ready() && (pick.c.RestartCount < 10 || !opsRecent(b.c, pick.t)) {
			well = append(well, *pick) // a few times, and it runs again
			continue
		}
		if pick != nil {
			pick.r, pick.m, pick.cite = b.reason(p, pick.c.Name)
			l = append(l, *pick)
		}
	}
	keys, by := opsGrouped(l, func(x opsCrashed) string {
		k := x.p.ns + "|" + b.setOf(x.p).label + "|" + x.c.Name
		if x.r != nil {
			k += "|" + x.r.key
		}
		return k
	})
	for _, k := range keys {
		b.crashed(by[k])
	}
	b.recovered(well)
}

func (b *opsBuild) crashed(l []opsCrashed) {
	c := b.c
	slices.SortStableFunc(l, func(a, z opsCrashed) int { return z.c.RestartCount - a.c.RestartCount })
	x := l[0]
	p, o := x.p, b.obj(x.p)
	y := b.w.why(p.uid)
	var pods []*whyPod
	var ends []opsCite
	restarts, now := 0, false
	d := b.draft("crash-loop", "critical", o, "")
	for _, z := range l {
		pods = append(pods, z.p)
		zo := b.obj(z.p)
		at := opsContPath(z.c)
		if z.t != nil {
			st := ".lastState"
			if z.c.State.Terminated != nil {
				st = ".state"
			}
			ends = append(ends, opsAtTime(c.Cite(zo, at+st+".terminated.exitCode", fmt.Sprintf("container %s of %s ended with exit code %d: %s", z.c.Name, z.p.name, z.t.ExitCode, k8sExitMeaning(z.t))), z.t.FinishedAt))
		}
		if z.c.RestartCount > 0 {
			ends = append(ends, c.Cite(zo, at+".restartCount", z.p.name+": "+strings.ToLower(whyRestarted(z.c.RestartCount))))
		}
		if z.c.State.Waiting != nil {
			ends = append(ends, c.Cite(zo, at+".state.waiting.reason", "it waits before the next try"))
		}
		restarts += z.c.RestartCount
		now = now || !z.c.Ready || z.c.RestartCount >= k8sRestartsMany && opsRecent(c, z.t)
		ms, how := b.crashSince(zo, z.c)
		d.since(ms, how)
	}
	d.Now = now
	who := opsNames(pods)
	probe := b.w.killedByProbe(p, x.c)
	code := ""
	if x.t != nil {
		code = fmt.Sprintf(" with exit code %d", x.t.ExitCode)
	}
	loop := fmt.Sprintf("Container %s of %s ends%s and is started again", x.c.Name, who, code)
	if p.st.Phase == "Failed" {
		loop = fmt.Sprintf("Container %s of %s ended%s", x.c.Name, who, code)
	}
	ended := ""
	if restarts > 0 {
		ended = whyRestarted(restarts) + "."
	}
	config := b.w.contRank(p, x.c) == rankConfig
	switch {
	case config:
		d.Rule = "container-refused"
		d.Title = who + " cannot start: " + strings.TrimSuffix(whyTail(y.Lead), ".")
		d.cause(strings.TrimSuffix(y.Lead, "."), "", o, c.Cite(o, opsContPath(x.c)+".state.waiting.message", "what the node says"))
		d.Clause = who + " cannot start, because " + strings.TrimSuffix(whyTail(y.Lead), ".")
	case probe != nil:
		d.Rule = "liveness-kill"
		name := whyTail(whyProbeName(probe.Message))
		d.Title = who + plural(len(pods), " is", " are") + " restarted because the " + name + " fails"
		out := whyProbeOutput(probe.Message)
		cites := []opsCite{c.CiteEvent(*probe, "what the probe got")}
		if e := b.newest(p, "Killing"); e != nil {
			cites = append(cites, c.CiteEvent(*e, "Kubernetes ends the container for it"))
		}
		d.cause("The "+name+" of container "+x.c.Name+" fails", whyCut(out, 300), o, cites...)
		if x.r != nil {
			d.follows("log-"+x.r.key, k8sUpper(x.r.say(x.m)), x.r.text, o, x.cite)
		}
		d.then("Kubernetes ends container "+x.c.Name+" and starts it again", ended, o, ends...)
		d.Clause = who + plural(len(pods), " is", " are") + " restarted again and again, because the " + name + " fails"
		d.alt("The program is only slow, and the probe too hasty", "The log goes on working up to the moment it is stopped.", opsKubectl(p.ns)+"logs "+p.name+" -c "+x.c.Name+" --previous | tail -30")
	case x.r != nil:
		d.Rule = "crash-" + x.r.key
		because := x.r.say(x.m)
		if rest, ok := strings.CutPrefix(because, "it "); ok && len(pods) > 1 {
			because = "they " + rest
		}
		d.Title = who + plural(len(pods), " fails", " fail") + " again and again: " + because
		if p.st.Phase == "Failed" {
			d.Title = who + " failed: " + because
		}
		d.Detail = x.r.text
		cites := []opsCite{x.cite}
		if x.r.key == "config" {
			cites = append(cites, b.configCites(p, x.m)...)
		}
		d.cause(k8sUpper(x.r.say(x.m)), x.r.text, o, cites...)
		d.follows("log-"+x.r.key, loop, ended+" The log gives the reason; that it is the reason for the exit is the reading.", o, ends...)
		d.Clause = who + plural(len(pods), " fails", " fail") + " again and again, because " + because
		if p.st.Phase == "Failed" {
			d.Clause = who + " failed, because " + because
		}
	default:
		d.Title = who + plural(len(pods), " keeps", " keep") + " failing" + code
		if !now {
			d.Title = who + plural(len(pods), " was", " were") + " restarted " + opsTimesWord(restarts)
		}
		d.Detail = y.Lead
		d.cause(loop, strings.TrimSpace(ended+" "+y.Lead), o, ends...)
		d.Clause = who + plural(len(pods), " keeps", " keep") + " failing" + code
		if !now {
			d.Clause = who + plural(len(pods), " was", " were") + " restarted " + opsTimesWord(restarts)
		}
	}
	if x.r == nil || probe != nil {
		if words := b.lastWords(p, x.c.Name, 4); len(words) > 0 {
			d.then("The end of its log", "Read as it is: none of the causes known here is in it.", o, words...)
			if x.r != nil {
				d.Steps[len(d.Steps)-1].Detail = ""
			}
		}
	}
	if x.c.RestartCount > 0 && x.c.State.Running != nil && !config {
		d.askPrevious(p, x.c.Name, "why the run before ended")
	}
	if now {
		d.logs = true
		d.upAll(pods)
	} else {
		s := b.setOf(p)
		d.role = s.role // not taken: what it is now is for the next rules
		d.Stake, d.Severity, d.Rank = opsStakeHygiene, "warning", "it runs again, and has for a while"
	}
	if x.r != nil && x.r.data {
		d.damaged = true
		d.Stake, d.Severity, d.Rank = opsStakeData, "critical", "the data of this member may be damaged"
	}
	b.crashNext(d, x, probe)
	d.Test = &opsTest{Kind: "pod-ready", Args: map[string]string{"ns": p.ns, "pod": p.name}}
	if x.c.State.Waiting != nil && x.c.State.Waiting.Reason != "" {
		d.Test = &opsTest{Kind: "pod-reason", Args: map[string]string{"ns": p.ns, "pod": p.name, "reason": x.c.State.Waiting.Reason, "container": x.c.Name}}
	}
	d.MakeIt = "crash-loop"
	d.done()
}

// configCites are the places a refused setting is written in: the custom resource and ConfigMaps.
func (b *opsBuild) configCites(p *whyPod, m []string) (out []opsCite) {
	name := ""
	for _, x := range m[1:] {
		name = orDefault(name, x)
	}
	if name = name[strings.LastIndex(name, ".")+1:]; name == "" {
		return nil
	}
	o := b.obj(p)
	l := append([]*opsObj{}, b.c.To(o, edgeUses)...)
	if cr := b.top(o); cr != nil {
		l = append([]*opsObj{cr}, l...)
	}
	norm := func(s string) string { return strings.ReplaceAll(strings.ToLower(s), "-", "_") }
	for _, x := range l {
		lines := b.c.Lines(x.File)
		for n := x.Line; n > 0 && n <= min(x.End, len(lines)); n++ {
			t := strings.TrimSpace(lines[n-1])
			if strings.Contains(norm(t), norm(name)) && !strings.HasPrefix(t, "{") {
				ct := b.c.CiteLine(x.File, n, t, "it is set in "+x.Kind+" "+x.Metadata.Name)
				ct.Obj = x.Ref()
				out = append(out, ct)
				break
			}
		}
	}
	return out
}

func (b *opsBuild) crashNext(d *opsDraft, x opsCrashed, probe *k8sEvent) {
	p, cr := x.p, b.top(b.obj(x.p))
	logs := opsKubectl(p.ns) + "logs " + p.name + " -c " + x.c.Name + " --previous | tail -50"
	key := ""
	if x.r != nil {
		key = x.r.key
	}
	edit := ""
	if cr != nil {
		edit = opsKubectl(cr.Metadata.Namespace) + "edit " + opsResource(cr) + " " + cr.Metadata.Name
	}
	switch key {
	case "config":
		d.Next = append(d.Next, opsNext{Title: "Take the setting out, or correct it", Text: strings.TrimSpace(b.owner(cr, p) + " The other members get it at their next restart, so do this before anything restarts them."), Cmd: edit, Doc: opsOpDoc(cr, "")})
		d.alt("The setting is right for another version", "The same name is in the documentation of the version it was written for.", opsKubectl(p.ns)+"get pod "+p.name+" -o jsonpath='{.spec.containers[*].image}'")
	case "version":
		d.setNext("Go back to the version the data was written with", "A downgrade is not undone by a restart. Put the image back that ran before, or restore a backup into the version you want.", cr, p, "", nil, edit)
		d.alt("The volume belongs to another cluster", "Its first files are older than this cluster.", opsKubectl(p.ns)+"get pvc")
	case "corrupt":
		d.next("Keep the volume as it is", "Do not delete the claim before another member or a backup is known to be good.", "")
		d.next("Fill the member again from a healthy one", "Only while another member is ready: delete this member's claim and pod, and it takes a whole copy.", opsKubectl(p.ns)+"get pods -l "+instLabel+"="+p.it.Metadata.Labels[instLabel])
		d.alt("The disk is at fault, not the database", "The node's kernel log has I/O errors at the same time.", "dmesg -T | grep -i 'i/o error'   # on "+p.spec.NodeName)
	case "locked":
		d.next("Find the other process first", "Another pod with the same volume, or the run before that has not ended.", opsKubectl(p.ns)+"get pods -o wide")
		d.alt("The lock is left of a server that was killed", "No other pod mounts the claim.", opsDescribe(p))
	case "tls":
		d.next("Look at the certificate it uses", "", opsKubectl(p.ns)+"get secret -o name | grep -i ssl")
		d.alt("The clock of the node is wrong", "A certificate that is \"not yet valid\" or ended long ago for one node only.", "date -u   # on "+p.spec.NodeName)
	case "login":
		d.next("Put the password back that the database has", "An operator changes a user's password when the Secret it reads is changed; a Secret made again with other values leaves the two apart.", opsKubectl(p.ns)+"get secrets")
		d.alt("The user does not exist in the database", "A login with the password of an administrator shows the users.", "")
	case "transfer":
		d.next("Read the donor's log", "It has the other half of the copy: the reason is often there.", opsKubectl(p.ns)+"get pods -l "+instLabel+"="+p.it.Metadata.Labels[instLabel])
		d.alt("The volume has no room for the copy", "The log of either end says \"No space left on device\".", opsKubectl(p.ns)+"get pvc")
	case "permission":
		d.next("See who owns the files", "", opsKubectl(p.ns)+"get pod "+p.name+" -o jsonpath='{.spec.securityContext}'")
		d.alt("The volume came back read-only after a disk error", "The node's kernel log says \"Remounting filesystem read-only\".", "dmesg -T | grep -i read-only   # on "+p.spec.NodeName)
	case "unreachable":
		d.next("Look at what it connects to", "If that is down for a reason of its own, start there.", opsKubectl(p.ns)+"get svc,endpointslices")
		d.alt("A network policy keeps them apart", "Another pod without the policy can connect.", "kubectl get networkpolicy -A")
	default:
		d.next("Read the log of the run that failed", "", logs)
		d.alt("It is stopped from outside", "Exit codes 137 and 143 are a stop by the node; the pod's events say who asked.", opsDescribe(p))
		if x.t != nil && x.t.ExitCode == 137 {
			d.alt("It was killed for memory", "Kubernetes then writes OOMKilled as the reason. It did not here, but a process inside the container can be killed without that.", "dmesg -T | grep -i 'out of memory'   # on "+p.spec.NodeName)
		}
		if x.t != nil && x.t.ExitCode == 0 {
			d.alt("The command is one that ends", "The container is meant to go on, and its command does its work and finishes.", opsKubectl(p.ns)+"get pod "+p.name+" -o jsonpath='{.spec.containers[*].command}'")
		}
	}
	if len(d.Alts) == 0 {
		d.alt("Something else in the log came first", "The first error of a run is the cause more often than the last.", logs)
	}
	if key != "" && probe == nil {
		d.next("Then see that it stays up", "Kubernetes waits up to five minutes between two tries.", opsKubectl(p.ns)+"get pod "+p.name+" -w")
	}
}

// ---------------------------------------------------------------- pods that do not go away

func (b *opsBuild) terminating() {
	c := b.c
	for _, o := range c.Objs {
		t := whyTime(o.Metadata.DeletionTimestamp)
		if t.IsZero() || c.At.Sub(t) < opsStuckAfter || o.Kind == "Namespace" && isSystemNamespace(o.Metadata.Name) {
			continue
		}
		if o.Kind != "Pod" && o.Kind != "PersistentVolumeClaim" && o.Kind != "Namespace" && len(k8sManagedGroups[k8sGroupOf(o.k3dRawItem)]) == 0 {
			continue
		}
		if b.took[k8sUID(o.k3dRawItem)] != nil {
			continue
		}
		y := b.w.why(k8sUID(o.k3dRawItem))
		d := b.draft("stuck-deleting", "warning", o, "")
		d.Title = o.Kind + " " + o.Metadata.Name + " does not finish deleting"
		d.Detail = y.Lead
		cites := []opsCite{opsAtTime(c.Cite(o, "metadata.deletionTimestamp", "it should have been gone by then"), o.Metadata.DeletionTimestamp)}
		if len(o.Metadata.Finalizers) > 0 {
			cites = append(cites, c.Cite(o, "metadata.finalizers", "what holds it: "+strings.Join(o.Metadata.Finalizers, ", ")))
		}
		d.cause(strings.TrimSuffix(y.Lead, "."), y.Body, o, cites...)
		d.since(t.UnixMilli(), "the end of the time it was given to stop")
		d.Stake, d.Rank = opsStakeHygiene, "it was asked to go and has not"
		if o.Kind == "Pod" {
			d.upAll([]*whyPod{b.w.podOf(o.k3dRawItem)})
		}
		d.role = orDefault(d.role, strings.ToLower(o.Kind))
		d.Clause = strings.ToLower(o.Kind) + " " + o.Metadata.Name + " has been waiting to be deleted since " + b.at(t.UnixMilli())
		d.alt("What it waits for is still at work", "A finalizer that deletes backups or volumes can take long, and its operator's log goes on.", opsKubectl(o.Metadata.Namespace)+"get "+opsResource(o)+" "+o.Metadata.Name+" -o yaml")
		for _, f := range y.Fixes {
			d.next("It would finish if "+f, "", "")
		}
		d.next("Do not take a finalizer off before you know what it does", "What it would have cleaned up stays behind.", opsKubectl(o.Metadata.Namespace)+"get "+opsResource(o)+" "+o.Metadata.Name+" -o jsonpath='{.metadata.finalizers}'")
		d.Test = &opsTest{Kind: "object-exists", Args: map[string]string{"kind": o.Kind, "ns": o.Metadata.Namespace, "name": o.Metadata.Name, "want": "absent"}}
		d.done()
	}
}

// ---------------------------------------------------------------- running, not ready

var (
	opsUpRe   = regexp.MustCompile(`Synchronized with group, ready for connections|ready for connections\. (?:Version|Bind)|This server is working as (?:primary|secondary) member|was declared online within the replication group|database system is ready to accept (?:read-only )?connections`)
	opsDownRe = regexp.MustCompile(`(?i)Received SHUTDOWN|Shutdown complete|Normal shutdown|received fast shutdown request|database system is shut down|Received signal|non-primary|SYNCED -> (?:DONOR|OPEN|CLOSED)|Plugin group_replication reported: 'Member was expelled`)
)

// serves says whether the database of a pod answers although Kubernetes does not call the pod ready.
func (b *opsBuild) serves(p *whyPod) (say string, cites []opsCite) {
	c := b.c
	o := b.obj(p)
	if v := c.DBView(c.ClusterOf(o.Ref())); v != nil {
		for _, m := range v.Members {
			if (m.Name == p.name || m.Obj != nil && m.Obj.Name == p.name) && m.Tone == "good" && len(m.Cites) > 0 {
				return "it is " + m.State, m.Cites
			}
		}
	}
	db, ok := k8sDBPodOf(p.it)
	if !ok || db.kind == "proxy" {
		return "", nil
	}
	if cr := b.top(o); cr != nil && db.kind == "mongo" {
		at := "status.replsets." + db.set + ".members." + p.name + ".stateStr"
		if s := cr.Str(at); s == "PRIMARY" || s == "SECONDARY" {
			return "its replica set counts it as " + s, []opsCite{c.Cite(cr, at, "the replica set's own word for "+p.name)}
		}
	}
	for file, data := range c.Files {
		if db.kind == "pg" && strings.HasPrefix(file, p.ns+"/") && strings.HasSuffix(file, "/patronictl-list.log") {
			for _, r := range k8sPatroniList(data) {
				if r.member == p.name && (r.state == "running" || r.state == "streaming") {
					return "Patroni calls it " + r.state, []opsCite{c.CiteText(file, "| "+p.name, "Patroni's list of the cluster")}
				}
			}
		}
	}
	for _, t := range b.logFiles(p, map[string]string{"pxc": "pxc", "mysql": "mysql", "pg": "database"}[db.kind]) {
		l := c.Text(t.File)
		for n := l.Len() - 1; n >= 0; n-- {
			if opsDownRe.MatchString(l.Raw(n)) {
				return "", nil
			}
			if m := opsUpRe.FindString(l.Raw(n)); m != "" {
				return "its log says that it takes connections", []opsCite{c.CiteLine(t.File, n+1, m, "the server says it is up")}
			}
		}
	}
	return "", nil
}

// unready: a container runs past the time its probes allow for a start and is not ready. Where the
// database says that it serves, the probe is what fails. Must not fire inside the time of a start.
func (b *opsBuild) unready() {
	c := b.c
	for _, p := range b.freePods() {
		if !opsLive(p) || p.ready() || p.spec.NodeName == "" || b.ofBackup(p) {
			continue
		}
		var x *whyContSt
		for i := range p.conts {
			if y := p.conts[i]; b.w.contRank(p, y) == rankUnready {
				x = &p.conts[i]
				break
			}
		}
		if x == nil {
			continue
		}
		probe, kind := x.spec.ReadinessProbe, "Readiness"
		if x.spec.StartupProbe != nil && x.Started != nil && !*x.Started {
			probe, kind = x.spec.StartupProbe, "Startup"
		}
		ran, _ := b.w.since(x.State.Running.StartedAt)
		if s := b.membersOf(p); s != nil && (b.comingUp(s) || b.firstStart(s)) {
			continue // a proxy asks the database, which was away a moment ago: see starting
		}
		if probe != nil && ran <= probe.window()+time.Minute {
			continue
		}
		o := b.obj(p)
		y := b.w.why(p.uid)
		name := strings.ToLower(kind) + " probe"
		cd, _ := whyCondition(p.conds, "Ready")
		cites := []opsCite{opsAtTime(c.Cite(o, "status.conditions[type=Ready].status", "Kubernetes does not call it ready"), cd.At)}
		var fail *k8sEvent
		for _, e := range b.events(o) {
			if e.Reason == "Unhealthy" && strings.HasPrefix(e.Message, kind) && !whyTime(e.Last).Before(whyTime(x.State.Running.StartedAt)) {
				fail = &e
				cites = append(cites, c.CiteEvent(e, "what the probe got"))
				break
			}
		}
		if probe != nil {
			cites = append(cites, c.Cite(o, "spec.containers[name="+x.Name+"]."+strings.ToLower(kind)+"Probe", "what the probe does: "+whyCut(probe.what(), 120)))
		}
		out := ""
		if fail != nil {
			out = whyCut(whyProbeOutput(fail.Message), 200)
		}
		serving, proof := b.serves(p)
		rule := "not-ready"
		if serving != "" {
			rule = "probe-not-database"
		}
		d := b.draft(rule, "critical", o, "")
		d.since(opsMS(cd.At), "when the pod's Ready condition changed")
		if serving != "" {
			d.Title = p.name + " serves, but its " + name + " fails"
			d.Detail = "The database says that " + serving + ". Kubernetes keeps clients away from it all the same."
			d.cause("The "+name+" of container "+x.Name+" fails", out, o, cites...)
			d.follows("probe-not-database", "The probe fails, not the database: "+serving, "Both are recorded; that the probe is at fault is the reading.", o, proof...)
			d.alt("The database went away a moment ago", "Its own state is older than the last failed probe.", opsKubectl(p.ns)+"logs "+p.name+" -c "+x.Name+" --tail=30")
			d.alt("The probe's user cannot log in", "The probe's output says \"Access denied\".", opsDescribe(p))
			d.Clause = p.name + " answers, but Kubernetes sends no client to it, because its " + name + " fails"
		} else {
			d.Title = strings.TrimSuffix(strings.Replace(y.Lead, "Container "+x.Name, p.name, 1), ".")
			d.Detail = y.Lead
			d.cause(strings.TrimSuffix(y.Lead, "."), out, o, cites...)
			if w := b.lastWords(p, x.Name, 3); len(w) > 0 {
				d.then("The end of its log", "", o, w...)
			}
			d.alt("The database is up and only the probe fails", "The database answers from inside the container.", opsKubectl(p.ns)+"logs "+p.name+" -c "+x.Name+" --tail=50")
			d.alt("It is still busy with a start: recovery, or a copy of the data", "Its log goes on, with progress in it.", opsKubectl(p.ns)+"logs "+p.name+" -c "+x.Name+" -f")
			d.Clause = p.name + " runs but is not ready"
			if out != "" {
				d.Clause += ", because its " + name + " fails"
			}
		}
		d.logs = true
		d.upAll([]*whyPod{p})
		d.next("Run the probe by hand", "Its output says more than the event, which is cut.", opsProbeCmd(p, x.Name, probe))
		if serving == "" {
			d.next("Read the log since the container started", "", opsKubectl(p.ns)+"logs "+p.name+" -c "+x.Name)
		}
		d.Test = &opsTest{Kind: "pod-ready", Args: map[string]string{"ns": p.ns, "pod": p.name}}
		d.done()
	}
}

func opsProbeCmd(p *whyPod, cont string, probe *whyProbe) string {
	if probe != nil && probe.Exec != nil && len(probe.Exec.Command) > 0 && !strings.HasPrefix(probe.what(), "It runs a shell") {
		var a []string
		for _, s := range probe.Exec.Command {
			if strings.ContainsAny(s, " '\"$|;&<>\n") {
				s = opsShellQuote(s)
			}
			a = append(a, s)
		}
		return opsKubectl(p.ns) + "exec " + p.name + " -c " + cont + " -- " + k8sMaskText(strings.Join(a, " "))
	}
	return opsDescribe(p)
}

// starting: pods that have not had the time to start. It is said, so that nobody reads a cluster
// that is coming up as one that is down, and it is a warning at most. A pod that has been creating for
// longer than ten minutes is not starting any more.
func (b *opsBuild) starting() {
	c := b.c
	var l []*whyPod
	slow := map[string]bool{}
	for _, p := range b.freePods() {
		if !opsLive(p) || p.ready() || isSystemNamespace(p.ns) || b.ofBackup(p) {
			continue
		}
		at := whyTime(b.w.podScheduledAt(p))
		if p.st.StartTime != "" && at.IsZero() {
			at = whyTime(p.st.StartTime)
		}
		slow[p.uid] = !at.IsZero() && c.At.Sub(at) > 10*time.Minute
		l = append(l, p)
	}
	keys, by := opsGrouped(l, func(p *whyPod) string {
		return orDefault(c.ClusterOf(b.obj(p).Ref()), p.ns) + "|" + fmt.Sprint(slow[p.uid])
	})
	for _, k := range keys {
		pods := by[k]
		p := pods[0]
		for _, q := range pods { // a member before a proxy that waits for it
			if s := b.setOf(q); s.members() && !b.setOf(p).members() {
				p = q
			}
		}
		o := b.obj(p)
		y := b.w.why(p.uid)
		late := slow[p.uid]
		rule := "starting"
		if late {
			rule = "slow-start"
		}
		d := b.draft(rule, "warning", o, "")
		var cites []opsCite
		for _, q := range pods[:min(4, len(pods))] {
			cites = append(cites, opsAtTime(c.Cite(b.obj(q), "status.phase", "pod "+q.name+" is "+q.st.Phase), b.w.podScheduledAt(q)))
			d.since(opsMS(b.w.podScheduledAt(q)), "when the pod came to its node")
		}
		d.Title = opsNames(pods) + plural(len(pods), " was", " were") + " still starting at the capture"
		if late {
			d.Title = opsNames(pods) + plural(len(pods), " has", " have") + " not started"
		}
		d.Detail = y.Lead
		d.cause(strings.TrimSuffix(strings.Replace(y.Lead, "It ", p.name+" ", 1), "."), y.Body, o, cites...)
		d.logs = true
		d.upAll(pods)
		if s := b.setOf(p); s.ready > 0 && s.members() && !late {
			d.Detail = "The other " + fmt.Sprint(s.ready) + " are ready: this is how a restart one by one looks."
		}
		for _, f := range b.finds {
			if f.Group == "collector" && f.key == "starting" {
				d.keys[f.ID] = true
			}
		}
		cr := b.setOf(p).cr
		made, young := b.young(cr, b.setOf(p).pods)
		if !late {
			d.Severity = "warning"
			d.Rank = "it had been starting for less than ten minutes: " + d.Rank
			if young {
				d.Severity, d.Stake = "note", opsStakeHygiene
				d.Title = cr.Metadata.Name + " was still starting for the first time at the capture"
				d.Detail = "It was made at " + b.at(made) + ", and none of its members had been ready yet."
				d.Rank = "it was " + whyDur(b.c.At.Sub(time.UnixMilli(made))) + " old and had served nobody yet"
			}
			d.alt("It is stuck, and only looks young", "The same pod, not ready, a few minutes later.", opsKubectl(p.ns)+"get pods")
			d.next("Look again, or take another capture", "Nothing here is wrong yet.", opsKubectl(p.ns)+"get pods -w")
		} else {
			d.alt("The image is large, or the line to its registry slow", "The newest event of the pod is \"Pulling\".", opsDescribe(p))
			for _, f := range y.Fixes {
				d.next("It would go on if "+f, "", "")
			}
			d.next("Read the pod's events", "", opsDescribe(p))
		}
		d.Clause = opsNames(pods) + plural(len(pods), " was", " were") + " still starting when the capture was taken"
		if young && !late {
			d.Clause = cr.Metadata.Name + " was still starting for the first time when the capture was taken"
		}
		if s := b.setOf(p); s.members() && b.comingUp(s) && !young {
			b.comesBack(d, s)
		}
		if late {
			d.Clause = opsNames(pods) + plural(len(pods), " has", " have") + " not started" + b.sinceWords(d.Since)
		}
		d.Test = &opsTest{Kind: "pod-ready", Args: map[string]string{"ns": p.ns, "pod": p.name}}
		d.done()
	}
}
