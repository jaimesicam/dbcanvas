package main

// Database Explorer — query history and saved queries.
//
// Both live in DBCanvas's own SQLite, per user, and both record what was run and
// never what it was run as. There is no credential in either table and no column
// that could hold one: a history row names a connection by its id and by the label
// the tree showed, so re-running an entry re-resolves the connection through the same
// authorization path as any other request. An entry that outlives its stack simply
// stops resolving, which is the correct behaviour rather than a bug — the alternative
// would be a history that remembered how to reach a database after the permission to
// do so had gone.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// dexHistoryKeep is how many entries are kept beside the pinned ones. Old ones are pruned on
// write, so the table cannot grow without bound on a long-lived installation.
const dexHistoryKeep = 2000

type dexHistoryEntry struct {
	ID           int64   `json:"id"`
	At           string  `json:"at"`
	ConnectionID string  `json:"connectionId"`
	Connection   string  `json:"connection"`
	Engine       string  `json:"engine"`
	Database     string  `json:"database"`
	Schema       string  `json:"schema,omitempty"`
	Statement    string  `json:"statement"`
	DurationMs   float64 `json:"durationMs"`
	RowCount     int     `json:"rowCount"`
	AffectedRows int64   `json:"affectedRows"`
	Success      bool    `json:"success"`
	Error        string  `json:"error,omitempty"`
	Pinned       bool    `json:"pinned,omitempty"`
	// Digest is the statement with its values taken out: the runs of one statement share it.
	Digest string `json:"digest,omitempty"`
	// FirstRow is the first row of the last result, column and value, cut to be read in a list.
	FirstRow []dexHistoryCell `json:"firstRow,omitempty"`
	// Cost is what the run cost as it was measured, when it was (dexResult.Extra).
	Cost json.RawMessage `json:"cost,omitempty"`
	// Masked: a password was masked when this was kept, so it cannot be run as it is.
	Masked bool `json:"masked,omitempty"`
}

type dexHistoryCell struct {
	Name  string  `json:"name"`
	Value *string `json:"value"` // null for NULL
}

// dexHistoryFilter is what a search asks for; the zero value is everything.
type dexHistoryFilter struct {
	Text, Engine, Connection string
	Failed, Pinned           bool
	SlowMs                   float64 // at least this long
	Since                    string  // RFC3339
	Digest                   string
	Limit                    int
}

type dexSavedQuery struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Engine      string `json:"engine"`
	Statement   string `json:"statement"`
	Description string `json:"description,omitempty"`
	Database    string `json:"database,omitempty"`
	Schema      string `json:"schema,omitempty"`
	// Folder is a path of names with / between them; "" is none.
	Folder string `json:"folder,omitempty"`
	// Params and ParamTypes are the values of the statement's :name parameters, which a tab opened
	// from it starts with.
	Params     json.RawMessage `json:"params,omitempty"`
	ParamTypes json.RawMessage `json:"paramTypes,omitempty"`
	CreatedAt  string          `json:"createdAt"`
}

// dexEnsureTables creates the two tables. It runs on first use rather than in
// OpenStore so that this feature adds nothing to the startup path of an installation
// that never opens it, and CREATE TABLE IF NOT EXISTS makes it idempotent.
//
// The "already done" flag is per *Store and not package-level, which matters even
// though production has exactly one store: a package-level flag makes the second
// store in a process (every test after the first) skip the creation the first one
// did, and then fail on a table that was never made in *its* database.
func (s *Store) dexEnsureTables() error {
	if s.dexReady.Load() {
		return nil
	}
	const schema = `
CREATE TABLE IF NOT EXISTS dex_history (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  at            TEXT NOT NULL,
  connection_id TEXT NOT NULL,   -- re-resolved on rerun; never a set of credentials
  connection    TEXT NOT NULL,   -- the label the tree showed, for reading the list
  engine        TEXT NOT NULL,
  database      TEXT,
  schema_name   TEXT,
  statement     TEXT NOT NULL,
  duration_ms   REAL NOT NULL DEFAULT 0,
  row_count     INTEGER NOT NULL DEFAULT 0,
  affected_rows INTEGER NOT NULL DEFAULT 0,
  success       INTEGER NOT NULL DEFAULT 1,
  error         TEXT
);
CREATE TABLE IF NOT EXISTS dex_saved (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  name        TEXT NOT NULL,
  engine      TEXT NOT NULL,
  statement   TEXT NOT NULL,
  description TEXT,
  database    TEXT,
  created_at  TEXT NOT NULL
);`
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}
	// Columns added since the table's first form.
	for _, c := range []string{"pinned INTEGER NOT NULL DEFAULT 0", "digest TEXT", "first_row TEXT", "cost TEXT"} {
		if _, err := s.db.Exec("ALTER TABLE dex_history ADD COLUMN " + c); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return err
		}
	}
	for _, c := range []string{"schema_name TEXT", "folder TEXT", "params TEXT", "param_types TEXT"} {
		if _, err := s.db.Exec("ALTER TABLE dex_saved ADD COLUMN " + c); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return err
		}
	}
	s.dexReady.Store(true)
	return nil
}

// dexMaxStatement bounds what is stored. A pasted statement can be megabytes, and a
// history list is for finding something again, not for archiving it.
const dexMaxStatement = 64 << 10

func (s *Store) DexAddHistory(e dexHistoryEntry) (int64, error) {
	if err := s.dexEnsureTables(); err != nil {
		return 0, err
	}
	stmt := dexMaskText(e.Engine, e.Statement)
	digest := dexDigest(e.Engine, stmt)
	if len(stmt) > dexMaxStatement {
		stmt = stmt[:dexMaxStatement] + "\n-- (truncated by DBCanvas for storage)"
	}
	var first any
	if len(e.FirstRow) > 0 {
		j, _ := json.Marshal(e.FirstRow)
		first = string(j)
	}
	res, err := s.db.Exec(`INSERT INTO dex_history
	  (at, connection_id, connection, engine, database, schema_name, statement,
	   duration_ms, row_count, affected_rows, success, error, digest, first_row, cost)
	  VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		time.Now().UTC().Format(time.RFC3339), e.ConnectionID, e.Connection, e.Engine,
		e.Database, e.Schema, stmt, e.DurationMs, e.RowCount, e.AffectedRows,
		boolToInt(e.Success), nullIfEmpty(dexMaskText(e.Engine, e.Error)), dexCut(digest, 4096), first, nullIfEmpty(string(e.Cost)))
	if err != nil {
		return 0, err
	}
	// Prune to the retention limit, oldest first. A pinned entry stays until it is unpinned.
	s.db.Exec(`DELETE FROM dex_history WHERE pinned = 0 AND id NOT IN
	  (SELECT id FROM dex_history WHERE pinned = 0 ORDER BY id DESC LIMIT ?)`, dexHistoryKeep)
	return res.LastInsertId()
}

func dexCut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

func (s *Store) DexHistory(limit int) ([]dexHistoryEntry, error) {
	return s.DexHistorySearch(dexHistoryFilter{Limit: limit})
}

func (s *Store) DexHistorySearch(f dexHistoryFilter) ([]dexHistoryEntry, error) {
	if err := s.dexEnsureTables(); err != nil {
		return nil, err
	}
	if f.Limit <= 0 || f.Limit > dexHistoryKeep {
		f.Limit = 200
	}
	where, args := []string{"1 = 1"}, []any{}
	and := func(cond string, v ...any) { where, args = append(where, cond), append(args, v...) }
	for _, w := range strings.Fields(f.Text) {
		// instr, not LIKE: an underscore in a table's name is not a wildcard.
		and("instr(lower(statement || ' ' || connection || ' ' || COALESCE(database,'') || ' ' || COALESCE(error,'')), ?) > 0", strings.ToLower(w))
	}
	if f.Engine != "" {
		and("engine = ?", f.Engine)
	}
	if f.Connection != "" {
		and("connection_id = ?", f.Connection)
	}
	if f.Digest != "" {
		and("digest = ?", f.Digest)
	}
	if f.Since != "" {
		and("at >= ?", f.Since)
	}
	if f.SlowMs > 0 {
		and("duration_ms >= ?", f.SlowMs)
	}
	if f.Failed {
		and("success = 0")
	}
	if f.Pinned {
		and("pinned = 1")
	}
	rows, err := s.db.Query(`SELECT id, at, connection_id, connection, engine,
	    COALESCE(database,''), COALESCE(schema_name,''), statement, duration_ms,
	    row_count, affected_rows, success, COALESCE(error,''), pinned,
	    COALESCE(digest,''), COALESCE(first_row,''), COALESCE(cost,'')
	  FROM dex_history WHERE `+strings.Join(where, " AND ")+` ORDER BY id DESC LIMIT ?`, append(args, f.Limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dexHistoryEntry{}
	for rows.Next() {
		var e dexHistoryEntry
		var ok, pinned int
		var first, cost string
		if err := rows.Scan(&e.ID, &e.At, &e.ConnectionID, &e.Connection, &e.Engine,
			&e.Database, &e.Schema, &e.Statement, &e.DurationMs, &e.RowCount,
			&e.AffectedRows, &ok, &e.Error, &pinned, &e.Digest, &first, &cost); err != nil {
			return nil, err
		}
		e.Success, e.Pinned = ok != 0, pinned != 0
		if first != "" {
			json.Unmarshal([]byte(first), &e.FirstRow)
		}
		if cost != "" {
			e.Cost = json.RawMessage(cost)
		}
		// An entry from before statements were masked and grouped is read as if it had been.
		if e.Digest == "" {
			e.Statement, e.Error = dexMaskText(e.Engine, e.Statement), dexMaskText(e.Engine, e.Error)
			e.Digest = dexCut(dexDigest(e.Engine, e.Statement), 4096)
		}
		e.Masked = dexIsMasked(e.Statement)
		out = append(out, e)
	}
	return out, rows.Err()
}

// dexHistoryGroup is one statement and its runs.
type dexHistoryGroup struct {
	Digest string          `json:"digest"`
	Engine string          `json:"engine"`
	Last   dexHistoryEntry `json:"last"`
	Count  int             `json:"count"`
	Failed int             `json:"failed"`
	// The median, shortest and longest run that succeeded, in ms.
	MedianMs float64 `json:"medianMs"`
	MinMs    float64 `json:"minMs"`
	MaxMs    float64 `json:"maxMs"`
	// Trend is the last runs that succeeded, oldest first: what a fix did shows as a step.
	Trend []dexHistoryPoint `json:"trend"`
}

type dexHistoryPoint struct {
	ID int64   `json:"id"`
	At string  `json:"at"`
	Ms float64 `json:"ms"`
}

const dexHistoryTrend = 40

// dexGroupHistory groups entries, newest first, by statement. The groups come in the order of
// their newest run.
func dexGroupHistory(entries []dexHistoryEntry) []dexHistoryGroup {
	at := map[string]int{}
	out := []dexHistoryGroup{}
	ms := map[int][]float64{}
	for _, e := range entries {
		k := e.Engine + "\x00" + e.Digest
		i, ok := at[k]
		if !ok {
			i = len(out)
			at[k] = i
			out = append(out, dexHistoryGroup{Digest: e.Digest, Engine: e.Engine, Last: e, Trend: []dexHistoryPoint{}})
		}
		g := &out[i]
		g.Count++
		if !e.Success {
			g.Failed++
			continue
		}
		ms[i] = append(ms[i], e.DurationMs)
		if len(g.Trend) < dexHistoryTrend {
			g.Trend = append(g.Trend, dexHistoryPoint{e.ID, e.At, e.DurationMs})
		}
	}
	for i := range out {
		g, v := &out[i], ms[i]
		for a, b := 0, len(g.Trend)-1; a < b; a, b = a+1, b-1 {
			g.Trend[a], g.Trend[b] = g.Trend[b], g.Trend[a]
		}
		if n := len(v); n > 0 {
			sort.Float64s(v)
			g.MinMs, g.MaxMs, g.MedianMs = v[0], v[n-1], v[n/2]
			if n%2 == 0 {
				g.MedianMs = (v[n/2-1] + v[n/2]) / 2
			}
		}
	}
	return out
}

func (s *Store) DexPinHistory(id int64, pinned bool) error {
	if err := s.dexEnsureTables(); err != nil {
		return err
	}
	res, err := s.db.Exec("UPDATE dex_history SET pinned = ? WHERE id = ?", boolToInt(pinned), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) DexDeleteHistory(id int64) error {
	if err := s.dexEnsureTables(); err != nil {
		return err
	}
	_, err := s.db.Exec("DELETE FROM dex_history WHERE id = ?", id)
	return err
}

// DexClearHistory empties the list; what was pinned stays.
func (s *Store) DexClearHistory() error {
	if err := s.dexEnsureTables(); err != nil {
		return err
	}
	if _, err := s.db.Exec("DELETE FROM dex_history WHERE pinned = 0"); err != nil {
		return err
	}
	return s.DexParamsClear()
}

func (s *Store) DexSaveQuery(q dexSavedQuery) (dexSavedQuery, error) {
	if err := s.dexEnsureTables(); err != nil {
		return q, err
	}
	if q.ID != 0 { // change one that is there
		res, err := s.db.Exec(`UPDATE dex_saved SET name = ?, engine = ?, statement = ?, description = ?, database = ?, schema_name = ?, folder = ?,
		  params = ?, param_types = ? WHERE id = ?`, q.Name, q.Engine, q.Statement, q.Description, q.Database, q.Schema, q.Folder,
			nullIfEmpty(string(q.Params)), nullIfEmpty(string(q.ParamTypes)), q.ID)
		if err != nil {
			return q, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return q, sql.ErrNoRows
		}
		return q, s.db.QueryRow("SELECT created_at FROM dex_saved WHERE id = ?", q.ID).Scan(&q.CreatedAt)
	}
	q.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	res, err := s.db.Exec(`INSERT INTO dex_saved (name, engine, statement, description, database, schema_name, folder, params, param_types, created_at)
	  VALUES (?,?,?,?,?,?,?,?,?,?)`, q.Name, q.Engine, q.Statement, q.Description, q.Database, q.Schema, q.Folder,
		nullIfEmpty(string(q.Params)), nullIfEmpty(string(q.ParamTypes)), q.CreatedAt)
	if err != nil {
		return q, err
	}
	q.ID, _ = res.LastInsertId()
	return q, nil
}

func (s *Store) DexSavedQueries() ([]dexSavedQuery, error) {
	if err := s.dexEnsureTables(); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT id, name, engine, statement, COALESCE(description,''),
	  COALESCE(database,''), created_at, COALESCE(schema_name,''), COALESCE(folder,''), COALESCE(params,''), COALESCE(param_types,'')
	  FROM dex_saved ORDER BY COALESCE(folder,'') COLLATE NOCASE, name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dexSavedQuery{}
	for rows.Next() {
		var q dexSavedQuery
		var params, types string
		if err := rows.Scan(&q.ID, &q.Name, &q.Engine, &q.Statement, &q.Description, &q.Database, &q.CreatedAt, &q.Schema, &q.Folder, &params, &types); err != nil {
			return nil, err
		}
		if params != "" {
			q.Params = json.RawMessage(params)
		}
		if types != "" {
			q.ParamTypes = json.RawMessage(types)
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

func (s *Store) DexDeleteSaved(id int64) error {
	if err := s.dexEnsureTables(); err != nil {
		return err
	}
	_, err := s.db.Exec("DELETE FROM dex_saved WHERE id = ?", id)
	return err
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// dexRecordHistory writes one entry for a finished submission. It is best-effort: a
// history write that failed must not turn a successful query into an error response,
// because the result is the thing the user asked for.
func (a *App) dexRecordHistory(t dexTarget, req dexQueryRequest, res dexResult, statement string) {
	e := dexHistoryEntry{
		ConnectionID: t.Conn.ID, Connection: t.dexSummaryLine(), Engine: t.Conn.Engine,
		Database: req.Database, Schema: req.Schema, Statement: strings.TrimSpace(statement),
		DurationMs: res.DurationMs, Success: res.Error == nil,
	}
	for _, set := range res.Sets {
		e.RowCount += set.RowCount
		e.AffectedRows += set.AffectedRows
	}
	if res.Error != nil {
		e.Error = res.Error.Display
		if e.Error == "" {
			e.Error = res.Error.Message
		}
	}
	if e.Statement == "" {
		return
	}
	e.FirstRow = dexFirstRow(t.Conn.Engine, res)
	if c, ok := res.Extra["cost"]; ok {
		if j, err := json.Marshal(c); err == nil && len(j) <= 16<<10 {
			e.Cost = j
		}
	}
	a.store.DexAddHistory(e)
	a.store.DexParamsKeep(t.Conn.Engine, e.Statement, req.Params)
}

// dexStatementOf is what a submission is recorded as, per engine: the SQL for a SQL
// engine, the shell form for MongoDB, the command line for Valkey.
func dexStatementOf(req dexQueryRequest) string {
	if s := strings.TrimSpace(req.SQL); s != "" {
		return s
	}
	if s := strings.TrimSpace(req.Command); s != "" {
		return s
	}
	if req.Mongo.Collection != "" {
		if req.Mongo.Operation == "" && len(req.Mongo.Filter) == 0 && len(req.Mongo.Pipeline) == 0 {
			return "" // a key/collection open, not a statement anybody typed
		}
		return dexMongoStatement(req)
	}
	return ""
}

// dexFirstRow is the first row of a submission's last result that has one: at most 8 columns and
// 80 characters of each, with passwords masked.
func dexFirstRow(engine string, res dexResult) []dexHistoryCell {
	for i := len(res.Sets) - 1; i >= 0; i-- {
		set := res.Sets[i]
		if len(set.Rows) == 0 || len(set.Columns) == 0 || set.Kind == dexSetExplain {
			continue
		}
		one := dexResultSet{Columns: set.Columns, Rows: [][]any{append([]any{}, set.Rows[0]...)}}
		dexMaskSet(engine, &one)
		var out []dexHistoryCell
		for j, v := range one.Rows[0] {
			if j >= len(set.Columns) || j == 8 {
				break
			}
			c := dexHistoryCell{Name: set.Columns[j].Name}
			if v != nil {
				s := dexCut(dexCellText(v), 80)
				c.Value = &s
			}
			out = append(out, c)
		}
		return out
	}
	return nil
}

// ---------------------------------------------------------------- the page's own state

// dex_state holds what the page keeps between visits: its tabs, and the statements of notebooks
// whose file has a password masked. Sealed, because a statement as typed can hold a password.
const dexStateSchema = `
CREATE TABLE IF NOT EXISTS dex_state (
  key  TEXT PRIMARY KEY,
  data TEXT NOT NULL
);`

func (s *Store) DexState(key string) (string, error) {
	var v string
	err := s.db.QueryRow("SELECT data FROM dex_state WHERE key = ?", key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return s.openVal("dex_state.data:"+key, v)
}

// DexSetState stores a value; an empty one removes it.
func (s *Store) DexSetState(key, v string) error {
	if v == "" {
		_, err := s.db.Exec("DELETE FROM dex_state WHERE key = ?", key)
		return err
	}
	sealed, err := s.sealVal("dex_state.data:"+key, v)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO dex_state (key, data) VALUES (?, ?)
	  ON CONFLICT(key) DO UPDATE SET data = excluded.data`, key, sealed)
	return err
}

const (
	dexTabsMax      = 200 // of every window together
	dexTabsMaxBytes = 4 << 20
)

// dexKeptTab is a query tab as it comes back after a reload: where it was and what was written in
// it. There is no field for a result, a session or an armed connection, so none can be kept.
type dexKeptTab struct {
	// ID is the tab's own, given by the window that opened it, and Rev counts its changes: two
	// windows that hold the same tab are told apart by the rev each last read.
	ID           string          `json:"id"`
	Rev          int             `json:"rev"`
	Title        string          `json:"title"`
	ConnectionID string          `json:"connectionId"`
	RunAs        string          `json:"runAs,omitempty"` // without it a tab would come back as another account
	Database     string          `json:"database,omitempty"`
	Schema       string          `json:"schema,omitempty"`
	SQL          string          `json:"sql,omitempty"`
	Command      string          `json:"command,omitempty"`
	Mongo        json.RawMessage `json:"mongo,omitempty"`
	Params       json.RawMessage `json:"params,omitempty"`
	ParamTypes   json.RawMessage `json:"paramTypes,omitempty"`
	Limit        int             `json:"limit,omitempty"`
	View         string          `json:"view,omitempty"`
	RowsView     string          `json:"rowsView,omitempty"`
	// Pinned is the statement of a result kept beside the next one, not the result.
	Pinned string `json:"pinned,omitempty"`
	// Measure is Measure turned on, RowsOn "server" when the sort and the filter are the server's, and
	// SplitOf the id of the tab this one stands beside.
	Measure bool   `json:"measure,omitempty"`
	RowsOn  string `json:"rowsOn,omitempty"`
	SplitOf string `json:"splitOf,omitempty"`
}

// same: nothing a person would miss differs.
func (t dexKeptTab) same(o dexKeptTab) bool {
	t.ID, t.Rev, o.ID, o.Rev = "", 0, "", 0
	a, _ := json.Marshal(t)
	b, _ := json.Marshal(o)
	return string(a) == string(b)
}

type dexKeptTabs struct {
	Active int          `json:"active"`
	Tabs   []dexKeptTab `json:"tabs"`
}

var dexTabsMu sync.Mutex

// dexTabsRead is the kept tabs, each with an id: those kept before tabs had one are given it.
func (s *Store) dexTabsRead() (dexKeptTabs, error) {
	out := dexKeptTabs{Tabs: []dexKeptTab{}}
	v, err := s.DexState("tabs")
	if err != nil || v == "" {
		return out, err
	}
	json.Unmarshal([]byte(v), &out)
	named := true
	for i := range out.Tabs {
		if out.Tabs[i].ID == "" {
			out.Tabs[i].ID, named = "t"+randHex(8), false
		}
	}
	if !named {
		j, _ := json.Marshal(out)
		err = s.DexSetState("tabs", string(j))
	}
	return out, err
}

// dexTabsSave is what one window sends: the tabs it opened or changed since it last did, the ids of
// those it closed, and the id of the one in use.
type dexTabsSave struct {
	Active string       `json:"active"`
	Tabs   []dexKeptTab `json:"tabs"`
	Closed []string     `json:"closed"`
}

// dexTabsMerge puts a window's tabs into the kept ones and leaves the other windows' alone. A tab
// two windows changed is kept twice: both texts matter to somebody, and neither is dropped without
// a word. ids has the new id of each tab that became a copy, revs what each of the window's tabs is
// at now.
func dexTabsMerge(kept dexKeptTabs, in dexTabsSave) (out dexKeptTabs, revs map[string]int, ids map[string]string) {
	revs, ids = map[string]int{}, map[string]string{}
	at := map[string]int{}
	closed := map[string]bool{}
	for _, id := range in.Closed {
		closed[id] = true
	}
	for _, t := range kept.Tabs {
		if !closed[t.ID] {
			at[t.ID] = len(out.Tabs)
			out.Tabs = append(out.Tabs, t)
		}
	}
	for _, t := range in.Tabs {
		if t.ID == "" {
			continue
		}
		j, there := at[t.ID]
		switch {
		case there && out.Tabs[j].same(t):
			t.Rev = out.Tabs[j].Rev
		case there && out.Tabs[j].Rev != t.Rev:
			was := t.ID
			t.ID, t.Rev = "t"+randHex(8), 1
			ids[was] = t.ID
			at[t.ID] = len(out.Tabs)
			out.Tabs = append(out.Tabs, t)
		case there:
			t.Rev++
			out.Tabs[j] = t
		default:
			t.Rev = 1
			at[t.ID] = len(out.Tabs)
			out.Tabs = append(out.Tabs, t)
		}
		revs[t.ID] = t.Rev
	}
	out.Active = at[firstNonEmpty(ids[in.Active], in.Active)]
	if n := len(out.Tabs) - dexTabsMax; n > 0 { // the oldest go
		out.Tabs, out.Active = out.Tabs[n:], max(0, out.Active-n)
	}
	if out.Tabs == nil {
		out.Tabs = []dexKeptTab{}
	}
	return out, revs, ids
}

// GET /api/dbexplorer/tabs
func (a *App) handleDexTabs(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	dexTabsMu.Lock()
	defer dexTabsMu.Unlock()
	out, err := a.store.dexTabsRead()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not read the kept tabs")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// PUT /api/dbexplorer/tabs
func (a *App) handleDexSaveTabs(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var in dexTabsSave
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, dexTabsMaxBytes)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "the tabs are too large to keep, or do not read")
		return
	}
	dexTabsMu.Lock()
	defer dexTabsMu.Unlock()
	kept, err := a.store.dexTabsRead()
	out, revs, ids := dexTabsMerge(kept, in)
	if err == nil {
		j, _ := json.Marshal(out)
		err = a.store.DexSetState("tabs", string(j))
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not keep the tabs")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revs": revs, "copies": ids})
}

// ---------------------------------------------------------------- HTTP

func dexHistoryFilterOf(r *http.Request) dexHistoryFilter {
	q := r.URL.Query()
	f := dexHistoryFilter{Text: q.Get("q"), Engine: q.Get("engine"), Connection: q.Get("connection"),
		Failed: q.Get("failed") == "1", Pinned: q.Get("pinned") == "1", Since: q.Get("since"), Digest: q.Get("digest")}
	f.SlowMs, _ = strconv.ParseFloat(q.Get("slowMs"), 64)
	f.Limit, _ = strconv.Atoi(q.Get("limit"))
	return f
}

// GET /api/dbexplorer/history/groups
func (a *App) handleDexHistoryGroups(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	f := dexHistoryFilterOf(r)
	f.Limit = dexHistoryKeep
	list, err := a.store.DexHistorySearch(f)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not read the history")
		return
	}
	writeJSON(w, http.StatusOK, dexGroupHistory(list))
}

// POST /api/dbexplorer/history/{hid}/pin
func (a *App) handleDexPinHistory(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	id, err := strconv.ParseInt(r.PathValue("hid"), 10, 64)
	var in struct {
		Pinned bool `json:"pinned"`
	}
	if err != nil || decode(r, &in) != nil {
		writeErr(w, http.StatusBadRequest, "give a history entry's id and {\"pinned\": true} or false")
		return
	}
	switch err := a.store.DexPinHistory(id, in.Pinned); {
	case errors.Is(err, sql.ErrNoRows):
		writeErr(w, http.StatusNotFound, "that entry is no longer in the history")
	case err != nil:
		writeErr(w, http.StatusInternalServerError, "could not change the entry")
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"pinned": in.Pinned})
	}
}
