package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// opsdbeverest.go: a DatabaseCluster of OpenEverest and the operator's resource beneath it, read as
// one. Everest writes no database itself: it turns the DatabaseCluster into a custom resource of one of
// Percona's operators, and what the members say is found there. What the MongoDB and PostgreSQL readers
// share is at the end of this file.

// opsDBEngines reads a cluster by its engine (opsCluster.Engine). Each engine's file adds its own.
var opsDBEngines = map[string]func(*opsCase, *opsCluster) *opsDBView{}

func init() {
	opsDBEngines["psmdb"] = opsDBMongo
	for _, e := range []string{"pg", "pgo", "cnpg"} {
		opsDBEngines[e] = opsDBPG
	}
}

// opsEverestTypes are the engine types a DatabaseCluster can name, with the operator's kind.
var opsEverestTypes = map[string][2]string{
	"pxc":        {"PerconaXtraDBCluster", "Percona XtraDB Cluster"},
	"psmdb":      {"PerconaServerMongoDB", "Percona Server for MongoDB"},
	"postgresql": {"PerconaPGCluster", "PostgreSQL"},
}

// opsEverestChild is the operator's resource beneath a DatabaseCluster: owned by it, or of its name.
func opsEverestChild(c *opsCase, o *opsObj) *opsObj {
	for _, k := range c.To(o, edgeOwns) {
		if k8sIsDatabaseKind(k.Kind) {
			return k
		}
	}
	if t, ok := opsEverestTypes[o.Str("spec.engine.type")]; ok {
		return c.Obj(t[0], o.Metadata.Namespace, o.Metadata.Name)
	}
	return nil
}

func opsDBEverest(c *opsCase, cl *opsCluster) *opsDBView {
	o := c.ByRef(cl.Obj)
	if o == nil || !strings.EqualFold(o.Kind, "DatabaseCluster") {
		return nil
	}
	typ := opsEverestTypes[o.Str("spec.engine.type")]
	engine := firstNonEmpty(typ[1], o.Str("spec.engine.type"), "database")
	state := o.Str("status.status")
	said := opsFact{Label: "OpenEverest says", Value: firstNonEmpty(state, "nothing yet"), Tone: opsDBStateTone(state), Cite: opsEngCiteP(c.Cite(o, "status.status", "The DatabaseCluster's status is "+firstNonEmpty(state, "not written")+"."))}
	if m := o.Str("status.message"); m != "" {
		said.Hint = k8sMaskText(m)
	}

	var v *opsDBView
	child := opsEverestChild(c, o)
	if child != nil {
		under := opsCluster{ID: cl.ID, Label: cl.Label, Engine: opsEngines[strings.ToLower(child.Kind)], Obj: child.Ref(), NS: child.Metadata.Namespace,
			State: opsDBCRState(child), Version: cl.Version, DB: cl.DB}
		if f := opsDBEngines[under.Engine]; f != nil {
			v = f(c, &under)
		}
	}
	if v == nil {
		v = &opsDBView{Tone: said.Tone, Members: []opsMember{}}
		if child == nil {
			v.Note = opsEngJoinSaid(v.Note, "The operator's own resource beneath this DatabaseCluster is not in the capture, so its members cannot be told apart.")
			if state == "" {
				v.Lead = "OpenEverest has not written a status for " + o.Metadata.Name + ", and there is no operator's resource beneath it in the capture."
			} else {
				v.Lead = "OpenEverest calls " + o.Metadata.Name + " " + state + ". No operator's resource beneath it is in the capture."
			}
		} else {
			v.Lead = "OpenEverest calls " + o.Metadata.Name + " " + firstNonEmpty(state, "nothing yet") + "; the " + child.Kind + " beneath it says " + firstNonEmpty(opsDBCRState(child), "nothing yet") + "."
		}
	}
	v.Cluster, v.Engine = cl.ID, "everest"
	v.Title = "OpenEverest · " + engine + " " + o.Metadata.Name

	facts := []opsFact{said}
	if child != nil {
		cs := opsDBCRState(child)
		f := opsFact{Label: child.Kind + " says", Value: firstNonEmpty(cs, "nothing yet"), Tone: opsDBStateTone(cs),
			Cite: opsEngCiteP(c.Cite(child, opsDBCRStatePath(child), "The operator's resource says "+firstNonEmpty(cs, "nothing yet")+"."))}
		// The engine's reader says the same with more to it.
		if i := slices.IndexFunc(v.Facts, func(x opsFact) bool { return x.Label == "The operator says" }); i >= 0 {
			f = v.Facts[i]
			f.Label = child.Kind + " says"
			v.Facts = slices.Delete(v.Facts, i, i+1)
		}
		facts = append(facts, f)
		if a, b := opsDBStateTone(state), opsDBStateTone(cs); state != "" && cs != "" && a != b {
			facts[0].Tone = opsDBWorse(a, "warn")
			facts[0].Hint = strings.TrimSpace(facts[0].Hint + " The two do not agree: OpenEverest copies the operator's state, so one of them has not caught up, or the Everest operator is not running.")
			v.Lead = strings.TrimSuffix(v.Lead, ".") + ". OpenEverest says " + state + " while the operator's resource says " + cs + "."
			v.Tone = opsDBWorse(v.Tone, "warn")
		}
	}
	if ver := o.Str("spec.engine.version"); ver != "" {
		facts = append(facts, opsFact{Label: "Engine asked for", Value: engine + " " + ver, Cite: opsEngCiteP(c.Cite(o, "spec.engine.version", "The DatabaseCluster asks for version "+ver+"."))})
	}
	size, okS := o.Num("status.size")
	ready, okR := o.Num("status.ready")
	if okS && size > 0 {
		f := opsFact{Label: "Pods ready, by OpenEverest", Value: fmt.Sprintf("%.0f of %.0f", ready, size), Tone: "good",
			Hint: "It counts the proxies and the members together.", Cite: opsEngCiteP(c.Cite(o, "status.ready", fmt.Sprintf("OpenEverest counts %.0f of %.0f pods ready.", ready, size)))}
		if !okR || ready < size {
			f.Tone = "warn"
		}
		facts = append(facts, f)
	}
	if p := o.Str("spec.proxy.type"); p != "" {
		n := o.Str("spec.proxy.replicas")
		facts = append(facts, opsFact{Label: "Proxy", Value: strings.TrimSpace(p + " " + opsEngTimes(n)), Cite: opsEngCiteP(c.Cite(o, "spec.proxy.type", "The proxy asked for is "+p+"."))})
	}
	if h := o.Str("status.hostname"); h != "" {
		facts = append(facts, opsFact{Label: "Address", Value: h, Cite: opsEngCiteP(c.Cite(o, "status.hostname", "The address OpenEverest gives out."))})
	}
	if o.Str("spec.paused") == "true" {
		facts = append(facts, opsFact{Label: "Paused", Value: "yes, on purpose", Tone: "none", Cite: opsEngCiteP(c.Cite(o, "spec.paused", "The DatabaseCluster is paused."))})
	}
	facts = append(facts, opsEverestBackups(c, o)...)
	v.Facts = append(facts, v.Facts...)
	v.Links = append(v.Links, opsFact{Label: "DatabaseCluster", Value: o.Metadata.Namespace + "/" + o.Metadata.Name})
	if child != nil {
		v.Links = append(v.Links, opsFact{Label: child.Kind, Value: child.Metadata.Namespace + "/" + child.Metadata.Name})
	}
	if v.Recover != nil {
		// A change to the operator's resource is put back by Everest.
		v.Recover.Why = opsEngJoinSaid(v.Recover.Why, "OpenEverest owns the "+opsEngKindOf(child)+": change the DatabaseCluster, or the change is put back.")
	}
	return v
}

func opsEverestBackups(c *opsCase, o *opsObj) (out []opsFact) {
	runs := opsEngBackupRuns(c, "DatabaseClusterBackup", o.Metadata.Namespace, func(b *opsObj) bool { return b.Str("spec.dbClusterName") == o.Metadata.Name })
	return opsEngBackupFacts(c, runs, "OpenEverest backup")
}

func opsEngKindOf(o *opsObj) string {
	if o == nil {
		return "resource beneath it"
	}
	return o.Kind
}

func opsEngTimes(n string) string {
	if n == "" {
		return ""
	}
	return "× " + n
}

// ---------------------------------------------------------------- shared by the MongoDB and PostgreSQL readers

func opsEngCiteP(ct opsCite) *opsCite { return &ct }

func opsEngJoinSaid(a, b string) string {
	if a == "" || b == "" {
		return a + b
	}
	return a + " " + b
}

func opsDBCRStatePath(o *opsObj) string {
	for _, p := range []string{"status.state", "status.status", "status.phase"} {
		if o.Str(p) != "" {
			return p
		}
	}
	return "status"
}

func opsDBCRState(o *opsObj) string { return o.Str(opsDBCRStatePathOr(o)) }

func opsDBCRStatePathOr(o *opsObj) string {
	if p := opsDBCRStatePath(o); p != "status" {
		return p
	}
	return "status.state" // "" there
}

func opsDBStateTone(s string) string {
	switch l := strings.ToLower(s); {
	case l == "":
		return "none"
	case l == "ready", strings.Contains(l, "healthy state"):
		return "good"
	case l == "error", l == "failed", strings.Contains(l, "unrecoverable"), strings.Contains(l, "failing over"), strings.Contains(l, "not healthy"):
		return "bad"
	case l == "paused":
		return "none"
	}
	return "warn"
}

var opsDBToneRank = map[string]int{"": 0, "none": 1, "good": 2, "warn": 3, "bad": 4}

func opsDBWorse(a, b string) string {
	if opsDBToneRank[b] > opsDBToneRank[a] {
		return b
	}
	return a
}

// opsEngDBPods are the pods of a cluster by the labels its operator keeps; of the whole namespace where
// there is no custom resource to name it.
func opsEngDBPods(c *opsCase, cl *opsCluster, kinds ...string) (out []k8sDBPod) {
	name := ""
	if cl.Obj != nil {
		name = cl.Obj.Name
	}
	for _, it := range c.Moment.ofKind("Pod") {
		if it.Metadata.Namespace != cl.NS {
			continue
		}
		p, ok := k8sDBPodOf(it)
		if !ok || !slices.Contains(kinds, p.kind) || name != "" && p.cluster != name {
			continue
		}
		out = append(out, p)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if x, y := a.kind == "mongos", b.kind == "mongos"; x != y {
			return y // the routers come last
		}
		if a.set != b.set {
			return a.set < b.set
		}
		if ai, bi := strings.TrimRight(a.it.Metadata.Name, "0123456789"), strings.TrimRight(b.it.Metadata.Name, "0123456789"); ai != bi {
			return ai < bi
		}
		return a.ordinal < b.ordinal
	})
	return out
}

func (c *opsCase) engObj(it *k3dRawItem) *opsObj { return c.byUID[k8sUID(it)] }

// opsEngPodWord is what Kubernetes says of a pod and of the container the database runs in.
type opsEngPodWord struct {
	Word    string // "Running, ready"
	Up      bool   // the container runs
	Ready   bool   // the pod is Ready
	Started int64  // the container's start, ms
	Path    string // where it was read
}

func opsEngPodWordOf(o *opsObj, container string) (w opsEngPodWord) {
	if o == nil {
		return opsEngPodWord{Word: "not in the capture"}
	}
	st := k8sPodStatusOf(o.k3dRawItem)
	w.Ready, w.Path = k8sPodReady(o.k3dRawItem), "status.phase"
	phase := firstNonEmpty(st.Reason, st.Phase, "no status")
	if o.Metadata.DeletionTimestamp != "" {
		phase += ", being deleted"
		w.Path = "metadata.deletionTimestamp"
	}
	why := ""
	for _, ct := range st.ContainerStatuses {
		if ct.Name != container {
			continue
		}
		w.Path = "status.containerStatuses[name=" + container + "].state"
		switch s := ct.State; {
		case s.Running != nil:
			w.Up, w.Started = true, opsMS(s.Running.StartedAt)
		case s.Waiting != nil:
			why = container + " waits: " + firstNonEmpty(s.Waiting.Reason, "no reason given")
		case s.Terminated != nil:
			why = container + " ended: " + firstNonEmpty(s.Terminated.Reason, fmt.Sprintf("exit code %d", s.Terminated.ExitCode))
		}
		if ct.RestartCount > 0 {
			why = opsEngComma(why, fmt.Sprintf("%d %s", ct.RestartCount, plural(ct.RestartCount, "restart", "restarts")))
		}
	}
	if st.Phase == "Pending" && why == "" {
		for _, cd := range st.Conditions {
			if cd.Type == "PodScheduled" && cd.Status != "True" {
				why, w.Path = "not placed on a node: "+firstNonEmpty(cd.Reason, "no reason given"), "status.conditions[type=PodScheduled].reason"
			}
		}
	}
	if st.Phase != "Running" && st.Phase != "" {
		w.Up = false
	}
	switch {
	case w.Ready:
		w.Word = opsEngComma(phase, "ready")
	case st.Phase == "Running":
		w.Word = opsEngComma(phase, "not ready")
	default:
		w.Word = phase
	}
	w.Word = opsEngComma(w.Word, why)
	return w
}

func opsEngComma(a, b string) string {
	if a == "" || b == "" {
		return a + b
	}
	return a + ", " + b
}

// opsEngPodLogs are a pod's own logs in both layouts: logs.txt (every container's in one), or one file per
// container. containers names the ones wanted, in that order; the old layout's file is given whatever
// is asked.
func opsEngPodLogs(c *opsCase, o *opsObj, containers ...string) (out []string) {
	dir := o.Metadata.Namespace + "/" + o.Metadata.Name + "/"
	for _, n := range containers {
		if len(c.Files[dir+n+".log"]) > 0 {
			out = append(out, dir+n+".log")
		}
	}
	if len(c.Files[dir+"logs.txt"]) > 0 {
		out = append(out, dir+"logs.txt")
	}
	return out
}

// engCite is CiteLine for a log or a report, without masking the whole file for five lines of it: a mongod
// log has megabytes. Enough lines before are read with it to know a private key when it is inside one.
func (c *opsCase) engCite(file string, line int, mark, claim string) opsCite {
	if strings.HasSuffix(file, ".yaml") || line < 1 {
		return c.CiteLine(file, line, mark, claim)
	}
	data, from := c.Files[file], max(1, line-80)
	for n := 1; n < from && len(data) > 0; n++ {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			data = nil
			break
		}
		data = data[i+1:]
	}
	end := 0
	for n := from; n <= line+2 && end < len(data); n++ {
		i := bytes.IndexByte(data[end:], '\n')
		if i < 0 {
			end = len(data)
			break
		}
		end += i + 1
	}
	l := opsMaskLines(file, data[:end])
	ct := opsCite{Claim: claim, File: file}
	if line-from >= len(l) {
		return ct
	}
	ct.Line = line
	for n := max(from, line-2); n <= line+2 && n-from < len(l); n++ {
		t := l[n-from]
		if len(t) > 600 {
			t = opsAround(t, mark, 600)
		}
		x := opsLine{N: n, Text: t}
		if n == line {
			if x.Mark = mark; mark == "" || !strings.Contains(t, mark) {
				x.Mark = strings.TrimSpace(t)
			}
		}
		ct.Excerpt = append(ct.Excerpt, x)
	}
	return ct
}

// opsEngEachLine gives every line of a file with its number, without a copy of the file.
func opsEngEachLine(data []byte, f func(n int, l []byte)) {
	for n := 1; len(data) > 0; n++ {
		l := data
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			l, data = data[:i], data[i+1:]
		} else {
			data = nil
		}
		f(n, bytes.TrimSuffix(l, []byte("\r")))
	}
}

// opsClock is a time as the sentences of these views write it. The date is there when it is not the
// capture's.
func (c *opsCase) engClock(ms int64) string {
	if ms == 0 {
		return "an unknown time"
	}
	t := time.UnixMilli(ms).UTC()
	if t.Format("2006-01-02") == c.At.UTC().Format("2006-01-02") {
		return t.Format("15:04:05") + " UTC"
	}
	return t.Format("2006-01-02 15:04") + " UTC"
}

func opsEngAge(from, to int64) string {
	d := time.Duration(max(0, to-from)) * time.Millisecond
	switch {
	case d < 90*time.Second:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	case d < 2*time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

func opsEngNames(l []string) string {
	switch len(l) {
	case 0:
		return ""
	case 1:
		return l[0]
	}
	return strings.Join(l[:len(l)-1], ", ") + " and " + l[len(l)-1]
}

// ---- backups, in the few words these views need. The Backups tab is the whole reading.

type opsEngRun1 struct {
	o     *opsObj
	state string // succeeded | failed | running
	said  string
	path  string // of the state
	at    int64  // its end, or its start
}

func opsEngBackupRuns(c *opsCase, kind, ns string, mine func(*opsObj) bool) (out []opsEngRun1) {
	for _, b := range c.Kind(kind) {
		if b.Metadata.Namespace != ns || !mine(b) {
			continue
		}
		r := opsEngRun1{o: b, path: opsDBCRStatePathOr(b)}
		r.said = b.Str(r.path)
		switch strings.ToLower(r.said) {
		case "ready", "succeeded", "completed":
			r.state = "succeeded"
		case "error", "failed", "walarchivingfailing":
			r.state = "failed"
		default:
			r.state = "running"
		}
		r.at = b.Created()
		for _, p := range []string{"status.completed", "status.completedAt", "status.stoppedAt", "status.reconciliationTerminatedAt", "status.startedAt"} {
			if t := opsMS(b.Str(p)); t != 0 {
				r.at = t
				break
			}
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].at > out[j].at })
	return out
}

// opsEngReason is the cause inside an error that wraps a command's output: CloudNativePG puts the reply of
// the instance manager, a JSON line, in the middle of it.
func opsEngReason(s string) string {
	if i := strings.Index(s, `{"level":`); i >= 0 {
		var r struct{ Body, Error, Msg string }
		if json.NewDecoder(strings.NewReader(s[i:])).Decode(&r) == nil {
			return strings.TrimSpace(firstNonEmpty(r.Body, r.Error, r.Msg, s))
		}
	}
	return strings.TrimSpace(s)
}

// opsEngBackupFacts says the newest backup that succeeded, and the newest that failed when it came after.
func opsEngBackupFacts(c *opsCase, runs []opsEngRun1, label string) (out []opsFact) {
	good := slices.IndexFunc(runs, func(r opsEngRun1) bool { return r.state == "succeeded" })
	if bad := slices.IndexFunc(runs, func(r opsEngRun1) bool { return r.state == "failed" }); bad >= 0 && (good < 0 || bad < good) {
		r := runs[bad]
		f := opsFact{Label: label + ", failed", Value: r.o.Metadata.Name + " at " + c.engClock(r.at), Tone: "bad", Cite: opsEngCiteP(c.Cite(r.o, r.path, r.o.Metadata.Name+" ended as "+r.said+"."))}
		if e := firstNonEmpty(r.o.Str("status.error"), r.o.Str("status.message")); e != "" {
			f.Hint = k8sMaskText(truncate(opsEngReason(e), 300))
		}
		out = append(out, f)
	}
	if good >= 0 {
		r := runs[good]
		f := opsFact{Label: label, Value: r.o.Metadata.Name + ", " + opsEngAge(r.at, c.At.UnixMilli()) + " before the capture", Tone: "good",
			Cite: opsEngCiteP(c.Cite(r.o, r.path, r.o.Metadata.Name+" ended as "+r.said+" at "+c.engClock(r.at)+"."))}
		if d := firstNonEmpty(r.o.Str("status.destination"), r.o.Str("status.destinationPath")); d != "" {
			f.Hint = "Kept at " + d
		}
		out = append(out, f)
	} else if len(runs) == 0 {
		out = append(out, opsFact{Label: label, Value: "none in the capture", Tone: "none"})
	}
	return out
}

// ---- COPY blocks of a pg_gather report

// opsEngCopyRow is a row of a COPY block, with the line it is on.
type opsEngCopyRow struct {
	Line int
	V    map[string]string // a column with \N is not there
}

// opsEngPGCopyCols are the columns of the tables pg_gather writes without naming them.
var opsEngPGCopyCols = map[string][]string{
	"pg_archiver_stat": {"archived_count", "last_archived_wal", "last_archived_time", "last_failed_wal", "last_failed_time"},
}

// opsEngPGCopy reads the COPY blocks of the tables asked for. The report is a psql script: prose, echoed
// commands and blocks of tab-separated rows that end with a line of "\.". A table can come twice.
func opsEngPGCopy(data []byte, tables ...string) map[string][]opsEngCopyRow {
	out := map[string][]opsEngCopyRow{}
	var cols []string
	table, in, want := "", false, false
	opsEngEachLine(data, func(n int, l []byte) {
		if in {
			if string(l) == `\.` {
				in = false
				return
			}
			if !want {
				return
			}
			r := opsEngCopyRow{Line: n, V: map[string]string{}}
			for i, cell := range strings.Split(string(l), "\t") {
				if i < len(cols) && cell != `\N` {
					r.V[cols[i]] = opsEngCopyText(cell)
				}
			}
			out[table] = append(out[table], r)
			return
		}
		if !bytes.HasPrefix(l, []byte("COPY ")) || !bytes.HasSuffix(bytes.TrimSpace(l), []byte("FROM stdin;")) {
			return
		}
		head := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(string(l[5:])), "FROM stdin;"))
		name, list, named := strings.Cut(head, "(")
		table = strings.TrimSpace(name)
		cols = opsEngPGCopyCols[table]
		if named {
			cols = nil
			for _, x := range strings.Split(strings.TrimSuffix(strings.TrimSpace(list), ")"), ",") {
				cols = append(cols, strings.TrimSpace(x))
			}
		}
		in, want = true, slices.Contains(tables, table)
	})
	return out
}

// opsEngCopyText undoes the escapes of COPY's text format.
func opsEngCopyText(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 't':
			b.WriteByte('\t')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case 'v':
			b.WriteByte('\v')
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// opsEngPGTime reads the way PostgreSQL prints a time: "2026-12-23 14:36:14.253309+00".
func opsEngPGTime(s string) int64 {
	for _, f := range []string{"2006-01-02 15:04:05.999999-07", "2006-01-02 15:04:05.999999-0700", "2006-01-02 15:04:05.999999-07:00", "2006-01-02 15:04:05.999999 MST"} {
		if t, err := time.Parse(f, s); err == nil {
			return t.UnixMilli()
		}
	}
	return opsMS(s)
}

// opsEngLogTime reads a Patroni line's time, "2026-12-23 14:36:14,253".
func opsEngLogTime(s string) int64 {
	if t, err := time.Parse("2006-01-02 15:04:05.000", strings.Replace(s, ",", ".", 1)); err == nil {
		return t.UnixMilli()
	}
	return 0
}

func opsEngUnjson(s string, v any) bool { return s != "" && json.Unmarshal([]byte(s), v) == nil }
