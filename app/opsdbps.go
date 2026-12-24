package main

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// opsdbps.go: Percona Server for MySQL under its operator: a group (Group Replication, the default) or
// a primary with asynchronous replicas that Orchestrator watches.

const opsPSDoc = "https://docs.percona.com/percona-operator-for-mysql/ps/crash-recovery.html"

// opsGRStates says what a record of Group Replication makes of the server that wrote it, by its code.
// The names are replication_group_members' own.
var opsGRStates = map[string]string{
	"MY-011490": "ONLINE", "MY-011510": "ONLINE", "MY-011498": "ONLINE",
	"MY-013587": "RECOVERING", "MY-013471": "RECOVERING", "MY-013469": "RECOVERING",
	"MY-011495": "No majority",
	"MY-011451": "ERROR", "MY-011452": "ERROR", "MY-011712": "ERROR",
	"MY-011504": "OFFLINE", "MY-011522": "OFFLINE", "MY-011640": "OFFLINE", "MY-011650": "OFFLINE", "MY-011651": "OFFLINE",
}

var opsGRSay = map[string]string{
	"MY-011490": "was declared online in the group", "MY-011510": "is the group's primary", "MY-011498": "reached a majority again",
	"MY-013587": "is joining the group", "MY-013471": "is catching up from another member", "MY-013469": "is too far behind and takes a whole copy",
	"MY-011495": "cannot reach a majority of the group and refuses writes",
	"MY-011451": "could not apply a transaction and leaves the group", "MY-011452": "could not apply a transaction and leaves the group", "MY-011712": "was made read-only after an error",
	"MY-011504": "left the group", "MY-011522": "holds transactions the group does not have and was refused", "MY-011640": "gave up waiting to join the group",
	"MY-011650": "stopped Group Replication", "MY-011651": "stopped Group Replication",
}

var (
	opsReMyCode     = regexp.MustCompile(`\[(MY-\d{6})\]`)
	opsReGRView     = regexp.MustCompile(`Group membership changed to (.+) on view ([\d:]+)`)
	opsReGRPrimary  = regexp.MustCompile(`(?:primary member address|new primary with address) ([^:\s]+)`)
	opsRePSCrash    = regexp.MustCompile(`Latest GTID_EXECUTED on this node is (.*)$`)
	opsReReplErr    = regexp.MustCompile(`Replica (I/O|SQL)(?: thread)? for channel '([^']*)': (.*)$`)
	opsReReplFrom   = regexp.MustCompile(`receiver thread for channel '([^']*)': connected to source '[^@']*@([^:']+)`)
	opsReReplSQL    = regexp.MustCompile(`Replica SQL thread for channel '([^']*)' initialized`)
	opsReSummarySl  = regexp.MustCompile(`(?i)^Is (not )?a (?:slave|replica), has (\d+) (?:slaves|replicas) connected`)
	opsReOrcFailure = regexp.MustCompile(`((?:Unreachable|Dead)\w*(?:Master|Primary|Replica)\w*)`)
	opsReOrcGood    = regexp.MustCompile(`(?i)(?:successfully )?promoted (\S+)`)
	opsReOrcLeader  = regexp.MustCompile(`raft leader is (\S+)`)
)

type opsPSMember struct {
	pod     opsDBPod
	name    string
	ct      opsContState
	primary bool // the operator's label
	state   string
	stateAt int64
	how     string
	cites   []opsCite

	known    map[string]bool // every member its log ever named
	view     []string
	viewID   string
	viewAt   int64
	viewCite *opsCite
	says     string // whom it names as the primary
	saysAt   int64
	saysCite *opsCite

	crash     *opsCite // it stands in a full cluster crash
	gtid      string
	source    string // async: whom it follows
	srcCite   *opsCite
	errs      map[string]opsFact // async: the error each thread stopped with
	refused   *opsCite
	version   string
	replicaOf int // the summary: 1 a replica, 0 not, -1 unknown
	ever      bool
}

var opsPSWords = []string{"group_replication", "FULL_CLUSTER_CRASH", "Latest GTID_EXECUTED", "Replica ", "ready for connections. Version", "Shutdown complete"}

func opsPSRead(c *opsCase, p opsDBPod, async bool) *opsPSMember {
	mb := &opsPSMember{pod: p, name: p.Metadata.Name, ct: opsContStateOf(p.opsObj, "mysql"), errs: map[string]opsFact{}, known: map[string]bool{}, replicaOf: -1,
		primary: p.Metadata.Labels["mysql.percona.com/primary"] == "true"}
	mb.version = opsMySQLVersion(c, p.opsObj).ver
	sum := opsMySQLSummary(c, p.opsObj)
	if _, v := opsSummaryLine(c, sum, "Report On Port", "Replication"); v != "" {
		if m := opsReSummarySl.FindStringSubmatch(v); m != nil {
			if mb.replicaOf = 1; m[1] != "" {
				mb.replicaOf = 0
			}
		}
	}
	server, stdout := opsMyLogs(c, p.opsObj, "mysql")
	from := int64(0)
	if mb.ct.Running && mb.ct.Started > 0 {
		from = mb.ct.Started - 2000
	}
	var ready *opsCite
	var readyAt int64
	files := []string{stdout}
	begins := int64(0)
	if server != stdout {
		files = append(files, server)
		begins = opsLogBegins(c, server)
	}
	for _, file := range files {
		if file == "" {
			continue
		}
		opsDBScan(c, file, opsPSWords, func(l opsDBLine) {
			t := l.text
			if file == stdout {
				if m := opsRePSCrash.FindStringSubmatch(t); m != nil {
					ct := c.citeDB(l, "Latest GTID_EXECUTED", mb.name+" found no group to join when it started: a full cluster crash")
					mb.crash, mb.gtid, mb.ever = &ct, strings.TrimSpace(m[1]), true
					return
				}
			}
			if l.at > 0 && l.at < from || file != server && begins > 0 && l.at >= begins {
				return
			}
			if strings.Contains(t, "ready for connections. Version") && !strings.Contains(t, "port: 0") {
				ct := c.citeDB(l, "ready for connections", mb.name+" accepts connections")
				ready, readyAt, mb.ever = &ct, l.at, true
				return
			}
			if strings.Contains(t, "Shutdown complete") {
				ready = nil
				return
			}
			code := ""
			if m := opsReMyCode.FindStringSubmatch(t); m != nil {
				code = m[1]
			}
			if strings.Contains(t, "Plugin group_replication reported") {
				mb.group(c, l, code)
				return
			}
			// MySQL Shell's probe channel and the group's own channels are not a replica's.
			if m := opsReReplFrom.FindStringSubmatch(t); m != nil && !opsPSOwnChannel(m[1]) {
				ct := c.citeDB(l, "connected to source", fmt.Sprintf("%s follows %s", mb.name, opsShortHost(m[2])))
				mb.source, mb.srcCite = opsShortHost(m[2]), &ct
				delete(mb.errs, "I/O")
				return
			}
			if m := opsReReplSQL.FindStringSubmatch(t); m != nil && !opsPSOwnChannel(m[1]) {
				delete(mb.errs, "SQL")
				return
			}
			if m := opsReReplErr.FindStringSubmatch(t); m != nil && strings.Contains(t, "[ERROR]") && !opsPSOwnChannel(m[2]) {
				what := map[string]string{"I/O": "receiving", "SQL": "applying"}[m[1]]
				ct := c.citeDB(l, m[0], fmt.Sprintf("%s stopped %s changes", mb.name, what))
				if _, had := mb.errs[m[1]]; !had { // the first is the cause, the rest follow from it
					mb.errs[m[1]] = opsFact{Label: "Error while " + what, Value: truncate(k8sMaskLine(m[3]), 300), Tone: "bad", Cite: &ct}
				}
			}
		})
	}
	mb.settle(c, async, ready, readyAt)
	return mb
}

func opsPSOwnChannel(ch string) bool {
	return strings.HasPrefix(ch, "group_replication") || strings.HasPrefix(ch, "mysqlsh.")
}

// opsShortHost is a member's pod name out of its address: "ps-mysql-0.ps-mysql.default:3306".
func opsShortHost(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), ":")
	s, _, _ = strings.Cut(s, ".")
	return s
}

func (mb *opsPSMember) group(c *opsCase, l opsDBLine, code string) {
	t := l.text
	if m := opsReGRView.FindStringSubmatch(t); m != nil {
		mb.view = nil
		for _, a := range strings.Split(m[1], ",") {
			mb.view = append(mb.view, opsShortHost(a))
			mb.known[opsShortHost(a)] = true
		}
		sort.Strings(mb.view)
		ct := c.citeDB(l, "Group membership changed", fmt.Sprintf("%s sees a group of %s", mb.name, opsMany(len(mb.view), "member", "members")))
		mb.viewID, mb.viewAt, mb.viewCite = m[2], l.at, &ct
		return
	}
	if m := opsReGRPrimary.FindStringSubmatch(t); m != nil {
		ct := c.citeDB(l, m[0], fmt.Sprintf("%s names %s as the primary", mb.name, opsShortHost(m[1])))
		mb.says, mb.saysAt, mb.saysCite = opsShortHost(m[1]), l.at, &ct
	}
	if code == "MY-011510" {
		ct := c.citeDB(l, "working as primary", mb.name+" works as the primary")
		mb.says, mb.saysAt, mb.saysCite = mb.name, l.at, &ct
	}
	if code == "MY-011526" || code == "MY-011522" {
		ct := c.citeDB(l, "", mb.name+" holds transactions the group does not have")
		mb.refused = &ct
	}
	s := opsGRStates[code]
	if s == "" {
		return
	}
	if s == "ONLINE" {
		mb.crash, mb.refused, mb.ever = nil, nil, true
	}
	if s == "OFFLINE" || s == "ERROR" {
		mb.view = nil
	}
	// "Set read-only" and "left the group" follow from an error that was logged just before.
	if mb.state == "ERROR" && s == "OFFLINE" && l.at-mb.stateAt < 60000 {
		return
	}
	mb.state, mb.stateAt, mb.how = s, l.at, "its log"
	mb.cites = []opsCite{c.citeDB(l, code, mb.name+" "+opsGRSay[code])}
}

func (mb *opsPSMember) settle(c *opsCase, async bool, ready *opsCite, readyAt int64) {
	o := mb.pod.opsObj
	if mb.ct.Known && !mb.ct.Running || !mb.ct.Known && o.Str("status.phase") != "Running" {
		p, say := "status.containerStatuses[name=mysql].state", mb.name+"'s database container does not run"
		if !mb.ct.Known {
			p, say = "status.phase", mb.name+" has not started: "+opsPodWord(o)
		} else if mb.ct.Why != "" {
			say += ": " + mb.ct.Why
			if p += ".waiting.reason"; o.Str(p) == "" {
				p = "status.containerStatuses[name=mysql].state.terminated.reason"
			}
		}
		mb.state, mb.how, mb.stateAt, mb.view, mb.crash = "Down", "Kubernetes: the mysql container does not run", 0, nil, nil
		if !mb.ever && mb.ct.Restarts == 0 {
			mb.state = "Not started"
		}
		mb.cites = append([]opsCite{c.Cite(o, p, say)}, mb.cites...)
		return
	}
	if !async {
		if mb.crash != nil {
			mb.state, mb.how, mb.cites, mb.stateAt = "OFFLINE", "its log: a full cluster crash", []opsCite{*mb.crash}, mb.crash.At
			return
		}
		if mb.state == "" {
			mb.state, mb.how = "Not known", "its log does not say"
			if k8sPodReady(o.k3dRawItem) {
				// cmd/healthcheck: a member is ready when it is ONLINE in the group, or in a full crash,
				// which the log would show.
				mb.state, mb.how = "ONLINE", "inferred: the readiness check passes for a member that is ONLINE"
				mb.cites = []opsCite{c.Cite(o, "status.conditions[type=Ready].status", mb.name+" passes its readiness check")}
			}
		}
		return
	}
	switch {
	case len(mb.errs) > 0 && !mb.primary:
		mb.state, mb.how = "Replication stopped", "its log"
		for _, k := range []string{"SQL", "I/O"} {
			if f, ok := mb.errs[k]; ok {
				mb.cites, mb.stateAt = append(mb.cites, *f.Cite), f.Cite.At
			}
		}
	case mb.primary:
		mb.state, mb.how = "Primary", "the operator's label"
		mb.cites = []opsCite{c.Cite(o, "metadata.labels", mb.name+" carries the label of the primary")}
	case mb.source != "":
		mb.state, mb.how, mb.cites, mb.stateAt = "Replicating", "its log", []opsCite{*mb.srcCite}, mb.srcCite.At
	case mb.replicaOf == 1:
		mb.state, mb.how = "Replicating", "summary.txt"
		file := opsMySQLSummary(c, o)
		l, _ := opsSummaryLine(c, file, "Report On Port", "Replication")
		mb.cites = []opsCite{c.CiteLine(file, l, "Replication", mb.name+" is a replica")}
	case ready != nil:
		mb.state, mb.how, mb.cites, mb.stateAt = "Up", "its log; nothing says whom it follows", []opsCite{*ready}, readyAt
	default:
		mb.state, mb.how = "Not known", "neither its log nor its summary says"
	}
}

func (mb *opsPSMember) serves() bool {
	return mb.state == "ONLINE" || mb.state == "Primary" || mb.state == "Replicating" || mb.state == "Up"
}

func (mb *opsPSMember) tone() string {
	switch {
	case mb.serves():
		return "good"
	case mb.state == "RECOVERING":
		return "warn"
	case mb.state == "Not known", mb.state == "Not started":
		return "none"
	}
	return "bad"
}

func opsDBPS(c *opsCase, cl *opsCluster) *opsDBView {
	cr := opsCROf(c, cl, "PerconaServerMySQL")
	v := &opsDBView{Cluster: cl.ID, Engine: "ps", Title: "Percona Server for MySQL " + opsDBName(cl), Tone: "none"}
	kind, want, paused, orcWanted := "group-replication", 0, false, false
	if cr != nil {
		kind = firstNonEmpty(cr.Str("status.clusterType"), cr.Str("spec.mysql.clusterType"), kind)
		if n, ok := cr.Num("spec.mysql.size"); ok {
			want = int(n)
		}
		paused = cr.Str("spec.pause") == "true"
		orcWanted = cr.Str("spec.orchestrator.enabled") == "true"
	}
	async := kind == "async"
	var mbs []*opsPSMember
	proxy := ""
	for _, p := range opsDBPods(c, cl) {
		switch p.kind {
		case "mysql":
			mbs = append(mbs, opsPSRead(c, p, async))
		case "proxy":
			proxy = map[string]string{"haproxy": "HAProxy", "router": "MySQL Router"}[p.proxy]
		}
	}
	sort.SliceStable(mbs, func(i, j int) bool { return mbs[i].pod.ordinal < mbs[j].pod.ordinal })
	topo := opsFact{Label: "Topology", Value: "Group Replication", Hint: "Members agree on every commit and choose the primary themselves."}
	if async {
		topo.Value, topo.Hint = "asynchronous replication", "Replicas copy the primary after the fact. Orchestrator watches them and promotes one when the primary is lost."
	}
	if cr != nil {
		ct := c.Cite(cr, "spec.mysql.clusterType", "the cluster's type is "+kind)
		topo.Cite = &ct
	}
	v.Facts = append(v.Facts, topo)
	if len(mbs) == 0 {
		v.Lead = "The capture holds no database pod of this cluster."
		if paused {
			v.Lead = "The cluster is paused on purpose: spec.pause is true, so no member runs. Its data stays on the volumes."
		} else if want > 0 {
			v.Lead += fmt.Sprintf(" The custom resource asks for %d.", want)
			v.Tone = "bad"
		}
		return v
	}
	size := max(want, len(mbs))
	for _, mb := range mbs { // it was a member before, though its own log is gone
		if mb.state == "Not started" && slices.ContainsFunc(mbs, func(o *opsPSMember) bool { return o.known[mb.name] }) {
			mb.state, mb.ever = "Down", true
		}
	}

	// Who is the primary: what the members said last, and the operator's label.
	label, said := "", ""
	var saidAt int64
	var saidCite *opsCite
	for _, mb := range mbs {
		if mb.primary {
			label = mb.name
		}
		if mb.serves() && mb.says != "" && mb.saysAt >= saidAt {
			said, saidAt, saidCite = mb.says, mb.saysAt, mb.saysCite
		}
	}
	primary := label
	if !async && said != "" {
		primary = said
	}
	var up, down []*opsPSMember
	var newest *opsPSMember
	ever, crash := false, 0
	for _, mb := range mbs {
		if mb.serves() {
			up = append(up, mb)
			if mb.view != nil && (newest == nil || mb.viewAt > newest.viewAt) {
				newest = mb
			}
		} else {
			down = append(down, mb)
		}
		if mb.crash != nil {
			crash++
		}
		ever = ever || mb.ever
		v.Members = append(v.Members, mb.member(c, primary, async))
	}
	up1 := func(name string) bool {
		return slices.ContainsFunc(up, func(mb *opsPSMember) bool { return mb.name == name })
	}

	switch {
	case len(up) == size && up1(primary):
		v.Tone = "good"
		v.Lead = fmt.Sprintf("All %s are online in the group; %s is the primary.", opsMany(size, "member", "members"), primary)
		if size == 1 {
			v.Lead = primary + " is the primary and the only member. There is no second copy of the data in this cluster."
		} else if async {
			v.Lead = fmt.Sprintf("%s is the primary and %s from it.", primary, map[bool]string{true: "its replica copies", false: fmt.Sprintf("its %d replicas copy", size-1)}[size == 2])
		}
	case len(up) > 0:
		v.Tone = "warn"
		var s []string
		for _, mb := range down {
			s = append(s, opsStateClause(mb.name, mb.state))
		}
		v.Lead = fmt.Sprintf("%d of %d members %s.", len(up), size, map[bool]string{true: "serve", false: "are online in the group"}[async])
		if len(s) > 0 {
			v.Lead += " " + joinAnd(s) + "."
		} else if len(mbs) < size {
			v.Lead += fmt.Sprintf(" The capture holds only %s.", opsMany(len(mbs), "pod", "pods"))
		}
		switch {
		case up1(primary):
			v.Lead += " " + primary + " is the primary."
		case primary != "":
			v.Lead += " " + primary + " was the primary and does not serve."
			v.Tone = "bad"
		default:
			v.Lead += " Nothing says who the primary is."
		}
		if !async && len(up) == 2 && size > 2 {
			v.Lead += " If one of the two is lost, the other has no majority and refuses writes."
		}
	case crash > 0:
		v.Tone = "bad"
		v.Lead = fmt.Sprintf("Full cluster crash: %s found no group to join and %s read-only.", opsMany(crash, "member", "members"), plural(crash, "is", "are"))
	case !ever:
		v.Tone = "warn"
		v.Lead = "No member has started yet: the cluster is still being created."
	default:
		v.Tone = "bad"
		v.Lead = "No member serves."
	}
	if paused {
		v.Note = "spec.pause is true: the operator is stopping this cluster on purpose."
	}
	if proxy != "" && up1(primary) {
		v.Lead += fmt.Sprintf(" Clients reach it through %s.", proxy)
	}

	if newest != nil && !async {
		g := opsDBGroup{Name: "Group", Kind: "group", Tone: "good", Text: fmt.Sprintf("%s: %s.", opsMany(len(newest.view), "member", "members"), joinAnd(newest.view))}
		if len(newest.view) < size {
			g.Tone = "warn"
			g.Text += fmt.Sprintf(" The cluster should have %d.", size)
		}
		v.Groups = append(v.Groups, g)
		v.Facts = append(v.Facts, opsFact{Label: "Group's view", Value: opsMany(len(newest.view), "member", "members"), Tone: g.Tone, Hint: "view " + newest.viewID + ", as " + newest.name + " logged it", Cite: newest.viewCite})
	}
	if primary != "" {
		f := opsFact{Label: "Primary", Value: primary}
		if !async && saidCite != nil {
			f.Cite, f.Hint = saidCite, "as the group says"
		} else if o := c.Obj("Pod", cl.NS, primary); o != nil {
			ct := c.Cite(o, "metadata.labels", primary+" carries the operator's label of the primary")
			f.Cite, f.Hint = &ct, "the operator's label mysql.percona.com/primary"
		}
		if !async && said != "" && label != "" && said != label {
			f.Tone, f.Hint = "warn", fmt.Sprintf("The group says %s, the operator's label is still on %s: writes through the operator's Service go to %s until the label moves.", said, label, label)
		} else if !async && said != "" && label == "" {
			f.Tone, f.Hint = "warn", "The group has a primary, but no pod carries the operator's label, so its Service for writes leads nowhere."
		}
		v.Facts = append(v.Facts, f)
	}
	for _, mb := range mbs {
		if mb.refused != nil {
			v.Facts = append(v.Facts, opsFact{Label: "Different history", Value: mb.name + " holds transactions the group does not have", Tone: "bad", Hint: "The group refuses it. Save those transactions if they matter, then give it a fresh copy.", Cite: mb.refused})
		}
	}
	v.Facts = append(v.Facts, opsPSLag(c, cl, cr, mbs, async, primary)...)
	opsPSOrchestrator(c, cl, cr, v, async, orcWanted)
	if ct := opsPSCondition(c, cr, "InnoDBClusterBootstrapped"); ct != nil && !async {
		v.Facts = append(v.Facts, opsFact{Label: "InnoDB Cluster", Value: orDefault(cr.Str("status.conditions[type=InnoDBClusterBootstrapped].message"), "bootstrapped"), Cite: ct})
	}
	if !paused {
		v.Recover = opsPSRecover(c, cl, cr, mbs, len(up) == 0 && ever && !slices.ContainsFunc(mbs, func(m *opsPSMember) bool { return m.state == "RECOVERING" }), size, async, len(up))
	}
	v.Links = append(v.Links, opsFact{Label: "Crash recovery, in the operator's documentation", Value: opsPSDoc})
	return v
}

// opsPSCondition cites a condition of the resource that is True.
func opsPSCondition(c *opsCase, cr *opsObj, typ string) *opsCite {
	p := "status.conditions[type=" + typ + "]."
	if cr == nil || cr.Str(p+"status") != "True" {
		return nil
	}
	ct := c.Cite(cr, p+"type", typ+": "+k8sMaskText(orDefault(cr.Str(p+"message"), "true")))
	ct.At = opsMS(cr.Str(p + "lastTransitionTime"))
	return &ct
}

func (mb *opsPSMember) member(c *opsCase, primary string, async bool) opsMember {
	m := opsMember{Obj: mb.pod.Ref(), Name: mb.name, Role: "replica", State: mb.state, Tone: mb.tone(), Pod: opsPodWord(mb.pod.opsObj), Version: mb.version, How: mb.how,
		Cites: append([]opsCite{}, mb.cites...), At: mb.stateAt}
	if primary == "" {
		m.Role = "member"
	} else if mb.name == primary {
		m.Role = "primary"
	}
	if mb.gtid != "" {
		m.Pos = mb.gtid
	}
	if len(mb.view) > 0 {
		m.Cells = append(m.Cells, opsFact{Label: "Sees", Value: "a group of " + opsMany(len(mb.view), "member", "members"), Cite: mb.viewCite})
	}
	if async && mb.source != "" && mb.name != primary {
		m.Cells = append(m.Cells, opsFact{Label: "Follows", Value: mb.source, Cite: mb.srcCite})
	}
	for _, k := range []string{"SQL", "I/O"} {
		if f, ok := mb.errs[k]; ok {
			m.Cells = append(m.Cells, f)
		}
	}
	return m
}

var opsReLagEach = regexp.MustCompile(`([\w.-]+) \((\d+)s\)`)

// opsPSLag is what the capture says about the replicas' lag, or that it says nothing.
func opsPSLag(c *opsCase, cl *opsCluster, cr *opsObj, mbs []*opsPSMember, async bool, primary string) []opsFact {
	if len(mbs) < 2 {
		return nil
	}
	if cr != nil && async {
		p := "status.conditions[type=ReplicationLagging]."
		if s := cr.Str(p + "status"); s != "" {
			ct := c.Cite(cr, p+"message", "the operator asked Orchestrator for the replicas' lag")
			f := opsFact{Label: "Replicas' lag", Value: "no replica lags behind the primary", Tone: "good", Hint: "as Orchestrator told the operator", Cite: &ct}
			if s == "True" {
				f.Tone, f.Value = "warn", k8sMaskText(cr.Str(p+"message"))
				if all := opsReLagEach.FindAllStringSubmatch(f.Value, -1); len(all) > 0 {
					var l []string
					for _, m := range all {
						l = append(l, m[1]+" is "+m[2]+" seconds behind")
					}
					f.Value = joinAnd(l)
				}
			}
			return []opsFact{f}
		}
	}
	replica := ""
	for _, mb := range mbs {
		if mb.name != primary {
			replica = mb.name
			break
		}
	}
	q := `SHOW REPLICA STATUS\G`
	if !async {
		q = "SELECT * FROM performance_schema.replication_group_member_stats"
	}
	return []opsFact{{Label: "Replicas' lag", Value: "not in the capture", Tone: "none", Hint: fmt.Sprintf("Ask a replica: kubectl -n %s exec -it %s -c mysql -- mysql -uroot -p -e '%s'", cl.NS, replica, q)}}
}

// opsPSOrchestrator adds what Orchestrator's pods and logs say.
func opsPSOrchestrator(c *opsCase, cl *opsCluster, cr *opsObj, v *opsDBView, async, wanted bool) {
	var pods []*opsObj
	for _, o := range c.Kind("Pod") {
		l := o.Metadata.Labels
		if o.Metadata.Namespace == cl.NS && l[compLabel] == "orchestrator" && (cl.Obj == nil || l[instLabel] == cl.Obj.Name) {
			pods = append(pods, o)
		}
	}
	if len(pods) == 0 {
		if async {
			f := opsFact{Label: "Orchestrator", Value: "not deployed", Tone: "warn", Hint: "Nothing promotes a replica when the primary is lost."}
			if wanted {
				f.Value, f.Tone, f.Hint = "wanted, and no pod of it is in the capture", "bad", "spec.orchestrator.enabled is true."
			}
			if cr != nil {
				ct := c.Cite(cr, "spec.orchestrator.enabled", "whether Orchestrator is wanted")
				f.Cite = &ct
			}
			v.Facts = append(v.Facts, f)
		}
		return
	}
	ready := 0
	for _, o := range pods {
		if k8sPodReady(o.k3dRawItem) {
			ready++
		}
	}
	f := opsFact{Label: "Orchestrator", Value: fmt.Sprintf("%d of %d ready", ready, len(pods)), Tone: "good", Hint: "It watches the replicas and promotes one when the primary is lost."}
	if ready*2 <= len(pods) {
		f.Tone, f.Hint = "bad", "Without a majority of its pods it promotes nobody."
	} else if ready < len(pods) {
		f.Tone = "warn"
	}
	ct := c.Cite(pods[0], "metadata.labels", "a pod of Orchestrator")
	f.Cite = &ct
	v.Facts = append(v.Facts, f)

	type seen struct {
		at   int64
		fact opsFact
	}
	var fail, promoted, leader *seen
	for _, o := range pods {
		_, file := opsMyLogs(c, o, "orchestrator")
		if file == "" {
			file = o.Metadata.Namespace + "/" + o.Metadata.Name + "/orc.log"
		}
		opsDBScan(c, file, []string{"Dead", "Unreachable", "romoted", "raft leader is"}, func(l opsDBLine) {
			at := l.at
			if at == 0 {
				at = opsOrcStamp(l.text)
				l.at = at
			}
			if m := opsReOrcLeader.FindStringSubmatch(l.text); m != nil {
				if leader == nil || at >= leader.at {
					ct := c.citeDB(l, m[0], "Orchestrator's leader")
					leader = &seen{at, opsFact{Label: "Orchestrator's leader", Value: opsShortHost(m[1]), Cite: &ct}}
				}
				return
			}
			if m := opsReOrcGood.FindStringSubmatch(l.text); m != nil {
				if promoted == nil || at >= promoted.at {
					ct := c.citeDB(l, m[0], "Orchestrator promoted a replica")
					promoted = &seen{at, opsFact{Label: "Last promotion", Value: opsShortHost(m[1]), Hint: "by Orchestrator", Cite: &ct}}
				}
				return
			}
			if m := opsReOrcFailure.FindStringSubmatch(l.text); m != nil && !strings.Contains(l.text, "Config") {
				if fail == nil || at >= fail.at {
					ct := c.citeDB(l, m[1], "Orchestrator saw "+m[1])
					fail = &seen{at, opsFact{Label: "Orchestrator's last alarm", Value: m[1], Tone: "warn", Hint: "Orchestrator's own name for what it saw", Cite: &ct}}
				}
			}
		})
	}
	for _, s := range []*seen{leader, fail, promoted} {
		if s != nil {
			v.Facts = append(v.Facts, s.fact)
		}
	}
	if cr != nil {
		for _, e := range c.Events(cr) {
			if e.Reason == "AsyncReplicationNotReady" && strings.TrimSpace(e.Message) != "" {
				ct := c.CiteEvent(e, "the operator could not call the replication ready")
				f := opsFact{Label: "Replication, as the operator saw it", Value: truncate(e.Message, 300), Tone: "warn", Cite: &ct}
				if v.Tone == "good" { // it has passed since
					f.Tone, f.Hint = "none", "It has passed: every member serves now."
				}
				v.Facts = append(v.Facts, f)
				break
			}
		}
	}
}

// opsOrcStamp reads the time Orchestrator writes: "2026-12-23 14:30:52 INFO …".
func opsOrcStamp(s string) int64 {
	if len(s) < 19 || s[4] != '-' || s[10] != ' ' {
		return 0
	}
	return opsMS(s[:10] + "T" + s[11:19] + "Z")
}

// opsPSPick finds the member whose transactions contain everyone else's.
func opsPSPick(mbs []*opsPSMember) (from *opsPSMember, why string) {
	var have []*opsPSMember
	var without []string
	for _, mb := range mbs {
		if mb.gtid != "" {
			have = append(have, mb)
		} else {
			without = append(without, mb.name)
		}
	}
	if len(have) == 0 {
		return nil, "The capture does not hold the members' transactions (GTID sets). Compare them first: the member with the most has the newest data."
	}
	missing := func(a, b string) (n int64) { // in b and not in a
		sa := dexGTIDs(a)
		for id, r := range dexGTIDs(b) {
			n += dexGTIDCount(r, sa[id])
		}
		return n
	}
	for _, mb := range have {
		all := true
		most := int64(0)
		for _, o := range have {
			if missing(mb.gtid, o.gtid) > 0 {
				all = false
			}
			most = max(most, missing(o.gtid, mb.gtid))
		}
		if !all {
			continue
		}
		why = mb.name + " has every transaction the others have"
		if most > 0 {
			why += fmt.Sprintf(", and up to %d more", most)
		}
		why += "."
		if len(without) > 0 {
			why += fmt.Sprintf(" The capture does not hold the transactions of %s: check %s first.", joinAnd(without), plural(len(without), "it", "them"))
		}
		return mb, why
	}
	return nil, "Each member has transactions another one lacks, so whichever starts, some are lost. Compare the GTID sets and decide by hand."
}

func opsPSRecover(c *opsCase, cl *opsCluster, cr *opsObj, mbs []*opsPSMember, needed bool, size int, async bool, up int) *opsRecovery {
	if !needed && up == 0 {
		return nil
	}
	ns, name := cl.NS, ""
	if cr != nil {
		name = cr.Metadata.Name
	} else if cl.Obj != nil {
		name = cl.Obj.Name
	}
	k := "kubectl -n " + ns + " "
	r := &opsRecovery{Needed: needed}
	step := func(title, text, cmd string) {
		r.Steps = append(r.Steps, opsNext{Title: title, Text: text, Cmd: cmd, Doc: opsPSDoc})
	}
	var pods, notReady []string
	for _, mb := range mbs {
		pods = append(pods, mb.name)
		if !k8sPodReady(mb.pod.it) {
			notReady = append(notReady, mb.name+" ("+opsPodWord(mb.pod.opsObj)+")")
		}
	}
	if len(mbs) < size {
		notReady = append(notReady, opsMany(size-len(mbs), "pod", "pods")+" missing")
	}
	loop := opsShellNames(pods)
	list := k + "get pods -l app.kubernetes.io/component=database,app.kubernetes.io/instance=" + name
	watch := func() {
		if name != "" {
			step("Wait until the resource says ready", "", k+"get ps "+name+" -w")
		}
	}
	if async {
		r.Why = "Orchestrator puts the topology together again when every member runs. There is nothing to start by hand."
		if !needed {
			r.Why = "Nothing has to be started by hand. If all members stop at once, Orchestrator puts the topology together again when they run."
		}
		step("Get every member's pod to run", firstNonEmpty(opsPSNotReady(notReady), "They all run now."), list)
		step("See what Orchestrator does", "It waits for the members and chooses the primary.", k+"logs -l app.kubernetes.io/component=orchestrator,app.kubernetes.io/instance="+name+" --tail=100")
		watch()
		return r
	}
	auto := cr != nil && cr.Str("spec.mysql.autoRecovery") == "true"
	from, why := opsPSPick(mbs)
	pick := pods[0]
	if needed {
		r.Why = why
		if from != nil {
			r.From, pick = from.name, from.name
		}
	} else {
		r.Why = fmt.Sprintf("Nothing has to be started by hand: %s. If all of them stop at once, start from the one with the most transactions at that time.", opsMany(up, "member serves", "members serve"))
		if auto {
			r.Why += " The operator does this by itself when all pods are ready again (spec.mysql.autoRecovery)."
		} else {
			r.Why += " It will not happen by itself: spec.mysql.autoRecovery is not true."
		}
	}
	if needed && len(notReady) > 0 {
		step("Get every member's pod to be ready", opsPSNotReady(notReady)+" In a full crash the pods come up read-only and count as ready; the recovery starts only then.", list)
	}
	if needed && auto {
		step("Let the operator do it", "spec.mysql.autoRecovery is true: once all pods are ready the operator starts the group again by itself. Go on by hand only if that fails.",
			k+"get ps "+name+" -o jsonpath='{.status.conditions}'")
	} else if needed && cr != nil {
		step("Or let the operator do it", "spec.mysql.autoRecovery is not true, so nothing happens by itself. Turn it on, or go on by hand.",
			k+"patch ps "+name+" --type=merge -p '{\"spec\":{\"mysql\":{\"autoRecovery\":true}}}'")
	}
	step("Compare the members' transactions", "After a full crash each member keeps its GTID set in this file. The one with the most has the newest data.",
		"for p in "+loop+"; do echo \"== $p\"; "+k+"exec $p -c mysql -- cat /var/lib/mysql/full-cluster-crash; done")
	secret := name + "-secrets"
	if cr != nil {
		secret = firstNonEmpty(cr.Str("spec.secretsName"), secret)
	}
	step("Open MySQL Shell on "+pick, "It asks for root's password, which is the key root of the Secret "+secret+".", k+"exec -it "+pick+" -c mysql -- mysqlsh --js -u root -p")
	step("Start the group again", "In MySQL Shell. If it refuses, leave it and try from another member.", "dba.rebootClusterFromCompleteOutage()")
	step("Check the members", "Still in MySQL Shell: every member should be ONLINE.", "dba.getCluster().status()")
	step("Remove the crash marker from every pod", "Only after the group runs. While the file is there a member starts read-only and waits.",
		"for p in "+loop+"; do "+k+"exec $p -c mysql -- rm -f /var/lib/mysql/full-cluster-crash; done")
	watch()
	return r
}

func opsPSNotReady(l []string) string {
	if len(l) == 0 {
		return ""
	}
	return "Not ready: " + joinAnd(l) + ". Fix what keeps them down first."
}
