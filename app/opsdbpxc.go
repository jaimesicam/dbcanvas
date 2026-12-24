package main

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// opsdbpxc.go: Percona XtraDB Cluster as its members tell it: their saved state (grastate.dat,
// gvwstate.dat), their logs, and pt-mysql-summary. With every member down: which one to start from.
//
// A member that runs has seqno -1 on disk. Galera writes the number when it stops, so -1 means
// something only for a member that is down.

const opsPXCDoc = "https://docs.percona.com/percona-operator-for-mysql/pxc/recovery.html"

// Galera's states as SHOW STATUS spells them, from what the log calls them.
var opsWsrepStates = map[string]string{"SYNCED": "Synced", "DONOR/DESYNCED": "Donor/Desynced", "JOINED": "Joined", "JOINER": "Joiner",
	"PRIMARY": "Joining", "OPEN": "Non-primary", "CLOSED": "Closed"}

var (
	opsRePXCShift    = regexp.MustCompile(`Shifting (\S+) -> (\S+) \(TO: (-?\d+)\)`)
	opsRePXCComp     = regexp.MustCompile(`New COMPONENT: primary = (yes|no),.*memb_num = (\d+)`)
	opsRePXCDone     = regexp.MustCompile(`\(([^()]+)\): State transfer (to|from) \S+ \(([^()]+)\) (complete|failed.*)`)
	opsRePXCAsked    = regexp.MustCompile(`Member \S+ \(([^()]+)\) requested state transfer from '([^']*)'\. Selected \S+ \(([^()]+)\)`)
	opsRePXCLast     = regexp.MustCompile(`LAST_LINE:([^:]+):(?:([0-9a-fA-F-]{36}|):)?(-?\d+):`)
	opsRePXCRecov    = regexp.MustCompile(`(?:Recovered position:? (?:from storage: )?|co-ords from recovery: )([0-9a-fA-F-]{36}):(-?\d+)`)
	opsRePXCFlow     = regexp.MustCompile(`Flow-control interval: \[(\d+), (\d+)\]`)
	opsRePXCViewSize = regexp.MustCompile(`^\s*members\((\d+)\):`)
	opsRePXCViewRow  = regexp.MustCompile(`^\s*\d+: [0-9a-fA-F-]{36}, (\S+)`)
	opsRePXCCC       = regexp.MustCompile(`####### processing CC (\d+)`)
)

const opsNoUUID = "00000000-0000-0000-0000-000000000000"

// opsPXCMember is what the capture has of one member.
type opsPXCMember struct {
	pod  opsDBPod
	name string
	ct   opsContState

	state   string // Galera's word, "" when nothing says it
	stateAt int64
	cites   []opsCite
	how     string

	uuid     string
	seqno    int64
	seqKnown bool // seqno is a number to compare: not -1
	seqHow   string
	seqCite  *opsCite
	seqAt    int64  // when a log said it, 0 from grastate.dat
	shiftAt  int64  // the last change of state it logged
	givesTo  string // who it gives a state transfer to
	diskSeq  string // grastate.dat's own value
	safe     string // "1" | "0" | ""
	safeCite *opsCite
	view     int // members of gvwstate.dat
	viewCite *opsCite

	gate     *opsCite // it waits for a primary component or for the operator's signal
	comp     int      // the component's size as it last logged it
	compPrim bool
	compCite *opsCite
	compAt   int64
	names    []string // the last view's members
	lastTO   int64    // the last position its log names
	lastHow  opsDBLine
	flow     string
	flowCite *opsCite
	paused   float64 // share of its uptime that flow control held it, -1 unknown
	pauseCt  *opsCite
	ever     bool // it has been a member once
	transfer *opsPXCTransfer
	shutdown *opsCite // the last thing it logged was a clean stop
	version  string
}

type opsPXCTransfer struct {
	kind   string // SST | IST
	donor  string
	result string // complete | failed … | "" no end in the log
	at     int64
	cite   opsCite
}

func (m *opsPXCMember) serves() bool { return m.state == "Synced" || m.state == "Donor/Desynced" }

// opsPXCMembers reads every database pod of the cluster.
func opsPXCMembers(c *opsCase, cl *opsCluster) []*opsPXCMember {
	return opsMemo(c, "pxcmembers "+cl.ID, func() (out []*opsPXCMember) {
		for _, p := range opsDBPods(c, cl) {
			if p.kind == "pxc" {
				out = append(out, opsPXCRead(c, p))
			}
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].pod.ordinal < out[j].pod.ordinal })
		// Another member's log names a transfer the joiner's own log no longer has.
		for _, mb := range out {
			if mb.transfer != nil {
				continue
			}
			for _, o := range out {
				if t := opsPXCTransferOf(c, o, mb.name); t != nil && (mb.transfer == nil || t.at > mb.transfer.at) {
					mb.transfer = t
				}
			}
			// It has been a member before, though its own log is gone.
			if t := mb.transfer; t != nil && t.result == "complete" && !mb.ever {
				if mb.ever = true; mb.state == "Not started" {
					mb.state = "Down"
				}
			}
		}
		return out
	})
}

func opsPXCRead(c *opsCase, p opsDBPod) *opsPXCMember {
	mb := &opsPXCMember{pod: p, name: p.Metadata.Name, seqno: -1, lastTO: -1, paused: -1, ct: opsContStateOf(p.opsObj, "pxc")}
	dir := p.Metadata.Namespace + "/" + mb.name + "/"
	mb.disk(c, dir)
	mb.summary(c, opsMySQLSummary(c, p.opsObj))
	mb.logs(c)
	mb.settle(c)
	return mb
}

// disk reads grastate.dat and gvwstate.dat.
func (mb *opsPXCMember) disk(c *opsCase, dir string) {
	file := dir + "var/lib/mysql/grastate.dat"
	for i, l := range strings.Split(string(c.Files[file]), "\n") {
		k, v, ok := strings.Cut(l, ":")
		if v = strings.TrimSpace(v); !ok || v == "" {
			continue
		}
		switch strings.TrimSpace(k) {
		case "uuid":
			if mb.uuid = v; v != opsNoUUID {
				mb.ever = true
			}
		case "seqno":
			mb.diskSeq = v
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
				ct := c.CiteLine(file, i+1, l, fmt.Sprintf("%s stopped at seqno %d", mb.name, n))
				mb.seqno, mb.seqKnown, mb.seqHow, mb.seqCite = n, true, "grastate.dat", &ct
			}
		case "safe_to_bootstrap":
			mb.safe = v
			say := mb.name + " is not marked as the last member to stop"
			if v == "1" {
				say = mb.name + " was the last member to stop, so it may start the cluster"
			}
			ct := c.CiteLine(file, i+1, strings.TrimSpace(l), say)
			mb.safeCite = &ct
		}
	}
	file = dir + "var/lib/mysql/gvwstate.dat"
	if mb.view = opGaleraView(c.Files[file]); mb.view > 0 {
		mb.ever = true
		ct := c.CiteText(file, "member:", fmt.Sprintf("%s saved a view of %s", mb.name, opsMany(mb.view, "member", "members")))
		mb.viewCite = &ct
	}
}

// summary reads pt-mysql-summary. Its status counters are rounded rates per day: a state or a size
// read there would be wrong, a share of time is not.
func (mb *opsPXCMember) summary(c *opsCase, file string) {
	rates, section, uptime, frozen := false, "", false, -1.0
	for i, l := range strings.Split(string(c.Files[file]), "\n") {
		if strings.HasPrefix(l, "# ") {
			rates, section = false, strings.Trim(l, "# ")
		}
		if strings.HasPrefix(l, "Variable") && strings.Contains(l, "Per day") {
			rates = true
		}
		f := strings.Fields(l)
		if rates && len(f) >= 2 {
			switch f[0] {
			case "wsrep_flow_control_interval_low":
				uptime = true // the counters hold wsrep's, so a pause of zero is left out, not unread
			case "wsrep_flow_control_paused_ns":
				if v, err := strconv.ParseFloat(f[1], 64); err == nil {
					frozen = min(1, v/86400e9)
					ct := c.CiteLine(file, i+1, f[0], fmt.Sprintf("flow control held %s for about %s of its uptime", mb.name, opsShare(frozen)))
					mb.pauseCt = &ct
				}
			}
			continue
		}
		k, v, ok := strings.Cut(l, "|")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if ok && v != "" && strings.HasPrefix(section, "Percona XtraDB Cluster") {
			switch k {
			case "Cluster Size":
				if n, err := strconv.Atoi(v); err == nil {
					ct := c.CiteLine(file, i+1, v, fmt.Sprintf("%s counts %s", mb.name, opsMany(n, "member", "members")))
					mb.comp, mb.compPrim, mb.compCite = n, true, &ct
				}
			case "Node Status":
				mb.compPrim = strings.EqualFold(v, "Primary")
			}
		}
		if len(f) >= 2 && f[0] == "wsrep_local_state_comment" && strings.Trim(f[1], "0123456789") != "" {
			mb.state, mb.how = f[1], "summary.txt"
			mb.cites = []opsCite{c.CiteLine(file, i+1, f[1], fmt.Sprintf("%s says it is %s", mb.name, f[1]))}
		}
	}
	if frozen < 0 && uptime {
		frozen = 0
	}
	mb.paused = frozen
	mb.version = opsMySQLVersion(c, mb.pod.opsObj).ver
}

func opsShare(v float64) string {
	if v > 0 && v < 0.01 {
		return "less than 1 %"
	}
	return fmt.Sprintf("%.0f %%", v*100)
}

var opsPXCWords = []string{"Shifting ", "New COMPONENT:", "State transfer ", "requested state transfer", "LAST_LINE:", "Recovered position", "co-ords from recovery", "Flow-control interval",
	"members(", "-pxc-", "garb", "processing CC", "exec mysqld", "Recovery is in progress", "SST received", "SST completed", "IST received", "[ERROR]", "Shutdown complete", "====="}

func (mb *opsPXCMember) logs(c *opsCase) {
	server, stdout := opsMyLogs(c, mb.pod.opsObj, "pxc")
	// The container's output first: it can hold what the server's own file has rotated away. What the
	// file has too is read there.
	files := []string{stdout}
	begins := int64(0)
	if server != stdout {
		files = append(files, server)
		begins = opsLogBegins(c, server)
	}
	// Records of the run before this one say where it was, not where it is.
	from := int64(0)
	if mb.ct.Running && mb.ct.Started > 0 {
		from = mb.ct.Started - 2000
	}
	inView, sst, asked := false, int64(0), ""
	for _, file := range files {
		if file == "" {
			continue
		}
		opsDBScan(c, file, opsPXCWords, func(l opsDBLine) {
			t := l.text
			now := from == 0 || l.at == 0 || l.at >= from
			if m := opsRePXCViewSize.FindStringSubmatch(t); m != nil {
				if inView = file == server || begins == 0 || l.at < begins; inView {
					mb.names = nil
				}
				return
			}
			if inView {
				if m := opsRePXCViewRow.FindStringSubmatch(t); m != nil {
					mb.names = append(mb.names, m[1])
					return
				}
				inView = false
			}
			if file == stdout {
				if m := opsRePXCLast.FindStringSubmatch(t); m != nil {
					n, _ := strconv.ParseInt(m[3], 10, 64)
					ct := c.citeDB(l, "LAST_LINE", fmt.Sprintf("%s waits: no member of the cluster is primary, and it stopped at seqno %d", mb.name, n))
					mb.gate, mb.ever = &ct, true
					if m[2] != "" && m[2] != opsNoUUID {
						mb.uuid = m[2]
					}
					mb.seqno, mb.seqKnown, mb.seqHow, mb.seqCite, mb.seqAt = n, n >= 0, "its log, recovered at start", &ct, l.at
					return
				}
				if strings.Contains(t, "exec mysqld") || strings.Contains(t, "Recovery is in progress") {
					mb.gate = nil
					return
				}
			}
			if l.at == 0 && !strings.Contains(t, "MY-0") || file != server && begins > 0 && l.at >= begins && !strings.Contains(t, "ecover") {
				return
			}
			if m := opsRePXCShift.FindStringSubmatch(t); m != nil {
				if m[2] == "SYNCED" {
					mb.ever = true
				}
				to, _ := strconv.ParseInt(m[3], 10, 64)
				if to > 0 {
					mb.lastTO, mb.lastHow = to, l
				}
				mb.shutdown, mb.shiftAt, mb.givesTo = nil, l.at, ""
				if m[2] == "CLOSED" {
					ct := c.citeDB(l, m[0], fmt.Sprintf("%s left the cluster at position %s", mb.name, m[3]))
					mb.shutdown = &ct
					if to > 0 && m[1] != "OPEN" && mb.seqHow != "grastate.dat" && l.at >= mb.seqAt {
						mb.seqno, mb.seqKnown, mb.seqHow, mb.seqCite, mb.seqAt = to, true, "its log, at its clean stop", &ct, l.at
					}
				}
				if m[2] == "DONOR/DESYNCED" {
					mb.givesTo = asked
				}
				if s := opsWsrepStates[m[2]]; s != "" && now {
					mb.state, mb.stateAt, mb.how = s, l.at, "its log"
					mb.cites = []opsCite{c.citeDB(l, m[0], fmt.Sprintf("%s became %s", mb.name, s))}
				}
				return
			}
			if m := opsRePXCComp.FindStringSubmatch(t); m != nil {
				if n, _ := strconv.Atoi(m[2]); now && l.at >= mb.compAt {
					say := "%s is in the primary component, with %s"
					if m[1] == "no" {
						say = "%s is outside the primary component, with %s"
					}
					ct := c.citeDB(l, "memb_num = "+m[2], fmt.Sprintf(say, mb.name, opsMany(n, "member", "members")))
					mb.comp, mb.compPrim, mb.compAt, mb.compCite = n, m[1] == "yes", l.at, &ct
				}
				return
			}
			if m := opsRePXCCC.FindStringSubmatch(t); m != nil {
				if n, _ := strconv.ParseInt(m[1], 10, 64); n > 0 {
					mb.lastTO, mb.lastHow = n, l
				}
				return
			}
			if m := opsRePXCRecov.FindStringSubmatch(t); m != nil {
				if n, _ := strconv.ParseInt(m[2], 10, 64); n >= 0 && mb.gate == nil && l.at >= mb.seqAt && m[1] != opsNoUUID && (!mb.seqKnown || mb.seqHow != "grastate.dat") {
					ct := c.citeDB(l, m[0], fmt.Sprintf("%s recovered to seqno %d", mb.name, n))
					mb.seqno, mb.seqKnown, mb.seqHow, mb.seqCite, mb.seqAt = n, true, "its log, recovered at start", &ct, l.at
				}
				return
			}
			if m := opsRePXCFlow.FindStringSubmatch(t); m != nil {
				if m[1] != "0" && now {
					ct := c.citeDB(l, m[0], fmt.Sprintf("%s asks the others to wait when %s write sets are queued", mb.name, m[1]))
					mb.flow, mb.flowCite = m[1], &ct
				}
				return
			}
			if strings.Contains(t, "SST received") || strings.Contains(t, "SST completed") {
				sst = l.at
				return
			}
			if m := opsRePXCAsked.FindStringSubmatch(t); m != nil && m[3] == mb.name {
				asked = m[1]
			}
			mb.takeTransfer(c, l, mb.name, sst)
		})
	}
	// A position recovered at a start says nothing about where the run after it ended.
	if mb.seqAt > 0 && mb.shiftAt > mb.seqAt {
		mb.seqno, mb.seqKnown, mb.seqHow, mb.seqCite = -1, false, "", nil
	}
	if !mb.ct.Running {
		mb.gate = nil // the marker is from a container that has ended
	}
}

// takeTransfer keeps the last state transfer that name received, as a log tells it.
func (mb *opsPXCMember) takeTransfer(c *opsCase, l opsDBLine, name string, sst int64) {
	if m := opsRePXCAsked.FindStringSubmatch(l.text); m != nil && m[1] == name {
		mb.transfer = &opsPXCTransfer{donor: m[3], at: l.at, cite: c.citeDB(l, "requested state transfer", fmt.Sprintf("%s asked for a state transfer and %s was chosen to give it", name, m[3]))}
		return
	}
	m := opsRePXCDone.FindStringSubmatch(l.text)
	if m == nil {
		return
	}
	who, donor := m[1], m[3]
	if m[2] == "to" {
		who, donor = m[3], m[1]
	}
	if who != name {
		return
	}
	began := int64(0)
	if mb.transfer != nil {
		began = mb.transfer.at
	}
	t := &opsPXCTransfer{donor: donor, result: m[4], at: l.at, cite: c.citeDB(l, "State transfer", fmt.Sprintf("the state transfer from %s to %s: %s", donor, name, m[4]))}
	if m[2] == "from" && m[4] == "complete" { // the joiner's own end of it
		t.kind = "IST"
		if sst > 0 && (began == 0 || sst >= began) {
			t.kind = "SST"
		}
		if mb.name != name {
			t.kind = ""
		}
	} else if m[4] == "complete" && mb.transfer != nil && mb.transfer.kind != "" {
		return
	}
	mb.transfer = t
}

// opsPXCTransferOf is the last transfer to a member, in another member's log.
func opsPXCTransferOf(c *opsCase, of *opsPXCMember, to string) *opsPXCTransfer {
	if of.name == to {
		return nil
	}
	server, _ := opsMyLogs(c, of.pod.opsObj, "pxc")
	if server == "" {
		return nil
	}
	x := &opsPXCMember{name: of.name}
	opsDBScan(c, server, []string{"State transfer ", "requested state transfer"}, func(l opsDBLine) { x.takeTransfer(c, l, to, 0) })
	return x.transfer
}

// settle decides what the member's state is, from the container's, the log's and the readiness check.
func (mb *opsPXCMember) settle(c *opsCase) {
	o := mb.pod.opsObj
	switch {
	case mb.gate != nil:
		mb.state, mb.how, mb.cites, mb.stateAt = "Waiting to be started", "its log", []opsCite{*mb.gate}, mb.gate.At
	case mb.ct.Known && !mb.ct.Running, !mb.ct.Known && o.Str("status.phase") != "Running":
		mb.state, mb.how, mb.stateAt = "Down", "Kubernetes: the pxc container does not run", 0
		p, say := "status.containerStatuses[name=pxc].state", mb.name+"'s database container does not run"
		if !mb.ct.Known {
			p, say = "status.phase", mb.name+" has not started: "+opsPodWord(o)
		} else if mb.ct.Why != "" {
			say += ": " + mb.ct.Why
			if p += ".waiting.reason"; o.Str(p) == "" {
				p = "status.containerStatuses[name=pxc].state.terminated.reason"
			}
		}
		if !mb.ever {
			mb.state = "Not started"
		}
		mb.cites = append([]opsCite{c.Cite(o, p, say)}, mb.cites...)
	case mb.state == "" && k8sPodReady(o.k3dRawItem):
		// build/readiness-check.sh passes for these two states, and for a member that waits after a full
		// crash, which prints so into its log.
		mb.state, mb.how = "Synced or donor", "inferred: the readiness check passes for a member that is Synced, or a donor, in the primary component, and its log shows no full crash"
		mb.cites = []opsCite{c.Cite(o, "status.conditions[type=Ready].status", mb.name+" passes its readiness check")}
	case mb.state == "":
		mb.state, mb.how = "Not known", "neither its log nor its summary says"
		if mb.ct.Running && !mb.ct.Ready {
			mb.state, mb.how = "Not ready", "inferred: the readiness check fails, and it fails for every state but Synced and donor"
			mb.cites = []opsCite{c.Cite(o, "status.conditions[type=Ready].status", mb.name+" does not pass its readiness check")}
		}
	}
}

func (mb *opsPXCMember) up() bool { return mb.serves() || mb.state == "Synced or donor" }

func (mb *opsPXCMember) tone() string {
	switch mb.state {
	case "Synced", "Synced or donor":
		return "good"
	case "Donor/Desynced":
		if mb.givesTo == "garb" {
			return "good" // a backup: it still serves
		}
		return "warn"
	case "Not known", "Not started":
		return "none"
	case "Joiner", "Joined", "Joining", "Not ready":
		return "warn"
	}
	return "bad"
}

// ---------------------------------------------------------------- the view

func opsDBPXC(c *opsCase, cl *opsCluster) *opsDBView {
	cr := opsCROf(c, cl, "PerconaXtraDBCluster")
	mbs := opsPXCMembers(c, cl)
	v := &opsDBView{Cluster: cl.ID, Engine: "pxc", Title: "Percona XtraDB Cluster " + opsDBName(cl), Tone: "none"}
	want := len(mbs)
	paused := false
	if cr != nil {
		if n, ok := cr.Num("spec.pxc.size"); ok {
			want = int(n)
		}
		paused = cr.Str("spec.pause") == "true"
	}
	if len(mbs) == 0 {
		switch {
		case paused:
			v.Lead = "The cluster is paused on purpose: spec.pause is true, so no member runs. Its data stays on the volumes."
			ct := c.Cite(cr, "spec.pause", "the cluster is paused")
			v.Facts = append(v.Facts, opsFact{Label: "Paused", Value: "yes, by spec.pause", Cite: &ct})
		default:
			v.Lead = "The capture holds no database pod of this cluster."
			if want > 0 {
				v.Lead += fmt.Sprintf(" The custom resource asks for %d.", want)
				v.Tone = "bad"
			}
		}
		return v
	}

	roles := k8sRolesOf(c.Moment)
	writer, proxy := "", ""
	for _, p := range opsDBPods(c, cl) {
		if r := roles[k8sUID(p.it)]; r.Writer {
			writer = r.Pod
		}
		if p.kind == "proxy" {
			proxy = map[string]string{"haproxy": "HAProxy", "proxysql": "ProxySQL"}[p.proxy]
		}
	}
	var up, down, waiting, fresh []*opsPXCMember
	var newest *opsPXCMember // who logged the component last
	for _, mb := range mbs {
		switch {
		case mb.up():
			up = append(up, mb)
		case mb.state == "Not started":
			fresh = append(fresh, mb)
		default:
			down = append(down, mb)
		}
		if mb.gate != nil {
			waiting = append(waiting, mb)
		}
		if mb.up() && mb.comp > 0 && mb.compPrim && (newest == nil || mb.compAt > newest.compAt) {
			newest = mb
		}
		v.Members = append(v.Members, mb.member(c, writer == mb.name, proxy))
	}

	names := func(l []*opsPXCMember) (s []string) {
		for _, mb := range l {
			s = append(s, mb.name)
		}
		return s
	}
	synced := 0
	for _, mb := range up {
		if mb.state != "Donor/Desynced" {
			synced++
		}
	}
	size := max(want, len(mbs))
	switch {
	case len(up) == size:
		v.Tone = "good"
		v.Lead = fmt.Sprintf("All %s are in the primary component and synced.", opsMany(size, "member", "members"))
		if size == 1 {
			v.Lead = "The one member is in the primary component and synced. There is no second copy of the data in this cluster."
		}
		if synced < len(up) {
			v.Lead = fmt.Sprintf("All %d members are in the primary component; %d of them gives a state transfer or a backup right now.", size, len(up)-synced)
		}
	case len(up) > 0:
		v.Tone = "warn"
		v.Lead = fmt.Sprintf("%d of %d members serve.", len(up), size)
		if rest := append(append([]*opsPXCMember{}, down...), fresh...); len(rest) > 0 {
			var s []string
			for _, mb := range rest {
				s = append(s, opsStateClause(mb.name, mb.state))
			}
			v.Lead += " " + joinAnd(s) + "."
		} else {
			v.Lead += fmt.Sprintf(" The capture holds only %s.", opsMany(len(mbs), "pod", "pods"))
		}
		switch len(up) {
		case 1:
			v.Lead += " Only one copy of the data serves."
		case 2:
			v.Lead += " If one of the two stops without a clean shutdown, the other loses its majority and stops serving too."
		}
	case len(down) == 0:
		v.Lead = "No member has started yet: the cluster is still being created."
		v.Tone = "warn"
	default:
		v.Tone = "bad"
		v.Lead = "No member serves: " + joinAnd(names(down)) + plural(len(down), " is", " are") + " not in a primary component."
		if len(waiting) == size {
			v.Lead = "Every member has stopped, and each of them waits to be told which one starts the cluster."
		}
	}
	if paused {
		v.Note = "spec.pause is true: the operator is stopping this cluster on purpose."
	}
	if writer != "" && proxy != "" && len(up) > 0 {
		v.Lead += fmt.Sprintf(" %s sends the writes to %s.", proxy, writer)
	}

	// The primary component.
	if newest != nil {
		g := opsDBGroup{Name: "Primary component", Kind: "component", Tone: "good", Text: opsMany(newest.comp, "member", "members")}
		garb := 0
		for _, n := range newest.names {
			if n == "garb" {
				garb++
			}
		}
		if len(newest.names) == newest.comp {
			g.Text += ": " + joinAnd(newest.names)
		}
		if newest.comp-garb < size {
			g.Tone = "warn"
			g.Text += fmt.Sprintf(". The cluster should have %d", size)
		}
		if garb > 0 {
			g.Text += ". garb is an arbitrator without data: the operator runs one while it takes a backup"
		}
		g.Text += "."
		v.Groups = append(v.Groups, g)
		v.Facts = append(v.Facts, opsFact{Label: "Primary component", Value: opsMany(newest.comp, "member", "members"), Tone: g.Tone, Hint: "as " + newest.name + " last logged it", Cite: newest.compCite})
	} else if view := opsPXCWidest(mbs); view != nil {
		v.Facts = append(v.Facts, opsFact{Label: "Last saved view", Value: opsMany(view.view, "member", "members"), Hint: "from gvwstate.dat; an arbitrator counts as a member", Cite: view.viewCite})
	}
	// Histories that differ are two clusters.
	uuids := map[string][]string{}
	for _, mb := range mbs {
		if mb.uuid != "" && mb.uuid != opsNoUUID {
			uuids[mb.uuid] = append(uuids[mb.uuid], mb.name)
		}
	}
	if len(uuids) == 1 {
		for u := range uuids {
			v.Facts = append(v.Facts, opsFact{Label: "Cluster's id", Value: u, Hint: "the same on every member that has one"})
		}
	} else if len(uuids) > 1 {
		var s []string
		for u, l := range uuids {
			s = append(s, joinAnd(l)+" "+plural(len(l), "has", "have")+" "+u)
		}
		sort.Strings(s)
		v.Facts = append(v.Facts, opsFact{Label: "Cluster's id", Value: strings.Join(s, "; "), Tone: "bad", Hint: "Members with different ids hold different histories. They cannot be merged: one has to be given up."})
		v.Tone = "bad"
	}
	v.Facts = append(v.Facts, opsPXCFlowFact(mbs)...)
	for _, mb := range mbs {
		if t := mb.transfer; t != nil {
			f := opsFact{Label: "Last state transfer to " + mb.name, Value: t.words(), Cite: &t.cite}
			switch {
			case strings.HasPrefix(t.result, "failed"):
				f.Tone = "bad"
			case t.result == "" && !mb.up():
				f.Tone = "warn"
			}
			v.Facts = append(v.Facts, f)
		}
	}
	if cr != nil && cr.Get("status.recovery") != nil {
		ct := c.Cite(cr, "status.recovery", "the operator recovered this cluster before")
		v.Facts = append(v.Facts, opsFact{Label: "Recovered before", Value: fmt.Sprintf("from %s at seqno %s, %s", cr.Str("status.recovery.lastRecoveryPod"), cr.Str("status.recovery.lastRecoverySeqNo"),
			orDefault(opsDBUTC(opsMS(cr.Str("status.recovery.lastRecoveryTime"))), "time not recorded")), Hint: "The operator refuses to recover by itself from an older position than this one.", Cite: &ct})
	}

	// Down for good: nobody serves, nobody is on the way in, and there was a cluster before.
	ever, coming := false, false
	for _, mb := range mbs {
		ever = ever || mb.ever
		coming = coming || mb.state == "Joiner" || mb.state == "Joined" || mb.state == "Joining"
	}
	if needed := len(up) == 0 && ever && !coming; !paused && (needed || len(up) > 0) {
		v.Recover = opsPXCRecover(c, cl, cr, mbs, needed, size)
	}
	v.Links = append(v.Links, opsFact{Label: "Crash recovery, in the operator's documentation", Value: opsPXCDoc})
	return v
}

func opsDBLower(s string) string {
	if s == "" || strings.HasPrefix(s, "Synced") {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

func opsPXCWidest(mbs []*opsPXCMember) (w *opsPXCMember) {
	for _, mb := range mbs {
		if mb.view > 0 && (w == nil || mb.view > w.view) {
			w = mb
		}
	}
	return w
}

func (t *opsPXCTransfer) words() string {
	s := strings.TrimSpace(map[string]string{"SST": "whole copy (SST)", "IST": "missing part only (IST)"}[t.kind] + " from " + t.donor)
	switch {
	case t.result == "complete":
		s += ", complete"
	case t.result == "":
		s += ", started; its end is not in the log"
	default:
		s += ", " + k8sMaskLine(t.result)
	}
	return s
}

func opsPXCFlowFact(mbs []*opsPXCMember) (out []opsFact) {
	var worst *opsPXCMember
	read := 0
	for _, mb := range mbs {
		if mb.paused < 0 {
			continue
		}
		if read++; worst == nil || mb.paused > worst.paused {
			worst = mb
		}
	}
	const what = "Flow control makes the whole cluster wait for its slowest member."
	if worst != nil {
		f := opsFact{Label: "Flow control", Value: "no pause counted on " + opsMany(read, "member", "members"), Tone: "good", Hint: what}
		if worst.paused > 0 {
			f.Value, f.Cite = fmt.Sprintf("held for about %s of the uptime (%s)", opsShare(worst.paused), worst.name), worst.pauseCt
			if f.Tone = "none"; worst.paused >= 0.05 {
				f.Tone = "warn"
			}
		}
		out = append(out, f)
	}
	for _, mb := range mbs {
		if mb.flow != "" && mb.up() {
			f := opsFact{Label: "Flow control starts at", Value: mb.flow + " queued write sets", Hint: "gcs.fc_limit, scaled by the number of members", Cite: mb.flowCite}
			if n, _ := strconv.Atoi(mb.flow); n > 0 && n < 16 {
				f.Tone, f.Hint = "warn", "A low limit: a short stall of one member already makes the whole cluster wait."
			}
			if worst == nil {
				f.Hint += ". The log does not record the pauses themselves"
			}
			return append(out, f)
		}
	}
	return out
}

func (mb *opsPXCMember) member(c *opsCase, writer bool, proxy string) opsMember {
	m := opsMember{Obj: mb.pod.Ref(), Name: mb.name, Role: "member", State: mb.state, Tone: mb.tone(), Pod: opsPodWord(mb.pod.opsObj), Version: mb.version, How: mb.how, Cites: append([]opsCite{}, mb.cites...), At: mb.stateAt}
	if writer {
		m.Role = "member, takes the writes"
	}
	add := func(label, value, hint string, cite *opsCite) {
		m.Cells = append(m.Cells, opsFact{Label: label, Value: value, Hint: hint, Cite: cite})
	}
	if mb.seqKnown && !mb.up() {
		m.Pos = strconv.FormatInt(mb.seqno, 10)
		if mb.seqCite != nil {
			m.Cites = append(m.Cites, *mb.seqCite)
		}
	} else if mb.up() && mb.lastTO > 0 {
		m.Pos = strconv.FormatInt(mb.lastTO, 10) + " or later"
		m.Cites = append(m.Cites, c.citeDB(mb.lastHow, "", fmt.Sprintf("%s was at position %d when its log last named one", mb.name, mb.lastTO)))
	}
	switch {
	case mb.diskSeq == "":
	case mb.diskSeq == "-1" && mb.ct.Running && mb.gate == nil:
		add("seqno on disk", "-1", "Normal while it runs: Galera writes the number when the server stops.", nil)
	case mb.diskSeq == "-1":
		add("seqno on disk", "-1", "It did not stop cleanly. The position is recovered from the data when it starts.", nil)
	default:
		add("seqno on disk", mb.diskSeq, "It stopped cleanly at this position.", nil)
	}
	switch {
	case mb.safe == "1":
		add("Safe to bootstrap", "yes", "It was the last member to stop.", mb.safeCite)
	case mb.safe == "0" && mb.up():
		add("Safe to bootstrap", "no", "Normal while the cluster runs.", mb.safeCite)
	case mb.safe == "0":
		add("Safe to bootstrap", "no", "Galera will not let it start the cluster unless it is told to.", mb.safeCite)
	}
	if mb.comp > 0 && mb.up() {
		add("Component", opsMany(mb.comp, "member", "members"), "", mb.compCite)
	} else if mb.view > 0 {
		add("Saved view", opsMany(mb.view, "member", "members"), "gvwstate.dat stays only when the server did not stop cleanly.", mb.viewCite)
	}
	if t := mb.transfer; t != nil {
		add("Last state transfer", t.words(), "", &t.cite)
	}
	return m
}

// ---------------------------------------------------------------- recovery

// opsPXCPick chooses the member to start from: the highest seqno of one history. "" when the capture
// does not settle it, and why says so.
func opsPXCPick(mbs []*opsPXCMember) (from *opsPXCMember, why string, cites []opsCite) {
	uuids := map[string]bool{}
	var unknown []string
	for _, mb := range mbs {
		if mb.uuid != "" && mb.uuid != opsNoUUID {
			uuids[mb.uuid] = true
		}
		if !mb.seqKnown {
			unknown = append(unknown, mb.name)
			continue
		}
		if mb.seqCite != nil {
			cites = append(cites, *mb.seqCite)
		}
		if from == nil || mb.seqno > from.seqno {
			from = mb
		}
	}
	if len(uuids) > 1 {
		return nil, "The members carry different cluster ids, so their numbers cannot be compared. Decide by hand whose data is the right one before anything is started.", cites
	}
	var safe *opsPXCMember
	for _, mb := range mbs {
		if mb.safe == "1" {
			safe = mb
		}
	}
	if from == nil {
		if safe != nil {
			return safe, safe.name + " is marked safe to bootstrap: it was the last member to stop, so nothing newer exists on the others.", []opsCite{*safe.safeCite}
		}
		return nil, "No member's position is in the capture: seqno is -1 on disk after a crash, and no log says what was recovered. Read it from the logs first.", nil
	}
	same := 0
	for _, mb := range mbs {
		if mb.seqKnown && mb.seqno == from.seqno {
			same++
		}
	}
	switch {
	case safe != nil && safe != from && safe.seqKnown && safe.seqno == from.seqno:
		from = safe
		fallthrough
	case safe == from:
		why = fmt.Sprintf("%s has the highest seqno, %d, and is marked safe to bootstrap: it was the last member to stop.", from.name, from.seqno)
	case safe != nil && !safe.seqKnown:
		return safe, fmt.Sprintf("%s is marked safe to bootstrap: it was the last member to stop. Its own seqno is not in the capture; check that it is not below %d, the highest of the others (%s).", safe.name, from.seqno, from.name), append(cites, *safe.safeCite)
	case safe != nil:
		why = fmt.Sprintf("%s has the highest seqno, %d. %s is marked safe to bootstrap but stands at %d: starting from it would lose what came after.", from.name, from.seqno, safe.name, safe.seqno)
	case same > 1 && same == len(mbs):
		why = fmt.Sprintf("All members stopped at the same seqno, %d, so any of them will do. The operator takes the first.", from.seqno)
	case same > 1:
		why = fmt.Sprintf("%s has the highest seqno, %d, shared by %s.", from.name, from.seqno, opsMany(same, "member", "members"))
	default:
		var s []string
		for _, mb := range mbs {
			if mb != from && mb.seqKnown {
				s = append(s, fmt.Sprintf("%s stands at %d", mb.name, mb.seqno))
			}
		}
		why = fmt.Sprintf("%s has the highest seqno, %d", from.name, from.seqno)
		if len(s) > 0 {
			why += "; " + joinAnd(s)
		}
		why += ". The highest number has the newest data."
	}
	if len(unknown) > 0 {
		for _, mb := range mbs {
			if !mb.seqKnown && mb.lastTO > from.seqno {
				return nil, fmt.Sprintf("%s has the highest seqno the capture holds, %d, but the log of %s goes on to position %d at least. Read the positions from the logs before anything is started.", from.name, from.seqno, mb.name, mb.lastTO), cites
			}
		}
		why += fmt.Sprintf(" The capture does not say where %s stopped: check %s before you start.", joinAnd(unknown), plural(len(unknown), "it", "them"))
	}
	return from, why, cites
}

func opsPXCRecover(c *opsCase, cl *opsCluster, cr *opsObj, mbs []*opsPXCMember, needed bool, size int) *opsRecovery {
	ns, name := cl.NS, ""
	if cl.Obj != nil {
		name = cl.Obj.Name
	}
	if cr != nil {
		name = cr.Metadata.Name
	}
	var pods, notRunning, up []string
	waiting := 0
	for _, mb := range mbs {
		pods = append(pods, mb.name)
		if !mb.ct.Running {
			notRunning = append(notRunning, mb.name+" ("+opsPodWord(mb.pod.opsObj)+")")
		}
		if mb.gate != nil {
			waiting++
		}
		if mb.up() {
			up = append(up, mb.name)
		}
	}
	k := "kubectl -n " + ns + " "
	loop := opsShellNames(pods)
	auto := cr == nil || cr.Str("spec.pxc.autoRecovery") != "false"
	r := &opsRecovery{Needed: needed}
	step := func(title, text, cmd string) {
		r.Steps = append(r.Steps, opsNext{Title: title, Text: text, Cmd: cmd, Doc: opsPXCDoc})
	}
	readPos := func() {
		step("Read every member's position", "Each waiting member prints its seqno. The highest one has the newest data.",
			"for p in "+loop+"; do echo \"== $p\"; "+k+"logs $p -c pxc | grep '(seqno):'; done")
	}
	watch := func() {
		if name != "" {
			step("Watch the others join", "They join one after the other and copy what they miss. The resource says ready when all of them serve.", k+"get pxc "+name+" -w")
		}
	}
	if !needed {
		r.Why = fmt.Sprintf("Nothing has to be started by hand: %s. If all of them stop at once, start from the one with the highest seqno at that time. It cannot be told in advance.", joinAnd(up)+plural(len(up), " serves", " serve"))
		if auto {
			r.Why += " The operator does this by itself once every pod runs again (spec.pxc.autoRecovery)."
		} else {
			r.Why += " It will not happen by itself: spec.pxc.autoRecovery is false."
		}
		readPos()
		step("Start from the highest", "Put the name of that pod in the place of POD.", k+"exec POD -c pxc -- sh -c 'kill -s USR1 1'")
		watch()
		return r
	}

	from, why, _ := opsPXCPick(mbs)
	r.Why = why
	pick := "POD"
	if from != nil {
		r.From, pick = from.name, from.name
	}
	if len(mbs) < size {
		notRunning = append(notRunning, fmt.Sprintf("%s missing", opsMany(size-len(mbs), "pod", "pods")))
	}
	if len(notRunning) > 0 {
		text := "Not running: " + joinAnd(notRunning) + ". Fix what keeps them down first."
		if auto {
			text += " The operator starts its recovery only when every member's pod runs."
		}
		step("Get every member's pod to run", text, k+"get pods -l app.kubernetes.io/component=pxc,app.kubernetes.io/instance="+name)
	}
	var refused *k8sEvent
	if cr != nil {
		for _, e := range c.Events(cr) {
			if e.Reason == "AutomaticRecoveryRefused" {
				refused = &e
			}
		}
	}
	switch {
	case refused != nil:
		r.Why += " The operator refused to recover by itself: this position is older than the one it recovered from last time, or the cluster's id has changed."
		step("Make sure this is the data you expect", "The operator holds back because the data may be older than before: after a restore, a start by hand, or volumes copied from another cluster. Compare the ids and positions.",
			"for p in "+loop+"; do echo \"== $p\"; "+k+"logs $p -c pxc | grep LAST_LINE; done")
		step("Clear the record of the last recovery", "The operator then recovers by itself. If the record comes back, a pass was already under way: run it again. Needs kubectl 1.24 or newer.",
			k+"patch pxc "+name+" --subresource=status --type=merge -p '{\"status\":{\"recovery\":null}}'")
	case auto && waiting == size:
		step("Let the operator do it", "spec.pxc.autoRecovery is on and every member waits, so the operator signals the member with the highest seqno by itself, within a pass or two. Go on by hand only if nothing has moved after a few minutes.",
			k+"get events --field-selector involvedObject.name="+name+" --sort-by=.lastTimestamp")
	case auto:
		step("Give the operator a chance", "spec.pxc.autoRecovery is on. A member outside the primary component is restarted by its liveness check and then waits. Once every member runs and waits, the operator starts the one with the highest seqno by itself.", k+"get pxc "+name+" -w")
	default:
		if cr != nil {
			step("Know that nothing happens by itself", "spec.pxc.autoRecovery is false, so the operator leaves this to you.", k+"get pxc "+name+" -o jsonpath='{.spec.pxc.autoRecovery}'")
		}
	}
	readPos()
	text := "This tells the waiting member to start the cluster as its first member. Send it to one member only."
	if from == nil {
		text = "Put the name of the pod with the highest seqno in the place of POD. Send it to one member only."
	}
	step("Start from "+strings.Replace(pick, "POD", "the highest", 1), text, k+"exec "+pick+" -c pxc -- sh -c 'kill -s USR1 1'")
	watch()

	// The long way, for a member that never gets as far as waiting.
	image := ""
	if cr != nil {
		image = cr.Str("spec.pxc.image")
	}
	if name == "" || image == "" {
		return r
	}
	inGate := "for p in " + loop + "; do "
	strategy := cr.Str("spec.updateStrategy")
	if strategy == "" || strategy == "SmartUpdate" {
		step("By hand, 1: stop the operator from restarting pods", "Only when a member does not come as far as waiting. Take a copy of the volumes before you go on.",
			k+"patch pxc "+name+" --type=merge -p '{\"spec\":{\"updateStrategy\":\"OnDelete\"}}'")
	}
	step("By hand, 2: use the debug image", "It is the same version, and it does not exit when the server cannot start. Check that this tag exists for your version.",
		k+"patch pxc "+name+" --type=merge -p '{\"spec\":{\"pxc\":{\"image\":\""+image+"-debug\"}}}'\n"+k+"delete pod "+loop+" --force --grace-period=0")
	step("By hand, 3: keep the pods alive", "When they run, this file makes the liveness check pass, and a server left over is ended.",
		inGate+k+"exec $p -c pxc -- touch /var/lib/mysql/sst_in_progress; done\n"+inGate+k+"exec $p -c pxc -- sh -c 'kill -9 $(ps -C mysqld-ps -o pid=) 2>/dev/null'; done")
	step("By hand, 4: read the saved state", "The highest seqno is the member to start from. For a member with -1, wsrep_recover finds it.",
		inGate+"echo \"== $p\"; "+k+"exec $p -c pxc -- cat /var/lib/mysql/grastate.dat; done")
	step("By hand, 5: start from "+strings.Replace(pick, "POD", "the highest", 1), "The last command keeps running: use a terminal of its own.",
		k+"exec "+pick+" -c pxc -- mysqld --wsrep_recover\n"+
			k+"exec "+pick+" -c pxc -- sed -i 's/safe_to_bootstrap: 0/safe_to_bootstrap: 1/g' /var/lib/mysql/grastate.dat\n"+
			k+"exec "+pick+" -c pxc -- sed -i 's/wsrep_cluster_address=.*/wsrep_cluster_address=gcomm:\\/\\//g' /etc/mysql/node.cnf\n"+
			k+"exec "+pick+" -c pxc -- mysqld")
	var others []string
	for _, p := range pods {
		if p != pick {
			others = append(others, p)
		}
	}
	rest := opsShellNames(others)
	if from == nil {
		rest = "OTHER_PODS"
	}
	step("By hand, 6: go back to the normal image", "First the other members, then the one you started from, once the others serve.",
		k+"patch pxc "+name+" --type=merge -p '{\"spec\":{\"pxc\":{\"image\":\""+image+"\"}}}'\n"+inGate+k+"exec $p -c pxc -- rm -f /var/lib/mysql/sst_in_progress; done\n"+
			k+"delete pod "+rest+" --force --grace-period=0")
	step("By hand, 7: let "+strings.Replace(pick, "POD", "the first member", 1)+" join again", "When the others are ready, delete the pod you started from: it comes back as an ordinary member.", k+"delete pod "+pick+" --force --grace-period=0")
	if strategy == "" || strategy == "SmartUpdate" {
		step("By hand, 8: give the operator its strategy back", "", k+"patch pxc "+name+" --type=merge -p '{\"spec\":{\"updateStrategy\":\"SmartUpdate\"}}'")
	}
	return r
}

// ---------------------------------------------------------------- what MySQL is set to

// opsMySQLRun is the running server's version and where it was read.
type opsMySQLRun struct {
	ver  string
	cite opsCite
}

var opsReMySQLReady = regexp.MustCompile(`ready for connections\. Version: '([^']+)'`)

// opsMySQLVersion is the version of the server that runs in a pod: what the summary was told, or what
// it logged when it started.
func opsMySQLVersion(c *opsCase, o *opsObj) opsMySQLRun {
	return opsMemo(c, "mysqlversion "+o.Metadata.Namespace+"/"+o.Metadata.Name, func() (r opsMySQLRun) {
		file := opsMySQLSummary(c, o)
		if l, v := opsSummaryLine(c, file, "Report On Port", "Version"); v != "" {
			r.ver = strings.Fields(v)[0]
			r.cite = c.CiteLine(file, l, r.ver, fmt.Sprintf("%s runs %s", o.Metadata.Name, r.ver))
			return r
		}
		ct := opsDBContainer(o)
		st := opsContStateOf(o, ct)
		server, _ := opsMyLogs(c, o, ct)
		if server == "" {
			return r
		}
		opsDBScan(c, server, []string{"ready for connections. Version"}, func(l opsDBLine) {
			if m := opsReMySQLReady.FindStringSubmatch(l.text); m != nil && (st.Started == 0 || l.at >= st.Started-2000) {
				r.ver = m[1]
				r.cite = c.citeDB(l, "Version: '"+m[1]+"'", fmt.Sprintf("%s started as %s", o.Metadata.Name, m[1]))
			}
		})
		return r
	})
}

// opsSummaryLine finds "  Name | value" in a section of pt-mysql-summary.
func opsSummaryLine(c *opsCase, file, section, name string) (line int, value string) {
	in := false
	for i, l := range strings.Split(string(c.Files[file]), "\n") {
		if strings.HasPrefix(l, "# ") {
			in = strings.HasPrefix(l[2:], section)
			continue
		}
		if k, v, ok := strings.Cut(l, "|"); in && ok && strings.TrimSpace(k) == name {
			return i + 1, strings.TrimSpace(v)
		}
	}
	return 0, ""
}

var opsReSummarySize = regexp.MustCompile(`^([\d.]+)\s*([kKMGT]?)B?$`)

// opsMySQLSize reads a size as MySQL and pt-mysql-summary write it: K, M, G and T are powers of 1024,
// where Kubernetes' own M and G are powers of 1000.
func opsMySQLSize(s string) (int64, bool) {
	m := opsReSummarySize.FindStringSubmatch(strings.Trim(strings.TrimSpace(s), `"'`))
	if m == nil {
		return 0, false
	}
	f, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false
	}
	mult := map[string]float64{"": 1, "K": 1 << 10, "M": 1 << 20, "G": 1 << 30, "T": 1 << 40}[strings.ToUpper(m[2])]
	return int64(f * mult), true
}

var opsReBufferPool = regexp.MustCompile(`(?m)^[ \t]*(?:loose[-_])?innodb[-_]buffer[-_]pool[-_]size[ \t]*=[ \t]*([^\s#;]+)`)

// opsMySQLConf is what the configuration gives the buffer pool: what the server has after its next
// start. byOperator: the operator worked it out from the container's memory.
func opsMySQLConf(c *opsCase, o *opsObj) (size int64, cite opsCite, byOperator, ok bool) {
	try := func(cm *opsObj) {
		data, _ := cm.Get("data").(map[string]any)
		for _, k := range opsSortedKeys(data) {
			all := opsReBufferPool.FindAllStringSubmatch(opsText1(data[k]), -1)
			if len(all) == 0 {
				continue
			}
			n, good := opsMySQLSize(all[len(all)-1][1])
			if !good {
				continue
			}
			size, ok = n, true
			byOperator = strings.HasPrefix(cm.Metadata.Name, "auto-")
			cite = c.CiteText(cm.File, all[len(all)-1][1], fmt.Sprintf("ConfigMap %s sets the buffer pool to %s", cm.Metadata.Name, k8sMemText(n)), opsLineIn(c, cm, all[len(all)-1][0]))
			cite.Obj, cite.Path = cm.Ref(), "data."+k
		}
	}
	var names []string
	for _, v := range opsList(o.Get("spec.volumes")) {
		if n := opsText1(opsAt(v, "configMap.name")); n != "" {
			names = append(names, n)
		}
		for _, s := range opsList(opsAt(v, "projected.sources")) {
			if n := opsText1(opsAt(s, "configMap.name")); n != "" {
				names = append(names, n)
			}
		}
	}
	// The operator's own first: what the user wrote is read after it, and wins.
	sort.SliceStable(names, func(i, j int) bool {
		return strings.HasPrefix(names[i], "auto-") && !strings.HasPrefix(names[j], "auto-")
	})
	for _, n := range names {
		if cm := c.Obj("ConfigMap", o.Metadata.Namespace, n); cm != nil {
			try(cm)
		}
	}
	// The custom resource is where it is changed; it wins when it has the setting.
	if cr := c.Owner(o); cr != nil {
		for _, p := range []string{"spec.pxc.configuration", "spec.mysql.configuration"} {
			all := opsReBufferPool.FindAllStringSubmatch(cr.Str(p), -1)
			if len(all) == 0 {
				continue
			}
			if n, good := opsMySQLSize(all[len(all)-1][1]); good {
				size, ok, byOperator = n, true, false
				at, _ := c.fieldLine(cr, p)
				cite = c.CiteText(cr.File, strings.TrimSpace(all[len(all)-1][0]), fmt.Sprintf("%s sets the buffer pool to %s", p, k8sMemText(n)), at)
				cite.Obj, cite.Path = cr.Ref(), p
			}
		}
	}
	return size, cite, byOperator, ok
}

// opsLineIn is the line of an object's text that holds a piece of one of its values.
func opsLineIn(c *opsCase, o *opsObj, text string) int {
	l := strings.Split(string(c.Files[o.File]), "\n")
	for i := max(0, o.Line-1); i < min(len(l), o.End); i++ {
		if strings.Contains(l[i], strings.TrimSpace(text)) {
			return i + 1
		}
	}
	return o.Line
}

func opsSortedKeys(m map[string]any) (out []string) {
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var opsRePoolLog = regexp.MustCompile(`Initializing buffer pool, total size = ([\d.]+)([KMGT]?)`)

// opsMySQLRunsWith is the buffer pool a server has: as the summary was told, or as the server logged
// it when it last began. A server that is killed while it starts has logged it too.
func opsMySQLRunsWith(c *opsCase, o *opsObj) (size int64, cite opsCite, ok bool) {
	file, name := opsMySQLSummary(c, o), o.Metadata.Name
	if l, v := opsSummaryLine(c, file, "InnoDB", "Buffer Pool Size"); v != "" {
		if n, ok := opsMySQLSize(v); ok {
			return n, c.CiteLine(file, l, v, fmt.Sprintf("%s runs with a buffer pool of %s", name, k8sMemText(n))), true
		}
	}
	server, stdout := opsMyLogs(c, o, opsDBContainer(o))
	last := int64(-1)
	for _, f := range []string{server, stdout} {
		if f == "" {
			continue
		}
		opsDBScan(c, f, []string{"Initializing buffer pool, total size"}, func(l opsDBLine) {
			m := opsRePoolLog.FindStringSubmatch(l.text)
			if m == nil || l.at < last {
				return
			}
			if n, good := opsMySQLSize(m[1] + m[2]); good {
				last, size, ok = l.at, n, true
				cite = c.citeDB(l, m[0], fmt.Sprintf("%s began with a buffer pool of %s", name, k8sMemText(n)))
			}
		})
	}
	return size, cite, ok
}

// opsMemMySQL is the buffer pool of the server that runs in a pod, or the one it is given at its next
// start when nothing says what it runs with.
func opsMemMySQL(c *opsCase, o *opsObj) (int64, opsCite, bool) {
	if n, ct, ok := opsMySQLRunsWith(c, o); ok {
		return n, ct, true
	}
	n, ct, _, ok := opsMySQLConf(c, o)
	return n, ct, ok
}

func opsRunMySQL(c *opsCase, o *opsObj) (string, opsCite, bool) {
	r := opsMySQLVersion(c, o)
	return r.ver, r.cite, r.ver != ""
}

var opsReProcesses = regexp.MustCompile(`(\d+) connected, (\d+) running`)

// opsThreadsMySQL is how many threads ran when the summary was taken.
func opsThreadsMySQL(c *opsCase, o *opsObj) (int, opsCite, bool) {
	file := opsMySQLSummary(c, o)
	l, v := opsSummaryLine(c, file, "Report On Port", "Processes")
	m := opsReProcesses.FindStringSubmatch(v)
	if m == nil {
		return 0, opsCite{}, false
	}
	n, _ := strconv.Atoi(m[2])
	return n, c.CiteLine(file, l, m[0], fmt.Sprintf("%s had %s running", o.Metadata.Name, opsMany(n, "thread", "threads"))), true
}
