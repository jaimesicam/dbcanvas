package main

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

func TestDexDocTextKeepsEveryType(t *testing.T) {
	id, _ := primitive.ObjectIDFromHex("65a0000000000000000000ff")
	dec, _ := primitive.ParseDecimal128("1.50")
	d := bson.D{{Key: "_id", Value: id}, {Key: "i", Value: int32(5)}, {Key: "l", Value: int64(5)}, {Key: "big", Value: int64(9007199254740993)}, {Key: "f", Value: 5.0}, {Key: "g", Value: 0.25},
		{Key: "neg", Value: -1e300}, {Key: "inf", Value: math.Inf(-1)}, {Key: "dec", Value: dec}, {Key: "at", Value: primitive.DateTime(1767323045120)}, {Key: "s", Value: "a \"q\"\n<b> $x"},
		{Key: "no", Value: nil}, {Key: "t", Value: true}, {Key: "bin", Value: primitive.Binary{Subtype: 0, Data: []byte{0, 255}}}, {Key: "u", Value: primitive.Binary{Subtype: 4, Data: make([]byte, 16)}},
		{Key: "ts", Value: primitive.Timestamp{T: 7, I: 2}}, {Key: "re", Value: primitive.Regex{Pattern: "^a/b", Options: "i"}}, {Key: "far", Value: primitive.DateTime(253402300800000)}, {Key: "bc", Value: primitive.DateTime(-99999999999999)}, {Key: "js", Value: primitive.JavaScript("function() { return \"x\" }")},
		{Key: "jw", Value: primitive.CodeWithScope{Code: "x", Scope: bson.D{{Key: "x", Value: int32(1)}}}}, {Key: "sym", Value: primitive.Symbol("s")}, {Key: "a b", Value: bson.A{int32(1), bson.D{{Key: "x.y", Value: bson.A{}}}, bson.D{}}}}
	for _, text := range []string{dexDocShell(d), dexDocPretty(d)} {
		got, derr := dexDocParse(text)
		if derr != nil {
			t.Fatalf("%s: %v", text, derr)
		}
		if !dexDocSame(d, got) {
			t.Fatalf("%s\ncame back as\n%s", text, dexDocShell(got))
		}
	}
	if got := dexDocShell(bson.D{{Key: "a", Value: bson.A{int32(1), "x"}}}); got != `{ a: [1, "x"] }` {
		t.Fatal(got)
	}
	for _, bad := range []string{"{a: 1", "[1]", "{a: 1} x", ""} {
		if _, derr := dexDocParse(bad); derr == nil {
			t.Errorf("%q was read", bad)
		}
	}
}

func TestDexDocTyped(t *testing.T) {
	dec, _ := primitive.ParseDecimal128("1.5")
	for _, x := range []struct {
		old  any
		text string
		want string // dexDocShell, "" an error
	}{
		{"old", "5", `"5"`}, {"old", " spaced ", `" spaced "`},
		{int32(1), "7", "7"}, {int32(1), "3000000000", `NumberLong("3000000000")`}, {int32(1), "1.5", "1.5"}, {int32(1), "x", ""}, {int32(1), `"x"`, `"x"`},
		{int64(1), "7", `NumberLong("7")`}, {int64(1), "9007199254740993", `NumberLong("9007199254740993")`},
		{5.0, "6", "Double(6)"}, {dec, "2.10", `NumberDecimal("2.10")`},
		{true, "false", "false"}, {primitive.DateTime(0), "2026-01-02", `ISODate("2026-01-02T00:00:00.000Z")`}, {primitive.DateTime(0), "soon", ""},
		{nil, "2026-01-02", `"2026-01-02"`}, {nil, "12", "12"}, {nil, "hello", `"hello"`}, {nil, `{a: 1}`, "{ a: 1 }"},
		{bson.A{int32(1)}, "[1, 2]", "[1, 2]"}, {bson.A{}, "1, 2", ""},
		{primitive.NilObjectID, "65a0000000000000000000ff", `ObjectId("65a0000000000000000000ff")`},
	} {
		v, err := dexDocTyped(x.old, x.text)
		got := ""
		if err == nil {
			got = dexDocShell(v)
		}
		if got != x.want {
			t.Errorf("%q over %s: %s (%v), want %s", x.text, dexDocShell(x.old), got, err, x.want)
		}
	}
}

func dexDocChange(op, id string) dexStageChange {
	return dexStageChange{Op: op, Identity: map[string]json.RawMessage{"_id": json.RawMessage(id)}}
}

func TestDexDocBuild(t *testing.T) {
	now := bson.D{{Key: "_id", Value: int32(1)}, {Key: "n", Value: 5.0}, {Key: "s", Value: "x"}}
	find := func(bson.D) (bson.D, *dexError) { return now, nil }
	up := dexDocChange("update", "1")
	up.Values, up.Unset = dexStageRaw(map[string]any{"n": "6", "s": nil}), []string{"gone"}
	whole := dexDocChange("update", `{"$oid":"65a0000000000000000000ff"}`)
	whole.Was = `{_id: ObjectId("65a0000000000000000000ff"), a: {b: 1, c: 2, "d.e": 1}, l: [1, 2], k: 1, same: Double(5)}`
	whole.Text = `{same: Double(5), _id: ObjectId("65a0000000000000000000ff"), a: {b: 1, c: 3, "d.e": 1, f: "n"}, l: [1], at: ISODate("2026-01-02")}`
	odd := whole
	odd.Text = strings.Replace(whole.Text, `"d.e": 1`, `"d.e": 2`, 1)
	for _, x := range []struct {
		ch   dexStageChange
		want string
	}{
		{up, `db.c.updateOne({ _id: 1 }, { $set: { n: Double(6), s: null }, $unset: { gone: "" } })`},
		{whole, `db.c.updateOne({ _id: ObjectId("65a0000000000000000000ff") }, { $set: { "a.c": 3, "a.f": "n", l: [1], at: ISODate("2026-01-02T00:00:00.000Z") }, $unset: { k: "" } })`},
		{odd, `db.c.updateOne({ _id: ObjectId("65a0000000000000000000ff") }, { $set: { a: { b: 1, c: 3, "d.e": 2, f: "n" }, l: [1], at: ISODate("2026-01-02T00:00:00.000Z") }, $unset: { k: "" } })`},
		{dexDocChange("delete", `"k"`), `db.c.deleteOne({ _id: "k" })`},
		{dexStageChange{Op: "insert", Text: "{_id: 9, a: 1}"}, `db.c.insertOne({ _id: 9, a: 1 })`},
		{dexStageChange{Op: "insert", Text: "{_id: null}"}, `db.c.insertOne({ _id: null })`},
		{dexStageChange{Op: "insert", Text: "{a: 1}"}, `db.c.insertOne({ a: 1 })`},
	} {
		op, derr := dexDocBuild("c", x.ch, find)
		if derr != nil || op.preview != x.want {
			t.Errorf("%s (%v)\nwanted\n%s", op.preview, derr, x.want)
		}
	}
	if op, _ := dexDocBuild("c", dexStageChange{Op: "insert", Text: "{_id: null}"}, find); len(op.doc) != 1 || op.done != "" {
		t.Errorf("an _id of null was given another: %+v", op)
	}
	if op, _ := dexDocBuild("c", dexStageChange{Op: "insert", Text: "{a: 1}"}, find); len(op.doc) != 2 || !strings.Contains(op.done, "_id: ObjectId(") {
		t.Errorf("%+v", op)
	}
	for _, name := range []string{"a.b", "_id", "$x", ""} { // $unset would read a.b as a path
		ch := dexDocChange("update", "1")
		ch.Unset = []string{name}
		if op, derr := dexDocBuild("c", ch, find); derr == nil {
			t.Errorf("%q: %s", name, op.preview)
		}
	}
	bad := whole
	bad.Text = "{_id: 2}"
	same := whole
	same.Text = whole.Was
	for _, ch := range []dexStageChange{bad, same, {Op: "insert", Text: "nope("}, {Op: "delete"}, dexDocChange("rename", "1")} {
		if op, derr := dexDocBuild("c", ch, find); derr == nil {
			t.Errorf("accepted: %+v as %s", ch, op.preview)
		}
	}
	if got := dexShCollText("a-b"); got != `db.getCollection("a-b")` || dexShCollText("system.profile") != "db.system.profile" || dexShCollText("stats") != `db.getCollection("stats")` {
		t.Error(got)
	}
}

func TestDexStageMongo(t *testing.T) {
	for _, set := range []string{"rs0", ""} {
		matched := 1
		f := &dexWireMongo{set: set}
		f.answer = func(cmd bson.D) bson.D {
			switch cmd[0].Key {
			case "find":
				return bson.D{{Key: "cursor", Value: bson.D{{Key: "id", Value: int64(0)}, {Key: "ns", Value: "shop.c"}, {Key: "firstBatch", Value: bson.A{bson.D{{Key: "_id", Value: 1}, {Key: "n", Value: 1}}}}}}}
			case "update":
				return bson.D{{Key: "n", Value: matched}, {Key: "nModified", Value: matched}}
			case "insert", "delete":
				return bson.D{{Key: "n", Value: 1}}
			}
			return nil
		}
		a, s := dexWireMongoSession(t, f)
		up := dexDocChange("update", "1")
		up.Values = dexStageRaw(map[string]any{"n": "2"})
		req := dexStageRequest{SessionID: s.ID, Database: "shop", Object: "c", Changes: []dexStageChange{{Op: "insert", Text: "{_id: 5}"}, up, dexDocChange("delete", "3")}, Preview: true}
		r := a.dexStage(context.Background(), s, req)
		if r.Error != nil || len(r.Statements) != 3 || strings.Join(f.names(), " ") != "find" || (r.How == dexDocOneTx) != (set != "") {
			t.Fatalf("preview: %+v %v %v", r, r.Error, f.names())
		}
		req.Preview = false
		r = a.dexStage(context.Background(), s, req)
		if r.Error != nil || !r.Applied || r.AffectedRows != 3 {
			t.Fatalf("%q: %+v %v", set, r, r.Error)
		}
		got := strings.Join(f.names(), " ")
		want := "find find insert update delete"
		if set != "" {
			want += " commitTransaction"
		}
		if got != want {
			t.Fatalf("%q sent %s, wanted %s", set, got, want)
		}
		_, inTx := dexShGet(f.seen[2], "txnNumber").(int64)
		if start, _ := dexShGet(f.seen[2], "startTransaction").(bool); start != (set != "") {
			t.Fatalf("%q: startTransaction %v, txnNumber %v", set, start, inTx)
		}
		// One that finds nothing: all of them go back, or the ones before it stay and are said.
		matched = 0
		r = a.dexStage(context.Background(), s, req)
		if r.Applied || r.Failed != 2 || r.Error == nil {
			t.Fatalf("%q: %+v", set, r)
		}
		if set != "" && (r.Kept != 0 || f.names()[len(f.names())-1] != "abortTransaction") || set == "" && r.Kept != 1 {
			t.Fatalf("%q kept %d, sent %v", set, r.Kept, f.names())
		}
	}
}

// On a standalone what was written before a cancel stays, and is counted as written.
func TestDexStageMongoCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := &dexWireMongo{}
	f.answer = func(cmd bson.D) bson.D {
		if cmd[0].Key == "delete" {
			cancel()
		}
		return bson.D{{Key: "n", Value: 1}}
	}
	a, s := dexWireMongoSession(t, f)
	r := a.dexStage(ctx, s, dexStageRequest{SessionID: s.ID, Database: "shop", Object: "c", Changes: []dexStageChange{dexDocChange("delete", "1"), dexDocChange("delete", "2")}})
	if r.Applied || r.Kept != 1 || r.Failed != 2 || strings.Count(strings.Join(f.names(), " "), "delete") != 1 {
		t.Fatalf("%+v %v, sent %v", r, r.Error, f.names())
	}
}

// In a transaction the tab has open the changes join it, and one that cannot be applied ends it.
func TestDexStageMongoOpenTx(t *testing.T) {
	f := &dexWireMongo{set: "rs0"}
	matched := 1
	f.answer = func(cmd bson.D) bson.D {
		switch cmd[0].Key {
		case "find":
			return bson.D{{Key: "cursor", Value: bson.D{{Key: "id", Value: int64(0)}, {Key: "ns", Value: "shop.c"}, {Key: "firstBatch", Value: bson.A{bson.D{{Key: "_id", Value: 1}, {Key: "n", Value: 1}}}}}}}
		case "update", "delete":
			return bson.D{{Key: "n", Value: matched}, {Key: "nModified", Value: matched}}
		}
		return nil
	}
	a, s := dexWireMongoSession(t, f)
	ctx := context.Background()
	begin := func() {
		t.Helper()
		if r := a.dexSessionHold(ctx, s, dexQueryRequest{Command: "begin"}, func(run context.Context, _ dexQueryRequest) (dexResult, error) {
			return dexResult{}, dexErrOrNil(s.mongoTx(run, "begin"))
		}); r.Error != nil || s.info().Tx.State != "open" {
			t.Fatalf("%+v %+v", r.Error, s.info().Tx)
		}
	}
	begin()
	up := dexDocChange("update", "1")
	up.Values = dexStageRaw(map[string]any{"n": "2"})
	req := dexStageRequest{SessionID: s.ID, Database: "shop", Object: "c", Changes: []dexStageChange{up, dexDocChange("delete", "3")}}
	r := a.dexStage(ctx, s, req)
	names := " " + strings.Join(f.names(), " ") + " "
	in := s.info()
	if r.Error != nil || !r.Applied || r.How != dexDocOpenTx || strings.Contains(names, "commitTransaction") || in.Tx.State != "open" || len(in.Changes) != 1 || in.Changes[0].Count != 2 {
		t.Fatalf("%+v %v %s %+v", r, r.Error, names, in)
	}
	// What is edited is read in it as well, or a document it made would be said to be gone.
	if d, derr := a.dexDocumentIn(ctx, s, "shop", "c", bson.D{{Key: "_id", Value: 1}}); derr != nil || dexShGet(d, "n") != int32(1) {
		t.Fatalf("%v %v", d, derr)
	}
	if _, in := dexShGet(f.seen[len(f.seen)-1], "txnNumber").(int64); !in {
		t.Fatalf("read outside the transaction: %v", f.seen[len(f.seen)-1])
	}
	bad := req
	bad.Changes = []dexStageChange{{Op: "insert", Text: "nope("}}
	if r = a.dexStage(ctx, s, bad); r.Error == nil || s.info().Tx.State != "open" {
		t.Fatalf("a change that does not read ended the transaction: %+v %+v", r.Error, s.info().Tx)
	}
	matched = 0
	r = a.dexStage(ctx, s, req)
	names = " " + strings.Join(f.names(), " ")
	if r.Applied || r.Kept != 0 || r.Error == nil || !strings.Contains(r.Error.Hint, "rolled back") || !strings.HasSuffix(names, "abortTransaction") || s.info().Tx.State != "none" || s.info().TxEnd != "rollback" {
		t.Fatalf("%+v %+v %s %+v", r, r.Error, names, s.info())
	}
}

func TestDexMGFilterAndPlaces(t *testing.T) {
	op := func(js string) bson.D {
		var d bson.D
		if err := bson.UnmarshalExtJSON([]byte(js), false, &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	s, ok := dexMGFromOp(op(`{"ns":"shop.o","planSummary":"COLLSCAN","command":{"find":"o","filter":{"at":{"$gt":1},"$and":[{"st":"x"},{"k":{"$in":[1]}}],"$or":[{"z":1}]},"sort":{"n":-1}},"docsExamined":500,"nreturned":2}`), "shop", "log")
	if !ok || dexDocShell(s.index()) != "{ k: 1, st: 1, n: -1, at: 1 }" || s.examined != 500 {
		t.Fatalf("%+v %v", s, ok)
	}
	for _, js := range []string{`{"ns":"shop.o","planSummary":"IXSCAN { a: 1 }","command":{"filter":{"a":1}}}`, `{"ns":"other.o","planSummary":"COLLSCAN","command":{"filter":{"a":1}}}`,
		`{"ns":"shop.o","planSummary":"COLLSCAN","command":{"find":"o","filter":{}}}`, `{"ns":"shop.o","planSummary":"COLLSCAN","command":{"filter":{"a":1},"comment":"dbcanvas-dex"}}`} {
		if s, ok := dexMGFromOp(op(js), "shop", "log"); ok {
			t.Errorf("%s gave %+v", js, s)
		}
	}
	q := `{"key":{"queryShape":{"cmdNs":{"db":"shop","coll":"o"},"command":"aggregate","pipeline":[{"$match":{"a":{"$eq":"?number"}}},{"$group":{"_id":"$b"}}]}},"metrics":{"execCount":{"$numberLong":"4"},"docsExamined":{"sum":{"$numberLong":"40"}},"keysExamined":{"sum":{"$numberLong":"%s"}}}}`
	if s, ok := dexMGFromStats(op(strings.Replace(q, "%s", "0", 1)), "shop"); !ok || s.runs != 4 || dexDocShell(s.index()) != "{ a: 1 }" || s.coll != "o" {
		t.Fatalf("%+v %v", s, ok)
	}
	if _, ok := dexMGFromStats(op(strings.Replace(q, "%s", "9", 1)), "shop"); ok {
		t.Fatal("an index was used")
	}
	if !dexMGServes(bson.D{{Key: "b", Value: 1}, {Key: "a", Value: 1}, {Key: "c", Value: 1}}, bson.D{{Key: "a", Value: 1}, {Key: "b", Value: 1}}) || dexMGServes(bson.D{{Key: "_id", Value: 1}}, bson.D{{Key: "a", Value: 1}}) {
		t.Fatal("which index serves")
	}
}
