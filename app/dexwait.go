package main

// Database Explorer — what a running statement waits for, and what an error means.
//
// While a session runs a statement that takes longer than a moment, its second connection
// (dexSessionSide) reads once a second what the server says about it: the state, what it waits
// for, who holds that and what the holder ran last. The page asks for the latest reading; the
// session keeps them, so that a lock wait timeout can say who held the lock after the wait is over,
// and the result carries a summary (res.extra.wait).
//
// The first look is a little before the first second: a lock wait timeout of one second would
// otherwise end the statement before anybody had looked.

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/bson"
)

const (
	dexWatchFirst = 700 * time.Millisecond
	dexWatchEvery = time.Second
	dexWatchLimit = 3 * time.Second // one reading's own time limit
)

// dexWaitHolder is another session, as the panel and the error help show it.
type dexWaitHolder struct {
	ID           string    `json:"id"`
	User         string    `json:"user,omitempty"`
	Host         string    `json:"host,omitempty"`
	DB           string    `json:"db,omitempty"`
	State        string    `json:"state,omitempty"`
	Idle         bool      `json:"idle"` // runs nothing: Statement is the last one it ran
	IdleS        float64   `json:"idleS,omitempty"`
	TrxAgeS      *float64  `json:"trxAgeS,omitempty"`
	RowsModified *int64    `json:"rowsModified,omitempty"`
	Statement    string    `json:"statement,omitempty"`
	History      []string  `json:"history,omitempty"`
	Owner        *actOwner `json:"owner,omitempty"`
	WaitsFor     []string  `json:"waitsFor,omitempty"`
	Killable     bool      `json:"killable"`
}

type dexWaitThing struct {
	Text  string `json:"text"` // "a row in shop.orders"
	Index string `json:"index,omitempty"`
	Data  string `json:"data,omitempty"` // the row's key, or its place
	Mode  string `json:"mode,omitempty"`
	Held  string `json:"held,omitempty"`
}

type dexWaitTimeout struct {
	Name     string  `json:"name"`
	Seconds  float64 `json:"seconds"`
	LeftMs   int64   `json:"leftMs"`
	Explorer bool    `json:"explorer,omitempty"` // the Explorer's own limit, not a server setting
}

// dexWaitView is one reading.
type dexWaitView struct {
	Kind      string          `json:"kind"` // run | row | table | metadata | lock | cluster | key | busy | unknown
	Sentence  string          `json:"sentence"`
	State     string          `json:"state,omitempty"`
	ServerID  string          `json:"serverId,omitempty"`
	ElapsedMs int64           `json:"elapsedMs"`
	WaitMs    int64           `json:"waitMs,omitempty"`
	LockMs    int64           `json:"lockMs,omitempty"` // all of its lock waits so far
	Thing     *dexWaitThing   `json:"thing,omitempty"`
	Holder    *dexWaitHolder  `json:"holder,omitempty"`
	Others    int             `json:"others,omitempty"` // more holders than the one shown
	Maybe     []dexWaitHolder `json:"maybe,omitempty"`  // sessions that could hold it, where the server does not say
	Rows      *int64          `json:"rowsExamined,omitempty"`
	Phase     string          `json:"phase,omitempty"`
	Done      *float64        `json:"done,omitempty"`
	Total     *float64        `json:"total,omitempty"`
	Timeout   *dexWaitTimeout `json:"timeout,omitempty"`
	Behind    *dexWaitBehind  `json:"behind,omitempty"` // cluster: the member it waits for
	Facts     []dexProp       `json:"facts,omitempty"`
	Notes     []string        `json:"notes,omitempty"`
	Queries   []string        `json:"queries,omitempty"`

	serverWaitMs int64 // how long the server says the wait has lasted, 0 when it does not
}

func (v *dexWaitView) waiting() bool {
	switch v.Kind {
	case "row", "table", "metadata", "lock", "cluster":
		return true
	}
	return false
}

// dexWaitSummary is what remains when the statement has ended.
type dexWaitSummary struct {
	TotalMs  int64        `json:"totalMs"`
	LockMs   int64        `json:"lockMs"`
	Sentence string       `json:"sentence"`
	Last     *dexWaitView `json:"last"` // the last reading in which it waited
	Server   string       `json:"server,omitempty"`
}

// dexWatch is the readings of one run. The session's mu guards it.
type dexWatch struct {
	since    time.Time
	deadline time.Time // the Explorer's own limit for the run
	view     *dexWaitView
	wait     *dexWaitView // the last reading that was a wait
	waitAt   time.Time    // when that was
	key      string       // what the current wait is for
	keySince time.Time
	spent    time.Duration // waits that are over
	err      string
	ended    bool
	behind   *dexWaitBehind
	behindAt time.Time
	pausedNS int64 // Galera's count of time under flow control, at the last reading
	noRows   bool  // the server has no count of rows read by a running statement
	sideID   string
	server   string // the server the statement was found on, and its id there
	id       string

	// The connection to it, the watching goroutine's own: behind ProxySQL it is looked for.
	ad      dexAdapter
	release func()
}

// add takes a reading and works out how long the current wait has lasted.
func (w *dexWatch) add(v *dexWaitView, now time.Time) {
	v.ElapsedMs = now.Sub(w.since).Milliseconds()
	key := ""
	if v.waiting() {
		key = v.Kind
		if v.Thing != nil {
			key += "|" + v.Thing.Text + "|" + v.Thing.Data
		}
	}
	if key != w.key {
		if w.key != "" {
			w.spent += now.Sub(w.keySince)
		}
		w.key, w.keySince = key, now
		if key != "" {
			// It started before it was first seen; the server's figure, else since the last look.
			start := now.Add(-time.Duration(v.serverWaitMs) * time.Millisecond)
			if v.serverWaitMs == 0 && w.view == nil {
				start = w.since
			}
			if start.Before(w.since) {
				start = w.since
			}
			w.keySince = start
		}
	}
	spent := w.spent
	if key != "" {
		v.WaitMs = now.Sub(w.keySince).Milliseconds()
		spent += now.Sub(w.keySince)
		w.wait, w.waitAt = v, now
	}
	v.LockMs = spent.Milliseconds()
	w.view, w.err = v, ""
}

// summary is what the readings say about a run that ended at now; nil when it never waited.
func (w *dexWatch) summary(now time.Time) *dexWaitSummary {
	if w.wait == nil {
		return nil
	}
	total, spent := now.Sub(w.since), w.spent
	if w.key != "" { // still waiting at the last look: it waited until about the end
		spent += now.Sub(w.keySince)
	}
	s := &dexWaitSummary{TotalMs: total.Milliseconds(), LockMs: spent.Milliseconds(), Last: w.wait}
	what := "a lock"
	if w.wait.Kind == "cluster" {
		what = "the other members"
	}
	if w.wait.Thing != nil {
		what = w.wait.Thing.Text
	}
	s.Sentence = fmt.Sprintf("About %s of %s was spent waiting for %s.", dexSecs(spent), dexSecs(total), what)
	return s
}

func dexSecs(d time.Duration) string {
	s := d.Seconds()
	switch {
	case s < 10:
		return strconv.FormatFloat(s, 'f', 1, 64) + " s"
	case s < 120:
		return fmt.Sprintf("%.0f s", s)
	}
	return fmt.Sprintf("%d min %d s", int(s)/60, int(s)%60)
}

// dexWatchStart watches the statement the session is about to run. The returned function ends
// the watching and gives the result its summary.
func (a *App) dexWatchStart(ctx context.Context, s *dexSession) func(*dexResult) {
	w := &dexWatch{since: time.Now()}
	w.deadline, _ = ctx.Deadline()
	s.mu.Lock()
	s.watch = w
	s.mu.Unlock()
	wctx, stop := context.WithCancel(context.Background())
	go func() {
		t := time.NewTimer(dexWatchFirst)
		defer t.Stop()
		defer w.leave()
		for {
			select {
			case <-wctx.Done():
				return
			case <-t.C:
			}
			from := time.Now()
			rctx, cancel := context.WithTimeout(wctx, dexWatchLimit)
			v, err := a.dexWaitRead(rctx, s, w)
			cancel()
			s.mu.Lock()
			if w.ended {
				s.mu.Unlock()
				return
			}
			if err != nil {
				w.err = err.Error()
			} else if v != nil {
				w.add(v, time.Now())
				v.Timeout = dexNextTimeout(s, w, v)
			}
			s.mu.Unlock()
			// A server slow to answer is not asked more often than half of the time.
			took := time.Since(from)
			if took < dexWatchEvery-took {
				took = dexWatchEvery - took
			}
			t.Reset(took)
		}
	}()
	return func(res *dexResult) {
		stop()
		s.mu.Lock()
		w.ended = true
		sum := w.summary(time.Now())
		if sum != nil {
			sum.Server = firstNonEmpty(w.server, s.server)
		}
		s.mu.Unlock()
		if sum != nil {
			if res.Extra == nil {
				res.Extra = map[string]any{}
			}
			res.Extra["wait"] = sum
		}
		s.limitsAfter(res)
	}
}

// ---------------------------------------------------------------- the limits in force

// readLimits asks the session itself for its time limits: another connection only sees its own.
func (s *dexSession) readLimits(ctx context.Context) {
	c := s.sqlConn()
	if c == nil {
		return
	}
	got := map[string]float64{}
	get := func(name, stmt string, per float64) {
		var v float64
		if c.QueryRowContext(ctx, stmt).Scan(&v) == nil && v > 0 {
			got[name] = v * per
		}
	}
	if s.Engine == dexMySQL {
		get("innodb_lock_wait_timeout", "SELECT @@innodb_lock_wait_timeout", 1)
		get("lock_wait_timeout", "SELECT @@lock_wait_timeout", 1)
		get("max_execution_time", "SELECT @@max_execution_time", 0.001) // MySQL
		get("max_statement_time", "SELECT @@max_statement_time", 1)     // MariaDB
	} else {
		for _, n := range []string{"lock_timeout", "statement_timeout"} {
			get(n, "SELECT extract(epoch from current_setting('"+n+"')::interval)::float8", 1)
		}
	}
	s.mu.Lock()
	s.limits = got
	s.mu.Unlock()
}

// limitsAfter reads the limits again after what can change them and after() does not see:
// PostgreSQL's SET LOCAL, and the end of the transaction it lasted for.
func (s *dexSession) limitsAfter(res *dexResult) {
	if s.Engine != dexPostgres || res.Error != nil {
		return
	}
	for _, set := range res.Sets {
		switch dexVerbOf(set.Statement) {
		case "SET", "RESET", "COMMIT", "ROLLBACK", "END", "DISCARD":
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			s.readLimits(ctx)
			return
		}
	}
}

// dexNextTimeout is the limit that ends the statement first, as things stand. s.mu is held.
func dexNextTimeout(s *dexSession, w *dexWatch, v *dexWaitView) *dexWaitTimeout {
	var best *dexWaitTimeout
	consider := func(name string, usedMs int64) {
		sec := s.limits[name]
		if sec <= 0 {
			return
		}
		left := max64(0, int64(sec*1000)-usedMs)
		if best == nil || left < best.LeftMs {
			best = &dexWaitTimeout{Name: name, Seconds: sec, LeftMs: left}
		}
	}
	switch s.Engine {
	case dexMySQL:
		switch v.Kind {
		case "row":
			consider("innodb_lock_wait_timeout", v.WaitMs)
		case "metadata", "table", "lock":
			if !strings.EqualFold(v.State, "User lock") { // GET_LOCK waits for as long as its own argument says
				consider("lock_wait_timeout", v.WaitMs)
			}
		}
		if dexVerbOf(s.stmt) == "SELECT" {
			consider("max_execution_time", v.ElapsedMs) // MySQL applies it to SELECT only
		}
		consider("max_statement_time", v.ElapsedMs)
	case dexPostgres:
		if v.waiting() {
			consider("lock_timeout", v.WaitMs)
		}
		consider("statement_timeout", v.ElapsedMs)
	}
	if !w.deadline.IsZero() {
		if left := max64(0, time.Until(w.deadline).Milliseconds()); best == nil || left < best.LeftMs {
			best = &dexWaitTimeout{Name: "the Explorer's time limit for a run", Explorer: true,
				Seconds: w.deadline.Sub(w.since).Round(time.Second).Seconds(), LeftMs: left}
		}
	}
	return best
}

// ---------------------------------------------------------------- one reading

func (a *App) dexWaitRead(ctx context.Context, s *dexSession, w *dexWatch) (*dexWaitView, error) {
	if w.ad == nil {
		var err error
		var ad dexAdapter
		var id string
		if s.Engine == dexMongoDB { // an operation is found by its session, not by an id
			ad, err = a.dexSessionSide(ctx, s)
		} else {
			ad, id, w.release, err = a.dexSessionBackend(ctx, s)
		}
		if err != nil {
			return nil, fmt.Errorf("this statement could not be watched: %w", err)
		}
		w.ad = ad
		at := dexServerOf(ctx, ad)
		s.mu.Lock()
		w.server, w.id = at, id
		s.mu.Unlock()
	}
	side, id := w.ad, w.id
	s.mu.Lock()
	stmt := s.stmt
	s.mu.Unlock()
	switch ad := side.(type) {
	case *dexMongoAdapter:
		return dexMongoWait(ctx, s, ad)
	case *dexValkeyAdapter:
		ad, id = dexVkAt(s, ad, id)
		return dexValkeyWait(ctx, ad, id, stmt), nil
	}
	read := func() (*actSnapshot, error) { return dexSnapshotOf(ctx, side, s.DB, true) }
	var snap *actSnapshot
	var err error
	if w.server == "" {
		snap, err = read()
	} else {
		snap, err = dexSharedSnapshot(ctx, fmt.Sprint(s.Target.Conn.StackID, " ", s.Engine, " ", w.server, " ", s.DB), w.since, read)
	}
	if err != nil {
		return nil, err
	}
	if s.Target.proxy() == "pgbouncer" {
		id = "" // a backend the pooler may since have lent to somebody else
	}
	x := dexFindMine(snap, s.ID, id)
	if x == nil {
		w.leave() // the next statement of the run can be on another member
		return &dexWaitView{Kind: "unknown", Sentence: "The server does not list this statement yet."}, nil
	}
	v := dexWaitFrom(snap, x)
	r, err := dexReaderOn(ctx, side, s.DB) // PostgreSQL names a table only in its own database
	if err != nil {
		return v, nil
	}
	defer r.Close()
	if s.Engine == dexMySQL {
		own := r.val(ctx, "SELECT CONNECTION_ID()")
		s.mu.Lock()
		w.sideID = own
		s.mu.Unlock()
		dexMySQLWaitMore(ctx, r, w, v, x, snap)
		if v.Kind == "cluster" {
			v.Behind = a.dexWsrepBehind(ctx, s, w)
		}
	} else {
		dexPGWaitMore(ctx, r, v, x)
	}
	return v, nil
}

func (w *dexWatch) leave() {
	if w.release != nil {
		w.release()
	}
	w.ad, w.release = nil, nil
}

// dexOpenServer connects to the server that calls itself name, for a target whose own connections
// can reach another one.
func (a *App) dexOpenServer(ctx context.Context, t dexTarget, name string) (dexAdapter, error) {
	if name != "" && dexThroughProxy(t) {
		m, ok := a.dexOnServer(ctx, t, name)
		if !ok {
			return nil, fmt.Errorf("the server %s behind this connection is not a node DBCanvas can reach directly", name)
		}
		m.Conn.ReadOnly, t = t.Conn.ReadOnly, m
	}
	return a.dexOpen(ctx, t)
}

// dexFindMine finds a session's running statement: by the tag in it, else by the server's id.
func dexFindMine(s *actSnapshot, ses, id string) *actSession {
	for _, x := range s.Sessions {
		if x.Statement != "" && !dexIdle(x) && x.Owner != nil && x.Owner.Session == ses {
			return x
		}
	}
	for _, x := range s.Sessions {
		if id != "" && x.ID == id {
			return x
		}
	}
	return nil
}

func dexIdle(x *actSession) bool {
	c := strings.ToLower(x.Command)
	return c == "sleep" || strings.HasPrefix(c, "idle")
}

func dexHolderOf(x *actSession) dexWaitHolder {
	h := dexWaitHolder{ID: x.ID, User: x.User, Host: x.Host, DB: x.DB, State: x.State, Idle: dexIdle(x), TrxAgeS: x.TrxAge,
		RowsModified: x.TrxMod, Statement: x.Statement, History: x.History, Owner: x.Owner, WaitsFor: x.BlockedBy, Killable: x.Killable}
	if h.Idle {
		h.IdleS = x.TimeSec
		if h.Statement == "" && len(x.History) > 0 {
			h.Statement = x.History[len(x.History)-1]
		}
	}
	return h
}

// dexWaitWord puts the engines' lock types into the words of Activity: row, table, metadata, lock.
func dexWaitWord(w actWait) (kind, thing string) {
	obj := w.Object
	switch w.Kind {
	case "row", "transactionid", "tuple":
		if obj == "" || strings.HasPrefix(obj, "transaction ") {
			return "row", "a row"
		}
		if i := strings.Index(obj, " (transaction"); i > 0 {
			obj = obj[:i]
		}
		return "row", "a row in " + strings.TrimPrefix(obj, "a row in ")
	case "table", "relation":
		return "table", "the table " + obj
	case "metadata":
		return "metadata", "the definition of " + obj
	case "virtualxid":
		return "lock", "a transaction to finish"
	case "advisory":
		return "lock", "an advisory lock"
	}
	if obj == "" {
		return "lock", "a lock"
	}
	return "lock", "a lock on " + obj
}

// dexWaitFrom reads one session's situation out of a snapshot.
func dexWaitFrom(s *actSnapshot, x *actSession) *dexWaitView {
	// The snapshot is shared between watchers, so its notes are copied before more are added.
	v := &dexWaitView{Kind: "run", State: x.State, ServerID: x.ID, Notes: append([]string{}, s.Notes...)}
	by := map[string]*actSession{}
	for _, o := range s.Sessions {
		by[o.ID] = o
	}
	// Of several holders, the one that waits for nobody is the one everything hangs on.
	var pick *actWait
	seen := map[string]bool{}
	for i := range s.Waits {
		w := &s.Waits[i]
		if w.Waiter != x.ID {
			continue
		}
		seen[w.Blocker] = true
		if pick == nil || by[pick.Blocker] != nil && by[pick.Blocker].Waiting && by[w.Blocker] != nil && !by[w.Blocker].Waiting {
			pick = w
		}
	}
	for _, d := range s.DDL {
		if d.Session == x.ID && d.Total != nil && *d.Total > 0 {
			v.Phase, v.Done, v.Total = d.Phase, d.Done, d.Total
		}
	}
	if pick == nil {
		v.Sentence = "Running. It waits for nobody."
		return v
	}
	kind, thing := dexWaitWord(*pick)
	v.Kind = kind
	v.Thing = &dexWaitThing{Text: thing, Index: pick.Index, Data: pick.Data, Mode: pick.Mode, Held: pick.BlockerMode}
	if s.Engine == "mysql" && kind == "row" && pick.WaitSec != nil {
		v.serverWaitMs = int64(*pick.WaitSec * 1000)
	}
	v.Others = max(0, len(seen)-1)
	if o := by[pick.Blocker]; o != nil {
		h := dexHolderOf(o)
		v.Holder = &h
	} else if pick.Blocker != "" {
		v.Holder = &dexWaitHolder{ID: pick.Blocker}
	}
	v.Sentence = dexWaitSentence(v)
	return v
}

func dexWaitSentence(v *dexWaitView) string {
	switch {
	case v.Kind == "row" && v.Holder != nil:
		return "Waiting for a row another session has locked."
	case v.Kind == "row":
		return "Waiting for a row lock."
	case v.Kind == "metadata" && v.Holder != nil && strings.HasSuffix(v.Thing.Held, "(queued)"):
		return "Waiting behind a statement that itself waits to change the table."
	case v.Holder != nil:
		return "Waiting for " + v.Thing.Text + ", which another session is using."
	}
	return "Waiting for " + v.Thing.Text + "."
}

// openOthers lists the sessions with a transaction open, for a wait whose holder is not told.
func dexOpenOthers(s *actSnapshot, id string) []dexWaitHolder {
	var out []dexWaitHolder
	for _, x := range s.Sessions {
		if x.ID != id && x.TrxAge != nil && !x.Waiting && len(out) < 5 {
			out = append(out, dexHolderOf(x))
		}
	}
	return out
}

// ---------------------------------------------------------------- MySQL

func dexMySQLWaitMore(ctx context.Context, r *dexReader, w *dexWatch, v *dexWaitView, x *actSession, snap *actSnapshot) {
	if _, err := strconv.ParseInt(x.ID, 10, 64); err != nil {
		return
	}
	run := lockReadMyRunning + " AND t.PROCESSLIST_ID = " + x.ID
	if set, err := r.read(ctx, run); err == nil && len(set.Rows) > 0 {
		if n, ok := dexInt(set.Rows[0][4]); ok && n > 0 {
			v.Rows = &n
		}
	}
	if v.Rows == nil && !w.noRows {
		// performance_schema counts them as the statement goes only for some statements. MariaDB
		// and Percona Server have a live count in the processlist, under two names.
		w.noRows = true
		for _, col := range []string{"EXAMINED_ROWS", "ROWS_EXAMINED"} {
			set, err := r.read(ctx, "SELECT "+col+" FROM information_schema.PROCESSLIST WHERE ID = "+x.ID)
			if err != nil {
				continue
			}
			w.noRows = false
			if len(set.Rows) > 0 {
				if n, ok := dexInt(set.Rows[0][0]); ok && n > 0 {
					v.Rows = &n
				}
			}
			break
		}
	}
	state := strings.ToLower(x.State)
	switch {
	case v.waiting():
		if v.Kind == "row" {
			v.Queries = []string{"SELECT * FROM sys.innodb_lock_waits"}
		} else {
			v.Queries = []string{"SELECT * FROM performance_schema.metadata_locks WHERE LOCK_STATUS = 'PENDING'", "SELECT * FROM sys.schema_table_lock_waits"}
		}
	case dexWsrepState(state):
		st := dexWsrepRead(ctx, r)
		dexWsrepFrom(v, st, w.wsrepPaused(st))
	case strings.HasPrefix(state, "waiting for") && strings.Contains(state, "lock") || state == "user lock":
		dexMySQLStateWait(ctx, r, v, x, snap)
	case state == "user sleep":
		v.Sentence = "Sleeping, as the statement asks."
	}
	if v.Total == nil {
		if phase, done, total, ok := dexMariaStage(r.one(ctx, "SELECT STAGE, MAX_STAGE, PROGRESS FROM information_schema.PROCESSLIST WHERE ID = "+x.ID), x.State); ok {
			v.Phase, v.Done, v.Total = phase, &done, &total
		}
	}
	if v.Kind == "run" && v.Total == nil && isDDL(x.Statement) {
		if on := r.val(ctx, "SELECT ENABLED FROM performance_schema.setup_consumers WHERE NAME = 'events_stages_current'"); on == "NO" {
			v.Notes = append(v.Notes, "How far an ALTER is can be read once the server records stages: UPDATE performance_schema.setup_consumers SET ENABLED = 'YES' WHERE NAME = 'events_stages_current'.")
		}
	}
	if len(v.Queries) == 0 {
		v.Queries = []string{"SHOW FULL PROCESSLIST"}
	}
}

// dexMySQLStateWait is a wait the processlist names and the lock tables of Activity do not cover:
// the global read lock, a schema, GET_LOCK. metadata_locks has them where it is recorded.
func dexMySQLStateWait(ctx context.Context, r *dexReader, v *dexWaitView, x *actSession, snap *actSnapshot) {
	v.Kind = "metadata"
	what := strings.TrimPrefix(x.State, "Waiting for ")
	if strings.EqualFold(x.State, "User lock") {
		v.Kind, what = "lock", "a named lock (GET_LOCK)"
	} else if !strings.HasPrefix(what, "a ") {
		what = "the " + strings.TrimPrefix(what, "the ")
	}
	v.Thing = &dexWaitThing{Text: what}
	defer func() { v.Sentence = dexWaitSentence(v) }()
	q := lockReadMyMDL + ` WHERE (m.OBJECT_TYPE, IFNULL(m.OBJECT_SCHEMA,''), IFNULL(m.OBJECT_NAME,'')) IN
		(SELECT p.OBJECT_TYPE, IFNULL(p.OBJECT_SCHEMA,''), IFNULL(p.OBJECT_NAME,'') FROM performance_schema.metadata_locks p
		JOIN performance_schema.threads t2 ON t2.THREAD_ID = p.OWNER_THREAD_ID WHERE p.LOCK_STATUS = 'PENDING' AND t2.PROCESSLIST_ID = ` + x.ID + `)
		AND m.LOCK_STATUS = 'GRANTED' AND t.PROCESSLIST_ID <> ` + x.ID
	v.Queries = []string{"SELECT * FROM performance_schema.metadata_locks"}
	if set, err := r.read(ctx, q); err == nil {
		for _, row := range set.Rows {
			for _, o := range snap.Sessions {
				if o.ID == dexStr(row[6]) && v.Holder == nil {
					h := dexHolderOf(o)
					v.Holder = &h
					v.Thing.Held = dexStr(row[3])
					if n := dexStr(row[2]); n != "" {
						v.Thing.Data = n
					}
				}
			}
		}
	}
	if v.Holder == nil && v.Kind == "metadata" {
		if ids, mode, ok := dexMariaMDL(ctx, r, x.ID, x.Statement); ok {
			v.Queries = append(v.Queries, "SELECT * FROM information_schema.METADATA_LOCK_INFO")
			for _, o := range snap.Sessions {
				if len(ids) > 0 && o.ID == ids[0] {
					h := dexHolderOf(o)
					v.Holder, v.Thing.Held, v.Others = &h, mode, len(ids)-1
				}
			}
		} else if len(snap.Sessions) > 0 && r.val(ctx, "SELECT VERSION() LIKE '%MariaDB%'") == "1" {
			v.Notes = append(v.Notes, "MariaDB names the holder once its plugin is there: INSTALL SONAME 'metadata_lock_info'.")
		}
	}
	if v.Holder == nil {
		v.Maybe = dexOpenOthers(snap, x.ID)
	}
}

// ---------------------------------------------------------------- PostgreSQL

func dexPGWaitMore(ctx context.Context, r *dexReader, v *dexWaitView, x *actSession) {
	if _, err := strconv.Atoi(x.ID); err != nil {
		return
	}
	v.Queries = []string{"SELECT pid, state, wait_event_type, wait_event, pg_blocking_pids(pid), query FROM pg_stat_activity WHERE pid = " + x.ID}
	if v.waiting() {
		// PostgreSQL 14 and later. The wait can be shorter than the statement.
		if ms := r.val(ctx, "SELECT (extract(epoch from clock_timestamp() - waitstart) * 1000)::bigint FROM pg_locks WHERE NOT granted AND waitstart IS NOT NULL AND pid = "+x.ID); ms != "" {
			v.serverWaitMs, _ = strconv.ParseInt(ms, 10, 64)
		}
		// Whoever is first in line for a row holds its tuple lock, which names the row.
		if v.Kind == "row" {
			if at := r.one(ctx, "SELECT CASE n.nspname WHEN 'public' THEN '' ELSE n.nspname || '.' END || c.relname, '('||l.page||','||l.tuple||')' FROM pg_locks l JOIN pg_database d ON d.oid = l.database AND d.datname = current_database() JOIN pg_class c ON c.oid = l.relation JOIN pg_namespace n ON n.oid = c.relnamespace WHERE l.locktype = 'tuple' AND l.pid = "+x.ID+" LIMIT 1"); len(at) == 2 {
				v.Thing.Text, v.Thing.Data = "a row in "+at[0], "ctid "+at[1]
			}
		}
		return
	}
	if v.Total == nil {
		if p := r.one(ctx, "SELECT command, coalesce(tuples_processed, 0), bytes_processed, bytes_total FROM pg_stat_progress_copy WHERE pid = "+x.ID); len(p) == 4 {
			n, _ := strconv.ParseInt(p[1], 10, 64)
			v.Rows, v.Phase = &n, p[0]
			if total, _ := strconv.ParseFloat(p[3], 64); total > 0 {
				done, _ := strconv.ParseFloat(p[2], 64)
				v.Done, v.Total = &done, &total
			}
		}
	}
	typ, ev, _ := strings.Cut(x.State, ": ")
	switch {
	case typ == "Lock":
		v.Kind, v.Thing = "lock", &dexWaitThing{Text: "a lock (" + ev + ")"}
		v.Sentence = dexWaitSentence(v)
	case ev == "PgSleep":
		v.Sentence = "Sleeping, as the statement asks."
	case typ == "IO":
		v.Sentence = "Running. It is reading or writing files now (" + ev + ")."
	case ev == "SyncRep":
		v.Thing = &dexWaitThing{Text: "a synchronous standby"}
		v.Kind, v.Sentence = "cluster", "Waiting for a synchronous standby to confirm the commit."
	}
}

// ---------------------------------------------------------------- MongoDB

func dexMongoMine(s *dexSession, ops []bson.M) bson.M {
	ad, ok := s.ad.(*dexMongoAdapter)
	if !ok || ad.sess == nil {
		return nil
	}
	id := dexUUIDHex(ad.sess.ID().Lookup("id"))
	for _, op := range ops {
		if id != "" && mongoLSID(op) == id && op["opid"] != nil {
			return op
		}
	}
	return nil
}

func dexMongoWait(ctx context.Context, s *dexSession, ad *dexMongoAdapter) (*dexWaitView, error) {
	ops, err := mongoCurrentOp(ctx, ad.client)
	if err != nil {
		return nil, dexMongoError(err, ctx)
	}
	op := dexMongoMine(s, ops)
	if op == nil {
		return &dexWaitView{Kind: "unknown", Sentence: "The server does not list this operation. It may be running on another member."}, nil
	}
	return dexMongoWaitFrom(op, ops), nil
}

func dexMongoWaitFrom(op bson.M, ops []bson.M) *dexWaitView {
	num := func(v any) int64 { n, _ := dexMongoNumber(v); return n }
	v := &dexWaitView{Kind: "run", Sentence: "Running. It waits for nobody.", ServerID: fmt.Sprint(op["opid"]),
		Queries: []string{`db.adminCommand({currentOp: 1, opid: ` + fmt.Sprint(op["opid"]) + `})`}}
	if msg, ok := op["msg"].(string); ok {
		v.Phase = msg
	}
	if p, ok := op["planSummary"].(string); ok {
		v.State = p
	}
	if n := num(op["docsExamined"]); n > 0 {
		v.Rows = &n
	}
	if p, ok := op["progress"].(bson.M); ok {
		done, total := float64(num(p["done"])), float64(num(p["total"]))
		v.Done, v.Total = &done, &total
	}
	others := func() {
		s := parseMongoActivity(ops)
		dexSnapshotTidy(s)
		v.Maybe = dexOpenOthers(s, v.ServerID)
	}
	ns, _ := op["ns"].(string)
	switch {
	case op["waitingForLock"] == true:
		v.Kind, v.Thing = "lock", &dexWaitThing{Text: "a lock on " + ns}
		v.Sentence = "Waiting for a lock on " + ns + "."
		if ids, sure := dexMongoHolders(op, ops); len(ids) > 0 {
			s := parseMongoActivity(ops)
			dexSnapshotTidy(s)
			for _, x := range s.Sessions {
				if h := dexHolderOf(x); x.ID == ids[0] && sure {
					v.Holder, v.Others = &h, len(ids)-1
					v.Sentence = "Waiting for a lock on " + ns + ", which another operation holds."
					v.Notes = append(v.Notes, "MongoDB does not name the holder. This one was worked out from the locks each operation has.")
				} else if !sure && strings.Contains(" "+strings.Join(ids, " ")+" ", " "+x.ID+" ") && len(v.Maybe) < 5 {
					v.Maybe = append(v.Maybe, h)
				}
			}
			if sure && v.Holder == nil { // the server's own work, which is not listed as a session
				v.Holder, v.Others = &dexWaitHolder{ID: ids[0]}, len(ids)-1
				v.Sentence = "Waiting for a lock on " + ns + ", which another operation holds."
			}
		}
		if v.Holder == nil && len(v.Maybe) == 0 {
			others()
		}
	case op["waitingForFlowControl"] == true:
		v.Thing = &dexWaitThing{Text: "flow control"}
		v.Kind, v.Sentence = "cluster", "Waiting: flow control is holding writes back until the secondaries catch up."
	case num(op["writeConflicts"]) > 0:
		v.Kind, v.Thing = "row", &dexWaitThing{Text: "a document in " + ns}
		v.Sentence = "Trying again: another operation has changed the same document and has not committed."
		v.Notes = append(v.Notes, fmt.Sprintf("Write conflicts so far: %d.", num(op["writeConflicts"])))
		others()
	}
	return v
}

// dexMongoKillOwn ends the operation a session is running.
func (a *App) dexMongoKillOwn(ctx context.Context, s *dexSession) error {
	side, err := a.dexSessionSide(ctx, s)
	if err != nil {
		return err
	}
	ad, ok := side.(*dexMongoAdapter)
	if !ok {
		return fmt.Errorf("no second connection")
	}
	ops, err := mongoCurrentOp(ctx, ad.client)
	if err != nil {
		return err
	}
	op := dexMongoMine(s, ops)
	if op == nil {
		return fmt.Errorf("no operation id")
	}
	return ad.client.Database("admin").RunCommand(ctx, bson.D{{Key: "killOp", Value: 1}, {Key: "op", Value: op["opid"]}}).Err()
}

// ---------------------------------------------------------------- Valkey

// dexValkeyWait looks at the server from a second connection. Valkey runs one command at a time,
// so a server that does not answer is itself the answer.
func dexValkeyWait(ctx context.Context, ad *dexValkeyAdapter, id, stmt string) *dexWaitView {
	busy := &dexWaitView{Kind: "busy", ServerID: id, Sentence: "The server is busy with one command and answers nobody else. It may be this one.",
		Queries: []string{"SLOWLOG GET 10"}}
	c, derr := ad.conn(ctx, 0)
	if derr != nil {
		if ctx.Err() == nil && !strings.Contains(derr.Message, "timeout") && derr.Name != "BUSY" {
			return &dexWaitView{Kind: "unknown", ServerID: id, Sentence: "The server could not be asked: " + derr.Message}
		}
		return busy
	}
	defer c.Close()
	r, err := c.do(ctx, "CLIENT", "LIST")
	if err != nil {
		return busy
	}
	if r.Kind == dexRESPError {
		if strings.HasPrefix(r.Str, "BUSY") {
			busy.Sentence = "The server is busy running a script and answers nobody else. SCRIPT KILL ends a script that has written nothing."
			return busy
		}
		return &dexWaitView{Kind: "unknown", ServerID: id, Sentence: "The server refused to list its clients: " + r.Str}
	}
	v := &dexWaitView{Kind: "run", ServerID: id, Sentence: "Running. It waits for nobody.", Queries: []string{"CLIENT LIST"}}
	for _, m := range dexValkeyClients(r.text()) {
		if m["id"] != id {
			continue
		}
		v.State = m["cmd"]
		if strings.Contains(m["flags"], "b") {
			v.Kind = "key"
			v.Thing = &dexWaitThing{Text: dexVkKeysText(dexVkLine(stmt, m["cmd"]))}
			v.Sentence = "Waiting, as the command asks, until another client writes to " + v.Thing.Text + "."
			if strings.EqualFold(m["cmd"], "wait") || strings.EqualFold(m["cmd"], "waitaof") {
				v.Kind, v.Thing, v.Sentence = "cluster", &dexWaitThing{Text: "the replicas"}, "Waiting for the replicas to confirm."
			}
		}
	}
	return v
}

// ---------------------------------------------------------------- ending somebody else's work

var (
	dexNumericID = regexp.MustCompile(`^[0-9]+$`)
	dexMongoOpID = regexp.MustCompile(`^(-?[0-9]+|[\w.-]+:-?[0-9]+|lsid:[0-9a-f]{32})$`)
)

// dexKill ends a session's statement, or the session.
func dexKill(ctx context.Context, ad dexAdapter, id string, whole bool) error {
	if m, ok := ad.(*dexMongoAdapter); ok {
		return dexMongoKill(ctx, m, id)
	}
	if !dexNumericID.MatchString(id) {
		return fmt.Errorf("a session is named by its number")
	}
	switch ad := ad.(type) {
	case *dexMySQLAdapter:
		q := "KILL QUERY " + id
		if whole {
			q = "KILL " + id
		}
		if _, err := ad.db.ExecContext(ctx, q); err != nil {
			return dexMySQLError(err, ctx)
		}
	case *dexPGAdapter:
		fn := "pg_cancel_backend"
		if whole {
			fn = "pg_terminate_backend"
		}
		set, derr := ad.t.exec(ctx, ad.defaultDB, "SELECT "+fn+"("+id+")", 1)
		if derr != nil {
			return derr
		}
		if len(set.Rows) == 1 {
			if ok, _ := dexBool(set.Rows[0][0]); !ok {
				return fmt.Errorf("the server did not find session %s: it may have ended already", id)
			}
		}
	case *dexValkeyAdapter:
		c, derr := ad.conn(ctx, 0)
		if derr != nil {
			return derr
		}
		defer c.Close()
		args := []string{"CLIENT", "UNBLOCK", id}
		if whole {
			args = []string{"CLIENT", "KILL", "ID", id}
		}
		r, err := c.do(ctx, args...)
		if err != nil {
			return dexValkeyError(err.Error(), ctx)
		}
		if r.Kind == dexRESPError {
			return dexValkeyError(r.Str, ctx)
		}
		if r.Kind == dexRESPInt && r.Int == 0 {
			if whole {
				return fmt.Errorf("the server did not find client %s: it may have ended already", id)
			}
			return fmt.Errorf("client %s is not blocked, so there is nothing to end", id)
		}
	default:
		return fmt.Errorf("sessions of this engine are not ended from here")
	}
	return nil
}

func dexMongoKill(ctx context.Context, m *dexMongoAdapter, id string) error {
	if !dexMongoOpID.MatchString(id) {
		return fmt.Errorf("an operation is named by its number")
	}
	admin := m.client.Database("admin")
	if h, ok := strings.CutPrefix(id, "lsid:"); ok {
		// An idle transaction has no operation to kill. Its session is ended, by the whole id,
		// which also names the user it belongs to.
		ops, err := mongoCurrentOp(ctx, m.client)
		if err != nil {
			return dexMongoError(err, ctx)
		}
		for _, op := range ops {
			if mongoLSID(op) == h {
				l, _ := op["lsid"].(bson.M)
				pat := bson.D{{Key: "lsid", Value: bson.D{{Key: "id", Value: l["id"]}, {Key: "uid", Value: l["uid"]}}}}
				if err := admin.RunCommand(ctx, bson.D{{Key: "killAllSessionsByPattern", Value: bson.A{pat}}}).Err(); err != nil {
					return dexMongoError(err, ctx)
				}
				return nil
			}
		}
		return fmt.Errorf("the server did not find that session: it may have ended already")
	}
	var op any = id
	if n, err := strconv.ParseInt(id, 10, 64); err == nil {
		op = n
	}
	if err := admin.RunCommand(ctx, bson.D{{Key: "killOp", Value: 1}, {Key: "op", Value: op}}).Err(); err != nil {
		return dexMongoError(err, ctx)
	}
	return nil
}

// ---------------------------------------------------------------- HTTP

func dexWaitRoutes() []apiRoute {
	return []apiRoute{
		{Method: "GET", Path: "/api/dbexplorer/sessions/{ses}/wait", Group: gExplorer, Handler: m((*App).handleDexWait),
			Summary: "What a session's running statement is doing: its state, what it waits for, who holds that, and the time limit that ends it first."},
		{Method: "POST", Path: "/api/dbexplorer/errorhelp", Group: gExplorer, ReadOnly: true, Handler: m((*App).handleDexErrorHelp),
			Summary: "What is known about a database error: the deadlock behind it, who held the lock, the row that is already there, or the server's figures."},
		{Method: "POST", Path: "/api/dbexplorer/kill", Group: gExplorer, Handler: m((*App).handleDexKill),
			Summary: "End a server session, or only its statement: {\"connectionId\" or \"sessionId\", \"id\", \"mode\": \"statement\" or \"session\", \"server\"}. Refused on a read-only connection."},
	}
}

func (a *App) handleDexWait(w http.ResponseWriter, r *http.Request) {
	s, ok := a.dexSessionFor(w, r)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]any{"running": s.running, "server": s.server, "serverId": s.serverID}
	if s.running {
		out["elapsedMs"] = time.Since(s.runSince).Milliseconds()
	}
	if ws := s.watch; ws != nil && s.running {
		if ws.server != "" {
			out["server"] = ws.server
		}
		out["view"] = ws.view
		if ws.err != "" {
			out["error"] = ws.err
		}
	}
	writeJSON(w, http.StatusOK, out)
}

type dexKillRequest struct {
	ConnectionID string `json:"connectionId"`
	SessionID    string `json:"sessionId"` // act on the server this Explorer session is on
	ID           string `json:"id"`
	Mode         string `json:"mode"`   // statement | session
	Server       string `json:"server"` // the server the list came from; another one is refused
	AllowWrites  bool   `json:"allowWrites"`
}

func (a *App) handleDexKill(w http.ResponseWriter, r *http.Request) {
	u, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var in dexKillRequest
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if in.Mode != "statement" && in.Mode != "session" {
		writeErr(w, http.StatusBadRequest, "mode is statement or session")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	t, err := a.dexKillRun(ctx, in)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": dexAsDexError(t.Conn.Engine, err)})
		return
	}
	what := map[string]string{"statement": "the statement of session ", "session": "session "}[in.Mode] + in.ID
	a.recordStackEvent(t.Conn.StackID, t.Conn.NodeID, "action", "warning", "Ended "+what+" on "+t.Conn.Label+" from the Explorer", "", u.Username)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *App) dexKillRun(ctx context.Context, in dexKillRequest) (dexTarget, error) {
	var t dexTarget
	var s *dexSession
	var err error
	if in.SessionID != "" {
		if s, err = dexSessionGet(in.SessionID); err != nil {
			return t, err
		}
		t = s.Target
	} else if t, err = a.dexResolve(ctx, in.ConnectionID); err != nil {
		return t, err
	}
	if t.Conn.ReadOnly && !a.dexUnlock(t, in.AllowWrites) {
		msg := "this connection is read-only here, so no session is ended on it"
		return t, &dexError{Engine: t.Conn.Engine, Code: "DBX_READONLY", Name: "ReadOnly", Message: msg, Display: msg}
	}
	var ad dexAdapter
	if s != nil && s.Target.proxy() != "proxysql" {
		if ad, err = a.dexSessionSide(ctx, s); err != nil {
			return t, err
		}
	} else {
		if in.Server == "" && t.proxy() == "proxysql" {
			return t, fmt.Errorf("which member behind ProxySQL has session %s is not known, and a KILL sent through ProxySQL does not reach it: use the member's own connection", in.ID)
		}
		if ad, err = a.dexOpenServer(ctx, t, in.Server); err != nil {
			return t, err
		}
		defer ad.Close()
	}
	// The ids of a list are one server's. Through a proxy the next connection can reach another.
	if in.Server != "" {
		if at := dexServerOf(ctx, ad); at != "" && !dexSameServer(at, in.Server) {
			return t, fmt.Errorf("the list came from %s and this connection reached %s, so nothing was ended: use the member's own connection", in.Server, at)
		}
	}
	return t, dexKill(ctx, ad, in.ID, in.Mode == "session")
}
