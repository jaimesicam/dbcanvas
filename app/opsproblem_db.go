package main

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// opsproblem_db.go: causes that are found at the cluster: a resource paused, quorum, certificates,
// disks, half a rollout, the operator itself. Backups are in opsproblem_backup.go.

// ---------------------------------------------------------------- paused, and an operator that is off

// paused: the custom resource asks for the cluster to be down. Nothing else is wrong then, so this is
// the first rule: its pods are not there on purpose.
func (b *opsBuild) paused() {
	c := b.c
	for _, o := range c.Objs {
		if !k8sIsDatabaseKind(o.Kind) || len(k8sManagedGroups[k8sGroupOf(o.k3dRawItem)]) == 0 || b.top(o) != nil {
			continue
		}
		field := ""
		for _, f := range []string{"spec.pause", "spec.paused", "spec.shutdown"} {
			if c.ByRef(o.Ref()).Str(f) == "true" {
				field = f
			}
		}
		hib := o.Metadata.Annotations["cnpg.io/hibernation"] == "on"
		if field == "" && !hib {
			continue
		}
		// Crunchy's spec.paused stops the operator from working on the cluster; the database goes on.
		only := strings.EqualFold(o.Kind, "PostgresCluster") && field == "spec.paused"
		d := b.draft("paused", "warning", o, "cluster")
		at := orDefault(field, "metadata.annotations")
		cite := c.Cite(o, at, "the custom resource asks for it")
		d.Title = o.Metadata.Name + " is paused on purpose"
		d.cause("The custom resource asks for a pause", "", o, cite)
		if at, word := opsStatePath(o); word != "" {
			d.then(o.Kind+" "+o.Metadata.Name+" is "+opsStateSaid(word), "", o, c.Cite(o, at, "its state is "+word))
		}
		var works []*opsObj
		for _, w := range c.Kind("StatefulSet", "Deployment") {
			if b.top(w) == o && whyReplicas(w.k3dRawItem).want == 0 {
				works = append(works, w)
				d.touch(w)
			}
		}
		if len(works) > 0 {
			d.then(fmt.Sprintf("%s %s scaled to 0", whyList(whyNames(opsItems(works)), 4), plural(len(works), "is", "are")), "", works[0], c.Cite(works[0], "spec.replicas", "no pod is asked for"))
		}
		d.comps = map[string]bool{"pxc": true, "haproxy": true, "proxysql": true, "mysql": true, "orchestrator": true, "router": true, "mongos": true, "configsvr": true, "postgresql": true, "pgbouncer": true}
		for _, rs := range opsList(o.Get("spec.replsets")) {
			d.comps[opsText1(rs["name"])] = true
		}
		d.words = []string{"paused"}
		d.Stake, d.Rank = opsStakeDown, "the database is off, because somebody asked for that"
		if only {
			d.Title = "The operator leaves " + o.Metadata.Name + " alone on purpose"
			d.Stake, d.Rank = opsStakeHygiene, "the database goes on; no change to it is carried out"
		}
		d.Clause = o.Metadata.Name + " is paused in its custom resource"
		d.alt("Nobody meant it", "A pause that was forgotten after maintenance looks the same: ask who set it.", opsKubectl(o.Metadata.Namespace)+"get "+opsResource(o)+" "+o.Metadata.Name+" -o yaml --show-managed-fields | grep -B30 'f:"+strings.TrimPrefix(orDefault(field, "hibernation"), "spec.")+"'")
		if field != "" {
			d.Next = append(d.Next, opsNext{Title: "Start it again", Text: "The data stays on its volumes while it is paused.", Cmd: opsPatch(o, field, false), Doc: opsOpDoc(o, "")})
			d.Test = &opsTest{Kind: "cr-field", Args: map[string]string{"kind": o.Kind, "ns": o.Metadata.Namespace, "name": o.Metadata.Name, "path": field, "bad": "true"}}
		} else {
			d.next("Start it again", "The data stays on its volumes while it hibernates.", opsKubectl(o.Metadata.Namespace)+"annotate "+opsResource(o)+" "+o.Metadata.Name+" cnpg.io/hibernation-")
			d.Test = &opsTest{Kind: "cr-state", Args: map[string]string{"kind": o.Kind, "ns": o.Metadata.Namespace, "name": o.Metadata.Name}}
		}
		if !only {
			for _, x := range c.Kind("Pod") {
				if p := b.w.podOf(x.k3dRawItem); b.top(x) == o && !p.ready() && opsLive(p) {
					d.pods = append(d.pods, p)
					d.touch(x)
				}
			}
		}
		d.done()
	}
}

func opsItems(l []*opsObj) (out []*k3dRawItem) {
	for _, o := range l {
		out = append(out, o.k3dRawItem)
	}
	return out
}

// operatorOff: the Deployment of an operator that has custom resources to look after is scaled to 0.
// An operator that wants to run and cannot has its pod's reason.
func (b *opsBuild) operatorOff() {
	c := b.c
	for _, o := range c.Kind("Deployment") {
		if whyReplicas(o.k3dRawItem).want > 0 {
			continue
		}
		var names []string
		var refs []opsRef
		for _, x := range c.To(o, edgeManages) {
			if k8sIsDatabaseKind(x.Kind) {
				names = append(names, x.Metadata.Name)
				refs = append(refs, *x.Ref())
			}
		}
		if len(names) == 0 {
			continue
		}
		d := b.draft("operator-off", "critical", o, "operator")
		d.Objs = append(d.Objs, refs...)
		if len(refs) == 1 {
			d.Cluster = c.ClusterOf(&refs[0])
		}
		d.Title = "The operator " + o.Metadata.Name + " is scaled to 0"
		cites := []opsCite{c.Cite(o, "spec.replicas", "no pod is asked for")}
		for _, e := range c.Events(o) { // newest first
			if e.Reason == "ScalingReplicaSet" && strings.Contains(e.Message, " to 0") {
				cites = append(cites, c.CiteEvent(e, "when it was scaled down"))
				d.since(opsMS(e.Last), "the event of the scaling")
				break
			}
		}
		d.cause(d.Title, "", o, cites...)
		d.follows("operator-down", "Nobody looks after "+whyList(names, 4), "The databases go on, but no change is carried out, no member is repaired and no backup is started.", o)
		d.Stake, d.Rank = opsStakeRedundancy, "while the operator is down nothing is repaired, changed or backed up"
		d.Clause = "the operator is scaled to 0" + b.sinceWords(d.Since) + ", so nobody looks after " + whyList(names, 4)
		d.alt("Somebody stopped it for maintenance", "Ask before you start it: it then carries out every change made since.", "")
		d.next("Start the operator again", "", opsKubectl(o.Metadata.Namespace)+"scale deployment "+o.Metadata.Name+" --replicas=1")
		d.Test = &opsTest{Kind: "cr-field", Args: map[string]string{"kind": "Deployment", "ns": o.Metadata.Namespace, "name": o.Metadata.Name, "path": "spec.replicas", "bad": "0"}}
		d.done()
	}
}

// ---------------------------------------------------------------- a disk that is full

var opsFullRe = regexp.MustCompile(`(?i)no space left on device|disk is full|disk full|\berrno: 28\b|Operating system error number 28|OS errno 28`)

// fullDisk: a member that does not run says in the end of its log that its disk is full. Must not
// fire for a member that is well, whatever its log said last week.
func (b *opsBuild) fullDisk() {
	c := b.c
	type full struct {
		p    *whyPod
		cont string
		cite opsCite
	}
	var l []full
	for _, p := range b.freePods() {
		if p.ready() || p.st.Phase == "Succeeded" || p.spec.NodeName == "" || b.ofBackup(p) {
			continue
		}
	pod:
		for _, x := range p.conts {
			if x.init && x.State.Terminated != nil && x.State.Terminated.ExitCode == 0 {
				continue
			}
			for _, t := range b.logFiles(p, x.Name) {
				lines := c.Text(t.File)
				for n := lines.Len() - 1; n >= max(0, lines.Len()-150); n-- {
					if m := opsFullRe.FindString(lines.At(n)); m != "" {
						l = append(l, full{p, x.Name, c.CiteLine(t.File, n+1, m, p.name+": the disk is full, says container "+x.Name)})
						break pod
					}
				}
			}
		}
	}
	keys, by := opsGrouped(l, func(x full) string { return x.p.ns + "|" + b.setOf(x.p).label })
	for _, k := range keys {
		g := by[k]
		p, o := g[0].p, b.obj(g[0].p)
		var pods []*whyPod
		var cites []opsCite
		for _, x := range g {
			pods, cites = append(pods, x.p), append(cites, x.cite)
		}
		d := b.draft("disk-full", "critical", o, "")
		cr := b.top(o)
		part := b.partOf(cr, p)
		size, claim := "", (*opsObj)(nil)
		for _, cl := range c.To(o, edgeMounts) {
			claim, size = cl, orDefault(cl.Str("status.capacity.storage"), cl.Str("spec.resources.requests.storage"))
			cites = append(cites, c.Cite(cl, "status.capacity.storage", "claim "+cl.Metadata.Name+" is "+size))
			d.touch(cl)
		}
		d.Title = "The disk of " + opsNames(pods) + " is full"
		d.cause(d.Title, "", o, cites...)
		var ends []opsCite
		for _, q := range pods {
			ends = append(ends, opsWaitCite(c, b.obj(q), q))
			for _, x := range q.conts {
				if x.Name == g[0].cont {
					d.since(b.crashSince(b.obj(q), x))
				}
			}
		}
		d.follows("disk-full", opsNames(pods)+plural(len(pods), " does not run", " do not run"), "A server that cannot write stops, and cannot start again before there is room.", o, ends...)
		d.logs = true
		for _, f := range b.finds {
			if f.Group == "log" && f.key == "disk-full" && f.Cluster == c.ClusterOf(o.Ref()) {
				d.keys[f.ID] = true
			}
		}
		d.upAll(pods)
		d.Clause = "the disk of " + opsNames(pods) + " is full, so " + plural(len(pods), "it does", "they do") + " not run"
		d.alt("Logs or a stopped copy fill it, not data", "The largest directories of the volume show it.", opsKubectl(p.ns)+"debug "+p.name+" -it --image=busybox --target="+g[0].cont+" -- du -xh /proc/1/root/ | sort -h | tail -20")
		d.alt("It is the node's disk, not the volume", "The node reports DiskPressure, or other pods on it say the same.", "kubectl describe node "+p.spec.NodeName)
		b.grow(d, cr, p, part, claim, size)
		d.Test = &opsTest{Kind: "pod-ready", Args: map[string]string{"ns": p.ns, "pod": p.name}}
		if claim != nil {
			d.Test = &opsTest{Kind: "disk-use", Args: map[string]string{"ns": p.ns, "claim": claim.Metadata.Name, "percent": "98"}}
		}
		d.MakeIt = "disk-full"
		d.done()
	}
}

// grow says how a volume is made larger with this operator, and whether its class can do that.
func (b *opsBuild) grow(d *opsDraft, cr *opsObj, p *whyPod, part string, claim *opsObj, size string) {
	c := b.c
	more := opsQtyText(max(whyQty("storage", size)*3/2, 1<<30))
	if claim != nil {
		if sc := c.Obj("StorageClass", "", claim.Str("spec.storageClassName")); sc != nil && sc.Str("allowVolumeExpansion") != "true" {
			d.next("Its storage class cannot make a volume larger", "Class "+sc.Metadata.Name+" does not allow it, so the way is a new member with a larger volume that takes a copy, or room made on this one.", "")
			d.follows("no-expansion", "Class "+sc.Metadata.Name+" does not let a volume grow", "", sc, c.Cite(sc, "allowVolumeExpansion", "expansion is not allowed"))
			return
		}
	}
	if cr == nil || part == "" {
		if claim != nil {
			d.next("Make the volume larger", "If its storage class allows it.", opsKubectl(p.ns)+"patch pvc "+claim.Metadata.Name+` -p '{"spec":{"resources":{"requests":{"storage":"`+more+`"}}}}'`)
		}
		return
	}
	field, text := "", ""
	switch strings.ToLower(cr.Kind) {
	case "perconaxtradbcluster", "perconaservermysql", "perconaservermongodb":
		field, text = part+".volumeSpec.persistentVolumeClaim.resources.requests.storage", "The operator only does this with volume expansion switched on in the custom resource (enableVolumeExpansion, or storageScaling in the newest versions)."
	case "perconapgcluster", "postgrescluster":
		field = part + ".dataVolumeClaimSpec.resources.requests.storage"
	case "cluster":
		field = "spec.storage.size"
	case "databasecluster":
		field = part + ".storage.size"
	}
	if field != "" {
		d.setNext("Make the volumes larger", text+" It has "+size+" now. A volume cannot be made smaller again.", cr, p, field, more, "")
	}
}

// ---------------------------------------------------------------- certificates

var opsTLSRe = regexp.MustCompile(`(?i)certificate has expired|certificate is expired or not yet valid|certificate expired|sslv3 alert certificate expired|tlsv1 alert (?:unknown ca|certificate)|x509: certificate`)

func (b *opsBuild) certRows(match func(r opsCertRow) bool) (keys []string, by map[string][]opsCertRow) {
	return opsGrouped(slices.DeleteFunc(slices.Clone(opsFindCerts(b.c)), func(r opsCertRow) bool { return r.NotAfter == 0 || !match(r) }),
		func(r opsCertRow) string { return orDefault(r.Cluster, r.NS) })
}

// renewal says what would renew a certificate, as far as the capture knows.
func (b *opsBuild) renewal(rows []opsCertRow) (say string, cites []opsCite, cert *opsObj) {
	for _, r := range rows {
		for _, o := range b.c.Kind("Certificate") {
			if o.Metadata.Namespace == r.NS && o.Str("spec.secretName") == r.Secret {
				return "cert-manager's Certificate " + o.Metadata.Name + " should renew it", []opsCite{b.c.Cite(o, "spec.secretName", "the Certificate that writes this Secret")}, o
			}
		}
	}
	if r := strings.TrimSuffix(rows[0].Renewal, "."); r != "" {
		return r, nil, nil
	}
	return "", nil, nil
}

func (b *opsBuild) certFindings(d *opsDraft, rows []opsCertRow) {
	for _, r := range rows {
		for _, f := range b.finds {
			if f.Group == "cert" && f.Obj != nil && f.Obj.NS == r.NS && f.Obj.Name == r.Secret && f.key == r.Entry {
				d.keys[f.ID] = true
			}
		}
	}
}

// expiredCerts: a certificate whose end lies before the capture. Members and proxies that are down are
// joined to it only when their own logs speak of a certificate: must not take a pod that is down for
// another reason.
func (b *opsBuild) expiredCerts() {
	c := b.c
	keys, by := b.certRows(func(r opsCertRow) bool { return r.NotAfter <= c.At.UnixMilli() })
	for _, k := range keys {
		rows := by[k]
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].NotAfter < rows[j].NotAfter })
		r := rows[0]
		d := b.draft("cert-expired", "critical", nil, "tls")
		d.Obj = &opsRef{Kind: "Secret", NS: r.NS, Name: r.Secret}
		d.Objs = append(d.Objs, *d.Obj)
		d.Cluster = r.Cluster
		var cites []opsCite
		var names []string
		for _, x := range rows {
			if x.Cite != nil {
				cites = append(cites, *x.Cite)
			}
			if n := x.Secret + "/" + x.Entry; !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
		b.certFindings(d, rows)
		d.Title = plural(len(names), "Certificate ", "Certificates ") + whyList(names, 3) + plural(len(names), " has", " have") + " expired"
		d.cause(d.Title, "Not valid after "+b.at(r.NotAfter)+".", nil, cites...).Obj = d.Obj
		d.since(r.NotAfter, "the end written in the certificate")
		var pods []*whyPod
		var said []opsCite
		for _, p := range b.freePods() {
			if p.ready() || p.ns != r.NS || !opsLive(p) || r.Cluster != "" && c.ClusterOf(b.obj(p).Ref()) != r.Cluster {
				continue
			}
			found := false
			for _, x := range p.conts {
				for _, t := range b.logFiles(p, x.Name) {
					l := c.Text(t.File)
					for n := l.Len() - 1; n >= max(0, l.Len()-200) && !found; n-- {
						if m := opsTLSRe.FindString(l.At(n)); m != "" {
							said, found = append(said, c.CiteLine(t.File, n+1, m, p.name+" says what is wrong")), true
						}
					}
				}
			}
			if found {
				pods = append(pods, p)
			}
		}
		if len(pods) > 0 {
			d.follows("cert-expired", opsNames(pods)+" cannot start or join the others", plural(len(pods), "Its log speaks", "Their logs speak")+" of the certificate.", b.obj(pods[0]), said...)
			d.logs, d.role = true, ""
			d.upAll(pods)
			d.role = "tls"
			d.Clause = "TLS expired at " + b.at(r.NotAfter) + ", and " + opsNames(pods) + " cannot start or join the others because of it"
		} else {
			d.Stake, d.Rank = opsStakeDeadline, "the end has passed: connections that are open go on, new ones that check it fail"
			d.risk("cert-expired", "The next member that restarts cannot join", "Open connections are not checked again; a new one is.")
			d.Clause = "TLS expired at " + b.at(r.NotAfter)
		}
		say, more, cert := b.renewal(rows)
		if say != "" {
			if len(more) > 0 {
				d.then(k8sUpper(say), "It has not, or not for this Secret.", cert, more...)
			} else {
				d.follows("cert-renewal", say, "", nil)
			}
		}
		b.certNext(d, rows, cert)
		d.alt("Nothing checks this certificate", "The clients connect without verifying, and the members use another Secret.", opsKubectl(r.NS)+"get pods -o yaml | grep secretName")
		d.MakeIt = "cert-expired"
		d.done()
	}
}

func (b *opsBuild) certNext(d *opsDraft, rows []opsCertRow, cert *opsObj) {
	r := rows[0]
	cr := (*opsObj)(nil)
	if cl := b.c.Cluster(r.Cluster); cl != nil {
		cr = b.c.ByRef(cl.Obj)
	}
	d.next("Save the Secret first", "", opsKubectl(r.NS)+"get secret "+r.Secret+" -o yaml > "+r.Secret+"-old.yaml")
	if cert != nil {
		d.next("Ask cert-manager why it did not renew it", "", opsKubectl(r.NS)+"describe certificate "+cert.Metadata.Name)
	} else {
		text := "Members read the certificate when they start, so this ends in a restart of each. All of them must trust the new one's issuer: replace the CA in one step and the members in the next."
		d.Next = append(d.Next, opsNext{Title: "Put a new certificate into the Secret", Text: text,
			Cmd: opsKubectl(r.NS) + "create secret generic " + r.Secret + " --from-file=ca.crt --from-file=tls.crt --from-file=tls.key --dry-run=client -o yaml | kubectl apply -f -", Doc: opsOpDoc(cr, "")})
	}
	d.Test = &opsTest{Kind: "certificate-days", Args: map[string]string{"ns": r.NS, "secret": r.Secret, "days": map[bool]string{true: "0", false: strconv.Itoa(opsCertSoon)}[r.Days < 0]}}
	if r.Entry != "" {
		d.Test.Args["entry"] = r.Entry
	}
}

// endingCerts: a certificate with 30 days or less to go. Must not fire above that.
func (b *opsBuild) endingCerts() {
	c := b.c
	keys, by := b.certRows(func(r opsCertRow) bool { return r.NotAfter > c.At.UnixMilli() && r.Days <= opsCertSoon })
	for _, k := range keys {
		rows := by[k]
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].NotAfter < rows[j].NotAfter })
		r := rows[0]
		d := b.draft("cert-ending", "warning", nil, "tls")
		d.Obj = &opsRef{Kind: "Secret", NS: r.NS, Name: r.Secret}
		d.Objs, d.Cluster = append(d.Objs, *d.Obj), r.Cluster
		var cites []opsCite
		var names []string
		for _, x := range rows {
			if x.Cite != nil {
				cites = append(cites, *x.Cite)
			}
			if n := x.Secret + "/" + x.Entry; !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
		b.certFindings(d, rows)
		days := fmt.Sprintf("in %d %s", r.Days, plural(r.Days, "day", "days"))
		if r.Days == 0 {
			days = "today"
		}
		d.Title = "TLS ends " + days + ": " + whyList(names, 3)
		say, more, cert := b.renewal(rows)
		d.cause(plural(len(names), "Certificate ", "Certificates ")+whyList(names, 3)+plural(len(names), " ends", " end")+" at "+b.at(r.NotAfter), "", nil, cites...).Obj = d.Obj
		d.Steps[0].At = 0
		if say != "" {
			d.Clause = "TLS expires " + days
			if len(more) > 0 {
				d.then(k8sUpper(say), "", cert, more...)
			} else {
				d.follows("cert-renewal", say, "", nil)
				if whyHas(say, "not renew", "Whoever made it", "a new one only when") {
					d.Clause += " with nothing set to renew it"
				}
			}
		} else {
			d.step(opsConsequence, opsMissing, "", "Nothing in the capture says who renews it", "There is no cert-manager Certificate for this Secret. The operator may renew it by itself, and may not: its documentation says which.", nil)
			d.Clause = "TLS expires " + days + " with nothing in the capture that renews it"
		}
		d.risk("cert-ending", "After that, a member that restarts cannot join, and clients that check the certificate are refused", "")
		d.Stake, d.Rank = opsStakeDeadline, "it works until "+b.at(r.NotAfter)
		d.alt("It is renewed in time by itself", "Something renewed it before: the certificate was made later than the cluster.", opsKubectl(r.NS)+"get secret "+r.Secret+` -o jsonpath='{.data.tls\.crt}' | base64 -d | openssl x509 -noout -dates -issuer`)
		b.certNext(d, rows, cert)
		if r.Days < 7 {
			d.Severity = "critical"
		}
		d.MakeIt = "cert-expired"
		d.done()
	}
}

// ---------------------------------------------------------------- Galera without a primary component

var (
	opsFullCrashRe = regexp.MustCompile(`FULL_PXC_CLUSTER_CRASH|full PXC cluster crash`)
	opsCrashNodeRe = regexp.MustCompile(`It is (\S+) node with sequence number \(seqno\): (-?\d+)`)
	opsNonPrimRe   = regexp.MustCompile(`(?i)non-Primary|failed to reach primary view|no nodes coming from prim view|WSREP has not yet prepared node for application use`)
	opsRecoverRe   = regexp.MustCompile(`Recovered position(?: from storage)?:? ?[0-9a-f-]{36}:(-?\d+)`)
	opsUnsafeRe    = regexp.MustCompile(`It may not be safe to bootstrap the cluster from this node`)
)

// galeraDown: no member of a PXC cluster is ready, none has a cause of its own, and the cluster says
// that it lost its primary component: the operator's full crash message, "non-Primary" at the end of a
// member's log, or grastate files of which none is safe to start from. Must not fire for a cluster
// that is starting for the first time, nor while one member serves, to Kubernetes or by the
// database's own word.
func (b *opsBuild) galeraDown() {
	c := b.c
	seen := map[string]bool{}
	for _, p := range b.freePods() {
		db, ok := k8sDBPodOf(p.it)
		if !ok || db.kind != "pxc" || seen[p.ns+"/"+db.cluster] {
			continue
		}
		seen[p.ns+"/"+db.cluster] = true
		s := b.setOf(p)
		free := slices.DeleteFunc(slices.Clone(s.pods), func(q *whyPod) bool { return b.took[q.uid] != nil })
		if s.want == 0 || len(free) < len(s.pods) || len(s.pods) < s.want {
			continue
		}
		// A member that waits after a full crash is READY to Kubernetes: the entrypoint makes the probes
		// pass so that the pod is left alone. Only the end of its log says that nothing serves.
		waits := 0
		for _, q := range s.pods {
			if b.crashWaits(q) {
				waits++
			}
		}
		if s.ready > 0 && waits < len(s.pods) {
			continue
		}
		if s.ready == 0 && s.cr != nil {
			if _, ok := b.young(s.cr, s.pods); ok {
				continue // it is being made: its members were never up to begin with
			}
		}
		if waits < len(s.pods) && b.dbLeads(c.ClusterOf(b.obj(p).Ref()), "") {
			continue // the database's own word: a member is in the primary component, and no newer one denies it
		}
		var cites []opsCite
		best, seqno := "", int64(-1)
		seq := map[string]int64{}
		for _, q := range s.pods {
			for _, t := range b.logFiles(q, "pxc") {
				l := c.Text(t.File)
				got := map[*regexp.Regexp]bool{}
				for n := l.Len() - 1; n >= max(0, l.Len()-4000); n-- {
					raw := l.Raw(n)                                                                    // numbers and fixed words are taken from it, and CiteLine quotes
					if m := opsCrashNodeRe.FindStringSubmatch(raw); m != nil && !got[opsCrashNodeRe] { // each member names itself
						got[opsCrashNodeRe] = true
						if v, err := strconv.ParseInt(m[2], 10, 64); err == nil && v > seq[q.name] {
							seq[q.name] = v
						}
						cites = append(cites, c.CiteLine(t.File, n+1, m[0], q.name+" stands at seqno "+m[2]))
					}
					if m := opsRecoverRe.FindStringSubmatch(raw); m != nil && !got[opsRecoverRe] {
						got[opsRecoverRe] = true
						if v, _ := strconv.ParseInt(m[1], 10, 64); v > seq[q.name] {
							seq[q.name] = v
						}
					}
					for _, re := range []*regexp.Regexp{opsFullCrashRe, opsUnsafeRe, opsNonPrimRe} {
						if m := re.FindString(raw); m != "" && !got[re] && n >= l.Len()-400 {
							got[re] = true
							cites = append(cites, c.CiteLine(t.File, n+1, m, q.name+": "+map[*regexp.Regexp]string{opsFullCrashRe: "every member has stopped", opsUnsafeRe: "it is not safe to start the cluster from it", opsNonPrimRe: "it has no primary component"}[re]))
						}
					}
				}
			}
		}
		cr := s.cr
		if cr != nil {
			for _, e := range c.Events(cr) {
				if e.Reason == "FullClusterCrashDetected" && c.At.Sub(whyTime(e.Last)) < 2*time.Hour {
					cites = append(cites, c.CiteEvent(e, "the operator saw that every member is down"))
					break
				}
			}
		}
		unsafe, saved := 0, 0
		for _, g := range c.M.Galera {
			if g.Namespace != p.ns || !slices.ContainsFunc(s.pods, func(q *whyPod) bool { return q.name == g.Pod }) {
				continue
			}
			saved++
			if g.SafeToBootstrap {
				best = orDefault(best, g.Pod)
			} else {
				unsafe++
			}
			if v, err := strconv.ParseInt(g.Seqno, 10, 64); err == nil && v > seq[g.Pod] {
				seq[g.Pod] = v
			}
			if len(cites) > 0 || unsafe == saved {
				cites = append(cites, opsGaleraCite(c, g, "safe_to_bootstrap:"))
			}
		}
		if len(cites) == 0 {
			continue
		}
		onlySaved := !slices.ContainsFunc(cites, func(x opsCite) bool { return !strings.HasSuffix(x.File, "grastate.dat") })
		if onlySaved && (unsafe < saved || saved < s.want) {
			continue // one of them can start by itself, or not all have been asked
		}
		b.galera(p, s, cr, cites, best, seqno, seq)
	}
}

// crashWaits says that a member's log ends with the message of a full crash: it waits to be told whether
// to start the cluster.
func (b *opsBuild) crashWaits(p *whyPod) bool {
	for _, t := range b.logFiles(p, "pxc") {
		if strings.HasSuffix(t.File, "logs.log") || strings.HasSuffix(t.File, "mysqld-error.log") {
			continue
		}
		l := b.c.Text(t.File)
		for n := l.Len() - 1; n >= max(0, l.Len()-200); n-- {
			switch raw := l.Raw(n); {
			case opsFullCrashRe.MatchString(raw) || strings.Contains(raw, "LAST_LINE:"):
				return true
			case opsUpRe.MatchString(raw) || strings.Contains(raw, "mysqld --wsrep_start_position") || strings.Contains(raw, "starting as process"):
				return false
			}
		}
	}
	return false
}

func (b *opsBuild) galera(p *whyPod, s *opsPodSet, cr *opsObj, cites []opsCite, best string, seqno int64, seq map[string]int64) {
	c := b.c
	o := orObj(cr, b.obj(p))
	d := b.draft("galera-down", "critical", o, "pxc")
	name := o.Metadata.Name
	d.Title = name + " has no primary component: every member is down"
	d.cause("Every member of "+name+" is down, and none may start the cluster by itself", "Galera starts from the member with the newest data. After all of them stopped without order, somebody has to say which one that is.", o, cites...)
	d.logs = true
	for _, f := range b.finds {
		if f.Group == "galera" && f.Cluster == c.ClusterOf(o.Ref()) || f.Group == "log" && f.Cluster == c.ClusterOf(o.Ref()) && slices.Contains([]string{"quorum", "bootstrap", "partition"}, f.key) {
			d.keys[f.ID] = true
		}
	}
	for _, q := range s.pods {
		if at := b.lastReady(q); at > 0 {
			d.since(at, "when the first of its members stopped being ready")
		}
	}
	if cr != nil && d.Since == 0 {
		if l := b.left(cr); l.At != "" {
			d.since(opsMS(l.At), "when the custom resource left ready")
		}
	}
	d.upAll(s.pods)
	if s.ready > 0 {
		var ready []opsCite
		for _, q := range s.pods {
			ready = append(ready, c.Cite(b.obj(q), "status.conditions[type=Ready].status", q.name+" is ready to Kubernetes"))
		}
		d.Detail = "Kubernetes calls the pods ready, and no member serves: each one waits to be told who starts the cluster."
		at := slices.IndexFunc(d.Steps, func(x opsStep) bool { return x.Role == opsConsequence })
		d.follows("ready-not-serving", "Kubernetes calls the pods ready all the same", "While a member waits, its probes are made to pass so that the pod is left alone. Ready says nothing here.", b.obj(s.pods[0]), ready...)
		if last := len(d.Steps) - 1; at >= 0 { // first of what follows
			x := d.Steps[last]
			d.Steps = slices.Insert(d.Steps[:last:last], at, x)
		}
		d.proxies(s)
		for _, f := range b.finds {
			if f.Group == "cr" && f.Obj != nil && f.Obj.UID == o.Ref().UID {
				d.keys[f.ID] = true
			}
		}
		if at, word := opsStatePath(o); cr != nil && !opsStateGood(word) && !slices.ContainsFunc(d.Steps, func(x opsStep) bool { return x.Obj != nil && x.Obj.Kind == o.Kind }) {
			d.then(o.Kind+" "+name+" is "+opsStateSaid(word), "", o, c.Cite(o, at, "its state is "+word))
		}
		d.Stake, d.Severity, d.Rank = opsStakeDown, "critical", "no member of "+name+" serves, although its pods are ready"
	}
	if best == "" { // the highest position that is known, when it is known for all of them
		tie, first := false, ""
		for _, n := range whySortedKeys(seq) {
			if seq[n] == seqno && seqno >= 0 {
				tie = true
			}
			if seq[n] > seqno {
				best, seqno, tie, first = n, seq[n], false, n
			}
		}
		if len(seq) < s.want {
			best = ""
		} else if tie {
			best = first
		}
	}
	d.Clause = "every member of " + name + " is down and Galera has no primary component" + b.sinceWords(d.Since)
	if v := c.DBView(c.ClusterOf(o.Ref())); v != nil && v.Recover != nil && v.Recover.Needed && len(v.Recover.Steps) > 0 {
		d.next("Start from "+orDefault(v.Recover.From, "the member with the newest data"), v.Recover.Why, "")
		d.Next = append(d.Next, v.Recover.Steps...)
	} else {
		auto := cr != nil && cr.Str("spec.pxc.autoRecovery") != "false"
		var ask []string
		for _, q := range s.pods {
			ask = append(ask, opsKubectl(q.ns)+"exec "+q.name+" -c pxc -- cat /var/lib/mysql/grastate.dat")
		}
		d.next("Find the member with the newest data", "It is the one with the highest seqno. A seqno of -1 says nothing: the operator's line \"It is … node with sequence number\" in the log of each pxc container has the recovered one.", strings.Join(ask, "\n"))
		if auto {
			d.next("Give the operator a moment", "autoRecovery is on: once every pxc pod runs and waits, the operator starts the cluster from the newest member itself. If the pods do not all come up, put that right first.", opsKubectl(p.ns)+"get pods -l "+compLabel+"=pxc")
		}
		text := "Starting from an older member loses what was committed after it, so be sure of the member."
		if best != "" {
			text = "In this capture that is " + best + fmt.Sprintf(" (seqno %d). ", seqno) + text
			if same := slices.DeleteFunc(whySortedKeys(seq), func(n string) bool { return seq[n] != seqno }); len(same) == s.want {
				text = fmt.Sprintf("In this capture all of them stand at seqno %d, so any will do.", seqno)
			}
		}
		d.Next = append(d.Next, opsNext{Title: "Start the cluster from it", Text: text, Cmd: opsKubectl(p.ns) + "exec " + orDefault(best, "THE-NEWEST-MEMBER") + " -c pxc -- sh -c 'kill -s USR1 1'", Doc: opsOpDoc(cr, "recovery")})
	}
	d.alt("The members run and only cannot reach each other", "Each one's log goes on with \"non-Primary\" and names the others as lost, and none has stopped.", opsKubectl(p.ns)+"logs "+p.name+" -c pxc --tail=50")
	if cr != nil && cr.Str("spec.pxc.autoRecovery") == "false" {
		d.step(opsCause, opsRecorded, "", "The operator is told not to start it by itself", "With autoRecovery off, it waits for a person.", cr, c.Cite(cr, "spec.pxc.autoRecovery", "automatic recovery is off"))
		slices.SortStableFunc(d.Steps, func(a, z opsStep) int { return opsStepOrder[a.Role] - opsStepOrder[z.Role] })
	}
	d.alt("They are still starting, one after the other", "The first one says that it bootstraps the cluster, and the others wait for it.", opsKubectl(p.ns)+"get pods -l "+compLabel+"=pxc -w")
	if best == "" {
		d.ask("each member's last committed position", "grastate.dat has -1 for a member that was killed", "which member to start from", strings.Join([]string{opsKubectl(p.ns) + "logs " + p.name + " -c pxc | grep -E 'seqno|Recovered position'"}, ""))
	}
	d.Test = &opsTest{Kind: "galera-primary", Args: map[string]string{"ns": p.ns, "cluster": name}}
	d.MakeIt = "galera-down"
	d.done()
}

var opsStepOrder = map[string]int{opsCause: 0, opsConsequence: 1, opsRisk: 2}

func orObj(a, b *opsObj) *opsObj {
	if a != nil {
		return a
	}
	return b
}

// lastReady is when a pod's Ready condition last changed, for one that is not ready.
func (b *opsBuild) lastReady(p *whyPod) int64 {
	if cd, ok := whyCondition(p.conds, "Ready"); ok && cd.Status != "True" {
		return opsMS(cd.At)
	}
	return 0
}

// ---------------------------------------------------------------- no primary, in the other engines

// noPrimary: members are ready and none of them is the primary: the replica set's own words in the
// custom resource, or Patroni's list. Must not fire while the capture has no word about roles, nor
// during a rolling restart where the pod that is away was the primary a moment ago.
func (b *opsBuild) noPrimary() {
	c := b.c
	for _, cr := range c.Kind("PerconaServerMongoDB") {
		sets, _ := cr.Get("status.replsets").(map[string]any)
		for _, rs := range whySortedKeys(sets) {
			at := "status.replsets." + rs + ".members"
			members, _ := cr.Get(at).(map[string]any)
			var cites []opsCite
			primary, up := "", 0
			var pod *whyPod
			for _, m := range whySortedKeys(members) {
				st := cr.Str(at + "." + m + ".stateStr")
				if st == "PRIMARY" {
					primary = m
				}
				if o := c.Obj("Pod", cr.Metadata.Namespace, m); o != nil && k8sPodReady(o.k3dRawItem) {
					up++
					pod = b.w.podOf(o.k3dRawItem)
				}
				cites = append(cites, c.Cite(cr, at+"."+m+".stateStr", m+" is "+st))
			}
			if primary != "" || len(cites) == 0 || up == 0 {
				continue
			}
			b.leaderless(cr, pod, "replica set "+rs, rs, cites, "")
		}
	}
	names := make([]string, 0, 4)
	for f := range c.Files {
		if strings.HasSuffix(f, "/patronictl-list.log") {
			names = append(names, f)
		}
	}
	sort.Strings(names)
	seen := map[string]bool{}
	for _, f := range names {
		rows := k8sPatroniList(c.Files[f])
		pt := strings.Split(f, "/")
		o := c.Obj("Pod", pt[0], pt[1])
		id := ""
		if o != nil {
			id = c.ClusterOf(o.Ref())
		}
		if len(rows) == 0 || o == nil || seen[id] {
			continue
		}
		seen[id] = true
		var cites []opsCite
		lead := false
		for _, r := range rows {
			lead = lead || strings.Contains(strings.ToLower(r.role), "leader")
			cites = append(cites, c.CiteText(f, "| "+r.member, r.member+" is "+strings.ToLower(r.role)+", "+r.state))
		}
		if cr := b.top(o); !lead && cr != nil {
			b.leaderless(cr, b.w.podOf(o.k3dRawItem), cr.Metadata.Name, "pg", cites, "")
		}
	}
}

// dbLeads: the Database tab has a member that serves as the primary, or as a part of Galera's primary
// component. Of a sharded cluster, group is the replica set.
func (b *opsBuild) dbLeads(cluster, group string) bool {
	v := b.c.DBView(cluster)
	return v != nil && slices.ContainsFunc(v.Members, func(m opsMember) bool {
		if group != "" && m.Group != "" && m.Group != group || m.Tone != "good" {
			return false
		}
		role := strings.ToLower(m.Role)
		return strings.HasPrefix(m.State, "Synced") || strings.Contains(role, "primary") || strings.Contains(role, "leader")
	})
}

// young: a cluster in its first minutes that was never ready. It is known by the custom resource's own
// times only, for a pod is as young after every restart; without them nothing is said.
func (b *opsBuild) young(cr *opsObj, pods []*whyPod) (made int64, ok bool) {
	if cr == nil {
		return 0, false
	}
	made = opsMS(cr.Metadata.CreationTimestamp)
	for _, cd := range whyConditions(cr.k3dRawItem) {
		if strings.EqualFold(cd.Type, "ready") && cd.Status == "True" {
			return 0, false
		}
		if at := opsMS(cd.At); at > 0 && (made == 0 || at < made) {
			made = at
		}
	}
	for _, p := range pods {
		if at := opsMS(b.w.podScheduledAt(p)); p.ready() || made > 0 && at > 0 && at < made-time.Minute.Milliseconds() {
			return 0, false // older than the oldest condition that is kept
		}
	}
	return made, made > 0 && b.c.At.Sub(time.UnixMilli(made)) < 10*time.Minute && b.left(cr).At == ""
}

// firstStart says whether a set's cluster is on its first way up: nobody has served yet, and nobody was meant to.
func (b *opsBuild) firstStart(s *opsPodSet) bool {
	_, ok := b.young(s.cr, s.pods)
	return ok
}

func (b *opsBuild) leaderless(cr *opsObj, p *whyPod, what, role string, cites []opsCite, more string) {
	group := ""
	if cr.Kind == "PerconaServerMongoDB" {
		group = role
	}
	if _, ok := b.young(cr, nil); ok || b.dbLeads(b.c.ClusterOf(cr.Ref()), group) {
		return
	}
	for _, q := range b.out { // the problem that keeps the members down has this as its consequence
		if d := b.of[q]; q.Stake == opsStakeDown && q.Cluster == b.c.ClusterOf(cr.Ref()) && d.role == role {
			d.follows("no-primary", k8sUpper(what)+" has no primary", "Nobody takes writes.", cr, cites...)
			return
		}
	}
	d := b.draft("no-primary", "critical", cr, role)
	d.Title = k8sUpper(what) + " has no primary: nobody takes writes"
	d.cause("No member of "+what+" is the primary", more, cr, cites...)
	d.logs = true
	d.keysOf("log", "mongo-no-primary", "pg-no-primary")
	d.Stake, d.Rank = opsStakeDown, "reads may go on, writes do not"
	d.Clause = what + " has no primary, so nobody takes writes"
	d.alt("An election was running at that moment", "It takes seconds: a member is the primary when you look again.", opsKubectl(p.ns)+"get "+opsResource(cr)+" "+cr.Metadata.Name)
	d.alt("The members cannot reach each other", "Each one's log names the others as unreachable.", opsKubectl(p.ns)+"logs "+p.name+" --all-containers --tail=50")
	d.next("See how many members the set needs", "A primary needs more than half of all voting members, those that are down included.", opsKubectl(p.ns)+"get pods -l "+instLabel+"="+p.it.Metadata.Labels[instLabel])
	d.Test = &opsTest{Kind: "db-primary", Args: map[string]string{"ns": cr.Metadata.Namespace, "cluster": cr.Metadata.Name}}
	d.done()
}

// keysOf marks findings of this cluster by group and key as explained.
func (d *opsDraft) keysOf(group string, keys ...string) {
	id := orDefault(d.Cluster, d.b.c.ClusterOf(d.Obj))
	for _, f := range d.b.finds {
		if f.Group == group && slices.Contains(keys, f.key) && (f.Cluster == id || f.Cluster == "") {
			d.keys[f.ID] = true
		}
	}
}

// ---------------------------------------------------------------- the two views that do not agree

func opsIsVersionRule(r string) bool { return whyHas(strings.ToLower(r), "version", "image") }

// updateStops is the problem of another member of the same set, which a rolling update has reached and
// waits for: the image that the custom resource asks for cannot be had, or the member does not come up.
func (b *opsBuild) updateStops(o *opsObj) *opsDraft {
	if o.Kind != "Pod" {
		return nil
	}
	if d := b.rolling[k8sUID(o.k3dRawItem)]; d != nil {
		return d
	}
	if b.took[k8sUID(o.k3dRawItem)] != nil {
		return nil
	}
	for _, q := range b.setOf(b.w.podOf(o.k3dRawItem)).pods {
		if d := b.took[q.uid]; d != nil && !q.ready() {
			return d
		}
	}
	return nil
}

// joined: a row of the Database tab where Kubernetes and the database do not agree, and that no other
// problem explains: ready but not synced, a disk nearly full, a version that is not the image's. Where
// the tab has no rows, a memory setting that does not fit its limit is still read here.
func (b *opsBuild) joined() {
	c := b.c
	type row struct {
		j       opsJoin
		cluster string
		f       *opsFinding
	}
	var l []row
	seen := map[string]bool{}
	behind := map[*opsDraft][]row{} // members a stopped rolling update has not reached
	for _, v := range c.DB() {
		for _, j := range v.Joins {
			if j.Tone != "bad" && j.Tone != "warn" {
				continue
			}
			if j.Obj != nil {
				if k := j.Rule + "|" + k8sRefKey(j.Obj.Kind, j.Obj.NS, j.Obj.Name); seen[k] {
					continue
				} else {
					seen[k] = true
				}
			}
			x := row{j: j, cluster: v.Cluster}
			for _, f := range b.finds {
				if f.Group == "db" && f.key == j.Rule && f.Obj != nil && j.Obj != nil && f.Obj.Name == j.Obj.Name {
					x.f = f
				}
			}
			if o := c.ByRef(j.Obj); o != nil {
				if d := b.updateStops(o); d != nil && opsIsVersionRule(j.Rule) {
					behind[d] = append(behind[d], x)
					continue
				}
				if d := b.took[k8sUID(o.k3dRawItem)]; d != nil {
					if x.f != nil { // the pod's cause is known: this is part of it
						d.Explains = append(d.Explains, x.f.ID)
					}
					continue
				}
			}
			l = append(l, x)
		}
	}
	for _, p := range b.out { // in the order of the problems
		g := behind[b.of[p]]
		if len(g) == 0 {
			continue
		}
		d := b.of[p]
		var on []*whyPod
		var cites []opsCite
		for _, x := range g {
			on = append(on, b.w.podOf(c.ByRef(x.j.Obj).k3dRawItem))
			cites = append(cites, x.j.Cites...)
			if x.f != nil {
				p.Explains = append(p.Explains, x.f.ID)
			}
		}
		say := "The rolling update stopped at " + opsNames(d.pods) + ": the operator updates one member at a time, and goes on only when the one before is ready."
		if p.Rule == "rolling-out" {
			say = "Their turn comes when the member before is ready."
		}
		d.follows("update-order", opsNames(on)+plural(len(on), " still runs", " still run")+" the version from before", say, b.obj(on[0]), cites...)
		slices.SortStableFunc(d.Steps, func(a, z opsStep) int { return opsStepOrder[a.Role] - opsStepOrder[z.Role] })
	}
	keys, by := opsGrouped(l, func(x row) string { return x.cluster + "|" + x.j.Rule })
	b.memorySettings()
	for _, k := range keys {
		g := by[k]
		j := g[0].j
		o := c.ByRef(j.Obj)
		rule := "db-" + j.Rule
		disk := whyHas(strings.ToLower(j.Rule), "disk", "size", "claim", "volume")
		memory := whyHas(strings.ToLower(j.Rule), "memory", "limit") && !strings.Contains(strings.ToLower(j.Rule), "cpu")
		if disk {
			rule = "disk-filling"
		}
		if memory { // the same setting that kills another member, or that is told already
			rule = "memory-setting"
			if i := slices.IndexFunc(b.out, func(p *opsProblem) bool {
				return b.oneCluster(p.Cluster, g[0].cluster) && slices.Contains([]string{"oom-setting", "oom", "memory-setting"}, p.Rule)
			}); i >= 0 {
				for _, x := range g {
					if x.f != nil {
						b.out[i].Explains = append(b.out[i].Explains, x.f.ID)
					}
				}
				continue
			}
		}
		d := b.draft(rule, map[string]string{"bad": "critical", "warn": "warning"}[j.Tone], o, "")
		d.Cluster = g[0].cluster
		var names []string
		var cites []opsCite
		for _, x := range g {
			if x.f != nil {
				d.keys[x.f.ID] = true
			}
			if x.j.Obj != nil {
				names = append(names, x.j.Obj.Name)
				d.touch(c.ByRef(x.j.Obj))
			}
			cites = append(cites, x.j.Cites...)
		}
		who := whyList(names, 3)
		d.Title = strings.TrimSuffix(j.Reading, ".")
		if who != "" && !strings.Contains(d.Title, names[0]) {
			d.Title = who + ": " + whyTail(d.Title)
		}
		reading := strings.TrimSuffix(j.Reading, ".")
		if opsIsVersionRule(j.Rule) && strings.Contains(j.Reading, "half-finished upgrade") {
			d.Title = who + plural(len(names), " still runs", " still run") + " the version from before: the upgrade is half finished"
			reading = plural(len(names), "This member still runs", "These members still run") + " the version from before: the upgrade is half finished"
		}
		d.cause("The database says: "+j.DB, "", o, cites...)
		d.step(opsConsequence, opsRecorded, "", "Kubernetes says: "+j.K8s, "", o, cites...)
		d.follows(j.Rule, reading, "", o, cites...)
		d.Stake, d.Rank = opsStakeRedundancy, "Kubernetes sends clients to a member that does not serve as it should"
		var p *whyPod
		if o != nil && o.Kind == "Pod" {
			p = b.w.podOf(o.k3dRawItem)
			d.role = b.setOf(p).role
		}
		d.Test = &opsTest{Kind: "db-member", Args: map[string]string{}}
		if p != nil {
			d.Test.Args = map[string]string{"ns": p.ns, "pod": p.name}
		}
		switch {
		case disk:
			d.Stake, d.Rank = opsStakeDeadline, "a server whose disk is full stops"
			d.Test = nil
			if p != nil {
				for _, cl := range c.To(o, edgeMounts) {
					d.Test = &opsTest{Kind: "disk-use", Args: map[string]string{"ns": p.ns, "claim": cl.Metadata.Name}}
					cr := b.top(o)
					b.grow(d, cr, p, b.partOf(cr, p), cl, orDefault(cl.Str("status.capacity.storage"), cl.Str("spec.resources.requests.storage")))
					break
				}
			}
			d.alt("Old logs or a stopped copy fill it, not data", "The largest directories of the volume show it.", "")
		case memory:
			d.Stake, d.Rank = opsStakeDeadline, "nothing was killed yet: that comes when the memory fills"
			d.alt("The memory never fills", "The data is smaller than the setting, so it is never used up.", "")
			d.next("Give the container more memory, or the database less", "Both are set in the custom resource. Half of the limit is a common start for the database.", "")
			if p != nil {
				d.Test = &opsTest{Kind: "pod-ready", Args: map[string]string{"ns": p.ns, "pod": p.name}}
			}
		case whyHas(strings.ToLower(j.Rule), "version", "image"):
			d.Stake, d.Severity, d.Rank = opsStakeHygiene, "warning", "the members do not run one version"
			d.alt("The pod was restarted after the summary was taken", "The two were read seconds apart: look again.", "")
			d.next("Finish the upgrade, or go back", "Members of two versions work together only for the time of an upgrade.", "")
		default:
			d.alt("It is catching up and will be there soon", "Its lag, or its state, is better when you look again.", "")
			if p != nil {
				d.next("Ask the database again", "", opsKubectl(p.ns)+"logs "+p.name+" --all-containers --tail=50")
			}
		}
		d.Clause = opsMid(d.Title)
		if strings.HasPrefix(d.Title, who) {
			d.Clause = d.Title
		}
		d.done()
	}
}

// memorySettings: a member that has not been killed, and whose setting is three quarters of its limit or
// more. Must not fire for one that has no limit.
func (b *opsBuild) memorySettings() {
	seen := map[string]bool{}
	done := map[string]bool{}
	for _, p := range b.out {
		done[p.Cluster] = done[p.Cluster] || p.Rule == "oom-setting"
	}
	for _, p := range b.freePods() {
		s := (*opsPodSet)(nil)
		if _, ok := k8sDBPodOf(p.it); ok && opsLive(p) {
			s = b.setOf(p)
		}
		if s == nil || !s.members() || seen[p.ns+s.label] || done[b.c.ClusterOf(b.obj(p).Ref())] {
			continue
		}
		for _, x := range p.conts {
			limit := whyQty("memory", x.spec.Resources.Limits["memory"])
			if !opsIsDBContainer(x.Name) || limit == 0 {
				continue
			}
			m := b.memory(p)
			if m == nil || float64(m.Bytes) < opsOOMShare*float64(limit) {
				continue
			}
			seen[p.ns+s.label] = true
			cr, part := s.cr, b.partOf(s.cr, p)
			d := b.draft("memory-setting", "warning", b.obj(p), s.role)
			d.Title = fmt.Sprintf("The %s of %s (%s) does not fit its limit (%s)", m.Word, s.label, whyBytes(m.Bytes), whyBytes(limit))
			d.cause("The "+m.Word+" is set to "+whyBytes(m.Bytes), m.Name, nil, m.Cites...)
			d.step(opsCause, opsRecorded, "", "The container may use "+whyBytes(limit), "", b.obj(p), b.limitCites(p, x, cr, part)...)
			d.risk("oom-setting", "A member is killed once it has filled its "+m.Word, "Nothing was killed yet in this capture.")
			d.Stake, d.Rank = opsStakeDeadline, "nothing was killed yet: that comes when the memory fills"
			d.Clause = "the " + m.Word + " of " + s.label + " (" + whyBytes(m.Bytes) + ") does not fit its container's limit (" + whyBytes(limit) + ")"
			b.killedNext(d, []opsKill{{p, x, nil}}, m, false, limit, cr, part)
			d.Alts = nil
			d.alt("The memory never fills", "The data is smaller than the setting.", opsKubectl(p.ns)+"top pod "+p.name+" --containers")
			d.done()
			break
		}
	}
}

// ---------------------------------------------------------------- rollouts and budgets

// halfRollouts: a rollout that has not reached every pod although no pod is down for a cause of its
// own, and a component whose pods run different images. Where a pod is down the rollout is part of that
// problem: must not fire then.
func (b *opsBuild) halfRollouts() {
	c := b.c
	for _, f := range b.finds {
		if f.Group != "rollout" || b.explained(f) {
			continue
		}
		o := c.ByRef(f.Obj)
		if o == nil {
			continue
		}
		r := whyReplicas(o.k3dRawItem)
		// The other members of the set are updated one after the other: this one waits for the one that is down.
		if under := b.w.podsUnder(k8sUID(o.k3dRawItem)); len(under) > 0 {
			waits := false
			for _, q := range b.setOf(under[0]).pods {
				if x := b.took[q.uid]; x != nil && !waits {
					waits = true
					x.follows("update-order", o.Kind+" "+o.Metadata.Name+" waits for its turn", "The operator updates one member at a time, and goes on only when the one before is ready.", o, f.Evidence...)
					slices.SortStableFunc(x.Steps, func(a, z opsStep) int { return opsStepOrder[a.Role] - opsStepOrder[z.Role] })
					x.Explains = append(x.Explains, f.ID)
				}
			}
			if waits {
				continue
			}
		}
		d := b.draft("rollout-half", "warning", o, opsStableName(o.Metadata.Name))
		d.Title = f.Title
		d.cause(f.Title, f.Detail, o, f.Evidence...)
		cr := b.top(o)
		why := ""
		if cr != nil {
			d.Objs = append(d.Objs, *cr.Ref())
			if s := cr.Str("spec.updateStrategy"); s == "OnDelete" || s == "Never" {
				why = s
				d.follows("update-by-hand", "The custom resource leaves the restart to a person", "With update strategy "+s+" the operator changes the StatefulSet and restarts no pod.", cr, c.Cite(cr, "spec.updateStrategy", "the update strategy is "+s))
			}
		}
		var old []*whyPod
		for _, p := range b.w.podsUnder(k8sUID(o.k3dRawItem)) {
			if r.update != "" && p.it.Metadata.Labels["controller-revision-hash"] != r.update {
				old = append(old, p)
			}
		}
		var blocked *opsObj
		for _, p := range b.w.podsUnder(k8sUID(o.k3dRawItem)) {
			for _, x := range c.From(b.obj(p), edgeSelects) {
				if n, ok := x.Num("status.disruptionsAllowed"); x.Kind == "PodDisruptionBudget" && ok && n == 0 {
					blocked = x
				}
			}
		}
		if blocked != nil {
			d.follows("budget-blocks", "Budget "+blocked.Metadata.Name+" lets no pod go", "What moves pods by eviction, a drain above all, waits for ever while the budget allows nothing.", blocked, c.Cite(blocked, "status.disruptionsAllowed", "no disruption is allowed"))
		}
		var img []opsCite
		for _, p := range old {
			img = append(img, c.Cite(b.obj(p), "metadata.labels.controller-revision-hash", p.name+" still runs the revision before"))
		}
		if len(old) > 0 {
			d.then(opsNames(old)+plural(len(old), " still runs", " still run")+" what was there before", "", b.obj(old[0]), img...)
		}
		d.Stake, d.Rank = opsStakeHygiene, "every pod serves; the change has not reached all of them"
		d.Clause = opsMid(f.Title)
		d.alt("It is under way", "One more pod has the new revision when you look again.", opsKubectl(o.Metadata.Namespace)+"rollout status "+strings.ToLower(o.Kind)+"/"+o.Metadata.Name)
		switch {
		case why != "" && len(old) > 0:
			d.next("Restart the pods that are left, the primary last", "One at a time, and only when the one before is ready.", opsKubectl(o.Metadata.Namespace)+"delete pod "+old[0].name)
		case blocked != nil:
			d.next("Look at the budget", "It allows nothing while a pod it counts is not healthy, or when it asks for all of them.", opsKubectl(o.Metadata.Namespace)+"describe pdb "+blocked.Metadata.Name)
		default:
			d.next("See what the operator waits for", "", opsKubectl(o.Metadata.Namespace)+"describe "+strings.ToLower(o.Kind)+" "+o.Metadata.Name)
		}
		d.Test = &opsTest{Kind: "rollout-stuck", Args: map[string]string{"kind": o.Kind, "ns": o.Metadata.Namespace, "name": o.Metadata.Name}}
		d.done()
	}
	b.mixedImages()
}

func (b *opsBuild) explained(f *opsFinding) bool {
	return slices.ContainsFunc(b.out, func(p *opsProblem) bool { return slices.Contains(p.Explains, f.ID) })
}

// mixedImages: ready members of one component run different images of the database. PostgreSQL's instance
// sets are compared with each other too.
func (b *opsBuild) mixedImages() {
	c := b.c
	seen := map[string]bool{}
	for _, o := range c.Kind("Pod") {
		p := b.w.podOf(o.k3dRawItem)
		if _, ok := k8sDBPodOf(p.it); !ok {
			continue
		}
		s := b.setOf(p)
		if !s.members() || seen[p.ns+s.label] {
			continue
		}
		seen[p.ns+s.label] = true
		by := map[string][]*whyPod{}
		var cites []opsCite
		taken := false
		for _, q := range s.pods {
			taken = taken || b.took[q.uid] != nil
			for _, x := range q.conts {
				if opsIsDBContainer(x.Name) && !x.init {
					if len(by[x.spec.Image]) == 0 {
						cites = append(cites, c.Cite(b.obj(q), "spec.containers[name="+x.Name+"].image", q.name+" runs "+x.spec.Image))
					}
					by[x.spec.Image] = append(by[x.spec.Image], q)
				}
			}
		}
		if len(by) < 2 || taken || slices.ContainsFunc(b.out, func(x *opsProblem) bool {
			return x.Rule == "rollout-half" && len(s.works) > 0 && x.Obj.Name == s.works[0].Metadata.Name
		}) {
			continue
		}
		images := whySortedKeys(by)
		d := b.draft("mixed-images", "warning", b.obj(p), s.role)
		d.Title = k8sUpper(s.label) + " run " + fmt.Sprint(len(images)) + " different images"
		d.cause(d.Title, whyList(images, 4), nil, cites...)
		for _, q := range s.pods {
			d.touch(b.obj(q))
		}
		d.Stake, d.Rank = opsStakeHygiene, "members of two versions work together only for the time of an upgrade"
		d.Clause = s.label + " run different images, as in the middle of an upgrade"
		d.alt("The upgrade is under way", "The operator restarts the members one at a time; the images are the same when it is done.", opsKubectl(p.ns)+"get pods -o custom-columns=NAME:.metadata.name,IMAGE:.spec.containers[*].image")
		d.next("Let the upgrade finish, or go back to one image", "The custom resource names the image that all of them should run.", opsKubectl(p.ns)+"get pods -o custom-columns=NAME:.metadata.name,IMAGE:.spec.containers[*].image")
		if len(s.works) > 0 {
			d.Test = &opsTest{Kind: "rollout-stuck", Args: map[string]string{"kind": s.works[0].Kind, "ns": p.ns, "name": s.works[0].Metadata.Name}}
		}
		d.done()
	}
}

// blockedDrain: a node is cordoned, and pods on it belong to a budget that allows nothing: the drain
// waits. A budget that never allows anything, with every pod healthy, is a problem of its own.
func (b *opsBuild) blockedDrain() {
	c := b.c
	for _, f := range b.finds {
		if f.Group != "budget" {
			continue
		}
		o := c.ByRef(f.Obj)
		var on []*whyPod
		var node *opsObj
		for _, x := range c.To(o, edgeSelects) {
			p := b.w.podOf(x.k3dRawItem)
			if n := b.w.nodeOf(p.spec.NodeName); n != nil && n.cordon {
				on, node = append(on, p), c.Obj("Node", "", n.name)
			}
		}
		if len(on) == 0 && f.key != "never" {
			continue
		}
		if i := slices.IndexFunc(b.out, func(p *opsProblem) bool { return slices.Contains(p.Explains, f.ID) }); i >= 0 {
			if len(on) == 0 {
				continue
			}
			x := b.of[b.out[i]] // the pod that is down is what the drain waits for
			x.follows("drain-waits", "A drain of node "+node.Metadata.Name+" waits for it", opsNames(on)+plural(len(on), " stays", " stay")+" until the budget allows a pod to go.", node, c.Cite(node, "spec.unschedulable", "it is cordoned"))
			slices.SortStableFunc(x.Steps, func(a, z opsStep) int { return opsStepOrder[a.Role] - opsStepOrder[z.Role] })
			for _, y := range b.finds {
				if y.Group == "node" && y.key == "cordoned" && y.Obj.Name == node.Metadata.Name && !slices.Contains(x.Explains, y.ID) {
					x.Explains = append(x.Explains, y.ID)
				}
			}
			continue
		}
		rule := "budget-never"
		if len(on) > 0 {
			rule = "drain-blocked"
		}
		d := b.draft(rule, "warning", o, opsStableName(o.Metadata.Name))
		d.Title = f.Title
		if len(on) > 0 {
			d.Title = "Node " + node.Metadata.Name + " cannot be drained: budget " + o.Metadata.Name + " keeps " + opsNames(on) + " on it"
		}
		d.cause("Budget "+o.Metadata.Name+" allows no pod to be taken away", f.Detail, o, f.Evidence...)
		if len(on) > 0 {
			d.then("Node "+node.Metadata.Name+" is cordoned and still has "+opsNames(on), "A drain asks for each pod to go and waits until the budget allows it.", node, c.Cite(node, "spec.unschedulable", "it is cordoned"), c.Cite(b.obj(on[0]), "spec.nodeName", on[0].name+" is on it"))
			for _, x := range b.finds {
				if x.Group == "node" && x.key == "cordoned" && x.Obj.Name == node.Metadata.Name {
					d.keys[x.ID] = true
				}
			}
		}
		d.Stake, d.Rank = opsStakeHygiene, "it holds up maintenance, not the database"
		d.Clause = opsMid(d.Title)
		d.alt("The budget is meant to hold the last members back", "A pod it counts is not healthy: the budget opens by itself when that is well again.", opsKubectl(o.Metadata.Namespace)+"get pdb "+o.Metadata.Name)
		if f.key == "never" {
			d.next("Allow one pod to go", "Where the operator writes the budget, set it in the custom resource (podDisruptionBudget.maxUnavailable: 1).", opsKubectl(o.Metadata.Namespace)+"get pdb "+o.Metadata.Name+" -o yaml")
		} else {
			d.next("Make the other pods healthy first", "Do not delete the budget: it keeps the last members from going.", opsKubectl(o.Metadata.Namespace)+"describe pdb "+o.Metadata.Name)
		}
		d.Test = &opsTest{Kind: "budget-disruptions", Args: map[string]string{"ns": o.Metadata.Namespace, "name": o.Metadata.Name}}
		d.done()
	}
}

// ---------------------------------------------------------------- the operator, and what is left

// opsOpKnown reads an operator's error in words.
var opsOpKnown = []struct {
	key  string
	re   *regexp.Regexp
	say  string
	next string
}{
	{"rbac", regexp.MustCompile(`is forbidden: User "[^"]*" cannot (\w+) resource "([^"]+)"`), "The operator lacks a permission", "Give its role the permission that the message names. Installing the role of exactly the operator's version is the sure way."},
	{"webhook", regexp.MustCompile(`failed (?:calling|to call) webhook "?([^":]+)`), "A webhook does not answer", "See whether the Service behind the webhook has a ready pod."},
	{"options", regexp.MustCompile(`(?i)wrong \w+ options|invalid (?:value|configuration)|validation failed|must be (?:set|specified|greater|less|odd)|is not allowed`), "The operator does not accept the custom resource", "Correct the field that the message names, in the custom resource."},
	{"version", regexp.MustCompile(`(?i)crVersion|version service|version-service|unsupported version`), "The operator does not accept a version", "The custom resource's crVersion and the images must be ones that this operator's release supports."},
	{"login", regexp.MustCompile(`Access denied for user|password authentication failed|auth(?:entication)? (?:error|failed)|AuthenticationFailed`), "The database refuses the operator's password", "The Secret that the operator reads and the password in the database differ. Put back the one the database has."},
	{"reach", regexp.MustCompile(`connection refused|no such host|i/o timeout|deadline exceeded|no route to host`), "The operator cannot reach something it needs", "The message names the address. A network policy, or a Service without a ready pod, are the usual reasons."},
}

// operatorFails: an error that the operator writes again and again up to the capture, about a cluster,
// that no other problem explains. Must not fire for a write conflict, nor for an error that has stopped.
func (b *opsBuild) operatorFails() {
	c := b.c
	left := slices.DeleteFunc(slices.Clone(b.finds), func(f *opsFinding) bool { return f.Group != "operator" || !f.live || b.explained(f) })
	keys, by := opsGrouped(left, func(f *opsFinding) string {
		return f.Obj.Kind + "/" + f.Obj.NS + "/" + f.Obj.Name + "|" + opsOpVaryRe.ReplaceAllString(whyCut(f.Detail, 80), "#")
	})
	for _, k := range keys {
		f := by[k][0]
		o := c.ByRef(f.Obj)
		if opsIsBackupKind(f.Obj.Kind) { // what the operator says of a backup belongs to what is wrong with it
			if i := slices.IndexFunc(b.out, func(p *opsProblem) bool {
				return slices.ContainsFunc(p.Objs, func(x opsRef) bool { return x.Kind == f.Obj.Kind && x.NS == f.Obj.NS && x.Name == f.Obj.Name })
			}); i >= 0 {
				for _, x := range by[k] {
					b.out[i].Explains = append(b.out[i].Explains, x.ID)
				}
				continue
			}
		}
		d := b.draft("operator-error", "critical", o, "")
		if o == nil {
			d.Obj = f.Obj
		}
		d.Cluster = f.Cluster
		msg := whyCut(f.Detail, 300)
		title, next, key := "The operator fails again and again on "+f.Obj.Name, "Read the whole message: it names what the operator was doing.", ""
		for _, x := range opsOpKnown {
			if x.re.MatchString(f.Detail) {
				title, next, key = x.say+", again and again", x.next, x.key
				break
			}
		}
		d.role = orDefault(key, "pass")
		d.Title = title + ": " + whyCut(f.Detail, 120)
		refused, field, want := "", "", 0
		top := o
		if key == "options" && o != nil {
			if x := b.above(o); x != nil {
				top = x
			}
			refused, field, want = b.refusal(o, top, f.Detail)
			title = "The operator refuses " + o.Metadata.Name
			d.Title = title + ": " + refused
			if id := c.ClusterOf(top.Ref()); id != "" {
				d.Cluster = id
			}
		}
		n := 0
		for _, g := range opsAllGroups(c) {
			if g.Cite != nil && len(f.Evidence) > 0 && g.Cite.File == f.Evidence[0].File && g.Cite.Line == f.Evidence[0].Line {
				n = g.Count
				back := ""
				if g.Backoff != "" {
					back = ", " + g.Backoff
				}
				d.Detail = "It has failed the same way " + opsTimesWord(g.Count) + b.sinceWords(g.First) + back + "."
			}
		}
		d.cause(title, msg, o, f.Evidence...)
		d.since(f.At, "the first of these lines in the operator's log")
		for _, x := range by[k] {
			d.keys[x.ID] = true
		}
		if o != nil && k8sIsDatabaseKind(o.Kind) {
			d.follows("operator-error", "What was asked for since then is not carried out", "A pass that fails stops where it fails: what comes after it in the pass is not done either.", o)
			if at, word := opsStatePath(o); !opsStateGood(word) {
				d.then(o.Kind+" "+o.Metadata.Name+" is "+opsStateSaid(word), "", o, c.Cite(o, at, "its state is "+word))
			}
		}
		d.Stake, d.Rank = opsStakeRedundancy, "the database goes on, but the operator does nothing for it"
		d.Severity = "warning"
		if key == "rbac" || key == "options" || n >= 10 {
			d.Severity = "critical"
		}
		d.Clause = "the operator has failed the same way on " + f.Obj.Name + b.sinceWords(d.Since)
		if refused != "" {
			d.Clause = "the operator refuses " + f.Obj.Name + ": " + refused
			made := slices.ContainsFunc(c.Kind("Pod"), func(x *opsObj) bool {
				return b.oneCluster(c.ClusterOf(x.Ref()), d.Cluster) && !b.ofBackup(b.w.podOf(x.k3dRawItem))
			})
			if !made {
				d.Severity, d.Stake, d.Rank = "critical", opsStakeDown, "nothing of it is made until the operator accepts it"
			}
			if top != o {
				if at, word := opsStatePath(top); !opsStateGood(word) {
					d.then(top.Kind+" "+top.Metadata.Name+" is "+opsStateSaid(word), "It hands on what the operator below it says.", top, c.Cite(top, at, "its state is "+word))
				}
			}
			d.logs = true
			d.keysOf("log", "pxcop-reconcile")
		}
		d.alt("It has passed since", "The message no longer comes, and the resource's status is newer than it.", opsKubectl(f.Obj.NS)+"get "+strings.ToLower(f.Obj.Kind)+" "+f.Obj.Name+" -o yaml | tail -40")
		switch {
		case field != "":
			text := top.Kind + " " + top.Metadata.Name + " has it at " + field + "."
			if top != o {
				text += " Change it there: OpenEverest writes " + o.Kind + " " + o.Metadata.Name + " from it, and undoes a change made below."
			}
			d.next(fmt.Sprintf("Ask for %d or more", want), text, opsPatch(top, field, want))
		case refused != "" && top != o:
			d.next("Correct the field in "+top.Kind+" "+top.Metadata.Name, "OpenEverest writes "+o.Kind+" "+o.Metadata.Name+" from it, and undoes a change made below.", opsKubectl(top.Metadata.Namespace)+"edit "+opsResource(top)+" "+top.Metadata.Name)
		default:
			d.next("Put right what the message names", next, "")
		}
		name, ns := "", ""
		if len(f.Evidence) > 0 {
			if p := strings.Split(f.Evidence[0].File, "/"); len(p) > 2 {
				ns = p[0]
				if x := c.Obj("Pod", p[0], p[1]); x != nil {
					if w := b.workOf(b.w.podOf(x.k3dRawItem)); w != nil {
						name = w.Metadata.Name
					}
				}
			}
		}
		if name != "" {
			d.next("Then watch the operator's log", "The line stops coming when it is right.", opsKubectl(ns)+"logs deploy/"+name+" --tail=20 -f")
			d.Test = &opsTest{Kind: "operator-error-again", Args: map[string]string{"ns": ns, "name": name, "text": opsFixedPiece(f.Detail)}}
		}
		d.done()
	}
}

var (
	opsRefusalHead = regexp.MustCompile(`^(?:(?:Error|Reconciler error|wrong \w+ options|check safe defaults|validate cr|invalid cr)[^:]*: *)+`)
	opsSizeAtLeast = regexp.MustCompile(`(?i)\b(haproxy|proxysql|router|pgbouncer|mongos|pxc|mysql|replset|cluster)\b.*? size must be (?:at least|greater than or equal to) (\d+)`)
)

// refusal is what an operator does not accept, in its own words and with its numbers: the resource's
// status has them, where the lines of the log were grouped without. field is where the size it asks for
// is set, when it is a size.
func (b *opsBuild) refusal(o, top *opsObj, logged string) (say, field string, want int) {
	say = logged
	for _, f := range b.finds {
		if f.Group == "cr" && f.Obj != nil && f.Obj.UID == o.Ref().UID && f.Detail != "" && (f.key == "condition" || f.key == "state") && opsRefusalHead.MatchString(f.Detail) {
			say = f.Detail
			break
		}
	}
	say = opsRefusalHead.ReplaceAllString(say, "")
	if i := strings.Index(say, ". "); i > 0 {
		say = say[:i]
	}
	say = strings.TrimSuffix(whyCut(say, 140), ".")
	m := opsSizeAtLeast.FindStringSubmatch(say)
	if m == nil {
		return say, "", 0
	}
	want, _ = strconv.Atoi(m[2])
	part := strings.ToLower(m[1])
	at := ""
	switch {
	case top.Kind == "DatabaseCluster" && slices.Contains([]string{"haproxy", "proxysql", "router", "pgbouncer", "mongos"}, part):
		at = "spec.proxy.replicas"
	case top.Kind == "DatabaseCluster":
		at = "spec.engine.replicas"
	case top.Kind == "PerconaXtraDBCluster" && slices.Contains([]string{"haproxy", "proxysql", "pxc"}, part):
		at = "spec." + part + ".size"
	}
	if at == "" || top.Get(at) == nil {
		return say, "", 0
	}
	return say, at, want
}

func opsAllGroups(c *opsCase) (out []opsMsgGroup) {
	for _, l := range opsOpErrors(c) {
		out = append(out, l...)
	}
	return out
}

// opsFixedPiece is the longest part of a message without anything that changes from time to time.
func opsFixedPiece(s string) string {
	best := ""
	for _, x := range strings.Split(opsOpVaryRe.ReplaceAllString(s, "\x00"), "\x00") {
		for _, y := range strings.FieldsFunc(x, func(r rune) bool { return r == '"' || r == '\\' || r == '…' }) {
			if y = strings.TrimSpace(y); len(y) > len(best) {
				best = y
			}
		}
	}
	if len(best) > 100 {
		best = strings.TrimSpace(best[:100])
	}
	return best
}

// belowSays: the resource was made from this one (OpenEverest's DatabaseCluster), and a problem has it
// among its consequences: this one only hands its state on.
func (b *opsBuild) belowSays(o *opsObj) bool {
	c := b.c
	for _, f := range b.finds {
		x := c.ByRef(f.Obj)
		if f.Group != "cr" || f.key != "state" || x == nil || x == o || b.above(x) != o {
			continue
		}
		for _, p := range b.out {
			if !slices.Contains(p.Explains, f.ID) {
				continue
			}
			d := b.of[p]
			at, word := opsStatePath(o)
			d.then(o.Kind+" "+o.Metadata.Name+" is "+opsStateSaid(word), "It hands on the state of the "+x.Kind+" below it.", o, c.Cite(o, at, "its state is "+word))
			slices.SortStableFunc(d.Steps, func(a, z opsStep) int { return opsStepOrder[a.Role] - opsStepOrder[z.Role] })
			for _, y := range b.finds {
				if y.Group == "cr" && y.Obj != nil && y.Obj.UID == o.Ref().UID && !slices.Contains(p.Explains, y.ID) {
					p.Explains = append(p.Explains, y.ID)
				}
			}
			return true
		}
	}
	return false
}

// agentSays is the MongoDB operator's word that a backup agent does not work: it then holds the whole cluster
// in the state initializing, though every member serves.
func (b *opsBuild) agentSays(o *opsObj) *opsMsgGroup {
	if o.Kind != "PerconaServerMongoDB" || b.c.OperatorView() == nil {
		return nil
	}
	var last *opsMsgGroup
	for _, op := range b.c.OperatorView().Operators {
		for i := range op.Groups {
			g := &op.Groups[i]
			if strings.HasPrefix(g.Message, "Agent is not OK") && g.Cite != nil && g.Obj != nil && g.Obj.Name == o.Metadata.Name && g.Obj.NS == o.Metadata.Namespace &&
				b.c.At.UnixMilli()-g.Last < (15*time.Minute).Milliseconds() && (last == nil || g.Last > last.Last) {
				last = g
			}
		}
	}
	return last
}

// ofBackups joins such a state to the problem of the backups, when there is one.
func (b *opsBuild) ofBackups(o *opsObj, g *opsMsgGroup) bool {
	id := b.c.ClusterOf(o.Ref())
	i := slices.IndexFunc(b.out, func(p *opsProblem) bool { return p.backups && p.Cluster == id && p.Now })
	if i < 0 {
		return false
	}
	p := b.out[i]
	d := b.of[p]
	at, word := opsStatePath(o)
	d.follows("pbm-agent", o.Kind+" "+o.Metadata.Name+" is "+opsStateSaid(word), "The operator holds the cluster in this state while a backup agent cannot use its storage. The members serve.", o, b.c.Cite(o, at, "its state is "+word), *g.Cite)
	slices.SortStableFunc(d.Steps, func(a, z opsStep) int { return opsStepOrder[a.Role] - opsStepOrder[z.Role] })
	for _, y := range b.finds {
		if y.Group == "cr" && y.Obj != nil && y.Obj.UID == o.Ref().UID && !slices.Contains(p.Explains, y.ID) {
			p.Explains = append(p.Explains, y.ID)
		}
	}
	return true
}

// notReady: a custom resource says that it is not ready and nothing above explains it. No cause is
// claimed: what is known is said, and what would settle it. Must not fire when a problem already has
// the resource among its consequences.
func (b *opsBuild) notReady() {
	c := b.c
	l := slices.Clone(c.Objs)
	slices.SortStableFunc(l, func(a, z *opsObj) int { // OpenEverest's own resource after the one below it
		return strings.Compare(fmt.Sprint(a.Kind == "DatabaseCluster"), fmt.Sprint(z.Kind == "DatabaseCluster"))
	})
	for _, o := range l {
		if !k8sIsDatabaseKind(o.Kind) || len(k8sManagedGroups[k8sGroupOf(o.k3dRawItem)]) == 0 || b.top(o) != nil {
			continue
		}
		at, word := opsStatePath(o)
		if opsStateGood(word) || slices.ContainsFunc(b.finds, func(f *opsFinding) bool {
			return f.Group == "cr" && f.key == "state" && f.Obj.UID == o.Ref().UID && b.explained(f)
		}) {
			continue
		}
		agent := b.agentSays(o)
		if b.belowSays(o) || agent != nil && b.ofBackups(o, agent) {
			continue
		}
		y := b.w.why(k8sUID(o.k3dRawItem))
		d := b.draft("resource-not-ready", "warning", o, "cluster")
		d.Title = o.Metadata.Name + " is " + opsStateSaid(word) + ", and nothing in the capture says why"
		cites := []opsCite{c.Cite(o, at, "its state is "+opsStateSaid(word))}
		say := y.Lead
		for _, f := range b.finds {
			if f.Group == "cr" && f.Obj != nil && f.Obj.UID == o.Ref().UID {
				d.keys[f.ID] = true
				cites = append(cites, f.Evidence...)
				if f.key == "condition" && f.Detail != "" {
					d.Title = o.Metadata.Name + " is " + opsStateSaid(word) + ": " + whyCut(f.Detail, 140)
					d.Severity, say = "critical", f.Detail
				}
			}
		}
		d.cause(o.Kind+" "+o.Metadata.Name+" is "+opsStateSaid(word), say, o, cites...)
		if agent != nil {
			d.Title = o.Metadata.Name + " is " + opsStateSaid(word) + ": its backup agents cannot use their storage"
			d.cause("The backup agents cannot use their storage", whyCut(agent.Message, 240), nil, *agent.Cite)
			slices.Reverse(d.Steps)
			d.Steps[1].Role = opsConsequence
		}
		if l := b.left(o); l.At != "" {
			d.since(opsMS(l.At), "when the resource last stopped being ready, by its conditions")
		}
		short := false
		for _, x := range c.Kind("StatefulSet", "Deployment") {
			if r := whyReplicas(x.k3dRawItem); b.top(x) == o && r.ready < r.want {
				short = true
				d.then(fmt.Sprintf("%s %s has %d of %d pods ready", x.Kind, x.Metadata.Name, r.ready, r.want), "", x, opsReadyCites(c, x, r)...)
			}
		}
		d.Stake, d.Rank = opsStakeHygiene, "every pod below it is ready"
		if short {
			d.Stake, d.Rank = opsStakeRedundancy, "it is short of pods"
		}
		if agent == nil {
			d.step(opsConsequence, opsMissing, "", "What the operator waits for", "Its log has no error about this cluster near the capture.", nil)
		}
		d.Clause = o.Metadata.Name + " is " + opsStateSaid(word)
		if strings.EqualFold(word, "initializing") && !short {
			d.alt("It is about to be ready", "The operator writes the state once per pass, some seconds after the pods are ready.", opsKubectl(o.Metadata.Namespace)+"get "+opsResource(o)+" "+o.Metadata.Name)
		}
		d.alt("The operator no longer writes this status", "The operator's log has no line about this cluster, or the operator watches another namespace.", opsKubectl(o.Metadata.Namespace)+"get events --field-selector involvedObject.name="+o.Metadata.Name)
		d.next("Ask the resource and the operator", "", opsKubectl(o.Metadata.Namespace)+"describe "+opsResource(o)+" "+o.Metadata.Name)
		d.ask("the operator's log over the time since "+o.Metadata.Name+" stopped being ready", "the capture has the log of the operator's current pod only", "what it waits for", "")
		d.Test = &opsTest{Kind: "cr-state", Args: map[string]string{"kind": o.Kind, "ns": o.Metadata.Namespace, "name": o.Metadata.Name}}
		d.done()
	}
}
