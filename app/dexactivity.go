package main

// Database Explorer — Activity: the server's sessions, lock waits and transactions.
//
// The snapshot is the node Activity view's (activity.go), read over the connection
// (dexwait_read.go), so both show the same thing in the same words. Added here: which sessions are
// the Explorer's own tabs, and what the open transactions hold back.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// dexHeldBack is one figure for the history that open transactions keep the server from clearing.
type dexHeldBack struct {
	Label   string `json:"label"`
	Value   string `json:"value"`
	Session string `json:"session,omitempty"` // whose transaction it is, where the server says
	Note    string `json:"note,omitempty"`
}

type dexActivityView struct {
	*actSnapshot
	Server  string        `json:"server,omitempty"`
	Held    []dexHeldBack `json:"held"`
	Queries []string      `json:"queries"`
	// CanEnd is false on a read-only connection.
	CanEnd bool `json:"canEnd"`
}

func dexActivityRoutes() []apiRoute {
	return []apiRoute{
		{Method: "GET", Path: "/api/dbexplorer/connections/{cid}/activity", Group: gExplorer, Handler: m((*App).handleDexActivity),
			Summary: "What the server is doing now: its sessions, who blocks whom, open transactions and running schema changes, with the Explorer's own sessions marked."},
		{Method: "POST", Path: "/api/dbexplorer/connections/{cid}/activity/explain", Group: gExplorer, ReadOnly: true, Handler: m((*App).handleDexActivityExplain),
			Summary: "The plan of the statement a session is running: {\"session\", \"statement\", \"database\", \"server\"}, server as the activity answer named it. For MongoDB the statement is the session's commandDoc and the plan is explain's JSON. The statement is not run."},
	}
}

func (a *App) handleDexActivity(w http.ResponseWriter, r *http.Request) {
	a.dexWithConnRW(w, r, r.PathValue("cid"), 15, dexAsked(r), func(ctx context.Context, ad dexAdapter, t dexTarget) {
		start := time.Now()
		ad, t, why, done := a.dexOneServer(ctx, ad, t)
		defer done()
		v, err := dexActivity(ctx, ad, t, r.URL.Query().Get("database"))
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": dexAsDexError(t.Conn.Engine, err)})
			return
		}
		if why != "" {
			v.CanEnd, v.Notes = false, append(v.Notes, why)
		}
		v.At, v.CostMs = time.Now().UnixMilli(), time.Since(start).Milliseconds()
		writeJSON(w, http.StatusOK, v)
	})
}

// dexOneServer is the server behind a proxy, to read a page from whose ids all have to be one
// server's: ProxySQL can send each question to another member. Where that server cannot be reached,
// why says what follows from it.
func (a *App) dexOneServer(ctx context.Context, ad dexAdapter, t dexTarget) (_ dexAdapter, _ dexTarget, why string, done func()) {
	done = func() {}
	if !dexThroughProxy(t) {
		return ad, t, "", done
	}
	if m, ok := a.dexMemberByServer(ctx, t, dexServerOf(ctx, ad)); ok {
		m.Conn.ReadOnly = t.Conn.ReadOnly
		if usual, err := a.dexResolve(ctx, t.Conn.ID); err == nil && usual.User != t.User { // the tab runs as another account
			m.User, m.Pass, m.Conn.User = t.User, t.Pass, t.User
		}
		if c, err := a.dexOpen(ctx, m); err == nil {
			return c, m, "", func() { c.Close() }
		}
	}
	if t.proxy() == "proxysql" {
		why = "ProxySQL may have answered each question from another member, and the member itself could not be reached, so no session can be ended from this list. Use a member's own connection."
	}
	return ad, t, why, done
}

func dexActivity(ctx context.Context, ad dexAdapter, t dexTarget, database string) (*dexActivityView, error) {
	s, err := dexSnapshot(ctx, ad, database)
	if err != nil {
		return nil, err
	}
	v := &dexActivityView{actSnapshot: s, Server: dexServerOf(ctx, ad), Held: []dexHeldBack{}, Queries: []string{}, CanEnd: !t.Conn.ReadOnly}
	dexMarkOwn(s, t, v.Server)
	switch x := ad.(type) {
	case *dexMySQLAdapter:
		v.Queries = []string{"SHOW FULL PROCESSLIST", "SELECT * FROM information_schema.INNODB_TRX ORDER BY trx_started", "SELECT * FROM sys.innodb_lock_waits"}
		if r, err := dexReaderOn(ctx, ad, ""); err == nil {
			if n := r.val(ctx, "SELECT COUNT FROM information_schema.INNODB_METRICS WHERE NAME = 'trx_rseg_history_len'"); n != "" {
				v.Held = append(v.Held, dexHeldBack{Label: "History list", Value: n, Session: dexOldestTrx(s),
					Note: "Old row versions not yet cleared. The oldest open transaction keeps them."})
			}
			r.Close()
		}
	case *dexPGAdapter:
		v.Queries = []string{"SELECT * FROM pg_stat_activity WHERE backend_type = 'client backend' ORDER BY xact_start", "SELECT * FROM pg_locks WHERE NOT granted"}
		r, _ := dexReaderOn(ctx, ad, "")
		if x := r.one(ctx, "SELECT pid, age(backend_xmin) FROM pg_stat_activity WHERE backend_xmin IS NOT NULL AND pid <> pg_backend_pid() ORDER BY age(backend_xmin) DESC LIMIT 1"); len(x) == 2 {
			v.Held = append(v.Held, dexHeldBack{Label: "Oldest snapshot", Value: x[1] + " transactions old", Session: x[0],
				Note: "VACUUM cannot remove rows deleted since then."})
		}
		if x := r.one(ctx, "SELECT slot_name, greatest(age(xmin), age(catalog_xmin)) FROM pg_replication_slots WHERE xmin IS NOT NULL OR catalog_xmin IS NOT NULL ORDER BY 2 DESC LIMIT 1"); len(x) == 2 {
			v.Held = append(v.Held, dexHeldBack{Label: "Replication slot " + x[0], Value: x[1] + " transactions old", Note: "A slot holds rows back the same way a transaction does."})
		}
	case *dexMongoAdapter:
		v.Queries = []string{"db.adminCommand({currentOp: 1, active: true})"}
		if h, ok := dexOplogWindow(ctx, x); ok {
			v.Held = append(v.Held, h)
		}
	case *dexValkeyAdapter:
		v.Queries = []string{"CLIENT LIST", "SLOWLOG GET 10"}
	}
	return v, nil
}

func dexOldestTrx(s *actSnapshot) string {
	id, age := "", -1.0
	for _, x := range s.Sessions {
		if x.TrxAge != nil && *x.TrxAge > age {
			id, age = x.ID, *x.TrxAge
		}
	}
	return id
}

func dexOplogWindow(ctx context.Context, m *dexMongoAdapter) (dexHeldBack, bool) {
	var h dexHeldBack
	at := func(order int) (time.Time, bool) {
		var d struct {
			Wall time.Time `bson:"wall"`
		}
		err := m.client.Database("local").Collection("oplog.rs").FindOne(ctx, bson.D{}, options.FindOne().SetSort(bson.D{{Key: "$natural", Value: order}})).Decode(&d)
		return d.Wall, err == nil && !d.Wall.IsZero()
	}
	first, ok1 := at(1)
	last, ok2 := at(-1)
	if !ok1 || !ok2 {
		return h, false
	}
	return dexHeldBack{Label: "Oplog window", Value: last.Sub(first).Round(time.Minute).String(),
		Note: "A secondary that is away for longer has to copy everything again."}, true
}

// dexMarkOwn marks the sessions the Explorer holds: a tab's by its id on this server, since an
// idle one shows no statement to tell it by, and the second connections that watch them.
func dexMarkOwn(s *actSnapshot, t dexTarget, server string) {
	tabs, watchers := map[string]string{}, map[string]bool{}
	dexSessions.Lock()
	list := make([]*dexSession, 0, len(dexSessions.m))
	for _, x := range dexSessions.m {
		list = append(list, x)
	}
	dexSessions.Unlock()
	for _, x := range list {
		x.mu.Lock()
		same := x.Target.Conn.ID == t.Conn.ID
		if server != "" {
			same = dexSameServer(x.server, server) && x.Target.Conn.StackID == t.Conn.StackID
		}
		if same && x.Target.proxy() != "proxysql" && x.serverID != "" {
			tabs[x.serverID] = x.ID
		}
		if same && x.watch != nil && x.watch.sideID != "" {
			watchers[x.watch.sideID] = true
		}
		x.mu.Unlock()
	}
	keep := s.Sessions[:0]
	for _, x := range s.Sessions {
		if watchers[x.ID] && dexIdle(x) {
			continue
		}
		if id, ok := tabs[x.ID]; ok {
			x.Owner = &actOwner{Tool: "explorer", Session: id}
		}
		if s.Engine == dexValkey && x.Owner != nil {
			dexVkOwnText(s, x, list)
		}
		keep = append(keep, x)
	}
	s.Sessions = keep
}

func (a *App) handleDexActivityExplain(w http.ResponseWriter, r *http.Request) {
	var in struct{ Session, Statement, Database, Server string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<18)).Decode(&in); err != nil || !dexNumericID.MatchString(in.Session) && !dexMongoOpID.MatchString(in.Session) {
		writeErr(w, http.StatusBadRequest, "session is an id as the activity list gives it")
		return
	}
	a.dexWithConn(w, r, r.PathValue("cid"), 15, func(ctx context.Context, ad dexAdapter, t dexTarget) {
		if in.Server != "" && dexThroughProxy(t) { // the session is that server's
			m, err := a.dexOpenServer(ctx, t, in.Server)
			if err != nil {
				writeJSON(w, http.StatusOK, map[string]any{"error": dexAsDexError(t.Conn.Engine, err)})
				return
			}
			defer m.Close()
			ad = m
		}
		plan, err := dexExplainRunning(ctx, ad, in.Session, in.Statement, in.Database)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": dexAsDexError(t.Conn.Engine, err)})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"plan": plan})
	})
}

func dexExplainRunning(ctx context.Context, ad dexAdapter, session, stmt, database string) (string, error) {
	// EXPLAIN takes the locks the statement needs, so behind the same lock it would wait too.
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if m, ok := ad.(*dexMongoAdapter); ok {
		return dexMongoExplainRunning(ctx, m, session, stmt, database)
	}
	if !dexNumericID.MatchString(session) {
		return "", fmt.Errorf("a session is named by its number")
	}
	r, err := dexReaderOn(ctx, ad, database)
	if err != nil {
		return "", err
	}
	defer r.Close()
	text := func(set dexResultSet) string {
		var out []string
		if len(set.Columns) > 1 {
			names := make([]string, len(set.Columns))
			for i, c := range set.Columns {
				names[i] = c.Name
			}
			out = append(out, strings.Join(names, "\t"))
		}
		for _, row := range set.Rows {
			cells := make([]string, len(row))
			for i, v := range row {
				cells[i] = dexLongText(v)
			}
			out = append(out, strings.Join(cells, "\t"))
		}
		return strings.Join(out, "\n")
	}
	switch ad.(type) {
	case *dexMySQLAdapter:
		// The order and the reasons are handleActivityExplain's.
		fail := ""
		for _, q := range []string{"EXPLAIN FORMAT=TREE FOR CONNECTION ", "EXPLAIN FORMAT=TRADITIONAL FOR CONNECTION ", "EXPLAIN FOR CONNECTION ", "SHOW EXPLAIN FOR "} {
			set, err := r.read(ctx, q+session)
			if err != nil {
				if e := err.Error(); fail == "" || !strings.Contains(e, "1064") {
					fail = e
				}
				continue
			}
			if out := text(set); out != "" && !strings.Contains(out, "not executable by iterator executor") {
				return out, nil
			}
		}
		return explainRefusal(fail, stmt), nil
	case *dexPGAdapter:
		stmt = strings.TrimSpace(strings.TrimRight(dexStripLeadingComments(stmt), "; \n"))
		if stmt == "" || strings.Contains(stmt, "$1") || len(dexSplitFor(dexPostgres, stmt)) != 1 {
			return "", fmt.Errorf("this statement cannot be explained from its text: it has bind parameters, or it is several statements")
		}
		// The first word decides, so that nothing given here turns EXPLAIN into EXPLAIN ANALYZE.
		switch dexFirstWord(stmt) {
		case "SELECT", "WITH", "INSERT", "UPDATE", "DELETE", "MERGE", "TABLE", "VALUES":
		default:
			return "", fmt.Errorf("only a SELECT, INSERT, UPDATE, DELETE or MERGE has a plan")
		}
		set, err := r.read(ctx, "EXPLAIN "+stmt)
		if err != nil {
			if ctx.Err() != nil {
				return "No plan: explaining this statement needs the same table locks it is waiting for. Try again once the blocker is gone.", nil
			}
			return "", err
		}
		return text(set), nil
	}
	return "", fmt.Errorf("Valkey runs each command one way, so it has no plan to show")
}

// dexIntText reads a figure for a comparison, 0 when it is not one.
func dexIntText(s string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return n
}
