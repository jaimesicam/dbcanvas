package main

import (
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// opsbackup.go: the Backups tab of Operator Summary. Which backups were due, what became of each, and the
// newest moment every cluster can be put back to. For all operators: the shapes of their resources differ,
// the questions do not.
//
//	opsbackupcron.go   when a schedule was due
//	opsbackupruns.go   the backups and restores of the capture, why one failed, its storage and Secret
//	opsbackupsched.go  the schedules, each expected run matched with what happened
//	opsbackuppitr.go   the newest restorable point and how far point-in-time recovery reaches

const (
	opsRunOK      = "succeeded"
	opsRunFailed  = "failed"
	opsRunRunning = "running"
	opsRunMissed  = "missed"
	opsRunUnknown = "unknown"
)

// opsBackupView is the Backups tab: GET /api/opsummary/backups.
type opsBackupView struct {
	Lead      string              `json:"lead"` // one sentence for the whole
	Tone      string              `json:"tone"`
	Newest    []opsRestorePoint   `json:"newest"` // one per cluster
	PITR      []opsPITR           `json:"pitr"`   // one per cluster
	Schedules []opsBackupSchedule `json:"schedules"`
	Runs      []opsBackupRun      `json:"runs"` // newest first; missed ones too, and restores
	Storages  []opsBackupStorage  `json:"storages"`
	Notes     []string            `json:"notes"` // what the capture does not hold
	At        int64               `json:"at"`    // the capture
}

// opsRestorePoint is the newest point a cluster can be restored to.
type opsRestorePoint struct {
	Cluster string    `json:"cluster"`
	At      int64     `json:"at,omitempty"` // 0: none
	Backup  string    `json:"backup,omitempty"`
	PITR    int64     `json:"pitr,omitempty"` // how far point-in-time recovery reaches
	Text    string    `json:"text"`
	Tone    string    `json:"tone"`
	Cite    *opsCite  `json:"cite,omitempty"`
	Trust   string    `json:"trust"`
	Base    int64     `json:"base,omitempty"`   // the moment the backup itself holds
	Oldest  int64     `json:"oldest,omitempty"` // the oldest backup still there
	Obj     *opsRef   `json:"obj,omitempty"`    // the backup
	Cites   []opsCite `json:"cites,omitempty"`
	Why     string    `json:"why,omitempty"` // what makes it worse than good
}

type opsBackupRun struct {
	Obj      opsRef    `json:"obj"`
	Cluster  string    `json:"cluster,omitempty"`
	Schedule string    `json:"schedule,omitempty"`
	State    string    `json:"state"`          // succeeded | failed | running | missed | unknown
	Said     string    `json:"said,omitempty"` // the operator's own word
	Start    int64     `json:"start,omitempty"`
	End      int64     `json:"end,omitempty"`
	Storage  string    `json:"storage,omitempty"`
	Reason   string    `json:"reason,omitempty"` // of a failure, in one line
	Restore  bool      `json:"restore,omitempty"`
	Cites    []opsCite `json:"cites,omitempty"`

	ID         string  `json:"id"`
	Trust      string  `json:"trust"`
	Due        int64   `json:"due,omitempty"`    // the time it was expected
	Type       string  `json:"type,omitempty"`   // full, incremental, logical …
	Dest       string  `json:"dest,omitempty"`   // where it was written
	Size       string  `json:"size,omitempty"`   // as the operator says it
	Point      int64   `json:"point,omitempty"`  // the moment its data is from
	Reach      int64   `json:"reach,omitempty"`  // latest restorable time, as the operator records it
	From       string  `json:"from,omitempty"`   // of a restore: the backup it was from
	To         string  `json:"to,omitempty"`     // of a restore: the moment or transaction asked for
	Secret     string  `json:"secret,omitempty"` // the storage's
	SecretHow  string  `json:"secretState,omitempty"`
	SecretWhy  string  `json:"secretWhy,omitempty"`
	StorageBad string  `json:"storageBad,omitempty"` // "the cluster defines no storage of this name"
	Job        *opsRef `json:"job,omitempty"`
	Removed    bool    `json:"removed,omitempty"` // its schedule is no longer set
}

func init() {
	opsRoutes = append(opsRoutes, apiRoute{Method: "GET", Path: "/api/opsummary/backups", Group: gOpSum, Handler: m((*App).handleOpsBackups),
		Summary: "The backups of a capture: the newest point each cluster can be restored to, how far point-in-time recovery reaches, every schedule with its expected runs and what became of them, restores and storages. ?src=dump:<id>, ?cluster=."})
}

func (a *App) handleOpsBackups(w http.ResponseWriter, r *http.Request) {
	c, ok := a.opsFor(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, c.Backups().pick(c, c.opsPick(r)))
}

// pick is the view for one cluster.
func (v *opsBackupView) pick(c *opsCase, id string) *opsBackupView {
	p := &opsBackupView{At: v.At, Notes: opsSome(v.Notes),
		Newest:    opsPicked(v.Newest, id, func(x opsRestorePoint) string { return x.Cluster }),
		PITR:      opsPicked(v.PITR, id, func(x opsPITR) string { return x.Cluster }),
		Schedules: opsPicked(v.Schedules, id, func(x opsBackupSchedule) string { return x.Cluster }),
		Runs:      opsPicked(v.Runs, id, func(x opsBackupRun) string { return x.Cluster }),
		Storages:  opsPicked(v.Storages, id, func(x opsBackupStorage) string { return x.Cluster })}
	p.Lead, p.Tone = opsBackupLead(c, p)
	return p
}

// opsBk is the work of reading one capture's backups.
type opsBk struct {
	c        *opsCase
	clusters []*opsBkCluster
	runs     []*opsBkRun
	podFile  map[string][]string // "<ns>/<pod>" → its logs
	missing  map[string]opsCite  // "<ns>/<secret>" → where the capture says it is not found
	extra    *opsExtra
	ops      []opsBkOpLog
}

// opsBkCluster is a cluster with the resource its backups are configured in.
type opsBkCluster struct {
	*opsCluster
	o   *opsObj // the cluster's own resource
	db  *opsObj // the one beneath it: the operator's under Everest's, Crunchy's under Percona's
	eng string  // of the resource that takes the backups
}

type opsBkRun struct {
	opsBackupRun
	o       *opsObj
	cl      *opsBkCluster
	created int64
	jobName string
	ancest  string // the schedule it names
}

func opsBackupsOf(c *opsCase) *opsBackupView {
	b := &opsBk{c: c, podFile: map[string][]string{}, extra: opsExtraOf(c.Files)}
	for i := range c.clusters {
		cl := &opsBkCluster{opsCluster: &c.clusters[i], eng: c.clusters[i].Engine}
		if cl.Obj != nil {
			cl.o = c.ByRef(cl.Obj)
			for _, x := range c.Objs {
				if x != cl.o && k8sIsDatabaseKind(x.Kind) && opsOwnedBy(x, cl.o) {
					cl.db = x
				}
			}
			if cl.eng == "everest" && cl.db == nil { // a capture without owner references
				for _, x := range c.Objs {
					if x != cl.o && k8sIsDatabaseKind(x.Kind) && x.Metadata.Namespace == cl.NS && x.Metadata.Name == cl.Obj.Name {
						cl.db = x
					}
				}
			}
			if cl.eng == "everest" && cl.db != nil {
				cl.eng = opsEngines[strings.ToLower(cl.db.Kind)]
			}
		}
		b.clusters = append(b.clusters, cl)
	}
	for f := range c.Files {
		p := strings.Split(f, "/")
		if p[0] == "dbcanvas-extra" {
			continue
		}
		if len(p) == 3 && (p[2] == "logs.txt" || strings.HasSuffix(p[2], ".log")) || len(p) > 3 && (strings.Contains(p[2], "backrest_log") || p[2] == "pg_log") {
			b.podFile[p[0]+"/"+p[1]] = append(b.podFile[p[0]+"/"+p[1]], f)
		}
	}
	for _, l := range b.podFile {
		sort.Strings(l)
	}
	v := &opsBackupView{At: c.At.UnixMilli(), Notes: []string{}}
	b.readOperators()
	b.readRuns()
	v.Storages = b.storages()
	b.reasons(v.Storages)
	v.Schedules = b.schedules()
	for _, r := range b.runs {
		v.Runs = append(v.Runs, r.opsBackupRun)
	}
	v.Runs = append(v.Runs, opsMissedRuns(v.Schedules)...)
	sort.SliceStable(v.Runs, func(i, j int) bool { return opsRunAt(v.Runs[i]) > opsRunAt(v.Runs[j]) })
	for _, cl := range b.clusters {
		if cl.o == nil {
			continue
		}
		p := b.pitr(cl)
		v.PITR = append(v.PITR, p)
		v.Newest = append(v.Newest, b.newest(cl, p, v.Schedules))
		if why := b.unread(cl); why != "" {
			v.Notes = append(v.Notes, cl.Label+": "+why)
		}
	}
	v.Newest, v.PITR, v.Schedules, v.Runs, v.Storages = opsSome(v.Newest), opsSome(v.PITR), opsSome(v.Schedules), opsSome(v.Runs), opsSome(v.Storages)
	v.Lead, v.Tone = opsBackupLead(c, v)
	return v
}

func opsRunAt(r opsBackupRun) int64 {
	if r.Start > 0 {
		return r.Start
	}
	return r.Due
}

// opsBackupLead is the tab in one sentence.
func opsBackupLead(c *opsCase, v *opsBackupView) (string, string) {
	if len(v.Newest) == 0 {
		return "There is no database resource in this capture to have backups.", "none"
	}
	label := func(id string) string {
		if cl := c.Cluster(id); cl != nil {
			return cl.Label
		}
		return id
	}
	failed, missed := 0, 0
	for _, r := range v.Runs {
		switch {
		case r.Restore:
		case r.State == opsRunFailed:
			failed++
		case r.State == opsRunMissed:
			missed++
		}
	}
	var say []string
	rank := map[string]int{"none": 0, "good": 1, "warn": 2, "bad": 3}
	tone := "none"
	for _, n := range v.Newest {
		if rank[n.Tone] > rank[tone] {
			tone = n.Tone
		}
	}
	if len(v.Newest) == 1 {
		n := v.Newest[0]
		if n.At > 0 {
			say = append(say, label(n.Cluster)+" can be restored to "+opsBkSay(n.At))
		} else {
			say = append(say, strings.TrimSuffix(n.Text, "."))
		}
	} else {
		var none []string
		for _, n := range v.Newest {
			if n.At == 0 {
				none = append(none, label(n.Cluster))
			}
		}
		if len(none) == 0 {
			say = append(say, fmt.Sprintf("All %d clusters can be restored", len(v.Newest)))
		} else {
			say = append(say, "No restorable point is known for "+opsBkAnd(none))
		}
	}
	if failed > 0 {
		say = append(say, fmt.Sprintf("%d %s failed", failed, plural(failed, "backup", "backups")))
	}
	if missed > 0 {
		say = append(say, fmt.Sprintf("%d scheduled %s not run", missed, plural(missed, "backup did", "backups did")))
	}
	if (failed > 0 || missed > 0) && rank[tone] < rank["warn"] {
		tone = "warn"
	}
	return strings.Join(say, ". ") + ".", tone
}

// unread says when the list of backups itself is not in the capture.
func (b *opsBk) unread(cl *opsBkCluster) string {
	if cl.eng == "pgo" || cl.eng == "" {
		return ""
	}
	for _, r := range b.runs {
		if r.cl == cl {
			return ""
		}
	}
	for f := range b.c.Files {
		if path.Dir(f) == cl.NS && strings.Contains(path.Base(f), "backups.") {
			return "" // the file is there, and empty
		}
	}
	for _, l := range strings.Split(string(b.c.Files["errors.txt"]), "\n") {
		if l = strings.ToLower(l); strings.Contains(l, "backups") && (strings.Contains(l, "forbidden") || strings.Contains(l, "get ") || strings.Contains(l, "cannot list")) {
			return "the collector could not read the list of backups"
		}
	}
	return ""
}

// ---------------------------------------------------------------- times

var opsBkLayouts = []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999-0700", "2006-01-02 15:04:05.999999999-07:00", "2006-01-02 15:04:05.999999999-07",
	"2006-01-02T15:04:05.999999999-0700", "2006-01-02 15:04:05", "2006/01/02 15:04:05", "2006-01-02T15:04:05"}

// opsBkTime reads the forms the operators, pgBackRest and PostgreSQL write; without a zone it is UTC.
func opsBkTime(s string) int64 {
	s = strings.TrimSuffix(strings.TrimSpace(s), " UTC")
	if s == "" || s == `\N` {
		return 0
	}
	for _, l := range opsBkLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}

// opsBkSay is a moment inside a sentence; the page puts it in its zone.
func opsBkSay(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04:05 UTC") }

func opsBkSpan(ms int64) string {
	d := time.Duration(ms) * time.Millisecond
	n, one, many := 0, "", ""
	switch {
	case d < time.Minute:
		return "less than a minute"
	case d < 90*time.Minute:
		n, one, many = int(d.Minutes()), "minute", "minutes"
	case d < 48*time.Hour:
		n, one, many = int(d.Hours()), "hour", "hours"
	default:
		n, one, many = int(d.Hours()/24), "day", "days"
	}
	return fmt.Sprintf("%d %s", n, plural(n, one, many))
}

// clusterNamed finds the cluster a backup, a restore or a schedule names.
func (b *opsBk) clusterNamed(ns, name string, o *opsObj) *opsBkCluster {
	i := slices.IndexFunc(b.clusters, func(cl *opsBkCluster) bool {
		return cl.o != nil && cl.NS == ns && (cl.Obj.Name == name || cl.db != nil && cl.db.Metadata.Name == name)
	})
	if i < 0 && name == "" && o != nil {
		id := b.c.ClusterOf(o.Ref())
		i = slices.IndexFunc(b.clusters, func(cl *opsBkCluster) bool { return id != "" && cl.ID == id })
	}
	if i < 0 {
		return nil
	}
	return b.clusters[i]
}

// ---------------------------------------------------------------- when something was made

// opsBkOpLog is what an operator's log says about the objects it looks after.
type opsBkOpLog struct {
	file    string
	first   map[string]int64 // "<kind>/<ns>/<name>" → its first line about it
	begun   bool             // the log goes back to the operator's start
	start   int64            // its first line about an object
	taken   []opsTaken       // schedules it took up
	jobs    map[string]bool  // "<ns>/<cluster>" whose schedules are logged at all
	errLine map[string]int   // "<ns>/<cluster>" → the last reconcile that ended in an error
	errAt   map[string]int64
	held    map[string]opsHeld // "<ns>/<backup>" → the last time it was held back
}

type opsTaken struct {
	key, name, expr string // key: "<ns>/<cluster>"; name has a hash in front
	at              int64
	line            int
}

type opsHeld struct {
	line int
	why  string
}

var (
	opsOpTaken  = regexp.MustCompile(`"name": ?"([^"]+)", "schedule": ?"([^"]+)"`)
	opsOpStatus = regexp.MustCompile(`"clusterStatus": ?"([^"]+)"`)
)

// readOperators reads the operators' logs once.
func (b *opsBk) readOperators() {
	for _, p := range b.c.Kind("Pod") {
		if !opsIsOperator(p) {
			continue
		}
		for _, f := range b.podFile[p.Metadata.Namespace+"/"+p.Metadata.Name] {
			l := opsBkOpLog{file: f, first: map[string]int64{}, jobs: map[string]bool{}, errLine: map[string]int{}, errAt: map[string]int64{}, held: map[string]opsHeld{}}
			opsEachLine(b.c.Files[f], []string{`"namespace":`, "leader lease"}, func(n int, line string) {
				if strings.Contains(line, "acquire leader lease") {
					l.begun = true
				}
				kind, ns, name := opsOpObject(line)
				if name == "" {
					return
				}
				ts, _, _ := strings.Cut(line, "\t")
				at := opsBkTime(ts)
				if at == 0 {
					return
				}
				if l.start == 0 {
					l.start = at
				}
				id := strings.ToLower(kind) + "/" + ns + "/" + name
				if _, ok := l.first[id]; !ok {
					l.first[id] = at
				}
				key := ns + "/" + name
				switch {
				case strings.Contains(line, "add new job"):
					l.jobs[key] = true
				case strings.Contains(line, "Creating or updating backup job"):
					l.jobs[key] = true
					if t := opsOpTaken.FindStringSubmatch(line); t != nil {
						l.taken = append(l.taken, opsTaken{key, t[1], t[2], at, n})
					}
				case strings.Contains(line, "Reconciler error"):
					l.errLine[key], l.errAt[key] = n, at
				case strings.Contains(line, "Suspending backup job"):
					h := opsHeld{line: n}
					if s := opsOpStatus.FindStringSubmatch(line); s != nil {
						h.why = s[1]
					}
					l.held[key] = h
				}
			})
			b.ops = append(b.ops, l)
		}
	}
}

// opsOpObject reads `"PerconaXtraDBCluster": {"name":"cluster1","namespace":"pxc"}` of an operator's line.
func opsOpObject(line string) (kind, ns, name string) {
	pre, rest, ok := strings.Cut(line, `": {"name":"`)
	if !ok {
		return "", "", ""
	}
	name, rest, _ = strings.Cut(rest, `","namespace":"`)
	ns, _, ok = strings.Cut(rest, `"`)
	if !ok || strings.Contains(name, `"`) {
		return "", "", ""
	}
	return pre[strings.LastIndexByte(pre, '"')+1:], ns, name
}

// opsNameStamp is the time some operators put into a backup's name or destination.
var opsNameStamp = regexp.MustCompile(`-(20\d{12})(?:-|$)`)
var opsDestStamp = regexp.MustCompile(`(20\d\d-\d\d-\d\d)[-T](\d\d:\d\d:\d\d)`)

// born is when an object was made. The newer collector leaves the creation time out, so what else tells it
// is asked in turn; exact is false where the object can be older.
func (b *opsBk) born(o *opsObj) (at int64, exact bool) {
	if o == nil {
		return 0, false
	}
	if at = o.Created(); at > 0 {
		return at, true
	}
	ns, name := o.Metadata.Namespace, o.Metadata.Name
	if x := b.extra.Obj(o.Kind, ns, name); x != nil && opsBkTime(x.Created) > 0 {
		return opsBkTime(x.Created), true
	}
	if m := opsNameStamp.FindStringSubmatch(name); m != nil {
		if t, err := time.Parse("20060102150405", m[1]); err == nil {
			return t.UnixMilli(), true
		}
	}
	if m := opsDestStamp.FindStringSubmatch(o.Str("status.destination")); m != nil {
		if t := opsBkTime(m[1] + " " + m[2]); t > 0 {
			return t, true
		}
	}
	first := func(t int64) {
		if t > 0 && (at == 0 || t < at) {
			at = t
		}
	}
	for _, p := range []string{"status.startTime", "status.start", "status.startedAt"} {
		first(opsBkTime(o.Str(p)))
	}
	if at > 0 {
		return at, false
	}
	id := strings.ToLower(o.Kind) + "/" + ns + "/" + name
	for _, l := range b.ops {
		first(l.first[id])
	}
	for _, e := range b.c.Events(o) {
		first(opsMS(e.First))
	}
	for _, cd := range opsList(o.Get("status.conditions")) {
		first(opsBkTime(opsText1(cd["lastTransitionTime"])))
	}
	if k8sIsDatabaseKind(o.Kind) {
		cl := b.c.ClusterOf(o.Ref())
		for _, p := range b.c.Kind("Pod") {
			if cl != "" && b.c.ClusterOf(p.Ref()) == cl {
				first(opsBkTime(p.Str("status.startTime")))
			}
		}
	}
	return at, false
}

// kids are the objects of a kind that name o as their owner. The newer collector gives no uid to join by.
func (b *opsBk) kids(o *opsObj, kind string) (out []*opsObj) {
	if o == nil {
		return nil
	}
	for _, x := range b.c.Kind(kind) {
		if opsOwnedBy(x, o) {
			out = append(out, x)
		}
	}
	return out
}

func opsOwnedBy(x, o *opsObj) bool {
	for _, ow := range x.Metadata.OwnerReferences {
		if ow.Kind == o.Kind && ow.Name == o.Metadata.Name && x.Metadata.Namespace == o.Metadata.Namespace {
			return true
		}
	}
	return false
}
