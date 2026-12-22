package main

// Database Explorer — transactions on a tab's MongoDB session: Begin, Commit and Roll back, and a
// write tried in one. mongosh writes them as calls on a session object; here they are buttons,
// since the tab is the session.
//
// MongoDB ends a transaction at the first operation in it that fails, and by itself after
// transactionLifetimeLimitSeconds (60 by default). Both are shown as a transaction that failed:
// there is nothing left to commit.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

// POST /api/dbexplorer/sessions/{ses}/tx
func (a *App) handleDexMongoTx(w http.ResponseWriter, r *http.Request) {
	s, ok := a.dexSessionFor(w, r)
	if !ok {
		return
	}
	var in struct {
		Action string `json:"action"` // begin | commit | rollback
	}
	if err := decode(r, &in); err != nil || in.Action != "begin" && in.Action != "commit" && in.Action != "rollback" {
		writeErr(w, http.StatusBadRequest, "action is begin, commit or rollback")
		return
	}
	if s.Engine != dexMongoDB {
		writeErr(w, http.StatusBadRequest, "on this engine a transaction is begun and ended with a statement")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	res := a.dexSessionHold(ctx, s, dexQueryRequest{Command: in.Action}, func(run context.Context, _ dexQueryRequest) (dexResult, error) {
		return dexResult{Engine: dexMongoDB}, dexErrOrNil(s.mongoTx(run, in.Action))
	})
	info := s.info()
	out := map[string]any{"session": info, "sessionEnded": info.Closed != ""}
	if res.Error != nil {
		out["error"] = res.Error
	}
	writeJSON(w, http.StatusOK, out)
}

// dexErrOrNil keeps a nil *dexError from becoming an error that is not nil.
func dexErrOrNil(e *dexError) error {
	if e == nil {
		return nil
	}
	return e
}

// dexMongoHello is what a server says it is.
type dexMongoHello struct {
	SetName   string `bson:"setName"`
	Msg       string `bson:"msg"` // isdbgrid: mongos
	Primary   bool   `bson:"isWritablePrimary"`
	Secondary bool   `bson:"secondary"`
}

func dexMongoSays(ctx context.Context, client *mongo.Client) (h dexMongoHello, err error) {
	err = client.Database("admin").RunCommand(ctx, bson.D{{Key: "hello", Value: 1}}).Decode(&h)
	return h, err
}

// mongoTx begins or ends the session's transaction. The caller holds the session.
func (s *dexSession) mongoTx(ctx context.Context, action string) *dexError {
	ad, ok := s.ad.(*dexMongoAdapter)
	if !ok || ad.sess == nil {
		return dexErrf(dexMongoDB, "this tab holds no MongoDB session")
	}
	if action == "begin" {
		if ad.inTx {
			return dexErrf(dexMongoDB, "a transaction is already open in this tab")
		}
		h, err := dexMongoSays(ctx, ad.client)
		if err != nil {
			return dexMongoError(err, ctx)
		}
		switch {
		case h.Msg != "isdbgrid" && h.SetName == "":
			return dexErrf(dexMongoDB, "MongoDB has transactions on a replica set or through mongos. This is a standalone server.")
		case h.Msg != "isdbgrid" && !h.Primary:
			return dexErrf(dexMongoDB, "a transaction runs on the primary, and this member is not it")
		}
		if err := ad.sess.StartTransaction(); err != nil {
			return dexMongoError(err, ctx)
		}
		// The server knows of it with its first operation; its clock starts then. The page is told
		// the earlier of the two.
		limit := 60
		var p struct {
			N any `bson:"transactionLifetimeLimitSeconds"`
		}
		if h.Msg != "isdbgrid" && ad.client.Database("admin").RunCommand(ctx, bson.D{{Key: "getParameter", Value: 1}, {Key: "transactionLifetimeLimitSeconds", Value: 1}}).Decode(&p) == nil {
			if n, ok := dexMongoNumber(p.N); ok && n > 0 {
				limit = int(n)
			}
		}
		ad.inTx = true
		s.mu.Lock()
		s.txLimit = limit
		s.mu.Unlock()
		return nil
	}
	if !ad.inTx {
		return dexErrf(dexMongoDB, "no transaction is open in this tab")
	}
	var err error
	if action == "commit" {
		s.mu.Lock()
		failed := s.tx.State == "failed"
		s.mu.Unlock()
		if failed {
			return dexErrf(dexMongoDB, "the server has ended this transaction already: roll it back")
		}
		err = ad.sess.CommitTransaction(ctx)
	} else {
		err = ad.sess.AbortTransaction(ctx)
	}
	ad.inTx = false // whatever the answer: a commit that failed leaves nothing to commit again
	s.mu.Lock()
	s.txEnd = action
	if err != nil {
		s.txEnd = "rollback"
	}
	s.mu.Unlock()
	if err != nil {
		return dexMongoError(err, ctx)
	}
	return nil
}

// dexMongoTxAfter is the transaction and what it changed, after one submission.
func dexMongoTxAfter(tx dexTxState, inTx bool, limit int, changes []dexSessChange, res *dexResult, now time.Time) (dexTxState, []dexSessChange) {
	if !inTx {
		var keep []dexSessChange
		for _, c := range changes {
			if c.Kind != "doc" {
				keep = append(keep, c)
			}
		}
		return dexTxState{State: "none"}, keep
	}
	if tx.State == "none" {
		tx = dexTxState{State: "open", Since: now, LimitS: limit}
	}
	tx.Statements += len(res.Sets)
	for _, set := range res.Sets {
		if set.AffectedRows <= 0 {
			continue
		}
		coll := dexMongoCollOf(set.Statement)
		if coll == "" {
			continue
		}
		ch := dexSessChange{Kind: "doc", Name: coll, Count: set.AffectedRows, Setup: set.Statement}
		for i, c := range changes {
			if c.Kind == "doc" && c.Name == coll {
				ch.Count += c.Count
				changes = append(changes[:i:i], changes[i+1:]...)
				break
			}
		}
		changes = append(changes, ch)
	}
	if res.Error != nil && res.Error.Name != "NotRead" && res.Error.Code != "DBX_MEASURE" && res.Error.Code != "DBX_BUSY" {
		tx.State = "failed"
	}
	return tx, changes
}

// dexMongoCollOf is the collection one shell statement writes to.
func dexMongoCollOf(stmt string) string {
	stmts, err := dexShParse(stmt)
	if err != nil || len(stmts) != 1 {
		return ""
	}
	op, serr := dexShCommand(stmts[0], dexMaxLimit)
	if serr != nil || !op.Writes || len(op.Cmd) == 0 {
		return ""
	}
	name, _ := op.Cmd[0].Value.(string)
	return name
}

// ---------------------------------------------------------------- rows a write would touch

// dexMongoTouch reads a write's plan. MongoDB's plan has no row estimate, so it says how the
// documents are found and not how many there are.
func dexMongoTouch(plan []byte, op dexShOp) dexTouch {
	coll, _ := op.Cmd[0].Value.(string)
	t := dexTouch{Table: coll}
	var doc any
	if json.Unmarshal(plan, &doc) != nil {
		return t
	}
	stage, index := map[string]bool{}, ""
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if s, ok := x["stage"].(string); ok {
				stage[s] = true
			}
			if s, ok := x["indexName"].(string); ok && index == "" {
				index = s
			}
			for k, y := range x {
				if k != "rejectedPlans" {
					walk(y)
				}
			}
		case []any:
			for _, y := range x {
				walk(y)
			}
		}
	}
	walk(doc)
	how := ""
	byID := stage["IDHACK"] || stage["EXPRESS_IXSCAN"] && index == "_id_" || stage["EXPRESS_CLUSTERED_IXSCAN"] || stage["EXPRESS_UPDATE"] && index == "" && !stage["COLLSCAN"]
	switch {
	case byID:
		t.Known, how = true, "finds one document by its _id"
	case stage["COLLSCAN"]:
		t.Known, t.Whole, how = true, true, "reads all of "+coll+" to find what it changes"
	case index != "":
		t.Known, how = true, "finds its documents by index "+index
	case stage["EOF"]:
		t.Known, how = true, "finds nothing: the collection is not there"
	}
	if t.Known && !byID && !dexMongoMany(op.Cmd) {
		how += ", and changes one at most"
	}
	t.Text = how
	return t
}

// dexMongoMany: an update or a delete of every document that matches, not of the first.
func dexMongoMany(cmd bson.D) bool {
	switch cmd[0].Key {
	case "update":
		l, _ := dexShGet(cmd, "updates").(bson.A)
		for _, x := range l {
			if d, ok := x.(bson.D); ok && dexShTrue(dexShGet(d, "multi")) {
				return true
			}
		}
	case "delete":
		l, _ := dexShGet(cmd, "deletes").(bson.A)
		for _, x := range l {
			if d, ok := x.(bson.D); ok {
				if n, _ := dexMongoNumber(dexShGet(d, "limit")); n == 0 {
					return true
				}
			}
		}
	}
	return false
}

func (c *dexMConn) mongoTouch(ctx context.Context) dexTouch {
	op, db, derr := c.mongoOne()
	if derr != nil || !op.Writes || op.Cmd[0].Key == "aggregate" {
		return dexTouch{}
	}
	m, ok := c.ad.(*dexMongoAdapter)
	if !ok {
		return dexTouch{}
	}
	set, derr := m.explainCommand(ctx, db, op.Cmd, "queryPlanner")
	if derr != nil {
		return dexTouch{}
	}
	return dexMongoTouch(set.Payload, op)
}

// ---------------------------------------------------------------- try it

// dexMongoFinds is the find that reads the documents a write is about to change, nil for an insert.
func dexMongoFinds(cmd bson.D) bson.D {
	first := func(key string) bson.D {
		l, _ := dexShGet(cmd, key).(bson.A)
		if len(l) == 0 {
			return nil
		}
		d, _ := l[0].(bson.D)
		return d
	}
	var filter, from any
	switch cmd[0].Key {
	case "update":
		d := first("updates")
		filter, from = dexShGet(d, "q"), d
	case "delete":
		d := first("deletes")
		filter, from = dexShGet(d, "q"), d
	case "findAndModify":
		filter, from = dexShGet(cmd, "query"), cmd
	default:
		return nil
	}
	if filter == nil {
		filter = bson.D{}
	}
	limit := int64(1)
	if dexMongoMany(cmd) {
		limit = dexTrySample
	}
	out := bson.D{{Key: "find", Value: cmd[0].Value}, {Key: "filter", Value: filter}, {Key: "limit", Value: limit}}
	d, _ := from.(bson.D)
	for _, k := range []string{"sort", "collation", "hint"} {
		if v := dexShGet(d, k); v != nil {
			out = append(out, bson.E{Key: k, Value: v})
		}
	}
	return out
}

func dexMongoDocs(ctx context.Context, db *mongo.Database, cmd bson.D) ([]bson.D, error) {
	cur, err := db.RunCommandCursor(ctx, cmd)
	if err != nil {
		return nil, err
	}
	var out []bson.D
	err = cur.All(ctx, &out)
	return out, err
}

func (c *dexMConn) mongoTry(ctx context.Context) (map[string]any, []dexResultSet, *dexError) {
	m, ok := c.ad.(*dexMongoAdapter)
	if !ok || c.s == nil || m.sess == nil {
		return nil, nil, dexErrf(dexMongoDB, "this needs a tab that holds its own session, so the transaction can stay open")
	}
	if derr := c.refuseRO(); derr != nil {
		return nil, nil, derr
	}
	op, dbName, derr := c.mongoStmt()
	if derr != nil {
		return nil, nil, derr
	}
	kind := ""
	if len(op.Cmd) > 0 {
		kind = op.Cmd[0].Key
	}
	if kind != "insert" && kind != "update" && kind != "delete" && kind != "findAndModify" {
		return nil, nil, dexErrf(dexMongoDB, "Try it is for a statement that inserts, updates or deletes documents")
	}
	if m.inTx {
		return nil, nil, dexErrf(dexMongoDB, "a transaction is already open in this tab: commit or roll it back first")
	}
	if derr := c.s.mongoTx(ctx, "begin"); derr != nil {
		return nil, nil, derr
	}
	sctx := mongo.NewSessionContext(ctx, m.sess)
	db := m.client.Database(dbName)
	coll, _ := op.Cmd[0].Value.(string)
	fail := func(err error) (map[string]any, []dexResultSet, *dexError) {
		e := dexMongoError(err, ctx)
		_ = c.s.mongoTx(context.WithoutCancel(ctx), "rollback")
		return map[string]any{"rolledBack": true}, nil, e
	}
	var before, after []bson.D
	var ids bson.A
	var err error
	if find := dexMongoFinds(op.Cmd); find != nil {
		c.queries = append(c.queries, "db.runCommand("+dexMongoExt(find)+")")
		if before, err = dexMongoDocs(sctx, db, find); err != nil {
			return fail(err)
		}
		for _, d := range before {
			ids = append(ids, dexShGet(d, "_id"))
		}
	} else {
		docs, _ := dexShGet(op.Cmd, "documents").(bson.A)
		for _, x := range docs {
			if d, ok := x.(bson.D); ok && len(ids) < dexTrySample {
				ids = append(ids, dexShGet(d, "_id"))
			}
		}
	}
	start := time.Now()
	set, derr := m.shellRun(sctx, dbName, op)
	if derr != nil {
		_ = c.s.mongoTx(context.WithoutCancel(ctx), "rollback")
		return map[string]any{"rolledBack": true}, nil, derr
	}
	stmt := dexStatementOf(c.req.dexQueryRequest)
	set.Statement = stmt
	if kind == "findAndModify" && set.AffectedRows == 0 {
		set.AffectedRows = int64(len(before)) // its reply is the document, not a count
	}
	out := dexTried{Statement: stmt, Affected: set.AffectedRows, DurationMs: float64(time.Since(start).Microseconds()) / 1000, Table: coll, KeyColumns: []string{"_id"}}
	if len(ids) > 0 {
		again := bson.D{{Key: "find", Value: coll}, {Key: "filter", Value: bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: ids}}}}}}
		c.queries = append(c.queries, "db.runCommand("+dexMongoExt(again)+")")
		if after, err = dexMongoDocs(sctx, db, again); err != nil {
			return fail(err)
		}
		if out.Columns, out.Rows, derr = dexMongoTried(before, after); derr != nil {
			return fail(derr)
		}
	} else {
		out.NoSample = "No document matched, so there is none to show."
		if set.AffectedRows > 0 {
			out.NoSample = firstNonEmpty(set.Message, "The document it made is not known by its _id here.")
		}
	}
	c.a.dexRecordHistory(c.t, c.req.dexQueryRequest, dexResult{Engine: dexMongoDB, Sets: []dexResultSet{set}, DurationMs: out.DurationMs}, stmt)
	return map[string]any{"tried": out}, []dexResultSet{set}, nil
}

// dexMongoTried puts the documents before and after side by side, by _id, over one list of fields.
func dexMongoTried(before, after []bson.D) (cols []string, rows []dexTryRow, derr *dexError) {
	set, derr := dexMongoDocsSet(append(append([]bson.D{}, before...), after...), len(before)+len(after))
	if derr != nil {
		return nil, nil, derr
	}
	key := -1
	for i, c := range set.Columns {
		cols = append(cols, c.Name)
		if c.Name == "_id" {
			key = i
		}
	}
	if key < 0 {
		return cols, nil, nil
	}
	id := func(r []any) string { return fmt.Sprint(r[key]) }
	at := map[string]int{}
	for i, r := range set.Rows {
		if i < len(before) {
			at[id(r)] = len(rows)
			rows = append(rows, dexTryRow{Key: []any{r[key]}, Before: r})
		} else if k, ok := at[id(r)]; ok {
			rows[k].After = r
		} else {
			rows = append(rows, dexTryRow{Key: []any{r[key]}, After: r})
		}
	}
	return cols, rows, nil
}

// ---------------------------------------------------------------- what it holds

// dexMongoHolding is what an open transaction holds, as far as currentOp says: the collections it
// has a lock in, and the operations that run into its documents. The documents themselves are not
// locked one by one in a way MongoDB counts.
func dexMongoHolding(ops []bson.M, lsid string, changes []dexSessChange) map[string]any {
	out := map[string]any{}
	n := int64(0)
	mine := map[string]bool{}
	for _, c := range changes {
		if c.Kind == "doc" {
			n += c.Count
			mine[c.Name] = true
		}
	}
	out["rowsChanged"], out["collections"] = n, len(mine)
	waiting := int64(0)
	for _, op := range ops {
		if mongoLSID(op) == lsid {
			continue
		}
		ns, _ := op["ns"].(string)
		_, coll, _ := strings.Cut(ns, ".")
		if c, _ := dexMongoNumber(op["writeConflicts"]); mine[coll] && (c > 0 || op["waitingForLock"] == true) {
			waiting++
		}
	}
	out["waiting"] = waiting
	return out
}
