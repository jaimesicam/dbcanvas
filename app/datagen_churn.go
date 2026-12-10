package main

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"strconv"
	"strings"
	"sync/atomic"
)

// datagen_churn.go — the churn run mode (F8): after a load, or alone, update a share of a
// table's rows with newly generated values and delete another share, to make dead tuples,
// fragmentation, purge lag and replication traffic on purpose. Rows are taken in primary-key
// order from random starting points, so each batch is an index range scan, not a sort of
// the whole table.

const dgChurnBatch = 1000

// churnColumns are the columns an update may rewrite: generated values that are not part
// of a key, not unique, not a reference and not computed by the database.
func (p *dgPlan) churnColumns() []int {
	var out []int
	for j, g := range p.gens {
		c := g.col
		if c.IsPrimaryKey || c.IsUnique || c.IsIdentity || c.IsGenerated || c.FK != nil {
			continue
		}
		switch g.gen {
		case genFK, genSelfTree, genDefault, genSkip, genSeqInt:
			continue
		}
		out = append(out, j)
	}
	// A computed column is rewritten only with every column it is computed from, so an
	// update never leaves a total that disagrees with its quantity and price.
	in := map[int]bool{}
	for _, j := range out {
		in[j] = true
	}
	for _, x := range p.exprs { // in evaluation order: one that drops out takes its users with it
		for _, r := range x.refs {
			if !in[r] {
				delete(in, x.idx)
			}
		}
	}
	kept := out[:0]
	for _, j := range out {
		if in[j] {
			kept = append(kept, j)
		}
	}
	return kept
}

// churnKey is the table's primary key when it is one integer column ("" otherwise).
func (p *dgPlan) churnKey() string {
	var pk []dgColumn
	for _, c := range p.meta.Columns {
		if c.IsPrimaryKey {
			pk = append(pk, c)
		}
	}
	if len(pk) != 1 {
		return ""
	}
	t := strings.ToLower(pk[0].DataType)
	for _, k := range []string{"int", "serial", "number"} {
		if strings.Contains(t, k) {
			return pk[0].Name
		}
	}
	return ""
}

// churn applies cfg's updates and deletes to the table.
func (a *App) churn(ctx context.Context, c dbConn, cfg dgGenConfig, p *dgPlan, job *dgJob) {
	if cfg.ChurnUpdatePct <= 0 && cfg.ChurnDeletePct <= 0 || ctx.Err() != nil {
		return
	}
	key := p.churnKey()
	if key == "" {
		job.warn("churn needs a primary key of one integer column; this table has none, so nothing was updated or deleted")
		return
	}
	ref := qIdent(c.Engine, p.meta.Schema) + "." + qIdent(c.Engine, p.meta.Table)
	k := qIdent(c.Engine, key)
	var st []int64
	q := fmt.Sprintf("SELECT json_build_array(COUNT(*), COALESCE(MIN(%s), 0), COALESCE(MAX(%s), 0)) FROM %s", k, k, ref)
	if c.Engine == "mysql" {
		q = fmt.Sprintf("SELECT JSON_ARRAY(COUNT(*), COALESCE(MIN(%s), 0), COALESCE(MAX(%s), 0)) FROM %s", k, k, ref)
	}
	if err := a.queryJSON(ctx, c, cfg.Database, q, &st); err != nil || len(st) != 3 {
		job.warn(fmt.Sprintf("churn: reading the table: %v", err))
		return
	}
	count, lo, hi := st[0], st[1], st[2]
	rng := rand.New(rand.NewSource(mixSeed(p.seed, count)))
	// chunk reads up to n keys from a random point onwards (wrapping to the start).
	chunk := func(n int64) ([]int64, error) {
		from := lo
		if hi > lo {
			from = lo + rng.Int63n(hi-lo+1)
		}
		var ids []int64
		for _, start := range []int64{from, lo} {
			sel := fmt.Sprintf("SELECT COALESCE(json_agg(%s), '[]') FROM (SELECT %s FROM %s WHERE %s >= %d ORDER BY %s LIMIT %d) s", k, k, ref, k, start, k, n)
			if c.Engine == "mysql" {
				sel = fmt.Sprintf("SELECT COALESCE(JSON_ARRAYAGG(%s), JSON_ARRAY()) FROM (SELECT %s FROM %s WHERE %s >= %d ORDER BY %s LIMIT %d) s", k, k, ref, k, start, k, n)
			}
			if err := a.queryJSON(ctx, c, cfg.Database, sel, &ids); err != nil {
				return nil, err
			}
			if len(ids) > 0 {
				break
			}
		}
		return ids, nil
	}
	idList := func(ids []int64) string {
		s := make([]string, len(ids))
		for i, id := range ids {
			s[i] = strconv.FormatInt(id, 10)
		}
		return strings.Join(s, ",")
	}

	if n := int64(math.Round(float64(count) * cfg.ChurnUpdatePct / 100)); n > 0 {
		cols := p.churnColumns()
		if len(cols) == 0 {
			job.warn("churn: no column can be rewritten (every one is a key, unique, a reference or computed), so nothing was updated")
		} else {
			job.setPhase(fmt.Sprintf("churn: updating %s rows", fmtInt(n)))
			gc := p.newCtx(c.Engine, count)
			row := int64(0)
			for done := int64(0); done < n && ctx.Err() == nil; {
				ids, err := chunk(min64(dgChurnBatch, n-done))
				if err != nil || len(ids) == 0 {
					job.warn(fmt.Sprintf("churn: reading keys: %v", err))
					break
				}
				sets := make([]string, len(cols))
				cases := make([][]string, len(cols))
				for _, id := range ids {
					lits := p.rowLits(gc, count+row)
					row++
					for ci, j := range cols {
						cases[ci] = append(cases[ci], "WHEN "+strconv.FormatInt(id, 10)+" THEN "+lits[j])
					}
				}
				for ci, j := range cols {
					col := qIdent(c.Engine, p.gens[j].col.Name)
					sets[ci] = col + " = CASE " + k + " " + strings.Join(cases[ci], " ") + " ELSE " + col + " END"
				}
				stmt := "UPDATE " + ref + " SET " + strings.Join(sets, ", ") + " WHERE " + k + " IN (" + idList(ids) + ");"
				if err := a.execSQL(ctx, c, cfg.Database, stmt); err != nil {
					if ctx.Err() == nil {
						job.warn("churn: updates stopped: " + cleanDBErr(err.Error()))
					}
					break
				}
				done += int64(len(ids))
				atomic.AddInt64(&job.Updated, int64(len(ids)))
			}
		}
	}
	if n := int64(math.Round(float64(count) * cfg.ChurnDeletePct / 100)); n > 0 && ctx.Err() == nil {
		job.setPhase(fmt.Sprintf("churn: deleting %s rows", fmtInt(n)))
		for done := int64(0); done < n && ctx.Err() == nil; {
			ids, err := chunk(min64(dgChurnBatch, n-done))
			if err != nil || len(ids) == 0 {
				if err != nil {
					job.warn(fmt.Sprintf("churn: reading keys: %v", err))
				}
				break
			}
			if err := a.execSQL(ctx, c, cfg.Database, "DELETE FROM "+ref+" WHERE "+k+" IN ("+idList(ids)+");"); err != nil {
				if ctx.Err() == nil {
					job.warn("churn: deletes stopped (rows other tables refer to cannot go): " + cleanDBErr(err.Error()))
				}
				break
			}
			done += int64(len(ids))
			atomic.AddInt64(&job.Deleted, int64(len(ids)))
		}
	}
	job.setPhase("")
}
