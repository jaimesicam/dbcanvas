package main

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// opsjoin.go: two views read together (spec 7.1). Each rule lays one thing Kubernetes says beside one
// thing the database says; what follows is a reading, with the lines both came from. A rule that could
// not look says why in opsDBView.Checks, so that silence is never taken for health.
//
// The tables below are by the kind of pod, as k8sDBPodOf names it. The engines' files fill them.

type opsMemFunc func(c *opsCase, pod *opsObj) (bytes int64, cite opsCite, ok bool)

// opsMemSettings gives the memory a database is set to take for its cache.
var opsMemSettings = map[string]opsMemFunc{}

// opsRunVersions gives the version of the server that runs.
var opsRunVersions = map[string]func(c *opsCase, pod *opsObj) (string, opsCite, bool){}

// opsDataSizes gives the size of the data directory.
var opsDataSizes = map[string]opsMemFunc{}

// opsThreads gives how many threads ran at once.
var opsThreads = map[string]func(c *opsCase, pod *opsObj) (int, opsCite, bool){}

var opsMemNames = map[string]string{"pxc": "InnoDB buffer pool", "mysql": "InnoDB buffer pool", "mongo": "WiredTiger cache", "config": "WiredTiger cache", "pg": "shared_buffers"}

func init() {
	for _, k := range []string{"pxc", "mysql"} {
		opsMemSettings[k], opsRunVersions[k], opsThreads[k] = opsMemMySQL, opsRunMySQL, opsThreadsMySQL
	}
	for _, k := range []string{"mongo", "config"} {
		opsMemSettings[k], opsRunVersions[k], opsDataSizes[k] = opsMemMongo, opsRunMongo, opsDataMongo
	}
	opsMemSettings["pg"], opsRunVersions["pg"], opsDataSizes["pg"] = opsMemPG, opsRunPG, opsDataPG
}

// The rules' names: also what `problem` finds them by.
const (
	opsJoinMemory  = "memory-over-limit"
	opsJoinServing = "ready-not-serving"
	opsJoinProbe   = "up-not-ready"
	opsJoinDisk    = "claim-nearly-full"
	opsJoinVersion = "version-differs"
	opsJoinCPU     = "cpu-over-limit"
)

const (
	opsMemShare  = 0.75 // of the limit: beyond it the rest of the server does not fit
	opsDiskWarn  = 0.85
	opsDiskBad   = 0.95
	opsCPUFactor = 4 // threads running for each CPU of the limit
	opsCPULeast  = 8 // and at least this many
)

// opsTally is what one rule found over the pods.
type opsTally struct {
	label string
	fine  []string
	bad   int
	skip  map[string][]string // why → pods
	order []string
}

func (t *opsTally) pass(pod string) { t.fine = append(t.fine, pod) }
func (t *opsTally) cannot(why, pod string) {
	if t.skip == nil {
		t.skip = map[string][]string{}
	}
	if t.skip[why] == nil {
		t.order = append(t.order, why)
	}
	t.skip[why] = append(t.skip[why], pod)
}

func (t *opsTally) fact(hint string) (opsFact, bool) {
	f := opsFact{Label: t.label, Tone: "good"}
	var s []string
	if t.bad > 0 {
		s = append(s, opsMany(t.bad, "pod", "pods")+" to look at")
		f.Tone = "warn"
	}
	if len(t.fine) > 0 {
		s = append(s, "fine on "+opsMany(len(t.fine), "pod", "pods"))
	}
	if len(s) == 0 {
		f.Tone = "none"
	}
	for _, why := range t.order {
		s = append(s, fmt.Sprintf("%s (%s)", why, opsMany(len(t.skip[why]), "pod", "pods")))
		f.Hint = hint
	}
	f.Value = strings.Join(s, "; ")
	return f, f.Value != ""
}

func opsJoinsOf(c *opsCase, cl *opsCluster, v *opsDBView) (joins []opsJoin, checks []opsFact) {
	member := map[string]*opsMember{}
	for i := range v.Members {
		m := &v.Members[i]
		if m.Obj != nil && m.Obj.Kind == "Pod" {
			member[m.Obj.Name] = m
		} else {
			member[m.Name] = m
		}
	}
	mem, srv, prb, dsk, ver, cpu := opsTally{label: "Memory limit against the database's cache"}, opsTally{label: "Ready pods serve"}, opsTally{label: "Pods that are not ready are really down"},
		opsTally{label: "Room on the claims"}, opsTally{label: "Image against the running version"}, opsTally{label: "CPU limit against the threads"}
	n, first, firstCt, firstDir := 0, "", "", "/var/lib/mysql"
	for _, p := range opsDBPods(c, cl) {
		if p.kind == "proxy" {
			continue
		}
		o := p.opsObj
		ct := opsDBContainer(o)
		if ct == "" {
			continue
		}
		if n++; first == "" {
			first, firstCt = o.Metadata.Name, ct
			if p.kind == "mongo" || p.kind == "config" {
				firstDir = "/data/db"
			} else if p.kind == "pg" {
				firstDir = "/pgdata"
				if ct == "postgres" {
					firstDir = "/var/lib/postgresql/data"
				}
			}
		}
		add := func(t *opsTally, j *opsJoin) {
			if j == nil {
				return
			}
			t.bad++
			j.Obj = o.Ref()
			joins = append(joins, *j)
		}
		add(&mem, opsJoinMem(c, p, ct, &mem))
		m := member[o.Metadata.Name]
		add(&srv, opsJoinServe(c, p, ct, m, &srv))
		add(&prb, opsJoinUp(c, p, ct, m, &prb))
		add(&dsk, opsJoinClaim(c, p, ct, &dsk))
		add(&ver, opsJoinImage(c, cl, p, ct, &ver))
		add(&cpu, opsJoinThreads(c, p, ct, &cpu))
	}
	if n == 0 {
		return nil, nil
	}
	hints := map[*opsTally]string{
		&dsk: fmt.Sprintf("Ask a pod: kubectl -n %s exec %s -c %s -- df -h %s", cl.NS, first, firstCt, firstDir),
		&mem: "Without a limit the container can take what the node has: no setting can be larger than it.",
	}
	for _, t := range []*opsTally{&mem, &srv, &prb, &dsk, &ver, &cpu} {
		if f, ok := t.fact(hints[t]); ok {
			checks = append(checks, f)
		}
	}
	slices.SortStableFunc(joins, func(a, b opsJoin) int { return opsJoinRank(a.Tone) - opsJoinRank(b.Tone) })
	return joins, checks
}

func opsJoinRank(t string) int {
	return map[string]int{"bad": 0, "warn": 1}[t] + map[bool]int{true: 0, false: 2}[t == "bad" || t == "warn"]
}

// ---------------------------------------------------------------- memory

// opsMemLimit is what a container may use: its own limit, or the pod's when it has none.
func opsMemLimit(o *opsObj, ct, res string) (value, at string) {
	at = "spec.containers[name=" + ct + "].resources.limits." + res
	if v := o.Str(at); v != "" {
		return v, at
	}
	if v := o.Str("spec.resources.limits." + res); v != "" {
		return v, "spec.resources.limits." + res
	}
	return "", at
}

// opsQuantity is a Kubernetes quantity as it was written, with its size when the two read differently:
// 420M is 401 Mi.
func opsQuantity(raw string) string {
	t := k8sMemText(k8sBytes(raw))
	if strings.ReplaceAll(t, " ", "") == raw {
		return t
	}
	return raw + " (" + t + ")"
}

func opsPct(a, b int64) string { return fmt.Sprintf("%.0f %%", 100*float64(a)/float64(b)) }

func opsJoinMem(c *opsCase, p opsDBPod, ct string, t *opsTally) *opsJoin {
	of := opsMemSettings[p.kind]
	if of == nil {
		return nil
	}
	o, name := p.opsObj, p.Metadata.Name
	what := opsMemNames[p.kind]
	raw, at := opsMemLimit(o, ct, "memory")
	limit := k8sBytes(raw)
	if j := opsJoinMemNext(c, p, ct, limit); j != nil {
		return j
	}
	if limit <= 0 {
		t.cannot("no memory limit is set", name)
		return nil
	}
	set, cite, ok := of(c, o)
	byOp := false
	if p.kind == "pxc" || p.kind == "mysql" {
		_, _, byOp, _ = opsMySQLConf(c, o)
	}
	if !ok {
		t.cannot("the "+what+" is not in the capture", name)
		return nil
	}
	st := opsContStateOf(o, ct)
	oom := st.Last == "OOMKilled" || st.Why == "OOMKilled"
	share := float64(set) / float64(limit)
	// The operators give the buffer pool half to three quarters by themselves, rounded up to a chunk:
	// their own choice is not a mistake while nothing was killed.
	over := share >= opsMemShare
	if byOp && !oom && share < 0.9 {
		over = false
	}
	if !over {
		t.pass(name)
		return nil
	}
	j := &opsJoin{Rule: opsJoinMemory, Tone: "warn", K8s: "memory limit " + opsQuantity(raw), DB: fmt.Sprintf("%s %s, %s of the limit", what, k8sMemText(set), opsPct(set, limit))}
	j.Cites = []opsCite{c.Cite(o, at, fmt.Sprintf("%s may use %s", name, k8sMemText(limit))), cite}
	switch {
	case oom:
		j.Tone = "bad"
		j.K8s += "; killed for memory"
		p := "status.containerStatuses[name=" + ct + "].lastState.terminated.reason"
		if st.Why == "OOMKilled" {
			p = "status.containerStatuses[name=" + ct + "].state.terminated.reason"
		}
		say := name + " was killed for memory"
		if st.Restarts > 0 {
			say = fmt.Sprintf("%s restarted %s; the last run ended OOMKilled", name, opsMany(st.Restarts, "time", "times"))
		}
		k := c.Cite(o, p, say)
		k.At = st.LastEnd
		j.Cites = append(j.Cites, k)
		j.Reading = fmt.Sprintf("The limit is too small for this setting, and the container was killed for memory: this is the cause. Raise the limit or lower the %s.", what)
		if share < 1 {
			j.Reading = fmt.Sprintf("The %s leaves %s for connections, sorting and everything else, and the container was killed for memory. Raise the limit or lower the setting.", what, k8sMemText(limit-set))
		}
	case share >= 1:
		j.Tone = "bad"
		j.Reading = fmt.Sprintf("The %s does not fit into the limit. The container is killed as soon as the cache fills.", what)
	default:
		j.Reading = fmt.Sprintf("The limit is tight for this setting: %s are left for connections, sorting and everything else.", k8sMemText(limit-set))
	}
	return j
}

// opsJoinMemNext compares what a running member of MySQL gets at its next restart: the resource's limit
// and setting, where they are not the ones it runs with. nil when nothing waits, or what waits is fine.
func opsJoinMemNext(c *opsCase, p opsDBPod, ct string, limit int64) *opsJoin {
	of := map[string]string{"pxc": "spec.pxc", "mysql": "spec.mysql"}[p.kind]
	o, name := p.opsObj, p.Metadata.Name
	if of == "" || !opsContStateOf(o, ct).Running {
		return nil
	}
	has, _, ok := opsMySQLRunsWith(c, o)
	set, cite, byOp, conf := opsMySQLConf(c, o)
	if !conf {
		return nil
	}
	next, limCite := limit, opsCite{}
	raw, at := opsMemLimit(o, ct, "memory")
	if limit > 0 {
		limCite = c.Cite(o, at, fmt.Sprintf("%s may use %s", name, k8sMemText(limit)))
	}
	if cr := c.Owner(o); cr != nil && cr != o {
		at := of + ".resources.limits.memory"
		if n := k8sBytes(cr.Str(at)); n > 0 && n != limit {
			next, raw, limCite = n, cr.Str(at), c.Cite(cr, at, fmt.Sprintf("%s gives its members %s from their next restart on", cr.Metadata.Name, k8sMemText(n)))
		}
	}
	// With another limit in the resource the pod has not been made again yet. With the same one, only a
	// size that differs from what the server said it runs with tells that something waits.
	waits := next != limit || ok && (set-has > has/50 || has-set > has/50)
	if next <= 0 || !waits {
		return nil
	}
	share := float64(set) / float64(next)
	if share < opsMemShare || byOp && share < 0.9 {
		return nil
	}
	j := &opsJoin{Rule: opsJoinMemory, Tone: "warn", K8s: "memory limit " + opsQuantity(raw), DB: fmt.Sprintf("%s %s, %s of the limit", opsMemNames[p.kind], k8sMemText(set), opsPct(set, next)), Cites: []opsCite{limCite, cite}}
	if next != limit {
		j.K8s += ", from the next restart on"
	}
	j.Reading = "It still runs with what it had before. At its next restart it gets this buffer pool"
	if ok {
		j.Reading = fmt.Sprintf("It still runs with a buffer pool of %s. At its next restart it gets this one", k8sMemText(has))
	}
	if share >= 1 {
		j.Reading += ", which does not fit into the limit: it will be killed for memory."
	} else {
		j.Reading += fmt.Sprintf(", which leaves only %s for everything else.", k8sMemText(next-set))
	}
	return j
}

// ---------------------------------------------------------------- ready, and serving

// opsServeWords are the databases' own words for a state: true serves clients, false does not.
var opsServeWords = map[string]bool{
	"synced": true, "synced or donor": true, "online": true, "primary": true, "secondary": true, "replica": true, "leader": true, "standby leader": true, "sync standby": true, "streaming": true,
	"running": true, "replicating": true, "up": true, "arbiter": true, "routing": true, "healthy": true, "taking writes": true, "in recovery": true, "in archive recovery": true,
	"donor/desynced": false, "joiner": false, "joined": false, "joining": false, "non-primary": false, "closed": false, "waiting to be started": false,
	"recovering": false, "error": false, "offline": false, "no majority": false, "unreachable": false, "replication stopped": false,
	"rollback": false, "startup": false, "startup2": false, "starting": false, "stopped": false, "crashed": false, "start failed": false, "creating replica": false, "not streaming": false,
	"unknown": false, "removed": false, "replicating, not ready": false, "failed": false, "fenced": false, "not reachable/healthy": false, "not running": false, "not started": false,
}

// opsServes reads a member's state: does it serve, and is that known at all.
func opsServes(m *opsMember) (serves, known bool) {
	if m == nil || strings.Contains(m.How, "inferred") { // from Kubernetes' own word: not a second view
		return false, false
	}
	s := strings.ToLower(strings.TrimSpace(m.State))
	if v, ok := opsServeWords[s]; ok {
		return v, true
	}
	return false, false
}

func opsJoinServe(c *opsCase, p opsDBPod, ct string, m *opsMember, t *opsTally) *opsJoin {
	name := p.Metadata.Name
	if !p.ready {
		return nil
	}
	serves, known := opsServes(m)
	if !known {
		t.cannot("the capture does not hold the member's own state", name)
		return nil
	}
	if serves || m.Tone == "good" {
		t.pass(name)
		return nil
	}
	j := &opsJoin{Rule: opsJoinServing, Tone: "bad", K8s: "pod Ready", DB: m.State, Reading: "Ready to Kubernetes, and not serving: Services keep sending clients to it."}
	switch strings.ToLower(m.State) {
	case "donor/desynced":
		j.Tone = "warn"
		j.Reading = "It gives a state transfer to another member. It still answers, and the operator's readiness check allows it, but it falls behind until the transfer ends."
	case "waiting to be started":
		j.Reading = "Ready to Kubernetes, and serving nobody: after a full crash the readiness check passes on purpose while the member waits for the signal to start. The database itself does not run."
	case "offline", "replication stopped", "error", "not streaming":
		j.Reading = "Ready to Kubernetes, and outside its cluster: it gets no more changes, so what it answers is old."
	case "recovering", "startup2", "joiner", "joined":
		j.Tone = "warn"
		j.Reading = "Ready to Kubernetes, and still catching up: what it answers is old until it is done."
	}
	j.Cites = append([]opsCite{c.Cite(p.opsObj, "status.conditions[type=Ready].status", name+" is Ready")}, m.Cites...)
	return j
}

var opsReProbe = regexp.MustCompile(`(?i)^(Readiness|Liveness|Startup) probe (failed|errored)`)

func opsJoinUp(c *opsCase, p opsDBPod, ct string, m *opsMember, t *opsTally) *opsJoin {
	o, name := p.opsObj, p.Metadata.Name
	if p.ready {
		return nil
	}
	st := opsContStateOf(o, ct)
	serves, known := opsServes(m)
	if !st.Running || !known || !serves || o.Metadata.DeletionTimestamp != "" {
		if known && !serves || !st.Running {
			t.pass(name) // both views agree: it does not serve
		} else {
			t.cannot("the capture does not hold the member's own state", name)
		}
		return nil
	}
	// The database's word has to come from this run of the container.
	if m.At > 0 && st.Started > 0 && m.At < st.Started-2000 {
		t.cannot("the member's last word is from before its restart", name)
		return nil
	}
	ready := c.Cite(o, "status.conditions[type=Ready].status", name+" is not Ready")
	j := &opsJoin{Rule: opsJoinProbe, Tone: "warn", DB: m.State + ", the last thing it said"}
	if st.Ready {
		var others []string
		var cites []opsCite
		for _, x := range opsList(o.Get("status.containerStatuses")) {
			if n := opsText1(x["name"]); opsText1(x["ready"]) != "true" {
				s := opsContStateOf(o, n)
				others = append(others, n+map[bool]string{true: "", false: " (" + s.Why + ")"}[s.Why == ""])
				cites = append(cites, c.Cite(o, "status.containerStatuses[name="+n+"].ready", "container "+n+" of "+name+" is not ready"))
			}
		}
		if len(others) == 0 {
			t.cannot("no container says why", name)
			return nil
		}
		j.K8s = "pod not Ready, held back by " + joinAnd(others)
		j.Reading = fmt.Sprintf("The database is up and its own container is ready. Another container keeps the pod from being Ready, so Services leave out a healthy member. Look at %s.", joinAnd(others))
		j.Cites = append(append([]opsCite{ready}, cites...), m.Cites...)
		return j
	}
	j.K8s = "pod not Ready"
	j.Reading = "The probe is failing, not the database. Look at the password of the probe's user, or at a check that takes longer than its timeout."
	j.Cites = append([]opsCite{ready}, m.Cites...)
	var last *k8sEvent
	for _, e := range c.Events(o) {
		if opsReProbe.MatchString(e.Message) {
			last = &e
		}
	}
	if last != nil {
		msg := truncate(strings.Join(strings.Fields(last.Message), " "), 160)
		j.K8s += ": " + msg
		j.Cites = append(j.Cites, c.CiteEvent(*last, "the kubelet's own words"))
		if l := strings.ToLower(last.Message); strings.Contains(l, "access denied") || strings.Contains(l, "authentication failed") {
			j.Reading = "The probe is failing, not the database: the server refuses the probe's user. Its password in the Secret and in the database differ."
			j.Tone = "bad"
		} else if strings.Contains(l, "timed out") || strings.Contains(l, "timeout") || strings.Contains(l, "deadline exceeded") {
			j.Reading = "The probe is failing, not the database: the check takes longer than its timeout. The server is busy, or short of CPU."
		}
	}
	return j
}

// ---------------------------------------------------------------- room on the claim

// opsDataClaim is the claim that holds a pod's data, by where the database container mounts it.
func opsDataClaim(c *opsCase, o *opsObj, ct string) *opsObj {
	claims := map[string]string{}
	for _, v := range opsList(o.Get("spec.volumes")) {
		if n := opsText1(opsAt(v, "persistentVolumeClaim.claimName")); n != "" {
			claims[opsText1(v["name"])] = n
		}
	}
	best := ""
	for _, mt := range opsList(o.Get("spec.containers[name=" + ct + "].volumeMounts")) {
		n, at := claims[opsText1(mt["name"])], opsText1(mt["mountPath"])
		if n == "" {
			continue
		}
		data := strings.HasPrefix(at, "/var/lib/mysql") || at == "/data/db" || strings.HasPrefix(at, "/pgdata") || strings.HasPrefix(at, "/var/lib/postgresql")
		if best == "" || data && !strings.Contains(at, "wal") {
			best = n
		}
	}
	return c.Obj("PersistentVolumeClaim", o.Metadata.Namespace, best)
}

// opsNoSpace is the last time a member's server said its disk was full.
func opsNoSpace(c *opsCase, o *opsObj, ct string) (cite opsCite, ok bool) {
	server, stdout := opsMyLogs(c, o, ct)
	if d := o.Metadata.Namespace + "/" + o.Metadata.Name + "/database.log"; server == "" && len(c.Files[d]) > 0 {
		server = d
	}
	for _, f := range slices.Compact([]string{server, stdout}) {
		if f == "" {
			continue
		}
		opsDBScan(c, f, []string{"No space left on device", "errno: 28", "error 28", "Disk full", "disk full"}, func(l opsDBLine) {
			if l.at > 0 && !c.At.IsZero() && c.At.UnixMilli()-l.at > 24*3600*1000 {
				return // it may have been given room since
			}
			mark := "No space left on device"
			if !strings.Contains(l.text, mark) {
				mark = ""
			}
			cite, ok = c.citeDB(l, mark, o.Metadata.Name+" wrote that its disk is full"), true
		})
	}
	return cite, ok
}

// opsDF reads what DBCanvas's own capture adds: dbcanvas-extra/<ns>/<pod>/df.txt, `df -kP <data directory>`.
func opsDF(c *opsCase, o *opsObj) (used, size int64, cite opsCite, ok bool) {
	file := path.Join("dbcanvas-extra", o.Metadata.Namespace, o.Metadata.Name, "df.txt")
	for i, l := range strings.Split(string(c.Files[file]), "\n") {
		f := strings.Fields(l)
		if len(f) < 6 || !strings.HasSuffix(f[4], "%") {
			continue
		}
		u, e1 := strconv.ParseInt(f[2], 10, 64)
		a, e2 := strconv.ParseInt(f[3], 10, 64)
		if e1 != nil || e2 != nil || u+a == 0 {
			continue
		}
		used, size, ok = u*1024, (u+a)*1024, true
		cite = c.CiteLine(file, i+1, f[4], fmt.Sprintf("%s's data volume is %s full", o.Metadata.Name, f[4]))
	}
	return used, size, cite, ok
}

func opsJoinClaim(c *opsCase, p opsDBPod, ct string, t *opsTally) *opsJoin {
	if p.kind == "mongos" { // a router keeps no data
		return nil
	}
	o, name := p.opsObj, p.Metadata.Name
	pvc := opsDataClaim(c, o, ct)
	if pvc == nil {
		t.cannot("no claim holds its data", name)
		return nil
	}
	at := "status.capacity.storage"
	if pvc.Str(at) == "" {
		at = "spec.resources.requests.storage"
	}
	size := k8sBytes(pvc.Str(at))
	j := &opsJoin{Rule: opsJoinDisk, K8s: fmt.Sprintf("claim %s, %s", pvc.Metadata.Name, k8sMemText(size)), Cites: []opsCite{c.Cite(pvc, at, fmt.Sprintf("claim %s holds %s", pvc.Metadata.Name, k8sMemText(size)))}}
	var used, of int64
	var cite opsCite
	ok := false
	if used, of, cite, ok = opsDF(c, o); !ok {
		if f := opsDataSizes[p.kind]; f != nil && size > 0 {
			used, cite, ok = f(c, o)
			of = size
		}
	}
	full, isFull := opsNoSpace(c, o, ct)
	if isFull {
		j.Tone, j.DB = "bad", "the server wrote: no space left on device"
		j.Reading = "The volume is full. The database cannot write, and a restart does not help: make the claim larger, or free room."
		j.Cites = append(j.Cites, full)
		return j
	}
	if !ok || of <= 0 {
		t.cannot("how full the volume is, is not in the capture", name)
		return nil
	}
	share := float64(used) / float64(of)
	if share < opsDiskWarn {
		t.pass(name)
		return nil
	}
	if j.Tone = "warn"; share >= opsDiskBad {
		j.Tone = "bad"
	}
	j.DB = fmt.Sprintf("%s of data, %s", k8sMemText(used), opsPct(used, of))
	j.Reading = "About to fill. A database that cannot write stops; make the claim larger before that."
	if share >= 1.05 { // some storage does not hold a claim to its size
		j.Reading = "The data is larger than the claim: this storage does not enforce the size, and the node's own disk is what fills."
	}
	j.Cites = append(j.Cites, cite)
	return j
}

// ---------------------------------------------------------------- image and version

var (
	opsRePGTag  = regexp.MustCompile(`(?:ppg|postgres(?:ql)?-?)(\d+(?:\.\d+)*)`)
	opsReUBITag = regexp.MustCompile(`^ubi\d+-`)
	opsReVer    = regexp.MustCompile(`^v?(\d+(?:[.\-]\d+)*)`)
)

// opsTagVersion is the database's version in an image tag, "" when the tag does not say one: a name
// ("latest"), a digest, or an operator's own number with no database's in it.
func opsTagVersion(tag string) string {
	if m := opsRePGTag.FindStringSubmatch(tag); m != nil { // 2.8.2-ppg17.7-postgres: the first number is the operator's
		return m[1]
	}
	tag = opsReUBITag.ReplaceAllString(tag, "")
	m := opsReVer.FindStringSubmatch(tag)
	if m == nil || strings.HasPrefix(tag, "sha256") {
		return ""
	}
	return m[1]
}

// opsVersionsAgree compares as far as both go: 8.4.10-10.1 is the image of server 8.4.10-10, and the
// tag 8.0 is any 8.0.
func opsVersionsAgree(a, b string) bool {
	cut := func(s string) []string {
		return strings.FieldsFunc(s, func(r rune) bool { return r == '.' || r == '-' })
	}
	x, y := cut(a), cut(b)
	for i := 0; i < min(len(x), len(y)); i++ {
		// 8.4.0-1 of an image can be 8.4.0-1.1 of the server; what differs after the release is a build.
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

// opsImageTag is the tag of an image, "" for one named by its digest only.
func opsImageTag(image string) string {
	image, _, _ = strings.Cut(image, "@")
	i := strings.LastIndexByte(image, ':')
	if i < 0 || strings.Contains(image[i:], "/") {
		return ""
	}
	return image[i+1:]
}

func opsJoinImage(c *opsCase, cl *opsCluster, p opsDBPod, ct string, t *opsTally) *opsJoin {
	of := opsRunVersions[p.kind]
	if of == nil {
		return nil
	}
	o, name := p.opsObj, p.Metadata.Name
	if !opsContStateOf(o, ct).Running {
		return nil // nothing runs: there is no second version
	}
	run, cite, ok := of(c, o)
	m := opsReVer.FindStringSubmatch(run)
	if !ok || m == nil {
		t.cannot("the running version is not in the capture", name)
		return nil
	}
	run = m[1]
	at := "spec.containers[name=" + ct + "].image"
	tag := opsImageTag(o.Str(at))
	have := opsTagVersion(tag)
	if have != "" && !opsVersionsAgree(have, run) {
		return &opsJoin{Rule: opsJoinVersion, Tone: "warn", K8s: "image tag " + tag, DB: "runs " + run,
			Reading: "The server is not what the image's tag says: the tag was moved to another build, or the pod's image was changed and its container has not restarted.",
			Cites:   []opsCite{c.Cite(o, at, name+"'s image is "+tag), cite}}
	}
	// What the resource asks for now, against what this pod was made with.
	if cr := c.Owner(o); cr != nil && cr != o {
		for _, f := range []string{"spec.pxc.image", "spec.mysql.image", "spec.image", "spec.imageName"} {
			img := cr.Str(f)
			if img == "" {
				continue
			}
			want := opsImageTag(img)
			if wv := opsTagVersion(want); wv != "" && want != tag && !opsVersionsAgree(wv, run) {
				return &opsJoin{Rule: opsJoinVersion, Tone: "warn", K8s: "the resource asks for " + want, DB: "runs " + run,
					Reading: "A half-finished upgrade: this member still runs the version from before.",
					Cites:   []opsCite{c.Cite(cr, f, cr.Metadata.Name+" asks for "+want), c.Cite(o, at, name+"'s image is "+tag), cite}}
			}
			break
		}
	}
	if have == "" {
		t.cannot("the image's tag names no version", name)
		return nil
	}
	t.pass(name)
	return nil
}

// ---------------------------------------------------------------- CPU

func opsJoinThreads(c *opsCase, p opsDBPod, ct string, t *opsTally) *opsJoin {
	of := opsThreads[p.kind]
	if of == nil {
		return nil
	}
	o, name := p.opsObj, p.Metadata.Name
	raw, at := opsMemLimit(o, ct, "cpu")
	milli := k8sMilli(raw)
	if milli <= 0 {
		t.cannot("no CPU limit is set", name)
		return nil
	}
	n, cite, ok := of(c, o)
	if !ok {
		t.cannot("the number of running threads is not in the capture", name)
		return nil
	}
	if n < opsCPULeast || int64(n)*1000 < milli*opsCPUFactor {
		t.pass(name)
		return nil
	}
	return &opsJoin{Rule: opsJoinCPU, Tone: "warn", K8s: "CPU limit " + k8sCPUText(milli), DB: opsMany(n, "thread", "threads") + " running at once",
		Reading: "Throttling: many more threads want to run than the limit lets run, so each of them waits. It was one look, when the capture was taken.",
		Cites:   []opsCite{c.Cite(o, at, fmt.Sprintf("%s may use %s", name, k8sCPUText(milli))), cite}}
}
