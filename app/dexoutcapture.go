package main

// Database Explorer — "Capture this statement": the session's traffic at the proxy and the servers
// on its path, with the statement run once while they record.
//
// It is the Packet Inspector's own capture (pktStart) and its own path (pktProposePath); what is
// added is what only the Explorer knows: which server the session is on, and the port its connection
// comes from, which narrows every tap to this one session where a connection is one connection.
//
// The page runs the statement itself, between start and end, on the session as any other run: its
// result, its wait and its place in the history are the usual ones. The client end has no tap: the
// client is DBCanvas, which is not a node of the stack.

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	dexOutCaptureDefault = 45 // seconds
	dexOutCaptureMax     = 600
	dexOutCaptureSettle  = 2 * time.Second // tcpdump hands on what it caught once a second
)

type dexOutPlan struct {
	Taps []pktPathTap `json:"taps"`
	// One: every tap records this session's connection only. Else others on the same port are there too.
	One bool `json:"one"`
	// Encrypted: the statement's text cannot be read in the capture. nil when that is not known.
	Encrypted *bool `json:"encrypted,omitempty"`
	// CanPlain: the session can be replaced by one without encryption. Loses is what that would drop.
	CanPlain bool     `json:"canPlain,omitempty"`
	Loses    string   `json:"loses,omitempty"`
	Notes    []string `json:"notes,omitempty"`

	port int // the port the client dials, for the decoder
}

// dexOutPort is the port of an address as a server writes it, 0 when it has none.
func dexOutPort(addr string) int {
	i := strings.LastIndexByte(addr, ':')
	n, _ := strconv.Atoi(addr[i+1:])
	if i < 0 || n < 1 || n > 65535 {
		return 0
	}
	return n
}

// dexOutSeen asks the server, over the session's second connection, which port it sees the session
// come from and whether that connection is encrypted.
func dexOutSeen(ctx context.Context, ad dexAdapter, id string) (port int, encrypted *bool) {
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return 0, nil
	}
	yes := func(b bool) *bool { return &b }
	switch x := ad.(type) {
	case *dexMySQLAdapter:
		var host, kind sql.NullString
		_ = x.db.QueryRowContext(ctx, "SELECT HOST FROM information_schema.PROCESSLIST WHERE ID = "+id).Scan(&host)
		// Not in MariaDB, nor without performance_schema.
		if x.db.QueryRowContext(ctx, "SELECT CONNECTION_TYPE FROM performance_schema.threads WHERE PROCESSLIST_ID = "+id).Scan(&kind) == nil && kind.String != "" {
			encrypted = yes(strings.Contains(kind.String, "SSL"))
		}
		return dexOutPort(host.String), encrypted
	case *dexPGAdapter:
		set, derr := x.t.exec(ctx, x.defaultDB, "SELECT a.client_port, s.ssl FROM pg_stat_activity a LEFT JOIN pg_stat_ssl s USING (pid) WHERE a.pid = "+id+" /* "+dexOwnTag+" */", 1)
		if derr != nil || len(set.Rows) == 0 {
			return 0, nil
		}
		if v := dexStr(set.Rows[0][1]); v != "" {
			encrypted = yes(v == "true" || v == "t")
		}
		return dexOutPort(":" + dexStr(set.Rows[0][0])), encrypted
	case *dexValkeyAdapter:
		c, derr := x.conn(ctx, 0)
		if derr != nil {
			return 0, nil
		}
		defer c.Close()
		v, err := c.do(ctx, "CLIENT", "LIST")
		if err != nil {
			return 0, nil
		}
		for _, m := range dexValkeyClients(v.text()) {
			if m["id"] == id {
				return dexOutPort(m["addr"]), nil
			}
		}
	}
	return 0, nil
}

// dexOutTaps is the path of a target's traffic, client end left out. pinned is the one server the
// connection is on, "" when a proxy may use any, and for an All-in-One node its port; port is where that server sees it come from.
func dexOutTaps(t dexTarget, doc designDoc, pinned string, port int, addr map[string]string) ([]pktPathTap, []string, error) {
	sees := func(srv int) string { return "port " + strconv.Itoa(srv) }
	one := func(srv int) string {
		if port > 0 {
			return fmt.Sprintf("port %d and port %d", srv, port)
		}
		return sees(srv)
	}
	if ref, err := dexParseID(t.Conn.ID); err == nil && ref.Shape == dexShapeAIO {
		// pktProposePath has no All-in-One nodes: an instance is one tap, on its own port. A proxy's
		// traffic with the servers behind it stays inside the node, on loopback.
		if t.proxy() != "" {
			filter := sees(t.Port)
			if p, err := strconv.Atoi(pinned); err == nil {
				filter = pktOrBPF(filter, one(p))
			}
			return []pktPathTap{{StackID: t.Stack.ID, NodeID: proxyTargetID(t.Conn.ID), Label: t.Conn.Label, Role: pktPathProxy, Engine: t.Conn.Engine,
				Port: t.Port, Filter: filter, Iface: "any", Running: true, Why: "the proxy: what the client sent it, and what it sent on inside the node"}}, nil, nil
		}
		return []pktPathTap{{StackID: t.Stack.ID, NodeID: aioJoinTarget(t.DialNodeID, ref.Extra), Label: t.Conn.Label, Role: pktPathServer, Engine: t.Conn.Engine,
			Port: t.Port, Filter: one(t.Port), Running: true, Why: "the server: what it received and what it answered"}}, nil, nil
	}
	proxied, router := dexThroughProxy(t), t.proxy() == "router"
	include := []string{"config", "shards"} // what a mongos asks; a server's proxies are not on this path
	plan, err := pktProposePath(t.Stack.ID, doc, "", t.DialNodeID, include, addr)
	if err != nil {
		return nil, nil, err
	}
	var taps []pktPathTap
	var notes []string
	for _, p := range plan.Taps {
		switch {
		case !p.Running:
			continue
		case p.Role == pktPathServer && !proxied:
			own := one(p.Port)
			for _, o := range plan.Taps { // what a mongos asks of the others goes on connections of its own
				if o.Role == pktPathConfig || o.Role == pktPathShard {
					own = pktOrBPF(own, pktHostPorts(o.Address, o.Port))
				}
			}
			p.Filter = own
		case p.Role == pktPathProxy:
			back := ""
			for _, o := range plan.Taps {
				if o.Role == pktPathServer {
					if pinned != "" && o.NodeID != pinned {
						continue
					}
					back = pktOrBPF(back, pktHostPorts(o.Address, o.Port))
				}
			}
			if pinned != "" && port > 0 {
				back += " and port " + strconv.Itoa(port)
			}
			p.Port, p.Filter = t.Port, pktOrBPF(sees(t.Port), back)
		case p.Role == pktPathServer && !router:
			if pinned != "" && p.NodeID != pinned {
				continue
			}
			if pinned != "" {
				p.Filter = one(p.Port)
			}
		}
		taps = append(taps, p)
	}
	// MySQL Router runs on a member, which the design draws as a database and not as a proxy.
	if router {
		for i := range taps {
			if taps[i].Role == pktPathServer {
				taps[i].Role, taps[i].Port, taps[i].Filter = pktPathProxy, t.Port, pktOrBPF(sees(t.Port), one(3306))
				taps[i].Why = "runs MySQL Router: what the client sent it, and what it sent on"
				if pinned == t.DialNodeID {
					taps[i].Iface = "any" // Router reaches the server beside it over loopback
				}
			}
		}
		for _, n := range doc.Nodes {
			if n.ID == pinned && n.ID != t.DialNodeID {
				taps = append(taps, pktPathTap{StackID: t.Stack.ID, NodeID: n.ID, Label: n.Label, Type: n.Type, Role: pktPathServer, Engine: t.Conn.Engine,
					Port: 3306, Filter: one(3306), Address: addr[n.ID], Running: true, Why: "the server Router chose for this connection"})
			}
		}
	}
	if len(plan.Left) > 0 {
		notes = append(notes, fmt.Sprintf("A capture has at most %d places. Left out: %s.", pktMaxTaps, pktTapLabels(plan.Left)))
	}
	if len(taps) == 0 {
		return nil, nil, fmt.Errorf("no running node of this stack is on the path")
	}
	return taps, notes, nil
}

func (a *App) dexOutCapturePlan(ctx context.Context, s *dexSession) (dexOutPlan, error) {
	var p dexOutPlan
	t := s.Target
	switch {
	case t.K8s != nil:
		return p, fmt.Errorf("this database runs inside Kubernetes. Packets are recorded on a stack's own nodes, and a pod is not one")
	case t.Conn.Transport == "exec":
		return p, fmt.Errorf("this database is reached by running its client inside the container, so nothing crosses the network")
	}
	s.mu.Lock()
	id, server, tx, changes := s.serverID, s.server, s.tx.State, append([]dexSessChange{}, s.changes...)
	s.mu.Unlock()
	pooled := t.pooled()
	pinned, seen := "", 0
	ref, _ := dexParseID(t.Conn.ID)
	if !pooled {
		if side, err := a.dexSessionSide(ctx, s); err == nil {
			seen, p.Encrypted = dexOutSeen(ctx, side, id)
		}
		if dexThroughProxy(t) {
			if m, ok := a.dexMemberByServer(ctx, t, server); ok {
				if pinned = m.DialNodeID; ref.Shape == dexShapeAIO {
					pinned = strconv.Itoa(m.Port) // the node is the proxy's own
				}
			}
		}
	}
	if t.NoTLS {
		no := false
		p.Encrypted = &no
	}
	addr := map[string]string{}
	for ip, h := range a.pktStackHosts(ctx, []int64{t.Stack.ID}) {
		addr[h.NodeID] = ip
	}
	taps, notes, err := dexOutTaps(t, buildDoc(t.Stack), pinned, seen, addr)
	if err != nil {
		return p, err
	}
	p.Taps, p.Notes, p.port = taps, notes, t.Port
	p.One = seen > 0 && !dexThroughProxy(t)
	if t.Conn.Engine == dexMongoDB {
		p.Notes = append(p.Notes, "The MongoDB driver keeps several connections, so the filter is the server's port.")
	}
	if !t.NoTLS && (t.Conn.Engine == dexMySQL || t.Conn.Engine == dexPostgres) && (p.Encrypted == nil || *p.Encrypted) {
		p.CanPlain, p.Loses = true, dexOutLoses(tx, changes)
	}
	return p, nil
}

// dexOutLoses says what of a session cannot be made again in the one that replaces it. Its settings can.
func dexOutLoses(tx string, changes []dexSessChange) string {
	var out []string
	if tx != "none" && tx != "" {
		out = append(out, "its open transaction, which is rolled back")
	}
	n := map[string]int{}
	for _, c := range changes {
		n[c.Kind]++
	}
	for _, k := range []struct{ kind, one, many string }{{"temp", "a temporary table", "%d temporary tables"}, {"var", "a user variable", "%d user variables"}, {"prepare", "a prepared statement", "%d prepared statements"}} {
		if n[k.kind] == 1 {
			out = append(out, k.one)
		} else if n[k.kind] > 1 {
			out = append(out, fmt.Sprintf(k.many, n[k.kind]))
		}
	}
	return strings.Join(out, ", ")
}

// dexOutPlainSession replaces a session with one that does not encrypt, with its settings made again.
func (a *App) dexOutPlainSession(ctx context.Context, s *dexSession) (*dexSession, error) {
	s.mu.Lock()
	running, unlocked, runAs, changes := s.running, s.unlocked, s.runAs, append([]dexSessChange{}, s.changes...)
	s.mu.Unlock()
	if running {
		return nil, fmt.Errorf("the session is still running a statement: end it first")
	}
	t := s.Target
	t.NoTLS = true
	n, err := a.dexSessionOpen(ctx, t, s.DB, unlocked)
	if err != nil {
		return nil, fmt.Errorf("no connection without encryption: %v", err)
	}
	n.setRunAs(runAs)
	for _, c := range changes {
		if c.Kind == "set" || c.Kind == "use" {
			a.dexSessionQuery(ctx, n, dexQueryRequest{SQL: c.Setup, Limit: 1})
		}
	}
	s.end("a connection without encryption took its place, for a capture")
	return n, nil
}

func (a *App) handleDexOutCapturePlan(w http.ResponseWriter, r *http.Request) {
	s, ok := a.dexSessionFor(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	p, err := a.dexOutCapturePlan(ctx, s)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"why": capitalize(err.Error()) + "."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"plan": p})
}

func (a *App) handleDexOutCaptureStart(w http.ResponseWriter, r *http.Request) {
	s, ok := a.dexSessionFor(w, r)
	if !ok {
		return
	}
	var in struct {
		Seconds   int    `json:"seconds"`
		Statement string `json:"statement"`
		Plain     bool   `json:"plain"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	// The first capture on a node installs tcpdump there.
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	out := map[string]any{}
	if in.Plain && !s.Target.NoTLS {
		n, err := a.dexOutPlainSession(ctx, s)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"why": capitalize(err.Error()) + "."})
			return
		}
		s = n
		out["session"] = s.info()
	}
	p, err := a.dexOutCapturePlan(ctx, s)
	var c *pktCapture
	if err == nil {
		body := pktStartBody{Seconds: pktClamp(in.Seconds, 5, dexOutCaptureMax, dexOutCaptureDefault), SkipFailed: true}
		for _, tap := range p.Taps {
			body.Taps = append(body.Taps, pktTapSpec{StackID: tap.StackID, NodeID: tap.NodeID, PathFilter: tap.Filter, Role: tap.Role, Iface: tap.Iface})
		}
		c, _, err = a.pktStart(ctx, body)
	}
	if err != nil {
		out["why"] = "The capture did not start: " + err.Error()
		writeJSON(w, http.StatusOK, out)
		return
	}
	dexOutMark(c, s, p, in.Statement)
	out["captureId"], out["plan"] = c.ID, p
	var skipped []string
	for _, t := range c.public().Taps {
		if t.State == "skipped" {
			skipped = append(skipped, t.Label+" was not recorded: "+t.Error)
		}
	}
	out["skipped"] = skipped
	writeJSON(w, http.StatusOK, out)
}

// dexOutMark records on a capture the statement it was made for, and tells the decoder which protocol
// is on the port the client dials: a proxy's port is not among the ones it knows.
func dexOutMark(c *pktCapture, s *dexSession, p dexOutPlan, stmt string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	role := map[string]string{dexMySQL: pktRoleMySQL, dexPostgres: pktRolePostgres, dexMongoDB: pktRoleMongo, dexValkey: pktRoleValkey}[s.Engine]
	for _, t := range c.Taps {
		if p.port > 0 && role != "" && t.Ports != nil {
			t.Ports[p.port] = role
		}
	}
	c.Action = &pktActionResult{Kind: pktActStatement, Node: "Database Explorer", Target: s.Target.Conn.Label, Engine: s.Engine, User: s.Target.User,
		TLS: p.Encrypted != nil && *p.Encrypted, Statement: dexCut(dexMaskText(s.Engine, stmt), 4000), State: "running", StartedAt: float64(time.Now().UnixNano()) / 1e9}
}

func (a *App) handleDexOutCaptureEnd(w http.ResponseWriter, r *http.Request) {
	s, ok := a.dexSessionFor(w, r)
	if !ok {
		return
	}
	var in struct {
		CaptureID string `json:"captureId"`
		Error     string `json:"error"` // what the statement ended with, "" when it did not fail
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	c := pktGet(in.CaptureID)
	if c == nil {
		writeErr(w, http.StatusNotFound, "that capture is not here any more")
		return
	}
	since := 0.0
	stmt := ""
	c.pktSetAction(func(x *pktActionResult) {
		since, stmt = x.StartedAt, x.Statement
		x.State, x.EndedAt = "done", float64(time.Now().UnixNano())/1e9
		if in.Error != "" {
			x.State, x.Error, x.Exit = "failed", dexCut(dexMaskText(s.Engine, in.Error), 1000), 1
		}
	})
	time.Sleep(dexOutCaptureSettle)
	c.mu.Lock()
	stop := c.cancel
	c.mu.Unlock()
	if stop != nil {
		stop()
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	state := ""
	for {
		c.mu.Lock()
		state = c.State
		why := c.Error
		c.mu.Unlock()
		if state == "error" {
			writeJSON(w, http.StatusOK, map[string]any{"captureId": c.ID, "why": "The capture could not be read: " + why})
			return
		}
		if state == "ready" {
			break
		}
		select {
		case <-ctx.Done():
			writeJSON(w, http.StatusOK, map[string]any{"captureId": c.ID, "note": "The capture is still being read."})
			return
		case <-time.After(300 * time.Millisecond):
		}
	}
	d := c.snapshot()
	if d == nil {
		writeJSON(w, http.StatusOK, map[string]any{"captureId": c.ID, "note": "The capture holds no traffic."})
		return
	}
	chain, frame, note := dexOutFind(pktViewOf(c, d).model, d, s.Engine, s.tag(), stmt, since)
	writeJSON(w, http.StatusOK, map[string]any{"captureId": c.ID, "chain": chain, "frame": frame, "note": note})
}

// dexOutSays tells the packet that sends stmt, for the engines whose statements carry no tag; nil
// for the others.
func dexOutSays(engine, stmt string) func(p pktPacket) bool {
	switch engine {
	case dexValkey:
		args, err := dexSplitCommand(strings.SplitN(strings.TrimSpace(stmt), "\n", 2)[0])
		if err != nil || len(args) == 0 {
			return nil
		}
		name := strings.ToUpper(args[0])
		return func(p pktPacket) bool {
			q, key, has := strings.Cut(p.Query, " ")
			return strings.EqualFold(q, name) && (!has || len(args) < 2 || strings.EqualFold(key, args[1]) || strings.HasSuffix(key, "…"))
		}
	case dexMongoDB:
		return func(p pktPacket) bool {
			_, coll, ok := strings.Cut(p.Query, ".")
			return ok && p.Command != "" && p.Command != "getMore" && coll != "" && coll != "$cmd" && strings.Contains(stmt, coll)
		}
	}
	return nil
}

// dexOutFind is the exchange of the session's statement in a decoded capture: the one that carries
// the session's tag, or, when nothing could be read, the longest one since the statement was sent.
// chain is -1 when there is none.
func dexOutFind(m *pktModel, d *pktDecoded, engine, tag, stmt string, since float64) (chain, frame int, note string) {
	in := func(no int) int {
		for i := range m.Exchanges {
			for _, f := range m.Exchanges[i].Frames {
				if f == no && m.Exchanges[i].Kind != "connection" {
					return m.Exchanges[i].Chain
				}
			}
		}
		return -1
	}
	for _, p := range d.Packets {
		if strings.Contains(p.Query, tag) {
			return in(p.No), p.No, ""
		}
	}
	// A Valkey command and a MongoDB operation carry no comment: they are known by what they say.
	if is := dexOutSays(engine, stmt); is != nil {
		for _, p := range d.Packets {
			if is(p) {
				if ch := in(p.No); ch >= 0 {
					return ch, p.No, ""
				}
			}
		}
	}
	best := -1
	for i, x := range m.Exchanges {
		if x.Kind != "command" || x.Start < since-1 {
			continue
		}
		if best < 0 || x.DurMS > m.Exchanges[best].DurMS {
			best = i
		}
	}
	if best >= 0 {
		x := m.Exchanges[best]
		if len(x.Frames) > 0 {
			frame = x.Frames[0]
		}
		return x.Chain, frame, "The statement's text was not found in the capture. This is the longest exchange recorded."
	}
	if len(d.Packets) == 0 {
		return -1, 0, "Nothing was recorded. The connection may not pass the places that were tapped."
	}
	return -1, 0, "The statement was not found: an encrypted connection shows its size and timing only."
}
