package main

// pktexpect_cluster.go — answering the chain lines that are about the cluster rather than
// one connection (election, failover, commit, write-set, routed, redirect, sync) from
// the derived chains of pktchain_cluster.go and pktchain_flow.go, and a statement's
// outcome from its exchange when no action tells it. A line is "unknown" only when the
// capture lacks the traffic, and then the answer says which tap or port is missing.

import (
	"fmt"
	"sort"
	"strings"
)

// pktDerivedKinds maps a recipe's chain name to the derived chain kind that answers it.
var pktDerivedKinds = map[string]string{
	"election": "election", "failover": "failover", "commit": "commit", "write-set": "commit",
	"routed": "routed", "redirect": "redirect", "sync": "sync",
}

// pktCheckDerivedChain answers a chain line from the derived chains.
func pktCheckDerivedChain(env *pktExpectEnv, e pktExpect) (pktExpectResult, bool) {
	kind, ok := pktDerivedKinds[e.Chain]
	if !ok {
		return pktExpectResult{}, false
	}
	m := env.exchangesModel()
	if m == nil {
		return pktExpectResult{}, false
	}
	var all, inWin []*pktChain
	for _, c := range m.Chains {
		if !c.Derived || c.Kind != kind {
			continue
		}
		if e.Chain == "write-set" && (c.Episode == nil || c.Episode.Engine != "Galera") {
			continue
		}
		all = append(all, c)
		if env.chainInAction(c) {
			inWin = append(inWin, c)
		}
	}
	cands := inWin
	// Prefer the chains whose root is at the server of the path.
	if srv := pktRoleAddrs(env, pktPathServer); len(srv) > 0 && kind != "election" && kind != "failover" {
		var at []*pktChain
		for _, c := range cands {
			r := m.Exchanges[c.Root]
			if pktIn(m.host(r.Server), srv) || pktIn(m.host(r.Client), srv) {
				at = append(at, c)
			}
		}
		if len(at) > 0 {
			cands = at
		}
	}
	want := e.Seen == nil || *e.Seen
	if e.Count != nil {
		return pktExpectResult{State: pktPassFail(e.Count.holds(float64(len(cands)))),
			Seen: fmt.Sprintf("%d %s chain(s)", len(cands), e.Chain)}, true
	}
	if !want {
		if len(cands) == 0 {
			return pktExpectResult{State: "pass", Seen: "no " + e.Chain + " in the capture"}, true
		}
		return pktExpectResult{State: "fail", Seen: pktDescribeDerived(m, cands[len(cands)-1], kind)}, true
	}
	if len(cands) == 0 {
		st, seen := m.missingDerived(env, e.Chain, kind, len(all))
		return pktExpectResult{State: st, Seen: seen}, true
	}
	// The latest finished chain answers (an election still open at the end of the
	// capture only when no other is there); for an outcome, the latest one that has it.
	c := cands[len(cands)-1]
	for i := len(cands) - 1; i >= 0; i-- {
		if cands[i].Outcome != "open" {
			c = cands[i]
			break
		}
	}
	if e.Outcome != "" && e.Outcome != "any" {
		for i := len(cands) - 1; i >= 0; i-- {
			if cands[i].Outcome == e.Outcome {
				c = cands[i]
				break
			}
		}
	}
	seen := pktDescribeDerived(m, c, kind)
	if len(cands) > 1 {
		seen += fmt.Sprintf(" (%d %s chains; this is the latest that fits)", len(cands), e.Chain)
	}
	switch {
	case e.RoundTrips != nil:
		n, how := m.derivedRoundTrips(env, c, kind, e.RoundTrips.Between)
		if n < 0 {
			return pktExpectResult{State: "unknown", Seen: how}, true
		}
		return pktExpectResult{State: pktPassFail(e.RoundTrips.holds(float64(n))), Seen: how + "; " + seen}, true
	case e.DurationMs != nil:
		ms, what := c.DurMS, "the chain took"
		if kind == "failover" && c.Episode != nil && c.Episode.OutageMS > 0 {
			ms, what = c.Episode.OutageMS, "clients could not write for"
		}
		return pktExpectResult{State: pktPassFail(e.DurationMs.holds(ms)), Seen: fmt.Sprintf("%s %s ms; %s", what, pktNum(ms), seen)}, true
	case e.Result != nil:
		code := c.Outcome
		if r := m.Exchanges[c.Root]; r.ErrCode != "" {
			code = r.ErrCode
		} else if c.Outcome == "ok" {
			code = "0"
		}
		return pktExpectResult{State: pktPassFail(string(*e.Result) == code), Seen: "result " + code + ": " + seen}, true
	}
	switch e.Outcome {
	case "", "any":
		return pktExpectResult{State: "pass", Seen: seen}, true
	default:
		return pktExpectResult{State: pktPassFail(c.Outcome == e.Outcome), Seen: seen}, true
	}
}

// chainInAction: elections and failovers follow the action that caused them (a stop, a
// step-down), so any that ended after it started counts; other chains overlap its run.
func (env *pktExpectEnv) chainInAction(c *pktChain) bool {
	a := env.Action
	if a == nil || a.StartedAt == 0 {
		return true
	}
	if c.Kind == "election" || c.Kind == "failover" {
		return c.End >= a.StartedAt-1
	}
	end := a.EndedAt
	if end == 0 {
		end = a.StartedAt + 3600
	}
	return c.End >= a.StartedAt-0.5 && c.Start <= end+0.5
}

func pktDescribeDerived(m *pktModel, c *pktChain, kind string) string {
	s := fmt.Sprintf("%s: %s in %s ms", c.Label, c.Outcome, pktNum(c.DurMS))
	if c.Summary != "" {
		s += ". " + c.Summary
	}
	return s
}

// derivedRoundTrips counts the turns between the two roles inside the chain: a host of
// the first asked, a host of the second answered. A role the capture has no tap in is
// read from the chain: server is the host that answered the client, member, replica and
// shard the hosts it replicated or routed to, client the asker.
func (m *pktModel) derivedRoundTrips(env *pktExpectEnv, c *pktChain, kind string, between []string) (int, string) {
	root := m.Exchanges[c.Root]
	others := map[string]bool{}
	if c.Episode != nil {
		for _, id := range c.members {
			x := m.Exchanges[id]
			for _, a := range []string{x.Client, x.Server} {
				h := m.host(a)
				if h != m.host(root.Server) && h != m.host(root.Client) {
					others[h] = true
				}
			}
		}
	}
	role := func(r string) (map[string]bool, string) {
		out := map[string]bool{}
		if ips := pktRoleAddrs(env, r); len(ips) > 0 {
			for _, ip := range ips {
				out[ip] = true
			}
			return out, r
		}
		switch strings.ToLower(r) {
		case "server", "database", "primary", "source", "router", "proxy":
			out[m.host(root.Server)] = true
		case "client":
			out[m.host(root.Client)] = true
		default: // member, replica, shard, backend, standby
			for h := range others {
				out[h] = true
			}
		}
		names := []string{}
		for h := range out {
			names = append(names, m.nameOrIP(h))
		}
		sort.Strings(names)
		return out, r + " (" + strings.Join(names, ", ") + ", from the chain)"
	}
	if len(between) != 2 {
		rts := m.chainRoundTrips(c)
		if len(rts) == 0 {
			return 0, "no round trips in the chain"
		}
		return rts[0].Sequential, rts[0].Sentence
	}
	a, an := role(between[0])
	b, bn := role(between[1])
	if len(a) == 0 || len(b) == 0 {
		missing := between[1]
		if len(a) == 0 {
			missing = between[0]
		}
		return -1, fmt.Sprintf("the chain names no %s and the capture has no tap in that role: tap the %s", missing, missing)
	}
	end := c.End
	n1, t1 := m.memberTurns(a, b, c.Start, end)
	n2, t2 := m.memberTurns(b, a, c.Start, end)
	n, t := n1, t1
	if n2 > n {
		n, t = n2, t2
	}
	return n, fmt.Sprintf("%d round trip(s) in sequence between %s and %s while the %s ran (%d in all)", n, an, bn, c.noun2(), t)
}

func (c *pktChain) noun2() string {
	if c.Kind == "routed" {
		return "routed command"
	}
	return c.Kind
}

// missingDerived says why there is no chain: the traffic is there and the thing did
// not happen (fail), or the capture lacks the traffic (unknown, naming the tap).
func (m *pktModel) missingDerived(env *pktExpectEnv, name, kind string, outside int) (string, string) {
	d := m.in.D
	if outside > 0 {
		return "fail", fmt.Sprintf("%d %s chain(s) in the capture, none while the action ran", outside, name)
	}
	count := func(f func(p *pktPacket) bool) (int, float64) {
		n, first, last := 0, 0.0, 0.0
		for i := range d.Packets {
			p := &d.Packets[i]
			if f(p) {
				if n == 0 {
					first = p.TSUnix
				}
				last = p.TSUnix
				n++
			}
		}
		return n, last - first
	}
	switch kind {
	case "election", "failover":
		type src struct {
			what string
			f    func(p *pktPacket) bool
		}
		for _, s := range []src{
			{"MongoDB heartbeats", func(p *pktPacket) bool { return p.Command == "replSetHeartbeat" }},
			{"cluster-bus messages", func(p *pktPacket) bool { return strings.HasPrefix(p.Proto, "Valkey/bus") }},
			{"Sentinel messages", func(p *pktPacket) bool {
				return strings.HasPrefix(p.Proto, "Valkey") && (strings.Contains(p.Info, "__sentinel__") || strings.Contains(p.Info, "SENTINEL "))
			}},
			{"etcd messages", func(p *pktPacket) bool { return strings.HasPrefix(p.Proto, "etcd") }},
		} {
			if n, span := count(s.f); n > 0 {
				return "fail", fmt.Sprintf("%d %s over %s s between the members, and no %s in them", n, s.what, pktNum(span), name)
			}
		}
		return "unknown", "no election traffic in the capture: no replSetRequestVotes or heartbeats (MongoDB, 27017), no cluster bus (Valkey, 16379), no Sentinel votes (26379), no Patroni leader key on etcd (2379). The votes run between the members, not to the client: tap every member with those ports in the path"
	case "commit":
		writes := 0
		for _, x := range m.Exchanges {
			if pktIsWrite(x) && pktClientProto(x.Proto) && env.inAction(x) {
				writes++
			}
		}
		if writes == 0 {
			return "unknown", "no client write (INSERT, SET, insert…) in the capture"
		}
		if n, _ := count(pktReplPacket); n > 0 {
			return "fail", fmt.Sprintf("%d write(s) in the capture and %d replication messages, but none followed a write within %s ms of its answer", writes, n, pktNum(pktReplShipS*1000))
		}
		if name == "write-set" {
			return "unknown", fmt.Sprintf("%d write(s) but no Galera write-set: tap the member the client wrote to with port 4567 in the path", writes)
		}
		return "unknown", fmt.Sprintf("%d write(s) but none of the server's replication traffic: tap the server with its replication links in the path (MySQL binlog dump on 3306, PostgreSQL walsender on 5432, MongoDB oplog on 27017, Valkey replica link on 6379, Galera 4567)", writes)
	case "routed":
		return "unknown", "no command sent on by a router: tap the router (mongos, ProxySQL, PgBouncer, HAProxy) and its backends, with both ports in the path"
	case "redirect":
		if n, _ := count(func(p *pktPacket) bool { return p.Proto == "Valkey" && p.Dir == "c2s" }); n > 0 {
			return "fail", fmt.Sprintf("%d Valkey commands and no MOVED or ASK among their answers", n)
		}
		return "unknown", "no Valkey client traffic in the capture"
	case "sync":
		return "unknown", "no replica (re)started replication in the capture (no PSYNC, COM_BINLOG_DUMP or START_REPLICATION): replication links outlive captures; restart the replica's link while capturing (CLIENT KILL TYPE master, STOP/START REPLICA, a walreceiver restart)"
	}
	return "unknown", "no " + name + " chain"
}

// pktHousekeeping are the commands drivers and clients send on their own, which are not
// the statement a recipe ran.
var pktHousekeeping = map[string]bool{
	"hello": true, "ismaster": true, "endsessions": true, "ping": true, "buildinfo": true, "saslstart": true,
	"saslcontinue": true, "killcursors": true, "getparameter": true, "auth": true, "client": true, "select": true,
	"quit": true, "command": true, "info": true, "com_quit": true, "com_ping": true, "terminate": true,
}

// pktCheckStatementByModel answers a statement's outcome from its exchange when no
// finished action tells it: the last command from the client to the front of the path.
func pktCheckStatementByModel(env *pktExpectEnv, e pktExpect) (pktExpectResult, bool) {
	if a := env.Action; a != nil && (a.State == "done" || a.State == "failed") {
		return pktExpectResult{}, false
	}
	if e.Outcome == "" || e.RoundTrips != nil {
		return pktExpectResult{}, false
	}
	m := env.exchangesModel()
	if m == nil {
		return pktExpectResult{}, false
	}
	clients := pktRoleAddrs(env, pktPathClient)
	front := pktRoleAddrs(env, pktPathServer)
	if p := pktRoleAddrs(env, pktPathProxy); len(p) > 0 {
		front = p
	}
	var last *pktExchange
	for _, x := range m.Exchanges {
		if x.Kind != "command" || !pktClientProto(x.Proto) || !env.inAction(x) || !x.Blocking || pktHousekeeping[strings.ToLower(x.Command)] {
			continue
		}
		if len(clients) > 0 && !pktIn(m.host(x.Client), clients) {
			continue
		}
		if len(front) > 0 && !pktIn(m.host(x.Server), front) {
			continue
		}
		if last == nil || x.Start > last.Start {
			last = x
		}
	}
	if last == nil {
		return pktExpectResult{}, false
	}
	seen := fmt.Sprintf("“%s” from %s to %s: %s in %s ms", pktShort(last.Label), m.name(last.Client), m.name(last.Server), last.Outcome, pktNum(last.DurMS))
	if last.ErrCode != "" {
		seen += " (" + last.ErrCode + ")"
	}
	if e.Outcome == "any" {
		return pktExpectResult{State: "pass", Seen: seen}, true
	}
	return pktExpectResult{State: pktPassFail(last.Outcome == e.Outcome), Seen: seen}, true
}
