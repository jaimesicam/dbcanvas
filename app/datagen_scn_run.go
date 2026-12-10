package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// datagen_scn_run.go — running a scenario: the SQL and MongoDB writers, the phases of a
// run (create, load, references, keys, indexes, marker, checks), and the API.

// scnOID is the ObjectId of a row of a table: deterministic, so a reference is the same
// ObjectId as the row it points at, and the same seed gives the same ids.
func scnOID(asOf time.Time, table int, id int64) primitive.ObjectID {
	var o primitive.ObjectID
	binary.BigEndian.PutUint32(o[0:4], uint32(asOf.Unix()))
	o[4] = byte(table)
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(id))
	copy(o[5:], b[1:])
	return o
}

// mongoVal converts one value for a column into BSON.
func (d *scnDef) mongoVal(asOf time.Time, c *scnCol, v any) any {
	if v == nil {
		return nil
	}
	switch c.base {
	case "id":
		return nil // the caller sets _id
	case "ref":
		rt, _, _ := strings.Cut(c.Ref, ".")
		return scnOID(asOf, d.byName[rt].idx, toInt64(v))
	}
	switch x := v.(type) {
	case int:
		if c.base == "int" {
			return int32(x)
		}
		return int64(x)
	case int64:
		if c.base == "int" && x >= math.MinInt32 && x <= math.MaxInt32 {
			return int32(x)
		}
		return x
	case cents:
		dd, _ := primitive.ParseDecimal128(x.String())
		return dd
	case scnDec1:
		dd, _ := primitive.ParseDecimal128(x.String())
		return dd
	case scnDec4:
		dd, _ := primitive.ParseDecimal128(x.String())
		return dd
	case time.Time:
		return primitive.NewDateTimeFromTime(x)
	case map[string]any:
		return bson.M(x)
	}
	return v
}

// sqlSink renders rows into multi-row INSERTs and hands them to a pool of writers.
type sqlSink struct {
	a      *App
	c      dbConn
	db     string
	batch  int
	job    *dgJob
	bufs   map[string]*sqlBuf
	work   chan sqlWork
	wg     sync.WaitGroup
	errMu  sync.Mutex
	err    error
	ctx    context.Context
	tables map[string]*dgJobTable
	skip   map[string]bool // adding rows: fixed tables are already there
}

type sqlBuf struct {
	b    strings.Builder
	rows int
}

type sqlWork struct {
	table string
	sql   string
	rows  int
}

func newSQLSink(ctx context.Context, a *App, c dbConn, db string, batch, threads int, job *dgJob, tables map[string]*dgJobTable) *sqlSink {
	s := &sqlSink{a: a, c: c, db: db, batch: batch, job: job, bufs: map[string]*sqlBuf{}, work: make(chan sqlWork, threads*2), ctx: ctx, tables: tables}
	for i := 0; i < threads; i++ {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			for w := range s.work {
				if s.failed() != nil {
					continue
				}
				if err := a.execSQL(ctx, c, db, w.sql+";"); err != nil {
					s.setErr(fmt.Errorf("inserting into %s: %s", w.table, cleanDBErr(err.Error())))
					if t := s.tables[w.table]; t != nil {
						atomic.AddInt64(&t.Errors, int64(w.rows))
					}
					continue
				}
				atomic.AddInt64(&job.Inserted, int64(w.rows))
				if t := s.tables[w.table]; t != nil {
					atomic.AddInt64(&t.Inserted, int64(w.rows))
				}
			}
		}()
	}
	return s
}

func (s *sqlSink) setErr(err error) {
	s.errMu.Lock()
	if s.err == nil {
		s.err = err
	}
	s.errMu.Unlock()
}

func (s *sqlSink) failed() error {
	s.errMu.Lock()
	defer s.errMu.Unlock()
	return s.err
}

func (s *sqlSink) emit(t *scnTable, r scnRow) error {
	if err := s.failed(); err != nil {
		return err
	}
	if s.skip[t.Name] {
		return nil
	}
	b := s.bufs[t.Name]
	if b == nil {
		b = &sqlBuf{}
		s.bufs[t.Name] = b
	}
	if b.rows == 0 {
		cols := make([]string, len(t.Columns))
		for i, c := range t.Columns {
			cols[i] = qIdent(s.c.Engine, c.Name)
		}
		b.b.WriteString("INSERT INTO " + qIdent(s.c.Engine, t.Name) + " (" + strings.Join(cols, ",") + ") VALUES ")
	} else {
		b.b.WriteByte(',')
	}
	b.b.WriteByte('(')
	for i, c := range t.Columns {
		if i > 0 {
			b.b.WriteByte(',')
		}
		b.b.WriteString(sqlValue(s.c.Engine, c, r[c.Name]))
	}
	b.b.WriteByte(')')
	b.rows++
	if b.rows >= s.batch || b.b.Len() >= dgMaxStmtBytes {
		s.send(t.Name, b)
	}
	return nil
}

func (s *sqlSink) send(table string, b *sqlBuf) {
	if b.rows == 0 {
		return
	}
	w := sqlWork{table: table, sql: b.b.String(), rows: b.rows}
	b.b.Reset()
	b.rows = 0
	select {
	case s.work <- w:
	case <-s.ctx.Done():
	}
}

func (s *sqlSink) endUnit() error { return s.failed() }

func (s *sqlSink) flush() error {
	names := make([]string, 0, len(s.bufs))
	for n := range s.bufs {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		s.send(n, s.bufs[n])
	}
	close(s.work)
	s.wg.Wait()
	if s.ctx.Err() != nil {
		return s.ctx.Err()
	}
	return s.failed()
}

// mongoSink builds documents unit by unit: a collection's row becomes a document, the rows
// of its embedded tables in the same unit become its arrays (or one sub-document), and
// denormalized fields are copied from rows already generated.
type mongoSink struct {
	def     *scnDef
	asOf    time.Time
	db      *mongo.Database
	batch   int
	job     *dgJob
	tables  map[string]*dgJobTable
	unitBuf map[string][]scnRow
	lookups map[string]map[int64]scnRow // tables other rows copy fields from
	docs    map[string][]any
	counter map[string]int64
	work    chan mongoWork
	wg      sync.WaitGroup
	errMu   sync.Mutex
	err     error
	ctx     context.Context
	embedOf map[string]bool // tables that live inside another table's documents
	orphans int64
	pend    map[string]map[string]int // collection → table → rows waiting in its documents
	skip    map[string]bool           // adding rows: fixed tables are already there (but still looked up)
}

type mongoWork struct {
	coll  string
	docs  []any
	rows  map[string]int
	total int
}

func newMongoSink(ctx context.Context, d *scnDef, asOf time.Time, db *mongo.Database, batch, threads int, job *dgJob, tables map[string]*dgJobTable) *mongoSink {
	s := &mongoSink{def: d, asOf: asOf, db: db, batch: batch, job: job, tables: tables, unitBuf: map[string][]scnRow{},
		lookups: map[string]map[int64]scnRow{}, docs: map[string][]any{}, counter: map[string]int64{},
		work: make(chan mongoWork, threads*2), ctx: ctx, embedOf: map[string]bool{}}
	for _, mc := range d.MongoDB.Collections {
		for _, dn := range mc.Denormalize {
			s.lookups[dn.Table] = map[int64]scnRow{}
		}
		for _, e := range mc.Embed {
			s.embedOf[e.Table] = true
			for _, dn := range e.Denormalize {
				s.lookups[dn.Table] = map[int64]scnRow{}
			}
		}
	}
	for i := 0; i < threads; i++ {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			for w := range s.work {
				if s.failed() != nil {
					continue
				}
				_, err := s.db.Collection(w.coll).InsertMany(ctx, w.docs, options.InsertMany().SetOrdered(false))
				if err != nil {
					s.setErr(fmt.Errorf("inserting into %s: %s", w.coll, mongoErrSummary(err)))
					continue
				}
				for tn, n := range w.rows {
					atomic.AddInt64(&job.Inserted, int64(n))
					if t := tables[tn]; t != nil {
						atomic.AddInt64(&t.Inserted, int64(n))
					}
				}
			}
		}()
	}
	return s
}

func (s *mongoSink) setErr(err error) {
	s.errMu.Lock()
	if s.err == nil {
		s.err = err
	}
	s.errMu.Unlock()
}

func (s *mongoSink) failed() error {
	s.errMu.Lock()
	defer s.errMu.Unlock()
	return s.err
}

func (s *mongoSink) emit(t *scnTable, r scnRow) error {
	if l, ok := s.lookups[t.Name]; ok && t.hasID {
		l[toInt64(r["id"])] = r
	}
	s.unitBuf[t.Name] = append(s.unitBuf[t.Name], r)
	return s.failed()
}

// docOf converts a row into a document's fields (without the embeds).
func (s *mongoSink) docOf(t *scnTable, r scnRow, skip string) bson.D {
	doc := bson.D{}
	if t.hasID {
		doc = append(doc, bson.E{Key: "_id", Value: scnOID(s.asOf, t.idx, toInt64(r["id"]))})
	}
	for _, c := range t.Columns {
		if c.base == "id" || c.Name == skip {
			continue
		}
		doc = append(doc, bson.E{Key: c.Name, Value: s.def.mongoVal(s.asOf, c, r[c.Name])})
	}
	return doc
}

// denorm adds {_id, fields…} copied from the referenced row.
func (s *mongoSink) denorm(doc bson.D, r scnRow, dns []scnDenorm) bson.D {
	for _, dn := range dns {
		ref := r[dn.Ref]
		if ref == nil {
			doc = append(doc, bson.E{Key: dn.As, Value: nil})
			continue
		}
		rt := s.def.byName[dn.Table]
		src := s.lookups[dn.Table][toInt64(ref)]
		sub := bson.D{{Key: "_id", Value: scnOID(s.asOf, rt.idx, toInt64(ref))}}
		for _, f := range dn.Fields {
			c := rt.Columns[rt.colIdx[f]]
			sub = append(sub, bson.E{Key: f, Value: s.def.mongoVal(s.asOf, c, src[f])})
		}
		doc = append(doc, bson.E{Key: dn.As, Value: sub})
	}
	return doc
}

func (s *mongoSink) endUnit() error {
	if len(s.unitBuf) == 0 {
		return s.failed()
	}
	used := map[string]int{}
	rowsBy := map[string]map[string]int{}
	for _, mc := range s.def.MongoDB.Collections {
		t := s.def.byName[mc.From]
		if s.skip[mc.From] {
			for _, e := range mc.Embed {
				used[e.Table] += len(s.unitBuf[e.Table])
			}
			continue
		}
		for _, r := range s.unitBuf[mc.From] {
			doc := s.docOf(t, r, "")
			if !t.hasID {
				s.counter[t.Name]++
				doc = append(bson.D{{Key: "_id", Value: scnOID(s.asOf, t.idx, s.counter[t.Name])}}, doc...)
			}
			doc = s.denorm(doc, r, mc.Denormalize)
			n := 1
			for _, e := range mc.Embed {
				et := s.def.byName[e.Table]
				var arr bson.A
				for _, cr := range s.unitBuf[e.Table] {
					if toInt64(cr[e.Key]) != toInt64(r["id"]) {
						continue
					}
					sub := s.docOf(et, cr, e.Key)
					sub = s.denorm(sub, cr, e.Denormalize)
					arr = append(arr, sub)
					used[e.Table]++
					n++
					if rowsBy[mc.Name] == nil {
						rowsBy[mc.Name] = map[string]int{}
					}
					rowsBy[mc.Name][e.Table]++
				}
				if e.One {
					if len(arr) > 0 {
						doc = append(doc, bson.E{Key: e.As, Value: arr[0]})
					} else {
						doc = append(doc, bson.E{Key: e.As, Value: nil})
					}
				} else {
					if arr == nil {
						arr = bson.A{}
					}
					doc = append(doc, bson.E{Key: e.As, Value: arr})
				}
			}
			if rowsBy[mc.Name] == nil {
				rowsBy[mc.Name] = map[string]int{}
			}
			rowsBy[mc.Name][mc.From]++
			s.docs[mc.Name] = append(s.docs[mc.Name], doc)
		}
	}
	for tn, rows := range s.unitBuf {
		if s.embedOf[tn] && used[tn] < len(rows) {
			s.orphans += int64(len(rows) - used[tn])
		}
	}
	clear(s.unitBuf)
	s.pending(rowsBy)
	for coll, docs := range s.docs {
		if len(docs) >= s.batch {
			s.send(coll)
		}
	}
	return s.failed()
}

// pending adds a unit's rows to what each collection's waiting documents hold.
func (s *mongoSink) pending(rowsBy map[string]map[string]int) {
	for coll, m := range rowsBy {
		if s.pend == nil {
			s.pend = map[string]map[string]int{}
		}
		if s.pend[coll] == nil {
			s.pend[coll] = map[string]int{}
		}
		for t, n := range m {
			s.pend[coll][t] += n
		}
	}
}

func (s *mongoSink) send(coll string) {
	docs := s.docs[coll]
	if len(docs) == 0 {
		return
	}
	w := mongoWork{coll: coll, docs: docs, rows: s.pend[coll], total: len(docs)}
	delete(s.pend, coll)
	s.docs[coll] = nil
	select {
	case s.work <- w:
	case <-s.ctx.Done():
	}
}

func (s *mongoSink) flush() error {
	names := make([]string, 0, len(s.docs))
	for n := range s.docs {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		s.send(n)
	}
	close(s.work)
	s.wg.Wait()
	if s.orphans > 0 && s.failed() == nil {
		s.setErr(fmt.Errorf("internal: %d embedded rows had no parent in their unit", s.orphans))
	}
	if s.ctx.Err() != nil {
		return s.ctx.Err()
	}
	return s.failed()
}

// dgTarget is what a scenario run would find at its target database.
type dgTarget struct {
	Exists bool           `json:"exists"`
	Empty  bool           `json:"empty"`
	Marker map[string]any `json:"marker,omitempty"` // the data set already there, when DBCanvas made it
}

// target reads the database a run would create.
func (a *App) scnTarget(ctx context.Context, c dbConn, db string) (dgTarget, error) {
	dbs, err := a.dgDatabases(ctx, c)
	if err != nil {
		return dgTarget{}, err
	}
	found := false
	for _, x := range dbs {
		if x == db {
			found = true
		}
	}
	if !found {
		return dgTarget{}, nil
	}
	t := dgTarget{Exists: true}
	tables, err := a.dgTables(ctx, c, db)
	if err != nil {
		return t, err
	}
	t.Empty = len(tables) == 0
	m, _ := a.readMarker(ctx, c, db)
	t.Marker = m
	return t, nil
}

// readMarker reads a data set's marker, nil when the database has none.
func (a *App) readMarker(ctx context.Context, c dbConn, db string) (map[string]any, error) {
	switch c.Engine {
	case "mongodb":
		client, closer, err := a.mongoClientFor(ctx, c)
		if err != nil {
			return nil, err
		}
		defer closer()
		var m bson.M
		if err := client.Database(db).Collection(scnMarker).FindOne(ctx, bson.M{}).Decode(&m); err != nil {
			return nil, nil
		}
		delete(m, "_id")
		out := map[string]any{}
		for k, v := range m {
			if dt, ok := v.(primitive.DateTime); ok {
				out[k] = dt.Time().UTC().Format(time.RFC3339)
				continue
			}
			out[k] = v
		}
		return out, nil
	case "mysql":
		var rows []map[string]any
		if err := a.queryJSON(ctx, c, db, "SELECT COALESCE(JSON_ARRAYAGG(JSON_OBJECT('scenario', scenario, 'version', version, 'scale', scale, 'seed', seed, 'asOf', DATE_FORMAT(as_of, '%Y-%m-%dT%H:%i:%sZ'), 'createdAt', DATE_FORMAT(created_at, '%Y-%m-%dT%H:%i:%sZ'), 'jobId', job_id)),JSON_ARRAY()) FROM `"+db+"`.`"+scnMarker+"`", &rows); err != nil || len(rows) == 0 {
			return nil, nil
		}
		return rows[0], nil
	default:
		var rows []map[string]any
		if err := a.queryJSON(ctx, c, db, `SELECT COALESCE(json_agg(json_build_object('scenario', scenario, 'version', version, 'scale', scale, 'seed', seed, 'asOf', to_char(as_of AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), 'createdAt', to_char(created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), 'jobId', job_id)),'[]') FROM "`+scnMarker+`"`, &rows); err != nil || len(rows) == 0 {
			return nil, nil
		}
		return rows[0], nil
	}
}

// dropDatabase drops a database (MySQL schema, PostgreSQL database, MongoDB database).
func (a *App) dropDatabase(ctx context.Context, c dbConn, db string) error {
	if c.Direct != nil {
		// Its pooled sessions end with it (WITH (FORCE) terminates them): a database made
		// again under the same name gets new ones.
		defer c.Direct.forget(db)
	}
	switch c.Engine {
	case "mongodb":
		client, closer, err := a.mongoClientFor(ctx, c)
		if err != nil {
			return err
		}
		defer closer()
		return client.Database(db).Drop(ctx)
	case "mysql":
		return a.execSQL(ctx, c, "mysql", "DROP DATABASE IF EXISTS "+qIdent("mysql", db)+";")
	default:
		err := a.execSQL(ctx, c, "postgres", "DROP DATABASE IF EXISTS "+qIdent("postgres", db)+" WITH (FORCE);")
		if err != nil && strings.Contains(err.Error(), "syntax error") {
			err = a.execSQL(ctx, c, "postgres", "DROP DATABASE IF EXISTS "+qIdent("postgres", db)+";")
		}
		return err
	}
}

// scnPreview is what a run would create, without creating anything.
type scnPreview struct {
	Scenario       string           `json:"scenario"`
	Database       string           `json:"database"`
	Engine         string           `json:"engine"`
	Scale          float64          `json:"scale"`
	DDL            string           `json:"ddl"`
	Tables         []scnPreviewTab  `json:"tables"`
	TotalRows      int64            `json:"totalRows"`
	EstimatedBytes int64            `json:"estimatedBytes"`
	Target         dgTarget         `json:"target"`
	Queries        []map[string]any `json:"queries"`
}

type scnPreviewTab struct {
	Name    string     `json:"name"`
	Rows    int64      `json:"rows"`
	Columns []string   `json:"columns"`
	Sample  [][]string `json:"sample"`
	Fill    string     `json:"fill"`
}

func (a *App) buildScnPreview(ctx context.Context, c dbConn, d *scnDef, q scnRequest) (*scnPreview, error) {
	asOf, _ := q.asOf()
	s, factor, err := estimateScenario(d, c.Engine, q, asOf, 5)
	if err != nil {
		return nil, err
	}
	p := &scnPreview{Scenario: d.Name, Database: q.Database, Engine: c.Engine, Scale: q.Scale,
		DDL: d.ddlText(c.Engine, boolOr(q.ForeignKeys, true), boolOr(q.Indexes, true), q.EnumTypes)}
	for _, t := range d.Tables {
		n := s.counts[t.Name]
		if !t.Fixed {
			n = int64(math.Round(float64(n) * factor))
		}
		var cols []string
		for _, col := range t.Columns {
			cols = append(cols, col.Name)
		}
		p.Tables = append(p.Tables, scnPreviewTab{Name: t.Name, Rows: n, Columns: cols, Sample: s.sample[t.Name], Fill: t.Rows})
		p.TotalRows += n
		if s.counts[t.Name] > 0 {
			p.EstimatedBytes += int64(float64(s.bytes[t.Name]) / float64(s.counts[t.Name]) * float64(n) * 1.6)
		}
	}
	p.Target, _ = a.scnTarget(ctx, c, q.Database)
	for _, qq := range d.Queries {
		if sql := qq.forEngine(c.Engine); sql != "" && c.Engine != "mongodb" {
			p.Queries = append(p.Queries, map[string]any{"name": qq.Name, "sql": sql})
		}
	}
	return p, nil
}

// handleScenarios lists the scenarios with their tables and row counts at scale 1.
func (a *App) handleScenarios(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	builtin, err := builtinScenarios()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	// The built-in ones once; the user's own each time, since they come and go.
	scnSummaryOnce.Do(func() { scnSummary, scnSummaryErr = scenarioSummaries(builtin) })
	if scnSummaryErr != nil {
		writeErr(w, http.StatusInternalServerError, scnSummaryErr.Error())
		return
	}
	user, problems := userScenarios(builtin)
	for _, p := range problems {
		log.Printf("scenario folder: %s", p)
	}
	mine, err := scenarioSummaries(user)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, append(append([]map[string]any{}, scnSummary...), mine...))
}

// handleImportScenario keeps a scenario defined in YAML alone in the user's scenario folder.
func (a *App) handleImportScenario(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20+1))
	if err != nil || len(b) == 0 || len(b) > 1<<20 {
		writeErr(w, http.StatusBadRequest, "the scenario is missing or larger than 1 MiB")
		return
	}
	d, err := saveUserScenario(b, r.URL.Query().Get("replace") == "1")
	if err != nil {
		writeDGErr(w, err)
		return
	}
	sum, err := scenarioSummaries([]*scnDef{d})
	if err != nil {
		writeDGErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sum[0])
}

// handleDeleteScenario removes one of the user's scenarios (never a built-in one).
func (a *App) handleDeleteScenario(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if err := deleteUserScenario(r.PathValue("name")); err != nil {
		writeDGErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": r.PathValue("name")})
}

var (
	scnSummaryOnce sync.Once
	scnSummary     []map[string]any
	scnSummaryErr  error
)

// scenarioSummaries describes each scenario with its row counts at scale 1.
func scenarioSummaries(defs []*scnDef) ([]map[string]any, error) {
	out := []map[string]any{}
	for _, d := range defs {
		s, _, err := estimateScenario(d, "postgres", scnRequest{Scale: 1, Seed: 1}, time.Now().UTC(), 0)
		if err != nil {
			return nil, err
		}
		var tables []map[string]any
		var total int64
		for _, t := range d.Tables {
			tables = append(tables, map[string]any{"name": t.Name, "rows": s.counts[t.Name], "fill": t.Rows, "fixed": t.Fixed})
			total += s.counts[t.Name]
		}
		var rels []map[string]string
		for _, t := range d.Tables {
			for _, c := range t.Columns {
				if c.base == "ref" {
					rt, _, _ := strings.Cut(c.Ref, ".")
					rels = append(rels, map[string]string{"from": t.Name, "column": c.Name, "to": rt})
				}
			}
		}
		out = append(out, map[string]any{"name": d.Name, "title": d.Title, "description": d.Description,
			"database": d.Database, "engines": d.Engines, "scale": d.Scale, "tables": tables,
			"rowsAtScale1": total, "relations": rels, "checks": len(d.Checks), "queries": len(d.Queries), "noAppend": d.NoAppend, "user": d.User})
	}
	return out, nil
}

// handleScenario returns one scenario's definition, with its DDL for an engine.
func (a *App) handleScenario(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	d, err := scenarioByName(r.PathValue("name"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	engine := r.URL.Query().Get("engine")
	switch engine {
	case "", "postgres":
		engine = "postgres"
	case "mysql", "mongodb":
	default:
		writeErr(w, http.StatusBadRequest, "engine must be mysql, postgres or mongodb")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": d.Name, "title": d.Title, "description": d.Description,
		"database": d.Database, "version": d.Version, "engines": d.Engines, "scale": d.Scale, "tables": d.Tables,
		"checks": d.Checks, "queries": d.Queries, "mongodb": d.MongoDB, "engine": engine, "ddl": d.ddlText(engine, true, true)})
}

func (a *App) handleScenarioPreview(w http.ResponseWriter, r *http.Request) {
	c, ok := a.loadDGNode(w, r)
	if !ok {
		return
	}
	var q scnRequest
	if err := decode(r, &q); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	d, err := scenarioByName(q.Scenario)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := d.runsOn(c.Engine); err != nil {
		writeDGErr(w, err)
		return
	}
	if err := q.normalize(d); err != nil {
		writeDGErr(w, err)
		return
	}
	p, err := a.buildScnPreview(r.Context(), c, d, q)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// checkTarget refuses a run that would overwrite something DBCanvas did not make.
func checkTarget(q scnRequest, t dgTarget) error {
	if q.Mode == "append" {
		if !t.Exists || t.Empty || t.Marker == nil || fmt.Sprint(t.Marker["scenario"]) != q.Scenario {
			return inputErr("rows can only be added to a %s data set the Data Generator made, and %s is not one", q.Scenario, q.Database)
		}
		return nil
	}
	if !t.Exists || t.Empty {
		return nil
	}
	if q.Mode != "recreate" {
		return inputErr("database %s already exists and is not empty: choose another name, or recreate it", q.Database)
	}
	if t.Marker == nil {
		return inputErr("database %s was not made by a Data Generator scenario, so it is not dropped: choose another name", q.Database)
	}
	if q.Confirm != q.Database {
		return inputErr("to drop and recreate %s, confirm with its name", q.Database)
	}
	return nil
}

func (a *App) handleScenarioRun(w http.ResponseWriter, r *http.Request) {
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return
	}
	nid := r.PathValue("nid")
	c, ok := a.dgConnFor(st, nid)
	if !ok {
		writeErr(w, http.StatusConflict, "node is not running, or is not a database the Data Generator can target")
		return
	}
	if err := a.refuseReadOnly(st, nid, c); err != nil {
		writeDGErr(w, err)
		return
	}
	var q scnRequest
	if err := decode(r, &q); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	d, err := scenarioByName(q.Scenario)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := d.runsOn(c.Engine); err != nil {
		writeDGErr(w, err)
		return
	}
	if err := q.normalize(d); err != nil {
		writeDGErr(w, err)
		return
	}
	t, err := a.scnTarget(r.Context(), c, q.Database)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := checkTarget(q, t); err != nil {
		writeDGErr(w, err)
		return
	}
	j := a.startScenario(st, nid, c, d, q, t)
	writeJSON(w, http.StatusOK, map[string]any{"jobId": j.ID})
}

// startScenario creates the job and starts it.
func (a *App) startScenario(st Stack, nid string, c dbConn, d *scnDef, q scnRequest, t dgTarget) *dgJob {
	j, ctx := a.newJob(newJobID(), st, nid, c.Engine, "scenario", q)
	asOf, _ := q.asOf()
	if q.Mode == "append" {
		// The rows join the data set's own timeline.
		if at, err := time.Parse(time.RFC3339, fmt.Sprint(t.Marker["asOf"])); err == nil {
			asOf = at.UTC()
		}
	}
	if q.Seed == 0 {
		q.Seed = time.Now().UnixNano() & (1<<53 - 1)
	}
	j.Database, j.Table, j.Seed = q.Database, d.Name, q.Seed
	// Progress per table, from the counts at scale 1 (exact once the rows are generated).
	est, factor, err := estimateScenario(d, c.Engine, q, asOf, 0)
	for _, tb := range d.Tables {
		n := int64(0)
		if err == nil {
			n = est.counts[tb.Name]
			if !tb.Fixed {
				n = int64(math.Round(float64(n) * factor))
			} else if q.Mode == "append" {
				n = 0
			}
		}
		j.Tables = append(j.Tables, &dgJobTable{Name: tb.Name, Status: "queued", Total: n})
		j.Total += n
	}
	go a.runScenario(ctx, c, d, q, t, asOf, j)
	return j
}

func (a *App) runScenario(ctx context.Context, c dbConn, d *scnDef, q scnRequest, t dgTarget, asOf time.Time, job *dgJob) {
	defer a.finishJob(job)
	defer func() {
		if rec := recover(); rec != nil {
			job.fail(fmt.Sprintf("internal error: %v", rec))
		}
	}()
	tables := map[string]*dgJobTable{}
	var hyperNote string // what became of the hypertables, for the message
	for _, jt := range job.Tables {
		tables[jt.Name] = jt
		jt.Status = "running"
	}
	setAll := func(st string) {
		job.mu.Lock()
		for _, jt := range job.Tables {
			if jt.Status == "running" || jt.Status == "queued" {
				jt.Status = st
			}
		}
		job.mu.Unlock()
	}
	fail := func(phase string, err error) {
		if job.isStopped() {
			return
		}
		setAll("error")
		msg := phase + ": " + err.Error()
		if q.Mode == "append" && job.snapshot().Inserted > 0 {
			msg += " (the rows added so far stay, and the foreign keys may be off: recreate the data set)"
		}
		job.fail(msg)
	}

	adding := q.Mode == "append"
	skip := map[string]bool{}
	if adding {
		for _, tb := range d.Tables {
			skip[tb.Name] = tb.Fixed
		}
	}
	if t.Exists && !t.Empty && !adding {
		job.setPhase("dropping the old data set")
		if err := a.dropDatabase(ctx, c, q.Database); err != nil {
			fail("dropping "+q.Database, err)
			return
		}
	}
	job.setPhase("creating the database")
	var gen *scnGen
	switch c.Engine {
	case "mongodb":
		client, closer, err := a.mongoClientFor(ctx, c)
		if err != nil {
			fail("connecting", err)
			return
		}
		defer closer()
		db := client.Database(q.Database)
		sink := newMongoSink(ctx, d, asOf, db, q.Batch, q.Threads, job, tables)
		before := map[string]int64{}
		var bases map[string]int64
		if adding {
			job.setPhase("reading the data set")
			var err error
			if bases, before, err = mongoBases(ctx, d, db, sink); err != nil {
				fail("reading "+q.Database, err)
				return
			}
			sink.skip = skip
		}
		job.setPhase("generating and inserting rows")
		gen = newScnGen(d, q.Seed, asOf, q.Scale, sink, ctx)
		for k, v := range bases {
			gen.base[k] = v
		}
		if err := gen.run(); err != nil {
			fail("loading", err)
			return
		}
		a.syncTotals(job, gen)
		job.setPhase("setting the deferred references")
		for _, df := range gen.defers {
			tb := d.byName[df.table]
			col := tb.Columns[tb.colIdx[df.col]]
			coll := df.table
			for _, mc := range d.MongoDB.Collections {
				if mc.From == df.table {
					coll = mc.Name
				}
			}
			if _, err := db.Collection(coll).UpdateOne(ctx, bson.M{"_id": scnOID(asOf, tb.idx, df.id)},
				bson.M{"$set": bson.M{df.col: d.mongoVal(asOf, col, df.val)}}); err != nil {
				fail("setting "+df.table+"."+df.col, err)
				return
			}
		}
		if boolOr(q.Indexes, true) && !adding {
			job.setPhase("creating indexes")
			for _, ix := range d.MongoDB.Indexes {
				keys := bson.D{}
				for _, k := range ix.Keys {
					f, dir, _ := strings.Cut(k, ":")
					n, _ := strconv.Atoi(dir)
					if n == 0 {
						n = 1
					}
					keys = append(keys, bson.E{Key: f, Value: n})
				}
				if _, err := db.Collection(ix.Collection).Indexes().CreateOne(ctx, mongo.IndexModel{Keys: keys, Options: options.Index().SetUnique(ix.Unique)}); err != nil {
					fail("indexing "+ix.Collection, err)
					return
				}
			}
		}
		if adding {
			// The marker stays: it describes the data set, which keeps its as-of time.
		} else if _, err := db.Collection(scnMarker).InsertOne(ctx, bson.M{"scenario": d.Name, "version": d.Version, "scale": strconv.FormatFloat(q.Scale, 'f', -1, 64),
			"seed": q.Seed, "asOf": primitive.NewDateTimeFromTime(asOf), "createdAt": primitive.NewDateTimeFromTime(time.Now()), "jobId": job.ID}); err != nil {
			fail("writing the marker", err)
			return
		}
		if boolOr(q.Verify, true) {
			job.setPhase("checking")
			for _, mc := range d.MongoDB.Collections {
				n, err := db.Collection(mc.Name).CountDocuments(ctx, bson.M{})
				want := before[mc.Name] + gen.counts[mc.From]
				if skip[mc.From] {
					want = before[mc.Name]
				}
				res := dgCheckResult{Name: fmt.Sprintf("%s holds one document per %s row", mc.Name, mc.From), Passed: err == nil && n == want}
				if err != nil {
					res.Error = err.Error()
				} else if n != want {
					res.Rows = int64(math.Abs(float64(n - want)))
				}
				job.mu.Lock()
				job.Checks = append(job.Checks, res)
				job.mu.Unlock()
			}
		}
	default:
		if err := a.createSQLDatabase(ctx, c, q.Database); err != nil {
			fail("creating "+q.Database, err)
			return
		}
		var bases map[string]int64
		if adding {
			job.setPhase("reading the data set")
			var err error
			if bases, err = a.sqlBases(ctx, c, d, q.Database); err != nil {
				fail("reading "+q.Database, errors.New(cleanDBErr(err.Error())))
				return
			}
			// Rows go in out of order across workers: the foreign keys come off for the load,
			// and adding them back afterwards checks every row, old and new.
			have, err := a.sqlForeignKeyNames(ctx, c, q.Database)
			if err != nil {
				fail("reading "+q.Database, errors.New(cleanDBErr(err.Error())))
				return
			}
			if drops := d.dropForeignKeys(c.Engine, have); len(drops) > 0 {
				job.setPhase("removing foreign keys for the load")
				if err := a.execSQL(ctx, c, q.Database, strings.Join(drops, "\n")); err != nil {
					fail("removing foreign keys", errors.New(cleanDBErr(err.Error())))
					return
				}
				q.hadFKs = true
			}
		} else {
			job.setPhase("creating tables")
			script := strings.Join(d.createTables(c.Engine, q.EnumTypes), "\n") + "\n" + markerDDL(c.Engine)
			if err := a.execSQL(ctx, c, q.Database, script); err != nil {
				fail("creating tables", errors.New(cleanDBErr(err.Error())))
				return
			}
		}
		if hs := d.hypertables(); c.Engine == "postgres" && len(hs) > 0 && !adding {
			job.setPhase("making hypertables")
			msg, err := a.makeHypertables(ctx, c, d, q.Database)
			if err != nil {
				fail("making hypertables", errors.New(cleanDBErr(err.Error())))
				return
			}
			hyperNote = msg
		}
		job.setPhase("generating and inserting rows")
		sink := newSQLSink(ctx, a, c, q.Database, q.Batch, q.Threads, job, tables)
		sink.skip = skip
		gen = newScnGen(d, q.Seed, asOf, q.Scale, sink, ctx)
		for k, v := range bases {
			gen.base[k] = v
		}
		if err := gen.run(); err != nil {
			fail("loading", err)
			return
		}
		a.syncTotals(job, gen)
		if err := a.scnAfterLoad(ctx, c, d, q, asOf, gen, job); err != nil {
			fail(job.snapshot().Phase, err)
			return
		}
	}
	setAll("done")
	job.setPhase("")
	if hyperNote != "" {
		job.mu.Lock()
		if job.Message == "" {
			job.Message = hyperNote
		}
		job.mu.Unlock()
	}
}

// makeHypertables turns the scenario's time series into TimescaleDB hypertables while they
// are still empty, where the extension is installed and preloaded; elsewhere they stay plain
// tables. It returns what it did, for the job's message.
func (a *App) makeHypertables(ctx context.Context, c dbConn, d *scnDef, db string) (string, error) {
	var names []string
	for _, t := range d.Tables {
		if t.Hypertable != nil {
			names = append(names, t.Name)
		}
	}
	var ok bool
	if err := a.queryJSON(ctx, c, db, `SELECT to_json(EXISTS (SELECT 1 FROM pg_available_extensions WHERE name = 'timescaledb')
		AND current_setting('shared_preload_libraries') LIKE '%timescaledb%')`, &ok); err != nil {
		return "", err
	}
	if !ok {
		return fmt.Sprintf("TimescaleDB is not installed on this server, so %s stays a plain table", strings.Join(names, ", ")), nil
	}
	script := "CREATE EXTENSION IF NOT EXISTS timescaledb;\n" + strings.Join(d.hypertables(), "\n")
	if err := a.execSQL(ctx, c, db, script); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s is a TimescaleDB hypertable", strings.Join(names, ", ")), nil
}

// syncTotals replaces the estimated totals with the rows actually generated.
func (a *App) syncTotals(job *dgJob, g *scnGen) {
	job.mu.Lock()
	defer job.mu.Unlock()
	var total int64
	for _, jt := range job.Tables {
		jt.Total = g.counts[jt.Name]
		total += jt.Total
	}
	job.Total = total
}

// createSQLDatabase creates the target database.
func (a *App) createSQLDatabase(ctx context.Context, c dbConn, db string) error {
	if c.Engine == "mysql" {
		return a.execSQL(ctx, c, "mysql", "CREATE DATABASE IF NOT EXISTS "+qIdent("mysql", db)+" CHARACTER SET utf8mb4;")
	}
	var have []string
	if err := a.queryJSON(ctx, c, "postgres", `SELECT COALESCE(json_agg(datname),'[]') FROM pg_database WHERE datname=`+sqlLit(db), &have); err != nil {
		return err
	}
	if len(have) > 0 {
		return nil
	}
	return a.execSQL(ctx, c, "postgres", "CREATE DATABASE "+qIdent("postgres", db)+";")
}

// scnAfterLoad is the SQL work after the rows are in: deferred references, sequences,
// foreign keys, indexes, the marker, statistics and the checks.
func (a *App) scnAfterLoad(ctx context.Context, c dbConn, d *scnDef, q scnRequest, asOf time.Time, g *scnGen, job *dgJob) error {
	db := q.Database
	exec := func(stmts []string) error {
		for _, s := range stmts {
			if err := a.execSQL(ctx, c, db, s); err != nil {
				return errors.New(cleanDBErr(err.Error()))
			}
		}
		return nil
	}
	job.setPhase("setting the deferred references")
	byTable := map[string][]scnDeferred{}
	for _, df := range g.defers {
		byTable[df.table+"\x00"+df.col] = append(byTable[df.table+"\x00"+df.col], df)
	}
	for _, dfs := range byTable {
		tb := d.byName[dfs[0].table]
		col := tb.Columns[tb.colIdx[dfs[0].col]]
		for start := 0; start < len(dfs); start += 1000 {
			part := dfs[start:min(start+1000, len(dfs))]
			var cases, ids []string
			for _, df := range part {
				cases = append(cases, fmt.Sprintf("WHEN %d THEN %s", df.id, sqlValue(c.Engine, col, df.val)))
				ids = append(ids, strconv.FormatInt(df.id, 10))
			}
			stmt := fmt.Sprintf("UPDATE %s SET %s = CASE %s %s END WHERE %s IN (%s);", qIdent(c.Engine, tb.Name), qIdent(c.Engine, col.Name),
				qIdent(c.Engine, "id"), strings.Join(cases, " "), qIdent(c.Engine, "id"), strings.Join(ids, ","))
			if err := exec([]string{stmt}); err != nil {
				return err
			}
		}
	}
	if c.Engine == "postgres" {
		job.setPhase("advancing the id sequences")
		var stmts []string
		for _, t := range d.Tables {
			if t.hasID {
				stmts = append(stmts, fmt.Sprintf(`SELECT setval(pg_get_serial_sequence(%s, 'id'), GREATEST(COALESCE(MAX(id), 0), 1), COALESCE(MAX(id), 0) > 0) FROM %s;`,
					sqlLit(qIdent("postgres", t.Name)), qIdent("postgres", t.Name)))
			}
		}
		if err := exec([]string{strings.Join(stmts, "\n")}); err != nil {
			return err
		}
	}
	adding := q.Mode == "append"
	if (!adding && boolOr(q.ForeignKeys, true)) || q.hadFKs {
		job.setPhase("adding foreign keys")
		if err := exec(d.foreignKeys(c.Engine)); err != nil {
			return err
		}
	}
	if boolOr(q.Indexes, true) && !adding {
		job.setPhase("creating indexes")
		if err := exec(d.secondaryIndexes(c.Engine)); err != nil {
			return err
		}
	}
	if !adding { // when rows are added, the marker stays: the data set keeps its as-of time
		job.setPhase("writing the marker")
		marker := fmt.Sprintf("INSERT INTO %s VALUES (1, %s, %d, %s, %d, %s, %s, %s);", qIdent(c.Engine, scnMarker), sqlLitFor(c.Engine, d.Name), d.Version,
			sqlLitFor(c.Engine, strconv.FormatFloat(q.Scale, 'f', -1, 64)), q.Seed,
			sqlValue(c.Engine, &scnCol{base: "timestamp"}, asOf), sqlValue(c.Engine, &scnCol{base: "timestamp"}, time.Now().UTC().Truncate(time.Second)), sqlLitFor(c.Engine, job.ID))
		if err := exec([]string{marker}); err != nil {
			return err
		}
	}
	job.setPhase("analyzing")
	if c.Engine == "mysql" {
		var names []string
		for _, t := range d.Tables {
			names = append(names, qIdent("mysql", t.Name))
		}
		exec([]string{"ANALYZE TABLE " + strings.Join(names, ", ") + ";"})
	} else {
		exec([]string{"ANALYZE;"})
	}
	if boolOr(q.Verify, true) {
		job.setPhase("checking")
		for _, ck := range d.Checks {
			sql := ck.forEngine(c.Engine)
			if sql == "" {
				continue
			}
			var n []int64
			var qq string
			if c.Engine == "mysql" {
				qq = "SELECT JSON_ARRAY((SELECT COUNT(*) FROM (" + sql + ") x))"
			} else {
				qq = "SELECT json_build_array((SELECT count(*) FROM (" + sql + ") x))"
			}
			res := dgCheckResult{Name: ck.Name}
			if err := a.queryJSON(ctx, c, db, qq, &n); err != nil {
				res.Error = cleanDBErr(err.Error())
			} else if len(n) == 1 {
				res.Rows = n[0]
				res.Passed = n[0] == 0
			}
			job.mu.Lock()
			job.Checks = append(job.Checks, res)
			job.mu.Unlock()
		}
	}
	return nil
}

// ------------------------------------------------------------- data sets on a node

// handleDataSets lists the databases on a node that a scenario made, with their markers.
func (a *App) handleDataSets(w http.ResponseWriter, r *http.Request) {
	c, ok := a.loadDGNode(w, r)
	if !ok {
		return
	}
	dbs, err := a.dgDatabases(r.Context(), c)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := []map[string]any{}
	for _, db := range dbs {
		if m, _ := a.readMarker(r.Context(), c, db); m != nil {
			m["database"] = db
			out = append(out, m)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// handleDataSetDrop drops a database a scenario made. One without the marker is refused,
// whatever its name.
func (a *App) handleDataSetDrop(w http.ResponseWriter, r *http.Request) {
	c, ok := a.loadDGNode(w, r)
	if !ok {
		return
	}
	db := r.PathValue("db")
	if !nameOK(db) {
		writeErr(w, http.StatusBadRequest, "invalid database name")
		return
	}
	if r.URL.Query().Get("confirm") != db {
		writeErr(w, http.StatusBadRequest, "confirm with ?confirm= and the database's name")
		return
	}
	if t, err := a.scnTarget(r.Context(), c, db); err == nil && !t.Exists {
		writeErr(w, http.StatusNotFound, fmt.Sprintf("there is no database %s on this node", db))
		return
	}
	m, _ := a.readMarker(r.Context(), c, db)
	if m == nil {
		writeErr(w, http.StatusConflict, fmt.Sprintf("%s was not made by a Data Generator scenario, so it is not dropped", db))
		return
	}
	if err := a.dropDatabase(r.Context(), c, db); err != nil {
		writeErr(w, http.StatusInternalServerError, cleanDBErr(err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"dropped": db})
}

// sqlBases reads where each table's ids stand, so added rows continue from there.
func (a *App) sqlBases(ctx context.Context, c dbConn, d *scnDef, db string) (map[string]int64, error) {
	var parts []string
	for _, t := range d.Tables {
		if t.hasID && !t.Fixed {
			parts = append(parts, fmt.Sprintf("%s, (SELECT COALESCE(MAX(%s), 0) FROM %s)", sqlLitFor(c.Engine, t.Name), qIdent(c.Engine, "id"), qIdent(c.Engine, t.Name)))
		}
	}
	out := map[string]int64{}
	if len(parts) == 0 {
		return out, nil
	}
	fn := "json_build_object("
	if c.Engine == "mysql" {
		fn = "JSON_OBJECT("
	}
	err := a.queryJSON(ctx, c, db, "SELECT "+fn+strings.Join(parts, ", ")+")", &out)
	return out, err
}

// sqlForeignKeyNames lists the foreign keys in the database.
func (a *App) sqlForeignKeyNames(ctx context.Context, c dbConn, db string) (map[string]bool, error) {
	var names []string
	q := `SELECT COALESCE(json_agg(conname), '[]') FROM pg_constraint WHERE contype = 'f' AND connamespace = 'public'::regnamespace`
	if c.Engine == "mysql" {
		q = "SELECT COALESCE(JSON_ARRAYAGG(CONSTRAINT_NAME), JSON_ARRAY()) FROM information_schema.TABLE_CONSTRAINTS WHERE CONSTRAINT_TYPE = 'FOREIGN KEY' AND TABLE_SCHEMA = " + sqlLitFor(c.Engine, db)
	}
	if err := a.queryJSON(ctx, c, db, q, &names); err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for _, n := range names {
		have[n] = true
	}
	return have, nil
}

// mongoBases reads where each table's ids stand in an existing data set, and how many
// documents each collection holds. Ids sit in the ObjectIds (scnOID): the highest _id of a
// table's collection, or of the documents embedded from it, carries its highest id.
func mongoBases(ctx context.Context, d *scnDef, db *mongo.Database, sink *mongoSink) (map[string]int64, map[string]int64, error) {
	bases, counts := map[string]int64{}, map[string]int64{}
	idOf := func(v any) int64 {
		o, ok := v.(primitive.ObjectID)
		if !ok {
			return 0
		}
		var b [8]byte
		copy(b[1:], o[5:])
		return int64(binary.BigEndian.Uint64(b[:]))
	}
	for _, mc := range d.MongoDB.Collections {
		coll := db.Collection(mc.Name)
		n, err := coll.CountDocuments(ctx, bson.M{})
		if err != nil {
			return nil, nil, err
		}
		counts[mc.Name] = n
		var top bson.M
		if err := coll.FindOne(ctx, bson.M{}, options.FindOne().SetSort(bson.D{{Key: "_id", Value: -1}}).SetProjection(bson.M{"_id": 1})).Decode(&top); err == nil {
			if t := d.byName[mc.From]; t.hasID {
				bases[t.Name] = idOf(top["_id"])
			} else {
				sink.counter[t.Name] = idOf(top["_id"]) // documents of a table without ids are numbered
			}
		}
		for _, e := range mc.Embed {
			if !d.byName[e.Table].hasID {
				continue
			}
			cur, err := coll.Aggregate(ctx, mongo.Pipeline{
				{{Key: "$unwind", Value: "$" + e.As}},
				{{Key: "$group", Value: bson.M{"_id": nil, "m": bson.M{"$max": "$" + e.As + "._id"}}}},
			})
			if err != nil {
				return nil, nil, err
			}
			var res []bson.M
			if err := cur.All(ctx, &res); err != nil {
				return nil, nil, err
			}
			if len(res) > 0 {
				bases[e.Table] = idOf(res[0]["m"])
			}
		}
	}
	for _, t := range d.Tables {
		if t.Fixed {
			delete(bases, t.Name) // not written again: their ids stay
		}
	}
	return bases, counts, nil
}
