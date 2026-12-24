package main

// opsummary_logs.go — the bridge from a cluster-dump to Log Summary.
//
// A pt-k8s-debug-collector archive is, in large part, a log bundle wearing a
// different hat. It carries every pod's log, the operator's log, each database's
// own error log, and the namespace's Kubernetes Events — and DBCanvas already has
// a classifier for every one of those:
//
//	logsummary_k8sevents.go  Kubernetes Events (a JSON List of Event objects)
//	logsummary_pxcop.go      the PXC operator's zap log,  + psmdbop / pgop / psop
//	logsummary_galera.go     a Galera member's error log
//	logsummary_postgres.go   PostgreSQL, mongo.go, valkey.go …
//
// So Operator Summary does not get a second set of log parsers. It turns the
// archive into []lsInput and calls lsBuild, which is a pure function — bytes in,
// classified events, phases and findings out — and every rule Log Summary learns
// from then on applies to a cluster-dump for free.
//
// The one conversion needed is events.yaml: lsSniffK8sEvents recognises the JSON
// form, and the collector writes YAML. sigs.k8s.io/yaml round-trips it exactly,
// which is the whole reason that dependency is already here.

import (
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"sigs.k8s.io/yaml"
)

// opLogBundleLimit is the most log text one source may hand to lsBuild. The logs of an
// archive together are held under it by the reader, which keeps both ends of the largest
// (opsLogBudget, opsarchive.go); only Kubernetes events can be larger.
const opLogBundleLimit = 64 << 20

// opLogInputs picks the log-shaped files out of an archive and labels them the way
// Log Summary expects. Engine is left empty wherever the sniffers can do better
// than a filename can: an operator log, a Galera member's log and a plain MySQL
// error log are all "logs.txt", "<container>.log" or "mysqld-error.log", and
// lsSniffEngine tells them apart by vocabulary.
func opLogInputs(f opFiles) []lsInput {
	var inputs []lsInput
	add := func(name, origin, engine string, data []byte, pod ...string) {
		if len(data) == 0 || len(data) > opLogBundleLimit {
			return
		}
		data = opsUnmarked(data) // a log of which only both ends were read
		inputs = append(inputs, lsInput{Name: name, Path: name, Origin: origin, Engine: engine, Data: data, Node: strings.Join(pod, "")})
	}

	names := make([]string, 0, len(f))
	for name := range f {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		parts := strings.Split(name, "/")
		ns := parts[0]
		base := path.Base(name)
		switch {
		// Kubernetes Events. The collector writes a v1 List as YAML; the classifier
		// reads the JSON form, and this is the only rewriting anywhere in the bridge.
		case len(parts) == 2 && base == "events.yaml":
			if isSystemNamespace(ns) {
				continue
			}
			js, err := yaml.YAMLToJSON(f[name])
			if err != nil || len(js) == 0 {
				continue
			}
			add(ns+"/events", ns, pktEngineK8sEvents, js)

		// A pod's stdout, in the older layout: the collector ran
		// `kubectl logs <pod> --namespace <ns> --all-containers` (its own
		// errors.txt records the command), so this file is EVERY container's
		// stdout concatenated, with nothing marking where one ends and the next
		// begins — --all-containers does not prefix lines.
		//
		// That matters for how it reads. lsSniffEngine classifies the file as a
		// whole, by dominant vocabulary, so a pod whose sidecars are noisier than
		// its database gets filed under the sidecar. Hence "(stdout)" rather than
		// a name that reads like the database's own log.
		case base == "logs.txt" && len(parts) == 3:
			if isSystemNamespace(ns) {
				continue
			}
			add(parts[1]+" (stdout)", ns+"/"+parts[1], "", f[name], parts[1])

		// The current layout: one file per container, so each is classified on
		// its own vocabulary and named after the container it came from.
		case opIsContainerLog(parts):
			if isSystemNamespace(ns) {
				continue
			}
			add(parts[1]+"/"+strings.TrimSuffix(base, ".log"), ns+"/"+parts[1], "", opCollectedLog(f, name), parts[1])

		// The database's own error log, which is a different document from the pod
		// stdout that wraps it. The collector copies these off the filesystem — and
		// only for the MySQL family, which is why a PXC capture carries a real
		// server log and a MongoDB or PostgreSQL one does not.
		// mysqld.post.processing.log used to be read here too. It is the one-off mysqld the
		// image's entrypoint runs before the real server starts, not a member: read as one it
		// appeared twice in "a member left the cluster cleanly", was charged with downtime,
		// and its few seconds of coverage made "these logs do not cover a common period"
		// true of every healthy capture.
		case base == "mysqld-error.log":
			if len(parts) < 3 || isSystemNamespace(ns) {
				continue
			}
			add(parts[1]+"/"+base, ns+"/"+parts[1], "", f[name])
		}
	}
	return inputs
}

// opBuildLogBundle runs the archive's logs through Log Summary's classifier. Nil
// when the archive carries nothing log-shaped, so the panel can be absent rather
// than empty.
func opBuildLogBundle(f opFiles) *lsBundle {
	inputs := opLogInputs(f)
	if len(inputs) == 0 {
		return nil
	}
	return lsBuild(inputs)
}

// opDigestLogs reduces a built bundle to what belongs on this page. The bundle
// itself can hold a hundred thousand events and has a whole page built to explore
// them; what Operator Summary owes the reader is the verdict and the handful of
// worst lines behind it.
func opDigestLogs(b *lsBundle) *opLogs {
	if b == nil {
		return nil
	}
	out := &opLogs{Sources: len(b.Sources), Events: len(b.Events)}
	for _, f := range b.Finding {
		out.Findings = append(out.Findings, opLogFinding{
			Severity: f.Sev,
			Title:    f.Title,
			Detail:   strings.TrimSpace(f.Detail + " " + f.Advice),
		})
	}
	// The worst events, newest first within a severity. lsBuild has already
	// collapsed repeats, so a line that appeared four hundred times is one event
	// carrying its own count.
	sevRank := map[string]int{"crit": 0, "critical": 0, "error": 1, "warn": 2, "warning": 2}
	rank := func(s string) int {
		if r, ok := sevRank[strings.ToLower(s)]; ok {
			return r
		}
		return 3
	}
	worst := make([]lsEvent, 0, len(b.Events))
	for _, e := range b.Events {
		if rank(e.Sev) <= 2 {
			worst = append(worst, e)
		}
	}
	sort.SliceStable(worst, func(i, j int) bool {
		if ri, rj := rank(worst[i].Sev), rank(worst[j].Sev); ri != rj {
			return ri < rj
		}
		return worst[i].TS > worst[j].TS
	})
	if len(worst) > 20 {
		worst = worst[:20]
	}
	for _, e := range worst {
		row := opLogEvent{
			Severity: e.Sev, Kind: firstNonEmpty(e.Label, e.Class),
			Message: truncate(firstNonEmpty(e.Meaning, e.Message), 300), At: e.Time,
		}
		if e.Src >= 0 && e.Src < len(b.Sources) {
			row.Source = b.Sources[e.Src].Name
			row.Node = b.Sources[e.Src].Node
		}
		out.Worst = append(out.Worst, row)
	}
	return out
}

// The creation window: how long after a cluster's custom resource was created its start-up is
// still read as start-up, and how young a whole capture has to be for a finding with no time
// of its own to be folded with it.
const (
	opCreationWindow  = 15 * time.Minute
	opCreationCapture = 30 * time.Minute
)

// opFoldCreation folds what a first start always logs into one line.
//
// A capture of a healthy cluster ten minutes old carried ten warnings, each written as an
// incident: a new cluster was bootstrapped, a member left cleanly, a full state transfer ran,
// a member was shut down with no primary component (the liveness probe, before the first
// member was up). All true, all expected, all "warning", so nothing ranked and the reader had
// to know Galera to see that nothing was wrong.
//
// It folds only when the outcome is known to be good (every custom resource ready, no
// workload short of replicas) and only the warnings that fall inside the window after the
// resource was created. Anything "bad" is left where it was, and so is anything later.
func opFoldCreation(m *opModel, b *lsBundle) {
	if m.Logs == nil || b == nil || len(m.CRs) == 0 {
		return
	}
	// When the cluster began: the resource's own creation time, or, where the collector
	// did not keep it, the bootstrap the members logged.
	began, fromLog := m.crCreated, false
	if began.IsZero() {
		for _, f := range b.Finding {
			if f.ID == "bootstrap" && f.At > 0 {
				began, fromLog = time.Unix(int64(f.At), 0), true
				break
			}
		}
	}
	if began.IsZero() {
		return
	}
	for _, cr := range m.CRs {
		if st := strings.ToLower(cr.State); st != "" && st != "ready" {
			return
		}
	}
	for _, w := range m.Workloads {
		if w.short() {
			return
		}
	}
	created := float64(began.Unix())
	edge := created + opCreationWindow.Seconds()
	young := b.Summary.LastTS > 0 && b.Summary.LastTS <= created+opCreationCapture.Seconds()
	var keep []opLogFinding
	var folded []string
	var which []lsFinding
	for i, f := range b.Finding {
		if i >= len(m.Logs.Findings) {
			break
		}
		// A finding with no time of its own is folded only when it is one of the readings a
		// start-up always produces (members not yet serving, the operator's log silent about
		// what the members did, sources that began minutes apart) and the whole capture is
		// young. Advice about configuration has no time either, and is not start-up noise.
		timeless := f.At == 0 && young && (f.ID == "unavailable" || f.ID == "disjoint" || f.ID == "pxcop-operator-silent")
		inWindow := (f.At > 0 && f.At <= edge) || timeless
		// One "bad" finding is start-up too: the first member's initialisation server is
		// stopped seconds after it bootstraps, with no primary component and nothing in
		// the operator's log, which is exactly what a liveness-probe kill looks like later
		// in a cluster's life. Within two minutes of the beginning it is the entrypoint.
		initStop := f.ID == "pxcop-probe-restart" && f.At > 0 && f.At <= created+120
		if (f.Sev == lsSevWarn && inWindow) || initStop || (f.ID == "disjoint" && timeless) {
			folded = append(folded, strings.TrimRight(f.Title, "."))
			which = append(which, f)
			continue
		}
		keep = append(keep, m.Logs.Findings[i])
	}
	if len(folded) < 2 {
		return
	}
	note := opLogFinding{
		Severity: lsSevInfo,
		Title: fmt.Sprintf("The cluster was %s at %s: %d start-up notes folded into this line",
			map[bool]string{false: "created", true: "bootstrapped"}[fromLog], began.UTC().Format("15:04 UTC"), len(folded)),
		Detail: "This is what a first start logs: a bootstrap, members joining one at a time by state transfer, probes failing until each one is up. " +
			"Every custom resource is ready and every workload has its replicas, so none of it is reported as a warning. Folded: " +
			strings.Join(folded, "; ") + ". The Log Summary timeline has each one.",
	}
	m.Logs.Findings = append([]opLogFinding{note}, keep...)
	m.Logs.Folded = len(folded)
	m.Logs.startup, m.Logs.began, m.Logs.beganByLog = which, began, fromLog
}

// opAnalyse parses an archive and registers its logs as a Log Summary bundle, so
// the full timeline is one click away.
//
// This is what makes the integration hold for an *uploaded* archive. Classification
// never depended on where the archive came from — parseOpDump runs the same
// classifiers either way — but without a registered bundle there was nothing for
// the Log Summary page to open, so a support engineer's cluster-dump from a
// customer's cluster got the digest and nothing more. Now it gets the timeline,
// the per-source ranges and the event browser, exactly like a capture taken here.
func (a *App) opAnalyse(data []byte, source, origin string, stackID int64, stack string) (*opModel, error) {
	files, err := readOpArchive(data)
	if err != nil {
		return nil, err
	}
	return a.opAnalyseFiles(files, source, origin, stackID, stack)
}

func (a *App) opAnalyseFiles(files opFiles, source, origin string, stackID int64, stack string) (*opModel, error) {
	m, err := parseOpFiles(files, source)
	if err != nil {
		return nil, err
	}
	if len(m.logInputs) == 0 {
		return m, nil
	}
	rec := lsNewBundle("Operator Summary · "+source, origin, stackID, stack, m.logInputs)
	if m.Logs == nil {
		m.Logs = &opLogs{}
	}
	m.Logs.BundleID = rec.ID
	return m, nil
}

// opPodLog is one stdout log the capture kept for a pod: one container's, or, in the
// older layout, every container's concatenated (Container empty).
type opPodLog struct {
	Container string
	Data      []byte
}

// opIsContainerLog reports whether an archive path, split on "/", is
// <namespace>/<pod>/<container>.log — the current collector's per-container log.
// Files the collector copied off a container's disk sit deeper (var/lib/mysql/…).
func opIsContainerLog(parts []string) bool {
	return len(parts) == 3 && strings.HasSuffix(parts[2], ".log") && parts[2] != ".log"
}

// opPodLogIndex finds every pod's stdout logs in a capture, whichever layout the
// collector used: <pod>/logs.txt (older, one per pod) or <pod>/<container>.log.
func opPodLogIndex(f opFiles) map[[2]string][]opPodLog {
	idx := map[[2]string][]opPodLog{}
	for name, data := range f {
		parts := strings.Split(name, "/")
		switch {
		case len(parts) == 3 && parts[2] == "logs.txt":
			k := [2]string{parts[0], parts[1]}
			idx[k] = append(idx[k], opPodLog{Data: opsUnmarked(data)})
		case opIsContainerLog(parts):
			k := [2]string{parts[0], parts[1]}
			idx[k] = append(idx[k], opPodLog{Container: strings.TrimSuffix(parts[2], ".log"), Data: opsUnmarked(data)})
		}
	}
	for _, logs := range idx {
		sort.Slice(logs, func(i, j int) bool { return logs[i].Container < logs[j].Container })
	}
	return idx
}

// opPodLogs is one pod's stdout logs in the capture.
func opPodLogs(f opFiles, ns, pod string) []opPodLog {
	if data, ok := f[ns+"/"+pod+"/logs.txt"]; ok {
		return []opPodLog{{Data: opsUnmarked(data)}}
	}
	var logs []opPodLog
	prefix := ns + "/" + pod + "/"
	for name, data := range f {
		if rest, ok := strings.CutPrefix(name, prefix); ok && !strings.Contains(rest, "/") && opIsContainerLog([]string{ns, pod, rest}) {
			logs = append(logs, opPodLog{Container: strings.TrimSuffix(rest, ".log"), Data: opsUnmarked(data)})
		}
	}
	sort.Slice(logs, func(i, j int) bool { return logs[i].Container < logs[j].Container })
	return logs
}

// opPodLogTail picks the log whose tail belongs on a pod's row: a container that is
// failing first, since that is what the row is about; then the container the pod is
// named after (pxc in cluster1-pxc-0, haproxy in cluster1-haproxy-0); then the first
// container that is not an init container; then whatever there is. Init containers'
// statuses come first and a finished one is not ready, so neither counts as failing.
func opPodLogTail(logs []opPodLog, pod string, containers []opContainer) (opPodLog, bool) {
	if len(logs) == 0 {
		return opPodLog{}, false
	}
	if len(logs) == 1 {
		return logs[0], true
	}
	byName := map[string]opPodLog{}
	for _, l := range logs {
		byName[l.Container] = l
	}
	for _, c := range containers {
		failing := c.State == "Waiting" || c.RestartCount > 0 || (c.State == "Terminated" && c.Reason != "Completed")
		if l, ok := byName[c.Name]; ok && failing {
			return l, true
		}
	}
	for _, seg := range strings.Split(pod, "-") {
		if l, ok := byName[seg]; ok {
			return l, true
		}
	}
	for _, c := range containers {
		if l, ok := byName[c.Name]; ok && c.Name != "init" && !strings.HasSuffix(c.Name, "-init") {
			return l, true
		}
	}
	return logs[0], true
}

// opOperatorLog is the operator's own log out of its pod's logs: the container named
// for the operator or its manager when the capture kept one per container, so a
// sidecar's chatter is not read as the operator's; otherwise everything there is.
func opOperatorLog(logs []opPodLog) []byte {
	var own, all []byte
	for _, l := range logs {
		all = append(all, l.Data...)
		if strings.Contains(l.Container, "operator") || l.Container == "manager" {
			own = append(own, l.Data...)
		}
	}
	if len(own) > 0 {
		return own
	}
	return all
}
