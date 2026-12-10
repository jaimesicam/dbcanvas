package main

// logsummary_host.go — evidence pasted from the host: the service journal and the kernel log.
//
// A database's own log cannot say what killed it. The host can: systemd records a SIGKILL it
// saw and a stop that timed out, the kernel names the process its OOM killer chose. Log
// Summary's "Settle it" gives the commands; the output pasted back becomes a source of the
// bundle, tied to the node it was run on, and the reading it settles is re-read.

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	pktEngineHost   = "host"
	lsFlavourHost   = "host"
	lsLabelOOMKill  = "The kernel's OOM killer killed the database"
	lsLabelSDKill   = "systemd: the process was KILLED (SIGKILL)"
	lsLabelSDStopTO = "systemd: the stop timed out, and it was killed"
)

var (
	// journalctl -o short-iso, dmesg --time-format iso
	lsHostISO = regexp.MustCompile(`^(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:[.,]\d+)?(?:Z|[+-]\d\d:?\d\d)?)\s+(.*)$`)
	// dmesg -T
	lsHostDmesgT = regexp.MustCompile(`^\[(\w{3} \w{3} [ \d]?\d \d\d:\d\d:\d\d \d{4})\]\s+(.*)$`)
	// journalctl's default: "Dec 10 16:03:13 host proc[pid]: …"
	lsHostShort = regexp.MustCompile(`^(\w{3} [ \d]?\d \d\d:\d\d:\d\d)\s+(.*)$`)
	lsHostOOM   = regexp.MustCompile(`(?:Out of memory: )?Killed process (\d+) \(([^)]+)\)`)
	lsHostProcs = regexp.MustCompile(`mysqld|mariadbd|postgres|postmaster|mongod|valkey-server|redis-server`)
)

type lsHostRecord struct {
	Line   int
	TS     float64
	Approx bool
	Time   string
	Text   string
}

// lsFoldHost reads pasted host lines. A stamp with no zone or no year is taken as UTC in the
// given year and marked approximate: the commands Log Summary gives ask for ISO stamps.
func lsFoldHost(data string, year int) []lsHostRecord {
	var out []lsHostRecord
	for i, raw := range strings.Split(data, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		r := lsHostRecord{Line: i + 1, Text: line}
		switch {
		case lsHostISO.MatchString(line):
			m := lsHostISO.FindStringSubmatch(line)
			stamp := strings.Replace(m[1], ",", ".", 1)
			for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999-0700", "2006-01-02T15:04:05.999999999"} {
				if t, err := time.Parse(layout, stamp); err == nil {
					r.TS = float64(t.UnixNano()) / 1e9
					r.Approx = layout == "2006-01-02T15:04:05.999999999"
					break
				}
			}
			r.Text = m[2]
		case lsHostDmesgT.MatchString(line):
			m := lsHostDmesgT.FindStringSubmatch(line)
			if t, err := time.Parse("Mon Jan _2 15:04:05 2006", m[1]); err == nil {
				r.TS, r.Approx = float64(t.Unix()), true
			}
			r.Text = m[2]
		case lsHostShort.MatchString(line):
			m := lsHostShort.FindStringSubmatch(line)
			if t, err := time.Parse("Jan _2 15:04:05 2006", fmt.Sprintf("%s %d", m[1], year)); err == nil {
				r.TS, r.Approx = float64(t.Unix()), true
			}
			r.Text = m[2]
		}
		if r.TS > 0 {
			r.Time = time.Unix(int64(r.TS), 0).UTC().Format(time.RFC3339)
		}
		out = append(out, r)
	}
	return out
}

// lsClassifyHost keeps the host records that bear on a database's life.
func lsClassifyHost(r lsHostRecord) (lsEvent, bool) {
	t := r.Text
	e := lsEvent{TS: r.TS, Approx: r.Approx, Time: r.Time, Line: r.Line, Message: t, Level: "Note"}
	switch {
	case lsHostOOM.MatchString(t):
		m := lsHostOOM.FindStringSubmatch(t)
		if !lsHostProcs.MatchString(m[2]) {
			return e, false
		}
		e.Class, e.Sev, e.Label, e.State = lsClassCrash, lsSevBad, lsLabelOOMKill, lsStateDown
		e.Detail = fmt.Sprintf("%s (pid %s)", m[2], m[1])
		e.Meaning = "The kernel ran out of memory and chose this process to kill. It gets SIGKILL and writes nothing: in its own log this is a restart with no shutdown before it."
	case strings.Contains(t, "code=killed, status=9/KILL"):
		e.Class, e.Sev, e.Label, e.State = lsClassCrash, lsSevBad, lsLabelSDKill, lsStateDown
		e.Meaning = "systemd saw the service's main process end on SIGKILL that systemd did not send as part of a stop: `kill -9`, a tool, or the OOM killer (which the kernel log names)."
	case strings.Contains(t, "stop-sigterm' timed out") || strings.Contains(t, "State 'stop-sigterm' timed out"):
		e.Class, e.Sev, e.Label = lsClassShutdown, lsSevWarn, lsLabelSDStopTO
		e.Meaning = "systemd asked the service to stop, waited TimeoutStopSec, then killed it. The database log shows a shutdown that never finished."
	case strings.Contains(t, "Stopping ") && strings.HasSuffix(t, "..."):
		e.Class, e.Sev, e.Label = lsClassShutdown, lsSevInfo, "systemd: stopping the service"
		e.Meaning = "systemd began a stop (`systemctl stop` or `restart`, or a shutdown of the host). It sends SIGTERM: the database logs a shutdown requested by signal."
	case strings.Contains(t, "Scheduled restart job"):
		e.Class, e.Sev, e.Label = lsClassStartup, lsSevWarn, "systemd: restarting it after a failure"
		e.Meaning = "The unit has Restart= set and its process ended unexpectedly: systemd starts it again by itself."
	case strings.Contains(t, "Failed with result"):
		e.Class, e.Sev, e.Label = lsClassCrash, lsSevWarn, "systemd: the service failed"
		e.Meaning = "systemd recorded the service ending in failure; the result names why (signal, exit-code, timeout)."
	case strings.HasPrefix(strings.TrimSpace(lsHostAfterProc(t)), "Started "), strings.Contains(t, ": Started "):
		e.Class, e.Sev, e.Label = lsClassStartup, lsSevInfo, "systemd: started the service"
	case strings.Contains(t, ": Stopped ") || strings.Contains(t, "Deactivated successfully"):
		e.Class, e.Sev, e.Label = lsClassShutdown, lsSevInfo, "systemd: the service stopped"
	case strings.Contains(t, "Linux version ") || strings.Contains(t, "-- Boot ") || strings.Contains(t, "Reached target") && strings.Contains(t, "Shutdown"):
		e.Class, e.Sev, e.Label = lsClassStartup, lsSevWarn, "The host booted or shut down"
		e.Meaning = "The machine itself restarted: everything on it ended without writing anything."
	default:
		return e, false
	}
	return e, true
}

func lsHostAfterProc(t string) string {
	if i := strings.Index(t, "]: "); i >= 0 {
		return t[i+3:]
	}
	if i := strings.Index(t, ": "); i >= 0 {
		return t[i+2:]
	}
	return t
}

// lsSettleWithHost re-reads every silent end against the host evidence for its node. Run after
// lsContextReadings, before the findings.
func lsSettleWithHost(b *lsBundle) {
	hostOf := map[string][]int{} // node → host source indexes
	cover := map[int][2]float64{}
	for _, s := range b.Sources {
		if s.Engine == pktEngineHost {
			hostOf[lsMongoShortHost(s.Node)] = append(hostOf[lsMongoShortHost(s.Node)], s.Idx)
			cover[s.Idx] = [2]float64{s.FirstTS, s.LastTS}
		}
	}
	// Kubernetes events (`kubectl get events -o json`) are about pods: an event names its
	// pod, and the pod is the node.
	for _, s := range b.Sources {
		if s.Engine == pktEngineK8sEvents {
			hostOf["@k8s"] = append(hostOf["@k8s"], s.Idx)
		}
	}
	lsSettleWithK8s(b, hostOf["@k8s"])
	delete(hostOf, "@k8s")
	if len(hostOf) == 0 {
		return
	}
	for i := range b.Events {
		e := &b.Events[i]
		if e.Label != lsLabelEndedSilently {
			continue
		}
		hs := hostOf[lsMongoShortHost(lsNode(b, e.Src))]
		if len(hs) == 0 {
			continue
		}
		// The window: the previous run's last record to this start-up.
		lo := 0.0
		for _, o := range b.Events {
			if o.Src == e.Src && o.TS < e.TS-lsPreamble && o.TS > lo {
				lo = o.TS
			}
		}
		hi := e.TS + 2
		covered := false
		var oom, kill, stopTO, stop *lsEvent
		for _, h := range hs {
			c := cover[h]
			if c[0] <= lo+1 && c[1] >= e.TS-lsPreamble {
				covered = true
			}
			for j := range b.Events {
				o := &b.Events[j]
				if o.Src != h || o.TS < lo-1 || o.TS > hi {
					continue
				}
				switch o.Label {
				case lsLabelOOMKill:
					oom = o
				case lsLabelSDKill:
					kill = o
				case lsLabelSDStopTO:
					stopTO = o
				case "systemd: stopping the service":
					stop = o
				}
			}
		}
		switch {
		case oom != nil:
			e.Reading = fmt.Sprintf("Settled by the pasted kernel log: the OOM killer killed %s at %s.", oom.Detail, lsStamp(oom.TS))
			e.Settled = "oom"
		case stopTO != nil:
			e.Reading = fmt.Sprintf("Settled by the pasted journal: systemd stopped it, the stop timed out at %s, and systemd killed it.", lsStamp(stopTO.TS))
			e.Settled = "stop-timeout"
		case kill != nil:
			e.Reading = fmt.Sprintf("Settled by the pasted journal: systemd saw it killed by SIGKILL at %s, outside a stop (a `kill -9`, a tool, or an OOM kill the kernel log would name).", lsStamp(kill.TS))
			e.Settled = "sigkill"
		case stop != nil:
			e.Reading = fmt.Sprintf("The pasted journal shows systemd stopping it at %s, and the database never wrote that the stop finished: killed while stopping.", lsStamp(stop.TS))
			e.Settled = "stop"
		case covered:
			e.Reading = "The pasted host log covers this stretch and records no stop, no SIGKILL and no OOM kill: something outside systemd killed it (`kill -9` by a person or a tool, a container runtime), or the power went."
			e.Settled = "not-systemd"
		}
	}
}

// handleLogEvidence adds pasted host output to a bundle as a source tied to one node, and
// re-reads the bundle. The answer is the new verdict, as the bundle's own read returns it.
func (a *App) handleLogEvidence(w http.ResponseWriter, r *http.Request) {
	rec, ok := a.lsOwned(w, r)
	if !ok {
		return
	}
	var body struct {
		Node string `json:"node"`
		Name string `json:"name"`
		Text string `json:"text"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	body.Text = strings.TrimSpace(body.Text)
	if body.Text == "" || body.Node == "" {
		writeErr(w, http.StatusBadRequest, "paste the output, and say which node it came from")
		return
	}
	if len(body.Text) > 4<<20 {
		writeErr(w, http.StatusRequestEntityTooLarge, "more than 4 MiB; paste the window around the incident")
		return
	}
	if body.Name == "" {
		body.Name = body.Node + " (pasted host log)"
	}
	rec.mu.Lock()
	inputs := make([]lsInput, 0, len(rec.Sources)+1)
	next := 0
	for _, s := range rec.Sources {
		in := lsInput{Name: s.Name, Path: s.Path, Origin: s.Origin, Engine: s.Engine,
			Data: rec.raw[s.Idx], Offset: s.Offset, ReadAt: s.ReadAt, Observed: s.Observed}
		if s.Engine == pktEngineHost {
			in.Node = s.Node
		}
		inputs = append(inputs, in)
		if s.Idx >= next {
			next = s.Idx + 1
		}
	}
	now := float64(time.Now().Unix())
	switch obs, isStatus := lsReplicaStatus(body.Text, now); {
	case isStatus:
		// Not a log: what the server answers now. It is the node's observation, which the
		// replication readings already know how to use (C25).
		found := false
		for i, s := range rec.Sources {
			if s.Engine != pktEngineHost && s.Engine != pktEngineK8sEvents && lsMongoShortHost(lsOr(s.Node, s.Name)) == lsMongoShortHost(body.Node) {
				inputs[i].Observed, found = obs, true
			}
		}
		if !found {
			rec.mu.Unlock()
			writeErr(w, http.StatusBadRequest, "no log in this bundle is from "+body.Node)
			return
		}
	case lsSniffK8sEvents(body.Text):
		inputs = append(inputs, lsInput{Name: strings.Replace(body.Name, "(pasted host log)", "(pasted Kubernetes events)", 1), Origin: "pasted", Engine: pktEngineK8sEvents,
			Data: []byte(body.Text), ReadAt: now})
	default:
		inputs = append(inputs, lsInput{Name: body.Name, Origin: "pasted", Engine: pktEngineHost, Node: body.Node,
			Data: []byte(body.Text), ReadAt: now})
	}
	rec.mu.Unlock()

	b := lsBuild(inputs)
	rec.mu.Lock()
	// The raw text is kept by index, and lsBuild numbers sources in input order.
	if rec.raw == nil {
		rec.raw = map[int][]byte{}
	}
	raw := map[int][]byte{}
	for i, in := range inputs {
		raw[i] = in.Data
	}
	rec.raw = raw
	rec.bundle, rec.Sources, rec.Summary = b, b.Sources, b.Summary
	rec.notes = nil
	rec.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"bundle": rec.public(), "findings": b.Finding, "phases": b.Phases, "incidents": lsBuildIncidents(b),
	})
}

// lsSettleWithK8s reads a member's stops and silent ends against Kubernetes' own record of
// killing its container: the liveness probe, a pod deletion, or the memory limit.
func lsSettleWithK8s(b *lsBundle, srcs []int) {
	if len(srcs) == 0 {
		return
	}
	is := map[int]bool{}
	for _, s := range srcs {
		is[s] = true
	}
	find := func(node string, lo, hi float64) *lsEvent {
		var best *lsEvent
		for j := range b.Events {
			o := &b.Events[j]
			if !is[o.Src] || o.TS < lo || o.TS > hi || o.Peer == "" || lsMongoShortHost(o.Peer) != lsMongoShortHost(node) {
				continue
			}
			if o.Label == "Kubernetes killed a container" || o.Label == "A container was killed for using too much memory" {
				if best == nil || o.TS < best.TS {
					best = o
				}
			}
		}
		return best
	}
	why := func(k *lsEvent) (string, string) {
		m := k.Message + " " + k.Detail
		switch {
		case k.Label == "A container was killed for using too much memory":
			return "oom", "Kubernetes killed the container for going over its memory limit"
		case strings.Contains(strings.ToLower(m), "liveness probe"):
			return "probe", "Kubernetes killed the container because its liveness probe failed"
		}
		return "k8s-stop", "Kubernetes stopped the container (a pod deletion, a rollout or an eviction: SIGTERM, then SIGKILL after the grace period)"
	}
	for i := range b.Events {
		e := &b.Events[i]
		node := lsNode(b, e.Src)
		switch e.Label {
		case "Shutdown requested":
			if k := find(node, e.TS-30, e.TS+5); k != nil {
				kind, text := why(k)
				e.Reading = strings.TrimSpace(e.Reading + " Settled by the Kubernetes events in this bundle: " + text + fmt.Sprintf(" at %s.", lsStamp(k.TS)))
				e.Settled = kind
			}
		case "Server starting", "PostgreSQL starting", "MongoDB starting", "Valkey starting":
			if !strings.HasPrefix(e.Reading, "The first start-up") {
				continue
			}
			if k := find(node, e.TS-120, e.TS); k != nil {
				_, text := why(k)
				e.Reading = fmt.Sprintf("The first start-up in this log, %s after %s at %s. What the previous container wrote is in its own log (`kubectl logs --previous`), not here.",
					lsDur(e.TS-k.TS), strings.SplitN(text, " (", 2)[0], lsStamp(k.TS))
			}
		case lsLabelEndedSilently:
			lo := 0.0
			for _, o := range b.Events {
				if o.Src == e.Src && o.TS < e.TS-lsPreamble && o.TS > lo {
					lo = o.TS
				}
			}
			if k := find(node, lo-1, e.TS+2); k != nil {
				kind, text := why(k)
				e.Reading = "Settled by the Kubernetes events in this bundle: " + text + fmt.Sprintf(" at %s.", lsStamp(k.TS))
				e.Settled = kind
			}
		}
	}
}

// lsReplicaStatus reads pasted `SHOW REPLICA STATUS\G` (or SHOW SLAVE STATUS) output as
// what the server answered when it was run: an observation, like the one DBCanvas makes
// when it collects a log.
func lsReplicaStatus(text string, at float64) (*lsObserved, bool) {
	if !strings.Contains(text, "Replica_IO_Running:") && !strings.Contains(text, "Slave_IO_Running:") {
		return nil, false
	}
	o := &lsObserved{At: at, Role: "replica", Pasted: true}
	var cur map[string]string
	flush := func() {
		if cur == nil {
			return
		}
		get := func(keys ...string) string {
			for _, k := range keys {
				if v, ok := cur[k]; ok {
					return v
				}
			}
			return ""
		}
		io, sql := get("Replica_IO_Running", "Slave_IO_Running"), get("Replica_SQL_Running", "Slave_SQL_Running")
		c := lsObservedChannel{Name: get("Channel_Name"), Source: get("Source_Host", "Master_Host"), Running: io == "Yes" && sql == "Yes"}
		switch {
		case get("Last_SQL_Error") != "":
			c.Problem = "applier stopped: " + get("Last_SQL_Error")
		case get("Last_IO_Error") != "":
			c.Problem = "receiver: " + get("Last_IO_Error")
		case sql != "Yes":
			c.Problem = "the applier (SQL thread) is not running"
		case io != "Yes":
			c.Problem = "the receiver (I/O thread) is " + strings.ToLower(lsOr(io, "not running"))
		}
		if c.Problem != "" {
			o.Problems = append(o.Problems, lsOr(c.Name, "replication")+": "+c.Problem)
		}
		if lag := get("Seconds_Behind_Source", "Seconds_Behind_Master"); lag != "" && lag != "NULL" {
			if v, err := strconv.ParseFloat(lag, 64); err == nil && (o.LagSec == nil || v > *o.LagSec) {
				o.LagSec = &v
			}
		}
		o.Channels = append(o.Channels, c)
		cur = nil
	}
	for _, ln := range strings.Split(text, "\n") {
		t := strings.TrimSpace(ln)
		if strings.HasPrefix(t, "***") {
			flush()
			cur = map[string]string{}
			continue
		}
		k, v, ok := strings.Cut(t, ":")
		if !ok {
			continue
		}
		if cur == nil {
			cur = map[string]string{}
		}
		cur[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	flush()
	return o, len(o.Channels) > 0
}
