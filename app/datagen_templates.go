package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"sigs.k8s.io/yaml"
)

// datagen_templates.go — saved column templates.
//
// A template is the generator, options and skip flag chosen for each column of a table, kept
// under a name. It is keyed by the engine and by the table's column signature (its columns'
// names and types, in order), so picking any table of the same shape offers it again — the
// same table on another node, or a copy in another database. It exports and imports as YAML.

const datagenTemplatesSchema = `
CREATE TABLE IF NOT EXISTS datagen_templates (
  id         TEXT PRIMARY KEY,
  name       TEXT NOT NULL,
  engine     TEXT NOT NULL,
  signature  TEXT NOT NULL,
  body       TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_datagen_templates_key ON datagen_templates(engine, signature, name);`

const (
	dgTemplateMax      = 500     // kept templates
	dgTemplateMaxBytes = 1 << 20 // one template
	dgTemplateKind     = "DataTemplate"
)

// dgTemplate is one saved template, as stored and as exported.
type dgTemplate struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	ID         string `json:"id,omitempty"`
	Name       string `json:"name"`
	Engine     string `json:"engine"`
	Signature  string `json:"signature"`
	// Table is where it was saved from: a label, not a key.
	Table     string        `json:"table,omitempty"`
	Columns   []dgColConfig `json:"columns"`
	Rows      int64         `json:"rows,omitempty"`
	Batch     int           `json:"batch,omitempty"`
	Threads   int           `json:"threads,omitempty"`
	UpdatedAt string        `json:"updatedAt,omitempty"`
}

// templateSignature identifies a table's shape: the engine and each column's name and type.
func templateSignature(engine string, cols []dgColumn) string {
	h := sha256.New()
	h.Write([]byte(engine))
	for _, c := range cols {
		h.Write([]byte("\n" + c.Name + ":" + strings.ToLower(c.DataType)))
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func (t *dgTemplate) validate() error {
	t.Name = strings.TrimSpace(t.Name)
	if t.Name == "" || len(t.Name) > 100 {
		return inputErr("a template needs a name of up to 100 characters")
	}
	switch t.Engine {
	case "mysql", "postgres", "mongodb":
	default:
		return inputErr("engine must be mysql, postgres or mongodb")
	}
	if len(t.Signature) != 16 || strings.Trim(t.Signature, "0123456789abcdef") != "" {
		return inputErr("signature is the one the columns endpoint returns")
	}
	if len(t.Columns) == 0 || len(t.Columns) > 2000 {
		return inputErr("a template has between 1 and 2,000 columns")
	}
	for _, c := range t.Columns {
		if !nameOK(c.Name) {
			return inputErr("every column needs a name")
		}
	}
	if t.Rows < 0 || t.Rows > dgMaxRows || t.Batch < 0 || t.Batch > dgMaxBatch || t.Threads < 0 || t.Threads > dgMaxThreads {
		return inputErr("rows, batch or threads out of range")
	}
	t.APIVersion, t.Kind = "dbcanvas/v1", dgTemplateKind
	return nil
}

// ------------------------------------------------------------------ store

func (s *Store) DataGenTemplates(engine, signature string) ([]dgTemplate, error) {
	q := `SELECT id, body, updated_at FROM datagen_templates`
	var args []any
	var where []string
	if engine != "" {
		where, args = append(where, "engine = ?"), append(args, engine)
	}
	if signature != "" {
		where, args = append(where, "signature = ?"), append(args, signature)
	}
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	rows, err := s.db.Query(q+" ORDER BY updated_at DESC", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []dgTemplate{}
	for rows.Next() {
		var id, body, at string
		if err := rows.Scan(&id, &body, &at); err != nil {
			return nil, err
		}
		var t dgTemplate
		if json.Unmarshal([]byte(body), &t) != nil {
			continue
		}
		t.ID, t.UpdatedAt = id, at
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) DataGenTemplate(id string) (dgTemplate, bool, error) {
	var body, at string
	err := s.db.QueryRow(`SELECT body, updated_at FROM datagen_templates WHERE id = ?`, id).Scan(&body, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return dgTemplate{}, false, nil
	}
	if err != nil {
		return dgTemplate{}, false, err
	}
	var t dgTemplate
	if err := json.Unmarshal([]byte(body), &t); err != nil {
		return dgTemplate{}, false, err
	}
	t.ID, t.UpdatedAt = id, at
	return t, true, nil
}

// SaveDataGenTemplate stores a template; the same name for the same engine and signature
// replaces the earlier one (and keeps its id).
func (s *Store) SaveDataGenTemplate(t dgTemplate) (dgTemplate, error) {
	var id string
	err := s.db.QueryRow(`SELECT id FROM datagen_templates WHERE engine = ? AND signature = ? AND name = ?`, t.Engine, t.Signature, t.Name).Scan(&id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return t, err
	}
	if id == "" {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM datagen_templates`).Scan(&n); err != nil {
			return t, err
		}
		if n >= dgTemplateMax {
			return t, inputErr("there are already %d templates: delete some first", dgTemplateMax)
		}
		id = newJobID()
	}
	t.ID, t.UpdatedAt = "", ""
	body, err := json.Marshal(t)
	if err != nil {
		return t, err
	}
	if len(body) > dgTemplateMaxBytes {
		return t, inputErr("the template is larger than 1 MiB")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := s.db.Exec(`INSERT INTO datagen_templates (id, name, engine, signature, body, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET body = excluded.body, updated_at = excluded.updated_at`,
		id, t.Name, t.Engine, t.Signature, string(body), now); err != nil {
		return t, err
	}
	t.ID, t.UpdatedAt = id, now
	return t, nil
}

func (s *Store) DeleteDataGenTemplate(id string) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM datagen_templates WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ------------------------------------------------------------------ handlers

func (a *App) handleDataGenTemplates(w http.ResponseWriter, r *http.Request) {
	list, err := a.store.DataGenTemplates(r.URL.Query().Get("engine"), r.URL.Query().Get("signature"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].UpdatedAt > list[j].UpdatedAt })
	writeJSON(w, http.StatusOK, list)
}

func (a *App) handleDataGenTemplate(w http.ResponseWriter, r *http.Request) {
	t, ok, err := a.store.DataGenTemplate(r.PathValue("tid"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "no such template")
		return
	}
	if r.URL.Query().Get("format") == "yaml" {
		t.ID, t.UpdatedAt = "", ""
		b, err := yaml.Marshal(t)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+slugify(t.Name)+`.dbcanvas-template.yaml"`)
		w.Write(b)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// handleSaveDataGenTemplate saves a template sent as JSON, or imports one sent as YAML
// (Content-Type application/yaml or text/yaml): the same document either way.
func (a *App) handleSaveDataGenTemplate(w http.ResponseWriter, r *http.Request) {
	b, err := io.ReadAll(io.LimitReader(r.Body, dgTemplateMaxBytes+1))
	if err != nil || len(b) > dgTemplateMaxBytes {
		writeErr(w, http.StatusBadRequest, "the template is missing or larger than 1 MiB")
		return
	}
	var t dgTemplate
	if ct := r.Header.Get("Content-Type"); strings.Contains(ct, "yaml") {
		err = yaml.UnmarshalStrict(b, &t)
	} else {
		d := json.NewDecoder(strings.NewReader(string(b)))
		d.DisallowUnknownFields()
		err = d.Decode(&t)
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, "not a template: "+err.Error())
		return
	}
	if t.Kind != "" && t.Kind != dgTemplateKind {
		writeErr(w, http.StatusBadRequest, "not a template: kind is "+t.Kind)
		return
	}
	if err := t.validate(); err != nil {
		writeDGErr(w, err)
		return
	}
	saved, err := a.store.SaveDataGenTemplate(t)
	if err != nil {
		writeDGErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (a *App) handleDeleteDataGenTemplate(w http.ResponseWriter, r *http.Request) {
	ok, err := a.store.DeleteDataGenTemplate(r.PathValue("tid"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		writeErr(w, http.StatusNotFound, "no such template")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}
