package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// opsarchive_keep.go: the captures that are kept: how one arrives, what is said about it, how long it
// stays, and how it goes.

const opsKeepSchema = `
CREATE TABLE IF NOT EXISTS k8s_dump_about (
  dump_id      INTEGER PRIMARY KEY,        -- k8s_dumps.id
  case_ref     TEXT NOT NULL DEFAULT '',
  remark       TEXT NOT NULL DEFAULT '',   -- k8s_dumps.note is its name
  keep         INTEGER NOT NULL DEFAULT 0, -- for good
  trigger_text TEXT NOT NULL DEFAULT '',   -- what took it
  when_id      INTEGER NOT NULL DEFAULT 0, -- k8s_alarms.id
  run_id       INTEGER NOT NULL DEFAULT 0, -- ops_runs.id, and its place there
  run_n        INTEGER NOT NULL DEFAULT 0,
  trashed_at   TEXT NOT NULL DEFAULT '',
  trashed_why  TEXT NOT NULL DEFAULT ''
);`

const (
	opsTrashKeep  = 24 * time.Hour
	opsOpenedKeep = 7 * 24 * time.Hour // the blocks of a large capture nobody opened
	opsCaseMax    = 100
	opsRemarkMax  = 4000
)

// ---------------------------------------------------------------- arriving

// opsUpload is an archive on disk that is not a capture yet.
type opsUpload struct {
	path, name, sha string
	size            int64
	about           opsDumpAbout
}

func (u *opsUpload) drop() {
	if u != nil && u.path != "" {
		os.Remove(u.path)
	}
}

func opsIncomingDir() string { return filepath.Join(k8sDumpDir(), "incoming") }

func opsTooLarge() error {
	return k8sUploadRefused{fmt.Errorf("the archive is larger than %s, the most that can be uploaded. Leave out what is not needed: the collector takes --namespace, and fewer log lines", humanBytes(float64(k8sUploadMax)))}
}

// opsStage writes an archive to disk as it comes, with its hash. Half of one leaves nothing behind.
func opsStage(r io.Reader, name string, size int64) (up *opsUpload, err error) {
	dir := opsIncomingDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if size > k8sUploadMax+1<<20 {
		return nil, opsTooLarge()
	}
	if free, ok := coreFreeBytes(dir); ok && size > 0 && free < size+(256<<20) {
		return nil, k8sUploadRefused{fmt.Errorf("the archive is %s and there is %s free where captures are kept", humanBytes(float64(size)), humanBytes(float64(max(0, free))))}
	}
	f, err := os.CreateTemp(dir, "upload-*.part")
	if err != nil {
		return nil, err
	}
	up = &opsUpload{path: f.Name(), name: opsFileName(name)}
	sum := sha256.New()
	defer func() {
		if e := f.Close(); err == nil {
			err = e
		}
		if err != nil {
			up.drop()
			up = nil
		}
	}()
	// What is not gzip is refused with its first bytes, not after the last.
	var magic [2]byte
	if n, _ := io.ReadFull(r, magic[:]); n < 2 || magic[0] != 0x1f || magic[1] != 0x8b {
		return up, k8sUploadRefused{errors.New("this is not a .tar.gz archive. Upload the cluster-dump.tar.gz as pt-k8s-debug-collector wrote it")}
	}
	w := io.MultiWriter(f, sum)
	if _, err = w.Write(magic[:]); err != nil {
		return up, err
	}
	n, err := io.CopyBuffer(w, io.LimitReader(r, k8sUploadMax-1), make([]byte, 1<<20))
	if up.size = n + 2; err != nil {
		return up, err
	}
	if up.size > k8sUploadMax {
		return up, opsTooLarge()
	}
	up.sha = hex.EncodeToString(sum.Sum(nil))
	return up, nil
}

func opsFileName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, `\`, "/"))
	if name == "" || name == "." || name == "/" {
		name = "cluster-dump.tar.gz"
	}
	if r := []rune(name); len(r) > 120 {
		name = string(r[:119]) + "…"
	}
	return name
}

// opsReceive takes the upload of a request: the part "file", and beside it name, caseRef and remark.
// It writes the error itself; the caller drops what it got.
func (a *App) opsReceive(w http.ResponseWriter, r *http.Request) (*opsUpload, bool) {
	var up *opsUpload
	fail := func(code int, msg string) (*opsUpload, bool) {
		up.drop()
		writeErr(w, code, msg)
		return nil, false
	}
	mr, err := r.MultipartReader()
	if err != nil {
		return fail(http.StatusBadRequest, "invalid upload")
	}
	var about opsDumpAbout
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fail(http.StatusBadRequest, "the upload ended before it was complete")
		}
		if p.FormName() == "file" && up == nil {
			if up, err = opsStage(p, p.FileName(), r.ContentLength); err != nil {
				var refused k8sUploadRefused
				if !errors.As(err, &refused) {
					err = fmt.Errorf("the upload was not completed: %w", err)
				}
				return fail(opsUploadCode(err), err.Error())
			}
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(p, 4*opsRemarkMax+1))
		v := string(b)
		switch p.FormName() {
		case "name":
			about.Name = &v
		case "caseRef":
			about.CaseRef = &v
		case "remark":
			about.Remark = &v
		}
	}
	if up == nil {
		return fail(http.StatusBadRequest, "no file provided")
	}
	if why := about.check(); why != "" {
		return fail(http.StatusBadRequest, why)
	}
	up.about = about
	return up, true
}

func opsUploadCode(err error) int {
	var refused k8sUploadRefused
	switch {
	case !errors.As(err, &refused):
		return http.StatusInternalServerError
	case strings.HasPrefix(err.Error(), "the archive is larger than"):
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusBadRequest
}

// opsReadUpload reads an upload that was kept, or, once, one that was not.
func opsReadUpload(file string, keepErr error) (opFiles, error) {
	if keepErr == nil {
		return k8sArchiveFiles(file)
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return opsReadStream(f, nil)
}

var k8sUploadMu sync.Mutex // two uploads of one file are one row, and the total is counted once

// opsKeepUpload makes an uploaded archive a capture. The same file again answers with the capture it
// is already, taken out of the trash if it was there.
func (a *App) opsKeepUpload(up *opsUpload) (k8sDump, error) {
	k8sUploadMu.Lock()
	defer k8sUploadMu.Unlock()
	if id, ok := a.store.k8sUploadBySHA(up.sha); ok {
		if l, err := a.store.k8sDumpsWhere(`WHERE d.id=?`, id); err == nil && len(l) == 1 {
			if !l[0].Missing {
				if err := a.store.opsSetTrashed(id, "", ""); err != nil {
					return k8sDump{}, err
				}
				if err := a.store.opsSetAbout(id, up.about); err != nil {
					return k8sDump{}, err
				}
				return a.store.K8sDump(id)
			}
			a.opsPurge(l[0]) // its file is gone; this one replaces it
		}
	}
	used, err := a.store.k8sUploadsSize()
	if err != nil {
		return k8sDump{}, err
	}
	full := used+up.size > k8sUploadsMax
	now := time.Now().UTC()
	d := k8sDump{SizeBytes: up.size, UploadedAt: now.Format(time.RFC3339), FileName: up.name,
		Path: filepath.Join(k8sDumpDir(), "upload-"+up.sha[:16]+".tar.gz")}
	if full { // read where it is, to say what is wrong with it first
		d.Path = up.path
	} else if err := os.Rename(up.path, d.Path); err != nil {
		return k8sDump{}, err
	}
	back := func(err error) (k8sDump, error) {
		opsForgetFile(d.Path)
		if !full {
			os.Rename(d.Path, up.path) // the caller may still read it, and drops it
		}
		return k8sDump{}, err
	}
	files, err := k8sArchiveFiles(d.Path)
	if err != nil {
		return back(k8sUploadRefused{err})
	}
	objects := 0
	if d.Cluster, d.Operator, d.CapturedAt, objects = k8sUploadFacts(files, up.name, now); objects == 0 {
		return back(k8sUploadRefused{errors.New("there are no Kubernetes objects in this archive. Is it a pt-k8s-debug-collector cluster-dump?")})
	}
	if full {
		return back(k8sUploadRefused{fmt.Errorf("the uploaded captures kept here take %s of %s, and this one is %s. Delete one that is not needed any more",
			humanBytes(float64(used)), humanBytes(float64(k8sUploadsMax)), humanBytes(float64(up.size)))})
	}
	if d.ID, err = a.store.InsertK8sDump(d); err != nil {
		return back(err)
	}
	if _, err = a.store.db.Exec(`INSERT INTO k8s_dump_uploads (dump_id, uploaded_at, file_name, sha256) VALUES (?,?,?,?)`, d.ID, d.UploadedAt, d.FileName, up.sha); err == nil {
		err = a.store.opsSetAbout(d.ID, up.about)
	}
	if err != nil {
		a.store.DeleteK8sDump(d.ID)
		return back(err)
	}
	a.opsSeenFill()
	return a.store.K8sDump(d.ID)
}

// ---------------------------------------------------------------- what is said about one

// opsDumpAbout is what a person can change; nil leaves it.
type opsDumpAbout struct {
	Name    *string `json:"name"`
	CaseRef *string `json:"caseRef"`
	Remark  *string `json:"remark"`
	Keep    *bool   `json:"keep"`
}

func (b *opsDumpAbout) check() string {
	for _, f := range []struct {
		v    *string
		most int
		what string
	}{{b.Name, k8sNoteMax, "a name"}, {b.CaseRef, opsCaseMax, "a case reference"}, {b.Remark, opsRemarkMax, "a note"}} {
		if f.v == nil {
			continue
		}
		*f.v = strings.TrimSpace(*f.v)
		if len([]rune(*f.v)) > f.most {
			return fmt.Sprintf("%s holds up to %d characters", f.what, f.most)
		}
	}
	return ""
}

func (s *Store) opsAboutRow(id int64) error {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO k8s_dump_about (dump_id) VALUES (?)`, id)
	return err
}

func (s *Store) opsSetAbout(id int64, b opsDumpAbout) error {
	if err := s.opsAboutRow(id); err != nil {
		return err
	}
	if b.Name != nil {
		if err := s.SetK8sDumpNote(id, *b.Name); err != nil {
			return err
		}
	}
	_, err := s.db.Exec(`UPDATE k8s_dump_about SET case_ref=COALESCE(?,case_ref), remark=COALESCE(?,remark), keep=COALESCE(?,keep) WHERE dump_id=?`,
		b.CaseRef, b.Remark, b.Keep, id)
	return err
}

func (s *Store) opsSetTrashed(id int64, at, why string) error {
	if err := s.opsAboutRow(id); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE k8s_dump_about SET trashed_at=?, trashed_why=? WHERE dump_id=?`, at, why, id)
	return err
}

// ---------------------------------------------------------------- going

// opsDumpGone are called when a capture is really deleted, a day after it went to the trash. A part
// that stores something per capture appends its own from an init().
var opsDumpGone []func(a *App, id int64)

// opsForgetFile drops what was made of an archive: what is open, and the blocks on disk.
func opsForgetFile(file string) {
	k8sForgetArchive(file)
	os.RemoveAll(opsSpillDir(file))
	os.RemoveAll(opsSpillDir(file) + ".part")
}

func (a *App) opsTrash(d k8sDump, why string) error {
	if err := a.store.opsSetTrashed(d.ID, nowRFC3339(), why); err != nil {
		return err
	}
	opsForget(fmt.Sprintf("dump:%d", d.ID))
	opsForgetFile(d.Path)
	return nil
}

// opsPurge deletes a capture for good: its file, its rows and what every part kept about it.
func (a *App) opsPurge(d k8sDump) error {
	if err := os.Remove(d.Path); err != nil && !os.IsNotExist(err) {
		return err // the row stays, and it is tried again
	}
	opsForget(fmt.Sprintf("dump:%d", d.ID))
	opsForgetFile(d.Path)
	os.Remove(opsStillFile(&d)) // what was asked again of it (opsstillrun.go)
	for _, f := range opsDumpGone {
		f(a, d.ID)
	}
	return a.store.DeleteK8sDump(d.ID)
}

func (s *Store) opsTrashed() ([]k8sDump, error) {
	l, err := s.k8sDumpsWhere(`WHERE COALESCE(b.trashed_at,'')<>''`)
	sort.SliceStable(l, func(i, j int) bool { return l[i].TrashedAt > l[j].TrashedAt })
	return opsSome(l), err
}

// ---------------------------------------------------------------- how long they stay

// opsRetention is the setting: everything stays, or what is younger than Days, or the newest that fit
// in Bytes.
type opsRetention struct {
	Mode  string `json:"mode"` // all | days | size
	Days  int    `json:"days,omitempty"`
	Bytes int64  `json:"bytes,omitempty"`
}

// opsRetentionRun is what the last pass did.
type opsRetentionRun struct {
	At      string           `json:"at"`
	Removed []opsRetentionGo `json:"removed"`
	Text    string           `json:"text"`
}

type opsRetentionGo struct {
	ID    int64  `json:"id"`
	Label string `json:"label"`
	Bytes int64  `json:"bytes"`
}

func (s *opsRetention) check() string {
	switch s.Mode {
	case "all":
		s.Days, s.Bytes = 0, 0
	case "days":
		if s.Bytes = 0; s.Days < 1 || s.Days > 3650 {
			return "days is a number from 1 to 3650"
		}
	case "size":
		if s.Days = 0; s.Bytes < 1<<20 {
			return "the size is at least 1 MiB"
		}
	default:
		return "mode is one of all, days, size"
	}
	return ""
}

func (s opsRetention) words() string {
	switch s.Mode {
	case "days":
		return "captures older than " + k8sCount(s.Days, "day", "days") + " go"
	case "size":
		return "the oldest captures go when all together are over " + humanBytes(float64(s.Bytes))
	}
	return "every capture is kept"
}

// since is when a capture came to be here: a customer's from last month that was uploaded today is new.
func (d *k8sDump) since() time.Time {
	t, _ := time.Parse(time.RFC3339, firstNonEmpty(d.UploadedAt, d.CapturedAt))
	return t
}

// opsRetained are the captures the setting lets go, oldest first. What is kept for good never is, and
// counts for the size.
func opsRetained(s opsRetention, l []k8sDump, now time.Time) []k8sDump {
	l = append([]k8sDump(nil), l...)
	sort.SliceStable(l, func(i, j int) bool { return l[i].since().Before(l[j].since()) })
	out := []k8sDump{}
	var total int64
	for _, d := range l {
		total += d.SizeBytes
	}
	for _, d := range l {
		if d.Keep {
			continue
		}
		switch s.Mode {
		case "days":
			if at := d.since(); !at.IsZero() && now.Sub(at) > time.Duration(s.Days)*24*time.Hour {
				out = append(out, d)
			}
		case "size":
			if total > s.Bytes {
				out = append(out, d)
				total -= d.SizeBytes
			}
		}
	}
	return out
}

const (
	opsRetentionKey     = "opsummary.retention"
	opsRetentionLastKey = "opsummary.retention.last"
)

func (s *Store) opsRetention() opsRetention {
	var r opsRetention
	if v, err := s.AppSetting(opsRetentionKey); err != nil || json.Unmarshal([]byte(v), &r) != nil || r.check() != "" {
		return opsRetention{Mode: "all"}
	}
	return r
}

func (s *Store) opsRetentionLast() *opsRetentionRun {
	v, _ := s.AppSetting(opsRetentionLastKey)
	r := &opsRetentionRun{}
	if json.Unmarshal([]byte(v), r) != nil {
		return nil
	}
	r.Removed = opsSome(r.Removed)
	return r
}

// name is a capture as a person knows it.
func (d *k8sDump) called() string {
	if d.Note != "" {
		return d.Note
	}
	return d.label()
}

// opsRetentionPass applies the setting. What it lets go is in the trash for a day, and it is said.
func (a *App) opsRetentionPass(now time.Time) (*opsRetentionRun, error) {
	s := a.store.opsRetention()
	run := &opsRetentionRun{At: now.UTC().Format(time.RFC3339), Removed: []opsRetentionGo{}}
	if s.Mode != "all" {
		l, err := a.store.AllK8sDumps()
		if err != nil {
			return nil, err
		}
		var names []string
		var size int64
		for _, d := range opsRetained(s, l, now) {
			if err := a.opsTrash(d, "retention: "+s.words()); err != nil {
				return nil, err
			}
			run.Removed = append(run.Removed, opsRetentionGo{d.ID, d.called(), d.SizeBytes})
			names = append(names, d.called())
			size += d.SizeBytes
		}
		if n := len(names); n > 0 {
			run.Text = fmt.Sprintf("%s (%s) moved to the trash, because %s: %s", k8sCount(n, "capture was", "captures were"),
				humanBytes(float64(size)), s.words(), k8sSomeOf(names, 5))
			a.notify(Notification{Type: "capture.retention", Severity: "info", Title: k8sCount(n, "old capture", "old captures") + " removed",
				Body: run.Text + ". They can be brought back for a day, in Diagnose, Operator Summary."})
		}
	}
	b, _ := json.Marshal(run)
	return run, a.store.SetAppSetting(opsRetentionLastKey, string(b))
}

// ---------------------------------------------------------------- the pass

// opsArchiveLoop cleans up at start and every hour after: the trash that is a day old, the setting once
// a day, and what large captures left on disk. A series that is due is started from here too.
func (a *App) opsArchiveLoop(stop <-chan struct{}) {
	// Nothing can still be arriving from before the start.
	os.RemoveAll(opsIncomingDir())
	parts, _ := filepath.Glob(filepath.Join(k8sDumpDir(), "opened", "*.part"))
	for _, p := range parts {
		os.RemoveAll(p)
	}
	a.opsHousekeeping(time.Now(), true)
	next := time.Now().Add(time.Hour)
	for {
		if now := time.Now(); !now.Before(next) {
			next = now.Add(time.Hour)
			a.opsHousekeeping(now, false)
		}
		a.opsRunsTick(time.Now())
		select {
		case <-stop:
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func (a *App) opsHousekeeping(now time.Time, start bool) {
	last := a.store.opsRetentionLast()
	if last != nil {
		at, err := time.Parse(time.RFC3339, last.At)
		start = start || err != nil || now.Sub(at) >= 24*time.Hour
	}
	if start || last == nil {
		if _, err := a.opsRetentionPass(now); err != nil {
			log.Printf("captures: the retention setting was not applied: %v", err)
		}
	}
	a.opsEmptyTrash(now)
	// Blocks nobody asked for in a week, and those of a file that is gone. They are made again.
	list, _ := os.ReadDir(filepath.Join(k8sDumpDir(), "opened"))
	for _, e := range list {
		dir := filepath.Join(k8sDumpDir(), "opened", e.Name())
		if strings.HasSuffix(dir, ".part") {
			continue // being written
		}
		st, err := os.Stat(filepath.Join(dir, "index.json"))
		_, gone := os.Stat(filepath.Join(k8sDumpDir(), e.Name()))
		if err != nil || gone != nil || now.Sub(st.ModTime()) > opsOpenedKeep {
			os.RemoveAll(dir)
		}
	}
}

func (a *App) opsEmptyTrash(now time.Time) {
	l, err := a.store.opsTrashed()
	if err != nil {
		log.Printf("captures: %v", err)
	}
	for _, d := range l {
		if at, err := time.Parse(time.RFC3339, d.TrashedAt); err == nil && now.Sub(at) < opsTrashKeep {
			continue
		}
		if err := a.opsPurge(d); err != nil {
			log.Printf("captures: %s was not deleted: %v", d.called(), err)
		}
	}
}

// ---------------------------------------------------------------- endpoints

// opsSignedIn writes the error itself.
func (a *App) opsSignedIn(w http.ResponseWriter, r *http.Request) (User, bool) {
	u, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
	}
	return u, ok
}

func (a *App) handleOpSummaryDumps(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.opsSignedIn(w, r); !ok {
		return
	}
	dumps, err := a.store.AllK8sDumps()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "list captures: "+err.Error())
		return
	}
	trash, _ := a.store.opsTrashed()
	var size int64
	for _, d := range dumps {
		size += d.SizeBytes
	}
	out := map[string]any{"dumps": opsSome(dumps), "trash": len(trash), "bytes": size, "uploadMax": k8sUploadMax, "retention": a.store.opsRetention()}
	if free, ok := coreFreeBytes(filepath.Dir(k8sDumpDir())); ok {
		out["free"] = free
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) handleOpsDumpAdd(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.opsSignedIn(w, r); !ok {
		return
	}
	up, ok := a.opsReceive(w, r)
	if !ok {
		return
	}
	defer up.drop()
	id, had := a.store.k8sUploadBySHA(up.sha)
	d, err := a.opsKeepUpload(up)
	if err != nil {
		writeErr(w, opsUploadCode(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"dump": d, "same": had && id == d.ID})
}

func (a *App) handleOpsDumpEdit(w http.ResponseWriter, r *http.Request) {
	d, ok := a.k8sDumpOfPath(w, r)
	if !ok {
		return
	}
	var b opsDumpAbout
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&b) != nil {
		writeErr(w, http.StatusBadRequest, "invalid request")
		return
	}
	if why := b.check(); why != "" {
		writeErr(w, http.StatusBadRequest, why)
		return
	}
	if err := a.store.opsSetAbout(d.ID, b); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	d, _ = a.store.K8sDump(d.ID)
	writeJSON(w, http.StatusOK, map[string]any{"dump": d})
}

func (a *App) handleOpsTrash(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.opsSignedIn(w, r); !ok {
		return
	}
	l, err := a.store.opsTrashed()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"trash": l, "hours": int(opsTrashKeep.Hours())})
}

// opsTrashedOf is the capture of {did} in the trash. It writes the error itself.
func (a *App) opsTrashedOf(w http.ResponseWriter, r *http.Request) (k8sDump, bool) {
	if _, ok := a.opsSignedIn(w, r); !ok {
		return k8sDump{}, false
	}
	id, _ := strconv.ParseInt(r.PathValue("did"), 10, 64)
	l, err := a.store.k8sDumpsWhere(`WHERE d.id=? AND COALESCE(b.trashed_at,'')<>''`, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return k8sDump{}, false
	}
	if len(l) == 0 {
		writeErr(w, http.StatusNotFound, "that capture is not in the trash any more")
		return k8sDump{}, false
	}
	return l[0], true
}

func (a *App) handleOpsTrashBack(w http.ResponseWriter, r *http.Request) {
	d, ok := a.opsTrashedOf(w, r)
	if !ok {
		return
	}
	if err := a.store.opsSetTrashed(d.ID, "", ""); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Taken back from the retention setting, it would go again the next day.
	keep := strings.HasPrefix(d.TrashedWhy, "retention")
	if keep {
		a.store.opsSetAbout(d.ID, opsDumpAbout{Keep: &keep})
	}
	d, _ = a.store.K8sDump(d.ID)
	writeJSON(w, http.StatusOK, map[string]any{"dump": d})
}

func (a *App) handleOpsTrashPurge(w http.ResponseWriter, r *http.Request) {
	d, ok := a.opsTrashedOf(w, r)
	if !ok {
		return
	}
	if err := a.opsPurge(d); err != nil {
		writeErr(w, http.StatusInternalServerError, "delete: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": d.ID})
}

func (a *App) handleOpsRetention(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.opsSignedIn(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"retention": a.store.opsRetention(), "last": a.store.opsRetentionLast()})
}

// handleOpsRetentionSet takes the setting and applies it, or with ?try=1 only says what would go.
func (a *App) handleOpsRetentionSet(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.opsSignedIn(w, r); !ok {
		return
	}
	var s opsRetention
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&s) != nil {
		writeErr(w, http.StatusBadRequest, "invalid request")
		return
	}
	if why := s.check(); why != "" {
		writeErr(w, http.StatusBadRequest, why)
		return
	}
	if r.URL.Query().Get("try") != "" {
		l, err := a.store.AllK8sDumps()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		would := []opsRetentionGo{}
		for _, d := range opsRetained(s, l, time.Now()) {
			would = append(would, opsRetentionGo{d.ID, d.called(), d.SizeBytes})
		}
		writeJSON(w, http.StatusOK, map[string]any{"would": would})
		return
	}
	b, _ := json.Marshal(s)
	if err := a.store.SetAppSetting(opsRetentionKey, string(b)); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	run, err := a.opsRetentionPass(time.Now())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"retention": s, "last": run})
}

func (a *App) handleOpsOpening(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.opsSignedIn(w, r); !ok {
		return
	}
	id, _ := strconv.ParseInt(strings.TrimPrefix(r.URL.Query().Get("src"), "dump:"), 10, 64)
	d, err := a.store.K8sDump(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "no such capture")
		return
	}
	percent, reading := opsOpening(d.Path)
	writeJSON(w, http.StatusOK, map[string]any{"reading": reading, "percent": percent})
}

func init() {
	opsRoutes = append(opsRoutes,
		apiRoute{Method: "POST", Path: "/api/opsummary/dumps", Group: gOpSum, Media: mediaMultipart, Handler: m((*App).handleOpsDumpAdd),
			Summary: "Keep a cluster-dump from anywhere: the part `file`, and optionally `name`, `caseRef` and `remark`. The same file again answers with the capture it is already."},
		apiRoute{Method: "PUT", Path: "/api/opsummary/dumps/{did}", Group: gOpSum, Handler: m((*App).handleOpsDumpEdit),
			Summary: "Change what is said about a kept capture: {\"name\", \"caseRef\", \"remark\", \"keep\"}; what is left out stays. `keep` protects it from the retention setting."},
		apiRoute{Method: "DELETE", Path: "/api/opsummary/dumps/{did}", Group: gOpSum, Handler: m((*App).handleK8sDumpDelete),
			Summary: "Put a kept capture in the trash. It can be brought back for a day, then its file and all that was kept about it are deleted."},
		apiRoute{Method: "GET", Path: "/api/opsummary/trash", Group: gOpSum, Handler: m((*App).handleOpsTrash),
			Summary: "The deleted captures that can still be brought back, and why each went."},
		apiRoute{Method: "POST", Path: "/api/opsummary/trash/{did}/restore", Group: gOpSum, Handler: m((*App).handleOpsTrashBack),
			Summary: "Bring a deleted capture back. One the retention setting removed is kept for good from then on."},
		apiRoute{Method: "DELETE", Path: "/api/opsummary/trash/{did}", Group: gOpSum, Handler: m((*App).handleOpsTrashPurge),
			Summary: "Delete a capture in the trash now, for good."},
		apiRoute{Method: "GET", Path: "/api/opsummary/retention", Group: gOpSum, Handler: m((*App).handleOpsRetention),
			Summary: "How long captures are kept, and what the last daily pass removed."},
		apiRoute{Method: "PUT", Path: "/api/opsummary/retention", Group: gOpSum, Handler: m((*App).handleOpsRetentionSet),
			Summary: "Set how long captures are kept and apply it: {\"mode\": \"all\"}, {\"mode\": \"days\", \"days\"} or {\"mode\": \"size\", \"bytes\"}. With ?try=1 it only says what would go."},
		apiRoute{Method: "GET", Path: "/api/opsummary/opening", Group: gOpSum, Handler: m((*App).handleOpsOpening),
			Summary: "How far the reading of a large capture is, while another request waits for it: ?src=dump:<id>."},
	)
}
