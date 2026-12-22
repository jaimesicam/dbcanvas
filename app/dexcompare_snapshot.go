package main

// Schema compare: saved snapshots. A snapshot is one side of a comparison as it was read, in a JSON
// file of its own, so it can be compared with after the stack it came from is gone. It holds
// definitions and no rows. Passwords that a definition carries are masked before it is written.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// dexSnapDir is where snapshots are kept; main sets it.
var dexSnapDir = filepath.Join(os.TempDir(), "dbcanvas-snapshots")

type dexSnapFile struct {
	V          int          `json:"v"`
	Name       string       `json:"name"`
	SavedAt    string       `json:"savedAt"`
	Connection string       `json:"connection"` // stack · node
	Engine     string       `json:"engine"`
	Version    string       `json:"version"`
	Database   string       `json:"database"`
	Schema     string       `json:"schema,omitempty"`
	Options    []dexCmpItem `json:"options,omitempty"`
	Objects    []dexCmpObj  `json:"objects"`
	Notes      []string     `json:"notes,omitempty"`
	Unread     []string     `json:"unread,omitempty"`

	id string
}

// dexSnapV is the version of the files written now. Those of version 1 do not hold dexSnapNew.
const dexSnapV = 2

var (
	dexSnapNew = map[string]string{
		dexMySQL:    "sequences",
		dexPostgres: "foreign tables, composite and range types, rules, extended statistics, publications and disabled triggers",
	}
	dexSnapNewKinds = map[string][]string{
		dexMySQL:    {"sequence"},
		dexPostgres: {"foreign table", "composite type", "range type", "rule", "statistics", "publication", "state"},
	}
)

type dexSnapEntry struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	SavedAt    string `json:"savedAt"`
	Connection string `json:"connection"`
	Engine     string `json:"engine"`
	Version    string `json:"version"`
	Database   string `json:"database"`
	Schema     string `json:"schema,omitempty"`
	Objects    int    `json:"objects"`
	Problem    string `json:"problem,omitempty"` // the file does not read
}

func (f *dexSnapFile) side() *dexCmpSide {
	s := &dexCmpSide{Connection: f.Connection, Engine: f.Engine, Version: f.Version, Database: f.Database, Schema: f.Schema,
		Snapshot: f.Name, SavedAt: f.SavedAt, options: f.Options, objs: f.Objects, notes: f.Notes}
	unread := f.Unread
	if f.V < dexSnapV {
		s.old, unread = true, append(unread, dexSnapNewKinds[f.Engine]...)
	}
	for _, k := range unread {
		s.skip(k, "")
	}
	return s
}

// dexSnapOf is a side as a file.
func dexSnapOf(s *dexCmpSide) *dexSnapFile {
	f := &dexSnapFile{V: dexSnapV, Connection: s.Connection, Engine: s.Engine, Version: s.Version, Database: s.Database, Schema: s.Schema,
		Options: s.options, Objects: s.objs, Notes: s.notes}
	for k := range s.unread {
		f.Unread = append(f.Unread, k)
	}
	sort.Strings(f.Unread)
	return f
}

func (f *dexSnapFile) entry() dexSnapEntry {
	return dexSnapEntry{ID: f.id, Name: f.Name, SavedAt: f.SavedAt, Connection: f.Connection, Engine: f.Engine, Version: f.Version,
		Database: f.Database, Schema: f.Schema, Objects: len(f.Objects)}
}

// masked takes the passwords out of a side's definitions, in what is shown and in what is compared.
func (s *dexCmpSide) masked() {
	m := func(p *string) { *p = dexMaskSecrets(*p) }
	parts := func(p map[string]string) {
		for k, v := range p {
			p[k] = dexMaskSecrets(v)
		}
	}
	items := func(list []dexCmpItem) {
		for i := range list {
			m(&list[i].Def)
			m(&list[i].Norm)
			parts(list[i].Parts)
		}
	}
	items(s.options)
	for i := range s.objs {
		o := &s.objs[i]
		m(&o.Def)
		m(&o.Norm)
		parts(o.Parts)
		items(o.Items)
	}
}

func dexSnapPath(id string) string { return filepath.Join(dexSnapDir, id+".json") }

func dexSnapLoad(id string) (*dexSnapFile, error) {
	if !dexNbIDRe.MatchString(id) {
		return nil, os.ErrNotExist
	}
	b, err := os.ReadFile(dexSnapPath(id))
	if err != nil {
		return nil, fmt.Errorf("there is no such snapshot")
	}
	f := &dexSnapFile{id: id}
	if err := json.Unmarshal(b, f); err != nil {
		return nil, fmt.Errorf("%s does not read: %v", id+".json", err)
	}
	if f.Engine == "" {
		return nil, fmt.Errorf("%s is not a schema snapshot", id+".json")
	}
	return f, nil
}

func (f *dexSnapFile) write() error {
	b, err := json.MarshalIndent(f, "", " ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dexSnapDir, 0o700); err != nil {
		return err
	}
	tmp := dexSnapPath(f.id) + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, dexSnapPath(f.id))
}

func dexSnapName(name, fallback string) string {
	if name = strings.TrimSpace(name); name == "" {
		name = fallback
	}
	return dexCut(name, 200)
}

func (a *App) handleDexSnaps(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	out := []dexSnapEntry{}
	files, _ := filepath.Glob(filepath.Join(dexSnapDir, "*.json"))
	for _, p := range files {
		id := strings.TrimSuffix(filepath.Base(p), ".json")
		f, err := dexSnapLoad(id)
		if err != nil {
			out = append(out, dexSnapEntry{ID: id, Name: id, Problem: err.Error()})
			continue
		}
		out = append(out, f.entry())
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].SavedAt > out[j].SavedAt })
	writeJSON(w, http.StatusOK, map[string]any{"snapshots": out})
}

func (a *App) handleDexSnapSave(w http.ResponseWriter, r *http.Request) {
	var in struct {
		dexCmpPick
		Name string `json:"name"`
	}
	if err := decode(r, &in); err != nil || in.Database == "" {
		writeErr(w, http.StatusBadRequest, "pick a connection and a database")
		return
	}
	a.dexWithConn(w, r, in.ConnectionID, 180, func(ctx context.Context, ad dexAdapter, t dexTarget) {
		s, err := dexCmpRead(ctx, ad, t, in.Database, in.Schema)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"error": dexAsDexError(t.Conn.Engine, err)})
			return
		}
		s.masked()
		now := time.Now().UTC()
		f := dexSnapOf(s)
		f.SavedAt, f.Connection, f.id = now.Format(time.RFC3339), t.Conn.StackName+" · "+t.Conn.Label, now.Format("20060102-150405")+"-"+randHex(3)
		f.Name = dexSnapName(in.Name, in.Database+", "+now.Format("2006-01-02 15:04"))
		if err := f.write(); err != nil {
			writeErr(w, http.StatusInternalServerError, "could not save the snapshot: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"snapshot": f.entry()})
	})
}

func (a *App) dexSnapFor(w http.ResponseWriter, r *http.Request) *dexSnapFile {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return nil
	}
	f, err := dexSnapLoad(r.PathValue("snap"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return nil
	}
	return f
}

func (a *App) handleDexSnapName(w http.ResponseWriter, r *http.Request) {
	f := a.dexSnapFor(w, r)
	if f == nil {
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	f.Name = dexSnapName(in.Name, f.Name)
	if err := f.write(); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not rename the snapshot: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"snapshot": f.entry()})
}

func (a *App) handleDexSnapDelete(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	// By its name alone, so that a file that no longer reads can be deleted too.
	id := r.PathValue("snap")
	if !dexNbIDRe.MatchString(id) || os.Remove(dexSnapPath(id)) != nil {
		writeErr(w, http.StatusNotFound, "there is no such snapshot")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
