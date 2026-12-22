package main

// Database Explorer — what is behind a plan, one click away: the statement as the server rewrote
// it, MySQL's optimizer trace, PostgreSQL's plan with every expression, MongoDB's plan cache. And a
// plan with a hint beside the one without.
//
// Nothing here runs the statement, except a hint's two plans when they are asked to be measured.

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

func dexPlansRoutes() []apiRoute {
	return []apiRoute{
		{Method: "POST", Path: "/api/dbexplorer/plan/behind", Group: gExplorer, Handler: m((*App).handleDexPlanBehind), ReadOnly: true,
			Summary: "What is behind a statement's plan: MySQL and MariaDB, the statement as the server rewrote it and the optimizer trace; PostgreSQL, the plan with every expression written out; MongoDB, the plan cache entry of its shape. The statement is not run."},
		{Method: "POST", Path: "/api/dbexplorer/plan/hint", Group: gExplorer, Handler: m((*App).handleDexPlanHint), ReadOnly: true,
			Summary: "A read's or a write's plan without and with a hint: {\"hint\": {\"kind\": \"index\", \"noindex\", \"settings\" or \"text\", \"table\", \"index\", \"text\"}}. Without a kind it answers with what can be chosen. Estimates, or both measured with \"measured\" for a statement that only reads."},
	}
}

func (a *App) handleDexPlanBehind(w http.ResponseWriter, r *http.Request) {
	a.dexMeasureOn(w, r, 0, func(ctx context.Context, c *dexMConn) (map[string]any, []dexResultSet, *dexError) {
		e := c.t.Conn.Engine
		if e == dexMongoDB {
			out, derr := c.planCache(ctx)
			return out, nil, derr
		}
		st, derr := c.single()
		if derr != nil {
			return nil, nil, derr
		}
		out := map[string]any{}
		if e == dexPostgres {
			if dexPGTxStatus(dexPinned(c.ad)) == 'E' {
				return nil, nil, dexErrf(e, "the session's transaction has failed: roll it back first")
			}
			set, derr := c.run(ctx, "EXPLAIN (VERBOSE, COSTS) "+st.Text, 5000, false)
			if derr != nil {
				return nil, nil, derr
			}
			c.queries = append(c.queries, "EXPLAIN (VERBOSE, COSTS) "+st.Text)
			var lines []string
			for _, r := range set.Rows {
				lines = append(lines, dexStr(r[0]))
			}
			out["verbose"] = strings.Join(lines, "\n")
			out["rewrittenNote"] = "PostgreSQL does not write a rewritten statement back as SQL. This plan is of what it made of it: views and rules are opened, and Output and the conditions show each expression as it will be worked out."
			return out, nil, nil
		}
		maria := c.myVersion(ctx).Maria
		if derr := c.rewritten(ctx, st.Text, maria, out); derr != nil {
			return nil, nil, derr
		}
		c.trace(ctx, st.Text, out)
		return out, nil, nil
	})
}

// rewritten asks for a plan and then for the note the server leaves with it: the statement after
// constants were folded, views merged and subqueries turned into joins.
func (c *dexMConn) rewritten(ctx context.Context, stmt string, maria bool, out map[string]any) *dexError {
	q := "EXPLAIN FORMAT=TRADITIONAL " + stmt
	if maria { // MariaDB leaves the note for EXTENDED only
		q = "EXPLAIN EXTENDED " + stmt
	}
	if _, derr := c.q(ctx, q); derr != nil {
		return derr
	}
	set, derr := c.q(ctx, "SHOW WARNINGS")
	if derr != nil {
		return derr
	}
	if s := dexRewrittenOf(set); s != "" {
		out["rewritten"] = s
	} else {
		out["rewrittenNote"] = "The server gave no rewritten form of this statement. It does so for a SELECT, and from MySQL 8.0 for most writes."
	}
	return nil
}

// dexRewrittenOf is the text of note 1003 in SHOW WARNINGS: Level, Code, Message.
func dexRewrittenOf(set dexResultSet) string {
	var out []string
	for _, r := range set.Rows {
		if len(r) >= 3 && dexStr(r[1]) == "1003" {
			out = append(out, dexLongText(r[2]))
		}
	}
	return strings.Join(out, "\n")
}

// ---------------------------------------------------------------- MongoDB

// mongoAd is the call's MongoDB adapter with the session's context.
func (c *dexMConn) mongoAd(ctx context.Context) (*dexMongoAdapter, context.Context, *dexError) {
	m, ok := c.ad.(*dexMongoAdapter)
	if !ok {
		return nil, ctx, dexErrf(c.t.Conn.Engine, "this is for MongoDB")
	}
	if c.inTx() {
		return nil, ctx, dexErrf(dexMongoDB, "MongoDB takes no explain inside a transaction: commit it or roll it back first")
	}
	if m.sess != nil {
		ctx = mongo.NewSessionContext(ctx, m.sess)
	}
	return m, ctx, nil
}

// mongoOne is the call's one MongoDB statement as a command that has a plan.
func (c *dexMConn) mongoOne() (dexShOp, string, *dexError) {
	op, db, derr := c.mongoStmt()
	if derr == nil && (len(op.Cmd) == 0 || !dexShExplainable[op.Cmd[0].Key]) {
		derr = dexErrf(dexMongoDB, "this has no plan to explain")
	}
	return op, db, derr
}

// mongoStmt is the call's one MongoDB statement, and the database it runs in.
func (c *dexMConn) mongoStmt() (op dexShOp, db string, derr *dexError) {
	text := dexStatementOf(c.req.dexQueryRequest)
	stmts, err := dexShParse(text)
	if err != nil {
		return op, "", dexShError(text, err.(*dexShErr))
	}
	db = strings.TrimSpace(c.req.Database)
	var ops []dexShOp
	for _, st := range stmts {
		o, serr := dexShCommand(st, c.req.Limit)
		if serr != nil {
			return op, "", dexShError(text, serr)
		}
		if o.Shows == dexShUse {
			db = o.DB
			continue
		}
		ops = append(ops, o)
	}
	switch {
	case len(ops) == 0:
		return op, "", dexErrf(dexMongoDB, "write a statement first")
	case len(ops) > 1:
		return op, "", dexErrf(dexMongoDB, "this takes one statement: select it in the editor")
	}
	if ops[0].DB != "" {
		db = ops[0].DB
	}
	if db == "" {
		return op, "", dexErrf(dexMongoDB, "a database is required: pick one above")
	}
	return ops[0], db, nil
}

// dexPlanKeys collects the plan cache keys and the namespace an explain reply names: one for a
// find, one per shard or per $cursor stage for the others.
func dexPlanKeys(v any, keys map[string]bool, ns *string) {
	switch x := v.(type) {
	case map[string]any:
		if k, ok := x["planCacheKey"].(string); ok {
			keys[k] = true
		}
		if s, ok := x["namespace"].(string); ok && *ns == "" {
			*ns = s
		}
		for _, k := range x {
			dexPlanKeys(k, keys, ns)
		}
	case []any:
		for _, k := range x {
			dexPlanKeys(k, keys, ns)
		}
	}
}

func (c *dexMConn) planCache(ctx context.Context) (map[string]any, *dexError) {
	op, db, derr := c.mongoOne()
	if derr != nil {
		return nil, derr
	}
	m, sctx, derr := c.mongoAd(ctx)
	if derr != nil {
		return nil, derr
	}
	set, derr := m.explainCommand(sctx, db, op.Cmd, "queryPlanner")
	if derr != nil {
		return nil, derr
	}
	var doc any
	_ = json.Unmarshal(set.Payload, &doc)
	keys, ns := map[string]bool{}, ""
	dexPlanKeys(doc, keys, &ns)
	out := map[string]any{"cache": []json.RawMessage{}}
	list := []string{}
	for k := range keys {
		list = append(list, k)
	}
	sort.Strings(list)
	out["cacheKeys"] = list
	if len(list) == 0 {
		out["cacheNote"] = "The plan names no plan cache key, so there is no entry to look for. A lookup by _id, for one, is not planned at all."
		return out, nil
	}
	ndb, coll, ok := strings.Cut(ns, ".")
	if !ok {
		s, _ := op.Cmd[0].Value.(string)
		ndb, coll = db, s
	}
	pipe := bson.A{bson.D{{Key: "$planCacheStats", Value: bson.D{}}}, bson.D{{Key: "$match", Value: bson.D{{Key: "planCacheKey", Value: bson.D{{Key: "$in", Value: list}}}}}}}
	c.queries = append(c.queries, "db.getSiblingDB("+string(dexJSONString(ndb))+").getCollection("+string(dexJSONString(coll))+").aggregate("+dexMongoExt(pipe)+")")
	cur, err := m.client.Database(ndb).Collection(coll).Aggregate(sctx, pipe)
	if err != nil {
		out["cacheNote"] = "The plan cache could not be read: " + dexMongoError(err, ctx).Message
		return out, nil
	}
	defer cur.Close(sctx)
	docs := []json.RawMessage{}
	for cur.Next(sctx) && len(docs) < 20 {
		raw, err := bson.MarshalExtJSON(cur.Current, false, false)
		if err == nil {
			docs = append(docs, raw)
		}
	}
	out["cache"] = docs
	if len(docs) == 0 {
		out["cacheNote"] = "This server has no entry for this shape. MongoDB caches a plan only where it had several to choose from, after the statement ran, and forgets it when an index changes or the server restarts."
	} else {
		out["cacheNote"] = "The cache is this server's own: other members have theirs."
	}
	return out, nil
}

// ---------------------------------------------------------------- with and without a hint

type dexHint struct {
	Kind   string `json:"kind"` // index | noindex | settings | text
	Schema string `json:"schema"`
	Table  string `json:"table"`
	Index  string `json:"index"`
	Text   string `json:"text"`
}

// dexHinted is a statement with a hint in it, or the settings that stand for one.
type dexHinted struct {
	Stmt string   // the statement to plan
	Set  []string // run before it; undone after
	Lead string   // PostgreSQL's pg_hint_plan: a comment in front of the EXPLAIN
	Show string   // what the page shows as "with the hint"
}

var (
	dexReSwitch = regexp.MustCompile(`(?i)^\s*\w+\s*=\s*(?:on|off|default)\s*(?:,\s*\w+\s*=\s*(?:on|off|default)\s*)*$`)
	dexRePGSet  = regexp.MustCompile(`(?i)^(enable_\w+|\w+_cost|work_mem|hash_mem_multiplier|effective_cache_size|\w+_collapse_limit|geqo|jit|cursor_tuple_fraction|max_parallel_workers_per_gather)\s*(?:=|\bto\b)\s*'?([\w.]+)'?$`)
)

// dexHintComment puts text in the statement's /*+ */ comment, after its first word. A statement
// that has one already keeps it: the server reads only the first.
func dexHintComment(engine, stmt, text string) (string, *dexError) {
	if strings.Contains(text, "*/") || strings.TrimSpace(text) == "" {
		return "", dexErrf(engine, "write what goes between /*+ and */")
	}
	for _, x := range dexWords(dexBlank(engine, stmt)) {
		if x.Depth != 0 || !(x.Up == "SELECT" || x.Up == "REPLACE" || dexIsDML(x.Up)) {
			continue
		}
		rest := stmt[x.End:]
		if lead := strings.TrimLeft(rest, " \t\r\n"); strings.HasPrefix(lead, "/*+") {
			return stmt[:x.End] + " /*+ " + strings.TrimSpace(text) + " " + strings.TrimLeft(lead[3:], " "), nil
		}
		return stmt[:x.End] + " /*+ " + strings.TrimSpace(text) + " */" + rest, nil
	}
	return "", dexErrf(engine, "a hint goes into a SELECT, INSERT, UPDATE or DELETE")
}

// dexHintInline writes an index hint after the table it is for, the form MariaDB and older MySQL
// servers take.
func dexHintInline(stmt string, t dexTableRef, clause string) (string, *dexError) {
	bl := dexBlank(dexMySQL, stmt)
	w := dexWords(bl)
	if len(w) > 0 && w[0].Up == "DELETE" {
		return "", dexErrf(dexMySQL, "this server takes no index hint in a DELETE")
	}
	id := func(s string) string { return "(?:`" + regexp.QuoteMeta(s) + "`|" + regexp.QuoteMeta(s) + `\b)` }
	re := `(?is)(?:\bFROM\b|\bJOIN\b|\bUPDATE\b|,)[\s(]*(?:` + dexIdentRe + `\s*\.\s*)?` + id(t.Name)
	if t.Alias != "" {
		re += `\s+(?:AS\s+)?` + id(t.Alias)
	}
	loc := regexp.MustCompile(re).FindStringIndex(bl)
	if loc == nil {
		return "", dexErrf(dexMySQL, "%s was not found in the statement as a table", t.Name)
	}
	return stmt[:loc[1]] + " " + clause + stmt[loc[1]:], nil
}

// dexHintSQL works out the statement with the hint. pgHints says pg_hint_plan is there.
func dexHintSQL(engine string, v dexMyVersion, stmt string, h dexHint, t dexTableRef, pgHints bool) (dexHinted, *dexError) {
	out := dexHinted{Stmt: stmt}
	name := t.Alias
	if name == "" {
		name = t.Name
	}
	var derr *dexError
	if engine == dexPostgres {
		if h.Kind == "settings" {
			for _, s := range strings.FieldsFunc(h.Text, func(r rune) bool { return r == ',' || r == ';' || r == '\n' }) {
				if strings.TrimSpace(s) == "" {
					continue
				}
				m := dexRePGSet.FindStringSubmatch(strings.TrimSpace(s))
				if m == nil {
					return out, dexErrf(engine, "%q is not a planner setting written as name = value, such as enable_seqscan = off", strings.TrimSpace(s))
				}
				out.Set = append(out.Set, "SET LOCAL "+strings.ToLower(m[1])+" = '"+m[2]+"'")
			}
			if len(out.Set) == 0 {
				return out, dexErrf(engine, "write a planner setting, such as enable_seqscan = off")
			}
			out.Show = strings.Join(out.Set, ";\n") + ";\n" + stmt
			return out, nil
		}
		if !pgHints {
			return out, dexErrf(engine, "PostgreSQL has no hints of its own, and the pg_hint_plan extension is not loaded here. A planner setting such as enable_seqscan = off does the same for a comparison.")
		}
		text := h.Text
		switch h.Kind {
		case "index":
			text = "IndexScan(" + name + " " + h.Index + ")"
		case "noindex":
			text = "SeqScan(" + name + ")"
		}
		if strings.Contains(text, "*/") || strings.TrimSpace(text) == "" {
			return out, dexErrf(engine, "write what goes between /*+ and */")
		}
		out.Lead = "/*+ " + strings.TrimSpace(text) + " */ "
		out.Show = out.Lead + stmt
		return out, nil
	}
	switch h.Kind {
	case "settings":
		if !dexReSwitch.MatchString(h.Text) {
			return out, dexErrf(engine, "write optimizer switches as name=on or name=off, such as index_merge=off")
		}
		out.Set = []string{"SET SESSION optimizer_switch = '" + strings.Join(strings.Fields(h.Text), "") + "'"}
		out.Show = out.Set[0] + ";\n" + stmt
		return out, nil
	case "text":
		if v.Maria && !v.atLeast(12, 0, 0) {
			return out, dexErrf(engine, "MariaDB reads optimizer hints in a comment from version 12.0. An index hint or an optimizer switch works here.")
		}
		if !v.Maria && !v.atLeast(5, 7, 0) {
			return out, dexErrf(engine, "MySQL reads optimizer hints in a comment from version 5.7")
		}
		out.Stmt, derr = dexHintComment(engine, stmt, h.Text)
	default:
		if h.Index == "" {
			return out, dexErrf(engine, "name an index")
		}
		ix := dexQuoteIdent(engine, h.Index)
		if !v.Maria && v.atLeast(8, 0, 20) {
			word := map[string]string{"index": "INDEX", "noindex": "NO_INDEX"}[h.Kind]
			out.Stmt, derr = dexHintComment(engine, stmt, word+"("+dexQuoteIdent(engine, name)+" "+ix+")")
		} else {
			word := map[string]string{"index": "FORCE INDEX", "noindex": "IGNORE INDEX"}[h.Kind]
			out.Stmt, derr = dexHintInline(stmt, t, word+" ("+ix+")")
		}
	}
	out.Show = out.Stmt
	return out, derr
}

// dexHintMongo puts a hint into a command: an index by its name, or {$natural: 1}, which reads the
// collection without one.
func dexHintMongo(cmd bson.D, h dexHint) (bson.D, *dexError) {
	var v any = h.Index
	if h.Kind == "noindex" {
		v = bson.D{{Key: "$natural", Value: 1}}
	} else if h.Index == "" {
		return nil, dexErrf(dexMongoDB, "name an index")
	}
	out := append(bson.D{}, cmd...)
	switch cmd[0].Key {
	case "update", "delete":
		key := cmd[0].Key + "s"
		list, _ := dexShGet(cmd, key).(bson.A)
		var with bson.A
		for _, x := range list {
			if d, ok := x.(bson.D); ok {
				x = dexShSet(append(bson.D{}, d...), "hint", v)
			}
			with = append(with, x)
		}
		return dexShSet(out, key, with), nil
	}
	return dexShSet(out, "hint", v), nil
}

type dexHintTable struct {
	Schema  string   `json:"schema,omitempty"`
	Table   string   `json:"table"`
	Alias   string   `json:"alias,omitempty"`
	Indexes []string `json:"indexes"`
}

func (c *dexMConn) hintMongo(ctx context.Context) (map[string]any, *dexError) {
	op, db, derr := c.mongoOne()
	if derr != nil {
		return nil, derr
	}
	coll, _ := op.Cmd[0].Value.(string)
	if c.req.Hint.Kind == "" {
		t := dexHintTable{Schema: db, Table: coll, Indexes: []string{}}
		if d, err := c.catalog(ctx).DescribeObject(ctx, db, dexObjectRef{Database: db, Name: coll, Kind: dexKindCollection}); err == nil {
			for _, ix := range d.Indexes {
				t.Indexes = append(t.Indexes, ix.Name)
			}
		}
		return map[string]any{"tables": []dexHintTable{t}, "kinds": []string{"index", "noindex"}}, nil
	}
	if c.req.Hint.Kind != "index" && c.req.Hint.Kind != "noindex" {
		return nil, dexErrf(dexMongoDB, "a MongoDB hint names an index, or none")
	}
	m, sctx, derr := c.mongoAd(ctx)
	if derr != nil {
		return nil, derr
	}
	with, derr := dexHintMongo(op.Cmd, c.req.Hint)
	if derr != nil {
		return nil, derr
	}
	verbosity := "queryPlanner"
	if c.req.Measured {
		if op.Cmd[0].Key == "aggregate" && op.Writes {
			return nil, dexErrf(dexMongoDB, dexMongoOutPlan)
		}
		verbosity = "executionStats"
	}
	before, derr := m.explainCommand(sctx, db, op.Cmd, verbosity)
	if derr != nil {
		return nil, derr
	}
	after, derr := m.explainCommand(sctx, db, with, verbosity)
	if derr != nil {
		return nil, derr
	}
	return map[string]any{"before": planCell(before), "after": planCell(after), "measured": c.req.Measured,
		"hinted": "hint: " + dexMongoExt(dexShGet(append(bson.D{}, dexHintOnly(with)...), "hint"))}, nil
}

// dexHintOnly finds the hint wherever dexHintMongo put it.
func dexHintOnly(cmd bson.D) bson.D {
	if h := dexShGet(cmd, "hint"); h != nil {
		return bson.D{{Key: "hint", Value: h}}
	}
	for _, k := range []string{"updates", "deletes"} {
		if l, _ := dexShGet(cmd, k).(bson.A); len(l) > 0 {
			d, _ := l[0].(bson.D)
			return bson.D{{Key: "hint", Value: dexShGet(d, "hint")}}
		}
	}
	return nil
}

func (a *App) handleDexPlanHint(w http.ResponseWriter, r *http.Request) {
	a.dexMeasureOn(w, r, 0, func(ctx context.Context, c *dexMConn) (map[string]any, []dexResultSet, *dexError) {
		e, h := c.t.Conn.Engine, c.req.Hint
		if e == dexMongoDB {
			out, derr := c.hintMongo(ctx)
			return out, nil, derr
		}
		st, derr := c.single()
		if derr != nil {
			return nil, nil, derr
		}
		if e == dexPostgres && dexPGTxStatus(dexPinned(c.ad)) == 'E' {
			return nil, nil, dexErrf(e, "the session's transaction has failed: roll it back first")
		}
		if !dexIsDML(st.Verb) && st.Verb != "SELECT" && st.Verb != "WITH" {
			return nil, nil, dexErrf(e, "a hint goes into a SELECT, INSERT, UPDATE or DELETE")
		}
		pgHints := false
		if e == dexPostgres {
			r := c.one(ctx, "SELECT current_setting('pg_hint_plan.enable_hint', true)")
			pgHints = r != nil && dexStr(r[0]) != ""
		}
		refs := c.tables(ctx, st.Text)
		if h.Kind == "" {
			tables := []dexHintTable{}
			for _, t := range refs {
				d, err := c.describe(ctx, t)
				if err != nil || len(d.Columns) == 0 {
					continue
				}
				x := dexHintTable{Schema: t.Schema, Table: t.Name, Alias: t.Alias, Indexes: []string{}}
				for _, ix := range d.Indexes {
					x.Indexes = append(x.Indexes, ix.Name)
				}
				tables = append(tables, x)
			}
			out := map[string]any{"tables": tables, "kinds": []string{"index", "noindex", "settings", "text"}}
			if e == dexPostgres && !pgHints {
				out["kinds"] = []string{"settings"}
				out["note"] = "PostgreSQL has no hints of its own. A planner setting, in force for this one plan, does the same for a comparison."
			}
			return out, nil, nil
		}
		t := dexTableRef{Schema: h.Schema, Name: h.Table}
		for _, x := range refs {
			if strings.EqualFold(x.Name, h.Table) && (h.Schema == "" || strings.EqualFold(x.Schema, h.Schema)) {
				t = x
				break
			}
		}
		v := dexMyVersion{}
		if e == dexMySQL {
			v = c.myVersion(ctx)
		}
		measured := c.req.Measured
		stand := ""
		if measured && dexWrites(e, c.req.dexQueryRequest) {
			if st, stand = c.standIn(ctx, st); stand == "" {
				return nil, nil, dexErrf(e, "measuring runs the statement twice, and this one writes: compare the estimates")
			}
		}
		with, derr := dexHintSQL(e, v, st.Text, h, t, pgHints)
		if derr != nil {
			return nil, nil, derr
		}
		before, b, derr := c.plan(ctx, st, measured)
		if derr != nil {
			return nil, nil, derr
		}
		after, af, derr := c.hintedPlan(ctx, with, measured)
		if derr != nil {
			return nil, nil, derr
		}
		out := map[string]any{"before": planCell(before), "after": planCell(after), "beforeMs": b, "afterMs": af, "measured": measured, "hinted": with.Show, "standIn": stand}
		if e == dexMySQL { // a hint the server could not use is a warning, not an error
			if set, derr := c.q(ctx, "SHOW WARNINGS"); derr == nil {
				for _, r := range set.Rows {
					if len(r) >= 3 && dexStr(r[1]) != "1003" {
						out["warning"] = dexLongText(r[2])
					}
				}
			}
		}
		return out, nil, nil
	})
}

// hintedPlan plans the statement with the hint's settings in force, and puts them back.
func (c *dexMConn) hintedPlan(ctx context.Context, h dexHinted, measured bool) (set dexResultSet, ms float64, derr *dexError) {
	st := dexStmt{Text: h.Stmt, Verb: dexVerbOf(h.Stmt)}
	if c.t.Conn.Engine == dexPostgres {
		explain := dexPGExplainStmt(h.Stmt)
		if measured {
			if explain, derr = c.measuredSQL(ctx, st); derr != nil {
				return set, 0, derr
			}
		}
		if len(h.Set) == 0 {
			return c.planSet(ctx, h.Lead+explain)
		}
		back, _, derr := c.undo(ctx) // SET LOCAL is undone with it
		if derr != nil {
			return set, 0, derr
		}
		for _, s := range h.Set {
			if _, derr = c.q(ctx, s); derr != nil {
				break
			}
		}
		if derr == nil {
			set, ms, derr = c.planSet(ctx, explain)
		}
		if berr := back(context.WithoutCancel(ctx)); berr != nil && derr == nil {
			derr = berr
		}
		return set, ms, derr
	}
	if len(h.Set) > 0 {
		was := c.one(ctx, "SELECT @@SESSION.optimizer_switch")
		if was == nil {
			return set, 0, dexErrf(dexMySQL, "the session's optimizer switches could not be read, so they are not changed")
		}
		defer c.q(context.WithoutCancel(ctx), "SET SESSION optimizer_switch = "+dexQuoteLiteral(dexMySQL, dexStr(was[0])))
		for _, s := range h.Set {
			if _, derr := c.q(ctx, s); derr != nil {
				return set, 0, derr
			}
		}
	}
	return c.plan(ctx, st, measured)
}

// ---------------------------------------------------------------- one-table writes on MySQL

const dexMongoOutPlan = "MongoDB measures no plan for a pipeline that writes with $out or $merge"

// dexRowsSelect is the SELECT that finds the rows a one-table UPDATE or DELETE would change.
func dexRowsSelect(w dexWrite) string {
	s := "SELECT * FROM " + w.Ref
	if w.Where != "" {
		s += " WHERE " + w.Where
	}
	if w.Tail != "" {
		s += " " + w.Tail
	}
	return s
}

// standIn is the statement to measure in place of a write MySQL has no measured plan for: it runs
// an UPDATE or DELETE of one table outside the part of the server that counts rows and time. ""
// where nothing can stand in, and on servers that measure the write itself.
func (c *dexMConn) standIn(ctx context.Context, st dexStmt) (dexStmt, string) {
	if c.t.Conn.Engine != dexMySQL || st.Verb != "UPDATE" && st.Verb != "DELETE" || c.myVersion(ctx).Maria {
		return st, ""
	}
	w, known := dexReadWrite(dexMySQL, st.Text)
	if !known || !w.Single {
		return st, ""
	}
	s := dexRowsSelect(w)
	return dexStmt{Text: s, Verb: "SELECT"}, s
}

// dexMongoMeasured takes the plan of a statement as it ran. MongoDB's explain does not apply an
// update or a delete it measures; only $out and $merge have no measured plan.
func (c *dexMConn) mongoMeasured(ctx context.Context) (map[string]any, *dexError) {
	op, db, derr := c.mongoOne()
	if derr != nil {
		return nil, derr
	}
	if op.Cmd[0].Key == "aggregate" && op.Writes {
		return nil, dexErrf(dexMongoDB, dexMongoOutPlan)
	}
	m, sctx, derr := c.mongoAd(ctx)
	if derr != nil {
		return nil, derr
	}
	set, derr := m.explainCommand(sctx, db, op.Cmd, "executionStats")
	if derr != nil {
		return nil, derr
	}
	set.Statement = dexStatementOf(c.req.dexQueryRequest)
	set.Message = "Measured: MongoDB ran the operation for these numbers."
	if op.Writes {
		set.Message = "Measured: MongoDB found the documents this would change, and changed none of them."
	}
	res := dexResult{Engine: dexMongoDB, Sets: []dexResultSet{set}, Limit: c.req.Limit}
	var v any
	var st dexMongoStats
	if json.Unmarshal(set.Payload, &v) == nil && dexMongoSum(v, &st) {
		res.DurationMs = float64(st.Ms)
		dexPutCost(&res, dexMongoCost(st, st.Returned, false, 0))
	}
	return map[string]any{"result": res}, nil
}

// dexMongoExplainText is the part of shell text that has a plan, for measuring what ran, and
// whether it writes. "" when none of it has.
func dexMongoExplainText(text string) (out string, writes bool) {
	stmts, err := dexShParse(text)
	if err != nil {
		return "", false
	}
	var keep []string
	plans := 0
	for _, st := range stmts {
		op, serr := dexShCommand(st, dexMaxLimit)
		switch {
		case serr != nil || op.Explain != "":
		case op.Shows == dexShUse:
			keep = append(keep, st.Text)
		case len(op.Cmd) > 0 && dexShExplainable[op.Cmd[0].Key] && !(op.Cmd[0].Key == "aggregate" && op.Writes):
			keep, plans, writes = append(keep, st.Text), plans+1, writes || op.Writes
		}
	}
	if plans == 0 {
		return "", false
	}
	return strings.Join(keep, "\n"), writes
}

func dexMongoCost(st dexMongoStats, returned int64, more bool, changed int64) *dexCost {
	return &dexCost{Headline: dexCostHeadline(st.Docs, "document", returned, more, changed), Groups: []dexCostGroup{{Title: "Examined", Items: []dexCostItem{
		{Label: "documents", Value: st.Docs, Name: "totalDocsExamined", Hot: st.Docs > 1000 && st.Docs > 100*dexMax(1, cmp.Or(st.Returned, changed))},
		{Label: "index keys", Value: st.Keys, Name: "totalKeysExamined"},
		{Label: "returned by the plan", Value: st.Returned, Name: "nReturned"},
		{Label: "time", Value: st.Ms * 1000, Unit: "us", Name: "executionTimeMillis"},
	}}}}
}

// ---------------------------------------------------------------- the cost in a measured plan

// dexPlanCost adds up what a measured JSON plan says it read: PostgreSQL's buffers, temporary
// files and write-ahead log, MariaDB's rows and pages. nil where the plan has none of it.
func dexPlanCost(engine, plan string) *dexCost {
	if engine == dexPostgres {
		return dexPlanCostPG(plan)
	}
	return dexPlanCostMaria(plan)
}

func dexPlanCostPG(plan string) *dexCost {
	var p []map[string]any
	if json.Unmarshal([]byte(plan), &p) != nil || len(p) == 0 {
		return nil
	}
	root, _ := p[0]["Plan"].(map[string]any)
	if root == nil || root["Actual Rows"] == nil {
		return nil
	}
	n := func(m map[string]any, k string) float64 { f, _ := m[k].(float64); return f }
	var read float64
	var walk func(m map[string]any)
	walk = func(m map[string]any) {
		if m["Relation Name"] != nil && m["Node Type"] != "ModifyTable" {
			read += (n(m, "Actual Rows") + n(m, "Rows Removed by Filter") + n(m, "Rows Removed by Index Recheck")) * dexMaxF(1, n(m, "Actual Loops"))
		}
		kids, _ := m["Plans"].([]any)
		for _, k := range kids {
			if k, ok := k.(map[string]any); ok {
				walk(k)
			}
		}
	}
	walk(root)
	i := func(k string) int64 { return int64(n(root, k)) } // a node's figures include those under it
	changed, returned := int64(0), int64(n(root, "Actual Rows"))
	if root["Node Type"] == "ModifyTable" {
		if kids, _ := root["Plans"].([]any); len(kids) > 0 {
			k, _ := kids[0].(map[string]any)
			changed = int64(n(k, "Actual Rows") * dexMaxF(1, n(k, "Actual Loops")))
		}
	}
	c := &dexCost{Headline: dexCostHeadline(int64(read), "row", returned, false, changed)}
	c.Groups = []dexCostGroup{{Title: "Pages", Items: []dexCostItem{
		{Label: "found in memory", Value: i("Shared Hit Blocks"), Unit: "pages", Name: "Shared Hit Blocks"},
		{Label: "read from outside shared buffers", Value: i("Shared Read Blocks"), Unit: "pages", Name: "Shared Read Blocks"},
		{Label: "dirtied", Value: i("Shared Dirtied Blocks"), Unit: "pages", Name: "Shared Dirtied Blocks"},
		{Label: "temporary, read", Value: i("Temp Read Blocks"), Unit: "pages", Name: "Temp Read Blocks", Hot: i("Temp Read Blocks") > 0},
		{Label: "temporary, written", Value: i("Temp Written Blocks"), Unit: "pages", Name: "Temp Written Blocks", Hot: i("Temp Written Blocks") > 0},
	}}}
	if root["WAL Records"] != nil {
		c.Groups = append(c.Groups, dexCostGroup{Title: "Write-ahead log", Items: []dexCostItem{
			{Label: "written", Value: i("WAL Bytes"), Unit: "bytes", Name: "WAL Bytes"},
			{Label: "records", Value: i("WAL Records"), Name: "WAL Records"},
			{Label: "whole pages in it", Value: i("WAL FPI"), Unit: "pages", Name: "WAL FPI"},
		}})
	}
	return c
}

func dexPlanCostMaria(plan string) *dexCost {
	var p map[string]any
	if json.Unmarshal([]byte(plan), &p) != nil {
		return nil
	}
	n := func(m map[string]any, k string) float64 { f, _ := m[k].(float64); return f }
	var rows, pages, disk float64
	seen, engine := false, false
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case []any:
			for _, k := range x {
				walk(k)
			}
		case map[string]any:
			if name, ok := x["table_name"].(string); ok && x["r_loops"] != nil && !strings.HasPrefix(name, "<") {
				seen = true
				rows += n(x, "r_rows") * n(x, "r_loops")
				if s, ok := x["r_engine_stats"].(map[string]any); ok {
					engine = true
					pages, disk = pages+n(s, "pages_accessed"), disk+n(s, "pages_read_count")
				}
			}
			for _, k := range x {
				walk(k)
			}
		}
	}
	walk(p)
	if !seen {
		return nil
	}
	c := &dexCost{Headline: "Read " + dexPlural(int64(rows), "row", "rows") + " from tables."}
	c.Groups = []dexCostGroup{{Title: "Rows read", Items: []dexCostItem{{Label: "from tables", Value: int64(rows), Name: "r_rows × r_loops"}}}}
	if engine {
		c.Groups = append(c.Groups, dexCostGroup{Title: "Pages", Items: []dexCostItem{
			{Label: "asked of the buffer pool", Value: int64(pages), Unit: "pages", Name: "pages_accessed"},
			{Label: "read from disk", Value: int64(disk), Unit: "pages", Name: "pages_read_count"}}})
	}
	return c
}

func dexMaxF(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}
