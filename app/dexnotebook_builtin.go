package main

// Database Explorer — the notebooks that ship: dexnotebooks/<engine>.yaml, a health check of each
// engine made of the catalogue's checks. One is opened as a copy, set to a connection.

import (
	"context"
	"embed"
	"net/http"
	"sync"
	"time"

	"sigs.k8s.io/yaml"
)

//go:embed dexnotebooks/*.yaml
var dexNbFiles embed.FS

func dexNbParseBuiltin(engine string, b []byte) (dexNotebook, error) {
	var in struct {
		Title  string   `json:"title"`
		Note   string   `json:"note"`
		Checks []string `json:"checks"`
	}
	if err := yaml.UnmarshalStrict(b, &in); err != nil {
		return dexNotebook{}, err
	}
	nb := dexNotebook{V: 1, ID: "health-" + engine, Title: in.Title, Cells: []dexNbCell{{ID: "about", Kind: dexCellNote, Text: in.Note}}}
	for _, id := range in.Checks {
		c, _ := dexCheckByID(id)
		nb.Cells = append(nb.Cells, dexNbCell{ID: id, Kind: dexCellCheck, Ref: id, Title: c.Title, Engine: engine})
	}
	return nb, nil
}

// dexNbBuiltins: the files are in the binary, so one that does not read is a mistake in the build,
// which the tests find.
var dexNbBuiltins = sync.OnceValue(func() []dexNotebook {
	var out []dexNotebook
	for _, engine := range []string{dexMySQL, dexPostgres, dexMongoDB, dexValkey} {
		b, err := dexNbFiles.ReadFile("dexnotebooks/" + engine + ".yaml")
		if err == nil {
			var nb dexNotebook
			if nb, err = dexNbParseBuiltin(engine, b); err == nil {
				out = append(out, nb)
				continue
			}
		}
		panic("dexnotebooks/" + engine + ".yaml: " + err.Error())
	}
	return out
})

func (a *App) handleDexNbBuiltins(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	writeJSON(w, http.StatusOK, dexNbBuiltins())
}

func (a *App) handleDexNbBuiltinCopy(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID           string `json:"id"`
		ConnectionID string `json:"connectionId"`
		Database     string `json:"database"`
	}
	if !a.dexNbDecode(w, r, &in) {
		return
	}
	var nb dexNotebook
	for _, b := range dexNbBuiltins() {
		if b.ID == in.ID {
			nb = b
		}
	}
	if nb.ID == "" {
		writeErr(w, http.StatusNotFound, "no notebook called that ships with DBCanvas")
		return
	}
	nb.Cells = append([]dexNbCell{}, nb.Cells...)
	if in.ConnectionID != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		t, err := a.dexResolve(ctx, in.ConnectionID)
		if err != nil {
			writeErr(w, http.StatusNotFound, "that connection is not running")
			return
		}
		nb.Title += ", " + t.Conn.Label
		for i := range nb.Cells {
			c := &nb.Cells[i]
			if c.Kind != dexCellCheck {
				continue
			}
			if c.Engine != t.Conn.Engine {
				writeErr(w, http.StatusBadRequest, "these checks are for another kind of database")
				return
			}
			c.ConnectionID, c.Connection, c.Database = t.Conn.ID, t.Conn.StackName+" · "+t.Conn.Label, in.Database
		}
	}
	dexNbMu.Lock()
	defer dexNbMu.Unlock()
	if err := a.dexNbCreate(&nb); err != nil {
		a.dexNbErr(w, err)
		return
	}
	a.dexNbAnswer(w, r, nb.ID)
}
