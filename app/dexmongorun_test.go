package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

func dexBD(t *testing.T, js string) bson.D {
	t.Helper()
	var d bson.D
	if err := bson.UnmarshalExtJSON([]byte(js), false, &d); err != nil {
		t.Fatal(js, err)
	}
	return d
}

func dexFakeMongoAdapter(t *testing.T, answer func(bson.D) bson.D) (*dexFakeMongo, *dexMongoAdapter) {
	t.Helper()
	f := dexNewFakeMongo(t, answer)
	client, err := mongo.Connect(context.Background(), options.Client().ApplyURI("mongodb://"+f.addr+"/?directConnection=true"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Disconnect(context.Background()) })
	return f, &dexMongoAdapter{client: client, caps: dexCapsFor(dexMongoDB, false)}
}

const dexRunOps = `{"ok": 1, "inprog": [
 {"opid": 101, "active": true, "op": "command", "desc": "conn5", "client": "10.0.0.9:5", "ns": "shop.orders", "microsecs_running": {"$numberLong": "4200000"}, "planSummary": "IXSCAN { z: 1 }", "keysExamined": 90, "docsExamined": 88,
  "command": {"find": "orders", "filter": {"z": 1, "a": {"$gt": {"$numberLong": "9007199254740993"}}}, "sort": {"z": 1, "b": -1, "a": 1}, "lsid": {"id": {"$uuid": "00000000-0000-0000-0000-000000000001"}}, "$db": "shop", "$readPreference": {"mode": "primary"}}},
 {"opid": 102, "active": true, "op": "update", "desc": "conn6", "client": "10.0.0.9:6", "ns": "shop.orders", "planSummary": "COLLSCAN", "docsExamined": 5000, "command": {"q": {"s": "x"}, "u": {"$set": {"n": 1}}, "multi": true, "upsert": false}},
 {"opid": 103, "active": true, "op": "remove", "desc": "conn7", "client": "10.0.0.9:7", "ns": "shop.orders", "command": {"q": {"s": "y"}}},
 {"opid": 104, "active": true, "op": "getmore", "desc": "conn8", "client": "10.0.0.9:8", "ns": "shop.orders", "command": {"getMore": {"$numberLong": "77"}, "collection": "orders", "$db": "shop"},
  "cursor": {"originatingCommand": {"aggregate": "orders", "pipeline": [{"$group": {"_id": "$s"}}], "cursor": {}, "$db": "shop"}}},
 {"opid": 105, "active": true, "op": "command", "desc": "conn9", "client": "10.0.0.9:9", "ns": "shop.orders", "command": {"$truncated": "{ find: \"orders\", filter: { a: { $in: [ 1, 2"}},
 {"opid": 106, "active": true, "op": "insert", "desc": "conn10", "client": "10.0.0.9:10", "ns": "shop.orders", "command": {"insert": "orders", "documents": [{"_id": 1}], "$db": "shop"}}]}`

func TestDexMongoRunning(t *testing.T) {
	whole := `{"ok": 1, "cursor": {"id": {"$numberLong": "0"}, "ns": "admin.$cmd.aggregate", "firstBatch": [{"opid": 105, "ns": "shop.orders", "command": {"find": "orders", "filter": {"a": {"$in": [1, 2, 3]}}, "$db": "shop"}}]}}`
	f, ad := dexFakeMongoAdapter(t, func(cmd bson.D) bson.D {
		switch cmd[0].Key {
		case "currentOp":
			return dexBD(t, dexRunOps)
		case "aggregate":
			return dexBD(t, whole)
		case "explain":
			return dexBD(t, `{"ok": 1, "queryPlanner": {"namespace": "shop.orders", "winningPlan": {"stage": "COLLSCAN"}}, "command": {}, "serverInfo": {}}`)
		}
		return nil
	})
	ctx := context.Background()
	v, err := dexActivity(ctx, ad, dexTarget{Conn: dexConnection{ID: "1~n~m", Engine: dexMongoDB}}, "")
	if err != nil || len(v.Sessions) != 6 {
		t.Fatalf("%+v %v", v, err)
	}
	x := v.Sessions[0]
	if x.Plan != "IXSCAN { z: 1 }" || x.Keys == nil || *x.Keys != 90 || x.Docs == nil || *x.Docs != 88 {
		t.Errorf("%+v", x)
	}
	// The order of the sort is the one that was sent, and the driver's fields are gone.
	if x.Doc != `{"find":"orders","filter":{"z":1,"a":{"$gt":9007199254740993}},"sort":{"z":1,"b":-1,"a":1}}` {
		t.Error(x.Doc)
	}
	for i, want := range map[int]string{
		1: `{"update":"orders","updates":[{"q":{"s":"x"},"u":{"$set":{"n":1}},"multi":true,"upsert":false}]}`,
		2: `{"delete":"orders","deletes":[{"q":{"s":"y"},"limit":0}]}`,
		3: `{"aggregate":"orders","pipeline":[{"$group":{"_id":"$s"}}],"cursor":{}}`,
		4: "",
	} {
		if got := v.Sessions[i].Doc; got != want {
			t.Errorf("%d: %s", i, got)
		}
	}
	explained := func(i int) string {
		t.Helper()
		x := v.Sessions[i]
		plan, err := dexExplainRunning(ctx, ad, x.ID, firstNonEmpty(x.Doc, x.Statement), x.DB)
		if err != nil || !strings.Contains(plan, "COLLSCAN") {
			t.Errorf("%d: %q %v", i, plan, err)
			return ""
		}
		sent := f.last("explain")
		js, _ := bson.MarshalExtJSON(sent[0].Value, false, false)
		if db, _ := dexShGet(sent, "$db").(string); db != "shop" || dexShGet(sent, "verbosity") != "queryPlanner" {
			t.Errorf("%d: %+v", i, sent)
		}
		return string(js)
	}
	for i := 0; i < 4; i++ {
		if got := explained(i); got != v.Sessions[i].Doc {
			t.Errorf("%d explained %s", i, got)
		}
	}
	if got := explained(4); got != `{"find":"orders","filter":{"a":{"$in":[1,2,3]}}}` { // asked for whole
		t.Error(got)
	}
	if _, err := dexExplainRunning(ctx, ad, "106", v.Sessions[5].Doc, "shop.orders"); err == nil || !strings.Contains(err.Error(), "This is insert") {
		t.Error(err)
	}
	whole = `{"ok": 1, "cursor": {"id": {"$numberLong": "0"}, "ns": "admin.$cmd.aggregate", "firstBatch": []}}`
	if _, err := dexExplainRunning(ctx, ad, "105", "find orders", "shop.orders"); err == nil || !strings.Contains(err.Error(), "has ended") {
		t.Error(err)
	}
}

func TestDexVkBlocked(t *testing.T) {
	for stmt, want := range map[string]string{
		"BLPOP a b 0":                              "a b",
		"brpop q 5":                                "q",
		"BLMOVE from to LEFT RIGHT 0":              "from",
		"BLMPOP 0 2 a b LEFT":                      "a b",
		"BZMPOP 0 1 z MIN":                         "z",
		"XREAD BLOCK 0 STREAMS s1 s2 $ $":          "s1 s2",
		"XREADGROUP GROUP g c BLOCK 5 STREAMS s >": "s",
		"WAIT 1 0":                                 "",
		"BLPOP":                                    "",
	} {
		if got := strings.Join(dexVkKeys(stmt), " "); got != want {
			t.Errorf("%s: %q", stmt, got)
		}
	}
	if got := dexVkLine("SET a 1\nBLPOP jobs 0\nCONFIG GET save", "blpop"); got != "BLPOP jobs 0" {
		t.Error(got)
	}
	if got := dexVkLine("SET a 1\nCONFIG GET save", "config|get"); got != "CONFIG GET save" {
		t.Error(got)
	}
	if got := dexVkLine("SET a 1", "client|setname"); got != "" {
		t.Error(got)
	}
}

func TestDexVkBlockedLive(t *testing.T) {
	a, tg := dexLive(t, dexValkey)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s := dexLiveSession(t, a, tg, "0")
	go a.dexSessionQuery(ctx, s, dexQueryRequest{Command: "SET close1:a 1 EX 30\nBLPOP close1:jobs 3"})
	ad, err := a.dexOpen(ctx, tg)
	if err != nil {
		t.Fatal(err)
	}
	other, derr := ad.(*dexValkeyAdapter).conn(ctx, 0)
	if derr != nil {
		t.Fatal(derr)
	}
	defer other.Close()
	other.name(ctx, "somebody")
	go func() { _, _ = other.do(ctx, "BLPOP", "close1:secret", "3") }()
	time.Sleep(500 * time.Millisecond)
	v, err := dexActivity(ctx, ad, tg, "")
	if err != nil {
		t.Fatal(err)
	}
	mine, theirs := "", ""
	for _, w := range v.Waits {
		for _, x := range v.Sessions {
			if x.ID != w.Waiter {
				continue
			}
			if x.Owner != nil && x.Owner.Session == s.ID {
				mine = w.Object
				if x.Statement != "BLPOP close1:jobs 3" || x.NameOnly || x.App != "" {
					t.Errorf("%+v", x)
				}
			} else if x.App == "somebody" {
				theirs = w.Object
				if !x.NameOnly || x.Statement != "blpop" {
					t.Errorf("%+v", x)
				}
			}
		}
	}
	if mine != "close1:jobs, which another client has to write (BLPOP)" || theirs != "a key another client has to write (BLPOP). The server does not tell which key" {
		t.Errorf("%q, %q", mine, theirs)
	}
	// The slow log and the client list leave the Explorer's own connections out.
	c, _ := dexCheckByID("valkey-clients")
	srv, _ := dexCheckAsk(ctx, ad, dexValkey)
	res := dexRunCheck(ctx, ad, srv, &c, "", "")
	for _, r := range res.Result.Sets[0].Rows {
		if n := dexStr(r[2]); dexObserves(n) {
			t.Error("our own connection is listed", r)
		}
	}
}
