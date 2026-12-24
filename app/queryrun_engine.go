package main

// Query Runner — the run. Each card is a group of sessions, each holding its own
// connection for the card's life, so locks, SET, temporary tables and transactions
// behave as they do in a client. A card starts by its start rule, runs its Body each
// iteration (gated by its run condition), stops by its stop rules, and runs its
// Teardown. Whatever DBCanvas starts on a server it also ends: a statement cut by a stop
// is ended on the server (KILL QUERY, pg_cancel_backend), unless its card says to leave
// it running, in which case the run says which statement is still running where.
// See docs/QUERY_RUNNER.md.

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"math/rand"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// qrMarker tags every statement the runner sends, so a gate never matches the tool's
// own activity and evidence can be tied back to the card that caused it.
const qrMarker = "dbcanvas-qr"

// qrTargetConn is where a card's sessions connect.
type qrTargetConn struct {
	key         string // stackID/nodeID
	engine      string // mysql | postgres
	driver      string
	dsn         string // as the server's usual account: the run's own reads, gates and kills
	cardDSN     string // as the card's account, for its sessions
	stackID     int64
	containerID string
	k8s         *k8sDialTarget
	user, pass  string
	as, asPass  string // the card's account, "" for the usual one
	port        int
	label       string
	stackName   string
	proxy       bool // a proxy's port: server-side ids are the proxy's
}

// qrProcRow is one row of a server's processlist.
type qrProcRow struct {
	ID    int64
	Text  string
	State string
	AgeMs int64
}

// qrServer is one server touched by the run: one admin connection pool for the gate
// poller, the kills and the checks, shared by every card on it.
type qrServer struct {
	key    string
	label  string
	engine string
	proxy  bool
	db     *sql.DB
	token  string
	sent   atomic.Int64 // reads of the poller, for the evidence to leave out (qrEvServer.ownSent)

	mu      sync.Mutex
	rows    []qrProcRow
	rowsErr string
	rowsAt  time.Time
	poll    time.Duration
	polled  bool
}

type qrSession struct {
	idx      int
	conn     *sql.Conn
	serverID int64
	rng      *rand.Rand

	mu        sync.Mutex
	state     string // waiting | gated | running | sleep | done | left
	inFlight  string
	stmtStart time.Time
	inTxn     bool
	left      bool
	killSent  atomic.Bool // a kill was sent for the statement in flight
	blocked   string      // what the server says the statement waits for, while it does
	cancelRun context.CancelFunc
	missing   time.Time // when the server stopped listing this session's statement
	lost      bool      // the server no longer has this session (it restarted)
	gone      bool      // connection lost or closed
}

// qrResult is a statement's result kept for the drawer (Keep results).
type qrResult struct {
	Session      int        `json:"session"`
	Iteration    int64      `json:"iteration"`
	Step         int        `json:"step"`
	SQL          string     `json:"sql"`
	Columns      []string   `json:"columns,omitempty"`
	Rows         [][]string `json:"rows,omitempty"`
	RowsAffected *int64     `json:"rowsAffected,omitempty"`
	More         bool       `json:"more,omitempty"`
}

// qrLeftStmt is a statement still running on a server when its card ended.
type qrLeftStmt struct {
	Card     string `json:"card"`
	Label    string `json:"label"`
	Session  int    `json:"session"`
	Server   string `json:"server"`
	ServerID int64  `json:"serverId"`
	SQL      string `json:"sql"`
	SinceMs  int64  `json:"sinceMs"`
	Ended    bool   `json:"ended,omitempty"`
}

type qrCard struct {
	spec      qrCardSpec
	run       *qrRun
	label     string
	target    qrTargetConn
	server    *qrServer
	db        *sql.DB
	setup     []qrStep
	body      []qrStep
	teardown  []qrStep
	token     string
	gateRe    *regexp.Regexp
	rec       *qrRecorder
	sessions  []*qrSession
	iteration atomic.Int64

	gateOpen    atomic.Bool
	gateOpened  atomic.Bool // since the card started
	gateValue   atomic.Value
	stopCh      chan struct{}
	stopOnce    sync.Once
	finishedCh  chan struct{}
	cutStarted  atomic.Bool
	graceful    atomic.Bool // stopped by a rule: in-flight statements get qrGrace to finish
	runStopped  atomic.Bool
	lostConn    atomic.Bool
	setupFailed string
	lockWaitS   string // innodb_lock_wait_timeout of its sessions after Setup

	mu         sync.Mutex
	status     string
	why        string
	startedAt  time.Time
	endedAt    time.Time
	stopReason string
	results    []qrResult
	notes      []string
	lastCut    bool
	left       []qrLeftStmt
}

type qrRun struct {
	id       string
	app      *App
	scenario string
	start    time.Time
	end      time.Time
	cancel   context.CancelFunc
	ctx      context.Context

	mu       sync.Mutex
	phase    string // starting | running | finished
	outcome  string // done | done with errors | failed | stopped
	message  string
	steps    []string // what Starting is doing
	stopped  bool
	cards    []*qrCard
	servers  map[string]*qrServer
	warnings []qrProblem
	expect   []qrExpect
	checks   []qrExpectResult
	spec     []qrCardSpec
	cleanup  string
	note     string
	sc       qrScenario // the scenario as submitted (evidence, faults)

	ev     *qrEvidenceState
	faults *qrFaultState
}

var qrRuns = struct {
	sync.Mutex
	m     map[string]*qrRun
	order []string
}{m: map[string]*qrRun{}}

func qrRegister(run *qrRun) {
	qrRuns.Lock()
	defer qrRuns.Unlock()
	qrRuns.m[run.id] = run
	qrRuns.order = append(qrRuns.order, run.id)
	for len(qrRuns.order) > 50 {
		old := qrRuns.order[0]
		if r := qrRuns.m[old]; r != nil && r.isRunning() {
			break
		}
		qrRuns.order = qrRuns.order[1:]
		delete(qrRuns.m, old)
	}
}

func qrGet(id string) *qrRun {
	qrRuns.Lock()
	defer qrRuns.Unlock()
	return qrRuns.m[id]
}

func (run *qrRun) isRunning() bool {
	run.mu.Lock()
	defer run.mu.Unlock()
	return run.phase != "finished"
}

func (run *qrRun) step(s string) {
	run.mu.Lock()
	run.steps = append(run.steps, s)
	run.mu.Unlock()
}

func (run *qrRun) cardByID(id string) *qrCard {
	for _, c := range run.cards {
		if c.spec.ID == id {
			return c
		}
	}
	return nil
}

func (c *qrCard) setStatus(s, why string) {
	c.mu.Lock()
	c.status, c.why = s, why
	c.mu.Unlock()
}

func (c *qrCard) getStatus() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

func (c *qrCard) note(f string, a ...any) {
	c.mu.Lock()
	c.notes = append(c.notes, fmt.Sprintf(f, a...))
	c.mu.Unlock()
}

// stop ends the card: no new iteration starts, and statements in flight are cut.
func (c *qrCard) stop(reason string) {
	c.stopOnce.Do(func() {
		c.mu.Lock()
		c.stopReason = reason
		c.mu.Unlock()
		close(c.stopCh)
	})
}

func (c *qrCard) stopped() bool {
	select {
	case <-c.stopCh:
		return true
	default:
		return false
	}
}

func (c *qrCard) finished() bool {
	select {
	case <-c.finishedCh:
		return true
	default:
		return false
	}
}

// ---- starting ----

// launch prepares every card (connect, check, Setup) and, if all is well, starts them.
func (run *qrRun) launch() {
	go func() {
		if err := run.prepare(); err != nil {
			for _, c := range run.cards {
				if c.spec.Skip {
					c.setStatus("skipped", "skipped in this run")
				} else {
					c.setStatus("not started", "the run could not start")
				}
			}
			run.mu.Lock()
			run.phase, run.outcome, run.message = "finished", "failed", err.Error()
			run.end = time.Now()
			run.mu.Unlock()
			qrPktNotify(run.id, "finished", "failed")
			run.closeAll()
			run.save()
			return
		}
		run.execute()
	}()
}

func (run *qrRun) prepare() error {
	ctx, cancel := context.WithTimeout(run.ctx, 2*time.Minute)
	defer cancel()
	// Servers first: one admin pool each, and its connection budget.
	need := map[string]int{}
	for _, c := range run.cards {
		if c.spec.Skip {
			continue
		}
		if err := run.dial(ctx, &c.target); err != nil {
			return fmt.Errorf("%s (%s): %v", c.label, c.target.label, err)
		}
		need[c.target.key] += c.spec.Threads
	}
	keys := make([]string, 0, len(need))
	for k := range need {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		var t qrTargetConn
		for _, c := range run.cards {
			if c.target.key == k {
				t = c.target
				break
			}
		}
		run.step("Connecting to " + t.label)
		db, err := run.app.openStackDB(t.stackID, t.containerID, t.driver, qrDSNWithoutDB(t))
		if err != nil {
			return fmt.Errorf("%s: %v", t.label, err)
		}
		db.SetMaxOpenConns(4)
		db.SetMaxIdleConns(4)
		s := &qrServer{key: k, label: t.label, engine: t.engine, proxy: t.proxy, db: db,
			token: qrMarker + "-poll-" + run.id, poll: 200 * time.Millisecond}
		run.servers[k] = s
		// A VM node's link to its stack network can take a minute or two to come back
		// after DBCanvas restarts, so the first connection is retried for a while.
		for wait := 2 * time.Second; ; wait *= 2 {
			pctx, pcancel := context.WithTimeout(ctx, 15*time.Second)
			err = db.PingContext(pctx)
			pcancel()
			if err == nil || wait > 32*time.Second || ctx.Err() != nil {
				break
			}
			run.step(fmt.Sprintf("Waiting for %s to answer (%v)", t.label, err))
			select {
			case <-ctx.Done():
			case <-time.After(wait):
			}
		}
		if err != nil {
			return fmt.Errorf("%s: cannot connect: %v", t.label, err)
		}
		if !t.proxy {
			max, cur, err := s.connections(ctx)
			if err == nil && max > 0 {
				if cur+need[k]+2 > max {
					return fmt.Errorf("%s allows max_connections=%d and has %d connected; this run needs %d more. Lower the threads or raise max_connections", t.label, max, cur, need[k]+2)
				}
				if float64(cur+need[k]+2) > 0.8*float64(max) {
					run.mu.Lock()
					run.warnings = append(run.warnings, qrProblem{Field: "server", Warning: true,
						Message: fmt.Sprintf("%s: this run takes %d of max_connections=%d (with %d already connected)", t.label, need[k]+2, max, cur)})
					run.mu.Unlock()
				}
			}
		}
	}
	// Then each card's sessions, and their Setup.
	for _, c := range run.cards {
		if c.spec.Skip {
			continue
		}
		c.server = run.servers[c.target.key]
		run.step(fmt.Sprintf("Opening %d session(s) for %s", c.spec.Threads, c.label))
		db, err := run.app.openStackDB(c.target.stackID, c.target.containerID, c.target.driver, c.target.cardDSN)
		if err != nil {
			return fmt.Errorf("%s: %v", c.label, err)
		}
		db.SetMaxOpenConns(c.spec.Threads)
		db.SetMaxIdleConns(c.spec.Threads)
		db.SetConnMaxLifetime(0)
		c.db = db
		for i := 0; i < c.spec.Threads; i++ {
			cctx, ccancel := context.WithTimeout(ctx, 20*time.Second)
			conn, err := db.Conn(cctx)
			ccancel()
			if err != nil {
				return fmt.Errorf("%s, session %d: cannot connect: %v", c.label, i+1, err)
			}
			s := &qrSession{idx: i, conn: conn, state: "waiting", rng: rand.New(rand.NewSource(time.Now().UnixNano() + int64(i)*7919))}
			q := "SELECT CONNECTION_ID()"
			if c.target.engine == "postgres" {
				q = "SELECT pg_backend_pid()"
			}
			_ = conn.QueryRowContext(ctx, "/* "+c.token+" */ "+q).Scan(&s.serverID)
			c.sessions = append(c.sessions, s)
		}
		if len(c.setup) > 0 {
			run.step("Setup of " + c.label)
			for _, s := range c.sessions {
				for k, st := range c.setup {
					if st.Sleep > 0 {
						time.Sleep(st.Sleep)
						continue
					}
					sql := qrFill(st.SQL, int64(s.idx+1), 0, s.rng)
					sctx, scancel := context.WithTimeout(ctx, 60*time.Second)
					_, err := s.conn.ExecContext(sctx, "/* "+c.token+" */ "+sql)
					scancel()
					if err != nil {
						return fmt.Errorf("%s, Setup statement %d on session %d: %v", c.label, k+1, s.idx+1, err)
					}
					if qrOpensTxn(st.Verb, sql) {
						s.inTxn = true
					}
				}
			}
		}
		if c.target.engine == "mysql" && len(c.sessions) > 0 {
			// The sessions' own value, which Setup may have changed: evidence reads the global one.
			_ = c.sessions[0].conn.QueryRowContext(ctx, "/* "+c.token+" */ SELECT @@SESSION.innodb_lock_wait_timeout").Scan(&c.lockWaitS)
		}
	}
	return nil
}

// qrDSNWithoutDB is the target's DSN on no database (MySQL) or its own (PostgreSQL,
// which needs one): the admin pool must work even when the card's database is the
// one the scenario creates.
func qrDSNWithoutDB(t qrTargetConn) string {
	if t.engine != "mysql" {
		return t.dsn
	}
	if i := strings.Index(t.dsn, ")/"); i >= 0 {
		rest := t.dsn[i+2:]
		q := ""
		if j := strings.IndexByte(rest, '?'); j >= 0 {
			q = rest[j:]
		}
		return t.dsn[:i+2] + q
	}
	return t.dsn
}

func qrOpensTxn(verb, sql string) bool {
	up := strings.ToUpper(strings.TrimSpace(dexStripLeadingComments(sql)))
	return verb == "BEGIN" || strings.HasPrefix(up, "START TRANSACTION")
}

// connections is the server's max_connections and how many are connected now.
func (s *qrServer) connections(ctx context.Context) (max, cur int, err error) {
	q := "SELECT @@max_connections, (SELECT COUNT(*) FROM information_schema.PROCESSLIST)"
	if s.engine == "postgres" {
		q = "SELECT current_setting('max_connections')::int, (SELECT count(*)::int FROM pg_stat_activity WHERE backend_type = 'client backend')"
	}
	err = s.db.QueryRowContext(ctx, dexTaggedLook(s.engine, q, s.token)).Scan(&max, &cur)
	return
}

// ---- running ----

func (run *qrRun) execute() {
	// The evidence baseline and the raised settings come before the clock starts.
	run.step("Reading the servers' counters")
	run.evidencePrepare()
	t0 := time.Now()
	run.mu.Lock()
	run.start, run.phase = t0, "running"
	run.mu.Unlock()
	for _, c := range run.cards {
		c.rec = newQRRecorder(t0, len(c.sessions))
	}
	// One poller per server: it opens and closes the gates, and tells the lanes which
	// statements wait on the server and for what.
	for _, s := range run.servers {
		gated := false
		for _, c := range run.cards {
			if c.server == s && c.spec.Gate.Enabled {
				gated = true
				if p := time.Duration(c.spec.Gate.PollMs) * time.Millisecond; p >= 100*time.Millisecond && p < s.poll {
					s.poll = p
				}
			}
		}
		if !gated {
			s.poll = 500 * time.Millisecond
		}
		if !s.proxy {
			go run.pollServer(s)
		}
	}
	var wg sync.WaitGroup
	for _, c := range run.cards {
		wg.Add(1)
		go func(c *qrCard) {
			defer wg.Done()
			defer close(c.finishedCh)
			run.runCard(c)
		}(c)
	}
	sampleDone := make(chan struct{})
	go run.sampler(sampleDone)
	run.evidenceStart()
	run.faultsStart()
	wg.Wait()
	run.faultsStop()
	// Close the card sessions before the evidence's last reading: PostgreSQL backends keep
	// their counters (deadlocks, commits) pending for up to 10 s while idle and publish them
	// when they exit.
	run.closeSessions()
	run.evidenceStop()
	close(sampleDone)
	end := time.Now()
	for _, c := range run.cards {
		if c.rec != nil {
			c.rec.closeSegs(end)
		}
	}
	run.mu.Lock()
	run.end = end
	run.outcome = run.computeOutcome()
	run.phase = "finished"
	outcome := run.outcome
	run.mu.Unlock()
	qrPktNotify(run.id, "finished", outcome)
	for _, c := range run.cards {
		c.mu.Lock()
		for _, l := range c.left {
			if !l.Ended {
				run.addNote("%s left `%s` running on %s (id %d).", c.label, qrClip(l.SQL, 80), l.Server, l.ServerID)
			}
		}
		c.mu.Unlock()
	}
	run.checkExpectations()
	run.runCleanup()
	run.cancel() // the pollers
	run.closeAll()
	run.save()
}

func (run *qrRun) computeOutcome() string {
	if run.stopped {
		return "stopped"
	}
	failed, errs, active := 0, 0, 0
	for _, c := range run.cards {
		st := c.getStatus()
		if st == "skipped" {
			continue
		}
		active++
		switch st {
		case "failed":
			failed++
		case "done with errors":
			errs++
		}
	}
	switch {
	case active > 0 && failed == active:
		return "failed"
	case failed > 0 || errs > 0:
		return "done with errors"
	}
	return "done"
}

// closeSessions closes the card sessions' connections, except those still running a statement
// left running.
func (run *qrRun) closeSessions() {
	for _, c := range run.cards {
		for _, s := range c.sessions {
			s.mu.Lock()
			left := s.left
			s.mu.Unlock()
			if !left && s.conn != nil {
				s.conn.Close()
			}
		}
		// A closed sql.Conn goes back to the pool, still connected: close the pool too.
		if c.db != nil && !c.hasLeft() {
			c.db.Close()
		}
	}
}

// closeAll closes every connection that is not still running a statement left running.
func (run *qrRun) closeAll() {
	for _, c := range run.cards {
		for _, s := range c.sessions {
			s.mu.Lock()
			left := s.left
			s.mu.Unlock()
			if !left && s.conn != nil {
				s.conn.Close()
			}
		}
		if c.db != nil && !c.hasLeft() {
			c.db.Close()
		}
	}
	for _, s := range run.servers {
		if !run.anyLeftOn(s) {
			s.db.Close()
		}
	}
}

func (c *qrCard) hasLeft() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, l := range c.left {
		if !l.Ended {
			return true
		}
	}
	return false
}

func (run *qrRun) anyLeftOn(s *qrServer) bool {
	for _, c := range run.cards {
		if c.server == s && c.hasLeft() {
			return true
		}
	}
	return false
}

// sampler writes each card's session counts once a second.
func (run *qrRun) sampler(done chan struct{}) {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return
		case now := <-tick.C:
			for _, c := range run.cards {
				if c.rec == nil {
					continue
				}
				var running, blocked, waiting, gated int
				for _, s := range c.sessions {
					s.mu.Lock()
					switch s.state {
					case "running", "sleep":
						if s.blocked != "" {
							blocked++
						} else {
							running++
						}
					case "waiting":
						waiting++
					case "gated":
						gated++
					}
					s.mu.Unlock()
				}
				c.rec.sample(now, running, blocked, waiting, gated, gated*250)
			}
		}
	}
}

func (run *qrRun) runCard(c *qrCard) {
	if c.spec.Skip {
		c.setStatus("skipped", "skipped in this run")
		return
	}
	t0 := run.start
	deadline := t0.Add(time.Duration(c.spec.TimeLimitS) * time.Second)
	why := qrStartWhy(run, c)
	for _, s := range c.sessions {
		c.rec.seg(s.idx, "waiting", why, t0)
	}
	c.setStatus("waiting", why)
	// Wait for the start rule.
	tick := time.NewTicker(20 * time.Millisecond)
	for !run.startRuleMet(c) {
		select {
		case <-run.ctx.Done():
			tick.Stop()
			c.runStopped.Store(true)
			c.endNotStarted("the run was stopped before it started")
			return
		case <-c.stopCh:
			tick.Stop()
			c.endNotStarted("stopped before it started")
			return
		case now := <-tick.C:
			if c.spec.Start.Kind == "card" {
				// Waiting on another card has no limit of its own: it lasts until that
				// card has started, run long enough or finished, or has ended without.
				if o := run.cardByID(c.spec.Start.Card); o != nil && o.finished() && !run.startRuleMet(c) {
					tick.Stop()
					c.endNotStarted(o.label + " ended before " + strings.TrimPrefix(why, "waiting for "))
					return
				}
				continue
			}
			if now.After(deadline) {
				tick.Stop()
				c.endNotStarted("reached its time limit waiting: " + why)
				return
			}
		}
	}
	tick.Stop()
	start := time.Now()
	c.mu.Lock()
	c.startedAt = start
	c.status, c.why = "running", ""
	c.mu.Unlock()
	run.evidenceEvent("start", c)
	cardDeadline := start.Add(time.Duration(c.spec.TimeLimitS) * time.Second)
	go run.watchStops(c, cardDeadline)

	var wg sync.WaitGroup
	for _, s := range c.sessions {
		wg.Add(1)
		go func(s *qrSession) {
			defer wg.Done()
			run.runSession(c, s)
		}(s)
	}
	wg.Wait()
	c.stop("finished") // releases the stop watcher when the count ran out
	c.endedAt = time.Now()
	run.runTeardown(c)
	c.finalStatus()
	run.evidenceEvent("finish", c)
}

func (c *qrCard) endNotStarted(why string) {
	now := time.Now()
	c.rec.closeSegs(now)
	c.mu.Lock()
	c.status, c.why, c.endedAt = "not started", why, now
	c.mu.Unlock()
	c.run.runTeardown(c)
}

func qrStartWhy(run *qrRun, c *qrCard) string {
	switch c.spec.Start.Kind {
	case "delay":
		return fmt.Sprintf("starts %d ms after the run", c.spec.Start.DelayMs)
	case "card":
		other := c.spec.Start.Card
		if o := run.cardByID(other); o != nil {
			other = o.label
		}
		switch c.spec.Start.Event {
		case "starts":
			return "waiting for " + other + " to start"
		case "finishes":
			return "waiting for " + other + " to finish"
		default:
			return fmt.Sprintf("waiting for %s running ≥ %d ms", other, c.spec.Start.MinRunningMs)
		}
	case "gate":
		return "waiting for its run condition"
	}
	return ""
}

func (run *qrRun) startRuleMet(c *qrCard) bool {
	switch c.spec.Start.Kind {
	case "delay":
		return time.Since(run.start) >= time.Duration(c.spec.Start.DelayMs)*time.Millisecond
	case "card":
		o := run.cardByID(c.spec.Start.Card)
		if o == nil {
			return false
		}
		o.mu.Lock()
		started, ended := o.startedAt, o.endedAt
		o.mu.Unlock()
		switch c.spec.Start.Event {
		case "starts":
			return !started.IsZero()
		case "finishes":
			return o.finished() && !started.IsZero()
		default:
			return !started.IsZero() && ended.IsZero() &&
				time.Since(started) >= time.Duration(c.spec.Start.MinRunningMs)*time.Millisecond
		}
	case "gate":
		return c.gateOpen.Load()
	}
	return true
}

// watchStops ends the card by its stop rules, its time limit or the run's Stop.
func (run *qrRun) watchStops(c *qrCard, deadline time.Time) {
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	for {
		select {
		case <-c.stopCh:
			run.cutInFlight(c)
			return
		case <-run.ctx.Done():
			c.runStopped.Store(true)
			c.stop("the run was stopped")
		case <-timer.C:
			c.stop(fmt.Sprintf("time limit (%d s)", c.spec.TimeLimitS))
		case <-tick.C:
			sp := c.spec.Stop
			// A rule that ends the card lets the statements in flight finish for a
			// moment first: they were usually released by the same event (the probes
			// behind an ALTER that just finished).
			if sp.GateCloses && c.gateOpened.Load() && !c.gateOpen.Load() {
				c.graceful.Store(true)
				c.stop("its run condition closed")
			}
			if sp.AfterCard != "" {
				if o := run.cardByID(sp.AfterCard); o != nil && o.finished() {
					c.graceful.Store(true)
					c.stop(o.label + " finished")
				}
			}
			if sp.OnError || sp.ErrorPct > 0 {
				run.checkErrorStop(c)
			}
		}
	}
}

func (run *qrRun) checkErrorStop(c *qrCard) {
	secs := c.rec.seconds(0)
	if c.spec.Stop.OnError {
		for _, s := range secs {
			if s.Failed > 0 {
				c.stop("first error")
				return
			}
		}
	}
	if pct := c.spec.Stop.ErrorPct; pct > 0 {
		from := len(secs) - 5
		if from < 0 {
			from = 0
		}
		var ok, bad int64
		for _, s := range secs[from:] {
			ok += s.Completed
			bad += s.Failed
		}
		if ok+bad >= 10 && float64(bad)*100 > float64(pct)*float64(ok+bad) {
			c.stop(fmt.Sprintf("errors above %d %% over 5 s", pct))
		}
	}
}

// cutInFlight ends on the server every statement the card's sessions are running,
// unless the card leaves them running.
func (run *qrRun) cutInFlight(c *qrCard) {
	if c.graceful.Load() && !c.runStopped.Load() {
		deadline := time.Now().Add(qrGrace)
		for time.Now().Before(deadline) && c.anyInFlight() {
			time.Sleep(20 * time.Millisecond)
		}
	}
	c.cutStarted.Store(true)
	for _, s := range c.sessions {
		s.mu.Lock()
		inFlight, id, since := s.inFlight, s.serverID, s.stmtStart
		s.mu.Unlock()
		if inFlight == "" {
			continue
		}
		if c.spec.LeaveRunning {
			continue // runSession sees the stop and leaves it
		}
		go run.killStatement(c, s, id, since)
	}
}

// qrGrace is how long statements in flight may go on after a rule ended their card.
const qrGrace = 2 * time.Second

func (c *qrCard) anyInFlight() bool {
	for _, s := range c.sessions {
		s.mu.Lock()
		busy := s.inFlight != "" && !s.left
		s.mu.Unlock()
		if busy {
			return true
		}
	}
	return false
}

// killStatement ends one session's statement on the server.
func (run *qrRun) killStatement(c *qrCard, s *qrSession, id int64, since time.Time) {
	srv := c.server
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if srv.proxy || id == 0 {
		return // exec cancels the statement itself (see there)
	}
	s.killSent.Store(true)
	var err error
	if c.target.engine == "mysql" {
		_, err = srv.db.ExecContext(ctx, fmt.Sprintf("/* %s */ KILL QUERY %d", srv.token, id))
	} else {
		var ok bool
		err = srv.db.QueryRowContext(ctx, fmt.Sprintf("/* %s */ SELECT pg_cancel_backend(%d)", srv.token, id)).Scan(&ok)
	}
	s.mu.Lock()
	still := s.inFlight != ""
	s.mu.Unlock()
	if err != nil && still {
		c.note("session %d: could not end its statement on %s: %v", s.idx+1, srv.label, err)
	}
}

// runSession is one session's loop.
func (run *qrRun) runSession(c *qrCard, s *qrSession) {
	thread := int64(s.idx + 1)
	gateEvery := c.spec.Gate.Enabled && c.spec.Gate.Check != "once"
	var next time.Time
	var interval time.Duration
	if c.spec.Pace.PerS > 0 {
		interval = time.Duration(float64(time.Second) * float64(c.spec.Threads) / c.spec.Pace.PerS)
		next = time.Now().Add(time.Duration(s.idx) * interval / time.Duration(c.spec.Threads))
	}
	defer func() {
		s.mu.Lock()
		if !s.left {
			s.state = "done"
		}
		s.mu.Unlock()
	}()
	for {
		if c.stopped() || s.isGone() {
			c.rec.seg(s.idx, "", "", time.Now())
			return
		}
		n := c.iteration.Add(1)
		if c.spec.Count > 0 && n > c.spec.Count {
			c.rec.seg(s.idx, "", "", time.Now())
			return
		}
		if gateEvery && !c.gateOpen.Load() {
			s.setState("gated")
			c.rec.seg(s.idx, "gated", qrGateWhy(c), time.Now())
			for !c.gateOpen.Load() {
				select {
				case <-c.stopCh:
					c.rec.seg(s.idx, "", "", time.Now())
					return
				case <-time.After(20 * time.Millisecond):
				}
			}
		}
		if interval > 0 {
			if d := time.Until(next); d > 0 {
				s.setState("sleep")
				c.rec.seg(s.idx, "sleep", "pace", time.Now())
				select {
				case <-c.stopCh:
					c.rec.seg(s.idx, "", "", time.Now())
					return
				case <-time.After(d):
				}
			}
			next = next.Add(interval)
			if time.Until(next) < -interval {
				next = time.Now() // fell behind: closed loop, do not queue up work
			}
		}
		if !run.iterate(c, s, thread, n) {
			return
		}
		if c.spec.Pace.ThinkMs > 0 {
			s.setState("sleep")
			c.rec.seg(s.idx, "sleep", "think time", time.Now())
			select {
			case <-c.stopCh:
				c.rec.seg(s.idx, "", "", time.Now())
				return
			case <-time.After(time.Duration(c.spec.Pace.ThinkMs) * time.Millisecond):
			}
		}
	}
}

func (s *qrSession) setState(st string) {
	s.mu.Lock()
	s.state = st
	s.mu.Unlock()
}

func (s *qrSession) isGone() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gone || s.left
}

func qrGateWhy(c *qrCard) string {
	g := c.spec.Gate
	if g.On == "metric" && g.Metric != nil {
		return fmt.Sprintf("gated: %s %s %g is false", qrClip(g.Metric.SQL, 40), g.Metric.Op, g.Metric.Value)
	}
	what := "statement matching " + g.Pattern
	if g.On == "state" {
		what = "session in state " + g.Pattern
	}
	if g.Condition == "no_match" {
		return "gated: a " + what + " is running"
	}
	return "gated: no " + what + " running"
}

// iterate runs one iteration of the Body. It returns false when the session must end
// (its connection is gone, or the card was stopped mid-iteration).
func (run *qrRun) iterate(c *qrCard, s *qrSession, thread, n int64) bool {
	t0 := time.Now()
	c.rec.started(t0)
	s.setState("running")
	c.rec.seg(s.idx, "running", "", t0)
	txn := c.spec.Txn.Mode == "iteration"
	if txn {
		for _, q := range qrBeginSQL(c.target.engine, c.spec.Txn.Isolation) {
			if outcome, _ := run.exec(c, s, q, n, -1, "txn", false); outcome != "ok" {
				c.rec.done(time.Now(), time.Since(t0), outcome, qrClassOther)
				return outcome != "cut" && outcome != "left" && !s.isGone()
			}
		}
	}
	for k, st := range c.body {
		if st.Sleep > 0 {
			s.setState("sleep")
			c.rec.seg(s.idx, "sleep", fmt.Sprintf("@sleep %s", st.Sleep), time.Now())
			select {
			case <-c.stopCh:
				// A stop during a pause ends the iteration as cut.
				if txn || s.inTxn {
					run.rollback(c, s)
				}
				c.rec.done(time.Now(), time.Since(t0), "cut", "")
				c.markCut(true)
				return false
			case <-time.After(st.Sleep):
			}
			s.setState("running")
			c.rec.seg(s.idx, "running", "", time.Now())
			continue
		}
		sql := qrFill(st.SQL, thread, n, s.rng)
		keep := c.spec.KeepResults > 0 && n <= int64(c.spec.KeepResults)
		outcome, class := run.exec(c, s, sql, n, k, "body", keep)
		if outcome == "ok" {
			if qrOpensTxn(st.Verb, sql) {
				s.inTxn = true
			} else if st.Verb == "COMMIT" || st.Verb == "ROLLBACK" {
				s.inTxn = false
			}
			continue
		}
		end := time.Now()
		c.rec.done(end, end.Sub(t0), outcome, class)
		if outcome == "left" {
			return false
		}
		if outcome == "cut" {
			c.markCut(true)
			if !s.isGone() && (txn || s.inTxn) {
				run.rollback(c, s)
			}
			return false
		}
		if txn && !s.isGone() {
			run.rollback(c, s)
		}
		return !s.isGone()
	}
	if txn {
		end := "COMMIT"
		if c.spec.Txn.End == "rollback" {
			end = "ROLLBACK"
		}
		if outcome, class := run.exec(c, s, end, n, -1, "txn", false); outcome != "ok" {
			c.rec.done(time.Now(), time.Since(t0), outcome, class)
			return outcome != "cut" && outcome != "left" && !s.isGone()
		}
	}
	c.rec.done(time.Now(), time.Since(t0), "ok", "")
	c.markCut(false)
	return true
}

func (c *qrCard) markCut(v bool) {
	c.mu.Lock()
	c.lastCut = v
	c.mu.Unlock()
}

func (run *qrRun) rollback(c *qrCard, s *qrSession) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	s.conn.ExecContext(ctx, "/* "+c.token+" */ ROLLBACK")
	s.inTxn = false
}

func qrBeginSQL(engine, iso string) []string {
	lvl := qrIsolations[strings.ToLower(iso)]
	if engine == "postgres" {
		if lvl != "" {
			return []string{"BEGIN ISOLATION LEVEL " + lvl}
		}
		return []string{"BEGIN"}
	}
	if lvl != "" {
		return []string{"SET TRANSACTION ISOLATION LEVEL " + lvl, "START TRANSACTION"}
	}
	return []string{"START TRANSACTION"}
}

type qrExecResult struct {
	err      error
	affected *int64
	cols     []string
	rows     [][]string
	more     bool
}

// exec runs one statement on a session and logs it. Outcome: ok, error, cut or left.
func (run *qrRun) exec(c *qrCard, s *qrSession, sql string, iteration int64, step int, part string, keep bool) (string, string) {
	text := "/* " + c.token + " */ " + sql
	start := time.Now()
	s.mu.Lock()
	s.inFlight, s.stmtStart = sql, start
	s.mu.Unlock()
	if c.cutStarted.Load() && !c.spec.LeaveRunning {
		// The card is already being stopped: do not start new work.
		s.mu.Lock()
		s.inFlight = ""
		s.mu.Unlock()
		return "cut", qrClassCut
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.cancelRun, s.missing = cancel, time.Time{}
	s.mu.Unlock()
	resCh := make(chan qrExecResult, 1)
	go func() {
		resCh <- qrRunStmt(ctx, s.conn, text, keep && qrRowVerbs[dexVerbOf(sql)])
	}()
	var res qrExecResult
	select {
	case res = <-resCh:
	case <-c.stopCh:
		if c.spec.LeaveRunning {
			run.leave(c, s, sql, start, cancel, resCh)
			return "left", ""
		}
		if c.server.proxy || s.serverID == 0 {
			// Through a proxy the session id is the proxy's: closing the connection
			// is all that can be done, and the statement may go on on the backend.
			c.note("session %d: cut through a proxy by closing its connection; the statement may still run on the backend", s.idx+1)
			cancel()
		}
		// cutInFlight sends the kill (after the grace, for a rule); give the server
		// time to answer it.
		select {
		case res = <-resCh:
		case <-time.After(10*time.Second + qrGrace):
			cancel()
			res = <-resCh
		}
	}
	cancel()
	end := time.Now()
	s.mu.Lock()
	s.inFlight = ""
	if s.blocked != "" {
		s.blocked = ""
		c.rec.seg(s.idx, "running", "", end)
	}
	s.mu.Unlock()
	l := qrStmtLog{Session: s.idx + 1, Iteration: iteration, Step: step + 1, Part: part, SQL: qrClip(sql, 300), Full: qrWhole(sql),
		Start: c.rec.ms(start), End: c.rec.ms(end), Rows: res.affected}
	outcome, class := "ok", ""
	s.mu.Lock()
	lost := s.lost
	s.cancelRun = nil
	s.mu.Unlock()
	if lost && res.err != nil {
		// The server restarted under the statement: the connection is gone, though
		// nothing on the way said so.
		res.err = fmt.Errorf("lost connection: %s no longer has this session (it restarted)", c.server.label)
	}
	if s.killSent.Swap(false) && res.err == nil {
		// SLEEP() and some others return normally when killed: still a cut.
		outcome, class = "cut", qrClassCut
		l.Outcome = "cut"
	} else if res.err != nil {
		var code string
		class, code = qrClassify(res.err)
		if c.stopped() && (class == qrClassCut || class == qrClassConnLost || ctx.Err() != nil) {
			class, outcome = qrClassCut, "cut"
		} else {
			outcome = "error"
			if class == qrClassCut {
				class = qrClassOther // ended on the server by someone else
			}
			if c.rec.errorSeen(end, class, code, res.err.Error(), sql) {
				qrPktNotify(run.id, "card-error", c.label+" first error: "+qrClip(res.err.Error(), 120))
				run.evidenceEvent("first-error", c)
			}
		}
		if class == qrClassConnLost {
			s.mu.Lock()
			s.gone = true
			s.mu.Unlock()
			c.lostConn.Store(true)
			c.rec.seg(s.idx, "cut", "connection lost", end)
		}
		l.Outcome, l.Class, l.Code, l.Message = outcome, class, code, qrClip(res.err.Error(), 500)
	} else if outcome == "ok" {
		l.Outcome = "ok"
	}
	if outcome == "cut" {
		c.rec.seg(s.idx, "cut", "cut by "+c.reason(), end)
	}
	c.rec.stmt(l)
	if keep && res.err == nil {
		c.mu.Lock()
		if len(c.results) < 200 {
			c.results = append(c.results, qrResult{Session: s.idx + 1, Iteration: iteration, Step: step + 1, SQL: qrClip(sql, 300),
				Columns: res.cols, Rows: res.rows, RowsAffected: res.affected, More: res.more})
		}
		c.mu.Unlock()
	}
	return outcome, class
}

func (c *qrCard) reason() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopReason == "" {
		return "a stop"
	}
	return c.stopReason
}

// leave abandons a statement to the server: the card ends, the statement goes on, and
// the run names it until it ends by itself or is killed from the page.
func (run *qrRun) leave(c *qrCard, s *qrSession, sql string, start time.Time, cancel context.CancelFunc, resCh chan qrExecResult) {
	s.mu.Lock()
	s.left, s.state = true, "left"
	id := s.serverID
	s.mu.Unlock()
	c.rec.seg(s.idx, "left", "left running", time.Now())
	c.mu.Lock()
	c.left = append(c.left, qrLeftStmt{Card: c.spec.ID, Label: c.label, Session: s.idx + 1, Server: c.server.label,
		ServerID: id, SQL: qrClip(sql, 300), SinceMs: c.rec.ms(start)})
	c.mu.Unlock()
	go func() {
		<-resCh
		cancel()
		c.mu.Lock()
		for i := range c.left {
			if c.left[i].Session == s.idx+1 {
				c.left[i].Ended = true
			}
		}
		c.mu.Unlock()
		s.conn.Close()
	}()
}

// qrRunStmt runs a statement and, when asked, keeps its first 50 rows.
func qrRunStmt(ctx context.Context, conn *sql.Conn, text string, rowsWanted bool) qrExecResult {
	if !rowsWanted {
		r, err := conn.ExecContext(ctx, text)
		if err != nil {
			return qrExecResult{err: err}
		}
		var res qrExecResult
		if n, err := r.RowsAffected(); err == nil {
			res.affected = &n
		}
		return res
	}
	rows, err := conn.QueryContext(ctx, text)
	if err != nil {
		return qrExecResult{err: err}
	}
	defer rows.Close()
	var res qrExecResult
	res.cols, _ = rows.Columns()
	vals := make([]sql.RawBytes, len(res.cols))
	ptrs := make([]any, len(vals))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if len(res.rows) >= 50 {
			res.more = true
			continue
		}
		if err := rows.Scan(ptrs...); err != nil {
			return qrExecResult{err: err}
		}
		row := make([]string, len(vals))
		for i, v := range vals {
			if v == nil {
				row[i] = "NULL"
			} else {
				row[i] = qrClip(string(v), 200)
			}
		}
		res.rows = append(res.rows, row)
	}
	res.err = rows.Err()
	return res
}

// runTeardown runs the Teardown on every session still connected, and ends any
// transaction a cut left open.
func (run *qrRun) runTeardown(c *qrCard) {
	for _, s := range c.sessions {
		if s.isGone() {
			continue
		}
		s.setState("done")
		if s.inTxn && len(c.teardown) == 0 {
			run.rollback(c, s)
		}
		for k, st := range c.teardown {
			if st.Sleep > 0 {
				time.Sleep(st.Sleep)
				continue
			}
			sql := qrFill(st.SQL, int64(s.idx+1), c.iteration.Load(), s.rng)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			start := time.Now()
			_, err := s.conn.ExecContext(ctx, "/* "+c.token+" */ "+sql)
			cancel()
			if c.rec != nil {
				l := qrStmtLog{Session: s.idx + 1, Step: k + 1, Part: "teardown", SQL: qrClip(sql, 300), Full: qrWhole(sql),
					Start: c.rec.ms(start), End: c.rec.ms(time.Now()), Outcome: "ok"}
				if err != nil {
					l.Outcome, l.Message = "error", qrClip(err.Error(), 500)
					l.Class, l.Code = qrClassify(err)
				}
				c.rec.stmt(l)
			}
			if err != nil {
				c.note("Teardown statement %d failed on session %d: %v", k+1, s.idx+1, err)
				break
			}
		}
	}
}

// finalStatus names how a card that ran ended.
func (c *qrCard) finalStatus() {
	t := qrSumSeconds(c.rec.seconds(0), 0, -1)
	c.mu.Lock()
	defer c.mu.Unlock()
	reason := c.stopReason
	switch {
	case len(c.left) > 0:
		c.status, c.why = "left running", "statement left running on "+c.server.label
	case c.lostConn.Load() && t.Completed == 0:
		c.status, c.why = "failed", "connection lost"
	case c.runStopped.Load():
		c.status, c.why = "stopped", "the run was stopped"
	case t.Completed == 0 && t.Failed > 0:
		c.status, c.why = "failed", "every iteration failed"
	case t.Failed > 0 || c.lostConn.Load():
		c.status, c.why = "done with errors", fmt.Sprintf("%d of %d iterations failed", t.Failed, t.Completed+t.Failed)
	case c.lastCut && strings.HasPrefix(reason, "time limit"):
		c.status, c.why = "cut", "cut by its "+reason
	default:
		c.status = "done"
		if reason != "" && reason != "finished" {
			c.why = "stopped: " + reason
			if t.Cut > 0 {
				c.why += fmt.Sprintf(" (%d statement(s) cut)", t.Cut)
			}
		}
	}
}

// ---- the gate poller ----

// pollServer reads the server's processlist on one connection for every card on it.
func (run *qrRun) pollServer(s *qrServer) {
	tick := time.NewTicker(s.poll)
	defer tick.Stop()
	for {
		rows, err := s.readProcesslist(run.ctx)
		s.mu.Lock()
		s.rows, s.rowsAt, s.polled = rows, time.Now(), true
		s.rowsErr = ""
		if err != nil {
			s.rowsErr = err.Error()
		}
		s.mu.Unlock()
		if err == nil {
			run.markWaits(s, rows)
		}
		for _, c := range run.cards {
			if c.server != s || !c.spec.Gate.Enabled {
				continue
			}
			open := false
			if err == nil {
				open = run.evalGate(c, rows)
			}
			if open && !c.startedAt.IsZero() {
				c.gateOpened.Store(true)
			}
			c.gateOpen.Store(open)
		}
		select {
		case <-run.ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *qrServer) readProcesslist(ctx context.Context) ([]qrProcRow, error) {
	var queries []string
	if s.engine == "mysql" {
		queries = []string{
			"SELECT ID, COALESCE(INFO,''), COALESCE(STATE,''), COALESCE(TIME,0)*1000 FROM performance_schema.processlist WHERE COMMAND <> 'Sleep'",
			"SELECT ID, COALESCE(INFO,''), COALESCE(STATE,''), COALESCE(TIME,0)*1000 FROM information_schema.PROCESSLIST WHERE COMMAND <> 'Sleep'",
		}
	} else {
		queries = []string{`SELECT pid, COALESCE(query,''),
			COALESCE(state,'') || CASE WHEN wait_event IS NULL THEN '' ELSE ' ' || wait_event_type || ':' || wait_event END,
			COALESCE((EXTRACT(EPOCH FROM clock_timestamp() - query_start) * 1000)::bigint, 0)
			FROM pg_stat_activity WHERE state IS NOT NULL AND state <> 'idle' AND pid <> pg_backend_pid()`}
	}
	var lastErr error
	for _, q := range queries {
		qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		s.sent.Add(1)
		rows, err := s.db.QueryContext(qctx, dexTaggedLook(s.engine, q, s.token))
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		var out []qrProcRow
		for rows.Next() {
			var r qrProcRow
			if rows.Scan(&r.ID, &r.Text, &r.State, &r.AgeMs) == nil {
				// What DBCanvas sends to look opens no gate: this poller, the evidence and the
				// Explorer's reads. A person's statement in an Explorer tab, or a card's, is
				// load and may (dexobserve.go). A session idle in a transaction shows its last
				// statement, which can be the Explorer's although the transaction is the person's.
				if dexObserves(r.Text) && !strings.HasPrefix(r.State, "idle in transaction") {
					continue
				}
				out = append(out, r)
			}
		}
		err = rows.Err()
		rows.Close()
		cancel()
		if err == nil {
			if s.engine == "mysql" {
				s.markRowLockWaits(ctx, out)
			}
			return out, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// qrGateMatches is the rows a card's gate pattern matches (its own statements aside).
func qrGateMatches(g qrGateV2, re *regexp.Regexp, ownToken string, rows []qrProcRow) []qrProcRow {
	var out []qrProcRow
	for _, r := range rows {
		if ownToken != "" && strings.Contains(r.Text, ownToken) {
			continue
		}
		subject := r.Text
		if g.On == "state" {
			subject = r.State
		}
		if re != nil && re.MatchString(subject) && r.AgeMs >= int64(g.MinAgeMs) {
			out = append(out, r)
		}
	}
	return out
}

func (run *qrRun) evalGate(c *qrCard, rows []qrProcRow) bool {
	g := c.spec.Gate
	if g.On == "metric" {
		v, err := c.server.metric(run.ctx, g.Metric.SQL)
		if err != nil {
			return false
		}
		c.gateValue.Store(v)
		return qrCompare(v, g.Metric.Op, g.Metric.Value)
	}
	matched := len(qrGateMatches(g, c.gateRe, c.token, rows)) > 0
	if g.Condition == "no_match" {
		return !matched
	}
	return matched
}

func (s *qrServer) metric(ctx context.Context, q string) (float64, error) {
	qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var v sql.NullFloat64
	s.sent.Add(1)
	if err := s.db.QueryRowContext(qctx, dexTaggedLook(s.engine, q, s.token)).Scan(&v); err != nil {
		return 0, err
	}
	return v.Float64, nil
}

func qrCompare(v float64, op string, x float64) bool {
	switch op {
	case ">":
		return v > x
	case ">=":
		return v >= x
	case "<":
		return v < x
	case "<=":
		return v <= x
	case "=":
		return v == x
	case "!=":
		return v != x
	}
	return false
}

// ---- stopping ----

// stopAll is the page's Stop: every card ends, and what they run is ended.
func (run *qrRun) stopAll() {
	run.faultsStop()
	run.mu.Lock()
	run.stopped = true
	run.mu.Unlock()
	for _, c := range run.cards {
		c.runStopped.Store(true)
		c.stop("the run was stopped")
	}
	run.cancel()
}

// killLeft ends a statement that was left running, from the page's banner.
func (run *qrRun) killLeft(cardID string, session int) error {
	c := run.cardByID(cardID)
	if c == nil {
		return fmt.Errorf("no card %q", cardID)
	}
	c.mu.Lock()
	var l *qrLeftStmt
	for i := range c.left {
		if c.left[i].Session == session {
			l = &c.left[i]
		}
	}
	c.mu.Unlock()
	if l == nil {
		return fmt.Errorf("no statement left running on session %d of %s", session, c.label)
	}
	if l.Ended {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	srv := c.server
	q := fmt.Sprintf("KILL QUERY %d", l.ServerID)
	if c.target.engine == "postgres" {
		q = fmt.Sprintf("SELECT pg_cancel_backend(%d)", l.ServerID)
	}
	if _, err := srv.db.ExecContext(ctx, "/* "+srv.token+" */ "+q); err != nil {
		return fmt.Errorf("%s: %v", srv.label, err)
	}
	return nil
}

// runCleanup runs the scenario's cleanup statements once, on the first card's server.
func (run *qrRun) runCleanup() {
	if strings.TrimSpace(run.cleanup) == "" {
		return
	}
	var c *qrCard
	for _, x := range run.cards {
		if !x.spec.Skip && x.db != nil {
			c = x
			break
		}
	}
	if c == nil {
		return
	}
	steps, err := qrParseScriptFor(c.target.engine, run.cleanup)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	// A connection of its own: the card's pool is the size of its sessions, all of
	// them still held.
	db, err := run.app.openStackDB(c.target.stackID, c.target.containerID, c.target.driver, c.target.cardDSN)
	if err != nil {
		run.addNote("Cleanup could not connect: %v", err)
		return
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		run.addNote("Cleanup could not connect: %v", err)
		return
	}
	defer conn.Close()
	for _, st := range steps {
		if st.SQL == "" {
			continue
		}
		if _, err := conn.ExecContext(ctx, "/* "+c.token+" */ "+st.SQL); err != nil {
			run.addNote("Cleanup: %s: %v", qrClip(st.SQL, 80), err)
			return
		}
	}
}

func (run *qrRun) addNote(f string, a ...any) {
	run.mu.Lock()
	if run.note != "" {
		run.note += " "
	}
	run.note += fmt.Sprintf(f, a...)
	run.mu.Unlock()
}

// save keeps a finished run, so it is still listed after a reload or a restart.
func (run *qrRun) save() {
	if run.app == nil || run.app.store == nil {
		return
	}
	d := run.snapshot(0, true)
	d.Saved = true
	d.Takes = run.takesCopy()
	var stackID int64
	for _, c := range run.cards {
		if !c.spec.Skip {
			stackID = c.spec.StackID
			break
		}
	}
	run.mu.Lock()
	end := run.end
	run.mu.Unlock()
	if end.IsZero() {
		end = time.Now()
	}
	if err := run.app.store.SaveToolRun("queryrun", d.ID, stackID, end, d); err != nil {
		log.Printf("query runner: keep run %s: %v", d.ID, err)
	}
}

// markRowLockWaits sets the state of the sessions InnoDB has in LOCK WAIT, which the
// processlist shows only as "updating" or "executing".
func (s *qrServer) markRowLockWaits(ctx context.Context, rows []qrProcRow) {
	qctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	s.sent.Add(1)
	r, err := s.db.QueryContext(qctx, "/* "+s.token+" */ "+lockReadMyWaiting)
	if err != nil {
		return
	}
	defer r.Close()
	waiting := map[int64]bool{}
	for r.Next() {
		var id int64
		if r.Scan(&id) == nil {
			waiting[id] = true
		}
	}
	for i := range rows {
		if waiting[rows[i].ID] {
			rows[i].State = "row lock wait (" + rows[i].State + ")"
		}
	}
}

// qrWaitState is whether a processlist state is a wait on the server (a lock, a
// metadata lock, a flush), as opposed to work or a user sleep.
func qrWaitState(engine, state string) bool {
	st := strings.ToLower(state)
	if engine == "postgres" {
		return strings.Contains(st, " lock:") || strings.Contains(st, " lwlock:") || strings.Contains(st, " io:")
	}
	return strings.HasPrefix(st, "waiting for") || strings.HasPrefix(st, "row lock wait") ||
		strings.Contains(st, "lock") && !strings.Contains(st, "user sleep")
}

// markWaits turns the segment of every session whose statement waits on the server
// into "blocked", with what it waits for, and back when it no longer does.
func (run *qrRun) markWaits(srv *qrServer, rows []qrProcRow) {
	byID := make(map[int64]qrProcRow, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	now := time.Now()
	for _, c := range run.cards {
		if c.server != srv || c.rec == nil {
			continue
		}
		for _, s := range c.sessions {
			s.mu.Lock()
			if s.inFlight != "" && !s.left && s.serverID != 0 {
				// A statement the server no longer lists, for long, after it had time to
				// appear: the server restarted (or killed the session) and the connection
				// to it hangs on the way. End it as a lost connection.
				if _, ok := byID[s.serverID]; ok {
					s.missing = time.Time{}
				} else if now.Sub(s.stmtStart) > 3*time.Second {
					if s.missing.IsZero() {
						s.missing = now
					} else if now.Sub(s.missing) > 5*time.Second && !s.lost && s.cancelRun != nil {
						s.lost = true
						s.cancelRun()
					}
				}
			}
			if s.inFlight != "" && !s.left {
				why := ""
				if r, ok := byID[s.serverID]; ok && qrWaitState(srv.engine, r.State) {
					why = strings.TrimSpace(r.State)
				}
				switch {
				case why != "" && why != s.blocked:
					s.blocked = why
					c.rec.seg(s.idx, "blocked", "waiting: "+why, now)
				case why == "" && s.blocked != "":
					s.blocked = ""
					c.rec.seg(s.idx, "running", "", now)
				}
			}
			s.mu.Unlock()
		}
	}
}
