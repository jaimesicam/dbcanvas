package main

// Database Explorer: schema compare between two databases, on one server or two.
//
// Each side is read into the same shape: objects, and for a table its columns, indexes,
// constraints and options, each with its definition as the server writes it (Def) and the same
// text with what does not matter taken out (Norm), such as an integer's display width or the
// database's own name. Two things differ when their Norms do. The statements that would make one
// side like the other are written from the Defs, per engine (dexcompare_mysql.go,
// dexcompare_postgres.go, dexcompare_mongo.go). They are shown, never run.

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// dexCmpMaxTables bounds a side. Beyond it the compare refuses: half a database compared would
// report the other half as missing.
const dexCmpMaxTables = 1500

type dexCmpItem struct {
	Kind, Name string // column | index | constraint | foreign key | option
	Def, Norm  string
	Parts      map[string]string // the pieces a statement is built from
}

type dexCmpObj struct {
	Kind, Schema, Name string // Name is what the person sees; Base is the bare name
	Base               string
	Table              string // a trigger's table
	Def, Norm          string
	Parts              map[string]string
	Items              []dexCmpItem
}

type dexCmpSide struct {
	Connection string `json:"connection"`
	Engine     string `json:"engine"`
	Version    string `json:"version"`
	Database   string `json:"database"`
	Schema     string `json:"schema,omitempty"`

	options []dexCmpItem // the database's own
	objs    []dexCmpObj
	notes   []string
}

func (s *dexCmpSide) find(kind, name string) *dexCmpObj {
	for i := range s.objs {
		if s.objs[i].Kind == kind && s.objs[i].Name == name {
			return &s.objs[i]
		}
	}
	return nil
}

// The states of a difference.
const (
	dexCmpLeft    = "left" // only there
	dexCmpRight   = "right"
	dexCmpDiffers = "differs"
	dexCmpRenamed = "renamed" // the same definition under another name
	dexCmpOrder   = "order"   // the columns both have, in another order
)

type dexCmpItemDiff struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	State string `json:"state"`
	Left  string `json:"left,omitempty"`
	Right string `json:"right,omitempty"`
}

type dexCmpDiff struct {
	Kind  string           `json:"kind"`
	Name  string           `json:"name"`
	State string           `json:"state"`
	Left  string           `json:"left,omitempty"` // the whole definition, for code and for an object on one side only
	Right string           `json:"right,omitempty"`
	Items []dexCmpItemDiff `json:"items,omitempty"`
}

// dexCmpStmt is one statement of a script. Loses says what running it would throw away.
type dexCmpStmt struct {
	Object string `json:"object"`
	SQL    string `json:"sql"`
	Loses  string `json:"loses,omitempty"`
}

type dexCmpResult struct {
	Left    dexCmpSide     `json:"left"`
	Right   dexCmpSide     `json:"right"`
	Diffs   []dexCmpDiff   `json:"diffs"`
	Same    map[string]int `json:"same"` // objects alike on both sides, by kind
	ToRight []dexCmpStmt   `json:"toRight"`
	ToLeft  []dexCmpStmt   `json:"toLeft"` // run on the left, makes it like the right
	Notes   []string       `json:"notes,omitempty"`
}

// dexCmpItems is what differs between two lists of items. An item missing under its name but
// there under another with the same definition is a rename: generated constraint names differ
// between servers, and an index that "is missing" while its twin sits beside it misleads.
func dexCmpItems(a, b []dexCmpItem) []dexCmpItemDiff {
	var out []dexCmpItemDiff
	key := func(i dexCmpItem) string { return i.Kind + "\x00" + i.Name }
	inB := map[string]dexCmpItem{}
	for _, i := range b {
		inB[key(i)] = i
	}
	inA := map[string]bool{}
	for _, i := range a {
		inA[key(i)] = true
	}
	body := func(i dexCmpItem) string {
		if n := i.Parts["body"]; n != "" {
			return i.Kind + "\x00" + n
		}
		return ""
	}
	twin := map[string][]dexCmpItem{} // only on the right, by definition without the name
	for _, i := range b {
		if !inA[key(i)] && body(i) != "" {
			twin[body(i)] = append(twin[body(i)], i)
		}
	}
	paired := map[string]bool{}
	for _, i := range a {
		o, ok := inB[key(i)]
		switch {
		case !ok:
			if t := twin[body(i)]; body(i) != "" && len(t) > 0 {
				twin[body(i)] = t[1:]
				paired[key(t[0])] = true
				out = append(out, dexCmpItemDiff{Kind: i.Kind, Name: i.Name, State: dexCmpRenamed, Left: i.Def, Right: t[0].Def})
				continue
			}
			out = append(out, dexCmpItemDiff{Kind: i.Kind, Name: i.Name, State: dexCmpLeft, Left: i.Def})
		case o.Norm != i.Norm:
			out = append(out, dexCmpItemDiff{Kind: i.Kind, Name: i.Name, State: dexCmpDiffers, Left: i.Def, Right: o.Def})
		}
	}
	for _, i := range b {
		if !inA[key(i)] && !paired[key(i)] {
			out = append(out, dexCmpItemDiff{Kind: i.Kind, Name: i.Name, State: dexCmpRight, Right: i.Def})
		}
	}
	// The order of the columns both have: a missing one is a difference of its own.
	both := func(x, y []string) (out []string) {
		for _, n := range x {
			if dexIndexOf(y, n) >= 0 {
				out = append(out, n)
			}
		}
		return out
	}
	ca, cb := dexCmpColumns(a), dexCmpColumns(b)
	if l, r := both(ca, cb), both(cb, ca); strings.Join(l, "\x00") != strings.Join(r, "\x00") {
		out = append(out, dexCmpItemDiff{Kind: "column order", State: dexCmpOrder, Left: strings.Join(l, ", "), Right: strings.Join(r, ", ")})
	}
	return out
}

func dexCmpColumns(items []dexCmpItem) []string {
	var out []string
	for _, i := range items {
		if i.Kind == "column" {
			out = append(out, i.Name)
		}
	}
	return out
}

func dexCmpRun(l, r *dexCmpSide) dexCmpResult {
	res := dexCmpResult{Left: *l, Right: *r, Diffs: []dexCmpDiff{}, Same: map[string]int{}, ToRight: []dexCmpStmt{}, ToLeft: []dexCmpStmt{}}
	if d := dexCmpItems(l.options, r.options); len(d) > 0 {
		res.Diffs = append(res.Diffs, dexCmpDiff{Kind: "database", Name: l.Database, State: dexCmpDiffers, Items: d})
	}
	for i := range l.objs {
		o := &l.objs[i]
		p := r.find(o.Kind, o.Name)
		if p == nil {
			res.Diffs = append(res.Diffs, dexCmpDiff{Kind: o.Kind, Name: o.Name, State: dexCmpLeft, Left: o.Def})
			continue
		}
		items := dexCmpItems(o.Items, p.Items)
		code := o.Norm != p.Norm
		if !code && len(items) == 0 {
			res.Same[o.Kind]++
			continue
		}
		d := dexCmpDiff{Kind: o.Kind, Name: o.Name, State: dexCmpDiffers, Items: items}
		if code {
			d.Left, d.Right = o.Def, p.Def
		}
		res.Diffs = append(res.Diffs, d)
	}
	for i := range r.objs {
		if o := &r.objs[i]; l.find(o.Kind, o.Name) == nil {
			res.Diffs = append(res.Diffs, dexCmpDiff{Kind: o.Kind, Name: o.Name, State: dexCmpRight, Right: o.Def})
		}
	}
	rank := map[string]int{"database": 0, "schema": 1, "extension": 2, "type": 3, "sequence": 4, "table": 5, "collection": 5, "view": 6, "matview": 7}
	sort.SliceStable(res.Diffs, func(i, j int) bool {
		a, b := res.Diffs[i], res.Diffs[j]
		ra, ok := rank[a.Kind]
		if !ok {
			ra = 9
		}
		rb, ok := rank[b.Kind]
		if !ok {
			rb = 9
		}
		if ra != rb {
			return ra < rb
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Name < b.Name
	})
	script := map[string]func(from, to *dexCmpSide) []dexCmpStmt{dexMySQL: dexMyScript, dexPostgres: dexPGScriptTo, dexMongoDB: dexMongoScript}[l.Engine]
	if len(res.Diffs) > 0 && script != nil {
		res.ToRight, res.ToLeft = append(res.ToRight, script(l, r)...), append(res.ToLeft, script(r, l)...)
	}
	seen := map[string]bool{}
	for _, n := range append(append([]string(nil), l.notes...), r.notes...) {
		if !seen[n] {
			seen[n] = true
			res.Notes = append(res.Notes, n)
		}
	}
	if l.Version != r.Version && l.Engine != dexMongoDB {
		res.Notes = append(res.Notes, "The servers run different versions. A statement written on one may need a change on the other: a collation, a type or an option can be missing there.")
	}
	res.mask()
	return res
}

// mask takes passwords out of everything that is shown: an event or a routine can hold one.
func (res *dexCmpResult) mask() {
	n := 0
	m := func(s *string) {
		if t := dexMaskSecrets(*s); t != *s {
			*s = t
			n++
		}
	}
	for i := range res.Diffs {
		d := &res.Diffs[i]
		m(&d.Left)
		m(&d.Right)
		for j := range d.Items {
			m(&d.Items[j].Left)
			m(&d.Items[j].Right)
		}
	}
	for _, list := range [][]dexCmpStmt{res.ToLeft, res.ToRight} {
		for i := range list {
			m(&list[i].SQL)
		}
	}
	if n > 0 {
		res.Notes = append(res.Notes, "Passwords in definitions are shown as '***'. Put the real one back before you run such a statement.")
	}
}

// dexCmpViewOrder puts a view after the views it reads, by name: a name that is in the text for
// another reason only moves a statement.
func dexCmpViewOrder(vs []*dexCmpObj) []*dexCmpObj {
	var out []*dexCmpObj
	state := map[*dexCmpObj]int{}
	var visit func(v *dexCmpObj)
	visit = func(v *dexCmpObj) {
		if state[v] != 0 {
			return
		}
		state[v] = 1
		for _, o := range vs {
			if o != v && dexHasWord(strings.ToUpper(v.Def), strings.ToUpper(o.Base)) {
				visit(o)
			}
		}
		out = append(out, v)
	}
	for _, v := range vs {
		visit(v)
	}
	return out
}

func dexCmpRead(ctx context.Context, ad dexAdapter, t dexTarget, database, schema string) (*dexCmpSide, error) {
	s := &dexCmpSide{Connection: t.Conn.Label, Engine: t.Conn.Engine, Database: database, Schema: schema}
	if v, err := ad.Version(ctx); err == nil {
		s.Version = v
	}
	var err error
	switch t.Conn.Engine {
	case dexMySQL:
		err = dexMyRead(ctx, ad, s)
	case dexPostgres:
		err = dexPGRead(ctx, ad, s)
	case dexMongoDB:
		err = dexMongoRead(ctx, ad, s)
	default:
		err = fmt.Errorf("%s databases are not compared", dexEngineName(t.Conn.Engine))
	}
	return s, err
}

func dexCompareRoutes() []apiRoute {
	return []apiRoute{
		{Method: "POST", Path: "/api/dbexplorer/compare", Group: gExplorer, ReadOnly: true, Handler: m((*App).handleDexCompare),
			Summary: "Compare the schemas of two databases of the same engine: {\"left\": {\"connectionId\", \"database\", \"schema\"}, \"right\": {…}}. Returns what differs and the statements that would make each side like the other. Nothing is run."},
	}
}

type dexCmpPick struct {
	ConnectionID string `json:"connectionId"`
	Database     string `json:"database"`
	Schema       string `json:"schema"`
}

func (a *App) handleDexCompare(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var in struct{ Left, Right dexCmpPick }
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 180*time.Second)
	defer cancel()
	var ts [2]dexTarget
	picks := [2]dexCmpPick{in.Left, in.Right}
	for i, p := range picks {
		if p.ConnectionID == "" || p.Database == "" {
			writeErr(w, http.StatusBadRequest, "pick a connection and a database on both sides")
			return
		}
		t, err := a.dexResolve(ctx, p.ConnectionID)
		if err != nil {
			writeErr(w, http.StatusNotFound, err.Error())
			return
		}
		ts[i] = t
	}
	if ts[0].Conn.Engine != ts[1].Conn.Engine {
		writeErr(w, http.StatusBadRequest, "both sides must be the same kind of database")
		return
	}
	if ts[0].Conn.Engine == dexPostgres && (picks[0].Schema == "") != (picks[1].Schema == "") {
		writeErr(w, http.StatusBadRequest, "pick one schema on both sides, or all schemas on both")
		return
	}
	type read struct {
		side *dexCmpSide
		err  error
	}
	var got [2]chan read
	for i := range picks {
		got[i] = make(chan read, 1)
		go func() {
			ad, err := a.dexOpen(ctx, ts[i])
			if err != nil {
				got[i] <- read{nil, err}
				return
			}
			defer ad.Close()
			s, err := dexCmpRead(ctx, ad, ts[i], picks[i].Database, picks[i].Schema)
			got[i] <- read{s, err}
		}()
	}
	l, rt := <-got[0], <-got[1]
	for i, x := range []read{l, rt} {
		if x.err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"side": []string{"left", "right"}[i], "error": dexAsDexError(ts[i].Conn.Engine, x.err)})
			return
		}
	}
	writeJSON(w, http.StatusOK, dexCmpRun(l.side, rt.side))
}
