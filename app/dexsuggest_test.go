package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

func shCmd(t *testing.T, src string) (dexShOp, string) {
	t.Helper()
	st, err := dexShParse(src)
	if err != nil {
		t.Fatalf("%s: %v", src, err)
	}
	if len(st) != 1 {
		t.Fatalf("%s: %d statements", src, len(st))
	}
	op, e := dexShCommand(st[0], 500)
	if e != nil {
		t.Fatalf("%s: %v", src, e)
	}
	js, jerr := bson.MarshalExtJSON(op.Cmd, true, false)
	if jerr != nil {
		t.Fatalf("%s: %v", src, jerr)
	}
	return op, string(js)
}

// relaxed makes canonical Extended JSON readable in the tables below.
var shRelax = strings.NewReplacer(`{"$numberInt":"`, "i", `{"$numberLong":"`, "l", `{"$numberDouble":"`, "d", `"}`, "")

func TestDexShellCommands(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`db.orders.find({status: 'paid'}).sort({at: -1}).limit(20)`,
			`{"find":"orders","filter":{"status":"paid"},"limit":l20,"sort":{"at":i-1}}`},
		{`db.orders.find()`, `{"find":"orders","filter":{},"limit":l501}`},
		{"db.orders\n  // paid only\n  .find({}, {_id: 0, total: 1,})\n  .skip(5) /* page */ .limit(9000).toArray();",
			`{"find":"orders","filter":{},"projection":{"_id":i0,"total":i1},"limit":l501,"skip":l5}`},
		{`db["my-orders"].findOne({_id: ObjectId("65a1b2c3d4e5f60718293a4b")})`,
			`{"find":"my-orders","filter":{"_id":{"$oid":"65a1b2c3d4e5f60718293a4b"}},"limit":l1}`},
		{`db.getCollection("system.profile").find({}).hint({ts: 1}).maxTimeMS(100)`,
			`{"find":"system.profile","filter":{},"limit":l501,"hint":{"ts":i1},"maxTimeMS":i100}`},
		{`db.system.profile.find({millis: {$gt: 100}, ns: /^shop\.\w+/i})`,
			`{"find":"system.profile","filter":{"millis":{"$gt":i100},"ns":{"$regularExpression":{"pattern":"^shop\\.\\w+","options":"i"}}},"limit":l501}`},
		{`db.t.find({n: NumberLong("9007199254740993"), d: ISODate("2024-01-02T03:04:05Z"), x: 1.5, big: 3000000000, h: 0x10})`,
			`{"find":"t","filter":{"n":l9007199254740993,"d":{"$date":l1704164645000},"x":d1.5,"big":d3E+09,"h":i16},"limit":l501}`},
		{`db.orders.aggregate([{$match: {a: 1}}, {$group: {_id: "$k", n: {$sum: 1}}}], {hint: "a_1"})`,
			`{"aggregate":"orders","pipeline":[{"$match":{"a":i1}},{"$group":{"_id":"$k","n":{"$sum":i1}}},{"$limit":l501}],"cursor":{},"hint":"a_1","allowDiskUse":true}`},
		{`db.orders.aggregate({$match: {}}, {$out: "x"})`,
			`{"aggregate":"orders","pipeline":[{"$match":{}},{"$out":"x"}],"cursor":{},"allowDiskUse":true}`},
		{`db.orders.countDocuments({a: null})`,
			`{"aggregate":"orders","pipeline":[{"$match":{"a":null}},{"$group":{"_id":i1,"n":{"$sum":i1}}}],"cursor":{}}`},
		{`db.orders.find({a: 1}).sort({b: 1}).count()`,
			`{"aggregate":"orders","pipeline":[{"$match":{"a":i1}},{"$group":{"_id":i1,"n":{"$sum":i1}}}],"cursor":{}}`},
		{`db.orders.distinct("status", {a: 1})`, `{"distinct":"orders","key":"status","query":{"a":i1}}`},
		{`db.orders.insertOne({_id: 1, s: "it's"})`, `{"insert":"orders","documents":[{"_id":i1,"s":"it's"}]}`},
		{`db.orders.insertMany([{_id: 1}, {_id: 2}], {ordered: false})`, `{"insert":"orders","documents":[{"_id":i1},{"_id":i2}],"ordered":false}`},
		{`db.orders.updateOne({_id: 1}, {$set: {a: 2}}, {upsert: true})`,
			`{"update":"orders","updates":[{"q":{"_id":i1},"u":{"$set":{"a":i2}},"upsert":true}]}`},
		{`db.orders.updateMany({}, [{$set: {a: "$b"}}])`, `{"update":"orders","updates":[{"q":{},"u":[{"$set":{"a":"$b"}}],"multi":true}]}`},
		{`db.orders.replaceOne({_id: 1}, {a: 1})`, `{"update":"orders","updates":[{"q":{"_id":i1},"u":{"a":i1}}]}`},
		{`db.orders.deleteOne({_id: 1})`, `{"delete":"orders","deletes":[{"q":{"_id":i1},"limit":i1}]}`},
		{`db.orders.deleteMany({})`, `{"delete":"orders","deletes":[{"q":{},"limit":i0}]}`},
		{`db.orders.findOneAndUpdate({_id: 1}, {$inc: {n: 1}}, {returnDocument: "after"})`,
			`{"findAndModify":"orders","query":{"_id":i1},"update":{"$inc":{"n":i1}},"new":true}`},
		{`db.orders.createIndex({a: 1, b: -1}, {unique: true})`,
			`{"createIndexes":"orders","indexes":[{"key":{"a":i1,"b":i-1},"unique":true,"name":"a_1_b_-1"}]}`},
		{`db.orders.dropIndex("a_1")`, `{"dropIndexes":"orders","index":"a_1"}`},
		{`db.runCommand({serverStatus: 1, repl: 0})`, `{"serverStatus":i1,"repl":i0}`},
		{`db.adminCommand("ping")`, `{"ping":i1}`},
		{`db.orders.find({_id: {$oid: "65a1b2c3d4e5f60718293a4b"}})`,
			`{"find":"orders","filter":{"_id":{"$oid":"65a1b2c3d4e5f60718293a4b"}},"limit":l501}`},
		{"db.t.find({a: `x`, b: \"\\u00e9\\n\", 1: -2, c: UUID(\"00112233-4455-6677-8899-aabbccddeeff\")})",
			`{"find":"t","filter":{"a":"x","b":"é\n","1":i-2,"c":{"$binary":{"base64":"ABEiM0RVZneImaq7zN3u/w==","subType":"04"}}},"limit":l501}`},
	} {
		_, got := shCmd(t, c.in)
		// The number markers end in a brace that the table leaves out.
		got = shRelax.Replace(got)
		want := strings.ReplaceAll(c.want, `"}`, "")
		if got != want {
			t.Errorf("%s\n got %s\nwant %s", c.in, got, want)
		}
	}
}

func TestDexShellMeaning(t *testing.T) {
	op, _ := shCmd(t, `db.getSiblingDB("other").orders.insertOne({a: 1})`)
	docs := dexShGet(op.Cmd, "documents").(bson.A)
	id, ok := docs[0].(bson.D)[0].Value.(primitive.ObjectID)
	if op.DB != "other" || !op.Writes || !ok || !strings.Contains(op.Note, id.Hex()) {
		t.Errorf("a document without an _id is given one, and it is said: %+v", op)
	}
	if op, _ := shCmd(t, `db.orders.find({a: 1}).explain("executionStats")`); op.Explain != "executionStats" {
		t.Errorf("explain at the end: %+v", op)
	}
	if op, _ := shCmd(t, `db.orders.explain().aggregate([])`); op.Explain != "queryPlanner" || op.Cmd[0].Key != "aggregate" {
		t.Errorf("explain at the start: %+v", op)
	}
	if op, _ := shCmd(t, `db.orders.find().limit(3)`); op.Limit != 3 {
		t.Errorf("a limit under the ceiling is the user's own: %d", op.Limit)
	}
	for in, writes := range map[string]bool{
		`db.runCommand({find: "a"})`: false, `db.runCommand({drop: "a"})`: true, `db.a.drop()`: true, `db.a.stats()`: false,
		`db.runCommand({aggregate: "a", pipeline: [{$out: "b"}], cursor: {}})`: true, `db.a.aggregate([{$merge: "b"}])`: true, `rs.status()`: false,
	} {
		if op, _ := shCmd(t, in); op.Writes != writes {
			t.Errorf("%s writes = %v", in, op.Writes)
		}
	}
	// Arithmetic on dates, as "the last day" is written.
	st, err := dexShParse(`db.t.find({at: {$gte: new Date(Date.now() - 24*60*60*1000)}, d: new Date(2024, 0, 31)})`)
	if err != nil {
		t.Fatal(err)
	}
	f := st[0].Steps[1].Args[0].(bson.D)
	at, ok := f[0].Value.(bson.D)[0].Value.(primitive.DateTime)
	if !ok || primitive.NewObjectID().Timestamp().Sub(at.Time()).Hours() < 23.9 {
		t.Errorf("the last day: %v", f)
	}
	if d := f[1].Value.(primitive.DateTime).Time().UTC().Format("2006-01-02"); d != "2024-01-31" {
		t.Errorf("months count from 0: %s", d)
	}
}

func TestDexShellManyStatements(t *testing.T) {
	st, err := dexShParse("use shop\ndb.a.find({x: ';'})\n\n  .sort({x: 1}); show collections\n// the end\ndb.b.drop()")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range st {
		got = append(got, s.Text)
	}
	if len(st) != 4 || got[0] != "use shop" || !strings.HasSuffix(got[1], ".sort({x: 1})") || got[2] != "show collections" || got[3] != "db.b.drop()" {
		t.Fatalf("%q", got)
	}
}

func TestDexShellSaysWhatIsWrong(t *testing.T) {
	for _, c := range []struct {
		in, at, msg string // at: the text the error points to
	}{
		{`db.a.find({x: 1)`, `)`, "a comma or }"},
		{`db.a.find({x: 1`, `{x`, "not closed"},
		{`db.a.find({x: "a})`, `"a`, "not closed"},
		{`db.a.find({a.b: 1})`, `a.b`, "needs quotes"},
		{`db.a.find({x: paid})`, `paid`, "needs quotes"},
		{`db.a.find({}).forEach(d => print(d))`, `d =>`, ""},
		{`var x = 1`, `var`, "mongosh"},
		{`print("x")`, `print`, "mongosh"},
		{`db.my-orders.find()`, `-`, `db["my-…"]`},
		{`db.a.updateOne({}, {a: 1})`, `updateOne`, "$set"},
		{`db.a.replaceOne({}, {$set: {a: 1}})`, `replaceOne`, "updateOne"},
		{`db.a.deleteMany()`, `deleteMany`, "a filter"},
		{`db.a.frobnicate({})`, `frobnicate`, "not read here"},
		{`db.a.countDocuments({}).sort({a: 1})`, `sort`, "does not follow"},
		{`db.a.find`, `find`, "parentheses"},
		{`db.a.find({_id: ObjectId("zz")})`, `ObjectId`, "24 hexadecimal"},
		{`db.a.find({d: ISODate("yesterday")})`, `ISODate`, "date"},
		{`db`, `db`, "say what to do"},
		{`db.a.aggregate([{$match: {}, $sort: {a: 1}}])`, `aggregate`, "one $operator"},
	} {
		_, derr := (&dexMongoAdapter{caps: dexCaps{EditableRows: true}}).shell(context.Background(), dexQueryRequest{Command: c.in, Database: "x"}, 10)
		if derr == nil {
			t.Fatalf("%s: read", c.in)
		}
		if !strings.Contains(derr.Message, c.msg) {
			t.Errorf("%s: %s", c.in, derr.Message)
		}
		if want := strings.Index(c.in, c.at) + 1; derr.Position != want {
			t.Errorf("%s: position %d, want %d (%s)", c.in, derr.Position, want, derr.Message)
		}
	}
	ro := &dexMongoAdapter{}
	if _, derr := ro.shell(context.Background(), dexQueryRequest{Command: "db.a.drop()", Database: "x"}, 10); derr == nil || !strings.Contains(derr.Message, "read-only") {
		t.Errorf("a write on a read-only connection: %v", derr)
	}
	if _, derr := (&dexMongoAdapter{}).shell(context.Background(), dexQueryRequest{Command: "db.a.stats()", Database: "x", Explain: true}, 10); derr == nil || !strings.Contains(derr.Message, "no plan") {
		t.Errorf("explaining what has no plan: %v", derr)
	}
}

func TestDexShellReplies(t *testing.T) {
	up, _ := shCmd(t, `db.a.updateOne({}, {$set: {a: 1}})`)
	set, derr := dexShReplySet(up, bson.D{{Key: "n", Value: int32(3)}, {Key: "nModified", Value: int32(2)}, {Key: "ok", Value: 1.0}})
	if derr != nil || set.AffectedRows != 2 || set.Message != "3 matched, 2 modified." {
		t.Errorf("%+v %v", set, derr)
	}
	set, _ = dexShReplySet(up, bson.D{{Key: "n", Value: int32(1)}, {Key: "nModified", Value: int32(0)}, {Key: "upserted", Value: bson.A{bson.D{{Key: "index", Value: int32(0)}, {Key: "_id", Value: int32(7)}}}}})
	if set.AffectedRows != 1 || !strings.Contains(set.Message, "_id 7") {
		t.Errorf("%+v", set)
	}
	ins, _ := shCmd(t, `db.a.insertOne({_id: 1})`)
	if _, derr = dexShReplySet(ins, bson.D{{Key: "n", Value: int32(0)}, {Key: "writeErrors", Value: bson.A{bson.D{{Key: "code", Value: int32(11000)}, {Key: "errmsg", Value: "E11000 duplicate key"}}}}}); derr == nil || derr.Code != "11000" {
		t.Errorf("a refused write is an error: %v", derr)
	}
	dis, _ := shCmd(t, `db.a.distinct("s")`)
	set, _ = dexShReplySet(dis, bson.D{{Key: "values", Value: bson.A{"x", nil, int32(2)}}})
	if set.RowCount != 3 || set.Columns[0].Name != "value" {
		t.Errorf("%+v", set)
	}
}

func TestDexPipelinePrefixes(t *testing.T) {
	op, _ := shCmd(t, `db.a.aggregate([{$match: {}}, {$sort: {a: 1}}, {$merge: "b"}])`)
	runs, note := dexShPrefixes(dexShGet(op.Cmd, "pipeline").(bson.A), 5)
	if len(runs) != 2 || len(runs[0]) != 2 || len(runs[1]) != 3 || !strings.Contains(note, "$merge") {
		t.Errorf("%v %q", runs, note)
	}
}

func TestDexFieldPaths(t *testing.T) {
	got := dexFieldPaths([]json.RawMessage{
		[]byte(`{"_id":{"$oid":"65a1b2c3d4e5f60718293a4b"},"a":{"b":1},"items":[{"sku":"x"}]}`),
		[]byte(`{"_id":2,"a":{"b":"t"}}`)})
	by := map[string]dexSuggestItem{}
	for _, g := range got {
		by[g.Name] = g
	}
	if by["_id"].Detail != "ObjectId or number" || by["a.b"].Detail != "number or string" || by["items.sku"].Info != "in 1 of 2 documents sampled" {
		t.Errorf("%+v", got)
	}
}

func TestDexValkeyLines(t *testing.T) {
	src := "GET foo\n\n# a note\n  SET k \"two\nlines\"\nPING"
	got, err := dexValkeyLines(src)
	if err != nil || len(got) != 3 || got[1].Text != "SET k \"two\nlines\"" || src[got[1].Offset:got[1].Offset+3] != "SET" || got[2].Verb != "PING" {
		t.Errorf("%+v %v", got, err)
	}
	if _, err := dexValkeyLines("GET a\nSET k \"x"); err == nil || err.(*dexShErr).At != 6 {
		t.Errorf("an open quote says where: %v", err)
	}
}

func TestDexErrorPos(t *testing.T) {
	src := "\n  SELECT 'é😀';\nSELECT x"
	st := dexSplitSQL(strings.TrimSpace(src))
	if got := dexErrorPos(src, st[1].Offset, 8, 0); got != 1+strings.Index("\n  SELECT 'e..';\nSELECT x", "x") {
		t.Errorf("position %d", got)
	}
	if dexErrorPos(src, 5, 0, 0) != 0 || dexErrorPos(src, 0, 3, 10) != 0 {
		t.Error("an unknown position stays unknown")
	}
}

func TestDexSuggestLive(t *testing.T) {
	find := func(items []dexSuggestItem, name string) *dexSuggestItem {
		for i := range items {
			if items[i].Name == name {
				return &items[i]
			}
		}
		return nil
	}
	ctx := context.Background()
	for _, engine := range []string{dexMySQL, dexPostgres} {
		t.Run(engine, func(t *testing.T) {
			a, tg := dexLive(t, engine)
			ad, err := a.dexOpen(ctx, tg)
			if err != nil {
				t.Fatal(err)
			}
			defer ad.Close()
			run := func(db, sql string) dexResult {
				t.Helper()
				r, _ := ad.Query(ctx, dexQueryRequest{SQL: sql, Database: db})
				return r
			}
			db := "editor_t"
			run("", "DROP DATABASE IF EXISTS "+db)
			if r := run("", "CREATE DATABASE "+db); r.Error != nil {
				t.Fatal(r.Error)
			}
			t.Cleanup(func() {
				if pg, ok := ad.(*dexPGAdapter); ok {
					pg.t.close()
				}
				if ad2, err := a.dexOpen(ctx, tg); err == nil {
					ad2.Query(ctx, dexQueryRequest{SQL: "DROP DATABASE " + db})
					ad2.Close()
				}
			})
			run(db, "CREATE TABLE orders (id INT PRIMARY KEY, status VARCHAR(20) NOT NULL, note TEXT); CREATE INDEX s ON orders (status)")
			run(db, "CREATE VIEW paid AS SELECT * FROM orders")
			ask := func(what, table, q string) []dexSuggestItem {
				t.Helper()
				items, _, err := dexSuggest(ctx, ad, engine, dexSuggestAsk{What: what, Database: db, Table: table, Q: q})
				if err != nil {
					t.Fatalf("%s: %v", what, err)
				}
				return items
			}
			if it := ask("tables", "", ""); len(it) != 2 || find(it, "paid").Kind != "view" {
				t.Errorf("tables: %+v", it)
			}
			if it := ask("tables", "", "ORD"); len(it) != 1 {
				t.Errorf("tables by what is typed: %+v", it)
			}
			if it := ask("tables", "", "%"); len(it) != 0 {
				t.Errorf("%% is not a wildcard here: %+v", it)
			}
			cols := ask("columns", "orders", "")
			if len(cols) != 3 || cols[0].Key != "primary key" || cols[1].Key != "indexed" || !strings.HasSuffix(cols[1].Detail, "not null") {
				t.Errorf("columns: %+v", cols)
			}
			words := ask("words", "", "")
			kw, fn := find(words, "SELECT"), find(words, "DATE_FORMAT")
			if engine == dexPostgres {
				fn = find(words, "date_trunc")
			}
			if kw == nil || !kw.Reserved || fn == nil {
				t.Errorf("words: %v %v of %d", kw, fn, len(words))
			}
			f, name, dyn := ask("function", "", "date_trunc"), "work_mem", "yes"
			if engine == dexMySQL {
				f, name, dyn = ask("function", "", "date_format"), "sort_buffer_size", "" // asked about one at a time
			}
			if len(f) == 0 || !strings.Contains(f[0].Detail, "(") || f[0].Info == "" {
				t.Errorf("function: %+v", f)
			}
			v := find(ask("variables", "", ""), name)
			if v == nil || v.Value == "" || v.Dynamic != dyn || !strings.Contains(v.Scope, "session") {
				t.Errorf("variable: %+v", v)
			}
			if engine == dexMySQL {
				if s := find(ask("status", "", ""), "Threads_connected"); s == nil {
					t.Error("no status names")
				}
			}
			// Where an error points, in the whole text.
			for _, src := range []string{"SELECT 1;\nSELECT nope FROM orders", "SELECT 1;\n SELECT * FROM orders WHERE nope = 1"} {
				r := run(db, src)
				if r.Error == nil || r.Error.Position != strings.Index(src, "nope")+1 {
					t.Errorf("%q: %+v", src, r.Error)
				}
			}
			src := "SELECT 1;\nSELECT *\nFORM orders"
			r, _ := ad.Query(ctx, dexQueryRequest{SQL: src, Database: db, Tag: "dbcanvas-dex-x"})
			if r.Error == nil || r.Error.Position < strings.Index(src, "FORM")+1 || strings.Contains(r.Error.Message, "dbcanvas") {
				t.Errorf("%q: %+v", src, r.Error)
			}
			r, _ = ad.Query(ctx, dexQueryRequest{SQL: "SELECT nope FROM orders", Database: db, Explain: true})
			if r.Error == nil || r.Error.Position != 8 {
				t.Errorf("explain: %+v", r.Error)
			}
		})
	}
}

func TestDexValkeyManyLive(t *testing.T) {
	ctx := context.Background()
	a, tg := dexLive(t, dexValkey)
	ad, err := a.dexOpen(ctx, tg)
	if err != nil {
		t.Fatal(err)
	}
	r, _ := ad.Query(ctx, dexQueryRequest{Command: "SET editor:a 1\nMULTI\nINCR editor:a\nINCR editor:a\nEXEC\nGET editor:a"})
	if r.Error != nil || len(r.Sets) != 6 || dexStr(r.Sets[5].Rows[0][0]) != "3" || r.Sets[5].Statement != "GET editor:a" {
		t.Fatalf("%+v %v", r.Sets, r.Error)
	}
	src := "GET editor:a\nLPUSH editor:a x\nGET editor:a"
	r, _ = ad.Query(ctx, dexQueryRequest{Command: src})
	if r.Error == nil || len(r.Sets) != 1 || r.Error.Position != strings.Index(src, "LPUSH")+1 || !strings.Contains(r.Error.Detail, "2 of 3") {
		t.Fatalf("a failing command stops the rest: %+v %+v", r.Sets, r.Error)
	}
	if r, _ = ad.Query(ctx, dexQueryRequest{Command: "KEYS *"}); r.Error == nil || r.Error.Name != "Refused" {
		t.Error("KEYS stays refused")
	}
	keys, _, err := dexSuggest(ctx, ad, dexValkey, dexSuggestAsk{What: "keys", Q: "editor:"})
	if err != nil || len(keys) != 1 || keys[0].Detail != "string" {
		t.Errorf("keys: %+v %v", keys, err)
	}
	if keys, _, _ = dexSuggest(ctx, ad, dexValkey, dexSuggestAsk{What: "keys", Q: "editor*"}); len(keys) != 0 {
		t.Errorf("a * that is typed is a *: %+v", keys)
	}
	cmds, _, err := dexSuggest(ctx, ad, dexValkey, dexSuggestAsk{What: "commands"})
	by := map[string]dexSuggestItem{}
	for _, c := range cmds {
		by[c.Name] = c
	}
	if err != nil || by["SET"].Since != "1.0.0" || !strings.HasPrefix(by["SET"].Detail, "SET key value [NX | XX] [GET] [EX seconds | PX milliseconds") ||
		by["CONFIG GET"].Info == "" || len(by["CONFIG"].Subs) == 0 {
		t.Errorf("commands: %v %+v %+v %+v", err, by["SET"], by["CONFIG"], by["CONFIG GET"])
	}
	for _, n := range []string{"ZADD", "XADD", "DEL", "GEOSEARCH", "SORT"} {
		t.Log(by[n].Detail)
	}

	// A session follows MULTI across and within runs, and the picked database.
	s := dexLiveSession(t, a, tg, "0")
	a.dexSessionQuery(ctx, s, dexQueryRequest{Command: "PING\nMULTI\nINCR editor:a"})
	if s.tx.State != "multi" || s.tx.Statements != 1 {
		t.Errorf("after MULTI: %+v", s.tx)
	}
	a.dexSessionQuery(ctx, s, dexQueryRequest{Command: "DISCARD"})
	if s.tx.State != "none" {
		t.Errorf("after DISCARD: %+v", s.tx)
	}
	res := a.dexSessionQuery(ctx, s, dexQueryRequest{Command: "EXISTS editor:a\nDEL editor:a", Database: "3"})
	if res.Error != nil || fmt.Sprint(res.Sets[0].Rows[0][0]) != "0" {
		t.Errorf("another database in the same session: %+v %v", res.Sets, res.Error)
	}
	a.dexSessionQuery(ctx, s, dexQueryRequest{Command: "DEL editor:a", Database: "0"})
}

func TestDexSuggestVariableLive(t *testing.T) {
	a, tg := dexLive(t, dexMySQL)
	ctx := context.Background()
	ad, err := a.dexOpen(ctx, tg)
	if err != nil {
		t.Fatal(err)
	}
	defer ad.Close()
	state := func() string {
		r, _ := ad.Query(ctx, dexQueryRequest{Limit: 1000, SQL: "SELECT GROUP_CONCAT(VARIABLE_NAME) FROM performance_schema.variables_info WHERE VARIABLE_SOURCE = 'DYNAMIC'; SHOW GLOBAL VARIABLES"})
		var out []string
		for _, s := range r.Sets {
			for _, row := range s.Rows {
				if n := dexStr(row[0]); !strings.HasPrefix(n, "gtid_") {
					out = append(out, strings.Join([]string{n, dexStr(row[len(row)-1])}, "="))
				}
			}
		}
		return strings.Join(out, "\n")
	}
	before := state()
	for name, want := range map[string]string{
		"max_connections": "yes", "sql_mode": "yes", "innodb_buffer_pool_size": "yes", "sql_log_bin": "yes", "timestamp": "yes",
		"port": "no,", "version": "no,", "innodb_buffer_pool_instances": "no,", "datadir": "no,", "external_user": "no,",
		"no_such_variable": "not known", "x'; DROP": "not known",
	} {
		items, _, err := dexSuggest(ctx, ad, dexMySQL, dexSuggestAsk{What: "variable", Q: name})
		if err != nil || len(items) != 1 || !strings.HasPrefix(items[0].Dynamic, want) {
			t.Errorf("%s: %+v %v, want %s", name, items, err, want)
		}
	}
	if after := state(); after != before {
		t.Error("asking changed a variable")
	}
	items, _, _ := dexSuggest(ctx, ad, dexMySQL, dexSuggestAsk{What: "variable", Q: "port", Kind: "proxysql"})
	if len(items) != 1 || !strings.Contains(items[0].Dynamic, "ProxySQL") {
		t.Errorf("%+v", items)
	}
}

// The editor's own snippets: those that only read are run, with values in place of their names.
func TestDexSnippetsLive(t *testing.T) {
	raw, err := os.ReadFile("web/src/lib/dbxSnippets.json")
	if err != nil {
		t.Fatal(err)
	}
	var list []struct {
		Engine, Label, Text string
		Try                 map[string]any
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	for _, s := range list {
		switch s.Engine {
		case dexMongoDB:
			if _, err := dexShParse(s.Text); err != nil {
				t.Errorf("%s: %v", s.Label, err)
			}
		case dexValkey:
			if _, err := dexValkeyLines(s.Text); err != nil {
				t.Errorf("%s: %v", s.Label, err)
			}
		}
	}
	for _, engine := range []string{dexMySQL, dexPostgres} {
		t.Run(engine, func(t *testing.T) {
			ad := dexSplitLive(t, engine)
			for _, s := range list {
				if s.Engine != engine || s.Try == nil {
					continue
				}
				q := s.Text
				for k, v := range s.Try {
					lit := fmt.Sprint(v)
					if x, ok := v.(string); ok {
						lit = dexQuoteLiteral(engine, x)
					}
					q = strings.ReplaceAll(q, ":"+k, lit)
				}
				if r, _ := ad.Query(context.Background(), dexQueryRequest{SQL: q, Limit: 10}); r.Error != nil {
					t.Errorf("%s: %v", s.Label, r.Error)
				}
			}
		})
	}
}
