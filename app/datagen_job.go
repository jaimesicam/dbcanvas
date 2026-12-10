package main

import (
	"context"
	crand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	mrand "math/rand"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ------------------------------------------------------------- config + job registry

type dgColConfig struct {
	Name      string         `json:"name"`
	Generator string         `json:"generator"`
	Skip      bool           `json:"skip"`
	Options   map[string]any `json:"options"`
	// MongoDB only: the client sends an authoritative field schema (so it can add fields or
	// build one on an empty collection). UDT is the BSON type; nested shapes recurse.
	UDT    string        `json:"udt,omitempty"`
	Fields []dgColConfig `json:"fields,omitempty"`
	Elem   *dgColConfig  `json:"elem,omitempty"`
}

type dgGenConfig struct {
	Database     string        `json:"database"`
	Schema       string        `json:"schema"`
	Table        string        `json:"table"`
	Rows         int64         `json:"rows"`
	Batch        int           `json:"batch"`
	Threads      int           `json:"threads"`
	Seed         int64         `json:"seed"`
	StopOnError  bool          `json:"stopOnError"`
	FKSampleSize int           `json:"fkSampleSize"`
	Columns      []dgColConfig `json:"columns"`
	// SkipTest leaves out the one-row test insert that runs before a job writes anything.
	SkipTest bool `json:"skipTest,omitempty"`
	// AsOf is the "now" dates are generated relative to. Empty: now, or with a seed the start
	// of today (UTC), so a seeded run gives the same values all day.
	AsOf string `json:"asOf,omitempty"`

	// Run modes (F8). RateLimit caps the rows per second (0: as fast as it goes). Mode
	// "trickle" inserts at that rate until stopped; "size" inserts until the table takes
	// TargetBytes on disk. Truncate empties the table first, and only when TruncateConfirm
	// repeats the table's name.
	RateLimit       int64  `json:"rateLimit,omitempty"`
	Mode            string `json:"mode,omitempty"`
	TargetBytes     int64  `json:"targetBytes,omitempty"`
	Truncate        bool   `json:"truncate,omitempty"`
	TruncateConfirm string `json:"truncateConfirm,omitempty"`
	// Churn (datagen_churn.go): after the rows go in (or alone, with rows 0), update and then
	// delete these percentages of the table's rows.
	ChurnUpdatePct float64 `json:"churnUpdatePct,omitempty"`
	ChurnDeletePct float64 `json:"churnDeletePct,omitempty"`
	// Bulk (datagen_bulk.go): "auto" (default: COPY or LOAD DATA from 50,000 rows), "on" or "off".
	Bulk string `json:"bulk,omitempty"`
	// Output (datagen_file.go): "sql", "csv" or "ndjson" writes the rows to a file to download
	// instead of the table; "" (default) inserts them.
	Output string `json:"output,omitempty"`
}

// churns is a run with updates or deletes after the load.
func (cfg dgGenConfig) churns() bool { return cfg.ChurnUpdatePct > 0 || cfg.ChurnDeletePct > 0 }

// openEnded is a run whose length is not a row count.
func (cfg dgGenConfig) openEnded() bool { return cfg.Mode == "trickle" || cfg.Mode == "size" }

// asOf is the job's "now".
func (cfg dgGenConfig) asOf() (time.Time, error) {
	now := time.Now().UTC()
	if strings.TrimSpace(cfg.AsOf) != "" {
		t, ok := parseWhen(cfg.AsOf, now)
		if !ok {
			return time.Time{}, inputErr("asOf %q is not a date (2026-12-31) or a time", cfg.AsOf)
		}
		return t, nil
	}
	if cfg.Seed != 0 {
		return now.Truncate(24 * time.Hour), nil
	}
	return now, nil
}

// rowCount is a table's exact row count (0 when it cannot be read).
func (a *App) rowCount(ctx context.Context, c dbConn, db string, meta dgTableMeta) int64 {
	ref := qIdent(c.Engine, meta.Schema) + "." + qIdent(c.Engine, meta.Table)
	var v []int64
	q := "SELECT json_build_array(count(*)) FROM " + ref
	if c.Engine == "mysql" {
		q = "SELECT JSON_ARRAY(COUNT(*)) FROM " + ref
	}
	if a.queryJSON(ctx, c, db, q, &v) != nil || len(v) != 1 {
		return 0
	}
	return v[0]
}

// Limits on a job's settings. A value outside them is refused with 400, never replaced.
const (
	dgMaxRows     = 1_000_000_000
	dgMaxBatch    = 20_000
	dgMaxThreads  = 16
	dgMaxFKSample = 100_000
	// dgMaxFKDistParents caps the parent keys read for "rows per parent" (every parent).
	dgMaxFKDistParents = 1_000_000
	dgMaxStmtBytes     = 4 << 20 // one INSERT statement, whatever the batch size
	dgJobsKeptLive     = 200
	dgJobKeepFor       = 24 * time.Hour
	dgMaxRate          = 10_000_000
	// dgMaxUniqueFKSample caps the parent keys read for a unique foreign key (one per row).
	dgMaxUniqueFKSample = 5_000_000
	// dgMaxFreeCombos bounds freeCombos: the combinations it lists, and the rows it reads.
	dgMaxFreeCombos = 4_000_000
)

// freeCombos keeps a unique key made of foreign keys off the combinations the table already
// holds (a second payslip run for the same people and month): it reads the table's
// combinations and lists the free ones of the sampled parents for the rows to take. Above
// dgMaxFreeCombos combinations a collision is unlikely enough to leave to the test insert.
func (a *App) freeCombos(ctx context.Context, c dbConn, db string, p *dgPlan, rows int64) error {
	for gid, cols := range p.permCols {
		usable := len(cols) >= 2
		for _, n := range cols {
			usable = usable && n != ""
		}
		if !usable {
			continue
		}
		sizes := p.permSizes[gid]
		total := int64(1)
		for _, sz := range sizes {
			total *= int64(max(sz, 1))
		}
		if total > dgMaxFreeCombos {
			continue
		}
		cons := make([]string, len(cols))
		for cn, pr := range p.permGroups {
			if pr.group == gid && pr.pos < len(cons) {
				cons[pr.pos] = cn
			}
		}
		index := make([]map[string]int, len(cols))
		for pos, cn := range cons {
			index[pos] = map[string]int{}
			for i, t := range p.fk[cn] {
				if len(t) > 0 {
					index[pos][t[0]] = i
				}
			}
		}
		var quoted, plain []string
		for _, n := range cols {
			q := qIdent(c.Engine, n)
			plain = append(plain, q)
			if c.Engine == "mysql" {
				quoted = append(quoted, "QUOTE("+q+")")
			} else {
				quoted = append(quoted, "quote_nullable("+q+")")
			}
		}
		ref := qIdent(c.Engine, p.meta.Schema) + "." + qIdent(c.Engine, p.meta.Table)
		q := fmt.Sprintf(`SELECT COALESCE(json_agg(json_build_array(%s)),'[]') FROM (SELECT %s FROM %s LIMIT %d) s`,
			strings.Join(quoted, ","), strings.Join(plain, ","), ref, dgMaxFreeCombos)
		if c.Engine == "mysql" {
			q = fmt.Sprintf(`SELECT COALESCE(JSON_ARRAYAGG(JSON_ARRAY(%s)),JSON_ARRAY()) FROM (SELECT %s FROM %s LIMIT %d) s`,
				strings.Join(quoted, ","), strings.Join(plain, ","), ref, dgMaxFreeCombos)
		}
		var existing [][]string
		if err := a.queryJSON(ctx, c, db, q, &existing); err != nil {
			return fmt.Errorf("reading the combinations of (%s) already in the table: %v", strings.Join(cols, ", "), err)
		}
		used := map[int64]bool{}
		for _, e := range existing {
			combo, mult, hit := int64(0), int64(1), len(e) == len(cols)
			for pos := 0; hit && pos < len(cols); pos++ {
				i, ok := index[pos][e[pos]]
				hit = ok
				combo += int64(i) * mult
				mult *= int64(max(sizes[pos], 1))
			}
			if hit {
				used[combo] = true
			}
		}
		if len(used) == 0 {
			continue
		}
		free := make([]int64, 0, total-int64(len(used)))
		for k := int64(0); k < total; k++ {
			if !used[k] {
				free = append(free, k)
			}
		}
		if int64(len(free)) < rows && rows != dgMaxRows {
			return inputErr("the unique key (%s) has %s combinations of the sampled parent rows that the table does not hold yet, fewer than %s rows: raise FK sample or lower the row count",
				strings.Join(cols, ", "), fmtInt(int64(len(free))), fmtInt(rows))
		}
		if p.permFree == nil {
			p.permFree = map[int][]int64{}
		}
		p.permFree[gid] = free
	}
	return nil
}

// existingValues is a column's distinct values as text (at most dgMaxFreeCombos of them).
func (a *App) existingValues(ctx context.Context, c dbConn, db string, meta dgTableMeta, col string) ([]string, error) {
	ref := qIdent(c.Engine, meta.Schema) + "." + qIdent(c.Engine, meta.Table)
	q := qIdent(c.Engine, col)
	sql := fmt.Sprintf(`SELECT COALESCE(json_agg(v),'[]') FROM (SELECT DISTINCT %s::text AS v FROM %s WHERE %s IS NOT NULL LIMIT %d) s`, q, ref, q, dgMaxFreeCombos)
	if c.Engine == "mysql" {
		sql = fmt.Sprintf(`SELECT COALESCE(JSON_ARRAYAGG(v),JSON_ARRAY()) FROM (SELECT DISTINCT CAST(%s AS CHAR) AS v FROM %s WHERE %s IS NOT NULL LIMIT %d) s`, q, ref, q, dgMaxFreeCombos)
	}
	var vals []string
	if err := a.queryJSON(ctx, c, db, sql, &vals); err != nil {
		return nil, fmt.Errorf("reading the values of %s already in the table: %v", col, err)
	}
	return vals, nil
}

// uniqueFK is a single-column foreign key that is unique on its own (or the primary key).
func uniqueFK(g colGen) bool {
	return g.gen == genFK && g.col.FK != nil && !g.col.FK.Self && len(g.col.FK.Columns) == 1 && g.col.IsUnique
}

// dgErrCount is one distinct error message and how many rows it cost.
type dgErrCount struct {
	Message string `json:"message"`
	Column  string `json:"column,omitempty"`
	Rows    int64  `json:"rows"`
}

// dgJobTable is one table's progress in a job that fills several (a scenario).
type dgJobTable struct {
	Name     string `json:"name"`
	Status   string `json:"status"` // queued | running | done | skipped | error
	Total    int64  `json:"total"`
	Inserted int64  `json:"inserted"`
	Errors   int64  `json:"errors"`
}

// dgCheckResult is one scenario check after a load.
type dgCheckResult struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Rows   int64  `json:"rows"`
	Error  string `json:"error,omitempty"`
}

type dgJob struct {
	mu        sync.Mutex
	ID        string
	Kind      string // table | scenario
	StackID   int64
	StackName string
	NodeID    string
	NodeLabel string
	Engine    string
	Database  string
	Schema    string
	Table     string // the table, or the scenario's name
	Total     int64
	Inserted  int64 // atomic
	Errors    int64 // atomic
	Updated   int64 // atomic: churn
	Deleted   int64 // atomic: churn
	Status    string
	Message   string
	Phase     string
	Warnings  []string
	errs      []dgErrCount
	Start     time.Time
	End       time.Time
	Seed      int64
	Config    json.RawMessage
	Tables    []*dgJobTable
	Checks    []dgCheckResult
	cancel    context.CancelFunc
	stopped   bool // a stop (cancel or stop-on-error) was requested; later context errors are not errors
	// Mode is the run mode (dgGenConfig.Mode): a trickle that is stopped has done its job.
	Mode        string
	TargetBytes int64
	Bytes       int64 // atomic: the table's size, in "size" mode
	RowCap      int64 // atomic: in "size" mode, the rows the target is estimated to take (0: none yet)
	// In "size" mode the workers stop at calib rows until the watcher has measured them
	// and opened the gate (datagen_modes.go).
	calib    int64
	sizeGate chan struct{}
	gateOnce sync.Once
}

// startSizeGate holds the workers at n rows until openGate; call it before they start.
func (j *dgJob) startSizeGate(n int64) {
	j.calib = n
	j.sizeGate = make(chan struct{})
}

func (j *dgJob) openGate() {
	if j.sizeGate != nil {
		j.gateOnce.Do(func() { close(j.sizeGate) })
	}
}

// note sets the message of a job that is still running (a run mode's outcome).
func (j *dgJob) note(msg string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.Status == "running" {
		j.Message = msg
	}
}

func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

// takeCapped shortens a batch to a size job's row cap; 0 when the cap is reached.
func (j *dgJob) takeCapped(next, n int64) int64 {
	if j.calib > 0 {
		if next < j.calib {
			return min64(n, j.calib-next)
		}
		<-j.sizeGate // the watcher opens it once it has measured the first rows
	}
	if rc := atomic.LoadInt64(&j.RowCap); rc > 0 {
		if next >= rc {
			return 0
		}
		if next+n > rc {
			return rc - next
		}
	}
	return n
}

// finishEarly ends a job that has done what it was asked (a size reached): the work stops,
// and the job settles on its counts like one that ran out of rows.
func (j *dgJob) finishEarly(msg string) {
	j.mu.Lock()
	j.stopped = true
	if j.Status == "running" {
		j.Message = msg
	}
	j.mu.Unlock()
	if j.cancel != nil {
		j.cancel()
	}
}

// dgJobSnap is a job as the API and the history show it.
type dgJobSnap struct {
	ID          string          `json:"id"`
	Kind        string          `json:"kind"`
	StackID     int64           `json:"stackId"`
	StackName   string          `json:"stackName"`
	NodeID      string          `json:"nodeId"`
	NodeLabel   string          `json:"nodeLabel"`
	Engine      string          `json:"engine"`
	Database    string          `json:"database"`
	Schema      string          `json:"schema"`
	Table       string          `json:"table"`
	Status      string          `json:"status"` // running | done | partial | error | canceled | interrupted
	Total       int64           `json:"total"`
	Inserted    int64           `json:"inserted"`
	Updated     int64           `json:"updated,omitempty"`
	Deleted     int64           `json:"deleted,omitempty"`
	Errors      int64           `json:"errors"`
	ErrorList   []dgErrCount    `json:"errorList,omitempty"`
	Message     string          `json:"message"`
	Phase       string          `json:"phase,omitempty"`
	Warnings    []string        `json:"warnings,omitempty"`
	RowsPerSec  float64         `json:"rowsPerSec"`
	ElapsedSec  float64         `json:"elapsedSec"`
	EtaSec      float64         `json:"etaSec"`
	Seed        int64           `json:"seed"`
	Start       string          `json:"start"`
	End         string          `json:"end,omitempty"`
	Config      json.RawMessage `json:"config,omitempty"`
	Tables      []dgJobTable    `json:"tables,omitempty"`
	Checks      []dgCheckResult `json:"checks,omitempty"`
	Mode        string          `json:"mode,omitempty"`
	TargetBytes int64           `json:"targetBytes,omitempty"`
	Bytes       int64           `json:"bytes,omitempty"`
}

var dgJobs = struct {
	sync.Mutex
	m map[string]*dgJob
}{m: map[string]*dgJob{}}

func newJobID() string {
	b := make([]byte, 8)
	crand.Read(b)
	return hex.EncodeToString(b)
}

// addErr records a failed batch: rows lost and the message. The first five distinct
// messages are kept with a count each.
func (j *dgJob) addErr(rows int64, msg, col string) {
	atomic.AddInt64(&j.Errors, rows)
	msg = truncErr(msg)
	j.mu.Lock()
	defer j.mu.Unlock()
	for i := range j.errs {
		if j.errs[i].Message == msg {
			j.errs[i].Rows += rows
			return
		}
	}
	if len(j.errs) < 5 {
		j.errs = append(j.errs, dgErrCount{Message: msg, Column: col, Rows: rows})
	}
	if j.Message == "" {
		j.Message = msg
	}
}

// fail ends a running job with an error. The first failure wins; later ones (another
// worker's context-canceled, say) do not overwrite it.
func (j *dgJob) fail(msg string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.Status == "running" {
		j.Status = "error"
		j.Message = truncErr(msg)
	}
	j.stopped = true
	if j.cancel != nil {
		j.cancel()
	}
}

func (j *dgJob) setPhase(p string) {
	j.mu.Lock()
	j.Phase = p
	j.mu.Unlock()
}

func (j *dgJob) warn(w string) {
	j.mu.Lock()
	j.Warnings = append(j.Warnings, w)
	j.mu.Unlock()
}

func (j *dgJob) isStopped() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.stopped
}

// settle decides a finished job's status from its counts: done only with no errors,
// partial when some rows went in and some failed, error when nothing went in.
func (j *dgJob) settle() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.End = time.Now()
	if j.Status != "running" {
		return
	}
	ins, errs := atomic.LoadInt64(&j.Inserted), atomic.LoadInt64(&j.Errors)
	switch {
	case errs == 0:
		j.Status = "done"
	case ins > 0:
		j.Status = "partial"
	default:
		j.Status = "error"
	}
	for _, c := range j.Checks {
		if !c.Passed && j.Status == "done" {
			j.Status = "partial"
			j.Message = "loaded, but a check failed: " + c.Name
		}
	}
}

func (j *dgJob) snapshot() dgJobSnap {
	j.mu.Lock()
	defer j.mu.Unlock()
	inserted := atomic.LoadInt64(&j.Inserted)
	end := j.End
	if end.IsZero() {
		end = time.Now()
	}
	elapsed := end.Sub(j.Start).Seconds()
	rps := 0.0
	if elapsed > 0 {
		rps = float64(inserted) / elapsed
	}
	remain := 0.0
	if rps > 0 && j.Total > inserted && j.Status == "running" {
		remain = float64(j.Total-inserted) / rps
	}
	s := dgJobSnap{ID: j.ID, Kind: j.Kind, StackID: j.StackID, StackName: j.StackName, NodeID: j.NodeID, NodeLabel: j.NodeLabel,
		Engine: j.Engine, Database: j.Database, Schema: j.Schema, Table: j.Table, Status: j.Status, Total: j.Total,
		Inserted: inserted, Updated: atomic.LoadInt64(&j.Updated), Deleted: atomic.LoadInt64(&j.Deleted), Errors: atomic.LoadInt64(&j.Errors), ErrorList: append([]dgErrCount(nil), j.errs...),
		Message: j.Message, Phase: j.Phase, Warnings: append([]string(nil), j.Warnings...),
		RowsPerSec: rps, ElapsedSec: elapsed, EtaSec: remain, Seed: j.Seed,
		Start: j.Start.UTC().Format(time.RFC3339), Config: j.Config, Checks: append([]dgCheckResult(nil), j.Checks...),
		Mode: j.Mode, TargetBytes: j.TargetBytes, Bytes: atomic.LoadInt64(&j.Bytes)}
	if !j.End.IsZero() {
		s.End = j.End.UTC().Format(time.RFC3339)
	}
	for _, t := range j.Tables {
		tc := *t
		tc.Inserted = atomic.LoadInt64(&t.Inserted)
		tc.Errors = atomic.LoadInt64(&t.Errors)
		s.Tables = append(s.Tables, tc)
	}
	return s
}

// registerJob adds a job to the registry and drops finished jobs past their keep time.
func registerJob(j *dgJob) {
	dgJobs.Lock()
	defer dgJobs.Unlock()
	dgJobs.m[j.ID] = j
	pruneJobsLocked()
}

func pruneJobsLocked() {
	var done []*dgJob
	for id, j := range dgJobs.m {
		j.mu.Lock()
		st, end := j.Status, j.End
		j.mu.Unlock()
		if st == "running" {
			continue
		}
		if !end.IsZero() && time.Since(end) > dgJobKeepFor {
			delete(dgJobs.m, id)
			continue
		}
		done = append(done, j)
	}
	if len(done) > dgJobsKeptLive {
		sort.Slice(done, func(a, b int) bool { return done[a].End.Before(done[b].End) })
		for _, j := range done[:len(done)-dgJobsKeptLive] {
			delete(dgJobs.m, j.ID)
		}
	}
}

// finishJob settles the job, stores it in the history and sends the notification.
func (a *App) finishJob(j *dgJob) {
	j.settle()
	s := j.snapshot()
	if a.store != nil {
		a.store.SaveToolRun("datagen", j.ID, j.StackID, j.End, s)
	}
	what := "rows"
	if j.Engine == "mongodb" {
		what = "documents"
	}
	label := j.Table
	if j.Kind == "table" && j.Engine != "mongodb" {
		label = j.Schema + "." + j.Table
	}
	if j.Kind == "set" {
		label = j.Database + " (" + j.Table + ")"
	}
	switch s.Status {
	case "done":
		a.notifyStack(j.StackID, "datagen.done", "success", "Data generation completed",
			fmt.Sprintf("Inserted %s %s into %s.", fmtInt(s.Inserted), what, label), j.NodeID)
	case "partial":
		a.notifyStack(j.StackID, "datagen.partial", "warning", "Data generation finished with errors",
			fmt.Sprintf("%s: %s %s inserted, %s failed. %s", label, fmtInt(s.Inserted), what, fmtInt(s.Errors), s.Message), j.NodeID)
	case "error":
		a.notifyStack(j.StackID, "datagen.error", "error", "Data generation failed",
			fmt.Sprintf("%s: %s", label, s.Message), j.NodeID)
	case "canceled":
		a.notifyStack(j.StackID, "datagen.canceled", "warning", "Data generation canceled",
			fmt.Sprintf("%s — inserted %s %s before cancel.", label, fmtInt(s.Inserted), what), j.NodeID)
	}
}

// ------------------------------------------------------------- plan: validation and set-up

// dgPlan is a table job ready to run: the generators in insert order, the sampled foreign
// keys and everything that makes values unique.
type dgPlan struct {
	meta       dgTableMeta
	gens       []colGen
	exprs      []colExpr          // expr and copy columns, in the order they are computed
	fkDist     map[string]*fkDist // how each foreign key spreads over its parents (absent: evenly)
	fk         map[string][][]string
	permGroups map[string]permRef
	permSizes  map[int][]int
	permCols   map[int][]string // per group: the child column of each member ("" if composite)
	permFree   map[int][]int64  // per group: the combinations the table does not hold yet
	nonce      string
	seed       int64
	now        time.Time
	warnings   []string
	selfTrees  []colGen // nullable self-references filled after the insert
}

// dgInputError is a request the caller has to fix (answered with 400).
type dgInputError struct{ msg string }

func (e dgInputError) Error() string { return e.msg }

func inputErr(format string, a ...any) error { return dgInputError{fmt.Sprintf(format, a...)} }

// validateJobConfig checks the job-wide numbers.
func validateJobConfig(cfg *dgGenConfig, generate bool) error {
	if cfg.RateLimit < 0 || cfg.RateLimit > dgMaxRate {
		return inputErr("rateLimit must be between 0 (no limit) and %s rows per second", fmtInt(dgMaxRate))
	}
	switch cfg.Mode {
	case "":
	case "trickle":
		if cfg.RateLimit == 0 {
			return inputErr("trickle inserts at a rate until stopped: set rateLimit (rows per second)")
		}
		cfg.Rows = dgMaxRows
	case "size":
		if cfg.TargetBytes < 1<<20 || cfg.TargetBytes > 16<<40 {
			return inputErr("targetBytes must be between 1 MiB and 16 TiB")
		}
		cfg.Rows = dgMaxRows
	default:
		return inputErr("mode is trickle, size, or left out for a row count")
	}
	if cfg.Truncate && cfg.TruncateConfirm != cfg.Table {
		return inputErr("emptying %s first needs truncateConfirm set to its name", cfg.Table)
	}
	if _, ok := dgOutputs[cfg.Output]; cfg.Output != "" && !ok {
		return inputErr("output is sql, csv or ndjson, or left out to insert the rows")
	}
	if cfg.Output != "" && (cfg.Mode != "" || cfg.Truncate || cfg.ChurnUpdatePct > 0 || cfg.ChurnDeletePct > 0) {
		return inputErr("writing to a file goes with a row count only: no size target, trickle, emptying or churn")
	}
	if cfg.Bulk != "" && cfg.Bulk != "auto" && cfg.Bulk != "on" && cfg.Bulk != "off" {
		return inputErr("bulk is auto, on or off")
	}
	if cfg.ChurnUpdatePct < 0 || cfg.ChurnUpdatePct > 100 || cfg.ChurnDeletePct < 0 || cfg.ChurnDeletePct > 100 {
		return inputErr("churnUpdatePct and churnDeletePct are percentages, 0 to 100")
	}
	if cfg.churns() && cfg.Mode == "trickle" {
		return inputErr("a trickle never ends, so nothing would come after it: churn goes with a row count or a target size")
	}
	if generate && !(cfg.Rows == 0 && cfg.churns() && cfg.Mode == "") {
		if cfg.Rows < 1 || cfg.Rows > dgMaxRows {
			return inputErr("rows must be between 1 and %s", fmtInt(dgMaxRows))
		}
	}
	if cfg.Batch == 0 {
		cfg.Batch = 1000
	}
	if cfg.Batch < 1 || cfg.Batch > dgMaxBatch {
		return inputErr("batch must be between 1 and %s", fmtInt(dgMaxBatch))
	}
	if cfg.Threads == 0 {
		cfg.Threads = 4
	}
	if cfg.Threads < 1 || cfg.Threads > dgMaxThreads {
		return inputErr("threads must be between 1 and %d", dgMaxThreads)
	}
	if cfg.FKSampleSize == 0 {
		cfg.FKSampleSize = 500
	}
	if cfg.FKSampleSize < 1 || cfg.FKSampleSize > dgMaxFKSample {
		return inputErr("fkSampleSize must be between 1 and %s", fmtInt(dgMaxFKSample))
	}
	return nil
}

// numOpt reads a numeric option that must be finite; ok=false when it is absent.
func numOpt(opts map[string]any, k string) (float64, bool, error) {
	v, ok := opts[k]
	if !ok || v == nil {
		return 0, false, nil
	}
	var f float64
	switch x := v.(type) {
	case float64:
		f = x
	case string:
		if strings.TrimSpace(x) == "" {
			return 0, false, nil
		}
		var err error
		if f, err = strconv.ParseFloat(strings.TrimSpace(x), 64); err != nil {
			return 0, false, fmt.Errorf("%s must be a number", k)
		}
	default:
		return 0, false, fmt.Errorf("%s must be a number", k)
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false, fmt.Errorf("%s must be a finite number", k)
	}
	return f, true, nil
}

// validateColGen refuses a generator or option that would fail every row or crash the job.
func validateColGen(g colGen) error {
	col := g.col
	name := col.Name
	if !knownSQLGens[g.gen] {
		return inputErr("column %s: unknown generator %q", name, g.gen)
	}
	if g.gen == genNull && !col.Nullable {
		return inputErr("column %s is NOT NULL: it cannot be set to NULL", name)
	}
	if !hasStr(col.Generators, g.gen) && g.gen != genAuto && g.gen != genSkip {
		return inputErr("column %s: generator %s does not fit its type %s", name, genLabelOf(g.gen), col.DataType)
	}
	if g.gen == genDefault && !hasDBDefault(col) {
		return inputErr("column %s is NOT NULL and has no default: leaving it to the database fails every row", name)
	}
	ranges := map[string][2]float64{
		"nullPct": {0, 100}, "devices": {1, 1_000_000}, "dim": {1, 16_000}, "len": {0, 1 << 20},
		"minLen": {0, 100}, "maxLen": {0, 100}, "truePct": {0, 100}, "maxDays": {0, 36_500},
		"minAge": {0, 150}, "maxAge": {0, 150}, "step": {1, 1e12},
		"per": {1, 1_000_000}, "perMin": {0, 1_000_000}, "perMax": {1, 1_000_000},
		"rootPct": {0, 100}, "depth": {2, 1000}, "fanOut": {1, 1_000_000},
	}
	vals := map[string]float64{}
	for k, rg := range ranges {
		f, ok, err := numOpt(g.opts, k)
		if err != nil {
			return inputErr("column %s: %v", name, err)
		}
		if !ok {
			continue
		}
		if f < rg[0] || f > rg[1] {
			return inputErr("column %s: %s must be between %v and %v", name, k, rg[0], rg[1])
		}
		vals[k] = f
	}
	for _, k := range []string{"min", "max", "start", "mean", "stddev", "median"} {
		f, ok, err := numOpt(g.opts, k)
		if err != nil {
			return inputErr("column %s: %v", name, err)
		}
		if ok {
			vals[k] = f
		}
	}
	lo, hasLo := vals["min"]
	hi, hasHi := vals["max"]
	if hasLo && hasHi && lo > hi {
		return inputErr("column %s: min (%v) is larger than max (%v)", name, lo, hi)
	}
	if a, b := vals["minLen"], vals["maxLen"]; b > 0 && a > b {
		return inputErr("column %s: minLen is larger than maxLen", name)
	}
	if a, b := vals["minAge"], vals["maxAge"]; b > 0 && a > b {
		return inputErr("column %s: minAge is larger than maxAge", name)
	}
	switch colKind(col) {
	case kInt:
		tlo, thi := intRange(col)
		if (hasLo && lo < tlo) || (hasHi && hi > thi) {
			return inputErr("column %s (%s) holds %v to %v", name, col.DataType, tlo, thi)
		}
	case kFloat:
		if m := decCap(col); hasHi && hi > m {
			return inputErr("column %s (%s) holds at most %v", name, col.DataType, m)
		}
	}
	if g.gen == genConstant {
		v := g.optS("value", "")
		switch colKind(col) {
		case kInt, kYear:
			if _, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err != nil {
				return inputErr("column %s: the constant %q is not an integer", name, v)
			}
		case kFloat:
			if _, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err != nil {
				return inputErr("column %s: the constant %q is not a number", name, v)
			}
		case kBool:
			if _, err := strconv.ParseBool(strings.TrimSpace(v)); err != nil {
				return inputErr("column %s: the constant %q is not true or false", name, v)
			}
		}
		if col.CharLen > 0 && colKind(col) == kText && len([]rune(v)) > col.CharLen {
			return inputErr("column %s: the constant is longer than %d characters", name, col.CharLen)
		}
	}
	if g.gen == genPattern {
		p := g.optS("pattern", "")
		if p == "" && col.Check != nil {
			p = col.Check.Pattern
		}
		if p != "" {
			if _, err := parsePattern(p); err != nil {
				return inputErr("column %s: %v", name, err)
			}
		}
	}
	if g.gen == genAfter {
		if s := g.optS("col", ""); s == "" {
			return inputErr("column %s: After needs the column it comes after (option col)", name)
		}
	}
	return nil
}

// genLabelOf is a generator's id, for messages (the page shows its own labels).
func genLabelOf(id string) string { return strconv.Quote(id) }

// prepareGens turns the request's column configs into validated generators in insert order,
// leaving out the columns the database fills. auto is resolved here, against the table.
func prepareGens(meta dgTableMeta, cfg dgGenConfig) ([]colGen, error) {
	byName := map[string]dgColConfig{}
	for _, c := range cfg.Columns {
		byName[c.Name] = c
	}
	var out []colGen
	var errs []string
	for _, col := range meta.Columns {
		cc, ok := byName[col.Name]
		gen := col.Generator
		if ok && cc.Generator != "" {
			gen = cc.Generator
		}
		if gen == genAuto {
			gen = inferGenerator(col, meta)
		}
		if (ok && cc.Skip) || gen == genSkip {
			if !hasDBDefault(col) {
				errs = append(errs, fmt.Sprintf("column %s is NOT NULL with no default, so it cannot be skipped", col.Name))
			}
			continue
		}
		if gen == genDefault {
			if !hasDBDefault(col) {
				errs = append(errs, fmt.Sprintf("column %s is NOT NULL and has no default: leaving it to the database fails every row", col.Name))
			}
			continue
		}
		// Never insert into a generated column.
		if col.IsGenerated {
			continue
		}
		opts := map[string]any{}
		if ok && cc.Options != nil {
			opts = cc.Options
		}
		g := colGen{col: col, gen: gen, opts: opts}
		if gen == genAfter && g.optS("col", "") == "" {
			if src := createdColumn(meta, col.Name); src != "" {
				opts["col"] = src
			}
		}
		if gen == genArrayOf {
			ec := elemColumn(col)
			eg := colGen{col: ec, gen: inferGenerator(ec, meta), opts: map[string]any{}}
			if colKind(ec) == kUnsupported || colKind(ec) == kArray {
				errs = append(errs, fmt.Sprintf("column %s: arrays of %s are not generated", col.Name, ec.DataType))
				continue
			}
			g.elem = &eg
		}
		if err := validateColGen(g); err != nil {
			errs = append(errs, err.Error())
			continue
		}
		out = append(out, g)
	}
	if len(errs) > 0 {
		return nil, dgInputError{strings.Join(errs, "; ")}
	}
	// A column generated after another comes after it in the INSERT, so the row's earlier
	// value is known.
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].gen != genAfter && out[j].gen == genAfter
	})
	return out, nil
}

// resolveColGens is prepareGens without the errors, for the Benchmark's CRUD workload, which
// only uses the inferred generators.
func resolveColGens(meta dgTableMeta, cfg dgGenConfig) []colGen {
	gens, err := prepareGens(meta, cfg)
	if err == nil {
		return gens
	}
	// Fall back to the columns that validate on their own.
	var out []colGen
	for _, col := range meta.Columns {
		if col.IsGenerated || col.IsIdentity || strings.Contains(col.Default, "nextval(") || col.Generator == genDefault {
			continue
		}
		g := colGen{col: col, gen: col.Generator, opts: map[string]any{}}
		if validateColGen(g) == nil {
			out = append(out, g)
		}
	}
	return out
}

// jobNonce is the uniqueness nonce: from the seed when there is one, so a seeded run makes
// the same unique values, else from the job id.
func jobNonce(seed int64, id string) string {
	src := id
	if seed != 0 {
		src = "seed" + strconv.FormatInt(seed, 10)
	}
	h := sha256.Sum256([]byte(src))
	n := new(strings.Builder)
	for _, b := range h[:4] {
		n.WriteByte("abcdefghijklmnopqrstuvwxyz0123456789"[int(b)%36])
	}
	return n.String()
}

// preparePlan builds everything a preview, a test insert or a job needs from the request.
func (a *App) preparePlan(ctx context.Context, c dbConn, cfg dgGenConfig, rows int64, jobID string) (*dgPlan, error) {
	meta, err := a.tableMeta(ctx, c, cfg.Database, cfg.Schema, cfg.Table)
	if err != nil {
		return nil, inputErr("%v", err)
	}
	if c.Engine == "postgres" && cfg.Schema == "" {
		cfg.Schema = meta.Schema
	}
	gens, err := prepareGens(meta, cfg)
	if err != nil {
		return nil, err
	}
	if len(gens) == 0 {
		return nil, inputErr("no insertable columns selected")
	}
	now, err := cfg.asOf()
	if err != nil {
		return nil, err
	}
	p := &dgPlan{meta: meta, gens: gens, seed: cfg.Seed, now: now}
	if p.exprs, err = planColExprs(gens); err != nil {
		return nil, inputErr("%v", err)
	}
	var count int64 = -1
	if cfg.Seed != 0 {
		// The same seed into the same starting table gives the same rows. Into a table that
		// already holds rows (Run again, say), the seed is mixed with the row count, so the
		// unique values and key tuples do not repeat the earlier run's.
		count = a.rowCount(ctx, c, cfg.Database, meta)
		if count > 0 {
			p.seed = mixSeed(cfg.Seed, count)
		}
	}
	if p.seed == 0 {
		p.seed = time.Now().UnixNano()
	}
	if cfg.Seed != 0 {
		p.nonce = jobNonce(p.seed, jobID)
	} else {
		p.nonce = jobNonce(0, jobID)
	}
	// Foreign keys: sampled whole, one tuple per constraint, in an order fixed by the seed.
	p.fk, err = a.sampleFKs(ctx, c, cfg.Database, meta, gens, cfg.FKSampleSize, p.seed, rows)
	if err != nil {
		return nil, err
	}
	for _, g := range gens {
		if g.gen == genFK && g.col.FK != nil && len(p.fk[g.col.FK.Constraint]) == 0 {
			fk := g.col.FK
			msg := fmt.Sprintf("%s references %s.%s, which has no rows", strings.Join(fk.Columns, ", "), fk.Schema, fk.Table)
			if uniqueFK(g) {
				msg = fmt.Sprintf("%s is unique, and every row of %s.%s is already referenced", strings.Join(fk.Columns, ", "), fk.Schema, fk.Table)
			}
			if !g.col.Nullable {
				if fk.Self {
					return nil, inputErr("%s; a NOT NULL reference to its own table can only point at existing rows, so add some first", msg)
				}
				return nil, inputErr("%s: fill %s first", msg, fk.Table)
			}
			p.warnings = append(p.warnings, msg+": it is set to NULL")
		}
	}
	// How each foreign key spreads over its parents (F5).
	for _, g := range gens {
		if g.gen != genFK || g.col.FK == nil {
			continue
		}
		k, err := fkDistKind(g)
		if err != nil {
			return nil, inputErr("%v", err)
		}
		if k == "" {
			continue
		}
		switch {
		case uniqueFK(g):
			return nil, inputErr("%s is unique: each parent takes one row, so it has no distribution to choose", g.col.Name)
		case len(g.col.FK.Columns) > 1:
			return nil, inputErr("%s is part of a key of several columns, which takes its parents evenly", g.col.Name)
		case k != "zipf" && rows >= dgMaxRows:
			return nil, inputErr("%s: rows per parent needs a row count, not a size or a trickle", g.col.Name)
		}
		d, err := newFKDist(g, len(p.fk[g.col.FK.Constraint]), rows, p.seed)
		if err != nil {
			return nil, inputErr("%v", err)
		}
		if d != nil {
			if p.fkDist == nil {
				p.fkDist = map[string]*fkDist{}
			}
			p.fkDist[g.col.FK.Constraint] = d
		}
	}

	// Composite unique keys (this may make a member sequential, so it comes first).
	if err := p.planUniqueGroups(rows); err != nil {
		return nil, err
	}
	if err := a.freeCombos(ctx, c, cfg.Database, p, rows); err != nil {
		return nil, err
	}
	// Sequential integers start after what is already there.
	for i := range p.gens {
		g := &p.gens[i]
		if g.gen == genSeqInt && !g.hasOpt("start") {
			g.seqStart = a.maxKey(ctx, c, cfg.Database, meta, g.col.Name) + 1
		}
		if g.gen == genSelfTree {
			p.selfTrees = append(p.selfTrees, *g)
		}
	}
	// Unique text columns must have room for the token. One too short for the job prefix
	// gets the row number alone, counted on from the rows already in the table; one too
	// short even for that cannot hold that many distinct values.
	width := len(strconv.FormatInt(maxI(rows-1, 0), 36))
	tok := len(p.nonce) + width
	for i := range p.gens {
		g := &p.gens[i]
		g.tokWidth = width
		if !g.needsToken() || g.col.CharLen <= 0 || g.col.CharLen >= tok {
			continue
		}
		if g.col.CharLen <= 4 {
			// Few enough values to list: each row takes one the table does not hold yet.
			vals, err := a.existingValues(ctx, c, cfg.Database, meta, g.col.Name)
			if err != nil {
				return nil, err
			}
			free := freeTokens(g.col.CharLen, vals)
			if int64(len(free)) < rows && rows != dgMaxRows {
				return nil, inputErr("column %s (%s) is unique and only %s of its values are free: lower the row count to at most that",
					g.col.Name, g.col.DataType, fmtInt(int64(len(free))))
			}
			g.shortTok, g.tokFree = true, free
			continue
		}
		if count < 0 {
			count = a.rowCount(ctx, c, cfg.Database, meta)
		}
		if need := len(strconv.FormatInt(maxI(rows-1+count, 0), 36)); need > g.col.CharLen {
			return nil, inputErr("column %s (%s) is unique but too short for %s more distinct values", g.col.Name, g.col.DataType, fmtInt(rows))
		}
		g.shortTok, g.tokOffset = true, count
		g.tokWidth = len(strconv.FormatInt(maxI(rows-1+count, 0), 36))
		p.warnings = append(p.warnings, fmt.Sprintf("%s is too short for the per-run prefix: its unique values are numbered on from the table's %s rows, so they may collide with values not made by the generator", g.col.Name, fmtInt(count)))
	}
	// A unique column limited to a list (ENUM, CHECK … IN): each row a value not used yet.
	for i := range p.gens {
		g := &p.gens[i]
		allowed := allowedValues(g.col)
		if !g.col.IsUnique || len(allowed) == 0 || g.gen == genFK || g.gen == genNull || g.gen == genConstant {
			continue
		}
		vals, err := a.existingValues(ctx, c, cfg.Database, meta, g.col.Name)
		if err != nil {
			return nil, err
		}
		free := freeValues(allowed, vals, c.Engine == "mysql")
		if int64(len(free)) < rows && rows != dgMaxRows {
			return nil, dgFullError{fmt.Sprintf("%s is unique and allows %d values, %d of them used already: at most %d more rows",
				g.col.Name, len(allowed), len(allowed)-len(free), len(free))}
		}
		g.valFree = free
	}
	// A computed column is tried on one row, so a mistake (a time times a number) is said
	// before the job starts, not left as NULLs.
	if len(p.exprs) > 0 {
		gc := p.newCtx(c.Engine, 0)
		gc.beginRow(0)
		out := make([]string, len(p.gens))
		for j, g := range p.gens {
			out[j] = g.value(gc)
		}
		if err := evalColExprs(gc, p.gens, p.exprs, out); err != nil && !strings.Contains(err.Error(), "division by zero") {
			return nil, inputErr("%v", err)
		}
	}
	return p, nil
}

// dgFullError is a table that cannot take the rows asked for: a unique column whose allowed
// values are (nearly) all used. Answered with 400 like any input error; a set job skips the
// table and goes on.
type dgFullError struct{ msg string }

func (e dgFullError) Error() string { return e.msg }
func (e dgFullError) Unwrap() error { return dgInputError{e.msg} }

// planUniqueGroups makes each multi-column unique key's combinations distinct: a sequential
// member when it has an integer one, distinct parent combinations when its members are
// foreign keys, else the uniqueness token on a text member.
func (p *dgPlan) planUniqueGroups(rows int64) error {
	idx := map[string]int{}
	for i, g := range p.gens {
		idx[g.col.Name] = i
	}
	p.permGroups = map[string]permRef{}
	p.permSizes = map[int][]int{}
	p.permCols = map[int][]string{}
	gid := 0
	// A unique foreign key: each sampled parent (none referenced yet) once.
	for _, g := range p.gens {
		if !uniqueFK(g) {
			continue
		}
		cn := g.col.FK.Constraint
		if _, done := p.permGroups[cn]; done || len(p.fk[cn]) == 0 {
			continue
		}
		free := int64(len(p.fk[cn]))
		if free < rows {
			if rows == dgMaxRows {
				p.warnings = append(p.warnings, fmt.Sprintf("%s is unique: %s rows of %s are free, so the run stops being able to insert after that many",
					g.col.Name, fmtInt(free), g.col.FK.Table))
			} else {
				return inputErr("%s is unique, and only %s rows of %s.%s are not referenced yet: lower the row count to at most that, or add rows to %s first",
					g.col.Name, fmtInt(free), g.col.FK.Schema, g.col.FK.Table, g.col.FK.Table)
			}
		}
		p.permGroups[cn] = permRef{group: gid, pos: 0}
		p.permSizes[gid] = []int{int(free)}
		gid++
	}
	for _, grp := range p.meta.UniqueGroups {
		var members []int
		managed := false
		for _, n := range grp {
			i, ok := idx[n]
			if !ok {
				managed = true // a column the database fills (a serial in the key) keeps it unique
				break
			}
			members = append(members, i)
		}
		if managed || len(members) == 0 {
			continue
		}
		// Already unique through a sequential, a unique-by-construction or a tokenized member?
		done := false
		for _, i := range members {
			g := p.gens[i]
			if g.gen == genSeqInt || g.gen == genUuid || g.gen == genUUID7 || g.gen == genULID || g.needsToken() {
				done = true
			}
		}
		if done {
			continue
		}
		// An integer member chosen by inference becomes sequential.
		for _, i := range members {
			g := &p.gens[i]
			if g.gen != genFK && colKind(g.col) == kInt && g.gen == g.col.Generator {
				g.gen = genSeqInt
				done = true
				break
			}
		}
		if done {
			continue
		}
		// Foreign-key members: distinct combinations of sampled parents.
		var cons []string
		seen := map[string]bool{}
		allFK := true
		for _, i := range members {
			g := p.gens[i]
			if g.gen != genFK || g.col.FK == nil {
				allFK = false
				break
			}
			if !seen[g.col.FK.Constraint] {
				seen[g.col.FK.Constraint] = true
				cons = append(cons, g.col.FK.Constraint)
			}
		}
		if allFK {
			total := int64(1)
			var sizes []int
			for pos, cn := range cons {
				n := len(p.fk[cn])
				sizes = append(sizes, n)
				total *= int64(max(n, 1))
				p.permGroups[cn] = permRef{group: gid, pos: pos}
			}
			p.permSizes[gid] = sizes
			var gcols []string
			for _, cn := range cons {
				name := ""
				for _, i := range members {
					if g := p.gens[i]; g.col.FK.Constraint == cn && len(g.col.FK.Columns) == 1 {
						name = g.col.Name
					}
				}
				gcols = append(gcols, name)
			}
			p.permCols[gid] = gcols
			gid++
			if total < rows && rows == dgMaxRows {
				p.warnings = append(p.warnings, fmt.Sprintf("the unique key (%s) has %s combinations of the sampled parent rows: past that many rows, inserts fail on the key",
					strings.Join(grp, ", "), fmtInt(total)))
			} else if total < rows {
				return inputErr("the unique key (%s) has only %s combinations of the sampled parent rows, fewer than %s rows: raise FK sample or lower the row count",
					strings.Join(grp, ", "), fmtInt(total), fmtInt(rows))
			}
			continue
		}
		// A text member carries the token.
		for _, i := range members {
			g := &p.gens[i]
			if colKind(g.col) == kText && uniqueCapable(g.gen) {
				g.forceUnique = true
				done = true
				break
			}
		}
		if !done {
			p.warnings = append(p.warnings, fmt.Sprintf("the unique key (%s) may get duplicate combinations: nothing in it can be made unique", strings.Join(grp, ", ")))
		}
	}
	return nil
}

// newCtx is a generation context for the rows starting at row; its random source depends
// only on the seed and that row, so a batch makes the same values whichever worker takes it.
func (p *dgPlan) newCtx(engine string, row int64) *genCtx {
	return &genCtx{rng: newRand(mixSeed(p.seed, row)), fk: p.fk, uniq: p.nonce, engine: engine, now: p.now,
		tsStart: p.now.Add(-720 * time.Hour), tsStep: time.Minute, permGroups: p.permGroups, permSizes: p.permSizes, permFree: p.permFree,
		fkDist: p.fkDist}
}

// rowLits generates one row's literals.
func (p *dgPlan) rowLits(gc *genCtx, row int64) []string {
	gc.beginRow(row)
	out := make([]string, len(p.gens))
	for j, g := range p.gens {
		out[j] = g.value(gc)
	}
	evalColExprs(gc, p.gens, p.exprs, out) // a value that cannot be computed is NULL
	return out
}

// sampleFKs reads each foreign key's referenced rows, whole tuples for a composite key, as
// ready-to-inject literals. The order is a hash of the values and the seed: random-looking,
// but the same for the same seed and data.
//
// A unique foreign key (a fine per loan, a profile per user) takes parent rows the child
// table does not reference yet, enough of them for every row of the job, and planUniqueGroups
// hands each out once.
func (a *App) sampleFKs(ctx context.Context, c dbConn, db string, child dgTableMeta, gens []colGen, n int, seed int64, rows int64) (map[string][][]string, error) {
	if n <= 0 {
		n = 500
	}
	out := map[string][][]string{}
	for _, g := range gens {
		if (g.gen != genFK && g.gen != genSelfTree) || g.col.FK == nil {
			continue
		}
		fk := g.col.FK
		if _, done := out[fk.Constraint]; done {
			continue
		}
		if g.gen == genSelfTree {
			out[fk.Constraint] = nil
			continue
		}
		var cols, quoted, notNull []string
		for _, rc := range fk.RefColumns {
			q := qIdent(c.Engine, rc)
			cols = append(cols, q)
			notNull = append(notNull, q+" IS NOT NULL")
			if c.Engine == "mysql" {
				quoted = append(quoted, "QUOTE("+q+")")
			} else {
				quoted = append(quoted, "quote_nullable("+q+")")
			}
		}
		from := qIdent(c.Engine, fk.Schema) + "." + qIdent(c.Engine, fk.Table)
		salt := sqlLitFor(c.Engine, strconv.FormatInt(seed, 10))
		limit := fkDistParents(g, n, rows, dgMaxFKDistParents)
		if uniqueFK(g) {
			limit = int(min64(max64(int64(n), rows), dgMaxUniqueFKSample))
			notNull = append(notNull, fmt.Sprintf("NOT EXISTS (SELECT 1 FROM %s x WHERE x.%s = %s.%s)",
				qIdent(c.Engine, child.Schema)+"."+qIdent(c.Engine, child.Table), qIdent(c.Engine, fk.Columns[0]), from, qIdent(c.Engine, fk.RefColumns[0])))
		}
		// MySQL 9 removed MD5() and SHA1(); SHA2 exists on every version from 5.5 on.
		var q string
		if c.Engine == "mysql" {
			q = fmt.Sprintf(`SELECT COALESCE(JSON_ARRAYAGG(JSON_ARRAY(%s)),JSON_ARRAY()) FROM (SELECT %s FROM %s WHERE %s ORDER BY SHA2(CONCAT_WS(',',%s,%s),256) LIMIT %d) s`,
				strings.Join(quoted, ","), strings.Join(cols, ","), from, strings.Join(notNull, " AND "), strings.Join(cols, ","), salt, limit)
		} else {
			q = fmt.Sprintf(`SELECT COALESCE(json_agg(json_build_array(%s)),'[]') FROM (SELECT %s FROM %s WHERE %s ORDER BY md5(concat_ws(',',%s,%s)) LIMIT %d) s`,
				strings.Join(quoted, ","), strings.Join(cols, ","), from, strings.Join(notNull, " AND "), strings.Join(cols, ","), salt, limit)
		}
		var vals [][]string
		if err := a.queryJSON(ctx, c, db, q, &vals); err != nil {
			return nil, fmt.Errorf("sampling %s.%s for %s: %v", fk.Schema, fk.Table, strings.Join(fk.Columns, ", "), err)
		}
		out[fk.Constraint] = vals
	}
	return out, nil
}

// qIdent quotes an identifier: backticks for MySQL, double-quotes for PostgreSQL.
func qIdent(engine, s string) string {
	if engine == "mysql" {
		return "`" + strings.ReplaceAll(s, "`", "``") + "`"
	}
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// writeDGErr answers a plan error: 400 for the caller's input, 500 otherwise.
func writeDGErr(w http.ResponseWriter, err error) {
	var ie dgInputError
	if errors.As(err, &ie) {
		writeErr(w, http.StatusBadRequest, ie.msg)
		return
	}
	writeErr(w, http.StatusInternalServerError, err.Error())
}

// ------------------------------------------------------------- preview and test insert

func (a *App) handleDataGenPreview(w http.ResponseWriter, r *http.Request) {
	c, ok := a.loadDGNode(w, r)
	if !ok {
		return
	}
	var cfg dgGenConfig
	if err := decode(r, &cfg); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := validateJobConfig(&cfg, false); err != nil {
		writeDGErr(w, err)
		return
	}
	if c.Engine == "mongodb" {
		a.handleMongoPreview(w, r, c, cfg)
		return
	}
	n := 10
	if q, err := strconv.Atoi(r.URL.Query().Get("rows")); err == nil && q > 0 && q <= 100 {
		n = q
	}
	p, err := a.preparePlan(r.Context(), c, cfg, int64(n), "preview")
	if err != nil {
		writeDGErr(w, err)
		return
	}
	gc := p.newCtx(c.Engine, 0)
	rows := make([]map[string]string, 0, n)
	var inserts []string
	for i := 0; i < n; i++ {
		lits := p.rowLits(gc, int64(i))
		row := map[string]string{}
		for j, g := range p.gens {
			row[g.col.Name] = displayLit(lits[j])
		}
		rows = append(rows, row)
		inserts = append(inserts, "("+strings.Join(lits, ",")+")")
	}
	var order []string
	for _, g := range p.gens {
		order = append(order, g.col.Name)
	}
	writeJSON(w, http.StatusOK, map[string]any{"columns": order, "rows": rows, "warnings": p.warnings,
		"insertSql": p.insertPrefix(c.Engine) + strings.Join(inserts, ",\n") + ";"})
}

func (p *dgPlan) insertPrefix(engine string) string {
	cols := make([]string, len(p.gens))
	for i, g := range p.gens {
		cols[i] = qIdent(engine, g.col.Name)
	}
	return "INSERT INTO " + qIdent(engine, p.meta.Schema) + "." + qIdent(engine, p.meta.Table) + " (" + strings.Join(cols, ",") + ") VALUES "
}

// displayLit turns a SQL literal into a friendlier preview value.
func displayLit(lit string) string {
	if lit == "NULL" || lit == "DEFAULT" {
		return lit
	}
	if i := strings.Index(lit, "'::"); i >= 0 { // strip a trailing cast
		lit = lit[:i+1]
	}
	if strings.HasPrefix(lit, "'") && strings.HasSuffix(lit, "'") {
		return strings.ReplaceAll(lit[1:len(lit)-1], "''", "'")
	}
	return lit
}

// dgTestResult is the outcome of a test insert.
type dgTestResult struct {
	OK      bool   `json:"ok"`
	Rows    int    `json:"rows"`
	Column  string `json:"column,omitempty"` // the column the failure is attributed to, when it can be
	Message string `json:"message,omitempty"`
	Skipped string `json:"skipped,omitempty"` // why the test did not run
}

var (
	reErrColDQ   = regexp.MustCompile(`column "([^"]+)"`)
	reErrColSQ   = regexp.MustCompile(`column '([^']+)'`)
	reErrValue   = regexp.MustCompile(`(?:syntax for type [a-z0-9 ]+|literal|value|binary digit): "([^"]*)"`)
	reErrConName = regexp.MustCompile(`constraint "([^"]+)"|constraint .([^ ` + "`" + `']+).`)
)

// testInsert inserts a few generated rows inside a transaction it rolls back, so a value the
// table refuses is found before the job writes anything. When it fails it names the column
// from the server's message, the offending value or the constraint.
func (a *App) testInsert(ctx context.Context, c dbConn, p *dgPlan, db string) dgTestResult {
	const n = 20
	if c.Engine == "mysql" && p.meta.StorageEngine != "" && !strings.EqualFold(p.meta.StorageEngine, "InnoDB") {
		return dgTestResult{OK: true, Skipped: fmt.Sprintf("the table is %s, which cannot roll a test insert back", p.meta.StorageEngine)}
	}
	// The job's own first rows: rolled back, so they collide with nothing.
	gc := p.newCtx(c.Engine, 0)
	var rows []string
	var lits [][]string
	for i := int64(0); i < n; i++ {
		l := p.rowLits(gc, i)
		lits = append(lits, l)
		rows = append(rows, "("+strings.Join(l, ",")+")")
	}
	stmt := p.insertPrefix(c.Engine) + strings.Join(rows, ",")
	var script string
	if c.Engine == "mysql" {
		script = "START TRANSACTION;\n" + stmt + ";\nROLLBACK;\n"
	} else {
		script = "BEGIN;\n" + stmt + ";\nROLLBACK;\n"
	}
	err := a.execSQL(ctx, c, db, script)
	if err == nil {
		return dgTestResult{OK: true, Rows: n}
	}
	msg := cleanDBErr(err.Error())
	return dgTestResult{OK: false, Rows: n, Message: msg, Column: p.blame(msg, lits)}
}

// blame finds the column a database error is about.
func (p *dgPlan) blame(msg string, lits [][]string) string {
	names := map[string]bool{}
	for _, g := range p.gens {
		names[g.col.Name] = true
	}
	for _, re := range []*regexp.Regexp{reErrColDQ, reErrColSQ} {
		if m := re.FindStringSubmatch(msg); m != nil && names[m[1]] {
			return m[1]
		}
	}
	if m := reErrValue.FindStringSubmatch(msg); m != nil && m[1] != "" {
		for _, row := range lits {
			for j, l := range row {
				if displayLit(l) == m[1] || strings.Contains(l, "'"+strings.ReplaceAll(m[1], "'", "''")+"'") {
					return p.gens[j].col.Name
				}
			}
		}
	}
	if m := reErrConName.FindStringSubmatch(msg); m != nil {
		con := m[1]
		if con == "" {
			con = m[2]
		}
		for _, g := range p.gens {
			if g.col.Check != nil && g.col.Check.Name == con {
				return g.col.Name
			}
			if g.col.FK != nil && g.col.FK.Constraint == con {
				return g.col.Name
			}
		}
	}
	return ""
}

// cleanDBErr drops the client's prefixes and the statement echo from a server error.
func cleanDBErr(s string) string {
	s = strings.TrimSpace(s)
	s = regexp.MustCompile(`psql:<stdin>:\d+: `).ReplaceAllString(s, "")
	s = regexp.MustCompile(`ERROR \d+ \([0-9A-Z]+\) at line \d+: `).ReplaceAllString(s, "")
	var keep []string
	for _, l := range strings.Split(s, "\n") {
		if strings.HasPrefix(l, "LINE ") || strings.TrimSpace(strings.Trim(l, " ^")) == "" {
			continue
		}
		keep = append(keep, l)
	}
	return truncErr(strings.Join(keep, " "))
}

func (a *App) handleDataGenTestInsert(w http.ResponseWriter, r *http.Request) {
	c, ok := a.loadDGNode(w, r)
	if !ok {
		return
	}
	if c.Engine == "mongodb" {
		writeErr(w, http.StatusBadRequest, "the test insert is for MySQL and PostgreSQL tables")
		return
	}
	var cfg dgGenConfig
	if err := decode(r, &cfg); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := validateJobConfig(&cfg, false); err != nil {
		writeDGErr(w, err)
		return
	}
	p, err := a.preparePlan(r.Context(), c, cfg, 20, "test")
	if err != nil {
		writeDGErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, a.testInsert(r.Context(), c, p, cfg.Database))
}

// ------------------------------------------------------------- generate

// newJob creates and registers a job for a node.
func (a *App) newJob(id string, st Stack, nodeID, engine, kind string, body any) (*dgJob, context.Context) {
	cfgJSON, _ := json.Marshal(body)
	j := &dgJob{ID: id, Kind: kind, StackID: st.ID, StackName: st.Name, NodeID: nodeID, NodeLabel: nodeLabelIn(st, nodeID),
		Engine: engine, Status: "running", Start: time.Now(), Config: cfgJSON}
	// A proxy endpoint is named as the Explorer names it ("haproxy-01 · write port").
	if connID, ok := proxySplitTarget(nodeID); ok {
		if t, err := a.dexResolve(context.Background(), connID); err == nil {
			j.NodeLabel = t.Conn.Label
		}
	}
	// So is a database an operator deployed ("k3d-00 · HAProxy (the Percona Operator …)").
	if _, ok := k8sSplitTarget(nodeID); ok {
		for _, c := range a.k8sDataGenConnections(context.Background(), st) {
			if c.NodeID == nodeID {
				j.NodeLabel = c.Label
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	j.cancel = cancel
	registerJob(j)
	return j, ctx
}

// nodeLabelIn is a node's label (an All-in-One instance or Kubernetes target keeps its id).
func nodeLabelIn(st Stack, nid string) string {
	for _, n := range buildDoc(st).Nodes {
		if n.ID == nid {
			return n.Label
		}
	}
	return nid
}

func (a *App) handleDataGenGenerate(w http.ResponseWriter, r *http.Request) {
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return
	}
	c, ok := a.dgConnFor(st, r.PathValue("nid"))
	if !ok {
		writeErr(w, http.StatusConflict, "node is not running, or is not a database the Data Generator can target")
		return
	}
	var cfg dgGenConfig
	if err := decode(r, &cfg); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := validateJobConfig(&cfg, true); err != nil {
		writeDGErr(w, err)
		return
	}
	// Rows written to a file need only the table's shape, which a replica has too.
	if cfg.Output == "" || cfg.churns() {
		if err := a.refuseReadOnly(st, r.PathValue("nid"), c); err != nil {
			writeDGErr(w, err)
			return
		}
	}
	if c.Engine == "mongodb" {
		if cfg.churns() || cfg.Output != "" {
			writeDGErr(w, inputErr("churn and writing to a file are for PostgreSQL and MySQL tables; MongoDB collections do not take them yet"))
			return
		}
		a.startMongoJob(w, r, st, c, cfg)
		return
	}
	id := newJobID()
	p, err := a.preparePlan(r.Context(), c, cfg, cfg.Rows, id)
	if err != nil {
		writeDGErr(w, err)
		return
	}
	j, ctx := a.newJob(id, st, r.PathValue("nid"), c.Engine, "table", cfg)
	j.Database, j.Schema, j.Table, j.Total, j.Seed = cfg.Database, p.meta.Schema, cfg.Table, cfg.Rows, cfg.Seed
	j.Mode, j.TargetBytes = cfg.Mode, cfg.TargetBytes
	if cfg.openEnded() {
		j.Total = 0
	}
	for _, wn := range p.warnings {
		j.warn(wn)
	}
	go a.runGenJob(ctx, c, cfg, p, j)
	writeJSON(w, http.StatusOK, map[string]any{"jobId": j.ID, "warnings": p.warnings})
}

func (a *App) runGenJob(ctx context.Context, c dbConn, cfg dgGenConfig, p *dgPlan, job *dgJob) {
	defer a.finishJob(job)
	defer func() {
		if rec := recover(); rec != nil {
			job.fail(fmt.Sprintf("internal error: %v", rec))
		}
	}()
	if cfg.Output != "" {
		a.writeRowsFile(ctx, c, cfg, p, job)
		return
	}
	if cfg.Rows > 0 {
		a.fillTable(ctx, c, cfg, p, job)
	}
	if cfg.churns() && !job.isStopped() && ctx.Err() == nil {
		a.churn(ctx, c, cfg, p, job)
	}
}

// fillTable inserts one table's rows: the test insert, the workers and the self-reference
// pass. A table job runs it once; a set job (datagen_set.go) once per table.
func (a *App) fillTable(ctx context.Context, c dbConn, cfg dgGenConfig, p *dgPlan, job *dgJob) {
	if cfg.Truncate {
		job.setPhase("emptying the table")
		if err := a.truncateTable(ctx, c, cfg.Database, p.meta); err != nil {
			job.fail("emptying the table failed, so nothing was written — " + cleanDBErr(err.Error()))
			return
		}
	}
	if cfg.Mode == "size" {
		start, err := a.tableBytes(ctx, c, cfg.Database, p.meta)
		if err != nil {
			job.fail(err.Error())
			return
		}
		job.startSizeGate(sizeCalibRows(cfg.TargetBytes - start))
		sizeDone := make(chan struct{})
		go a.watchSize(ctx, c, cfg.Database, p.meta, job, start, sizeDone)
		defer func() { close(sizeDone); a.endSize(c, cfg.Database, p.meta, job) }()
	}
	limit := newDGRate(cfg.RateLimit)
	if cfg.RateLimit > 0 && int64(cfg.Batch) > max64(1, cfg.RateLimit/4) {
		// Small batches, so a slow rate is smooth rather than a burst every few seconds.
		cfg.Batch = int(max64(1, cfg.RateLimit/4))
	}
	if !cfg.SkipTest {
		job.setPhase("test insert")
		if res := a.testInsert(ctx, c, p, cfg.Database); !res.OK {
			col := ""
			if res.Column != "" {
				col = "column " + res.Column + ": "
			}
			job.fail("the test insert failed, so nothing was written — " + col + res.Message)
			return
		} else if res.Skipped != "" {
			job.warn("test insert skipped: " + res.Skipped)
		}
	}

	// The largest key before the job, for the self-reference pass.
	var maxBefore int64
	if len(p.selfTrees) > 0 {
		maxBefore = a.maxKey(ctx, c, cfg.Database, p.meta, p.selfTrees[0].col.FK.Column)
	}

	// Large fills use COPY or LOAD DATA (datagen_bulk.go).
	bulk := cfg.bulkLoad(c.Engine) && (c.Direct == nil || c.OwnClient) // the bulk paths need the server's container
	var fileDir string
	if bulk && c.Engine == "mysql" {
		dir, ok := a.mysqlFileDir(ctx, c, cfg.Database)
		if !ok {
			bulk = false
			job.warn("LOAD DATA is off on this server (secure_file_priv is NULL), so the rows go in with INSERT")
		}
		fileDir = dir
	}
	job.setPhase("inserting")
	if bulk {
		cfg.Batch = max(cfg.Batch, dgBulkBatch)
		job.setPhase(map[string]string{"postgres": "inserting with COPY", "mysql": "inserting with LOAD DATA"}[c.Engine])
	}
	insertPrefix := p.insertPrefix(c.Engine)
	var next int64
	var remMu sync.Mutex
	take := func() (int64, int64) {
		remMu.Lock()
		defer remMu.Unlock()
		if next >= cfg.Rows {
			return 0, 0
		}
		n := int64(cfg.Batch)
		if next+n > cfg.Rows {
			n = cfg.Rows - next
		}
		if n = job.takeCapped(next, n); n <= 0 {
			return 0, 0
		}
		start := next
		next += n
		return n, start
	}

	var wg sync.WaitGroup
	for wkr := 0; wkr < cfg.Threads; wkr++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if rec := recover(); rec != nil {
					job.fail(fmt.Sprintf("internal error: %v", rec))
				}
			}()
			for {
				if ctx.Err() != nil {
					return
				}
				n, start := take()
				if n <= 0 {
					return
				}
				if !limit.wait(ctx, n) {
					return
				}
				gc := p.newCtx(c.Engine, start)
				var b strings.Builder
				pending := int64(0)
				flush := func() bool {
					if pending == 0 {
						return true
					}
					err := a.execSQL(ctx, c, cfg.Database, b.String())
					cnt := pending
					b.Reset()
					pending = 0
					if err != nil {
						if job.isStopped() || ctx.Err() != nil {
							return false
						}
						msg := cleanDBErr(err.Error())
						job.addErr(cnt, msg, p.blame(msg, nil))
						if cfg.StopOnError {
							job.fail(msg)
							return false
						}
						return true
					}
					atomic.AddInt64(&job.Inserted, cnt)
					return true
				}
				if bulk {
					rows := make([][]string, n)
					for i := range rows {
						rows[i] = p.rowLits(gc, start+int64(i))
					}
					used, err := a.bulkInsert(ctx, c, cfg.Database, p, rows, fileDir, fmt.Sprintf("%s-%d", job.ID, start))
					if used {
						if err != nil {
							if job.isStopped() || ctx.Err() != nil {
								return
							}
							msg := cleanDBErr(err.Error())
							job.addErr(n, msg, p.blame(msg, nil))
							if cfg.StopOnError {
								job.fail(msg)
								return
							}
							continue
						}
						atomic.AddInt64(&job.Inserted, n)
						continue
					}
					// A value with no plain form: these rows go in with INSERT.
					for _, lits := range rows {
						if pending == 0 {
							b.WriteString(insertPrefix)
						} else {
							b.WriteByte(',')
						}
						b.WriteByte('(')
						b.WriteString(strings.Join(lits, ","))
						b.WriteByte(')')
						pending++
						if b.Len() >= dgMaxStmtBytes && !flush() {
							return
						}
					}
					if !flush() {
						return
					}
					continue
				}
				for i := int64(0); i < n; i++ {
					if pending == 0 {
						b.WriteString(insertPrefix)
					} else {
						b.WriteByte(',')
					}
					b.WriteByte('(')
					b.WriteString(strings.Join(p.rowLits(gc, start+i), ","))
					b.WriteByte(')')
					pending++
					if b.Len() >= dgMaxStmtBytes {
						if !flush() {
							return
						}
					}
				}
				if !flush() {
					return
				}
			}
		}()
	}
	wg.Wait()

	if len(p.selfTrees) > 0 && ctx.Err() == nil && atomic.LoadInt64(&job.Inserted) > 0 {
		job.setPhase("linking rows to their parents")
		for _, g := range p.selfTrees {
			if err := a.selfTreePass(ctx, c, cfg.Database, p, g, maxBefore); err != nil {
				job.warn(fmt.Sprintf("%s: %v", g.col.Name, err))
			}
		}
	}
	job.setPhase("")
}

// maxKey is the largest value of an integer key column, 0 for an empty table.
func (a *App) maxKey(ctx context.Context, c dbConn, db string, meta dgTableMeta, col string) int64 {
	ref := qIdent(c.Engine, meta.Schema) + "." + qIdent(c.Engine, meta.Table)
	var v []int64
	q := fmt.Sprintf("SELECT json_build_array(COALESCE(MAX(%s),0)) FROM %s", qIdent(c.Engine, col), ref)
	if c.Engine == "mysql" {
		q = fmt.Sprintf("SELECT JSON_ARRAY(COALESCE(MAX(%s),0)) FROM %s", qIdent(c.Engine, col), ref)
	}
	if a.queryJSON(ctx, c, db, q, &v) != nil || len(v) != 1 {
		return 0
	}
	return v[0]
}

// selfTreePass turns the rows a job inserted into a tree: the first few stay roots (NULL) and
// every later row points at a random earlier one, so a manager_id or parent_id has a
// believable hierarchy without referring to a row that does not exist yet.
func (a *App) selfTreePass(ctx context.Context, c dbConn, db string, p *dgPlan, g colGen, maxBefore int64) error {
	key := g.col.FK.Column
	ref := qIdent(c.Engine, p.meta.Schema) + "." + qIdent(c.Engine, p.meta.Table)
	var ids []int64
	var q string
	if c.Engine == "mysql" {
		q = fmt.Sprintf("SELECT COALESCE(JSON_ARRAYAGG(%s),JSON_ARRAY()) FROM %s WHERE %s > %d", qIdent(c.Engine, key), ref, qIdent(c.Engine, key), maxBefore)
	} else {
		q = fmt.Sprintf("SELECT COALESCE(json_agg(%s),'[]') FROM %s WHERE %s > %d", qIdent(c.Engine, key), ref, qIdent(c.Engine, key), maxBefore)
	}
	if err := a.queryJSON(ctx, c, db, q, &ids); err != nil {
		return fmt.Errorf("the key %s is not an integer, so the rows could not be linked (%v)", key, err)
	}
	if len(ids) > 2_000_000 {
		return fmt.Errorf("more than 2,000,000 new rows: left as roots")
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	r := mrand.New(mrand.NewSource(mixSeed(p.seed, -1)))
	roots := max(1, len(ids)*int(g.optF("rootPct", 5))/100)
	// Levels and children per row, when given (F5); more roots start once the levels are full.
	parents := treeParents(len(ids), roots, int(g.optF("depth", 0)), int(g.optF("fanOut", 0)), r)
	col := qIdent(c.Engine, g.col.Name)
	kq := qIdent(c.Engine, key)
	for start := 0; start < len(ids); start += 1000 {
		end := min(start+1000, len(ids))
		var cases, in []string
		for i := start; i < end; i++ {
			if parents[i] < 0 {
				continue // a root: NULL, as it went in
			}
			cases = append(cases, fmt.Sprintf("WHEN %d THEN %d", ids[i], ids[parents[i]]))
			in = append(in, strconv.FormatInt(ids[i], 10))
		}
		if len(in) == 0 {
			continue
		}
		stmt := fmt.Sprintf("UPDATE %s SET %s = CASE %s %s END WHERE %s IN (%s)", ref, col, kq, strings.Join(cases, " "), kq, strings.Join(in, ","))
		if err := a.execSQL(ctx, c, db, stmt+";"); err != nil {
			return errors.New(cleanDBErr(err.Error()))
		}
	}
	return nil
}

// fmtInt formats an integer with thousands separators (fmt-only, no extra imports).
func fmtInt(n int64) string {
	s := fmt.Sprintf("%d", n)
	neg := ""
	if len(s) > 0 && s[0] == '-' {
		neg, s = "-", s[1:]
	}
	var out []byte
	for i := 0; i < len(s); i++ {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, s[i])
	}
	return neg + string(out)
}

func truncErr(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 400 {
		s = s[:400]
	}
	return s
}

// ------------------------------------------------------------- job endpoints

// jobAllowed is false when a limited API token may not see the job's stack.
func (a *App) jobAllowed(r *http.Request, stackID int64) bool {
	l, tid := limitOf(r)
	if l == nil {
		return true
	}
	st, err := a.store.GetStack(stackID)
	if err != nil {
		return false
	}
	return l.allowsStack(tid, st)
}

// lookupJob finds a job in memory, else in the history.
func (a *App) lookupJob(id string) (*dgJob, *dgJobSnap) {
	dgJobs.Lock()
	j := dgJobs.m[id]
	dgJobs.Unlock()
	if j != nil {
		return j, nil
	}
	if a.store == nil {
		return nil, nil
	}
	stored, _ := a.store.ToolRuns("datagen")
	for _, raw := range stored {
		var s dgJobSnap
		if json.Unmarshal(raw, &s) == nil && s.ID == id {
			return nil, &s
		}
	}
	return nil, nil
}

// handleDataGenJob returns a running or finished job's progress snapshot.
func (a *App) handleDataGenJob(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	j, stored := a.lookupJob(r.PathValue("job"))
	var s dgJobSnap
	switch {
	case j != nil:
		s = j.snapshot()
	case stored != nil:
		s = *stored
	default:
		writeErr(w, http.StatusNotFound, "job not found")
		return
	}
	if !a.jobAllowed(r, s.StackID) {
		writeErr(w, http.StatusNotFound, "job not found")
		return
	}
	writeJSON(w, http.StatusOK, s)
}

// handleDataGenCancel cancels a running job.
func (a *App) handleDataGenCancel(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	j, _ := a.lookupJob(r.PathValue("job"))
	if j == nil || !a.jobAllowed(r, j.StackID) {
		writeErr(w, http.StatusNotFound, "job not found")
		return
	}
	j.mu.Lock()
	if j.Status == "running" {
		if j.Mode == "trickle" {
			j.Message = "stopped" // stopping is how a trickle ends
		} else {
			j.Status = "canceled"
		}
	}
	j.stopped = true
	st := j.Status
	j.mu.Unlock()
	if j.cancel != nil {
		j.cancel()
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": st})
}

// handleDataGenJobs lists running and recent jobs, newest first: those in memory and those
// in the history. A job that was running when DBCanvas stopped is shown as interrupted.
func (a *App) handleDataGenJobs(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	dgJobs.Lock()
	pruneJobsLocked()
	var live []dgJobSnap
	for _, j := range dgJobs.m {
		live = append(live, j.snapshot())
	}
	dgJobs.Unlock()
	var stored []json.RawMessage
	if a.store != nil {
		stored, _ = a.store.ToolRuns("datagen")
	}
	all := mergeRuns(live, func(s dgJobSnap) string { return s.ID }, func(s dgJobSnap) string { return s.Start }, stored)
	stackFilter, _ := strconv.ParseInt(r.URL.Query().Get("stackId"), 10, 64)
	out := []dgJobSnap{}
	for _, s := range all {
		if s.Status == "running" {
			dgJobs.Lock()
			_, isLive := dgJobs.m[s.ID]
			dgJobs.Unlock()
			if !isLive {
				s.Status = "interrupted"
			}
		}
		if stackFilter != 0 && s.StackID != stackFilter {
			continue
		}
		if !a.jobAllowed(r, s.StackID) {
			continue
		}
		s.Config = nil
		out = append(out, s)
	}
	writeJSON(w, http.StatusOK, out)
}

func newRand(seed int64) *mrand.Rand { return mrand.New(mrand.NewSource(seed)) }
