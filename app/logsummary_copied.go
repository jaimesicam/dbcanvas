package main

// logsummary_copied.go — PostgreSQL logs that hold another server's records.
//
// pg_basebackup and pg_rewind copy the data directory, and PostgreSQL's log directory is
// inside it. A replica built by a base backup, or a former primary rewound from the new one,
// starts its log file with the SOURCE's records, stamps and process ids unchanged. Read as
// that node's own, they say it shut down when its source did, promoted when its source did,
// lost a stream its source lost: the live Patroni switchover case read "patroni-2 was asked to
// shut down" for patroni-1's demotion, because patroni-2 had been rewound from patroni-1.
//
// A record that two logs hold byte for byte (stamp to the millisecond, process id, text) was
// written once. The copy is the log whose shared block is followed, in its own server log, by
// a start-up (the server starting on the copied directory) or by nothing, while the other
// log's next record is not a start. Two logs that both end at the shared block are left alone. Those records are taken off the copy's lane and replaced by
// one note saying whose they were.

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// lsLabelCopiedLog names the note left where the copied records end.
const lsLabelCopiedLog = "Records copied from another server's log"

// lsPGLine is a PostgreSQL record's first line with its stamp and process id: log_line_prefix
// '%m [%p] ', what PGDG's, Percona's and DBCanvas's packages write. Two of these that are
// equal, stamp to the millisecond and pid, are one record.
var lsPGLine = regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d+ [A-Z+:0-9-]+ \[\d+\] `)

type lsCopy struct {
	from  int // the input the lines were copied from
	lines int // how many leading lines of the file are the copy
	n     int // records among them
}

// lsFindCopies finds the PostgreSQL inputs that begin with another input's records. It reads
// the raw lines, before anything is classified, so that the copy changes no state, no
// reading and no line number: the copied lines are blanked in the text that is parsed and
// kept in the text the file view shows.
func lsFindCopies(inputs []lsInput) map[int]lsCopy {
	type pgLines struct {
		lines []string
		idx   []int // indices of record lines, in file order
		set   map[string]bool
	}
	pg := map[int]*pgLines{}
	for i, in := range inputs {
		eng := in.Engine
		if eng == "" {
			eng = lsSniffEngine(string(in.Data))
		}
		if eng != pktEnginePostgres {
			continue
		}
		p := &pgLines{lines: strings.Split(string(in.Data), "\n"), set: map[string]bool{}}
		for j, l := range p.lines {
			if lsPGLine.MatchString(l) {
				p.idx = append(p.idx, j)
				p.set[l] = true
			}
		}
		if len(p.idx) > 0 {
			pg[i] = p
		}
	}
	if len(pg) < 2 {
		return nil
	}
	// The leading records of x that y also holds, and x's next record after them.
	prefix := func(x, y *pgLines) (k int, next string) {
		for k < len(x.idx) && y.set[x.lines[x.idx[k]]] {
			k++
		}
		if k < len(x.idx) {
			next = x.lines[x.idx[k]]
		}
		return k, next
	}
	isStart := func(l string) bool {
		return strings.Contains(l, "starting PostgreSQL") || strings.Contains(l, "database system was interrupted")
	}
	// In index order, and a tie settled for the file that is not itself a copy: a log rewound
	// from patroni-1 holds patroni-1's records too, and a third log copied from patroni-1
	// shares exactly as many with both. Map order used to pick between them.
	keys := make([]int, 0, len(pg))
	for k := range pg {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	copied := map[int]bool{}
	for _, xi := range keys {
		for _, yi := range keys {
			if xi != yi {
				if k, _ := prefix(pg[xi], pg[yi]); k >= 3 {
					if _, ny := prefix(pg[yi], pg[xi]); isStart(ny) || ny == "" {
						continue
					}
					copied[xi] = true
				}
			}
		}
	}
	out := map[int]lsCopy{}
	for _, xi := range keys {
		x := pg[xi]
		for _, yi := range keys {
			y := pg[yi]
			if xi == yi {
				continue
			}
			k, nextX := prefix(x, y)
			if k < 3 {
				continue
			}
			_, nextY := prefix(y, x)
			// The copy's own records begin with the server starting on the copied directory,
			// or there are none; the source's next record is not a start. Two files that both
			// end at the shared block cannot be told apart.
			if !(nextX == "" || isStart(nextX)) || isStart(nextY) || (nextX == "" && nextY == "") {
				continue
			}
			if cur, ok := out[xi]; k > cur.n || ok && k == cur.n && copied[cur.from] && !copied[yi] {
				out[xi] = lsCopy{from: yi, lines: x.idx[k-1] + 1, n: k}
			}
		}
	}
	return out
}

// lsBlankCopied is the text to parse: the copied lines emptied, the rest untouched, so line
// numbers stay those of the file.
func lsBlankCopied(data []byte, c lsCopy) []byte {
	lines := strings.Split(string(data), "\n")
	for i := 0; i < c.lines && i < len(lines); i++ {
		lines[i] = ""
	}
	return []byte(strings.Join(lines, "\n"))
}

// lsCopiedNotes adds, to each source that began with another's records, one note at the
// line where the copy ends.
func lsCopiedNotes(b *lsBundle, inputs []lsInput, copies map[int]lsCopy) {
	for xi, c := range copies {
		lines := strings.Split(string(inputs[xi].Data), "\n")
		ts := 0.0
		for i := c.lines - 1; i >= 0 && ts == 0; i-- {
			if m := lsPGLine.FindString(lines[i]); m != "" {
				if t, err := time.Parse("2006-01-02 15:04:05.999999999 MST", strings.TrimSpace(strings.SplitN(m, " [", 2)[0])); err == nil {
					ts = float64(t.UnixNano())/1e9 + inputs[xi].Offset
				}
			}
		}
		from := lsNode(b, c.from)
		b.Sources[xi].CopiedFrom, b.Sources[xi].CopiedLines = from, c.lines
		b.Events = append(b.Events, lsEvent{Src: xi, TS: ts, Line: c.lines, Class: lsClassOther, Sev: lsSevInfo, Label: lsLabelCopiedLog,
			Message: fmt.Sprintf("Lines 1–%d of this file (%d records) are %s's, copied with its data directory", c.lines, c.n, from),
			Peer:    from,
			Meaning: "pg_basebackup and pg_rewind copy the data directory, and the log directory with it: this server's log file began with " + from +
				"'s records, stamps and process ids unchanged. They were written on " + from + " and are read there; here they are left out, so this lane shows only what this server wrote."})
	}
}

// ------------------------------------------------------------------ creating a cluster

// lsPGCreation is the window in which a Patroni cluster was being created: from the leader
// bootstrapping it to the last member built from it, and half a minute to settle. Inside it
// there is no primary for a moment, replication slots do not exist yet and streams start and
// fail: what creating a cluster looks like, not incidents. Zero when the logs do not cover a
// creation.
func lsPGCreation(b *lsBundle) (float64, float64) {
	lo := 0.0
	for _, e := range b.Events {
		if e.Label == "Patroni: created the cluster" {
			lo = e.TS
			break
		}
	}
	if lo == 0 {
		return 0, 0
	}
	hi := lo + 30
	for _, e := range b.Events {
		if e.Label == "Patroni: rebuilding this member from the leader" && e.TS >= lo && e.TS < lo+600 && e.TS+30 > hi {
			hi = e.TS + 30
		}
	}
	return lo - 1, hi
}

// lsCreationWindow is the creation window of whatever cluster the bundle holds.
func lsCreationWindow(b *lsBundle) (float64, float64) {
	if lo, hi := lsMongoCreation(b); lo != 0 {
		return lo, hi
	}
	if lo, hi := lsPGCreation(b); lo != 0 {
		return lo, hi
	}
	if lo, hi := lsGaleraCreation(b); lo != 0 {
		return lo, hi
	}
	if lo, hi := lsValkeyClusterCreation(b); lo != 0 {
		return lo, hi
	}
	return lsGRCreation(b)
}

// lsGRCreation is a Group Replication group being created: from its first view (view id
// ending in ":1", the group's first incarnation, or MySQL Shell's
// __mysql_innodb_cluster_creating_cluster__ channel) to the last member's first "declared
// online" within fifteen minutes. Shell's instance probes, the clones that seed the other
// members, their restarts and the members' disagreement while they join are how a group is
// built, not an outage.
var lsGRFirstView = regexp.MustCompile(`^view \d+:1:|on view \d+:1\.`)

func lsGRCreation(b *lsBundle) (float64, float64) {
	lo := 0.0
	for _, e := range b.Events {
		if !lsSrcIs(b, e.Src, lsFlavourGroupRepl) {
			continue
		}
		if strings.Contains(e.Message, "__mysql_innodb_cluster_creating_cluster__") || lsGRFirstView.MatchString(e.Message) {
			lo = e.TS
			break
		}
	}
	if lo == 0 {
		return 0, 0
	}
	hi := lo
	first := map[int]bool{}
	for _, e := range b.Events {
		if e.TS < lo || e.TS > lo+900 || first[e.Src] || !lsSrcIs(b, e.Src, lsFlavourGroupRepl) {
			continue
		}
		if e.Label == "Online in the group" {
			first[e.Src] = true
			if e.TS > hi {
				hi = e.TS
			}
		}
	}
	return lo - 1, hi + 5
}

// lsValkeyClusterCreation is `valkey-cli --cluster create`: it hands out config epochs with
// CLUSTER SET-CONFIG-EPOCH, which nothing else does. The window runs from the first server
// start before that to the last node's first "cluster state ok" or finished replica sync within two minutes (a create takes seconds; a longer window would swallow a real outage that follows), so
// the minority-partition and uncovered-slot lines of a cluster being assembled, and each
// replica's first full copy, are not read as an outage.
func lsValkeyClusterCreation(b *lsBundle) (float64, float64) {
	set := 0.0
	for _, e := range b.Events {
		if strings.Contains(e.Message, "via CLUSTER SET-CONFIG-EPOCH") {
			set = e.TS
			break
		}
	}
	if set == 0 {
		return 0, 0
	}
	lo := set
	for _, e := range b.Events {
		if e.Label == "Ready — accepting connections" && e.TS <= set && set-e.TS <= 300 && e.TS < lo {
			lo = e.TS
		}
	}
	hi := set
	first := map[int]bool{}
	for _, e := range b.Events {
		if e.TS < set || e.TS > set+120 || first[e.Src] {
			continue
		}
		if e.Label == "Replica finished syncing" || (e.Label == "Cluster state OK — serving again" && e.Code == "M") {
			first[e.Src] = true
			if e.TS > hi {
				hi = e.TS
			}
		}
	}
	return lo - 1, hi + 5
}

// lsGaleraCreation is a Galera cluster's creation: from the bootstrap to the last first
// member to report itself synced, when that is within fifteen minutes. The donor serving a
// joiner its first SST, and the joiner receiving it, are creating the cluster, not an outage.
func lsGaleraCreation(b *lsBundle) (float64, float64) {
	lo := 0.0
	for _, e := range b.Events {
		if e.Label == "Bootstrapped a new cluster" {
			lo = e.TS
			break
		}
	}
	if lo == 0 {
		return 0, 0
	}
	hi := lo
	first := map[int]bool{}
	for _, e := range b.Events {
		if e.TS < lo || e.TS > lo+900 || first[e.Src] {
			continue
		}
		if e.Label == "Synced and serving" || e.Label == "Member synced with group" {
			first[e.Src] = true
			if e.TS > hi {
				hi = e.TS
			}
		}
	}
	return lo - 1, hi + 5
}

// lsPGCreationFindings turns what creating the cluster did into notes about it.
func lsPGCreationFindings(b *lsBundle, out []lsFinding) []lsFinding {
	lo, hi := lsPGCreation(b)
	if lo == 0 {
		return out
	}
	at := map[int]float64{}
	for _, e := range b.Events {
		at[e.No] = e.TS
	}
	for i := range out {
		f := &out[i]
		if f.ID != "pg-no-primary" && f.ID != "pg-repl-broken" {
			continue
		}
		inside := len(f.Events) > 0
		for _, n := range f.Events {
			if t := at[n]; t < lo || t > hi {
				inside = false
			}
		}
		if inside {
			f.Sev = lsSevInfo
			f.Title = "While the cluster was being created: " + strings.ToLower(f.Title[:1]) + f.Title[1:]
			f.Advice = "Part of creating the cluster (" + lsClock(lo+1) + "): the leader bootstraps, the replicas are built from it and their slots appear as they connect. Not an incident."
		}
	}
	return out
}

// lsGRCreationFindings lowers what building a group did, when all of its evidence lies in the
// creation window: MySQL Shell seeding each new member with a clone, and the members seeing
// different views while each joins, are how an InnoDB Cluster is made.
func lsGRCreationFindings(b *lsBundle, out []lsFinding) []lsFinding {
	lo, hi := lsGRCreation(b)
	what := "group"
	if lo == 0 {
		// A Galera cluster's creation reads the same way: the bootstrap, the joiners'
		// first state transfers, and their views disagreeing while each comes in.
		if lo, hi = lsGaleraCreation(b); lo == 0 {
			return out
		}
		what = "cluster"
	}
	at := map[int]float64{}
	for _, e := range b.Events {
		at[e.No] = e.TS
	}
	for i := range out {
		f := &out[i]
		switch f.ID {
		case "gr-clone", "disagreement", "bootstrap", "sst", "ist":
		default:
			continue
		}
		// Two members bootstrapping is two clusters, whenever it happens.
		if f.Sev == lsSevBad && f.ID == "bootstrap" {
			continue
		}
		// A finding with no cited records (the disagreement is about phases) is inside when
		// its span is.
		inside := len(f.Events) > 0 || f.Until == 0 || f.Until <= hi
		for _, n := range f.Events {
			if t := at[n]; t < lo || t > hi {
				inside = false
			}
		}
		if inside && f.At >= lo && f.At <= hi {
			f.Sev = lsSevInfo
			f.Title = "While the " + what + " was being created: " + strings.ToLower(f.Title[:1]) + f.Title[1:]
			f.Advice = "Part of creating the " + what + " (" + lsClock(lo+1) + " to " + lsClock(hi-5) + "), not an incident."
		}
	}
	return out
}
