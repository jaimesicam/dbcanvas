package main

// Schema compare, PostgreSQL. The server's own pg_get_* functions write every definition, read with
// an empty search_path so that each name is qualified and two servers with different settings still
// write the same text.

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// dexPGBare is the start of a read whose names must come out qualified. The setting is local to the
// statement, so it leaves nothing behind on a pooled connection.
const dexPGBare = `WITH dex AS (SELECT set_config('search_path', '', true)) `

// dexPGUnqualify replaces a schema's qualifier in a definition: with "" for comparing, with the other
// side's schema for a statement.
func dexPGUnqualify(text, schema, with string) string {
	if schema == "" {
		return text
	}
	if with != "" {
		with = dexPGIdent(with) + "."
	}
	re := regexp.MustCompile(`(^|[^\w".$])` + regexp.QuoteMeta(dexPGIdent(schema)) + `\.`)
	return re.ReplaceAllString(text, "${1}"+strings.ReplaceAll(with, "$", "$$"))
}

var dexPGPlain = regexp.MustCompile(`^[a-z_][a-z0-9_$]*$`)

// dexPGWords are the keywords that a name is quoted for (pg_get_keywords, all but the unreserved).
var dexPGWords = func() map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields("all analyse analyze and any array as asc asymmetric authorization between bigint binary bit boolean both case cast char character check coalesce " +
		"collate collation column concurrently constraint create cross current_catalog current_date current_role current_schema current_time current_timestamp " +
		"current_user dec decimal default deferrable desc distinct do else end except exists extract false fetch float for foreign freeze from full grant " +
		"greatest group grouping having ilike in initially inner inout int integer intersect interval into is isnull join json json_array json_arrayagg " +
		"json_exists json_object json_objectagg json_query json_scalar json_serialize json_table json_value lateral leading least left like limit localtime " +
		"localtimestamp merge_action national natural nchar none normalize not notnull null nullif numeric offset on only or order out outer overlaps overlay " +
		"placing position precision primary real references returning right row select session_user setof similar smallint some substring symmetric system_user " +
		"table tablesample then time timestamp to trailing treat trim true union unique user using values varchar variadic verbose when where window with " +
		"xmlattributes xmlconcat xmlelement xmlexists xmlforest xmlnamespaces xmlparse xmlpi xmlroot xmlserialize xmltable") {
		out[w] = true
	}
	return out
}()

// dexPGIdent quotes a name as the server's own output does: only where it must.
func dexPGIdent(n string) string {
	if dexPGPlain.MatchString(n) && !dexPGWords[n] {
		return n
	}
	return dexQuoteIdent(dexPostgres, n)
}

func dexPGRead(ctx context.Context, ad dexAdapter, s *dexCmpSide) error {
	in := dexPGUserSchema(s.Schema)
	rel := in // the tables to read, and what is on them
	if s.only != "" {
		rel += " AND c.relname = " + dexQuoteLiteral(dexPostgres, s.only)
	}
	read := func(q string) ([]map[string]any, error) {
		rows, cut, err := dexCatRead(ctx, ad, s.Database, dexPGBare+q)
		if cut {
			err = fmt.Errorf("the database has more objects than can be read at once")
			if s.Schema == "" && s.max == 0 {
				err = fmt.Errorf("%w; pick one schema", err)
			}
		}
		return rows, err
	}
	// all is a read of what does not belong to one table.
	all := func(q string) ([]map[string]any, error) {
		if s.only != "" {
			return nil, nil
		}
		return read(q)
	}
	opt := func(what string, err error, kinds ...string) {
		if err != nil {
			s.notes = append(s.notes, what+" could not be read: "+err.Error())
			for _, k := range kinds {
				s.skip(k, "")
			}
		}
	}
	norm := func(t string) string {
		return strings.TrimSpace(strings.ReplaceAll(dexPGUnqualify(t, s.Schema, ""), "\r\n", "\n"))
	}
	name := func(schema, n string) string {
		if s.Schema != "" {
			return n
		}
		return schema + "." + n
	}
	// An extension's own objects come with the extension.
	notExt := func(class, oid string) string {
		return ` AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend e WHERE e.classid = 'pg_catalog.` + class + `'::regclass AND e.objid = ` + oid + ` AND e.deptype = 'e')`
	}
	obj := func(kind string, r map[string]any, def string) *dexCmpObj {
		sc, n := dexCatStr(r["s"]), dexCatStr(r["n"])
		s.objs = append(s.objs, dexCmpObj{Kind: kind, Schema: sc, Base: n, Name: name(sc, n), Def: def, Norm: norm(def), Parts: map[string]string{}})
		return &s.objs[len(s.objs)-1]
	}
	qual := func(r map[string]any) string {
		return dexPGIdent(dexCatStr(r["s"])) + "." + dexPGIdent(dexCatStr(r["n"]))
	}

	rows, err := read(`SELECT n.nspname AS n FROM dex, pg_catalog.pg_namespace n WHERE ` + in + ` ORDER BY 1`)
	if err != nil {
		return err
	}
	if s.Schema != "" && len(rows) == 0 {
		return fmt.Errorf("there is no schema %s in %s", s.Schema, s.Database)
	}
	if s.Schema == "" && s.only == "" {
		for _, r := range rows {
			n := dexCatStr(r["n"])
			d := "CREATE SCHEMA " + dexPGIdent(n)
			s.objs = append(s.objs, dexCmpObj{Kind: "schema", Schema: n, Base: n, Name: n, Def: d, Norm: d})
		}
	}
	rows, err = all(`SELECT pg_encoding_to_char(d.encoding) AS e, d.datcollate AS c, d.datctype AS t FROM dex, pg_catalog.pg_database d WHERE d.datname = current_database()`)
	opt("The database's encoding", err)
	for _, r := range rows {
		for _, p := range [][2]string{{"encoding", "e"}, {"collation", "c"}, {"character type", "t"}} {
			s.options = append(s.options, dexCmpItem{Kind: "option", Name: p[0], Def: dexCatStr(r[p[1]]), Norm: strings.ToLower(strings.ReplaceAll(dexCatStr(r[p[1]]), "-", ""))})
		}
	}
	rows, err = all(`SELECT x.extname AS n, x.extversion AS v FROM dex, pg_catalog.pg_extension x ORDER BY 1`)
	opt("Extensions", err, "extension")
	for _, r := range rows {
		n := dexCatStr(r["n"])
		s.objs = append(s.objs, dexCmpObj{Kind: "extension", Base: n, Name: n, Def: "CREATE EXTENSION " + dexPGIdent(n) + " VERSION '" + dexCatStr(r["v"]) + "'",
			Norm: dexCatStr(r["v"]), Parts: map[string]string{"version": dexCatStr(r["v"])}})
	}
	rows, err = all(`SELECT t.oid::bigint AS o, n.nspname AS s, t.typname AS n, (SELECT json_agg(e.enumlabel ORDER BY e.enumsortorder) FROM pg_catalog.pg_enum e WHERE e.enumtypid = t.oid)::text AS l
	  FROM dex, pg_catalog.pg_type t JOIN pg_catalog.pg_namespace n ON n.oid = t.typnamespace WHERE t.typtype = 'e' AND ` + in + notExt("pg_type", "t.oid") + ` ORDER BY 1, 2`)
	opt("Types", err, "type")
	for _, r := range rows {
		labels := dexCatList(r["l"])
		p := obj("type", r, "CREATE TYPE "+qual(r)+" AS ENUM ("+dexInList(dexPostgres, labels)+")").Parts
		p["labels"], p["oid"] = strings.Join(labels, "\x00"), dexCatStr(r["o"])
	}
	opt("Composite types", dexPGReadComposites(in, notExt("pg_type", "t.oid"), all, norm, obj, qual), "composite type")
	opt("Range types", dexPGReadRanges(in, notExt("pg_type", "t.oid"), all, obj, qual), "range type")
	rows, err = all(`SELECT n.nspname AS s, c.relname AS n, pg_catalog.format_type(q.seqtypid, NULL) AS ty, q.seqstart AS st, q.seqincrement AS inc, q.seqmin AS mi, q.seqmax AS ma, q.seqcycle AS cy,
	    (SELECT json_build_array(tn.nspname, t.relname, a.attname)::text FROM pg_catalog.pg_depend d
	       JOIN pg_catalog.pg_class t ON t.oid = d.refobjid JOIN pg_catalog.pg_namespace tn ON tn.oid = t.relnamespace
	       JOIN pg_catalog.pg_attribute a ON a.attrelid = t.oid AND a.attnum = d.refobjsubid
	       WHERE d.classid = 'pg_catalog.pg_class'::regclass AND d.objid = c.oid AND d.deptype = 'a' LIMIT 1) AS own
	  FROM dex, pg_catalog.pg_sequence q JOIN pg_catalog.pg_class c ON c.oid = q.seqrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
	  WHERE ` + in + ` AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend d WHERE d.classid = 'pg_catalog.pg_class'::regclass AND d.objid = c.oid AND d.deptype IN ('i','e')) ORDER BY 1, 2`)
	opt("Sequences", err, "sequence")
	for _, r := range rows {
		cycle := ""
		if on, _ := dexBool(r["cy"]); on {
			cycle = " CYCLE"
		}
		o := obj("sequence", r, fmt.Sprintf("CREATE SEQUENCE %s AS %s START WITH %s INCREMENT BY %s MINVALUE %s MAXVALUE %s%s", qual(r), dexCatStr(r["ty"]),
			dexCatStr(r["st"]), dexCatStr(r["inc"]), dexCatStr(r["mi"]), dexCatStr(r["ma"]), cycle))
		if own := dexCatList(r["own"]); len(own) == 3 {
			o.Table = name(own[0], own[1])
			o.Parts["column"] = own[2]
			o.Parts["owner"] = dexPGIdent(own[0]) + "." + dexPGIdent(own[1]) + "." + dexPGIdent(own[2])
		}
	}

	if err := dexPGReadTables(s, rel, notExt("pg_class", "c.oid"), read, norm, obj, qual); err != nil {
		return err
	}

	rows, err = all(`SELECT n.nspname AS s, p.proname AS b, p.proname || '(' || pg_catalog.pg_get_function_identity_arguments(p.oid) || ')' AS n, p.prokind::text AS k,
	    pg_catalog.pg_get_functiondef(p.oid) AS d, COALESCE(pg_catalog.pg_get_function_result(p.oid), '') AS res
	  FROM dex, pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace WHERE p.prokind IN ('f','p','w') AND ` + in + notExt("pg_proc", "p.oid") + `
	    AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend d WHERE d.classid = 'pg_catalog.pg_proc'::regclass AND d.objid = p.oid AND d.deptype = 'i') ORDER BY 1, 3`) // a range type makes its own
	opt("Routines", err, "function", "procedure")
	for _, r := range rows {
		kind := "function"
		if dexCatStr(r["k"]) == "p" {
			kind = "procedure"
		}
		o := obj(kind, r, strings.TrimSpace(dexCatStr(r["d"])))
		o.Name = name(o.Schema, norm(dexCatStr(r["n"])))
		args := strings.TrimPrefix(dexCatStr(r["n"]), dexCatStr(r["b"]))
		o.Base = dexCatStr(r["b"])
		o.Parts["result"] = dexCatStr(r["res"])
		o.Parts["drop"] = "DROP " + strings.ToUpper(kind) + " " + dexPGIdent(o.Schema) + "." + dexPGIdent(o.Base) + args
	}
	rows, err = read(`SELECT n.nspname AS s, c.relname AS t, g.tgname AS n, pg_catalog.pg_get_triggerdef(g.oid) AS d, g.tgenabled::text AS e
	  FROM dex, pg_catalog.pg_trigger g JOIN pg_catalog.pg_class c ON c.oid = g.tgrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
	  WHERE NOT g.tgisinternal AND g.tgparentid = 0 AND ` + rel + notExt("pg_class", "c.oid") + ` ORDER BY 1, 2, 3`)
	opt("Triggers", err, "trigger")
	for _, r := range rows {
		o := obj("trigger", r, dexCatStr(r["d"]))
		o.Table = name(o.Schema, dexCatStr(r["t"]))
		o.Name = o.Base + " on " + o.Table
		o.Parts["drop"] = "DROP TRIGGER " + dexPGIdent(o.Base) + " ON " + dexPGIdent(o.Schema) + "." + dexPGIdent(dexCatStr(r["t"]))
		dexPGState(o, r)
	}
	opt("Rules", dexPGReadRules(rel, notExt("pg_class", "c.oid"), read, obj, name), "rule")
	opt("Extended statistics", dexPGReadStatistics(rel, notExt("pg_class", "c.oid"), read, obj, name), "statistics")
	if s.Schema == "" {
		opt("Publications", dexPGReadPublications(s, all), "publication")
	}
	opt("Domains", dexPGReadDomains(in, notExt("pg_type", "t.oid"), all, obj, qual), "domain")
	opt("Comments, owners, privileges and row security", dexPGReadMeta(s, in, rel, read, norm), "comment", "owner", "privilege", "row security", "policy")
	s.notes = append(s.notes, dexPGNotCompared(s))
	return nil
}

// dexPGNotCompared names what the reader above leaves out.
func dexPGNotCompared(s *dexCmpSide) string {
	const table = "the storage, compression and statistics target of a column, the options of an identity column's sequence, a table's replica identity, access method and tablespace, and security labels"
	if s.only != "" {
		return "Not compared: " + table + ". The types and functions a table uses are compared with the whole database."
	}
	n := "Not compared: aggregates, operators, casts, base types, collations, text search objects, languages, event triggers, subscriptions, foreign servers and user mappings, default privileges"
	if s.Schema != "" {
		n += ", publications (they belong to the database, and are compared when no schema is picked)"
	}
	return n + ", the owner and comment of a trigger, rule, statistics object or publication, " + table + "."
}

func dexPGReadTables(s *dexCmpSide, in, notExt string, read func(string) ([]map[string]any, error), norm func(string) string,
	obj func(string, map[string]any, string) *dexCmpObj, qual func(map[string]any) string) error {
	rows, err := read(`SELECT c.oid::bigint AS o, n.nspname AS s, c.relname AS n, c.relkind::text AS k, c.relpersistence::text AS pe, array_to_string(c.reloptions, ', ') AS op,
	    CASE WHEN c.relkind = 'p' THEN pg_catalog.pg_get_partkeydef(c.oid) END AS pk, CASE WHEN c.relispartition THEN pg_catalog.pg_get_expr(c.relpartbound, c.oid) END AS bound,
	    (SELECT quote_ident(pn.nspname) || '.' || quote_ident(p.relname) FROM pg_catalog.pg_inherits i JOIN pg_catalog.pg_class p ON p.oid = i.inhparent
	       JOIN pg_catalog.pg_namespace pn ON pn.oid = p.relnamespace WHERE i.inhrelid = c.oid ORDER BY i.inhseqno LIMIT 1) AS parent,
	    CASE WHEN c.relkind IN ('v','m') THEN pg_catalog.pg_get_viewdef(c.oid) END AS d, fs.srvname AS srv, ` + dexPGOptionsOf("ft.ftoptions") + ` AS fo
	  FROM dex, pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
	  LEFT JOIN pg_catalog.pg_foreign_table ft ON ft.ftrelid = c.oid LEFT JOIN pg_catalog.pg_foreign_server fs ON fs.oid = ft.ftserver
	  WHERE c.relkind IN ('r','p','v','m','f') AND ` + in + notExt + ` ORDER BY c.relispartition, 2, 3`)
	if err != nil {
		return err
	}
	at := map[string]int{} // oid → index in s.objs
	tables := 0
	for _, r := range rows {
		var o *dexCmpObj
		opts := dexCatStr(r["op"])
		switch dexCatStr(r["k"]) {
		case "v", "m":
			kind, head := "view", "CREATE VIEW "
			if dexCatStr(r["k"]) == "m" {
				kind, head = "matview", "CREATE MATERIALIZED VIEW "
			}
			with := ""
			if opts != "" {
				with = " WITH (" + opts + ")"
			}
			o = obj(kind, r, head+qual(r)+with+" AS\n"+strings.TrimSuffix(strings.TrimSpace(dexCatStr(r["d"])), ";"))
		default:
			tables++
			kind := "table"
			if dexCatStr(r["k"]) == "f" {
				kind = "foreign table"
			}
			o = obj(kind, r, "")
			o.Norm = ""
			o.Parts["parent"], o.Parts["bound"], o.Parts["partkey"] = dexCatStr(r["parent"]), dexCatStr(r["bound"]), dexCatStr(r["pk"])
			for _, p := range []struct{ name, val, def string }{
				{"UNLOGGED", map[bool]string{true: "on"}[dexCatStr(r["pe"]) == "u"], "UNLOGGED"},
				{"PARTITION BY", dexCatStr(r["pk"]), "PARTITION BY " + dexCatStr(r["pk"])},
				{"PARTITION OF", dexCatStr(r["parent"]) + dexCatStr(r["bound"]), "PARTITION OF " + dexCatStr(r["parent"]) + " " + dexCatStr(r["bound"])},
				{"storage parameters", opts, "WITH (" + opts + ")"},
			} {
				if p.val != "" {
					o.Items = append(o.Items, dexCmpItem{Kind: "option", Name: p.name, Def: p.def, Norm: norm(p.def)})
				}
			}
			if o.Parts["bound"] == "" && o.Parts["parent"] != "" {
				for i := range o.Items {
					if o.Items[i].Name == "PARTITION OF" {
						o.Items[i] = dexCmpItem{Kind: "option", Name: "INHERITS", Def: "INHERITS (" + o.Parts["parent"] + ")", Norm: norm(o.Parts["parent"])}
					}
				}
			}
			if kind == "foreign table" {
				d := "SERVER " + dexPGIdent(dexCatStr(r["srv"]))
				o.Items = append(o.Items, dexCmpItem{Kind: "option", Name: "SERVER", Def: d, Norm: d})
				if fo := dexPGPairs(r["fo"]); len(fo) > 0 {
					d := dexPGOptions(fo)
					o.Items = append(o.Items, dexCmpItem{Kind: "option", Name: "OPTIONS", Def: d, Norm: d, Parts: map[string]string{"options": dexCatStr(r["fo"])}})
				}
			}
		}
		at[dexCatStr(r["o"])] = len(s.objs) - 1
	}
	if tables > s.most() {
		pick := ", so pick one schema"
		if s.max > 0 {
			pick = ""
		}
		return fmt.Errorf("there are %d tables to compare; up to %d are compared%s", tables, s.most(), pick)
	}
	// Each item goes to its table; one of a table that is not read (an extension's) goes nowhere.
	item := func(r map[string]any, it dexCmpItem) {
		if i, ok := at[dexCatStr(r["o"])]; ok {
			s.objs[i].Items = append(s.objs[i].Items, it)
		}
	}
	rows, err = read(`SELECT a.attrelid::bigint AS o, a.attname AS n, pg_catalog.format_type(a.atttypid, a.atttypmod) AS ty, a.attnotnull AS nn, a.attidentity::text AS id, a.attgenerated::text AS ge,
	    pg_catalog.pg_get_expr(d.adbin, d.adrelid) AS de, CASE WHEN a.attcollation <> t.typcollation THEN quote_ident(cn.nspname) || '.' || quote_ident(co.collname) END AS co, ` + dexPGOptionsOf("a.attfdwoptions") + ` AS fo
	  FROM dex, pg_catalog.pg_attribute a JOIN pg_catalog.pg_class c ON c.oid = a.attrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
	  JOIN pg_catalog.pg_type t ON t.oid = a.atttypid LEFT JOIN pg_catalog.pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
	  LEFT JOIN pg_catalog.pg_collation co ON co.oid = a.attcollation LEFT JOIN pg_catalog.pg_namespace cn ON cn.oid = co.collnamespace
	  WHERE c.relkind IN ('r','p','f') AND a.attnum > 0 AND NOT a.attisdropped AND ` + in + ` ORDER BY a.attrelid, a.attnum`)
	if err != nil {
		return err
	}
	for _, r := range rows {
		p := map[string]string{"type": dexCatStr(r["ty"]), "default": dexCatStr(r["de"])}
		def := p["type"]
		if fo := dexPGPairs(r["fo"]); len(fo) > 0 {
			def += " " + dexPGOptions(fo)
			p["options"] = dexCatStr(r["fo"])
		}
		if c := dexCatStr(r["co"]); c != "" {
			p["type"] += " COLLATE " + c
			def += " COLLATE " + c
		}
		switch {
		case dexCatStr(r["ge"]) == "s":
			p["generated"] = "GENERATED ALWAYS AS (" + p["default"] + ") STORED"
		case dexCatStr(r["ge"]) == "v":
			p["generated"] = "GENERATED ALWAYS AS (" + p["default"] + ") VIRTUAL"
		case dexCatStr(r["id"]) == "a":
			p["identity"] = "GENERATED ALWAYS AS IDENTITY"
		case dexCatStr(r["id"]) == "d":
			p["identity"] = "GENERATED BY DEFAULT AS IDENTITY"
		case p["default"] != "":
			def += " DEFAULT " + p["default"]
		}
		if p["generated"] != "" {
			p["default"] = ""
			def += " " + p["generated"]
		}
		if p["identity"] != "" {
			def += " " + p["identity"]
		}
		if nn, _ := dexBool(r["nn"]); nn {
			p["notnull"] = "1"
			def += " NOT NULL"
		}
		def = dexPGIdent(dexCatStr(r["n"])) + " " + def
		item(r, dexCmpItem{Kind: "column", Name: dexCatStr(r["n"]), Def: def, Norm: norm(def), Parts: p})
	}
	// NOT NULL is a constraint of its own from PostgreSQL 18, and part of the column here.
	rows, err = read(`SELECT k.conrelid::bigint AS o, k.conname AS n, k.contype::text AS t, pg_catalog.pg_get_constraintdef(k.oid) AS d
	  FROM dex, pg_catalog.pg_constraint k JOIN pg_catalog.pg_class c ON c.oid = k.conrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
	  WHERE k.contype IN ('p','u','c','x','f') AND k.conparentid = 0 AND k.conislocal AND ` + in + ` ORDER BY k.conrelid, k.contype = 'f', k.contype <> 'p', k.conname`)
	if err != nil {
		return err
	}
	for _, r := range rows {
		kind := "constraint"
		if dexCatStr(r["t"]) == "f" {
			kind = "foreign key"
		}
		body := dexCatStr(r["d"])
		def := "CONSTRAINT " + dexPGIdent(dexCatStr(r["n"])) + " " + body
		item(r, dexCmpItem{Kind: kind, Name: dexCatStr(r["n"]), Def: def, Norm: norm(def), Parts: map[string]string{"body": norm(body)}})
	}
	rows, err = read(`SELECT x.indrelid::bigint AS o, n.nspname AS s, i.relname AS n, pg_catalog.pg_get_indexdef(x.indexrelid) AS d, x.indisvalid AS v
	  FROM dex, pg_catalog.pg_index x JOIN pg_catalog.pg_class i ON i.oid = x.indexrelid JOIN pg_catalog.pg_class c ON c.oid = x.indrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
	  WHERE NOT EXISTS (SELECT 1 FROM pg_catalog.pg_constraint k WHERE k.conindid = x.indexrelid AND k.contype IN ('p','u','x'))
	    AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_inherits h WHERE h.inhrelid = x.indexrelid) AND ` + in + ` ORDER BY x.indrelid, i.relname`)
	if err != nil {
		return err
	}
	for _, r := range rows {
		// ON ONLY would build a partitioned table's index without its partitions'.
		n := dexCatStr(r["n"])
		def := strings.Replace(dexCatStr(r["d"]), "INDEX "+dexPGIdent(n)+" ON ONLY ", "INDEX "+dexPGIdent(n)+" ON ", 1)
		if ok, _ := dexBool(r["v"]); !ok {
			s.notes = append(s.notes, "On "+s.Connection+", the index "+n+" is not valid: its build failed or is still running.")
		}
		parts := map[string]string{"drop": "DROP INDEX " + qual(r), "body": norm(strings.Replace(def, "INDEX "+dexPGIdent(n)+" ON", "INDEX ON", 1))}
		if ok, _ := dexBool(r["v"]); !ok {
			parts["invalid"] = "1"
		}
		item(r, dexCmpItem{Kind: "index", Name: n, Def: def, Norm: norm(def), Parts: parts})
	}
	for _, i := range at {
		if o := &s.objs[i]; o.Kind == "table" || o.Kind == "foreign table" {
			o.Def = dexPGCreate(o, true)
		}
	}
	return nil
}

// dexPGCreate writes a table from its items. Foreign keys and indexes are statements of their own
// in a script, and lines of the same text when the table is shown.
func dexPGCreate(o *dexCmpObj, all bool) string {
	table := dexPGIdent(o.Schema) + "." + dexPGIdent(o.Base)
	var body, after []string
	unlogged, tail := "", ""
	for _, it := range o.Items {
		switch it.Kind {
		case "column":
			if o.Parts["bound"] == "" {
				body = append(body, "  "+it.Def)
			}
		case "constraint":
			body = append(body, "  "+it.Def)
		case "foreign key":
			if all {
				body = append(body, "  "+it.Def)
			}
		case "index":
			after = append(after, it.Def)
		case "option":
			switch it.Name {
			case "UNLOGGED":
				unlogged = "UNLOGGED "
			case "PARTITION OF":
			default:
				tail += " " + it.Def
			}
		}
	}
	if o.Kind == "foreign table" {
		unlogged = "FOREIGN "
	}
	sql := "CREATE " + unlogged + "TABLE " + table
	if o.Parts["bound"] != "" {
		sql += " PARTITION OF " + o.Parts["parent"]
		if len(body) > 0 {
			sql += " (\n" + strings.Join(body, ",\n") + "\n)"
		}
		sql += " " + o.Parts["bound"]
	} else {
		sql += " (\n" + strings.Join(body, ",\n") + "\n)"
	}
	sql += tail
	if all && len(after) > 0 {
		sql += ";\n" + strings.Join(after, ";\n")
	}
	return sql
}

// dexPGScriptTo is what to run on `to` so that it becomes like `from`.
func dexPGScriptTo(from, to *dexCmpSide) []dexCmpStmt {
	// A definition is written with the schema it was read from; run elsewhere, it names that one.
	re := func(s string) string {
		if from.Schema == to.Schema {
			return s
		}
		return dexPGUnqualify(s, from.Schema, to.Schema)
	}
	var first, drop, early, tables, late, fks, code, last []dexCmpStmt
	add := func(l *[]dexCmpStmt, obj, sql, loses string) { *l = append(*l, dexCmpStmt{obj, sql + ";", loses}) }
	for _, d := range dexCmpItems(from.options, to.options) {
		early = append(early, dexCmpStmt{Object: to.Database, SQL: "-- The " + d.Name + " is " + d.Left + " there and " + d.Right + " here. It is fixed when a database is created."})
	}
	// What is dropped and made again loses its triggers and rules.
	remade := map[string]bool{}
	for i := range from.objs {
		o := &from.objs[i]
		if p := to.find(o.Kind, o.Name); p != nil && (o.Kind == "view" || o.Kind == "matview") && p.Norm != o.Norm ||
			p != nil && o.Kind == "foreign table" && dexPGServer(o) != dexPGServer(p) {
			remade[o.Name] = true
		}
	}
	var views []*dexCmpObj
	for _, o := range dexPGByAge(from.objs) {
		p := to.find(o.Kind, o.Name)
		same := p != nil && p.Norm == o.Norm
		switch o.Kind {
		case "schema":
			if p == nil {
				add(&early, o.Name, o.Def, "")
			}
		case "extension":
			if p == nil {
				add(&early, o.Name, strings.Replace(o.Def, "EXTENSION ", "EXTENSION IF NOT EXISTS ", 1), "")
			} else if !same {
				add(&early, o.Name, "ALTER EXTENSION "+dexPGIdent(o.Name)+" UPDATE TO '"+o.Parts["version"]+"'", "")
			}
		case "type":
			if p == nil {
				add(&early, o.Name, re(o.Def), "")
			} else if !same {
				early = append(early, dexPGEnum(o, p)...)
			}
		case "composite type":
			if p == nil {
				add(&early, o.Name, re(o.Def), "")
			} else {
				early = append(early, dexPGComposite(o, p, re)...)
			}
		case "range type":
			if same {
				continue
			}
			if p != nil || strings.Contains(o.Def, "CANONICAL = ") {
				early = append(early, dexCmpStmt{Object: o.Name, SQL: "-- " + strings.ReplaceAll(re(o.Def), "\n", " ") + "\n-- A range type cannot be changed, and one with a canonical function needs that function first: make it by hand."})
				continue
			}
			for i := range from.objs { // the function that measures its ranges is needed first
				if f := &from.objs[i]; f.Kind == "function" && strings.Contains(o.Def, " SUBTYPE_DIFF = "+dexPGIdent(f.Schema)+"."+dexPGIdent(f.Base)) {
					add(&early, f.Name, re(f.Def), "")
				}
			}
			add(&early, o.Name, re(o.Def), "")
		case "domain":
			if p == nil {
				add(&early, o.Name, re(o.Def), "")
			} else {
				early = append(early, dexPGDomain(o, p, re)...)
			}
		case "sequence":
			if p == nil {
				add(&early, o.Name, re(o.Def), "")
				if own := o.Parts["owner"]; own != "" {
					add(&late, o.Name, re("ALTER SEQUENCE "+dexPGIdent(o.Schema)+"."+dexPGIdent(o.Base)+" OWNED BY "+own), "")
				}
			} else if !same {
				add(&early, o.Name, strings.Replace(re(o.Def), "CREATE SEQUENCE", "ALTER SEQUENCE", 1), "")
			}
		case "table", "foreign table":
			if p != nil && remade[o.Name] {
				add(&tables, o.Name, "DROP FOREIGN TABLE "+dexPGIdent(p.Schema)+"."+dexPGIdent(p.Base), "")
				p = nil
			}
			if p == nil {
				add(&tables, o.Name, re(dexPGCreate(o, false)), "")
				for _, it := range o.Items {
					if it.Kind == "index" {
						add(&late, o.Name, re(it.Def), "")
					} else if it.Kind == "foreign key" {
						add(&fks, o.Name, re("ALTER TABLE "+dexPGIdent(o.Schema)+"."+dexPGIdent(o.Base)+" ADD "+it.Def), "")
					}
				}
				continue
			}
			dexPGAlter(o, p, re, &drop, &tables, &late, &fks)
		case "view", "matview":
			if !same {
				views = append(views, o)
				if p != nil {
					add(&drop, o.Name, dexPGDropView(p), "")
				}
			} else if o.Kind == "matview" {
				dexPGAlter(o, p, re, &drop, &tables, &late, &fks)
			}
		case "trigger", "rule", "statistics":
			gone := remade[o.Table]
			if !same || gone {
				if p != nil && !gone {
					add(&first, o.Name, p.Parts["drop"], "")
				}
				add(&last, o.Name, re(o.Def), "")
				p = nil
			}
			if want := dexPGStateSQL(o); p == nil && want != "ENABLE" || p != nil && want != dexPGStateSQL(p) {
				on := dexPGIdent(o.Schema) + "." + dexPGIdent(o.Parts["on"])
				add(&last, o.Name, re("ALTER TABLE "+on+" "+want+" "+strings.ToUpper(o.Kind)+" "+dexPGIdent(o.Base)), "")
			}
		case "publication":
			if p != nil && dexPGAllTables(o) != dexPGAllTables(p) {
				add(&first, o.Name, "DROP PUBLICATION "+dexPGIdent(o.Name), "")
				p = nil
			}
			if p == nil {
				add(&last, o.Name, o.Def, "")
			} else {
				last = append(last, dexPGPublicationAlter(o, p)...)
			}
		default: // function, procedure
			if same {
				continue
			}
			if p != nil && p.Parts["result"] != o.Parts["result"] {
				add(&drop, o.Name, p.Parts["drop"], "")
			}
			add(&code, o.Name, re(o.Def), "")
		}
	}
	for _, v := range dexCmpViewOrder(views) {
		add(&code, v.Name, re(v.Def), "")
		for _, it := range v.Items {
			if it.Kind != "index" {
				continue
			}
			add(&code, v.Name, re(it.Def), "")
		}
	}
	// Last of all, when everything they are about is there. A view that is made again lost them.
	var meta []dexCmpStmt
	for i := range from.objs {
		o := &from.objs[i]
		p := to.find(o.Kind, o.Name)
		at := p
		if p == nil || remade[o.Name] {
			p = nil
			made := *o
			if from.Schema != to.Schema && made.Schema == from.Schema {
				made.Schema = to.Schema
				made.Parts = map[string]string{"drop": re(o.Parts["drop"])}
			}
			at = &made
		}
		meta = append(meta, dexPGMetaScript(o, p, at, re)...)
	}
	var tableDrops, seqDrops, typeDrops, fnDrops, endDrops []dexCmpStmt
	before := func(l *[]dexCmpStmt, obj, sql string) { *l = append([]dexCmpStmt{{obj, sql + ";", ""}}, *l...) }
	for _, o := range dexPGByAge(to.objs) {
		if from.find(o.Kind, o.Name) != nil {
			continue
		}
		n := dexPGIdent(o.Schema) + "." + dexPGIdent(o.Base)
		switch o.Kind {
		case "table":
			for _, it := range o.Items {
				if it.Kind == "foreign key" {
					add(&drop, o.Name, "ALTER TABLE "+n+" DROP CONSTRAINT "+dexPGIdent(it.Name), "")
				}
			}
			// Partitions are read after their parents and go before them.
			tableDrops = append([]dexCmpStmt{{o.Name, "DROP TABLE " + n + ";", "the table and its rows"}}, tableDrops...)
		case "view", "matview":
			add(&drop, o.Name, dexPGDropView(o), "")
		case "foreign table":
			tableDrops = append([]dexCmpStmt{{o.Name, "DROP FOREIGN TABLE " + n + ";", ""}}, tableDrops...)
		case "publication":
			add(&first, o.Name, "DROP PUBLICATION "+dexPGIdent(o.Name), "")
		case "trigger", "rule", "statistics":
			if dexPGHas(from, o.Table) && !remade[o.Table] {
				add(&first, o.Name, o.Parts["drop"], "")
			}
		case "function", "procedure":
			// After what is made of it, else before what it takes and returns.
			used := slices.ContainsFunc(to.objs, func(x dexCmpObj) bool {
				return (x.Kind == "table" || x.Kind == "foreign table" || dexPGTypeKinds[x.Kind]) && dexHasWord(x.Def, dexPGIdent(o.Schema)+"."+dexPGIdent(o.Base))
			})
			if used {
				add(&fnDrops, o.Name, o.Parts["drop"], "")
			} else {
				add(&last, o.Name, o.Parts["drop"], "")
			}
		case "sequence":
			// One that a column owns goes with the column.
			t := from.find("table", o.Table)
			if o.Parts["owner"] == "" || (t != nil && dexIndexOf(dexCmpColumns(t.Items), o.Parts["column"]) >= 0) {
				add(&seqDrops, o.Name, "DROP SEQUENCE "+n, "the sequence's position")
			}
		case "type", "composite type", "range type":
			before(&typeDrops, o.Name, "DROP TYPE "+n) // a type goes before those it is made of
		case "domain":
			before(&typeDrops, o.Name, "DROP DOMAIN "+n)
		case "extension":
			before(&endDrops, o.Name, "DROP EXTENSION "+dexPGIdent(o.Name))
		case "schema":
			before(&endDrops, o.Name, "DROP SCHEMA "+dexPGIdent(o.Name))
		}
	}
	var out []dexCmpStmt
	for _, l := range [][]dexCmpStmt{first, drop, early, tables, late, fks, code, last, meta, tableDrops, seqDrops, typeDrops, fnDrops, endDrops} {
		out = append(out, l...)
	}
	return out
}

func dexPGDropView(o *dexCmpObj) string {
	kind := "VIEW "
	if o.Kind == "matview" {
		kind = "MATERIALIZED VIEW "
	}
	return "DROP " + kind + dexPGIdent(o.Schema) + "." + dexPGIdent(o.Base)
}

// dexPGEnum adds the labels a type is missing. PostgreSQL cannot remove or reorder one.
func dexPGEnum(o, p *dexCmpObj) []dexCmpStmt {
	want, have := strings.Split(o.Parts["labels"], "\x00"), strings.Split(p.Parts["labels"], "\x00")
	n := dexPGIdent(p.Schema) + "." + dexPGIdent(p.Base)
	var out []dexCmpStmt
	var kept []string
	for i, l := range want {
		if dexIndexOf(have, l) >= 0 {
			kept = append(kept, l)
			continue
		}
		place := ""
		if i > 0 {
			place = " AFTER " + dexQuoteLiteral(dexPostgres, want[i-1])
		} else if len(have) > 0 {
			place = " BEFORE " + dexQuoteLiteral(dexPostgres, have[0])
		}
		out = append(out, dexCmpStmt{Object: o.Name, SQL: "ALTER TYPE " + n + " ADD VALUE " + dexQuoteLiteral(dexPostgres, l) + place + ";"})
	}
	if strings.Join(kept, "\x00") != strings.Join(have, "\x00") {
		out = append(out, dexCmpStmt{Object: o.Name, SQL: "-- " + n + " has labels to remove or to reorder. PostgreSQL cannot do that: make a new type and convert the columns to it."})
	}
	return out
}

func dexPGAlter(o, p *dexCmpObj, re func(string) string, drop, tables, late, fks *[]dexCmpStmt) {
	n := dexPGIdent(p.Schema) + "." + dexPGIdent(p.Base)
	foreign := o.Kind == "foreign table"
	table := "ALTER TABLE " + n
	if foreign {
		table = "ALTER FOREIGN TABLE " + n
	}
	put := func(l *[]dexCmpStmt, sql, loses string) { *l = append(*l, dexCmpStmt{o.Name, sql + ";", loses}) }
	get := func(items []dexCmpItem, kind, name string) dexCmpItem {
		for _, it := range items {
			if it.Kind == kind && it.Name == name {
				return it
			}
		}
		return dexCmpItem{}
	}
	for _, d := range dexCmpItems(o.Items, p.Items) {
		have, want := d.Right != "", d.Left != ""
		a, b := get(o.Items, d.Kind, d.Name), get(p.Items, d.Kind, d.Name)
		col := table + " ALTER COLUMN " + dexPGIdent(d.Name) + " "
		switch {
		case d.State == dexCmpRenamed || d.State == dexCmpOrder || dexPGMetaKinds[d.Kind]:
		case d.Kind == "index":
			if have {
				put(drop, b.Parts["drop"], "")
			}
			if want {
				put(late, re(d.Left), "")
			}
		case d.Kind == "constraint" || d.Kind == "foreign key":
			if have && d.Kind == "foreign key" {
				// Before any other drop: the key it points at may go too.
				*drop = append([]dexCmpStmt{{Object: o.Name, SQL: table + " DROP CONSTRAINT " + dexPGIdent(d.Name) + ";"}}, *drop...)
			} else if have {
				put(drop, table+" DROP CONSTRAINT "+dexPGIdent(d.Name), "")
			}
			if want && d.Kind == "foreign key" {
				put(fks, table+" ADD "+re(d.Left), "")
			} else if want {
				put(late, table+" ADD "+re(d.Left), "")
			}
		case d.Kind == "column" && !have:
			put(tables, table+" ADD COLUMN "+re(d.Left), "")
		case d.Kind == "column" && !want:
			put(tables, table+" DROP COLUMN "+dexPGIdent(d.Name), "the values of "+d.Name)
		case d.Kind == "column" && a.Parts["generated"] != b.Parts["generated"]:
			put(tables, table+" DROP COLUMN "+dexPGIdent(d.Name)+", ADD COLUMN "+re(d.Left), "the values of "+d.Name)
		case d.Kind == "column":
			x, y := a.Parts, b.Parts
			retype := x["type"] != y["type"] && re(x["type"]) != y["type"]
			if y["default"] != "" && (retype || x["default"] == "") {
				put(tables, col+"DROP DEFAULT", "")
			}
			if retype {
				using := " USING " + dexPGIdent(d.Name) + "::" + re(strings.SplitN(x["type"], " COLLATE ", 2)[0])
				if foreign { // it has no rows here to convert
					using = ""
				}
				put(tables, col+"TYPE "+re(x["type"])+using, "")
			}
			if sql := dexPGOptionsAlter(x["options"], y["options"]); sql != "" {
				put(tables, col+sql, "")
			}
			if x["default"] != "" && (retype || re(x["default"]) != y["default"]) {
				put(tables, col+"SET DEFAULT "+re(x["default"]), "")
			}
			if x["notnull"] != y["notnull"] {
				put(tables, col+map[bool]string{true: "SET NOT NULL", false: "DROP NOT NULL"}[x["notnull"] != ""], "")
			}
			if x["identity"] != y["identity"] {
				switch {
				case y["identity"] == "":
					put(tables, col+"ADD "+x["identity"], "")
				case x["identity"] == "":
					put(tables, col+"DROP IDENTITY", "")
				default:
					put(tables, col+"SET "+strings.TrimSuffix(x["identity"], " AS IDENTITY"), "")
				}
			}
		case d.Name == "OPTIONS":
			put(tables, table+" "+dexPGOptionsAlter(a.Parts["options"], b.Parts["options"]), "")
		case d.Name == "UNLOGGED":
			put(tables, table+" SET "+map[bool]string{true: "UNLOGGED", false: "LOGGED"}[want], "")
		case d.Name == "storage parameters":
			if have {
				var names []string
				for _, kv := range strings.Split(strings.TrimSuffix(strings.TrimPrefix(d.Right, "WITH ("), ")"), ", ") {
					names = append(names, strings.SplitN(kv, "=", 2)[0])
				}
				put(tables, table+" RESET ("+strings.Join(names, ", ")+")", "")
			}
			if want {
				put(tables, table+" SET "+strings.TrimPrefix(d.Left, "WITH "), "")
			}
		default:
			*tables = append(*tables, dexCmpStmt{Object: o.Name, SQL: "-- " + n + ": how it is partitioned or inherits differs. That needs a new table and a copy of the rows."})
		}
	}
}
