package main

// Database Explorer — a tried index that is kept. The index the plan was tried with is the one
// that stays: made visible and given its name, so nothing is built a second time. Until somebody
// chooses, it is there and hidden (MySQL, MariaDB), or in the tab's open transaction (PostgreSQL).
// One nobody chose for is dropped after ten minutes.

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	dexTriedPrefix = "dbcanvas_try_"
	dexTriedFor    = 10 * time.Minute
)

// dexTriedIndex is a hidden index that waits for Keep it or Drop it.
type dexTriedIndex struct {
	t     dexTarget
	table string // quoted, with its schema
	name  string
	final string
	maria bool
	nolog bool // built with sql_log_bin = 0, and so kept or dropped with it
	timer *time.Timer
}

var dexTriedIndexes = struct {
	sync.Mutex
	m map[string]*dexTriedIndex
}{m: map[string]*dexTriedIndex{}}

func dexTriedTake(id string) *dexTriedIndex {
	dexTriedIndexes.Lock()
	defer dexTriedIndexes.Unlock()
	x := dexTriedIndexes.m[id]
	if x != nil {
		x.timer.Stop()
		delete(dexTriedIndexes.m, id)
	}
	return x
}

func dexTriedHeld(name string) bool {
	dexTriedIndexes.Lock()
	defer dexTriedIndexes.Unlock()
	for _, x := range dexTriedIndexes.m {
		if x.name == name {
			return true
		}
	}
	return false
}

func (a *App) dexTriedPut(x *dexTriedIndex) string {
	id := randHex(8)
	dexTriedIndexes.Lock()
	defer dexTriedIndexes.Unlock()
	dexTriedIndexes.m[id] = x
	x.timer = time.AfterFunc(dexTriedFor, func() {
		if x := dexTriedTake(id); x != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			_ = a.dexTriedRun(ctx, x, x.dropSQL())
		}
	})
	return id
}

func (x *dexTriedIndex) dropSQL() []string {
	return []string{"ALTER TABLE " + x.table + " DROP INDEX " + dexQuoteIdent(dexMySQL, x.name)}
}

func (x *dexTriedIndex) keepSQL() []string {
	on := "VISIBLE"
	if x.maria {
		on = "NOT IGNORED"
	}
	f := dexQuoteIdent(dexMySQL, x.final)
	return []string{"ALTER TABLE " + x.table + " RENAME INDEX " + dexQuoteIdent(dexMySQL, x.name) + " TO " + f,
		"ALTER TABLE " + x.table + " ALTER INDEX " + f + " " + on}
}

// dexTriedRun runs statements on the index's server, on a connection of their own: the tab that
// tried it may have moved on.
func (a *App) dexTriedRun(ctx context.Context, x *dexTriedIndex, stmts []string) *dexError {
	ad, err := a.dexOpen(ctx, x.t)
	if err != nil {
		return dexAsDexError(dexMySQL, err)
	}
	defer ad.Close()
	release, _, err := dexPinOnce(ctx, ad, "")
	if err != nil {
		return dexAsDexError(dexMySQL, err)
	}
	defer release()
	c := &dexMConn{a: a, t: x.t, ad: ad}
	_, _ = c.q(ctx, "SET SESSION lock_wait_timeout = 10")
	if x.nolog {
		if _, derr := c.q(ctx, "SET SESSION sql_log_bin = 0"); derr != nil {
			return derr
		}
	}
	for _, s := range stmts {
		if _, derr := c.q(ctx, s); derr != nil && derr.Code != "1091" { // 1091: it is gone already
			return derr
		}
	}
	return nil
}

// ---------------------------------------------------------------- what it costs here

// dexIndexTopo is what an ALTER meets on this server.
type dexIndexTopo struct {
	Galera   bool `json:"galera,omitempty"`
	Group    int  `json:"group,omitempty"` // members of a Group Replication group
	Multi    bool `json:"multi,omitempty"` // a group whose members all take writes
	Replicas int  `json:"replicas,omitempty"`
	LogBin   bool `json:"logBin,omitempty"`
}

func (c *dexMConn) indexTopo(ctx context.Context) (t dexIndexTopo) {
	n := func(q string) int {
		if r := c.one(ctx, q); r != nil {
			return int(dexIntOr(r[len(r)-1]))
		}
		return 0
	}
	if c.t.Conn.Engine == dexPostgres {
		t.Replicas = n("SELECT count(*) FROM pg_stat_replication")
		return t
	}
	if r := c.one(ctx, "SHOW SESSION VARIABLES LIKE 'wsrep_on'"); r != nil {
		t.Galera = strings.EqualFold(dexStr(r[1]), "ON")
	}
	t.LogBin = n("SELECT @@GLOBAL.log_bin") == 1
	t.Replicas = n("SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE COMMAND LIKE 'Binlog Dump%'")
	if !t.Galera {
		t.Group = n("SELECT COUNT(*) FROM performance_schema.replication_group_members WHERE MEMBER_STATE = 'ONLINE'")
		t.Multi = t.Group > 0 && n("SELECT @@GLOBAL.group_replication_single_primary_mode") == 0
	}
	return t
}

// others: there are servers that would build the index after this one.
func (t dexIndexTopo) others() bool { return t.Group > 1 || t.Replicas > 0 }

// dexIndexCost says what building an index does on this server and the ones behind it.
func dexIndexCost(engine string, t dexIndexTopo, nolog bool) string {
	if engine == dexPostgres {
		if t.Replicas > 0 {
			return " " + dexPlural(int64(t.Replicas), "standby gets", "standbys get") + " the whole index through the write-ahead log, kept or not."
		}
		return ""
	}
	online := " Writes to the table go on, except for a moment at the start and the end."
	switch {
	case t.Galera:
		return " On this cluster an ALTER runs on every member at once, and writes to all of them wait while it does. That holds for making it visible and for dropping it too, which are short."
	case nolog && t.others():
		return online + " It is left out of the binary log, so only this server builds it."
	case nolog:
		return online + " It is left out of the binary log."
	case t.Group > 1:
		s := online + fmt.Sprintf(" The other %s of this group build it after this server has, and fall behind while they do.", dexPlural(int64(t.Group-1), "member", "members"))
		if t.Multi {
			s += " Do not change this table on another member meanwhile: the group does not notice such a conflict."
		}
		return s
	case t.Replicas > 0:
		return online + " " + dexPlural(int64(t.Replicas), "replica builds", "replicas build") + " it too, after this server has, and by default " + map[bool]string{true: "falls", false: "fall"}[t.Replicas == 1] + " behind while doing so."
	case t.LogBin:
		return online + " It is written to the binary log."
	}
	return online
}

// ---------------------------------------------------------------- HTTP

func dexIndexKeepRoutes() []apiRoute {
	return []apiRoute{
		{Method: "POST", Path: "/api/dbexplorer/index/keep", Group: gExplorer, Handler: m((*App).handleDexIndexKeep),
			Summary: "Keep an index that was tried with \"hold\": the one that was built is renamed and made visible ({\"tried\"}), or the PostgreSQL session's transaction is committed. With \"build\", create an index that was only described by HypoPG: {\"table\", \"tableSchema\", \"columns\"}."},
		{Method: "POST", Path: "/api/dbexplorer/index/drop", Group: gExplorer, Handler: m((*App).handleDexIndexDrop),
			Summary: "Drop an index that was tried with \"hold\", or one a try left behind ({\"table\", \"tableSchema\", \"index\"}, only names that begin with dbcanvas_try_)."},
	}
}

func (a *App) handleDexIndexKeep(w http.ResponseWriter, r *http.Request) {
	a.dexMeasureOn(w, r, 10*time.Minute, func(ctx context.Context, c *dexMConn) (map[string]any, []dexResultSet, *dexError) {
		e := c.t.Conn.Engine
		if derr := c.refuseRO(); derr != nil {
			return nil, nil, derr
		}
		if c.req.Tried != "" {
			x := dexTriedTake(c.req.Tried)
			if x == nil {
				return nil, nil, dexErrf(e, "this index is no longer waiting: it was dropped after ten minutes, or already kept")
			}
			c.queries = append(c.queries, x.keepSQL()...)
			if derr := a.dexTriedRun(ctx, x, x.keepSQL()); derr != nil {
				id := a.dexTriedPut(x) // still there, still to be chosen
				return map[string]any{"tried": id}, nil, derr
			}
			return map[string]any{"kept": x.final}, nil, nil
		}
		if e != dexPostgres {
			return nil, nil, dexErrf(e, "name the tried index")
		}
		if c.req.Build {
			return c.buildIndexPG(ctx)
		}
		return c.endTriedPG(ctx, "COMMIT", "kept")
	})
}

func (a *App) handleDexIndexDrop(w http.ResponseWriter, r *http.Request) {
	a.dexMeasureOn(w, r, time.Minute, func(ctx context.Context, c *dexMConn) (map[string]any, []dexResultSet, *dexError) {
		e := c.t.Conn.Engine
		if derr := c.refuseRO(); derr != nil {
			return nil, nil, derr
		}
		if c.req.Tried != "" {
			x := dexTriedTake(c.req.Tried)
			if x == nil {
				return map[string]any{"dropped": true}, nil, nil
			}
			c.queries = append(c.queries, x.dropSQL()...)
			if derr := a.dexTriedRun(ctx, x, x.dropSQL()); derr != nil {
				id := a.dexTriedPut(x)
				return map[string]any{"tried": id}, nil, derr
			}
			return map[string]any{"dropped": true}, nil, nil
		}
		if e == dexPostgres {
			return c.endTriedPG(ctx, "ROLLBACK", "dropped")
		}
		if !strings.HasPrefix(c.req.Index, dexTriedPrefix) {
			return nil, nil, dexErrf(e, "only an index a try left behind is dropped from here")
		}
		if c.inTx() {
			return nil, nil, dexErrf(e, "a transaction is open in this tab, and dropping an index would commit it")
		}
		x := &dexTriedIndex{t: c.t, table: dexQualified(e, dexTableRef{Schema: c.req.TSchema, Name: c.req.Table}), name: c.req.Index}
		c.queries = append(c.queries, x.dropSQL()...)
		if derr := a.dexTriedRun(ctx, x, x.dropSQL()); derr != nil {
			return nil, nil, derr
		}
		return map[string]any{"dropped": true}, nil, nil
	})
}

// endTriedPG ends the transaction a tried index waits in.
func (c *dexMConn) endTriedPG(ctx context.Context, end, word string) (map[string]any, []dexResultSet, *dexError) {
	if c.s == nil || c.s.triedIndex == "" || !c.inTx() {
		return nil, nil, dexErrf(dexPostgres, "no tried index is waiting in this tab: its transaction has ended, and the index went with it unless it was committed")
	}
	name := c.s.triedIndex
	if _, derr := c.q(ctx, end); derr != nil {
		return nil, nil, derr
	}
	c.s.triedIndex = ""
	out := map[string]any{word: true}
	if word == "kept" {
		out[word] = name
	}
	return out, []dexResultSet{{Statement: end}}, nil
}

// buildIndexPG makes the index HypoPG described, without blocking writes. This is its first and
// only build.
func (c *dexMConn) buildIndexPG(ctx context.Context) (map[string]any, []dexResultSet, *dexError) {
	if c.inTx() {
		return nil, nil, dexErrf(dexPostgres, "a transaction is open in this tab: commit or roll it back before building an index")
	}
	t := dexTableRef{Schema: c.req.TSchema, Name: c.req.Table}
	d, err := c.describe(ctx, t)
	if err != nil {
		return nil, nil, dexAsDexError(dexPostgres, err)
	}
	cols, derr := dexIndexColumns(dexPostgres, c.req.Columns, d)
	if derr != nil {
		return nil, nil, derr
	}
	name := c.freeIndexNamePG(ctx, t, "idx_"+dexIndexName(t.Name, c.req.Columns))
	stmt := "CREATE INDEX CONCURRENTLY " + dexQuoteIdent(dexPostgres, name) + " ON " + dexQualified(dexPostgres, t) + " (" + cols + ")"
	start := time.Now()
	if _, derr := c.q(ctx, stmt); derr != nil {
		// A concurrent build that failed leaves an index that is maintained and never used.
		_, _ = c.q(context.WithoutCancel(ctx), "DROP INDEX CONCURRENTLY IF EXISTS "+dexQualified(dexPostgres, dexTableRef{Schema: t.Schema, Name: name}))
		return nil, nil, derr
	}
	return map[string]any{"kept": name, "buildMs": float64(time.Since(start).Microseconds()) / 1000}, nil, nil
}

func (c *dexMConn) freeIndexNamePG(ctx context.Context, t dexTableRef, name string) string {
	r := c.one(ctx, "SELECT to_regclass("+dexQuoteLiteral(dexPostgres, dexQualified(dexPostgres, dexTableRef{Schema: t.Schema, Name: name}))+") IS NULL")
	if r != nil {
		if free, _ := dexBool(r[0]); !free {
			return name[:min(len(name), 57)] + "_" + randHex(2)
		}
	}
	return name
}

// dexTriedLeft are the indexes a try left behind: DBCanvas was stopped while one waited, or its
// server could not be reached to drop it.
func dexTriedLeft(refs []dexTableRef, details []dexObjectDetail) []map[string]string {
	out := []map[string]string{}
	for i, d := range details {
		for _, ix := range d.Indexes {
			if strings.HasPrefix(ix.Name, dexTriedPrefix) && !dexTriedHeld(ix.Name) {
				out = append(out, map[string]string{"schema": refs[i].Schema, "table": refs[i].Name, "index": ix.Name})
			}
		}
	}
	return out
}
