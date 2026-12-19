package main

// pktexchange.go — messages and exchanges: the units a capture is read in (spec 6.3).
//
// Frames are what the wire carries; nobody reasons in them. A person reads "the server
// greeted, the client logged in as testuser01, the server answered OK 1.6 s later".
// This file turns a decoded capture (one tap or several merged, pktmerge.go) into:
//
//   - **Messages**: one protocol unit in one direction, built from one or more frames
//     (a ServerHello and its continuation, a result set over forty segments, a SYN).
//     Bare ACKs carry nothing and are not messages; they are kept as frames of the
//     exchange they fall in, so nothing is thrown away.
//   - **Exchanges**: a request and what answers it, with when it was sent, when the
//     answer was complete, and how it ended (ok, error with its code, no answer,
//     encrypted). A TCP connection is itself an exchange that contains the exchanges on
//     it: the connect (SYN → SYN,ACK), the TLS handshake, the auth phase, each command,
//     the close.
//
// The decoders already mark each frame with its direction, command, status, error and
// round trip. Pairing is done here from those marks, by turns: a run of messages from
// the client followed by a run from the server is one exchange. That rule is what all
// request/response protocols share, so it is the default; what differs per engine (the
// MySQL auth phase spanning several turns, a PostgreSQL extended query, a MongoDB cursor
// with its getMores, a Valkey MULTI…EXEC, a DNS lookup over UDP) is grouped on top.
//
// Times are taken where they mean something: a message is sent at the sender's tap and
// arrives at the receiver's tap (each frame keeps every tap's sighting, pktmerge.go), so
// an exchange starts when its request left the asker and ends when the answer reached
// the asker. With one tap both are the one time the frame has.

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// pktMessage is one protocol unit in one direction.
type pktMessage struct {
	ID        int         `json:"id"`
	Exchange  int         `json:"exchange"`
	Stream    int         `json:"stream"`
	From      string      `json:"from"` // ip:port
	To        string      `json:"to"`
	Proto     string      `json:"proto"`
	Label     string      `json:"label"`
	Kind      string      `json:"kind"` // data | control
	Frames    []int       `json:"frames"`
	Sent      float64     `json:"sent"`    // epoch seconds at the sender's tap
	Arrived   float64     `json:"arrived"` // epoch seconds at the receiver's tap (= sent when it was not tapped)
	Bytes     int         `json:"bytes"`   // payload bytes
	Issues    []string    `json:"issues,omitempty"`
	Secrets   []pktSecret `json:"secrets,omitempty"`
	NoReply   bool        `json:"noReply,omitempty"` // a message the protocol never answers (COM_QUIT, unbind, SSLRequest)
	Encrypted bool        `json:"encrypted,omitempty"`

	first      int    // index in pktDecoded.Packets of its first frame
	ctl        string // SYN | SYN,ACK | ACK | FIN | RST for a control message
	fromClient bool
}

// pktExchange is a request and what answers it, or a container of such (a connection,
// an auth phase, a transaction).
type pktExchange struct {
	ID       int    `json:"id"`
	Parent   int    `json:"parent"` // -1 at the top
	Children []int  `json:"children,omitempty"`
	Kind     string `json:"kind"` // connection | connect | tls | auth | command | push | close | lookup | datagram | transaction
	Proto    string `json:"proto"`
	Label    string `json:"label"`
	Command  string `json:"command,omitempty"`
	Stream   int    `json:"stream"` // -1 for UDP
	Client   string `json:"client"` // ip:port of the asker
	Server   string `json:"server"`

	Start float64 `json:"start"` // request sent, at the asker's tap
	End   float64 `json:"end"`   // answer complete, at the asker's tap
	DurMS float64 `json:"durMs"`

	Outcome  string `json:"outcome"` // ok | error | noanswer | encrypted | answered | open
	ErrCode  string `json:"errCode,omitempty"`
	ErrClass string `json:"errClass,omitempty"`
	Result   string `json:"result,omitempty"`
	Note     string `json:"note,omitempty"` // what was inferred, and from what

	User  string   `json:"user,omitempty"`
	DB    string   `json:"db,omitempty"`
	DN    string   `json:"dn,omitempty"`
	Name  string   `json:"name,omitempty"`  // the object: a DNS name, an LDAP filter, a key, a namespace
	Parts []string `json:"parts,omitempty"` // a pipeline's commands

	Messages []int       `json:"messages,omitempty"`
	Frames   []int       `json:"frames,omitempty"`
	Bytes    int         `json:"bytes"`
	Issues   []string    `json:"issues,omitempty"`
	Secrets  []pktSecret `json:"secrets,omitempty"`
	Taps     []string    `json:"taps,omitempty"`
	Folded   bool        `json:"folded,omitempty"` // a heartbeat or position update: folded by default
	Blocking bool        `json:"blocking"`         // the asker waits for it (a close or a message nobody answers does not)

	// How this exchange came under its parent when that is not its own connection.
	Link *pktLink `json:"link,omitempty"`

	Chain int `json:"chain"`
	Depth int `json:"depth"`

	// spanStart/spanEnd cover the exchange and every blocking exchange under it.
	spanStart, spanEnd float64
	answers            []string // DNS answers
	qtype              string   // DNS question types, comma-joined
	ptrName            string   // the name a PTR lookup answered
	absorbed           bool     // a connection whose every exchange was linked elsewhere
}

// pktModelIn is what the model is built from.
type pktModelIn struct {
	D *pktDecoded
	// Names maps an address to its node label (capture.Hosts); TapOf maps an address to
	// the id of the tap on that host. Both may be empty (one uploaded file).
	Names map[string]string
	TapOf map[string]string
	Taps  int
}

// pktModel is a capture read as messages, exchanges and chains.
type pktModel struct {
	in        pktModelIn
	Messages  []pktMessage
	Exchanges []*pktExchange
	Chains    []*pktChain
	// frameEx maps a frame number to the exchange that holds it, frameMsg to its message
	// (-1 for none).
	frameEx  []int
	frameMsg []int

	// Built on first use by the findings: when each connection switched to TLS, and per
	// server an exchange another login made to a dependency.
	tlsOnce sync.Once
	tlsAt   map[int]float64
	depOnce sync.Once
	deps    map[string]*pktExchange
}

// ---------------------------------------------------------------- times and hosts

func (m *pktModel) host(addr string) string { return pktHostOf(addr) }

// name is a host's label for an address, or the address itself.
func (m *pktModel) name(addr string) string {
	ip := pktHostOf(addr)
	if n := m.in.Names[ip]; n != "" {
		return n
	}
	return ip
}

func (m *pktModel) tapped(ip string) bool { return m.in.TapOf[ip] != "" }

func pktPortOf(addr string) int {
	i := strings.LastIndex(addr, ":")
	if i < 0 {
		return 0
	}
	n, _ := strconv.Atoi(addr[i+1:])
	return n
}

// sightingAt is the frame's time at the tap on ip, if that tap saw it.
func (m *pktModel) sightingAt(p *pktPacket, ip string) (float64, bool) {
	tap := m.in.TapOf[ip]
	if tap == "" {
		return 0, false
	}
	for _, s := range p.Seen {
		if s.Tap == tap {
			return s.TS, true
		}
	}
	return 0, false
}

// sentAt is when a frame left its sender: the sender's sighting, else the frame's time.
func (m *pktModel) sentAt(p *pktPacket) float64 {
	if t, ok := m.sightingAt(p, pktHostOf(p.Src)); ok {
		return t
	}
	return p.TSUnix
}

// arrivedAt is when a frame reached its receiver: the receiver's sighting, else the
// sent time plus a known transit, else the sent time.
func (m *pktModel) arrivedAt(p *pktPacket) float64 {
	if t, ok := m.sightingAt(p, pktHostOf(p.Dst)); ok {
		return t
	}
	if p.TransitUs != nil {
		return m.sentAt(p) + *p.TransitUs/1e6
	}
	return m.sentAt(p)
}

// ---------------------------------------------------------------- build

// pktBuildModel reads a decoded capture as messages, exchanges and chains.
func pktBuildModel(in pktModelIn) *pktModel {
	if in.Names == nil {
		in.Names = map[string]string{}
	}
	if in.TapOf == nil {
		in.TapOf = map[string]string{}
	}
	m := &pktModel{in: in}
	d := in.D
	maxNo := 0
	for i := range d.Packets {
		if d.Packets[i].No > maxNo {
			maxNo = d.Packets[i].No
		}
	}
	m.frameEx = make([]int, maxNo+1)
	m.frameMsg = make([]int, maxNo+1)
	for i := range m.frameEx {
		m.frameEx[i], m.frameMsg[i] = -1, -1
	}

	byStream := map[int][]int{}
	var udp []int
	for i := range d.Packets {
		p := &d.Packets[i]
		switch {
		case p.Stream >= 0:
			byStream[p.Stream] = append(byStream[p.Stream], i)
		case p.Proto != "" && p.Proto != "IP" && p.Proto != "UDP" && p.Proto != "ICMP" && p.Proto != "ARP" && p.Proto != "?":
			udp = append(udp, i)
		}
	}
	streams := map[int]*pktStream{}
	for i := range d.Streams {
		streams[d.Streams[i].Index] = &d.Streams[i]
	}
	ids := make([]int, 0, len(byStream))
	for id := range byStream {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	for _, id := range ids {
		st := streams[id]
		if st == nil {
			first := &d.Packets[byStream[id][0]]
			st = &pktStream{Index: id, Client: first.Src, Server: first.Dst}
			if first.Dir == "s2c" {
				st.Client, st.Server = first.Dst, first.Src
			}
		}
		m.buildStream(st, byStream[id])
	}
	m.buildDatagrams(udp)
	m.attachLooseFrames(byStream)
	for _, x := range m.Exchanges {
		x.Frames = pktUniqueSorted(x.Frames)
		x.Taps = m.tapsOf(x.Frames)
	}
	pktApplyLinkRules(m)
	m.buildChains()
	return m
}

// draft is an exchange before it gets an id: its messages and the exchanges under it.
type pktDraft struct {
	kind     string
	msgs     []int
	children []*pktDraft
	noReply  bool
	outcome  string // forced outcome (auth over TLS), "" to compute
	errClass string
	note     string
	label    string
}

// serverFirst is whether the server speaks first on this role (MySQL greets).
func pktServerFirst(role string) bool { return role == pktRoleMySQL }

func pktHasFlag(flags, f string) bool {
	for _, x := range strings.Split(flags, ",") {
		if x == f {
			return true
		}
	}
	return false
}

// streamMessages turns one connection's frames into messages, in order.
func (m *pktModel) streamMessages(st *pktStream, idxs []int) []int {
	d := m.in.D
	var out []int
	last := map[string]int{"c2s": -1, "s2c": -1}
	lastAny := -1
	synAcked, handshakeAck := false, false
	serverFirst := pktServerFirst(st.Role)
	newMsg := func(i int, kind, ctl string) int {
		p := &d.Packets[i]
		msg := pktMessage{
			ID: len(m.Messages), Exchange: -1, Stream: st.Index, From: p.Src, To: p.Dst,
			Proto: p.Proto, Label: p.Info, Kind: kind, first: i, ctl: ctl,
			Sent: m.sentAt(p), Arrived: m.arrivedAt(p), fromClient: p.Dir == "c2s",
		}
		if ctl != "" {
			msg.Proto, msg.Label = "TCP", ctl
		}
		m.Messages = append(m.Messages, msg)
		out = append(out, msg.ID)
		return msg.ID
	}
	addFrame := func(id, i int) {
		p := &d.Packets[i]
		msg := &m.Messages[id]
		msg.Frames = append(msg.Frames, p.No)
		msg.Arrived = m.arrivedAt(p)
		if msg.ctl == "" {
			msg.Bytes += p.PayloadLen
			msg.Secrets = append(msg.Secrets, p.Secrets...)
		}
		msg.Issues = pktDedupe(append(msg.Issues, p.Issues...))
		if m.frameMsg[p.No] < 0 {
			m.frameMsg[p.No] = id
		}
	}
	for _, i := range idxs {
		p := &d.Packets[i]
		syn, fin, rst := pktHasFlag(p.Flags, "SYN"), pktHasFlag(p.Flags, "FIN"), pktHasFlag(p.Flags, "RST")
		retrans := p.hasIssue("TCP retransmission")
		if p.PayloadLen == 0 && !syn && !fin && !rst {
			// The client's ACK that completes the handshake is a message only where the
			// server speaks next: until it arrives the server cannot greet.
			if serverFirst && synAcked && !handshakeAck && p.Dir == "c2s" {
				handshakeAck = true
				id := newMsg(i, "control", "ACK")
				addFrame(id, i)
			}
			continue
		}
		if p.PayloadLen > 0 {
			switch {
			case retrans && last[p.Dir] >= 0:
				addFrame(last[p.Dir], i)
			case strings.HasPrefix(p.Info, "[continuation]") && last[p.Dir] >= 0 && lastAny == last[p.Dir]:
				addFrame(last[p.Dir], i)
			default:
				id := newMsg(i, "data", "")
				msg := &m.Messages[id]
				msg.NoReply = pktNoReply(p)
				msg.Encrypted = p.Proto == "TLS" && !strings.Contains(p.Info, "Handshake")
				addFrame(id, i)
				last[p.Dir], lastAny = id, id
			}
		}
		if syn || fin || rst {
			ctl := "FIN"
			switch {
			case syn && pktHasFlag(p.Flags, "ACK"):
				ctl = "SYN,ACK"
				synAcked = true
			case syn:
				ctl = "SYN"
			case rst:
				ctl = "RST"
			}
			// A resent SYN or FIN is the same message again.
			if retrans && len(out) > 0 {
				prev := &m.Messages[out[len(out)-1]]
				if prev.ctl == ctl && prev.From == p.Src {
					addFrame(prev.ID, i)
					continue
				}
			}
			id := newMsg(i, "control", ctl)
			addFrame(id, i)
		}
	}
	return out
}

// pktNoReply reports a request the protocol never answers.
func pktNoReply(p *pktPacket) bool {
	if p.Dir != "c2s" {
		return false
	}
	switch p.Command {
	case "COM_QUIT", "COM_STMT_CLOSE", "COM_STMT_SEND_LONG_DATA", "unbindRequest", "abandonRequest", "Terminate", "SEMISYNC_ACK",
		"StandbyStatusUpdate", "HotStandbyFeedback": // a standby's reports are not requests the primary answers
		return true
	}
	return strings.HasPrefix(p.Info, "SSLRequest")
}

// buildStream builds one connection's exchanges.
func (m *pktModel) buildStream(st *pktStream, idxs []int) {
	msgs := m.streamMessages(st, idxs)
	var ctl, data []int
	for _, id := range msgs {
		if m.Messages[id].ctl != "" {
			ctl = append(ctl, id)
		} else {
			data = append(data, id)
		}
	}
	root := &pktDraft{kind: "connection"}

	// Connect: SYN → SYN,ACK (or RST), with the completing ACK where the server speaks first.
	used := map[int]bool{}
	if len(ctl) > 0 && m.Messages[ctl[0]].ctl == "SYN" {
		c := &pktDraft{kind: "connect", msgs: []int{ctl[0]}}
		used[ctl[0]] = true
		for _, id := range ctl[1:] {
			switch m.Messages[id].ctl {
			case "SYN,ACK":
				c.msgs = append(c.msgs, id)
				used[id] = true
			case "ACK":
				if len(c.msgs) == 2 {
					c.msgs = append(c.msgs, id)
					used[id] = true
				}
			case "RST":
				if len(c.msgs) == 1 {
					c.msgs = append(c.msgs, id)
					used[id] = true
					c.outcome, c.errClass = "error", "refused"
				}
			}
			if len(c.msgs) >= 3 || c.outcome != "" {
				break
			}
		}
		root.children = append(root.children, c)
	}
	// Close: the first FIN or RST, and the other side's.
	var closeD *pktDraft
	for _, id := range ctl {
		if used[id] {
			continue
		}
		msg := &m.Messages[id]
		if msg.ctl != "FIN" && msg.ctl != "RST" {
			continue
		}
		if closeD == nil {
			closeD = &pktDraft{kind: "close", msgs: []int{id}}
		} else {
			closeD.msgs = append(closeD.msgs, id)
		}
		used[id] = true
	}

	app := m.streamDrafts(st, data, closeD)
	root.children = append(root.children, app...)
	if closeD != nil {
		root.children = append(root.children, closeD)
	}
	for _, id := range ctl {
		if !used[id] {
			root.msgs = append(root.msgs, id) // a stray handshake ACK
		}
	}
	m.materialize(root, -1, st)
}

// streamDrafts pairs a connection's data messages into exchanges and groups them the way
// the engine does.
func (m *pktModel) streamDrafts(st *pktStream, data []int, closeD *pktDraft) []*pktDraft {
	// The TLS handshake, from SSLRequest (when the protocol asks for TLS in-band) to the
	// last handshake record; its messages are not paired by turns.
	var tls *pktDraft
	hs := map[int]bool{}
	for k, id := range data {
		if !strings.Contains(m.Messages[id].Label, "ClientHello") {
			continue
		}
		tls = &pktDraft{kind: "tls"}
		start := k
		for j := k - 1; j >= 0 && j >= k-2; j-- {
			if strings.HasPrefix(m.Messages[data[j]].Label, "SSLRequest") {
				start = j
				break
			}
		}
		end := k
		for j := k + 1; j < len(data); j++ {
			l := m.Messages[data[j]].Label
			if strings.Contains(l, "Handshake") || strings.Contains(l, "ChangeCipherSpec") || strings.Contains(l, "Alert") {
				end = j
				continue
			}
			break
		}
		for j := start; j <= end; j++ {
			tls.msgs = append(tls.msgs, data[j])
			hs[data[j]] = true
		}
		break
	}

	// Turns: a run of messages from one side. A client turn and the server turn after it
	// are one exchange; a server turn nobody asked for is a push (a greeting, a WAL record).
	type turn struct {
		client bool
		msgs   []int
	}
	var turns []turn
	var order []*pktDraft // drafts in time order, the TLS one at its place
	tlsPlaced := false
	flushTLS := func(before int) {
		if tls != nil && !tlsPlaced && (before < 0 || m.Messages[tls.msgs[0]].Sent <= m.Messages[before].Sent) {
			order = append(order, tls)
			tlsPlaced = true
		}
	}
	for _, id := range data {
		if hs[id] {
			continue
		}
		c := m.Messages[id].fromClient
		if len(turns) > 0 && turns[len(turns)-1].client == c {
			turns[len(turns)-1].msgs = append(turns[len(turns)-1].msgs, id)
		} else {
			turns = append(turns, turn{client: c, msgs: []int{id}})
		}
	}
	// Streams of messages nobody answers, one exchange each: Galera's group
	// communication (a write-set, a keepalive, a flow-control message) and a binlog
	// dump's events (a transaction, a heartbeat), so each can be linked on its own.
	galera := pktRoleIsGalera(st.Role)
	for i := 0; i < len(turns); i++ {
		t := turns[i]
		flushTLS(t.msgs[0])
		if galera || (!t.client && m.anyBinlogEvent(t.msgs)) {
			for _, id := range t.msgs {
				order = append(order, &pktDraft{kind: "push", msgs: []int{id}})
			}
			continue
		}
		if !t.client {
			// A MongoDB oplog fetcher is one request before the capture and then only
			// replies (exhaust): each batch is its own push, or a whole oplog tail becomes
			// one exchange and no batch can be linked to the write it carries. (A streaming
			// hello stays one exchange: its pushes cause nothing.)
			if st.RoleLabel == "MongoDB/oplog" {
				for _, id := range t.msgs {
					order = append(order, &pktDraft{kind: "push", msgs: []int{id}})
				}
				continue
			}
			order = append(order, &pktDraft{kind: "push", msgs: t.msgs})
			continue
		}
		var req []int
		for _, id := range t.msgs {
			if m.Messages[id].NoReply {
				if len(req) > 0 {
					order = append(order, &pktDraft{kind: "command", msgs: req})
					req = nil
				}
				order = append(order, &pktDraft{kind: "command", msgs: []int{id}, noReply: true})
				continue
			}
			req = append(req, id)
		}
		if len(req) == 0 {
			continue
		}
		dr := &pktDraft{kind: "command", msgs: req}
		var resp []int
		var pushes []int
		if i+1 < len(turns) && !turns[i+1].client {
			resp = turns[i+1].msgs
			switch {
			// COM_BINLOG_DUMP is answered by its first events; what follows is the
			// stream, one push per message.
			case len(resp) > 1 && m.anyBinlogEvent(resp):
				resp, pushes = resp[:1], resp[1:]
			// MongoDB answers each request with one reply; on an oplog connection more
			// replies than requests are the exhaust stream's batches, each its own push.
			case st.RoleLabel == "MongoDB/oplog" && len(resp) > len(req):
				resp, pushes = resp[:len(req)], resp[len(req):]
			}
			dr.msgs = append(dr.msgs, resp...)
			i++
		}
		// A Valkey pipeline sent as several messages is answered in order, one reply
		// per command: one exchange, with a child per command.
		if pktIsValkey(st) && len(req) > 1 && len(resp) == len(req) {
			dr = &pktDraft{kind: "command", label: fmt.Sprintf("Pipeline of %d commands", len(req))}
			for k := range req {
				dr.children = append(dr.children, &pktDraft{kind: "command", msgs: []int{req[k], resp[k]}})
			}
		}
		order = append(order, dr)
		for _, id := range pushes {
			order = append(order, &pktDraft{kind: "push", msgs: []int{id}})
		}
	}
	flushTLS(-1)

	switch {
	case st.Role == pktRoleMySQL:
		order = m.groupMySQLAuth(order, tls, closeD)
	case st.Role == pktRolePostgres:
		order = m.groupUntil(order, func(d *pktDraft) bool { return m.draftCommand(d) == "StartupMessage" },
			func(d *pktDraft) bool {
				return m.draftHas(d, "ReadyForQuery") || m.draftHas(d, "AuthenticationOk") || m.draftError(d)
			}, "auth", false)
	case strings.HasPrefix(st.RoleLabel, "MongoDB") || st.Role == pktRoleMongo:
		// MongoDB connections are told apart by content (client, oplog, heartbeat…), so
		// the label, not the role, says the connection is MongoDB.
		order = m.groupUntil(order, func(d *pktDraft) bool {
			c := m.draftCommand(d)
			return c == "saslStart" || c == "authenticate"
		}, func(d *pktDraft) bool {
			return m.draftHas(d, "done: true") || m.draftError(d) || m.draftCommand(d) == "authenticate"
		}, "auth", true)
		order = m.groupCursors(order)
	case pktIsValkey(st):
		order = m.groupUntil(order, func(d *pktDraft) bool { return strings.EqualFold(m.draftCommand(d), "MULTI") },
			func(d *pktDraft) bool {
				c := strings.ToUpper(m.draftCommand(d))
				return c == "EXEC" || c == "DISCARD"
			}, "transaction", true)
	}
	return order
}

// anyBinlogEvent reports whether one of the messages is a binlog event (pktmysqlrepl.go).
func (m *pktModel) anyBinlogEvent(ids []int) bool {
	for _, id := range ids {
		if m.in.D.Packets[m.Messages[id].first].Command == "BINLOG_EVENT" {
			return true
		}
	}
	return false
}

// pktIsValkey reports a Valkey client or Sentinel connection. Like MongoDB's, a Valkey
// connection's role is refined by content (client, replication), so the label decides.
func pktIsValkey(st *pktStream) bool {
	if st.Role == pktRoleValkey || st.Role == pktRoleSentinel {
		return true
	}
	return (strings.HasPrefix(st.RoleLabel, "Valkey") || strings.HasPrefix(st.RoleLabel, "Sentinel")) && !strings.Contains(st.RoleLabel, "bus")
}

// draftCommand is the Command of a draft's first client message.
func (m *pktModel) draftCommand(d *pktDraft) string {
	for _, id := range d.msgs {
		msg := &m.Messages[id]
		if msg.fromClient {
			return m.in.D.Packets[msg.first].Command
		}
	}
	return ""
}

// draftHas reports whether a server message of the draft's says s.
func (m *pktModel) draftHas(d *pktDraft, s string) bool {
	for _, id := range d.msgs {
		if msg := &m.Messages[id]; !msg.fromClient && strings.Contains(msg.Label, s) {
			return true
		}
	}
	return false
}

// draftError reports whether a server message of the draft's is an error.
func (m *pktModel) draftError(d *pktDraft) bool {
	for _, id := range d.msgs {
		msg := &m.Messages[id]
		if !msg.fromClient && m.msgError(msg) {
			return true
		}
	}
	return false
}

// msgError reports whether a message is an error answer.
func (m *pktModel) msgError(msg *pktMessage) bool {
	d := m.in.D
	for _, no := range msg.Frames {
		if m.frameMsg[no] != msg.ID {
			continue
		}
		p := m.packet(no)
		if p == nil {
			continue
		}
		if p.Expected != "" {
			continue // an error the decoder knows to be the normal result of something else
		}
		if p.ErrCode != 0 || p.ErrState != "" || strings.HasPrefix(p.Status, "Error") || strings.HasPrefix(p.Status, "Write error") {
			return true
		}
		if len(p.Status) >= 3 && (p.Status[0] == '4' || p.Status[0] == '5') && p.Status[1] >= '0' && p.Status[1] <= '9' {
			return true
		}
	}
	_ = d
	return false
}

// packet is the frame with a number.
func (m *pktModel) packet(no int) *pktPacket {
	d := m.in.D
	if no-1 >= 0 && no-1 < len(d.Packets) && d.Packets[no-1].No == no {
		return &d.Packets[no-1]
	}
	i := sort.Search(len(d.Packets), func(i int) bool { return d.Packets[i].No >= no })
	if i < len(d.Packets) && d.Packets[i].No == no {
		return &d.Packets[i]
	}
	return nil
}

// groupUntil folds the drafts from one that starts a phase to the one that ends it into
// one exchange. With keep the drafts stay as its children; without, their messages
// become the phase's own (the turns of an auth phase are not exchanges of their own).
func (m *pktModel) groupUntil(order []*pktDraft, starts, ends func(*pktDraft) bool, kind string, keep bool) []*pktDraft {
	var out []*pktDraft
	for i := 0; i < len(order); i++ {
		d := order[i]
		if d.kind == "tls" || !starts(d) {
			out = append(out, d)
			continue
		}
		g := &pktDraft{kind: kind}
		j := i
		for ; j < len(order); j++ {
			x := order[j]
			if j > i && kind == "auth" && keep && m.draftCommand(x) != "saslContinue" {
				// A MongoDB auth phase is saslStart and its saslContinues; anything else ends it.
				j--
				break
			}
			if keep || x.kind == "tls" {
				g.children = append(g.children, x)
			} else {
				g.msgs = append(g.msgs, x.msgs...)
				g.children = append(g.children, x.children...)
			}
			if ends(x) {
				break
			}
		}
		out = append(out, g)
		i = j
	}
	return out
}

// groupMySQLAuth makes the auth phase one exchange: from the greeting to the OK or ERR
// that ends it. Over TLS those are encrypted; the end is then inferred (see below).
func (m *pktModel) groupMySQLAuth(order []*pktDraft, tls *pktDraft, closeD *pktDraft) []*pktDraft {
	gi := -1
	for i, d := range order {
		if d.kind == "push" && len(d.msgs) > 0 && strings.HasPrefix(m.Messages[d.msgs[0]].Label, "Server greeting") {
			gi = i
			break
		}
	}
	if gi < 0 {
		return order
	}
	auth := &pktDraft{kind: "auth"}
	if tls == nil {
		end := len(order) - 1
		for j := gi; j < len(order); j++ {
			if m.draftHas(order[j], "Login OK") || m.draftError(order[j]) {
				end = j
				break
			}
			if j > gi && m.draftCommand(order[j]) != "" && strings.HasPrefix(m.draftCommand(order[j]), "COM_") {
				end = j - 1
				break
			}
		}
		for _, d := range order[gi : end+1] {
			auth.msgs = append(auth.msgs, d.msgs...)
		}
		if end == len(order)-1 && !m.draftHas(order[end], "Login OK") && !m.draftError(order[end]) {
			auth.note = "the capture ends before the server answered the login"
		}
		return append(append(append([]*pktDraft{}, order[:gi]...), auth), order[end+1:]...)
	}

	// Over TLS the HandshakeResponse, any auth switch and the OK or ERR are encrypted
	// records. The login ends either at a close (the server hangs up on a failed login;
	// a client that cannot continue hangs up itself) within the first three exchanges
	// after the handshake, or at the end of the server turn that took longest among
	// those three: that is the one in which the server checked the credentials, and in
	// which it asked its directory if it uses one.
	ti := -1
	for i, d := range order {
		if d == tls {
			ti = i
		}
	}
	if ti < gi {
		return order
	}
	after := order[ti+1:]
	closeAt, closer := 0.0, ""
	if closeD != nil && len(closeD.msgs) > 0 {
		cm := &m.Messages[closeD.msgs[0]]
		closeAt = cm.Sent
		closer = "server"
		if cm.fromClient {
			closer = "client"
		}
	}
	before := 0
	for _, d := range after {
		if closeAt > 0 && m.Messages[d.msgs[0]].Sent >= closeAt {
			break
		}
		before++
	}
	end := -1
	switch {
	case closeAt > 0 && before <= 3:
		end = len(after) - 1
		auth.outcome = "error"
		auth.errClass = "closed by " + closer
		auth.note = fmt.Sprintf("encrypted; the %s closed the connection after this exchange, which is how a refused login ends", closer)
		if closer == "client" {
			auth.note = "encrypted; the client closed the connection during the login (it could not continue, e.g. a plugin it may not use)"
		}
	default:
		best := -1.0
		for k := 0; k < len(after) && k < 3; k++ {
			if w := m.draftServerWait(after[k]); w > best {
				best, end = w, k
			}
		}
		auth.outcome = "encrypted"
		auth.note = "encrypted; the end of the login is inferred: the server turn that took longest among the first three after the TLS handshake"
	}
	for _, d := range order[gi:ti] {
		auth.msgs = append(auth.msgs, d.msgs...)
	}
	auth.children = append(auth.children, tls)
	for _, d := range after[:end+1] {
		auth.msgs = append(auth.msgs, d.msgs...)
	}
	return append(append(append([]*pktDraft{}, order[:gi]...), auth), after[end+1:]...)
}

// draftServerWait is how long the server took to start answering a draft's request.
func (m *pktModel) draftServerWait(d *pktDraft) float64 {
	lastReq, firstResp := 0.0, 0.0
	for _, id := range d.msgs {
		msg := &m.Messages[id]
		if msg.fromClient {
			lastReq = msg.Arrived
		} else if firstResp == 0 {
			firstResp = msg.Sent
		}
	}
	if firstResp == 0 || lastReq == 0 {
		return -1
	}
	return firstResp - lastReq
}

// groupCursors puts a MongoDB cursor's getMores under the find or aggregate that opened it.
func (m *pktModel) groupCursors(order []*pktDraft) []*pktDraft {
	open := map[string]*pktDraft{}
	var out []*pktDraft
	for _, d := range order {
		cmd := m.draftCommand(d)
		if cmd == "getMore" {
			if c := pktCursorID(m.draftLabel(d, true)); c != "" && open[c] != nil {
				open[c].children = append(open[c].children, d)
				continue
			}
		}
		out = append(out, d)
		if cmd == "find" || cmd == "aggregate" {
			if c := pktCursorID(m.draftLabel(d, false)); c != "" {
				open[c] = d
			}
		}
	}
	return out
}

// draftLabel is the label of the draft's first client (or server) message.
func (m *pktModel) draftLabel(d *pktDraft, client bool) string {
	for _, id := range d.msgs {
		if m.Messages[id].fromClient == client {
			return m.Messages[id].Label
		}
	}
	return ""
}

// pktCursorID is the cursor id in "… cursor 7648922318530284142 …", "" when absent or 0.
func pktCursorID(s string) string {
	i := strings.Index(s, "cursor ")
	if i < 0 {
		return ""
	}
	r := s[i+7:]
	j := 0
	for j < len(r) && r[j] >= '0' && r[j] <= '9' {
		j++
	}
	if j == 0 || r[:j] == "0" {
		return ""
	}
	return r[:j]
}

// materialize gives a draft and everything under it ids, times and outcomes.
func (m *pktModel) materialize(d *pktDraft, parent int, st *pktStream) int {
	x := &pktExchange{
		ID: len(m.Exchanges), Parent: parent, Kind: d.kind, Stream: -1, Outcome: d.outcome,
		ErrClass: d.errClass, Note: d.note, Blocking: d.kind != "close" && !d.noReply, Label: d.label,
	}
	if st != nil {
		x.Stream, x.Client, x.Server = st.Index, st.Client, st.Server
		x.Proto = st.RoleLabel
		if x.Proto == "" {
			x.Proto = "TCP"
		}
	}
	m.Exchanges = append(m.Exchanges, x)
	x.Messages = append(x.Messages, d.msgs...)
	for _, id := range d.msgs {
		msg := &m.Messages[id]
		msg.Exchange = x.ID
		x.Bytes += msg.Bytes
		x.Secrets = append(x.Secrets, msg.Secrets...)
		x.Issues = append(x.Issues, msg.Issues...)
		for _, no := range msg.Frames {
			x.Frames = append(x.Frames, no)
			if m.frameEx[no] < 0 || m.frameMsg[no] == id {
				m.frameEx[no] = x.ID
			}
		}
	}
	x.Issues = pktDedupe(x.Issues)
	for _, c := range d.children {
		id := m.materialize(c, x.ID, st)
		x.Children = append(x.Children, id)
	}
	m.describe(x, st, d)
	return x.ID
}

// describe sets an exchange's times, outcome, label and names from its messages.
func (m *pktModel) describe(x *pktExchange, st *pktStream, d *pktDraft) {
	var req, resp []*pktMessage
	for _, id := range x.Messages {
		msg := &m.Messages[id]
		if msg.fromClient {
			req = append(req, msg)
		} else {
			resp = append(resp, msg)
		}
	}
	// Times: from the first message sent to the last one arrived; a container covers its
	// children too.
	x.Start, x.End = 0, 0
	for _, id := range x.Messages {
		msg := &m.Messages[id]
		if x.Start == 0 || msg.Sent < x.Start {
			x.Start = msg.Sent
		}
		if msg.Arrived > x.End {
			x.End = msg.Arrived
		}
	}
	for _, c := range x.Children {
		cx := m.Exchanges[c]
		if x.Start == 0 || cx.Start < x.Start {
			x.Start = cx.Start
		}
		if cx.End > x.End {
			x.End = cx.End
		}
	}
	if x.Kind == "connection" && st != nil {
		x.Start, x.End = m.streamTimes(st, x)
	}
	x.DurMS = (x.End - x.Start) * 1000
	if d.noReply {
		x.End, x.DurMS = x.Start, 0
	}

	first := func(list []*pktMessage) *pktPacket {
		if len(list) == 0 {
			return nil
		}
		return &m.in.D.Packets[list[0].first]
	}
	rq := first(req)
	if rq != nil {
		x.Command = rq.Command
	}
	if st != nil && st.User != "" {
		x.User = st.User
	}
	if st != nil {
		x.DB = st.Database
	}

	switch x.Kind {
	case "connection":
		x.Label = fmt.Sprintf("%s connection %s → %s", x.Proto, m.name(x.Client), m.name(x.Server)+":"+strconv.Itoa(pktPortOf(x.Server)))
		if x.User != "" && !strings.Contains(x.User, "=") {
			x.Label += " as " + x.User
		}
		hasSyn := false
		reset := false
		for _, c := range x.Children {
			switch m.Exchanges[c].Kind {
			case "connect":
				hasSyn = true
			case "close":
				reset = reset || m.Exchanges[c].ErrClass == "reset"
			}
		}
		if !hasSyn {
			x.Note = "open before the capture started"
		}
		x.Outcome = "ok"
		if reset {
			x.Outcome, x.ErrClass = "error", "reset"
		}
		x.Blocking = true
		return
	case "connect":
		x.Proto = "TCP"
		x.Label = "TCP connect " + m.name(x.Client) + " → " + m.name(x.Server) + ":" + strconv.Itoa(pktPortOf(x.Server))
		switch {
		case x.Outcome == "error":
			x.Result = "refused (RST)"
		case len(resp) == 0:
			x.Outcome, x.Result = "noanswer", "no SYN,ACK"
			x.End, x.DurMS = x.Start, 0
		default:
			x.Outcome, x.Result = "ok", "SYN,ACK"
		}
		return
	case "close":
		x.Proto = "TCP"
		by := "client"
		if len(x.Messages) > 0 && !m.Messages[x.Messages[0]].fromClient {
			by = "server"
		}
		x.Label = "close by " + by
		x.Outcome = "ok"
		for _, id := range x.Messages {
			if m.Messages[id].ctl == "RST" {
				if p := m.packet(m.Messages[id].Frames[0]); p != nil && p.Expected != "" {
					x.Result, x.Note = "RST from "+m.name(m.Messages[id].From)+" (expected)", "expected: "+p.Expected
					continue
				}
				x.Outcome, x.ErrClass, x.Result = "error", "reset", "RST from "+m.name(m.Messages[id].From)
			}
		}
		return
	case "tls":
		x.Proto = "TLS"
		x.Label = "TLS handshake"
		for _, msg := range resp {
			if i := strings.Index(msg.Label, "— ServerHello: "); i >= 0 {
				x.Label += ": " + pktEllipsis(msg.Label[i+len("— ServerHello: "):], 100)
				break
			}
		}
		x.Outcome = "ok"
		if len(resp) == 0 {
			x.Outcome = "noanswer"
		}
		for _, id := range x.Messages {
			if strings.Contains(m.Messages[id].Label, "Alert") {
				x.Outcome, x.ErrClass, x.Result = "error", "TLS alert", pktEllipsis(m.Messages[id].Label, 120)
			}
		}
		return
	}

	// Commands, pushes, auth phases, groups.
	if rq != nil {
		x.Label = rq.Info
		if x.Kind == "auth" {
			x.Label = "Login"
		}
	} else if len(resp) > 0 {
		x.Label = m.in.D.Packets[resp[0].first].Info
	} else if len(x.Children) > 0 {
		x.Label = m.Exchanges[x.Children[0]].Label
	}
	if d.label != "" {
		x.Label = d.label
	}
	switch x.Kind {
	case "auth":
		user := x.User
		if user == "" {
			for _, msg := range req {
				if u := pktAfter(msg.Label, "Login request: user "); u != "" {
					user = strings.TrimSuffix(strings.SplitN(u, ",", 2)[0], " ")
				}
			}
		}
		x.User = user
		switch {
		case user != "":
			x.Label = "Login as " + user
		case x.Outcome == "encrypted" || x.Outcome == "error":
			x.Label = "Login (encrypted)"
		}
	case "transaction":
		x.Label = "Transaction: " + x.Label
	}
	if len(req) > 0 && strings.Contains(req[0].Label, " | ") && x.Kind == "command" {
		// Several messages in one frame: a Valkey pipeline, a PostgreSQL Parse/Bind/Execute.
		x.Parts = strings.Split(req[0].Label, " | ")
		if st != nil && pktIsValkey(st) {
			x.Label = fmt.Sprintf("Pipeline: %s", x.Parts[0])
		}
	}
	m.ldapNames(x, req)

	if x.Outcome != "" {
		if x.Outcome == "error" && x.Result == "" {
			x.Result = x.ErrClass
		}
		m.folded(x, st)
		return
	}
	// Outcome from the answer.
	switch {
	case d.noReply:
		x.Outcome, x.Note = "ok", "no reply expected"
	case len(resp) == 0 && len(x.Children) == 0:
		switch {
		case x.Kind == "auth":
			x.Outcome = "open"
		case len(req) > 0 && req[0].Encrypted:
			// An encrypted request nobody answered: a quit, or the end of the capture.
			x.Outcome, x.Result = "encrypted", "no answer"
			x.Label = fmt.Sprintf("Encrypted: %d bytes, no answer", pktMsgBytes(req))
		default:
			x.Outcome = "noanswer"
		}
	default:
		x.Outcome = "answered"
		allTLS, decoded := true, false
		for _, msg := range append(append([]*pktMessage{}, req...), resp...) {
			if !msg.Encrypted {
				allTLS = false
			}
		}
		for _, msg := range resp {
			p := &m.in.D.Packets[msg.first]
			if p.Proto != "TCP" && p.Proto != "TLS" {
				decoded = true
			}
			if m.msgError(msg) {
				x.Outcome = "error"
				m.errorOf(x, msg)
			} else if p.Expected != "" && x.Note == "" {
				x.Note = "expected: " + p.Expected
			}
		}
		if x.Outcome != "error" {
			switch {
			case allTLS && (len(req) > 0 || len(resp) > 0):
				x.Outcome = "encrypted"
				x.Label = fmt.Sprintf("Encrypted: %d bytes → %d bytes", pktMsgBytes(req), pktMsgBytes(resp))
			case decoded:
				x.Outcome = "ok"
			}
			if len(resp) > 0 && x.Outcome == "ok" {
				// The last reply that says how it ended, not a trailing ReadyForQuery.
				for i := len(resp) - 1; i >= 0; i-- {
					x.Result = pktEllipsis(pktResultText(resp[i].Label), 120)
					if !strings.HasPrefix(x.Result, "ReadyForQuery") {
						break
					}
				}
			}
			if len(req) == 0 && len(resp) == 0 {
				x.Outcome = "ok" // a group: its children say how it went
			}
		}
		if x.Outcome == "ok" || x.Outcome == "answered" {
			for _, c := range x.Children {
				if m.Exchanges[c].Outcome == "error" {
					x.Outcome = "error"
					cx := m.Exchanges[c]
					x.ErrCode, x.ErrClass, x.Result = cx.ErrCode, cx.ErrClass, cx.Result
				}
			}
		}
		if x.Kind == "push" && x.Outcome == "answered" {
			x.Outcome = "ok"
		}
	}
	m.folded(x, st)
}

// pktResultText trims the decoder's "(0.1 ms)" and operation prefix from a reply's label.
func pktResultText(s string) string {
	// Of several messages in one frame, the last that is not bookkeeping says how it
	// ended ("+2 more", ReadyForQuery and a statement's ParameterStatus are not that).
	if strings.Contains(s, " | ") {
		parts := strings.Split(s, " | ")
		s = parts[len(parts)-1]
		for i := len(parts) - 1; i >= 0; i-- {
			p := parts[i]
			if strings.HasPrefix(p, "+") || strings.HasPrefix(p, "ReadyForQuery") || strings.HasPrefix(p, "ParameterStatus") {
				continue
			}
			s = p
			break
		}
	}
	if i := strings.Index(s, ") "); i > 0 && i < 40 && strings.Contains(s[:i], "(") && !strings.Contains(s[:i], " ") {
		s = s[i+2:] // LDAP "searchResDone(2) success, 1 entry"
	}
	if i := strings.LastIndex(s, " ("); i > 0 && strings.HasSuffix(s, " ms)") {
		s = s[:i]
	}
	return s
}

// errorOf fills an exchange's error code, class and result from the error message.
func (m *pktModel) errorOf(x *pktExchange, msg *pktMessage) {
	for _, no := range msg.Frames {
		p := m.packet(no)
		if p == nil || m.frameMsg[no] != msg.ID {
			continue
		}
		switch {
		case p.ErrCode != 0:
			x.ErrCode = strconv.Itoa(p.ErrCode)
		case p.ErrState != "":
			x.ErrCode = p.ErrState
		}
		st := strings.TrimPrefix(strings.TrimPrefix(p.Status, "Error "), "Write error ")
		cls := st
		if i := strings.Index(cls, ":"); i > 0 {
			cls = cls[:i]
		}
		x.ErrClass = strings.TrimSpace(cls)
		switch {
		case p.Proto == "LDAP" && x.ErrCode != "":
			// "invalidCredentials (49)" → "49 invalidCredentials"
			name := strings.TrimSpace(strings.TrimSuffix(cls, "("+x.ErrCode+")"))
			x.ErrClass = name
			x.Result = x.ErrCode + " " + name
		case x.ErrCode != "" && !strings.HasPrefix(st, x.ErrCode):
			x.Result = x.ErrCode + " " + pktEllipsis(st, 120)
		default:
			x.Result = pktEllipsis(st, 120)
		}
		return
	}
}

// ldapNames reads the DN, the user and the filter of an LDAP request.
func (m *pktModel) ldapNames(x *pktExchange, req []*pktMessage) {
	if len(req) == 0 || req[0].Proto != "LDAP" {
		return
	}
	p := &m.in.D.Packets[req[0].first]
	l := req[0].Label
	if i := strings.Index(l, "\""); i >= 0 {
		if j := strings.Index(l[i+1:], "\""); j >= 0 {
			x.DN = l[i+1 : i+1+j]
		}
	}
	if strings.HasPrefix(p.Command, "search") && p.Query != "" && !strings.HasPrefix(p.Query, "--") {
		x.Name = p.Query
	}
	x.User = ""
	for _, s := range []string{x.DN, x.Name} {
		if u := pktLDAPUser(s); u != "" {
			x.User = u
			break
		}
	}
	op := strings.TrimSuffix(p.Command, "Request")
	switch op {
	case "bind":
		x.Label = "LDAP bind " + x.DN
		if strings.Contains(l, "simple") {
			x.Label += " (simple)"
		}
	case "search":
		x.Label = "LDAP search " + x.DN + " " + x.Name
	case "unbind":
		x.Label = "LDAP unbind"
	}
}

// pktLDAPUser is the user an LDAP DN or filter names: uid=, cn= or sAMAccountName=,
// skipping the directory's own admin.
func pktLDAPUser(s string) string {
	ls := strings.ToLower(s)
	for _, k := range []string{"uid=", "samaccountname=", "memberuid=", "cn="} {
		i := strings.Index(ls, k)
		if i < 0 {
			continue
		}
		v := s[i+len(k):]
		if j := strings.IndexAny(v, ",)"); j >= 0 {
			v = v[:j]
		}
		if v != "" && !strings.EqualFold(v, "admin") && !strings.EqualFold(v, "manager") {
			return v
		}
	}
	return ""
}

// folded marks the exchanges folded by default: heartbeats, monitors, position
// updates, cluster-bus PING/PONG, Galera keepalives.
func (m *pktModel) folded(x *pktExchange, st *pktStream) {
	if st == nil {
		return
	}
	kinds := []string{st.RoleLabel}
	if len(x.Messages) > 0 {
		kinds = append(kinds, m.Messages[x.Messages[0]].Proto)
	}
	for _, k := range kinds {
		switch k {
		case "MongoDB/heartbeat", "MongoDB/monitor", "MongoDB/replpos":
			x.Folded = true
			return
		}
	}
	// MySQL's own background traffic: health checks on 9200, a proxy's monitor
	// (ProxySQL's user `monitor`, its Galera health query), pings, and the source's
	// heartbeats on a replica's dump connection.
	if st.Role == pktRoleMySQLCheck || (st.Role == pktRoleMySQL && strings.EqualFold(st.User, "monitor")) ||
		x.Command == "COM_PING" || strings.HasPrefix(x.Label, "Binlog: Heartbeat") {
		x.Folded = true
		return
	}
	if x.Command == "COM_QUERY" && len(x.Messages) > 0 {
		if q := m.in.D.Packets[m.Messages[x.Messages[0]].first].Query; strings.Contains(q, "WSREP_LOCAL_STATE") && strings.Contains(q, "pxc_maint_mode") {
			x.Folded = true
			return
		}
	}
	l := strings.ToLower(x.Label)
	if strings.Contains(st.RoleLabel, "bus") || strings.HasPrefix(st.RoleLabel, "Galera") || st.Role == pktRoleSentinel {
		for _, k := range []string{"ping", "pong", "heartbeat", "keepalive", "keep-alive"} {
			if strings.Contains(l, k) {
				x.Folded = true
			}
		}
	}
}

func pktMsgBytes(list []*pktMessage) int {
	n := 0
	for _, msg := range list {
		n += msg.Bytes
	}
	return n
}

func pktAfter(s, prefix string) string {
	if i := strings.Index(s, prefix); i >= 0 {
		return s[i+len(prefix):]
	}
	return ""
}

// streamTimes is a connection's span: first frame sent to last frame arrived.
func (m *pktModel) streamTimes(st *pktStream, x *pktExchange) (float64, float64) {
	s, e := x.Start, x.End
	for _, c := range x.Children {
		cx := m.Exchanges[c]
		if s == 0 || cx.Start < s {
			s = cx.Start
		}
		if cx.End > e {
			e = cx.End
		}
	}
	return s, e
}

// ---------------------------------------------------------------- UDP

// buildDatagrams pairs DNS queries with their responses, and any other decoded datagram
// protocol (Kerberos) by address pair.
func (m *pktModel) buildDatagrams(idxs []int) {
	d := m.in.D
	type pending struct {
		x    *pktDraft
		key  string
		t0   float64
		resp bool
		open map[string]int // qtype|name → queries waiting
	}
	var lookups []*pending
	byPair := map[string][]*pending{}
	var others []int
	for _, i := range idxs {
		p := &d.Packets[i]
		if p.Proto != "DNS" {
			others = append(others, i)
			continue
		}
		msg := pktMessage{ID: len(m.Messages), Exchange: -1, Stream: -1, From: p.Src, To: p.Dst, Proto: "DNS",
			Label: p.Info, Kind: "data", Frames: []int{p.No}, Sent: m.sentAt(p), Arrived: m.arrivedAt(p),
			Bytes: p.FrameLen, Issues: p.Issues, first: i}
		qt, name, isQuery := pktDNSQuestion(p.Info)
		msg.fromClient = isQuery
		m.Messages = append(m.Messages, msg)
		m.frameMsg[p.No] = msg.ID
		if isQuery {
			key := p.Src + "|" + p.Dst
			var into *pending
			if list := byPair[key]; len(list) > 0 {
				l := list[len(list)-1]
				if !l.resp && msg.Sent-l.t0 < 0.05 {
					into = l
				}
			}
			if into == nil {
				into = &pending{x: &pktDraft{kind: "lookup"}, key: key, t0: msg.Sent, open: map[string]int{}}
				byPair[key] = append(byPair[key], into)
				lookups = append(lookups, into)
			}
			into.x.msgs = append(into.x.msgs, msg.ID)
			into.open[qt+"|"+name]++
			continue
		}
		key := p.Dst + "|" + p.Src
		var into *pending
		for _, l := range byPair[key] {
			if l.open[qt+"|"+name] > 0 {
				into = l
				break
			}
		}
		if into == nil {
			// An answer whose question is not in the capture.
			into = &pending{x: &pktDraft{kind: "lookup"}, key: key, t0: msg.Sent, open: map[string]int{}}
			lookups = append(lookups, into)
		} else {
			into.open[qt+"|"+name]--
		}
		into.resp = true
		into.x.msgs = append(into.x.msgs, msg.ID)
	}
	for _, l := range lookups {
		m.materializeLookup(l.x)
	}

	// Other datagrams: the first of a pair asks, the next one back answers.
	open := map[string]*pktDraft{}
	for _, i := range others {
		p := &d.Packets[i]
		msg := pktMessage{ID: len(m.Messages), Exchange: -1, Stream: -1, From: p.Src, To: p.Dst, Proto: p.Proto,
			Label: p.Info, Kind: "data", Frames: []int{p.No}, Sent: m.sentAt(p), Arrived: m.arrivedAt(p),
			Bytes: p.FrameLen, Issues: p.Issues, Secrets: p.Secrets, first: i}
		back := p.Dst + "|" + p.Src
		if q := open[back]; q != nil && msg.Sent-m.Messages[q.msgs[0]].Sent < 5 {
			m.Messages = append(m.Messages, msg)
			m.frameMsg[p.No] = msg.ID
			q.msgs = append(q.msgs, msg.ID)
			delete(open, back)
			m.materializeDatagram(q)
			continue
		}
		msg.fromClient = true
		m.Messages = append(m.Messages, msg)
		m.frameMsg[p.No] = msg.ID
		dr := &pktDraft{kind: "datagram", msgs: []int{msg.ID}}
		if old := open[p.Src+"|"+p.Dst]; old != nil {
			m.materializeDatagram(old)
		}
		open[p.Src+"|"+p.Dst] = dr
	}
	keys := make([]string, 0, len(open))
	for k := range open {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		m.materializeDatagram(open[k])
	}
}

// pktDNSQuestion reads the question from a DNS info line: type, name, and whether it is
// the query.
func pktDNSQuestion(info string) (qtype, name string, query bool) {
	if r := pktAfter(info, "DNS query "); r != "" {
		f := strings.Fields(r)
		if len(f) >= 2 {
			return f[0], f[1], true
		}
		return "", "", true
	}
	r := pktAfter(info, "DNS response ")
	if x := pktAfter(r, " for "); strings.Contains(r, "no records for ") || strings.HasPrefix(r, "NXDOMAIN") || strings.Contains(r, " for ") {
		if y := pktAfter(r, "no records for "); y != "" {
			x = y
		}
		f := strings.Fields(x)
		if len(f) >= 2 {
			return f[0], f[1], false
		}
	}
	f := strings.Fields(r)
	if len(f) >= 2 {
		return f[0], f[1], false
	}
	return "", "", false
}

// pktDNSAnswerList is the answers after "→" in a DNS response's info.
func pktDNSAnswerList(info string) []string {
	r := pktAfter(info, "→ ")
	if r == "" {
		return nil
	}
	if i := strings.LastIndex(r, " ("); i > 0 {
		r = r[:i]
	}
	var out []string
	for _, a := range strings.Split(r, ",") {
		if a = strings.TrimSpace(a); a != "" {
			out = append(out, a)
		}
	}
	return out
}

func (m *pktModel) materializeLookup(dr *pktDraft) {
	x := &pktExchange{ID: len(m.Exchanges), Parent: -1, Kind: "lookup", Proto: "DNS", Stream: -1, Blocking: true}
	m.Exchanges = append(m.Exchanges, x)
	var types []string
	seenType := map[string]bool{}
	answered, failed, empty := false, "", 0
	for _, id := range dr.msgs {
		msg := &m.Messages[id]
		msg.Exchange = x.ID
		x.Messages = append(x.Messages, id)
		x.Frames = append(x.Frames, msg.Frames...)
		x.Issues = append(x.Issues, msg.Issues...)
		m.frameEx[msg.Frames[0]] = x.ID
		if x.Start == 0 || msg.Sent < x.Start {
			x.Start = msg.Sent
		}
		if msg.Arrived > x.End {
			x.End = msg.Arrived
		}
		qt, name, q := pktDNSQuestion(msg.Label)
		if q {
			if x.Client == "" {
				x.Client, x.Server = msg.From, msg.To
			}
			if !seenType[qt] {
				seenType[qt] = true
				types = append(types, qt)
			}
			x.Name = name
			continue
		}
		if x.Client == "" {
			x.Client, x.Server = msg.To, msg.From
		}
		if x.Name == "" {
			x.Name = name
		}
		p := &m.in.D.Packets[msg.first]
		switch {
		case p.Status == "Success":
			answered = true
			x.answers = append(x.answers, pktDNSAnswerList(msg.Label)...)
			if qt == "PTR" {
				if a := pktDNSAnswerList(msg.Label); len(a) > 0 {
					x.ptrName = a[0]
				}
			}
		case p.Status == "DNS no answer":
			if qt == "A" || qt == "PTR" || qt == "SRV" {
				empty++
			}
		case strings.HasPrefix(p.Status, "DNS "):
			failed = strings.TrimPrefix(p.Status, "DNS ")
		}
	}
	x.Issues = pktDedupe(x.Issues)
	x.qtype = strings.Join(types, ",")
	x.DurMS = (x.End - x.Start) * 1000
	x.Label = fmt.Sprintf("DNS %s %s", strings.Join(types, ", "), x.Name)
	if len(x.answers) > 0 {
		x.Label += " → " + strings.Join(x.answers, ", ")
	}
	nresp := 0
	for _, id := range dr.msgs {
		if !m.Messages[id].fromClient {
			nresp++
		}
	}
	switch {
	case nresp == 0:
		x.Outcome, x.Result = "noanswer", "no response"
		x.End, x.DurMS = x.Start, 0
	case failed != "":
		x.Outcome, x.ErrCode, x.ErrClass, x.Result = "error", failed, "DNS "+failed, failed
	case !answered && empty > 0:
		x.Outcome, x.ErrClass, x.Result = "error", "no record", "no "+x.qtype+" record"
	default:
		x.Outcome = "ok"
		x.Result = strings.Join(x.answers, ", ")
	}
}

func (m *pktModel) materializeDatagram(dr *pktDraft) {
	x := &pktExchange{ID: len(m.Exchanges), Parent: -1, Kind: "datagram", Stream: -1, Blocking: true}
	m.Exchanges = append(m.Exchanges, x)
	var req, resp []*pktMessage
	for _, id := range dr.msgs {
		msg := &m.Messages[id]
		msg.Exchange = x.ID
		x.Messages = append(x.Messages, id)
		x.Frames = append(x.Frames, msg.Frames...)
		x.Secrets = append(x.Secrets, msg.Secrets...)
		m.frameEx[msg.Frames[0]] = x.ID
		if msg.fromClient {
			req = append(req, msg)
		} else {
			resp = append(resp, msg)
		}
	}
	q := req[0]
	x.Client, x.Server, x.Proto, x.Label = q.From, q.To, q.Proto, q.Label
	x.Start, x.End = q.Sent, q.Arrived
	x.Command = m.in.D.Packets[q.first].Command
	if len(resp) == 0 {
		x.Outcome = "noanswer"
		return
	}
	x.End = resp[len(resp)-1].Arrived
	x.DurMS = (x.End - x.Start) * 1000
	x.Outcome = "ok"
	if m.msgError(resp[0]) {
		x.Outcome = "error"
		m.errorOf(x, resp[0])
	} else {
		x.Result = pktEllipsis(resp[0].Label, 120)
	}
}

// ---------------------------------------------------------------- loose frames

// attachLooseFrames gives every frame that is not part of a message (a bare ACK) to the
// innermost exchange on its connection that was open when it was sent.
func (m *pktModel) attachLooseFrames(byStream map[int][]int) {
	d := m.in.D
	perStream := map[int][]*pktExchange{}
	conn := map[int]*pktExchange{}
	for _, x := range m.Exchanges {
		if x.Stream < 0 {
			continue
		}
		if x.Kind == "connection" {
			if conn[x.Stream] == nil {
				conn[x.Stream] = x
			}
			continue
		}
		perStream[x.Stream] = append(perStream[x.Stream], x)
	}
	for s, idxs := range byStream {
		list := perStream[s]
		sort.Slice(list, func(i, j int) bool { return list[i].Start < list[j].Start })
		for _, i := range idxs {
			p := &d.Packets[i]
			if m.frameEx[p.No] >= 0 {
				continue
			}
			t := m.sentAt(p)
			var best *pktExchange
			k := sort.Search(len(list), func(k int) bool { return list[k].Start > t })
			for j := k - 1; j >= 0 && j >= k-8; j-- {
				x := list[j]
				if x.End >= t && (best == nil || x.Start > best.Start) {
					best = x
				}
			}
			if best == nil {
				best = conn[s]
			}
			if best == nil {
				continue
			}
			m.frameEx[p.No] = best.ID
			best.Frames = append(best.Frames, p.No)
		}
	}
}

func pktUniqueSorted(in []int) []int {
	if len(in) < 2 {
		return in
	}
	sort.Ints(in)
	out := in[:1]
	for _, v := range in[1:] {
		if v != out[len(out)-1] {
			out = append(out, v)
		}
	}
	return out
}

// tapsOf is every tap that saw any of the frames.
func (m *pktModel) tapsOf(frames []int) []string {
	set := map[string]bool{}
	for _, no := range frames {
		p := m.packet(no)
		if p == nil {
			continue
		}
		if p.Tap != "" {
			set[p.Tap] = true
		}
		for _, s := range p.Seen {
			set[s.Tap] = true
		}
	}
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for t := range set {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}
