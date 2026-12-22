package main

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

func dexCell1(mx dexAccessMatrix, account, action string) dexCan {
	for _, r := range mx.Rows {
		if r.Account == account {
			return r.Can[action]
		}
	}
	return dexCan{Why: "no such account"}
}

func TestDexAccessLiveMySQL(t *testing.T) {
	a, tg := dexLive(t, dexMySQL)
	ctx := context.Background()
	ad, _ := a.dexOpen(ctx, tg)
	defer ad.Close()
	db := ad.(*dexMySQLAdapter).db
	drop := []string{"DROP USER IF EXISTS checks_u@'%', checks_v@'%', checks_g@'%'", "DROP ROLE IF EXISTS checks_ro, checks_rw", "DROP DATABASE IF EXISTS checks_acc"}
	for _, s := range append(append([]string{}, drop...), "CREATE DATABASE checks_acc", "CREATE TABLE checks_acc.t (id INT PRIMARY KEY, a INT)", "CREATE TABLE checks_acc.t2 (id INT PRIMARY KEY)",
		"CREATE ROLE checks_ro, checks_rw", "GRANT SELECT ON `checks\\_%`.* TO checks_ro", "GRANT INSERT ON checks_acc.t TO checks_rw",
		"CREATE USER checks_u@'%' IDENTIFIED BY 'Secret-1x'", "GRANT checks_ro, checks_rw TO checks_u@'%'", "SET DEFAULT ROLE checks_ro TO checks_u@'%'", "GRANT UPDATE (a) ON checks_acc.t TO checks_u@'%'",
		"CREATE USER checks_v@'%' IDENTIFIED BY 'Secret-1x' ACCOUNT LOCK", "GRANT DELETE ON *.* TO checks_v@'%'") {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	defer func() {
		for _, s := range drop {
			_, _ = db.Exec(s)
		}
	}()
	list, stmts, _, err := dexAccounts(ctx, ad, dexMySQL)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]dexAccount{}
	for _, x := range list {
		by[x.Name] = x
	}
	if by["checks_ro"].Login || !by["checks_u"].Login || !by["checks_v"].Locked || len(by["checks_u"].Roles) != 2 {
		t.Errorf("%+v", by)
	}
	mx, err := dexAccessOn(ctx, ad, dexMySQL, dexObjectRef{Database: "checks_acc", Name: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if c := dexCell1(mx, "checks_u@%", "SELECT"); !c.Can || !strings.Contains(c.Why, "through the role 'checks_ro'@'%'") {
		t.Errorf("%+v", c)
	}
	if c := dexCell1(mx, "checks_u@%", "INSERT"); c.Can || !strings.Contains(c.Why, "SET ROLE") {
		t.Errorf("a role that is not active does not count: %+v", c)
	}
	if c := dexCell1(mx, "checks_u@%", "UPDATE"); !c.Can || c.Part != "a" {
		t.Errorf("%+v", c)
	}
	if c := dexCell1(mx, "checks_v@%", "DELETE"); !c.Can {
		t.Errorf("%+v", c)
	}
	if c := dexCell1(mx, "checks_v@%", "SELECT"); c.Can {
		t.Errorf("%+v", c)
	}
	mx, _ = dexAccessOn(ctx, ad, dexMySQL, dexObjectRef{Database: "checks_acc", Name: "t2"})
	if c := dexCell1(mx, "checks_u@%", "UPDATE"); c.Can {
		t.Errorf("%+v", c)
	}
	grants, _, err := dexGrants(ctx, ad, dexMySQL, "checks_u", "%")
	if err != nil || len(grants) < 3 {
		t.Errorf("%v %v", grants, err)
	}
	out, _ := json.Marshal([]any{list, grants, stmts, mx})
	if strings.Contains(string(out), "$A$") || strings.Contains(string(out), "Secret-1x") {
		t.Error("a hash is shown")
	}
}

func TestDexMyGrantText(t *testing.T) {
	for in, want := range map[string]string{
		"GRANT USAGE ON *.* TO `a`@`%` IDENTIFIED BY PASSWORD '*94BDCEBE19083CE2A1F959FD02F964C7AF4CFC29'":                            "GRANT USAGE ON *.* TO `a`@`%`",
		"GRANT ALL PRIVILEGES ON *.* TO `r`@`l` IDENTIFIED VIA mysql_native_password USING '*94BDC' OR unix_socket WITH GRANT OPTION": "GRANT ALL PRIVILEGES ON *.* TO `r`@`l` WITH GRANT OPTION",
		"GRANT SELECT ON `d`.* TO `a`@`%` WITH GRANT OPTION":                                                                          "GRANT SELECT ON `d`.* TO `a`@`%` WITH GRANT OPTION",
	} {
		if got := dexGrantText(in); got != want {
			t.Errorf("%q", got)
		}
	}
	m := dexMyAccess{grants: []dexMyGrant{{who: "u", db: "shop%", priv: "SELECT"}, {who: "u", db: `shop\_eu`, priv: "INSERT"}, {who: "g", priv: "INSERT"}},
		revoked: map[string]map[string]bool{"g\x00mysql": {"INSERT": true}}}
	if f, _ := m.find("u", "shop_us", "", "SELECT"); f == "" {
		t.Error("a pattern matches")
	}
	if f, _ := m.find("u", "shop_eu", "", "SELECT"); f != "" {
		t.Error("the most specific entry is the only one used")
	}
	if f, _ := m.find("g", "mysql", "user", "INSERT"); f != "" {
		t.Error("a partial revoke takes it back")
	}
}

func TestDexAccessLivePostgres(t *testing.T) {
	db := dexPGTestDB(t, "checks_acc")
	roles := []string{"checks_u", "checks_v", "checks_ro"}
	clean := func() {
		for _, r := range roles {
			_, _ = db.Exec("DROP OWNED BY " + r)
			_, _ = db.Exec("DROP ROLE IF EXISTS " + r)
		}
	}
	clean()
	t.Cleanup(clean)
	dexPGDo(t, db, `CREATE TABLE t (id int PRIMARY KEY, a int)`, `CREATE SCHEMA s2`, `CREATE TABLE s2.t (id int)`,
		`CREATE ROLE checks_ro`, `CREATE ROLE checks_u LOGIN PASSWORD 'Secret-1x' IN ROLE checks_ro VALID UNTIL '2020-01-01'`, `CREATE ROLE checks_v LOGIN`,
		`GRANT SELECT ON t TO checks_ro`, `GRANT UPDATE (a) ON t TO checks_u`, `GRANT DELETE ON t TO PUBLIC`, `GRANT SELECT ON s2.t TO checks_v`)
	a, tg := dexLive(t, dexPostgres)
	ctx := context.Background()
	ad, _ := a.dexOpen(ctx, tg)
	defer ad.Close()
	list, _, _, err := dexAccounts(ctx, ad, dexPostgres)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range list {
		if x.Name == "checks_u" && (!strings.HasPrefix(x.Expiry, "expired") || len(x.Roles) != 1) {
			t.Errorf("%+v", x)
		}
	}
	mx, err := dexAccessOn(ctx, ad, dexPostgres, dexObjectRef{Database: "checks_acc", Name: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if c := dexCell1(mx, "checks_u", "SELECT"); !c.Can || !strings.Contains(c.Why, "the role checks_ro") {
		t.Errorf("%+v", c)
	}
	if c := dexCell1(mx, "checks_u", "UPDATE"); !c.Can || c.Part != "a" {
		t.Errorf("%+v", c)
	}
	if c := dexCell1(mx, "checks_v", "DELETE"); !c.Can || !strings.Contains(c.Why, "everyone") {
		t.Errorf("%+v", c)
	}
	if c := dexCell1(mx, "checks_v", "OWNER"); c.Can {
		t.Errorf("%+v", c)
	}
	if c := dexCell1(mx, "postgres", "INSERT"); !c.Can || !strings.Contains(c.Why, "superuser") {
		t.Errorf("%+v", c)
	}
	mx, _ = dexAccessOn(ctx, ad, dexPostgres, dexObjectRef{Database: "checks_acc", Schema: "s2", Name: "t"})
	if c := dexCell1(mx, "checks_v", "SELECT"); c.Can || !strings.Contains(c.Why, "USAGE") {
		t.Errorf("a grant on the table is no use without the schema: %+v", c)
	}
	if mx, err = dexAccessOn(ctx, ad, dexPostgres, dexObjectRef{Database: "checks_acc", Schema: "public"}); err != nil || !dexCell1(mx, "checks_v", "USAGE").Can {
		t.Errorf("%v", err)
	}
	g, _, err := dexGrants(ctx, ad, dexPostgres, "checks_u", "")
	if err != nil || len(g) != 1 && len(g) != 2 {
		t.Errorf("%v %v", g, err)
	}
}

func TestDexAccessLiveValkey(t *testing.T) {
	a, tg := dexLive(t, dexValkey)
	ctx := context.Background()
	ad, _ := a.dexOpen(ctx, tg)
	if _, err := dexVKDo(ctx, ad, "ACL", "SETUSER", "checks_u", "on", ">Secret-1x", "~app:*", "+get"); err != nil {
		t.Fatal(err)
	}
	defer dexVKDo(ctx, ad, "ACL", "DELUSER", "checks_u")
	list, _, _, err := dexAccounts(ctx, ad, dexValkey)
	out, _ := json.Marshal(list)
	if err != nil || !strings.Contains(string(out), "app:*") || len(dexHashLike.FindString(string(out))) > 0 {
		t.Errorf("%v %s", err, out)
	}
	mx, err := dexAccessOn(ctx, ad, dexValkey, dexObjectRef{Name: "app:1"})
	if err != nil || !dexCell1(mx, "checks_u", "GET").Can || dexCell1(mx, "checks_u", "SET").Can || !dexCell1(mx, "default", "DEL").Can {
		t.Errorf("%v %+v", err, mx)
	}
}

func TestDexAccessMongo(t *testing.T) {
	raw := json.RawMessage(`{"users":[{"user":"app","db":"admin","roles":[{"role":"read","db":"shop"}],"mechanisms":["SCRAM-SHA-256"],
	  "inheritedPrivileges":[{"resource":{"db":"shop","collection":""},"actions":["find"]},{"resource":{"cluster":true},"actions":["ping"]}]}],"ok":1}`)
	us, err := dexMGParseUsers(raw)
	if err != nil || len(us) != 1 {
		t.Fatal(err)
	}
	row := dexMGCan(us[0], dexObjectRef{Database: "shop", Name: "orders"})
	if !row.Can["find"].Can || row.Can["insert"].Can || !strings.Contains(row.Can["find"].Why, "read@shop") {
		t.Errorf("%+v", row)
	}
	if dexMGCan(us[0], dexObjectRef{Database: "other", Name: "orders"}).Can["find"].Can || dexMGCan(us[0], dexObjectRef{Database: "shop", Name: "system.users"}).Can["find"].Can {
		t.Error("another database, or a system collection")
	}
}

func TestDexHeldAccounts(t *testing.T) {
	a := newTestApp(t)
	st, err := a.store.CreateStack("s", "2h", nil, []byte(defaultDesign))
	if err != nil {
		t.Fatal(err)
	}
	sec := json.RawMessage(`{"rootUser":"root","rootPassword":"r","adminUser":"admin","adminPassword":"p1","appUser":"app","appPassword":"p2","replUser":"repl","replPassword":""}`)
	if err := a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: "n1", State: DeployRunning, ContainerID: "c", Secrets: sec}); err != nil {
		t.Fatal(err)
	}
	tg := dexTarget{Stack: st, DialNodeID: "n1", User: "admin", Pass: "p1", Conn: dexConnection{Engine: dexMySQL, Transport: "network"}}
	held, _ := a.dexHeldAccounts(context.Background(), tg)
	if len(held) != 2 || held[1].Name != "app" {
		t.Fatalf("%+v", held)
	}
	if b, _ := json.Marshal(held); strings.Contains(string(b), "p2") {
		t.Error("a password is shown")
	}
	got, err := a.dexRunAs(context.Background(), tg, "app")
	if err != nil || got.User != "app" || got.Pass != "p2" {
		t.Errorf("%+v %v", got, err)
	}
	if _, err := a.dexRunAs(context.Background(), tg, "root"); err == nil {
		t.Error("only an account that was offered")
	}
	// PMM's and PBM's passwords are kept on every MongoDB node; the accounts are made where they are used.
	msec := json.RawMessage(`{"keyFile":"k","adminUser":"admin","adminPassword":"p1","pmmUser":"pmm","pmmPassword":"p2","pbmUser":"pbm","pbmPassword":"p3"}`)
	m := dexTarget{User: "admin", Pass: "p1", Conn: dexConnection{Engine: dexMongoDB}}
	for cfg, want := range map[string]int{`{}`: 1, `{"monitoredBy":"pmm-01"}`: 2, `{"monitoredBy":"pmm-01","backupRepo":"s3"}`: 3} {
		if got := a.dexHeldOn(m, Deployment{Secrets: msec, Config: json.RawMessage(cfg)}, false); len(got) != want {
			t.Errorf("%s: %+v", cfg, got)
		}
	}
}

// dexHashLike is a stored password: 64 hexadecimal digits, with Valkey's # or without.
var dexHashLike = regexp.MustCompile(`#?[0-9a-f]{64}`)
