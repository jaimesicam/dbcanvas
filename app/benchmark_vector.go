package main

// benchmark_vector.go — the Vector workload: k-nearest-neighbour search over an HNSW vector
// index, which Percona Server for MySQL has from 9.7.4-4 (a tech preview there). It loads a
// table of embeddings, builds the index once the rows are in, and drives searches with an
// optional share of inserts; after the measured window it reports the index's recall
// against exact search, which is the figure an approximate index trades for speed.
//
// The embeddings are clustered, as real ones are: points scattered around a few dozen
// centres, and queries drawn the same way. Uniform random vectors in many dimensions are
// all nearly the same distance apart, which makes every index look bad and measures
// nothing a real data set would show.

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"math/rand"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-sql-driver/mysql"
)

const (
	benchVecPerSF        = 10000 // vectors per scale unit
	benchVecBatch        = 200   // vectors per INSERT while loading
	benchVecClusters     = 48
	benchVecSpread       = 0.15 // a point's distance from its centre, per dimension
	benchVecRecallProbes = 20   // queries compared against exact search after the run
	benchVecIndex        = "idx_bench_vec"
	benchVecMinDims      = 2
	benchVecMaxDims      = 2048
	benchVecMaxK         = 100
)

// benchVecDefaults fills the Vector workload's settings the request left out, and keeps
// them in range.
func benchVecDefaults(cfg *benchConfig) {
	if cfg.VectorDims == 0 {
		cfg.VectorDims = 128
	}
	cfg.VectorDims = clampInt(cfg.VectorDims, benchVecMinDims, benchVecMaxDims)
	if cfg.VectorMetric != "euclidean" {
		cfg.VectorMetric = "cosine"
	}
	if cfg.VectorK == 0 {
		cfg.VectorK = 10
	}
	cfg.VectorK = clampInt(cfg.VectorK, 1, benchVecMaxK)
	cfg.VectorEfSearch = clampInt(cfg.VectorEfSearch, 0, 100000) // 0: the server's own
	cfg.VectorWritePct = clampInt(cfg.VectorWritePct, 0, 100)
}

// benchVecDistance is the DISTANCE() metric for the index's metric.
func benchVecDistance(metric string) string {
	if metric == "euclidean" {
		return "EUCLIDEAN"
	}
	return "COSINE"
}

// benchVecSQL is the Vector workload's statements. The search is the form the index
// serves: one ascending DISTANCE() on the indexed column, against a constant, with a LIMIT.
type benchVecSQL struct {
	knn, exact, insert, explain string
}

func buildBenchVecSQL(cfg benchConfig) benchVecSQL {
	order := "DISTANCE(embedding, TO_VECTOR(?), '" + benchVecDistance(cfg.VectorMetric) + "')"
	k := strconv.Itoa(cfg.VectorK)
	return benchVecSQL{
		knn:     "SELECT id FROM bench_vector ORDER BY " + order + " LIMIT " + k,
		exact:   "SELECT id FROM bench_vector IGNORE INDEX (" + benchVecIndex + ") ORDER BY " + order + " LIMIT " + k,
		insert:  "INSERT INTO bench_vector (id, cluster, embedding) VALUES (?, ?, TO_VECTOR(?))",
		explain: "EXPLAIN FORMAT=TREE SELECT id FROM bench_vector ORDER BY " + order + " LIMIT " + k,
	}
}

// benchVecDDL creates the table without its index, which is built once the rows are in:
// one build is far quicker than growing the graph a row at a time. The index needs a
// single-column BIGINT UNSIGNED primary key and a NOT NULL vector column.
func benchVecDDL(dims int) (create []string, drop []string) {
	return []string{
			fmt.Sprintf(`CREATE TABLE bench_vector (
			  id BIGINT UNSIGNED NOT NULL PRIMARY KEY, cluster SMALLINT NOT NULL,
			  embedding VECTOR(%d) NOT NULL) ENGINE=InnoDB`, dims),
			`CREATE TABLE bench_vector_meta (k VARCHAR(32) PRIMARY KEY, v VARCHAR(255)) ENGINE=InnoDB`,
		}, []string{
			"DROP TABLE IF EXISTS bench_vector",
			"DROP TABLE IF EXISTS bench_vector_meta",
		}
}

// benchVecIndexDDL builds the HNSW index with the server's default M and ef_construction.
func benchVecIndexDDL(metric string) string {
	return "CREATE VECTOR INDEX " + benchVecIndex + " ON bench_vector (embedding) TYPE hnsw (metric = " + metric + ")"
}

// benchVecModel draws the clustered embeddings: the centres from the run's seed, so a kept
// data set and the queries of a later run with the same seed come from the same clusters.
type benchVecModel struct {
	dims    int
	centres [][]float64
}

func newBenchVecModel(seed int64, dims int) *benchVecModel {
	r := rand.New(rand.NewSource(seed ^ 0x5eed))
	m := &benchVecModel{dims: dims, centres: make([][]float64, benchVecClusters)}
	for c := range m.centres {
		v := make([]float64, dims)
		for i := range v {
			v[i] = r.Float64()*2 - 1
		}
		m.centres[c] = v
	}
	return m
}

// point is a vector near a random centre, as TO_VECTOR's text, with the centre's number.
func (m *benchVecModel) point(r *rand.Rand) (string, int) {
	c := r.Intn(len(m.centres))
	var b strings.Builder
	b.Grow(m.dims * 10)
	b.WriteByte('[')
	for i, x := range m.centres[c] {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(x+r.NormFloat64()*benchVecSpread, 'f', 5, 32))
	}
	b.WriteByte(']')
	return b.String(), c
}

// benchVecCheckServer refuses a server without vector indexes, by asking for the setting
// that comes with them: innodb_hnsw_ef_search exists only where InnoDB has HNSW.
func benchVecCheckServer(ctx context.Context, db *sql.DB) error {
	var version, comment string
	db.QueryRowContext(ctx, "SELECT VERSION(), @@version_comment").Scan(&version, &comment)
	var ef sql.NullInt64
	if err := db.QueryRowContext(ctx, "SELECT @@innodb_hnsw_ef_search").Scan(&ef); err != nil {
		what := strings.TrimSpace(version + " " + comment)
		if what == "" {
			what = "this server"
		}
		return fmt.Errorf("the Vector workload needs Percona Server for MySQL 9.7.4-4 or newer, whose InnoDB has HNSW vector indexes; %s has none", what)
	}
	return nil
}

// benchVecDSN sets the run's ef_search on every connection of the pool: the driver sends a
// parameter it does not know as a session variable when it connects.
func benchVecDSN(dsn string, efSearch int) string {
	if efSearch <= 0 {
		return dsn
	}
	c, err := mysql.ParseDSN(dsn)
	if err != nil {
		return dsn
	}
	if c.Params == nil {
		c.Params = map[string]string{}
	}
	c.Params["innodb_hnsw_ef_search"] = strconv.Itoa(efSearch)
	return c.FormatDSN()
}

// prepareVector loads the data set (or reuses a kept one of the same shape), builds the
// index, and checks the search the run drives is served by it.
func (run *benchRun) prepareVector(ctx context.Context, db *sql.DB) error {
	run.setPhase("preparing", "checking the server for vector indexes")
	if err := benchVecCheckServer(ctx, db); err != nil {
		return err
	}
	if run.cfg.KeepData && run.vecDatasetMatches(ctx, db) {
		run.setPhase("preparing", "reusing existing dataset")
	} else {
		run.setPhase("preparing", "creating schema")
		create, drop := benchVecDDL(run.cfg.VectorDims)
		for _, s := range append(drop, create...) {
			if _, err := db.ExecContext(ctx, s); err != nil {
				return err
			}
		}
		run.setPhase("loading", "loading vectors")
		if err := run.loadVectors(ctx, db); err != nil {
			return err
		}
		run.setPhase("loading", "building the HNSW index")
		if _, err := db.ExecContext(ctx, benchVecIndexDDL(run.cfg.VectorMetric)); err != nil {
			return fmt.Errorf("build the vector index: %v", err)
		}
		// The index is chosen only for a LIMIT below the table's row estimate.
		if _, err := db.ExecContext(ctx, "ANALYZE TABLE bench_vector"); err != nil {
			return err
		}
		db.ExecContext(ctx, "INSERT INTO bench_vector_meta (k,v) VALUES ('shape',?)", run.vecShape())
	}
	var maxID sql.NullInt64
	if err := db.QueryRowContext(ctx, "SELECT COALESCE(MAX(id),0) FROM bench_vector").Scan(&maxID); err != nil {
		return err
	}
	atomic.StoreInt64(&run.nextVecID, maxID.Int64)

	// The plan is checked once, so a run that would measure a table scan says so.
	q, _ := run.vecModel.point(rand.New(rand.NewSource(run.cfg.Seed)))
	var plan string
	used := false
	if err := db.QueryRowContext(ctx, run.vecSQL.explain, q).Scan(&plan); err == nil {
		used = strings.Contains(plan, "Vector index search")
	}
	run.mu.Lock()
	run.vecIndexUsed = used
	run.mu.Unlock()
	return nil
}

// vecShape is what a kept data set must match to be reused.
func (run *benchRun) vecShape() string {
	return fmt.Sprintf("scale=%d seed=%d dims=%d metric=%s", run.cfg.Scale, run.cfg.Seed, run.cfg.VectorDims, run.cfg.VectorMetric)
}

func (run *benchRun) vecDatasetMatches(ctx context.Context, db *sql.DB) bool {
	var shape string
	if db.QueryRowContext(ctx, "SELECT v FROM bench_vector_meta WHERE k='shape'").Scan(&shape) != nil {
		return false
	}
	return shape == run.vecShape()
}

// loadVectors inserts scale × benchVecPerSF clustered vectors, deterministically from the seed.
func (run *benchRun) loadVectors(ctx context.Context, db *sql.DB) error {
	r := rand.New(rand.NewSource(run.cfg.Seed))
	var buf []string
	flush := func() error {
		if len(buf) == 0 {
			return nil
		}
		if err := run.insertBatch(ctx, db, "bench_vector", "id,cluster,embedding", buf); err != nil {
			return err
		}
		atomic.AddInt64(&run.rowsLoaded, int64(len(buf)))
		buf = buf[:0]
		return ctx.Err()
	}
	for id := int64(1); id <= run.nVec; id++ {
		v, c := run.vecModel.point(r)
		buf = append(buf, fmt.Sprintf("(%d,%d,TO_VECTOR('%s'))", id, c, v))
		if len(buf) >= benchVecBatch {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	return flush()
}

// unitVector is one operation: an insert for the write share, a k-NN search otherwise.
func (run *benchRun) unitVector(ctx context.Context, db *sql.DB, rng *rand.Rand, record bool) error {
	v, c := run.vecModel.point(rng)
	if run.cfg.VectorWritePct > 0 && rng.Intn(100) < run.cfg.VectorWritePct {
		id := atomic.AddInt64(&run.nextVecID, 1)
		return run.te(ctx, db, "vector_insert", record, run.vecSQL.insert, id, c, v)
	}
	return run.tq(ctx, db, "vector_knn", record, run.vecSQL.knn, v)
}

// measureRecall compares the index's answers with exact search on the same queries:
// recall@k is the share of the true k nearest the index returned.
func (run *benchRun) measureRecall(ctx context.Context, db *sql.DB) {
	run.setPhase("running", "measuring recall against exact search")
	r := rand.New(rand.NewSource(run.cfg.Seed + 7919))
	ids := func(q, v string) (map[int64]bool, error) {
		rows, err := db.QueryContext(ctx, q, v)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := map[int64]bool{}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return nil, err
			}
			out[id] = true
		}
		return out, rows.Err()
	}
	var sum float64
	n := 0
	deadline := time.Now().Add(2 * time.Minute)
	for i := 0; i < benchVecRecallProbes && ctx.Err() == nil && time.Now().Before(deadline); i++ {
		v, _ := run.vecModel.point(r)
		exact, err := ids(run.vecSQL.exact, v)
		if err != nil || len(exact) == 0 {
			continue
		}
		approx, err := ids(run.vecSQL.knn, v)
		if err != nil {
			continue
		}
		hit := 0
		for id := range approx {
			if exact[id] {
				hit++
			}
		}
		sum += float64(hit) / float64(len(exact))
		n++
	}
	run.mu.Lock()
	if n > 0 {
		run.vecRecall = math.Round(sum/float64(n)*1000) / 1000
		run.vecRecallProbes = n
	}
	run.message = ""
	run.mu.Unlock()
}

// benchVectorDTO is the Vector workload's settings and findings, kept with the run.
type benchVectorDTO struct {
	Dims          int     `json:"dims"`
	Metric        string  `json:"metric"`
	K             int     `json:"k"`
	EfSearch      int     `json:"efSearch,omitempty"`
	WritePct      int     `json:"writePct"`
	IndexUsed     bool    `json:"indexUsed"`
	Recall        float64 `json:"recall,omitempty"`
	RecallQueries int     `json:"recallQueries,omitempty"`
}
