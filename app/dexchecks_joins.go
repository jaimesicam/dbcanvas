package main

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
)

// The check for joined columns of different character sets or collations.
//
// Which columns are joined is read from the statements the server has run (the digests of
// performance_schema), so a pair found here is one that a statement compares, not two columns that
// happen to share a name. A digest keeps names and drops values, and is cut at 1,024 bytes.

const dexJoinDigests = 2000 // the statements read, the most run first

type dexJoinCol struct{ schema, table, column string }

// dexJoinWords splits a digest into names (without their quotes, and marked), words and signs.
type dexJoinWord struct {
	text string
	name bool
}

func dexJoinSplit(s string) []dexJoinWord {
	var out []dexJoinWord
	for i := 0; i < len(s); {
		switch c := s[i]; {
		case c == ' ' || c == '\n' || c == '\t' || c == '\r':
			i++
		case c == '`':
			j := i + 1
			var b strings.Builder
			for j < len(s) {
				if s[j] == '`' {
					if j+1 < len(s) && s[j+1] == '`' {
						j++
					} else {
						break
					}
				}
				b.WriteByte(s[j])
				j++
			}
			if j >= len(s) {
				return out // cut in the middle of a name
			}
			out, i = append(out, dexJoinWord{b.String(), true}), j+1
		case dexJoinLetter(c):
			j := i
			for j < len(s) && dexJoinLetter(s[j]) {
				j++
			}
			out, i = append(out, dexJoinWord{strings.ToUpper(s[i:j]), false}), j
		default:
			j := i + 1
			if strings.IndexByte("<>!=", c) >= 0 {
				for j < len(s) && strings.IndexByte("<>=", s[j]) >= 0 {
					j++
				}
			}
			out, i = append(out, dexJoinWord{s[i:j], false}), j
		}
	}
	return out
}

func dexJoinLetter(c byte) bool {
	return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// dexJoinEnds are the words after which a FROM has no more tables at its level.
var dexJoinEnds = map[string]bool{"WHERE": true, "GROUP": true, "HAVING": true, "ORDER": true, "LIMIT": true, "SET": true, "SELECT": true, "UNION": true, "FOR": true, "VALUES": true, "INTO": true, "WINDOW": true}

// dexJoinsOf reads the pairs of columns a statement compares with = between two tables, by ON,
// WHERE or USING. has says whether a table has a column. A name that could be two is left out: a
// pair that is not certain is not reported.
func dexJoinsOf(digest, schema string, has func(schema, table, column string) bool) [][2]dexJoinCol {
	w := dexJoinSplit(digest)
	at := func(i int, s string) bool { return i >= 0 && i < len(w) && !w[i].name && w[i].text == s }
	name := func(i int) bool { return i >= 0 && i < len(w) && w[i].name }
	type table struct{ schema, name string }
	alias, twice := map[string]table{}, map[string]bool{}
	var tables []table
	put := func(as string, t table) {
		as = strings.ToLower(as)
		if have, ok := alias[as]; ok && have != t {
			twice[as] = true
		}
		alias[as] = t
	}
	type use struct {
		last int // tables[:last] were named before
		cols []string
	}
	var using []use
	in, want := []bool{false}, false // for each open bracket: inside a list of tables
	for i := 0; i < len(w); i++ {
		top := len(in) - 1
		switch x := w[i]; {
		case at(i, "("):
			in = append(in, want)
		case at(i, ")"):
			if want = false; top > 0 {
				in = in[:top]
			}
		case !x.name && (x.text == "FROM" || x.text == "UPDATE" || x.text == "JOIN" || x.text == "STRAIGHT_JOIN"):
			in[top], want = true, true
		case at(i, ",") && in[top]:
			want = true
		case !x.name && dexJoinEnds[x.text]:
			in[top], want = false, false
		case at(i, "USING") && at(i+1, "("):
			u := use{last: len(tables)}
			for i += 2; i < len(w) && !at(i, ")"); i++ {
				if w[i].text != "," {
					u.cols = append(u.cols, w[i].text)
				}
			}
			using = append(using, u)
		case want && x.name:
			t := table{schema, x.text}
			if at(i+1, ".") && name(i+2) {
				t = table{x.text, w[i+2].text}
				i += 2
			}
			tables = append(tables, t)
			put(t.name, t)
			if at(i+1, "AS") {
				i++
			}
			if name(i + 1) {
				i++
				put(w[i].text, t)
			}
			want = false
		}
	}
	// column reads the name at i, and gives the word after it.
	column := func(i int) (c dexJoinCol, next int, ok bool) {
		var parts []string
		for name(i) {
			parts = append(parts, w[i].text)
			if i++; !at(i, ".") {
				break
			}
			i++
		}
		switch len(parts) {
		case 1:
			seen := map[table]bool{}
			for _, t := range tables {
				if !seen[t] && has(t.schema, t.name, parts[0]) {
					seen[t], c = true, dexJoinCol{t.schema, t.name, parts[0]}
				}
			}
			return c, i, len(seen) == 1
		case 2:
			as := strings.ToLower(parts[0])
			t, known := alias[as]
			return dexJoinCol{t.schema, t.name, parts[1]}, i, known && !twice[as]
		case 3:
			return dexJoinCol{parts[0], parts[1], parts[2]}, i, true
		}
		return c, i, false
	}
	var out [][2]dexJoinCol
	for i := range w {
		// A name, =, a name: neither a part of a longer name nor of a sum.
		if !name(i) || at(i-1, ".") || i > 0 && !w[i-1].name && strings.Contains("+-*/%", w[i-1].text) {
			continue
		}
		a, j, okA := column(i)
		if !okA || !at(j, "=") || !name(j+1) {
			continue
		}
		b, k, okB := column(j + 1)
		if okB && (k >= len(w) || w[k].name || !strings.Contains("+-*/%(", w[k].text)) {
			out = append(out, [2]dexJoinCol{a, b})
		}
	}
	for _, u := range using {
		if u.last < 2 {
			continue
		}
		for _, c := range u.cols {
			right := tables[u.last-1]
			for _, left := range tables[:u.last-1] {
				if has(left.schema, left.name, c) && has(right.schema, right.name, c) {
					out = append(out, [2]dexJoinCol{{left.schema, left.name, c}, {right.schema, right.name, c}})
				}
			}
		}
	}
	return out
}

func dexMySQLJoinedCollations(ctx context.Context, ad dexAdapter, database string) (dexResultSet, error) {
	out := dexTableSet("database_name", "table_name", "column_name", "collation_name", "joined_with", "other_collation", "runs:integer", "finding", "statement")
	m, ok := ad.(*dexMySQLAdapter)
	if !ok {
		return out, fmt.Errorf("this check is for MySQL")
	}
	var on sql.NullString
	if err := m.db.QueryRowContext(ctx, "SELECT @@performance_schema").Scan(&on); err != nil {
		return out, dexMySQLError(err, ctx)
	}
	if on.String != "1" {
		return out, dexStageErr(dexMySQL, "DBX_CHECK", "performance_schema is off on this server, so which columns its statements join is not recorded")
	}
	// Every column with a collation, of the databases that are not the server's own.
	coll := map[string]string{}
	key := func(c dexJoinCol) string { return strings.ToLower(c.schema + "\x00" + c.table + "\x00" + c.column) }
	real, cols := map[string]dexJoinCol{}, map[string]bool{}
	rows, err := m.db.QueryContext(ctx, `SELECT /* dbcanvas-dex */ TABLE_SCHEMA, TABLE_NAME, COLUMN_NAME, COALESCE(COLLATION_NAME, '') FROM information_schema.COLUMNS
WHERE TABLE_SCHEMA NOT IN ('mysql', 'information_schema', 'performance_schema', 'sys')`)
	if err != nil {
		return out, dexMySQLError(err, ctx)
	}
	defer rows.Close()
	for rows.Next() {
		var c dexJoinCol
		var l string
		if err := rows.Scan(&c.schema, &c.table, &c.column, &l); err != nil {
			return out, dexMySQLError(err, ctx)
		}
		k := key(c)
		cols[k], coll[k], real[k] = true, l, c
	}
	if err := rows.Err(); err != nil {
		return out, dexMySQLError(err, ctx)
	}
	has := func(s, t, c string) bool { return cols[key(dexJoinCol{s, t, c})] }

	digests, err := m.db.QueryContext(ctx, fmt.Sprintf(`SELECT /* dbcanvas-dex */ COALESCE(SCHEMA_NAME, ''), DIGEST_TEXT, COUNT_STAR FROM performance_schema.events_statements_summary_by_digest
WHERE DIGEST_TEXT LIKE '%%FROM%%=%%' OR DIGEST_TEXT LIKE 'UPDATE%%=%%' ORDER BY COUNT_STAR DESC LIMIT %d`, dexJoinDigests))
	if err != nil {
		return out, dexMySQLError(err, ctx)
	}
	defer digests.Close()
	type pair struct {
		a, b dexJoinCol
		runs int64
		text string
	}
	found, order := map[string]*pair{}, []string{}
	only, _ := ctx.Value(dexNoteOnly{}).(string)
	for digests.Next() {
		var schema, text string
		var runs int64
		if err := digests.Scan(&schema, &text, &runs); err != nil {
			return out, dexMySQLError(err, ctx)
		}
		mine := map[string]bool{}
		for _, j := range dexJoinsOf(text, schema, has) {
			a, b := key(j[0]), key(j[1])
			if a == b || coll[a] == "" || coll[b] == "" || coll[a] == coll[b] {
				continue
			}
			ca, cb := real[a], real[b]
			// First the one that is converted: the narrower character set, else the one asked about.
			if dexJoinWide(coll[a]) && !dexJoinWide(coll[b]) || dexJoinWide(coll[a]) == dexJoinWide(coll[b]) && b < a {
				ca, cb = cb, ca
			}
			if only != "" && ca.table != only {
				ca, cb = cb, ca
			}
			if only != "" && ca.table != only || database != "" && ca.schema != database && cb.schema != database {
				continue
			}
			if database != "" && ca.schema != database {
				ca, cb = cb, ca
			}
			k := key(ca) + "\x01" + key(cb)
			if mine[k] {
				continue
			}
			mine[k] = true
			if p := found[k]; p != nil {
				p.runs += runs
				continue
			}
			found[k] = &pair{ca, cb, runs, text}
			order = append(order, k)
		}
	}
	if err := digests.Err(); err != nil {
		return out, dexMySQLError(err, ctx)
	}
	sort.SliceStable(order, func(i, j int) bool { return found[order[i]].runs > found[order[j]].runs })
	for _, k := range order {
		p := found[k]
		with := p.b.table + "." + p.b.column
		if p.b.schema != p.a.schema {
			with = p.b.schema + "." + with
		}
		la, lb := coll[key(p.a)], coll[key(p.b)]
		times := fmt.Sprintf("%d times", p.runs)
		if p.runs == 1 {
			times = "once"
		}
		out.Rows = append(out.Rows, []any{p.a.schema, p.a.table, p.a.column, la, with, lb, p.runs,
			fmt.Sprintf("%s.%s is %s and is joined with %s, which is %s. Done %s so far.", p.a.table, p.a.column, la, with, lb, times), dexCut(p.text, 600)})
	}
	out.RowCount = len(out.Rows)
	return out, nil
}

// dexJoinWide: a collation of utf8mb4, to which the other side of a comparison is converted.
func dexJoinWide(collation string) bool { return strings.HasPrefix(collation, "utf8mb4") }
