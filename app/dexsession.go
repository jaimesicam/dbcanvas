package main

// Database Explorer — sessions: a query tab that owns one server connection.
//
// Without a session a submission borrows a connection and gives it back, so BEGIN in one run
// and UPDATE in the next may be different server sessions, SET SESSION does not stick and a
// temporary table is gone. A session pins one connection for as long as the tab is open, and
// every submission that names it runs there. The adapters do not change: a session holds an
// ordinary adapter whose connection is pinned (dexMySQLAdapter.pin, dexPGNet.pin,
// dexValkeyAdapter.pin), so Query, DescribeObject and the rest read the same either way.
//
// Rules the rest of the Explorer relies on:
//   - One statement at a time per session (s.run). A second submission is refused, not queued.
//   - A running statement is ended on the server (KILL QUERY, pg_cancel_backend, killOp) from a
//     second connection, never by dropping the client's, which would take the transaction and
//     the temporary tables with it. Only when the server does not answer that is the connection
//     dropped, and the session then says it was lost.
//   - A session that is idle too long is closed with a reason the page shows (dexSessEnded):
//     15 minutes, or 2 with a transaction open. It is never silently replaced.
//   - Sessions are not offered where a connection cannot be held: clients run by exec (PMM's
//     loopback databases, ClusterIP services) and ClickHouse.

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

const (
	dexSessIdle     = 15 * time.Minute
	dexSessIdleTx   = 2 * time.Minute
	dexSessWarn     = time.Minute // how long before the idle limit the page is told
	dexSessMax      = 40
	dexSessKeepNote = 30 * time.Minute // how long an ended session's reason is kept
)

// dexSession is one tab's connection.
type dexSession struct {
	ID     string
	Target dexTarget
	Engine string
	DB     string // PostgreSQL: the database the connection is in; a different one needs a new session

	pg *pgconn.PgConn // PostgreSQL: for its cancel request, which carries a secret key

	run sync.Mutex // held while a statement runs

	mu         sync.Mutex // everything below
	ad         dexAdapter
	side       dexAdapter // a second connection to the same endpoint, for watching and cancelling
	peer       dexAdapter // the same as the session's own account, when that is another one (dexaccount.go)
	closed     string     // why it ended, "" while it lives
	created    time.Time
	last       time.Time
	extend     time.Time // "keep it open" moves the idle limit to here
	running    bool
	runSince   time.Time
	stmt       string
	ran        string // the last one, while it runs and after
	serverID   string // CONNECTION_ID(), pg_backend_pid(), CLIENT ID
	server     string // @@hostname:port, or the server's address
	standing   string // "replica" (PostgreSQL in recovery) or "read only" (MySQL's read_only)
	tx         dexTxState
	vkDB       string // Valkey: the database selected now
	triedIndex string // PostgreSQL: the index the open transaction was begun to try (dexindexkeep.go)
	txLimit    int    // MongoDB: transactionLifetimeLimitSeconds
	txEnd      string // how the last transaction ended: commit | rollback
	isolation  string
	autocommt  string
	changes    []dexSessChange
	runs       int
	unlocked   bool
	runAs      string             // the account asked for (dexRunAs), "" for the connection's own
	watch      *dexWatch          // the readings of the current or last run (dexwait.go)
	limits     map[string]float64 // the server's time limits in force, in seconds
	more       *dexMore           // the result being read page by page (dexmore.go)
}

type dexTxState struct {
	State      string    `json:"state"` // none | open | failed | multi (Valkey MULTI)
	Since      time.Time `json:"since,omitzero"`
	Statements int       `json:"statements,omitempty"`
	LimitS     int       `json:"limitS,omitempty"` // MongoDB ends it by itself after this long
	AgeMs      int64     `json:"ageMs,omitempty"`  // Since, by this clock: the browser's may differ
}

// dexSessChange is something a statement left behind in the session: a setting, a temporary
// table, the current database. Setup is the statement that makes it again (the Query Runner's
// Setup script).
type dexSessChange struct {
	Kind  string `json:"kind"` // set | temp | use | prepare | var | listen | cursor | lock | doc
	Name  string `json:"name"`
	Setup string `json:"setup"`
	Count int64  `json:"count,omitempty"` // doc: documents changed in the open transaction
}

// dexSessInfo is a session as the page shows it.
type dexSessInfo struct {
	ID           string          `json:"id"`
	ConnectionID string          `json:"connectionId"`
	Engine       string          `json:"engine"`
	Database     string          `json:"database,omitempty"`
	ServerID     string          `json:"serverId,omitempty"`
	Server       string          `json:"server,omitempty"`
	User         string          `json:"user,omitempty"`
	Standing     string          `json:"standing,omitempty"`
	StandingNote string          `json:"standingNote,omitempty"`
	Unlocked     bool            `json:"unlocked,omitempty"` // opened with writes armed
	RunAs        string          `json:"runAs,omitempty"`
	Tx           dexTxState      `json:"tx"`
	TxEnd        string          `json:"txEnd,omitempty"`
	Isolation    string          `json:"isolation,omitempty"`
	Autocommit   string          `json:"autocommit,omitempty"`
	Changes      []dexSessChange `json:"changes"`
	Runs         int             `json:"runs"`
	Running      bool            `json:"running"`
	RunningMs    int64           `json:"runningMs,omitempty"`
	Statement    string          `json:"statement,omitempty"`
	Created      time.Time       `json:"created"`
	IdleMs       int64           `json:"idleMs"`
	ClosesInMs   int             `json:"closesInMs"`
	Warn         bool            `json:"warn,omitempty"` // about to be closed for being idle
	Pooled       bool            `json:"pooled,omitempty"`
	Note         string          `json:"note,omitempty"`
	Closed       string          `json:"closed,omitempty"`
}

var dexSessions = struct {
	sync.Mutex
	m     map[string]*dexSession
	ended map[string]struct {
		why string
		at  time.Time
	}
	janitor sync.Once
}{m: map[string]*dexSession{}, ended: map[string]struct {
	why string
	at  time.Time
}{}}

// dexSessionable says whether a target can hold a session, and why not.
func dexSessionable(t dexTarget) string {
	if t.Conn.Transport == "exec" {
		why := "This database is reached by running its client inside the container, so no connection can be held. Each run is a connection of its own."
		if t.Conn.Exposable {
			why += " Expose it for the tools to give it an address, and it can hold one."
		}
		return why
	}
	if t.Conn.Engine == dexClickHouse {
		return "ClickHouse is reached over HTTP here: each run is a request of its own."
	}
	return ""
}

func dexSessionGet(id string) (*dexSession, error) {
	dexSessions.Lock()
	defer dexSessions.Unlock()
	if s := dexSessions.m[id]; s != nil {
		return s, nil
	}
	if e, ok := dexSessions.ended[id]; ok {
		return nil, fmt.Errorf("this session has ended: %s", e.why)
	}
	return nil, fmt.Errorf("this session has ended")
}

// dexSessionOpen connects and pins. The caller has resolved and authorized the target.
func (a *App) dexSessionOpen(ctx context.Context, t dexTarget, database string, allowWrites bool) (*dexSession, error) {
	if why := dexSessionable(t); why != "" {
		return nil, fmt.Errorf("%s", why)
	}
	dexSessions.Lock()
	n := len(dexSessions.m)
	dexSessions.Unlock()
	if n >= dexSessMax {
		return nil, fmt.Errorf("%d sessions are open, the most the Explorer keeps: close a tab first", n)
	}
	unlocked := a.dexUnlock(t, allowWrites)
	open := a.dexOpen
	if unlocked {
		open = a.dexOpenUnlocked
	}
	ad, err := open(ctx, t)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	s := &dexSession{ID: randHex(8), Target: t, Engine: t.Conn.Engine, DB: database, ad: ad,
		created: now, last: now, tx: dexTxState{State: "none"}, unlocked: unlocked}
	if m, ok := ad.(*dexMongoAdapter); ok && m.user != "" {
		s.Target.User = m.user
	}
	if err := s.pin(ctx, database); err != nil {
		ad.Close()
		return nil, err
	}
	s.readServer(ctx)
	dexSessions.Lock()
	dexSessions.m[s.ID] = s
	dexSessions.Unlock()
	dexSessions.janitor.Do(func() { go dexSessionJanitor() })
	return s, nil
}

func (s *dexSession) pin(ctx context.Context, database string) error {
	switch ad := s.ad.(type) {
	case *dexMySQLAdapter:
		c, err := ad.db.Conn(ctx)
		if err != nil {
			return dexMySQLError(err, ctx)
		}
		// A dropped connection must end the session, not be replaced by a new one that has none
		// of its state: the pool may never open a second connection.
		ad.db.SetMaxOpenConns(1)
		ad.db.SetConnMaxIdleTime(0)
		ad.pin = c
		// The pool connects with sql_mode='' for the Explorer's own reads. A session runs what an
		// application would, so it takes the server's.
		// Read, then set as a literal: ProxySQL cannot follow a SET from an expression and pins the
		// connection to one hostgroup, after which reads and writes fail with error 9006.
		var mode string
		if c.QueryRowContext(ctx, "SELECT @@GLOBAL.sql_mode").Scan(&mode) == nil && !strings.ContainsAny(mode, "'\\") {
			_, _ = c.ExecContext(ctx, "SET sql_mode='"+mode+"'")
		}
	case *dexPGAdapter:
		n, ok := ad.t.(*dexPGNet)
		if !ok {
			return fmt.Errorf("this connection cannot be held")
		}
		db := ad.db(database)
		pool, err := n.pool(db)
		if err != nil {
			return dexPGError(err, ctx)
		}
		c, err := pool.Conn(ctx)
		if err != nil {
			return dexPGError(err, ctx)
		}
		n.pin, n.pinDB, s.DB = c, db, db
		_ = c.Raw(func(dc any) error {
			if pc, ok := dc.(*stdlib.Conn); ok {
				s.pg = pc.Conn().PgConn()
			}
			return nil
		})
	case *dexValkeyAdapter:
		n, _ := strconv.Atoi(database)
		c, derr := ad.conn(ctx, n)
		if derr != nil {
			return derr
		}
		c.name(ctx, s.tag())
		ad.pin, ad.pinDB = c, n
	case *dexMongoAdapter:
		sess, err := ad.client.StartSession()
		if err != nil {
			return dexMongoError(err, ctx)
		}
		ad.sess = sess
	default:
		return fmt.Errorf("this connection cannot be held")
	}
	return nil
}

// sqlConn is the pinned connection of a MySQL or PostgreSQL session, nil for the others.
func (s *dexSession) sqlConn() *sql.Conn {
	switch ad := s.ad.(type) {
	case *dexMySQLAdapter:
		return ad.pin
	case *dexPGAdapter:
		if n, ok := ad.t.(*dexPGNet); ok {
			return n.pin
		}
	}
	return nil
}

// readServer learns who the server thinks this session is.
func (s *dexSession) readServer(ctx context.Context) {
	s.readLimits(ctx)
	c := s.sqlConn()
	var id, host, iso, ac, stand sql.NullString
	switch s.Engine {
	case dexMySQL:
		s.ad.(*dexMySQLAdapter).zone = dexMySQLZone(ctx, c)
		_ = c.QueryRowContext(ctx, "SELECT CONNECTION_ID(), @@autocommit").Scan(&id, &ac)
		_ = c.QueryRowContext(ctx, dexServerMySQL).Scan(&host)
		stand = dexStandingMySQL(ctx, c)
		// transaction_isolation is MySQL 5.7.20+ and MariaDB 11.1+; tx_isolation before.
		if c.QueryRowContext(ctx, "SELECT @@transaction_isolation").Scan(&iso) != nil {
			_ = c.QueryRowContext(ctx, "SELECT @@tx_isolation").Scan(&iso)
		}
	case dexPostgres:
		// Two questions: ProxySQL answers one that starts with pg_backend_pid() itself, with its own
		// id for this connection and nothing else.
		_ = c.QueryRowContext(ctx, dexOwn("SELECT pg_backend_pid()::text")).Scan(&id)
		_ = c.QueryRowContext(ctx, dexOwn("SELECT current_setting('transaction_isolation')")).Scan(&iso)
		_ = c.QueryRowContext(ctx, dexOwn(dexServerPG)).Scan(&host)
		_ = c.QueryRowContext(ctx, dexOwn("SELECT CASE WHEN pg_is_in_recovery() THEN 'replica' ELSE '' END")).Scan(&stand)
	case dexValkey:
		if p := s.ad.(*dexValkeyAdapter).pin; p != nil {
			if v, err := p.do(ctx, "CLIENT", "ID"); err == nil {
				id.String = v.text()
			}
			if v, err := p.do(ctx, "ROLE"); err == nil && v.Kind != dexRESPError && len(v.Items) > 0 {
				stand = sql.NullString{String: map[bool]string{true: "replica"}[v.Items[0].text() == "slave"], Valid: true}
			}
			s.readValkeyClient(ctx)
		}
	case dexMongoDB:
		if ms := s.ad.(*dexMongoAdapter).sess; ms != nil {
			if _, b, ok := ms.ID().Lookup("id").BinaryOK(); ok {
				id.String = fmt.Sprintf("%x", b)
			}
		}
		if h, err := dexMongoSays(ctx, s.ad.(*dexMongoAdapter).client); err == nil {
			stand = sql.NullString{String: map[bool]string{true: "secondary"}[h.Secondary], Valid: true}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if id.String != "" {
		s.serverID = id.String
	}
	if host.String != "" {
		s.server = host.String
	}
	if stand.Valid {
		s.standing = stand.String
	}
	if iso.String != "" {
		s.isolation = strings.ReplaceAll(strings.ToUpper(iso.String), "-", " ")
	}
	if ac.Valid {
		s.autocommt = map[string]string{"1": "on", "0": "off"}[ac.String]
	}
}

// dexSessionSide is a second connection to the server the session is on, kept for as long as the
// session: it reads what the server says about the first, and ends its statement. Never the pinned
// connection. Through a proxy or a load-balanced address a new connection can land on another
// member, where the same connection id is somebody else's, so it is opened on the member itself
// and given out only when that server says it is the same one.
func (a *App) dexSessionSide(ctx context.Context, s *dexSession) (dexAdapter, error) {
	return a.dexSessionSecond(ctx, s, false)
}

// dexSessionSecond opens and keeps that connection: as the usual account, or as the session's own
// (dexSessionPeer).
func (a *App) dexSessionSecond(ctx context.Context, s *dexSession, own bool) (dexAdapter, error) {
	slot := &s.side
	if own {
		slot = &s.peer
	}
	s.mu.Lock()
	have, server, as := *slot, s.server, s.runAs
	s.mu.Unlock()
	if have != nil {
		return have, nil
	}
	t := s.Target
	if as != "" && !own { // what watches and ends its statements needs the usual account's privileges
		own, err := a.dexResolve(ctx, t.Conn.ID)
		if err != nil {
			return nil, err
		}
		t = own
	}
	if dexThroughProxy(t) {
		m, ok := a.dexOnServer(ctx, t, server)
		if !ok {
			return nil, fmt.Errorf("the server behind this connection (%s) is not a node DBCanvas can reach directly", server)
		}
		if own {
			m.User, m.Pass, m.Conn.User = t.User, t.Pass, t.User
		}
		t = m
	}
	var ad dexAdapter
	for i := 0; ; i++ {
		c, err := a.dexOpen(ctx, t)
		if err != nil {
			return nil, err
		}
		if at := dexServerOf(ctx, c); at == "" || server == "" || dexSameServer(at, server) {
			ad = c
			break
		}
		c.Close()
		if i == 5 {
			return nil, fmt.Errorf("a second connection did not reach the same server (%s)", server)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if *slot != nil || s.closed != "" {
		ad.Close()
		if *slot == nil {
			return nil, fmt.Errorf("this session has ended")
		}
		return *slot, nil
	}
	*slot = ad
	return ad, nil
}

const (
	dexServerMySQL = "SELECT CONCAT(@@hostname, ':', @@port)"
	dexServerPG    = "SELECT coalesce(host(inet_server_addr())||':'||inet_server_port(), 'local')"
)

// dexServerOf asks a connection which server it is on, "" where that is not known.
func dexServerOf(ctx context.Context, ad dexAdapter) string {
	switch ad := ad.(type) {
	case *dexMySQLAdapter:
		var at sql.NullString
		_ = ad.db.QueryRowContext(ctx, dexServerMySQL).Scan(&at)
		return at.String
	case *dexPGAdapter:
		if set, derr := ad.t.exec(ctx, ad.defaultDB, dexOwn(dexServerPG), 1); derr == nil && len(set.Rows) == 1 {
			return dexStr(set.Rows[0][0])
		}
	}
	return ""
}

func (s *dexSession) setRunAs(user string) {
	s.mu.Lock()
	s.runAs = user
	s.mu.Unlock()
}

func (s *dexSession) end(why string) {
	dexSessions.Lock()
	if dexSessions.m[s.ID] == s {
		delete(dexSessions.m, s.ID)
		dexSessions.ended[s.ID] = struct {
			why string
			at  time.Time
		}{why, time.Now()}
	}
	dexSessions.Unlock()
	s.mu.Lock()
	if s.closed != "" {
		s.mu.Unlock()
		return
	}
	s.closed = why
	ad, side, peer, more := s.ad, s.side, s.peer, s.more
	s.side, s.peer, s.more = nil, nil, nil
	s.mu.Unlock()
	go func() { // Close can wait on a statement still in flight.
		if more != nil {
			more.drop(true)
		}
		if side != nil {
			side.Close()
		}
		if peer != nil {
			peer.Close()
		}
		switch x := ad.(type) {
		case *dexMySQLAdapter:
			if x.pin != nil {
				x.pin.Close()
			}
		case *dexPGAdapter:
			if n, ok := x.t.(*dexPGNet); ok && n.pin != nil {
				n.pin.Close()
			}
		case *dexValkeyAdapter:
			if x.pin != nil {
				x.pin.Close()
			}
		case *dexMongoAdapter:
			if x.sess != nil {
				x.sess.EndSession(context.Background())
			}
		}
		ad.Close()
	}()
}

// limit is when this session is closed for being idle. s.mu is held.
func (s *dexSession) limit() time.Time {
	d := dexSessIdle
	if s.tx.State != "none" {
		d = dexSessIdleTx
	}
	at := s.last.Add(d)
	if s.extend.After(at) {
		at = s.extend
	}
	return at
}

func (s *dexSession) idleWhy() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tx.State != "none" {
		return "it was idle for 2 minutes with a transaction open, which was rolled back"
	}
	return "it was idle for 15 minutes"
}

func dexSessionJanitor() {
	for range time.Tick(5 * time.Second) {
		now := time.Now()
		var idle []*dexSession
		dexSessions.Lock()
		for _, s := range dexSessions.m {
			s.mu.Lock()
			if !s.running && now.After(s.limit()) {
				idle = append(idle, s)
			}
			s.mu.Unlock()
		}
		for id, e := range dexSessions.ended {
			if now.Sub(e.at) > dexSessKeepNote {
				delete(dexSessions.ended, id)
			}
		}
		dexSessions.Unlock()
		for _, s := range idle {
			s.end(s.idleWhy())
		}
	}
}

func (s *dexSession) info() dexSessInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	in := dexSessInfo{ID: s.ID, ConnectionID: s.Target.Conn.ID, Engine: s.Engine, Database: s.DB,
		ServerID: s.serverID, Server: s.server, User: s.Target.User, RunAs: s.runAs, Standing: s.standing, StandingNote: dexStandingNote(s.Engine, s.standing), Unlocked: s.unlocked, Tx: s.tx, TxEnd: s.txEnd, Isolation: s.isolation,
		Autocommit: s.autocommt, Changes: append([]dexSessChange{}, s.changes...), Runs: s.runs,
		Running: s.running, Created: s.created, IdleMs: now.Sub(s.last).Milliseconds(),
		ClosesInMs: max(0, int(s.limit().Sub(now).Milliseconds())), Closed: s.closed}
	if s.tx.State != "none" {
		in.Tx.AgeMs = now.Sub(s.tx.Since).Milliseconds()
		if s.tx.LimitS > 0 && s.tx.State == "open" && in.Tx.AgeMs > int64(s.tx.LimitS)*1000 {
			in.Tx.State = "failed" // the server has ended it, and says so to the next operation
		}
	}
	if s.running {
		in.RunningMs, in.Statement, in.IdleMs = now.Sub(s.runSince).Milliseconds(), s.stmt, 0
	}
	in.Warn = !s.running && in.ClosesInMs < int(dexSessWarn.Milliseconds())
	if s.Engine == dexValkey && s.vkDB != "" {
		in.Database = s.vkDB
	}
	switch kind := s.Target.proxy(); {
	case kind == "haproxy" || kind == "router" || s.Target.service():
		in.Note = "Through " + firstNonEmpty(dexProxyNames[kind], "a Kubernetes Service") + ", which put this session on " + firstNonEmpty(s.server, "one server") + ". It stays there for as long as it is open."
	case kind == "proxysql":
		in.Pooled = true
		in.Standing, in.StandingNote = "", "" // each question about it may have gone to another member
		in.Note = "Through ProxySQL. Its rules can send each statement outside a transaction to a different member, so temporary tables and variables may not be there for the next one."
	case kind == "pgbouncer":
		in.Pooled = true
		in.Note = "Through PgBouncer. In transaction pooling each transaction may run on a different server connection, so settings and temporary tables do not last between statements."
	}
	return in
}

// ---------------------------------------------------------------- running a statement

// dexSessionQuery runs one submission on the session's connection. ctx is the request's: when it
// ends, by the timeout or by Cancel, the statement is ended on the server and the session lives.
func (a *App) dexSessionQuery(ctx context.Context, s *dexSession, req dexQueryRequest) dexResult {
	return a.dexSessionHold(ctx, s, req, func(run context.Context, req dexQueryRequest) (dexResult, error) {
		return dexCosted(run, s.ad, req)
	})
}

// dexSessionHold holds the session's connection for as long as fn runs, with the same busy, cancel
// and lost-connection rules as one statement. fn is given a context that outlives a cancel, so it
// can still roll back or clean up after the server has ended its statement; the statements in the
// result's sets are what the session's transaction state is read from.
func (a *App) dexSessionHold(ctx context.Context, s *dexSession, req dexQueryRequest, fn func(context.Context, dexQueryRequest) (dexResult, error)) dexResult {
	fail := func(code, msg string) dexResult {
		return dexResult{Engine: s.Engine, Error: &dexError{Engine: s.Engine, Code: code, Message: msg, Display: msg}}
	}
	if !s.run.TryLock() {
		return fail("DBX_BUSY", "this session is still running a statement: cancel it, or run this in another tab")
	}
	defer s.run.Unlock()
	text := strings.TrimSpace(req.SQL + req.Command)
	if s.Engine == dexMongoDB {
		text = dexStatementOf(req)
	}
	s.mu.Lock()
	if s.closed != "" {
		s.mu.Unlock()
		return fail("DBX_SESSION", "this session has ended: "+s.closed)
	}
	// A run nobody asked for just now does not count as use while a transaction is open: Watch
	// would otherwise hold its locks and its snapshot for as long as it watches.
	idle := req.Passive && s.tx.State != "none"
	last := s.last
	if idle && time.Now().After(s.limit()) {
		s.mu.Unlock()
		why := s.idleWhy()
		s.end(why)
		return fail("DBX_SESSION", "this session has ended: "+why)
	}
	s.running, s.runSince, s.stmt, s.ran = true, time.Now(), text, text
	s.mu.Unlock()
	s.dropMore(ctx)

	// The statement's own context outlives the request's by the time the server needs to end it.
	run, hard := context.WithCancel(context.WithoutCancel(ctx))
	defer hard()
	done := make(chan struct{})
	watch := make(chan struct{})
	lost, cut := false, false
	go func() {
		defer close(watch)
		select {
		case <-done:
			return
		case <-ctx.Done():
		}
		cut = true
		// Not waited for: PostgreSQL's cancel request can go on waiting for the server to hang up
		// after the statement has ended.
		kctx, kc := context.WithTimeout(context.Background(), 10*time.Second)
		go func() { defer kc(); _ = a.dexSessionKill(kctx, s) }()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			lost = true
			hard()
		}
	}()
	req.Tag = s.tag()
	watched := a.dexWatchStart(ctx, s)
	res, err := fn(run, req)
	close(done)
	<-watch
	if err != nil {
		res.Engine, res.Error = s.Engine, dexAsDexError(s.Engine, err)
	}
	if cut && res.Error == nil {
		res.Warnings = append(res.Warnings, "It was asked to stop, but had ended by then: what is shown is its result.")
	}
	if cut && res.Error != nil {
		msg := "the statement was cancelled"
		code := "DBX_CANCELED"
		if ctx.Err() == context.DeadlineExceeded {
			msg, code = "the statement exceeded its time limit and was ended on the server", "DBX_TIMEOUT"
		}
		res.Error = &dexError{Engine: s.Engine, Code: code, Message: msg, Display: msg, ElapsedMs: res.DurationMs}
	}
	s.after(run, req, &res)
	if idle {
		s.mu.Lock()
		s.last = last
		s.mu.Unlock()
	}
	watched(&res)
	if lost || s.dead(run, res.Error) {
		why := "the connection was lost"
		if lost {
			why = "the server did not end the statement when asked, so the connection was dropped"
		}
		s.end(why)
	}
	return res
}

// dead: the driver reports the connection itself gone.
func (s *dexSession) dead(ctx context.Context, e *dexError) bool {
	if e == nil {
		return false
	}
	m := strings.ToLower(e.Message)
	for _, w := range []string{"invalid connection", "bad connection", "broken pipe", "connection reset", "conn closed", "unexpected eof", "closed network", "server has gone away", "lost connection", "terminating connection"} {
		if strings.Contains(m, w) {
			return true
		}
	}
	return false
}

var (
	dexReSet    = regexp.MustCompile(`(?is)^\s*SET\s+(?:(SESSION|LOCAL|GLOBAL|PERSIST|PERSIST_ONLY)\s+)?(.+)$`)
	dexReTemp   = regexp.MustCompile("(?is)^\\s*CREATE\\s+(?:(?:GLOBAL|LOCAL)\\s+)?TEMP(?:ORARY)?\\s+TABLE\\s+(?:IF\\s+NOT\\s+EXISTS\\s+)?([`\"\\w.$]+)")
	dexReUse    = regexp.MustCompile("(?is)^\\s*USE\\s+([`\\w$-]+)")
	dexRePrep   = regexp.MustCompile("(?is)^\\s*PREPARE\\s+([`\"\\w$]+)")
	dexReName   = regexp.MustCompile("^(?:@@(?:session\\.|local\\.)?|@)?[`\"\\w.$ ]+?\\s*(?::?=|\\bTO\\b)")
	dexReAuto   = regexp.MustCompile(`(?is)^SET\s+(?:(?:SESSION|LOCAL)\s+|@@(?:session\.|local\.)?)?autocommit\s*:?=\s*(\w+)$`)
	dexReGone   = regexp.MustCompile("(?is)^(DROP\\s+(?:TEMPORARY\\s+)?TABLE|(?:DEALLOCATE|DROP)(?:\\s+PREPARE)?|RESET|DISCARD)\\s+(?:IF\\s+EXISTS\\s+)?([`\"\\w.$]+)")
	dexReEnd    = regexp.MustCompile(`(?i)^(COMMIT|END|ROLLBACK)(?:\s+(?:WORK|TRANSACTION|AND)\b[^;]*)?[\s;]*$`)
	dexReWork   = regexp.MustCompile(`(?i)^(COMMIT|ROLLBACK)(\s+(WORK|AND\s+(NO\s+)?CHAIN).*)?$`)
	dexImplicit = map[string]bool{"CREATE": true, "ALTER": true, "DROP": true, "TRUNCATE": true, "RENAME": true,
		"GRANT": true, "REVOKE": true, "ANALYZE": true, "OPTIMIZE": true, "REPAIR": true, "FLUSH": true, "RESET": true, "LOCK": true}
)

// dexSessNote reads what one successful statement does to a session: the transaction it opens or
// ends (MySQL has no way to ask), and what it leaves behind.
func dexSessNote(engine, stmt string, tx dexTxState, autocommit string, now time.Time) (dexTxState, *dexSessChange) {
	bare := strings.TrimSpace(strings.TrimRight(dexStripLeadingComments(stmt), "; \n\t"))
	verb := dexVerbOf(bare)
	var ch *dexSessChange
	if m := dexReTemp.FindStringSubmatch(bare); m != nil {
		ch = &dexSessChange{Kind: "temp", Name: strings.Trim(m[1], "`\""), Setup: bare}
	} else if m := dexReUse.FindStringSubmatch(bare); m != nil && engine == dexMySQL {
		ch = &dexSessChange{Kind: "use", Name: strings.Trim(m[1], "`"), Setup: bare}
	} else if m := dexRePrep.FindStringSubmatch(bare); m != nil {
		ch = &dexSessChange{Kind: "prepare", Name: strings.Trim(m[1], "`\""), Setup: bare}
	} else if m := dexReSet.FindStringSubmatch(bare); m != nil {
		scope := strings.ToUpper(m[1])
		rest := strings.TrimSpace(m[2])
		up := strings.ToUpper(rest)
		// GLOBAL is the server's, and SET LOCAL ends with the transaction: neither is the session's.
		// SET PASSWORD changes an account, and its text is a secret.
		if strings.HasPrefix(up, "PASSWORD") {
			scope = "GLOBAL"
		}
		if scope != "GLOBAL" && scope != "PERSIST" && scope != "PERSIST_ONLY" && scope != "LOCAL" || engine == dexMySQL && scope == "LOCAL" {
			name := rest
			if strings.Contains(up, "ISOLATION LEVEL") {
				name = "isolation level"
			} else if n := dexReName.FindString(rest); n != "" {
				name = strings.TrimSpace(strings.TrimRight(regexp.MustCompile(`(?i)\s*(:?=|\bTO)$`).ReplaceAllString(n, ""), " "))
			} else if strings.HasPrefix(up, "TRANSACTION") {
				name = "transaction"
			} else if i := strings.IndexAny(rest, " ="); i > 0 {
				name = rest[:i]
			}
			kind := "set"
			if strings.HasPrefix(name, "@") && !strings.HasPrefix(name, "@@") {
				kind = "var"
			}
			// SET TRANSACTION without SESSION is the next transaction only.
			if !(strings.HasPrefix(up, "TRANSACTION") && scope == "") {
				ch = &dexSessChange{Kind: kind, Name: name, Setup: bare}
			}
		}
	}
	if engine != dexMySQL {
		return tx, ch // PostgreSQL's driver reports the state itself
	}
	open := func() dexTxState { return dexTxState{State: "open", Since: now, Statements: 1} }
	none := dexTxState{State: "none"}
	up := strings.ToUpper(bare)
	switch {
	case autocommit == "off" && dexSetsAutocommit(bare) == "on": // turning it on commits
		return none, ch
	case verb == "BEGIN" || strings.HasPrefix(up, "START TRANSACTION"):
		return dexTxState{State: "open", Since: now}, ch
	case dexReWork.MatchString(up):
		if strings.Contains(up, "AND CHAIN") {
			return dexTxState{State: "open", Since: now}, ch
		}
		return none, ch
	case dexImplicit[verb] && (ch == nil || ch.Kind != "temp"):
		return none, ch
	case tx.State == "open":
		tx.Statements++
		return tx, ch
	case autocommit == "off" && (verb == "SELECT" || verb == "INSERT" || verb == "UPDATE" || verb == "DELETE" || verb == "REPLACE" || verb == "CALL"):
		return open(), ch
	}
	return tx, ch
}

var (
	dexReAssigned = regexp.MustCompile("@((?:[\\w.$]|[^\\x00-\\x7f])+|`[^`]+`)\\s*:=")
	dexReIntoVars = regexp.MustCompile("(?i)\\bINTO\\s+(@[^;()]+?)(?:\\s+FROM\\b|\\s+FOR\\b|\\s+LOCK\\b|\\s+WHERE\\b|\\s*;?\\s*$)")
	dexReSetVars  = regexp.MustCompile("(?i)(?:^\\s*SET\\s+|,\\s*)@((?:[\\w.$]|[^\\x00-\\x7f])+|`[^`]+`)\\s*:?=")
)

// dexSessVars is the user variables a MySQL statement gives a value: with := anywhere in it, with
// SELECT … INTO @x, and every one of a SET. A read is its own Setup; a write is not, since making
// the session again must not write twice.
func dexSessVars(stmt string) []dexSessChange {
	bare := strings.TrimSpace(strings.TrimRight(dexStripLeadingComments(stmt), "; \n\t"))
	text, setup := dexBlank(dexMySQL, bare), ""
	switch dexVerbOf(bare) {
	case "SET":
		setup = bare
	case "SELECT", "WITH", "DO", "TABLE", "VALUES":
		setup = bare
	case "INSERT", "UPDATE", "DELETE", "REPLACE", "CALL":
	default:
		return nil // PREPARE and CREATE only carry the text
	}
	var out []dexSessChange
	seen := map[string]bool{}
	add := func(name string) {
		name = "@" + strings.Trim(strings.TrimSpace(name), "`")
		if k := strings.ToLower(name); !seen[k] {
			seen[k] = true
			out = append(out, dexSessChange{Kind: "var", Name: name, Setup: setup})
		}
	}
	for _, m := range dexReAssigned.FindAllStringSubmatchIndex(text, -1) {
		if m[0] == 0 || text[m[0]-1] != '@' { // @@x is a setting
			add(text[m[2]:m[3]])
		}
	}
	for _, m := range dexReIntoVars.FindAllStringSubmatch(text, -1) {
		for _, v := range strings.Split(m[1], ",") {
			if v = strings.TrimSpace(v); strings.HasPrefix(v, "@") && !strings.HasPrefix(v, "@@") {
				add(v[1:])
			}
		}
	}
	if setup != "" && strings.EqualFold(dexFirstWord(bare), "SET") {
		for _, m := range dexReSetVars.FindAllStringSubmatch(text, -1) {
			add(m[1])
		}
	}
	return out
}

// dexSetsAutocommit is what a statement sets autocommit to, "" when it does not.
func dexSetsAutocommit(stmt string) string {
	m := dexReAuto.FindStringSubmatch(strings.TrimSpace(strings.TrimRight(dexStripLeadingComments(stmt), "; \n\t")))
	if m == nil {
		return ""
	}
	if v := strings.ToUpper(m[1]); v == "0" || v == "OFF" || v == "FALSE" {
		return "off"
	}
	return "on"
}

// dexSessForget takes out of the changes what a statement undid: a dropped temporary table, a
// deallocated prepared statement, RESET and DISCARD.
func dexSessForget(list []dexSessChange, stmt string) []dexSessChange {
	m := dexReGone.FindStringSubmatch(dexStripLeadingComments(stmt))
	if m == nil {
		return list
	}
	verb, name := strings.ToUpper(m[1]), strings.Trim(m[2], "`\"")
	all := strings.EqualFold(name, "ALL")
	var out []dexSessChange
	for _, c := range list {
		gone := strings.EqualFold(c.Name, name)
		switch {
		case verb == "DISCARD":
			gone = all || c.Kind == "temp" && strings.HasPrefix(strings.ToUpper(name), "TEMP")
		case strings.HasSuffix(verb, "TABLE"):
			gone = gone && c.Kind == "temp"
		case verb == "RESET":
			gone = c.Kind == "set" && (all || gone)
		default:
			gone = c.Kind == "prepare" && (all || gone)
		}
		if !gone {
			out = append(out, c)
		}
	}
	return out
}

// after records what a finished submission did to the session.
func (s *dexSession) after(ctx context.Context, req dexQueryRequest, res *dexResult) {
	now := time.Now()
	s.mu.Lock()
	tx, ac, changes, txEnd := s.tx, s.autocommt, s.changes, s.txEnd
	s.mu.Unlock()
	reread := false
	defer func() { s.truth(ctx, res) }()
	if !req.Explain && (s.Engine == dexMySQL || s.Engine == dexPostgres) {
		for _, set := range res.Sets {
			var ch *dexSessChange
			tx, ch = dexSessNote(s.Engine, set.Statement, tx, ac, now)
			if v := dexSetsAutocommit(set.Statement); v != "" && s.Engine == dexMySQL {
				ac = v
			}
			if m := dexReEnd.FindStringSubmatch(dexStripLeadingComments(set.Statement)); m != nil {
				txEnd = map[bool]string{true: "rollback", false: "commit"}[strings.EqualFold(m[1], "ROLLBACK")]
			}
			changes = dexSessForget(changes, set.Statement)
			if s.Engine == dexMySQL {
				for _, v := range dexSessVars(set.Statement) {
					changes = dexSessAddChange(changes, v)
				}
			}
			if ch != nil {
				changes = dexSessAddChange(changes, *ch)
				reread = reread || ch.Kind == "set"
			}
		}
	}
	switch s.Engine {
	case dexMySQL:
		// A deadlock, or a lock wait timeout with innodb_rollback_on_timeout, ends the transaction.
		if res.Error != nil && res.Error.Code == "1213" {
			tx = dexTxState{State: "none"}
		}
	case dexPostgres:
		if st := dexPGTxStatus(s.sqlConn()); st != 0 {
			state := map[byte]string{'I': "none", 'T': "open", 'E': "failed"}[st]
			if state == "none" {
				tx = dexTxState{State: "none"}
				s.triedIndex = ""
			} else {
				if tx.State == "none" {
					tx = dexTxState{Since: now}
				}
				tx.State = state
				tx.Statements += len(res.Sets)
			}
		}
	case dexMongoDB:
		if m, ok := s.ad.(*dexMongoAdapter); ok {
			tx, changes = dexMongoTxAfter(tx, m.inTx, s.txLimit, changes, res, now)
			s.mu.Lock()
			txEnd = s.txEnd // mongoTx sets it
			s.mu.Unlock()
		}
	case dexValkey:
		// One submission can hold several commands; each that was answered left a set. A failed
		// EXEC ends the transaction as well.
		var cmds []string
		for _, set := range res.Sets {
			cmds = append(cmds, set.Statement)
		}
		if lines, err := dexValkeyLines(req.Command); res.Error != nil && err == nil && len(lines) > len(cmds) && strings.EqualFold(dexFirstWord(lines[len(cmds)].Text), "EXEC") {
			cmds = append(cmds, "EXEC")
		}
		for _, cmd := range cmds {
			switch strings.ToUpper(dexFirstWord(cmd)) {
			case "MULTI":
				tx = dexTxState{State: "multi", Since: now}
			case "EXEC", "DISCARD", "RESET":
				tx = dexTxState{State: "none"}
			default:
				if tx.State == "multi" {
					tx.Statements++
				}
			}
		}
	}
	s.mu.Lock()
	s.tx, s.txEnd, s.autocommt, s.changes, s.running, s.stmt = tx, txEnd, ac, changes, false, ""
	s.last = time.Now()
	s.runs++
	s.mu.Unlock()
	if reread && res.Error == nil && ctx.Err() == nil {
		s.readServer(ctx)
	}
}

func dexSessAddChange(list []dexSessChange, ch dexSessChange) []dexSessChange {
	out := make([]dexSessChange, 0, len(list)+1)
	for _, c := range list {
		if c.Kind == ch.Kind && (strings.EqualFold(c.Name, ch.Name) || c.Kind == "use") {
			continue
		}
		out = append(out, c)
	}
	return append(out, ch)
}

// dexPGTxStatus is the transaction state PostgreSQL sent with its last ReadyForQuery: 'I' idle,
// 'T' in a transaction, 'E' in a failed one. 0 when it cannot be read.
func dexPGTxStatus(c *sql.Conn) (st byte) {
	if c == nil {
		return 0
	}
	_ = c.Raw(func(dc any) error {
		if pc, ok := dc.(*stdlib.Conn); ok {
			st = pc.Conn().PgConn().TxStatus()
		}
		return nil
	})
	return st
}

// dexSessionBackend is where the session's statement is running now: a second connection to that
// server, and the statement's connection id there. release gives the connection back.
//
// Behind ProxySQL both change from statement to statement: CONNECTION_ID() is ProxySQL's own
// answer, its rules send reads and writes to different members, and a KILL sent through it does
// not reach the member (3.0 with PXC 8.4). So the statement is looked for on the members
// themselves, by the tag it carries.
func (a *App) dexSessionBackend(ctx context.Context, s *dexSession) (ad dexAdapter, id string, release func(), err error) {
	s.mu.Lock()
	id = s.serverID
	s.mu.Unlock()
	if s.Target.proxy() != "proxysql" {
		if _, err := strconv.ParseInt(id, 10, 64); err != nil {
			return nil, "", nil, fmt.Errorf("the server's id for this session is not known")
		}
		ad, err = a.dexSessionSide(ctx, s)
		return ad, id, func() {}, err
	}
	return a.dexByTag(ctx, s)
}

// dexByTag finds the statement a session is running on the servers behind its proxy, by its tag.
func (a *App) dexByTag(ctx context.Context, s *dexSession) (ad dexAdapter, id string, release func(), err error) {
	// The tag is put together on the server, or this would find another search for it.
	find := "SELECT ID FROM information_schema.PROCESSLIST WHERE ID <> CONNECTION_ID() AND INFO LIKE CONCAT('%dbcanvas-dex-', '" + s.ID + "%')"
	if s.Engine == dexPostgres {
		find = "SELECT pid FROM pg_stat_activity WHERE pid <> pg_backend_pid() AND state = 'active' AND query LIKE '%dbcanvas-dex-' || '" + s.ID + "%'"
	}
	for _, t := range a.dexServersBehind(ctx, s.Target) {
		c, err := a.dexOpen(ctx, t)
		if err != nil {
			continue
		}
		set, _ := c.Query(ctx, dexQueryRequest{SQL: find, Limit: 1})
		if set.Error == nil && len(set.Sets) == 1 && len(set.Sets[0].Rows) == 1 {
			return c, dexStr(set.Sets[0].Rows[0][0]), func() { c.Close() }, nil
		}
		c.Close()
	}
	return nil, "", nil, fmt.Errorf("the statement was not found on any member behind the proxy")
}

// tag marks the session's statements on the server (dexTagged).
func (s *dexSession) tag() string { return "dbcanvas-dex-" + s.ID }

// dexSessionKill ends the statement a session is running, on the server.
func (a *App) dexSessionKill(ctx context.Context, s *dexSession) error {
	switch {
	case s.Engine == dexMongoDB:
		return a.dexMongoKillOwn(ctx, s)
	case s.Target.proxy() == "pgbouncer":
		// The protocol's own cancel: the pooler passes it on to the backend it lent this client,
		// which need not be the one it had when the session opened. An operator runs several poolers
		// behind one address, and the request can reach another than the session's, which drops it.
		if s.Target.K8s == nil {
			return s.pg.CancelRequest(ctx)
		}
	}
	find := a.dexSessionBackend
	if s.Target.proxy() == "pgbouncer" {
		find = a.dexByTag
	}
	ad, id, release, err := find(ctx, s)
	if err != nil {
		if s.pg != nil { // On the wrong server this does nothing: it carries a secret key.
			return s.pg.CancelRequest(ctx)
		}
		return err
	}
	defer release()
	switch ad := ad.(type) {
	case *dexPGAdapter:
		if _, derr := ad.t.exec(ctx, ad.defaultDB, dexOwn("SELECT pg_cancel_backend("+id+")"), 1); derr != nil {
			err = derr
		}
	case *dexMySQLAdapter:
		_, err = ad.db.ExecContext(ctx, "KILL QUERY "+id)
	case *dexValkeyAdapter:
		ad, id = dexVkAt(s, ad, id)
		c, derr := ad.conn(ctx, 0)
		if derr != nil {
			return derr
		}
		defer c.Close()
		_, err = c.do(ctx, "CLIENT", "UNBLOCK", id)
	}
	return err
}

// ---------------------------------------------------------------- HTTP

func dexSessRoutes() []apiRoute {
	return []apiRoute{
		{Method: "GET", Path: "/api/dbexplorer/sessions", Group: gExplorer, Handler: m((*App).handleDexSessions),
			Summary: "The Explorer's open sessions: each a held server connection, with its transaction state and when it is closed for being idle."},
		{Method: "POST", Path: "/api/dbexplorer/sessions", Group: gExplorer, Handler: m((*App).handleDexSessionOpen),
			Summary: "Open a session on a connection: {\"connectionId\", \"database\"}, and \"runAs\" for another account DBCanvas holds on the node. Queries that name it (sessionId) run on that one server connection, so transactions, settings and temporary tables hold."},
		{Method: "GET", Path: "/api/dbexplorer/sessions/{ses}", Group: gExplorer, Handler: m((*App).handleDexSessionGet),
			Summary: "One session: its server connection id, transaction state, what it changed, and what it is running."},
		{Method: "DELETE", Path: "/api/dbexplorer/sessions/{ses}", Group: gExplorer, Handler: m((*App).handleDexSessionClose),
			Summary: "Close a session. An open transaction is rolled back by the server."},
		{Method: "POST", Path: "/api/dbexplorer/sessions/{ses}/keep", Group: gExplorer, Handler: m((*App).handleDexSessionKeep),
			Summary: "Keep an idle session open for another 15 minutes."},
		{Method: "POST", Path: "/api/dbexplorer/sessions/{ses}/tx", Group: gExplorer, Handler: m((*App).handleDexMongoTx),
			Summary: "Begin, commit or roll back a transaction on a MongoDB session: {\"action\": \"begin\", \"commit\" or \"rollback\"}. On a replica set's primary or through mongos. On the other engines a transaction is a statement."},
		{Method: "POST", Path: "/api/dbexplorer/sessions/{ses}/reset", Group: gExplorer, Handler: m((*App).handleDexSessionReset),
			Summary: "Start the session over: the connection is replaced, so its transaction, settings and temporary tables are gone."},
	}
}

func (a *App) handleDexSessions(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	dexSessions.Lock()
	list := make([]*dexSession, 0, len(dexSessions.m))
	for _, s := range dexSessions.m {
		list = append(list, s)
	}
	dexSessions.Unlock()
	out := make([]dexSessInfo, 0, len(list))
	for _, s := range list {
		out = append(out, s.info())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	writeJSON(w, http.StatusOK, map[string]any{"sessions": out})
}

func (a *App) handleDexSessionOpen(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var in struct {
		ConnectionID string `json:"connectionId"`
		Database     string `json:"database"`
		AllowWrites  bool   `json:"allowWrites"`
		RunAs        string `json:"runAs"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	t, err := a.dexResolve(ctx, in.ConnectionID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	if why := dexSessionable(t); why != "" {
		writeJSON(w, http.StatusOK, map[string]any{"unavailable": why})
		return
	}
	if t, err = a.dexRunAs(ctx, t, in.RunAs); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s, err := a.dexSessionOpen(ctx, t, in.Database, in.AllowWrites)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": dexAsDexError(t.Conn.Engine, err)})
		return
	}
	s.setRunAs(in.RunAs)
	writeJSON(w, http.StatusOK, map[string]any{"session": s.info()})
}

// dexSessionFor is the shared preamble of the /sessions/{ses} handlers. The stack is resolved
// again, so a session on a stack that is gone is closed rather than answered.
func (a *App) dexSessionFor(w http.ResponseWriter, r *http.Request) (*dexSession, bool) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return nil, false
	}
	s, err := dexSessionGet(r.PathValue("ses"))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ended": err.Error()})
		return nil, false
	}
	return s, true
}

func (a *App) handleDexSessionGet(w http.ResponseWriter, r *http.Request) {
	if s, ok := a.dexSessionFor(w, r); ok {
		writeJSON(w, http.StatusOK, map[string]any{"session": s.info()})
	}
}

func (a *App) handleDexSessionClose(w http.ResponseWriter, r *http.Request) {
	if s, ok := a.dexSessionFor(w, r); ok {
		s.end("it was closed")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}
}

func (a *App) handleDexSessionKeep(w http.ResponseWriter, r *http.Request) {
	if s, ok := a.dexSessionFor(w, r); ok {
		s.mu.Lock()
		s.extend = time.Now().Add(dexSessIdle)
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"session": s.info()})
	}
}

func (a *App) handleDexSessionReset(w http.ResponseWriter, r *http.Request) {
	s, ok := a.dexSessionFor(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	t, err := a.dexResolve(ctx, s.Target.Conn.ID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	if t, err = a.dexRunAs(ctx, t, s.runAs); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.end("it was reset")
	n, err := a.dexSessionOpen(ctx, t, s.DB, s.unlocked)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": dexAsDexError(t.Conn.Engine, err)})
		return
	}
	n.setRunAs(s.runAs)
	writeJSON(w, http.StatusOK, map[string]any{"session": n.info()})
}
