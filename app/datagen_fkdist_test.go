package main

import (
	"math/rand"
	"strings"
	"testing"
)

func TestFKDistribution(t *testing.T) {
	fk := func(opts map[string]any) colGen {
		return colGen{col: dgColumn{Name: "order_id", DataType: "integer", UDT: "int4"}, gen: genFK, opts: opts}
	}
	r := rand.New(rand.NewSource(1))
	count := func(d *fkDist, rows int64, n int) []int {
		c := make([]int, n)
		for i := int64(0); i < rows; i++ {
			c[d.pick(r, i, n)]++
		}
		return c
	}

	// exactly 3 per parent: 300 rows read 100 parents, each takes 3.
	g := fk(map[string]any{"dist": "exactly", "per": 3})
	if n := fkDistParents(g, 500, 300, 1_000_000); n != 100 {
		t.Fatalf("parents for exactly: %d", n)
	}
	d, err := newFKDist(g, 100, 300, 9)
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range count(d, 300, 100) {
		if c != 3 {
			t.Fatalf("parent %d has %d rows", i, c)
		}
	}
	if _, err := newFKDist(g, 90, 300, 9); err == nil || !strings.Contains(err.Error(), "at most 270 rows") {
		t.Fatalf("too few parents: %v", err)
	}

	// 0 to 4 per parent: no parent over its count, some with none, all rows placed.
	g = fk(map[string]any{"dist": "perParent", "perMin": 0, "perMax": 4})
	d, err = newFKDist(g, 1000, 1500, 5)
	if err != nil {
		t.Fatal(err)
	}
	c := count(d, 1500, 1000)
	zero, total := 0, 0
	for i, x := range c {
		if lim := d.prefix[i+1] - d.prefix[i]; int64(x) > lim {
			t.Fatalf("parent %d: %d rows, count %d", i, x, lim)
		}
		if x == 0 {
			zero++
		}
		total += x
	}
	if total != 1500 || zero == 0 || zero > 600 {
		t.Fatalf("total %d, parents with none %d", total, zero)
	}
	// Every slot taken once when the rows fill them all.
	d2, _ := newFKDist(g, 50, 1, 5)
	full := count(d2, d2.cap, 50)
	for i, x := range full {
		if int64(x) != d2.prefix[i+1]-d2.prefix[i] {
			t.Fatalf("full: parent %d has %d of %d", i, x, d2.prefix[i+1]-d2.prefix[i])
		}
	}
	if _, err := newFKDist(fk(map[string]any{"dist": "perParent", "perMin": 5, "perMax": 2}), 10, 10, 1); err == nil {
		t.Fatal("min above max accepted")
	}

	// zipf: the first parent takes far more than the median one.
	d, _ = newFKDist(fk(map[string]any{"dist": "zipf"}), 200, 20000, 1)
	z := count(d, 20000, 200)
	if z[0] < 10*z[100] {
		t.Fatalf("zipf head %d, middle %d", z[0], z[100])
	}

	// Even, and refusals.
	if d, err := newFKDist(fk(nil), 10, 10, 1); d != nil || err != nil {
		t.Fatalf("uniform: %v %v", d, err)
	}
	if _, err := fkDistKind(fk(map[string]any{"dist": "lumpy"})); err == nil {
		t.Fatal("unknown dist accepted")
	}

	// Through fkValue.
	gc := &genCtx{rng: r, engine: "postgres", fk: map[string][][]string{"o_fk": {{"1"}, {"2"}}},
		fkDist: map[string]*fkDist{"o_fk": {kind: "exactly", per: 2, cap: 4}}}
	col := dgColumn{Name: "order_id", FK: &dgFK{Constraint: "o_fk"}}
	var got []string
	for i := int64(0); i < 4; i++ {
		gc.beginRow(i)
		got = append(got, gc.fkValue(col))
	}
	if strings.Join(got, ",") != "1,1,2,2" {
		t.Fatalf("fkValue %v", got)
	}
}
