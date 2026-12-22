package main

// Database Explorer — Across members: what every server is doing, in one list, and one check on all
// of them.
//
// Each member's activity is read as the Activity page reads one server's. A session's id means
// something on its own server only, so here it is led by the member's name; the id and the
// connection to end it on travel beside it. On a cluster a session can also wait for another
// member: that is worked out from what each says (dexClusterWaits), and only where it can be known.

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

type dexClusterActivity struct {
	dexActivityView
	Cluster  dexCluster `json:"cluster"`
	SpreadMs float64    `json:"spreadMs"`
}

// dexFlow is what a Galera member says about being held up.
type dexFlow struct {
	Paused    bool  // writes are held here
	Requested bool  // this member asked for the pause
	Queue     int64 // write sets waiting to be applied
}

func dexReadFlow(ctx context.Context, ad dexAdapter) dexFlow {
	st, _ := dexPairs(ctx, ad, "SHOW GLOBAL STATUS WHERE Variable_name IN ("+dexNames("wsrep_flow_control_status", "wsrep_flow_control_active", "wsrep_flow_control_requested", "wsrep_local_recv_queue")+")")
	yes := func(v string) bool { return strings.EqualFold(v, "ON") || strings.EqualFold(v, "true") }
	return dexFlow{Paused: yes(dexFirst(st, "wsrep_flow_control_status", "wsrep_flow_control_active")), Requested: yes(st["wsrep_flow_control_requested"]),
		Queue: dexIntText(st["wsrep_local_recv_queue"])}
}

func dexMemberSession(label, id string) string { return label + ":" + id }

// GET /api/dbexplorer/connections/{cid}/members/activity
func (a *App) handleDexMembersActivity(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	c, ok := a.dexMembersOf(w, r, ctx)
	if !ok {
		return
	}
	if len(c.Members) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"cluster": c})
		return
	}
	type one struct {
		v    *dexActivityView
		flow dexFlow
	}
	start := time.Now()
	fan := dexFan(ctx, a, c.Members, dexFanReadTime, func(ctx context.Context, _ int, t dexTarget, ad dexAdapter) (one, error) {
		var o one
		var err error
		if o.v, err = dexActivity(ctx, ad, t, r.URL.Query().Get("database")); err == nil && c.MultiWriter && t.Conn.Engine == dexMySQL {
			o.flow = dexReadFlow(ctx, ad)
		}
		return o, err
	})
	views, flows := make([]*dexActivityView, len(fan)), make([]dexFlow, len(fan))
	for i, f := range fan {
		c.Members[i].Error, views[i], flows[i] = f.Err, f.Val.v, f.Val.flow
	}
	out := dexMergeActivity(c, views, flows)
	out.SpreadMs = dexSpread(fan)
	out.At, out.CostMs = time.Now().UnixMilli(), time.Since(start).Milliseconds()
	writeJSON(w, http.StatusOK, out)
}

func dexMergeActivity(c dexCluster, views []*dexActivityView, flows []dexFlow) *dexClusterActivity {
	out := &dexClusterActivity{Cluster: c}
	all := &actSnapshot{Engine: c.Engine, Sessions: []*actSession{}, Waits: []actWait{}, DDL: []actDDL{}}
	out.actSnapshot, out.Held, out.Queries = all, []dexHeldBack{}, []string{}
	waits := dexClusterWaits(c, views, flows)
	for i, v := range views {
		if v == nil {
			continue
		}
		label := c.Members[i].Label
		id := func(s string) string {
			if s == "" {
				return ""
			}
			return dexMemberSession(label, s)
		}
		ids := func(in []string) []string {
			out := make([]string, len(in))
			for k, s := range in {
				out[k] = id(s)
			}
			return out
		}
		for _, x := range v.Sessions {
			y := *x
			y.ID, y.Member, y.MemberID, y.MemberSession, y.BlockedBy = id(x.ID), label, c.Members[i].ID, x.ID, ids(x.BlockedBy)
			if !v.CanEnd {
				y.Killable = false
			}
			all.Sessions = append(all.Sessions, &y)
		}
		for _, x := range v.Waits {
			x.Waiter, x.Blocker = id(x.Waiter), id(x.Blocker)
			all.Waits = append(all.Waits, x)
		}
		for _, x := range v.DDL {
			x.Session, x.Queue = id(x.Session), ids(x.Queue)
			all.DDL = append(all.DDL, x)
		}
		for _, h := range v.Held {
			h.Label, h.Session = label+": "+h.Label, id(h.Session)
			out.Held = append(out.Held, h)
		}
		for _, n := range v.Notes {
			all.Notes = append(all.Notes, label+": "+n)
		}
		for _, q := range v.Queries {
			if !slices.Contains(out.Queries, q) {
				out.Queries = append(out.Queries, q)
			}
		}
		out.CanEnd = out.CanEnd || v.CanEnd
	}
	by := map[string]*actSession{}
	for _, x := range all.Sessions {
		by[x.ID] = x
	}
	for _, x := range waits {
		all.Waits = append(all.Waits, x)
		if s := by[x.Waiter]; s != nil {
			s.Waiting = true
			if x.Blocker != "" {
				s.BlockedBy = append(s.BlockedBy, x.Blocker)
			}
		}
	}
	return out
}

var (
	// A session that has handed its write set to the cluster, or is about to.
	dexReGaleraCommit = regexp.MustCompile(`(?i)wsrep.*(commit|certif|replicat|initiating|preparing|flow)|waiting for certification`)
	// A schema change waiting for its turn on every member.
	dexReGaleraTOI = regexp.MustCompile(`(?i)(isolation|total order|\bTOI\b)`)
	dexReSemiSync  = regexp.MustCompile(`(?i)semi-?sync ack`)
)

// dexClusterWaits are the waits of one member's sessions on another member. The kind is "cluster", and
// Object says what is waited for in words. A blocker is named only when that member says who it is.
//
// On Galera a row lock never reaches another member: a conflicting write is refused at its commit.
// What does hold a commit up is flow control, asked for by a member whose appliers are behind, and
// there a session of that member can be what stops the applier (FLUSH TABLES WITH READ LOCK, a
// backup, an open transaction in the way of a schema change).
func dexClusterWaits(c dexCluster, views []*dexActivityView, flows []dexFlow) []actWait {
	var out []actWait
	wait := func(i int, s *actSession, blocker, object string) {
		t := s.TimeSec
		out = append(out, actWait{Waiter: dexMemberSession(c.Members[i].Label, s.ID), Blocker: blocker, Kind: "cluster", Object: object, WaitSec: &t})
	}
	// Who is behind: the member that asked for the pause, or the one with the longest queue.
	slow := -1
	paused := false
	for i, f := range flows {
		paused = paused || f.Paused || f.Requested
		if views[i] != nil && (f.Requested && (slow < 0 || !flows[slow].Requested || f.Queue > flows[slow].Queue) || slow < 0 && f.Queue > 0 ||
			slow >= 0 && !flows[slow].Requested && f.Queue > flows[slow].Queue) {
			slow = i
		}
	}
	// What stops that member's appliers, when it is a session of its own.
	stops := ""
	if slow >= 0 {
		stops = dexApplierBlocker(c.Members[slow].Label, views[slow])
	}
	for i, v := range views {
		if v == nil {
			continue
		}
		waiting := map[string]bool{}
		for _, w := range v.Waits {
			waiting[w.Waiter] = true
		}
		for _, s := range v.Sessions {
			if waiting[s.ID] || dexSystemSession(s) {
				continue
			}
			switch {
			case dexReSemiSync.MatchString(s.State):
				wait(i, s, "", "a replica to confirm the commit (semi-synchronous replication)")
			case c.Engine == dexPostgres && strings.Contains(s.State, "SyncRep"):
				wait(i, s, "", "a synchronous standby to confirm the commit")
			case !c.MultiWriter || c.Engine != dexMySQL:
			case dexReGaleraTOI.MatchString(s.State):
				blocker := ""
				for j, o := range views {
					if o == nil || j == i {
						continue
					}
					for _, d := range o.DDL {
						if x := dexSessionOf(o, d.Session); x != nil && !dexSystemSession(x) {
							blocker = dexMemberSession(c.Members[j].Label, d.Session)
						}
					}
				}
				wait(i, s, blocker, "a schema change that runs on every member")
			case paused && dexReGaleraCommit.MatchString(s.State):
				what := "flow control: a member is behind"
				if slow >= 0 {
					what = fmt.Sprintf("flow control: %s has %d write sets waiting", c.Members[slow].Label, flows[slow].Queue)
				}
				wait(i, s, stops, what)
			}
		}
	}
	return out
}

func dexSystemSession(s *actSession) bool {
	return s.User == "system user" || s.User == "event_scheduler" || s.Command == "replication"
}

func dexSessionOf(v *dexActivityView, id string) *actSession {
	for _, s := range v.Sessions {
		if s.ID == id {
			return s
		}
	}
	return nil
}

// dexApplierBlocker is the session an applier of this member waits for, "" when none does.
func dexApplierBlocker(label string, v *dexActivityView) string {
	for _, w := range v.Waits {
		if a := dexSessionOf(v, w.Waiter); a == nil || !dexSystemSession(a) || w.Blocker == "" {
			continue
		}
		if b := dexSessionOf(v, w.Blocker); b != nil && !dexSystemSession(b) {
			return dexMemberSession(label, w.Blocker)
		}
	}
	return ""
}

// ---------------------------------------------------------------- one check on every member

type dexMemberCheck struct {
	ID       string    `json:"id"`
	Label    string    `json:"label"`
	Server   string    `json:"server,omitempty"`
	Verified bool      `json:"verified"`
	Rows     int       `json:"rows"`
	Notes    int       `json:"notes"`
	Reason   string    `json:"reason,omitempty"`
	Error    *dexError `json:"error,omitempty"`
}

type dexMembersCheck struct {
	Statement string           `json:"statement"`
	Members   []dexMemberCheck `json:"members"`
	Result    dexResult        `json:"result"`
	Notes     []dexCheckNote   `json:"notes"`
	SpreadMs  float64          `json:"spreadMs"`
}

func (a *App) handleDexMembersCheck(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var in struct {
		ConnectionID string   `json:"connectionId"`
		CheckID      string   `json:"checkId"`
		Database     string   `json:"database"`
		Scope        string   `json:"scope"`
		Members      []string `json:"members"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	ck, ok := dexCheckByID(in.CheckID)
	if !ok {
		writeErr(w, http.StatusNotFound, "there is no such check")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	t, err := a.dexResolve(ctx, in.ConnectionID)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	c := a.dexClusterOf(ctx, t)
	if err := c.pick(in.Members); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(in.Members) == 0 && ck.Engine == dexMongoDB {
		// A config server's own figures are about metadata; it is asked when it is named.
		c.Members = slices.DeleteFunc(c.Members, func(m dexMember) bool { return m.Config })
	}
	fan := dexFan(ctx, a, c.Members, 60*time.Second, func(ctx context.Context, _ int, t dexTarget, ad dexAdapter) (dexCheckResult, error) {
		s, err := dexCheckAsk(ctx, ad, t.Conn.Engine)
		if err != nil {
			return dexCheckResult{}, err
		}
		return dexRunCheck(a.dexCheckOn(ctx, t), ad, s, &ck, in.Database, in.Scope), nil
	})
	out := dexMergeChecks(c, fan)
	out.SpreadMs = dexSpread(fan)
	writeJSON(w, http.StatusOK, out)
}

// dexMergeChecks is one result of every member's rows, each led by the member it is from, with the
// notes on the rows they belong to.
func dexMergeChecks(c dexCluster, fan []dexFanned[dexCheckResult]) dexMembersCheck {
	out := dexMembersCheck{Members: []dexMemberCheck{}, Notes: []dexCheckNote{}, Result: dexResult{Engine: c.Engine, Limit: dexDefaultLimit}}
	set := dexResultSet{Kind: dexSetRows, Columns: []dexColumn{{Name: "member", SemanticType: dexSemString}}, Rows: [][]any{}}
	at := map[string]int{}
	any1 := false
	for i, f := range fan {
		m := dexMemberCheck{ID: c.Members[i].ID, Label: c.Members[i].Label, Server: f.Val.Server.Label, Verified: f.Val.Verified, Reason: f.Val.Reason, Notes: len(f.Val.Notes), Error: f.Err}
		if m.Error == nil {
			m.Error = f.Val.Result.Error
		}
		if out.Statement == "" {
			out.Statement = f.Val.Statement
		}
		out.Result.DurationMs = math.Max(out.Result.DurationMs, f.Val.Result.DurationMs)
		if len(f.Val.Result.Sets) > 0 {
			any1 = true
			s := f.Val.Result.Sets[0]
			pos := make([]int, len(s.Columns))
			for k, col := range s.Columns {
				p, ok := at[col.Name]
				if !ok {
					p = len(set.Columns)
					at[col.Name] = p
					set.Columns = append(set.Columns, col)
				}
				pos[k] = p
			}
			for _, n := range f.Val.Notes {
				n.Row += len(set.Rows)
				out.Notes = append(out.Notes, n)
			}
			for _, r := range s.Rows {
				row := make([]any, len(set.Columns))
				row[0] = c.Members[i].Label
				for k, v := range r {
					if k < len(pos) {
						row[pos[k]] = v
					}
				}
				set.Rows = append(set.Rows, row)
			}
			m.Rows = len(s.Rows)
			set.Truncated = set.Truncated || s.Truncated
		}
		out.Members = append(out.Members, m)
	}
	for i, r := range set.Rows { // a later member can have brought columns of its own
		for len(r) < len(set.Columns) {
			r = append(r, nil)
		}
		set.Rows[i] = r
	}
	set.RowCount, set.Statement = len(set.Rows), out.Statement
	if any1 {
		out.Result.Sets = []dexResultSet{set}
	}
	return out
}
