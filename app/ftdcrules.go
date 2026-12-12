package main

// The rules. Each reads a handful of metrics from the grid and reports episodes.
//
// A rule is run twice: once dry, where every metric it asks for is only noted, so that the
// whole set can be read from the capture in one pass; then for real. A rule must therefore
// ask for the same metrics both times and must not mind an answer of "not there".
//
// Thresholds are stated where they are used, with where they come from: a documented
// trigger of the server (WiredTiger's 20% dirty and 95% full), a lab run, or, where neither
// exists yet, a first value marked Unconfirmed.

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

var fgRules = []func(*fgRun){
	ruleLifecycle, ruleLoad, ruleElections, ruleMembers, ruleLag, ruleQueue, ruleLatency,
	ruleCache, ruleDisk, ruleJournal, ruleCPU, ruleMemory, ruleConnections, ruleScans,
	ruleConflicts, ruleLocks, ruleErrors, ruleNetwork, ruleActivity, ruleSharding, ruleParams, ruleCapacity,
	ruleSettings, ruleHistory,
}

const (
	wt       = "serverStatus.wiredTiger."
	ssm      = "serverStatus.metrics."
	fgSentry = float64(1 << 62)
)

// clean drops sentinels: 2^63-1 and -1 mean "unset" in the families that use them.
func fgClean(v []float64) []float64 {
	out := make([]float64, len(v))
	for i, x := range v {
		if x >= fgSentry || x < 0 {
			out[i] = math.NaN()
		} else {
			out[i] = x
		}
	}
	return out
}

func (r *fgRun) inStartup(t float64) bool {
	for i, st := range r.g.a.Starts {
		if t >= st-10 && t <= r.g.a.StartupEnd[i] {
			return true
		}
	}
	return false
}

func (r *fgRun) memberName(idx int) string {
	for _, m := range r.g.a.Members {
		if m.Idx == idx {
			if m.Name != "" {
				return m.Name
			}
			return "member " + strconv.Itoa(m.ID)
		}
	}
	return "member " + strconv.Itoa(idx)
}

// ruleLifecycle: starts, restarts, gaps. The start-up itself is one line.
func ruleLifecycle(r *fgRun) {
	g := r.g
	if g.dry {
		return
	}
	a := g.a
	for i, st := range a.Starts {
		var phases []string
		for _, sp := range a.Spells {
			if sp.From >= st && sp.From <= a.StartupEnd[i] && (sp.State == 1 || sp.State == 2 || sp.State == 5 || sp.State == 3) {
				phases = append(phases, sp.Name+" at "+fgClock(sp.From))
			}
		}
		detail := "Everything from here to " + fgClock(a.StartupEnd[i]) + " is start-up and is not judged."
		if len(phases) > 0 {
			detail = strings.Join(phases, ", ") + ". " + detail
		}
		if st > a.From {
			if a.StartupEnd[i] < g.from || st > g.to+1 {
				continue
			}
			down := 0.0
			for _, gp := range a.Gaps {
				if gp[0] <= st+2 && gp[1] >= st-2 {
					down = gp[1] - gp[0]
					r.add(fdFinding{Rule: "restart", Level: "warn", Title: "mongod stopped around " + fgClock(gp[0]) + " and was started again at " + fgClock(st) + " (" + fgDur(down) + " down)",
						Detail: "No samples from " + fgClock(gp[0]) + " to " + fgClock(gp[1]) + ", then a new process. The last minute or so before a process dies is not in its diagnostic data (it is written in batches), so it stopped a little after " + fgClock(gp[0]) + ". " +
							"The metrics cannot say why: the log's last lines before the new start can.",
						From: gp[0], To: a.StartupEnd[i], Breach: down,
						Evidence: []fdRef{refVal("uptime", "serverStatus.uptime", "s")}})
				}
			}
			if down == 0 {
				r.add(fdFinding{Rule: "restart", Level: "warn", Title: "mongod restarted at " + fgClock(st),
					From: st - 1, To: a.StartupEnd[i], Evidence: []fdRef{refVal("uptime", "serverStatus.uptime", "s")}})
			}
			r.event(fdEvent{T: st, Kind: "restart", Level: "warn", Title: "mongod restarted", Detail: detail})
		} else {
			r.event(fdEvent{T: math.Max(st, a.From), Kind: "start", Title: a.Kind + " started at " + fgClock(st), Detail: detail})
		}
	}
	// Gaps with no new process after them: the process was there and could not answer.
	// A starved process misses its samples again and again, so gaps less than a minute
	// apart are one stretch, reported once.
	type stretch struct {
		from, to, missing, longest float64
		n                          int
	}
	var runs []stretch
	for _, gp := range a.Gaps {
		restarted := false
		for _, st := range a.Starts {
			if st >= gp[0]-1 && st <= gp[1]+1 {
				restarted = true
			}
		}
		if restarted || gp[1] < g.from || gp[0] > g.to {
			continue
		}
		d := gp[1] - gp[0]
		if k := len(runs) - 1; k >= 0 && gp[0]-runs[k].to < 60 {
			runs[k].to = gp[1]
			runs[k].missing += d
			runs[k].n++
			runs[k].longest = math.Max(runs[k].longest, d)
			continue
		}
		runs = append(runs, stretch{gp[0], gp[1], d, d, 1})
	}
	for _, s := range runs {
		lvl := "warn"
		if s.longest >= 30 || s.missing >= 60 {
			lvl = "crit"
		}
		title := "No diagnostic samples for " + fgDur(s.missing) + " from " + fgClock(s.from)
		detail := "The same process was running before and after (its uptime carried on), so it was not restarted: for " + fgDur(s.missing) +
			" it could not answer its own serverStatus."
		if s.n > 1 {
			title = fmt.Sprintf("The process missed its own diagnostics %d times between %s and %s", s.n, fgClock(s.from), fgClock(s.to))
			detail = fmt.Sprintf("Samples are due every %s. Between %s and %s, %d of them were late by 5 seconds or more, the longest by %s; %s of that stretch has no data at all. The same process was running throughout (its uptime carried on).",
				fgDur(math.Max(1, a.Interval)), fgClock(s.from), fgClock(s.to), s.n, fgDur(s.longest), fgDur(s.missing))
		}
		r.add(fdFinding{Rule: "stall", Level: lvl, Title: title,
			Detail: detail + " A process that cannot answer serverStatus is frozen or starved: no memory, no CPU, or a host that stopped scheduling it.",
			Action: "Look at what the host was doing in that stretch (memory and CPU, below), and at this member's log for lines that took seconds to write.",
			From:   s.from, To: s.to, Breach: s.missing, Confidence: "derived",
			Evidence: []fdRef{{Label: "seconds between samples", Expr: "gap()", Unit: "s"}}})
	}
}

// ruleLoad summarises the window's work for the account. It raises nothing.
func ruleLoad(r *fgRun) {
	g := r.g
	ops := map[string][]float64{}
	for _, k := range []string{"query", "insert", "update", "delete", "getmore", "command"} {
		ops[k] = g.rate("serverStatus.opcounters." + k)
	}
	rl := fgDiv(g.rate("serverStatus.opLatencies.reads.latency"), g.rate("serverStatus.opLatencies.reads.ops"), 1)
	wl := fgDiv(g.rate("serverStatus.opLatencies.writes.latency"), g.rate("serverStatus.opLatencies.writes.ops"), 1)
	conn := g.avg("serverStatus.connections.current")
	if g.dry {
		return
	}
	total := 0.0
	for k, v := range ops {
		m := fgQuantile(v, g.mask, 0.5)
		if !math.IsNaN(m) {
			r.load[k] = m
			total += m
		}
	}
	r.load["ops"] = total
	if m := fgQuantile(rl, g.mask, 0.5); !math.IsNaN(m) {
		r.load["readMs"] = m / 1000
	}
	if m := fgQuantile(wl, g.mask, 0.5); !math.IsNaN(m) {
		r.load["writeMs"] = m / 1000
	}
	if m := fgQuantile(conn, g.mask, 0.5); !math.IsNaN(m) {
		r.load["connections"] = m
	}
}

// ruleElections: a change of primary after start-up, timed from what the server records.
func ruleElections(r *fgRun) {
	g := r.g
	if g.dry || !g.has("replSetGetStatus.myState") {
		return
	}
	c := g.c
	a := g.a
	term := c.changes("replSetGetStatus.term")
	reasons := map[string]string{
		"electionTimeout":  "the primary stopped answering heartbeats",
		"stepUpCmd":        "it was asked to step up",
		"priorityTakeover": "a member with higher priority took over",
		"catchUpTakeover":  "a member that was further ahead took over",
		"freezeTimeout":    "a freeze ended",
	}
	for i := 1; i < len(a.Spells); i++ {
		prev, sp := a.Spells[i-1], a.Spells[i]
		if sp.From < g.from || sp.From > g.to {
			continue
		}
		first := r.inStartup(sp.From)
		switch {
		case sp.State == 1:
			why := ""
			for k, words := range reasons {
				pts := c.changes("serverStatus.electionMetrics." + k + ".called")
				before, _ := fsValueAt(pts, sp.From-15)
				after, _ := fsValueAt(pts, sp.From+5)
				if after > before {
					why = words
				}
			}
			timing := ""
			led, ok1 := fsValueAt(c.changes("replSetGetStatus.electionCandidateMetrics.lastElectionDate"), sp.From+10)
			maj, ok2 := fsValueAt(c.changes("replSetGetStatus.electionCandidateMetrics.wMajorityWriteAvailabilityDate"), sp.From+15)
			if ok1 && ok2 && maj >= led && float64(led)/1000 > sp.From-30 {
				timing = fmt.Sprintf(" Election called at %s; majority writes were possible %s later.", fgClock(float64(led)/1000), fgMs(float64(maj-led)))
			}
			if first {
				title := "Elected primary after its restart"
				if t, ok := fsValueAt(term, sp.From+5); ok && t <= 1 {
					title = "Elected primary (the set's first election)"
				}
				if why != "" && !strings.Contains(title, "first") {
					timing = " Because " + why + "." + timing
				}
				r.event(fdEvent{T: sp.From, Kind: "election", Scope: "set", Title: title, Detail: strings.TrimSpace(timing)})
				continue
			}
			title := "This member was elected primary at " + fgClock(sp.From)
			detail := "It was " + prev.Name + " before."
			if why != "" {
				detail += " The election was called because " + why + "."
			}
			detail += timing
			r.event(fdEvent{T: sp.From, Kind: "election", Level: "warn", Scope: "set", Title: "Elected primary", Detail: detail})
			r.add(fdFinding{Rule: "election", Level: "warn", Scope: "set", Subject: a.ReplSet, Title: title, Detail: detail,
				From: sp.From - 12, To: sp.From + 5,
				Action:   "Why the previous primary was lost is in its own capture and log for the seconds before " + fgClock(sp.From) + ".",
				Evidence: []fdRef{refVal("state of this member", "replSetGetStatus.myState", ""), refVal("term", "replSetGetStatus.term", "")}})
		case prev.State == 1 && !first:
			killed := 0.0
			pts := c.changes(ssm + "repl.stateTransition.totalOperationsKilled")
			b, _ := fsValueAt(pts, sp.From-5)
			af, _ := fsValueAt(pts, sp.From+10)
			killed = float64(af - b)
			detail := "It became " + sp.Name + "."
			if killed > 0 {
				detail += " " + fgNum(killed) + " running operations were killed by the change of state."
			}
			r.event(fdEvent{T: sp.From, Kind: "stepdown", Level: "warn", Scope: "set", Title: "Stepped down from primary", Detail: detail})
			r.add(fdFinding{Rule: "election", Level: "warn", Scope: "set", Subject: a.ReplSet, Title: "This member stopped being primary at " + fgClock(sp.From),
				Detail: detail, From: sp.From - 5, To: sp.From + 10,
				Evidence: []fdRef{refVal("state of this member", "replSetGetStatus.myState", "")}})
		case !first && (sp.State == 9 || sp.State == 3 || sp.State == 5):
			lvl := "warn"
			detail := "It was " + prev.Name + " before."
			if sp.State == 9 {
				lvl = "crit"
				detail += " A rollback discards writes this member had and the new primary did not: they are in its rollback directory."
			}
			if sp.State == 5 {
				detail += " STARTUP2 after start-up is an initial sync: the member is copying everything again."
			}
			r.event(fdEvent{T: sp.From, Kind: "state", Level: lvl, Title: "Became " + sp.Name, Detail: detail})
			r.add(fdFinding{Rule: "state", Level: lvl, Title: "This member went to " + sp.Name + " at " + fgClock(sp.From) + " for " + fgDur(sp.To-sp.From),
				Detail: detail, From: sp.From, To: sp.To, Evidence: []fdRef{refVal("state of this member", "replSetGetStatus.myState", "")}})
		}
	}
	// A term that moved without this member changing state: somebody else was elected.
	for i := 1; i < len(term); i++ {
		t := term[i].T
		if term[i].Absent || term[i-1].Absent || t < g.from || t > g.to || r.inStartup(t) {
			continue
		}
		mine := false
		for _, sp := range a.Spells {
			if math.Abs(sp.From-t) < 15 {
				mine = true
			}
		}
		if mine {
			continue
		}
		who := ""
		for _, m := range a.Members {
			for _, sp := range m.Spells {
				if sp.State == 1 && math.Abs(sp.From-t) < 20 {
					who = r.memberName(m.Idx)
				}
			}
		}
		title := "A new primary was elected at " + fgClock(t)
		if who != "" {
			title = who + " was elected primary at " + fgClock(t)
		}
		detail := fmt.Sprintf("Term %d to %d, seen from this member.", term[i-1].V, term[i].V)
		r.event(fdEvent{T: t, Kind: "election", Level: "warn", Scope: "set", Title: title, Detail: detail})
		r.add(fdFinding{Rule: "election", Level: "warn", Scope: "set", Subject: a.ReplSet, Title: title, Detail: detail, From: t - 12, To: t + 5,
			Evidence: []fdRef{refVal("term", "replSetGetStatus.term", "")}})
	}
}

// ruleMembers: a member this one could not reach.
func ruleMembers(r *fgRun) {
	g := r.g
	if g.dry {
		return
	}
	a := g.a
	voters := len(a.Members)
	// More than one gone at once: when this member can reach fewer than a majority,
	// there can be no primary, whatever state the others are in.
	type edge struct {
		t float64
		d int
	}
	var edges []edge
	for _, m := range a.Members {
		if m.Self {
			continue
		}
		for _, sp := range m.Spells {
			if (sp.State == 8 || sp.State == 6) && !r.inStartup(sp.From) {
				edges = append(edges, edge{sp.From, 1}, edge{sp.To, -1})
			}
		}
	}
	sort.Slice(edges, func(i, j int) bool {
		return edges[i].t < edges[j].t || (edges[i].t == edges[j].t && edges[i].d < edges[j].d)
	})
	need := voters - voters/2 // this many unreachable leaves no majority
	down, since := 0, 0.0
	for _, e := range edges {
		was := down
		down += e.d
		if was < need && down >= need {
			since = e.t
		}
		if was >= need && down < need && voters >= 2 {
			from, to := math.Max(since, g.from), math.Min(e.t, g.to)
			if to-from >= 5 {
				r.add(fdFinding{Rule: "no-majority", Level: "crit", Scope: "set", Subject: a.ReplSet,
					Title:  fmt.Sprintf("This member could reach no majority for %s from %s: %d of the other %d members were unreachable", fgDur(to-from), fgClock(from), was, voters-1),
					Detail: "A replica set has a primary only while a majority of its members can reach one another. Seen from this member there was none, so it could not be primary and could not elect one: writes to the set were not possible through it for that stretch. Either the others were down, or this member was the one cut off; their captures say which.",
					From:   from, To: to, Breach: to - from,
					Evidence: []fdRef{refVal("state of this member", "replSetGetStatus.myState", "")}})
			}
		}
	}
	for _, m := range a.Members {
		if m.Self {
			continue
		}
		for _, sp := range m.Spells {
			if sp.State != 8 && sp.State != 6 {
				continue
			}
			from, to := math.Max(sp.From, g.from), math.Min(sp.To, g.to)
			if to-from < 5 || r.inStartup(sp.From) {
				continue
			}
			name := r.memberName(m.Idx)
			lvl := "warn"
			detail := "Seen from this member: no heartbeat answer in that time."
			if voters > 0 && voters <= 3 {
				detail += fmt.Sprintf(" With %d members, one more loss leaves no majority and no primary.", voters)
			}
			r.event(fdEvent{T: from, Kind: "member", Level: "warn", Scope: "set", Title: name + " unreachable", Detail: "For " + fgDur(to-from) + "."})
			title := name + " was unreachable for " + fgDur(to-from) + " from " + fgClock(from)
			if sp.To >= a.To-2 {
				title = name + " became unreachable at " + fgClock(from) + " and still was when the capture ended (" + fgDur(to-from) + ")"
			}
			r.add(fdFinding{Rule: "member-down", Level: lvl, Scope: "set", Subject: name, Title: title,
				Detail: detail, From: from, To: to, Breach: to - from,
				Action:   "That member's own capture says whether it was down, frozen or cut off: a gap in its samples is the first two, samples with no peers the third.",
				Evidence: []fdRef{refVal("state of "+name, "replSetGetStatus.members."+strconv.Itoa(m.Idx)+".state", "")}})
		}
	}
}

// fgLag is how many seconds ago the furthest member was where this member is now.
//
// The obvious measure, the newest optime in the set minus this member's, reads ten to
// fourteen seconds on a set that is doing nothing: an idle primary writes a no-op every
// ten seconds and a member hears of the others' progress by heartbeat every two, so each
// member sees the others a step behind although they have everything there is. Asking
// instead how long ago the head passed this member's position gives zero for that (the
// head was at this very optime until a moment ago) and the true figure under load.
func fgLag(head, mine []float64, step float64) []float64 {
	out := make([]float64, len(mine))
	k := 0
	for b := range mine {
		out[b] = math.NaN()
		if math.IsNaN(mine[b]) || math.IsNaN(head[b]) {
			continue
		}
		// The first bucket at which the head was already past this member's optime.
		if k > b {
			k = b
		}
		for k < b && (math.IsNaN(head[k]) || head[k] <= mine[b]) {
			k++
		}
		if head[k] <= mine[b] {
			out[b] = 0
			continue
		}
		// Step back while earlier buckets were also past it.
		for k > 0 && !math.IsNaN(head[k-1]) && head[k-1] > mine[b] {
			k--
		}
		out[b] = float64(b-k+1) * step
		if d := (head[b] - mine[b]) / 1000; d < out[b] {
			out[b] = d
		}
	}
	return out
}

// ruleLag: how far each member's applied time is behind the furthest member's.
func ruleLag(r *fgRun) {
	g := r.g
	a := g.a
	var idxs []int
	for _, m := range a.Members {
		idxs = append(idxs, m.Idx)
	}
	if len(idxs) < 2 {
		idxs = nil
	}
	dates := map[int][]float64{}
	states := map[int][]float64{}
	for _, i := range idxs {
		p := "replSetGetStatus.members." + strconv.Itoa(i) + "."
		dates[i] = g.max(p + "optimeDate")
		states[i] = g.max(p + "state")
	}
	applied := g.max("replSetGetStatus.optimes.lastAppliedWallTime")
	committed := g.max("replSetGetStatus.optimes.lastCommittedWallTime")
	my := g.max("replSetGetStatus.myState")
	fcTime := g.rate("serverStatus.flowControl.timeAcquiringMicros")
	bufSize := g.avg(g.first(ssm+"repl.buffer.apply.sizeBytes", ssm+"repl.buffer.sizeBytes"))
	bufMax := g.avg(g.first(ssm+"repl.buffer.apply.maxSizeBytes", ssm+"repl.buffer.maxSizeBytes"))
	if g.dry {
		return
	}
	head := make([]float64, g.n)
	for b := range head {
		head[b] = math.NaN()
		for _, j := range idxs {
			if v := dates[j][b]; !math.IsNaN(v) && (math.IsNaN(head[b]) || v > head[b]) {
				head[b] = v
			}
		}
	}
	for _, i := range idxs {
		lag := fgLag(head, dates[i], g.step)
		for b := range lag {
			// Only a member that is applying has a lag; a member that is down has an
			// absence, which ruleMembers reports.
			if s := states[i][b]; s != 2 && s != 1 {
				lag[b] = math.NaN()
			}
		}
		name := r.memberName(i)
		for _, ep := range g.episodes(lag, g.mask, func(x float64) bool { return x >= 10 }, 20, 15) {
			lvl := "warn"
			if ep.Peak >= 120 {
				lvl = "crit"
			}
			r.add(fdFinding{Rule: "lag", Level: lvl, Scope: "set", Subject: name,
				Title:  name + " fell " + fgDur(ep.Peak) + " behind, " + ep.words(),
				Detail: "Its last applied write was up to " + fgDur(ep.Peak) + " older than the newest in the set (" + fgDur(ep.Mean) + " on average over the episode). Reads from it were that stale, and a failover to it would have had that much to catch up.",
				Action: "Whether it could not fetch or could not apply is in its own capture: a full apply buffer is a member that cannot apply fast enough, an empty one with lag is a member that is not being sent the oplog.",
				From:   ep.From, To: ep.To, Breach: ep.Breach, Peak: ep.Peak, Confidence: "derived",
				Evidence: []fdRef{{Label: "lag of " + name, Expr: "lag(" + strconv.Itoa(i) + ")", Unit: "s"}}})
		}
	}
	// The majority commit point, on a primary.
	cl := make([]float64, g.n)
	for b := range cl {
		cl[b] = math.NaN()
		if my[b] == 1 && !math.IsNaN(applied[b]) && !math.IsNaN(committed[b]) {
			cl[b] = (applied[b] - committed[b]) / 1000
		}
	}
	for _, ep := range g.episodes(cl, g.mask, func(x float64) bool { return x >= 5 }, 15, 10) {
		lvl := "warn"
		if ep.Peak >= 30 {
			lvl = "crit"
		}
		r.add(fdFinding{Rule: "commit-lag", Level: lvl, Scope: "set", Subject: a.ReplSet,
			Title:  "Majority writes waited: the commit point was up to " + fgDur(ep.Peak) + " behind, " + ep.words(),
			Detail: "A write with w:majority is acknowledged when a majority has it. For this stretch the majority was that far behind the primary, so every such write waited about that long, and majority reads were that stale.",
			From:   ep.From, To: ep.To, Breach: ep.Breach, Peak: ep.Peak, Confidence: "derived",
			Evidence: []fdRef{{Label: "commit point behind applied", Expr: `(` + fgQ("replSetGetStatus.optimes.lastAppliedWallTime") + ` - ` + fgQ("replSetGetStatus.optimes.lastCommittedWallTime") + `) / 1000`, Unit: "s"}}})
	}
	// Flow control: the primary slowing its own writes so that the majority can keep up.
	fc := fgScale(fcTime, 1e-6)
	for _, ep := range g.episodes(fc, g.mask, func(x float64) bool { return x >= 0.2 }, 10, 15) {
		r.add(fdFinding{Rule: "flow-control", Level: "warn", Title: "Flow control slowed writes, " + ep.words(),
			Detail: "The primary made writers wait " + fgNum(ep.Mean) + " seconds in every second (peak " + fgNum(ep.Peak) + ") so that the majority commit point could keep up. It is working as designed; the question is why the secondaries were behind.",
			From:   ep.From, To: ep.To, Breach: ep.Breach,
			Evidence: []fdRef{{Label: "seconds waited per second", Expr: "rate(" + fgQ("serverStatus.flowControl.timeAcquiringMicros") + ") / 1000000", Unit: "s/s"}}})
	}
	// The apply buffer, on a secondary.
	fill := fgDiv(bufSize, bufMax, 0)
	for _, ep := range g.episodes(fill, g.mask, func(x float64) bool { return x >= 0.5 }, 20, 15) {
		r.add(fdFinding{Rule: "apply-buffer", Level: "warn", Title: "This member fetched faster than it applied, " + ep.words(),
			Detail: "Its apply buffer was " + fgPct(ep.Mean) + " full on average (peak " + fgPct(ep.Peak) + "). The oplog arrived; applying it was the limit: this member's disk, cache or CPU, not the network.",
			From:   ep.From, To: ep.To, Breach: ep.Breach, Unconfirmed: true,
			Evidence: []fdRef{refVal("apply buffer", g.first(ssm+"repl.buffer.apply.sizeBytes", ssm+"repl.buffer.sizeBytes"), "bytes")}})
	}
}

// ruleQueue: operations waiting to be admitted. On 8.x the server counts the time; before
// it, the queue length is all there is.
func ruleQueue(r *fgRun) {
	g := r.g
	for _, cls := range []string{"read", "write"} {
		base := "serverStatus.queues.execution." + cls + "."
		qt := base + "normalPriority.totalTimeQueuedMicros"
		adm := base + "normalPriority.newAdmissions"
		if !g.has(qt) {
			qt, adm = base+"totalTimeQueuedMicros", base+"newAdmissions"
		}
		pool := g.first(base+"normalPriority.totalTickets", base+"totalTickets", wt+"concurrentTransactions."+cls+".totalTickets")
		if g.has(qt) {
			waiting := fgScale(g.rate(qt), 1e-6)
			admits := g.rate(adm)
			poolMin, poolMax := g.min(pool), g.max(pool)
			for _, ep := range g.episodes(waiting, g.mask, func(x float64) bool { return x >= 1 }, 10, 15) {
				per := math.NaN()
				if m := fgMean(admits, nil, ep.i0, ep.i1+1); m > 0 {
					per = ep.Mean / m * 1000
				}
				lvl := "warn"
				if ep.Mean >= 8 || per >= 100 {
					lvl = "crit"
				}
				detail := "On average " + fgNum(ep.Mean) + " " + cls + " operations were waiting to be admitted (peak " + fgNum(ep.Peak) + ")"
				if !math.IsNaN(per) {
					detail += ", " + fgMs(per) + " per admitted operation"
				}
				detail += "."
				if lo, hi := fgQuantile(poolMin, nil, 0), fgQuantile(poolMax, nil, 1); !math.IsNaN(lo) {
					detail += fmt.Sprintf(" The pool held %.0f to %.0f tickets in this window; the server resizes it by itself, so its size is not the finding, the waiting is.", lo, hi)
				}
				r.add(fdFinding{Rule: "queue", Level: lvl, Title: fgCap(cls) + " operations queued for admission, " + ep.words(),
					Detail: detail, Action: "Queueing is a consequence: whatever made the admitted operations slow (disk, cache, a scan, a lock) is the cause.",
					From: ep.From, To: ep.To, Breach: ep.Breach,
					Evidence: []fdRef{{Label: cls + " operations waiting", Expr: "rate(" + fgQ(qt) + ") / 1000000", Unit: "ops"},
						refVal("tickets in the pool", pool, "")}})
			}
			continue
		}
		ql := "serverStatus.globalLock.currentQueue." + cls + "ers"
		q := g.avg(ql)
		for _, ep := range g.episodes(q, g.mask, func(x float64) bool { return x >= 2 }, 15, 15) {
			lvl := "warn"
			if ep.Mean >= 16 {
				lvl = "crit"
			}
			r.add(fdFinding{Rule: "queue", Level: lvl, Title: fgCap(cls) + " operations queued, " + ep.words(),
				Detail: "On average " + fgNum(ep.Mean) + " " + cls + "ers were queued (peak " + fgNum(ep.Peak) + ").",
				From:   ep.From, To: ep.To, Breach: ep.Breach, Evidence: []fdRef{refVal(cls+"ers queued", ql, "")}})
		}
	}
}

// ruleLatency: the cost, as clients saw it. Relative to this capture's own usual.
func ruleLatency(r *fgRun) {
	g := r.g
	for _, cls := range []struct{ key, word string }{{"reads", "Reads"}, {"writes", "Writes"}} {
		lk, ok := "serverStatus.opLatencies."+cls.key+".latency", "serverStatus.opLatencies."+cls.key+".ops"
		ops := g.rate(ok)
		lat := fgDiv(g.rate(lk), ops, 5)
		if g.dry {
			continue
		}
		usual := fgQuantile(lat, g.mask, 0.5)
		if math.IsNaN(usual) {
			continue
		}
		floor := math.Max(5*usual, 10000) // five times its own median, and at least 10 ms
		for _, ep := range g.episodes(lat, g.mask, func(x float64) bool { return x >= floor }, 20, 15) {
			lvl := "warn"
			if ep.Mean >= 100000 && ep.Mean >= 50*usual {
				lvl = "crit"
			}
			n := fgMean(ops, nil, ep.i0, ep.i1+1)
			r.add(fdFinding{Rule: "latency", Level: lvl, Title: cls.word + " slowed to " + fgMs(ep.Mean/1000) + " on average, " + ep.words(),
				Detail: "Usually " + fgMs(usual/1000) + " in this capture; the worst " + fgDur(g.step) + " averaged " + fgMs(ep.Peak/1000) + ". About " + fgNum(n) + " " + cls.key + " a second were being served at the time.",
				From:   ep.From, To: ep.To, Breach: ep.Breach, Confidence: "derived",
				Evidence: []fdRef{{Label: "average " + cls.key + " latency", Expr: "rate(" + fgQ(lk) + ") / rate(" + fgQ(ok) + ") / 1000", Unit: "ms"},
					refRate(cls.key+" per second", ok)}})
		}
	}
}

// ruleCache: WiredTiger's cache against its own triggers, and who paid.
func ruleCache(r *fgRun) {
	g := r.g
	c := wt + "cache."
	maxB := g.avg(c + "maximum bytes configured")
	cur := fgDiv(g.avg(c+"bytes currently in the cache"), maxB, 0)
	dirty := fgDiv(g.avg(c+"tracked dirty bytes in the cache"), maxB, 0)
	upd := fgDiv(g.avg(c+"bytes allocated for updates"), maxB, 0)
	evT := c + "application thread time evicting (usecs)"
	evict := fgScale(g.rate(evT), 1e-6)
	rdT := c + "application threads page read from disk to cache time (usecs)"
	rdN := c + "application threads page read from disk to cache count"
	reading := fgScale(g.rate(rdT), 1e-6)
	pagesIn := g.rate(c + "pages read into cache")
	if g.dry {
		return
	}
	pctRef := func(label, name string) fdRef {
		return fdRef{Label: label, Expr: fgQ(name) + " / " + fgQ(c+"maximum bytes configured") + " * 100", Unit: "%"}
	}
	// Dirty at or past 20% is where WiredTiger makes application threads evict.
	for _, ep := range g.episodes(dirty, g.mask, func(x float64) bool { return x >= 0.20 }, 10, 20) {
		r.add(fdFinding{Rule: "cache-dirty", Level: "warn", Title: "Dirty data reached " + fgPct(ep.Peak) + " of the cache, " + ep.words(),
			Detail: "At 20% dirty, WiredTiger stops relying on its eviction threads and makes the threads that are doing clients' writes evict pages themselves. Writes are arriving faster than they can be written out.",
			Action: "The usual cause is storage that cannot take the write rate; check the disk and the checkpoint over the same span before changing eviction settings.",
			From:   ep.From, To: ep.To, Breach: ep.Breach,
			Evidence: []fdRef{pctRef("dirty, % of cache", c+"tracked dirty bytes in the cache"), pctRef("cache used, %", c+"bytes currently in the cache")}})
	}
	for _, ep := range g.episodes(upd, g.mask, func(x float64) bool { return x >= 0.10 }, 10, 20) {
		r.add(fdFinding{Rule: "cache-dirty", Level: "warn", Title: "Updates held in memory reached " + fgPct(ep.Peak) + " of the cache, " + ep.words(),
			Detail: "Past 10%, application threads are made to evict. Updates stay in memory while an older snapshot may still need the previous versions: a long-running transaction or a lagging majority commit point pins them.",
			From:   ep.From, To: ep.To, Breach: ep.Breach, Unconfirmed: true,
			Evidence: []fdRef{pctRef("updates, % of cache", c+"bytes allocated for updates")}})
	}
	for _, ep := range g.episodes(cur, g.mask, func(x float64) bool { return x >= 0.95 }, 10, 20) {
		r.add(fdFinding{Rule: "cache-dirty", Level: "warn", Title: "The cache was " + fgPct(ep.Peak) + " full, " + ep.words(),
			Detail: "WiredTiger aims for 80% and makes application threads evict at 95%. Eviction was not keeping the cache at its target.",
			From:   ep.From, To: ep.To, Breach: ep.Breach,
			Evidence: []fdRef{pctRef("cache used, %", c+"bytes currently in the cache")}})
	}
	// What it cost: seconds of client threads' time spent evicting, per second.
	if g.has(evT) {
		for _, ep := range g.episodes(evict, g.mask, func(x float64) bool { return x >= 0.25 }, 10, 20) {
			lvl := "warn"
			if ep.Mean >= 2 {
				lvl = "crit"
			}
			r.add(fdFinding{Rule: "evict-app", Level: lvl, Title: "Client threads spent " + fgNum(ep.Mean) + " s of every second evicting cache pages, " + ep.words(),
				Detail: "That is time taken from the operations those threads were running (peak " + fgNum(ep.Peak) + " s per second). It is the direct cost of a cache past one of its triggers.",
				From:   ep.From, To: ep.To, Breach: ep.Breach,
				Evidence: []fdRef{{Label: "seconds evicting per second", Expr: "rate(" + fgQ(evT) + ") / 1000000", Unit: "s/s"}}})
		}
	}
	// The working set against the cache: time operations spent reading pages from disk,
	// judged after warm-up, when a cold cache is no longer the explanation.
	if g.has(rdT) {
		for _, ep := range g.episodes(reading, g.warm, func(x float64) bool { return x >= 0.5 }, 30, 30) {
			lvl := "warn"
			if ep.Mean >= 4 {
				lvl = "crit"
			}
			fill := fgMean(cur, nil, ep.i0, ep.i1+1)
			pg := fgMean(pagesIn, nil, ep.i0, ep.i1+1)
			detail := "Operations spent " + fgNum(ep.Mean) + " s of every second waiting for pages to be read from disk (" + fgNum(pg) + " pages a second into the cache)."
			if !math.IsNaN(fill) {
				if fill >= 0.75 {
					detail += " The cache was " + fgPct(fill) + " full: the data being touched does not fit in it, so every read of a page pushes another out."
				} else {
					detail += " The cache was only " + fgPct(fill) + " full, so this is data being read for the first time (a scan of cold data, or a cache still filling), not a cache that is too small."
				}
			}
			r.add(fdFinding{Rule: "cache-read", Level: lvl, Title: "Operations waited on disk reads into the cache, " + ep.words(),
				Detail: detail, Action: "Find the statements doing the reading (documents examined against returned, below, and the slow-operation log for this span) before sizing the cache.",
				From: ep.From, To: ep.To, Breach: ep.Breach,
				Evidence: []fdRef{{Label: "seconds reading per second", Expr: "rate(" + fgQ(rdT) + ") / 1000000", Unit: "s/s"},
					refRate("pages read into cache /s", c+"pages read into cache"), pctRef("cache used, %", c+"bytes currently in the cache"),
					refRate("reads by client threads /s", rdN)}})
		}
	}
}

// fgDisks lists the block devices worth judging: whole devices that did I/O.
func fgDisks(c *fsCapture) []string {
	var devs []string
	for i := range c.Metrics {
		n := c.Metrics[i].Name
		if strings.HasPrefix(n, "systemMetrics.disks.") && strings.HasSuffix(n, ".io_time_ms") && c.Metrics[i].EID >= 0 {
			d := strings.TrimSuffix(strings.TrimPrefix(n, "systemMetrics.disks."), ".io_time_ms")
			if strings.HasPrefix(d, "loop") || strings.HasPrefix(d, "ram") || strings.HasPrefix(d, "sr") {
				continue
			}
			devs = append(devs, d)
		}
	}
	sort.Strings(devs)
	var out []string
	for _, d := range devs {
		part := false
		for _, o := range devs {
			if o != d && strings.HasPrefix(d, o) && strings.Trim(strings.TrimPrefix(d, o), "0123456789p") == "" {
				part = true
			}
		}
		if !part {
			out = append(out, d)
		}
	}
	return out
}

// ruleDisk: a device that was busy all the time and slow per request.
func ruleDisk(r *fgRun) {
	g := r.g
	for _, d := range fgDisks(g.c) {
		p := "systemMetrics.disks." + d + "."
		util := fgScale(g.rate(p+"io_time_ms"), 1e-3)
		ios := g.sumRates(p+"reads", p+"writes")
		await := fgDiv(g.sumRates(p+"read_time_ms", p+"write_time_ms"), ios, 5)
		queue := fgScale(g.rate(p+"io_queued_ms"), 1e-3)
		if g.dry {
			continue
		}
		usual := fgQuantile(await, g.mask, 0.5)
		slow := make([]float64, g.n)
		for i := range slow {
			slow[i] = math.NaN()
			if !math.IsNaN(util[i]) && !math.IsNaN(await[i]) {
				// Busy nearly all the time with requests taking 10 ms or more, or requests
				// taking 30 ms or more however busy.
				if (util[i] >= 0.9 && await[i] >= 10) || await[i] >= 30 {
					slow[i] = await[i]
				} else {
					slow[i] = 0
				}
			}
		}
		for _, ep := range g.episodes(slow, g.mask, func(x float64) bool { return x > 0 }, 30, 20) {
			lvl := "warn"
			if ep.Mean >= 50 {
				lvl = "crit"
			}
			u := fgMean(util, nil, ep.i0, ep.i1+1)
			q := fgMean(queue, nil, ep.i0, ep.i1+1)
			n := fgMean(ios, nil, ep.i0, ep.i1+1)
			detail := fmt.Sprintf("%s was busy %s of the time, each request took %s on average (peak %s", d, fgPct(math.Min(u, 1)), fgMs(ep.Mean), fgMs(ep.Peak))
			if !math.IsNaN(usual) {
				detail += ", usually " + fgMs(usual)
			}
			detail += fmt.Sprintf("), with %s requests in flight and %s a second completing.", fgNum(q), fgNum(n))
			r.add(fdFinding{Rule: "disk", Level: lvl, Scope: "host", Subject: d, Title: "Storage was the limit: " + d + " took " + fgMs(ep.Mean) + " per request, " + ep.words(),
				Detail: detail + " Everything that writes or reads through it waited: journal syncs, checkpoints, eviction and the operations behind them.",
				Action: "Compare the request rate with what the volume is provisioned for; a device pinned at a round number of requests a second is a limit set on it, not wear.",
				From:   ep.From, To: ep.To, Breach: ep.Breach, Confidence: "derived",
				Evidence: []fdRef{{Label: "ms per request", Expr: "(rate(" + fgQ(p+"read_time_ms") + ") + rate(" + fgQ(p+"write_time_ms") + ")) / (rate(" + fgQ(p+"reads") + ") + rate(" + fgQ(p+"writes") + "))", Unit: "ms"},
					{Label: "busy, %", Expr: "rate(" + fgQ(p+"io_time_ms") + ") / 10", Unit: "%"},
					{Label: "requests /s", Expr: "rate(" + fgQ(p+"reads") + ") + rate(" + fgQ(p+"writes") + ")", Unit: "/s"}}})
		}
	}
}

// ruleJournal: what a commit costs, and the checkpoint.
func ruleJournal(r *fgRun) {
	g := r.g
	sn, st := wt+"log.log sync operations", wt+"log.log sync time duration (usecs)"
	syncs := g.rate(sn)
	ms := fgScale(fgDiv(g.rate(st), syncs, 1), 1e-3)
	ck := g.first(wt+"checkpoint.most recent time (msecs)", wt+"transaction.transaction checkpoint most recent time (msecs)")
	ckv := g.max(ck)
	if g.dry {
		return
	}
	usual := fgQuantile(ms, g.mask, 0.5)
	for _, ep := range g.episodes(ms, g.mask, func(x float64) bool { return x >= 20 }, 20, 15) {
		lvl := "warn"
		if ep.Mean >= 100 {
			lvl = "crit"
		}
		detail := "Each journal sync took " + fgMs(ep.Mean) + " on average (peak " + fgMs(ep.Peak)
		if !math.IsNaN(usual) {
			detail += ", usually " + fgMs(usual)
		}
		detail += "). A write that asks to be journaled waits for the next sync, so this is the floor under write latency for that stretch."
		r.add(fdFinding{Rule: "journal", Level: lvl, Title: "Journal syncs took " + fgMs(ep.Mean) + ", " + ep.words(), Detail: detail,
			From: ep.From, To: ep.To, Breach: ep.Breach, Confidence: "derived",
			Evidence: []fdRef{{Label: "ms per journal sync", Expr: "rate(" + fgQ(st) + ") / rate(" + fgQ(sn) + ") / 1000", Unit: "ms"}, refRate("journal syncs /s", sn)}})
	}
	for _, ep := range g.episodes(ckv, g.mask, func(x float64) bool { return x >= 60000 }, 0, 120) {
		r.add(fdFinding{Rule: "checkpoint", Level: "warn", Title: "A checkpoint took " + fgDur(ep.Peak/1000) + ", around " + fgClock(ep.From),
			Detail: "Checkpoints run every 60 seconds; one that takes longer than that means the next starts as soon as it ends, and dirty data accumulates in the cache meanwhile.",
			From:   ep.From - ep.Peak/1000, To: ep.To,
			Evidence: []fdRef{refVal("most recent checkpoint", ck, "ms")}})
	}
}

// ruleCPU: the host's processors.
func ruleCPU(r *fgRun) {
	g := r.g
	p := "systemMetrics.cpu."
	parts := []string{"user_ms", "system_ms", "nice_ms", "irq_ms", "softirq_ms", "steal_ms", "idle_ms", "iowait_ms"}
	var names []string
	for _, k := range parts {
		names = append(names, p+k)
	}
	total := g.sumRates(names...)
	idle := g.rate(p + "idle_ms")
	iow := g.rate(p + "iowait_ms")
	steal := g.rate(p + "steal_ms")
	mine := g.sumRates("serverStatus.extra_info.user_time_us", "serverStatus.extra_info.system_time_us")
	if g.dry {
		return
	}
	busy := make([]float64, g.n)
	iowait := make([]float64, g.n)
	stolen := make([]float64, g.n)
	for i := range busy {
		busy[i], iowait[i], stolen[i] = math.NaN(), math.NaN(), math.NaN()
		if !math.IsNaN(total[i]) && total[i] > 0 && !math.IsNaN(idle[i]) {
			io := 0.0
			if !math.IsNaN(iow[i]) {
				io = iow[i]
			}
			busy[i] = (total[i] - idle[i] - io) / total[i]
			iowait[i] = io / total[i]
			if !math.IsNaN(steal[i]) {
				stolen[i] = steal[i] / total[i]
			}
		}
	}
	if m := fgMean(busy, g.mask, 0, g.n); !math.IsNaN(m) {
		r.load["cpu"] = m
	}
	cores := g.a.Cores
	busyRef := fdRef{Label: "CPU busy, %", Expr: "100 - (rate(" + fgQ(p+"idle_ms") + ") + rate(" + fgQ(p+"iowait_ms") + ")) / (rate(" + fgQ(p+"user_ms") + ") + rate(" + fgQ(p+"system_ms") + ") + rate(" + fgQ(p+"idle_ms") + ") + rate(" + fgQ(p+"iowait_ms") + ") + rate(" + fgQ(p+"nice_ms") + ") + rate(" + fgQ(p+"irq_ms") + ") + rate(" + fgQ(p+"softirq_ms") + ") + rate(" + fgQ(p+"steal_ms") + ")) * 100", Unit: "%"}
	for _, ep := range g.episodes(busy, g.mask, func(x float64) bool { return x >= 0.9 }, 60, 20) {
		own := fgMean(mine, nil, ep.i0, ep.i1+1) / 1e6
		detail := fmt.Sprintf("The host's %d processors were %s busy on average.", cores, fgPct(ep.Mean))
		if !math.IsNaN(own) && cores > 0 {
			detail += fmt.Sprintf(" This mongod used %s of them", fgNum(own))
			if own < 0.5*float64(cores)*ep.Mean {
				detail += "; most of the load came from other processes on the host"
			}
			detail += "."
		}
		r.add(fdFinding{Rule: "cpu", Level: "warn", Scope: "host", Title: "The host ran out of CPU, " + ep.words(), Detail: detail,
			From: ep.From, To: ep.To, Breach: ep.Breach, Confidence: "derived",
			Evidence: []fdRef{busyRef, {Label: "processors used by this mongod", Expr: "(rate(" + fgQ("serverStatus.extra_info.user_time_us") + ") + rate(" + fgQ("serverStatus.extra_info.system_time_us") + ")) / 1000000", Unit: "cores"}}})
	}
	for _, ep := range g.episodes(iowait, g.mask, func(x float64) bool { return x >= 0.25 }, 30, 20) {
		r.add(fdFinding{Rule: "iowait", Level: "warn", Scope: "host", Title: "Processors sat idle waiting for storage " + fgPct(ep.Mean) + " of the time, " + ep.words(),
			Detail: "I/O wait is idle time with work blocked on a device. It points at storage, not at CPU.",
			From:   ep.From, To: ep.To, Breach: ep.Breach, Confidence: "derived",
			Evidence: []fdRef{{Label: "iowait ms per second, all processors", Expr: "rate(" + fgQ(p+"iowait_ms") + ")", Unit: "ms/s"}}})
	}
	for _, ep := range g.episodes(stolen, g.mask, func(x float64) bool { return x >= 0.10 }, 30, 20) {
		r.add(fdFinding{Rule: "cpu", Level: "warn", Scope: "host", Title: "The hypervisor took " + fgPct(ep.Mean) + " of the CPU, " + ep.words(),
			Detail: "Steal is time this virtual machine wanted to run and was not given: a noisy neighbour, or a burstable instance out of credit.",
			From:   ep.From, To: ep.To, Breach: ep.Breach, Confidence: "derived", Unconfirmed: true,
			Evidence: []fdRef{{Label: "steal ms per second", Expr: "rate(" + fgQ(p+"steal_ms") + ")", Unit: "ms/s"}}})
	}
}

// ruleMemory: the host's memory.
//
// Thresholds from the lab, 2026-12-12: a 26 GiB host with sixteen mongod, each allowed a
// 12.5 GiB cache, during a 2 GiB bulk load. Available memory fell from 17 GiB to 1.2 GiB
// (4.5%) in two minutes; major faults went from none to 3,500-7,000 a second and stayed
// there; every process on the host began missing its one-second samples by 10 to 40
// seconds; six minutes later the kernel killed one mongod and fourteen minutes after
// that another. The host had no swap, so the faults were the kernel dropping and
// re-reading the programs' own code.
func ruleMemory(r *fgRun) {
	g := r.g
	m := "systemMetrics.memory."
	availKB := g.avg(m + "MemAvailable_kb")
	totalKB := g.avg(m + "MemTotal_kb")
	avail := fgDiv(availKB, totalKB, 0)
	availMin := fgDiv(g.min(m+"MemAvailable_kb"), totalKB, 0)
	swapOut := g.rate("systemMetrics.vmstat.pswpout")
	swapIn := g.rate("systemMetrics.vmstat.pswpin")
	swapTotal := g.avg(m + "SwapTotal_kb")
	faults := g.rate("systemMetrics.vmstat.pgmajfault")
	res := g.avg("serverStatus.mem.resident")
	if g.dry {
		return
	}
	availRef := fdRef{Label: "memory available, %", Expr: fgQ(m+"MemAvailable_kb") + " / " + fgQ(m+"MemTotal_kb") + " * 100", Unit: "%"}
	faultRef := refRate("major faults /s", "systemMetrics.vmstat.pgmajfault")
	// Out of memory: little available AND the kernel faulting pages back in.
	out := make([]float64, g.n)
	for i := range out {
		out[i] = math.NaN()
		if !math.IsNaN(avail[i]) && !math.IsNaN(faults[i]) {
			if avail[i] <= 0.10 && faults[i] >= 100 {
				out[i] = faults[i]
			} else {
				out[i] = 0
			}
		}
	}
	covered := make([]bool, g.n)
	for _, ep := range g.episodes(out, nil, func(x float64) bool { return x > 0 }, 15, 120) {
		for i := ep.i0; i <= ep.i1; i++ {
			covered[i] = true
		}
		low := math.NaN()
		for i := ep.i0; i <= ep.i1; i++ {
			if v := availMin[i]; !math.IsNaN(v) && (math.IsNaN(low) || v < low) {
				low = v
			}
		}
		before := fgMean(avail, nil, int(math.Max(0, float64(ep.i0)-60/g.step-5)), int(math.Max(0, float64(ep.i0)-5)))
		total := fgMean(totalKB, nil, ep.i0, ep.i1+1) * 1024
		detail := "Available memory was down to " + fgPct(low) + " of " + fgBytes(total)
		if !math.IsNaN(before) && before > 0.15 {
			detail += " (it had been " + fgPct(before) + " a minute earlier)"
		}
		detail += ", and the kernel was reading " + fgNum(ep.Mean) + " pages a second back from disk (peak " + fgNum(ep.Peak) + ")."
		if sw := fgMean(swapTotal, nil, ep.i0, ep.i1+1); sw == 0 {
			detail += " The host has no swap, so the only memory the kernel could reclaim was file-backed: it was dropping and re-reading the programs' own code. Everything on the host slows to disk speed, and the next step is the kernel killing a process."
		} else {
			detail += " Everything on the host slows to disk speed."
		}
		if rs := fgMean(res, nil, ep.i0, ep.i1+1); !math.IsNaN(rs) && total > 0 {
			detail += " This mongod held " + fgBytes(rs*(1<<20)) + " (" + fgPct(rs*(1<<20)/total) + " of the host)"
			if rs*(1<<20) < 0.5*total {
				detail += "; the rest was held by other processes on the same host"
			}
			detail += "."
		}
		action := "Add up what runs on this host. Each mongod sizes its cache from the memory it can see"
		if g.a.CacheMB > 0 {
			action += fmt.Sprintf(" (this one may use %s for its cache alone)", fgBytes(g.a.CacheMB*(1<<20)))
		}
		action += ": several on one host, or one in a container with no memory limit set, will together ask for more than there is. Set storage.wiredTiger.engineConfig.cacheSizeGB on each so that the caches, plus about half as much again for everything else, fit."
		r.add(fdFinding{Rule: "memory", Level: "crit", Scope: "host", Title: "The host ran out of memory, " + ep.words(),
			Detail: detail, Action: action, From: ep.From, To: ep.To, Breach: ep.Breach,
			Evidence: []fdRef{availRef, faultRef, refVal("this mongod, resident", "serverStatus.mem.resident", "MiB")}})
	}
	for _, ep := range g.episodes(avail, covered, func(x float64) bool { return x <= 0.05 }, 30, 20) {
		r.add(fdFinding{Rule: "memory", Level: "warn", Scope: "host", Title: "The host had under 5% of its memory available, " + ep.words(),
			Detail: "Available memory is what the kernel can hand out without reclaiming from programs. Below this the page cache is being squeezed and the next large allocation may wait, or end with the kernel killing a process.",
			From:   ep.From, To: ep.To, Breach: ep.Breach, Evidence: []fdRef{availRef}})
	}
	// Swap. Pages going out is the kernel making room and is cheap; pages coming back in
	// is a program waiting on disk for its own memory. No lab run yet: first values.
	for _, ep := range g.episodes(swapIn, covered, func(x float64) bool { return x >= 500 }, 15, 20) {
		r.add(fdFinding{Rule: "swap", Level: "crit", Scope: "host", Title: "The host was reading its memory back from swap, " + ep.words(),
			Detail: fgNum(ep.Mean) + " pages a second came back in from swap (peak " + fgNum(ep.Peak) + "). Whatever owns those pages waited on disk for them: a database whose memory is on swap answers at disk speed.",
			From:   ep.From, To: ep.To, Breach: ep.Breach, Unconfirmed: true,
			Evidence: []fdRef{refRate("pages swapped in /s", "systemMetrics.vmstat.pswpin"), refRate("pages swapped out /s", "systemMetrics.vmstat.pswpout"), availRef}})
	}
	for _, ep := range g.episodes(swapOut, covered, func(x float64) bool { return x >= 1000 }, 30, 20) {
		r.add(fdFinding{Rule: "swap", Level: "warn", Scope: "host", Title: "The host was pushing memory out to swap, " + ep.words(),
			Detail: fgNum(ep.Mean) + " pages a second went to swap (peak " + fgNum(ep.Peak) + "). By itself that is the kernel making room; it becomes a cost when the pages are wanted back.",
			From:   ep.From, To: ep.To, Breach: ep.Breach, Unconfirmed: true,
			Evidence: []fdRef{refRate("pages swapped out /s", "systemMetrics.vmstat.pswpout"), refRate("pages swapped in /s", "systemMetrics.vmstat.pswpin")}})
	}
	both := make([]bool, g.n)
	for i := range both {
		both[i] = covered[i] || g.warm[i]
	}
	for _, ep := range g.episodes(faults, both, func(x float64) bool { return x >= 200 }, 30, 20) {
		r.add(fdFinding{Rule: "faults", Level: "warn", Scope: "host", Title: fgNum(ep.Mean) + " major page faults a second, " + ep.words(),
			Detail: "A major fault is a page of a program's memory that had to be read back from disk. Sustained, it means memory the host's processes need has been pushed out (peak " + fgNum(ep.Peak) + " a second), although available memory did not look short.",
			From:   ep.From, To: ep.To, Breach: ep.Breach, Unconfirmed: true, Evidence: []fdRef{faultRef, availRef}})
	}
}

// ruleConnections: the limit, refusals, and storms.
func ruleConnections(r *fgRun) {
	g := r.g
	cur := g.avg("serverStatus.connections.current")
	av := g.avg("serverStatus.connections.available")
	created := g.rate("serverStatus.connections.totalCreated")
	rejected := g.rate("serverStatus.connections.rejected")
	listen := g.sumRates("systemMetrics.netstat.TcpExt:ListenOverflows", "systemMetrics.netstat.TcpExt:ListenDrops")
	curMax := g.max("serverStatus.connections.current")
	if g.dry {
		return
	}
	used := make([]float64, g.n)
	for i := range used {
		used[i] = math.NaN()
		if !math.IsNaN(cur[i]) && !math.IsNaN(av[i]) && cur[i]+av[i] > 0 {
			used[i] = cur[i] / (cur[i] + av[i])
		}
	}
	for _, ep := range g.episodes(used, g.mask, func(x float64) bool { return x >= 0.8 }, 10, 15) {
		lvl := "warn"
		if ep.Peak >= 0.97 {
			lvl = "crit"
		}
		r.add(fdFinding{Rule: "connections", Level: lvl, Title: "Connections reached " + fgPct(ep.Peak) + " of the limit, " + ep.words(),
			Detail: "At the limit, new connections are refused, including the ones an administrator would use to look.",
			From:   ep.From, To: ep.To, Breach: ep.Breach,
			Evidence: []fdRef{refVal("connections", "serverStatus.connections.current", ""), refVal("still available", "serverStatus.connections.available", "")}})
	}
	for _, ep := range g.episodes(rejected, g.mask, func(x float64) bool { return x > 0 }, 0, 30) {
		r.add(fdFinding{Rule: "connections", Level: "crit", Title: "Connections were refused, " + ep.words(),
			Detail: fgNum(ep.Mean*ep.Breach) + " refused in this stretch.", From: ep.From, To: ep.To, Breach: ep.Breach,
			Evidence: []fdRef{refRate("refused /s", "serverStatus.connections.rejected")}})
	}
	usual := fgQuantile(created, g.mask, 0.5)
	if !math.IsNaN(usual) {
		floor := math.Max(10*usual, 30)
		for _, ep := range g.episodes(created, g.mask, func(x float64) bool { return x >= floor }, 10, 15) {
			hi := 0.0
			for i := ep.i0; i <= ep.i1 && i < g.n; i++ {
				if !math.IsNaN(curMax[i]) && curMax[i] > hi {
					hi = curMax[i]
				}
			}
			before := fgMean(cur, nil, int(math.Max(0, float64(ep.i0-10))), ep.i0)
			detail := fgNum(ep.Mean) + " new connections a second (peak " + fgNum(ep.Peak) + "; usually " + fgNum(usual) + ")."
			if !math.IsNaN(before) {
				detail += " Open connections went from " + fgNum(before) + " to " + fgNum(hi) + "."
			}
			detail += " Each new connection costs a thread, an authentication and memory; arriving together they compete with the operations already running."
			r.add(fdFinding{Rule: "conn-storm", Level: "warn", Title: "A connection storm: " + fgNum(ep.Mean) + " new connections a second, " + ep.words(),
				Detail: detail, Action: "Storms come from clients: a pool with no minimum size reconnecting after a timeout, or many application instances starting at once. The log's connection lines for this span name the addresses.",
				From: ep.From, To: ep.To, Breach: ep.Breach,
				Evidence: []fdRef{refRate("new connections /s", "serverStatus.connections.totalCreated"), refVal("open connections", "serverStatus.connections.current", "")}})
		}
	}
	for _, ep := range g.episodes(listen, g.mask, func(x float64) bool { return x > 0 }, 0, 30) {
		r.add(fdFinding{Rule: "listen", Level: "warn", Scope: "host", Title: "The kernel dropped incoming connections, " + ep.words(),
			Detail: fgNum(ep.Mean*ep.Breach) + " connection attempts overflowed the listen queue before mongod accepted them. Clients saw those as timeouts or resets, and mongod never saw them at all.",
			From:   ep.From, To: ep.To, Breach: ep.Breach, Unconfirmed: true,
			Evidence: []fdRef{refRate("listen queue overflows /s", "systemMetrics.netstat.TcpExt:ListenOverflows")}})
	}
}

// ruleScans: statements that read far more than they return.
func ruleScans(r *fgRun) {
	g := r.g
	so, ret := ssm+"queryExecutor.scannedObjects", ssm+"document.returned"
	objs := g.rate(so)
	returned := g.rate(ret)
	coll := g.rate(ssm + "queryExecutor.collectionScans.nonTailable")
	sortSpill := g.rate(ssm + "query.sort.spillToDisk")
	if g.dry {
		return
	}
	heavy := make([]float64, g.n)
	for i := range heavy {
		heavy[i] = math.NaN()
		if !math.IsNaN(objs[i]) {
			rt := 1.0
			if !math.IsNaN(returned[i]) && returned[i] > 1 {
				rt = returned[i]
			}
			// A floor on volume as well as on the ratio: twenty thousand documents a
			// second examined, a hundred for every one returned.
			if objs[i] >= 20000 && objs[i]/rt >= 100 {
				heavy[i] = objs[i]
			} else {
				heavy[i] = 0
			}
		}
	}
	for _, ep := range g.episodes(heavy, g.mask, func(x float64) bool { return x > 0 }, 20, 20) {
		rt := fgMean(returned, nil, ep.i0, ep.i1+1)
		cs := fgMean(coll, nil, ep.i0, ep.i1+1)
		per := ep.Mean / math.Max(rt, 1)
		detail := "Queries examined " + fgNum(ep.Mean) + " documents a second and returned " + fgNum(rt) + ": " + fgNum(per) + " read for each one returned."
		if cs >= 0.5 {
			detail += " " + fgNum(cs) + " collection scans a second were running: statements with no index to use."
		} else {
			detail += " Few of them were whole-collection scans, so these are index scans that do not narrow enough, or a scan that runs for a long time."
		}
		r.add(fdFinding{Rule: "scan", Level: "warn", Title: "Statements read " + fgNum(per) + " documents for each one they returned, " + ep.words(),
			Detail: detail, Action: "The metrics count this and cannot name the statement. Capture statements for this span (the Statements tab) or read the slow-operation lines of the log: the shape with the most documents examined is the one.",
			From: ep.From, To: ep.To, Breach: ep.Breach,
			Evidence: []fdRef{refRate("documents examined /s", so), refRate("documents returned /s", ret), refRate("collection scans /s", ssm+"queryExecutor.collectionScans.nonTailable")}})
	}
	for _, ep := range g.episodes(sortSpill, g.mask, func(x float64) bool { return x > 0 }, 0, 60) {
		r.add(fdFinding{Rule: "sort-spill", Level: "info", Title: "Sorts spilled to disk, " + ep.words(),
			Detail: fgNum(ep.Mean*ep.Breach) + " sorts were too large for memory and used temporary files.", From: ep.From, To: ep.To, Breach: ep.Breach,
			Evidence: []fdRef{refRate("sorts spilled /s", ssm+"query.sort.spillToDisk")}})
	}
}

// ruleConflicts: writers colliding on the same documents.
func ruleConflicts(r *fgRun) {
	g := r.g
	k := ssm + "operation.writeConflicts"
	wcOps := g.rate(k)
	// Inside a transaction a conflict is not retried by the server, so the operation
	// counter misses it; the storage engine counts every one. The larger of the two.
	wtk := wt + "transaction.update conflicts"
	wtc := g.rate(wtk)
	aborted := g.rate("serverStatus.transactions.totalAborted")
	upd := g.sumRates("serverStatus.opcounters.update", "serverStatus.opcounters.insert", "serverStatus.opcounters.delete")
	if g.dry {
		return
	}
	wc := make([]float64, len(wcOps))
	for i := range wc {
		wc[i] = wcOps[i]
		if i < len(wtc) && !math.IsNaN(wtc[i]) && (math.IsNaN(wc[i]) || wtc[i] > wc[i]) {
			wc[i] = wtc[i]
			k = wtk
		}
	}
	for _, ep := range g.episodes(wc, g.mask, func(x float64) bool { return x >= 20 }, 20, 15) {
		w := fgMean(upd, nil, ep.i0, ep.i1+1)
		lvl := "warn"
		detail := fgNum(ep.Mean) + " write conflicts a second (peak " + fgNum(ep.Peak) + ")"
		if w > 0 {
			detail += ", against " + fgNum(w) + " writes a second completing: " + fgNum(ep.Mean/w) + " retries for each write that got through"
			if ep.Mean/w >= 5 {
				lvl = "crit"
			}
		}
		tail := ". A conflict is a write that found its document changed under it and started again; the retries cost CPU and show as latency, not as errors."
		if ab := fgMean(aborted, nil, ep.i0, ep.i1+1); ab >= 5 {
			tail = ", and " + fgNum(ab) + " transactions a second were aborted. Inside a transaction a conflict is not retried by the server: the transaction is aborted and the client gets a TransientTransactionError to retry it, so it shows as failed commands as well as latency."
		}
		r.add(fdFinding{Rule: "conflicts", Level: lvl, Title: "Writers collided on the same documents, " + ep.words(),
			Detail: detail + tail,
			Action: "Many writers on few documents is an application pattern (a counter, a queue head, a status row). The statements are in the slow-operation log with their writeConflicts counts.",
			From:   ep.From, To: ep.To, Breach: ep.Breach, Evidence: []fdRef{refRate("write conflicts /s", k)}})
	}
}

// ruleErrors: errors returned to clients, against this capture's own background.
func ruleErrors(r *fgRun) {
	g := r.g
	c := g.c
	k := "serverStatus.asserts.user"
	e := g.rate(k)
	var failed []string
	for i := range c.Metrics {
		n := c.Metrics[i].Name
		if c.Metrics[i].EID >= 0 && strings.HasPrefix(n, ssm+"commands.") && strings.HasSuffix(n, ".failed") {
			failed = append(failed, n)
		}
	}
	frates := map[string][]float64{}
	for _, n := range failed {
		frates[n] = g.rate(n)
	}
	hard := map[string][]float64{}
	for _, n := range []string{"regular", "msg", "tripwire"} {
		hard[n] = g.rate("serverStatus.asserts." + n)
	}
	timeouts := g.rate(ssm + "operation.killedDueToMaxTimeMSExpired")
	if g.dry {
		return
	}
	// A user assertion is not an error a client saw: the server raises thousands of them
	// internally (a config server being set up raised 630 in 47 seconds while 24 commands
	// failed). What a client saw is a command that failed, so that is what is judged; the
	// assertion rate stays a chart.
	var all []string
	for _, n := range failed {
		if !strings.Contains(n, ".hello.") && !strings.Contains(n, ".isMaster.") {
			all = append(all, n)
		}
	}
	fsum := g.sumRates(all...)
	usual := fgQuantile(fsum, g.mask, 0.5)
	if math.IsNaN(usual) {
		usual = 0
	}
	floor := math.Max(10*usual, 5)
	for _, ep := range g.episodes(fsum, g.mask, func(x float64) bool { return x >= floor }, 10, 15) {
		type kv struct {
			n string
			v float64
		}
		var top []kv
		for n, v := range frates {
			if m := fgMean(v, nil, ep.i0, ep.i1+1); m > 0 {
				top = append(top, kv{strings.TrimSuffix(strings.TrimPrefix(n, ssm+"commands."), ".failed"), m * (ep.To - ep.From)})
			}
		}
		sort.Slice(top, func(i, j int) bool { return top[i].v > top[j].v })
		detail := fgNum(ep.Mean) + " commands a second failed (usually " + fgNum(usual) + "; peak " + fgNum(ep.Peak) + ")."
		if len(top) > 0 {
			var parts []string
			for i, t := range top {
				if i == 5 {
					break
				}
				parts = append(parts, fmt.Sprintf("%s %s", t.n, fgNum(t.v)))
			}
			detail += " By command over the stretch: " + strings.Join(parts, ", ") + "."
		}
		var ev []fdRef
		for i, t := range top {
			if i == 3 {
				break
			}
			ev = append(ev, refRate(t.n+" failed /s", ssm+"commands."+t.n+".failed"))
		}
		ev = append(ev, refRate("user assertions /s", k))
		r.add(fdFinding{Rule: "errors", Level: "warn", Title: "Commands failed at " + fgNum(ep.Mean) + " a second, " + ep.words(),
			Detail: detail, Action: "The metrics count failures; the log names them. Read this member's log for the same seconds.",
			From: ep.From, To: ep.To, Breach: ep.Breach, Evidence: ev})
	}
	_ = e
	for n, v := range hard {
		for _, ep := range g.episodes(v, g.mask, func(x float64) bool { return x > 0 }, 0, 60) {
			r.add(fdFinding{Rule: "asserts", Level: "warn", Title: "The server raised " + fgNum(math.Max(1, ep.Mean*ep.Breach)) + " internal assertions (" + n + "), " + ep.words(),
				Detail: "These are not client mistakes: an invariant inside the server did not hold. Each has a line in the log with a stack or an id.",
				From:   ep.From, To: ep.To, Breach: ep.Breach, Evidence: []fdRef{refRate(n+" assertions /s", "serverStatus.asserts."+n)}})
		}
	}
	for _, ep := range g.episodes(timeouts, g.mask, func(x float64) bool { return x >= 1 }, 10, 15) {
		r.add(fdFinding{Rule: "timeouts", Level: "warn", Title: fgNum(ep.Mean) + " operations a second hit their time limit, " + ep.words(),
			Detail: "Operations the client gave a maxTimeMS were killed for exceeding it. The client asked for that; what matters is what made them slow.",
			From:   ep.From, To: ep.To, Breach: ep.Breach, Evidence: []fdRef{refRate("killed at maxTimeMS /s", ssm+"operation.killedDueToMaxTimeMSExpired")}})
	}
}

// ruleNetwork: retransmissions, and round trips to peers.
func ruleNetwork(r *fgRun) {
	g := r.g
	c := g.c
	retr := g.rate("systemMetrics.netstat.Tcp:RetransSegs")
	out := g.rate("systemMetrics.netstat.Tcp:OutSegs")
	// A member's own heartbeats measure the round trip every two seconds. The connection
	// pool's figure is refreshed far less often and stays at its last value for minutes,
	// so it is used only where there are no heartbeats: on a router.
	var pings []string
	router := g.a.Kind == "mongos"
	for i := range c.Metrics {
		n := c.Metrics[i].Name
		if c.Metrics[i].EID < 0 {
			continue
		}
		if (router && strings.HasPrefix(n, "connPoolStats.replicaSetPingTimesMillis.")) ||
			(!router && strings.HasPrefix(n, "replSetGetStatus.members.") && strings.HasSuffix(n, ".pingMs")) {
			pings = append(pings, n)
		}
	}
	pv := map[string][]float64{}
	pstate := map[string][]float64{}
	pmax := map[string][]float64{}
	for _, n := range pings {
		pv[n] = g.avg(n)
		pmax[n] = g.max(n)
		if strings.HasPrefix(n, "replSetGetStatus.members.") {
			pstate[n] = g.max(strings.TrimSuffix(n, ".pingMs") + ".state")
		}
	}
	if g.dry {
		return
	}
	share := make([]float64, g.n)
	for i := range share {
		share[i] = math.NaN()
		if !math.IsNaN(retr[i]) && !math.IsNaN(out[i]) && out[i] > 0 {
			if retr[i] >= 10 && retr[i]/out[i] >= 0.01 {
				share[i] = retr[i] / out[i]
			} else {
				share[i] = 0
			}
		}
	}
	for _, ep := range g.episodes(share, g.mask, func(x float64) bool { return x > 0 }, 20, 15) {
		n := fgMean(retr, nil, ep.i0, ep.i1+1)
		r.add(fdFinding{Rule: "net-retrans", Level: "warn", Scope: "host", Title: fgPct(ep.Mean) + " of TCP segments were retransmitted, " + ep.words(),
			Detail: fgNum(n) + " segments a second were sent again because no acknowledgement came. That is loss or a stalled peer on some connection of this host; the counter does not say which.",
			From:   ep.From, To: ep.To, Breach: ep.Breach, Confidence: "derived",
			Evidence: []fdRef{refRate("segments retransmitted /s", "systemMetrics.netstat.Tcp:RetransSegs"), refRate("segments sent /s", "systemMetrics.netstat.Tcp:OutSegs")}})
	}
	for _, n := range pings {
		v := fgClean(pv[n])
		// One unset sample (2^63-1) inside a bucket makes its mean meaningless.
		for i, x := range pmax[n] {
			if x >= fgSentry || x < 0 {
				v[i] = math.NaN()
			}
		}
		// A member that is down keeps its last round trip for ever; only a member that
		// is answering has one.
		if st := pstate[n]; st != nil {
			for i := range v {
				if st[i] != 1 && st[i] != 2 {
					v[i] = math.NaN()
				}
			}
		}
		usual := fgQuantile(v, g.mask, 0.5)
		if math.IsNaN(usual) {
			continue
		}
		floor := math.Max(5*usual, 50)
		who := strings.TrimPrefix(n, "connPoolStats.replicaSetPingTimesMillis.")
		if g.a.Host != "" && strings.Contains(who, "."+g.a.Host+".") {
			continue // its own address
		}
		if strings.HasPrefix(n, "replSetGetStatus.members.") {
			idx, _ := strconv.Atoi(strings.Split(strings.TrimPrefix(n, "replSetGetStatus.members."), ".")[0])
			who = r.memberName(idx)
		}
		for _, ep := range g.episodes(v, g.mask, func(x float64) bool { return x >= floor }, 20, 15) {
			r.add(fdFinding{Rule: "ping", Level: "warn", Scope: "set", Subject: who, Title: "Round trips to " + who + " took " + fgMs(ep.Mean) + ", " + ep.words(),
				Detail: "Usually " + fgMs(usual) + " (peak " + fgMs(ep.Peak) + "), measured by this process's own heartbeats. A slow link to one member shows on that member only; a slow host shows on every link to it.",
				From:   ep.From, To: ep.To, Breach: ep.Breach, Evidence: []fdRef{refVal("round trip to "+who, n, "ms")}})
		}
	}
}

// ruleActivity: things that are work, not faults, and explain what follows them.
func ruleActivity(r *fgRun) {
	g := r.g
	c := g.c
	insKey := g.first(ssm+"document.inserted", "serverStatus.opcounters.insert")
	ins := g.rate(insKey)
	ckKey := g.first(wt+"checkpoint.most recent time (msecs)", wt+"transaction.transaction checkpoint most recent time (msecs)")
	ck := g.max(ckKey)
	conn := g.avg("serverStatus.connections.current")
	if g.dry {
		return
	}
	// Checkpoints against this capture's own usual. Measured on the lab with the
	// primary's storage capped at 100 requests a second: the device looked idle (the cap
	// is on the container, not the disk), the journal kept up, and the one clear sign
	// was the checkpoint going from 0.2 s to 4.4 s.
	if base := fgQuantile(ck, g.warm, 0.5); !math.IsNaN(base) {
		floor := math.Max(10*base, 3000)
		for _, ep := range g.episodes(ck, g.warm, func(x float64) bool { return x >= floor && x < 60000 }, 0, 150) {
			r.add(fdFinding{Rule: "checkpoint-slow", Level: "info", Title: "Checkpoints slowed to " + fgDur(ep.Peak/1000) + " (usually " + fgDur(base/1000) + "), " + ep.words(),
				Detail: "A checkpoint writes the dirty pages and syncs the files. Taking this much longer than usual with no more to write means the storage under this process was slower. If the device itself was not busy over the same stretch (the disk charts), the limit is above it: a throttled container or volume.",
				From:   ep.From, To: ep.To, Breach: ep.Breach,
				Evidence: []fdRef{refVal("most recent checkpoint", ckKey, "ms"),
					{Label: "checkpoint sync time", Expr: fgQ(wt + "checkpoint.fsync duration after allocating the transaction ID (usecs)"), Unit: "µs"}}})
		}
	}
	// A step in open connections that stays: not a storm, a new level.
	if base := fgQuantile(conn, g.mask, 0.5); !math.IsNaN(base) {
		floor := math.Max(2*base, base+100)
		for _, ep := range g.episodes(conn, g.mask, func(x float64) bool { return x >= floor }, 20, 20) {
			r.add(fdFinding{Rule: "conn-level", Level: "info", Title: "Open connections rose from " + fgNum(base) + " to " + fgNum(ep.Peak) + ", " + ep.words(),
				Detail: "Each connection is a thread and about a megabyte of memory whether or not it does anything. The clients that opened them are named in the log's connection lines for this span.",
				From:   ep.From, To: ep.To, Breach: ep.Breach, Evidence: []fdRef{refVal("open connections", "serverStatus.connections.current", ""), refRate("new connections /s", "serverStatus.connections.totalCreated")}})
		}
	}
	usual := fgQuantile(ins, g.mask, 0.5)
	if math.IsNaN(usual) {
		usual = 0
	}
	floor := math.Max(10*usual, 5000)
	for _, ep := range g.episodes(ins, g.mask, func(x float64) bool { return x >= floor }, 20, 20) {
		r.add(fdFinding{Rule: "bulk-write", Level: "info", Title: "A bulk load: " + fgNum(ep.Mean) + " documents a second inserted, " + ep.words(),
			Detail: fgNum(ep.Mean*ep.Breach) + " documents in all (usually " + fgNum(usual) + " a second).",
			From:   ep.From, To: ep.To, Breach: ep.Breach, Evidence: []fdRef{refRate("documents inserted /s", insKey)}})
	}
	// An index build: from the moment the server counts one started to the moment it
	// counts the next commit.
	starts := c.changes("serverStatus.indexBuilds.total")
	commits := c.changes("serverStatus.indexBuilds.phases.commit")
	addBuild := func(t, end float64, ev fdRef) {
		r.event(fdEvent{T: t, Kind: "index", Title: "An index build started", Detail: "It ran for " + fgDur(end-t) + "."})
		if end-t >= 10 {
			r.add(fdFinding{Rule: "index-build", Level: "info", Title: "An index build ran for " + fgDur(end-t) + " from " + fgClock(t),
				Detail: "Building an index reads the whole collection, sorts its keys (spilling to disk past its memory limit) and writes the index, on every member at once. It competes with clients for the cache, the disk and the CPU while it runs.",
				From:   t, To: end, Breach: end - t,
				Evidence: []fdRef{ev, refRate("keys sorted /s", "serverStatus.indexBulkBuilder.numSorted")}})
		}
	}
	// 6.0 counts no builds, only the ones running: a build is a stretch with one or more.
	if len(starts) == 0 {
		active := c.changes("serverStatus.activeIndexBuilds.total")
		for i := 1; i < len(active); i++ {
			if active[i].Absent || active[i-1].Absent || active[i].V <= 0 || active[i-1].V > 0 {
				continue
			}
			t := active[i].T
			if r.inStartup(t) || t < g.from || t > g.to {
				continue
			}
			end := t + 30
			for k := i + 1; k < len(active); k++ {
				if active[k].Absent || active[k].V <= 0 {
					end = active[k].T
					break
				}
			}
			addBuild(t, end, refVal("index builds running", "serverStatus.activeIndexBuilds.total", ""))
		}
	}
	for i := 1; i < len(starts); i++ {
		t := starts[i].T
		if starts[i].Absent || starts[i-1].Absent || starts[i].V <= starts[i-1].V || r.inStartup(t) || t < g.from || t > g.to {
			continue
		}
		end := t + 30
		for k := 1; k < len(commits); k++ {
			if commits[k].T >= t && !commits[k].Absent && commits[k].V > commits[k-1].V {
				end = commits[k].T
				break
			}
		}
		addBuild(t, end, refVal("index builds started", "serverStatus.indexBuilds.total", ""))
	}
}

// ruleSharding: migrations as events, stale routing as a rate.
func ruleSharding(r *fgRun) {
	g := r.g
	c := g.c
	stale := g.first("shardingStatistics.countStaleConfigErrors", "serverStatus.shardingStatistics.countStaleConfigErrors")
	sr := g.rate(stale)
	if g.dry {
		return
	}
	for _, k := range []struct{ name, title string }{
		{"shardingStatistics.countDonorMoveChunkStarted", "A chunk migration started from this shard"},
		{"serverStatus.shardingStatistics.countDonorMoveChunkStarted", "A chunk migration started from this shard"},
		{"shardingStatistics.countRecipientMoveChunkStarted", "A chunk migration started into this shard"},
		{"serverStatus.shardingStatistics.countRecipientMoveChunkStarted", "A chunk migration started into this shard"},
	} {
		if !c.has(k.name) {
			continue
		}
		pts := c.changes(k.name)
		for i := 1; i < len(pts); i++ {
			if !pts[i].Absent && !pts[i-1].Absent && pts[i].V > pts[i-1].V {
				r.event(fdEvent{T: pts[i].T, Kind: "migration", Scope: "cluster", Title: k.title})
			}
		}
	}
	for _, ep := range g.episodes(sr, g.mask, func(x float64) bool { return x >= 5 }, 30, 20) {
		r.add(fdFinding{Rule: "stale-routing", Level: "warn", Scope: "cluster", Title: fgNum(ep.Mean) + " operations a second arrived with stale routing, " + ep.words(),
			Detail: "A router sent each of them with an out-of-date view of where the data is; the shard refused, the router refreshed and tried again. A few around a migration is normal. Sustained, routers are refreshing continuously.",
			From:   ep.From, To: ep.To, Breach: ep.Breach, Unconfirmed: true, Evidence: []fdRef{refRate("stale routing errors /s", stale)}})
	}
}

// ruleParams: parameters that changed while the capture was running.
func ruleParams(r *fgRun) {
	g := r.g
	if g.dry {
		return
	}
	for _, p := range g.c.Params {
		if !p.Changed || strings.Contains(p.Name, "clusterParameterTime") {
			continue
		}
		name := strings.TrimPrefix(strings.TrimPrefix(p.Name, "getParameter."), "getClusterParameter.clusterParameters.")
		r.event(fdEvent{T: p.T, Kind: "parameter", Title: "Parameter " + name + " changed", Detail: fsShort(p.Prev, 80) + " → " + fsShort(p.Value, 80)})
	}
}

func fsShort(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

func fgCap(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// fgFit is a straight line through the values outside the mask: slope per second, the
// value at the last bucket, and how well it fits (R squared). ok is false with too little
// to fit.
func (g *fg) fit(v []float64, mask []bool) (slope, last, r2 float64, ok bool) {
	var n, sx, sy, sxx, sxy, syy float64
	for i, y := range v {
		if math.IsNaN(y) || (mask != nil && mask[i]) {
			continue
		}
		x := float64(i) * g.step
		n++
		sx += x
		sy += y
		sxx += x * x
		sxy += x * y
		syy += y * y
		last = y
	}
	den := n*sxx - sx*sx
	if n < 30 || den == 0 {
		return 0, last, 0, false
	}
	slope = (n*sxy - sx*sy) / den
	vy := n*syy - sy*sy
	if vy <= 0 {
		return 0, last, 0, false
	}
	r := (n*sxy - sx*sy) / math.Sqrt(den*vy)
	return slope, last, r * r, true
}

// holds reports whether a line fitted to the first two thirds of v predicts the last third
// within tol of the range: a forecast that could not have predicted the recent past is not
// offered for the future.
func (g *fg) holds(v []float64, mask []bool, tol float64) bool {
	cut := len(v) * 2 / 3
	head := make([]float64, len(v))
	for i := range head {
		head[i] = math.NaN()
		if i < cut {
			head[i] = v[i]
		}
	}
	slope, _, _, ok := g.fit(head, mask)
	if !ok {
		return false
	}
	// Intercept through the head's own mean.
	var n, sx, sy float64
	for i := 0; i < cut; i++ {
		if !math.IsNaN(v[i]) && (mask == nil || !mask[i]) {
			n++
			sx += float64(i) * g.step
			sy += v[i]
		}
	}
	icpt := sy/n - slope*sx/n
	lo, hi := math.Inf(1), math.Inf(-1)
	var errSum, m float64
	for i, y := range v {
		if math.IsNaN(y) {
			continue
		}
		lo, hi = math.Min(lo, y), math.Max(hi, y)
		if i >= cut {
			errSum += math.Abs(icpt + slope*float64(i)*g.step - y)
			m++
		}
	}
	return m > 0 && hi > lo && errSum/m <= tol*(hi-lo)
}

// trend is the current trend of v: the longest stretch reaching to the end of the
// window, half an hour or more, along which a straight line fits and, fitted to its first
// two thirds, predicted the last third. A level that only started falling ten minutes ago,
// or a sawtooth, has none. The window may be longer than the trend: a disk that has been
// filling for forty minutes of a four-hour capture is still filling.
func (g *fg) trend(v []float64) (slope, last, r2 float64, i0 int, ok bool) {
	if g.step <= 0 {
		return 0, 0, 0, 0, false
	}
	minLen := int(math.Ceil(1800 / g.step))
	if minLen < 30 {
		minLen = 30
	}
	if len(v) < minLen {
		return 0, 0, 0, 0, false
	}
	stride := max(1, len(v)/40)
	var mask []bool
	for i0 = 0; len(v)-i0 >= minLen; i0 += stride {
		if g.mask != nil {
			mask = g.mask[i0:]
		}
		sl, la, rr, fit := g.fit(v[i0:], mask)
		if fit && rr >= 0.8 && g.holds(v[i0:], mask, 0.15) {
			// The coarse step may start the trend a little before it began, flattening
			// its slope: among the starts up to two steps later, the one the line fits
			// best is where it began.
			best, bestR := i0, rr
			for k := i0 + 1; k <= i0+2*stride && len(v)-k >= minLen; k++ {
				var mk []bool
				if g.mask != nil {
					mk = g.mask[k:]
				}
				if s2, l2, r2b, ok2 := g.fit(v[k:], mk); ok2 && r2b > bestR && g.holds(v[k:], mk, 0.15) {
					best, bestR, sl, la = k, r2b, s2, l2
				}
			}
			return sl, la, bestR, best, true
		}
	}
	return 0, 0, 0, 0, false
}

// ruleCapacity: what is close to a limit, and what is heading for one.
//
// A forecast is offered only for a trend of half an hour or more reaching to the end of
// the window, only when a straight line fits it (R squared of 0.8) and only when the same
// line fitted to its first two thirds would have predicted the last third.
func ruleCapacity(r *fgRun) {
	g := r.g
	c := g.c
	// File systems, one per distinct device: bind mounts of the same one repeat it.
	type mount struct{ name, avail, capacity string }
	seen := map[[2]int64]string{}
	for i := range c.Metrics {
		n := c.Metrics[i].Name
		if !strings.HasPrefix(n, "systemMetrics.mounts.") || !strings.HasSuffix(n, ".capacity") {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(n, "systemMetrics.mounts."), ".capacity")
		av := c.metric("systemMetrics.mounts." + name + ".available")
		if av == nil || c.Metrics[i].Last < 1<<30 {
			continue
		}
		k := [2]int64{c.Metrics[i].Last, av.Last}
		if old, ok := seen[k]; !ok || len(name) < len(old) {
			seen[k] = name
		}
	}
	var mounts []mount
	for _, name := range seen {
		mounts = append(mounts, mount{name, "systemMetrics.mounts." + name + ".available", "systemMetrics.mounts." + name + ".capacity"})
	}
	sort.Slice(mounts, func(i, j int) bool { return mounts[i].name < mounts[j].name })
	type series struct{ avail, capacity []float64 }
	ms := make([]series, len(mounts))
	for i, m := range mounts {
		ms[i] = series{g.avg(m.avail), g.avg(m.capacity)}
	}
	conn := g.avg("serverStatus.connections.current")
	connAv := g.avg("serverStatus.connections.available")
	memAv := g.avg("systemMetrics.memory.MemAvailable_kb")
	memTot := g.avg("systemMetrics.memory.MemTotal_kb")
	if g.dry {
		return
	}
	horizon := 7 * 86400.0
	forecast := func(title, what string, v []float64, limit float64, falling bool, ev fdRef, perSecond func(float64) string) {
		slope, last, r2, i0, ok := g.trend(v)
		if !ok {
			return
		}
		if (falling && slope >= 0) || (!falling && slope <= 0) {
			return
		}
		eta := (limit - last) / slope
		if eta <= 0 || eta > horizon {
			return
		}
		lvl := "info"
		if eta < 86400 {
			lvl = "warn"
		}
		since := g.from + float64(i0)*g.step
		r.add(fdFinding{Rule: "forecast", Level: lvl, Scope: "host", Title: title + " in about " + fgDur(eta) + " at this rate",
			Detail: what + " " + perSecond(math.Abs(slope)) + " since " + fgClock(since) + ". A straight line fits that stretch (R² " + fmt.Sprintf("%.2f", r2) + ") and, fitted to its first two thirds, predicted the last third. It says nothing about a change in the workload.",
			From:   since, To: g.to, Confidence: "inferred", Evidence: []fdRef{ev}})
	}
	for i, m := range mounts {
		share := fgDiv(ms[i].avail, ms[i].capacity, 0)
		ref := fdRef{Label: "space available on " + m.name, Expr: fgQ(m.avail), Unit: "bytes"}
		for _, ep := range g.episodes(share, nil, func(x float64) bool { return x <= 0.10 }, 30, 60) {
			lvl := "warn"
			if ep.Peak <= 0.03 {
				lvl = "crit"
			}
			low := fgQuantile(share, nil, 0)
			r.add(fdFinding{Rule: "disk-space", Level: lvl, Scope: "host", Subject: m.name, Title: "The file system at " + m.name + " was down to " + fgPct(low) + " free, " + ep.words(),
				Detail: "MongoDB stops with an error when it cannot write: the journal, a checkpoint or the diagnostic data itself. " + fgBytes(fgQuantile(ms[i].avail, nil, 0)) + " was left at the lowest.",
				From:   ep.From, To: ep.To, Breach: ep.Breach, Evidence: []fdRef{ref}})
		}
		forecast("The file system at "+m.name+" fills", "Available space has fallen by", ms[i].avail, 0, true, ref, func(v float64) string { return fgBytes(v) + " a second" })
	}
	// Connections towards their limit.
	limit := math.NaN()
	for i := len(conn) - 1; i >= 0; i-- {
		if !math.IsNaN(conn[i]) && !math.IsNaN(connAv[i]) {
			limit = conn[i] + connAv[i]
			break
		}
	}
	if !math.IsNaN(limit) {
		forecast("Connections reach the limit of "+fgNum(limit), "Open connections have risen by", conn, limit, false, refVal("open connections", "serverStatus.connections.current", ""), func(v float64) string { return fgNum(v*60) + " a minute" })
	}
	// Host memory towards nothing available.
	if t := fgQuantile(memTot, nil, 0.5); !math.IsNaN(t) && t > 0 {
		floor := 0.05 * t
		forecast("The host runs out of available memory", "Available memory, heading for the 5% at which the kernel starts taking memory back from programs, has fallen by", memAv, floor, true,
			fdRef{Label: "memory available", Expr: fgQ("systemMetrics.memory.MemAvailable_kb"), Unit: "KiB"}, func(v float64) string { return fgBytes(v*1024) + " a second" })
	}
}

// ruleSettings: settings that are worth knowing about whatever happened, and that are
// listed as the cause of what they lead to when it happens. Each is a note on its own; a
// note under which something went wrong takes that thing's level.
func ruleSettings(r *fgRun) {
	g := r.g
	c := g.c
	cacheMax := g.max(wt + "cache.maximum bytes configured")
	inCache := g.max(wt + "cache.bytes currently in the cache")
	readIn := g.rate(wt + "cache.bytes read into cache")
	avail := g.min("systemMetrics.memory.MemAvailable_kb")
	swapIO := g.sumRates("systemMetrics.vmstat.pswpin", "systemMetrics.vmstat.pswpout")
	oplog := g.max("local.oplog.rs.stats.storageStats.wiredTiger.cache.bytes currently in the cache")
	if g.dry {
		return
	}
	note := func(rule, title, detail, action string, ev ...fdRef) {
		scope := "process"
		if rule == "setting-thp" {
			scope = "host"
		}
		r.add(fdFinding{Rule: rule, Level: "info", Scope: scope, Title: title, Detail: detail, Action: action,
			From: g.from, To: g.to, Confidence: "measured", Evidence: ev})
	}
	// File descriptors: every connection is one, and every file the engine has open.
	if fd, err := strconv.ParseFloat(c.Meta["fileDescriptors"], 64); err == nil && fd > 0 && fd < 64000 {
		note("setting-fds", "This mongod may open only "+fgNum(fd)+" files",
			"Its open-file limit (ulimit -n) is "+fgNum(fd)+", below the 64000 MongoDB asks for. Every connection is a file, and so is every collection and index the engine has open: a connection storm or many collections reach this before any limit of the server's own, and the refusal looks like a network fault.",
			"Raise the limit for the mongod service (LimitNOFILE in its systemd unit, or the container's ulimits) to 64000 and restart it.")
	}
	// Transparent huge pages.
	if thp := c.Meta["thp"]; thp == "always" || strings.Contains(thp, "[always]") {
		note("setting-thp", "Transparent huge pages are on for the host",
			"The kernel gives this process huge pages whenever it can. MongoDB asks for them to be off: they inflate resident memory and lengthen allocation stalls, which on a host short of memory is the difference between tight and swapping.",
			"Set /sys/kernel/mm/transparent_hugepage/enabled to never (or madvise) at boot, as the production notes describe.")
	}
	// Fewer cores than the machine.
	cores, _ := strconv.ParseFloat(c.Meta["cores"], 64)
	avl, _ := strconv.ParseFloat(c.Meta["coresAvailable"], 64)
	if cores > 0 && avl > 0 && avl < cores {
		note("setting-cores", "This mongod may use "+fgNum(avl)+" of the machine's "+fgNum(cores)+" cores",
			"It is held to fewer cores than the machine has (a container's CPU set or limit). Its thread pools and admission are sized from what it sees, and the machine's CPU figures are not its own.",
			"Read its CPU against "+fgNum(avl)+" cores. If it runs out of CPU, the allocation is the ceiling.")
	}
	maxB := fgQuantile(cacheMax, nil, 1)
	if !(maxB > 0) {
		return
	}
	// A cache the working set does not fit in, on a host with memory to spare.
	fill := fgQuantile(fgDiv(inCache, cacheMax, 0), g.mask, 0.5)
	reading := fgQuantile(readIn, g.mask, 0.5)
	freeKB := fgQuantile(avail, nil, 0)
	swapping := fgQuantile(swapIO, nil, 0.9)
	if fill >= 0.9 && reading >= 20<<20 && freeKB*1024 >= math.Max(4<<30, maxB) && !(swapping > 10) {
		note("setting-cache", "The cache is full and the host has memory to spare",
			"The cache ("+fgBytes(maxB)+") was "+fgPct(fill)+" full for most of the window while "+fgBytes(reading)+" a second was read back from disk, and the host never had less than "+fgBytes(freeKB*1024)+" available. The working set does not fit, and the limit is the setting, not the machine.",
			"Raise storage.wiredTiger.engineConfig.cacheSizeGB, within what every mongod on this host is allowed together, and give it to the member that serves the reads.",
			refVal("cache in use", wt+"cache.bytes currently in the cache", "bytes"), refRate("read into the cache /s", wt+"cache.bytes read into cache"))
	}
	// The oplog crowding the cache.
	if share := fgQuantile(fgDiv(oplog, cacheMax, 0), g.mask, 0.5); share >= 0.25 {
		note("setting-oplog", "The oplog holds "+fgPct(share)+" of the cache",
			"The oplog is a collection and is cached with the data: for most of the window it held "+fgPct(share)+" of a "+fgBytes(maxB)+" cache, which the working set did not get.",
			"Size the cache for the working set and the oplog together, or write less.",
			refVal("oplog in the cache", "local.oplog.rs.stats.storageStats.wiredTiger.cache.bytes currently in the cache", "bytes"))
	}
}

// fdLockWords says what a lock is and what usually holds it.
var fdLockWords = map[string][2]string{
	"Global":                     {"the global lock", "Held exclusively by fsyncLock, by some administrative commands and during a step-down; a long exclusive hold stops every operation."},
	"Database":                   {"database locks", "Held exclusively by commands that change a database's catalogue (creating or dropping collections and indexes in older versions, renames)."},
	"Collection":                 {"collection locks", "Held exclusively by commands that change one collection (an index build's start and end, collMod, renames, drops)."},
	"ReplicationStateTransition": {"the replication state lock", "Taken exclusively when a member steps up or down: every operation waits while it changes state."},
	"ParallelBatchWriterMode":    {"the batch-apply lock", "Taken by a secondary while it applies a batch of the oplog: readers of that secondary wait for each batch."},
	"Metadata":                   {"the metadata lock", "Taken by sharding metadata changes: chunk migrations and refreshes of the routing table."},
	"oplog":                      {"the oplog lock", "Taken to write to and truncate the oplog."},
	"Mutex":                      {"server mutexes", "Internal mutexes; waits here are rare and point at a bug or an extreme load."},
}

var fdWTLockWords = map[string][2]string{
	"schema lock application thread wait time (usecs)":        {"the storage engine's schema lock", "Taken to create, drop and open tables (collections and indexes) and by checkpoints: many collections, or DDL during a checkpoint, make operations wait for it."},
	"dhandle lock application thread time waiting (usecs)":    {"the storage engine's handle lock", "Taken to open and close table handles: many collections and indexes in use, more than the engine keeps open, make operations wait for it."},
	"txn global lock application thread time waiting (usecs)": {"the storage engine's transaction lock", "Taken to begin and end transactions: very many short transactions at once contend on it."},
	"btree page lock application thread wait time (usecs)":    {"page locks in the storage engine", "Taken on one page at a time: many writers on the same small range of a collection or index contend on it."},
}

// ruleLocks: operations waiting for a named lock.
//
// Every lock the server takes counts the microseconds operations spent waiting to acquire
// it. As a rate that is how many operations, on average, were waiting at each moment: half
// an operation waiting all the time, for twenty seconds, is a finding, and the lock's name
// says what held it.
func ruleLocks(r *fgRun) {
	g := r.g
	type lk struct {
		name, what, holds string
		series            []float64
		ref               string
	}
	var locks []lk
	for i := range g.c.Metrics {
		n := g.c.Metrics[i].Name
		if strings.HasPrefix(n, "serverStatus.locks.") && strings.Contains(n, ".timeAcquiringMicros.") {
			parts := strings.Split(strings.TrimPrefix(n, "serverStatus.locks."), ".")
			if len(parts) != 3 {
				continue
			}
			w, ok := fdLockWords[parts[0]]
			if !ok {
				w = [2]string{"the " + parts[0] + " lock", ""}
			}
			mode := map[string]string{"R": " (shared)", "W": " (exclusive)", "r": " (intent to read)", "w": " (intent to write)"}[parts[2]]
			locks = append(locks, lk{name: parts[0] + "." + parts[2], what: w[0] + mode, holds: w[1], series: g.rate(n), ref: n})
		}
		if strings.HasPrefix(n, wt+"lock.") {
			key := strings.TrimPrefix(n, wt+"lock.")
			if w, ok := fdWTLockWords[key]; ok {
				locks = append(locks, lk{name: "wt." + key, what: w[0], holds: w[1], series: g.rate(n), ref: n})
			}
		}
	}
	if g.dry {
		return
	}
	for _, l := range locks {
		waiting := make([]float64, len(l.series))
		for i, v := range l.series {
			waiting[i] = v / 1e6 // operations waiting, on average
		}
		for _, ep := range g.episodes(waiting, g.mask, func(x float64) bool { return x >= 0.5 }, 20, 15) {
			lvl := "warn"
			if ep.Mean >= 4 {
				lvl = "crit"
			}
			detail := fgNum(ep.Mean) + " operations were waiting for " + l.what + " at any moment on average (" + fgNum(ep.Peak) + " at the peak)."
			if l.holds != "" {
				detail += " " + l.holds
			}
			r.add(fdFinding{Rule: "locks", Level: lvl, Title: "Operations waited for " + l.what + ", " + ep.words(),
				Detail: detail, Action: "db.currentOp({waitingForLock: true}) during such a stretch shows who waits and, in its lockStats, who holds; the slow-operation lines of the log carry the same per statement.",
				From: ep.From, To: ep.To, Breach: ep.Breach,
				Evidence: []fdRef{{Label: "operations waiting for " + l.what, Expr: "rate(" + fgQ(l.ref) + ") / 1000000", Unit: ""}}})
		}
	}
}

// ruleHistory: history the storage engine has to keep because something still reads it.
//
// Every version of a document written since the oldest snapshot anyone may still read is
// kept: in the cache, and when the cache cannot hold it, in the history store on disk. A
// reader that holds a snapshot open for minutes (a long transaction, a cursor reading in a
// snapshot) or a majority commit point that has fallen behind pins all of it. The engine
// counts the span pinned as a timestamp range: seconds in its upper 32 bits.
func ruleHistory(r *fgRun) {
	g := r.g
	kRead := wt + "transaction.transaction range of timestamps pinned by the oldest active read timestamp"
	kReadTs := wt + "transaction.transaction read timestamp of the oldest active reader"
	kStable := wt + "transaction.transaction global stable timestamp"
	kAll := wt + "transaction.transaction range of timestamps currently pinned"
	kOld := wt + "transaction.transaction range of timestamps pinned by the oldest timestamp"
	kHS := wt + "cache.history store table on-disk size"
	read := g.max(kRead)
	readTs := g.min(kReadTs)
	stable := g.max(kStable)
	all := g.max(kAll)
	old := g.max(kOld)
	hs := g.max(kHS)
	if g.dry {
		return
	}
	const tsUnit = 4294967296 // a timestamp's seconds sit in its high 32 bits
	secs := func(v []float64) []float64 {
		out := make([]float64, len(v))
		for i, x := range v {
			out[i] = math.NaN()
			if !math.IsNaN(x) && x >= 0 && x < fgSentry {
				out[i] = math.Floor(x / tsUnit)
			}
		}
		return out
	}
	at := func(v []float64, i int) float64 {
		if i < len(v) {
			return v[i]
		}
		return math.NaN()
	}
	hsGrowth := func(i0, i1 int) string {
		if i0 < 0 || i1 >= len(hs) {
			return ""
		}
		a, b := hs[i0], hs[i1]
		if math.IsNaN(a) || math.IsNaN(b) || b-a < 64<<20 {
			return ""
		}
		return " The history store on disk grew by " + fgBytes(b-a) + " over it."
	}
	// The oldest reader: the range WiredTiger reports, or (where it reports none, as 8.x does) the
	// distance from the stable timestamp back to the oldest reader's read timestamp.
	rs := secs(read)
	readExpr := fgQ(kRead) + " / 4294967296"
	for i := range rs {
		ts, st := at(readTs, i), at(stable, i)
		if (math.IsNaN(rs[i]) || rs[i] == 0) && ts > 0 && st > ts {
			rs[i] = math.Floor((st - ts) / tsUnit)
			readExpr = "(" + fgQ(kStable) + " - " + fgQ(kReadTs) + ") / 4294967296"
		}
	}
	for _, ep := range g.episodes(rs, g.mask, func(x float64) bool { return x >= 300 }, 60, 30) {
		lvl := "warn"
		if ep.Peak >= 1800 {
			lvl = "crit"
		}
		r.add(fdFinding{Rule: "history", Level: lvl, Title: "A reader held a snapshot open for up to " + fgDur(ep.Peak) + ", " + ep.words(),
			Detail: "The oldest read still running began reading " + fgDur(ep.Peak) + " before the end of this stretch, and every version of every document written since has to be kept for it: in the cache first, then in the history store." + hsGrowth(ep.i0, ep.i1) + " A long transaction, or a long query reading in a snapshot, does this; the cache fills with old versions and the server's own work slows (a first threshold: five minutes).",
			Action: "db.currentOp({\"transaction.timeOpenMicros\": {$gt: 300000000}}) or db.currentOp({secs_running: {$gt: 300}}) finds it; transactionLifetimeLimitSeconds (60 s by default) bounds transactions, maxTimeMS bounds queries.",
			From:   ep.From, To: ep.To, Breach: ep.Breach,
			Evidence: []fdRef{{Label: "seconds of history pinned by the oldest read", Expr: readExpr, Unit: "s"}, refVal("history store on disk", kHS, "bytes")}})
	}
	// Everything pinned: the oldest timestamp the engine may discard. 6.0 and 7.0 report both
	// figures alike; 8.x reports only the second.
	as, ol := secs(all), secs(old)
	allKey := kAll
	for i := range as {
		if o := at(ol, i); !math.IsNaN(o) && (math.IsNaN(as[i]) || o > as[i]) {
			as[i] = o
			allKey = kOld
		}
	}
	// A primary keeps minSnapshotHistoryWindowInSeconds (300 s by default) on purpose, so the
	// usual level of this capture is the floor and only what lies beyond it is held back.
	base := fgQuantile(as, g.mask, 0.1)
	if math.IsNaN(base) || base < 0 || base > 900 {
		base = 300
	}
	for _, ep := range g.episodes(as, g.mask, func(x float64) bool { return x-base >= 600 }, 60, 30) {
		lvl := "warn"
		if ep.Peak-base >= 3600 {
			lvl = "crit"
		}
		usual := ""
		if base >= 1 {
			usual = ", " + fgDur(base) + " of it the window this process keeps for snapshot reads on purpose (minSnapshotHistoryWindowInSeconds)"
		}
		r.add(fdFinding{Rule: "history", Level: lvl, Title: "The engine kept " + fgDur(ep.Peak) + " of history, " + fgDur(ep.Peak-base) + " beyond its usual, " + ep.words(),
			Detail: "The oldest timestamp the engine may discard was up to " + fgDur(ep.Peak) + " old" + usual + ", and every version written since was kept." + hsGrowth(ep.i0, ep.i1) + " On a replica set the majority commit point holds the rest: when a majority of the members is behind, or unreachable, nothing newer than what they have can be thrown away (a first threshold: ten minutes beyond the usual level).",
			Action: "Look at the members' lag and reachability over the same stretch; an arbiter in a set that has lost a data-bearing member keeps a majority that cannot acknowledge (the commit point stops), which is the usual way this grows for hours.",
			From:   ep.From, To: ep.To, Breach: ep.Breach,
			Evidence: []fdRef{{Label: "seconds of history pinned", Expr: fgQ(allKey) + " / 4294967296", Unit: "s"}, refVal("history store on disk", kHS, "bytes")}})
	}
}
