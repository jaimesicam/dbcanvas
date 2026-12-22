package main

// Database Explorer — a full export: every row of a statement, streamed.
//
// A result in the page is capped so that a click cannot fetch a table. An export is the asked-for
// exception, and what bounds it is that nothing holds it: rows go from the server's connection
// through one buffer to the browser's download, so ten million rows cost what ten do. It is two
// steps because a browser only streams to disk what it navigates to: POST names the export and
// GET …/file runs it, once.
//
// It runs on the tab's session when there is one, so it reads what the tab reads (its temporary
// tables, its open transaction), and the tab is busy until it ends. A failure after the first rows
// cannot change the answer's status any more, so the connection is cut: the browser then says the
// download failed instead of keeping half a file as a whole one.

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

const (
	dexExportKeep = 30 * time.Minute
	dexExportMax  = 6 * time.Hour
)

var errDexExportGone = errors.New("the download was closed")

type dexExportRequest struct {
	dexQueryRequest
	Format string   `json:"format"` // csv | json | sql
	Table  string   `json:"table"`  // sql: the table the INSERTs name
	Skip   []string `json:"skip"`   // sql: columns a server computes itself and will not take
	Name   string   `json:"name"`   // the file's name, without its ending
}

type dexExport struct {
	ID      string
	req     dexExportRequest
	engine  string
	created time.Time
	rows    atomic.Int64
	bytes   atomic.Int64

	mu      sync.Mutex
	state   string // ready | running | done | failed | stopped
	started time.Time
	ended   time.Time
	err     string
	cancel  context.CancelFunc
}

var dexExports = struct {
	sync.Mutex
	m map[string]*dexExport
}{m: map[string]*dexExport{}}

func dexExportFind(id string) *dexExport {
	dexExports.Lock()
	defer dexExports.Unlock()
	return dexExports.m[id]
}

func (x *dexExport) view() map[string]any {
	x.mu.Lock()
	defer x.mu.Unlock()
	v := map[string]any{"id": x.ID, "state": x.state, "rows": x.rows.Load(), "bytes": x.bytes.Load(), "format": x.req.Format}
	if x.err != "" {
		v["error"] = x.err
	}
	if !x.started.IsZero() {
		end := x.ended
		if end.IsZero() {
			end = time.Now()
		}
		v["durationMs"] = end.Sub(x.started).Milliseconds()
	}
	return v
}

func (a *App) handleDexExportNew(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var req dexExportRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	t, err := a.dexResolveAs(ctx, req.ConnectionID, req.RunAs)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	x, err := dexExportPrepare(t, req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, x.view())
}

func dexExportPrepare(t dexTarget, req dexExportRequest) (*dexExport, error) {
	if why := dexSessionable(t); why != "" {
		return nil, fmt.Errorf("a full export needs a connection that can be held, and this one cannot: raise the row limit and download what is shown")
	}
	engine := t.Conn.Engine
	switch engine {
	case dexMySQL, dexPostgres:
		if req.Format != "csv" && req.Format != "json" && req.Format != "sql" {
			return nil, fmt.Errorf("the format is csv, json or sql")
		}
		if req.Format == "sql" && strings.TrimSpace(req.Table) == "" {
			return nil, fmt.Errorf("name the table the INSERT statements write to")
		}
		stmt, derr := dexRereadable(engine, req.SQL)
		if derr != nil {
			return nil, fmt.Errorf("only one statement that reads can be exported")
		}
		req.SQL = stmt
	case dexMongoDB:
		if req.Format != "json" {
			return nil, fmt.Errorf("documents are exported as json")
		}
		if strings.TrimSpace(req.Command) != "" {
			if _, _, err := dexShExport(req.Command); err != nil {
				return nil, err
			}
		} else if op := req.Mongo.Operation; op != "" && op != "find" && op != "aggregate" || req.Mongo.Collection == "" {
			return nil, fmt.Errorf("a find or an aggregate can be exported")
		}
	default:
		return nil, fmt.Errorf("a full export is offered for MySQL, PostgreSQL and MongoDB")
	}
	x := &dexExport{ID: randHex(8), req: req, engine: engine, created: time.Now(), state: "ready"}
	dexExports.Lock()
	defer dexExports.Unlock()
	for id, o := range dexExports.m {
		o.mu.Lock()
		old := o.state != "running" && time.Since(o.created) > dexExportKeep
		o.mu.Unlock()
		if old {
			delete(dexExports.m, id)
		}
	}
	dexExports.m[x.ID] = x
	return x, nil
}

func (a *App) dexExportFor(w http.ResponseWriter, r *http.Request) *dexExport {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return nil
	}
	x := dexExportFind(r.PathValue("xid"))
	if x == nil {
		writeErr(w, http.StatusNotFound, "this export is not known: start it again")
	}
	return x
}

func (a *App) handleDexExportGet(w http.ResponseWriter, r *http.Request) {
	if x := a.dexExportFor(w, r); x != nil {
		writeJSON(w, http.StatusOK, x.view())
	}
}

func (a *App) handleDexExportStop(w http.ResponseWriter, r *http.Request) {
	x := a.dexExportFor(w, r)
	if x == nil {
		return
	}
	x.mu.Lock()
	if x.state == "ready" || x.state == "running" {
		x.state = "stopped"
	}
	if x.cancel != nil {
		x.cancel()
	}
	x.mu.Unlock()
	writeJSON(w, http.StatusOK, x.view())
}

func (a *App) handleDexExportFile(w http.ResponseWriter, r *http.Request) {
	x := a.dexExportFor(w, r)
	if x == nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), dexExportMax)
	defer cancel()
	x.mu.Lock()
	if x.state != "ready" {
		x.mu.Unlock()
		writeErr(w, http.StatusConflict, "this export has already been read: start it again")
		return
	}
	x.state, x.started, x.cancel = "running", time.Now(), cancel
	x.mu.Unlock()

	name := strings.TrimSpace(x.req.Name)
	if name == "" {
		name = "export"
	}
	out := &dexExportWriter{w: w, n: &x.bytes, head: func() {
		h := w.Header()
		h.Set("Content-Type", map[string]string{"csv": "text/csv; charset=utf-8", "json": "application/json"}[x.req.Format])
		if x.req.Format == "sql" {
			h.Set("Content-Type", "application/sql; charset=utf-8")
		}
		h.Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(strings.ReplaceAll(name, "/", "_")+"."+x.req.Format))
		h.Set("X-Content-Type-Options", "nosniff")
	}}
	err := a.dexExportRun(ctx, x, out)

	x.mu.Lock()
	x.ended = time.Now()
	stopped := x.state == "stopped"
	switch {
	case stopped:
	case err == nil:
		x.state = "done"
	default:
		x.state, x.err = "failed", err.Error()
		if ctx.Err() != nil {
			x.state, x.err = "stopped", ""
		}
	}
	x.mu.Unlock()
	if err == nil && !stopped {
		return
	}
	if !out.sent {
		msg := "the export was stopped"
		if err != nil {
			msg = err.Error()
		}
		writeErr(w, http.StatusBadGateway, msg)
		return
	}
	panic(http.ErrAbortHandler) // see the top of the file
}

// dexExportWriter counts, and sends the file's headers with its first bytes, so that a statement
// that fails at once can still be answered with an error.
type dexExportWriter struct {
	w    io.Writer
	n    *atomic.Int64
	head func()
	sent bool
}

func (o *dexExportWriter) Write(p []byte) (int, error) {
	if !o.sent {
		o.sent = true
		o.head()
	}
	n, err := o.w.Write(p)
	o.n.Add(int64(n))
	return n, err
}

func (a *App) dexExportRun(ctx context.Context, x *dexExport, w io.Writer) error {
	buf := bufio.NewWriterSize(w, 64<<10)
	if x.engine == dexMongoDB {
		if err := a.dexExportMongo(ctx, x, buf); err != nil {
			return err
		}
		return buf.Flush()
	}
	s, done, err := a.dexSessionOr(ctx, x.req.SessionID, x.req.ConnectionID, x.req.RunAs, x.req.Database, false)
	if err != nil {
		return err
	}
	defer done()
	res := a.dexSessionDo(ctx, s, "export: "+x.req.SQL, func(run context.Context, c *sql.Conn) dexResult {
		if derr := dexSessionUse(run, s, c, x.req.Database); derr != nil {
			return dexResult{Error: derr}
		}
		rows, err := c.QueryContext(run, dexTagged(x.req.SQL, "dbcanvas-dex-"+s.ID))
		if err != nil {
			return dexResult{Error: s.sqlError(err, run)}
		}
		defer rows.Close()
		if err := dexExportRows(ctx, s.Engine, rows, x, buf); err != nil {
			// Closing the rows reads what is left of them, so the server is told to stop first.
			kctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			_ = a.dexSessionKill(kctx, s)
			cancel()
			return dexResult{Error: s.sqlError(err, run)}
		}
		return dexResult{}
	})
	if res.Error != nil {
		return res.Error
	}
	return nil
}

// dexExportCol is one column of an export.
type dexExportCol struct {
	name, typ, sem string
	decimals       int
	vector         bool
}

func dexExportCols(rows *sql.Rows) ([]dexExportCol, error) {
	cts, err := rows.ColumnTypes()
	if err != nil {
		return nil, err
	}
	out := make([]dexExportCol, len(cts))
	for i, ct := range cts {
		t := ct.DatabaseTypeName()
		c := dexExportCol{name: ct.Name(), typ: t, sem: dexSemanticOf(t), vector: strings.EqualFold(t, "VECTOR")}
		if _, scale, ok := ct.DecimalSize(); ok {
			c.decimals = int(scale)
		}
		out[i] = c
	}
	return out, nil
}

// text is a value as the engine's own client writes it, and whether it is raw bytes.
func (c dexExportCol) text(engine string, v any) (s string, raw []byte) {
	switch x := v.(type) {
	case time.Time:
		if engine == dexMySQL {
			switch {
			case x.IsZero() && c.typ == "DATE":
				return "0000-00-00", nil
			case x.IsZero():
				return "0000-00-00 00:00:00", nil
			case c.typ == "DATE":
				return x.Format("2006-01-02"), nil
			case c.decimals > 0:
				return x.Format("2006-01-02 15:04:05." + strings.Repeat("0", min(c.decimals, 6))), nil
			}
			return x.Format("2006-01-02 15:04:05"), nil
		}
		switch c.typ {
		case "DATE":
			return x.Format("2006-01-02"), nil
		case "TIMESTAMPTZ":
			return x.UTC().Format("2006-01-02 15:04:05.999999") + "+00", nil
		}
		return x.Format("2006-01-02 15:04:05.999999"), nil
	case []byte:
		if c.vector {
			if s, ok := dexVectorText(x); ok {
				return s, nil
			}
		}
		if c.sem == dexSemBinary || c.typ == "BIT" || c.typ == "GEOMETRY" {
			return "", x
		}
		return string(x), nil
	case string:
		return x, nil
	case float32:
		return strconv.FormatFloat(float64(x), 'g', -1, 32), nil
	case float64:
		if c.typ == "FLOAT4" {
			x = dexFloat32(x)
		}
		return strconv.FormatFloat(x, 'g', -1, 64), nil
	}
	return fmt.Sprint(v), nil
}

func dexExportRows(ctx context.Context, engine string, rows *sql.Rows, x *dexExport, w *bufio.Writer) error {
	cols, err := dexExportCols(rows)
	if err != nil {
		return err
	}
	hold, ptr := make([]any, len(cols)), make([]any, len(cols))
	for i := range hold {
		ptr[i] = &hold[i]
	}
	var enc interface {
		row([]any)
		end()
	}
	switch x.req.Format {
	case "csv":
		enc = newDexCSV(engine, cols, w)
	case "json":
		enc = newDexJSON(engine, cols, w)
	default:
		enc = newDexInserts(engine, cols, x.req, w)
	}
	for rows.Next() {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := rows.Scan(ptr...); err != nil {
			return err
		}
		enc.row(hold)
		x.rows.Add(1)
		// bufio keeps a write error, so asking for nothing reports it. It is the browser that is
		// gone, and must not read as the database's connection lost.
		if _, err := w.Write(nil); err != nil {
			return errDexExportGone
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	enc.end()
	if w.Flush() != nil {
		return errDexExportGone
	}
	return nil
}

// dexHex is bytes in a text file: 0x… as the mysql client writes them, \x… as psql does.
func dexHex(engine string, b []byte) string {
	if engine == dexPostgres {
		return `\x` + hex.EncodeToString(b)
	}
	return "0x" + strings.ToUpper(hex.EncodeToString(b))
}

// CSV as the page writes it (csvField in lib/dbxApi.js): NULL is an empty field, "" a quoted one.
type dexCSV struct {
	engine string
	cols   []dexExportCol
	w      *bufio.Writer
}

func newDexCSV(engine string, cols []dexExportCol, w *bufio.Writer) *dexCSV {
	e := &dexCSV{engine, cols, w}
	for i, c := range cols {
		if i > 0 {
			w.WriteByte(',')
		}
		e.field(c.name)
	}
	w.WriteByte('\n')
	return e
}

func (e *dexCSV) field(s string) {
	if s != "" && !strings.ContainsAny(s, ",\"\n\r") {
		e.w.WriteString(s)
		return
	}
	e.w.WriteByte('"')
	e.w.WriteString(strings.ReplaceAll(s, `"`, `""`))
	e.w.WriteByte('"')
}

func (e *dexCSV) row(vals []any) {
	for i, v := range vals {
		if i > 0 {
			e.w.WriteByte(',')
		}
		if v == nil {
			continue
		}
		s, raw := e.cols[i].text(e.engine, v)
		if raw != nil {
			s = dexHex(e.engine, raw)
		}
		e.field(s)
	}
	e.w.WriteByte('\n')
}

func (e *dexCSV) end() {}

// JSON is an array of objects, one row per line. A repeated column name gets a number, as toJSON
// in lib/dbxApi.js gives it.
type dexJSONRows struct {
	engine string
	cols   []dexExportCol
	keys   [][]byte
	w      *bufio.Writer
	n      int
}

func newDexJSON(engine string, cols []dexExportCol, w *bufio.Writer) *dexJSONRows {
	e := &dexJSONRows{engine: engine, cols: cols, w: w}
	seen := map[string]int{}
	for _, c := range cols {
		seen[c.name]++
		name := c.name
		if n := seen[c.name]; n > 1 {
			name += "_" + strconv.Itoa(n)
		}
		e.keys = append(e.keys, dexJSONString(name))
	}
	w.WriteByte('[')
	return e
}

func dexJSONString(s string) []byte {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return []byte(strings.TrimSuffix(b.String(), "\n"))
}

func (e *dexJSONRows) row(vals []any) {
	if e.n > 0 {
		e.w.WriteByte(',')
	}
	e.n++
	e.w.WriteString("\n{")
	for i, v := range vals {
		if i > 0 {
			e.w.WriteByte(',')
		}
		e.w.Write(e.keys[i])
		e.w.WriteByte(':')
		s, raw := "", []byte(nil)
		if v != nil {
			s, raw = e.cols[i].text(e.engine, v)
		}
		switch x := v.(type) {
		case nil:
			e.w.WriteString("null")
			continue
		case bool:
			e.w.WriteString(s)
			continue
		case int64:
			// Past 2^53 most readers round a number, so it is written as text, as the page does.
			if x <= 1<<53 && x >= -(1<<53) {
				e.w.WriteString(s)
				continue
			}
		case uint64:
			if x <= 1<<53 {
				e.w.WriteString(s)
				continue
			}
		case float32, float64:
			if f, _ := strconv.ParseFloat(s, 64); !math.IsNaN(f) && !math.IsInf(f, 0) {
				e.w.WriteString(s)
				continue
			}
		}
		if raw != nil {
			s = dexHex(e.engine, raw)
		}
		e.w.Write(dexJSONString(s))
	}
	e.w.WriteByte('}')
}

func (e *dexJSONRows) end() { e.w.WriteString("\n]\n") }

// dexInserts writes INSERT statements of up to 200 rows or 512 KiB each, small enough for any
// max_allowed_packet.
type dexInserts struct {
	engine string
	cols   []dexExportCol
	keep   []int
	head   string
	w      *bufio.Writer
	n      int
	size   int
}

func newDexInserts(engine string, cols []dexExportCol, req dexExportRequest, w *bufio.Writer) *dexInserts {
	skip := map[string]bool{}
	for _, s := range req.Skip {
		skip[s] = true
	}
	e := &dexInserts{engine: engine, cols: cols, w: w}
	var names, left []string
	for i, c := range cols {
		if skip[c.name] {
			left = append(left, c.name)
			continue
		}
		e.keep = append(e.keep, i)
		names = append(names, dexQuoteIdent(engine, c.name))
	}
	e.head = "INSERT INTO " + dexQuoteIdent(engine, req.Table) + " (" + strings.Join(names, ", ") + ") VALUES\n"
	if engine == dexMySQL {
		w.WriteString("SET NAMES utf8mb4;\n")
	}
	if len(left) > 0 {
		w.WriteString("-- Left out, the server computes them: " + strings.ReplaceAll(strings.Join(left, ", "), "\n", " ") + "\n")
	}
	return e
}

func (e *dexInserts) row(vals []any) {
	switch {
	case e.n == 0:
		e.w.WriteString(e.head)
	case e.n >= 200 || e.size > 512<<10:
		e.w.WriteString(";\n")
		e.w.WriteString(e.head)
		e.n, e.size = 0, 0
	default:
		e.w.WriteString(",\n")
	}
	e.n++
	e.w.WriteByte('(')
	for k, i := range e.keep {
		if k > 0 {
			e.w.WriteString(", ")
		}
		s := e.literal(i, vals[i])
		e.size += len(s) + 2
		e.w.WriteString(s)
	}
	e.w.WriteByte(')')
}

func (e *dexInserts) literal(i int, v any) string {
	if v == nil {
		return "NULL"
	}
	c := e.cols[i]
	s, raw := c.text(e.engine, v)
	if raw != nil {
		return dexBytesLiteral(e.engine, raw)
	}
	switch x := v.(type) {
	case bool, int64, uint64:
		return s
	case float32, float64:
		if f, _ := strconv.ParseFloat(s, 64); !math.IsNaN(f) && !math.IsInf(f, 0) {
			return s
		}
	case []byte:
		// Bytes in a text column that are not text (a wrong character set) must not become a literal
		// that ends early or is converted on the way in.
		if !c.vector && !dexLooksTextual(x) && e.engine == dexMySQL {
			return dexBytesLiteral(e.engine, x)
		}
	}
	lit := dexQuoteLiteral(e.engine, s)
	if c.vector && e.engine == dexMySQL {
		return "TO_VECTOR(" + lit + ")"
	}
	return lit
}

func (e *dexInserts) end() {
	if e.n > 0 {
		e.w.WriteString(";\n")
	}
}

// dexShExport is the command of shell text that is one find or one aggregate, without the page's
// row limit. A limit in the text itself stays.
func dexShExport(text string) (bson.D, string, error) {
	const all = math.MaxInt32 - 1
	stmts, err := dexShParse(text)
	if err != nil {
		return nil, "", err
	}
	if len(stmts) != 1 {
		return nil, "", fmt.Errorf("this is not one find or one aggregate")
	}
	op, serr := dexShCommand(stmts[0], all)
	if serr != nil {
		return nil, "", serr
	}
	if len(op.Cmd) == 0 || op.Writes || op.Explain != "" || op.Shows != dexShDocs || op.Cmd[0].Key != "find" && op.Cmd[0].Key != "aggregate" {
		return nil, "", fmt.Errorf("this is not one find or one aggregate")
	}
	return op.Cmd, op.DB, nil
}

// dexExportMongo streams a find or an aggregate as an array of relaxed Extended JSON documents.
func (a *App) dexExportMongo(ctx context.Context, x *dexExport, w *bufio.Writer) error {
	runAs := x.req.RunAs
	if x.req.SessionID != "" {
		s, err := dexSessionGet(x.req.SessionID)
		if err != nil {
			return err
		}
		runAs = s.runAs
	}
	t, err := a.dexResolveAs(ctx, x.req.ConnectionID, runAs)
	if err != nil {
		return err
	}
	ad, err := a.dexOpen(ctx, t)
	if err != nil {
		return err
	}
	defer ad.Close()
	m, ok := ad.(*dexMongoAdapter)
	if !ok {
		return fmt.Errorf("this is not a MongoDB connection")
	}
	q := x.req.Mongo
	coll := m.client.Database(x.req.Database).Collection(q.Collection)
	var cur *mongo.Cursor
	if strings.TrimSpace(x.req.Command) != "" {
		cmd, db, err2 := dexShExport(x.req.Command)
		if err2 != nil {
			return err2
		}
		if db == "" {
			db = x.req.Database
		}
		cur, err = m.client.Database(db).RunCommandCursor(ctx, cmd)
	} else if q.Operation == "aggregate" {
		p, derr := dexMongoParsePipeline(q.Pipeline)
		if derr != nil {
			return derr
		}
		cur, err = coll.Aggregate(ctx, p, options.Aggregate().SetAllowDiskUse(true))
	} else {
		var parts [3]bson.D
		for i, f := range []struct {
			raw  json.RawMessage
			what string
		}{{q.Filter, "the filter"}, {q.Projection, "the projection"}, {q.Sort, "the sort"}} {
			d, derr := dexMongoParse(f.raw, f.what)
			if derr != nil {
				return derr
			}
			parts[i] = d
		}
		opt := options.Find()
		if len(parts[1]) > 0 {
			opt.SetProjection(parts[1])
		}
		if len(parts[2]) > 0 {
			opt.SetSort(parts[2])
		}
		if q.Skip > 0 {
			opt.SetSkip(q.Skip)
		}
		cur, err = coll.Find(ctx, parts[0], opt)
	}
	if err != nil {
		return dexMongoError(err, ctx)
	}
	defer cur.Close(context.WithoutCancel(ctx))
	w.WriteByte('[')
	for n := 0; cur.Next(ctx); n++ {
		if n > 0 {
			w.WriteByte(',')
		}
		doc, err := bson.MarshalExtJSON(cur.Current, false, false)
		if err != nil {
			return err
		}
		w.WriteByte('\n')
		w.Write(doc)
		x.rows.Add(1)
		if _, err := w.Write(nil); err != nil {
			return err
		}
	}
	if err := cur.Err(); err != nil {
		return dexMongoError(err, ctx)
	}
	_, err = w.WriteString("\n]\n")
	return err
}
