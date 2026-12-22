package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/bson"
)

func dexHelpText(h *dexErrorHelp) string { return h.Title + "\n" + strings.Join(h.Points, "\n") }

func dexWants(t *testing.T, what, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("%s: %q is not in\n%s", what, w, text)
		}
	}
}

func TestDexAccessDeniedPGLive(t *testing.T) {
	a, tg := dexLive(t, dexPostgres)
	db := dexObsDB(t, dexPostgres)
	clean := func() {
		_, _ = db.Exec("DROP DATABASE IF EXISTS close1_acc WITH (FORCE)")
		_, _ = db.Exec("DROP ROLE IF EXISTS close1_app")
	}
	clean()
	t.Cleanup(clean)
	for _, q := range []string{"CREATE ROLE close1_app", "CREATE DATABASE close1_acc"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	s := dexLiveSession(t, a, tg, "close1_acc")
	t.Cleanup(func() { s.end("the test ended") }) // before the database is dropped
	dexSay(t, a, s, `CREATE SCHEMA hidden; CREATE TABLE hidden.t (id int);
CREATE SCHEMA app; GRANT USAGE ON SCHEMA app TO close1_app;
CREATE TABLE t (id int, wrong int); CREATE TABLE app.t (id int, name text, pay int); GRANT INSERT ON app.t TO close1_app; GRANT SELECT (id, name) ON app.t TO close1_app;
CREATE SEQUENCE app.s; GRANT USAGE ON SEQUENCE app.s TO close1_app;
CREATE FUNCTION app.f(int) RETURNS int LANGUAGE sql AS 'SELECT 1'; REVOKE EXECUTE ON FUNCTION app.f(int) FROM PUBLIC;
SET ROLE close1_app`)
	for _, c := range []struct {
		q    string
		want []string
	}{
		{"SELECT * FROM hidden.t", []string{"It has no privilege on the schema hidden. It belongs to postgres."}},
		{"SELECT pay FROM app.t", []string{"On the table app.t it has INSERT and not SELECT, UPDATE", "SELECT is granted on these columns only: id, name."}},
		{"SELECT last_value FROM app.s", []string{"On the sequence app.s it has USAGE and not SELECT, UPDATE."}},
		{"SELECT app.f(1)", []string{"It has no privilege on the function app.f(integer)."}},
		{"CREATE SCHEMA more", []string{"On the database close1_acc it has CONNECT, TEMPORARY and not CREATE."}},
		{"DROP TABLE app.t", []string{"Only the owner of app.t may do this: postgres"}},
		{"CREATE DATABASE close1_more", []string{"It takes the attribute CREATEDB, or a superuser. This account has neither."}},
	} {
		e, h := dexFail(t, a, s, c.q)
		dexWants(t, c.q+" ("+e.Message+")", dexHelpText(h), append(c.want, "The account is close1_app.")...)
		if h.Rows == nil && !strings.HasPrefix(c.q, "CREATE DATABASE") {
			t.Error(c.q, "nobody is said to have it")
		}
	}
	if _, h := dexFail(t, a, s, "SELECT pay FROM app.t"); h.Rows != nil {
		b, _ := json.Marshal(h.Rows)
		dexWants(t, "grants", string(b), "Who may use app.t", `"close1_app","INSERT"`)
	}
}

func TestDexAccessDeniedValkeyLive(t *testing.T) {
	a, tg := dexLive(t, dexValkey)
	ctx := context.Background()
	s := dexLiveSession(t, a, tg, "0")
	ad, _ := a.dexOpen(ctx, tg)
	if _, err := dexVKDo(ctx, ad, "ACL", "SETUSER", "close1_u", "on", ">close1secret", "~cache:*", "resetchannels", "+@read", "-hgetall", "+set", "+acl|whoami", "+auth"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = dexVKDo(ctx, ad, "ACL", "DELUSER", "close1_u") })
	say := func(cmd string) *dexErrorHelp {
		t.Helper()
		r := a.dexSessionQuery(ctx, s, dexQueryRequest{Command: cmd})
		if r.Error == nil {
			t.Fatalf("%s was allowed", cmd)
		}
		h, err := a.dexErrorHelp(ctx, dexErrorRequest{SessionID: s.ID, Statement: cmd, Error: *r.Error})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(h)
		if strings.Contains(string(b), "close1secret") || dexReHash.MatchString(string(b)) {
			t.Errorf("a password or its hash is there: %s", b)
		}
		return h
	}
	if r := a.dexSessionQuery(ctx, s, dexQueryRequest{Command: "AUTH close1_u close1secret"}); r.Error != nil {
		t.Fatal(r.Error)
	}
	text := dexHelpText(say("GET cache:a\nSET other:a 1"))
	dexWants(t, "a key", text, "The account is close1_u.", "The server says of SET:", "other:a", "Its rules for keys: ~cache:*")
	if strings.Contains(text, "rules that decide on") {
		t.Error("the command rules do not matter to a key", text)
	}
	text = dexHelpText(say("HGETALL cache:h"))
	dexWants(t, "a command", text, "The server says of HGETALL:", "Its rules that decide on HGETALL: ", "-hgetall")
	if strings.Contains(text, "+set") || strings.Contains(text, "~cache") {
		t.Error("rules that do not matter", text)
	}
}

func TestDexVkRules(t *testing.T) {
	str := func(s string) dexRESPValue { return dexRESPValue{Kind: dexRESPString, Str: s} }
	list := func(v ...dexRESPValue) dexRESPValue { return dexRESPValue{Kind: dexRESPArray, Items: v} }
	r := dexVkRulesOf(list(str("flags"), list(str("on")), str("passwords"), list(str(strings.Repeat("ab", 32))), str("commands"), str("-@all +@read -hgetall +config|get +set"),
		str("keys"), str("~a:* %R~b:*"), str("channels"), str(""), str("selectors"), list(list(str("commands"), str("-@all +incr"), str("keys"), str("~n:*"), str("channels"), str("")))))
	b, _ := json.Marshal(r)
	if string(b) != `{"On":true,"Commands":["-@all","+@read","-hgetall","+config|get","+set"],"Keys":["~a:*","%R~b:*"],"Channels":[],"Selectors":["-@all +incr ~n:*"]}` {
		t.Error(string(b))
	}
	if got := strings.Join(dexVkRulesFor(r.Commands, "hgetall", []string{"read", "hash"}), " "); got != "-@all +@read -hgetall" {
		t.Error(got)
	}
	if got := strings.Join(dexVkRulesFor(r.Commands, "config", nil), " "); got != "-@all +config|get" {
		t.Error(got)
	}
}

func TestDexErrorHelpMongo(t *testing.T) {
	docs := `[{"_id": 7, "mail": "a@b", "n": {"$numberLong": "3"}}]`
	f, ad := dexFakeMongoAdapter(t, func(cmd bson.D) bson.D {
		switch cmd[0].Key {
		case "connectionStatus":
			if dexShGet(cmd, "showPrivileges") != true {
				t.Error("privileges were not asked for")
			}
			return dexBD(t, `{"ok": 1, "authInfo": {"authenticatedUsers": [{"user": "app", "db": "admin"}], "authenticatedUserRoles": [{"role": "read", "db": "shop"}],
			  "authenticatedUserPrivileges": [{"resource": {"db": "shop", "collection": ""}, "actions": ["find", "listIndexes"]}, {"resource": {"db": "other", "collection": ""}, "actions": ["insert"]},
			   {"resource": {"db": "shop", "collection": "system.js"}, "actions": ["dbHash"]}, {"resource": {"cluster": true}, "actions": ["ping"]}]}}`)
		case "find":
			return dexBD(t, `{"ok": 1, "cursor": {"id": {"$numberLong": "0"}, "ns": "shop.users", "firstBatch": `+docs+`}}`)
		}
		return nil
	})
	ctx := context.Background()
	help := func(need string, e dexError) *dexErrorHelp {
		h := &dexErrorHelp{}
		dexHelpMongo(ctx, h, ad, need, dexErrorRequest{Database: "shop", Error: e})
		return h
	}
	h := help("access", dexError{Code: "13", Message: `not authorized on shop to execute command { insert: "orders", ordered: true, lsid: { id: UUID("x") } }`})
	text := dexHelpText(h)
	dexWants(t, "access", text, "The account is app of admin, with the role read on shop.", "On shop.orders its roles allow find, listIndexes.", "The command insert needs the action insert there")
	if strings.Contains(text, "dbHash") || strings.Contains(text, "ping") || strings.Contains(text, "authInfo") {
		t.Error("more than what applies", text)
	}
	dexWants(t, "the cluster", dexHelpText(help("access", dexError{Code: "13", Message: `not authorized on admin to execute command { replSetGetStatus: 1 }`})), "On the cluster its roles allow ping.", "needs the action replSetGetStatus")

	msg := `E11000 duplicate key error collection: shop.users index: mail_1 dup key: { mail: "a@b", n: 3 }`
	for name, e := range map[string]dexError{
		"by the server's own copy": {Code: "11000", Message: msg, KeyValue: json.RawMessage(`{"mail": "a@b", "n": {"$numberLong": "3"}}`)},
		"by the message":           {Code: "11000", Message: msg},
	} {
		h := help("duplicate", e)
		if h.Rows == nil || h.Title != "The document that is already there" || len(h.Rows.Rows) != 1 {
			t.Fatalf("%s: %+v", name, h)
		}
		sent, _ := bson.MarshalExtJSON(dexShGet(f.last("find"), "filter"), false, false)
		if string(sent) != `{"mail":"a@b","n":3}` || dexShGet(f.last("find"), "comment") != dexOwnTag {
			t.Errorf("%s: %s", name, sent)
		}
		dexWants(t, name, h.Rows.Title+h.Rows.SQL, `users with { mail: "a@b", n: `, `getCollection("users").find(`)
	}
	docs = `[]`
	dexWants(t, "gone", dexHelpText(help("duplicate", dexError{Code: "11000", Message: msg})), "No committed document in users")

	// The key travels in the error, from a write and from findAndModify.
	raw := `{"ok": 1, "n": 0, "writeErrors": [{"index": 0, "code": 11000, "keyPattern": {"mail": 1}, "keyValue": {"mail": "a@b"}, "errmsg": "E11000"}]}`
	_, derr := dexShReplySet(dexShOp{Cmd: bson.D{{Key: "insert", Value: "users"}}, Shows: dexShWrite}, dexBD(t, raw))
	if derr == nil || string(derr.KeyValue) != `{"mail":"a@b"}` {
		t.Errorf("%+v", derr)
	}
}
