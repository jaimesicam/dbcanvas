package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// datagen_scn_yaml.go — scenarios defined in YAML alone. A scenario with no Go generator of its
// own (scnGenerators) is filled by scnGeneric from what its columns say: a value generator
// (gen), weighted enum values, an expression over the row's earlier columns and its parents'
// (expr), a share of NULLs (nullPct), and how references pick their parent (distribution).
// Tables are filled in foreign-key order, so a row can read its parents. Users keep their own
// scenarios in ~/.dbcanvas/scenarios/ (userScenarioDir), or import one in the page.

// scnColumnSpec is what a column of a YAML-only scenario says about its values.
type scnColumnSpec struct {
	Gen          string   `json:"gen,omitempty"`
	Pattern      string   `json:"pattern,omitempty"`
	Template     string   `json:"template,omitempty"`
	From         string   `json:"from,omitempty"`  // recent/between: a date, or an offset from the as-of time (-8y, -90d)
	Until        string   `json:"until,omitempty"` // default: the as-of time
	After        string   `json:"after,omitempty"` // a lower bound: an earlier column, or parent.column
	Expr         string   `json:"expr,omitempty"`
	NullPct      float64  `json:"nullPct,omitempty"`
	Min          *float64 `json:"min,omitempty"`
	Max          *float64 `json:"max,omitempty"`
	Pct          *float64 `json:"pct,omitempty"` // bool: the share of true
	Distribution string   `json:"distribution,omitempty"`

	weights []float64 // enum values given as {value: weight}
	expr    scnExpr
}

// scnNoOverlap: rows with the same key never overlap in time ([from, to); a NULL to is open).
type scnNoOverlap struct {
	Key  string `json:"key"`
	From string `json:"from"`
	To   string `json:"to"`
}

type scnConstraint struct {
	NoOverlap *scnNoOverlap `json:"noOverlap,omitempty"`
}

// UnmarshalJSON lets enum values be a list or a map of value → weight, and keeps the
// strictness of the rest (an unknown key is an error).
func (c *scnCol) UnmarshalJSON(b []byte) error {
	type plain scnCol
	var raw struct {
		plain
		Values json.RawMessage `json:"values,omitempty"`
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&raw); err != nil {
		return err
	}
	*c = scnCol(raw.plain)
	v := bytes.TrimSpace(raw.Values)
	switch {
	case len(v) == 0 || string(v) == "null":
	case v[0] == '[':
		if err := json.Unmarshal(v, &c.Values); err != nil {
			return fmt.Errorf("%s: values: %v", c.Name, err)
		}
	case v[0] == '{':
		var m map[string]float64
		if err := json.Unmarshal(v, &m); err != nil {
			return fmt.Errorf("%s: values: a map of value to weight: %v", c.Name, err)
		}
		for k := range m {
			c.Values = append(c.Values, k)
		}
		sort.Strings(c.Values)
		for _, k := range c.Values {
			if m[k] < 0 {
				return fmt.Errorf("%s: values: weight of %s is negative", c.Name, k)
			}
			c.weights = append(c.weights, m[k])
		}
	default:
		return fmt.Errorf("%s: values is a list or a map of weights", c.Name)
	}
	return nil
}

// UnmarshalJSON lets rows be a number (× scale), for a YAML-only scenario, or a description.
func (t *scnTable) UnmarshalJSON(b []byte) error {
	type plain scnTable
	var raw struct {
		plain
		Rows json.RawMessage `json:"rows,omitempty"`
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&raw); err != nil {
		return err
	}
	*t = scnTable(raw.plain)
	v := bytes.TrimSpace(raw.Rows)
	if len(v) == 0 {
		return nil
	}
	if v[0] == '"' {
		return json.Unmarshal(v, &t.Rows)
	}
	n, err := strconv.ParseFloat(string(v), 64)
	if err != nil || n < 1 || n > 1e9 {
		return fmt.Errorf("table %s: rows is a count from 1 or a description", t.Name)
	}
	t.count = int(n)
	t.Rows = fmtInt(int64(t.count)) + " × scale"
	if t.Fixed {
		t.Rows = fmtInt(int64(t.count)) + ", fixed"
	}
	return nil
}

var scnGens = map[string]bool{"fullname": true, "firstname": true, "lastname": true, "email": true, "company": true, "city": true,
	"country": true, "phone": true, "word": true, "sentence": true, "paragraph": true, "uuid": true, "pattern": true, "template": true,
	"recent": true, "between": true, "range": true, "bool": true}

// checkGeneric validates a YAML-only scenario: counts, generators, expressions, references.
func (d *scnDef) checkGeneric() error {
	for _, mc := range d.MongoDB.Collections {
		if len(mc.Embed) > 0 {
			return fmt.Errorf("mongodb collection %s: embedding needs a scenario with its own generator; give %s its own collection", mc.Name, mc.Embed[0].Table)
		}
	}
	if _, err := d.fillOrder(); err != nil {
		return err
	}
	for _, t := range d.Tables {
		if t.count == 0 {
			return fmt.Errorf("table %s: rows must be a count (a scenario without its own generator is filled from its YAML)", t.Name)
		}
		for i, c := range t.Columns {
			s := &c.scnColumnSpec
			if s.Gen != "" && !scnGens[s.Gen] {
				return fmt.Errorf("%s.%s: unknown gen %q", t.Name, c.Name, s.Gen)
			}
			if s.Gen == "pattern" && s.Pattern == "" || s.Gen == "template" && s.Template == "" {
				return fmt.Errorf("%s.%s: gen %s needs %s", t.Name, c.Name, s.Gen, s.Gen)
			}
			if s.NullPct != 0 && (!c.Nullable || s.NullPct < 0 || s.NullPct > 100) {
				return fmt.Errorf("%s.%s: nullPct is a percentage, on a nullable column", t.Name, c.Name)
			}
			if s.Distribution != "" && (c.base != "ref" || s.Distribution != "uniform" && s.Distribution != "zipf") {
				return fmt.Errorf("%s.%s: distribution is uniform or zipf, on a ref", t.Name, c.Name)
			}
			for _, off := range []string{s.From, s.Until} {
				if _, err := scnWhen(off, time.Now()); off != "" && err != nil {
					return fmt.Errorf("%s.%s: %v", t.Name, c.Name, err)
				}
			}
			if s.After != "" {
				if _, err := d.resolveName(t, i, s.After); err != nil {
					return fmt.Errorf("%s.%s: after: %v", t.Name, c.Name, err)
				}
			}
			if s.Template != "" {
				for _, m := range reTemplate.FindAllStringSubmatch(s.Template, -1) {
					if n := m[1]; n != "id" && n != "domain" && n != "word" && n != "n" {
						if _, err := d.resolveName(t, i, n); err != nil {
							return fmt.Errorf("%s.%s: template: %v", t.Name, c.Name, err)
						}
					}
				}
			}
			if s.Expr != "" {
				e, err := parseScnExpr(s.Expr)
				if err != nil {
					return fmt.Errorf("%s.%s: expr: %v", t.Name, c.Name, err)
				}
				for _, n := range e.names() {
					if _, err := d.resolveName(t, i, n); err != nil {
						return fmt.Errorf("%s.%s: expr: %v", t.Name, c.Name, err)
					}
				}
				s.expr = e
			}
		}
		for _, k := range t.Constraints {
			o := k.NoOverlap
			if o == nil {
				return fmt.Errorf("table %s: a constraint is noOverlap: {key, from, to}", t.Name)
			}
			for _, n := range []string{o.Key, o.From, o.To} {
				if _, ok := t.colIdx[n]; !ok {
					return fmt.Errorf("table %s: noOverlap column %q does not exist", t.Name, n)
				}
			}
		}
	}
	return nil
}

// scnRef is how a name in an expression, template or after reaches a value: a column of the
// row itself (an earlier one), or a column of the parent row one of its refs points to.
type scnRef struct {
	via int // the ref column's index, or -1 for the row's own column
	col string
}

func (d *scnDef) resolveName(t *scnTable, before int, name string) (scnRef, error) {
	if p, col, ok := strings.Cut(name, "."); ok {
		for i, c := range t.Columns {
			if c.base != "ref" {
				continue
			}
			rt, _, _ := strings.Cut(c.Ref, ".")
			if c.Name == p || rt == p {
				if _, ok := d.byName[rt].colIdx[col]; !ok {
					return scnRef{}, fmt.Errorf("%s has no column %s", rt, col)
				}
				return scnRef{via: i, col: col}, nil
			}
		}
		return scnRef{}, fmt.Errorf("%s: no reference from %s to %s", name, t.Name, p)
	}
	i, ok := t.colIdx[name]
	if !ok {
		return scnRef{}, fmt.Errorf("%s has no column %s", t.Name, name)
	}
	if i >= before {
		return scnRef{}, fmt.Errorf("%s comes after this column (a value can only use the columns before it)", name)
	}
	return scnRef{via: -1, col: name}, nil
}

// fillOrder is the tables, parents first. A reference to itself is allowed when nullable
// (it points at an earlier row); another cycle is refused.
func (d *scnDef) fillOrder() ([]*scnTable, error) {
	var out []*scnTable
	state := map[string]int{}
	var visit func(t *scnTable) error
	visit = func(t *scnTable) error {
		switch state[t.Name] {
		case 1:
			return fmt.Errorf("tables %s and its references form a cycle: a scenario without its own generator cannot fill it", t.Name)
		case 2:
			return nil
		}
		state[t.Name] = 1
		for _, c := range t.Columns {
			if c.base != "ref" {
				continue
			}
			rt, _, _ := strings.Cut(c.Ref, ".")
			if rt == t.Name {
				if !c.Nullable {
					return fmt.Errorf("%s.%s: a reference to its own table must be nullable", t.Name, c.Name)
				}
				continue
			}
			if err := visit(d.byName[rt]); err != nil {
				return err
			}
		}
		state[t.Name] = 2
		out = append(out, t)
		return nil
	}
	for _, t := range d.Tables {
		if err := visit(t); err != nil {
			return nil, err
		}
	}
	return out, nil
}

var reOffset = regexp.MustCompile(`^([+-]?\d+(?:\.\d+)?)(m|h|d|w|mo|y)$`)

// scnWhen reads a time: now, a date (2026-01-31), or an offset from the as-of time (-8y, -90d, +2w).
func scnWhen(s string, asOf time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" || s == "now" {
		return asOf, nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), nil
	}
	m := reOffset.FindStringSubmatch(s)
	if m == nil {
		return time.Time{}, fmt.Errorf("%q is not a time: use now, a date (2026-01-31) or an offset such as -8y or -90d", s)
	}
	n, _ := strconv.ParseFloat(m[1], 64)
	switch m[2] {
	case "y":
		return asOf.AddDate(int(n), 0, int(math.Round((n-math.Trunc(n))*365))), nil
	case "mo":
		return asOf.AddDate(0, int(n), 0), nil
	}
	return asOf.Add(time.Duration(n * float64(scnUnit[m[2]]))), nil
}

var scnUnit = map[string]time.Duration{"s": time.Second, "m": time.Minute, "h": time.Hour, "d": 24 * time.Hour, "w": 7 * 24 * time.Hour, "y": 365 * 24 * time.Hour}

var reTemplate = regexp.MustCompile(`\{([a-zA-Z_][a-zA-Z0-9_.]*)(?:\|([a-z|]+))?\}`)

// scnGeneric fills a YAML-only scenario.
func scnGeneric(g *scnGen) {
	d := g.def
	order, _ := d.fillOrder()
	rows := map[string][]scnRow{}
	zipfs := map[string]*zipf{}
	for _, t := range order {
		n := t.count
		if !t.Fixed {
			n = g.n(t.count)
		}
		spans := map[string][][2]time.Time{}
		var keys [][]string
		if len(t.PrimaryKey) > 0 && !t.hasID {
			keys = append(keys, t.PrimaryKey)
		}
		keys = append(keys, t.Unique...)
		for i := 0; i < n; i++ {
			for try := 0; try < 25; try++ {
				row, ok := g.genericRow(t, rows, zipfs)
				if !ok {
					continue
				}
				clash := false
				for _, k := range t.Constraints {
					o := k.NoOverlap
					from, ok := row[o.From].(time.Time)
					if !ok {
						continue
					}
					to, ok := row[o.To].(time.Time)
					if !ok {
						to = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
					}
					kv := fmt.Sprint(row[o.Key])
					for _, s := range spans[o.Key+"\x00"+kv] {
						if from.Before(s[1]) && s[0].Before(to) {
							clash = true
						}
					}
				}
				for _, k := range keys {
					var parts []string
					for _, c := range k {
						parts = append(parts, fmt.Sprint(row[c]))
					}
					if g.sets[t.Name+"\x00key"][strings.Join(k, ",")+"\x00"+strings.Join(parts, "\x00")] {
						clash = true
					}
				}
				if clash {
					continue
				}
				for _, k := range keys {
					var parts []string
					for _, c := range k {
						parts = append(parts, fmt.Sprint(row[c]))
					}
					g.uniq(t.Name+"\x00key", strings.Join(k, ",")+"\x00"+strings.Join(parts, "\x00"))
				}
				for _, k := range t.Constraints {
					o := k.NoOverlap
					if from, ok := row[o.From].(time.Time); ok {
						to, ok := row[o.To].(time.Time)
						if !ok {
							to = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
						}
						spans[o.Key+"\x00"+fmt.Sprint(row[o.Key])] = append(spans[o.Key+"\x00"+fmt.Sprint(row[o.Key])], [2]time.Time{from, to})
					}
				}
				if t.hasID {
					row["id"] = g.id(t.Name)
				}
				rows[t.Name] = append(rows[t.Name], row)
				g.emit(t.Name, row)
				g.unit()
				break
			}
		}
	}
}

// genericRow makes one row of a YAML-only table; ok is false when a unique value could not be
// found (the caller tries again).
func (g *scnGen) genericRow(t *scnTable, rows map[string][]scnRow, zipfs map[string]*zipf) (scnRow, bool) {
	r := g.r
	row := scnRow{}
	parents := make([]scnRow, len(t.Columns))
	var person *personRec
	who := func() personRec {
		if person == nil {
			p := r.person()
			person = &p
		}
		return *person
	}
	id := g.nextID(t.Name)
	get := func(i int, name string) any {
		ref, _ := g.def.resolveName(t, i, name)
		if ref.via < 0 {
			return row[ref.col]
		}
		if p := parents[ref.via]; p != nil {
			return p[ref.col]
		}
		return nil
	}
	for i, c := range t.Columns {
		s := &c.scnColumnSpec
		if c.base == "id" {
			continue
		}
		if c.base == "ref" {
			rt, _, _ := strings.Cut(c.Ref, ".")
			pool := rows[rt]
			if len(pool) == 0 || c.Nullable && r.pct(s.NullPct) {
				row[c.Name] = nil
				continue
			}
			k := 0
			if s.Distribution == "zipf" {
				z := zipfs[t.Name+"."+c.Name]
				if z == nil || len(z.cum) != len(pool) {
					if rt == t.Name {
						k = r.Intn(len(pool)) // a growing pool: uniform
					} else {
						z = newZipf(r, len(pool), 1.1)
						zipfs[t.Name+"."+c.Name] = z
					}
				}
				if z != nil && len(z.cum) == len(pool) {
					k = z.sample(r)
				}
			} else {
				k = r.Intn(len(pool))
			}
			parents[i] = pool[k]
			row[c.Name] = pool[k]["id"]
			continue
		}
		if c.Nullable && s.NullPct > 0 && r.pct(s.NullPct) {
			row[c.Name] = nil
			continue
		}
		var v any
		var err error
		for try := 0; try < 20; try++ {
			v, err = g.genericValue(t, i, c, get, who, id)
			if err != nil {
				panic(fmt.Errorf("%s.%s: %v", t.Name, c.Name, err))
			}
			if !c.Unique || v == nil || g.uniq(t.Name+"."+c.Name, fmt.Sprint(v)) {
				break
			}
			if str, ok := v.(string); ok && try == 19 {
				v = scnClip(c, str+"-"+strconv.FormatInt(id, 10))
				if !g.uniq(t.Name+"."+c.Name, v.(string)) {
					return nil, false
				}
			} else if try == 19 {
				return nil, false
			}
		}
		row[c.Name] = v
	}
	return row, true
}

func (g *scnGen) genericValue(t *scnTable, i int, c *scnCol, get func(int, string) any, who func() personRec, id int64) (any, error) {
	r, s := g.r, &c.scnColumnSpec
	if s.expr != nil {
		v, err := s.expr.eval(func(n string) any { return get(i, n) }, g)
		if err != nil {
			return nil, err
		}
		return scnConvert(c, v)
	}
	if c.base == "enum" || len(c.Values) > 0 && s.Gen == "" {
		if len(s.weights) > 0 {
			return c.Values[r.weighted(s.weights...)], nil
		}
		return c.Values[r.Intn(len(c.Values))], nil
	}
	gen := s.Gen
	if gen == "" {
		gen = map[string]string{"string": "word", "char": "pattern", "text": "paragraph", "int": "range", "bigint": "range", "decimal": "range",
			"bool": "bool", "date": "recent", "timestamp": "recent", "json": "json"}[c.base]
	}
	lo := func(def float64) float64 {
		if s.Min != nil {
			return *s.Min
		}
		return def
	}
	hi := func(def float64) float64 {
		if s.Max != nil {
			return *s.Max
		}
		return def
	}
	switch gen {
	case "fullname":
		p := who()
		return scnClip(c, p.First+" "+p.Last), nil
	case "firstname":
		return scnClip(c, who().First), nil
	case "lastname":
		return scnClip(c, who().Last), nil
	case "email":
		return scnClip(c, emailAt(who(), id, sampleDomain(r.Rand))), nil
	case "company":
		return scnClip(c, pick(r.Rand, companies)), nil
	case "city":
		return scnClip(c, pick(r.Rand, cities)), nil
	case "country":
		return scnClip(c, pick(r.Rand, countries)), nil
	case "phone":
		return scnClip(c, patternString(r.Rand, "[2-9][0-9]{2} [2-9][0-9]{2} [0-9]{4}")), nil
	case "word":
		return scnClip(c, pick(r.Rand, words)), nil
	case "sentence":
		return scnClip(c, sentence(r.Rand, 4, 12)), nil
	case "paragraph":
		return scnClip(c, paragraph(r.Rand, 2, 5)), nil
	case "uuid":
		return scnClip(c, randUUID(r.Rand)), nil
	case "pattern":
		p := s.Pattern
		if p == "" {
			p = fmt.Sprintf("[A-Z0-9]{%d}", max(1, c.arg(0, 8)))
		}
		return scnClip(c, patternString(r.Rand, p)), nil
	case "template":
		out := reTemplate.ReplaceAllStringFunc(s.Template, func(m string) string {
			sm := reTemplate.FindStringSubmatch(m)
			var v string
			switch sm[1] {
			case "id":
				v = strconv.FormatInt(id, 10)
			case "domain":
				v = sampleDomain(r.Rand)
			case "word":
				v = pick(r.Rand, words)
			case "n":
				v = strconv.Itoa(r.Intn(1000))
			default:
				if x := get(i, sm[1]); x != nil {
					v = scnText(x)
				}
			}
			for _, f := range strings.Split(sm[2], "|") {
				switch f {
				case "slug":
					v = slugify(v)
				case "lower":
					v = strings.ToLower(v)
				case "upper":
					v = strings.ToUpper(v)
				case "nospace":
					v = strings.Map(func(r rune) rune {
						if unicode.IsSpace(r) || r == '-' {
							return -1
						}
						return r
					}, slugify(v))
				}
			}
			return v
		})
		return scnClip(c, out), nil
	case "recent", "between":
		from, _ := scnWhen(s.From, g.asOf)
		if s.From == "" {
			from = g.asOf.AddDate(-1, 0, 0)
		}
		until, _ := scnWhen(s.Until, g.asOf)
		if s.After != "" {
			if a, ok := get(i, s.After).(time.Time); ok && a.After(from) {
				from = a
			}
		}
		var at time.Time
		switch {
		case !from.Before(until):
			at = from
		case gen == "recent":
			at = r.recent(from, until)
		default:
			at = r.between(from, until)
		}
		return scnConvert(c, at.Truncate(time.Second))
	case "range":
		a, b := lo(0), hi(1000)
		if b < a {
			a, b = b, a
		}
		return scnConvert(c, a+r.Float64()*(b-a))
	case "bool":
		p := 50.0
		if s.Pct != nil {
			p = *s.Pct
		}
		return scnConvert(c, r.pct(p))
	case "json":
		return map[string]any{}, nil
	}
	return nil, fmt.Errorf("gen %s does not fit a %s column", gen, c.base)
}

// scnText renders a value inside a template.
func scnText(v any) string {
	switch x := v.(type) {
	case time.Time:
		return x.Format("2006-01-02")
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

// scnClip trims a string to the column's length.
func scnClip(c *scnCol, s string) string {
	if n := c.arg(0, 0); (c.base == "string" || c.base == "char") && n > 0 && len([]rune(s)) > n {
		return string([]rune(s)[:n])
	}
	return s
}

// scnConvert turns a computed value into the column's type.
func scnConvert(c *scnCol, v any) (any, error) {
	if v == nil {
		if !c.Nullable {
			return nil, fmt.Errorf("the value is NULL but the column is not nullable")
		}
		return nil, nil
	}
	switch c.base {
	case "int", "bigint":
		switch x := v.(type) {
		case float64:
			return int64(math.Round(x)), nil
		case bool:
			if x {
				return int64(1), nil
			}
			return int64(0), nil
		}
	case "decimal":
		if x, ok := v.(float64); ok {
			switch c.arg(1, 2) {
			case 2:
				return cents(math.Round(x * 100)), nil
			case 1:
				return scnDec1(math.Round(x * 10)), nil
			case 4:
				return scnDec4(math.Round(x * 10000)), nil
			}
			p := math.Pow(10, float64(c.arg(1, 2)))
			return math.Round(x*p) / p, nil
		}
	case "date":
		if x, ok := v.(time.Time); ok {
			return dateOnly(x), nil
		}
	case "timestamp":
		if x, ok := v.(time.Time); ok {
			return x.Truncate(time.Second), nil
		}
	case "bool":
		switch x := v.(type) {
		case bool:
			return x, nil
		case float64:
			return x != 0, nil
		}
	case "string", "char", "text", "enum":
		var s string
		switch x := v.(type) {
		case string:
			s = x
		case time.Duration:
			return nil, fmt.Errorf("a duration does not fit a %s column", c.base)
		default:
			s = scnText(x)
		}
		if c.base == "enum" && !slicesContains(c.Values, s) {
			return nil, fmt.Errorf("%q is not one of the values", s)
		}
		return scnClip(c, s), nil
	case "json":
		return map[string]any{"value": v}, nil
	}
	return nil, fmt.Errorf("a %T does not fit a %s column", v, c.base)
}

func slicesContains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// ------------------------------------------------------------- user scenarios

// userScenarioDir is where people keep their own scenarios (~/.dbcanvas/scenarios); empty
// in tests.
var userScenarioDir string

// userScenarios reads the scenarios in userScenarioDir; a file that does not parse, or that
// takes a built-in scenario's name, is reported and skipped.
func userScenarios(builtin []*scnDef) ([]*scnDef, []string) {
	if userScenarioDir == "" {
		return nil, nil
	}
	files, _ := filepath.Glob(filepath.Join(userScenarioDir, "*.yaml"))
	sort.Strings(files)
	taken := map[string]bool{}
	for _, d := range builtin {
		taken[d.Name] = true
	}
	var out []*scnDef
	var problems []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err == nil {
			var d *scnDef
			if d, err = parseScenario(b); err == nil {
				if taken[d.Name] {
					err = fmt.Errorf("a scenario named %s already exists", d.Name)
				} else {
					d.User = true
					taken[d.Name] = true
					out = append(out, d)
					continue
				}
			}
		}
		problems = append(problems, filepath.Base(f)+": "+err.Error())
	}
	return out, problems
}

var reScnName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// saveUserScenario checks a scenario and keeps it in userScenarioDir. It must parse, take no
// built-in name, and generate rows at a small scale without an error.
func saveUserScenario(b []byte, replace bool) (*scnDef, error) {
	if userScenarioDir == "" {
		return nil, fmt.Errorf("no folder for scenarios")
	}
	d, err := parseScenario(b)
	if err != nil {
		return nil, inputErr("%v", err)
	}
	if !reScnName.MatchString(d.Name) {
		return nil, inputErr("name %q: lower-case letters, digits and _ (up to 40), starting with a letter", d.Name)
	}
	if !d.generic {
		return nil, inputErr("%s is a built-in scenario's name", d.Name)
	}
	builtin, err := builtinScenarios()
	if err != nil {
		return nil, err
	}
	for _, x := range builtin {
		if x.Name == d.Name {
			return nil, inputErr("%s is a built-in scenario's name", d.Name)
		}
	}
	p := filepath.Join(userScenarioDir, d.Name+".yaml")
	if _, err := os.Stat(p); err == nil && !replace {
		return nil, inputErr("a scenario named %s already exists: replace it, or give this one another name", d.Name)
	}
	if _, _, err := estimateScenario(d, "postgres", scnRequest{Scale: 0.05, Seed: 1}, time.Now().UTC(), 0); err != nil {
		return nil, inputErr("generating rows: %v", err)
	}
	if err := os.MkdirAll(userScenarioDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		return nil, err
	}
	d.User = true
	return d, nil
}

// deleteUserScenario removes one of the user's scenarios.
func deleteUserScenario(name string) error {
	if userScenarioDir == "" || !reScnName.MatchString(name) {
		return inputErr("no scenario of yours named %q", name)
	}
	err := os.Remove(filepath.Join(userScenarioDir, name+".yaml"))
	if os.IsNotExist(err) {
		return inputErr("no scenario of yours named %q", name)
	}
	return err
}
