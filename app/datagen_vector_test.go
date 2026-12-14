package main

import (
	"regexp"
	"testing"
)

// MySQL reports vector(N); N is the dimension.
func TestParseVectorDim(t *testing.T) {
	for in, want := range map[string]int{"vector(3)": 3, "VECTOR(1536)": 1536, "vector": 0, "varchar(3)": 0, "": 0} {
		if got := parseVectorDim(in); got != want {
			t.Errorf("%q: %d, want %d", in, got, want)
		}
	}
}

// A MySQL vector column's value goes through TO_VECTOR, with exactly its dimension; a
// PostgreSQL one keeps the ::vector cast.
func TestVectorValueByEngine(t *testing.T) {
	col := dgColumn{Name: "embedding", DataType: "vector(4)", UDT: "vector", VectorDim: 4}
	if k := colKind(col); k != kVector {
		t.Fatalf("kind %q", k)
	}
	g := colGen{col: col, gen: genVector}
	my := g.value(&genCtx{engine: "mysql", rng: newRand(1)})
	if !regexp.MustCompile(`^TO_VECTOR\('\[-?\d+\.\d+(,-?\d+\.\d+){3}\]'\)$`).MatchString(my) {
		t.Errorf("mysql: %s", my)
	}
	pg := g.value(&genCtx{engine: "postgres", rng: newRand(1)})
	if !regexp.MustCompile(`^'\[.*\]'::vector$`).MatchString(pg) {
		t.Errorf("postgres: %s", pg)
	}
	// Not a plain value: a bulk fill falls back to INSERTs rather than LOAD DATA.
	if _, ok := csvRows("mysql", [][]string{{"1", my}}); ok {
		t.Error("csvRows accepted a TO_VECTOR expression")
	}
}
