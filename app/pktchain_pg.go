package main

// pktchain_pg.go — link rules for PostgreSQL and what stands in front of it and behind
// it, as the PostgreSQL lab of 2026-12-19 measured them
// (dbcanvas-notes/packets-lab-2026-12-19/postgresql, FINDINGS.md, implementation note 4):
//
//	named: LDAP filter       a PostgreSQL ldap login and the LDAP connection the server
//	                         opened for it: the search filter's value is the startup
//	                         message's user, inside the login's window. The login is
//	                         then given the directory's verdict.
//	named: Kerberos ticket   a KDC's TGS-REP and the GSS AP-REQ that presents the same
//	                         ticket: the ticket's cipher bytes are identical (pktkrb.go
//	                         krbTicketTag), and the TGS-REP is where the user is in clear.
//	named: relay             HAProxy (mode tcp): the back connection carries the client's
//	                         startup message byte for byte and the same BackendKeyData.
//	named: PgBouncer …       a pooler's server-side statement and the client statement
//	                         it runs for: same text (prepared names mapped P_0 →
//	                         PGBOUNCER_n), preceded by SET application_name='<client's>',
//	                         and the auth_query whose parameter is the login's user.
//	named: LSN               a synchronous commit and the WAL it shipped: XLogData walEnd
//	                         inside the commit's wait, and the standby flush report
//	                         (flush ≥ walEnd) that released it. The synchronous standby
//	                         is the one Patroni's /sync key or synchronous_standby_names
//	                         names when the capture shows it, else the one whose reports
//	                         released the commits; the primary's tap alone is enough.
//	TLS back leg: linked     PgBouncer's server connection in TLS (server_tls_sslmode
//	by order (weak)          prefer, the default): the statement is invisible, so a back
//	                         exchange goes under the client request PgBouncer was
//	                         answering when it sent it, the earliest when several were
//	                         waiting. Never strong: only timing and order tie them.
//
// Each rule only takes exchanges no earlier rule has linked, and runs before the generic
// window rule, which still places whatever these do not name.

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

func init() {
	pktAddLinkRule(pktLinkRule{Name: "named: LDAP filter", Strength: "strong", Apply: pktRulePGLDAP})
	pktAddLinkRule(pktLinkRule{Name: "named: Kerberos ticket", Strength: "strong", Apply: pktRulePGKerberos})
	pktAddLinkRule(pktLinkRule{Name: "named: relay", Strength: "strong", Apply: pktRulePGRelay})
	pktAddLinkRule(pktLinkRule{Name: "named: PgBouncer statement", Strength: "strong", Apply: pktRulePGBouncer})
	pktAddLinkRule(pktLinkRule{Name: "named: LSN", Strength: "strong", Apply: pktRulePGSyncCommit})
	pktAddLinkRule(pktLinkRule{Name: "TLS back leg: linked by order", Strength: "weak", Apply: pktRulePGBouncerTLSBack})
}

// ---------------------------------------------------------------- helpers

// pgExPackets is an exchange's own frames, in order.
func (m *pktModel) pgExPackets(x *pktExchange) []*pktPacket {
	var out []*pktPacket
	for _, no := range x.Frames {
		if p := m.packet(no); p != nil {
			out = append(out, p)
		}
	}
	return out
}

// pgExSQL is the statement text an exchange's client sent: a Query's text, a Parse's,
// or a Bind's when its statement is known.
func (m *pktModel) pgExSQL(x *pktExchange) string {
	for _, p := range m.pgExPackets(x) {
		if p.Dir == "c2s" && p.Query != "" && p.Proto == "PostgreSQL" {
			return strings.TrimSpace(p.Query)
		}
	}
	return ""
}

// pgFirstCommand is the protocol command of an exchange's first client frame.
func (m *pktModel) pgFirstCommand(x *pktExchange) string {
	for _, p := range m.pgExPackets(x) {
		if p.Dir == "c2s" && p.PayloadLen > 0 {
			if i := strings.IndexAny(p.Info, " :"); i > 0 && !strings.HasPrefix(p.Info, "[") {
				return p.Info[:i]
			}
		}
	}
	return ""
}

// pgExInfo reports whether any frame of x (or, with deep, of its subtree) has s in its
// Info, and returns the first such frame.
func (m *pktModel) pgExFind(x *pktExchange, s string, deep bool) *pktPacket {
	ids := []int{x.ID}
	if deep {
		ids = m.subtree(x.ID)
	}
	for _, id := range ids {
		for _, p := range m.pgExPackets(m.Exchanges[id]) {
			if strings.Contains(p.Info, s) {
				return p
			}
		}
	}
	return nil
}

// pgConnOf is the connection exchange x belongs to (x itself for a connection).
func (m *pktModel) pgConnOf(x *pktExchange) *pktExchange {
	for y := x; ; {
		if y.Kind == "connection" {
			return y
		}
		if y.Parent < 0 {
			return nil
		}
		p := m.Exchanges[y.Parent]
		if p.Stream != x.Stream {
			return nil
		}
		y = p
	}
}

// pgOwnConn is the connection exchange of x's own stream, wherever x is linked now.
func (m *pktModel) pgOwnConn(x *pktExchange) *pktExchange {
	for _, c := range m.Exchanges {
		if c.Kind == "connection" && c.Stream == x.Stream {
			return c
		}
	}
	return nil
}

// pgKV pulls "key=value" (value up to a space or '|') out of a line.
func pgKV(s, key string) string {
	i := strings.Index(s, key+"=")
	if i < 0 {
		return ""
	}
	v := s[i+len(key)+1:]
	if j := strings.IndexAny(v, " |"); j >= 0 {
		v = v[:j]
	}
	return v
}

// pgStreamStartup is, per stream, the StartupMessage line and the BackendKeyData line.
func (m *pktModel) pgStreamStartup() (startup, key map[int]string) {
	startup, key = map[int]string{}, map[int]string{}
	for i := range m.in.D.Packets {
		p := &m.in.D.Packets[i]
		if p.Stream < 0 || p.Proto != "PostgreSQL" {
			continue
		}
		for _, part := range strings.Split(p.Info, " | ") {
			switch {
			case strings.HasPrefix(part, "StartupMessage") && startup[p.Stream] == "":
				startup[p.Stream] = part
			case strings.HasPrefix(part, "BackendKeyData") && key[p.Stream] == "":
				key[p.Stream] = part
			}
		}
	}
	return startup, key
}

// ---------------------------------------------------------------- LDAP

// pktRulePGLDAP: PostgreSQL's ldap method opens one LDAP connection per login, between
// the client's password and the server's answer; the search filter (search+bind mode)
// or the bind DN (simple bind mode) names the startup message's user.
func pktRulePGLDAP(m *pktModel) {
	var logins []*pktExchange
	for _, x := range m.Exchanges {
		if x.Kind == "auth" && x.Proto == "PostgreSQL" && x.User != "" {
			logins = append(logins, x)
		}
	}
	if len(logins) == 0 {
		return
	}
	for _, c := range m.Exchanges {
		if c.Kind != "connection" || c.Proto != "LDAP" || c.Link != nil || c.Parent >= 0 {
			continue
		}
		names := map[string]bool{}
		for _, id := range m.subtree(c.ID) {
			x := m.Exchanges[id]
			if x.Kind != "command" || x.Proto != "LDAP" {
				continue
			}
			if v := ldapFilterValue(x.Name); v != "" {
				names[strings.ToLower(v)] = true
			}
		}
		if len(names) == 0 {
			continue
		}
		var hit []*pktExchange
		for _, a := range logins {
			if m.host(a.Server) != m.host(c.Client) || !names[strings.ToLower(a.User)] {
				continue
			}
			if c.Start < a.Start || c.Start > a.End {
				continue
			}
			hit = append(hit, a)
		}
		if len(hit) == 0 {
			continue
		}
		a := hit[len(hit)-1]
		l := pktLink{Rule: "named: LDAP filter", Strength: "strong",
			Why: fmt.Sprintf("%s opened this LDAP connection while answering “%s”, and its search names %s, the user of that login", m.name(c.Client), a.Label, a.User)}
		if len(hit) > 1 {
			for _, h := range hit {
				l.Candidates = append(l.Candidates, h.ID)
			}
		}
		ldapIDs := m.subtree(c.ID)
		if c.End <= a.End+0.005 {
			m.link(c.ID, a.ID, l)
		} else {
			// The connection outlives the login (its FIN after the ErrorResponse): place
			// its exchanges that ran inside the login.
			for _, id := range append([]int(nil), c.Children...) {
				if x := m.Exchanges[id]; x.Start >= a.Start && x.Start <= a.End {
					m.link(id, a.ID, l)
				}
			}
		}
		m.pgLDAPVerdict(a, c, ldapIDs)
	}
}

// ldapFilterValue is the value of a one-term equality filter, "(uid=jdoe)" → "jdoe".
func ldapFilterValue(f string) string {
	f = strings.TrimSpace(f)
	if !strings.HasPrefix(f, "(") || !strings.HasSuffix(f, ")") || strings.Count(f, "(") != 1 {
		return ""
	}
	f = f[1 : len(f)-1]
	i := strings.Index(f, "=")
	if i < 0 || strings.ContainsAny(f[i+1:], "*") {
		return ""
	}
	return f[i+1:]
}

// pgLDAPVerdict says, on the login, what the directory decided: the FATAL text is the
// same for all of these, and the answer is only on the LDAP hop.
func (m *pktModel) pgLDAPVerdict(a, c *pktExchange, ids []int) {
	var binds, searches []*pktExchange
	for _, id := range ids {
		x := m.Exchanges[id]
		if x.Kind != "command" || x.Proto != "LDAP" {
			continue
		}
		switch {
		case strings.HasPrefix(x.Label, "LDAP bind"):
			binds = append(binds, x)
		case strings.HasPrefix(x.Label, "LDAP search"):
			searches = append(searches, x)
		}
	}
	failed := a.Outcome == "error"
	verdict := ""
	switch {
	case len(binds) > 0 && binds[0].Outcome == "error" && len(searches) > 0:
		verdict = "the directory refused the service account's bind (ldapbinddn / ldapbindpasswd in pg_hba.conf): " + binds[0].Result
	case len(searches) > 0 && strings.Contains(searches[len(searches)-1].Result, " 0 entries") && len(binds) <= 1:
		verdict = "the user is not in the directory: the search " + searches[len(searches)-1].Name + " found no entry, so no user bind was attempted"
	case len(binds) > 0 && binds[len(binds)-1].Outcome == "error":
		r := binds[len(binds)-1].Result
		verdict = "the directory refused the user's password: " + pktEllipsis(r, 160)
		if m.pgExFind(binds[len(binds)-1], "data 52e", false) != nil {
			verdict = "wrong password: the directory answered the user bind with invalidCredentials (49), AD data 52e"
		}
	case failed && len(binds) > 0 && binds[len(binds)-1].Outcome == "ok" && strings.Contains(strings.ToLower(a.Result), "does not exist"):
		verdict = "the directory accepted the password (user bind succeeded), then PostgreSQL found no role of that name: AuthenticationOk came before the FATAL"
	case !failed && len(binds) > 0:
		verdict = fmt.Sprintf("the directory accepted the password (%d LDAP round trips on one connection)", len(binds)+len(searches)+1)
	}
	if verdict == "" {
		return
	}
	if failed {
		a.Issues = pktDedupe(append(a.Issues, "LDAP login: "+verdict))
	}
	if a.Note == "" {
		a.Note = "LDAP: " + verdict
	}
	// libldap chases the referrals AD returns through DNS: those lookups are expected.
	refHost := ""
	for _, s := range searches {
		if p := m.pgExFind(s, "ldap://", false); p != nil {
			if i := strings.Index(p.Info, "ldap://"); i >= 0 {
				h := p.Info[i+7:]
				if j := strings.IndexAny(h, "/: "); j >= 0 {
					h = h[:j]
				}
				refHost = strings.ToLower(h)
			}
		} else if strings.Contains(s.Result, "referral") && refHost == "" {
			refHost = "*"
		}
	}
	if refHost == "" {
		return
	}
	for _, x := range m.Exchanges {
		if x.Kind != "lookup" || m.host(x.Client) != m.host(c.Client) || x.Start < a.Start || x.Start > a.End {
			continue
		}
		n := strings.ToLower(strings.TrimSuffix(x.Name, "."))
		if refHost != "*" && n != refHost && !strings.HasPrefix(n, refHost+".") {
			continue
		}
		if x.Outcome == "error" {
			x.Outcome = "answered"
			x.Issues = nil
		}
		x.Note = "libldap chasing a referral the directory returned (" + n + "): expected with Active Directory, it uses up LDAP message ids and costs a DNS round trip"
	}
}

// ---------------------------------------------------------------- Kerberos

// pktRulePGKerberos: the TGS-REP that issued a service ticket, and the PostgreSQL login
// that presented it in its AP-REQ, carry the same ticket cipher bytes. The TGS-REP goes
// under the login; a later login with the cached ticket gets the user's name from it.
func pktRulePGKerberos(m *pktModel) {
	type rep struct {
		x     *pktExchange
		cname string
		ts    float64
		used  bool
	}
	reps := map[string]*rep{}
	type apreq struct {
		p *pktPacket
		x *pktExchange
	}
	var aps []apreq
	for i := range m.in.D.Packets {
		p := &m.in.D.Packets[i]
		k := krbTicketKey(p.Info)
		if k == "" {
			continue
		}
		switch {
		case p.Proto == "Kerberos" && strings.Contains(p.Info, "TGS-REP"):
			if _, dup := reps[k]; dup {
				continue
			}
			cname := ""
			if j := strings.Index(p.Info, "TGS-REP "); j >= 0 {
				cname = p.Info[j+8:]
				if e := strings.IndexAny(cname, ", "); e >= 0 {
					cname = cname[:e]
				}
			}
			if ex := m.frameEx[p.No]; ex >= 0 {
				reps[k] = &rep{x: m.Exchanges[ex], cname: cname, ts: p.TSUnix}
			}
		case strings.HasPrefix(p.Proto, "PostgreSQL") && strings.Contains(p.Info, "AP-REQ"):
			if ex := m.frameEx[p.No]; ex >= 0 {
				aps = append(aps, apreq{p, m.Exchanges[ex]})
			}
		}
	}
	for _, a := range aps {
		k := krbTicketKey(a.p.Info)
		r := reps[k]
		if r == nil || r.ts > a.p.TSUnix {
			continue
		}
		login := a.x
		conn := m.pgOwnConn(a.x)
		user := strings.SplitN(r.cname, "@", 2)[0]
		if conn != nil && conn.User == "" {
			conn.User = user
		}
		if login.User == "" {
			login.User = user
		}
		if r.used {
			login.Note = fmt.Sprintf("Kerberos: a cached service ticket (#%s), issued to %s by an earlier TGS-REP", k, r.cname)
			continue
		}
		r.used = true
		// The KDC exchange itself: its connection when it had one of its own.
		kx := r.x
		if kc := m.pgConnOf(kx); kc != nil && kc.Link == nil && kc.Parent < 0 {
			kx = kc
		}
		if kx.Link != nil {
			continue
		}
		parent := conn
		if parent == nil {
			parent = login
		}
		m.link(kx.ID, parent.ID, pktLink{Rule: "named: Kerberos ticket", Strength: "strong",
			Why: fmt.Sprintf("the KDC issued ticket #%s to %s here, and this connection presented the same ticket (identical cipher bytes) in its AP-REQ", k, r.cname)})
		login.Note = fmt.Sprintf("Kerberos: ticket #%s, issued to %s", k, r.cname)
	}
}

// ---------------------------------------------------------------- HAProxy relay

// pktRulePGRelay: HAProxy in mode tcp opens one back connection per client connection
// when the client's first bytes arrive and forwards every byte unchanged, so the two
// legs carry the same StartupMessage and the same BackendKeyData. A pooler (PgBouncer)
// rewrites both and is left to pktRulePGBouncer.
func pktRulePGRelay(m *pktModel) {
	startup, key := m.pgStreamStartup()
	type leg struct {
		x       *pktExchange
		startup string
		key     string
	}
	var conns []leg
	for _, c := range m.Exchanges {
		if c.Kind == "connection" && c.Proto == "PostgreSQL" && startup[c.Stream] != "" {
			conns = append(conns, leg{c, startup[c.Stream], key[c.Stream]})
		}
	}
	sort.Slice(conns, func(i, j int) bool { return conns[i].x.Start < conns[j].x.Start })
	taken := map[int]bool{}
	for _, b := range conns {
		if b.x.Link != nil || b.x.Parent >= 0 || strings.Contains(b.key, "PgBouncer") {
			continue
		}
		var best *leg
		for i := range conns {
			f := &conns[i]
			if f.x == b.x || taken[f.x.ID] || m.host(f.x.Server) != m.host(b.x.Client) {
				continue
			}
			if f.startup != b.startup || b.x.Start < f.x.Start || b.x.Start > f.x.End {
				continue
			}
			if f.key != "" && b.key != "" && f.key != b.key {
				continue
			}
			if best == nil || f.x.Start > best.x.Start {
				best = f
			}
		}
		if best == nil {
			continue
		}
		taken[best.x.ID] = true
		why := fmt.Sprintf("%s forwarded the client's startup message byte for byte (%s)", m.name(b.x.Client), strings.TrimPrefix(b.startup, "StartupMessage 3.0: "))
		if b.key != "" && best.key == b.key {
			why += " and the server's BackendKeyData came back unchanged (" + strings.TrimPrefix(b.key, "BackendKeyData: ") + ")"
		}
		m.link(b.x.ID, best.x.ID, pktLink{Rule: "named: relay", Strength: "strong", Why: why})
	}
}

// ---------------------------------------------------------------- PgBouncer

// pgBouncerSetApp is PgBouncer's SET, lower-cased with its spaces removed.
var pgBouncerSetApp = "setapplication_name="

// pktRulePGBouncer: PgBouncer in transaction mode runs a client's statement on whichever
// server connection is free, after SET application_name='<the client's>' when the
// server connection last served someone else, with prepared statements renamed (P_0 →
// PGBOUNCER_n, a second client's identical Parse answered by PgBouncer itself), and
// looks a login up with its auth_query on the auth_user's server connection.
func pktRulePGBouncer(m *pktModel) {
	startup, key := m.pgStreamStartup()
	pooler := map[string]bool{} // pooler host
	for s, k := range key {
		if strings.Contains(k, "PgBouncer") {
			for _, c := range m.Exchanges {
				if c.Kind == "connection" && c.Stream == s {
					pooler[m.host(c.Server)] = true
				}
			}
		}
	}
	if len(pooler) == 0 {
		return
	}
	app := map[int]string{} // stream → application_name
	for s, line := range startup {
		app[s] = pgKV(line, "application_name")
	}
	// Server-side prepared names → text, from the pooler's Parses.
	backName := map[string]string{}
	for i := range m.in.D.Packets {
		p := &m.in.D.Packets[i]
		if p.Command != "Parse" && !strings.Contains(p.Info, "Parse \"") {
			continue
		}
		if pooler[pktHostOf(p.Src)] && strings.HasPrefix(p.Info, "Parse \"") {
			n := p.Info[len("Parse \""):]
			if j := strings.Index(n, "\""); j > 0 {
				backName[n[:j]] = strings.TrimSpace(p.Query)
			}
		}
	}
	sqlOf := func(x *pktExchange) string {
		if s := m.pgExSQL(x); s != "" {
			return s
		}
		for _, p := range m.pgExPackets(x) {
			if p.Dir == "c2s" && strings.HasPrefix(p.Info, "Bind \"") {
				n := p.Info[len("Bind \""):]
				if j := strings.Index(n, "\""); j > 0 {
					return backName[n[:j]]
				}
			}
		}
		return ""
	}
	var front, back []*pktExchange
	for _, x := range m.Exchanges {
		if x.Proto != "PostgreSQL" || (x.Kind != "command" && x.Kind != "auth") {
			continue
		}
		switch {
		case pooler[m.host(x.Server)]:
			front = append(front, x)
		case pooler[m.host(x.Client)]:
			back = append(back, x)
		}
	}
	sort.Slice(back, func(i, j int) bool { return back[i].Start < back[j].Start })
	lastSet := map[int]string{} // back stream → the application_name it was last given
	served := map[int]bool{}    // front statements already matched to a back one
	for _, b := range back {
		if b.Link != nil {
			continue
		}
		sql := sqlOf(b)
		low := strings.ToLower(strings.ReplaceAll(sql, " ", ""))
		var cands []*pktExchange
		within := func(f *pktExchange) bool {
			// The pooler forwards after the client's request reached it and before it
			// answers: the back request starts inside the front exchange (5 µs of slack
			// for the two taps' sightings, which share a clock).
			return m.host(f.Server) == m.host(b.Client) && b.Start >= f.Start-0.000005 && b.Start <= f.End+0.000005
		}
		switch {
		case strings.HasPrefix(low, pgBouncerSetApp):
			// SET application_name='x'; → the next statement of the client named x.
			v := strings.Trim(strings.TrimSuffix(strings.TrimPrefix(low, pgBouncerSetApp), ";"), "'\"")
			lastSet[b.Stream] = v
			for _, f := range front {
				if f.Kind == "command" && within(f) && strings.EqualFold(app[f.Stream], v) {
					cands = append(cands, f)
				}
			}
			if len(cands) == 0 {
				continue
			}
			f := cands[len(cands)-1]
			m.link(b.ID, f.ID, pktLink{Rule: "named: PgBouncer application_name", Strength: "strong",
				Why: fmt.Sprintf("PgBouncer set the server connection's application_name to %s, the client's own, before running its statement", v)})
			continue
		case strings.HasPrefix(sql, "-- PgBouncer auth_query for "):
			u := strings.TrimPrefix(sql, "-- PgBouncer auth_query for ")
			for _, f := range front {
				if f.Kind == "auth" && within(f) && strings.EqualFold(f.User, u) {
					cands = append(cands, f)
				}
			}
			if len(cands) == 0 {
				continue
			}
			f := cands[len(cands)-1]
			m.link(b.ID, f.ID, pktLink{Rule: "named: PgBouncer auth_query", Strength: "strong",
				Why: fmt.Sprintf("PgBouncer looked up %s's password with its auth_query (the Bind parameter is the login's user) while answering this login", u)})
			continue
		}
		if b.Kind != "command" {
			continue
		}
		for _, f := range front {
			if f.Kind == "command" && within(f) && sql != "" && sqlOf(f) == sql && !served[f.ID] {
				cands = append(cands, f)
			}
		}
		if len(cands) == 0 {
			continue
		}
		if len(cands) > 1 {
			// The same kind of request on both legs: a Bind runs for a Bind, not for the
			// Parse PgBouncer answered itself just before.
			var same []*pktExchange
			for _, f := range cands {
				if m.pgFirstCommand(f) == m.pgFirstCommand(b) {
					same = append(same, f)
				}
			}
			if len(same) > 0 {
				cands = same
			}
		}
		pick, strength, rule := cands[len(cands)-1], "strong", "named: PgBouncer statement"
		why := fmt.Sprintf("the same statement text, run by %s on a server connection while the client's was waiting", m.name(b.Client))
		if len(cands) > 1 {
			// Several clients waiting on the same text: the one whose application_name
			// the server connection was last set to.
			var named []*pktExchange
			for _, f := range cands {
				if lastSet[b.Stream] != "" && strings.EqualFold(app[f.Stream], lastSet[b.Stream]) {
					named = append(named, f)
				}
			}
			if len(named) == 1 {
				pick = named[0]
				why += fmt.Sprintf("; the server connection was last given application_name %s, this client's", lastSet[b.Stream])
			} else {
				strength, rule = "weak", "named: PgBouncer statement (ambiguous)"
				why += fmt.Sprintf("; %d clients were waiting on the same text, placed under the latest", len(cands))
			}
		}
		l := pktLink{Rule: rule, Strength: strength, Why: why}
		if len(cands) > 1 {
			for _, c := range cands {
				l.Candidates = append(l.Candidates, c.ID)
			}
		}
		if bn := m.pgExFind(b, "\"PGBOUNCER_", false); bn != nil {
			l.Why += "; PgBouncer renamed the client's prepared statement to its own (PGBOUNCER_n)"
		}
		served[pick.ID] = true
		m.link(b.ID, pick.ID, l)
	}
}

// ---------------------------------------------------------------- synchronous commit

// pgLSNParse reads "0/408C098".
func pgLSNParse(s string) (uint64, bool) {
	i := strings.Index(s, "/")
	if i <= 0 {
		return 0, false
	}
	hi, err1 := strconv.ParseUint(s[:i], 16, 32)
	lo, err2 := strconv.ParseUint(s[i+1:], 16, 32)
	if err1 != nil || err2 != nil {
		return 0, false
	}
	return hi<<32 | lo, true
}

// pgLSNAfter is the LSN that follows key (e.g. "walEnd ", "flush ") in a line.
func pgLSNAfter(s, key string) (uint64, bool) {
	i := strings.Index(s, key)
	if i < 0 {
		return 0, false
	}
	v := s[i+len(key):]
	if j := strings.IndexAny(v, ", |"); j >= 0 {
		v = v[:j]
	}
	return pgLSNParse(v)
}

// pgIsWrite reports a statement that writes WAL a synchronous commit waits for.
func pgIsWrite(q *pktExchange) bool {
	s := strings.ToUpper(q.Result + " " + q.Label)
	for _, w := range []string{"INSERT ", "UPDATE ", "DELETE ", "COMMIT", "COPY ", "MERGE ", "CREATE ", "ALTER ", "DROP ", "TRUNCATE"} {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

// pktRulePGSyncCommit: a commit on a primary with streaming standbys ships its WAL in an
// XLogData whose walEnd is the commit's LSN; with synchronous_commit on, the reply waits
// for the synchronous standby's StandbyStatusUpdate with flush ≥ that LSN (remote_apply:
// apply ≥). The XLogData and the reports sent inside the commit's wait go under it, and
// the commit is told which report released it.
func pktRulePGSyncCommit(m *pktModel) {
	type walMsg struct {
		p      *pktPacket
		lsn    uint64
		flush  uint64
		apply  uint64
		status bool
	}
	byPrimary := map[string][]walMsg{}
	for i := range m.in.D.Packets {
		p := &m.in.D.Packets[i]
		if !strings.HasPrefix(p.Proto, "PostgreSQL") {
			continue
		}
		switch {
		case p.Dir == "s2c" && strings.Contains(p.Info, "XLogData: ") && strings.Contains(p.Info, "walEnd "):
			if v, ok := pgLSNAfter(p.Info, "walEnd "); ok {
				byPrimary[pktHostOf(p.Src)] = append(byPrimary[pktHostOf(p.Src)], walMsg{p: p, lsn: v})
			}
		case p.Dir == "c2s" && strings.Contains(p.Info, "Standby status: "):
			f, ok1 := pgLSNAfter(p.Info, "flush ")
			a, _ := pgLSNAfter(p.Info, "apply ")
			if ok1 {
				byPrimary[pktHostOf(p.Dst)] = append(byPrimary[pktHostOf(p.Dst)], walMsg{p: p, flush: f, apply: a, status: true})
			}
		}
	}
	if len(byPrimary) == 0 {
		return
	}
	// Which standby is the synchronous one. Named on the wire when the capture shows it
	// (Patroni's /sync key in etcd, a SET of synchronous_standby_names): that standby's
	// report is the release even when an asynchronous one reported first or later. Else
	// the one whose qualifying report most often came last before a commit's reply (an
	// async standby's reports can qualify too, but the reply does not wait for them).
	// Only the primary's tap is needed: the standbys' StandbyStatusUpdates arrive there.
	named := m.pgSyncNames()
	reporters := map[string]map[string]bool{} // primary → standby hosts that reported
	for prim, list := range byPrimary {
		for _, w := range list {
			if w.status {
				if reporters[prim] == nil {
					reporters[prim] = map[string]bool{}
				}
				reporters[prim][pktHostOf(w.p.Src)] = true
			}
		}
	}
	votes := map[string]int{}
	syncOf := func(primary string, at float64) (map[string]bool, string) {
		if hosts, src := pgSyncNamedAt(named, primary, at); len(hosts) > 0 {
			for h := range hosts {
				if reporters[primary][h] {
					return hosts, src
				}
			}
		}
		best, n := "", 0
		for k, v := range votes {
			if strings.HasPrefix(k, primary+"|") && v > n {
				best, n = strings.TrimPrefix(k, primary+"|"), v
			}
		}
		if best == "" {
			return nil, ""
		}
		return map[string]bool{best: true}, "the standby whose report most often came right before a commit's reply"
	}
	linked := map[int]bool{} // replication exchanges already placed under a commit
	for pass := 0; pass < 2; pass++ {
		for _, q := range m.Exchanges {
			if q.Kind != "command" || q.Proto != "PostgreSQL" || q.End <= q.Start || !pgIsWrite(q) {
				continue
			}
			list := byPrimary[m.host(q.Server)]
			if len(list) == 0 || strings.Contains(q.Label, "Standby status") || strings.Contains(q.Label, "XLogData") {
				continue
			}
			reply := q.End
			var sent []walMsg
			for _, w := range list {
				if !w.status && w.p.TSUnix >= q.Start && w.p.TSUnix <= reply {
					sent = append(sent, w)
				}
			}
			if len(sent) == 0 {
				continue
			}
			var end uint64
			for _, w := range sent {
				if w.lsn > end {
					end = w.lsn
				}
			}
			// The release: the last report reaching the primary before the reply with
			// flush (or apply) at or past the commit's walEnd, from the synchronous standby
			// when that is known.
			var rel *walMsg
			sync, how := syncOf(m.host(q.Server), q.Start)
			byName := how != "" && !strings.HasPrefix(how, "the standby whose")
			for i := range list {
				w := &list[i]
				if w.status && w.p.TSUnix <= reply && w.p.TSUnix >= q.Start && (w.flush >= end || w.apply >= end) {
					if (pass == 1 || byName) && len(sync) > 0 && !sync[pktHostOf(w.p.Src)] {
						continue
					}
					if rel == nil || w.p.TSUnix > rel.p.TSUnix {
						rel = w
					}
				}
			}
			if pass == 0 {
				if rel != nil {
					votes[m.host(q.Server)+"|"+pktHostOf(rel.p.Src)]++
				}
				continue
			}
			if rel == nil {
				continue // it did not wait for a standby (synchronous_commit local or off)
			}
			for _, w := range sent {
				if ex := m.frameEx[w.p.No]; ex >= 0 && !linked[ex] && m.Exchanges[ex].Link == nil && m.Exchanges[ex].Kind != "connection" {
					linked[ex] = true
					m.link(ex, q.ID, pktLink{Rule: "named: LSN", Strength: "strong",
						Why: fmt.Sprintf("WAL up to %s (this commit's) shipped to %s while the commit waited", pgLSN(end), m.name(w.p.Dst))})
				}
			}
			if ex := m.frameEx[rel.p.No]; ex >= 0 && !linked[ex] && m.Exchanges[ex].Link == nil && m.Exchanges[ex].Kind != "connection" {
				linked[ex] = true
				why := fmt.Sprintf("%s reported flush %s ≥ the commit's walEnd %s: the synchronous standby's confirmation", m.name(rel.p.Src), pgLSN(rel.flush), pgLSN(end))
				if how != "" {
					why += " (synchronous standby: " + how + ")"
				}
				m.link(ex, q.ID, pktLink{Rule: "named: LSN", Strength: "strong", Why: why})
			}
			first := sent[0].p.TSUnix
			q.Note = fmt.Sprintf("Synchronous commit: WAL to %s shipped %.2f ms after the statement; released by %s's report (flush %s, apply %s) %.2f ms after the XLogData, %.3f ms before the reply",
				pgLSN(end), (first-q.Start)*1000, m.name(rel.p.Src), pgLSN(rel.flush), pgLSN(rel.apply), (rel.p.TSUnix-first)*1000, (reply-rel.p.TSUnix)*1000)
			if byName {
				q.Note += "; synchronous standby " + how
			}
			// An asynchronous standby that confirmed first is named, not credited.
			for i := range list {
				w := &list[i]
				if w.status && w != rel && !sync[pktHostOf(w.p.Src)] && len(sync) > 0 && w.p.TSUnix >= q.Start && w.p.TSUnix < rel.p.TSUnix && w.flush >= end {
					q.Note += fmt.Sprintf("; %s (asynchronous) confirmed %.3f ms earlier, but the commit does not wait for it", m.name(w.p.Src), (rel.p.TSUnix-w.p.TSUnix)*1000)
					break
				}
			}
		}
	}
}

// pgSyncName is a statement of which standbys are synchronous for a primary, from time At.
type pgSyncName struct {
	at       float64
	primary  string          // host
	standbys map[string]bool // hosts; empty: none (sync_standby null)
	src      string
}

var (
	rePGSyncKey  = regexp.MustCompile(`/sync = (\{[^}]*\})`)
	rePGSyncSet  = regexp.MustCompile(`(?i)synchronous_standby_names\s*(?:=|\bTO\b)\s*'([^']*)'`)
	rePGSyncName = regexp.MustCompile(`"?([A-Za-z0-9_.\-]+)"?`)
)

// pgSyncNames reads what the capture says about synchronous standbys: Patroni's /sync key
// (an etcd put or watch event: {"leader": primary, "sync_standby": standby}) and a SET or
// ALTER SYSTEM of synchronous_standby_names sent to a server. Standby names are
// application_names; they are mapped to hosts by the walreceivers' startup messages, or
// failing that by node names.
func (m *pktModel) pgSyncNames() []pgSyncName {
	hostOf := map[string]string{} // name → host
	startup, _ := m.pgStreamStartup()
	for _, c := range m.Exchanges {
		if c.Kind != "connection" || c.Stream < 0 {
			continue
		}
		if line := startup[c.Stream]; strings.Contains(line, "replication=") {
			if app := pgKV(line, "application_name"); app != "" {
				hostOf[strings.ToLower(app)] = m.host(c.Client)
			}
		}
	}
	for i := range m.in.D.Packets {
		p := &m.in.D.Packets[i]
		for _, a := range []string{p.Src, p.Dst} {
			if h := pktHostOf(a); h != "" {
				if n := strings.ToLower(m.name(a)); n != "" && n != h && hostOf[n] == "" {
					hostOf[n] = h
				}
			}
		}
	}
	resolve := func(names []string) map[string]bool {
		out := map[string]bool{}
		for _, n := range names {
			if h := hostOf[strings.ToLower(n)]; h != "" {
				out[h] = true
			}
		}
		return out
	}
	var out []pgSyncName
	for i := range m.in.D.Packets {
		p := &m.in.D.Packets[i]
		if s := rePGSyncKey.FindStringSubmatch(p.Info); s != nil {
			var v struct {
				Leader      string `json:"leader"`
				SyncStandby any    `json:"sync_standby"`
			}
			if json.Unmarshal([]byte(s[1]), &v) != nil || v.Leader == "" {
				continue
			}
			prim := hostOf[strings.ToLower(v.Leader)]
			if prim == "" {
				continue
			}
			var names []string
			if ss, ok := v.SyncStandby.(string); ok {
				names = strings.Split(ss, ",")
			}
			src := "named by Patroni's /sync key in etcd"
			if len(names) > 0 {
				src += " (sync_standby " + strings.Join(names, ",") + ")"
			}
			out = append(out, pgSyncName{at: p.TSUnix, primary: prim, standbys: resolve(names), src: src})
			continue
		}
		if p.Dir == "c2s" && strings.HasPrefix(p.Proto, "PostgreSQL") {
			if s := rePGSyncSet.FindStringSubmatch(p.Query + " " + p.Info); s != nil {
				list := s[1]
				if a, b := strings.Index(list, "("), strings.LastIndex(list, ")"); a >= 0 && b > a {
					list = list[a+1 : b]
				}
				var names []string
				for _, part := range strings.Split(list, ",") {
					if n := rePGSyncName.FindStringSubmatch(strings.TrimSpace(part)); n != nil && n[1] != "*" {
						names = append(names, n[1])
					}
				}
				out = append(out, pgSyncName{at: p.TSUnix, primary: pktHostOf(p.Dst), standbys: resolve(names),
					src: "named in synchronous_standby_names (" + strings.TrimSpace(s[1]) + ")"})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].at < out[j].at })
	return out
}

// pgSyncNamedAt is the latest statement for primary at or before t (or, when there is
// none before, the first one after: the setting usually predates the capture's commits).
func pgSyncNamedAt(list []pgSyncName, primary string, t float64) (map[string]bool, string) {
	var best *pgSyncName
	for i := range list {
		n := &list[i]
		if n.primary != primary {
			continue
		}
		if n.at <= t || best == nil {
			best = n
		}
		if n.at > t {
			break
		}
	}
	if best == nil {
		return nil, ""
	}
	return best.standbys, best.src
}

// pgPoolers is the set of hosts that answer as PgBouncer (their BackendKeyData is
// PgBouncer's own key).
func (m *pktModel) pgPoolers() map[string]bool {
	_, key := m.pgStreamStartup()
	pooler := map[string]bool{}
	for st, k := range key {
		if strings.Contains(k, "PgBouncer") {
			for _, c := range m.Exchanges {
				if c.Kind == "connection" && c.Stream == st {
					pooler[m.host(c.Server)] = true
				}
			}
		}
	}
	return pooler
}

// pktRulePGBouncerTLSBack: with the server leg in TLS, PgBouncer's auth_query, its SET
// application_name and the client's statement are records of 59 to 140 bytes; nothing in
// them can be read. What is left is when PgBouncer sent them: a back exchange (or the TLS
// handshake and connect of a server connection PgBouncer opened) that starts while the
// pooler is answering client requests goes under one of them — the only one, or the
// earliest when several are waiting (PgBouncer serves its clients in order). Weak, with
// the candidates listed, always.
func pktRulePGBouncerTLSBack(m *pktModel) {
	pooler := m.pgPoolers()
	if len(pooler) == 0 {
		return
	}
	tlsConn := map[int]bool{} // back connection exchange ids in TLS
	for _, c := range m.Exchanges {
		if c.Kind != "connection" || !pooler[m.host(c.Client)] || pooler[m.host(c.Server)] {
			continue
		}
		for _, id := range c.Children {
			if m.Exchanges[id].Kind == "tls" || m.Exchanges[id].Outcome == "encrypted" {
				tlsConn[c.ID] = true
				break
			}
		}
	}
	if len(tlsConn) == 0 {
		return
	}
	var front []*pktExchange
	for _, f := range m.Exchanges {
		if (f.Kind == "command" || f.Kind == "auth") && pooler[m.host(f.Server)] && strings.HasPrefix(f.Proto, "PostgreSQL") {
			front = append(front, f)
		}
	}
	sort.Slice(front, func(i, j int) bool { return front[i].Start < front[j].Start })
	var back []*pktExchange
	for _, c := range m.Exchanges {
		if !tlsConn[c.ID] {
			continue
		}
		for _, id := range c.Children {
			b := m.Exchanges[id]
			if b.Link == nil && (b.Kind == "command" || b.Kind == "tls" || b.Kind == "connect") {
				back = append(back, b)
			}
		}
	}
	sort.Slice(back, func(i, j int) bool { return back[i].Start < back[j].Start })
	for _, b := range back {
		var cands []*pktExchange
		for _, f := range front {
			if m.host(f.Server) == m.host(b.Client) && b.Start >= f.Start-0.000005 && b.Start <= f.End+0.000005 {
				cands = append(cands, f)
			}
		}
		if len(cands) == 0 {
			continue
		}
		// An auth and a command of the same client both open: the command (the login is over).
		pick := cands[0]
		for _, f := range cands {
			if f.Kind == "command" && f.Client == pick.Client && pick.Kind == "auth" {
				pick = f
			}
		}
		what := "this encrypted request"
		switch b.Kind {
		case "tls":
			what = "this TLS handshake"
		case "connect":
			what = "this server connection"
		}
		l := pktLink{Rule: "TLS back leg: linked by order", Strength: "weak",
			Why: fmt.Sprintf("PgBouncer's server connection is in TLS, so %s cannot be read; %s sent it while answering “%s” for %s",
				what, m.name(b.Client), pktShort(pick.Label), m.name(pick.Client))}
		if len(cands) > 1 {
			l.Why += fmt.Sprintf(", the earliest of %d client requests waiting on it (PgBouncer serves them in order)", len(cands))
			for _, f := range cands {
				l.Candidates = append(l.Candidates, f.ID)
			}
		} else {
			l.Why += ", and nothing else"
		}
		m.link(b.ID, pick.ID, l)
	}
}
