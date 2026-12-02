package main

import (
	"encoding/json"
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

// Keycloak OIDC on a frame renders the standalone node's block on every member and on mongos.
func TestMongoClusterOIDC(t *testing.T) {
	f := designFrame{Type: "psmdb", EnableOIDC: true, KeycloakNodeID: "k", OIDCUseAuthClaim: true}
	realm, clientID, claim := mongoFrameOIDCDefaults(f)
	if realm != "mongodb" || clientID != "mongodb-client" || claim != "MyClaim" {
		t.Errorf("defaults = %s %s %s", realm, clientID, claim)
	}
	doc := designDoc{Nodes: []designNode{{ID: "k", Type: "keycloak", GenerateCert: true}}}
	issuer := mongoFrameOIDCIssuer(f, doc, map[string]string{"k": "kc-01"}, "example.net")
	if issuer != "https://kc-01.example.net:8443/realms/mongodb" {
		t.Errorf("issuer = %q", issuer)
	}
	if got := mongoFrameOIDCIssuer(designFrame{Type: "pxc", EnableOIDC: true, KeycloakNodeID: "k"}, doc, nil, "example.net"); got != "" {
		t.Errorf("a pxc frame is not this file's: %q", got)
	}
	fa := &mongoFrameAuth{fqdns: map[string]string{"n1": "h"}, oidc: &mongoFrameOIDC{Realm: realm, ClientID: clientID, AuthClaim: claim, UseAuthClaim: true, Issuer: issuer}}
	if !fa.on() || fa.dirOn() || fa.member("n1") != nil {
		t.Errorf("OIDC alone stages no directory material: on=%v dirOn=%v", fa.on(), fa.dirOn())
	}
	p := mergeSetParams(fa.setParams("n1"), mongoSearchSetParams("h:27028"))
	for name, c := range map[string]string{
		"mongod.conf": mongodConfYAML("rs0", "shardsvr", true, p, "", false),
		"mongos.conf": mongosConfYAML("cfg/h1:27017", fa.setParams("n1"), "", false),
	} {
		if strings.Count(c, "setParameter:") != 1 || !strings.Contains(c, "SCRAM-SHA-1,SCRAM-SHA-256,MONGODB-OIDC") ||
			!strings.Contains(c, `"issuer":"`+issuer+`"`) || !strings.Contains(c, `"authorizationClaim":"MyClaim"`) {
			t.Errorf("%s:\n%s", name, c)
		}
	}

	// By user name: the user is named by the email claim, and the sample users' roles exist.
	byName := mongoOIDCSetParameter(issuer, clientID, claim, false)
	if !strings.Contains(byName, `"principalName":"email"`) || strings.Contains(byName, "authorizationClaim") {
		t.Errorf("username path: %s", byName)
	}
	if js := mongoOIDCExternalUsersJS("example.net"); strings.Index(js, "createRole") < 0 || strings.Index(js, "createRole") > strings.Index(js, "createUser") {
		t.Errorf("the sample users' roles are not created before the users:\n%s", js)
	}

	ids, ssl := map[string]bool{"k": true}, map[string]bool{"k": true}
	f.Label = "m1"
	if got := mongoFrameAuthIssues(f, nil, ids, ssl); len(got) != 0 {
		t.Errorf("valid: %v", got)
	}
	for want, c := range map[string]struct {
		f        designFrame
		ids, ssl map[string]bool
	}{
		"not linked to a Keycloak node": {f, nil, nil},
		"HTTPS issuer":                  {f, ids, nil},
		"one or the other":              {designFrame{Type: "psmrs", Label: "m1", EnableOIDC: true, KeycloakNodeID: "k", KerberosAuth: true}, ids, ssl},
	} {
		got := mongoFrameAuthIssues(c.f, map[string]string{"d": "sambaad"}, c.ids, c.ssl)
		if len(got) != 1 || !strings.Contains(got[0].Message, want) {
			t.Errorf("want %q, got %v", want, got)
		}
	}
	// Compose: the oidc link lands on the frame with the group claim on.
	composeCatalogFixture(t)
	built, _, _, _ := composeBuild(t, composeSpec{Name: "o", Nodes: []composeNodeSpec{{Kind: "keycloak"}, {Kind: "psmrs", Count: 3, OIDC: true}}})
	for _, fr := range built.Frames {
		if fr.Type == "psmrs" && (!fr.EnableOIDC || fr.KeycloakNodeID == "" || !fr.OIDCUseAuthClaim) {
			t.Errorf("composed frame: %+v", fr)
		}
	}
	// The standalone node composes with the same default, and opt. turns it off.
	solo, _, _, _ := composeBuild(t, composeSpec{Name: "s", Nodes: []composeNodeSpec{{Kind: "keycloak"},
		{Kind: "psm", OIDC: true}, {Kind: "psm", OIDC: true, Options: map[string]json.RawMessage{"oidcUseAuthClaim": json.RawMessage("false")}}}})
	if ps := nodesOfType(solo, "psm"); len(ps) != 2 || !ps[0].EnableOIDC || !ps[0].OIDCUseAuthClaim || ps[1].OIDCUseAuthClaim {
		t.Errorf("standalone psm compose: %+v", ps)
	}
	for _, n := range built.Nodes {
		if n.Type == "psmrs" && n.EnableOIDC {
			t.Errorf("member %s carries enableOIDC", n.Label)
		}
	}
}

func TestMongoFrameAuthIssues(t *testing.T) {
	dirs := map[string]string{"i": "intranet"}
	for _, typ := range []string{"psmrs", "psmdb"} {
		f := designFrame{ID: "f", Type: typ, Label: "m1", LdapAuth: true, LdapDirNodeID: "i"}
		if got := mongoFrameAuthIssues(f, dirs, nil, nil); len(got) != 0 {
			t.Errorf("%s with a directory: %v", typ, got)
		}
		f.LdapDirNodeID = ""
		if got := mongoFrameAuthIssues(f, dirs, nil, nil); len(got) != 1 || !strings.Contains(got[0].Message, "no directory is selected") {
			t.Errorf("%s without a directory: %v", typ, got)
		}
		k := designFrame{ID: "f", Type: typ, Label: "m1", KerberosAuth: true}
		if got := mongoFrameAuthIssues(k, dirs, nil, nil); len(got) != 1 || !strings.Contains(got[0].Message, "Samba AD DC") {
			t.Errorf("%s Kerberos without Samba: %v", typ, got)
		}
		if got := mongoFrameAuthIssues(k, map[string]string{"d": "sambaad"}, nil, nil); len(got) != 0 {
			t.Errorf("%s Kerberos with Samba: %v", typ, got)
		}
	}
	// Other frames are not this file's.
	if got := mongoFrameAuthIssues(designFrame{Type: "pxc", LdapAuth: true}, dirs, nil, nil); got != nil {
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

// Encryption at rest on a MongoDB frame needs its OpenBao node, is refused under the Community
// distribution, and is a compose link that lands on the frame.
func TestMongoFrameVault(t *testing.T) {
	bao := map[string]bool{"b": true}
	for _, typ := range []string{"psmrs", "psmdb"} {
		f := designFrame{ID: "f", Type: typ, Label: "m1", EnableVault: true, OpenBaoNodeID: "b"}
		if got := vaultFrameIssues(f, bao); len(got) != 0 {
			t.Errorf("%s linked: %v", typ, got)
		}
		f.OpenBaoNodeID = ""
		if got := vaultFrameIssues(f, bao); len(got) != 1 || !strings.Contains(got[0].Message, "PS MongoDB") || !strings.Contains(got[0].Message, "not linked to an OpenBao node") {
			t.Errorf("%s unlinked: %v", typ, got)
		}
		doc := designDoc{Frames: []designFrame{{ID: "f", Type: typ, Label: "m1", Distribution: distMongoDB, EnableVault: true}}}
		found := false
		for _, i := range distributionStackIssues(doc) {
			found = found || strings.Contains(i.Message, "encryption at rest")
		}
		if !found {
			t.Errorf("%s community frame with encryption was accepted", typ)
		}
	}
	// A member's mount is the standalone node's: one per server.
	if mount, kv, ver := vaultMountFor(designNode{Type: "psm"}, "rs-02"); mount != "mongodb-rs-02" || kv != "kv-v2" || ver != "2" {
		t.Errorf("mount = %s %s %s", mount, kv, ver)
	}
	composeCatalogFixture(t)
	built, _, _, _ := composeBuild(t, composeSpec{Name: "v", Nodes: []composeNodeSpec{
		{Kind: "openbao"}, {Kind: "psmrs", Count: 3, Vault: true}, {Kind: "psmdb", Vault: true}}})
	n := 0
	for _, fr := range built.Frames {
		if mongoAuthFrameType(fr.Type) {
			n++
			if !fr.EnableVault || fr.OpenBaoNodeID == "" {
				t.Errorf("%s frame: vault=%v bao=%q", fr.Type, fr.EnableVault, fr.OpenBaoNodeID)
			}
		}
	}
	if n != 2 {
		t.Errorf("built %d MongoDB frames, want 2", n)
	}
	for _, nd := range built.Nodes {
		if mongoAuthFrameType(nd.Type) && (nd.EnableVault || nd.OpenBaoNodeID != "") {
			t.Errorf("member %s carries the vault setting", nd.Label)
		}
	}
	for _, kind := range []string{"mdb-rs", "mdb-sharded"} {
		if k, _ := composeKindByName(kind); k.supports("vault") || k.supports("oidc") {
			t.Errorf("%s offers vault or oidc", kind)
		}
	}
}
