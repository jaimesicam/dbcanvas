package main

import (
	"math/rand"
	"strings"
	"testing"
	"time"
)

func TestComputedColumns(t *testing.T) {
	col := func(name, typ string, scale int) dgColumn {
		return dgColumn{Name: name, DataType: typ, UDT: typ, NumScale: scale, CharLen: map[bool]int{true: 40}[typ == "varchar"]}
	}
	gens := []colGen{
		{col: col("total", "numeric", 2), gen: genExpr, opts: map[string]any{"expr": "quantity * price"}},
		{col: col("quantity", "integer", 0), gen: genRandInt},
		{col: col("price", "numeric", 2), gen: genPrice},
		{col: col("created_at", "timestamp", 0), gen: genTimestamp},
		{col: col("updated_at", "timestamp", 0), gen: genExpr, opts: map[string]any{"expr": "created_at + 3d"}},
		{col: col("label", "varchar", 0), gen: genCopy, opts: map[string]any{"from": "sku"}},
		{col: col("sku", "varchar", 0), gen: genSKU},
		{col: col("doubled", "numeric", 2), gen: genExpr, opts: map[string]any{"expr": "total * 2"}},
	}
	exprs, err := planColExprs(gens)
	if err != nil {
		t.Fatal(err)
	}
	// total comes before doubled, which uses it, though both are expressions.
	pos := map[string]int{}
	for i, x := range exprs {
		pos[gens[x.idx].col.Name] = i
	}
	if pos["total"] > pos["doubled"] {
		t.Fatalf("order %v", pos)
	}
	gc := &genCtx{rng: rand.New(rand.NewSource(3)), engine: "postgres", now: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)}
	out := make([]string, len(gens))
	for j, g := range gens {
		out[j] = g.value(gc)
	}
	if out[0] != "NULL" {
		t.Fatalf("expr before evaluation: %s", out[0])
	}
	if err := evalColExprs(gc, gens, exprs, out); err != nil {
		t.Fatal(err)
	}
	q := unLit(gens[1].col, out[1], "postgres").(float64)
	p := unLit(gens[2].col, out[2], "postgres").(float64)
	tot := unLit(gens[0].col, out[0], "postgres").(float64)
	if d := tot - q*p; d > 0.006 || d < -0.006 || !strings.Contains(out[0], ".") {
		t.Fatalf("total %s for %v × %v", out[0], q, p)
	}
	if out[7] == "NULL" || unLit(gens[7].col, out[7], "postgres").(float64) != tot*2 {
		t.Fatalf("doubled %s for total %s", out[7], out[0])
	}
	c0 := unLit(gens[3].col, out[3], "postgres").(time.Time)
	u0 := unLit(gens[4].col, out[4], "postgres").(time.Time)
	if u0.Sub(c0) != 72*time.Hour {
		t.Fatalf("updated_at %s for created_at %s", out[4], out[3])
	}
	if out[5] != out[6] {
		t.Fatalf("copy %s of %s", out[5], out[6])
	}
	// MySQL literals with a backslash read back as written.
	if v := unLit(col("x", "varchar", 0), `'a\\b'`, "mysql"); v != `a\b` {
		t.Fatalf("mysql unquote %q", v)
	}

	for bad, want := range map[string]string{
		"nope * 2":     "no column nope",
		"total2 +":     "",
		"doubled2 + 1": "no column doubled2",
		"loop_a + 1":   "in a circle",
	} {
		g2 := append([]colGen{}, gens...)
		g2 = append(g2, colGen{col: col("loop_a", "integer", 0), gen: genExpr, opts: map[string]any{"expr": "loop_b + 1"}},
			colGen{col: col("loop_b", "integer", 0), gen: genExpr, opts: map[string]any{"expr": bad}})
		if _, err := planColExprs(g2); err == nil || (want != "" && !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v, want %q", bad, err, want)
		}
	}
	skipped := append([]colGen{}, gens...)
	skipped[1].gen = genSkip
	if _, err := planColExprs(skipped); err == nil || !strings.Contains(err.Error(), "not generated") {
		t.Errorf("skipped operand: %v", err)
	}
	// A division by zero is NULL and reported.
	z := []colGen{{col: col("a", "integer", 0), gen: genConstant, opts: map[string]any{"value": "0"}},
		{col: col("b", "numeric", 2), gen: genExpr, opts: map[string]any{"expr": "1 / a"}}}
	ze, _ := planColExprs(z)
	zo := []string{"0", "NULL"}
	if err := evalColExprs(gc, z, ze, zo); err == nil || zo[1] != "NULL" {
		t.Errorf("division by zero: %v %s", err, zo[1])
	}
	// Offered for numbers, times and text, not for a vector.
	if !hasStr(generatorChoices(col("total", "numeric", 2), dgTableMeta{}), genExpr) {
		t.Error("expr not offered for numeric")
	}
}
