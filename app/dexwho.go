package main

// Database Explorer — who answered: behind a proxy, or a set reached as one address, which server
// took the statement.
//
// What the route decides per connection (HAProxy, MySQL Router) is known from the session itself:
// the server it opened on is the one it stays on. ProxySQL and PgBouncer decide per statement or
// per transaction, so the server is asked again on the same connection, and unless a transaction
// holds the route the answer is marked as a guess: that question can be routed differently. The
// question is not asked where asking would change what the user sees next: right after BEGIN, where
// it would take the transaction's snapshot, and after SQL_CALC_FOUND_ROWS.

import (
	"context"
	"database/sql"
	"net"
	"strings"
	"sync"
	"time"
)

// dexWho is res.Extra["who"].
type dexWho struct {
	MemberID string `json:"memberId,omitempty"`
	Label    string `json:"label"` // the node's name on the canvas, or what the server calls itself
	Server   string `json:"server,omitempty"`
	Role     string `json:"role,omitempty"`
	Lag      string `json:"lag,omitempty"`
	Behind   bool   `json:"behind,omitempty"`
	Guess    bool   `json:"guess,omitempty"`
	How      string `json:"how"`
	// Hostgroup and Rule are ProxySQL's own account of where the statement went.
	Hostgroup string `json:"hostgroup,omitempty"`
	Rule      string `json:"rule,omitempty"`
}

type dexWhoState struct {
	member dexMember
	at     time.Time
}

// dexWhoCache keeps what mapping a server to a node and reading its role cost, for a short while.
var dexWhoCache = struct {
	sync.Mutex
	node map[string]dexTarget   // stack connection + server → node
	role map[string]dexWhoState // member id → role and lag
}{node: map[string]dexTarget{}, role: map[string]dexWhoState{}}

const (
	dexWhoRoleFor = 10 * time.Second
	dexWhoTime    = 2 * time.Second
)

// dexWhoAnswered names the server behind a finished submission. It never fails a statement: what is
// not known is left out.
func (a *App) dexWhoAnswered(ctx context.Context, s *dexSession, req dexQueryRequest, res *dexResult) {
	kind := s.Target.proxy()
	set := s.Target.Conn.Role == "router" && s.Engine == dexMongoDB
	ref, _ := dexParseID(s.Target.Conn.ID)
	if !dexThroughProxy(s.Target) && !set && ref.Shape != dexShapeReplSet && ref.Shape != dexShapeVKC || ctx.Err() != nil {
		return
	}
	if res.Error != nil && strings.HasPrefix(res.Error.Code, "DBX_") {
		return // it did not run, or the connection is gone
	}
	ctx, cancel := context.WithTimeout(ctx, dexWhoTime)
	defer cancel()
	s.mu.Lock()
	server, tx := s.server, s.tx.State
	s.mu.Unlock()
	w := dexWho{Server: server}
	switch {
	case set || ref.Shape == dexShapeReplSet || ref.Shape == dexShapeVKC:
		w = a.dexWhoDialled(s, set)
		for _, r := range res.Sets { // a redirect that was followed (dexvalkeyfollow.go)
			if at, ok := strings.CutPrefix(r.Message, "answered by "); ok && ref.Shape == dexShapeVKC {
				w = dexWho{Server: at, How: "The key's slot is on this node, so the command was sent on to it."}
			}
		}
	case s.Target.service():
		w.How = "The Kubernetes Service put this connection on one pod, where it stays for as long as it is open."
	case !s.Target.pooled():
		w.How = "The connection stays on one server for as long as it is open."
	default:
		stmt := dexWhoStatement(req)
		routed := make(chan *dexProxyRoute, 1)
		if kind == "proxysql" && stmt != "" {
			go func() {
				if r, ok := a.dexRouteOf(ctx, s, stmt); ok {
					routed <- &r
					return
				}
				routed <- nil
			}()
		} else {
			routed <- nil
		}
		at, ok := dexWhoAsk(ctx, s, req, res, tx)
		route := <-routed
		if !ok && route == nil {
			return
		}
		w.Server = at
		name := dexProxyNames[kind]
		if tx == "open" {
			w.How = "Asked on the same connection, inside the same transaction."
		} else {
			w.Guess = true
			w.How = "Asked with a second statement right after, which " + name + " may have sent to another server."
			if kind == "pgbouncer" {
				w.How += " In transaction pooling the server can change with every transaction."
			}
		}
		if route != nil {
			a.dexWhoRouted(ctx, s, &w, *route, tx == "open")
		}
	}
	if w.Server == "" && w.MemberID == "" {
		return
	}
	a.dexWhoNode(ctx, s, &w)
	if res.Extra == nil {
		res.Extra = map[string]any{}
	}
	res.Extra["who"] = w
}

// dexWhoStatement is the last statement of a submission that did work.
func dexWhoStatement(req dexQueryRequest) string {
	out := ""
	for _, st := range dexSplitSQL(req.SQL) {
		if !dexWhoIdle[st.Verb] {
			out = st.Text
		}
	}
	return out
}

// dexWhoIdle are the statements that do not say where the work is done.
var dexWhoIdle = map[string]bool{"BEGIN": true, "START": true, "SET": true, "COMMIT": true, "ROLLBACK": true, "SAVEPOINT": true}

// dexWhoRouted puts ProxySQL's own word beside the answer, and corrects it: a hostgroup with one
// server leaves nothing to guess, and a server outside the hostgroup did not take the statement.
func (a *App) dexWhoRouted(ctx context.Context, s *dexSession, w *dexWho, r dexProxyRoute, inTx bool) {
	w.Hostgroup, w.Rule = r.Hostgroup, r.Rule
	in := false
	for _, x := range r.Servers {
		h, p, _ := net.SplitHostPort(x)
		sh, sp, _ := net.SplitHostPort(w.Server)
		in = in || p == sp && dexSameHost(h, sh)
	}
	switch {
	case len(r.Servers) == 1 && !inTx:
		w.Server, w.Guess, w.How = r.Servers[0], false, "It is the only server online in that hostgroup."
	case !in && len(r.Servers) > 0 && w.Guess:
		w.Label, w.Server = "a server of hostgroup "+r.Hostgroup, strings.Join(r.Servers, ", ")
		w.How = "Which of them is not known."
	}
	w.How = r.words(inTx) + " " + w.How
}

// dexWhoDialled is a set reached by dialling one of its nodes: that node answered.
func (a *App) dexWhoDialled(s *dexSession, mongos bool) dexWho {
	id := dexRef{StackID: s.Target.Conn.StackID, Shape: dexShapeNode, Target: s.Target.DialNodeID}.String()
	w := dexWho{MemberID: id, Server: s.Target.Conn.Host, How: "The Explorer reads this set through one of its nodes, not through the driver's own choice of member."}
	if m, ok := s.ad.(*dexMongoAdapter); ok && m.served != nil {
		pref := m.client.Database("admin").ReadPreference().Mode().String()
		if at := m.served.Load(); at != nil {
			w.Server = *at
			w.How = "The server the driver reports for the operation. "
		} else {
			w.How = ""
		}
		if mongos {
			w.How += "It is a router: with the read preference in force, " + pref + ", it reads from that member of each shard. Which shards did the work is in the plan (Explain)."
		} else {
			w.How += "The Explorer connects to this one node, so it answers whatever the read preference is (" + pref + ")."
		}
	} else if s.Engine == dexValkey {
		w.How = "The node this tab is connected to."
		if s.Target.Conn.Kind == dexSentinelKind {
			w.How = "The primary Sentinel named when this tab connected."
		}
	}
	return w
}

// dexWhoAsk asks the session's own connection where it is.
func dexWhoAsk(ctx context.Context, s *dexSession, req dexQueryRequest, res *dexResult, tx string) (string, bool) {
	c := s.sqlConn()
	if c == nil || tx == "failed" || strings.Contains(strings.ToUpper(req.SQL), "SQL_CALC_FOUND_ROWS") {
		return "", false
	}
	q := dexServerMySQL
	if s.Engine == dexPostgres {
		q = dexServerPG
	}
	writes, worked := false, false
	for _, st := range dexSplitFor(s.Engine, req.SQL) {
		if dexWhoIdle[st.Verb] {
			continue
		}
		worked = true
		up := strings.ToUpper(st.Text)
		writes = writes || st.Verb != "SELECT" && st.Verb != "WITH" || strings.Contains(up, "FOR UPDATE")
	}
	if !worked {
		return "", false
	}
	if s.Target.proxy() == "proxysql" && writes && tx != "open" {
		// ProxySQL's usual rules send a plain SELECT to a reader and this one to the writer, which is
		// where the statement went.
		q += " FOR UPDATE"
	}
	var at sql.NullString
	if err := c.QueryRowContext(ctx, q+" /* "+dexOwnTag+" */").Scan(&at); err != nil || at.String == "" {
		return "", false
	}
	return at.String, true
}

// dexWhoNode finds the node a server is, and its role and lag as that node says itself.
func (a *App) dexWhoNode(ctx context.Context, s *dexSession, w *dexWho) {
	if w.Label != "" {
		return // several servers
	}
	w.Label = w.Server
	key := s.Target.Conn.ID + " " + w.Server
	dexWhoCache.Lock()
	t, ok := dexWhoCache.node[key]
	dexWhoCache.Unlock()
	if !ok {
		if w.MemberID != "" {
			m, err := a.dexResolve(ctx, w.MemberID)
			t, ok = m, err == nil
		} else {
			t, ok = a.dexMemberByServer(ctx, s.Target, w.Server)
			if host, _, err := net.SplitHostPort(w.Server); !ok && err == nil && s.Engine == dexValkey {
				// A Valkey cluster can be set to redirect by host name.
				for _, m := range a.dexClusterOf(ctx, s.Target).Members {
					if dexSameHost(m.Host, host) {
						m, err := a.dexResolve(ctx, m.ID)
						t, ok = m, err == nil
					}
				}
			}
		}
		if !ok {
			return
		}
		dexWhoCache.Lock()
		if len(dexWhoCache.node) > 500 {
			clear(dexWhoCache.node)
		}
		dexWhoCache.node[key] = t
		dexWhoCache.Unlock()
	}
	w.MemberID, w.Label = t.Conn.ID, t.Conn.Label
	m, ok := a.dexWhoRole(ctx, t)
	if ok {
		w.Role, w.Lag, w.Behind = m.Role, m.Lag, m.Behind
	}
}

// dexWhoRole is a member's role and lag. The lag of a PostgreSQL or Valkey replica is a distance
// from its primary, so the whole cluster is read; it is done once for a while, not per statement.
func (a *App) dexWhoRole(ctx context.Context, t dexTarget) (dexMember, bool) {
	dexWhoCache.Lock()
	r, ok := dexWhoCache.role[t.Conn.ID]
	dexWhoCache.Unlock()
	if ok && time.Since(r.at) < dexWhoRoleFor {
		return r.member, r.member.Error == nil && r.member.Role != ""
	}
	c := a.dexClusterOf(ctx, t)
	if len(c.Members) == 0 {
		return dexMember{}, false
	}
	c = a.dexClusterState(ctx, c)["cluster"].(dexCluster)
	dexWhoCache.Lock()
	defer dexWhoCache.Unlock()
	if len(dexWhoCache.role) > 500 {
		clear(dexWhoCache.role)
	}
	var out dexMember
	for _, m := range c.Members {
		dexWhoCache.role[m.ID] = dexWhoState{m, time.Now()}
		if m.ID == t.Conn.ID {
			out = m
		}
	}
	return out, out.Error == nil && out.Role != ""
}

// dexSameHost compares host names that may or may not carry the domain.
func dexSameHost(a, b string) bool {
	if net.ParseIP(a) != nil || net.ParseIP(b) != nil {
		return a == b
	}
	x, _, _ := strings.Cut(a, ".")
	y, _, _ := strings.Cut(b, ".")
	return x != "" && strings.EqualFold(x, y)
}
