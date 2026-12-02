package main

import (
	"strings"
	"testing"
)

// A member's config carries one security block and one setParameter block whatever is on:
// a second key of either name is a duplicate YAML key, and mongod does not start on it.
func TestMongoClusterAuthConfig(t *testing.T) {
	dir := dirInfo{Type: "sambaad", FQDN: "dc01.example.net", BaseDN: "CN=Users,DC=example,DC=net",
		BindDN: "CN=ldapbind,CN=Users,DC=example,DC=net", BindPW: `p"w`, UserAttr: "sAMAccountName"}
	fa := &mongoFrameAuth{ldapOn: true, krbOn: true, ldap: dir, samba: dirInfo{Realm: "EXAMPLE.NET"},
		fqdns:   map[string]string{"n1": "rs-01.example.net"},
		keytabs: map[string][]byte{"n1": []byte("kt")}, krb5: []byte("krb5")}

	m := fa.member("n1")
	if m == nil || string(m.Keytab) != "kt" || string(m.Krb5) != "krb5" {
		t.Fatalf("member auth = %+v", m)
	}
	params := mergeSetParams(fa.setParams("n1"), mongoSearchSetParams("rs-01.example.net:27028"))
	conf := mongodConfYAML("rs0", "shardsvr", true, params, mongoVaultBlock("bao.example.net", "mongodb-rs-01/data/rs-01", "/ca.crt", true)+m.Security, false)
	router := mongosConfYAML("cfg/h1:27017", fa.setParams("n1"), m.Security, false)
	for name, c := range map[string]string{"mongod.conf": conf, "mongos.conf": router} {
		for _, key := range []string{"security:", "setParameter:"} {
			if n := strings.Count(c, "\n"+key+"\n") + boolInt(strings.HasPrefix(c, key+"\n")); n != 1 {
				t.Errorf("%s has %d %q blocks, want 1:\n%s", name, n, key, c)
			}
		}
		for _, want := range []string{
			"  ldap:\n    servers: \"dc01.example.net\"",
			`queryPassword: "p\"w"`,
			`ldapQuery: "CN=Users,DC=example,DC=net??sub?(sAMAccountName={0})"`,
			"authenticationMechanisms: SCRAM-SHA-1,SCRAM-SHA-256,PLAIN,GSSAPI",
			"saslHostName: rs-01.example.net",
		} {
			if !strings.Contains(c, want) {
				t.Errorf("%s lacks %q:\n%s", name, want, c)
			}
		}
		// The ldap block belongs to security: it comes before the next top-level key.
		sec := c[strings.Index(c, "security:"):]
		if i := strings.Index(sec[len("security:"):], "\n"+"sharding:"); i < 0 || !strings.Contains(sec[:i+len("security:")], "  ldap:") {
			t.Errorf("%s: security.ldap is not inside the security block:\n%s", name, c)
		}
	}
	if !strings.Contains(conf, "enableEncryption: true") || !strings.Contains(conf, "mongotHost") {
		t.Errorf("mongod.conf lost the vault block or the search parameters:\n%s", conf)
	}

	// LDAP alone names no Kerberos setting; Kerberos alone no directory.
	if p := mongoAuthSetParameter(true, false, "h"); strings.Contains(p, "GSSAPI") || strings.Contains(p, "saslHostName") {
		t.Errorf("LDAP only: %s", p)
	}
	krb := &mongoFrameAuth{krbOn: true, fqdns: map[string]string{"n1": "h"}, keytabs: map[string][]byte{"n1": []byte("k")}}
	if m := krb.member("n1"); m.Security != "" || !strings.Contains(krb.setParams("n1"), "SCRAM-SHA-256,GSSAPI") {
		t.Errorf("Kerberos only: %+v / %s", m, krb.setParams("n1"))
	}

	// A frame without these logins changes nothing — the callers keep their own block.
	var none *mongoFrameAuth
	if none.on() || none.member("n1") != nil || none.setParams("n1") != "" {
		t.Error("a frame with no directory login must render nothing")
	}
	off := &mongoFrameAuth{}
	if off.on() || off.member("n1") != nil || off.setParams("n1") != "" {
		t.Error("an unconfigured frame must render nothing")
	}

	if got := fa.info("mongos.example.net", "mongos", "mongos.example.net"); !got.Enabled || !got.Ldap || !got.Kerberos ||
		got.Realm != "EXAMPLE.NET" || got.Scope != "mongos" || got.NodeFQDN != "mongos.example.net" {
		t.Errorf("info = %+v", got)
	}
}

func TestMongoFrameAuthIssues(t *testing.T) {
	dirs := map[string]string{"i": "intranet"}
	for _, typ := range []string{"psmrs", "psmdb"} {
		f := designFrame{ID: "f", Type: typ, Label: "m1", LdapAuth: true, LdapDirNodeID: "i"}
		if got := mongoFrameAuthIssues(f, dirs); len(got) != 0 {
			t.Errorf("%s with a directory: %v", typ, got)
		}
		f.LdapDirNodeID = ""
		if got := mongoFrameAuthIssues(f, dirs); len(got) != 1 || !strings.Contains(got[0].Message, "no directory is selected") {
			t.Errorf("%s without a directory: %v", typ, got)
		}
		k := designFrame{ID: "f", Type: typ, Label: "m1", KerberosAuth: true}
		if got := mongoFrameAuthIssues(k, dirs); len(got) != 1 || !strings.Contains(got[0].Message, "Samba AD DC") {
			t.Errorf("%s Kerberos without Samba: %v", typ, got)
		}
		if got := mongoFrameAuthIssues(k, map[string]string{"d": "sambaad"}); len(got) != 0 {
			t.Errorf("%s Kerberos with Samba: %v", typ, got)
		}
	}
	// Other frames are not this file's.
	if got := mongoFrameAuthIssues(designFrame{Type: "pxc", LdapAuth: true}, dirs); got != nil {
		t.Errorf("pxc: %v", got)
	}
	// MongoDB Community Server has neither.
	doc := designDoc{Frames: []designFrame{{ID: "f", Type: "psmrs", Label: "m1", Distribution: distMongoDB, LdapAuth: true, KerberosAuth: true}}}
	var msgs []string
	for _, i := range distributionStackIssues(doc) {
		msgs = append(msgs, i.Message)
	}
	all := strings.Join(msgs, "\n")
	if !strings.Contains(all, "LDAP authentication") || !strings.Contains(all, "Kerberos authentication") {
		t.Errorf("community frame: %s", all)
	}
}

// ldap and kerberos on a MongoDB cluster kind land on the frame, and on no member.
func TestComposeMongoClusterDirectoryLogins(t *testing.T) {
	composeCatalogFixture(t)
	doc, _, _, _ := composeBuild(t, composeSpec{Name: "m", Nodes: []composeNodeSpec{
		{Kind: "sambaad"},
		{Kind: "psmrs", Count: 3, LDAP: true, LDAPWith: "intranet-01", Kerberos: true},
		{Kind: "psmdb", LDAP: true, LDAPWith: "sambaad-01"},
	}})
	ids := map[string]string{}
	for _, n := range doc.Nodes {
		if n.Type == "intranet" || n.Type == "sambaad" {
			ids[n.Type] = n.ID
		}
		if (n.Type == "psmrs" || n.Type == "psmdb") && (n.LdapAuth || n.KerberosAuth || n.LdapDirNodeID != "") {
			t.Errorf("member %s carries a login setting of its own", n.Label)
		}
	}
	for _, f := range doc.Frames {
		switch f.Type {
		case "psmrs":
			if !f.LdapAuth || f.LdapDirNodeID != ids["intranet"] || !f.KerberosAuth {
				t.Errorf("psmrs frame: ldap=%v dir=%q kerberos=%v", f.LdapAuth, f.LdapDirNodeID, f.KerberosAuth)
			}
		case "psmdb":
			if !f.LdapAuth || f.LdapDirNodeID != ids["sambaad"] || f.KerberosAuth {
				t.Errorf("psmdb frame: ldap=%v dir=%q kerberos=%v", f.LdapAuth, f.LdapDirNodeID, f.KerberosAuth)
			}
		}
	}
	// The Community kinds do not offer them.
	for _, kind := range []string{"mdb-rs", "mdb-sharded"} {
		k, _ := composeKindByName(kind)
		if k.supports("ldap") || k.supports("kerberos") {
			t.Errorf("%s offers a directory login", kind)
		}
	}
}
