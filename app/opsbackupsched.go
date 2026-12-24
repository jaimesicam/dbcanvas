package main

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// opsbackupsched.go: every schedule, the times it was due, and what became of each. A run that is not
// there is "missed" only where the capture would show it if it had been: a kept number of backups, a
// Job history that is cut, or a schedule that may be younger than its cluster make it "unknown".

type opsBackupSchedule struct {
	ID        string    `json:"id"`
	Cluster   string    `json:"cluster,omitempty"`
	Name      string    `json:"name"`
	Kind      string    `json:"kind"` // resource (the operator runs it) | cronjob | scheduledbackup | hand (asked for by somebody, or by the operator to make a replica)
	Expr      string    `json:"expr,omitempty"`
	Words     string    `json:"words,omitempty"`
	Zone      string    `json:"zone,omitempty"`
	ZoneHow   string    `json:"zoneHow,omitempty"`
	Storage   string    `json:"storage,omitempty"`
	Type      string    `json:"type,omitempty"`
	Keep      string    `json:"keep,omitempty"` // in words
	Suspended string    `json:"suspended,omitempty"`
	Error     string    `json:"error,omitempty"` // why the operator cannot read the expression
	Lead      string    `json:"lead"`
	Tone      string    `json:"tone"`
	From      int64     `json:"from,omitempty"` // where the calendar begins
	FromWhy   string    `json:"fromWhy,omitempty"`
	Next      int64     `json:"next,omitempty"`
	Last      *opsSlot  `json:"last,omitempty"` // the newest one that was due
	Counts    opsCounts `json:"counts"`
	Days      []opsDay  `json:"days"`
	Obj       *opsRef   `json:"obj,omitempty"`
	Cites     []opsCite `json:"cites,omitempty"`

	slots []opsSlot
}

type opsCounts struct {
	Due     int `json:"due"`
	OK      int `json:"ok"`
	Failed  int `json:"failed"`
	Missed  int `json:"missed"`
	Running int `json:"running"`
	Unknown int `json:"unknown"`
}

// opsSlot is one time a backup was expected, and the run that answered it.
type opsSlot struct {
	At    int64  `json:"at"`
	State string `json:"state"`
	Run   string `json:"run,omitempty"` // opsBackupRun.ID
	Why   string `json:"why,omitempty"`
	Trust string `json:"trust"`
	Extra bool   `json:"extra,omitempty"` // a run at a time the schedule does not name
}

type opsDay struct {
	Day   string    `json:"day"`   // 2026-12-23, in the schedule's zone
	State string    `json:"state"` // the worst of the day; "none": nothing was due
	Slots []opsSlot `json:"slots"`
	More  int       `json:"more,omitempty"` // slots not sent
	N     opsCounts `json:"n"`
}

type opsSchedSpec struct {
	Name, Kind, Expr, Storage, Type string
	Keep                            int
	KeepSay                         string
	JobsOnly                        bool // the runs are known from Jobs, and few of those are kept
	Suspended                       string
	CronName                        string  // the CronJob that runs it
	cron                            *opsObj // the CronJob, when it is there
	o                               *opsObj
	at                              string // the expression's path in o
	created                         int64
	exact                           bool   // created is its time, not the first sign of it
	sure                            bool   // it has been so since created
	since                           int64  // it has surely been so from here on
	taken                           bool   // created is when the operator took it up
	idle                            string // the operator has not taken it up
	idleCites                       []opsCite
	seconds                         bool
	cl                              *opsBkCluster
}

const (
	opsStripDays = 92
	opsStripMax  = 5000
)

func opsKeepOf(m map[string]any) (int, string) {
	for _, k := range []string{"keep", "retentionCopies"} {
		if n, err := strconv.Atoi(opsText1(m[k])); err == nil && n > 0 {
			return n, fmt.Sprintf("the last %d are kept", n)
		}
	}
	if n, err := strconv.Atoi(opsText1(opsAt(m, "retention.count"))); err == nil && n > 0 {
		return n, fmt.Sprintf("the last %d are kept", n)
	}
	return 0, ""
}

// scheduleSpecs are the schedules a cluster's resource sets, whatever runs them.
func (b *opsBk) scheduleSpecs(cl *opsBkCluster) (out []opsSchedSpec) {
	o := cl.o
	if o == nil {
		return nil
	}
	off := ""
	switch {
	case o.Str("spec.pause") == "true" || o.Str("spec.paused") == "true":
		off = "The cluster is paused"
	case o.Str("spec.backup.enabled") == "false":
		off = "Backups are switched off in the resource"
	}
	base := opsSchedSpec{Kind: "resource", o: o, cl: cl, sure: o.Metadata.Generation == 1, Suspended: off}
	base.created, base.exact = b.born(o)
	if x := b.extra.Obj(o.Kind, cl.NS, o.Metadata.Name); x != nil { // who last wrote the schedules, and when
		for _, m := range x.Managers {
			if t := opsBkTime(m.Time); slices.ContainsFunc(m.Fields, func(f string) bool { return strings.HasPrefix(f, "spec.backup") }) && t > base.since {
				base.since = t
			}
		}
	}
	each := func(at string) {
		for i, m := range opsList(o.Get(at)) {
			s := base
			s.at = fmt.Sprintf("%s[%d].schedule", at, i)
			s.Name, s.Expr, s.Type = opsText1(m["name"]), opsText1(m["schedule"]), opsText1(m["type"])
			s.Storage = firstNonEmpty(opsText1(m["storageName"]), opsText1(m["backupStorageName"]))
			s.Keep, s.KeepSay = opsKeepOf(m)
			if opsText1(m["enabled"]) == "false" && s.Suspended == "" {
				s.Suspended = "It is switched off in the resource"
			}
			if s.Name == "" {
				s.Name = s.Expr
			}
			b.takenUp(&s)
			out = append(out, s)
		}
	}
	switch {
	case cl.Engine == "everest":
		each("spec.backup.schedules")
	case cl.eng == "cnpg":
		for _, sb := range b.c.Kind("ScheduledBackup") {
			if b.clusterNamed(sb.Metadata.Namespace, sb.Str("spec.cluster.name"), sb) != cl {
				continue
			}
			s := base
			s.Kind, s.o, s.at, s.seconds = "scheduledbackup", sb, "spec.schedule", true
			s.Name, s.Expr, s.Type = sb.Metadata.Name, sb.Str("spec.schedule"), sb.Str("spec.method")
			s.Storage = firstNonEmpty(sb.Str("spec.pluginConfiguration.parameters.barmanObjectName"), opsCNPGStore(o))
			s.created, s.exact = b.born(sb)
			s.since, s.sure = 0, sb.Metadata.Generation == 1
			if sb.Str("spec.suspend") == "true" {
				s.Suspended = "It is suspended"
			}
			if st := b.c.Obj("ObjectStore", cl.NS, s.Storage); st != nil {
				s.KeepSay = opsCNPGKeep(st.Str("spec.retentionPolicy"))
			} else {
				s.KeepSay = opsCNPGKeep(o.Str("spec.backup.retentionPolicy"))
			}
			out = append(out, s)
		}
	case cl.eng == "pg" || cl.eng == "pgo":
		for i, rp := range opsList(o.Get("spec.backups.pgbackrest.repos")) {
			repo := opsText1(rp["name"])
			for _, k := range [][2]string{{"full", "full"}, {"differential", "diff"}, {"incremental", "incr"}} {
				expr := opsText1(opsAt(rp, "schedules."+k[0]))
				if expr == "" {
					continue
				}
				s := base
				s.Kind, s.at, s.Expr = "cronjob", fmt.Sprintf("spec.backups.pgbackrest.repos[%d].schedules.%s", i, k[0]), expr
				s.Name, s.Type, s.Storage, s.CronName = repo+" "+k[0], k[0], repo, o.Metadata.Name+"-"+repo+"-"+k[1]
				if cj := b.c.Obj("CronJob", cl.NS, s.CronName); cj != nil && cj.Metadata.Namespace == cl.NS {
					s.cron, s.sure = cj, cj.Metadata.Generation == 1
					if t, ok := b.born(cj); t > 0 {
						s.created, s.exact = t, ok
					}
					if cj.Str("spec.suspend") == "true" && s.Suspended == "" {
						s.Suspended = "Its CronJob is suspended"
					}
				}
				global := func(key string) string { return opsText1(opsAt(o.Get("spec.backups.pgbackrest.global"), key)) }
				if n, err := strconv.Atoi(global(repo + "-retention-" + k[1])); err == nil && n > 0 {
					if s.KeepSay = fmt.Sprintf("the last %d are kept", n); global(repo+"-retention-full-type") == "time" && k[1] == "full" {
						s.KeepSay = fmt.Sprintf("backups of the last %d days are kept", n)
					} else {
						s.Keep = n
					}
				}
				s.JobsOnly = cl.eng == "pgo"
				out = append(out, s)
			}
		}
	default:
		each("spec.backup.schedule")
		each("spec.backup.tasks")
	}
	return out
}

// takenUp reads in the log of the PXC operator when it began to run a schedule. It writes a line for each
// one, so a schedule without a line is one it does not run.
func (b *opsBk) takenUp(s *opsSchedSpec) {
	cl := s.cl
	if cl.eng != "pxc" || s.Suspended != "" {
		return
	}
	name := cl.Obj.Name
	if cl.db != nil {
		name = cl.db.Metadata.Name
	}
	key := cl.NS + "/" + name
	for _, l := range b.ops {
		if !l.jobs[key] {
			continue
		}
		seen, first := false, int64(0)
		for _, t := range l.taken {
			if t.key == key && t.expr == s.Expr && opsSameSchedule(t.name, s.Name) {
				seen = true
				if first == 0 || t.at < first {
					first = t.at
				}
				if s.since == 0 || t.at < s.since {
					s.since = t.at
				}
			}
		}
		// An operator that ran before without it began with it then; one that has just started takes up what
		// can have been there for long.
		if seen && l.begun && first-l.start > 2*60000 && first > s.created {
			s.created, s.exact, s.sure, s.taken = first, true, true, true
		}
		if seen || !l.begun {
			continue
		}
		s.idle = "The operator has not taken this schedule up: its log has no line about it"
		if n := l.errLine[key]; n > 0 && b.c.At.UnixMilli()-l.errAt[key] < 10*60000 {
			s.idle += ", and its passes over the cluster end in an error before they get to the backups"
			s.idleCites = append(s.idleCites, b.c.CiteLine(l.file, n, "Reconciler error", "The last pass over the cluster ended in an error"))
		}
	}
}

// opsSameSchedule: the PXC operator puts a hash of the cluster in front of a schedule's name.
func opsSameSchedule(said, name string) bool {
	return said == name || len(said) > len(name) && opsHashed.MatchString(said[:len(said)-len(name)]) && strings.HasSuffix(said, name)
}

var opsHashed = regexp.MustCompile(`^[0-9a-f]{3,10}-$`)

func opsCNPGKeep(p string) string {
	if len(p) < 2 {
		return ""
	}
	unit := map[byte]string{'d': "days", 'w': "weeks", 'm': "months"}[p[len(p)-1]]
	if unit == "" {
		return ""
	}
	return "restorable for the last " + p[:len(p)-1] + " " + unit
}

// foreign are the CronJobs that look like backups and belong to no resource's schedule.
func (b *opsBk) foreign(have []opsSchedSpec) (out []opsSchedSpec) {
	for _, cj := range b.c.Kind("CronJob") {
		ns := cj.Metadata.Namespace
		if isSystemNamespace(ns) || !opsIsBackupCron(cj) || slices.ContainsFunc(have, func(s opsSchedSpec) bool { return s.cron == cj }) {
			continue
		}
		s := opsSchedSpec{Kind: "cronjob", Name: cj.Metadata.Name, CronName: cj.Metadata.Name, cron: cj, o: cj, at: "spec.schedule", Expr: cj.Str("spec.schedule"),
			sure: cj.Metadata.Generation == 1, JobsOnly: true, cl: b.clusterNamed(ns, cj.Metadata.Labels[opsCrunchy+"cluster"], cj)}
		s.created, s.exact = b.born(cj)
		if cj.Str("spec.suspend") == "true" {
			s.Suspended = "The CronJob is suspended"
		}
		out = append(out, s)
	}
	return out
}

// zone is the time zone a schedule is read in, and how that is known.
func (b *opsBk) zone(s *opsSchedSpec) (*time.Location, string) {
	name, how := "", ""
	if s.Kind == "cronjob" {
		how = "Kubernetes reads it in the zone of its controller manager, which is nearly always UTC"
		if s.cron != nil {
			if name = s.cron.Str("spec.timeZone"); name != "" {
				how = "the CronJob sets the zone"
			}
		}
	} else {
		how = "the operator's container runs in UTC"
		if dep := b.operatorOf(s.cl); dep != nil {
			for _, ct := range opsList(dep.Get("spec.template.spec.containers")) {
				for _, e := range opsList(ct["env"]) {
					if opsText1(e["name"]) == "TZ" && opsText1(e["value"]) != "" {
						name, how = opsText1(e["value"]), "the operator's TZ variable sets the zone"
					}
				}
			}
		} else {
			how = "the operator's Deployment is not in the capture; its image runs in UTC"
		}
	}
	if name == "" {
		return time.UTC, how
	}
	l, err := time.LoadLocation(name)
	if err != nil {
		return time.UTC, name + " is not a known zone, so UTC is taken"
	}
	return l, how
}

func (b *opsBk) operatorOf(cl *opsBkCluster) *opsObj {
	if cl == nil {
		return nil
	}
	for _, o := range []*opsObj{cl.db, cl.o} {
		if o == nil {
			continue
		}
		if l := b.c.From(o, edgeManages); len(l) > 0 {
			return l[0]
		}
	}
	return nil
}

// operatorGaps are the times the operator's container was seen not to run.
func (b *opsBk) operatorGaps(cl *opsBkCluster) (out [][2]int64) {
	dep := b.operatorOf(cl)
	if dep == nil {
		return nil
	}
	for _, p := range b.c.Kind("Pod") {
		if p.Metadata.Namespace != dep.Metadata.Namespace || b.c.Owner(p) != dep && !strings.HasPrefix(p.Metadata.Name, dep.Metadata.Name+"-") {
			continue
		}
		for _, st := range opsList(p.Get("status.containerStatuses")) {
			from, to := opsBkTime(opsText1(opsAt(st, "lastState.terminated.finishedAt"))), opsBkTime(opsText1(opsAt(st, "state.running.startedAt")))
			if from == 0 {
				from = opsBkTime(opsText1(opsAt(st, "state.terminated.finishedAt")))
			}
			if to == 0 {
				to = b.c.At.UnixMilli()
			}
			if from > 0 && to > from {
				out = append(out, [2]int64{from, to})
			}
		}
	}
	return out
}

// ---------------------------------------------------------------- matching

type opsSlotRun struct {
	id    string
	at    int64 // when it was made
	due   int64 // the time it says it stands for, 0 when it does not
	state string
}

type opsSlotRule struct {
	now         int64
	sure        bool  // it has not been changed since it was made
	since       int64 // it has surely been so from here on
	idle        string
	keep        int // successful runs the operator keeps
	jobsOnly    bool
	suspended   string
	noList      string // why the capture has no list of backups
	lastDue     int64  // CronJob: lastScheduleTime
	lastOK      int64  // CronJob: lastSuccessfulTime
	operatorOff [][2]int64
}

// opsMatchSlots gives each expected time what became of it. Runs that answer none are Extra.
func opsMatchSlots(due []int64, runs []opsSlotRun, r opsSlotRule) []opsSlot {
	out := make([]opsSlot, len(due))
	taken := make([]bool, len(due))
	for i, t := range due {
		out[i] = opsSlot{At: t, Trust: opsInferred}
	}
	runs = slices.Clone(runs)
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].at < runs[j].at })
	var extra []opsSlot
	oldest, oldestOK, newest, kept := int64(0), int64(0), int64(0), 0
	for _, x := range runs {
		t := x.at
		if x.due > 0 {
			t = x.due
		}
		if oldest == 0 || t < oldest {
			oldest = t
		}
		newest = max(newest, t)
		if x.state == opsRunOK {
			if kept++; oldestOK == 0 || t < oldestOK {
				oldestOK = t
			}
		}
		i := sort.Search(len(due), func(i int) bool { return due[i] > t+60000 }) - 1
		if i < 0 || taken[i] || x.due > 0 && t-due[i] > 60000 {
			extra = append(extra, opsSlot{At: t, State: x.state, Run: x.id, Trust: opsRecorded, Extra: true, Why: "It ran at a time this schedule does not name: the schedule was another one then."})
			continue
		}
		taken[i] = true
		out[i].State, out[i].Run, out[i].Trust = x.state, x.id, opsRecorded
		if late := t - due[i]; late > 15*60000 {
			out[i].Why = "It started " + opsBkSpan(late) + " after this time. The schedule may have been another one then."
		}
	}
	for i := range out {
		if taken[i] {
			continue
		}
		s := &out[i]
		s.State = opsRunUnknown
		switch t := s.At; {
		case r.noList != "":
			s.Why = "Not known: " + r.noList + "."
		case r.now-t < 75000: // the PXC operator starts at some second of the minute
			s.Why = "It was due just before the capture."
		case r.lastDue > 0 && max(t-r.lastDue, r.lastDue-t) < 60000 && r.lastOK >= t:
			s.State, s.Why = opsRunOK, "The CronJob records a success after this time. The Job itself is gone."
		case r.lastDue > 0 && max(t-r.lastDue, r.lastDue-t) < 60000:
			s.Why = "The CronJob started a Job at this time. The Job is gone, so its end is not known."
		case r.keep > 0 && kept >= r.keep && t < oldestOK:
			s.Why = fmt.Sprintf("Too old to know: only the last %d successful backups are kept.", r.keep)
		case r.jobsOnly && (oldest > 0 && t < oldest || oldest == 0 && t < r.lastDue):
			s.Why = "Too old to know: Kubernetes keeps only the last few Jobs."
		case r.suspended != "" && t > newest:
			s.Why = r.suspended + ". Since when is not in the capture."
		case r.idle != "":
			s.Why = r.idle + "."
		case !r.sure && t < oldest && (r.since == 0 || t < r.since):
			s.Why = "Not known: the resource was changed after it was made, so the schedule may be younger than this."
		case !r.sure && oldest == 0 && (r.since == 0 || t < r.since):
			s.Why = "Not known: no backup of this schedule is in the capture, and the schedule may be younger than this."
		default:
			s.State, s.Why = opsRunMissed, "No backup was made at this time."
			for _, g := range r.operatorOff {
				if t >= g[0]-60000 && t <= g[1] {
					s.Why = "No backup was made at this time: the operator was not running between " + opsBkSay(g[0]) + " and " + opsBkSay(g[1]) + "."
				}
			}
		}
	}
	out = append(out, extra...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].At < out[j].At })
	return out
}

func (n *opsCounts) add(s opsSlot) {
	if !s.Extra {
		n.Due++
	}
	switch s.State {
	case opsRunOK:
		n.OK++
	case opsRunFailed:
		n.Failed++
	case opsRunMissed:
		n.Missed++
	case opsRunRunning:
		n.Running++
	default:
		n.Unknown++
	}
}

func (n opsCounts) worst() string {
	switch {
	case n.Failed > 0:
		return opsRunFailed
	case n.Missed > 0:
		return opsRunMissed
	case n.Running > 0:
		return opsRunRunning
	case n.OK > 0:
		return opsRunOK
	case n.Unknown > 0:
		return opsRunUnknown
	}
	return "none"
}

// opsDays lays the slots out as days, every day from the first to the capture's.
func opsSlotDays(slots []opsSlot, from, now int64, loc *time.Location) (out []opsDay) {
	const sent = 48
	a, z := time.UnixMilli(from).In(loc), time.UnixMilli(now).In(loc)
	idx := map[string]int{}
	for d := time.Date(a.Year(), a.Month(), a.Day(), 12, 0, 0, 0, loc); ; d = time.Date(d.Year(), d.Month(), d.Day()+1, 12, 0, 0, 0, loc) {
		k := d.Format(time.DateOnly)
		idx[k] = len(out)
		out = append(out, opsDay{Day: k, Slots: []opsSlot{}})
		if k >= z.Format(time.DateOnly) {
			break
		}
	}
	for _, s := range slots {
		i, ok := idx[time.UnixMilli(s.At).In(loc).Format(time.DateOnly)]
		if !ok {
			continue
		}
		d := &out[i]
		d.N.add(s)
		// The ones that went wrong are always sent.
		if len(d.Slots) < sent || s.State == opsRunFailed || s.State == opsRunMissed && len(d.Slots) < 2*sent {
			d.Slots = append(d.Slots, s)
		} else {
			d.More++
		}
	}
	for i := range out {
		out[i].State = out[i].N.worst()
	}
	return out
}

// ---------------------------------------------------------------- the schedules

func (b *opsBk) schedules() (out []opsBackupSchedule) {
	c := b.c
	now := c.At.UnixMilli()
	var specs []opsSchedSpec
	for _, cl := range b.clusters {
		specs = append(specs, b.scheduleSpecs(cl)...)
	}
	specs = append(specs, b.foreign(specs)...)
	for _, r := range b.runs {
		if r.Due == 0 {
			r.Due = opsDueOfName(r.jobName)
		}
		if r.ancest == "" && opsDueOfName(r.jobName) > 0 {
			r.ancest = opsJobMinute.ReplaceAllString(r.jobName, "")
		}
	}
	mine := make([][]*opsBkRun, len(specs))
	for _, r := range b.runs {
		if r.Restore {
			continue
		}
		if i := opsSpecOf(specs, r); i >= 0 {
			r.Schedule = specs[i].Name
			mine[i] = append(mine[i], r)
		} else if r.ancest != "" {
			r.Schedule, r.Removed = r.ancest, true
			if pre, name, ok := strings.Cut(r.ancest, "-"); ok && r.cl != nil && r.cl.eng == "pxc" && opsHashed.MatchString(pre+"-") {
				r.Schedule = name
			}
		}
	}
	for i := range specs {
		out = append(out, b.schedule(&specs[i], mine[i], now))
	}
	for _, cl := range b.clusters {
		var hand []opsSlot
		first := now
		for _, r := range b.runs {
			if r.cl == cl && !r.Restore && r.Schedule == "" {
				hand = append(hand, opsSlot{At: r.Start, State: r.State, Run: r.ID, Trust: opsRecorded, Extra: true})
				first = min(first, r.Start)
			}
		}
		if len(hand) == 0 {
			continue
		}
		first = max(first, now-opsStripDays*86400000)
		s := opsBackupSchedule{ID: "hand/" + cl.ID, Cluster: cl.ID, Name: "Not scheduled", Kind: "hand", Zone: "UTC", From: first, Days: opsSlotDays(hand, first, now, time.UTC), Obj: cl.Obj, slots: hand}
		for _, x := range hand {
			s.Counts.add(x)
		}
		s.Lead = fmt.Sprintf("%d %s asked for outside of a schedule.", len(hand), plural(len(hand), "backup", "backups"))
		s.Tone = map[string]string{opsRunFailed: "warn", opsRunOK: "good"}[s.Counts.worst()]
		if s.Tone == "" {
			s.Tone = "none"
		}
		out = append(out, s)
	}
	return out
}

// opsSpecOf finds the schedule a run came from: by the name it carries, else by what only one schedule fits.
func opsSpecOf(specs []opsSchedSpec, r *opsBkRun) int {
	fits := -1
	for i, s := range specs {
		if s.cl != r.cl || r.cl == nil && (s.o == nil || s.o.Metadata.Namespace != r.Obj.NS) {
			continue
		}
		if r.ancest != "" && (opsSameSchedule(r.ancest, s.Name) || r.ancest == s.CronName) {
			return i
		}
		byName := r.ancest == "" && strings.HasPrefix(r.Obj.Name, "cron-")
		underneath := r.ancest != "" && s.cl != nil && s.cl.Engine == "everest"
		if (byName || underneath) && (s.Storage == "" || r.Storage == "" || s.Storage == r.Storage) {
			if fits >= 0 {
				return -1
			}
			fits = i
		}
	}
	return fits
}

func (b *opsBk) schedule(sp *opsSchedSpec, runs []*opsBkRun, now int64) opsBackupSchedule {
	c := b.c
	s := opsBackupSchedule{Name: sp.Name, Kind: sp.Kind, Expr: sp.Expr, Storage: sp.Storage, Type: sp.Type, Keep: sp.KeepSay, Suspended: sp.Suspended,
		Obj: sp.o.Ref(), Days: []opsDay{}}
	if sp.cl != nil {
		s.Cluster = sp.cl.ID
	}
	s.ID = strings.ToLower(sp.o.Kind) + "/" + sp.o.Metadata.Namespace + "/" + sp.o.Metadata.Name + "/" + sp.Name
	s.Cites = append(s.Cites, c.Cite(sp.o, sp.at, "The schedule "+sp.Name))
	loc, how := b.zone(sp)
	cron, err := opsParseCron(sp.Expr, loc, sp.seconds)
	if err != nil {
		s.Error, s.Tone = err.Error(), "bad"
		s.Lead = "No backup starts from it: the operator cannot read the schedule, because " + strings.TrimSuffix(err.Error(), ".") + "."
		return s
	}
	if cron.zone != "" {
		how = "the schedule names the zone"
	}
	s.Zone, s.ZoneHow, s.Words = cron.loc.String(), how, cron.say()
	from := time.UnixMilli(sp.created)
	switch {
	case sp.taken:
		s.FromWhy = "the operator took the schedule up then"
	case sp.Kind == "resource":
		s.FromWhy = "the cluster was made then"
	case sp.Kind == "cronjob" && sp.cron == nil:
		s.FromWhy = "the cluster was made then; the CronJob is not in the capture"
	default:
		s.FromWhy = "the schedule was made then"
	}
	if sp.created == 0 {
		from = c.At.AddDate(0, 0, -1)
		s.FromWhy = "when it was made is not in the capture; one day is shown"
	} else if !sp.exact {
		s.FromWhy = "the first sign of it in the capture is from then"
	}
	s.Cites = append(s.Cites, sp.idleCites...)
	if lo := c.At.AddDate(0, 0, -opsStripDays); from.Before(lo) {
		from, s.FromWhy = lo, fmt.Sprintf("only the last %d days are shown", opsStripDays)
	}
	due, cut := cron.between(from, c.At, opsStripMax)
	if cut {
		from, s.FromWhy = time.UnixMilli(due[0]), fmt.Sprintf("only the last %d times are shown", opsStripMax)
	}
	s.From = from.UnixMilli()
	rule := opsSlotRule{now: now, sure: sp.sure, since: sp.since, idle: sp.idle, keep: sp.Keep, jobsOnly: sp.JobsOnly, suspended: sp.Suspended}
	if sp.cl != nil {
		rule.noList = b.unread(sp.cl)
	}
	if sp.Kind != "cronjob" {
		rule.operatorOff = b.operatorGaps(sp.cl)
	}
	if sp.cron != nil {
		rule.lastDue, rule.lastOK = opsBkTime(sp.cron.Str("status.lastScheduleTime")), opsBkTime(sp.cron.Str("status.lastSuccessfulTime"))
	}
	if sp.o.Kind == "ScheduledBackup" {
		s.Next = opsBkTime(sp.o.Str("status.nextScheduleTime"))
	}
	var sr []opsSlotRun
	for _, r := range runs {
		at := r.created
		if r.Due > 0 {
			at = r.Due
		}
		if at >= s.From-60000 {
			sr = append(sr, opsSlotRun{id: r.ID, at: r.created, due: r.Due, state: r.State})
		}
	}
	s.slots = opsMatchSlots(due, sr, rule)
	byID := map[string]*opsBkRun{}
	for _, r := range runs {
		byID[r.ID] = r
	}
	for i, x := range s.slots {
		s.Counts.add(x)
		if x.Extra {
			continue
		}
		s.Last = &s.slots[i]
		if r := byID[x.Run]; r != nil {
			r.Due = x.At
		}
	}
	s.Days = opsSlotDays(s.slots, s.From, now, cron.loc)
	if s.Next == 0 && sp.Suspended == "" {
		s.Next = cron.next(c.At)
	}
	s.Lead, s.Tone = opsScheduleLead(&s, cron, len(runs))
	if sp.idle != "" {
		if s.Tone = "bad"; s.Counts.OK+s.Counts.Failed+s.Counts.Running == 0 {
			s.Lead = sp.idle + "."
		} else {
			s.Lead = sp.idle + ". " + s.Lead
		}
	}
	return s
}

func opsScheduleLead(s *opsBackupSchedule, cron *opsCron, runs int) (string, string) {
	n := s.Counts
	if s.Suspended != "" {
		return s.Suspended + ", so no backup starts from it.", "warn"
	}
	if cron.every > 0 {
		return "It runs " + cron.say() + ", so its times cannot be worked out. " + fmt.Sprintf("%d %s in the capture.", runs, plural(runs, "run is", "runs are")), "none"
	}
	if n.Due == 0 && runs == 0 {
		if s.Next == 0 {
			return "It names a time that never comes.", "bad"
		}
		return "It has not been due yet: the first time is " + opsBkSay(s.Next) + ".", "none"
	}
	var l []string
	add := func(k int, one, many string) {
		if k > 0 {
			l = append(l, fmt.Sprintf("%d %s", k, plural(k, one, many)))
		}
	}
	add(n.OK, "succeeded", "succeeded")
	add(n.Failed, "failed", "failed")
	add(n.Missed, "did not run", "did not run")
	add(n.Running, "is running", "are running")
	add(n.Unknown, "is not known", "are not known")
	lead := fmt.Sprintf("Of %d %s: %s.", len(s.slots), plural(len(s.slots), "run", "runs"), opsBkAnd(l))
	tone := "good"
	switch {
	case s.Last != nil && (s.Last.State == opsRunFailed || s.Last.State == opsRunMissed):
		tone = "bad"
		lead += map[string]string{opsRunFailed: " The newest one failed.", opsRunMissed: " The newest one did not run."}[s.Last.State]
	case n.Failed+n.Missed > 0:
		tone = "warn"
	case runs == 0 && n.OK == 0:
		tone = "warn"
		lead += " No backup of this schedule is in the capture."
	case n.OK == 0:
		tone = "none"
	}
	return lead, tone
}

// opsMissedRuns are the runs that never were, for the table: the newest hundred of a schedule.
func opsMissedRuns(l []opsBackupSchedule) (out []opsBackupRun) {
	for _, s := range l {
		n := 0
		for i := len(s.slots) - 1; i >= 0 && n < 100; i-- {
			x := s.slots[i]
			if x.State != opsRunMissed {
				continue
			}
			n++
			out = append(out, opsBackupRun{Obj: *s.Obj, ID: fmt.Sprintf("missed/%s/%d", s.ID, x.At), Cluster: s.Cluster, Schedule: s.Name, State: opsRunMissed, Due: x.At,
				Storage: s.Storage, Type: s.Type, Reason: x.Why, Trust: opsInferred, Cites: s.Cites})
		}
	}
	return out
}
