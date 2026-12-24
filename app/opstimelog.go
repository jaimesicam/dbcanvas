package main

import (
	"bytes"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// opstimelog.go: the logs, as Log Summary classified them, and what the summaries say of the
// database's own start. One record in two logs (a server's own file, and the container that repeats
// it) is one moment; the same message again within a minute is one moment with a count.

var opsDBLogs = []string{"mysql", "postgres", "mongodb", "valkey"}

// opsTimePhase is a stretch in which a member said it was in one state.
type opsTimePhase struct {
	from, to int64
	state    string
	tone     string
	members  int
	primary  string
}

const opsRunGap = 60 * 1000

var opsDigits = regexp.MustCompile(`[0-9a-f]*\d[0-9a-f]*`)

func opsSevTone(s string) string {
	switch s {
	case "ok":
		return "good"
	case "bad", "crit", "critical", "error":
		return "bad"
	case "warn", "warning":
		return "warn"
	}
	return "none"
}

// trueLine: a large file is kept as its two ends, and says itself which line one of its lines was.
func (r *opsTimeRead) trueLine(file string, line int) int {
	if t, ok := any(r.c).(interface {
		TrueLine(file string, i int) int
	}); ok {
		return t.TrueLine(file, line)
	}
	return line
}

func (r *opsTimeRead) logs() {
	b := r.c.Logs()
	r.bundle(b, func(src int) (string, string) { return r.c.LogFile(b.Sources[src].Name), "" })
	if r.x == nil {
		return
	}
	// The log of a container before its last restart: what a crash leaves.
	var in []lsInput
	var files []string
	for _, l := range r.x.Info.Previous {
		if data := r.c.Files[l.File]; l.File != "" && len(data) > 0 {
			in = append(in, lsInput{Name: l.Pod + "/" + l.Container, Path: l.NS + "/" + l.Pod + "/" + l.Container, Origin: l.NS + "/" + l.Pod, Data: data})
			files = append(files, l.File)
		}
	}
	if len(in) > 0 {
		b := lsBuild(in)
		r.bundle(b, func(src int) (string, string) {
			if i := slices.IndexFunc(in, func(x lsInput) bool { return x.Name == b.Sources[src].Name && x.Origin == b.Sources[src].Origin }); i >= 0 {
				return files[i], b.Sources[src].Origin
			}
			return "", ""
		})
	}
}

// bundle adds a bundle's records. where is a source's file, and its "ns/pod" when the file's path does not say it.
func (r *opsTimeRead) bundle(b *lsBundle, where func(src int) (file, origin string)) {
	bySrc := make([][]int, len(b.Sources))
	for i, e := range b.Events {
		if e.Src >= 0 && e.Src < len(bySrc) {
			bySrc[e.Src] = append(bySrc[e.Src], i)
		}
	}
	phases := make([][]lsPhase, len(b.Sources))
	for _, p := range b.Phases {
		if p.Src >= 0 && p.Src < len(phases) {
			phases[p.Src] = append(phases[p.Src], p)
		}
	}
	// A server's own file before the container that repeats it: its lines are the ones cited.
	order := make([]int, len(b.Sources))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool {
		own := func(s int) bool { return strings.HasSuffix(b.Sources[s].Name, "error.log") }
		return own(order[i]) && !own(order[j])
	})
	seen := map[string]bool{}
	for _, src := range order {
		s := b.Sources[src]
		if s.Engine == pktEngineK8sEvents {
			continue // the events are read from the objects themselves
		}
		file, origin := where(src)
		if file == "" {
			continue
		}
		if origin == "" {
			origin = file
		}
		p := strings.Split(origin, "/")
		if len(p) < 2 {
			continue
		}
		pod := r.c.Obj("Pod", p[0], p[1])
		ref := &opsRef{Kind: "Pod", NS: p[0], Name: p[1]}
		if pod != nil {
			ref = pod.Ref()
		}
		if _, ct, ok := strings.Cut(s.Name, "/"); ok && !strings.HasSuffix(ct, ".log") && ct != "logs" {
			ref.Container = ct
		}
		lane := r.refLane(ref)
		db := slices.Contains(opsDBLogs, s.Engine)
		from, dbl := "log", ""
		switch {
		case strings.HasPrefix(lane, "operator/"):
			from = "operator log"
		case db:
			from = "database log"
			if id := r.clusterOf(ref); id != "" {
				dbl = r.dbLane(id)
			}
		}
		spoke := int64(0)       // its last record
		run := map[string]int{} // a message → its moment, while it goes on
		var beats []lsEvent     // Patroni says every ten seconds who leads
		for _, i := range bySrc[src] {
			e := b.Events[i]
			at := int64(e.TS * 1000)
			msg := strings.TrimSpace(strings.SplitN(e.Message, "\n", 2)[0])
			if s.Engine == "postgres" && (e.Class == "state" || e.Class == "startup") {
				beats = append(beats, e)
			}
			key := p[1] + "|" + strconv.FormatInt(at/1000, 10) + "|" + msg
			if seen[key] && e.Line > 0 {
				continue
			}
			seen[key] = true
			spoke = max(spoke, at, int64(e.EndTS*1000))
			hit := opsTimeHit{at: at, file: file, line: e.Line}
			kind := e.Label + "|" + e.Sev
			if !strings.HasPrefix(msg, "no action") {
				kind += "|" + opsDigits.ReplaceAllString(msg[:min(len(msg), 90)], "#")
			}
			end := max(at, int64(e.EndTS*1000))
			if n, ok := run[kind]; ok {
				if m := &r.moments[n]; at-max(m.At, m.End) <= opsRunGap && at >= m.At {
					m.Count = max(m.Count, 1) + max(e.Repeat, 1)
					m.End = max(m.End, end)
					m.hits = append(m.hits, hit)
					continue
				}
			}
			m := opsMoment{At: at, Lane: lane, Kind: "log", Tone: opsSevTone(e.Sev), Text: opsLogText(e.Label, msg), Who: p[1], Obj: ref, From: from,
				Cite: &opsCite{Claim: e.Label, File: file, Line: r.trueLine(file, e.Line), Obj: ref}, hits: []opsTimeHit{hit}}
			if e.Repeat > 1 {
				m.Count, m.End = e.Repeat, end
			}
			if e.Approx {
				m.Trust, m.Text = opsInferred, m.Text+" (its line has no time: this is the line's before it)"
			}
			if dbl != "" && (e.State != "" || e.Members > 0 || e.Class == "membership" || e.Class == "quorum" || strings.HasPrefix(msg, "no action")) {
				m.Lane = dbl
			}
			if strings.HasPrefix(lane, "operator/") {
				if opsOperatorChange.MatchString(e.Label) {
					m.Tone = "change"
				}
				if o := r.operatorAbout(file, e.Line); o != nil {
					m.Obj = o.Ref()
				}
			}
			was := len(r.moments)
			if r.add(m); len(r.moments) > was {
				run[kind] = was
			}
		}
		if dbl == "" {
			continue
		}
		var l []opsTimePhase
		for _, ph := range phases[src] {
			if ph.State != "" && ph.State != "UNKNOWN" && ph.To > ph.From {
				l = append(l, opsTimePhase{int64(ph.From * 1000), int64(ph.To * 1000), ph.State, opsSevTone(ph.Sev), ph.Members, ph.Primary})
			}
		}
		if len(l) == 0 {
			l = opsBeats(beats)
		}
		k := p[0] + "/" + p[1]
		r.said[k] = append(r.said[k], opsTimeSaid{l, spoke})
	}
}

// opsOperatorChange: the operator says that it acts on a change.
var opsOperatorChange = regexp.MustCompile(`(?i)rolling restart started|restarting (a|the) (secondary|primary)|smart update`)

// citeLog is CiteLine for a log: only the lines around it are masked, for a log has millions.
func (r *opsTimeRead) citeLog(file string, line int, claim string) opsCite {
	r.c.mu.Lock()
	_, read := r.c.lines[file]
	r.c.mu.Unlock()
	if read || line < 1 {
		return r.c.CiteLine(file, line, "", claim)
	}
	r.mu.Lock()
	raw, ok := r.split[file]
	if !ok {
		raw = strings.Split(string(r.c.Files[file]), "\n")
		if len(r.split) > 40 {
			clear(r.split)
		}
		r.split[file] = raw
	}
	r.mu.Unlock()
	if line > len(raw) {
		return opsCite{Claim: claim, File: file}
	}
	ct := opsCite{Claim: claim, File: file, Line: r.trueLine(file, line)}
	for n := max(1, line-2); n <= min(line+2, len(raw)); n++ {
		if n == len(raw) && raw[n-1] == "" {
			break // the end of the file's last line is not a line
		}
		x := opsLine{N: r.trueLine(file, n), Text: k8sMasked}
		if !opsInKey(raw, n-1) {
			x.Text = opsAround(strings.Join(opsMaskLines(file, []byte(raw[n-1])), ""), "", 600)
		}
		if n == line {
			x.Mark = strings.TrimSpace(x.Text)
		}
		ct.Excerpt = append(ct.Excerpt, x)
	}
	return ct
}

// opsInKey: is line i inside a private key that began above it.
func opsInKey(raw []string, i int) bool {
	for n := i - 1; n >= max(0, i-160); n-- {
		if strings.Contains(raw[n], "-----") {
			return opsPEMBegin.MatchString(raw[n]) && !opsPEMEnd.MatchString(raw[n])
		}
	}
	return false
}

func opsLogText(label, msg string) string {
	msg = opsTimeText(msg)
	short := strings.TrimSuffix(label, "…")
	if label == "" || strings.HasPrefix(strings.ToLower(msg), strings.ToLower(short)) {
		return msg
	}
	if msg == "" || strings.Trim(msg, "=-* ") == "" {
		return label
	}
	return opsTimeText(label) + ": " + msg
}

// opsBeats makes stretches of Patroni's heartbeats: one holds until the next, and for a minute after the last.
func opsBeats(l []lsEvent) (out []opsTimePhase) {
	sort.SliceStable(l, func(i, j int) bool { return l[i].TS < l[j].TS })
	patroni := false
	for i, e := range l {
		low := strings.ToLower(e.Label)
		state := ""
		switch {
		case strings.Contains(low, "leader, holding"):
			state = "leader"
		case strings.Contains(low, "following the leader"):
			state = "replica"
		case strings.Contains(low, "not running"):
			state = "PostgreSQL is not running"
		case strings.Contains(low, "starting"):
			state = "starting"
		default:
			continue
		}
		patroni = true
		from, to := int64(e.TS*1000), max(int64(e.TS*1000), int64(e.EndTS*1000))+opsRunGap
		for _, n := range l[i+1:] {
			if at := int64(n.TS * 1000); at > from {
				to = min(to, at)
				if e.EndTS > e.TS {
					to = max(to, int64(e.EndTS*1000))
				}
				break
			}
		}
		tone := opsSevTone(e.Sev)
		if state == "starting" {
			tone = "warn"
		}
		if n := len(out); n > 0 && out[n-1].state == state && from-out[n-1].to <= 1000 {
			out[n-1].to = to
			continue
		}
		out = append(out, opsTimePhase{from: from, to: to, state: state, tone: tone})
	}
	if patroni {
		return out
	}
	// Without Patroni: from "ready to accept connections" to the next stop, or the end of the log.
	for _, e := range l {
		msg, at := strings.ToLower(e.Message), int64(e.TS*1000)
		p := opsTimePhase{from: at, to: at + 1}
		switch {
		case strings.Contains(msg, "ready to accept read-only"), strings.Contains(msg, "started streaming"):
			p.state, p.tone = "replica", "good"
		case strings.Contains(msg, "ready to accept connections"):
			p.state, p.tone = "serving", "good"
		case strings.Contains(msg, "is shut down"), strings.Contains(msg, "shutdown request"), strings.Contains(msg, "shutting down"):
			p.state, p.tone = "stopped", "bad"
		default:
			continue
		}
		if n := len(out); n > 0 {
			if out[n-1].state == p.state {
				continue
			}
			out[n-1].to = max(out[n-1].from+1, at)
		}
		out = append(out, p)
	}
	if n := len(out); n > 0 {
		out[n-1].to = max(out[n-1].from+1, int64(l[len(l)-1].TS*1000))
		if out[n-1].tone == "good" { // a server that serves writes little
			out[n-1].to = math.MaxInt64
		}
	}
	return out
}

// opsTimeSaid is what one log of a member says of its states, and when it last wrote.
type opsTimeSaid struct {
	ph   []opsTimePhase
	last int64
}

// states makes one line of states of a member's logs: the one that says most, and what another one
// says after its last record. A server that is killed ends its own file, and its container goes on.
func (r *opsTimeRead) states() {
	for k, l := range r.said {
		sort.SliceStable(l, func(i, j int) bool { return len(l[i].ph) > len(l[j].ph) })
		base := l[0]
		for _, x := range l[1:] {
			for _, p := range x.ph {
				if n := len(base.ph); p.from > base.last && n > 0 {
					base.ph[n-1].to = max(base.ph[n-1].from+1, min(base.ph[n-1].to, p.from))
					base.ph = append(base.ph, p)
				}
			}
			base.last = max(base.last, x.last)
		}
		if n := len(base.ph); n > 0 {
			base.ph[n-1].to = min(base.ph[n-1].to, r.End+opsTimeLate)
			r.phases[k], r.spoke[k] = base.ph, base.last
		}
	}
	r.crashed()
}

const opsCrashMark = "FULL_PXC_CLUSTER_CRASH"

// crashed: PXC's container prints that every member went down, waits for a person and stays Running and
// ready. Those lines have no time: they come after the last record of the server above them.
func (r *opsTimeRead) crashed() {
	for _, file := range sortedFileNames(r.c.Files) {
		p := strings.Split(file, "/")
		if !opIsContainerLog(p) && !(len(p) == 3 && p[2] == "logs.txt") || !bytes.Contains(r.c.Files[file], []byte(opsCrashMark)) {
			continue
		}
		pod := r.c.Obj("Pod", p[0], p[1])
		if pod == nil || opsIsOperator(pod) {
			continue
		}
		k, id := p[0]+"/"+p[1], r.clusterOf(pod.Ref())
		start := opsServerStart(pod)
		at := max(start, r.spoke[k])
		l := r.c.Lines(file)
		line, seqno := 0, ""
		for i, t := range l {
			if strings.Contains(t, opsCrashMark) {
				line, seqno = i+1, ""
			}
			if _, v, ok := strings.Cut(t, "sequence number (seqno):"); ok && line > 0 {
				seqno = strings.TrimSpace(v)
			}
		}
		if at == 0 || line == 0 || id == "" {
			continue
		}
		text := "Every member went down, and this one waits for somebody to start the cluster again"
		if seqno != "" {
			text += ". Its position is " + seqno
		}
		ct := r.c.CiteLine(file, line, opsCrashMark, pod.Metadata.Name+" says that the whole cluster crashed")
		ct.Obj = pod.Ref()
		r.add(opsMoment{At: at, Lane: r.dbLane(id), Kind: "log", Tone: "bad", Trust: opsInferred, Text: text + " (its lines have no time: they come after the last one that has)",
			Who: pod.Metadata.Name, Obj: pod.Ref(), Cite: &ct, From: "database log"})
		if ph := r.phases[k]; len(ph) > 0 {
			ph[len(ph)-1].to = max(ph[len(ph)-1].from+1, min(at, ph[len(ph)-1].to))
			r.phases[k] = append(ph, opsTimePhase{from: at, to: r.End + opsTimeLate, state: "waits for a person: full cluster crash", tone: "bad"})
			r.spoke[k] = max(at, start+1)
		}
	}
}

var opsAboutNS = regexp.MustCompile(`"(?:namespace|Namespace)"\s*:\s*"([^"]+)"`)
var opsAboutName = regexp.MustCompile(`"(?:name|Name|cluster)"\s*:\s*"([^"]+)"`)

// operatorAbout is the database resource a line of an operator's log names. The first name in it is
// the object's: the names can be there twice.
func (r *opsTimeRead) operatorAbout(file string, line int) *opsObj {
	if len(r.c.clusters) < 2 {
		return nil // it serves the only one there is
	}
	l := r.c.Lines(file)
	if line < 1 || line > len(l) {
		return nil
	}
	ns, name := opsAboutNS.FindStringSubmatch(l[line-1]), opsAboutName.FindStringSubmatch(l[line-1])
	if ns == nil || name == nil {
		return nil
	}
	for _, cl := range r.c.clusters {
		if cl.Obj != nil && cl.NS == ns[1] && (cl.Obj.Name == name[1] || strings.HasPrefix(name[1], cl.Obj.Name+"-")) {
			return r.c.ByRef(cl.Obj)
		}
	}
	return nil
}

// ---------------------------------------------------------------- the state files and the summaries

var (
	opsSumStart = regexp.MustCompile(`^\s*Started \| (\S+ \S+)(?: \S+)? \(up (\d+)\+(\d+):(\d+):(\d+)\)`)
	opsSumTime  = regexp.MustCompile(`^\s*(?:System time|Time) \| (\d{4}-\d\d-\d\d \d\d:\d\d:\d\d)`)
	opsSumHost  = regexp.MustCompile(`^\s*Host(?:name)? \| (\S+)`)
)

func (r *opsTimeRead) summaries() {
	c := r.c
	reports := map[string]bool{}
	for _, file := range sortedFileNames(c.Files) {
		p := strings.Split(file, "/")
		if len(p) < 3 || isSystemNamespace(p[0]) {
			continue
		}
		pod := c.Obj("Pod", p[0], p[1])
		if pod == nil {
			continue
		}
		id := r.clusterOf(pod.Ref())
		switch p[len(p)-1] {
		case "grastate.dat":
			kv := map[string]string{}
			for _, l := range c.Lines(file) {
				if k, v, ok := strings.Cut(l, ":"); ok {
					kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
				}
			}
			if kv["seqno"] == "" || id == "" {
				continue
			}
			text, tone := "grastate.dat holds no position (seqno -1): a member that runs, or was killed, writes that", "none"
			if kv["seqno"] != "-1" {
				text = "grastate.dat holds position " + kv["seqno"] + ": it was stopped cleanly"
			}
			if kv["safe_to_bootstrap"] == "1" {
				text, tone = text+". It says it is safe to start the cluster from this member", "change"
			}
			ct := c.CiteText(file, "seqno:", pod.Metadata.Name+"'s saved position")
			ct.Obj = pod.Ref()
			r.add(opsMoment{At: r.End, Lane: r.dbLane(id), Kind: "state", Tone: tone, Text: text, Who: pod.Metadata.Name, Obj: pod.Ref(), Cite: &ct, From: "state file"})
		case "summary.txt":
			at, line, trust := opsSummaryStart(c.Lines(file))
			if at == 0 {
				continue
			}
			// The collector reads every pod through one local port: a report can be another member's.
			for _, l := range c.Lines(file)[:min(200, len(c.Lines(file)))] {
				if m := opsSumHost.FindStringSubmatch(l); m != nil {
					if o := c.Obj("Pod", p[0], strings.SplitN(m[1], ".", 2)[0]); o != nil {
						pod = o
					}
					break
				}
			}
			k := pod.Metadata.Name + strconv.FormatInt(at, 10)
			if reports[k] {
				continue
			}
			reports[k] = true
			ct := c.CiteLine(file, line, "", "the server of "+pod.Metadata.Name+" says when it started")
			ct.Obj = pod.Ref()
			r.add(opsMoment{At: at, Lane: r.laneOf(pod), Kind: "start", Trust: trust, Text: "The database server started, by its own summary", Who: pod.Metadata.Name, Obj: pod.Ref(), Cite: &ct, From: "summary"})
		}
	}
}

// opsSummaryStart reads when a server started: pt-mysql-summary says it to the minute and how long it
// has been up to the second; pg_gather has it in its first table.
func opsSummaryStart(l []string) (at int64, line int, trust string) {
	var now time.Time
	for i, s := range l {
		if m := opsSumTime.FindStringSubmatch(s); m != nil {
			now, _ = time.Parse("2006-01-02 15:04:05", m[1])
		}
		if m := opsSumStart.FindStringSubmatch(s); m != nil {
			var n [4]int
			for j := range n {
				n[j], _ = strconv.Atoi(m[j+2])
			}
			if !now.IsZero() {
				up := time.Duration(n[0]*86400+n[1]*3600+n[2]*60+n[3]) * time.Second
				return now.Add(-up).UnixMilli(), i + 1, opsInferred
			}
			if t, err := time.Parse("2006-01-02 15:04", m[1]); err == nil {
				return t.UnixMilli(), i + 1, opsRecorded
			}
		}
		if strings.HasPrefix(s, "COPY pg_gather (") && i+1 < len(l) {
			cols := strings.Split(strings.TrimPrefix(s[:max(0, strings.Index(s, ")"))], "COPY pg_gather ("), ",")
			vals := strings.Split(l[i+1], "\t")
			if j := slices.Index(cols, "pg_start_ts"); j >= 0 && j < len(vals) {
				if t, err := time.Parse("2006-01-02 15:04:05.999999-07", vals[j]); err == nil {
					return t.UnixMilli(), i + 2, opsRecorded
				}
			}
		}
		if i > 400 {
			break
		}
	}
	return 0, 0, ""
}
