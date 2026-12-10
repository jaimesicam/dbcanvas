package main

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"go.mongodb.org/mongo-driver/bson"
)

// datagen_modes.go — the run modes of F8: a rate limit, a trickle that runs until stopped,
// a fill that stops at a table size, and emptying the table first.

// dgRate paces the workers to a number of rows per second, shared by all of them. A nil
// one does not wait.
type dgRate struct {
	mu      sync.Mutex
	perSec  float64
	start   time.Time
	granted int64
}

func newDGRate(perSec int64) *dgRate {
	if perSec <= 0 {
		return nil
	}
	return &dgRate{perSec: float64(perSec), start: time.Now()}
}

// wait blocks until n more rows are within the rate; false when the context ends first.
func (r *dgRate) wait(ctx context.Context, n int64) bool {
	if r == nil {
		return ctx.Err() == nil
	}
	r.mu.Lock()
	due := r.start.Add(time.Duration(float64(r.granted) / r.perSec * float64(time.Second)))
	r.granted += n
	r.mu.Unlock()
	d := time.Until(due)
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// truncateTable empties a table before a fill. A table other tables reference cannot be
// truncated on either engine; the server's error says which, and nothing is cascaded.
func (a *App) truncateTable(ctx context.Context, c dbConn, db string, meta dgTableMeta) error {
	if c.Engine == "mongodb" {
		client, closer, err := a.mongoClientFor(ctx, c)
		if err != nil {
			return err
		}
		defer closer()
		_, err = client.Database(db).Collection(meta.Table).DeleteMany(ctx, bson.D{})
		return err
	}
	ref := qIdent(c.Engine, meta.Schema) + "." + qIdent(c.Engine, meta.Table)
	return a.execSQL(ctx, c, db, "TRUNCATE TABLE "+ref)
}

// tableBytes is a table's size on disk with its indexes (on MongoDB, its documents' size). MySQL's figure is InnoDB's own
// page count, refreshed as it goes rather than per row, so a size fill lands near its
// target, not exactly on it.
func (a *App) tableBytes(ctx context.Context, c dbConn, db string, meta dgTableMeta) (int64, error) {
	switch c.Engine {
	case "mongodb":
		client, closer, err := a.mongoClientFor(ctx, c)
		if err != nil {
			return 0, err
		}
		defer closer()
		// The documents' size: storageSize and the index sizes move only at a checkpoint,
		// which is far too late to steer a fill by.
		var res struct {
			Size float64 `bson:"size"`
		}
		if err := client.Database(db).RunCommand(ctx, bson.D{{Key: "collStats", Value: meta.Table}}).Decode(&res); err != nil {
			return 0, err
		}
		return int64(res.Size), nil
	case "mysql":
		// InnoDB's size figures move only when its statistics are recalculated.
		ref := qIdent("mysql", meta.Schema) + "." + qIdent("mysql", meta.Table)
		if err := a.execSQL(ctx, c, db, "ANALYZE TABLE "+ref); err != nil {
			return 0, err
		}
		var v []int64
		q := fmt.Sprintf(`SET SESSION information_schema_stats_expiry=0;
SELECT JSON_ARRAY(COALESCE(SUM(data_length + index_length), 0)) FROM information_schema.tables WHERE table_schema = %s AND table_name = %s`,
			sqlLitFor("mysql", meta.Schema), sqlLitFor("mysql", meta.Table))
		if err := a.queryJSON(ctx, c, db, q, &v); err != nil || len(v) != 1 {
			return 0, fmt.Errorf("reading the table size: %v", err)
		}
		return v[0], nil
	default:
		var v []int64
		ref := qIdent(c.Engine, meta.Schema) + "." + qIdent(c.Engine, meta.Table)
		q := "SELECT json_build_array(pg_total_relation_size(" + sqlLitFor("postgres", ref) + "::regclass))"
		if err := a.queryJSON(ctx, c, db, q, &v); err != nil || len(v) != 1 {
			return 0, fmt.Errorf("reading the table size: %v", err)
		}
		return v[0], nil
	}
}

// sizeCalibRows is how many rows a "size" job inserts before measuring: about a twentieth
// of the target at a guessed 200 bytes a row, between 500 and 20,000.
func sizeCalibRows(target int64) int64 {
	n := target / 200 / 20
	if n < 500 {
		return 500
	}
	if n > 20000 {
		return 20000
	}
	return n
}

// watchSize steers a "size" job to its target. The workers stop at the calibration rows
// (dgJob.takeCapped); once those are in, it measures the growth, caps the job's rows where
// the target falls (dgJob.RowCap) and lets the workers on. It keeps measuring, lowering or
// raising the cap, and ends the job at the target. It returns when done is closed.
func (a *App) watchSize(ctx context.Context, c dbConn, db string, meta dgTableMeta, job *dgJob, start int64, done <-chan struct{}) {
	defer job.openGate()
	every := 400 * time.Millisecond
	if c.Engine == "mysql" {
		every = 2 * time.Second // each reading runs ANALYZE TABLE
	}
	calibrated := false
	fails := 0
	tk := time.NewTicker(100 * time.Millisecond)
	defer tk.Stop()
	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			return
		case <-tk.C:
		}
		ins := atomic.LoadInt64(&job.Inserted)
		if !calibrated && ins+atomic.LoadInt64(&job.Errors) < job.calib {
			continue
		}
		n, err := a.tableBytes(ctx, c, db, meta)
		if err != nil {
			if fails++; fails == 5 {
				job.fail(err.Error())
				return
			}
			continue
		}
		fails = 0
		atomic.StoreInt64(&job.Bytes, n)
		if n >= job.TargetBytes {
			job.finishEarly(fmt.Sprintf("reached %s", fmtBytes(n)))
			return
		}
		if grown := n - start; ins > 0 {
			rowCap := ins * 20 // nothing measurable yet: let it run, and look again
			if grown > 0 {
				rowCap = int64(float64(ins) * float64(job.TargetBytes-start) / float64(grown))
			}
			atomic.StoreInt64(&job.RowCap, max64(rowCap, ins+1))
		}
		if !calibrated {
			calibrated = true
			job.openGate()
			tk.Reset(every)
		}
	}
}

// endSize records where a "size" job ended once its workers are done.
func (a *App) endSize(c dbConn, db string, meta dgTableMeta, job *dgJob) {
	n, err := a.tableBytes(context.Background(), c, db, meta)
	if err != nil {
		return
	}
	atomic.StoreInt64(&job.Bytes, n)
	what := "on disk"
	if c.Engine == "mongodb" {
		what = "of documents"
	}
	job.note(fmt.Sprintf("%s %s, for a target of %s", fmtBytes(n), what, fmtBytes(job.TargetBytes)))
}

// fmtBytes is a size for a message: 5.1 GiB.
func fmtBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
