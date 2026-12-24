package main

// logsummary_reproduce.go — Generate: an incident turned into what was done, and into the
// steps that would make the same lines appear again.
//
// Deterministic: the same incident gives the same plan, because every action is
// read from a step by a fixed rule. An action names the steps it was read from, so the plan
// is as checkable as the incident. What the logs do not say (the unit name, how long a hold
// lasted, which node the lab calls pxc-1) is listed as an assumption, never filled in silently.

import (
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strings"
)

type lsAction struct {
	At     float64  `json:"at"`   // seconds after the first action
	AtTS   float64  `json:"atTs"` // when it happened in the original
	Node   string   `json:"node"`
	Do     string   `json:"do"` // kill | start | stop | restart | freeze | stopapplier | ftwrl | partition | dupkey
	Hold   float64  `json:"hold,omitempty"`
	Cmd    string   `json:"cmd"`
	Undo   string   `json:"undo,omitempty"` // the command that ends it, after the hold
	Why    string   `json:"why"`
	Expect []string `json:"expect,omitempty"`
	Steps  []int    `json:"steps,omitempty"` // event numbers it was read from
}

type lsRepro struct {
	Incident    string            `json:"incident"`
	Title       string            `json:"title"`
	Engine      string            `json:"engine"`
	Kind        string            `json:"kind"`    // DBCanvas compose kind
	Version     string            `json:"version"` // as the logs print it
	Nodes       []string          `json:"nodes"`   // the original names, in order
	LabNodes    []string          `json:"labNodes"`
	Actions     []lsAction        `json:"actions"`
	Assumptions []string          `json:"assumptions"`
	Up          string            `json:"up"`                // the dbcanvas command that builds the lab
	UpNode      string            `json:"upNode"`            // its --node entry
	LabMap      map[string]string `json:"labMap"`            // original name → lab name
	PerfSim     string            `json:"perfsim,omitempty"` // a scenario, when every action maps to a fault
	Runbook     string            `json:"runbook"`           // Markdown, for the reader's own servers
	Checklist   []string          `json:"checklist"`         // one line per action, for the Scratchboard
	Manual      []string          `json:"manual,omitempty"`  // actions no sim fault covers
}

var (
	lsVerMySQL  = regexp.MustCompile(`\(mysqld ([0-9][^)\s]*)\)`)
	lsVerPG     = regexp.MustCompile(`PostgreSQL ([0-9]+(?:\.[0-9]+)?)`)
	lsVerValkey = regexp.MustCompile(`(?:Valkey|Redis) version=([0-9.]+)`)
	lsVerMongo  = regexp.MustCompile(`buildInfo":\{"version":"([0-9.]+)"`)
)

// lsSourceVersion is the first server version a log prints.
func lsSourceVersion(data string) string {
	for _, re := range []*regexp.Regexp{lsVerMySQL, lsVerPG, lsVerValkey, lsVerMongo} {
		if v := re.FindStringSubmatch(data); v != nil {
			return v[1]
		}
	}
	return ""
}

// lsProc is each engine's process, unit and the commands that act on it.
func lsProc(engine string) (proc, unit string) {
	switch engine {
	case pktEnginePostgres:
		return "postgres", "postgresql"
	case pktEngineMongoDB:
		return "mongod", "mongod"
	case pktEngineValkey:
		return "valkey-server", "valkey"
	}
	return "mysqld", "mysqld"
}

func lsReproduce(b *lsBundle, inc lsIncident) lsRepro {
	r := lsRepro{Incident: inc.ID, Title: inc.Title}
	ev := map[int]*lsEvent{}
	for i := range b.Events {
		ev[b.Events[i].No] = &b.Events[i]
	}
	// The topology: the bundle's sources of the incident's engine.
	flav := ""
	for _, s := range b.Sources {
		if len(inc.Sources) > 0 && s.Idx == inc.Sources[0] {
			r.Engine, flav = s.Engine, s.Flavour
		}
	}
	for _, s := range b.Sources {
		if s.Engine == r.Engine && s.Status == "" {
			r.Nodes = append(r.Nodes, lsNode(b, s.Idx))
		}
	}
	percona := false
	for _, s := range b.Sources {
		if s.Engine == r.Engine && s.Version != "" && r.Version == "" {
			r.Version = s.Version
		}
	}
	for _, e := range b.Events {
		m := e.Message + " " + e.Detail
		if r.Version == "" {
			for _, re := range []*regexp.Regexp{lsVerMySQL, lsVerPG, lsVerValkey, lsVerMongo} {
				if v := re.FindStringSubmatch(m); v != nil {
					r.Version = v[1]
				}
			}
		}
		if strings.Contains(m, "Percona") {
			percona = true
		}
	}
	r.Kind = lsComposeKind(r.Engine, flav, percona)
	// Names that are already a DBCanvas kind's own (pg-stream-pgdg-2, mdb-rs-1) say which build
	// of the kind it was: PGDG's PostgreSQL or MongoDB Community, not Percona's.
	if k := lsKindFromNames(r.Nodes); k != "" && strings.HasPrefix(k, strings.SplitN(r.Kind, "-", 2)[0]) {
		r.Kind = k
	}
	n := len(r.Nodes)
	series := r.Version
	if p := strings.SplitN(series, ".", 3); len(p) >= 2 {
		series = p[0] + "." + p[1]
	}
	lab := map[string]string{}
	// Names already in the kind's own pattern (ps-repl-3) are kept, and the lab is sized to
	// the highest number: an upload of two replicas' logs still names a three-member
	// topology, and renumbering them sent the plan to the wrong node.
	keep := regexp.MustCompile(`^` + regexp.QuoteMeta(r.Kind) + `-(\d+)$`)
	maxN, all := 0, true
	for _, name := range r.Nodes {
		m := keep.FindStringSubmatch(name)
		if m == nil {
			all = false
			break
		}
		if k := atoiDef(m[1], 0); k > maxN {
			maxN = k
		}
	}
	if all && maxN > 0 {
		for _, name := range r.Nodes {
			lab[name] = name
		}
		for i := 1; i <= maxN; i++ {
			r.LabNodes = append(r.LabNodes, fmt.Sprintf("%s-%d", r.Kind, i))
		}
		if maxN > n {
			r.Assumptions = append(r.Assumptions, fmt.Sprintf("The logs are from %d of the %d members their names imply; the lab has all %d.", n, maxN, maxN))
			n = maxN
		}
	} else {
		for i, name := range r.Nodes {
			l := fmt.Sprintf("%s-%d", r.Kind, i+1)
			if n == 1 {
				l = r.Kind + "-01"
			}
			lab[name] = l
			r.LabNodes = append(r.LabNodes, l)
		}
	}
	spec := r.Kind
	if n > 1 && lsKindIsCluster(r.Kind) {
		spec += fmt.Sprintf(":%d", n)
	}
	if series != "" {
		spec += ",version=" + series
	}
	r.UpNode, r.LabMap = spec, lab
	r.Up = fmt.Sprintf("dbcanvas up repro-%s --node '%s' --ttl 4h --wait", inc.ID, spec)
	r.Assumptions = append(r.Assumptions,
		fmt.Sprintf("The lab is %s with %d member(s), version %s, read from the logs; settings the logs do not print are DBCanvas's defaults.", r.Kind, n, lsOr(r.Version, "unknown (the logs do not print it)")))
	if !(all && maxN > 0) {
		r.Assumptions = append(r.Assumptions, "Lab nodes are named after the kind ("+strings.Join(r.LabNodes, ", ")+"), in the order of the original names ("+strings.Join(r.Nodes, ", ")+").")
	}

	proc, unit := lsProc(r.Engine)
	if flav == lsFlavourGalera {
		unit = "mysql" // PXC's unit; the first member of a new cluster runs as mysql@bootstrap
	}
	if flav == lsFlavourPatroni {
		unit = "patroni" // Patroni runs PostgreSQL; starting postgresql by hand would fight it
	}
	var acts []lsAction
	add := func(a lsAction) { acts = append(acts, a) }
	steps := inc.Steps
	probed := map[int]bool{}
	for _, e := range lsProbeShutdowns(b) {
		probed[e.No] = true
	}
	for i, st := range steps {
		node := lsNode(b, st.Src)
		e := ev[st.Ev]
		switch {
		case st.Kind == "absent" && st.Label == lsLabelEndedSilently:
			a := lsAction{AtTS: st.TS, Node: node, Do: "kill", Cmd: fmt.Sprintf("kill -9 $(pidof %s)", proc),
				Why: "The log has no shutdown record before the restart: the process was killed (SIGKILL is the reproducible form; an OOM kill or a power cut writes the same).", Steps: []int{st.Ev}}
			// The restart that follows, and how long after.
			for _, nx := range steps[i+1:] {
				if nx.Src == st.Src && lsIsStart(nx.Label) {
					a.Hold = nx.TS - st.TS
					a.Undo = "systemctl start " + unit
					a.Steps = append(a.Steps, nx.Ev)
					break
				}
			}
			if a.Undo != "" && a.Hold < 1 {
				// Nothing bounds the kill but the restart itself: how long it was down is
				// not in the log.
				a.Hold = 10
				r.Assumptions = append(r.Assumptions, fmt.Sprintf("How long %s was down before it was started again is not in the logs: 10 s is assumed.", node))
			}
			bound := "before its restart"
			if strings.HasPrefix(st.Text, "Ended before") {
				bound = strings.SplitN(st.Text, ";", 2)[0]
			} else if e != nil {
				last := 0.0
				for _, o := range b.Events {
					if o.Src == e.Src && o.TS < e.TS-lsPreamble && o.TS > last {
						last = o.TS
					}
				}
				if last > 0 {
					bound = fmt.Sprintf("between its last record at %s and its restart at %s", lsClock(last), lsClock(e.TS))
				}
			}
			r.Assumptions = append(r.Assumptions, fmt.Sprintf("When %s was killed is not recorded, only bounded: %s. The plan kills it at the later bound.", node, bound))
			add(a)
		case e != nil && e.hang:
			// InnoDB ended a hung server: a signal would write the same end and none of the
			// hang, and what held the waits up is not in the log.
			if st.Label == lsLabelHangEnd {
				r.Assumptions = append(r.Assumptions, "InnoDB ended "+node+" because its threads hung, and the log does not say on what: the plan has no action for it. A disk that stops answering for longer than the limit gives the same records.")
			}
		case e != nil && strings.HasPrefix(st.Label, "Server crashed — signal "):
			a := lsAction{AtTS: st.TS, Node: node, Do: "kill", Steps: []int{st.Ev},
				Cmd: fmt.Sprintf("kill -9 $(pidof %s)", proc),
				Why: "The log records a crash (" + strings.TrimPrefix(st.Label, "Server crashed — ") + ") before the restart. SIGKILL ends the process as abruptly and the others see the same; it writes no crash block, and what raised the signal is not in the plan."}
			for _, nx := range steps[i+1:] {
				if nx.Src == st.Src && lsIsStart(nx.Label) {
					a.Hold, a.Undo = nx.TS-st.TS, "systemctl start "+unit
					a.Steps = append(a.Steps, nx.Ev)
					break
				}
			}
			add(a)
		case st.Kind == "absent" && st.Label == "Shutdown did not finish":
			add(lsAction{AtTS: st.TS, Node: node, Do: "kill", Cmd: fmt.Sprintf("kill -9 $(pidof %s)", proc),
				Why: "A stop was asked for and never finished: killed while stopping.", Steps: []int{st.Ev}})
		case st.Label == "Shutdown requested" && (probed[st.Ev] || lsHasActionNear(acts, node, st.TS, 2)):
			// The liveness probe's kill is the partition's consequence, not a step to take;
			// a second record of the same request is the same stop.
			continue
		case st.Label == "Shutdown requested":
			a := lsAction{AtTS: st.TS, Node: node, Do: "stop", Cmd: "systemctl stop " + unit,
				Why: lsOr(st.Text, "A stop was requested."), Steps: []int{st.Ev}}
			for _, nx := range steps[i+1:] {
				if nx.Src == st.Src && lsIsStart(nx.Label) && nx.TS-st.TS < 300 {
					a.Do, a.Cmd, a.Hold = "restart", "systemctl restart "+unit, nx.TS-st.TS
					break
				}
			}
			add(a)
		case (st.Label == lsLabelSDKill || st.Label == "systemd: the server was KILLED (SIGKILL)") && !lsHasAction(acts, node, "kill"):
			// The journal, folded into the server's own log, recorded the kill itself.
			a := lsAction{AtTS: st.TS, Node: node, Do: "kill", Cmd: fmt.Sprintf("kill -9 $(pidof %s)", proc), Steps: []int{st.Ev},
				Why: "systemd recorded the process ending on SIGKILL that it did not send as part of a stop."}
			for _, o := range b.Events {
				if o.Src == st.Src && o.TS > st.TS && lsIsStart(o.Label) {
					a.Undo, a.Hold = "systemctl start "+unit, o.TS-st.TS
					a.Steps = append(a.Steps, o.No)
					break
				}
			}
			add(a)
		case (st.Label == "Previous shutdown was not clean" || st.Label == "Restarted after an unclean stop") && !lsHasAction(acts, node, "kill"):
			// A restart that found the previous run unclean, with no silent end read for it
			// (MongoDB and PostgreSQL write no record that their process was killed): the
			// kill is bounded by the peers losing it, when they say so, and by this start.
			start := st.TS
			for _, o := range steps {
				if o.Src == st.Src && lsIsStart(o.Label) && o.TS <= st.TS && st.TS-o.TS < 30 {
					start = o.TS
				}
			}
			at, by := start, ""
			for _, o := range steps {
				if o.TS < at && o.Src != st.Src && (o.Label == "Peer "+node+" went DOWN" || strings.Contains(o.Text, node) && (strings.Contains(o.Label, "went DOWN") || o.Label == "Peer declared inactive")) {
					at, by = o.TS, lsNode(b, o.Src)
				}
			}
			a := lsAction{AtTS: at, Node: node, Do: "kill", Cmd: fmt.Sprintf("kill -9 $(pidof %s)", proc),
				Undo: "systemctl start " + unit, Hold: start - at, Steps: []int{st.Ev},
				Why: "It started again and found its previous run unclean, with no shutdown record before: the process was killed (SIGKILL is the reproducible form; an OOM kill or a power cut writes the same)."}
			if by != "" {
				r.Assumptions = append(r.Assumptions, fmt.Sprintf("%s was killed when %s first saw it go down (%s); it may have died a few seconds before that.", node, by, lsClock(at)))
			} else {
				r.Assumptions = append(r.Assumptions, fmt.Sprintf("When %s was killed is not recorded; the plan kills it just before its restart.", node))
			}
			if a.Hold < 1 {
				a.Hold = 10
				r.Assumptions = append(r.Assumptions, fmt.Sprintf("How long %s was down is not in the logs: 10 s is assumed.", node))
			}
			add(a)
		case (st.Label == "Lost the primary component" || st.Label == "New component, not primary") && !lsHasAction(acts, node, "partition") && !lsHasAction(acts, node, "kill") && !lsHasAction(acts, node, "stop"):
			// On the minority side with no stop or kill of its own: cut off by the network.
			const suspect = 5.0 // evs.suspect_timeout's default
			a := lsAction{AtTS: st.TS - suspect, Node: node, Do: "partition",
				Cmd:  "tc qdisc add dev eth0 root netem loss 100%",
				Undo: "tc qdisc del dev eth0 root",
				Why:  "It lost the primary component without stopping or being killed, and came back on its own: it was cut off from the others (a network partition).", Steps: []int{st.Ev}}
			end := inc.To
			for _, o := range steps {
				if o.Src == st.Src && o.TS > st.TS && (o.Label == "Synced and serving" || o.Label == "Member synced with group") {
					end = o.TS
					a.Steps = append(a.Steps, o.Ev)
					break
				}
			}
			a.Hold = end - a.AtTS
			r.Assumptions = append(r.Assumptions, fmt.Sprintf("The cut is assumed to begin %.0f s before %s logged the non-primary view (evs.suspect_timeout) and to last until it synced again; a cut of the cluster ports alone writes the same records.", suspect, node))
			add(a)
		case st.Label == "Replication was stopped":
			add(lsAction{AtTS: st.TS, Node: node, Do: "stopapplier", Hold: 60,
				Cmd: `mysql -e "STOP REPLICA SQL_THREAD"`, Undo: `mysql -e "START REPLICA SQL_THREAD"`,
				Why: "STOP REPLICA is logged as error code 0 on the SQL thread.", Steps: []int{st.Ev}})
			r.Assumptions = append(r.Assumptions, "How long the applier stayed stopped is not in the log (START REPLICA writes nothing): 60 s is assumed.")
		case st.Label == "Replication stopped applying an event":
			tbl := "db.t"
			if e != nil {
				if m := lsReplTable.FindStringSubmatch(e.Message + " " + e.Detail); m != nil {
					tbl = m[1]
				}
			}
			add(lsAction{AtTS: st.TS, Node: node, Do: "dupkey",
				Cmd: fmt.Sprintf(`mysql -e "SET SESSION sql_log_bin=0; INSERT INTO %s (id) VALUES (1)"   # then insert id 1 on the source`, tbl),
				Why: "A duplicate key on the replica: a row written on the replica alone, then the same key written on the source.", Steps: []int{st.Ev}})
		case st.Label == "Member desynced itself" && e != nil:
			who := node
			if m := regexp.MustCompile(`\(([^)]+)\) desyncs itself`).FindStringSubmatch(e.Message); m != nil {
				who = m[1]
			}
			if lsHasAction(acts, who, "ftwrl") {
				continue
			}
			hold := inc.To - inc.From
			add(lsAction{AtTS: st.TS, Node: who, Do: "ftwrl", Hold: hold,
				Cmd: fmt.Sprintf(`mysql -e "FLUSH TABLES WITH READ LOCK; SELECT SLEEP(%.0f)"`, hold),
				Why: "A member desyncing itself for a while is what FLUSH TABLES WITH READ LOCK (a backup) does.", Steps: []int{st.Ev}})
		case st.Label == "Demoting — trying to keep a partial resync possible" || (st.Label == "A replica disconnected" && lsFindingIn(inc, "vk-failover")):
			if lsHasAction(acts, node, "freeze") {
				continue
			}
			// The old primary: frozen or cut off until it was repointed.
			// From when its replicas lost it to when it was repointed.
			at := inc.From
			for _, o := range steps {
				if o.Label == "The link to the primary broke" || o.Label == "Promoted to primary by hand" {
					at = o.TS
					break
				}
			}
			a := lsAction{AtTS: at, Node: node, Do: "freeze", Cmd: fmt.Sprintf("kill -STOP $(pgrep -f '%s .*:6379')", proc),
				Undo: fmt.Sprintf("kill -CONT $(pgrep -f '%s .*:6379')", proc),
				Why:  "The primary stopped answering without stopping (no shutdown, no kill) and came back as a primary: frozen, or cut off by the network.", Steps: []int{st.Ev}}
			a.Hold = st.TS - a.AtTS
			r.Assumptions = append(r.Assumptions, fmt.Sprintf("%s is frozen from when its replicas lost it until its own next record (%.0f s). The freeze began a few seconds earlier than that (the replicas wait for a timeout first), and a network cut of the same length writes the same records on the others.", node, a.Hold))
			add(a)
		}
	}
	// A member frozen: its peers lost it and it came back on its own, blaming them.
	for _, f := range lsMongoFrozen(b) {
		if f.Lost < inc.From-30 || f.Lost > inc.To+30 || lsHasAction(acts, f.Node, "kill") || lsHasAction(acts, f.Node, "freeze") {
			continue
		}
		const electionTimeout = 10.0 // electionTimeoutMillis' default: how long before peers give up on it
		at := math.Max(f.LastOwn, f.Lost-electionTimeout)
		acts = append(acts, lsAction{AtTS: at, Node: f.Node, Do: "freeze", Hold: f.Resumed - at,
			Cmd: fmt.Sprintf("kill -STOP $(pidof %s)", proc), Undo: fmt.Sprintf("kill -CONT $(pidof %s)", proc),
			Why: "Its peers lost it, its own log is silent across that, and it came back without a start-up reporting every other member down: frozen (a network cut writes the same)."})
		r.Assumptions = append(r.Assumptions, fmt.Sprintf("%s's freeze is read as beginning %.0f s before its peers declared it down (the election timeout's default) and ending at its first record after.", f.Node, electionTimeout))
	}
	sw, demoted := lsSwitchovers(b, inc, acts)
	if len(sw) > 0 {
		// The old primary's stop or restart during a switchover is the switchover's own
		// doing (Patroni restarts the demoted leader as a replica), not a step to take.
		kept := acts[:0]
		for _, a := range acts {
			drop := false
			for _, d := range demoted {
				if (a.Do == "stop" || a.Do == "restart") && a.Node == d.node && math.Abs(a.AtTS-d.at) < 15 {
					drop = true
				}
			}
			if !drop {
				kept = append(kept, a)
			}
		}
		acts = append(kept, sw...)
	}
	sort.SliceStable(acts, func(i, j int) bool { return acts[i].AtTS < acts[j].AtTS })
	if len(acts) == 0 {
		r.Assumptions = append(r.Assumptions, "Nothing in this incident maps to an action yet: it is shown as what happened, without a plan to cause it.")
	}
	t0 := 0.0
	if len(acts) > 0 {
		t0 = acts[0].AtTS
	}
	for i := range acts {
		a := &acts[i]
		a.At = a.AtTS - t0
		if l, ok := lab[a.Node]; ok {
			a.Node = l
		}
		// What should appear: the incident's records after this action, by label.
		seen := map[string]bool{}
		for _, st := range steps {
			if st.TS >= a.AtTS-1 && len(a.Expect) < 5 && !seen[st.Label] && st.Kind != "absent" {
				seen[st.Label] = true
				a.Expect = append(a.Expect, fmt.Sprintf("%s: %s", lsOr(lab[lsNode(b, st.Src)], lsNode(b, st.Src)), st.Label))
			}
		}
	}
	r.Actions = acts
	r.PerfSim, r.Manual = lsReproPerfSim(r)
	r.Runbook = lsReproRunbook(r)
	for _, a := range acts {
		line := fmt.Sprintf("T+%.0fs · %s · %s", a.At, a.Node, a.Cmd)
		if a.Hold > 0 && a.Undo != "" {
			line += fmt.Sprintf(" · after %.0fs: %s", a.Hold, a.Undo)
		}
		r.Checklist = append(r.Checklist, line)
		if len(a.Expect) > 0 {
			r.Checklist = append(r.Checklist, "  check: "+strings.Join(a.Expect, "; "))
		}
	}
	return r
}

func lsOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// lsHasActionNear is whether the node already has an action within secs of ts.
func lsHasActionNear(acts []lsAction, node string, ts, secs float64) bool {
	for _, a := range acts {
		if a.Node == node && math.Abs(a.AtTS-ts) <= secs {
			return true
		}
	}
	return false
}

func lsHasAction(acts []lsAction, node, do string) bool {
	for _, a := range acts {
		if a.Node == node && a.Do == do {
			return true
		}
	}
	return false
}

func lsFindingIn(inc lsIncident, id string) bool {
	for _, f := range inc.Findings {
		if f == id {
			return true
		}
	}
	return false
}

func lsKindIsCluster(kind string) bool {
	k, ok := composeKindByName(kind)
	return ok && k.Frame
}

// lsComposeKind is the DBCanvas kind that builds a lab like the bundle's servers.
// lsSwitchovers are the planned changes of primary in an incident's window: a Patroni
// switchover, a MongoDB step-down for a step-up, a Valkey manual failover. DBCanvas carries
// them out with its own switchover (switchover.go), which is what a run uses.
type lsDemoted struct {
	node string
	at   float64
}

func lsSwitchovers(b *lsBundle, inc lsIncident, have []lsAction) ([]lsAction, []lsDemoted) {
	var out []lsAction
	var demoted []lsDemoted
	in := func(e lsEvent) bool { return e.TS >= inc.From-5 && e.TS <= inc.To+5 }
	add := func(at float64, to, cmd, why string, evs ...int) {
		for _, a := range append(append([]lsAction{}, have...), out...) {
			if a.Do == "switchover" && a.Node == to && math.Abs(a.AtTS-at) < 30 {
				return
			}
		}
		out = append(out, lsAction{AtTS: at, Node: to, Do: "switchover", Cmd: cmd, Why: why, Steps: evs})
	}
	for _, e := range b.Events {
		if !in(e) {
			continue
		}
		switch e.Label {
		case "Patroni: demoting for a switchover", "Patroni: handover requested":
			if w := lsNear(b, e.TS, e.TS+60, func(o lsEvent) bool { return o.Label == "Patroni: promoted itself to leader" && o.Src != e.Src }); w != nil {
				to := lsNode(b, w.Src)
				demoted = append(demoted, lsDemoted{lsNode(b, e.Src), e.TS})
				add(e.TS, to, "patronictl -c /etc/patroni/postgresql.yml switchover --candidate "+to+" --force",
					"The leader demoted itself for a switchover and "+to+" took the leader key: a planned switchover.", e.No, w.No)
			}
		case "Stepped down from PRIMARY":
			if lsNear(b, e.TS-30, e.TS+1, func(o lsEvent) bool { return o.Src == e.Src && o.Label == "Stepping down for shutdown" }) != nil {
				continue
			}
			w := lsNear(b, e.TS-10, e.TS+10, func(o lsEvent) bool {
				return o.Src != e.Src && (o.Label == "Election succeeded — assuming primary" || o.Label == "Became PRIMARY")
			})
			if w != nil && lsNear(b, e.TS-30, e.TS+30, func(o lsEvent) bool { return o.Label == "Election called by a step-up request" }) != nil {
				to := lsNode(b, w.Src)
				demoted = append(demoted, lsDemoted{lsNode(b, e.Src), e.TS})
				add(e.TS, to, "mongosh --quiet --eval 'rs.stepDown(60)'   # on "+lsNode(b, e.Src)+", the primary",
					"The primary stepped down for a step-up request and "+to+" was elected: rs.stepDown(), or a takeover by a member with a higher priority.", e.No, w.No)
			}
		case "Manual failover requested":
			to := lsNode(b, e.Src)
			add(e.TS, to, "valkey-cli CLUSTER FAILOVER   # on "+to+", the replica taking over",
				"A manual failover was asked for on "+to+": CLUSTER FAILOVER, which pauses the primary's writes until the replica has caught up.", e.No)
		}
	}
	return out, demoted
}

// lsKindFromNames is the compose kind every name is a member of (<kind>-N), or "".
func lsKindFromNames(names []string) string {
	re := regexp.MustCompile(`^(.+)-\d+$`)
	kind := ""
	for _, n := range names {
		m := re.FindStringSubmatch(n)
		if m == nil || (kind != "" && m[1] != kind) {
			return ""
		}
		kind = m[1]
	}
	if _, ok := composeKindByName(kind); !ok {
		return ""
	}
	return kind
}

func lsComposeKind(engine, flavour string, percona bool) string {
	switch flavour {
	case lsFlavourGalera:
		return "pxc"
	case lsFlavourGroupRepl:
		return "innodb"
	case lsFlavourPGStream:
		return "pg-stream"
	case lsFlavourPatroni:
		return "patroni"
	case lsFlavourMongoRS:
		if percona {
			return "psmrs"
		}
		return "mdb-rs"
	case lsFlavourValkeyRepl:
		return "valkey-sentinel"
	case lsFlavourValkeyCluster:
		return "valkey-cluster"
	}
	switch engine {
	case pktEngineMySQL:
		if percona {
			return "ps-repl"
		}
		return "mysql-repl"
	case pktEnginePostgres:
		return "pg"
	case pktEngineMongoDB:
		if percona {
			return "psm"
		}
		return "mdb"
	case pktEngineValkey:
		return "valkey"
	}
	return engine
}

// lsReproPerfSim writes a Performance Sim scenario for the actions a sim fault covers, and
// returns the ones it does not.
func lsReproPerfSim(r lsRepro) (string, []string) {
	fault := map[string]string{"kill": "kill", "freeze": "freeze", "stopapplier": "stopapplier", "ftwrl": "ftwrl", "partition": "netloss"}
	var manual []string
	var steps []string
	for _, a := range r.Actions {
		f, ok := fault[a.Do]
		if !ok {
			how := "no Performance Sim fault does this; run it with `dbcanvas exec`"
			if a.Do == "switchover" {
				how = "a switchover: the node's Switchover in DBCanvas, or the command"
			}
			manual = append(manual, fmt.Sprintf("T+%.0fs %s: %s (%s)", a.At, a.Node, a.Cmd, how))
			continue
		}
		hold := a.Hold
		if hold <= 0 {
			hold = 30
		}
		params := ""
		if f == "netloss" {
			params = "\n    params: {loss: \"100\"}"
		}
		steps = append(steps, fmt.Sprintf("  - at: %.0fs\n    start: %s\n    members: [\"%s\"]%s\n    hold: %.0fs\n    within: %.0fs",
			30+a.At, f, a.Node, params, hold, hold+120))
	}
	if len(steps) == 0 {
		return "", manual
	}
	engine := r.Engine
	return fmt.Sprintf(`name: repro-%s
title: "Reproduce: %s"
description: >
  Generated by Log Summary from incident %s. Every step is read from the logs; the
  assumptions are listed beside the plan. Compare the logs this run produces with the
  original incident.
engines: [%s]
workload: {profile: write-only, threads: 4}
steps:
  - {at: 20s, do: baseline}
%s
`, r.Incident, strings.ReplaceAll(r.Title, `"`, `'`), r.Incident, engine, strings.Join(steps, "\n")), manual
}

func lsReproRunbook(r lsRepro) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# Reproduce: %s\n\n", r.Title)
	sb.WriteString("> Run this on a **test system**. Every step below is destructive to the node it names.\n\n")
	fmt.Fprintf(&sb, "## Lab\n\n%s %s, %d member(s): %s.\n\nIn DBCanvas:\n\n```\n%s\n```\n\n", r.Kind, r.Version, len(r.Nodes), strings.Join(r.LabNodes, ", "), r.Up)
	sb.WriteString("## Steps\n\n| When | Node | Do | Then | Expect in the logs |\n|---|---|---|---|---|\n")
	for _, a := range r.Actions {
		then := ""
		if a.Undo != "" && a.Hold > 0 {
			then = fmt.Sprintf("after %.0f s: `%s`", a.Hold, a.Undo)
		}
		fmt.Fprintf(&sb, "| T+%.0f s | %s | `%s` | %s | %s |\n", a.At, a.Node, a.Cmd, then, strings.Join(a.Expect, "; "))
	}
	sb.WriteString("\n## Why each step\n\n")
	for _, a := range r.Actions {
		fmt.Fprintf(&sb, "- **%s on %s**: %s\n", a.Do, a.Node, a.Why)
	}
	sb.WriteString("\n## Assumptions\n\n")
	for _, x := range r.Assumptions {
		fmt.Fprintf(&sb, "- %s\n", x)
	}
	sb.WriteString("\nA run that produces the same records reproduces the same lines. It does not prove the original had the same cause: an OOM kill and `kill -9` write the same log.\n")
	return sb.String()
}

// handleLogReproduce serves Generate for one incident of a bundle.
func (a *App) handleLogReproduce(w http.ResponseWriter, r *http.Request) {
	rec, ok := a.lsOwned(w, r)
	if !ok {
		return
	}
	rec.mu.Lock()
	b := rec.bundle
	rec.mu.Unlock()
	if b == nil {
		writeErr(w, http.StatusNotFound, "no such bundle")
		return
	}
	want := r.URL.Query().Get("incident")
	for _, inc := range lsBuildIncidents(b) {
		if inc.ID == want {
			writeJSON(w, http.StatusOK, lsReproduce(b, inc))
			return
		}
	}
	writeErr(w, http.StatusNotFound, "no such incident in this bundle")
}
