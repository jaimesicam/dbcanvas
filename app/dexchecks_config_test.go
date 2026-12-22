package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/bson"
)

// dexConfigCheckOn runs an engine's configuration file check with the files as text.
func dexConfigCheckOn(t *testing.T, a *App, tg dexTarget, ad dexAdapter, id, files string) (string, dexCheckResult) {
	t.Helper()
	dexInNodeStub = func(string, []string) (string, error) { return files, nil }
	t.Cleanup(func() { dexInNodeStub = nil })
	c, ok := dexCheckByID(id)
	if !ok {
		t.Fatal(id)
	}
	res := dexRunCheck(a.dexCheckOn(context.Background(), tg), ad, dexCheckServer{Engine: tg.Conn.Engine, Flavor: tg.Conn.Engine, Major: 8}, &c, "", "")
	if res.Result.Error != nil {
		t.Fatal(id, res.Result.Error)
	}
	out := res.Reason
	for _, n := range res.Notes {
		out += n.Text + "\n"
	}
	return out, res
}

func dexConfFile(at int64, name, text string) string {
	return fmt.Sprintf("##NOW 2000000000\n##FILE %d %s\n%s\n##END\n", at, name, text)
}

func TestDexConfigFileCheckLive(t *testing.T) {
	a, tg := dexLive(t, dexMySQL)
	ad, _ := a.dexOpen(context.Background(), tg)
	defer ad.Close()
	text, res := dexConfigCheckOn(t, a, tg, ad, "mysql-config-file", dexConfFile(1999999999, "/etc/my.cnf", "[mysqld]\nport=1\nmax_connections = 7\nssl_ca = ca.pem"))
	dexWants(t, "a file changed after the start", text, "max_connections: changed and not restarted: the file has 7.")
	if b, _ := json.Marshal(res.Result.Sets[0].Rows); !strings.Contains(string(b), `"/etc/my.cnf"`) {
		t.Error(string(b))
	}
	c, _ := dexCheckByID("mysql-config-file")
	if r := dexRunCheck(context.Background(), ad, dexCheckServerOf(dexMySQL, "8.0.1"), &c, "", ""); r.Reason == "" || r.Result.Error != nil {
		t.Errorf("without a node: %+v", r)
	}
	// Behind a proxy whose member is not known, the proxy's own files are not read.
	proxy := tg
	proxy.Conn.Kind = "haproxy-write"
	if text, _ := dexConfigCheckOn(t, a, proxy, ad, "mysql-config-file", "nothing"); !strings.Contains(text, "one member's own connection") {
		t.Error(text)
	}

	v, vt := dexLive(t, dexValkey)
	vad, _ := v.dexOpen(context.Background(), vt)
	text, res = dexConfigCheckOn(t, v, vt, vad, "valkey-config-file", dexConfFile(1, "/etc/valkey.conf", "maxmemory-samples 9\nrequirepass close1secret\nappendonly no"))
	if res.Reason == "" { // where the server was started with a file
		dexWants(t, "valkey", text, "maxmemory-samples: the file has 9", "requirepass: the file has another value")
	}
	if strings.Contains(text, "close1secret") {
		t.Error("the password is shown", text)
	}
}

func TestDexConfigFileCheckMongo(t *testing.T) {
	_, ad := dexFakeMongoAdapter(t, func(cmd bson.D) bson.D {
		switch cmd[0].Key {
		case "getCmdLineOpts":
			return dexBD(t, `{"ok": 1, "parsed": {"config": "/etc/mongod.conf", "net": {"port": 27017}}}`)
		case "profile":
			return dexBD(t, `{"ok": 1, "was": 0, "slowms": 100}`)
		}
		return nil
	})
	a := newTestApp(t)
	text, _ := dexConfigCheckOn(t, a, dexTarget{Conn: dexConnection{ID: "1~n~m", Engine: dexMongoDB}}, ad, "mongodb-config-file", dexConfFile(1, "/etc/mongod.conf", "net:\n  port: 27018\nsetParameter:\n  transactionLifetimeLimitSeconds: 90"))
	dexWants(t, "mongod.conf", text, "net.port: changed and not restarted: the file has 27018.", "transactionLifetimeLimitSeconds: set while running: the file has 90.")
}

func TestDexPGMixedCollationsLive(t *testing.T) {
	db := dexPGTestDB(t, "close1_coll")
	db.SetMaxOpenConns(1)
	dexPGDo(t, db, `CREATE TABLE parent (code text COLLATE "C" PRIMARY KEY)`, `CREATE TABLE child (id int, code text REFERENCES parent)`,
		`CREATE TABLE strict (id int, pcode varchar(9) COLLATE "POSIX" REFERENCES parent)`,
		`CREATE TABLE a (mail text)`, `CREATE TABLE b (mail text)`, `CREATE TABLE c (mail text COLLATE "C", n int)`)
	a, tg := dexLive(t, dexPostgres)
	ctx := context.Background()
	ad, _ := a.dexOpen(ctx, tg)
	defer ad.Close()
	s, _ := dexCheckAsk(ctx, ad, dexPostgres)
	m := dexNotesBy(dexSchemaNotes(ctx, ad, s, "close1_coll", "public", ""))
	dexWant(t, m, "pg-mixed-collations",
		`child.code is "default" and refers to parent.code, which is "C". | ALTER TABLE "public"."child" ALTER COLUMN "code" TYPE text COLLATE "C";`,
		`strict.pcode is "POSIX" and refers to parent.code, which is "C". A join of the two fails. | ALTER TABLE "public"."strict" ALTER COLUMN "pcode" TYPE character varying(9) COLLATE "C";`,
		`c.mail is "C"; in a.mail it is "default". | ALTER TABLE "public"."c" ALTER COLUMN "mail" TYPE text COLLATE "default";`)
	if n := strings.Count(m["pg-mixed-collations"], "\n"); n != 3 {
		t.Errorf("%d notes: %s", n, m["pg-mixed-collations"])
	}
	// What the note says of the two happens, and the statement mends it.
	if _, err := db.Exec("INSERT INTO parent VALUES ('x')"); err != nil {
		t.Fatal(err)
	}
	dexPGDo(t, db, "INSERT INTO strict VALUES (1, 'x')")
	join := "SELECT * FROM parent p JOIN strict s ON p.code = s.pcode"
	if _, err := db.Exec(join); err == nil || !strings.Contains(err.Error(), "could not determine which collation") {
		t.Error(err)
	}
	dexPGDo(t, db, `ALTER TABLE "public"."strict" ALTER COLUMN "pcode" TYPE character varying(9) COLLATE "C"`, join)
	if m := dexNotesBy(dexSchemaNotes(ctx, ad, s, "close1_coll", "public", "strict")); m["pg-mixed-collations"] != "" {
		t.Error(m["pg-mixed-collations"])
	}
}
