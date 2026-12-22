package main

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Trying an index: the same statement planned without it and with it. The index is gone again
// before the answer is sent, or waits for Keep it or Drop it (dexindexkeep.go).
//
//	PostgreSQL + HypoPG   an index that is only a description, in this session
//	PostgreSQL            a real index in a transaction that is rolled back
//	MySQL 8               an INVISIBLE index, seen by this session only, then dropped
//	MariaDB 10.6+         an IGNORED index, used only while the plan is asked for, then dropped

func (a *App) handleDexIndexSuggest(w http.ResponseWriter, r *http.Request) {
	a.dexMeasureOn(w, r, 0, func(ctx context.Context, c *dexMConn) (map[string]any, []dexResultSet, *dexError) {
		e := c.t.Conn.Engine
		st, derr := c.single()
		if derr != nil {
			return nil, nil, derr
		}
		if e == dexPostgres && dexPGTxStatus(dexPinned(c.ad)) == 'E' {
			return nil, nil, dexErrf(e, "the session's transaction has failed: roll it back first")
		}
		var refs []dexTableRef
		var details []dexObjectDetail
		columns := map[string][]string{}
		var tables []map[string]any
		for _, t := range c.tables(ctx, st.Text) {
			d, err := c.describe(ctx, t)
			if err != nil || len(d.Columns) == 0 {
				continue
			}
			refs, details = append(refs, t), append(details, d)
			key := dexQualified(e, t)
			if columns[key] != nil {
				continue
			}
			for _, col := range d.Columns {
				columns[key] = append(columns[key], col.Name)
			}
			tables = append(tables, map[string]any{"schema": t.Schema, "table": t.Name, "columns": columns[key], "rows": d.RowEstimate, "bytes": d.Bytes})
		}
		if len(refs) == 0 {
			return nil, nil, dexErrf(e, "no table was found in this statement that an index could be made on")
		}
		ideas := dexSuggestIndexes(e, st.Text, refs, details)
		if ideas == nil {
			ideas = []dexIndexIdea{}
		}
		out := map[string]any{"ideas": ideas, "tables": tables, "topology": c.indexTopo(ctx)}
		if left := dexTriedLeft(refs, details); e == dexMySQL && len(left) > 0 {
			out["leftovers"] = left
		}
		return out, nil, nil
	})
}

var dexReIndexCol = regexp.MustCompile("(?i)^(" + dexIdentRe + `)\s*(\(\s*\d+\s*\))?(?:\s+(ASC|DESC))?$`)

// dexIndexColumns quotes a typed column list and checks every name against the table.
func dexIndexColumns(engine string, cols []string, d dexObjectDetail) (string, *dexError) {
	var out []string
	for _, raw := range cols {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		m := dexReIndexCol.FindStringSubmatch(raw)
		if m == nil {
			return "", dexErrf(engine, "%q is not a column. Write a name, with a length in brackets or DESC after it if wanted.", raw)
		}
		name := ""
		for _, c := range d.Columns {
			if strings.EqualFold(c.Name, dexBare(m[1])) {
				name = c.Name
			}
		}
		if name == "" {
			return "", dexErrf(engine, "%s has no column %s", d.Ref.Name, dexBare(m[1]))
		}
		s := dexQuoteIdent(engine, name)
		if m[2] != "" && engine == dexMySQL {
			s += strings.ReplaceAll(m[2], " ", "")
		}
		if m[3] != "" {
			s += " " + strings.ToUpper(m[3])
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return "", dexErrf(engine, "name at least one column")
	}
	return strings.Join(out, ", "), nil
}

func dexSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%d KiB", (n+1023)/1024)
}

// plan is the statement's plan, estimated or measured.
func (c *dexMConn) plan(ctx context.Context, st dexStmt, measured bool) (dexResultSet, float64, *dexError) {
	explain := "EXPLAIN FORMAT=JSON " + st.Text
	if c.t.Conn.Engine == dexPostgres {
		explain = dexPGExplainStmt(st.Text)
	}
	if measured {
		var derr *dexError
		if explain, derr = c.measuredSQL(ctx, st); derr != nil {
			return dexResultSet{}, 0, derr
		}
	}
	return c.planSet(ctx, explain)
}

func (a *App) handleDexIndexTry(w http.ResponseWriter, r *http.Request) {
	a.dexMeasureOn(w, r, 4*time.Minute, func(ctx context.Context, c *dexMConn) (map[string]any, []dexResultSet, *dexError) {
		e := c.t.Conn.Engine
		st, derr := c.single()
		if derr != nil {
			return nil, nil, derr
		}
		if derr := c.refuseRO(); derr != nil {
			return nil, nil, derr
		}
		if c.inTx() {
			return nil, nil, dexErrf(e, "a transaction is open in this tab: commit or roll it back before trying an index")
		}
		if e == dexPostgres && dexPinned(c.ad) == nil {
			return nil, nil, dexErrf(e, "this database is reached by a client run in its container, which cannot hold a transaction for the index")
		}
		if st.Verb == "EXPLAIN" || !dexIsDML(st.Verb) && st.Verb != "SELECT" && st.Verb != "TABLE" {
			return nil, nil, dexErrf(e, "an index is tried with a SELECT, INSERT, UPDATE or DELETE")
		}
		measured := c.req.Measured
		stand := ""
		if measured && dexWrites(e, c.req.dexQueryRequest) {
			st, stand = c.standIn(ctx, st)
		}
		if measured && stand == "" && dexWrites(e, c.req.dexQueryRequest) {
			return nil, nil, dexErrf(e, "measuring runs the statement twice, and this one writes: try the index with estimates")
		}
		t := dexTableRef{Schema: c.req.TSchema, Name: strings.TrimSpace(c.req.Table)}
		if t.Name == "" {
			return nil, nil, dexErrf(e, "name the table the index is on")
		}
		if t.Schema == "" {
			for _, x := range c.tables(ctx, st.Text) {
				if strings.EqualFold(x.Name, t.Name) {
					t.Schema = x.Schema
				}
			}
		}
		d, err := c.describe(ctx, t)
		if err != nil {
			return nil, nil, dexAsDexError(e, err)
		}
		if len(d.Columns) == 0 {
			return nil, nil, dexErrf(e, "%s was not found", t.Name)
		}
		cols, derr := dexIndexColumns(e, c.req.Columns, d)
		if derr != nil {
			return nil, nil, derr
		}
		size := ""
		if d.RowEstimate != nil {
			size = "about " + dexPlural(*d.RowEstimate, "row", "rows")
		}
		if d.Bytes != nil {
			if size != "" {
				size += ", "
			}
			size += dexSize(*d.Bytes)
		}
		if size != "" {
			size = " (" + size + ")"
		}
		name := dexTriedPrefix + randHex(4)
		keep := "CREATE INDEX " + dexQuoteIdent(e, "idx_"+dexIndexName(t.Name, c.req.Columns)) + " ON " + dexQualified(e, t) + " (" + cols + ");"
		out := map[string]any{"table": t.Name, "columns": cols, "keep": keep, "standIn": stand}
		if e == dexPostgres {
			derr = c.tryIndexPG(ctx, st, t, cols, name, size, measured, out)
		} else {
			derr = c.tryIndexMySQL(ctx, st, t, cols, name, size, measured, out)
		}
		if out["held"] == true && e == dexPostgres { // the session is told of its open transaction
			return out, []dexResultSet{{Statement: "BEGIN"}}, derr
		}
		return out, nil, derr
	})
}

func dexIndexName(table string, cols []string) string {
	s := table
	for _, c := range cols {
		if m := dexReIndexCol.FindStringSubmatch(strings.TrimSpace(c)); m != nil {
			s += "_" + dexBare(m[1])
		}
	}
	s = regexp.MustCompile(`[^\w]+`).ReplaceAllString(s, "_")
	return strings.ToLower(s[:min(len(s), 55)])
}

func dexPutPlans(out map[string]any, before, after dexResultSet, b, a float64, index string, measured bool) {
	out["before"], out["after"] = planCell(before), planCell(after)
	out["beforeMs"], out["afterMs"] = b, a
	out["used"] = strings.Contains(planCell(after), index)
	out["measured"] = measured
}

func planCell(s dexResultSet) string {
	if len(s.Payload) > 0 {
		return string(s.Payload)
	}
	if len(s.Rows) > 0 && len(s.Rows[0]) > 0 {
		return dexStr(s.Rows[0][0])
	}
	return ""
}

func (c *dexMConn) tryIndexPG(ctx context.Context, st dexStmt, t dexTableRef, cols, name, size string, measured bool, out map[string]any) *dexError {
	on := " ON " + dexQualified(dexPostgres, t) + " (" + cols + ")"
	hypo := ""
	if !measured {
		if r := c.one(ctx, "SELECT n.nspname::text FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = 'hypopg'"); r != nil {
			hypo = dexQuoteIdent(dexPostgres, dexStr(r[0])) + "."
		}
	}
	if hypo != "" {
		out["how"] = "hypothetical"
		if !c.req.Confirm {
			out["ask"] = "HypoPG is installed here, so the index is only described to the planner in this session. Nothing is built and nothing is locked."
			return nil
		}
		before, b, derr := c.plan(ctx, st, false)
		if derr != nil {
			return derr
		}
		r := c.one(ctx, "SELECT indexrelid::text, indexname::text FROM "+hypo+"hypopg_create_index("+dexQuoteLiteral(dexPostgres, "CREATE INDEX"+on)+")")
		if r == nil {
			return dexErrf(dexPostgres, "HypoPG did not accept this index")
		}
		oid, iname := dexStr(r[0]), dexStr(r[1])
		if s := c.one(ctx, "SELECT "+hypo+"hypopg_relation_size("+oid+")"); s != nil {
			out["indexBytes"] = dexIntOr(s[0])
		}
		after, a, derr := c.plan(ctx, st, false)
		_, _ = c.q(context.WithoutCancel(ctx), "SELECT "+hypo+"hypopg_drop_index("+oid+")")
		if derr != nil {
			return derr
		}
		dexPutPlans(out, before, after, b, a, iname, false)
		return nil
	}
	out["how"] = "rolled back"
	hold := c.req.Hold && c.s != nil
	if !c.req.Confirm {
		ask := "This builds the index for real on " + t.Name + size + " in a transaction and plans the statement. "
		if hold {
			ask += "Then you keep it or drop it. Writes to " + t.Name + " wait until you do, or for 2 minutes at most, when it is rolled back."
		} else {
			ask += "Then the index is rolled back. Until then writes to " + t.Name + " wait."
		}
		out["ask"] = ask + dexIndexCost(dexPostgres, c.indexTopo(ctx), false) + " It gives up if it cannot lock the table within 5 seconds."
		return nil
	}
	if hold {
		name = c.freeIndexNamePG(ctx, t, "idx_"+dexIndexName(t.Name, c.req.Columns))
	}
	before, b, derr := c.plan(ctx, st, measured)
	if derr != nil {
		return derr
	}
	if _, derr := c.q(ctx, "BEGIN"); derr != nil {
		return derr
	}
	after, a, derr := func() (dexResultSet, float64, *dexError) {
		if _, derr := c.q(ctx, "SET LOCAL lock_timeout = '5s'"); derr != nil {
			return dexResultSet{}, 0, derr
		}
		start := time.Now()
		if _, derr := c.q(ctx, "CREATE INDEX "+dexQuoteIdent(dexPostgres, name)+on); derr != nil {
			return dexResultSet{}, 0, derr
		}
		out["buildMs"] = float64(time.Since(start).Microseconds()) / 1000
		if s := c.one(ctx, "SELECT pg_relation_size("+dexQuoteLiteral(dexPostgres, dexQualified(dexPostgres, dexTableRef{Schema: t.Schema, Name: name}))+"::regclass)"); s != nil {
			out["indexBytes"] = dexIntOr(s[0])
		}
		return c.plan(ctx, st, measured)
	}()
	if hold && derr == nil {
		c.s.triedIndex = name
		out["held"], out["name"] = true, name
	} else if _, rerr := c.q(context.WithoutCancel(ctx), "ROLLBACK"); rerr != nil && derr == nil {
		derr = rerr
	}
	if derr != nil {
		return derr
	}
	dexPutPlans(out, before, after, b, a, name, measured)
	return nil
}

func (c *dexMConn) tryIndexMySQL(ctx context.Context, st dexStmt, t dexTableRef, cols, name, size string, measured bool, out map[string]any) *dexError {
	v := c.myVersion(ctx)
	table := dexQualified(dexMySQL, t)
	hidden := "INVISIBLE"
	switch {
	case v.Maria && !v.atLeast(10, 6, 0):
		return dexErrf(dexMySQL, "MariaDB before 10.6 has no index the optimizer can be told to ignore, so trying one here would change plans for every session")
	case v.Maria:
		hidden = "IGNORED"
	case !v.atLeast(8, 0, 0):
		return dexErrf(dexMySQL, "MySQL before 8.0 has no invisible index, so trying one here would change plans for every session")
	}
	topo := c.indexTopo(ctx)
	galera := topo.Galera
	// Without a choice to come, the index comes and goes on this server only: replicas would build
	// it for nothing. One that can be kept has to be on them too. Galera runs DDL on every member
	// whatever the binary log says.
	hold := c.req.Hold && !(c.req.Local && topo.others() && !galera)
	local := !galera && (c.req.Local || !hold)
	out["how"] = strings.ToLower(hidden)
	if !c.req.Confirm {
		ask := "This builds the index for real on " + t.Name + size + " and plans the statement. "
		if hold {
			ask += "Then you keep it or drop it, and after 10 minutes it is dropped. "
		} else {
			ask += "Then the index is dropped again. "
		}
		if v.Maria {
			ask += "It is made IGNORED, and every session can use it for the moment the plan is asked for."
		} else {
			ask += "It is made INVISIBLE, so no other session uses it, though every write maintains it."
		}
		out["ask"] = ask + dexIndexCost(dexMySQL, topo, local)
		return nil
	}
	before, b, derr := c.plan(ctx, st, measured)
	if derr != nil {
		return derr
	}
	nolog := false
	if local {
		if r := c.one(ctx, "SELECT @@SESSION.sql_log_bin"); r != nil && dexStr(r[0]) == "1" {
			_, err := c.q(ctx, "SET SESSION sql_log_bin = 0")
			nolog = err == nil
		}
	}
	bg := context.WithoutCancel(ctx)
	wait := "50"
	if r := c.one(ctx, "SELECT @@SESSION.lock_wait_timeout"); r != nil {
		wait = dexStr(r[0])
	}
	_, _ = c.q(ctx, "SET SESSION lock_wait_timeout = 10")
	restore := []string{"SET SESSION lock_wait_timeout = " + wait}
	if nolog {
		restore = append(restore, "SET SESSION sql_log_bin = 1")
	}
	defer func() {
		for _, s := range restore {
			_, _ = c.q(bg, s)
		}
	}()

	start := time.Now()
	lock := "NONE"
	if galera { // refused there with error 1845: the whole cluster waits for the ALTER anyway
		lock = "SHARED"
	}
	_, derr = c.q(ctx, "ALTER TABLE "+table+" ADD INDEX "+dexQuoteIdent(dexMySQL, name)+" ("+cols+") "+hidden+", ALGORITHM=INPLACE, LOCK="+lock)
	out["buildMs"] = float64(time.Since(start).Microseconds()) / 1000
	drop := "ALTER TABLE " + table + " DROP INDEX " + dexQuoteIdent(dexMySQL, name)
	// A cancelled or lost ALTER may still have finished on the server, so the drop is always tried.
	kept := false
	defer func() {
		if kept {
			return
		}
		err := c.dropIndex(bg, drop, nolog)
		if err != nil {
			out["leftover"] = drop + ";"
			out["leftoverWhy"] = err.Message
		}
	}()
	if derr != nil {
		return derr
	}
	if v.Maria {
		if _, derr = c.q(ctx, "ALTER TABLE "+table+" ALTER INDEX "+dexQuoteIdent(dexMySQL, name)+" NOT IGNORED"); derr != nil {
			return derr
		}
	} else {
		was := c.one(ctx, "SELECT @@SESSION.optimizer_switch LIKE '%use_invisible_indexes=on%'")
		if _, derr = c.q(ctx, "SET SESSION optimizer_switch = 'use_invisible_indexes=on'"); derr != nil {
			return derr
		}
		if was == nil || dexStr(was[0]) != "1" {
			restore = append(restore, "SET SESSION optimizer_switch = 'use_invisible_indexes=off'")
		}
	}
	if s := c.one(ctx, "SELECT stat_value * @@innodb_page_size FROM mysql.innodb_index_stats WHERE database_name = "+dexQuoteLiteral(dexMySQL, t.Schema)+
		" AND table_name = "+dexQuoteLiteral(dexMySQL, t.Name)+" AND index_name = "+dexQuoteLiteral(dexMySQL, name)+" AND stat_name = 'size'"); s != nil {
		out["indexBytes"] = dexIntOr(s[0])
	}
	after, a, derr := c.plan(ctx, st, measured)
	if derr != nil {
		return derr
	}
	dexPutPlans(out, before, after, b, a, name, measured)
	if hold && v.Maria { // out of the other sessions' plans until it is kept
		if _, derr = c.q(ctx, "ALTER TABLE "+table+" ALTER INDEX "+dexQuoteIdent(dexMySQL, name)+" IGNORED"); derr != nil {
			return derr
		}
	}
	if hold {
		kept = true
		final := "idx_" + dexIndexName(t.Name, c.req.Columns)
		d, err := c.describe(ctx, t)
		for _, ix := range d.Indexes {
			if err == nil && strings.EqualFold(ix.Name, final) {
				final = final[:min(len(final), 58)] + "_" + randHex(2)
			}
		}
		x := &dexTriedIndex{t: c.t, table: table, name: name, final: final, maria: v.Maria, nolog: nolog}
		out["held"], out["name"], out["tried"], out["notLogged"] = true, x.final, c.a.dexTriedPut(x), nolog && topo.LogBin
	}
	return nil
}

// dropIndex removes the tried index, on a new connection when the first one is gone.
func (c *dexMConn) dropIndex(ctx context.Context, drop string, nolog bool) *dexError {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	gone := func(e *dexError) bool { return e == nil || e.Code == "1091" } // 1091: there is no such index
	_, derr := c.q(ctx, drop)
	if gone(derr) {
		return nil
	}
	if derr.Code != "" { // the server answered: a lock wait, which one more try may pass
		if _, derr = c.q(ctx, drop); gone(derr) {
			return nil
		}
	}
	ad, err := c.a.dexOpen(ctx, c.t)
	if err != nil {
		return derr
	}
	defer ad.Close()
	release, _, err := dexPinOnce(ctx, ad, c.req.Database)
	if err != nil {
		return derr
	}
	defer release()
	n := &dexMConn{a: c.a, t: c.t, ad: ad}
	if nolog {
		_, _ = n.q(ctx, "SET SESSION sql_log_bin = 0")
	}
	if _, e := n.q(ctx, drop); !gone(e) {
		return e
	}
	return nil
}
