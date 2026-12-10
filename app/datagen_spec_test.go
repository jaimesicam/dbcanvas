package main

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/bson"
)

// B6: the type decides first; a name only chooses among the type's generators.
func TestInferenceKindBeforeName(t *testing.T) {
	cases := []struct {
		col  dgColumn
		want string
	}{
		{dgColumn{Name: "link_count", UDT: "int4", DataType: "integer"}, genRandInt},
		{dgColumn{Name: "email_count", UDT: "int", DataType: "int"}, genRandInt},
		{dgColumn{Name: "ip_address", UDT: "inet", DataType: "inet"}, genIP},
		{dgColumn{Name: "state", UDT: "bpchar", DataType: "character(2)", CharLen: 2}, genRegion},
		{dgColumn{Name: "status", UDT: "varchar", DataType: "varchar(20)", CharLen: 20}, genEnum},
		{dgColumn{Name: "country_code", UDT: "char", DataType: "char(2)", CharLen: 2}, genCountryCode},
		{dgColumn{Name: "birth_date", UDT: "date", DataType: "date"}, genDOB},
		{dgColumn{Name: "created_at", UDT: "date", DataType: "date"}, genDate},
		{dgColumn{Name: "c_year", UDT: "year", DataType: "year"}, genYear},
		{dgColumn{Name: "c_time", UDT: "time", DataType: "time"}, genTimeOfDay},
		{dgColumn{Name: "c_bin", UDT: "varbinary", DataType: "varbinary(8)", CharLen: 8}, genBytes},
		{dgColumn{Name: "c_bit", UDT: "bit", DataType: "bit(8)", CharLen: 8}, genBits},
		{dgColumn{Name: "c_mac", UDT: "macaddr", DataType: "macaddr"}, genMAC},
		{dgColumn{Name: "c_iv", UDT: "interval", DataType: "interval"}, genInterval},
		{dgColumn{Name: "c_arr", UDT: "_int4", DataType: "integer[]"}, genArrayOf},
		{dgColumn{Name: "c_rng", UDT: "int4range", DataType: "int4range"}, genRange},
		{dgColumn{Name: "c_pt", UDT: "point", DataType: "point"}, genGeoPoint},
		{dgColumn{Name: "latitude", UDT: "numeric", DataType: "numeric(9,6)", NumPrecision: 9, NumScale: 6}, genLat},
		{dgColumn{Name: "product_name", UDT: "varchar", DataType: "varchar(60)", CharLen: 60}, genProduct},
		{dgColumn{Name: "cancelled", UDT: "varchar", DataType: "varchar(10)", CharLen: 10}, genText},
	}
	for _, c := range cases {
		if got := inferGenerator(c.col, dgTableMeta{}); got != c.want {
			t.Errorf("%s %s: %s, want %s", c.col.Name, c.col.DataType, got, c.want)
		}
	}
}

// B15: whatever is inferred is one of the column's choices.
func TestInferredGeneratorIsOffered(t *testing.T) {
	meta := dgTableMeta{Columns: []dgColumn{
		{Name: "is_active", UDT: "tinyint", DataType: "tinyint(1)"},
		{Name: "status", UDT: "varchar", DataType: "varchar(20)", CharLen: 20},
		{Name: "link_count", UDT: "int", DataType: "int"},
		{Name: "state", UDT: "char", DataType: "char(2)", CharLen: 2},
		{Name: "updated_at", UDT: "datetime", DataType: "datetime"},
		{Name: "created_at", UDT: "datetime", DataType: "datetime"},
		{Name: "unknown", UDT: "box", DataType: "box", Nullable: true},
	}}
	finishMeta(&meta)
	for _, c := range meta.Columns {
		if !hasStr(c.Generators, c.Generator) {
			t.Errorf("%s: inferred %s is not among %v", c.Name, c.Generator, c.Generators)
		}
	}
}

// B11: DECIMAL(p,p) holds less than one.
func TestDecimalMaxFitsScale(t *testing.T) {
	if m := decMax(dgColumn{NumPrecision: 3, NumScale: 3}); m >= 1 {
		t.Errorf("DECIMAL(3,3) max %v", m)
	}
	if m := decMax(dgColumn{NumPrecision: 5, NumScale: 2}); m > 999.99 {
		t.Errorf("DECIMAL(5,2) max %v", m)
	}
}

// B7: the uniqueness token stays inside the column's length.
func TestUniqueTokenFits(t *testing.T) {
	for _, limit := range []int{8, 12, 36} {
		v := withToken("consectetur adipiscing", genText, "ab12xyz", limit)
		if len(v) > limit || !strings.HasSuffix(v, "ab12xyz") {
			t.Errorf("limit %d: %q", limit, v)
		}
	}
	e := withToken("mary.smith12@harbor.example.com", genEmail, "zz9", 30)
	if len(e) > 30 || !strings.Contains(e, "zz9@") {
		t.Errorf("email: %q", e)
	}
}

// B24: the token never goes into a non-text value.
func TestTokenOnlyOnText(t *testing.T) {
	for _, c := range []dgColumn{
		{Name: "u", UDT: "uuid", DataType: "uuid", IsUnique: true},
		{Name: "happened_at", UDT: "timestamptz", DataType: "timestamp with time zone", IsUnique: true},
	} {
		g := colGen{col: c, gen: inferGenerator(c, dgTableMeta{}), opts: map[string]any{}}
		v := g.value(&genCtx{rng: newRand(1), engine: "postgres", uniq: "abcd"})
		if strings.Contains(v, "abcd") {
			t.Errorf("%s: token in %s", c.Name, v)
		}
	}
}

// B1, B19, B20: options that would crash or fail every row are refused.
func TestValidateColGen(t *testing.T) {
	text := dgColumn{Name: "s", UDT: "varchar", DataType: "varchar(20)", CharLen: 20, Nullable: true}
	text.Generators = generatorChoices(text, dgTableMeta{})
	num := dgColumn{Name: "n", UDT: "int", DataType: "int"}
	num.Generators = generatorChoices(num, dgTableMeta{})
	bad := []colGen{
		{col: text, gen: genTSDevice, opts: map[string]any{"devices": 0.0}},
		{col: num, gen: genRandInt, opts: map[string]any{"min": 10.0, "max": 1.0}},
		{col: num, gen: genConstant, opts: map[string]any{"value": "abc"}},
		{col: num, gen: genNull, opts: map[string]any{}},
		{col: text, gen: genText, opts: map[string]any{"nullPct": 120.0}},
		{col: text, gen: "no-such", opts: map[string]any{}},
	}
	for _, g := range bad {
		if validateColGen(g) == nil {
			t.Errorf("%s %s %v was accepted", g.col.Name, g.gen, g.opts)
		}
	}
	if err := validateColGen(colGen{col: num, gen: genRandInt, opts: map[string]any{"min": 1.0, "max": 10.0}}); err != nil {
		t.Error(err)
	}
}

// B3: a batch's values depend on the seed and its first row only.
func TestSeedPerBatch(t *testing.T) {
	col := dgColumn{Name: "s", UDT: "varchar", DataType: "varchar(40)", CharLen: 40}
	p := &dgPlan{gens: []colGen{{col: col, gen: genFullName, opts: map[string]any{}}}, seed: 42, nonce: "abcd"}
	a := p.rowLits(p.newCtx("mysql", 1000), 1000)
	b := p.rowLits(p.newCtx("mysql", 1000), 1000)
	if a[0] != b[0] {
		t.Errorf("%s != %s", a[0], b[0])
	}
}

func TestPatternGenerator(t *testing.T) {
	r := newRand(3)
	for _, p := range []string{`[A-Z]{3}-[0-9]{5}`, `^[0-9]{5}$`, `(EU|US)-\d{2,4}`, `[A-Z][0-9][A-Z] [0-9][A-Z][0-9]`, `[^,]{3}x?`} {
		re := regexp.MustCompile("^(?:" + strings.Trim(p, "^$") + ")$")
		for i := 0; i < 50; i++ {
			s := patternString(r, p)
			if !re.MatchString(s) {
				t.Fatalf("%s produced %q", p, s)
			}
		}
	}
}

func TestParseChecks(t *testing.T) {
	m := parseChecks("salary_check", "CHECK ((salary >= (1000)::numeric))")
	if c := m["salary"]; c == nil || c.Min == nil || *c.Min != 1000 {
		t.Errorf("salary: %+v", m)
	}
	m = parseChecks("d", "CHECK ((VALUE ~ '^[0-9]{5}$'::text))")
	if c := m["value"]; c == nil || c.Pattern != "^[0-9]{5}$" {
		t.Errorf("domain pattern: %+v", m)
	}
	m = parseChecks("s", "CHECK (((status)::text = ANY ((ARRAY['a'::character varying, 'b'::character varying])::text[])))")
	if c := m["status"]; c == nil || len(c.Values) != 2 {
		t.Errorf("in list: %+v", m["status"])
	}
	m = parseChecks("r", "(`rating` between 1 and 5)")
	if c := m["rating"]; c == nil || *c.Min != 1 || *c.Max != 5 {
		t.Errorf("between: %+v", m)
	}
	m = parseChecks("x", "CHECK ((end_date >= start_date))")
	if c := m["end_date"]; c == nil || c.Handled {
		t.Errorf("two columns should be unhandled: %+v", m)
	}
}

func TestPermuteIsABijection(t *testing.T) {
	for _, n := range []int64{1, 2, 7, 1000, 1_000_003 * 2} {
		if n > 100000 {
			continue
		}
		seen := map[int64]bool{}
		for i := int64(0); i < n; i++ {
			p := permute(i, n)
			if p < 0 || p >= n || seen[p] {
				t.Fatalf("n=%d: %d → %d repeats or is out of range", n, i, p)
			}
			seen[p] = true
		}
	}
}

// B29, B30, B31: nested options and skip apply, Int32 stays Int32, a constant keeps its type.
func TestMongoNestedAndTyped(t *testing.T) {
	gc := mongoTestCtx()
	cfg := dgGenConfig{Columns: []dgColConfig{
		{Name: "address", UDT: "object", Generator: genEmbedded, Fields: []dgColConfig{
			{Name: "zip", UDT: "string", Generator: genConstant, Options: map[string]any{"value": "12345"}},
			{Name: "secret", UDT: "string", Generator: genText, Skip: true},
		}},
		{Name: "scores", UDT: "array", Generator: genArray, Options: map[string]any{"len": 3.0},
			Elem: &dgColConfig{UDT: "int", Generator: genRandInt, Options: map[string]any{"min": 1.0, "max": 5.0}}},
		{Name: "k", UDT: "int", Generator: genConstant, Options: map[string]any{"value": "42"}},
	}}
	gens, err := resolveMongoGens(cfg)
	if err != nil {
		t.Fatal(err)
	}
	doc := mongoDoc(gens, gc).Map()
	addr := fmt.Sprint(doc["address"])
	if !strings.Contains(addr, "12345") || strings.Contains(addr, "secret") {
		t.Errorf("nested options or skip ignored: %v", addr)
	}
	for _, v := range doc["scores"].(bson.A) {
		if x := v.(int32); x < 1 || x > 5 {
			t.Errorf("array element %d outside 1..5", x)
		}
	}
	if v, ok := doc["k"].(int32); !ok || v != 42 {
		t.Errorf("constant: %T %v", doc["k"], doc["k"])
	}
	if _, err := resolveMongoGens(dgGenConfig{Columns: []dgColConfig{{Name: "n", UDT: "int", Generator: genRandInt, Options: map[string]any{"max": 5e9}}}}); err == nil {
		t.Error("an Int32 range past 2^31 was accepted")
	}
	if _, err := resolveMongoGens(dgGenConfig{Columns: []dgColConfig{{Name: "b", UDT: "binData", Generator: genBinary, Options: map[string]any{"len": -1.0}}}}); err == nil {
		t.Error("a negative binary length was accepted")
	}
}
