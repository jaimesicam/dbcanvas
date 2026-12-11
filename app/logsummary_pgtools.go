package main

// logsummary_pgtools.go — the tools around PostgreSQL whose logs say what the server's does
// not: pgBackRest (backups, WAL archiving) and PgBouncer (the pool in front of it).
//
// Measured on PostgreSQL 19 streaming replication with pgBackRest to S3 and PgBouncer in
// transaction mode (lab-pgx, 2026-12-11):
//   - pgBackRest from the primary: 3 s per full backup. Its trace in the server's log is the
//     checkpoint it asks for — the same line a manual CHECKPOINT writes — and, because the
//     server's archive_command is pgBackRest, the backup history file it archives at the end
//     ("pushed WAL file '…00000028.backup'"). That second line is what tells a backup from a
//     CHECKPOINT. A second backup started while one ran was refused ([050] lock); run on a
//     standby, or with --backup-standby, on a lab configured for the primary only, it failed
//     ([056]). Neither failure is in the server's log at all.
//   - 300 clients holding pg_sleep(20) through a pool of 20: 140 served, 160 dropped by
//     PgBouncer after query_wait_timeout (120 s). 700: 200 refused at max_client_conn (500),
//     520 dropped. PostgreSQL logged no refusal; straight at the server, 300 gave 201
//     "too many clients already".

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const (
	pktEnginePgBackRest = "pgbackrest"
	pktEnginePgBouncer  = "pgbouncer"

	lsSubsysPgBackRest = "pgbackrest"

	lsLabelPGBRBegin    = "pgBackRest backup started"
	lsLabelPGBREnd      = "pgBackRest backup finished"
	lsLabelPGBRFailed   = "pgBackRest backup failed"
	lsLabelPGBRError    = "pgBackRest error"
	lsLabelPGBRHistory  = "Backup history file archived — a backup finished"
	lsLabelPGBRArchFail = "WAL archiving failed"

	lsLabelPGBWait   = "Client dropped after waiting for a server connection"
	lsLabelPGBRefuse = "Client refused: max_client_conn reached"
)

// pgBackRest's line, in its own log and — as archive_command's output — in the server's.
var lsPGBRLine = regexp.MustCompile(`^(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d+) P\d\d +(INFO|WARN|ERROR|DETAIL|DEBUG|TRACE|ASSERT): (.*)$`)

// PgBouncer's: PostgreSQL's stamp, then a level with no colon.
var lsPGBLine = regexp.MustCompile(`^(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d+) (\S+) \[(\d+)\] (LOG|WARNING|ERROR|FATAL|NOISE|DEBUG) (.*)$`)

func lsSniffPgBackRest(data string) bool {
	n, br := 0, 0
	for _, line := range strings.SplitN(data, "\n", 400) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		n++
		if lsPGBRLine.MatchString(line) || strings.HasPrefix(line, "-------------------PROCESS START") {
			br++
		}
		// A server log whose archive_command is pgBackRest is full of these lines too; one
		// line of the server's own is enough to say whose file it is.
		if lsPGHeader.MatchString(line) {
			return false
		}
	}
	return n >= 2 && br*2 > n
}

func lsSniffPgBouncer(data string) bool {
	n, pb := 0, 0
	for _, line := range strings.SplitN(data, "\n", 80) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		n++
		if lsPGBLine.MatchString(line) {
			pb++
		}
	}
	return n >= 2 && pb*2 > n
}

// lsFoldPgTool reads either tool's lines into records; a line of neither shape goes with the
// one before.
func lsFoldPgTool(data []byte, engine string) []lsRecord {
	var out []lsRecord
	for i, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if engine == pktEnginePgBackRest {
			if m := lsPGBRLine.FindStringSubmatch(line); m != nil {
				out = append(out, lsRecord{Line: i + 1, TS: lsPGTime(m[1], ""), Time: m[1], Level: m[2], Subsys: lsSubsysPgBackRest, Text: m[3]})
				continue
			}
		} else if m := lsPGBLine.FindStringSubmatch(line); m != nil {
			out = append(out, lsRecord{Line: i + 1, TS: lsPGTime(m[1], m[2]), Time: m[1], Level: m[4], Subsys: "pgbouncer", Thread: m[3], Text: m[5]})
			continue
		}
		if len(out) > 0 {
			out[len(out)-1].Body = append(out[len(out)-1].Body, line)
		}
	}
	return out
}

var lsPGBRException = regexp.MustCompile(`\[(\d{3})\]`)

// lsClassifyPgBackRest keeps the command boundaries, the results and every error; the
// per-file DETAIL lines and each WAL segment pushed are progress.
func lsClassifyPgBackRest(r lsRecord) (lsEvent, bool) {
	e := lsEvent{TS: r.TS, Line: r.Line, Time: r.Time, Level: r.Level, Subsys: r.Subsys,
		Message: r.Text, Class: lsClassBackup, Sev: lsSevInfo}
	t := r.Text
	switch {
	case strings.HasPrefix(t, "backup command begin"):
		e.Label, e.State = lsLabelPGBRBegin, lsStateXBRunning
		if m := regexp.MustCompile(`--type=(\w+)`).FindStringSubmatch(t); m != nil {
			e.Message = "backup command begin (type " + m[1] + ")"
		} else {
			e.Message = "backup command begin"
		}
		if strings.Contains(t, "--backup-standby") {
			e.Message += ", from a standby (--backup-standby)"
		}
		e.Meaning = "pgBackRest began a backup: it asks the primary for a checkpoint, copies the files (from a standby with backup-standby), then archives the WAL that makes them consistent."
	case strings.HasPrefix(t, "backup command end: completed successfully"):
		e.Label, e.State, e.Sev = lsLabelPGBREnd, lsStateXBDone, lsSevOK
		e.Meaning = "The backup finished and is in the repository."
	case strings.HasPrefix(t, "backup command end: aborted"):
		e.Label, e.State, e.Sev = lsLabelPGBRFailed, lsStateXBFailed, lsSevWarn
		e.Meaning = "This run made no backup. The ERROR before it says why."
	case strings.HasPrefix(t, "new backup label"), strings.Contains(t, "backup size ="):
		e.Label = "pgBackRest backup details"
	case strings.Contains(t, "pushed WAL file") && strings.HasSuffix(strings.TrimSuffix(t, " to the archive"), ".backup'"):
		e.Label = lsLabelPGBRHistory
		e.Meaning = "pg_backup_stop writes a backup history file and the archiver pushes it: the backup this checkpoint began is complete on the server's side."
	case r.Level == "ERROR" || r.Level == "ASSERT":
		e.Sev, e.Label = lsSevWarn, lsLabelPGBRError
		if strings.Contains(t, "archive-push") || strings.Contains(t, "archive") && strings.Contains(t, "push") {
			e.Label, e.Sev = lsLabelPGBRArchFail, lsSevBad
		}
		e.Meaning = lsPGBRErrorMeaning(t)
	case r.Level == "WARN":
		e.Label = "pgBackRest warning"
	default:
		return lsEvent{}, false
	}
	return e, true
}

func lsPGBRErrorMeaning(t string) string {
	switch {
	case strings.Contains(t, "unable to acquire lock"):
		return "Another pgBackRest command of the same kind was already running for this stanza: only one backup at a time. This run did nothing."
	case strings.Contains(t, "unable to find primary cluster"):
		return "Run on a standby whose configuration names no primary (pg2-host…): pgBackRest has to talk to the primary to start a backup, from any host."
	case strings.Contains(t, "unable to find standby cluster"):
		return "--backup-standby was asked for and the configuration names no standby to copy from."
	}
	return "pgBackRest stopped with an error; the code in brackets is its exit status."
}

var lsPGBQuery = regexp.MustCompile(`closing because: (query_wait_timeout|client_login_timeout|server_login_retry|query_timeout|idle_transaction_timeout|client_idle_timeout)`)

// lsClassifyPgBouncer keeps the refusals and the timeouts that drop clients; connection
// accounting and the minute stats are routine.
func lsClassifyPgBouncer(r lsRecord) (lsEvent, bool) {
	e := lsEvent{TS: r.TS, Line: r.Line, Time: r.Time, Level: r.Level, Subsys: r.Subsys,
		Message: r.Text, Class: lsClassClient, Sev: lsSevInfo}
	t := r.Text
	switch {
	case strings.Contains(t, "no more connections allowed (max_client_conn)"):
		if strings.HasPrefix(t, "C-") && strings.Contains(t, "closing because") {
			return lsEvent{}, false // the same refusal, said twice
		}
		e.Sev, e.Label = lsSevBad, lsLabelPGBRefuse
		e.Message = "no more connections allowed (max_client_conn)"
		e.Meaning = "PgBouncer refused the client outright: max_client_conn clients were already connected to the pool. The database never saw it."
	case lsPGBQuery.MatchString(t) && r.Level == "LOG":
		m := lsPGBQuery.FindStringSubmatch(t)
		e.Sev, e.Label = lsSevBad, lsLabelPGBWait
		if m[1] != "query_wait_timeout" {
			e.Label = "Client dropped by PgBouncer (" + m[1] + ")"
		}
		e.Message = "closing because: " + m[1]
		if a := regexp.MustCompile(`\(age=(\d+)s\)`).FindStringSubmatch(t); a != nil {
			e.Message += " after " + a[1] + " s"
		}
		e.Meaning = "The client waited in PgBouncer's queue for a server connection longer than query_wait_timeout and was disconnected with an error. Every server connection in the pool was busy the whole time; the database itself saw nothing wrong."
	case strings.Contains(t, "process up: PgBouncer"):
		e.Class, e.Label = lsClassStartup, "PgBouncer started"
	case strings.Contains(t, "shutting down") || strings.Contains(t, "got SIGINT") || strings.Contains(t, "got SIGTERM"):
		e.Class, e.Label = lsClassShutdown, "PgBouncer stopping"
	case strings.Contains(t, "server login failed") || strings.Contains(t, "could not connect"):
		e.Class, e.Sev, e.Label = lsClassNetwork, lsSevBad, "PgBouncer could not reach the database"
	case r.Level == "ERROR" || r.Level == "FATAL" || r.Level == "WARNING" && !strings.Contains(t, "pooler error: query_wait_timeout"):
		if strings.Contains(t, "pooler error") {
			return lsEvent{}, false // the client-facing echo of a closing line kept above
		}
		e.Sev, e.Label = lsSevWarn, "PgBouncer "+strings.ToLower(r.Level)
	default:
		return lsEvent{}, false
	}
	return e, true
}

// lsFindingPgBouncer — clients the pool dropped or refused.
func lsFindingPgBouncer(b *lsBundle) []lsFinding {
	waits := lsPick(b, func(e lsEvent) bool { return e.Label == lsLabelPGBWait })
	refused := lsPick(b, func(e lsEvent) bool { return e.Label == lsLabelPGBRefuse })
	if len(waits) == 0 && len(refused) == 0 {
		return nil
	}
	count := func(ev []lsEvent) int {
		n := 0
		for _, e := range ev {
			n += lsMax(e.Repeat, 1)
		}
		return n
	}
	all := append(append([]lsEvent{}, waits...), refused...)
	first, last := all[0].TS, lsEndOf(all[0])
	for _, e := range all {
		if e.TS < first {
			first = e.TS
		}
		if lsEndOf(e) > last {
			last = lsEndOf(e)
		}
	}
	var parts []string
	if n := count(waits); n > 0 {
		wait := ""
		if m := regexp.MustCompile(`after (\d+) s`).FindStringSubmatch(waits[0].Message); m != nil {
			wait = " after " + m[1] + " s"
		}
		parts = append(parts, fmt.Sprintf("%d client(s) were dropped%s in the queue for a server connection (query_wait_timeout)", n, wait))
	}
	if n := count(refused); n > 0 {
		parts = append(parts, fmt.Sprintf("%d were refused at the door (max_client_conn)", n))
	}
	pgRefused := len(lsPick(b, func(e lsEvent) bool {
		return strings.Contains(strings.ToLower(e.Label), "connection limit") || strings.Contains(e.Message, "too many clients")
	}))
	detail := fmt.Sprintf("Between %s and %s %s. The pool's server connections were all busy for that long: in transaction mode a client holds one for its whole transaction, so a few long ones starve the rest.", lsClock(first), lsClock(last), strings.Join(parts, ", and "))
	if pgRefused == 0 {
		detail += " PostgreSQL's own log has no refusal for it: the database ran its pool's connections and nothing more."
	}
	return []lsFinding{{
		ID: "pgbouncer-clients", Sev: lsSevBad, At: first, Until: last,
		Title:   fmt.Sprintf("PgBouncer dropped or refused %d client(s)", count(all)),
		Detail:  detail,
		Advice:  "A pooler moves the queue from the database to itself; it does not make room. Measured in the lab: 300 clients each holding pg_sleep(20) straight at PostgreSQL (max_connections 100) got 201 refusals in a second; through PgBouncer with default_pool_size 20 they waited instead, 140 were served and 160 were dropped after 120 s. Size default_pool_size for the concurrency the database can carry, keep transactions short (or use session mode for the clients that need long ones), and alert on cl_waiting in SHOW POOLS.",
		Sources: lsSrcSet(all), Events: lsEventNos(all, 6),
	}}
}

// lsPGBRRun is one pgBackRest backup, from its own log.
type lsPGBRRun struct {
	src        int
	start, end float64
	ok, failed bool
	why, what  string
	cite       []lsEvent
}

func lsPGBRRuns(b *lsBundle) []lsPGBRRun {
	var runs []lsPGBRRun
	open := map[int]int{}
	for _, e := range b.Events {
		if e.Subsys != lsSubsysPgBackRest || b.Sources[e.Src].Engine != pktEnginePgBackRest {
			continue
		}
		switch e.Label {
		case lsLabelPGBRBegin:
			runs = append(runs, lsPGBRRun{src: e.Src, start: e.TS, what: strings.TrimPrefix(e.Message, "backup command begin"), cite: []lsEvent{e}})
			open[e.Src] = len(runs) - 1
		case lsLabelPGBREnd, lsLabelPGBRFailed, lsLabelPGBRError:
			i, ok := open[e.Src]
			if !ok {
				continue
			}
			r := &runs[i]
			r.cite = append(r.cite, e)
			if e.Label == lsLabelPGBRError && r.why == "" {
				r.why = e.Message
				continue
			}
			if e.Label != lsLabelPGBRError {
				r.end = e.TS
				r.ok = e.Label == lsLabelPGBREnd
				r.failed = !r.ok
				delete(open, e.Src)
			}
		}
	}
	return runs
}

// lsFindingPgBackRest — every backup pgBackRest's log records, with how it ended.
func lsFindingPgBackRest(b *lsBundle) []lsFinding {
	runs := lsPGBRRuns(b)
	if len(runs) == 0 {
		return nil
	}
	var lines []string
	var cite []lsEvent
	failed := 0
	for i, r := range runs {
		l := fmt.Sprintf("%s%s", lsClock(r.start), r.what)
		switch {
		case r.ok:
			l += fmt.Sprintf(": done in %s", lsDur(r.end-r.start))
		case r.failed:
			failed++
			why := r.why
			if m := lsPGBRException.FindStringSubmatch(why); m != nil {
				why = strings.TrimSpace(why[strings.Index(why, "]")+2:]) + " [" + m[1] + "]"
			}
			l += ": FAILED — " + why
		default:
			l += ": no end in this log"
		}
		for j := 0; j < i; j++ {
			if p := runs[j]; p.end == 0 || p.end >= r.start {
				if p.start <= r.start {
					l += " (another was running)"
					break
				}
			}
		}
		lines = append(lines, l)
		cite = append(cite, r.cite...)
	}
	sev := lsSevInfo
	title := fmt.Sprintf("pgBackRest: %d backup run(s)", len(runs))
	if failed > 0 {
		sev = lsSevWarn
		title = fmt.Sprintf("pgBackRest: %d backup run(s), %d failed", len(runs), failed)
	}
	return []lsFinding{{
		ID: "pgbackrest-backups", Sev: sev, At: runs[0].start, Until: runs[len(runs)-1].end,
		Title:   title,
		Detail:  strings.Join(lines, "; ") + ". A failed run leaves nothing in PostgreSQL's log: this file is the only record of it.",
		Advice:  "Only one backup per stanza runs at a time; a second is refused with [050], not queued. Taking backups from a standby (backup-standby=y) needs the configuration to name both the primary (pg1-host…) and the standby — on a host configured for the primary alone it fails with [056]. Either way the copy's read I/O lands on the host it copies from, and the checkpoint on the primary.",
		Sources: lsSrcSet(cite), Events: lsEventNos(cite, 8),
	}}
}

// lsFindingPGWALFull — pg_wal ran out of space: the server stops, and stays stopped.
func lsFindingPGWALFull(b *lsBundle) []lsFinding {
	full := lsPick(b, func(e lsEvent) bool {
		return b.Sources[e.Src].Engine == pktEnginePostgres && e.Label == "Out of disk space" && strings.Contains(e.Message, "pg_wal")
	})
	if len(full) == 0 {
		return nil
	}
	var out []lsFinding
	for i := 0; i < len(full); {
		f := full[i]
		j := i + 1
		// One episode until the server is ready again: the next failure after that is the
		// next filling (lab-pgx: capped slot at 08:02, uncapped at 08:03:49, back between).
		readyBetween := func(a, z float64) bool {
			return lsNear(b, a, z, func(e lsEvent) bool {
				return e.Src == f.Src && strings.Contains(e.Message, "ready to accept connections")
			}) != nil
		}
		for j < len(full) && full[j].Src == f.Src && full[j].TS-full[j-1].TS < 120 && !readyBetween(full[j-1].TS, full[j].TS) {
			j++
		}
		lastFail := full[j-1].TS
		// Back when the server says it is ready again, after the last failure.
		var back float64
		for _, e := range b.Events {
			if e.Src == f.Src && e.TS > lastFail && (strings.Contains(e.Message, "ready to accept connections") || strings.Contains(e.Message, "ready to accept read")) {
				back = e.TS
				break
			}
		}
		restarts := 0
		for _, e := range b.Events {
			if e.Src == f.Src && e.TS > f.TS && e.TS <= lastFail+1 && strings.Contains(e.Message, "shutting down due to startup process failure") {
				restarts++
			}
		}
		detail := fmt.Sprintf("%s could not write WAL at %s: the filesystem holding pg_wal was full. A server that cannot write WAL cannot do anything — it stopped (PANIC), and ", lsNode(b, f.Src), lsClock(f.TS))
		if restarts > 0 {
			detail += fmt.Sprintf("its %d restart(s) failed the same way, because crash recovery has to write WAL too", restarts)
		} else {
			detail += "it could not start again until there was space"
		}
		if back > 0 {
			detail += fmt.Sprintf("; it was back at %s, %s after the first failure.", lsClock(back), lsDur(back-f.TS))
		} else {
			detail += "; it is not back in this log."
		}
		var cause []string
		// Only what came since the server was last ready: an earlier episode's causes are
		// that episode's.
		since := f.TS - 600
		for _, e := range b.Events {
			if e.Src == f.Src && e.TS > since && e.TS < f.TS && strings.Contains(e.Message, "ready to accept connections") {
				since = e.TS
			}
		}
		if inv := lsNear(b, since, f.TS, func(e lsEvent) bool { return e.Src == f.Src && e.Label == lsLabelPGSlotInvalid }); inv != nil {
			cause = append(cause, fmt.Sprintf("a replication slot was invalidated at %s for keeping too much WAL — so a slot was holding it, and max_slot_wal_keep_size plus max_wal_size was more than the filesystem has", lsClock(inv.TS)))
		}
		if fq := lsNear(b, lsMaxF(since, f.TS-120), f.TS, func(e lsEvent) bool {
			return e.Src == f.Src && strings.Contains(e.Message, "checkpoints are occurring too frequently")
		}); fq != nil {
			cause = append(cause, "checkpoints were being forced every second by WAL volume just before")
		}
		if af := lsNear(b, since, f.TS, func(e lsEvent) bool { return e.Src == f.Src && e.Label == lsLabelPGBRArchFail }); af != nil {
			cause = append(cause, fmt.Sprintf("WAL archiving was failing (from %s), and a segment is not removed until it is archived", lsClock(af.TS)))
		}
		if len(cause) > 0 {
			detail += " In the log before it: " + strings.Join(cause, "; ") + "."
		} else {
			detail += " Nothing in the log says what was holding the WAL: an unread replication slot, a failing archive_command, wal_keep_size, or simply a write burst larger than the filesystem leave no line until this one."
		}
		cite := full[i:j]
		out = append(out, lsFinding{
			ID: "pg-wal-full", Sev: lsSevBad, At: f.TS, Until: back,
			Title:   fmt.Sprintf("pg_wal filled up: %s stopped and could not restart", lsNode(b, f.Src)),
			Detail:  detail,
			Advice:  "Never delete files from pg_wal by hand. Make room (grow the filesystem, or move other files off it), start the server, then remove what held the WAL: SELECT slot_name, active, wal_status FROM pg_replication_slots shows a slot nobody reads (drop it, or set max_slot_wal_keep_size so it is invalidated instead of filling the disk — measured in the lab: with the cap, the slot was invalidated; without it, the server stopped for 26 s until space was added); pg_stat_archiver shows a failing archiver. Keep pg_wal's filesystem larger than max_wal_size + wal_keep_size + max_slot_wal_keep_size.",
			Sources: lsSrcSet(cite), Events: lsEventNos(cite, 4),
		})
		i = j
	}
	return out
}

const lsLabelPGSlotInvalid = "A replication slot was invalidated"

var lsPGSlotName = regexp.MustCompile(`replication slot "([^"]+)"`)
var lsPGSlotBytes = regexp.MustCompile(`exceeds the limit by (\d+) bytes`)

// lsFindingPGSlotInvalidated — a slot dropped for holding too much WAL.
func lsFindingPGSlotInvalidated(b *lsBundle) []lsFinding {
	ev := lsPick(b, func(e lsEvent) bool { return e.Label == lsLabelPGSlotInvalid })
	if len(ev) == 0 {
		return nil
	}
	var parts []string
	for _, e := range ev {
		p := lsNode(b, e.Src) + " at " + lsClock(e.TS)
		if m := lsPGSlotName.FindStringSubmatch(e.Message); m != nil {
			p = fmt.Sprintf("slot %q on %s", m[1], p)
		}
		if m := lsPGSlotBytes.FindStringSubmatch(e.Message + " " + e.Detail); m != nil {
			if n, err := strconv.ParseInt(m[1], 10, 64); err == nil {
				p += fmt.Sprintf(", %s past max_slot_wal_keep_size", lsBytesShort(n))
			}
		}
		parts = append(parts, p)
	}
	return []lsFinding{{
		ID: "pg-slot-invalidated", Sev: lsSevWarn, At: ev[0].TS,
		Title:   fmt.Sprintf("%d replication slot(s) invalidated for holding too much WAL", len(ev)),
		Detail:  strings.Join(parts, "; ") + ". max_slot_wal_keep_size did its job: the slot's consumer had fallen that far behind (or was gone), and the server gave up keeping WAL for it rather than fill the disk.",
		Advice:  "Whatever used the slot cannot resume: a standby needs a new base backup (or WAL from the archive), a logical subscriber a resync. If the consumer is gone for good, drop the slot. If it was alive, it was too slow or disconnected for too long for the cap.",
		Sources: lsSrcSet(ev), Events: lsEventNos(ev, 4),
	}}
}

func lsMax(a, b int) int {
	if a > b {
		return a
	}
	return b
}

var lsPGToolNameNoise = regexp.MustCompile(`(?i)[-_.]?(pgbackrest|pgbr|backup)$`)

// lsPGToolNodeFromName: pgs-1-pgbackrest.log is pgs-1's; pgbouncer-01.log is its own node.
func lsPGToolNodeFromName(name, engine string) string {
	base := name
	if i := strings.LastIndexAny(base, "/\\"); i >= 0 {
		base = base[i+1:]
	}
	if i := strings.Index(base, "."); i > 0 {
		base = base[:i]
	}
	if engine == pktEnginePgBackRest {
		if n := lsPGToolNameNoise.ReplaceAllString(base, ""); n != "" {
			return n
		}
	}
	return base
}
