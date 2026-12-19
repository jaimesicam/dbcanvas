package main

// pktchain_cluster.go — elections and failovers as chains (spec 6.4, 8.11), from the
// packets labs of 2026-12-19 (dbcanvas-notes/packets-lab-2026-12-19/*/FINDINGS.md).
//
// An election is not one request and its answer: one member notices the leader is
// gone, a candidate asks for votes, the others answer, the winner announces itself, and
// the clients find it. Each engine says this on the wire in its own words:
//
//	MongoDB   replSetStepUp (planned), replSetRequestVotes {dryRun, term} → voteGranted,
//	          heartbeat replies "state PRIMARY, term T", hello "PRIMARY" pushed to monitors
//	Valkey    cluster bus FAIL → FAILOVER_AUTH_REQUEST (currentEpoch E) → FAILOVER_AUTH_ACK
//	cluster   (E) → PONG with configEpoch E claiming the slots → UPDATE to the old primary;
//	          clients' MOVED to the new node
//	Sentinel  is-master-down-by-addr … 0 (asking) → [1 * 0] (ODOWN) → … <epoch> <runid>
//	          (vote request) → [1 <runid> <epoch>] (vote) → MULTI SLAVEOF NO ONE … EXEC;
//	          clients' get-master-addr-by-name changes
//	Patroni   etcd watch DELETE …/leader (lease expired, revision R) or the leader's own
//	          release txn → kv/txn create_revision=0 put leader (the race) → watch PUT
//	          leader → REST GET /primary 200 from the winner
//
// Each episode becomes two derived chains: "election" (who noticed, who voted, who won,
// from the notice to the win) and "failover" (from the first client failure or the
// notice to the first client write that succeeded after the win: the outage clients
// saw). The exchanges stay in their own chains; the derived chain lists them.
//
// Link rules (named, strong), registered before the window rule:
//
//	named: replSetStepUp target  a candidate's replSetRequestVotes under the stepUp that
//	                             asked it to stand
//	named: failover epoch        a FAILOVER_AUTH_ACK under the REQUEST of the same epoch
//	                             from the node it was sent to
//	named: Sentinel leader       SLAVEOF NO ONE under the vote request of the Sentinel
//	                             that the others voted for

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

func init() {
	pktAddLinkRule(pktLinkRule{Name: "named: replSetStepUp target", Strength: "strong", Apply: pktRuleMongoStepUp})
	pktAddLinkRule(pktLinkRule{Name: "named: failover epoch", Strength: "strong", Apply: pktRuleValkeyFailoverEpoch})
	pktAddLinkRule(pktLinkRule{Name: "named: Sentinel leader", Strength: "strong", Apply: pktRuleSentinelLeader})
	pktChainBuilders = append(pktChainBuilders, pktBuildElectionChains)
}

// pktVote is one answer to a candidate (or, for Patroni, one member's try at the key).
type pktVote struct {
	Voter   string  `json:"voter"`
	At      float64 `json:"at"`
	Granted bool    `json:"granted"`
	DryRun  bool    `json:"dryRun,omitempty"`
	Note    string  `json:"note,omitempty"`
}

// pktEpisode is what a derived chain found: the election's actors and times, or a
// commit's replicas, a route's targets, a sync's kind.
type pktEpisode struct {
	Engine    string    `json:"engine"`
	Group     string    `json:"group,omitempty"` // replica set, master name, cluster key prefix
	Planned   bool      `json:"planned,omitempty"`
	NoticedAt float64   `json:"noticedAt,omitempty"`
	Noticed   string    `json:"noticed,omitempty"`
	OldLeader string    `json:"oldLeader,omitempty"`
	Candidate string    `json:"candidate,omitempty"`
	Term      string    `json:"term,omitempty"`
	Votes     []pktVote `json:"votes,omitempty"`
	Winner    string    `json:"winner,omitempty"`
	WonAt     float64   `json:"wonAt,omitempty"`
	Won       string    `json:"won,omitempty"`
	// Clients: when and how the clients found the new leader; the outage is from the
	// first client attempt that failed to the first write that succeeded after the win.
	ClientsAt  float64 `json:"clientsAt,omitempty"`
	Clients    string  `json:"clients,omitempty"`
	OutageMS   float64 `json:"outageMs,omitempty"`
	OutageFrom float64 `json:"outageFrom,omitempty"`
	OutageTo   float64 `json:"outageTo,omitempty"`
	// Missing says what the capture lacks to tell the rest (which tap, which port).
	Missing string `json:"missing,omitempty"`
	// Commits, routes, syncs.
	Replicas []string `json:"replicas,omitempty"`
	Detail   string   `json:"detail,omitempty"`

	winnerIP, oldIP string
	members         map[string]bool // hosts in the election traffic
	pkts            []int           // packets (indices) the episode rests on
	notes           []string
}

func (e *pktEpisode) add(i int) { e.pkts = append(e.pkts, i) }

// vote records a voter's first answer of a kind (a dry run and the real vote are two);
// a repeat only adds its packet.
func (e *pktEpisode) vote(v pktVote) {
	for _, o := range e.Votes {
		if o.Voter == v.Voter && o.DryRun == v.DryRun {
			return
		}
	}
	if e.WonAt > 0 && v.At > e.WonAt {
		v.Note = pktOr(v.Note, "after the win")
	}
	e.Votes = append(e.Votes, v)
}

func (e *pktEpisode) member(ip string) {
	if e.members == nil {
		e.members = map[string]bool{}
	}
	if ip != "" {
		e.members[ip] = true
	}
}

// pktPkt is a packet by index.
func (m *pktModel) pktAt(i int) *pktPacket { return &m.in.D.Packets[i] }

// exOfFrame is the exchange that holds a frame, -1 for none.
func (m *pktModel) exOfFrame(no int) int {
	if no < 0 || no >= len(m.frameEx) {
		return -1
	}
	return m.frameEx[no]
}

// pktIsData is a packet that carries a message (not a bare TCP segment).
func pktIsData(p *pktPacket) bool {
	return p.PayloadLen > 0 && p.Proto != "TCP" && p.Info != "" && !strings.HasPrefix(p.Info, "[ACK")
}

// nameOrIP names an IP by its node label.
func (m *pktModel) nameOrIP(ip string) string {
	if ip == "" {
		return ""
	}
	return m.name(ip)
}

// ---------------------------------------------------------------- link rules

// pktRuleMongoStepUp: the stepping-down primary sends replSetStepUp to its successor,
// which then asks for votes.
func pktRuleMongoStepUp(m *pktModel) {
	var ups, votes []*pktExchange
	for _, x := range m.Exchanges {
		switch x.Command {
		case "replSetStepUp":
			ups = append(ups, x)
		case "replSetRequestVotes":
			votes = append(votes, x)
		}
	}
	for _, v := range votes {
		if v.Link != nil {
			continue
		}
		for _, u := range ups {
			if m.host(u.Server) == m.host(v.Client) && v.Start >= u.Start && v.Start <= u.End+0.5 {
				m.link(v.ID, u.ID, pktLink{Rule: "named: replSetStepUp target", Strength: "strong",
					Why: fmt.Sprintf("%s asked %s to step up; this is %s standing for primary", m.name(u.Client), m.name(u.Server), m.name(v.Client))})
				break
			}
		}
	}
}

var reBusMsg = regexp.MustCompile(`(FAIL|FAILOVER_AUTH_REQUEST|FAILOVER_AUTH_ACK|UPDATE|PONG|PING|MFSTART|MEET) from ([0-9a-f]+)…?(, replica of ([0-9a-f]+)…?|, replica|, claims (\d+) slot\(s\))?, epoch (\d+)/(\d+)`)

// pktBusMsg is one cluster-bus message read from a packet's summary.
type pktBusMsg struct {
	typ, sender, primaryOf string
	slots                  int
	current, config        uint64
}

func pktBusMsgs(p *pktPacket) []pktBusMsg {
	if !strings.HasPrefix(p.Proto, "Valkey/bus") {
		return nil
	}
	var out []pktBusMsg
	for _, s := range reBusMsg.FindAllStringSubmatch(p.Info, -1) {
		b := pktBusMsg{typ: s[1], sender: s[2], primaryOf: s[4]}
		b.slots, _ = strconv.Atoi(s[5])
		b.current, _ = strconv.ParseUint(s[6], 10, 64)
		b.config, _ = strconv.ParseUint(s[7], 10, 64)
		out = append(out, b)
	}
	return out
}

// pktRuleValkeyFailoverEpoch: a primary's FAILOVER_AUTH_ACK for epoch E answers the
// REQUEST for E from the node it is sent to.
func pktRuleValkeyFailoverEpoch(m *pktModel) {
	type req struct {
		ex    int
		host  string
		epoch uint64
	}
	var reqs []req
	for i := range m.in.D.Packets {
		p := m.pktAt(i)
		for _, b := range pktBusMsgs(p) {
			if b.typ == "FAILOVER_AUTH_REQUEST" {
				if ex := m.exOfFrame(p.No); ex >= 0 {
					reqs = append(reqs, req{ex, pktHostOf(p.Src), b.current})
				}
			}
		}
	}
	if len(reqs) == 0 {
		return
	}
	for i := range m.in.D.Packets {
		p := m.pktAt(i)
		for _, b := range pktBusMsgs(p) {
			if b.typ != "FAILOVER_AUTH_ACK" {
				continue
			}
			ex := m.exOfFrame(p.No)
			if ex < 0 || m.Exchanges[ex].Link != nil || m.Exchanges[ex].Kind == "connection" {
				continue
			}
			for _, r := range reqs {
				if r.host == pktHostOf(p.Dst) && r.epoch == b.current && r.ex != ex {
					m.link(ex, r.ex, pktLink{Rule: "named: failover epoch", Strength: "strong",
						Why: fmt.Sprintf("%s voted for %s's promotion in epoch %d, the epoch of its FAILOVER_AUTH_REQUEST", m.name(p.Src), m.name(p.Dst), b.current)})
					break
				}
			}
		}
	}
}

var (
	reSentinelAsk   = regexp.MustCompile(`SENTINEL is-master-down-by-addr (\S+) (\d+) (\d+)`)
	reSentinelReply = regexp.MustCompile(`SENTINEL → \[(\d) "([^"]*)" (\d+)\]`)
	reSentinelAddr  = regexp.MustCompile(`SENTINEL → \["([^"]+)" "(\d+)"\]`)
)

// pktSentinelVote is one is-master-down-by-addr and its answer.
type pktSentinelVote struct {
	asker, answerer string // hosts
	master          string
	epoch           int
	down            bool
	leader          string // run id voted for, "*" for none
	at, answered    float64
	req, resp       int // packet indices
}

func (m *pktModel) sentinelVotes() []pktSentinelVote {
	var out []pktSentinelVote
	open := map[int]int{} // stream → index in out awaiting an answer
	for i := range m.in.D.Packets {
		p := m.pktAt(i)
		if p.Stream < 0 || !strings.HasPrefix(p.Proto, "Valkey") {
			continue
		}
		if s := reSentinelAsk.FindStringSubmatch(p.Info); s != nil && p.Dir == "c2s" {
			e, _ := strconv.Atoi(s[3])
			out = append(out, pktSentinelVote{asker: pktHostOf(p.Src), answerer: pktHostOf(p.Dst), master: s[1] + ":" + s[2],
				epoch: e, at: p.TSUnix, req: i, resp: -1})
			open[p.Stream] = len(out) - 1
			continue
		}
		if s := reSentinelReply.FindStringSubmatch(p.Info); s != nil && p.Dir == "s2c" {
			k, ok := open[p.Stream]
			if !ok {
				continue
			}
			delete(open, p.Stream)
			v := &out[k]
			v.down, v.leader, v.answered, v.resp = s[1] == "1", s[2], p.TSUnix, i
		}
	}
	return out
}

// pktRuleSentinelLeader: the Sentinel the others voted for sends SLAVEOF NO ONE.
func pktRuleSentinelLeader(m *pktModel) {
	votes := m.sentinelVotes()
	if len(votes) == 0 {
		return
	}
	leaders := map[string]int{} // asker host → its vote request exchange that got a vote
	for _, v := range votes {
		if v.epoch > 0 && v.leader != "" && v.leader != "*" {
			if ex := m.exOfFrame(m.pktAt(v.req).No); ex >= 0 {
				if _, ok := leaders[v.asker]; !ok {
					leaders[v.asker] = ex
				}
			}
		}
	}
	for _, x := range m.Exchanges {
		if x.Link != nil || x.Kind != "command" {
			continue
		}
		text := x.Label + " " + strings.Join(x.Parts, " ")
		if p := m.firstPacket(x); p != nil {
			text += " " + p.Info
		}
		if !strings.Contains(strings.ToUpper(text), "OF NO ONE") {
			continue
		}
		if ex, ok := leaders[m.host(x.Client)]; ok && ex != x.ID {
			m.link(x.ID, ex, pktLink{Rule: "named: Sentinel leader", Strength: "strong",
				Why: fmt.Sprintf("the other Sentinels voted for %s's Sentinel; as leader it promoted %s", m.name(x.Client), m.name(x.Server))})
		}
	}
}

// ---------------------------------------------------------------- episodes

func pktBuildElectionChains(m *pktModel) {
	if m.in.D == nil {
		return
	}
	var eps []*pktEpisode
	eps = append(eps, m.mongoElections()...)
	eps = append(eps, m.valkeyClusterElections()...)
	eps = append(eps, m.sentinelElections()...)
	eps = append(eps, m.patroniElections()...)
	sort.SliceStable(eps, func(i, j int) bool { return eps[i].start() < eps[j].start() })
	for _, e := range eps {
		m.clientOutage(e)
		m.addEpisodeChains(e)
	}
}

func (e *pktEpisode) start() float64 {
	s := e.NoticedAt
	for _, v := range e.Votes {
		if s == 0 || (v.At > 0 && v.At < s) {
			s = v.At
		}
	}
	if s == 0 {
		s = e.WonAt
	}
	return s
}

// ---------------------------------------------------------------- MongoDB

var (
	reMongoVoteReq  = regexp.MustCompile(`replSetRequestVotes \S+ — .*dryRun: (true|false), term: (\d+)`)
	reMongoVoteResp = regexp.MustCompile(`replSetRequestVotes → term: (\d+), voteGranted: (true|false)`)
	reMongoHBResp   = regexp.MustCompile(`replSetHeartbeat → state (\w+), term (\d+)`)
	reMongoSet      = regexp.MustCompile(`set ([\w.-]+)`)
	reMongoPrimIs   = regexp.MustCompile(`primary is ([^\s:,]+)`)
)

func pktMongoHelloReply(p *pktPacket) bool {
	return p.Dir == "s2c" && strings.HasPrefix(p.Proto, "MongoDB") && (strings.Contains(p.Info, "hello → ") || strings.Contains(p.Info, "ismaster → "))
}

func pktMongoSelfPrimary(info string) bool {
	return strings.Contains(info, "→ PRIMARY") || strings.Contains(info, "— PRIMARY,")
}

func (m *pktModel) mongoElections() []*pktEpisode {
	d := m.in.D
	type vreq struct {
		i           int
		cand, voter string
		dry         bool
		term        int
		resp        int
		granted     bool
	}
	var reqs []*vreq
	open := map[int]*vreq{}
	var ups []int
	type prim struct {
		i    int
		host string
		set  string
	}
	var hbPrim []prim // heartbeat replies "state PRIMARY"
	hbHosts := map[string]bool{}
	for i := range d.Packets {
		p := &d.Packets[i]
		if !strings.HasPrefix(p.Proto, "MongoDB") || p.Stream < 0 {
			continue
		}
		switch {
		case p.Dir == "c2s" && p.Command == "replSetRequestVotes":
			if s := reMongoVoteReq.FindStringSubmatch(p.Info); s != nil {
				t, _ := strconv.Atoi(s[2])
				r := &vreq{i: i, cand: pktHostOf(p.Src), voter: pktHostOf(p.Dst), dry: s[1] == "true", term: t, resp: -1}
				reqs = append(reqs, r)
				open[p.Stream] = r
			}
		case p.Dir == "s2c" && reMongoVoteResp.MatchString(p.Info):
			if r := open[p.Stream]; r != nil {
				s := reMongoVoteResp.FindStringSubmatch(p.Info)
				r.resp, r.granted = i, s[2] == "true"
				delete(open, p.Stream)
			}
		case p.Dir == "c2s" && p.Command == "replSetStepUp":
			ups = append(ups, i)
		case p.Dir == "s2c" && reMongoHBResp.MatchString(p.Info):
			hbHosts[pktHostOf(p.Src)], hbHosts[pktHostOf(p.Dst)] = true, true
			if s := reMongoHBResp.FindStringSubmatch(p.Info); s[1] == "PRIMARY" {
				hbPrim = append(hbPrim, prim{i: i, host: pktHostOf(p.Src)})
			}
		}
	}
	var eps []*pktEpisode
	if len(reqs) > 0 {
		// One episode per candidate and burst of requests.
		var groups [][]*vreq
		for _, r := range reqs {
			placed := false
			for gi := range groups {
				g := groups[gi]
				last := g[len(g)-1]
				if last.cand == r.cand && d.Packets[r.i].TSUnix-d.Packets[last.i].TSUnix < 5 {
					groups[gi] = append(g, r)
					placed = true
					break
				}
			}
			if !placed {
				groups = append(groups, []*vreq{r})
			}
		}
		for _, g := range groups {
			e := &pktEpisode{Engine: "MongoDB"}
			cand := g[0].cand
			e.Candidate = m.nameOrIP(cand)
			e.member(cand)
			for h := range hbHosts {
				e.member(h)
			}
			realTerm, voters, granted := 0, map[string]bool{}, 0
			first := d.Packets[g[0].i].TSUnix
			for _, r := range g {
				e.add(r.i)
				e.member(r.voter)
				v := pktVote{Voter: m.nameOrIP(r.voter), At: d.Packets[r.i].TSUnix, DryRun: r.dry}
				if r.resp >= 0 {
					e.add(r.resp)
					v.At, v.Granted = d.Packets[r.resp].TSUnix, r.granted
				} else {
					v.Note = "no answer in the capture"
				}
				if !r.dry {
					voters[r.voter] = true
					if r.term > realTerm {
						realTerm = r.term
					}
					if r.granted {
						granted++
					}
				}
				e.vote(v)
			}
			if realTerm > 0 {
				e.Term = fmt.Sprintf("term %d", realTerm)
			} else {
				e.Term = fmt.Sprintf("term %d (dry run only)", g[0].term)
			}
			// Who noticed: the old primary handing over, else the candidate's dry run.
			for _, u := range ups {
				p := &d.Packets[u]
				if pktHostOf(p.Dst) == cand && p.TSUnix <= first && first-p.TSUnix < 2 {
					e.Planned, e.NoticedAt = true, p.TSUnix
					e.oldIP = pktHostOf(p.Src)
					e.OldLeader = m.nameOrIP(e.oldIP)
					e.Noticed = fmt.Sprintf("%s stepped down and asked %s to stand (replSetStepUp)", e.OldLeader, e.Candidate)
					e.add(u)
				}
			}
			if e.NoticedAt == 0 {
				e.NoticedAt = first
				what := "asked for votes"
				if g[0].dry {
					what = "called a dry-run election"
				}
				e.Noticed = fmt.Sprintf("%s %s in %s: it no longer heard from a primary", e.Candidate, what, strings.TrimSuffix(e.Term, " (dry run only)"))
				// The old primary: the last host that reported PRIMARY in a heartbeat before.
				for _, h := range hbPrim {
					if d.Packets[h.i].TSUnix < first && h.host != cand {
						e.oldIP = h.host
					}
				}
				if e.oldIP != "" {
					e.OldLeader = m.nameOrIP(e.oldIP)
					e.Noticed += fmt.Sprintf(" (%s, the last primary heard)", e.OldLeader)
				}
			}
			need := (len(voters)+1)/2 + 1 // a majority of the voters asked and the candidate
			won := realTerm > 0 && granted+1 >= need
			if realTerm > 0 && len(voters) > 0 {
				// Members not asked (unreachable) still count in the majority; when the
				// capture shows fewer voters than heartbeating members, use those.
				n := len(hbHosts)
				if n > len(voters)+1 {
					need = n/2 + 1
					won = granted+1 >= need
				}
			}
			last := d.Packets[g[len(g)-1].i].TSUnix
			for _, r := range g {
				if r.resp >= 0 && d.Packets[r.resp].TSUnix > last {
					last = d.Packets[r.resp].TSUnix
				}
			}
			for _, h := range hbPrim {
				if h.host == cand && d.Packets[h.i].TSUnix >= last-0.001 {
					e.WonAt, e.Won = d.Packets[h.i].TSUnix, fmt.Sprintf("%s reported state PRIMARY in %s", e.Candidate, e.Term)
					e.add(h.i)
					won = true
					break
				}
			}
			if won {
				e.Winner, e.winnerIP = e.Candidate, cand
				if e.WonAt == 0 {
					e.WonAt, e.Won = last, fmt.Sprintf("%d of %d votes granted", granted+1, len(voters)+1)
				}
			}
			m.mongoHelloAfter(e)
			eps = append(eps, e)
		}
		return eps
	}
	// No votes in the capture: what the clients' hello replies say, per replica set.
	lastPrimIP := map[string]string{}
	cur := map[string]*pktEpisode{}
	for i := range d.Packets {
		p := &d.Packets[i]
		if !pktMongoHelloReply(p) {
			continue
		}
		src := pktHostOf(p.Src)
		set := ""
		if s := reMongoSet.FindStringSubmatch(p.Info); s != nil {
			set = s[1]
		}
		if !pktMongoSelfPrimary(p.Info) {
			if src == lastPrimIP[set] && strings.Contains(p.Info, "not primary") && cur[set] == nil {
				e := &pktEpisode{Engine: "MongoDB", Group: set, NoticedAt: p.TSUnix, oldIP: src, OldLeader: m.nameOrIP(src),
					Noticed: fmt.Sprintf("%s told its clients it is no longer primary", m.nameOrIP(src))}
				e.add(i)
				cur[set] = e
			}
			continue
		}
		if last := lastPrimIP[set]; last != "" && src != last {
			e := cur[set]
			if e == nil {
				e = &pktEpisode{Engine: "MongoDB", Group: set, oldIP: last, OldLeader: m.nameOrIP(last)}
			}
			e.winnerIP, e.Winner, e.WonAt = src, m.nameOrIP(src), p.TSUnix
			if s := reMongoPrimIs.FindStringSubmatch(p.Info); s != nil {
				e.Won = fmt.Sprintf("%s answered hello as PRIMARY (%s)", e.Winner, s[1])
			} else {
				e.Won = e.Winner + " answered hello as PRIMARY"
			}
			e.Missing = "the votes (replSetRequestVotes) and heartbeats run between the members: tap the replica-set members (27017) to see who noticed and who voted"
			e.ClientsAt, e.Clients = p.TSUnix, fmt.Sprintf("%s's hello reply to %s named it primary", e.Winner, m.nameOrIP(pktHostOf(p.Dst)))
			e.add(i)
			eps = append(eps, e)
			cur[set] = nil
		}
		lastPrimIP[set] = src
	}
	return eps
}

// mongoHelloAfter: when the clients' monitors were told who the new primary is.
func (m *pktModel) mongoHelloAfter(e *pktEpisode) {
	if e.winnerIP == "" {
		return
	}
	for i := range m.in.D.Packets {
		p := m.pktAt(i)
		if p.TSUnix < e.WonAt-0.001 || !pktMongoHelloReply(p) || pktHostOf(p.Src) != e.winnerIP || !pktMongoSelfPrimary(p.Info) {
			continue
		}
		if e.members[pktHostOf(p.Dst)] {
			continue
		}
		e.ClientsAt = p.TSUnix
		e.Clients = fmt.Sprintf("%s's hello reply told %s it is primary", e.Winner, m.nameOrIP(pktHostOf(p.Dst)))
		e.add(i)
		return
	}
}

// ---------------------------------------------------------------- Valkey cluster

var (
	reBusFailing = regexp.MustCompile(`that ([0-9a-f]+)…? is failed`)
	reMovedTo    = regexp.MustCompile(`-(MOVED|ASK) (\d+) (\S+:\d+)`)
)

var reBusGossip = regexp.MustCompile(`\[gossip ([^\]]+)\]`)

// firstPFail is the first packet, in the minute before until, whose gossip reports the
// node at host ip as pfail, and that node's name; -1 when none does.
func (m *pktModel) firstPFail(nodeIP map[string]string, ip string, until float64) (int, string) {
	d := m.in.D
	for i := range d.Packets {
		p := &d.Packets[i]
		if p.TSUnix > until || until-p.TSUnix > 60 || !strings.HasPrefix(p.Proto, "Valkey/bus") {
			continue
		}
		for _, g := range reBusGossip.FindAllStringSubmatch(p.Info, -1) {
			for _, ent := range strings.Fields(g[1]) {
				id, flags, ok := strings.Cut(ent, ":")
				id = strings.TrimSuffix(id, "…")
				if !ok || nodeIP[id] != ip || !strings.Contains(","+flags+",", ",pfail,") {
					continue
				}
				return i, m.nameOrIP(ip)
			}
		}
	}
	return -1, ""
}

func (m *pktModel) valkeyClusterElections() []*pktEpisode {
	d := m.in.D
	nodeIP := map[string]string{} // node id prefix → host
	busHosts := map[string]bool{}
	type ev struct {
		i int
		b pktBusMsg
	}
	var evs []ev
	for i := range d.Packets {
		p := &d.Packets[i]
		for _, b := range pktBusMsgs(p) {
			busHosts[pktHostOf(p.Src)], busHosts[pktHostOf(p.Dst)] = true, true
			if _, ok := nodeIP[b.sender]; !ok {
				nodeIP[b.sender] = pktHostOf(p.Src)
			}
			if b.typ != "PING" && b.typ != "PONG" || b.slots > 0 {
				evs = append(evs, ev{i, b})
			}
		}
	}
	var eps []*pktEpisode
	byEpoch := map[uint64]*pktEpisode{}
	candOf := map[uint64]string{}
	for _, x := range evs {
		p := &d.Packets[x.i]
		if x.b.typ != "FAILOVER_AUTH_REQUEST" {
			continue
		}
		if e := byEpoch[x.b.current]; e != nil {
			e.add(x.i)
			continue
		}
		e := &pktEpisode{Engine: "Valkey cluster", Term: fmt.Sprintf("epoch %d", x.b.current)}
		for h := range busHosts {
			e.member(h)
		}
		cand := pktHostOf(p.Src)
		e.Candidate = m.nameOrIP(cand)
		e.add(x.i)
		if x.b.primaryOf != "" {
			if ip := nodeIP[x.b.primaryOf]; ip != "" {
				e.oldIP, e.OldLeader = ip, m.nameOrIP(ip)
			} else {
				e.OldLeader = x.b.primaryOf + "…"
			}
		}
		at := p.TSUnix
		// Who noticed: a FAIL (or MFSTART for a manual failover) in the ten seconds before.
		for _, y := range evs {
			q := &d.Packets[y.i]
			if q.TSUnix > at+0.001 || at-q.TSUnix > 10 {
				continue
			}
			switch y.b.typ {
			case "FAIL":
				if e.NoticedAt == 0 || q.TSUnix < e.NoticedAt {
					failing := ""
					for _, is := range q.Issues {
						if s := reBusFailing.FindStringSubmatch(is); s != nil {
							failing = s[1]
						}
					}
					who := e.OldLeader
					if failing != "" && nodeIP[failing] != "" {
						who = m.nameOrIP(nodeIP[failing])
					} else if failing != "" {
						who = failing + "…"
					}
					e.NoticedAt = q.TSUnix
					e.Noticed = fmt.Sprintf("%s declared %s failed (FAIL on the bus)", m.nameOrIP(pktHostOf(q.Src)), pktOr(who, "its primary"))
					e.add(y.i)
				}
			case "MFSTART":
				e.Planned, e.NoticedAt = true, q.TSUnix
				e.Noticed = fmt.Sprintf("%s started a manual failover (MFSTART to %s)", m.nameOrIP(pktHostOf(q.Src)), m.nameOrIP(pktHostOf(q.Dst)))
				e.add(y.i)
			}
		}
		// Who noticed first: before any FAIL, a node's gossip already reports the old
		// primary as pfail (it stopped answering that node's PINGs for the node timeout).
		// The earliest such report on the wire is the first sign the capture holds; the
		// sender may have suspected it a little earlier, between two heartbeats.
		if e.oldIP != "" && !e.Planned {
			from := at
			if e.NoticedAt > 0 {
				from = e.NoticedAt
			}
			if q, who := m.firstPFail(nodeIP, e.oldIP, from); q >= 0 {
				p := &d.Packets[q]
				prefix := fmt.Sprintf("%s reported %s unreachable (pfail in its gossip to %s)", m.nameOrIP(pktHostOf(p.Src)), who, m.nameOrIP(pktHostOf(p.Dst)))
				if e.Noticed != "" {
					e.Noticed = fmt.Sprintf("%s; %s later %s", prefix, pktDurS(e.NoticedAt-p.TSUnix), e.Noticed)
				} else {
					e.Noticed = prefix
				}
				e.NoticedAt = p.TSUnix
				e.add(q)
			}
		}
		if e.NoticedAt == 0 {
			e.NoticedAt = at
			e.Noticed = fmt.Sprintf("%s asked for votes in %s", e.Candidate, e.Term)
		}
		byEpoch[x.b.current] = e
		candOf[x.b.current] = cand
		eps = append(eps, e)
	}
	for epoch, e := range byEpoch {
		cand := candOf[epoch]
		for _, x := range evs {
			p := &d.Packets[x.i]
			switch {
			case x.b.typ == "FAILOVER_AUTH_ACK" && x.b.current == epoch && pktHostOf(p.Dst) == cand:
				e.vote(pktVote{Voter: m.nameOrIP(pktHostOf(p.Src)), At: p.TSUnix, Granted: true})
				e.add(x.i)
			case (x.b.typ == "PONG" || x.b.typ == "PING") && pktHostOf(p.Src) == cand && x.b.config == epoch && x.b.slots > 0 && e.WonAt == 0:
				e.WonAt, e.Winner, e.winnerIP = p.TSUnix, e.Candidate, cand
				e.Won = fmt.Sprintf("%s claimed %d slots with config epoch %d", e.Candidate, x.b.slots, epoch)
				e.add(x.i)
			case x.b.typ == "UPDATE" && x.b.config == epoch:
				e.add(x.i)
				e.notes = append(e.notes, fmt.Sprintf("%s told %s its configuration is stale (UPDATE, epoch %d) at %s", m.nameOrIP(pktHostOf(p.Src)), m.nameOrIP(pktHostOf(p.Dst)), epoch, pktWallClock(p.TSUnix)))
			}
		}
		if len(e.Votes) == 0 {
			e.Missing = "the votes (FAILOVER_AUTH_ACK) go to the candidate: tap " + e.Candidate + " with the bus port (16379) in the path"
		}
		if e.winnerIP != "" {
			m.movedTo(e)
		}
	}
	// Without the bus: a slot whose MOVED answers name a new owner.
	if len(eps) == 0 {
		owner := map[string]string{}
		ownerAt := map[string]float64{}
		for i := range d.Packets {
			p := &d.Packets[i]
			if p.Dir != "s2c" || p.Proto != "Valkey" {
				continue
			}
			s := reMovedTo.FindStringSubmatch(p.Info)
			if s == nil || s[1] != "MOVED" {
				continue
			}
			slot, to := s[2], pktHostOf(s[3])
			if old := owner[slot]; old != "" && old != to && p.TSUnix-ownerAt[slot] < 120 {
				e := &pktEpisode{Engine: "Valkey cluster", Group: "slot " + slot, oldIP: old, OldLeader: m.nameOrIP(old),
					winnerIP: to, Winner: m.nameOrIP(to), WonAt: p.TSUnix, NoticedAt: ownerAt[slot],
					Won:       fmt.Sprintf("MOVED for slot %s now names %s (it named %s)", slot, s[3], m.nameOrIP(old)),
					Noticed:   fmt.Sprintf("slot %s was last redirected to %s", slot, m.nameOrIP(old)),
					Missing:   "the failure detection and the votes run on the cluster bus between nodes: tap the nodes with port 16379 in the path",
					ClientsAt: p.TSUnix, Clients: fmt.Sprintf("%s was redirected to %s", m.nameOrIP(pktHostOf(p.Dst)), s[3])}
				e.add(i)
				eps = append(eps, e)
			}
			if owner[slot] != to {
				owner[slot], ownerAt[slot] = to, p.TSUnix
			}
		}
	}
	return eps
}

// movedTo: the first client redirected to the winner after the win.
func (m *pktModel) movedTo(e *pktEpisode) {
	for i := range m.in.D.Packets {
		p := m.pktAt(i)
		if p.TSUnix < e.WonAt || p.Dir != "s2c" || p.Proto != "Valkey" {
			continue
		}
		if s := reMovedTo.FindStringSubmatch(p.Info); s != nil && pktHostOf(s[3]) == e.winnerIP {
			e.ClientsAt = p.TSUnix
			e.Clients = fmt.Sprintf("%s redirected %s to %s (-%s %s)", m.nameOrIP(pktHostOf(p.Src)), m.nameOrIP(pktHostOf(p.Dst)), s[3], s[1], s[2])
			e.add(i)
			return
		}
	}
}

// ---------------------------------------------------------------- Valkey Sentinel

func (m *pktModel) sentinelElections() []*pktEpisode {
	d := m.in.D
	votes := m.sentinelVotes()
	byMaster := map[string][]pktSentinelVote{}
	var masters []string
	for _, v := range votes {
		if _, ok := byMaster[v.master]; !ok {
			masters = append(masters, v.master)
		}
		byMaster[v.master] = append(byMaster[v.master], v)
	}
	var eps []*pktEpisode
	for _, master := range masters {
		vs := byMaster[master]
		e := &pktEpisode{Engine: "Valkey Sentinel", Group: master, OldLeader: master}
		for _, v := range vs {
			e.member(v.asker)
			e.member(v.answerer)
		}
		// Who noticed: the first Sentinel that asked; ODOWN when another agreed.
		first := vs[0]
		e.NoticedAt = first.at
		e.Noticed = fmt.Sprintf("%s's Sentinel asked whether %s is down", m.nameOrIP(first.asker), master)
		e.add(first.req)
		for _, v := range vs {
			if v.down && v.resp >= 0 {
				e.Noticed += fmt.Sprintf("; %s later %s's Sentinel confirmed it to %s's (objectively down)", pktDurS(v.answered-first.at), m.nameOrIP(v.answerer), m.nameOrIP(v.asker))
				e.add(v.resp)
				break
			}
		}
		// The vote: replies naming a run id in an epoch > 0, by asker.
		perAsker := map[string]map[string]int{}
		for _, v := range vs {
			if v.epoch == 0 || v.resp < 0 {
				continue
			}
			if perAsker[v.asker] == nil {
				perAsker[v.asker] = map[string]int{}
			}
			perAsker[v.asker][v.leader]++
		}
		leaderHost, leaderRun, best := "", "", 0
		for a, runs := range perAsker {
			for r, n := range runs {
				if r != "*" && n > best {
					leaderHost, leaderRun, best = a, r, n
				}
			}
		}
		for _, v := range vs {
			if v.epoch == 0 || v.asker != leaderHost {
				continue
			}
			e.Term = fmt.Sprintf("epoch %d", v.epoch)
			vote := pktVote{Voter: m.nameOrIP(v.answerer) + "'s Sentinel", At: v.at}
			if v.resp >= 0 {
				vote.At, vote.Granted = v.answered, v.leader == leaderRun
				e.add(v.resp)
			} else {
				vote.Note = "no answer in the capture"
			}
			e.add(v.req)
			e.vote(vote)
		}
		if leaderHost != "" {
			e.Candidate = m.nameOrIP(leaderHost) + "'s Sentinel"
			if host := strings.SplitN(master, ":", 2)[0]; strings.HasPrefix(host, m.nameOrIP(leaderHost)+".") || host == leaderHost {
				e.notes = append(e.notes, "the leader Sentinel runs on the failed primary's host")
			}
		}
		// The promotion.
		for i := range d.Packets {
			p := &d.Packets[i]
			if p.Dir != "c2s" || !strings.HasPrefix(p.Proto, "Valkey") || p.TSUnix < e.NoticedAt {
				continue
			}
			up := strings.ToUpper(p.Info)
			if !strings.Contains(up, "SLAVEOF NO ONE") && !strings.Contains(up, "REPLICAOF NO ONE") {
				continue
			}
			if leaderHost != "" && pktHostOf(p.Src) != leaderHost {
				continue
			}
			e.winnerIP = pktHostOf(p.Dst)
			e.Winner, e.WonAt = m.nameOrIP(e.winnerIP), p.TSUnix
			e.Won = fmt.Sprintf("%s's Sentinel sent SLAVEOF NO ONE to %s", m.nameOrIP(pktHostOf(p.Src)), e.Winner)
			e.add(i)
			// Its answer, and a failed CONFIG REWRITE inside the EXEC.
			for j := i + 1; j < len(d.Packets); j++ {
				q := &d.Packets[j]
				if q.Stream == p.Stream && q.Dir == "s2c" && pktIsData(q) {
					e.WonAt = q.TSUnix
					e.add(j)
					if strings.Contains(q.Info, "-ERR") || strings.Contains(q.Info, "Rewriting config") {
						e.notes = append(e.notes, "a command inside the promotion's MULTI/EXEC failed: "+pktEllipsis(q.Info, 120))
					}
					break
				}
			}
			break
		}
		if leaderHost == "" {
			e.Missing = "no Sentinel vote (is-master-down-by-addr with an epoch and run id) is in the capture: tap the Sentinels with port 26379 in the path"
		}
		// Clients: get-master-addr-by-name answers that change.
		last := ""
		for i := range d.Packets {
			p := &d.Packets[i]
			s := reSentinelAddr.FindStringSubmatch(p.Info)
			if s == nil || p.Dir != "s2c" {
				continue
			}
			addr := s[1] + ":" + s[2]
			if last != "" && addr != last && p.TSUnix >= e.NoticedAt && e.ClientsAt == 0 {
				e.ClientsAt = p.TSUnix
				e.Clients = fmt.Sprintf("%s asked Sentinel for the primary and got %s (it got %s before)", m.nameOrIP(pktHostOf(p.Dst)), addr, last)
				e.add(i)
				if e.WonAt == 0 {
					e.Winner, e.WonAt, e.Won = addr, p.TSUnix, "Sentinel now names "+addr
					e.Missing = pktOr(e.Missing, "the promotion (SLAVEOF NO ONE) goes from the leader Sentinel to the new primary: tap the Sentinels' hosts with port 6379 in the path")
				}
			}
			last = addr
		}
		eps = append(eps, e)
	}
	// Only a client asking Sentinel: an answer that changes is still a failover.
	if len(masters) == 0 {
		last, lastAt := "", 0.0
		for i := range d.Packets {
			p := &d.Packets[i]
			s := reSentinelAddr.FindStringSubmatch(p.Info)
			if s == nil || p.Dir != "s2c" {
				continue
			}
			addr := s[1] + ":" + s[2]
			if last != "" && addr != last {
				e := &pktEpisode{Engine: "Valkey Sentinel", OldLeader: last, Winner: addr, WonAt: p.TSUnix, NoticedAt: lastAt,
					Noticed:   "Sentinel last named " + last,
					Won:       "Sentinel now names " + addr,
					ClientsAt: p.TSUnix, Clients: fmt.Sprintf("%s got %s from Sentinel", m.nameOrIP(pktHostOf(p.Dst)), addr),
					Missing: "the Sentinels' votes and the promotion are not in the capture: tap the Sentinels with ports 26379 and 6379 in the path"}
				e.add(i)
				eps = append(eps, e)
			}
			last, lastAt = addr, p.TSUnix
		}
	}
	return eps
}

// ---------------------------------------------------------------- Patroni

var (
	reEtcdDelLeader = regexp.MustCompile(`watch event DELETE (\S+)/leader \(revision (\d+)\)`)
	reEtcdDelMember = regexp.MustCompile(`watch event DELETE (\S+)/members/(\S+) \(revision (\d+)\)`)
	reEtcdPutLeader = regexp.MustCompile(`watch event PUT (\S+)/leader = (\S+) \(revision (\d+)`)
	reEtcdRace      = regexp.MustCompile(`the leader race — txn: if create_revision\((\S+)/leader\) = 0 then put \S+ = (\S+)`)
	reEtcdRelease   = regexp.MustCompile(`txn: if value\((\S+)/leader\) = (\S+) then delete`)
	reEtcdTxnAns    = regexp.MustCompile(`txn (succeeded|failed)[^(]*\(revision (\d+)\)`)
)

func (m *pktModel) patroniElections() []*pktEpisode {
	d := m.in.D
	var eps []*pktEpisode
	var cur *pktEpisode
	seenRev := map[string]bool{}
	etcdHosts := map[string]bool{}
	nameIP := map[string]string{} // member name → host, from the race txns
	// The answer to a txn request, by stream.
	answerOf := func(i int) int {
		p := &d.Packets[i]
		for j := i + 1; j < len(d.Packets) && d.Packets[j].TSUnix-p.TSUnix < 30; j++ {
			q := &d.Packets[j]
			if q.Stream == p.Stream && q.Dir == "s2c" && reEtcdTxnAns.MatchString(q.Info) {
				return j
			}
		}
		return -1
	}
	for i := range d.Packets {
		p := &d.Packets[i]
		if !strings.HasPrefix(p.Proto, "etcd") {
			continue
		}
		etcdHosts[pktHostOf(p.Src)], etcdHosts[pktHostOf(p.Dst)] = true, true
		if s := reEtcdRelease.FindStringSubmatch(p.Info); s != nil && p.Dir == "c2s" {
			cur = &pktEpisode{Engine: "Patroni", Group: s[1], Planned: true, NoticedAt: p.TSUnix, OldLeader: s[2], oldIP: pktHostOf(p.Src),
				Noticed: fmt.Sprintf("%s released the leader key (graceful stop or switchover)", s[2])}
			cur.add(i)
			if a := answerOf(i); a >= 0 {
				cur.add(a)
			}
			eps = append(eps, cur)
			continue
		}
		for _, s := range reEtcdDelLeader.FindAllStringSubmatch(p.Info, -1) {
			key := s[1] + "|" + s[2]
			if seenRev[key] {
				continue
			}
			seenRev[key] = true
			if cur != nil && cur.Planned && cur.WonAt == 0 && p.TSUnix-cur.NoticedAt < 5 {
				cur.add(i)
				cur.Noticed += fmt.Sprintf("; etcd deleted it at revision %s", s[2])
				continue
			}
			cur = &pktEpisode{Engine: "Patroni", Group: s[1], NoticedAt: p.TSUnix,
				Noticed: fmt.Sprintf("etcd deleted the leader key at revision %s: the leader's lease expired", s[2])}
			for _, dm := range reEtcdDelMember.FindAllStringSubmatch(p.Info, -1) {
				if dm[3] == s[2] {
					cur.OldLeader = dm[2]
					cur.Noticed += fmt.Sprintf(" (with %s's member key: %s stopped renewing it)", dm[2], dm[2])
				}
			}
			cur.add(i)
			eps = append(eps, cur)
		}
		if cur == nil {
			continue
		}
		if s := reEtcdRace.FindStringSubmatch(p.Info); s != nil && p.Dir == "c2s" && p.TSUnix >= cur.NoticedAt-1 {
			nameIP[s[2]] = pktHostOf(p.Src)
			v := pktVote{Voter: s[2], At: p.TSUnix, Note: "took the leader key with create_revision = 0"}
			cur.add(i)
			if a := answerOf(i); a >= 0 {
				q := &d.Packets[a]
				t := reEtcdTxnAns.FindStringSubmatch(q.Info)
				v.At, v.Granted = q.TSUnix, t[1] == "succeeded"
				cur.add(a)
				if v.Granted && cur.WonAt == 0 {
					cur.Winner, cur.winnerIP, cur.WonAt = s[2], pktHostOf(p.Src), q.TSUnix
					cur.Won = fmt.Sprintf("%s won the race for the leader key (txn succeeded, revision %s)", s[2], t[2])
					cur.Term = "revision " + t[2]
				}
				if !v.Granted {
					v.Note = "lost the race: the key was taken"
				}
			} else {
				v.Note = "no answer in the capture"
			}
			cur.Candidate = pktOr(cur.Candidate, s[2])
			cur.vote(v)
		}
		for _, s := range reEtcdPutLeader.FindAllStringSubmatch(p.Info, -1) {
			if cur.WonAt == 0 && p.TSUnix >= cur.NoticedAt {
				cur.Winner, cur.WonAt = s[2], p.TSUnix
				cur.Term = "revision " + s[3]
				cur.Won = fmt.Sprintf("etcd's watch shows %s holding the leader key (revision %s)", s[2], s[3])
				cur.add(i)
				if len(cur.Votes) == 0 {
					cur.Missing = "the winner's own txn is not on the wire: a member that talks to the etcd on its own host does so over lo; tap lo (or -i any) on the Patroni members"
				}
			}
		}
	}
	for _, e := range eps {
		for h := range etcdHosts {
			e.member(h)
		}
		if e.winnerIP == "" && e.Winner != "" {
			if ip := nameIP[e.Winner]; ip != "" {
				e.winnerIP = ip
			} else {
				for ip, n := range m.in.Names {
					if n == e.Winner {
						e.winnerIP = ip
					}
				}
			}
		}
		if e.WonAt == 0 {
			e.Missing = pktOr(e.Missing, "no member took the leader key in the capture: it ended first, or the winner's txn went to its local etcd over lo (tap lo or -i any on the members)")
		}
		m.patroniRESTAfter(e)
	}
	return eps
}

// patroniRESTAfter: the first REST check that found the winner primary (HAProxy's
// GET /primary answered 200).
func (m *pktModel) patroniRESTAfter(e *pktEpisode) {
	if e.winnerIP == "" {
		return
	}
	d := m.in.D
	asked := map[int]bool{}
	for i := range d.Packets {
		p := &d.Packets[i]
		if !strings.HasPrefix(p.Proto, "Patroni") || p.TSUnix < e.WonAt {
			continue
		}
		if p.Dir == "c2s" && strings.HasPrefix(p.Info, "GET /primary") {
			asked[p.Stream] = true
			continue
		}
		if p.Dir == "s2c" && asked[p.Stream] && pktHostOf(p.Src) == e.winnerIP && strings.HasPrefix(p.Info, "HTTP 200") {
			e.notes = append(e.notes, fmt.Sprintf("%s's REST API answered %s's GET /primary with 200 at %s", e.Winner, m.nameOrIP(pktHostOf(p.Dst)), pktWallClock(p.TSUnix)))
			if e.ClientsAt == 0 {
				e.ClientsAt = p.TSUnix
				e.Clients = fmt.Sprintf("%s's health check found %s primary (GET /primary → 200)", m.nameOrIP(pktHostOf(p.Dst)), e.Winner)
			}
			e.add(i)
			return
		}
	}
}

// ---------------------------------------------------------------- what clients saw

var pktWriteVerbs = map[string]bool{
	"SET": true, "INCR": true, "INCRBY": true, "DECR": true, "DECRBY": true, "DEL": true, "UNLINK": true, "HSET": true,
	"HINCRBY": true, "HDEL": true, "LPUSH": true, "RPUSH": true, "LPOP": true, "RPOP": true, "SADD": true, "SREM": true,
	"ZADD": true, "ZREM": true, "EXPIRE": true, "APPEND": true, "MSET": true, "SETEX": true, "SETNX": true, "XADD": true,
	"insert": true, "update": true, "delete": true, "findAndModify": true, "bulkWrite": true,
}

// pktIsWrite says whether a client command changes data.
func pktIsWrite(x *pktExchange) bool {
	if x.Kind != "command" {
		return false
	}
	switch x.Proto {
	case "PostgreSQL":
		return pktPGWrites(x.Label)
	case "MySQL":
		u := strings.ToUpper(x.Label)
		for _, w := range []string{"INSERT ", "UPDATE ", "DELETE ", "REPLACE ", "COMMIT", "CREATE ", "ALTER ", "DROP "} {
			if strings.Contains(u, w) {
				return true
			}
		}
		return false
	case "Valkey", "MongoDB":
		return pktWriteVerbs[x.Command] || pktWriteVerbs[strings.ToUpper(x.Command)]
	}
	return false
}

// pktPGWrites says whether a PostgreSQL request's SQL holds a statement that writes:
// by each statement's first word ("set synchronous_commit" is not a COMMIT).
func pktPGWrites(label string) bool {
	sql := label
	if i := strings.Index(sql, ": "); i >= 0 && i < 24 {
		sql = sql[i+2:]
	}
	for _, st := range strings.Split(sql, ";") {
		f := strings.Fields(strings.ToUpper(st))
		if len(f) == 0 {
			continue
		}
		switch f[0] {
		case "INSERT", "UPDATE", "DELETE", "COMMIT", "END", "COPY", "MERGE", "CREATE", "ALTER", "DROP", "TRUNCATE":
			return true
		case "WITH":
			for _, w := range f {
				if w == "INSERT" || w == "UPDATE" || w == "DELETE" {
					return true
				}
			}
		}
	}
	return false
}

func pktClientProto(p string) bool {
	switch p {
	case "MongoDB", "PostgreSQL", "MySQL", "Valkey":
		return true
	}
	return false
}

// pktAttemptFailed is a client attempt that did not get through: an error (not a
// redirect), no answer, or an answer that took more than a second.
func pktAttemptFailed(x *pktExchange) bool {
	switch x.Outcome {
	case "error":
		return x.ErrCode != "MOVED" && x.ErrCode != "ASK"
	case "noanswer", "open":
		return true
	}
	return x.DurMS > 1000
}

// clientOutage measures what the clients saw: from the first attempt that failed (in
// the minute before the notice, or after it) to the first write that succeeded after
// the win.
func (m *pktModel) clientOutage(e *pktEpisode) {
	t0 := e.start()
	if t0 == 0 {
		return
	}
	var fail, ok *pktExchange
	for _, x := range m.Exchanges {
		if (x.Kind != "auth" && x.Kind != "command") || !pktClientProto(x.Proto) || e.members[m.host(x.Client)] {
			continue
		}
		if x.Start < t0-60 || (e.WonAt > 0 && x.Start > e.WonAt+300) {
			continue
		}
		if x.Kind == "command" && !pktIsWrite(x) && x.Outcome == "ok" {
			continue
		}
		if pktAttemptFailed(x) {
			if fail == nil || x.Start < fail.Start {
				fail = x
			}
		}
	}
	if e.WonAt > 0 {
		for _, x := range m.Exchanges {
			if x.Kind != "command" || !pktClientProto(x.Proto) || !pktIsWrite(x) || x.Outcome != "ok" || pktAttemptFailed(x) || e.members[m.host(x.Client)] {
				continue
			}
			if x.End < e.WonAt || (fail != nil && x.Start <= fail.Start) {
				continue
			}
			if ok == nil || x.End < ok.End {
				ok = x
			}
		}
	}
	if fail == nil && ok == nil {
		return
	}
	if ok != nil {
		e.ClientsAt = ok.End
		e.Clients = fmt.Sprintf("%s's first write that succeeded after the election: “%s” answered by %s", m.name(ok.Client), pktShort(ok.Label), m.name(ok.Server))
	}
	switch {
	case fail != nil && ok != nil:
		e.OutageFrom, e.OutageTo = fail.Start, ok.End
		e.OutageMS = (ok.End - fail.Start) * 1000
	case fail != nil:
		e.OutageFrom = fail.Start
		e.notes = append(e.notes, fmt.Sprintf("%s's “%s” failed at %s and no client write succeeded after the election in the capture",
			m.name(fail.Client), pktShort(fail.Label), pktWallClock(fail.Start)))
	default:
		e.notes = append(e.notes, "no client attempt failed: the clients saw no outage")
	}
}

// pktWallClock prints an epoch time as hh:mm:ss.mmm (UTC).
func pktWallClock(t float64) string {
	s := int64(t)
	ms := int64(math.Round((t - float64(s)) * 1000))
	if ms == 1000 {
		s, ms = s+1, 0
	}
	return fmt.Sprintf("%02d:%02d:%02d.%03d", (s/3600)%24, (s/60)%60, s%60, ms)
}

// ---------------------------------------------------------------- the chains

func (m *pktModel) addEpisodeChains(e *pktEpisode) {
	var exs []int
	seen := map[int]bool{}
	for _, i := range e.pkts {
		if ex := m.exOfFrame(m.pktAt(i).No); ex >= 0 && !seen[ex] && m.Exchanges[ex].Kind != "connection" {
			seen[ex] = true
			exs = append(exs, ex)
		}
	}
	if len(exs) == 0 {
		return
	}
	sort.SliceStable(exs, func(i, j int) bool { return m.Exchanges[exs[i]].Start < m.Exchanges[exs[j]].Start })
	start := e.start()
	// The election: notice → win.
	outcome := "open"
	switch {
	case e.WonAt > 0:
		outcome = "ok"
	case len(e.Votes) > 0 && pktAllAnswered(e.Votes):
		outcome = "error" // every vote answered and nobody won
	}
	end := e.WonAt
	if end == 0 {
		for _, v := range e.Votes {
			end = math.Max(end, v.At)
		}
		end = math.Max(end, start)
	}
	var winTimes []int
	for _, x := range exs {
		if m.Exchanges[x].Start <= end+0.001 {
			winTimes = append(winTimes, x)
		}
	}
	if len(winTimes) == 0 {
		winTimes = exs[:1]
	}
	el := m.addDerivedChain("election", winTimes, start, end, outcome)
	el.Episode = e
	el.Label = m.electionLabel(e)
	el.Summary = m.electionSummary(e)
	// The failover: first failure (or notice) → clients recovered.
	fs, fe := start, end
	if e.OutageFrom > 0 && e.OutageFrom < fs {
		fs = e.OutageFrom
	}
	if e.ClientsAt > fe {
		fe = e.ClientsAt
	}
	fexs := exs
	for _, x := range m.Exchanges {
		if x.Kind == "command" || x.Kind == "auth" {
			if (e.OutageFrom > 0 && x.Start == e.OutageFrom) || (e.OutageTo > 0 && x.End == e.OutageTo) {
				fexs = append(fexs, x.ID)
			}
		}
	}
	fo := m.addDerivedChain("failover", fexs, fs, fe, outcome)
	fo.Episode = e
	fo.Label = strings.Replace(el.Label, "Election", "Failover", 1)
	fo.Summary = m.failoverSummary(e)
}

func pktAllAnswered(vs []pktVote) bool {
	for _, v := range vs {
		if v.Note == "no answer in the capture" {
			return false
		}
	}
	return true
}

// addDerivedChain appends a chain over exchanges that keep their own chains; the first
// exchange given is its root.
func (m *pktModel) addDerivedChain(kind string, exs []int, start, end float64, outcome string) *pktChain {
	uniq := map[int]bool{}
	var list []int
	for _, x := range exs {
		if !uniq[x] {
			uniq[x] = true
			list = append(list, x)
		}
	}
	r := m.Exchanges[list[0]] // the first given is the root: the client's request, the first vote
	sort.SliceStable(list, func(i, j int) bool { return m.Exchanges[list[i]].Start < m.Exchanges[list[j]].Start })
	c := &pktChain{ID: len(m.Chains), Root: r.ID, Kind: kind, Proto: r.Proto, Client: m.name(r.Client), Server: m.name(r.Server),
		Start: start, End: end, Outcome: outcome, Derived: true, members: list, Exchanges: len(list)}
	if c.End < c.Start {
		c.End = c.Start
	}
	c.DurMS = (c.End - c.Start) * 1000
	hosts := map[string]bool{}
	for _, id := range list {
		x := m.Exchanges[id]
		for _, a := range []string{x.Client, x.Server} {
			if a != "" && !hosts[m.name(a)] {
				hosts[m.name(a)] = true
				c.Hosts = append(c.Hosts, m.name(a))
			}
		}
		if x.Outcome == "error" {
			c.Errors++
		}
		if x.Link != nil && x.Link.Strength == "weak" {
			c.WeakLinks++
		}
	}
	m.Chains = append(m.Chains, c)
	return c
}

func (m *pktModel) electionLabel(e *pktEpisode) string {
	s := "Election"
	if e.Group != "" {
		s += " in " + e.Group
	}
	s += " (" + e.Engine + ")"
	if e.Winner != "" {
		s += ": " + e.Winner + " won"
	} else {
		s += ": no winner seen"
	}
	if e.Term != "" {
		s += ", " + e.Term
	}
	return s
}

func (m *pktModel) electionSummary(e *pktEpisode) string {
	var b []string
	if e.Noticed != "" {
		b = append(b, fmt.Sprintf("Noticed at %s: %s.", pktWallClock(e.NoticedAt), e.Noticed))
	}
	if len(e.Votes) > 0 {
		var vs []string
		granted := 0
		for _, v := range e.Votes {
			w := v.Voter
			switch {
			case v.Note == "no answer in the capture":
				w += " (no answer)"
			case v.Granted && v.Note == "after the win":
				w += " yes (after the win)"
				granted++
			case v.Granted:
				w += " yes"
				granted++
			default:
				w += " no"
			}
			if v.DryRun {
				w += " (dry run)"
			}
			vs = append(vs, w)
		}
		cand := pktOr(e.Candidate, "the candidate")
		b = append(b, fmt.Sprintf("Votes for %s: %s.", cand, strings.Join(vs, ", ")))
	}
	if e.Winner != "" {
		b = append(b, fmt.Sprintf("Won at %s, %s after the notice: %s.", pktWallClock(e.WonAt), pktDurS(e.WonAt-e.start()), e.Won))
	} else {
		b = append(b, "No winner in the capture.")
	}
	if e.ClientsAt > 0 {
		b = append(b, fmt.Sprintf("Clients at %s: %s.", pktWallClock(e.ClientsAt), e.Clients))
	}
	for _, n := range e.notes {
		b = append(b, pktUpperFirst(n)+".")
	}
	if e.Missing != "" {
		b = append(b, "Not in the capture: "+e.Missing+".")
	}
	return strings.Join(b, " ")
}

func (m *pktModel) failoverSummary(e *pktEpisode) string {
	var b []string
	who := pktOr(e.OldLeader, "the old leader")
	if e.Winner != "" {
		b = append(b, fmt.Sprintf("From %s to %s.", who, e.Winner))
	}
	if e.OutageMS > 0 {
		b = append(b, fmt.Sprintf("Clients could not write for %s: the first attempt failed at %s, the first write after the election succeeded at %s.",
			pktDurS(e.OutageMS/1000), pktWallClock(e.OutageFrom), pktWallClock(e.OutageTo)))
	}
	b = append(b, m.electionSummary(e))
	return strings.Join(b, " ")
}

// pktDurS prints seconds as "1.23 s" or "12 ms".
func pktDurS(s float64) string {
	if s < 1 {
		return pktNum(s*1000) + " ms"
	}
	return strconv.FormatFloat(s, 'f', 2, 64) + " s"
}

func pktUpperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
