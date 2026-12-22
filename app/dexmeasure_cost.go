package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// What one run cost, read around it and only when asked (dexQueryRequest.Measure).
//
//	MySQL       the session's own status counters before and after, less what reading them costs,
//	            and the statement history of performance_schema for rows examined and sent
//	PostgreSQL  pg_stat_xact_* for the rows this transaction read, pg_stat_statements for pages
//	MongoDB     explain with executionStats, which runs the operation a second time

type dexCost struct {
	Headline string         `json:"headline"`
	Groups   []dexCostGroup `json:"groups"`
	Notes    []string       `json:"notes,omitempty"`
	Queries  []string       `json:"queries,omitempty"`
}

type dexCostGroup struct {
	Title string        `json:"title"`
	Items []dexCostItem `json:"items"`
}

type dexCostItem struct {
	Label string `json:"label"`
	Value int64  `json:"value"`
	Unit  string `json:"unit,omitempty"` // "", pages, bytes, us
	Name  string `json:"name,omitempty"` // the counter it is
	Hot   bool   `json:"hot,omitempty"`  // worth a look
}

func (c *dexCost) note(format string, a ...any) { c.Notes = append(c.Notes, fmt.Sprintf(format, a...)) }

func dexCosted(ctx context.Context, ad dexAdapter, req dexQueryRequest) (dexResult, error) {
	if !req.Measure || req.Explain {
		return ad.Query(ctx, req)
	}
	switch x := ad.(type) {
	case *dexMongoAdapter:
		return dexCostMongo(ctx, x, req)
	case *dexMySQLAdapter, *dexPGAdapter:
		release, held, err := dexPinOnce(ctx, ad, req.Database)
		if err != nil {
			return dexResult{}, err
		}
		defer release()
		if held {
			if my, ok := ad.(*dexMySQLAdapter); ok {
				return dexCostMySQL(ctx, my, req)
			}
			return dexCostPG(ctx, ad.(*dexPGAdapter), req)
		}
	}
	res, err := ad.Query(ctx, req)
	dexPutCost(&res, &dexCost{Headline: "The cost of a run cannot be read on this connection."})
	return res, err
}

func dexPutCost(res *dexResult, c *dexCost) {
	if res.Extra == nil {
		res.Extra = map[string]any{}
	}
	res.Extra["cost"] = c
}

func dexReturned(res dexResult) (n int64, more bool) {
	for _, s := range res.Sets {
		n += int64(s.RowCount)
		more = more || s.Truncated
	}
	return n, more
}

// dexCostHeadline is the one line on top: "Read 855,214 rows to return 11."
func dexCostHeadline(read int64, unit string, returned int64, more bool, changed int64) string {
	noun := func(n int64) string {
		if n == 1 {
			return "1 " + unit
		}
		return dexCommas(n) + " " + unit + "s"
	}
	to := "return " + dexCommas(returned)
	if more {
		to = "return the first " + dexCommas(returned)
	}
	if returned == 0 && changed > 0 {
		to = "change " + dexCommas(changed)
	}
	return "Read " + noun(read) + " to " + to + "."
}

// ---------------------------------------------------------------- MySQL

var dexMyCounters = []struct{ group, label, name string }{
	{"Rows read", "through an index, by key", "Handler_read_key"},
	{"Rows read", "through an index, the next in order", "Handler_read_next"},
	{"Rows read", "through an index, backwards", "Handler_read_prev"},
	{"Rows read", "first or last of an index", "Handler_read_first"},
	{"Rows read", "first or last of an index", "Handler_read_last"},
	{"Rows read", "by position, after a sort", "Handler_read_rnd"},
	{"Rows read", "by scanning", "Handler_read_rnd_next"},
	{"Rows written", "inserted", "Handler_write"},
	{"Rows written", "updated", "Handler_update"},
	{"Rows written", "deleted", "Handler_delete"},
	{"Sorting and temporary tables", "temporary tables", "Created_tmp_tables"},
	{"Sorting and temporary tables", "temporary tables on disk", "Created_tmp_disk_tables"},
	{"Sorting and temporary tables", "rows sorted", "Sort_rows"},
	{"Sorting and temporary tables", "sort merge passes", "Sort_merge_passes"},
	{"Sorting and temporary tables", "joins without an index", "Select_full_join"},
	{"Pages, whole server", "read from disk", "Innodb_pages_read"},
	{"Pages, whole server", "asked of the buffer pool", "Innodb_buffer_pool_read_requests"},
	{"", "", "Rows_read"}, // MariaDB
	{"", "", "Rows_sent"},
}

func dexCostMySQL(ctx context.Context, ad *dexMySQLAdapter, req dexQueryRequest) (dexResult, error) {
	cost := &dexCost{}
	names := make([]string, 0, len(dexMyCounters))
	for _, c := range dexMyCounters {
		names = append(names, "'"+c.name+"'")
	}
	statusQ := "SHOW SESSION STATUS WHERE Variable_name IN (" + strings.Join(names, ", ") + ")"
	const histQ = "SELECT EVENT_ID, ROWS_EXAMINED, ROWS_SENT, ROWS_AFFECTED, LOCK_TIME DIV 1000000, NO_INDEX_USED, EVENT_NAME FROM performance_schema.events_statements_history" +
		" WHERE THREAD_ID = (SELECT THREAD_ID FROM performance_schema.threads WHERE PROCESSLIST_ID = CONNECTION_ID())" +
		" AND COALESCE(SQL_TEXT, '') NOT LIKE '%" + dexMeasureTag + "%' ORDER BY EVENT_ID"
	ask := func(q string) [][]any {
		set, err := dexMySQLRun(ctx, ad.pin, dexTagged(q, dexMeasureTag), 1000)
		if err != nil {
			return nil
		}
		return set.Rows
	}
	status := func() map[string]int64 {
		out := map[string]int64{}
		for _, r := range ask(statusQ) {
			out[dexStr(r[0])], _ = dexInt(r[1])
		}
		return out
	}
	cost.Queries = []string{statusQ, histQ}
	var mark int64
	hist := ask(histQ)
	if len(hist) > 0 {
		mark, _ = dexInt(hist[len(hist)-1][0])
	}
	// Reading the counters moves them, by the same amount each time: two reads before the
	// statement say by how much.
	s0 := status()
	s1 := status()
	res, err := ad.Query(ctx, req)
	if err != nil || res.Error != nil {
		return res, err
	}
	s2 := status()
	if len(s1) == 0 || len(s2) == 0 {
		cost.Headline = "The server did not answer SHOW SESSION STATUS, so the cost is not known."
		dexPutCost(&res, cost)
		return res, nil
	}
	d := map[string]int64{}
	for k := range s2 {
		own := s1[k] - s0[k]
		if strings.HasPrefix(k, "Innodb_") {
			own = 0 // the server's counter: what other sessions did a moment ago is not ours to take off
		}
		d[k] = dexMax(0, s2[k]-s1[k]-own)
	}
	var groups []dexCostGroup
	byIndex := int64(0)
	for _, c := range dexMyCounters {
		if c.group == "" {
			continue
		}
		v := d[c.name]
		if c.group == "Rows read" && c.name != "Handler_read_rnd" && c.name != "Handler_read_rnd_next" {
			byIndex += v
		}
		if v == 0 && c.name != "Handler_read_rnd_next" && c.name != "Innodb_pages_read" && c.name != "Created_tmp_disk_tables" {
			continue
		}
		if len(groups) == 0 || groups[len(groups)-1].Title != c.group {
			groups = append(groups, dexCostGroup{Title: c.group})
		}
		g := &groups[len(groups)-1]
		it := dexCostItem{Label: c.label, Value: v, Name: c.name}
		if c.group == "Pages, whole server" {
			it.Unit = "pages"
		}
		switch c.name {
		case "Created_tmp_disk_tables", "Sort_merge_passes", "Select_full_join":
			it.Hot = v > 0
		}
		g.Items = append(g.Items, it)
	}
	read := byIndex + d["Handler_read_rnd"] + d["Handler_read_rnd_next"]
	returned, more := dexReturned(res)
	var changed int64

	// The statement history has the server's own count of rows examined. It keeps ten statements
	// a session, so it is read only when all of this submission is certain to be in it.
	var mine [][]any
	stmts := len(dexSplitFor(dexMySQL, req.SQL))
	for _, r := range ask(histQ) {
		id, _ := dexInt(r[0])
		switch dexStr(r[6]) {
		case "statement/sql/change_db", "statement/sql/show_warnings", "statement/sql/show_status":
			continue
		}
		if id > mark {
			mine = append(mine, r)
		}
	}
	switch _, maria := d["Rows_read"]; {
	case stmts <= 5 && len(mine) == stmts:
		var ex, sent, lock int64
		noIndex := false
		for _, r := range mine {
			a, _ := dexInt(r[1])
			b, _ := dexInt(r[2])
			c, _ := dexInt(r[3])
			l, _ := dexInt(r[4])
			ex, sent, changed, lock = ex+a, sent+b, changed+dexMax(0, c), lock+l
			n, _ := dexInt(r[5])
			noIndex = noIndex || n == 1
		}
		if ex > 0 || read == 0 {
			read = ex
		}
		if sent > 0 {
			returned, more = sent, false
		}
		groups = append([]dexCostGroup{{Title: "Statement", Items: []dexCostItem{
			{Label: "rows examined", Value: ex, Name: "ROWS_EXAMINED", Hot: ex > 1000 && ex > 100*dexMax(1, sent+changed)},
			{Label: "rows sent", Value: sent, Name: "ROWS_SENT"},
			{Label: "rows changed", Value: changed, Name: "ROWS_AFFECTED"},
			{Label: "waiting for table locks", Value: lock, Unit: "us", Name: "LOCK_TIME"},
		}}}, groups...)
		if noIndex {
			cost.note("The server recorded that no index was used for at least one table.")
		}
	case maria:
		if d["Rows_read"] > 0 || read == 0 {
			read = d["Rows_read"]
		}
		if d["Rows_sent"] > 0 {
			returned, more = d["Rows_sent"], false
		}
		groups = append([]dexCostGroup{{Title: "Statement", Items: []dexCostItem{
			{Label: "rows read from tables", Value: read, Name: "Rows_read", Hot: read > 1000 && read > 100*dexMax(1, returned+d["Handler_update"]+d["Handler_delete"])},
			{Label: "rows sent", Value: d["Rows_sent"], Name: "Rows_sent"},
		}}}, groups...)
		cost.note("From MariaDB's own counters for this session. Run and measure, on the Explain tab, has the rows and pages of each step.")
	default:
		cost.note("The statement history of performance_schema was not there to read, so the rows read are the sum of the handler counters. They count rows of internal temporary tables too.")
	}
	if changed == 0 {
		changed = d["Handler_update"] + d["Handler_delete"]
	}
	cost.Groups = groups
	cost.Headline = dexCostHeadline(read, "row", returned, more, changed)
	cost.note("Pages are counted for the whole server, so other sessions are in them.")
	dexPutCost(&res, cost)
	return res, nil
}

// ---------------------------------------------------------------- PostgreSQL

const dexPGXactQ = `SELECT coalesce(sum(seq_tup_read),0)::bigint, coalesce(sum(idx_tup_fetch),0)::bigint, coalesce(sum(seq_scan),0)::bigint, coalesce(sum(idx_scan),0)::bigint, coalesce(sum(n_tup_ins),0)::bigint, coalesce(sum(n_tup_upd),0)::bigint, coalesce(sum(n_tup_del),0)::bigint FROM pg_stat_xact_all_tables WHERE schemaname NOT IN ('pg_catalog', 'pg_toast', 'information_schema')`

func dexCostPG(ctx context.Context, ad *dexPGAdapter, req dexQueryRequest) (dexResult, error) {
	n := ad.t.(*dexPGNet)
	conn := n.pin
	if dexPGTxStatus(conn) == 'E' {
		return ad.Query(ctx, req) // a failed transaction answers nothing: let it say so
	}
	cost := &dexCost{}
	db := ad.db(req.Database)
	inTx := dexPGTxStatus(conn) == 'T'
	// Inside the user's transaction an error of ours would end it, so each read has a savepoint.
	ask := func(q string) [][]any {
		tx := dexPGTxStatus(conn) == 'T'
		if tx {
			if _, err := n.exec(ctx, db, "SAVEPOINT dbcanvas_cost", 1); err != nil {
				return nil
			}
		}
		set, err := n.exec(ctx, db, dexTagged(q, dexMeasureTag), 20000)
		if tx {
			if err != nil {
				_, _ = n.exec(ctx, db, "ROLLBACK TO SAVEPOINT dbcanvas_cost", 1)
			}
			_, _ = n.exec(ctx, db, "RELEASE SAVEPOINT dbcanvas_cost", 1)
		}
		if err != nil {
			return nil
		}
		return set.Rows
	}
	// The write-ahead log, for a server without pg_stat_statements: the whole server's.
	walAt := func() int64 {
		if r := ask("SELECT CASE WHEN pg_is_in_recovery() THEN NULL ELSE pg_wal_lsn_diff(pg_current_wal_insert_lsn(), '0/0')::bigint END"); len(r) > 0 && r[0][0] != nil {
			return dexIntOr(r[0][0])
		}
		return -1
	}
	schema := ""
	if r := ask("SELECT n.nspname::text FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = 'pg_stat_statements' AND current_setting('pg_stat_statements.track', true) IS NOT NULL"); len(r) > 0 {
		schema = dexStr(r[0][0])
	}
	pgssQ := "SELECT queryid::text, sum(calls)::bigint, sum(rows)::bigint, sum(shared_blks_hit)::bigint, sum(shared_blks_read)::bigint, sum(shared_blks_dirtied)::bigint, sum(temp_blks_read)::bigint, sum(temp_blks_written)::bigint, sum(wal_bytes)::bigint FROM " +
		dexQuoteIdent(dexPostgres, schema) + ".pg_stat_statements WHERE dbid = (SELECT oid FROM pg_database WHERE datname = current_database()) AND userid = (SELECT oid FROM pg_roles WHERE rolname = current_user) GROUP BY queryid"
	type counts [8]int64
	pgss := func() map[string]counts {
		if schema == "" {
			return nil
		}
		out := map[string]counts{}
		for _, r := range ask(pgssQ) {
			var c counts
			for i := range c {
				c[i], _ = dexInt(r[i+1])
			}
			out[dexStr(r[0])] = c
		}
		return out
	}
	stmts := dexSplitFor(dexPostgres, req.SQL)
	plain := len(stmts) == 1
	if plain {
		switch stmts[0].Verb {
		case "SELECT", "VALUES", "TABLE", "INSERT", "UPDATE", "DELETE", "MERGE":
		default:
			plain = false
		}
	}
	// The rows a transaction read are counted for it alone, but only while it is open: one
	// statement outside a transaction is given one, which is what the server does with it anyway.
	opened := plain && !inTx
	before := pgss()
	wal0 := int64(-1)
	if schema == "" {
		wal0 = walAt()
	}
	if opened {
		if _, err := n.exec(ctx, db, "BEGIN", 1); err != nil {
			opened = false
		}
	}
	var x0, x1 []any
	xact := func() []any {
		if r := ask(dexPGXactQ); len(r) > 0 {
			return r[0]
		}
		return nil
	}
	if opened || inTx {
		x0 = xact()
	}
	res, err := ad.Query(ctx, req)
	bad := err != nil || res.Error != nil
	if !bad && (opened || inTx) && dexPGTxStatus(conn) == 'T' {
		x1 = xact()
	}
	if opened {
		end := "COMMIT"
		if bad {
			end = "ROLLBACK"
		}
		if _, cerr := n.exec(context.WithoutCancel(ctx), db, end, 1); cerr != nil && !bad {
			res.Error, bad = cerr, true // a deferred constraint fails here
		}
	}
	if bad {
		return res, err
	}
	after := pgss()
	wal1 := int64(-1)
	if wal0 >= 0 {
		wal1 = walAt()
	}
	cost.Queries = []string{dexPGXactQ}
	if schema != "" {
		cost.Queries = append(cost.Queries, pgssQ)
	}

	id, plan := "", ""
	if plain {
		explainQ := "EXPLAIN (VERBOSE, FORMAT JSON) " + stmts[0].Text
		if r := ask(explainQ); len(r) > 0 {
			plan = dexStr(r[0][0])
			var p []struct {
				ID json.Number `json:"Query Identifier"`
			}
			if json.Unmarshal([]byte(plan), &p) == nil && len(p) > 0 {
				id = p[0].ID.String()
			}
		}
	}
	returned, more := dexReturned(res)
	var changed int64
	var pages, seq, idx int64 = -1, 0, 0
	if len(x0) > 0 && len(x1) > 0 {
		v := func(i int) int64 { a, _ := dexInt(x1[i]); b, _ := dexInt(x0[i]); return dexMax(0, a-b) }
		seq, idx = v(0), v(1)
		cost.Groups = append(cost.Groups, dexCostGroup{Title: "Rows read", Items: []dexCostItem{
			{Label: "by scanning", Value: seq, Name: "seq_tup_read"},
			{Label: "through an index", Value: idx, Name: "idx_tup_fetch"},
			{Label: "table scans", Value: v(2), Name: "seq_scan"},
			{Label: "index scans", Value: v(3), Name: "idx_scan"},
		}})
		changed = v(4) + v(5) + v(6)
		if changed > 0 {
			cost.Groups = append(cost.Groups, dexCostGroup{Title: "Rows written", Items: []dexCostItem{
				{Label: "inserted", Value: v(4), Name: "n_tup_ins"}, {Label: "updated", Value: v(5), Name: "n_tup_upd"}, {Label: "deleted", Value: v(6), Name: "n_tup_del"}}})
		}
	}
	// This statement's line: by its query id, or the only line that moved.
	var hit counts
	found := false
	if schema != "" {
		var moved []string
		for k, a := range after {
			if a[0] > before[k][0] {
				moved = append(moved, k)
			}
		}
		if _, ok := after[id]; id == "" || !ok {
			id = ""
			if len(moved) == 1 {
				id = moved[0]
			}
		}
		if id != "" {
			for i := range hit {
				hit[i] = after[id][i] - before[id][i]
			}
			found = hit[0] > 0
		}
		switch {
		case !found:
			cost.note("pg_stat_statements has no line that is certainly this statement's, so its pages are not known.")
		case hit[0] > 1:
			cost.note("%d runs of this statement finished in the meantime. The pages are for all of them.", hit[0])
		}
	} else {
		if wal1 >= wal0 && wal0 >= 0 {
			cost.Groups = append(cost.Groups, dexCostGroup{Title: "Write-ahead log, whole server", Items: []dexCostItem{{Label: "written meanwhile", Value: wal1 - wal0, Unit: "bytes", Name: "pg_current_wal_insert_lsn()"}}})
		}
		cost.note("pg_stat_statements is not installed in this database, so pages, temporary files and this statement's own share of the write-ahead log are not known. Measuring the plan shows them.")
	}
	if found {
		pages = hit[2] + hit[3]
		if hit[1] > returned && len(res.Sets) > 0 && len(res.Sets[0].Columns) > 0 && hit[0] == 1 {
			returned, more = hit[1], false
		}
		cost.Groups = append(cost.Groups, dexCostGroup{Title: "Pages", Items: []dexCostItem{
			{Label: "found in memory", Value: hit[2], Unit: "pages", Name: "shared_blks_hit"},
			{Label: "read from outside shared buffers", Value: hit[3], Unit: "pages", Name: "shared_blks_read"},
			{Label: "dirtied", Value: hit[4], Unit: "pages", Name: "shared_blks_dirtied"},
			{Label: "temporary, read", Value: hit[5], Unit: "pages", Name: "temp_blks_read", Hot: hit[5] > 0},
			{Label: "temporary, written", Value: hit[6], Unit: "pages", Name: "temp_blks_written", Hot: hit[6] > 0},
			{Label: "write-ahead log", Value: hit[7], Unit: "bytes", Name: "wal_bytes"},
		}})
	}
	// Rows a parallel worker or an index-only scan read are not in this transaction's counters.
	short := x1 == nil
	if strings.Contains(plan, `"Workers Planned"`) {
		short = true
		cost.note("The plan uses parallel workers, and the rows they read are not in these counts. Measuring the plan shows them.")
	}
	if strings.Contains(plan, "Index Only Scan") {
		short = true
		cost.note("The plan reads an index without its table, and those rows are not counted here. Measuring the plan shows them.")
	}
	if seq+idx == 0 && returned > 0 && !short {
		short = true
		cost.note("Rows of system tables and functions are not counted.")
	}
	switch {
	case !short:
		cost.Headline = dexCostHeadline(seq+idx, "row", returned, more, changed)
	case pages >= 0:
		cost.Headline = dexCostHeadline(pages, "page", returned, more, changed)
	default:
		cost.Headline = "Returned " + dexPlural(returned, "row", "rows") + ". The rows read are not known for this run."
	}
	dexPutCost(&res, cost)
	return res, nil
}

// ---------------------------------------------------------------- MongoDB

type dexMongoStats struct {
	Returned, Keys, Docs, Ms int64
}

// dexMongoSum adds up every executionStats in an explain reply: one for a find, one per shard or
// per $cursor stage for a pipeline.
func dexMongoSum(v any, st *dexMongoStats) (found bool) {
	switch x := v.(type) {
	case map[string]any:
		if e, ok := x["executionStats"].(map[string]any); ok {
			n := func(k string) int64 { i, _ := dexInt(e[k]); return i }
			st.Returned += n("nReturned")
			st.Keys += n("totalKeysExamined")
			st.Docs += n("totalDocsExamined")
			st.Ms = dexMax(st.Ms, n("executionTimeMillis"))
			return true
		}
		for _, c := range x {
			found = dexMongoSum(c, st) || found
		}
	case []any:
		for _, c := range x {
			found = dexMongoSum(c, st) || found
		}
	}
	return found
}

func dexCostMongo(ctx context.Context, ad *dexMongoAdapter, req dexQueryRequest) (dexResult, error) {
	q := req
	q.Explain, q.Verbosity, q.Measure = true, "executionStats", false
	why, writes := "", false
	switch op := req.Mongo.Operation; {
	case ad.inTx:
		why = "The cost is not known: MongoDB takes no explain inside a transaction."
	case strings.TrimSpace(req.Command) != "":
		if q.Command, writes = dexMongoExplainText(req.Command); q.Command == "" {
			why = "MongoDB counts what it examined for find, aggregate, count, distinct, update and delete only."
		}
	case op != "" && op != "find" && op != "aggregate":
		why = "MongoDB counts what it examined for find and aggregate only."
	case dexWrites(dexMongoDB, req):
		why = "Not measured: this pipeline writes, and measuring would run it again."
	}
	var ex dexResult
	var exErr error
	if writes { // afterwards the documents it looked for may no longer match
		ex, exErr = ad.Query(ctx, q)
	}
	res, err := ad.Query(ctx, req)
	if err != nil || res.Error != nil {
		return res, err
	}
	if why != "" {
		dexPutCost(&res, &dexCost{Headline: why})
		return res, nil
	}
	if !writes {
		ex, exErr = ad.Query(ctx, q)
	}
	if exErr != nil || ex.Error != nil || len(ex.Sets) == 0 {
		dexPutCost(&res, &dexCost{Headline: "The server did not return execution statistics for this operation."})
		return res, nil
	}
	var st dexMongoStats
	found := false
	for _, set := range ex.Sets {
		var v any
		if json.Unmarshal(set.Payload, &v) == nil {
			found = dexMongoSum(v, &st) || found
		}
	}
	if !found {
		dexPutCost(&res, &dexCost{Headline: "The server's reply had no execution statistics in it."})
		return res, nil
	}
	n, more := dexReturned(res)
	changed := int64(0)
	for _, set := range res.Sets {
		changed += set.AffectedRows
	}
	cost := dexMongoCost(st, n, more, changed)
	if writes {
		cost.note("Read from explain with executionStats, asked just before the write. It finds the documents and changes none.")
	} else {
		cost.note("Read from explain with executionStats, which ran the operation a second time.")
		cost.Queries = []string{dexStatementOf(req) + `.explain("executionStats")`}
	}
	dexPutCost(&res, cost)
	return res, nil
}

// The package has a max of its own, for int.
func dexMax(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
