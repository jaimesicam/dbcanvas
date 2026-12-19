package main

// pktmysqllink.go — the MySQL family's link rules (pktchain.go's hooks), from the
// packets lab of 2026-12-19 (mysql/FINDINGS.md, "Implementation notes"):
//
//	named: LDAP search result   Active Directory's bind DN (CN=Ad User,…) does not
//	                            contain the login name; the search that found it did
//	                            (sAMAccountName=aduser01). The DN a search returned is
//	                            the user that search named, for the bind that follows.
//	named: statement text       a proxy's backend statement is its client's statement,
//	                            byte for byte, inside the proxy's window (ProxySQL with
//	                            multiplexing, HAProxy in TCP mode)
//	named: relayed greeting     a TCP-mode proxy (HAProxy) relays the backend's
//	                            greeting unchanged: same version, same thread id, sent
//	                            on as it arrived
//	named: binlog thread id     a binlog Query event carries the server thread id of the
//	                            session that committed: the client connection's greeting
//	named: semi-sync ACK        the replica's ACK names the Xid's end_log_pos
//	named: write-set conn_id    a Galera write-set carries the client's thread id
//	                            (conn_id) and leaves from the member it ran on
//
// Each only links what it names; anything else is left to the window rule.

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

func init() {
	pktAddLinkRule(pktLinkRule{Name: "named: LDAP search result", Strength: "strong", Apply: pktRuleLDAPSearchDN})
	pktAddLinkRule(pktLinkRule{Name: "named: relayed greeting", Strength: "strong", Apply: pktRuleRelayedGreeting})
	pktAddLinkRule(pktLinkRule{Name: "named: statement text", Strength: "strong", Apply: pktRuleProxyText})
	pktAddLinkRule(pktLinkRule{Name: "named: binlog thread id", Strength: "strong", Apply: pktRuleBinlogThread})
	pktAddLinkRule(pktLinkRule{Name: "named: write-set conn_id", Strength: "strong", Apply: pktRuleWriteSet})
}

// pktLinkSlackS is how far after the client's answer an event may leave and still be
// its commit's: async replication sends the events within microseconds of the OK, in
// either order (lab: 7 µs after, 17 µs before).
const pktLinkSlackS = 0.050

var (
	reGreetingThread = regexp.MustCompile(`connection id (\d+)`)
	reBinlogThread   = regexp.MustCompile(`\(thread (\d+)\)`)
	reXidEnd         = regexp.MustCompile(`Xid \d+, end_log_pos (\d+)`)
	reAckPos         = regexp.MustCompile(`Semi-sync ACK: \S+:(\d+)`)
	reWriteSetConn   = regexp.MustCompile(`write-set conn_id (\d+)`)
	reEntryDN        = regexp.MustCompile(`searchResEntry\(\d+\) "([^"]+)"`)
)

// streamThreads maps a MySQL stream to the server thread id its greeting announced.
func (m *pktModel) streamThreads() map[int]uint64 {
	out := map[int]uint64{}
	for i := range m.in.D.Packets {
		p := &m.in.D.Packets[i]
		if p.Stream < 0 || !strings.HasPrefix(p.Info, "Server greeting:") {
			continue
		}
		if s := reGreetingThread.FindStringSubmatch(p.Info); s != nil {
			n, _ := strconv.ParseUint(s[1], 10, 64)
			out[p.Stream] = n
		}
	}
	return out
}

// firstPacket is an exchange's first frame.
func (m *pktModel) firstPacket(x *pktExchange) *pktPacket {
	if len(x.Messages) == 0 {
		return nil
	}
	return &m.in.D.Packets[m.Messages[x.Messages[0]].first]
}

// commandsOn lists the command exchanges on streams whose server is host and whose
// thread id is id, by start.
func (m *pktModel) commandsOn(threads map[int]uint64, host string, id uint64) []*pktExchange {
	var out []*pktExchange
	for _, x := range m.Exchanges {
		if x.Kind != "command" || x.Stream < 0 || m.host(x.Server) != host {
			continue
		}
		if t, ok := threads[x.Stream]; ok && t == id {
			out = append(out, x)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start < out[j].Start })
	return out
}

// latestBefore is the last command that started before t and had not answered long
// before it.
func pktLatestBefore(list []*pktExchange, t float64) *pktExchange {
	var best *pktExchange
	for _, x := range list {
		if x.Start <= t && t <= x.End+pktLinkSlackS {
			best = x
		}
	}
	return best
}

// ---------------------------------------------------------------- LDAP

// pktRuleLDAPSearchDN gives a bind whose DN a search returned the user that search
// named, so the named rule can link it (and the connection it is on) to the login.
func pktRuleLDAPSearchDN(m *pktModel) {
	dnUser := map[string]string{}
	for _, x := range m.Exchanges {
		if x.Proto != "LDAP" || x.Command != "searchRequest" || x.User == "" {
			continue
		}
		for _, id := range x.Messages {
			msg := &m.Messages[id]
			if msg.fromClient {
				continue
			}
			for _, s := range reEntryDN.FindAllStringSubmatch(msg.Label, -1) {
				dnUser[strings.ToLower(s[1])] = x.User
			}
		}
	}
	if len(dnUser) == 0 {
		return
	}
	for _, x := range m.Exchanges {
		if x.Proto != "LDAP" || x.DN == "" {
			continue
		}
		if u := dnUser[strings.ToLower(x.DN)]; u != "" && !strings.EqualFold(u, x.User) {
			x.Note = strings.TrimSpace(x.Note + fmt.Sprintf(" %s is the entry the search for %s returned.", x.DN, u))
			x.User = u
		}
	}
}

// ---------------------------------------------------------------- proxy front → back

// pktMySQLText is the statement an exchange sent, or "".
func (m *pktModel) pktMySQLText(x *pktExchange) string {
	p := m.firstPacket(x)
	if p == nil || p.Proto != "MySQL" || p.Command != "COM_QUERY" || p.Query == "" || strings.HasPrefix(p.Query, "--") {
		return ""
	}
	return p.Query
}

// pktRuleProxyText links a proxy's backend statement under the client statement with
// the same text that the proxy was answering when it sent it. Several identical
// statements in the window are paired in order.
func pktRuleProxyText(m *pktModel) {
	fronts := map[string][]*pktExchange{} // proxy host + text → client statements to it
	for _, x := range m.Exchanges {
		if x.Kind != "command" {
			continue
		}
		if q := m.pktMySQLText(x); q != "" {
			k := m.host(x.Server) + "\x00" + q
			fronts[k] = append(fronts[k], x)
		}
	}
	var backs []*pktExchange
	for _, x := range m.Exchanges {
		if x.Kind == "command" && m.pktMySQLText(x) != "" {
			if _, ok := fronts[m.host(x.Client)+"\x00"+m.pktMySQLText(x)]; ok {
				backs = append(backs, x)
			}
		}
	}
	sort.Slice(backs, func(i, j int) bool { return backs[i].Start < backs[j].Start })
	used := map[int]bool{}
	for _, b := range backs {
		q := m.pktMySQLText(b)
		var pick *pktExchange
		for _, f := range fronts[m.host(b.Client)+"\x00"+q] {
			if f == b || used[f.ID] || f.Stream == b.Stream || f.Start > b.Start || f.End < b.End {
				continue
			}
			if pick == nil || f.Start < pick.Start {
				pick = f
			}
		}
		if pick == nil {
			continue
		}
		used[pick.ID] = true
		m.link(b.ID, pick.ID, pktLink{Rule: "named: statement text", Strength: "strong",
			Why: fmt.Sprintf("%s sent the same statement to %s while answering it for %s",
				m.name(b.Client), m.name(b.Server), m.name(pick.Client))})
	}
}

// ---------------------------------------------------------------- replication

// pktRuleBinlogThread links a transaction's binlog events (on a replica's dump
// connection) under the client statement that committed it, and each semi-sync ACK
// under the events it acknowledges; the commit's note says how long it waited.
func pktRuleBinlogThread(m *pktModel) {
	var events, acks []*pktExchange
	for _, x := range m.Exchanges {
		switch {
		case x.Kind == "push" && strings.HasPrefix(x.Label, "Binlog: ") && reBinlogThread.MatchString(x.Label):
			events = append(events, x)
		case strings.HasPrefix(x.Label, "Semi-sync ACK: "):
			acks = append(acks, x)
		}
	}
	if len(events) == 0 {
		return
	}
	threads := m.streamThreads()
	for _, e := range events {
		s := reBinlogThread.FindStringSubmatch(e.Label)
		id, _ := strconv.ParseUint(s[1], 10, 64)
		c := pktLatestBefore(m.commandsOn(threads, m.host(e.Server), id), e.Start)
		if c == nil {
			continue
		}
		m.link(e.ID, c.ID, pktLink{Rule: "named: binlog thread id", Strength: "strong",
			Why: fmt.Sprintf("the binlog Query event names thread %d, the session on %s that ran “%s”; %s replicated it to %s",
				id, m.name(c.Server), pktEllipsis(c.Label, 60), m.name(e.Server), m.name(e.Client))})
	}
	for _, a := range acks {
		s := reAckPos.FindStringSubmatch(a.Label)
		if s == nil {
			continue
		}
		var ev *pktExchange
		for _, e := range events {
			if e.Stream == a.Stream && e.Start <= a.Start {
				if x := reXidEnd.FindStringSubmatch(e.Label); x != nil && x[1] == s[1] {
					ev = e
				}
			}
		}
		if ev == nil {
			continue
		}
		m.link(a.ID, ev.ID, pktLink{Rule: "named: semi-sync ACK position", Strength: "strong",
			Why: fmt.Sprintf("the ACK names position %s, the Xid's end_log_pos in these events", s[1])})
		// At the source's tap: the ACK's arrival minus the events' departure.
		sent := m.Messages[ev.Messages[0]].Sent
		arrived := m.Messages[a.Messages[0]].Arrived
		wait := (arrived - sent) * 1000
		if ev.Parent >= 0 && ev.Link != nil && ev.Link.Rule == "named: binlog thread id" {
			c := m.Exchanges[ev.Parent]
			c.Note = strings.TrimSpace(c.Note + fmt.Sprintf(" The commit waited %s ms for the semi-sync ACK from %s (ACK arrival − events sent, at %s).",
				pktNum(math.Max(wait, 0)), m.name(a.Client), m.name(a.Server)))
		}
	}
}

// ---------------------------------------------------------------- Galera

// pktRuleWriteSet links a Galera write-set (each copy, one per peer) under the client
// statement whose thread id is its conn_id, on the member that sent it.
func pktRuleWriteSet(m *pktModel) {
	var ws []*pktExchange
	for _, x := range m.Exchanges {
		if p := m.firstPacket(x); p != nil && p.Command == "WRITESET" {
			ws = append(ws, x)
		}
	}
	if len(ws) == 0 {
		return
	}
	threads := m.streamThreads()
	for _, w := range ws {
		p := m.firstPacket(w)
		s := reWriteSetConn.FindStringSubmatch(p.Query)
		if s == nil {
			continue
		}
		id, _ := strconv.ParseUint(s[1], 10, 64)
		src := m.host(p.Src)
		c := pktLatestBefore(m.commandsOn(threads, src, id), m.Messages[w.Messages[0]].Sent)
		if c == nil {
			continue
		}
		m.link(w.ID, c.ID, pktLink{Rule: "named: write-set conn_id", Strength: "strong",
			Why: fmt.Sprintf("the write-set's conn_id %d is the thread id of the session on %s that ran “%s”; it went to %s for certification",
				id, m.name(c.Server), pktEllipsis(c.Label, 60), m.name(p.Dst))})
	}
}

// pktRuleRelayedGreeting links a backend connection under the client connection a
// TCP-mode proxy relayed its greeting to: the same server version and thread id,
// leaving the proxy within pktLinkSlackS of arriving there. ProxySQL greets with its
// own version and session id, so it never matches.
func pktRuleRelayedGreeting(m *pktModel) {
	type greet struct {
		stream     int
		info       string
		at         float64
		from, to   string
		connection *pktExchange
	}
	conns := map[int]*pktExchange{}
	for _, x := range m.Exchanges {
		if x.Kind == "connection" && x.Stream >= 0 && x.Proto == "MySQL" {
			conns[x.Stream] = x
		}
	}
	var gs []greet
	for i := range m.in.D.Packets {
		p := &m.in.D.Packets[i]
		if p.Stream < 0 || !strings.HasPrefix(p.Info, "Server greeting:") || conns[p.Stream] == nil {
			continue
		}
		gs = append(gs, greet{stream: p.Stream, info: p.Info, at: m.sentAt(p), from: p.Src, to: p.Dst, connection: conns[p.Stream]})
	}
	for _, back := range gs {
		for _, front := range gs {
			if front.stream == back.stream || front.info != back.info || m.host(front.from) != m.host(back.to) {
				continue
			}
			if front.at < back.at || front.at-back.at > pktLinkSlackS {
				continue
			}
			if !m.free(back.connection) {
				continue
			}
			m.link(back.connection.ID, front.connection.ID, pktLink{Rule: "named: relayed greeting", Strength: "strong",
				Why: fmt.Sprintf("%s relayed %s's greeting (%s) to %s unchanged", m.name(front.from), m.name(back.from),
					strings.TrimPrefix(back.info, "Server greeting: "), m.name(front.to))})
		}
	}
}
