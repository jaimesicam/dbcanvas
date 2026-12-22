package main

// Database Explorer — what a run cost, repeats, measured plans and trying an index.
//
// Everything here that runs a statement more than once, adds load or changes something says so
// first: a call without "confirm" changes nothing and answers with what would happen ("ask").
// The work runs on the tab's own session, held for as long as it takes, or on one connection
// opened for the call where there is no session.
//
//	dexmeasure.go        routes, the held connection, repeat and sample
//	dexmeasure_cost.go   what one run cost
//	dexmeasure_plan.go   rows a write would touch, measured plans, what the optimizer knew
//	dexmeasure_index.go  trying an index
//	dexmeasure_try.go    trying a write in a transaction
//	dexmeasure_sql.go    reading a statement: its tables, its WHERE, its columns

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	dexRepeatMax  = 1000
	dexRepeatTime = 60 * time.Second
	dexMeasureTag = "dbcanvas-dex measure"
)

func dexMeasureRoutes() []apiRoute {
	return []apiRoute{
		{Method: "POST", Path: "/api/dbexplorer/repeat", Group: gExplorer, Handler: m((*App).handleDexRepeat),
			Summary: "Run a statement up to 1,000 times or 60 seconds, one after another, and return the first run and the minimum, median and p95 of the rest. A statement that writes needs \"confirm\"."},
		{Method: "POST", Path: "/api/dbexplorer/sample", Group: gExplorer, Handler: m((*App).handleDexSample), ReadOnly: true,
			Summary: "Run a read once for Watch: like a query, but not kept in the history and refused when it writes."},
		{Method: "POST", Path: "/api/dbexplorer/touch", Group: gExplorer, Handler: m((*App).handleDexTouch), ReadOnly: true,
			Summary: "How many rows an UPDATE, DELETE or INSERT ... SELECT would touch, from its plan. The statement is not run."},
		{Method: "POST", Path: "/api/dbexplorer/try", Group: gExplorer, Handler: m((*App).handleDexTry),
			Summary: "Run a write in a transaction on a session and return a sample of its rows before and after. The transaction stays open until the session runs COMMIT or ROLLBACK."},
		{Method: "GET", Path: "/api/dbexplorer/sessions/{ses}/holding", Group: gExplorer, Handler: m((*App).handleDexHolding),
			Summary: "What a session's open transaction is holding: locked rows and tables, as far as the server says."},
		{Method: "POST", Path: "/api/dbexplorer/plan/measure", Group: gExplorer, Handler: m((*App).handleDexPlanMeasure),
			Summary: "Run a statement and return its plan with the rows and time of each step. A write needs \"confirm\" and is rolled back."},
		{Method: "POST", Path: "/api/dbexplorer/plan/knew", Group: gExplorer, Handler: m((*App).handleDexPlanKnew),
			Summary: "What the optimizer knew about a statement's tables: row estimates, when statistics were gathered, index selectivity. With \"refresh\" the statistics are gathered again."},
		{Method: "POST", Path: "/api/dbexplorer/index/suggest", Group: gExplorer, Handler: m((*App).handleDexIndexSuggest), ReadOnly: true,
			Summary: "Indexes worth trying for a statement, from its conditions and order."},
		{Method: "POST", Path: "/api/dbexplorer/index/try", Group: gExplorer, Handler: m((*App).handleDexIndexTry),
			Summary: "Plan a statement with and without an index. The index is removed again, or with \"hold\" waits hidden for ten minutes for index/keep or index/drop. Without \"confirm\" it only says how the index would be made and what that costs on this topology."},
	}
}

type dexMeasureRequest struct {
	dexQueryRequest
	Runs     int      `json:"runs"`
	Confirm  bool     `json:"confirm"`
	Measured bool     `json:"measured"` // index/try: run the statement for both plans
	Refresh  bool     `json:"refresh"`  // plan/knew: gather statistics first
	Trace    bool     `json:"trace"`    // plan/knew: MySQL's optimizer trace
	Table    string   `json:"table"`
	TSchema  string   `json:"tableSchema"`
	Columns  []string `json:"columns"`
	Hint     dexHint  `json:"hint"`  // plan/hint
	Hold     bool     `json:"hold"`  // index/try: leave the index for index/keep or index/drop
	Local    bool     `json:"local"` // index/try, MySQL: leave it out of the binary log
	Tried    string   `json:"tried"` // index/keep, index/drop: what index/try answered
	Build    bool     `json:"build"` // index/keep: make an index that was only described
	Index    string   `json:"index"` // index/drop: one a try left behind
}

// dexMConn is the one connection a call here works on.
type dexMConn struct {
	a       *App
	t       dexTarget
	s       *dexSession // nil: the connection was opened for this call
	ad      dexAdapter
	req     dexMeasureRequest
	ro      bool            // read-only by policy and not armed
	asked   context.Context // the request's: a held session's own context outlives a cancel
	usedDB  bool
	queries []string // what was run beside the statement, for "Show the queries"
}

func dexErrf(engine, format string, args ...any) *dexError {
	msg := fmt.Sprintf(format, args...)
	return &dexError{Engine: engine, Code: "DBX_MEASURE", Message: msg, Display: msg}
}

// dexPinOnce pins one connection of an adapter that has none, so that a transaction or a session
// setting holds across the statements of one call. held is false where that cannot be done (a
// client run by exec, HTTP).
func dexPinOnce(ctx context.Context, ad dexAdapter, database string) (release func(), held bool, err error) {
	release = func() {}
	switch x := ad.(type) {
	case *dexMySQLAdapter:
		if x.pin == nil {
			c, err := x.db.Conn(ctx)
			if err != nil {
				return release, false, dexMySQLError(err, ctx)
			}
			x.pin = c
			release = func() { c.Close(); x.pin = nil }
		}
		return release, true, nil
	case *dexPGAdapter:
		n, ok := x.t.(*dexPGNet)
		if !ok {
			return release, false, nil
		}
		if n.pin == nil {
			db := x.db(database)
			pool, err := n.pool(db)
			if err != nil {
				return release, false, dexPGError(err, ctx)
			}
			c, err := pool.Conn(ctx)
			if err != nil {
				return release, false, dexPGError(err, ctx)
			}
			n.pin, n.pinDB = c, db
			release = func() { c.Close(); n.pin = nil }
		}
		return release, true, nil
	}
	return release, false, nil
}

func dexPinned(ad dexAdapter) *sql.Conn {
	switch x := ad.(type) {
	case *dexMySQLAdapter:
		return x.pin
	case *dexPGAdapter:
		if n, ok := x.t.(*dexPGNet); ok {
			return n.pin
		}
	}
	return nil
}

// q runs one statement of our own on the connection.
func (c *dexMConn) q(ctx context.Context, stmt string) (dexResultSet, *dexError) {
	return c.run(ctx, stmt, 5000, true)
}

func (c *dexMConn) run(ctx context.Context, stmt string, limit int, own bool) (dexResultSet, *dexError) {
	tag := dexMeasureTag
	if own {
		c.queries = append(c.queries, stmt)
	} else if c.s != nil {
		tag = "dbcanvas-dex-" + c.s.ID
	}
	if my, ok := c.ad.(*dexMySQLAdapter); ok && my.pin != nil {
		if db := strings.TrimSpace(c.req.Database); db != "" && !c.usedDB {
			if _, err := my.pin.ExecContext(ctx, "USE "+dexQuoteIdent(dexMySQL, db)); err != nil {
				return dexResultSet{}, dexMySQLError(err, ctx)
			}
			c.usedDB = true
		}
		return dexMySQLRun(ctx, my.pin, dexTagged(stmt, tag), limit)
	}
	if pg, ok := c.ad.(*dexPGAdapter); ok {
		return pg.t.exec(ctx, pg.db(c.req.Database), dexTagged(stmt, tag), limit)
	}
	return dexResultSet{}, dexErrf(c.t.Conn.Engine, "this engine has no SQL to run")
}

// one is the first row of a query of our own, nil when there is none or it failed.
func (c *dexMConn) one(ctx context.Context, stmt string) []any {
	set, err := c.q(ctx, stmt)
	if err != nil || len(set.Rows) == 0 {
		return nil
	}
	return set.Rows[0]
}

func (c *dexMConn) inTx() bool {
	if c.t.Conn.Engine == dexPostgres {
		st := dexPGTxStatus(dexPinned(c.ad))
		return st == 'T' || st == 'E'
	}
	if c.s == nil {
		return false
	}
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	return c.s.tx.State != "none"
}

// catalog is the adapter that describes objects. A session's own pool is one connection, held by
// this very call, so it is asked on a second one of the same account.
func (c *dexMConn) catalog(ctx context.Context) dexAdapter {
	if c.s != nil {
		if side, err := c.a.dexSessionPeer(ctx, c.s); err == nil {
			return side
		}
	}
	return c.ad
}

// dexMeasureOn is the shared preamble: the body, the session or a connection of its own, the
// cancel registry, and the answer with the session's new state. fn returns the answer and the
// sets the session's transaction state is read from.
func (a *App) dexMeasureOn(w http.ResponseWriter, r *http.Request, extra time.Duration, fn func(context.Context, *dexMConn) (map[string]any, []dexResultSet, *dexError), set ...func(*dexMeasureRequest)) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var req dexMeasureRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	for _, f := range set {
		f(&req)
	}
	req.Limit = dexClampLimit(req.Limit)
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(dexClampTimeout(req.TimeoutS))*time.Second+extra)
	defer cancel()
	id := dexSafeID(req.QueryID)
	dexRegisterRun(id, cancel)
	defer dexUnregisterRun(id)

	answer := func(out map[string]any, c *dexMConn, derr *dexError) {
		if out == nil {
			out = map[string]any{}
		}
		if derr != nil {
			out["error"] = derr
		}
		if c != nil && len(c.queries) > 0 {
			out["queries"] = c.queries
		}
		writeJSON(w, http.StatusOK, out)
	}

	if req.SessionID != "" {
		s, err := dexSessionGet(req.SessionID)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"sessionEnded": true, "error": &dexError{Code: "DBX_SESSION", Message: err.Error(), Display: err.Error()}})
			return
		}
		c := &dexMConn{a: a, asked: ctx, t: s.Target, s: s, ad: s.ad, req: req, ro: s.Target.Conn.ReadOnly && !(s.unlocked && req.AllowWrites)}
		var out map[string]any
		res := a.dexSessionHold(ctx, s, req.dexQueryRequest, func(run context.Context, q dexQueryRequest) (dexResult, error) {
			c.req.Tag = q.Tag
			o, sets, derr := fn(run, c)
			out = o
			return dexResult{Engine: s.Engine, Sets: sets, Error: derr}, nil
		})
		if out == nil {
			out = map[string]any{}
		}
		in := s.info()
		out["session"], out["sessionEnded"] = in, in.Closed != ""
		answer(out, c, res.Error)
		return
	}
	a.dexWithConnRW(w, dexWithRunAs(r, req.RunAs), req.ConnectionID, dexMaxTimeoutS, req.AllowWrites, func(_ context.Context, ad dexAdapter, t dexTarget) {
		release, _, err := dexPinOnce(ctx, ad, req.Database)
		if err != nil {
			answer(nil, nil, dexAsDexError(t.Conn.Engine, err))
			return
		}
		defer release()
		c := &dexMConn{a: a, asked: ctx, t: t, ad: ad, req: req, ro: t.Conn.ReadOnly}
		out, _, derr := fn(ctx, c)
		answer(out, c, derr)
	})
}

// ---------------------------------------------------------------- does it write

// dexWrites says whether a submission may change something. What cannot be told apart from a write
// counts as one: the price is a question, not a repeated write.
func dexWrites(engine string, req dexQueryRequest) bool {
	if engine == dexMongoDB || engine == dexValkey {
		kind, _ := dexDoes(engine, req)
		return kind != dexDoesRead
	}
	for _, st := range dexSplitFor(engine, req.SQL) {
		if !dexReadVerbs[st.Verb] {
			return true
		}
		up := strings.ToUpper(st.Text)
		if st.Verb == "SELECT" && dexHasWord(up, "INTO") {
			return true
		}
		if (st.Verb == "EXPLAIN" || st.Verb == "DESCRIBE" || st.Verb == "DESC") && dexHasWord(up, "ANALYZE") {
			for _, v := range []string{"INSERT", "UPDATE", "DELETE", "REPLACE", "MERGE", "CREATE"} {
				if dexHasWord(up, v) {
					return true
				}
			}
		}
	}
	return false
}

// refuseRO is the refusal of anything that changes data on a connection that is read-only here.
func (c *dexMConn) refuseRO() *dexError {
	if c.ro {
		return dexErrf(c.t.Conn.Engine, "this connection is read-only here, so nothing that changes it is run")
	}
	return nil
}

// ---------------------------------------------------------------- repeat and sample

// dexRepeatStats keeps the first run apart: it is the one that found the caches cold.
type dexRepeatStats struct {
	Runs     int       `json:"runs"`
	Asked    int       `json:"asked"`
	FirstMs  float64   `json:"firstMs"`
	MinMs    float64   `json:"minMs"`
	MedianMs float64   `json:"medianMs"`
	P95Ms    float64   `json:"p95Ms"`
	MaxMs    float64   `json:"maxMs"`
	TimesMs  []float64 `json:"timesMs"`
	Rows     int       `json:"rows"`
	Stopped  string    `json:"stopped,omitempty"`
}

func dexRepeatOf(times []float64) dexRepeatStats {
	st := dexRepeatStats{Runs: len(times), TimesMs: times}
	if len(times) == 0 {
		return st
	}
	st.FirstMs = times[0]
	rest := append([]float64{}, times[1:]...)
	if len(rest) == 0 {
		rest = times[:1]
	}
	sort.Float64s(rest)
	n := len(rest)
	st.MinMs, st.MaxMs = rest[0], rest[n-1]
	st.MedianMs = rest[n/2]
	if n%2 == 0 {
		st.MedianMs = (rest[n/2-1] + rest[n/2]) / 2
	}
	st.P95Ms = rest[int(math.Ceil(0.95*float64(n)))-1]
	return st
}

func (a *App) handleDexRepeat(w http.ResponseWriter, r *http.Request) {
	a.dexMeasureOn(w, r, dexRepeatTime, func(ctx context.Context, c *dexMConn) (map[string]any, []dexResultSet, *dexError) {
		e := c.t.Conn.Engine
		if strings.TrimSpace(dexStatementOf(c.req.dexQueryRequest)) == "" {
			return nil, nil, dexErrf(e, "nothing to run")
		}
		if c.req.Runs < 1 || c.req.Runs > dexRepeatMax {
			return nil, nil, dexErrf(e, "repeat takes 1 to %d runs; the Query Runner does more", dexRepeatMax)
		}
		if dexWrites(e, c.req.dexQueryRequest) {
			if err := c.refuseRO(); err != nil {
				return nil, nil, err
			}
			if !c.req.Confirm {
				return map[string]any{"ask": fmt.Sprintf("This may change data, and it would run %d times. What it changes is not undone.", c.req.Runs)}, nil, nil
			}
		}
		var times []float64
		var sets []dexResultSet
		var derr *dexError
		stopped := ""
		rows := 0
		q := c.req.dexQueryRequest
		q.Measure, q.Explain = false, false
		start := time.Now()
		for i := 0; i < c.req.Runs; i++ {
			// A cancel can fall between two short runs, where there is no statement for it to end.
			if c.asked.Err() != nil {
				stopped = "when it was cancelled"
				break
			}
			if time.Since(start) > dexRepeatTime {
				stopped = "after 60 seconds"
				break
			}
			res, err := c.ad.Query(ctx, q)
			if err != nil {
				derr = dexAsDexError(e, err)
			} else {
				derr = res.Error
			}
			if derr != nil {
				stopped = "by an error"
				break
			}
			times = append(times, res.DurationMs)
			sets, rows = res.Sets, 0
			for _, s := range res.Sets {
				rows += s.RowCount
			}
			if c.s != nil && e == dexMySQL {
				q.Database = "" // chosen by the first run, and a round trip in every timing after it
			}
		}
		st := dexRepeatOf(times)
		st.Asked, st.Stopped, st.Rows = c.req.Runs, stopped, rows
		return map[string]any{"repeat": st}, sets, derr
	})
}

func (a *App) handleDexSample(w http.ResponseWriter, r *http.Request) {
	a.dexMeasureOn(w, r, 0, func(ctx context.Context, c *dexMConn) (map[string]any, []dexResultSet, *dexError) {
		e := c.t.Conn.Engine
		if dexWrites(e, c.req.dexQueryRequest) {
			return nil, nil, dexErrf(e, "Watch reruns a read. This may change data, so it is not repeated.")
		}
		q := c.req.dexQueryRequest
		q.Measure, q.Explain = false, false
		q.Limit = min(q.Limit, 1000)
		res, err := c.ad.Query(ctx, q)
		if err != nil {
			res.Error = dexAsDexError(e, err)
		}
		return map[string]any{"result": res, "at": time.Now().UnixMilli()}, res.Sets, res.Error
	}, func(q *dexMeasureRequest) { q.Passive = true })
}

// dexCount writes a count for a sentence: exact while it can be read at a glance.
func dexCount(n int64) string {
	switch {
	case n >= 1_000_000_000:
		return strconv.FormatFloat(float64(n)/1e9, 'f', 1, 64) + " billion"
	case n >= 10_000_000:
		return strconv.FormatFloat(float64(n)/1e6, 'f', 1, 64) + " million"
	}
	return dexCommas(n)
}

func dexCommas(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0 && s[i-1] != '-'; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func dexPlural(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return dexCount(n) + " " + many
}
