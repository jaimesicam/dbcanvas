package main

// Schema compare, PostgreSQL: what is around a definition. Domains are objects of their own.
// Comments, owners, privileges and row security belong to one, and are items of it: a table with
// the same columns and another policy is not the same table.

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

type dexPGReadFn func(string) ([]map[string]any, error)

// dexPGMetaKinds are the items that dexPGMetaScript writes, not dexPGAlter.
var dexPGMetaKinds = map[string]bool{"comment": true, "owner": true, "privilege": true, "row security": true, "policy": true}

func dexPGReadDomains(in, notExt string, read dexPGReadFn, obj func(string, map[string]any, string) *dexCmpObj, qual func(map[string]any) string) error {
	rows, err := read(`SELECT t.oid::bigint AS o, n.nspname AS s, t.typname AS n, pg_catalog.format_type(t.typbasetype, t.typtypmod) AS ty, t.typnotnull AS nn, t.typdefault AS de,
	    CASE WHEN t.typcollation <> b.typcollation THEN quote_ident(cn.nspname) || '.' || quote_ident(co.collname) END AS co,
	    (SELECT json_agg(json_build_array(k.conname, pg_catalog.pg_get_constraintdef(k.oid)) ORDER BY k.conname) FROM pg_catalog.pg_constraint k WHERE k.contypid = t.oid AND k.contype = 'c')::text AS ck
	  FROM dex, pg_catalog.pg_type t JOIN pg_catalog.pg_namespace n ON n.oid = t.typnamespace JOIN pg_catalog.pg_type b ON b.oid = t.typbasetype
	  LEFT JOIN pg_catalog.pg_collation co ON co.oid = t.typcollation LEFT JOIN pg_catalog.pg_namespace cn ON cn.oid = co.collnamespace
	  WHERE t.typtype = 'd' AND ` + in + notExt + ` ORDER BY 1, 2`)
	for _, r := range rows {
		typ := dexCatStr(r["ty"])
		if c := dexCatStr(r["co"]); c != "" {
			typ += " COLLATE " + c
		}
		o := obj("domain", r, "")
		o.Norm, o.Parts["oid"] = "", dexCatStr(r["o"])
		add := func(kind, name, def string) {
			norm := def
			if o.Schema != "" {
				norm = strings.ReplaceAll(def, dexPGIdent(o.Schema)+".", "")
			}
			o.Items = append(o.Items, dexCmpItem{Kind: kind, Name: name, Def: def, Norm: norm})
		}
		add("option", "type", typ)
		o.Def = "CREATE DOMAIN " + qual(r) + " AS " + typ
		if d := dexCatStr(r["de"]); d != "" {
			add("option", "default", "DEFAULT "+d)
			o.Def += " DEFAULT " + d
		}
		if nn, _ := dexBool(r["nn"]); nn {
			add("option", "not null", "NOT NULL")
			o.Def += " NOT NULL"
		}
		for _, c := range dexPGPairs(r["ck"]) {
			def := "CONSTRAINT " + dexPGIdent(c[0]) + " " + c[1]
			add("constraint", c[0], def)
			o.Def += " " + def
		}
	}
	return err
}

func dexPGPairs(v any) [][]string {
	var out [][]string
	_ = json.Unmarshal([]byte(dexCatStr(v)), &out)
	return out
}

// dexPGMetaAt is one object's place in the reads below: its kind, and its name as the read gives it.
type dexPGMetaAt struct{ kind, schema, name string }

// dexPGReadMeta adds comments, owners, privileges and row security to the objects already read.
func dexPGReadMeta(s *dexCmpSide, in, onRel string, read dexPGReadFn, norm func(string) string) error {
	at := map[dexPGMetaAt]int{}
	for i, o := range s.objs {
		n := o.Base
		if o.Kind == "function" || o.Kind == "procedure" {
			n = strings.TrimPrefix(o.Parts["drop"], "DROP "+strings.ToUpper(o.Kind)+" "+dexPGIdent(o.Schema)+".")
		}
		at[dexPGMetaAt{o.Kind, o.Schema, n}] = i
	}
	add := func(k dexPGMetaAt, it dexCmpItem) {
		if i, ok := at[k]; ok {
			s.objs[i].Items = append(s.objs[i].Items, it)
		}
	}
	if s.only != "" { // the table alone
		in += " AND false"
	}
	const rel = `CASE c.relkind WHEN 'v' THEN 'view' WHEN 'm' THEN 'matview' WHEN 'S' THEN 'sequence' WHEN 'f' THEN 'foreign table' ELSE 'table' END`
	const args = `quote_ident(p.proname) || '(' || pg_catalog.pg_get_function_identity_arguments(p.oid) || ')'`
	const proc = `CASE p.prokind WHEN 'p' THEN 'procedure' ELSE 'function' END`

	// One row for each object: its owner, its comment, and its privileges as [grantee, privilege,
	// may grant]. acldefault gives what an object nobody granted anything on has.
	acl := func(col, typ, owner string) string {
		return `(SELECT json_agg(json_build_array(CASE WHEN x.grantee = 0 THEN 'PUBLIC' ELSE pg_catalog.pg_get_userbyid(x.grantee) END, x.privilege_type, x.is_grantable::text) ORDER BY 1)
		  FROM pg_catalog.aclexplode(COALESCE(` + col + `, pg_catalog.acldefault('` + typ + `', ` + owner + `))) x)::text`
	}
	rows, err := read(`SELECT 'schema' AS k, n.nspname AS s, n.nspname AS n, pg_catalog.pg_get_userbyid(n.nspowner) AS ow, pg_catalog.obj_description(n.oid, 'pg_namespace') AS co, ` + acl("n.nspacl", "n", "n.nspowner") + ` AS acl
	  FROM dex, pg_catalog.pg_namespace n WHERE ` + in + `
	UNION ALL SELECT ` + rel + `, n.nspname, c.relname, pg_catalog.pg_get_userbyid(c.relowner), pg_catalog.obj_description(c.oid, 'pg_class'),
	    CASE c.relkind WHEN 'S' THEN ` + acl("c.relacl", "s", "c.relowner") + ` ELSE ` + acl("c.relacl", "r", "c.relowner") + ` END
	  FROM dex, pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind IN ('r','p','v','m','f','S') AND ` + onRel + `
	UNION ALL SELECT ` + proc + `, n.nspname, ` + args + `, pg_catalog.pg_get_userbyid(p.proowner), pg_catalog.obj_description(p.oid, 'pg_proc'), ` + acl("p.proacl", "f", "p.proowner") + `
	  FROM dex, pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace WHERE p.prokind IN ('f','p','w') AND ` + in + `
	UNION ALL SELECT CASE t.typtype WHEN 'd' THEN 'domain' WHEN 'c' THEN 'composite type' WHEN 'r' THEN 'range type' ELSE 'type' END, n.nspname, t.typname, pg_catalog.pg_get_userbyid(t.typowner), pg_catalog.obj_description(t.oid, 'pg_type'), ` + acl("t.typacl", "T", "t.typowner") + `
	  FROM dex, pg_catalog.pg_type t JOIN pg_catalog.pg_namespace n ON n.oid = t.typnamespace WHERE (t.typtype IN ('d','e','r') OR t.typtype = 'c' AND EXISTS (SELECT 1 FROM pg_catalog.pg_class tc WHERE tc.oid = t.typrelid AND tc.relkind = 'c')) AND ` + in)
	if err != nil {
		return err
	}
	for _, r := range rows {
		k := dexPGMetaAt{dexCatStr(r["k"]), dexCatStr(r["s"]), dexCatStr(r["n"])}
		if c := dexCatStr(r["co"]); c != "" {
			add(k, dexCmpItem{Kind: "comment", Def: c, Norm: c})
		}
		owner := dexCatStr(r["ow"])
		add(k, dexCmpItem{Kind: "owner", Def: owner, Norm: owner})
		for _, it := range dexPGGrants(dexPGPairs(r["acl"]), owner, "") {
			add(k, it)
		}
	}

	rows, err = read(`SELECT ` + rel + ` AS k, n.nspname AS s, c.relname AS n, a.attname AS a, pg_catalog.pg_get_userbyid(c.relowner) AS ow, pg_catalog.col_description(c.oid, a.attnum) AS co,
	    CASE WHEN a.attacl IS NOT NULL THEN ` + acl("a.attacl", "c", "c.relowner") + ` END AS acl
	  FROM dex, pg_catalog.pg_attribute a JOIN pg_catalog.pg_class c ON c.oid = a.attrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
	  WHERE c.relkind IN ('r','p','v','m','f') AND a.attnum > 0 AND NOT a.attisdropped AND (a.attacl IS NOT NULL OR pg_catalog.col_description(c.oid, a.attnum) IS NOT NULL) AND ` + onRel + ` ORDER BY 2, 3, a.attnum`)
	if err != nil {
		return err
	}
	for _, r := range rows {
		k := dexPGMetaAt{dexCatStr(r["k"]), dexCatStr(r["s"]), dexCatStr(r["n"])}
		col := dexCatStr(r["a"])
		if c := dexCatStr(r["co"]); c != "" {
			add(k, dexCmpItem{Kind: "comment", Name: col, Def: c, Norm: c, Parts: map[string]string{"column": col}})
		}
		for _, it := range dexPGGrants(dexPGPairs(r["acl"]), dexCatStr(r["ow"]), col) {
			add(k, it)
		}
	}

	rows, err = read(`SELECT n.nspname AS s, c.relname AS n, c.relrowsecurity AS e, c.relforcerowsecurity AS f FROM dex, pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
	  WHERE c.relkind IN ('r','p') AND (c.relrowsecurity OR c.relforcerowsecurity) AND ` + onRel)
	if err != nil {
		return err
	}
	for _, r := range rows {
		k := dexPGMetaAt{"table", dexCatStr(r["s"]), dexCatStr(r["n"])}
		for _, x := range [][2]string{{"e", "ENABLE"}, {"f", "FORCE"}} {
			if on, _ := dexBool(r[x[0]]); on {
				add(k, dexCmpItem{Kind: "row security", Name: strings.ToLower(x[1]), Def: x[1] + " ROW LEVEL SECURITY", Norm: x[1]})
			}
		}
	}
	rows, err = read(`SELECT n.nspname AS s, c.relname AS n, p.polname AS p, p.polpermissive AS pe, p.polcmd::text AS cmd,
	    (SELECT string_agg(CASE WHEN o = 0 THEN 'PUBLIC' ELSE quote_ident(pg_catalog.pg_get_userbyid(o)) END, ', ' ORDER BY o) FROM unnest(p.polroles) o) AS ro,
	    pg_catalog.pg_get_expr(p.polqual, p.polrelid) AS q, pg_catalog.pg_get_expr(p.polwithcheck, p.polrelid) AS w
	  FROM dex, pg_catalog.pg_policy p JOIN pg_catalog.pg_class c ON c.oid = p.polrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace WHERE ` + onRel + ` ORDER BY 1, 2, 3`)
	if err != nil {
		return err
	}
	for _, r := range rows {
		k := dexPGMetaAt{"table", dexCatStr(r["s"]), dexCatStr(r["n"])}
		name := dexCatStr(r["p"])
		as := "RESTRICTIVE"
		if on, _ := dexBool(r["pe"]); on {
			as = "PERMISSIVE"
		}
		cmd := map[string]string{"r": "SELECT", "a": "INSERT", "w": "UPDATE", "d": "DELETE", "*": "ALL"}[dexCatStr(r["cmd"])]
		def := fmt.Sprintf("CREATE POLICY %s ON %s.%s AS %s FOR %s TO %s", dexPGIdent(name), dexPGIdent(k.schema), dexPGIdent(k.name), as, cmd, dexCatStr(r["ro"]))
		if q := dexCatStr(r["q"]); q != "" {
			def += " USING (" + q + ")"
		}
		if w := dexCatStr(r["w"]); w != "" {
			def += " WITH CHECK (" + w + ")"
		}
		add(k, dexCmpItem{Kind: "policy", Name: name, Def: def, Norm: norm(def)})
	}
	return nil
}

// dexPGGrants is an access list as items, one for each account. The owner is written as such, as
// its name differs between servers more often than what it may do.
func dexPGGrants(acl [][]string, owner, column string) []dexCmpItem {
	by := map[string][]string{}
	for _, x := range acl {
		if len(x) != 3 {
			continue
		}
		who := x[0]
		if who == owner {
			who = ""
		}
		p := x[1]
		if x[2] == "true" && who != "" {
			p += " WITH GRANT OPTION"
		}
		by[who] = append(by[who], p)
	}
	var whos []string
	for w := range by {
		whos = append(whos, w)
	}
	sort.Strings(whos)
	var out []dexCmpItem
	for _, w := range whos {
		sort.Strings(by[w])
		def := strings.Join(by[w], ", ")
		name := w
		if w == "" {
			name = "the owner"
		}
		if column != "" {
			name += " (" + column + ")"
		}
		out = append(out, dexCmpItem{Kind: "privilege", Name: name, Def: def, Norm: def, Parts: map[string]string{"who": w, "column": column}})
	}
	return out
}

// dexPGSettleOwners takes the owners out of the comparison when one name simply stands for another:
// everything A owns on the left, B owns on the right. That is one difference, not one per object.
func dexPGSettleOwners(l, r *dexCmpSide) {
	owner := func(o *dexCmpObj) string {
		for _, it := range o.Items {
			if it.Kind == "owner" {
				return it.Norm
			}
		}
		return ""
	}
	to, from := map[string]string{}, map[string]string{}
	differ := 0
	for i := range l.objs {
		o := &l.objs[i]
		p := r.find(o.Kind, o.Name)
		if p == nil {
			continue
		}
		a, b := owner(o), owner(p)
		if a == "" || b == "" {
			continue
		}
		if x, ok := to[a]; ok && x != b {
			return
		}
		if x, ok := from[b]; ok && x != a {
			return
		}
		to[a], from[b] = b, a
		if a != b {
			differ++
		}
	}
	if differ == 0 {
		return
	}
	var pairs []string
	for a, b := range to {
		if a != b {
			pairs = append(pairs, a+" on the left is "+b+" on the right")
		}
	}
	sort.Strings(pairs)
	l.notes = append(l.notes, "The owners have other names, and each stands for one: "+strings.Join(pairs, "; ")+". That is not listed for each object.")
	for _, s := range []*dexCmpSide{l, r} {
		for i := range s.objs {
			var kept []dexCmpItem
			for _, it := range s.objs[i].Items {
				if it.Kind != "owner" {
					kept = append(kept, it)
				}
			}
			s.objs[i].Items = kept
		}
	}
}

func dexPGMetaTarget(o *dexCmpObj) (kind, name string) {
	name = dexPGIdent(o.Schema) + "." + dexPGIdent(o.Base)
	switch o.Kind {
	case "schema":
		return "SCHEMA", dexPGIdent(o.Base)
	case "matview":
		return "MATERIALIZED VIEW", name
	case "composite type", "range type":
		return "TYPE", name
	case "function", "procedure":
		return strings.ToUpper(o.Kind), strings.TrimPrefix(o.Parts["drop"], "DROP "+strings.ToUpper(o.Kind)+" ")
	}
	return strings.ToUpper(o.Kind), name
}

// dexPGMetaScript is what makes the comments, the owner, the privileges and the row security of p
// like those of o. p is nil when the object is only being made. at is the object on the side the
// statements are for.
func dexPGMetaScript(o, p, at *dexCmpObj, re func(string) string) []dexCmpStmt {
	var out []dexCmpStmt
	add := func(sql, loses string) { out = append(out, dexCmpStmt{o.Name, sql + ";", loses}) }
	kind, name := dexPGMetaTarget(at)
	table := kind // what GRANT and REVOKE call it
	switch o.Kind {
	case "view", "matview", "foreign table":
		table = "TABLE"
	}
	var have []dexCmpItem
	if p != nil {
		have = p.Items
	}
	pick := func(items []dexCmpItem) (m []dexCmpItem) {
		for _, it := range items {
			if dexPGMetaKinds[it.Kind] {
				m = append(m, it)
			}
		}
		return m
	}
	for _, d := range dexCmpItems(pick(o.Items), pick(have)) {
		want, has := d.Left != "", d.Right != ""
		var parts map[string]string
		for _, it := range append(append([]dexCmpItem{}, o.Items...), have...) {
			if it.Kind == d.Kind && it.Name == d.Name {
				parts = it.Parts
				break
			}
		}
		switch d.Kind {
		case "comment":
			on := kind + " " + name
			if parts["column"] != "" {
				on = "COLUMN " + name + "." + dexPGIdent(parts["column"])
			}
			text := "NULL"
			if want {
				text = dexQuoteLiteral(dexPostgres, d.Left)
			}
			add("COMMENT ON "+on+" IS "+text, "")
		case "owner":
			if want && has { // a new object belongs to whoever makes it
				add("ALTER "+kind+" "+name+" OWNER TO "+dexPGIdent(d.Left), "")
			}
		case "privilege":
			who, col := parts["who"], ""
			if who == "" {
				continue // the owner's own, which it can always give itself back
			}
			if who != "PUBLIC" {
				who = dexPGIdent(who)
			}
			if parts["column"] != "" {
				col = " (" + dexPGIdent(parts["column"]) + ")"
			}
			split := func(s string) []string {
				if s == "" {
					return nil
				}
				return strings.Split(s, ", ")
			}
			for _, x := range split(d.Right) {
				if dexIndexOf(split(d.Left), x) < 0 {
					add("REVOKE "+strings.TrimSuffix(x, " WITH GRANT OPTION")+col+" ON "+table+" "+name+" FROM "+who, "")
				}
			}
			for _, x := range split(d.Left) {
				if dexIndexOf(split(d.Right), x) < 0 {
					priv, grant := strings.CutSuffix(x, " WITH GRANT OPTION")
					sql := "GRANT " + priv + col + " ON " + table + " " + name + " TO " + who
					if grant {
						sql += " WITH GRANT OPTION"
					}
					add(sql, "")
				}
			}
		case "row security":
			do := map[string]string{"enable": "DISABLE", "force": "NO FORCE"}[d.Name]
			if want {
				do = strings.ToUpper(d.Name)
			}
			add("ALTER TABLE "+name+" "+do+" ROW LEVEL SECURITY", "")
		case "policy":
			if has {
				add("DROP POLICY "+dexPGIdent(d.Name)+" ON "+name, "")
			}
			if want {
				add(re(d.Left), "")
			}
		}
	}
	return out
}

// dexPGDomain changes a domain in place. Its type is fixed when it is made.
func dexPGDomain(o, p *dexCmpObj, re func(string) string) []dexCmpStmt {
	n := dexPGIdent(p.Schema) + "." + dexPGIdent(p.Base)
	var out []dexCmpStmt
	add := func(sql string) { out = append(out, dexCmpStmt{Object: o.Name, SQL: sql}) }
	var a, b []dexCmpItem
	for _, it := range o.Items {
		if !dexPGMetaKinds[it.Kind] {
			a = append(a, it)
		}
	}
	for _, it := range p.Items {
		if !dexPGMetaKinds[it.Kind] {
			b = append(b, it)
		}
	}
	for _, d := range dexCmpItems(a, b) {
		alter := "ALTER DOMAIN " + n + " "
		switch {
		case d.Kind == "constraint":
			if d.Right != "" {
				add(alter + "DROP CONSTRAINT " + dexPGIdent(d.Name) + ";")
			}
			if d.Left != "" {
				add(alter + "ADD " + re(d.Left) + ";")
			}
		case d.Name == "type":
			add("-- " + n + " is " + d.Left + " there and " + d.Right + " here. A domain's type cannot be changed: make a new domain and convert the columns to it.")
		case d.Left == "":
			add(alter + map[string]string{"default": "DROP DEFAULT", "not null": "DROP NOT NULL"}[d.Name] + ";")
		default:
			add(alter + "SET " + re(d.Left) + ";")
		}
	}
	return out
}
