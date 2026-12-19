package main

import (
	"os"
	"strings"
	"testing"
)

// The MongoDB lab of 2026-12-19 (dbcanvas-notes/packets-lab-2026-12-19/mongodb), cut to
// the seconds that matter (testdata/packets-lab/mongodb). Stack: a sharded PSMDB 8.0
// (mongos, cfg ×3, rs0..rs2 ×3) and a standalone psm-01 with LDAP and Kerberos. The lab's
// passwords are masked ('*') in these files.

var mongoLabIPs = map[string]string{
	"intranet-01": "10.112.0.2", "psm-01": "10.112.0.3", "psmdb-s1r3": "10.112.0.4", "sambaad-01": "10.112.0.5",
	"psmdb-mongos": "10.112.0.6", "psmdb-s2r2": "10.112.0.7", "psmdb-s1r2": "10.112.0.9", "psmdb-s3r1": "10.112.0.11",
	"psmdb-s2r3": "10.112.0.12", "psmdb-s2r1": "10.112.0.14", "psmdb-s1r1": "10.112.0.16",
}

// mongoLabRoles is the taps' port map: the well-known ports only. The second mongos the
// lab started by hand on 27018 is recognised by its content (mongoLooksLikeMessage).
func mongoLabRoles() map[int]string {
	return pktKnownPortRoles()
}

func mongoLabDecode(t *testing.T, file string) *pktDecoded {
	t.Helper()
	buf, err := os.ReadFile("testdata/packets-lab/mongodb/" + file)
	if err != nil {
		t.Skip("lab captures not present: " + err.Error())
	}
	d, err := pktDecode(buf, pktDecodeOpts{PortRoles: mongoLabRoles(), NoDefault: true})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// mongoLabModel merges a scenario's taps and builds the exchanges model.
func mongoLabModel(t *testing.T, scen string, nodes ...string) *pktModel {
	t.Helper()
	hosts := map[string]pktHost{}
	in := pktModelIn{Names: map[string]string{}, TapOf: map[string]string{}}
	for n, ip := range mongoLabIPs {
		hosts[ip] = pktHost{IP: ip, Name: n}
		in.Names[ip] = n
	}
	var taps []*pktTap
	for i, n := range nodes {
		d := mongoLabDecode(t, scen+"-"+n+".cap")
		tap := &pktTap{ID: pktTapIDs(len(nodes))[i], Label: n, Source: "node", decoded: d, Addresses: []string{mongoLabIPs[n]}}
		taps = append(taps, tap)
		in.TapOf[mongoLabIPs[n]] = tap.ID
	}
	in.D = pktMerge(taps, hosts)
	in.Taps = len(taps)
	return pktBuildModel(in)
}

func mongoLabFind(m *pktModel, kind string, parts ...string) []*pktExchange {
	var out []*pktExchange
	for _, x := range m.Exchanges {
		if kind != "" && x.Kind != kind {
			continue
		}
		ok := true
		for _, p := range parts {
			if !strings.Contains(x.Label, p) && !strings.Contains(x.Client, p) && !strings.Contains(x.Server, p) {
				ok = false
			}
		}
		if ok {
			out = append(out, x)
		}
	}
	return out
}

func mongoLabChildLinks(m *pktModel, x *pktExchange, rule string) []*pktExchange {
	var out []*pktExchange
	for _, c := range x.Children {
		cx := m.Exchanges[c]
		if cx.Link != nil && cx.Link.Rule == rule {
			out = append(out, cx)
		}
	}
	return out
}

// A routed insert: shown with its placement version, session, write concern and the
// client behind mongos; linked to the client's insert by $client.mongos.client, and to the
// oplog batches and the position update that released its w:majority.
func TestPktMongoLabShardedInsert(t *testing.T) {
	m := mongoLabModel(t, "s1-sharded", "psm-01", "psmdb-mongos", "psmdb-s2r1", "psmdb-s2r2", "psmdb-s2r3")
	shard := mongoLabFind(m, "command", "[snappy] insert lab.orders", "10.112.0.14:27017")
	if len(shard) != 1 {
		t.Fatalf("%d routed inserts, want 1", len(shard))
	}
	x := shard[0]
	for _, want := range []string{"shardVersion v(2,0) t(1797654002,19)", "via mongos psmdb-mongos:27017 for client 10.112.0.3:37280",
		"lsid 7e3ee4bd txn 1 stmt 0", "w:majority (implicit default)"} {
		if !strings.Contains(x.Label, want) {
			t.Errorf("routed insert %q lacks %q", x.Label, want)
		}
	}
	if x.Link == nil || x.Link.Rule != "named: $client.mongos.client" || x.Parent < 0 {
		t.Fatalf("routed insert linked by %+v", x.Link)
	}
	if p := m.Exchanges[x.Parent]; p.Client != "10.112.0.3:37280" || !strings.HasPrefix(p.Label, "insert lab.orders") {
		t.Errorf("routed insert under %q from %s, want the client's insert", p.Label, p.Client)
	}
	batches := mongoLabChildLinks(m, x, "named: oplog ts")
	if len(batches) != 2 {
		t.Errorf("%d oplog batches linked to the insert, want 2 (s2r2, s2r3)", len(batches))
	}
	for _, b := range batches {
		if !strings.Contains(b.Label, "insert lab.orders ts(1797654121,1) lsid 7e3ee4bd txn 1 stmt 0") {
			t.Errorf("oplog batch reads %q", b.Label)
		}
	}
	rel := mongoLabChildLinks(m, x, "named: durableOpTime")
	if len(rel) != 1 || m.host(rel[0].Client) != "10.112.0.7" {
		t.Fatalf("w:majority released by %v, want s2r2's replSetUpdatePosition", rel)
	}
	if !strings.Contains(rel[0].Label, "m1 W (1797654121,1) A (1797654115,1) D (1797654121,1)") {
		t.Errorf("position update reads %q", rel[0].Label)
	}
	// Every routed command of the five has its client: none left to the window rule.
	// (A getMore stays under the aggregate that opened its cursor.)
	for _, r := range mongoLabFind(m, "command", "via mongos psmdb-mongos:27017") {
		if strings.Contains(r.Label, "getMore") && r.Parent >= 0 && m.Exchanges[r.Parent].Kind == "command" {
			continue
		}
		if r.Link == nil || r.Link.Rule != "named: $client.mongos.client" {
			t.Errorf("%q linked by %+v", r.Label, r.Link)
		}
	}
	if len(mongoLabFind(m, "command", `comment "s1-targeted"`)) != 2 {
		t.Error("the client's comment is not shown on the client's and the routed find")
	}
}

// An oplog connection older than the capture: its batches arrive without a request, and
// the connection is still recognised as the oplog, its entries decoded.
func TestPktMongoLabOplogMidStream(t *testing.T) {
	d := mongoLabDecode(t, "s1-sharded-psmdb-s2r2.cap")
	oplog, entry := false, false
	for _, s := range d.Streams {
		if s.RoleLabel == "MongoDB/oplog" {
			oplog = true
		}
	}
	for _, p := range d.Packets {
		if strings.Contains(p.Info, "getMore → oplog batch, 1 entry: insert lab.orders ts(1797654121,1) lsid 7e3ee4bd txn 1 stmt 0") {
			entry = true
		}
		if strings.Contains(p.Info, "reply → 0 doc(s) in nextBatch") {
			t.Fatalf("an oplog batch read as an anonymous reply: %s", p.Info)
		}
	}
	if !oplog || !entry {
		t.Errorf("oplog connection recognised %v, insert entry decoded %v", oplog, entry)
	}
}

// StaleConfig, both forms: ok:0 on the read, ok:1 + writeErrors on the write, each with
// the placement versions (v) that differ.
func TestPktMongoLabStaleConfig(t *testing.T) {
	d := mongoLabDecode(t, "s2-staleconfig-psmdb-mongos.cap")
	read, write := false, false
	for _, p := range d.Packets {
		if p.ErrCode != 13388 {
			continue
		}
		if strings.Contains(p.Info, "error 13388 StaleConfig") && strings.Contains(p.Info, "sent v(2,0) t(1797654002,19)") &&
			strings.Contains(p.Info, "shard has v(3,1)") && strings.Contains(p.Info, "shard rs1") {
			read = true
		}
		if strings.Contains(p.Info, "ok:1 with 1 write error(s), first 13388") && strings.Contains(p.Status, "inside ok:1") &&
			strings.Contains(p.Info, "shard has v(0,0)") && len(p.Issues) > 0 {
			write = true
		}
	}
	if !read || !write {
		t.Errorf("StaleConfig as ok:0 %v, inside ok:1 writeErrors %v", read, write)
	}
	// The retry on the new owner carries the new placement version and is linked, like
	// the stale attempt, to the client's find through the second mongos.
	m := mongoLabModel(t, "s2-staleconfig", "psm-01", "psmdb-mongos", "psmdb-s2r1", "psmdb-s3r1")
	tries := mongoLabFind(m, "command", "[snappy] find lab.orders", `comment "s2-stale-find"`)
	if len(tries) != 2 {
		t.Fatalf("%d routed attempts of the stale find, want 2", len(tries))
	}
	for _, x := range tries {
		if x.Link == nil || x.Link.Rule != "named: $client.mongos.client" || !strings.Contains(x.Link.Why, "psmdb-mongos:27018") {
			t.Errorf("%q linked by %+v", x.Label, x.Link)
		}
	}
	if !strings.Contains(tries[0].Label, "v(2,0)") || !strings.Contains(tries[1].Label, "v(3,0)") || tries[0].Outcome != "error" {
		t.Errorf("attempts %q (%s) then %q", tries[0].Label, tries[0].Outcome, tries[1].Label)
	}
}

// Write concern on a replica set: w:majority is released by the first secondary's
// durable report, w:3 by the slower one's applied report.
func TestPktMongoLabWriteConcern(t *testing.T) {
	m := mongoLabModel(t, "s3-writeconcern", "psm-01", "psmdb-s1r1", "psmdb-s1r2", "psmdb-s1r3")
	check := func(comment, host, what string) {
		t.Helper()
		ws := mongoLabFind(m, "command", "insert lab2.t", `"`+comment+`"`)
		if len(ws) == 0 {
			t.Fatalf("no insert %s", comment)
		}
		rel := mongoLabChildLinks(m, ws[0], "named: durableOpTime")
		if len(rel) != 1 || m.host(rel[0].Client) != host || !strings.Contains(rel[0].Link.Why, what) {
			t.Errorf("%s released by %+v, want %s's %s report", comment, rel, host, what)
		}
		if n := len(mongoLabChildLinks(m, ws[0], "named: oplog ts")); n != 2 {
			t.Errorf("%s: %d oplog batches linked, want 2", comment, n)
		}
	}
	check("s3-nodelay-wmaj", "10.112.0.9", "durable")
	check("s3-nodelay-w3", "10.112.0.4", "applied")
	if w1 := mongoLabFind(m, "command", "insert lab2.t", `"s3-nodelay-w1"`); len(w1) == 0 || len(mongoLabChildLinks(m, w1[0], "named: durableOpTime")) != 0 {
		t.Error("a w:1 write was linked to a position update")
	}
}

// A step-down during a w:majority insert: ok:1 with writeConcernError 11602 is an error;
// the next insert, sent directly to the new primary, is refused inside ok:1.
func TestPktMongoLabStepDownErrors(t *testing.T) {
	d := mongoLabDecode(t, "s4a-election-stepdown-psm-01.cap")
	wce, stale := false, false
	for _, p := range d.Packets {
		if p.ErrCode == 11602 && strings.Contains(p.Info, "writeConcernError 11602") {
			for _, is := range p.Issues {
				if strings.Contains(is, "Write concern not satisfied") && strings.Contains(is, "stepped down") {
					wce = true
				}
			}
		}
		if p.ErrCode == 13388 && strings.Contains(p.Status, "inside ok:1") {
			for _, is := range p.Issues {
				if strings.Contains(is, "does not know the collection's sharding state") && strings.Contains(is, "inside an ok:1 reply") {
					stale = true
				}
			}
		}
	}
	if !wce || !stale {
		t.Errorf("11602 writeConcernError flagged %v, 13388 inside ok:1 flagged %v", wce, stale)
	}
}

// Kerberos: the service ticket inside saslStart, the user in the last step, the client's
// TGS exchange under the login, error 52's TCP retry, mongosh's three logins as one, and
// a by-IP login that fails at the KDC before the database sees anything.
func TestPktMongoLabKerberos(t *testing.T) {
	m := mongoLabModel(t, "s6-kerberos", "psmdb-mongos", "psm-01", "sambaad-01", "intranet-01")
	if len(mongoLabFind(m, "command", "saslStart $external — GSSAPI, AP-REQ for mongodb/psm-01.example.net@EXAMPLE.NET")) < 6 {
		t.Error("the AP-REQ's service is not read from saslStart")
	}
	if len(mongoLabFind(m, "command", "saslContinue $external — as kuser01@EXAMPLE.NET")) < 6 {
		t.Error("the principal is not read from the last GSSAPI step")
	}
	logins := mongoLabFind(m, "auth", "Login as kuser01@EXAMPLE.NET")
	tgs := 0
	for _, a := range logins {
		tgs += len(mongoLabChildLinks(m, a, "named: service ticket"))
	}
	if tgs != 1 {
		t.Errorf("%d TGS exchanges under a login, want 1 (the second mongosh used the cached ticket)", tgs)
	}
	fallback := 0
	for _, x := range mongoLabFind(m, "datagram", "AS-REQ") {
		if x.ErrCode == "52" || strings.Contains(x.Label+x.Result+x.Note, "RESPONSE_TOO_BIG") {
			fallback += len(mongoLabChildLinks(m, x, "protocol: KRB error 52"))
		}
	}
	if fallback != 1 {
		t.Errorf("%d TCP retries after KRB_ERR_RESPONSE_TOO_BIG, want 1", fallback)
	}
	same := 0
	for _, x := range m.Exchanges {
		if x.Link != nil && x.Link.Rule == "named: same application" {
			same++
		}
	}
	if same != 4 {
		t.Errorf("%d connections grouped under their mongosh's first login, want 4 (2 per mongosh)", same)
	}
	refused := 0
	for _, x := range m.Exchanges {
		if x.Link != nil && x.Link.Rule == "named: service ticket" && strings.Contains(x.Link.Why, "mongodb/10.112.0.3") {
			if p := m.Exchanges[x.Parent]; p.Kind == "connection" && strings.HasSuffix(p.Server, ":27017") {
				refused++
			}
		}
	}
	if refused != 2 {
		t.Errorf("%d refused TGS-REQs placed on the MongoDB connection that needed them, want 2", refused)
	}
}

// LDAP PLAIN: one mongosh = three connections = three logins, each with its bind, as one
// chain; the user is named, the password never shown.
func TestPktMongoLabLDAPLogins(t *testing.T) {
	m := mongoLabModel(t, "s5-ldap", "psmdb-mongos", "psm-01", "intranet-01")
	logins := mongoLabFind(m, "auth", "Login as mongouser01")
	if len(logins) < 3 {
		t.Fatalf("%d logins as mongouser01, want the user read from PLAIN", len(logins))
	}
	first := logins[0]
	conn := m.Exchanges[first.Parent]
	if n := len(mongoLabChildLinks(m, conn, "named: same application")); n != 2 {
		t.Errorf("%d other connections under mongosh's first login connection, want 2", n)
	}
	for _, p := range m.in.D.Packets {
		if p.Command == "saslStart" && len(p.Secrets) == 0 && strings.Contains(p.Info, "PLAIN") {
			t.Errorf("frame %d: PLAIN saslStart without its password marked secret", p.No)
		}
	}
}
