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

// opsdbpg.go: PostgreSQL's own view of itself, for the three operators DBCanvas knows. Percona's and
// Crunchy's run Patroni: `patronictl list` where the collector kept it, the status Patroni keeps as an
// annotation on each pod, pg_gather's report, and Patroni's log. CloudNativePG has no Patroni: its
// instance manager reports to the Cluster's status.

// ---------------------------------------------------------------- patronictl list

type opsPatroniRow struct {
	File                    string
	Line                    int
	Member, Role, State, TL string
	Receive, RecvLag        string
	Replay, Lag             string
	Host                    string
	PendingRestart, Tags    string
}

// opsPatroniList reads the table. The newer one has two columns called Lag, after Receive LSN and after
// Replay LSN; the older has one, "Lag in MB".
func opsPatroniList(file string, data []byte) (out []opsPatroniRow, title string) {
	var head []string
	opsEngEachLine(data, func(n int, b []byte) {
		l := strings.TrimSpace(string(b))
		if strings.HasPrefix(l, "+ Cluster:") {
			title = strings.TrimSpace(strings.Trim(strings.TrimPrefix(l, "+ Cluster:"), "-+ "))
			head = nil
			return
		}
		if !strings.HasPrefix(l, "|") {
			return
		}
		cells := strings.Split(strings.Trim(l, "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if head == nil {
			prev := ""
			for _, h := range cells {
				h = strings.ToLower(h)
				if strings.HasPrefix(h, "lag") {
					h = "lag"
					if prev == "receive lsn" {
						h = "receive lag"
					}
				}
				head = append(head, h)
				prev = h
			}
			return
		}
		r := opsPatroniRow{File: file, Line: n}
		for i, v := range cells {
			if i >= len(head) {
				break
			}
			switch head[i] {
			case "member":
				r.Member = v
			case "host":
				r.Host = v
			case "role":
				r.Role = v
			case "state":
				r.State = v
			case "tl":
				r.TL = v
			case "receive lsn":
				r.Receive = v
			case "receive lag":
				r.RecvLag = v
			case "replay lsn":
				r.Replay = v
			case "lag", "replay lag":
				r.Lag = v
			case "pending restart":
				r.PendingRestart = v
			case "tags":
				r.Tags = v
			}
		}
		if r.Member != "" {
			out = append(out, r)
		}
	})
	return out, title
}

// ---------------------------------------------------------------- Patroni's annotation and log

// opsPatroniNote is what Patroni writes on its own pod, at each turn of its loop.
type opsPatroniNote struct {
	State       string `json:"state"`
	Role        string `json:"role"`
	Version     string `json:"version"`
	Xlog        uint64 `json:"xlog_location"`
	Replay      uint64 `json:"replay_lsn"`
	Receive     uint64 `json:"receive_lsn"`
	Replication string `json:"replication_state"`
	Timeline    int    `json:"timeline"`
	Pending     bool   `json:"pending_restart"`
}

func opsPatroniNoteOf(o *opsObj) (n opsPatroniNote, ok bool) {
	ok = opsEngUnjson(o.Metadata.Annotations["status"], &n) && (n.Role != "" || n.State != "")
	return n, ok
}

var (
	opsPatroniLine   = regexp.MustCompile(`^(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d,\d{3}) (INFO|WARNING|ERROR|CRITICAL): (.*)$`)
	opsPGVersionLine = regexp.MustCompile(`(?:starting PostgreSQL|postgres \(PostgreSQL\)) (\d+(?:\.\d+)*)`)
	opsPGVersionNum  = regexp.MustCompile(`^(?:PostgreSQL )?(\d+(?:\.\d+)*)`)
)

type opsPGLine struct {
	File, Text string
	N          int
	At         int64
}

// opsPGSaid is what one member's log says about its part.
type opsPGSaid struct {
	Loop     *opsPGLine // Patroni's last word of itself: "no action. I am (x), the leader with the lock"
	Role     string     // primary | replica, by that line
	Promoted *opsPGLine
	Bad      *opsPGLine // the last ERROR or CRITICAL
	Archive  *opsPGLine // the last failure to archive, by CloudNativePG's instance manager
	Fatal    *opsPGLine // the server's last FATAL that is not a client's, or PANIC
	Version  *opsPGLine
	Ver      string
}

func opsPGLog(c *opsCase, pod *opsObj) *opsPGSaid {
	return opsMemo(c, "pglog/"+pod.Metadata.Namespace+"/"+pod.Metadata.Name, func() *opsPGSaid {
		s := &opsPGSaid{}
		files := opsEngPodLogs(c, pod, "postgres-startup", "database", "postgres")
		dir := pod.Metadata.Namespace + "/" + pod.Metadata.Name + "/pg_log/"
		var more []string
		for f := range c.Files {
			if strings.HasPrefix(f, dir) {
				more = append(more, f)
			}
		}
		sort.Strings(more)
		put := func(p **opsPGLine, l opsPGLine) {
			if *p == nil || l.At >= (*p).At {
				*p = &l
			}
		}
		for _, file := range append(files, more...) {
			opsEngEachLine(c.Files[file], func(n int, b []byte) {
				if m := opsPatroniLine.FindSubmatch(b); m != nil {
					l := opsPGLine{file, string(m[3]), n, opsEngLogTime(string(m[1]))}
					switch {
					case string(m[2]) == "ERROR" || string(m[2]) == "CRITICAL":
						put(&s.Bad, l)
					case strings.Contains(l.Text, "the leader with the lock") || strings.HasPrefix(l.Text, "promoted self to leader"):
						s.Role = "primary"
						put(&s.Loop, l)
						if strings.HasPrefix(l.Text, "promoted") {
							put(&s.Promoted, l)
						}
					case strings.Contains(l.Text, "a secondary, and following a leader"):
						s.Role = "replica"
						put(&s.Loop, l)
					case strings.HasPrefix(l.Text, "demot") || strings.HasPrefix(l.Text, "waiting for leader to bootstrap") || strings.HasPrefix(l.Text, "failed to start postgres"):
						s.Role = ""
						put(&s.Loop, l)
					}
					return
				}
				if bytes.Contains(b, []byte("PostgreSQL")) {
					if m := opsPGVersionLine.FindSubmatch(b); m != nil {
						s.Ver, s.Version = string(m[1]), &opsPGLine{file, string(m[0]), n, 0}
					}
				}
				// CloudNativePG's instance manager writes PostgreSQL's records as JSON.
				if b2 := bytes.TrimSpace(b); len(b2) > 0 && b2[0] == '{' && (bytes.Contains(b2, []byte(`"FATAL"`)) || bytes.Contains(b2, []byte(`"PANIC"`)) || bytes.Contains(b2, []byte("promoted successfully")) || bytes.Contains(b2, []byte(`"level":"error"`))) {
					var r struct {
						TS, Msg, Level, Logger, Error string
						Record                        struct {
							Sev     string `json:"error_severity"`
							Message string `json:"message"`
							Backend string `json:"backend_type"`
						} `json:"record"`
					}
					if !opsEngUnjson(string(b2), &r) {
						return
					}
					if strings.Contains(r.Msg, "promoted successfully") {
						put(&s.Promoted, opsPGLine{file, r.Msg, n, opsMS(r.TS)})
					} else if r.Level == "error" && !strings.Contains(r.Error, "switchover in progress") && (strings.Contains(r.Msg, "wal-archive") || strings.Contains(r.Msg, "ArchiveWAL") || strings.Contains(r.Msg, "recover credentials")) {
						put(&s.Archive, opsPGLine{file, r.Msg + ": " + r.Error, n, opsMS(r.TS)})
					} else if r.Record.Sev == "PANIC" || r.Record.Sev == "FATAL" && r.Record.Backend != "client backend" {
						put(&s.Fatal, opsPGLine{file, r.Record.Message, n, opsMS(r.TS)})
					}
					return
				}
				if bytes.Contains(b, []byte(" PANIC: ")) || bytes.Contains(b, []byte("could not start server")) {
					t := string(b)
					put(&s.Fatal, opsPGLine{file, strings.TrimSpace(t), n, opsEngPGStamp(t)})
				}
			})
		}
		return s
	})
}

// opsEngPGStamp is the time a server line begins with: "2026-12-23 14:35:25.662 UTC [122] …".
func opsEngPGStamp(l string) int64 {
	if len(l) > 27 {
		return opsEngPGTime(l[:27])
	}
	return 0
}

// ---------------------------------------------------------------- pg_gather

type opsPGReport struct {
	File string
	T    map[string][]opsEngCopyRow
}

func (r *opsPGReport) one(table string) (opsEngCopyRow, bool) {
	if r == nil || len(r.T[table]) == 0 {
		return opsEngCopyRow{}, false
	}
	return r.T[table][0], true
}

// conf is a setting as the server had it, with its line.
func (r *opsPGReport) conf(name string) (opsEngCopyRow, bool) {
	if r != nil {
		for _, x := range r.T["pg_get_confs"] {
			if x.V["name"] == name {
				return x, true
			}
		}
	}
	return opsEngCopyRow{}, false
}

func opsPGGather(c *opsCase, pod *opsObj) *opsPGReport {
	return opsMemo(c, "pggather/"+pod.Metadata.Namespace+"/"+pod.Metadata.Name, func() *opsPGReport {
		r := &opsPGReport{File: pod.Metadata.Namespace + "/" + pod.Metadata.Name + "/summary.txt"}
		if !bytes.Contains(c.Files[r.File], []byte("COPY pg_gather")) {
			return nil
		}
		r.T = opsEngPGCopy(c.Files[r.File], "pg_gather", "pg_get_confs", "pg_get_db", "pg_replication_stat", "pg_archiver_stat", "pg_get_slots", "pg_get_activity", "pg_gather_end")
		// The collector reaches each pod through a port-forward. A replica's connection to its primary
		// carries its own name: a report with another pod's is not this pod's.
		if x, ok := r.conf("primary_conninfo"); ok {
			if _, n, ok := strings.Cut(x.V["setting"], "application_name="); ok {
				if n, _, _ = strings.Cut(n, " "); n != "" && n != pod.Metadata.Name && c.Obj("Pod", pod.Metadata.Namespace, n) != nil {
					return nil
				}
			}
		}
		return r
	})
}

// ---------------------------------------------------------------- versions, memory, data

func opsPGKind(pod *opsObj) (k8sDBPod, bool) {
	if pod == nil {
		return k8sDBPod{}, false
	}
	p, ok := k8sDBPodOf(pod.k3dRawItem)
	return p, ok && p.kind == "pg"
}

// opsPGCR is the custom resource of an instance, Percona's above Crunchy's.
func opsPGCR(c *opsCase, pod *opsObj) *opsObj {
	p, ok := opsPGKind(pod)
	if !ok {
		return nil
	}
	if pod.Metadata.Labels["cnpg.io/cluster"] != "" {
		return c.Obj("Cluster", pod.Metadata.Namespace, p.cluster)
	}
	if o := c.Obj("PerconaPGCluster", pod.Metadata.Namespace, p.cluster); o != nil {
		return o
	}
	return c.Obj("PostgresCluster", pod.Metadata.Namespace, p.cluster)
}

// opsRunPG is the version a member runs, by its own word.
func opsRunPG(c *opsCase, pod *opsObj) (string, opsCite, bool) {
	if _, ok := opsPGKind(pod); !ok {
		return "", opsCite{}, false
	}
	if g := opsPGGather(c, pod); g != nil {
		if r, ok := g.one("pg_gather"); ok {
			if m := opsPGVersionNum.FindStringSubmatch(r.V["ver"]); m != nil {
				return m[1], c.engCite(g.File, r.Line, "PostgreSQL "+m[1], pod.Metadata.Name+" runs PostgreSQL "+m[1]+", says pg_gather."), true
			}
		}
	}
	if s := opsPGLog(c, pod); s.Version != nil {
		return s.Ver, c.engCite(s.Version.File, s.Version.N, s.Version.Text, pod.Metadata.Name+" wrote its version when it started: PostgreSQL "+s.Ver+"."), true
	}
	return "", opsCite{}, false
}

var opsPGSizeRE = regexp.MustCompile(`^\s*([0-9.]+)\s*(B|kB|MB|GB|TB|8kB)?\s*$`)

// opsEngPGSize reads a size as PostgreSQL writes it. A bare number counts in unit: shared_buffers is in
// blocks of 8 kB.
func opsEngPGSize(s, unit string) (int64, bool) {
	m := opsPGSizeRE.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	f, err := strconv.ParseFloat(m[1], 64)
	mult, ok := map[string]float64{"B": 1, "kB": 1 << 10, "8kB": 8 << 10, "MB": 1 << 20, "GB": 1 << 30, "TB": 1 << 40}[firstNonEmpty(m[2], unit, "8kB")]
	return int64(f * mult), err == nil && ok
}

// opsPGParam is where each operator keeps a server parameter in its custom resource.
func opsPGParam(cr *opsObj, name string) (path, value string) {
	for _, p := range []string{"spec.postgresql.parameters.", "spec.config.parameters.", "spec.patroni.dynamicConfiguration.postgresql.parameters."} {
		if v := cr.Str(p + name); v != "" {
			return p + name, v
		}
	}
	return "", ""
}

// opsMemPG is shared_buffers: as the running server had it, as the custom resource sets it, or
// PostgreSQL's default.
func opsMemPG(c *opsCase, pod *opsObj) (int64, opsCite, bool) {
	if _, ok := opsPGKind(pod); !ok {
		return 0, opsCite{}, false
	}
	if g := opsPGGather(c, pod); g != nil {
		if r, ok := g.conf("shared_buffers"); ok {
			if n, ok := opsEngPGSize(r.V["setting"], r.V["unit"]); ok {
				return n, c.engCite(g.File, r.Line, "shared_buffers", "shared_buffers was "+k8sMemText(n)+" in the running server, says pg_gather."), true
			}
		}
	}
	cr := opsPGCR(c, pod)
	if cr == nil {
		return 0, opsCite{}, false
	}
	if at, v := opsPGParam(cr, "shared_buffers"); at != "" {
		if n, ok := opsEngPGSize(v, "8kB"); ok {
			return n, c.Cite(cr, at, "The custom resource sets shared_buffers to "+v+"."), true
		}
		return 0, opsCite{}, false
	}
	return 128 << 20, c.Cite(cr, "spec", "The custom resource does not set shared_buffers, so it is PostgreSQL's default, 128 MB."), true
}

// opsDataPG is the size of the databases together, as the server counts them. The write-ahead log and
// the server's logs are on the same claim and are not in it.
func opsDataPG(c *opsCase, pod *opsObj) (int64, opsCite, bool) {
	if _, ok := opsPGKind(pod); !ok {
		return 0, opsCite{}, false
	}
	g := opsPGGather(c, pod)
	if g == nil {
		return 0, opsCite{}, false
	}
	sum, line, big := int64(0), 0, int64(-1)
	for _, r := range g.T["pg_get_db"] {
		n, err := strconv.ParseInt(r.V["db_size"], 10, 64)
		if err != nil {
			continue
		}
		sum += n
		if n > big {
			big, line = n, r.Line
		}
	}
	if line == 0 {
		return 0, opsCite{}, false
	}
	return sum, c.engCite(g.File, line, strconv.FormatInt(big, 10), "The databases of "+pod.Metadata.Name+" take "+k8sMemText(sum)+" together, says pg_gather; the write-ahead log is not counted."), true
}

// ---------------------------------------------------------------- the view

// opsPGMember is what is known of one instance before it is put in words.
type opsPGMember struct {
	o      *opsObj
	w      opsEngPodWord
	m      opsMember
	tl     int
	lsn    uint64
	lsnHow string
	serves bool // it is the primary and its server runs
	ip     string
}

func opsDBPG(c *opsCase, cl *opsCluster) *opsDBView {
	if cl == nil || cl.Engine != "" && cl.Engine != "pg" && cl.Engine != "pgo" && cl.Engine != "cnpg" {
		return nil
	}
	cr := c.ByRef(cl.Obj)
	pods := opsEngDBPods(c, cl, "pg")
	if cr == nil && len(pods) == 0 {
		return nil
	}
	name, engine := cl.NS, cl.Engine
	if cr != nil {
		name = cr.Metadata.Name
	} else {
		name = pods[0].cluster
		if engine == "" {
			engine = "pgo"
			if pods[0].it.Metadata.Labels["cnpg.io/cluster"] != "" {
				engine = "cnpg"
			}
		}
	}
	v := &opsDBView{Cluster: cl.ID, Engine: engine, Members: []opsMember{},
		Title: map[string]string{"pg": "PostgreSQL ", "pgo": "PostgreSQL (Crunchy) ", "cnpg": "PostgreSQL (CloudNativePG) "}[engine] + name}

	var ms []*opsPGMember
	if engine == "cnpg" {
		ms = opsCNPGMembers(c, cr, pods)
	} else {
		ms = opsPatroniMembers(c, pods)
	}
	opsPGFinish(c, ms)
	for _, m := range ms {
		v.Members = append(v.Members, m.m)
	}
	want := 0
	if engine == "cnpg" {
		want = opsEngInt(cr, "spec.instances")
	} else if cr != nil {
		for i := range opsList(cr.Get("spec.instances")) {
			at := fmt.Sprintf("spec.instances[%d].replicas", i)
			if cr.Str(at) == "" {
				want++ // the default is one
			} else {
				want += opsEngInt(cr, at)
			}
		}
	}
	want = max(want, len(ms))
	off := opsPGOff(cr, engine)
	opsPGGroups(v, cr, ms, engine, want, off)
	opsPGLead(c, v, cr, ms, engine, name, want, off)
	v.Facts = append(v.Facts, opsPGState(c, cr, engine)...)
	if engine == "cnpg" {
		v.Facts = append(v.Facts, opsCNPGFacts(c, cr, ms)...)
	} else {
		v.Facts = append(v.Facts, opsPatroniFacts(c, cl, cr, ms)...)
	}
	v.Facts = append(v.Facts, opsPGServerFacts(c, ms)...)
	v.Facts = append(v.Facts, opsPGPoolers(c, cl, cr, engine)...)
	restoring := false
	if cr != nil && cr.Str("status.pgbackrest.restore.finished") == "false" && cr.Str("status.pgbackrest.restore.id") != "" {
		restoring = true
		v.Facts = append(v.Facts, opsFact{Label: "A restore is running", Value: cr.Str("status.pgbackrest.restore.id"), Tone: "warn", Hint: "The operator stops the instances for it: what is down now is down on purpose.",
			Cite: opsEngCiteP(c.Cite(cr, "status.pgbackrest.restore.finished", "The restore has not finished."))})
		v.Lead += " A restore is running: the operator stops the instances for it."
	}
	if off == "" && !restoring {
		v.Recover = opsPGRecover(c, cl, cr, ms, engine, want)
	}
	if slices.ContainsFunc(ms, func(m *opsPGMember) bool { return m.m.Role == "replica" && m.w.Up && m.m.Lag == "" }) {
		if engine == "cnpg" {
			v.Note = opsEngJoinSaid(v.Note, "CloudNativePG does not write replication lag in its status, so it is not in the capture. `kubectl cnpg status "+name+"` gives it.")
		} else {
			v.Note = opsEngJoinSaid(v.Note, "Replication lag is not in this capture for every replica. `patronictl list`, run in a member's database container, gives it.")
		}
	}
	return v
}

// opsPGOff says that the cluster was stopped on purpose, and how.
func opsPGOff(cr *opsObj, engine string) string {
	switch {
	case cr == nil:
	case engine == "cnpg" && cr.Metadata.Annotations["cnpg.io/hibernation"] == "on":
		return "hibernated on purpose, by the annotation cnpg.io/hibernation"
	case engine == "pg" && cr.Str("spec.pause") == "true":
		return "paused on purpose: the custom resource has pause: true"
	case engine == "pgo" && cr.Str("spec.shutdown") == "true":
		return "shut down on purpose: the custom resource has shutdown: true"
	}
	return ""
}

func opsPatroniRole(s string) string {
	switch strings.ToLower(s) {
	case "leader", "primary", "master":
		return "primary"
	case "standby leader", "standby_leader":
		return "standby leader"
	case "":
		return ""
	}
	return "replica" // Replica, Sync Standby, Quorum Standby
}

func opsPatroniMembers(c *opsCase, pods []k8sDBPod) (out []*opsPGMember) {
	// Each pod's file lists the whole cluster. The pod's own is read for it, any other's when it has none.
	rows := map[string]opsPatroniRow{}
	for _, p := range pods {
		file := p.it.Metadata.Namespace + "/" + p.it.Metadata.Name + "/patronictl-list.log"
		l, _ := opsPatroniList(file, c.Files[file])
		for _, r := range l {
			if _, ok := rows[r.Member]; !ok || r.Member == p.it.Metadata.Name {
				rows[r.Member] = r
			}
		}
	}
	for _, p := range pods {
		o := c.engObj(p.it)
		n := o.Metadata.Name
		x := &opsPGMember{o: o, w: opsEngPodWordOf(o, "database"), ip: k8sPodStatusOf(p.it).PodIP}
		m := &x.m
		*m = opsMember{Obj: o.Ref(), Name: n, Pod: x.w.Word, Group: o.Metadata.Labels[pgoLabel+"instance-set"]}
		podCite := c.Cite(o, x.w.Path, n+" is "+x.w.Word+".")
		note, noted := opsPatroniNoteOf(o)
		log := opsPGLog(c, o)
		g := opsPGGather(c, o)
		row, listed := rows[n]
		label := opsPatroniRole(o.Metadata.Labels[pgoLabel+"role"])

		last, lastCite := "", opsCite{} // its part before it stopped
		if noted {
			last, lastCite = opsPatroniRole(note.Role), c.Cite(o, "metadata.annotations.status", "Patroni's last status on the pod: "+note.Role+", "+note.State+".")
		} else if label != "" {
			last, lastCite = label, c.Cite(o, "metadata.labels."+pgoLabel+"role", "The pod's label still says "+label+".")
			lastCite = opsEngCiteLabel(c, o, pgoLabel+"role", "The pod's label says "+label+".")
		}
		switch {
		case !x.w.Up && !(listed && strings.EqualFold(row.State, "running")):
			m.State, m.Tone = "not running", "bad"
			if strings.Contains(x.w.Word, "Pending") || strings.Contains(x.w.Word, "PodInitializing") {
				m.State, m.Tone = "not started", "warn"
			}
			m.How = "The pod's status: its database container does not run."
			m.Cites = append(m.Cites, podCite)
			if last != "" {
				m.Cells = append(m.Cells, opsFact{Label: "Last known", Value: last, Hint: "From before it stopped: it is not its part now.", Cite: &lastCite})
				m.How += " It was a " + last + " when Patroni last wrote."
				m.Cites = append(m.Cites, lastCite)
			}
		case listed:
			m.Role, m.State = opsPatroniRole(row.Role), firstNonEmpty(row.State, "unknown")
			m.How = "patronictl list, run by the collector at the capture."
			m.Cites = append(m.Cites, c.engCite(row.File, row.Line, row.Member, "patronictl lists "+n+" as "+row.Role+", "+m.State+"."))
			if row.PendingRestart != "" {
				m.Cells = append(m.Cells, opsFact{Label: "Pending restart", Value: row.PendingRestart, Tone: "warn", Hint: "A changed setting takes effect only after a restart."})
			}
		case noted:
			m.Role, m.State = opsPatroniRole(note.Role), firstNonEmpty(note.Replication, note.State, "unknown")
			m.How = "The status Patroni keeps as an annotation on the pod, written at each turn of its loop."
			m.Cites = append(m.Cites, lastCite)
			if note.Pending {
				m.Cells = append(m.Cells, opsFact{Label: "Pending restart", Value: "yes", Tone: "warn", Hint: "A changed setting takes effect only after a restart."})
			}
		case g != nil:
			r, _ := g.one("pg_gather")
			m.Role, m.State = "primary", "taking writes"
			if r.V["recovery"] == "t" {
				m.Role, m.State = "replica", "in recovery"
			}
			m.How = "pg_gather, which asked the server at the capture."
			m.Cites = append(m.Cites, c.engCite(g.File, r.Line, "", n+" is "+m.State+"."))
		case log.Loop != nil:
			m.Role, m.State, m.At = log.Role, "unknown", log.Loop.At
			if log.Role != "" {
				m.State = "running"
			}
			m.How = "Patroni's log, at " + c.engClock(m.At) + "."
			m.Cites = append(m.Cites, opsPGCite(c, log.Loop, "Patroni wrote: "+log.Loop.Text))
		default:
			m.Role, m.State = label, "unknown"
			m.How = "Only the pod's label speaks, and it gives the role: whether the server streams is not in the capture."
			if label == "" {
				m.How = "Not in the capture: no patronictl list, no status of Patroni on the pod, and nothing in its log."
			} else {
				m.Cites = append(m.Cites, lastCite)
				if x.w.Ready {
					m.State = "running"
					m.How = "The pod's label gives the role; that it runs is inferred from its readiness probe, which asks Patroni. Whether it streams is not in the capture."
				}
			}
		}
		if len(m.Cites) == 0 || m.State != "not running" && m.State != "not started" {
			m.Cites = append(m.Cites, podCite)
		}
		// Position and timeline, from the same places.
		running := m.State != "not running" && m.State != "not started"
		if listed && running {
			x.tl, _ = strconv.Atoi(row.TL)
			if l, ok := pgLSNParse(firstNonEmpty(row.Replay, row.Receive)); ok {
				x.lsn, x.lsnHow = l, "patronictl list"
			}
			if lag := row.Lag; lag != "" && m.Role != "primary" {
				if _, err := strconv.Atoi(lag); err == nil {
					lag += " MB"
				}
				m.Lag = lag
			}
			if row.RecvLag != "" && row.RecvLag != row.Lag && row.RecvLag != "0" {
				m.Cells = append(m.Cells, opsFact{Label: "Not received yet", Value: row.RecvLag + " MB", Tone: "warn"})
			}
		}
		if noted {
			if x.tl == 0 {
				x.tl = note.Timeline
			}
			if x.lsn == 0 && (m.Role == "primary" || last == "primary") && note.Xlog > 0 {
				x.lsn, x.lsnHow = note.Xlog, "Patroni's status on the pod"
			} else if x.lsn == 0 && max(note.Replay, note.Receive, note.Xlog) > 0 {
				x.lsn, x.lsnHow = max(note.Replay, note.Receive, note.Xlog), "Patroni's status on the pod"
			}
		}
		if r, ok := g.one("pg_gather"); ok {
			if x.tl == 0 {
				x.tl, _ = strconv.Atoi(r.V["timeline"])
			}
			// Two words for one member: whichever is older is of another moment.
			if says := map[string]string{"f": "primary", "t": "replica"}[r.V["recovery"]]; says != "" && m.Role != "" && m.Role != says && m.Role != "standby leader" && running {
				m.Tone = "warn"
				m.How += " pg_gather found it " + map[string]string{"f": "taking writes", "t": "in recovery"}[r.V["recovery"]] + " at " + c.engClock(opsEngPGTime(r.V["collect_ts"])) + ": the part changed between the two."
				m.Cites = append(m.Cites, c.engCite(g.File, r.Line, "", "pg_gather's row about the server."))
			}
		}
		if s := log.Bad; s != nil {
			ct := opsPGCite(c, s, "Patroni wrote: "+s.Text)
			f := opsFact{Label: "Last error of Patroni", Value: k8sMaskLog(truncate(s.Text, 200)), Hint: "At " + c.engClock(s.At), Cite: &ct}
			if c.At.UnixMilli()-s.At < 5*60000 {
				f.Tone = "warn"
			}
			m.Cells = append(m.Cells, f)
		}
		out = append(out, x)
	}
	return out
}

func opsPGCite(c *opsCase, l *opsPGLine, claim string) opsCite {
	ct := c.engCite(l.File, l.N, l.Text, k8sMaskLog(claim))
	ct.At = l.At
	return ct
}

// opsEngCiteLabel cites a label or an annotation: its key has dots and a slash in it, which a path takes
// for steps.
func opsEngCiteLabel(c *opsCase, o *opsObj, key, claim string) opsCite {
	if o.Line == 0 {
		return opsCite{Claim: claim, File: o.File, Obj: o.Ref()}
	}
	ct := c.CiteText(o.File, key+":", claim, o.Line)
	if ct.Line > o.End {
		ct = c.Cite(o, "metadata.labels", claim)
	}
	ct.Obj = o.Ref()
	return ct
}

// opsPGFinish adds what is read the same way for every operator: positions, lag, timelines, versions.
func opsPGFinish(c *opsCase, ms []*opsPGMember) {
	var lead *opsPGMember
	for _, x := range ms {
		if x.m.Role == "primary" || x.m.Role == "standby leader" {
			x.serves = x.w.Up && x.m.State != "not running" && x.m.State != "not started"
			if x.serves && (lead == nil || x.w.Ready && !lead.w.Ready) {
				lead = x
			}
		}
	}
	// The primary's list of who streams from it, by address.
	type seen struct {
		r    opsEngCopyRow
		file string
	}
	stream := map[string]seen{}
	if lead != nil {
		if g := opsPGGather(c, lead.o); g != nil {
			for _, r := range g.T["pg_replication_stat"] {
				stream[r.V["client_addr"]] = seen{r, g.File}
			}
		}
	}
	for _, x := range ms {
		m := &x.m
		if x.lsn > 0 {
			m.Pos = pgLSN(x.lsn)
		}
		if s, ok := stream[x.ip]; ok && x != lead && x.ip != "" {
			ct := c.engCite(s.file, s.r.Line, s.r.V["client_addr"], lead.o.Metadata.Name+" sends to "+x.o.Metadata.Name+": "+s.r.V["state"]+", "+firstNonEmpty(s.r.V["sync_state"], "async")+".")
			m.Cells = append(m.Cells, opsFact{Label: "Replication", Value: firstNonEmpty(s.r.V["sync_state"], "async"), Cite: &ct, Hint: "By the primary's pg_stat_replication: " + s.r.V["state"]})
			a, ok1 := pgLSNParse(s.r.V["sent_lsn"])
			b, ok2 := pgLSNParse(s.r.V["replay_lsn"])
			if m.Lag == "" && ok1 && ok2 {
				d := int64(0)
				if a > b {
					d = int64(a - b)
				}
				m.Lag = opsPGLagText(d)
				m.Cites = append(m.Cites, ct)
			}
		}
		if m.Lag == "" && lead != nil && x != lead && m.Role == "replica" && x.lsn > 0 && lead.lsn > 0 && x.lsnHow == lead.lsnHow && x.w.Up {
			d := int64(0)
			if lead.lsn > x.lsn {
				d = int64(lead.lsn - x.lsn)
			}
			m.Lag = "about " + opsPGLagText(d)
			m.Cells = append(m.Cells, opsFact{Label: "Lag, how", Value: "worked out", Hint: "The distance between what the primary and this member wrote as " + x.lsnHow + ", up to ten seconds apart."})
		}
		if x.tl > 0 {
			f := opsFact{Label: "Timeline", Value: strconv.Itoa(x.tl)}
			if lead != nil && lead.tl > 0 && x.tl != lead.tl && x != lead {
				f.Tone = "bad"
				f.Hint = fmt.Sprintf("The primary is on timeline %d. A member that stays on an older one split off at a failover: it needs pg_rewind or a new copy.", lead.tl)
				m.Tone = "bad"
			}
			m.Cells = append(m.Cells, f)
		}
		if ver, ct, ok := opsRunPG(c, x.o); ok {
			m.Version = ver
			m.Cites = append(m.Cites, ct)
		}
		if n, ct, ok := opsMemPG(c, x.o); ok {
			m.Cells = append(m.Cells, opsFact{Label: "shared_buffers", Value: k8sMemText(n), Cite: &ct})
		}
		if n, ct, ok := opsDataPG(c, x.o); ok {
			m.Cells = append(m.Cells, opsFact{Label: "Databases", Value: k8sMemText(n), Cite: &ct, Hint: "Without the write-ahead log."})
		}
		if f := opsPGLog(c, x.o).Fatal; f != nil {
			ct := opsPGCite(c, f, x.o.Metadata.Name+" wrote: "+truncate(f.Text, 200))
			m.Cells = append(m.Cells, opsFact{Label: "Last fatal error", Value: k8sMaskLog(truncate(f.Text, 200)), Hint: "At " + c.engClock(f.At), Tone: map[bool]string{true: "none", false: "bad"}[x.w.Ready], Cite: &ct})
		}
		if m.Tone == "" {
			m.Tone = opsPGTone(m.State, x.w.Ready)
		}
		if n, ok := opsLagMB(m.Lag); ok && n >= 16 {
			m.Tone = opsDBWorse(m.Tone, "warn")
		}
	}
}

func opsPGLagText(b int64) string {
	if b == 0 {
		return "0 bytes"
	}
	return whyBytes(b)
}

// opsLagMB reads a lag of either form back as MB.
func opsLagMB(s string) (float64, bool) {
	f := strings.Fields(strings.TrimPrefix(s, "about "))
	if len(f) != 2 {
		return 0, false
	}
	n, err := strconv.ParseFloat(f[0], 64)
	mult, ok := map[string]float64{"bytes": 1.0 / (1 << 20), "KiB": 1.0 / 1024, "MB": 1, "MiB": 1, "GiB": 1024, "TiB": 1 << 20}[f[1]]
	return n * mult, err == nil && ok
}

func opsPGTone(state string, ready bool) string {
	switch s := strings.ToLower(state); {
	case s == "running", s == "streaming", s == "taking writes", s == "in recovery", s == "healthy":
		if ready {
			return "good"
		}
		return "warn"
	case s == "unknown":
		return "none"
	case strings.Contains(s, "fail"), strings.Contains(s, "crash"), s == "stopped", s == "not running":
		return "bad"
	}
	return "warn" // starting, in archive recovery, creating replica, stopping …
}

// ---------------------------------------------------------------- CloudNativePG

func opsCNPGMembers(c *opsCase, cr *opsObj, pods []k8sDBPod) (out []*opsPGMember) {
	in := func(list, name string) (string, bool) {
		l, _ := cr.Get("status.instancesStatus." + list).([]any)
		i := slices.IndexFunc(l, func(v any) bool { return opsText1(v) == name })
		return fmt.Sprintf("status.instancesStatus.%s[%d]", list, i), i >= 0
	}
	fenced := ""
	if cr != nil {
		fenced = cr.Metadata.Annotations["cnpg.io/fencedInstances"]
	}
	primary := cr.Str("status.currentPrimary")
	seen := map[string]bool{}
	for _, p := range pods {
		o := c.engObj(p.it)
		n := o.Metadata.Name
		seen[n] = true
		x := &opsPGMember{o: o, w: opsEngPodWordOf(o, "postgres"), ip: k8sPodStatusOf(p.it).PodIP}
		m := &x.m
		*m = opsMember{Obj: o.Ref(), Name: n, Pod: x.w.Word}
		podCite := c.Cite(o, x.w.Path, n+" is "+x.w.Word+".")
		rep := "status.instancesReportedState." + n
		if primary != "" {
			m.Role = "replica"
			if primary == n {
				m.Role = "primary"
			}
		} else if l := firstNonEmpty(o.Metadata.Labels["cnpg.io/instanceRole"], o.Metadata.Labels["role"]); l != "" {
			m.Role = l
		}
		x.tl = opsEngInt(cr, rep+".timeLineID")
		at, state := "", ""
		for _, s := range [][2]string{{"healthy", "healthy"}, {"replicating", "replicating, not ready"}, {"failed", "failed"}} {
			if p, ok := in(s[0], n); ok {
				at, state = p, s[1]
			}
		}
		switch {
		case !x.w.Up:
			m.State, m.Tone = "not running", "bad"
			m.How = "The pod's status: its postgres container does not run."
			m.Cites = append(m.Cites, podCite)
			if strings.Contains(x.w.Word, "PodInitializing") || strings.Contains(x.w.Word, "Pending") {
				m.State, m.Tone = "not started", "warn"
			}
			if m.Role != "" && (primary == n || cr.Get(rep) != nil) { // one that never reported has no part to remember
				m.Cells = append(m.Cells, opsFact{Label: "Last known", Value: m.Role, Hint: "By the Cluster's status, from before it stopped."})
				if primary != "" {
					m.Cites = append(m.Cites, c.Cite(cr, "status.currentPrimary", "The Cluster's status names "+primary+" as the primary."))
				}
			}
			m.Role = ""
			if primary == n {
				m.Role = "primary" // still the operator's word: opsPGFinish sees that it does not serve
			}
		case state != "":
			m.State = state
			m.How = "The Cluster's status: the operator asks each instance and lists it by how it answered."
			m.Cites = append(m.Cites, c.Cite(cr, at, "The operator lists "+n+" as "+strings.Split(state, ",")[0]+"."))
			if primary != "" {
				m.Cites = append(m.Cites, c.Cite(cr, "status.currentPrimary", "The primary is "+primary+"."))
			}
		default:
			m.State = "unknown"
			m.How = "The Cluster's status does not list this instance; only its pod speaks."
		}
		if strings.Contains(fenced, `"`+n+`"`) || strings.Contains(fenced, `"*"`) {
			ct := opsEngCiteLabel(c, cr, "cnpg.io/fencedInstances", n+" is fenced.")
			m.Cells = append(m.Cells, opsFact{Label: "Fenced", Value: "yes", Tone: "bad", Hint: "Somebody stopped PostgreSQL in this pod on purpose. It stays down until the annotation is removed.", Cite: &ct})
			m.State, m.Tone = "fenced", "bad"
		}
		if x.w.Up {
			m.Cites = append(m.Cites, podCite)
		}
		out = append(out, x)
	}
	// Instances the operator names that have no pod.
	names, _ := cr.Get("status.instanceNames").([]any)
	for i, v := range names {
		if n := opsText1(v); n != "" && !seen[n] {
			x := &opsPGMember{o: &opsObj{k3dRawItem: &k3dRawItem{}}, m: opsMember{Name: n, State: "no pod", Tone: "bad", Pod: "not in the capture",
				How:   "The Cluster's status names this instance; there is no pod of that name in the capture.",
				Cites: []opsCite{c.Cite(cr, fmt.Sprintf("status.instanceNames[%d]", i), n+" is one of the cluster's instances.")}}}
			if n == primary {
				x.m.Role = "primary"
			}
			out = append(out, x)
		}
	}
	return out
}

func opsCNPGFacts(c *opsCase, cr *opsObj, ms []*opsPGMember) (out []opsFact) {
	if cr == nil {
		return nil
	}
	cur, tgt := cr.Str("status.currentPrimary"), cr.Str("status.targetPrimary")
	if tgt != "" && cur != tgt {
		f := opsFact{Label: "Changing the primary", Value: "from " + firstNonEmpty(cur, "none") + " to " + tgt, Tone: "warn", Cite: opsEngCiteP(c.Cite(cr, "status.targetPrimary", "The operator wants "+tgt+" as the primary, and it is not yet."))}
		if tgt == "pending" {
			f.Value = "from " + firstNonEmpty(cur, "none") + ", the next one is not chosen"
			f.Hint = "The operator waits for the replicas to stop receiving before it picks one."
		}
		if t := opsMS(cr.Str("status.targetPrimaryTimestamp")); t > 0 {
			f.Hint = opsEngJoinSaid(f.Hint, "Asked for at "+c.engClock(t)+".")
		}
		out = append(out, f)
	} else if t := opsMS(cr.Str("status.currentPrimaryTimestamp")); cur != "" && t > 0 {
		out = append(out, opsFact{Label: "Primary since", Value: c.engClock(t), Cite: opsEngCiteP(c.Cite(cr, "status.currentPrimaryTimestamp", cur+" became the primary."))})
	}
	arch := "status.conditions[type=ContinuousArchiving]"
	hasStore := cr.Get("spec.backup.barmanObjectStore") != nil || len(opsList(cr.Get("spec.plugins"))) > 0
	switch s := cr.Str(arch + ".status"); {
	case s == "False":
		out = append(out, opsFact{Label: "WAL archive", Value: "failing", Tone: "bad", Hint: k8sMaskText(truncate(cr.Str(arch+".message"), 300)), Cite: opsEngCiteP(c.Cite(cr, arch+".status", "The operator says that archiving fails."))})
	case !hasStore:
		out = append(out, opsFact{Label: "WAL archive", Value: "no store is configured", Tone: "none", Hint: "Without one there is nothing to restore from but volume snapshots. The operator's condition reads as working all the same: with no store there is nothing that can fail.", Cite: opsEngCiteP(c.Cite(cr, "spec.backup", "The Cluster names no place for backups."))})
	case s == "True":
		since := opsMS(cr.Str(arch + ".lastTransitionTime"))
		f := opsFact{Label: "WAL archive", Value: "working", Tone: "good", Cite: opsEngCiteP(c.Cite(cr, arch+".status", "The operator says that archiving works."))}
		// The condition is written when a file is archived, or when that fails. What an instance wrote after it is newer.
		for _, x := range ms {
			if a := opsPGLog(c, x.o).Archive; a != nil && a.At > since && x.m.Role == "primary" {
				ct := opsPGCite(c, a, x.o.Metadata.Name+" wrote: "+truncate(a.Text, 300))
				f.Value, f.Tone, f.Cite = "in doubt", "warn", &ct
				f.Hint = "The operator's condition says that it works, and was last changed at " + c.engClock(since) + ". After that " + x.o.Metadata.Name + " wrote: " + k8sMaskLog(truncate(a.Text, 300))
			}
		}
		out = append(out, f)
	}
	if s := cr.Str("status.firstRecoverabilityPoint"); s != "" {
		out = append(out, opsFact{Label: "Can be restored from", Value: c.engClock(opsMS(s)), Hint: "The oldest moment the backups reach back to.", Cite: opsEngCiteP(c.Cite(cr, "status.firstRecoverabilityPoint", "The first point that can be restored."))})
	}
	var runs []opsEngRun1
	for _, r := range opsEngBackupRuns(c, "Backup", cr.Metadata.Namespace, func(b *opsObj) bool {
		return k8sGroupOf(b.k3dRawItem) == "postgresql.cnpg.io" && b.Str("spec.cluster.name") == cr.Metadata.Name
	}) {
		runs = append(runs, r)
	}
	if len(runs) > 0 || cr.Str("status.lastSuccessfulBackup") == "" {
		out = append(out, opsEngBackupFacts(c, runs, "Last backup")...)
	} else {
		t := opsMS(cr.Str("status.lastSuccessfulBackup"))
		out = append(out, opsFact{Label: "Last backup", Value: opsEngAge(t, c.At.UnixMilli()) + " before the capture", Tone: "good", Cite: opsEngCiteP(c.Cite(cr, "status.lastSuccessfulBackup", "The last backup that succeeded ended at "+c.engClock(t)+"."))})
	}
	if t := opsMS(cr.Str("status.lastFailedBackup")); t > opsMS(cr.Str("status.lastSuccessfulBackup")) && !slices.ContainsFunc(runs, func(r opsEngRun1) bool { return r.state == "failed" }) {
		out = append(out, opsFact{Label: "Last failed backup", Value: "at " + c.engClock(t), Tone: "bad", Cite: opsEngCiteP(c.Cite(cr, "status.lastFailedBackup", "A backup failed after the last one that succeeded."))})
	}
	return out
}

// ---------------------------------------------------------------- facts of the Patroni operators

// opsPGState is the operator's own word for the cluster.
func opsPGState(c *opsCase, cr *opsObj, engine string) (out []opsFact) {
	if cr == nil {
		return nil
	}
	if engine == "pgo" { // PostgresCluster has no state of its own, only counts and conditions
		ready, want := 0, 0
		l := opsList(cr.Get("status.instances"))
		for i := range l {
			ready += opsEngInt(cr, fmt.Sprintf("status.instances[%d].readyReplicas", i))
			want += opsEngInt(cr, fmt.Sprintf("status.instances[%d].replicas", i))
		}
		if len(l) == 0 {
			return []opsFact{{Label: "The operator says", Value: "nothing yet", Tone: "warn", Cite: opsEngCiteP(c.Cite(cr, "status", "The status names no instances."))}}
		}
		f := opsFact{Label: "The operator says", Value: fmt.Sprintf("%d of %d instances ready", ready, want), Tone: "good", Cite: opsEngCiteP(c.Cite(cr, "status.instances", "The operator counts the instances that are ready."))}
		if ready < want {
			f.Tone = "warn"
		}
		if ready == 0 {
			f.Tone = "bad"
		}
		return append(out, f)
	}
	at := opsDBCRStatePathOr(cr)
	st := cr.Str(at)
	f := opsFact{Label: "The operator says", Value: firstNonEmpty(st, "nothing yet"), Tone: opsDBStateTone(st), Cite: opsEngCiteP(c.Cite(cr, at, "The custom resource says "+firstNonEmpty(st, "nothing yet")+"."))}
	if r := cr.Str("status.phaseReason"); r != "" {
		f.Hint = k8sMaskText(truncate(r, 400))
	}
	return append(out, f)
}

type opsStanza struct {
	Name, Status, Min, Max  string
	Line, StatusLine        int
	Label, Type, Size, Wait string // the newest backup
	At                      int64
	BackupLine, WALLine     int
}

var (
	opsBackrestBackup = regexp.MustCompile(`^\s+(full|diff|incr) backup: (\S+)`)
	opsBackrestStop   = regexp.MustCompile(`timestamp start/stop: .* / (.+)$`)
	opsBackrestWAL    = regexp.MustCompile(`wal archive min/max \([^)]*\): (\S+)`)
)

// opsBackrestInfo reads what `pgbackrest info` prints. The backups are listed from the oldest.
func opsBackrestInfo(data []byte) (out []opsStanza) {
	opsEngEachLine(data, func(n int, b []byte) {
		l := string(b)
		if s, ok := strings.CutPrefix(l, "stanza: "); ok {
			out = append(out, opsStanza{Name: strings.TrimSpace(s), Line: n})
			return
		}
		if len(out) == 0 {
			return
		}
		s := &out[len(out)-1]
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "status: "); ok && s.Status == "" {
			s.Status, s.StatusLine = v, n
		} else if m := opsBackrestBackup.FindStringSubmatch(l); m != nil {
			s.Type, s.Label, s.BackupLine, s.At = m[1], m[2], n, 0
		} else if m := opsBackrestStop.FindStringSubmatch(l); m != nil {
			s.At = opsEngPGTime(strings.TrimSpace(m[1]))
		} else if m := opsBackrestWAL.FindStringSubmatch(l); m != nil {
			s.Min, s.Max, _ = strings.Cut(m[1], "/")
			s.WALLine = n
		} else if v, ok := strings.CutPrefix(strings.TrimSpace(l), "database size: "); ok {
			s.Size, _, _ = strings.Cut(v, ",")
		}
	})
	return out
}

func opsPatroniFacts(c *opsCase, cl *opsCluster, cr *opsObj, ms []*opsPGMember) (out []opsFact) {
	if v := firstNonEmpty(cr.Str("status.patroniVersion"), cr.Str("status.patroni.version")); v != "" {
		at := "status.patroniVersion"
		if cr.Str(at) == "" {
			at = "status.patroni.version"
		}
		out = append(out, opsFact{Label: "Patroni", Value: v, Cite: opsEngCiteP(c.Cite(cr, at, "The operator found Patroni "+v+"."))})
	}
	for _, x := range ms {
		if p := opsPGLog(c, x.o).Promoted; p != nil {
			ct := opsPGCite(c, p, x.o.Metadata.Name+" took over as the primary at "+c.engClock(p.At)+".")
			out = append(out, opsFact{Label: "Took over as primary", Value: x.o.Metadata.Name + ", at " + c.engClock(p.At), Cite: &ct})
		}
	}
	// pgBackRest: its own list where the collector ran it, else what the operator wrote.
	done := false
	for _, x := range ms {
		file := x.o.Metadata.Namespace + "/" + x.o.Metadata.Name + "/pgbackrest-info.log"
		for _, s := range opsBackrestInfo(c.Files[file]) {
			f := opsFact{Label: "pgBackRest stanza " + s.Name, Value: firstNonEmpty(s.Status, "no status"), Tone: "bad", Cite: opsEngCiteP(c.engCite(file, max(s.StatusLine, s.Line), s.Status, "pgbackrest info says "+firstNonEmpty(s.Status, "nothing")+" of stanza "+s.Name+"."))}
			if s.Status == "ok" {
				f.Tone = "good"
			}
			if s.Max != "" {
				f.Hint = "The archive holds write-ahead log from " + s.Min + " to " + s.Max + "."
			}
			out = append(out, f)
			if s.Label != "" {
				b := opsFact{Label: "Last backup", Value: s.Type + ", " + s.Label, Tone: "good", Cite: opsEngCiteP(c.engCite(file, s.BackupLine, s.Label, "The newest backup in the repository is "+s.Label+"."))}
				if s.At > 0 {
					b.Hint = "Ended at " + c.engClock(s.At) + ", " + opsEngAge(s.At, c.At.UnixMilli()) + " before the capture."
				}
				if s.Size != "" {
					b.Hint = opsEngJoinSaid(b.Hint, "The database was "+s.Size+".")
				}
				out = append(out, b)
			} else {
				out = append(out, opsFact{Label: "Last backup", Value: "none in the repository", Tone: "bad", Cite: opsEngCiteP(c.engCite(file, s.Line, s.Name, "pgbackrest info lists no backup."))})
			}
			done = true
		}
		if done {
			break
		}
	}
	if cr == nil {
		return append(out, opsPGArchive(c, ms)...)
	}
	runs := opsEngBackupRuns(c, "PerconaPGBackup", cl.NS, func(b *opsObj) bool { return b.Str("spec.pgCluster") == cr.Metadata.Name })
	if !done {
		repos := opsList(cr.Get("status.pgbackrest.repos"))
		for i, r := range repos {
			at := fmt.Sprintf("status.pgbackrest.repos[%d].stanzaCreated", i)
			n := opsText1(r["name"])
			f := opsFact{Label: "pgBackRest " + n, Value: "stanza created", Tone: "good", Cite: opsEngCiteP(c.Cite(cr, at, "The operator says whether the stanza of "+n+" was created."))}
			if opsText1(r["stanzaCreated"]) != "true" {
				f.Value, f.Tone = "no stanza yet", "bad"
				f.Hint = "Without it neither backups nor the archive of the write-ahead log work."
			}
			out = append(out, f)
		}
		if len(repos) == 0 {
			out = append(out, opsFact{Label: "pgBackRest", Value: "no repository in the status", Tone: "none", Cite: opsEngCiteP(c.Cite(cr, "status.pgbackrest", "The operator writes nothing of a repository."))})
		}
		out = append(out, opsEngBackupFacts(c, runs, "Last backup")...)
		if len(runs) == 0 {
			out = append(out[:len(out)-1], opsPGOBackups(c, cr)...)
		}
	} else if len(runs) > 0 { // the repository says what succeeded; only a failure after it is news
		out = append(out, slices.DeleteFunc(opsEngBackupFacts(c, runs, "Last backup"), func(f opsFact) bool { return f.Tone != "bad" })...)
	}
	return append(out, opsPGArchive(c, ms)...)
}

// opsPGOBackups are the runs Crunchy's operator keeps in the status: it has no backup resource.
func opsPGOBackups(c *opsCase, cr *opsObj) []opsFact {
	type run struct {
		at   string
		t    int64
		bad  bool
		what string
	}
	var good, bad *run
	add := func(at, what string) {
		if opsMS(cr.Str(at+".completionTime")) == 0 && opsEngInt(cr, at+".failed") == 0 {
			return
		}
		r := &run{at: at, what: what, t: max(opsMS(cr.Str(at+".completionTime")), opsMS(cr.Str(at+".startTime"))), bad: opsEngInt(cr, at+".succeeded") == 0}
		p := &good
		if r.bad {
			p = &bad
		}
		if *p == nil || r.t > (*p).t {
			*p = r
		}
	}
	for i, b := range opsList(cr.Get("status.pgbackrest.scheduledBackups")) {
		add(fmt.Sprintf("status.pgbackrest.scheduledBackups[%d]", i), firstNonEmpty(opsText1(b["type"]), "scheduled")+" to "+opsText1(b["repo"]))
	}
	add("status.pgbackrest.manualBackup", "by hand, "+cr.Str("status.pgbackrest.manualBackup.id"))
	var out []opsFact
	if bad != nil && (good == nil || bad.t > good.t) {
		out = append(out, opsFact{Label: "Last backup, failed", Value: bad.what + ", at " + c.engClock(bad.t), Tone: "bad", Cite: opsEngCiteP(c.Cite(cr, bad.at, "This run has no success."))})
	}
	if good != nil {
		out = append(out, opsFact{Label: "Last backup", Value: good.what + ", " + opsEngAge(good.t, c.At.UnixMilli()) + " before the capture", Tone: "good", Cite: opsEngCiteP(c.Cite(cr, good.at+".completionTime", "The run ended at "+c.engClock(good.t)+"."))})
	}
	for i, r := range opsList(cr.Get("status.pgbackrest.repos")) {
		if good == nil && opsText1(r["replicaCreateBackupComplete"]) == "true" {
			out = append(out, opsFact{Label: "First backup", Value: "done, in " + opsText1(r["name"]), Tone: "good", Hint: "The one the operator takes to build replicas from. Its time is not in the status.",
				Cite: opsEngCiteP(c.Cite(cr, fmt.Sprintf("status.pgbackrest.repos[%d].replicaCreateBackupComplete", i), "The operator's first backup is complete."))})
			good = &run{}
		}
	}
	if len(out) == 0 {
		out = append(out, opsFact{Label: "Last backup", Value: "none in the capture", Tone: "none"})
	}
	return out
}

// opsPGArchive says how the archive of the write-ahead log goes, by the primary's pg_stat_archiver.
func opsPGArchive(c *opsCase, ms []*opsPGMember) []opsFact {
	for _, x := range ms {
		g := opsPGGather(c, x.o)
		r, ok := g.one("pg_archiver_stat")
		if !x.serves || !ok {
			continue
		}
		good, bad := opsEngPGTime(r.V["last_archived_time"]), opsEngPGTime(r.V["last_failed_time"])
		f := opsFact{Label: "WAL archive", Tone: "good", Value: "last file sent at " + c.engClock(good), Cite: opsEngCiteP(c.engCite(g.File, r.Line, r.V["last_archived_wal"], "The primary's count of files archived, the last one and the last failure.")),
			Hint: r.V["last_archived_wal"] + ", " + opsEngAge(good, c.At.UnixMilli()) + " before the capture."}
		switch {
		case good == 0 && bad == 0:
			f.Value, f.Tone, f.Hint = "nothing sent yet", "none", ""
		case bad > good:
			f.Value, f.Tone = "failing since "+c.engClock(bad), "bad"
			f.Hint = "The last failure was " + r.V["last_failed_wal"] + ". While it fails the files pile up on the primary's volume."
			f.Value = "the last try failed, at " + c.engClock(bad)
		case bad > 0:
			f.Hint += " It failed before that, at " + c.engClock(bad) + "."
		}
		return []opsFact{f}
	}
	return nil
}

// opsPGServerFacts are what only the primary's pg_gather has: standbys that must confirm, slots that hold
// back the log, long transactions.
func opsPGServerFacts(c *opsCase, ms []*opsPGMember) (out []opsFact) {
	for _, x := range ms {
		g := opsPGGather(c, x.o)
		if !x.serves || g == nil {
			continue
		}
		end, _ := g.one("pg_gather_end")
		now, okNow := pgLSNParse(end.V["end_lsn"])
		for _, r := range g.T["pg_get_slots"] {
			if r.V["active"] != "f" {
				continue
			}
			f := opsFact{Label: "Slot " + r.V["slot_name"], Value: "nobody reads it", Tone: "warn", Cite: opsEngCiteP(c.engCite(g.File, r.Line, r.V["slot_name"], "The replication slot is not active.")),
				Hint: "The primary keeps its write-ahead log until the slot is read or dropped."}
			if l, ok := pgLSNParse(r.V["restart_lsn"]); ok && okNow && now > l {
				f.Value += ", holds back " + whyBytes(int64(now-l))
			}
			out = append(out, f)
		}
		head, _ := g.one("pg_gather")
		at := opsEngPGTime(head.V["collect_ts"])
		var old *opsEngCopyRow
		for i, r := range g.T["pg_get_activity"] {
			if t := opsEngPGTime(r.V["xact_start"]); t > 0 && r.V["state"] != "" && (old == nil || t < opsEngPGTime(old.V["xact_start"])) {
				old = &g.T["pg_get_activity"][i]
			}
		}
		if old != nil && at-opsEngPGTime(old.V["xact_start"]) > 5*60000 {
			out = append(out, opsFact{Label: "Oldest transaction", Value: opsEngAge(opsEngPGTime(old.V["xact_start"]), at) + ", " + old.V["state"], Tone: "warn", Hint: "It keeps vacuum from cleaning what died since.",
				Cite: opsEngCiteP(c.engCite(g.File, old.Line, old.V["pid"], "The session with process id "+old.V["pid"]+" has the oldest transaction."))})
		}
		break
	}
	return out
}

// opsPGPoolers says how pgBouncer stands: beside the cluster for Percona's and Crunchy's, a Pooler for
// CloudNativePG.
func opsPGPoolers(c *opsCase, cl *opsCluster, cr *opsObj, engine string) (out []opsFact) {
	pods := opsEngDBPods(c, cl, "proxy")
	ready := 0
	for _, p := range pods {
		if p.ready {
			ready++
		}
	}
	want, at := 0, ""
	switch engine {
	case "pg":
		want, at = opsEngInt(cr, "status.pgbouncer.size"), "status.pgbouncer.ready"
	case "pgo":
		want, at = opsEngInt(cr, "status.proxy.pgBouncer.replicas"), "status.proxy.pgBouncer.readyReplicas"
	case "cnpg":
		for _, p := range c.Kind("Pooler") {
			if cr != nil && p.Metadata.Namespace == cl.NS && p.Str("spec.cluster.name") == cr.Metadata.Name {
				if p.Str("spec.instances") == "" {
					want++
				} else {
					want += opsEngInt(p, "spec.instances")
				}
			}
		}
	}
	want = max(want, len(pods))
	if want == 0 {
		return nil
	}
	f := opsFact{Label: "PgBouncer", Value: fmt.Sprintf("%d of %d ready", ready, want), Tone: "good"}
	if at != "" && cr.Str(at) != "" {
		f.Cite = opsEngCiteP(c.Cite(cr, at, "The operator counts "+cr.Str(at)+" poolers ready."))
	} else if len(pods) > 0 {
		o := c.engObj(pods[0].it)
		f.Cite = opsEngCiteP(c.Cite(o, "status.phase", "One of the pooler's pods."))
	}
	if ready < want {
		f.Tone = "warn"
	}
	if ready == 0 {
		f.Tone, f.Hint = "bad", "Clients that come in through it cannot connect, whatever the members do."
	}
	var wait []string
	for _, p := range pods {
		if !p.ready {
			wait = append(wait, p.it.Metadata.Name+" is "+opsEngPodWordOf(c.engObj(p.it), "pgbouncer").Word)
		}
	}
	if len(wait) > 0 {
		f.Hint = opsEngJoinSaid(f.Hint, strings.Join(wait, "; ")+".")
	}
	out = append(out, f)
	// Its own last complaint.
	var last *opsPGLine
	pod := ""
	for _, p := range pods {
		o := c.engObj(p.it)
		for _, file := range opsEngPodLogs(c, o, "pgbouncer") {
			opsEngEachLine(c.Files[file], func(n int, b []byte) {
				if bytes.Contains(b, []byte("] WARNING ")) || bytes.Contains(b, []byte("] ERROR ")) || bytes.Contains(b, []byte("] FATAL ")) {
					if t := opsEngPGStamp(string(b)); last == nil || t >= last.At {
						_, text, _ := strings.Cut(string(b), "] ")
						last, pod = &opsPGLine{file, text, n, t}, o.Metadata.Name
					}
				}
			})
		}
	}
	if last != nil {
		ct := opsPGCite(c, last, pod+" wrote: "+truncate(last.Text, 200))
		e := opsFact{Label: "Last complaint of PgBouncer", Value: k8sMaskLog(truncate(last.Text, 200)), Tone: "none", Hint: pod + ", at " + c.engClock(last.At), Cite: &ct}
		if c.At.UnixMilli()-last.At < 5*60000 {
			e.Tone = "warn"
		}
		out = append(out, e)
	}
	return out
}

// ---------------------------------------------------------------- the sentence, and what to do

func opsPGCount(ms []*opsPGMember) (up int, primaries []string) {
	for _, x := range ms {
		if x.w.Up {
			up++
		}
		if x.serves {
			primaries = append(primaries, x.m.Name)
		}
	}
	return up, primaries
}

func opsPGGroups(v *opsDBView, cr *opsObj, ms []*opsPGMember, engine string, want int, off string) {
	if engine == "cnpg" {
		return // one set of instances: the lead says it
	}
	bySet := map[string][2]int{}
	for _, x := range ms {
		n := bySet[x.m.Group]
		n[1]++
		if x.w.Ready {
			n[0]++
		}
		bySet[x.m.Group] = n
	}
	for i, s := range opsList(cr.Get("spec.instances")) {
		n := bySet[opsText1(s["name"])]
		n[1] = max(n[1], opsEngInt(cr, fmt.Sprintf("spec.instances[%d].replicas", i)))
		if s["replicas"] == nil {
			n[1] = max(n[1], 1)
		}
		bySet[opsText1(s["name"])] = n
	}
	names := []string{}
	for n := range bySet {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		g := opsDBGroup{Name: firstNonEmpty(n, "instances"), Kind: "instance set", Tone: "good", Text: fmt.Sprintf("%d of %d ready", bySet[n][0], bySet[n][1])}
		switch {
		case off != "":
			g.Tone = "none"
		case bySet[n][0] == 0:
			g.Tone = "bad"
		case bySet[n][0] < bySet[n][1]:
			g.Tone = "warn"
		}
		v.Groups = append(v.Groups, g)
	}
}

func opsPGLead(c *opsCase, v *opsDBView, cr *opsObj, ms []*opsPGMember, engine, name string, want int, off string) {
	up, prim := opsPGCount(ms)
	if off != "" {
		v.Tone, v.Lead = "none", name+" is "+off+"."
		return
	}
	for _, x := range ms {
		v.Tone = opsDBWorse(v.Tone, map[string]string{"bad": "warn", "warn": "warn", "good": "good"}[x.m.Tone])
	}
	unknown := 0
	was := ""
	for _, x := range ms {
		if x.w.Up && x.m.Role == "" {
			unknown++
		}
		if !x.serves && (opsEngCell(x.m, "Last known") == "primary" || x.m.Role == "primary") {
			was = x.m.Name
		}
	}
	switch {
	case len(ms) == 0:
		v.Tone, v.Lead = "bad", "No instance of "+name+" is in the capture: nothing serves."
	case len(prim) == 1:
		x := ms[slices.IndexFunc(ms, func(x *opsPGMember) bool { return x.serves })]
		v.Lead = prim[0] + " is the primary"
		if x.m.Role == "standby leader" {
			v.Lead = prim[0] + " leads a standby cluster: it follows another cluster and takes no writes"
		}
		if !x.w.Ready {
			v.Tone = "bad"
			v.Lead += ", but its pod is not ready, so the Service does not send clients to it"
		}
		follow, streams := 0, true
		for _, y := range ms {
			if y != x && y.w.Up && y.m.Tone == "good" {
				follow++
				streams = streams && y.m.State != "running"
			}
		}
		if n := want - 1; n > 0 {
			verb := plural(n, "replica follows it", "replicas follow it")
			if !streams { // up, and nothing says that it streams
				verb = plural(n, "replica runs", "replicas run")
			}
			v.Lead += fmt.Sprintf("; %d of %d %s", follow, n, verb)
			if follow < n {
				v.Tone = opsDBWorse(v.Tone, "warn")
			}
			if follow == 0 {
				v.Lead += ", so there is nothing to fail over to"
			}
		} else {
			v.Lead += ", with no replica"
		}
		v.Lead += "."
	case len(prim) > 1:
		v.Tone, v.Lead = "bad", opsEngNames(prim)+" are all read as the primary. Either the readings are of two moments of a failover, or the cluster is split and both take writes."
	case up == 0:
		v.Tone, v.Lead = "bad", "No instance of "+name+" runs: nothing serves."
	case was != "":
		v.Tone, v.Lead = "bad", fmt.Sprintf("No primary serves: %s was the last one and is not running. %d of %d instances run.", was, up, want)
	case unknown > 0:
		v.Tone, v.Lead = opsDBWorse(v.Tone, "warn"), "The capture does not say which instance of "+name+" is the primary."
	default:
		v.Tone, v.Lead = "bad", fmt.Sprintf("No instance of %s is the primary: %d of %d run, and none takes writes.", name, up, want)
	}
	if engine != "pgo" && cr != nil {
		if st := opsDBCRState(cr); st != "" && opsDBStateTone(st) != "good" && v.Tone == "good" {
			v.Tone = "warn"
			v.Lead += " The operator still says: " + strings.TrimSuffix(st, ".") + "."
		}
	}
}

func opsPGRecover(c *opsCase, cl *opsCluster, cr *opsObj, ms []*opsPGMember, engine string, want int) *opsRecovery {
	up, prim := opsPGCount(ms)
	if len(prim) > 0 || len(ms) == 0 && cr == nil {
		return nil
	}
	if slices.ContainsFunc(ms, func(x *opsPGMember) bool { return x.w.Up && x.m.Role == "" }) && up == want {
		return nil // not known, which is not the same as none
	}
	ns, name := cl.NS, opsEngNameOr(cr, "CLUSTER")
	r := &opsRecovery{Needed: true}
	cont := "database"
	if engine == "cnpg" {
		cont = "postgres"
	}
	// The member with the highest timeline, then the furthest position.
	var best *opsPGMember
	tie := false
	was := ""
	var down []string
	for _, x := range ms {
		if !x.w.Up && x.m.Obj != nil {
			down = append(down, x.m.Name)
		}
		if opsEngCell(x.m, "Last known") == "primary" || x.m.Role == "primary" {
			was = x.m.Name
		}
		if x.lsn == 0 {
			continue
		}
		switch {
		case best == nil || x.tl > best.tl || x.tl == best.tl && x.lsn > best.lsn:
			best, tie = x, false
		case x.tl == best.tl && x.lsn == best.lsn:
			tie = true
		}
	}
	r.Why = fmt.Sprintf("%d of %d instances run and none is the primary. The data is on each instance's own volume: get the pods running first.", up, want)
	switch {
	case best != nil && !tie:
		r.From = best.m.Name
		r.Why += fmt.Sprintf(" %s was the furthest when it was last read: timeline %d, position %s, by %s.", r.From, best.tl, pgLSN(best.lsn), best.lsnHow)
	case best != nil && was != "":
		r.From = was
		r.Why += fmt.Sprintf(" Several instances had the same last position, %s on timeline %d; %s was the primary.", pgLSN(best.lsn), best.tl, was)
	case was != "":
		r.From = was
		r.Why += " " + was + " was the primary when the operator last wrote, so it most likely has the newest writes. The capture has no position that proves it."
	default:
		r.Why += " The capture does not say which one has the newest writes."
	}
	kind := map[string]string{"pg": "perconapgcluster", "pgo": "postgrescluster", "cnpg": "clusters.postgresql.cnpg.io"}[engine]
	if len(down) > 0 {
		first := down[0]
		if slices.Contains(down, r.From) {
			first = r.From
		}
		r.Steps = append(r.Steps,
			opsNext{Title: "Find what keeps " + opsEngNames(down) + " down", Text: "The end of the last run is in the previous log; the reason a pod cannot start is in its events.",
				Cmd: fmt.Sprintf("kubectl -n %s describe pod %s\nkubectl -n %s logs %s -c %s --previous", ns, first, ns, first, cont)})
	}
	r.Steps = append(r.Steps, opsNext{Title: "Remove the cause in the custom resource, and keep the claims", Text: "The operator puts back what is changed beneath it. The claims hold the data: do not delete one to make a pod start.",
		Cmd: fmt.Sprintf("kubectl -n %s edit %s %s\nkubectl -n %s get pvc", ns, kind, name, ns)})
	ask := firstNonEmpty(r.From, append(append([]string{}, down...), "POD")[0])
	for _, x := range ms {
		if x.w.Up {
			ask = x.m.Name
			break
		}
	}
	if engine == "cnpg" {
		r.Steps = append(r.Steps,
			opsNext{Title: "See whom the operator promotes", Text: "CloudNativePG fails over by itself when a replica is up and the primary's pod is gone or not ready. It starts the old primary again when its volume is there.",
				Cmd: fmt.Sprintf("kubectl cnpg status %s -n %s", name, ns), Doc: "https://cloudnative-pg.io/documentation/current/troubleshooting/"})
		if was != "" && up > 0 {
			other := ""
			for _, x := range ms {
				if x.w.Up && x.m.Name != was {
					other = x.m.Name
				}
			}
			if other != "" {
				r.Steps = append(r.Steps, opsNext{Title: "Only if the old primary cannot come back: promote a replica", Text: "What the replica had not received is lost.", Cmd: fmt.Sprintf("kubectl cnpg promote %s %s -n %s", name, other, ns)})
			}
		}
	} else {
		r.Steps = append(r.Steps,
			opsNext{Title: "Once an instance runs, see whom Patroni makes the leader", Text: "Patroni does this by itself: the instance that is furthest takes the lock.",
				Cmd: fmt.Sprintf("kubectl -n %s exec %s -c database -- patronictl list", ns, ask)},
			opsNext{Title: "Only if instances run and none takes the lock: choose one", Text: "Choose the one with the highest timeline and position in the list. What it had not received is lost.",
				Cmd: fmt.Sprintf("kubectl -n %s exec -it %s -c database -- patronictl failover --candidate %s", ns, ask, firstNonEmpty(r.From, "MEMBER")), Doc: "https://patroni.readthedocs.io/en/latest/patronictl.html"})
	}
	if last := opsPGLastBackup(c, cl, cr, engine); last != "" {
		r.Steps = append(r.Steps, opsNext{Title: "If no volume can be read: restore the newest backup, " + last, Text: "The archive of the write-ahead log brings the cluster past the end of the backup, as far as it was sent."})
	} else {
		r.Steps = append(r.Steps, opsNext{Title: "If no volume can be read, a backup is what is left", Text: "The capture shows none. Look in the repository before anything is deleted."})
	}
	return r
}

func opsPGLastBackup(c *opsCase, cl *opsCluster, cr *opsObj, engine string) string {
	if cr == nil {
		return ""
	}
	kind, at := "PerconaPGBackup", "spec.pgCluster"
	if engine == "cnpg" {
		kind, at = "Backup", "spec.cluster.name"
	}
	for _, r := range opsEngBackupRuns(c, kind, cl.NS, func(b *opsObj) bool { return b.Str(at) == cr.Metadata.Name }) {
		if r.state == "succeeded" {
			return r.o.Metadata.Name + " (ended at " + c.engClock(r.at) + ")"
		}
	}
	return ""
}
