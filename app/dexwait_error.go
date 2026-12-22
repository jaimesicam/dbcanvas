package main

// Database Explorer — what is known about an error (ErrorHelp, under the error in the page).
//
// The error itself is shown as the server gave it. This adds what the server still knows about it
// a moment later: the deadlock behind it, the session that held the lock, the row that is already
// there, the figures behind "too many" and "full". What cannot be found is said, not guessed.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type dexErrorRequest struct {
	SessionID    string   `json:"sessionId"`
	ConnectionID string   `json:"connectionId"`
	Database     string   `json:"database"`
	Statement    string   `json:"statement"`
	Error        dexError `json:"error"`
	// Past: it was met in a Query Runner run and not in this session.
	Past bool `json:"past"`
}

type dexErrRows struct {
	Title   string      `json:"title"`
	Columns []dexColumn `json:"columns"`
	Rows    [][]any     `json:"rows"`
	SQL     string      `json:"sql"`
}

type dexErrorHelp struct {
	Title    string          `json:"title,omitempty"`
	Points   []string        `json:"points"`
	Deadlock *deadlockInfo   `json:"deadlock,omitempty"`
	You      string          `json:"you,omitempty"` // this session's id in the deadlock
	Wait     *dexWaitSummary `json:"wait,omitempty"`
	Rows     *dexErrRows     `json:"rows,omitempty"`
	Figures  []dexProp       `json:"figures,omitempty"`
	Position int             `json:"position,omitempty"` // 1-based, where the server gave only the text
	Queries  []string        `json:"queries,omitempty"`
	Page     string          `json:"page,omitempty"` // the page to look further: activity, schema, or node (the node in its stack)

	lost bool // a write that lost to another cluster member (dexoutcert.go)
}

func (h *dexErrorHelp) say(f string, args ...any) {
	h.Points = append(h.Points, fmt.Sprintf(f, args...))
}
func (h *dexErrorHelp) empty() bool {
	return len(h.Points) == 0 && h.Deadlock == nil && h.Wait == nil && h.Rows == nil && len(h.Figures) == 0 && h.Position == 0
}

func (a *App) handleDexErrorHelp(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var in dexErrorRequest
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	h, err := a.dexErrorHelp(ctx, in)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
		return
	}
	if h.empty() {
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	if h.Points == nil {
		h.Points = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"help": h})
}

func (a *App) dexErrorHelp(ctx context.Context, in dexErrorRequest) (*dexErrorHelp, error) {
	h := &dexErrorHelp{}
	var s *dexSession
	var ad dexAdapter
	var err error
	id, server := "", ""
	if in.SessionID != "" {
		if s, err = dexSessionGet(in.SessionID); err != nil {
			return nil, err
		}
		s.mu.Lock()
		if s.Target.proxy() != "proxysql" { // there it is the proxy's own id
			id = s.serverID
		}
		if w := s.watch; w != nil && w.ended {
			id, server = firstNonEmpty(w.id, id), w.server
			if w.wait != nil {
				h.Wait = w.summary(w.waitAt)
			}
		}
		if in.Database == "" {
			for _, c := range s.changes {
				if c.Kind == "use" {
					in.Database = c.Name
				}
			}
		}
		s.mu.Unlock()
		// The summary the result carries counts to the end of the statement; the page has it.
	}
	need := dexErrorKind(in.Error)
	if in.Past && (need == "wait" || need == "deadlock") {
		h.say("The run's own evidence, on its page in the Query Runner, has who waited for whom at that moment, where it was recorded.")
	} else if need == "wait" && h.Wait == nil {
		h.say("Nobody saw who held the lock: the wait was shorter than the time between two looks, or the server could not be watched.")
		h.Page = "activity"
	}
	if need == "" || need == "wait" {
		return h, nil
	}
	var at dexTarget // whose node has the figures and the logs
	if need != "syntax" {
		if s != nil {
			at = s.Target
			if server == "" {
				s.mu.Lock()
				server = s.server
				s.mu.Unlock()
			}
		} else if at, err = a.dexResolve(ctx, in.ConnectionID); err != nil {
			return nil, err
		}
		if s != nil && need == "access" {
			ad, err = a.dexSessionPeer(ctx, s) // what the session's own account may do
		} else if s != nil && s.Target.proxy() != "proxysql" {
			ad, err = a.dexSessionSide(ctx, s)
		} else {
			if ad, err = a.dexOpenServer(ctx, at, server); err == nil {
				defer ad.Close()
			}
		}
		if err != nil && (need == "disk" || need == "memory") { // the node still can be
			a.dexOutNodeFigures(ctx, h, at, server, need)
			return h, nil
		}
		if err != nil {
			return nil, fmt.Errorf("the server could not be asked about this error: %w", err)
		}
	}
	switch ad := ad.(type) {
	case nil:
		dexHelpSyntax(h, in)
	case *dexMySQLAdapter, *dexPGAdapter:
		r, err := dexReaderOn(ctx, ad, in.Database)
		if err != nil {
			return nil, err
		}
		defer r.Close()
		switch {
		case in.Error.Engine == dexPostgres && need == "access":
			role := ""
			if s != nil {
				role = dexSessRole(s)
			}
			dexHelpAccessPG(ctx, h, r, in, role)
		case in.Error.Engine == dexPostgres:
			dexHelpPG(ctx, h, r, need, in, id)
		default:
			dexHelpMySQL(ctx, h, r, need, in, id)
			if h.lost {
				a.dexOutConflict(ctx, h, r, at, server, in, id)
			}
		}
	case *dexMongoAdapter:
		dexHelpMongo(ctx, h, ad, need, in)
	case *dexValkeyAdapter:
		if need != "access" {
			dexHelpValkey(ctx, h, ad, need)
			break
		}
		// The rules of an account are read by another that may: the usual one of the connection.
		watch := ad
		if s != nil {
			if x, err := a.dexSessionSide(ctx, s); err == nil {
				watch = x.(*dexValkeyAdapter)
			}
		}
		dexHelpAccessValkey(ctx, h, watch, ad, in, id)
	}
	if need == "disk" || need == "memory" {
		a.dexOutNodeFigures(ctx, h, at, server, need)
	}
	return h, nil
}

// dexErrorKind says what to look for. "" is an error the server's own words are enough for.
func dexErrorKind(e dexError) string {
	switch e.Code {
	case "DBX_TIMEOUT":
		return "" // the wait, when there was one, is already there
	}
	switch e.Engine {
	case dexMySQL:
		switch e.Code {
		case "1213", "3101":
			return "deadlock"
		case "1205", "3572":
			return "wait"
		case "1062", "1586":
			return "duplicate"
		case "1452", "1216":
			return "parent"
		case "1451", "1217":
			return "child"
		case "1064", "1149":
			return "syntax"
		case "1290", "1792", "1836", "3100":
			return "readonly"
		case "1044", "1045", "1142", "1143", "1227", "1370", "1410":
			return "access"
		case "1040", "1203", "1226":
			return "connections"
		case "3", "1021", "1026", "1030", "1114", "3675":
			return "disk"
		case "5", "1037", "1038", "1041", "1135":
			return "memory"
		}
	case dexPostgres:
		switch e.SQLState {
		case "40P01":
			return "deadlock"
		case "55P03":
			return "wait"
		case "23505":
			return "duplicate"
		case "23503":
			return "child" // the detail says which side
		case "25006":
			return "readonly"
		case "42501":
			return "access"
		case "53300":
			return "connections"
		case "53100":
			return "disk"
		case "53200":
			return "memory"
		}
	case dexMongoDB:
		switch e.Code {
		case "11000":
			return "duplicate"
		case "13":
			return "access"
		case "10107", "13435", "11602":
			return "readonly"
		case "112":
			return "conflict"
		case "14031":
			return "disk"
		case "146", "292":
			return "memory"
		}
	case dexValkey:
		switch e.Name {
		case "READONLY":
			return "readonly"
		case "OOM":
			return "memory"
		case "MISCONF":
			return "disk"
		case "NOPERM", "NOAUTH":
			return "access"
		}
	}
	return ""
}

// ---------------------------------------------------------------- syntax

var dexNearRe = regexp.MustCompile(`(?s)near '(.*)' at line (\d+)$`)

// dexHelpSyntax finds the place MySQL means by "near '…' at line N". Its text is the rest of the
// statement from there, cut at 80 characters.
func dexHelpSyntax(h *dexErrorHelp, in dexErrorRequest) {
	m := dexNearRe.FindStringSubmatch(in.Error.Message)
	if m == nil {
		return
	}
	near := strings.TrimSpace(strings.SplitN(m[1], "\n/* dbcanvas-dex-", 2)[0])
	if near == "" {
		h.say("The statement ends too early: the server read to its end and still expected more.")
		h.Position = len([]rune(strings.TrimRight(in.Statement, " \t\r\n;"))) + 1
		return
	}
	if strings.Count(in.Statement, near) != 1 {
		return // more than one place fits, and the line is the statement's own, not the editor's
	}
	h.Position = len([]rune(in.Statement[:strings.Index(in.Statement, near)])) + 1
}

// ---------------------------------------------------------------- MySQL

var (
	dexDupRe    = regexp.MustCompile(`(?s)Duplicate entry '(.*)' for key '([^']+)'`)
	dexFKRe     = regexp.MustCompile("(?s)a foreign key constraint fails \\(`([^`]+)`\\.`([^`]+)`, CONSTRAINT `([^`]+)` FOREIGN KEY \\((.+?)\\) REFERENCES (?:`([^`]+)`\\.)?`([^`]+)` \\((.+?)\\)")
	dexTargetRe = regexp.MustCompile("(?is)^\\s*(?:INSERT|REPLACE|UPDATE|DELETE)\\s+(?:(?:LOW_PRIORITY|DELAYED|HIGH_PRIORITY|QUICK|IGNORE)\\s+)*(?:INTO\\s+|FROM\\s+|ONLY\\s+)?((?:[`\"\\w$]+\\s*\\.\\s*)?[`\"\\w$]+)")
	dexHashRe   = regexp.MustCompile(`(?i)\s+IDENTIFIED\s+(WITH|BY|VIA)\s.*$`)
	dexHexRowRe = regexp.MustCompile(`(?m)^\s*0: len \d+; hex ([0-9a-f]+);`)
)

// dexStmtTable is the table a statement writes to, for a server whose error does not name it.
func dexStmtTable(stmt, db string) (schema, table string) {
	m := dexTargetRe.FindStringSubmatch(dexStripLeadingComments(stmt))
	if m == nil {
		return "", ""
	}
	name := strings.NewReplacer("`", "", `"`, "", " ", "").Replace(m[1])
	if s, t, ok := strings.Cut(name, "."); ok {
		return s, t
	}
	return db, name
}

func dexHelpMySQL(ctx context.Context, h *dexErrorHelp, r *dexReader, need string, in dexErrorRequest, id string) {
	q := func(s string) string { return dexQuoteIdent(dexMySQL, s) }
	lit := func(s string) string { return dexQuoteLiteral(dexMySQL, s) }
	switch need {
	case "deadlock":
		h.Queries = []string{lockReadMyInnoDB}
		status := dexInnodbStatus(ctx, r)
		d := parseDeadlock(status)
		if d != nil {
			for i := range d.Txs {
				d.Txs[i].Statement = dexShownStmt(d.Txs[i].Statement)
				if d.Txs[i].Thread == id {
					h.You = id
				}
			}
			d.Raw = dexShownStmt(d.Raw)
		}
		if d != nil && (h.You != "" || id == "") {
			h.Title, h.Deadlock = "The latest deadlock on this server", d
			return
		}
		if wsrep := r.one(ctx, "SHOW GLOBAL STATUS LIKE 'wsrep_local_cert_failures'"); len(wsrep) == 2 {
			h.Title = "Another member wrote the same rows first"
			h.say("On this cluster the same error is returned when a write on another member to the same rows wins. InnoDB records no deadlock for it. Run the transaction again.")
			h.Figures = append(h.Figures, dexProp{Label: "Writes that lost at commit", Value: wsrep[1]})
			if b := r.one(ctx, "SHOW GLOBAL STATUS LIKE 'wsrep_local_bf_aborts'"); len(b) == 2 {
				h.Figures = append(h.Figures, dexProp{Label: "Transactions ended by another member's write", Value: b[1]})
			}
			h.lost = true
			return
		}
		h.say("The server keeps only its latest deadlock, and this session is not in it.")
	case "duplicate":
		m := dexDupRe.FindStringSubmatch(in.Error.Message)
		if m == nil {
			return
		}
		schema, table := dexStmtTable(in.Statement, in.Database)
		key := m[2]
		if i := strings.LastIndexByte(key, '.'); i >= 0 { // 8.0 names the table
			if table == "" || !strings.EqualFold(table, key[:i]) {
				table = key[:i]
			}
			key = key[i+1:]
		}
		if schema == "" || table == "" {
			h.say("The table is not known, so the row that is already there was not looked up.")
			return
		}
		set, err := r.read(ctx, fmt.Sprintf("SELECT COLUMN_NAME FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = %s AND TABLE_NAME = %s AND INDEX_NAME = %s ORDER BY SEQ_IN_INDEX", lit(schema), lit(table), lit(key)))
		if err != nil {
			return
		}
		var cols []string
		for _, row := range set.Rows {
			cols = append(cols, dexStr(row[0]))
		}
		dexHelpDuplicate(ctx, h, r, dexMySQL, q(schema)+"."+q(table), table, cols, dexSplitKey(m[1], "-", len(cols)))
	case "parent", "child":
		m := dexFKRe.FindStringSubmatch(in.Error.Message)
		if m == nil {
			h.say("The server does not name the constraint to this account.")
			return
		}
		child, parent := q(m[1])+"."+q(m[2]), q(firstNonEmpty(m[5], m[1]))+"."+q(m[6])
		col, ref := strings.Trim(m[4], "`"), strings.Trim(m[7], "`")
		single := !strings.Contains(m[4], ",")
		val := ""
		if single {
			val = dexFKValue(ctx, r, m[1], m[2], col, id)
		}
		if need == "parent" {
			h.Title = "The row it points to is missing"
			if val != "" {
				h.say("%s.%s = %s has no row in %s with %s = %s.", m[2], col, val, m[6], ref, val)
				h.Queries = []string{fmt.Sprintf("SELECT * FROM %s WHERE %s = %s", parent, q(ref), lit(val))}
			} else {
				h.say("%s (%s) has to match a row in %s (%s). Which value is missing is not known.", m[2], dexNoTicks(m[4]), m[6], dexNoTicks(m[7]))
			}
			return
		}
		h.Title = "Other rows still point to this one"
		h.say("Rows in %s (%s) refer to %s (%s).", m[2], dexNoTicks(m[4]), m[6], dexNoTicks(m[7]))
		if val != "" {
			dexHelpRows(ctx, h, r, "Rows in "+m[2]+" that refer to "+ref+" = "+val,
				fmt.Sprintf("SELECT * FROM %s WHERE %s = %s LIMIT 5", child, q(col), lit(val)))
		}
	case "readonly":
		h.Title = "This server takes no writes"
		x := r.one(ctx, "SELECT @@hostname, @@global.read_only")
		if len(x) == 2 {
			h.Figures = append(h.Figures, dexProp{Label: "This server", Value: x[0]}, dexProp{Label: "read_only", Value: x[1]})
		}
		if v := r.val(ctx, "SELECT @@global.super_read_only"); v != "" {
			h.Figures = append(h.Figures, dexProp{Label: "super_read_only", Value: v})
		}
		if p := r.val(ctx, "SELECT CONCAT(MEMBER_HOST, ':', MEMBER_PORT) FROM performance_schema.replication_group_members WHERE MEMBER_ROLE = 'PRIMARY'"); p != "" {
			h.say("Writes go to the group's primary, %s.", p)
			return
		}
		for _, st := range []string{"SHOW REPLICA STATUS", "SHOW SLAVE STATUS"} {
			set, err := r.read(ctx, st)
			if err != nil || len(set.Rows) == 0 {
				continue
			}
			for i, c := range set.Columns {
				if c.Name == "Source_Host" || c.Name == "Master_Host" {
					h.say("It is a replica: writes go to its source, %s.", dexStr(set.Rows[0][i]))
				}
			}
			return
		}
		h.say("It replicates from nobody, so the setting was made here.")
	case "access":
		h.Title = "What this account may do"
		h.Queries, h.Page = []string{"SHOW GRANTS"}, "schema"
		set, err := r.read(ctx, "SHOW GRANTS")
		if err != nil {
			return
		}
		schema, _ := dexStmtTable(in.Statement, in.Database)
		n := 0
		for _, row := range set.Rows {
			g := dexHashRe.ReplaceAllString(dexStr(row[0]), "") // MariaDB and 5.7 put the password hash here
			if n < 8 && (strings.Contains(g, " ON *.*") || strings.Contains(g, "`"+schema+"`") || !strings.Contains(g, " ON ")) {
				h.say("%s", dexMaskText("", g))
				n++
			}
		}
		if n == 0 {
			h.say("The account has no grant on %s.", firstNonEmpty(schema, "this database"))
		}
	case "connections":
		h.Title, h.Page = "Connections on this server", "activity"
		dexHelpVars(ctx, h, r, "max_connections", "max_user_connections")
		dexHelpStatus(ctx, h, r, "Threads_connected", "Threads_running", "Max_used_connections", "Connection_errors_max_connections")
	case "disk":
		h.Title = "Where the server writes"
		dexHelpVars(ctx, h, r, "datadir", "tmpdir", "innodb_data_file_path", "innodb_temp_data_file_path", "max_heap_table_size", "tmp_table_size", "binlog_expire_logs_seconds")
	case "memory":
		h.Title = "Memory settings of this server"
		dexHelpVars(ctx, h, r, "innodb_buffer_pool_size", "sort_buffer_size", "join_buffer_size", "read_rnd_buffer_size", "tmp_table_size", "max_connections")
		if v := r.val(ctx, "SELECT CURRENT_NUMBER_OF_BYTES_USED FROM performance_schema.memory_summary_global_by_event_name ORDER BY 1 DESC LIMIT 1"); v != "" {
			h.Figures = append(h.Figures, dexProp{Label: "Largest single use of memory", Value: byteSizeLabel(dexIntText(v))})
		}
	}
}

func dexNoTicks(cols string) string { return strings.ReplaceAll(cols, "`", "") }

func dexInnodbStatus(ctx context.Context, r *dexReader) string {
	set, err := r.read(ctx, lockReadMyInnoDB)
	if err != nil || len(set.Rows) == 0 {
		return ""
	}
	return dexLongText(set.Rows[0][len(set.Rows[0])-1])
}

// dexFKValue is the key value of the latest foreign key error, when that error is this session's.
// The message names the constraint only; InnoDB's report has the key, first in the tuple.
func dexFKValue(ctx context.Context, r *dexReader, schema, table, col, id string) string {
	for _, sec := range qrSplitInnodbStatus(dexInnodbStatus(ctx, r)) {
		if sec.Name != "LATEST FOREIGN KEY ERROR" {
			continue
		}
		if m := dlThreadRe.FindStringSubmatch(sec.Text); id != "" && (m == nil || m[1] != id) {
			return ""
		}
		key, ok := strings.CutPrefix(lockedKey(sec.Text), "key ")
		if !ok {
			return ""
		}
		// lockedKey reads a signed integer; an unsigned one is stored as it is.
		typ := r.val(ctx, fmt.Sprintf("SELECT COLUMN_TYPE FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = %s AND TABLE_NAME = %s AND COLUMN_NAME = %s",
			dexQuoteLiteral(dexMySQL, schema), dexQuoteLiteral(dexMySQL, table), dexQuoteLiteral(dexMySQL, col)))
		if m := dexHexRowRe.FindStringSubmatch(sec.Text); m != nil && strings.Contains(typ, "unsigned") {
			if n, err := strconv.ParseUint(m[1], 16, 64); err == nil {
				return strconv.FormatUint(n, 10)
			}
		}
		return strings.Trim(key, "'")
	}
	return ""
}

// dexSplitKey splits the values of a key the server joined with sep. nil when the number does not
// come out right: a value has the separator in it.
func dexSplitKey(entry, sep string, n int) []string {
	if n == 1 {
		return []string{entry}
	}
	if p := strings.Split(entry, sep); len(p) == n {
		return p
	}
	return nil
}

func dexHelpDuplicate(ctx context.Context, h *dexErrorHelp, r *dexReader, engine, full, table string, cols, vals []string) {
	if len(cols) == 0 || len(vals) != len(cols) {
		h.say("The row that is already there was not looked up: its key cannot be told apart from the message.")
		return
	}
	var cond, shown []string
	for i, c := range cols {
		cond = append(cond, dexQuoteIdent(engine, c)+" = "+dexQuoteLiteral(engine, vals[i]))
		shown = append(shown, c+" = "+vals[i])
	}
	h.Title = "The row that is already there"
	if !dexHelpRows(ctx, h, r, table+" with "+strings.Join(shown, " and "), "SELECT * FROM "+full+" WHERE "+strings.Join(cond, " AND ")+" LIMIT 1") {
		h.Title = ""
		h.say("No committed row in %s has %s now. It was written by this same statement or transaction, by one that has not committed, or it has been deleted since.", table, strings.Join(shown, " and "))
	}
}

func dexHelpRows(ctx context.Context, h *dexErrorHelp, r *dexReader, title, stmt string) bool {
	set, err := r.read(ctx, stmt)
	if err != nil || len(set.Rows) == 0 {
		return false
	}
	h.Rows = &dexErrRows{Title: title, Columns: set.Columns, Rows: set.Rows, SQL: stmt}
	return true
}

func dexHelpVars(ctx context.Context, h *dexErrorHelp, r *dexReader, names ...string) {
	dexHelpShow(ctx, h, r, "SHOW GLOBAL VARIABLES", names)
}

func dexHelpStatus(ctx context.Context, h *dexErrorHelp, r *dexReader, names ...string) {
	dexHelpShow(ctx, h, r, "SHOW GLOBAL STATUS", names)
}

func dexHelpShow(ctx context.Context, h *dexErrorHelp, r *dexReader, show string, names []string) {
	set, err := r.read(ctx, show+" WHERE Variable_name IN ('"+strings.Join(names, "','")+"')")
	if err != nil {
		return
	}
	for _, row := range set.Rows {
		v := dexStr(row[1])
		if n := dexIntText(v); strings.HasSuffix(dexStr(row[0]), "_size") && n > 0 {
			v = byteSizeLabel(n)
		}
		h.Figures = append(h.Figures, dexProp{Label: dexStr(row[0]), Value: v})
	}
}

// ---------------------------------------------------------------- PostgreSQL

var (
	dexPGKeyRe   = regexp.MustCompile(`(?s)Key \((.+?)\)=\((.*)\) (already exists|is not present in table "(.+?)"|is still referenced from table "(.+?)"|conflicts with)`)
	dexPGConstRe = regexp.MustCompile(`constraint "([^"]+)"`)
)

func dexHelpPG(ctx context.Context, h *dexErrorHelp, r *dexReader, need string, in dexErrorRequest, id string) {
	lit := func(s string) string { return dexQuoteLiteral(dexPostgres, s) }
	e := in.Error
	switch need {
	case "deadlock":
		h.Title, h.You = "The deadlock this was", id
		// The log has both statements; the error the client got has the locks only.
		if log := r.val(ctx, pgLogTailSQL); log != "" {
			if all := parsePGDeadlocks(dexUnjson(log)); len(all) > 0 {
				for _, tx := range all[len(all)-1].Txs {
					if tx.Thread == id {
						h.Deadlock = all[len(all)-1]
					}
				}
			}
		}
		if h.Deadlock == nil {
			if all := parsePGDeadlocks("ERROR:  deadlock detected\nDETAIL:  " + strings.ReplaceAll(e.Detail, "\n", "\n\t")); len(all) > 0 {
				h.Deadlock = all[0]
				h.say("The other statement is only in the server's log, which could not be read from here.")
			}
		}
		if h.Deadlock != nil {
			for i := range h.Deadlock.Txs {
				tx := &h.Deadlock.Txs[i]
				if tx.Thread == id && tx.Statement == "" {
					tx.Statement = in.Statement
				}
				tx.Statement = dexShownStmt(tx.Statement)
			}
			h.Deadlock.Raw = dexShownStmt(h.Deadlock.Raw)
		}
	case "duplicate", "child":
		m := dexPGKeyRe.FindStringSubmatch(e.Detail)
		c := dexPGConstRe.FindStringSubmatch(e.Message)
		if m == nil || c == nil {
			return
		}
		cols := dexSplitTrim(m[1])
		for i := range cols {
			cols[i] = dexUnquote(cols[i])
		}
		vals := dexSplitKey(m[2], ", ", len(cols))
		if need == "duplicate" {
			// The error names the index; the table is the one the index is on.
			at := r.one(ctx, "SELECT n.nspname, t.relname FROM pg_index i JOIN pg_class x ON x.oid = i.indexrelid JOIN pg_class t ON t.oid = i.indrelid JOIN pg_namespace n ON n.oid = t.relnamespace WHERE x.relname = "+lit(c[1])+" ORDER BY pg_table_is_visible(t.oid) DESC LIMIT 1")
			if len(at) != 2 {
				return
			}
			dexHelpDuplicate(ctx, h, r, dexPostgres, dexQuoteIdent(dexPostgres, at[0])+"."+dexQuoteIdent(dexPostgres, at[1]), at[1], cols, vals)
			return
		}
		if m[4] != "" {
			h.Title = "The row it points to is missing"
			h.say("No row in %s has %s = %s.", m[4], m[1], m[2])
			return
		}
		h.Title = "Other rows still point to this one"
		h.say("Rows in %s refer to %s = %s.", m[5], m[1], m[2])
		fk, err := r.read(ctx, `SELECT n.nspname, t.relname, a.attname FROM pg_constraint k JOIN pg_class t ON t.oid = k.conrelid
			JOIN pg_namespace n ON n.oid = t.relnamespace CROSS JOIN LATERAL unnest(k.conkey) WITH ORDINALITY u(num, ord)
			JOIN pg_attribute a ON a.attrelid = t.oid AND a.attnum = u.num
			WHERE k.contype = 'f' AND k.conname = `+lit(dexLast(dexPGConstRe.FindAllStringSubmatch(e.Message, -1)))+` AND t.relname = `+lit(m[5])+` ORDER BY u.ord`)
		if err != nil || len(fk.Rows) != len(vals) || len(vals) == 0 {
			return
		}
		var cond []string
		for i, row := range fk.Rows {
			cond = append(cond, dexQuoteIdent(dexPostgres, dexStr(row[2]))+" = "+lit(vals[i]))
		}
		dexHelpRows(ctx, h, r, "Rows in "+m[5], "SELECT * FROM "+dexQuoteIdent(dexPostgres, dexStr(fk.Rows[0][0]))+"."+dexQuoteIdent(dexPostgres, dexStr(fk.Rows[0][1]))+" WHERE "+strings.Join(cond, " AND ")+" LIMIT 5")
	case "readonly":
		x := r.one(ctx, "SELECT pg_is_in_recovery(), current_setting('default_transaction_read_only'), coalesce(host(inet_server_addr()), 'local')")
		if len(x) != 3 {
			return
		}
		h.Figures = []dexProp{{Label: "This server", Value: x[2]}, {Label: "default_transaction_read_only", Value: x[1]}}
		if x[0] == "true" || x[0] == "t" {
			h.Title = "This server is a standby"
			if p := r.val(ctx, "SELECT sender_host FROM pg_stat_wal_receiver"); p != "" {
				h.say("Writes go to the server it follows, %s.", p)
			} else {
				h.say("Writes go to its primary. It is not receiving from one now.")
			}
			return
		}
		h.Title = "This transaction is read-only"
		h.say("The server itself takes writes: the transaction, the session or the account's settings made it read-only.")
	case "connections":
		h.Title, h.Page = "Connections on this server", "activity"
		dexHelpPGSettings(ctx, h, r, "max_connections", "superuser_reserved_connections")
		if v := r.val(ctx, "SELECT count(*) FROM pg_stat_activity WHERE backend_type = 'client backend'"); v != "" {
			h.Figures = append(h.Figures, dexProp{Label: "Connections now", Value: v})
		}
	case "disk":
		h.Title = "Where the server writes"
		dexHelpPGSettings(ctx, h, r, "data_directory", "temp_tablespaces", "temp_file_limit", "max_wal_size", "wal_keep_size")
		if v := r.val(ctx, "SELECT sum(pg_database_size(oid))::bigint FROM pg_database"); v != "" {
			h.Figures = append(h.Figures, dexProp{Label: "All databases", Value: byteSizeLabel(dexIntText(v))})
		}
	case "memory":
		h.Title = "Memory settings of this server"
		dexHelpPGSettings(ctx, h, r, "shared_buffers", "work_mem", "maintenance_work_mem", "hash_mem_multiplier", "max_connections", "max_parallel_workers")
	}
}

func dexLast(m [][]string) string {
	if len(m) == 0 {
		return ""
	}
	return m[len(m)-1][1]
}

// dexUnjson is a text the server sent as a JSON string.
func dexUnjson(s string) string {
	if u, err := strconv.Unquote(s); err == nil {
		return u
	}
	return strings.NewReplacer(`\n`, "\n", `\t`, "\t", `\"`, `"`).Replace(strings.Trim(s, `"`))
}

func dexHelpPGSettings(ctx context.Context, h *dexErrorHelp, r *dexReader, names ...string) {
	for _, n := range names {
		if x := r.one(ctx, "SELECT current_setting('"+n+"', true)"); len(x) == 1 && x[0] != "" {
			h.Figures = append(h.Figures, dexProp{Label: n, Value: x[0]})
		}
	}
}

// ---------------------------------------------------------------- MongoDB and Valkey

func dexHelpMongo(ctx context.Context, h *dexErrorHelp, ad *dexMongoAdapter, need string, in dexErrorRequest) {
	run := func(cmd string) map[string]any {
		var req dexQueryRequest
		req.Database, req.Mongo.Operation, req.Mongo.Filter = "admin", "command", []byte(cmd)
		res, err := ad.Query(ctx, req)
		if err != nil || res.Error != nil || len(res.Sets) == 0 || len(res.Sets[0].Rows) == 0 {
			return nil
		}
		out := map[string]any{}
		for i, c := range res.Sets[0].Columns {
			out[c.Name] = res.Sets[0].Rows[0][i]
		}
		return out
	}
	switch need {
	case "readonly":
		if d := run(`{"hello": 1}`); d != nil {
			h.Title = "This member is not the primary"
			h.Figures = []dexProp{{Label: "This member", Value: dexStr(d["me"])}}
			if p := dexStr(d["primary"]); p != "" {
				h.say("Writes go to %s.", p)
			} else {
				h.say("The replica set has no primary now.")
			}
		}
	case "access":
		dexHelpAccessMongo(ctx, h, ad, in)
	case "disk":
		if d := run(`{"getCmdLineOpts": 1}`); d != nil {
			var o struct {
				Storage struct {
					DBPath string `json:"dbPath"`
				} `json:"storage"`
			}
			if json.Unmarshal([]byte(dexStr(d["parsed"])), &o) == nil && o.Storage.DBPath != "" {
				h.Figures = append(h.Figures, dexProp{Label: "dbPath", Value: o.Storage.DBPath})
			}
		}
	case "memory":
		if in.Error.Code == "292" || in.Error.Code == "146" {
			h.say("This is the limit of one operation, not of the server. allowDiskUse lets a sort or a group write to disk instead.")
		}
	case "conflict":
		h.Page = "activity"
		h.say("Another transaction changed the same document first. Run the transaction again.")
	case "duplicate":
		dexHelpDuplicateMongo(ctx, h, ad, in)
	}
}

func dexHelpValkey(ctx context.Context, h *dexErrorHelp, ad *dexValkeyAdapter, need string) {
	c, derr := ad.conn(ctx, 0)
	if derr != nil {
		return
	}
	defer c.Close()
	info := func(section string, want ...string) map[string]string {
		out := map[string]string{}
		v, err := c.do(ctx, "INFO", section)
		if err != nil {
			return out
		}
		for _, ln := range strings.Split(v.text(), "\n") {
			k, val, _ := strings.Cut(strings.TrimSpace(ln), ":")
			for _, w := range want {
				if w == k {
					out[k] = val
				}
			}
		}
		return out
	}
	switch need {
	case "readonly":
		d := info("replication", "role", "master_host", "master_port", "master_link_status")
		h.Title = "This server is a replica"
		if d["master_host"] != "" {
			h.say("Writes go to %s:%s.", d["master_host"], d["master_port"])
			h.Figures = []dexProp{{Label: "Link to it", Value: d["master_link_status"]}}
		}
	case "memory":
		d := info("memory", "used_memory_human", "maxmemory_human", "maxmemory_policy")
		h.Title = "Memory of this server"
		h.Figures = []dexProp{{Label: "Used", Value: d["used_memory_human"]}, {Label: "maxmemory", Value: d["maxmemory_human"]}, {Label: "maxmemory-policy", Value: d["maxmemory_policy"]}}
		if d["maxmemory_policy"] == "noeviction" {
			h.say("With noeviction no key is removed to make room, so writes are refused until some are deleted or maxmemory is raised.")
		}
	case "disk":
		d := info("persistence", "rdb_last_bgsave_status", "rdb_changes_since_last_save", "aof_last_write_status")
		h.Title = "The last save failed"
		h.Figures = []dexProp{{Label: "Last snapshot", Value: d["rdb_last_bgsave_status"]}, {Label: "Changes not saved", Value: d["rdb_changes_since_last_save"]}}
		if v, err := c.do(ctx, "CONFIG", "GET", "dir"); err == nil && len(v.Items) == 2 {
			h.Figures = append(h.Figures, dexProp{Label: "dir", Value: v.Items[1].text()})
		}
		h.say("Writes are refused until a save works. The server's log says why it failed.")
	}
}
