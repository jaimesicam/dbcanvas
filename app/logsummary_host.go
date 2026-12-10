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
	inputs = append(inputs, lsInput{Name: body.Name, Origin: "pasted", Engine: pktEngineHost, Node: body.Node,
		Data: []byte(body.Text), ReadAt: float64(time.Now().Unix())})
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
