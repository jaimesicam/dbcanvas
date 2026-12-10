package main

// logsummary_explain.go — every line of a log explained, and every record read in context.
//
// Log Summary's events are the records the catalogue thought worth a row. A reader checking a
// verdict reads the FILE, and there most lines are not events: start-up chatter, routine Galera
// bookkeeping, a record nothing recognised. Each of those still has an answer to "what is this
// line", and giving it is what makes the page checkable rather than trusted.
//
// Three pieces:
//
//   - lsHints: per label, what else produces the same record and what would tell them apart.
//   - lsContextReadings: what a record means GIVEN its neighbours. "Received SHUTDOWN from user
//     <via user signal>" is a SIGTERM; followed by "Shutdown complete" it is a clean stop, and
//     followed by a restart with nothing in between it is a stop that never finished.
//   - lsExplainSource: one note per record of a source, events and dropped lines alike, for the
//     file view.

import (
	"fmt"
	"strings"
	"time"
)

// lsHint is what the catalogue knows beyond a record's own meaning.
type lsHint struct {
	Alts   []string // other things that write the same record
	Settle []string // what tells them apart: a command, a file, a record to look for
}

// lsHints, by label. Engine-agnostic on purpose: a label names one kind of record, whichever
// engine's catalogue produced it. The commands carry {since} and {until}, filled with the
// event's time ± a minute, and {unit}, the engine's service name pattern.
var lsHints = map[string]lsHint{
	"Shutdown requested": {
		Alts: []string{"`systemctl stop` or `systemctl restart`", "a container stop (`docker stop`, a Kubernetes pod deletion: both send SIGTERM)", "`kill <pid>`", "a SQL `SHUTDOWN` (MySQL names the account when it is that)"},
		Settle: []string{"journalctl -o short-iso --utc --since \"{since}\" --until \"{until}\" -u '{unit}'   # systemd says \"Stopping …\" when it was systemd",
			"kubectl get events --field-selector involvedObject.name={node}   # \"Killing\" when Kubernetes stopped the pod"},
	},
	"Shutdown complete": {Alts: []string{"nothing else: only a stop that finished writes this"}},
	"Shut down cleanly": {Alts: []string{"nothing else: only a stop that finished writes this"}},
	"Stopped cleanly":   {Alts: []string{"nothing else: only a stop that finished writes this"}},
	lsLabelEndedSilently: {
		Alts: []string{"SIGKILL (`kill -9`, a container runtime, a chaos tool)", "the kernel's OOM killer", "the host or container losing power", "a crash so abrupt the crash handler wrote nothing (rare)"},
		Settle: []string{"dmesg --time-format iso | grep -i -E 'killed process|out of memory'   # the OOM killer names the process",
			"journalctl -o short-iso --utc --since \"{since}\" --until \"{until}\" -u '{unit}'   # \"code=killed, status=9/KILL\" when systemd saw it",
			"last -x | head   # a reboot or shutdown of the host"},
	},
	"Shutdown did not finish": {
		Alts: []string{"killed when a stop timeout ran out (systemd `TimeoutStopSec`, a pod's `terminationGracePeriodSeconds`)", "the host went down during the stop"},
		Settle: []string{"journalctl -o short-iso --utc --since \"{since}\" --until \"{until}\" -u '{unit}'   # \"State 'stop-sigterm' timed out. Killing.\"",
			"kubectl get events --field-selector involvedObject.name={node}"},
	},
	"Previous shutdown was not clean": {
		Alts:   []string{"SIGKILL or the OOM killer", "the host losing power", "a crash (PostgreSQL logs \"terminated by signal\" for a backend; a postmaster crash may log nothing)", "the first start of a copy made from a running server (then \"starting backup recovery\" follows)"},
		Settle: []string{"dmesg --time-format iso | grep -i -E 'killed process|out of memory'", "journalctl -o short-iso --utc --since \"{since}\" --until \"{until}\" -u '{unit}'"},
	},
	"Restarted after an unclean stop": {
		Alts:   []string{"SIGKILL or the OOM killer", "a crash: look for a signal block (\"mysqld got signal\") before it", "power loss"},
		Settle: []string{"dmesg --time-format iso | grep -i -E 'killed process|out of memory'", "journalctl -o short-iso --utc --since \"{since}\" --until \"{until}\" -u '{unit}'"},
	},
	"Replication was stopped": {
		Alts:   []string{"`STOP REPLICA` (or `STOP REPLICA SQL_THREAD`) run by a person or a tool", "a backup tool pausing the applier", "a failover tool (Orchestrator, MHA) repointing the replica"},
		Settle: []string{"SHOW REPLICA STATUS\\G   # Replica_IO_Running / Replica_SQL_Running now", "the general log or audit log around {since}, if enabled"},
	},
	"Replication stopped applying an event": {
		Alts:   []string{"data drift: a write made directly on the replica", "a replica restored from an inconsistent backup", "a statement that is not deterministic under statement-based logging"},
		Settle: []string{"SHOW REPLICA STATUS\\G   # Last_SQL_Error names the table and the row", "pt-table-checksum against the source"},
	},
	"Replica cannot connect to its source": {
		Alts:   []string{"wrong credentials or a missing grant", "the source down or unreachable", "TLS required and not configured"},
		Settle: []string{"SHOW REPLICA STATUS\\G   # Last_IO_Error", "mysql -h <source> -u <repl user> -p   # from the replica"},
	},
	"Server crashed": {
		Alts:   []string{"a bug (the stack trace names the function)", "corrupted data or a bad page", "a failing disk or memory"},
		Settle: []string{"the lines just above the signal block", "dmesg --time-format iso | grep -i -E 'error|i/o'   # hardware"},
	},
	"Peer declared inactive": {
		Alts:   []string{"the peer was killed or crashed", "the network between them failed while both stayed up", "the peer was frozen (SIGSTOP, a long GC or swap storm)"},
		Settle: []string{"the peer's own log for the same minute: nothing (killed), records continuing (network), a gap then records (frozen)"},
	},
	"Not safe to bootstrap": {
		Alts:   []string{"the correct refusal: this node was not the last to leave, so it must join, not start a new cluster"},
		Settle: []string{"grastate.dat on every member: safe_to_bootstrap: 1 marks the one that may bootstrap"},
	},
	"Replica connected to its source": {
		Alts:   []string{"a restart or START REPLICA", "a silent reconnect after a network outage (nothing logged on the way down)"},
		Settle: []string{"the records before it on this node: a start-up explains it, nothing at all is the silent case"},
	},
}

// lsServiceUnit is the systemd unit pattern of an engine, for the commands above.
func lsServiceUnit(engine string) string {
	switch engine {
	case pktEnginePostgres:
		return "postgresql*"
	case pktEngineMongoDB:
		return "mongod*"
	case pktEngineValkey:
		return "valkey*"
	}
	return "mysql*"
}

// lsFillSettle puts the event's window, node and unit into a hint's commands.
func lsFillSettle(cmds []string, ts float64, node, engine string) []string {
	return lsFillSettleWindow(cmds, ts-60, ts+60, node, engine)
}

func lsFillSettleWindow(cmds []string, since, until float64, node, engine string) []string {
	if len(cmds) == 0 {
		return nil
	}
	f := func(t float64) string { return time.Unix(int64(t), 0).UTC().Format("2006-01-02 15:04:05") + " UTC" }
	out := make([]string, len(cmds))
	for i, c := range cmds {
		c = strings.ReplaceAll(c, "{since}", f(since))
		c = strings.ReplaceAll(c, "{until}", f(until))
		c = strings.ReplaceAll(c, "{node}", node)
		c = strings.ReplaceAll(c, "{unit}", lsServiceUnit(engine))
		out[i] = c
	}
	return out
}

// lsApplyHints attaches alternatives and the commands that settle them to every event whose
// label has a hint.
func lsApplyHints(b *lsBundle) {
	for i := range b.Events {
		e := &b.Events[i]
		h, ok := lsHints[e.Label]
		if !ok {
			continue
		}
		e.Alternatives = h.Alts
		at := e.TS
		if e.Label == lsLabelEndedSilently {
			// The kill happened somewhere between the previous run's last record and this
			// start-up: the host's records for that whole stretch are what settle it, so
			// the window is centred on it and runs from a minute before the last record.
			last := 0.0
			for _, o := range b.Events {
				if o.Src == e.Src && o.TS < e.TS-lsPreamble && o.TS > last {
					last = o.TS
				}
			}
			if last > 0 {
				e.Settle = lsFillSettleWindow(h.Settle, last-60, e.TS+60, lsNode(b, e.Src), lsSrcEngine(b, e.Src))
				continue
			}
		}
		e.Settle = lsFillSettle(h.Settle, at, lsNode(b, e.Src), lsSrcEngine(b, e.Src))
	}
}

func lsSrcEngine(b *lsBundle, src int) string {
	for _, s := range b.Sources {
		if s.Idx == src {
			return s.Engine
		}
	}
	return ""
}

// lsIsStart and lsIsCleanEnd name the records that open and close a run, in every engine.
func lsIsStart(label string) bool {
	switch label {
	case "Server starting", "PostgreSQL starting", "MongoDB starting", "Valkey starting":
		return true
	}
	return strings.HasPrefix(label, "Server starting")
}

func lsIsCleanEnd(label string) bool {
	switch label {
	case "Shutdown complete", "Shut down cleanly", "Stopped cleanly":
		return true
	}
	return false
}

// lsContextReadings writes Reading: what each lifecycle record means given its neighbours on the
// same node. It is the bridge between a line and an incident: the record alone says "a shutdown
// was asked for", the context says whether it finished, and how long the server was away.
func lsContextReadings(b *lsBundle) {
	bySrc := map[int][]int{}
	for i, e := range b.Events {
		bySrc[e.Src] = append(bySrc[e.Src], i)
	}
	for _, idx := range bySrc {
		for k, i := range idx {
			e := &b.Events[i]
			next := func(pred func(lsEvent) bool) *lsEvent {
				for _, j := range idx[k+1:] {
					if pred(b.Events[j]) {
						return &b.Events[j]
					}
				}
				return nil
			}
			prev := func(pred func(lsEvent) bool) *lsEvent {
				for p := k - 1; p >= 0; p-- {
					if pred(b.Events[idx[p]]) {
						return &b.Events[idx[p]]
					}
				}
				return nil
			}
			switch {
			case e.Label == "Shutdown requested":
				how := "A stop was asked for."
				msg := e.Message
				switch {
				case strings.Contains(msg, "via user signal"), strings.Contains(msg, "SIGTERM"), strings.Contains(msg, "Received shutdown signal"):
					how = "A stop by signal (SIGTERM): most likely systemd (`systemctl stop` or `restart`), a container stop or `kill`. A SQL SHUTDOWN would name the account instead."
				case strings.Contains(msg, "Received SHUTDOWN from user"):
					who := strings.TrimSpace(strings.SplitN(strings.SplitN(msg, "from user", 2)[1], ".", 2)[0])
					how = "A SQL `SHUTDOWN` run by " + who + "."
				case strings.Contains(msg, "fast shutdown"):
					how = "A fast shutdown (SIGINT): `pg_ctl stop -m fast`, or systemd's default stop for PostgreSQL. Sessions are disconnected and a checkpoint is written."
				case strings.Contains(msg, "smart shutdown"):
					how = "A smart shutdown (SIGTERM): waits for every session to end before stopping."
				}
				end := next(func(o lsEvent) bool {
					return lsIsCleanEnd(o.Label) || lsIsStart(o.Label) || o.Label == lsLabelEndedSilently || o.Label == "Shutdown did not finish"
				})
				switch {
				case end == nil:
					e.Reading = how + " Nothing later in this log says whether it finished."
				case lsIsCleanEnd(end.Label):
					e.Reading = how + fmt.Sprintf(" It finished cleanly %s later.", lsDur(end.TS-e.TS))
				default:
					e.Reading = how + fmt.Sprintf(" It never finished: the next record is a start-up at %s with no shutdown record before it, so the process was killed while stopping.", lsStamp(end.TS))
				}
			case lsIsCleanEnd(e.Label) && prev(func(o lsEvent) bool { return o.Sev == lsSevBad && e.TS-o.TS < 5 && e.TS >= o.TS }) != nil:
				e.Reading = "The start-up aborted and the process shut itself down: see the error just before."
			case lsIsCleanEnd(e.Label):
				start := next(func(o lsEvent) bool { return lsIsStart(o.Label) })
				if start != nil {
					e.Reading = fmt.Sprintf("A clean stop. The server was started again %s later, at %s.", lsDur(start.TS-e.TS), lsStamp(start.TS))
				} else {
					e.Reading = "A clean stop, and the last thing this log says about this server."
				}
			case lsIsStart(e.Label):
				before := prev(func(o lsEvent) bool {
					return lsIsCleanEnd(o.Label) || o.Label == lsLabelEndedSilently || o.Label == "Shutdown did not finish" || lsIsStart(o.Label)
				})
				switch {
				case before == nil:
					e.Reading = "The first start-up in this log; whatever ran before it is not here."
				case lsIsCleanEnd(before.Label):
					e.Reading = fmt.Sprintf("A start after a clean stop at %s (%s down).", lsStamp(before.TS), lsDur(e.TS-before.TS))
				case before.Label == lsLabelEndedSilently:
					e.Reading = "A start after a run that ended with no shutdown record: the previous process was killed or lost power."
				case before.Label == "Shutdown did not finish":
					e.Reading = "A start after a stop that never finished."
				default:
					e.Reading = "A start-up following another start-up: the earlier one did not get as far as serving, or wrote nothing more."
				}
			case e.Label == lsLabelEndedSilently:
				e.Reading = "Absent record: a clean stop always writes one, and there is none between the previous run's last record and this start-up."
			}
		}
	}
}

// ---------------------------------------------------------------- the file view

// lsLineNote explains one record of a source: a span of lines.
type lsLineNote struct {
	From    int      `json:"from"`
	To      int      `json:"to"`
	Kind    string   `json:"kind"` // event | noise | unmatched
	Ev      int      `json:"ev,omitempty"`
	Sev     string   `json:"sev,omitempty"`
	Class   string   `json:"class,omitempty"`
	Label   string   `json:"label,omitempty"`
	Meaning string   `json:"meaning,omitempty"`
	Reading string   `json:"reading,omitempty"`
	Why     string   `json:"why,omitempty"` // for noise: why it was not made an event
	Alts    []string `json:"alternatives,omitempty"`
	Settle  []string `json:"settle,omitempty"`
	Cited   []string `json:"cited,omitempty"` // ids of findings that rest on this record
	// Absent is a record that is NOT in the file but would be just before this one if the
	// obvious alternative were true: the shutdown record a clean stop writes. It is
	// drawn as a ghost above this line, and it is what findings about a kill cite.
	Absent *lsLineNote `json:"absent,omitempty"`
}

// lsRecordSpan is a record's first line, and whether the classifier kept it.
type lsRecordSpan struct {
	line int
	text string
	kept bool
}

// lsSourceRecords re-reads a source's records in the engine's own fold, to find the ones the
// classifier dropped. Engines without a local fold return nil: their events are still noted.
func lsSourceRecords(engine string, data []byte) []lsRecordSpan {
	var out []lsRecordSpan
	switch engine {
	case pktEngineMySQL:
		for _, r := range lsFoldMySQL(string(data)) {
			_, keep := lsClassifyMySQL(r)
			out = append(out, lsRecordSpan{r.Line, r.Text, keep})
		}
	case pktEnginePostgres:
		for _, r := range lsFoldPostgres(data) {
			_, keep := lsClassifyPG(r)
			out = append(out, lsRecordSpan{r.Line, r.Text, keep})
		}
	case pktEngineMongoDB:
		for _, r := range lsFoldMongo(data) {
			_, keep := lsClassifyMongo(r)
			out = append(out, lsRecordSpan{r.Line, r.Msg, keep})
		}
	case pktEngineValkey:
		recs, _ := lsFoldValkey(data)
		for _, r := range recs {
			_, keep := lsClassifyValkey(r)
			out = append(out, lsRecordSpan{r.Line, r.Text, keep})
		}
	}
	return out
}

// lsNoiseWhy names the routine pattern a dropped record matched.
func lsNoiseWhy(text string) string {
	for _, n := range lsNoise {
		if strings.Contains(text, n) {
			return "Routine: records containing \"" + strings.TrimSpace(n) + "\" are written in normal operation and say nothing about the server's health, so they are not made events."
		}
	}
	return "Not in the catalogue and below Warning: kept out of the events. If it matters, it is a candidate for a new rule."
}

// lsExplainSource notes every record of one source, in line order.
func lsExplainSource(b *lsBundle, src lsSource, data []byte) []lsLineNote {
	cited := map[int][]string{}
	for _, f := range b.Finding {
		for _, n := range f.Events {
			cited[n] = append(cited[n], f.ID)
		}
	}
	byLine := map[int]*lsEvent{}
	ghosts := map[int]*lsEvent{}
	for i := range b.Events {
		e := &b.Events[i]
		if e.Src != src.Idx {
			continue
		}
		if e.Label == lsLabelEndedSilently || e.Label == "Shutdown did not finish" {
			ghosts[e.Line] = e
			continue
		}
		if _, dup := byLine[e.Line]; !dup {
			byLine[e.Line] = e
		}
	}
	note := func(e *lsEvent, from int) lsLineNote {
		return lsLineNote{From: from, Kind: "event", Ev: e.No, Sev: e.Sev, Class: e.Class, Label: e.Label,
			Meaning: e.Meaning, Reading: e.Reading, Alts: e.Alternatives, Settle: e.Settle, Cited: cited[e.No]}
	}
	var out []lsLineNote
	recs := lsSourceRecords(src.Engine, data)
	if len(recs) == 0 {
		for _, e := range byLine {
			out = append(out, note(e, e.Line))
		}
	} else {
		var lastKept *lsEvent
		for _, r := range recs {
			if e, ok := byLine[r.line]; ok {
				out = append(out, note(e, r.line))
				lastKept = e
				continue
			}
			if r.kept {
				// Collapsed into an earlier identical record (the "×N" rows).
				n := lsLineNote{From: r.line, Kind: "event", Why: "A repeat of an earlier record; counted on that row."}
				if lastKept != nil && lastKept.Label != "" {
					n.Label, n.Sev, n.Class, n.Ev = lastKept.Label, lastKept.Sev, lastKept.Class, lastKept.No
				}
				out = append(out, n)
				continue
			}
			out = append(out, lsLineNote{From: r.line, Kind: "noise", Sev: lsSevInfo, Label: lsTruncateLabel(r.text), Why: lsNoiseWhy(r.text)})
		}
	}
	sortNotes(out)
	for i := range out {
		if g := ghosts[out[i].From]; g != nil {
			a := note(g, out[i].From)
			a.Kind = "absent"
			out[i].Absent = &a
		}
	}
	// Each note runs to the line before the next one.
	lines := strings.Count(string(data), "\n") + 1
	for i := range out {
		if i+1 < len(out) {
			out[i].To = out[i+1].From - 1
		} else {
			out[i].To = lines
		}
		if out[i].To < out[i].From {
			out[i].To = out[i].From
		}
	}
	return out
}

func sortNotes(n []lsLineNote) {
	for i := 1; i < len(n); i++ {
		for j := i; j > 0 && n[j].From < n[j-1].From; j-- {
			n[j], n[j-1] = n[j-1], n[j]
		}
	}
}

// ---------------------------------------------------------------- claim kinds

// lsFindingKind is the kind of claim each check makes, by id prefix. A check not listed makes
// a recorded claim: it reports what its records say.
var lsFindingKind = map[string]string{
	"crash": "inferred", "partition": "inferred", "unclean-restart": "inferred", "unavailable": "inferred",
	"disagreement": "recorded", "silent-reconnect": "inferred", "replication-broken": "inferred",
	"replication-stopped": "inferred", "mongo-no-primary": "inferred", "mongo-member-down": "inferred",
	"mongo-election": "recorded", "vk-failover": "inferred", "vk-manual-promotion": "inferred",
	"vk-killed": "recorded", "vk-full-resync": "inferred", "pg-no-primary": "inferred", "pg-failover": "inferred",
	"disjoint": "inferred", "healthy": "inferred", "quiet": "absent",
	"replica-lag": "note", "flow-control": "note", "mongo-lag-invisible": "note", "pg-lag-invisible": "note",
	"vk-invisible": "note", "mongo-routing-invisible": "note",
	"observed": "observed", "observed-down": "observed", "observed-problems": "observed",
	"source-empty": "absent", "source-unrecognised": "recorded",
}

// lsAnnotate gives every finding its kind, confidence, the alternatives and commands of the
// records it rests on, and the logs it names that the bundle does not hold.
func lsAnnotate(b *lsBundle, out []lsFinding) {
	ev := map[int]*lsEvent{}
	for i := range b.Events {
		ev[b.Events[i].No] = &b.Events[i]
	}
	have := map[string]bool{}
	for _, s := range b.Sources {
		have[lsMongoShortHost(lsNode(b, s.Idx))] = true
	}
	for i := range out {
		f := &out[i]
		f.Kind = "recorded"
		for p, k := range lsFindingKind {
			if f.ID == p || strings.HasPrefix(f.ID, p+"-") {
				f.Kind = k
			}
		}
		seenA, seenS, seenM := map[string]bool{}, map[string]bool{}, map[string]bool{}
		absent := false
		settled := ""
		for _, n := range f.Events {
			e := ev[n]
			if e == nil {
				continue
			}
			if e.Label == lsLabelEndedSilently {
				absent = true
				if e.Settled != "" {
					settled = e.Reading
					if e.Settled != "not-systemd" && e.Settled != "stop" {
						f.Kind = "recorded"
					}
				}
			}
			for _, a := range e.Alternatives {
				if !seenA[a] {
					seenA[a] = true
					f.Alternatives = append(f.Alternatives, a)
				}
			}
			for _, c := range e.Settle {
				if !seenS[c] {
					seenS[c] = true
					f.Settle = append(f.Settle, c)
				}
			}
			peers := append([]string{}, e.Lost...)
			if e.Peer != "" {
				peers = append(peers, e.Peer)
			}
			for _, p := range peers {
				short := lsMongoShortHost(lsName(b, p))
				if short == "" || have[short] || seenM[short] || strings.Contains(short, " ") || len(short) > 40 {
					continue
				}
				// Only names that look like a member (not a uuid fragment or a channel).
				if strings.Count(short, "-") > 4 || strings.HasPrefix(short, "channel") || strings.HasPrefix(short, "default") {
					continue
				}
				seenM[short] = true
				f.Missing = append(f.Missing, short+"'s log: this finding names it, and it is not in the bundle")
			}
		}
		if settled != "" && !strings.Contains(f.Detail, settled) {
			f.Detail += " " + settled
			f.Alternatives = nil // the host's own record decided between them
		}
		switch f.Kind {
		case "recorded":
			f.Confidence = "recorded"
		case "inferred":
			switch {
			case absent || len(f.Alternatives) > 1:
				f.Confidence = "likely"
			default:
				f.Confidence = "strong"
			}
		}
	}
}
