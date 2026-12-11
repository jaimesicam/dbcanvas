package main

// logsummary_mongo_cutoff.go — a member cut off from the rest of its set, and what that
// does to readings that take every member's word at face value.
//
// Measured on a three-member Percona Server for MongoDB 8.0 set (lab case
// live-mg-bad-practices): one member at a time was cut off with iptables (27017 in and out)
// for 45 s, three times. In each, the cut-off member reported every other member DOWN at the
// same moment they reported it DOWN, and it went on logging throughout (heartbeat failures,
// sync-source searches). Read naively that is three members down, or the two healthy members
// "frozen", and a secondary's isolation became "the set had no primary for 39 s" because the
// isolated secondary stopped seeing the primary. The set is the majority side.
//
// The same run showed the cost of chained replication: psmrs-3 was replicating from psmrs-2,
// not from the primary, so cutting off psmrs-2 — a secondary — stalled every w:majority
// write on a healthy primary for about 30 s, and three of them returned WriteConcernTimeout.

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// lsMongoCut is one member on the wrong side of a network cut.
type lsMongoCut struct {
	Src      int
	Node     string // short host name
	From, To float64
	Events   []lsEvent // the DOWN reports, both ways
}

// lsMongoMemberNames are the members the bundle has a log for, by short host name.
func lsMongoMemberNames(b *lsBundle) map[string]int {
	out := map[string]int{}
	for _, s := range b.Sources {
		if s.Engine != "" && s.Engine != "mongodb" {
			continue
		}
		out[lsMongoShortHost(lsNode(b, s.Idx))] = s.Idx
	}
	return out
}

// lsMongoCutOffs finds the members that were cut off from every other member: X reports all
// the others DOWN, all the others report X DOWN, within fifteen seconds of each other, and
// X kept logging while it lasted (a frozen member is silent; lsMongoFrozen reads those).
// Needs a log from every member; with fewer, a cut and a crash cannot be told apart.
func lsMongoCutOffs(b *lsBundle) []lsMongoCut {
	if !lsHasMongoRS(b) || lsHasMongos(b) {
		return nil
	}
	members := lsMongoMemberNames(b)
	if len(members) < 3 {
		return nil
	}
	var downs []lsEvent
	for _, e := range b.Events {
		if e.Code == "21216" && e.Peer != "" {
			downs = append(downs, e)
		}
	}
	name := func(src int) string { return lsMongoShortHost(lsNode(b, src)) }
	var out []lsMongoCut
	for x, xs := range members {
		covered := 0.0
		for _, d := range downs {
			if d.Src != xs || d.TS <= covered {
				continue
			}
			t0 := d.TS
			var evs []lsEvent
			from := t0
			// X reports every other member down.
			blamed := map[string]bool{}
			for _, o := range downs {
				if o.Src == xs && o.TS >= t0 && o.TS <= t0+15 {
					blamed[lsMongoShortHost(o.Peer)] = true
					evs = append(evs, o)
				}
			}
			// Every other member reports X down.
			blamedBy := map[string]bool{}
			for _, o := range downs {
				if o.Src != xs && lsMongoShortHost(o.Peer) == x && o.TS >= t0-15 && o.TS <= t0+15 {
					blamedBy[name(o.Src)] = true
					evs = append(evs, o)
					if o.TS < from {
						from = o.TS
					}
				}
			}
			all := true
			for m := range members {
				if m != x && (!blamed[m] || !blamedBy[m]) {
					all = false
				}
			}
			if !all {
				continue
			}
			// Until another member hears from X again.
			to := 0.0
			for _, o := range b.Events {
				if o.Src != xs && o.Code == "21215" && lsMongoShortHost(o.Peer) == x && o.TS > t0+1 {
					to = o.TS
					break
				}
			}
			if to == 0 {
				for _, o := range b.Events {
					if o.Src != xs && o.Code == "23974" && lsMongoShortHost(o.Peer) == x && o.TS > t0 {
						end := o.TS
						if o.EndTS > end {
							end = o.EndTS
						}
						if end > to {
							to = end
						}
					}
				}
			}
			if to <= t0 {
				continue
			}
			// X logged while it lasted: cut off, not frozen.
			alive := false
			for _, o := range b.Events {
				if o.Src == xs && o.TS > t0+2 && o.TS < to-2 {
					alive = true
					break
				}
			}
			if !alive {
				continue
			}
			sort.Slice(evs, func(i, j int) bool { return evs[i].TS < evs[j].TS })
			out = append(out, lsMongoCut{Src: xs, Node: lsNode(b, xs), From: from, To: to, Events: evs})
			covered = to
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].From < out[j].From })
	return out
}

// lsMongoCutView says whether event e is the cut-off member talking about the others during
// its own isolation: true for its DOWN and new-state reports about peers then.
func lsMongoCutView(cuts []lsMongoCut, e lsEvent) bool {
	if e.Code != "21216" && e.Code != "21215" && e.Code != "23974" {
		return false
	}
	for _, c := range cuts {
		if e.Src == c.Src && e.TS >= c.From-1 && e.TS <= c.To+5 {
			return true
		}
	}
	return false
}

// lsMongoAboutCut says whether e is another member's report about a member during its cut.
func lsMongoAboutCut(cuts []lsMongoCut, e lsEvent) bool {
	if e.Peer == "" {
		return false
	}
	for _, c := range cuts {
		if e.Src != c.Src && lsMongoShortHost(e.Peer) == lsMongoShortHost(c.Node) && e.TS >= c.From-15 && e.TS <= c.To+5 {
			return true
		}
	}
	return false
}

// lsMongoRoleAt is what member src was at ts, from its own transitions and its peers'
// reports about it: "primary", "secondary", or "". A window cut from a long-running set may
// hold no transition before ts; then the member's next own transition says what it was
// (its "from"), and a member that is not the known primary of the moment is a secondary.
func lsMongoRoleAt(b *lsBundle, src int, ts float64) string {
	if r := lsMongoRoleOwn(b, src, ts); r != "" {
		return r
	}
	for _, s := range b.Sources {
		if s.Idx != src && lsMongoRoleOwn(b, s.Idx, ts) == "primary" {
			return "secondary"
		}
	}
	return ""
}

func lsMongoRoleOwn(b *lsBundle, src int, ts float64) string {
	me := lsMongoShortHost(lsNode(b, src))
	role := ""
	for _, e := range b.Events {
		if e.TS > ts {
			break
		}
		var st string
		switch {
		case e.Code == "21358" && e.Src == src:
			st = e.State
		case e.Code == "21215" && e.Src != src && lsMongoShortHost(e.Peer) == me:
			switch {
			case strings.HasSuffix(e.Message, lsStatePrimaryM):
				st = lsStatePrimaryM
			case strings.HasSuffix(e.Message, lsStateSecondary):
				st = lsStateSecondary
			}
		}
		switch st {
		case lsStatePrimaryM:
			role = "primary"
		case lsStateSecondary:
			role = "secondary"
		}
	}
	if role != "" {
		return role
	}
	for _, e := range b.Events {
		if e.TS <= ts || e.Code != "21358" || e.Src != src {
			continue
		}
		switch e.From {
		case lsStatePrimaryM:
			return "primary"
		case lsStateSecondary:
			return "secondary"
		}
		return ""
	}
	// No transition of its own after ts either: a member that held one role throughout, as
	// the first peer report about it says.
	for _, e := range b.Events {
		if e.TS > ts && e.Code == "21215" && e.Src != src && lsMongoShortHost(e.Peer) == me {
			switch {
			case strings.HasSuffix(e.Message, lsStatePrimaryM):
				return "primary"
			case strings.HasSuffix(e.Message, lsStateSecondary):
				return "secondary"
			}
		}
	}
	return ""
}

// lsMongoClientApp reads the application name out of a "client metadata" record (51800):
// a backup or export tool names itself there, and on a small dataset that connection is the
// only line a mongodump leaves.
func lsMongoClientApp(r lsMongoRecord) string {
	raw, ok := r.Attr["doc"]
	if !ok {
		return ""
	}
	var doc struct {
		Application struct {
			Name string `json:"name"`
		} `json:"application"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return ""
	}
	return doc.Application.Name
}

// lsMongoTools are the client tools whose connections are worth an event.
var lsMongoTools = map[string]bool{"mongodump": true, "mongorestore": true, "mongoexport": true, "mongoimport": true}

const lsLabelMongoDumpClient = "A mongodump client connected"

// lsFindingMongoDumps — the mongodump runs in the window, and where they ran.
func lsFindingMongoDumps(b *lsBundle) []lsFinding {
	evs := lsPick(b, func(e lsEvent) bool { return e.Label == lsLabelMongoDumpClient })
	if len(evs) == 0 {
		return nil
	}
	// One run is a burst of connections from one member's log.
	type run struct {
		src      int
		from, to float64
	}
	var runs []run
	last := map[int]int{}
	for _, e := range evs {
		if i, ok := last[e.Src]; ok && e.TS-runs[i].to < 20 {
			runs[i].to = e.TS
			continue
		}
		runs = append(runs, run{e.Src, e.TS, e.TS})
		last[e.Src] = len(runs) - 1
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].from < runs[j].from })
	// Runs that started within ten seconds of each other ran at once.
	var lines []string
	onPrimary := 0
	for i := 0; i < len(runs); {
		j := i + 1
		for j < len(runs) && runs[j].from-runs[i].from < 10 {
			j++
		}
		var who []string
		roles := map[string]int{}
		for _, r := range runs[i:j] {
			role := lsMongoRoleAt(b, r.src, r.from)
			if role == "primary" {
				onPrimary++
			}
			roles[role]++
			w := lsNode(b, r.src)
			if role != "" {
				w += " (the " + role + ")"
			}
			who = append(who, w)
		}
		line := lsClock(runs[i].from) + " on " + strings.Join(who, " and ")
		if j-i > 1 {
			line += ", at once"
		}
		lines = append(lines, line)
		i = j
	}
	detail := fmt.Sprintf("%s. A dump that reads quickly leaves nothing in the server log but its connections, which name the tool: that is how these were found.", strings.Join(lines, "; "))
	if onPrimary > 0 {
		detail += " A dump on the primary reads every document through the cache the application is using."
	}
	return []lsFinding{{
		ID: "mongo-dumps", Sev: lsSevInfo, At: runs[0].from, Until: runs[len(runs)-1].to,
		Title:   fmt.Sprintf("mongodump ran %s", lsTimes(len(lines))),
		Detail:  detail,
		Advice:  "Measured in the lab on 1M documents (124 MB): each dump took about a second and no write waited more than half a second, whether it ran on the primary, on a secondary, on both secondaries at once, or on the primary and a secondary at once. On a dataset larger than the cache the cost is the reading: on a secondary it can leave that member behind, and if it is one of the majority every w:majority write on the primary waits for it. A dump of a secondary without --oplog is not a point-in-time copy of the set; for a consistent backup of a replica set use PBM.",
		Sources: lsSrcSet(evs), Events: lsEventNos(evs, 6),
	}}
}

// lsFindingMongoChainedStall — a secondary lost, and the secondary replicating through it
// with it, so the majority could not be counted.
func lsFindingMongoChainedStall(b *lsBundle) []lsFinding {
	if !lsHasMongoRS(b) || lsHasMongos(b) {
		return nil
	}
	members := lsMongoMemberNames(b)
	if len(members) < 3 {
		return nil
	}
	var out []lsFinding
	done := map[string]float64{}
	cuts := lsMongoCutOffs(b)
	for _, d := range b.Events {
		if d.Code != "21216" || d.Peer == "" || lsMongoCutView(cuts, d) {
			continue
		}
		x := lsMongoShortHost(d.Peer)
		xs, ok := members[x]
		if !ok || d.Src == xs || (done[x] != 0 && d.TS-done[x] < 120) {
			continue
		}
		// The loss is reported about ten seconds after it happens; what X was before that.
		if lsMongoRoleAt(b, xs, d.TS-15) != "secondary" {
			continue // a primary's loss is a failover, read elsewhere
		}
		// Who was replicating from X when it went?
		for y, ys := range members {
			if y == x || lsMongoRoleAt(b, ys, d.TS) != "secondary" {
				continue
			}
			src, chose := "", 0.0
			for _, e := range b.Events {
				if e.TS >= d.TS {
					break
				}
				if e.Src == ys && (e.Code == "21799" || e.Code == "3873117") && e.Peer != "" {
					src, chose = lsMongoShortHost(e.Peer), e.TS
				}
			}
			// A window cut from a running set may not hold the choice itself; what the member
			// does next says it too — it clears X as its source, or changes from X.
			if src != x {
				for _, e := range b.Events {
					if e.Src != ys || e.TS < d.TS-15 || e.TS > d.TS+60 {
						continue
					}
					if (e.Code == "21080" && lsMongoShortHost(e.Peer) == x) || (e.Code == "21088" && strings.HasPrefix(e.Message, x+" → ")) {
						src = x
						break
					}
				}
			}
			if src != x {
				continue
			}
			// When it switched away.
			switched := 0.0
			for _, e := range b.Events {
				if e.Src == ys && e.TS > d.TS-15 && (e.Code == "21799" || e.Code == "3873117") && e.Peer != "" && lsMongoShortHost(e.Peer) != x {
					switched = e.TS
					break
				}
			}
			if switched == 0 {
				continue
			}
			// The primary's majority writes that waited meanwhile.
			var waits []lsMongoWCWait
			pnode := ""
			for _, s := range b.Sources {
				if s.Mongo == nil || lsMongoRoleAt(b, s.Idx, d.TS) != "primary" {
					continue
				}
				pnode = lsNode(b, s.Idx)
				for _, w := range s.Mongo.WCWaits {
					if w.TS >= d.TS-20 && w.TS <= switched+30 && w.Ms >= 500 {
						waits = append(waits, w)
					}
				}
			}
			if len(waits) == 0 {
				continue
			}
			done[x] = d.TS
			first, lastW, longest, timedOut := waits[0].TS-float64(waits[0].Ms)/1000, waits[0].TS, int64(0), 0
			for _, w := range waits {
				if s := w.TS - float64(w.Ms)/1000; s < first {
					first = s
				}
				if w.TS > lastW {
					lastW = w.TS
				}
				if w.Ms > longest {
					longest = w.Ms
				}
				if w.TimedOut {
					timedOut++
				}
			}
			sev := lsSevWarn
			if timedOut > 0 || lastW-first > 10 {
				sev = lsSevBad
			}
			_ = chose
			detail := fmt.Sprintf("%s was replicating from %s, not from the primary (chained replication). When %s became unreachable — first reported at %s — %s stopped receiving the oplog, and did not choose another source until %s. Meanwhile %d w:majority write(s) on %s waited for other members, from %s to %s, the longest %s",
				y, x, x, lsClock(d.TS), y, lsClock(switched), len(waits), pnode, lsClock(first), lsClock(lastW), lsDur(float64(longest)/1000))
			if timedOut > 0 {
				detail += fmt.Sprintf("; %d reached their wtimeout and returned an error to the client", timedOut)
			}
			detail += fmt.Sprintf(" — although only one member of %d was out, and a majority was up the whole time.", len(members))
			cites := []lsEvent{d}
			if e := lsNear(b, switched, switched, func(e lsEvent) bool { return e.Src == ys && e.TS == switched }); e != nil {
				cites = append(cites, *e)
			}
			out = append(out, lsFinding{
				ID: "mongo-chained-stall", Sev: sev, At: first, Until: lastW,
				Title:   fmt.Sprintf("Losing one secondary stalled w:majority writes for %s: %s was replicating through it", lsDur(lastW-first), y),
				Detail:  detail,
				Advice:  "With chaining allowed (settings.chainingAllowed, the default) a secondary may follow another secondary, and losing the one in the middle takes both out of the majority until the second re-selects a source — measured in the lab at about 30 s, with writes timing out on a healthy primary. In a three-member set whose writes use w:majority, set chainingAllowed:false so every secondary follows the primary, and give majority writes a wtimeout and a retry. rs.status().members[].syncSourceHost shows the tree.",
				Sources: lsSrcSet(cites), Events: lsEventNos(cites, 4),
			})
		}
	}
	return out
}

// lsMongoSrcOf is the mongod source of a member, by node name; -1 when there is none.
func lsMongoSrcOf(b *lsBundle, node string) int {
	for _, s := range b.Sources {
		if s.Engine == pktEngineMongoDB && lsMongoShortHost(lsNode(b, s.Idx)) == lsMongoShortHost(node) {
			return s.Idx
		}
	}
	return -1
}

const lsLabelMongoConnRefused = "Connection refused: too many open connections"

// lsFindingMongoConnLimit — clients turned away at net.maxIncomingConnections. Measured on
// PSMDB 8.3 (lab-mgx, 2026-12-11): maxIncomingConnections 200, 400 clients each holding a
// connection 20 s: 92 got in, the rest were refused — 410 refusals in the log, the shell's
// own retries included.
func lsFindingMongoConnLimit(b *lsBundle) []lsFinding {
	ev := lsPick(b, func(e lsEvent) bool { return e.Label == lsLabelMongoConnRefused })
	if len(ev) == 0 {
		return nil
	}
	n := 0
	bySrc := map[int]int{}
	last := 0.0
	for _, e := range ev {
		k := e.Repeat
		if k < 1 {
			k = 1
		}
		n += k
		bySrc[e.Src] += k
		if lsEndOf(e) > last {
			last = lsEndOf(e)
		}
	}
	var parts []string
	for _, s := range b.Sources {
		if c := bySrc[s.Idx]; c > 0 {
			parts = append(parts, fmt.Sprintf("%s refused %d", lsNode(b, s.Idx), c))
		}
	}
	return []lsFinding{{
		ID: "mongo-conn-limit", Sev: lsSevBad, At: ev[0].TS, Until: last,
		Title:   fmt.Sprintf("%d connection(s) refused at the connection limit", n),
		Detail:  fmt.Sprintf("Between %s and %s %s: net.maxIncomingConnections was full. Clients already connected were served normally; new ones were closed at once, which a driver reports as a network error rather than as a limit.", lsClock(ev[0].TS), lsClock(last), strings.Join(parts, ", ")),
		Advice:  "Each driver keeps a pool per mongos/mongod per application instance, so the count is instances × maxPoolSize, plus monitoring connections. Cap maxPoolSize in the connection string rather than raising the server's limit, which only moves the problem to memory (about 1 MB per connection).",
		Sources: lsSrcSet(ev), Events: lsEventNos(ev, 4),
	}}
}
