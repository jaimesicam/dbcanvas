package main

// Schema compare, PostgreSQL: what stands beside the tables. Composite and range types, rules,
// extended statistics, publications, the options of a foreign table, and whether a trigger is on.

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// ---------------------------------------------------------------- foreign tables

// dexPGOptionsOf reads an options column as [name, value] pairs.
func dexPGOptionsOf(col string) string {
	return `(SELECT json_agg(json_build_array(x.option_name, x.option_value)) FROM pg_catalog.pg_options_to_table(` + col + `) x)::text`
}

func dexPGOptions(pairs [][]string) string {
	var out []string
	for _, p := range pairs {
		out = append(out, dexPGIdent(p[0])+" "+dexQuoteLiteral(dexPostgres, p[1]))
	}
	return "OPTIONS (" + strings.Join(out, ", ") + ")"
}

// dexPGOptionsAlter is what makes the options b like a, "" when they are.
func dexPGOptionsAlter(a, b string) string {
	want, have := dexPGPairs(a), dexPGPairs(b)
	value := func(list [][]string, name string) (string, bool) {
		for _, p := range list {
			if p[0] == name {
				return p[1], true
			}
		}
		return "", false
	}
	var out []string
	for _, p := range have {
		if _, ok := value(want, p[0]); !ok {
			out = append(out, "DROP "+dexPGIdent(p[0]))
		}
	}
	for _, p := range want {
		v, ok := value(have, p[0])
		if ok && v == p[1] {
			continue
		}
		do := "ADD "
		if ok {
			do = "SET "
		}
		out = append(out, do+dexPGIdent(p[0])+" "+dexQuoteLiteral(dexPostgres, p[1]))
	}
	if len(out) == 0 {
		return ""
	}
	return "OPTIONS (" + strings.Join(out, ", ") + ")"
}

func dexPGServer(o *dexCmpObj) string {
	for _, it := range o.Items {
		if it.Name == "SERVER" {
			return it.Norm
		}
	}
	return ""
}

// dexPGHas says whether a side has a table or view of this name.
func dexPGHas(s *dexCmpSide, name string) bool {
	return slices.ContainsFunc([]string{"table", "foreign table", "view", "matview"}, func(k string) bool { return s.find(k, name) != nil })
}

// ---------------------------------------------------------------- types

var dexPGTypeKinds = map[string]bool{"type": true, "composite type": true, "range type": true, "domain": true}

// dexPGByAge is the objects in their order, with the types among them oldest first: a type can only
// be made of older ones.
func dexPGByAge(objs []dexCmpObj) []*dexCmpObj {
	out := make([]*dexCmpObj, len(objs))
	var at []int
	var types []*dexCmpObj
	for i := range objs {
		out[i] = &objs[i]
		if dexPGTypeKinds[objs[i].Kind] {
			at, types = append(at, i), append(types, &objs[i])
		}
	}
	oid := func(o *dexCmpObj) int64 { n, _ := strconv.ParseInt(o.Parts["oid"], 10, 64); return n }
	sort.SliceStable(types, func(i, j int) bool { return oid(types[i]) < oid(types[j]) })
	for i, k := range at {
		out[k] = types[i]
	}
	return out
}

func dexPGReadComposites(in, notExt string, read dexPGReadFn, norm func(string) string, obj func(string, map[string]any, string) *dexCmpObj, qual func(map[string]any) string) error {
	rows, err := read(`SELECT t.oid::bigint AS o, n.nspname AS s, t.typname AS n,
	    (SELECT json_agg(json_build_array(a.attname, pg_catalog.format_type(a.atttypid, a.atttypmod), CASE WHEN a.attcollation <> y.typcollation THEN quote_ident(cn.nspname) || '.' || quote_ident(co.collname) ELSE '' END) ORDER BY a.attnum)
	       FROM pg_catalog.pg_attribute a JOIN pg_catalog.pg_type y ON y.oid = a.atttypid LEFT JOIN pg_catalog.pg_collation co ON co.oid = a.attcollation
	       LEFT JOIN pg_catalog.pg_namespace cn ON cn.oid = co.collnamespace WHERE a.attrelid = t.typrelid AND a.attnum > 0 AND NOT a.attisdropped)::text AS at
	  FROM dex, pg_catalog.pg_type t JOIN pg_catalog.pg_namespace n ON n.oid = t.typnamespace JOIN pg_catalog.pg_class c ON c.oid = t.typrelid
	  WHERE t.typtype = 'c' AND c.relkind = 'c' AND ` + in + notExt + ` ORDER BY 2, 3`)
	for _, r := range rows {
		o := obj("composite type", r, "")
		o.Norm, o.Parts["oid"] = "", dexCatStr(r["o"])
		var defs []string
		for _, a := range dexPGPairs(r["at"]) {
			ty := a[1]
			if a[2] != "" {
				ty += " COLLATE " + a[2]
			}
			def := dexPGIdent(a[0]) + " " + ty
			defs = append(defs, def)
			o.Items = append(o.Items, dexCmpItem{Kind: "attribute", Name: a[0], Def: def, Norm: norm(def), Parts: map[string]string{"type": ty}})
		}
		o.Def = "CREATE TYPE " + qual(r) + " AS (" + strings.Join(defs, ", ") + ")"
	}
	return err
}

// dexPGComposite changes a composite type in place. Its attributes keep their order.
func dexPGComposite(o, p *dexCmpObj, re func(string) string) []dexCmpStmt {
	alter := "ALTER TYPE " + dexPGIdent(p.Schema) + "." + dexPGIdent(p.Base) + " "
	var out []dexCmpStmt
	add := func(sql, loses string) { out = append(out, dexCmpStmt{o.Name, alter + sql + ";", loses}) }
	for _, d := range dexCmpItems(o.Items, p.Items) {
		if d.Kind != "attribute" {
			continue
		}
		switch {
		case d.Right == "":
			add("ADD ATTRIBUTE "+re(d.Left), "")
		case d.Left == "":
			add("DROP ATTRIBUTE "+dexPGIdent(d.Name), "the values of "+d.Name+" in the columns of this type")
		default:
			for _, it := range o.Items {
				if it.Kind == d.Kind && it.Name == d.Name && re(it.Def) != d.Right {
					add("ALTER ATTRIBUTE "+dexPGIdent(d.Name)+" TYPE "+re(it.Parts["type"]), "")
				}
			}
		}
	}
	return out
}

// dexPGReadRanges reads the range types. PostgreSQL 13 has no multirange column, so it is read by name.
func dexPGReadRanges(in, notExt string, read dexPGReadFn, obj func(string, map[string]any, string) *dexCmpObj, qual func(map[string]any) string) error {
	rows, err := read(`SELECT t.oid::bigint AS o, n.nspname AS s, t.typname AS n, pg_catalog.format_type(r.rngsubtype, NULL) AS "SUBTYPE",
	    CASE WHEN NOT oc.opcdefault THEN quote_ident(oq.nspname) || '.' || quote_ident(oc.opcname) END AS "SUBTYPE_OPCLASS",
	    CASE WHEN r.rngcollation <> st.typcollation THEN quote_ident(cn.nspname) || '.' || quote_ident(co.collname) END AS "COLLATION",
	    CASE WHEN r.rngcanonical <> 0 THEN r.rngcanonical::text END AS "CANONICAL", CASE WHEN r.rngsubdiff <> 0 THEN r.rngsubdiff::text END AS "SUBTYPE_DIFF",
	    quote_ident(mn.nspname) || '.' || quote_ident(mt.typname) AS "MULTIRANGE_TYPE_NAME"
	  FROM dex, pg_catalog.pg_range r JOIN pg_catalog.pg_type t ON t.oid = r.rngtypid JOIN pg_catalog.pg_namespace n ON n.oid = t.typnamespace
	  JOIN pg_catalog.pg_type st ON st.oid = r.rngsubtype JOIN pg_catalog.pg_opclass oc ON oc.oid = r.rngsubopc JOIN pg_catalog.pg_namespace oq ON oq.oid = oc.opcnamespace
	  LEFT JOIN pg_catalog.pg_collation co ON co.oid = r.rngcollation LEFT JOIN pg_catalog.pg_namespace cn ON cn.oid = co.collnamespace
	  LEFT JOIN pg_catalog.pg_type mt ON mt.oid = (to_jsonb(r) ->> 'rngmultitypid')::oid LEFT JOIN pg_catalog.pg_namespace mn ON mn.oid = mt.typnamespace
	  WHERE ` + in + notExt + ` ORDER BY 2, 3`)
	for _, r := range rows {
		var opts []string
		for _, k := range []string{"SUBTYPE", "SUBTYPE_OPCLASS", "COLLATION", "CANONICAL", "SUBTYPE_DIFF", "MULTIRANGE_TYPE_NAME"} {
			if v := dexCatStr(r[strings.ToLower(k)]); v != "" {
				opts = append(opts, k+" = "+v)
			}
		}
		obj("range type", r, "CREATE TYPE "+qual(r)+" AS RANGE ("+strings.Join(opts, ", ")+")").Parts["oid"] = dexCatStr(r["o"])
	}
	return err
}

// ---------------------------------------------------------------- triggers, rules, statistics

// dexPGState notes on a trigger or a rule that it does not fire as it was made to.
func dexPGState(o *dexCmpObj, r map[string]any) {
	o.Parts["on"] = dexCatStr(r["t"])
	x := map[string][2]string{"D": {"disabled", "DISABLE"}, "R": {"fires only while changes are replicated", "ENABLE REPLICA"},
		"A": {"fires also while changes are replicated", "ENABLE ALWAYS"}}[dexCatStr(r["e"])]
	if x[0] != "" {
		o.Items = append(o.Items, dexCmpItem{Kind: "state", Def: x[0], Norm: x[0], Parts: map[string]string{"sql": x[1]}})
	}
}

func dexPGStateSQL(o *dexCmpObj) string {
	for _, it := range o.Items {
		if it.Kind == "state" {
			return it.Parts["sql"]
		}
	}
	return "ENABLE"
}

func dexPGReadRules(in, notExt string, read dexPGReadFn, obj func(string, map[string]any, string) *dexCmpObj, name func(schema, n string) string) error {
	rows, err := read(`SELECT n.nspname AS s, c.relname AS t, r.rulename AS n, pg_catalog.pg_get_ruledef(r.oid) AS d, r.ev_enabled::text AS e
	  FROM dex, pg_catalog.pg_rewrite r JOIN pg_catalog.pg_class c ON c.oid = r.ev_class JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
	  WHERE r.rulename <> '_RETURN' AND ` + in + notExt + ` ORDER BY 1, 2, 3`)
	for _, r := range rows {
		o := obj("rule", r, strings.TrimSuffix(strings.TrimSpace(dexCatStr(r["d"])), ";"))
		o.Table = name(o.Schema, dexCatStr(r["t"]))
		o.Name = o.Base + " on " + o.Table
		o.Parts["drop"] = "DROP RULE " + dexPGIdent(o.Base) + " ON " + dexPGIdent(o.Schema) + "." + dexPGIdent(dexCatStr(r["t"]))
		dexPGState(o, r)
	}
	return err
}

func dexPGReadStatistics(in, notExt string, read dexPGReadFn, obj func(string, map[string]any, string) *dexCmpObj, name func(schema, n string) string) error {
	rows, err := read(`SELECT sn.nspname AS s, x.stxname AS n, n.nspname AS ts, c.relname AS t, pg_catalog.pg_get_statisticsobjdef(x.oid) AS d
	  FROM dex, pg_catalog.pg_statistic_ext x JOIN pg_catalog.pg_namespace sn ON sn.oid = x.stxnamespace JOIN pg_catalog.pg_class c ON c.oid = x.stxrelid
	  JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace WHERE ` + in + notExt + ` ORDER BY 1, 2`)
	for _, r := range rows {
		o := obj("statistics", r, dexCatStr(r["d"]))
		o.Table = name(dexCatStr(r["ts"]), dexCatStr(r["t"]))
		o.Parts["drop"] = "DROP STATISTICS " + dexPGIdent(o.Schema) + "." + dexPGIdent(o.Base)
	}
	return err
}

// ---------------------------------------------------------------- publications

// A publication belongs to the database. Column lists, row filters and whole schemas came with
// PostgreSQL 15, and generated columns with 18.
func dexPGReadPublications(s *dexCmpSide, read dexPGReadFn) error {
	rows, err := read(`SELECT p.oid::bigint AS o, p.pubname AS n, p.puballtables AS al, p.pubviaroot AS ro, to_jsonb(p) ->> 'pubgencols' AS ge, current_setting('server_version_num')::int AS v,
	    p.pubinsert, p.pubupdate, p.pubdelete, p.pubtruncate
	  FROM dex, pg_catalog.pg_publication p ORDER BY 2`)
	if err != nil || len(rows) == 0 {
		return err
	}
	at := map[string]int{}
	var pubs []dexCmpObj
	for _, r := range rows {
		n := dexCatStr(r["n"])
		o := dexCmpObj{Kind: "publication", Name: n, Base: n}
		add := func(name, def string) {
			o.Items = append(o.Items, dexCmpItem{Kind: "option", Name: name, Def: def, Norm: def})
		}
		if on, _ := dexBool(r["al"]); on {
			add("ALL TABLES", "FOR ALL TABLES")
		}
		var ops []string // put together here: with these words in it the statement would pass for a write
		for _, op := range []string{"insert", "update", "delete", "truncate"} {
			if on, _ := dexBool(r["pub"+op]); on {
				ops = append(ops, op)
			}
		}
		add("publish", "publish = '"+strings.Join(ops, ", ")+"'")
		if on, _ := dexBool(r["ro"]); on {
			add("publish_via_partition_root", "publish_via_partition_root = true")
		}
		if g := dexCatStr(r["ge"]); g != "" && g != "n" && g != "false" {
			add("publish_generated_columns", "publish_generated_columns = stored")
		}
		at[dexCatStr(r["o"])] = len(pubs)
		pubs = append(pubs, o)
	}
	recent := false
	if v, ok := dexInt(rows[0]["v"]); ok {
		recent = v >= 150000
	}
	extra := `'' AS cols, '' AS q`
	if recent {
		extra = `(SELECT string_agg(quote_ident(a.attname), ', ' ORDER BY a.attnum) FROM pg_catalog.pg_attribute a WHERE a.attrelid = r.prrelid AND a.attnum = ANY (r.prattrs::pg_catalog.int2[])) AS cols,
	    pg_catalog.pg_get_expr(r.prqual, r.prrelid) AS q`
	}
	rows, err = read(`SELECT r.prpubid::bigint AS o, n.nspname AS s, c.relname AS n, ` + extra + ` FROM dex, pg_catalog.pg_publication_rel r
	  JOIN pg_catalog.pg_class c ON c.oid = r.prrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace ORDER BY 2, 3`)
	if err != nil {
		return err
	}
	for _, r := range rows {
		n := dexPGIdent(dexCatStr(r["s"])) + "." + dexPGIdent(dexCatStr(r["n"]))
		def := "TABLE " + n
		if c := dexCatStr(r["cols"]); c != "" {
			def += " (" + c + ")"
		}
		if q := dexCatStr(r["q"]); q != "" {
			def += " WHERE (" + q + ")"
		}
		o := &pubs[at[dexCatStr(r["o"])]]
		o.Items = append(o.Items, dexCmpItem{Kind: "published table", Name: dexCatStr(r["s"]) + "." + dexCatStr(r["n"]), Def: def, Norm: def, Parts: map[string]string{"table": n}})
	}
	if recent {
		rows, err = read(`SELECT r.pnpubid::bigint AS o, n.nspname AS n FROM dex, pg_catalog.pg_publication_namespace r JOIN pg_catalog.pg_namespace n ON n.oid = r.pnnspid ORDER BY 2`)
		if err != nil {
			return err
		}
		for _, r := range rows {
			n := dexCatStr(r["n"])
			def := "TABLES IN SCHEMA " + dexPGIdent(n)
			o := &pubs[at[dexCatStr(r["o"])]]
			o.Items = append(o.Items, dexCmpItem{Kind: "published schema", Name: n, Def: def, Norm: def})
		}
	}
	for i := range pubs {
		o := &pubs[i]
		o.Def = "CREATE PUBLICATION " + dexPGIdent(o.Name)
		if dexPGAllTables(o) {
			o.Def += " FOR ALL TABLES"
		} else if l := dexPGPublished(o); l != "" {
			o.Def += " FOR " + l
		}
		o.Def += " WITH (" + strings.Join(dexPGPublishOptions(o), ", ") + ")"
	}
	s.objs = append(s.objs, pubs...)
	return nil
}

func dexPGAllTables(o *dexCmpObj) bool {
	return slices.ContainsFunc(o.Items, func(it dexCmpItem) bool { return it.Name == "ALL TABLES" && it.Kind == "option" })
}

// dexPGPublished is the list after FOR or SET, with the word TABLE once: PostgreSQL 14 takes no more.
func dexPGPublished(o *dexCmpObj) string {
	var out []string
	for _, it := range o.Items {
		if it.Kind == "published table" && len(out) > 0 {
			out = append(out, strings.TrimPrefix(it.Def, "TABLE "))
		} else if it.Kind != "option" {
			out = append(out, it.Def)
		}
	}
	return strings.Join(out, ", ")
}

func dexPGPublishOptions(o *dexCmpObj) (out []string) {
	for _, it := range o.Items {
		if it.Kind == "option" && it.Name != "ALL TABLES" {
			out = append(out, it.Def)
		}
	}
	return out
}

// dexPGPublicationAlter makes the publication p like o. Neither is one of all tables, or both are.
func dexPGPublicationAlter(o, p *dexCmpObj) []dexCmpStmt {
	alter := "ALTER PUBLICATION " + dexPGIdent(p.Name) + " "
	var out []dexCmpStmt
	add := func(sql string) { out = append(out, dexCmpStmt{Object: o.Name, SQL: alter + sql + ";"}) }
	lists, options := false, []string{}
	for _, d := range dexCmpItems(o.Items, p.Items) {
		switch {
		case d.Kind != "option":
			lists = true
		case d.Left != "":
			options = append(options, d.Left)
		default:
			options = append(options, d.Name+" = "+map[string]string{"publish_via_partition_root": "false", "publish_generated_columns": "none"}[d.Name])
		}
	}
	if lists {
		if l := dexPGPublished(o); l != "" {
			add("SET " + l)
		} else {
			for _, it := range p.Items {
				if it.Kind == "published table" {
					add("DROP TABLE " + it.Parts["table"])
				} else if it.Kind == "published schema" {
					add("DROP " + it.Def)
				}
			}
		}
	}
	if len(options) > 0 {
		add(fmt.Sprintf("SET (%s)", strings.Join(options, ", ")))
	}
	return out
}
