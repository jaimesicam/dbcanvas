package main

import (
	"regexp"
	"sort"
	"strings"
)

// Reading a statement: which tables it names, where its WHERE is, which columns it filters by.
// This is a reader of words outside quotes and brackets, not a parser. What it is not sure of it
// leaves out, and its callers then say what is not known.

// dexWord is a word of a statement outside quotes and comments. Depth counts brackets.
type dexWord struct {
	Up       string
	Pos, End int
	Depth    int
}

// dexBlank is the statement with its string literals and comments replaced by spaces, the same
// length, so positions still hold. Quoted identifiers stay.
func dexBlank(engine, s string) string {
	b := []byte(s)
	blank := func(from, to int) {
		for k := from; k < to && k < len(b); k++ {
			b[k] = ' '
		}
	}
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\'' || c == '"' || c == '`':
			j := i + 1
			for j < len(s) {
				if s[j] == '\\' && c != '`' && engine != dexPostgres {
					j += 2
					continue
				}
				if s[j] == c {
					if j+1 < len(s) && s[j+1] == c {
						j += 2
						continue
					}
					break
				}
				j++
			}
			j++
			if c == '\'' || c == '"' && engine == dexMySQL {
				blank(i, j)
			}
			i = j
		case strings.HasPrefix(s[i:], "--") || c == '#' && engine == dexMySQL:
			j := strings.IndexByte(s[i:], '\n')
			if j < 0 {
				j = len(s) - i
			}
			blank(i, i+j)
			i += j
		case strings.HasPrefix(s[i:], "/*"):
			j := strings.Index(s[i+2:], "*/")
			if j < 0 {
				j = len(s)
			} else {
				j += i + 4
			}
			blank(i, j)
			i = j
		case c == '$' && engine == dexPostgres:
			if j := strings.IndexByte(s[i+1:], '$'); j >= 0 && dexIsDollarTag(s[i+1:i+1+j]) {
				tag := s[i : i+j+2]
				if k := strings.Index(s[i+len(tag):], tag); k >= 0 {
					blank(i, i+2*len(tag)+k)
					i += 2*len(tag) + k
					continue
				}
			}
			i++
		default:
			i++
		}
	}
	return string(b)
}

func dexWords(blanked string) []dexWord {
	var out []dexWord
	depth := 0
	for i := 0; i < len(blanked); {
		c := blanked[i]
		switch {
		case c == '(':
			depth++
			i++
		case c == ')':
			depth--
			i++
		case c == '"' || c == '`': // a quoted identifier is never a keyword
			j := strings.IndexByte(blanked[i+1:], c)
			if j < 0 {
				return out
			}
			i += j + 2
		case dexWordByte(c):
			j := i
			for j < len(blanked) && dexWordByte(blanked[j]) {
				j++
			}
			out = append(out, dexWord{Up: strings.ToUpper(blanked[i:j]), Pos: i, End: j, Depth: depth})
			i = j
		default:
			i++
		}
	}
	return out
}

const dexIdentRe = "(?:`[^`]+`|\"[^\"]+\"|[\\w$]+)"

var (
	dexReTableRef = regexp.MustCompile(`(?is)^(?:ONLY\s+)?(` + dexIdentRe + `)(?:\s*\.\s*(` + dexIdentRe + `))?(?:\s+(?:AS\s+)?(` + dexIdentRe + `))?$`)
	// An operand of a comparison: the column, bare or qualified, then what it is compared by.
	dexReCond   = regexp.MustCompile(`(?is)(?:(` + dexIdentRe + `)\s*\.\s*)?(?:(` + dexIdentRe + `)\s*\.\s*)?(` + dexIdentRe + `)\s*(<=>|<>|!=|<=|>=|=|<|>|\bNOT\s+IN\b|\bIN\b|\bBETWEEN\b|\bLIKE\b|\bIS\s+NULL\b)`)
	dexReCondR  = regexp.MustCompile(`(?is)=\s*(?:(` + dexIdentRe + `)\s*\.\s*)(` + dexIdentRe + `)`)
	dexReOrder  = regexp.MustCompile(`(?is)^(?:(` + dexIdentRe + `)\s*\.\s*)?(` + dexIdentRe + `)(\s+DESC|\s+ASC)?$`)
	dexNotAlias = map[string]bool{"WHERE": true, "SET": true, "ON": true, "USING": true, "JOIN": true, "INNER": true, "LEFT": true, "RIGHT": true,
		"CROSS": true, "NATURAL": true, "FULL": true, "GROUP": true, "ORDER": true, "LIMIT": true, "HAVING": true, "UNION": true, "FOR": true,
		"USE": true, "FORCE": true, "IGNORE": true, "STRAIGHT_JOIN": true, "PARTITION": true, "VALUES": true, "SELECT": true, "WINDOW": true,
		"OFFSET": true, "FETCH": true, "RETURNING": true, "EXCEPT": true, "INTERSECT": true, "TABLESAMPLE": true, "AS": true}
)

func dexBare(ident string) string { return strings.Trim(ident, "`\"") }

// dexFold is an identifier as the server stores it: PostgreSQL folds an unquoted one.
func dexFold(engine, ident string) string {
	if engine == dexPostgres && !strings.HasPrefix(ident, `"`) {
		return strings.ToLower(ident)
	}
	return dexBare(ident)
}

// dexWrite is an UPDATE, DELETE or INSERT read far enough to find its rows again.
type dexWrite struct {
	Verb      string
	Ref       string // the target as written, with its alias: "shop.orders o"
	Schema    string
	Name      string
	Where     string // the condition, "" when there is none
	Tail      string // ORDER BY and LIMIT
	Single    bool   // one table and nothing joined to it: its rows can be read by the same WHERE
	Returning bool
	Select    bool // INSERT ... SELECT
}

func dexReadWrite(engine, stmt string) (w dexWrite, ok bool) {
	bl := dexBlank(engine, stmt)
	var top []dexWord
	for _, x := range dexWords(bl) {
		if x.Depth == 0 {
			top = append(top, x)
		}
	}
	if len(top) == 0 {
		return w, false
	}
	w.Verb = top[0].Up
	at := func(word string, from int) int {
		for i := from; i < len(top); i++ {
			if top[i].Up == word {
				return i
			}
		}
		return -1
	}
	from := 1
	for from < len(top) && (top[from].Up == "LOW_PRIORITY" || top[from].Up == "IGNORE" || top[from].Up == "QUICK" ||
		top[from].Up == "HIGH_PRIORITY" || top[from].Up == "DELAYED") {
		from++
	}
	where, ret := at("WHERE", from), at("RETURNING", from)
	w.Returning = ret >= 0
	end := len(stmt)
	if ret >= 0 {
		end = top[ret].Pos
	}
	first := func(def int, words ...string) int { // the first of the words after def, or the end
		p := end
		for _, x := range words {
			if i := at(x, from); i >= 0 && top[i].Pos > def && top[i].Pos < p {
				p = top[i].Pos
			}
		}
		return p
	}
	ref := ""
	w.Single = true
	switch w.Verb {
	case "UPDATE":
		set := at("SET", from)
		if set < 0 {
			return w, false
		}
		ref = stmt[top[from-1].End:top[set].Pos]
		if f := at("FROM", set); f >= 0 && (where < 0 || f < where) {
			w.Single = false
		}
	case "DELETE":
		if from >= len(top) || top[from].Up != "FROM" {
			return w, false // DELETE t FROM ...: several tables
		}
		ref = stmt[top[from].End:first(top[from].End, "USING", "WHERE", "ORDER", "LIMIT")]
		if u := at("USING", from); u >= 0 && (where < 0 || u < where) {
			w.Single = false
		}
	case "INSERT", "REPLACE":
		if from < len(top) && top[from].Up == "INTO" {
			from++
		}
		rest := stmt[top[from-1].End:]
		m := regexp.MustCompile(`(?is)^\s*(` + dexIdentRe + `(?:\s*\.\s*` + dexIdentRe + `)?)`).FindStringSubmatch(rest)
		if m == nil {
			return w, false
		}
		ref = m[1]
		for _, x := range dexWords(bl) {
			w.Select = w.Select || x.Up == "SELECT"
			if x.Up == "VALUES" && x.Depth == 0 && !w.Select {
				break
			}
		}
		where = -1
	default:
		return w, false
	}
	w.Ref = strings.TrimSpace(ref)
	m := dexReTableRef.FindStringSubmatch(w.Ref)
	if m == nil {
		return w, false
	}
	w.Name = dexFold(engine, m[1])
	if m[2] != "" {
		w.Schema, w.Name = w.Name, dexFold(engine, m[2])
	}
	if where >= 0 {
		stop := first(top[where].End, "ORDER", "LIMIT")
		w.Where = strings.TrimSpace(stmt[top[where].End:stop])
		w.Tail = strings.TrimSpace(stmt[stop:end])
	} else if w.Verb == "UPDATE" || w.Verb == "DELETE" {
		w.Tail = strings.TrimSpace(stmt[first(0, "ORDER", "LIMIT"):end])
	}
	return w, true
}

type dexTableRef struct {
	Schema, Name, Alias string
}

// dexTablesOf lists the tables a statement reads or writes, in order, without its CTEs.
func dexTablesOf(engine, stmt string) []dexTableRef {
	bl := dexBlank(engine, stmt)
	words := dexWords(bl)
	ctes := map[string]bool{}
	if len(words) > 0 && words[0].Up == "WITH" {
		for _, m := range regexp.MustCompile(`(?is)(`+dexIdentRe+`)\s*(?:\([^()]*\)\s*)?AS\s*(?:NOT\s+MATERIALIZED\s*|MATERIALIZED\s*)?\(`).FindAllStringSubmatch(bl, -1) {
			ctes[strings.ToLower(dexBare(m[1]))] = true
		}
	}
	head := regexp.MustCompile(`(?is)^[\s(]*(?:ONLY\s+|LATERAL\s+)?(` + dexIdentRe + `)(?:\s*\.\s*(` + dexIdentRe + `))?(\s*\()?(?:\s+(?:AS\s+)?(` + dexIdentRe + `))?`)
	var out []dexTableRef
	seen := map[dexTableRef]bool{}
	take := func(text string) {
		m := head.FindStringSubmatchIndex(text)
		if m == nil {
			return
		}
		g := func(i int) string {
			if m[2*i] < 0 {
				return ""
			}
			return text[m[2*i]:m[2*i+1]]
		}
		if g(3) != "" || strings.EqualFold(g(1), "SELECT") || strings.EqualFold(g(1), "VALUES") {
			return // a function, or a subquery whose own FROM is read by itself
		}
		t := dexTableRef{Name: dexFold(engine, g(1))}
		if g(2) != "" {
			t.Schema, t.Name = t.Name, dexFold(engine, g(2))
		}
		if al := g(4); al != "" && !dexNotAlias[strings.ToUpper(al)] {
			t.Alias = dexFold(engine, al)
		}
		if !(t.Schema == "" && ctes[strings.ToLower(t.Name)]) && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	for i, x := range words {
		switch {
		case x.Up == "JOIN" || x.Up == "STRAIGHT_JOIN" || x.Up == "INTO" && i > 0 || x.Up == "UPDATE" && i == 0:
			take(bl[x.End:])
		case x.Up == "FROM" && dexFromClause(words, i):
			take(bl[x.End:])
			// FROM a JOIN b ON ..., c: a comma at the clause's own depth is one more table.
			end := len(bl)
			for _, y := range words[i+1:] {
				if y.Depth <= x.Depth && (y.Depth < x.Depth || dexClauseEnd[y.Up]) {
					end = y.Pos
					break
				}
			}
			for p, depth := x.End, 0; p < end && depth >= 0; p++ {
				switch bl[p] {
				case '(':
					depth++
				case ')':
					depth--
				case ',':
					if depth == 0 {
						take(bl[p+1:])
					}
				}
			}
		}
	}
	return out
}

var dexClauseEnd = map[string]bool{"WHERE": true, "GROUP": true, "HAVING": true, "ORDER": true, "LIMIT": true, "UNION": true, "EXCEPT": true,
	"INTERSECT": true, "WINDOW": true, "RETURNING": true, "SET": true, "FOR": true, "OFFSET": true, "FETCH": true}

// dexFromClause tells a FROM that names tables from the one in EXTRACT(year FROM x) or
// IS DISTINCT FROM y: a SELECT or a DELETE stands before it at the same depth.
func dexFromClause(words []dexWord, i int) bool {
	if i > 0 && words[i-1].Up == "DISTINCT" {
		return false
	}
	for k := i - 1; k >= 0 && words[k].Depth >= words[i].Depth; k-- {
		if words[k].Depth == words[i].Depth && (words[k].Up == "SELECT" || words[k].Up == "DELETE" || words[k].Up == "UPDATE") {
			return true
		}
	}
	return false
}

// dexIndexIdea is one index worth trying.
type dexIndexIdea struct {
	Schema  string   `json:"schema,omitempty"`
	Table   string   `json:"table"`
	Columns []string `json:"columns"`
	Why     string   `json:"why"`
	Rows    int64    `json:"rows,omitempty"`
	Bytes   int64    `json:"bytes,omitempty"`
	Scanned bool     `json:"scanned,omitempty"` // the plan reads this table whole today
}

// dexSuggestIndexes reads the statement's conditions against the tables' columns: the columns
// compared for equality first, then one range, or the order when there is no range. An idea whose
// columns already lead an index is left out.
func dexSuggestIndexes(engine, stmt string, refs []dexTableRef, details []dexObjectDetail) []dexIndexIdea {
	bl := dexBlank(engine, stmt)
	has := func(i int, col string) bool {
		for _, c := range details[i].Columns {
			if strings.EqualFold(c.Name, col) {
				return true
			}
		}
		return false
	}
	owner := func(qual, col string) int {
		found := -1
		for i, r := range refs {
			if qual != "" {
				if strings.EqualFold(r.Alias, qual) || r.Alias == "" && strings.EqualFold(r.Name, qual) {
					if has(i, col) {
						return i
					}
				}
				continue
			}
			if has(i, col) {
				if found >= 0 {
					return -1 // in two of the tables: not known which
				}
				found = i
			}
		}
		return found
	}
	eq := make([][]string, len(refs))
	rng := make([][]string, len(refs))
	add := func(list *[]string, col string) {
		for _, c := range *list {
			if strings.EqualFold(c, col) {
				return
			}
		}
		*list = append(*list, col)
	}
	// Conditions only: a SET list and a SELECT list also hold "a = 1".
	var conds []string
	words := dexWords(bl)
	for i, x := range words {
		if x.Up != "WHERE" && x.Up != "ON" {
			continue
		}
		end := len(bl)
		for _, y := range words[i+1:] {
			if y.Depth < x.Depth || y.Depth == x.Depth && (y.Up == "GROUP" || y.Up == "ORDER" || y.Up == "LIMIT" || y.Up == "WHERE" || y.Up == "HAVING" || y.Up == "RETURNING" || y.Up == "UNION" || y.Up == "SET") {
				end = y.Pos
				break
			}
		}
		conds = append(conds, bl[x.End:end])
	}
	for _, c := range conds {
		for _, m := range dexReCond.FindAllStringSubmatch(c, -1) {
			qual := m[2]
			if qual == "" {
				qual = m[1]
			}
			col := dexFold(engine, m[3])
			i := owner(dexFold(engine, qual), col)
			if i < 0 {
				continue
			}
			switch op := strings.ToUpper(strings.Join(strings.Fields(m[4]), " ")); op {
			case "=", "<=>", "IN", "IS NULL":
				add(&eq[i], col)
			case "<>", "!=", "NOT IN":
			default:
				add(&rng[i], col)
			}
		}
		for _, m := range dexReCondR.FindAllStringSubmatch(c, -1) {
			if i := owner(dexFold(engine, m[1]), dexFold(engine, m[2])); i >= 0 {
				add(&eq[i], dexFold(engine, m[2]))
			}
		}
	}
	order := make([][]string, len(refs))
	for i, x := range words {
		if x.Up != "ORDER" || x.Depth != 0 || i+1 >= len(words) || words[i+1].Up != "BY" {
			continue
		}
		end := len(bl)
		for _, y := range words[i+2:] {
			if y.Depth == 0 && (y.Up == "LIMIT" || y.Up == "OFFSET" || y.Up == "FOR" || y.Up == "FETCH") {
				end = y.Pos
				break
			}
		}
		at := -1
		for _, item := range strings.Split(strings.TrimRight(bl[words[i+1].End:end], "; \n\t"), ",") {
			m := dexReOrder.FindStringSubmatch(strings.TrimSpace(item))
			if m == nil {
				break
			}
			col := dexFold(engine, m[2])
			o := owner(dexFold(engine, m[1]), col)
			if o < 0 || at >= 0 && o != at {
				break
			}
			at = o
			if strings.EqualFold(strings.TrimSpace(m[3]), "DESC") {
				col += " DESC"
			}
			order[o] = append(order[o], col)
		}
		// One direction throughout can be read backwards from a plain index.
		if at >= 0 {
			desc := 0
			for _, c := range order[at] {
				if strings.HasSuffix(c, " DESC") {
					desc++
				}
			}
			if desc == len(order[at]) {
				for k := range order[at] {
					order[at][k] = strings.TrimSuffix(order[at][k], " DESC")
				}
			}
		}
	}
	var out []dexIndexIdea
	for i, r := range refs {
		idea := func(why string, cols []string) {
			var uniq []string
			for _, c := range cols {
				if !strings.HasSuffix(c, " DESC") || !dexInFold(uniq, strings.TrimSuffix(c, " DESC")) {
					add(&uniq, c)
				}
			}
			if len(uniq) == 0 || dexIndexed(details[i], uniq) {
				return
			}
			for _, o := range out {
				if o.Table == r.Name && o.Schema == r.Schema && strings.EqualFold(strings.Join(o.Columns, ","), strings.Join(uniq, ",")) {
					return
				}
			}
			x := dexIndexIdea{Schema: r.Schema, Table: r.Name, Columns: uniq, Why: why}
			if details[i].RowEstimate != nil {
				x.Rows = *details[i].RowEstimate
			}
			if details[i].Bytes != nil {
				x.Bytes = *details[i].Bytes
			}
			out = append(out, x)
		}
		if len(rng[i]) > 0 {
			idea("the columns compared for equality, then the range", append(append([]string{}, eq[i]...), rng[i][0]))
		}
		if len(order[i]) > 0 {
			idea("the columns compared for equality, then the order", append(append([]string{}, eq[i]...), order[i]...))
		}
		if len(rng[i]) == 0 && len(order[i]) == 0 {
			idea("the columns compared for equality", eq[i])
		}
	}
	return out
}

func dexInFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

// dexIndexed: some index already starts with these columns. The order among them is not compared
// for the equality part, which any order serves.
func dexIndexed(d dexObjectDetail, cols []string) bool {
	norm := func(l []string) string {
		c := append([]string{}, l...)
		for i := range c {
			c[i] = strings.ToLower(dexBare(strings.TrimSpace(c[i])))
		}
		sort.Strings(c)
		return strings.Join(c, ",")
	}
	lists := [][]string{d.PrimaryKey}
	for _, ix := range d.Indexes {
		if ix.Partial == "" {
			lists = append(lists, ix.Columns)
		}
	}
	for _, l := range lists {
		if len(l) >= len(cols) && norm(l[:len(cols)]) == norm(cols) {
			return true
		}
	}
	return false
}
