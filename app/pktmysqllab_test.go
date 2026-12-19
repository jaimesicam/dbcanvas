package main

import (
	"encoding/binary"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The MySQL-family packets lab of 2026-12-19 (dbcanvas-notes/packets-lab-2026-12-19/mysql,
// FINDINGS.md): PXC 8.4 behind ProxySQL, async and semi-sync replication, HAProxy, LDAP
// on Samba AD. Addresses: ps-01 .3 (client / LDAP server), repl-1 .4, pxc-2 .5, pxc-3 .6,
// sambaad-01 .7, repl-2 .8, pxc-1 .9, proxysql-01 .10, haproxy-01 .11.
const mysqlLabDir = "testdata/packets-lab/mysql/"

var mysqlLabNames = map[string]string{
	"10.112.3.2": "intranet-01", "10.112.3.3": "ps-01", "10.112.3.4": "repl-1", "10.112.3.5": "pxc-2",
	"10.112.3.6": "pxc-3", "10.112.3.7": "sambaad-01", "10.112.3.8": "repl-2", "10.112.3.9": "pxc-1",
	"10.112.3.10": "proxysql-01", "10.112.3.11": "haproxy-01",
}

func mysqlLabRead(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(mysqlLabDir + name)
	if err != nil {
		t.Skip("lab capture not present: " + err.Error())
	}
	return b
}

// mysqlLabDecode decodes a lab file the way a capture on that node would: the node's own
// server port and roles, plus every well-known port (a path capture).
func mysqlLabDecode(t *testing.T, name string, opts pktDecodeOpts) *pktDecoded {
	t.Helper()
	d, err := pktDecode(mysqlLabRead(t, name), opts)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func mysqlLabKnown() pktDecodeOpts {
	return pktDecodeOpts{PortRoles: pktKnownPortRoles(), NoDefault: true}
}

func mysqlLabModel(d *pktDecoded) *pktModel {
	return pktBuildModel(pktModelIn{D: d, Names: mysqlLabNames})
}

// pcapFrom keeps a pcap's frames from number first on: a capture that starts after a
// connection's handshake.
func pcapFrom(buf []byte, first int) []byte {
	out := append([]byte{}, buf[:24]...)
	pos, n := 24, 0
	for pos+16 <= len(buf) {
		cl := int(binary.LittleEndian.Uint32(buf[pos+8:]))
		n++
		if n >= first {
			out = append(out, buf[pos:pos+16+cl]...)
		}
		pos += 16 + cl
	}
	return out
}

func mysqlLabExchange(m *pktModel, f func(x *pktExchange) bool) []*pktExchange {
	var out []*pktExchange
	for _, x := range m.Exchanges {
		if f(x) {
			out = append(out, x)
		}
	}
	return out
}

// ---------------------------------------------------------------- query attributes

// An 8.4 client to an 8.4 server sends COM_QUERY as 03 00 01 <sql>: CLIENT_QUERY_ATTRIBUTES
// with no parameters. The flag is read from the handshake; without it, the block is
// stripped only when it parses and leaves printable SQL.
func TestPktMySQLLabQueryAttributes(t *testing.T) {
	buf := mysqlLabRead(t, "3-semisync-ps-01.cap")
	d, err := pktDecode(buf, pktDecodeOpts{ServerPort: 3306, Engine: pktEngineMySQL})
	if err != nil {
		t.Fatal(err)
	}
	p := packetNo(d, 15)
	if p == nil || p.Query != "INSERT INTO lab.t(v) VALUES ('S3-semi-1')" || p.Command != "COM_QUERY" {
		t.Fatalf("frame 15: %+v", p)
	}
	if pl := p.PayloadLen; pl < 7 || !strings.Contains(string(buf), "\x03\x00\x01INSERT INTO lab.t(v) VALUES ('S3-semi-1')") {
		t.Fatalf("the fixture no longer carries the query-attributes prefix")
	}
	// The same connection from after its handshake: the flags are unknown, the block
	// is recognised by its shape.
	d2, err := pktDecode(pcapFrom(buf, 13), pktDecodeOpts{ServerPort: 3306, Engine: pktEngineMySQL})
	if err != nil {
		t.Fatal(err)
	}
	if p := packetNo(d2, 1); p == nil || p.Query != "select $$" || p.Command != "COM_QUERY" {
		t.Fatalf("mid-stream query with attributes: %+v", p)
	}
	if p := packetNo(d2, 3); p == nil || p.Query != "INSERT INTO lab.t(v) VALUES ('S3-semi-1')" {
		t.Fatalf("mid-stream insert: %+v", p)
	}
	// Through ProxySQL the flag is not negotiated and the text starts at once.
	px := mysqlLabDecode(t, "1-proxysql-proxysql-01.cap", mysqlLabKnown())
	n := 0
	for _, p := range px.Packets {
		if p.Command == "COM_QUERY" && strings.HasPrefix(p.Query, "SELECT 'A1'") && p.Dir == "c2s" {
			n++
			if p.Query != "SELECT 'A1', v FROM lab.t WHERE id=3" {
				t.Fatalf("ProxySQL query text: %q", p.Query)
			}
		}
	}
	if n != 2 {
		t.Fatalf("SELECT 'A1' seen %d times, want front and back", n)
	}
}

// A query attribute with a value: the block is parsed (types, names, values), not
// guessed, and its count reported.
func TestPktMySQLQueryAttributeBlock(t *testing.T) {
	g := []byte{10}
	g = append(g, "8.4.13"...)
	g = append(g, 0, 7, 0, 0, 0, 'a', 'b', 'c', 'd', 'e', 'f', 'g', 'h', 0)
	caps := uint32(0xf7ff)&^(capCompress|capSSL) | capQueryAttrs | capSessionTrack | 1<<19 | 1<<15 // + plugin auth, secure conn
	g = append(g, byte(caps), byte(caps>>8), 0xff, 0x02, 0x00, byte(caps>>16), byte(caps>>24))
	g = append(g, 21)
	g = append(g, make([]byte, 10)...)
	resp := make([]byte, 32)
	binary.LittleEndian.PutUint32(resp, caps&^capSSL)
	resp = append(resp, "u\x00"...)
	resp = append(resp, 0)
	query := []byte{comQuery, 1, 1, 0x00, 1, 0xfe, 0x00, 5, 't', 'r', 'a', 'c', 'e', 3, 'a', 'b', 'c'}
	query = append(query, "SELECT 1"...)
	b := newPcap(pktLinkEther)
	b.frame(0, c2s(1, 0, tcpSYN, nil))
	b.frame(time.Millisecond, s2c(9000, 2, tcpSYN|tcpACK, nil))
	gp := mysqlPkt(0, g)
	b.frame(2*time.Millisecond, s2c(9001, 2, tcpACK|tcpPSH, gp))
	rp := mysqlPkt(1, resp)
	b.frame(3*time.Millisecond, c2s(2, 9001+uint32(len(gp)), tcpACK|tcpPSH, rp))
	ok := mysqlPkt(2, []byte{0x00, 0, 0, 0x02, 0x00, 0, 0})
	b.frame(4*time.Millisecond, s2c(9001+uint32(len(gp)), 2+uint32(len(rp)), tcpACK|tcpPSH, ok))
	b.frame(5*time.Millisecond, c2s(2+uint32(len(rp)), 9001+uint32(len(gp)+len(ok)), tcpACK|tcpPSH, mysqlPkt(0, query)))
	d := decodeCap(t, b)
	p := packetNo(d, 6)
	if p == nil || p.Query != "SELECT 1" || !strings.Contains(p.Info, "1 query attribute") {
		t.Fatalf("query with one attribute: %+v", p)
	}
}

// ---------------------------------------------------------------- replication

// A dump connection older than the capture is recognised by its events, not decoded as
// OK packets or "joined mid-connection".
func TestPktMySQLLabBinlogMidStream(t *testing.T) {
	d := mysqlLabDecode(t, "3-async-repl-repl-1.cap", pktDecodeOpts{ServerPort: 3306, Engine: pktEngineMySQL})
	if got := infoOf(d, 1); !strings.HasPrefix(got, "Binlog: Heartbeat") {
		t.Fatalf("first frame of the old dump connection: %q", got)
	}
	got := infoOf(d, 23)
	for _, want := range []string{"GTID a52d7d4a-fb60-11f1-b3b8-82fb05f0e385:6", "Query BEGIN (thread 2118)", "Table_map lab.t", "Xid "} {
		if !strings.Contains(got, want) {
			t.Fatalf("frame 23 %q lacks %q", got, want)
		}
	}
	for _, p := range d.Packets {
		if p.Stream == 0 && (strings.Contains(p.Info, "row(s) affected") || strings.Contains(p.Info, "joined mid-connection")) {
			t.Fatalf("frame %d of the dump connection misread: %q", p.No, p.Info)
		}
	}
	// The IO-thread restart: the old connection's ERR 1236 and the RST are expected.
	e, r := packetNo(d, 61), packetNo(d, 62)
	if e.ErrCode != 1236 || e.Expected == "" || r.Expected == "" {
		t.Fatalf("ERR 1236 / RST not marked expected: %+v / %+v", e, r)
	}
	for _, p := range []*pktPacket{e, r} {
		for _, is := range p.Issues {
			if pktSevereIssues[pktIssueKind(is)] || strings.HasPrefix(is, "MySQL error") {
				t.Fatalf("frame %d still reported as a failure: %q", p.No, is)
			}
		}
	}
	if d.Streams[0].Errors != 0 {
		t.Fatalf("old dump connection counts %d errors", d.Streams[0].Errors)
	}
	m := mysqlLabModel(d)
	for _, x := range m.Exchanges {
		if x.Stream == 0 && x.Outcome == "error" {
			t.Fatalf("exchange %q on the old dump connection reads as an error", x.Label)
		}
	}
}

// Semi-sync: events prefixed 0xef <ack_req>, the replica's ACK, and the link from the
// client's commit to its events and from the events to the ACK.
func TestPktMySQLLabSemiSync(t *testing.T) {
	d := mysqlLabDecode(t, "3-semisync-repl-1.cap", pktDecodeOpts{ServerPort: 3306, Engine: pktEngineMySQL})
	if got := infoOf(d, 56); !strings.Contains(got, "Xid ") || !strings.Contains(got, "end_log_pos 3630, ACK requested") {
		t.Fatalf("semi-sync events: %q", got)
	}
	if p := packetNo(d, 58); p.Command != "SEMISYNC_ACK" || !strings.Contains(p.Info, "binlog.000001:3630") {
		t.Fatalf("semi-sync ACK: %+v", p)
	}
	for _, p := range d.Packets {
		if strings.Contains(p.Info, "Unrecognised") || strings.Contains(p.Info, "event type 0x") {
			t.Fatalf("frame %d: %q", p.No, p.Info)
		}
	}
	m := mysqlLabModel(d)
	commit := func(v string) *pktExchange {
		xs := mysqlLabExchange(m, func(x *pktExchange) bool { return x.Label == "Query: INSERT INTO lab.t(v) VALUES ('"+v+"')" })
		if len(xs) != 1 {
			t.Fatalf("%s: %d exchanges", v, len(xs))
		}
		return xs[0]
	}
	reWait := regexp.MustCompile(`waited ([0-9.]+) ms for the semi-sync ACK from repl-2`)
	for v, lo := range map[string]float64{"S3-semi-1": 0.05, "S3-semi-delayed": 195} {
		c := commit(v)
		var ev *pktExchange
		for _, id := range c.Children {
			if x := m.Exchanges[id]; x.Link != nil && x.Link.Rule == "named: binlog thread id" {
				ev = x
			}
		}
		if ev == nil {
			t.Fatalf("%s: no binlog event linked under the commit", v)
		}
		acked := false
		for _, id := range ev.Children {
			if x := m.Exchanges[id]; x.Link != nil && x.Link.Rule == "named: semi-sync ACK position" {
				acked = true
			}
		}
		if !acked {
			t.Fatalf("%s: ACK not linked under its events", v)
		}
		s := reWait.FindStringSubmatch(c.Note)
		if s == nil {
			t.Fatalf("%s: note %q", v, c.Note)
		}
		if w, _ := strconv.ParseFloat(s[1], 64); w < lo || w > lo+15 {
			t.Fatalf("%s: waited %.3f ms", v, w)
		}
	}
}

// ---------------------------------------------------------------- Galera

// 4567 never goes to the MySQL decoder, even when the caller declares only 3306; the
// write-set is framed and linked to the client's statement by conn_id.
func TestPktMySQLLabGalera(t *testing.T) {
	d := mysqlLabDecode(t, "2-galera-commit-pxc-1.cap", pktDecodeOpts{ServerPort: 3306, Engine: pktEngineMySQL,
		PortRoles: map[int]string{3306: pktRoleMySQL}})
	ws := 0
	for _, p := range d.Packets {
		if strings.HasSuffix(p.Src, ":4567") || strings.HasSuffix(p.Dst, ":4567") {
			if p.Proto == "MySQL" {
				t.Fatalf("frame %d on 4567 decoded as MySQL: %q", p.No, p.Info)
			}
			if strings.Contains(p.Info, "not at a message boundary") {
				t.Fatalf("frame %d mis-framed: %q", p.No, p.Info)
			}
			if strings.Contains(p.Info, "Write-set: conn_id 166, trx 3613, last_seen 1753") {
				ws++
			}
		}
	}
	if ws != 2 {
		t.Fatalf("write-set of S2-autocommit seen %d times, want one per peer (2)", ws)
	}
	m := mysqlLabModel(d)
	ins := mysqlLabExchange(m, func(x *pktExchange) bool {
		return x.Label == "Query: INSERT INTO lab.t(v) VALUES ('S2-autocommit')"
	})
	if len(ins) != 1 {
		t.Fatalf("INSERT exchanges: %d", len(ins))
	}
	linked := 0
	for _, id := range ins[0].Children {
		if x := m.Exchanges[id]; x.Link != nil && x.Link.Rule == "named: write-set conn_id" {
			linked++
		}
	}
	if linked != 2 {
		t.Fatalf("write-sets linked under the INSERT: %d", linked)
	}
	// Keepalives (empty USER, GAP) are folded.
	gal, folded := 0, 0
	for _, x := range m.Exchanges {
		if strings.HasPrefix(x.Proto, "Galera") && x.Kind == "push" {
			gal++
			if x.Folded {
				folded++
			}
		}
	}
	if gal == 0 || folded*100 < gal*95 {
		t.Fatalf("Galera exchanges folded: %d of %d", folded, gal)
	}

	// A slice of the flow-control run, joined mid-stream: framed, FC STOP named.
	d2 := mysqlLabDecode(t, "2-galera-netem-fc-pxc-1-slice.cap", pktDecodeOpts{ServerPort: 3306, Engine: pktEngineMySQL})
	stops, bad, gcs := 0, 0, 0
	for _, p := range d2.Packets {
		if p.Proto != "Galera/GCS" {
			continue
		}
		gcs++
		if p.Command == "FC_STOP" {
			stops++
		}
		if strings.Contains(p.Info, "not at a message boundary") {
			bad++
		}
	}
	if stops == 0 || bad > 4 || gcs < 500 {
		t.Fatalf("flow-control slice: %d GCS frames, %d STOP, %d unframed", gcs, stops, bad)
	}
	// Flow control read as pauses: a STOP repeated within a pause is not flagged again,
	// a CONT says how long its member held replication, and senders carry their address.
	flagged, pauses, named := 0, 0, 0
	for _, p := range d2.Packets {
		if p.hasIssue("Galera flow control STOP") {
			flagged++
		}
		if p.Command == "FC_CONT" && strings.Contains(p.Info, "replication paused") {
			pauses++
		}
		if strings.Contains(p.Info, "(10.") {
			named++
		}
	}
	if flagged == 0 || flagged > stops || pauses == 0 || pauses > flagged || named == 0 {
		t.Errorf("flow control: %d of %d STOPs flagged, %d pauses measured, %d senders with an address", flagged, stops, pauses, named)
	}
	t.Logf("flow control: %d of %d STOPs flagged, %d pauses measured", flagged, stops, pauses)
}

// ---------------------------------------------------------------- proxies

// ProxySQL multiplexing: each backend statement under the client statement with the
// same text, whichever backend connection carried it (FINDINGS section 1).
func TestPktMySQLLabProxySQL(t *testing.T) {
	d := mysqlLabDecode(t, "1-proxysql-proxysql-01.cap", mysqlLabKnown())
	m := mysqlLabModel(d)
	want := map[string]string{"'A1'": "pxc-2", "'A2'": "pxc-3", "'A3'": "pxc-1", "'B1'": "pxc-1",
		"'C1'": "pxc-2", "'B2'": "pxc-2", "'C2'": "pxc-1", "'D1'": "pxc-1"}
	for tag, backend := range want {
		fronts := mysqlLabExchange(m, func(x *pktExchange) bool {
			return x.Kind == "command" && strings.Contains(x.Label, tag) && pktPortOf(x.Server) == 6033
		})
		if len(fronts) != 1 {
			t.Fatalf("%s: %d front statements", tag, len(fronts))
		}
		var back *pktExchange
		for _, id := range fronts[0].Children {
			if x := m.Exchanges[id]; x.Link != nil && x.Link.Rule == "named: statement text" {
				back = x
			}
		}
		if back == nil || m.name(back.Server) != backend {
			t.Fatalf("%s: backend %v, want %s", tag, back, backend)
		}
	}
	// pxc-3's OK to BEGIN carries session-state tracking; it is read as such, not as text.
	for _, p := range d.Packets {
		if p.Query == "BEGIN" && p.Dir == "s2c" && strings.HasPrefix(p.Src, "10.112.3.6:") {
			if !strings.Contains(p.Info, "transaction state") {
				t.Fatalf("BEGIN's OK: %q", p.Info)
			}
		}
		if p.Query == "select $$" && p.Dir == "s2c" && (p.ErrCode != 1054 || p.Expected == "") {
			t.Fatalf("ProxySQL's answer to the client's probe: %+v", p)
		}
	}
}

// ProxySQL's own statements: COM_CHANGE_USER re-enters authentication (it was read as
// EOF, an unrecognised payload and a one-column result set), KILL QUERY is named.
func TestPktMySQLLabProxySQLOwnStatements(t *testing.T) {
	d := mysqlLabDecode(t, "7-pxc-member-stop-proxysql-01.cap", mysqlLabKnown())
	changes, oks := 0, 0
	for _, p := range d.Packets {
		if p.Command == "COM_CHANGE_USER" && p.Dir == "c2s" {
			changes++
			if len(p.Secrets) == 0 {
				t.Fatalf("change user frame %d carries no secret mark", p.No)
			}
		}
		if p.Info == "Change user OK" {
			oks++
		}
		if strings.Contains(p.Info, "Unrecognised client payload") {
			t.Fatalf("frame %d: %q", p.No, p.Info)
		}
	}
	if changes != 2 || oks != 2 {
		t.Fatalf("COM_CHANGE_USER %d, OK %d; want 2 and 2", changes, oks)
	}
	// SYN answered by RST is refused, not also unanswered.
	for _, p := range d.Packets {
		if p.hasIssue("Connection attempt unanswered") {
			t.Fatalf("frame %d: refused connection also reported unanswered", p.No)
		}
	}

	k := mysqlLabDecode(t, "7-proxysql-query-timeout-proxysql-01.cap", mysqlLabKnown())
	found := false
	for _, p := range k.Packets {
		if p.Query == "KILL QUERY 127" && strings.Contains(p.Info, "ends the statement running on server thread 127") {
			found = true
		}
	}
	if !found {
		t.Fatal("KILL QUERY 127 not named")
	}
	m := mysqlLabModel(k)
	kill := mysqlLabExchange(m, func(x *pktExchange) bool { return strings.HasPrefix(x.Label, "Query: KILL QUERY 127") })
	if len(kill) != 1 {
		t.Fatalf("KILL exchanges: %d", len(kill))
	}
	root := kill[0]
	for root.Parent >= 0 {
		root = m.Exchanges[root.Parent]
	}
	if !strings.Contains(root.Label, "ps-01 → proxysql-01") {
		t.Fatalf("KILL's chain starts at %q, want the client's connection", root.Label)
	}
}

// HAProxy: the front port is recognised as MySQL by its greeting, the backend connection
// is linked by the relayed greeting, statements by their text, and the 9200 checks are
// labelled and folded.
func TestPktMySQLLabHAProxy(t *testing.T) {
	d := mysqlLabDecode(t, "4-haproxy-haproxy-01.cap", mysqlLabKnown())
	checks := 0
	for _, s := range d.Streams {
		if pktPortOf(s.Server) == mysqlCheckPort {
			checks++
			if s.Role != pktRoleMySQLCheck {
				t.Fatalf("9200 stream role %q", s.Role)
			}
		}
		if p := pktPortOf(s.Server); (p == 5000 || p == 5001) && s.Role != pktRoleMySQL {
			t.Fatalf("front stream %s role %q", s.Server, s.Role)
		}
	}
	if checks < 40 {
		t.Fatalf("health-check connections: %d", checks)
	}
	for _, p := range d.Packets {
		if p.Proto == "HTTP/check" && p.Dir == "c2s" && p.PayloadLen > 0 && !strings.HasPrefix(p.Info, "Health check GET /") {
			t.Fatalf("check request: %q", p.Info)
		}
	}
	m := mysqlLabModel(d)
	relayed, text := 0, 0
	for _, x := range m.Exchanges {
		if x.Link != nil && x.Link.Rule == "named: relayed greeting" {
			relayed++
		}
		if x.Link != nil && x.Link.Rule == "named: statement text" {
			text++
		}
		if x.Proto == "HTTP/check" && x.Kind == "connection" {
			continue
		}
		if x.Proto == "HTTP/check" && x.Kind == "command" && !x.Folded {
			t.Fatalf("health check %q not folded", x.Label)
		}
	}
	if relayed != 2 || text < 6 {
		t.Fatalf("relayed greeting links %d (want 2), statement links %d", relayed, text)
	}
}

// ---------------------------------------------------------------- LDAP on AD

// Samba AD: searchResultReference is decoded and folded, the stale pool's RST is
// expected, and the user's bind (CN=Ad User,…) is named through the search result.
func TestPktMySQLLabLDAPOnAD(t *testing.T) {
	d := mysqlLabDecode(t, "5-ldap-samba-ad-ps-01.cap", mysqlLabKnown())
	if got := infoOf(d, 28); !strings.Contains(got, "3 × searchResRef(2)") || !strings.Contains(got, "searchResDone(2) success, 1 entry, 3 referral(s)") {
		t.Fatalf("AD search answer: %q", got)
	}
	if p := packetNo(d, 17); p.Expected == "" || p.hasIssue("TCP reset") {
		t.Fatalf("stale pooled connection's RST: %+v", p.Issues)
	}
	m := mysqlLabModel(d)
	binds := mysqlLabExchange(m, func(x *pktExchange) bool {
		return x.Proto == "LDAP" && x.Command == "bindRequest" && strings.HasPrefix(x.DN, "CN=Ad User")
	})
	if len(binds) != 3 {
		t.Fatalf("user binds: %d", len(binds))
	}
	for _, b := range binds {
		if b.User != "aduser01" {
			t.Fatalf("bind %q user %q, want aduser01 (from the search result)", b.DN, b.User)
		}
	}
	// The first login (no TLS): its user bind is linked by name, not only by window.
	if l := binds[0].Link; l == nil || l.Rule != "named" {
		t.Fatalf("first user bind link: %+v", l)
	}
}

// The wrong password on AD: MySQL answers a bare 1045; the reason (data 52e, wrong
// password) is only in the directory's reply, and the login and the finding carry it.
// On OpenLDAP (mysql-ldap lab) there is no sub-code: the login names the refusing bind.
func TestPktMySQLLabLDAPReason(t *testing.T) {
	d := mysqlLabDecode(t, "5-ldap-samba-ad-ps-01.cap", mysqlLabKnown())
	m := mysqlLabModel(d)
	auths := mysqlLabExchange(m, func(x *pktExchange) bool {
		return x.Proto == "MySQL" && x.Kind == "auth" && x.ErrCode == "1045"
	})
	if len(auths) != 1 {
		t.Fatalf("refused logins: %d", len(auths))
	}
	a := auths[0]
	if !strings.Contains(a.Note, "The directory (sambaad-01) refused the bind as CN=Ad User,CN=Users,DC=example,DC=net: LDAP 49, AD data 52e = invalid credentials (wrong password)") {
		t.Fatalf("login note: %q", a.Note)
	}
	f := pktFindingOf(m.chainDetail(a.Chain, nil).Findings, "reason-elsewhere")
	if f == nil || !strings.HasSuffix(f.Text, "The directory's reason: AD data 52e = invalid credentials (wrong password).") {
		t.Fatalf("reason-elsewhere: %+v", f)
	}
	// The successful logins carry no such note.
	for _, x := range m.Exchanges {
		if x.Kind == "auth" && x.Outcome != "error" && strings.Contains(x.Note, "refused the bind") {
			t.Fatalf("successful login %q noted as refused", x.Label)
		}
	}
	for code, want := range map[string]string{"data 525,": "user not found", "data 775,": "account locked out",
		"data 773,": "user must reset password", "data 532,": "password expired", "data 533,": "account disabled",
		"data 701,": "account expired", "data 530,": "logon not permitted at this time", "data 531,": "logon not permitted at this workstation"} {
		if got := ldapADSubcode("80090308: LdapErr: DSID-0C0903A9, comment: AcceptSecurityContext error, " + code + " v1db1"); !strings.HasSuffix(got, want) {
			t.Errorf("%s: %q", code, got)
		}
	}

	ol := pktLabModel(t, "login")
	wrong := chainAt(ol, 2015)
	wa := ol.authOf(ol.Exchanges[wrong.Root])
	if wa == nil || !strings.Contains(wa.Note, "refused the bind as uid=testuser01") || !strings.Contains(wa.Note, ": LDAP 49;") ||
		strings.Contains(wa.Note, "AD data") {
		t.Fatalf("OpenLDAP wrong password, login note: %+v", wa)
	}
}

// KILL QUERY 127 (ProxySQL's query timeout, FINDINGS 7a) under the statement it ended:
// weakly by window (the pooled connection's greeting is older than the capture), and by
// name when the greeting saying "connection id 127" is there.
func TestPktMySQLLabKillTarget(t *testing.T) {
	check := func(m *pktModel, rule, strength string) {
		t.Helper()
		kill := mysqlLabExchange(m, func(x *pktExchange) bool { return strings.HasPrefix(x.Label, "Query: KILL QUERY 127") })
		if len(kill) != 1 {
			t.Fatalf("KILL exchanges: %d", len(kill))
		}
		conn := m.Exchanges[kill[0].Parent]
		if conn.Kind != "connection" || conn.Link == nil || conn.Link.Rule != rule || conn.Link.Strength != strength {
			t.Fatalf("KILL's connection %q link %+v, want %s/%s", conn.Label, conn.Link, rule, strength)
		}
		target := m.Exchanges[conn.Parent]
		if target.Label != "Query: SELECT 'S7-timeout', SLEEP(5)" || m.name(target.Server) != "pxc-1" ||
			!strings.Contains(target.Note, "KILL QUERY 127 from proxysql-01") || !strings.Contains(target.Note, "SLEEP() returns 1") {
			t.Fatalf("KILL target %q on %s, note %q", target.Label, m.name(target.Server), target.Note)
		}
		root := target
		for root.Parent >= 0 {
			root = m.Exchanges[root.Parent]
		}
		if !strings.Contains(root.Label, "ps-01 → proxysql-01") {
			t.Fatalf("KILL's chain starts at %q, want the client's connection", root.Label)
		}
	}
	d := mysqlLabDecode(t, "7-proxysql-query-timeout-proxysql-01.cap", mysqlLabKnown())
	m := mysqlLabModel(d)
	check(m, "window: KILL target", "weak")

	// The same capture with the pooled connection's greeting (thread 127) present.
	var target *pktExchange
	for _, x := range m.Exchanges {
		if x.Label == "Query: SELECT 'S7-timeout', SLEEP(5)" && m.name(x.Server) == "pxc-1" {
			target = x
		}
	}
	greet := func(id string) *pktModel {
		d := mysqlLabDecode(t, "7-proxysql-query-timeout-proxysql-01.cap", mysqlLabKnown())
		for i := range d.Packets {
			if p := &d.Packets[i]; p.Stream == target.Stream && p.Dir == "s2c" {
				p.Info = "Server greeting: 8.4.13-13.1, connection id " + id
				break
			}
		}
		return mysqlLabModel(d)
	}
	check(greet("127"), "named: KILL thread id", "strong")
	// A greeting with another thread id: that statement is not the KILL's, and nothing
	// else ran on pxc-1 then.
	m = greet("128")
	kill := mysqlLabExchange(m, func(x *pktExchange) bool { return strings.HasPrefix(x.Label, "Query: KILL QUERY 127") })
	if l := m.Exchanges[kill[0].Parent].Link; l != nil && strings.Contains(l.Rule, "KILL") {
		t.Fatalf("KILL linked to thread 128's statement: %+v", l)
	}
}

// ProxySQL answers `select @@version_comment limit 1` and the client's `select $$`
// probe itself (FINDINGS section 1): those front statements say so; the statements it
// forwarded do not.
func TestPktMySQLLabProxyLocal(t *testing.T) {
	for file, want := range map[string]int{"1-proxysql-proxysql-01.cap": 8, "7-proxysql-query-timeout-proxysql-01.cap": 2} {
		m := mysqlLabModel(mysqlLabDecode(t, file, mysqlLabKnown()))
		local := 0
		for _, x := range m.Exchanges {
			if x.Kind != "command" || pktPortOf(x.Server) != 6033 {
				continue
			}
			noted := strings.Contains(x.Note, pktProxyLocalNote)
			probe := x.Label == "Query: select @@version_comment limit 1" || x.Label == "Query: select $$"
			if noted != probe {
				t.Errorf("%s: %q noted %v (children %d)", file, x.Label, noted, len(x.Children))
			}
			if noted {
				local++
			}
		}
		if local != want {
			t.Errorf("%s: %d proxy-local answers, want %d", file, local, want)
		}
	}
	// HAProxy in TCP mode relays everything: nothing is local.
	m := mysqlLabModel(mysqlLabDecode(t, "4-haproxy-haproxy-01.cap", mysqlLabKnown()))
	for _, x := range m.Exchanges {
		if strings.Contains(x.Note, pktProxyLocalNote) {
			t.Errorf("HAProxy: %q noted as answered locally", x.Label)
		}
	}
}

// Galera's global seqno is on the wire only in GCS LAST (a member's applied position):
// pxc-2 and pxc-3 report 1921 in cluster c70dfb32 (the cluster GTID's UUID) while
// pxc-1's write-sets around them say last_seen above 2080: the backlog flow control holds.
func TestPktMySQLLabGaleraLastApplied(t *testing.T) {
	d := mysqlLabDecode(t, "2-galera-netem-fc-pxc-1-slice.cap", mysqlLabKnown())
	n := 0
	for _, p := range d.Packets {
		if strings.HasPrefix(p.Info, "GCS LAST") {
			n++
			if !strings.HasPrefix(p.Info, "GCS LAST: applied up to seqno 1921 (cluster c70dfb32)") {
				t.Fatalf("frame %d: %q", p.No, p.Info)
			}
		}
	}
	if n != 2 {
		t.Fatalf("%d GCS LAST messages, want 2", n)
	}
}

// The binary COM_PROCESS_KILL (older connectors) is linked to its target like the text
// KILL: here the lab's KILL QUERY 127 is turned into COM_PROCESS_KILL 127, with the pooled
// connection's greeting present.
func TestPktMySQLLabBinaryKill(t *testing.T) {
	d := mysqlLabDecode(t, "7-proxysql-query-timeout-proxysql-01.cap", mysqlLabKnown())
	m := mysqlLabModel(d)
	var target *pktExchange
	for _, x := range m.Exchanges {
		if x.Label == "Query: SELECT 'S7-timeout', SLEEP(5)" && m.name(x.Server) == "pxc-1" {
			target = x
		}
	}
	if target == nil {
		t.Fatal("no SLEEP statement on pxc-1")
	}
	d = mysqlLabDecode(t, "7-proxysql-query-timeout-proxysql-01.cap", mysqlLabKnown())
	turned := false
	for i := range d.Packets {
		p := &d.Packets[i]
		if p.Stream == target.Stream && p.Dir == "s2c" && strings.HasPrefix(p.Info, "Server greeting") {
			p.Info = "Server greeting: 8.4.13-13.1, connection id 127"
		}
		if p.Command == "COM_QUERY" && strings.HasPrefix(p.Query, "KILL QUERY 127") && !turned {
			p.Command, p.Query, p.Info = "COM_PROCESS_KILL", "-- COM_PROCESS_KILL 127", "Kill (COM_PROCESS_KILL) — ends server thread 127 and its connection"
			turned = true
		}
	}
	if !turned {
		t.Fatal("no KILL QUERY 127 in the capture")
	}
	m = mysqlLabModel(d)
	var kill *pktExchange
	for _, x := range m.Exchanges {
		if m.pktKillText(x) == "KILL CONNECTION 127" {
			kill = x
		}
	}
	if kill == nil {
		t.Fatal("COM_PROCESS_KILL not read as KILL CONNECTION 127")
	}
	conn := m.Exchanges[kill.Parent]
	if conn.Link == nil || !strings.Contains(conn.Link.Rule, "KILL") {
		t.Fatalf("binary KILL's connection not linked: %+v", conn.Link)
	}
	if got := m.Exchanges[conn.Parent]; got.Label != target.Label || !strings.Contains(got.Note, "KILL CONNECTION 127") {
		t.Fatalf("binary KILL under %q, note %q", got.Label, got.Note)
	}
}

// COM_PROCESS_KILL's four bytes are the thread id it ends.
func TestPktMySQLDecodeProcessKill(t *testing.T) {
	p := &pktPacket{}
	c := &pktConn{}
	dir := &pktDirState{greeted: true, synced: true}
	info := pktDecodeClient(p, c, dir, []byte{0x0c, 127, 0, 0, 0}, 0, time.Time{})
	if p.Query != "-- COM_PROCESS_KILL 127" || !strings.Contains(info, "server thread 127") {
		t.Fatalf("query %q info %q", p.Query, info)
	}
}
