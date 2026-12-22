package main

// Database Explorer — a notebook's Query Runner cell: starting a saved scenario or the cards of a
// hand-off, and its outcome in a line per card, with what the card's sessions waited for.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// dexNbServer is the connection a card of a run goes to.
type dexNbServer struct {
	ConnectionID string `json:"connectionId"`
	Connection   string `json:"connection,omitempty"`
	Engine       string `json:"engine,omitempty"`
}

func dexNbCellRoutes() []apiRoute {
	return []apiRoute{
		{Method: "POST", Path: "/api/dbexplorer/notebooks/runs", Group: gExplorer, Handler: m((*App).handleDexNbRunStart),
			Summary: "Start a notebook's Query Runner cell: {\"cell\"} with a saved scenario's name or its cards, and the connection each card goes to. Returns the run's id."},
		{Method: "GET", Path: "/api/dbexplorer/notebooks/runs/{run}", Group: gExplorer, Handler: m((*App).handleDexNbRun),
			Summary: "A Query Runner run as a notebook keeps it: per card its runs, errors, p50, p95 and what its sessions were seen waiting for."},
		{Method: "GET", Path: "/api/dbexplorer/notebooks/builtin", Group: gExplorer, Handler: m((*App).handleDexNbBuiltins),
			Summary: "The notebooks that ship with DBCanvas: the health checks of each engine."},
		{Method: "POST", Path: "/api/dbexplorer/notebooks/builtin", Group: gExplorer, Handler: m((*App).handleDexNbBuiltinCopy),
			Summary: "Make a notebook of your own from one that ships with DBCanvas: {\"id\", \"connectionId\", \"database\"}. Its checks are set to that connection."},
	}
}

// dexNbRunnerNode is the Query Runner's id of the server a connection reaches (lib/dbxLoop.js
// runnerNodeId).
func dexNbRunnerNode(connID string) (int64, string, error) {
	ref, err := dexParseID(connID)
	if err != nil {
		return 0, "", err
	}
	switch ref.Shape {
	case dexShapeAIO:
		if strings.Contains(ref.Extra, ".") { // a port of a proxy inside the node (dexproxy.go)
			return ref.StackID, proxyTargetPrefix + connID, nil
		}
		return ref.StackID, ref.Target + aioTargetSep + ref.Extra, nil
	case dexShapeK8s:
		return ref.StackID, k8sTargetPrefix + ref.Target + "/" + ref.Extra, nil
	case dexShapeHAProxy, dexShapePgBounce, dexShapeProxySQL, dexShapeRouter:
		return ref.StackID, proxyTargetPrefix + connID, nil
	}
	return ref.StackID, ref.Target, nil
}

// dexNbScenario is the scenario a run cell starts: the cards it carries, or a saved one by name,
// with each card's server filled in from the cell.
func dexNbScenario(c *dexNbCell) (qrScenario, error) {
	var sc qrScenario
	switch {
	case c.Spec != nil:
		if dexNbMasked(c) {
			return sc, errors.New("a password in a card is masked: write it again to run the cell")
		}
		b, _ := json.Marshal(c.Spec) // a copy: the cell's own is not changed
		if err := json.Unmarshal(b, &sc); err != nil {
			return sc, err
		}
	case c.Scenario != "":
		s, _, err := qrReadScenarioFile(c.Scenario)
		if errors.Is(err, os.ErrNotExist) {
			return sc, fmt.Errorf("there is no Query Runner scenario called %q", c.Scenario)
		}
		if err != nil {
			return sc, fmt.Errorf("the scenario %q does not read: %v", c.Scenario, err)
		}
		sc = s
	default:
		return sc, errors.New("this cell names no scenario to run")
	}
	if len(sc.Faults) > 0 {
		return sc, errors.New("this scenario breaks a server on purpose, which is confirmed by hand: run it in the Query Runner, then pick that run here")
	}
	for i := range sc.Cards {
		k := &sc.Cards[i]
		if k.Skip {
			continue
		}
		id, engine := c.Servers[k.ID].ConnectionID, c.Servers[k.ID].Engine
		if id == "" && (k.StackID == 0 || k.NodeID == "") {
			if id, engine = c.ConnectionID, c.Engine; id == "" {
				return sc, fmt.Errorf("pick a connection: %s has no server of its own", qrLabelOf(*k))
			}
		}
		if id == "" {
			continue
		}
		if len(sc.Engines) > 0 && engine != "" && !slices.Contains(sc.Engines, engine) {
			return sc, fmt.Errorf("this scenario is written for %s, not for %s", strings.Join(sc.Engines, " and "), engine)
		}
		var err error
		if k.StackID, k.NodeID, err = dexNbRunnerNode(id); err != nil {
			return sc, err
		}
	}
	// A look at the locks whenever somebody starts to wait, so the outcome can say for what.
	ev := qrEvidenceSpec{}
	if sc.Evidence != nil {
		ev = *sc.Evidence
	}
	ev.Triggers = slices.Clone(ev.Triggers)
	for _, t := range []qrEvTrigger{{On: "counter", Counter: "lock_waits", Op: ">"}, {On: "counter", Counter: "mdl_pending", Op: ">"}, {On: "state", State: `\bLock:`}} {
		if !slices.Contains(ev.Triggers, t) { // the cards of a run started here have them already
			ev.Triggers = append(ev.Triggers, t)
		}
	}
	sc.Evidence = &ev
	return sc, nil
}

// dexNbRunOf is a run as a cell keeps it, a line for each card.
func dexNbRunOf(v *qrRunView) *dexNbRun {
	out := &dexNbRun{ID: v.ID, Phase: v.Phase, Scenario: v.Scenario, Outcome: firstNonEmpty(v.Outcome, v.Status, v.Phase),
		Message: v.Message, Start: v.Start, DurationMs: v.NowMs}
	waits := dexNbRunWaits(v)
	for _, c := range v.Cards {
		k := dexNbRunCard{Label: firstNonEmpty(c.Label, c.ID), Server: c.Server, SQL: c.SQL, Sessions: c.Threads,
			Completed: c.Totals.Completed, Failed: c.Totals.Failed, P50Ms: c.Totals.P50, P95Ms: c.Totals.P95, Waits: waits[c.ID]}
		if c.StackName != "" {
			k.Server = c.StackName + " · " + c.Server
		}
		var classes []string
		for e, n := range c.Totals.Errors {
			classes = append(classes, fmt.Sprintf("%s: %d", e, n))
		}
		sort.Strings(classes)
		k.Errors = strings.Join(classes, ", ")
		if c.Totals.Started == 0 {
			k.Errors = firstNonEmpty(k.Errors, c.Why)
		}
		out.Cards = append(out.Cards, k)
	}
	for _, e := range v.Expect {
		s := "Failed: "
		if e.Pass {
			s = "Passed: "
		}
		s += e.Line
		if e.Note != "" {
			s += " (" + e.Note + ")"
		}
		out.Expect = append(out.Expect, s)
	}
	return out
}

// dexNbRunWaits says for each card what its sessions were seen waiting for, from the run's
// evidence: the lock views at the moments a wait began and, on PostgreSQL, who blocked whom each
// second. A card whose server was not read has no entry.
func dexNbRunWaits(v *qrRunView) map[string]string {
	out := map[string]string{}
	if v.Evidence == nil {
		return out
	}
	seen := map[string]bool{}
	for _, s := range v.Evidence.Servers {
		for _, l := range s.Lane {
			seen[s.Key] = seen[s.Key] || l.Values["lock_waits"] > 0 || l.Values["mdl_pending"] > 0
		}
	}
	for _, s := range v.Evidence.Servers {
		card, who := map[string]string{}, map[string]string{}
		for _, c := range v.Cards {
			if fmt.Sprintf("%d/%s", c.StackID, c.NodeID) != s.Key {
				continue
			}
			if len(s.Lane) > 0 && len(c.ServerIDs) > 0 {
				out[c.ID] = "No lock wait was seen"
			}
			for _, id := range c.ServerIDs {
				pid := strconv.FormatInt(id, 10)
				card[pid], who[pid] = c.ID, firstNonEmpty(c.Label, c.ID)
			}
		}
		found := map[string][]string{}
		add := func(pid, what, holder string) {
			c, ok := card[pid]
			if !ok {
				return
			}
			switch {
			case holder == "" || holder == "NULL":
			case card[holder] == c:
				what += ", held by another of its own sessions"
			case who[holder] != "":
				what += ", held by " + who[holder]
			default:
				what += ", held by a session outside the run"
			}
			for _, x := range found[c] {
				if x == what {
					return
				}
			}
			found[c] = append(found[c], what)
		}
		// each reads the named columns of a section, where it has them all.
		each := func(sn *qrEvSnapshot, section string, cols []string, f func(v []string)) {
			t := qrEvFind(sn, section)
			if t == nil {
				return
			}
			at := make([]int, len(cols))
			for i, c := range cols {
				if at[i] = t.col(c); at[i] < 0 {
					return
				}
			}
			for _, r := range t.Rows {
				v := make([]string, len(at))
				for i, x := range at {
					if x < len(r) {
						v[i] = r[x]
					}
				}
				f(v)
			}
		}
		for _, sn := range s.Snapshots {
			each(sn, "sys.innodb_lock_waits", []string{"waiting_pid", "locked_table", "locked_index", "blocking_pid"}, func(v []string) {
				add(v[0], "A row lock on "+strings.ReplaceAll(v[1], "`", "")+", index "+v[2], v[3])
			})
			// Where many short waits follow each other sys's view, a join over moving parts, can miss
			// them all: the locks and the waits themselves are read as well.
			holder := map[string]string{}
			each(sn, "Row lock waits", []string{"REQUESTING_ID", "BLOCKING_ID"}, func(v []string) {
				if holder[v[0]] == "" {
					holder[v[0]] = v[1]
				}
			})
			each(sn, "Row locks", []string{"PROCESSLIST_ID", "OBJECT_SCHEMA", "OBJECT_NAME", "INDEX_NAME", "LOCK_STATUS"}, func(v []string) {
				if v[4] == "WAITING" {
					add(v[0], "A row lock on "+v[1]+"."+v[2]+", index "+v[3], holder[v[0]])
				}
			})
			each(sn, "sys.schema_table_lock_waits", []string{"waiting_pid", "object_schema", "object_name", "blocking_pid"}, func(v []string) {
				if v[0] != v[3] {
					add(v[0], "The metadata lock on "+v[1]+"."+v[2], v[3])
				}
			})
			table := map[string]string{}
			each(sn, "Locks", []string{"pid", "relation", "granted"}, func(v []string) {
				if strings.HasPrefix(v[2], "f") {
					table[v[0]] = v[1]
				}
			})
			each(sn, "Sessions", []string{"pid", "wait_event_type", "wait_event", "blocked_by"}, func(v []string) {
				if v[1] != "Lock" {
					return
				}
				what := "A lock (" + v[2] + ")"
				switch v[2] {
				case "transactionid":
					what = "A row another transaction changed"
				case "tuple":
					what = "A row others already wait for"
				case "relation":
					what = "A lock on table " + table[v[0]]
				}
				add(v[0], what, strings.SplitN(strings.Trim(v[3], "{}"), ",", 2)[0])
			})
		}
		// A wait that began and ended between two snapshots is still in the seconds.
		for _, l := range s.Lane {
			for _, pair := range l.Blocked {
				if pid := strconv.FormatInt(pair[0], 10); len(found[card[pid]]) == 0 {
					add(pid, "A lock", strconv.FormatInt(pair[1], 10))
				}
			}
		}
		if seen[s.Key] && len(found) == 0 {
			for _, c := range card {
				out[c] = "Lock waits were seen on the server, but not whose"
			}
		}
		for c, w := range found {
			// Said once with its holder, it is not said again without.
			w = slices.DeleteFunc(w, func(x string) bool {
				return slices.ContainsFunc(w, func(y string) bool { return strings.HasPrefix(y, x+", held by") })
			})
			if len(w) > 4 {
				w = append(w[:4:4], fmt.Sprintf("and %d more", len(w)-4))
			}
			out[c] = strings.Join(w, "; ")
		}
	}
	return out
}

func (a *App) handleDexNbRunStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Cell dexNbCell `json:"cell"`
	}
	if !a.dexNbDecode(w, r, &in) {
		return
	}
	sc, err := dexNbScenario(&in.Cell)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	run, problems := a.qrNewRun(sc)
	if problems.blocking() {
		qrWriteProblems(w, problems)
		return
	}
	qrRegister(run)
	run.launch()
	writeJSON(w, http.StatusOK, map[string]any{"runId": run.id})
}

func (a *App) handleDexNbRun(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	id := r.PathValue("run")
	if run := qrGet(id); run != nil {
		v := run.snapshot(0, true)
		writeJSON(w, http.StatusOK, dexNbRunOf(&v))
	} else if v := a.qrSavedView(id); v != nil {
		writeJSON(w, http.StatusOK, dexNbRunOf(v))
	} else {
		writeErr(w, http.StatusNotFound, "that run is no longer kept")
	}
}
