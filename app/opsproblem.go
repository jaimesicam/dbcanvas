package main

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// opsproblem.go: one cause with its consequences, made from the findings.
//
//	opsproblem.go         the draft of a problem, its signature, what it explains, the order of the rules
//	opsproblem_chain.go   from a pod up: workload, budget, custom resource, operator; what is at stake
//	opsproblem_next.go    what to do, per operator: paths, commands, documentation
//	opsproblem_pod.go     causes found at a pod: node, Secret, image, claim, placing, memory, crashes, probes
//	opsproblem_rollout.go a rollout that is under way, and a pod that comes up again
//	opsproblem_mem.go     the database's memory setting, and what its log said last
//	opsproblem_db.go      causes found at the cluster: quorum, certificates, backups, disk, rollouts, the operator
//
// The rules run from the most certain cause to the least. A pod that one rule has explained is not
// read by the next: a pod has one cause. A rule states its test in its comment, and has a fixture
// where it fires and one where it must not (opsproblem_test.go).

type opsBuild struct {
	c     *opsCase
	w     *k8sWhyer
	finds []*opsFinding
	out   []*opsProblem
	took  map[string]*opsDraft // a pod's uid → the problem that explains it
	of    map[*opsProblem]*opsDraft

	rolling map[string]*opsDraft // a pod's uid → the rollout that is under way in its set
}

// opsDraft is a problem while it is being written.
type opsDraft struct {
	*opsProblem
	b     *opsBuild
	uids  map[string]bool // the objects whose findings it explains
	keys  map[string]bool // single findings it explains, by id
	comps map[string]bool // the components of the custom resource it is about
	words []string        // an operator's message with one of these is about it
	logs  bool            // what the logs of its pods say follows from it
	pods  []*whyPod
	role  string

	damaged bool // data at risk is the database's own data, not its backups
}

// opsRules in the order they run.
var opsRules = []struct {
	ID  string
	Run func(b *opsBuild)
}{
	{"paused", (*opsBuild).paused},
	{"node", (*opsBuild).nodeTrouble},
	{"missing", (*opsBuild).missingData},
	{"image", (*opsBuild).images},
	{"claim", (*opsBuild).pendingClaims},
	{"place", (*opsBuild).unplaced},
	{"claimwaits", (*opsBuild).claimHolds},
	{"mount", (*opsBuild).mounts},
	{"refused", (*opsBuild).refused},
	{"oom", (*opsBuild).outOfMemory},
	{"disk", (*opsBuild).fullDisk},
	{"cert", (*opsBuild).expiredCerts},
	{"galera", (*opsBuild).galeraDown},
	{"group", (*opsBuild).groupDown},
	{"crash", (*opsBuild).crashes},
	{"rolling", (*opsBuild).rollingOut},
	{"terminating", (*opsBuild).terminating},
	{"probe", (*opsBuild).unready},
	{"restarted", (*opsBuild).restarted},
	{"starting", (*opsBuild).starting},
	{"operatoroff", (*opsBuild).operatorOff},
	{"primary", (*opsBuild).noPrimary},
	{"database", (*opsBuild).joined},
	{"backup", (*opsBuild).failedBackups},
	{"restore", (*opsBuild).failedRestores},
	{"schedule", (*opsBuild).suspended},
	{"rollout", (*opsBuild).halfRollouts},
	{"budget", (*opsBuild).blockedDrain},
	{"operator", (*opsBuild).operatorFails},
	{"resource", (*opsBuild).notReady},
	{"certsoon", (*opsBuild).endingCerts},
}

func opsProblemsOf(c *opsCase) []*opsProblem {
	b := &opsBuild{c: c, finds: c.Findings(), w: newK8sWhyer(c.Moment), took: map[string]*opsDraft{}, of: map[*opsProblem]*opsDraft{}, rolling: map[string]*opsDraft{}}
	for _, r := range opsRules {
		r.Run(b)
	}
	opsRank(b.out)
	ids, sigs := map[string]int{}, map[string]int{}
	for _, p := range b.out {
		if ids[p.ID]++; ids[p.ID] > 1 {
			p.ID = fmt.Sprintf("%s-%d", p.ID, ids[p.ID])
		}
		sigs[p.Sig]++
	}
	for _, p := range b.out { // two workloads of one kind and role: their names tell them apart
		if sigs[p.Sig] > 1 && p.Obj != nil {
			p.Sig += "/" + opsStableName(p.Obj.Name)
		}
	}
	return opsSome(b.out)
}

// ---------------------------------------------------------------- a draft

func (b *opsBuild) draft(rule, severity string, obj *opsObj, role string) *opsDraft {
	d := &opsDraft{opsProblem: &opsProblem{Rule: rule, Severity: severity, Now: true, Steps: []opsStep{}}, b: b,
		uids: map[string]bool{}, keys: map[string]bool{}, comps: map[string]bool{}, role: role}
	if obj != nil {
		d.Obj = obj.Ref()
		d.touch(obj)
	}
	return d
}

// touch says that an object is part of the problem.
func (d *opsDraft) touch(l ...*opsObj) {
	for _, o := range l {
		if o == nil || d.uids[k8sUID(o.k3dRawItem)] {
			continue
		}
		d.uids[k8sUID(o.k3dRawItem)] = true
		d.Objs = append(d.Objs, *o.Ref())
	}
}

func (d *opsDraft) step(role, trust, rule, title, detail string, o *opsObj, cites ...opsCite) *opsStep {
	if role == opsConsequence { // two ways to the same thing are one step
		for i := range d.Steps {
			if x := &d.Steps[i]; x.Role == role && x.Title == title {
				x.Evidence = opsUsable(append(x.Evidence, cites...))
				return x
			}
		}
	}
	st := opsStep{Role: role, Trust: trust, Rule: rule, Title: title, Detail: strings.TrimSpace(detail), Evidence: opsUsable(cites)}
	if o != nil {
		st.Obj = o.Ref()
		d.touch(o)
	}
	for _, ct := range st.Evidence {
		if ct.At > 0 && (st.At == 0 || ct.At < st.At) {
			st.At = ct.At
		}
	}
	d.Steps = append(d.Steps, st)
	return &d.Steps[len(d.Steps)-1]
}

// opsUsable drops citations that lead nowhere and those that are there twice.
func opsUsable(l []opsCite) (out []opsCite) {
	for _, ct := range l {
		if ct.File == "" || slices.ContainsFunc(out, func(x opsCite) bool { return x.File == ct.File && x.Line == ct.Line && x.Claim == ct.Claim }) {
			continue
		}
		out = append(out, ct)
	}
	return out
}

// cause and then are recorded steps; follows is one a rule joined.
func (d *opsDraft) cause(title, detail string, o *opsObj, cites ...opsCite) *opsStep {
	return d.step(opsCause, opsRecorded, "", title, detail, o, cites...)
}
func (d *opsDraft) then(title, detail string, o *opsObj, cites ...opsCite) *opsStep {
	return d.step(opsConsequence, opsRecorded, "", title, detail, o, cites...)
}
func (d *opsDraft) follows(rule, title, detail string, o *opsObj, cites ...opsCite) *opsStep {
	return d.step(opsConsequence, opsInferred, rule, title, detail, o, cites...)
}
func (d *opsDraft) risk(rule, title, detail string) {
	d.step(opsRisk, opsInferred, rule, title, detail, nil)
}

func (d *opsDraft) alt(what, why, cmd string) {
	d.Alts = append(d.Alts, opsAlternative{What: what, Why: why, Cmd: cmd})
}
func (d *opsDraft) next(title, text, cmd string) {
	d.Next = append(d.Next, opsNext{Title: title, Text: text, Cmd: cmd})
}
func (d *opsDraft) ask(what, why, cost, cmd string) {
	d.Ask = append(d.Ask, opsAsk{What: what, Why: why, Cost: cost, Cmd: cmd})
}

// since keeps the earliest time and how it is known.
func (d *opsDraft) since(ms int64, how string) {
	if ms > 0 && (d.Since == 0 || ms < d.Since) {
		d.Since, d.SinceHow = ms, how
	}
}

// opsGenerated are the parts of a name that Kubernetes or an operator made up: a ReplicaSet's hash, a
// pod's suffix, a date in a backup's name.
var opsGenerated = regexp.MustCompile(`-(?:[bcdfghjklmnpqrstvwxz2456789]{8,10}-[bcdfghjklmnpqrstvwxz2456789]{5}|[bcdfghjklmnpqrstvwxz2456789]{8,10}|\d{6,}[0-9a-z-]*|\d+)$`)

func opsStableName(n string) string {
	for range 3 {
		m := opsGenerated.FindStringIndex(n)
		if m == nil || m[0] == 0 || !strings.ContainsAny(n[m[0]:], "0123456789") {
			break
		}
		n = n[:m[0]]
	}
	return n
}

var opsNoSlug = regexp.MustCompile(`[^a-z0-9.]+`)

// done finishes the problem: its cluster, its signature, and which findings it explains.
func (d *opsDraft) done() *opsProblem {
	p, c := d.opsProblem, d.b.c
	if p.Cluster == "" {
		p.Cluster = c.ClusterOf(p.Obj)
	}
	for i := 0; p.Cluster == "" && i < len(d.pods); i++ {
		p.Cluster = c.ClusterOf(c.byUID[d.pods[i].uid].Ref())
	}
	for _, pod := range d.pods {
		if _, ok := k8sDBPodOf(pod.it); ok && d.b.setOf(pod).members() {
			p.held++
		}
	}
	p.backups = p.Stake == opsStakeData && p.Severity != "" && !d.damaged
	kind, name := "", ""
	if p.Obj != nil {
		kind, name = p.Obj.Kind, p.Obj.NS+"-"+p.Obj.Name
	}
	p.Sig = p.Rule + ":" + kind + "/" + orDefault(d.role, opsStableName(name))
	if len(c.Clusters()) > 1 && p.Cluster != "" {
		p.Sig += "@" + p.Cluster
	}
	p.ID = strings.Trim(opsNoSlug.ReplaceAllString(strings.ToLower(p.Rule+"-"+name), "-"), "-")
	if p.Since == 0 {
		for _, s := range p.Steps {
			if s.Role == opsCause && s.At > 0 {
				d.since(s.At, "the time of the cause as the capture has it")
			}
		}
	}
	d.throughEverest()
	for _, f := range d.b.finds {
		if d.explains(f) {
			p.Explains = append(p.Explains, f.ID)
		}
	}
	for _, pod := range d.pods {
		if d.b.took[pod.uid] == nil {
			d.b.took[pod.uid] = d
		}
	}
	d.b.out = append(d.b.out, p)
	d.b.of[p] = d
	return p
}

// opsAfterLogs are the readings of a log that follow from a member going away for another reason.
var opsAfterLogs = []string{"crash", "unclean-restart", "unavailable", "partition", "quorum", "sst", "ist-fallback", "clean-stop", "desync", "observed-down",
	"mongo-member-down", "mongo-election", "psmdb-cr-initializing", "psmdb-rollout-stuck", "pxcop-reconcile", "pxcop-rollout", "pxcop-operator-silent", "pxcop-probe-restart",
	"gr-never-rejoined", "gr-stuck-recovery", "gr-join-timeout", "gr-election", "single-source", "source-", "quiet", "silent-reconnect", "psmdb-agent-down"}

func (d *opsDraft) explains(f *opsFinding) bool {
	if d.keys[f.ID] {
		return true
	}
	mine := f.Obj != nil && d.uids[orDefault(f.Obj.UID, k8sRefKey(f.Obj.Kind, f.Obj.NS, f.Obj.Name))]
	switch f.Group {
	case "cr":
		return mine && (f.comp == "" || d.comps[f.comp])
	case "operator":
		return slices.ContainsFunc(d.words, func(w string) bool { return strings.Contains(f.Detail, w) }) || mine && len(d.comps) > 0 && opsWaitsFor.MatchString(f.Detail)
	case "log":
		if !d.logs || !slices.Contains(opsAfterLogs, f.key) || d.Since > 0 && f.At > 0 && f.At < d.Since-(10*time.Minute).Milliseconds() {
			return false
		}
		return slices.ContainsFunc(d.pods, func(p *whyPod) bool {
			return slices.Contains(f.pods, p.uid) || strings.Contains(f.Detail, p.name)
		}) || f.Cluster != "" && f.Cluster == d.Cluster && (len(f.pods) == 0 || whyHas(f.key, "pxcop-", "psmdb-", "pgop-"))
	case "backup", "db", "cert", "lint", "collector", "galera":
		return false // only by name: a member that is down does not explain a failed backup by itself
	}
	return mine
}

// opsWaitsFor is an operator saying that it stands still because a pod or a component is not there.
var opsWaitsFor = regexp.MustCompile(`(?i)smart ?update|wait(?:ing)?(?: for)? pod|pod is not ready|wait limit|is not ready|not running|CrashLoopBackOff|ImagePull|unschedulable|timed? ?out waiting`)

// ---------------------------------------------------------------- times and words

// at writes a time as the sentences do: "13:12 UTC" on the capture's day, "19 Dec 02:00 UTC" before it.
func (b *opsBuild) at(ms int64) string {
	t, day := time.UnixMilli(ms).UTC(), b.c.At.UTC()
	switch {
	case t.Format("2006-01-02") == day.Format("2006-01-02"):
		return t.Format("15:04 UTC")
	case t.Year() == day.Year():
		return t.Format("2 Jan 15:04 UTC")
	}
	return t.Format("2 Jan 2006 15:04 UTC")
}

// sinceWords is " since 13:12 UTC", or nothing.
func (b *opsBuild) sinceWords(ms int64) string {
	if ms == 0 {
		return ""
	}
	return " since " + b.at(ms)
}

// opsMid makes a title fit in the middle of a sentence: a small first letter, unless the word is a name.
func opsMid(s string) string {
	w, _, _ := strings.Cut(s, " ")
	if w == "A" {
		return "a" + s[1:]
	}
	if len(w) < 2 || strings.ToLower(w[1:]) != w[1:] || strings.ContainsAny(w, "-0123456789/") {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

func opsTimesWord(n int) string {
	if n == 1 {
		return "once"
	}
	if n == 2 {
		return "twice"
	}
	return fmt.Sprintf("%d times", n)
}

func (b *opsBuild) obj(p *whyPod) *opsObj { return b.c.byUID[p.uid] }

// events are a pod's own. The newer collector leaves the uid out of the pod, and a pod that was made
// again under its name then shares the events of the one before: the newest event says which uid is it.
func (b *opsBuild) events(o *opsObj) []k8sEvent {
	l := b.c.Events(o)
	if o.Metadata.UID != "" || len(l) == 0 {
		return l
	}
	uid := ""
	for _, e := range l {
		if e.ObjUID != "" && uid == "" {
			uid = e.ObjUID
		}
	}
	return slices.DeleteFunc(slices.Clone(l), func(e k8sEvent) bool { return e.ObjUID != "" && e.ObjUID != uid })
}

// sorted groups things by a key, in the order of the keys.
func opsGrouped[T any](l []T, key func(T) string) (keys []string, by map[string][]T) {
	by = map[string][]T{}
	for _, x := range l {
		k := key(x)
		if k == "" {
			continue
		}
		if by[k] == nil {
			keys = append(keys, k)
		}
		by[k] = append(by[k], x)
	}
	sort.Strings(keys)
	return keys, by
}

// allPods are the pods outside the system's namespaces that no rule has explained yet.
func (b *opsBuild) freePods() (out []*whyPod) {
	for _, o := range b.c.Kind("Pod") {
		if p := b.w.podOf(o.k3dRawItem); b.took[p.uid] == nil {
			out = append(out, p)
		}
	}
	return out
}
