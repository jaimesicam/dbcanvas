package main

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// dexFakeMongo speaks enough of MongoDB's protocol to see what is sent to it: it says it is a
// replica set's primary, keeps every command, and answers with what answer returns.
type dexFakeMongo struct {
	mu     sync.Mutex
	got    []bson.D
	answer func(cmd bson.D) bson.D
	addr   string
}

func (f *dexFakeMongo) names() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.got {
		if n := c[0].Key; n != "hello" && n != "getParameter" && n != "isMaster" && n != "ismaster" && n != "endSessions" {
			out = append(out, n)
		}
	}
	return strings.Join(out, " ")
}

func (f *dexFakeMongo) last(name string) bson.D {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.got) - 1; i >= 0; i-- {
		if f.got[i][0].Key == name {
			return f.got[i]
		}
	}
	return nil
}

func dexNewFakeMongo(t *testing.T, answer func(bson.D) bson.D) *dexFakeMongo {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	f := &dexFakeMongo{answer: answer, addr: l.Addr().String()}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f
}

func (f *dexFakeMongo) serve(c net.Conn) {
	defer c.Close()
	for {
		head := make([]byte, 16)
		if _, err := io.ReadFull(c, head); err != nil {
			return
		}
		body := make([]byte, binary.LittleEndian.Uint32(head)-16)
		if _, err := io.ReadFull(c, body); err != nil {
			return
		}
		legacy := binary.LittleEndian.Uint32(head[12:]) == 2004
		raw := body[4:]
		if legacy { // OP_QUERY: flags, name, skip, return, then the document
			i := strings.IndexByte(string(body[4:]), 0)
			raw = body[4+i+1+8:]
		} else {
			raw = raw[1:]
		}
		var cmd bson.D
		if bson.Unmarshal(raw[:binary.LittleEndian.Uint32(raw)], &cmd) != nil || len(cmd) == 0 {
			return
		}
		f.mu.Lock()
		f.got = append(f.got, cmd)
		f.mu.Unlock()
		var out bson.D
		switch cmd[0].Key {
		case "hello", "isMaster", "ismaster":
			out = bson.D{{Key: "ok", Value: 1}, {Key: "isWritablePrimary", Value: true}, {Key: "ismaster", Value: true}, {Key: "helloOk", Value: true}, {Key: "setName", Value: "rs0"},
				{Key: "hosts", Value: bson.A{f.addr}}, {Key: "me", Value: f.addr}, {Key: "maxWireVersion", Value: 25}, {Key: "minWireVersion", Value: 0}, {Key: "logicalSessionTimeoutMinutes", Value: 30},
				{Key: "maxBsonObjectSize", Value: 16777216}, {Key: "maxMessageSizeBytes", Value: 48000000}, {Key: "maxWriteBatchSize", Value: 100000}}
		case "getParameter":
			out = bson.D{{Key: "transactionLifetimeLimitSeconds", Value: 45}, {Key: "ok", Value: 1}}
		default:
			if out = f.answer(cmd); out == nil {
				out = bson.D{{Key: "ok", Value: 1}}
			}
		}
		doc, _ := bson.Marshal(out)
		var msg []byte
		if legacy {
			msg = append(make([]byte, 20), doc...)
			binary.LittleEndian.PutUint32(msg[16:], 1)
			msg = append(append([]byte{}, dexFakeHead(len(msg), head, 1)...), msg...)
		} else {
			msg = append([]byte{0, 0, 0, 0, 0}, doc...)
			msg = append(append([]byte{}, dexFakeHead(len(msg), head, 2013)...), msg...)
		}
		if _, err := c.Write(msg); err != nil {
			return
		}
	}
}

func dexFakeHead(n int, req []byte, op uint32) []byte {
	h := make([]byte, 16)
	binary.LittleEndian.PutUint32(h, uint32(n+16))
	copy(h[8:], req[4:8])
	binary.LittleEndian.PutUint32(h[12:], op)
	return h
}

func dexFakeCursor(ns string, docs ...bson.D) bson.D {
	a := bson.A{}
	for _, d := range docs {
		a = append(a, d)
	}
	return bson.D{{Key: "cursor", Value: bson.D{{Key: "id", Value: int64(0)}, {Key: "ns", Value: ns}, {Key: "firstBatch", Value: a}}}, {Key: "ok", Value: 1}}
}

func dexFakeMongoSession(t *testing.T, f *dexFakeMongo) (*App, *dexSession) {
	t.Helper()
	old := dexOpenStub
	dexOpenStub = func(ctx context.Context, _ dexTarget) (dexAdapter, error) {
		cl, err := mongo.Connect(ctx, options.Client().ApplyURI("mongodb://"+f.addr+"/?directConnection=true"))
		if err != nil {
			return nil, err
		}
		return &dexMongoAdapter{client: cl, closer: func() { _ = cl.Disconnect(context.Background()) }, caps: dexCapsFor(dexMongoDB, false)}, nil
	}
	t.Cleanup(func() { dexOpenStub = old })
	a := newTestApp(t)
	return a, dexLiveSession(t, a, dexTarget{Conn: dexConnection{ID: "1~n~x", Engine: dexMongoDB, Transport: "network", Kind: "psmdb"}}, "shop")
}

const dexFakeOrders = "shop.orders"

func dexFakeExplain(cmd bson.D) bson.D {
	win := bson.D{{Key: "stage", Value: "FETCH"}, {Key: "inputStage", Value: bson.D{{Key: "stage", Value: "IXSCAN"}, {Key: "indexName", Value: "status_1"}}}}
	inner, _ := dexShGet(cmd, "explain").(bson.D)
	if dexShGet(inner, "hint") != nil {
		win = bson.D{{Key: "stage", Value: "COLLSCAN"}}
	}
	out := bson.D{{Key: "queryPlanner", Value: bson.D{{Key: "namespace", Value: dexFakeOrders}, {Key: "planCacheKey", Value: "ABC"}, {Key: "winningPlan", Value: win},
		{Key: "rejectedPlans", Value: bson.A{bson.D{{Key: "stage", Value: "COLLSCAN"}}}}}}}
	if dexShGet(cmd, "verbosity") == "executionStats" {
		out = append(out, bson.E{Key: "executionStats", Value: bson.D{{Key: "nReturned", Value: 2}, {Key: "totalDocsExamined", Value: 40}, {Key: "totalKeysExamined", Value: 2}, {Key: "executionTimeMillis", Value: 3}}})
	}
	return append(out, bson.E{Key: "ok", Value: 1})
}

func TestDexMongoPlans(t *testing.T) {
	f := dexNewFakeMongo(t, func(cmd bson.D) bson.D {
		switch cmd[0].Key {
		case "explain":
			return dexFakeExplain(cmd)
		case "find":
			return dexFakeCursor(dexFakeOrders, bson.D{{Key: "_id", Value: 1}}, bson.D{{Key: "_id", Value: 2}})
		case "aggregate":
			return dexFakeCursor(dexFakeOrders, bson.D{{Key: "planCacheKey", Value: "ABC"}, {Key: "isActive", Value: true}, {Key: "cachedPlan", Value: bson.D{{Key: "stage", Value: "COLLSCAN"}}}})
		case "update":
			return bson.D{{Key: "n", Value: 2}, {Key: "nModified", Value: 2}, {Key: "ok", Value: 1}}
		}
		return nil
	})
	a, s := dexFakeMongoSession(t, f)
	body := func(cmd string, more ...any) map[string]any {
		b := map[string]any{"sessionId": s.ID, "database": "shop", "command": cmd}
		for i := 0; i+1 < len(more); i += 2 {
			b[more[i].(string)] = more[i+1]
		}
		return b
	}
	find := `db.orders.find({status: "paid"})`
	res := a.dexSessionQuery(context.Background(), s, dexQueryRequest{Command: find, Database: "shop", Limit: 10, Measure: true})
	if c, _ := res.Extra["cost"].(*dexCost); res.Error != nil || c == nil || c.Headline != "Read 40 documents to return 2." {
		t.Errorf("cost %v %s", res.Error, dexStrAny(res.Extra))
	}
	res = a.dexSessionQuery(context.Background(), s, dexQueryRequest{Command: `db.orders.updateMany({status: "paid"}, {$set: {a: 1}})`, Database: "shop", Measure: true})
	if c, _ := res.Extra["cost"].(*dexCost); c == nil || c.Headline != "Read 40 documents to change 2." || !strings.HasSuffix(f.names(), "explain update") {
		t.Errorf("a write's cost is read before it: %s %s", f.names(), dexStrAny(res.Extra))
	}
	out := dexNoErr(t, dexPost(t, a.handleDexPlanMeasure, body(find)))
	if !strings.Contains(dexStrAny(out["result"]), "executionStats") || !strings.Contains(dexStrAny(out["result"]), "Read 40 documents") {
		t.Errorf("measured %v", out)
	}
	before := f.names()
	out = dexNoErr(t, dexPost(t, a.handleDexPlanMeasure, body(`db.orders.deleteMany({status: "paid"})`)))
	if !strings.Contains(dexStrAny(out), "changed none of them") || f.names() != before+" explain" {
		t.Errorf("a measured delete: %s", f.names())
	}
	if out = dexPost(t, a.handleDexPlanMeasure, body(`db.orders.aggregate([{$out: "x"}])`)); out["error"] == nil {
		t.Error("$out was measured")
	}
	out = dexNoErr(t, dexPost(t, a.handleDexPlanBehind, body(find)))
	if l, _ := out["cache"].([]any); len(l) != 1 || !strings.Contains(dexStrAny(f.last("aggregate")), "planCacheStats") {
		t.Errorf("plan cache %v", out)
	}
	out = dexNoErr(t, dexPost(t, a.handleDexPlanHint, body(find, "hint", map[string]any{"kind": "noindex"})))
	if !strings.Contains(dexStr(out["before"]), "IXSCAN") || strings.Contains(dexStr(out["after"]), "IXSCAN") {
		t.Errorf("hint %v", out)
	}
	out = dexNoErr(t, dexPost(t, a.handleDexTouch, body(`db.orders.updateOne({status: "paid"}, {$set: {a: 1}})`)))
	if out["text"] != "finds its documents by index status_1, and changes one at most" {
		t.Errorf("touch %v", out)
	}
}

func TestDexMongoTransaction(t *testing.T) {
	bad := false
	f := dexNewFakeMongo(t, func(cmd bson.D) bson.D {
		switch cmd[0].Key {
		case "find":
			n := 1
			if dexShGet(cmd, "limit") == nil { // read again after the change
				n = 2
			}
			return dexFakeCursor(dexFakeOrders, bson.D{{Key: "_id", Value: 7}, {Key: "a", Value: n}})
		case "update":
			if bad {
				return bson.D{{Key: "ok", Value: 0}, {Key: "code", Value: 112}, {Key: "codeName", Value: "WriteConflict"}, {Key: "errmsg", Value: "Write conflict"}, {Key: "errorLabels", Value: bson.A{"TransientTransactionError"}}}
			}
			return bson.D{{Key: "n", Value: 1}, {Key: "nModified", Value: 1}, {Key: "ok", Value: 1}}
		case "aggregate", "currentOp":
			return bson.D{{Key: "inprog", Value: bson.A{}}, {Key: "ok", Value: 1}}
		}
		return nil
	})
	a, s := dexFakeMongoSession(t, f)
	tx := func(action string) map[string]any {
		t.Helper()
		r := httptest.NewRequest("POST", "/", strings.NewReader(`{"action":"`+action+`"}`))
		r.SetPathValue("ses", s.ID)
		w := httptest.NewRecorder()
		a.handleDexMongoTx(w, withPrincipal(r, principal{}))
		var out map[string]any
		_ = bson.UnmarshalExtJSON(w.Body.Bytes(), false, &out)
		return out
	}
	say := func(cmd string) dexResult {
		return a.dexSessionQuery(context.Background(), s, dexQueryRequest{Command: cmd, Database: "shop", Limit: 10})
	}
	if out := tx("commit"); out["error"] == nil {
		t.Error("committed nothing")
	}
	if out := tx("begin"); out["error"] != nil || s.info().Tx.State != "open" || s.info().Tx.LimitS != 45 {
		t.Fatalf("begin %v %+v", out, s.info().Tx)
	}
	up := `db.orders.updateOne({_id: 7}, {$set: {a: 2}})`
	if r := say(up); r.Error != nil {
		t.Fatal(r.Error)
	}
	first := f.last("update")
	if dexShGet(first, "autocommit") != false || dexShGet(first, "startTransaction") != true || dexShGet(first, "txnNumber") == nil {
		t.Errorf("the update is not in the transaction: %v", first)
	}
	say(up)
	in := s.info()
	if len(in.Changes) != 1 || in.Changes[0].Count != 2 || in.Changes[0].Name != "orders" || in.Tx.Statements != 2 {
		t.Errorf("%+v %+v", in.Changes, in.Tx)
	}
	hold := map[string]any{}
	a.dexHolding(context.Background(), s, in, hold)
	if hold["rowsChanged"] != int64(2) || hold["collections"] != 1 {
		t.Errorf("holding %v", hold)
	}
	if r := a.dexSessionQuery(context.Background(), s, dexQueryRequest{Command: "db.orders.find()", Database: "shop", Explain: true}); r.Error == nil || s.info().Tx.State != "open" {
		t.Error("an explain went into the transaction")
	}
	if out := tx("commit"); out["error"] != nil || s.info().Tx.State != "none" || len(s.info().Changes) != 0 || f.last("commitTransaction") == nil {
		t.Errorf("commit %v %+v", out, s.info())
	}

	// a failed operation ends the transaction
	tx("begin")
	bad = true
	if r := say(up); r.Error == nil || s.info().Tx.State != "failed" {
		t.Errorf("%+v %+v", r.Error, s.info().Tx)
	}
	if out := tx("commit"); out["error"] == nil {
		t.Error("a failed transaction was committed")
	}
	if tx("rollback"); s.info().Tx.State != "none" {
		t.Errorf("%+v", s.info().Tx)
	}

	// try it
	bad = false
	b := map[string]any{"sessionId": s.ID, "database": "shop", "command": up}
	out := dexNoErr(t, dexPost(t, a.handleDexTry, b))
	tried := out["tried"].(map[string]any)
	if rows, _ := tried["rows"].([]any); len(rows) != 1 || !strings.Contains(dexStrAny(rows), `"before":[7,1]`) || !strings.Contains(dexStrAny(rows), `"after":[7,2]`) || s.info().Tx.State != "open" {
		t.Errorf("tried %s %+v", dexStrAny(tried), s.info().Tx)
	}
	tx("rollback")
	if f.last("abortTransaction") == nil {
		t.Error("nothing was rolled back on the server")
	}
	bad = true
	if out = dexPost(t, a.handleDexTry, b); out["error"] == nil || s.info().Tx.State != "none" {
		t.Errorf("a failed try left %+v", s.info().Tx)
	}
}
