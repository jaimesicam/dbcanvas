package main

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// opsfinding.go: the symptoms of a capture, one by one, each with its object and the lines it was
// read from. What today's page says (computeOpFindings) is all here, read from the opened capture:
// ages are counted from the capture and not from now, and what a healthy cluster always shows is not
// a finding. opsproblem.go joins them.

// opsFinder collects findings.
type opsFinder struct {
	c    *opsCase
	w    *k8sWhyer
	out  []*opsFinding
	seen map[string]int
}

func opsFindingsOf(c *opsCase) []*opsFinding {
	f := &opsFinder{c: c, w: newK8sWhyer(c.Moment), seen: map[string]int{}}
	f.nodes()
	f.workloads()
	f.pods()
	f.resources()
	f.operators()
	f.backups()
	f.certs()
	f.claims()
	f.galera()
	f.schedules()
	f.budgets()
	f.rollouts()
	f.joins()
	f.logs()
	f.collector()
	sort.SliceStable(f.out, func(i, j int) bool { return opsSeverityRank[f.out[i].Severity] < opsSeverityRank[f.out[j].Severity] })
	return opsSome(f.out)
}

func (f *opsFinder) add(sev, group, key, title, detail string, o *opsRef, cites ...opsCite) *opsFinding {
	id := group
	if o != nil {
		id += ":" + strings.ToLower(o.Kind) + "/" + o.NS + "/" + o.Name
	}
	if key != "" {
		id += ":" + key
	}
	if f.seen[id]++; f.seen[id] > 1 {
		id = fmt.Sprintf("%s#%d", id, f.seen[id])
	}
	x := &opsFinding{ID: id, Severity: sev, Group: group, Title: title, Detail: strings.TrimSpace(detail), Obj: o, Evidence: cites, key: key}
	if o != nil {
		x.Cluster = f.c.ClusterOf(o)
	}
	for _, ct := range cites {
		if x.At == 0 || ct.At > 0 && ct.At < x.At {
			x.At = ct.At
		}
	}
	f.out = append(f.out, x)
	return x
}

// ---------------------------------------------------------------- nodes, workloads, pods

func (f *opsFinder) nodes() {
	for _, n := range f.w.allNodes() {
		o := f.c.Obj("Node", "", n.name)
		if n.lost() {
			ct := f.c.Cite(o, "status.conditions[type=Ready].status", "its Ready condition is "+n.ready.Status)
			ct.At = opsMS(n.ready.At)
			f.add("critical", "node", "ready", "Node "+n.name+" is not Ready",
				orDefault(n.ready.Message, "The kubelet does not report Ready; every pod on it is at risk."), o.Ref(), ct)
		}
		if n.cordon {
			f.add("warning", "node", "cordoned", "Node "+n.name+" is cordoned", "Marked unschedulable, so nothing new will land here.", o.Ref(),
				f.c.Cite(o, "spec.unschedulable", "it is marked unschedulable"))
		}
		for _, cd := range n.conds {
			if cd.Type == "Ready" || cd.Status != "True" || !opsNodeTrouble(cd.Type) {
				continue
			}
			ct := f.c.Cite(o, "status.conditions[type="+cd.Type+"].status", "the kubelet reports "+cd.Type)
			ct.At = opsMS(cd.At)
			f.add("warning", "node", cd.Type, "Node "+n.name+" is under "+cd.Type,
				orDefault(cd.Message, "The kubelet reports "+cd.Type+", which evicts or blocks pods."), o.Ref(), ct)
		}
	}
}

// opsNodeTrouble says whether a node condition is bad when it is True. Providers add conditions of
// their own ("EtcdIsVoter" is True on every healthy k3s server).
func opsNodeTrouble(t string) bool {
	return strings.HasSuffix(t, "Pressure") || t == "NetworkUnavailable" || strings.Contains(t, "Problem") || strings.Contains(t, "Deadlock") ||
		t == "ReadonlyFilesystem"
}

func (f *opsFinder) workloads() {
	for _, o := range f.c.Kind("Deployment", "StatefulSet") {
		r := whyReplicas(o.k3dRawItem)
		if r.ready >= r.want {
			continue
		}
		f.add("critical", "workload", "short", fmt.Sprintf("%s %s has %d of %d pods ready", o.Kind, o.Metadata.Name, r.ready, r.want),
			"The controller has not reached the number of pods it was asked for.", o.Ref(), opsReadyCites(f.c, o, r)...)
	}
}

func opsReadyCites(c *opsCase, o *opsObj, r whyScale) []opsCite {
	say := fmt.Sprintf("%d %s ready", r.ready, plural(r.ready, "pod is", "pods are"))
	if r.ready == 0 {
		say = "its status counts no ready pod"
	}
	return []opsCite{c.Cite(o, "status.readyReplicas", say), c.Cite(o, "spec.replicas", fmt.Sprintf("%d %s asked for", r.want, plural(r.want, "is", "are")))}
}

var opsCriticalPod = []string{"CrashLoopBackOff", "OOMKilled", "ImagePullBackOff", "ErrImagePull", "InvalidImageName", "ErrImageNeverPull",
	"CreateContainerConfigError", "CreateContainerError", "RunContainerError", "Unschedulable", "Evicted"}

func (f *opsFinder) pods() {
	for _, o := range f.c.Kind("Pod") {
		var kp k8sPod
		if json.Unmarshal(o.Raw, &kp) != nil {
			continue
		}
		reason, msg := podProblem(kp)
		p := f.w.podOf(o.k3dRawItem)
		if o.Metadata.DeletionTimestamp != "" && f.c.At.Sub(whyTime(o.Metadata.DeletionTimestamp)) > opsStuckAfter {
			f.add("critical", "pod", "terminating", "Pod "+p.name+" does not finish deleting", f.lead(o), o.Ref(),
				f.c.Cite(o, "metadata.deletionTimestamp", "it should have been gone by "+o.Metadata.DeletionTimestamp))
			continue
		}
		if reason == "" {
			continue
		}
		sev := "warning"
		if slices.Contains(opsCriticalPod, reason) {
			sev = "critical"
		}
		cites := opsPodCites(f.c, o, p, reason)
		c, state := opsPodContainer(p, reason)
		if t := c.LastState.Terminated; reason == "Restarting" && c.Ready && c.RestartCount < k8sRestartsMany && !(t.ExitCode != 0 && opsRecent(f.c, t) && !isSystemNamespace(p.ns)) {
			sev = "note"
		}
		if sev == "critical" && state == "last" {
			// It was killed once and has run or finished since: worth a line, not an alarm.
			if done := c.init && c.State.Terminated != nil && c.State.Terminated.ExitCode == 0; done || c.Ready && !opsRecent(f.c, c.LastState.Terminated) {
				sev = "warning"
			}
		}
		if strings.TrimSpace(msg) == "" {
			msg = f.lead(o)
		}
		for _, j := range f.c.From(o, edgeOwns) { // a try that failed, of a Job that has worked since
			if n, _ := j.Num("status.succeeded"); j.Kind == "Job" && n > 0 && p.st.Phase == "Failed" {
				sev, msg = "note", msg+". A later try of Job "+j.Metadata.Name+" worked."
			}
		}
		f.add(sev, "pod", reason, "Pod "+p.name+" is "+reason, k8sMaskText(whyCut(msg, 600)), o.Ref(), cites...)
	}
}

// lead is the States page's sentence about an object.
func (f *opsFinder) lead(o *opsObj) string {
	if y := f.w.why(k8sUID(o.k3dRawItem)); y != nil && !y.Healthy {
		return y.Lead
	}
	return ""
}

// opsStuckAfter is how long past its time a deletion counts as stuck.
const opsStuckAfter = 5 * time.Minute

// opsRecentKill is how long after a kill a container that runs again is still read as being killed.
const opsRecentKill = 30 * time.Minute

func opsRecent(c *opsCase, t *whyTerm) bool {
	return t != nil && c.At.Sub(whyTime(t.FinishedAt)) < opsRecentKill
}

// opsPodContainer is the container podProblem's reason was read from, and from which of its states.
func opsPodContainer(p *whyPod, reason string) (whyContSt, string) {
	for _, c := range p.conts {
		switch {
		case c.State.Waiting != nil && c.State.Waiting.Reason == reason:
			return c, "waiting"
		case reason == "OOMKilled" && c.LastState.Terminated != nil && c.LastState.Terminated.Reason == reason:
			return c, "last"
		case reason == "Error" && c.State.Terminated != nil && c.State.Terminated.ExitCode != 0:
			return c, "terminated"
		case reason == "Restarting" && c.RestartCount > 0 && c.LastState.Terminated != nil:
			return c, "last"
		}
	}
	return whyContSt{}, ""
}

// opsContPath is where a container's status is written in its pod.
func opsContPath(c whyContSt) string {
	if c.init {
		return "status.initContainerStatuses[name=" + c.Name + "]"
	}
	return "status.containerStatuses[name=" + c.Name + "]"
}

func opsPodCites(c *opsCase, o *opsObj, p *whyPod, reason string) []opsCite {
	ct, state := opsPodContainer(p, reason)
	at := opsContPath(ct)
	switch state {
	case "waiting":
		return []opsCite{c.Cite(o, at+".state.waiting.reason", "container "+ct.Name+" waits: "+reason)}
	case "terminated":
		return []opsCite{opsAtTime(c.Cite(o, at+".state.terminated.exitCode", fmt.Sprintf("container %s ended with exit code %d", ct.Name, ct.State.Terminated.ExitCode)), ct.State.Terminated.FinishedAt)}
	case "last":
		t := ct.LastState.Terminated
		return []opsCite{opsAtTime(c.Cite(o, at+".lastState.terminated.reason", fmt.Sprintf("the last run of container %s ended with exit code %d (%s)", ct.Name, t.ExitCode, orDefault(t.Reason, "no reason given"))), t.FinishedAt),
			c.Cite(o, at+".restartCount", fmt.Sprintf("it was restarted %s", whyTimes(ct.RestartCount)))}
	}
	if p.spec.NodeName == "" {
		cd, _ := whyCondition(p.conds, "PodScheduled")
		return []opsCite{opsAtTime(c.Cite(o, "status.conditions[type=PodScheduled].reason", "it is on no node"), cd.At)}
	}
	if cd, ok := whyCondition(p.conds, "Ready"); ok {
		return []opsCite{opsAtTime(c.Cite(o, "status.conditions[type=Ready].status", "its Ready condition is "+cd.Status), cd.At)}
	}
	return []opsCite{c.Cite(o, "status.phase", "its phase is "+p.st.Phase)}
}

func opsAtTime(ct opsCite, ts string) opsCite {
	ct.At = opsMS(ts)
	return ct
}

// ---------------------------------------------------------------- custom resources

// opsStatePath is the field a custom resource says its state in, and the word.
func opsStatePath(o *opsObj) (p, word string) {
	for _, k := range []string{"status.state", "status.status", "status.phase"} {
		if s, ok := o.Get(k).(string); ok && s != "" {
			return k, s
		}
	}
	return "", ""
}

// opsStateGood says whether a resource's word means that it is as it was asked to be.
func opsStateGood(word string) bool {
	switch strings.ToLower(word) {
	case "", "ready", "running", "healthy", "cluster in healthy state", "succeeded":
		return true
	}
	return false
}

func opsIsBackupKind(kind string) bool {
	k := strings.ToLower(kind)
	return strings.Contains(k, "backup") || strings.Contains(k, "restore")
}

func (f *opsFinder) resources() {
	comps := map[string]opCR{}
	for _, cr := range f.c.M.CRs {
		comps[strings.ToLower(cr.Kind)+"/"+cr.Namespace+"/"+cr.Name] = cr
	}
	for _, o := range f.c.Objs {
		if !k8sIsDatabaseKind(o.Kind) || len(k8sManagedGroups[k8sGroupOf(o.k3dRawItem)]) == 0 {
			continue
		}
		at, word := opsStatePath(o)
		if !opsStateGood(word) {
			sev := "critical"
			if strings.EqualFold(word, "paused") {
				sev = "warning"
			}
			msg := ""
			if st, ok := o.Get("status").(map[string]any); ok {
				msg = strings.Join(whyMessages(st), " ")
			}
			f.add(sev, "cr", "state", fmt.Sprintf("%s %s is %s", o.Kind, o.Metadata.Name, word),
				k8sMaskText(whyCut(orDefault(msg, "The operator has not brought this resource to ready."), 600)), o.Ref(), f.c.Cite(o, at, "its state is "+word))
		}
		// The newest error condition: PXC writes the same one again and again.
		var bad whyCond
		n, newest, ready := 0, "", ""
		for i, cd := range whyConditions(o.k3dRawItem) {
			newest = max(newest, cd.At)
			if strings.EqualFold(cd.Type, "ready") && cd.Status == "True" {
				ready = max(ready, cd.At)
			}
			if cd.Status == "True" && (cd.Type == "Error" || strings.EqualFold(cd.Reason, "ErrorReconcile")) && cd.At >= bad.At {
				bad, n = cd, i
			}
		}
		if bad.Type != "" && (!opsStateGood(word) || bad.At == newest) {
			sev := "critical"
			if word != "" && opsStateGood(word) || bad.At < ready {
				sev = "note" // it was ready after that; PSMDB leaves its last error in the list after the cluster is ready again
			}
			f.add(sev, "cr", "condition", fmt.Sprintf("%s %s reports %s", o.Kind, o.Metadata.Name, orDefault(bad.Reason, bad.Type)), k8sMaskText(whyCut(bad.Message, 600)), o.Ref(),
				opsAtTime(f.c.Cite(o, fmt.Sprintf("status.conditions[%d].message", n), "the operator wrote an error into its status"), bad.At))
		}
		for _, cp := range comps[strings.ToLower(o.Kind)+"/"+o.Metadata.Namespace+"/"+o.Metadata.Name].Components {
			if cp.Size > 0 && cp.Ready < cp.Size {
				at := "status." + strings.ReplaceAll(cp.Name, "/", ".")
				say := fmt.Sprintf("the operator's status counts %d of %d ready", cp.Ready, cp.Size)
				if o.Get(at+".ready") == nil {
					say = fmt.Sprintf("the operator's status counts none of %d as ready", cp.Size)
				}
				x := f.add("warning", "cr", cp.Name, fmt.Sprintf("%s %s: %s is %d/%d", o.Kind, o.Metadata.Name, cp.Name, cp.Ready, cp.Size),
					"The operator's own status says this component is short.", o.Ref(), f.c.Cite(o, at+".ready", say))
				x.comp = path.Base(cp.Name)
			}
		}
	}
}

// ---------------------------------------------------------------- the operator's log

// opsOpErrors are the operators' error messages, grouped: the Operator part's when it is there, and
// a plain reading of the log otherwise.
func opsOpErrors(c *opsCase) map[*opsObj][]opsMsgGroup {
	return opsMemo(c, "opgroups", func() map[*opsObj][]opsMsgGroup {
		out := map[*opsObj][]opsMsgGroup{}
		for _, op := range c.OperatorView().Operators {
			if o := c.ByRef(op.Obj); o != nil {
				for _, g := range op.Groups {
					if strings.EqualFold(g.Level, "error") {
						out[o] = append(out[o], g)
					}
				}
			}
		}
		if len(out) > 0 {
			return out
		}
		for _, m := range c.M.Operators {
			if o := c.Obj("Pod", m.Namespace, m.Pod); o != nil {
				out[o] = opsReadOpLog(c, m.Namespace, m.Pod)
			}
		}
		return out
	})
}

var (
	opsOpObjRe   = regexp.MustCompile(`"(\w+)": ?\{"name": ?"([^"]+)", ?"namespace": ?"([^"]*)"\}`)
	opsOpErrRe   = regexp.MustCompile(`"error": ?"((?:[^"\\]|\\.)*)"`)
	opsOpMsgRe   = regexp.MustCompile(`"msg": ?"((?:[^"\\]|\\.)*)"`)
	opsOpTimeRe  = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d:?\d\d)`)
	opsOpVaryRe  = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|\b\d+(?:\.\d+)*(?:m?s|%)?\b|0x[0-9a-f]+`)
	opsOpJSONLvl = regexp.MustCompile(`"level": ?"(error|dpanic|panic|fatal)"`)
)

// opsOpLogFiles are the files an operator pod's own log is in, whichever layout.
func opsOpLogFiles(c *opsCase, ns, pod string) (out []string) {
	for name := range c.Files {
		p := strings.Split(name, "/")
		if len(p) == 3 && p[0] == ns && p[1] == pod && (p[2] == "logs.txt" || strings.HasSuffix(p[2], ".log") && (strings.Contains(p[2], "operator") || p[2] == "manager.log")) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func opsReadOpLog(c *opsCase, ns, pod string) []opsMsgGroup {
	by := map[string]*opsMsgGroup{}
	var order []string
	for _, file := range opsOpLogFiles(c, ns, pod) {
		t := c.Text(file)
		for i := range t.Len() {
			if raw := t.Raw(i); raw == "" || raw[0] != '{' && raw[0] != 'E' && !whyHas(raw, "\tERROR\t", "\tDPANIC\t", "\tFATAL\t") || raw[0] == '{' && !opsOpJSONLvl.MatchString(raw) {
				continue // most lines are no errors, and need no mask
			}
			l, msg := t.At(i), ""
			cols := strings.Split(l, "\t")
			switch {
			case len(cols) >= 3 && (cols[1] == "ERROR" || cols[1] == "DPANIC" || cols[1] == "FATAL"):
				msg = cols[2]
			case strings.HasPrefix(l, "{") && opsOpJSONLvl.MatchString(l):
				if m := opsOpMsgRe.FindStringSubmatch(l); m != nil {
					msg = m[1]
				}
			case len(l) > 5 && l[0] == 'E' && strings.Trim(l[1:5], "0123456789") == "" && strings.Contains(l, "] "):
				msg = l[strings.Index(l, "] ")+2:]
			default:
				continue
			}
			if m := opsOpErrRe.FindStringSubmatch(l); m != nil {
				if e := strings.ReplaceAll(strings.ReplaceAll(m[1], `\"`, `"`), `\n`, " "); msg == "" || msg == "Reconciler error" {
					msg = e
				} else {
					msg += ": " + e
				}
			}
			g := by[opsOpVaryRe.ReplaceAllString(msg, "#")]
			if g == nil {
				key := opsOpVaryRe.ReplaceAllString(msg, "#")
				g = &opsMsgGroup{ID: fmt.Sprintf("m%d", len(by)+1), Sig: key, Level: "error", Message: whyCut(msg, 500)}
				if m := opsOpObjRe.FindStringSubmatch(l); m != nil {
					g.Obj = &opsRef{Kind: m[1], NS: m[3], Name: m[2]}
					if o := c.ByRef(g.Obj); o != nil {
						g.Obj = o.Ref()
					}
					g.Cluster = c.ClusterOf(g.Obj)
				}
				by[key] = g
				order = append(order, key)
			}
			g.Count++
			if t := opsMS(opsOpTimeRe.FindString(l)); t > 0 {
				if g.First == 0 {
					g.First = t
				}
				g.Last = t
			}
			mark := msg
			if len(mark) > 60 {
				mark = mark[:60]
			}
			ct := c.CiteLine(file, i+1, mark, "the operator's log")
			ct.At = g.Last
			g.Cite = &ct
		}
	}
	out := make([]opsMsgGroup, 0, len(order))
	for _, k := range order {
		out = append(out, *by[k])
	}
	return out
}

// opsBenignOp are errors every operator writes when two writes cross or something is a moment early:
// the next pass does it.
var opsBenignOp = regexp.MustCompile(`(?i)the object has been modified|already exists|context canceled|leader election lost|StorageError: invalid object`)

// opsOpLive says whether an operator's error is one it still fails on: repeated, written near the
// capture, and not followed by the resource being ready.
func opsOpLive(c *opsCase, g opsMsgGroup) bool {
	if g.Count < 3 || opsBenignOp.MatchString(g.Message) || g.Last > 0 && c.At.UnixMilli()-g.Last > (15*time.Minute).Milliseconds() {
		return false
	}
	if o := c.ByRef(g.Obj); o != nil && g.Last > 0 {
		if _, word := opsStatePath(o); word != "" && opsStateGood(word) {
			for _, cd := range whyConditions(o.k3dRawItem) {
				if strings.EqualFold(cd.Type, "ready") && cd.Status == "True" && opsMS(cd.At) >= g.Last {
					return false
				}
			}
		}
	}
	// An error that did not come when its next try was due is over. A steady one comes with its rhythm; one
	// with a growing delay waits twice as long each time, which is about as long as all the tries before.
	if n := int64(g.Count); g.First > 0 && g.Last > 0 {
		due := 5 * (g.Last - g.First) / (n - 1)
		if strings.Contains(g.Backoff, "growing") {
			due = 2 * (g.Last - g.First)
		}
		if c.At.UnixMilli()-g.Last > max((2*time.Minute).Milliseconds(), due) {
			return false
		}
	}
	// A refusal stands in the resource's own status for as long as it lasts.
	if o := c.ByRef(g.Obj); o != nil && k8sIsDatabaseKind(o.Kind) && whyHas(g.Message, "check safe defaults", " options: ") {
		if _, word := opsStatePath(o); word != "" && !strings.EqualFold(word, "error") {
			return false
		}
	}
	return true
}

var opsDBOperatorImage = regexp.MustCompile(`(?i)percona|everest|cloudnative-?pg|cnpg|crunchy|postgres-operator|mysql-operator|mongodb-.*operator`)

// opsRunsDatabases: the operator is one of a database, or OpenEverest. What another one writes (OLM's
// own, a network's) stays a finding: it may be a pointer, and it is no problem of a database.
func opsRunsDatabases(o *opsObj) bool {
	if whyHas(o.Metadata.Name, "olm-operator", "catalog-operator", "packageserver") {
		return false
	}
	for _, x := range opsList(o.Get("spec.containers")) {
		if img, _ := x["image"].(string); opsDBOperatorImage.MatchString(img) {
			return true
		}
	}
	return opsDBOperatorImage.MatchString(o.Metadata.Name)
}

func (f *opsFinder) operators() {
	groups := opsOpErrors(f.c)
	pods := make([]*opsObj, 0, len(groups))
	for o := range groups {
		pods = append(pods, o)
	}
	sort.Slice(pods, func(i, j int) bool { return pods[i].Metadata.Name < pods[j].Metadata.Name })
	for _, o := range pods {
		ours := opsRunsDatabases(o)
		l := slices.Clone(groups[o])
		sort.SliceStable(l, func(i, j int) bool { return l[i].Count > l[j].Count })
		for i, g := range l {
			if i == 8 {
				break // the rest is on the Operator tab
			}
			sev := "warning"
			switch {
			case ours && opsOpLive(f.c, g):
				sev = "critical"
			case opsBenignOp.MatchString(g.Message) || g.Count < 3 && g.Last > 0 && f.c.At.UnixMilli()-g.Last > (15*time.Minute).Milliseconds() || f.young(g.Last):
				sev = "note"
			}
			ref := g.Obj
			if ref == nil {
				ref = o.Ref()
			}
			var cites []opsCite
			if g.Cite != nil {
				cites = append(cites, *g.Cite)
			}
			x := f.add(sev, "operator", g.ID, "The operator logged an error "+whyTimes(max(1, g.Count)), k8sMaskText(g.Message), ref, cites...)
			x.At = g.First
			x.live = ours && opsOpLive(f.c, g)
			if g.Cluster != "" {
				x.Cluster = g.Cluster
			}
		}
	}
}

// young says that a time lies in the first minutes of the capture's oldest cluster, when everything
// asks for what is still being made.
func (f *opsFinder) young(ms int64) bool {
	born := opsMemo(f.c, "born", func() int64 {
		var first int64
		take := func(t int64) {
			if t > 0 && (first == 0 || t < first) {
				first = t
			}
		}
		for _, cl := range f.c.Clusters() {
			o := f.c.ByRef(cl.Obj)
			if o == nil {
				continue
			}
			take(o.Created())
			for _, cd := range whyConditions(o.k3dRawItem) {
				if strings.EqualFold(cd.Type, "ready") || strings.EqualFold(cd.Type, "tls") || strings.HasPrefix(cd.Type, "TLS") || strings.HasPrefix(cd.Type, "PGBackRestRepoHost") {
					take(opsMS(cd.At))
				}
			}
		}
		return first
	})
	return born > 0 && ms > 0 && ms < born+(5*time.Minute).Milliseconds()
}

// ---------------------------------------------------------------- backups

func (f *opsFinder) backups() {
	c := f.c
	for _, x := range opsBackupsIn(c) {
		o, b := x.o, x.b
		what := "Backup"
		if b.Restore {
			what = "Restore"
		}
		at, _ := opsStatePath(o)
		cite := c.Cite(o, orDefault(at, "status"), "its state is "+orDefault(b.State, "not written"))
		cite.At = opsMS(firstNonEmpty(b.Completed, b.Started))
		if backupFailed(b.State) {
			cites := []opsCite{cite}
			if b.Error != "" {
				cites = append(cites, c.Cite(o, "status.error", "the operator's reason"))
			}
			f.add("critical", "backup", "failed", what+" "+b.Name+" failed", k8sMaskText(orDefault(b.Error, "The operator reported state "+b.State+".")), o.Ref(), cites...)
			continue
		}
		if !backupRunning(b.State) && !strings.EqualFold(b.State, "suspended") {
			continue
		}
		bad, pods := opsBackupPods(c, f.w, o)
		f.add("note", "backup", "running", what+" "+b.Name+" is "+b.State, strings.TrimSpace(b.Destination+" "+b.Storage), o.Ref(), cite)
		if len(bad) > 0 && backupRunning(b.State) {
			cites := []opsCite{cite}
			for _, p := range bad[:min(3, len(bad))] {
				cites = append(cites, opsBadPodCite(c, p))
			}
			sev := "critical"
			if len(bad) == 1 && pods > 1 {
				sev = "warning" // the next try is under way
			}
			f.add(sev, "backup", "pods", fmt.Sprintf("Backup %s says %s, but %d of its %d %s failed", b.Name, b.State, len(bad), pods, plural(pods, "pod has", "pods have")),
				"The operator retries the job, so the resource stays in a running state while every attempt fails. Pods: "+whyList(whyPodNames(bad), 6), o.Ref(), cites...)
		}
	}
	for _, l := range c.M.BackupLogs {
		if len(l.Errors) == 0 {
			continue
		}
		file := l.Namespace + "/" + l.Pod + "/var/lib/mysql/" + l.File
		if len(c.Files[file]) == 0 {
			for name := range c.Files {
				if strings.HasPrefix(name, l.Namespace+"/"+l.Pod+"/") && path.Base(name) == l.File {
					file = name
				}
			}
		}
		var cites []opsCite
		for i, e := range l.Errors {
			if i == 3 {
				break
			}
			cites = append(cites, c.CiteText(file, strings.TrimSuffix(e, "…"), "the backup's own log"))
		}
		ref := &opsRef{Kind: "Pod", NS: l.Namespace, Name: l.Pod}
		if o := c.ByRef(ref); o != nil {
			ref = o.Ref()
		}
		f.add("critical", "backup", l.File, l.File+" on "+l.Pod+" reports errors", k8sMaskText(strings.Join(l.Errors, "\n")), ref, cites...)
	}
}

// opsBak is a backup or restore of the capture, whichever operator wrote it.
type opsBak struct {
	o *opsObj
	b opBackup
}

// opsBackupsIn reads them from the objects: the operators do not agree on where the state, the reason
// and the times are.
func opsBackupsIn(c *opsCase) []opsBak {
	return opsMemo(c, "problembackups", func() (out []opsBak) {
		pick := func(o *opsObj, paths ...string) string {
			for _, p := range paths {
				if s := o.Str(p); s != "" {
					return s
				}
			}
			return ""
		}
		for _, o := range c.Objs {
			k := strings.ToLower(o.Kind)
			if len(k8sManagedGroups[k8sGroupOf(o.k3dRawItem)]) == 0 || strings.HasPrefix(k, "scheduled") || !strings.HasSuffix(k, "backup") && !strings.HasSuffix(k, "restore") {
				continue
			}
			_, state := opsStatePath(o)
			out = append(out, opsBak{o, opBackup{Kind: o.Kind, Namespace: o.Metadata.Namespace, Name: o.Metadata.Name, State: state, Restore: strings.HasSuffix(k, "restore"),
				Storage: pick(o, "status.storageName", "spec.storageName", "spec.backupStorageName", "spec.repoName"), Destination: pick(o, "status.destination", "status.destinationPath"),
				Started:   pick(o, "status.start", "status.startedAt", "status.created", "status.reconciliationStartedAt", "metadata.creationTimestamp"),
				Completed: pick(o, "status.completed", "status.stoppedAt", "status.completedAt", "status.reconciliationTerminatedAt", "status.lastTransition"),
				Error:     strings.ReplaceAll(pick(o, "status.error", "status.comments", "status.message", "status.stateDescription"), `\"`, `"`)}})
		}
		return out
	})
}

// opsBackupPods are the pods that did a backup's work: how many, and those that failed.
func opsBackupPods(c *opsCase, w *k8sWhyer, b *opsObj) (bad []*whyPod, all int) {
	seen := map[string]bool{}
	take := func(p *whyPod) {
		if seen[p.uid] {
			return
		}
		seen[p.uid] = true
		all++
		if opsPodBroken(p) {
			bad = append(bad, p)
		}
	}
	for _, j := range append(c.From(b, edgeMadeBy), c.To(b, edgeOwns)...) {
		for _, p := range w.podsUnder(k8sUID(j.k3dRawItem)) {
			take(p)
		}
	}
	for _, o := range c.Kind("Pod") {
		if o.Metadata.Namespace == b.Metadata.Namespace && strings.HasPrefix(o.Metadata.Name, "xb-"+b.Metadata.Name) {
			take(w.podOf(o.k3dRawItem))
		}
	}
	return bad, all
}

// opsPodBroken says that a pod failed, or keeps failing.
func opsPodBroken(p *whyPod) bool {
	if p.st.Phase == "Failed" {
		return true
	}
	for _, c := range p.conts {
		if t := c.State.Terminated; t != nil && t.ExitCode != 0 || c.RestartCount > 0 && c.LastState.Terminated != nil && c.LastState.Terminated.ExitCode != 0 && !c.Ready {
			return true
		}
		if wt := c.State.Waiting; wt != nil && wt.Reason != "" && wt.Reason != "ContainerCreating" && wt.Reason != "PodInitializing" {
			return true
		}
	}
	return false
}

func opsBadPodCite(c *opsCase, p *whyPod) opsCite {
	o := c.byUID[p.uid]
	for _, x := range p.conts {
		at := opsContPath(x)
		if t := x.State.Terminated; t != nil && t.ExitCode != 0 {
			return opsAtTime(c.Cite(o, at+".state.terminated.exitCode", fmt.Sprintf("pod %s: container %s ended with exit code %d", p.name, x.Name, t.ExitCode)), t.FinishedAt)
		}
		if t := x.LastState.Terminated; t != nil && t.ExitCode != 0 {
			return opsAtTime(c.Cite(o, at+".lastState.terminated.exitCode", fmt.Sprintf("pod %s: the last run of container %s ended with exit code %d", p.name, x.Name, t.ExitCode)), t.FinishedAt)
		}
		if wt := x.State.Waiting; wt != nil && wt.Reason != "" {
			return c.Cite(o, at+".state.waiting.reason", "pod "+p.name+": container "+x.Name+" waits: "+wt.Reason)
		}
	}
	return c.Cite(o, "status.phase", "pod "+p.name+" is "+p.st.Phase)
}

func (f *opsFinder) schedules() {
	for _, sc := range f.c.M.Schedules {
		if o := f.c.Obj("CronJob", sc.Namespace, sc.Name); sc.Suspended && o != nil {
			f.add("warning", "schedule", "suspended", "Scheduled job "+sc.Name+" is suspended", "Schedule "+sc.Schedule+" will not fire while it is suspended.", o.Ref(),
				f.c.Cite(o, "spec.suspend", "it is suspended"), f.c.Cite(o, "spec.schedule", "its schedule"))
		}
	}
}

// ---------------------------------------------------------------- certificates

// opsFindCerts are the capture's certificates: the Security part's rows, or a plain reading.
func opsFindCerts(c *opsCase) []opsCertRow {
	if l := c.Security().Certs; len(l) > 0 {
		return l
	}
	return opsMemo(c, "certrows", func() []opsCertRow { return opsReadCerts(c) })
}

func opsReadCerts(c *opsCase) (out []opsCertRow) {
	names := make([]string, 0, 8)
	for name := range c.Files {
		if p := strings.Split(name, "/"); len(p) == 2 && !strings.Contains(p[1], ".yaml") && strings.Contains(string(c.Files[name]), "Certificate:") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		ns, secret, _ := strings.Cut(name, "/")
		entry := ""
		row := opsCertRow{}
		for i, l := range strings.Split(string(c.Files[name]), "\n") {
			t := strings.TrimSpace(l)
			switch {
			case strings.HasPrefix(t, "--- Decoded "):
				entry = strings.TrimSuffix(strings.TrimPrefix(t, "--- Decoded "), " ---")
			case l == t && certEntryRe.MatchString(t):
				entry = t
			case strings.HasPrefix(t, "Certificate:"):
				row = opsCertRow{Secret: secret, NS: ns, Entry: entry, Cluster: c.ClusterOf(&opsRef{Kind: "Secret", NS: ns, Name: secret})}
			}
			if m := certSubjectRe.FindStringSubmatch(l); m != nil && row.Subject == "" {
				row.Subject = strings.TrimSpace(m[1])
			}
			if m := certIssuerRe.FindStringSubmatch(l); m != nil && row.Issuer == "" {
				row.Issuer = strings.TrimSpace(m[1])
			}
			m := certNotAfterRe.FindStringSubmatch(l)
			if m == nil || row.Secret == "" {
				continue
			}
			at, err := time.Parse("Jan _2 15:04:05 2006 MST", strings.TrimSpace(m[1]))
			if err != nil {
				continue
			}
			row.NotAfter, row.Days = at.UnixMilli(), int(at.Sub(c.At).Hours()/24)
			row.Tone = "good"
			if at.Before(c.At) {
				row.Tone, row.Days = "bad", min(-1, row.Days)
			} else if row.Days <= opsCertSoon {
				row.Tone = "warn"
			}
			ct := c.CiteLine(name, i+1, strings.TrimSpace(m[0]), "when "+orDefault(entry, "the certificate")+" ends")
			row.Cite = &ct
			out = append(out, row)
			row = opsCertRow{}
		}
	}
	return out
}

// opsCertSoon is how many days before its end a certificate is worth a word.
const opsCertSoon = 30

func (f *opsFinder) certs() {
	for _, r := range opsFindCerts(f.c) {
		if r.NotAfter == 0 || r.Days > opsCertSoon {
			continue
		}
		when := time.UnixMilli(r.NotAfter).UTC().Format("2 Jan 2006 15:04 UTC")
		sev, title := "warning", fmt.Sprintf("Certificate %s/%s ends in %d %s", r.Secret, r.Entry, r.Days, plural(r.Days, "day", "days"))
		if r.Days < 0 {
			sev, title = "critical", "Certificate "+r.Secret+"/"+r.Entry+" has expired"
		}
		var cites []opsCite
		if r.Cite != nil {
			cites = append(cites, *r.Cite)
		}
		x := f.add(sev, "cert", r.Entry, title, "Not valid after "+when+".", &opsRef{Kind: "Secret", NS: r.NS, Name: r.Secret}, cites...)
		if r.Cluster != "" {
			x.Cluster = r.Cluster
		}
	}
}

// ---------------------------------------------------------------- storage, Galera, budgets, rollouts

func (f *opsFinder) claims() {
	for _, o := range f.c.Kind("PersistentVolumeClaim") {
		ph := o.Str("status.phase")
		switch {
		case ph != "" && ph != "Bound":
			sev := "critical"
			if ph == "Pending" && len(f.c.To(o, edgeMounts)) == 0 && len(f.c.From(o, edgeMounts)) == 0 {
				sev = "note" // left over, or made ahead: no pod waits for it
			}
			f.add(sev, "storage", "phase", "PersistentVolumeClaim "+o.Metadata.Name+" is "+ph,
				orDefault(f.lead(o), "Asked for "+o.Str("spec.resources.requests.storage")+" from storage class "+orDefault(o.Str("spec.storageClassName"), "(default)")+"."),
				o.Ref(), f.c.Cite(o, "status.phase", "it is "+ph))
		case whyQty("storage", o.Str("spec.resources.requests.storage")) > whyQty("storage", o.Str("status.capacity.storage")) && ph == "Bound" && o.Str("status.capacity.storage") != "":
			f.add("warning", "storage", "resize", "PersistentVolumeClaim "+o.Metadata.Name+" waits to grow", f.lead(o), o.Ref(),
				f.c.Cite(o, "spec.resources.requests.storage", "it asks for "+o.Str("spec.resources.requests.storage")), f.c.Cite(o, "status.capacity.storage", "it has "+o.Str("status.capacity.storage")))
		}
	}
}

// galera: a member that runs always has seqno -1 and is not safe to bootstrap from, so both are read
// only of members that do not serve.
func (f *opsFinder) galera() {
	c := f.c
	by := map[string][]opGalera{}
	var order []string
	for _, g := range c.M.Galera {
		id := c.ClusterOf(&opsRef{Kind: "Pod", NS: g.Namespace, Name: g.Pod})
		if by[id] == nil {
			order = append(order, id)
		}
		by[id] = append(by[id], g)
	}
	for _, id := range order {
		up, safe := false, false
		var down []opGalera
		for _, g := range by[id] {
			o := c.Obj("Pod", g.Namespace, g.Pod)
			if o != nil && k8sPodReady(o.k3dRawItem) {
				up = true
			} else {
				down = append(down, g)
			}
			safe = safe || g.SafeToBootstrap
		}
		var cites []opsCite
		for _, g := range by[id] {
			cites = append(cites, opsGaleraCite(c, g, "safe_to_bootstrap:"))
		}
		if !up && !safe {
			ref := &opsRef{Kind: "Pod", NS: by[id][0].Namespace, Name: by[id][0].Pod}
			if cl := c.Cluster(id); cl != nil && cl.Obj != nil {
				ref = cl.Obj
			}
			f.add("warning", "galera", "bootstrap", "No PXC member is marked safe to bootstrap",
				"Every member's grastate.dat has safe_to_bootstrap: 0. If the cluster is fully stopped it will not start on its own: the member with the highest seqno has to be started first, on purpose.", ref, cites...)
		}
		for _, g := range down {
			if g.Seqno == "-1" && !g.SafeToBootstrap {
				ref := &opsRef{Kind: "Pod", NS: g.Namespace, Name: g.Pod}
				if o := c.ByRef(ref); o != nil {
					ref = o.Ref()
				}
				f.add("note", "galera", "seqno", g.Pod+" has no recorded seqno",
					"grastate.dat shows seqno: -1: the member did not stop cleanly. Its position can only be found with mysqld --wsrep-recover.", ref, opsGaleraCite(c, g, "seqno:"))
			}
		}
	}
}

func opsGaleraCite(c *opsCase, g opGalera, key string) opsCite {
	file := g.Namespace + "/" + g.Pod + "/var/lib/mysql/grastate.dat"
	return c.CiteText(file, key, g.Pod+"'s saved state")
}

func (f *opsFinder) budgets() {
	for _, o := range f.c.Kind("PodDisruptionBudget") {
		if isSystemNamespace(o.Metadata.Namespace) {
			continue
		}
		left, ok := o.Num("status.disruptionsAllowed")
		ok1, _ := o.Num("status.currentHealthy")
		want, _ := o.Num("status.desiredHealthy")
		expect, _ := o.Num("status.expectedPods")
		if !ok || left > 0 || expect == 0 {
			continue
		}
		if o.Metadata.Labels["cnpg.io/cluster"] != "" || len(f.c.From(o, edgeOwns)) > 0 && f.c.From(o, edgeOwns)[0].Kind == "Cluster" {
			continue // CloudNativePG means it so, and moves the primary itself when a node is drained
		}
		if ok1 >= expect && ok1 > 0 { // every pod is well, and still none may go: the budget itself
			f.add("warning", "budget", "never", "PodDisruptionBudget "+o.Metadata.Name+" never allows a disruption",
				"All of its pods are healthy and none may be taken away. A node drain will wait for ever.", o.Ref(), f.c.Cite(o, "status.disruptionsAllowed", "no disruption is allowed"))
			continue
		}
		f.add("warning", "budget", "blocked", "PodDisruptionBudget "+o.Metadata.Name+" allows no disruptions",
			fmt.Sprintf("%d healthy, and %d must stay. A node drain will wait for this.", int(ok1), int(want)), o.Ref(),
			f.c.Cite(o, "status.disruptionsAllowed", "no disruption is allowed"), f.c.Cite(o, "status.currentHealthy", fmt.Sprintf("%d pods are healthy", int(ok1))))
	}
}

// opsUnfinished says that a rollout has not reached every pod. Where the operator restarts pods
// itself (OnDelete), currentRevision stays the old one for ever and says nothing.
func opsUnfinished(r whyScale) bool {
	return r.current != "" && r.update != "" && r.current != r.update && r.updated < r.want
}

func (f *opsFinder) rollouts() {
	for _, o := range f.c.Kind("StatefulSet") {
		if r := whyReplicas(o.k3dRawItem); opsUnfinished(r) {
			f.add("warning", "rollout", "partial", fmt.Sprintf("The rollout of %s has reached %d of %d pods", o.Metadata.Name, r.updated, r.want),
				"The rest still run the revision before.", o.Ref(), f.c.Cite(o, "status.updatedReplicas", fmt.Sprintf("%d of %d pods have the new revision", r.updated, r.want)), f.c.Cite(o, "status.updateRevision", "the new revision"))
		}
	}
	for _, o := range f.c.Kind("Deployment") {
		stuck := 0
		var cites []opsCite
		for _, rs := range f.c.To(o, edgeOwns) {
			want, _ := rs.Num("spec.replicas")
			if have, _ := rs.Num("status.replicas"); strings.EqualFold(rs.Kind, "ReplicaSet") && want == 0 && have > 0 {
				stuck++
				cites = append(cites, f.c.Cite(rs, "status.replicas", "it was scaled to 0 and still has pods"))
			}
		}
		if stuck > 0 {
			f.add("warning", "rollout", "stale", fmt.Sprintf("%s has %d stale %s still holding pods", o.Metadata.Name, stuck, plural(stuck, "revision", "revisions")),
				"A ReplicaSet scaled to zero that still has pods is a rollout that did not finish.", o.Ref(), cites...)
			continue
		}
		if cd, ok := whyCondition(whyConditions(o.k3dRawItem), "Progressing"); ok && cd.Status == "False" {
			f.add("warning", "rollout", "progress", "The rollout of "+o.Metadata.Name+" does not get on", cd.Message, o.Ref(),
				opsAtTime(f.c.Cite(o, "status.conditions[type=Progressing].status", orDefault(cd.Reason, "it does not progress")), cd.At))
		}
	}
}

// joins are what the Database tab finds where Kubernetes and the database do not agree.
func (f *opsFinder) joins() {
	seen := map[string]bool{}
	for _, v := range f.c.DB() {
		for _, j := range v.Joins {
			if j.Tone != "bad" && j.Tone != "warn" {
				continue
			}
			sev := "warning"
			if j.Tone == "bad" {
				sev = "critical"
			}
			if j.Obj != nil { // OpenEverest's cluster and the operator's below it have the same members
				if k := j.Rule + "|" + k8sRefKey(j.Obj.Kind, j.Obj.NS, j.Obj.Name); seen[k] {
					continue
				} else {
					seen[k] = true
				}
			}
			x := f.add(sev, "db", j.Rule, whyCut(j.Reading, 160), "Kubernetes says: "+j.K8s+". The database says: "+j.DB+".", j.Obj, j.Cites...)
			x.Cluster = orDefault(x.Cluster, v.Cluster)
		}
	}
}

// ---------------------------------------------------------------- logs, and the collector's own

// opsSourcePod is the pod a log source came from, nil for the events.
func opsSourcePod(c *opsCase, s lsSource) *opsObj {
	ns, pod, ok := strings.Cut(s.Origin, "/")
	if !ok {
		return nil
	}
	return c.Obj("Pod", ns, pod)
}

func (f *opsFinder) logs() {
	b, l := f.c.Logs(), f.c.M.Logs
	if l == nil {
		return
	}
	by := map[string]lsFinding{}
	for _, x := range b.Finding {
		by[x.Title] = x
	}
	var blank []opsCite
	for _, d := range l.Findings {
		x := by[d.Title]
		if x.Sev == lsSevOK {
			continue // good news is not a finding
		}
		if strings.HasPrefix(x.ID, "source-unrecognised") { // about a file, not about the cluster: one line for all
			if len(x.Sources) == 1 && x.Sources[0] < len(b.Sources) {
				blank = append(blank, opsCite{Claim: "no record that Log Summary knows", File: f.c.LogFile(b.Sources[x.Sources[0]].Name), Line: 1})
			}
			continue
		}
		sev, group := "warning", "log"
		if d.Severity == lsSevInfo || strings.HasSuffix(x.ID, "-settings") || x.ID == "disjoint" || x.At > 0 && f.young(int64(x.At*1000)) || opsNotAsked(f.c, x.ID) {
			sev = "note"
		}
		if strings.HasSuffix(x.ID, "-invisible") || x.ID == "flow-control" && len(x.Events) == 0 {
			group = "collector" // what a log can never say
		}
		// Whose log it is: one pod, or one cluster.
		var ref *opsRef
		cluster, many := "", false
		var pods []string
		for _, i := range x.Sources {
			if i < 0 || i >= len(b.Sources) {
				continue
			}
			if ns := b.Sources[i].Origin; !strings.Contains(ns, "/") && cluster == "" { // a namespace's events
				cluster = f.c.ClusterOf(&opsRef{Kind: "Event", NS: ns})
			}
			if o := opsSourcePod(f.c, b.Sources[i]); o != nil {
				if !slices.Contains(pods, k8sUID(o.k3dRawItem)) {
					pods = append(pods, k8sUID(o.k3dRawItem))
				}
				ref = o.Ref()
				id := f.c.ClusterOf(ref)
				if id == "" && opsIsOperator(o) {
					all := f.c.Clusters()
					if len(all) != 1 {
						continue
					}
					id = all[0].ID // its log is about the one cluster there is
				}
				many = many || cluster != "" && id != cluster
				cluster = id
			}
		}
		if len(pods) != 1 {
			ref = nil
		}
		var cites []opsCite
		for _, n := range x.Events {
			if n > 0 && n <= len(b.Events) && len(cites) < 3 {
				e := b.Events[n-1]
				cites = append(cites, f.c.CiteLog(e, orDefault(e.Meaning, e.Label)))
			}
		}
		y := f.add(sev, group, orDefault(x.ID, "startup"), d.Title, d.Detail, ref, cites...)
		if y.At = int64(x.At * 1000); y.At == 0 && len(cites) > 0 {
			y.At = cites[0].At
		}
		y.pods = pods
		if cluster != "" && !many {
			y.Cluster = cluster
		}
	}
	if n := len(blank); n > 0 {
		f.add("note", "collector", "blank", fmt.Sprintf("%d of %d logs hold no record that is read here", n, len(b.Sources)),
			"Start-up scripts, side containers and proxies write lines without a level or a time. They are on the Files tab as they are.", nil, blank[:min(5, n)]...)
	}
	for _, d := range f.c.M.Findings {
		if strings.HasPrefix(d.Title, "No ") && strings.HasSuffix(d.Title, "in this capture") {
			ns, name, _ := strings.Cut(d.Where, "/")
			if o := f.c.Obj("Pod", ns, name); o != nil && len(f.c.Files[ns+"/"+name+"/logs.log"]) == 0 { // the newer collector keeps the log collector's own file
				f.add("note", "collector", "serverlog", d.Title, d.Detail, o.Ref())
			}
		}
	}
}

func (f *opsFinder) collector() {
	var starting, other []opsCite
	for i, l := range f.c.Lines("errors.txt") {
		t := strings.TrimSpace(l)
		if t == "" || !(strings.Contains(t, "level=error") || strings.HasPrefix(t, "error:") || strings.HasPrefix(t, "stderr:") || strings.HasPrefix(t, "exit status") || strings.HasPrefix(t, "signal:")) {
			continue
		}
		switch {
		case strings.Contains(t, "PodInitializing") || strings.Contains(t, "ContainerCreating"):
			starting = append(starting, f.c.CiteLine("errors.txt", i+1, "", "a pod that had not started"))
		case strings.Contains(t, "Cannot stat"): // a file that is only there after a restore
		default:
			other = append(other, f.c.CiteLine("errors.txt", i+1, "", "the collector's own error"))
		}
	}
	if n := len(starting); n > 0 {
		f.add("note", "collector", "starting", fmt.Sprintf("This capture was taken while %d %s still starting", n, plural(n, "pod was", "pods were")),
			"A container that has not started has no log to collect. Take another capture once the cluster is settled.", nil, starting[:min(5, n)]...)
	}
	if n := len(other); n > 0 {
		f.add("note", "collector", "errors", fmt.Sprintf("The collector could not read %d %s", n, plural(n, "thing", "things")),
			"What each one costs the reading is listed under what this capture cannot tell you.", nil, other[:min(8, n)]...)
	}
}

// opsNotAsked says that a log finding is about something the custom resource does not ask for: no
// point-in-time recovery in the logs of a cluster that has it switched off.
func opsNotAsked(c *opsCase, id string) bool {
	if !strings.Contains(id, "-pitr-") {
		return false
	}
	for _, cl := range c.Clusters() {
		if c.ByRef(cl.Obj).Str("spec.backup.pitr.enabled") == "true" {
			return false
		}
	}
	return true
}
