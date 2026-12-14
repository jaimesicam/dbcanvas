package main

// Benchmark tool — execution engine + live stats. Orchestrates prepare → warmup →
// measure → cleanup, drives the workload with N worker goroutines, and tracks
// per-statement-type + per-transaction latency. See benchmark.go for handlers,
// schema, loader, and workload SQL, and docs/BENCHMARK_PLAN.md for the design.

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"math/rand"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// execer is satisfied by both *sql.DB and *sql.Tx.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// ---- latency accumulator ----

type latAcc struct {
	mu     sync.Mutex
	count  int64
	errs   int64
	sum    float64
	min    float64
	max    float64
	sample []float64
}

func (l *latAcc) rec(d time.Duration) {
	ms := float64(d.Microseconds()) / 1000.0
	l.mu.Lock()
	l.count++
	l.sum += ms
	if l.count == 1 || ms < l.min {
		l.min = ms
	}
	if ms > l.max {
		l.max = ms
	}
	if len(l.sample) < qrLatSample {
		l.sample = append(l.sample, ms)
	} else if j := rand.Int63n(l.count); j < qrLatSample {
		l.sample[j] = ms
	}
	l.mu.Unlock()
}

func (l *latAcc) recErr() {
	l.mu.Lock()
	l.errs++
	l.mu.Unlock()
}

// ---- run state ----

type benchRun struct {
	id  string
	app *App
	cfg benchConfig

	engine          string
	driver          string
	label           string
	dbUser, dbPass  string
	nodeContainerID string
	// dbPort is 0 for a classic node (the engine's default) and the instance's
	// slot port for an All-in-One target, which never uses a default.
	dbPort int
	// k8s is set when the target is a database inside a Kubernetes cluster: its
	// address is a Service's, not a container's, so there is nothing to resolve.
	k8s *k8sDialTarget

	cancel context.CancelFunc

	mu         sync.Mutex
	phase      string // preparing | loading | warmup | running | done | error | stopped
	message    string
	start      time.Time
	measureAt  time.Time
	measureEnd time.Time
	end        time.Time

	rowsLoaded int64 // atomic
	txns       int64 // atomic — measured units
	stmts      map[string]*latAcc
	txnLat     *latAcc

	nCust, nProd, nOrd      int64
	nextOrderID, nextItemID int64 // atomic

	crud   *crudPlan   // CRUD workload only
	sample *crudSample // CRUD workload only — sampled filter-key pool

	// Vector workload only (benchmark_vector.go).
	nVec, nextVecID int64 // nextVecID is atomic
	vecModel        *benchVecModel
	vecSQL          benchVecSQL
	vecIndexUsed    bool
	vecRecall       float64
	vecRecallProbes int

	stackName string       // for the run's label once the stack is gone
	series    []benchPoint // throughput each second of the measured window
}

// benchPoint is one second of a run's measured window: T seconds in, and the rates
// over the second that ended there.
type benchPoint struct {
	T   float64 `json:"t"`
	TPS float64 `json:"tps"`
	QPS float64 `json:"qps"`
}

// benchSeriesMax is how many points a run's series is shown and kept as: a long run's
// seconds are averaged into this many, which is still more than a chart can draw.
const benchSeriesMax = 300

func newBenchRun(a *App, cfg benchConfig, engine, containerID, label, user, pass string) *benchRun {
	driver := "pgx"
	if engine == "mysql" {
		driver = "mysql"
	} else if engine == "mongodb" {
		driver = "mongo" // informational; the Mongo path uses the driver directly, not database/sql
	}
	run := &benchRun{
		id: qrNewID(), app: a, cfg: cfg,
		engine: engine, driver: driver, label: label,
		dbUser: user, dbPass: pass, nodeContainerID: containerID,
		phase: "preparing", stmts: map[string]*latAcc{}, txnLat: &latAcc{},
	}
	for _, t := range benchStmtTypes {
		run.stmts[t] = &latAcc{}
	}
	return run
}

var benchRuns = struct {
	sync.Mutex
	m     map[string]*benchRun
	order []string
}{m: map[string]*benchRun{}}

func benchRegister(run *benchRun) {
	benchRuns.Lock()
	defer benchRuns.Unlock()
	benchRuns.m[run.id] = run
	benchRuns.order = append(benchRuns.order, run.id)
	for len(benchRuns.order) > 200 {
		delete(benchRuns.m, benchRuns.order[0])
		benchRuns.order = benchRuns.order[1:]
	}
}

func benchGet(id string) *benchRun {
	benchRuns.Lock()
	defer benchRuns.Unlock()
	return benchRuns.m[id]
}

// save keeps a finished run, so it is still listed after a reload or a restart. A run
// that never reached its measured window has no figures worth keeping.
func (run *benchRun) save() {
	if run.app == nil || run.app.store == nil {
		return
	}
	d := run.snapshot()
	if d.ElapsedS <= 0 {
		return
	}
	d.Saved = true
	run.mu.Lock()
	end := run.end
	run.mu.Unlock()
	if err := run.app.store.SaveToolRun("bench", d.ID, d.StackID, end, d); err != nil {
		log.Printf("benchmark: keep run %s: %v", d.ID, err)
	}
}

// benchHistory is this session's runs and the saved ones, newest first.
func (a *App) benchHistory() []benchRunDTO {
	var stored []json.RawMessage
	if a != nil && a.store != nil {
		stored, _ = a.store.ToolRuns("bench")
	}
	return mergeRuns(benchHistoryFor(), func(r benchRunDTO) string { return r.ID },
		func(r benchRunDTO) string { return r.Start }, stored)
}

func benchHistoryFor() []benchRunDTO {
	benchRuns.Lock()
	runs := make([]*benchRun, 0, len(benchRuns.order))
	for i := len(benchRuns.order) - 1; i >= 0; i-- {
		if r := benchRuns.m[benchRuns.order[i]]; r != nil {
			runs = append(runs, r)
		}
	}
	benchRuns.Unlock()
	out := make([]benchRunDTO, 0, len(runs))
	for _, r := range runs {
		out = append(out, r.snapshot())
	}
	return out
}

func (run *benchRun) setPhase(phase, msg string) {
	run.mu.Lock()
	run.phase = phase
	run.message = msg
	run.mu.Unlock()
}

func (run *benchRun) fail(msg string) {
	run.mu.Lock()
	run.phase = "error"
	run.message = msg
	run.mu.Unlock()
}

func (run *benchRun) setRanges() {
	sf := int64(run.cfg.Scale)
	if run.cfg.Workload == "vector" {
		run.nVec = benchVecPerSF * sf
		return
	}
	run.nCust = benchCustPerSF * sf
	run.nProd = benchProdPerSF * sf
	run.nOrd = benchOrderPerSF * sf
}

// ---- lifecycle ----

func (run *benchRun) launch(ctx context.Context) {
	run.start = time.Now()
	go run.execute(ctx)
}

// measure runs the measured window: it marks when it starts and ends, and samples the
// throughput each second while drive runs.
func (run *benchRun) measure(drive func()) {
	run.mu.Lock()
	run.phase = "running"
	run.message = ""
	run.measureAt = time.Now()
	run.series = nil
	run.mu.Unlock()
	stop, sampled := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(sampled)
		run.sampleSeries(stop, time.Second)
	}()
	drive()
	close(stop)
	<-sampled
	run.mu.Lock()
	run.measureEnd = time.Now()
	run.mu.Unlock()
}

// queryCount is the statements counted so far across every type.
func (run *benchRun) queryCount() int64 {
	var n int64
	for _, typ := range benchStmtTypes {
		if l := run.stmts[typ]; l != nil {
			l.mu.Lock()
			n += l.count
			l.mu.Unlock()
		}
	}
	return n
}

// sampleSeries appends a point every interval until stop is closed.
func (run *benchRun) sampleSeries(stop <-chan struct{}, every time.Duration) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	start := time.Now()
	prev, prevT, prevQ := start, atomic.LoadInt64(&run.txns), run.queryCount()
	for {
		select {
		case <-stop:
			return
		case now := <-tick.C:
			t, q := atomic.LoadInt64(&run.txns), run.queryCount()
			dt := now.Sub(prev).Seconds()
			if dt <= 0 {
				continue
			}
			p := benchPoint{T: round2(now.Sub(start).Seconds()), TPS: round2(float64(t-prevT) / dt), QPS: round2(float64(q-prevQ) / dt)}
			run.mu.Lock()
			if len(run.series) < 4*3600 {
				run.series = append(run.series, p)
			}
			run.mu.Unlock()
			prev, prevT, prevQ = now, t, q
		}
	}
}

// thinSeries averages a series down to at most max points.
func thinSeries(s []benchPoint, max int) []benchPoint {
	if len(s) <= max {
		return append([]benchPoint(nil), s...)
	}
	out := make([]benchPoint, 0, max)
	for i := 0; i < max; i++ {
		lo, hi := i*len(s)/max, (i+1)*len(s)/max
		var p benchPoint
		for _, x := range s[lo:hi] {
			p.TPS += x.TPS
			p.QPS += x.QPS
		}
		n := float64(hi - lo)
		out = append(out, benchPoint{T: s[hi-1].T, TPS: round2(p.TPS / n), QPS: round2(p.QPS / n)})
	}
	return out
}

func (run *benchRun) execute(ctx context.Context) {
	defer func() {
		run.mu.Lock()
		if run.phase != "error" {
			if ctx.Err() != nil {
				run.phase = "stopped"
			} else {
				run.phase = "done"
			}
		}
		run.end = time.Now()
		run.mu.Unlock()
		run.save()
	}()

	if run.cfg.Workload != "crud" {
		run.setRanges()
	}

	if run.engine == "mongodb" {
		run.executeMongo(ctx)
		return
	}

	if run.cfg.CreateDB {
		run.setPhase("preparing", "creating database")
		if err := run.app.benchCreateDatabase(ctx, run); err != nil {
			run.fail("create database: " + err.Error())
			return
		}
	}

	_, dsn, err := run.app.benchDSN(ctx, run, run.cfg.Database)
	if err != nil {
		run.fail(err.Error())
		return
	}
	if run.cfg.Workload == "vector" {
		dsn = benchVecDSN(dsn, run.cfg.VectorEfSearch)
		run.vecModel = newBenchVecModel(run.cfg.Seed, run.cfg.VectorDims)
		run.vecSQL = buildBenchVecSQL(run.cfg)
	}
	db, err := run.app.openStackDB(run.cfg.StackID, run.nodeContainerID, run.driver, dsn)
	if err != nil {
		run.fail("open: " + err.Error())
		return
	}
	defer db.Close()
	db.SetMaxOpenConns(run.cfg.Threads + 2)
	db.SetMaxIdleConns(run.cfg.Threads + 2)
	pctx, pcancel := context.WithTimeout(ctx, 10*time.Second)
	perr := db.PingContext(pctx)
	pcancel()
	if perr != nil {
		run.fail("connect: " + perr.Error())
		return
	}

	if run.cfg.Workload == "crud" {
		run.setPhase("preparing", "introspecting table")
		plan, perr := run.buildCRUDPlan(ctx)
		if perr != nil {
			run.fail(perr.Error())
			return
		}
		run.crud = plan
		run.sample = &crudSample{}
		run.crudRefreshSample(ctx, db) // initial pool from existing rows
		go run.crudSampler(ctx, db)
	} else if run.cfg.Workload == "vector" {
		if err := run.prepareVector(ctx, db); err != nil {
			run.fail(err.Error())
			return
		}
	} else {
		if err := run.prepare(ctx, db); err != nil {
			run.fail(err.Error())
			return
		}
	}
	if ctx.Err() != nil {
		return
	}

	s := buildBenchSQL(run.engine)

	if run.cfg.WarmupS > 0 {
		run.setPhase("warmup", "")
		run.drive(ctx, db, s, time.Duration(run.cfg.WarmupS)*time.Second, false)
		if ctx.Err() != nil {
			return
		}
	}

	run.measure(func() { run.drive(ctx, db, s, time.Duration(run.cfg.DurationS)*time.Second, true) })
	if run.cfg.Workload == "vector" && ctx.Err() == nil {
		run.measureRecall(ctx, db)
	}

	if !run.cfg.KeepData && run.cfg.Workload != "crud" {
		// Fresh context so a stopped/expired run still cleans up its tables. CRUD never
		// drops the user's own table.
		cctx, ccancel := context.WithTimeout(context.Background(), 60*time.Second)
		run.dropSchema(cctx, db)
		ccancel()
	}
}

// prepare loads the dataset (or reuses it when Keep-data is on and it matches).
func (run *benchRun) prepare(ctx context.Context, db *sql.DB) error {
	if run.cfg.KeepData && run.datasetMatches(ctx, db) {
		run.setPhase("preparing", "reusing existing dataset")
	} else {
		run.setPhase("preparing", "creating schema")
		if err := run.dropSchema(ctx, db); err != nil {
			return err
		}
		if err := run.createSchema(ctx, db); err != nil {
			return err
		}
		run.setPhase("loading", "loading data")
		if err := run.load(ctx, db); err != nil {
			return err
		}
		run.writeMeta(ctx, db)
	}
	return run.initCounters(ctx, db)
}

func (run *benchRun) dropSchema(ctx context.Context, db *sql.DB) error {
	_, drops := benchDDL(run.engine)
	if run.cfg.Workload == "vector" {
		_, drops = benchVecDDL(run.cfg.VectorDims)
	}
	for _, s := range drops {
		if _, err := db.ExecContext(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

func (run *benchRun) createSchema(ctx context.Context, db *sql.DB) error {
	creates, _ := benchDDL(run.engine)
	for _, s := range creates {
		if _, err := db.ExecContext(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

func (run *benchRun) datasetMatches(ctx context.Context, db *sql.DB) bool {
	var sv, sd string
	if db.QueryRowContext(ctx, "SELECT v FROM bench_meta WHERE k='scale'").Scan(&sv) != nil {
		return false
	}
	if db.QueryRowContext(ctx, "SELECT v FROM bench_meta WHERE k='seed'").Scan(&sd) != nil {
		return false
	}
	scale, _ := strconv.Atoi(sv)
	seed, _ := strconv.ParseInt(sd, 10, 64)
	return scale == run.cfg.Scale && seed == run.cfg.Seed
}

func (run *benchRun) writeMeta(ctx context.Context, db *sql.DB) {
	// scale/seed are integers → safe to interpolate (no per-engine placeholders).
	db.ExecContext(ctx, "INSERT INTO bench_meta (k,v) VALUES ('scale','"+strconv.Itoa(run.cfg.Scale)+"'),('seed','"+strconv.FormatInt(run.cfg.Seed, 10)+"')")
}

func (run *benchRun) initCounters(ctx context.Context, db *sql.DB) error {
	var mo, mi sql.NullInt64
	if err := db.QueryRowContext(ctx, "SELECT COALESCE(MAX(order_id),0) FROM bench_order").Scan(&mo); err != nil {
		return err
	}
	if err := db.QueryRowContext(ctx, "SELECT COALESCE(MAX(item_id),0) FROM bench_order_item").Scan(&mi); err != nil {
		return err
	}
	start := mo.Int64
	if run.nOrd > start {
		start = run.nOrd
	}
	atomic.StoreInt64(&run.nextOrderID, start)
	atomic.StoreInt64(&run.nextItemID, mi.Int64)
	return nil
}

// ---- driving the workload ----

func (run *benchRun) drive(ctx context.Context, db *sql.DB, s benchSQL, dur time.Duration, record bool) {
	dctx, cancel := context.WithTimeout(ctx, dur)
	defer cancel()
	var wg sync.WaitGroup
	for t := 0; t < run.cfg.Threads; t++ {
		wg.Add(1)
		go func(seed int64) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(seed))
			for dctx.Err() == nil {
				run.unit(dctx, db, s, rng, record)
			}
		}(run.cfg.Seed + int64(t) + 1)
	}
	wg.Wait()
}

func (run *benchRun) unit(ctx context.Context, db *sql.DB, s benchSQL, rng *rand.Rand, record bool) {
	t0 := time.Now()
	var err error
	switch run.cfg.Workload {
	case "olap":
		err = run.unitOLAP(ctx, db, s, rng, record)
	case "ro":
		err = run.unitRO(ctx, db, s, rng, record)
	case "rw":
		err = run.unitRW(ctx, db, s, rng, record)
	case "crud":
		err = run.unitCRUD(ctx, db, rng, record)
	case "vector":
		err = run.unitVector(ctx, db, rng, record)
	default:
		err = run.unitOLTP(ctx, db, s, rng, record)
	}
	if record && ctx.Err() == nil {
		atomic.AddInt64(&run.txns, 1)
		if err == nil {
			run.txnLat.rec(time.Since(t0))
		}
	}
}

// tq runs a query, drains rows, and records latency/errors for its statement type.
func (run *benchRun) tq(ctx context.Context, e execer, typ string, record bool, query string, args ...any) error {
	t0 := time.Now()
	rows, err := e.QueryContext(ctx, query, args...)
	if err == nil {
		for rows.Next() {
		}
		err = rows.Err()
		rows.Close()
	}
	run.recStmt(ctx, typ, record, t0, err)
	return err
}

func (run *benchRun) te(ctx context.Context, e execer, typ string, record bool, query string, args ...any) error {
	t0 := time.Now()
	_, err := e.ExecContext(ctx, query, args...)
	run.recStmt(ctx, typ, record, t0, err)
	return err
}

// recStmt records one statement's latency (on success) or error (on failure).
// A failure whose context has been cancelled is a window-close/stop teardown, not a
// workload error, so it is dropped — mirroring the ctx.Err() guard in unit().
func (run *benchRun) recStmt(ctx context.Context, typ string, record bool, t0 time.Time, err error) {
	if !record {
		return
	}
	a := run.stmts[typ]
	if a == nil {
		return
	}
	if err != nil {
		if ctx.Err() == nil {
			a.recErr()
		}
		return
	}
	a.rec(time.Since(t0))
}

func benchPickStatus(rng *rand.Rand) string { return benchStatuses[rng.Intn(len(benchStatuses))] }

// insertOrder inserts one new order + its items (unique ids from the shared counters).
func (run *benchRun) insertOrder(ctx context.Context, e execer, s benchSQL, rng *rand.Rand, record bool) error {
	oid := atomic.AddInt64(&run.nextOrderID, 1)
	nItems := rng.Intn(benchMaxItemsOrd) + 1
	total := 0.0
	if err := run.te(ctx, e, "insert", record, s.insOrder, oid, rng.Int63n(run.nCust)+1, time.Now(), "new", 0.0, nItems); err != nil {
		return err
	}
	for i := 0; i < nItems; i++ {
		iid := atomic.AddInt64(&run.nextItemID, 1)
		qty := rng.Intn(5) + 1
		price := float64(rng.Intn(9900)+100) / 100.0
		total += price * float64(qty)
		if err := run.te(ctx, e, "insert", record, s.insItem, iid, oid, rng.Int63n(run.nProd)+1, qty, price, price*float64(qty)); err != nil {
			return err
		}
	}
	return nil
}

func (run *benchRun) unitOLTP(ctx context.Context, db *sql.DB, s benchSQL, rng *rand.Rand, record bool) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ord := rng.Int63n(run.nOrd) + 1
	cust := rng.Int63n(run.nCust) + 1
	prod := rng.Int63n(run.nProd) + 1
	if err := run.tq(ctx, tx, "point_select", record, s.selOrderByID, ord); err != nil {
		return err
	}
	if err := run.tq(ctx, tx, "range_select", record, s.selItemsByOrder, ord); err != nil {
		return err
	}
	if err := run.tq(ctx, tx, "point_select", record, s.selCustByID, cust); err != nil {
		return err
	}
	if err := run.tq(ctx, tx, "point_select", record, s.selProdByID, prod); err != nil {
		return err
	}
	if err := run.tq(ctx, tx, "range_select", record, s.selOrdersByCust, cust); err != nil {
		return err
	}
	if err := run.te(ctx, tx, "update", record, s.updOrderStatus, benchPickStatus(rng), ord); err != nil {
		return err
	}
	if err := run.insertOrder(ctx, tx, s, rng, record); err != nil {
		return err
	}
	if err := run.te(ctx, tx, "delete", record, s.delOrder, rng.Int63n(run.nOrd)+1); err != nil {
		return err
	}
	return tx.Commit()
}

func (run *benchRun) unitRW(ctx context.Context, db *sql.DB, s benchSQL, rng *rand.Rand, record bool) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := run.insertOrder(ctx, tx, s, rng, record); err != nil {
		return err
	}
	if err := run.te(ctx, tx, "update", record, s.updOrderStatus, benchPickStatus(rng), rng.Int63n(run.nOrd)+1); err != nil {
		return err
	}
	if err := run.te(ctx, tx, "update", record, s.updProductPrice, 1.0, rng.Int63n(run.nProd)+1); err != nil {
		return err
	}
	if err := run.te(ctx, tx, "delete", record, s.delOrder, rng.Int63n(run.nOrd)+1); err != nil {
		return err
	}
	if err := run.tq(ctx, tx, "point_select", record, s.selOrderByID, rng.Int63n(run.nOrd)+1); err != nil {
		return err
	}
	if err := run.tq(ctx, tx, "point_select", record, s.selCustByID, rng.Int63n(run.nCust)+1); err != nil {
		return err
	}
	return tx.Commit()
}

func (run *benchRun) unitRO(ctx context.Context, db *sql.DB, s benchSQL, rng *rand.Rand, record bool) error {
	for i := 0; i < 10; i++ {
		var err error
		switch i % 3 {
		case 0:
			err = run.tq(ctx, db, "point_select", record, s.selOrderByID, rng.Int63n(run.nOrd)+1)
		case 1:
			err = run.tq(ctx, db, "point_select", record, s.selCustByID, rng.Int63n(run.nCust)+1)
		default:
			err = run.tq(ctx, db, "point_select", record, s.selProdByID, rng.Int63n(run.nProd)+1)
		}
		if err != nil {
			return err
		}
	}
	if err := run.tq(ctx, db, "range_select", record, s.selOrdersByCust, rng.Int63n(run.nCust)+1); err != nil {
		return err
	}
	return run.tq(ctx, db, "range_select", record, s.selItemsByOrder, rng.Int63n(run.nOrd)+1)
}

func (run *benchRun) unitOLAP(ctx context.Context, db *sql.DB, s benchSQL, rng *rand.Rand, record bool) error {
	switch rng.Intn(5) {
	case 0:
		return run.tq(ctx, db, "olap_q1", record, s.olapQ1)
	case 1:
		return run.tq(ctx, db, "olap_q2", record, s.olapQ2)
	case 2:
		return run.tq(ctx, db, "olap_q3", record, s.olapQ3)
	case 3:
		return run.tq(ctx, db, "olap_q4", record, s.olapQ4)
	default:
		since := time.Now().Add(-time.Duration(rng.Intn(300)+30) * 24 * time.Hour)
		return run.tq(ctx, db, "olap_q5", record, s.olapQ5, since)
	}
}

// ---- snapshot ----

type benchStmtDTO struct {
	Type   string  `json:"type"`
	Count  int64   `json:"count"`
	Errors int64   `json:"errors"`
	AvgMs  float64 `json:"avgMs"`
	P95Ms  float64 `json:"p95Ms"`
	P99Ms  float64 `json:"p99Ms"`
}

type benchRunDTO struct {
	ID         string         `json:"id"`
	Status     string         `json:"status"` // = phase
	Message    string         `json:"message,omitempty"`
	Workload   string         `json:"workload"`
	Engine     string         `json:"engine"`
	Label      string         `json:"label"`
	Database   string         `json:"database"`
	Table      string         `json:"table,omitempty"`
	Scale      int            `json:"scale"`
	Threads    int            `json:"threads"`
	DurationS  int            `json:"durationS"`
	KeepData   bool           `json:"keepData"`
	RowsLoaded int64          `json:"rowsLoaded"`
	RowsTarget int64          `json:"rowsTarget"`
	ElapsedS   float64        `json:"elapsedS"`
	Txns       int64          `json:"txns"`
	Queries    int64          `json:"queries"`
	TPS        float64        `json:"tps"`
	QPS        float64        `json:"qps"`
	TxnP50Ms   float64        `json:"txnP50Ms"`
	TxnP95Ms   float64        `json:"txnP95Ms"`
	TxnP99Ms   float64        `json:"txnP99Ms"`
	Stmts      []benchStmtDTO `json:"stmts"`
	Start      string         `json:"start"`
	End        string         `json:"end,omitempty"`
	StackID    int64          `json:"stackId,omitempty"`
	StackName  string         `json:"stackName,omitempty"`
	NodeID     string         `json:"nodeId,omitempty"`
	Series     []benchPoint   `json:"series,omitempty"`
	// Vector is the Vector workload's settings, whether the index served the searches,
	// and its recall against exact search.
	Vector *benchVectorDTO `json:"vector,omitempty"`
	// Saved is set on a run read back from the database rather than this session's.
	Saved bool `json:"saved,omitempty"`
}

func (l *latAcc) stmtDTO(typ string) benchStmtDTO {
	l.mu.Lock()
	defer l.mu.Unlock()
	d := benchStmtDTO{Type: typ, Count: l.count, Errors: l.errs}
	if l.count > 0 {
		d.AvgMs = round2(l.sum / float64(l.count))
		d.P95Ms = round2(percentile(l.sample, 0.95))
		d.P99Ms = round2(percentile(l.sample, 0.99))
	}
	return d
}

func (run *benchRun) snapshot() benchRunDTO {
	run.mu.Lock()
	defer run.mu.Unlock()
	dto := benchRunDTO{
		ID: run.id, Status: run.phase, Message: run.message,
		Workload: run.cfg.Workload, Engine: run.engine, Label: run.label,
		Database: run.cfg.Database, Table: run.cfg.Table, Scale: run.cfg.Scale, Threads: run.cfg.Threads,
		DurationS: run.cfg.DurationS, KeepData: run.cfg.KeepData,
		RowsLoaded: atomic.LoadInt64(&run.rowsLoaded),
		RowsTarget: run.nCust + run.nProd + run.nOrd*3 + run.nVec,
		Txns:       atomic.LoadInt64(&run.txns),
		Start:      run.start.Format(time.RFC3339),
		StackID:    run.cfg.StackID,
		StackName:  run.stackName,
		NodeID:     run.cfg.NodeID,
		Series:     thinSeries(run.series, benchSeriesMax),
	}
	if !run.end.IsZero() {
		dto.End = run.end.Format(time.RFC3339)
	}
	if run.cfg.Workload == "vector" {
		dto.Vector = &benchVectorDTO{
			Dims: run.cfg.VectorDims, Metric: run.cfg.VectorMetric, K: run.cfg.VectorK,
			EfSearch: run.cfg.VectorEfSearch, WritePct: run.cfg.VectorWritePct,
			IndexUsed: run.vecIndexUsed, Recall: run.vecRecall, RecallQueries: run.vecRecallProbes,
		}
	}
	// Measured window elapsed.
	if !run.measureAt.IsZero() {
		end := run.measureEnd
		if end.IsZero() {
			end = time.Now()
		}
		dto.ElapsedS = round2(end.Sub(run.measureAt).Seconds())
	}
	var queries int64
	for _, typ := range benchStmtTypes {
		s := run.stmts[typ].stmtDTO(typ)
		if s.Count > 0 || s.Errors > 0 {
			dto.Stmts = append(dto.Stmts, s)
			queries += s.Count
		}
	}
	dto.Queries = queries
	if dto.ElapsedS > 0 {
		dto.TPS = round2(float64(dto.Txns) / dto.ElapsedS)
		dto.QPS = round2(float64(queries) / dto.ElapsedS)
	}
	run.txnLat.mu.Lock()
	if run.txnLat.count > 0 {
		dto.TxnP50Ms = round2(percentile(run.txnLat.sample, 0.50))
		dto.TxnP95Ms = round2(percentile(run.txnLat.sample, 0.95))
		dto.TxnP99Ms = round2(percentile(run.txnLat.sample, 0.99))
	}
	run.txnLat.mu.Unlock()
	return dto
}
