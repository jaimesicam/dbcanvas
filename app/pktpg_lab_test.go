package main

import (
	"os"
	"strings"
	"testing"
)

// The PostgreSQL lab of 2026-12-19 (testdata/packets-lab/postgresql, from
// dbcanvas-notes/packets-lab-2026-12-19/postgresql): small captures from its scenarios,
// with every password, LDAP bind password and SCRAM verifier overwritten by '*'.

var pgLabIPs = map[string]string{
	"10.112.2.2": "intranet-01", "10.112.2.3": "patroni-3", "10.112.2.4": "pg-02", "10.112.2.5": "patroni-1",
	"10.112.2.6": "pg-01", "10.112.2.7": "patroni-2", "10.112.2.8": "sambaad-01", "10.112.2.9": "pgbouncer-01",
	"10.112.2.10": "haproxy-01",
}

func pgLabRoles() map[int]string {
	r := pktKnownPortRoles()
	for k, v := range pktPGPortRoles(5432) {
		r[k] = v
	}
	return r
}

func pgLabDecode(t *testing.T, file string) *pktDecoded {
	t.Helper()
	buf, err := os.ReadFile("testdata/packets-lab/postgresql/" + file)
	if err != nil {
		t.Skip("lab captures not present: " + err.Error())
	}
	d, err := pktDecode(buf, pktDecodeOpts{PortRoles: pgLabRoles(), NoDefault: true})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func pgLabModel(d *pktDecoded) *pktModel {
	return pktBuildModel(pktModelIn{D: d, Names: pgLabIPs})
}

func pgLabInfos(d *pktDecoded, s string) []*pktPacket {
	var out []*pktPacket
	for i := range d.Packets {
		if strings.Contains(d.Packets[i].Info, s) {
			out = append(out, &d.Packets[i])
		}
	}
	return out
}

func pgLabIssue(d *pktDecoded, s string) *pktPacket {
	for i := range d.Packets {
		for _, is := range d.Packets[i].Issues {
			if strings.Contains(is, s) {
				return &d.Packets[i]
			}
		}
	}
	return nil
}

func pgLabNoMisframe(t *testing.T, d *pktDecoded) {
	t.Helper()
	for _, bad := range []string{"[framing lost]", "Unrecognised protocol", "[capture joined mid-connection]", "not a version"} {
		if ps := pgLabInfos(d, bad); len(ps) > 0 {
			t.Errorf("%d frame(s) with %q, first #%d: %s", len(ps), bad, ps[0].No, ps[0].Info)
		}
	}
}

func pgLabLinks(m *pktModel, rule string) []*pktExchange {
	var out []*pktExchange
	for _, x := range m.Exchanges {
		if x.Link != nil && x.Link.Rule == rule {
			out = append(out, x)
		}
	}
	return out
}

// s1: LDAP logins against Samba AD, tapped on the PostgreSQL server.
func TestPktPGLabLDAP(t *testing.T) {
	d := pgLabDecode(t, "s1-pg-01.cap")
	pgLabNoMisframe(t, d)
	if len(pgLabInfos(d, "[message ids 3–5 used up by the client chasing the referrals")) == 0 {
		t.Error("skipped LDAP message ids 3–5 not explained")
	}
	if len(pgLabInfos(d, "3 × searchResRef(2)")) == 0 {
		t.Error("AD's three referrals not folded")
	}
	if pgLabIssue(d, "LDAP search found no entry for (sAMAccountName=ghostuser)") == nil {
		t.Error("user not in the directory not flagged on the search")
	}
	if p := pgLabIssue(d, "Authenticated, but no such role"); p == nil {
		t.Error("AuthenticationOk + role does not exist not explained")
	}
	m := pgLabModel(d)
	if n := len(pgLabLinks(m, "named: LDAP filter")); n < 4 {
		t.Errorf("%d LDAP connections linked by filter, want at least 4", n)
	}
	want := map[string]string{
		"ghostuser": "the user is not in the directory",
		"pktuser2":  "PostgreSQL found no role of that name",
	}
	wrongPW := false
	for _, x := range m.Exchanges {
		if x.Kind != "auth" || x.Proto != "PostgreSQL" {
			continue
		}
		if w, ok := want[x.User]; ok {
			if !strings.Contains(x.Note, w) {
				t.Errorf("login %s: note %q, want %q", x.User, x.Note, w)
			}
			delete(want, x.User)
		}
		if strings.Contains(x.Note, "wrong password") && strings.Contains(x.Note, "52e") {
			wrongPW = true
		}
	}
	if len(want) > 0 || !wrongPW {
		t.Errorf("verdicts missing: %v, wrong password found %v", want, wrongPW)
	}
	// The referral chase's DNS lookups are expected, not errors.
	for _, x := range m.Exchanges {
		if x.Kind == "lookup" && strings.Contains(x.Note, "chasing a referral") && x.Outcome == "error" {
			t.Errorf("referral lookup %s still an error", x.Name)
		}
	}
	// Masked secrets stay masked: the decoder says where they are, never what.
	for _, p := range d.Packets {
		if len(p.Secrets) > 0 && strings.Contains(p.Info, "***") {
			t.Fatalf("frame %d shows secret bytes: %s", p.No, p.Info)
		}
	}
}

// s2: Kerberos — kinit with AD's RESPONSE_TOO_BIG, GSS encryption, GSS auth without
// encryption, a skewed client whose ticket the server rejects, an unknown service.
func TestPktPGLabKerberos(t *testing.T) {
	d := pgLabDecode(t, "s2-pg-02.cap")
	pgLabNoMisframe(t, d)
	for _, p := range pgLabInfos(d, "KRB_ERR_RESPONSE_TOO_BIG") {
		if len(p.Issues) > 0 || p.ErrCode != 0 {
			t.Errorf("RESPONSE_TOO_BIG reported as a problem: %v", p.Issues)
		}
	}
	reps := pgLabInfos(d, "TGS-REP pktkrb1@EXAMPLE.NET, ticket for postgres/pg-01.example.net")
	if len(reps) == 0 {
		t.Fatal("no TGS-REP for the PostgreSQL service")
	}
	key := krbTicketKey(reps[0].Info)
	aps := pgLabInfos(d, "AP-REQ for postgres/pg-01.example.net@EXAMPLE.NET")
	if key == "" || len(aps) < 4 {
		t.Fatalf("ticket key %q, %d AP-REQs (want 4: two GSSENC, one GSS auth, one skewed)", key, len(aps))
	}
	for _, p := range aps {
		if krbTicketKey(p.Info) != key {
			t.Errorf("AP-REQ #%d presents ticket %q, the TGS-REP issued %q", p.No, krbTicketKey(p.Info), key)
		}
	}
	if len(pgLabInfos(d, "GSSResponse, 1477 bytes: GSS-API Kerberos AP-REQ")) != 1 || len(pgLabInfos(d, "AuthenticationGSSContinue, 155 bytes: GSS-API Kerberos AP-REP")) != 1 {
		t.Error("GSS auth without encryption not decoded")
	}
	if len(pgLabInfos(d, "the StartupMessage, encrypted")) == 0 {
		t.Error("GSSENC wrapped startup not named")
	}
	if p := pgLabIssue(d, "after the client's Kerberos AP-REQ, with no GSS reply token"); p == nil || p.Dir != "s2c" {
		t.Error("server closing after the AP-REQ (clock skew) not flagged")
	}
	if pgLabIssue(d, "could not get a service ticket for this server") == nil {
		t.Error("client giving up after 'G' (unknown service) not flagged")
	}
	m := pgLabModel(d)
	links := pgLabLinks(m, "named: Kerberos ticket")
	if len(links) != 1 {
		t.Fatalf("%d TGS exchanges linked by ticket, want 1", len(links))
	}
	cached := 0
	for _, x := range m.Exchanges {
		if strings.Contains(x.Note, "a cached service ticket") && x.User == "pktkrb1" {
			cached++
		}
	}
	if cached < 2 {
		t.Errorf("%d logins with the cached ticket named pktkrb1, want at least 2", cached)
	}
}

// s3b and s7b: PgBouncer with the server leg in the clear.
func TestPktPGLabPgBouncer(t *testing.T) {
	d := pgLabDecode(t, "s3b-pgbouncer-01.cap")
	pgLabNoMisframe(t, d)
	if len(pgLabInfos(d, "BackendKeyData: PgBouncer's own key")) < 3 {
		t.Error("PgBouncer's BackendKeyData not marked as a pooler key")
	}
	if len(pgLabInfos(d, "pgbouncer.pool_mode = transaction")) == 0 {
		t.Error("pgbouncer.* ParameterStatus not shown")
	}
	if len(pgLabInfos(d, `PgBouncer auth_query for user "pktapp"`)) < 3 {
		t.Error("auth_query on every login not named")
	}
	rows := pgLabInfos(d, "DataRow: PgBouncer auth_query answer")
	if len(rows) == 0 {
		t.Fatal("auth_query answer not decoded")
	}
	for _, p := range rows {
		if len(p.Secrets) == 0 || p.Secrets[0].Kind != "password hash" || strings.Contains(p.Info, "SCRAM-SHA-256$") {
			t.Errorf("auth_query verifier not handled as a secret: %+v %s", p.Secrets, p.Info)
		}
	}
	m := pgLabModel(d)
	for _, rule := range []string{"named: PgBouncer application_name", "named: PgBouncer statement", "named: PgBouncer auth_query"} {
		if len(pgLabLinks(m, rule)) < 3 {
			t.Errorf("%d links by %q, want 3", len(pgLabLinks(m, rule)), rule)
		}
	}

	d = pgLabDecode(t, "s7b-pgbouncer-01.cap")
	m = pgLabModel(d)
	renamed := 0
	for _, x := range pgLabLinks(m, "named: PgBouncer statement") {
		if strings.Contains(x.Link.Why, "PGBOUNCER_n") {
			renamed++
		}
	}
	if renamed < 4 {
		t.Errorf("%d PGBOUNCER_n executions linked to the client's P_0, want at least 4", renamed)
	}
	if xs := pgLabLinks(m, "named: PgBouncer statement (ambiguous)"); len(xs) > 0 {
		for _, c := range xs[0].Link.Candidates {
			cx := m.Exchanges[c]
			t.Logf("candidate #%d %q %.6f–%.6f; back %.6f", c, cx.Label, cx.Start, cx.End, xs[0].Start)
		}
		t.Errorf("%d prepared executions left ambiguous", len(xs))
	}
}

// s3: HAProxy forwards every byte; the back connection is the client's.
func TestPktPGLabHAProxyRelay(t *testing.T) {
	d := pgLabDecode(t, "s3-haproxy-01.cap")
	m := pgLabModel(d)
	links := pgLabLinks(m, "named: relay")
	if len(links) != 4 {
		t.Fatalf("%d back connections linked as relays, want 4 (two write, two read)", len(links))
	}
	for _, x := range links {
		if !strings.Contains(x.Link.Why, "BackendKeyData came back unchanged") {
			t.Errorf("relay link without the BackendKeyData key: %s", x.Link.Why)
		}
	}
}

// s4: synchronous commit, replication in the clear, tapped on the leader.
func TestPktPGLabSyncCommit(t *testing.T) {
	d := pgLabDecode(t, "s4-patroni-1.cap")
	pgLabNoMisframe(t, d)
	if len(pgLabInfos(d, "XLogData: 208 B WAL at 0/408BFC8, walEnd 0/408C098")) != 2 {
		t.Error("the s4-sync commit's XLogData (to both standbys) not shown with its walEnd")
	}
	m := pgLabModel(d)
	var q *pktExchange
	for _, x := range m.Exchanges {
		if strings.Contains(x.Label, "values('s4-sync')") {
			q = x
		}
	}
	if q == nil {
		t.Fatal("no s4-sync insert")
	}
	if !strings.Contains(q.Note, "released by patroni-2's report (flush 0/408C098") {
		t.Errorf("sync commit note: %q", q.Note)
	}
	under := 0
	for _, c := range q.Children {
		if l := m.Exchanges[c].Link; l != nil && l.Rule == "named: LSN" {
			under++
		}
	}
	if under < 3 {
		t.Errorf("%d replication exchanges under the commit, want the two XLogData and the flush report", under)
	}
}

// s6 and s4t: TLS without SSLRequest, and replication links joined while encrypted.
func TestPktPGLabTLS(t *testing.T) {
	d := pgLabDecode(t, "s6-pg-02.cap")
	pgLabNoMisframe(t, d)
	if len(pgLabInfos(d, "Direct TLS (sslnegotiation=direct, no SSLRequest)")) != 1 {
		t.Error("sslnegotiation=direct not decoded as TLS")
	}
	d = pgLabDecode(t, "s4t-patroni-1.cap")
	pgLabNoMisframe(t, d)
	if len(pgLabInfos(d, "standby status update under TLS 1.3")) == 0 {
		t.Error("encrypted standby status updates not named by size")
	}
}

// s7: extended protocol, named and unnamed, and COPY both ways.
func TestPktPGLabCopyExtended(t *testing.T) {
	d := pgLabDecode(t, "s7-pg-02.cap")
	pgLabNoMisframe(t, d)
	for _, s := range []string{
		"Parse (unnamed): select $1::int + 1 as answer",
		`Parse "pkt_by_id": select id, v from pkt where id = $1`,
		`Bind "pkt_by_id" → portal unnamed portal, 1 parameter(s), largest 1 B — select id, v from pkt where id = $1`,
		`Close statement "pkt_by_id"`,
		"CopyInResponse", "CopyDone (1 CopyData, 30 B sent)", "CommandComplete: COPY 3",
		"CopyDone (5 CopyData, 62 B)", "CommandComplete: COPY 5",
	} {
		if len(pgLabInfos(d, s)) == 0 {
			t.Errorf("missing %q", s)
		}
	}
}

// s5: a client port reused for a new connection 70 s later (HAProxy's tap).
func TestPktPGLabPortReuse(t *testing.T) {
	d := pgLabDecode(t, "s5-haproxy-01-portreuse.cap")
	pgLabNoMisframe(t, d)
	streams, startups := map[int]bool{}, 0
	for _, p := range d.Packets {
		if p.Src == "10.112.2.4:58120" {
			streams[p.Stream] = true
			if strings.HasPrefix(p.Info, "StartupMessage 3.0: user=pktapp") {
				startups++
			}
		}
	}
	if len(streams) != 2 || startups != 2 {
		t.Errorf("client port 58120: %d streams, %d startups; want a new connection for the reused port", len(streams), startups)
	}
}

// s5: the failover as etcd's watch streams and the race saw it (patroni-3's etcd).
func TestPktPGLabEtcdFailover(t *testing.T) {
	d := pgLabDecode(t, "s5-patroni-3-failover.cap")
	if len(pgLabInfos(d, "watch event DELETE /dbcanvas/patroni-cluster-01/leader (revision 120)")) == 0 {
		t.Error("leader key DELETE on the watch stream not decoded")
	}
	if pgLabIssue(d, "Leader key deleted at revision 120") == nil {
		t.Error("leader key expiry not flagged")
	}
	race := pgLabInfos(d, "the leader race — txn: if create_revision(/dbcanvas/patroni-cluster-01/leader) = 0 then put /dbcanvas/patroni-cluster-01/leader = patroni-2")
	if len(race) != 1 {
		t.Errorf("%d leader-race txns, want 1", len(race))
	}
	if len(pgLabInfos(d, "txn succeeded (revision 121)")) == 0 {
		t.Error("the race's answer not decoded")
	}
	if len(pgLabInfos(d, "lease keepalive for lease")) == 0 {
		t.Error("lease keepalives not decoded")
	}
}

// s3: six taps started up to 6 s apart. "Not seen" only inside the window in which all
// of them listened, and only for ports the receiver's filter covers.
func TestPktMergeLabCommonWindow(t *testing.T) {
	type tapDef struct {
		file, label, ip, filter string
		listening               float64
	}
	defs := []tapDef{
		{"s3-pg-02.cap", "pg-02", "10.112.2.4", "port 6432 or port 5000 or port 5001 or port 5432 or port 53", 1797654304.081745735},
		{"s3-pgbouncer-01.cap", "pgbouncer-01", "10.112.2.9", "port 6432 or port 5432 or port 53", 1797654306.137951444},
		{"s3-haproxy-01.cap", "haproxy-01", "10.112.2.10", "port 5000 or port 5001 or port 5432 or port 8008 or port 53", 1797654308.200692445},
		{"s3-patroni-1.cap", "patroni-1", "10.112.2.5", "port 5432 or port 8008", 1797654310.262773571},
		{"s3-patroni-2.cap", "patroni-2", "10.112.2.7", "port 5432 or port 8008", 1797654312.321414822},
		{"s3-patroni-3.cap", "patroni-3", "10.112.2.3", "port 5432 or port 8008", 1797654314.357331282},
	}
	hosts := map[string]pktHost{}
	for ip, n := range pgLabIPs {
		hosts[ip] = pktHost{IP: ip, Name: n}
	}
	load := func(drop func(label string, p *pktPacket) bool) []*pktTap {
		var taps []*pktTap
		for i, f := range defs {
			d := pgLabDecode(t, f.file)
			if drop != nil {
				kept := d.Packets[:0]
				for j := range d.Packets {
					if !drop(f.label, &d.Packets[j]) {
						kept = append(kept, d.Packets[j])
					}
				}
				d.Packets = kept
			}
			taps = append(taps, &pktTap{ID: pktTapIDs(len(defs))[i], Label: f.label, Source: "node", decoded: d,
				Addresses: []string{f.ip}, Filter: f.filter, ListeningAt: f.listening})
		}
		return taps
	}
	misses := func(d *pktDecoded) []string {
		var out []string
		for _, p := range d.Packets {
			for _, is := range p.Issues {
				if strings.HasPrefix(is, "Not seen at") {
					out = append(out, is)
				}
			}
		}
		return out
	}
	if ms := misses(pktMerge(load(nil), hosts)); len(ms) != 0 {
		t.Fatalf("%d false misses on the s3 captures, first: %s", len(ms), ms[0])
	}
	// One frame haproxy-01 sent to patroni-2:8008 dropped from patroni-2's capture,
	// before patroni-3's tap started (outside the common window): not reported. One
	// after it: reported.
	const winStart = 1797654314.357331282
	var early, late *pktPacket
	for _, p := range pgLabDecode(t, "s3-patroni-2.cap").Packets {
		if p.Src == "" || !strings.HasPrefix(p.Src, "10.112.2.10:") || !strings.HasSuffix(p.Dst, ":8008") || p.PayloadLen == 0 {
			continue
		}
		pp := p
		if p.TSUnix < winStart && early == nil {
			early = &pp
		}
		if p.TSUnix > winStart+1 && late == nil {
			late = &pp
		}
	}
	if early == nil || late == nil {
		t.Fatal("no haproxy → patroni-2 check before and after the common window")
	}
	ms := misses(pktMerge(load(func(label string, p *pktPacket) bool {
		return label == "patroni-2" && (p.No == early.No || p.No == late.No)
	}), hosts))
	if len(ms) != 1 || !strings.Contains(ms[0], "Not seen at patroni-2") {
		t.Fatalf("misses %v: want exactly the one inside the common window", ms)
	}
	// The receiver's filter.
	tp := &pktTap{Filter: "(port 5432 or port 8008) and (host 10.112.2.5)"}
	for _, c := range []struct {
		src, dst string
		want     bool
	}{{"10.112.2.10:4000", "10.112.2.5:8008", true}, {"10.112.2.7:5000", "10.112.2.5:2379", false}} {
		if got := pktTapCovers(tp, &pktPacket{Src: c.src, Dst: c.dst}); got != c.want {
			t.Errorf("covers %s → %s = %v", c.src, c.dst, got)
		}
	}
	if !pktTapCovers(&pktTap{Filter: "not port 22"}, &pktPacket{Src: "a:1", Dst: "b:2"}) {
		t.Error("a negated filter must not restrict")
	}
}

// HAProxy closes each Patroni REST check with RST once it has the answer: expected, not an
// error (the PostgreSQL lab, s3 at haproxy-01).
func TestPktPGLabHAProxyCheckResetIsExpected(t *testing.T) {
	b, err := os.ReadFile("testdata/packets-lab/postgresql/s3-haproxy-01.cap")
	if err != nil {
		t.Fatal(err)
	}
	d, err := pktDecode(b, pktDecodeOpts{ServerPort: 5432, Engine: pktEnginePostgres, PortRoles: pktKnownPortRoles()})
	if err != nil {
		t.Fatal(err)
	}
	checks, bad := 0, 0
	for _, p := range d.Packets {
		if !strings.HasSuffix(p.Dst, ":8008") || !strings.Contains(p.Info, "RST") {
			continue
		}
		checks++
		if p.hasIssue("TCP reset") && p.Expected == "" {
			bad++
		}
	}
	if checks == 0 {
		t.Skip("no check resets in this capture")
	}
	if bad != 0 {
		t.Errorf("%d of %d check resets still count as errors", bad, checks)
	}
	t.Logf("%d check resets, all expected", checks)
}
