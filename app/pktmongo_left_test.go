package main

import (
	"strings"
	"testing"
	"time"
)

// A MongoDB connection on a port nobody declared is recognised by its first message; a
// web request, a TLS hello, a MySQL greeting or noise on such a port are not.
func TestMongoContentSniffUnknownPort(t *testing.T) {
	hello := mongoMsg(1, 0, bdoc(bInt32("hello", 1), bStr("$db", "admin")), "")
	if !mongoLooksLikeMessage(hello) {
		t.Error("an OP_MSG hello not recognised")
	}
	for name, b := range map[string][]byte{
		"http":  []byte("GET /primary HTTP/1.1\r\nHost: x\r\n\r\n"),
		"tls":   {0x16, 0x03, 0x01, 0x02, 0x00, 0x01, 0x00, 0x01, 0xfc, 0x03, 0x03, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17},
		"mysql": append([]byte{0x4a, 0, 0, 0, 10}, []byte("8.0.36-28\x00\x01\x02\x03\x04\x05\x06\x07\x08\x09\x0a\x0b\x0c\x0d\x0e\x0f\x10")...),
		"short": hello[:20],
		"flags": append(append([]byte{}, hello[:16]...), append([]byte{0, 0, 0, 0x80}, hello[20:]...)...),
	} {
		if mongoLooksLikeMessage(b) {
			t.Errorf("%s taken for a MongoDB message", name)
		}
	}
	// A decode with no port map entry for 37018: the connection is MongoDB all the same.
	odd := 37018
	b := newPcap(pktLinkEther)
	reply := okReply(1)
	b.frame(0, ethIPv4TCP(cliIP, srvIP, cliPort, odd, 999, 0, tcpSYN, 64240, nil))
	b.frame(time.Millisecond, ethIPv4TCP(srvIP, cliIP, odd, cliPort, 4999, 1000, tcpSYN|tcpACK, 64240, nil))
	b.frame(2*time.Millisecond, ethIPv4TCP(cliIP, srvIP, cliPort, odd, 1000, 5000, tcpACK|tcpPSH, 64240, hello))
	b.frame(3*time.Millisecond, ethIPv4TCP(srvIP, cliIP, odd, cliPort, 5000, 1000+uint32(len(hello)), tcpACK|tcpPSH, 64240, reply))
	d, err := pktDecode(b.buf, pktDecodeOpts{PortRoles: pktKnownPortRoles(), NoDefault: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Streams) != 1 || !strings.HasPrefix(d.Streams[0].RoleLabel, "MongoDB") {
		t.Fatalf("streams %+v, want one MongoDB stream", d.Streams)
	}
	if !strings.HasPrefix(d.Packets[2].Info, "hello") {
		t.Errorf("hello on an undeclared port decoded as %q", d.Packets[2].Info)
	}
}

// s2: the second mongos the lab started on 27018 is decoded without 27018 in the port map.
func TestPktMongoLabSecondMongosByContent(t *testing.T) {
	if _, ok := pktKnownPortRoles()[27018]; ok {
		t.Fatal("27018 is in the port map: this test would prove nothing")
	}
	d := mongoLabDecode(t, "s2-staleconfig-psm-01.cap")
	n := 0
	for _, s := range d.Streams {
		if strings.HasSuffix(s.Server, ":27018") {
			if !strings.HasPrefix(s.RoleLabel, "MongoDB") {
				t.Errorf("stream to %s is %q", s.Server, s.RoleLabel)
			}
			n++
		}
	}
	if n < 4 {
		t.Errorf("%d connections to the second mongos, want mongosh's (at least 4)", n)
	}
	if len(mongoLabFind(mongoLabModel(t, "s2-staleconfig", "psm-01"), "command", `comment "s2-stale-find"`)) != 1 {
		t.Error("the client's find through mongos:27018 not decoded")
	}
}

// s2: mongos's refresh after a StaleConfig is linked to it by namespace: under the client's
// command, not left to the window rule.
func TestPktMongoLabStaleRefresh(t *testing.T) {
	m := mongoLabModel(t, "s2-staleconfig", "psm-01", "psmdb-mongos", "psmdb-s2r1", "psmdb-s3r1")
	var got []string
	for _, x := range m.Exchanges {
		if x.Link == nil || !strings.HasPrefix(x.Link.Rule, "named: StaleConfig refresh") {
			continue
		}
		if x.Link.Strength != "strong" || !strings.Contains(x.Link.Why, "routing of lab.orders") {
			t.Errorf("refresh link %+v", x.Link)
		}
		p := m.Exchanges[x.Parent]
		got = append(got, p.Label)
		// The refresh itself is the config.collections aggregate for lab.orders.
		found := false
		for _, id := range m.subtree(x.ID) {
			if y := m.Exchanges[id]; y.Command == "aggregate" && m.exKeys(y, true)["refresh.ns"] == "lab.orders" {
				found = true
			}
		}
		if !found {
			t.Errorf("linked %q is not the lab.orders refresh", x.Label)
		}
	}
	if len(got) != 2 || !strings.Contains(strings.Join(got, "|"), `comment "s2-stale-find"`) || !strings.Contains(strings.Join(got, "|"), `comment "s2-stale-update"`) {
		t.Errorf("refreshes under %q, want one under the stale find and one under the stale update", got)
	}
}

// s2: moveRange [500,750) rs1 → rs2 as one migration chain over four hosts, by sessionId
// and chunk bounds, with the config server's commit, and the StaleConfig that the second
// mongos met afterwards (its refresh and retry) added to it.
func TestPktMongoLabMigration(t *testing.T) {
	m := mongoLabModel(t, "s2-staleconfig", "psm-01", "psmdb-mongos", "psmdb-s2r1", "psmdb-s3r1")
	var migs []*pktChain
	for _, c := range m.Chains {
		if c.Kind == "migration" {
			migs = append(migs, c)
		}
	}
	if len(migs) != 1 {
		t.Fatalf("%d migration chains, want 1", len(migs))
	}
	c := migs[0]
	mg := c.Migration
	if mg == nil || !c.Derived || c.Outcome != "ok" {
		t.Fatalf("migration chain %+v", c)
	}
	if mg.NS != "lab.orders" || mg.Chunk != "{cust: 500}..{cust: 750}" || mg.FromShard != "rs1" || mg.ToShard != "rs2" ||
		mg.Donor != "psmdb-s2r1" || mg.Recipient != "psmdb-s3r1" || mg.Router != "psmdb-mongos:27017" ||
		!strings.HasPrefix(mg.Session, "rs1_rs2_") || mg.Config != "10.112.0.8" || mg.CommitAt == 0 || mg.Missing != "" {
		t.Errorf("migration %+v", mg)
	}
	var names []string
	for _, p := range mg.Phases {
		names = append(names, p.Name)
		if p.MS <= 0 || p.Outcome != "ok" {
			t.Errorf("phase %+v", p)
		}
	}
	want := "request,config server,donor,start on the recipient,clone,catch-up,wait for steady state,recipient commit,config commit,release critical section"
	if strings.Join(names, ",") != want {
		t.Errorf("phases %v", names)
	}
	if !strings.HasPrefix(c.Label, "Chunk migration of lab.orders {cust: 500}..{cust: 750} from rs1 (psmdb-s2r1) to rs2 (psmdb-s3r1)") {
		t.Errorf("label %q", c.Label)
	}
	// The stale find came before this migration (after one the capture does not hold):
	// only the update that followed it is linked.
	if len(mg.Stale) != 1 {
		t.Fatalf("%d StaleConfig after the migration, want 1: %+v", len(mg.Stale), mg.Stale)
	}
	st := mg.Stale[0]
	if st.Router != "psmdb-mongos:27018" || st.Refresh < 0 || st.Retry < 0 || st.RetryHost != "psmdb-s3r1" || st.Strength != "strong" ||
		!strings.Contains(m.Exchanges[st.Stale].Label, `comment "s2-stale-update"`) {
		t.Errorf("stale %+v", st)
	}
	for _, id := range []int{st.Stale, st.Refresh, st.Retry} {
		if !pktIntIn(c.members, id) {
			t.Errorf("exchange %d (%q) not in the migration chain", id, m.Exchanges[id].Label)
		}
	}
	if !strings.Contains(c.Summary, "Router psmdb-mongos:27018 still had the old routing") {
		t.Errorf("summary %q", c.Summary)
	}
}

// s7: each mongosh over TLS opens four connections to psm-01 within 75 ms; the hello and
// the login are encrypted, so they are grouped under the first by timing, weakly, and the
// by-IP retries 510 ms apart are not grouped.
func TestPktMongoLabTLSLogins(t *testing.T) {
	m := mongoLabModel(t, "s7-tls", "psm-01")
	under := map[int]int{}
	for _, x := range m.Exchanges {
		if x.Link == nil || x.Link.Rule != "window: TLS logins" {
			continue
		}
		if x.Link.Strength != "weak" || !strings.Contains(x.Link.Why, "only the timing ties them") || x.Kind != "connection" {
			t.Errorf("TLS login link %+v on %s", x.Link, x.Kind)
		}
		under[x.Parent]++
	}
	if len(under) != 2 {
		t.Fatalf("connections grouped under %d first connections, want 2 (one per mongosh): %v", len(under), under)
	}
	for p, n := range under {
		if n != 3 {
			t.Errorf("%d connections under %q, want 3", n, m.Exchanges[p].Label)
		}
	}
	// The LDAP entry the server read for the PLAIN login carried userPassword: hidden.
	for _, p := range m.in.D.Packets {
		if strings.Contains(p.Info, "searchResEntry") && strings.Contains(p.Info, "mongouser01") &&
			(len(p.Secrets) == 0 || !strings.Contains(p.Info, "userPassword returned: password")) {
			t.Errorf("frame %d: userPassword in a search entry not hidden: %s", p.No, p.Info)
		}
	}
}
