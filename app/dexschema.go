package main

// Database Explorer: the catalogue read in one pass, for the schema picture and for finding an
// object. The tree reads one object at a time, because a person opens one at a time; a picture
// needs every table at once, so here each kind of thing is one query over the whole database.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// dexPictureMax is how many tables a picture holds. More is not readable, and the browser draws
// every one of them.
const dexPictureMax = 300

type dexCatTable struct {
	ID      string          `json:"id"` // the name, or schema.name when several schemas are read
	Schema  string          `json:"schema,omitempty"`
	Name    string          `json:"name"`
	Kind    string          `json:"kind"`
	Rows    *int64          `json:"rows,omitempty"` // the server's estimate
	Bytes   *int64          `json:"bytes,omitempty"`
	Columns []dexCatColumn  `json:"columns,omitempty"`
	Outside bool            `json:"outside,omitempty"` // referenced, but not in what was read
	uniques map[string]bool // column sets that identify one row, joined with \x00
}

type dexCatColumn struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Nullable bool   `json:"nullable,omitempty"`
	PK       bool   `json:"pk,omitempty"`
}

type dexCatRef struct {
	Name       string   `json:"name"`
	From       string   `json:"from"`
	Columns    []string `json:"columns"`
	To         string   `json:"to"`
	RefColumns []string `json:"refColumns"`
	OnDelete   string   `json:"onDelete,omitempty"`
	OnUpdate   string   `json:"onUpdate,omitempty"`
	One        bool     `json:"one,omitempty"`   // the referencing columns are unique: at most one row
	Guess      bool     `json:"guess,omitempty"` // inferred, not declared
	Why        string   `json:"why,omitempty"`   // what a guess rests on
}

type dexCatalog struct {
	Engine   string        `json:"engine"`
	Database string        `json:"database"`
	Schema   string        `json:"schema,omitempty"`
	Tables   []dexCatTable `json:"tables"`
	Refs     []dexCatRef   `json:"refs"`
	Total    int           `json:"total"` // tables there are, of which Tables holds up to the limit
	Notes    []string      `json:"notes,omitempty"`
}

// dexCatRead runs one catalogue query and returns its rows by lower-case column name: which columns
// a catalogue view has differs by version, and reading by name lets a missing one be empty.
func dexCatRead(ctx context.Context, ad dexAdapter, database, q string) ([]map[string]any, bool, error) {
	res, err := ad.Query(ctx, dexQueryRequest{SQL: q + "\n/* dbcanvas-dex */", Database: database, Limit: dexMaxLimit})
	if err != nil {
		return nil, false, err
	}
	if res.Error != nil {
		return nil, false, res.Error
	}
	if len(res.Sets) == 0 {
		return nil, false, nil
	}
	set := res.Sets[0]
	return dexCatRows(set), set.Truncated, nil
}

func dexCatRows(set dexResultSet) []map[string]any {
	out := make([]map[string]any, 0, len(set.Rows))
	for _, r := range set.Rows {
		m := make(map[string]any, len(r))
		for i, c := range set.Columns {
			if i < len(r) {
				m[strings.ToLower(c.Name)] = r[i]
			}
		}
		out = append(out, m)
	}
	return out
}

// dexCatStr is a catalogue cell as text. Some versions return a definition as a binary string.
func dexCatStr(v any) string {
	if b, ok := v.(dexBinary); ok {
		raw, _ := base64.StdEncoding.DecodeString(b.Base64)
		return string(raw)
	}
	return dexStr(v)
}

func dexCatList(v any) []string {
	var out []string
	_ = json.Unmarshal([]byte(dexCatStr(v)), &out)
	return out
}

func dexIntPtr(v any) *int64 {
	if n, ok := dexInt(v); ok && n >= 0 {
		return &n
	}
	return nil
}

// dexInList is `'a','b'` for an IN.
func dexInList(engine string, names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = dexQuoteLiteral(engine, n)
	}
	return strings.Join(q, ",")
}

// dexPickTables chooses what a picture of too many tables shows: around a named table, that table
// and what is nearest to it; otherwise the tables that relate to others, then the largest.
func dexPickTables(all []dexCatTable, refs []dexCatRef, focus string, max int) []dexCatTable {
	if len(all) <= max {
		return all
	}
	near := map[string][]string{}
	for _, r := range refs {
		near[r.From] = append(near[r.From], r.To)
		near[r.To] = append(near[r.To], r.From)
	}
	keep := map[string]bool{}
	byID := map[string]dexCatTable{}
	for _, t := range all {
		byID[t.ID] = t
	}
	if _, ok := byID[focus]; ok && focus != "" {
		queue := []string{focus}
		keep[focus] = true
		for len(queue) > 0 && len(keep) < max {
			id := queue[0]
			queue = queue[1:]
			for _, n := range near[id] {
				if _, ok := byID[n]; ok && !keep[n] && len(keep) < max {
					keep[n] = true
					queue = append(queue, n)
				}
			}
		}
	} else {
		order := append([]dexCatTable(nil), all...)
		size := func(t dexCatTable) int64 {
			if t.Bytes != nil {
				return *t.Bytes
			}
			return 0
		}
		sort.SliceStable(order, func(i, j int) bool {
			a, b := len(near[order[i].ID]) > 0, len(near[order[j].ID]) > 0
			if a != b {
				return a
			}
			return size(order[i]) > size(order[j])
		})
		for _, t := range order[:max] {
			keep[t.ID] = true
		}
	}
	out := make([]dexCatTable, 0, len(keep))
	for _, t := range all {
		if keep[t.ID] {
			out = append(out, t)
		}
	}
	return out
}

// dexFinishCatalog keeps the references that touch a table on show, adds a box for a table outside
// what was read, and works out which references allow at most one row.
func dexFinishCatalog(c *dexCatalog, refs []dexCatRef) {
	at := map[string]int{}
	for i, t := range c.Tables {
		at[t.ID] = i
	}
	complete := len(c.Tables) >= c.Total
	c.Refs = []dexCatRef{}
	hidden := 0
	for _, r := range refs {
		i, ok := at[r.From]
		if !ok {
			continue
		}
		if _, ok := at[r.To]; !ok {
			if !complete {
				hidden++
				continue
			}
			at[r.To] = len(c.Tables)
			c.Tables = append(c.Tables, dexCatTable{ID: r.To, Name: r.To, Kind: dexKindTable, Outside: true})
		}
		cols := append([]string(nil), r.Columns...)
		sort.Strings(cols)
		r.One = r.One || c.Tables[i].uniques[strings.Join(cols, "\x00")]
		c.Refs = append(c.Refs, r)
	}
	if hidden > 0 {
		c.Notes = append(c.Notes, fmt.Sprintf("%d foreign keys lead to tables that are not shown.", hidden))
	}
}

func (t *dexCatTable) unique(cols []string) {
	if t.uniques == nil {
		t.uniques = map[string]bool{}
	}
	s := append([]string(nil), cols...)
	sort.Strings(s)
	t.uniques[strings.Join(s, "\x00")] = true
}

func dexReadCatalog(ctx context.Context, ad dexAdapter, engine, database, schema, focus string, max int) (dexCatalog, error) {
	if max <= 0 || max > dexPictureMax {
		max = dexPictureMax
	}
	switch engine {
	case dexMySQL:
		return dexMySQLCatalog(ctx, ad, database, focus, max)
	case dexPostgres:
		return dexPGCatalog(ctx, ad, database, schema, focus, max)
	case dexMongoDB:
		m, ok := ad.(*dexMongoAdapter)
		if !ok {
			return dexCatalog{}, fmt.Errorf("this connection cannot be read for a picture")
		}
		return dexMongoCatalog(ctx, m, database)
	}
	return dexCatalog{}, fmt.Errorf("%s has no references between tables to draw", dexEngineName(engine))
}

func dexEngineName(engine string) string {
	switch engine {
	case dexMySQL:
		return "MySQL"
	case dexPostgres:
		return "PostgreSQL"
	case dexMongoDB:
		return "MongoDB"
	case dexValkey:
		return "Valkey"
	case dexClickHouse:
		return "ClickHouse"
	}
	return engine
}

// ---------------------------------------------------------------- MySQL

func dexMySQLCatalog(ctx context.Context, ad dexAdapter, database, focus string, max int) (dexCatalog, error) {
	c := dexCatalog{Engine: dexMySQL, Database: database, Tables: []dexCatTable{}}
	db := dexQuoteLiteral(dexMySQL, database)
	rows, _, err := dexCatRead(ctx, ad, "", `SELECT TABLE_NAME n, TABLE_ROWS r, DATA_LENGTH + INDEX_LENGTH b
	  FROM information_schema.TABLES WHERE TABLE_SCHEMA = `+db+` AND TABLE_TYPE NOT LIKE '%VIEW%' AND TABLE_TYPE <> 'SEQUENCE'
	  ORDER BY TABLE_NAME`)
	if err != nil {
		return c, err
	}
	var all []dexCatTable
	for _, r := range rows {
		n := dexCatStr(r["n"])
		all = append(all, dexCatTable{ID: n, Name: n, Kind: dexKindTable, Rows: dexIntPtr(r["r"]), Bytes: dexIntPtr(r["b"])})
	}
	c.Total = len(all)

	// The rules are a second read rather than a join: on 5.7 a join of two of these views opens
	// every table of the server for each row.
	rules := map[string][2]string{}
	if rs, _, err := dexCatRead(ctx, ad, "", `SELECT CONSTRAINT_NAME n, TABLE_NAME t, UPDATE_RULE u, DELETE_RULE d
	  FROM information_schema.REFERENTIAL_CONSTRAINTS WHERE CONSTRAINT_SCHEMA = `+db); err == nil {
		for _, r := range rs {
			rules[dexCatStr(r["t"])+"\x00"+dexCatStr(r["n"])] = [2]string{dexCatStr(r["u"]), dexCatStr(r["d"])}
		}
	}
	rows, _, err = dexCatRead(ctx, ad, "", `SELECT CONSTRAINT_NAME n, TABLE_NAME t, COLUMN_NAME c, REFERENCED_TABLE_SCHEMA rs,
	    REFERENCED_TABLE_NAME rt, REFERENCED_COLUMN_NAME rc
	  FROM information_schema.KEY_COLUMN_USAGE WHERE TABLE_SCHEMA = `+db+` AND REFERENCED_TABLE_NAME IS NOT NULL
	  ORDER BY TABLE_NAME, CONSTRAINT_NAME, ORDINAL_POSITION`)
	if err != nil {
		c.Notes = append(c.Notes, "Foreign keys could not be read: "+err.Error())
	}
	var refs []dexCatRef
	for _, r := range rows {
		t, n := dexCatStr(r["t"]), dexCatStr(r["n"])
		if k := len(refs) - 1; k < 0 || refs[k].From != t || refs[k].Name != n {
			to := dexCatStr(r["rt"])
			if s := dexCatStr(r["rs"]); s != database {
				to = s + "." + to
			}
			rule := rules[t+"\x00"+n]
			refs = append(refs, dexCatRef{Name: n, From: t, To: to, OnUpdate: rule[0], OnDelete: rule[1]})
		}
		f := &refs[len(refs)-1]
		f.Columns = append(f.Columns, dexCatStr(r["c"]))
		f.RefColumns = append(f.RefColumns, dexCatStr(r["rc"]))
	}

	c.Tables = dexPickTables(all, refs, focus, max)
	at, in := dexCatIndex(dexMySQL, c.Tables)
	if len(c.Tables) == 0 {
		c.Refs = []dexCatRef{}
		return c, nil
	}
	rows, _, err = dexCatRead(ctx, ad, "", `SELECT TABLE_NAME t, COLUMN_NAME c, COLUMN_TYPE ty, IS_NULLABLE nu, COLUMN_KEY k
	  FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = `+db+` AND TABLE_NAME IN (`+in+`) ORDER BY TABLE_NAME, ORDINAL_POSITION`)
	if err != nil {
		return c, err
	}
	for _, r := range rows {
		if i, ok := at[dexCatStr(r["t"])]; ok {
			c.Tables[i].Columns = append(c.Tables[i].Columns, dexCatColumn{Name: dexCatStr(r["c"]), Type: dexCatStr(r["ty"]),
				Nullable: dexCatStr(r["nu"]) == "YES", PK: dexCatStr(r["k"]) == "PRI"})
		}
	}
	rows, _, _ = dexCatRead(ctx, ad, "", `SELECT TABLE_NAME t, INDEX_NAME n, COLUMN_NAME c
	  FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = `+db+` AND NON_UNIQUE = 0 AND TABLE_NAME IN (`+in+`)
	  ORDER BY TABLE_NAME, INDEX_NAME, SEQ_IN_INDEX`)
	idx := map[[2]string][]string{}
	for _, r := range rows {
		k := [2]string{dexCatStr(r["t"]), dexCatStr(r["n"])}
		idx[k] = append(idx[k], dexCatStr(r["c"]))
	}
	for k, cols := range idx {
		if i, ok := at[k[0]]; ok {
			c.Tables[i].unique(cols)
		}
	}
	dexFinishCatalog(&c, refs)
	return c, nil
}

func dexCatIndex(engine string, ts []dexCatTable) (map[string]int, string) {
	at := make(map[string]int, len(ts))
	names := make([]string, len(ts))
	for i, t := range ts {
		at[t.ID] = i
		names[i] = t.Name
	}
	return at, dexInList(engine, names)
}

// ---------------------------------------------------------------- PostgreSQL

// dexPGUserSchema is the condition for a schema that holds a person's own objects, or for the one
// that was asked for.
func dexPGUserSchema(schema string) string {
	if schema != "" {
		return "n.nspname = " + dexQuoteLiteral(dexPostgres, schema)
	}
	return `n.nspname <> 'information_schema' AND n.nspname !~ '^pg_'`
}

func dexPGCatalog(ctx context.Context, ad dexAdapter, database, schema, focus string, max int) (dexCatalog, error) {
	c := dexCatalog{Engine: dexPostgres, Database: database, Schema: schema, Tables: []dexCatTable{}}
	id := func(s, n string) string {
		if s == schema {
			return n
		}
		return s + "." + n
	}
	rows, _, err := dexCatRead(ctx, ad, database, `SELECT c.oid::bigint AS o, n.nspname AS s, c.relname AS n, c.reltuples::bigint AS r,
	    pg_catalog.pg_total_relation_size(c.oid) AS b
	  FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
	  WHERE c.relkind IN ('r','p','f') AND NOT c.relispartition AND `+dexPGUserSchema(schema)+` ORDER BY 2, 3`)
	if err != nil {
		return c, err
	}
	oid := map[string]string{} // table id → oid, to read the columns of the tables on show only
	var all []dexCatTable
	for _, r := range rows {
		s, n := dexCatStr(r["s"]), dexCatStr(r["n"])
		oid[id(s, n)] = dexCatStr(r["o"])
		all = append(all, dexCatTable{ID: id(s, n), Schema: s, Name: n, Kind: dexKindTable, Rows: dexIntPtr(r["r"]), Bytes: dexIntPtr(r["b"])})
	}
	c.Total = len(all)

	const names = `(SELECT json_agg(a.attname ORDER BY u.ord) FROM unnest(%s) WITH ORDINALITY u(num, ord)
	    JOIN pg_catalog.pg_attribute a ON a.attrelid = %s AND a.attnum = u.num)::text`
	rows, _, err = dexCatRead(ctx, ad, database, `SELECT k.conname AS n, n.nspname AS s, c.relname AS t, rn.nspname AS rs, rc.relname AS rt,
	    k.confdeltype::text AS d, k.confupdtype::text AS u, `+
		fmt.Sprintf(names, "k.conkey", "k.conrelid")+` AS cols, `+
		fmt.Sprintf(names, "k.confkey", "k.confrelid")+` AS rcols
	  FROM pg_catalog.pg_constraint k
	  JOIN pg_catalog.pg_class c ON c.oid = k.conrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
	  JOIN pg_catalog.pg_class rc ON rc.oid = k.confrelid JOIN pg_catalog.pg_namespace rn ON rn.oid = rc.relnamespace
	  WHERE k.contype = 'f' AND k.conparentid = 0 AND `+dexPGUserSchema(schema)+` ORDER BY 2, 3, 1`)
	if err != nil {
		c.Notes = append(c.Notes, "Foreign keys could not be read: "+err.Error())
	}
	var refs []dexCatRef
	for _, r := range rows {
		refs = append(refs, dexCatRef{Name: dexCatStr(r["n"]), From: id(dexCatStr(r["s"]), dexCatStr(r["t"])),
			To: id(dexCatStr(r["rs"]), dexCatStr(r["rt"])), Columns: dexCatList(r["cols"]), RefColumns: dexCatList(r["rcols"]),
			OnDelete: dexPGFKAction(dexCatStr(r["d"])), OnUpdate: dexPGFKAction(dexCatStr(r["u"]))})
	}

	c.Tables = dexPickTables(all, refs, focus, max)
	if len(c.Tables) == 0 {
		c.Refs = []dexCatRef{}
		return c, nil
	}
	byOID := map[string]int{}
	oids := make([]string, 0, len(c.Tables))
	for i, t := range c.Tables {
		byOID[oid[t.ID]] = i
		oids = append(oids, oid[t.ID])
	}
	in := strings.Join(oids, ",")
	rows, _, err = dexCatRead(ctx, ad, database, `SELECT a.attrelid::bigint AS o, a.attname AS c, pg_catalog.format_type(a.atttypid, a.atttypmod) AS ty,
	    a.attnotnull AS nn
	  FROM pg_catalog.pg_attribute a WHERE a.attrelid IN (`+in+`) AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attrelid, a.attnum`)
	if err != nil {
		return c, err
	}
	for _, r := range rows {
		if i, ok := byOID[dexCatStr(r["o"])]; ok {
			nn, _ := dexBool(r["nn"])
			c.Tables[i].Columns = append(c.Tables[i].Columns, dexCatColumn{Name: dexCatStr(r["c"]), Type: dexCatStr(r["ty"]), Nullable: !nn})
		}
	}
	rows, _, _ = dexCatRead(ctx, ad, database, `SELECT x.indrelid::bigint AS o, x.indisprimary AS p, `+fmt.Sprintf(names, "x.indkey::int2[]", "x.indrelid")+` AS cols
	  FROM pg_catalog.pg_index x WHERE x.indrelid IN (`+in+`) AND x.indisunique AND x.indpred IS NULL AND x.indexprs IS NULL`)
	for _, r := range rows {
		i, ok := byOID[dexCatStr(r["o"])]
		if !ok {
			continue
		}
		cols := dexCatList(r["cols"])
		c.Tables[i].unique(cols)
		if pk, _ := dexBool(r["p"]); pk {
			for _, n := range cols {
				for j := range c.Tables[i].Columns {
					if c.Tables[i].Columns[j].Name == n {
						c.Tables[i].Columns[j].PK = true
					}
				}
			}
		}
	}
	dexFinishCatalog(&c, refs)
	return c, nil
}

func dexPGFKAction(c string) string {
	return map[string]string{"a": "NO ACTION", "r": "RESTRICT", "c": "CASCADE", "n": "SET NULL", "d": "SET DEFAULT"}[c]
}

// ---------------------------------------------------------------- MongoDB

const (
	dexMongoPicMax    = 100 // collections sampled
	dexMongoPicDocs   = 40  // documents of each
	dexMongoPicValues = 8   // values of a guessed reference looked up
)

// dexMongoField is one field path of a sample.
type dexMongoField struct {
	Path   string
	Types  map[string]bool
	Count  int
	Values []any  // for a path that could be a reference
	Ref    string // the collection a DBRef names
}

// dexMongoWalk collects field paths, three levels deep: references are kept in line items and
// embedded documents as often as at the top.
func dexMongoWalk(doc bson.D, prefix string, depth int, out map[string]*dexMongoField, order *[]string) {
	at := func(path string) *dexMongoField {
		f, ok := out[path]
		if !ok {
			f = &dexMongoField{Path: path, Types: map[string]bool{}}
			out[path] = f
			*order = append(*order, path)
		}
		return f
	}
	add := func(f *dexMongoField, v any) {
		if len(f.Values) < dexMongoPicValues {
			switch v.(type) {
			case primitive.ObjectID, string, int32, int64:
				f.Values = append(f.Values, v)
			}
		}
	}
	for _, e := range doc {
		path := prefix + e.Key
		f := at(path)
		f.Count++
		f.Types[dexMongoTypeName(e.Value)] = true
		items := []any{e.Value}
		if a, ok := e.Value.(bson.A); ok {
			items = a
			if len(items) > 5 {
				items = items[:5]
			}
		}
		for _, v := range items {
			d, ok := v.(bson.D)
			if !ok {
				add(f, v)
				continue
			}
			if len(d) >= 2 && d[0].Key == "$ref" && d[1].Key == "$id" {
				f.Ref, _ = d[0].Value.(string)
				add(f, d[1].Value)
				continue
			}
			if depth > 1 {
				dexMongoWalk(d, path+".", depth-1, out, order)
			}
		}
	}
}

func dexMongoTypeName(v any) string {
	switch v.(type) {
	case primitive.ObjectID:
		return "objectId"
	case primitive.DateTime:
		return "date"
	case primitive.Decimal128:
		return "decimal"
	case primitive.Binary:
		return "binary"
	case primitive.Timestamp:
		return "timestamp"
	}
	return dexBSONTypeName(v)
}

var dexMongoRefName = regexp.MustCompile(`^(.+?)(?:_ids?|Ids?|_refs?|Refs?)$`)

// dexMongoGuess names the collection a field's name points at: customer_id, customerId and
// customer_ids all suggest customers. "" when nothing by that name is there.
func dexMongoGuess(path string, colls []string) string {
	leaf := path[strings.LastIndexByte(path, '.')+1:]
	m := dexMongoRefName.FindStringSubmatch(leaf)
	if leaf == "_id" || m == nil {
		return ""
	}
	flat := func(s string) string {
		return strings.ToLower(strings.NewReplacer("_", "", "-", "", ".", "").Replace(s))
	}
	base := flat(m[1])
	forms := []string{base, base + "s", base + "es"}
	if strings.HasSuffix(base, "y") {
		forms = append(forms, base[:len(base)-1]+"ies")
	}
	for _, f := range forms {
		for _, c := range colls {
			if flat(c) == f {
				return c
			}
		}
	}
	return ""
}

func dexMongoCatalog(ctx context.Context, m *dexMongoAdapter, database string) (dexCatalog, error) {
	c := dexCatalog{Engine: dexMongoDB, Database: database, Tables: []dexCatTable{}, Refs: []dexCatRef{}}
	if database == "" {
		return c, fmt.Errorf("a database is required")
	}
	page, err := m.ListObjects(ctx, database, "", "Collections", "", "")
	if err != nil {
		return c, err
	}
	var names []string
	for _, n := range page.Nodes {
		if !n.System {
			names = append(names, n.Name)
			c.Total++
			if len(c.Tables) < dexMongoPicMax {
				c.Tables = append(c.Tables, dexCatTable{ID: n.Name, Name: n.Name, Kind: dexKindCollection, Rows: n.Rows})
			}
		}
	}
	db := m.client.Database(database)
	for i := range c.Tables {
		t := &c.Tables[i]
		cur, err := db.Collection(t.Name).Find(ctx, bson.D{}, options.Find().SetLimit(dexMongoPicDocs).SetComment("dbcanvas-dex"))
		if err != nil {
			c.Notes = append(c.Notes, t.Name+" could not be sampled: "+dexMongoError(err, ctx).Error())
			continue
		}
		fields, order, docs := map[string]*dexMongoField{}, []string{}, 0
		for cur.Next(ctx) {
			var d bson.D
			if cur.Decode(&d) == nil {
				docs++
				dexMongoWalk(d, "", 3, fields, &order)
			}
		}
		cur.Close(ctx)
		for _, p := range order {
			f := fields[p]
			target := f.Ref
			why := "a DBRef names the collection"
			if target == "" {
				target, why = dexMongoGuess(p, names), "the field's name matches the collection's"
			}
			if strings.Contains(p, ".") && target == "" {
				continue // the top level is the shape worth reading; below it, only references
			}
			ty := make([]string, 0, len(f.Types))
			for k := range f.Types {
				ty = append(ty, k)
			}
			sort.Strings(ty)
			t.Columns = append(t.Columns, dexCatColumn{Name: p, Type: strings.Join(ty, " or "), Nullable: f.Count < docs, PK: p == "_id"})
			if target == "" || len(f.Values) == 0 {
				continue
			}
			ref := dexCatRef{Name: p, From: t.ID, Columns: []string{p}, To: target, RefColumns: []string{"_id"}, Guess: true}
			// Looked up by _id, which is always indexed. A name that matches and values that do not
			// is worth knowing too, so the reference is kept and says so.
			if n, err := db.Collection(target).CountDocuments(ctx, bson.D{{Key: "_id", Value: bson.D{{Key: "$in", Value: f.Values}}}}, options.Count().SetComment("dbcanvas-dex")); err == nil {
				uniq := map[string]bool{}
				for _, v := range f.Values {
					uniq[fmt.Sprint(v)] = true
				}
				why += fmt.Sprintf("; %d of %d sampled values are an _id there", n, len(uniq))
			}
			ref.Why = why
			c.Refs = append(c.Refs, ref)
		}
	}
	c.Notes = append(c.Notes, fmt.Sprintf("MongoDB declares no references. The fields come from up to %d documents of each collection, and the dashed lines are guesses from field names.", dexMongoPicDocs))
	if len(c.Tables) < c.Total {
		c.Notes = append(c.Notes, fmt.Sprintf("Only the first %d collections were read.", len(c.Tables)))
	}
	refs := c.Refs
	dexFinishCatalog(&c, refs)
	return c, nil
}

// ---------------------------------------------------------------- finding

const (
	dexFindPerKind = 60 // hits of one kind in one database
	dexFindDBs     = 30 // PostgreSQL and MongoDB databases looked in
	dexFindKeys    = 300
)

// dexFindHit is one thing whose name, or whose code, holds the text.
type dexFindHit struct {
	Kind     string `json:"kind"` // table | view | column | index | function | procedure | trigger | event | sequence | constraint | collection | field | key
	Database string `json:"database"`
	Schema   string `json:"schema,omitempty"`
	Name     string `json:"name"`
	Table    string `json:"table,omitempty"` // what it belongs to
	Detail   string `json:"detail,omitempty"`
	// Line and Text are where the code holds it; Code is the whole of it.
	Line int    `json:"line,omitempty"`
	Text string `json:"text,omitempty"`
	Code string `json:"code,omitempty"`
}

type dexFindResult struct {
	Hits  []dexFindHit `json:"hits"`
	More  bool         `json:"more"` // a limit was reached somewhere
	Notes []string     `json:"notes,omitempty"`
}

// dexSecretSQL is a password written in a statement. Kept narrow: routine code is shown for
// reading, and masking more than the secret would change what it says.
var dexSecretSQL = regexp.MustCompile(`(?i)(\bidentified\s+(?:with\s+\S+\s+)?(?:by|as)\s+(?:password\s+)?|\bpassword\s*(?:=|\(|to|:=)?\s*|\b(?:master|source)_password\s*=\s*)('(?:[^'\\]|\\.|'')*'|"(?:[^"\\]|\\.)*")`)

func dexMaskSecrets(s string) string { return dexSecretSQL.ReplaceAllString(s, "${1}'***'") }

const dexFindCodeMax = 64 << 10

// at fills in where the code holds the text.
func (h *dexFindHit) at(code, term string) {
	code = dexMaskSecrets(code)
	low := strings.ToLower(term)
	for i, ln := range strings.Split(code, "\n") {
		if strings.Contains(strings.ToLower(ln), low) {
			h.Line, h.Text = i+1, strings.TrimSpace(ln)
			if r := []rune(h.Text); len(r) > 240 {
				h.Text = string(r[:240]) + "…"
			}
			break
		}
	}
	if len(code) > dexFindCodeMax {
		code = strings.ToValidUTF8(code[:dexFindCodeMax], "") + "\n…"
	}
	h.Code = code
}

// dexLike is a LIKE pattern for "contains", as a literal, to be used with ESCAPE '|'.
func dexLike(engine, term string) string {
	return dexQuoteLiteral(engine, "%"+strings.NewReplacer("|", "||", "%", "|%", "_", "|_").Replace(term)+"%")
}

func dexFind(ctx context.Context, ad dexAdapter, engine, term string, code, system bool) (dexFindResult, error) {
	switch engine {
	case dexMySQL:
		return dexFindMySQL(ctx, ad, term, code, system)
	case dexPostgres:
		return dexFindPG(ctx, ad, term, code, system)
	case dexMongoDB:
		return dexFindMongo(ctx, ad, term, code, system)
	case dexValkey:
		return dexFindValkey(ctx, ad, term)
	case dexClickHouse:
		return dexFindClickHouse(ctx, ad, term, code, system)
	}
	return dexFindResult{Hits: []dexFindHit{}}, fmt.Errorf("nothing to search on this connection")
}

type dexFindQuery struct {
	what string // for the note when it fails
	sql  string // columns: k d s n t x c (kind, database, schema, name, table, detail, code)
}

// dexFindRun runs the reads of one database and gathers what they return. One that fails is a note:
// an account that may not read routines can still find a table.
func dexFindRun(ctx context.Context, ad dexAdapter, database, term string, qs []dexFindQuery, out *dexFindResult) {
	for _, q := range qs {
		rows, _, err := dexCatRead(ctx, ad, database, q.sql+" LIMIT "+strconv.Itoa(dexFindPerKind+1))
		if err != nil {
			where := ""
			if database != "" {
				where = " in " + database
			}
			out.Notes = append(out.Notes, fmt.Sprintf("%s%s could not be searched: %s", q.what, where, err.Error()))
			if ctx.Err() != nil {
				return
			}
			continue
		}
		if len(rows) > dexFindPerKind {
			rows, out.More = rows[:dexFindPerKind], true
		}
		for _, r := range rows {
			h := dexFindHit{Kind: dexCatStr(r["k"]), Database: dexCatStr(r["d"]), Schema: dexCatStr(r["s"]),
				Name: dexCatStr(r["n"]), Table: dexCatStr(r["t"]), Detail: dexCatStr(r["x"])}
			if h.Database == "" {
				h.Database = database
			}
			if c := dexCatStr(r["c"]); c != "" {
				h.at(c, term)
			}
			out.Hits = append(out.Hits, h)
		}
	}
}

func dexFindMySQL(ctx context.Context, ad dexAdapter, term string, code, system bool) (dexFindResult, error) {
	out := dexFindResult{Hits: []dexFindHit{}}
	like := func(cols ...string) string {
		var or []string
		for _, c := range cols {
			or = append(or, "LOWER("+c+") LIKE LOWER("+dexLike(dexMySQL, term)+") ESCAPE '|'")
		}
		return "(" + strings.Join(or, " OR ") + ")"
	}
	in := func(col string) string {
		if system {
			return "1 = 1"
		}
		return col + " NOT IN ('information_schema','performance_schema','mysql','sys')"
	}
	pick := func(name, body string) string {
		if code {
			return like(name, body)
		}
		return like(name)
	}
	qs := []dexFindQuery{
		{"Tables", `SELECT IF(TABLE_TYPE LIKE '%VIEW%', 'view', 'table') k, TABLE_SCHEMA d, TABLE_NAME n, TABLE_COMMENT x FROM information_schema.TABLES
		  WHERE ` + in("TABLE_SCHEMA") + ` AND ` + like("TABLE_NAME") + ` ORDER BY 2, 3`},
		{"Columns", `SELECT 'column' k, TABLE_SCHEMA d, TABLE_NAME t, COLUMN_NAME n, COLUMN_TYPE x FROM information_schema.COLUMNS
		  WHERE ` + in("TABLE_SCHEMA") + ` AND ` + like("COLUMN_NAME") + ` ORDER BY 2, 3, 4`},
		{"Indexes", `SELECT DISTINCT 'index' k, TABLE_SCHEMA d, TABLE_NAME t, INDEX_NAME n FROM information_schema.STATISTICS
		  WHERE ` + in("TABLE_SCHEMA") + ` AND ` + like("INDEX_NAME") + ` ORDER BY 2, 3, 4`},
		{"Constraints", `SELECT 'constraint' k, TABLE_SCHEMA d, TABLE_NAME t, CONSTRAINT_NAME n, CONSTRAINT_TYPE x FROM information_schema.TABLE_CONSTRAINTS
		  WHERE ` + in("TABLE_SCHEMA") + ` AND CONSTRAINT_TYPE IN ('FOREIGN KEY','CHECK') AND ` + like("CONSTRAINT_NAME") + ` ORDER BY 2, 3, 4`},
		{"Routines", `SELECT LOWER(ROUTINE_TYPE) k, ROUTINE_SCHEMA d, ROUTINE_NAME n, ROUTINE_DEFINITION c FROM information_schema.ROUTINES
		  WHERE ` + in("ROUTINE_SCHEMA") + ` AND ` + pick("ROUTINE_NAME", "ROUTINE_DEFINITION") + ` ORDER BY 2, 3`},
		{"Triggers", `SELECT 'trigger' k, TRIGGER_SCHEMA d, EVENT_OBJECT_TABLE t, TRIGGER_NAME n, CONCAT(ACTION_TIMING, ' ', EVENT_MANIPULATION) x, ACTION_STATEMENT c
		  FROM information_schema.TRIGGERS WHERE ` + in("TRIGGER_SCHEMA") + ` AND ` + pick("TRIGGER_NAME", "ACTION_STATEMENT") + ` ORDER BY 2, 4`},
		{"Events", `SELECT 'event' k, EVENT_SCHEMA d, EVENT_NAME n, STATUS x, EVENT_DEFINITION c FROM information_schema.EVENTS
		  WHERE ` + in("EVENT_SCHEMA") + ` AND ` + pick("EVENT_NAME", "EVENT_DEFINITION") + ` ORDER BY 2, 3`},
	}
	if code {
		qs = append(qs, dexFindQuery{"View definitions", `SELECT 'view' k, TABLE_SCHEMA d, TABLE_NAME n, VIEW_DEFINITION c FROM information_schema.VIEWS
		  WHERE ` + in("TABLE_SCHEMA") + ` AND ` + like("VIEW_DEFINITION") + ` ORDER BY 2, 3`})
	}
	dexFindRun(ctx, ad, "", term, qs, &out)
	return out, nil
}

func dexFindPG(ctx context.Context, ad dexAdapter, term string, code, system bool) (dexFindResult, error) {
	out := dexFindResult{Hits: []dexFindHit{}}
	dbs, err := ad.ListDatabases(ctx)
	if err != nil {
		return out, err
	}
	like := func(col string) string { return col + " ILIKE " + dexLike(dexPostgres, term) + " ESCAPE '|'" }
	in := dexPGUserSchema("")
	if system {
		in = "true"
	}
	routine := like("p.proname")
	if code {
		routine = "(" + routine + " OR " + like("p.prosrc") + ")"
	}
	qs := []dexFindQuery{
		{"Tables", `SELECT CASE c.relkind WHEN 'v' THEN 'view' WHEN 'm' THEN 'matview' WHEN 'S' THEN 'sequence' WHEN 'i' THEN 'index' WHEN 'I' THEN 'index' ELSE 'table' END AS k,
		    n.nspname AS s, c.relname AS n, t.relname AS t
		  FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		  LEFT JOIN pg_catalog.pg_index x ON x.indexrelid = c.oid LEFT JOIN pg_catalog.pg_class t ON t.oid = x.indrelid
		  WHERE c.relkind IN ('r','p','v','m','f','S','i','I') AND ` + in + ` AND ` + like("c.relname") + ` ORDER BY c.relkind IN ('i','I','S'), 2, 3`},
		{"Columns", `SELECT 'column' AS k, n.nspname AS s, c.relname AS t, a.attname AS n, pg_catalog.format_type(a.atttypid, a.atttypmod) AS x
		  FROM pg_catalog.pg_attribute a JOIN pg_catalog.pg_class c ON c.oid = a.attrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		  WHERE a.attnum > 0 AND NOT a.attisdropped AND c.relkind IN ('r','p','v','m','f') AND ` + in + ` AND ` + like("a.attname") + ` ORDER BY 2, 3, 4`},
		{"Constraints", `SELECT 'constraint' AS k, n.nspname AS s, c.relname AS t, k.conname AS n, pg_catalog.pg_get_constraintdef(k.oid) AS x
		  FROM pg_catalog.pg_constraint k JOIN pg_catalog.pg_class c ON c.oid = k.conrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		  WHERE k.contype IN ('f','c','x') AND ` + in + ` AND ` + like("k.conname") + ` ORDER BY 2, 3, 4`},
		{"Routines", `SELECT CASE p.prokind WHEN 'p' THEN 'procedure' ELSE 'function' END AS k, n.nspname AS s, p.proname AS n,
		    pg_catalog.pg_get_function_identity_arguments(p.oid) AS x, CASE WHEN p.prokind = 'a' THEN '' ELSE pg_catalog.pg_get_functiondef(p.oid) END AS c
		  FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace WHERE ` + in + ` AND ` + routine + ` ORDER BY 2, 3`},
		{"Triggers", `SELECT 'trigger' AS k, n.nspname AS s, c.relname AS t, g.tgname AS n, pg_catalog.pg_get_triggerdef(g.oid) AS c
		  FROM pg_catalog.pg_trigger g JOIN pg_catalog.pg_class c ON c.oid = g.tgrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
		  WHERE NOT g.tgisinternal AND ` + in + ` AND ` + like("g.tgname") + ` ORDER BY 2, 3, 4`},
	}
	if code {
		qs = append(qs, dexFindQuery{"View definitions", `SELECT CASE v.relkind WHEN 'm' THEN 'matview' ELSE 'view' END AS k, v.s, v.relname AS n, v.def AS c FROM (
		    SELECT c.relkind, n.nspname AS s, c.relname, pg_catalog.pg_get_viewdef(c.oid) AS def
		    FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind IN ('v','m') AND ` + in + `) v
		  WHERE ` + like("v.def") + ` ORDER BY 2, 3`})
	}
	seen := 0
	for _, d := range dbs {
		if strings.HasPrefix(d.Name, "template") {
			continue
		}
		if seen++; seen > dexFindDBs {
			out.More = true
			out.Notes = append(out.Notes, fmt.Sprintf("Only the first %d databases were searched.", dexFindDBs))
			break
		}
		dexFindRun(ctx, ad, d.Name, term, qs, &out)
		if ctx.Err() != nil {
			break
		}
	}
	return out, nil
}

func dexFindClickHouse(ctx context.Context, ad dexAdapter, term string, code, system bool) (dexFindResult, error) {
	out := dexFindResult{Hits: []dexFindHit{}}
	like := func(col string) string {
		return "positionCaseInsensitive(" + col + ", " + dexQuoteLiteral(dexClickHouse, term) + ") > 0"
	}
	in := func(col string) string {
		if system {
			return "1"
		}
		return col + " NOT IN ('system','information_schema','INFORMATION_SCHEMA')"
	}
	qs := []dexFindQuery{
		{"Tables", `SELECT if(engine LIKE '%View%', 'view', 'table') AS k, database AS d, name AS n, engine AS x FROM system.tables
		  WHERE ` + in("database") + ` AND ` + like("name") + ` ORDER BY d, n`},
		{"Columns", `SELECT 'column' AS k, database AS d, table AS t, name AS n, type AS x FROM system.columns
		  WHERE ` + in("database") + ` AND ` + like("name") + ` ORDER BY d, t, n`},
	}
	if code {
		qs = append(qs, dexFindQuery{"View definitions", `SELECT 'view' AS k, database AS d, name AS n, create_table_query AS c FROM system.tables
		  WHERE engine LIKE '%View%' AND ` + in("database") + ` AND ` + like("create_table_query") + ` ORDER BY d, n`})
	}
	dexFindRun(ctx, ad, "", term, qs, &out)
	return out, nil
}

func dexFindMongo(ctx context.Context, ad dexAdapter, term string, code, system bool) (dexFindResult, error) {
	out := dexFindResult{Hits: []dexFindHit{}}
	m, ok := ad.(*dexMongoAdapter)
	if !ok {
		return out, fmt.Errorf("this connection cannot be searched")
	}
	dbs, err := m.ListDatabases(ctx)
	if err != nil {
		return out, err
	}
	low := strings.ToLower(term)
	has := func(s string) bool { return strings.Contains(strings.ToLower(s), low) }
	add := func(h dexFindHit) { out.Hits = append(out.Hits, h) }
	looked, sampled := 0, 0
	for _, d := range dbs {
		if d.System && !system {
			continue
		}
		if looked++; looked > dexFindDBs || ctx.Err() != nil {
			out.More = true
			break
		}
		db := m.client.Database(d.Name)
		cur, err := db.ListCollections(ctx, bson.D{})
		if err != nil {
			out.Notes = append(out.Notes, d.Name+" could not be searched: "+dexMongoError(err, ctx).Error())
			continue
		}
		for cur.Next(ctx) {
			var spec struct {
				Name    string `bson:"name"`
				Type    string `bson:"type"`
				Options bson.D `bson:"options"`
			}
			if cur.Decode(&spec) != nil || (strings.HasPrefix(spec.Name, "system.") && !system) {
				continue
			}
			kind := dexKindCollection
			if spec.Type == "view" {
				kind = dexKindView
			}
			if has(spec.Name) {
				add(dexFindHit{Kind: kind, Database: d.Name, Name: spec.Name})
			}
			// A view's pipeline and a collection's validator are the code there is.
			if raw, err := bson.MarshalExtJSONIndent(spec.Options, false, false, "", "  "); code && err == nil && len(spec.Options) > 0 && has(string(raw)) {
				h := dexFindHit{Kind: kind, Database: d.Name, Name: spec.Name, Detail: "options"}
				h.at(string(raw), term)
				add(h)
			}
			if spec.Type == "view" {
				continue
			}
			if ix, err := db.Collection(spec.Name).Indexes().List(ctx); err == nil {
				for ix.Next(ctx) {
					var i struct {
						Name string `bson:"name"`
					}
					if ix.Decode(&i) == nil && has(i.Name) && !(i.Name == "_id_") {
						add(dexFindHit{Kind: "index", Database: d.Name, Name: i.Name, Table: spec.Name})
					}
				}
				ix.Close(ctx)
			}
			if sampled++; sampled > dexMongoPicMax {
				out.More = true
				continue
			}
			for _, f := range dexFindFields(ctx, db.Collection(spec.Name)) {
				if has(f.Path) {
					ty := make([]string, 0, len(f.Types))
					for k := range f.Types {
						ty = append(ty, k)
					}
					sort.Strings(ty)
					add(dexFindHit{Kind: "field", Database: d.Name, Name: f.Path, Table: spec.Name, Detail: strings.Join(ty, " or ")})
				}
			}
		}
		cur.Close(ctx)
	}
	out.Notes = append(out.Notes, fmt.Sprintf("Fields are the ones %d documents of each collection hold, three levels deep, so a rare one can be missed.", dexMongoSample))
	return out, nil
}

// dexFindFields are the field paths of a sample, those inside embedded documents and arrays too.
func dexFindFields(ctx context.Context, coll *mongo.Collection) []*dexMongoField {
	fields, order := map[string]*dexMongoField{}, []string{}
	cur, err := coll.Find(ctx, bson.D{}, options.Find().SetLimit(dexMongoSample).SetComment("dbcanvas-dex"))
	_ = dexMGDocs(ctx, cur, err, func(d bson.D) { dexMongoWalk(d, "", 3, fields, &order) })
	out := make([]*dexMongoField, len(order))
	for i, p := range order {
		out[i] = fields[p]
	}
	return out
}

func dexFindValkey(ctx context.Context, ad dexAdapter, term string) (dexFindResult, error) {
	out := dexFindResult{Hits: []dexFindHit{}}
	dbs, err := ad.ListDatabases(ctx)
	if err != nil {
		return out, err
	}
	pattern := term
	if !strings.ContainsAny(term, "*?[") {
		pattern = "*" + term + "*"
	}
	for _, d := range dbs {
		cursor := ""
		for page := 0; page < 10 && len(out.Hits) < dexFindKeys; page++ {
			p, err := ad.ListObjects(ctx, d.ID, "", "", cursor, pattern)
			if err != nil {
				return out, err
			}
			for _, k := range p.Nodes {
				out.Hits = append(out.Hits, dexFindHit{Kind: dexKindKey, Database: d.ID, Name: k.Name, Detail: k.Badge})
			}
			cursor = p.Cursor
			if !p.More {
				cursor = ""
				break
			}
		}
		if cursor != "" {
			out.More = true
		}
	}
	return out, nil
}

// ---------------------------------------------------------------- HTTP

func dexSchemaRoutes() []apiRoute {
	return []apiRoute{
		{Method: "GET", Path: "/api/dbexplorer/connections/{cid}/catalog", Group: gExplorer, Handler: dexShown(m((*App).handleDexCatalog)),
			Summary: "A database's tables, columns and foreign keys in one read, for the schema picture (?database=&schema=&focus=). Up to 300 tables; for MongoDB, references guessed from a sample."},
		{Method: "GET", Path: "/api/dbexplorer/connections/{cid}/find", Group: gExplorer, Handler: dexShown(m((*App).handleDexFind)),
			Summary: "Objects, columns and code that hold a text, across the connection's databases (?q=&code=1&system=1). Bounded per kind; `more` says a limit was reached."},
	}
}

func (a *App) handleDexCatalog(w http.ResponseWriter, r *http.Request) {
	a.dexWithConn(w, r, r.PathValue("cid"), 90, func(ctx context.Context, ad dexAdapter, t dexTarget) {
		q := r.URL.Query()
		if q.Get("database") == "" {
			writeErr(w, http.StatusBadRequest, "a database is required")
			return
		}
		max, _ := strconv.Atoi(q.Get("max"))
		c, err := dexReadCatalog(ctx, ad, t.Conn.Engine, q.Get("database"), q.Get("schema"), q.Get("focus"), max)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": dexAsDexError(t.Conn.Engine, err)})
			return
		}
		if c.Tables == nil { // a database with none
			c.Tables = []dexCatTable{}
		}
		writeJSON(w, http.StatusOK, c)
	})
}

func (a *App) handleDexFind(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	term := strings.TrimSpace(q.Get("q"))
	if len([]rune(term)) < 2 || len(term) > 200 {
		writeErr(w, http.StatusBadRequest, "type at least two characters to search for")
		return
	}
	a.dexWithConn(w, r, r.PathValue("cid"), 90, func(ctx context.Context, ad dexAdapter, t dexTarget) {
		res, err := dexFind(ctx, ad, t.Conn.Engine, term, q.Get("code") == "1", q.Get("system") == "1")
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": dexAsDexError(t.Conn.Engine, err)})
			return
		}
		writeJSON(w, http.StatusOK, res)
	})
}
