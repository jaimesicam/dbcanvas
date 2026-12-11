package main

// logsummary_pg_locks.go — a PostgreSQL lock queue, read from log_lock_waits.
//
// Measured on PostgreSQL 19 under Patroni (lab-pg, 2026-12-11), a reader selecting from a
// 2,000,000-row table every 0.2 s:
//
//   - ALTER TABLE … ADD COLUMN while a transaction had read the table: the ALTER waited 27 s
//     for ACCESS EXCLUSIVE, and the reader queued BEHIND it waited 26.8 s. One open transaction
//     and one schema change made the table unreadable.
//   - The same ALTER with lock_timeout = 2s, retried: five attempts gave up after 1 s of
//     waiting each (deadlock_timeout logs at 1 s, the timeout fired at 2 s), the reader waited
//     ~1.8 s each time, and the sixth got in the moment the transaction ended.
//   - VACUUM FULL: the reader waited 1.9 s for its ACCESS EXCLUSIVE.
//
// With log_lock_waits on (PostgreSQL 18's default), every one of those waits is in the log:
// who waited, for which lock, behind which process, the statement, and how long in the end.

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	lsPGWaitRe    = regexp.MustCompile(`process (\d+) (?:still waiting for|acquired) (\w+) on relation (\d+) of database (\d+) after ([\d.]+) ms`)
	lsPGHolderRe  = regexp.MustCompile(`Process(?:es)? holding the lock: ([\d, ]+)\.`)
	lsPGStmtRe    = regexp.MustCompile(`STATEMENT:\s+(.+)`)
	lsPGTOWaitRe  = regexp.MustCompile(`waiting for (\w+) on relation (\d+) of database (\d+)`)
	lsPGDDLPrefix = regexp.MustCompile(`(?i)^\s*(alter|create\s+index|drop|truncate|vacuum\s+full|cluster|reindex|lock)\b`)
)

type lsPGWaiter struct {
	pid, mode, stmt string
	from, waited    float64
	timedOut        bool
}

type lsPGQueue struct {
	src         int
	rel, holder string
	from, to    float64
	waiters     map[string]*lsPGWaiter
	order       []string
	cite        []lsEvent
}

func lsPGLockQueues(b *lsBundle) []*lsPGQueue {
	var qs []*lsPGQueue
	byPid := map[string]*lsPGQueue{} // src:pid → its queue
	key := func(src int, pid string) string { return strconv.Itoa(src) + ":" + pid }
	for _, e := range b.Events {
		if e.Class != lsClassConflict {
			continue
		}
		text := e.Message + "\n" + e.Detail
		stmt := ""
		if m := lsPGStmtRe.FindStringSubmatch(e.Detail); m != nil {
			stmt = strings.TrimSpace(m[1])
		}
		switch e.Label {
		case "Waiting on a lock":
			m := lsPGWaitRe.FindStringSubmatch(text)
			h := lsPGHolderRe.FindStringSubmatch(text)
			if m == nil || h == nil {
				continue
			}
			holder := strings.TrimSpace(strings.SplitN(h[1], ",", 2)[0])
			var q *lsPGQueue
			for _, x := range qs {
				if x.src == e.Src && x.rel == m[3] && x.holder == holder && e.TS-x.to < 120 {
					q = x
				}
			}
			if q == nil {
				q = &lsPGQueue{src: e.Src, rel: m[3], holder: holder, from: e.TS, to: e.TS, waiters: map[string]*lsPGWaiter{}}
				qs = append(qs, q)
			}
			ms, _ := strconv.ParseFloat(m[5], 64)
			w := q.waiters[m[1]]
			if w == nil {
				w = &lsPGWaiter{pid: m[1], mode: m[2], stmt: stmt, from: e.TS - ms/1000}
				q.waiters[m[1]] = w
				q.order = append(q.order, m[1])
			}
			if w.from < q.from {
				q.from = w.from
			}
			byPid[key(e.Src, m[1])] = q
			q.cite = append(q.cite, e)
		case "Lock acquired after waiting":
			m := lsPGWaitRe.FindStringSubmatch(text)
			if m == nil {
				continue
			}
			q := byPid[key(e.Src, m[1])]
			if q == nil || q.waiters[m[1]] == nil {
				continue
			}
			ms, _ := strconv.ParseFloat(m[5], 64)
			q.waiters[m[1]].waited = ms / 1000
			if e.TS > q.to {
				q.to = e.TS
			}
		case "Lock timeout":
			// The timeout record names no pid; it is the waiter with this statement.
			for _, q := range qs {
				if q.src != e.Src || e.TS-q.to > 30 {
					continue
				}
				for _, pid := range q.order {
					w := q.waiters[pid]
					if w.stmt == stmt && !w.timedOut && w.waited == 0 {
						w.timedOut, w.waited = true, e.TS-w.from
						if e.TS > q.to {
							q.to = e.TS
						}
						q.cite = append(q.cite, e)
					}
				}
			}
		}
	}
	return qs
}

func lsPGShort(stmt string) string {
	s := strings.Join(strings.Fields(stmt), " ")
	if len(s) > 70 {
		s = s[:70] + "…"
	}
	return s
}

// lsFindingPGLockQueue — schema changes and exclusive locks that queued a table's queries.
func lsFindingPGLockQueue(b *lsBundle) []lsFinding {
	qs := lsPGLockQueues(b)
	if len(qs) == 0 {
		return nil
	}
	// Queues behind the same holder pid that a DDL retried against are one episode: group by
	// holder; a retry loop shows up as several DDL waiters that timed out.
	type ep struct {
		src         int
		rel, holder string
		from, to    float64
		ddl, others []*lsPGWaiter
		cite        []lsEvent
	}
	eps := map[string]*ep{}
	var order []string
	for _, q := range qs {
		k := fmt.Sprintf("%d/%s/%s", q.src, q.rel, q.holder)
		x := eps[k]
		if x == nil {
			x = &ep{src: q.src, rel: q.rel, holder: q.holder, from: q.from, to: q.to}
			eps[k] = x
			order = append(order, k)
		}
		if q.to > x.to {
			x.to = q.to
		}
		for _, pid := range q.order {
			w := q.waiters[pid]
			if lsPGDDLPrefix.MatchString(w.stmt) || w.mode == "AccessExclusiveLock" {
				x.ddl = append(x.ddl, w)
			} else {
				x.others = append(x.others, w)
			}
		}
		x.cite = append(x.cite, q.cite...)
	}
	var out []lsFinding
	for _, k := range order {
		x := eps[k]
		worst := 0.0
		for _, w := range x.others {
			if w.waited > worst {
				worst = w.waited
			}
		}
		timeouts, got := 0, 0.0
		ddlStmt := ""
		for _, w := range x.ddl {
			if ddlStmt == "" {
				ddlStmt = lsPGShort(w.stmt)
			}
			if w.timedOut {
				timeouts++
			} else if w.waited > got {
				got = w.waited
			}
		}
		node := lsNode(b, x.src)
		f := lsFinding{At: x.from, Until: x.to, Sources: []int{x.src}, Events: lsEventNos(x.cite, 8)}
		switch {
		case len(x.ddl) > 0 && timeouts > 0:
			f.ID, f.Sev = "pg-lock-retry", lsSevInfo
			f.Title = fmt.Sprintf("A schema change waited with lock_timeout and retried %d time(s)", timeouts)
			f.Detail = fmt.Sprintf("On %s, `%s` needed an exclusive lock that process %s held; it gave up %d time(s) and got in after %s. Queries on the table that arrived behind it waited up to %s each time, instead of for the whole of the holder's transaction.", node, ddlStmt, x.holder, timeouts, lsDur(x.to-x.from), lsDur(worst))
			f.Advice = "This is the safe way to change a busy table: a short lock_timeout and a retry. The waits it still causes are capped at the timeout; make it shorter (a few hundred ms) if even that is too long, and find what keeps transactions open on the table."
		case len(x.ddl) > 0:
			f.ID, f.Sev = "pg-lock-queue", lsSevWarn
			if worst >= 10 {
				f.Sev = lsSevBad
			}
			f.Title = fmt.Sprintf("A schema change queued behind a transaction and blocked the table for %s", lsDur(lsMaxF(got, worst)))
			f.Detail = fmt.Sprintf("On %s, `%s` waited %s for an exclusive lock held by process %s (a transaction that had used the table). Every query on the table that arrived after it queued behind it: %d waited, the longest %s. The table was as good as offline for that time, though nothing was wrong with the server.", node, ddlStmt, lsDur(got), x.holder, len(x.others), lsDur(worst))
			f.Advice = "Run schema changes with SET lock_timeout = '2s' (or less) and retry, so a long transaction makes the ALTER give up instead of making every reader wait. Find the holder in pg_stat_activity (idle in transaction is the usual one) and set idle_in_transaction_session_timeout."
		default:
			f.ID, f.Sev = "pg-lock-wait", lsSevWarn
			f.Title = fmt.Sprintf("Queries waited %s for an exclusive lock", lsDur(worst))
			f.Detail = fmt.Sprintf("On %s, %d query(ies) waited behind process %s, which held the table exclusively (VACUUM FULL, CLUSTER, REINDEX, a LOCK TABLE or a schema change that already had its lock), the longest %s.", node, len(x.others), x.holder, lsDur(worst))
			f.Advice = "VACUUM FULL and CLUSTER rewrite the table under an exclusive lock for their whole run; pg_repack does the same rewrite with the lock held only at the start and the end."
		}
		out = append(out, f)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	return out
}

func lsMaxF(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

var (
	lsPGVacTable  = regexp.MustCompile(`automatic (?:aggressive )?vacuum of table "([^"]+)"`)
	lsPGVacTuples = regexp.MustCompile(`tuples: (\d+) removed, (\d+) remain, (\d+) are dead but not yet removable`)
	lsPGVacCutoff = regexp.MustCompile(`removable cutoff: \d+, which was (\d+) XIDs old`)
)

// lsFindingPGVacuumHeldBack — autovacuum ran and could not remove what it found dead,
// because something older still needed to see those rows. Measured (lab-pg): a transaction
// left idle while 400,000 rows were updated; autovacuum then logged them "dead but not yet
// removable". The holder is not named — pg_stat_activity (idle in transaction, backend_xmin),
// a replication slot, or a standby's hot_standby_feedback is.
func lsFindingPGVacuumHeldBack(b *lsBundle) []lsFinding {
	type tab struct {
		name, node   string
		runs, wasted int
		maxDead      int
		first, last  float64
		age          string
	}
	byT := map[string]*tab{}
	var order []string
	var cite []lsEvent
	for _, e := range b.Events {
		if e.Label != "Autovacuum" {
			continue
		}
		text := e.Message + "\n" + e.Detail
		m := lsPGVacTuples.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		dead, _ := strconv.Atoi(m[3])
		removed, _ := strconv.Atoi(m[1])
		if dead < 10000 {
			continue
		}
		name := ""
		if t := lsPGVacTable.FindStringSubmatch(text); t != nil {
			name = t[1]
		}
		k := fmt.Sprintf("%d/%s", e.Src, name)
		t := byT[k]
		if t == nil {
			t = &tab{name: name, node: lsNode(b, e.Src), first: e.TS}
			byT[k] = t
			order = append(order, k)
		}
		t.runs++
		if removed == 0 {
			t.wasted++
		}
		if dead > t.maxDead {
			t.maxDead = dead
		}
		t.last = e.TS
		if c := lsPGVacCutoff.FindStringSubmatch(text); c != nil {
			t.age = c[1]
		}
		cite = append(cite, e)
	}
	if len(cite) == 0 {
		return nil
	}
	var parts []string
	total := 0
	for _, k := range order {
		t := byT[k]
		total += t.maxDead
		p := fmt.Sprintf("%s on %s: %d dead rows left in place", t.name, t.node, t.maxDead)
		if t.runs > 1 {
			p += fmt.Sprintf(", by %d runs from %s to %s", t.runs, lsVKTime(t.first), lsVKTime(t.last))
			if t.wasted > 0 {
				p += fmt.Sprintf(" (%d of them removed nothing at all)", t.wasted)
			}
		} else {
			p += " at " + lsVKTime(t.first)
		}
		parts = append(parts, p)
	}
	detail := "Autovacuum ran and found rows that were dead but not yet removable (UTC): " + strings.Join(parts, "; ") + ". An open snapshot older than those rows' deletion holds them: a transaction left open (idle in transaction is the usual one), a long query, an unconsumed replication slot, or a standby with hot_standby_feedback. Until it ends, vacuum keeps coming back to the table and leaves it as it was, and the table and its indexes only grow."
	return []lsFinding{{
		ID: "pg-vacuum-held-back", Sev: lsSevWarn,
		Title:  fmt.Sprintf("Vacuum could not remove %d dead rows: something older still needed them", total),
		Detail: detail,
		Advice: "Find the holder in pg_stat_activity ordered by backend_xmin age (state 'idle in transaction'), and in pg_replication_slots (xmin, catalog_xmin, active = false). idle_in_transaction_session_timeout ends forgotten transactions on its own.",
		At:     cite[0].TS, Until: cite[len(cite)-1].TS, Sources: lsSrcSet(cite), Events: lsEventNos(cite, 6),
	}}
}

// ------------------------------------------------------------------ OOM and split primaries

const lsLabelPGBackendKilled = "A server process was killed (signal 9)"

// lsFindingPGBackendKilled — a backend SIGKILLed, and the whole server restarting for it.
// Measured on a member with a 1 GB memory limit (lab-pgs, 2026-12-11): one query building a
// 1.5 GB string. The kernel's memory cgroup killed the backend; systemd (OOMPolicy=stop) asked
// the postmaster to stop, which recorded the death and an abnormal shutdown; systemd started it
// again five seconds later and it recovered from WAL. Every session was cut.
func lsFindingPGBackendKilled(b *lsBundle) []lsFinding {
	var out []lsFinding
	for _, e := range b.Events {
		if e.Label != lsLabelPGBackendKilled {
			continue
		}
		query := ""
		if m := regexp.MustCompile(`Failed process was running: (.+)`).FindStringSubmatch(e.Detail); m != nil {
			query = lsPGShort(m[1])
		}
		back := 0.0
		for _, r := range b.Events {
			if r.Src == e.Src && r.TS > e.TS && r.Label == "Ready — accepting writes" || r.Src == e.Src && r.TS > e.TS && r.Label == "Ready — read-only (a standby)" {
				back = r.TS
				break
			}
		}
		d := fmt.Sprintf("On %s at %s a server process was killed with SIGKILL", lsNode(b, e.Src), lsVKTime(e.TS))
		if query != "" {
			d += fmt.Sprintf(" while running `%s`", query)
		}
		d += ". PostgreSQL does not send that signal itself: it is the kernel's OOM killer, which picks the process using the most memory, or a kill -9. The postmaster then ended every session and the server went through crash recovery"
		if back > 0 {
			d += fmt.Sprintf(", accepting connections again %s later", lsDur(back-e.TS))
		}
		d += "."
		out = append(out, lsFinding{
			ID: "pg-backend-killed", Sev: lsSevBad,
			Title:  "A query's process was killed (out of memory, most likely) and the whole server restarted",
			Detail: d,
			Advice: "The kernel log (dmesg, or journalctl -k) says whether it was the OOM killer and how much the process held; paste it here to settle it. Then the query: a work_mem or hash_mem that lets one statement take gigabytes, or a single huge value built in memory. Set vm.overcommit_memory=2 on a dedicated server, so an allocation fails as an error in one session instead of a kill that takes them all.",
			At:     e.TS, Until: back, Sources: []int{e.Src}, Events: lsEventNos([]lsEvent{e}, 1),
		})
	}
	return out
}

// lsFindingPGSplitPrimary — a standby promoted by hand while the old primary was running.
// Measured (lab-pgs): with no failover manager, the old primary was killed, systemd restarted
// it five seconds later, and a standby was promoted half a minute after that. Two servers were
// then accepting writes, on timelines 1 and 2, and the third member went on following the old
// one. Nothing in any log says "two primaries": each one's log looks healthy.
func lsFindingPGSplitPrimary(b *lsBundle) []lsFinding {
	var out []lsFinding
	for _, p := range b.Events {
		if p.Label != "Promotion requested" && !strings.Contains(p.Message, "received promote request") {
			continue
		}
		var others []string
		var cite = []lsEvent{p}
		for _, s := range b.Sources {
			if s.Idx == p.Src || s.Engine != pktEnginePostgres {
				continue
			}
			// The other member's last word about its role before the promotion, and nothing
			// after it saying it stopped or became a standby.
			var ready *lsEvent
			stopped := false
			for i := range b.Events {
				e := b.Events[i]
				if e.Src != s.Idx {
					continue
				}
				switch {
				case e.Label == "Ready — accepting writes" && e.TS <= p.TS+1:
					ready, stopped = &b.Events[i], false
				case e.TS > (func() float64 {
					if ready != nil {
						return ready.TS
					}
					return 1e18
				})() && (e.Class == lsClassShutdown || e.Class == lsClassCrash || e.Label == "Entering standby mode" || e.Label == "Ready — read-only (a standby)"):
					stopped = true
				}
			}
			if ready != nil && !stopped {
				others = append(others, fmt.Sprintf("%s (accepting writes since %s)", lsNode(b, s.Idx), lsVKTime(ready.TS)))
				cite = append(cite, *ready)
			}
		}
		if len(others) == 0 {
			continue
		}
		// Who went on following the old primary.
		var followers []string
		for _, s := range b.Sources {
			if s.Idx == p.Src {
				continue
			}
			var last *lsEvent
			for i := range b.Events {
				e := b.Events[i]
				if e.Src == s.Idx && strings.Contains(e.Message, "started streaming WAL from primary") && e.TS <= p.TS {
					last = &b.Events[i]
				}
				if e.Src == s.Idx && e.TS > p.TS && (strings.Contains(e.Message, "new timeline") || strings.Contains(e.Message, "started streaming WAL")) {
					last = nil
					break
				}
			}
			if last != nil {
				followers = append(followers, lsNode(b, s.Idx))
			}
		}
		d := fmt.Sprintf("%s was promoted at %s while %s, with nothing after it saying it stopped or stepped down. From then on two servers were taking writes, on different timelines, and neither knows about the other.", lsNode(b, p.Src), lsVKTime(p.TS), strings.Join(others, ", "))
		if len(followers) > 0 {
			d += fmt.Sprintf(" %s went on replicating from the old primary.", strings.Join(followers, ", "))
		}
		out = append(out, lsFinding{
			ID: "pg-split-primary", Sev: lsSevBad,
			Title:  "Two primaries: a standby was promoted while the old primary was still running",
			Detail: d,
			Advice: "Stop the old primary before promoting (systemctl stop, and disable its restart), and point every application and standby at the new one. Whatever was written to the old primary after the promotion exists only there: compare and carry it over by hand, then rebuild it as a standby (pg_rewind or a new base backup). A failover manager (Patroni, repmgr with fencing) exists to do exactly this.",
			At:     p.TS, Sources: lsSrcSet(cite), Events: lsEventNos(cite, 6),
		})
	}
	return out
}
