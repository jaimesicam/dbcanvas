package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/event"
)

func TestDexAsked(t *testing.T) {
	answer := func(status int, body string, h func(ctx context.Context)) (int, map[string]any, string) {
		rec := httptest.NewRecorder()
		dexShown(m(func(_ *App, w http.ResponseWriter, r *http.Request) {
			h(r.Context())
			w.WriteHeader(status)
			w.Write([]byte(body))
		}))(nil)(rec, httptest.NewRequest("GET", "/", nil))
		var out map[string]any
		json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out, rec.Body.String()
	}
	none := func(context.Context) {}
	if code, out, _ := answer(200, `{"a":1}`+"\n", none); code != 200 || out["a"] != 1.0 || out["queries"] != nil {
		t.Errorf("%d %v", code, out)
	}
	if code, _, body := answer(404, "nothing", func(ctx context.Context) { dexAskedNote(ctx, dexMySQL, "", "SELECT 1") }); code != 404 || strings.TrimSpace(body) != "nothing" {
		t.Errorf("%d %q", code, body)
	}
	_, out, _ := answer(200, `{"rows":[]}`, func(ctx context.Context) {
		for range 2 { // two members
			dexAskedNote(dexAskedOn(ctx, "1~n~a"), dexMySQL, "shop", "SELECT 1\n/* dbcanvas-dex */")
		}
		dexAskedNote(ctx, dexMySQL, "", "CREATE USER u IDENTIFIED BY 'hunter2'")
		dexAskedValkey(ctx, "2", []string{"AUTH", "hunter2"})
		dexAskedValkey(ctx, "2", []string{"GET", "a b\"c"})
		cmd, _ := bson.Marshal(bson.D{{Key: "count", Value: "orders"}, {Key: "query", Value: bson.D{{Key: "n", Value: int64(5)}}}, {Key: "lsid", Value: 1}, {Key: "$db", Value: "shop"}, {Key: "comment", Value: "dbcanvas-dex"}})
		dexAskedMongo(ctx, &event.CommandStartedEvent{Command: cmd, DatabaseName: "shop", CommandName: "count"})
		dexAskedMongo(ctx, &event.CommandStartedEvent{Command: cmd, DatabaseName: "admin", CommandName: "saslStart"})
	})
	j, _ := json.Marshal(out["queries"])
	want := `[{"connectionId":"1~n~a","database":"shop","text":"SELECT 1"},{"text":"CREATE USER u IDENTIFIED BY '********'"},{"database":"2","text":"GET \"a b\\\"c\""},{"database":"shop","text":"db.runCommand({\"count\":\"orders\",\"query\":{\"n\":5}})"}]`
	if string(j) != want {
		t.Errorf("\n got %s\nwant %s", j, want)
	}
	if _, err := dexShParse(`db.runCommand({"count":"orders","query":{"n":5}})`); err != nil {
		t.Error(err)
	}
	_, out, _ = answer(200, `{"rows":[]}`, func(ctx context.Context) {
		for i := range dexAskedMost + 3 {
			dexAskedNote(ctx, dexMySQL, "", "SELECT "+dexStr(i))
		}
	})
	if n := len(out["queries"].([]any)); n != dexAskedMost || out["queriesMore"] != 3.0 {
		t.Errorf("%d and %v more", n, out["queriesMore"])
	}
	dexAskedNote(context.Background(), dexMySQL, "", "SELECT 1") // nobody asked to see it
}
