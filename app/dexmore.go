package main

// Database Explorer — the rows past the limit, read on from one execution of the statement.
//
// The first press of Load more opens a cursor and reads the rows already shown again from it, so
// that every page comes from the same execution and none can repeat or miss a row. After that a
// page is only what comes next. Where the cursor lives depends on the server:
//
//   - PostgreSQL, a transaction open in the tab: a cursor in it, behind a savepoint, so a failure
//     does not end the transaction.
//   - PostgreSQL otherwise, a result of moderate size: a cursor WITH HOLD on the tab's session. The
//     server stores the whole result, so how many rows there are is known at no further cost.
//   - A larger one, and MySQL, which has no cursor a client can hold beside other statements: the
//     result is left half read on a second connection of the session's account, in a read-only
//     transaction. Only for a statement that does not depend on what is in the session.
//   - MongoDB: a cursor of the tab's session. Valkey: SCAN's own position in the key.
//
// Where none of these can be used the statement is run again for each page, and the answer says
// which was used and why. A cursor is closed by the next statement of the session, with the
// session, and after a few idle minutes: until then a server keeps old row versions for it.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

const (
	dexMoreIdleHeld   = 5 * time.Minute // a stored result, or a position
	dexMoreIdleStream = 2 * time.Minute // a statement still open on the server
	dexMoreOpen       = 15 * time.Second
	dexMoreStoreMax   = 256 << 20 // bytes PostgreSQL is asked to store, by its own estimate
	dexMoreRows       = 100000    // rows a page of the Explorer holds
)

// dexMoreSrc is a result that is read bit by bit. next returns up to n rows; Truncated says there
// are more after them. close ends it on the server: it may run a statement on the session.
type dexMoreSrc interface {
	next(ctx context.Context, n int) (dexResultSet, *dexError)
	close()
}

type dexMore struct {
	id    string
	how   string // held | transaction | open | cursor | scan
	total *int64
	pos   int
	idle  time.Duration
	// onSession: closing it takes the session's connection, so it waits for the session to be free.
	onSession bool

	mu    sync.Mutex // one page at a time
	src   dexMoreSrc
	timer *time.Timer
	once  sync.Once
}

// dexMoreInfo is what a page says about how it was read.
type dexMoreInfo struct {
	ID     string `json:"id,omitempty"` // "" when the statement is run again for each page
	How    string `json:"how"`
	Note   string `json:"note"`
	From   int    `json:"from"` // the place of the first row returned: 0 replaces what was shown
	Total  *int64 `json:"total,omitempty"`
	IdleMs int64  `json:"idleMs,omitempty"`
}

type dexMoreRequest struct {
	dexQueryRequest
	Have   int    `json:"have"`   // rows shown
	Cursor string `json:"cursor"` // the id an earlier page gave
	Again  string `json:"again"`  // what to run when no cursor can be held: the same rows in the order of a key, with their own limit
	Key    string `json:"key"`    // Valkey: the key read
}

// drop closes the cursor. gone: the session is ending, and what lives on its connection goes with it.
func (m *dexMore) drop(gone bool) {
	m.once.Do(func() {
		if m.timer != nil {
			m.timer.Stop()
		}
		if gone && m.onSession {
			return
		}
		m.src.close()
	})
}

// dexMorePage marks a context as reading a page or counting, which keeps the cursor; any other use
// of the session closes it.
type dexMorePage struct{}

// dropMore closes the session's cursor. s.run is held, or the cursor is not on the session.
func (s *dexSession) dropMore(ctx context.Context) {
	if ctx.Value(dexMorePage{}) != nil {
		return
	}
	s.mu.Lock()
	m := s.more
	s.more = nil
	s.mu.Unlock()
	if m != nil {
		m.drop(false)
	}
}

func (s *dexSession) keepMore(m *dexMore) {
	s.mu.Lock()
	old := s.more
	if s.closed != "" {
		s.mu.Unlock()
		m.drop(true)
		return
	}
	s.more = m
	s.mu.Unlock()
	if old != nil && old != m {
		old.drop(false)
	}
}

// rest closes the cursor when nobody reads on for a while.
func (s *dexSession) rest(m *dexMore) {
	if m.timer != nil {
		m.timer.Stop()
	}
	m.timer = time.AfterFunc(m.idle, func() {
		if m.onSession {
			if !s.run.TryLock() {
				return // the statement running has closed it
			}
			defer s.run.Unlock()
		}
		s.mu.Lock()
		if s.more != m {
			s.mu.Unlock()
			return
		}
		s.more = nil
		s.mu.Unlock()
		m.drop(false)
	})
}

// ---------------------------------------------------------------- whether a second connection will do

var (
	dexMoreMyOwn = regexp.MustCompile(`(?i)\b(LAST_INSERT_ID|CONNECTION_ID|FOUND_ROWS|ROW_COUNT|GET_LOCK|RELEASE_LOCK|RELEASE_ALL_LOCKS|IS_USED_LOCK|LASTVAL)\s*\(|(?:^|[^@\w])@[A-Za-z_.$'"` + "`" + `]`)
	dexMorePGOwn = regexp.MustCompile(`(?i)\b(currval|lastval|setval|nextval|pg_backend_pid|pg_current_xact_id|txid_current|pg_(?:try_)?advisory\w*|set_config)\s*\(|\bpg_temp\b`)
	dexMoreLocks = regexp.MustCompile(`(?i)\bFOR\s+(?:NO\s+KEY\s+)?(?:UPDATE|SHARE|KEY\s+SHARE)\b|\bLOCK\s+IN\s+SHARE\s+MODE\b`)
)

// dexMoreCode is a statement without its strings and comments, for looking at its words. Quoted
// names lose their quotes.
func dexMoreCode(engine, s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\'' || c == '"' && engine == dexMySQL:
			for i++; i < len(s) && s[i] != c; i++ {
				if s[i] == '\\' && engine == dexMySQL {
					i++
				}
			}
			i++
			b.WriteByte(' ')
		case c == '`' || c == '"':
			i++
		case strings.HasPrefix(s[i:], "--") || c == '#' && engine == dexMySQL:
			for i < len(s) && s[i] != '\n' {
				i++
			}
		case strings.HasPrefix(s[i:], "/*"):
			if j := strings.Index(s[i+2:], "*/"); j >= 0 {
				i += j + 4
			} else {
				i = len(s)
			}
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

// dexMoreAlone says why a statement has to run on the tab's own connection, "" when any connection
// of the account would return the same.
func dexMoreAlone(engine, kind, stmt string, tx string, changes []dexSessChange) string {
	switch {
	case dexProxyKind(kind) == "proxysql" || dexProxyKind(kind) == "pgbouncer":
		return "the connection goes through a pooler, which may give another server"
	case tx != "none":
		return "the tab has a transaction open"
	}
	code := dexMoreCode(engine, stmt)
	if dexMoreLocks.MatchString(code) {
		return "the statement locks its rows"
	}
	own := dexMorePGOwn
	if engine == dexMySQL {
		own = dexMoreMyOwn
	}
	if own.MatchString(code) {
		return "the statement reads something that belongs to this session"
	}
	up := strings.ToUpper(code)
	for _, c := range changes {
		if c.Kind == "temp" && dexHasWord(up, strings.ToUpper(c.Name[strings.LastIndexByte(c.Name, '.')+1:])) {
			return "it reads the temporary table " + c.Name + ", which only this session has"
		}
	}
	return ""
}

// ---------------------------------------------------------------- a result left half read

type dexMoreStream struct {
	rows  *sql.Rows
	sc    *dexScanner
	held  []any // read ahead, to know whether there is one more
	end   bool
	stop  func()
	stamp string
}

func (x *dexMoreStream) read() ([]any, bool, error) {
	if !x.rows.Next() {
		return nil, false, x.rows.Err()
	}
	r, err := x.sc.row(x.rows)
	return r, err == nil, err
}

func (x *dexMoreStream) next(ctx context.Context, n int) (dexResultSet, *dexError) {
	set := dexResultSet{Kind: dexSetRows, Rows: [][]any{}, Columns: x.sc.cols}
	// Reading blocks on the socket, so a cancel ends the whole stream.
	cut := context.AfterFunc(ctx, x.stop)
	defer cut()
	fail := func(err error) (dexResultSet, *dexError) {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return set, dexAsDexError("", err)
	}
	if x.held != nil {
		set.Rows, x.held = append(set.Rows, x.held), nil
	}
	for !x.end {
		r, ok, err := x.read()
		if err != nil {
			return fail(err)
		}
		if !ok {
			x.end = true
			break
		}
		if len(set.Rows) == n {
			x.held, set.Truncated = r, true
			break
		}
		set.Rows = append(set.Rows, r)
	}
	set.RowCount = len(set.Rows)
	return set, nil
}

func (x *dexMoreStream) close() { x.stop() }

// dexMoreDial opens the second connection: the session's account, on the server the session is on.
func (a *App) dexMoreDial(ctx context.Context, s *dexSession) (dexAdapter, error) {
	t := s.Target
	server := s.info().Server
	if dexThroughProxy(t) {
		m, ok := a.dexOnServer(ctx, t, server)
		if !ok {
			return nil, fmt.Errorf("the server behind this connection cannot be reached directly")
		}
		m.User, m.Pass = t.User, t.Pass
		t = m
	}
	for i := 0; i < 5; i++ {
		ad, err := a.dexOpen(ctx, t)
		if err != nil {
			return nil, err
		}
		if at := dexServerOf(ctx, ad); at == "" || server == "" || dexSameServer(at, server) {
			return ad, nil
		}
		ad.Close()
	}
	return nil, fmt.Errorf("a second connection did not reach the same server")
}

func (a *App) dexMoreStreamOpen(ctx context.Context, s *dexSession, database, stmt string) (*dexMoreStream, error) {
	ad, err := a.dexMoreDial(ctx, s)
	if err != nil {
		return nil, err
	}
	var pool *sql.DB
	var before []string
	kill, begin := "", ""
	switch ad := ad.(type) {
	case *dexMySQLAdapter:
		pool = ad.db
		var mode string
		if pool.QueryRowContext(ctx, "SELECT @@GLOBAL.sql_mode").Scan(&mode) == nil && !strings.ContainsAny(mode, `'\`) {
			before = append(before, "SET sql_mode='"+mode+"'")
		}
		// The server gives up on a client that does not read for net_write_timeout. A lock held by
		// the tab itself must not make this wait.
		before = append(before, "SET SESSION net_write_timeout=600", "SET SESSION lock_wait_timeout=5")
		kill, begin = "KILL ", "START TRANSACTION READ ONLY"
	case *dexPGAdapter:
		n, ok := ad.t.(*dexPGNet)
		if !ok {
			ad.Close()
			return nil, fmt.Errorf("this connection cannot be held")
		}
		if pool, err = n.pool(ad.db(s.DB)); err != nil {
			ad.Close()
			return nil, err
		}
		before = append(before, "SET lock_timeout='5s'")
		kill, begin = "SELECT pg_terminate_backend(%s)", "BEGIN READ ONLY"
	default:
		ad.Close()
		return nil, fmt.Errorf("this is offered for MySQL and PostgreSQL")
	}
	run, cancel := context.WithCancel(context.Background())
	unhook := context.AfterFunc(ctx, cancel)
	c, err := pool.Conn(run)
	if err != nil {
		cancel()
		ad.Close()
		return nil, err
	}
	id := ""
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel() // drops the connection: closing the rows would read what is left of them
			go func() {
				kctx, done := context.WithTimeout(context.Background(), 5*time.Second)
				defer done()
				if n, err := strconv.ParseInt(id, 10, 64); err == nil {
					q := kill + id
					if strings.Contains(kill, "%s") {
						q = fmt.Sprintf(kill, strconv.FormatInt(n, 10))
					}
					_, _ = pool.ExecContext(kctx, q)
				}
				c.Close()
				ad.Close()
			}()
		})
	}
	fail := func(err error) (*dexMoreStream, error) {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		stop()
		return nil, err
	}
	for _, ch := range s.info().Changes { // what the tab has set applies to what it reads
		if ch.Kind == "set" {
			before = append(before, ch.Setup)
		}
	}
	if s.Engine == dexMySQL {
		if database != "" {
			before = append(before, "USE "+dexQuoteIdent(dexMySQL, database))
		}
		_ = c.QueryRowContext(run, "SELECT CONNECTION_ID()").Scan(&id)
	} else {
		_ = c.QueryRowContext(run, "SELECT pg_backend_pid()::text").Scan(&id)
	}
	for _, q := range append(before, begin) {
		if _, err := c.ExecContext(run, q); err != nil {
			return fail(err)
		}
	}
	rows, err := c.QueryContext(run, dexTagged(stmt, s.tag()))
	if err != nil {
		return fail(err)
	}
	sc, err := newDexScanner(rows)
	if err != nil {
		return fail(err)
	}
	if !unhook() { // the request ended while this was opened
		return fail(context.Canceled)
	}
	return &dexMoreStream{rows: rows, sc: sc, stop: stop}, nil
}

// ---------------------------------------------------------------- a cursor of the PostgreSQL session

type dexMorePG struct {
	a     *App
	s     *dexSession
	name  string
	held  bool
	total int64
	pos   int64
}

// dexMoreGuard runs fn so that its failure leaves an open transaction usable.
func dexMoreGuard(ctx context.Context, c *sql.Conn, inTx bool, fn func() error) error {
	if !inTx {
		return fn()
	}
	if _, err := c.ExecContext(ctx, "SAVEPOINT dbcanvas_more"); err != nil {
		return err
	}
	if err := fn(); err != nil {
		_, _ = c.ExecContext(ctx, "ROLLBACK TO SAVEPOINT dbcanvas_more")
		_, _ = c.ExecContext(ctx, "RELEASE SAVEPOINT dbcanvas_more")
		return err
	}
	_, err := c.ExecContext(ctx, "RELEASE SAVEPOINT dbcanvas_more")
	return err
}

// onSession runs fn on the session's connection with the rules every use of it has.
func (a *App) dexMoreOn(ctx context.Context, s *dexSession, label string, fn func(run context.Context, c *sql.Conn) error) *dexError {
	res := a.dexSessionDo(context.WithValue(ctx, dexMorePage{}, true), s, label, func(run context.Context, c *sql.Conn) dexResult {
		if err := fn(run, c); err != nil {
			var de *dexError
			if errors.As(err, &de) {
				return dexResult{Error: de}
			}
			return dexResult{Error: s.sqlError(err, run)}
		}
		return dexResult{}
	})
	return res.Error
}

func (a *App) dexMorePGOpen(ctx context.Context, s *dexSession, stmt string) (*dexMorePG, *dexError) {
	x := &dexMorePG{a: a, s: s, name: "dbcanvas_" + randHex(6), held: s.info().Tx.State == "none"}
	octx, cancel := context.WithTimeout(ctx, dexMoreOpen)
	defer cancel()
	derr := a.dexMoreOn(octx, s, stmt, func(run context.Context, c *sql.Conn) error {
		if !x.held {
			return dexMoreGuard(run, c, true, func() error {
				_, err := c.ExecContext(run, dexTagged("DECLARE "+x.name+" NO SCROLL CURSOR FOR "+stmt, s.tag()))
				return err
			})
		}
		var plan string
		if err := c.QueryRowContext(run, "EXPLAIN (FORMAT JSON) "+stmt).Scan(&plan); err != nil {
			return err
		}
		if n := dexMoreSize(plan); n > dexMoreStoreMax {
			return dexStageErr(dexPostgres, "DBX_LARGE", fmt.Sprintf("the server expects a result of about %s, too large to store for this", byteSizeLabel(n)))
		}
		if _, err := c.ExecContext(run, dexTagged("DECLARE "+x.name+" SCROLL CURSOR WITH HOLD FOR "+stmt, s.tag())); err != nil {
			return err
		}
		r, err := c.ExecContext(run, dexTagged("MOVE FORWARD ALL FROM "+x.name, s.tag()))
		if err == nil {
			x.total, _ = r.RowsAffected()
			_, err = c.ExecContext(run, dexTagged("MOVE ABSOLUTE 0 FROM "+x.name, s.tag()))
		}
		if err != nil {
			_, _ = c.ExecContext(run, dexTagged("CLOSE "+x.name, s.tag()))
		}
		return err
	})
	if derr != nil {
		return nil, derr
	}
	return x, nil
}

// dexMoreSize is the size of a result by PostgreSQL's plan of it: rows times width.
func dexMoreSize(plan string) int64 {
	var p []struct {
		Plan struct {
			Rows  float64 `json:"Plan Rows"`
			Width float64 `json:"Plan Width"`
		}
	}
	if json.Unmarshal([]byte(plan), &p) != nil || len(p) == 0 {
		return 0
	}
	return int64(p[0].Plan.Rows * p[0].Plan.Width)
}

func (x *dexMorePG) next(ctx context.Context, n int) (set dexResultSet, derr *dexError) {
	derr = x.a.dexMoreOn(ctx, x.s, "the next rows of "+x.name, func(run context.Context, c *sql.Conn) error {
		return dexMoreGuard(run, c, !x.held, func() error {
			rows, err := c.QueryContext(run, dexTagged(fmt.Sprintf("FETCH FORWARD %d FROM %s", n, x.name), x.s.tag()))
			if err != nil {
				return err
			}
			defer rows.Close()
			set, err = dexScanRows(rows, n)
			return err
		})
	})
	x.pos += int64(len(set.Rows))
	set.Truncated = len(set.Rows) == n && n > 0
	if x.held {
		set.Truncated = x.pos < x.total
	}
	return set, derr
}

func (x *dexMorePG) close() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c := x.s.sqlConn()
	if st := dexPGTxStatus(c); st == 'E' || !x.held && st != 'T' {
		return // a failed transaction takes no command; one that has ended took the cursor with it
	}
	_, _ = c.ExecContext(ctx, "CLOSE "+x.name)
}

// ---------------------------------------------------------------- MongoDB

type dexMoreMongo struct {
	a    *App
	s    *dexSession
	m    *dexMongoAdapter
	cur  *mongo.Cursor
	held bson.D
}

func (a *App) dexMoreHold(ctx context.Context, s *dexSession, label string, fn func(run context.Context) *dexError) *dexError {
	res := a.dexSessionHold(context.WithValue(ctx, dexMorePage{}, true), s, dexQueryRequest{Command: label}, func(run context.Context, _ dexQueryRequest) (dexResult, error) {
		return dexResult{Error: fn(run)}, nil
	})
	return res.Error
}

func (a *App) dexMoreMongoOpen(ctx context.Context, s *dexSession, req dexMoreRequest) (*dexMoreMongo, *dexError) {
	m, ok := s.ad.(*dexMongoAdapter)
	if !ok || m.sess == nil {
		return nil, dexStageErr(s.Engine, "DBX_ENGINE", "this session cannot hold a cursor")
	}
	cmd, db, err := dexShExport(req.Command)
	if err != nil {
		return nil, dexStageErr(s.Engine, "DBX_REREAD", err.Error())
	}
	if db == "" {
		db = req.Database
	}
	x := &dexMoreMongo{a: a, s: s, m: m}
	derr := a.dexMoreHold(ctx, s, req.Command, func(run context.Context) *dexError {
		cur, err := m.client.Database(db).RunCommandCursor(mongo.NewSessionContext(run, m.sess), cmd, dexShReadOpt(m.client.Database(db)))
		if err != nil {
			return dexMongoError(err, run)
		}
		x.cur = cur
		return nil
	})
	if derr != nil {
		return nil, derr
	}
	return x, nil
}

func (x *dexMoreMongo) next(ctx context.Context, n int) (set dexResultSet, derr *dexError) {
	derr = x.a.dexMoreHold(ctx, x.s, "the next documents", func(run context.Context) *dexError {
		sc := mongo.NewSessionContext(run, x.m.sess)
		docs := []bson.D{}
		if x.held != nil {
			docs, x.held = append(docs, x.held), nil
		}
		for x.cur.Next(sc) {
			var d bson.D
			if err := x.cur.Decode(&d); err != nil {
				return dexMongoError(err, run)
			}
			if len(docs) == n {
				x.held = d
				break
			}
			docs = append(docs, d)
		}
		if err := x.cur.Err(); err != nil {
			return dexMongoError(err, run)
		}
		var derr *dexError
		set, derr = dexMongoDocsSet(docs, n)
		set.Truncated = x.held != nil
		return derr
	})
	return set, derr
}

func (x *dexMoreMongo) close() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = x.cur.Close(mongo.NewSessionContext(ctx, x.m.sess))
}

// ---------------------------------------------------------------- a Valkey key

// dexMoreVK reads a key from where the last page ended: by position in a list or a sorted set, by
// the last id of a stream, by SCAN's cursor in a hash or a set. Nothing is open on the server.
type dexMoreVK struct {
	v      *dexValkeyAdapter
	db     int
	key    string
	typ    string
	cursor string
	last   string
	pos    int
	held   [][]any
	end    bool
}

func (x *dexMoreVK) close() {}

func (x *dexMoreVK) next(ctx context.Context, n int) (dexResultSet, *dexError) {
	set := dexResultSet{Kind: dexSetRows, Rows: [][]any{}, Columns: dexVKColumns(x.typ)}
	c, derr := x.v.conn(ctx, x.db)
	if derr != nil {
		return set, derr
	}
	defer c.Close()
	// The shard that holds the key, once for all the commands of a page.
	_, from, err := dexValkeyDo(ctx, c, []string{"TYPE", x.key})
	if err == nil && from != "" {
		var to *dexRESPConn
		if to, err = c.redial(ctx, from); err == nil {
			defer to.Close()
			c = to
		}
	}
	if err != nil {
		return set, dexValkeyError(err.Error(), ctx)
	}
	for len(x.held) <= n && !x.end {
		var args []string
		switch x.typ {
		case "hash":
			args = []string{"HSCAN", x.key, x.cursor, "COUNT", strconv.Itoa(dexValkeyScanCount)}
		case "set":
			args = []string{"SSCAN", x.key, x.cursor, "COUNT", strconv.Itoa(dexValkeyScanCount)}
		case "list":
			args = []string{"LRANGE", x.key, strconv.Itoa(x.pos), strconv.Itoa(x.pos + n)}
		case "zset":
			args = []string{"ZRANGE", x.key, strconv.Itoa(x.pos), strconv.Itoa(x.pos + n), "WITHSCORES"}
		case "stream":
			start := "-"
			if x.last != "" {
				start = "(" + x.last
			}
			args = []string{"XRANGE", x.key, start, "+", "COUNT", strconv.Itoa(n + 1)}
		default:
			return set, dexStageErr(dexValkey, "DBX_REREAD", "there is no more of this key to read")
		}
		r, err := c.do(ctx, args...)
		if err != nil {
			return set, dexValkeyError(err.Error(), ctx)
		}
		if r.Kind == dexRESPError {
			return set, dexValkeyError(r.Str, ctx)
		}
		x.take(r, n)
	}
	k := min(n, len(x.held))
	set.Rows = append(set.Rows, x.held[:k]...)
	x.held = x.held[k:]
	set.RowCount, set.Truncated = len(set.Rows), len(x.held) > 0 || !x.end
	return set, nil
}

// take puts one reply's elements behind the ones held, and says when it was the last.
func (x *dexMoreVK) take(r dexRESPValue, n int) {
	switch x.typ {
	case "hash", "set":
		if len(r.Items) != 2 {
			x.end = true
			return
		}
		x.cursor = r.Items[0].text()
		x.end = x.cursor == "0"
		it := r.Items[1].Items
		if x.typ == "set" {
			for _, m := range r.Items[1].strs() {
				x.held = append(x.held, []any{m})
			}
			return
		}
		for i := 0; i+1 < len(it); i += 2 {
			x.held = append(x.held, []any{it[i].text(), it[i+1].text()})
		}
	case "list":
		for _, it := range r.Items {
			x.held = append(x.held, []any{int64(x.pos), it.text()})
			x.pos++
		}
		x.end = len(r.Items) <= n
	case "zset":
		for i := 0; i+1 < len(r.Items); i += 2 {
			score, _ := strconv.ParseFloat(r.Items[i+1].text(), 64)
			x.held = append(x.held, []any{r.Items[i].text(), score})
			x.pos++
		}
		x.end = len(r.Items)/2 <= n
	case "stream":
		for _, e := range r.Items {
			if len(e.Items) != 2 {
				continue
			}
			x.last = e.Items[0].text()
			f := e.Items[1].Items
			for i := 0; i+1 < len(f); i += 2 {
				x.held = append(x.held, []any{x.last, f[i].text(), f[i+1].text()})
			}
		}
		x.end = len(r.Items) <= n
	}
}

func dexVKColumns(typ string) []dexColumn {
	text := func(names ...string) (out []dexColumn) {
		for _, n := range names {
			out = append(out, dexColumn{Name: n, SemanticType: dexSemString})
		}
		return out
	}
	switch typ {
	case "hash":
		return text("field", "value")
	case "set":
		return text("member")
	case "list":
		return append([]dexColumn{{Name: "index", SemanticType: dexSemInteger}}, text("value")...)
	case "zset":
		return append(text("member"), dexColumn{Name: "score", SemanticType: dexSemNumber})
	case "stream":
		return text("id", "field", "value")
	}
	return text("value")
}

// ---------------------------------------------------------------- choosing, and a page

var dexMoreNotes = map[string]string{
	"held":        "Read on from one run of the statement, which the server keeps for this session.",
	"transaction": "Read on from one run of the statement, by a cursor in the transaction this tab has open.",
	"open":        "Read on from one run of the statement, kept open on a second connection of the same account. It does not see what this tab changes from now on.",
	"cursor":      "Read on from one run of the statement, by a cursor on the server.",
	"scan":        "Read on from where the last page of this key ended. What is written meanwhile can be missing or appear twice.",
	"again":       "The statement is run again for each page. Without an ORDER BY the server may return the rows in another order.",
}

// dexMoreStart opens the best cursor there is for the request, or says why there is none.
func (a *App) dexMoreStart(ctx context.Context, s *dexSession, req dexMoreRequest) (*dexMore, string) {
	made := func(how string, idle time.Duration, on bool, src dexMoreSrc) (*dexMore, string) {
		return &dexMore{id: randHex(8), how: how, idle: idle, onSession: on, src: src}, ""
	}
	switch s.Engine {
	case dexMongoDB:
		x, derr := a.dexMoreMongoOpen(ctx, s, req)
		if derr != nil {
			return nil, derr.Message
		}
		return made("cursor", dexMoreIdleHeld, true, x)
	case dexValkey:
		v, ok := s.ad.(*dexValkeyAdapter)
		if !ok || req.Key == "" {
			return nil, "only a key can be read on"
		}
		db, _ := strconv.Atoi(req.Database)
		c, derr := v.conn(ctx, db)
		if derr != nil {
			return nil, derr.Message
		}
		defer c.Close()
		t, err := c.ask(ctx, "TYPE", req.Key)
		if err != nil {
			return nil, err.Error()
		}
		x := &dexMoreVK{v: v, db: db, key: req.Key, typ: t.text(), cursor: "0"}
		m, _ := made("scan", dexMoreIdleHeld, false, x)
		if n, ok := dexValkeyLength(ctx, c, req.Key, x.typ); ok && x.typ != "stream" && x.typ != "string" {
			m.total = &n // a stream counts entries, and its rows are their fields
		}
		return m, ""
	}
	stmt, derr := dexRereadable(s.Engine, req.SQL)
	if derr != nil {
		return nil, derr.Message
	}
	if dexSplitFor(s.Engine, stmt)[0].Verb == "SHOW" {
		return nil, "SHOW cannot be read by a cursor"
	}
	in := s.info()
	why := ""
	if s.Engine == dexPostgres && !s.Target.pooled() {
		x, derr := a.dexMorePGOpen(ctx, s, stmt)
		if derr == nil {
			if !x.held {
				return made("transaction", dexMoreIdleStream, true, x)
			}
			m, _ := made("held", dexMoreIdleHeld, true, x)
			m.total = &x.total
			return m, ""
		}
		if ctx.Err() != nil || in.Tx.State != "none" {
			return nil, derr.Message
		}
		why = derr.Message
	}
	if alone := dexMoreAlone(s.Engine, s.Target.Conn.Kind, stmt, in.Tx.State, in.Changes); alone != "" {
		if why != "" {
			alone = why + ", and " + alone
		}
		return nil, alone
	}
	octx, cancel := context.WithTimeout(ctx, time.Duration(dexClampTimeout(req.TimeoutS))*time.Second)
	defer cancel()
	x, err := a.dexMoreStreamOpen(octx, s, req.Database, stmt)
	if err != nil {
		return nil, dexAsDexError(s.Engine, s.sqlError(err, ctx)).Message
	}
	return made("open", dexMoreIdleStream, false, x)
}

func (a *App) dexMoreRead(ctx context.Context, s *dexSession, req dexMoreRequest) dexResult {
	limit := dexClampLimit(req.Limit)
	req.Have = max(0, min(req.Have, dexMoreRows))
	start := time.Now()
	done := func(set dexResultSet, info dexMoreInfo, derr *dexError) dexResult {
		res := dexResult{Engine: s.Engine, Limit: limit, DurationMs: float64(time.Since(start).Microseconds()) / 1000, Error: derr}
		if derr == nil {
			set.Statement = strings.TrimSpace(req.SQL + req.Command)
			if s.Engine == dexMySQL {
				dexStampZone([]dexResultSet{set}, s.ad.(*dexMySQLAdapter).zone)
			}
			res.Sets, res.Extra = []dexResultSet{set}, map[string]any{"more": info}
		} else {
			derr.Engine = s.Engine
		}
		in := s.info()
		res.Session, res.SessionEnded = &in, in.Closed != ""
		return res
	}

	s.mu.Lock()
	m := s.more
	s.mu.Unlock()
	from, n := req.Have, limit
	if m == nil || req.Cursor == "" || m.id != req.Cursor || m.pos != req.Have {
		var why string
		if m, why = a.dexMoreStart(ctx, s, req); m == nil {
			if ctx.Err() != nil {
				return done(dexResultSet{}, dexMoreInfo{}, dexStageErr(s.Engine, "DBX_CANCELED", "it was cancelled, or took longer than its time limit"))
			}
			return a.dexMoreAgain(ctx, s, req, limit, why, done)
		}
		from, n = 0, req.Have+limit
	}
	if !m.mu.TryLock() {
		return done(dexResultSet{}, dexMoreInfo{}, dexStageErr(s.Engine, "DBX_BUSY", "the next rows are already being read"))
	}
	defer m.mu.Unlock()
	set, derr := m.src.next(ctx, n)
	if derr != nil {
		if derr.Code != "DBX_BUSY" {
			s.mu.Lock()
			if s.more == m {
				s.more = nil
			}
			s.mu.Unlock()
			if !m.onSession || s.run.TryLock() {
				m.drop(false)
				if m.onSession {
					s.run.Unlock()
				}
			}
		}
		return done(set, dexMoreInfo{}, derr)
	}
	m.pos = from + len(set.Rows)
	if !set.Truncated && m.total == nil {
		t := int64(m.pos)
		m.total = &t
	}
	s.keepMore(m)
	s.rest(m)
	note := dexMoreNotes[m.how]
	return done(set, dexMoreInfo{ID: m.id, How: m.how, Note: note, From: from, Total: m.total, IdleMs: m.idle.Milliseconds()}, nil)
}

// dexMoreAgain runs the statement once more for a page.
func (a *App) dexMoreAgain(ctx context.Context, s *dexSession, req dexMoreRequest, limit int, why string, done func(dexResultSet, dexMoreInfo, *dexError) dexResult) dexResult {
	info := dexMoreInfo{How: "again", From: req.Have, Note: dexMoreNotes["again"]}
	if why != "" {
		info.Note += " No cursor is held because " + strings.TrimSuffix(why, ".") + "."
	}
	ctx = context.WithValue(ctx, dexMorePage{}, true)
	switch s.Engine {
	case dexMongoDB, dexValkey:
		// Documents from the start: the columns are the fields of all of them.
		info.From = 0
		q := req.dexQueryRequest
		q.Limit = dexClampLimit(req.Have + limit)
		r := a.dexSessionQuery(ctx, s, q)
		if r.Error != nil || len(r.Sets) == 0 {
			return done(dexResultSet{}, info, dexMoreErr(r))
		}
		return done(r.Sets[0], info, nil)
	}
	var set dexResultSet
	inTx := s.Engine == dexPostgres && s.info().Tx.State != "none"
	stmt, skip, n := req.SQL, req.Have, limit
	if req.Again != "" {
		stmt, skip, n, info.From = req.Again, 0, req.Have+limit, 0
	}
	stmt, derr := dexRereadable(s.Engine, stmt)
	if derr != nil {
		return done(set, info, derr)
	}
	derr = a.dexMoreOn(ctx, s, stmt, func(run context.Context, c *sql.Conn) error {
		if derr := dexSessionUse(run, s, c, req.Database); derr != nil {
			return derr
		}
		return dexMoreGuard(run, c, inTx, func() error {
			rows, err := c.QueryContext(run, dexTagged(stmt, s.tag()))
			if err != nil {
				return err
			}
			defer rows.Close()
			for i := 0; i < skip; i++ {
				if !rows.Next() {
					set = dexResultSet{Kind: dexSetRows, Rows: [][]any{}}
					return rows.Err()
				}
			}
			set, err = dexScanRows(rows, n)
			return err
		})
	})
	return done(set, info, derr)
}

func dexMoreErr(r dexResult) *dexError {
	if r.Error != nil {
		return r.Error
	}
	return dexStageErr(r.Engine, "DBX_REREAD", "the statement returned nothing")
}

// POST /api/dbexplorer/more
func (a *App) handleDexMore(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var req dexMoreRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(dexClampTimeout(req.TimeoutS))*time.Second)
	defer cancel()
	id := dexSafeID(req.QueryID)
	dexRegisterRun(id, cancel)
	defer dexUnregisterRun(id)
	if req.SessionID != "" {
		s, err := dexSessionGet(req.SessionID)
		if err != nil {
			writeJSON(w, http.StatusOK, dexResult{SessionEnded: true, Error: dexStageErr("", "DBX_SESSION", err.Error())})
			return
		}
		writeJSON(w, http.StatusOK, a.dexMoreRead(ctx, s, req))
		return
	}
	// No connection can be held on this route, so nothing can be kept: a longer page is read.
	a.dexWithConn(w, dexWithRunAs(r, req.RunAs), req.ConnectionID, req.TimeoutS, func(rctx context.Context, ad dexAdapter, t dexTarget) {
		q := req.dexQueryRequest
		if req.Again != "" {
			q.SQL = req.Again
		}
		if q.SQL != "" {
			if kind, word := dexDoes(t.Conn.Engine, q); kind != dexDoesRead {
				writeJSON(w, http.StatusOK, dexResult{Error: dexStageErr(t.Conn.Engine, "DBX_REREAD", word+" is not run again for more rows")})
				return
			}
		}
		q.Limit = dexClampLimit(req.Have + dexClampLimit(req.Limit))
		res, err := ad.Query(ctx, q)
		if err != nil {
			res.Error = dexAsDexError(t.Conn.Engine, err)
		}
		res.Extra = map[string]any{"more": dexMoreInfo{How: "again", Note: dexMoreNotes["again"] + " This route cannot hold a connection."}}
		writeJSON(w, http.StatusOK, res)
	})
}

// ---------------------------------------------------------------- how many there are

// dexMoreCountMongo is the pipeline that counts what a find or an aggregate returns.
func dexMoreCountMongo(cmd bson.D) bson.D {
	p := bson.A{}
	coll := cmd[0].Value
	if cmd[0].Key == "aggregate" {
		p, _ = dexShGet(cmd, "pipeline").(bson.A)
		if n := len(p); n > 0 { // the export's own ceiling
			if d, ok := p[n-1].(bson.D); ok && len(d) == 1 && d[0].Key == "$limit" {
				if v, _ := dexMongoNumber(d[0].Value); v >= 1<<31-2 {
					p = p[: n-1 : n-1]
				}
			}
		}
	} else {
		if f, ok := dexShGet(cmd, "filter").(bson.D); ok && len(f) > 0 {
			p = append(p, bson.D{{Key: "$match", Value: f}})
		}
		if n, _ := dexMongoNumber(dexShGet(cmd, "skip")); n > 0 {
			p = append(p, bson.D{{Key: "$skip", Value: n}})
		}
		if n, _ := dexMongoNumber(dexShGet(cmd, "limit")); n > 0 && n < 1<<31-2 {
			p = append(p, bson.D{{Key: "$limit", Value: n}})
		}
	}
	p = append(p[:len(p):len(p)], bson.D{{Key: "$count", Value: "n"}})
	return bson.D{{Key: "aggregate", Value: coll}, {Key: "pipeline", Value: p}, {Key: "cursor", Value: bson.D{}}, {Key: "allowDiskUse", Value: true}}
}

func (a *App) dexMoreCounted(ctx context.Context, s *dexSession, req dexMoreRequest) (n int64, derr *dexError) {
	ctx = context.WithValue(ctx, dexMorePage{}, true)
	s.mu.Lock()
	m := s.more
	s.mu.Unlock()
	if m != nil && m.id == req.Cursor && m.total != nil {
		return *m.total, nil
	}
	switch s.Engine {
	case dexMongoDB:
		cmd, db, err := dexShExport(req.Command)
		if err != nil {
			return 0, dexStageErr(s.Engine, "DBX_REREAD", err.Error())
		}
		if db == "" {
			db = req.Database
		}
		derr = a.dexMoreHold(ctx, s, req.Command, func(run context.Context) *dexError {
			ad := s.ad.(*dexMongoAdapter)
			cur, err := ad.client.Database(db).RunCommandCursor(mongo.NewSessionContext(run, ad.sess), dexMoreCountMongo(cmd), dexShReadOpt(ad.client.Database(db)))
			err = dexMGDocs(mongo.NewSessionContext(run, ad.sess), cur, err, func(d bson.D) { n, _ = dexMongoNumber(dexShGet(d, "n")) })
			if err != nil {
				return dexMongoError(err, run)
			}
			return nil
		})
		return n, derr
	case dexValkey:
		return 0, dexStageErr(s.Engine, "DBX_ENGINE", "the size of a key is on its Overview")
	}
	stmt, derr := dexRereadable(s.Engine, req.SQL)
	if derr != nil {
		return 0, derr
	}
	dexAskedNote(ctx, s.Engine, req.Database, "SELECT COUNT(*) FROM (\n"+stmt+"\n) AS dbx_count")
	inTx := s.Engine == dexPostgres && s.info().Tx.State != "none"
	derr = a.dexMoreOn(ctx, s, "count: "+stmt, func(run context.Context, c *sql.Conn) error {
		if derr := dexSessionUse(run, s, c, req.Database); derr != nil {
			return derr
		}
		return dexMoreGuard(run, c, inTx, func() error {
			err := c.QueryRowContext(run, dexTagged("SELECT COUNT(*) FROM (\n"+stmt+"\n) AS dbx_count", s.tag())).Scan(&n)
			// MySQL refuses a derived table with two columns of one name, which a join easily
			// has, so its rows are read and counted instead.
			if err != nil && s.Engine == dexMySQL && s.sqlError(err, run).Code == "1060" {
				rows, err := c.QueryContext(run, dexTagged(stmt, s.tag()))
				if err != nil {
					return err
				}
				defer rows.Close()
				for n = 0; rows.Next(); n++ {
				}
				return rows.Err()
			}
			return err
		})
	})
	return n, derr
}

// POST /api/dbexplorer/count
func (a *App) handleDexMoreCount(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var req dexMoreRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(dexClampTimeout(req.TimeoutS))*time.Second)
	defer cancel()
	id := dexSafeID(req.QueryID)
	dexRegisterRun(id, cancel)
	defer dexUnregisterRun(id)
	s, done, err := a.dexSessionOr(ctx, req.SessionID, req.ConnectionID, req.RunAs, req.Database, false)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": dexAsDexError("", err)})
		return
	}
	defer done()
	n, derr := a.dexMoreCounted(ctx, s, req)
	in := s.info()
	out := map[string]any{"rows": n, "session": in, "sessionEnded": in.Closed != ""}
	if req.SessionID == "" {
		delete(out, "session")
		delete(out, "sessionEnded")
	}
	if derr != nil {
		out["error"] = derr
	}
	writeJSON(w, http.StatusOK, out)
}

func dexMoreRoutes() []apiRoute {
	return []apiRoute{
		{Method: "POST", Path: "/api/dbexplorer/more", Group: gExplorer, ReadOnly: true, Handler: m((*App).handleDexMore),
			Summary: "The rows after the ones shown (`have`), up to `limit` of them, from a cursor held for the session. The answer's extra.more gives the cursor's id to send with the next page, how it is read (a cursor, a second connection, or the statement run again) and the total when it is known. `from` 0 means the rows replace the ones shown."},
		{Method: "POST", Path: "/api/dbexplorer/count", Group: gExplorer, ReadOnly: true, Handler: dexShown(m((*App).handleDexMoreCount)),
			Summary: "How many rows a statement that reads returns, or documents a find or aggregate does. It is run to be counted."},
	}
}
