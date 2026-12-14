package main

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// MySQL / PXC introspection for the Data Generator. All SQL runs via the mysql client
// (see queryJSON/execSQL in datagen.go). In MySQL a "schema" is a database, so the schema
// passed from the UI equals the selected database.

// myCol mirrors dgColumn plus an ordinal (MySQL's JSON_ARRAYAGG isn't ordered). MySQL 8's
// JSON_OBJECT emits comparison/logical expressions as JSON true/false, so bool fields work.
type myCol struct {
	Ord          int    `json:"ord"`
	Name         string `json:"name"`
	DataType     string `json:"dataType"`
	UDT          string `json:"udt"`
	Nullable     bool   `json:"nullable"`
	Default      string `json:"default"`
	IsIdentity   bool   `json:"isIdentity"`
	IsGenerated  bool   `json:"isGenerated"`
	CharLen      int    `json:"charLen"`
	NumPrecision int    `json:"numPrecision"`
	NumScale     int    `json:"numScale"`
}

// myTableMeta introspects a MySQL/PXC table's columns, unique keys, foreign keys (composite
// ones as one constraint), CHECK constraints, spatial SRIDs and storage engine.
func (a *App) myTableMeta(ctx context.Context, c dbConn, db, schema, table string) (dgTableMeta, error) {
	if schema == "" {
		schema = db
	}
	if !nameOK(schema) {
		return dgTableMeta{}, fmt.Errorf("invalid database name")
	}
	meta := dgTableMeta{Database: db, Schema: schema, Table: table}
	lit := func(s string) string { return sqlLitFor("mysql", s) }
	where := fmt.Sprintf("table_schema=%s AND table_name=%s", lit(schema), lit(table))

	colQ := `SELECT COALESCE(JSON_ARRAYAGG(JSON_OBJECT(
	  'ord', ordinal_position, 'name', column_name, 'dataType', column_type, 'udt', data_type,
	  'nullable', (is_nullable='YES'), 'default', IFNULL(column_default,''),
	  'isIdentity', (extra LIKE '%auto_increment%'),
	  'isGenerated', (generation_expression IS NOT NULL AND generation_expression<>''),
	  'charLen', IFNULL(character_maximum_length,0),
	  'numPrecision', IFNULL(numeric_precision,0), 'numScale', IFNULL(numeric_scale,0)
	)),JSON_ARRAY()) FROM information_schema.columns WHERE ` + where
	var raw []myCol
	if err := a.queryJSON(ctx, c, "", colQ, &raw); err != nil {
		return meta, err
	}
	sort.Slice(raw, func(i, j int) bool { return raw[i].Ord < raw[j].Ord })

	// Unique indexes (the primary key is the one named PRIMARY), one row per column.
	var keyRows []struct {
		Index string `json:"index"`
		Seq   int    `json:"seq"`
		Col   string `json:"col"`
	}
	if err := a.queryJSON(ctx, c, "", `SELECT COALESCE(JSON_ARRAYAGG(JSON_OBJECT('index', index_name, 'seq', seq_in_index, 'col', column_name)),JSON_ARRAY())
	  FROM information_schema.statistics WHERE non_unique=0 AND column_name IS NOT NULL AND `+where, &keyRows); err != nil {
		return meta, fmt.Errorf("reading keys: %v", err)
	}

	// Foreign keys, one row per column; grouped by constraint below.
	var fkCols []struct {
		Name      string `json:"name"`
		Pos       int    `json:"pos"`
		Col       string `json:"col"`
		RefSchema string `json:"refSchema"`
		RefTable  string `json:"refTable"`
		RefCol    string `json:"refCol"`
	}
	if err := a.queryJSON(ctx, c, "", `SELECT COALESCE(JSON_ARRAYAGG(JSON_OBJECT(
	  'name', constraint_name, 'pos', ordinal_position, 'col', column_name,
	  'refSchema', referenced_table_schema, 'refTable', referenced_table_name, 'refCol', referenced_column_name)),JSON_ARRAY())
	  FROM information_schema.key_column_usage WHERE referenced_table_name IS NOT NULL AND `+where, &fkCols); err != nil {
		return meta, fmt.Errorf("reading foreign keys: %v", err)
	}

	// CHECK constraints (MySQL 8.0.16+; older servers have no such table, which is not an error).
	var checks []struct {
		Name string `json:"name"`
		Def  string `json:"def"`
	}
	a.queryJSON(ctx, c, "", fmt.Sprintf(`SELECT COALESCE(JSON_ARRAYAGG(JSON_OBJECT('name', cc.constraint_name, 'def', cc.check_clause)),JSON_ARRAY())
	  FROM information_schema.check_constraints cc JOIN information_schema.table_constraints tc
	    ON tc.constraint_schema=cc.constraint_schema AND tc.constraint_name=cc.constraint_name
	  WHERE tc.constraint_type='CHECK' AND tc.table_schema=%s AND tc.table_name=%s`, lit(schema), lit(table)), &checks)

	// Spatial reference ids (MySQL 8; MariaDB has no SRS_ID column).
	var srids []struct {
		Col  string `json:"col"`
		SRID int    `json:"srid"`
	}
	a.queryJSON(ctx, c, "", `SELECT COALESCE(JSON_ARRAYAGG(JSON_OBJECT('col', column_name, 'srid', srs_id)),JSON_ARRAY())
	  FROM information_schema.columns WHERE srs_id IS NOT NULL AND `+where, &srids)

	var engine []string
	a.queryJSON(ctx, c, "", `SELECT COALESCE(JSON_ARRAYAGG(engine),JSON_ARRAY()) FROM information_schema.tables WHERE `+where, &engine)
	if len(engine) == 1 {
		meta.StorageEngine = engine[0]
	}

	for _, m := range raw {
		col := dgColumn{
			Name: m.Name, DataType: m.DataType, UDT: m.UDT,
			Nullable: m.Nullable, Default: m.Default,
			IsIdentity: m.IsIdentity, IsGenerated: m.IsGenerated,
			CharLen: m.CharLen, NumPrecision: m.NumPrecision, NumScale: m.NumScale,
		}
		if m.UDT == "enum" || m.UDT == "set" {
			col.Enum = parseEnumType(m.DataType)
		}
		// VECTOR(N) (MySQL 9, Percona Server 9.7): N is the column's dimension, which a vector
		// index requires every row to have exactly.
		if strings.EqualFold(m.UDT, "vector") {
			col.VectorDim = parseVectorDim(m.DataType)
		}
		meta.Columns = append(meta.Columns, col)
	}
	for _, s := range srids {
		for i := range meta.Columns {
			if meta.Columns[i].Name == s.Col {
				meta.Columns[i].SRID = s.SRID
			}
		}
	}

	// Group the keys by index, in column order.
	byIdx := map[string][]struct {
		seq int
		col string
	}{}
	var order []string
	for _, k := range keyRows {
		if _, ok := byIdx[k.Index]; !ok {
			order = append(order, k.Index)
		}
		byIdx[k.Index] = append(byIdx[k.Index], struct {
			seq int
			col string
		}{k.Seq, k.Col})
	}
	var keys []dgKey
	for _, name := range order {
		parts := byIdx[name]
		sort.Slice(parts, func(i, j int) bool { return parts[i].seq < parts[j].seq })
		k := dgKey{PK: name == "PRIMARY"}
		for _, p := range parts {
			k.Cols = append(k.Cols, p.col)
		}
		keys = append(keys, k)
	}
	applyKeys(&meta, keys)

	// Group the foreign keys by constraint.
	fkBy := map[string]*dgFKRow{}
	var fkOrder []string
	sort.Slice(fkCols, func(i, j int) bool {
		if fkCols[i].Name != fkCols[j].Name {
			return fkCols[i].Name < fkCols[j].Name
		}
		return fkCols[i].Pos < fkCols[j].Pos
	})
	for _, f := range fkCols {
		row, ok := fkBy[f.Name]
		if !ok {
			row = &dgFKRow{Name: f.Name, RefSchema: f.RefSchema, RefTable: f.RefTable}
			fkBy[f.Name] = row
			fkOrder = append(fkOrder, f.Name)
		}
		row.Cols = append(row.Cols, f.Col)
		row.RefCols = append(row.RefCols, f.RefCol)
	}
	var fks []dgFKRow
	for _, n := range fkOrder {
		fks = append(fks, *fkBy[n])
	}
	applyFKs(&meta, schema, table, fks)
	for _, ck := range checks {
		applyCheck(&meta, ck.Name, ck.Def)
	}
	return meta, nil
}

var vectorDimRe = regexp.MustCompile(`(?i)^vector\((\d+)\)`)

// parseVectorDim reads N out of a MySQL vector(N) column type; 0 when there is none.
func parseVectorDim(colType string) int {
	m := vectorDimRe.FindStringSubmatch(strings.TrimSpace(colType))
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

var enumMemberRe = regexp.MustCompile(`'((?:[^']|'')*)'`)

// parseEnumType extracts members from a MySQL enum/set column type, e.g.
// enum('active','inactive') → ["active","inactive"].
func parseEnumType(colType string) []string {
	var out []string
	for _, m := range enumMemberRe.FindAllStringSubmatch(colType, -1) {
		out = append(out, unquoteSQL(m[1]))
	}
	return out
}

func unquoteSQL(s string) string {
	r := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\'' && i+1 < len(s) && s[i+1] == '\'' {
			r = append(r, '\'')
			i++
			continue
		}
		r = append(r, s[i])
	}
	return string(r)
}
