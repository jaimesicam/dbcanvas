package main

// pktchain_mongomig.go — a MongoDB chunk migration as one derived chain (spec 6.4), as the
// MongoDB lab of 2026-12-19 measured it (dbcanvas-notes/packets-lab-2026-12-19/mongodb,
// FINDINGS.md section 2, implementation note 3):
//
//	client → mongos      moveRange {min, max, toShard}
//	mongos → config      _configsvrMoveRange (same bounds)
//	config → donor       _shardsvrMoveRange (same bounds)
//	donor → recipient    _recvChunkStart {sessionId}, _recvChunkStatus, _recvChunkCommit,
//	                     _recvChunkReleaseCritSec
//	recipient → donor    _migrateClone, _transferMods, _getNextSessionMods {sessionId}
//	donor → config       _configsvrCommitChunkMigration {migratedChunk {min, max}}
//
// The commands between the shards share the migration's sessionId ("rs1_rs2_<oid>"); the
// others name the chunk by its bounds and namespace. The chain lists them all, with the
// donor, the recipient, the chunk, each phase's time, and the config server's commit.
//
// A router that did not take part keeps the old routing: its next command on the
// collection goes to the donor, which answers StaleConfig; the router refreshes
// (pktRuleMongoStaleRefresh) and retries on the recipient. That StaleConfig, the refresh and
// the retry are added to the migration's chain: the first StaleConfig for the collection
// after the commit, by namespace and order (nothing on the wire names the migration).

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

func init() {
	pktChainBuilders = append(pktChainBuilders, pktBuildMongoMigrationChains)
}

// pktMigration is what a migration chain found.
type pktMigration struct {
	NS        string `json:"ns"`
	Chunk     string `json:"chunk,omitempty"`
	Session   string `json:"session,omitempty"`
	FromShard string `json:"fromShard,omitempty"`
	ToShard   string `json:"toShard,omitempty"`
	Donor     string `json:"donor,omitempty"`
	Recipient string `json:"recipient,omitempty"`
	Router    string `json:"router,omitempty"`
	Config    string `json:"config,omitempty"` // the config server that committed it
	// CommitAt is when the config server answered the commit: from then on the routing
	// tables say the chunk is on the recipient.
	CommitAt float64     `json:"commitAt,omitempty"`
	CommitMS float64     `json:"commitMs,omitempty"`
	Phases   []pktPhase  `json:"phases"`
	Stale    []pktStaled `json:"stale,omitempty"`
	Missing  string      `json:"missing,omitempty"`
}

// pktPhase is one step of a migration: its commands, who answered them, and their time.
type pktPhase struct {
	Name     string  `json:"name"`
	Command  string  `json:"command"`
	Host     string  `json:"host"` // who answered
	Count    int     `json:"count"`
	Start    float64 `json:"start"`
	End      float64 `json:"end"`
	MS       float64 `json:"ms"`
	Outcome  string  `json:"outcome"`
	Exchange int     `json:"exchange"` // the first
}

// pktStaled is a router's StaleConfig after the migration, its refresh and its retry.
type pktStaled struct {
	Stale     int     `json:"stale"`             // the attempt the old owner refused
	Refresh   int     `json:"refresh,omitempty"` // -1 when not in the capture
	Retry     int     `json:"retry,omitempty"`   // -1 when not in the capture
	Router    string  `json:"router"`
	At        float64 `json:"at"`
	AfterMS   float64 `json:"afterMs"` // after the config server's commit
	Link      string  `json:"link"`
	Strength  string  `json:"strength"`
	RetryHost string  `json:"retryHost,omitempty"`
}

// pktMigPhases are the phases in the order they run: name, commands.
var pktMigPhases = []struct{ name, cmds string }{
	{"request", "moveRange moveChunk"},
	{"config server", "_configsvrMoveRange"},
	{"donor", "_shardsvrMoveRange"},
	{"start on the recipient", "_recvChunkStart"},
	{"clone", "_migrateClone"},
	{"catch-up", "_transferMods _getNextSessionMods"},
	{"wait for steady state", "_recvChunkStatus"},
	{"recipient commit", "_recvChunkCommit"},
	{"config commit", "_configsvrCommitChunkMigration"},
	{"release critical section", "_recvChunkReleaseCritSec"},
	{"abort", "_recvChunkAbort"},
}

// pktMigWindowS is how far apart the commands of one migration may be: a large chunk's
// clone takes minutes; two migrations of the same chunk bounds rarely follow that closely.
const pktMigWindowS = 600.0

func pktBuildMongoMigrationChains(m *pktModel) {
	type cmd struct {
		x            *pktExchange
		session, rng string
		ns, from, to string
	}
	var cmds []*cmd
	for _, x := range m.Exchanges {
		if x.Kind != "command" || !mongoMigrationCommands[x.Command] {
			continue
		}
		k := m.exKeys(x, true)
		cmds = append(cmds, &cmd{x: x, session: k["mig.session"], rng: k["mig.range"], ns: m.mongoExNS(x),
			from: k["mig.from"], to: k["mig.to"]})
	}
	if len(cmds) == 0 {
		return
	}
	sort.Slice(cmds, func(i, j int) bool { return cmds[i].x.Start < cmds[j].x.Start })
	type group struct {
		cmds       []*cmd
		session    string
		ns, rng    string
		start, end float64
	}
	var groups []*group
	bySession := map[string]*group{}
	used := map[int]bool{}
	for _, c := range cmds {
		if c.session == "" || strings.Contains(c.session, ",") {
			continue
		}
		g := bySession[c.session]
		if g == nil {
			g = &group{session: c.session, start: c.x.Start, end: c.x.End}
			bySession[c.session] = g
			groups = append(groups, g)
		}
		g.cmds = append(g.cmds, c)
		used[c.x.ID] = true
	}
	for _, g := range groups {
		for _, c := range g.cmds {
			if g.ns == "" || strings.HasPrefix(g.ns, "admin") {
				g.ns = c.ns
			}
			if g.rng == "" {
				g.rng = c.rng
			}
			g.start, g.end = math.Min(g.start, c.x.Start), math.Max(g.end, c.x.End)
		}
	}
	// The commands that name the chunk by its bounds join the session that moved it; the
	// ones with no session in the capture (only the router's or the config server's tap)
	// make a migration of their own.
	for _, c := range cmds {
		if used[c.x.ID] || c.rng == "" {
			continue
		}
		var best *group
		for _, g := range groups {
			if g.ns != c.ns || (g.rng != "" && g.rng != c.rng) {
				continue
			}
			if c.x.Start > g.end+pktMigWindowS || c.x.End < g.start-pktMigWindowS {
				continue
			}
			// The commands that name the chunk run around the session: the request and the
			// config server's command before it and over it, the commit inside it.
			if best == nil || abs(c.x.Start-g.start) < abs(c.x.Start-best.start) {
				best = g
			}
		}
		if best == nil {
			best = &group{ns: c.ns, rng: c.rng, start: c.x.Start, end: c.x.End}
			groups = append(groups, best)
		}
		best.cmds = append(best.cmds, c)
		best.start, best.end = math.Min(best.start, c.x.Start), math.Max(best.end, c.x.End)
		used[c.x.ID] = true
	}
	sort.SliceStable(groups, func(i, j int) bool { return groups[i].start < groups[j].start })
	var chains []*pktChain
	for _, g := range groups {
		mg := &pktMigration{NS: g.ns, Session: g.session, Chunk: strings.ReplaceAll(g.rng, ";", ",")}
		byCmd := map[string][]*pktExchange{}
		var exs []int
		for _, c := range g.cmds {
			byCmd[c.x.Command] = append(byCmd[c.x.Command], c.x)
			mg.FromShard = pktOr(mg.FromShard, c.from)
			mg.ToShard = pktOr(mg.ToShard, c.to)
		}
		first := func(names ...string) *pktExchange {
			for _, n := range names {
				if l := byCmd[n]; len(l) > 0 {
					return l[0]
				}
			}
			return nil
		}
		// Who is who, from whichever commands the capture holds.
		if x := first("_recvChunkStart", "_recvChunkCommit", "_recvChunkStatus", "_recvChunkReleaseCritSec", "_recvChunkAbort"); x != nil {
			mg.Donor, mg.Recipient = m.name(x.Client), m.name(x.Server)
		} else if x := first("_migrateClone", "_transferMods", "_getNextSessionMods"); x != nil {
			mg.Donor, mg.Recipient = m.name(x.Server), m.name(x.Client)
		}
		if mg.Donor == "" {
			if x := first("_shardsvrMoveRange"); x != nil {
				mg.Donor = m.name(x.Server)
			} else if x := first("_configsvrCommitChunkMigration"); x != nil {
				mg.Donor = m.name(x.Client)
			}
		}
		if x := first("moveRange", "moveChunk"); x != nil {
			mg.Router = m.name(x.Server) + ":" + strconv.Itoa(pktPortOf(x.Server))
		} else if x := first("_configsvrMoveRange"); x != nil {
			mg.Router = m.name(x.Client)
		}
		if x := first("_configsvrCommitChunkMigration"); x != nil {
			mg.Config, mg.CommitAt, mg.CommitMS = m.name(x.Server), x.End, (x.End-x.Start)*1000
		}
		outcome := "ok"
		for _, ph := range pktMigPhases {
			var list []*pktExchange
			for _, n := range strings.Fields(ph.cmds) {
				list = append(list, byCmd[n]...)
			}
			if len(list) == 0 {
				continue
			}
			sort.Slice(list, func(i, j int) bool { return list[i].Start < list[j].Start })
			var names []string
			for _, x := range list {
				if !pktStrIn(names, x.Command) {
					names = append(names, x.Command)
				}
			}
			p := pktPhase{Name: ph.name, Command: strings.Join(names, ", "), Host: m.name(list[0].Server), Count: len(list),
				Start: list[0].Start, End: list[0].End, Outcome: "ok", Exchange: list[0].ID}
			for _, x := range list {
				p.End = math.Max(p.End, x.End)
				switch x.Outcome {
				case "error":
					p.Outcome = "error"
				case "ok":
				default:
					if p.Outcome == "ok" {
						p.Outcome = "open"
					}
				}
				exs = append(exs, x.ID)
			}
			p.MS = (p.End - p.Start) * 1000
			if p.Outcome == "error" || ph.name == "abort" {
				outcome = "error"
			} else if p.Outcome == "open" && outcome == "ok" {
				outcome = "open"
			}
			mg.Phases = append(mg.Phases, p)
		}
		var miss []string
		if mg.Session == "" {
			miss = append(miss, "the commands between the shards (a donor or recipient tap)")
		}
		if mg.Config == "" {
			miss = append(miss, "the config server's commit (the donor's or a config server's tap)")
		}
		if mg.Router == "" {
			miss = append(miss, "the request (the router's tap)")
		}
		mg.Missing = strings.Join(miss, "; ")
		// The root: the request when it is in the capture, else the earliest command.
		root := -1
		for _, n := range []string{"moveRange", "moveChunk", "_configsvrMoveRange", "_shardsvrMoveRange"} {
			if x := first(n); x != nil {
				root = x.ID
				break
			}
		}
		sort.Slice(exs, func(i, j int) bool { return m.Exchanges[exs[i]].Start < m.Exchanges[exs[j]].Start })
		if root < 0 {
			root = exs[0]
		}
		members := []int{root}
		for _, id := range exs {
			members = append(members, m.subtree(id)...)
		}
		end := g.end
		for _, id := range members {
			if x := m.Exchanges[id]; x.Blocking {
				end = math.Max(end, x.End)
			}
		}
		c := m.addDerivedChain("migration", members, g.start, end, outcome)
		c.Proto = "MongoDB"
		c.Migration = mg
		c.Episode = &pktEpisode{Engine: "MongoDB", Group: mg.NS, Detail: "chunk " + pktOr(mg.Chunk, "(bounds not in the capture)"),
			Replicas: pktNonEmpty(mg.Donor, mg.Recipient), Missing: mg.Missing}
		c.Label = m.migrationLabel(mg)
		chains = append(chains, c)
	}
	// The StaleConfig that followed each migration: the first ones for its collection after
	// its commit and before the next migration of the collection committed.
	for i, c := range chains {
		mg := c.Migration
		from := mg.CommitAt
		if from == 0 {
			from = c.Start
		}
		until := 0.0
		for _, o := range chains[i+1:] {
			if o.Migration.NS == mg.NS {
				until = pktOrF(o.Migration.CommitAt, o.Start)
				break
			}
		}
		seenRouter := map[string]bool{}
		for _, x := range m.Exchanges {
			if !pktMongoIsStale(x) || m.mongoExNS(x) != mg.NS || x.Start < from || (until > 0 && x.Start >= until) {
				continue
			}
			router := m.name(x.Client)
			if seenRouter[x.Client] {
				continue // a router refreshes once; a second stale answer is another story
			}
			seenRouter[x.Client] = true
			st := pktStaled{Stale: x.ID, Refresh: -1, Retry: -1, Router: router, At: x.Start, AfterMS: (x.Start - from) * 1000,
				Link: "by namespace and order: the first StaleConfig for " + mg.NS + " from this router after the commit", Strength: "weak"}
			add := []int{x.ID}
			if x.Parent >= 0 {
				cl := m.Exchanges[x.Parent]
				if cl.Kind == "command" {
					add = append(add, cl.ID)
					st.Router = m.name(cl.Server) + ":" + strconv.Itoa(pktPortOf(cl.Server))
					for _, id := range cl.Children {
						y := m.Exchanges[id]
						switch {
						case y.Link != nil && strings.HasPrefix(y.Link.Rule, "named: StaleConfig refresh") && st.Refresh < 0:
							st.Refresh = y.ID
							add = append(add, m.subtree(y.ID)...)
						case y.ID != x.ID && y.Kind == "command" && y.Start >= x.End && y.Command == x.Command && st.Retry < 0:
							st.Retry, st.RetryHost = y.ID, m.name(y.Server)
							add = append(add, m.subtree(y.ID)...)
						}
					}
				}
			}
			if mg.Donor != "" && m.name(x.Server) == mg.Donor {
				// The refusing shard is the one the chunk left: that is what this migration
				// changed, so the link is as good as order and namespace can make it.
				st.Strength = "strong"
				st.Link = fmt.Sprintf("by namespace and owner: %s, the donor, refused %s for %s after the commit", mg.Donor, x.Command, mg.NS)
			}
			mg.Stale = append(mg.Stale, st)
			for _, id := range add {
				if !pktIntIn(c.members, id) {
					c.members = append(c.members, id)
				}
			}
			c.Exchanges = len(c.members)
			for _, id := range add {
				if y := m.Exchanges[id]; y.Blocking && y.End > c.End {
					c.End = y.End
				}
			}
			c.DurMS = (c.End - c.Start) * 1000
		}
		sort.SliceStable(c.members, func(a, b int) bool { return m.Exchanges[c.members[a]].Start < m.Exchanges[c.members[b]].Start })
		c.Summary = m.migrationSummary(c, mg)
	}
}

func (m *pktModel) migrationLabel(mg *pktMigration) string {
	s := "Chunk migration of " + mg.NS
	if mg.Chunk != "" {
		s += " " + mg.Chunk
	}
	side := func(shard, host string) string {
		switch {
		case shard != "" && host != "":
			return fmt.Sprintf("%s (%s)", shard, host)
		case host != "":
			return host
		}
		return pktOr(shard, "?")
	}
	if mg.Donor != "" || mg.FromShard != "" || mg.Recipient != "" || mg.ToShard != "" {
		s += fmt.Sprintf(" from %s to %s", side(mg.FromShard, mg.Donor), side(mg.ToShard, mg.Recipient))
	}
	return s
}

func (m *pktModel) migrationSummary(c *pktChain, mg *pktMigration) string {
	var parts []string
	for _, p := range mg.Phases {
		n := ""
		if p.Count > 1 {
			n = fmt.Sprintf(" ×%d", p.Count)
		}
		s := fmt.Sprintf("%s (%s%s on %s) %s ms", p.Name, p.Command, n, p.Host, pktNum(p.MS))
		if p.Outcome != "ok" {
			s += ", " + p.Outcome
		}
		parts = append(parts, s)
	}
	out := fmt.Sprintf("%s: %s.", m.migrationLabel(mg), strings.Join(parts, "; "))
	if mg.Config != "" {
		out += fmt.Sprintf(" The config server %s committed the new owner at %s (%s ms).", mg.Config, pktWallClock(mg.CommitAt), pktNum(mg.CommitMS))
	}
	for _, st := range mg.Stale {
		s := fmt.Sprintf(" Router %s still had the old routing %s ms after the commit: %s answered StaleConfig", st.Router, pktNum(st.AfterMS), m.name(m.Exchanges[st.Stale].Server))
		if st.Refresh >= 0 {
			r := m.Exchanges[st.Refresh]
			s += fmt.Sprintf(", it refreshed from %s in %s ms", m.name(r.Server), pktNum((r.End-r.Start)*1000))
		}
		if st.Retry >= 0 {
			s += fmt.Sprintf(" and retried on %s (%s)", st.RetryHost, m.Exchanges[st.Retry].Outcome)
		}
		s += fmt.Sprintf(" — linked %s (%s).", st.Link, st.Strength)
		out += s
	}
	if mg.Missing != "" {
		out += " Not in the capture: " + mg.Missing + "."
	}
	return out
}

func pktNonEmpty(ss ...string) []string {
	var out []string
	for _, s := range ss {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func pktIntIn(l []int, v int) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

func pktOrF(v, def float64) float64 {
	if v != 0 {
		return v
	}
	return def
}

func pktStrIn(l []string, v string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}
