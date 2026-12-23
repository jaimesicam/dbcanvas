package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// corereaders_secrets.go — Reveal for a masked value in a core (spec section 12).
//
// Readers mask secrets by default, in every envelope, script and kit. When the app runs a reader it
// sets DBC_SECRETS: a masked value then also names a ref ("******** (set, 8 bytes, ref s3)"), and
// the reader prints, before its envelope, one `<<DBCANVAS-SECRETS <rid>>> {"s3":{"label","value"}}`
// line (core_readers/_lib/base.py). coreTakeSecrets takes those lines out of gdb's output before
// anything else reads it, so they never reach the stored envelope, the host cache, the copy on the
// node, an error message or a log. The values are sealed with the database's key
// (encryption.go, AAD core_secrets.value:<core>:<reader>:<ref>) in core_secrets, replaced whenever
// the reader runs again.
//
// POST /api/gdb/cores/{core}/readers/{rid}/reveal {ref} answers one value to an admin (the owner's
// browser, the control socket, an admin-scoped token; never a shared-session guest), and writes an
// audit_log row: who, when, which core, reader and field, never the value. The page shows it for
// 30 s. Compare, the verdict, kits, scripts and investigations only ever see the masked text.

const coreSecretsSchema = `
CREATE TABLE IF NOT EXISTS core_secrets (
  core       TEXT NOT NULL,          -- <stackId>~<nodeId>~<core file>
  reader     TEXT NOT NULL,
  ref        TEXT NOT NULL,          -- s1, s2 … as the envelope names it
  label      TEXT NOT NULL DEFAULT '', -- what it is (MYSQL_PWD, --password, statement: IDENTIFIED BY)
  value      TEXT NOT NULL,          -- sealed
  created_at TEXT NOT NULL,
  PRIMARY KEY (core, reader, ref)
);
-- Who did what that must be answerable for later (Reveal of a core's masked value). Never values.
CREATE TABLE IF NOT EXISTS audit_log (
  id       INTEGER PRIMARY KEY AUTOINCREMENT,
  at       TEXT NOT NULL,
  user_id  INTEGER NOT NULL DEFAULT 0,
  who      TEXT NOT NULL,            -- the user, and the token or socket it came through
  action   TEXT NOT NULL,            -- core.reveal
  target   TEXT NOT NULL,            -- core id
  detail   TEXT NOT NULL DEFAULT ''  -- reader and field
);
CREATE INDEX IF NOT EXISTS idx_audit_log_at ON audit_log(id DESC);`

const coreSecretsTag = "<<DBCANVAS-SECRETS "

// coreSecretIn is one value as a reader printed it.
type coreSecretIn struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

var coreSecretRefRe = regexp.MustCompile(`^s[0-9]{1,6}$`)

// coreTakeSecrets removes every secrets line from gdb's output and returns the output without them
// and the values by reader and ref. A line that does not parse is dropped all the same.
func coreTakeSecrets(out string) (string, map[string]map[string]coreSecretIn) {
	if !strings.Contains(out, coreSecretsTag) {
		return out, nil
	}
	secs := map[string]map[string]coreSecretIn{}
	lines := strings.Split(out, "\n")
	kept := lines[:0]
	for _, l := range lines {
		k := strings.Index(l, coreSecretsTag)
		if k < 0 {
			kept = append(kept, l)
			continue
		}
		rest := l[k+len(coreSecretsTag):]
		end := strings.Index(rest, ">> ")
		if end <= 0 {
			continue
		}
		rid := rest[:end]
		var m map[string]coreSecretIn
		if json.Unmarshal([]byte(strings.TrimSpace(rest[end+3:])), &m) != nil {
			continue
		}
		for ref, v := range m {
			if !coreSecretRefRe.MatchString(ref) {
				continue
			}
			if secs[rid] == nil {
				secs[rid] = map[string]coreSecretIn{}
			}
			secs[rid][ref] = v
		}
		if k > 0 { // the tag after other text on the line: keep that text
			kept = append(kept, l[:k])
		}
	}
	return strings.Join(kept, "\n"), secs
}

func coreSecretAAD(core, reader, ref string) string {
	return "core_secrets.value:" + core + ":" + reader + ":" + ref
}

// CoreSecretsReplace stores a reader's values for one core, sealed, in place of its earlier ones.
func (s *Store) CoreSecretsReplace(core, reader string, vals map[string]coreSecretIn) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM core_secrets WHERE core = ? AND reader = ?`, core, reader); err != nil {
		return err
	}
	now := nowRFC3339()
	for ref, v := range vals {
		sealed, err := s.sealVal(coreSecretAAD(core, reader, ref), v.Value)
		if err != nil {
			return err
		}
		if sealed == "" {
			continue
		}
		label := v.Label
		if len(label) > 120 {
			label = label[:120]
		}
		if _, err := tx.Exec(`INSERT INTO core_secrets (core, reader, ref, label, value, created_at) VALUES (?,?,?,?,?,?)`,
			core, reader, ref, label, sealed, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

var errNoCoreSecret = errors.New("no such value")

// CoreSecret opens one stored value.
func (s *Store) CoreSecret(core, reader, ref string) (label, value string, err error) {
	var sealed string
	err = s.db.QueryRow(`SELECT label, value FROM core_secrets WHERE core = ? AND reader = ? AND ref = ?`, core, reader, ref).Scan(&label, &sealed)
	if err != nil {
		return "", "", errNoCoreSecret
	}
	value, err = s.openVal(coreSecretAAD(core, reader, ref), sealed)
	return label, value, err
}

// CoreSecretsDrop forgets every value of a core (its results were removed).
func (s *Store) CoreSecretsDrop(core string) error {
	_, err := s.db.Exec(`DELETE FROM core_secrets WHERE core = ?`, core)
	return err
}

// ---------------------------------------------------------------- the audit log

type auditEntry struct {
	ID     int64  `json:"id"`
	At     string `json:"at"`
	UserID int64  `json:"userId"`
	Who    string `json:"who"`
	Action string `json:"action"`
	Target string `json:"target"`
	Detail string `json:"detail,omitempty"`
}

func (s *Store) AuditAdd(e auditEntry) error {
	if e.At == "" {
		e.At = nowRFC3339()
	}
	_, err := s.db.Exec(`INSERT INTO audit_log (at, user_id, who, action, target, detail) VALUES (?,?,?,?,?,?)`,
		e.At, e.UserID, e.Who, e.Action, e.Target, e.Detail)
	return err
}

func (s *Store) AuditList(limit int) ([]auditEntry, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	return s.AuditPage(limit, 0)
}

// AuditPage lists at most limit entries older than before (an id; 0: from the newest), newest
// first. The handler asks for one more than a page, to know whether another follows.
func (s *Store) AuditPage(limit int, before int64) ([]auditEntry, error) {
	if limit <= 0 {
		limit = 200
	}
	if limit > 1001 {
		limit = 1001
	}
	if before <= 0 {
		before = math.MaxInt64
	}
	rows, err := s.db.Query(`SELECT id, at, user_id, who, action, target, detail FROM audit_log WHERE id < ? ORDER BY id DESC LIMIT ?`, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []auditEntry{}
	for rows.Next() {
		var e auditEntry
		if err := rows.Scan(&e.ID, &e.At, &e.UserID, &e.Who, &e.Action, &e.Target, &e.Detail); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// auditWho names the caller: the user, and the token or socket the request came through.
func (a *App) auditWho(r *http.Request) (int64, string) {
	u, _ := a.currentUser(r)
	who := u.Username
	if who == "" {
		who = "?"
	}
	if p, ok := principalOf(r); ok {
		switch {
		case p.Guest != nil: // they act as the host
			who = p.Guest.Name + " (guest of " + who + ")"
		case p.Token != nil:
			who += " (API token " + p.Token.Name + ")"
		case p.Socket:
			who += " (control socket)"
		}
	}
	return u.ID, who
}

// GET /api/system/audit?limit=&before= → {entries: [...], next}, newest first. before is an
// entry id: the page holds the entries older than it. next is the before for the page after
// this one, 0 when there is none.
func (a *App) handleAuditList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	n, _ := strconv.Atoi(q.Get("limit"))
	if n <= 0 || n > 1000 {
		n = 200
	}
	var before int64
	if v := q.Get("before"); v != "" {
		b, err := strconv.ParseInt(v, 10, 64)
		if err != nil || b <= 0 {
			writeErr(w, http.StatusBadRequest, "before is an entry id (a positive number)")
			return
		}
		before = b
	}
	es, err := a.store.AuditPage(n+1, before) // one more says whether there is a next page
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	var next int64
	if len(es) > n {
		es = es[:n]
		next = es[n-1].ID
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": es, "next": next})
}

// ---------------------------------------------------------------- Reveal

// coreRevealShowS is how long the page shows a revealed value.
const coreRevealShowS = 30

// coreRevealNotKept is the 404 body when no value is kept for a ref: the result was read before
// Reveal existed, on another DBCanvas, by hand or with a kit, or the reader's later run replaced it.
// The page answers it with "Run the reader again to reveal" (web SendToCase.jsx).
const coreRevealNotKept = "that value is not kept on this DBCanvas: run the reader again to reveal it " +
	"(a result read before Reveal existed, on another DBCanvas, by hand or with a kit keeps only the mask)"

// POST /api/gdb/cores/{core}/readers/{rid}/reveal {field} → {field, label, value, showS}.
// field is the ref the masked value names ("s3"). Admin only (the route is authAdmin).
func (a *App) handleCoreReveal(w http.ResponseWriter, r *http.Request) {
	if p, ok := principalOf(r); ok && p.Guest != nil { // requireAdmin says so too; never a guest
		writeErr(w, http.StatusForbidden, "only the host can reveal a masked value")
		return
	}
	id, err := parseCoreID(r.PathValue("core"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	rid := r.PathValue("rid")
	var body struct {
		Field string `json:"field"`
		Ref   string `json:"ref"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body)
	ref := firstNonEmpty(body.Field, body.Ref)
	if !coreSecretRefRe.MatchString(ref) {
		writeErr(w, http.StatusBadRequest, `field is the ref a masked value names, e.g. {"field": "s3"}`)
		return
	}
	if _, err := a.store.GetStack(id.StackID); err != nil {
		writeErr(w, http.StatusNotFound, "stack not found")
		return
	}
	core := id.String()
	label, value, err := a.store.CoreSecret(core, rid, ref)
	if errors.Is(err, errNoCoreSecret) {
		writeErr(w, http.StatusNotFound, coreRevealNotKept)
		return
	}
	if err != nil {
		// never the value; the AAD names only the place
		log.Printf("core reveal: %s %s %s: cannot open the stored value", core, rid, ref)
		writeErr(w, http.StatusInternalServerError, "the stored value cannot be opened with this database's key")
		return
	}
	uid, who := a.auditWho(r)
	detail := fmt.Sprintf("reader %s, field %s", rid, ref)
	if label != "" {
		detail += " (" + label + ")"
	}
	if err := a.store.AuditAdd(auditEntry{UserID: uid, Who: who, Action: "core.reveal", Target: core, Detail: detail}); err != nil {
		writeErr(w, http.StatusInternalServerError, "the reveal could not be written to the audit log, so it is refused: "+err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"field": ref, "label": label, "value": value, "showS": coreRevealShowS,
		"at": time.Now().UTC().Format(time.RFC3339)})
}

// coreRefStrip removes the refs from masked text, for anything that leaves the page: an
// investigation's evidence, comparisons. "******** (set, 8 bytes, ref s3)" → "******** (set, 8 bytes)".
var coreRefStripRe = regexp.MustCompile(`(\*{8} \(set, [0-9]+ bytes), ref s[0-9]+\)`)

func coreRefStrip(s string) string {
	if !strings.Contains(s, ", ref s") {
		return s
	}
	return coreRefStripRe.ReplaceAllString(s, "$1)")
}

// coreSecretsForget drops a core's values when its results are removed (coreForgetResults); set
// at start (main.go).
var coreSecretsForget func(core string) error

// coreKeepSecrets stores a reader's values for a core (none: its earlier ones go).
func (a *App) coreKeepSecrets(id coreID) func(rid string, vals map[string]coreSecretIn) {
	return func(rid string, vals map[string]coreSecretIn) {
		if a.store == nil {
			return
		}
		if err := a.store.CoreSecretsReplace(id.String(), rid, vals); err != nil {
			log.Printf("core readers: %s %s: masked values not kept for Reveal: %v", id, rid, err)
		}
	}
}

// coreEnvsNoRefs: the envelopes with the Reveal refs taken out of their sections (copies of those
// that had any), so two cores whose masked values got different refs compare equal.
func coreEnvsNoRefs(envs []*coreEnvelope) []*coreEnvelope {
	out := make([]*coreEnvelope, len(envs))
	for i, e := range envs {
		out[i] = e
		if e == nil {
			continue
		}
		var cp *coreEnvelope
		for j, s := range e.Sections {
			if !strings.Contains(string(s), ", ref s") {
				continue
			}
			if cp == nil {
				c := *e
				c.Sections = append([]json.RawMessage(nil), e.Sections...)
				cp = &c
			}
			cp.Sections[j] = json.RawMessage(coreRefStrip(string(s)))
		}
		if cp != nil {
			out[i] = cp
		}
	}
	return out
}
