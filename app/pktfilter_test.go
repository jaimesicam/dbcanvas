package main

import (
	"strings"
	"testing"
)

func TestPktFilterParse(t *testing.T) {
	names := map[string]string{"10.112.1.2": "intranet-01"}
	f, err := pktParseFilter(`proto:ldap  host:intranet-01  user:testuser01  result:!0  slower:100ms  "invalid Credentials" -proto:dns`, names)
	if err != nil {
		t.Fatal(err)
	}
	want := []pktFilterTerm{
		{Key: "proto", Val: "ldap"}, {Key: "host", Val: "intranet-01"}, {Key: "user", Val: "testuser01"},
		{Key: "result", Val: "0", Neg: true}, {Key: "slower", Val: "100ms"}, {Key: "text", Val: "invalid Credentials"},
		{Key: "proto", Val: "dns", Neg: true},
	}
	if len(f.Terms) != len(want) {
		t.Fatalf("terms %+v", f.Terms)
	}
	for i, w := range want {
		g := f.Terms[i]
		if g.Key != w.Key || g.Val != w.Val || g.Neg != w.Neg {
			t.Fatalf("term %d = %+v, want %+v", i, g, w)
		}
	}
	if !f.Terms[1].ips["10.112.1.2"] || f.Terms[4].num != 100 {
		t.Fatalf("host or duration not resolved: %+v", f.Terms)
	}
	if _, err := pktParseFilter("colour:red", nil); err == nil || !strings.Contains(err.Error(), "unknown filter token") {
		t.Fatalf("unknown key: %v", err)
	}
	for in, ms := range map[string]float64{"1.5s": 1500, "250us": 0.25, "100": 100, "2ms": 2} {
		if v, err := pktParseDurMS(in); err != nil || v != ms {
			t.Fatalf("%s → %v %v", in, v, err)
		}
	}
	if v, _ := pktParseSize("2kb"); v != 2048 {
		t.Fatalf("2kb → %v", v)
	}
}

// The filter line of the spec, on the lab capture: the one LDAP exchange that failed.
func TestPktFilterLab(t *testing.T) {
	m := pktLabModel(t, "login")
	count := func(s string) []*pktExchange {
		f, err := pktParseFilter(s, m.in.Names)
		if err != nil {
			t.Fatal(err)
		}
		var out []*pktExchange
		for _, x := range m.Exchanges {
			if f.MatchExchange(m, x) {
				out = append(out, x)
			}
		}
		return out
	}
	got := count("proto:ldap host:intranet-01 user:testuser01 result:!0")
	if len(got) != 1 || got[0].ErrCode != "49" {
		t.Fatalf("failed LDAP exchanges for testuser01: %d", len(got))
	}
	if got := count(`"invalidCredentials"`); len(got) != 1 {
		t.Fatalf("text match: %d", len(got))
	}
	if got := count("error:49"); len(got) != 1 {
		t.Fatalf("error:49 → %d", len(got))
	}
	all, noDNS := count(""), count("-proto:dns")
	dns := count("proto:dns")
	if len(dns) == 0 || len(noDNS)+len(dns) != len(all) {
		t.Fatalf("-proto:dns: %d + %d of %d", len(noDNS), len(dns), len(all))
	}
	for _, x := range count("from:ps-01 to:intranet-01 proto:ldap") {
		if m.name(x.Client) != "ps-01" || x.Proto != "LDAP" {
			t.Fatalf("from/to: %q", x.Label)
		}
	}
	if got := count("process:mysqld"); len(got) != 0 {
		t.Fatal("process matched with no process map")
	}
	if got := count("dn:uid=testuser01 tap:intranet-01"); len(got) == 0 {
		t.Fatal("dn and tap by host label")
	}
	if got := count("chain:1 slower:1ms"); len(got) == 0 {
		t.Fatal("chain and slower")
	}
	// Frames: the same filter reads where-and-what on the frame, who-and-outcome on its
	// exchange.
	f, _ := pktParseFilter("proto:ldap result:!0", m.in.Names)
	n := 0
	for i := range m.in.D.Packets {
		p := &m.in.D.Packets[i]
		var x *pktExchange
		if id := m.frameEx[p.No]; id >= 0 {
			x = m.Exchanges[id]
		}
		if f.MatchFrame(m, p, x) {
			n++
			if x == nil || x.ErrCode != "49" {
				t.Fatalf("frame %d (%s) matched", p.No, p.Info)
			}
		}
	}
	if n == 0 {
		t.Fatal("no frame of the failed bind matched")
	}
}

func TestPktProtoAliases(t *testing.T) {
	for _, c := range []struct{ label, val string }{{"PostgreSQL", "postgres"}, {"PostgreSQL", "postgresql"}, {"PostgreSQL/replication", "pg"}, {"MongoDB/oplog", "mongo"}, {"Kerberos", "krb5"}} {
		if !pktProtoIs(c.label, c.val) {
			t.Errorf("%s should match %s", c.val, c.label)
		}
	}
	if pktProtoIs("MySQL", "postgres") {
		t.Errorf("postgres matched MySQL")
	}
}
