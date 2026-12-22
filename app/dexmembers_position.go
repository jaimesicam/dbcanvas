package main

// Database Explorer — Across members: reading every member at one position.
//
// A replication position names a set of transactions: a Galera sequence number, a GTID set, a place
// in the WAL. A read-only transaction whose position is the same before and after it takes its
// snapshot holds exactly those transactions, so when every member's snapshot has the same position,
// what they return is comparable however much is written meanwhile. Under steady writes that takes
// several tries, and may not come off; then each range is read on the writer first, and on the
// others once they have reached the position it was read at.

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	dexFixTries = 10
	dexFixWait  = 2 // seconds a member is given to reach a position
)

// dexPositionName is what a position is called, by engine.
func dexPositionName(engine string, multi bool, at string) string {
	switch {
	case engine == dexPostgres:
		return "WAL position " + at
	case multi:
		return "Galera sequence number " + at
	case strings.Contains(at, ",") || len(at) > 80:
		return "the same GTID set"
	}
	return "GTID set " + at
}

// dexReached waits until a member's data has come as far as at, for a few seconds.
func dexReached(ctx context.Context, ad dexAdapter, engine, db string, multi bool, at string) bool {
	poll := func(sql string) bool {
		for end := time.Now().Add(dexFixWait * time.Second); ctx.Err() == nil; dexSleep(ctx, 30*time.Millisecond) {
			_, rows, err := dexReadText(ctx, ad, db, sql)
			if err != nil || len(rows) != 1 {
				return false
			}
			if v := dexText(rows[0][len(rows[0])-1]); v == "1" || v == "true" || v == "t" {
				return true
			}
			if time.Now().After(end) {
				return false
			}
		}
		return false
	}
	switch {
	case engine == dexPostgres:
		return poll("SELECT (CASE WHEN pg_is_in_recovery() THEN pg_last_wal_replay_lsn() ELSE pg_current_wal_lsn() END >= " + dexQuoteLiteral(engine, at) + "::pg_lsn)::text")
	case multi:
		want, _ := strconv.ParseInt(at, 10, 64)
		for end := time.Now().Add(dexFixWait * time.Second); ctx.Err() == nil && time.Now().Before(end); dexSleep(ctx, 20*time.Millisecond) {
			p, err := dexReadPosition(ctx, ad, engine, db, multi)
			if err != nil {
				return false
			}
			if n, err := strconv.ParseInt(p.at, 10, 64); err == nil && n >= want {
				return true
			}
		}
		return false
	}
	// The functions answer at once when it is there: 0 is reached, 1 or -1 is not.
	fn := "WAIT_FOR_EXECUTED_GTID_SET("
	if !strings.Contains(at, ":") {
		fn = "MASTER_GTID_WAIT(" // MariaDB's position is domain-server-sequence
	}
	_, rows, err := dexReadText(ctx, ad, db, "SELECT "+fn+dexQuoteLiteral(engine, at)+", "+strconv.Itoa(dexFixWait)+")")
	return err == nil && len(rows) == 1 && dexText(rows[0][0]) == "0"
}

// dexSnap gives a session a snapshot, and says where it is and whether it is certain: a position that
// did not move while the snapshot was taken is the snapshot's own.
func (r *dexSumRun) snap(ctx context.Context, s *dexSession) (at dexPosition, sure bool) {
	c := s.sqlConn()
	_, _ = c.ExecContext(ctx, "ROLLBACK")
	before, err := dexReadPosition(ctx, s.ad, r.t.engine, r.db, r.multi())
	if err != nil || before.at == "" || !before.shared {
		return before, false
	}
	open := []string{"START TRANSACTION WITH CONSISTENT SNAPSHOT"}
	if r.t.engine == dexPostgres {
		// The first statement takes the snapshot, not BEGIN.
		open = []string{"BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY", "SELECT count(*) FROM pg_class WHERE false"}
	}
	for _, q := range open {
		if _, err := c.ExecContext(ctx, q); err != nil {
			return before, false
		}
	}
	after, err := dexReadPosition(ctx, s.ad, r.t.engine, r.db, r.multi())
	return after, err == nil && after == before
}

func (r *dexSumRun) multi() bool { return r.c.MultiWriter && !r.c.Mixed }

// others runs fn for every member still taking part but the lead.
func (r *dexSumRun) others(fn func(i int, s *dexSession)) {
	var wg sync.WaitGroup
	for i, s := range r.held {
		if s != nil && i != r.lead {
			wg.Add(1)
			go func() { defer wg.Done(); fn(i, s) }()
		}
	}
	wg.Wait()
}

// fix tries to give every member a snapshot at one position.
func (r *dexSumRun) fix(ctx context.Context) bool {
	r.fixed = ""
	for try := 0; try < dexFixTries && ctx.Err() == nil; try++ {
		if r.held[r.lead] == nil {
			break
		}
		at, sure := r.snap(ctx, r.held[r.lead])
		if at.at == "" || !at.shared {
			break // no position in common to go by
		}
		if !sure {
			dexSleep(ctx, time.Duration(5+try*10)*time.Millisecond)
			continue
		}
		same := make([]bool, len(r.held))
		reached := make([]bool, len(r.held))
		r.others(func(i int, s *dexSession) {
			_, _ = s.sqlConn().ExecContext(ctx, "ROLLBACK")
			if reached[i] = dexReached(ctx, s.ad, r.t.engine, r.db, r.multi(), at.at); reached[i] {
				p, sure := r.snap(ctx, s)
				same[i] = sure && p == at
			}
		})
		all, far := true, false
		for i, s := range r.held {
			if s != nil && i != r.lead {
				all, far = all && same[i], far || !reached[i]
			}
		}
		if all {
			r.fixed = at.at
			r.fixes++
			return true
		}
		if far && try > 1 {
			break // a member that is behind for good, or holds transactions of its own
		}
	}
	r.unfix(ctx)
	return false
}

// unfix ends the snapshots, so that every statement sees the data as it is then.
func (r *dexSumRun) unfix(ctx context.Context) {
	r.fixed = ""
	for _, s := range r.held {
		if s != nil {
			_, _ = s.sqlConn().ExecContext(ctx, "ROLLBACK")
		}
	}
}

// inTurn runs a statement on the lead, and then on each other member once it has come as far as the
// lead was. A member that does not get there is read as it is, and that is remembered.
func (r *dexSumRun) inTurn(ctx context.Context, sql string) (out [][][]*string, slowest time.Duration) {
	out = make([][][]*string, len(r.held))
	took := make([]time.Duration, len(r.held))
	one := func(i int, s *dexSession) {
		t0 := time.Now()
		_, rows, err := dexReadText(dexAskedOn(ctx, r.c.Members[i].ID), s.ad, r.db, sql)
		if took[i] = time.Since(t0); err != nil {
			r.c.Members[i].Error = dexAsDexError(r.t.engine, err)
			return
		}
		out[i] = rows
	}
	one(r.lead, r.held[r.lead])
	at, err := dexReadPosition(ctx, r.held[r.lead].ad, r.t.engine, r.db, r.multi())
	late := make([]bool, len(r.held))
	r.others(func(i int, s *dexSession) {
		late[i] = err != nil || at.at == "" || !at.shared || !dexReached(ctx, s.ad, r.t.engine, r.db, r.multi(), at.at)
		one(i, s)
	})
	for i, l := range late {
		if l {
			r.late[r.c.Members[i].Label] = true
		}
		if took[i] > slowest {
			slowest = took[i]
		}
	}
	r.drop()
	return out, slowest
}

// words says what the comparison rests on.
func (r *dexSumRun) words(quiet dexQuiet) string {
	if r.fixed != "" && !r.unfixed && r.fixes > 1 {
		return "Each range was read at one position on every member, the last at " + dexPositionName(r.t.engine, r.multi(), r.fixed) + ", whatever was written meanwhile."
	}
	if r.fixed != "" && !r.unfixed {
		return "Every member was read at one position, " + dexPositionName(r.t.engine, r.multi(), r.fixed) + ", whatever was written meanwhile."
	}
	if quiet.Known && quiet.Still {
		return quiet.words()
	}
	lead := r.c.Members[r.lead].Label
	if len(r.late) > 0 {
		var who []string
		for _, m := range r.c.Members {
			if r.late[m.Label] {
				who = append(who, m.Label)
			}
		}
		return "Read while writes continued. " + strings.Join(who, " and ") + fmt.Sprintf(" did not reach the position of %s within %d s, so a difference can be a matter of timing.", lead, dexFixWait)
	}
	if !quiet.Known {
		return quiet.words()
	}
	return "Read while writes continued: each range was read on " + lead + " first, and on the others once they had reached the position it was read at."
}
