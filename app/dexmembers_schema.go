package main

// Database Explorer — Across members: the definitions in a database, or of one table, side by side.
//
// Each member is read as the Schema page's comparison reads a side (dexcompare.go), so the two agree
// on what is the same. An object is a row, and so is each of its columns, indexes, options and the
// rest. Two members differ in a row when their definitions do without what versions merely spell
// differently; the page shows the definitions as the servers write them.

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

const (
	dexSchemaBase  = "the database"
	dexSchemaText  = "definition"
	dexSchemaOrder = "column order"
	dexSchemaNot   = "could not be read"
)

// dexSchemaAt is what a row is about, and how its cell reads.
type dexSchemaAt struct {
	objKind, obj, kind string
	def, full          string // full says more, for two that read the same and are not
}

type dexSchemaKey struct{ name, sub string }

// dexSchemaMember is one member's definitions. Its facts hold what is compared, at what is shown.
type dexSchemaMember struct {
	side  *dexCmpSide
	facts []dexFact
	at    map[dexSchemaKey]dexSchemaAt
}

func dexReadSchema(ctx context.Context, ad dexAdapter, t dexTarget, db, schema, table string) (m dexSchemaMember, err error) {
	if t.Conn.Engine == dexValkey {
		return m, fmt.Errorf("Valkey has no schema to compare. Its keys are under Keys")
	}
	m.side, err = dexCmpReadSide(ctx, ad, &dexCmpSide{Connection: t.Conn.Label, Engine: t.Conn.Engine, Database: db, Schema: schema, only: table, max: dexCmpMaxMembers})
	if err == nil {
		m.line()
	}
	return m, err
}

func (m *dexSchemaMember) line() {
	m.at = map[dexSchemaKey]dexSchemaAt{}
	add := func(name, sub, norm string, x dexSchemaAt) {
		if x.def == "" {
			x.def = norm
		}
		x.def, x.full = dexMaskSecrets(x.def), dexMaskSecrets(x.full)
		m.facts = append(m.facts, dexFact{Name: name, Sub: sub, Val: norm})
		m.at[dexSchemaKey{name, sub}] = x
	}
	for _, it := range m.side.options {
		add(dexSchemaBase, strings.ToLower(it.Name), it.Norm, dexSchemaAt{kind: it.Kind, def: it.Def})
	}
	for _, o := range m.side.objs {
		x := dexSchemaAt{objKind: o.Kind, obj: o.Name}
		name, under := o.Kind+" "+o.Name, ""
		switch o.Kind {
		case "table", "foreign table", "collection", "view", "matview":
			name = o.Name
			kind := map[string]string{"matview": "materialized view"}[o.Kind]
			add(name, "", firstNonEmpty(kind, o.Kind), x)
			if o.Norm != "" {
				x.def = o.Def
				add(name, dexSchemaText, o.Norm, x)
			}
		case "trigger", "rule", "statistics": // a part of its table
			name, under = o.Table, o.Kind+" "+o.Base
			x.def = o.Def
			add(name, under, o.Norm, x)
			under += ", "
		default:
			x.def = o.Def
			add(name, "", o.Norm, x)
		}
		x.def = ""
		for _, it := range o.Items {
			norm, def := it.Norm, it.Def
			if it.Parts["invalid"] != "" {
				norm, def = norm+" (not valid)", def+" (not valid)"
			}
			x.kind, x.def, x.full = it.Kind, def, it.Parts["full"]
			add(name, under+strings.TrimSpace(it.Kind+" "+it.Name), norm, x)
		}
		if cols := dexCmpColumns(o.Items); len(cols) > 0 {
			x.kind, x.def, x.full = "column", "", ""
			add(name, dexSchemaOrder, strings.Join(cols, "\x00"), x)
		}
	}
}

func (m dexSchemaMember) unread(x dexSchemaAt) bool {
	return m.side.skipped(x.objKind, x.obj) || x.kind != "" && m.side.skipped(x.kind, x.obj)
}

// dexSchemaRows finishes the rows of the members' facts: what a member could not read is not missing
// there, a column more or less is not another order of the rest, and the cells get the definitions.
// It returns the objects that are not the same everywhere, or not known to be.
func dexSchemaRows(rows []dexRow, ms []dexSchemaMember, ok []bool) (apart map[string]bool) {
	apart = map[string]bool{}
	for j := range rows {
		r := &rows[j]
		k := dexSchemaKey{r.Name, r.Sub}
		var x dexSchemaAt
		for i := range ms {
			if r.Cells[i] != nil {
				x = ms[i].at[k]
				break
			}
		}
		read := append([]bool{}, ok...)
		for i := range ms {
			if ok[i] && r.Cells[i] == nil && ms[i].unread(x) {
				read[i], apart[r.Name] = false, true
			}
		}
		if r.Sub == dexSchemaOrder {
			dexSchemaCommon(r.Cells)
			for i := range read { // no table, or none of its columns: nothing to put in order
				read[i] = read[i] && r.Cells[i] != nil
			}
		}
		if r.Differs = dexCellsDiffer(r.Cells, read); r.Differs {
			r.Odd = dexOdd(r.Cells, read)
			apart[r.Name] = true
		} else {
			r.Odd = nil
		}
		if r.Sub != dexSchemaOrder {
			dexSchemaShow(r, ms, k)
		}
		for i := range ms {
			if ok[i] && !read[i] && r.Cells[i] == nil && r.Sub != dexSchemaOrder {
				not := dexSchemaNot
				r.Cells[i] = &not
			}
		}
	}
	return apart
}

// dexSchemaShow puts the definitions in the cells.
func dexSchemaShow(r *dexRow, ms []dexSchemaMember, k dexSchemaKey) {
	fill := func(full bool) (alike bool) {
		var first *string
		alike = true
		for i, c := range r.Cells {
			if c == nil {
				alike = alike && first == nil
				continue
			}
			v := ms[i].at[k].def
			if full && ms[i].at[k].full != "" {
				v = ms[i].at[k].full
			}
			alike = alike && (first == nil || *first == v)
			first, r.Cells[i] = &v, &v
		}
		return alike && first != nil
	}
	missing := false
	for _, c := range r.Cells {
		missing = missing || c == nil
	}
	if fill(false) && r.Differs && !missing && fill(true) {
		r.Reading = "They read the same here: what differs is hidden, such as a password."
	}
}

// dexSchemaCommon leaves in each list of columns those that every table has.
func dexSchemaCommon(cells []*string) {
	n, tables := map[string]int{}, 0
	for _, c := range cells {
		if c == nil {
			continue
		}
		tables++
		for _, col := range strings.Split(*c, "\x00") {
			n[col]++
		}
	}
	for i, c := range cells {
		if c == nil {
			continue
		}
		var kept []string
		for _, col := range strings.Split(*c, "\x00") {
			if n[col] == tables {
				kept = append(kept, col)
			}
		}
		v := strings.Join(kept, ", ")
		cells[i] = &v
	}
}

// dexCollapse keeps one row for a table that is missing on a member: its columns are missing too,
// and saying so for each hides what else differs.
func dexCollapse(rows []dexRow) []dexRow {
	gone := map[string]bool{}
	for _, r := range rows {
		if r.Sub != "" {
			continue
		}
		for _, c := range r.Cells {
			if c == nil && r.Differs {
				gone[r.Name] = true
			}
		}
	}
	out := rows[:0]
	for _, r := range rows {
		if r.Sub == "" || !gone[r.Name] {
			out = append(out, r)
		}
	}
	return out
}

// GET /api/dbexplorer/connections/{cid}/members/schema?database=&schema=&name=
func (a *App) handleDexMembersSchema(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	db, schema, table := q.Get("database"), q.Get("schema"), q.Get("name")
	a.dexMembersTable(w, r, 180, func(ctx context.Context, c dexCluster) (dexTable, error) {
		if db == "" {
			return dexTable{}, fmt.Errorf("pick a database first")
		}
		if s, n, ok := strings.Cut(table, "."); ok && schema == "" && c.Engine == dexPostgres {
			schema, table = s, n
		}
		c.dataMembers()
		ms, at := make([]dexSchemaMember, len(c.Members)), map[string]int{}
		for i, m := range c.Members {
			at[m.ID] = i
		}
		t := a.dexCompare(ctx, c, 150*time.Second, func(ctx context.Context, t dexTarget, ad dexAdapter) ([]dexFact, error) {
			m, err := dexReadSchema(ctx, ad, t, db, schema, table)
			ms[at[t.Conn.ID]] = m
			return m.facts, err
		})
		ok := make([]bool, len(ms))
		for i := range ms {
			ok[i] = t.Cluster.Members[i].Error == nil && ms[i].side != nil
		}
		all := map[string]bool{}
		for _, r := range t.Rows {
			all[r.Name] = true
		}
		delete(all, dexSchemaBase)
		apart := dexSchemaRows(t.Rows, ms, ok)
		t.Rows = dexCollapse(t.Rows)
		t.onlyDiffering()
		delete(apart, dexSchemaBase)
		t.Same = len(all) - len(apart)
		// The tables first, then what stands beside them.
		beside := func(n string) bool { return dexSchemaBeside(ms, n) }
		sort.SliceStable(t.Rows, func(i, j int) bool {
			if a, b := beside(t.Rows[i].Name), beside(t.Rows[j].Name); a != b {
				return b
			}
			return t.Rows[i].Name < t.Rows[j].Name
		})
		t.Note = dexSchemaSaid(c, ms, ok)
		return t, nil
	})
}

// dexSchemaBeside says that a row's name is not that of a table or a view.
func dexSchemaBeside(ms []dexSchemaMember, name string) bool {
	for _, m := range ms {
		if x, ok := m.at[dexSchemaKey{name, ""}]; ok {
			return x.obj != name
		}
	}
	return true
}

// dexSchemaSaid is what the members' readers had to say, each thing once.
func dexSchemaSaid(c dexCluster, ms []dexSchemaMember, ok []bool) string {
	var out []string
	seen := map[string]bool{}
	for i, m := range ms {
		if !ok[i] {
			continue
		}
		for _, n := range m.side.notes {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	if c.Sharded {
		out = append([]string{"A collection that is not sharded lives on one shard only, so missing from the others is normal."}, out...)
	}
	return strings.Join(out, " ")
}
