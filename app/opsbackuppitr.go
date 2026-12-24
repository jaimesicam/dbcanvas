package main

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// opsbackuppitr.go: the newest moment a cluster can be put back to. A backup gives one moment; the binary
// logs, the oplog or the WAL that were saved after it give every moment up to where they end or break.

type opsPITR struct {
	Cluster string       `json:"cluster"`
	Enabled bool         `json:"enabled"`
	Of      string       `json:"of"`             // binary logs | oplog | WAL
	From    int64        `json:"from,omitempty"` // the oldest backup it can start from
	To      int64        `json:"to,omitempty"`
	Trust   string       `json:"trust"` // how To is known
	Text    string       `json:"text"`
	Tone    string       `json:"tone"`
	Worker  *opsRef      `json:"worker,omitempty"` // what collects them
	Working string       `json:"working,omitempty"`
	Gaps    []opsPITRGap `json:"gaps"`
	Cites   []opsCite    `json:"cites,omitempty"`
}

// opsPITRGap is a stretch that cannot be restored to.
type opsPITRGap struct {
	From  int64    `json:"from,omitempty"`
	To    int64    `json:"to,omitempty"` // 0: still open at the capture
	Text  string   `json:"text"`
	Trust string   `json:"trust"`
	Cite  *opsCite `json:"cite,omitempty"`
}

func (p opsPITR) open() bool {
	return slices.ContainsFunc(p.Gaps, func(g opsPITRGap) bool { return g.To == 0 })
}

// done are a cluster's successful backups, oldest first.
func (b *opsBk) done(cl *opsBkCluster) (out []*opsBkRun) {
	for _, r := range b.runs {
		if r.cl == cl && !r.Restore && r.State == opsRunOK {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Point < out[j].Point })
	return out
}

// after is the start of the first successful backup that began after ms, 0 when there is none.
func (b *opsBk) after(cl *opsBkCluster, ms int64) int64 {
	for _, r := range b.done(cl) {
		if r.Start > ms {
			return r.Point
		}
	}
	return 0
}

func (b *opsBk) pitr(cl *opsBkCluster) opsPITR {
	p := opsPITR{Cluster: cl.ID, Trust: opsMissing, Tone: "none", Gaps: []opsPITRGap{}}
	set := cl.o
	if cl.db != nil && (cl.eng == "pxc" || cl.eng == "ps" || cl.eng == "psmdb") {
		set = cl.db
	}
	on := set.Str("spec.backup.pitr.enabled") == "true" || cl.o.Str("spec.backup.pitr.enabled") == "true"
	for _, r := range b.done(cl) {
		if p.From == 0 {
			p.From = r.Point
		}
		if r.Reach > p.To {
			p.To, p.Trust = r.Reach, opsRecorded
			p.Cites = []opsCite{b.c.Cite(r.o, "status.latestRestorableTime", "The operator records how far "+r.Obj.Name+" can be rolled forward")}
		}
	}
	switch cl.eng {
	case "pxc", "ps":
		p.Of, p.Enabled = "binary logs", on
		if on {
			b.pitrBinlogs(cl, set, &p)
		}
	case "psmdb":
		p.Of, p.Enabled = "oplog", on
		if on {
			b.pitrOplog(cl, &p)
		}
	case "pg", "pgo":
		p.Of, p.Enabled = "WAL", len(opsList(set.Get("spec.backups.pgbackrest.repos"))) > 0 && set.Str("spec.backups.enabled") != "false"
		if p.Enabled {
			b.pitrPG(cl, &p)
		}
	case "cnpg":
		p.Of, p.Enabled = "WAL", opsCNPGStore(cl.o) != ""
		if p.Enabled {
			b.pitrCNPG(cl, &p)
		}
	}
	if cl.Engine == "everest" {
		for _, r := range b.done(cl) {
			if o := b.c.Obj("DatabaseClusterBackup", r.Obj.NS, r.Obj.Name); o != nil && o.Str("status.gaps") == "true" {
				ct := b.c.Cite(o, "status.gaps", "Everest records gaps in the "+p.Of)
				p.Gaps = append(p.Gaps, opsPITRGap{From: r.Point, To: b.after(cl, r.Start), Text: "Everest records a gap in the " + p.Of + " after " + r.Obj.Name + ".", Trust: opsRecorded, Cite: &ct})
			}
		}
	}
	sort.SliceStable(p.Gaps, func(i, j int) bool { return p.Gaps[i].From < p.Gaps[j].From })
	b.pitrSay(cl, &p)
	return p
}

func (b *opsBk) pitrSay(cl *opsBkCluster, p *opsPITR) {
	switch {
	case !p.Enabled:
		p.Text = "Point-in-time recovery is off: only the moments of the backups themselves can be restored."
		if p.Of == "" {
			p.Text = "The capture does not say how this cluster is backed up."
		} else if p.Of == "WAL" {
			p.Text = "No WAL is archived, because no backup storage is set."
		}
		return
	case p.From == 0:
		p.Tone, p.To = "bad", 0
		p.Text = "The " + p.Of + map[bool]string{true: " alone restore nothing: they need", false: " alone restores nothing: it needs"}[p.Of == "binary logs"] + " a finished backup to start from, and there is none."
		p.Trust = opsInferred
		return
	case p.To == 0:
		p.Tone = "warn"
		p.Text = "It is on, but the capture does not say how far the saved " + p.Of + map[bool]string{true: " reach.", false: " reaches."}[p.Of == "binary logs"]
	default:
		p.Tone = "good"
		how := map[string]string{opsRecorded: "as the operator records it", opsInferred: "worked out from what was last saved"}[p.Trust]
		p.Text = "Any moment from " + opsBkSay(p.From) + " to " + opsBkSay(p.To) + ", " + how + "."
		if len(p.Gaps) > 0 {
			p.Text = "Up to " + opsBkSay(p.To) + ", " + how + ", except in the gaps below."
		}
	}
	if p.open() {
		p.Tone = "warn"
	}
	if p.Working != "" && p.Tone == "good" && strings.HasPrefix(p.Working, "Not ") {
		p.Tone = "warn"
	}
}

// eachLog walks the logs of a pod.
func (b *opsBk) eachLog(p *opsObj, f func(file string, data []byte)) {
	for _, file := range b.podFile[p.Metadata.Namespace+"/"+p.Metadata.Name] {
		f(file, b.c.Files[file])
	}
}

// opsEachLine gives the lines of a log that contain any of the marks.
func opsEachLine(data []byte, marks []string, f func(n int, line string)) {
	for n := 1; len(data) > 0; n++ {
		var l []byte
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			l, data = data[:i], data[i+1:]
		} else {
			l, data = data, nil
		}
		for _, m := range marks {
			if bytes.Contains(l, []byte(m)) {
				f(n, string(l))
				break
			}
		}
	}
}

var (
	opsBinlogKept = regexp.MustCompile(`^(\d{4}/\d\d/\d\d \d\d:\d\d:\d\d) successfully wrote binlog file (\S+) to storage with name binlog_(\d{9,11})_`)
	opsGoStamp    = regexp.MustCompile(`^\d{4}/\d\d/\d\d \d\d:\d\d:\d\d`)
	opsPBMStamp   = regexp.MustCompile(`^(\d{4}-\d\d-\d\dT\S+) E `)
	opsPGStamp    = regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d(?:\.\d+)?`)
	opsJSONStamp  = regexp.MustCompile(`"(?:ts|timestamp|record_time|log_time)":"?(\d{4}-\d\d-\d\d[^"]*)"`)
)

// pitrBinlogs reads the binlog collector of PXC, or the binlog server of Percona Server.
func (b *opsBk) pitrBinlogs(cl *opsBkCluster, set *opsObj, p *opsPITR) {
	c := b.c
	name := set.Metadata.Name
	var pod *opsObj
	for _, x := range c.Kind("Pod") {
		if comp := x.Metadata.Labels["app.kubernetes.io/component"]; x.Metadata.Namespace == cl.NS && (comp == "pitr" || comp == "binlog-server") && x.Metadata.Labels["app.kubernetes.io/instance"] == name {
			pod = x
		}
	}
	if pod == nil {
		p.Working = "Not running: the capture has no pod that collects the binary logs."
		p.Cites = append(p.Cites, c.Cite(set, "spec.backup.pitr.enabled", "Point-in-time recovery is asked for"))
	} else {
		p.Worker = pod.Ref()
		ready := pod.Str("status.conditions[type=Ready].status") == "True"
		p.Working = "The collector runs and is ready."
		if !ready {
			why, _ := b.podWhy(pod)
			p.Working = "Not ready: " + firstNonEmpty(opsWhy(why), strings.ToLower(pod.Str("status.phase"))) + "."
		}
		p.Cites = append(p.Cites, c.Cite(pod, "status.conditions[type=Ready].status", "The pod that collects the binary logs"))
		b.eachLog(pod, func(file string, data []byte) {
			last, lastN := []string(nil), 0
			opsEachLine(data, []string{"successfully wrote binlog", "ap detected"}, func(n int, l string) {
				if m := opsBinlogKept.FindStringSubmatch(l); m != nil {
					last, lastN = m, n
				} else if strings.Contains(l, "ap detected") {
					at := opsBkTime(opsGoStamp.FindString(l))
					ct := c.CiteLine(file, n, "", "The collector found a gap")
					ct.At = at
					p.gap(at, b.after(cl, at), "Binary logs are missing: they were purged before the collector read them. A full backup closes the gap.", opsRecorded, &ct)
				}
			})
			if last == nil {
				return
			}
			// The file's name holds the second its first event is from. Its last one is no older than that.
			sec, _ := strconv.ParseInt(last[3], 10, 64)
			ct := c.CiteLine(file, lastN, last[2], "The last binary log that was saved, at "+opsBkSay(opsBkTime(last[1])))
			if sec*1000 > p.To && p.From > 0 {
				p.To, p.Trust = sec*1000, opsInferred
			}
			p.Cites = append(p.Cites, ct)
		})
	}
	for _, r := range b.done(cl) {
		for i, cd := range opsList(r.o.Get("status.conditions")) {
			if opsText1(cd["type"]) == "PITRReady" && opsText1(cd["status"]) == "False" {
				ct := c.Cite(r.o, fmt.Sprintf("status.conditions[%d].message", i), "The operator says that this backup cannot be rolled forward")
				at := opsBkTime(opsText1(cd["lastTransitionTime"]))
				p.gap(at, b.after(cl, r.Start), "After "+r.Obj.Name+": "+firstNonEmpty(opsWhyLine(opsText1(cd["message"])), opsText1(cd["reason"]))+".", opsRecorded, &ct)
			}
		}
	}
	b.gapOfRestore(cl, p)
}

// gap adds a gap once: a collector says the same at every round.
func (p *opsPITR) gap(from, to int64, text, trust string, ct *opsCite) {
	for i := range p.Gaps {
		if g := &p.Gaps[i]; to == 0 && g.To == 0 { // open is open: what came first says since when
			if g.Trust == opsInferred && trust == opsRecorded {
				g.Text, g.Trust, g.Cite = text, trust, ct
			}
			if from > 0 && from < g.From {
				if g.From = from; trust == g.Trust {
					g.Text, g.Cite = text, ct
				}
			}
			return
		}
		if g := &p.Gaps[i]; g.To == to && (g.Text == text || g.Trust == opsInferred && trust == opsRecorded) {
			if g.Trust != trust {
				g.Text, g.Trust, g.Cite = text, trust, ct
			}
			if from > 0 && from < g.From {
				g.From = from
			}
			return
		}
	}
	p.Gaps = append(p.Gaps, opsPITRGap{From: from, To: to, Text: text, Trust: trust, Cite: ct})
}

// gapOfRestore: after a restore the history is another one. What is saved from then on needs a backup of
// the restored data to start from.
func (b *opsBk) gapOfRestore(cl *opsBkCluster, p *opsPITR) {
	for _, r := range b.runs {
		if r.cl != cl || !r.Restore || r.State != opsRunOK || strings.HasPrefix(r.ID, "made/") {
			continue
		}
		to := b.after(cl, r.Start)
		if to == 0 || to > r.Start {
			ct := opsCite{}
			if len(r.Cites) > 0 {
				ct = r.Cites[0]
			}
			p.gap(r.Start, to, "The cluster was restored ("+r.Obj.Name+"). What was written after that can be rolled forward only from a backup taken after it.", opsInferred, &ct)
		}
	}
}

// pitrOplog reads what the backup agents of MongoDB say about slicing the oplog.
func (b *opsBk) pitrOplog(cl *opsBkCluster, p *opsPITR) {
	c := b.c
	b.gapOfRestore(cl, p)
	name := cl.Obj.Name
	if cl.db != nil {
		name = cl.db.Metadata.Name
	}
	type said struct {
		at   int64
		file string
		n    int
		line string
		pod  *opsObj
	}
	var bad said
	for _, x := range c.Kind("Pod") {
		if x.Metadata.Namespace != cl.NS || x.Metadata.Labels["app.kubernetes.io/instance"] != name {
			continue
		}
		b.eachLog(x, func(file string, data []byte) {
			opsEachLine(data, []string{"[pitr]"}, func(n int, l string) {
				if m := opsPBMStamp.FindStringSubmatch(l); m != nil {
					if at := opsBkTime(m[1]); at >= bad.at {
						bad = said{at, file, n, l, x}
					}
				}
			})
		})
	}
	if bad.n == 0 {
		return
	}
	if fixed := b.after(cl, bad.at); fixed > 0 {
		return
	}
	_, msg, _ := strings.Cut(bad.line, "[pitr] ")
	ct := c.CiteLine(bad.file, bad.n, "", "What the backup agent says")
	ct.At = bad.at
	from := bad.at
	if strings.Contains(msg, "a new backup is required") {
		for _, g := range p.Gaps {
			if g.To == 0 {
				from = g.From
			}
		}
		p.gap(from, 0, "The oplog is not saved since the cluster was restored: the backup agent asks for a new backup before it goes on.", opsRecorded, &ct)
	} else {
		if p.To > 0 {
			from = p.To
		}
		p.gap(from, 0, "The backup agent could not save the oplog: "+opsWhyLine(msg)+".", opsRecorded, &ct)
	}
	p.Worker, p.Working = bad.pod.Ref(), "Not saving: "+opsWhyLine(msg)+"."
}

// opsArchiver is pg_stat_archiver, from a member's pg_gather output.
type opsArchiver struct {
	n              int
	lastWAL        string
	last           int64
	failWAL        string
	failed         int64
	file           string
	line           int
	collected, end int64
}

func opsReadArchiver(file string, data []byte) (a opsArchiver, ok bool) {
	in := ""
	opsAll := bytes.Split(data, []byte("\n"))
	for i, raw := range opsAll {
		l := string(raw)
		switch {
		case strings.HasPrefix(l, "COPY pg_archiver_stat"):
			in = "archiver"
			continue
		case strings.HasPrefix(l, "COPY pg_gather "), strings.HasPrefix(l, "COPY pg_gather("):
			in = "gather"
			continue
		case strings.HasPrefix(l, "COPY "), l == `\.`:
			in = ""
			continue
		}
		f := strings.Split(l, "\t")
		switch in {
		case "gather":
			a.collected = opsBkTime(f[0])
			in = ""
		case "archiver":
			if in = ""; len(f) >= 5 {
				a.n, _ = strconv.Atoi(f[0])
				a.lastWAL, a.last, a.failWAL, a.failed = f[1], opsBkTime(f[2]), f[3], opsBkTime(f[4])
				a.file, a.line, ok = file, i+1, true
			}
		}
	}
	return a, ok
}

func (b *opsBk) pitrPG(cl *opsBkCluster, p *opsPITR) {
	c := b.c
	var arch opsArchiver
	lastFail, failCite := int64(0), opsCite{}
	for _, x := range c.Kind("Pod") {
		if x.Metadata.Namespace != cl.NS || x.Metadata.Labels[opsCrunchy+"cluster"] != cl.Obj.Name && x.Metadata.Labels["app.kubernetes.io/instance"] != cl.Obj.Name {
			continue
		}
		file := cl.NS + "/" + x.Metadata.Name + "/summary.txt"
		// Only the leader archives: the others' counters stand still.
		if a, ok := opsReadArchiver(file, c.Files[file]); ok && max(a.last, a.failed) > max(arch.last, arch.failed) {
			arch = a
			p.Worker = x.Ref()
		}
		b.eachLog(x, func(file string, data []byte) {
			opsEachLine(data, []string{"archive command failed", "archive-push command end: aborted"}, func(n int, l string) {
				at := opsBkTime(opsPGStamp.FindString(l))
				if m := opsJSONStamp.FindStringSubmatch(l); at == 0 && m != nil {
					at = opsBkTime(m[1])
				}
				if at >= lastFail {
					lastFail, failCite = at, c.CiteLine(file, n, "", "PostgreSQL could not archive a WAL segment")
				}
			})
		})
	}
	switch {
	case arch.file != "" && arch.failed > arch.last:
		ct := c.CiteLine(arch.file, arch.line, "", "pg_stat_archiver: the last attempt failed")
		p.Working = "Not archiving: WAL segment " + arch.failWAL + " failed at " + opsBkSay(arch.failed) + "."
		p.gap(max(arch.last, p.To), 0, "WAL is not archived: the last segment that was saved is from "+opsBkSayOr(arch.last, "no time that is known")+", and "+arch.failWAL+" failed after it.", opsRecorded, &ct)
	case arch.file != "" && arch.last > 0:
		ct := c.CiteLine(arch.file, arch.line, arch.lastWAL, "pg_stat_archiver: the last segment that was archived")
		p.Working = "The last WAL segment was archived at " + opsBkSay(arch.last) + "."
		p.Cites = append(p.Cites, ct)
		// The operator records the last commit. Before the newest backup's end, that says only that nothing was
		// written since, and the archive says how far that is known.
		if d := b.done(cl); len(d) > 0 && p.To <= d[len(d)-1].Point && arch.last > d[len(d)-1].Point {
			p.To, p.Trust = arch.last, opsInferred
		}
	case lastFail > p.To && b.after(cl, lastFail) == 0:
		p.Working = "Not archiving: PostgreSQL's log has failed attempts."
		ct := failCite
		ct.At = lastFail
		p.gap(max(p.To, p.From), 0, "PostgreSQL could not archive its WAL; the last failure is from "+opsBkSayOr(lastFail, "a time the log does not give")+".", opsRecorded, &ct)
	}
}

func opsBkSayOr(ms int64, or string) string {
	if ms == 0 {
		return or
	}
	return opsBkSay(ms)
}

var opsInfoBackup = regexp.MustCompile(`(?m)^\s*(full|diff|incr) backup: (\S+)`)
var opsInfoStop = regexp.MustCompile(`timestamp start/stop: (.+?) / (.+)`)

// readBackrestInfo reads `pgbackrest info` as the newer collectors keep it: what the repository itself
// holds, whatever Kubernetes remembers. A backup without a resource is added to the runs.
func (b *opsBk) readBackrestInfo(cl *opsBkCluster, file string) {
	c := b.c
	typ, label, at := "", "", 0
	var added *opsBkRun
	for i, l := range strings.Split(string(c.Files[file]), "\n") {
		if m := opsInfoBackup.FindStringSubmatch(l); m != nil {
			typ, label, at, added = m[1], m[2], i+1, nil
			continue
		}
		m := opsInfoStop.FindStringSubmatch(l)
		if t := strings.TrimSpace(l); added != nil && added.Storage == "" && strings.HasPrefix(t, "repo") {
			added.Storage = strings.SplitN(t, ":", 2)[0]
		}
		if m == nil || label == "" {
			continue
		}
		start, stop := opsBkTime(m[1]), opsBkTime(m[2])
		known := slices.ContainsFunc(b.runs, func(r *opsBkRun) bool {
			return r.cl == cl && !r.Restore && (r.Dest == label || r.o != nil && r.o.Str("status.backupName") == label || r.State == opsRunOK && start >= r.Start-60000 && stop <= r.End+60000)
		})
		if !known && stop > 0 && cl.o != nil {
			r := &opsBkRun{o: cl.o, cl: cl, created: start}
			r.ID, r.Obj, r.Cluster, r.State, r.Said, r.Trust = "pgbackrest/"+cl.ID+"/"+label, *cl.o.Ref(), cl.ID, opsRunOK, "in the repository", opsRecorded
			r.Start, r.End, r.Point, r.Type = start, stop, stop, typ
			r.Cites = []opsCite{c.CiteLine(file, at, label, "pgBackRest lists this backup")}
			r.Dest = label
			b.runs, added = append(b.runs, r), r
		}
		label = ""
	}
}

func (b *opsBk) pitrCNPG(cl *opsBkCluster, p *opsPITR) {
	c := b.c
	o := cl.o
	at := "status.conditions[type=ContinuousArchiving]"
	switch o.Str(at + ".status") {
	case "True":
		p.Working = "The cluster reports that continuous archiving works, since " + opsBkSayOr(opsBkTime(o.Str(at+".lastTransitionTime")), "a time that is not there") + "."
		// The report stands until an attempt fails; without its Secret the next one will.
		if name := opsBkSecretOf(o.Get("spec.backup.barmanObjectStore")); name != "" {
			if st, _, ct := b.secret(cl.NS, name); st == "absent" {
				p.Working = "Not certain: the cluster reports that archiving works, but the Secret " + name + " of its storage does not exist."
				p.Cites = append(p.Cites, *ct)
			}
		}
		p.Cites = append(p.Cites, c.Cite(o, at+".status", "Continuous archiving is reported as working"))
	case "False":
		msg := opsWhyLine(o.Str(at + ".message"))
		ct := c.Cite(o, at+".message", "Continuous archiving is reported as failing")
		p.Working = "Not archiving: " + msg + "."
		p.gap(opsBkTime(o.Str(at+".lastTransitionTime")), 0, "WAL is not archived: "+msg+".", opsRecorded, &ct)
	}
	last, cite := int64(0), opsCite{}
	for _, x := range c.Kind("Pod") {
		if x.Metadata.Namespace != cl.NS || x.Metadata.Labels["cnpg.io/cluster"] != o.Metadata.Name {
			continue
		}
		b.eachLog(x, func(file string, data []byte) {
			opsEachLine(data, []string{"Archived WAL file"}, func(n int, l string) {
				if m := opsJSONStamp.FindStringSubmatch(l); m != nil {
					if t := opsBkTime(m[1]); t > last {
						last, cite = t, c.CiteLine(file, n, "Archived WAL file", "The last WAL file that was archived")
						p.Worker = x.Ref()
					}
				}
			})
		})
	}
	for _, f := range []string{"status.firstRecoverabilityPoint"} {
		if t := opsBkTime(o.Str(f)); t > 0 {
			p.From = t
			p.Cites = append(p.Cites, c.Cite(o, f, "The first moment that can be restored"))
		}
	}
	if st := c.Obj("ObjectStore", cl.NS, opsCNPGStore(o)); st != nil {
		w := "status.serverRecoveryWindow." + o.Metadata.Name
		if t := opsBkTime(st.Str(w + ".firstRecoverabilityPoint")); t > 0 {
			p.From = t
			p.Cites = append(p.Cites, c.Cite(st, w+".firstRecoverabilityPoint", "The first moment that can be restored"))
		}
	}
	if last > 0 && p.From > 0 {
		p.To, p.Trust = last, opsInferred
		p.Cites = append(p.Cites, cite)
	}
}

// ---------------------------------------------------------------- the newest point

func (b *opsBk) newest(cl *opsBkCluster, p opsPITR, scheds []opsBackupSchedule) opsRestorePoint {
	c := b.c
	n := opsRestorePoint{Cluster: cl.ID, Tone: "good", Trust: opsRecorded}
	done := b.done(cl)
	now := c.At.UnixMilli()
	born, _ := b.born(cl.o)
	set, running, failed, held := false, 0, 0, 0
	var last *opsSlot
	for _, s := range scheds {
		if s.Cluster != cl.ID || s.Kind == "hand" {
			continue
		}
		set = set || s.Suspended == "" && s.Error == ""
		if s.Last != nil && (last == nil || s.Last.At > last.At) {
			last = s.Last
		}
	}
	for _, r := range b.runs {
		if r.cl == cl && !r.Restore {
			switch r.State {
			case opsRunRunning:
				if n.Why == "" && r.Reason != "" {
					n.Why = r.Reason
				}
				if running++; strings.EqualFold(r.Said, "suspended") || r.SecretHow == "absent" {
					held++
				}
			case opsRunFailed:
				failed++
			}
		}
	}
	if len(done) == 0 {
		n.Tone, n.Trust = "bad", opsInferred
		// CloudNativePG remembers the last success itself, after the Backup objects are gone.
		if t := opsBkTime(cl.o.Str("status.lastSuccessfulBackup")); t > 0 {
			n.Tone, n.Trust, n.Base, n.At = "good", opsRecorded, t, t
			ct := c.Cite(cl.o, "status.lastSuccessfulBackup", "The cluster records its last successful backup")
			n.Cite, n.Cites = &ct, []opsCite{ct}
			n.Text = "The end of the last successful backup, " + opsBkSay(t) + ". The backup itself is not in the capture."
			return n
		}
		if why := b.unread(cl); why != "" {
			n.Tone, n.Trust, n.Text = "none", opsMissing, "Not known: "+why+"."
			return n
		}
		ct := c.Cite(cl.o, map[bool]string{true: "spec.backups", false: "spec.backup"}[cl.eng == "pg" || cl.eng == "pgo"], "How backups are set up")
		n.Cite, n.Cites = &ct, []opsCite{ct}
		switch {
		case held > 0 && failed == 0:
			n.Text = "Nothing can be restored: no backup has finished, and the one that was asked for is held up."
		case running > 0 && failed == 0:
			n.Text = "Nothing can be restored yet: the first backup is still running."
			if n.Tone = "warn"; now-born > 48*3600000 {
				n.Tone = "bad"
			}
		case failed > 0:
			n.Text = fmt.Sprintf("Nothing can be restored: %s, and no other is in the capture.", map[bool]string{true: "the only backup failed", false: fmt.Sprintf("all %d backups failed", failed)}[failed == 1])
		case set && now-born < 24*3600000 && (last == nil || last.State == opsRunUnknown):
			n.Tone, n.Text = "warn", "Nothing can be restored yet: no backup has been taken since the cluster was made."
		case set:
			n.Text = "Nothing can be restored: a schedule is set, and no backup is in the capture."
		default:
			n.Tone, n.Text = "warn", "Nothing can be restored: no backup is in the capture and no schedule takes one."
		}
		return n
	}
	r := done[len(done)-1]
	n.Why = ""
	n.Obj, n.Backup, n.Base, n.At, n.Oldest = &r.Obj, r.Obj.Name, r.Point, r.Point, done[0].Point
	if k8sIsDatabaseKind(r.Obj.Kind) && r.Dest != "" {
		n.Backup = r.Dest
	}
	field := "status.state"
	for _, f := range []string{"status.lastWriteAt", "status.completed", "status.stoppedAt", "status.completionTime"} {
		if r.o.Str(f) != "" {
			field = f
			break
		}
	}
	ct := c.Cite(r.o, field, "The end of "+n.Backup)
	if k8sIsDatabaseKind(r.o.Kind) && len(r.Cites) > 0 {
		ct = r.Cites[0]
	}
	n.Cites = append(n.Cites, ct)
	// Which backup the operator says reaches furthest can be an older one than the newest.
	if p.Enabled && p.To > n.Base {
		n.At, n.PITR, n.Trust = p.To, p.To, p.Trust
		n.Text = "Any moment up to " + opsBkSay(p.To) + ", from " + n.Backup + " and the saved " + p.Of + "."
		n.Cites = append(n.Cites, p.Cites...)
		if p.Trust == opsRecorded {
			ct = p.Cites[0]
		} else {
			ct = p.Cites[len(p.Cites)-1]
		}
	} else {
		n.Text = "The end of " + n.Backup + ", " + opsBkSay(n.Base) + "."
		if p.Enabled && p.To == 0 {
			n.Text += " Point-in-time recovery is on, and how far past that it reaches is not in the capture."
		}
	}
	n.Cite = &ct
	var why []string
	if p.Enabled && p.open() {
		for _, g := range p.Gaps {
			if g.To == 0 {
				why = append(why, g.Text)
				break
			}
		}
	}
	if last != nil && last.State == opsRunFailed {
		why = append(why, "The newest scheduled backup failed.")
	} else if last != nil && last.State == opsRunMissed {
		why = append(why, "The newest scheduled backup did not run.")
	}
	if !set {
		why = append(why, "No schedule takes backups of this cluster.")
	}
	if age := now - n.At; age > 48*3600000 && (last == nil || last.State != opsRunOK) {
		why = append(why, "It is "+opsBkSpan(age)+" old.")
	}
	if len(why) > 0 {
		n.Tone, n.Why = "warn", strings.Join(why, " ")
	}
	return n
}
