package main

import (
	"reflect"
	"strings"
	"testing"
)

// The forms PostgreSQL and MySQL store a list of allowed strings in.
func TestCheckAllowedStrings(t *testing.T) {
	for expr, want := range map[string][]string{
		"CHECK (((status)::text = 'paid'::text))": {"paid"},
		"CHECK (('paid'::text = (status)::text))": {"paid"},
		"CHECK (((status)::text = ANY ((ARRAY['draft'::character varying, 'paid'::character varying])::text[])))": {"draft", "paid"},
		"(`status` in (_utf8mb4'draft',_utf8mb4'paid'))":                                                          {"draft", "paid"},
		"((`status` = _utf8mb4'draft') or (`status` = _utf8mb4'it''s'))":                                          {"draft", "it's"},
	} {
		c := parseChecks("ck", expr)["status"]
		if c == nil || !c.Handled || !reflect.DeepEqual(c.Values, want) {
			t.Errorf("%s: %+v, want %v", expr, c, want)
		}
	}
	if c := parseChecks("ck", "CHECK (((a)::text = 'x'::text) OR ((b)::text = 'y'::text))"); c["a"] != nil && c["a"].Handled && len(c["a"].Values) > 0 {
		t.Errorf("two columns are not a list of values: %+v", c["a"])
	}
}

// With a list of free combinations, rows take only those, each once.
func TestPermIndexKeepsToFreeCombinations(t *testing.T) {
	sizes := []int{4, 3} // 12 combinations
	free := []int64{1, 2, 5, 7, 8, 11}
	got := map[int64]bool{}
	for row := int64(0); row < int64(len(free)); row++ {
		ctx := &genCtx{row: row, permSizes: map[int][]int{0: sizes}, permFree: map[int][]int64{0: free}}
		a, b := ctx.permIndex(permRef{0, 0}), ctx.permIndex(permRef{0, 1})
		combo := int64(a) + int64(b)*4
		if got[combo] {
			t.Fatalf("row %d repeats combination %d", row, combo)
		}
		got[combo] = true
	}
	for c := range got {
		ok := false
		for _, f := range free {
			ok = ok || f == c
		}
		if !ok {
			t.Fatalf("combination %d is not free", c)
		}
	}
}

// A three-character unique code never repeats one already in the table, whatever its case.
func TestShortCodesAvoidExistingOnes(t *testing.T) {
	free := freeTokens(3, []string{"LON", "nyc", "Sfo", "toolong", "x"})
	if len(free) != 36*36*36-3 {
		t.Fatalf("%d free", len(free))
	}
	g := colGen{col: dgColumn{Name: "code", DataType: "char(3)", UDT: "bpchar", CharLen: 3, IsUnique: true}, gen: genText, tokFree: free, shortTok: true}
	seen := map[string]bool{}
	for row := int64(0); row < 5000; row++ {
		v := g.value(&genCtx{row: row, engine: "mysql", rng: newRand(row)})
		low := strings.ToLower(v)
		if len(v) != 5 || seen[low] || low == "'lon'" || low == "'nyc'" || low == "'sfo'" {
			t.Fatalf("row %d: %s", row, v)
		}
		seen[low] = true
	}
}

// A unique column limited to a list takes only the values still free, each once.
func TestUniqueListTakesFreeValues(t *testing.T) {
	free := freeValues([]string{"low", "normal", "high", "urgent"}, []string{"LOW", "high"}, true)
	if !reflect.DeepEqual(free, []string{"normal", "urgent"}) {
		t.Fatalf("%v", free)
	}
	g := colGen{col: dgColumn{Name: "priority", DataType: "varchar(6)", IsUnique: true}, gen: genEnum, valFree: free}
	a, b := g.value(&genCtx{row: 0, engine: "postgres", rng: newRand(1)}), g.value(&genCtx{row: 1, engine: "postgres", rng: newRand(2)})
	if a == b || (a != "'normal'" && a != "'urgent'") || (b != "'normal'" && b != "'urgent'") {
		t.Fatalf("%s %s", a, b)
	}
	if got := allowedValues(dgColumn{DataType: "varchar(6)", Check: &dgCheck{Handled: true, Values: []string{"a", "b"}}}); len(got) != 2 {
		t.Fatalf("%v", got)
	}
}
