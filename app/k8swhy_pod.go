package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// k8swhy_pod.go: a pod that has a node. One function per state.
//
// A lead never carries an age: the board compares notes, and a sentence that counts seconds
// would be news every second. Ages are in the facts.

type whyProbe struct {
	Exec *struct{ Command []string }
	HTTP *struct {
		Path string
		Port any
	} `json:"httpGet"`
	TCP                                                  *struct{ Port any } `json:"tcpSocket"`
	GRPC                                                 *struct{ Port any } `json:"grpc"`
	InitialDelaySeconds, PeriodSeconds, FailureThreshold int
}

// window is how long after the start the probe may fail before Kubernetes acts on it.
func (p *whyProbe) window() time.Duration {
	if p == nil {
		return 0
	}
	period, fails := p.PeriodSeconds, p.FailureThreshold
	if period == 0 {
		period = 10
	}
	if fails == 0 {
		fails = 3
	}
	return time.Duration(p.InitialDelaySeconds+period*fails) * time.Second
}

// what says what the probe does. A command's arguments are left out: they can carry a password.
func (p *whyProbe) what() string {
	s := ""
	switch {
	case p.Exec != nil && len(p.Exec.Command) > 0:
		cmd := p.Exec.Command[0]
		if base := cmd[strings.LastIndex(cmd, "/")+1:]; base == "sh" || base == "bash" {
			cmd = "a shell command"
		}
		s = "It runs " + cmd
	case p.HTTP != nil:
		s = fmt.Sprintf("It asks for %s on port %v", orDefault(p.HTTP.Path, "/"), p.HTTP.Port)
	case p.TCP != nil:
		s = fmt.Sprintf("It connects to port %v", p.TCP.Port)
	case p.GRPC != nil:
		s = fmt.Sprintf("It asks the gRPC health service on port %v", p.GRPC.Port)
	default:
		return ""
	}
	if p.PeriodSeconds > 0 {
		s += fmt.Sprintf(" every %d s", p.PeriodSeconds)
	}
	return s
}

type whyCont struct {
	Name, Image, RestartPolicy                  string
	Resources                                   struct{ Requests, Limits map[string]string }
	Ports                                       []struct{ HostPort int }
	StartupProbe, ReadinessProbe, LivenessProbe *whyProbe
}

type whyPodSpec struct {
	NodeName, SchedulerName, RestartPolicy string
	NodeSelector                           map[string]string
	SchedulingGates, ImagePullSecrets      []struct{ Name string }
	ReadinessGates                         []struct{ ConditionType string }
	Tolerations                            []struct {
		Key, Operator, Value, Effect string
		TolerationSeconds            *int64
	}
	Affinity struct {
		NodeAffinity struct {
			Required struct{ NodeSelectorTerms []whyNodeTerm } `json:"requiredDuringSchedulingIgnoredDuringExecution"`
		}
		PodAffinity, PodAntiAffinity struct {
			Required []whyPodTerm `json:"requiredDuringSchedulingIgnoredDuringExecution"`
		}
	}
	InitContainers, Containers []whyCont
}

type whyTerm struct {
	Reason, Message, StartedAt, FinishedAt string
	ExitCode, Signal                       int
}

type whyContState struct {
	Waiting    *struct{ Reason, Message string }
	Running    *struct{ StartedAt string }
	Terminated *whyTerm
}

type whyContSt struct {
	Name, Image      string
	Ready            bool
	Started          *bool
	RestartCount     int
	State, LastState whyContState
	init             bool
	spec             whyCont
}

// sidecar is an init container that keeps running beside the others.
func (c *whyContSt) sidecar() bool { return c.init && c.spec.RestartPolicy == "Always" }

func (c *whyContSt) who() string {
	if c.init && !c.sidecar() {
		return "Init container " + c.Name
	}
	return "Container " + c.Name
}

type whyPod struct {
	it            *k3dRawItem
	uid, ns, name string
	spec          whyPodSpec
	st            struct {
		Phase, Reason, Message, StartTime        string
		InitContainerStatuses, ContainerStatuses []whyContSt
	}
	conds []whyCond
	conts []whyContSt // init containers first
	ask   map[string]int64
}

func (w *k8sWhyer) podOf(it *k3dRawItem) *whyPod {
	uid := k8sUID(it)
	if p := w.pods[uid]; p != nil {
		return p
	}
	read := k8sRemember(it, "whypod", func() (p whyPod) {
		p.conds = whyConditions(it)
		json.Unmarshal(it.Spec, &p.spec)
		json.Unmarshal(it.Status, &p.st)
		return p
	})
	p := &read
	p.it, p.uid, p.ns, p.name = it, uid, it.Metadata.Namespace, it.Metadata.Name
	spec := map[string]whyCont{}
	for _, c := range append(append([]whyCont{}, p.spec.InitContainers...), p.spec.Containers...) {
		spec[c.Name] = c
	}
	for i, list := range [][]whyContSt{p.st.InitContainerStatuses, p.st.ContainerStatuses} {
		for _, c := range list {
			c.init, c.spec = i == 0, spec[c.Name]
			p.conts = append(p.conts, c)
		}
	}
	w.pods[uid] = p
	return p
}

// asks is what the pod asks a node for: its containers together, or its largest init container
// when that is more. A sidecar counts with the containers. A limit alone is also the request.
func (p *whyPod) asks() map[string]int64 {
	if p.ask != nil {
		return p.ask
	}
	sum, side, top := map[string]int64{}, map[string]int64{}, map[string]int64{}
	reqs := func(c whyCont, f func(res string, v int64)) {
		for res, q := range c.Resources.Limits {
			if _, ok := c.Resources.Requests[res]; !ok {
				f(res, whyQty(res, q))
			}
		}
		for res, q := range c.Resources.Requests {
			f(res, whyQty(res, q))
		}
	}
	for _, c := range p.spec.InitContainers {
		if c.RestartPolicy == "Always" {
			reqs(c, func(res string, v int64) { side[res] += v; top[res] = whyMax(top[res], side[res]) })
		} else {
			reqs(c, func(res string, v int64) { top[res] = whyMax(top[res], side[res]+v) })
		}
	}
	for _, c := range p.spec.Containers {
		reqs(c, func(res string, v int64) { sum[res] += v })
	}
	for res, v := range side {
		sum[res] += v
	}
	for res, v := range top {
		sum[res] = whyMax(sum[res], v)
	}
	for res, v := range sum {
		if v == 0 {
			delete(sum, res)
		}
	}
	p.ask = sum
	return sum
}

func (p *whyPod) hostPorts() map[int]bool {
	var out map[int]bool
	for _, c := range p.spec.Containers {
		for _, x := range c.Ports {
			if x.HostPort > 0 {
				if out == nil {
					out = map[int]bool{}
				}
				out[x.HostPort] = true
			}
		}
	}
	return out
}

func (p *whyPod) wantsLabels() []string {
	var out []string
	for _, k := range whySortedKeys(p.spec.NodeSelector) {
		out = append(out, k+"="+p.spec.NodeSelector[k])
	}
	if terms := p.spec.Affinity.NodeAffinity.Required.NodeSelectorTerms; len(terms) == 1 {
		for _, r := range terms[0].MatchExpressions {
			out = append(out, r.String())
		}
	}
	return out
}

func (p *whyPod) ready() bool {
	c, _ := whyCondition(p.conds, "Ready")
	return c.Status == "True"
}

func (p *whyPod) log(container string, previous bool) *k8sWhyLog {
	return &k8sWhyLog{Namespace: p.ns, Pod: p.name, Container: container, Previous: previous, UID: p.uid}
}

// ---------------------------------------------------------------- which state

// How much a container's state explains. The one that explains the most speaks for the pod.
const (
	rankUnready = iota + 1
	rankCreating
	rankCrash
	rankImage
	rankConfig
)

func (w *k8sWhyer) pod(p *whyPod) *k8sWhy {
	switch {
	case p.it.Metadata.DeletionTimestamp != "":
		return w.podTerminating(p)
	case p.st.Phase == "Succeeded":
		return w.podDone(p)
	case p.st.Phase == "Failed":
		return w.podFailed(p)
	case p.spec.NodeName == "":
		return w.podUnplaced(p)
	}
	if n := w.nodeOf(p.spec.NodeName); n != nil && n.lost() {
		return w.podNodeLost(p, n)
	}
	best, rank := whyContSt{}, 0
	for _, c := range p.conts {
		if r := w.contRank(p, c); r > rank {
			best, rank = c, r
		}
	}
	switch {
	case rank == rankConfig:
		return w.contConfig(p, best)
	case rank == rankImage:
		return w.contImage(p, best)
	case rank == rankCrash:
		return w.contCrash(p, best)
	case rank == rankCreating || len(p.conts) == 0:
		return w.podCreating(p, best)
	case rank == rankUnready:
		return w.contUnready(p, best)
	case !p.ready():
		return w.podGate(p)
	}
	return w.podReady(p)
}

// k8sRestartsMany and k8sRestartRecent say when a container that runs right now is still read
// as one that keeps failing: it is between two crashes.
const (
	k8sRestartsMany  = 3
	k8sRestartRecent = 10 * time.Minute
)

func (w *k8sWhyer) contRank(p *whyPod, c whyContSt) int {
	switch s := c.State; {
	case s.Waiting != nil:
		switch s.Waiting.Reason {
		case "CreateContainerConfigError", "CreateContainerError", "RunContainerError", "PreCreateHookError", "PreStartHookError", "PostStartHookError", "CCFailedToStart":
			return rankConfig
		case "ImagePullBackOff", "ErrImagePull", "InvalidImageName", "ErrImageNeverPull", "RegistryUnavailable", "ImageInspectError", "SignatureValidationFailed":
			return rankImage
		case "CrashLoopBackOff":
			return rankCrash
		}
		if c.LastState.Terminated != nil && c.RestartCount > 0 {
			return rankCrash
		}
		return rankCreating
	case s.Terminated != nil:
		stays := p.spec.RestartPolicy == "" || p.spec.RestartPolicy == "Always"
		if c.init {
			stays = c.sidecar()
		}
		if s.Terminated.ExitCode != 0 || stays {
			return rankCrash
		}
	case s.Running != nil && c.init && !c.sidecar():
		return rankCreating // it runs to its end, and the pod waits for it
	case s.Running != nil && !c.Ready:
		if t := c.LastState.Terminated; t != nil && c.RestartCount >= k8sRestartsMany {
			if d, ok := w.since(t.FinishedAt); ok && d < k8sRestartRecent {
				return rankCrash
			}
		}
		return rankUnready
	}
	return 0
}

// ---------------------------------------------------------------- healthy, done, failed

func (w *k8sWhyer) podReady(p *whyPod) *k8sWhy {
	y := &k8sWhy{Healthy: true, Lead: "Running and ready."}
	cond, _ := whyCondition(p.conds, "Ready")
	ready, restarts := 0, 0
	var last *whyTerm
	for _, c := range p.conts {
		if c.init && !c.sidecar() {
			continue
		}
		ready++
		restarts += c.RestartCount
		if t := c.LastState.Terminated; t != nil && (last == nil || whyTime(t.FinishedAt).After(whyTime(last.FinishedAt))) {
			last = t
		}
	}
	text := "Its container is ready"
	if ready > 1 {
		text = fmt.Sprintf("All %d containers are ready", ready)
	}
	y.fact(toneOK, text, "", w.src("pod status", cond.At), "")
	if n := w.nodeOf(p.spec.NodeName); n != nil {
		if n.cordon {
			y.fact(toneWarn, "Its node is cordoned", n.name+". Once it leaves, it cannot come back there", "node status", k8sUID(n.it))
		} else {
			y.fact(toneOK, "Its node is ready", n.name, "node status", k8sUID(n.it))
		}
	}
	for _, c := range w.related(p.uid, edgeMounts, "PersistentVolumeClaim", false) {
		if whyPhase(c) == "Bound" {
			y.fact(toneOK, "Claim "+c.Metadata.Name+" is bound", "", "claim status", k8sUID(c))
		}
	}
	if restarts > 0 {
		d, at, up := "", "", ""
		y.Lead = "Running and ready. " + whyRestarted(restarts) + "."
		if last != nil {
			d, at = fmt.Sprintf("The last run ended with exit code %d: %s", last.ExitCode, k8sExitMeaning(last)), last.FinishedAt
			y.Lead = "Running and ready. " + whyRestarted(restarts) + ", last " + w.ago(at) + ": " + k8sExitMeaning(last) + "."
			if restarts == 1 {
				y.Lead = "Running and ready. Restarted once, " + w.ago(at) + ": " + k8sExitMeaning(last) + "."
			}
			y.Body = "A restart keeps the card amber after the pod is well again."
		}
		y.fact(toneWarn, whyRestarted(restarts), d, w.src("container status", at), "")
		for _, c := range p.conts {
			if c.RestartCount > 0 && c.State.Running != nil && whyTime(c.State.Running.StartedAt).After(whyTime(up)) {
				up = c.State.Running.StartedAt
			}
		}
		if d, ok := w.since(up); ok && up != "" {
			y.fact(toneOK, "Up for "+whyDur(d), "", w.src("container status, started", up), "")
		}
		y.Log = whyRestartLog(p)
	}
	// A probe that fails before the pod was first ready is how every start looks.
	early, late := 0, 0
	for _, e := range w.eventsOf(p.it) {
		switch {
		case e.Type != "Warning":
		case !whyTime(e.Last).After(whyTime(cond.At)):
			early++
		case late < 3:
			late++
			y.fact(toneWarn, "Warned since it was ready", whyCut(e.Message, 200), w.eventSrc(e), "")
			y.raw(e.Message)
		}
	}
	if early > 0 && late == 0 {
		y.fact("", whyCount(early, "warning", "warnings")+" from before it was ready", "A start often has them: a probe fails until the program answers", "events", "")
	}
	return y
}

// whyRestartLog is the log of the run that ended last, for a pod that runs again.
func whyRestartLog(p *whyPod) *k8sWhyLog {
	best := -1
	for i, c := range p.conts {
		if t := c.LastState.Terminated; t != nil && c.RestartCount > 0 &&
			(best < 0 || whyTime(t.FinishedAt).After(whyTime(p.conts[best].LastState.Terminated.FinishedAt))) {
			best = i
		}
	}
	if best < 0 {
		return nil
	}
	return p.log(p.conts[best].Name, true)
}

func whyTimes(n int) string {
	switch n {
	case 1:
		return "once"
	case 2:
		return "twice"
	}
	return fmt.Sprintf("%d times", n)
}

func whyRestarted(n int) string {
	if n == 0 {
		return "Not restarted yet"
	}
	return "Restarted " + whyTimes(n)
}

func (t *whyTerm) ran() string {
	a, b := whyTime(t.StartedAt), whyTime(t.FinishedAt)
	if a.IsZero() || b.Before(a) {
		return ""
	}
	return "It had run for " + whyDur(b.Sub(a))
}

func (w *k8sWhyer) podDone(p *whyPod) *k8sWhy {
	y := &k8sWhy{Healthy: true, Lead: "It ran to its end without an error."}
	for _, c := range p.conts {
		if t := c.State.Terminated; t != nil && !c.init {
			y.fact(toneDone, c.who()+" finished", t.ran(), w.src("container status", t.FinishedAt), "")
		}
	}
	return y
}

var (
	whyEvictDirRe  = regexp.MustCompile(`EmptyDir volume "([^"]+)" exceeds the limit "([^"]+)"`)
	whyEvictLowRe  = regexp.MustCompile(`low on resource: ([a-z-]+)`)
	whyEvictUsedRe = regexp.MustCompile(`(?i)Container (\S+) was using ([^,\s]+), request is ([^,\s]+)`)
)

// podFailed reads a pod in phase Failed: evicted, refused by the node, or ended with an error.
func (w *k8sWhyer) podFailed(p *whyPod) *k8sWhy {
	y := &k8sWhy{}
	msg, reason := p.st.Message, p.st.Reason
	y.raw(msg)
	src := w.src("pod status", w.podEndedAt(p))
	node, nodeUID := orDefault(p.spec.NodeName, "its node"), ""
	if n := w.nodeOf(p.spec.NodeName); n != nil {
		nodeUID = k8sUID(n.it)
	}
	said := whyCut(msg, 240)
	switch {
	case reason == "Evicted":
		y.Body = "An evicted pod does not come back. Its controller makes a new one, and this one stays until it is deleted."
		m := whyEvictLowRe.FindStringSubmatch(msg)
		if v := whyEvictDirRe.FindStringSubmatch(msg); v != nil {
			y.Lead = "It was evicted because its scratch volume " + v[1] + " grew over its limit of " + v[2] + "."
			y.fact(toneBad, "Volume "+v[1]+" was too large", said, src, "")
			y.fix("It would not happen again if", "it writes less to volume "+v[1], "volume "+v[1]+" has a higher sizeLimit")
			return y
		}
		if whyHas(msg, "ephemeral") && m == nil {
			y.Lead = "It was evicted because it wrote more to the node's disk than it may."
			y.fact(toneBad, "Over its limit of local disk", said, src, "")
			y.fix("It would not happen again if", "it writes less outside its volumes", "its ephemeral-storage limit is higher")
			return y
		}
		if m == nil {
			y.Lead = "It was evicted from " + node + "."
			y.fact(toneBad, "Evicted", said, src, nodeUID)
			return y
		}
		low := whyResource(m[1])
		y.Lead = "It was evicted because " + node + " ran low on " + low + "."
		d := "The node stops pods to save itself, first those that use more than they asked for"
		for _, u := range whyEvictUsedRe.FindAllStringSubmatch(msg, 3) {
			d += ". Container " + u[1] + " used " + u[2] + " and had asked for " + strings.TrimRight(u[3], ".")
		}
		y.fact(toneBad, node+" was low on "+low, d, src, nodeUID)
		y.fix("It would not happen again if", "its containers ask for as much "+low+" as they use", node+" has more "+low+" to give")
		return y
	case reason == "DeadlineExceeded":
		y.Lead = "It was stopped because it ran longer than it was allowed to."
		y.fact(toneBad, "Over its time limit", said, src, "")
		return y
	case reason == "NodeLost", reason == "Shutdown", reason == "NodeShutdown", strings.Contains(msg, "node shutdown"):
		y.Lead = "It was stopped because " + node + " shut down."
		y.fact(toneBad, "The node went away", said, src, nodeUID)
		return y
	case strings.HasPrefix(reason, "Preempt"):
		y.Lead = "It was stopped to make room for a pod with a higher priority."
		y.fact(toneBad, "Preempted", said, src, nodeUID)
		return y
	case strings.HasPrefix(reason, "OutOf"), reason == "NodeAffinity", reason == "NodePorts", reason == "UnexpectedAdmissionError", strings.Contains(msg, "was rejected"):
		y.Lead = "Node " + node + " refused it"
		if res, ok := strings.CutPrefix(reason, "OutOf"); ok {
			y.Lead += ": too little free " + whyResource(res)
		}
		y.Lead += "."
		y.fact(toneBad, "Refused by the node", said, src, nodeUID)
		return y
	}
	for _, c := range p.conts {
		t := c.State.Terminated
		if t == nil || t.ExitCode == 0 {
			continue
		}
		y.Lead = fmt.Sprintf("%s failed with exit code %d.", c.who(), t.ExitCode)
		if t.Reason == "OOMKilled" {
			y.Lead = whyOOMLead(c)
		}
		y.Body = "The pod is not started again."
		w.exitFacts(y, c, t)
		y.Log = p.log(c.Name, false)
		return y
	}
	y.Lead = "It failed" + whyColon(whyCut(msg, 160)) + "."
	y.fact(toneBad, orDefault(whyWords(reason), "Failed"), said, src, "")
	return y
}

func whyColon(s string) string {
	if s = whyTail(s); s == "" {
		return ""
	}
	return ": " + s
}

func (w *k8sWhyer) podEndedAt(p *whyPod) string {
	for _, c := range p.conts {
		if c.State.Terminated != nil {
			return c.State.Terminated.FinishedAt
		}
	}
	if c, ok := whyCondition(p.conds, "DisruptionTarget"); ok {
		return c.At
	}
	return p.st.StartTime
}

// ---------------------------------------------------------------- the node, the gates

func (w *k8sWhyer) podNodeLost(p *whyPod, n *whyNode) *k8sWhy {
	y := &k8sWhy{Lead: "Its node " + n.name + " does not answer.",
		Body: "Nobody knows how it is doing: the card shows what the node last reported. Its containers may well still run, but no Service sends them anything."}
	if n.ready.Status == "False" {
		y.Lead = "Its node " + n.name + " is not ready."
		y.Body = ""
	}
	w.nodeLostFact(y, n)
	w.lostNext(y, p, n)
	y.fix(fixReady, "node "+n.name+" is ready again")
	return y
}

// lostNext says what Kubernetes does with a pod while its node stays away.
func (w *k8sWhyer) lostNext(y *k8sWhy, p *whyPod, n *whyNode) {
	for _, t := range n.taints {
		if t.Effect != "NoExecute" || !whyLostTaint(t.Key) {
			continue
		}
		src := w.src("node taint "+t.Key, t.TimeAdded)
		stay, forever := int64(0), false
		for _, o := range p.spec.Tolerations {
			if (o.Effect == "" || o.Effect == t.Effect) && (o.Key == "" || o.Key == t.Key) && (o.Operator == "Exists" || o.Value == t.Value) {
				if o.TolerationSeconds == nil {
					forever = true
				} else {
					stay = whyMax(stay, *o.TolerationSeconds)
				}
			}
		}
		if forever {
			y.fact("", "It stays where it is", "It tolerates a lost node, so Kubernetes does not replace it elsewhere", src, "")
			return
		}
		d := "A new one is then made on another node"
		if p.owner() == "StatefulSet" {
			d = "A StatefulSet makes the new one only when this one is gone for good: when the node is back or removed from the cluster"
		}
		after := time.Duration(stay) * time.Second
		text := "Kubernetes deletes it when the node has been away for " + whyDur(after)
		if gone, ok := w.since(t.TimeAdded); ok && gone < after {
			text += ", so in " + whyDur(after-gone)
		}
		y.fact("", text, d, src, "")
		return
	}
}

// owner is the kind of the object that made the pod.
func (p *whyPod) owner() string {
	for _, r := range p.it.Metadata.OwnerReferences {
		if r.Controller || len(p.it.Metadata.OwnerReferences) == 1 {
			return r.Kind
		}
	}
	return ""
}

// podGate reads a pod whose containers are all ready while it is not.
func (w *k8sWhyer) podGate(p *whyPod) *k8sWhy {
	y := &k8sWhy{}
	cond, _ := whyCondition(p.conds, "Ready")
	for _, g := range p.spec.ReadinessGates {
		c, _ := whyCondition(p.conds, g.ConditionType)
		if c.Status == "True" {
			continue
		}
		y.Lead = "Its containers are ready, but the readiness gate " + g.ConditionType + " is not open yet."
		y.fact(toneWarn, "Readiness gate "+g.ConditionType, orDefault(whyCut(c.Message, 200), "Something outside the pod sets it, and has not"), w.src("pod status", orDefault(c.At, cond.At)), "")
		y.raw(c.Message)
		y.fix(fixReady, "whoever sets "+g.ConditionType+" sets it to True")
		return y
	}
	y.Lead = "Its containers are ready, and the pod is about to be."
	y.fact(toneWarn, "Not marked ready yet", whyCut(cond.Message, 200), w.src("pod status", cond.At), "")
	y.raw(cond.Message)
	return y
}

// ---------------------------------------------------------------- it cannot be made

var (
	whyMissingRe = regexp.MustCompile(`(?i)\b(secret|configmap)s? "([^"]+)" not found`)
	whyKeyRe     = regexp.MustCompile(`(?i)couldn't find key (\S+) in (secret|configmap) (\S+)`)
	whyKeyRefRe  = regexp.MustCompile(`(?i)references non-existent (secret|config) key: ([^\s,]+)`)
	whyVolumeRe  = regexp.MustCompile(`for volume "([^"]+)"`)
	whyExecRe    = regexp.MustCompile(`exec: "([^"]+)": (?:stat [^:]+: )?([^:"]+)`)
)

func whyDataKind(s string) string {
	if strings.HasPrefix(strings.ToLower(s), "conf") {
		return "ConfigMap"
	}
	return "Secret"
}

// missingData reads "a Secret, a ConfigMap or one of its keys is missing" out of a message.
func (w *k8sWhyer) missingData(y *k8sWhy, p *whyPod, who, msg, src string) bool {
	kind, name, key := "", "", ""
	if m := whyKeyRe.FindStringSubmatch(msg); m != nil {
		kind, key, name = whyDataKind(m[2]), m[1], strings.TrimRight(m[3], ".,")
		name = name[strings.LastIndex(name, "/")+1:]
	} else if m := whyMissingRe.FindStringSubmatch(msg); m != nil {
		kind, name = whyDataKind(m[1]), m[2]
	} else if m := whyKeyRefRe.FindStringSubmatch(msg); m != nil {
		kind, key = whyDataKind(m[1]), m[2]
		if v := whyVolumeRe.FindStringSubmatch(msg); v != nil {
			name = p.volumeData(v[1])
		}
	} else {
		return false
	}
	what := strings.TrimSpace(kind + " " + name)
	it := w.m.find(kind, p.ns, name)
	switch {
	case key != "":
		y.Lead = who + " cannot start because " + what + " has no key " + key + "."
		y.fact(toneBad, "Key "+key+" is missing from "+what, "The pod asks for it by name, and capitals count", src, whyUIDOf(it))
		y.fix(fixStart, what+" has a key "+key)
	case it != nil:
		y.Lead = who + " waits for the node to try again: " + what + " exists now."
		y.fact(toneWarn, what+" was missing at the last attempt", "The node tries again within about two minutes", src, k8sUID(it))
	default:
		y.Lead = who + " cannot start because " + what + " does not exist."
		y.fact(toneBad, what+" does not exist", "The pod names it, and namespace "+p.ns+" has none of that name", src, "")
		y.fix(fixStart, what+" is made in namespace "+p.ns)
	}
	return true
}

func whyUIDOf(it *k3dRawItem) string {
	if it == nil {
		return ""
	}
	return k8sUID(it)
}

// volumeData is the Secret or ConfigMap behind one of the pod's volumes.
func (p *whyPod) volumeData(volume string) string {
	for _, v := range k8sPodSpecOf(p.it).Volumes {
		switch {
		case v.Name != volume:
		case v.Secret != nil:
			return v.Secret.SecretName
		case v.ConfigMap != nil:
			return v.ConfigMap.Name
		}
	}
	return ""
}

func (w *k8sWhyer) contConfig(p *whyPod, c whyContSt) *k8sWhy {
	y := &k8sWhy{}
	msg, src := c.State.Waiting.Message, "container status"
	y.raw(msg)
	for _, e := range w.eventsOf(p.it) {
		if e.Type == "Warning" && strings.Contains(e.Message, msg) {
			msg, src = orDefault(msg, e.Message), w.eventSrc(e)
			y.raw(e.Message)
			break
		}
	}
	if w.missingData(y, p, c.who(), msg, src) {
		return y
	}
	if m := whyExecRe.FindStringSubmatch(msg); m != nil {
		y.Lead = c.who() + " cannot start: " + m[1] + " could not be run (" + strings.TrimSpace(m[2]) + ")."
		y.fact(toneBad, "The command could not be run", whyCut(msg[strings.Index(msg, "exec: \""):], 240), src, "")
		if c.RestartCount > 0 {
			y.fact(toneWarn, whyRestarted(c.RestartCount), "Kubernetes waits longer after each failure, up to 5 minutes", "container status", "")
		}
		y.fix(fixStart, "the image has "+m[1]+", or the pod names a command that it has")
		return y
	}
	y.Lead = c.who() + " cannot be started" + whyColon(whyCut(msg, 160)) + "."
	y.fact(toneBad, whyWords(c.State.Waiting.Reason), whyCut(msg, 240), src, "")
	return y
}

// ---------------------------------------------------------------- image pulls

// k8sPullAnswer sorts a pull error by what the registry, or the way to it, answered.
func k8sPullAnswer(msg string) string {
	t := strings.ToLower(msg)
	switch {
	case whyHas(t, "toomanyrequests", "too many requests", "rate limit", "status code 429"):
		return "limit"
	case whyHas(t, "no match for platform", "no matching manifest"):
		return "platform"
	case whyHas(t, "x509", "tls:", "certificate"):
		return "tls"
	case whyHas(t, "no such host", "server misbehaving", "name resolution"):
		return "dns"
	case whyHas(t, "no space left"):
		return "disk"
	case whyHas(t, "neverpull", "pull policy of never"):
		return "never"
	case whyHas(t, "invalidimagename", "couldn't parse image", "invalid reference format"):
		return "name"
	case whyHas(t, "pull access denied", "repository does not exist", "insufficient_scope", "name unknown"):
		return "denied"
	case whyHas(t, "unauthorized", "authentication required", "forbidden", "no basic auth", "denied"):
		return "login"
	case whyHas(t, "manifest unknown", "not found"):
		return "tag"
	case whyHas(t, "i/o timeout", "deadline exceeded", "connection refused", "connection reset", "no route to host", "network is unreachable", "client.timeout", "unexpected eof", "unavailable"):
		return "network"
	}
	return ""
}

func whyRegistry(image string) string {
	if host, _, ok := strings.Cut(image, "/"); ok && (strings.ContainsAny(host, ".:") || host == "localhost") {
		return host
	}
	return "docker.io"
}

func (w *k8sWhyer) contImage(p *whyPod, c whyContSt) *k8sWhy {
	y := &k8sWhy{}
	image, wait := orDefault(c.spec.Image, c.Image), c.State.Waiting
	msg, src := wait.Message, "container status"
	y.raw(wait.Message)
	tries, found := 0, false
	for _, e := range w.eventsOf(p.it) {
		if e.Reason == "Pulling" && strings.Contains(e.Message, image) {
			tries += e.Count
		}
		// "Back-off pulling image" says nothing; the event of the last attempt has the answer.
		if !found && e.Type == "Warning" && strings.Contains(e.Message, image) && whyHas(e.Message, "pull image", "pull policy of Never", "parse image") {
			found, src = true, w.eventSrc(e)
			if k8sPullAnswer(msg) == "" {
				msg = e.Message
			}
			y.raw(e.Message)
		}
	}
	reg := whyRegistry(image)
	text, answer := "The node's answer", k8sPullAnswer(wait.Reason+" "+msg)
	switch answer {
	case "denied":
		text = "The registry's answer"
		y.Lead = "The registry has no image " + image + ", or gives it only after a login."
		y.fix(fixStart, "the pod names an image that exists", "the pod has a pull secret for "+reg+", if the image is private")
	case "login":
		text = "The registry's answer"
		y.Lead = "The registry " + reg + " wants a login for image " + image + "."
		y.fix(fixStart, "the pod has a pull secret that "+reg+" accepts")
	case "tag":
		text = "The registry's answer"
		y.Lead = "The registry has no image " + image + "."
		y.fix(fixStart, "the pod names a tag that exists")
	case "limit":
		text = "The registry's answer"
		y.Lead = "The registry " + reg + " does not give out image " + image + " for now: too many pulls from here."
		y.fix(fixStart, "the limit of "+reg+" has run out, usually within hours", "the pull is made with a login, or from another registry")
	case "platform":
		text = "The registry's answer"
		y.Lead = "Image " + image + " is not made for this node's processor."
		y.fix(fixStart, "the image exists for the node's processor, or the pod runs on another kind of node")
	case "tls":
		y.Lead = "The node does not trust the certificate of registry " + reg + "."
		y.fix(fixStart, "the node trusts the registry's certificate")
	case "dns":
		y.Lead = "The node cannot find registry " + reg + " by name."
		y.fix(fixStart, "the node can look up "+reg)
	case "network":
		y.Lead = "The node cannot reach registry " + reg + "."
		y.fix(fixStart, "the node can reach "+reg)
	case "disk":
		y.Lead = "The node has no disk space left for image " + image + "."
		y.fix(fixStart, "disk space is freed on the node")
	case "never":
		y.Lead = "Image " + image + " is not on the node, and the pod may not pull it."
		y.fix(fixStart, "the image is loaded onto the node, or its pull policy is not Never")
	case "name":
		y.Lead = image + " is not a valid image name."
		y.fix(fixStart, "the pod names a valid image")
	default:
		y.Lead = "The node cannot pull image " + image + "."
		y.fix(fixStart, "the pull succeeds")
	}
	short := msg
	if i := strings.LastIndex(short, `": `); i >= 0 && i+3 < len(short) {
		short = short[i+3:]
	}
	y.fact(toneBad, text, whyCut(short, 240), src, "")
	if tries > 0 {
		y.fact(toneWarn, "Tried "+whyTimes(tries), "It waits longer after each try, up to 5 minutes", "event Pulling", "")
	}
	w.sameImage(y, p, image)
	if n := len(p.spec.ImagePullSecrets); n > 0 && (answer == "denied" || answer == "login") {
		var names []string
		for _, s := range p.spec.ImagePullSecrets {
			names = append(names, s.Name)
		}
		y.fact("", "It has "+plural(n, "a pull secret", "pull secrets")+": "+whyList(names, 3), "", "pod spec.imagePullSecrets", "")
	}
	return y
}

// sameImage says whether another pod runs the image: then the image exists, and the trouble is
// with this node or this pod.
func (w *k8sWhyer) sameImage(y *k8sWhy, p *whyPod, image string) {
	waits := 0
	for _, it := range w.m.ofKind("Pod") {
		q := w.podOf(it)
		if q == p {
			continue
		}
		for _, c := range q.conts {
			if c.spec.Image != image {
				continue
			}
			if c.State.Running == nil && c.State.Terminated == nil {
				waits++
				break
			}
			where := "on " + q.spec.NodeName
			if q.spec.NodeName == p.spec.NodeName {
				where = "on the same node"
			}
			y.fact(toneOK, "Pod "+q.name+" has the same image", "So the image exists. That pod is "+where, "container status", q.uid)
			return
		}
	}
	if waits > 0 {
		y.fact("", whyCount(waits, "other pod waits", "other pods wait")+" for the same image", "No pod here has it", "container status of every pod", "")
		return
	}
	y.fact("", "No other pod here uses this image", "", "container status of every pod", "")
}

// ---------------------------------------------------------------- crashes

var whySignals = map[int]string{1: "SIGHUP", 2: "SIGINT", 3: "SIGQUIT", 4: "SIGILL", 5: "SIGTRAP", 7: "SIGBUS", 8: "SIGFPE", 13: "SIGPIPE", 14: "SIGALRM"}

func (t *whyTerm) signal() int {
	if t.Signal == 0 && t.ExitCode > 128 && t.ExitCode <= 128+64 {
		return t.ExitCode - 128
	}
	return t.Signal
}

// k8sExitMeaning says what an exit code means, in words.
func k8sExitMeaning(t *whyTerm) string {
	if t.Reason == "OOMKilled" {
		return "killed for using too much memory"
	}
	switch sig := t.signal(); {
	case sig == 9:
		return "killed by force (SIGKILL), by the node or because it did not stop in time"
	case sig == 15:
		return "asked to stop (SIGTERM), and it stopped"
	case sig == 11:
		return "crashed on a bad memory access (SIGSEGV)"
	case sig == 6:
		return "gave up by itself (SIGABRT), as a program does on an internal error"
	case sig > 0:
		if n := whySignals[sig]; n != "" {
			return "ended by the signal " + n
		}
		return fmt.Sprintf("ended by signal %d", sig)
	}
	switch t.ExitCode {
	case 0:
		return "finished without an error"
	case 1:
		return "the program reported an error"
	case 2:
		return "the program reported an error, often wrong options or a missing file"
	case 126:
		return "the command was found but could not be run"
	case 127:
		return "the command was not found in the image"
	case 128:
		return "the container could not be started"
	case 255:
		return "the program ended with an error it gives no number for"
	}
	return "an error code of the program itself"
}

func whyOOMLead(c whyContSt) string {
	if l := whyQty("memory", c.spec.Resources.Limits["memory"]); l > 0 {
		return c.who() + " was killed for using more memory than its limit of " + whyBytes(l) + "."
	}
	return c.who() + " was killed because its node ran out of memory."
}

// exitFacts adds how a run ended: the code, its meaning, the container's own last words.
func (w *k8sWhyer) exitFacts(y *k8sWhy, c whyContSt, t *whyTerm) {
	d := k8sExitMeaning(t)
	d = strings.ToUpper(d[:1]) + d[1:]
	if r := t.ran(); r != "" {
		d += ". " + r
	}
	text := fmt.Sprintf("Exit code %d", t.ExitCode)
	if t.Reason != "" && t.Reason != "Error" && t.Reason != "Completed" {
		text += ", " + t.Reason
	}
	src := w.src("container status", t.FinishedAt)
	y.fact(toneBad, text, d, src, "")
	if t.Message != "" {
		y.fact(toneBad, "Its last message", whyCut(t.Message, 240), src, "")
		y.raw(t.Message)
	}
	if t.Reason == "OOMKilled" {
		if l := whyQty("memory", c.spec.Resources.Limits["memory"]); l > 0 {
			y.fact(toneWarn, "Memory limit "+whyBytes(l), "The container is killed the moment it needs more", "pod spec, container "+c.Name, "")
		} else {
			y.fact(toneWarn, "It has no memory limit", "So the whole node was short of memory, not only this container", "pod spec, container "+c.Name, "")
		}
	}
}

var whyBackoffRe = regexp.MustCompile(`back-off (\S+) restarting`)

// k8sBackoff is how long Kubernetes waits before it starts the container again: what it says
// itself, or 10 s doubled at each restart up to 5 minutes.
func k8sBackoff(c whyContSt) time.Duration {
	if wt := c.State.Waiting; wt != nil {
		if m := whyBackoffRe.FindStringSubmatch(wt.Message); m != nil {
			if d, err := time.ParseDuration(m[1]); err == nil {
				return d
			}
		}
	}
	d := 10 * time.Second
	for i := 1; i < c.RestartCount && d < 5*time.Minute; i++ {
		d *= 2
	}
	return whyMin(d, 5*time.Minute)
}

func (w *k8sWhyer) contCrash(p *whyPod, c whyContSt) *k8sWhy {
	y := &k8sWhy{}
	t := c.State.Terminated
	if t == nil {
		t = c.LastState.Terminated
	}
	known := t != nil
	if !known {
		t = &whyTerm{ExitCode: -1}
	}
	oom, probe := t.Reason == "OOMKilled", w.killedByProbe(p, c)
	pname := ""
	if probe != nil {
		pname = whyTail(whyProbeName(probe.Message))
	}
	switch {
	case oom:
		y.Lead = whyOOMLead(c)
		y.fix(fixReady, "container "+c.Name+" has a higher memory limit, or needs less memory")
		if c.spec.Resources.Limits["memory"] == "" {
			y.Fixes[0] = "the node has memory to spare"
		}
	case probe != nil:
		y.Lead = c.who() + " is restarted again and again because its " + pname + " fails."
		y.fix(fixReady, "the program answers its "+pname+", or the probe gives it more time")
	case !known:
		y.Lead = c.who() + " keeps failing after it starts."
		y.fix(fixReady, "the program stops failing. The end of its log says what it could not do")
	case t.ExitCode == 0:
		y.Lead = c.who() + " finishes and is started again: this pod is meant to keep running."
		y.fix(fixReady, "the container runs a program that does not end")
	case t.ExitCode >= 126 && t.ExitCode <= 128:
		y.Lead = c.who() + " cannot run: " + k8sExitMeaning(t) + "."
		y.fix(fixReady, "the pod names a command that the image has and can run")
	case t.signal() > 0:
		y.Lead = c.who() + " keeps being stopped: " + k8sExitMeaning(t) + "."
		y.fix(fixReady, "nothing stops it any more. The end of its log and the node's events say who did")
	default:
		y.Lead = fmt.Sprintf("%s starts and then fails with exit code %d.", c.who(), t.ExitCode)
		y.fix(fixReady, "the program stops failing. The end of its log says what it could not do")
	}
	if c.init && !c.sidecar() {
		y.Body = "The pod's other containers start only when it has finished."
	}
	if known {
		w.exitFacts(y, c, t)
	}
	if probe != nil {
		y.fact(toneBad, whyProbeName(probe.Message)+" fails", whyCut(whyProbeOutput(probe.Message), 240), w.eventSrc(*probe), "")
		y.raw(probe.Message)
	}
	src := "container status"
	for _, e := range w.eventsOf(p.it) {
		if e.Reason == "BackOff" && strings.Contains(e.Message, "restarting failed container") {
			src = w.eventSrc(e)
			y.raw(e.Message)
			break
		}
	}
	if c.State.Waiting != nil {
		y.raw(c.State.Waiting.Message)
	}
	back := k8sBackoff(c)
	d := "Kubernetes waits longer after each failure, up to 5 minutes. The wait is " + whyDur(back) + " now"
	if c.State.Running != nil {
		d = "It runs again, started " + w.ago(c.State.Running.StartedAt)
	} else if since, ok := w.since(t.FinishedAt); ok && since < back {
		d += ", so it starts again in about " + whyDur(back-since)
	}
	y.fact(toneWarn, whyRestarted(c.RestartCount), d, src, "")
	// The run that failed is over; the one after it, if any, has said little yet.
	y.Log = p.log(c.Name, c.RestartCount > 0)
	return y
}

// killedByProbe is the event of the liveness or startup probe that made Kubernetes restart the
// container, nil when the container ended by itself.
func (w *k8sWhyer) killedByProbe(p *whyPod, c whyContSt) *k8sEvent {
	var probe *k8sEvent
	killed := false
	for _, e := range w.eventsOf(p.it) {
		if e.Reason == "Killing" && strings.Contains(e.Message, c.Name+" failed ") && strings.Contains(e.Message, "probe") {
			killed = true
		}
		if probe == nil && e.Reason == "Unhealthy" && (strings.HasPrefix(e.Message, "Liveness") || strings.HasPrefix(e.Message, "Startup")) {
			probe = &e
		}
	}
	if killed {
		return probe
	}
	return nil
}

func whyProbeName(msg string) string {
	for _, k := range []string{"Liveness", "Startup", "Readiness"} {
		if strings.HasPrefix(msg, k) {
			return k + " probe"
		}
	}
	return "Probe"
}

func whyProbeOutput(msg string) string {
	for _, k := range []string{"probe failed:", "probe errored and resulted in unknown state:", "probe errored:"} {
		if _, rest, ok := strings.Cut(msg, k); ok {
			msg = rest
			break
		}
	}
	// A shell script run with -x prints its own lines too, each after a "+".
	var lines []string
	for _, l := range strings.Split(msg, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "+ ") && !strings.HasPrefix(l, "++ ") {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return strings.TrimSpace(msg)
	}
	return strings.Join(lines, "\n")
}

// ---------------------------------------------------------------- being made

var (
	whyMultiAttachRe = regexp.MustCompile(`Multi-Attach error for volume "([^"]+)"`)
	whyUsedByRe      = regexp.MustCompile(`already used by pod\(s\) (.+)$`)
	whyQuotedRe      = regexp.MustCompile(`image "([^"]+)"`)
)

// k8sPullSlow is when a pull is worth calling slow.
const k8sPullSlow = 5 * time.Minute

// podCreating reads a pod between getting its node and running its containers.
func (w *k8sWhyer) podCreating(p *whyPod, c whyContSt) *k8sWhy {
	y := &k8sWhy{}
	// The newest word on it: a mount that failed at first and then worked is not a reason.
	var bad, pull *k8sEvent
	var moved time.Time
	pulled := map[string]bool{}
	for _, e := range w.eventsOf(p.it) {
		at := whyTime(e.Last)
		switch e.Reason {
		case "FailedMount", "FailedAttachVolume", "FailedMapVolume", "FailedCreatePodSandBox", "NetworkNotReady", "FailedCreatePodContainer":
			if bad == nil && !moved.After(at) {
				bad = &e
			}
		case "Pulled", "Created", "Started", "Pulling":
			if at.After(moved) {
				moved = at
			}
			m := whyQuotedRe.FindStringSubmatch(e.Message)
			if m == nil {
				break
			}
			if e.Reason == "Pulled" {
				pulled[m[1]] = true
			} else if pull == nil && !pulled[m[1]] {
				pull = &e
			}
		}
	}
	if bad != nil {
		y.raw(bad.Message)
		src := w.eventSrc(*bad)
		if w.missingData(y, p, "It", bad.Message, src) {
			return y
		}
		if bad.Reason == "FailedCreatePodSandBox" || bad.Reason == "NetworkNotReady" {
			short := bad.Message[strings.LastIndex(bad.Message, ": ")+1:]
			y.Lead = "It cannot start because the node could not give it a network" + whyColon(whyCut(short, 120)) + "."
			y.fact(toneBad, "The node could not set up the pod", whyCut(bad.Message, 240), src, "")
			y.fix(fixStart, "the cluster's network plugin works on "+p.spec.NodeName)
			return y
		}
		w.volumeTrouble(y, p, *bad, src)
		return y
	}
	if pull != nil {
		img := whyQuotedRe.FindStringSubmatch(pull.Message)[1]
		d, _ := w.since(pull.Last)
		y.Lead, y.Body = "It is starting: the node pulls image "+img+".", ""
		if d > k8sPullSlow {
			y.Lead = "It still waits for the node to pull image " + img + "."
			y.Body = "The image is large, or the line to " + whyRegistry(img) + " is slow."
		}
		y.fact(toneWarn, "Pulling "+img, "For "+whyDur(d), w.eventSrc(*pull), "")
		w.sameImage(y, p, img)
		y.fix(fixStart, "the pull ends")
		return y
	}
	for _, x := range p.conts {
		if x.State.Running != nil && x.init && !x.sidecar() {
			y.Lead = "It is starting: init container " + x.Name + " runs first."
			y.fact(toneWarn, x.who()+" is running", "The other containers start when it has finished", w.src("container status, started", x.State.Running.StartedAt), "")
			y.fix(fixStart, "init container "+x.Name+" finishes")
			y.Log = p.log(x.Name, false)
			return y
		}
	}
	cond, _ := whyCondition(p.conds, "PodScheduled")
	since := orDefault(cond.At, orDefault(p.st.StartTime, p.it.Metadata.CreationTimestamp))
	d, _ := w.since(since)
	y.Lead = "It is starting on " + p.spec.NodeName + "."
	if d >= k8sStuckCreating {
		y.Lead = "It has not started yet, and the node gives no reason."
		y.fix(fixStart, "the kubelet on "+p.spec.NodeName+" gets further. Its own log says what it waits for")
	}
	detail := "No container has reported yet"
	if c.State.Waiting != nil && c.State.Waiting.Reason != "" {
		detail = c.Name + ": " + whyTail(whyWords(c.State.Waiting.Reason))
	}
	y.fact(toneWarn, "It has its node, "+p.spec.NodeName, detail, w.src("pod status", since), "")
	return y
}

// volumeTrouble reads FailedMount and FailedAttachVolume.
func (w *k8sWhyer) volumeTrouble(y *k8sWhy, p *whyPod, e k8sEvent, src string) {
	name := ""
	for _, re := range []*regexp.Regexp{whyVolumeRe, whyMultiAttachRe} {
		if m := re.FindStringSubmatch(e.Message); m != nil {
			name = m[1]
		}
	}
	label, claim := "its volume", (*k3dRawItem)(nil)
	if name != "" {
		label += " " + name
	}
	pv := w.m.find("PersistentVolume", "", name)
	if pv != nil {
		if cs := w.related(k8sUID(pv), edgeMounts, "PersistentVolumeClaim", true); len(cs) > 0 {
			claim, label = cs[0], "the volume of claim "+cs[0].Metadata.Name
		}
	}
	if whyMultiAttachRe.MatchString(e.Message) {
		y.Lead = "It waits for " + label + ", which is still attached to another node."
		y.fact(toneBad, "The volume is in use elsewhere", "It can be attached to one node at a time", src, whyUIDOf(claim))
		held := false
		if claim != nil {
			for _, it := range w.related(k8sUID(claim), edgeMounts, "Pod", true) {
				q := w.podOf(it)
				if q == p || q.spec.NodeName == "" || q.spec.NodeName == p.spec.NodeName {
					continue
				}
				d := "On " + q.spec.NodeName
				if n := w.nodeOf(q.spec.NodeName); n != nil && n.lost() {
					d += ", which is not ready, so the volume is not let go"
				}
				held = true
				y.fact(toneWarn, "Pod "+q.name+" holds it", d, "pod spec", q.uid)
				y.fix(fixStart, q.name+" is gone and the volume is detached from "+q.spec.NodeName)
			}
		}
		if m := whyUsedByRe.FindStringSubmatch(e.Message); m != nil && !held {
			y.fact(toneWarn, "Used by "+m[1], "", src, "")
			y.fix(fixStart, m[1]+" is gone and the volume is detached")
		} else if !held {
			y.fix(fixStart, "the volume is detached from the other node, which Kubernetes does by itself some minutes after that node is gone")
		}
		return
	}
	verb := "mount"
	if e.Reason == "FailedAttachVolume" {
		verb = "attach"
	}
	y.Lead = "It cannot start because the node cannot " + verb + " " + label + whyColon(whyMountCause(e.Message)) + "."
	if whyHas(e.Message, "timed out waiting", "deadline exceeded") {
		y.Lead = "It waits for the node to " + verb + " " + label + ", which takes too long."
	}
	y.fact(toneBad, "The node could not "+verb+" it", whyCut(e.Message, 240), src, whyUIDOf(claim))
	if pv != nil {
		var s struct{ CSI struct{ Driver string } }
		json.Unmarshal(pv.Spec, &s)
		if s.CSI.Driver != "" {
			y.fact("", "The volume belongs to the storage driver "+s.CSI.Driver, "Its pods do the attaching and mounting", "PersistentVolume "+pv.Metadata.Name, k8sUID(pv))
			if verb == "attach" { // done from the controller, not from the node
				y.fix(fixStart, "the storage driver "+s.CSI.Driver+" runs in the cluster and answers")
				return
			}
			y.fix(fixStart, "the storage driver "+s.CSI.Driver+" works on "+p.spec.NodeName)
			return
		}
	}
	y.fix(fixStart, p.spec.NodeName+" can "+verb+" the volume")
}

// whyMountCause is the part of a mount error that says what went wrong: the output of the mount
// command, or what the last program in the chain said.
func whyMountCause(msg string) string {
	if _, out, ok := strings.Cut(msg, "Output:"); ok {
		msg = out
	} else if _, out, ok := strings.Cut(msg, "desc = "); ok {
		msg = out
	} else if loc := whyVolumeRe.FindStringIndex(msg); loc != nil {
		msg = strings.TrimLeft(msg[loc[1]:], " :")
	} else {
		return ""
	}
	msg, _, _ = strings.Cut(strings.TrimSpace(msg), "\n")
	if i := strings.LastIndex(msg, ": "); i >= 0 && len(msg)-i > 12 {
		msg = msg[i+2:]
	}
	return whyCut(msg, 120)
}

// ---------------------------------------------------------------- running, not ready

// contUnready reads a container that runs and is not ready: which probe fails, with its output.
func (w *k8sWhyer) contUnready(p *whyPod, c whyContSt) *k8sWhy {
	y := &k8sWhy{}
	started := c.State.Running.StartedAt
	ran, _ := w.since(started)
	probe, kind := c.spec.ReadinessProbe, "Readiness"
	if c.spec.StartupProbe != nil && c.Started != nil && !*c.Started {
		probe, kind = c.spec.StartupProbe, "Startup"
	}
	pname := strings.ToLower(kind) + " probe"
	out := ""
	var fail *k8sEvent
	for _, e := range w.eventsOf(p.it) {
		if e.Reason == "Unhealthy" && strings.HasPrefix(e.Message, kind) && !whyTime(e.Last).Before(whyTime(started)) {
			fail, out = &e, whyProbeOutput(e.Message)
			y.raw(e.Message)
			break
		}
	}
	// Still inside the time its own probes allow for a start: nothing is wrong yet.
	starting := probe != nil && ran <= probe.window()
	tone := toneBad
	switch {
	case probe == nil:
		y.Lead = c.who() + " runs but is not marked ready."
		y.fix(fixReady, "the node marks the container ready")
	case starting:
		tone = toneWarn
		y.Lead = c.who() + " is starting: its " + pname + " has not passed yet."
		y.Body = "A probe that fails this early is how a start looks."
		y.fix(fixReady, "the program finishes starting and answers its probe")
	case out != "":
		y.Lead = c.who() + " runs, but its " + pname + " fails: " + whyTail(whyCut(out, 140)) + "."
		y.fix(fixReady, "the program answers its "+pname+", which now says: "+whyTail(whyCut(out, 140)))
	default:
		y.Lead = c.who() + " runs, but its " + pname + " has not passed."
		y.fix(fixReady, "the program answers its "+pname)
	}
	if fail != nil {
		y.fact(tone, kind+" probe fails", whyCut(orDefault(out, fail.Message), 240), w.eventSrc(*fail), "")
	}
	if probe != nil {
		if s := probe.what(); s != "" {
			y.fact("", "What the probe does", s, "pod spec, container "+c.Name, "")
		}
	}
	y.fact("", "Running for "+whyDur(ran), "", w.src("container status, started", started), "")
	if t := c.LastState.Terminated; c.RestartCount > 0 && t != nil {
		y.fact(toneWarn, whyRestarted(c.RestartCount), fmt.Sprintf("The last run ended with exit code %d: %s", t.ExitCode, k8sExitMeaning(t)), w.src("container status", t.FinishedAt), "")
	}
	if db, ok := w.m.DB[p.uid]; ok {
		w.dbFact(y, db)
	}
	y.Log = p.log(c.Name, false)
	return y
}

// dbFact is what the database itself says, when it was asked.
func (w *k8sWhyer) dbFact(y *k8sWhy, db k8sDBReading) {
	src := w.src("the database itself", db.At.UTC().Format(time.RFC3339Nano))
	if db.Err != "" {
		y.fact(toneWarn, "The database did not answer", whyCut(db.Err, 200), src, "")
		return
	}
	var parts []string
	for _, k := range whySortedKeys(db.Facts) {
		parts = append(parts, k+": "+db.Facts[k])
	}
	y.fact("", "The database says: "+orDefault(db.Role, "no role yet"), strings.Join(parts, ", "), src, "")
}

// ---------------------------------------------------------------- terminating

func (w *k8sWhyer) podTerminating(p *whyPod) *k8sWhy {
	y := &k8sWhy{}
	md := p.it.Metadata
	asked, grace := whyAsked(p.it)
	over := w.m.At.Sub(whyTime(md.DeletionTimestamp))
	lost := false
	var running []string
	for _, c := range p.conts {
		if c.State.Running != nil {
			running = append(running, c.Name)
		}
	}
	n, nf := w.nodeOf(p.spec.NodeName), len(md.Finalizers)
	switch {
	case n != nil && n.lost():
		lost = true
		y.Lead = "It cannot finish because its node " + n.name + " is not ready, so nobody can say that it has stopped."
		w.nodeLostFact(y, n)
		y.fix(fixDelete, n.name+" is ready again", n.name+" is removed from the cluster, if it will not come back")
	case n == nil && p.spec.NodeName != "" && len(w.allNodes()) > 0:
		y.Lead = "It cannot finish because its node " + p.spec.NodeName + " is no longer in the cluster."
		lost = true
		y.fact(toneBad, "Node "+p.spec.NodeName+" is gone", "", "the list of nodes", "")
		y.fix(fixDelete, "Kubernetes clears the pods of the lost node, which it does by itself after some minutes")
	case over < 0:
		y.Lead = "It is shutting down, within the time it has for that."
	case len(running) > 0:
		y.Lead = "It should have stopped by now, but " + plural(len(running), "container "+running[0]+" still runs", whyCount(len(running), "container", "containers")+" still run") + "."
		y.fix(fixDelete, whyList(running, 3)+plural(len(running), " stops", " stop"))
	case nf == 1:
		y.Lead = "It has stopped, but its finalizer " + md.Finalizers[0] + " still holds it."
	case nf > 1:
		y.Lead = fmt.Sprintf("It has stopped, but %d finalizers still hold it.", nf)
	default:
		y.Lead = "It has stopped and is about to go."
	}
	src := w.src("pod metadata.deletionTimestamp, less its grace period", asked)
	switch {
	case lost:
		y.fact(toneWarn, "It was asked to stop", "The node was not there to hear it", src, "")
	case over >= 0:
		y.fact(toneWarn, "It was asked to stop, and its time for that has run out", "It had "+whyDur(grace), src, "")
	default:
		y.fact(toneWarn, "It was asked to stop", "It has "+whyDur(grace)+" for that, "+whyDur(-over)+" of them left. Then its containers are killed", src, "")
	}
	if c, ok := whyCondition(p.conds, "DisruptionTarget"); ok && c.Status == "True" {
		text := map[string]string{
			"EvictionByEvictionAPI":  "Something asked for it to be evicted, as a drain of its node does",
			"DeletionByTaintManager": "Kubernetes deleted it because its node was away for too long",
			"PreemptionByScheduler":  "It had to make room for a pod with a higher priority",
			"DeletionByPodGC":        "Kubernetes cleared it because its node is gone",
			"TerminationByKubelet":   "Its node stopped it to save itself",
		}[c.Reason]
		y.fact("", orDefault(text, whyWords(c.Reason)), whyCut(c.Message, 200), w.src("pod condition DisruptionTarget", c.At), "")
	}
	for _, c := range p.conts {
		if t := c.State.Terminated; t != nil && !c.init {
			y.fact(toneDone, c.who()+" has stopped", fmt.Sprintf("Exit code %d: %s", t.ExitCode, k8sExitMeaning(t)), w.src("container status", t.FinishedAt), "")
		} else if c.State.Running != nil && lost {
			y.fact("", c.who()+" was running when the node was last heard", "", w.src("container status, started", c.State.Running.StartedAt), "")
		}
	}
	if !lost && len(running) > 0 {
		y.fact(toneWarn, whyList(running, 4)+plural(len(running), " still runs", " still run"), "", "container status", "")
	}
	w.finalizerFacts(y, p.it)
	for _, e := range w.eventsOf(p.it) {
		if e.Type == "Warning" && (e.Reason == "FailedKillPod" || e.Reason == "FailedPreStopHook" || e.Reason == "FailedUnmount") {
			y.fact(toneBad, whyWords(e.Reason), whyCut(e.Message, 240), w.eventSrc(e), "")
			y.raw(e.Message)
			break
		}
	}
	return y
}

// whyAsked is when an object was asked to go, and how long it was given: its deletionTimestamp is
// the end of that time, which can lie half an hour ahead (CloudNativePG gives its pods 30 minutes).
func whyAsked(it *k3dRawItem) (asked string, grace time.Duration) {
	var o struct {
		Metadata struct{ DeletionGracePeriodSeconds int64 }
	}
	json.Unmarshal(it.Raw, &o)
	grace = time.Duration(o.Metadata.DeletionGracePeriodSeconds) * time.Second
	t := whyTime(it.Metadata.DeletionTimestamp)
	if t.IsZero() {
		return "", grace
	}
	return t.Add(-grace).UTC().Format(time.RFC3339), grace
}
