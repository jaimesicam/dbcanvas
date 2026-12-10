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
	out := map[int]lsCopy{}
	for xi, x := range pg {
		for yi, y := range pg {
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
			if k > out[xi].n {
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
	return lsPGCreation(b)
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
