package main

import (
	"strings"
	"testing"
)

// A stack like the lab's: a Linux client, Percona Server authenticating against the
// Intranet's OpenLDAP, the Intranet answering DNS.
func pktTestLDAPDesign() (designDoc, map[string]string) {
	doc := designDoc{Nodes: []designNode{
		{ID: "n1", Type: "intranet", Label: "intranet-01"},
		{ID: "n2", Type: "ps", Label: "ps-01", LdapAuth: true, LdapDirNodeID: "n1"},
		{ID: "n3", Type: "linuxclient", Label: "ps-02"},
	}}
	return doc, map[string]string{"n1": "10.112.1.2", "n2": "10.112.1.3", "n3": "10.112.1.4"}
}

func pktTapByRole(t *testing.T, plan pktPathPlan, role string) pktPathTap {
	t.Helper()
	for _, tp := range plan.Taps {
		if tp.Role == role {
			return tp
		}
	}
	t.Fatalf("no tap with role %s in %+v", role, plan.Taps)
	return pktPathTap{}
}

func TestPktPathDirectoryLogin(t *testing.T) {
	doc, addr := pktTestLDAPDesign()
	plan, err := pktProposePath(7, doc, "n3", "n2", nil, addr)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Taps) != 3 {
		t.Fatalf("taps %+v", plan.Taps)
	}
	client, server, dir := pktTapByRole(t, plan, "client"), pktTapByRole(t, plan, "server"), pktTapByRole(t, plan, "directory")
	if client.Filter != "(host 10.112.1.3 and port 3306) or port 53" {
		t.Errorf("client filter %q", client.Filter)
	}
	if server.Filter != "(host 10.112.1.4 and port 3306) or (host 10.112.1.2 and (port 389 or port 636)) or port 53" {
		t.Errorf("server filter %q", server.Filter)
	}
	// The Intranet is the directory and the DNS server: one tap, both roles.
	if dir.NodeID != "n1" || len(dir.AlsoRoles) != 1 || dir.AlsoRoles[0] != "dns" {
		t.Errorf("directory tap %+v", dir)
	}
	if dir.Filter != "(host 10.112.1.3 and (port 389 or port 636)) or port 53" {
		t.Errorf("directory filter %q", dir.Filter)
	}
	if server.Engine != "mysql" || client.Engine != "" || server.Port != 3306 || dir.Port != 389 {
		t.Errorf("engines/ports: server %+v client %+v dir %+v", server, client, dir)
	}
	for _, tp := range plan.Taps {
		if err := pktValidatePathFilter(tp.Filter); err != nil {
			t.Errorf("%s: %v", tp.Label, err)
		}
		if !tp.Running || tp.StackID != 7 {
			t.Errorf("%+v", tp)
		}
	}
	// Without the directory asked for, only the ends and DNS.
	plan, err = pktProposePath(7, doc, "n3", "n2", []string{"dns"}, addr)
	if err != nil || len(plan.Taps) != 3 || pktTapByRole(t, plan, "dns").NodeID != "n1" {
		t.Fatalf("%v %+v", err, plan.Taps)
	}
	if s := pktTapByRole(t, plan, "server"); strings.Contains(s.Filter, "389") {
		t.Errorf("server filter names the directory it was not asked for: %q", s.Filter)
	}
	// A node that is not running is proposed, marked, and missing from the filters.
	delete(addr, "n1")
	plan, _ = pktProposePath(7, doc, "n3", "n2", nil, addr)
	if d := pktTapByRole(t, plan, "directory"); d.Running || len(plan.Notes) == 0 {
		t.Errorf("stopped directory: %+v notes %v", d, plan.Notes)
	}
	if s := pktTapByRole(t, plan, "server"); s.Filter != "(host 10.112.1.4 and port 3306) or (port 389 or port 636) or port 53" {
		t.Errorf("server filter without the directory's address %q", s.Filter)
	}
}

func TestPktPathErrors(t *testing.T) {
	doc, addr := pktTestLDAPDesign()
	for _, c := range []struct {
		from, to string
		inc      []string
		want     string
	}{
		{"n3", "n3", nil, "two different nodes"},
		{"n3", "nx", nil, "no node"},
		{"n2", "n1", nil, "serves no database protocol"},
		{"n3", "n2", []string{"everything"}, "is not one of"},
	} {
		_, err := pktProposePath(1, doc, c.from, c.to, c.inc, addr)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s→%s %v: %v, want %q", c.from, c.to, c.inc, err, c.want)
		}
	}
}

func TestPktPathProxySQLAndGaleraMembers(t *testing.T) {
	doc := designDoc{
		Frames: []designFrame{{ID: "f1", Type: "pxc", Label: "pxc"}},
		Nodes: []designNode{
			{ID: "p1", Type: "pxc", Label: "pxc-1", FrameID: "f1", Role: "regular"},
			{ID: "p2", Type: "pxc", Label: "pxc-2", FrameID: "f1", Role: "regular"},
			{ID: "p3", Type: "pxc", Label: "pxc-3", FrameID: "f1", Role: "regular"},
			{ID: "x1", Type: "proxysql", Label: "proxysql-1"},
			{ID: "c1", Type: "linuxclient", Label: "client"},
			{ID: "i1", Type: "intranet", Label: "intranet"},
		},
		Edges: []designEdge{{ID: "e1", From: edgeEnd{Node: "f1"}, To: edgeEnd{Node: "x1"}, Type: "directional"}},
	}
	addr := map[string]string{"p1": "10.0.0.11", "p2": "10.0.0.12", "p3": "10.0.0.13", "x1": "10.0.0.20", "c1": "10.0.0.30", "i1": "10.0.0.2"}
	plan, err := pktProposePath(1, doc, "c1", "p1", []string{"proxy", "members", "dns"}, addr)
	if err != nil {
		t.Fatal(err)
	}
	roles := []string{}
	for _, tp := range plan.Taps {
		roles = append(roles, tp.Role+":"+tp.Label)
	}
	if got := strings.Join(roles, " "); got != "client:client proxy:proxysql-1 server:pxc-1 dns:intranet member:pxc-2 member:pxc-3" {
		t.Fatalf("taps %s", got)
	}
	if f := pktTapByRole(t, plan, "client").Filter; f != "(host 10.0.0.20 and port 6033) or port 53" {
		t.Errorf("client goes to the proxy: %q", f)
	}
	if f := pktTapByRole(t, plan, "proxy").Filter; f != "(host 10.0.0.30 and port 6033) or (host 10.0.0.11 and port 3306) or port 53" {
		t.Errorf("proxy %q", f)
	}
	if f := pktTapByRole(t, plan, "server").Filter; f != "(host 10.0.0.20 and port 3306) or ((host 10.0.0.12 or host 10.0.0.13) and (port 3306 or port 4444 or port 4567 or port 4568)) or port 53" {
		t.Errorf("server %q", f)
	}
	if f := pktTapByRole(t, plan, "member").Filter; f != "host 10.0.0.11 and (port 3306 or port 4444 or port 4567 or port 4568)" {
		t.Errorf("member %q", f)
	}
	if pktTapByRole(t, plan, "proxy").Engine != "mysql" {
		t.Errorf("proxy engine")
	}

	// The path to the proxy itself ends at its backends.
	plan, err = pktProposePath(1, doc, "c1", "x1", []string{"dns"}, addr)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, tp := range plan.Taps {
		if tp.Role == "server" {
			n++
		}
	}
	if n != 3 || pktTapByRole(t, plan, "proxy").NodeID != "x1" {
		t.Fatalf("backends of the proxy: %+v", plan.Taps)
	}
	if f := pktTapByRole(t, plan, "proxy").Filter; f != "(host 10.0.0.30 and port 6033) or ((host 10.0.0.11 or host 10.0.0.12 or host 10.0.0.13) and port 3306) or port 53" {
		t.Errorf("proxy with three backends %q", f)
	}
}

func TestPktPathKerberosAndPgBouncer(t *testing.T) {
	doc := designDoc{Nodes: []designNode{
		{ID: "ad", Type: "sambaad", Label: "dc-01"},
		{ID: "i1", Type: "intranet", Label: "intranet"},
		{ID: "pg", Type: "pg", Label: "pg-01", LdapAuth: true, KerberosAuth: true, LdapDirNodeID: "ad", EnableVault: true, OpenBaoNodeID: "ob"},
		{ID: "ob", Type: "openbao", Label: "bao"},
		{ID: "pb", Type: "pgbouncer", Label: "pool"},
		{ID: "c1", Type: "linuxclient", Label: "client"},
	}, Edges: []designEdge{{ID: "e", From: edgeEnd{Node: "pg"}, To: edgeEnd{Node: "pb"}}}}
	addr := map[string]string{"ad": "10.1.0.5", "i1": "10.1.0.2", "pg": "10.1.0.10", "ob": "10.1.0.6", "pb": "10.1.0.7", "c1": "10.1.0.9"}
	plan, err := pktProposePath(1, doc, "c1", "pg", nil, addr)
	if err != nil {
		t.Fatal(err)
	}
	dir := pktTapByRole(t, plan, "directory")
	if dir.NodeID != "ad" || len(dir.AlsoRoles) != 1 || dir.AlsoRoles[0] != "kdc" {
		t.Fatalf("the DC is directory and KDC: %+v", dir)
	}
	if f := pktTapByRole(t, plan, "client").Filter; f != "(host 10.1.0.7 and port 6432) or (host 10.1.0.5 and (port 88 or port 464)) or port 53" {
		t.Errorf("client through PgBouncer, with the KDC: %q", f)
	}
	if f := dir.Filter; f != "(host 10.1.0.10 and (port 389 or port 636)) or ((host 10.1.0.10 or host 10.1.0.9) and (port 88 or port 464)) or port 53" {
		t.Errorf("DC %q", f)
	}
	if v := pktTapByRole(t, plan, "vault"); v.NodeID != "ob" {
		t.Errorf("vault %+v", v)
	}
	if f := pktTapByRole(t, plan, "server").Filter; !strings.Contains(f, "host 10.1.0.6 and port 8200") || !strings.Contains(f, "host 10.1.0.7 and port 5432") {
		t.Errorf("server %q", f)
	}
}

func TestPktPathShardedMongo(t *testing.T) {
	doc := designDoc{Frames: []designFrame{{ID: "f", Type: "psmdb"}}}
	add := func(id, role string, shard int) {
		doc.Nodes = append(doc.Nodes, designNode{ID: id, Type: "psmdb", Label: id, FrameID: "f", Role: role, Shard: shard})
	}
	add("mongos", "mongos", 0)
	add("cfg1", "config", 0)
	add("cfg2", "config", 0)
	add("cfg3", "config", 0)
	for s := 0; s < 3; s++ {
		for m := 0; m < 3; m++ {
			add("s"+string(rune('0'+s))+"m"+string(rune('0'+m)), "shard", s)
		}
	}
	doc.Nodes = append(doc.Nodes, designNode{ID: "c", Type: "linuxclient", Label: "client"})
	addr := map[string]string{}
	for i, n := range doc.Nodes {
		addr[n.ID] = "10.2.0." + string(rune('1'+i))
	}
	plan, err := pktProposePath(1, doc, "c", "mongos", []string{"config", "shards"}, addr)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, tp := range plan.Taps {
		got = append(got, tp.Role+":"+tp.Label)
	}
	if s := strings.Join(got, " "); s != "client:client server:mongos config:cfg1 config:cfg2 config:cfg3 shard:s0m0 shard:s1m0 shard:s2m0" {
		t.Fatalf("taps %s", s)
	}
	if f := pktTapByRole(t, plan, "shard").Filter; f != "host "+addr["mongos"]+" and port 27017" {
		t.Errorf("shard filter %q", f)
	}
	// Members on top go over the budget: the extra ones are listed, not dropped silently.
	plan, _ = pktProposePath(1, doc, "c", "s1m1", []string{"members"}, addr)
	if len(plan.Taps) != 4 {
		t.Errorf("a shard member's members are its replica set: %+v", plan.Taps)
	}
	doc.Nodes = append(doc.Nodes, designNode{ID: "c2", Type: "linuxclient", Label: "c2"})
	plan, _ = pktProposePath(1, doc, "c", "mongos", []string{"config", "shards", "dns"}, addr)
	if len(plan.Taps) != pktMaxTaps {
		t.Errorf("taps %d", len(plan.Taps))
	}
}

func TestPktTapFilterReplacesPortTerms(t *testing.T) {
	f, no := pktTapFilter(pktTapSpec{PathFilter: "host 10.0.0.1 and port 3306", Filter: "tcp"})
	if f != "(host 10.0.0.1 and port 3306) and (tcp)" || !no {
		t.Errorf("%q %v", f, no)
	}
	f, no = pktTapFilter(pktTapSpec{Filter: "host 10.0.0.1"})
	if f != "host 10.0.0.1" || no {
		t.Errorf("no path filter: %q %v", f, no)
	}
	req := pktCapRequest{Port: 3306, Roles: map[int]string{3306: pktRoleMySQL}}
	req.Filter, req.NoFilter = pktTapFilter(pktTapSpec{PathFilter: "port 53"})
	if got := pktBPF(req); got != "(port 53)" {
		t.Errorf("bpf %q", got)
	}
}
