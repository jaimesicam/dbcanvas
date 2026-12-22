package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/bson"
)

// Beyond the limit the page says so, and a grant that was not asked for is not a difference.
func TestDexMembersUsersLimitLive(t *testing.T) {
	was := dexUserMax
	dexUserMax = 1
	defer func() { dexUserMax = was }()
	app, st := membersLive(t, dexMySQL)
	r := membersCall(t, app, "GET", fmt.Sprintf("/api/dbexplorer/connections/%d~n~x1/members/users", st.ID), "")
	if n := dexStr(r["note"]); !strings.Contains(n, "On pxc-1, there are ") || !strings.Contains(n, "the grants of the first 1 were read") {
		t.Error(n)
	}
}

func TestDexUserRows(t *testing.T) {
	f := func(n, s, v string) dexFact { return dexFact{Name: n, Sub: s, Val: v} }
	reads := []dexUsersRead{
		{facts: []dexFact{f("a", "GRANT X", dexGranted), f("a", dexPwRow, "h1"), f("b", "GRANT Y", dexGranted)}},
		{facts: []dexFact{f("a", dexPwRow, "h2")}, noGrants: map[string]bool{"a": true}},
		{noPw: true},
	}
	ok := []bool{true, true, true}
	rows := dexLineUp([][]dexFact{reads[0].facts, reads[1].facts, reads[2].facts}, ok)
	dexUserRows(rows, reads, ok)
	b, _ := json.Marshal(rows)
	want := `[{"name":"a","sub":"GRANT X","cells":["granted","not read",null],"differs":true,"odd":[0,2]},` +
		`{"name":"a","sub":"password","cells":["set (A)","set (B)","not read"],"differs":true,"odd":[0,1]},` +
		`{"name":"b","sub":"GRANT Y","cells":["granted",null,null],"differs":true,"odd":[0]}]`
	if string(b) != want {
		t.Errorf("%s", b)
	}
}

func TestDexMembersMongoPasswordsLive(t *testing.T) {
	c, ad := dexMongoLive(t)
	ctx := context.Background()
	db := c.Database("fixa_users")
	drop := func() { _ = db.RunCommand(ctx, bson.D{{Key: "dropAllUsersFromDatabase", Value: 1}}).Err() }
	drop()
	defer drop()
	read := func(pw string) map[string]string {
		t.Helper()
		drop()
		if err := db.RunCommand(ctx, bson.D{{Key: "createUser", Value: "u"}, {Key: "pwd", Value: pw}, {Key: "roles", Value: bson.A{"read"}}}).Err(); err != nil {
			t.Fatal(err)
		}
		r, err := dexReadUsers(ctx, ad, dexMongoDB)
		if err != nil || r.noPw || len(r.notes) > 0 {
			t.Fatal(err, r)
		}
		out := map[string]string{}
		for _, f := range r.facts {
			if f.Name == "u@fixa_users" {
				out[f.Sub] = f.Val
			}
		}
		return out
	}
	a, b := read("one"), read("two")
	if len(a[dexPwRow]) != 64 || a[dexPwRow] == b[dexPwRow] || !strings.Contains(a["signs in with"], "SCRAM-SHA-256") || a["role read on fixa_users"] != dexGranted {
		t.Errorf("%v %v", a, b)
	}
}

// The proxies an operator runs: which pods they are, what is asked of each, and why one is not read.
func TestDexPodProxies(t *testing.T) {
	pods := func(items string) []dexPod {
		var list struct{ Items []dexPod }
		if err := json.Unmarshal([]byte(`{"items":[`+items+`]}`), &list); err != nil {
			t.Fatal(err)
		}
		return list.Items
	}
	const ready = `"status":{"podIP":"10.42.0.9","conditions":[{"type":"Ready","status":"True"}]}`
	var asked []string
	out := map[string]string{}
	dexPodExecStub = func(e k8sEndpoint, script, input string) (ExecResult, error) {
		asked = append(asked, e.Pod+"/"+e.Container)
		if strings.Contains(script, "hunter2") {
			t.Error("a password on a command line")
		}
		if e.Engine == dexMySQL && !strings.HasPrefix(input, "hunter2\nSELECT 'kept'") {
			t.Errorf("%q", input)
		}
		if out[e.Pod] == "" {
			return ExecResult{Code: 127, Stderr: "sh: mysql: not found"}, nil
		}
		return ExecResult{Stdout: out[e.Pod]}, nil
	}
	defer func() { dexPodExecStub = nil }()
	a, ctx := newTestApp(t), context.Background()

	my := k8sEndpoint{Engine: dexMySQL, CRName: "c1", FrameID: "f", Operator: "pxc"}
	l := `"labels":{"app.kubernetes.io/instance":"c1","app.kubernetes.io/component":"`
	list := pods(`{"metadata":{"name":"c1-pxc-0",` + l + `pxc"}},` + ready + `},
	  {"metadata":{"name":"c1-proxysql-0",` + l + `proxysql"}},"spec":{"containers":[{"name":"pxc-monit"},{"name":"proxysql"}]},` + ready + `},
	  {"metadata":{"name":"c1-proxysql-1",` + l + `proxysql"}},"spec":{"containers":[{"name":"proxysql"}]},` + ready + `},
	  {"metadata":{"name":"c1-proxysql-2",` + l + `proxysql"}}},
	  {"metadata":{"name":"c1-haproxy-0",` + l + `haproxy"}},` + ready + `}`)
	c := dexCluster{Engine: dexMySQL}
	dexPodMembers(&c, 7, my, list)
	ps := dexPodProxies(my, list)
	if c.Proxies != 3 || len(ps) != 3 || len(c.Members) != 1 {
		t.Fatalf("%+v %+v", c, ps)
	}
	out["c1-proxysql-0"] = "kept\tapp\tpw\t10\t1\nlive\tapp\tpw\t10\t1\ngroup\t10\t3\n"
	var said []string
	for _, p := range ps {
		p.pass = "hunter2"
		got, err := a.dexProxyListOf(ctx, Stack{}, p)
		if err != nil {
			said = append(said, err.Error())
		} else if u, ok := got.find("app"); !ok || u.secret != "pw" || got.addr != "10.42.0.9" {
			t.Errorf("%+v", got)
		}
	}
	if strings.Join(said, "|") != "the admin interface refused: sh: mysql: not found|its pod is not ready" || strings.Join(asked, " ") != "c1-proxysql-0/proxysql c1-proxysql-1/proxysql" {
		t.Error(said, asked)
	}

	pg := k8sEndpoint{Engine: dexPostgres, CRName: "c1", FrameID: "f", Operator: "pg"}
	list = pods(`{"metadata":{"name":"c1-pgbouncer-x","labels":{"postgres-operator.crunchydata.com/cluster":"c1","postgres-operator.crunchydata.com/role":"pgbouncer"}},"spec":{"containers":[{"name":"pgbouncer"}]},` + ready + `},
	  {"metadata":{"name":"c1-pooler-rw-x","labels":{"cnpg.io/poolerName":"c1-pooler-rw","cnpg.io/podRole":"pooler"}},"spec":{"containers":[{"name":"pgbouncer"}]},` + ready + `},
	  {"metadata":{"name":"c2-pooler-rw-x","labels":{"cnpg.io/poolerName":"c2-pooler-rw","cnpg.io/podRole":"pooler"}},` + ready + `}`)
	ps = dexPodProxies(pg, list)
	if len(ps) != 2 {
		t.Fatalf("%+v", ps)
	}
	out["c1-pgbouncer-x"] = "##CONF\tmd5\tSELECT username, password from pgbouncer.get_auth($1)\n##FILE\n\"_crunchypgbouncer\" \"SCRAM-SHA-256$x\"\n\n##USERS\n"
	out["c1-pooler-rw-x"] = "##NONE\n"
	if got, err := a.dexProxyListOf(ctx, Stack{}, ps[0]); err != nil || !got.looksUp || len(got.users) != 1 {
		t.Errorf("%+v %v", got, err)
	}
	if _, err := a.dexProxyListOf(ctx, Stack{}, ps[1]); err == nil || err.Error() != "its configuration file was not found" {
		t.Error(err)
	}
	// An account is not "missing from the list" of a proxy whose list was not read.
	rows := dexProxyTable(dexPostgres, ps[:1], []dexProxyList{{}}, []*dexError{{Message: "x"}}, []dexMember{{Label: "p"}}, [][]dexServerAccount{{{name: "app", login: true}}})
	if len(rows) != 1 || rows[0].Differs || rows[0].Expected != "" {
		t.Errorf("%+v", rows)
	}
}

func TestDexPgBouncerScript(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write("psql", "#!/bin/sh\ncase \"$*\" in *\"-h /run/x -U pgbouncer -p 6500\"*) printf 'app\\ttransaction\\n';; *) exit 2;; esac\n", 0o755)
	users := write("users.txt", "\"pool\" \"pw\"\n", 0o600)
	ini := write("a.ini", "[pgbouncer]\nauth_type = scram-sha-256\nauth_file = "+users+"\nauth_query = SELECT 1\nlisten_port = 6500\nunix_socket_dir = /run/x\n", 0o600)
	run := func(ini string) string {
		cmd := exec.Command("sh", "-c", "INI='"+ini+"'\n"+dexPgBouncerUsersScript)
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		b, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	l := dexPgBouncerUsers(run(filepath.Join(dir, "none.ini") + " " + ini))
	if len(l.users) != 2 || l.users[0].secret != "pw" || l.users[1].name != "app" || !l.looksUp {
		t.Errorf("%+v", l)
	}
	if got := run(filepath.Join(dir, "none.ini")); got != "##NONE\n" {
		t.Errorf("%q", got)
	}
}
