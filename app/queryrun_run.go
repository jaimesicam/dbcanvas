package main

// Query Runner — execution engine. Runs one or more queries concurrently, each
// against its own canvas-provisioned DB node (over TCP via a native driver), with
// per-query load parameters (count / threads / time limit) and an optional
// processlist-based "run condition" gate. All queries in a run start together and
// run in parallel; each gate watches only its own target's processlist. See
// docs/QUERY_RUNNER.md.

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"math/rand"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib" // registers the "pgx" database/sql driver
)

// qrMarker tags every statement the runner issues (load + processlist polls) so a
// gate never matches the tool's own activity and deadlocks (self-exclusion).
const qrMarker = "dbcanvas-qr"

const (
	qrMaxQueries = 16
	qrMaxThreads = 64
	qrLatSample  = 5000
)

// ---- request shapes ----

type qrGate struct {
	Enabled   bool   `json:"enabled"`
	Pattern   string `json:"pattern"`
	Condition string `json:"condition"` // "no_match" (fire when nothing matches) | "match" (fire when one matches)
	Check     string `json:"check"`     // "every" (each iteration) | "once" (gate the whole run once)
	PollMs    int    `json:"pollMs"`
}

type qrQuerySpec struct {
	StackID    int64  `json:"stackId"`
	NodeID     string `json:"nodeId"`
	Database   string `json:"database"`
	SQL        string `json:"sql"`
	Count      int64  `json:"count"` // 0 = run until time limit
	Threads    int    `json:"threads"`
	TimeLimitS int    `json:"timeLimitS"`
	Gate       qrGate `json:"gate"`
}

// ---- live run state ----

type qrQuery struct {
	spec      qrQuerySpec
	label     string
	stackName string
	engine    string
	driver    string
	dsn       string
	token     string // per-query marker; the gate ignores only THIS query's own statements
	re        *regexp.Regexp

	// Resolution inputs — the stack-network join + node-IP dial happen at run start
	// (off the request path), so the first run after the app boots doesn't disrupt its
	// own HTTP response when the app attaches to a stack network for the first time.
	stackID         int64
	nodeContainerID string
	// k8s is set when the target is a database inside a Kubernetes cluster, whose
	// address is already known and has no container of ours behind it.
	k8s      *k8sDialTarget
	dbUser   string
	dbPass   string
	database string
	dbPort   int // 0 = the engine default; non-zero for an All-in-One instance

	executed  int64 // atomic
	errs      int64 // atomic
	gateWaits int64 // atomic
	gateOpen  atomic.Bool

	mu        sync.Mutex
	status    string // pending|running|done|error|stopped
	lastError string
	latCount  int64
	latSum    float64
	latMin    float64
	latMax    float64
	lat       []float64 // reservoir sample for p95
}

type qrRun struct {
	id     string
	app    *App
	start  time.Time
	end    time.Time
	cancel context.CancelFunc

	mu      sync.Mutex
	status  string // running|done|stopped
	queries []*qrQuery
}

var qrRuns = struct {
	sync.Mutex
	m     map[string]*qrRun
	order []string // insertion order, for pruning + history
}{m: map[string]*qrRun{}}

func qrRegister(run *qrRun) {
	qrRuns.Lock()
	defer qrRuns.Unlock()
	qrRuns.m[run.id] = run
	qrRuns.order = append(qrRuns.order, run.id)
	// Bound memory: keep the most recent 200 runs.
	for len(qrRuns.order) > 200 {
		old := qrRuns.order[0]
		qrRuns.order = qrRuns.order[1:]
		delete(qrRuns.m, old)
	}
}

func qrGet(id string) *qrRun {
	qrRuns.Lock()
	defer qrRuns.Unlock()
	return qrRuns.m[id]
}

// ---- execution ----

// launch starts every query in parallel and returns immediately; a watcher
// goroutine marks the run done when all queries finish.
func (run *qrRun) launch(ctx context.Context) {
	run.start = time.Now()
	var wg sync.WaitGroup
	for _, q := range run.queries {
		wg.Add(1)
		go func(q *qrQuery) {
			defer wg.Done()
			run.runQuery(ctx, q)
		}(q)
	}
	go func() {
		wg.Wait()
		run.mu.Lock()
		if run.status == "running" {
			run.status = "done"
		}
		run.end = time.Now()
		run.mu.Unlock()
		run.save()
	}()
}

// save keeps a finished run, so it is still listed after a reload or a restart.
func (run *qrRun) save() {
	if run.app == nil || run.app.store == nil {
		return
	}
	d := run.snapshot()
	d.Saved = true
	var stackID int64
	if len(d.Queries) > 0 {
		stackID = d.Queries[0].StackID
	}
	run.mu.Lock()
	end := run.end
	run.mu.Unlock()
	if err := run.app.store.SaveToolRun("queryrun", d.ID, stackID, end, d); err != nil {
		log.Printf("query runner: keep run %s: %v", d.ID, err)
	}
}

// dialNodeDSN resolves the node's address on its own engine and builds a native driver
// DSN dialing it directly — Docker's embedded DNS doesn't know the Intranet's *.<domain>
// names. A containerized app self-joins the stack bridge first (joinStackForDial); on the
// host (hybrid mode) it dials a Docker node's bridge IP or a VM node's host-only IP
// unaided. Shared by the Query Runner and Benchmark.
// An empty database means the engine default (MySQL: none; Postgres: "postgres").
func (a *App) dialNodeDSN(ctx context.Context, stackID int64, containerID, engine, user, pass, database string) (string, string, error) {
	// Port 0 → the engine's default, i.e. every classic node.
	return a.dialNodeDSNPort(ctx, stackID, containerID, engine, user, pass, database, 0)
}

// dialNodeDSNPort is dialNodeDSN with an explicit port. An All-in-One instance
// never listens on its product's default, so its port must be carried here
// rather than inferred from the engine.
func (a *App) dialNodeDSNPort(ctx context.Context, stackID int64, containerID, engine, user, pass, database string, port int) (string, string, error) {
	netName := networkName(stackID)
	eng := a.dialEngine(stackID, containerID)
	if err := a.joinStackForDial(ctx, eng, netName); err != nil {
		return "", "", fmt.Errorf("join stack network: %v", err)
	}
	ip, err := eng.ContainerIP(ctx, containerID, netName)
	if err != nil || ip == "" {
		return "", "", fmt.Errorf("could not resolve node address on the stack network")
	}
	if engine == "mysql" {
		p := port
		if p == 0 {
			p = 3306
		}
		return "mysql", qrMySQLDSN(user, pass, fmt.Sprintf("%s:%d", ip, p), database), nil
	}
	if port == 0 {
		port = 5432
	}
	db := database
	if db == "" {
		db = "postgres"
	}
	dsn := (&url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(user, pass),
		Host:     fmt.Sprintf("%s:%d", ip, port),
		Path:     "/" + db,
		RawQuery: "sslmode=prefer&connect_timeout=10",
	}).String()
	return "pgx", dsn, nil
}

// dialAddrDSN builds a driver DSN for a target whose address is already known — a
// Kubernetes Service, where there is no container of DBCanvas's to inspect because the
// database is a pod behind a LoadBalancer or a NodePort.
//
// The stack network still has to be joined: a MetalLB address is carved out of the
// stack's own subnet and a NodePort is on a k3s node container, so both are reachable
// from the app only once it is attached — which is the same disruptive step every
// other dial defers to run time for the same reason.
func (a *App) dialAddrDSN(ctx context.Context, stackID int64, engine, user, pass, database, addr string, port int, sslmode string) (string, string, error) {
	if err := a.joinStackForDial(ctx, a.docker, networkName(stackID)); err != nil {
		return "", "", fmt.Errorf("join stack network: %v", err)
	}
	hostPort := fmt.Sprintf("%s:%d", addr, port)
	if engine == "mysql" {
		return "mysql", qrMySQLDSN(user, pass, hostPort, database), nil
	}
	db := database
	if db == "" {
		db = "postgres"
	}
	if sslmode == "" {
		// A PostgreSQL operator terminates TLS on every Service and refuses a
		// plaintext client outright, so `prefer` would fail where `require` works.
		sslmode = "prefer"
	}
	dsn := (&url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(user, pass),
		Host:     hostPort,
		Path:     "/" + db,
		RawQuery: "sslmode=" + sslmode + "&connect_timeout=10",
	}).String()
	return "pgx", dsn, nil
}

// dial resolves the query's connection at run start (off the HTTP handler).
func (run *qrRun) dial(ctx context.Context, q *qrQuery) error {
	if q.k8s != nil {
		db := q.database
		if db == "" {
			db = q.k8s.Database
		}
		driver, dsn, err := run.app.dialAddrDSN(ctx, q.stackID, q.engine, q.k8s.User, q.k8s.Pass, db, q.k8s.Addr, q.k8s.Port, q.k8s.TLS)
		if err != nil {
			return err
		}
		q.driver, q.dsn = driver, dsn
		return nil
	}
	driver, dsn, err := run.app.dialNodeDSNPort(ctx, q.stackID, q.nodeContainerID, q.engine, q.dbUser, q.dbPass, q.database, q.dbPort)
	if err != nil {
		return err
	}
	q.driver, q.dsn = driver, dsn
	return nil
}

func (run *qrRun) runQuery(ctx context.Context, q *qrQuery) {
	q.setStatus("running")
	// Join the stack's Docker network and resolve the node's IP now (off the request
	// path). Docker's embedded DNS doesn't know the Intranet's *.<domain> names, so we
	// dial the container IP directly.
	if err := run.dial(ctx, q); err != nil {
		q.fail(err.Error())
		return
	}
	db, err := run.app.openStackDB(q.stackID, q.nodeContainerID, q.driver, q.dsn)
	if err != nil {
		q.fail(fmt.Sprintf("open: %v", err))
		return
	}
	defer db.Close()
	db.SetMaxOpenConns(q.spec.Threads)
	db.SetMaxIdleConns(q.spec.Threads)
	db.SetConnMaxLifetime(0)

	// Per-query deadline; also honors the run-wide cancel (Stop).
	dur := time.Duration(q.spec.TimeLimitS) * time.Second
	qctx, cancel := context.WithTimeout(ctx, dur)
	defer cancel()

	pctx, pcancel := context.WithTimeout(qctx, 10*time.Second)
	perr := db.PingContext(pctx)
	pcancel()
	if perr != nil {
		q.fail(fmt.Sprintf("connect: %v", perr))
		return
	}

	// Processlist gate.
	if q.spec.Gate.Enabled && q.re != nil {
		poll := time.Duration(q.spec.Gate.PollMs) * time.Millisecond
		if poll < 100*time.Millisecond {
			poll = 100 * time.Millisecond
		}
		go q.pollGate(qctx, db, poll)
		if q.spec.Gate.Check == "once" {
			// Wait until the gate opens once, then run the whole loop ungated.
			if !q.waitGate(qctx) {
				q.finish(ctx)
				return
			}
		}
	}

	stmt := "/* " + q.token + " */ " + q.spec.SQL

	bounded := q.spec.Count > 0 // constant: is there a count budget at all?
	remaining := q.spec.Count   // shared atomic budget across threads (only touched atomically)
	gateEvery := q.spec.Gate.Enabled && q.re != nil && q.spec.Gate.Check == "every"

	var wg sync.WaitGroup
	for t := 0; t < q.spec.Threads; t++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				if qctx.Err() != nil {
					return
				}
				if bounded && atomic.AddInt64(&remaining, -1) < 0 {
					return
				}
				if gateEvery && !q.waitGate(qctx) {
					return
				}
				t0 := time.Now()
				_, err := db.ExecContext(qctx, stmt)
				if qctx.Err() != nil && err != nil {
					// Deadline/cancel mid-flight — don't count as a query error.
					return
				}
				atomic.AddInt64(&q.executed, 1)
				if err != nil {
					atomic.AddInt64(&q.errs, 1)
					q.setLastError(err.Error())
				} else {
					q.recordLat(time.Since(t0))
				}
			}
		}()
	}
	wg.Wait()
	q.finish(ctx)
}

// waitGate blocks until the gate is open or the context ends. Returns false if the
// context ended first. Counts one "gate wait" each time it actually has to block.
func (q *qrQuery) waitGate(ctx context.Context) bool {
	if q.gateOpen.Load() {
		return true
	}
	atomic.AddInt64(&q.gateWaits, 1)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-tick.C:
			if q.gateOpen.Load() {
				return true
			}
		}
	}
}

// pollGate periodically reads the target's processlist and updates gateOpen.
func (q *qrQuery) pollGate(ctx context.Context, db *sql.DB, poll time.Duration) {
	tick := time.NewTicker(poll)
	defer tick.Stop()
	q.gateOpen.Store(q.evalGate(ctx, db))
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			q.gateOpen.Store(q.evalGate(ctx, db))
		}
	}
}

// evalGate returns whether the gate is currently open per its condition.
func (q *qrQuery) evalGate(ctx context.Context, db *sql.DB) bool {
	var sqlText string
	if q.engine == "mysql" {
		sqlText = "/* " + q.token + " */ SELECT INFO FROM information_schema.PROCESSLIST WHERE INFO IS NOT NULL"
	} else {
		sqlText = "/* " + q.token + " */ SELECT query FROM pg_stat_activity WHERE state='active' AND query IS NOT NULL"
	}
	rows, err := db.QueryContext(ctx, sqlText)
	if err != nil {
		return false // can't read the processlist → treat gate as closed
	}
	defer rows.Close()
	matched := false
	for rows.Next() {
		var info string
		if rows.Scan(&info) != nil {
			continue
		}
		if strings.Contains(info, q.token) {
			continue // self-exclusion: ignore only THIS query's own statements (its load + polls)
		}
		if q.re.MatchString(info) {
			matched = true
			break
		}
	}
	if q.spec.Gate.Condition == "match" {
		return matched
	}
	return !matched // "no_match": open when nothing matches
}

// ---- stat helpers ----

func (q *qrQuery) setStatus(s string) {
	q.mu.Lock()
	q.status = s
	q.mu.Unlock()
}

func (q *qrQuery) fail(msg string) {
	q.mu.Lock()
	q.status = "error"
	q.lastError = msg
	q.mu.Unlock()
}

func (q *qrQuery) setLastError(msg string) {
	q.mu.Lock()
	q.lastError = msg
	q.mu.Unlock()
}

// finish sets the terminal status: "stopped" if the run was canceled, else "done".
func (q *qrQuery) finish(ctx context.Context) {
	q.mu.Lock()
	if q.status != "error" {
		if ctx.Err() != nil {
			q.status = "stopped"
		} else {
			q.status = "done"
		}
	}
	q.mu.Unlock()
}

func (q *qrQuery) recordLat(d time.Duration) {
	ms := float64(d.Microseconds()) / 1000.0
	q.mu.Lock()
	q.latCount++
	q.latSum += ms
	if q.latCount == 1 || ms < q.latMin {
		q.latMin = ms
	}
	if ms > q.latMax {
		q.latMax = ms
	}
	if len(q.lat) < qrLatSample {
		q.lat = append(q.lat, ms)
	} else if j := rand.Int63n(q.latCount); j < qrLatSample {
		q.lat[j] = ms
	}
	q.mu.Unlock()
}

// ---- JSON snapshots ----

type qrQueryDTO struct {
	Index     int     `json:"index"`
	Label     string  `json:"label"`
	Engine    string  `json:"engine"`
	Status    string  `json:"status"`
	Executed  int64   `json:"executed"`
	Errors    int64   `json:"errors"`
	LastError string  `json:"lastError,omitempty"`
	Gated     bool    `json:"gated"`
	GateOpen  bool    `json:"gateOpen"`
	GateWaits int64   `json:"gateWaits"`
	LatMinMs  float64 `json:"latMinMs"`
	LatAvgMs  float64 `json:"latAvgMs"`
	LatMaxMs  float64 `json:"latMaxMs"`
	LatP95Ms  float64 `json:"latP95Ms"`
	StackID   int64   `json:"stackId,omitempty"`
	StackName string  `json:"stackName,omitempty"`
	NodeID    string  `json:"nodeId,omitempty"`
	Database  string  `json:"database,omitempty"`
	SQL       string  `json:"sql,omitempty"`
}

type qrRunDTO struct {
	ID      string       `json:"id"`
	Status  string       `json:"status"`
	Start   string       `json:"start"`
	End     string       `json:"end,omitempty"`
	Queries []qrQueryDTO `json:"queries"`
	// Saved is set on a run read back from the database rather than this session's.
	Saved bool `json:"saved,omitempty"`
}

func (q *qrQuery) snapshot(i int) qrQueryDTO {
	q.mu.Lock()
	defer q.mu.Unlock()
	d := qrQueryDTO{
		Index: i, Label: q.label, Engine: q.engine, Status: q.status,
		Executed: atomic.LoadInt64(&q.executed), Errors: atomic.LoadInt64(&q.errs),
		LastError: q.lastError, Gated: q.spec.Gate.Enabled,
		GateOpen: q.gateOpen.Load(), GateWaits: atomic.LoadInt64(&q.gateWaits),
		StackID: q.spec.StackID, StackName: q.stackName, NodeID: q.spec.NodeID,
		Database: q.spec.Database, SQL: q.spec.SQL,
	}
	if q.latCount > 0 {
		d.LatMinMs = round2(q.latMin)
		d.LatMaxMs = round2(q.latMax)
		d.LatAvgMs = round2(q.latSum / float64(q.latCount))
		d.LatP95Ms = round2(percentile(q.lat, 0.95))
	}
	return d
}

func (run *qrRun) snapshot() qrRunDTO {
	run.mu.Lock()
	defer run.mu.Unlock()
	dto := qrRunDTO{ID: run.id, Status: run.status, Start: run.start.Format(time.RFC3339)}
	if !run.end.IsZero() {
		dto.End = run.end.Format(time.RFC3339)
	}
	for i, q := range run.queries {
		dto.Queries = append(dto.Queries, q.snapshot(i))
	}
	return dto
}

func percentile(sample []float64, p float64) float64 {
	if len(sample) == 0 {
		return 0
	}
	s := append([]float64(nil), sample...)
	sort.Float64s(s)
	idx := int(p * float64(len(s)-1))
	return s[idx]
}

func round2(f float64) float64 { return float64(int64(f*100+0.5)) / 100 }

// qrMySQLDSN builds a go-sql-driver DSN (Config handles credential escaping).
func qrMySQLDSN(user, pass, addr, db string) string {
	c := mysql.NewConfig()
	c.User = user
	c.Passwd = pass
	c.Net = "tcp"
	c.Addr = addr
	c.DBName = db
	c.Timeout = 10 * time.Second
	c.Params = map[string]string{"parseTime": "true"}
	c.AllowNativePasswords = true
	return c.FormatDSN()
}
