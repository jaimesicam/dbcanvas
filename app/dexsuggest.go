package main

// Database Explorer — what the editor completes from.
//
// One endpoint, asked for one thing at a time (what=tables, columns, …) when the cursor is
// somewhere that needs it. Every list has a ceiling and says when it was cut, and the page then
// asks again with what has been typed (q): a schema with ten thousand tables is never sent whole.
// The page keeps the answers per connection; nothing is kept here.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/bson"
)

func dexSuggestRoutes() []apiRoute {
	return []apiRoute{
		{Method: "GET", Path: "/api/dbexplorer/connections/{cid}/suggest", Group: gExplorer, Handler: m((*App).handleDexSuggest),
			Summary: "Names for the editor to complete: ?what=tables, columns, words, function, variables, variable (one, by q, with whether it can change), status, keys, commands or fields, with database, schema, table and q (what has been typed)."},
		{Method: "POST", Path: "/api/dbexplorer/connections/{cid}/pipeline", Group: gExplorer, ReadOnly: true, Handler: m((*App).handleDexPipeline),
			Summary: "Run a MongoDB aggregation one more stage at a time: {\"database\", \"command\": \"db.orders.aggregate([…])\"} returns the number of documents and a sample after each stage. Stages that write are not run."},
	}
}

// dexSuggestItem is one name. Detail is its type or signature; Info a sentence about it.
type dexSuggestItem struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"` // table view column keyword function variable status key command field
	Schema   string `json:"schema,omitempty"`
	Table    string `json:"table,omitempty"`
	Detail   string `json:"detail,omitempty"`
	Info     string `json:"info,omitempty"`
	Key      string `json:"key,omitempty"` // column: primary, unique, indexed
	Value    string `json:"value,omitempty"`
	Scope    string `json:"scope,omitempty"`   // variable
	Dynamic  string `json:"dynamic,omitempty"` // variable: yes, no, or why it is not known
	Reserved bool   `json:"reserved,omitempty"`
	Rows     *int64 `json:"rows,omitempty"`
	Bytes    *int64 `json:"bytes,omitempty"`
	// Valkey commands.
	Since      string   `json:"since,omitempty"`
	Complexity string   `json:"complexity,omitempty"`
	Group      string   `json:"group,omitempty"`
	Subs       []string `json:"subs,omitempty"`
}

type dexSuggestAsk struct {
	What, Database, Schema, Table, Q string
	Kind                             string // of the connection
}

const dexSuggestMax = 2000

func (a *App) handleDexSuggest(w http.ResponseWriter, r *http.Request) {
	a.dexWithConn(w, r, r.PathValue("cid"), 20, func(ctx context.Context, ad dexAdapter, t dexTarget) {
		q := r.URL.Query()
		ask := dexSuggestAsk{What: q.Get("what"), Database: q.Get("database"), Schema: q.Get("schema"), Table: q.Get("table"), Q: q.Get("q"), Kind: t.Conn.Kind}
		items, cut, err := dexSuggest(ctx, ad, t.Conn.Engine, ask)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"items": []dexSuggestItem{}, "error": dexAsDexError(t.Conn.Engine, err)})
			return
		}
		if items == nil {
			items = []dexSuggestItem{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "truncated": cut})
	})
}

func (a *App) handleDexPipeline(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Database string `json:"database"`
		Command  string `json:"command"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	a.dexWithConn(w, r, r.PathValue("cid"), 60, func(ctx context.Context, ad dexAdapter, t dexTarget) {
		mg, ok := ad.(*dexMongoAdapter)
		if !ok {
			writeErr(w, http.StatusBadRequest, "only MongoDB has pipelines")
			return
		}
		stages, err := mg.pipelineStages(ctx, strings.TrimSpace(in.Database), in.Command, 5)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": err})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"stages": stages})
	})
}

// dexSuggest answers one ask. A list the server cannot give is an empty one, not an error, where
// the editor has its own to fall back on (keywords).
func dexSuggest(ctx context.Context, ad dexAdapter, engine string, ask dexSuggestAsk) ([]dexSuggestItem, bool, error) {
	switch engine {
	case dexMySQL, dexPostgres, dexClickHouse:
		return dexSuggestSQL(ctx, ad, engine, ask)
	case dexValkey:
		return dexSuggestValkey(ctx, ad, ask)
	case dexMongoDB:
		if ask.What == "fields" && ask.Table != "" {
			return dexSuggestFields(ctx, ad, ask)
		}
		if ask.What == "tables" && ask.Database != "" {
			page, err := ad.ListObjects(ctx, ask.Database, "", "", "", ask.Q)
			if err != nil {
				return nil, false, err
			}
			var out []dexSuggestItem
			for _, n := range page.Nodes {
				if len(out) == dexSuggestMax {
					return out, true, nil
				}
				out = append(out, dexSuggestItem{Name: n.Name, Kind: n.Kind, Rows: n.Rows})
			}
			return out, false, nil
		}
	}
	return nil, false, nil
}

func dexSuggestSQL(ctx context.Context, ad dexAdapter, engine string, ask dexSuggestAsk) ([]dexSuggestItem, bool, error) {
	lit := func(s string) string { return dexQuoteLiteral(engine, s) }
	like := func(col string) string {
		if ask.Q == "" {
			return ""
		}
		esc := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(ask.Q)
		if engine == dexClickHouse { // no ESCAPE clause
			return fmt.Sprintf(" AND positionCaseInsensitive(%s, %s) > 0", col, lit(ask.Q))
		}
		return fmt.Sprintf(" AND lower(%s) LIKE %s ESCAPE '!'", col, lit("%"+strings.ToLower(esc)+"%"))
	}
	run := func(sql string) ([][]any, bool, error) {
		res, err := ad.Query(ctx, dexQueryRequest{SQL: sql, Database: ask.Database, Limit: dexMaxLimit, Tag: "dbcanvas-dex-suggest"})
		if err != nil {
			return nil, false, err
		}
		if res.Error != nil {
			return nil, false, res.Error
		}
		if len(res.Sets) == 0 {
			return nil, false, nil
		}
		return res.Sets[0].Rows, res.Sets[0].Truncated, nil
	}
	num := func(v any) *int64 {
		if n, ok := dexInt(v); ok && n >= 0 {
			return &n
		}
		return nil
	}
	var sql string
	switch ask.What {
	case "tables":
		switch engine {
		case dexMySQL:
			if ask.Database == "" {
				return nil, false, nil
			}
			sql = "SELECT TABLE_NAME, TABLE_TYPE, TABLE_ROWS, DATA_LENGTH + INDEX_LENGTH, TABLE_COMMENT, TABLE_SCHEMA FROM information_schema.TABLES WHERE TABLE_SCHEMA = " + lit(ask.Database) + like("TABLE_NAME") + " ORDER BY TABLE_NAME"
		case dexPostgres:
			where := "n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg\\_%'"
			if ask.Schema != "" {
				where = "n.nspname = " + lit(ask.Schema)
			}
			sql = `SELECT c.relname, CASE c.relkind WHEN 'v' THEN 'VIEW' WHEN 'm' THEN 'VIEW' ELSE 'TABLE' END, c.reltuples::bigint,
 CASE WHEN c.relkind IN ('r','m') THEN pg_total_relation_size(c.oid) END, obj_description(c.oid, 'pg_class'), n.nspname
 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE c.relkind IN ('r','p','v','m','f') AND ` + where + like("c.relname") + " ORDER BY n.nspname = 'public' DESC, 1"
		default:
			db := "currentDatabase()"
			if ask.Database != "" {
				db = lit(ask.Database)
			}
			sql = "SELECT name, if(engine LIKE '%View', 'VIEW', 'TABLE'), total_rows, total_bytes, comment, database FROM system.tables WHERE database = " + db + like("name") + " ORDER BY name"
		}
		rows, _, err := run(sql + " LIMIT " + strconv.Itoa(dexSuggestMax+1))
		var out []dexSuggestItem
		for _, r := range rows {
			if len(r) < 6 {
				continue
			}
			kind := "table"
			if strings.Contains(strings.ToUpper(dexStr(r[1])), "VIEW") {
				kind = "view"
			}
			info := dexStr(r[4])
			if info == "VIEW" { // MySQL's comment on every view
				info = ""
			}
			out = append(out, dexSuggestItem{Name: dexStr(r[0]), Kind: kind, Rows: num(r[2]), Bytes: num(r[3]), Info: info, Schema: dexStr(r[5])})
		}
		if len(out) > dexSuggestMax {
			return out[:dexSuggestMax], true, err
		}
		return out, false, err

	case "columns":
		if ask.Table == "" {
			return nil, false, nil
		}
		switch engine {
		case dexMySQL:
			db := "DATABASE()"
			if ask.Schema != "" {
				db = lit(ask.Schema)
			} else if ask.Database != "" {
				db = lit(ask.Database)
			}
			sql = "SELECT COLUMN_NAME, COLUMN_TYPE, IS_NULLABLE, COLUMN_KEY, COLUMN_COMMENT FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = " + db + " AND TABLE_NAME = " + lit(ask.Table) + " ORDER BY ORDINAL_POSITION"
		case dexPostgres:
			// The table as the statement would find it: by its schema, else along search_path.
			name := dexQuoteIdent(engine, ask.Table)
			if ask.Schema != "" {
				name = dexQuoteIdent(engine, ask.Schema) + "." + name
			}
			sql = `SELECT a.attname, format_type(a.atttypid, a.atttypmod), CASE WHEN a.attnotnull THEN 'NO' ELSE 'YES' END,
 (SELECT CASE WHEN bool_or(i.indisprimary) THEN 'PRI' WHEN bool_or(i.indisunique AND i.indnatts = 1) THEN 'UNI' WHEN count(*) > 0 THEN 'MUL' ELSE '' END FROM pg_index i WHERE i.indrelid = a.attrelid AND a.attnum = i.indkey[0]),
 col_description(a.attrelid, a.attnum)
 FROM pg_attribute a WHERE a.attrelid = to_regclass(` + lit(name) + `) AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum`
		default:
			db := "currentDatabase()"
			if ask.Schema != "" {
				db = lit(ask.Schema)
			} else if ask.Database != "" {
				db = lit(ask.Database)
			}
			sql = "SELECT name, type, if(type LIKE 'Nullable%', 'YES', 'NO'), if(is_in_primary_key, 'PRI', if(is_in_sorting_key, 'MUL', '')), comment FROM system.columns WHERE database = " + db + " AND table = " + lit(ask.Table) + " ORDER BY position"
		}
		rows, cut, err := run(sql)
		var out []dexSuggestItem
		for _, r := range rows {
			if len(r) < 5 {
				continue
			}
			it := dexSuggestItem{Name: dexStr(r[0]), Kind: "column", Table: ask.Table, Detail: dexStr(r[1]), Info: dexStr(r[4]),
				Key: map[string]string{"PRI": "primary key", "UNI": "unique", "MUL": "indexed"}[dexStr(r[3])]}
			if dexStr(r[2]) == "NO" {
				it.Detail += " not null"
			}
			out = append(out, it)
		}
		return out, cut, err

	case "words":
		return dexSuggestWords(engine, ask, run)
	case "function":
		return dexSuggestFunction(engine, ask, run)
	case "variables":
		return dexSuggestVariables(engine, run)
	case "variable":
		if engine != dexMySQL {
			return nil, false, nil
		}
		return []dexSuggestItem{dexSuggestVariable(strings.ToLower(ask.Q), ask.Kind, run)}, false, nil
	case "status":
		if engine != dexMySQL {
			return nil, false, nil
		}
		rows, cut, err := run("SHOW GLOBAL STATUS")
		var out []dexSuggestItem
		for _, r := range rows {
			if len(r) > 1 {
				out = append(out, dexSuggestItem{Name: dexStr(r[0]), Kind: "status", Value: dexCut(dexStr(r[1]), 80)})
			}
		}
		return out, cut, err
	}
	return nil, false, nil
}

type dexSuggestRun = func(string) ([][]any, bool, error)

// dexSuggestWords is the server's own keywords and functions, and the user's routines. The first
// source that answers is used: they differ by version, and the editor has a list of its own.
func dexSuggestWords(engine string, ask dexSuggestAsk, run dexSuggestRun) ([]dexSuggestItem, bool, error) {
	var out []dexSuggestItem
	seen := map[string]bool{}
	add := func(kind string, sqls ...string) {
		for _, sql := range sqls {
			rows, _, err := run(sql)
			if err != nil || len(rows) == 0 {
				continue
			}
			for _, r := range rows {
				it := dexSuggestItem{Name: dexStr(r[0]), Kind: kind}
				if it.Name == "" || seen[kind+strings.ToLower(it.Name)] {
					continue
				}
				seen[kind+strings.ToLower(it.Name)] = true
				if len(r) > 1 {
					if kind == "keyword" {
						it.Reserved = dexStr(r[1]) == "1"
					} else {
						it.Detail = dexCut(dexStr(r[1]), 300)
					}
				}
				out = append(out, it)
			}
			return
		}
	}
	switch engine {
	case dexMySQL:
		add("keyword", "SELECT WORD, RESERVED FROM information_schema.KEYWORDS", // MySQL 8.0
			"SELECT WORD FROM information_schema.KEYWORDS") // MariaDB 10.6
		add("function", "SELECT ROUTINE_NAME, CONCAT(ROUTINE_NAME, '(', COALESCE((SELECT GROUP_CONCAT(CONCAT(p.PARAMETER_NAME, ' ', p.DTD_IDENTIFIER) ORDER BY p.ORDINAL_POSITION SEPARATOR ', ') FROM information_schema.PARAMETERS p WHERE p.SPECIFIC_SCHEMA = r.ROUTINE_SCHEMA AND p.SPECIFIC_NAME = r.SPECIFIC_NAME AND p.ORDINAL_POSITION > 0), ''), ')') FROM information_schema.ROUTINES r WHERE r.ROUTINE_SCHEMA = "+dexQuoteLiteral(engine, ask.Database)+" ORDER BY 1 LIMIT 500")
		add("function", "SELECT FUNCTION FROM information_schema.SQL_FUNCTIONS", // MariaDB 10.6
			dexMySQLHelp+" ORDER BY t.name")
	case dexPostgres:
		add("keyword", "SELECT upper(word), CASE WHEN catcode IN ('R','T') THEN '1' ELSE '0' END FROM pg_get_keywords()")
		add("function", `SELECT p.proname, p.proname || '(' || pg_get_function_arguments(p.oid) || ') returns ' || pg_get_function_result(p.oid) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
 WHERE n.nspname NOT IN ('pg_catalog', 'information_schema') AND p.prokind IN ('f','a','w','p') AND p.prorettype <> 'trigger'::regtype ORDER BY 1 LIMIT 500`)
		// The server's own, without what exists only to serve a type, an index or an operator.
		add("function", `SELECT DISTINCT p.proname FROM pg_proc p WHERE p.pronamespace = 'pg_catalog'::regnamespace AND p.prokind IN ('f','a','w')
 AND NOT 'internal'::regtype = ANY(p.proargtypes) AND NOT 'cstring'::regtype = ANY(p.proargtypes) AND p.prorettype NOT IN ('internal'::regtype, 'cstring'::regtype, 'trigger'::regtype)
 AND NOT EXISTS (SELECT 1 FROM pg_operator o WHERE o.oprcode = p.oid) AND p.proname NOT LIKE '%\_ops' ORDER BY 1`)
	case dexClickHouse:
		add("keyword", "SELECT keyword FROM system.keywords")
		add("function", "SELECT name, syntax FROM system.functions ORDER BY name", "SELECT name FROM system.functions ORDER BY name")
	}
	return out, false, nil
}

// dexMySQLHelp reads the signature of a function out of the server's own help. An account that
// cannot read mysql.* gets none, and neither does a server whose help tables were not loaded.
const dexMySQLHelp = `SELECT t.name, SUBSTRING_INDEX(SUBSTRING(t.description, 9), '\n\n', 1), t.description FROM mysql.help_topic t JOIN mysql.help_category c ON c.help_category_id = t.help_category_id
 WHERE t.description LIKE 'Syntax:%' AND t.name REGEXP '^[A-Z][A-Z0-9_]*$' AND t.description LIKE CONCAT('%', t.name, '(%')
 AND (c.name LIKE '%Function%' OR c.name LIKE 'Geometry%' OR c.name = 'GTID')`

// dexSuggestFunction describes one function, for the hover.
func dexSuggestFunction(engine string, ask dexSuggestAsk, run dexSuggestRun) ([]dexSuggestItem, bool, error) {
	if ask.Q == "" {
		return nil, false, nil
	}
	var sql string
	switch engine {
	case dexMySQL:
		sql = dexMySQLHelp + " AND t.name = " + dexQuoteLiteral(engine, strings.ToUpper(ask.Q)) + " LIMIT 1"
	case dexPostgres:
		sql = `SELECT p.proname, p.proname || '(' || pg_get_function_arguments(p.oid) || ') returns ' || pg_get_function_result(p.oid), obj_description(p.oid, 'pg_proc')
 FROM pg_proc p WHERE p.prokind IN ('f','a','w') AND p.proname = ` + dexQuoteLiteral(engine, strings.ToLower(ask.Q)) + " ORDER BY p.pronargs LIMIT 6"
	default:
		sql = "SELECT name, syntax, description FROM system.functions WHERE lower(name) = " + dexQuoteLiteral(engine, strings.ToLower(ask.Q)) + " LIMIT 1"
	}
	rows, _, err := run(sql)
	if err != nil {
		return nil, false, nil
	}
	var out []dexSuggestItem
	for _, r := range rows {
		if len(r) < 3 {
			continue
		}
		info := strings.TrimSpace(dexStr(r[2]))
		if engine == dexMySQL { // Syntax:\n<signature>\n\n<what it does>\n\nURL: …
			if _, after, ok := strings.Cut(info, "\n\n"); ok {
				info = strings.Join(strings.Fields(strings.Split(after, "\n\n")[0]), " ")
			}
		}
		out = append(out, dexSuggestItem{Name: dexStr(r[0]), Kind: "function", Detail: strings.TrimSpace(dexStr(r[1])), Info: dexCut(info, 300)})
	}
	return out, false, nil
}

func dexSuggestVariables(engine string, run dexSuggestRun) ([]dexSuggestItem, bool, error) {
	var out []dexSuggestItem
	switch engine {
	case dexMySQL:
		// MariaDB describes its variables; MySQL lists names and values.
		rows, _, err := run("SELECT LOWER(VARIABLE_NAME), COALESCE(SESSION_VALUE, GLOBAL_VALUE), VARIABLE_SCOPE, READ_ONLY, VARIABLE_COMMENT FROM information_schema.SYSTEM_VARIABLES ORDER BY 1")
		if err == nil && len(rows) > 0 {
			for _, r := range rows {
				it := dexSuggestItem{Name: dexStr(r[0]), Kind: "variable", Value: dexStr(r[1]), Info: dexCut(dexStr(r[4]), 300),
					Scope:   map[string]string{"GLOBAL": "global", "SESSION": "global and session", "SESSION ONLY": "session"}[dexStr(r[2])],
					Dynamic: map[string]string{"YES": "no", "NO": "yes"}[dexStr(r[3])]}
				out = append(out, it)
			}
			break
		}
		rows, _, err = run("SHOW VARIABLES")
		if err != nil {
			return nil, false, err
		}
		names := func(sql string) map[string]bool {
			got := map[string]bool{}
			rs, _, _ := run(sql)
			for _, r := range rs {
				got[strings.ToLower(dexStr(r[0]))] = true
			}
			return got
		}
		global := names("SHOW GLOBAL VARIABLES")
		session := names("SELECT VARIABLE_NAME FROM performance_schema.variables_by_thread WHERE THREAD_ID = (SELECT THREAD_ID FROM performance_schema.threads WHERE PROCESSLIST_ID = CONNECTION_ID())")
		for _, r := range rows {
			it := dexSuggestItem{Name: strings.ToLower(dexStr(r[0])), Kind: "variable", Value: dexStr(r[1])}
			switch {
			case len(global) == 0:
			case !global[it.Name]:
				it.Scope = "session"
			case session[it.Name]:
				it.Scope = "global and session"
			case len(session) > 0:
				it.Scope = "global"
			}
			out = append(out, it)
		}
	case dexPostgres:
		rows, _, err := run("SELECT name, setting, unit, context, short_desc FROM pg_settings ORDER BY 1")
		if err != nil {
			return nil, false, err
		}
		for _, r := range rows {
			it := dexSuggestItem{Name: dexStr(r[0]), Kind: "variable", Value: dexStr(r[1]), Info: dexStr(r[4])}
			if u := dexStr(r[2]); u != "" {
				it.Value += " × " + u
				if u[0] < '0' || u[0] > '9' {
					it.Value = dexStr(r[1]) + " " + u
				}
			}
			switch dexStr(r[3]) {
			case "user", "superuser":
				it.Scope, it.Dynamic = "server, database, role and session", "yes"
			case "sighup":
				it.Scope, it.Dynamic = "server", "yes, on reload"
			case "postmaster":
				it.Scope, it.Dynamic = "server", "no, it needs a restart"
			case "internal":
				it.Scope, it.Dynamic = "server", "no, it is fixed"
			default:
				it.Scope, it.Dynamic = "server", "for new connections"
			}
			out = append(out, it)
		}
	default:
		rows, _, err := run("SELECT name, value, description FROM system.settings ORDER BY name")
		if err != nil {
			return nil, false, err
		}
		for _, r := range rows {
			out = append(out, dexSuggestItem{Name: dexStr(r[0]), Kind: "variable", Value: dexStr(r[1]), Info: dexCut(dexStr(r[2]), 200), Scope: "session", Dynamic: "yes"})
		}
	}
	for i := range out {
		if masked, n := coreMaskLines([]byte(out[i].Name + "=" + out[i].Value)); n > 0 && strings.ContainsAny(out[i].Value, "=:*") {
			out[i].Value = strings.TrimPrefix(string(masked), out[i].Name+"=")
		}
		out[i].Value = dexCut(out[i].Value, 200)
	}
	return out, false, nil
}

var (
	dexSuggestVarName  = regexp.MustCompile(`^[a-z0-9_]+(\.[a-z0-9_]+)?$`)
	dexSuggestVarFixed = regexp.MustCompile(`'([^']+)'`)
	dexSuggestVarFrom  = map[string]string{"COMPILED": "It has its default value.", "GLOBAL": "Set in a configuration file.", "SERVER": "Set in a configuration file.",
		"EXPLICIT": "Set in the file given with --defaults-file.", "EXTRA": "Set in the file given with --defaults-extra-file.", "USER": "Set in a user's configuration file.",
		"LOGIN": "Set in a login file.", "COMMAND_LINE": "Set on the server's command line.", "PERSISTED": "Set with SET PERSIST.", "DYNAMIC": "Changed since the server started."}
)

// dexSuggestVariable says whether a MySQL variable can change while the server runs, which no table
// of MySQL has. The server is asked with a SET that cannot take effect: it looks at every assignment
// before it makes any (sql_set_variables), refuses the first that names a read-only variable, and
// the last one here always does.
func dexSuggestVariable(name, kind string, run dexSuggestRun) dexSuggestItem {
	it := dexSuggestItem{Name: name, Kind: "variable"}
	switch {
	case !dexSuggestVarName.MatchString(name):
		it.Dynamic = "not known"
		return it
	case dexProxyKind(kind) == "proxysql": // it would read the SET itself, and tie the connection to one member
		it.Dynamic = "not known through ProxySQL: ask a member"
		return it
	}
	for _, scope := range []string{"GLOBAL", "SESSION"} {
		_, _, err := run("SET @@" + scope + "." + name + " = DEFAULT, @@GLOBAL.version = DEFAULT")
		e := dexAsDexError(dexMySQL, err)
		if err == nil || e == nil {
			break
		}
		if e.Code == "1228" && scope == "GLOBAL" { // a session's own variable
			continue
		}
		if m := dexSuggestVarFixed.FindStringSubmatch(e.Message); e.Code == "1238" && m != nil {
			switch {
			case strings.EqualFold(m[1], name):
				it.Dynamic = "no, it is set when the server starts"
				if scope == "SESSION" {
					it.Dynamic = "no, the server sets it"
				}
			case strings.EqualFold(m[1], "version"):
				it.Dynamic = "yes"
			}
		}
		break
	}
	if it.Dynamic == "" {
		it.Dynamic = "not known: this server does not say"
	}
	if rows, _, err := run("SELECT VARIABLE_SOURCE FROM performance_schema.variables_info WHERE VARIABLE_NAME = " + dexQuoteLiteral(dexMySQL, name)); err == nil && len(rows) > 0 {
		it.Info = dexSuggestVarFrom[dexStr(rows[0][0])]
	}
	return it
}

// ---------------------------------------------------------------- MongoDB fields

// dexSuggestFields is the fields seen in a sample of a collection, nested ones by their path.
func dexSuggestFields(ctx context.Context, ad dexAdapter, ask dexSuggestAsk) ([]dexSuggestItem, bool, error) {
	req := dexQueryRequest{Database: ask.Database, Limit: 50}
	req.Mongo.Collection, req.Mongo.Operation = ask.Table, "find"
	res, err := ad.Query(ctx, req)
	if err == nil && res.Error != nil {
		err = res.Error
	}
	if err != nil || len(res.Sets) == 0 {
		return nil, false, err
	}
	out := dexFieldPaths(res.Sets[0].Documents)
	if mg, ok := ad.(*dexMongoAdapter); ok {
		if cur, err := mg.client.Database(ask.Database).Collection(ask.Table).Indexes().List(ctx); err == nil {
			var specs []struct {
				Key    bson.D `bson:"key"`
				Unique bool   `bson:"unique"`
			}
			if cur.All(ctx, &specs) == nil {
				first := map[string]string{}
				for _, s := range specs {
					if len(s.Key) == 0 {
						continue
					}
					k := s.Key[0].Key
					if s.Unique && len(s.Key) == 1 || k == "_id" {
						first[k] = "unique"
					} else if first[k] == "" {
						first[k] = "indexed"
					}
				}
				for i := range out {
					out[i].Key = first[out[i].Name]
				}
			}
		}
	}
	return out, false, nil
}

const dexFieldMax = 500

func dexFieldPaths(docs []json.RawMessage) []dexSuggestItem {
	type seen struct {
		types map[string]bool
		in    int
	}
	got, order := map[string]*seen{}, []string{}
	var walk func(prefix string, v any, depth int, doc map[string]bool)
	walk = func(prefix string, v any, depth int, doc map[string]bool) {
		m, ok := v.(map[string]any)
		if !ok || depth > 4 {
			return
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			path := prefix + k
			s := got[path]
			if s == nil {
				if len(got) >= dexFieldMax {
					return
				}
				s = &seen{types: map[string]bool{}}
				got[path], order = s, append(order, path)
			}
			if !doc[path] {
				doc[path] = true
				s.in++
			}
			t := dexExtType(m[k])
			s.types[t] = true
			if t == "object" {
				walk(path+".", m[k], depth+1, doc)
			} else if arr, ok := m[k].([]any); ok {
				for i, e := range arr {
					if i == 5 {
						break
					}
					if dexExtType(e) == "object" {
						walk(path+".", e, depth+1, doc)
					}
				}
			}
		}
	}
	n := 0
	for _, raw := range docs {
		var v any
		if json.Unmarshal(raw, &v) == nil {
			n++
			walk("", v, 0, map[string]bool{})
		}
	}
	out := make([]dexSuggestItem, 0, len(order))
	for _, p := range order {
		var types []string
		for t := range got[p].types {
			types = append(types, t)
		}
		sort.Strings(types)
		out = append(out, dexSuggestItem{Name: p, Kind: "field", Detail: strings.Join(types, " or "), Info: fmt.Sprintf("in %d of %d documents sampled", got[p].in, n)})
	}
	return out
}

// dexExtType names a value of relaxed Extended JSON.
func dexExtType(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case bool:
		return "bool"
	case float64:
		return "number"
	case []any:
		return "array"
	case map[string]any:
		for k := range x {
			if t := map[string]string{"$oid": "ObjectId", "$date": "date", "$numberLong": "number", "$numberDouble": "number", "$numberDecimal": "decimal",
				"$binary": "binary", "$uuid": "UUID", "$timestamp": "timestamp", "$regularExpression": "regex", "$minKey": "minKey", "$maxKey": "maxKey"}[k]; t != "" {
				return t
			}
		}
	}
	return "object"
}

// ---------------------------------------------------------------- Valkey

func dexSuggestValkey(ctx context.Context, ad dexAdapter, ask dexSuggestAsk) ([]dexSuggestItem, bool, error) {
	v, ok := ad.(*dexValkeyAdapter)
	if !ok {
		return nil, false, nil
	}
	db, _ := strconv.Atoi(ask.Database)
	c, derr := v.conn(ctx, db)
	if derr != nil {
		return nil, false, derr
	}
	defer c.Close()
	switch ask.What {
	case "keys":
		return dexSuggestKeys(ctx, c, ask.Q)
	case "commands":
		return dexSuggestCommands(ctx, c)
	}
	return nil, false, nil
}

// dexSuggestKeys looks for key names with SCAN, for as long as a person waits for a list: 40
// rounds or half a second. cut says there may be more. SCAN answers for the server it is sent to
// only, so on a cluster's own connection every shard is asked, each for its part of the time.
func dexSuggestKeys(ctx context.Context, c *dexRESPConn, prefix string) ([]dexSuggestItem, bool, error) {
	const most = 50
	var out []dexSuggestItem
	cut := false
	err := dexVKEach(ctx, c, func(c *dexRESPConn, _, shards int) error {
		names, more, err := dexSuggestScan(ctx, c, prefix, most, time.Now().Add(500*time.Millisecond/time.Duration(shards)))
		if err != nil {
			return err
		}
		cut = cut || more
		for _, k := range names {
			it := dexSuggestItem{Name: k, Kind: "key"}
			if t, err := c.do(ctx, "TYPE", k); err == nil {
				it.Detail = t.text()
			}
			out = append(out, it)
		}
		return nil
	})
	if err != nil && len(out) == 0 {
		return nil, false, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	cut = cut || err != nil || len(out) > most // a shard that did not answer has keys as well
	if len(out) > most {
		out = out[:most]
	}
	if out == nil {
		out = []dexSuggestItem{}
	}
	return out, cut, nil
}

// dexSuggestScan is the names one server has, sorted, at most most of them.
func dexSuggestScan(ctx context.Context, c *dexRESPConn, prefix string, most int, until time.Time) (names []string, more bool, err error) {
	match := strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`, "]", `\]`).Replace(prefix) + "*"
	seen, cursor := map[string]bool{}, "0"
	for round := 0; round < 40 && len(seen) < most && (round == 0 || time.Now().Before(until)); round++ {
		r, err := c.do(ctx, "SCAN", cursor, "MATCH", match, "COUNT", "1000")
		if err != nil {
			return nil, false, err
		}
		if r.Kind == dexRESPError || len(r.Items) != 2 {
			return nil, false, dexValkeyError(r.text(), ctx)
		}
		for _, k := range r.Items[1].strs() {
			seen[k] = true
		}
		if cursor = r.Items[0].text(); cursor == "0" {
			break
		}
	}
	for k := range seen {
		names = append(names, k)
	}
	sort.Strings(names)
	if more = cursor != "0" || len(names) > most; len(names) > most {
		names = names[:most]
	}
	return names, more, nil
}

// dexSuggestCommands is the server's own command list: COMMAND DOCS (7.0) for what each takes and
// costs, and COMMAND INFO's names only on a server without it.
func dexSuggestCommands(ctx context.Context, c *dexRESPConn) ([]dexSuggestItem, bool, error) {
	r, err := c.do(ctx, "COMMAND", "DOCS")
	if err != nil {
		return nil, false, err
	}
	out := []dexSuggestItem{}
	if r.Kind == dexRESPError {
		if r, err = c.do(ctx, "COMMAND"); err != nil {
			return nil, false, err
		}
		for _, it := range r.Items {
			if len(it.Items) > 1 {
				d := dexSuggestItem{Name: strings.ToUpper(it.Items[0].text()), Kind: "command", Info: "This server does not document its commands (COMMAND DOCS came with 7.0)."}
				d.Detail = d.Name
				if n := it.Items[1].Int; n > 0 {
					d.Detail += fmt.Sprintf(" (%d arguments)", n-1)
				} else {
					d.Detail += fmt.Sprintf(" (%d arguments or more)", -n-1)
				}
				out = append(out, d)
			}
		}
	} else {
		var add func(v dexRESPValue)
		add = func(v dexRESPValue) {
			dexRESPEach(v, func(name string, doc dexRESPValue) {
				name = strings.ToUpper(strings.ReplaceAll(name, "|", " "))
				it := dexSuggestItem{Name: name, Kind: "command", Detail: name}
				dexRESPEach(doc, func(k string, x dexRESPValue) {
					switch k {
					case "summary":
						it.Info = x.text()
					case "since":
						it.Since = x.text()
					case "group":
						it.Group = x.text()
					case "complexity":
						it.Complexity = x.text()
					case "arguments":
						it.Detail = name + dexCommandArgs(x, " ")
					case "subcommands":
						dexRESPEach(x, func(sub string, _ dexRESPValue) {
							if _, s, ok := strings.Cut(sub, "|"); ok {
								it.Subs = append(it.Subs, strings.ToUpper(s))
							}
						})
						sort.Strings(it.Subs)
						add(x)
					}
				})
				out = append(out, it)
			})
		}
		add(r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, false, nil
}

// dexRESPEach walks a map, which RESP2 sends as a flat array.
func dexRESPEach(v dexRESPValue, f func(string, dexRESPValue)) {
	for _, p := range v.Pairs {
		f(p.Key.text(), p.Value)
	}
	for i := 0; i+1 < len(v.Items); i += 2 {
		f(v.Items[i].text(), v.Items[i+1])
	}
}

// dexCommandArgs writes a command's arguments the way the documentation does:
// key value [NX | XX] [GET] [EX seconds | PX milliseconds].
func dexCommandArgs(args dexRESPValue, sep string) string {
	var parts []string
	for _, a := range args.Items {
		var name, typ, token string
		var flags, sub dexRESPValue
		dexRESPEach(a, func(k string, x dexRESPValue) {
			switch k {
			case "name":
				name = x.text()
			case "type":
				typ = x.text()
			case "token":
				token = x.text()
			case "flags":
				flags = x
			case "arguments":
				sub = x
			}
		})
		optional, multiple, repeat := false, false, false
		for _, f := range flags.strs() {
			optional, multiple, repeat = optional || f == "optional", multiple || f == "multiple", repeat || f == "multiple_token"
		}
		s := name
		switch typ {
		case "pure-token":
			s, token = token, ""
		case "oneof":
			s = strings.TrimSpace(dexCommandArgs(sub, " | "))
			if !optional {
				s = "<" + s + ">"
			}
		case "block":
			s = strings.TrimSpace(dexCommandArgs(sub, " "))
		}
		if token != "" {
			s = strings.TrimSpace(token + " " + s)
			if token == `""` {
				s = name
			}
		}
		if multiple {
			again := s
			if token != "" && !repeat {
				again = strings.TrimSpace(strings.TrimPrefix(s, token))
			}
			s += " [" + again + " …]"
		}
		if optional {
			s = "[" + s + "]"
		}
		parts = append(parts, s)
	}
	if len(parts) == 0 {
		return ""
	}
	return " " + strings.Join(parts, sep)
}
