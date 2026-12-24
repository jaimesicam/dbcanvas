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
	"math"
	"regexp"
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
			"kubectl get events -o json --field-selector involvedObject.name={node}   # \"Killing\" when Kubernetes stopped the pod; paste the JSON back"},
	},
	"Shutdown complete": {Alts: []string{"nothing else: only a stop that finished writes this"}},
	"Shut down cleanly": {Alts: []string{"nothing else: only a stop that finished writes this"}},
	"Stopped cleanly":   {Alts: []string{"nothing else: only a stop that finished writes this"}},
	lsLabelEndedSilently: {
		Alts: []string{"SIGKILL (`kill -9`, a container runtime, a chaos tool)", "the kernel's OOM killer", "the host or container losing power", "a crash so abrupt the crash handler wrote nothing (rare)"},
		Settle: []string{"dmesg --time-format iso | grep -i -E 'killed process|out of memory'   # the OOM killer names the process",
			"journalctl -o short-iso --utc --since \"{since}\" --until \"{until}\" -u '{unit}'   # \"code=killed, status=9/KILL\" when systemd saw it",
			"last -x | head   # a reboot or shutdown of the host",
			"kubectl get events -o json --field-selector involvedObject.name={node}   # on Kubernetes: Killing (a probe, a deletion) or OOMKilled; paste the JSON back"},
	},
	"Shutdown did not finish": {
		Alts: []string{"killed when a stop timeout ran out (systemd `TimeoutStopSec`, a pod's `terminationGracePeriodSeconds`)", "the host went down during the stop"},
		Settle: []string{"journalctl -o short-iso --utc --since \"{since}\" --until \"{until}\" -u '{unit}'   # \"State 'stop-sigterm' timed out. Killing.\"",
			"kubectl get events -o json --field-selector involvedObject.name={node}"},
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
		Settle: []string{"mysql -e 'SHOW REPLICA STATUS\\G'   # Replica_IO_Running / Replica_SQL_Running now; paste it back", "the general log or audit log around {since}, if enabled"},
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
	lsLabelLongWait: {
		Alts: []string{"storage that stopped answering: a failing or detached device, a frozen or full file system, a stalled network volume", "a host with no CPU or memory left for mysqld (swapping, a stopped virtual machine)", "one very long operation holding the latch", "an InnoDB bug: threads holding each other's latches"},
		Settle: []string{"journalctl -k -o short-iso --utc --since \"{since}\" --until \"{until}\"   # I/O errors, \"blocked for more than\", a stalled device or a remounted file system",
			"iostat -x 5 3   # while it lasts: a device at 100 %util with nothing completed; for the past, the disk graphs in PMM",
			"gdb -p $(pidof mysqld) -batch -ex 'thread apply all bt'   # while it lasts: what the thread holding the latch is doing (it pauses mysqld)"},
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

// lsHintsMore are the PostgreSQL, MongoDB and Valkey records, kept apart from the MySQL
// ones above only for reading.
var lsHintsMore = map[string]lsHint{
	// PostgreSQL and Patroni
	"The WAL stream broke": {
		Alts:   []string{"the primary was stopped or killed", "the network between them failed", "wal_sender_timeout / wal_receiver_timeout ran out on a stalled link"},
		Settle: []string{"the primary's own log for the same minute: a shutdown, nothing (killed), or records continuing (network)", "SELECT * FROM pg_stat_replication;   # on the primary, now"},
	},
	"The primary ended the stream": {
		Alts:   []string{"the primary was shutting down (a clean stop ends every stream)", "the primary was demoted in a switchover", "the walsender was terminated (pg_terminate_backend)"},
		Settle: []string{"the primary's log around {since}: a shutdown request or a demotion"},
	},
	"The replication slot is missing": {
		Alts:   []string{"a failover to a member that did not have the slot (Patroni recreates permanent slots a little later)", "the slot was dropped by hand", "max_slot_wal_keep_size invalidated it"},
		Settle: []string{"SELECT slot_name, active, wal_status FROM pg_replication_slots;   # on the primary"},
	},
	"Cannot reach the primary": {
		Alts:   []string{"the primary is down or restarting", "the network or DNS between them", "pg_hba.conf or a password refuses the replication user"},
		Settle: []string{"the primary's own log for the same minute", "psql \"host=<primary> user=<replication user> replication=1\" -c 'IDENTIFY_SYSTEM'   # from this node"},
	},
	"Promoted — new timeline": {
		Alts:   []string{"a Patroni or repmgr failover or switchover", "`pg_ctl promote` or `SELECT pg_promote()` by a person", "a promote trigger file"},
		Settle: []string{"patronictl history   # when Patroni manages it", "journalctl -o short-iso --utc --since \"{since}\" --until \"{until}\" -u 'patroni*'"},
	},
	"Patroni: cannot reach the DCS": {
		Alts:   []string{"etcd (or Consul, ZooKeeper) down or without quorum", "the network between this node and the DCS", "the DCS overloaded: slow disk under etcd"},
		Settle: []string{"etcdctl endpoint health --cluster", "journalctl -o short-iso --utc --since \"{since}\" --until \"{until}\" -u 'etcd*'"},
	},
	"systemd: the process was KILLED (SIGKILL)": {
		Alts:   []string{"a stop that ran past TimeoutStopSec (systemd says \"State 'stop-sigterm' timed out\" first)", "`systemctl kill -s KILL`"},
		Settle: []string{"journalctl -o short-iso --utc --since \"{since}\" --until \"{until}\" -u '{unit}'   # the lines just before it"},
	},
	"systemd: the server was KILLED (SIGKILL)": {
		Alts:   []string{"a stop that ran past TimeoutStopSec (systemd says \"State 'stop-sigterm' timed out\" first)", "`systemctl kill -s KILL`"},
		Settle: []string{"journalctl -o short-iso --utc --since \"{since}\" --until \"{until}\" -u '{unit}'   # the lines just before it"},
	},
	// MongoDB
	"Election started": {
		Alts:   []string{"the primary became unreachable: stopped, killed, frozen or cut off", "a step-up request: rs.stepDown() on the primary, or a higher-priority member catching up", "a priority takeover"},
		Settle: []string{"the old primary's own log for the same minute: a shutdown, nothing (killed), or records continuing (network)", "rs.status()   # electionCandidateMetrics on the new primary"},
	},
	"Stepped down from PRIMARY": {
		Alts:   []string{"a shutdown (\"Stepping down for shutdown\" comes first)", "rs.stepDown() or a priority takeover", "it lost the majority: the others could not see it"},
		Settle: []string{"the records just before it on this node", "rs.status()   # on the new primary"},
	},
	"Entered ROLLBACK": {
		Alts:   []string{"nothing else: this member was primary, took writes that never reached a majority, lost the primary role and is undoing them"},
		Settle: []string{"ls <dbPath>/rollback/   # the documents that were reverted, as BSON", "bsondump <file>   # to read them"},
	},
	"Rollback started": {
		Alts:   []string{"nothing else: writes acknowledged by a former primary alone are being undone"},
		Settle: []string{"ls <dbPath>/rollback/"},
	},
	"Initial sync required": {
		Alts:   []string{"a new member, or one whose data was wiped", "a member that fell off the oplog (too stale to catch up)"},
		Settle: []string{"rs.printReplicationInfo()   # the oplog window on the sync source", "db.getSiblingDB('local').oplog.rs.stats().maxSize"},
	},
	"No usable sync source": {
		Alts:   []string{"every other member is down or unreachable", "this member is too stale to sync from any of them", "the others are behind it"},
		Settle: []string{"rs.status()   # each member's state and optime, from any member that answers"},
	},
	// Valkey
	"A node was declared FAILED (quorum reached)": {
		Alts:   []string{"the node was stopped, killed or crashed", "it was frozen (SIGSTOP, a long fork or swap)", "the network cut it off while it kept running"},
		Settle: []string{"the node's own log for the same minute: a shutdown, nothing (killed), a gap (frozen) or records continuing (network)", "valkey-cli cluster nodes"},
	},
	"Cluster state FAIL — the cluster stopped serving": {
		Alts:   []string{"a primary failed and no replica could replace it", "this node is on the minority side of a partition", "a slot range has no owner (cluster-require-full-coverage yes)"},
		Settle: []string{"valkey-cli cluster info", "valkey-cli cluster nodes   # fail, fail? and the slot owners"},
	},
	"Full resync — the whole dataset is being copied": {
		Alts:   []string{"a new or restarted replica with no usable backlog", "a disconnection longer than repl-backlog-size covers", "a failover the replica could not follow with a partial resync"},
		Settle: []string{"valkey-cli info replication   # master_repl_offset, repl_backlog_size, the replication IDs"},
	},
	"Demoted — reconfigured as a replica of the node that replaced it": {
		Alts:   []string{"a failover replaced it while it was unreachable: frozen, partitioned or restarting", "a manual failover or SENTINEL FAILOVER"},
		Settle: []string{"the Sentinels' or the other nodes' logs for the same minute: +sdown, +odown, +switch-master"},
	},
	"Background save FAILED": {
		Alts:   []string{"the disk is full or read-only", "fork failed for want of memory (vm.overcommit_memory)", "the directory is not writable"},
		Settle: []string{"df -h; valkey-cli config get dir", "valkey-cli info persistence   # rdb_last_bgsave_status", "dmesg --time-format iso | grep -i -E 'fork|out of memory'"},
	},
	"In the minority side of a partition": {
		Alts:   []string{"a network partition", "most other primaries down"},
		Settle: []string{"valkey-cli cluster nodes   # from a node on each side"},
	},
}

// lsHintPatterns cover labels that carry a name: one hint for every peer and replica set.
var lsHintPatterns = []struct {
	re   *regexp.Regexp
	hint lsHint
}{
	{regexp.MustCompile(`^Peer .+ went DOWN$`), lsHint{
		Alts:   []string{"the peer was stopped, killed or crashed", "the network between them failed while both stayed up", "the peer was frozen"},
		Settle: []string{"the peer's own log for the same minute: a shutdown, nothing (killed), a gap (frozen) or records continuing (network)"},
	}},
	{regexp.MustCompile(`^\S+ has no primary$`), lsHint{
		Alts:   []string{"the primary went away and an election is running", "no majority of the members can see each other: no primary can be elected"},
		Settle: []string{"rs.status()   # from each member that answers"},
	}},
}

// lsHintFor is the hint for a label: by name, then by pattern.
func lsHintFor(label string) (lsHint, bool) {
	if strings.HasPrefix(label, "Server crashed — ") {
		label = "Server crashed" // whatever the signal
	}
	if h, ok := lsHints[label]; ok {
		return h, true
	}
	if h, ok := lsHintsMore[label]; ok {
		return h, true
	}
	for _, p := range lsHintPatterns {
		if p.re.MatchString(label) {
			return p.hint, true
		}
	}
	return lsHint{}, false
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
		h, ok := lsHintFor(e.Label)
		if !ok || e.hang {
			continue // InnoDB's own end of a hung server says why; the long waits carry the hints
		}
		e.Alternatives = h.Alts
		at := e.TS
		if e.Label == lsLabelLongWait {
			// What held the first wait up happened when it began, minutes before its report.
			e.Settle = lsFillSettleWindow(h.Settle, at-360, lsEndOf(*e)+60, lsNode(b, e.Src), lsSrcEngine(b, e.Src))
			continue
		}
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
					return lsIsCleanEnd(o.Label) || lsIsStart(o.Label) || o.Label == lsLabelEndedSilently || o.Label == "Shutdown did not finish" || lsRecordedCrash(o)
				})
				switch {
				case end == nil:
					e.Reading = how + " Nothing later in this log says whether it finished."
				case lsIsCleanEnd(end.Label):
					e.Reading = how + fmt.Sprintf(" It finished cleanly %s later.", lsDur(end.TS-e.TS))
				case lsRecordedCrash(*end):
					e.Reading = how + fmt.Sprintf(" It never finished: the server crashed at %s.", lsClock(end.TS))
				default:
					e.Reading = how + fmt.Sprintf(" It never finished: the next record is a start-up at %s with no shutdown record before it, so the process was killed while stopping.", lsClock(end.TS))
				}
			case lsIsCleanEnd(e.Label) && prev(func(o lsEvent) bool { return o.Sev == lsSevBad && e.TS-o.TS < 5 && e.TS >= o.TS }) != nil:
				e.Reading = "The start-up aborted and the process shut itself down: see the error just before."
			case lsIsCleanEnd(e.Label):
				start := next(func(o lsEvent) bool { return lsIsStart(o.Label) })
				if start != nil {
					e.Reading = fmt.Sprintf("A clean stop. The server was started again %s later, at %s.", lsDur(start.TS-e.TS), lsClock(start.TS))
				} else {
					e.Reading = "A clean stop, and the last thing this log says about this server."
				}
			case lsIsStart(e.Label):
				before := prev(func(o lsEvent) bool {
					return lsIsCleanEnd(o.Label) || o.Label == lsLabelEndedSilently || o.Label == "Shutdown did not finish" || lsIsStart(o.Label) || lsRecordedCrash(o)
				})
				switch {
				case before == nil:
					e.Reading = "The first start-up in this log; whatever ran before it is not here."
				case lsIsCleanEnd(before.Label):
					e.Reading = fmt.Sprintf("A start after a clean stop at %s (%s down).", lsClock(before.TS), lsDur(e.TS-before.TS))
				case before.hang:
					e.Reading = fmt.Sprintf("A start after InnoDB ended the hung server itself at %s (%s down).", lsClock(before.TS), lsDur(e.TS-before.TS))
				case lsRecordedCrash(*before):
					e.Reading = fmt.Sprintf("A start after the crash at %s (%s down).", lsClock(before.TS), lsDur(e.TS-before.TS))
				case before.Label == lsLabelEndedSilently:
					e.Reading = "A start after a run that ended with no shutdown record: the previous process was killed or lost power."
				case before.Label == "Shutdown did not finish":
					e.Reading = "A start after a stop that never finished."
				default:
					e.Reading = "A start-up following another start-up: the earlier one did not get as far as serving, or wrote nothing more."
				}
			case e.Label == lsLabelEndedSilently:
				e.Reading = "Absent record: a clean stop always writes one, and there is none between the previous run's last record and this start-up."
			default:
				lsCrossReading(b, e)
			}
		}
	}
}

// lsNear is the first event in [from, to] that pred accepts, across every source.
func lsNear(b *lsBundle, from, to float64, pred func(lsEvent) bool) *lsEvent {
	var best *lsEvent
	for i := range b.Events {
		o := &b.Events[i]
		if o.TS >= from && o.TS <= to && pred(*o) && (best == nil || o.TS < best.TS) {
			best = o
		}
	}
	return best
}

// lsCrossReading reads the PostgreSQL, MongoDB and Valkey records whose meaning is on another
// node: why a stream ended is in the primary's log, who won an election in whoever saw it.
func lsCrossReading(b *lsBundle, e *lsEvent) {
	other := func(o lsEvent) bool { return o.Src != e.Src }
	switch {
	case e.Label == "Election started":
		won := func(o lsEvent) bool {
			return o.Label == "Became PRIMARY" || o.Label == "Election succeeded — assuming primary" ||
				(strings.Contains(o.Label, " changed primary to ") && !strings.HasSuffix(o.Label, " Unknown"))
		}
		w := lsNear(b, e.TS, e.TS+60, won)
		switch {
		case w == nil:
			e.Reading = "No new primary is recorded within a minute of it in these logs."
		case strings.Contains(w.Label, " changed primary to "):
			who := strings.SplitN(w.Label, " changed primary to ", 2)[1]
			e.Reading = fmt.Sprintf("The election ended with %s as primary %s later (as %s saw it).", who, lsDur(w.TS-e.TS), lsNode(b, w.Src))
		case w.Src == e.Src:
			e.Reading = fmt.Sprintf("This member won it %s later and became primary.", lsDur(w.TS-e.TS))
		default:
			e.Reading = fmt.Sprintf("%s won it %s later and became primary.", lsNode(b, w.Src), lsDur(w.TS-e.TS))
		}
		if down := lsNear(b, e.TS-60, e.TS, func(o lsEvent) bool { return strings.HasSuffix(o.Label, " went DOWN") }); down != nil {
			e.Reading += fmt.Sprintf(" It follows %s seeing %s go down %s before.", lsNode(b, down.Src), strings.TrimSuffix(strings.TrimPrefix(down.Label, "Peer "), " went DOWN"), lsDur(e.TS-down.TS))
		}
	case e.Label == "Stepped down from PRIMARY":
		switch {
		case lsNear(b, e.TS-30, e.TS+1, func(o lsEvent) bool { return o.Src == e.Src && o.Label == "Stepping down for shutdown" }) != nil:
			e.Reading = "It stepped down because it was being shut down."
		case lsNear(b, e.TS-30, e.TS+30, func(o lsEvent) bool { return o.Label == "Election called by a step-up request" }) != nil:
			e.Reading = "It stepped down for a step-up request: rs.stepDown(), or a member with a higher priority taking over."
		default:
			for _, f := range lsMongoFrozen(b) {
				if f.Src == e.Src && e.TS >= f.Resumed-1 && e.TS <= f.Resumed+5 {
					e.Reading = fmt.Sprintf("It had not been running: its log is silent from %s and its peers lost it at %s. Coming back at %s it found a newer primary and stepped down. Frozen (SIGSTOP, a paused VM) or cut off by the network.", lsClock(f.LastOwn), lsClock(f.Lost), lsClock(f.Resumed))
				}
			}
			if e.Reading != "" {
				break
			}
			if w := lsNear(b, e.TS-3, e.TS+3, func(o lsEvent) bool {
				return other(o) && (o.Label == "Became PRIMARY" || o.Label == "Election succeeded — assuming primary")
			}); w != nil {
				e.Reading = fmt.Sprintf("%s was elected at the same moment and it stepped down for it: a takeover, usually a member with a higher priority that has caught up, or one that could no longer see this primary.", lsNode(b, w.Src))
			} else {
				e.Reading = "It stepped down without a shutdown: it lost sight of a majority, or another member was elected with a newer term."
			}
		}
	case e.Label == "The primary ended the stream" && lsNear(b, e.TS, e.TS+3, func(o lsEvent) bool {
		return o.Src == e.Src && strings.Contains(o.Message, "new target timeline is")
	}) != nil:
		e.Reading = "A timeline switch, not a break: a standby was promoted, the old timeline ended here, and this server followed the new one straight away."
	case e.Label == "The primary ended the stream" || e.Label == "The WAL stream broke":
		var parts []string
		killed := func(o lsEvent) bool {
			return other(o) && (o.Label == lsLabelSDKill || o.Label == "systemd: the server was KILLED (SIGKILL)" || o.Label == lsLabelOOMKill)
		}
		if k := lsNear(b, e.TS-30, e.TS+5, killed); k != nil {
			parts = append(parts, fmt.Sprintf("%s's own records say it was killed (%s) at %s: the stream died with it.", lsNode(b, k.Src), strings.TrimPrefix(k.Label, "systemd: "), lsClock(k.TS)))
		} else if d := lsNear(b, e.TS-30, e.TS+5, func(o lsEvent) bool { return other(o) && o.Label == "Shutdown requested" }); d != nil {
			parts = append(parts, fmt.Sprintf("%s was asked to shut down at %s, %s before: the stream ended with it.", lsNode(b, d.Src), lsClock(d.TS), lsDur(math.Max(e.TS-d.TS, 0))))
		} else if d := lsNear(b, e.TS-30, e.TS+5, func(o lsEvent) bool { return other(o) && o.Label == "Patroni: demoting for a switchover" }); d != nil {
			parts = append(parts, fmt.Sprintf("%s was demoting itself for a switchover.", lsNode(b, d.Src)))
		} else {
			parts = append(parts, "No other log here shows the primary stopping at that moment: killed, cut off by the network, or its log is not in this bundle.")
		}
		if p := lsNear(b, e.TS, e.TS+120, func(o lsEvent) bool { return o.Label == "Promoted — new timeline" }); p != nil {
			parts = append(parts, fmt.Sprintf("%s was promoted %s later.", lsNode(b, p.Src), lsDur(p.TS-e.TS)))
		}
		e.Reading = strings.Join(parts, " ")
	case e.Label == "Promoted — new timeline":
		switch {
		case lsNear(b, e.TS-30, e.TS+30, func(o lsEvent) bool { return o.Src == e.Src && o.Label == "Patroni: promoted itself to leader" }) != nil:
			if lsNear(b, e.TS-60, e.TS, func(o lsEvent) bool { return o.Label == "Patroni: demoting for a switchover" }) != nil {
				e.Reading = "Promoted by Patroni in a switchover: the old leader handed over first."
			} else {
				e.Reading = "Promoted by Patroni: a failover, the leader key was free."
			}
		case lsNear(b, e.TS-30, e.TS, func(o lsEvent) bool { return o.Src == e.Src && o.Label == "Promotion requested" }) != nil:
			e.Reading = "Promoted on request: `pg_ctl promote`, `SELECT pg_promote()`, or a cluster manager asking for it."
		}
	case e.Label == "A node was declared FAILED (quorum reached)":
		if r := lsNear(b, e.TS, e.TS+60, func(o lsEvent) bool { return o.Label == "Election won — this node is the new primary" }); r != nil {
			e.Reading = fmt.Sprintf("%s won the election to replace it %s later.", lsNode(b, r.Src), lsDur(r.TS-e.TS))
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
	// The lines copied from another server's log were blanked before parsing; they are
	// explained as what they are.
	if src.CopiedLines > 0 {
		kept := out[:0]
		for _, n := range out {
			if n.From > src.CopiedLines || n.Label == lsLabelCopiedLog {
				kept = append(kept, n)
			}
		}
		out = kept
		for _, r := range lsSourceRecords(src.Engine, data) {
			if r.line <= src.CopiedLines {
				out = append(out, lsLineNote{From: r.line, Kind: "noise", Sev: lsSevInfo, Label: lsTruncateLabel(r.text),
					Why: "Written on " + src.CopiedFrom + ", not here: this file began as a copy of " + src.CopiedFrom + "'s log (pg_basebackup or pg_rewind copies the log directory with the data). Read on " + src.CopiedFrom + "'s lane."})
			}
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
	"mongo-election": "recorded", "mongo-chained-stall": "inferred", "vk-failover": "inferred", "vk-manual-promotion": "inferred",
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
		absent, crashed := false, false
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
			crashed = crashed || lsRecordedCrash(*e)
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
		if f.ID == "crash" && crashed && !absent {
			f.Kind = "recorded" // the server wrote its own end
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
