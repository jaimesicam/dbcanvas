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
		if insert && e == dexPostgres && !wr.Returning && sample {
			// RETURNING is the one way to the rows an INSERT made; they are counted as they pass.
			rows, err := conn.QueryContext(ctx, dexTagged(st.Text+"\nRETURNING *", c.req.Tag))
			if err != nil {
				return fail(dexPGError(err, ctx))
			}
			set, n, err := dexScanCount(rows, dexTrySample)
			if err != nil {
				return fail(dexPGError(err, ctx))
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
		if sample && insert && e == dexMySQL {
			if lastID > 0 && len(detail.PrimaryKey) == 1 {
				after = fmt.Sprintf("SELECT * FROM %s WHERE %s >= %d ORDER BY 1 LIMIT %d", dexQualified(e, t), dexQuoteIdent(e, detail.PrimaryKey[0]), lastID, dexTrySample)
				after = strings.Replace(after, "ORDER BY 1", "ORDER BY "+dexQuoteIdent(e, detail.PrimaryKey[0]), 1)
			} else {
				out.NoSample = "The rows an INSERT made are found by their AUTO_INCREMENT value, and this one gave none."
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
				for _, row := range set.Rows {
					out.Rows = append(out.Rows, dexTryRow{Key: dexPick(row, at), After: row})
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

// GET /api/dbexplorer/sessions/{ses}/holding
func (a *App) handleDexHolding(w http.ResponseWriter, r *http.Request) {
	s, ok := a.dexSessionFor(w, r)
	if !ok {
		return
	}
	in := s.info()
	out := map[string]any{"session": in}
	if _, isID := dexInt(in.ServerID); in.Tx.State == "none" || !isID {
		writeJSON(w, http.StatusOK, out)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	q := ""
	switch s.Engine {
	case dexMySQL:
		q = "SELECT trx_rows_locked, trx_tables_locked, trx_rows_modified FROM information_schema.INNODB_TRX WHERE trx_mysql_thread_id = " + in.ServerID
	case dexPostgres:
		q = "SELECT NULL, (SELECT count(*) FROM pg_locks WHERE pid = " + in.ServerID + " AND locktype = 'relation' AND granted), NULL, (SELECT count(*) FROM pg_stat_activity WHERE " + in.ServerID + " = ANY(pg_blocking_pids(pid)))"
	}
	side, err := a.dexSessionSide(ctx, s)
	if err != nil || q == "" {
		out["unknown"] = "What it holds could not be read."
		writeJSON(w, http.StatusOK, out)
		return
	}
	res, err := side.Query(ctx, dexQueryRequest{SQL: q, Database: s.DB, Limit: 1, Tag: dexMeasureTag})
	if err != nil || res.Error != nil || len(res.Sets) == 0 || len(res.Sets[0].Rows) == 0 {
		out["unknown"] = "What it holds could not be read. This account may not be allowed to."
		writeJSON(w, http.StatusOK, out)
		return
	}
	for i, k := range []string{"rowsLocked", "tablesLocked", "rowsChanged", "waiting"} {
		if row := res.Sets[0].Rows[0]; i < len(row) && row[i] != nil {
			out[k], _ = dexInt(row[i])
		}
	}
	writeJSON(w, http.StatusOK, out)
}
