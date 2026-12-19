package main

import (
	"math"
	"os"
	"strings"
	"testing"
)

// pktLabModel reads one of the lab runs (testdata/packets-lab/mysql-ldap) as three taps
// merged, the way a path capture of ps-02, ps-01 and intranet-01 is read.
func pktLabModel(t *testing.T, prefix string) *pktModel {
	t.Helper()
	taps := pktLabTaps(t, prefix, "node")
	names := map[string]string{"10.112.1.2": "intranet-01", "10.112.1.3": "ps-01", "10.112.1.4": "ps-02"}
	hosts := map[string]pktHost{}
	for ip, n := range names {
		hosts[ip] = pktHost{IP: ip, Name: n}
	}
	d := pktMerge(taps, hosts)
	tapOf := map[string]string{}
	for _, tp := range taps {
		for _, ip := range tp.Addresses {
			tapOf[ip] = tp.ID
		}
	}
	return pktBuildModel(pktModelIn{D: d, Names: names, TapOf: tapOf, Taps: len(taps)})
}

// chainAt is the chain that starts nearest ms after the capture's first frame.
func chainAt(m *pktModel, ms float64) *pktChain {
	t0 := m.in.D.Packets[0].TSUnix
	var best *pktChain
	for _, c := range m.Chains {
		if best == nil || math.Abs((c.Start-t0)*1000-ms) < math.Abs((best.Start-t0)*1000-ms) {
			best = c
		}
	}
	return best
}

func pktFindingOf(fs []pktFinding, kind string) *pktFinding {
	for i := range fs {
		if fs[i].Kind == kind {
			return &fs[i]
		}
	}
	return nil
}

// The slow login (appendix A of the spec): 200 ms of delay on intranet-01, login without
// TLS, 1,811 ms in all.
func TestPktChainSlowLogin(t *testing.T) {
	m := pktLabModel(t, "slow")
	c := chainAt(m, 0)
	if c.Kind != "login" || c.User != "testuser01" || c.Outcome != "ok" {
		t.Fatalf("first chain %q: kind %s user %q outcome %s", c.Label, c.Kind, c.User, c.Outcome)
	}
	if c.DurMS < 1805 || c.DurMS > 1815 {
		t.Fatalf("login took %.1f ms, want about 1,811", c.DurMS)
	}
	// The MySQL auth exchange holds the LDAP and DNS exchanges ps-01 made to intranet-01.
	root := m.Exchanges[c.Root]
	auth := m.authOf(root)
	if auth == nil || auth.User != "testuser01" {
		t.Fatalf("no auth exchange for testuser01 under %q", root.Label)
	}
	var binds, searches, lookups int
	for _, id := range m.subtree(auth.ID)[1:] {
		x := m.Exchanges[id]
		if m.name(x.Client) != "ps-01" || m.name(x.Server) != "intranet-01" {
			continue
		}
		switch {
		case x.Kind == "lookup":
			lookups++
		case strings.HasPrefix(x.Label, "LDAP bind"):
			binds++
		case strings.HasPrefix(x.Label, "LDAP search"):
			searches++
		}
	}
	if binds != 2 || searches != 2 || lookups != 2 {
		t.Fatalf("under the auth: %d binds, %d searches, %d lookups; want 2, 2, 2", binds, searches, lookups)
	}
	// The client's own lookup of ps-01 is named by the address its SYN went to.
	var clientLookup *pktExchange
	for _, id := range c.members {
		if x := m.Exchanges[id]; x.Kind == "lookup" && m.name(x.Client) == "ps-02" {
			clientLookup = x
		}
	}
	if clientLookup == nil || clientLookup.Link == nil || clientLookup.Link.Rule != "named: DNS answer" {
		t.Fatalf("the client's DNS lookup is not linked by its answer: %+v", clientLookup)
	}

	d := m.chainDetail(c.ID, map[string]float64{"intranet-01": 200})
	top := d.Time.Buckets[0]
	if top.Kind != "waiting" || top.Host != "intranet-01" || top.Pct < 99.7 || top.Pct > 99.9 {
		t.Fatalf("top bucket %+v, want waiting on intranet-01 at about 99.8 %%", top)
	}
	if !strings.HasPrefix(d.Time.Sentence, "99.8 % of this login was spent waiting on intranet-01") ||
		!strings.Contains(d.Time.Sentence, "includes the 200 ms delay set on intranet-01") {
		t.Fatalf("sentence %q", d.Time.Sentence)
	}
	sum := 0.0
	for _, b := range d.Time.Buckets {
		sum += b.MS
	}
	if math.Abs(sum-d.Time.TotalMS) > 0.01 {
		t.Fatalf("buckets add up to %.3f ms of %.3f", sum, d.Time.TotalMS)
	}
	rts := map[string]int{}
	for _, r := range d.RoundTrips {
		rts[r.A+"|"+r.B] = r.Sequential
	}
	if rts["ps-01|intranet-01"] != 8 || rts["ps-02|intranet-01"] != 1 {
		t.Fatalf("round trips %v; want ps-01 ↔ intranet-01 8 and the client's lookup 1", rts)
	}
	for _, k := range []string{"time-in-dependency", "chatty", "secret-clear", "slow-first-byte"} {
		if pktFindingOf(d.Findings, k) == nil {
			t.Errorf("no %s finding; findings: %+v", k, d.Findings)
		}
	}
	// "ps-01 waited 1,607 ms on intranet-01 and used 2 ms itself" (8.2).
	for _, n := range d.Time.Nodes {
		if n.Exchange == auth.ID {
			if n.DeeperMS["intranet-01"] < 1600 || n.SelfMS > 5 {
				t.Fatalf("auth split %+v", n)
			}
		}
	}
}

// The three-tap run without delay: a login over TLS, a wrong password, a user MySQL does
// not know, a client without the clear-text plugin, a login without TLS.
func TestPktChainLoginRun(t *testing.T) {
	m := pktLabModel(t, "login")
	if len(m.Chains) != 5 {
		for _, c := range m.Chains {
			t.Logf("chain %d %q at %.1f", c.ID, c.Label, c.Start)
		}
		t.Fatalf("%d chains, want the 5 logins", len(m.Chains))
	}

	// Login over TLS: the server's host-name check (PTR, then the forward lookup) sits
	// in the connection; the client's 3.4 ms between SSLRequest and ClientHello is said.
	first := chainAt(m, 0)
	ptr := 0
	for _, id := range first.members {
		if x := m.Exchanges[id]; x.Link != nil && (x.Link.Rule == "protocol: host-name check" || x.Link.Rule == "named: PTR answer") {
			ptr++
		}
	}
	if ptr != 2 {
		t.Fatalf("%d host-name check lookups linked, want the PTR and its forward lookup", ptr)
	}
	d := m.chainDetail(first.ID, nil)
	if f := pktFindingOf(d.Findings, "client-delay"); f == nil || !strings.Contains(f.Text, "SSLRequest") || !strings.Contains(f.Text, "ClientHello") {
		t.Fatalf("client-delay finding: %+v", f)
	}
	if d.Chain.DurMS < 7 || d.Chain.DurMS > 7.6 {
		t.Fatalf("TLS login took %.2f ms, want 7.3", d.Chain.DurMS)
	}

	// The wrong password, about 2.03 s in: the client sees an encrypted close; the reason
	// is LDAP's 49 on the bind as the user.
	wrong := chainAt(m, 2015)
	if wrong.Outcome != "error" {
		t.Fatalf("wrong-password login outcome %s", wrong.Outcome)
	}
	d = m.chainDetail(wrong.ID, nil)
	f := pktFindingOf(d.Findings, "reason-elsewhere")
	if f == nil || !strings.Contains(f.Text, "49 invalidCredentials") || !strings.Contains(f.Text, "uid=testuser01") {
		t.Fatalf("reason-elsewhere finding: %+v (all: %+v)", f, d.Findings)
	}
	if len(f.Exchanges) != 2 || m.Exchanges[f.Exchanges[1]].ErrCode != "49" || len(f.Frames) == 0 {
		t.Fatalf("finding evidence %+v", f)
	}

	// A user MySQL does not know: refused without asking the directory.
	unknown := chainAt(m, 4038)
	d = m.chainDetail(unknown.ID, nil)
	if f := pktFindingOf(d.Findings, "no-dependency"); f == nil || !strings.Contains(f.Text, "without asking LDAP") {
		t.Fatalf("no-dependency finding: %+v", d.Findings)
	}
	// The client that could not continue closed the login itself: no blame on the server.
	noPlugin := chainAt(m, 6063)
	d = m.chainDetail(noPlugin.ID, nil)
	if pktFindingOf(d.Findings, "no-dependency") != nil || pktFindingOf(d.Findings, "reason-elsewhere") != nil {
		t.Fatalf("client-closed login blamed on the server: %+v", d.Findings)
	}
	if a := m.authOf(m.Exchanges[noPlugin.Root]); a == nil || a.ErrClass != "closed by client" {
		t.Fatalf("auth of the client-closed login: %+v", a)
	}

	// The pooled LDAP connection of one login is closed at the start of the next: its
	// unbind lands in the next login, not in its own.
	plain := chainAt(m, 8088)
	unbinds := 0
	for _, id := range plain.members {
		x := m.Exchanges[id]
		if x.Label == "LDAP unbind" && x.Link != nil {
			unbinds++
		}
	}
	if unbinds != 1 {
		t.Fatalf("%d pooled unbinds linked into the plain login, want 1", unbinds)
	}
	// Every exchange in a chain, every message in an exchange.
	for _, msg := range m.Messages {
		if msg.Exchange < 0 {
			t.Fatalf("message %d (%s) belongs to no exchange", msg.ID, msg.Label)
		}
	}
}

// A capture of one node is read the same way, without sightings: ps-01's own tap.
func TestPktChainOneTap(t *testing.T) {
	buf, err := os.ReadFile("testdata/packets-lab/mysql-ldap/login-server-ps-01.cap")
	if err != nil {
		t.Skip(err)
	}
	d, _ := pktDecode(buf, pktDecodeOpts{ServerPort: 3306, Engine: pktEngineMySQL})
	m := pktBuildModel(pktModelIn{D: d})
	logins := 0
	for _, c := range m.Chains {
		if c.Kind == "login" {
			logins++
		}
		det := m.chainDetail(c.ID, nil)
		for _, b := range det.Time.Buckets {
			if b.Kind == "unknown" {
				t.Fatalf("one tap: an unknown bucket in %q", c.Label)
			}
		}
	}
	if logins != 5 {
		t.Fatalf("%d logins from the server's tap alone, want 5", logins)
	}
	// Frames are numbered as they always were: the model does not renumber.
	for i := range d.Packets {
		if d.Packets[i].No != i+1 {
			t.Fatal("frames renumbered")
		}
	}
}

// pktFake is a hand-built frame for rule tests.
type pktFake struct {
	ms               float64
	stream           int
	c2s              bool
	src, dst         string
	proto, info, cmd string
	status           string
	errCode          int
	errState         string
	flags            string
}

// pktFakeModel builds a model from hand-built frames; users names each stream's user.
func pktFakeModel(frames []pktFake, users map[int]string) *pktModel {
	d := &pktDecoded{}
	streams := map[int]*pktStream{}
	for i, f := range frames {
		p := pktPacket{No: i + 1, TSUnix: 1000 + f.ms/1000, Stream: f.stream, Src: f.src, Dst: f.dst, Proto: f.proto,
			Info: f.info, Command: f.cmd, Status: f.status, ErrCode: f.errCode, ErrState: f.errState, Flags: f.flags, FrameLen: 100}
		if p.Flags == "" {
			p.Flags, p.PayloadLen = "ACK,PSH", 40
		}
		if f.stream >= 0 {
			p.Dir = "s2c"
			if f.c2s {
				p.Dir = "c2s"
			}
			st := streams[f.stream]
			if st == nil {
				st = &pktStream{Index: f.stream, Client: f.src, Server: f.dst, User: users[f.stream]}
				if !f.c2s {
					st.Client, st.Server = f.dst, f.src
				}
				switch f.proto {
				case "MySQL":
					st.Role, st.RoleLabel = pktRoleMySQL, "MySQL"
				case "LDAP":
					st.Role, st.RoleLabel = pktRoleLDAP, "LDAP"
				case "Valkey":
					st.Role, st.RoleLabel = pktRoleValkey, "Valkey"
				}
				streams[f.stream] = st
			}
		}
		d.Packets = append(d.Packets, p)
	}
	for i := 0; i < len(streams); i++ {
		d.Streams = append(d.Streams, *streams[i])
	}
	return pktBuildModel(pktModelIn{D: d})
}

// pktFakeLogin is a MySQL login on one stream: greeting, login request, OK.
func pktFakeLogin(stream int, client string, at, okAt float64, user string) []pktFake {
	srv := "10.0.0.3:3306"
	return []pktFake{
		{ms: at, stream: stream, src: srv, dst: client, proto: "MySQL", info: "Server greeting: 8.4.13-13 (protocol 10)"},
		{ms: at + 1, stream: stream, c2s: true, src: client, dst: srv, proto: "MySQL", info: "Login request: user " + user},
		{ms: okAt, stream: stream, src: srv, dst: client, proto: "MySQL", info: "Login OK", status: "Success"},
	}
}

// pktFakeBind is an LDAP bind from ps-01 on its own stream.
func pktFakeBind(stream int, port string, at float64, dn string) []pktFake {
	cli, srv := "10.0.0.3:"+port, "10.0.0.2:389"
	return []pktFake{
		{ms: at, stream: stream, c2s: true, src: cli, dst: srv, proto: "LDAP", cmd: "bindRequest", info: `bindRequest(1) "` + dn + `" simple — password, 9 bytes, hidden`},
		{ms: at + 1, stream: stream, src: srv, dst: cli, proto: "LDAP", cmd: "bindResponse", info: "bindResponse(1) success (1.0 ms)", status: "Success"},
	}
}

// Two logins waiting on ps-01 at once: a bind that names one of the users goes under
// that login (named); a bind that names neither is placed weakly, with both candidates.
func TestPktLinkWindowCandidates(t *testing.T) {
	var fr []pktFake
	fr = append(fr, pktFakeLogin(0, "10.0.0.4:5000", 0, 50, "alice")...)
	fr = append(fr, pktFakeLogin(1, "10.0.0.5:5001", 2, 52, "bob")...)
	fr = append(fr, pktFakeBind(2, "6000", 10, "uid=bob,ou=People,dc=example,dc=net")...)
	fr = append(fr, pktFakeBind(3, "6001", 20, "uid=carol,ou=People,dc=example,dc=net")...)
	m := pktFakeModel(fr, map[int]string{0: "alice", 1: "bob"})
	var bobBind, carolBind *pktExchange
	for _, x := range m.Exchanges {
		if x.Kind == "connection" && x.Stream == 2 {
			bobBind = x
		}
		if x.Kind == "connection" && x.Stream == 3 {
			carolBind = x
		}
	}
	if bobBind.Link == nil || bobBind.Link.Rule != "named" || bobBind.Link.Strength != "strong" || len(bobBind.Link.Candidates) != 2 {
		t.Fatalf("bob's bind link %+v", bobBind.Link)
	}
	if p := m.Exchanges[bobBind.Parent]; p.Kind != "auth" || p.User != "bob" {
		t.Fatalf("bob's bind is under %q", p.Label)
	}
	if carolBind.Link == nil || carolBind.Link.Strength != "weak" || carolBind.Link.Rule != "window only" || len(carolBind.Link.Candidates) != 2 {
		t.Fatalf("carol's bind link %+v", carolBind.Link)
	}
	weak := 0
	for _, c := range m.Chains {
		weak += c.WeakLinks
	}
	if weak != 1 {
		t.Fatalf("%d weak links counted on chains, want 1", weak)
	}
}

// A bind outside any login stays a chain of its own; one inside the only login is
// linked strongly by the window.
func TestPktLinkWindowSingle(t *testing.T) {
	var fr []pktFake
	fr = append(fr, pktFakeLogin(0, "10.0.0.4:5000", 0, 50, "alice")...)
	fr = append(fr, pktFakeBind(1, "6000", 10, "cn=admin,dc=example,dc=net")...)
	fr = append(fr, pktFakeBind(2, "6001", 100, "uid=alice,ou=People,dc=example,dc=net")...)
	m := pktFakeModel(fr, map[int]string{0: "alice"})
	for _, x := range m.Exchanges {
		if x.Kind != "connection" {
			continue
		}
		switch x.Stream {
		case 1:
			if x.Link == nil || x.Link.Rule != "window" || x.Link.Strength != "strong" {
				t.Fatalf("admin bind inside the login: %+v", x.Link)
			}
		case 2:
			if x.Link != nil || x.Parent >= 0 {
				t.Fatalf("a bind after the login was linked: %+v", x.Link)
			}
		}
	}
	if len(m.Chains) != 2 {
		t.Fatalf("%d chains, want the login and the late bind", len(m.Chains))
	}
}

// A Valkey MOVED names the node that owns the slot: the same command sent there is the
// retry it caused.
func TestPktLinkMoved(t *testing.T) {
	c1, n1, n2 := "10.0.0.9:7000", "10.0.0.5:6379", "10.0.0.6:6379"
	c2 := "10.0.0.9:7001"
	fr := []pktFake{
		{ms: 0, stream: 0, c2s: true, src: c1, dst: n1, proto: "Valkey", cmd: "GET", info: "GET user:1"},
		{ms: 1, stream: 0, src: n1, dst: c1, proto: "Valkey", info: "GET → -MOVED 12182 10.0.0.6:6379", status: "Error MOVED: 12182 10.0.0.6:6379", errState: "MOVED"},
		{ms: 2, stream: 1, c2s: true, src: c2, dst: n2, proto: "Valkey", cmd: "GET", info: "GET user:1"},
		{ms: 3, stream: 1, src: n2, dst: c2, proto: "Valkey", info: `GET → "v" (1.0 ms)`, status: "Success"},
	}
	m := pktFakeModel(fr, nil)
	var moved, retry *pktExchange
	for _, x := range m.Exchanges {
		if x.Kind == "command" && x.Stream == 0 {
			moved = x
		}
		if x.Kind == "command" && x.Stream == 1 {
			retry = x
		}
	}
	if moved.ErrCode != "MOVED" || moved.Outcome != "error" {
		t.Fatalf("MOVED exchange %+v", moved)
	}
	if retry.Parent != moved.ID || retry.Link == nil || retry.Link.Rule != "named: MOVED" {
		t.Fatalf("retry parent %d link %+v, want under %d", retry.Parent, retry.Link, moved.ID)
	}
}

// Engines: what each one's exchanges look like on the sample captures.
func TestPktExchangesEngines(t *testing.T) {
	build := func(name string) *pktModel {
		for _, s := range pktSampleCaptures {
			if s.name == name {
				d, err := pktDecode(s.build(), sampleOpts(s.name))
				if err != nil {
					t.Fatal(err)
				}
				return pktBuildModel(pktModelIn{D: d})
			}
		}
		t.Fatalf("no sample %s", name)
		return nil
	}
	byLabel := func(m *pktModel, prefix string) *pktExchange {
		for _, x := range m.Exchanges {
			if strings.HasPrefix(x.Label, prefix) {
				return x
			}
		}
		t.Fatalf("no exchange labelled %q", prefix)
		return nil
	}

	// PostgreSQL: the auth phase from StartupMessage to ReadyForQuery is one exchange;
	// an extended query (Parse … Sync) to its ReadyForQuery is one; SQLSTATE is the code.
	pg := build("pg-session-errors.pcap")
	auth := byLabel(pg, "Login")
	if auth.Kind != "auth" || auth.Outcome != "ok" || auth.User != "carsim" {
		t.Fatalf("pg auth %+v", auth)
	}
	ext := byLabel(pg, "Parse")
	if len(ext.Messages) != 3 || ext.Outcome != "ok" {
		t.Fatalf("pg extended query: %d messages, outcome %s", len(ext.Messages), ext.Outcome)
	}
	dead := byLabel(pg, "Query: UPDATE branches")
	if dead.Outcome != "error" || dead.ErrCode != "40P01" || dead.DurMS < 1199 {
		t.Fatalf("pg deadlock %+v", dead)
	}

	// MongoDB: saslStart and saslContinue under one auth; a cursor's getMore under its find.
	mg := build("mongo-session-errors.pcap")
	var mauth, find *pktExchange
	for _, x := range mg.Exchanges {
		if x.Kind == "auth" {
			mauth = x
		}
		if x.Command == "find" {
			find = x
		}
	}
	if mauth == nil || len(mauth.Children) != 2 {
		t.Fatalf("mongo auth %+v", mauth)
	}
	if find == nil || len(find.Children) != 1 || mg.Exchanges[find.Children[0]].Command != "getMore" {
		t.Fatalf("mongo find %+v", find)
	}
	if dup := byLabel(mg, "insert"); dup.ErrCode != "11000" {
		t.Fatalf("mongo duplicate key %+v", dup)
	}
	if hello := byLabel(mg, "hello"); !hello.Folded {
		t.Fatal("mongo hello not folded")
	}
	rs := build("mongo-replset.pcap")
	for _, x := range rs.Exchanges {
		if x.Command == "replSetHeartbeat" && !x.Folded {
			t.Fatal("heartbeat not folded")
		}
	}

	// Valkey: a pipeline is one exchange with its commands; MOVED is the error code.
	vk := build("valkey-session-errors.pcap")
	pipe := byLabel(vk, "Pipeline")
	if len(pipe.Parts) < 3 {
		t.Fatalf("pipeline parts %v", pipe.Parts)
	}
	if mv := byLabel(vk, "GET user:{other}:1"); mv.ErrCode != "MOVED" {
		t.Fatalf("MOVED %+v", mv)
	}

	// DNS: a failed name is an error with its rcode; a slow one keeps its time.
	dns := build("net-arp-dns.pcap")
	if nx := byLabel(dns, "DNS A mysql-9.example.net"); nx.Outcome != "error" || nx.ErrCode != "NXDOMAIN" {
		t.Fatalf("NXDOMAIN %+v", nx)
	}
	if slow := byLabel(dns, "DNS A slow.example.net"); math.Abs(slow.DurMS-280) > 1 {
		t.Fatalf("slow lookup %.1f ms", slow.DurMS)
	}

	// TLS: the handshake is one exchange inside the auth phase; what follows is encrypted.
	tl := build("mysql-tls-upgrade.pcap")
	hs := byLabel(tl, "TLS handshake")
	if p := tl.Exchanges[hs.Parent]; p.Kind != "auth" {
		t.Fatalf("TLS handshake under %q", p.Label)
	}
	enc := 0
	for _, x := range tl.Exchanges {
		if x.Outcome == "encrypted" {
			enc++
		}
	}
	if enc == 0 {
		t.Fatal("no encrypted exchange after the handshake")
	}

	// Patroni and etcd: HTTP status decides; 503 is an error.
	pa := build("pg-patroni-cluster.pcap")
	if tx := byLabel(pa, "POST /v3/kv/txn"); tx.Outcome != "error" {
		t.Fatalf("etcd 503 %+v", tx)
	}
	// Every sample builds, and every message lands in an exchange.
	for _, s := range pktSampleCaptures {
		m := build(s.name)
		for _, msg := range m.Messages {
			if msg.Exchange < 0 {
				t.Fatalf("%s: message %d (%s) in no exchange", s.name, msg.ID, msg.Label)
			}
		}
		for _, c := range m.Chains {
			m.chainDetail(c.ID, nil)
		}
	}
}

// A Valkey pipeline sent as several messages: one exchange, a child per command, each
// with its own reply.
func TestPktValkeyPipelineChildren(t *testing.T) {
	c, n := "10.0.0.9:7000", "10.0.0.5:6379"
	fr := []pktFake{
		{ms: 0, stream: 0, c2s: true, src: c, dst: n, proto: "Valkey", cmd: "SET", info: "SET a ← 1 (1 bytes)"},
		{ms: 0.1, stream: 0, c2s: true, src: c, dst: n, proto: "Valkey", cmd: "GET", info: "GET b"},
		{ms: 0.2, stream: 0, c2s: true, src: c, dst: n, proto: "Valkey", cmd: "INCR", info: "INCR c"},
		{ms: 1, stream: 0, src: n, dst: c, proto: "Valkey", info: "SET → OK", status: "Success"},
		{ms: 1.1, stream: 0, src: n, dst: c, proto: "Valkey", info: "GET → (nil)", status: "Success"},
		{ms: 1.2, stream: 0, src: n, dst: c, proto: "Valkey", info: "INCR → -WRONGTYPE Operation against a key holding the wrong kind of value", status: "Error WRONGTYPE: Operation against a key holding the wrong kind of value", errState: "WRONGTYPE"},
	}
	m := pktFakeModel(fr, nil)
	var pipe *pktExchange
	for _, x := range m.Exchanges {
		if strings.HasPrefix(x.Label, "Pipeline of 3") {
			pipe = x
		}
	}
	if pipe == nil || len(pipe.Children) != 3 {
		t.Fatalf("pipeline %+v", pipe)
	}
	if last := m.Exchanges[pipe.Children[2]]; last.ErrCode != "WRONGTYPE" || pipe.Outcome != "error" {
		t.Fatalf("pipeline outcome %s, last child %+v", pipe.Outcome, last)
	}
}

// Two of the three hosts tapped: the time the directory took is unknown, and the chain
// says to add a tap there.
func TestPktChainNotTapped(t *testing.T) {
	taps := pktLabTaps(t, "slow", "node")[:2]
	names := map[string]string{"10.112.1.2": "intranet-01", "10.112.1.3": "ps-01", "10.112.1.4": "ps-02"}
	d := pktMerge(taps, nil)
	tapOf := map[string]string{"10.112.1.4": taps[0].ID, "10.112.1.3": taps[1].ID}
	m := pktBuildModel(pktModelIn{D: d, Names: names, TapOf: tapOf, Taps: 2})
	det := m.chainDetail(chainAt(m, 0).ID, nil)
	if b := det.Time.Buckets[0]; b.Kind != "unknown" || b.Host != "intranet-01" {
		t.Fatalf("top bucket %+v", b)
	}
	f := pktFindingOf(det.Findings, "not-tapped")
	if f == nil || !strings.Contains(f.Text, "Add a tap on intranet-01") {
		t.Fatalf("not-tapped finding: %+v", det.Findings)
	}
}
