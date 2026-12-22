package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Try it first: a write run in a transaction of the tab's session, with some of its rows read
// before and after, by key. The transaction is left open for the person to end; the session's own
// idle limit ends it for them after two minutes.

const dexTrySample = 20

type dexTryRow struct {
	Key    []any `json:"key"`
	Before []any `json:"before"` // nil: not there before
	After  []any `json:"after"`  // nil: not there by this key any more
}

type dexTried struct {
	Statement  string      `json:"statement"`
	Affected   int64       `json:"affected"`
	DurationMs float64     `json:"durationMs"`
	Table      string      `json:"table"`
	KeyColumns []string    `json:"keyColumns,omitempty"`
	Columns    []string    `json:"columns,omitempty"`
	Rows       []dexTryRow `json:"rows,omitempty"`
	NoSample   string      `json:"noSample,omitempty"` // why there are no rows to show
}

// dexKeyLiteral writes a key's cell back as a literal; ok is false for what cannot be.
func dexKeyLiteral(engine string, v any) (string, bool) {
	switch x := v.(type) {
	case nil:
		return "", false
	case dexBinary:
		b, err := base64.StdEncoding.DecodeString(x.Base64)
		if err != nil {
			return "", false
		}
		if engine == dexPostgres {
			return `'\x` + hex.EncodeToString(b) + "'", true
		}
		return "x'" + hex.EncodeToString(b) + "'", true
	}
	return dexQuoteLiteral(engine, dexStr(v)), true
}

func dexKeyWhere(engine string, cols []string, keys [][]any) (string, bool) {
	var rows []string
	for _, k := range keys {
		var parts []string
		for i, c := range cols {
			lit, ok := dexKeyLiteral(engine, k[i])
			if !ok {
				return "", false
			}
			parts = append(parts, dexQuoteIdent(engine, c)+" = "+lit)
		}
		rows = append(rows, "("+strings.Join(parts, " AND ")+")")
	}
	return strings.Join(rows, " OR "), len(rows) > 0
}

func dexColumnAt(set dexResultSet, cols []string) []int {
	var at []int
	for _, c := range cols {
		for i, x := range set.Columns {
			if strings.EqualFold(x.Name, c) {
				at = append(at, i)
				break
			}
		}
	}
	if len(at) != len(cols) {
		return nil
	}
	return at
}

func dexPick(r []any, at []int) []any {
	out := make([]any, len(at))
	for i, k := range at {
		out[i] = r[k]
	}
	return out
}

func (a *App) handleDexTry(w http.ResponseWriter, r *http.Request) {
	a.dexMeasureOn(w, r, 0, func(ctx context.Context, c *dexMConn) (map[string]any, []dexResultSet, *dexError) {
		e := c.t.Conn.Engine
		if e == dexMongoDB {
			return c.mongoTry(ctx)
		}
		st, derr := c.single()
		if derr != nil {
			return nil, nil, derr
		}
		conn := dexPinned(c.ad)
		if c.s == nil || conn == nil {
			return nil, nil, dexErrf(e, "this needs a tab that holds its own connection, so the transaction can stay open")
		}
		if derr := c.refuseRO(); derr != nil {
			return nil, nil, derr
		}
		if !dexIsDML(st.Verb) {
			return nil, nil, dexErrf(e, "Try it is for INSERT, UPDATE and DELETE")
		}
		if c.inTx() {
			return nil, nil, dexErrf(e, "a transaction is already open in this tab: commit or roll it back first")
		}
		wr, known := dexReadWrite(e, st.Text)
		if derr := c.canUndo(ctx, wr, known); derr != nil {
			return nil, nil, derr
		}
		out := dexTried{Statement: st.Text, Table: wr.Name}
		insert := wr.Verb == "INSERT" || wr.Verb == "REPLACE"
		var detail dexObjectDetail
		t := dexTableRef{Schema: wr.Schema, Name: wr.Name}
		switch {
		case !known:
			out.NoSample = "The table could not be read from the statement, so no rows are shown."
		case !wr.Single:
			out.NoSample = "The statement joins other tables, so its rows are not read beforehand."
		default:
			for _, x := range c.tables(ctx, "DELETE FROM "+wr.Ref) {
				t.Schema = x.Schema
			}
			var err error
			if detail, err = c.describe(ctx, t); err != nil || len(detail.PrimaryKey) == 0 {
				out.NoSample = wr.Name + " has no primary key, so a row cannot be found again after the change."
			}
		}
		sample := out.NoSample == ""
		out.KeyColumns = detail.PrimaryKey

		begin := "START TRANSACTION"
		if _, derr := c.q(ctx, begin); derr != nil {
			return nil, nil, derr
		}
		fail := func(derr *dexError) (map[string]any, []dexResultSet, *dexError) {
			_, _ = c.q(context.WithoutCancel(ctx), "ROLLBACK")
			return map[string]any{"rolledBack": true}, nil, derr
		}
		var keys [][]any
		if sample && !insert {
			q := "SELECT * FROM " + wr.Ref
			if wr.Where != "" {
				q += " WHERE " + wr.Where
			}
			if wr.Tail != "" && e == dexMySQL {
				q += " " + wr.Tail // the statement's own ORDER BY and LIMIT say which rows
			}
			if !dexHasWord(strings.ToUpper(dexBlank(e, wr.Tail)), "LIMIT") {
				q += fmt.Sprintf(" LIMIT %d", dexTrySample)
			}
			// The same rows the write will lock a moment later, read as they are now and not as the
			// transaction's snapshot had them.
			set, derr := c.run(ctx, q+" FOR UPDATE", dexTrySample, true)
			c.queries = append(c.queries, q+" FOR UPDATE")
			if derr != nil {
				return fail(derr)
			}
			at := dexColumnAt(set, detail.PrimaryKey)
			if at == nil {
				sample, out.NoSample = false, "The key columns could not be read, so no rows are shown."
			}
			for _, x := range set.Columns {
				out.Columns = append(out.Columns, x.Name)
			}
			for _, row := range set.Rows {
				if !sample {
					break
				}
				k := dexPick(row, at)
				keys = append(keys, k)
				out.Rows = append(out.Rows, dexTryRow{Key: k, Before: row})
			}
		}

		start := time.Now()
		stmt := dexTagged(st.Text, c.req.Tag)
		var lastID int64
		returns := e == dexPostgres
		if insert && sample && e == dexMySQL {
			v := c.myVersion(ctx)
			returns = v.Maria && v.atLeast(10, 5, 0)
			if !returns {
				keys = c.insertKeys(ctx, st.Text, detail)
			}
			// The rows that are there already: REPLACE and ON DUPLICATE KEY UPDATE change them.
			if where, ok := dexKeyWhere(e, detail.PrimaryKey, keys); ok {
				if set, derr := c.q(ctx, "SELECT * FROM "+dexQualified(e, t)+" WHERE "+where); derr == nil {
					at := dexColumnAt(set, detail.PrimaryKey)
					for _, row := range set.Rows {
						if at != nil {
							out.Rows = append(out.Rows, dexTryRow{Key: dexPick(row, at), Before: row})
						}
					}
				}
			}
		}
		if insert && returns && !wr.Returning && sample {
			// RETURNING is the one way to the rows an INSERT made; they are counted as they pass.
			rows, err := conn.QueryContext(ctx, dexTagged(st.Text+"\nRETURNING *", c.req.Tag))
			if err != nil {
				return fail(c.s.sqlError(err, ctx))
			}
			set, n, err := dexScanCount(rows, dexTrySample)
			if err != nil {
				return fail(c.s.sqlError(err, ctx))
			}
			out.Affected = n
			for _, x := range set.Columns {
				out.Columns = append(out.Columns, x.Name)
			}
			at := dexColumnAt(set, detail.PrimaryKey)
			for _, row := range set.Rows {
				if at != nil {
					out.Rows = append(out.Rows, dexTryRow{Key: dexPick(row, at), After: row})
				}
			}
		} else {
			res, err := conn.ExecContext(ctx, stmt)
			if err != nil {
				if e == dexPostgres {
					return fail(dexPGError(err, ctx))
				}
				return fail(dexMySQLError(err, ctx))
			}
			out.Affected, _ = res.RowsAffected()
			if e == dexMySQL {
				lastID, _ = res.LastInsertId()
			}
		}
		out.DurationMs = float64(time.Since(start).Microseconds()) / 1000

		var after string
		if sample && insert && !returns {
			if where, ok := dexKeyWhere(e, detail.PrimaryKey, keys); ok {
				after = "SELECT * FROM " + dexQualified(e, t) + " WHERE " + where
			} else if lastID > 0 && len(detail.PrimaryKey) == 1 {
				after = fmt.Sprintf("SELECT * FROM %s WHERE %s >= %d ORDER BY 1 LIMIT %d", dexQualified(e, t), dexQuoteIdent(e, detail.PrimaryKey[0]), lastID, dexTrySample)
				after = strings.Replace(after, "ORDER BY 1", "ORDER BY "+dexQuoteIdent(e, detail.PrimaryKey[0]), 1)
			} else {
				out.NoSample = "The rows an INSERT made are found by their AUTO_INCREMENT value or, for INSERT ... SELECT, by the key it selects. This one gave neither."
			}
		} else if sample && !insert {
			if where, ok := dexKeyWhere(e, detail.PrimaryKey, keys); ok {
				after = "SELECT * FROM " + dexQualified(e, t) + " WHERE " + where
			}
		}
		if after != "" {
			// A failed read here would end PostgreSQL's transaction with the write in it.
			if e == dexPostgres {
				_, _ = c.q(ctx, "SAVEPOINT dbcanvas_try")
			}
			set, derr := c.q(ctx, after)
			if e == dexPostgres {
				if derr != nil {
					_, _ = c.q(ctx, "ROLLBACK TO SAVEPOINT dbcanvas_try")
				}
				_, _ = c.q(ctx, "RELEASE SAVEPOINT dbcanvas_try")
			}
			at := dexColumnAt(set, detail.PrimaryKey)
			switch {
			case derr != nil || at == nil:
				out.Rows, out.NoSample = nil, "The rows could not be read again after the change."
			case insert:
				for _, x := range set.Columns {
					out.Columns = append(out.Columns, x.Name)
				}
				was := map[string]int{}
				for i, x := range out.Rows {
					was[fmt.Sprint(x.Key)] = i
				}
				for _, row := range set.Rows {
					k := dexPick(row, at)
					if i, ok := was[fmt.Sprint(k)]; ok {
						out.Rows[i].After = row
						continue
					}
					out.Rows = append(out.Rows, dexTryRow{Key: k, After: row})
				}
			default:
				byKey := map[string][]any{}
				for _, row := range set.Rows {
					byKey[fmt.Sprint(dexPick(row, at))] = row
				}
				for i := range out.Rows {
					out.Rows[i].After = byKey[fmt.Sprint(out.Rows[i].Key)]
				}
			}
		}
		sets := []dexResultSet{{Statement: begin}, {Statement: st.Text, Kind: dexSetAffected, AffectedRows: out.Affected}}
		c.a.dexRecordHistory(c.t, c.req.dexQueryRequest, dexResult{Engine: e, Sets: sets, DurationMs: out.DurationMs}, st.Text)
		return map[string]any{"tried": out}, sets, nil
	})
}

// dexScanCount reads every row for its count and keeps the first few.
func dexScanCount(rows *sql.Rows, keep int) (dexResultSet, int64, error) {
	defer rows.Close()
	set, err := dexScanRows(rows, keep)
	if err != nil {
		return set, 0, err
	}
	n := int64(len(set.Rows))
	if set.Truncated {
		n++ // the row that showed there are more
		for rows.Next() {
			n++
		}
	}
	return set, n, rows.Err()
}

// insertKeys are the primary keys an INSERT ... SELECT is about to write, read from its SELECT:
// up to dexTrySample of them, none where the key is not among what it selects.
func (c *dexMConn) insertKeys(ctx context.Context, stmt string, d dexObjectDetail) [][]any {
	sel, cols := dexInsertSelect(stmt)
	if sel == "" {
		return nil
	}
	if cols == nil {
		for _, x := range d.Columns {
			cols = append(cols, x.Name)
		}
	}
	var at []int
	for _, k := range d.PrimaryKey {
		for i, x := range cols {
			if strings.EqualFold(k, x) {
				at = append(at, i)
				break
			}
		}
	}
	if len(at) != len(d.PrimaryKey) {
		return nil
	}
	set, derr := c.q(ctx, fmt.Sprintf("SELECT * FROM (%s\n) AS dbcanvas_rows LIMIT %d", sel, dexTrySample))
	if derr != nil || len(set.Columns) != len(cols) {
		return nil
	}
	var keys [][]any
	for _, row := range set.Rows {
		k := dexPick(row, at)
		for _, v := range k {
			if v == nil { // an AUTO_INCREMENT value it leaves to the server
				return nil
			}
		}
		keys = append(keys, k)
	}
	return keys
}

// dexInsertSelect is the SELECT of an INSERT ... SELECT, and the columns it names, nil for all.
func dexInsertSelect(stmt string) (sel string, cols []string) {
	bl := dexBlank(dexMySQL, stmt)
	from, end := -1, len(stmt)
	for _, x := range dexWords(bl) {
		switch {
		case x.Depth > 0:
		case from < 0 && (x.Up == "SELECT" || x.Up == "WITH" || x.Up == "TABLE"):
			from = x.Pos
		case from >= 0 && x.Up == "DUPLICATE":
			end = strings.LastIndex(strings.ToUpper(bl[:x.Pos]), "ON")
		}
	}
	if from < 0 {
		return "", nil
	}
	head := bl[:from]
	if i, j := strings.IndexByte(head, '('), strings.LastIndexByte(head, ')'); i >= 0 && j > i {
		for _, x := range strings.Split(head[i+1:j], ",") {
			cols = append(cols, dexBare(strings.TrimSpace(x)))
		}
	}
	return strings.TrimSpace(strings.TrimRight(stmt[from:end], "; \n\t")), cols
}

// GET /api/dbexplorer/sessions/{ses}/holding
func (a *App) handleDexHolding(w http.ResponseWriter, r *http.Request) {
	s, ok := a.dexSessionFor(w, r)
	if !ok {
		return
	}
	in := s.info()
	out := map[string]any{"session": in}
	if in.Tx.State != "none" {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		a.dexHolding(ctx, s, in, out)
	}
	writeJSON(w, http.StatusOK, out)
}

// dexHolding reads what a session's transaction holds. It never counts as using the tab.
func (a *App) dexHolding(ctx context.Context, s *dexSession, in dexSessInfo, out map[string]any) {
	unknown := func(why string) { out["unknown"] = why }
	switch s.Engine {
	case dexValkey:
		out["note"] = "Queued commands lock nothing. They run together at EXEC."
		return
	case dexMongoDB:
		side, err := a.dexSessionSide(ctx, s)
		m, ok := side.(*dexMongoAdapter)
		if err != nil || !ok {
			unknown("What it holds could not be read.")
			return
		}
		ops, err := mongoCurrentOp(ctx, m.client)
		if err != nil {
			unknown("What it holds could not be read. This account may not be allowed to.")
			return
		}
		for k, v := range dexMongoHolding(ops, in.ServerID, in.Changes) {
			out[k] = v
		}
		out["note"] = "MongoDB does not count the documents a transaction holds. Another write to one of them fails or tries again until this ends."
		return
	}
	// Behind a pooler the id the session was given is not the server's, but inside a transaction
	// the connection stays on one server, which can be asked for it.
	pooled := s.Target.pooled()
	id := in.ServerID
	if pooled {
		id = map[string]string{dexMySQL: "@@pseudo_thread_id", dexPostgres: "pg_backend_pid()"}[s.Engine]
	} else if _, isID := dexInt(id); !isID {
		unknown("The server's id for this session is not known, so what it holds is not either.")
		return
	}
	ask := func(q string) []any {
		if pooled {
			if !s.run.TryLock() {
				return nil // it is running something
			}
			defer s.run.Unlock()
			c := s.sqlConn()
			if c == nil || in.Tx.State == "failed" {
				return nil
			}
			rows, err := c.QueryContext(ctx, dexTagged(q, dexMeasureTag))
			if err != nil {
				return nil
			}
			defer rows.Close()
			if set, err := dexScanRows(rows, 1); err == nil && len(set.Rows) > 0 {
				return set.Rows[0]
			}
			return nil
		}
		side, err := a.dexSessionSide(ctx, s)
		if err != nil {
			return nil
		}
		res, err := side.Query(ctx, dexQueryRequest{SQL: q, Database: s.DB, Limit: 1, Tag: dexMeasureTag})
		if err != nil || res.Error != nil || len(res.Sets) == 0 || len(res.Sets[0].Rows) == 0 {
			return nil
		}
		return res.Sets[0].Rows[0]
	}
	put := func(row []any, names ...string) {
		for i, k := range names {
			if i < len(row) && row[i] != nil {
				out[k], _ = dexInt(row[i])
			}
		}
	}
	if s.Engine == dexPostgres {
		row := ask("SELECT (SELECT count(*) FROM pg_locks WHERE pid = " + id + " AND locktype = 'relation' AND granted), (SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND " + id + " = ANY(pg_blocking_pids(pid)))")
		if row == nil {
			unknown("What it holds could not be read just now.")
			return
		}
		put(row, "tablesLocked", "waiting")
		out["note"] = "PostgreSQL marks a locked row in the table itself and keeps no count of them."
		return
	}
	row := ask("SELECT trx_rows_locked, trx_tables_locked, trx_rows_modified FROM information_schema.INNODB_TRX WHERE trx_mysql_thread_id = " + id)
	if row == nil {
		unknown("What it holds could not be read. InnoDB may not have a transaction for it yet, or this account may not see it.")
		return
	}
	put(row, "rowsLocked", "tablesLocked", "rowsChanged")
	for _, q := range []string{
		"SELECT COUNT(DISTINCT w.REQUESTING_THREAD_ID) FROM " + lockMyWaitsFrom + " WHERE bt.PROCESSLIST_ID = " + id,
		"SELECT COUNT(DISTINCT w.requesting_trx_id) FROM " + lockMyWaitsOld + " WHERE b.trx_mysql_thread_id = " + id,
	} {
		if row := ask(q); row != nil {
			put(row, "waiting")
			break
		}
	}
}
