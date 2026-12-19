package main

// pktchain.go — chains: the exchanges one operation caused, nested under the exchange
// that caused them (spec 6.3, 6.4), where their time went (8.2), how many round trips
// they made in sequence (8.3), and what is worth saying about them (8.4).
//
// Within a connection nesting is certain: the queries after OK belong to the login's
// connection. Across connections and hosts it is inferred, by rules, and every inferred
// link says which rule made it and how sure it is:
//
//	certain  same connection
//	strong   named: a value one side sends is the value the other uses (the DNS answer
//	         is the address of the next SYN; the LDAP filter names the MySQL user)
//	strong   window: host H opened the exchange while it was answering exactly one
//	         request (ps-01's LDAP bind inside the login ps-01 is answering)
//	strong   protocol: what a protocol is known to do (the server's PTR lookup for the
//	         client's address between SYN and greeting is its host-name check)
//	weak     window only: several requests were waiting on H at once and nothing names
//	         one; the link lists the candidates instead of picking one silently
//
// The rules are a table (pktLinkRules) so an engine can add its own: proxy front to
// back by statement text and order, replication by GTID / LSN / offset, a Galera
// write-set by seqno, a Patroni member to etcd. The generic window rule already covers
// mongos → shard and ProxySQL → backend when nothing more specific applies.

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// pktLink is how an exchange came under a parent that is not its own connection.
type pktLink struct {
	Rule       string `json:"rule"`
	Strength   string `json:"strength"` // certain | strong | weak
	Why        string `json:"why"`
	Candidates []int  `json:"candidates,omitempty"` // every exchange it could have belonged to
}

// pktLinkRule is one way of finding a cause. Apply links what it can with m.link; an
// exchange that is already linked is left alone by every later rule.
type pktLinkRule struct {
	Name     string
	Strength string
	Apply    func(m *pktModel)
}

// pktLinkRules run in order: the specific (protocol, named) before the generic window.
//
// Hooks for later rules, each to be added with pktAddLinkRule by its engine:
//   - MySQL replication: a commit's binlog event on a replica connection by GTID, and the
//     semi-sync ACK back.
//   - PostgreSQL streaming: a commit's WAL record to each standby and its status update
//     by LSN.
//   - Valkey replication: a write to each replica's link and REPLCONF ACK by offset.
//   - Galera: a write-set to each member by seqno.
//   - MongoDB: mongos → shard by lsid and txnNumber when the decoder exposes them (the
//     window rule links them meanwhile), oplog batch → replSetUpdatePosition by optime.
//   - Patroni member → etcd leader key.
var pktLinkRules = []pktLinkRule{
	{Name: "protocol: host-name check", Strength: "strong", Apply: pktRuleHostNameCheck},
	{Name: "named: DNS answer", Strength: "strong", Apply: pktRuleDNSAnswer},
	{Name: "named: MOVED", Strength: "strong", Apply: pktRuleMoved},
	{Name: "window", Strength: "strong", Apply: pktRuleWindow},
}

// pktAddLinkRule adds an engine's rule before the generic window rule.
func pktAddLinkRule(r pktLinkRule) {
	n := len(pktLinkRules)
	pktLinkRules = append(pktLinkRules[:n-1:n-1], r, pktLinkRules[n-1])
}

func pktApplyLinkRules(m *pktModel) {
	m.computeSpans()
	for _, r := range pktLinkRules {
		r.Apply(m)
		m.computeSpans()
	}
}

// ---------------------------------------------------------------- tree helpers

func (m *pktModel) isAncestor(a, x int) bool {
	for p := m.Exchanges[x].Parent; p >= 0; p = m.Exchanges[p].Parent {
		if p == a {
			return true
		}
	}
	return false
}

// link puts child under parent, detaching it from where it was.
func (m *pktModel) link(child, parent int, l pktLink) bool {
	if child == parent || m.isAncestor(child, parent) {
		return false
	}
	c := m.Exchanges[child]
	if old := c.Parent; old >= 0 {
		ox := m.Exchanges[old]
		for i, id := range ox.Children {
			if id == child {
				ox.Children = append(ox.Children[:i:i], ox.Children[i+1:]...)
				break
			}
		}
	}
	c.Parent = parent
	p := m.Exchanges[parent]
	p.Children = append(p.Children, child)
	sort.SliceStable(p.Children, func(i, j int) bool {
		return m.Exchanges[p.Children[i]].Start < m.Exchanges[p.Children[j]].Start
	})
	lc := l
	c.Link = &lc
	return true
}

// free is an exchange at the top that no rule has linked yet.
func (m *pktModel) free(x *pktExchange) bool { return x.Parent < 0 && x.Link == nil && !x.Folded }

// computeSpans sets every exchange's span: itself (when the asker waits for it) and
// every blocking exchange under it.
func (m *pktModel) computeSpans() {
	var walk func(x *pktExchange) (float64, float64, bool)
	walk = func(x *pktExchange) (float64, float64, bool) {
		s, e, ok := 0.0, 0.0, false
		if x.Blocking && x.Kind != "connection" && x.End > x.Start {
			s, e, ok = x.Start, x.End, true
		}
		for _, c := range x.Children {
			cs, ce, cok := walk(m.Exchanges[c])
			if !cok {
				continue
			}
			if !ok || cs < s {
				s = cs
			}
			if !ok || ce > e {
				e = ce
			}
			ok = true
		}
		x.spanStart, x.spanEnd = s, e
		return s, e, ok
	}
	for _, x := range m.Exchanges {
		if x.Parent < 0 {
			walk(x)
		}
	}
}

// subtree is x and everything under it, depth first.
func (m *pktModel) subtree(x int) []int {
	out := []int{x}
	for _, c := range m.Exchanges[x].Children {
		out = append(out, m.subtree(c)...)
	}
	return out
}

// ---------------------------------------------------------------- rules

// pktPTRAddr is the IPv4 address a reverse name asks for, "" when it is not one.
func pktPTRAddr(name string) string {
	name = strings.TrimSuffix(strings.ToLower(name), ".")
	if !strings.HasSuffix(name, ".in-addr.arpa") {
		return ""
	}
	f := strings.Split(strings.TrimSuffix(name, ".in-addr.arpa"), ".")
	if len(f) != 4 {
		return ""
	}
	return f[3] + "." + f[2] + "." + f[1] + "." + f[0]
}

// connectOf is a connection's connect exchange, or -1.
func (m *pktModel) connectOf(c *pktExchange) int {
	for _, id := range c.Children {
		if m.Exchanges[id].Kind == "connect" {
			return id
		}
	}
	return -1
}

// pktRuleHostNameCheck: a server that checks client host names looks up the PTR of the
// client's address after accepting the connection and before greeting it, then
// confirms the name it got with a forward lookup.
func pktRuleHostNameCheck(m *pktModel) {
	for _, l := range m.Exchanges {
		if l.Kind != "lookup" || !m.free(l) || !strings.Contains(l.qtype, "PTR") {
			continue
		}
		ip := pktPTRAddr(l.Name)
		if ip == "" {
			continue
		}
		srv := m.host(l.Client)
		var best *pktExchange
		for _, c := range m.Exchanges {
			if c.Kind != "connection" || m.host(c.Server) != srv || m.host(c.Client) != ip {
				continue
			}
			ci := m.connectOf(c)
			if ci < 0 || m.Exchanges[ci].Start > l.Start {
				continue
			}
			// Before the server's first application message (the greeting), or within a
			// second of the connect where there is none.
			firstApp := m.Exchanges[ci].End + 1
			for _, id := range c.Children {
				x := m.Exchanges[id]
				if x.Kind != "connect" && x.Kind != "close" {
					firstApp = x.Start
					break
				}
			}
			if l.Start > firstApp {
				continue
			}
			if best == nil || m.Exchanges[ci].Start > m.Exchanges[m.connectOf(best)].Start {
				best = c
			}
		}
		if best == nil {
			continue
		}
		m.link(l.ID, best.ID, pktLink{Rule: "protocol: host-name check", Strength: "strong",
			Why: fmt.Sprintf("%s looked up the name of %s (the client of this connection) between accepting it and answering it",
				m.name(l.Client), m.name(best.Client))})
		// The forward lookup that confirms the name the PTR answer gave.
		if l.ptrName == "" {
			continue
		}
		fwd := strings.TrimSuffix(l.ptrName, ".")
		for _, f := range m.Exchanges {
			if f.Kind != "lookup" || !m.free(f) || m.host(f.Client) != srv || strings.TrimSuffix(f.Name, ".") != fwd {
				continue
			}
			if f.Start < l.End-0.0005 || f.Start-l.End > 1 {
				continue
			}
			m.link(f.ID, best.ID, pktLink{Rule: "named: PTR answer", Strength: "strong",
				Why: fmt.Sprintf("confirms %s, the name the PTR lookup returned", fwd)})
		}
	}
}

// pktRuleDNSAnswer: a lookup whose answer is the address of the next connection its
// host opens is that connection's name resolution.
func pktRuleDNSAnswer(m *pktModel) {
	conns := map[string][]*pktExchange{} // client host → connections with a connect, by connect start
	for _, c := range m.Exchanges {
		if c.Kind == "connection" && m.connectOf(c) >= 0 {
			h := m.host(c.Client)
			conns[h] = append(conns[h], c)
		}
	}
	for h := range conns {
		list := conns[h]
		sort.Slice(list, func(i, j int) bool { return list[i].Start < list[j].Start })
	}
	taken := map[int]bool{}
	// Latest lookup first: a connect belongs to the last lookup before it, and an older
	// lookup of the same name (an earlier attempt) must not claim it first.
	lookups := make([]*pktExchange, 0, len(m.Exchanges))
	for _, l := range m.Exchanges {
		if l.Kind == "lookup" {
			lookups = append(lookups, l)
		}
	}
	sort.SliceStable(lookups, func(i, j int) bool { return lookups[i].Start > lookups[j].Start })
	for _, l := range lookups {
		if !m.free(l) || len(l.answers) == 0 {
			continue
		}
		ans := map[string]bool{}
		for _, a := range l.answers {
			ans[a] = true
		}
		for _, c := range conns[m.host(l.Client)] {
			ci := m.connectOf(c)
			cs := m.Exchanges[ci].Start
			if cs < l.End-0.0005 {
				continue
			}
			if cs-l.End > 2 {
				break
			}
			if !ans[m.host(c.Server)] || taken[ci] {
				continue
			}
			taken[ci] = true
			m.link(l.ID, ci, pktLink{Rule: "named: DNS answer", Strength: "strong",
				Why: fmt.Sprintf("the answer %s is the address the next SYN from %s went to", m.host(c.Server), m.name(l.Client))})
			break
		}
	}
}

// pktRuleMoved: a Valkey MOVED or ASK names the node that owns the slot; the same
// command sent there next is the retry it caused.
func pktRuleMoved(m *pktModel) {
	// Commands by asking host and node, in time order, so a storm of redirects is not
	// a scan of every exchange per redirect.
	byTarget := map[string][]*pktExchange{}
	for _, r := range m.Exchanges {
		if r.Kind == "command" {
			k := m.host(r.Client) + "|" + r.Server
			byTarget[k] = append(byTarget[k], r)
		}
	}
	for _, list := range byTarget {
		sort.Slice(list, func(i, j int) bool { return list[i].Start < list[j].Start })
	}
	for _, e := range m.Exchanges {
		if e.Outcome != "error" || (e.ErrCode != "MOVED" && e.ErrCode != "ASK") {
			continue
		}
		target := ""
		for _, w := range strings.Fields(e.Result) {
			if strings.Count(w, ":") == 1 && strings.Contains(w, ".") {
				target = w
			}
		}
		if target == "" {
			continue
		}
		list := byTarget[m.host(e.Client)+"|"+target]
		k := sort.Search(len(list), func(i int) bool { return list[i].Start >= e.End })
		for ; k < len(list); k++ {
			r := list[k]
			if r.Start-e.End > 5 {
				break
			}
			if r.Label != e.Label || r.Link != nil {
				continue
			}
			m.link(r.ID, e.ID, pktLink{Rule: "named: " + e.ErrCode, Strength: "strong",
				Why: fmt.Sprintf("%s named %s; the client sent the same command there", e.ErrCode, target)})
			break
		}
	}
}

// pktServing is whether an exchange is one its server is busy answering: a command, an
// auth phase, a transaction, a datagram request; not a connection, a close or a push.
func pktServing(x *pktExchange) bool {
	switch x.Kind {
	case "auth", "command", "transaction", "datagram":
		return x.Blocking && !x.Folded && x.End > x.Start
	}
	return false
}

// pktRuleWindow: an exchange that host H starts and finishes while H is answering a
// request was made for that request. One such request: strong. Several: the one the
// exchange names (a user name), else weak with every candidate listed.
func pktRuleWindow(m *pktModel) {
	cands := map[string][]*pktExchange{}
	maxDur := map[string]float64{}
	for _, x := range m.Exchanges {
		if pktServing(x) {
			h := m.host(x.Server)
			cands[h] = append(cands[h], x)
			if d := x.End - x.Start; d > maxDur[h] {
				maxDur[h] = d
			}
		}
	}
	for h := range cands {
		list := cands[h]
		sort.Slice(list, func(i, j int) bool { return list[i].Start < list[j].Start })
	}
	find := func(u *pktExchange, s, e float64) []*pktExchange {
		h := m.host(u.Client)
		list := cands[h]
		k := sort.Search(len(list), func(i int) bool { return list[i].Start > s })
		var out []*pktExchange
		for j := k - 1; j >= 0; j-- {
			x := list[j]
			if s-x.Start > maxDur[h] {
				break
			}
			if x.End < e || (x.Stream >= 0 && x.Stream == u.Stream) || x.ID == u.ID || m.isAncestor(u.ID, x.ID) {
				continue
			}
			out = append(out, x)
		}
		// Keep the innermost: a candidate that holds another candidate is its ancestor.
		var inner []*pktExchange
		for _, a := range out {
			holds := false
			for _, b := range out {
				if a != b && m.isAncestor(a.ID, b.ID) {
					holds = true
				}
			}
			if !holds {
				inner = append(inner, a)
			}
		}
		sort.Slice(inner, func(i, j int) bool { return inner[i].Start < inner[j].Start })
		return inner
	}
	var units []*pktExchange
	for _, x := range m.Exchanges {
		if m.free(x) {
			units = append(units, x)
		}
	}
	sort.Slice(units, func(i, j int) bool { return units[i].Start < units[j].Start })
	for _, u := range units {
		if u.Kind == "connection" {
			if cs := find(u, u.Start, u.End); len(cs) > 0 {
				m.linkWindow(u, cs)
				continue
			}
			// The connection does not fit in one request (a pooled connection kept
			// between logins): place each of its exchanges on its own.
			for _, c := range append([]int(nil), u.Children...) {
				cx := m.Exchanges[c]
				s, e := cx.Start, cx.End
				if cx.spanEnd > cx.spanStart {
					s, e = math.Min(s, cx.spanStart), math.Max(e, cx.spanEnd)
				}
				if cs := find(cx, s, e); len(cs) > 0 {
					m.linkWindow(cx, cs)
				}
			}
			continue
		}
		s, e := u.Start, u.End
		if u.spanEnd > u.spanStart {
			s, e = math.Min(s, u.spanStart), math.Max(e, u.spanEnd)
		}
		if cs := find(u, s, e); len(cs) > 0 {
			m.linkWindow(u, cs)
		}
	}
	// A connection all of whose exchanges went elsewhere is not a chain of its own.
	for _, x := range m.Exchanges {
		if x.Kind == "connection" && x.Parent < 0 && len(x.Children) == 0 {
			x.absorbed = true
		}
	}
}

// candUser is the user a serving exchange is for: its own, or its connection's.
func (m *pktModel) candUser(x *pktExchange) string {
	for y := x; y != nil; {
		if y.User != "" && !strings.Contains(y.User, "=") {
			return y.User
		}
		if y.Parent < 0 {
			break
		}
		y = m.Exchanges[y.Parent]
	}
	return ""
}

// linkWindow links u under the one candidate, the one it names, or (weakly) the latest.
func (m *pktModel) linkWindow(u *pktExchange, cs []*pktExchange) {
	names := map[string]bool{}
	for _, id := range m.subtree(u.ID) {
		if x := m.Exchanges[id]; x.User != "" {
			names[strings.ToLower(x.User)] = true
		}
	}
	h := m.name(u.Client)
	var named []*pktExchange
	for _, c := range cs {
		if cu := m.candUser(c); cu != "" && names[strings.ToLower(cu)] {
			named = append(named, c)
		}
	}
	ids := func() []int {
		out := make([]int, len(cs))
		for i, c := range cs {
			out[i] = c.ID
		}
		return out
	}
	switch {
	case len(named) == 1:
		c := named[0]
		l := pktLink{Rule: "named", Strength: "strong",
			Why: fmt.Sprintf("names %s, the user of “%s”, which %s was answering at the time", m.candUser(c), c.Label, h)}
		if len(cs) > 1 {
			l.Candidates = ids()
		}
		m.link(u.ID, c.ID, l)
	case len(cs) == 1:
		c := cs[0]
		m.link(u.ID, c.ID, pktLink{Rule: "window", Strength: "strong",
			Why: fmt.Sprintf("%s started and finished this while answering “%s” for %s, and was answering nothing else",
				h, c.Label, m.name(c.Client))})
	default:
		c := cs[len(cs)-1]
		m.link(u.ID, c.ID, pktLink{Rule: "window only", Strength: "weak", Candidates: ids(),
			Why: fmt.Sprintf("%s was answering %d requests while this ran and nothing names one; placed under the latest", h, len(cs))})
	}
}

// ---------------------------------------------------------------- chains

// pktChain is one operation: a top-level exchange and everything nested under it.
type pktChain struct {
	ID        int      `json:"id"`
	Root      int      `json:"root"`
	Kind      string   `json:"kind"` // login | connection | lookup | command | …
	Label     string   `json:"label"`
	Proto     string   `json:"proto"`
	Start     float64  `json:"start"`
	End       float64  `json:"end"`
	DurMS     float64  `json:"durMs"`
	Outcome   string   `json:"outcome"`
	Result    string   `json:"result,omitempty"`
	Client    string   `json:"client"`
	Server    string   `json:"server"`
	Hosts     []string `json:"hosts"`
	User      string   `json:"user,omitempty"`
	Exchanges int      `json:"exchanges"`
	Errors    int      `json:"errors"`
	WeakLinks int      `json:"weakLinks"`
	Secrets   int      `json:"secrets"`
	// ClearSecrets counts the passwords and Authorization headers among Secrets.
	ClearSecrets int  `json:"clearSecrets"`
	Folded       bool `json:"folded,omitempty"`
	// Derived chains (pktChainBuilders) are built over exchanges that stay in their own
	// chains: an election, a failover, a commit with its replication, a routed command.
	Derived bool        `json:"derived,omitempty"`
	Summary string      `json:"summary,omitempty"`
	Episode *pktEpisode `json:"episode,omitempty"`
	// Migration is a MongoDB chunk migration's donor, recipient, phases and the
	// StaleConfig that followed it (pktchain_mongomig.go).
	Migration *pktMigration `json:"migration,omitempty"`

	members []int
}

// pktChainBuilders add derived chains once the ordinary ones are built (pktchain_cluster.go).
var pktChainBuilders []func(m *pktModel)

func (m *pktModel) buildChains() {
	m.computeSpans()
	for _, x := range m.Exchanges {
		if len(x.Children) > 1 {
			sort.SliceStable(x.Children, func(i, j int) bool {
				return m.Exchanges[x.Children[i]].Start < m.Exchanges[x.Children[j]].Start
			})
		}
	}
	var roots []*pktExchange
	for _, x := range m.Exchanges {
		x.Chain = -1
		if x.Parent < 0 && !x.absorbed {
			roots = append(roots, x)
		}
	}
	sort.SliceStable(roots, func(i, j int) bool { return m.chainStart(roots[i]) < m.chainStart(roots[j]) })
	for _, r := range roots {
		c := &pktChain{ID: len(m.Chains), Root: r.ID, Proto: r.Proto, Client: m.name(r.Client), Server: m.name(r.Server)}
		var walk func(id, depth int)
		hosts := map[string]bool{}
		walk = func(id, depth int) {
			x := m.Exchanges[id]
			x.Chain, x.Depth = c.ID, depth
			c.members = append(c.members, id)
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
			c.Secrets += len(x.Secrets)
			for _, sc := range x.Secrets {
				if sc.Kind == "password" || sc.Kind == "authorization" {
					c.ClearSecrets++
				}
			}
			for _, ch := range x.Children {
				walk(ch, depth+1)
			}
		}
		walk(r.ID, 0)
		c.Exchanges = len(c.members)
		c.Start, c.End = m.chainStart(r), r.End
		for _, id := range c.members {
			if e := m.Exchanges[id].End; e > c.End {
				c.End = e
			}
		}
		c.DurMS = (c.End - c.Start) * 1000
		c.Kind, c.Outcome, c.Result = r.Kind, r.Outcome, r.Result
		c.Label = r.Label
		if r.Kind == "connection" {
			folded := true
			for _, ch := range r.Children {
				x := m.Exchanges[ch]
				if x.Kind != "connect" && x.Kind != "close" && !x.Folded {
					folded = false
				}
			}
			c.Folded = folded && len(r.Children) > 2
			if a := m.authOf(r); a != nil {
				c.Kind, c.Outcome, c.Result, c.User = "login", a.Outcome, a.Result, a.User
				who := ""
				if a.User != "" {
					who = " of " + a.User
				}
				verb := "Login"
				if a.Outcome == "error" {
					verb = "Failed login"
				}
				c.Label = fmt.Sprintf("%s%s from %s to %s (%s)", verb, who, c.Client, c.Server, r.Proto)
			}
		}
		c.Folded = c.Folded || r.Folded
		m.Chains = append(m.Chains, c)
	}
	for _, b := range pktChainBuilders {
		b(m)
	}
}

// chainStart is the earliest start in a root's subtree.
func (m *pktModel) chainStart(r *pktExchange) float64 {
	s := r.Start
	for _, id := range m.subtree(r.ID) {
		if x := m.Exchanges[id]; x.Start > 0 && x.Start < s {
			s = x.Start
		}
	}
	return s
}

// authOf is a connection's auth exchange, if it has one.
func (m *pktModel) authOf(c *pktExchange) *pktExchange {
	for _, id := range c.Children {
		if m.Exchanges[id].Kind == "auth" {
			return m.Exchanges[id]
		}
	}
	return nil
}

// noun is what a chain is called in a sentence.
func (c *pktChain) noun() string {
	switch c.Kind {
	case "login":
		return "login"
	case "connection":
		return "connection"
	case "lookup":
		return "lookup"
	}
	return "exchange"
}

// ---------------------------------------------------------------- where the time went

// pktTimeShare is one place a chain's time went.
type pktTimeShare struct {
	Kind string  `json:"kind"` // waiting | inside | transit | unknown
	Host string  `json:"host"`
	Peer string  `json:"peer,omitempty"` // transit: the receiving host
	MS   float64 `json:"ms"`
	Pct  float64 `json:"pct"`
	Note string  `json:"note,omitempty"`
}

// pktNodeTime is one exchange's time split: the asker waited WaitedMS on the answerer,
// of which the answerer used SelfMS itself, waited on others DeeperMS (by host), and
// TransitMS was on the wire.
type pktNodeTime struct {
	Exchange  int                `json:"exchange"`
	Asker     string             `json:"asker"`
	Answerer  string             `json:"answerer"`
	WaitedMS  float64            `json:"waitedMs"`
	SelfMS    float64            `json:"selfMs"`
	AskerMS   float64            `json:"askerMs"`
	DeeperMS  map[string]float64 `json:"deeperMs,omitempty"`
	TransitMS float64            `json:"transitMs"`
	Text      string             `json:"text"`
}

// pktClientGap is the longest stretch inside the chain's client with nothing on the wire.
type pktClientGap struct {
	MS     float64 `json:"ms"`
	Start  float64 `json:"start"`
	After  int     `json:"after"`  // the message before it, -1 for none
	Before int     `json:"before"` // the message after it, -1 for none
}

// pktChainTime is where a chain's time went.
type pktChainTime struct {
	TotalMS  float64        `json:"totalMs"`
	Buckets  []pktTimeShare `json:"buckets"`
	Sentence string         `json:"sentence"`
	Nodes    []pktNodeTime  `json:"nodes"`
	Gap      pktClientGap   `json:"clientGap"`
}

// pktDelayFor is the network delay set on a host, by name or address.
func pktDelayFor(delays map[string]float64, name, ip string) float64 {
	if d, ok := delays[name]; ok {
		return d
	}
	return delays[ip]
}

// chainTime attributes every microsecond of a chain to exactly one bucket (8.2): at each
// instant the deepest exchange in progress decides, and inside it the last message sent:
// while that message is on the wire the time is in transit; once it has arrived, the
// host that must act next has it. That host is the one answering (waiting on it, or
// inside it when it is itself asking others) or the one asking (inside it).
func (m *pktModel) chainTime(c *pktChain, delays map[string]float64) pktChainTime {
	root := m.Exchanges[c.Root]
	T0, T1 := c.Start, c.End
	out := pktChainTime{TotalMS: (T1 - T0) * 1000}
	if T1 <= T0 {
		return out
	}
	type node struct {
		x         *pktExchange
		s, e      float64
		delegates bool // its answerer asks others while answering it
	}
	nodes := map[int]*node{}
	var nlist []*node
	for _, id := range c.members {
		x := m.Exchanges[id]
		n := &node{x: x, s: x.spanStart, e: x.spanEnd}
		if x == root {
			n.s, n.e = T0, T1
		}
		for _, ch := range x.Children {
			if cx := m.Exchanges[ch]; cx.spanEnd > cx.spanStart && !cx.Folded && m.host(cx.Client) == m.host(x.Server) {
				n.delegates = true
			}
		}
		nodes[id] = n
		if (n.e > n.s && !x.Folded) || x == root {
			nlist = append(nlist, n)
		}
	}
	sort.Slice(nlist, func(i, j int) bool { return nlist[i].s < nlist[j].s })

	// Messages that move the conversation on: those of exchanges the asker waits for,
	// and requests nobody answers (the sender carries on).
	var msgs []*pktMessage
	for _, id := range c.members {
		x := m.Exchanges[id]
		if x.Kind == "close" || x.Folded {
			continue
		}
		for _, mid := range x.Messages {
			msgs = append(msgs, &m.Messages[mid])
		}
	}
	sort.SliceStable(msgs, func(i, j int) bool { return msgs[i].Sent < msgs[j].Sent })

	bset := map[float64]bool{T0: true, T1: true}
	add := func(t float64) {
		if t > T0 && t < T1 {
			bset[t] = true
		}
	}
	for _, n := range nlist {
		add(n.s)
		add(n.e)
	}
	for _, msg := range msgs {
		add(msg.Sent)
		add(msg.Arrived)
	}
	bounds := make([]float64, 0, len(bset))
	for t := range bset {
		bounds = append(bounds, t)
	}
	sort.Float64s(bounds)

	type bkey struct{ kind, host, peer string }
	acc := map[bkey]float64{}
	var order []bkey
	nodeAcc := map[int]map[bkey]float64{}
	lastSent := map[int]*pktMessage{}
	rootClient := m.host(root.Client)
	multi := m.in.Taps > 1
	mp, np := 0, 0
	var active []*node
	gapStart, gapMS := -1.0, 0.0
	best := pktClientGap{After: -1, Before: -1}
	closeGap := func(at float64) {
		if gapStart >= 0 && gapMS > best.MS {
			best = pktClientGap{MS: gapMS, Start: gapStart, After: -1, Before: -1}
		}
		gapStart, gapMS = -1, 0
		_ = at
	}
	for i := 0; i+1 < len(bounds); i++ {
		a, b := bounds[i], bounds[i+1]
		mid := (a + b) / 2
		for mp < len(msgs) && msgs[mp].Sent <= mid {
			msg := msgs[mp]
			for id := msg.Exchange; id >= 0; id = m.Exchanges[id].Parent {
				if _, in := nodes[id]; !in {
					break
				}
				lastSent[id] = msg
				if id == root.ID {
					break
				}
			}
			mp++
		}
		for np < len(nlist) && nlist[np].s <= mid {
			active = append(active, nlist[np])
			np++
		}
		var deep *node
		kept := active[:0]
		for _, n := range active {
			if n.e < mid {
				continue
			}
			kept = append(kept, n)
			if deep == nil || n.x.Depth > deep.x.Depth || (n.x.Depth == deep.x.Depth && n.e > deep.e) {
				deep = n
			}
		}
		active = kept
		if deep == nil {
			continue
		}
		x := deep.x
		A, B := m.host(x.Client), m.host(x.Server)
		var k bkey
		msg := lastSent[x.ID]
		switch {
		case msg == nil:
			k = bkey{"inside", A, ""}
		case mid < msg.Arrived && !deep.delegates && x != root:
			// Waiting is measured at the asker's tap: from its request leaving to the
			// reply arriving, the wire both ways included.
			k = bkey{"waiting", B, ""}
			if multi && !m.tapped(B) {
				k = bkey{"unknown", B, ""}
			}
		case mid < msg.Arrived:
			k = bkey{"transit", m.host(msg.From), m.host(msg.To)}
		default:
			holder := m.host(msg.To)
			if msg.NoReply {
				holder = m.host(msg.From)
			}
			if holder != A && holder != B {
				holder = m.host(msg.From)
			}
			switch {
			case holder == B && !deep.delegates:
				k = bkey{"waiting", B, ""}
				if multi && !m.tapped(B) && x != root {
					k = bkey{"unknown", B, ""}
				}
			default:
				k = bkey{"inside", holder, ""}
			}
		}
		dt := (b - a) * 1000
		if _, ok := acc[k]; !ok {
			order = append(order, k)
		}
		acc[k] += dt
		for id := x.ID; id >= 0; id = m.Exchanges[id].Parent {
			if _, in := nodes[id]; !in {
				break
			}
			if nodeAcc[id] == nil {
				nodeAcc[id] = map[bkey]float64{}
			}
			nodeAcc[id][k] += dt
			if id == root.ID {
				break
			}
		}
		if k.kind == "inside" && k.host == rootClient {
			if gapStart < 0 {
				gapStart = a
			}
			gapMS += dt
		} else {
			closeGap(a)
		}
	}
	closeGap(T1)

	for _, k := range order {
		bk := pktTimeShare{Kind: k.kind, Host: m.nameIP(k.host), MS: acc[k], Pct: acc[k] / out.TotalMS * 100}
		if k.peer != "" {
			bk.Peer = m.nameIP(k.peer)
		}
		if d := pktDelayFor(delays, bk.Host, k.host); d > 0 && (k.kind == "waiting" || k.kind == "inside" || k.kind == "unknown") {
			bk.Note = fmt.Sprintf("includes the %s ms delay set on %s", pktNum(d), bk.Host)
		}
		out.Buckets = append(out.Buckets, bk)
	}
	sort.SliceStable(out.Buckets, func(i, j int) bool { return out.Buckets[i].MS > out.Buckets[j].MS })
	for _, bk := range out.Buckets {
		if bk.Kind == "transit" {
			continue
		}
		what := "waiting on " + bk.Host
		switch bk.Kind {
		case "inside":
			what = "inside " + bk.Host
		case "unknown":
			what = "waiting on " + bk.Host + ", which is not tapped"
		}
		out.Sentence = fmt.Sprintf("%s %% of this %s was spent %s", pktPct(bk.Pct), c.noun(), what)
		if bk.Note != "" {
			out.Sentence += " (" + bk.Note + ")"
		}
		out.Sentence += "."
		break
	}

	// Per exchange: what its asker waited, and how the answerer spent it.
	for _, id := range c.members {
		acc := nodeAcc[id]
		x := m.Exchanges[id]
		if acc == nil || x.Kind == "close" {
			continue
		}
		A, B := m.host(x.Client), m.host(x.Server)
		nt := pktNodeTime{Exchange: id, Asker: m.nameIP(A), Answerer: m.nameIP(B), DeeperMS: map[string]float64{}}
		for k, v := range acc {
			nt.WaitedMS += v
			switch {
			case k.kind == "transit":
				nt.TransitMS += v
			case k.host == B:
				nt.SelfMS += v
			case k.host == A:
				nt.AskerMS += v
			default:
				nt.DeeperMS[m.nameIP(k.host)] += v
			}
		}
		nt.Text = fmt.Sprintf("%s: %s ms", x.Label, pktNum(nt.WaitedMS))
		if len(nt.DeeperMS) > 0 {
			var parts []string
			hs := make([]string, 0, len(nt.DeeperMS))
			for h := range nt.DeeperMS {
				hs = append(hs, h)
			}
			sort.Slice(hs, func(i, j int) bool { return nt.DeeperMS[hs[i]] > nt.DeeperMS[hs[j]] })
			for _, h := range hs {
				parts = append(parts, fmt.Sprintf("%s ms on %s", pktNum(nt.DeeperMS[h]), h))
			}
			nt.Text = fmt.Sprintf("%s waited %s ms on %s, of which %s waited %s and used %s ms itself",
				nt.Asker, pktNum(nt.WaitedMS), nt.Answerer, nt.Answerer, strings.Join(parts, ", "), pktNum(nt.SelfMS))
		}
		out.Nodes = append(out.Nodes, nt)
	}

	// The client's longest silence: between which of its messages.
	if best.MS > 0 {
		end := best.Start + best.MS/1000
		var after, before *pktMessage
		for _, msg := range msgs {
			if m.host(msg.To) == rootClient && msg.Arrived <= best.Start+1e-7 {
				after = msg
			}
			if m.host(msg.From) == rootClient && msg.Sent <= best.Start+1e-7 && (after == nil || msg.Sent >= after.Arrived) {
				after = msg
			}
			if before == nil && m.host(msg.From) == rootClient && msg.Sent >= end-1e-7 {
				before = msg
			}
		}
		if after != nil {
			best.After = after.ID
		}
		if before != nil {
			best.Before = before.ID
		}
	}
	out.Gap = best
	return out
}

// nameIP names an address that is already a bare IP.
func (m *pktModel) nameIP(ip string) string {
	if n := m.in.Names[ip]; n != "" {
		return n
	}
	return ip
}

// pktNum renders milliseconds: 1,811 above 100, 1.9 below.
func pktNum(v float64) string {
	switch {
	case v >= 100:
		return pktThousands(int64(math.Round(v)))
	case v >= 10:
		return fmt.Sprintf("%.1f", v)
	case v >= 1:
		return fmt.Sprintf("%.1f", v)
	}
	return fmt.Sprintf("%.2f", v)
}

func pktThousands(n int64) string {
	s := fmt.Sprintf("%d", n)
	if n < 0 {
		return "-" + pktThousands(-n)
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func pktPct(p float64) string {
	if p >= 99.95 {
		return "100"
	}
	return fmt.Sprintf("%.1f", p)
}

// ---------------------------------------------------------------- round trips

// pktRoundTrips is how many times a chain went back and forth between two hosts in
// sequence (parallel round trips count once): each millisecond of delay between them
// adds that many milliseconds to the chain.
type pktRoundTrips struct {
	A          string  `json:"a"`
	B          string  `json:"b"`
	Sequential int     `json:"sequential"`
	Total      int     `json:"total"`
	MS         float64 `json:"ms"`
	AddsPerMS  int     `json:"addsPerMs"`
	Exchanges  []int   `json:"exchanges"`
	Sentence   string  `json:"sentence"`
}

// roundTripsOf is an exchange's own round trips: each run of messages from the asker
// that the answerer answered.
func (m *pktModel) roundTripsOf(x *pktExchange) [][2]float64 {
	var out [][2]float64
	inReq, open := false, false
	var start float64
	for _, id := range x.Messages {
		msg := &m.Messages[id]
		if msg.ctl == "ACK" || msg.ctl == "FIN" || msg.ctl == "RST" {
			continue
		}
		if msg.fromClient {
			if msg.NoReply {
				continue
			}
			if !inReq {
				inReq, start = true, msg.Sent
			}
			open = false
			continue
		}
		switch {
		case inReq:
			out = append(out, [2]float64{start, msg.Arrived})
			inReq, open = false, true
		case open:
			out[len(out)-1][1] = msg.Arrived
		}
	}
	return out
}

func (m *pktModel) chainRoundTrips(c *pktChain) []pktRoundTrips {
	type acc struct {
		a, b  string
		iv    [][2]float64
		exs   []int
		total int
	}
	pairs := map[string]*acc{}
	var keys []string
	for _, id := range c.members {
		x := m.Exchanges[id]
		if !x.Blocking || x.Folded || x.Kind == "connection" || x.Kind == "close" {
			continue
		}
		rts := m.roundTripsOf(x)
		if len(rts) == 0 {
			continue
		}
		a, b := m.name(x.Client), m.name(x.Server)
		k := a + "|" + b
		if b < a {
			k = b + "|" + a
		}
		p := pairs[k]
		if p == nil {
			p = &acc{a: a, b: b}
			pairs[k] = p
			keys = append(keys, k)
		}
		p.iv = append(p.iv, rts...)
		p.exs = append(p.exs, id)
		p.total += len(rts)
	}
	var out []pktRoundTrips
	for _, k := range keys {
		p := pairs[k]
		sort.Slice(p.iv, func(i, j int) bool { return p.iv[i][0] < p.iv[j][0] })
		n, ms := 0, 0.0
		var cur [2]float64
		for i, iv := range p.iv {
			if i == 0 || iv[0] > cur[1] {
				if i > 0 {
					ms += (cur[1] - cur[0]) * 1000
				}
				cur = iv
				n++
				continue
			}
			if iv[1] > cur[1] {
				cur[1] = iv[1]
			}
		}
		ms += (cur[1] - cur[0]) * 1000
		rt := pktRoundTrips{A: p.a, B: p.b, Sequential: n, Total: p.total, MS: ms, AddsPerMS: n, Exchanges: p.exs}
		unit := "milliseconds"
		if n == 1 {
			unit = "millisecond"
		}
		rt.Sentence = fmt.Sprintf("%s ↔ %s: %d in sequence. Each millisecond of delay between them adds %d %s to this %s.",
			p.a, p.b, n, n, unit, c.noun())
		out = append(out, rt)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Sequential > out[j].Sequential })
	return out
}

// ---------------------------------------------------------------- findings

// pktFinding is one thing worth saying about a chain, with what it rests on.
type pktFinding struct {
	Kind      string   `json:"kind"`
	Severity  string   `json:"severity"` // error | warning | info
	Title     string   `json:"title"`
	Text      string   `json:"text"`
	Chain     int      `json:"chain"`
	Exchanges []int    `json:"exchanges,omitempty"`
	Messages  []int    `json:"messages,omitempty"`
	Frames    []int    `json:"frames,omitempty"`
	Hosts     []string `json:"hosts,omitempty"`
	At        float64  `json:"at"`
}

// Thresholds of the chain findings.
const (
	pktChattyRoundTrips = 4    // sequential round trips to one host in one chain
	pktDependencyShare  = 50.0 // % of a chain waiting on one dependency
	pktFirstByteShare   = 10.0 // % of a chain in DNS and TCP handshakes
	pktFirstByteMinMS   = 1.0
	pktClientDelayShare = 10.0 // % of a chain in one silence inside the client
	pktClientDelayMinMS = 1.0
)

// chainFindings reads a chain for the findings of 8.4.
func (m *pktModel) chainFindings(c *pktChain, t pktChainTime, rts []pktRoundTrips) []pktFinding {
	var out []pktFinding
	root := m.Exchanges[c.Root]
	rc, rs := m.name(root.Client), m.name(root.Server)
	framesOf := func(ids ...int) []int {
		var f []int
		for _, id := range ids {
			f = append(f, m.Exchanges[id].Frames...)
		}
		return pktUniqueSorted(f)
	}

	// The reason is on another hop: an exchange the client sees fail, and under it a
	// dependency that failed first.
	for _, id := range c.members {
		f := m.Exchanges[id]
		if f.Depth > 2 || f.Outcome != "error" || f.Kind == "connection" || f.Kind == "close" || f.Kind == "connect" {
			continue
		}
		if strings.HasSuffix(f.ErrClass, "by client") {
			continue
		}
		var dep *pktExchange
		for _, sid := range m.subtree(id)[1:] {
			d := m.Exchanges[sid]
			if d.Outcome != "error" || d.Kind == "close" || (d.Stream >= 0 && d.Stream == f.Stream) {
				continue
			}
			if d.End <= f.End+1e-6 && (dep == nil || d.End > dep.End) {
				dep = d
			}
		}
		if dep == nil {
			continue
		}
		told := "The client was told " + f.Result
		if f.ErrCode != "" {
			told = fmt.Sprintf("%s answered %s to the client", m.name(f.Server), f.Result)
		}
		if f.Outcome == "error" && f.ErrCode == "" && strings.HasPrefix(f.ErrClass, "closed") {
			told = fmt.Sprintf("%s closed the %s", m.name(f.Server), strings.ToLower(strings.Fields(f.Label)[0]))
		}
		op := strings.ToLower(strings.TrimSuffix(dep.Command, "Request"))
		if op == "" {
			op = strings.ToLower(dep.Kind)
		}
		as := ""
		if dep.DN != "" {
			as = " as " + dep.DN
		} else if dep.Name != "" {
			as = " for " + dep.Name
		}
		text := fmt.Sprintf("%s %s ms after %s answered %s to the %s%s.", told, pktNum((f.End-dep.End)*1000),
			dep.Proto, dep.Result, op, as)
		if f.End < dep.End {
			text = fmt.Sprintf("%s; %s answered %s to the %s%s.", told, dep.Proto, dep.Result, op, as)
		}
		// The directory's own reason (Active Directory's "data 52e" sub-code), which the
		// refusal on the client's hop never carries (pktmysqlldapreason.go).
		if r := m.directoryReason(dep); r != "" && r != dep.Result {
			text += " The directory's reason: " + strings.TrimPrefix(r, dep.Result+", ") + "."
		}
		out = append(out, pktFinding{Kind: "reason-elsewhere", Severity: "error", Title: "The reason is on another hop",
			Text: text, Chain: c.ID, Exchanges: []int{f.ID, dep.ID}, Frames: framesOf(f.ID, dep.ID),
			Hosts: []string{m.name(dep.Client), m.name(dep.Server)}, At: dep.End})
	}

	// No dependency was asked: a refused login with nothing under it, where other logins
	// to the same server asked a directory.
	if a := m.authOf(root); a != nil && a.Outcome == "error" && !strings.HasSuffix(a.ErrClass, "by client") {
		asked := false
		for _, sid := range m.subtree(a.ID)[1:] {
			if m.Exchanges[sid].Stream != a.Stream {
				asked = true
			}
		}
		if !asked {
			if dep := m.dependencyOf(m.host(a.Server)); dep != nil {
				out = append(out, pktFinding{Kind: "no-dependency", Severity: "warning", Title: "No dependency was asked",
					Text: fmt.Sprintf("%s refused this login without asking %s (other logins to %s asked %s).",
						m.name(a.Server), dep.Proto, m.name(a.Server), m.name(dep.Server)),
					Chain: c.ID, Exchanges: []int{a.ID, dep.ID}, Frames: framesOf(a.ID), Hosts: []string{m.name(a.Server)}, At: a.End})
			}
		}
	}

	// Time is in a dependency.
	for _, b := range t.Buckets {
		if (b.Kind == "waiting" || b.Kind == "unknown") && b.Pct > pktDependencyShare && b.Host != rc && b.Host != rs {
			text := t.Sentence
			if !strings.Contains(text, b.Host) {
				text = fmt.Sprintf("%s %% of this %s was spent waiting on %s.", pktPct(b.Pct), c.noun(), b.Host)
			}
			var exs []int
			for _, id := range c.members {
				if x := m.Exchanges[id]; m.name(x.Server) == b.Host && x.Blocking {
					exs = append(exs, id)
				}
			}
			out = append(out, pktFinding{Kind: "time-in-dependency", Severity: "warning", Title: "Time is in a dependency",
				Text: text, Chain: c.ID, Exchanges: exs, Hosts: []string{b.Host}, At: c.Start})
		}
	}

	// Chatty dependency: many sequential round trips to one host, or a lookup and a new
	// connection for every operation.
	for _, r := range rts {
		if r.Sequential < pktChattyRoundTrips || (r.A == rc && r.B == rs) || (r.A == rs && r.B == rc) {
			continue
		}
		out = append(out, pktFinding{Kind: "chatty", Severity: "warning", Title: "Chatty dependency",
			Text: fmt.Sprintf("%s and %s went back and forth %d times one after another in this %s (%s ms). Each millisecond of delay between them adds %d ms.",
				r.A, r.B, r.Sequential, c.noun(), pktNum(r.MS), r.Sequential),
			Chain: c.ID, Exchanges: r.Exchanges, Hosts: []string{r.A, r.B}, At: c.Start})
	}
	perHost := map[string][]int{}
	for _, id := range c.members {
		x := m.Exchanges[id]
		if x.Kind == "lookup" && x.Link != nil && x.Link.Rule == "named: DNS answer" && x.Depth > 1 {
			k := m.name(x.Client) + "|" + x.Name
			perHost[k] = append(perHost[k], id)
		}
	}
	for k, ids := range perHost {
		if len(ids) < 2 {
			continue
		}
		f := strings.SplitN(k, "|", 2)
		out = append(out, pktFinding{Kind: "chatty", Severity: "warning", Title: "A lookup and a new connection per operation",
			Text:  fmt.Sprintf("%s looked up %s and opened a new connection %d times in this %s.", f[0], f[1], len(ids), c.noun()),
			Chain: c.ID, Exchanges: ids, Hosts: []string{f[0]}, At: m.Exchanges[ids[0]].Start})
	}

	// Slow before the first byte: name lookups and TCP handshakes.
	var iv [][2]float64
	var hsx []int
	for _, id := range c.members {
		x := m.Exchanges[id]
		if (x.Kind == "lookup" || x.Kind == "connect") && x.End > x.Start {
			iv = append(iv, [2]float64{x.Start, x.End})
			hsx = append(hsx, id)
		}
	}
	if ms := pktUnionMS(iv); c.DurMS > 0 && ms >= pktFirstByteMinMS && ms/c.DurMS*100 >= pktFirstByteShare {
		out = append(out, pktFinding{Kind: "slow-first-byte", Severity: "info", Title: "Slow before the first byte",
			Text: fmt.Sprintf("Name lookups and TCP handshakes took %s ms of this %s's %s ms (%s %%).",
				pktNum(ms), c.noun(), pktNum(c.DurMS), pktPct(ms/c.DurMS*100)),
			Chain: c.ID, Exchanges: hsx, At: c.Start})
	}

	// Client-side delay: the longest silence inside the client.
	if g := t.Gap; c.DurMS > 0 && g.MS >= pktClientDelayMinMS && g.MS/c.DurMS*100 >= pktClientDelayShare {
		between := ""
		var msgs []int
		if g.After >= 0 && g.Before >= 0 {
			between = fmt.Sprintf(" between %s and %s", pktShort(m.Messages[g.After].Label), pktShort(m.Messages[g.Before].Label))
			msgs = []int{g.After, g.Before}
		}
		out = append(out, pktFinding{Kind: "client-delay", Severity: "info", Title: "Client-side delay",
			Text: fmt.Sprintf("%s spent %s ms%s with nothing on the wire (%s %% of this %s).",
				rc, pktNum(g.MS), between, pktPct(g.MS/c.DurMS*100), c.noun()),
			Chain: c.ID, Messages: msgs, Hosts: []string{rc}, At: g.Start})
	}

	// Secret in the clear.
	seen := map[string]bool{}
	for _, id := range c.members {
		x := m.Exchanges[id]
		for _, mid := range x.Messages {
			msg := &m.Messages[mid]
			for _, s := range msg.Secrets {
				if s.Kind != "password" && s.Kind != "authorization" {
					continue
				}
				if msg.Encrypted || m.streamTLSBefore(msg) {
					continue
				}
				k := fmt.Sprintf("%d|%s", mid, s.Proto)
				if seen[k] {
					continue
				}
				seen[k] = true
				out = append(out, pktFinding{Kind: "secret-clear", Severity: "error", Title: "Secret in the clear",
					Text:  pktSecretClearText(s, m.name(msg.From), m.name(msg.To)),
					Chain: c.ID, Exchanges: []int{id}, Messages: []int{mid}, Frames: msg.Frames,
					Hosts: []string{m.name(msg.From), m.name(msg.To)}, At: msg.Sent})
			}
		}
	}

	// Not tapped.
	for _, b := range t.Buckets {
		if b.Kind == "unknown" && b.MS > 0 {
			out = append(out, pktFinding{Kind: "not-tapped", Severity: "info", Title: "Not tapped",
				Text: fmt.Sprintf("%s ms of this %s (%s %%) was spent waiting on %s, which has no tap: whether it waited on something else is unknown. Add a tap on %s and capture again.",
					pktNum(b.MS), c.noun(), pktPct(b.Pct), b.Host, b.Host),
				Chain: c.ID, Hosts: []string{b.Host}, At: c.Start})
		}
	}

	// Lost between two taps.
	for _, id := range c.members {
		for _, no := range m.Exchanges[id].Frames {
			p := m.packet(no)
			if p == nil {
				continue
			}
			for _, is := range p.Issues {
				if strings.HasPrefix(is, "Not seen at") {
					out = append(out, pktFinding{Kind: "lost", Severity: "warning", Title: "Lost between two taps",
						Text:  fmt.Sprintf("Frame %d (%s → %s): %s.", no, m.name(p.Src), m.name(p.Dst), is),
						Chain: c.ID, Exchanges: []int{id}, Frames: []int{no}, Hosts: []string{m.name(p.Src), m.name(p.Dst)}, At: p.TSUnix})
				}
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return pktSeverityRank(out[i].Severity) < pktSeverityRank(out[j].Severity) })
	return out
}

func pktSeverityRank(s string) int {
	switch s {
	case "error":
		return 0
	case "warning":
		return 1
	}
	return 2
}

// streamTLSBefore reports whether the message's connection had switched to TLS before it.
func (m *pktModel) streamTLSBefore(msg *pktMessage) bool {
	if msg.Stream < 0 {
		return false
	}
	m.tlsOnce.Do(func() {
		m.tlsAt = map[int]float64{}
		for _, x := range m.Exchanges {
			if x.Kind == "tls" && x.Outcome == "ok" && x.Stream >= 0 {
				if t, ok := m.tlsAt[x.Stream]; !ok || x.Start < t {
					m.tlsAt[x.Stream] = x.Start
				}
			}
		}
	})
	t, ok := m.tlsAt[msg.Stream]
	return ok && t < msg.Sent
}

// dependencyOf is an exchange another login to this server made to a different host,
// the evidence that logins here normally ask a dependency.
func (m *pktModel) dependencyOf(server string) *pktExchange {
	m.depOnce.Do(func() {
		m.deps = map[string]*pktExchange{}
		for _, a := range m.Exchanges {
			h := m.host(a.Server)
			if a.Kind != "auth" || m.deps[h] != nil {
				continue
			}
			for _, sid := range m.subtree(a.ID)[1:] {
				d := m.Exchanges[sid]
				if d.Stream != a.Stream && d.Kind != "lookup" && d.Kind != "connection" && d.Kind != "connect" && d.Kind != "close" {
					m.deps[h] = d
					break
				}
			}
		}
	})
	return m.deps[server]
}

// pktUnionMS is the total length of a set of intervals, overlaps counted once.
func pktUnionMS(iv [][2]float64) float64 {
	if len(iv) == 0 {
		return 0
	}
	sort.Slice(iv, func(i, j int) bool { return iv[i][0] < iv[j][0] })
	total := 0.0
	cur := iv[0]
	for _, x := range iv[1:] {
		if x[0] > cur[1] {
			total += cur[1] - cur[0]
			cur = x
			continue
		}
		if x[1] > cur[1] {
			cur[1] = x[1]
		}
	}
	total += cur[1] - cur[0]
	return total * 1000
}

// pktShort is a message label cut for a sentence.
func pktShort(s string) string {
	if i := strings.Index(s, " — "); i > 0 {
		s = s[:i]
	}
	if i := strings.Index(s, " ("); i > 0 && i > 8 {
		s = s[:i]
	}
	return pktEllipsis(s, 60)
}

// ---------------------------------------------------------------- chain detail

// pktChainDetail is one chain with everything the Waterfall and the side panel draw.
type pktChainDetail struct {
	Chain      *pktChain       `json:"chain"`
	Tree       []*pktExchange  `json:"tree"`
	Time       pktChainTime    `json:"time"`
	RoundTrips []pktRoundTrips `json:"roundTrips"`
	Findings   []pktFinding    `json:"findings"`
}

func (m *pktModel) chainDetail(id int, delays map[string]float64) *pktChainDetail {
	if id < 0 || id >= len(m.Chains) {
		return nil
	}
	c := m.Chains[id]
	t := m.chainTime(c, delays)
	rts := m.chainRoundTrips(c)
	d := &pktChainDetail{Chain: c, Time: t, RoundTrips: rts, Findings: m.chainFindings(c, t, rts)}
	for _, x := range c.members {
		d.Tree = append(d.Tree, m.Exchanges[x])
	}
	return d
}

// pktSecretClearText is the text of a "Secret in the clear" finding: whose secret it is
// when the message names the account (an LDAP bind's DN, a login's user), its size, and
// the two ends it crossed between.
func pktSecretClearText(s pktSecret, from, to string) string {
	of := ""
	if s.Who != "" {
		of = " of " + s.Who
	}
	return fmt.Sprintf("%s %s%s, %d bytes, crossed %s → %s unencrypted. It is in this capture (masked here).",
		s.Proto, s.Kind, of, s.Bytes, from, to)
}
