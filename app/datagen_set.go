package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// genConfig is the shared part of every table's job configuration, validated.
func (q *dgSetRequest) genConfig() (dgGenConfig, error) {
	cfg := dgGenConfig{Database: q.Database, Batch: q.Batch, Threads: q.Threads, Seed: q.Seed,
		StopOnError: q.StopOnError, FKSampleSize: q.FKSampleSize, AsOf: q.AsOf, Rows: 1}
	if err := validateJobConfig(&cfg, true); err != nil {
		return cfg, err
	}
	if _, err := cfg.asOf(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// planSet reads the chosen tables and their foreign keys, orders them and proposes counts.
func (a *App) planSet(ctx context.Context, c dbConn, q dgSetRequest) (*dgSetPlan, error) {
	if c.Engine == "mongodb" {
		return nil, inputErr("MongoDB has no foreign keys to order collections by: fill them one at a time")
	}
	if err := q.normalize(); err != nil {
		return nil, err
	}
	list, err := a.dgTables(ctx, c, q.Database)
	if err != nil {
		return nil, err
	}
	known := map[string]dgTable{}
	for _, t := range list {
		if t.Table == scnMarker {
			continue
		}
		known[t.Schema+"."+t.Table] = t
	}
	var chosen []dgSetTableReq
	if q.All {
		for _, t := range list {
			if t.Table != scnMarker && (q.Schema == "" || t.Schema == q.Schema) {
				chosen = append(chosen, dgSetTableReq{Schema: t.Schema, Table: t.Table})
			}
		}
		// Overrides for some of them still apply.
		for i := range chosen {
			for _, o := range q.Tables {
				if (o.Schema == "" || o.Schema == chosen[i].Schema) && o.Table == chosen[i].Table {
					chosen[i].Rows, chosen[i].Columns = o.Rows, o.Columns
				}
			}
		}
	} else {
		seen := map[string]bool{}
		for _, o := range q.Tables {
			match := false
			for k, t := range known {
				if t.Table == o.Table && (o.Schema == "" || o.Schema == t.Schema) {
					if seen[k] {
						return nil, inputErr("%s is chosen twice", k)
					}
					seen[k] = true
					chosen = append(chosen, dgSetTableReq{Schema: t.Schema, Table: t.Table, Rows: o.Rows, Columns: o.Columns})
					match = true
					break
				}
			}
			if !match {
				return nil, inputErr("no table %s in %s", strings.TrimPrefix(o.Schema+"."+o.Table, "."), q.Database)
			}
		}
	}
	if len(chosen) == 0 {
		return nil, inputErr("%s has no tables to fill", q.Database)
	}
	if len(chosen) > dgSetMaxTables {
		return nil, inputErr("%d tables: at most %d in one job", len(chosen), dgSetMaxTables)
	}

	p := &dgSetPlan{Database: q.Database}
	var sel []*dgSetTablePlan
	byKey := map[string]*dgSetTablePlan{}
	for _, o := range chosen {
		meta, err := a.tableMeta(ctx, c, q.Database, o.Schema, o.Table)
		if err != nil {
			return nil, inputErr("%s.%s: %v", o.Schema, o.Table, err)
		}
		t := &dgSetTablePlan{Schema: o.Schema, Table: o.Table, Existing: known[o.Schema+"."+o.Table].EstRows,
			Rows: o.Rows, Parents: []dgSetEdge{}, meta: meta, cols: o.Columns}
		sel = append(sel, t)
		byKey[t.key()] = t
	}
	for _, t := range sel {
		cols := map[string]dgColumn{}
		for _, col := range t.meta.Columns {
			cols[col.Name] = col
		}
		done := map[string]bool{}
		for _, col := range t.meta.Columns {
			fk := col.FK
			if fk == nil || fk.Self || done[fk.Constraint] {
				continue
			}
			done[fk.Constraint] = true
			parent := fk.Schema + "." + fk.Table
			e := dgSetEdge{Constraint: fk.Constraint, Key: t.key() + "." + fk.Constraint, Parent: parent,
				Columns: fk.Columns, Nullable: true, fk: *fk}
			for _, n := range fk.Columns {
				if !cols[n].Nullable {
					e.Nullable = false
				}
			}
			if _, in := byKey[parent]; in {
				e.InSet = true
				e.Ratio = q.Ratio
				if v, ok := q.Ratios[e.Key]; ok {
					e.Ratio = v
				}
			} else if pt, ok := known[parent]; ok && pt.EstRows == 0 && !e.Nullable {
				t.Problem = fmt.Sprintf("%s references %s, which is empty: add it to the set", strings.Join(fk.Columns, ", "), parent)
			}
			t.Parents = append(t.Parents, e)
		}
		if t.Existing > 0 {
			p.Warnings = append(p.Warnings, fmt.Sprintf("%s already has %s rows; the new ones are added", t.key(), fmtInt(t.Existing)))
		}
	}

	orderSet(p, sel, q.BaseRows)
	return p, nil
}

// ------------------------------------------------------------- endpoints

func (a *App) handleDataGenSetPlan(w http.ResponseWriter, r *http.Request) {
	c, ok := a.loadDGNode(w, r)
	if !ok {
		return
	}
	var q dgSetRequest
	if err := decode(r, &q); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if _, err := q.genConfig(); err != nil {
		writeDGErr(w, err)
		return
	}
	p, err := a.planSet(r.Context(), c, q)
	if err != nil {
		writeDGErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (a *App) handleDataGenSet(w http.ResponseWriter, r *http.Request) {
	st, _, ok := a.loadOwnedStack(w, r)
	if !ok {
		return
	}
	c, ok := a.dgConnFor(st, r.PathValue("nid"))
	if !ok {
		writeErr(w, http.StatusConflict, "node is not running, or is not a database the Data Generator can target")
		return
	}
	if err := a.refuseReadOnly(st, r.PathValue("nid"), c); err != nil {
		writeDGErr(w, err)
		return
	}
	var q dgSetRequest
	if err := decode(r, &q); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	base, err := q.genConfig()
	if err != nil {
		writeDGErr(w, err)
		return
	}
	p, err := a.planSet(r.Context(), c, q)
	if err != nil {
		writeDGErr(w, err)
		return
	}
	if msg := p.problem(); msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	j, ctx := a.newJob(newJobID(), st, r.PathValue("nid"), c.Engine, "set", q)
	j.Database, j.Table, j.Total, j.Seed = q.Database, fmt.Sprintf("%d tables", len(p.Tables)), p.Total, q.Seed
	for _, t := range p.Tables {
		j.Tables = append(j.Tables, &dgJobTable{Name: t.key(), Status: "queued", Total: t.Rows})
	}
	for _, wn := range p.Warnings {
		j.warn(wn)
	}
	go a.runSetJob(ctx, c, base, p, j)
	writeJSON(w, http.StatusOK, map[string]any{"jobId": j.ID, "plan": p})
}

// ------------------------------------------------------------- the job

func (j *dgJob) setTableStatus(i int, s string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Tables[i].Status = s
}

func (a *App) runSetJob(ctx context.Context, c dbConn, base dgGenConfig, p *dgSetPlan, job *dgJob) {
	defer a.finishJob(job)
	defer func() {
		if rec := recover(); rec != nil {
			job.fail(fmt.Sprintf("internal error: %v", rec))
		}
	}()
	type pending struct {
		t         *dgSetTablePlan
		e         dgSetEdge
		maxBefore int64
	}
	var deferred []pending
	for i, t := range p.Tables {
		if ctx.Err() != nil || job.isStopped() {
			break
		}
		jt := job.Tables[i]
		job.setTableStatus(i, "running")
		job.setPhase(t.key())
		cfg := base
		cfg.Schema, cfg.Table, cfg.Rows = t.Schema, t.Table, t.Rows
		if base.Seed != 0 {
			cfg.Seed = mixSeed(base.Seed, int64(i+1))
		}
		cfg.Columns = append([]dgColConfig(nil), t.cols...)
		for _, e := range t.Parents {
			if !e.Deferred {
				continue
			}
			for _, n := range e.Columns {
				cfg.Columns = setColGenerator(cfg.Columns, n, genNull)
			}
			pk := singleIntKey(t.meta)
			var mb int64
			if pk != "" {
				mb = a.maxKey(ctx, c, p.Database, t.meta, pk)
			}
			deferred = append(deferred, pending{t, e, mb})
		}
		plan, err := a.preparePlan(ctx, c, cfg, cfg.Rows, job.ID+"-"+strconv.Itoa(i))
		var full dgFullError
		if errors.As(err, &full) {
			// A table that is full (its unique list used up) is left as it is; the rest go on.
			job.setTableStatus(i, "skipped")
			job.warn(t.key() + " skipped: " + full.msg)
			continue
		}
		if err != nil {
			job.setTableStatus(i, "error")
			job.fail(t.key() + ": " + err.Error())
			break
		}
		for _, wn := range plan.warnings {
			job.warn(t.key() + ": " + wn)
		}
		insBase, errBase := atomic.LoadInt64(&job.Inserted), atomic.LoadInt64(&job.Errors)
		stop := make(chan struct{})
		go func() {
			tk := time.NewTicker(400 * time.Millisecond)
			defer tk.Stop()
			for {
				select {
				case <-stop:
					return
				case <-tk.C:
					atomic.StoreInt64(&jt.Inserted, atomic.LoadInt64(&job.Inserted)-insBase)
					atomic.StoreInt64(&jt.Errors, atomic.LoadInt64(&job.Errors)-errBase)
				}
			}
		}()
		a.fillTable(ctx, c, cfg, plan, job)
		close(stop)
		atomic.StoreInt64(&jt.Inserted, atomic.LoadInt64(&job.Inserted)-insBase)
		atomic.StoreInt64(&jt.Errors, atomic.LoadInt64(&job.Errors)-errBase)
		if job.isStopped() || ctx.Err() != nil || atomic.LoadInt64(&jt.Inserted) == 0 {
			job.setTableStatus(i, "error")
		} else {
			job.setTableStatus(i, "done")
		}
	}
	if len(deferred) > 0 && ctx.Err() == nil && !job.isStopped() {
		job.setPhase("setting the keys that close a cycle")
		for _, d := range deferred {
			if err := a.fillDeferredFK(ctx, c, p.Database, d.t, d.e, d.maxBefore, base.Seed); err != nil {
				job.warn(fmt.Sprintf("%s.%s: %v", d.t.key(), strings.Join(d.e.Columns, ", "), err))
			}
		}
	}
	job.setPhase("")
}

// setColGenerator sets one column's generator in a column list, adding it when absent.
func setColGenerator(cols []dgColConfig, name, gen string) []dgColConfig {
	for i := range cols {
		if cols[i].Name == name {
			cols[i].Generator, cols[i].Skip, cols[i].Options = gen, false, nil
			return cols
		}
	}
	return append(cols, dgColConfig{Name: name, Generator: gen})
}

// singleIntKey is the table's primary key column when it is one integer column, else "".
func singleIntKey(meta dgTableMeta) string {
	var pk []dgColumn
	for _, col := range meta.Columns {
		if col.IsPrimaryKey {
			pk = append(pk, col)
		}
	}
	if len(pk) == 1 && colKind(pk[0]) == kInt {
		return pk[0].Name
	}
	return ""
}

// fillDeferredFK sets a cycle-breaking key on the rows the job inserted: each row gets one of
// up to a thousand sampled parent keys, picked by its own primary key.
func (a *App) fillDeferredFK(ctx context.Context, c dbConn, db string, t *dgSetTablePlan, e dgSetEdge, maxBefore, seed int64) error {
	pk := singleIntKey(t.meta)
	if pk == "" {
		return fmt.Errorf("left NULL: the table has no single integer primary key to find the new rows by")
	}
	if seed == 0 {
		seed = time.Now().UnixNano()
	}
	fk := e.fk
	sample, err := a.sampleFKs(ctx, c, db, t.meta, []colGen{{col: dgColumn{Name: fk.Columns[0], FK: &fk}, gen: genFK}}, dgSetParentKeys, seed, 0)
	if err != nil {
		return err
	}
	keys := sample[fk.Constraint]
	if len(keys) == 0 {
		return fmt.Errorf("left NULL: %s.%s has no rows", fk.Schema, fk.Table)
	}
	types := map[string]string{}
	for _, col := range t.meta.Columns {
		types[col.Name] = col.DataType
	}
	q := func(s string) string { return qIdent(c.Engine, s) }
	ref := q(t.meta.Schema) + "." + q(t.meta.Table)
	pick := fmt.Sprintf("MOD(ABS(%s), %d)", q(pk), len(keys))
	var sets []string
	for ci, col := range fk.Columns {
		var b strings.Builder
		b.WriteString("CASE " + pick)
		for ki, k := range keys {
			fmt.Fprintf(&b, " WHEN %d THEN %s", ki, k[ci])
		}
		b.WriteString(" END")
		v := b.String()
		if c.Engine == "postgres" {
			v = "CAST(" + v + " AS " + types[col] + ")"
		}
		sets = append(sets, q(col)+" = "+v)
	}
	hi := a.maxKey(ctx, c, db, t.meta, pk)
	for lo := maxBefore; lo < hi; lo += dgSetUpdateChunk {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		stmt := fmt.Sprintf("UPDATE %s SET %s WHERE %s > %d AND %s <= %d AND %s IS NULL", ref, strings.Join(sets, ", "),
			q(pk), lo, q(pk), lo+dgSetUpdateChunk, q(fk.Columns[0]))
		if err := a.execSQL(ctx, c, db, stmt); err != nil {
			return fmt.Errorf("%s", cleanDBErr(err.Error()))
		}
	}
	return nil
}
