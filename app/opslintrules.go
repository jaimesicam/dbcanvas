package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// opslintrules.go: the rules of spec 7.4 about upgrades, members, resources, placement, finalizers and
// budgets. Storage, backups, TLS, probes and the support matrix are in opslintrules2.go.

var opsLintRules []opsLintRule

func init() { // the runner reads the list, and the rules read the runner
	opsLintRules = []opsLintRule{
		{"upgrade-auto", "upgrade-auto", "Automatic upgrades are off, so the database changes version only when somebody decides it.", lintUpgradeAuto},
		{"unsafe-flags", "unsafe-flags", "No flag switches the operator's own safety checks off.", lintUnsafe},
		{"members", "members", "There are at least three members, and where members vote, an odd number of votes.", lintMembers},
		{"no-limits", "no-limits", "Every part has a memory and a CPU limit.", lintLimits},
		{"requests-low", "no-limits", "Requests are not far below the limits.", lintRequests},
		{"anti-affinity-off", "anti-affinity", "Members are kept on different nodes.", lintAffinityOff},
		{"anti-affinity-nodes", "anti-affinity", "There are enough nodes for the members to be kept apart.", lintAffinityNodes},
		{"finalizer-deletes", "finalizer-deletes", "Deleting the custom resource does not delete the volumes or the backups.", lintFinalizer},
		{"paused", "paused", "The cluster is not paused.", lintPaused},
		{"backup-no-storage", "backup-storage", "Backups that are switched on or scheduled have a storage to go to.", lintBackupStorage},
		{"backup-no-secret", "backup-storage", "Every backup storage has a Secret, and the Secret is there.", lintBackupSecret},
		{"backup-example", "backup-storage", "No backup storage is still the example from cr.yaml.", lintBackupExample},
		{"pitr-no-storage", "pitr-storage", "Point-in-time recovery has a storage to write to.", lintPITR},
		{"tls-off", "tls-off", "TLS is on.", lintTLS},
		{"budget-nothing", "budget", "The disruption budget lets a node be drained.", lintBudgetNothing},
		{"budget-everything", "budget", "The disruption budget protects the members.", lintBudgetEverything},
		{"crversion-behind", "crversion", "The custom resource is of the operator's own version.", lintCRVersion},
		{"storage-no-expand", "storage-expand", "Volumes that are nearly full can be made larger.", lintExpand},
		{"probes-changed", "probes", "The probes have the operator's own timings.", lintProbes},
		{"matrix-kubernetes", "matrix", "The operator's release was tested on this version of Kubernetes.", lintMatrixKube},
		{"matrix-database", "matrix", "The operator's release offers this version of the database.", lintMatrixDB},
		{"matrix-operator", "matrix", "The operator's release is supported, and belongs to what runs it.", lintMatrixOperator},
	}
}

// ---------------------------------------------------------------- upgrades and flags

func lintUpgradeAuto(l *opsLinter) {
	const f = "spec.upgradeOptions.apply"
	switch l.eng {
	case "pxc", "ps", "psmdb":
	default:
		l.none()
		return
	}
	v := l.str(f)
	if v == "" || strings.EqualFold(v, "disabled") || strings.EqualFold(v, "never") {
		return // an empty one is "disabled" to these operators
	}
	at := l.str("spec.upgradeOptions.schedule")
	what := "The operator asks the version service for a new version"
	if at != "" {
		what += " on the schedule " + at
	}
	d := what + ", and restarts the members one by one into it. Nobody decides the moment, and a new version can arrive in the middle of a problem."
	if v[0] >= '0' && v[0] <= '9' {
		d = "The operator moves the database to version " + v + " by itself. After that it stays there."
	}
	l.add(opsLint{Title: "Automatic upgrades are on", Detail: d, Field: f, Value: v, Better: "disabled, and an upgrade by hand at a time you choose"}, "Upgrades are applied by the operator: "+v)
}

var opsUnsafeSays = map[string]string{
	"tls":                               "It lets the cluster run without TLS.",
	"pxcsize":                           "It allows fewer than three members, or an even number of them.",
	"mysqlsize":                         "It allows a number of members the operator would refuse.",
	"replsetsize":                       "It allows a replica set the operator would refuse for its size.",
	"mongossize":                        "It allows a single mongos.",
	"proxysize":                         "It allows a single proxy, so a restart of it cuts every connection.",
	"proxy":                             "It allows a cluster without a proxy.",
	"orchestrator":                      "It allows asynchronous replication without Orchestrator, so nothing fails over.",
	"orchestratorsize":                  "It allows an Orchestrator that has no majority after one loss.",
	"backupifunhealthy":                 "It lets a backup start while the cluster is not healthy.",
	"backupnonreadycluster":             "It lets a backup start while the cluster is not ready.",
	"terminationgraceperiod":            "It allows a member to be killed before it can shut down cleanly.",
	"asyncfailoverwithpossibledataloss": "It allows a failover that loses the transactions the failed primary had not sent yet.",
}

func lintUnsafe(l *opsLinter) {
	hit := func(f, name string) {
		says := opsUnsafeSays[strings.ToLower(name)]
		if says == "" {
			says = "It switches one of the operator's safety checks off."
		}
		l.add(opsLint{Title: "The safety check " + name + " is switched off", Detail: says + " The operator no longer warns about it or refuses it.", Field: f, Value: "true",
			Better: "false, once the cluster passes the check"}, "An unsafe setting is allowed")
	}
	switch l.eng {
	case "pxc", "ps", "psmdb":
		flags, _ := l.o.Get("spec.unsafeFlags").(map[string]any)
		for _, k := range whySortedKeys(flags) {
			if opsText1(flags[k]) == "true" {
				hit("spec.unsafeFlags."+k, k)
			}
		}
		if l.on("spec.allowUnsafeConfigurations") {
			l.add(opsLint{Title: "All safety checks of the operator are switched off", Detail: "With allowUnsafeConfigurations the operator accepts any number of members, a cluster without TLS, and more. Newer releases have one flag for each check.",
				Field: "spec.allowUnsafeConfigurations", Value: "true", Better: "false, and the one flag of spec.unsafeFlags that is really needed"}, "Unsafe configurations are allowed")
		}
	case "everest":
		if l.on("spec.allowUnsafeConfiguration") {
			l.add(opsLint{Title: "All safety checks of the operator are switched off", Detail: "OpenEverest passes this on to the database's operator, which then accepts any number of members.",
				Field: "spec.allowUnsafeConfiguration", Value: "true", Better: "false"}, "Unsafe configurations are allowed")
		}
	default:
		l.none()
	}
}

// ---------------------------------------------------------------- members

func opsMembers(n int) string {
	if n == 1 {
		return "one member"
	}
	return fmt.Sprintf("%d members", n)
}

func lintMembers(l *opsLinter) {
	if p := l.paused(); p != "" {
		l.skip("The cluster is paused.")
		return
	}
	parts := l.data()
	if l.db == "pg" || l.db == "pgo" {
		// Instance sets are one PostgreSQL cluster: they are counted together.
		if len(parts) == 0 {
			return
		}
		all := parts[0]
		for _, p := range parts[1:] {
			all.Size += p.Size
		}
		all.Name = "instances"
		if len(parts) > 1 {
			all.Name = "the instance sets together"
		}
		parts = []opsLintPart{all}
	}
	for _, p := range parts {
		votes := p.Size + p.Arbiters + p.Hidden
		f := p.SizePath
		switch {
		case p.Size < 0:
			l.skip("The custom resource does not say how many members there are.")
		case p.Size == 0:
		case votes == 1:
			d := "There is nothing to fail over to: a restart, a full disk or a lost node stops the database."
			l.add(opsLint{Title: l.named(p) + " has one member", Detail: d, Field: f, Value: "1", Better: "3"}, "One member is asked for")
		case p.Quorum && votes == 2:
			l.add(opsLint{Title: l.named(p) + " has two members and no arbiter", Detail: "A majority of two is two. When either is lost, the other one has no majority and stops accepting writes, so two members are less available than one.",
				Field: f, Value: "2", Better: l.oddWord(p, 3)}, "Two members are asked for")
		case votes == 2:
			l.add(opsLint{Title: l.named(p) + " has two members", Detail: "While one of them is down or being restarted, nothing is left to fail over to.", Field: f, Value: "2", Better: "3"}, "Two members are asked for")
		case p.Quorum && votes%2 == 0:
			l.add(opsLint{Title: fmt.Sprintf("%s has an even number of votes: %d", l.named(p), votes),
				Detail: fmt.Sprintf("%d votes survive the loss of %d, the same as %d votes. When the network splits them in halves, neither half has a majority and writes stop.", votes, (votes-1)/2, votes-1),
				Field:  f, Value: fmt.Sprint(p.Size), Better: l.oddWord(p, votes+1)}, fmt.Sprintf("%s are asked for", opsMembers(p.Size)))
		}
	}
}

func (l *opsLinter) oddWord(p opsLintPart, n int) string {
	if l.db == "psmdb" {
		return fmt.Sprintf("%d members, or an arbiter beside these", n)
	}
	return fmt.Sprint(n)
}

// named is a part as a sentence begins with it.
func (l *opsLinter) named(p opsLintPart) string {
	switch p.Name {
	case "pxc", "mysql", "database", "instances", "instance set":
		return "The cluster"
	case "config servers":
		return "The config server replica set"
	case "the instance sets together":
		return "The cluster, over its instance sets,"
	}
	return strings.ToUpper(p.Name[:1]) + p.Name[1:]
}

// podsWord is the pods of a part inside a sentence: "pxc pods", "pods of replica set rs0".
func (p opsLintPart) podsWord() string {
	switch p.Name {
	case "instances", "database":
		return "database pods"
	}
	if strings.Contains(p.Name, " ") {
		return "pods of " + strings.TrimPrefix("the "+p.Name, "the the ")
	}
	return p.Name + " pods"
}

// ---------------------------------------------------------------- limits and requests

// has is a part's limit or request: what the custom resource asks for, and where it says nothing, what the
// pods run with (the operator, or a LimitRange of the namespace, can have put it there).
func (l *opsLinter) has(p opsLintPart, what, res string) (string, bool) {
	if p.Limits != "" {
		if v := l.str(p.Limits + "." + what + "." + res); v != "" {
			return v, true
		}
		if l.eng == "everest" {
			if v := l.str(p.Limits + "." + res); v != "" {
				return v, true
			}
		}
	}
	for _, pod := range p.Pods {
		if v := pod.Str("spec.containers[name=" + p.Container + "].resources." + what + "." + res); v != "" {
			return v, true
		}
	}
	return "", false
}

func (l *opsLinter) resField(p opsLintPart, what, res string) string {
	if p.Limits == "" {
		return p.Path
	}
	if l.eng == "everest" {
		return p.Limits + "." + res
	}
	return p.Limits + "." + what + "." + res
}

func lintLimits(l *opsLinter) {
	for _, p := range l.parts {
		if p.Size == 0 || p.Limits == "" && len(p.Pods) == 0 {
			continue
		}
		_, mem := l.has(p, "limits", "memory")
		_, cpu := l.has(p, "limits", "cpu")
		switch {
		case !mem:
			title, d := "The "+p.podsWord()+" have no memory limit", "One of them can take all the memory of its node. The kernel then kills whatever it picks there, which can be another member."
			if !cpu {
				title = "The " + p.podsWord() + " have no memory and no CPU limit"
			}
			if _, req := l.has(p, "requests", "memory"); !req {
				d += " There is no memory request either, so under memory pressure these pods are among the first to be evicted, and the scheduler does not count them."
			}
			better := "a memory limit, with the request at the same value"
			if p.Data {
				better += ", and the database's memory settings below it"
			}
			l.add(opsLint{Title: title, Detail: d, Field: l.resField(p, "limits", "memory"), Better: better}, "No memory limit is set")
		case !cpu:
			l.add(opsLint{Title: "The " + p.podsWord() + " have no CPU limit", Detail: "They can use all of their node, which slows the other pods there. That is often chosen on purpose for a database: with a request that holds, it is no fault.",
				Field: l.resField(p, "limits", "cpu"), Better: "a CPU request that fits the load; a limit where nodes are shared"}, "No CPU limit is set")
		}
	}
}

func lintRequests(l *opsLinter) {
	for _, p := range l.parts {
		for _, r := range []struct {
			res, word string
			share     float64
			d         string
		}{
			{"memory", "memory", 0.5, "The scheduler counts only the request, so a node can be given more than it holds. When memory runs out there, a pod that uses more than it asked for is killed first."},
			{"cpu", "CPU", 0.25, "The scheduler counts only the request, so a node can be given more than it holds. When its CPU is busy, each pod gets a share by its request."},
		} {
			lim, ok1 := l.has(p, "limits", r.res)
			req, ok2 := l.has(p, "requests", r.res)
			if !ok1 || !ok2 {
				continue // a limit alone is also the request
			}
			a, b := whyQty(r.res, req), whyQty(r.res, lim)
			if a <= 0 || b <= 0 || float64(a) >= r.share*float64(b) {
				continue
			}
			l.add(opsLint{Title: fmt.Sprintf("The %s ask for %s %s and may use %s", p.podsWord(), req, r.word, lim), Detail: r.d, Field: l.resField(p, "requests", r.res), Value: req,
				Better: "a request at or near the limit: " + lim}, "The request is "+req+", the limit "+lim)
		}
	}
}

// ---------------------------------------------------------------- where the members run

// apart says how a pod is kept from its own kind: the topology keys that must differ, those that should.
func opsApart(pod *opsObj) (must, should []string) {
	same := func(sel any) bool {
		m, _ := sel.(map[string]any)
		s := &k8sSelector{}
		if !opsInto(m, s) {
			return false
		}
		return s.matches(pod.Metadata.Labels)
	}
	add := func(l *[]string, k any) {
		if s := opsText1(k); s != "" && !slices.Contains(*l, s) {
			*l = append(*l, s)
		}
	}
	const anti = "spec.affinity.podAntiAffinity."
	for _, t := range opsList(pod.Get(anti + "requiredDuringSchedulingIgnoredDuringExecution")) {
		if same(t["labelSelector"]) {
			add(&must, t["topologyKey"])
		}
	}
	for _, t := range opsList(pod.Get(anti + "preferredDuringSchedulingIgnoredDuringExecution")) {
		if x, _ := t["podAffinityTerm"].(map[string]any); x != nil && same(x["labelSelector"]) {
			add(&should, x["topologyKey"])
		}
	}
	for _, t := range opsList(pod.Get("spec.topologySpreadConstraints")) {
		if same(t["labelSelector"]) {
			add(&should, t["topologyKey"])
		}
	}
	return must, should
}

func lintAffinityOff(l *opsLinter) {
	for _, p := range l.parts {
		if p.Size < 2 || p.Affinity == "" {
			continue
		}
		off, value := false, ""
		if len(p.Pods) > 0 {
			off = true
			for _, pod := range p.Pods {
				if must, should := opsApart(pod); len(must)+len(should) > 0 {
					off = false
				}
			}
			value = l.str(p.Affinity)
		} else {
			value = l.str(p.Affinity)
			off = value == "none" || l.eng == "cnpg" && value == "false"
		}
		if !off {
			continue
		}
		field := p.Affinity
		if adv := strings.TrimSuffix(field, ".antiAffinityTopologyKey") + ".advanced"; strings.HasSuffix(field, ".antiAffinityTopologyKey") && l.o.Get(adv) != nil {
			field, value = adv, "without a rule against its own kind"
		}
		if len(value) > 80 {
			value = "without a rule against its own kind"
		}
		better := "kubernetes.io/hostname, or topology.kubernetes.io/zone where nodes are in several zones"
		switch l.eng {
		case "pg", "pgo":
			better = "a podAntiAffinity rule on kubernetes.io/hostname, as cr.yaml has"
		case "cnpg":
			better = "true, with podAntiAffinityType: required"
		case "everest":
			better = "a scheduling policy that keeps the pods on different nodes"
		}
		d := "One node can hold all of them, and its loss is then the loss of the whole cluster."
		if !p.Data {
			d = "One node can hold all of them, and its loss then cuts every connection."
		}
		if on := l.nodesUsed(p); on == 1 && len(p.Pods) > 1 {
			d = fmt.Sprintf("All %d run on one node now. Its loss is the loss of all of them.", len(p.Pods))
		}
		l.add(opsLint{Title: "Nothing keeps the " + p.podsWord() + " on different nodes", Detail: d, Field: field, Value: value, Better: better}, "No rule keeps these pods apart")
	}
}

func (l *opsLinter) nodesUsed(p opsLintPart) int {
	on := map[string]bool{}
	for _, pod := range p.Pods {
		if n := pod.Str("spec.nodeName"); n != "" {
			on[n] = true
		}
	}
	return len(on)
}

// domains counts the values of a topology key over the nodes that a pod may run on. Cordoned nodes count:
// that passes. known is false when the capture has no nodes.
func (l *opsLinter) domains(pod *opsObj, key string) (n int, known bool) {
	w := newK8sWhyer(l.c.Moment)
	seen := map[string]bool{}
	for _, node := range w.allNodes() {
		known = true
		if pod != nil {
			away := false
			for _, b := range w.nodeBlocks(w.podOf(pod.k3dRawItem), node) {
				away = away || b.Kind == schedTaint || b.Kind == schedLabels
			}
			if away {
				continue
			}
		}
		if v := node.it.Metadata.Labels[key]; v != "" {
			seen[v] = true
		}
	}
	return len(seen), known
}

func lintAffinityNodes(l *opsLinter) {
	for _, p := range l.parts {
		if p.Size < 2 || p.Affinity == "" {
			continue
		}
		var must, should []string
		var pod *opsObj
		for _, x := range p.Pods { // the ones made last tell what is asked for now
			if a, b := opsApart(x); pod == nil || x.Created() > pod.Created() {
				pod, must, should = x, a, b
			}
		}
		if pod == nil {
			if k := l.str(p.Affinity); strings.HasSuffix(p.Affinity, "antiAffinityTopologyKey") && k != "" && k != "none" {
				must = []string{k}
			}
		}
		for i, key := range append(slices.Clone(must), should...) {
			n, known := l.domains(pod, key)
			if !known {
				l.skip("The capture has no nodes.")
				return
			}
			if n >= p.Size {
				continue
			}
			// Of the wishes, the one about nodes speaks for all: an operator adds a second one for zones,
			// which most clusters do not have.
			if i >= len(must) && (len(must) > 0 || key != "kubernetes.io/hostname" && (n == 0 || slices.Contains(should, "kubernetes.io/hostname"))) {
				continue
			}
			where := fmt.Sprintf("%s in %s", whyCount(n, "node", "nodes"), "this cluster")
			word := "node"
			if key != "kubernetes.io/hostname" {
				where, word = whyCount(n, "value", "values")+" of "+key+" among the nodes", "place"
			}
			x := opsLint{Field: p.Affinity, Value: key, Better: fmt.Sprintf("at least %d nodes these pods may run on", p.Size)}
			if key != "kubernetes.io/hostname" {
				x.Better = fmt.Sprintf("nodes with at least %d values of %s, or kubernetes.io/hostname", p.Size, key)
			}
			if l.o.Get(p.Affinity) == nil || len(l.str(p.Affinity)) > 80 {
				x.Value = ""
			}
			if i < len(must) {
				x.Title = fmt.Sprintf("%d %s must be on different %ss, and there %s", p.Size, p.podsWord(), word, opsIsAre(n, where))
				x.Detail = fmt.Sprintf("The rule is strict, so %s stay Pending.", whyCount(p.Size-n, "of them", "of them"))
				if p.Size-n == 1 {
					x.Detail = "The rule is strict, so one of them stays Pending."
				}
				l.add(x, "The pods must differ in "+key)
			} else {
				x.Title = fmt.Sprintf("%d %s should be on different %ss, and there %s", p.Size, p.podsWord(), word, opsIsAre(n, where))
				x.Detail = "The rule is only a wish, so the pods run all the same, several on one " + word + ". The loss of that one takes them together."
				l.add(x, "The pods should differ in "+key)
			}
		}
	}
}

func opsIsAre(n int, s string) string {
	if n == 1 {
		return "is " + s
	}
	return "are " + s
}

// ---------------------------------------------------------------- finalizers, pause

var opsFinalizerDeletes = regexp.MustCompile(`delete-(?:[a-z]+-)?(pvc|backups?|pitr-chunks)$`)

func lintFinalizer(l *opsLinter) {
	switch l.eng {
	case "cnpg", "pgo":
		l.none() // no finalizer decides it: the claims belong to the cluster and go with it
		return
	}
	for i, f := range l.o.Metadata.Finalizers {
		m := opsFinalizerDeletes.FindStringSubmatch(f)
		if m == nil {
			continue
		}
		title, d := "Deleting the cluster deletes its volumes", "When the custom resource is deleted, by hand or by a tool that removes what is not in Git, the operator also deletes the claims of the data and the users' Secrets. Only a backup brings it back."
		switch {
		case strings.HasPrefix(m[1], "backup"):
			title, d = "Deleting the cluster deletes its backups", "When the custom resource is deleted, the operator also deletes the backups from their storage."
		case m[1] == "pitr-chunks":
			title, d = "Deleting the cluster deletes its point-in-time recovery data", "When the custom resource is deleted, the operator also deletes the oplog chunks from the backup storage. A backup can then be restored only to the moment it was taken."
		}
		l.addAt(opsLint{Title: title, Detail: d, Field: "metadata.finalizers", Value: f, Better: "without this finalizer, unless the cluster is meant to be thrown away"},
			l.o, fmt.Sprintf("metadata.finalizers[%d]", i), "This finalizer deletes data with the cluster")
	}
}

func lintPaused(l *opsLinter) {
	if f := l.paused(); f != "" {
		d := "The operator has stopped the cluster's pods on purpose. The volumes stay. That no pod runs is what was asked for."
		if l.eng == "cnpg" {
			d = "The cluster is hibernated: the operator has removed its pods on purpose and kept the volumes."
		}
		v := "true"
		if l.eng == "cnpg" {
			v = "on"
		}
		l.add(opsLint{Title: "The cluster is paused", Detail: d, Field: f, Value: v, Better: "false, when the database should serve"}, "The cluster is paused on purpose")
	}
	if l.eng == "pgo" && l.on("spec.paused") {
		l.add(opsLint{Title: "The operator has been told to leave this cluster alone", Detail: "With spec.paused the pods keep running, and the operator does nothing for the cluster: no change of the resource is carried out, and nothing is repaired.",
			Field: "spec.paused", Value: "true", Better: "false, once the reason is gone"}, "The operator does not act on this cluster")
	}
}

// ---------------------------------------------------------------- disruption budgets

// opsBudgetOf is a disruption budget of the cluster with the pods it covers.
type opsBudgetOf struct {
	o        *opsObj
	part     *opsLintPart
	pods     int // expected
	healthy  int
	allowed  int
	min, max string
}

func (l *opsLinter) budgets() (out []opsBudgetOf) {
	for _, o := range l.c.Kind("PodDisruptionBudget") {
		if o.Metadata.Namespace != l.cl.NS {
			continue
		}
		b := opsBudgetOf{o: o, min: o.Str("spec.minAvailable"), max: o.Str("spec.maxUnavailable")}
		covered := 0
		sel := &k8sSelector{}
		m, _ := o.Get("spec.selector").(map[string]any)
		opsInto(m, sel)
		for i := range l.parts {
			for _, pod := range l.parts[i].Pods {
				if sel.matches(pod.Metadata.Labels) {
					b.part = &l.parts[i]
					covered++
				}
			}
		}
		if b.part == nil {
			continue
		}
		n := func(p string) int { f, _ := o.Num(p); return int(f) }
		b.pods, b.healthy, b.allowed = n("status.expectedPods"), n("status.currentHealthy"), n("status.disruptionsAllowed")
		if b.pods == 0 {
			b.pods = covered
		}
		out = append(out, b)
	}
	return out
}

// keeps is how many pods must stay, as Kubernetes counts it.
func (b opsBudgetOf) keeps() int {
	amount := func(s string, up bool) int {
		if pc, ok := strings.CutSuffix(s, "%"); ok {
			f, _ := k8sNumber(pc)
			v := f * float64(b.pods) / 100
			n := int(v)
			if up && float64(n) < v {
				n++
			}
			return n
		}
		f, _ := k8sNumber(s)
		return int(f)
	}
	switch {
	case b.min != "":
		return amount(b.min, true)
	case b.max != "":
		return max(0, b.pods-amount(b.max, true))
	}
	return 0
}

func (b opsBudgetOf) says() string {
	if b.min != "" {
		return "minAvailable: " + b.min
	}
	return "maxUnavailable: " + b.max
}

// field is where the budget is set: the custom resource's, when it says so there.
func (l *opsLinter) budgetAt(b opsBudgetOf) (o *opsObj, field string) {
	sub := "maxUnavailable"
	if b.min != "" {
		sub = "minAvailable"
	}
	if f := b.part.Budget; f != "" && l.eng != "cnpg" {
		if !strings.HasSuffix(f, "minAvailable") {
			f += "." + sub
		}
		if l.o.Get(f) != nil {
			return l.o, f
		}
	}
	return b.o, "spec." + sub
}

// byDesign: CloudNativePG writes its budgets itself. The primary's never lets it be evicted: the operator moves
// the primary away first when a node is drained. The replicas' allows one, and none while a replica is missing.
func (l *opsLinter) byDesign(b opsBudgetOf) bool {
	return l.eng == "cnpg" && l.parts[0].Size > 1 && (strings.HasSuffix(b.o.Metadata.Name, "-primary") || b.pods < l.parts[0].Size-1)
}

// shared says that a pod of the cluster is covered by both budgets.
func (l *opsLinter) shared(a, b *opsObj) bool {
	of := func(o *opsObj) *k8sSelector {
		sel := &k8sSelector{}
		m, _ := o.Get("spec.selector").(map[string]any)
		opsInto(m, sel)
		return sel
	}
	x, y := of(a), of(b)
	for i := range l.parts {
		for _, pod := range l.parts[i].Pods {
			if x.matches(pod.Metadata.Labels) && y.matches(pod.Metadata.Labels) {
				return true
			}
		}
	}
	return false
}

func lintBudgetNothing(l *opsLinter) {
	if !l.budgetsRead() {
		return
	}
	all := l.budgets()
	for i, b := range all { // Kubernetes refuses to evict a pod that two budgets cover, whatever they allow
		for _, q := range all[:i] {
			if q.part == b.part && l.shared(q.o, b.o) {
				l.addAt(opsLint{Title: "Two disruption budgets cover the " + b.part.podsWord(), Detail: "Kubernetes evicts no pod that has more than one, whatever they allow: a drain of its node waits for ever.", Field: "spec.selector", Value: q.o.Metadata.Name + " and " + b.o.Metadata.Name, Better: "one of them"}, b.o, "spec.selector", "A second budget for the same pods")
			}
		}
	}
	for _, b := range all {
		if l.byDesign(b) || b.pods == 0 || b.keeps() < b.pods {
			continue
		}
		o, f := l.budgetAt(b)
		d := fmt.Sprintf("Its %s must all stay, so no node that runs one can be drained: the drain waits for ever, and so does an upgrade of the nodes.", whyCount(b.pods, "pod", "pods"))
		if b.pods == 1 {
			d = "It covers one pod, which must stay. The node that runs it cannot be drained: the drain waits for ever."
		}
		better := "maxUnavailable: 1"
		if b.pods == 1 {
			better = "3 members with maxUnavailable: 1, or to delete the pod by hand when its node is drained"
		}
		l.addAt(opsLint{Title: "The disruption budget " + b.o.Metadata.Name + " allows nothing", Detail: d, Field: f, Value: b.says(), Better: better}, o, f, "No pod may be taken away")
	}
}

func lintBudgetEverything(l *opsLinter) {
	if l.eng == "cnpg" && l.str("spec.enablePDB") == "false" {
		l.add(opsLint{Title: "The members have no disruption budget", Detail: "A drain of several nodes can take every member at once.", Field: "spec.enablePDB", Value: "false", Better: "true, except on a test cluster of one"}, "Disruption budgets are switched off")
		return
	}
	if !l.budgetsRead() {
		return
	}
	covered := map[string]bool{}
	for _, b := range l.budgets() {
		covered[b.part.Path] = true
		if b.pods < 2 || b.keeps() > 0 {
			continue
		}
		o, f := l.budgetAt(b)
		l.addAt(opsLint{Title: "The disruption budget " + b.o.Metadata.Name + " allows everything", Detail: fmt.Sprintf("All %d pods may be taken away at once, so a drain can stop the whole part.", b.pods),
			Field: f, Value: b.says(), Better: "maxUnavailable: 1"}, o, f, "Every pod may be taken away")
	}
	for _, p := range l.data() {
		if p.Size < 2 || covered[p.Path] || len(p.Pods) < 2 {
			continue
		}
		l.add(opsLint{Title: "No disruption budget covers the " + p.podsWord(), Detail: "A drain of several nodes can take every member at once.", Field: firstNonEmpty(p.Budget, p.Path), Better: "maxUnavailable: 1"}, "No budget is there for these pods")
	}
}

// budgetsRead: whether the capture would show a budget. An old collector writes the file of a namespace
// even when it is empty.
func (l *opsLinter) budgetsRead() bool {
	if len(l.c.Kind("PodDisruptionBudget")) > 0 {
		return true
	}
	for f := range l.c.Files {
		if strings.HasPrefix(f, l.cl.NS+"/poddisruptionbudgets") {
			return true
		}
	}
	l.skip("The capture has no disruption budgets.")
	return false
}

// opsInto reads a value of an object into a type of its own.
func opsInto(v any, to any) bool {
	if m, ok := v.(map[string]any); !ok || m == nil {
		return false
	}
	b, err := json.Marshal(v)
	return err == nil && json.Unmarshal(b, to) == nil
}
