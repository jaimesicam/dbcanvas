package main

import (
	"fmt"
	"math"
	"strings"
)

// ------------------------------------------------------------- several existing tables
//
// Fill several tables a user already has in
// one job. The foreign keys between the chosen tables decide the order (parents first) and
// propose the row counts (so many children per parent row). A cycle is broken at a nullable
// key: that column is inserted as NULL and set by an UPDATE once both tables are loaded. A
// cycle with no nullable key is refused, naming its constraints.

const (
	dgSetMaxTables   = 200
	dgSetDefaultBase = 1000
	dgSetDefaultRate = 5
	dgSetUpdateChunk = 20_000
	dgSetParentKeys  = 1000
)

type dgSetTableReq struct {
	Schema  string        `json:"schema"`
	Table   string        `json:"table"`
	Rows    int64         `json:"rows,omitempty"`    // 0: proposed from the ratios
	Columns []dgColConfig `json:"columns,omitempty"` // generator overrides, as for one table
}

type dgSetRequest struct {
	Database string          `json:"database"`
	All      bool            `json:"all,omitempty"`    // every table in the database…
	Schema   string          `json:"schema,omitempty"` // …or in this schema
	Tables   []dgSetTableReq `json:"tables,omitempty"`
	// BaseRows is the row count of a table with no parent in the set; Ratio the rows per
	// parent row; Ratios overrides it per foreign key ("schema.table.constraint").
	BaseRows     int64              `json:"baseRows,omitempty"`
	Ratio        float64            `json:"ratio,omitempty"`
	Ratios       map[string]float64 `json:"ratios,omitempty"`
	Batch        int                `json:"batch,omitempty"`
	Threads      int                `json:"threads,omitempty"`
	Seed         int64              `json:"seed,omitempty"`
	StopOnError  bool               `json:"stopOnError,omitempty"`
	FKSampleSize int                `json:"fkSampleSize,omitempty"`
	AsOf         string             `json:"asOf,omitempty"`
}

type dgSetEdge struct {
	Constraint string   `json:"constraint"`
	Key        string   `json:"key"`    // schema.table.constraint: what Ratios is keyed by
	Parent     string   `json:"parent"` // schema.table
	Columns    []string `json:"columns"`
	Nullable   bool     `json:"nullable"`
	InSet      bool     `json:"inSet"`
	Ratio      float64  `json:"ratio,omitempty"`
	Deferred   bool     `json:"deferred,omitempty"` // set by an UPDATE after both tables are loaded
	fk         dgFK
}

type dgSetTablePlan struct {
	Schema   string      `json:"schema"`
	Table    string      `json:"table"`
	Existing int64       `json:"existing"`
	Rows     int64       `json:"rows"`
	Parents  []dgSetEdge `json:"parents"`
	Problem  string      `json:"problem,omitempty"`
	meta     dgTableMeta
	cols     []dgColConfig
}

func (t *dgSetTablePlan) key() string { return t.Schema + "." + t.Table }

type dgSetPlan struct {
	Database string            `json:"database"`
	Tables   []*dgSetTablePlan `json:"tables"` // in fill order
	Total    int64             `json:"total"`
	Refused  []string          `json:"refused,omitempty"` // the keys of a cycle that cannot be broken
	Warnings []string          `json:"warnings,omitempty"`
}

// ok reports whether the plan can run.
func (p *dgSetPlan) problem() string {
	if len(p.Refused) > 0 {
		return "these tables reference each other in a cycle with no nullable key, so neither can be filled first: " + strings.Join(p.Refused, "; ")
	}
	for _, t := range p.Tables {
		if t.Problem != "" {
			return t.Schema + "." + t.Table + ": " + t.Problem
		}
	}
	return ""
}

func (q *dgSetRequest) normalize() error {
	if !nameOK(q.Database) {
		return inputErr("a database is required")
	}
	if q.BaseRows == 0 {
		q.BaseRows = dgSetDefaultBase
	}
	if q.BaseRows < 1 || q.BaseRows > dgMaxRows {
		return inputErr("baseRows must be between 1 and %s", fmtInt(dgMaxRows))
	}
	if q.Ratio == 0 {
		q.Ratio = dgSetDefaultRate
	}
	if q.Ratio <= 0 || q.Ratio > 10_000 || math.IsNaN(q.Ratio) {
		return inputErr("ratio must be above 0 and at most 10,000")
	}
	for k, v := range q.Ratios {
		if v <= 0 || v > 10_000 || math.IsNaN(v) {
			return inputErr("ratio for %s must be above 0 and at most 10,000", k)
		}
	}
	if !q.All && len(q.Tables) == 0 {
		return inputErr("choose some tables, or all")
	}
	if len(q.Tables) > dgSetMaxTables {
		return inputErr("at most %d tables in one job", dgSetMaxTables)
	}
	for _, t := range q.Tables {
		if t.Rows < 0 || t.Rows > dgMaxRows {
			return inputErr("%s: rows must be between 1 and %s", t.Table, fmtInt(dgMaxRows))
		}
	}
	return nil
}

// orderSet puts the chosen tables in fill order, parents first, breaking each cycle at a
// nullable key (or recording it as refused), then sets the row counts that were not given:
// so many per parent row, the largest over the parents, or baseRows with no parent in the set.
func orderSet(p *dgSetPlan, sel []*dgSetTablePlan, baseRows int64) {
	// Parents first. When every table left waits on another, break the cycle at a nullable key.
	remaining := map[string]bool{}
	for _, t := range sel {
		remaining[t.key()] = true
	}
	blocked := func(t *dgSetTablePlan, e dgSetEdge) bool {
		return e.InSet && !e.Deferred && remaining[e.Parent] && e.Parent != t.key()
	}
	for len(remaining) > 0 {
		moved := false
		for _, t := range sel {
			if !remaining[t.key()] {
				continue
			}
			ready := true
			for _, e := range t.Parents {
				if blocked(t, e) {
					ready = false
					break
				}
			}
			if ready {
				p.Tables = append(p.Tables, t)
				delete(remaining, t.key())
				moved = true
			}
		}
		if moved {
			continue
		}
		broke := false
		for _, t := range sel {
			if !remaining[t.key()] {
				continue
			}
			for i := range t.Parents {
				if blocked(t, t.Parents[i]) && t.Parents[i].Nullable {
					t.Parents[i].Deferred = true
					broke = true
					p.Warnings = append(p.Warnings, fmt.Sprintf("%s.%s is left NULL during the load and set afterwards, to break the cycle through %s",
						t.key(), strings.Join(t.Parents[i].Columns, ", "), t.Parents[i].Constraint))
					break
				}
			}
			if broke {
				break
			}
		}
		if !broke {
			for _, t := range sel {
				if !remaining[t.key()] {
					continue
				}
				for _, e := range t.Parents {
					if blocked(t, e) {
						p.Refused = append(p.Refused, fmt.Sprintf("%s → %s (%s)", t.key(), e.Parent, e.Constraint))
					}
				}
				p.Tables = append(p.Tables, t)
			}
			break
		}
	}

	// Row counts, parents first: so many per parent row, the largest over the parents.
	rows := map[string]int64{}
	for _, t := range p.Tables {
		if t.Rows == 0 {
			n := float64(0)
			for _, e := range t.Parents {
				if e.InSet && !e.Deferred && e.Parent != t.key() {
					n = math.Max(n, math.Ceil(e.Ratio*float64(rows[e.Parent])))
				}
			}
			if n == 0 {
				n = float64(baseRows)
			}
			t.Rows = int64(math.Min(n, dgMaxRows))
		}
		rows[t.key()] = t.Rows
		p.Total += t.Rows
	}
}
