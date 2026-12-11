package main

// logsummary_xtrabackup.go — Percona XtraBackup's own log, read beside the servers'.
//
// A backup leaves almost nothing in mysqld's error log. Measured on an InnoDB Cluster
// (Percona Server 9.7, lab-gr, 2026-12-11): a full xtrabackup on the primary, on a secondary,
// on two secondaries at once and on the primary and a secondary at once wrote ONE line per
// backup into the server's log — "No suitable 'keyring_component_metadata_query' service
// implementation found", when xtrabackup connected and asked about the keyring — and nothing
// at its end. Nothing on the other members. The writer that ran throughout saw no write
// slower than half a second.
//
// xtrabackup's own output says everything the server's log does not: when it started and
// ended, which lock it took (LOCK INSTANCE / LOCK TABLES FOR BACKUP, or FLUSH TABLES WITH
// READ LOCK, which stops every write) and for how long, how big the backup was, where it went
// and whether it completed. Uploaded beside the servers' logs it is a source of its own,
// named after the node in its file name ("innodb-1-xtrabackup.log"), with no lane state of
// its own beyond BACKUP while it runs: it is evidence about a node, not a node.
//
// 8.0 and later write MySQL's error-log header on every line ([Xtrabackup] subsystem), so
// the MySQL folder reads it. 2.4's unprefixed "xtrabackup: …" format is not read here.

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	pktEngineXtrabackup  = "xtrabackup"
	lsFlavourXtrabackup  = "xtrabackup"
	lsStateXBRunning     = "BACKUP"
	lsStateXBDone        = "BACKUP DONE"
	lsStateXBFailed      = "BACKUP FAILED"
	lsLabelXBStart       = "xtrabackup started"
	lsLabelXBDone        = "Backup completed OK"
	lsLabelXBFailed      = "xtrabackup failed"
	lsLabelXBLockTime    = "Time the server was locked for the backup"
	lsLabelXBFTWRL       = "FLUSH TABLES WITH READ LOCK — every write blocked"
	lsLabelXBKeyringSeen = "A backup tool connected (keyring query)"
)

// lsSniffXtrabackup: xtrabackup's banner, or its subsystem tag on most early lines.
func lsSniffXtrabackup(data string) bool {
	n, xb := 0, 0
	for _, line := range strings.SplitN(data, "\n", 60) {
		if strings.HasPrefix(line, "xtrabackup version ") {
			return true
		}
		if lsMySQLHeader.MatchString(line) {
			n++
			if strings.Contains(line, "[Xtrabackup]") {
				xb++
			}
		}
	}
	return n >= 3 && xb*2 > n
}

var lsXBNameNoise = regexp.MustCompile(`(?i)[-_.]?(xtrabackup|xbackup|backup|xb)([-_.]?\d+)?$`)

// lsXBNodeFromName is the node a backup log is about, from its file name: innodb-1-xtrabackup.log
// is innodb-1's. A file named only "xtrabackup.log" names no node.
func lsXBNodeFromName(name string) string {
	base := name
	if i := strings.LastIndexAny(base, "/\\"); i >= 0 {
		base = base[i+1:]
	}
	if i := strings.Index(base, "."); i > 0 {
		base = base[:i]
	}
	node := lsXBNameNoise.ReplaceAllString(base, "")
	if node == "" || strings.EqualFold(node, base) && lsXBNameNoise.MatchString(base) {
		return ""
	}
	return node
}

var lsXBRules = []lsRule{
	{substr: []string{"recognized client arguments"},
		class: lsClassBackup, sev: lsSevInfo, label: lsLabelXBStart,
		means: "xtrabackup's first line: the options it was run with. --backup is a backup, --prepare the step that makes one usable, --stream=xbstream one sent elsewhere instead of written to --target-dir."},
	{substr: []string{"Executing FLUSH TABLES WITH READ LOCK"},
		class: lsClassBackup, sev: lsSevWarn, label: lsLabelXBFTWRL,
		means: "The global read lock: every write on this server waits until UNLOCK TABLES, and on a Galera or Group Replication member the writes queued behind it hold the group back too. xtrabackup takes it only when the server has no backup locks (LOCK INSTANCE / LOCK TABLES FOR BACKUP) or when --no-backup-locks is set."},
	{substr: []string{"Executing LOCK INSTANCE FOR BACKUP", "Executing LOCK TABLES FOR BACKUP"},
		class: lsClassBackup, sev: lsSevInfo, label: "Backup lock taken",
		means: "A backup lock, not the global read lock: DDL and writes to non-InnoDB tables wait; InnoDB reads and writes carry on."},
	{substr: []string{"Total time Server is locked by"},
		class: lsClassBackup, sev: lsSevInfo, label: lsLabelXBLockTime,
		means: "How long the lock above was held: the window in which DDL (and, with FLUSH TABLES WITH READ LOCK, every write) had to wait."},
	{substr: []string{"Backup created in directory"},
		class: lsClassBackup, sev: lsSevInfo, label: "Backup written"},
	{substr: []string{"Backup size:"},
		class: lsClassBackup, sev: lsSevInfo, label: "Backup size"},
	{substr: []string{"MySQL binlog position"},
		class: lsClassBackup, sev: lsSevInfo, label: "Binary log position of the backup",
		means: "The point the backup is consistent at: where a replica built from it starts, and where point-in-time recovery begins."},
	{substr: []string{"completed OK!"},
		class: lsClassBackup, sev: lsSevOK, label: lsLabelXBDone},
}

// lsClassifyXtrabackup keeps the catalogue's records and every error; the thousands of
// "Copying"/"log scanned up to" lines are progress, not news.
func lsClassifyXtrabackup(r lsRecord) (lsEvent, bool) {
	e := lsEvent{
		TS: r.TS, Approx: r.Approx, Line: r.Line, Time: r.Time, Level: r.Level,
		Code: r.Code, Subsys: r.Subsys, Message: r.Text, Class: lsClassBackup, Sev: lsSevInfo,
	}
	if len(r.Body) > 0 {
		e.Detail = strings.Join(r.Body, "\n")
	}
	for _, rule := range lsXBRules {
		if lsRuleMatches(rule, r) {
			e.Class, e.Sev, e.Label, e.Meaning = rule.class, rule.sev, rule.label, rule.means
			switch e.Label {
			case lsLabelXBStart:
				e.State = lsStateXBRunning
			case lsLabelXBDone:
				e.State = lsStateXBDone
			}
			return e, true
		}
	}
	if strings.EqualFold(r.Level, "ERROR") || strings.Contains(r.Text, "failed") && strings.Contains(r.Text, "xtrabackup") {
		e.Sev, e.Label, e.State = lsSevBad, lsLabelXBFailed, lsStateXBFailed
		e.Meaning = "xtrabackup stopped with an error: this backup is not usable, whatever files it left in the target directory."
		return e, true
	}
	return lsEvent{}, false
}

// ------------------------------------------------------------------ the backups

type lsXBRun struct {
	src             int
	node            string
	start, end      float64
	ok, failed      bool
	lockSec         float64
	lockKnown       bool
	ftwrl           bool
	size            string
	target, mode    string
	cite            []lsEvent
	role            string
	fingerprintOnly bool
}

var (
	lsXBLockSec = regexp.MustCompile(`is: ([\d.]+) seconds`)
	lsXBSize    = regexp.MustCompile(`Backup size: ([\d.]+ \w+)`)
	lsXBTarget  = regexp.MustCompile(`--target-dir=(\S+)`)
)

// lsXBRuns reads every backup in the bundle: from xtrabackup's own logs, and, for a server
// whose backup log is not here, from the one line xtrabackup leaves in mysqld's log.
func lsXBRuns(b *lsBundle) []lsXBRun {
	var runs []lsXBRun
	covered := map[string][]float64{} // node → starts read from a backup log
	for _, s := range b.Sources {
		if s.Engine != pktEngineXtrabackup {
			continue
		}
		var cur *lsXBRun
		for _, e := range b.Events {
			if e.Src != s.Idx {
				continue
			}
			switch e.Label {
			case lsLabelXBStart:
				if cur != nil {
					runs = append(runs, *cur)
				}
				cur = &lsXBRun{src: s.Idx, node: lsNode(b, s.Idx), start: e.TS, mode: "backup"}
				if strings.Contains(e.Message+e.Detail, "--prepare") {
					cur.mode = "prepare"
				}
				if m := lsXBTarget.FindStringSubmatch(e.Message + " " + e.Detail); m != nil {
					cur.target = m[1]
				}
				cur.cite = append(cur.cite, e)
				covered[cur.node] = append(covered[cur.node], e.TS)
				continue
			}
			if cur == nil {
				continue
			}
			switch e.Label {
			case lsLabelXBFTWRL:
				cur.ftwrl = true
				cur.cite = append(cur.cite, e)
			case lsLabelXBLockTime:
				if m := lsXBLockSec.FindStringSubmatch(e.Message); m != nil {
					cur.lockSec, _ = strconv.ParseFloat(m[1], 64)
					cur.lockKnown = true
				}
			case "Backup size":
				if m := lsXBSize.FindStringSubmatch(e.Message); m != nil {
					cur.size = m[1]
				}
			case lsLabelXBDone:
				cur.ok, cur.end = true, e.TS
				cur.cite = append(cur.cite, e)
			case lsLabelXBFailed:
				cur.failed, cur.end = true, e.TS
				cur.cite = append(cur.cite, e)
			}
		}
		if cur != nil {
			runs = append(runs, *cur)
		}
	}
	for _, e := range b.Events {
		if e.Label != lsLabelXBKeyringSeen {
			continue
		}
		// A Galera donor runs xtrabackup for the SST it serves, and that connects the same
		// way: a state transfer, not a backup (s01, every donor).
		if lsXBDuringTransfer(b, e) {
			continue
		}
		node := lsNode(b, e.Src)
		seen := false
		for _, t := range covered[node] {
			if e.TS-t >= -5 && e.TS-t <= 5 {
				seen = true
			}
		}
		if !seen {
			runs = append(runs, lsXBRun{src: e.Src, node: node, start: e.TS, fingerprintOnly: true, mode: "backup", cite: []lsEvent{e}})
		}
	}
	for i := range runs {
		runs[i].role = lsXBRoleAt(b, runs[i].node, runs[i].start)
	}
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].start < runs[j].start })
	return runs
}

// lsXBRoleAt is what the server named node was doing when its backup began, from its own
// lane: primary, secondary, a Galera member's state.
func lsXBRoleAt(b *lsBundle, node string, t float64) string {
	for _, s := range b.Sources {
		if s.Engine == pktEngineXtrabackup || lsNode(b, s.Idx) != node {
			continue
		}
		for _, p := range b.Phases {
			if p.Src == s.Idx && p.From <= t && p.To >= t {
				switch {
				case p.Primary == "yes" || p.State == lsStatePrimaryM:
					return "primary"
				case p.Primary == "no" || p.State == lsStateSecondary || p.State == lsStateOnline:
					return "secondary"
				case p.State == lsStateUp || p.State == "UNKNOWN":
					return ""
				}
				return strings.ToLower(p.State)
			}
		}
	}
	return ""
}

// lsFindingBackups — the backups taken in this window: where, in which role, what they cost.
// A backup is not an incident; a failed one, or one that took the global read lock, is worth
// a warning.
func lsFindingBackups(b *lsBundle) []lsFinding {
	runs := lsXBRuns(b)
	var backups []lsXBRun
	for _, r := range runs {
		if r.mode == "backup" {
			backups = append(backups, r)
		}
	}
	if len(backups) == 0 {
		return nil
	}
	var parts []string
	var cite []lsEvent
	failed, ftwrl, inferred := 0, 0, 0
	for _, r := range backups {
		who := r.node
		if r.role != "" {
			who += " (" + r.role + ")"
		}
		var bits []string
		switch {
		case r.fingerprintOnly:
			inferred++
			bits = append(bits, "its start only, from the server's log")
		case r.end > 0:
			bits = append(bits, lsDur(r.end-r.start))
		}
		if r.lockKnown {
			lock := "backup lock"
			if r.ftwrl {
				lock = "FLUSH TABLES WITH READ LOCK"
			}
			bits = append(bits, fmt.Sprintf("%s held %s", lock, lsDur(r.lockSec)))
		} else if r.ftwrl {
			bits = append(bits, "took FLUSH TABLES WITH READ LOCK")
		}
		if r.ftwrl {
			ftwrl++
		}
		if r.size != "" {
			bits = append(bits, r.size)
		}
		switch {
		case r.failed:
			failed++
			bits = append(bits, "FAILED")
		case r.ok:
			bits = append(bits, "completed OK")
		case !r.fingerprintOnly:
			bits = append(bits, "no end in the log")
		}
		parts = append(parts, fmt.Sprintf("%s at %s, %s", who, lsVKTime(r.start), strings.Join(bits, ", ")))
		cite = append(cite, r.cite...)
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "UTC: %s.", strings.Join(parts, "; "))
	// Overlaps: two at once, and where.
	var over []string
	for i := 0; i < len(backups); i++ {
		for j := i + 1; j < len(backups); j++ {
			a, c := backups[i], backups[j]
			aEnd := a.end
			if aEnd == 0 {
				aEnd = a.start + 5
			}
			if c.start > aEnd || a.node == c.node {
				continue
			}
			what := "at once"
			switch {
			case a.role == "secondary" && c.role == "secondary":
				what = "two secondaries at once"
			case (a.role == "primary") != (c.role == "primary") && (a.role != "" && c.role != ""):
				what = "the primary and a secondary at once"
			}
			over = append(over, fmt.Sprintf("%s and %s, %s", a.node, c.node, what))
		}
	}
	if len(over) > 0 {
		fmt.Fprintf(&sb, " Overlapping: %s.", strings.Join(over, "; "))
	}
	// What the servers' logs said while they ran.
	var during []lsEvent
	for _, r := range backups {
		hi := r.end
		if hi == 0 {
			hi = r.start + 5
		}
		for _, e := range b.Events {
			if e.TS >= r.start && e.TS <= hi+1 && (e.Sev == lsSevWarn || e.Sev == lsSevBad) &&
				e.Class != lsClassBackup && e.Label != lsLabelXBKeyringSeen {
				during = append(during, e)
			}
		}
	}
	if len(during) == 0 {
		sb.WriteString(" No server logged a warning or an error while any of them ran.")
	} else {
		e := during[0]
		fmt.Fprintf(&sb, " %d warning(s) were logged while one ran — the first, %s on %s at %s — and whether that is the backup's doing the log cannot say.", len(during), e.Label, lsNode(b, e.Src), lsVKTime(e.TS))
	}
	sev := lsSevInfo
	title := fmt.Sprintf("%d backup(s) taken", len(backups))
	if failed > 0 {
		sev = lsSevWarn
		title = fmt.Sprintf("%d backup(s) taken, %d failed", len(backups), failed)
	} else if ftwrl > 0 {
		sev = lsSevWarn
		title = fmt.Sprintf("%d backup(s) taken, %d under the global read lock", len(backups), ftwrl)
	}
	adv := "A backup is not an incident. Its cost on the server is the lock and the I/O: a backup lock (LOCK INSTANCE / LOCK TABLES FOR BACKUP) holds DDL and non-InnoDB writes only, FLUSH TABLES WITH READ LOCK holds every write. On a Group Replication or Galera member, run it on a secondary so the primary's clients never wait on it."
	if inferred > 0 {
		adv += " Where only the server's line is here, upload xtrabackup's output too (the file it was redirected to, or the backup job's log) for its duration, lock time and result."
	}
	return []lsFinding{{
		ID: "mysql-backups", Sev: sev, Title: title, Detail: sb.String(), Advice: adv,
		At: backups[0].start, Until: backups[len(backups)-1].end,
		Sources: lsSrcSet(cite), Events: lsEventNos(cite, 8),
	}}
}

// lsXBDuringTransfer: the server was donating a state transfer when xtrabackup connected.
func lsXBDuringTransfer(b *lsBundle, e lsEvent) bool {
	for _, p := range b.Phases {
		if p.Src == e.Src && p.State == lsStateDonor && p.From-2 <= e.TS && p.To+2 >= e.TS {
			return true
		}
	}
	for _, o := range b.Events {
		if o.Src == e.Src && o.Class == lsClassTransfer && e.TS-o.TS >= -5 && e.TS-o.TS <= 60 {
			return true
		}
	}
	return false
}
