package main

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io/fs"
	"math"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"sigs.k8s.io/yaml"
)

// datagen_scn.go — scenarios: a named, related schema that the Data Generator creates and
// fills in one job, on MySQL, PostgreSQL or MongoDB.
//
// A scenario's schema (tables, columns, keys, indexes, the MongoDB shape, the checks that
// prove the data is consistent and some sample queries) is a YAML file in
// catalog/scenarios, embedded in the binary. The rows are made by Go code, one function per
// scenario (datagen_scn_gen.go): the rules that tie rows together — an order's total is the
// sum of its lines, salary periods never overlap — are code, not configuration.
//
// A job: create the database and the tables (keys and unique constraints only), generate
// the rows in one deterministic stream (one random source, so the seed fixes every value)
// while several workers write them, set the deferred references, then add the foreign keys
// and secondary indexes, write the marker table, analyze, and run the checks.

// ------------------------------------------------------------- definitions

type scnDef struct {
	APIVersion  string   `json:"apiVersion"`
	Kind        string   `json:"kind"`
	Name        string   `json:"name"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Database    string   `json:"database"`
	Version     int      `json:"version"`
	Engines     []string `json:"engines"`
	Scale       struct {
		Default float64 `json:"default"`
		Max     float64 `json:"max"`
	} `json:"scale"`
	Tables  []*scnTable `json:"tables"`
	Checks  []scnSQL    `json:"checks"`
	Queries []scnSQL    `json:"queries"`
	MongoDB scnMongo    `json:"mongodb"`
	// NoAppend says why rows cannot be added to an existing data set of this scenario
	// (its rules span rows that a second load would not see); empty when they can.
	NoAppend string `json:"noAppend,omitempty"`
	// User: kept in the user's scenario folder, not built in.
	User bool `json:"-"`

	generic bool // filled from its YAML by scnGeneric

	byName map[string]*scnTable
	gen    func(*scnGen)
}

type scnTable struct {
	Name       string     `json:"name"`
	Rows       string     `json:"rows"`
	Fixed      bool       `json:"fixed,omitempty"`
	Columns    []*scnCol  `json:"columns"`
	PrimaryKey []string   `json:"primaryKey,omitempty"`
	Unique     [][]string `json:"unique,omitempty"`
	Indexes    [][]string `json:"indexes,omitempty"`
	// Hypertable: on PostgreSQL with TimescaleDB, the table is partitioned by this time column.
	Hypertable *scnHyper `json:"hypertable,omitempty"`
	// Constraints a YAML-only scenario's rows keep (noOverlap).
	Constraints []scnConstraint `json:"constraints,omitempty"`

	count  int // rows at scale 1, when rows is a number (a YAML-only scenario)
	idx    int
	colIdx map[string]int
	hasID  bool
}

// scnHyper is a TimescaleDB hypertable: the time column and the chunk interval.
type scnHyper struct {
	Time  string `json:"time"`
	Chunk string `json:"chunk"` // a PostgreSQL interval, "1 day" by default
}

type scnCol struct {
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	Ref      string   `json:"ref,omitempty"`
	Nullable bool     `json:"nullable,omitempty"`
	Unique   bool     `json:"unique,omitempty"`
	Deferred bool     `json:"deferred,omitempty"`
	Values   []string `json:"values,omitempty"`
	Fill     string   `json:"fill,omitempty"`
	// How a YAML-only scenario fills the column (datagen_scn_yaml.go).
	scnColumnSpec

	base string // the type without its arguments
	args []int
}

type scnSQL struct {
	Name     string `json:"name"`
	SQL      string `json:"sql,omitempty"`
	MySQL    string `json:"mysql,omitempty"`
	Postgres string `json:"postgres,omitempty"`
}

// forEngine is the statement for an engine ("" when it has none).
func (q scnSQL) forEngine(engine string) string {
	switch {
	case engine == "mysql" && q.MySQL != "":
		return q.MySQL
	case engine == "postgres" && q.Postgres != "":
		return q.Postgres
	}
	return q.SQL
}

type scnMongo struct {
	Collections []scnMColl  `json:"collections"`
	Indexes     []scnMIndex `json:"indexes"`
}

type scnMColl struct {
	Name        string      `json:"name"`
	From        string      `json:"from"`
	Embed       []scnEmbed  `json:"embed,omitempty"`
	Denormalize []scnDenorm `json:"denormalize,omitempty"`
}

type scnEmbed struct {
	Table       string      `json:"table"`
	As          string      `json:"as"`
	Key         string      `json:"key"`
	One         bool        `json:"one,omitempty"`
	Denormalize []scnDenorm `json:"denormalize,omitempty"`
}

type scnDenorm struct {
	As     string   `json:"as"`
	Ref    string   `json:"ref"`
	Table  string   `json:"table"`
	Fields []string `json:"fields"`
}

type scnMIndex struct {
	Collection string   `json:"collection"`
	Keys       []string `json:"keys"`
	Unique     bool     `json:"unique,omitempty"`
}

// scnGenerators are the row generators, by scenario name.
var scnGenerators = map[string]func(*scnGen){
	"starter":    scnStarter,
	"ecommerce":  scnEcommerce,
	"hr":         scnHR,
	"library":    scnLibrary,
	"blog":       scnBlog,
	"helpdesk":   scnHelpdesk,
	"restaurant": scnRestaurant,
	"bank":       scnBank,
	"hotel":      scnHotel,
	"iot":        scnIoT,
	"airline":    scnAirline,
	"school":     scnSchool,
	"hospital":   scnHospital,
	"logistics":  scnLogistics,
}

var (
	scnOnce sync.Once
	scnDefs []*scnDef
	scnErr  error
)

// scenarios loads and checks the embedded definitions once.
// scenarios is the built-in scenarios, then the user's own.
func scenarios() ([]*scnDef, error) {
	builtin, err := builtinScenarios()
	if err != nil {
		return nil, err
	}
	user, _ := userScenarios(builtin)
	return append(append([]*scnDef{}, builtin...), user...), nil
}

func builtinScenarios() ([]*scnDef, error) {
	scnOnce.Do(func() {
		files, err := fs.Glob(catalogFS, "catalog/scenarios/*.yaml")
		if err != nil {
			scnErr = err
			return
		}
		sort.Strings(files)
		for _, f := range files {
			b, err := catalogFS.ReadFile(f)
			if err != nil {
				scnErr = err
				return
			}
			d, err := parseScenario(b)
			if err != nil {
				scnErr = fmt.Errorf("%s: %v", path.Base(f), err)
				return
			}
			scnDefs = append(scnDefs, d)
		}
	})
	return scnDefs, scnErr
}

// runsOn refuses an engine the scenario is not written for.
func (d *scnDef) runsOn(engine string) error {
	if slices.Contains(d.Engines, engine) {
		return nil
	}
	names := map[string]string{"mysql": "MySQL", "postgres": "PostgreSQL", "mongodb": "MongoDB"}
	var on []string
	for _, e := range d.Engines {
		on = append(on, names[e])
	}
	return inputErr("%s is written for %s, not %s", d.Name, strings.Join(on, " and "), names[engine])
}

func scenarioByName(name string) (*scnDef, error) {
	defs, err := scenarios()
	if err != nil {
		return nil, err
	}
	for _, d := range defs {
		if d.Name == name {
			return d, nil
		}
	}
	return nil, fmt.Errorf("no scenario named %q", name)
}

// parseScenario reads and validates one definition.
func parseScenario(b []byte) (*scnDef, error) {
	var d scnDef
	if err := yaml.UnmarshalStrict(b, &d); err != nil {
		return nil, err
	}
	if d.Kind != "DataScenario" || d.Name == "" {
		return nil, fmt.Errorf("not a DataScenario with a name")
	}
	if d.Scale.Default <= 0 {
		d.Scale.Default = 1
	}
	if d.Scale.Max <= 0 {
		d.Scale.Max = 1000
	}
	d.gen = scnGenerators[d.Name]
	if d.gen == nil {
		d.gen, d.generic = scnGeneric, true
	}
	d.byName = map[string]*scnTable{}
	for i, t := range d.Tables {
		t.idx = i
		t.colIdx = map[string]int{}
		if _, dup := d.byName[t.Name]; dup {
			return nil, fmt.Errorf("table %s is defined twice", t.Name)
		}
		d.byName[t.Name] = t
		for j, c := range t.Columns {
			t.colIdx[c.Name] = j
			c.base, c.args = parseScnType(c.Type)
			switch c.base {
			case "id":
				t.hasID = true
				if c.Name != "id" {
					return nil, fmt.Errorf("%s.%s: an id column is called id", t.Name, c.Name)
				}
			case "ref", "string", "char", "text", "int", "bigint", "decimal", "bool", "date", "timestamp", "enum", "json":
			default:
				return nil, fmt.Errorf("%s.%s: unknown type %q", t.Name, c.Name, c.Type)
			}
			if c.base == "enum" && len(c.Values) == 0 {
				return nil, fmt.Errorf("%s.%s: an enum needs values", t.Name, c.Name)
			}
		}
		if !t.hasID && len(t.PrimaryKey) == 0 {
			return nil, fmt.Errorf("table %s has no primary key", t.Name)
		}
	}
	for _, t := range d.Tables {
		for _, c := range t.Columns {
			if c.base != "ref" {
				continue
			}
			rt, rc, ok := strings.Cut(c.Ref, ".")
			if !ok || d.byName[rt] == nil || rc != "id" {
				return nil, fmt.Errorf("%s.%s: ref %q must name another table's id", t.Name, c.Name, c.Ref)
			}
		}
		for _, grp := range append(append([][]string{t.PrimaryKey}, t.Unique...), t.Indexes...) {
			for _, n := range grp {
				if _, ok := t.colIdx[n]; !ok {
					return nil, fmt.Errorf("table %s: key or index column %s does not exist", t.Name, n)
				}
			}
		}
		if h := t.Hypertable; h != nil {
			if h.Chunk == "" {
				h.Chunk = "1 day"
			}
			if err := t.checkHypertable(); err != nil {
				return nil, err
			}
		}
	}
	if d.generic {
		if err := d.checkGeneric(); err != nil {
			return nil, err
		}
	}
	// The engines it runs on: as written, or else what it defines — a scenario of your own
	// without a mongodb: section is for MySQL and PostgreSQL alone.
	if len(d.Engines) == 0 {
		d.Engines = []string{"mysql", "postgres"}
		if len(d.MongoDB.Collections) > 0 {
			d.Engines = append(d.Engines, "mongodb")
		}
	}
	for _, e := range d.Engines {
		if e != "mysql" && e != "postgres" && e != "mongodb" {
			return nil, fmt.Errorf("engines: %q is not mysql, postgres or mongodb", e)
		}
	}
	if !slices.Contains(d.Engines, "mongodb") {
		return &d, nil
	}
	// Every table must reach MongoDB, as a collection or embedded in one.
	seen := map[string]bool{}
	for _, mc := range d.MongoDB.Collections {
		if d.byName[mc.From] == nil {
			return nil, fmt.Errorf("mongodb collection %s: no table %s", mc.Name, mc.From)
		}
		seen[mc.From] = true
		for _, e := range mc.Embed {
			et := d.byName[e.Table]
			if et == nil || et.colIdx == nil {
				return nil, fmt.Errorf("mongodb collection %s: no table %s to embed", mc.Name, e.Table)
			}
			if _, ok := et.colIdx[e.Key]; !ok {
				return nil, fmt.Errorf("mongodb collection %s: %s has no column %s", mc.Name, e.Table, e.Key)
			}
			seen[e.Table] = true
		}
	}
	for _, t := range d.Tables {
		if !seen[t.Name] {
			return nil, fmt.Errorf("table %s is in no MongoDB collection", t.Name)
		}
	}
	return &d, nil
}

// parseScnType splits "decimal(10,2)" into "decimal" and [10 2].
func parseScnType(s string) (string, []int) {
	s = strings.TrimSpace(s)
	i := strings.IndexByte(s, '(')
	if i < 0 {
		return s, nil
	}
	base := s[:i]
	var args []int
	for _, p := range strings.Split(strings.TrimSuffix(s[i+1:], ")"), ",") {
		n, _ := strconv.Atoi(strings.TrimSpace(p))
		args = append(args, n)
	}
	return base, args
}

// ------------------------------------------------------------- DDL

func (c *scnCol) arg(i, def int) int {
	if i < len(c.args) {
		return c.args[i]
	}
	return def
}

// sqlType is the column's type on an engine.
func (c *scnCol) sqlType(engine string) string {
	my := engine == "mysql"
	switch c.base {
	case "id":
		if my {
			return "BIGINT UNSIGNED NOT NULL AUTO_INCREMENT"
		}
		return "bigint GENERATED BY DEFAULT AS IDENTITY"
	case "ref":
		if my {
			return "BIGINT UNSIGNED"
		}
		return "bigint"
	case "string":
		return fmt.Sprintf("varchar(%d)", c.arg(0, 255))
	case "char":
		return fmt.Sprintf("char(%d)", c.arg(0, 1))
	case "text":
		return "text"
	case "int":
		if my {
			return "INT"
		}
		return "integer"
	case "bigint":
		return "bigint"
	case "decimal":
		if my {
			return fmt.Sprintf("DECIMAL(%d,%d)", c.arg(0, 12), c.arg(1, 2))
		}
		return fmt.Sprintf("numeric(%d,%d)", c.arg(0, 12), c.arg(1, 2))
	case "bool":
		if my {
			return "TINYINT(1)"
		}
		return "boolean"
	case "date":
		return "date"
	case "timestamp":
		if my {
			return "DATETIME"
		}
		return "timestamptz"
	case "enum":
		if my {
			var q []string
			for _, v := range c.Values {
				q = append(q, sqlLitFor("mysql", v))
			}
			return "ENUM(" + strings.Join(q, ",") + ")"
		}
		n := 1
		for _, v := range c.Values {
			n = max(n, len(v))
		}
		return fmt.Sprintf("varchar(%d)", n)
	case "json":
		if my {
			return "JSON"
		}
		return "jsonb"
	}
	return "text"
}

// shortName keeps a constraint or index name inside the servers' 63-character limit.
func shortName(prefix string, parts ...string) string {
	n := prefix + "_" + strings.Join(parts, "_")
	if len(n) <= 63 {
		return n
	}
	h := fnv.New32a()
	h.Write([]byte(n))
	return fmt.Sprintf("%s_%x", n[:54], h.Sum32())
}

// scnEnumType is one PostgreSQL enum type, with enum types on: its name and values.
type scnEnumType struct {
	name   string
	values []string
}

// enumTypes gives each enum column its PostgreSQL type. Columns with the same values share
// one, so a ticket's priority and its policy's compare as they would in a hand-made schema;
// the type is en_<column> when that name is unambiguous (en_priority), else named after the
// first column that uses it (en_shipments_status).
func (d *scnDef) enumTypes() ([]scnEnumType, map[[2]string]string) {
	type group struct {
		values []string
		cols   [][2]string
	}
	var groups []*group
	byKey := map[string]*group{}
	for _, t := range d.Tables {
		for _, c := range t.Columns {
			if c.base != "enum" {
				continue
			}
			k := strings.Join(c.Values, "\x00")
			g := byKey[k]
			if g == nil {
				g = &group{values: c.Values}
				byKey[k] = g
				groups = append(groups, g)
			}
			g.cols = append(g.cols, [2]string{t.Name, c.Name})
		}
	}
	colGroups := map[string]int{} // column name → how many groups have a column of that name
	for _, g := range groups {
		seen := map[string]bool{}
		for _, c := range g.cols {
			if !seen[c[1]] {
				seen[c[1]] = true
				colGroups[c[1]]++
			}
		}
	}
	var types []scnEnumType
	names := map[[2]string]string{}
	for _, g := range groups {
		name := shortName("en", g.cols[0][0], g.cols[0][1])
		same := true
		for _, c := range g.cols {
			same = same && c[1] == g.cols[0][1]
		}
		if same && colGroups[g.cols[0][1]] == 1 {
			name = shortName("en", g.cols[0][1])
		}
		types = append(types, scnEnumType{name: name, values: g.values})
		for _, c := range g.cols {
			names[c] = name
		}
	}
	return types, names
}

// createTables is the CREATE TABLE statements: columns, primary key, unique constraints and
// (on PostgreSQL) the enum CHECKs. Foreign keys and secondary indexes come after the load.
// With enumTypes on PostgreSQL, each enum column gets a type of its own (CREATE TYPE … AS
// ENUM) instead of a varchar with a CHECK; the types live in the scenario's database, so
// dropping it leaves none behind.
func (d *scnDef) createTables(engine string, enumTypes ...bool) []string {
	var out []string
	q := func(s string) string { return qIdent(engine, s) }
	types := engine == "postgres" && len(enumTypes) > 0 && enumTypes[0]
	var typeOf map[[2]string]string
	if types {
		var defs []scnEnumType
		defs, typeOf = d.enumTypes()
		for _, et := range defs {
			var vals []string
			for _, v := range et.values {
				vals = append(vals, sqlLit(v))
			}
			out = append(out, "CREATE TYPE "+q(et.name)+" AS ENUM ("+strings.Join(vals, ", ")+");")
		}
	}
	for _, t := range d.Tables {
		var lines []string
		for _, c := range t.Columns {
			typ := c.sqlType(engine)
			if types && c.base == "enum" {
				typ = q(typeOf[[2]string{t.Name, c.Name}])
			}
			l := q(c.Name) + " " + typ
			if c.base != "id" && !c.Nullable {
				l += " NOT NULL"
			}
			lines = append(lines, l)
		}
		pk := t.PrimaryKey
		if t.hasID {
			pk = []string{"id"}
		}
		lines = append(lines, "PRIMARY KEY ("+quoteList(engine, pk)+")")
		for _, c := range t.Columns {
			if c.Unique {
				lines = append(lines, "CONSTRAINT "+q(shortName("uq", t.Name, c.Name))+" UNIQUE ("+q(c.Name)+")")
			}
			if c.base == "enum" && engine != "mysql" && !types {
				var vals []string
				for _, v := range c.Values {
					vals = append(vals, sqlLit(v))
				}
				lines = append(lines, "CONSTRAINT "+q(shortName("ck", t.Name, c.Name))+" CHECK ("+q(c.Name)+" IN ("+strings.Join(vals, ",")+"))")
			}
		}
		for _, u := range t.Unique {
			lines = append(lines, "CONSTRAINT "+q(shortName("uq", append([]string{t.Name}, u...)...))+" UNIQUE ("+quoteList(engine, u)+")")
		}
		stmt := "CREATE TABLE " + q(t.Name) + " (\n  " + strings.Join(lines, ",\n  ") + "\n)"
		if engine == "mysql" {
			stmt += " ENGINE=InnoDB DEFAULT CHARSET=utf8mb4"
		}
		out = append(out, stmt+";")
	}
	return out
}

func quoteList(engine string, cols []string) string {
	q := make([]string, len(cols))
	for i, c := range cols {
		q[i] = qIdent(engine, c)
	}
	return strings.Join(q, ", ")
}

// foreignKeys is the ALTER TABLE statements that add every reference.
// dropForeignKeys drops the scenario's foreign keys that exist (by name), before rows are
// added to an existing data set; foreignKeys adds them back, checking every row.
func (d *scnDef) dropForeignKeys(engine string, have map[string]bool) []string {
	var out []string
	for _, t := range d.Tables {
		for _, c := range t.Columns {
			if name := shortName("fk", t.Name, c.Name); c.base == "ref" && have[name] {
				drop := "DROP CONSTRAINT "
				if engine == "mysql" {
					drop = "DROP FOREIGN KEY "
				}
				out = append(out, "ALTER TABLE "+qIdent(engine, t.Name)+" "+drop+qIdent(engine, name)+";")
			}
		}
	}
	return out
}

func (d *scnDef) foreignKeys(engine string) []string {
	var out []string
	for _, t := range d.Tables {
		for _, c := range t.Columns {
			if c.base != "ref" {
				continue
			}
			rt, _, _ := strings.Cut(c.Ref, ".")
			out = append(out, fmt.Sprintf("ALTER TABLE %s ADD CONSTRAINT %s FOREIGN KEY (%s) REFERENCES %s (%s);",
				qIdent(engine, t.Name), qIdent(engine, shortName("fk", t.Name, c.Name)), qIdent(engine, c.Name),
				qIdent(engine, rt), qIdent(engine, "id")))
		}
	}
	return out
}

// secondaryIndexes is the CREATE INDEX statements. A foreign-key column with no index of its
// own gets none: the indexes are the ones the definition asks for (MySQL adds its own for
// foreign keys).
func (d *scnDef) secondaryIndexes(engine string) []string {
	var out []string
	for _, t := range d.Tables {
		for _, ix := range t.Indexes {
			out = append(out, fmt.Sprintf("CREATE INDEX %s ON %s (%s);",
				qIdent(engine, shortName("ix", append([]string{t.Name}, ix...)...)), qIdent(engine, t.Name), quoteList(engine, ix)))
		}
	}
	return out
}

const scnMarker = "_dbcanvas_dataset"

func markerDDL(engine string) string {
	if engine == "mysql" {
		return "CREATE TABLE `" + scnMarker + "` (id INT NOT NULL PRIMARY KEY, scenario VARCHAR(64) NOT NULL, version INT NOT NULL, scale VARCHAR(16) NOT NULL, seed BIGINT NOT NULL, as_of DATETIME NOT NULL, created_at DATETIME NOT NULL, job_id VARCHAR(32) NOT NULL) ENGINE=InnoDB;"
	}
	return `CREATE TABLE "` + scnMarker + `" (id integer PRIMARY KEY, scenario varchar(64) NOT NULL, version integer NOT NULL, scale varchar(16) NOT NULL, seed bigint NOT NULL, as_of timestamptz NOT NULL, created_at timestamptz NOT NULL, job_id varchar(32) NOT NULL);`
}

// checkHypertable: TimescaleDB partitions on a timestamp column, and every primary or unique
// key must include it.
func (t *scnTable) checkHypertable() error {
	h := t.Hypertable
	i, ok := t.colIdx[h.Time]
	if !ok || t.Columns[i].base != "timestamp" {
		return fmt.Errorf("table %s: hypertable time column %q is not a timestamp column", t.Name, h.Time)
	}
	if !reChunk.MatchString(h.Chunk) {
		return fmt.Errorf("table %s: hypertable chunk %q is not an interval such as \"1 day\"", t.Name, h.Chunk)
	}
	keys := append([][]string{t.PrimaryKey}, t.Unique...)
	if t.hasID {
		keys[0] = []string{"id"}
	}
	for _, c := range t.Columns {
		if c.Unique {
			keys = append(keys, []string{c.Name})
		}
	}
	for _, k := range keys {
		if !slices.Contains(k, h.Time) {
			return fmt.Errorf("table %s: key (%s) must include the hypertable time column %s", t.Name, strings.Join(k, ", "), h.Time)
		}
	}
	return nil
}

var reChunk = regexp.MustCompile(`^[1-9][0-9]* (minute|hour|day|week|month)s?$`)

// hypertables are the TimescaleDB statements that partition the scenario's time series,
// run on PostgreSQL right after the tables are created, while they are empty.
func (d *scnDef) hypertables() []string {
	var out []string
	for _, t := range d.Tables {
		if h := t.Hypertable; h != nil {
			out = append(out, fmt.Sprintf("SELECT create_hypertable(%s, %s, chunk_time_interval => INTERVAL %s, if_not_exists => TRUE);",
				sqlLit(t.Name), sqlLit(h.Time), sqlLit(h.Chunk)))
		}
	}
	return out
}

// ddlText is the whole schema as one script, for the preview.
func (d *scnDef) ddlText(engine string, fks, idx bool, enumTypes ...bool) string {
	if engine == "mongodb" {
		var b strings.Builder
		for _, c := range d.MongoDB.Collections {
			fmt.Fprintf(&b, "db.createCollection(%q)   // from %s", c.Name, c.From)
			for _, e := range c.Embed {
				shape := "[ … ]"
				if e.One {
					shape = "{ … }"
				}
				fmt.Fprintf(&b, ", %s: %s from %s", e.As, shape, e.Table)
			}
			for _, dn := range c.Denormalize {
				fmt.Fprintf(&b, ", %s: {_id, %s}", dn.As, strings.Join(dn.Fields, ", "))
			}
			b.WriteString("\n")
		}
		for _, ix := range d.MongoDB.Indexes {
			fmt.Fprintf(&b, "db.%s.createIndex(%s%s)\n", ix.Collection, mongoKeysText(ix.Keys), map[bool]string{true: ", {unique: true}"}[ix.Unique])
		}
		return b.String()
	}
	parts := d.createTables(engine, enumTypes...)
	if hs := d.hypertables(); engine == "postgres" && len(hs) > 0 {
		parts = append(parts, "-- Where TimescaleDB is installed:\n-- CREATE EXTENSION IF NOT EXISTS timescaledb;\n-- "+strings.Join(hs, "\n-- "))
	}
	if fks {
		parts = append(parts, d.foreignKeys(engine)...)
	}
	if idx {
		parts = append(parts, d.secondaryIndexes(engine)...)
	}
	return strings.Join(parts, "\n\n")
}

func mongoKeysText(keys []string) string {
	var p []string
	for _, k := range keys {
		f, dir, _ := strings.Cut(k, ":")
		if dir == "" {
			dir = "1"
		}
		p = append(p, fmt.Sprintf("%q: %s", f, dir))
	}
	return "{" + strings.Join(p, ", ") + "}"
}

// ------------------------------------------------------------- values

// cents is a decimal amount in hundredths, so sums and products are exact.
type cents int64

func (c cents) String() string {
	neg := ""
	v := int64(c)
	if v < 0 {
		neg, v = "-", -v
	}
	return fmt.Sprintf("%s%d.%02d", neg, v/100, v%100)
}

// scnDec is a decimal with one digit after the point (leave days), in tenths.
type scnDec1 int64

func (d scnDec1) String() string {
	neg := ""
	v := int64(d)
	if v < 0 {
		neg, v = "-", -v
	}
	return fmt.Sprintf("%s%d.%d", neg, v/10, v%10)
}

type scnRow map[string]any

// sqlValue renders one value for a column.
func sqlValue(engine string, c *scnCol, v any) string {
	if v == nil {
		return "NULL"
	}
	switch x := v.(type) {
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case cents:
		return x.String()
	case scnDec1:
		return x.String()
	case scnDec4:
		return x.String()
	case float64:
		scale := 2
		if c.base == "decimal" {
			scale = c.arg(1, 2)
		}
		return strconv.FormatFloat(x, 'f', scale, 64)
	case bool:
		if engine == "mysql" {
			if x {
				return "1"
			}
			return "0"
		}
		return strconv.FormatBool(x)
	case time.Time:
		if c.base == "date" {
			return sqlLitFor(engine, x.UTC().Format("2006-01-02"))
		}
		if engine == "mysql" {
			return sqlLitFor(engine, x.UTC().Format("2006-01-02 15:04:05"))
		}
		return sqlLitFor(engine, x.UTC().Format("2006-01-02 15:04:05")+"+00")
	case string:
		return sqlLitFor(engine, x)
	case map[string]any:
		b, _ := json.Marshal(x)
		if engine == "mysql" {
			return sqlLitFor(engine, string(b))
		}
		return sqlLitFor(engine, string(b)) + "::jsonb"
	}
	return sqlLitFor(engine, fmt.Sprint(v))
}

func toInt64(v any) int64 {
	switch x := v.(type) {
	case int:
		return int64(x)
	case int64:
		return x
	}
	return 0
}

// ------------------------------------------------------------- generation framework

// scnSink receives the generated rows. A unit is a parent row and the rows that belong to it
// (an order with its lines, payments and shipment); MongoDB builds one document per unit.
type scnSink interface {
	emit(t *scnTable, r scnRow) error
	endUnit() error
	flush() error
}

type scnDeferred struct {
	table, col string
	id         int64
	val        any
}

type scnAbort struct{ err error }

// scnGen is what a scenario's row generator works with.
type scnGen struct {
	def    *scnDef
	r      *randSrc
	asOf   time.Time
	scale  float64
	sink   scnSink
	ctx    context.Context
	ids    map[string]int64
	base   map[string]int64 // adding rows: each table's ids continue from its maximum
	counts map[string]int64
	sets   map[string]map[string]bool
	defers []scnDeferred
	nEmit  int64
}

// n scales a base row count (at least one row).
func (g *scnGen) n(base int) int {
	return max(1, int(math.Round(float64(base)*g.scale)))
}

// id is the next id of a table, from 1.
func (g *scnGen) id(table string) int64 {
	g.ids[table]++
	return g.base[table] + g.ids[table]
}

// nextID is the id the next g.id(table) will return.
func (g *scnGen) nextID(table string) int64 { return g.base[table] + g.ids[table] + 1 }

// ref is the id of a table's i-th row (from 0) of this run, for code that keeps rows by
// position: when rows are added to an existing data set, ids do not start at 1.
func (g *scnGen) ref(table string, i int) int64 { return g.base[table] + int64(i+1) }

// emit sends a row; the scenario code never handles a write error, it is unwound to the run.
func (g *scnGen) emit(table string, r scnRow) {
	t := g.def.byName[table]
	if t == nil {
		panic(scnAbort{fmt.Errorf("internal: emit to unknown table %s", table)})
	}
	for k := range r {
		if _, ok := t.colIdx[k]; !ok {
			panic(scnAbort{fmt.Errorf("internal: %s has no column %s", table, k)})
		}
	}
	g.counts[table]++
	g.nEmit++
	if g.nEmit%4096 == 0 && g.ctx.Err() != nil {
		panic(scnAbort{g.ctx.Err()})
	}
	if err := g.sink.emit(t, r); err != nil {
		panic(scnAbort{err})
	}
}

// unit ends the current unit.
func (g *scnGen) unit() {
	if err := g.sink.endUnit(); err != nil {
		panic(scnAbort{err})
	}
}

// later sets a deferred reference once every table is loaded.
func (g *scnGen) later(table, col string, id int64, val any) {
	g.defers = append(g.defers, scnDeferred{table: table, col: col, id: id, val: val})
}

// uniq reports whether v is new in the named set (and adds it).
func (g *scnGen) uniq(set, v string) bool {
	m := g.sets[set]
	if m == nil {
		m = map[string]bool{}
		g.sets[set] = m
	}
	if m[v] {
		return false
	}
	m[v] = true
	return true
}

// run generates every row into the sink; a write error or a cancel comes back as an error.
func (g *scnGen) run() (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			if a, ok := rec.(scnAbort); ok {
				err = a.err
				return
			}
			err = fmt.Errorf("internal error: %v", rec)
		}
	}()
	g.def.gen(g)
	g.unit()
	return g.sink.flush()
}

func newScnGen(d *scnDef, seed int64, asOf time.Time, scale float64, sink scnSink, ctx context.Context) *scnGen {
	return &scnGen{def: d, r: newRandSrc(seed), asOf: asOf, scale: scale, sink: sink, ctx: ctx,
		ids: map[string]int64{}, base: map[string]int64{}, counts: map[string]int64{}, sets: map[string]map[string]bool{}}
}

// ------------------------------------------------------------- sinks

// countSink counts the rows and keeps the first few of each table, for the preview.
type countSink struct {
	engine string
	keep   int
	counts map[string]int64
	sample map[string][][]string
	bytes  map[string]int64
}

func (s *countSink) emit(t *scnTable, r scnRow) error {
	s.counts[t.Name]++
	lits := make([]string, len(t.Columns))
	n := 0
	for i, c := range t.Columns {
		lits[i] = sqlValue(s.engine, c, r[c.Name])
		n += len(lits[i]) + 1
	}
	s.bytes[t.Name] += int64(n)
	if len(s.sample[t.Name]) < s.keep {
		disp := make([]string, len(lits))
		for i, l := range lits {
			disp[i] = displayLit(l)
		}
		s.sample[t.Name] = append(s.sample[t.Name], disp)
	}
	return nil
}
func (s *countSink) endUnit() error { return nil }
func (s *countSink) flush() error   { return nil }

// ------------------------------------------------------------- the run

// scnRequest is a scenario run's settings, as the page and the API send them.
type scnRequest struct {
	Scenario    string  `json:"scenario"`
	Database    string  `json:"database"`
	Scale       float64 `json:"scale"`
	Seed        int64   `json:"seed"`
	AsOf        string  `json:"asOf"`
	Mode        string  `json:"mode"`    // create (default) | recreate | append
	Confirm     string  `json:"confirm"` // recreate: the database's name, typed
	ForeignKeys *bool   `json:"foreignKeys"`
	Indexes     *bool   `json:"indexes"`
	Verify      *bool   `json:"verify"`
	// EnumTypes makes each enum column a PostgreSQL ENUM type instead of a varchar with a
	// CHECK (Open decision 2). Ignored elsewhere: MySQL has ENUM columns already.
	EnumTypes bool `json:"enumTypes"`
	Batch     int  `json:"batch"`
	Threads   int  `json:"threads"`

	hadFKs bool // adding rows: the foreign keys came off for the load and go back on after
}

func boolOr(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

// normalize validates the request and fills its defaults.
func (q *scnRequest) normalize(d *scnDef) error {
	if q.Database == "" {
		q.Database = d.Database
	}
	if !nameOK(q.Database) || len(q.Database) > 63 || strings.ContainsAny(q.Database, "/\\.\"`$ ") {
		return inputErr("database %q: use letters, digits and _ (up to 63)", q.Database)
	}
	if q.Scale == 0 {
		q.Scale = d.Scale.Default
	}
	if q.Scale < 0.01 || q.Scale > d.Scale.Max {
		return inputErr("scale must be between 0.01 and %v", d.Scale.Max)
	}
	switch q.Mode {
	case "":
		q.Mode = "create"
	case "create", "recreate":
	case "append":
		if d.NoAppend != "" {
			return inputErr("rows cannot be added to a %s data set: %s; recreate it instead", d.Name, d.NoAppend)
		}
	default:
		return inputErr("mode must be create, recreate or append")
	}
	if q.Batch == 0 {
		q.Batch = 1000
	}
	if q.Batch < 1 || q.Batch > dgMaxBatch {
		return inputErr("batch must be between 1 and %s", fmtInt(dgMaxBatch))
	}
	if q.Threads == 0 {
		q.Threads = 4
	}
	if q.Threads < 1 || q.Threads > dgMaxThreads {
		return inputErr("threads must be between 1 and %d", dgMaxThreads)
	}
	if _, err := q.asOf(); err != nil {
		return err
	}
	return nil
}

// asOf is the data set's "now": the given date or time, else the current second.
func (q *scnRequest) asOf() (time.Time, error) {
	now := time.Now().UTC().Truncate(time.Second)
	if strings.TrimSpace(q.AsOf) == "" {
		return now, nil
	}
	t, ok := parseWhen(q.AsOf, now)
	if !ok {
		return time.Time{}, inputErr("asOf %q is not a date (2026-12-31) or a time (2026-12-31T10:00:00Z)", q.AsOf)
	}
	if t.After(now) {
		return time.Time{}, inputErr("asOf cannot be in the future")
	}
	if t.Year() < 2000 {
		return time.Time{}, inputErr("asOf must be in 2000 or later")
	}
	return t.UTC().Truncate(time.Second), nil
}

// estimate generates the scenario at scale min(scale, 1) into a counting sink and scales
// the counts up: exact at scale 1 or less, an estimate above it.
func estimateScenario(d *scnDef, engine string, q scnRequest, asOf time.Time, keep int) (*countSink, float64, error) {
	s := &countSink{engine: engine, keep: keep, counts: map[string]int64{}, sample: map[string][][]string{}, bytes: map[string]int64{}}
	scale := math.Min(q.Scale, 1)
	seed := q.Seed
	if seed == 0 {
		seed = 1
	}
	g := newScnGen(d, seed, asOf, scale, s, context.Background())
	if err := g.run(); err != nil {
		return nil, 0, err
	}
	return s, q.Scale / scale, nil
}
