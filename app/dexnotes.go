package main

// Database Explorer — Schema notes: what is worth a look in a schema.
//
// A note is a check with a reason and a statement that would change it (dexCheck.Why and Fix), run
// for one database or schema and grouped by what was found. The statement is only ever shown:
// nothing here runs one.

import (
	"context"
	"net/http"
	"strings"
)

// dexNotesMax is how many of one kind are listed; the count is of all that were read.
const dexNotesMax = 100

type dexSchemaNote struct {
	Object *dexObjectRef `json:"object,omitempty"`
	Text   string        `json:"text"`
	Fix    string        `json:"fix,omitempty"`
}

type dexNoteGroup struct {
	ID        string          `json:"id"` // the check it comes from
	Title     string          `json:"title"`
	Why       string          `json:"why"`
	FixNote   string          `json:"fixNote,omitempty"`
	Statement string          `json:"statement"`
	Database  string          `json:"database,omitempty"`
	Notes     []dexSchemaNote `json:"notes"`
	Count     int             `json:"count"`
	More      bool            `json:"more,omitempty"`    // the check itself was cut
	Skipped   string          `json:"skipped,omitempty"` // why it was not looked at
}

func dexNotesRoutes() []apiRoute {
	return []apiRoute{
		{Method: "GET", Path: "/api/dbexplorer/connections/{cid}/schemanotes", Group: gExplorer, Handler: m((*App).handleDexSchemaNotes),
			Summary: "What is worth a look in a database (?database=, ?schema= for PostgreSQL, and ?table= for one table of it): tables without a primary key, unused and duplicate indexes and the like, each with why it matters and the statement that would change it. Nothing is changed."},
	}
}

func (a *App) handleDexSchemaNotes(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	database, schema, table := q.Get("database"), q.Get("schema"), q.Get("table")
	a.dexWithConn(w, r, r.PathValue("cid"), 90, func(ctx context.Context, ad dexAdapter, t dexTarget) {
		s, err := dexCheckAsk(ctx, ad, t.Conn.Engine)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": dexAsDexError(t.Conn.Engine, err)})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"server": s, "groups": dexSchemaNotes(ctx, ad, s, database, schema, table)})
	})
}

// dexNoteOnly is the context key of the one collection a look is about: the checks that go over
// every collection then read only that one.
type dexNoteOnly struct{}

// dexSchemaNotes looks a database over, or with table the one table of it: the checks are the
// same, and only what they say about it is kept.
func dexSchemaNotes(ctx context.Context, ad dexAdapter, s dexCheckServer, database, schema, table string) []dexNoteGroup {
	if table != "" {
		ctx = context.WithValue(ctx, dexNoteOnly{}, table)
	}
	out := []dexNoteGroup{}
	scope := database
	if s.Engine == dexPostgres {
		scope = schema
	}
	for _, c := range dexCheckCatalog() {
		if c.Engine != s.Engine || c.Why == "" {
			continue
		}
		res := dexRunCheck(ctx, ad, s, &c, database, scope)
		g := dexNoteGroup{ID: c.ID, Title: c.Group, Why: c.Why, FixNote: c.FixNote, Statement: res.Statement, Database: database, Notes: []dexSchemaNote{}}
		if res.Reason != "" || res.Result.Error != nil {
			g.Skipped = res.Reason
			if g.Skipped == "" {
				g.Skipped = res.Result.Error.Error()
			}
			out = append(out, g)
			continue
		}
		set := res.Result.Sets[0]
		g.More = set.Truncated
		for _, n := range res.Notes {
			o := dexNoteObject(s.Engine, database, dexCheckRowOf(set, n.Row))
			if table != "" && (o == nil || o.Name != table || schema != "" && o.Schema != schema) {
				continue
			}
			if g.Count++; g.Count <= dexNotesMax {
				g.Notes = append(g.Notes, dexSchemaNote{Object: o, Text: n.Text, Fix: n.Fix})
			}
		}
		out = append(out, g)
	}
	return out
}

// dexNoteObject is the table, collection or key a row is about, by the columns the checks agree on.
func dexNoteObject(engine, database string, r dexCheckRow) *dexObjectRef {
	switch engine {
	case dexMySQL:
		if r["table_name"] != "" {
			return &dexObjectRef{Database: r["database_name"], Name: r["table_name"], Kind: dexKindTable}
		}
	case dexPostgres:
		if r["table_name"] != "" {
			return &dexObjectRef{Database: database, Schema: r["schema_name"], Name: r["table_name"], Kind: dexKindTable}
		}
	case dexMongoDB:
		name := r["collection"]
		if name == "" { // the profiler names it with its database
			name = strings.TrimPrefix(r["ns"], database+".")
		}
		if name != "" {
			return &dexObjectRef{Database: database, Name: name, Kind: dexKindCollection}
		}
	case dexValkey:
		if k := r["key"] + r["for_example"]; k != "" {
			return &dexObjectRef{Database: database, Name: k, Kind: dexKindKey}
		}
	}
	return nil
}
