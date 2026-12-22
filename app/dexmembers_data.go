package main

// Database Explorer — Across members: is one table's data the same.
//
// The primary key is walked in ranges on the writer, and each range is counted and checksummed on
// every member at the same time. Nothing is written, unlike pt-table-checksum: the members are read
// at one position where that can be had (dexmembers_position.go), and a range that differs is read
// again before it is called a difference. Its rows are then compared one by one.

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---------------------------------------------------------------- positions

// dexPosition is how far a member's data has come. Shared: the value means the same on every
// member, so two members with the same value hold the same transactions.
type dexPosition struct {
	at     string
	shared bool
}

func (a *App) dexPositions(ctx context.Context, c dexCluster, want bool) []dexPosition {
	if !want {
		return nil
	}
	out := make([]dexPosition, len(c.Members))
	for i, f := range dexFan(ctx, a, c.Members, dexFanReadTime, func(ctx context.Context, _ int, t dexTarget, ad dexAdapter) (dexPosition, error) {
		return dexReadPosition(ctx, ad, t.Conn.Engine, "", c.MultiWriter && !c.Mixed)
	}) {
		if f.Err == nil {
			out[i] = f.Val
		}
	}
	return out
}

func dexReadPosition(ctx context.Context, ad dexAdapter, engine, db string, multi bool) (dexPosition, error) {
	switch engine {
	case dexMySQL:
		if st, err := dexPairs(ctx, ad, "SHOW GLOBAL STATUS LIKE 'wsrep_last_committed'"); err == nil && multi && st["wsrep_last_committed"] != "" {
			return dexPosition{st["wsrep_last_committed"], true}, nil
		}
		v, err := dexPairs(ctx, ad, "SHOW GLOBAL VARIABLES WHERE Variable_name IN ('gtid_executed', 'gtid_current_pos')")
		if err != nil {
			return dexPosition{}, err
		}
		if g := dexFirst(v, "gtid_executed", "gtid_current_pos"); g != "" {
			return dexPosition{strings.ReplaceAll(g, "\n", ""), true}, nil
		}
		// Without GTIDs a server only has its own binary log to go by.
		for _, q := range []string{"SHOW BINARY LOG STATUS", "SHOW MASTER STATUS"} {
			if _, rows, err := dexReadText(ctx, ad, "", q); err == nil && len(rows) == 1 && len(rows[0]) > 1 {
				return dexPosition{dexText(rows[0][0]) + ":" + dexText(rows[0][1]), false}, nil
			}
		}
	case dexPostgres:
		_, rows, err := dexReadText(ctx, ad, db, "SELECT CASE WHEN pg_is_in_recovery() THEN pg_last_wal_replay_lsn() ELSE pg_current_wal_lsn() END::text")
		if err == nil && len(rows) == 1 {
			return dexPosition{dexText(rows[0][0]), !multi}, nil
		}
		return dexPosition{}, err
	case dexMongoDB:
		if m, ok := ad.(*dexMongoAdapter); ok {
			_, last, err := dexMongoAt(ctx, m)
			if err != nil || last.IsZero() {
				return dexPosition{}, err
			}
			return dexPosition{fmt.Sprint(last.T, ":", last.I), true}, nil
		}
	}
	return dexPosition{}, nil
}

// dexQuiet is what the positions around a read say about it.
type dexQuiet struct{ Known, Still, Compared, Level bool }

func dexSamePosition(before, after []dexPosition) dexQuiet {
	q := dexQuiet{Known: len(before) > 0 && len(before) == len(after), Still: true, Compared: true, Level: true}
	for i := range after {
		if !q.Known || before[i].at == "" || after[i].at == "" {
			return dexQuiet{}
		}
		q.Still = q.Still && before[i].at == after[i].at
		q.Compared = q.Compared && after[i].shared
		q.Level = q.Level && after[i].at == after[0].at
	}
	q.Level = q.Level && q.Compared
	return q
}

func (q dexQuiet) words() string {
	switch {
	case !q.Known:
		return "Whether writes continued while this was read is not known, so a difference can be a matter of timing."
	case !q.Still:
		return "Writes continued while this was read, so a difference can be a matter of timing."
	case q.Level:
		return "Nothing was written while this was read, and every member was at the same position."
	case q.Compared:
		return "Nothing was written while this was read, but the members were at different positions: one may be behind, or hold transactions of its own."
	}
	return "Nothing was written while this was read. Whether a replica was still behind cannot be told here, because these members have no position in common."
}

// ---------------------------------------------------------------- the statements

// dexSumTable is what is needed to write the checksum statements for one table.
type dexSumTable struct {
	engine string
	name   string // quoted, qualified
	cols   []dexColumnInfo
	key    []dexColumnInfo
}

func dexNewSumTable(engine string, ref dexObjectRef, d dexObjectDetail) (dexSumTable, error) {
	t := dexSumTable{engine: engine, cols: d.Columns}
	switch engine {
	case dexMySQL:
		t.name = dexQuoteIdent(engine, ref.Database) + "." + dexQuoteIdent(engine, ref.Name)
	case dexPostgres:
		t.name = dexQuoteIdent(engine, ref.Schema) + "." + dexQuoteIdent(engine, ref.Name)
	default:
		return t, fmt.Errorf("rows are compared by primary key, which this engine does not have")
	}
	if len(d.Columns) == 0 {
		return t, fmt.Errorf("the table %s was not found", ref.Name)
	}
	for _, k := range d.PrimaryKey {
		for _, c := range d.Columns {
			if c.Name == k {
				t.key = append(t.key, c)
			}
		}
	}
	if len(t.key) == 0 {
		return t, fmt.Errorf("this table has no primary key, so its rows cannot be matched between members. Row counts still can be compared")
	}
	return t, nil
}

func dexTypeHas(typ string, words ...string) bool {
	typ = strings.ToLower(typ)
	for _, w := range words {
		if strings.HasPrefix(typ, w) {
			return true
		}
	}
	return false
}

func (t dexSumTable) q(c dexColumnInfo) string { return dexQuoteIdent(t.engine, c.Name) }

// keyText reads a key column as text that keyLit turns back into a literal of the same value.
func (t dexSumTable) keyText(c dexColumnInfo) string {
	switch {
	case t.engine == dexPostgres:
		return t.q(c) + "::text"
	case dexTypeHas(c.Type, "binary", "varbinary", "tinyblob", "blob", "mediumblob", "longblob"):
		return "HEX(" + t.q(c) + ")"
	case dexTypeHas(c.Type, "enum", "set", "bit"):
		return "CAST(" + t.q(c) + " + 0 AS CHAR)"
	}
	return "CAST(" + t.q(c) + " AS CHAR)"
}

func (t dexSumTable) keyLit(c dexColumnInfo, v string) string {
	switch {
	case t.engine == dexPostgres:
		return dexQuoteLiteral(t.engine, v) + "::" + c.Type
	case dexTypeHas(c.Type, "binary", "varbinary", "tinyblob", "blob", "mediumblob", "longblob"):
		return "X" + dexQuoteLiteral(t.engine, v)
	case dexTypeHas(c.Type, "enum", "set", "bit", "tinyint", "smallint", "mediumint", "int", "bigint", "decimal", "float", "double"):
		if _, err := strconv.ParseFloat(v, 64); err == nil {
			return v
		}
	}
	return dexQuoteLiteral(t.engine, v)
}

// bound is "the key is after v", or "up to v".
func (t dexSumTable) bound(v []string, after bool) string {
	if t.engine == dexPostgres {
		var ks, vs []string
		for i, k := range t.key {
			ks, vs = append(ks, t.q(k)), append(vs, t.keyLit(k, v[i]))
		}
		op := " <= "
		if after {
			op = " > "
		}
		return "(" + strings.Join(ks, ", ") + ")" + op + "(" + strings.Join(vs, ", ") + ")"
	}
	// MySQL does not use an index for a row comparison, and does for this.
	var ors []string
	eq := ""
	for i, k := range t.key {
		op := " < "
		if after {
			op = " > "
		} else if i == len(t.key)-1 {
			op = " <= "
		}
		lit := t.keyLit(k, v[i])
		ors = append(ors, "("+eq+t.q(k)+op+lit+")")
		eq += t.q(k) + " = " + lit + " AND "
	}
	return "(" + strings.Join(ors, " OR ") + ")"
}

func (t dexSumTable) keyWhere(v []string) string {
	var out []string
	for i, k := range t.key {
		out = append(out, t.q(k)+" = "+t.keyLit(k, v[i]))
	}
	return strings.Join(out, " AND ")
}

// where is the range after lo and up to hi; nil is open.
func (t dexSumTable) where(lo, hi []string) string {
	var ws []string
	if lo != nil {
		ws = append(ws, t.bound(lo, true))
	}
	if hi != nil {
		ws = append(ws, t.bound(hi, false))
	}
	if ws == nil {
		return ""
	}
	return " WHERE " + strings.Join(ws, " AND ")
}

func (t dexSumTable) keys() (texts, order string) {
	var a, b []string
	for _, k := range t.key {
		a, b = append(a, t.keyText(k)), append(b, t.q(k))
	}
	return strings.Join(a, ", "), strings.Join(b, ", ")
}

// colText is a column's value in a form that does not depend on the session's settings.
func (t dexSumTable) colText(c dexColumnInfo) string {
	if t.engine == dexPostgres {
		return t.q(c) + "::text"
	}
	switch {
	case dexTypeHas(c.Type, "json"):
		return "HEX(CAST(" + t.q(c) + " AS CHAR))"
	case dexTypeHas(c.Type, "bit"):
		return t.q(c) + " + 0"
	case dexTypeHas(c.Type, "tinyint", "smallint", "mediumint", "int", "bigint", "decimal", "float", "double", "date", "time", "year"):
		return t.q(c)
	}
	return "HEX(" + t.q(c) + ")"
}

// hash is one row's checksum.
func (t dexSumTable) hash() string {
	var vals, nulls []string
	for _, c := range t.cols {
		vals = append(vals, t.colText(c))
		nulls = append(nulls, "ISNULL("+t.q(c)+")")
	}
	if t.engine == dexPostgres {
		return "md5(ROW(" + strings.Join(vals, ", ") + ")::text)"
	}
	// Not MD5(): MySQL 9.6 and later do not have it.
	return "LEFT(SHA2(CONCAT_WS('#', " + strings.Join(vals, ", ") + ", CONCAT(" + strings.Join(nulls, ", ") + ")), 256), 32)"
}

func (t dexSumTable) sumSQL(lo, hi []string) string {
	from := " FROM (SELECT " + t.hash() + " AS h FROM " + t.name + t.where(lo, hi) + ") t"
	if t.engine == dexPostgres {
		return "SELECT count(*)::text, coalesce(sum(('x' || substr(h, 1, 15))::bit(60)::bigint), 0)::text || '-' || coalesce(sum(('x' || substr(h, 16, 15))::bit(60)::bigint), 0)::text" + from
	}
	half := func(f string) string { return "BIT_XOR(CAST(CONV(" + f + "(h, 16), 16, 10) AS UNSIGNED))" }
	return "SELECT COUNT(*), CONCAT(" + half("LEFT") + ", '-', " + half("RIGHT") + ")" + from
}

func (t dexSumTable) edgeSQL(lo []string, n int) string {
	texts, order := t.keys()
	return fmt.Sprintf("SELECT %s FROM %s%s ORDER BY %s LIMIT 1 OFFSET %d", texts, t.name, t.where(lo, nil), order, n-1)
}

func (t dexSumTable) rowsSQL(lo, hi []string) string {
	texts, order := t.keys()
	return fmt.Sprintf("SELECT %s, %s FROM %s%s ORDER BY %s", texts, t.hash(), t.name, t.where(lo, hi), order)
}

func (t dexSumTable) rowSQL(key []string) string {
	var out []string
	for _, c := range t.cols {
		x := t.q(c) + "::text"
		if t.engine == dexMySQL {
			if x = "CAST(" + t.q(c) + " AS CHAR)"; strings.HasPrefix(t.colText(c), "HEX") && dexTypeHas(c.Type, "binary", "varbinary", "tinyblob", "blob", "mediumblob", "longblob", "point", "geom", "vector") {
				x = "HEX(" + t.q(c) + ")"
			}
		}
		out = append(out, x)
	}
	return "SELECT " + strings.Join(out, ", ") + " FROM " + t.name + " WHERE " + t.keyWhere(key)
}

// ---------------------------------------------------------------- the walk

const (
	dexSumSecs     = 60
	dexSumMaxSecs  = 270
	dexSumChunk    = 1000
	dexSumMaxChunk = 5000
	dexSumTarget   = 250 * time.Millisecond // how long a range should take on the slowest member
	dexSumRanges   = 20                     // stop after this many ranges that differ
	dexSumRowsMax  = 100
	dexSumOpenRows = 20 // rows opened to their columns
)

type dexSumResult struct {
	Cluster dexCluster `json:"cluster"`
	Key     []string   `json:"key"`
	Ranges  int        `json:"ranges"`
	Read    int64      `json:"read"` // rows read on the member that names the ranges
	Differ  int        `json:"differ"`
	// Settled is how many ranges differed at first and agreed when they were read again.
	Settled int      `json:"settled"`
	Rows    []dexRow `json:"rows"`
	More    bool     `json:"more,omitempty"`    // more rows differ than are listed
	Stopped string   `json:"stopped,omitempty"` // why it did not reach the end of the table
	UpTo    string   `json:"upTo,omitempty"`
	Whole   bool     `json:"whole,omitempty"` // compared by the server's hash of the whole collection
	Note    string   `json:"note"`
	Ms      float64  `json:"ms"`
}

// dexSumRun holds a connection to every member for the length of a comparison.
type dexSumRun struct {
	t    dexSumTable
	db   string
	c    *dexCluster
	held []*dexSession
	lead int // the member that names the ranges
	// fixed is the position every member's snapshot is at, "" when there is none.
	fixed   string
	fixes   int             // how many times a position was found
	unfixed bool            // part of the comparison was read without one
	lost    bool            // a snapshot was taken away by the server
	late    map[string]bool // members that did not reach the lead's position in time
}

// dexLostSnap are the errors that end a snapshot, not the comparison: replay on a standby removed the
// rows it needs (PostgreSQL 40001), or the table was altered since (MySQL 1412).
var dexLostSnap = map[string]bool{"40001": true, "1412": true}

// each runs one statement on every member still taking part. A member that fails leaves.
func (r *dexSumRun) each(ctx context.Context, sql string) (out [][][]*string, slowest time.Duration) {
	out = make([][][]*string, len(r.held))
	took, lost := make([]time.Duration, len(r.held)), make([]bool, len(r.held))
	var wg sync.WaitGroup
	for i, s := range r.held {
		if s == nil {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			t0 := time.Now()
			_, rows, err := dexReadText(dexAskedOn(ctx, r.c.Members[i].ID), s.ad, r.db, sql)
			if took[i] = time.Since(t0); err != nil {
				e := dexAsDexError(r.t.engine, err)
				if lost[i] = r.fixed != "" && dexLostSnap[e.Code]; !lost[i] {
					r.c.Members[i].Error = e
				}
				return
			}
			out[i] = rows
		}()
	}
	wg.Wait()
	r.lost = slices.Contains(lost, true)
	r.drop()
	return out, slices.Max(took)
}

// drop lets go of the members that failed.
func (r *dexSumRun) drop() {
	for i, s := range r.held {
		if s != nil && r.c.Members[i].Error != nil {
			s.end("the comparison ended")
			r.held[i] = nil
		}
	}
}

// read runs one statement on every member: in their snapshots, or one after the other.
func (r *dexSumRun) read(ctx context.Context, sql string) ([][][]*string, time.Duration) {
	if r.fixed != "" {
		if out, slow := r.each(ctx, sql); !r.lost {
			return out, slow
		}
		r.unfix(ctx)
	}
	r.unfixed = true
	if r.held[r.lead] == nil {
		return r.each(ctx, sql)
	}
	return r.inTurn(ctx, sql)
}

func (r *dexSumRun) taking() (ok []bool, n int) {
	ok = make([]bool, len(r.held))
	for i, s := range r.held {
		if ok[i] = s != nil; ok[i] {
			n++
		}
	}
	return ok, n
}

func (r *dexSumRun) positions(ctx context.Context) []dexPosition {
	var out []dexPosition
	for _, s := range r.held {
		if s != nil {
			p, _ := dexReadPosition(ctx, s.ad, r.t.engine, r.db, r.multi())
			out = append(out, p)
		}
	}
	return out
}

// agree reads one range everywhere and says whether every member has the same rows in it.
func (r *dexSumRun) agree(ctx context.Context, lo, hi []string) (same bool, count int64, slow time.Duration) {
	res, slow := r.read(ctx, r.t.sumSQL(lo, hi))
	cells := make([]*string, len(res))
	for i, rows := range res {
		if len(rows) == 1 {
			v := dexText(rows[0][0]) + " " + dexText(rows[0][1])
			cells[i] = &v
			n, _ := strconv.ParseInt(dexText(rows[0][0]), 10, 64)
			if n > count {
				count = n
			}
		}
	}
	ok, _ := r.taking()
	return !dexCellsDiffer(cells, ok), count, slow
}

func dexSleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func (a *App) dexCompareData(ctx context.Context, c dexCluster, ref dexObjectRef, secs int) (dexSumResult, error) {
	t0 := time.Now()
	c.dataMembers()
	out := dexSumResult{Cluster: c, Rows: []dexRow{}}
	if c.Sharded {
		return out, fmt.Errorf("each shard holds different rows, so there is nothing to compare between them. Tick the members of one shard to compare those")
	}
	if len(c.Members) < 2 {
		return out, fmt.Errorf("pick two members or more")
	}
	if c.Engine == dexMongoDB {
		return a.dexCompareDocs(ctx, c, ref, secs)
	}
	// Who writes: the ranges are named there, and rows a replica lacks are then in them.
	type first struct {
		writer bool
		det    dexObjectDetail
	}
	fan := dexFan(ctx, a, c.Members, dexFanReadTime, func(ctx context.Context, _ int, t dexTarget, ad dexAdapter) (first, error) {
		st, err := dexReadState(ctx, ad, t.Conn.Engine)
		if err != nil {
			return first{}, err
		}
		d, err := ad.DescribeObject(ctx, ref.Database, ref)
		if err == nil && len(d.Columns) == 0 {
			err = fmt.Errorf("the table %s is not on this member", ref.Name)
		}
		return first{st.Writer, d}, err
	})
	lead := -1
	for i, f := range fan {
		if c.Members[i].Error = f.Err; f.Err == nil && (lead < 0 || f.Val.writer && !fan[lead].Val.writer) {
			lead = i
		}
	}
	if lead < 0 {
		return out, fan[0].Err
	}
	tab, err := dexNewSumTable(c.Engine, ref, fan[lead].Val.det)
	if err != nil {
		return out, err
	}
	for _, k := range tab.key {
		out.Key = append(out.Key, k.Name)
	}
	run, done := a.dexSumHold(ctx, &c, ref.Database, lead)
	run.t = tab
	defer done()

	deadline := time.Now().Add(time.Duration(secs) * time.Second)
	size, opened := dexSumChunk, 0
	var lo []string
	start := run.positions(ctx)
	if _, n := run.taking(); n >= 2 && run.held[lead] != nil {
		run.fix(ctx)
	}
	for {
		ok, n := run.taking()
		switch {
		case n < 2:
			out.Stopped = "Fewer than two members could be read."
		case !ok[lead]:
			out.Stopped = c.Members[lead].Label + ", which names the ranges, could no longer be read."
		case ctx.Err() != nil:
			out.Stopped = "It was cancelled."
		case time.Now().After(deadline):
			out.Stopped = fmt.Sprintf("The time limit of %d s was reached.", secs)
		case out.Differ >= dexSumRanges:
			out.Stopped = fmt.Sprintf("%d ranges differ, which is enough to look at.", out.Differ)
		}
		if out.Stopped != "" {
			break
		}
		_, edge, err := dexReadText(ctx, run.held[lead].ad, ref.Database, tab.edgeSQL(lo, size))
		if err != nil {
			return out, err
		}
		var hi []string
		if len(edge) == 1 {
			for _, v := range edge[0] {
				hi = append(hi, dexText(v))
			}
		}
		same, count, slow := run.agree(ctx, lo, hi)
		out.Ranges++
		out.Read += count
		if !same {
			// Read again before it is called a difference: in new snapshots when there were some.
			for _, wait := range []time.Duration{300 * time.Millisecond, 1500 * time.Millisecond} {
				if run.fixed != "" {
					run.fix(ctx)
				}
				dexSleep(ctx, wait)
				if same, _, _ = run.agree(ctx, lo, hi); same {
					out.Settled++
					break
				}
			}
		}
		if _, n := run.taking(); !same && n >= 2 && ctx.Err() == nil {
			out.Differ++
			run.rows(ctx, lo, hi, &out, &opened)
		}
		if hi == nil {
			break
		}
		lo = hi
		out.UpTo = strings.Join(hi, ", ")
		if slow < dexSumTarget/2 {
			size = min(size*2, dexSumMaxChunk)
		} else if slow > dexSumTarget {
			size = max(size/2, 100)
		}
		// A pause after each range leaves the members time for their own work.
		dexSleep(ctx, slow/2)
	}
	if out.Stopped == "" {
		out.UpTo = ""
	}
	run.unfixed = run.unfixed || run.fixed == ""
	out.Note = run.words(dexSamePosition(start, run.positions(ctx)))
	out.Cluster = c
	out.Ms = float64(time.Since(t0).Milliseconds())
	return out, nil
}

// dexSumHold opens a connection to every member for a comparison. done lets go of them.
func (a *App) dexSumHold(ctx context.Context, c *dexCluster, database string, lead int) (run *dexSumRun, done func()) {
	run = &dexSumRun{t: dexSumTable{engine: c.Engine}, db: database, c: c, lead: lead, held: make([]*dexSession, len(c.Members)), late: map[string]bool{}}
	var wg sync.WaitGroup
	for i := range c.Members {
		if c.Members[i].Error != nil {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := a.dexHoldForSum(ctx, c.Members[i].ID, database)
			if err != nil {
				c.Members[i].Error = dexAsDexError(c.Engine, err)
				return
			}
			run.held[i] = s
		}()
	}
	wg.Wait()
	return run, func() {
		for _, s := range run.held {
			if s != nil {
				s.end("the comparison ended")
			}
		}
	}
}

// dexHoldForSum opens a member read-only, with the settings that decide how a value is written.
func (a *App) dexHoldForSum(ctx context.Context, id, database string) (*dexSession, error) {
	t, err := a.dexResolve(ctx, id)
	if err != nil {
		return nil, err
	}
	ad, err := a.dexOpen(ctx, t)
	if err != nil {
		return nil, err
	}
	s, err := dexHeld(ctx, t, ad, database, true)
	if err != nil {
		ad.Close()
		return nil, err
	}
	sets := []string{"SET time_zone = '+00:00'", "SET sql_mode = ''", "SET SESSION TRANSACTION ISOLATION LEVEL REPEATABLE READ"}
	if s.Engine == dexPostgres {
		sets = []string{"SET timezone = 'UTC'", "SET datestyle = 'ISO, YMD'", "SET intervalstyle = 'postgres'", "SET extra_float_digits = 3", "SET bytea_output = 'hex'"}
	}
	for _, q := range sets {
		if _, err := s.sqlConn().ExecContext(ctx, q); err != nil {
			s.end("it could not be set up")
			return nil, err
		}
	}
	return s, nil
}

// rows opens a range that differs to the rows that do.
func (r *dexSumRun) rows(ctx context.Context, lo, hi []string, out *dexSumResult, opened *int) {
	res, _ := r.read(ctx, r.t.rowsSQL(lo, hi))
	ok, _ := r.taking()
	var facts = make([][]dexFact, len(res))
	keys := map[string][]string{}
	for i, rows := range res {
		for _, row := range rows {
			var k, named []string
			for j, c := range r.t.key {
				k = append(k, dexText(row[j]))
				named = append(named, c.Name+" = "+dexText(row[j]))
			}
			name := strings.Join(named, ", ")
			keys[name] = k
			facts[i] = append(facts[i], dexFact{Name: name, Val: dexText(row[len(row)-1])})
		}
	}
	for _, row := range dexLineUp(facts, ok) {
		if !row.Differs {
			continue
		}
		if len(out.Rows) >= dexSumRowsMax {
			out.More = true
			return
		}
		missing := false
		for i, cell := range row.Cells {
			missing = missing || ok[i] && cell == nil
		}
		dexLetters(&row, "has the row")
		if missing || *opened >= dexSumOpenRows {
			out.Rows = append(out.Rows, row)
			continue
		}
		*opened++
		got, _ := r.read(ctx, r.t.rowSQL(keys[row.Name]))
		cols := make([][]dexFact, len(got))
		for i, rs := range got {
			if len(rs) != 1 {
				continue
			}
			for j, c := range r.t.cols {
				if v := rs[0][j]; v != nil {
					s := *v
					if len(s) > 300 {
						s = s[:300] + "…"
					}
					cols[i] = append(cols[i], dexFact{Name: row.Name, Sub: c.Name, Val: s})
				}
			}
		}
		any := false
		for _, cr := range dexLineUp(cols, ok) {
			if cr.Differs {
				out.Rows = append(out.Rows, cr)
				any = true
			}
		}
		if !any { // the difference is beyond what is shown, or it is gone
			out.Rows = append(out.Rows, row)
		}
	}
}

// GET /api/dbexplorer/connections/{cid}/members/data?database=&schema=&name=&seconds=
func (a *App) handleDexMembersData(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	secs, _ := strconv.Atoi(q.Get("seconds"))
	if secs <= 0 {
		secs = dexSumSecs
	}
	secs = min(secs, dexSumMaxSecs)
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(secs+30)*time.Second)
	defer cancel()
	c, ok := a.dexMembersOf(w, r, ctx)
	if !ok {
		return
	}
	ref := dexObjectRef{Database: q.Get("database"), Schema: q.Get("schema"), Name: q.Get("name"), Kind: dexKindTable}
	if c.Engine == dexPostgres && ref.Schema == "" {
		ref.Schema = "public"
	}
	if ref.Database == "" || ref.Name == "" {
		writeErr(w, http.StatusBadRequest, "a database and a table are required")
		return
	}
	out, err := a.dexCompareData(ctx, c, ref, secs)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"cluster": out.Cluster, "error": dexAsDexError(c.Engine, err)})
		return
	}
	writeJSON(w, http.StatusOK, out)
}
