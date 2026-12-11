package main

// logsummary_pg_backup.go — PostgreSQL base backups, as far as the server's log shows them.
//
// Measured on PostgreSQL 19 under Patroni (lab-pg, 2026-12-11), pg_basebackup -c fast: on the
// primary, on a standby, on two standbys at once and on the primary and a standby at once.
// A backup leaves one trace, on the server it copies: the checkpoint it asks for ("checkpoint
// starting: fast force wait") or, on a standby, the restartpoint ("restartpoint starting: fast
// force wait"). Nothing at its end, nothing on the other members. And a standby can only
// restart at a checkpoint the primary has written since its last one: the two standby backups
// at 03:16:46, a minute after the previous one with no checkpoint on the primary in between,
// left no line at all.

import (
	"fmt"
	"strings"
)

const lsLabelPGBackupCkpt = "Checkpoint for a backup (or a manual CHECKPOINT)"

// lsFindingPGBackups — the backups the log shows starting, outside the cluster's creation.
func lsFindingPGBackups(b *lsBundle) []lsFinding {
	clo, chi := lsCreationWindow(b)
	var ev []lsEvent
	for _, e := range b.Events {
		if e.Label != lsLabelPGBackupCkpt || (clo != 0 && e.TS >= clo && e.TS <= chi) || lsPGCkptForRoleChange(b, e) {
			continue
		}
		ev = append(ev, e)
	}
	if len(ev) == 0 {
		return nil
	}
	// A backup's end, where the log shows it: pgBackRest as archive_command logs the backup
	// history file pg_backup_stop writes, and pgBackRest's own log has each run's start. With
	// either, a checkpoint that began no backup is a manual CHECKPOINT and is said to be one
	// (lab-pgx: 3 backups among 32 checkpoints, the rest a script's CHECKPOINTs).
	if bk, manual, ok := lsPGSplitBackups(b, ev); ok {
		if len(bk) == 0 {
			return nil
		}
		var parts []string
		for _, x := range bk {
			p := fmt.Sprintf("%s at %s", lsNode(b, x.c.Src), lsVKTime(x.c.TS))
			if x.end > 0 {
				p += fmt.Sprintf(", done in %s", lsDur(x.end-x.c.TS))
			}
			parts = append(parts, p)
		}
		d := "Backups the server's log shows, from the checkpoint each began with to the backup history file archived at its end (UTC): " + strings.Join(parts, "; ") + "."
		if manual > 0 {
			d += fmt.Sprintf(" %d other checkpoint(s) asked for the same way began no backup: those were manual CHECKPOINTs.", manual)
		}
		var cite []lsEvent
		for _, x := range bk {
			cite = append(cite, x.c)
		}
		return []lsFinding{{
			ID: "pg-backups", Sev: lsSevInfo,
			Title:  fmt.Sprintf("%d backup(s)", len(bk)),
			Detail: d,
			Advice: "A backup is not an incident. Its cost is the checkpoint it forces (a fast one writes every dirty page at once) and the read I/O of the copy; the backup tool's own log is the record of the runs that failed, which leave nothing here.",
			At:     bk[0].c.TS, Sources: lsSrcSet(cite), Events: lsEventNos(cite, 8),
		}}
	}
	var parts, over []string
	for i, e := range ev {
		role := "primary"
		if strings.Contains(e.Message, "restartpoint") {
			role = "standby"
		}
		parts = append(parts, fmt.Sprintf("%s (%s) at %s", lsNode(b, e.Src), role, lsVKTime(e.TS)))
		if i > 0 && e.TS-ev[i-1].TS <= 5 && e.Src != ev[i-1].Src {
			prev := "primary"
			if strings.Contains(ev[i-1].Message, "restartpoint") {
				prev = "standby"
			}
			what := "two at once"
			switch {
			case prev != role:
				what = "the primary and a standby at once"
			case role == "standby":
				what = "two standbys at once"
			}
			over = append(over, fmt.Sprintf("%s and %s, %s", lsNode(b, ev[i-1].Src), lsNode(b, e.Src), what))
		}
	}
	d := "Checkpoints asked for and waited on, the way a base backup starts (UTC): " + strings.Join(parts, "; ") + "."
	if len(over) > 0 {
		d += " Together: " + strings.Join(over, "; ") + "."
	}
	d += " The log shows a backup's start only, on the server it copied, and cannot tell it from a manual CHECKPOINT."
	return []lsFinding{{
		ID: "pg-backups", Sev: lsSevInfo,
		Title:  fmt.Sprintf("%d backup start(s), or manual checkpoints", len(ev)),
		Detail: d,
		Advice: "A backup is not an incident. Its cost is the checkpoint it forces (a fast one writes every dirty page at once) and the read I/O of the copy. Taken from a standby it costs the primary nothing, but a standby backup only restarts at a checkpoint the primary has already written, and one taken soon after another leaves no line here at all — the backup tool's own log (pgBackRest's, the job's) is the record of every run, its duration and its result.",
		At:     ev[0].TS, Sources: lsSrcSet(ev), Events: lsEventNos(ev, 8),
	}}
}

// lsPGCkptForRoleChange: the checkpoint belongs to something else the cluster was doing — a
// promotion (Patroni checkpoints right after one), a demotion or switchover, or a member being
// built from a base backup (a backup, but of a member, and the rebuild findings say so).
func lsPGCkptForRoleChange(b *lsBundle, c lsEvent) bool {
	for _, e := range b.Events {
		if e.TS < c.TS-60 || e.TS > c.TS+60 {
			continue
		}
		l := strings.ToLower(e.Label)
		if strings.Contains(l, "promot") || strings.Contains(l, "demot") || strings.Contains(l, "switchover") ||
			strings.Contains(l, "base backup") || strings.Contains(l, "new timeline") || e.Class == lsClassTransfer ||
			strings.Contains(e.Message, "created using basebackup") || strings.Contains(e.Message, "pg_rewind") {
			return true
		}
	}
	return false
}

type lsPGBackupSpan struct {
	c   lsEvent
	end float64
}

// lsPGSplitBackups sorts backup-style checkpoints into backups and manual CHECKPOINTs, when
// the bundle has something that says which: a backup history file archived after one, or a
// pgBackRest run starting at the same moment. ok is false when nothing in the bundle could.
func lsPGSplitBackups(b *lsBundle, ckpts []lsEvent) (bk []lsPGBackupSpan, manual int, ok bool) {
	var hist []lsEvent
	for _, e := range b.Events {
		if e.Label == lsLabelPGBRHistory {
			hist = append(hist, e)
		}
	}
	runs := lsPGBRRuns(b)
	if len(hist) == 0 && len(runs) == 0 {
		return nil, 0, false
	}
	isBk := map[int]float64{}
	for _, h := range hist {
		best := -1
		for i, c := range ckpts {
			if c.Src == h.Src && c.TS <= h.TS && (best < 0 || c.TS > ckpts[best].TS) {
				best = i
			}
		}
		if best >= 0 && h.TS-ckpts[best].TS < 3600 {
			isBk[best] = h.TS
		}
	}
	for i, c := range ckpts {
		if _, done := isBk[i]; done {
			continue
		}
		for _, r := range runs {
			if lsNode(b, r.src) == lsNode(b, c.Src) && c.TS >= r.start-5 && c.TS <= r.start+15 {
				isBk[i] = r.end
				break
			}
		}
	}
	for i, c := range ckpts {
		if end, y := isBk[i]; y {
			bk = append(bk, lsPGBackupSpan{c, end})
		} else {
			manual++
		}
	}
	return bk, manual, true
}
