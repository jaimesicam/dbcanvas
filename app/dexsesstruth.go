package main

// Database Explorer — what the session bar says that the statements alone do not tell: what the
// server itself lists as changed in this session, and what standing the server has.

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
	"time"
)

// dexStandingMySQL tells a replica from a server that is only set to read only. Both refuse
// writes, but only one of them can be behind.
func dexStandingMySQL(ctx context.Context, c *sql.Conn) (out sql.NullString) {
	var ro bool
	if c.QueryRowContext(ctx, "SELECT @@global.read_only").Scan(&ro) != nil {
		return out
	}
	out = sql.NullString{Valid: true}
	n := 0
	for _, q := range []string{
		"SELECT COUNT(*) FROM performance_schema.replication_group_members WHERE MEMBER_ID = @@server_uuid AND MEMBER_ROLE = 'SECONDARY'",
		"SELECT COUNT(*) FROM performance_schema.replication_connection_status WHERE SERVICE_STATE <> 'OFF' AND CHANNEL_NAME NOT LIKE 'group\\_replication\\_%'",
	} {
		if c.QueryRowContext(ctx, q).Scan(&n) == nil && n > 0 {
			out.String = "replica"
			return out
		}
	}
	// MariaDB, and a server without performance_schema.
	if rows, err := c.QueryContext(ctx, "SHOW SLAVE STATUS"); err == nil {
		if rows.Next() {
			out.String = "replica"
		}
		rows.Close()
	}
	if out.String == "" && ro {
		out.String = "read only"
	}
	return out
}

func dexStandingNote(engine, standing string) string {
	switch standing {
	case "replica", "secondary":
		if engine == dexMongoDB {
			return "You are on a secondary: it takes no writes, and what you read can be behind the primary."
		}
		return "You are on a replica: what you read can be behind, and writes belong on its source."
	case "read only":
		return "This server is set to read only, so it takes no writes from ordinary accounts."
	}
	return ""
}

// dexReTruth: what can change a PostgreSQL session other than by its first word.
var dexReTruth = regexp.MustCompile(`(?i)\b(set_config|setseed|pg_advisory_\w+|pg_try_advisory_\w+|temp|temporary|with\s+hold)\b`)

// truth asks the server what the session has, after a submission that could have changed it. The
// text alone misreads PostgreSQL: a SET in a transaction that was rolled back is gone, and
// set_config() is a SELECT.
func (s *dexSession) truth(ctx context.Context, res *dexResult) {
	if ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ask := false
	for _, set := range res.Sets {
		verb := strings.ToUpper(dexFirstWord(dexStripLeadingComments(set.Statement)))
		switch s.Engine {
		case dexPostgres:
			switch strings.TrimRight(verb, ";") {
			case "SET", "RESET", "DISCARD", "PREPARE", "DEALLOCATE", "LISTEN", "UNLISTEN", "DECLARE", "CLOSE", "COMMIT", "END", "ROLLBACK", "ABORT", "DROP", "DO", "CALL":
				ask = true
			}
			ask = ask || dexReTruth.MatchString(set.Statement)
		case dexValkey:
			switch verb {
			case "SELECT", "RESET", "EXEC", "HELLO", "AUTH":
				ask = true
			}
		}
	}
	switch {
	case !ask:
	case s.Engine == dexPostgres:
		s.readPGChanges(ctx)
	case s.Engine == dexValkey:
		s.readValkeyClient(ctx)
	}
}

const dexPGChangesQ = `SELECT 'set', name, setting, 0::bigint FROM pg_settings WHERE source = 'session' AND name NOT IN ('transaction_isolation', 'transaction_read_only', 'transaction_deferrable')
UNION ALL SELECT 'set', 'role', current_setting('role'), 0 WHERE current_setting('role') <> 'none'
UNION ALL SELECT 'temp', c.relname::text, '', 0 FROM pg_class c WHERE c.relnamespace = pg_my_temp_schema() AND c.relkind IN ('r', 'v', 'p')
UNION ALL SELECT 'prepare', name, statement, 0 FROM pg_prepared_statements WHERE from_sql
UNION ALL SELECT 'cursor', name, statement, 0 FROM pg_cursors WHERE is_holdable
UNION ALL SELECT 'listen', ch, '', 0 FROM pg_listening_channels() ch
UNION ALL SELECT 'lock', 'advisory', '', count(*) FROM pg_locks WHERE pid = pg_backend_pid() AND locktype = 'advisory' HAVING count(*) > 0
ORDER BY 1, 2`

// readPGChanges replaces the list by the server's own. Not in a failed transaction, which answers
// nothing.
func (s *dexSession) readPGChanges(ctx context.Context) {
	c := s.sqlConn()
	if c == nil || s.Target.pooled() || dexPGTxStatus(c) == 'E' {
		return // through a pooler the backend asked need not be the one that was changed
	}
	in := dexPGTxStatus(c) == 'T'
	if in { // an error of ours would end the person's transaction
		if _, err := c.ExecContext(ctx, "SAVEPOINT dbcanvas_bar"); err != nil {
			return
		}
	}
	list, err := dexPGChanges(ctx, c)
	if in {
		if err != nil {
			_, _ = c.ExecContext(ctx, "ROLLBACK TO SAVEPOINT dbcanvas_bar")
		}
		_, _ = c.ExecContext(ctx, "RELEASE SAVEPOINT dbcanvas_bar")
	}
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	was := map[string]string{}
	for _, x := range s.changes {
		was[x.Kind+" "+strings.ToLower(x.Name)] = x.Setup
	}
	for i := range list {
		if setup := was[list[i].Kind+" "+strings.ToLower(list[i].Name)]; list[i].Setup == "" {
			list[i].Setup = setup // a temporary table is made again by the statement that made it
		}
	}
	s.changes = list
}

func dexPGChanges(ctx context.Context, c *sql.Conn) ([]dexSessChange, error) {
	rows, err := c.QueryContext(ctx, dexTagged(dexPGChangesQ, dexMeasureTag))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []dexSessChange
	for rows.Next() {
		var kind, name, val string
		var n int64
		if err := rows.Scan(&kind, &name, &val, &n); err != nil {
			return nil, err
		}
		x := dexSessChange{Kind: kind, Name: name, Count: n}
		switch kind {
		case "set":
			x.Setup = "SET " + name + " = " + dexQuoteLiteral(dexPostgres, val)
			if name == "search_path" || name == "DateStyle" { // lists: quoted whole they are one name
				x.Setup = "SELECT set_config('" + name + "', " + dexQuoteLiteral(dexPostgres, val) + ", false)"
			}
		case "prepare", "cursor":
			x.Setup = strings.TrimRight(val, "; \n")
		case "listen":
			x.Setup = "LISTEN " + dexQuoteIdent(dexPostgres, name)
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// readValkeyClient reads which database is selected, as the server has it: a SELECT inside MULTI
// counts only when EXEC has run it.
func (s *dexSession) readValkeyClient(ctx context.Context) {
	ad, ok := s.ad.(*dexValkeyAdapter)
	s.mu.Lock()
	queued := s.tx.State == "multi" // the question would be queued with the person's commands
	s.mu.Unlock()
	if !ok || ad.pin == nil || queued {
		return
	}
	v, err := ad.pin.do(ctx, "CLIENT", "INFO")
	if err != nil || v.Kind == dexRESPError {
		return
	}
	if m := dexValkeyClients(v.text()); len(m) == 1 && m[0]["db"] != "" {
		s.mu.Lock()
		s.vkDB = m[0]["db"]
		s.mu.Unlock()
	}
}
