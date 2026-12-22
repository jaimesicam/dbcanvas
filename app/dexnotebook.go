package main

// Database Explorer — Notebook: a page of text, statements and their results.
//
// A notebook is one JSON file in ~/.dbcanvas/notebooks, so it can be copied, kept in a repository
// and run from the command line (cmd_notebook.go). The page runs the cells itself, through the
// same sessions and queries as a tab (web/src/lib/dbxNotebook.js), and saves what they returned;
// the server keeps, maps to another stack and exports (dexnotebook_export.go).
//
// The file never holds a password: a statement with one is written masked, and as it was typed
// only in the sealed dex_state, so the notebook still runs here and a copied file gives nothing
// away.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// dexNotebookDir is where notebooks are kept; main sets it.
var dexNotebookDir = filepath.Join(os.TempDir(), "dbcanvas-notebooks")

const (
	dexNbMaxBytes = 16 << 20
	dexNbMaxCells = 300
	dexNbMaxRows  = 200  // rows kept of a result
	dexNbMaxCell  = 2000 // characters kept of a value
	dexNbMaxText  = 256 << 10
)

// The kinds of cell.
const (
	dexCellNote  = "note"  // text, in Markdown
	dexCellQuery = "query" // a statement, its connection and its result
	dexCellChart = "chart" // a drawing of another cell's result
	dexCellCheck = "check" // a check of the Checks page, by its id
	dexCellRun   = "run"   // a Query Runner scenario or run, and its outcome
	dexCellWatch = "watch" // a read run again every few seconds, and its readings
	dexCellKept  = "kept"  // something added from another page, kept as it was
)

type dexNotebook struct {
	V         int         `json:"v"`
	ID        string      `json:"id"`
	Title     string      `json:"title"`
	CreatedAt string      `json:"createdAt"`
	UpdatedAt string      `json:"updatedAt"`
	Rev       int64       `json:"rev"`
	Cells     []dexNbCell `json:"cells"`
}

type dexNbCell struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title,omitempty"`
	// Text is the note, or the statement: SQL, a Valkey command, MongoDB's shell text or its
	// request as JSON.
	Text         string `json:"text,omitempty"`
	ConnectionID string `json:"connectionId,omitempty"`
	Connection   string `json:"connection,omitempty"` // stack · node, for reading it when the stack is gone
	Engine       string `json:"engine,omitempty"`
	Database     string `json:"database,omitempty"`
	Schema       string `json:"schema,omitempty"`
	Limit        int    `json:"limit,omitempty"`
	Explain      bool   `json:"explain,omitempty"`  // ask for the plan instead of running it
	Measured     bool   `json:"measured,omitempty"` // … and run it, for the rows and time of each step
	// Params are the values of the statement's :name parameters, and the types picked for them.
	Params     map[string]any    `json:"params,omitempty"`
	ParamTypes map[string]string `json:"paramTypes,omitempty"`
	// EveryS and ForS are a watch's interval and duration, in seconds.
	EveryS int         `json:"everyS,omitempty"`
	ForS   int         `json:"forS,omitempty"`
	Watch  *dexNbWatch `json:"watch,omitempty"`
	// Scenario is a saved Query Runner scenario by name, or Spec its cards; Servers says which
	// connection a card goes to, by the card's id. One that is not there goes to ConnectionID.
	Scenario string                 `json:"scenario,omitempty"`
	Spec     *qrScenario            `json:"spec,omitempty"`
	Servers  map[string]dexNbServer `json:"servers,omitempty"`
	// Locks, Plans and Picture (an SVG drawing; Text is the same as Mermaid text) are what a kept
	// cell shows besides a result.
	Locks   []dexNbLock `json:"locks,omitempty"`
	Plans   []dexNbPlan `json:"plans,omitempty"`
	Picture string      `json:"picture,omitempty"`
	// Ref is a check's id, or that of the Query Runner run whose outcome is kept.
	Ref   string      `json:"ref,omitempty"`
	From  string      `json:"from,omitempty"` // kept: the page it came from
	Lang  string      `json:"lang,omitempty"` // kept: what Text is written in, when not the engine's language
	Chart *dexNbChart `json:"chart,omitempty"`
	Run   *dexNbRun   `json:"run,omitempty"`
	// Result is what the cell returned when it last ran where it is bound; Other when the
	// notebook last ran on another stack, beside it.
	Result *dexNbResult `json:"result,omitempty"`
	Other  *dexNbResult `json:"other,omitempty"`
	// Masked: the file has a password masked and what was typed is not on this machine.
	Masked bool `json:"masked,omitempty"`
}

type dexNbResult struct {
	At         string         `json:"at"`
	Connection string         `json:"connection,omitempty"`
	Server     string         `json:"server,omitempty"` // who answered, as it calls itself
	Product    string         `json:"product,omitempty"`
	Version    string         `json:"version,omitempty"`
	Database   string         `json:"database,omitempty"`
	DurationMs float64        `json:"durationMs"`
	Sets       []dexResultSet `json:"sets,omitempty"`
	Warnings   []string       `json:"warnings,omitempty"`
	Error      *dexError      `json:"error,omitempty"`
	// Marks are the cells of the first set that were marked as different: row and column.
	Marks [][2]int `json:"marks,omitempty"`
}

// dexNbChart is a chart as it was drawn: the cell it reads, the builder's settings, and the points.
type dexNbChart struct {
	From   string          `json:"from"`
	Spec   json.RawMessage `json:"spec,omitempty"`
	Points []dexNbPoint    `json:"points,omitempty"`
	Note   string          `json:"note,omitempty"`
}

type dexNbPoint struct {
	X      string   `json:"x"`
	Series string   `json:"series,omitempty"`
	Y      *float64 `json:"y"`
}

// dexNbRun is a Query Runner run's outcome, a line for each card.
type dexNbRun struct {
	ID         string         `json:"id,omitempty"`
	Phase      string         `json:"phase,omitempty"`
	Message    string         `json:"message,omitempty"`
	Scenario   string         `json:"scenario,omitempty"`
	Outcome    string         `json:"outcome"`
	Start      string         `json:"start,omitempty"`
	DurationMs int64          `json:"durationMs,omitempty"`
	Cards      []dexNbRunCard `json:"cards,omitempty"`
	Expect     []string       `json:"expect,omitempty"`
}

type dexNbRunCard struct {
	Label     string  `json:"label"`
	Server    string  `json:"server,omitempty"`
	SQL       string  `json:"sql,omitempty"`
	Sessions  int     `json:"sessions"`
	Completed int64   `json:"completed"`
	Failed    int64   `json:"failed"`
	P50Ms     float64 `json:"p50Ms"`
	P95Ms     float64 `json:"p95Ms"`
	Errors    string  `json:"errors,omitempty"`
	Waits     string  `json:"waits,omitempty"` // what its sessions were seen waiting for
}

var dexNbIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,60}$`)

// dexNbTidy bounds and masks a notebook in place, and returns the statements as they were typed
// for the cells where that changed them.
func dexNbTidy(nb *dexNotebook) (map[string]string, error) {
	nb.V = 1
	if nb.Title = strings.TrimSpace(nb.Title); nb.Title == "" {
		nb.Title = "Notebook"
	}
	nb.Title = dexCut(nb.Title, 200)
	if len(nb.Cells) > dexNbMaxCells {
		return nil, fmt.Errorf("a notebook holds at most %d cells", dexNbMaxCells)
	}
	if nb.Cells == nil {
		nb.Cells = []dexNbCell{}
	}
	typed := map[string]string{}
	seen := map[string]bool{}
	for i := range nb.Cells {
		c := &nb.Cells[i]
		switch c.Kind {
		case dexCellNote, dexCellQuery, dexCellChart, dexCellCheck, dexCellRun, dexCellKept, dexCellWatch:
		default:
			return nil, fmt.Errorf("cell %d: there is no cell of kind %q", i+1, c.Kind)
		}
		if !dexNbIDRe.MatchString(c.ID) || seen[c.ID] {
			c.ID = "c" + randHex(4)
		}
		seen[c.ID] = true
		if len(c.Text) > dexNbMaxText {
			return nil, fmt.Errorf("cell %d is longer than %d kB", i+1, dexNbMaxText>>10)
		}
		if m := dexMaskText(c.Engine, c.Text); m != c.Text {
			if !dexIsMasked(c.Text) {
				typed[c.ID] = c.Text
			}
			c.Text = m
		}
		c.Masked = false
		for _, r := range []*dexNbResult{c.Result, c.Other} {
			dexNbTidyResult(c.Engine, r)
		}
		dexNbMaskExtras(c, typed)
		if c.Run != nil {
			for j := range c.Run.Cards {
				c.Run.Cards[j].SQL = dexMaskText("", c.Run.Cards[j].SQL)
				c.Run.Cards[j].Errors = dexMaskText("", c.Run.Cards[j].Errors)
			}
		}
		if c.Chart != nil && len(c.Chart.Points) > 500 {
			c.Chart.Points = c.Chart.Points[:500]
		}
	}
	return typed, nil
}

func dexNbTidyResult(engine string, r *dexNbResult) {
	if r == nil {
		return
	}
	if r.Error != nil {
		r.Error.Message, r.Error.Display = dexMaskText(engine, r.Error.Message), dexMaskText(engine, r.Error.Display)
		r.Error.Detail, r.Error.Hint = dexMaskText(engine, r.Error.Detail), dexMaskText(engine, r.Error.Hint)
	}
	for i := range r.Warnings {
		r.Warnings[i] = dexMaskText(engine, r.Warnings[i])
	}
	for i := range r.Sets {
		set := &r.Sets[i]
		if len(set.Rows) > dexNbMaxRows {
			set.Rows, set.Truncated = set.Rows[:dexNbMaxRows], true
		}
		dexMaskSet(engine, set)
		for _, row := range set.Rows {
			for j, v := range row {
				if s, ok := v.(string); ok {
					row[j] = dexCut(s, dexNbMaxCell)
				}
			}
		}
	}
}

// ---------------------------------------------------------------- files

var dexNbMu sync.Mutex

func dexNbPath(id string) string { return filepath.Join(dexNotebookDir, id+".json") }

func dexNbRead(id string) (dexNotebook, error) {
	var nb dexNotebook
	if !dexNbIDRe.MatchString(id) {
		return nb, os.ErrNotExist
	}
	b, err := os.ReadFile(dexNbPath(id))
	if err != nil {
		return nb, err
	}
	if err := json.Unmarshal(b, &nb); err != nil {
		return nb, fmt.Errorf("%s does not read: %v", id+".json", err)
	}
	nb.ID = id // a file copied under another name is another notebook
	if nb.Cells == nil {
		nb.Cells = []dexNbCell{}
	}
	return nb, nil
}

func dexNbState(id string) string { return "notebook:" + id }

// dexNbLoad is a notebook with its statements as they were typed, where this machine has them.
func (a *App) dexNbLoad(id string) (dexNotebook, error) {
	nb, err := dexNbRead(id)
	if err != nil {
		return nb, err
	}
	typed := map[string]string{}
	if v, err := a.store.DexState(dexNbState(id)); err == nil && v != "" {
		json.Unmarshal([]byte(v), &typed)
	}
	for i := range nb.Cells {
		c := &nb.Cells[i]
		// Only while the file still says the same: it may have been edited by hand.
		if t, ok := typed[c.ID]; ok && dexMaskText(c.Engine, t) == c.Text {
			c.Text = t
		}
		dexNbUnmask(c, typed)
		c.Masked = dexNbMasked(c)
	}
	return nb, nil
}

// dexNbRevAt is a file's revision as it was last read, so that a page asking every few seconds
// whether it has changed does not have it read each time.
type dexNbRevAt struct {
	mod time.Time
	rev int64
}

var dexNbRevs = map[string]dexNbRevAt{} // under dexNbMu

// dexNbIsAt: the notebook is still at this revision. The caller holds dexNbMu.
func dexNbIsAt(id string, rev int64) bool {
	if !dexNbIDRe.MatchString(id) {
		return false
	}
	fi, err := os.Stat(dexNbPath(id))
	if err != nil {
		delete(dexNbRevs, id)
		return false
	}
	at, ok := dexNbRevs[id]
	if !ok || !at.mod.Equal(fi.ModTime()) {
		nb, err := dexNbRead(id)
		if err != nil {
			return false
		}
		at = dexNbRevAt{fi.ModTime(), nb.Rev}
		dexNbRevs[id] = at
	}
	return at.rev == rev
}

// dexNbHides: the caller is a guest of a shared session who is not shown secrets.
func dexNbHides(r *http.Request) bool {
	p, ok := principalOf(r)
	return ok && p.Guest != nil && p.Guest.HideSecrets
}

// dexNbRestore puts back what was typed where a save still has the mask it was shown, so that a
// guest who does not see a password does not lose it. The caller holds dexNbMu.
func (a *App) dexNbRestore(nb *dexNotebook) {
	typed := map[string]string{}
	if v, err := a.store.DexState(dexNbState(nb.ID)); err != nil || v == "" || json.Unmarshal([]byte(v), &typed) != nil {
		return
	}
	for i := range nb.Cells {
		c := &nb.Cells[i]
		if t, ok := typed[c.ID]; ok && t != c.Text && dexMaskText(c.Engine, t) == c.Text {
			c.Text = t
		}
		for k, v := range c.Params {
			if v == secretMask {
				c.Params[k] = dexMask
			}
		}
		dexNbUnmask(c, typed)
	}
}

// dexNbStore writes a notebook. The caller holds dexNbMu.
func (a *App) dexNbStore(nb *dexNotebook) error {
	typed, err := dexNbTidy(nb)
	if err != nil {
		return err
	}
	nb.Rev++
	nb.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	b, err := json.MarshalIndent(nb, "", " ")
	if err != nil {
		return err
	}
	if len(b) > dexNbMaxBytes {
		return fmt.Errorf("the notebook is larger than %d MB: remove some results", dexNbMaxBytes>>20)
	}
	keep := ""
	if len(typed) > 0 {
		j, _ := json.Marshal(typed)
		keep = string(j)
	}
	if err := a.store.DexSetState(dexNbState(nb.ID), keep); err != nil {
		return err
	}
	if err := os.MkdirAll(dexNotebookDir, 0o700); err != nil {
		return err
	}
	// Written beside and renamed, so a full disk never leaves half a notebook.
	tmp := dexNbPath(nb.ID) + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, dexNbPath(nb.ID))
}

type dexNbEntry struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updatedAt"`
	Cells     int    `json:"cells"`
	Problem   string `json:"problem,omitempty"` // the file does not read
}

func dexNbList() []dexNbEntry {
	out := []dexNbEntry{}
	files, _ := filepath.Glob(filepath.Join(dexNotebookDir, "*.json"))
	for _, f := range files {
		id := strings.TrimSuffix(filepath.Base(f), ".json")
		nb, err := dexNbRead(id)
		if os.IsNotExist(err) {
			continue
		}
		e := dexNbEntry{ID: id, Title: nb.Title, UpdatedAt: nb.UpdatedAt, Cells: len(nb.Cells)}
		if err != nil {
			e.Title, e.Problem = id, err.Error()
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt > out[j].UpdatedAt })
	return out
}

// ---------------------------------------------------------------- another stack

// dexNbAsks lists the connections a cell runs on. One without a connection (a check of a notebook
// that ships) asks for its engine's, under the key ":engine".
func dexNbAsks(c *dexNbCell) []dexNbServer {
	switch c.Kind {
	case dexCellQuery, dexCellCheck, dexCellWatch:
		if c.ConnectionID == "" && c.Engine != "" {
			return []dexNbServer{{ConnectionID: ":" + c.Engine, Engine: c.Engine}}
		}
		return []dexNbServer{{c.ConnectionID, c.Connection, c.Engine}}
	case dexCellRun:
		out := []dexNbServer{{c.ConnectionID, c.Connection, c.Engine}}
		for _, s := range c.Servers {
			out = append(out, s)
		}
		sort.Slice(out[1:], func(i, j int) bool { return out[i+1].ConnectionID < out[j+1].ConnectionID })
		return out
	}
	return nil
}

// dexNbMap finds, for each connection a notebook names, the one that stands in for it in another
// stack: the same node when the stack is a copy, else the same name, else the same kind of
// endpoint, else what an application would connect to. nil where that stack has no such engine.
func dexNbMap(cells []dexNbCell, to []dexConnection) map[string]*dexConnection {
	out := map[string]*dexConnection{}
	used := map[string]bool{}
	for i := range cells {
		for _, ask := range dexNbAsks(&cells[i]) {
			if _, done := out[ask.ConnectionID]; done || ask.ConnectionID == "" {
				continue
			}
			best := dexNbStandIn(ask, to, used)
			if best != nil {
				used[best.ID] = true
			}
			out[ask.ConnectionID] = best
		}
	}
	return out
}

func dexNbStandIn(c dexNbServer, to []dexConnection, used map[string]bool) *dexConnection {
	ref, _ := dexParseID(c.ConnectionID)
	label := c.Connection
	if i := strings.LastIndex(label, " · "); i >= 0 {
		label = label[i+len(" · "):]
	}
	var best *dexConnection
	score := 0
	for i := range to {
		t := &to[i]
		if t.Engine != c.Engine {
			continue
		}
		tr, _ := dexParseID(t.ID)
		s := 1
		switch {
		case tr.Shape == ref.Shape && tr.Target == ref.Target && tr.Extra == ref.Extra:
			s = 40
		case label != "" && (t.Label == label || strings.HasSuffix(t.Label, " · "+label)):
			s = 30
		case tr.Shape == ref.Shape && tr.Extra == ref.Extra:
			s = 20
		case t.Preferred:
			s = 10
		}
		if !used[t.ID] {
			s += 2 // two nodes stay two nodes where there are two
		}
		if s > score {
			best, score = t, s
		}
	}
	return best
}

// ---------------------------------------------------------------- HTTP

func dexNotebookRoutes() []apiRoute {
	return append(dexNbCellRoutes(), []apiRoute{
		{Method: "GET", Path: "/api/dbexplorer/notebooks", Group: gExplorer, Handler: m((*App).handleDexNotebooks),
			Summary: "Your Database Explorer notebooks, the one changed last first."},
		{Method: "POST", Path: "/api/dbexplorer/notebooks", Group: gExplorer, Handler: m((*App).handleDexNotebookNew),
			Summary: "Make a notebook, empty with a {\"title\"} or from a notebook's file; it gets an id of its own."},
		{Method: "GET", Path: "/api/dbexplorer/notebooks/{nb}", Group: gExplorer, Handler: m((*App).handleDexNotebook),
			Summary: "One notebook with its cells and the results they kept. With ?since=REV and nothing saved since, only {\"rev\", \"same\": true}."},
		{Method: "PUT", Path: "/api/dbexplorer/notebooks/{nb}", Group: gExplorer, Handler: m((*App).handleDexNotebookSave),
			Summary: "Save a notebook. Send the rev it was read at: when it was changed since, the answer is 409 and nothing is written."},
		{Method: "DELETE", Path: "/api/dbexplorer/notebooks/{nb}", Group: gExplorer, Handler: m((*App).handleDexNotebookDelete),
			Summary: "Delete a notebook and its file."},
		{Method: "POST", Path: "/api/dbexplorer/notebooks/{nb}/cells", Group: gExplorer, Handler: m((*App).handleDexNotebookAdd),
			Summary: "Add a cell at the end of a notebook; the id latest is the one changed last, made when there is none."},
		{Method: "POST", Path: "/api/dbexplorer/notebooks/export", Group: gExplorer, ReadOnly: true, Handler: m((*App).handleDexNotebookExport),
			Summary: "A notebook as a write-up: {\"notebook\", \"format\", \"timings\", \"stackFile\"}, the format being md, html, or json for its own file. Passwords, addresses and hosts outside the stack are masked."},
		{Method: "POST", Path: "/api/dbexplorer/notebooks/targets", Group: gExplorer, ReadOnly: true, Handler: m((*App).handleDexNotebookTargets),
			Summary: "Which connections of another stack stand in for a notebook's: {\"notebook\", \"stackId\"} gives a connection for each connection id, or null."},
		{Method: "GET", Path: "/api/dbexplorer/history/groups", Group: gExplorer, Handler: m((*App).handleDexHistoryGroups),
			Summary: "The query history grouped by statement, values taken out: how often each ran, its median time and its last runs. Takes the same filters as the history."},
		{Method: "POST", Path: "/api/dbexplorer/history/{hid}/pin", Group: gExplorer, Handler: m((*App).handleDexPinHistory),
			Summary: "Pin a history entry, so it is neither pruned nor cleared, or unpin it: {\"pinned\": true}."},
		{Method: "GET", Path: "/api/dbexplorer/tabs", Group: gExplorer, Handler: m((*App).handleDexTabs),
			Summary: "The Explorer page's query tabs as they were left: connection, database and text, never results or sessions."},
		{Method: "PUT", Path: "/api/dbexplorer/tabs", Group: gExplorer, Handler: m((*App).handleDexSaveTabs),
			Summary: "Keep a window's query tabs, so they come back after a reload: the ones it changed in {\"tabs\"}, the ids it closed in {\"closed\"}. Tabs of other windows stay, and one that two windows changed is kept as a copy."},
	}...)
}

func (a *App) dexNbErr(w http.ResponseWriter, err error) {
	if errors.Is(err, os.ErrNotExist) {
		writeErr(w, http.StatusNotFound, "there is no such notebook")
		return
	}
	writeErr(w, http.StatusBadRequest, err.Error())
}

func (a *App) dexNbDecode(w http.ResponseWriter, r *http.Request, v any) bool {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return false
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, dexNbMaxBytes*2)).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "that is not a notebook, or it is too large")
		return false
	}
	return true
}

func (a *App) handleDexNotebooks(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	writeJSON(w, http.StatusOK, dexNbList())
}

func (a *App) handleDexNotebookNew(w http.ResponseWriter, r *http.Request) {
	var nb dexNotebook
	if !a.dexNbDecode(w, r, &nb) {
		return
	}
	dexNbMu.Lock()
	defer dexNbMu.Unlock()
	if err := a.dexNbCreate(&nb); err != nil {
		a.dexNbErr(w, err)
		return
	}
	a.dexNbAnswer(w, r, nb.ID)
}

func (a *App) dexNbCreate(nb *dexNotebook) error {
	nb.ID, nb.Rev = "nb-"+randHex(5), 0
	nb.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	return a.dexNbStore(nb)
}

// dexNbAnswer sends a notebook as it was kept, with the statements as typed.
func (a *App) dexNbAnswer(w http.ResponseWriter, r *http.Request, id string) {
	load := a.dexNbLoad
	if dexNbHides(r) {
		load = func(id string) (dexNotebook, error) {
			nb, err := dexNbRead(id)
			for i := range nb.Cells {
				nb.Cells[i].Masked = dexNbMasked(&nb.Cells[i])
			}
			return nb, err
		}
	}
	nb, err := load(id)
	if err != nil {
		a.dexNbErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nb)
}

func (a *App) handleDexNotebook(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	dexNbMu.Lock()
	defer dexNbMu.Unlock()
	id := r.PathValue("nb")
	if since, err := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64); err == nil && dexNbIsAt(id, since) {
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "rev": since, "same": true})
		return
	}
	a.dexNbAnswer(w, r, id)
}

func (a *App) handleDexNotebookSave(w http.ResponseWriter, r *http.Request) {
	var nb dexNotebook
	if !a.dexNbDecode(w, r, &nb) {
		return
	}
	dexNbMu.Lock()
	defer dexNbMu.Unlock()
	was, err := dexNbRead(r.PathValue("nb"))
	if err != nil {
		a.dexNbErr(w, err)
		return
	}
	if nb.Rev != was.Rev {
		writeErr(w, http.StatusConflict, "this notebook was changed in another window")
		return
	}
	nb.ID, nb.CreatedAt = was.ID, was.CreatedAt
	a.dexNbRestore(&nb)
	if err := a.dexNbStore(&nb); err != nil {
		a.dexNbErr(w, err)
		return
	}
	a.dexNbAnswer(w, r, nb.ID)
}

func (a *App) handleDexNotebookDelete(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	dexNbMu.Lock()
	defer dexNbMu.Unlock()
	id := r.PathValue("nb")
	if !dexNbIDRe.MatchString(id) {
		a.dexNbErr(w, os.ErrNotExist)
		return
	}
	if err := os.Remove(dexNbPath(id)); err != nil {
		a.dexNbErr(w, err)
		return
	}
	a.store.DexSetState(dexNbState(id), "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *App) handleDexNotebookAdd(w http.ResponseWriter, r *http.Request) {
	var cell dexNbCell
	if !a.dexNbDecode(w, r, &cell) {
		return
	}
	dexNbMu.Lock()
	defer dexNbMu.Unlock()
	id := r.PathValue("nb")
	var nb dexNotebook
	var err error
	if id == "latest" {
		for _, e := range dexNbList() {
			if e.Problem == "" {
				id = e.ID
				break
			}
		}
	}
	if id != "latest" {
		nb, err = a.dexNbLoad(id)
	}
	if err != nil {
		a.dexNbErr(w, err)
		return
	}
	nb.Cells = append(nb.Cells, cell)
	if id == "latest" {
		err = a.dexNbCreate(&nb)
	} else {
		err = a.dexNbStore(&nb)
	}
	if err != nil {
		a.dexNbErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": nb.ID, "title": nb.Title, "cell": nb.Cells[len(nb.Cells)-1].ID, "count": len(nb.Cells)})
}

func (a *App) handleDexNotebookTargets(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Notebook dexNotebook `json:"notebook"`
		StackID  int64       `json:"stackId"`
	}
	if !a.dexNbDecode(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	st, err := a.store.GetStack(in.StackID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "there is no stack "+strconv.FormatInt(in.StackID, 10))
		return
	}
	var conns []dexConnection
	for _, t := range a.dexStackTargets(ctx, st) {
		conns = append(conns, t.Conn)
	}
	writeJSON(w, http.StatusOK, map[string]any{"stackId": st.ID, "stack": st.Name, "targets": dexNbMap(in.Notebook.Cells, conns)})
}
