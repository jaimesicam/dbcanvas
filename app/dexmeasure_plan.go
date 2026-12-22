package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Plans that ran, and what a write would touch.

// dexMyVersion is a server's version as numbers. MariaDB's 10.x and 11.x are not MySQL's.
type dexMyVersion struct {
	Maria               bool
	Major, Minor, Patch int
}

func dexMyVersionOf(s string) dexMyVersion {
	v := dexMyVersion{Maria: strings.Contains(strings.ToLower(s), "mariadb")}
	if v.Maria {
		s = strings.TrimPrefix(s, "5.5.5-")
	}
	fmt.Sscanf(s, "%d.%d.%d", &v.Major, &v.Minor, &v.Patch)
	return v
}

func (v dexMyVersion) atLeast(a, b, c int) bool {
	return v.Major*1_000_000+v.Minor*1000+v.Patch >= a*1_000_000+b*1000+c
}

func (c *dexMConn) myVersion(ctx context.Context) dexMyVersion {
	if r := c.one(ctx, "SELECT VERSION()"); r != nil {
		return dexMyVersionOf(dexStr(r[0]))
	}
	return dexMyVersion{}
}

// single is the one statement a plan, a try or an index is about.
func (c *dexMConn) single() (dexStmt, *dexError) {
	e := c.t.Conn.Engine
	if e != dexMySQL && e != dexPostgres {
		return dexStmt{}, dexErrf(e, "this is for MySQL, MariaDB and PostgreSQL")
	}
	st := dexSplitSQL(c.req.SQL)
	switch {
	case len(st) == 0:
		return dexStmt{}, dexErrf(e, "write a statement first")
	case len(st) > 1:
		return dexStmt{}, dexErrf(e, "this takes one statement: select it in the editor")
	}
	return st[0], nil
}

func dexIsDML(verb string) bool {
	switch verb {
	case "INSERT", "UPDATE", "DELETE", "REPLACE", "MERGE":
		return true
	}
	return false
}

// ---------------------------------------------------------------- rows a write would touch

// dexTouch is how many rows a write would touch, as its plan expects.
type dexTouch struct {
	Text  string `json:"text"`
	Rows  int64  `json:"rows"`
	Known bool   `json:"known"`
	Whole bool   `json:"whole,omitempty"` // every row of the table is read or changed
	Table string `json:"table,omitempty"`
}

func dexTouchText(verb, table, index string, primary, whole, where bool, rows int64) string {
	about := "about " + dexPlural(rows, "row", "rows")
	switch {
	case verb == "INSERT" || verb == "REPLACE":
		return "adds " + about + " to " + table
	case !where:
		return about + ": the whole of " + table
	case whole:
		return "reads all of " + table + ", " + about + ", to find the rows it changes"
	case primary:
		return "matches " + about + " by the primary key"
	case index != "":
		return "matches " + about + " by index " + index
	}
	return "matches " + about
}

// dexTouchMySQL reads a tabular EXPLAIN, the one form that is the same from 5.7 to 9 and MariaDB.
func dexTouchMySQL(set dexResultSet, w dexWrite) dexTouch {
	at := map[string]int{}
	for i, c := range set.Columns {
		at[strings.ToLower(c.Name)] = i
	}
	get := func(r []any, k string) string {
		if i, ok := at[k]; ok && i < len(r) {
			return dexStr(r[i])
		}
		return ""
	}
	t := dexTouch{Table: w.Name}
	rows, first := 1.0, true
	index, whole := "", false
	for _, r := range set.Rows {
		sel := strings.ToUpper(get(r, "select_type"))
		if sel == "INSERT" || sel == "REPLACE" {
			continue
		}
		if first {
			index = get(r, "key")
			whole = get(r, "type") == "ALL" || get(r, "type") == "index"
		}
		n, ok := dexInt(get(r, "rows"))
		if !ok {
			if first {
				t.Known, t.Text = true, "matches no row"
				if w.Verb == "INSERT" || w.Verb == "REPLACE" {
					t.Text = "adds no row"
				}
				return t
			}
			continue
		}
		f := 100.0
		if p := get(r, "filtered"); p != "" {
			fmt.Sscanf(p, "%g", &f)
		}
		if whole && (w.Verb == "UPDATE" || w.Verb == "DELETE") {
			f = 100 // the rows read, which the text says
		}
		rows *= float64(n) * f / 100
		first = false
		if w.Single && w.Verb != "INSERT" && w.Verb != "REPLACE" {
			break // what follows is a subquery
		}
	}
	if first {
		return t
	}
	t.Known, t.Whole, t.Rows = true, whole && !w.Select, int64(math.Ceil(rows))
	t.Text = dexTouchText(w.Verb, w.Name, index, index == "PRIMARY", whole, w.Where != "" || !w.Single, t.Rows)
	return t
}

type dexPGPlanNode struct {
	Type    string          `json:"Node Type"`
	Table   string          `json:"Relation Name"`
	Index   string          `json:"Index Name"`
	Rows    float64         `json:"Plan Rows"`
	Filter  string          `json:"Filter"`
	Removed float64         `json:"Rows Removed by Filter"`
	Plans   []dexPGPlanNode `json:"Plans"`
}

func dexTouchPG(plan string, w dexWrite) dexTouch {
	t := dexTouch{Table: w.Name}
	var p []struct{ Plan dexPGPlanNode }
	if json.Unmarshal([]byte(plan), &p) != nil || len(p) == 0 {
		return t
	}
	n := p[0].Plan
	if n.Type == "ModifyTable" && len(n.Plans) > 0 {
		n = n.Plans[0]
	}
	rows := n.Rows
	// The node that reads the target: under a Bitmap Heap Scan the index is one step further.
	var index string
	scan := false
	var walk func(x dexPGPlanNode)
	walk = func(x dexPGPlanNode) {
		if index == "" {
			index = x.Index
		}
		scan = scan || x.Type == "Seq Scan" && x.Table == w.Name
		for _, k := range x.Plans {
			walk(k)
		}
	}
	walk(n)
	t.Known, t.Rows = true, int64(math.Ceil(rows))
	ins := w.Verb == "INSERT"
	where := w.Where != "" || !w.Single
	t.Whole = !ins && scan
	if !ins && scan && where {
		t.Text = fmt.Sprintf("matches about %s, found by reading all of %s", dexPlural(t.Rows, "row", "rows"), w.Name)
		return t
	}
	t.Text = dexTouchText(w.Verb, w.Name, index, strings.HasSuffix(index, "_pkey"), false, where, t.Rows)
	return t
}

func dexTouchOf(ctx context.Context, ad dexAdapter, engine, database string, st dexStmt) (dexTouch, *dexError) {
	w, ok := dexReadWrite(engine, st.Text)
	if !ok || (w.Verb == "INSERT" || w.Verb == "REPLACE") && !w.Select {
		return dexTouch{}, nil
	}
	q := "EXPLAIN FORMAT=TRADITIONAL " + st.Text
	if engine == dexPostgres {
		q = "EXPLAIN (FORMAT JSON) " + st.Text
	}
	res, err := ad.Query(ctx, dexQueryRequest{SQL: q, Database: database, Limit: 500, Tag: dexMeasureTag})
	if err != nil {
		return dexTouch{}, dexAsDexError(engine, err)
	}
	if res.Error != nil {
		return dexTouch{}, res.Error
	}
	if len(res.Sets) == 0 || len(res.Sets[0].Rows) == 0 {
		return dexTouch{}, nil
	}
	if engine == dexPostgres {
		return dexTouchPG(dexStr(res.Sets[0].Rows[0][0]), w), nil
	}
	return dexTouchMySQL(res.Sets[0], w), nil
}

// handleDexTouch answers while a statement is being written, so it never uses the session's own
// connection: that one may be busy, and in PostgreSQL a failed EXPLAIN would end its transaction.
func (a *App) handleDexTouch(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var req dexMeasureRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	answer := func(ctx context.Context, ad dexAdapter, t dexTarget) {
		st := dexSplitSQL(req.SQL)
		if len(st) != 1 || t.Conn.Engine != dexMySQL && t.Conn.Engine != dexPostgres {
			writeJSON(w, http.StatusOK, dexTouch{})
			return
		}
		touch, derr := dexTouchOf(ctx, ad, t.Conn.Engine, req.Database, st[0])
		if derr != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": derr})
			return
		}
		writeJSON(w, http.StatusOK, touch)
	}
	if req.SessionID != "" {
		if s, err := dexSessionGet(req.SessionID); err == nil {
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			defer cancel()
			if side, err := a.dexSessionSide(ctx, s); err == nil {
				answer(ctx, side, s.Target)
				return
			}
		}
	}
	a.dexWithConn(w, r, req.ConnectionID, 10, answer)
}

// ---------------------------------------------------------------- the measured plan

// undo opens something the coming write can be rolled back to: a transaction, or a savepoint when
// the session already has one.
func (c *dexMConn) undo(ctx context.Context) (back func(context.Context) *dexError, nested bool, derr *dexError) {
	begin, end := "BEGIN", []string{"ROLLBACK"}
	if c.inTx() {
		nested = true
		begin, end = "SAVEPOINT dbcanvas_measure", []string{"ROLLBACK TO SAVEPOINT dbcanvas_measure", "RELEASE SAVEPOINT dbcanvas_measure"}
	}
	if _, derr = c.q(ctx, begin); derr != nil {
		return nil, nested, derr
	}
	return func(ctx context.Context) *dexError {
		for _, s := range end {
			if _, err := c.q(ctx, s); err != nil {
				return err
			}
		}
		return nil
	}, nested, nil
}

// canUndo refuses a write whose table does not take part in transactions (MyISAM, MEMORY, a
// MariaDB Aria table): a rollback would leave it changed.
func (c *dexMConn) canUndo(ctx context.Context, w dexWrite, known bool) *dexError {
	if c.t.Conn.Engine != dexMySQL {
		return nil
	}
	if !known {
		return dexErrf(dexMySQL, "which table this writes to could not be read from the statement, so it is not certain that it can be rolled back")
	}
	schema := "DATABASE()"
	if w.Schema != "" {
		schema = dexQuoteLiteral(dexMySQL, w.Schema)
	}
	r := c.one(ctx, "SELECT t.ENGINE, e.TRANSACTIONS, t.TABLE_TYPE FROM information_schema.TABLES t LEFT JOIN information_schema.ENGINES e ON e.ENGINE = t.ENGINE"+
		" WHERE t.TABLE_SCHEMA = "+schema+" AND t.TABLE_NAME = "+dexQuoteLiteral(dexMySQL, w.Name))
	if r == nil {
		return dexErrf(dexMySQL, "%s was not found among the tables of this database, so it is not certain that a write to it can be rolled back", w.Name)
	}
	if strings.EqualFold(dexStr(r[2]), "VIEW") {
		return dexErrf(dexMySQL, "%s is a view, so it is not certain that a write through it can be rolled back", w.Name)
	}
	if !strings.EqualFold(dexStr(r[1]), "YES") {
		return dexErrf(dexMySQL, "%s is a %s table, which has no transactions: a write to it cannot be rolled back", w.Name, dexStr(r[0]))
	}
	return nil
}

// measuredSQL is the statement that runs st and returns its plan with what happened.
func (c *dexMConn) measuredSQL(ctx context.Context, st dexStmt) (string, *dexError) {
	if c.t.Conn.Engine == dexPostgres {
		opts := "ANALYZE, BUFFERS, VERBOSE, FORMAT JSON"
		if dexIsDML(st.Verb) {
			opts = "ANALYZE, BUFFERS, WAL, VERBOSE, FORMAT JSON"
		}
		return "EXPLAIN (" + opts + ") " + st.Text, nil
	}
	v := c.myVersion(ctx)
	switch {
	case v.Maria:
		return "ANALYZE FORMAT=JSON " + st.Text, nil
	case !v.atLeast(8, 0, 18):
		return "", dexErrf(dexMySQL, "a measured plan needs MySQL 8.0.18 or later. Run and measure gives the rows read here.")
	case v.atLeast(8, 0, 21):
		return "EXPLAIN ANALYZE FORMAT=TREE " + st.Text, nil // explain_format may be JSON on this server
	}
	return "EXPLAIN ANALYZE " + st.Text, nil
}

const dexNotIterator = "MySQL measures no plan for an UPDATE or DELETE of one table. Try it runs the statement in a transaction instead."

// planSet runs a plan statement and shapes it like the Explorer's own explain result.
func (c *dexMConn) planSet(ctx context.Context, explain string) (dexResultSet, float64, *dexError) {
	start := time.Now()
	set, derr := c.run(ctx, explain, 5000, false)
	ms := float64(time.Since(start).Microseconds()) / 1000
	if derr != nil {
		return set, ms, derr
	}
	if len(set.Rows) == 1 && len(set.Columns) == 1 {
		s := strings.TrimSpace(dexStr(set.Rows[0][0]))
		if strings.Contains(s, "<not executable by iterator executor>") {
			return set, ms, dexErrf(dexMySQL, dexNotIterator)
		}
		if strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[") {
			set = dexJSONSet(json.RawMessage(s))
		}
	}
	set.Kind, set.Statement = dexSetExplain, explain
	return set, ms, nil
}

func (a *App) handleDexPlanMeasure(w http.ResponseWriter, r *http.Request) {
	a.dexMeasureOn(w, r, 0, func(ctx context.Context, c *dexMConn) (map[string]any, []dexResultSet, *dexError) {
		e := c.t.Conn.Engine
		if e == dexMongoDB {
			if dexWrites(e, c.req.dexQueryRequest) {
				return nil, nil, dexErrf(e, "this operation writes, and MongoDB cannot take that back after measuring it")
			}
			q := c.req.dexQueryRequest
			q.Explain, q.Verbosity = true, "executionStats"
			res, err := c.ad.Query(ctx, q)
			if err != nil {
				return nil, nil, dexAsDexError(e, err)
			}
			for i := range res.Sets {
				res.Sets[i].Message = "Measured: MongoDB ran the operation for these numbers."
			}
			return map[string]any{"result": res}, nil, res.Error
		}
		st, derr := c.single()
		if derr != nil {
			return nil, nil, derr
		}
		write := dexWrites(e, c.req.dexQueryRequest)
		if write && !dexIsDML(st.Verb) || st.Verb == "EXPLAIN" || st.Verb == "SHOW" || st.Verb == "DESCRIBE" || st.Verb == "DESC" {
			return nil, nil, dexErrf(e, "there is no measured plan for this kind of statement")
		}
		explain, derr := c.measuredSQL(ctx, st)
		if derr != nil {
			return nil, nil, derr
		}
		set, ms := dexResultSet{}, 0.0
		message := "Measured: the statement ran for these numbers."
		if write {
			if derr := c.refuseRO(); derr != nil {
				return nil, nil, derr
			}
			w, known := dexReadWrite(e, st.Text)
			if e == dexMySQL && !c.myVersion(ctx).Maria && known && w.Single && (w.Verb == "UPDATE" || w.Verb == "DELETE") {
				return nil, nil, dexErrf(e, dexNotIterator)
			}
			if derr := c.canUndo(ctx, w, known); derr != nil {
				return nil, nil, derr
			}
			if !c.req.Confirm {
				ask := "This runs the statement for real in a transaction, then rolls it back. The rows it changes stay locked until then, and rolling back can take as long as the change did."
				if t, err := dexTouchOf(ctx, c.catalog(ctx), e, c.req.Database, st); err == nil && t.Known {
					ask = "By its plan it " + strings.TrimPrefix(dexTouchVerb(t.Text), "it ") + ". " + ask
				}
				return map[string]any{"ask": ask + " Sequences and AUTO_INCREMENT values it takes are not given back."}, nil, nil
			}
			back, nested, derr := c.undo(ctx)
			if derr != nil {
				return nil, nil, derr
			}
			set, ms, derr = c.planSet(ctx, explain)
			if berr := back(context.WithoutCancel(ctx)); berr != nil && derr == nil {
				derr = berr
			}
			if derr != nil {
				return nil, nil, derr
			}
			message = "Measured: the statement ran in a transaction that was rolled back."
			if nested {
				message = "Measured: the statement ran and was rolled back to where your transaction was. Its locks stay until your transaction ends."
			}
		} else if set, ms, derr = c.planSet(ctx, explain); derr != nil {
			return nil, nil, derr
		}
		set.Message = message
		res := dexResult{Engine: e, Sets: []dexResultSet{set}, DurationMs: ms, Limit: c.req.Limit}
		c.a.dexRecordHistory(c.t, c.req.dexQueryRequest, res, explain)
		return map[string]any{"result": res}, nil, nil
	})
}

// dexTouchVerb makes the touch text follow "it": "about 5 rows: the whole of t" has no verb.
func dexTouchVerb(text string) string {
	if strings.HasPrefix(text, "about ") {
		return "changes " + text
	}
	return text
}

// ---------------------------------------------------------------- what the optimizer knew

type dexKnewIndex struct {
	Name     string   `json:"name"`
	Columns  []string `json:"columns"`
	Distinct []int64  `json:"distinct,omitempty"` // of the first column, of the first two, ...
	Unique   bool     `json:"unique,omitempty"`
}

type dexKnewColumn struct {
	Name     string  `json:"name"`
	Distinct float64 `json:"distinct"` // PostgreSQL: negative is a share of the rows
	NullPct  float64 `json:"nullPct"`
	Hist     bool    `json:"histogram"`
}

type dexKnewTable struct {
	Schema   string          `json:"schema,omitempty"`
	Table    string          `json:"table"`
	Rows     int64           `json:"rows"`
	Known    bool            `json:"known"`
	Gathered string          `json:"gathered,omitempty"`
	Changed  int64           `json:"changed,omitempty"` // rows changed since, where the server counts them
	Indexes  []dexKnewIndex  `json:"indexes,omitempty"`
	Columns  []dexKnewColumn `json:"columns,omitempty"`
	Note     string          `json:"note,omitempty"`
}

// tables resolves the statement's tables to where the server finds them.
func (c *dexMConn) tables(ctx context.Context, stmt string) []dexTableRef {
	e := c.t.Conn.Engine
	refs := dexTablesOf(e, stmt)
	def := ""
	if e == dexMySQL {
		if r := c.one(ctx, "SELECT DATABASE()"); r != nil {
			def = dexStr(r[0])
		}
	}
	for i := range refs {
		if refs[i].Schema != "" {
			continue
		}
		refs[i].Schema = def
		if e == dexPostgres {
			r := c.one(ctx, "SELECT n.nspname::text FROM pg_class k JOIN pg_namespace n ON n.oid = k.relnamespace WHERE k.oid = to_regclass("+
				dexQuoteLiteral(dexPostgres, dexQuoteIdent(dexPostgres, refs[i].Name))+")")
			if r != nil {
				refs[i].Schema = dexStr(r[0])
			}
		}
	}
	return refs
}

func dexQualified(engine string, t dexTableRef) string {
	if t.Schema == "" {
		return dexQuoteIdent(engine, t.Name)
	}
	return dexQuoteIdent(engine, t.Schema) + "." + dexQuoteIdent(engine, t.Name)
}

func (c *dexMConn) describe(ctx context.Context, t dexTableRef) (dexObjectDetail, error) {
	db := c.req.Database
	if c.t.Conn.Engine == dexMySQL {
		db = t.Schema
	}
	return c.catalog(ctx).DescribeObject(ctx, db, dexObjectRef{Database: db, Schema: t.Schema, Name: t.Name, Kind: dexKindTable})
}

func (a *App) handleDexPlanKnew(w http.ResponseWriter, r *http.Request) {
	a.dexMeasureOn(w, r, 0, func(ctx context.Context, c *dexMConn) (map[string]any, []dexResultSet, *dexError) {
		e := c.t.Conn.Engine
		st, derr := c.single()
		if derr != nil {
			return nil, nil, derr
		}
		if e == dexPostgres && dexPGTxStatus(dexPinned(c.ad)) == 'E' {
			return nil, nil, dexErrf(e, "the session's transaction has failed: roll it back first")
		}
		refs := c.tables(ctx, st.Text)
		if len(refs) == 0 {
			return nil, nil, dexErrf(e, "no table was found in this statement")
		}
		out := map[string]any{}
		if c.req.Refresh {
			if derr := c.refuseRO(); derr != nil {
				return nil, nil, derr
			}
			if c.inTx() {
				return nil, nil, dexErrf(e, "a transaction is open in this tab: commit or roll it back before gathering statistics")
			}
			for _, t := range refs {
				q := "ANALYZE TABLE "
				if e == dexPostgres {
					q = "ANALYZE "
				}
				set, derr := c.q(ctx, q+dexQualified(e, t))
				if derr != nil {
					return nil, nil, derr
				}
				for _, r := range set.Rows { // MySQL answers in rows, errors included
					if len(r) == 4 && strings.EqualFold(dexStr(r[2]), "error") {
						return nil, nil, dexErrf(e, "%s", dexStr(r[3]))
					}
				}
			}
			out["refreshed"] = true
		}
		used := map[string]bool{}
		for _, m := range regexp.MustCompile(dexIdentRe).FindAllString(dexBlank(e, st.Text), -1) {
			used[strings.ToLower(dexBare(m))] = true
		}
		var tables []dexKnewTable
		for _, t := range refs {
			k := dexKnewTable{Schema: t.Schema, Table: t.Name}
			d, err := c.describe(ctx, t)
			if err != nil || len(d.Columns) == 0 {
				k.Note = "Not a table this account can describe."
				tables = append(tables, k)
				continue
			}
			for _, ix := range d.Indexes {
				k.Indexes = append(k.Indexes, dexKnewIndex{Name: ix.Name, Columns: ix.Columns, Unique: ix.Unique || ix.Primary})
			}
			if e == dexMySQL {
				c.knewMySQL(ctx, t, &k)
			} else {
				c.knewPG(ctx, t, &k, used)
			}
			if !k.Known && d.RowEstimate != nil {
				k.Rows, k.Known = *d.RowEstimate, true
			}
			tables = append(tables, k)
		}
		out["tables"] = tables
		if e == dexMySQL && c.req.Trace {
			c.trace(ctx, st.Text, out)
		}
		return out, nil, nil
	})
}

func (c *dexMConn) knewMySQL(ctx context.Context, t dexTableRef, k *dexKnewTable) {
	where := " WHERE database_name = " + dexQuoteLiteral(dexMySQL, t.Schema) + " AND table_name = " + dexQuoteLiteral(dexMySQL, t.Name)
	r := c.one(ctx, "SELECT n_rows, CAST(last_update AS CHAR) FROM mysql.innodb_table_stats"+where)
	if r == nil {
		k.Note = "No stored InnoDB statistics were found for this table, or this account cannot read them."
		return
	}
	k.Rows, k.Known = dexIntOr(r[0]), true
	k.Gathered = dexStr(r[1])
	set, err := c.q(ctx, "SELECT index_name, stat_name, stat_value FROM mysql.innodb_index_stats"+where+" AND stat_name LIKE 'n\\_diff\\_pfx%' ORDER BY index_name, stat_name")
	if err == nil {
		for _, r := range set.Rows {
			for i := range k.Indexes {
				ix := &k.Indexes[i]
				// A secondary index also has the primary key's columns appended: not asked about.
				if ix.Name == dexStr(r[0]) && len(ix.Distinct) < len(ix.Columns) {
					ix.Distinct = append(ix.Distinct, dexIntOr(r[2]))
				}
			}
		}
	}
	if set, err := c.q(ctx, "SELECT COLUMN_NAME FROM information_schema.COLUMN_STATISTICS WHERE SCHEMA_NAME = "+dexQuoteLiteral(dexMySQL, t.Schema)+" AND TABLE_NAME = "+dexQuoteLiteral(dexMySQL, t.Name)); err == nil {
		for _, r := range set.Rows {
			k.Columns = append(k.Columns, dexKnewColumn{Name: dexStr(r[0]), Hist: true})
		}
	}
}

func (c *dexMConn) knewPG(ctx context.Context, t dexTableRef, k *dexKnewTable, used map[string]bool) {
	lit := dexQuoteLiteral(dexPostgres, dexQualified(dexPostgres, t))
	r := c.one(ctx, "SELECT c.reltuples::bigint, greatest(s.last_analyze, s.last_autoanalyze)::timestamp(0)::text, s.n_mod_since_analyze FROM pg_class c LEFT JOIN pg_stat_all_tables s ON s.relid = c.oid WHERE c.oid = to_regclass("+lit+")")
	if r != nil {
		n := dexIntOr(r[0])
		k.Known, k.Rows, k.Gathered, k.Changed = n >= 0, dexMax(0, n), dexStr(r[1]), dexIntOr(r[2])
	}
	if k.Gathered == "" {
		k.Note = "Statistics were never gathered for this table, so the planner guesses."
	}
	set, err := c.q(ctx, "SELECT attname::text, n_distinct::float8, (null_frac*100)::float8, histogram_bounds IS NOT NULL OR most_common_vals IS NOT NULL FROM pg_stats WHERE schemaname = "+
		dexQuoteLiteral(dexPostgres, t.Schema)+" AND tablename = "+dexQuoteLiteral(dexPostgres, t.Name)+" ORDER BY attname")
	if err != nil {
		return
	}
	for _, r := range set.Rows {
		if name := dexStr(r[0]); used[strings.ToLower(name)] {
			h, _ := dexBool(r[3])
			d, _ := r[1].(float64)
			n, _ := r[2].(float64)
			k.Columns = append(k.Columns, dexKnewColumn{Name: name, Distinct: d, NullPct: n, Hist: h})
		}
	}
}

func dexIntOr(v any) int64 { n, _ := dexInt(v); return n }

// trace is MySQL's record of what the optimizer weighed. The switch is the session's: it is put
// back whatever happens.
func (c *dexMConn) trace(ctx context.Context, stmt string, out map[string]any) {
	if _, err := c.q(ctx, "SET SESSION optimizer_trace = 'enabled=on'"); err != nil {
		out["traceNote"] = "The optimizer trace could not be turned on: " + err.Message
		return
	}
	defer c.q(context.WithoutCancel(ctx), "SET SESSION optimizer_trace = 'enabled=off'")
	if _, err := c.q(ctx, "EXPLAIN "+stmt); err != nil {
		out["traceNote"] = err.Message
		return
	}
	if r := c.one(ctx, "SELECT TRACE, MISSING_BYTES_BEYOND_MAX_MEM_SIZE FROM information_schema.OPTIMIZER_TRACE LIMIT 1"); r != nil {
		out["trace"] = dexStr(r[0])
		if dexIntOr(r[1]) > 0 {
			out["traceNote"] = "Cut short by the server: optimizer_trace_max_mem_size is smaller than the trace."
		}
	}
}
