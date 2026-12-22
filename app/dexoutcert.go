package main

// Database Explorer — a Galera transaction that lost to a write on another member: which member,
// which table, when, and the statement where it was kept.
//
// The client gets error 1213 and no more. What is known is in two places on the nodes:
//
//   - the error log, only with wsrep_log_conflicts on. For a transaction ended by an arriving write
//     InnoDB prints both transactions and the lock, and wsrep the arriving write's seqno; for one that
//     failed certification at its commit wsrep prints the victim, and the provider (with its option
//     cert.log_conflicts) both write-sets with the UUID of the node each came from. That is the only
//     line that names the member. Every member certifies every write-set, so any of their logs may
//     have it.
//   - the binary log of the member the session was on: Galera hands on rows, not statements, and the
//     applied transaction keeps the server id of the member it came from. Its statement is there only
//     when the writer had binlog_rows_query_log_events on.
//
// What comes from the first is said as a fact; the second is the last write to that table from
// elsewhere, and is said as that.

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type dexCertConflict struct {
	At       time.Time
	AtCommit bool // it failed certification; else an arriving write ended it
	Victim   string
	SQL      string // what the victim was running
	Table    string // db.table
	Index    string
	Writer   string // the winning write-set's node UUID
	WriterID string // its connection id there
}

var (
	dexCertTimeRe   = regexp.MustCompile(`^(\d{4}-\d\d-\d\d)[T ]+(\d{1,2}:\d\d:\d\d)(\.\d+)?(Z|[+-]\d\d:\d\d)?`)
	dexCertHeadRe   = regexp.MustCompile(`cluster conflict due to (.+?) for threads`)
	dexCertThreadRe = regexp.MustCompile(`THD: (\d+), mode: ([^,]+),`)
	dexCertTableRe  = regexp.MustCompile("(?:index `?([^` ]+)`? of table|TABLE LOCK table) `([^`]+)`\\.`([^`]+)`")
	dexCertKeysRe   = regexp.MustCompile(`trx conflict for key .*?source: (\S+) .*?conn_id: (-?\d+).*?<-+X?-*> source: (\S+) .*?conn_id: (-?\d+)`)
)

var dexCertWrites = regexp.MustCompile(`(?i)^\s*(/\*.*?\*/\s*)*(INSERT|UPDATE|DELETE|REPLACE|LOAD)\b`)

// dexCertNear is how far from the conflict's line the lines about it are looked for.
const dexCertNear = 60

// dexCertParse reads the conflicts out of an error log's tail.
func dexCertParse(log string) []dexCertConflict {
	lines := strings.Split(log, "\n")
	var out []dexCertConflict
	var at []int // the line of each
	stamp := func(i int) (t time.Time) {
		for ; i >= 0; i-- {
			m := dexCertTimeRe.FindStringSubmatch(lines[i])
			if m == nil {
				continue
			}
			hms := m[2]
			if len(hms) == 7 {
				hms = "0" + hms
			}
			t, _ = time.Parse("2006-01-02T15:04:05.999999999Z07:00", m[1]+"T"+hms+m[3]+firstNonEmpty(m[4], "Z"))
			return t
		}
		return t
	}
	for i, ln := range lines {
		m := dexCertHeadRe.FindStringSubmatch(ln)
		if m == nil {
			continue
		}
		c := dexCertConflict{At: stamp(i), AtCommit: strings.Contains(m[1], "certification")}
		role := ""
		for _, l := range lines[i+1 : min(len(lines), i+dexCertNear)] {
			if dexCertHeadRe.MatchString(l) {
				break
			}
			if strings.Contains(l, "Winning thread") {
				role = "winner"
			} else if strings.Contains(l, "Victim thread") {
				role = "victim"
			}
			if t := dexCertThreadRe.FindStringSubmatch(l); t != nil && role == "victim" {
				c.Victim = t[1]
			}
			if q, ok := strings.CutPrefix(strings.TrimSpace(l), "SQL: "); ok && role == "victim" && q != "(null)" {
				c.SQL = q
				break
			}
		}
		out, at = append(out, c), append(at, i)
	}
	// The lock and the provider's line stand before the conflict or after it, by version: each goes to
	// the conflict nearest to it.
	near := func(i int) *dexCertConflict {
		best := -1
		for k, j := range at {
			d := max(i-j, j-i)
			if d <= dexCertNear && (best < 0 || d < max(i-at[best], at[best]-i)) {
				best = k
			}
		}
		if best < 0 {
			return nil
		}
		return &out[best]
	}
	for i, ln := range lines {
		if m := dexCertTableRe.FindStringSubmatch(ln); m != nil {
			if c := near(i); c != nil && c.Table == "" {
				c.Index, c.Table = m[1], m[2]+"."+m[3]
			}
		}
		if m := dexCertKeysRe.FindStringSubmatch(ln); m != nil {
			c := near(i)
			for k := range out { // the line names the victim's connection, which is surer than nearness
				if out[k].Victim == m[2] && max(i-at[k], at[k]-i) <= dexCertNear {
					c = &out[k]
				}
			}
			if c != nil && c.Victim != "" && c.Victim != m[2] {
				c = nil
			}
			if c == nil { // the provider logs it on every member, the victim's lines only on its own
				out = append(out, dexCertConflict{At: stamp(i), AtCommit: true})
				at = append(at, i)
				c = &out[len(out)-1]
			}
			if c.Victim == "" {
				c.Victim = m[2]
			}
			c.Writer, c.WriterID, c.AtCommit = m[3], m[4], true
		}
	}
	return out
}

// dexCertPick is the conflict that ended session id: the latest with its id, else the latest of all
// when none names a session.
func dexCertPick(all []dexCertConflict, id string, after time.Time) *dexCertConflict {
	var last *dexCertConflict
	for i := range all {
		c := &all[i]
		if c.At.Before(after) || id != "" && c.Victim != "" && c.Victim != id {
			continue
		}
		if last == nil || !c.At.Before(last.At) {
			last = c
		}
	}
	if last == nil {
		return nil
	}
	// One conflict is written several times as the victim's state changes, and not each time whole.
	c := *last
	for _, x := range all {
		if x.Victim != c.Victim || x.Victim == "" || x.At.Before(after) || c.At.Sub(x.At).Abs() > 5*time.Second {
			continue
		}
		c.AtCommit = c.AtCommit || x.AtCommit
		c.SQL = firstNonEmpty(c.SQL, x.SQL)
		if c.Table == "" {
			c.Table, c.Index = x.Table, x.Index
		}
		if c.Writer == "" {
			c.Writer, c.WriterID = x.Writer, x.WriterID
		}
	}
	return &c
}

// ---------------------------------------------------------------- the binary log

type dexBinTrx struct {
	Server int64
	At     time.Time
	Tables []string // db.table
	Verbs  []string
	Rows   int
	Text   string // the statement, where Rows_query events are written
}

var (
	dexBinHeadRe  = regexp.MustCompile(`^#\d{6}\s+\d{1,2}:\d\d:\d\d server id (\d+)\s+end_log_pos \d+(?: CRC32 0x[0-9a-f]+)?\s+(\S+)`)
	dexBinStampRe = regexp.MustCompile(`^SET TIMESTAMP=(\d+)`)
	dexBinRowRe   = regexp.MustCompile("^### (INSERT INTO|UPDATE|DELETE FROM) `([^`]+)`\\.`([^`]+)`")
	dexBinAnnotRe = regexp.MustCompile(`^#Q> (.*)`) // MariaDB
)

// dexBinParse reads mysqlbinlog's text with decoded rows into its transactions.
func dexBinParse(out string) []dexBinTrx {
	var all []dexBinTrx
	cur := dexBinTrx{}
	query := false
	flush := func() {
		if len(cur.Tables) > 0 {
			all = append(all, cur)
		}
		cur = dexBinTrx{}
	}
	for _, ln := range strings.Split(out, "\n") {
		if m := dexBinHeadRe.FindStringSubmatch(ln); m != nil {
			if m[2] == "GTID" || m[2] == "Anonymous_GTID" {
				flush()
			}
			query = m[2] == "Rows_query"
			cur.Server, _ = strconv.ParseInt(m[1], 10, 64)
			continue
		}
		switch {
		case strings.HasPrefix(ln, "COMMIT"):
			query = false
			flush()
		case strings.HasPrefix(ln, "# at "):
			query = false
		case query && strings.HasPrefix(ln, "# "):
			cur.Text = strings.TrimSpace(cur.Text + "\n" + ln[2:])
		case query && !strings.HasPrefix(ln, "#") && cur.Text != "":
			cur.Text += "\n" + ln
		default:
			if m := dexBinStampRe.FindStringSubmatch(ln); m != nil {
				n, _ := strconv.ParseInt(m[1], 10, 64)
				cur.At = time.Unix(n, 0).UTC()
			} else if m := dexBinAnnotRe.FindStringSubmatch(ln); m != nil {
				cur.Text = strings.TrimSpace(cur.Text + "\n" + m[1])
			} else if m := dexBinRowRe.FindStringSubmatch(ln); m != nil {
				cur.Rows++
				if t := m[2] + "." + m[3]; !dexCertHas(t, cur.Tables...) {
					cur.Tables = append(cur.Tables, t)
				}
				if v, _, _ := strings.Cut(m[1], " "); !dexCertHas(v, cur.Verbs...) {
					cur.Verbs = append(cur.Verbs, v)
				}
			}
		}
	}
	flush()
	return all
}

func dexCertHas(s string, in ...string) bool {
	for _, x := range in {
		if strings.EqualFold(s, x) {
			return true
		}
	}
	return false
}

// dexBinPick is the last write to a table from another server at or before a moment, within ten
// seconds of it.
func dexBinPick(all []dexBinTrx, own int64, table string, at time.Time) *dexBinTrx {
	for i := len(all) - 1; i >= 0; i-- {
		x := &all[i]
		if x.Server != own && x.Server != 0 && dexCertHas(table, x.Tables...) && !x.At.After(at.Add(time.Second)) && x.At.After(at.Add(-10*time.Second)) {
			return x
		}
	}
	return nil
}

const dexBinScript = `B=$(command -v mysqlbinlog || command -v mariadb-binlog) || { echo "no mysqlbinlog on the node" >&2; exit 1; }
export TZ=UTC
timeout 6 "$B" --no-defaults --base64-output=DECODE-ROWS -vv --start-datetime="$FROM" "$FILE" | tail -c 2000000`

// ---------------------------------------------------------------- together

type dexCertMember struct {
	label    string
	node     string // wsrep_node_name
	serverID int64
	logging  bool // wsrep_log_conflicts
	log      string
}

// dexOutConflict says what the cluster's logs know about the write that ended this session's
// transaction. r reads the server the session was on.
func (a *App) dexOutConflict(ctx context.Context, h *dexErrorHelp, r *dexReader, t dexTarget, server string, in dexErrorRequest, id string) {
	now := time.Now().UTC()
	if v := r.val(ctx, "SELECT UTC_TIMESTAMP()"); v != "" { // the server's clock
		if x, err := time.Parse("2006-01-02 15:04:05", v); err == nil {
			now = x
		}
	}
	self := dexCertMember{label: "this server"}
	if x := r.one(ctx, "SELECT @@server_id, @@wsrep_node_name, @@global.wsrep_log_conflicts"); len(x) == 3 {
		self.serverID, self.node, self.logging = dexIntText(x[0]), x[1], x[2] == "1" || strings.EqualFold(x[2], "ON")
	}
	node, nerr := a.dexOutNodeOf(ctx, t, server)
	var members []dexCertMember
	if nerr == nil {
		self.label = node.Label
		if text, _, err := a.lsTailRaw(withEngine(ctx, a.dialEngine(node.StackID, node.containerID)), node.containerID, pktEngineMySQL, 3000); err == nil {
			self.log = text
		}
		members = a.dexCertOthers(ctx, t, node.node)
	}
	if self.log == "" { // Kubernetes, or a log that is not a file; MySQL 8.0.22 and later
		if set, err := r.read(ctx, "SELECT CONCAT(DATE_FORMAT(LOGGED, '%Y-%m-%dT%H:%i:%s.%f'), 'Z ', DATA) FROM performance_schema.error_log WHERE LOGGED > NOW(6) - INTERVAL 2 MINUTE ORDER BY LOGGED"); err == nil {
			var b strings.Builder
			for _, row := range set.Rows {
				b.WriteString(dexLongText(row[0]) + "\n")
			}
			self.log = b.String()
		}
	}
	after := now.Add(-2 * time.Minute)
	c := dexCertPick(dexCertParse(self.log), id, after)
	if c == nil || c.Writer == "" { // another member may have the line that names the writer
		for _, m := range members {
			o := dexCertPick(dexCertParse(m.log), id, after)
			if o == nil || o.Writer == "" {
				continue
			}
			if c == nil {
				c = o
			} else {
				c.Writer, c.WriterID = o.Writer, o.WriterID
			}
			break
		}
	}
	writer := ""
	if c != nil && c.Writer != "" {
		writer = r.val(ctx, "SELECT node_name FROM mysql.wsrep_cluster_members WHERE node_uuid = "+dexQuoteLiteral(dexMySQL, c.Writer))
		for _, m := range members {
			if m.node != "" && m.node == writer {
				writer = m.label
			}
		}
	}
	table, at := "", now
	if c != nil {
		table, at = c.Table, c.At
	}
	if table == "" {
		// A COMMIT names no table: what this connection wrote just before does. The error's own reading
		// is on another connection, so its history is still there.
		last := []string{in.Statement}
		if set, err := r.read(ctx, "SELECT h.SQL_TEXT FROM performance_schema.events_statements_history h JOIN performance_schema.threads t USING (THREAD_ID) WHERE t.PROCESSLIST_ID = "+strconv.FormatInt(dexIntText(id), 10)+" AND h.SQL_TEXT IS NOT NULL ORDER BY h.EVENT_ID DESC"); err == nil {
			for _, row := range set.Rows {
				last = append(last, dexLongText(row[0]))
			}
		}
		for _, q := range last {
			if s, n := dexStmtTable(q, in.Database); s != "" && n != "" && dexCertWrites.MatchString(q) {
				table = s + "." + n
				break
			}
		}
	}
	var x *dexBinTrx
	if table != "" && nerr == nil && self.serverID > 0 {
		x = a.dexCertBinlog(ctx, r, node, self.serverID, table, at)
	}
	dexCertSay(h, self, members, c, writer, table, x)
}

// dexCertSay puts what was found in words.
func dexCertSay(h *dexErrorHelp, self dexCertMember, members []dexCertMember, c *dexCertConflict, writer, table string, x *dexBinTrx) {
	if c != nil {
		how := "a write that arrived from another member ended this transaction"
		if c.AtCommit {
			how = "this transaction failed at its commit: another member's write to the same rows was first"
		}
		s := fmt.Sprintf("At %s UTC on %s, %s.", c.At.Format("15:04:05"), self.label, how)
		if c.Table != "" {
			s += " The rows are in " + c.Table
			if c.Index != "" {
				s += ", index " + c.Index
			}
			s += "."
		}
		h.say("%s", s)
		if c.SQL != "" {
			h.say("It was running: %s", dexShownStmt(dexCut(c.SQL, 500)))
		}
		if writer != "" {
			s := "The write came from " + writer
			if n := dexIntText(c.WriterID); n > 0 {
				s += fmt.Sprintf(", connection %d there", n)
			}
			h.say("%s.", s)
		}
	}
	if x != nil {
		from := fmt.Sprintf("the server with server_id %d", x.Server)
		for _, m := range members {
			if m.serverID == x.Server {
				from = m.label
			}
		}
		s := fmt.Sprintf("The last write to %s from another member before that: %s, at %s UTC, ", table, from, x.At.Format("15:04:05"))
		if x.Text != "" {
			h.say("%s%s", s, dexShownStmt(dexCut(x.Text, 500)))
		} else {
			h.say("%s%s of %d %s. Its text is kept only when binlog_rows_query_log_events is on where it runs.", s, strings.Join(x.Verbs, " and "), x.Rows, plural(x.Rows, "row", "rows"))
		}
	}
	if c == nil {
		if self.logging {
			h.say("The error log of %s has no conflict in the last two minutes.", self.label)
		} else {
			h.say("The members do not write such conflicts to their error logs now. To have the row, the member and the time next time, run on each member: SET GLOBAL wsrep_log_conflicts = ON; SET GLOBAL wsrep_provider_options = 'cert.log_conflicts=YES'")
		}
	} else if writer == "" && x == nil {
		h.say("Which member it came from is not in the logs. The provider writes it for conflicts at commit when its option cert.log_conflicts is on.")
	}
}

// dexCertOthers reads the other members of a Galera cluster: their ids and the ends of their logs.
func (a *App) dexCertOthers(ctx context.Context, t dexTarget, self string) []dexCertMember {
	var mu sync.Mutex
	var wg sync.WaitGroup
	var out []dexCertMember
	for _, m := range a.dexClusterOf(ctx, t).Members {
		if m.NodeID == self {
			continue
		}
		wg.Add(1)
		go func(m dexMember) {
			defer wg.Done()
			c := dexCertMember{label: m.Label}
			mt, err := a.dexResolve(ctx, m.ID)
			if err != nil {
				return
			}
			if ad, err := a.dexOpen(ctx, mt); err == nil {
				if x, ok := ad.(*dexMySQLAdapter); ok {
					_ = x.db.QueryRowContext(ctx, "SELECT @@server_id, @@wsrep_node_name").Scan(&c.serverID, &c.node)
				}
				ad.Close()
			}
			if text, _, err := a.lsTailRaw(withEngine(ctx, a.dialEngine(mt.Stack.ID, mt.ContainerID)), mt.ContainerID, pktEngineMySQL, 3000); err == nil {
				c.log = text
			}
			mu.Lock()
			out = append(out, c)
			mu.Unlock()
		}(m)
	}
	wg.Wait()
	return out
}

// dexCertBinlog looks in the newest binary log of the session's own member for the write.
func (a *App) dexCertBinlog(ctx context.Context, r *dexReader, n dexOutNode, own int64, table string, at time.Time) *dexBinTrx {
	base := r.val(ctx, "SELECT @@log_bin_basename")
	set, err := r.read(ctx, "SHOW BINARY LOGS")
	if base == "" || err != nil || len(set.Rows) == 0 {
		return nil
	}
	file := path.Join(path.Dir(base), dexStr(set.Rows[len(set.Rows)-1][0]))
	res, err := a.dialEngine(n.StackID, n.containerID).Exec(ctx, n.containerID, []string{"sh", "-c", dexBinScript},
		[]string{"FILE=" + file, "FROM=" + at.Add(-10*time.Second).UTC().Format("2006-01-02 15:04:05")})
	if err != nil || res.Code != 0 {
		return nil
	}
	return dexBinPick(dexBinParse(res.Stdout), own, table, at)
}
