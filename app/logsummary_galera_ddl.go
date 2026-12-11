package main

// logsummary_galera_ddl.go — schema changes on a Galera cluster, and what their logs show.
//
// Measured on PXC 9.7 (lab-pxc, 2026-12-11), a 3,000,000-row, 720 MB table, a writer inserting
// into a DIFFERENT table on another member throughout:
//
//   - ALTER TABLE … ENGINE=InnoDB in TOI (the default): every write in the cluster waited,
//     5.5 s. OPTIMIZE TABLE: 6.5 s. Not one record in any member's log.
//   - pt-online-schema-change: the copy took 23 s; the writer saw one 0.54 s blip at the swap.
//     The logs show only the copy's write volume (redo log pressure on every member).
//   - RSU, node by node: each member desynced, paused, altered for ~3.5 s and resynced. Writes
//     to the other members carried on; writes to the member being altered waited (3.4 s).
//     The one method the logs record outright, with the statement.
//
// So the reading can say an RSU change happened, where and in which order, and whether every
// member got it; it can say TOI is invisible, which is the honest answer to "the cluster froze
// for six seconds and the logs say nothing".

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const lsLabelRSU = "Schema change in RSU (this member only)"

var lsRSUQuery = regexp.MustCompile(`Query: (.+)$`)

// lsFindingRSU — DDL applied member by member, and whether every member got it.
func lsFindingRSU(b *lsBundle) []lsFinding {
	rsu := lsPick(b, func(e lsEvent) bool { return e.Label == lsLabelRSU })
	if len(rsu) == 0 {
		return nil
	}
	type run struct {
		node    string
		at, dur float64
		ev      lsEvent
	}
	by := map[string][]run{}
	var order []string
	for _, e := range rsu {
		q := strings.TrimSpace(e.Message + " " + e.Detail)
		if m := lsRSUQuery.FindStringSubmatch(q); m != nil {
			q = m[1]
		}
		q = strings.ToLower(strings.Join(strings.Fields(q), " "))
		if len(q) > 160 {
			q = q[:160] + "…"
		}
		r := run{node: lsNode(b, e.Src), at: e.TS, ev: e}
		for _, o := range b.Events {
			if o.Src == e.Src && o.Label == "Member resynced" && o.TS > e.TS {
				r.dur = o.TS - e.TS
				break
			}
		}
		if _, ok := by[q]; !ok {
			order = append(order, q)
		}
		by[q] = append(by[q], r)
	}
	members := map[string]bool{}
	for _, s := range b.Sources {
		if s.Flavour == lsFlavourGalera {
			members[lsNode(b, s.Idx)] = true
		}
	}
	var parts []string
	var missingAll []string
	for _, q := range order {
		runs := by[q]
		sort.SliceStable(runs, func(i, j int) bool { return runs[i].at < runs[j].at })
		var steps []string
		done := map[string]bool{}
		for _, r := range runs {
			done[r.node] = true
			s := fmt.Sprintf("%s at %s", r.node, lsVKTime(r.at))
			if r.dur > 0 {
				s += fmt.Sprintf(" (desynced %s)", lsDur(r.dur))
			} else {
				s += " (not resynced by the end of its log)"
			}
			steps = append(steps, s)
		}
		var missing []string
		for m := range members {
			if !done[m] {
				missing = append(missing, m)
			}
		}
		sort.Strings(missing)
		p := fmt.Sprintf("`%s` on %s", q, strings.Join(steps, ", then "))
		if len(missing) > 0 {
			p += fmt.Sprintf(" — not on %s, whose schema therefore differs", strings.Join(missing, ", "))
			missingAll = append(missingAll, missing...)
		}
		parts = append(parts, p)
	}
	f := lsFinding{
		ID: "galera-rsu", Sev: lsSevInfo,
		Title:  fmt.Sprintf("A schema change was rolled out member by member (RSU), %d statement(s)", len(order)),
		Detail: "UTC: " + strings.Join(parts, "; ") + ". While each member was desynced its own clients' writes waited and the rest of the cluster carried on; nothing replicated the change.",
		Advice: "RSU is the method that does not stop the cluster: a TOI change of the same table stops every write on every member for its whole duration. It is only safe for a change the old and new schema can both replicate through (adding an index, a no-op rebuild) — a column added on one member and not yet on the others breaks the writesets that touch it. pt-online-schema-change is the other way, with no desync at all.",
		At:     rsu[0].TS, Sources: lsSrcSet(rsu), Events: lsEventNos(rsu, 8),
	}
	if len(missingAll) > 0 {
		f.Sev = lsSevWarn
		f.Title = "A schema change reached only some members (RSU)"
		f.Advice = "Run the same statement, with wsrep_OSU_method=RSU, on each member that has not had it — one at a time — before anything writes to that table through it. Until then the members hold different schemas, and any change the old and new schema replicate differently will stop the member that cannot apply it. " + f.Advice
	}
	return []lsFinding{f}
}

// lsFindingTOIInvisible — the honest note for every Galera bundle: a TOI schema change
// stops the whole cluster and writes nothing.
func lsFindingTOIInvisible(b *lsBundle) []lsFinding {
	has := false
	for _, s := range b.Sources {
		if s.Flavour == lsFlavourGalera {
			has = true
		}
	}
	if !has {
		return nil
	}
	return []lsFinding{{
		ID: "galera-toi-invisible", Sev: lsSevInfo,
		Title:  "A schema change in TOI leaves no trace in this log",
		Detail: "DDL in Total Order Isolation (the default) runs on every member at the same point in the replication stream, and every write on every member waits for it. Measured on PXC 9.7: a no-op ALTER TABLE of a 720 MB table stopped writes to another table on another member for 5.5 s, and OPTIMIZE TABLE for 6.5 s; neither wrote a single record in any member's log. A cluster-wide stall that these logs cannot explain may well be one. A TOI change also kills any open transaction on the same table on the member it runs on (measured: ADD INDEX while a transaction held the table — the transaction got error 1213 and the change went ahead, writes elsewhere waited 3.4 s), and that is not logged either.",
		Advice: "The statement is in the binary log and in the slow log (with its full duration), and performance_schema shows it while it runs. For a large table, use pt-online-schema-change (measured: one 0.5 s pause at the final swap) or RSU member by member, never a plain ALTER or OPTIMIZE.",
	}}
}

// lsRSUDesync: a desync record (any member's copy of it) that belongs to an RSU change.
func lsRSUDesync(b *lsBundle, e lsEvent) bool {
	for _, r := range b.Events {
		if r.Label != lsLabelRSU || r.TS < e.TS-1 || r.TS > e.TS+3 {
			continue
		}
		if r.Src == e.Src || e.Peer == "" || strings.Contains(e.Message, "("+lsNode(b, r.Src)+")") {
			return true
		}
	}
	return false
}

var lsRedoCap = regexp.MustCompile(`current log capacity is (\d+) bytes`)

// lsFindingRedoPressure — bursts of writes the redo log could not absorb. Seen in the lab on
// every member at once during a 3M-row load and during pt-online-schema-change's copy: on a
// Galera or Group Replication member, a burst on all of them is one replicated burst.
func lsFindingRedoPressure(b *lsBundle) []lsFinding {
	ev := lsPick(b, func(e lsEvent) bool { return e.Label == "Redo log too small for the write rate" })
	if len(ev) < 3 {
		return nil
	}
	type burst struct {
		from, to float64
		nodes    map[string]bool
		n        int
	}
	var bursts []*burst
	for _, e := range ev {
		end := lsEndOf(e)
		if len(bursts) == 0 || e.TS-bursts[len(bursts)-1].to > 60 {
			bursts = append(bursts, &burst{from: e.TS, to: end, nodes: map[string]bool{}})
		}
		cur := bursts[len(bursts)-1]
		if end > cur.to {
			cur.to = end
		}
		cur.nodes[lsNode(b, e.Src)] = true
		cur.n++
	}
	capMB := ""
	for _, e := range ev {
		if m := lsRedoCap.FindStringSubmatch(e.Message + " " + e.Detail); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil {
				capMB = fmt.Sprintf("%d MB", n/1048576)
			}
			break
		}
	}
	members := 0
	for _, s := range b.Sources {
		if s.Engine == pktEngineMySQL {
			members++
		}
	}
	var out []lsFinding
	for _, x := range bursts {
		var ns []string
		for n := range x.nodes {
			ns = append(ns, n)
		}
		sort.Strings(ns)
		var cite []lsEvent
		for _, e := range ev {
			if e.TS >= x.from && e.TS <= x.to {
				cite = append(cite, e)
			}
		}
		d := fmt.Sprintf("From %s to %s (UTC) InnoDB could not free redo log space as fast as it was written, and writers waited for it, on %s.", lsVKTime(x.from), lsVKTime(x.to), strings.Join(ns, ", "))
		if capMB != "" {
			d += " innodb_redo_log_capacity is " + capMB + "."
		}
		if members > 1 && len(ns) == members {
			d += " On every member at once means one burst replicated to all of them — a bulk load, a large UPDATE or DELETE, or a table copy such as pt-online-schema-change's."
		}
		// The same burst reaching a member later is that member applying it later: on an
		// asynchronous replica, how far behind it was.
		first := map[int]float64{}
		for _, e := range cite {
			if t, ok := first[e.Src]; !ok || e.TS < t {
				first[e.Src] = e.TS
			}
		}
		earliest, who := 0.0, -1
		for s, t := range first {
			if who < 0 || t < earliest {
				earliest, who = t, s
			}
		}
		var late []string
		for _, s := range lsSrcSet(cite) {
			if dt := first[s] - earliest; s != who && dt >= 3 {
				late = append(late, fmt.Sprintf("%s %s later", lsNode(b, s), lsDur(dt)))
			}
		}
		if len(late) > 0 {
			d += fmt.Sprintf(" It began on %s and reached %s: on a replica, that is how far behind it was applying the same writes.", lsNode(b, who), strings.Join(late, ", "))
		}
		where := ns[0]
		if len(ns) > 1 {
			where = fmt.Sprintf("%d members", len(ns))
		}
		out = append(out, lsFinding{
			ID: "mysql-redo-pressure", Sev: lsSevWarn,
			Title:  fmt.Sprintf("Writes outran the redo log on %s for %s", where, lsDur(x.to-x.from+1)),
			Detail: d,
			Advice: "While it lasts every query can stall, not only writers: measured on Percona Server 9.7 with a 100 MB redo log, a single 1,000,000-row UPDATE made primary-key reads on the same server wait 35 s. Raise innodb_redo_log_capacity (online since 8.0.30) to hold at least an hour of the peak write rate. For a planned bulk change, write in chunks: pt-online-schema-change's --chunk-time and --max-load, or batches of a few thousand rows, keep the burst inside what the log can absorb.",
			At:     x.from, Until: x.to, Sources: lsSrcSet(cite), Events: lsEventNos(cite, 6),
		})
	}
	return out
}

// ------------------------------------------------------------------ votes

var (
	lsGVoteInit = regexp.MustCompile(`Member \d+\(([^)]+)\) initiates vote on [0-9a-f-]+:(\d+),[0-9a-f]+:\s*(.*)$`)
	lsGVoteCode = regexp.MustCompile(`Error_code: (\d+)`)
)

type lsGVote struct {
	seqno    string
	at       float64
	voters   map[string]bool
	codes    map[string]bool
	agreed   bool
	errText  string
	cite     []lsEvent
	applyErr []lsEvent
}

// lsGaleraVotes are the consistency votes in the bundle: members whose applier failed on a
// writeset vote on the error, and the cluster carries on if they all failed the same way.
// Measured: a CREATE TABLE without a primary key under sql_require_primary_key failed on the
// member it was issued on and on both appliers, all with 3750; they voted, agreed, and nobody
// left — while "Replica SQL: Error" on each applier read, record by record, like replication
// that had broken.
func lsGaleraVotes(b *lsBundle) []*lsGVote {
	by := map[string]*lsGVote{}
	var order []string
	for _, e := range b.Events {
		if !lsSrcIs(b, e.Src, lsFlavourGalera) {
			continue
		}
		m := lsGVoteInit.FindStringSubmatch(e.Message)
		if m == nil {
			continue
		}
		v := by[m[2]]
		if v == nil {
			v = &lsGVote{seqno: m[2], at: e.TS, voters: map[string]bool{}, codes: map[string]bool{}, agreed: true}
			by[m[2]] = v
			order = append(order, m[2])
		}
		v.voters[m[1]] = true
		for _, c := range lsGVoteCode.FindAllStringSubmatch(m[3], -1) {
			v.codes[c[1]] = true
		}
		if len(v.cite) < 4 {
			v.cite = append(v.cite, e)
		}
	}
	var out []*lsGVote
	for _, k := range order {
		v := by[k]
		for _, e := range b.Events {
			if e.TS < v.at-3 || e.TS > v.at+15 {
				continue
			}
			if strings.Contains(e.Message, "Inconsistency detected") || strings.Contains(e.Message, "Inconsistent by consensus") ||
				strings.Contains(e.Message, "Node consistency compromised") {
				v.agreed = false
			}
			if e.TS <= v.at+1 && lsSrcIs(b, e.Src, lsFlavourGalera) && e.Class == lsClassReplica && e.Sev == lsSevBad {
				v.applyErr = append(v.applyErr, e)
				if v.errText == "" {
					v.errText = e.Message
				}
			}
		}
		out = append(out, v)
	}
	return out
}

// lsGaleraVotedAway: an applier error that a vote settled with every member agreeing.
func lsGaleraVotedAway(b *lsBundle, e lsEvent) bool {
	if !lsSrcIs(b, e.Src, lsFlavourGalera) {
		return false
	}
	for _, v := range lsGaleraVotes(b) {
		if v.agreed && e.TS >= v.at-3 && e.TS <= v.at+1 {
			return true
		}
	}
	return false
}

// lsFindingGaleraVote — a replicated statement that failed the same way everywhere.
func lsFindingGaleraVote(b *lsBundle) []lsFinding {
	var out []lsFinding
	for _, v := range lsGaleraVotes(b) {
		if !v.agreed {
			continue // the inconsistency finding speaks for it
		}
		var who, codes []string
		for n := range v.voters {
			who = append(who, n)
		}
		for c := range v.codes {
			codes = append(codes, c)
		}
		sort.Strings(who)
		sort.Strings(codes)
		txt := v.errText
		if len(txt) > 220 {
			txt = txt[:220] + "…"
		}
		d := fmt.Sprintf("Writeset %s failed to apply on %s with error %s at %s", v.seqno, strings.Join(who, ", "), strings.Join(codes, ", "), lsVKTime(v.at))
		// The applier record's own words when the parser kept them; "error 3750" adds nothing.
		if txt != "" && !regexp.MustCompile(`^error \d+$`).MatchString(txt) {
			d += " (" + txt + ")"
		}
		d += ". The members voted on the error, every one had failed the same way, and they carried on: nothing is broken and no member left — the statement simply did not happen anywhere. The client that issued it got the error."
		cite := append(append([]lsEvent{}, v.applyErr...), v.cite...)
		out = append(out, lsFinding{
			ID: "galera-vote", Sev: lsSevInfo,
			Title:  "A replicated statement failed on every member, and they agreed",
			Detail: d,
			Advice: "Nothing to repair. The applier's \"Replica SQL: Error\" lines are the same statement failing on each member, not replication stopping. If the members had disagreed, the minority would have left the cluster with 'Inconsistent by consensus'.",
			At:     v.at, Sources: lsSrcSet(cite), Events: lsEventNos(cite, 8),
		})
	}
	return out
}

const lsLabelGCachePage = "GCache overflowed to an on-disk page"

// lsFindingGaleraBigWriteset — one transaction so large every member had to page it.
// Measured: a 1,000,000-row UPDATE in one statement made all three members create a 128 MB
// gcache page in the same millisecond, and a writer on another member waited 2.6 s; the same
// rows in 10,000-row transactions created no page (redo pressure only, and sub-second waits).
func lsFindingGaleraBigWriteset(b *lsBundle) []lsFinding {
	pages := lsPick(b, func(e lsEvent) bool { return e.Label == lsLabelGCachePage })
	if len(pages) == 0 {
		return nil
	}
	clo, chi := lsCreationWindow(b)
	var out []lsFinding
	for i := 0; i < len(pages); {
		j := i
		for j+1 < len(pages) && pages[j+1].TS-pages[i].TS <= 2 {
			j++
		}
		grp := pages[i : j+1]
		i = j + 1
		at := grp[0].TS
		if clo != 0 && at >= clo && at <= chi {
			continue
		}
		// A page made during a state transfer is the transfer's backlog, not a transaction.
		transfer := false
		for _, e := range b.Events {
			if e.Class == lsClassTransfer && e.TS >= at-60 && e.TS <= at+5 {
				transfer = true
			}
		}
		members := lsSrcSet(grp)
		if transfer || len(members) < 2 {
			continue
		}
		var ns []string
		for _, s := range members {
			ns = append(ns, lsNode(b, s))
		}
		freed := ""
		for _, e := range b.Events {
			if e.Label == "GCache page released" && e.TS > at {
				freed = fmt.Sprintf(" The page was released %s later.", lsDur(e.TS-at))
				break
			}
		}
		out = append(out, lsFinding{
			ID: "galera-big-writeset", Sev: lsSevWarn,
			Title:  "One transaction was too large for the gcache",
			Detail: fmt.Sprintf("At %s %s each wrote a writeset to an on-disk gcache page in the same instant: one transaction bigger than the gcache ring buffer, replicated to every member.%s While each member applied it, the writes queued behind it in the replication stream waited.", lsVKTime(at), strings.Join(ns, ", "), freed),
			Advice: "Split large UPDATEs and DELETEs into transactions of a few thousand rows (pt-archiver, or a loop on the primary key). A single huge transaction is applied as one unit on every member, holds certification for everything behind it, and above wsrep_max_ws_size is refused outright.",
			At:     at, Sources: members, Events: lsEventNos(grp, 4),
		})
	}
	return out
}

// lsFindingTooManyConnections — clients turned away at max_connections.
func lsFindingTooManyConnections(b *lsBundle) []lsFinding {
	ev := lsPick(b, func(e lsEvent) bool { return e.Label == "Too many connections" && e.Class == lsClassClient })
	if len(ev) == 0 {
		return nil
	}
	n := 0
	for _, e := range ev {
		if e.Repeat > 1 {
			n += e.Repeat
		} else {
			n++
		}
	}
	end := lsEndOf(ev[len(ev)-1])
	return []lsFinding{{
		ID: "mysql-too-many-connections", Sev: lsSevWarn,
		Title: fmt.Sprintf("%d connection(s) refused at max_connections", n),
		Detail: fmt.Sprintf("From %s to %s (UTC) the server turned clients away on %s: every connection slot was taken. The connections already open carried on; the refused ones got error 1040.", lsVKTime(ev[0].TS), lsVKTime(end), strings.Join(func() []string {
			var ns []string
			for _, s := range lsSrcSet(ev) {
				ns = append(ns, lsNode(b, s))
			}
			return ns
		}(), ", ")),
		Advice: "Find what opened them: an application pool sized per instance times the number of instances, a retry storm after a stall, or idle connections never closed (wait_timeout). A connection pooler (ProxySQL) in front caps them where it is cheap; raising max_connections alone moves the limit to memory.",
		At:     ev[0].TS, Until: end, Sources: lsSrcSet(ev), Events: lsEventNos(ev, 4),
	}}
}

// lsFindingGaleraConflictsInvisible — multi-writer conflicts leave nothing unless asked to.
// Measured: the same ten rows updated from two members for 30 s cost 8 certification failures
// and 9 brute-force aborts on one of them (wsrep_local_cert_failures, wsrep_local_bf_aborts),
// the clients never saw an error (autocommit retries), and no member wrote a line.
func lsFindingGaleraConflictsInvisible(b *lsBundle) []lsFinding {
	has := false
	for _, s := range b.Sources {
		if s.Flavour == lsFlavourGalera {
			has = true
		}
	}
	if !has || len(lsPick(b, func(e lsEvent) bool { return e.Label == "Certification conflict" })) > 0 {
		return nil
	}
	return []lsFinding{{
		ID: "galera-conflicts-invisible", Sev: lsSevInfo,
		Title:  "Write conflicts between members are not recorded in this log",
		Detail: "When two members change the same rows at once, one transaction loses certification and is rolled back or retried. Measured on PXC 9.7: the same ten rows updated from two members for 30 s cost 8 certification failures and 9 brute-force aborts, no client saw an error, and no member wrote a line about any of it.",
		Advice: "wsrep_local_cert_failures and wsrep_local_bf_aborts count them; wsrep_log_conflicts=ON writes each one to this log. Send each table's writes to one member (ProxySQL's single-writer hostgroup) and they stop.",
	}}
}

// lsFindingDiskFull — a filesystem a server writes to filled up, any engine.
func lsFindingDiskFull(b *lsBundle) []lsFinding {
	// pg_wal full is its own finding (lsFindingPGWALFull): the server stops, not just writes.
	ev := lsPick(b, func(e lsEvent) bool { return e.Label == "Out of disk space" && !strings.Contains(e.Message, "pg_wal") })
	if len(ev) == 0 {
		return nil
	}
	pathRe := regexp.MustCompile(`(/[\w./-]+)`)
	var parts []string
	var cite []lsEvent
	seen := map[int]bool{}
	for _, e := range ev {
		if seen[e.Src] {
			continue
		}
		seen[e.Src] = true
		p := fmt.Sprintf("%s at %s", lsNode(b, e.Src), lsVKTime(e.TS))
		// The file it was writing, from the records around it.
		for _, o := range b.Events {
			if o.Src == e.Src && o.TS >= e.TS-2 && o.TS <= e.TS+2 && o.Class == lsClassStorage {
				if m := pathRe.FindStringSubmatch(o.Message); m != nil {
					p += " (writing " + m[1] + ")"
					break
				}
			}
		}
		parts = append(parts, p)
		cite = append(cite, e)
	}
	for _, o := range b.Events {
		if seen[o.Src] && o.Class == lsClassStorage && o.Sev == lsSevBad && o.Label != "Out of disk space" && len(cite) < 8 {
			cite = append(cite, o)
		}
	}
	return []lsFinding{{
		ID: "disk-full", Sev: lsSevBad,
		Title:  "A disk filled up",
		Detail: "The operating system refused a write for lack of space (error 28, ENOSPC) on " + strings.Join(parts, "; ") + ". Every write that needs that filesystem fails until space is freed; the server itself keeps running and answering reads, which is why it can look healthy from outside.",
		Advice: "Free space first (old binary logs with PURGE BINARY LOGS, not rm; WAL is never deleted by hand on PostgreSQL), then find what grew: a table, the binary log or WAL held back by a lagging replica or an unused replication slot, a temporary file from a large sort. Alert on free space well before it reaches zero.",
		At:     ev[0].TS, Sources: lsSrcSet(cite), Events: lsEventNos(cite, 8),
	}}
}

// lsFindingMySQLLockQueueInvisible — metadata-lock queues leave no record in the error log.
// Measured on Percona Server 9.7 (lab-ps): ALTER TABLE … ADD INDEX while a transaction had
// read the table and stayed open 40 s — the ALTER waited, and a primary-key read every 0.2 s
// queued behind it for 36.8 s; with lock_wait_timeout=2 and a retry, each read waited ~1.9 s
// eight times instead. Neither wrote a line.
func lsFindingMySQLLockQueueInvisible(b *lsBundle) []lsFinding {
	has := false
	for _, s := range b.Sources {
		if s.Engine == pktEngineMySQL && s.Flavour != lsFlavourGalera {
			has = true
		}
	}
	if !has {
		return nil
	}
	return []lsFinding{{
		ID: "mysql-lock-queue-invisible", Sev: lsSevInfo,
		Title:  "Metadata-lock queues are not recorded in this log",
		Detail: "A schema change waits for every open transaction that has touched the table, and every query on the table that arrives after it waits behind it. Measured on Percona Server 9.7: an ALTER behind a transaction left open 40 s made primary-key reads on the table wait 36.8 s, and nothing was written to the error log. A table that went unanswerable for a while with nothing here may well be one.",
		Advice: "performance_schema.metadata_locks and SHOW PROCESSLIST ('Waiting for table metadata lock') show it while it happens; the slow log has the waiting statements after. Run schema changes with SET lock_wait_timeout = 2 (or less) and retry — measured, the reads then wait about 2 s per attempt — or with pt-online-schema-change / gh-ost, which do that for you.",
	}}
}
