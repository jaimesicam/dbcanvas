package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// k8skept.go: recordings that are kept. A copy of a window of a cluster's journal gets a name, a
// row here and a folder of its own; from then on it is a source like any other (rec:<id>), can be
// carried off as one file and brought in again.

const k8sRecordingsSchema = `
CREATE TABLE IF NOT EXISTS k8s_recordings (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  name       TEXT NOT NULL,
  label      TEXT NOT NULL DEFAULT '',
  operator   TEXT NOT NULL DEFAULT '',
  namespace  TEXT NOT NULL DEFAULT '',
  from_ms    INTEGER NOT NULL DEFAULT 0,
  to_ms      INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  created_by TEXT NOT NULL DEFAULT '',
  size_bytes INTEGER NOT NULL DEFAULT 0,
  entries    INTEGER NOT NULL DEFAULT 0,
  bookmarks  INTEGER NOT NULL DEFAULT 0
);`

type k8sKept struct {
	ID        int64  `json:"id"`
	Src       string `json:"src"`
	Name      string `json:"name"`
	Label     string `json:"label"`
	Operator  string `json:"operator"`
	Namespace string `json:"namespace"`
	From      int64  `json:"from"`
	To        int64  `json:"to"`
	CreatedAt string `json:"createdAt"`
	CreatedBy string `json:"createdBy"`
	SizeBytes int64  `json:"sizeBytes"`
	Entries   int    `json:"entries"`
	Bookmarks int    `json:"bookmarks"`
}

const (
	k8sKeptName     = 200
	k8sImportFile   = 256 << 20 // the archive
	k8sImportAll    = 600 << 20 // what it unpacks to
	k8sImportObject = 8 << 20
	k8sImportLines  = 1 << 20
)

// k8sKeptMax is what all kept recordings together may take. A variable for the tests.
var k8sKeptMax int64 = 2 << 30

// k8sKeptFull is a recording that is not kept because the others take the room.
type k8sKeptFull struct{ error }

// k8sKeptRoom says no when a recording of this size does not fit with the others.
func (a *App) k8sKeptRoom(id, size int64) error {
	used, err := a.store.k8sRecordingsSize(id)
	if err != nil {
		return err
	}
	if used < k8sKeptMax && used+size <= k8sKeptMax {
		return nil
	}
	return k8sKeptFull{fmt.Errorf("the recordings kept here take %s of %s, and there is no room for this one. Delete one that is not needed any more",
		humanBytes(float64(used)), humanBytes(float64(k8sKeptMax)))}
}

func k8sKeptDir(id int64) string {
	return filepath.Join(k8sStatesDir(), "kept", strconv.FormatInt(id, 10))
}

const k8sKeptCols = `id, name, label, operator, namespace, from_ms, to_ms, created_at, created_by, size_bytes, entries, bookmarks`

func scanK8sKept(row interface{ Scan(...any) error }) (k k8sKept, err error) {
	err = row.Scan(&k.ID, &k.Name, &k.Label, &k.Operator, &k.Namespace, &k.From, &k.To, &k.CreatedAt, &k.CreatedBy, &k.SizeBytes, &k.Entries, &k.Bookmarks)
	k.Src = fmt.Sprintf("rec:%d", k.ID)
	return k, err
}

func (s *Store) K8sRecording(id int64) (k8sKept, error) {
	return scanK8sKept(s.db.QueryRow(`SELECT `+k8sKeptCols+` FROM k8s_recordings WHERE id=?`, id))
}

func (s *Store) K8sRecordings() ([]k8sKept, error) {
	rows, err := s.db.Query(`SELECT ` + k8sKeptCols + ` FROM k8s_recordings ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []k8sKept{}
	for rows.Next() {
		k, err := scanK8sKept(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// k8sRecordingsSize is what the kept recordings take, but for one.
func (s *Store) k8sRecordingsSize(but int64) (n int64, err error) {
	err = s.db.QueryRow(`SELECT COALESCE(SUM(size_bytes), 0) FROM k8s_recordings WHERE id<>?`, but).Scan(&n)
	return n, err
}

func (s *Store) insertK8sRecording(k k8sKept) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO k8s_recordings (name, label, operator, namespace, created_at, created_by) VALUES (?,?,?,?,?,?)`,
		k.Name, k.Label, k.Operator, k.Namespace, k.CreatedAt, k.CreatedBy)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) updateK8sRecording(k k8sKept) error {
	_, err := s.db.Exec(`UPDATE k8s_recordings SET name=?, from_ms=?, to_ms=?, size_bytes=?, entries=?, bookmarks=? WHERE id=?`,
		k.Name, k.From, k.To, k.SizeBytes, k.Entries, k.Bookmarks, k.ID)
	return err
}

func (s *Store) deleteK8sRecording(id int64) error {
	_, err := s.db.Exec(`DELETE FROM k8s_recordings WHERE id=?`, id)
	return err
}

// k8sKeptRecording resolves rec:<id>.
func (a *App) k8sKeptRecording(id string) (label, dir, operator, namespace string, err error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return "", "", "", "", errors.New("bad recording id")
	}
	k, err := a.store.K8sRecording(n)
	if err != nil {
		return "", "", "", "", errors.New("no such recording: it was deleted")
	}
	return k.Name, k8sKeptDir(n), k.Operator, k.Namespace, nil
}

// measure fills in what the recording's files say.
func (k *k8sKept) measure(j *k8sJournal) {
	k.Entries, k.Bookmarks = 0, 0
	for _, e := range j.all() {
		if k8sIsChange(&e) && !e.Quiet {
			k.Entries++
		}
		if e.Op == jBookmark || e.Op == jNote {
			k.Bookmarks++
		}
	}
	k.SizeBytes = j.size()
}

// k8sKeptTouched brings a kept recording's row up to date after a bookmark.
func (a *App) k8sKeptTouched(s *k8sSource, j *k8sJournal) {
	id, err := strconv.ParseInt(strings.TrimPrefix(s.ID, "rec:"), 10, 64)
	if err != nil {
		return
	}
	if k, err := a.store.K8sRecording(id); err == nil {
		k.measure(j)
		a.store.updateK8sRecording(k)
	}
}

// k8sKeepNew makes a kept recording: fill writes its files into the folder it is given.
func (a *App) k8sKeepNew(k k8sKept, fill func(dir string) error) (k8sKept, error) {
	if err := a.k8sKeptRoom(0, 0); err != nil {
		return k, err
	}
	k.CreatedAt = nowRFC3339()
	id, err := a.store.insertK8sRecording(k)
	if err != nil {
		return k, err
	}
	k.ID, k.Src = id, fmt.Sprintf("rec:%d", id)
	dir := k8sKeptDir(id)
	os.RemoveAll(dir) // a folder left by a database that was started afresh
	err = fill(dir)
	if err == nil {
		var j *k8sJournal
		if j, err = k8sOpenKept(dir); err == nil {
			if len(j.all()) == 0 {
				err = errors.New("there is nothing in this recording")
			} else {
				from, to := j.span()
				k.From, k.To = max64(k.From, from), max64(k.To, to)
				k.measure(j)
				if err = a.k8sKeptRoom(id, k.SizeBytes); err == nil {
					err = a.store.updateK8sRecording(k)
				}
			}
		}
	}
	if err != nil {
		a.k8sDropKept(id)
		return k, err
	}
	return k, nil
}

// k8sKeepWindow keeps from..to (ms, 0 open) of a source's recording.
func (a *App) k8sKeepWindow(s *k8sSource, j *k8sJournal, from, to int64, name, user string) (k8sKept, error) {
	first, last := j.span()
	if first == 0 {
		return k8sKept{}, errors.New("nothing is recorded yet")
	}
	if to > 0 && to < from {
		from, to = to, from
	}
	if to > 0 && to < first {
		return k8sKept{}, errors.New("that window is no longer in the recording")
	}
	from = max64(from, first)
	if to <= 0 {
		to = last
		if s.target != nil {
			to = time.Now().UnixMilli()
		}
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = s.Label + ", " + time.UnixMilli(from).UTC().Format("2006-01-02 15:04") + " UTC"
	}
	k := k8sKept{Name: k8sCutText(name, k8sKeptName), Label: s.Label, Operator: s.Operator, Namespace: s.Namespace, From: from, To: to, CreatedBy: user}
	if s.rec != nil {
		// A part of a kept recording is of the same cluster, not of the recording's name.
		if id, err := strconv.ParseInt(strings.TrimPrefix(s.ID, "rec:"), 10, 64); err == nil {
			if old, err := a.store.K8sRecording(id); err == nil {
				k.Label = old.Label
			}
		}
	}
	return a.k8sKeepNew(k, func(dir string) error { return j.copyTo(dir, from, to) })
}

// k8sDropKept deletes a kept recording, its row first: a folder without a row is nobody's.
func (a *App) k8sDropKept(id int64) error {
	if err := a.store.deleteK8sRecording(id); err != nil {
		return err
	}
	k8sCloseKept(k8sKeptDir(id))
	return os.RemoveAll(k8sKeptDir(id))
}

func k8sCutText(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// ---------------------------------------------------------------- endpoints

func (a *App) handleK8sRecordings(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	list, err := a.store.K8sRecordings()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "list recordings: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"recordings": list})
}

func (a *App) handleK8sRecordingKeep(w http.ResponseWriter, r *http.Request) {
	u, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var req struct {
		Src  string `json:"src"`
		From int64  `json:"from"`
		To   int64  `json:"to"`
		Name string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad body: "+err.Error())
		return
	}
	s, code, err := a.k8sSourceOf(r.Context(), orDefault(req.Src, r.URL.Query().Get("src")))
	if err != nil {
		writeErr(w, code, err.Error())
		return
	}
	j := s.Journal()
	if j == nil {
		writeErr(w, http.StatusConflict, "a capture is one moment: there is no recording to keep")
		return
	}
	k, err := a.k8sKeepWindow(s, j, req.From, req.To, req.Name, u.Username)
	if err != nil {
		writeErr(w, http.StatusConflict, "keep the recording: "+err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, k)
}

func (a *App) k8sKeptOf(w http.ResponseWriter, r *http.Request) (k8sKept, bool) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return k8sKept{}, false
	}
	id, err := strconv.ParseInt(r.PathValue("rid"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad recording id")
		return k8sKept{}, false
	}
	k, err := a.store.K8sRecording(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "no such recording")
		return k8sKept{}, false
	}
	return k, true
}

func (a *App) handleK8sRecordingRename(w http.ResponseWriter, r *http.Request) {
	k, ok := a.k8sKeptOf(w, r)
	if !ok {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad body: "+err.Error())
		return
	}
	if req.Name = strings.TrimSpace(req.Name); req.Name == "" {
		writeErr(w, http.StatusBadRequest, "a recording needs a name")
		return
	}
	k.Name = k8sCutText(req.Name, k8sKeptName)
	if err := a.store.updateK8sRecording(k); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, k)
}

func (a *App) handleK8sRecordingDelete(w http.ResponseWriter, r *http.Request) {
	k, ok := a.k8sKeptOf(w, r)
	if !ok {
		return
	}
	if err := a.k8sDropKept(k.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": k.ID})
}

// ---------------------------------------------------------------- one file

const k8sRecordingFormat = "dbcanvas-k8s-recording-1"

type k8sRecordingMeta struct {
	Format    string `json:"format"`
	Name      string `json:"name"`
	Label     string `json:"label"`
	Operator  string `json:"operator"`
	Namespace string `json:"namespace"`
	From      int64  `json:"from"`
	To        int64  `json:"to"`
	CreatedAt string `json:"createdAt"`
	CreatedBy string `json:"createdBy"`
}

var k8sRecordingFiles = []string{"journal.jsonl", "objects.bin", "metrics.jsonl"}

func (a *App) handleK8sRecordingExport(w http.ResponseWriter, r *http.Request) {
	k, ok := a.k8sKeptOf(w, r)
	if !ok {
		return
	}
	dir := k8sKeptDir(k.ID)
	j, err := k8sOpenKept(dir)
	if err != nil {
		writeErr(w, http.StatusGone, "the recording's files are missing from this installation")
		return
	}
	// Opened together under the journal's lock: a bookmark written meanwhile replaces the file
	// and leaves these as they were.
	type part struct {
		name string
		f    *os.File
		size int64
	}
	var parts []part
	j.mu.Lock()
	for _, name := range k8sRecordingFiles {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		defer f.Close()
		if st, err := f.Stat(); err == nil {
			parts = append(parts, part{name, f, st.Size()})
		}
	}
	j.mu.Unlock()
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", orDefault(caseSlug(k.Name), "recording")+".k8srec.tar.gz"))
	gz, _ := gzip.NewWriterLevel(w, gzip.BestSpeed) // the objects are packed already
	tw := tar.NewWriter(gz)
	meta, _ := json.MarshalIndent(k8sRecordingMeta{k8sRecordingFormat, k.Name, k.Label, k.Operator, k.Namespace, k.From, k.To, k.CreatedAt, k.CreatedBy}, "", " ")
	now := time.Now()
	tw.WriteHeader(&tar.Header{Name: "meta.json", Mode: 0o600, Size: int64(len(meta)), ModTime: now, Typeflag: tar.TypeReg})
	tw.Write(meta)
	for _, p := range parts {
		if tw.WriteHeader(&tar.Header{Name: p.name, Mode: 0o600, Size: p.size, ModTime: now, Typeflag: tar.TypeReg}) != nil {
			return
		}
		if _, err := io.CopyN(tw, p.f, p.size); err != nil {
			return // the reader went away, or the file did: a cut archive says so itself
		}
	}
	tw.Close()
	gz.Close()
}

func (a *App) handleK8sRecordingImport(w http.ResponseWriter, r *http.Request) {
	u, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, k8sImportFile+1<<20)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeErr(w, http.StatusBadRequest, "could not read the upload: "+err.Error())
		return
	}
	defer r.MultipartForm.RemoveAll()
	f, _, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "choose a recording (.k8srec.tar.gz)")
		return
	}
	defer f.Close()
	k, err := a.k8sImport(f, u.Username)
	var full k8sKeptFull
	if errors.As(err, &full) {
		writeErr(w, http.StatusConflict, full.Error())
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, "this is not a recording that can be read: "+err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, k)
}

// k8sImport reads an exported recording. Nothing in it is trusted: only the four names, within
// limits, and every object is decoded, masked and written again as if it had come from a cluster.
func (a *App) k8sImport(r io.Reader, user string) (k8sKept, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return k8sKept{}, err
	}
	tmp, err := os.MkdirTemp("", "k8srec")
	if err != nil {
		return k8sKept{}, err
	}
	defer os.RemoveAll(tmp)
	var meta k8sRecordingMeta
	got := map[string]bool{}
	left := int64(k8sImportAll)
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return k8sKept{}, err
		}
		known := h.Name == "meta.json"
		for _, n := range k8sRecordingFiles {
			known = known || h.Name == n
		}
		if !known || h.Typeflag != tar.TypeReg || got[h.Name] {
			return k8sKept{}, fmt.Errorf("it holds %q, which does not belong in a recording", k8sCutText(h.Name, 80))
		}
		got[h.Name] = true
		if left -= h.Size; h.Size < 0 || left < 0 || (h.Name == "meta.json" && h.Size > 1<<20) {
			return k8sKept{}, errors.New("it is too large")
		}
		if h.Name == "meta.json" {
			b, err := io.ReadAll(tr)
			if err != nil {
				return k8sKept{}, err
			}
			if err := json.Unmarshal(b, &meta); err != nil {
				return k8sKept{}, fmt.Errorf("meta.json: %w", err)
			}
			continue
		}
		f, err := os.OpenFile(filepath.Join(tmp, h.Name), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return k8sKept{}, err
		}
		_, err = io.Copy(f, tr)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return k8sKept{}, err
		}
	}
	if meta.Format != k8sRecordingFormat || !got["journal.jsonl"] || !got["objects.bin"] {
		return k8sKept{}, errors.New("its meta.json, journal or objects are missing")
	}
	text := func(s string, n int) string { return k8sCutText(strings.TrimSpace(s), n) }
	k := k8sKept{Name: orDefault(text(meta.Name, k8sKeptName), "Imported recording"), Label: text(meta.Label, 200), Operator: text(meta.Operator, 40),
		Namespace: text(meta.Namespace, 100), To: 0, CreatedBy: user}
	return a.k8sKeepNew(k, func(dir string) error { return k8sImportInto(dir, tmp) })
}

var k8sKnownOps = map[string]bool{jAdd: true, jMod: true, jDel: true, jBase: true, jEvent: true, jGap: true, jBookmark: true, jNote: true, jMark: true}
var k8sKnownTones = map[string]bool{"": true, toneOK: true, toneWarn: true, toneBad: true, toneDone: true}

// k8sImportInto writes the recording unpacked in tmp anew into dir.
func k8sImportInto(dir, tmp string) error {
	blob, err := os.Open(filepath.Join(tmp, "objects.bin"))
	if err != nil {
		return err
	}
	defer blob.Close()
	st, err := blob.Stat()
	if err != nil {
		return err
	}
	out, err := openK8sJournal(dir, false)
	if err != nil {
		return err
	}
	defer out.close()
	object := func(e *k8sEntry) (json.RawMessage, error) {
		if e.Off < 0 || e.Len < 0 || e.Off > st.Size() || e.Len > st.Size()-e.Off {
			return nil, errors.New("an entry points outside the objects")
		}
		z, err := gzip.NewReader(io.NewSectionReader(blob, e.Off, e.Len))
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(io.LimitReader(z, k8sImportObject+1))
		if err != nil {
			return nil, err
		}
		if len(b) > k8sImportObject {
			return nil, errors.New("an object is too large")
		}
		it, err := k8sKeepItem(b, "", e.Kind)
		if err != nil {
			return nil, err
		}
		if k8sUID(&it) != e.UID {
			return nil, errors.New("an object is not the one its entry names")
		}
		e.Kind, e.Namespace, e.Name = it.Kind, it.Metadata.Namespace, it.Metadata.Name
		return it.Raw, nil
	}
	var batch []k8sNewEntry
	flush := func() error {
		if len(batch) > 0 {
			out.add(batch...)
			batch = batch[:0]
		}
		return out.failed
	}
	n := 0
	var budget int64 = 4 << 30 // unpacked, over all objects: a small file must not unpack without end
	err = k8sImportLinesOf(filepath.Join(tmp, "journal.jsonl"), func(line []byte) error {
		if n++; n > k8sImportLines {
			return errors.New("it has too many entries")
		}
		var e k8sEntry
		if err := json.Unmarshal(line, &e); err != nil {
			return fmt.Errorf("line %d of the journal: %w", n, err)
		}
		if !k8sKnownOps[e.Op] || e.T <= 0 || e.T > 1e14 || e.Until < 0 || e.Until > 1e14 || !k8sKnownTones[e.Tone] || !k8sKnownTones[e.WasTone] {
			return fmt.Errorf("line %d of the journal is not an entry", n)
		}
		if (e.Op == jAdd || e.Op == jMod || e.Op == jBase) != (e.Len > 0) || (e.UID == "" && e.Len > 0) || (e.Op == jEvent) != (e.Event != nil) {
			return fmt.Errorf("line %d of the journal is not complete", n)
		}
		k8sCleanEntry(&e)
		var raw json.RawMessage
		if e.Len > 0 {
			var err error
			if raw, err = object(&e); err != nil {
				return fmt.Errorf("line %d of the journal: %w", n, err)
			}
			if budget -= int64(len(raw)); budget < 0 {
				return errors.New("it unpacks to too much")
			}
		}
		e.Off, e.Len = 0, 0
		batch = append(batch, k8sNewEntry{e, raw})
		if len(batch) >= 200 {
			return flush()
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := flush(); err != nil {
		return err
	}
	name := filepath.Join(tmp, "metrics.jsonl")
	if _, err := os.Stat(name); err != nil {
		return nil
	}
	last := time.Time{}
	err = k8sImportLinesOf(name, func(line []byte) error {
		var s k8sMetrics
		if err := json.Unmarshal(line, &s); err != nil {
			return fmt.Errorf("the metrics: %w", err)
		}
		if s.At.Before(last) {
			return errors.New("the metrics are not in order")
		}
		last = s.At
		out.addSample(s)
		return out.failed
	})
	return err
}

func k8sImportLinesOf(name string, f func([]byte) error) error {
	in, err := os.Open(name)
	if err != nil {
		return err
	}
	defer in.Close()
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	for sc.Scan() {
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		if err := f(sc.Bytes()); err != nil {
			return err
		}
	}
	return sc.Err()
}

// k8sCleanEntry masks the words of an entry that came from a file.
func k8sCleanEntry(e *k8sEntry) {
	word := func(s string, n int) string { return k8sCutText(k8sMaskText(s), n) }
	e.UID, e.Kind, e.Namespace, e.Name = k8sCutText(e.UID, 400), k8sCutText(e.Kind, 100), k8sCutText(e.Namespace, 100), k8sCutText(e.Name, 260)
	e.By, e.ByText, e.Text, e.Ref = word(e.By, 200), word(e.ByText, 200), word(e.Text, k8sMarkMax), ""
	if len(e.Changes) > 200 {
		e.Changes = e.Changes[:200]
	}
	for i := range e.Changes {
		c := &e.Changes[i]
		key := c.Key
		if k := strings.LastIndexAny(strings.TrimRight(key, "]"), ".["); k >= 0 {
			key = strings.TrimRight(key[k+1:], "]")
		}
		secret := k8sSecretKey.MatchString(key) || (e.Kind == "Secret" && (strings.HasPrefix(c.Key, "data") || strings.HasPrefix(c.Key, "stringData")))
		for _, v := range []*string{&c.From, &c.To} {
			if *v = word(*v, 400); secret && *v != "" {
				*v = k8sMasked
			}
		}
		if c.Key = k8sCutText(c.Key, 400); !k8sKnownTones[c.Tone] {
			c.Tone = ""
		}
	}
	if ev := e.Event; ev != nil {
		ev.Message, ev.Reason = word(ev.Message, 4000), k8sCutText(ev.Reason, 200)
	}
}
