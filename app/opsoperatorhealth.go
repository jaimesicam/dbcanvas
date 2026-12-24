package main

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// opsoperatorhealth.go: whether the operator itself is well, where it looks, what it manages and when it
// last wrote to each, and the resources nobody looks after.

type opsOpWatches struct {
	Known bool     `json:"known"`
	All   bool     `json:"all"`
	NS    []string `json:"ns"`
	Text  string   `json:"text"`
	Cite  *opsCite `json:"cite,omitempty"`
}

// opsOpOwned is a resource the operator manages.
type opsOpOwned struct {
	Obj      *opsRef   `json:"obj"`
	Cluster  string    `json:"cluster,omitempty"`
	Database bool      `json:"database"` // a database cluster; the rest are backups, restores and the like
	State    string    `json:"state,omitempty"`
	Wrote    int64     `json:"wrote,omitempty"` // the last change of its status that carries a time
	WroteHow string    `json:"wroteHow,omitempty"`
	LastGood int64     `json:"lastGood,omitempty"` // the last pass in the log with no error
	LastBad  int64     `json:"lastBad,omitempty"`
	Behind   bool      `json:"behind,omitempty"` // its spec was changed after the status was written
	Tone     string    `json:"tone"`
	Text     string    `json:"text"`
	Cites    []opsCite `json:"cites"`
}

// opsOpUnserved is a resource that no operator of the capture looks after: "nothing happens".
type opsOpUnserved struct {
	Obj     *opsRef   `json:"obj"`
	Cluster string    `json:"cluster,omitempty"`
	Why     string    `json:"why"` // not-watched | no-operator
	Trust   string    `json:"trust"`
	Text    string    `json:"text"`
	Next    *opsNext  `json:"next,omitempty"`
	Cites   []opsCite `json:"cites"`
}

// ---------------------------------------------------------------- where it looks

func opsOpWatch(c *opsCase, op *opsOperatorOne, lines []*opsOpLine) {
	w := &op.Watches
	w.NS = []string{}
	dep := c.ByRef(op.Deploy)
	if dep != nil {
		w.Known = true
		set := k8sWatchedNamespaces(dep.k3dRawItem)
		for i, ct := range opsList(dep.Get("spec.template.spec.containers")) {
			for j, e := range opsList(ct["env"]) {
				name := opsText1(e["name"])
				if !k8sWatchVars[name] || w.Cite != nil {
					continue
				}
				ci := c.Cite(dep, fmt.Sprintf("spec.template.spec.containers[%d].env[%d].name", i, j), name+" says where it looks.")
				w.Cite = &ci
			}
		}
		if set == nil && op.Kind == "cnpg" {
			for _, cm := range c.Kind("ConfigMap") {
				if cm.Metadata.Namespace != dep.Metadata.Namespace || !strings.Contains(cm.Metadata.Name, "cnpg") {
					continue
				}
				for _, n := range strings.Split(cm.Str("data.WATCH_NAMESPACE"), ",") {
					if n = strings.TrimSpace(n); n != "" {
						if set == nil {
							set = map[string]bool{}
							ci := c.Cite(cm, "data.WATCH_NAMESPACE", "WATCH_NAMESPACE in its configuration says where it looks.")
							w.Cite = &ci
						}
						set[n] = true
					}
				}
			}
		}
		for n := range set {
			w.NS = append(w.NS, n)
		}
	} else {
		// The log can say it: CloudNativePG does.
		for _, l := range lines {
			if strings.HasPrefix(l.Msg, "Listening for changes on all namespaces") {
				w.Known = true
				ci := op.cite(l, l.Msg, "The operator says where it looks.")
				w.Cite = &ci
				break
			}
		}
	}
	sort.Strings(w.NS)
	w.All = w.Known && len(w.NS) == 0
	switch {
	case !w.Known:
		w.Text = "Its Deployment is not in the capture, so where it looks is not known."
	case w.All:
		w.Text = "It looks at every namespace."
	case len(w.NS) == 1:
		w.Text = "It looks at the namespace " + w.NS[0] + " only."
	default:
		w.Text = "It looks at " + strconv.Itoa(len(w.NS)) + " namespaces only: " + strings.Join(w.NS, ", ") + "."
	}
}

func (w *opsOpWatches) sees(ns string) bool { return w.All || slices.Contains(w.NS, ns) }

// ---------------------------------------------------------------- is it well

func (op *opsOperatorOne) fact(label, value, tone, hint string, ct *opsCite) {
	op.Health = append(op.Health, opsFact{Label: label, Value: value, Tone: tone, Hint: hint, Cite: ct})
}

func opsOpHealth(c *opsCase, op *opsOperatorOne, lines []*opsOpLine) {
	pod := c.ByRef(op.Obj)
	if pod != nil {
		// Its own container, among those of the pod.
		sts := opsList(pod.Get("status.containerStatuses"))
		at := 0
		for i, s := range sts {
			if n := opsText1(s["name"]); strings.Contains(n, "operator") || n == "manager" {
				at = i
				break
			}
		}
		p := fmt.Sprintf("status.containerStatuses[%d]", at)
		cite := func(path, claim string) *opsCite { ct := c.Cite(pod, path, claim); return &ct }
		switch {
		case len(sts) == 0:
			op.fact("Pod", orDefault(pod.Str("status.phase"), "unknown")+", no container has started", "bad", pod.Str("status.message"), cite("status.phase", "The pod's phase."))
		case pod.Str(p+".state.waiting.reason") != "":
			r := pod.Str(p + ".state.waiting.reason")
			op.fact("Pod", "not running: "+r, "bad", k8sMaskText(pod.Str(p+".state.waiting.message")), cite(p+".state.waiting.reason", "Why its container is not running."))
		case pod.Str(p+".state.terminated.reason") != "":
			op.fact("Pod", "ended: "+pod.Str(p+".state.terminated.reason"), "bad", "", cite(p+".state.terminated.reason", "How its container ended."))
		case pod.Str(p+".ready") != "true":
			op.fact("Pod", "running, not ready", "bad", "Its readiness check does not pass.", cite(p+".ready", "Its container is not ready."))
		default:
			v := "running and ready"
			if at := opsMS(pod.Str(p + ".state.running.startedAt")); at > 0 {
				v += " since " + opsOpClock(at, c.At)
			}
			op.fact("Pod", v, "good", "", cite(p+".state.running.startedAt", "When its container started."))
		}
		n, _ := pod.Num(p + ".restartCount")
		op.Restarts = int(n)
		if n == 0 {
			op.fact("Restarts", "none", "good", "", cite(p+".restartCount", "How often its container was started again."))
		} else {
			op.fact("Restarts", fmt.Sprintf("%d", int(n)), "warn", "While it is down nothing is reconciled; the databases go on without it.", cite(p+".restartCount", "How often its container was started again."))
			if t := p + ".lastState.terminated"; pod.Get(t) != nil {
				reason, code := orDefault(pod.Str(t+".reason"), "ended"), pod.Str(t+".exitCode")
				v := reason
				if code != "" {
					v += ", exit code " + code
				}
				if at := opsMS(pod.Str(t + ".finishedAt")); at > 0 {
					v += ", at " + opsOpClock(at, c.At)
				}
				hint := "Only the last end is recorded. Its log up to then is not in the capture: kubectl logs --previous has it."
				if l := opsOpExtra(c).Log(op.Obj.NS, op.Obj.Name, opsText1(sts[at]["name"])); l != nil && len(c.Files[l.File]) > 0 {
					hint = "Its log up to then is in the capture, and read here with the other."
				}
				tone := "warn"
				if reason == "OOMKilled" {
					tone, hint = "bad", "It used more memory than its limit of "+orDefault(pod.Str("spec.containers[name="+opsText1(sts[at]["name"])+"].resources.limits.memory"), "none that is set")+"."
				}
				op.fact("Last end", v, tone, hint, cite(t+".reason", "How its container ended the last time."))
			}
		}
	} else if op.Obj == nil {
		dep := c.ByRef(op.Deploy)
		ct := c.Cite(dep, "spec.replicas", "How many pods the Deployment asks for.")
		v, hint := "there is none", "Nothing is reconciled while no pod of the operator runs."
		if dep.Str("spec.replicas") == "0" {
			v, hint = "there is none: the Deployment is scaled to 0", "Nothing is reconciled until it is scaled up again."
		}
		op.fact("Pod", v, "bad", hint, &ct)
	} else {
		op.fact("Pod", "not in the capture, only its log is", "none", "", nil)
	}
	opsOpLeader(c, op, lines)
	if len(lines) > 0 {
		l := lines[len(lines)-1]
		ct := op.cite(l, "", "The last line of its log.")
		v := opsOpClock(l.when, c.At)
		if ago := c.At.UnixMilli() - l.when; ago >= 1000 {
			v += ", " + opsLasts(ago) + " before the capture"
		}
		op.fact("Last line", v, "", "An operator with nothing to do is silent.", &ct)
	} else if op.Obj != nil {
		op.fact("Log", "not in the capture", "none", "What it did, and what it could not do, is not known.", nil)
	}
	var no *opsOpLine
	n := 0
	for _, l := range lines {
		if l.Level == k8sLevelError && (strings.Contains(l.Err, " is forbidden: ") || strings.Contains(l.Msg, " is forbidden: ")) {
			n, no = n+1, l
		}
	}
	if no != nil {
		ct := op.cite(no, "is forbidden", "The API server refused it.")
		op.fact("Permissions", fmt.Sprintf("refused %d %s", n, plural(n, "time", "times")), "bad", "Its role does not allow something it tries: "+opdwCut(orDefault(no.Err, no.Msg), 240), &ct)
	}
}

// opsOpLeader reads the leader election: several pods of an operator may run, one of them works.
func opsOpLeader(c *opsCase, op *opsOperatorOne, lines []*opsOpLine) {
	var tried, got, lost, trouble *opsOpLine
	troubles := 0
	for _, l := range lines {
		if l.Controller != "" {
			continue // "Created primary lease" is a database's
		}
		m := strings.ToLower(l.Msg + " " + l.Err)
		switch {
		case strings.Contains(m, "attempting to acquire leader lease"):
			tried, got, lost = l, nil, nil
		case strings.Contains(m, "successfully acquired lease"), strings.Contains(m, "became leader"):
			got = l
		case strings.Contains(m, "leader election lost"), strings.Contains(m, "stopped leading"), strings.Contains(m, "failed to renew lease"):
			lost = l
		case strings.Contains(m, "resource lock"), strings.Contains(m, "failed to update lock"), strings.Contains(m, "leader election record"):
			troubles, trouble = troubles+1, l
		}
	}
	cite := func(l *opsOpLine, claim string) *opsCite {
		ct := op.cite(l, "", claim)
		return &ct
	}
	switch {
	case lost != nil:
		op.leads = "lost"
		op.fact("Leader", "lost the lease at "+opsOpClock(lost.when, c.At), "bad", "An operator that cannot renew its lease in time stops and is started again. A slow API server or a starved node does this.", cite(lost, "It lost the leader lease."))
	case got != nil:
		op.leads = "leads"
		op.fact("Leader", "leads since "+opsOpClock(got.when, c.At), "good", "", cite(got, "It took the leader lease."))
	case tried != nil:
		op.leads = "waits"
		op.fact("Leader", "waits for the lease since "+opsOpClock(tried.when, c.At), "warn", "Another pod holds it, or the one that did has not let go. Until then this one does nothing.", cite(tried, "It asks for the leader lease; no line says it got it."))
	case len(lines) > 0:
		op.fact("Leader", "not in the log", "none", "Its log here does not begin with its start, or it runs without an election.", nil)
	}
	if trouble != nil {
		op.fact("Lease trouble", fmt.Sprintf("%d %s, the last at %s", troubles, plural(troubles, "line", "lines"), opsOpClock(trouble.when, c.At)), "warn", opdwCut(orDefault(trouble.Err, trouble.Msg), 240), cite(trouble, "It could not read or renew the lease."))
	}
}

// opsOpJudge gives the operator its tone and its sentence.
func opsOpJudge(c *opsCase, op *opsOperatorOne, ops []*opsOperatorOne) {
	fact := func(label string) *opsFact {
		for i := range op.Health {
			if op.Health[i].Label == label {
				return &op.Health[i]
			}
		}
		return nil
	}
	if f := fact("Leader"); f != nil && op.leads == "waits" {
		for _, o := range ops {
			if o != op && o.Kind == op.Kind && o.leads == "leads" && opsOpRefKey(o.Deploy) == opsOpRefKey(op.Deploy) {
				f.Value, f.Tone, f.Hint = "stands by: "+o.Obj.Name+" leads", "good", "It takes over when that one stops."
			}
		}
	}
	op.Tone = "good"
	pod := fact("Pod")
	if pod.Tone == "none" {
		op.Tone = "none"
	}
	for _, f := range op.Health {
		if f.Tone == "bad" {
			op.Tone = "bad"
		} else if f.Tone == "warn" && op.Tone != "bad" {
			op.Tone = "warn"
		}
	}
	behind := 0
	for _, o := range op.Owns {
		if o.Behind {
			behind++
		}
	}
	if (op.Failing != "" || len(op.Waiting) > 0 || behind > 0) && op.Tone != "bad" {
		op.Tone = "warn"
	}
	s := ""
	switch pod.Tone {
	case "good":
		s = "The operator is " + pod.Value
	case "none":
		s = "The operator's pod is not in the capture, only its log is"
	default:
		s = "The operator's pod: " + pod.Value
	}
	if op.Obj == nil {
		s = "No pod of the operator runs. " + pod.Hint
		if dep := c.ByRef(op.Deploy); dep.Str("spec.replicas") == "0" {
			s = "No pod of the operator runs: its Deployment is scaled to 0. " + pod.Hint
		}
		op.Lead = strings.TrimSpace(s)
		return
	}
	switch {
	case op.Obj == nil || pod.Tone == "none":
	case op.Restarts == 0:
		s += ", never restarted"
	default:
		s += fmt.Sprintf(", restarted %d %s", op.Restarts, plural(op.Restarts, "time", "times"))
		if f := fact("Last end"); f != nil {
			s += " (last: " + f.Value + ")"
		}
	}
	if f := fact("Leader"); f != nil && op.leads != "" {
		if s += ", and "; strings.HasPrefix(f.Value, "lost") {
			s += "it "
		}
		s += f.Value
	}
	s += "."
	if op.Failing != "" {
		s += " " + op.Failing
	} else if op.Lines > 0 && op.Errors > 0 {
		s += fmt.Sprintf(" Its log has %d error %s, and no pass that was still failing at the capture.", op.Errors, plural(op.Errors, "line", "lines"))
	} else if op.Lines > 0 {
		s += " Its log has no error."
	}
	if len(op.Waiting) > 0 {
		s += " " + strings.Join(op.Waiting, " ")
	}
	if behind > 0 {
		s += fmt.Sprintf(" %d %s changed and not answered yet.", behind, plural(behind, "resource was", "resources were"))
	}
	op.Lead = s
}

// ---------------------------------------------------------------- who owns what

// opsOpStatusTime is the newest time in a resource's status, and what it is: the last write of the
// operator that left one. Field managers say it exactly where the capture has them.
func opsOpStatusTime(o *opsObj) (at int64, field, how string) {
	take := func(s, f, h string) {
		if t := opsMS(s); t > at {
			at, field, how = t, f, h
		}
	}
	for i, cd := range opsList(o.Get("status.conditions")) {
		take(opsText1(cd["lastTransitionTime"]), fmt.Sprintf("status.conditions[%d].lastTransitionTime", i), "condition "+opsText1(cd["type"]))
	}
	for f, h := range map[string]string{"completed": "when it completed", "lastTransition": "its last change of state", "stoppedAt": "when it stopped", "startedAt": "when it started", "completedAt": "when it completed"} {
		take(o.Str("status."+f), "status."+f, h)
	}
	for i, m := range opsList(o.Get("metadata.managedFields")) {
		if opsText1(m["subresource"]) == "status" {
			take(opsText1(m["time"]), fmt.Sprintf("metadata.managedFields[%d].time", i), "written by "+opsText1(m["manager"]))
		}
	}
	return at, field, how
}

func opsOpExtra(c *opsCase) *opsExtra {
	return opsMemo(c, "operator-extra", func() *opsExtra { return opsExtraOf(c.Files) })
}

// opsOpExtraWrite is when somebody last wrote an object's status, from the field managers that DBCanvas
// adds to its own captures.
func opsOpExtraWrite(c *opsCase, o *opsObj) (at int64, by string) {
	x := opsOpExtra(c).Obj(o.Kind, o.Metadata.Namespace, o.Metadata.Name)
	if x == nil {
		return 0, ""
	}
	for _, m := range x.Managers {
		if t := opsMS(m.Time); m.Subresource == "status" && t > at {
			at, by = t, m.Manager
		}
	}
	return at, by
}

func opsOpOwners(c *opsCase, v *opsOperatorView, ops []*opsOperatorOne) {
	for _, o := range c.Objs {
		kinds := opsOperatorServes[k8sGroupOf(o.k3dRawItem)]
		if len(kinds) == 0 {
			continue
		}
		if k8sGroupOf(o.k3dRawItem) == "upstream.pgv2.percona.com" && c.Obj("PerconaPGCluster", o.Metadata.Namespace, o.Metadata.Name) != nil {
			continue
		}
		if up := c.Owner(o); up != nil && up != o && k8sIsDatabaseKind(up.Kind) && k8sIsDatabaseKind(o.Kind) {
			continue // Percona's PostgresCluster under its PerconaPGCluster: one thing to a reader
		}
		ns := o.Metadata.Namespace
		var mine *opsOperatorOne
		var any []*opsOperatorOne
		unknown := false
		for _, op := range ops {
			if !slices.Contains(kinds, op.Kind) {
				continue
			}
			any = append(any, op)
			unknown = unknown || !op.Watches.Known
			// Where several pods run, the one that leads does the work.
			if op.Watches.sees(ns) && (mine == nil || mine.leads != "leads" && op.leads == "leads") {
				mine = op
			}
		}
		if mine == nil && unknown { // its log shows whether it works on it
			for _, op := range any {
				for _, p := range op.Passes {
					if p.Obj != nil && p.Obj.Kind == o.Kind && p.Obj.Name == o.Metadata.Name && p.Obj.NS == ns {
						mine = op
					}
				}
			}
			if mine == nil {
				continue
			}
		}
		if mine != nil {
			if k8sIsDatabaseKind(o.Kind) || len(mine.Owns) < 300 {
				mine.Owns = append(mine.Owns, opsOpOwn(c, mine, o))
			}
			continue
		}
		u := opsOpUnserved{Obj: o.Ref(), Cluster: c.ClusterOf(o.Ref()), Cites: []opsCite{c.Cite(o, "metadata.name", o.Kind+" "+o.Metadata.Name+" is in the namespace "+ns+".")}}
		idle := ""
		if o.Get("status") == nil {
			idle = " It has no status, so no operator has ever acted on it."
		} else if n, ok := o.Num("metadata.generation"); ok {
			if seen, ok := o.Num("status.observedGeneration"); ok && seen < n {
				idle = " Its spec was changed after its status was last written, and nobody has answered."
			}
		}
		if len(any) == 0 {
			u.Why, u.Trust = "no-operator", opsMissing
			u.Text = "The capture holds no operator for it: none is installed, or it runs in a namespace that was not captured." + idle
			u.Next = &opsNext{Title: "Look for the operator in every namespace", Cmd: "kubectl get deploy -A | grep -i operator"}
		} else {
			op := any[0]
			u.Why, u.Trust = "not-watched", opsRecorded
			where := ""
			if op.Deploy != nil {
				where = " in " + op.Deploy.NS
			}
			u.Text = fmt.Sprintf("The %s%s does not look at the namespace %s: %s Nothing happens to it there.%s", op.Label, where, ns, strings.Replace(op.Watches.Text, "It looks", "it looks", 1), idle)
			if op.Watches.Cite != nil {
				u.Cites = append(u.Cites, *op.Watches.Cite)
			}
			if op.Deploy != nil {
				u.Next = &opsNext{Title: "Let the operator look there", Text: "Its role must allow it too: a bundle for one namespace gives a Role, the cluster-wide one a ClusterRole.",
					Cmd: fmt.Sprintf("kubectl -n %s set env deploy/%s WATCH_NAMESPACE=%s", op.Deploy.NS, op.Deploy.Name, strings.Join(append(slices.Clone(op.Watches.NS), ns), ","))}
				if op.Kind == "pgo" {
					u.Next.Cmd = fmt.Sprintf("kubectl -n %s set env deploy/%s PGO_TARGET_NAMESPACE- PGO_TARGET_NAMESPACES=%s", op.Deploy.NS, op.Deploy.Name, strings.Join(append(slices.Clone(op.Watches.NS), ns), ","))
				}
			}
		}
		v.Unserved = append(v.Unserved, u)
	}
	for _, op := range ops {
		rank := map[string]int{"bad": 0, "warn": 1}
		sort.SliceStable(op.Owns, func(i, j int) bool {
			a, b := op.Owns[i], op.Owns[j]
			if a.Database != b.Database {
				return a.Database
			}
			ra, oka := rank[a.Tone]
			rb, okb := rank[b.Tone]
			if oka != okb {
				return oka
			}
			if ra != rb {
				return ra < rb
			}
			return a.Wrote > b.Wrote
		})
	}
}

// opsOpReady are the words the operators have for a database that is as it should be.
var opsOpReady = map[string]bool{"ready": true, "running": true, "healthy": true, "cluster in healthy state": true}

func opsOpOwn(c *opsCase, op *opsOperatorOne, o *opsObj) opsOpOwned {
	r := opsOpOwned{Obj: o.Ref(), Cluster: c.ClusterOf(o.Ref()), Database: k8sIsDatabaseKind(o.Kind), Tone: "good", Cites: []opsCite{},
		State: firstNonEmpty(o.Str("status.state"), o.Str("status.status"), o.Str("status.phase"))}
	failing := ""
	for _, p := range op.Passes {
		// PostgresCluster k3d-pg is PerconaPGCluster k3d-pg to its operator.
		same := p.Obj != nil && p.Obj.NS == r.Obj.NS && p.Obj.Name == r.Obj.Name && (p.Obj.Kind == r.Obj.Kind || r.Database && k8sIsDatabaseKind(p.Obj.Kind))
		if !same {
			continue
		}
		r.LastGood = max(r.LastGood, p.LastGood)
		if len(p.Streaks) > 0 {
			r.LastBad = max(r.LastBad, p.Streaks[0].Last)
			if p.Streaks[0].Now {
				failing = p.Streaks[0].Text
			}
		}
	}
	at, field, how := opsOpStatusTime(o)
	if t, by := opsOpExtraWrite(c, o); t > at {
		at, field, how = t, "status", "written by "+by
	}
	r.Wrote, r.WroteHow = at, how
	var say []string
	if at > 0 {
		ago := "at the capture"
		if d := c.At.UnixMilli() - at; d >= 1000 {
			ago = opsLasts(d) + " before the capture"
		}
		say = append(say, "Its status last changed "+ago+" ("+how+").")
		ct := c.Cite(o, field, "The newest time in its status: "+how+".")
		ct.At = at
		r.Cites = append(r.Cites, ct)
	} else if o.Get("status") == nil {
		say = append(say, "It has no status: the operator has not written to it yet.")
		r.Tone = "warn"
	} else {
		say = append(say, "Its status carries no time.")
	}
	gen, _ := o.Num("metadata.generation")
	if seen, ok := o.Num("status.observedGeneration"); ok && seen < gen {
		r.Behind, r.Tone = true, "warn"
		say = append(say, fmt.Sprintf("Its spec was changed since: this is version %d and the status answers version %d.", int(gen), int(seen)))
		r.Cites = append(r.Cites, c.Cite(o, "status.observedGeneration", "The version of the spec the status answers."), c.Cite(o, "metadata.generation", "The version of the spec."))
	}
	if r.Database && r.State != "" && !opsOpReady[strings.ToLower(r.State)] {
		r.Tone = "warn"
	}
	if !r.Database && backupFailed(r.State) {
		r.Tone = "bad"
	}
	if op.Obj == nil {
		r.Tone = "warn"
		say = append(say, "No pod of the operator runs, so nothing answers a change to it.")
	}
	if failing != "" {
		r.Tone = "bad"
		say = append(say, failing)
	}
	r.Text = strings.Join(say, " ")
	return r
}
