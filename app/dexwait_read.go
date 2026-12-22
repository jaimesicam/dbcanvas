package main

// The reader of sessions, lock waits, metadata locks and progress over an Explorer connection.
//
// There is one set of statements for all of it: the Activity batches (activity.go, activity_more.go)
// and the reads the Query Runner's evidence takes (lockread.go). This file only carries them over a database connection
// where Activity uses the client inside the node, and says what a server cannot answer.
//
// Every statement starts with the comment dbcanvas-dex-watch, and statements that carry it are left
// out of what is shown.

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

const dexWatchTag = "dbcanvas-dex-watch"

// dexReader runs observing statements on one connection of an adapter, without what the adapter's
// Query adds for a person (a USE before, SHOW WARNINGS after).
type dexReader struct {
	ad   dexAdapter
	conn *sql.Conn // MySQL: the one connection all of a reading's statements use
	db   string    // PostgreSQL: the database to read in
}

func dexReaderOn(ctx context.Context, ad dexAdapter, db string) (*dexReader, error) {
	r := &dexReader{ad: ad, db: db}
	if m, ok := ad.(*dexMySQLAdapter); ok {
		c, err := m.db.Conn(ctx)
		if err != nil {
			return nil, dexMySQLError(err, ctx)
		}
		r.conn = c
	}
	if p, ok := ad.(*dexPGAdapter); ok {
		r.db = p.db(db)
	}
	return r, nil
}

func (r *dexReader) Close() {
	if r.conn != nil {
		r.conn.Close()
	}
}

func (r *dexReader) read(ctx context.Context, stmt string) (dexResultSet, error) {
	engine := dexMySQL
	if _, ok := r.ad.(*dexPGAdapter); ok {
		engine = dexPostgres
	}
	stmt = dexTaggedLook(engine, stmt, dexWatchTag)
	var set dexResultSet
	var derr *dexError
	switch ad := r.ad.(type) {
	case *dexMySQLAdapter:
		set, derr = dexMySQLRun(ctx, r.conn, stmt, 5000)
	case *dexPGAdapter:
		set, derr = ad.t.exec(ctx, r.db, stmt, 5000)
	default:
		return set, fmt.Errorf("this engine is not read with SQL")
	}
	if derr != nil {
		return set, derr
	}
	return set, nil
}

// one is the first row as text; nil when there is none or the statement failed.
func (r *dexReader) one(ctx context.Context, stmt string) []string {
	set, err := r.read(ctx, stmt)
	if err != nil || len(set.Rows) == 0 {
		return nil
	}
	out := make([]string, len(set.Rows[0]))
	for i, v := range set.Rows[0] {
		out[i] = dexLongText(v)
	}
	return out
}

func (r *dexReader) val(ctx context.Context, stmt string) string {
	if v := r.one(ctx, stmt); len(v) > 0 {
		return v[0]
	}
	return ""
}

// dexLongText is dexStr for a value the grid would show as bytes: a long text is one.
func dexLongText(v any) string {
	if b, ok := v.(dexBinary); ok {
		raw, _ := base64.StdEncoding.DecodeString(b.Base64)
		return string(raw)
	}
	return dexStr(v)
}

// ---------------------------------------------------------------- the snapshot

// An Activity section answers one JSON array. Over a connection each element is read as a row:
// MariaDB before 10.5 has no JSON_ARRAYAGG, and later ones cut its answer at group_concat_max_len.
var dexSectionRe = regexp.MustCompile(`(?s)^SELECT JSON_OBJECT\('k','(\w+)','v', JSON_ARRAYAGG\((JSON_OBJECT\(.*?\))\)\)\s+FROM `)

func dexMySQLSections() map[string]string {
	out := map[string]string{}
	for _, st := range dexSplitFor(dexMySQL, activityMySQLSQL) {
		if m := dexSectionRe.FindStringSubmatchIndex(st.Text); m != nil {
			out[st.Text[m[2]:m[3]]] = "SELECT " + st.Text[m[4]:m[5]] + " FROM " + st.Text[m[1]:]
		}
	}
	return out
}

// dexSnapshot is what the server is doing, as the Activity view has it (actSnapshot).
// db is the PostgreSQL database to read in: a table of another one is only a number there.
func dexSnapshot(ctx context.Context, ad dexAdapter, db string) (*actSnapshot, error) {
	return dexSnapshotOf(ctx, ad, db, false)
}

// dexSnapshotOf reads it; watching leaves out what a waiting statement has no use for on a server
// with many connections (dexTrimIdle).
func dexSnapshotOf(ctx context.Context, ad dexAdapter, db string, watching bool) (*actSnapshot, error) {
	switch x := ad.(type) {
	case *dexMySQLAdapter:
		r, err := dexReaderOn(ctx, ad, "")
		if err != nil {
			return nil, err
		}
		defer r.Close()
		return dexMySQLSnapshot(ctx, r, watching)
	case *dexPGAdapter:
		r, _ := dexReaderOn(ctx, ad, db)
		q, many := activityPGSQL, false
		if watching {
			if many = dexIntText(r.val(ctx, "SELECT count(*) FROM pg_stat_activity")) > dexSnapMany; many {
				q = dexTrimIdle(q)
			}
		}
		set, err := r.read(ctx, q)
		if err != nil {
			return nil, err
		}
		if len(set.Rows) != 1 {
			return nil, fmt.Errorf("the server gave no answer")
		}
		s := parsePGActivity([]byte(dexLongText(set.Rows[0][0])))
		pgNameRelations(s, dexServerOf(ctx, ad), func(db, q string) ([]byte, error) {
			o := &dexReader{ad: ad, db: db}
			set, err := o.read(ctx, q)
			if err != nil || len(set.Rows) == 0 {
				return nil, err
			}
			return []byte(dexLongText(set.Rows[0][0])), nil
		})
		if many {
			s.Notes = append(s.Notes, dexTrimNote)
		}
		dexSnapshotTidy(s)
		return s, nil
	case *dexMongoAdapter:
		ops, err := mongoCurrentOp(ctx, x.client)
		if err != nil {
			return nil, dexMongoError(err, ctx)
		}
		s := parseMongoActivity(ops)
		dexSnapshotTidy(s)
		return s, nil
	case *dexValkeyAdapter:
		return dexValkeySnapshot(ctx, x)
	}
	return nil, fmt.Errorf("there is no activity view for this engine here")
}

func dexMySQLSnapshot(ctx context.Context, r *dexReader, watching bool) (*actSnapshot, error) {
	head := r.one(ctx, "SELECT VERSION(), @@performance_schema")
	pfs := len(head) == 2 && head[1] == "1"
	maria := len(head) > 0 && strings.Contains(strings.ToLower(head[0]), "mariadb")
	stmts := dexMySQLSections()
	many := false
	if watching {
		if n := r.one(ctx, "SHOW GLOBAL STATUS LIKE 'Threads_connected'"); len(n) == 2 && dexIntText(n[1]) > dexSnapMany {
			many = true
			stmts["sessions"], stmts["sessions_is"] = dexTrimIdle(stmts["sessions"]), dexTrimIdle(stmts["sessions_is"])
		}
	}
	var out strings.Builder
	var first error
	// section reads one section, trying each spelling until the server takes one.
	section := func(name string, spell ...string) bool {
		for _, q := range append([]string{stmts[name]}, spell...) {
			set, err := r.read(ctx, q)
			if err != nil {
				if first == nil {
					first = err
				}
				continue
			}
			vals := make([]string, 0, len(set.Rows))
			for _, row := range set.Rows {
				vals = append(vals, dexLongText(row[0]))
			}
			fmt.Fprintf(&out, "{\"k\":%q,\"v\":[%s]}\n", name, strings.ReplaceAll(strings.Join(vals, ","), "\n", " "))
			return true
		}
		return false
	}
	got := false
	if pfs && !maria {
		// performance_schema.processlist is 8.0.22 and later; threads has the host without its port.
		q := stmts["sessions"]
		q = strings.Replace(q, "IFNULL(pl.HOST, t.PROCESSLIST_HOST)", "t.PROCESSLIST_HOST", 1)
		q = strings.Replace(q, "LEFT JOIN performance_schema.processlist pl ON pl.ID = t.PROCESSLIST_ID", "", 1)
		got = section("sessions", q)
	}
	if !got && !section("sessions_is", strings.Replace(stmts["sessions_is"], "p.TID", "NULL", 1)) {
		return nil, first // not even the processlist
	}
	var notes []string
	if many {
		notes = append(notes, dexTrimNote)
	}
	if !(pfs && !maria && section("waits")) && !section("waits_is") {
		notes = append(notes, "Row lock waits cannot be read: performance_schema is off on this server. It is turned on with performance_schema=ON in the server's configuration and a restart.")
	}
	if pfs {
		if !section("mdl") {
			notes = append(notes, "This server has no table of metadata locks, so who holds one is not known.")
		} else if on := r.val(ctx, "SELECT ENABLED FROM performance_schema.setup_instruments WHERE NAME = 'wait/lock/metadata/sql/mdl'"); on == "NO" {
			notes = append(notes, "Metadata locks are not recorded: turn them on with UPDATE performance_schema.setup_instruments SET ENABLED = 'YES' WHERE NAME = 'wait/lock/metadata/sql/mdl'.")
		}
		section("history")
		section("stages")
	} else {
		notes = append(notes, "performance_schema is off, so metadata locks and what an idle session ran last cannot be read.")
	}
	s := parseMySQLActivity(out.String())
	s.Notes = notes
	if maria {
		dexMariaProgress(ctx, r, s)
	}
	dexSnapshotTidy(s)
	return s, nil
}

// dexMariaProgress adds the progress MariaDB keeps in its processlist.
func dexMariaProgress(ctx context.Context, r *dexReader, s *actSnapshot) {
	set, err := r.read(ctx, "SELECT ID, STAGE, MAX_STAGE, PROGRESS FROM information_schema.PROCESSLIST WHERE MAX_STAGE > 0")
	if err != nil {
		return
	}
	for _, row := range set.Rows {
		for i := range s.DDL {
			if d := &s.DDL[i]; d.Session == dexStr(row[0]) && d.Total == nil {
				done, _ := strconv.ParseFloat(dexStr(row[3]), 64)
				total := 100.0
				d.Done, d.Total = &done, &total
				d.Phase += fmt.Sprintf(" (stage %s of %s)", dexStr(row[1]), dexStr(row[2]))
			}
		}
	}
}

// dexSnapshotTidy masks passwords, leaves the watching statements out, and gives each session the
// Explorer tab or Query Runner card it belongs to.
func dexSnapshotTidy(s *actSnapshot) {
	keep := s.Sessions[:0]
	for _, x := range s.Sessions {
		if strings.Contains(x.Statement, dexWatchTag) || strings.Contains(x.Statement, qrEvToken) {
			continue
		}
		x.Owner = dexOwnerOf(x.Statement)
		hist := x.History[:0]
		for _, h := range x.History {
			if o := dexOwnerOf(h); o != nil {
				x.Owner = o
			}
		}
		own := x.Owner != nil && x.Owner.Tool == "explorer"
		for _, h := range x.History {
			if own && dexOwnerOf(h) == nil { // only what the person ran carries the session's tag
				continue
			}
			// What the Explorer itself sends around a person's statement.
			if up := strings.ToUpper(h); up == "SHOW WARNINGS" || strings.HasPrefix(up, "SET SESSION SQL_MODE = @@GLOBAL") || strings.HasPrefix(up, "USE ") {
				continue
			}
			hist = append(hist, dexShownStmt(h))
		}
		x.History = hist
		if own && dexOwnerOf(x.Statement) == nil && dexIdle(x) {
			x.Statement = "" // the Explorer's own, sent after the person's
			if len(hist) > 0 {
				x.Statement = hist[len(hist)-1]
			}
		}
		x.Statement = dexShownStmt(x.Statement)
		keep = append(keep, x)
	}
	s.Sessions = keep
	for i := range s.DDL {
		s.DDL[i].Statement = dexShownStmt(s.DDL[i].Statement)
	}
}

// actOwner says which tool of DBCanvas a session belongs to.
type actOwner struct {
	Tool    string `json:"tool"`              // explorer | queryrun
	Session string `json:"session,omitempty"` // the Explorer session's id
	Label   string `json:"label,omitempty"`   // the Query Runner's run and card, as in the statement
	Run     string `json:"run,omitempty"`     // the run's scenario
	Card    string `json:"card,omitempty"`    // the card's name
}

var (
	dexTagRe  = regexp.MustCompile(`\s*/\* dbcanvas-dex-(\w+) \*/`)
	dexCardRe = regexp.MustCompile(qrMarker + `-([\w-]+)`)
)

func dexOwnerOf(stmt string) *actOwner {
	if m := dexTagRe.FindStringSubmatch(stmt); m != nil && m[1] != "watch" {
		return &actOwner{Tool: "explorer", Session: m[1]}
	}
	if m := dexCardRe.FindStringSubmatch(stmt); m != nil {
		o := &actOwner{Tool: "queryrun", Label: m[1]}
		o.Run, o.Card = dexInCard(m[1])
		return o
	}
	return nil
}

// dexShownStmt is a statement as the page shows it: without the tag, its passwords hidden.
func dexShownStmt(s string) string {
	return strings.TrimSpace(dexMaskText("", dexTagRe.ReplaceAllString(s, "")))
}

// ---------------------------------------------------------------- Valkey

// dexValkeyClients reads CLIENT LIST as one map per client.
func dexValkeyClients(text string) []map[string]string {
	var out []map[string]string
	for _, ln := range strings.Split(text, "\n") {
		m := map[string]string{}
		for _, f := range strings.Fields(ln) {
			if k, v, ok := strings.Cut(f, "="); ok {
				m[k] = v
			}
		}
		if m["id"] != "" {
			out = append(out, m)
		}
	}
	return out
}

var dexVkNameRe = regexp.MustCompile(`^` + dexOwnTag + `-([0-9a-f]{12,})$`)

func dexValkeySnapshot(ctx context.Context, v *dexValkeyAdapter) (*actSnapshot, error) {
	c, derr := v.conn(ctx, 0)
	if derr != nil {
		return nil, derr
	}
	defer c.Close()
	me, err := c.do(ctx, "CLIENT", "ID")
	if err != nil {
		return nil, dexValkeyError(err.Error(), ctx)
	}
	list, err := c.do(ctx, "CLIENT", "LIST")
	if err != nil {
		return nil, dexValkeyError(err.Error(), ctx)
	}
	if list.Kind == dexRESPError {
		return nil, dexValkeyError(list.Str, ctx)
	}
	s := &actSnapshot{Engine: dexValkey, Sessions: []*actSession{}, Waits: []actWait{}, DDL: []actDDL{}}
	num := func(t string) float64 { f, _ := strconv.ParseFloat(t, 64); return f }
	for _, m := range dexValkeyClients(list.text()) {
		if m["id"] == me.text() {
			continue
		}
		// CLIENT LIST names the last command, not its arguments: the server keeps no more.
		x := &actSession{ID: m["id"], User: m["user"], Host: m["addr"], DB: m["db"], App: m["name"], Command: "idle",
			Statement: strings.ReplaceAll(m["cmd"], "|", " "), NameOnly: true, TimeSec: num(m["idle"]), Killable: true}
		if s := dexVkNameRe.FindStringSubmatch(m["name"]); s != nil { // the tab a connection was named for
			x.App, x.Owner = "", &actOwner{Tool: "explorer", Session: s[1]}
		} else if dexObserves(m["name"]) || m["name"] == dexOwnTag+"-run" {
			x.App, x.Owner = "", &actOwner{Tool: "explorer"}
		}
		if mem := num(m["tot-mem"]); mem > 0 {
			b := int64(mem)
			x.MemBytes = &b
		}
		if n, ok := m["multi"]; ok && n != "-1" {
			x.State = "in MULTI, " + n + " queued"
		}
		switch f := m["flags"]; {
		case strings.ContainsAny(f, "SM"):
			x.Command, x.Killable = "replication", false
		case strings.Contains(f, "b"):
			x.Command, x.Waiting = "blocked", true
			t := x.TimeSec
			w := actWait{Waiter: x.ID, Kind: "key", WaitSec: &t}
			dexVkWaitText(&w, x.Statement, "")
			s.Waits = append(s.Waits, w)
		case strings.Contains(f, "P"):
			x.Command = "subscribed"
		}
		s.Sessions = append(s.Sessions, x)
	}
	return s, nil
}

// ---------------------------------------------------------------- MongoDB

// mongoCurrentOp is currentOp for the operations that are doing something: active, or holding a
// transaction open.
func mongoCurrentOp(ctx context.Context, client *mongo.Client) ([]bson.M, error) {
	cmd := bson.D{{Key: "currentOp", Value: 1}, {Key: "$all", Value: true},
		{Key: "$or", Value: bson.A{
			bson.D{{Key: "active", Value: true}, {Key: "op", Value: bson.D{{Key: "$ne", Value: "none"}}}},
			bson.D{{Key: "transaction", Value: bson.D{{Key: "$exists", Value: true}}}},
		}}}
	var res struct {
		Inprog []bson.Raw `bson:"inprog"`
	}
	if err := client.Database("admin").RunCommand(ctx, cmd).Decode(&res); err != nil {
		return nil, err
	}
	return mongoOpsOf(res.Inprog)
}

// mongoLSID is the id of the logical session an operation belongs to, as hex.
func mongoLSID(op bson.M) string {
	l, ok := op["lsid"].(bson.M)
	if !ok {
		return ""
	}
	return dexUUIDHex(l["id"])
}

func dexUUIDHex(v any) string {
	switch b := v.(type) {
	case bson.RawValue:
		if _, d, ok := b.BinaryOK(); ok {
			return fmt.Sprintf("%x", d)
		}
	default:
		// primitive.Binary, without a second import for one type.
		raw, _ := json.Marshal(v)
		var p struct{ Data []byte }
		if json.Unmarshal(raw, &p) == nil {
			return fmt.Sprintf("%x", p.Data)
		}
	}
	return ""
}
