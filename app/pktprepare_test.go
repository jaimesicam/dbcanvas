package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// pktPrepFake is a stack in memory: what the directory and the server hold, and every
// script prepare ran.
type pktPrepFake struct {
	dirExists, dirLabel bool
	dbExists, dbLabel   bool
	dbPlugin            string // MySQL: the account's plugin
	configOK, readOnly  bool
	keytab, spn         bool
	kinit, krb5conf     bool
	realm               string
	failDir             string // an error the directory's script answers
	calls               []pktPrepCall
	dirPW               string // the password the directory was given
}

type pktPrepCall struct {
	node, script string
	env          []string
	stdin        string
}

func (f *pktPrepFake) envOf(env []string, k string) string {
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, k+"="); ok {
			return v
		}
	}
	return ""
}

func (f *pktPrepFake) exec(_ context.Context, n *pktPrepNode, script string, env []string, stdin []byte) (string, error) {
	f.calls = append(f.calls, pktPrepCall{node: n.ID, script: script, env: env, stdin: string(stdin)})
	b := func(v bool) string {
		if v {
			return "1"
		}
		return "0"
	}
	var out []string
	do := f.envOf(env, "DO")
	switch script {
	case pktPrepLDAPScript, pktPrepSambaScript:
		if f.failDir != "" {
			return "", fmt.Errorf("%s", f.failDir)
		}
		lines := strings.Split(string(stdin), "\n")
		newPW := lines[0]
		if script == pktPrepLDAPScript {
			newPW = lines[1]
		}
		if script == pktPrepSambaScript {
			out = append(out, "realm="+f.realm, "spn="+b(f.spn))
		}
		out = append(out, "exists="+b(f.dirExists))
		if f.dirLabel {
			out = append(out, "label=1")
		}
		switch do {
		case "create":
			if !f.dirExists {
				f.dirExists, f.dirLabel = true, true
				out = append(out, "created=1")
			}
			if newPW != "" && (f.dirLabel || script == pktPrepLDAPScript) {
				f.dirPW = newPW
				out = append(out, "password=1")
			}
		case "drop":
			if f.dirExists && f.dirLabel {
				f.dirExists, f.dirLabel = false, false
				out = append(out, "dropped=1")
			}
		}
	case pktPrepMySQLScript:
		q := f.envOf(env, "Q")
		switch {
		case strings.HasPrefix(q, "CREATE USER"):
			f.dbExists, f.dbLabel, f.dbPlugin = true, strings.Contains(q, pktPrepLabel), "authentication_ldap_simple"
		case strings.HasPrefix(q, "DROP USER"):
			f.dbExists, f.dbLabel = false, false
		default:
			if f.configOK {
				out = append(out, "plugin=authentication_ldap_simple")
			} else {
				out = append(out, "plugin=")
			}
			if f.dbExists {
				out = append(out, "exists=1", "account="+f.dbPlugin)
			}
			if f.dbLabel {
				out = append(out, "label=1")
			}
			out = append(out, "readonly="+b(f.readOnly))
		}
	case pktPrepPostgresScript:
		q := f.envOf(env, "Q")
		switch {
		case strings.HasPrefix(q, "CREATE ROLE"):
			f.dbExists, f.dbLabel = true, strings.Contains(q, pktPrepLabel)
		case strings.HasPrefix(q, "DROP ROLE"):
			f.dbExists, f.dbLabel = false, false
		default:
			out = append(out, "hba_ldap="+b(f.configOK), "hba_gss="+b(f.configOK), "exists="+b(f.dbExists), "account=login",
				"label="+b(f.dbLabel), "readonly="+b(f.readOnly))
		}
	case pktPrepMongoScript:
		mechs := "SCRAM-SHA-256"
		if f.configOK {
			mechs += ",PLAIN,GSSAPI"
		}
		out = append(out, "primary="+b(!f.readOnly), "mechs="+mechs, "exists="+b(f.dbExists))
		if f.dbLabel {
			out = append(out, "label=1")
		}
		switch do {
		case "create":
			if !f.dbExists {
				f.dbExists, f.dbLabel = true, true
				out = append(out, "created=1")
			}
		case "drop":
			if f.dbLabel {
				f.dbExists, f.dbLabel = false, false
				out = append(out, "dropped=1")
			}
		}
	case pktPrepKeytabScript:
		out = append(out, "keytab="+b(f.keytab))
	case pktPrepClientKrbScript:
		out = append(out, "kinit="+b(f.kinit), "krb5conf="+b(f.krb5conf))
	default:
		return "", fmt.Errorf("unexpected script")
	}
	return strings.Join(out, "\n") + "\n", nil
}

func pktPrepTestEnv(engine, auth, dirType string) pktPrepEnv {
	e := pktPrepEnv{Recipe: "directory-login", Auth: auth, Engine: engine, User: "pkt-user01", StackID: 7,
		Client: &pktPrepNode{StackID: 7, ID: "n2", Label: "client-01", Type: "client"},
		Server: &pktPrepNode{StackID: 7, ID: "n1", Label: "db-01"},
		Dir:    &pktPrepNode{StackID: 7, ID: "n3", Label: "dir-01", Type: dirType}, DirType: dirType,
		DBAdminUser: "admin", DBAdminPW: "Adm1n-Secret-Pw", DBPort: 3306, ServerFQDN: "db-01.example.net"}
	if dirType == "intranet" {
		e.DirAdminDN, e.DirAdminPW, e.DirBase = "cn=admin,dc=example,dc=net", "Ldap-Admin-Pw9", "dc=example,dc=net"
	} else {
		e.Realm = "EXAMPLE.NET"
	}
	if auth == "kerberos" {
		e.Recipe, e.Service, e.KeytabPath = "kerberos-login", "postgres", "/var/lib/pgsql/dbcanvas.keytab"
		if engine == pktEngineMongoDB {
			e.Service, e.KeytabPath = "mongodb", "/etc/mongod.keytab"
		}
	}
	return e
}

func pktPrepItemOf(t *testing.T, r pktPrepResult, id string) pktPrepItem {
	t.Helper()
	for _, it := range r.Items {
		if it.ID == id {
			return it
		}
	}
	t.Fatalf("no item %s in %+v", id, r.Items)
	return pktPrepItem{}
}

// The secrets of a call reach the node on standard input only: never in the environment
// (a VM's exec is an ssh command line) and never in the script.
func pktPrepNoSecretInEnv(t *testing.T, f *pktPrepFake, secrets ...string) {
	t.Helper()
	for _, c := range f.calls {
		for _, s := range secrets {
			if s == "" {
				continue
			}
			if strings.Contains(strings.Join(c.env, "\n"), s) || strings.Contains(c.script, s) {
				t.Errorf("a secret is in the environment or script of a call on %s: %v", c.node, c.env)
			}
		}
	}
}

func TestPktPrepMySQLIntranetCreate(t *testing.T) {
	f := &pktPrepFake{configOK: true}
	e := pktPrepTestEnv(pktEngineMySQL, "ldap", "intranet")
	r := pktPrepare(context.Background(), e, "check", f.exec)
	if r.Ready || r.Missing != 2 || r.Password != "" {
		t.Fatalf("check on a fresh stack: ready %v, missing %d, password given %v", r.Ready, r.Missing, r.Password != "")
	}
	if d := pktPrepItemOf(t, r, "directory-user"); d.State != "missing" || !d.Creatable || d.Node != "dir-01" {
		t.Fatalf("directory user %+v", d)
	}
	if a := pktPrepItemOf(t, r, "db-account"); a.State != "missing" || !strings.Contains(a.What, "'pkt-user01'@'%'") {
		t.Fatalf("account %+v", a)
	}
	if len(f.calls) != 2 {
		t.Fatalf("check ran %d scripts, want the directory's and the server's", len(f.calls))
	}

	f.calls = nil
	r = pktPrepare(context.Background(), e, "create", f.exec)
	if !r.Ready || r.Missing != 0 || r.Password == "" || r.LoginUser != "pkt-user01" {
		t.Fatalf("create: %+v", r)
	}
	if pktPrepItemOf(t, r, "directory-user").State != "created" || pktPrepItemOf(t, r, "db-account").State != "created" {
		t.Fatalf("items %+v", r.Items)
	}
	if f.dirPW != r.Password {
		t.Fatalf("the directory got another password than the answer's")
	}
	if len(r.Removable) != 2 {
		t.Fatalf("removable %v", r.Removable)
	}
	// The CREATE USER is mapped and labelled.
	var create string
	for _, c := range f.calls {
		if q := f.envOf(c.env, "Q"); strings.HasPrefix(q, "CREATE USER") {
			create = q
		}
	}
	if create != "CREATE USER 'pkt-user01'@'%' IDENTIFIED WITH authentication_ldap_simple COMMENT '"+pktPrepLabel+"'" {
		t.Fatalf("create %q", create)
	}
	pktPrepNoSecretInEnv(t, f, r.Password, e.DBAdminPW, e.DirAdminPW)
	// The admin password is the first line of the database script's input, the LDAP
	// admin's the first of the directory's, the new password the second.
	for _, c := range f.calls {
		switch c.script {
		case pktPrepMySQLScript:
			if c.stdin != e.DBAdminPW+"\n" {
				t.Errorf("mysql stdin %q", c.stdin)
			}
		case pktPrepLDAPScript:
			if !strings.HasPrefix(c.stdin, e.DirAdminPW+"\n") {
				t.Errorf("ldap stdin does not start with the admin's password")
			}
		}
	}

	// A later check knows the user and the account, and never the password.
	f.calls = nil
	again := pktPrepare(context.Background(), e, "check", f.exec)
	b, _ := json.Marshal(again)
	if strings.Contains(string(b), r.Password) || again.Password != "" {
		t.Fatalf("the password is in a later answer: %s", b)
	}
	if !again.Ready || !pktPrepItemOf(t, again, "directory-user").ByPackets {
		t.Fatalf("after create: %+v", again)
	}
	// Create again resets the password of the user Packets made, and makes no second account.
	f.calls = nil
	r2 := pktPrepare(context.Background(), e, "create", f.exec)
	if pktPrepItemOf(t, r2, "directory-user").State != "reset" || r2.Password == "" || r2.Password == r.Password {
		t.Fatalf("create again: %+v", r2)
	}
	for _, c := range f.calls {
		if strings.HasPrefix(f.envOf(c.env, "Q"), "CREATE USER") {
			t.Fatal("a second CREATE USER")
		}
	}
}

// A user someone made by hand is neither reset nor removed, and no password is returned.
func TestPktPrepExistingUserKept(t *testing.T) {
	f := &pktPrepFake{configOK: true, dirExists: true, dbExists: true, dbPlugin: "authentication_ldap_simple"}
	e := pktPrepTestEnv(pktEngineMySQL, "ldap", "intranet")
	r := pktPrepare(context.Background(), e, "create", f.exec)
	if r.Password != "" || f.dirPW != "" {
		t.Fatal("a user not made by Packets got a new password")
	}
	if d := pktPrepItemOf(t, r, "directory-user"); d.State != "ok" || d.ByPackets || !strings.Contains(d.Note, "type its password") {
		t.Fatalf("directory user %+v", d)
	}
	if !r.Ready || len(r.Removable) != 0 {
		t.Fatalf("ready %v removable %v", r.Ready, r.Removable)
	}
	r = pktPrepare(context.Background(), e, "cleanup", f.exec)
	if !f.dirExists || !f.dbExists {
		t.Fatal("cleanup removed what Packets did not make")
	}
	if pktPrepItemOf(t, r, "directory-user").State != "kept" || pktPrepItemOf(t, r, "db-account").State != "kept" {
		t.Fatalf("cleanup items %+v", r.Items)
	}
}

// An account with another plugin is not mapped to the directory, and is not touched.
func TestPktPrepMySQLNotMapped(t *testing.T) {
	f := &pktPrepFake{configOK: true, dbExists: true, dbPlugin: "caching_sha2_password"}
	r := pktPrepare(context.Background(), pktPrepTestEnv(pktEngineMySQL, "ldap", "intranet"), "check", f.exec)
	if a := pktPrepItemOf(t, r, "db-account"); a.State != "cannot" || !strings.Contains(a.Note, "caching_sha2_password") {
		t.Fatalf("account %+v", a)
	}
}

func TestPktPrepMySQLReadOnlyAndUnconfigured(t *testing.T) {
	f := &pktPrepFake{configOK: true, readOnly: true}
	r := pktPrepare(context.Background(), pktPrepTestEnv(pktEngineMySQL, "ldap", "intranet"), "create", f.exec)
	if a := pktPrepItemOf(t, r, "db-account"); a.State != "cannot" || !strings.Contains(a.Note, "read-only") {
		t.Fatalf("account on a replica %+v", a)
	}
	if f.dbExists {
		t.Fatal("an account was made on a read-only server")
	}

	f = &pktPrepFake{}
	r = pktPrepare(context.Background(), pktPrepTestEnv(pktEngineMySQL, "ldap", "intranet"), "create", f.exec)
	if c := pktPrepItemOf(t, r, "server-config"); c.State != "cannot" || !strings.Contains(c.Note, "turn on LDAP") {
		t.Fatalf("config %+v", c)
	}
	if f.dirExists || f.dbExists || r.Password != "" {
		t.Fatal("something was made for a server that cannot take the login")
	}
}

func TestPktPrepPostgresLDAP(t *testing.T) {
	f := &pktPrepFake{configOK: true}
	e := pktPrepTestEnv(pktEnginePostgres, "ldap", "sambaad")
	r := pktPrepare(context.Background(), e, "create", f.exec)
	if !r.Ready || r.Password == "" {
		t.Fatalf("create: %+v", r)
	}
	var create string
	for _, c := range f.calls {
		if q := f.envOf(c.env, "Q"); strings.HasPrefix(q, "CREATE ROLE") {
			create = q
		}
		if c.script == pktPrepSambaScript && f.envOf(c.env, "DO") == "create" && c.stdin != r.Password+"\n" {
			t.Errorf("samba stdin is not the new password")
		}
	}
	if create != `CREATE ROLE "pkt-user01" LOGIN; COMMENT ON ROLE "pkt-user01" IS '`+pktPrepLabel+`'` {
		t.Fatalf("create %q", create)
	}
	pktPrepNoSecretInEnv(t, f, r.Password, e.DBAdminPW)
	if q := pktPrepPostgresSQL("check", "pkt-user01"); !strings.Contains(q, "auth_method = 'ldap'") || !strings.Contains(q, "rolname = 'pkt-user01'") {
		t.Fatalf("check sql %q", q)
	}

	f = &pktPrepFake{}
	r = pktPrepare(context.Background(), e, "check", f.exec)
	if c := pktPrepItemOf(t, r, "server-config"); c.State != "cannot" || !strings.Contains(c.Note, "pg_hba.conf has no ldap line") {
		t.Fatalf("config %+v", c)
	}
}

func TestPktPrepMongoKerberos(t *testing.T) {
	f := &pktPrepFake{configOK: true, realm: "EXAMPLE.NET", keytab: true, spn: true, kinit: true}
	e := pktPrepTestEnv(pktEngineMongoDB, "kerberos", "sambaad")
	e.DBPort = 27017
	r := pktPrepare(context.Background(), e, "check", f.exec)
	if r.LoginUser != "pkt-user01@EXAMPLE.NET" {
		t.Fatalf("login user %q", r.LoginUser)
	}
	if c := pktPrepItemOf(t, r, "client-kerberos"); c.State != "cannot" || !strings.Contains(c.Note, "krb5.conf") || c.Node != "client-01" {
		t.Fatalf("client %+v", c)
	}
	for _, id := range []string{"keytab", "service-principal"} {
		if it := pktPrepItemOf(t, r, id); it.State != "ok" {
			t.Fatalf("%s %+v", id, it)
		}
	}
	if it := pktPrepItemOf(t, r, "service-principal"); it.What != "service principal mongodb/db-01.example.net" {
		t.Fatalf("spn %q", it.What)
	}
	if it := pktPrepItemOf(t, r, "directory-user"); it.What != "Kerberos principal pkt-user01@EXAMPLE.NET" {
		t.Fatalf("principal %q", it.What)
	}
	f.krb5conf = true
	r = pktPrepare(context.Background(), e, "create", f.exec)
	if !r.Ready || r.Password == "" {
		t.Fatalf("create: %+v", r)
	}
	for _, c := range f.calls {
		if c.script == pktPrepMongoScript && f.envOf(c.env, "DO") == "create" && f.envOf(c.env, "NAME") != "pkt-user01@EXAMPLE.NET" {
			t.Fatalf("the $external user is %q", f.envOf(c.env, "NAME"))
		}
		if c.script == pktPrepSambaScript && f.envOf(c.env, "SPN") != "mongodb/db-01.example.net" {
			t.Fatalf("spn env %v", c.env)
		}
	}
	pktPrepNoSecretInEnv(t, f, r.Password, e.DBAdminPW)

	// Without a keytab the login cannot pass, and the answer says to redeploy.
	f2 := &pktPrepFake{configOK: true, realm: "EXAMPLE.NET", spn: true, kinit: true, krb5conf: true}
	r = pktPrepare(context.Background(), e, "check", f2.exec)
	if k := pktPrepItemOf(t, r, "keytab"); k.State != "cannot" || !strings.Contains(k.Note, "deploy it again") {
		t.Fatalf("keytab %+v", k)
	}
}

// Cleanup removes what carries the label, the account before the user.
func TestPktPrepCleanup(t *testing.T) {
	f := &pktPrepFake{configOK: true}
	e := pktPrepTestEnv(pktEnginePostgres, "ldap", "intranet")
	e.DBPort = 5432
	pktPrepare(context.Background(), e, "create", f.exec)
	f.calls = nil
	r := pktPrepare(context.Background(), e, "cleanup", f.exec)
	if f.dirExists || f.dbExists {
		t.Fatalf("left behind: directory %v, role %v", f.dirExists, f.dbExists)
	}
	if pktPrepItemOf(t, r, "directory-user").State != "removed" || pktPrepItemOf(t, r, "db-account").State != "removed" {
		t.Fatalf("items %+v", r.Items)
	}
	if r.Ready || r.Password != "" || len(r.Removable) != 0 {
		t.Fatalf("after cleanup: %+v", r)
	}
	order := []string{}
	for _, c := range f.calls {
		if q := f.envOf(c.env, "Q"); strings.HasPrefix(q, "DROP ROLE") {
			order = append(order, "role")
		}
		if f.envOf(c.env, "DO") == "drop" {
			order = append(order, "user")
		}
	}
	if strings.Join(order, ",") != "role,user" {
		t.Fatalf("removal order %v", order)
	}
}

// An error from a node never carries a secret this call holds.
func TestPktPrepErrorMasked(t *testing.T) {
	e := pktPrepTestEnv(pktEngineMySQL, "ldap", "intranet")
	f := &pktPrepFake{configOK: true, failDir: "ldap_bind: Invalid credentials for " + e.DirAdminPW}
	r := pktPrepare(context.Background(), e, "create", f.exec)
	b, _ := json.Marshal(r)
	if strings.Contains(string(b), e.DirAdminPW) {
		t.Fatalf("the LDAP admin's password is in the answer: %s", b)
	}
	if d := pktPrepItemOf(t, r, "directory-user"); d.State != "error" || r.Password != "" {
		t.Fatalf("directory user %+v", d)
	}
	if f.dbExists {
		t.Fatal("the account was made although the user could not be")
	}
}

func TestPktPrepProblems(t *testing.T) {
	e := pktPrepTestEnv(pktEngineMySQL, "ldap", "intranet")
	e.Problems = []string{"db-01 does not authenticate against a directory"}
	f := &pktPrepFake{}
	r := pktPrepare(context.Background(), e, "create", f.exec)
	if len(f.calls) != 0 || r.Ready || r.Items[0].State != "cannot" {
		t.Fatalf("a path that cannot take the login ran %d scripts: %+v", len(f.calls), r)
	}
}

func TestPktPrepUserNames(t *testing.T) {
	for _, u := range []string{"pkt-user01", "alice", "Bob.Smith", "u_1"} {
		if why := pktPrepCheckUser(u); why != "" {
			t.Errorf("%s refused: %s", u, why)
		}
	}
	for _, u := range []string{"root", "Administrator", "postgres", "svc-postgres-db", "krbtgt", "a'b", "a b", "-x", "", strings.Repeat("a", 33), "a\"b", "a;b"} {
		if pktPrepCheckUser(u) == "" {
			t.Errorf("%q accepted", u)
		}
	}
	for i := 0; i < 50; i++ {
		pw := pktPrepPassword()
		if len(pw) != 22 || strings.ContainsAny(pw, "'\"\\$`:\n ") || !strings.ContainsAny(pw, "23456789") {
			t.Fatalf("password %q", pw)
		}
	}
}

func TestPktPrepKV(t *testing.T) {
	kv := pktPrepKV("realm=EX\nexists=1\nnoise line\nlabel=1\nexists=0\n")
	if kv["realm"] != "EX" || kv["exists"] != "1" || kv["label"] != "1" || len(kv) != 3 {
		t.Fatalf("%v", kv)
	}
}

// The capture keeps the request that started it, for Capture again, without the action's
// password or confirmation.
func TestPktCaptureRequestHasNoPassword(t *testing.T) {
	a := &App{}
	body := &pktStartBody{Recipe: "directory-login", Seconds: 30,
		Taps:   []pktTapSpec{{StackID: 7, NodeID: "n1", PathFilter: "port 3306", Role: "server"}, {StackID: 7, NodeID: "n2", Role: "client"}},
		Action: &pktActionSpec{Kind: pktActNone, User: "pkt-user01", Password: "Pkt-Secret-123", Confirm: "db-01", Statement: "SELECT 'Pkt-Secret-123'"}}
	c := &pktCapture{}
	if err := a.pktPrepareAction(body, c); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(c)
	if strings.Contains(string(b), "Pkt-Secret-123") || strings.Contains(string(b), `"confirm"`) {
		t.Fatalf("the capture shows the password or confirmation: %s", b)
	}
	if c.Request == nil || c.Request.Recipe != "directory-login" || len(c.Request.Taps) != 2 || c.Request.Taps[0].PathFilter != "port 3306" ||
		c.Request.Action.User != "pkt-user01" {
		t.Fatalf("request %+v", c.Request)
	}
	if body.Action.Password != "Pkt-Secret-123" {
		t.Fatal("the run's own action lost its password")
	}
}

// "Secret in the clear" names whose secret it is.
func TestPktSecretClearNamesTheBind(t *testing.T) {
	s := pktSecret{Kind: "password", Proto: "LDAP", Bytes: 17, Who: "cn=admin,dc=example,dc=net"}
	want := "LDAP password of cn=admin,dc=example,dc=net, 17 bytes, crossed ps-01 → intranet-01 unencrypted. It is in this capture (masked here)."
	if got := pktSecretClearText(s, "ps-01", "intranet-01"); got != want {
		t.Fatalf("got %q", got)
	}
	s.Who = ""
	if got := pktSecretClearText(s, "ps-01", "intranet-01"); !strings.HasPrefix(got, "LDAP password, 17 bytes") {
		t.Fatalf("got %q", got)
	}
}

// The decoders say whose secret it is: the bind's DN, the PLAIN authcid, the login's user.
func TestPktSecretWho(t *testing.T) {
	data := []byte("\x00ldapuser\x00mongo-ldap-pw")
	bin := bkey(bsonBinary, "payload")
	l := make([]byte, 4)
	binary.LittleEndian.PutUint32(l, uint32(len(data)))
	bin = append(append(append(bin, l...), 0), data...)
	cmd := bdoc(bInt32("saslStart", 1), bStr("mechanism", "PLAIN"), bin, bStr("$db", "$external"))
	_, d := secretCap(t, mongoTestPort, pktEngineMongoDB, nil, mongoMsg(1, 0, cmd, ""), okReply(1))
	if p := packetNo(d, 3); len(p.Secrets) != 1 || p.Secrets[0].Who != "ldapuser" {
		t.Errorf("mongo PLAIN secrets %+v", p.Secrets)
	}

	scramble := []byte("0123456789abcdefghij")
	hr := make([]byte, 32)
	binary.LittleEndian.PutUint32(hr, 0x000a8205|mysqlCapPluginAuth|mysqlCapSecureConnection)
	hr = append(hr, "appuser\x00"...)
	hr = append(hr, byte(len(scramble)))
	hr = append(hr, scramble...)
	hr = append(hr, "mysql_native_password\x00"...)
	_, d = secretCap(t, 3306, pktEngineMySQL, nil, nil, greeting("8.0.46"), mysqlPkt(1, hr), okPacket(2, 0, 0))
	found := false
	for _, p := range d.Packets {
		for _, s := range p.Secrets {
			found = found || s.Who == "appuser"
		}
	}
	if !found {
		t.Error("the MySQL login's scramble does not name appuser")
	}

	b := newPcap(pktLinkEther)
	s := newLDAPSession(b, true)
	s.send(1, ldapBindSimple(1, "cn=admin,dc=example,dc=net", "Ldap-Admin-Pw9"))
	d = decodeAny(t, b.buf)
	if p := packetNo(d, 3); len(p.Secrets) != 1 || p.Secrets[0].Who != "cn=admin,dc=example,dc=net" {
		t.Errorf("ldap bind secrets %+v", p.Secrets)
	}
}

func TestPktPrepCLI(t *testing.T) {
	o, err := pktCLIParseRun([]string{"directory-login", "--stack", "lab", "--from", "ps-02", "--to", "ps-01", "--prepare"})
	if err != nil || !o.Prepare {
		t.Fatalf("%+v %v", o, err)
	}
	res := pktPrepResult{Recipe: "directory-login", Engine: "mysql", Auth: "ldap", User: "pkt-user01", Password: "Pkt-NotPrinted-1",
		Items: []pktPrepItem{{ID: "directory-user", What: "directory user pkt-user01", Node: "intranet-01", State: "created", ByPackets: true},
			{ID: "db-account", What: "MySQL account", Node: "ps-01", State: "created", ByPackets: true}},
		Removable: []string{"directory user pkt-user01 on intranet-01"}}
	txt := pktCLIPrepText(res)
	if strings.Contains(txt, res.Password) || !strings.Contains(txt, "created  directory user pkt-user01 on intranet-01") ||
		!strings.Contains(txt, "dbcanvas packets cleanup directory-login") {
		t.Fatalf("text %q", txt)
	}
	if err := pktCLIPrepBlocking(res); err != nil {
		t.Fatal(err)
	}
	res.Items = append(res.Items, pktPrepItem{ID: "keytab", What: "keytab /etc/mongod.keytab", State: "cannot"})
	if err := pktCLIPrepBlocking(res); err == nil || !strings.Contains(err.Error(), "keytab") {
		t.Fatalf("blocking %v", err)
	}
	if c := cliCommandByName("packets cleanup"); c.Args != "NAME" {
		t.Fatalf("packets cleanup %+v", c)
	}
}
