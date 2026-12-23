package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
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

// k8suploads.go: a cluster-dump from somewhere else, kept like one taken here.
//
// It is a row of k8s_dumps with no stack, so Operator Summary and Kubernetes States list the same
// captures and either can delete one. What only an upload has is in k8s_dump_uploads.

const k8sUploadsSchema = `
CREATE TABLE IF NOT EXISTS k8s_dump_uploads (
  dump_id     INTEGER PRIMARY KEY,         -- k8s_dumps.id
  uploaded_at TEXT NOT NULL,
  file_name   TEXT NOT NULL DEFAULT '',
  sha256      TEXT NOT NULL DEFAULT ''     -- the same file again is the same capture
);`

const (
	k8sUploadMax = 512 << 20 // one archive as uploaded; opArchiveLimit bounds it unpacked
	k8sNoteMax   = 300
)

// k8sUploadsMax is what all uploads together may take. A variable for the tests.
var k8sUploadsMax int64 = 2 << 30

// k8sUploadRefused is an upload that is not kept because of what it is.
type k8sUploadRefused struct{ error }

// label names a capture where one line has to do.
func (d k8sDump) label() string {
	at := d.CapturedAt
	if t, err := time.Parse(time.RFC3339, at); err == nil {
		at = t.UTC().Format("2006-01-02 15:04:05 UTC")
	}
	name := d.Cluster
	if d.FileName != "" && d.FileName != d.Cluster {
		name += " (" + d.FileName + ")"
	}
	return name + " · " + at
}

// k8sUploadedFile reads the file of a multipart upload. It writes the error itself.
func k8sUploadedFile(w http.ResponseWriter, r *http.Request) (data []byte, name string, ok bool) {
	tooLarge := fmt.Sprintf("the archive is larger than %s, the most that can be uploaded", humanBytes(float64(k8sUploadMax)))
	r.Body = http.MaxBytesReader(w, r.Body, k8sUploadMax+1<<20)
	if err := r.ParseMultipartForm(96 << 20); err != nil {
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			writeErr(w, http.StatusRequestEntityTooLarge, tooLarge)
		} else {
			writeErr(w, http.StatusBadRequest, "invalid upload")
		}
		return nil, "", false
	}
	defer r.MultipartForm.RemoveAll()
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "no file provided")
		return nil, "", false
	}
	defer file.Close()
	if data, err = io.ReadAll(io.LimitReader(file, k8sUploadMax+1)); err != nil {
		writeErr(w, http.StatusBadRequest, "read upload: "+err.Error())
		return nil, "", false
	}
	if len(data) > k8sUploadMax {
		writeErr(w, http.StatusRequestEntityTooLarge, tooLarge)
		return nil, "", false
	}
	name = filepath.Base(strings.ReplaceAll(hdr.Filename, `\`, "/"))
	if name == "" || name == "." || name == "/" {
		name = "cluster-dump.tar.gz"
	}
	if r := []rune(name); len(r) > 120 {
		name = string(r[:119]) + "…"
	}
	return data, name, true
}

// The collector's own file name since percona-toolkit 3.7: cluster-dump_2026-12-22_10-11-12.tar.gz.
var k8sNameTime = regexp.MustCompile(`(20\d\d)-?(\d\d)-?(\d\d)[T_-]?(\d\d)[-_:]?(\d\d)[-_:]?(\d\d)`)

// k8sUploadFacts reads from an archive what a capture taken here is told: which database cluster,
// which operator, and when.
func k8sUploadFacts(files opFiles, name string, now time.Time) (cluster, operator, at string, objects int) {
	m := k8sMomentOfArchive(files, "")
	k8sNameOperator(m)
	var names []string
	for i := range m.Items {
		it := &m.Items[i]
		if k8sOperatorOfGroup(k8sGroupOf(it)) == m.Operator && m.Operator != "" && len(it.Metadata.OwnerReferences) == 0 && k8sIsDatabaseKind(it.Kind) {
			names = append(names, it.Metadata.Name)
		}
	}
	sort.Strings(names)
	cluster = k8sSomeOf(names, 2)
	if cluster == "" {
		cluster = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(name, ".gz"), ".tar"), ".tgz")
	}
	// Its newest event is the capture's own clock; the file's name is second best.
	t := m.At
	if t.IsZero() {
		if g := k8sNameTime.FindStringSubmatch(name); g != nil {
			t, _ = time.Parse("20060102150405", strings.Join(g[1:], ""))
		}
	}
	if t.IsZero() || t.After(now) {
		t = now
	}
	return cluster, m.Operator, t.UTC().Format(time.RFC3339), len(m.Items)
}

// k8sIsDatabaseKind says whether an operator's kind is the database itself and not something done to
// it: PerconaXtraDBCluster, PerconaServerMySQL, PostgresCluster, Cluster, DatabaseCluster.
func k8sIsDatabaseKind(kind string) bool {
	switch strings.ToLower(kind) {
	case "perconaxtradbcluster", "perconaservermysql", "perconaservermongodb", "perconapgcluster", "postgrescluster", "cluster", "databasecluster":
		return true
	}
	return false
}

var k8sUploadMu sync.Mutex // two uploads of one file are one row, and the total is counted once

// keepK8sUpload writes an uploaded archive to disk and indexes it. The same file again answers with
// the row it already has.
func (a *App) keepK8sUpload(name string, data []byte) (k8sDump, error) {
	k8sUploadMu.Lock()
	defer k8sUploadMu.Unlock()
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	if id, ok := a.store.k8sUploadBySHA(sha); ok {
		if d, err := a.store.K8sDump(id); err == nil {
			if _, err := os.Stat(d.Path); err == nil {
				return d, nil
			}
			a.store.DeleteK8sDump(id) // its file is gone; this one replaces it
		}
	}
	files, err := readOpArchive(data)
	if err != nil {
		return k8sDump{}, k8sUploadRefused{err}
	}
	now := time.Now().UTC()
	cluster, operator, at, objects := k8sUploadFacts(files, name, now)
	if objects == 0 {
		return k8sDump{}, k8sUploadRefused{errors.New("there are no Kubernetes objects in this archive. Is it a pt-k8s-debug-collector cluster-dump?")}
	}
	used, err := a.store.k8sUploadsSize()
	if err != nil {
		return k8sDump{}, err
	}
	if used+int64(len(data)) > k8sUploadsMax {
		return k8sDump{}, k8sUploadRefused{fmt.Errorf("the uploaded captures kept here take %s of %s, and this one is %s. Delete one that is not needed any more",
			humanBytes(float64(used)), humanBytes(float64(k8sUploadsMax)), humanBytes(float64(len(data))))}
	}
	dir := k8sDumpDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return k8sDump{}, err
	}
	d := k8sDump{Cluster: cluster, Operator: operator, CapturedAt: at, SizeBytes: int64(len(data)),
		Path: filepath.Join(dir, "upload-"+sha[:16]+".tar.gz"), UploadedAt: now.Format(time.RFC3339), FileName: name}
	if err := os.WriteFile(d.Path, data, 0o600); err != nil {
		os.Remove(d.Path)
		return k8sDump{}, err
	}
	if d.ID, err = a.store.InsertK8sDump(d); err == nil {
		_, err = a.store.db.Exec(`INSERT INTO k8s_dump_uploads (dump_id, uploaded_at, file_name, sha256) VALUES (?,?,?,?)`, d.ID, d.UploadedAt, d.FileName, sha)
		if err != nil {
			a.store.DeleteK8sDump(d.ID)
		}
	}
	if err != nil {
		os.Remove(d.Path)
		return k8sDump{}, err
	}
	return d, nil
}

func (s *Store) k8sUploadBySHA(sha string) (id int64, ok bool) {
	err := s.db.QueryRow(`SELECT dump_id FROM k8s_dump_uploads WHERE sha256=?`, sha).Scan(&id)
	return id, err == nil
}

func (s *Store) k8sUploadsSize() (n int64, err error) {
	err = s.db.QueryRow(`SELECT COALESCE(SUM(d.size_bytes),0) FROM k8s_dumps d JOIN k8s_dump_uploads u ON u.dump_id = d.id`).Scan(&n)
	return n, err
}

func (s *Store) SetK8sDumpNote(id int64, note string) error {
	_, err := s.db.Exec(`UPDATE k8s_dumps SET note=? WHERE id=?`, note, id)
	return err
}

// ---------------------------------------------------------------- endpoints

// k8sDumpOfPath is the row of {did}, whether or not its file is still there.
func (a *App) k8sDumpOfPath(w http.ResponseWriter, r *http.Request) (k8sDump, bool) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return k8sDump{}, false
	}
	id, err := strconv.ParseInt(r.PathValue("did"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad capture id")
		return k8sDump{}, false
	}
	d, err := a.store.K8sDump(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "no such capture")
		return k8sDump{}, false
	}
	return d, true
}

func (a *App) handleK8sDumpNote(w http.ResponseWriter, r *http.Request) {
	d, ok := a.k8sDumpOfPath(w, r)
	if !ok {
		return
	}
	var body struct {
		Note string `json:"note"`
	}
	if err := decode(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request body")
		return
	}
	d.Note = strings.TrimSpace(body.Note)
	if len([]rune(d.Note)) > k8sNoteMax {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("a note holds up to %d characters", k8sNoteMax))
		return
	}
	if err := a.store.SetK8sDumpNote(d.ID, d.Note); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"dump": d})
}

// handleK8sSources is everything the board can be drawn from, for the picker.
func (a *App) handleK8sSources(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	clusters, err := a.k8sClusterList()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	dumps, err := a.store.AllK8sDumps()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "list captures: "+err.Error())
		return
	}
	captures, uploads := []k8sDump{}, []k8sDump{}
	var used int64
	for _, d := range dumps {
		if d.UploadedAt != "" {
			uploads = append(uploads, d)
			used += d.SizeBytes
		} else {
			captures = append(captures, d)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"live": a.k8sTargets(r.Context()), "clusters": clusters, "captures": captures, "uploads": uploads,
		"uploadedBytes": used, "uploadLimitBytes": k8sUploadsMax,
	})
}
