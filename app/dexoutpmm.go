package main

// Database Explorer — a statement in PMM Query Analytics.
//
// PMM names a query by an id that depends on where it reads: performance_schema's DIGEST, a hash of
// the slow log's fingerprint, the queryid of pg_stat_statements or pg_stat_monitor. The server is
// asked where it can say; what decides is Query Analytics' own store, which has the ids it knows for
// a service with the text of each, and is read here the way the Explorer reads it anyway.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type dexOutPMMAnswer struct {
	Path      string `json:"path"` // under the PMM server's address
	HTTPSPort int    `json:"httpsPort,omitempty"`
	HTTPPort  int    `json:"httpPort,omitempty"`
	Service   string `json:"service"`
	QueryID   string `json:"queryId,omitempty"`
	Note      string `json:"note,omitempty"`
}

func (a *App) handleDexOutPMM(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var in struct {
		ConnectionID string `json:"connectionId"`
		SessionID    string `json:"sessionId"`
		Database     string `json:"database"`
		Statement    string `json:"statement"`
		AtMs         int64  `json:"atMs"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	t, server, err := a.dexOutTarget(ctx, in.SessionID, in.ConnectionID, "")
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	n, err := a.dexOutNodeOf(ctx, t, server)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"why": capitalize(err.Error()) + "."})
		return
	}
	out, err := a.dexOutPMM(ctx, n, in.Database, in.Statement, in.AtMs)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"why": capitalize(err.Error()) + "."})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"pmm": out})
}

// dexOutPMMOf is the PMM server that monitors a node, and the name its database is registered under.
func dexOutPMMOf(doc designDoc, n dexOutNode) (pmm, service string) {
	for _, d := range doc.Nodes {
		if d.ID != n.node {
			continue
		}
		pmm, service = d.PMMNodeID, d.Label
		if _, inst := aioSplitTarget(n.NodeID); inst != "" {
			service = d.Label + "-" + inst
		}
		if pmm == "" {
			pmm = frameByID(doc, d.FrameID).PMMNodeID
		}
	}
	return pmm, service
}

func (a *App) dexOutPMM(ctx context.Context, n dexOutNode, database, stmt string, atMs int64) (dexOutPMMAnswer, error) {
	var out dexOutPMMAnswer
	pmm, service := dexOutPMMOf(buildDoc(n.t.Stack), n)
	if pmm == "" {
		return out, fmt.Errorf("no PMM server monitors %s", n.Label)
	}
	dep, err := a.store.GetDeployment(n.StackID, pmm)
	if err != nil || dep.State != DeployRunning {
		return out, fmt.Errorf("the PMM server that monitors %s is not running", n.Label)
	}
	var cfg struct {
		HTTPSPort int `json:"httpsPort"`
		HTTPPort  int `json:"httpPort"`
	}
	_ = json.Unmarshal(dep.Config, &cfg)
	if cfg.HTTPSPort == 0 && cfg.HTTPPort == 0 {
		return out, fmt.Errorf("the PMM server's web page has no port on this machine")
	}
	out = dexOutPMMAnswer{HTTPSPort: cfg.HTTPSPort, HTTPPort: cfg.HTTPPort, Service: service}
	now := time.Now().UnixMilli()
	if atMs <= 0 || atMs > now {
		atMs = now
	}
	if strings.TrimSpace(stmt) != "" {
		own := a.dexOutQueryID(ctx, n, database, stmt)
		known, source, err := a.dexOutQAN(ctx, n.StackID, pmm, service, n.Engine, stmt, own)
		switch {
		case known != "":
			out.QueryID = known
		case err != nil:
			out.QueryID = own
			out.Note = "Query Analytics could not be asked which queries it has, so this one may not be there."
		case strings.Contains(source, "slowlog"):
			// Its ids are made from the log's text, not the server's digest.
			out.Note = "Query Analytics does not have this statement. It reads this server's slow log, so it has only statements that took longer than long_query_time" + a.dexOutLongQuery(ctx, n) + ". Its page opens on the service."
		case own != "":
			out.QueryID = own
			out.Note = "Query Analytics does not have this statement yet. It reads the server once a minute."
		default:
			out.Note = "Query Analytics does not have this statement, or not yet. Its page opens on the service."
		}
	}
	out.Path = dexOutQANPath(service, out.QueryID, atMs, now)
	return out, nil
}

// dexOutQANPath is the Query Analytics page of a service around a moment, on one query when its id is
// known.
func dexOutQANPath(service, id string, atMs, now int64) string {
	q := url.Values{"var-service_name": {service}, "from": {fmt.Sprint(atMs - 15*60_000)}, "to": {fmt.Sprint(atMs + 15*60_000)}}
	if atMs+15*60_000 > now {
		q.Set("to", "now")
	}
	if id != "" {
		q.Set("group_by", "queryid")
		q.Set("filter_by", id)
		q.Set("details_tab", "details")
	}
	return "/graph/d/pmm-qan/pmm-query-analytics?" + q.Encode()
}

var (
	dexOutParamRe = regexp.MustCompile(`\$\d+`)
	dexOutManyRe  = regexp.MustCompile(`\(\s*(?:\.\.\.|\?\+|\?\s*,\s*\.\.\.)\s*\)`)
	dexOutMoreRe  = regexp.MustCompile(`(\(\?\))\s*(?:/\*\s*,\s*\.\.\.\s*\*/|,\s*\.\.\.)`)
)

// dexOutShape is what a statement and its normalized form have in common: MySQL's DIGEST_TEXT writes
// a list of values as (...), the slow log's fingerprint as (?+), PostgreSQL a value as $1.
func dexOutShape(engine, s string) string {
	s = dexOutParamRe.ReplaceAllString(s, "?")
	s = dexOutManyRe.ReplaceAllString(s, "(?)")
	s = dexOutMoreRe.ReplaceAllString(s, "$1")
	return strings.ReplaceAll(dexDigest(engine, s), " ", "")
}

// dexOutQueryID is the id the server itself gives a statement, "" when it cannot say.
func (a *App) dexOutQueryID(ctx context.Context, n dexOutNode, database, stmt string) string {
	if n.Engine != dexMySQL && n.Engine != dexPostgres {
		return ""
	}
	ad, err := a.dexOpen(ctx, n.t)
	if err != nil {
		return ""
	}
	defer ad.Close()
	// PostgreSQL's extension counts every database's statements, and is made in postgres for PMM; the
	// statement's own database is where a person makes it.
	in := []string{database}
	if n.Engine == dexPostgres {
		in = []string{"", database}
	}
	for _, db := range in {
		r, err := dexReaderOn(ctx, ad, db)
		if err != nil {
			continue
		}
		id := dexOutServerID(ctx, r, n.Engine, database, stmt)
		r.Close()
		if id != "" {
			return id
		}
	}
	return ""
}

func dexOutServerID(ctx context.Context, r *dexReader, engine, database, stmt string) string {
	stmt = strings.TrimRight(strings.TrimSpace(stmt), "; \n\t")
	if engine == dexMySQL {
		if database != "" {
			_, _ = r.conn.ExecContext(ctx, "USE "+dexQuoteIdent(dexMySQL, database))
		}
		// 8.0 has the function PMM's performance_schema source gets its id from. Before that, and on
		// MariaDB, only a statement that ran has a digest.
		if v := r.val(ctx, "SELECT STATEMENT_DIGEST("+dexQuoteLiteral(dexMySQL, stmt)+")"); v != "" {
			return v
		}
		set, err := r.read(ctx, "SELECT DIGEST, DIGEST_TEXT FROM performance_schema.events_statements_summary_by_digest WHERE DIGEST IS NOT NULL AND LAST_SEEN > NOW() - INTERVAL 1 DAY ORDER BY LAST_SEEN DESC LIMIT 2000")
		if err != nil {
			return ""
		}
		return dexOutMatch(engine, stmt, set.Rows)
	}
	for _, q := range []string{ // PMM's two sources: only one of them is loaded for it
		"SELECT pgsm_query_id, query FROM pg_stat_monitor ORDER BY bucket_start_time DESC LIMIT 3000",
		"SELECT queryid, query FROM pg_stat_statements ORDER BY calls DESC LIMIT 5000",
	} {
		if set, err := r.read(ctx, q); err == nil {
			if id := dexOutMatch(engine, stmt, set.Rows); id != "" {
				return id
			}
		}
	}
	return ""
}

// dexOutMatch finds a statement among rows of an id and one or more texts of it.
func dexOutMatch(engine, stmt string, rows [][]any) string {
	want := dexOutShape(engine, stmt)
	for _, row := range rows {
		for _, v := range row[1:] {
			if s := dexLongText(v); s != "" && dexOutShape(engine, s) == want {
				return dexStr(row[0])
			}
		}
	}
	return ""
}

// dexOutQAN looks a statement up in Query Analytics' store: own when it is there, else the query of
// that service with the same text.
func (a *App) dexOutQAN(ctx context.Context, stackID int64, pmm, service, engine, stmt, own string) (id, source string, err error) {
	t, err := a.dexResolve(ctx, dexRef{StackID: stackID, Shape: dexShapePMMCH, Target: pmm}.String())
	if err != nil {
		return "", "", err
	}
	ad, err := a.dexOpen(ctx, t)
	if err != nil {
		return "", "", err
	}
	defer ad.Close()
	lit := func(s string) string { return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'" }
	res, err := ad.Query(ctx, dexQueryRequest{Database: dexPMMCHDatabase, Limit: 5000,
		SQL: "SELECT queryid, any(fingerprint) AS fingerprint, max(example) AS example, any(agent_type) AS source FROM metrics WHERE service_name = " + lit(service) +
			" AND period_start > now() - INTERVAL 7 DAY GROUP BY queryid ORDER BY max(period_start) DESC LIMIT 5000"})
	if err != nil {
		return "", "", err
	}
	if res.Error != nil {
		return "", "", res.Error
	}
	if len(res.Sets) == 0 {
		return "", "", nil
	}
	rows := res.Sets[0].Rows
	for i, row := range rows {
		source = dexStr(row[len(row)-1])
		rows[i] = row[:len(row)-1]
	}
	for _, row := range rows {
		if own != "" && strings.EqualFold(dexStr(row[0]), own) {
			return dexStr(row[0]), source, nil
		}
	}
	return dexOutMatch(engine, stmt, rows), source, nil
}

// dexOutLongQuery is the server's threshold for its slow log, as " (2 s here)".
func (a *App) dexOutLongQuery(ctx context.Context, n dexOutNode) string {
	ad, err := a.dexOpen(ctx, n.t)
	if err != nil {
		return ""
	}
	defer ad.Close()
	r, err := dexReaderOn(ctx, ad, "")
	if err != nil {
		return ""
	}
	defer r.Close()
	if f, err := strconv.ParseFloat(r.val(ctx, "SELECT @@global.long_query_time"), 64); err == nil {
		return " (" + strconv.FormatFloat(f, 'f', -1, 64) + " s here)"
	}
	return ""
}
