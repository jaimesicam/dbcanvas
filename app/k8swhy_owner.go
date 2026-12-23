package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// k8swhy_owner.go: what makes pods: workloads, Jobs and the operators' custom resources. Their
// reason is usually the reason of a pod below them, so each names that pod and quotes it.

type whyScale struct {
	want, ready, updated, made int
	current, update            string // a StatefulSet's revisions
}

func whyReplicas(it *k3dRawItem) whyScale {
	var spec struct{ Replicas *int }
	json.Unmarshal(it.Spec, &spec)
	var st struct {
		Replicas, ReadyReplicas, UpdatedReplicas                                            int
		DesiredNumberScheduled, CurrentNumberScheduled, NumberReady, UpdatedNumberScheduled int
		CurrentRevision, UpdateRevision                                                     string
	}
	json.Unmarshal(it.Status, &st)
	r := whyScale{want: st.Replicas, ready: st.ReadyReplicas, updated: st.UpdatedReplicas, made: st.Replicas, current: st.CurrentRevision, update: st.UpdateRevision}
	switch strings.ToLower(it.Kind) {
	case "daemonset":
		r.want, r.ready, r.updated, r.made = st.DesiredNumberScheduled, st.NumberReady, st.UpdatedNumberScheduled, st.CurrentNumberScheduled
	case "replicaset":
		r.updated = st.Replicas
	}
	if spec.Replicas != nil {
		r.want = *spec.Replicas
	}
	return r
}

// podsUnder lists the pods below an object, however many owners are in between.
func (w *k8sWhyer) podsUnder(uid string) []*whyPod {
	var out []*whyPod
	seen := map[string]bool{uid: true}
	for queue := []string{uid}; len(queue) > 0; queue = queue[1:] {
		for _, it := range w.related(queue[0], edgeOwns, "", false) {
			id := k8sUID(it)
			if seen[id] {
				continue
			}
			seen[id] = true
			if strings.EqualFold(it.Kind, "Pod") {
				out = append(out, w.podOf(it))
			} else {
				queue = append(queue, id)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return whyNameLess(out[i].name, out[j].name) })
	return out
}

// k8sWhyPodRows is how many pods below an object are read and listed one by one.
const k8sWhyPodRows = 5

// podFacts adds a row per pod with its own reason, and what would help the first of them.
func (w *k8sWhyer) podFacts(y *k8sWhy, pods []*whyPod, fixLead string) {
	same := w.sameReason(pods)
	for i, p := range pods {
		if i == k8sWhyPodRows {
			y.fact(toneWarn, "And "+whyCount(len(pods)-i, "more pod", "more pods"), whyList(whyPodNames(pods[i:]), 4), "pod status", "")
			break
		}
		up := w.why(p.uid)
		if up == nil {
			continue
		}
		tone := toneWarn
		if o := w.m.object(p.uid); o != nil && o.Tone == toneBad {
			tone = toneBad
		}
		at := p.it.Metadata.CreationTimestamp
		if c, ok := whyCondition(p.conds, "Ready"); ok {
			at = c.At
		} else if c, ok := whyCondition(p.conds, "PodScheduled"); ok {
			at = c.At
		}
		y.fact(tone, p.name, up.Lead, w.src("pod status", at), p.uid)
		if y.Log == nil {
			y.Log = up.Log
		}
		if same && i > 0 {
			continue // said once for all of them
		}
		for _, f := range up.Fixes {
			if len(pods) > 1 && !same {
				f = "for " + p.name + ": " + f
			}
			y.fix(fixLead, f)
			if len(pods) > 1 && !same {
				break // the first way out of each is enough here
			}
		}
		y.raw(up.Raw...)
	}
}

// sameReason says whether several pods are held back by one and the same thing.
func (w *k8sWhyer) sameReason(pods []*whyPod) bool {
	lead := ""
	for i, p := range pods {
		up := w.why(p.uid)
		if up == nil || (i > 0 && up.Lead != lead) {
			return false
		}
		lead = up.Lead
	}
	return len(pods) > 1 && lead != ""
}

func whyPodNames(pods []*whyPod) []string {
	out := make([]string, len(pods))
	for i, p := range pods {
		out[i] = p.name
	}
	return out
}

// quote finishes a sentence about an object with the reason of the pods that hold it back.
func (w *k8sWhyer) quote(start string, bad []*whyPod) string {
	switch len(bad) {
	case 0:
		return start + "."
	case 1:
		if up := w.why(bad[0].uid); up != nil && up.Lead != "" {
			return start + ". " + bad[0].name + ": " + whyTail(up.Lead) + "."
		}
	}
	if w.sameReason(bad) {
		tail := whyTail(w.why(bad[0].uid).Lead)
		if rest, ok := strings.CutPrefix(tail, "its "); ok {
			tail = "their " + rest
		}
		return start + ". " + whyList(whyPodNames(bad), 3) + ", for the same reason: " + tail + "."
	}
	return start + ". Not ready: " + whyList(whyPodNames(bad), 4) + "."
}

func (w *k8sWhyer) workload(it *k3dRawItem) *k8sWhy {
	y := &k8sWhy{}
	uid, kind, r := k8sUID(it), strings.ToLower(it.Kind), whyReplicas(it)
	src := kind + " status"
	conds := whyConditions(it)
	if r.want == 0 {
		y.Healthy = true
		y.Lead = "It is scaled to 0, so it runs no pod."
		if kind == "daemonset" {
			y.Lead = "No node matches it, so it runs no pod."
		}
		if owners := w.related(uid, edgeOwns, "Deployment", true); len(owners) > 0 {
			y.Lead = "It is an earlier version of Deployment " + owners[0].Metadata.Name + ", kept to go back to."
		}
		y.fact(toneDone, "0 pods asked for", "", kind+" spec.replicas", "")
		return y
	}
	pods := w.podsUnder(uid)
	var bad, going []*whyPod
	for _, p := range pods {
		switch {
		case p.it.Metadata.DeletionTimestamp != "":
			going = append(going, p)
			if !p.ready() {
				bad = append(bad, p)
			}
		case p.st.Phase == "Succeeded":
		case p.st.Phase == "Failed" && kind != "statefulset": // replaced already
		case !p.ready():
			bad = append(bad, p)
		}
	}
	count := fmt.Sprintf("%d of %d pods are ready", r.ready, r.want)
	if r.want == 1 {
		count = map[bool]string{true: "Its pod is ready", false: "Its pod is not ready"}[r.ready > 0]
	}
	rolling := r.updated < min(r.made, r.want) // a pod that was never made is missing, not old
	if r.update != "" && r.current != "" {
		rolling = r.update != r.current
	}
	if r.ready >= r.want && !rolling {
		y.Healthy = true
		y.Lead = map[bool]string{true: "Its pod is ready.", false: fmt.Sprintf("All %d pods are ready.", r.want)}[r.want == 1]
		y.fact(toneOK, fmt.Sprintf("%d of %d ready", r.ready, r.want), "", src, "")
		return y
	}
	tone := toneWarn
	if r.ready == 0 {
		tone = toneBad
	}
	missing := r.want - (len(pods) - len(going))
	var refused *k8sEvent
	if missing > 0 {
		sources := []*k3dRawItem{it}
		if kind == "deployment" {
			sources = append(sources, w.related(uid, edgeOwns, "ReplicaSet", false)...)
		}
		for _, s := range sources {
			for _, e := range w.eventsOf(s) {
				if e.Reason == "FailedCreate" && refused == nil {
					refused = &e
				}
				if e.Reason == "SuccessfulCreate" { // events come newest first: it has worked since
					break
				}
			}
		}
		if c, ok := whyCondition(conds, "ReplicaFailure"); ok && refused == nil && c.Status == "True" {
			refused = &k8sEvent{Reason: c.Reason, Message: c.Message, Last: c.At}
		}
	}
	stalled, _ := whyCondition(conds, "Progressing")
	isStalled := stalled.Status == "False"
	switch {
	case refused != nil:
		why, fix := whyRefusal(refused.Message)
		y.Lead = count + ". A pod could not be made, because " + why + "."
		y.raw(refused.Message)
		y.fact(toneBad, whyCount(missing, "pod is", "pods are")+" missing", whyCut(refused.Message, 240), w.eventSrc(*refused), "")
		y.fix("It would be complete if", fix)
	case r.ready >= r.want:
		y.Lead = fmt.Sprintf("A rollout is under way: %d of %d pods %s the new version.", r.updated, r.want, plural(r.updated, "has", "have"))
	case missing > 0 && len(bad) == 0 && len(going) > 0:
		y.Lead = count + ". " + whyList(whyPodNames(going), 3) + plural(len(going), " is", " are") + " going first, then a new pod is made."
	case missing > 0 && len(bad) == 0:
		y.Lead = count + ". The next pod is not made yet."
	default:
		y.Lead = w.quote(count, bad)
	}
	y.fact(tone, fmt.Sprintf("%d of %d ready", r.ready, r.want), "", src, "")
	if isStalled {
		y.Body = "The rollout has stopped making progress."
		if r.ready > 0 {
			y.Body += " The pods of the version before it still run."
		}
		y.fact(toneBad, "The rollout stopped progressing", whyCut(stalled.Message, 200), w.src("deployment condition Progressing", stalled.At), "")
		y.raw(stalled.Message)
	} else if rolling && r.updated < r.want {
		y.fact(toneWarn, fmt.Sprintf("%d of %d pods %s the new version", r.updated, r.want, plural(r.updated, "has", "have")), "Pods are replaced one after another, each when the one before it is ready", src, "")
	}
	w.podFacts(y, bad, "It would be complete if")
	if kind == "statefulset" && missing > 0 && len(bad) > 0 {
		var s struct{ PodManagementPolicy string }
		json.Unmarshal(it.Spec, &s)
		if s.PodManagementPolicy != "Parallel" {
			y.fact("", whyCount(missing, "pod is", "pods are")+" not made yet", "A StatefulSet makes the next pod when "+bad[0].name+" is ready", "statefulset spec.podManagementPolicy", "")
		}
	}
	return y
}

// whyRefusal says in words why the API server would not make a pod, and what would change that.
func whyRefusal(msg string) (why, fix string) {
	t := strings.ToLower(msg)
	switch {
	case whyHas(t, "exceeded quota"):
		return "the namespace's quota is used up", "the namespace's quota has room for it"
	case whyHas(t, "violates podsecurity"):
		return "the namespace's security rules do not allow it", "the namespace's security rules allow it, or the pod asks for less"
	case strings.Contains(t, "serviceaccount") && strings.Contains(t, "not found"):
		return "its service account does not exist", "its service account exists"
	case whyHas(t, "failed calling webhook", "failed to call webhook"):
		return "an admission webhook does not answer", "the admission webhook answers"
	case whyHas(t, "forbidden"):
		return "the cluster's rules do not allow it", "the cluster's rules allow it"
	}
	return "the API server refused it", "the API server accepts it"
}

// ---------------------------------------------------------------- jobs

func (w *k8sWhyer) job(it *k3dRawItem) *k8sWhy {
	y := &k8sWhy{}
	var spec struct {
		Completions, BackoffLimit *int
		Suspend                   bool
	}
	json.Unmarshal(it.Spec, &spec)
	var st struct {
		Active, Succeeded, Failed int
		StartTime, CompletionTime string
	}
	json.Unmarshal(it.Status, &st)
	conds := whyConditions(it)
	want, limit := 1, 6
	if spec.Completions != nil {
		want = *spec.Completions
	}
	if spec.BackoffLimit != nil {
		limit = *spec.BackoffLimit
	}
	var failed, active []*whyPod
	for _, p := range w.podsUnder(k8sUID(it)) {
		switch p.st.Phase {
		case "Failed":
			failed = append(failed, p)
		case "Succeeded":
		default:
			active = append(active, p)
		}
	}
	sort.SliceStable(failed, func(i, j int) bool { return whyTime(w.podEndedAt(failed[i])).After(whyTime(w.podEndedAt(failed[j]))) })
	tries := func() string { return whyCount(st.Failed, "try", "tries") + " failed" }
	end, isEnd := whyCondition(conds, "Failed")
	switch {
	case isEnd && end.Status == "True":
		reason := ""
		if len(failed) > 0 {
			reason = w.why(failed[0].uid).Lead
			y.Log = w.why(failed[0].uid).Log
		}
		switch end.Reason {
		case "DeadlineExceeded":
			y.Lead = "The Job failed: it ran longer than it was allowed to."
		case "PodFailurePolicy":
			y.Lead = "The Job failed at once, as its rules say for this error" + whyColon(reason) + "."
		default:
			y.Lead = "The Job gave up after " + whyCount(st.Failed, "failed try", "failed tries") + whyColon(orDefault(reason, end.Message)) + "."
		}
		y.fact(toneBad, whyWords(orDefault(end.Reason, "Failed")), whyCut(end.Message, 200)+whyLimit(end.Reason, limit), w.src("job condition Failed", end.At), "")
		y.raw(end.Message)
		w.triesFacts(y, failed)
		y.fix("A new Job would work if", w.failFix(failed))
	case st.CompletionTime != "" || st.Succeeded >= want:
		y.Lead = "The Job finished."
		y.Healthy = st.Failed == 0
		if st.Failed > 0 {
			y.Lead = "The Job finished, after " + whyCount(st.Failed, "failed try", "failed tries") + "."
		}
		d := ""
		if a, b := whyTime(st.StartTime), whyTime(st.CompletionTime); !a.IsZero() && b.After(a) {
			d = "It took " + whyDur(b.Sub(a))
		}
		y.fact(toneDone, fmt.Sprintf("%d of %d done", st.Succeeded, want), d, w.src("job status", st.CompletionTime), "")
		w.triesFacts(y, failed)
	case spec.Suspend:
		y.Lead = "The Job is suspended, so it runs no pod."
		y.fact(toneWarn, "Suspended", "", "job spec.suspend", "")
		for _, b := range append(w.related(k8sUID(it), edgeOwns, "", true), w.related(k8sUID(it), edgeMadeBy, "", false)...) {
			if db := w.backupOf(b); db != nil {
				if up := w.why(k8sUID(db)); up != nil && !up.Healthy {
					y.Body = "The operator suspends a backup while its cluster is not well, and starts it again after."
					y.fact(toneWarn, db.Metadata.Name, up.Lead, w.src(db.Kind+" status", ""), k8sUID(db))
					y.fix(fixFinish, db.Metadata.Name+" is ready again")
					break
				}
			}
		}
		y.fix(fixFinish, "it is resumed")
	case st.Active == 0 && len(active) == 0:
		y.Lead = "The Job has no pod."
		if st.Failed > 0 {
			y.Lead = tries() + ", and the next has not started yet."
		}
		y.fact(toneWarn, "No pod is running for it", "", w.src("job status, started", orDefault(st.StartTime, it.Metadata.CreationTimestamp)), "")
		for _, e := range w.eventsOf(it) {
			if e.Reason == "FailedCreate" {
				why, fix := whyRefusal(e.Message)
				y.Lead = "The Job could not make its pod, because " + why + "."
				y.fact(toneBad, "The pod was refused", whyCut(e.Message, 240), w.eventSrc(e), "")
				y.raw(e.Message)
				y.fix(fixFinish, fix)
				break
			}
		}
		w.triesFacts(y, failed)
	default:
		var bad []*whyPod
		for _, p := range active {
			if !p.ready() {
				bad = append(bad, p)
			}
		}
		y.Lead = "The Job is running."
		if st.Failed > 0 {
			y.Lead = tries() + ", and another is running."
		}
		if len(bad) > 0 {
			y.Lead = w.quote(strings.TrimSuffix(y.Lead, "."), bad[:1])
		}
		y.Healthy = st.Failed == 0 && len(bad) == 0 && len(active) > 0
		y.fact(toneWarn, whyCount(max(st.Active, len(active)), "pod", "pods")+" at work", "", w.src("job status, started", st.StartTime), "")
		w.podFacts(y, bad, fixFinish)
		w.triesFacts(y, failed)
		if y.Log == nil && len(active) > 0 {
			for _, c := range active[0].conts {
				if !c.init {
					y.Log = active[0].log(c.Name, false)
					break
				}
			}
		}
	}
	return y
}

func whyLimit(reason string, limit int) string {
	if reason == "BackoffLimitExceeded" {
		return fmt.Sprintf(". It may be tried again %s", map[bool]string{true: "never", false: whyTimes(limit)}[limit == 0])
	}
	return ""
}

func (w *k8sWhyer) triesFacts(y *k8sWhy, failed []*whyPod) {
	for i, p := range failed {
		if i == 3 {
			break
		}
		if up := w.why(p.uid); up != nil {
			y.fact(toneBad, p.name+" failed", up.Lead, w.src("pod status", w.podEndedAt(p)), p.uid)
			y.raw(up.Raw...)
		}
	}
}

func (w *k8sWhyer) failFix(failed []*whyPod) string {
	if len(failed) == 0 {
		return "what made this one fail is put right"
	}
	return "what stopped " + failed[0].name + " is put right. The end of its log says what it was"
}

func (w *k8sWhyer) cronJob(it *k3dRawItem) *k8sWhy {
	y := &k8sWhy{}
	var spec struct {
		Schedule string
		Suspend  bool
	}
	json.Unmarshal(it.Spec, &spec)
	var st struct {
		Active                               []any
		LastScheduleTime, LastSuccessfulTime string
	}
	json.Unmarshal(it.Status, &st)
	switch {
	case spec.Suspend:
		y.Lead = "It is suspended, so it starts no Job."
		y.fact(toneWarn, "Suspended", "Its schedule is "+spec.Schedule, "cronjob spec.suspend", "")
		y.fix("It would run again if", "it is resumed")
	case len(st.Active) > 0:
		y.Healthy = true
		y.Lead = "It is running " + plural(len(st.Active), "a Job", whyCount(len(st.Active), "Job", "Jobs")) + " now."
		for _, j := range w.related(k8sUID(it), edgeOwns, "Job", false) {
			if up := w.why(k8sUID(j)); up != nil && !up.Healthy {
				y.fact(toneWarn, j.Metadata.Name, up.Lead, w.src("job status", j.Metadata.CreationTimestamp), k8sUID(j))
				y.Healthy = false
			}
		}
	default:
		y.Healthy = true
		y.Lead = "It waits for its next time: " + spec.Schedule + "."
	}
	if st.LastScheduleTime != "" {
		y.fact("", "Last started", "", w.src("cronjob status", st.LastScheduleTime), "")
	}
	if st.LastSuccessfulTime != "" {
		y.fact(toneOK, "Last succeeded", "", w.src("cronjob status", st.LastSuccessfulTime), "")
	} else if st.LastScheduleTime != "" {
		y.fact(toneWarn, "It has never succeeded", "", "cronjob status", "")
	}
	return y
}

// ---------------------------------------------------------------- custom resources

// whyPart is one component a custom resource counts: pxc, haproxy, a replica set.
type whyPart struct {
	name        string
	ready, size int
	status      string
	message     string
}

func (p whyPart) short() bool {
	return p.ready < p.size || k3dWordTone(p.status) == toneBad || (k3dWordTone(p.status) == toneWarn && p.size > 0)
}

// whyParts finds the counts in a status, however the operator nests them.
func whyParts(st map[string]any) []whyPart {
	var out []whyPart
	num := func(m map[string]any, keys ...string) (int, bool) {
		for _, k := range keys {
			if f, ok := m[k].(float64); ok {
				return int(f), true
			}
		}
		return 0, false
	}
	var walk func(name string, v any, depth int)
	walk = func(name string, v any, depth int) {
		if list, ok := v.([]any); ok {
			for _, x := range list {
				if m, ok := x.(map[string]any); ok {
					if n, _ := m["name"].(string); n != "" {
						walk(n, m, depth+1)
					}
				}
			}
			return
		}
		m, ok := v.(map[string]any)
		if !ok || depth > 3 {
			return
		}
		if size, ok := num(m, "size", "replicas", "instances"); ok && depth > 0 {
			ready, _ := num(m, "ready", "readyReplicas", "readyInstances")
			_, s := whyState(m)
			msg, _ := m["message"].(string)
			out = append(out, whyPart{name, ready, size, s, msg})
			return
		}
		for _, k := range whySortedKeys(m) {
			if k == "conditions" || k == "members" {
				continue
			}
			walk(k, m[k], depth+1)
		}
	}
	walk("", st, 0)
	if size, ok := num(st, "instances"); ok { // CloudNativePG counts at the top
		ready, _ := num(st, "readyInstances")
		out = append(out, whyPart{name: "instances", ready: ready, size: size})
	}
	return out
}

// whyMessages are the words a status has for what went wrong.
func whyMessages(st map[string]any) []string {
	var out []string
	for _, k := range []string{"error", "message", "messages", "stateDescription", "stateDesc", "phaseReason", "reason", "comment"} {
		switch v := st[k].(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				out = append(out, v)
			}
		case []any:
			for _, x := range v {
				if s, ok := x.(string); ok && s != "" {
					out = append(out, s)
				}
			}
		}
	}
	return out
}

func whyState(st map[string]any) (key, word string) {
	for _, k := range []string{"state", "status", "phase"} {
		if s, ok := st[k].(string); ok && s != "" {
			return k, s
		}
	}
	return "", ""
}

// statusWritten is when a status was last written and by whom, from the managed fields.
func whyStatusWritten(it *k3dRawItem) (at, by string) {
	for _, mf := range whyManagedFields(it) {
		if mf.Subresource == "status" && whyTime(mf.Time).After(whyTime(at)) {
			at, by = mf.Time, mf.Manager
		}
	}
	return at, by
}

// specWritten is when anything but the status was last written.
func whySpecWritten(it *k3dRawItem) string {
	at := ""
	for _, mf := range whyManagedFields(it) {
		if mf.Subresource != "status" && whyTime(mf.Time).After(whyTime(at)) {
			at = mf.Time
		}
	}
	return at
}

// whyConcerns picks the conditions that say something is wrong now. The Percona operators for PXC
// and MongoDB keep the list as a history: "error: True" stays after "ready: True" came, so a
// condition counts only while no state was entered after it.
func whyConcerns(conds []whyCond) (bad []whyCond, readySays bool) {
	var newest time.Time
	for _, c := range conds {
		if k3dWordTone(c.Type) != "" && c.Status == "True" && whyTime(c.At).After(newest) {
			newest = whyTime(c.At)
		}
	}
	for _, c := range conds {
		lt := strings.ToLower(c.Type)
		if c.Status == "True" && lt == "ready" {
			readySays = true
		}
		failing := (c.Status == "True" && whyHas(lt, "error", "fail", "degraded")) || strings.EqualFold(c.Status, "error")
		if failing && k3dWordTone(c.Type) != "" && newest.After(whyTime(c.At)) {
			continue
		}
		about := whyHas(lt, "ready", "available", "healthy", "progressing", "archiving") || (whyHas(lt, "resizing") && c.Reason == "Forbidden") ||
			(lt == "lastbackupsucceeded" && c.Reason == "LastBackupFailed")
		if failing || (c.Status == "False" && about) {
			bad = append(bad, c)
		}
	}
	return bad, readySays
}

// custom reads a custom resource, and any other kind without a rule of its own.
func (w *k8sWhyer) custom(it *k3dRawItem) *k8sWhy {
	y := &k8sWhy{}
	uid, kind := k8sUID(it), it.Kind
	job := strings.HasSuffix(kind, "Backup") || strings.HasSuffix(kind, "Restore")
	var st map[string]any
	json.Unmarshal(it.Status, &st)
	card := w.m.object(uid)
	tone := toneOK
	if card != nil {
		tone = card.Tone
	}
	amber := tone == toneWarn || tone == toneBad
	key, word := whyState(st)
	if job && (len(st) == 0 || word == "") {
		return w.backupWaits(y, it)
	}
	if len(st) == 0 {
		if k3dStatelessKinds[strings.ToLower(kind)] || !amber {
			y.Healthy = true
			y.Lead = "Nothing to explain: " + whyArticle(kind) + " " + kind + " has no state of its own."
			if used := w.related(uid, edgeUses, "", true); len(used) > 0 {
				y.fact("", "Used by "+whyList(whyNames(used), 5), "", "the objects that name it", k8sUID(used[0]))
			}
			return y
		}
		y.Lead = "Its operator has not written anything about it yet."
		if !w.operatorDown(y, it) {
			y.fact(toneWarn, "It has no status", "", w.src(kind+", made", it.Metadata.CreationTimestamp), "")
			y.fix("It would move on if", "its operator is running and watches namespace "+orDefault(it.Metadata.Namespace, "of the cluster"))
		}
		return y
	}
	parts, conds := whyParts(st), whyConditions(it)
	var short []whyPart
	for _, p := range parts {
		if p.short() {
			short = append(short, p)
		}
	}
	at, by := whyStatusWritten(it)
	src := w.src(kind+" status", at)
	observed, _ := st["observedGeneration"].(float64)
	behind := observed > 0 && int64(observed) < it.Metadata.Generation
	msgs := whyMessages(st)
	y.raw(msgs...)
	unhappy, readySays := whyConcerns(conds)

	wordTone := k3dWordTone(word)
	settled := wordTone == toneOK || wordTone == toneDone
	switch {
	case word == "": // Crunchy's object has no word: its counts are all it says
		settled = readySays || len(parts) > 0 || !amber
	case key == "phase" && strings.Contains(word, " "): // CloudNativePG says what it is doing
		settled = strings.Contains(strings.ToLower(word), "healthy")
	case wordTone == "":
		settled = readySays || !amber
	}
	// The pods and workloads below it that are not ready, less those that run to an end.
	var bad []*whyPod
	below := 0
	if !job {
		for _, p := range w.podsUnder(uid) {
			if p.st.Phase == "Succeeded" || p.st.Phase == "Failed" || p.owner() == "Job" {
				continue
			}
			below++
			if !p.ready() || p.it.Metadata.DeletionTimestamp != "" {
				bad = append(bad, p)
			}
		}
	}
	resize := ""
	if !job {
		resize = w.resizeRefused(y, it)
	}

	if settled && len(short) == 0 && !behind && (len(unhappy) == 0 || job) && len(bad) == 0 && resize == "" {
		y.Healthy = true
		y.Lead = "It is " + whyTail(word) + "."
		switch {
		case word == "" && len(parts) > 0:
			y.Lead = "All its parts are ready."
		case word == "":
			y.Lead = "It reports nothing wrong."
		case job:
			y.Lead = map[bool]string{true: "The restore finished.", false: "The backup finished."}[strings.HasSuffix(kind, "Restore")]
		case key == "phase" && strings.Contains(word, " "):
			y.Lead = strings.TrimSuffix(word, ".") + "."
		}
		for _, p := range parts {
			y.fact(toneOK, fmt.Sprintf("%s: %d of %d ready", p.name, p.ready, p.size), "", src, "")
		}
		if amber {
			w.whyAmber(y, conds, kind)
		}
		w.writtenFact(y, it, at, by, observed)
		return y
	}
	if job {
		return w.backup(y, it, st, word, wordTone, msgs, src)
	}

	down := w.operatorDown(y, it)
	start := "It is " + whyTail(orDefault(word, "not ready"))
	if strings.Contains(word, " ") {
		start = strings.TrimSuffix(word, ".")
	}
	if wordTone == toneBad && len(msgs) > 0 {
		start = "It reports an error"
		msgs[0] = strings.TrimPrefix(msgs[0], "Error: ")
	}
	paused := whyPaused(it) && wordTone != toneBad
	saysWell := settled && len(short) == 0
	switch {
	case down:
	case paused:
		y.Lead = "It is paused on purpose, so its database pods are stopped."
		y.fact(toneWarn, "Paused in its settings", "", kind+" spec", "")
		y.fix("It would run again if", "the pause is taken out of its settings")
		if r := w.restoreOf(it); r != nil {
			y.Lead = "It is paused for the restore " + r.Metadata.Name + ", so its database pods are stopped."
			y.fact(toneWarn, "Restore "+r.Metadata.Name, "The operator starts the cluster again when it is done", r.Kind+" status", k8sUID(r))
			y.Fixes = []string{"the restore ends"}
		}
	case len(msgs) > 0 && (wordTone == toneBad || (!settled && len(short) == 0)):
		y.Lead = start + ": " + whyTail(whyCut(msgs[0], 180)) + "."
	case len(short) > 0:
		var ps []string
		for _, p := range short {
			ps = append(ps, whyPartText(p))
		}
		y.Lead = w.quote(start+": "+whyList(ps, 3), whyBadOf(w, bad))
	case saysWell && len(bad) > 0:
		// The operator has not noticed yet, or does not look at this.
		says := "It still says " + orDefault(word, "that all is ready")
		y.Lead = w.quote(fmt.Sprintf("%s, but %d of its %d pods %s not", says, len(bad), below, plural(len(bad), "is", "are")), bad)
		y.Body = "Its status is what the operator wrote last; the pods and their nodes know better."
	case len(unhappy) > 0:
		y.Lead = whyTail(orDefault(unhappy[0].Message, whyWords(unhappy[0].Type)+" is "+strings.ToLower(unhappy[0].Status)))
		if saysWell {
			y.Lead = "It is " + whyTail(orDefault(word, "ready")) + ", with a problem: " + whyCut(y.Lead, 180) + "."
		} else {
			y.Lead = start + ": " + whyCut(y.Lead, 180) + "."
		}
	case behind:
		y.Lead = "Its operator has not taken in the last change to its settings yet."
	case saysWell && resize != "":
		y.Lead = resize
	case len(bad) == 0 && below > 0 && !settled:
		w.allReadyBut(y, it, word, below)
	default:
		y.Lead = w.quote(start, whyBadOf(w, bad))
	}
	for _, p := range short {
		d := p.message
		if p.status != "" {
			d = strings.TrimSpace("It is " + p.status + ". " + d)
		}
		y.fact(toneWarn, fmt.Sprintf("%s: %d of %d ready", p.name, p.ready, p.size), whyCut(d, 200), src, w.partUID(uid, it.Metadata.Name, p.name))
		y.raw(p.message)
	}
	for _, m := range msgs {
		said := false
		for _, p := range short { // PXC repeats what it says of a component for the whole
			said = said || (p.message != "" && strings.Contains(m, p.message))
		}
		if !said {
			y.fact(toneWarn, "It says", whyCut(m, 240), src, "")
		}
	}
	for _, c := range unhappy {
		if d := orDefault(c.Message, whyWords(c.Reason)); d != whyWords(c.Type) || len(short)+len(bad) == 0 {
			y.fact(toneWarn, whyWords(c.Type)+": "+strings.ToLower(c.Status), whyCut(d, 240), w.src(kind+" condition "+c.Type, c.At), "")
			y.raw(c.Message)
		}
	}
	w.podFacts(y, bad, fixReady)
	w.writtenFact(y, it, at, by, observed)
	return y
}

// whyAmber names the line of the status that colours the card of an object that is well: a feature
// that is switched off reads "False" like a fault does.
func (w *k8sWhyer) whyAmber(y *k8sWhy, conds []whyCond, kind string) {
	for _, c := range conds {
		if c.Status != "False" {
			continue
		}
		y.Body = "The card is amber for one line of its status: " + whyWords(c.Type) + " is false" + whyColon(c.Message) + "."
		y.fact("", whyWords(c.Type)+": false", whyCut(orDefault(c.Message, whyWords(c.Reason)), 200), w.src(kind+" condition "+c.Type, c.At), "")
		return
	}
}

// allReadyBut reads a resource that is not settled though every pod below it is ready.
func (w *k8sWhyer) allReadyBut(y *k8sWhy, it *k3dRawItem, word string, below int) {
	y.Lead = "It says " + orDefault(word, "nothing") + ", though all its pods are ready."
	if below > 1 {
		y.Lead = "It says " + orDefault(word, "nothing") + ", though all its " + fmt.Sprint(below) + " pods are ready."
	}
	y.Body = "Its status does not say what it waits for. The operator's log does."
	at := w.allReadySince(it)
	y.fact(toneWarn, fmt.Sprintf("All %d pods are ready", below), "So it waits for something that is not a pod", w.src("pod status, the last one", at), "")
	left := w.leftClaims(it)
	if len(left) > 0 {
		y.fact("", whyCount(len(left), "claim is", "claims are")+" left of members that were removed", whyList(whyNames(left), 4), "claims", k8sUID(left[0]))
	}
	if k8sGroupOf(it) == "psmdb.percona.com" {
		y.fact("", "A known cause with this operator", "The backup agents of removed members stay listed in admin.pbmAgents, and the operator waits for them. Its log then repeats \"Agent is not OK\"", "DBCanvas", "")
		if len(left) > 0 {
			y.fix(fixReady, "the removed members are taken out of admin.pbmAgents")
		}
	}
	y.fix(fixReady, "what the operator's log repeats is put right")
	for _, op := range w.related(k8sUID(it), edgeManages, "Deployment", true) {
		for _, p := range w.podsUnder(k8sUID(op)) {
			if p.ready() && len(p.conts) > 0 {
				y.Log = p.log(p.conts[len(p.conts)-1].Name, false)
				return
			}
		}
	}
}

// allReadySince is when the last pod below an object became ready.
func (w *k8sWhyer) allReadySince(it *k3dRawItem) string {
	at := ""
	for _, p := range w.podsUnder(k8sUID(it)) {
		if c, ok := whyCondition(p.conds, "Ready"); ok && p.owner() != "Job" && whyTime(c.At).After(whyTime(at)) {
			at = c.At
		}
	}
	return at
}

// leftClaims are the claims a StatefulSet below the object made for pods it no longer has.
func (w *k8sWhyer) leftClaims(it *k3dRawItem) []*k3dRawItem {
	var out []*k3dRawItem
	for _, set := range w.related(k8sUID(it), edgeOwns, "StatefulSet", false) {
		for _, c := range w.related(k8sUID(set), edgeOwns, "PersistentVolumeClaim", false) {
			if n, ok := whyOrdinal(c.Metadata.Name); ok && n >= whyReplicas(set).want {
				out = append(out, c)
			}
		}
	}
	return out
}

// whySizes finds the volume sizes a custom resource asks for: the component's name (as the pods
// carry it, "" when they carry none) and the quantity.
func whySizes(spec map[string]any) map[string]string {
	out := map[string]string{}
	str := func(m map[string]any, path ...string) string {
		for i, k := range path {
			if i == len(path)-1 {
				s, _ := m[k].(string)
				return s
			}
			m, _ = m[k].(map[string]any)
		}
		return ""
	}
	one := func(name string, m map[string]any) {
		for _, path := range [][]string{{"volumeSpec", "persistentVolumeClaim", "resources", "requests", "storage"},
			{"dataVolumeClaimSpec", "resources", "requests", "storage"}} {
			if q := str(m, path...); q != "" {
				out[name] = q
			}
		}
	}
	for _, k := range []string{"pxc", "proxysql", "mysql"} {
		if m, ok := spec[k].(map[string]any); ok {
			one(k, m)
		}
	}
	for _, k := range []string{"replsets", "instances"} {
		list, _ := spec[k].([]any)
		for _, x := range list {
			if m, ok := x.(map[string]any); ok {
				name, _ := m["name"].(string)
				one(name, m)
			}
		}
	}
	if q := str(spec, "storage", "size"); q != "" { // CloudNativePG: a claim has its pod's name
		out[""] = q
	}
	return out
}

// k8sResizeWait is how long after a change of the settings a claim may still have its old size.
const k8sResizeWait = 2 * time.Minute

// resizeRefused compares the volume size a cluster asks for with what its claims ask for. Most
// operators say nothing when the storage cannot grow a volume.
func (w *k8sWhyer) resizeRefused(y *k8sWhy, it *k3dRawItem) string {
	var spec map[string]any
	json.Unmarshal(it.Spec, &spec)
	sizes := whySizes(spec)
	if len(sizes) == 0 {
		return ""
	}
	if d, ok := w.since(whySpecWritten(it)); ok && d < k8sResizeWait {
		return ""
	}
	for _, p := range w.podsUnder(k8sUID(it)) {
		for _, c := range w.related(p.uid, edgeMounts, "PersistentVolumeClaim", false) {
			var s struct {
				StorageClassName string
				Resources        struct{ Requests map[string]string }
			}
			json.Unmarshal(c.Spec, &s)
			have := s.Resources.Requests["storage"]
			for _, comp := range whySortedKeys(sizes) {
				data := strings.HasPrefix(c.Metadata.Name, "datadir-") || strings.HasPrefix(c.Metadata.Name, "mongod-data-") ||
					strings.HasPrefix(c.Metadata.Name, "proxydata-") || strings.HasSuffix(c.Metadata.Name, "-pgdata") || c.Metadata.Name == p.name
				if !data || (comp != "" && !strings.HasPrefix(p.name, it.Metadata.Name+"-"+comp+"-")) {
					continue
				}
				if comp == "" && c.Metadata.Name != p.name {
					continue
				}
				if want := sizes[comp]; whyQty("storage", want) > whyQty("storage", have) {
					why := ""
					for _, cl := range w.m.ofKind("StorageClass") {
						var sc struct{ AllowVolumeExpansion bool }
						json.Unmarshal(cl.Raw, &sc)
						if cl.Metadata.Name == s.StorageClassName && !sc.AllowVolumeExpansion {
							why = ": storage class " + s.StorageClassName + " cannot grow a volume"
							y.fact(toneWarn, "Storage class "+s.StorageClassName+" cannot grow a volume", "Its allowVolumeExpansion is not set, so the API server refuses a larger claim", "StorageClass "+s.StorageClassName, k8sUID(cl))
							y.fix("It would have the larger volume if", "the data moves to a storage class that can grow volumes")
						}
					}
					y.fact(toneWarn, "Claim "+c.Metadata.Name+" still asks for "+have, "The settings ask for "+want, "claim spec.resources", k8sUID(c))
					if why == "" {
						y.fix("It would have the larger volume if", "the operator raises the claims. Its log says why it does not")
					}
					return "It is asked for volumes of " + want + ", but they stay at " + have + why + "."
				}
			}
		}
	}
	return ""
}

// backupOf is the database cluster a backup or restore is for.
func (w *k8sWhyer) backupOf(it *k3dRawItem) *k3dRawItem {
	if k := it.Kind; !strings.HasSuffix(k, "Backup") && !strings.HasSuffix(k, "Restore") {
		return nil
	}
	var s struct {
		PxcCluster, ClusterName, PgCluster string
		Cluster                            struct{ Name string }
	}
	json.Unmarshal(it.Spec, &s)
	name := s.PxcCluster + s.ClusterName + s.PgCluster + s.Cluster.Name
	if name == "" {
		return nil
	}
	g := k8sGroupOf(it)
	for i := range w.m.Items {
		x := &w.m.Items[i]
		if x.Metadata.Name == name && x.Metadata.Namespace == it.Metadata.Namespace && k8sGroupOf(x) == g &&
			!strings.HasSuffix(x.Kind, "Backup") && !strings.HasSuffix(x.Kind, "Restore") {
			return x
		}
	}
	return nil
}

// restoreOf is a restore of the cluster that has not ended.
func (w *k8sWhyer) restoreOf(it *k3dRawItem) *k3dRawItem {
	for i := range w.m.Items {
		x := &w.m.Items[i]
		if strings.HasSuffix(x.Kind, "Restore") && x.Metadata.Namespace == it.Metadata.Namespace && w.backupOf(x) == it {
			var st map[string]any
			json.Unmarshal(x.Status, &st)
			_, word := whyState(st)
			if t := k3dWordTone(word); t != toneBad && t != toneDone && !strings.EqualFold(word, "succeeded") && !strings.EqualFold(word, "ready") {
				return x
			}
		}
	}
	return nil
}

// backupWaits reads a backup or restore without a state: the operator has not begun, and says why
// only in its log.
func (w *k8sWhyer) backupWaits(y *k8sWhy, it *k3dRawItem) *k8sWhy {
	what := "backup"
	if strings.HasSuffix(it.Kind, "Restore") {
		what = "restore"
	}
	src := w.src(it.Kind+", made", it.Metadata.CreationTimestamp)
	y.Lead = "The " + what + " has not started."
	y.fact(toneWarn, "It has no state yet", "The operator writes one when it begins", src, "")
	if w.operatorDown(y, it) {
		return y
	}
	db := w.backupOf(it)
	if db == nil {
		y.fix("It would start if", "its operator takes it up. The operator's log says why it does not")
		return y
	}
	up := w.why(k8sUID(db))
	if up == nil || up.Healthy {
		y.fix("It would start if", "its operator takes it up. The operator's log says why it does not")
		return y
	}
	y.Lead = "The " + what + " waits: its cluster " + db.Metadata.Name + " is not ready."
	y.Body = "An operator starts a " + what + " only on a cluster that is well."
	y.fact(toneWarn, db.Metadata.Name, up.Lead, db.Kind+" status", k8sUID(db))
	y.fix("It would start if", db.Metadata.Name+" is ready")
	return y
}

func whyArticle(noun string) string {
	if noun != "" && strings.Contains("AEIOaeio", noun[:1]) {
		return "an"
	}
	return "a"
}

func whyPartText(p whyPart) string {
	if p.ready >= p.size {
		return p.name + " is " + p.status
	}
	return fmt.Sprintf("%s has %d of %d ready", p.name, p.ready, p.size)
}

// whyBadOf leaves out the quote when several pods are named by their component anyway.
func whyBadOf(w *k8sWhyer, bad []*whyPod) []*whyPod {
	if len(bad) > 1 && !w.sameReason(bad) {
		return bad[:1]
	}
	return bad
}

func whyPaused(it *k3dRawItem) bool {
	var s struct{ Pause, Paused, Shutdown bool }
	json.Unmarshal(it.Spec, &s)
	return s.Pause || s.Paused || s.Shutdown
}

// partUID is the workload behind a component: "<resource>-<component>".
func (w *k8sWhyer) partUID(uid, name, part string) string {
	for _, it := range w.related(uid, edgeOwns, "", false) {
		if whyReplicas(it).want > 0 && it.Metadata.Name == name+"-"+part {
			return k8sUID(it)
		}
	}
	return ""
}

// operatorDown says that nobody looks after the object: then nothing else explains it.
func (w *k8sWhyer) operatorDown(y *k8sWhy, it *k3dRawItem) bool {
	for _, op := range w.related(k8sUID(it), edgeManages, "", true) {
		r := whyReplicas(op)
		if r.ready > 0 {
			continue
		}
		name := op.Metadata.Name
		y.Lead = "Nobody looks after it: its operator " + name + " is not running."
		y.fact(toneBad, name+" has no ready pod", "Until it runs, no change to this object is carried out and its status stays as it was", "deployment status", k8sUID(op))
		if r.want == 0 {
			y.fix(fixReady, "the operator "+name+" is scaled up from 0")
		} else if up := w.why(k8sUID(op)); up != nil {
			y.Body = name + ": " + whyTail(up.Lead) + "."
			y.fix(fixReady, "the operator "+name+" runs again")
			y.raw(up.Raw...)
		}
		return true
	}
	return false
}

// writtenFact says how old the status is and whether it is about the settings of now.
func (w *k8sWhyer) writtenFact(y *k8sWhy, it *k3dRawItem, at, by string, observed float64) {
	gen := it.Metadata.Generation
	detail, tone := "", ""
	if observed > 0 && gen > 0 {
		detail = fmt.Sprintf("It has seen change %d of %d to the settings", int64(observed), gen)
		if int64(observed) >= gen {
			detail = "It has seen the last change to the settings"
		} else {
			tone = toneWarn
		}
	}
	if at == "" {
		if detail != "" {
			y.fact(tone, "The status and the settings", detail, it.Kind+" status.observedGeneration", "")
		}
		return
	}
	y.fact(tone, "Status last written "+w.ago(at), detail, "managed fields, "+orDefault(by, "the operator"), "")
	if tone == toneWarn {
		if s := whySpecWritten(it); s != "" {
			y.fact(toneWarn, "The settings were changed after that", "", w.src("managed fields", s), "")
		}
		y.fix(fixReady, "its operator takes in the last change")
	}
}

// backup reads a backup or restore that has not finished well.
func (w *k8sWhyer) backup(y *k8sWhy, it *k3dRawItem, st map[string]any, word, wordTone string, msgs []string, src string) *k8sWhy {
	what := "backup"
	if strings.HasSuffix(it.Kind, "Restore") {
		what = "restore"
	}
	uid := k8sUID(it)
	jobs := append(w.related(uid, edgeOwns, "Job", false), w.related(uid, edgeMadeBy, "Job", true)...)
	var jobLead string
	seen := map[string]bool{}
	for _, j := range jobs {
		id := k8sUID(j)
		up := w.why(id)
		if seen[id] || up == nil {
			continue
		}
		seen[id] = true
		tone := toneWarn
		if up.Healthy {
			tone = toneDone
		} else if jobLead == "" {
			jobLead, y.Log = up.Lead, up.Log
			y.raw(up.Raw...)
		}
		y.fact(tone, "Job "+j.Metadata.Name, up.Lead, w.src("job, made", j.Metadata.CreationTimestamp), id)
	}
	said := ""
	if len(msgs) > 0 {
		said = msgs[0]
	}
	if wordTone == toneBad {
		y.Lead = "The " + what + " failed" + whyColon(orDefault(whyCut(said, 180), jobLead)) + "."
		y.fix("A new "+what+" would work if", "what stopped this one is put right")
	} else {
		y.Lead = "The " + what + " is " + whyTail(orDefault(word, "not started")) + whyColon(orDefault(whyCut(said, 180), jobLead)) + "."
		if whyTail(jobLead) == "the Job is running" {
			y.Lead = "The " + what + " is " + whyTail(orDefault(word, "running")) + "."
		}
		y.fix(fixFinish, "its Job runs to the end")
	}
	tone := toneWarn
	if wordTone == toneBad {
		tone = toneBad
	}
	for _, m := range msgs {
		y.fact(tone, "It says", whyCut(m, 240), src, "")
	}
	if len(msgs) == 0 {
		y.fact(tone, "State: "+orDefault(word, "none yet"), "", src, "")
	}
	w.operatorDown(y, it)
	return y
}
