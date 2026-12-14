package main

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
)

func TestBenchVecDefaults(t *testing.T) {
	c := benchConfig{Workload: "vector"}
	benchVecDefaults(&c)
	if c.VectorDims != 128 || c.VectorMetric != "cosine" || c.VectorK != 10 || c.VectorEfSearch != 0 || c.VectorWritePct != 0 {
		t.Errorf("defaults: %+v", c)
	}
	c = benchConfig{VectorDims: 99999, VectorMetric: "dot", VectorK: 1000, VectorEfSearch: -3, VectorWritePct: 250}
	benchVecDefaults(&c)
	// DOT is not an index metric, so it falls back to cosine.
	if c.VectorDims != benchVecMaxDims || c.VectorMetric != "cosine" || c.VectorK != benchVecMaxK || c.VectorEfSearch != 0 || c.VectorWritePct != 100 {
		t.Errorf("clamped: %+v", c)
	}
}

// The search is the shape the index serves, and exact search names the index to skip it.
func TestBuildBenchVecSQL(t *testing.T) {
	s := buildBenchVecSQL(benchConfig{VectorMetric: "euclidean", VectorK: 5})
	if s.knn != "SELECT id FROM bench_vector ORDER BY DISTANCE(embedding, TO_VECTOR(?), 'EUCLIDEAN') LIMIT 5" {
		t.Errorf("knn: %s", s.knn)
	}
	if !strings.Contains(s.exact, "IGNORE INDEX ("+benchVecIndex+")") || !strings.HasPrefix(s.explain, "EXPLAIN FORMAT=TREE ") {
		t.Errorf("exact/explain: %s / %s", s.exact, s.explain)
	}
	if got := benchVecIndexDDL("cosine"); got != "CREATE VECTOR INDEX idx_bench_vec ON bench_vector (embedding) TYPE hnsw (metric = cosine)" {
		t.Errorf("index DDL: %s", got)
	}
}

// ef_search rides on the DSN as a session variable; 0 leaves the DSN alone.
func TestBenchVecDSN(t *testing.T) {
	dsn := qrMySQLDSN("u", "p", "h:3306", "db")
	if benchVecDSN(dsn, 0) != dsn {
		t.Error("ef 0 changed the DSN")
	}
	c, err := mysql.ParseDSN(benchVecDSN(dsn, 200))
	if err != nil || c.Params["innodb_hnsw_ef_search"] != "200" || !c.ParseTime || c.DBName != "db" {
		t.Errorf("ef 200: %v %+v", err, c)
	}
}

// The same seed draws the same clusters and points, with the asked-for dimension.
func TestBenchVecModel(t *testing.T) {
	a, b := newBenchVecModel(5, 16), newBenchVecModel(5, 16)
	pa, ca := a.point(rand.New(rand.NewSource(1)))
	pb, cb := b.point(rand.New(rand.NewSource(1)))
	if pa != pb || ca != cb {
		t.Errorf("not deterministic: %s/%d vs %s/%d", pa, ca, pb, cb)
	}
	if n := strings.Count(pa, ",") + 1; n != 16 || pa[0] != '[' || pa[len(pa)-1] != ']' {
		t.Errorf("point %s has %d elements", pa, n)
	}
}
