package main

// Schema compare, the MySQL family. A table is read from SHOW CREATE TABLE, whose lines are
// already what ALTER TABLE takes, on every version and on MariaDB; the information schema would
// have to be put back together differently for each.

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

// dexMyShow runs SHOW CREATE for many objects, a few dozen to a round trip, and returns the text
// by name. An object that cannot be shown is left out and named in a note.
func dexMyShow(ctx context.Context, ad dexAdapter, s *dexCmpSide, what string, names []string) map[string]string {
	out := map[string]string{}
	var failed []string
	for i := 0; i < len(names); {
		end := min(i+40, len(names))
		var b strings.Builder
		for _, n := range names[i:end] {
			fmt.Fprintf(&b, "SHOW CREATE %s %s.%s /* dbcanvas-dex */;\n", what, dexQuoteIdent(dexMySQL, s.Database), dexQuoteIdent(dexMySQL, n))
		}
		res, err := ad.Query(ctx, dexQueryRequest{SQL: b.String()})
		if err != nil {
			s.notes = append(s.notes, what+" definitions could not be read: "+err.Error())
			return out
		}
		for k, set := range res.Sets {
			for _, r := range dexCatRows(set) {
				for c, v := range r {
					if strings.HasPrefix(c, "create ") || c == "sql original statement" {
						if t := dexCatStr(v); t != "" {
							out[names[i+k]] = strings.ReplaceAll(t, "\r\n", "\n")
						}
					}
				}
			}
			if out[names[i+k]] == "" {
				failed = append(failed, names[i+k])
			}
		}
		i += len(res.Sets)
		if res.Error != nil {
			// The statements before the one that failed have their sets: go on after it.
			if ctx.Err() != nil || len(names) <= i {
				break
			}
			failed = append(failed, names[i])
			i++
		} else if len(res.Sets) == 0 {
			break
		}
	}
	if len(failed) > 0 {
		n := len(failed)
		if n > 5 {
			failed = append(failed[:5], "…")
		}
		s.notes = append(s.notes, fmt.Sprintf("On %s, %d %s definitions could not be read and are left out: %s.", s.Connection, n, strings.ToLower(what), strings.Join(failed, ", ")))
	}
	return out
}

var (
	dexMyWidth      = regexp.MustCompile(`(?i)\b(smallint|mediumint|int|bigint|tinyint|year)\((\d+)\)( unsigned)?( zerofill)?`)
	dexMyVerComment = regexp.MustCompile(`(?s)/\*[M]?!\d* ?(.*?) ?\*/`)
	dexMyNow        = regexp.MustCompile(`(?i)\bcurrent_timestamp\(\)`)
	dexMyNumDef     = regexp.MustCompile(`DEFAULT '(-?\d+(?:\.\d+)?)'`)
	dexMyCharset    = regexp.MustCompile(` (?:CHARACTER SET|COLLATE) [A-Za-z0-9_]+`)
	dexMyDefiner    = regexp.MustCompile("(?i)\\bDEFINER\\s*=\\s*(?:`(?:[^`]|``)*`|'[^']*'|[^\\s@]+)(?:@(?:`(?:[^`]|``)*`|'[^']*'|\\S+))? ?")
	dexMyOption     = regexp.MustCompile("(?:DEFAULT )?([A-Z_]+)=((?:'(?:[^'\\\\]|''|\\\\.)*')|\\((?:[^)]*)\\)|[^\\s,]+)")
	dexMyColName    = regexp.MustCompile("^`((?:[^`]|``)+)` ")
	dexMyKeyName    = regexp.MustCompile("^((?:UNIQUE |FULLTEXT |SPATIAL |VECTOR )?KEY|CONSTRAINT) `((?:[^`]|``)+)` ")
	dexMyColType    = regexp.MustCompile("^[a-zA-Z]+(?: precision)?(?:\\((?:[^()']|'(?:[^'\\\\]|''|\\\\.)*')*\\))?(?: unsigned)?(?: zerofill)?")
	dexMyUtf8Name   = regexp.MustCompile(`\butf8mb3(_|\b)`)
)

// dexMyNorm takes out what versions spell differently and mean the same.
func dexMyNorm(s string) string {
	s = dexMyVerComment.ReplaceAllString(s, "$1")
	s = dexMyWidth.ReplaceAllStringFunc(s, func(m string) string {
		g := dexMyWidth.FindStringSubmatch(m)
		if g[4] != "" || (strings.EqualFold(g[1], "tinyint") && g[2] == "1") {
			return m
		}
		return g[1] + g[3]
	})
	s = dexMyNow.ReplaceAllString(s, "CURRENT_TIMESTAMP")
	s = dexMyNumDef.ReplaceAllString(s, "DEFAULT $1")
	s = strings.ReplaceAll(s, " USING BTREE", "")
	return dexMyUtf8Name.ReplaceAllString(s, "utf8$1")
}

func dexMyCharsetOf(collation string) string {
	if i := strings.IndexByte(collation, '_'); i > 0 {
		return collation[:i]
	}
	return collation
}

// dexMyParseTable reads a SHOW CREATE TABLE into items. collate is each column's own collation,
// which the text leaves out where it is the table's default.
func dexMyParseTable(ddl, tableCollation string, collate map[string]string) ([]dexCmpItem, string) {
	var items []dexCmpItem
	lines := strings.Split(ddl, "\n")
	end := len(lines)
	for i, ln := range lines[1:] {
		if strings.HasPrefix(ln, ")") {
			end = i + 1
			break
		}
		def := strings.TrimSuffix(strings.TrimSpace(ln), ",")
		if m := dexMyColName.FindStringSubmatch(def); m != nil {
			name := strings.ReplaceAll(m[1], "``", "`")
			rest := def[len(m[0]):]
			it := dexCmpItem{Kind: "column", Name: name, Def: def}
			norm := dexMyNorm(rest)
			if c := collate[name]; c != "" {
				ty := dexMyColType.FindString(rest)
				tail := dexMyCharset.ReplaceAllString(rest[len(ty):], "")
				norm = dexMyNorm(ty + " COLLATE " + c + tail)
				it.Parts = map[string]string{"full": m[0] + ty + " CHARACTER SET " + dexMyCharsetOf(c) + " COLLATE " + c + tail}
				if c != tableCollation && !strings.Contains(def, "COLLATE "+c) {
					it.Def = it.Parts["full"]
				}
			}
			it.Norm = norm
			items = append(items, it)
			continue
		}
		if strings.HasPrefix(def, "PRIMARY KEY") {
			items = append(items, dexCmpItem{Kind: "index", Name: "PRIMARY", Def: def, Norm: dexMyNorm(def)})
			continue
		}
		it := dexCmpItem{Kind: "constraint", Name: def, Def: def, Norm: dexMyNorm(def)}
		if m := dexMyKeyName.FindStringSubmatch(def); m != nil {
			it.Name = strings.ReplaceAll(m[2], "``", "`")
			it.Parts = map[string]string{"body": dexMyNorm(m[1] + " " + def[len(m[0]):])}
			if m[1] != "CONSTRAINT" {
				it.Kind = "index"
			} else if strings.HasPrefix(def[len(m[0]):], "FOREIGN KEY") {
				it.Kind = "foreign key"
			}
		}
		items = append(items, it)
	}
	if end >= len(lines) {
		return items, ""
	}
	opts := dexMyVerComment.ReplaceAllString(strings.TrimPrefix(lines[end], ")"), "$1")
	if strings.Contains(opts, "WITH SYSTEM VERSIONING") {
		items = append(items, dexCmpItem{Kind: "option", Name: "SYSTEM VERSIONING", Def: "WITH SYSTEM VERSIONING", Norm: "on"})
	}
	for _, m := range dexMyOption.FindAllStringSubmatch(opts, -1) {
		switch m[1] {
		case "AUTO_INCREMENT", "CHARSET", "COLLATE":
			// The next value is data, and the character set comes with its collation below.
			continue
		}
		items = append(items, dexCmpItem{Kind: "option", Name: m[1], Def: m[1] + "=" + m[2], Norm: strings.ToUpper(m[1]) + "=" + m[2]})
	}
	if tableCollation != "" {
		d := "DEFAULT CHARACTER SET " + dexMyCharsetOf(tableCollation) + " COLLATE " + tableCollation
		items = append(items, dexCmpItem{Kind: "option", Name: "COLLATE", Def: d, Norm: dexMyNorm(d)})
	}
	part := strings.TrimSpace(strings.Join(lines[end+1:], "\n"))
	if part != "" {
		part = strings.TrimSpace(dexMyVerComment.ReplaceAllString(part, "$1"))
		items = append(items, dexCmpItem{Kind: "option", Name: "PARTITIONS", Def: part, Norm: strings.Join(strings.Fields(part), " ")})
	}
	return items, lines[0]
}

func dexMyRead(ctx context.Context, ad dexAdapter, s *dexCmpSide) error {
	db := dexQuoteLiteral(dexMySQL, s.Database)
	rows, _, err := dexCatRead(ctx, ad, "", `SELECT DEFAULT_CHARACTER_SET_NAME cs, DEFAULT_COLLATION_NAME co FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = `+db)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return fmt.Errorf("there is no database %s here", s.Database)
	}
	d := "DEFAULT CHARACTER SET " + dexCatStr(rows[0]["cs"]) + " COLLATE " + dexCatStr(rows[0]["co"])
	s.options = append(s.options, dexCmpItem{Kind: "option", Name: "COLLATE", Def: d, Norm: dexMyNorm(d)})

	rows, _, err = dexCatRead(ctx, ad, "", `SELECT TABLE_NAME n, TABLE_TYPE k, TABLE_COLLATION c FROM information_schema.TABLES WHERE TABLE_SCHEMA = `+db+` ORDER BY TABLE_NAME`)
	if err != nil {
		return err
	}
	var tables []string
	coll := map[string]string{}
	for _, r := range rows {
		if k := dexCatStr(r["k"]); !strings.Contains(k, "VIEW") && k != "SEQUENCE" {
			tables = append(tables, dexCatStr(r["n"]))
			coll[dexCatStr(r["n"])] = dexCatStr(r["c"])
		}
	}
	if len(tables) > dexCmpMaxTables {
		return fmt.Errorf("%s has %d tables; up to %d are compared", s.Database, len(tables), dexCmpMaxTables)
	}
	colls := map[string]map[string]string{}
	rows, cut, err := dexCatRead(ctx, ad, "", `SELECT TABLE_NAME t, COLUMN_NAME c, COLLATION_NAME co FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = `+db+` AND COLLATION_NAME IS NOT NULL`)
	if err != nil {
		return err
	}
	if cut {
		s.notes = append(s.notes, "There are more text columns than were read, so a difference in collation may be missed.")
	}
	for _, r := range rows {
		t := dexCatStr(r["t"])
		if colls[t] == nil {
			colls[t] = map[string]string{}
		}
		colls[t][dexCatStr(r["c"])] = dexCatStr(r["co"])
	}
	ddl := dexMyShow(ctx, ad, s, "TABLE", tables)
	for _, t := range tables {
		text, ok := ddl[t]
		if !ok {
			continue
		}
		o := dexCmpObj{Kind: "table", Name: t, Base: t, Def: text}
		o.Items, _ = dexMyParseTable(text, coll[t], colls[t])
		s.objs = append(s.objs, o)
	}

	// The database's own name is in a view's text and in any qualified name; it is not a difference.
	self := func(x string) string { return strings.ReplaceAll(x, dexQuoteIdent(dexMySQL, s.Database)+".", "") }
	rows, _, err = dexCatRead(ctx, ad, "", `SELECT TABLE_NAME n, VIEW_DEFINITION d, CHECK_OPTION k, SECURITY_TYPE se FROM information_schema.VIEWS WHERE TABLE_SCHEMA = `+db+` ORDER BY TABLE_NAME`)
	if err != nil {
		s.notes = append(s.notes, "Views could not be read: "+err.Error())
	}
	for _, r := range rows {
		n := dexCatStr(r["n"])
		body := self(dexCatStr(r["d"]))
		if body == "" {
			s.notes = append(s.notes, "On "+s.Connection+", the account may not see the definition of view "+n+".")
			continue
		}
		def := "CREATE OR REPLACE SQL SECURITY " + dexCatStr(r["se"]) + " VIEW " + dexQuoteIdent(dexMySQL, n) + " AS " + body
		if k := dexCatStr(r["k"]); k != "" && k != "NONE" {
			def += " WITH " + k + " CHECK OPTION"
		}
		s.objs = append(s.objs, dexCmpObj{Kind: "view", Name: n, Base: n, Def: def, Norm: dexMyNorm(def)})
	}

	for _, q := range []struct{ kind, what, sql string }{
		{"function", "FUNCTION", `SELECT ROUTINE_NAME n FROM information_schema.ROUTINES WHERE ROUTINE_TYPE = 'FUNCTION' AND ROUTINE_SCHEMA = ` + db},
		{"procedure", "PROCEDURE", `SELECT ROUTINE_NAME n FROM information_schema.ROUTINES WHERE ROUTINE_TYPE = 'PROCEDURE' AND ROUTINE_SCHEMA = ` + db},
		{"trigger", "TRIGGER", `SELECT TRIGGER_NAME n, EVENT_OBJECT_TABLE t FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = ` + db},
		{"event", "EVENT", `SELECT EVENT_NAME n FROM information_schema.EVENTS WHERE EVENT_SCHEMA = ` + db},
	} {
		rows, _, err := dexCatRead(ctx, ad, "", q.sql+" ORDER BY 1")
		if err != nil {
			s.notes = append(s.notes, q.what+" definitions could not be read: "+err.Error())
			continue
		}
		var names []string
		on := map[string]string{}
		for _, r := range rows {
			names = append(names, dexCatStr(r["n"]))
			on[dexCatStr(r["n"])] = dexCatStr(r["t"])
		}
		text := dexMyShow(ctx, ad, s, q.what, names)
		for _, n := range names {
			if text[n] == "" {
				continue
			}
			def := self(dexMyDefiner.ReplaceAllString(text[n], ""))
			norm := dexMyNorm(def)
			// An event waits on a replica: the server marks it, nobody wrote it.
			norm = strings.NewReplacer(" DISABLE ON SLAVE", " ENABLE", " DISABLE ON REPLICA", " ENABLE").Replace(norm)
			s.objs = append(s.objs, dexCmpObj{Kind: q.kind, Name: n, Base: n, Table: on[n], Def: def, Norm: norm})
		}
	}
	return nil
}

// dexMyDropCheck is how a check constraint goes: DROP CHECK until 8.0.19, DROP CONSTRAINT after
// and on MariaDB.
func dexMyDropCheck(version string) string {
	var a, b, c int
	fmt.Sscanf(version, "%d.%d.%d", &a, &b, &c)
	if strings.Contains(strings.ToLower(version), "mariadb") || a > 8 || (a == 8 && (b > 0 || c >= 19)) {
		return "DROP CONSTRAINT "
	}
	return "DROP CHECK "
}

// dexMyUnset is an option's value when the other side does not have it.
func dexMyUnset(name string) string {
	switch name {
	case "COMMENT":
		return "COMMENT=''"
	case "KEY_BLOCK_SIZE", "AVG_ROW_LENGTH", "MAX_ROWS", "MIN_ROWS":
		return name + "=0"
	case "ROW_FORMAT", "STATS_PERSISTENT", "STATS_AUTO_RECALC", "STATS_SAMPLE_PAGES", "PACK_KEYS":
		return name + "=DEFAULT"
	case "ENCRYPTION":
		return "ENCRYPTION='N'"
	case "COMPRESSION":
		return "COMPRESSION='None'"
	}
	return ""
}

// dexMyScript is what to run on `to` so that it becomes like `from`.
func dexMyScript(from, to *dexCmpSide) []dexCmpStmt {
	q := func(n string) string { return dexQuoteIdent(dexMySQL, n) }
	var fkDrop, pre, tables, fks, code, drops, tableDrops []dexCmpStmt
	add := func(l *[]dexCmpStmt, obj, sql, loses string) {
		*l = append(*l, dexCmpStmt{Object: obj, SQL: sql, Loses: loses})
	}
	if d := dexCmpItems(from.options, to.options); len(d) > 0 && d[0].Left != "" {
		add(&pre, to.Database, "ALTER DATABASE "+q(to.Database)+" "+d[0].Left+";", "")
	}
	for i := range from.objs {
		o := &from.objs[i]
		if o.Kind != "table" {
			continue
		}
		p := to.find("table", o.Name)
		if p != nil {
			dexMyAlter(o, p, to.Version, &fkDrop, &tables, &fks)
			continue
		}
		var body, tail []string
		part := ""
		for _, it := range o.Items {
			switch {
			case it.Kind == "foreign key":
				add(&fks, o.Name, "ALTER TABLE "+q(o.Name)+" ADD "+it.Def+";", "")
			case it.Kind == "option" && it.Name == "PARTITIONS":
				part = "\n" + it.Def
			case it.Kind == "option":
				tail = append(tail, it.Def)
			default:
				body = append(body, "  "+it.Def)
			}
		}
		add(&tables, o.Name, "CREATE TABLE "+q(o.Name)+" (\n"+strings.Join(body, ",\n")+"\n) "+strings.Join(tail, " ")+part+";", "")
	}
	var views []*dexCmpObj
	for i := range from.objs {
		o := &from.objs[i]
		if o.Kind == "table" {
			continue
		}
		p := to.find(o.Kind, o.Name)
		if p != nil && p.Norm == o.Norm {
			continue
		}
		if o.Kind == "view" {
			views = append(views, o)
			continue
		}
		sql := ""
		if p != nil {
			sql = "DROP " + strings.ToUpper(o.Kind) + " IF EXISTS " + q(o.Name) + ";\n"
		}
		add(&code, o.Name, sql+"DELIMITER ;;\n"+o.Def+" ;;\nDELIMITER ;", "")
	}
	// Functions first: a view can call one. A trigger needs its table, which is made by then.
	var routines, triggers []dexCmpStmt
	for _, c := range code {
		if from.find("trigger", c.Object) != nil || from.find("event", c.Object) != nil {
			triggers = append(triggers, c)
		} else {
			routines = append(routines, c)
		}
	}
	code = routines
	for _, v := range dexCmpViewOrder(views) {
		add(&code, v.Name, v.Def+";", "")
	}
	code = append(code, triggers...)
	for i := range to.objs {
		o := &to.objs[i]
		if from.find(o.Kind, o.Name) != nil {
			continue
		}
		if o.Kind == "trigger" && from.find("table", o.Table) == nil {
			continue // it goes with its table
		}
		if o.Kind == "table" {
			for _, it := range o.Items {
				if it.Kind == "foreign key" {
					add(&fkDrop, o.Name, "ALTER TABLE "+q(o.Name)+" DROP FOREIGN KEY "+q(it.Name)+";", "")
				}
			}
			add(&tableDrops, o.Name, "DROP TABLE "+q(o.Name)+";", "the table and its rows")
			continue
		}
		add(&drops, o.Name, "DROP "+strings.ToUpper(o.Kind)+" "+q(o.Name)+";", "")
	}
	var out []dexCmpStmt
	for _, l := range [][]dexCmpStmt{pre, fkDrop, tables, fks, code, drops, tableDrops} {
		out = append(out, l...)
	}
	if len(out) > 0 {
		out = append([]dexCmpStmt{{Object: to.Database, SQL: "USE " + q(to.Database) + ";"}}, out...)
	}
	return out
}

func dexMyAlter(o, p *dexCmpObj, version string, fkDrop, tables, fks *[]dexCmpStmt) {
	q := func(n string) string { return dexQuoteIdent(dexMySQL, n) }
	table := "ALTER TABLE " + q(o.Name)
	var clauses, lost []string
	var after []string // statements of their own
	for _, d := range dexCmpItems(o.Items, p.Items) {
		have, want := d.Right != "", d.Left != ""
		switch {
		case d.State == dexCmpRenamed || d.Kind == "column" || d.State == dexCmpOrder:
		case d.Kind == "foreign key":
			if have {
				*fkDrop = append(*fkDrop, dexCmpStmt{Object: o.Name, SQL: table + " DROP FOREIGN KEY " + q(d.Name) + ";"})
			}
			if want {
				*fks = append(*fks, dexCmpStmt{Object: o.Name, SQL: table + " ADD " + d.Left + ";"})
			}
		case d.Kind == "index":
			if have && d.Name == "PRIMARY" {
				clauses = append(clauses, "DROP PRIMARY KEY")
			} else if have {
				clauses = append(clauses, "DROP INDEX "+q(d.Name))
			}
			if want {
				clauses = append(clauses, "ADD "+d.Left)
			}
		case d.Kind == "constraint":
			if have {
				*fkDrop = append(*fkDrop, dexCmpStmt{Object: o.Name, SQL: table + " " + dexMyDropCheck(version) + q(d.Name) + ";"})
			}
			if want {
				clauses = append(clauses, "ADD "+d.Left)
			}
		case d.Name == "PARTITIONS" && want:
			after = append(after, table+"\n"+d.Left+";")
		case d.Name == "PARTITIONS":
			after = append(after, table+" REMOVE PARTITIONING;")
		case d.Name == "SYSTEM VERSIONING" && want:
			after = append(after, table+" ADD SYSTEM VERSIONING;")
		case d.Name == "SYSTEM VERSIONING":
			after = append(after, table+" DROP SYSTEM VERSIONING;")
			lost = append(lost, "the table's history")
		case want:
			clauses = append(clauses, d.Left)
		default:
			if u := dexMyUnset(d.Name); u != "" {
				clauses = append(clauses, u)
			} else {
				after = append(after, "-- "+o.Name+": "+d.Right+" is set only here, and has no statement that unsets it.")
			}
		}
	}

	// Columns, walked in the order they should end up in: cur is where the table is after the
	// clauses so far, so a column that is in place by then is left alone.
	want := map[string]dexCmpItem{}
	for _, it := range o.Items {
		if it.Kind == "column" {
			want[it.Name] = it
		}
	}
	have := map[string]dexCmpItem{}
	var cur, cols []string
	for _, it := range p.Items {
		if it.Kind != "column" {
			continue
		}
		have[it.Name] = it
		if _, ok := want[it.Name]; !ok {
			cols = append(cols, "DROP COLUMN "+q(it.Name))
			lost = append(lost, "the values of "+it.Name)
			continue
		}
		cur = append(cur, it.Name)
	}
	full := func(it dexCmpItem) string {
		if f := it.Parts["full"]; f != "" {
			return f
		}
		return it.Def
	}
	prev := ""
	for i, n := range dexCmpColumns(o.Items) {
		place := " FIRST"
		if prev != "" {
			place = " AFTER " + q(prev)
		}
		prev = n
		it, old := want[n], have[n]
		switch at := dexIndexOf(cur, n); {
		case at < 0:
			cols = append(cols, "ADD COLUMN "+full(it)+place)
			cur = append(cur[:i], append([]string{n}, cur[i:]...)...)
		case at != i:
			cols = append(cols, "MODIFY COLUMN "+full(it)+place)
			cur = append(cur[:at], cur[at+1:]...)
			cur = append(cur[:i], append([]string{n}, cur[i:]...)...)
		case old.Norm != it.Norm:
			cols = append(cols, "MODIFY COLUMN "+full(it))
		}
	}
	clauses = append(cols, clauses...)
	if len(clauses) > 0 {
		*tables = append(*tables, dexCmpStmt{Object: o.Name, SQL: table + "\n  " + strings.Join(clauses, ",\n  ") + ";", Loses: strings.Join(lost, ", ")})
		lost = nil
	}
	for _, a := range after {
		*tables = append(*tables, dexCmpStmt{Object: o.Name, SQL: a, Loses: strings.Join(lost, ", ")})
	}
}

func dexIndexOf(list []string, s string) int {
	for i, x := range list {
		if x == s {
			return i
		}
	}
	return -1
}
