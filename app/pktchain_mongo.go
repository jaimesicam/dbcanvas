package main

// pktchain_mongo.go — MongoDB's link rules for the chain (pktchain.go), and the
// Kerberos ones a MongoDB GSSAPI login needs.
//
// The decoder exposes what ties MongoDB messages together as packet keys
// (pktmongolink.go). These rules read them:
//
//	named: $client.mongos.client   a routed shard command → the client's command at mongos.
//	                               mongos writes the client connection's ip:port into every
//	                               command it routes, so the link is exact; it is also the
//	                               only in-band way to tell two mongos on one host apart.
//	named: oplog ts                a write → the oplog batches that carried it to each
//	                               secondary (entry ts = the reply's optime).
//	named: durableOpTime           a w:majority (or w:N) write → the secondaries'
//	                               replSetUpdatePosition that completed its write concern.
//	named: service ticket          a GSSAPI saslStart → the client's TGS-REQ for the service
//	                               its AP-REQ names (mongod itself never talks to the KDC).
//	protocol: KRB error 52         a KDC's RESPONSE_TOO_BIG over UDP → the same request over TCP.
//	named: same application        the logins one driver makes on its other connections to
//	                               the same server while its first is open (mongosh: 3).
//	named: StaleConfig refresh     a router's routing refresh (aggregate config.collections
//	                               $match {_id: ns}) right after a shard answered StaleConfig
//	                               for that ns: under the client's command the stale attempt
//	                               was for. The refresh carries no session or client id; the
//	                               namespace and the window name it.
//	window: TLS logins             mongosh's three TLS connections to one server, opened
//	                               within pktTLSLoginWindowS of each other: under the first.
//	                               Weak: the logins are encrypted, so only timing ties them.
//
// Chunk migrations by sessionId are derived chains (pktchain_mongomig.go); election chains
// by term are in pktchain_cluster.go.

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

func init() {
	pktAddLinkRule(pktLinkRule{Name: "named: $client.mongos.client", Strength: "strong", Apply: pktRuleMongosClient})
	pktAddLinkRule(pktLinkRule{Name: "named: oplog ts / durableOpTime", Strength: "strong", Apply: pktRuleMongoWriteConcern})
	pktAddLinkRule(pktLinkRule{Name: "named: service ticket", Strength: "strong", Apply: pktRuleKrbServiceTicket})
	pktAddLinkRule(pktLinkRule{Name: "protocol: KRB error 52", Strength: "strong", Apply: pktRuleKrbTCPFallback})
	pktAddLinkRule(pktLinkRule{Name: "named: same application", Strength: "strong", Apply: pktRuleMongoSameApp})
	pktAddLinkRule(pktLinkRule{Name: "named: StaleConfig refresh", Strength: "strong", Apply: pktRuleMongoStaleRefresh})
	pktAddLinkRule(pktLinkRule{Name: "window: TLS logins", Strength: "weak", Apply: pktRuleMongoTLSLogins})
}

// exKeys merges the link keys of an exchange's own messages from one side (the asker's
// when client is true). Children's messages are not included.
func (m *pktModel) exKeys(x *pktExchange, client bool) map[string]string {
	var out map[string]string
	for _, id := range x.Messages {
		msg := &m.Messages[id]
		if msg.fromClient != client {
			continue
		}
		for _, no := range msg.Frames {
			p := m.packet(no)
			if p == nil || len(p.keys) == 0 {
				continue
			}
			if out == nil {
				out = map[string]string{}
			}
			for k, v := range p.keys {
				if old := out[k]; old != "" && old != v {
					out[k] = old + "," + v
				} else {
					out[k] = v
				}
			}
		}
	}
	return out
}

// pktKeyHas reports whether a comma-joined key value holds v.
func pktKeyHas(list, v string) bool {
	for _, x := range strings.Split(list, ",") {
		if x == v {
			return true
		}
	}
	return false
}

// pktRuleMongosClient: a command mongos routed to a shard carries
// $client.mongos.client = the ip:port of the client connection it is serving. The
// command on that connection that was open at the time is its cause.
func pktRuleMongosClient(m *pktModel) {
	byClient := map[string][]*pktExchange{}
	for _, x := range m.Exchanges {
		switch x.Kind {
		case "command", "auth", "transaction":
			byClient[x.Client] = append(byClient[x.Client], x)
		}
	}
	for _, list := range byClient {
		sort.Slice(list, func(i, j int) bool { return list[i].Start < list[j].Start })
	}
	connOf := map[string]*pktExchange{}
	for _, x := range m.Exchanges {
		if x.Kind == "connection" {
			connOf[x.Client] = x
		}
	}
	for _, u := range m.Exchanges {
		if u.Kind != "command" || u.Link != nil {
			continue
		}
		// A getMore under its aggregate stays there: the aggregate is linked.
		if u.Parent >= 0 {
			if px := m.Exchanges[u.Parent]; px.Kind == "command" && px.Stream == u.Stream {
				continue
			}
		}
		k := m.exKeys(u, true)
		client := k["mongos.client"]
		if client == "" || strings.Contains(client, ",") {
			continue
		}
		host := k["mongos.host"]
		// The client's command open when this was sent: on one connection the client's
		// commands follow each other, so it is the latest started (the innermost when an
		// auth phase and its step start together).
		var best *pktExchange
		for _, x := range byClient[client] {
			if x.ID == u.ID || x.Start > u.Start {
				continue
			}
			if best == nil || x.Start > best.Start || (x.Start == best.Start && x.Kind == "command") {
				best = x
			}
		}
		why := fmt.Sprintf("mongos %s routed this for client connection %s ($client.mongos.client)", host, client)
		if best != nil && best.End+0.001 < u.Start {
			// The client's last command had finished: the routed command belongs to
			// the connection, not to a command of it (a cursor kept open, a session end).
			best = nil
		}
		if best == nil {
			best = connOf[client]
		}
		if best == nil {
			continue
		}
		if lsid := k["lsid"]; lsid != "" {
			if bk := m.exKeys(best, true); bk["lsid"] == lsid {
				why += ", same session lsid " + mongoShortLsid(lsid)
			}
		}
		m.link(u.ID, best.ID, pktLink{Rule: "named: $client.mongos.client", Strength: "strong", Why: why})
	}
}

// pktRuleMongoWriteConcern links a write to the oplog batches that carried its entry to
// the secondaries, and a w:majority / w:N write to the replSetUpdatePosition that
// completed its write concern: the k-th secondary (k = what the concern needs beyond the
// primary) whose own durable (majority, or j) or applied (w:N) optime reached the write's.
func pktRuleMongoWriteConcern(m *pktModel) {
	type replpos struct {
		x    *pktExchange
		keys map[string]string
	}
	byServer := map[string][]replpos{}    // replSetUpdatePosition requests by the primary's host
	oplogs := map[string][]*pktExchange{} // oplog batches by the primary's host
	memberOf := map[string]int{}          // a member's IP → its memberId, from heartbeats
	for _, x := range m.Exchanges {
		switch {
		case x.Command == "replSetUpdatePosition" && x.Kind == "command":
			k := m.exKeys(x, true)
			if k != nil {
				byServer[m.host(x.Server)] = append(byServer[m.host(x.Server)], replpos{x, k})
			}
		case x.Command == "replSetHeartbeat":
			if k := m.exKeys(x, true); k["hb.fromId"] != "" {
				if id, err := strconv.Atoi(k["hb.fromId"]); err == nil {
					memberOf[m.host(x.Client)] = id
				}
			}
		case x.Kind == "push" || x.Kind == "command":
			if k := m.exKeys(x, false); k["oplog.ts"] != "" {
				oplogs[m.host(x.Server)] = append(oplogs[m.host(x.Server)], x)
			}
		}
	}
	for _, list := range byServer {
		sort.Slice(list, func(i, j int) bool { return list[i].x.Start < list[j].x.Start })
	}
	for _, w := range m.Exchanges {
		if w.Kind != "command" {
			continue
		}
		k := m.exKeys(w, false)
		ot, ok := mongoParseOpTimeKey(k["optime"])
		if !ok {
			continue
		}
		p := m.host(w.Server)
		// The batches that carried the entry: certain by ts, whenever they left (a w:1
		// write is answered before its batch goes out).
		for _, b := range oplogs[p] {
			if b.Link != nil || b.Start < w.Start || b.Start > w.End+1 {
				continue
			}
			if pktKeyHas(m.exKeys(b, false)["oplog.ts"], ot.Key()) {
				m.link(b.ID, w.ID, pktLink{Rule: "named: oplog ts", Strength: "strong",
					Why: fmt.Sprintf("this oplog batch to %s carries the write's entry, ts %s = the reply's optime", m.name(b.Client), ot)})
			}
		}
		// What the write concern needs.
		wc := k["wc"]
		field, need := "d", 0
		switch {
		case wc == "majority" || wc == "default" || strings.HasPrefix(wc, "majority"):
			field = "d"
		default:
			n, err := strconv.Atoi(strings.SplitN(wc, ",", 2)[0])
			if err != nil || n <= 1 {
				continue
			}
			need = n - 1
			field = "a"
			if strings.Contains(wc, "j") {
				field = "d"
			}
		}
		var satisfied []string
		got := map[string]bool{}
		for _, r := range byServer[p] {
			if r.x.Start < w.Start || r.x.Start > w.End {
				continue
			}
			if need == 0 {
				members, _ := strconv.Atoi(r.keys["rp.members"])
				if members < 2 {
					members = 3
				}
				need = members / 2
			}
			sender := m.host(r.x.Client)
			if got[sender] {
				continue
			}
			reached := false
			if id, ok := memberOf[sender]; ok {
				if o, ok2 := mongoParseOpTimeKey(r.keys[fmt.Sprintf("rp.%s.%d", field, id)]); ok2 && !o.Less(ot) {
					reached = true
				}
			} else {
				// Without the member's id (no heartbeat from it in the capture), any entry
				// past the write that is not the primary's own will do.
				for key, v := range r.keys {
					if !strings.HasPrefix(key, "rp."+field+".") {
						continue
					}
					id, _ := strconv.Atoi(strings.TrimPrefix(key, "rp."+field+"."))
					if pid, ok := memberOf[p]; ok && pid == id {
						continue
					}
					if o, ok2 := mongoParseOpTimeKey(v); ok2 && !o.Less(ot) {
						reached = true
					}
				}
			}
			if !reached {
				continue
			}
			got[sender] = true
			satisfied = append(satisfied, m.name(r.x.Client))
			if len(satisfied) == need {
				what := map[string]string{"d": "durable", "a": "applied"}[field]
				concern := "w:" + wc
				if wc == "default" {
					concern = "w:majority (the default)"
				}
				m.link(r.x.ID, w.ID, pktLink{Rule: "named: durableOpTime", Strength: "strong",
					Why: fmt.Sprintf("%s reported %s optime ≥ %s, the write's; with %s that completed %s (%d secondary(ies) needed), and %s answered %.2f ms later",
						m.name(r.x.Client), what, ot, strings.Join(satisfied, ", "), concern, need, m.name(w.Server), (w.End-r.x.Start)*1000)})
				break
			}
		}
	}
}

// pktRuleKrbServiceTicket: a GSSAPI saslStart's AP-REQ names the service ticket (for
// mongodb/<host>) the client got from the KDC just before. That TGS exchange is part of
// the login, though it runs between the client and the KDC only.
func pktRuleKrbServiceTicket(m *pktModel) {
	type sasl struct {
		x       *pktExchange
		service string
	}
	var logins []sasl
	for _, x := range m.Exchanges {
		if x.Kind != "command" || x.Command != "saslStart" {
			continue
		}
		if s := m.exKeys(x, true)["krb.service"]; s != "" {
			at := x
			if x.Parent >= 0 && m.Exchanges[x.Parent].Kind == "auth" {
				at = m.Exchanges[x.Parent]
			}
			logins = append(logins, sasl{at, s})
		}
	}
	sort.Slice(logins, func(i, j int) bool { return logins[i].x.Start < logins[j].x.Start })
	for _, t := range m.Exchanges {
		if t.Command != "TGS-REQ" || (t.Kind != "command" && t.Kind != "datagram") {
			continue
		}
		top := t
		if t.Kind == "command" && t.Parent >= 0 && m.Exchanges[t.Parent].Kind == "connection" {
			top = m.Exchanges[t.Parent]
		}
		if top.Link != nil || top.Parent >= 0 {
			continue
		}
		for _, l := range logins {
			svc := l.service
			if i := strings.LastIndex(svc, "@"); i > 0 {
				svc = svc[:i]
			}
			if m.host(l.x.Client) != m.host(t.Client) || l.x.Start < t.Start || l.x.Start-t.End > 10 ||
				!strings.Contains(t.Label, "for "+svc) {
				continue
			}
			m.link(top.ID, l.x.ID, pktLink{Rule: "named: service ticket", Strength: "strong",
				Why: fmt.Sprintf("the AP-REQ in saslStart carries the ticket for %s that this TGS-REQ got from the KDC; the database never contacts the KDC itself", l.service)})
			break
		}
	}
	// A TGS-REQ the KDC refused (mongodb/<ip> is not a principal, by-IP connection
	// strings) leaves the database nothing to see: the driver opened its connection,
	// asked the KDC, failed, and closed without a saslStart. The refusal belongs under
	// the MongoDB connection to that server that was waiting for it.
	claimed := map[int]bool{}
	var tgs []*pktExchange
	for _, t := range m.Exchanges {
		if t.Command == "TGS-REQ" && t.Outcome == "error" && (t.Kind == "command" || t.Kind == "datagram") {
			tgs = append(tgs, t)
		}
	}
	sort.Slice(tgs, func(i, j int) bool { return tgs[i].Start < tgs[j].Start })
	for _, t := range tgs {
		top := t
		if t.Kind == "command" && t.Parent >= 0 && m.Exchanges[t.Parent].Kind == "connection" {
			top = m.Exchanges[t.Parent]
		}
		if top.Link != nil || top.Parent >= 0 {
			continue
		}
		i := strings.Index(t.Label, " for mongodb/")
		if i < 0 {
			continue
		}
		target := strings.SplitN(t.Label[i+len(" for mongodb/"):], ",", 2)[0]
		var best *pktExchange
		for _, c := range m.Exchanges {
			if c.Kind != "connection" || c.Parent >= 0 || c.Link != nil || claimed[c.ID] || !strings.HasPrefix(c.Proto, "MongoDB") {
				continue
			}
			if m.host(c.Client) != m.host(t.Client) || c.Start > t.Start || t.Start-c.Start > 1 {
				continue
			}
			name := m.name(c.Server)
			if m.host(c.Server) != target && name != target && !strings.HasPrefix(target, name+".") {
				continue
			}
			hasAuth := false
			for _, ch := range c.Children {
				if m.Exchanges[ch].Kind == "auth" {
					hasAuth = true
				}
			}
			if hasAuth {
				continue
			}
			if best == nil || c.Start > best.Start {
				best = c // the latest opened: the one that asked
			}
		}
		if best != nil {
			claimed[best.ID] = true
			m.link(top.ID, best.ID, pktLink{Rule: "named: service ticket", Strength: "strong",
				Why: fmt.Sprintf("the driver needed a ticket for mongodb/%s to log in on this connection and the KDC refused it; the database saw no login attempt at all", target)})
		}
	}
}

// pktRuleKrbTCPFallback: KRB_ERR_RESPONSE_TOO_BIG (52) over UDP tells the client to send
// the same request over TCP; the next Kerberos connection from that client to that KDC is it.
func pktRuleKrbTCPFallback(m *pktModel) {
	for _, d := range m.Exchanges {
		// 52 is answered as a normal step, not an error, so it is named in the label too.
		if d.Kind != "datagram" || (d.ErrCode != "52" && !strings.Contains(d.Label+d.Result+d.Note, "RESPONSE_TOO_BIG")) {
			continue
		}
		var best *pktExchange
		for _, c := range m.Exchanges {
			if c.Kind != "connection" || c.Parent >= 0 || c.Link != nil {
				continue
			}
			if m.host(c.Client) != m.host(d.Client) || m.host(c.Server) != m.host(d.Server) || pktPortOf(c.Server) != pktPortOf(d.Server) {
				continue
			}
			if c.Start < d.End-0.001 || c.Start-d.End > 2 {
				continue
			}
			if best == nil || c.Start < best.Start {
				best = c
			}
		}
		if best != nil {
			m.link(best.ID, d.ID, pktLink{Rule: "protocol: KRB error 52", Strength: "strong",
				Why: "the KDC said over UDP that its answer would not fit a datagram (KRB_ERR_RESPONSE_TOO_BIG); the client sent the same request again over TCP"})
		}
	}
}

// pktRuleMongoSameApp: a driver opens several connections to one server — mongosh opens
// three, each logging in (three SASL conversations, three LDAP binds behind a PLAIN login).
// A login connection opened by the same application from the same host while the first one
// is open is part of that session.
func pktRuleMongoSameApp(m *pktModel) {
	type conn struct {
		x   *pktExchange
		app string
	}
	var logins []conn
	for _, x := range m.Exchanges {
		if x.Kind != "connection" || x.Parent >= 0 || x.Link != nil || !strings.HasPrefix(x.Proto, "MongoDB") {
			continue
		}
		hasAuth, app := false, ""
		for _, c := range x.Children {
			cx := m.Exchanges[c]
			if cx.Kind == "auth" {
				hasAuth = true
			}
			if i := strings.Index(cx.Label, ", app "); i >= 0 && app == "" {
				app = cx.Label[i+len(", app "):]
			}
		}
		if hasAuth && app != "" && x.Note == "" { // opened in the capture
			logins = append(logins, conn{x, app})
		}
	}
	sort.Slice(logins, func(i, j int) bool { return logins[i].x.Start < logins[j].x.Start })
	for i, b := range logins {
		for _, a := range logins[:i] {
			if a.x.Parent >= 0 || a.x.Link != nil || a.app != b.app || m.host(a.x.Client) != m.host(b.x.Client) || a.x.Server != b.x.Server {
				continue
			}
			if b.x.Start < a.x.Start || b.x.Start > a.x.End+1 {
				continue
			}
			m.link(b.x.ID, a.x.ID, pktLink{Rule: "named: same application", Strength: "strong",
				Why: fmt.Sprintf("%s opened this connection from %s right after (or while) its connection :%d logged in; a driver logs in on each connection it opens (mongosh opens 3)",
					a.app, m.name(b.x.Client), pktPortOf(a.x.Client))})
			break
		}
	}
}

// pktStaleRefreshS is how long after a StaleConfig answer a router's refresh of the same
// namespace still counts as caused by it. mongos refreshes at once (1.2 ms in the lab);
// a second is generous and still far shorter than any background refresh interval.
const pktStaleRefreshS = 1.0

// mongoStaleNS is the collection a StaleConfig answer was about: the namespace of the
// command that got it ("admin.lab.orders" for an admin command naming lab.orders).
func mongoStaleNS(ns string) string {
	if rest, ok := strings.CutPrefix(ns, "admin."); ok && strings.Contains(rest, ".") {
		return rest
	}
	return ns
}

// mongoExNS is the namespace of an exchange's command, as the asker sent it.
func (m *pktModel) mongoExNS(x *pktExchange) string {
	if x.Name != "" {
		return mongoStaleNS(x.Name)
	}
	for _, id := range x.Messages {
		msg := &m.Messages[id]
		if !msg.fromClient {
			continue
		}
		for _, no := range msg.Frames {
			if p := m.packet(no); p != nil && p.Query != "" {
				return mongoStaleNS(p.Query)
			}
		}
	}
	return ""
}

// pktMongoIsStale is an exchange a shard answered with StaleConfig (13388, or
// StaleShardVersion 63 from an older server), as ok:0 or inside ok:1's writeErrors.
func pktMongoIsStale(x *pktExchange) bool {
	return x.Kind == "command" && (x.ErrCode == "13388" || x.ErrCode == "63")
}

// pktRuleMongoStaleRefresh: after a shard answers StaleConfig, the router reads the
// collection's routing from the config server (aggregate config.collections with
// $match {_id: "<ns>"}) and retries. The refresh carries no lsid and no $client, but it
// names the namespace: a refresh of the namespace the StaleConfig was about, from the same
// host, within pktStaleRefreshS of the answer, is that answer's refresh. It goes under the
// client's command the stale attempt was routed for (the stale attempt itself had ended),
// or under the stale attempt when that is not known. A refresh on a connection opened for
// it takes its connection along.
func pktRuleMongoStaleRefresh(m *pktModel) {
	var stale []*pktExchange
	for _, x := range m.Exchanges {
		if pktMongoIsStale(x) {
			stale = append(stale, x)
		}
	}
	if len(stale) == 0 {
		return
	}
	for _, r := range m.Exchanges {
		if r.Kind != "command" || r.Link != nil {
			continue
		}
		ns := m.exKeys(r, true)["refresh.ns"]
		if ns == "" || strings.Contains(ns, ",") {
			continue
		}
		var cands []*pktExchange
		for _, sx := range stale {
			if m.host(sx.Client) != m.host(r.Client) || m.mongoExNS(sx) != ns {
				continue
			}
			if sx.End > r.Start+0.0005 || r.Start-sx.End > pktStaleRefreshS {
				continue
			}
			cands = append(cands, sx)
		}
		if len(cands) == 0 {
			continue
		}
		sort.Slice(cands, func(i, j int) bool { return cands[i].End < cands[j].End })
		sx := cands[len(cands)-1]
		target := sx
		if sx.Parent >= 0 {
			if p := m.Exchanges[sx.Parent]; p.Kind == "command" && m.host(p.Server) == m.host(sx.Client) {
				target = p
			}
		}
		if target == r || m.isAncestor(r.ID, target.ID) {
			continue
		}
		// The refresh's own connection comes along when it was opened for it.
		child := r
		if r.Parent >= 0 {
			if c := m.Exchanges[r.Parent]; c.Kind == "connection" && c.Link == nil && c.Start >= sx.Start {
				only := true
				for _, id := range c.Children {
					y := m.Exchanges[id]
					if y.Kind == "command" && y.ID != r.ID && y.Start > r.End+0.001 {
						only = false
					}
				}
				if only {
					child = c
				}
			}
		}
		l := pktLink{Rule: "named: StaleConfig refresh", Strength: "strong",
			Why: fmt.Sprintf("%s re-read the routing of %s from the config server %s %.2f ms after %s answered StaleConfig for it",
				m.name(r.Client), ns, m.name(r.Server), (r.Start-sx.End)*1000, m.name(sx.Server))}
		// Two routers on one host (a second mongos on another port) look alike to the
		// config server: if another stale answer for the namespace came from a different
		// client command in the window, say so and keep the latest.
		others := map[int]bool{}
		for _, c := range cands {
			if c.Parent != sx.Parent {
				others[c.ID] = true
			}
		}
		if len(others) > 0 {
			l.Strength, l.Rule = "weak", "named: StaleConfig refresh (ambiguous)"
			l.Why += fmt.Sprintf("; %d other StaleConfig answer(s) for %s reached %s in the window, placed under the latest", len(others), ns, m.name(r.Client))
			for _, c := range cands {
				l.Candidates = append(l.Candidates, c.ID)
			}
		}
		m.link(child.ID, target.ID, l)
	}
}

// pktTLSLoginWindowS is how close together a driver opens its connections to one server:
// mongosh's three TLS connections in the lab opened within 50 ms of each other (the
// monitor, then two for commands, once the first handshake had told it the server).
const pktTLSLoginWindowS = 0.25

// pktRuleMongoTLSLogins: over TLS the hello that names the application and the logins are
// encrypted, so "named: same application" cannot see that mongosh's three connections
// belong together. What is left is timing: TLS connections from one client host to one
// MongoDB server, opened within pktTLSLoginWindowS of the first and while it is open, go
// under the first. Another application on the same host opening a connection to the same
// server at the same moment would be grouped too, so the link is weak and says so.
func pktRuleMongoTLSLogins(m *pktModel) {
	var conns []*pktExchange
	for _, x := range m.Exchanges {
		if x.Kind != "connection" || x.Parent >= 0 || x.Link != nil || x.Note != "" || x.Stream < 0 {
			continue
		}
		if !strings.HasPrefix(x.Proto, "MongoDB") && pktPortOf(x.Server) != mongoClientPort {
			continue
		}
		tls := false
		for _, id := range x.Children {
			if m.Exchanges[id].Kind == "tls" {
				tls = true
			}
		}
		if tls || strings.Contains(x.Proto, "TLS") {
			conns = append(conns, x)
		}
	}
	sort.Slice(conns, func(i, j int) bool { return conns[i].Start < conns[j].Start })
	for i, b := range conns {
		if b.Link != nil {
			continue
		}
		var group []*pktExchange
		for _, a := range conns[:i] {
			if a.Parent >= 0 || a.Link != nil || m.host(a.Client) != m.host(b.Client) || a.Server != b.Server {
				continue
			}
			if b.Start-a.Start <= pktTLSLoginWindowS && b.Start <= a.End {
				group = append(group, a)
			}
		}
		if len(group) == 0 {
			continue
		}
		a := group[0]
		m.link(b.ID, a.ID, pktLink{Rule: "window: TLS logins", Strength: "weak",
			Why: fmt.Sprintf("opened by %s to %s %.1f ms after its TLS connection :%d, while that one was open; a driver opens several connections at once (mongosh: 3), but the hello and the login are encrypted, so only the timing ties them — another program on %s connecting at the same moment would look the same",
				m.name(b.Client), m.name(b.Server), (b.Start-a.Start)*1000, pktPortOf(a.Client), m.name(b.Client))})
	}
}
