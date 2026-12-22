package main

// Database Explorer — staged edits, the rows after the first page, and the rows that point at one.
//
// Staged edits are the grid's changes collected in the page and sent together. They are built by
// the same rules as a single edit (dexBuildMutation: a row is named by its key or not at all) and
// applied in one transaction on the tab's own session, or refused: every UPDATE and DELETE has to
// find exactly its one row, and the first that does not takes the others back with it. A
// transaction the tab already has open is not ended: the edits go in behind a savepoint and are
// committed when the person commits.
//
// The rows after the first page are read by dexmore.go.

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

func dexStageRoutes() []apiRoute {
	return []apiRoute{
		{Method: "POST", Path: "/api/dbexplorer/stage", Group: gExplorer, Handler: m((*App).handleDexStage),
			Summary: "Apply several changes to one table, collection or key together on a session: one transaction on MySQL, PostgreSQL and a MongoDB replica set, one by one on a standalone MongoDB, MULTI and EXEC on Valkey. {\"preview\": true} returns the statements without running them. Where some changes were written and others not, left numbers the others."},
		{Method: "POST", Path: "/api/dbexplorer/document", Group: gExplorer, ReadOnly: true, Handler: m((*App).handleDexDocument),
			Summary: "One MongoDB document as text to edit, written as mongosh writes it so that every type shows: {\"connectionId\", \"database\", \"collection\", \"id\"}, the id as Extended JSON, and \"sessionId\" to read it in the transaction that session has open."},
		{Method: "POST", Path: "/api/dbexplorer/references", Group: gExplorer, ReadOnly: true, Handler: dexShown(m((*App).handleDexReferences)),
			Summary: "The foreign keys of other tables that point at a table and, given one row's key values, how many rows hold them."},
		{Method: "POST", Path: "/api/dbexplorer/exports", Group: gExplorer, Handler: m((*App).handleDexExportNew),
			Summary: "Prepare a full export of a SELECT (csv, json or sql) or of a MongoDB find or aggregate (json). The result is read when its file is downloaded."},
		{Method: "GET", Path: "/api/dbexplorer/exports/{xid}", Group: gExplorer, Handler: m((*App).handleDexExportGet),
			Summary: "How far an export is: its state, the rows and bytes written, and the error it ended with."},
		{Method: "GET", Path: "/api/dbexplorer/exports/{xid}/file", Group: gExplorer, Media: mediaDownload, Handler: m((*App).handleDexExportFile),
			Summary: "Run an export and stream its file. An export is read once."},
		{Method: "DELETE", Path: "/api/dbexplorer/exports/{xid}", Group: gExplorer, Handler: m((*App).handleDexExportStop),
			Summary: "Stop an export. The statement is ended on the server."},
	}
}

func dexStageErr(engine, code, msg string) *dexError {
	return &dexError{Engine: engine, Code: code, Message: msg, Display: msg}
}

// dexBytesLiteral writes bytes as the engine reads them in a statement.
func dexBytesLiteral(engine string, b []byte) string {
	switch {
	case engine == dexPostgres:
		return `'\x` + hex.EncodeToString(b) + `'::bytea`
	case len(b) == 0:
		return "''"
	}
	return "0x" + strings.ToUpper(hex.EncodeToString(b))
}

// dexSessionDo runs fn on the session's connection with the rules of dexSessionQuery: one at a
// time, ended on the server when ctx ends, and the connection dropped only when the server does
// not answer that. The result's Sets are what the session is told ran.
func (a *App) dexSessionDo(ctx context.Context, s *dexSession, label string, fn func(ctx context.Context, c *sql.Conn) dexResult) dexResult {
	fail := func(code, msg string) dexResult {
		return dexResult{Engine: s.Engine, Error: dexStageErr(s.Engine, code, msg)}
	}
	if !s.run.TryLock() {
		return fail("DBX_BUSY", "this session is still running a statement: wait for it, or cancel it")
	}
	defer s.run.Unlock()
	c := s.sqlConn()
	s.mu.Lock()
	switch {
	case s.closed != "":
		s.mu.Unlock()
		return fail("DBX_SESSION", "this session has ended: "+s.closed)
	case c == nil:
		s.mu.Unlock()
		return fail("DBX_ENGINE", "this is offered for MySQL and PostgreSQL")
	}
	s.running, s.runSince, s.stmt = true, time.Now(), label
	s.mu.Unlock()
	s.dropMore(ctx)

	run, hard := context.WithCancel(context.WithoutCancel(ctx))
	defer hard()
	done, watch := make(chan struct{}), make(chan struct{})
	lost, cut := false, false
	go func() {
		defer close(watch)
		select {
		case <-done:
			return
		case <-ctx.Done():
		}
		cut = true
		// Several statements may run here, so the one running is ended until fn gives up.
		for i := 0; i < 8; i++ {
			kctx, kc := context.WithTimeout(context.Background(), 10*time.Second)
			_ = a.dexSessionKill(kctx, s)
			kc()
			select {
			case <-done:
				return
			case <-time.After(time.Second):
			}
		}
		lost = true
		hard()
	}()
	start := time.Now()
	res := fn(run, c)
	close(done)
	<-watch
	res.Engine, res.DurationMs = s.Engine, float64(time.Since(start).Microseconds())/1000
	if cut && res.Error != nil {
		res.Error = dexStageErr(s.Engine, "DBX_CANCELED", "it was cancelled")
		if ctx.Err() == context.DeadlineExceeded {
			res.Error = dexStageErr(s.Engine, "DBX_TIMEOUT", "it exceeded its time limit and was ended on the server")
		}
	}
	s.after(run, dexQueryRequest{}, &res)
	if lost || s.dead(run, res.Error) {
		s.end("the connection was lost")
	}
	return res
}

// dexSessionOr is the tab's session, or one opened for this and closed after it.
func (a *App) dexSessionOr(ctx context.Context, id, connID, runAs, database string, allowWrites bool) (*dexSession, func(), error) {
	if id != "" {
		s, err := dexSessionGet(id)
		return s, func() {}, err
	}
	t, err := a.dexResolveAs(ctx, connID, runAs)
	if err != nil {
		return nil, nil, err
	}
	s, err := a.dexSessionOpen(ctx, t, database, allowWrites)
	if err != nil {
		return nil, nil, err
	}
	return s, func() { s.end("it was opened for one statement") }, nil
}

func (s *dexSession) sqlError(err error, ctx context.Context) *dexError {
	if s.Engine == dexPostgres {
		return dexPGError(err, ctx)
	}
	return dexMySQLError(err, ctx)
}

// dexSessionUse puts a MySQL session in a database; a PostgreSQL session is already in its own.
func dexSessionUse(ctx context.Context, s *dexSession, c *sql.Conn, database string) *dexError {
	if s.Engine == dexPostgres {
		if database != "" && database != s.DB {
			return dexStageErr(s.Engine, "DBX_DATABASE", "this session is in database "+s.DB+", not "+database)
		}
		return nil
	}
	if database == "" {
		return nil
	}
	if _, err := c.ExecContext(ctx, "USE "+dexQuoteIdent(dexMySQL, database)); err != nil {
		return dexMySQLError(err, ctx)
	}
	return nil
}

// dexRereadable refuses anything that is not one plain read: it is about to be run again.
func dexRereadable(engine, src string) (string, *dexError) {
	if engine != dexMySQL && engine != dexPostgres {
		return "", dexStageErr(engine, "DBX_ENGINE", "this is offered for MySQL and PostgreSQL")
	}
	st := dexSplitFor(engine, src)
	if len(st) != 1 {
		return "", dexStageErr(engine, "DBX_REREAD", "one statement at a time")
	}
	switch st[0].Verb {
	case "SELECT", "TABLE", "VALUES", "SHOW":
		return st[0].Text, nil
	}
	return "", dexStageErr(engine, "DBX_REREAD", "only a statement that reads can be run again for more rows")
}

// ---------------------------------------------------------------- staged edits

type dexStageRequest struct {
	ConnectionID string           `json:"connectionId"`
	SessionID    string           `json:"sessionId"`
	RunAs        string           `json:"runAs"`
	Database     string           `json:"database"`
	Schema       string           `json:"schema"`
	Object       string           `json:"object"`
	Changes      []dexStageChange `json:"changes"`
	Preview      bool             `json:"preview"`
	AllowWrites  bool             `json:"allowWrites"`
}

type dexStageChange struct {
	Op       string                     `json:"op"` // insert | update | delete; Valkey also ttl and drop
	Values   map[string]json.RawMessage `json:"values,omitempty"`
	Identity map[string]json.RawMessage `json:"identity,omitempty"`
	// MongoDB: Unset names fields to remove. Text is a whole document as mongosh writes it, and Was
	// the one it was edited from (dexdoc.go).
	Unset []string `json:"unset,omitempty"`
	Text  string   `json:"text,omitempty"`
	Was   string   `json:"was,omitempty"` // Valkey: the list element or set member as shown
	// Valkey, as in dexMutateRequest (dexvkstage.go). Key is the object unless given.
	Key     string `json:"key,omitempty"`
	KeyType string `json:"keyType,omitempty"`
	Field   string `json:"field,omitempty"`
	Value   string `json:"value,omitempty"`
	Member  string `json:"member,omitempty"`
	Score   string `json:"score,omitempty"`
	Index   int64  `json:"index,omitempty"`
	TTL     int64  `json:"ttl,omitempty"`
}

type dexStageResult struct {
	Statements []string `json:"statements"`
	Applied    bool     `json:"applied"`
	// Open says the changes went into a transaction the tab had open, and are not committed yet.
	Open         bool    `json:"open,omitempty"`
	AffectedRows int64   `json:"affectedRows"`
	DurationMs   float64 `json:"durationMs"`
	Failed       int     `json:"failed"` // the change that was refused, from 1; 0 for none
	// How says how the changes are applied where it is not one transaction or none; Kept is how many
	// stay although a later one failed.
	How          string       `json:"how,omitempty"`
	Kept         int          `json:"kept,omitempty"`
	Left         []int        `json:"left,omitempty"` // the changes that were not written, from 1, where some were
	Error        *dexError    `json:"error,omitempty"`
	Warnings     []string     `json:"warnings,omitempty"`
	Session      *dexSessInfo `json:"session,omitempty"`
	SessionEnded bool         `json:"sessionEnded,omitempty"`
}

const dexStageMax = 2000

func (a *App) handleDexStage(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var req dexStageRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.SessionID == "" && !req.Preview {
		writeErr(w, http.StatusBadRequest, "changes are applied on a session: open one and name it")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), dexMaxTimeoutS*time.Second)
	defer cancel()
	s, done, err := a.dexSessionOr(ctx, req.SessionID, req.ConnectionID, req.RunAs, req.Database, req.AllowWrites)
	if err != nil {
		writeJSON(w, http.StatusOK, dexStageResult{Error: dexAsDexError("", err)})
		return
	}
	defer done()
	writeJSON(w, http.StatusOK, a.dexStage(ctx, s, req))
}

func (a *App) dexStage(ctx context.Context, s *dexSession, req dexStageRequest) dexStageResult {
	out := dexStageResult{Statements: []string{}}
	fail := func(e *dexError) dexStageResult { out.Error = e; return out }
	// A session opened with the write arm keeps it for its life, as its queries do.
	if s.Target.Conn.ReadOnly && !s.unlocked {
		return fail(dexStageErr(s.Engine, "DBX_READONLY", "this connection is read-only"))
	}
	if s.Engine != dexMySQL && s.Engine != dexPostgres {
		if s.Engine != dexMongoDB && s.Engine != dexValkey {
			return fail(dexStageErr(s.Engine, "DBX_ENGINE", "changes cannot be staged on this engine"))
		}
	}
	if len(req.Changes) == 0 {
		return fail(dexStageErr(s.Engine, "DBX_EDIT", "there is nothing to apply"))
	}
	if len(req.Changes) > dexStageMax {
		return fail(dexStageErr(s.Engine, "DBX_EDIT", fmt.Sprintf("%d changes are staged; at most %d are applied together", len(req.Changes), dexStageMax)))
	}
	switch s.Engine {
	case dexMongoDB:
		return a.dexStaged(s, req, a.dexStageMongo(ctx, s, req, out))
	case dexValkey:
		return a.dexStaged(s, req, a.dexStageValkey(ctx, s, req, out))
	}
	schema, qualified := "", dexQuoteIdent(s.Engine, req.Database)+"."+dexQuoteIdent(s.Engine, req.Object)
	if s.Engine == dexPostgres {
		if schema = req.Schema; schema == "" {
			schema = "public"
		}
		qualified = dexQuoteIdent(s.Engine, schema) + "." + dexQuoteIdent(s.Engine, req.Object)
	}
	// Described on the second connection: the pinned one is the pool's only one.
	side, err := a.dexSessionSide(ctx, s)
	if err != nil {
		return fail(dexAsDexError(s.Engine, err))
	}
	detail, err := side.DescribeObject(ctx, req.Database, dexObjectRef{Database: req.Database, Schema: schema, Name: req.Object, Kind: dexKindTable})
	if err != nil {
		return fail(dexAsDexError(s.Engine, err))
	}
	if len(detail.Columns) == 0 {
		return fail(dexStageErr(s.Engine, "DBX_EDIT", "the table "+req.Object+" was not found"))
	}
	if s.Engine == dexMySQL {
		if v, err := side.Version(ctx); err == nil {
			detail.axisOrder = !strings.Contains(strings.ToLower(v), "mariadb") && dexMyVersionOf(v).atLeast(8, 0, 12)
		}
	}
	if ok, why := dexEditableFrom(detail, true); !ok {
		return fail(dexStageErr(s.Engine, "DBX_NO_IDENTITY", why))
	}
	if engine := dexTableEngine(detail); len(req.Changes) > 1 && engine != "" && !dexTxEngines[strings.ToUpper(engine)] {
		return fail(dexStageErr(s.Engine, "DBX_NO_TX", engine+" has no transactions, so several changes cannot be applied together: apply them one at a time"))
	}
	muts := make([]dexSQLMutation, 0, len(req.Changes))
	for i, ch := range req.Changes {
		m, derr := dexBuildMutation(s.Engine, detail, qualified, dexMutateRequest{Op: ch.Op, Values: ch.Values, Identity: ch.Identity})
		if derr != nil {
			out.Failed = i + 1
			return fail(derr)
		}
		muts = append(muts, m)
		out.Statements = append(out.Statements, m.Preview)
	}
	if req.Preview {
		return out
	}

	state := s.info().Tx.State
	if state == "failed" {
		return fail(dexStageErr(s.Engine, "DBX_TX", "the tab's transaction has failed: roll it back, then apply the changes"))
	}
	inTx := state != "none"
	begin, commit, undo := "BEGIN", "COMMIT", "ROLLBACK"
	if inTx {
		begin, commit, undo = "SAVEPOINT dbcanvas_stage", "RELEASE SAVEPOINT dbcanvas_stage", "ROLLBACK TO SAVEPOINT dbcanvas_stage"
	}
	res := a.dexSessionDo(ctx, s, fmt.Sprintf("%d staged changes to %s", len(muts), req.Object), func(run context.Context, c *sql.Conn) dexResult {
		if _, err := c.ExecContext(run, begin); err != nil {
			return dexResult{Error: s.sqlError(err, run)}
		}
		back := func(i int, e *dexError) dexResult {
			out.Failed, out.AffectedRows = i, 0
			_, _ = c.ExecContext(run, undo) // a deadlock has already ended the transaction
			return dexResult{Error: e}
		}
		var sets []dexResultSet
		for i, m := range muts {
			if ctx.Err() != nil {
				return back(0, dexStageErr(s.Engine, "DBX_CANCELED", "it was cancelled"))
			}
			r, err := c.ExecContext(run, dexTagged(m.SQL, "dbcanvas-dex-"+s.ID), m.Args...)
			if err != nil {
				return back(i+1, s.sqlError(err, run))
			}
			if s.Engine == dexMySQL && len(out.Warnings) < 20 {
				out.Warnings = append(out.Warnings, dexMySQLWarnings(run, c)...)
			}
			n, _ := r.RowsAffected()
			// MySQL counts rows changed, not rows found: an UPDATE to the value a row already has is 0.
			if n == 0 && req.Changes[i].Op == "update" && s.Engine == dexMySQL {
				var found int
				_ = c.QueryRowContext(run, "SELECT COUNT(*) FROM "+qualified+" WHERE "+m.Where, m.WhereArgs...).Scan(&found)
				n = int64(found)
			}
			if n != 1 {
				why := fmt.Sprintf("change %d would touch %d rows, not one", i+1, n)
				if n == 0 {
					why = fmt.Sprintf("change %d found no row: it was deleted, its key was changed, or a trigger or policy refused it", i+1)
				}
				return back(i+1, dexStageErr(s.Engine, "DBX_ROWS", why))
			}
			out.AffectedRows += n
			sets = append(sets, dexResultSet{Kind: dexSetAffected, AffectedRows: n, Statement: m.Preview})
		}
		if _, err := c.ExecContext(run, commit); err != nil {
			return back(0, s.sqlError(err, run)) // a deferred constraint is checked here
		}
		if !inTx {
			return dexResult{} // it began and ended here: nothing for the session to note
		}
		return dexResult{Sets: sets}
	})
	out.Error, out.DurationMs = res.Error, res.DurationMs
	out.Open = res.Error == nil && inTx
	return a.dexStaged(s, req, out)
}

// dexStaged ends an application: what became of the session, and the history when anything was
// written.
func (a *App) dexStaged(s *dexSession, req dexStageRequest, out dexStageResult) dexStageResult {
	if req.Preview {
		return out
	}
	out.Applied = out.Error == nil
	in := s.info()
	out.Session, out.SessionEnded = &in, in.Closed != ""
	if out.Applied || out.Kept > 0 {
		a.dexRecordHistory(s.Target, dexQueryRequest{Database: req.Database, Schema: req.Schema},
			dexResult{DurationMs: out.DurationMs, Error: out.Error, Sets: []dexResultSet{{AffectedRows: out.AffectedRows}}}, strings.Join(out.Statements, map[bool]string{true: "\n", false: ";\n"}[s.Engine == dexValkey]))
	}
	return out
}

// dexTxEngines are the MySQL family's storage engines whose changes can be rolled back.
var dexTxEngines = map[string]bool{"INNODB": true, "ROCKSDB": true, "TOKUDB": true, "NDB": true, "NDBCLUSTER": true}

// dexTableEngine is a MySQL table's storage engine as DescribeObject read it, "" when unknown.
func dexTableEngine(d dexObjectDetail) string {
	for _, p := range d.Props {
		if p.Label == "Engine" {
			return p.Value
		}
	}
	return ""
}

// ---------------------------------------------------------------- referenced by

// dexReference is one foreign key elsewhere that points at the table asked about.
type dexReference struct {
	Name       string   `json:"name"`
	Schema     string   `json:"schema"` // the database, on MySQL
	Table      string   `json:"table"`
	Columns    []string `json:"columns"`
	RefColumns []string `json:"refColumns"`
	Count      *int64   `json:"count,omitempty"` // absent when no row was asked about, or not read
	More       bool     `json:"more,omitempty"`  // there are more than Count
	Error      string   `json:"error,omitempty"`
}

const dexRefCountMax = 1000

func (a *App) handleDexReferences(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ConnectionID string                     `json:"connectionId"`
		RunAs        string                     `json:"runAs"`
		Database     string                     `json:"database"`
		Schema       string                     `json:"schema"`
		Name         string                     `json:"name"`
		Row          map[string]json.RawMessage `json:"row"`
	}
	if err := decode(r, &req); err != nil || strings.TrimSpace(req.Name) == "" {
		writeErr(w, http.StatusBadRequest, "a table name is required")
		return
	}
	a.dexWithConn(w, dexWithRunAs(r, req.RunAs), req.ConnectionID, 60, func(ctx context.Context, ad dexAdapter, t dexTarget) {
		refs, derr := dexReferences(ctx, ad, t.Conn.Engine, req.Database, req.Schema, req.Name)
		if derr != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": derr})
			return
		}
		if req.Row != nil {
			for i := range refs {
				dexCountRef(ctx, ad, t.Conn.Engine, req.Database, &refs[i], req.Row)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"references": refs})
	})
}

func dexReferences(ctx context.Context, ad dexAdapter, engine, database, schema, name string) ([]dexReference, *dexError) {
	var q string
	switch engine {
	case dexMySQL:
		q = `SELECT /* dbcanvas-dex */ CONSTRAINT_NAME, TABLE_SCHEMA, TABLE_NAME, COLUMN_NAME, REFERENCED_COLUMN_NAME
		  FROM information_schema.KEY_COLUMN_USAGE
		  WHERE REFERENCED_TABLE_SCHEMA = ` + dexQuoteLiteral(engine, database) + ` AND REFERENCED_TABLE_NAME = ` + dexQuoteLiteral(engine, name) + `
		  ORDER BY TABLE_SCHEMA, TABLE_NAME, CONSTRAINT_NAME, ORDINAL_POSITION`
	case dexPostgres:
		if schema == "" {
			schema = "public"
		}
		// conparentid: a partition's copy of its parent's key would count the same rows twice.
		q = `SELECT /* dbcanvas-dex */ c.conname, n.nspname, r.relname, a.attname, fa.attname
		  FROM pg_catalog.pg_constraint c
		  JOIN pg_catalog.pg_class r ON r.oid = c.conrelid
		  JOIN pg_catalog.pg_namespace n ON n.oid = r.relnamespace
		  JOIN pg_catalog.pg_class fr ON fr.oid = c.confrelid
		  JOIN pg_catalog.pg_namespace fn ON fn.oid = fr.relnamespace
		  CROSS JOIN LATERAL unnest(c.conkey, c.confkey) WITH ORDINALITY AS k(col, ref, ord)
		  JOIN pg_catalog.pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = k.col
		  JOIN pg_catalog.pg_attribute fa ON fa.attrelid = c.confrelid AND fa.attnum = k.ref
		  WHERE c.contype = 'f' AND c.conparentid = 0 AND fn.nspname = ` + dexQuoteLiteral(engine, schema) + ` AND fr.relname = ` + dexQuoteLiteral(engine, name) + `
		  ORDER BY 2, 3, 1, k.ord`
	default:
		return nil, dexStageErr(engine, "DBX_ENGINE", "this engine has no foreign keys")
	}
	res, err := ad.Query(ctx, dexQueryRequest{SQL: q, Database: database, Limit: 5000})
	if err != nil {
		return nil, dexAsDexError(engine, err)
	}
	if res.Error != nil {
		return nil, res.Error
	}
	out := []dexReference{}
	for _, r := range res.Sets[0].Rows {
		n, s, tb := dexStr(r[0]), dexStr(r[1]), dexStr(r[2])
		if k := len(out) - 1; k < 0 || out[k].Name != n || out[k].Schema != s || out[k].Table != tb {
			out = append(out, dexReference{Name: n, Schema: s, Table: tb})
		}
		f := &out[len(out)-1]
		f.Columns = append(f.Columns, dexStr(r[3]))
		f.RefColumns = append(f.RefColumns, dexStr(r[4]))
	}
	return out, nil
}

// dexCountRef counts the rows of one reference that hold the row's key, up to dexRefCountMax and
// for a few seconds: a referencing column without an index is read whole.
func dexCountRef(ctx context.Context, ad dexAdapter, engine, database string, f *dexReference, row map[string]json.RawMessage) {
	var where []string
	for i, rc := range f.RefColumns {
		raw, ok := row[rc]
		if !ok {
			f.Error = "the row shown does not have the column " + rc
			return
		}
		v, err := dexDecodeValue(raw)
		if err != nil {
			f.Error = "the value of " + rc + " could not be read"
			return
		}
		if v == nil { // nothing can point at a NULL
			zero := int64(0)
			f.Count = &zero
			return
		}
		lit := ""
		if b, ok := v.([]byte); ok {
			lit = dexBytesLiteral(engine, b)
		} else {
			lit = dexQuoteLiteral(engine, dexStr(v))
		}
		where = append(where, dexQuoteIdent(engine, f.Columns[i])+" = "+lit)
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := ad.Query(cctx, dexQueryRequest{Database: database, Limit: 1, SQL: fmt.Sprintf(
		"SELECT /* dbcanvas-dex */ COUNT(*) FROM (SELECT 1 FROM %s.%s WHERE %s LIMIT %d) x",
		dexQuoteIdent(engine, f.Schema), dexQuoteIdent(engine, f.Table), strings.Join(where, " AND "), dexRefCountMax+1)})
	switch {
	case err != nil:
		f.Error = dexAsDexError(engine, err).Error()
	case res.Error != nil && res.Error.Code == "DBX_TIMEOUT":
		f.Error = "not counted in 5 seconds: the column may have no index"
	case res.Error != nil:
		f.Error = res.Error.Error()
	case len(res.Sets) == 1 && len(res.Sets[0].Rows) == 1:
		n, _ := dexInt(res.Sets[0].Rows[0][0])
		if n > dexRefCountMax {
			n, f.More = dexRefCountMax, true
		}
		f.Count = &n
	}
}
