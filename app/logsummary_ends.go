package main

// logsummary_ends.go — a process that ended and left no record of ending.
//
// A SIGKILL, the OOM killer and a power cut all write nothing: mysqld gets no chance to
// say it is stopping. What they leave is the next start-up, which is a first record with
// no `Shutdown complete` before it. A clean stop always writes one, so its absence in a log
// that does show the previous run is evidence, and the only evidence a log can hold.
//
// Live, 2026-12-10: ps-repl-3 was killed at 16:03:13 and started by systemd at 16:03:24.
// Its lane read RUNNING until the start-up and the verdict named neither the kill nor the
// restart (C27).
//
// What it cannot say is WHEN the process ended. Between the last record and the start-up
// the server may have been busy or idle, and a quiet MySQL writes nothing for hours. So
// the event sits just before the start-up, not at the last record, and says so: charging
// the whole gap as "down" would invent hours of downtime on a server that was healthy.

import "strings"

const lsLabelEndedSilently = "Ended without a shutdown record"

// lsAddUnrecordedEnds inserts one event before every start-up that follows a run with no
// shutdown record. Events are in file order and this keeps them so.
//
// "Before the start-up" means before the whole start-up block, not before its "starting as
// process" line: 8.4 writes "MySQL Server - start." and the deprecation warnings first, and
// the time quoted as the last record of the previous run must not be one of those.
func lsAddUnrecordedEnds(src *lsSource, events []lsEvent) []lsEvent {
	var out []lsEvent
	seen := false    // any record of an earlier run in this file
	ended := false   // that run wrote Shutdown complete
	asked := false   // a shutdown was requested during that run
	crashed := false // that run recorded its own crash, so its end is in the log
	for _, e := range events {
		switch {
		case e.Label == "Shutdown complete":
			ended = true
		case e.Label == "Shutdown requested":
			asked = true
		case lsRecordedCrash(e):
			crashed = true
		case strings.HasPrefix(e.Label, "Server starting"):
			if seen && !ended && !crashed && e.TS > 0 {
				// The start-up preamble: everything written in the few seconds before
				// "starting as process" belongs to this start (8.4's "MySQL Server -
				// start.", the settings it complains about, PXC's --wsrep-recover block).
				at := len(out)
				for at > 0 && out[at-1].TS > 0 && e.TS-out[at-1].TS < lsPreamble {
					at--
				}
				first := e
				if at < len(out) {
					first = out[at]
				}
				lastTS := 0.0
				if at > 0 {
					lastTS = out[at-1].TS
					if out[at-1].EndTS > lastTS {
						lastTS = out[at-1].EndTS
					}
				}
				ev := lsEvent{
					Src: e.Src, TS: first.TS - 0.001, Approx: true, Line: first.Line, Time: first.Time,
					Level: "Note", Class: lsClassCrash, Sev: lsSevBad,
					Label: lsLabelEndedSilently, State: lsStateDown,
					Detail:  "the previous run's last record was at " + lsClock(lastTS) + "; it was killed or lost power after that, and nothing says exactly when",
					Message: "mysqld started again at " + lsClock(first.TS) + " with no shutdown record before it",
					Meaning: "A clean stop always writes `Shutdown complete`. The previous process was killed (SIGKILL, the OOM killer) or lost power: none of them can write anything. A quiet server writes nothing for hours, so the log cannot say when it ended, only that its last record before this start-up was at " + lsClock(lastTS) + ".",
				}
				if asked {
					// It was told to stop and never said it had. That is a stop that did not
					// finish (killed after the grace period, say), not a crash out of the
					// blue, and a shutdown that was asked for is not "stopped abnormally".
					ev.Class, ev.Sev = lsClassShutdown, lsSevWarn
					ev.Label = "Shutdown did not finish"
					ev.Message = "mysqld was asked to stop and started again with no `Shutdown complete` in between"
					ev.Meaning = "A shutdown was requested and never completed: the process was killed while stopping (a container's grace period, a service timeout) or the host went down. Its last record before the restart was at " + lsClock(lastTS) + "."
				}
				out = append(out[:at], append([]lsEvent{ev}, out[at:]...)...)
			}
			ended = false
			asked = false
			crashed = false
		}
		// Only what shows an earlier RUN counts. The records before a first start-up on a
		// new data directory are the initialisation (a temporary password, its own
		// "starting as process"), and reading them as a run that died reported every
		// bootstrap as a crash.
		switch {
		case strings.HasPrefix(e.Label, "Server starting"), strings.HasPrefix(e.Label, "Server ready"):
			seen = true
		case e.Class == lsClassState, e.Class == lsClassMember, e.Class == lsClassReplica,
			e.Class == lsClassConflict, e.Class == lsClassCrash, e.Class == lsClassShutdown:
			seen = true
		}
		out = append(out, e)
	}
	return out
}

// lsPreamble is how long before "starting as process" a record still belongs to that start.
const lsPreamble = 5.0
