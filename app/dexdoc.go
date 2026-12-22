package main

// Database Explorer — MongoDB documents as text, and staged changes to them.
//
// A document is shown for editing as mongosh writes one, because its types matter and JSON has too
// few: 5 is an int, Double(5) and NumberLong("5") are not. What changed is worked out as $set and
// $unset against the text that was handed out, so a field somebody else changed meanwhile, and that
// was not touched here, keeps their value.
//
// On a replica set or through mongos the changes go in one transaction. A standalone server has
// none, so there they are applied one by one, and both the review and the outcome say so.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

var dexDocIdent = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

// dexDocShell is a BSON value on one line, as dexDocValue reads it back with every type kept.
func dexDocShell(v any) string {
	var b strings.Builder
	dexDocWrite(&b, v, -1)
	return b.String()
}

// dexDocPretty is dexDocShell with a line for each field.
func dexDocPretty(v any) string {
	var b strings.Builder
	dexDocWrite(&b, v, 0)
	return b.String()
}

func dexDocQuote(s string) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSpace(b.String())
}

func dexDocWrite(b *strings.Builder, v any, depth int) {
	next := depth + 1
	if depth < 0 {
		next = -1
	}
	list := func(open, end string, n int, item func(i int)) {
		if n == 0 {
			b.WriteString(open + end)
			return
		}
		b.WriteString(open)
		for i := 0; i < n; i++ {
			switch {
			case depth >= 0:
				b.WriteString("\n" + strings.Repeat("  ", next))
			case i > 0 || open == "{":
				b.WriteByte(' ')
			}
			item(i)
			if i < n-1 {
				b.WriteByte(',')
			}
		}
		if depth >= 0 {
			b.WriteString("\n" + strings.Repeat("  ", depth))
		} else if open == "{" {
			b.WriteByte(' ')
		}
		b.WriteString(end)
	}
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(x))
	case string:
		b.WriteString(dexDocQuote(x))
	case int, int32:
		fmt.Fprint(b, x)
	case int64:
		fmt.Fprintf(b, `NumberLong("%d")`, x)
	case float64:
		switch {
		case math.IsInf(x, 1):
			b.WriteString("Infinity")
		case math.IsInf(x, -1):
			b.WriteString("-Infinity")
		case math.IsNaN(x):
			b.WriteString("NaN")
		case x == math.Trunc(x):
			b.WriteString("Double(" + strconv.FormatFloat(x, 'f', -1, 64) + ")")
		default:
			b.WriteString(strconv.FormatFloat(x, 'g', -1, 64))
		}
	case primitive.ObjectID:
		b.WriteString(`ObjectId("` + x.Hex() + `")`)
	case primitive.DateTime:
		if y := x.Time().UTC().Year(); y < 0 || y > 9999 { // no text form that reads back
			fmt.Fprintf(b, `new Date(NumberLong("%d"))`, int64(x))
			return
		}
		b.WriteString(`ISODate("` + x.Time().UTC().Format("2006-01-02T15:04:05.000Z") + `")`)
	case primitive.Decimal128:
		b.WriteString(`NumberDecimal("` + x.String() + `")`)
	case primitive.Timestamp:
		fmt.Fprintf(b, "Timestamp({ t: %d, i: %d })", x.T, x.I)
	case primitive.Binary:
		if x.Subtype == 4 && len(x.Data) == 16 {
			h := hex.EncodeToString(x.Data)
			fmt.Fprintf(b, `UUID("%s-%s-%s-%s-%s")`, h[:8], h[8:12], h[12:16], h[16:20], h[20:])
			return
		}
		fmt.Fprintf(b, `BinData(%d, "%s")`, x.Subtype, base64.StdEncoding.EncodeToString(x.Data))
	case primitive.Regex:
		fmt.Fprintf(b, "RegExp(%s, %s)", dexDocQuote(x.Pattern), dexDocQuote(x.Options))
	case primitive.MinKey:
		b.WriteString("MinKey()")
	case primitive.MaxKey:
		b.WriteString("MaxKey()")
	case bson.D:
		list("{", "}", len(x), func(i int) {
			k := x[i].Key
			if !dexDocIdent.MatchString(k) {
				k = dexDocQuote(k)
			}
			b.WriteString(k + ": ")
			dexDocWrite(b, x[i].Value, next)
		})
	case bson.A:
		list("[", "]", len(x), func(i int) { dexDocWrite(b, x[i], next) })
	default:
		b.WriteString(dexMongoExt(v))
	}
}

// dexDocValue reads one value as mongosh would, and nothing after it. Sums are not read: a date
// typed without quotes, 2026-01-02, would be one.
func dexDocValue(text string) (v any, err error) {
	p := &dexShParser{src: text}
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(*dexShErr)
			if !ok {
				panic(r)
			}
			v, err = nil, e
		}
	}()
	v = dexShBSON(p.value())
	if p.space(); p.i < len(p.src) {
		return nil, p.fail(p.i, "%s is not expected here", p.near())
	}
	return v, nil
}

func dexDocParse(text string) (bson.D, *dexError) {
	v, err := dexDocValue(text)
	if err != nil {
		e := dexStageErr(dexMongoDB, "DBX_EDIT", "the document does not read: "+err.Error())
		if se, ok := err.(*dexShErr); ok {
			e.Position = dexTextPos(text, se.At)
		}
		return nil, e
	}
	d, ok := v.(bson.D)
	if !ok {
		return nil, dexStageErr(dexMongoDB, "DBX_EDIT", "a document is written { field: value }")
	}
	return d, nil
}

// dexDocNumber gives a number typed over another the type the field had: 6 typed over Double(5) is
// a double.
func dexDocNumber(old any, text string, v any) any {
	f, isFloat := v.(float64)
	n, isInt := dexMongoNumber(v)
	switch old.(type) {
	case float64:
		if isInt && !isFloat {
			return float64(n)
		}
	case int32, int64:
		if i, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64); err == nil {
			if _, was32 := old.(int32); was32 && i >= math.MinInt32 && i <= math.MaxInt32 {
				return int32(i)
			}
			return i
		}
		if _, was64 := old.(int64); was64 && isFloat && f == math.Trunc(f) && math.Abs(f) < 1<<53 {
			return n
		}
	case primitive.Decimal128:
		if d, err := primitive.ParseDecimal128(strings.TrimSpace(text)); err == nil {
			return d
		}
	}
	return v
}

// dexDocTyped is what text typed in a cell means, given what the field holds now. Text typed over
// text is text; anywhere else it is a value as mongosh reads it, and "quotes" make it text.
func dexDocTyped(old any, text string) (any, error) {
	t := strings.TrimSpace(text)
	switch old.(type) {
	case string:
		return text, nil
	case primitive.DateTime:
		if v, err := dexShDate("ISODate", []any{t}); err == nil && t != "" {
			return v, nil
		}
	case primitive.ObjectID:
		if id, err := primitive.ObjectIDFromHex(t); err == nil {
			return id, nil
		}
	}
	v, err := dexDocValue(text)
	if err != nil {
		if old == nil { // no type to go by
			return text, nil
		}
		return nil, fmt.Errorf("%s is not %s: write \"%s\" in quotes to store it as text", dexCut(t, 60), dexDocKind(old), dexCut(t, 60))
	}
	return dexDocNumber(old, text, v), nil
}

func dexDocKind(v any) string {
	switch v.(type) {
	case int32, int64, float64, primitive.Decimal128:
		return "a number"
	case bool:
		return "true or false"
	case primitive.DateTime:
		return "a date"
	case primitive.ObjectID:
		return "an ObjectId"
	case bson.A:
		return "an array"
	case bson.D:
		return "a document"
	}
	return "a value of the field's type"
}

func dexDocSame(a, b any) bool {
	x, err1 := bson.Marshal(bson.D{{Key: "v", Value: a}})
	y, err2 := bson.Marshal(bson.D{{Key: "v", Value: b}})
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

func dexDocHas(d bson.D, k string) bool {
	for _, e := range d {
		if e.Key == k {
			return true
		}
	}
	return false
}

// dexDocChanged is what turns one document into another, as $set and $unset. An embedded document is
// changed field by field; an array is written whole. The order of fields is not compared. ok is
// false when a name cannot be part of a path, and the document around it is then written whole.
func dexDocChanged(prefix string, old, now bson.D, set, unset *bson.D) (ok bool) {
	named := func(k string) bool { return k != "" && !strings.Contains(k, ".") && !strings.HasPrefix(k, "$") }
	for _, e := range now {
		was := dexShGet(old, e.Key)
		if dexDocHas(old, e.Key) && dexDocSame(was, e.Value) {
			continue
		}
		if !named(e.Key) {
			return false
		}
		a, isA := was.(bson.D)
		b, isB := e.Value.(bson.D)
		if isA && isB {
			s, u := bson.D{}, bson.D{}
			if dexDocChanged(prefix+e.Key+".", a, b, &s, &u) {
				*set, *unset = append(*set, s...), append(*unset, u...)
				continue
			}
		}
		*set = append(*set, bson.E{Key: prefix + e.Key, Value: e.Value})
	}
	for _, e := range old {
		if !dexDocHas(now, e.Key) {
			if !named(e.Key) {
				return false
			}
			*unset = append(*unset, bson.E{Key: prefix + e.Key, Value: ""})
		}
	}
	return true
}

func dexDocUpdate(set, unset bson.D) bson.D {
	out := bson.D{}
	if len(set) > 0 {
		out = append(out, bson.E{Key: "$set", Value: set})
	}
	if len(unset) > 0 {
		out = append(out, bson.E{Key: "$unset", Value: unset})
	}
	return out
}

// dexDocOp is one staged change, ready to send.
type dexDocOp struct {
	op      string
	filter  bson.D
	update  bson.D
	doc     bson.D
	preview string
	done    string // what was sent, where that is more than the review can say
}

// dexDocIDOf reads a change's identity: _id as Extended JSON, the way the page got it.
func dexDocIDOf(ch dexStageChange) (bson.D, *dexError) {
	raw := ch.Identity["_id"]
	var f bson.D
	if len(raw) == 0 {
		return nil, dexStageErr(dexMongoDB, "DBX_NO_IDENTITY", "a document is changed by its _id, which is not among the fields shown")
	}
	if err := bson.UnmarshalExtJSON([]byte(`{"_id":`+string(raw)+`}`), false, &f); err != nil {
		return nil, dexStageErr(dexMongoDB, "DBX_EDIT", "the _id does not read: "+err.Error())
	}
	return f, nil
}

// dexDocBuild writes one change. find gives the document as it is now, for the types of its fields.
func dexDocBuild(coll string, ch dexStageChange, find func(filter bson.D) (bson.D, *dexError)) (dexDocOp, *dexError) {
	fail := func(f string, a ...any) (dexDocOp, *dexError) {
		return dexDocOp{}, dexStageErr(dexMongoDB, "DBX_EDIT", fmt.Sprintf(f, a...))
	}
	at := dexShCollText(coll)
	if ch.Op == "insert" {
		doc, derr := dexDocParse(ch.Text)
		if derr != nil {
			return dexDocOp{}, derr
		}
		o := dexDocOp{op: ch.Op, doc: doc, preview: at + ".insertOne(" + dexDocShell(doc) + ")"}
		if !dexDocHas(doc, "_id") { // given here, so that the outcome names it
			o.doc = append(bson.D{{Key: "_id", Value: primitive.NewObjectID()}}, doc...)
			o.done = at + ".insertOne(" + dexDocShell(o.doc) + ")"
		}
		return o, nil
	}
	filter, derr := dexDocIDOf(ch)
	if derr != nil {
		return dexDocOp{}, derr
	}
	o := dexDocOp{op: ch.Op, filter: filter}
	switch ch.Op {
	case "delete":
		o.preview = at + ".deleteOne(" + dexDocShell(filter) + ")"
		return o, nil
	case "update":
	default:
		return fail("unsupported operation %q", ch.Op)
	}
	set, unset := bson.D{}, bson.D{}
	if ch.Text != "" {
		was, derr := dexDocParse(ch.Was)
		if derr != nil {
			return o, derr
		}
		now, derr := dexDocParse(ch.Text)
		if derr != nil {
			return o, derr
		}
		if !dexDocSame(dexShGet(was, "_id"), dexShGet(now, "_id")) {
			return fail("the _id of a document cannot be changed: insert a copy with the new _id and delete this one")
		}
		if !dexDocChanged("", was, now, &set, &unset) {
			return fail("a field whose name is empty, holds a dot or starts with $ cannot be changed here")
		}
		if len(set)+len(unset) == 0 {
			return fail("nothing changed in this document")
		}
	} else {
		now, derr := find(filter)
		if derr != nil {
			return o, derr
		}
		names := dexSortedKeys(ch.Values)
		for _, name := range append(names[:len(names):len(names)], ch.Unset...) {
			if name == "_id" || name == "" || strings.HasPrefix(name, "$") || strings.Contains(name, ".") {
				return fail("the field %q cannot be changed here", name)
			}
		}
		for _, name := range names {
			raw := ch.Values[name]
			if string(raw) == "null" {
				set = append(set, bson.E{Key: name, Value: nil})
				continue
			}
			var text string
			if err := json.Unmarshal(raw, &text); err != nil {
				return fail("the value of %s is not text", name)
			}
			v, err := dexDocTyped(dexShGet(now, name), text)
			if err != nil {
				return fail("%s: %s", name, err.Error())
			}
			set = append(set, bson.E{Key: name, Value: v})
		}
		for _, name := range ch.Unset {
			unset = append(unset, bson.E{Key: name, Value: ""})
		}
		if len(set)+len(unset) == 0 {
			return fail("nothing to change")
		}
	}
	o.update = dexDocUpdate(set, unset)
	o.preview = at + ".updateOne(" + dexDocShell(filter) + ", " + dexDocShell(o.update) + ")"
	return o, nil
}

func dexSortedKeys(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// dexShCollText names a collection in shell text.
func dexShCollText(coll string) string {
	for _, p := range strings.Split(coll, ".") {
		if !dexDocIdent.MatchString(p) || dexShMethods[p] {
			return "db.getCollection(" + dexDocQuote(coll) + ")"
		}
	}
	return "db." + coll
}

const (
	dexDocOneTx  = "All of them in one transaction, or none."
	dexDocOpenTx = "They go into the transaction this tab has open, and are kept when you commit it. If one fails, MongoDB has no way back to before it, so the whole transaction is rolled back."
	dexDocSingle = "This server is a standalone, which has no transactions. The changes are applied one by one, in this order, and stop at the first that fails. The ones before it stay."
)

func (a *App) dexStageMongo(ctx context.Context, s *dexSession, req dexStageRequest, out dexStageResult) dexStageResult {
	res := a.dexSessionHold(ctx, s, dexQueryRequest{Command: fmt.Sprintf("%d staged changes to %s", len(req.Changes), req.Object)}, func(run context.Context, _ dexQueryRequest) (dexResult, error) {
		m, ok := s.ad.(*dexMongoAdapter)
		if !ok || m.sess == nil {
			return dexResult{}, fmt.Errorf("this session cannot be used for changes")
		}
		coll := m.client.Database(req.Database).Collection(req.Object)
		var hello struct {
			Set     string `bson:"setName"`
			Msg     string `bson:"msg"`
			Primary string `bson:"primary"`
			Writes  bool   `bson:"isWritablePrimary"`
		}
		if err := m.client.Database("admin").RunCommand(run, bson.D{{Key: "hello", Value: 1}}).Decode(&hello); err != nil {
			return dexResult{}, dexMongoError(err, run)
		}
		if !hello.Writes && hello.Set != "" {
			to := ""
			if hello.Primary != "" {
				to = " The primary is " + hello.Primary + "."
			}
			return dexResult{}, dexStageErr(dexMongoDB, "DBX_READONLY", "this member is a secondary, which takes no writes."+to)
		}
		tx := hello.Set != "" || hello.Msg == "isdbgrid"
		out.How = dexDocSingle
		if tx {
			out.How = dexDocOneTx
		}
		read := run
		if m.inTx {
			out.How, read = dexDocOpenTx, mongo.NewSessionContext(run, m.sess)
		}
		ops := make([]dexDocOp, 0, len(req.Changes))
		for i, ch := range req.Changes {
			op, derr := dexDocBuild(req.Object, ch, func(f bson.D) (bson.D, *dexError) {
				var d bson.D
				err := coll.FindOne(read, f).Decode(&d)
				if err == mongo.ErrNoDocuments {
					return nil, dexStageErr(dexMongoDB, "DBX_ROWS", fmt.Sprintf("change %d: the document with %s is gone", i+1, dexDocShell(f)))
				}
				if err != nil {
					return nil, dexMongoError(err, run)
				}
				return d, nil
			})
			if derr != nil {
				out.Failed = i + 1
				if derr.Code != "" && strings.HasPrefix(derr.Code, "DBX_") {
					derr.Name = "NotRead" // nothing was refused by the server: an open transaction goes on
				}
				return dexResult{}, derr
			}
			if !req.Preview && op.done != "" {
				op.preview = op.done
			}
			ops = append(ops, op)
			out.Statements = append(out.Statements, op.preview)
		}
		if req.Preview {
			return dexResult{}, nil
		}
		sc := read
		if tx && !m.inTx {
			if err := m.sess.StartTransaction(); err != nil {
				return dexResult{}, dexMongoError(err, run)
			}
			sc = mongo.NewSessionContext(run, m.sess)
		}
		for i, op := range ops {
			// Before the write and not after it: what was written has to be counted as written.
			derr := dexStageErr(dexMongoDB, "DBX_CANCELED", "it was cancelled")
			if ctx.Err() == nil {
				derr = dexDocApply(sc, coll, op, i+1)
			}
			if derr != nil {
				out.Failed = i + 1
				switch {
				case m.inTx:
					out.AffectedRows = 0
					_ = s.mongoTx(context.WithoutCancel(run), "rollback")
					derr.Hint = strings.TrimSpace(derr.Hint + " The transaction this tab had open was rolled back, with everything done in it.")
				case tx:
					out.AffectedRows = 0
					_ = m.sess.AbortTransaction(context.WithoutCancel(run))
				}
				out.Kept = int(out.AffectedRows)
				return dexResult{}, derr
			}
			out.AffectedRows++
		}
		if m.inTx {
			sets := make([]dexResultSet, len(ops))
			for i, op := range ops {
				sets[i] = dexResultSet{Kind: dexSetRows, Statement: op.preview, AffectedRows: 1}
			}
			return dexResult{Sets: sets}, nil // the session's bar counts what the transaction changed
		}
		if tx {
			if err := m.sess.CommitTransaction(run); err != nil {
				out.AffectedRows = 0
				if ce, ok := err.(mongo.CommandError); ok && ce.HasErrorLabel("UnknownTransactionCommitResult") {
					return dexResult{}, dexStageErr(dexMongoDB, "DBX_TX", "it is not known whether the transaction was committed: "+ce.Message+". Read the documents again before you repeat the changes")
				}
				_ = m.sess.AbortTransaction(context.WithoutCancel(run))
				return dexResult{}, dexMongoError(err, run)
			}
		}
		return dexResult{}, nil
	})
	out.Error, out.DurationMs = res.Error, res.DurationMs
	return out
}

func dexDocApply(ctx context.Context, coll *mongo.Collection, op dexDocOp, n int) *dexError {
	var found int64
	switch op.op {
	case "insert":
		if _, err := coll.InsertOne(ctx, op.doc); err != nil {
			return dexMongoError(err, ctx)
		}
		return nil
	case "delete":
		r, err := coll.DeleteOne(ctx, op.filter)
		if err != nil {
			return dexMongoError(err, ctx)
		}
		found = r.DeletedCount
	default:
		r, err := coll.UpdateOne(ctx, op.filter, op.update)
		if err != nil {
			return dexMongoError(err, ctx)
		}
		found = r.MatchedCount
	}
	if found != 1 {
		return dexStageErr(dexMongoDB, "DBX_ROWS", fmt.Sprintf("change %d found no document: it was deleted meanwhile", n))
	}
	return nil
}

func dexDocumentAt(ctx context.Context, m *dexMongoAdapter, database, coll string, f bson.D) (bson.D, *dexError) {
	var d bson.D
	err := m.client.Database(database).Collection(coll).FindOne(ctx, f).Decode(&d)
	if err == mongo.ErrNoDocuments {
		return nil, dexStageErr(dexMongoDB, "DBX_ROWS", "the document is gone: it was deleted meanwhile")
	}
	if err != nil {
		return nil, dexMongoError(err, ctx)
	}
	return d, nil
}

// dexDocumentIn reads a document as the transaction that the tab has open sees it.
func (a *App) dexDocumentIn(ctx context.Context, s *dexSession, database, coll string, f bson.D) (d bson.D, derr *dexError) {
	res := a.dexSessionHold(ctx, s, dexQueryRequest{Command: "the document to edit"}, func(run context.Context, _ dexQueryRequest) (dexResult, error) {
		m, ok := s.ad.(*dexMongoAdapter)
		if !ok {
			return dexResult{}, dexStageErr(dexMongoDB, "DBX_ENGINE", "this is offered for MongoDB")
		}
		if m.inTx {
			run = mongo.NewSessionContext(run, m.sess)
		}
		if d, derr = dexDocumentAt(run, m, database, coll, f); derr != nil {
			if strings.HasPrefix(derr.Code, "DBX_") {
				derr.Name = "NotRead" // the server refused nothing: the transaction goes on
			}
			return dexResult{}, derr
		}
		return dexResult{}, nil
	})
	return d, res.Error
}

// handleDexDocument gives one document as text to edit.
func (a *App) handleDexDocument(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ConnectionID string          `json:"connectionId"`
		SessionID    string          `json:"sessionId"`
		RunAs        string          `json:"runAs"`
		Database     string          `json:"database"`
		Collection   string          `json:"collection"`
		ID           json.RawMessage `json:"id"`
	}
	if err := decode(r, &req); err != nil || req.Collection == "" {
		writeErr(w, http.StatusBadRequest, "a collection and an _id are required")
		return
	}
	a.dexWithConn(w, dexWithRunAs(r, req.RunAs), req.ConnectionID, 30, func(ctx context.Context, ad dexAdapter, t dexTarget) {
		m, ok := ad.(*dexMongoAdapter)
		if !ok {
			writeErr(w, http.StatusBadRequest, "this is offered for MongoDB")
			return
		}
		f, derr := dexDocIDOf(dexStageChange{Identity: map[string]json.RawMessage{"_id": req.ID}})
		if derr != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": derr})
			return
		}
		var d bson.D
		if s, err := dexSessionGet(req.SessionID); err == nil && s.Target.Conn.ID == t.Conn.ID && s.info().Tx.State == "open" {
			d, derr = a.dexDocumentIn(ctx, s, req.Database, req.Collection, f)
		} else {
			d, derr = dexDocumentAt(ctx, m, req.Database, req.Collection, f)
		}
		if derr != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": derr})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"text": dexDocPretty(d), "readAt": time.Now().UTC()})
	})
}
