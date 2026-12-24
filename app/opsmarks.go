package main

import (
	"fmt"
	"net/http"
	"strings"
	"time"
)

// opsmarks.go: problems somebody set aside as expected ("lab cluster, backups not configured").
//
// A mark belongs to a capture and to a problem's signature. It is a row beside the capture's own and
// goes with it: the trigger holds for every way a capture can be deleted.

const opsMarksSchema = `
CREATE TABLE IF NOT EXISTS ops_marks (
  dump_id INTEGER NOT NULL,             -- k8s_dumps.id
  sig     TEXT NOT NULL,                -- opsProblem.Sig
  reason  TEXT NOT NULL,
  by_name TEXT NOT NULL DEFAULT '',
  at      TEXT NOT NULL,
  PRIMARY KEY (dump_id, sig)
);
CREATE TRIGGER IF NOT EXISTS ops_marks_gone AFTER DELETE ON k8s_dumps
BEGIN
  DELETE FROM ops_marks WHERE dump_id = OLD.id;
END;`

const opsAccReasonMax = 300

func (s *Store) opsMarks(dump int64) ([]opsMark, error) {
	rows, err := s.db.Query(`SELECT sig, reason, by_name, at FROM ops_marks WHERE dump_id=? ORDER BY at, sig`, dump)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []opsMark{}
	for rows.Next() {
		var m opsMark
		if err := rows.Scan(&m.Sig, &m.Reason, &m.By, &m.At); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) setOpsMark(dump int64, m opsMark) error {
	_, err := s.db.Exec(`INSERT INTO ops_marks (dump_id, sig, reason, by_name, at) VALUES (?,?,?,?,?)
		ON CONFLICT (dump_id, sig) DO UPDATE SET reason=excluded.reason, by_name=excluded.by_name, at=excluded.at`,
		dump, m.Sig, m.Reason, m.By, m.At)
	return err
}

func (s *Store) dropOpsMark(dump int64, sig string) error {
	_, err := s.db.Exec(`DELETE FROM ops_marks WHERE dump_id=? AND sig=?`, dump, sig)
	return err
}

// opsMarks are the marks kept with a capture, oldest first.
func (a *App) opsMarks(c *opsCase) []opsMark {
	if a == nil || a.store == nil || c == nil || c.Dump == nil {
		return []opsMark{}
	}
	l, err := a.store.opsMarks(c.Dump.ID)
	if err != nil {
		return []opsMark{}
	}
	return l
}

func (a *App) handleOpsMark(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Src    string `json:"src"`
		Sig    string `json:"sig"`
		On     bool   `json:"on"`
		Reason string `json:"reason"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	c, ok := a.opsForSrc(w, r, body.Src)
	if !ok {
		return
	}
	sig, reason := strings.TrimSpace(body.Sig), strings.Join(strings.Fields(body.Reason), " ")
	if sig == "" {
		writeErr(w, http.StatusBadRequest, "say which problem: sig is missing")
		return
	}
	if !body.On {
		if err := a.store.dropOpsMark(c.Dump.ID, sig); err != nil {
			writeErr(w, http.StatusInternalServerError, "the mark could not be removed: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"aside": a.opsMarks(c)})
		return
	}
	known := false
	for _, p := range c.Problems() {
		known = known || p.Sig == sig
	}
	switch {
	case !known:
		writeErr(w, http.StatusNotFound, "that problem is not in this capture")
		return
	case reason == "":
		writeErr(w, http.StatusBadRequest, "say why it is expected: the reason is shown to everyone who reads this capture")
		return
	case len([]rune(reason)) > opsAccReasonMax:
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("a reason holds up to %d characters", opsAccReasonMax))
		return
	}
	u, _ := a.currentUser(r)
	m := opsMark{Sig: sig, Reason: reason, By: firstNonEmpty(strings.TrimSpace(u.FirstName), u.Username), At: time.Now().UTC().Format(time.RFC3339)}
	if err := a.store.setOpsMark(c.Dump.ID, m); err != nil {
		writeErr(w, http.StatusInternalServerError, "the mark could not be kept: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"aside": a.opsMarks(c)})
}

func init() {
	opsRoutes = append(opsRoutes, apiRoute{Method: "POST", Path: "/api/opsummary/mark", Group: gOpSum, Handler: m((*App).handleOpsMark),
		Summary: "Set a problem of a capture aside as expected, or take that back: {src, sig, on, reason}. The mark is kept with the capture and deleted with it."})
}
