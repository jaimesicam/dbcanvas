package main

// pktchain_flow.go — derived chains for one operation that crossed the cluster:
//
//	commit    a client write and the replication it caused before (and after) its
//	          answer: MySQL binlog events and the semi-sync ACK, a Galera write-set,
//	          PostgreSQL XLogData and the synchronous standby's flush report, MongoDB
//	          oplog batches and the replSetUpdatePosition that met w:majority, Valkey's
//	          propagated command and, under WAIT, the GETACK and REPLCONF ACK. Built from
//	          the replication link rules (pktmysqllink.go, pktchain_pg.go,
//	          pktchain_mongo.go) plus, where no rule links them, the replication messages
//	          the server sent within pktReplShipS of the answer.
//	routed    a command a router (mongos, ProxySQL, PgBouncer, HAProxy) sent on to a
//	          backend, from the router's link rules or the window rule.
//	redirect  a Valkey MOVED or ASK and the retry it caused (pktRuleMoved).
//	sync      a replica's (re)start of replication: Valkey PSYNC → +CONTINUE or
//	          +FULLRESYNC, MySQL COM_BINLOG_DUMP[_GTID] → events, PostgreSQL
//	          START_REPLICATION → CopyBothResponse.

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

func init() {
	pktChainBuilders = append(pktChainBuilders, pktBuildFlowChains)
}

// pktReplShipS is how long after a write's answer its replication may still leave
// (asynchronous replication ships within microseconds of the commit, in either order).
const pktReplShipS = 0.050

var pktReplRules = map[string]bool{
	"named: binlog thread id": true, "named: semi-sync ACK position": true, "named: write-set conn_id": true,
	"named: LSN": true, "named: oplog ts": true, "named: durableOpTime": true,
}

var pktRouteRules = map[string]bool{
	"named: $client.mongos.client": true, "named: statement text": true, "named: PgBouncer statement": true,
	"named: relay": true, "named: relayed greeting": true, "window": true, "named": true,
	"TLS back leg: linked by order": true,
}

func pktBuildFlowChains(m *pktModel) {
	if m.in.D == nil {
		return
	}
	m.commitChains()
	m.routedChains()
	m.redirectChains()
	m.syncChains()
}

// replPacket is a replication message a server sends to a replica: WAL, a propagated
// Valkey command, a binlog event, an oplog batch, a write-set.
func pktReplPacket(p *pktPacket) bool {
	switch {
	case strings.HasPrefix(p.Proto, "PostgreSQL") && strings.Contains(p.Info, "XLogData"):
		return true
	case p.Proto == "Valkey/replication" && p.Dir == "s2c":
		return pktIsData(p)
	case p.Proto == "MongoDB/oplog" && strings.Contains(p.Info, "oplog batch") && !strings.Contains(p.Info, "no new entries"):
		return true
	case strings.HasPrefix(p.Info, "Binlog: ") || p.Command == "WRITESET":
		return true
	}
	return false
}

var (
	reWaitReq   = regexp.MustCompile(`^WAIT (\d+) (\d+)`)
	reWaitReply = regexp.MustCompile(`WAIT → (\d+)`)
)

func (m *pktModel) commitChains() {
	d := m.in.D
	sorted := pktTimeOrdered(d)
	type cand struct {
		x     *pktExchange
		repl  []int
		wait  *pktExchange
		pkts  []int
		hosts map[string]bool
		rules map[string]bool
	}
	// Replication packets by the sending server's host, in time order.
	shipped := map[string][]int{}
	for i := range d.Packets {
		if p := &d.Packets[i]; pktReplPacket(p) {
			shipped[pktHostOf(p.Src)] = append(shipped[pktHostOf(p.Src)], i)
		}
	}
	// Commands by stream, for WAIT after a write.
	byStream := map[int][]*pktExchange{}
	for _, x := range m.Exchanges {
		if x.Kind == "command" && x.Stream >= 0 {
			byStream[x.Stream] = append(byStream[x.Stream], x)
		}
	}
	for _, l := range byStream {
		sort.Slice(l, func(i, j int) bool { return l[i].Start < l[j].Start })
	}
	var cands []*cand
	isCand := map[int]bool{}
	for _, x := range m.Exchanges {
		if x.Kind != "command" || !pktClientProto(x.Proto) || !pktIsWrite(x) {
			continue
		}
		c := &cand{x: x, hosts: map[string]bool{}, rules: map[string]bool{}}
		srv := m.host(x.Server)
		for _, id := range m.subtree(x.ID)[1:] {
			y := m.Exchanges[id]
			if y.Link != nil && pktReplRules[y.Link.Rule] {
				c.repl = append(c.repl, id)
				c.rules[y.Link.Rule] = true
				for _, a := range []string{y.Client, y.Server} {
					if h := m.host(a); h != srv && h != m.host(x.Client) {
						c.hosts[h] = true
					}
				}
			}
		}
		// WAIT right after a Valkey write.
		if x.Proto == "Valkey" {
			for _, y := range byStream[x.Stream] {
				if y.Start >= x.End && y.Start-x.End < 1 && strings.EqualFold(y.Command, "WAIT") {
					c.wait = y
					break
				}
				if y.Start > x.End+1 {
					break
				}
			}
		}
		end := x.End
		if c.wait != nil {
			end = c.wait.End
		}
		list := shipped[srv]
		if x.Proto != "PostgreSQL" && x.Proto != "Valkey" {
			list = nil // MySQL and MongoDB replication is linked by name (thread id, write-set conn_id, oplog ts)
		}
		k := sort.Search(len(list), func(i int) bool { return d.Packets[list[i]].TSUnix >= x.Start })
		for ; k < len(list); k++ {
			p := &d.Packets[list[k]]
			if p.TSUnix > x.End+pktReplShipS && p.TSUnix > end {
				break
			}
			c.pkts = append(c.pkts, list[k])
			c.hosts[pktHostOf(p.Dst)] = true
		}
		if c.wait != nil {
			// The GETACK out and the ACKs back while WAIT waited.
			for i := m.pktIndexAt(sorted, c.wait.Start); i < len(d.Packets) && d.Packets[i].TSUnix <= c.wait.End; i++ {
				p := &d.Packets[i]
				if p.TSUnix < c.wait.Start || p.Proto != "Valkey/replication" || !pktIsData(p) {
					continue
				}
				if pktHostOf(p.Src) == srv || pktHostOf(p.Dst) == srv {
					c.pkts = append(c.pkts, i)
					if pktHostOf(p.Src) == srv {
						c.hosts[pktHostOf(p.Dst)] = true
					} else {
						c.hosts[pktHostOf(p.Src)] = true
					}
				}
			}
		}
		if len(c.repl) == 0 && len(c.pkts) == 0 && c.wait == nil {
			continue
		}
		cands = append(cands, c)
		isCand[x.ID] = true
	}
	for _, c := range cands {
		// A routed write's backend statement is part of the client's commit.
		nested := false
		for p := c.x.Parent; p >= 0; p = m.Exchanges[p].Parent {
			if isCand[p] {
				nested = true
			}
		}
		if nested {
			continue
		}
		x := c.x
		exs := append([]int{x.ID}, c.repl...)
		for _, i := range c.pkts {
			if ex := m.exOfFrame(d.Packets[i].No); ex >= 0 && m.Exchanges[ex].Kind != "connection" {
				exs = append(exs, ex)
			}
		}
		end := x.End
		outcome := x.Outcome
		if outcome != "ok" && outcome != "error" {
			outcome = "open"
		}
		e := &pktEpisode{Engine: x.Proto}
		for h := range c.hosts {
			e.Replicas = append(e.Replicas, m.nameOrIP(h))
			e.member(h)
		}
		sort.Strings(e.Replicas)
		var detail []string
		if c.wait != nil {
			exs = append(exs, c.wait.ID)
			end = c.wait.End
			want, got := -1, -1
			if s := reWaitReq.FindStringSubmatch(c.wait.Label); s != nil {
				want, _ = strconv.Atoi(s[1])
				to, _ := strconv.Atoi(s[2])
				for i := m.pktIndexAt(sorted, c.wait.Start); i < len(d.Packets) && d.Packets[i].TSUnix <= c.wait.End+0.001; i++ {
					p := &d.Packets[i]
					if p.Stream == c.wait.Stream && p.Dir == "s2c" && p.TSUnix >= c.wait.Start {
						if r := reWaitReply.FindStringSubmatch(p.Info); r != nil {
							got, _ = strconv.Atoi(r[1])
						}
					}
				}
				if got >= 0 {
					detail = append(detail, fmt.Sprintf("WAIT %d %d answered %d replica(s) in %s ms", want, to, got, pktNum(c.wait.DurMS)))
					if got < want {
						outcome = "error"
						detail = append(detail, fmt.Sprintf("fewer than the %d asked for: no replica's REPLCONF ACK reached the offset within the %d ms timeout", want, to))
					}
				}
			}
			if outcome == "ok" && c.wait.Outcome != "ok" && got < 0 {
				outcome = "open"
			}
		}
		if x.Note != "" {
			detail = append(detail, strings.TrimSuffix(strings.TrimSpace(x.Note), "."))
		}
		var rules []string
		for r := range c.rules {
			rules = append(rules, r)
		}
		sort.Strings(rules)
		if len(rules) > 0 {
			detail = append(detail, "linked by "+strings.Join(rules, ", "))
		}
		if c.rules["named: write-set conn_id"] {
			e.Engine = "Galera"
		}
		e.Detail = strings.Join(detail, "; ")
		ch := m.addDerivedChain("commit", exs, x.Start, end, outcome)
		ch.Episode = e
		ch.Label = fmt.Sprintf("Commit of “%s” on %s", pktShort(x.Label), m.name(x.Server))
		reps := "no replica named"
		if len(e.Replicas) > 0 {
			reps = strings.Join(e.Replicas, ", ")
		}
		ch.Summary = fmt.Sprintf("%s answered %s in %s ms; replication to %s.", m.name(x.Server), outcome, pktNum(ch.DurMS), reps)
		if e.Detail != "" {
			ch.Summary += " " + pktUpperFirst(e.Detail)
			if !strings.HasSuffix(ch.Summary, ".") {
				ch.Summary += "."
			}
		}
	}
}

func (m *pktModel) routedChains() {
	for _, x := range m.Exchanges {
		if x.Kind != "command" || !pktClientProto(x.Proto) {
			continue
		}
		var targets []string
		seen := map[string]bool{}
		var rule string
		for _, id := range x.Children {
			y := m.Exchanges[id]
			if y.Link == nil || !pktRouteRules[y.Link.Rule] {
				continue
			}
			if !strings.HasPrefix(y.Proto, strings.SplitN(x.Proto, "/", 2)[0]) || m.host(y.Server) == m.host(x.Server) {
				continue
			}
			if y.Kind != "command" && y.Kind != "connection" && y.Kind != "transaction" {
				continue
			}
			rule = pktOr(rule, y.Link.Rule)
			if h := m.name(y.Server); !seen[h] {
				seen[h] = true
				targets = append(targets, h)
			}
		}
		if len(targets) == 0 {
			continue
		}
		sub := m.subtree(x.ID)
		end := x.End
		for _, id := range sub {
			if e := m.Exchanges[id].End; e > end && m.Exchanges[id].Blocking {
				end = e
			}
		}
		outcome := x.Outcome
		if outcome != "ok" && outcome != "error" {
			outcome = "open"
		}
		c := m.addDerivedChain("routed", sub, x.Start, end, outcome)
		c.Episode = &pktEpisode{Engine: x.Proto, Replicas: targets, Detail: "linked by " + rule}
		c.Label = fmt.Sprintf("“%s” routed by %s to %s", pktShort(x.Label), m.name(x.Server), strings.Join(targets, ", "))
		c.Summary = fmt.Sprintf("%s sent the command on to %s (%s); the client's answer was %s after %s ms.",
			m.name(x.Server), strings.Join(targets, ", "), rule, outcome, pktNum(c.DurMS))
	}
}

func (m *pktModel) redirectChains() {
	for _, x := range m.Exchanges {
		if x.Outcome != "error" || (x.ErrCode != "MOVED" && x.ErrCode != "ASK") {
			continue
		}
		var retry *pktExchange
		for _, id := range x.Children {
			if y := m.Exchanges[id]; y.Link != nil && strings.HasPrefix(y.Link.Rule, "named: "+x.ErrCode) {
				retry = y
				break
			}
		}
		exs := []int{x.ID}
		end := x.End
		outcome := "open"
		target := ""
		for _, w := range strings.Fields(x.Result) {
			if strings.Count(w, ":") == 1 && strings.Contains(w, ".") {
				target = w
			}
		}
		if retry != nil {
			exs = append(exs, m.subtree(retry.ID)...)
			end = retry.End
			outcome = retry.Outcome
			if outcome != "ok" && outcome != "error" {
				outcome = "open"
			}
		}
		c := m.addDerivedChain("redirect", exs, x.Start, end, outcome)
		c.Episode = &pktEpisode{Engine: "Valkey cluster", Detail: x.ErrCode + " " + target}
		c.Label = fmt.Sprintf("%s of “%s” from %s to %s", x.ErrCode, pktShort(x.Label), m.name(x.Server), pktOr(target, "another node"))
		if retry == nil {
			c.Summary = fmt.Sprintf("%s answered %s naming %s; no retry there is in the capture.", m.name(x.Server), x.ErrCode, pktOr(target, "another node"))
			continue
		}
		how := "on a connection it already had"
		for _, cx := range m.Exchanges {
			if cx.Kind == "connection" && cx.Stream == retry.Stream && cx.Stream >= 0 {
				if ci := m.connectOf(cx); ci >= 0 && m.Exchanges[ci].Start >= x.Start {
					how = "on a new connection"
				}
				break
			}
		}
		c.Summary = fmt.Sprintf("%s answered %s; %s retried at %s %s, answered %s; %s ms from the first attempt to the answer.",
			m.name(x.Server), x.ErrCode, m.name(x.Client), target, how, retry.Outcome, pktNum(c.DurMS))
	}
}

var (
	rePSYNC      = regexp.MustCompile(`^PSYNC (\S+) (-?\d+)`)
	reFullResync = regexp.MustCompile(`\+FULLRESYNC replid (\S+?)…? offset (\d+)`)
	reStartRepl  = regexp.MustCompile(`START_REPLICATION (?:SLOT "?([^" ]+)"? )?(?:PHYSICAL )?([0-9A-Fa-f]+/[0-9A-Fa-f]+) TIMELINE (\d+)`)
)

func (m *pktModel) syncChains() {
	d := m.in.D
	for i := range d.Packets {
		p := &d.Packets[i]
		if p.Dir != "c2s" || p.Stream < 0 {
			continue
		}
		kind := ""
		switch {
		case p.Command == "PSYNC" || strings.HasPrefix(p.Info, "PSYNC "):
			kind = "Valkey"
		case p.Command == "COM_BINLOG_DUMP" || p.Command == "COM_BINLOG_DUMP_GTID":
			kind = "MySQL"
		case strings.HasPrefix(p.Proto, "PostgreSQL") && strings.Contains(p.Info, "START_REPLICATION"):
			kind = "PostgreSQL"
		default:
			continue
		}
		ans := -1
		for j := i + 1; j < len(d.Packets) && d.Packets[j].TSUnix-p.TSUnix < 120; j++ {
			q := &d.Packets[j]
			if q.Stream != p.Stream || q.Dir != "s2c" || !pktIsData(q) {
				continue
			}
			if kind == "Valkey" && strings.TrimSpace(q.Info) == "" {
				continue
			}
			if kind == "Valkey" && !strings.Contains(q.Info, "CONTINUE") && !strings.Contains(q.Info, "FULLRESYNC") && !strings.HasPrefix(q.Info, "-") {
				continue // keep-alive newlines before a diskless +FULLRESYNC
			}
			ans = j
			break
		}
		outcome, detail := "open", ""
		end := p.TSUnix
		if ans >= 0 {
			q := &d.Packets[ans]
			end = q.TSUnix
			outcome = "ok"
			switch kind {
			case "Valkey":
				switch {
				case strings.Contains(q.Info, "CONTINUE"):
					detail = "partial resync (+CONTINUE): the primary's backlog held the replica's offset"
				case strings.Contains(q.Info, "FULLRESYNC"):
					detail = "full resync (+FULLRESYNC): a dataset transfer follows"
					s, f := rePSYNC.FindStringSubmatch(p.Info), reFullResync.FindStringSubmatch(q.Info)
					if s != nil && f != nil {
						if s[1] == "?" {
							detail += "; the replica had no replication history"
						} else if !strings.HasPrefix(s[1], f[1]) {
							detail += fmt.Sprintf("; the replica asked for replid %s, which the primary did not know (its replid is %s)", pktEllipsis(s[1], 8), pktEllipsis(f[1], 8))
						} else {
							detail += "; same replid: the backlog no longer held the offset"
						}
					}
				default:
					outcome, detail = "error", "refused: "+pktEllipsis(q.Info, 80)
				}
			case "MySQL":
				if q.ErrCode != 0 {
					outcome, detail = "error", pktEllipsis(q.Info, 80)
				} else {
					detail = "binlog events stream"
				}
			case "PostgreSQL":
				if q.ErrState != "" || strings.Contains(q.Info, "ErrorResponse") {
					outcome, detail = "error", pktEllipsis(q.Info, 80)
				} else {
					detail = "WAL streams (CopyBoth)"
					if s := reStartRepl.FindStringSubmatch(p.Info); s != nil {
						detail += " from " + s[2] + " on timeline " + s[3]
						if s[1] != "" {
							detail += ", slot " + s[1]
						}
					}
				}
			}
		}
		// A physical stream the primary ends itself, answering with next_tli: the timeline
		// the standby asked for is over on that server (it was promoted, or is a standby that
		// followed a promotion); the standby asks for the timeline's history and starts again.
		tlEnd := -1
		if kind == "PostgreSQL" && ans >= 0 && outcome == "ok" {
			for j := ans + 1; j < len(d.Packets) && d.Packets[j].TSUnix-p.TSUnix < 3600; j++ {
				q := &d.Packets[j]
				if q.Stream != p.Stream {
					continue
				}
				if q.Dir == "c2s" && strings.Contains(q.Info, "START_REPLICATION") {
					break
				}
				if q.Dir == "s2c" && strings.Contains(q.Info, "next_tli") {
					tlEnd = j
					tl := ""
					if s := reStartRepl.FindStringSubmatch(p.Info); s != nil {
						tl = " " + s[3]
					}
					detail += fmt.Sprintf("; %s ended timeline%s %s ms later (next_tli): it had been promoted, and the standby asked for the new timeline's history and started again",
						m.name(p.Dst), tl, pktNum((q.TSUnix-p.TSUnix)*1000))
					break
				}
			}
		}
		var exs []int
		for _, k := range []int{i, ans, tlEnd} {
			if k >= 0 {
				if ex := m.exOfFrame(d.Packets[k].No); ex >= 0 && m.Exchanges[ex].Kind != "connection" {
					exs = append(exs, ex)
				}
			}
		}
		if len(exs) == 0 {
			continue
		}
		if tlEnd >= 0 {
			end = d.Packets[tlEnd].TSUnix
		}
		c := m.addDerivedChain("sync", exs, p.TSUnix, end, outcome)
		c.Episode = &pktEpisode{Engine: kind, Detail: detail, Replicas: []string{m.name(p.Src)}}
		c.Label = fmt.Sprintf("Replica %s syncs from %s (%s)", m.name(p.Src), m.name(p.Dst), kind)
		if ans < 0 {
			c.Summary = fmt.Sprintf("%s asked %s to start replication (%s); no answer in the capture.", m.name(p.Src), m.name(p.Dst), pktEllipsis(p.Info, 60))
		} else {
			c.Summary = fmt.Sprintf("%s asked %s to start replication (%s); answered in %s ms: %s.", m.name(p.Src), m.name(p.Dst), pktEllipsis(p.Info, 60), pktNum(c.DurMS), detail)
		}
	}
}

// memberTurns counts the times a host of a asked a host of b and b answered (in either
// TCP direction: a primary's push to a replica answered by the replica's report counts),
// in sequence (overlapping turns count once), between start and end.
func (m *pktModel) memberTurns(a, b map[string]bool, start, end float64) (int, int) {
	d := m.in.D
	type iv struct{ s, e float64 }
	var ivs []iv
	pending := map[int]float64{} // stream → when a's last unanswered message left
	for i := m.pktIndexAt(pktTimeOrdered(d), start-0.0005); i < len(d.Packets) && d.Packets[i].TSUnix <= end+0.0005; i++ {
		p := &d.Packets[i]
		if p.TSUnix < start-0.0005 || !pktIsData(p) || p.Stream < 0 {
			continue
		}
		s, t := pktHostOf(p.Src), pktHostOf(p.Dst)
		switch {
		case a[s] && b[t]:
			if _, ok := pending[p.Stream]; !ok {
				pending[p.Stream] = p.TSUnix
			}
		case b[s] && a[t]:
			if at, ok := pending[p.Stream]; ok {
				ivs = append(ivs, iv{at, p.TSUnix})
				delete(pending, p.Stream)
			}
		}
	}
	sort.Slice(ivs, func(i, j int) bool { return ivs[i].s < ivs[j].s })
	n := 0
	var cur iv
	for i, v := range ivs {
		if i == 0 || v.s > cur.e {
			n++
			cur = v
			continue
		}
		if v.e > cur.e {
			cur.e = v.e
		}
	}
	return n, len(ivs)
}

// pktIndexAt is the first packet at or after t when the packets are in time order (a
// merged capture is), else 0 so a scan still sees every packet.
func (m *pktModel) pktIndexAt(sorted bool, t float64) int {
	d := m.in.D
	if !sorted {
		return 0
	}
	return sort.Search(len(d.Packets), func(i int) bool { return d.Packets[i].TSUnix >= t })
}

// pktTimeOrdered reports whether the packets are in time order.
func pktTimeOrdered(d *pktDecoded) bool {
	for i := 1; i < len(d.Packets); i++ {
		if d.Packets[i].TSUnix < d.Packets[i-1].TSUnix {
			return false
		}
	}
	return true
}
