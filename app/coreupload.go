package main

import (
	"archive/tar"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// coreupload.go — "Upload a core": a core from another server, from the kit's collector bundle
// (core-bundle-<host>-<time>.tar.zst, .tar.gz or .tar) or as a bare core and its server binary
// (with an optional tarball of the libraries), brought to the same place and the same layout as a
// core DBCanvas collected from one of its own nodes:
//
//	GDB_MOUNT_ROOT/dbcanvas/upload-<host>-<time>-<rand>/cores/<core>
//	                                                   /cores/<core>.beside/   (masked)
//	                                                   /libs/<the crashed host's paths>
//
// so an analysis client mounts it as it mounts a collected core, and Analyse prepares it the
// same way (product, exact version, OS and architecture are worked out here).
//
// Cores are gigabytes. The upload is streamed to a staging directory on disk (CORE_UPLOAD_DIR,
// by default core-uploads beside the database), never held in memory, under a size limit
// (CORE_UPLOAD_MAX_BYTES, 32 GiB by default). It can be sent in one multipart request, or in
// pieces with offsets so that a broken connection resumes where it stopped (raw mode, below).
// Then a job unpacks, checks, masks and places it, and GET /api/gdb/uploads/{id} says how far it
// got. The app never touches a host path: the files reach GDB_MOUNT_ROOT through a helper
// container's archive API, as a collected core's do.
//
// Secrets: the option files and the command line beside the core are masked as the collector
// masks them, whatever the bundle says; nothing here logs a file's content.

const (
	coreUploadMaxEntries = 500000
	coreUploadIDPrefix   = "up-"
	// coreUploadKeep is how long an unfinished upload's pieces are kept for a resume.
	coreUploadKeep = 48 * time.Hour
)

// coreUploadMaxBytes is the most an upload may send: CORE_UPLOAD_MAX_BYTES (bytes, or with a
// K, M, G or T suffix), 32 GiB by default.
func coreUploadMaxBytes() int64 { return coreSizeEnv("CORE_UPLOAD_MAX_BYTES", 32<<30) }

// coreUploadMaxUnpacked is the most an upload may unpack to (a core compresses well):
// CORE_UPLOAD_MAX_UNPACKED, four times the upload limit by default.
func coreUploadMaxUnpacked() int64 {
	return coreSizeEnv("CORE_UPLOAD_MAX_UNPACKED", 4*coreUploadMaxBytes())
}

func coreSizeEnv(key string, def int64) int64 {
	v := strings.ToUpper(strings.TrimSpace(os.Getenv(key)))
	if v == "" {
		return def
	}
	mult := int64(1)
	v = strings.TrimSuffix(strings.TrimSuffix(v, "B"), "I")
	switch {
	case strings.HasSuffix(v, "K"):
		mult = 1 << 10
	case strings.HasSuffix(v, "M"):
		mult = 1 << 20
	case strings.HasSuffix(v, "G"):
		mult = 1 << 30
	case strings.HasSuffix(v, "T"):
		mult = 1 << 40
	}
	n, err := strconv.ParseInt(strings.TrimRight(v, "KMGT"), 10, 64)
	if err != nil || n <= 0 {
		log.Printf("%s=%q is not a size: %d bytes are used", key, os.Getenv(key), def)
		return def
	}
	return n * mult
}

// coreUploadRoot is the staging directory. A var so tests can move it.
var coreUploadRoot = func() string {
	if d := strings.TrimSpace(os.Getenv("CORE_UPLOAD_DIR")); d != "" {
		return d
	}
	return filepath.Join(filepath.Dir(envOr("DB_PATH", "dbcanvas.db")), "core-uploads")
}

// The files an upload may carry. options may come several times (one per option file).
var coreUploadPartNames = map[string]string{
	"bundle":   "the collector's bundle (.tar.zst, .tar.gz or .tar)",
	"core":     "the core file (plain, .zst or .gz)",
	"binary":   "the server binary that wrote the core",
	"libs":     "a tarball of the crashed host's libraries (a sysroot tree or a flat directory)",
	"beside":   "a tarball of the files collected beside the core (<core>.beside/)",
	"options":  "an option file (my.cnf, postgresql.conf, mongod.conf, valkey.conf); masked",
	"errorlog": "the server's error log",
}

// The build an upload can be told, when it cannot be read from the bundle.
var coreUploadFields = map[string]*regexp.Regexp{
	"product":   regexp.MustCompile(`^(ps|pxc|ppg|psmdb|valkey)$`),
	"version":   regexp.MustCompile(`^[0-9][0-9A-Za-z._+~-]{0,40}$`),
	"major":     regexp.MustCompile(`^[0-9][0-9.]{0,8}$`),
	"os":        regexp.MustCompile(`^(oraclelinux|rhel|rocky|almalinux|centos|ubuntu|debian)$`),
	"osVersion": regexp.MustCompile(`^[0-9][0-9.]{0,8}$`),
	"arch":      regexp.MustCompile(`^(amd64|arm64)$`),
}

var coreUploadIDRe = regexp.MustCompile(`^up-[0-9]{8}T[0-9]{6}-[0-9a-f]{6}$`)

// coreUpload is one upload: what has arrived, how far the job got, and what it found.
type coreUpload struct {
	ID       string            `json:"id"`
	State    string            `json:"state"` // receiving | queued | unpacking | checking | placing | done | failed
	Step     string            `json:"step,omitempty"`
	Progress int               `json:"progress"` // 0-100 of the step
	Error    string            `json:"error,omitempty"`
	Received map[string]int64  `json:"received"`           // file → bytes on disk
	Complete map[string]bool   `json:"complete,omitempty"` // files whose last piece came
	Names    map[string]string `json:"names,omitempty"`    // file → the name it was sent with
	Fields   map[string]string `json:"fields,omitempty"`   // product, version, os … as told
	Limit    int64             `json:"limit"`
	Started  string            `json:"started"`
	Finished string            `json:"finished,omitempty"`
	By       string            `json:"by,omitempty"`

	// When done (and as far as the job got):
	Core     string           `json:"core,omitempty"`
	CoreID   string           `json:"coreId,omitempty"` // the id in GET /api/gdb/cores
	Host     string           `json:"host,omitempty"`   // the host the bundle was collected on
	At       string           `json:"at,omitempty"`     // when the core was collected, from the bundle
	Store    string           `json:"store,omitempty"`  // the directory under GDB_MOUNT_ROOT/dbcanvas
	Check    *coreUploadCheck `json:"check,omitempty"`
	Build    *coreCollected   `json:"build,omitempty"`    // what the analysis client is built as
	Detected *coreCollected   `json:"detected,omitempty"` // Build before anything was told
	Fit      *coreFit         `json:"fit,omitempty"`      // whether a client can be built for it (corefit.go); not kept
	Notes    []string         `json:"notes,omitempty"`
	Masked   int              `json:"masked"` // values masked beside the core
	Skipped  int              `json:"skipped,omitempty"`
	Bundle   bool             `json:"bundle"`
	Libs     int              `json:"libs,omitempty"` // files under the library directory
	Bytes    int64            `json:"bytes,omitempty"`
	BesideOK bool             `json:"beside"`

	cancel  context.CancelFunc
	writing map[string]bool
}

var (
	coreUploadsMu sync.Mutex
	coreUploads   = map[string]*coreUpload{} // root + "\x00" + id
	coreUploadRun = make(chan struct{}, 1)   // one upload unpacked at a time
)

func coreUploadKey(id string) string { return coreUploadRoot() + "\x00" + id }

func coreUploadDir(id string) string { return filepath.Join(coreUploadRoot(), id) }

// coreUploadGet returns an upload by id, from memory or from its record on disk.
func coreUploadGet(id string) *coreUpload {
	if !coreUploadIDRe.MatchString(id) {
		return nil
	}
	coreUploadsMu.Lock()
	defer coreUploadsMu.Unlock()
	if u, ok := coreUploads[coreUploadKey(id)]; ok {
		return u
	}
	b, err := os.ReadFile(filepath.Join(coreUploadDir(id), "upload.json"))
	if err != nil {
		return nil
	}
	u := &coreUpload{}
	if json.Unmarshal(b, u) != nil || u.ID != id {
		return nil
	}
	if u.Build != nil {
		coreNormalizeOS(u.Build)
	}
	switch u.State {
	case "queued", "unpacking", "checking", "placing":
		// the app stopped while the job ran: the pieces are still there, finishing again redoes it
		u.State, u.Error = "failed", "DBCanvas restarted while the upload was "+u.State+": finish it again"
	}
	coreUploads[coreUploadKey(id)] = u
	return u
}

// coreUploadAll lists the uploads in the staging directory, newest first.
func coreUploadAll() []*coreUpload {
	ents, _ := os.ReadDir(coreUploadRoot())
	var out []*coreUpload
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		if u := coreUploadGet(e.Name()); u != nil {
			out = append(out, u)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out
}

// view is a copy that can be marshalled while the job goes on.
func (u *coreUpload) view() coreUpload {
	coreUploadsMu.Lock()
	defer coreUploadsMu.Unlock()
	c := *u
	c.Received = map[string]int64{}
	for k, v := range u.Received {
		c.Received[k] = v
	}
	c.Complete = map[string]bool{}
	for k, v := range u.Complete {
		c.Complete[k] = v
	}
	c.cancel, c.writing = nil, nil
	return c
}

// save writes the record. Called with coreUploadsMu not held.
func (u *coreUpload) save() {
	v := u.view()
	v.Fit = nil
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return
	}
	dir := coreUploadDir(u.ID)
	tmp := filepath.Join(dir, ".upload.json.tmp")
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, filepath.Join(dir, "upload.json"))
	}
}

func (u *coreUpload) set(f func(u *coreUpload)) {
	coreUploadsMu.Lock()
	f(u)
	coreUploadsMu.Unlock()
	u.save()
}

func newCoreUpload(by string) (*coreUpload, error) {
	rb := make([]byte, 3)
	rand.Read(rb)
	now := time.Now().UTC()
	u := &coreUpload{ID: coreUploadIDPrefix + now.Format("20060102T150405") + "-" + hex.EncodeToString(rb),
		State: "receiving", Received: map[string]int64{}, Complete: map[string]bool{}, Names: map[string]string{},
		Fields: map[string]string{}, Limit: coreUploadMaxBytes(), Started: now.Format(time.RFC3339), By: by}
	if err := os.MkdirAll(filepath.Join(coreUploadDir(u.ID), "in"), 0o700); err != nil {
		return nil, fmt.Errorf("the upload directory %s cannot be written (CORE_UPLOAD_DIR): %v", coreUploadRoot(), err)
	}
	coreUploadsMu.Lock()
	coreUploads[coreUploadKey(u.ID)] = u
	coreUploadsMu.Unlock()
	u.save()
	coreUploadSweep()
	return u, nil
}

// coreUploadSweep removes unfinished uploads nobody has added to for coreUploadKeep, and the
// pieces of failed ones as old.
func coreUploadSweep() {
	for _, u := range coreUploadAll() {
		v := u.view()
		if v.State != "receiving" && v.State != "failed" {
			continue
		}
		fi, err := os.Stat(filepath.Join(coreUploadDir(v.ID), "upload.json"))
		if err == nil && time.Since(fi.ModTime()) > coreUploadKeep {
			coreUploadForget(v.ID)
		}
	}
}

func coreUploadForget(id string) {
	coreUploadsMu.Lock()
	delete(coreUploads, coreUploadKey(id))
	coreUploadsMu.Unlock()
	os.RemoveAll(coreUploadDir(id))
}

// coreUploadFileKey is where one sent file is kept: the part's name, or options--<name> for an
// option file (several can come).
func coreUploadFileKey(part, name string) (string, error) {
	if _, ok := coreUploadPartNames[part]; !ok {
		return "", fmt.Errorf("unknown part %q: send bundle, or core and binary (and libs, beside, options, errorlog)", coreQuoteName(part))
	}
	if part == "options" {
		n := sanitizeName(path.Base(strings.ReplaceAll(name, "\\", "/")))
		if n == "" || n == "." || n == ".." || strings.HasPrefix(n, ".") {
			n = "option-file"
		}
		if len(n) > 80 {
			n = n[:80]
		}
		return "options--" + n, nil
	}
	return part, nil
}

func (u *coreUpload) receivedTotal() int64 {
	var n int64
	for _, v := range u.Received {
		n += v
	}
	return n
}

// ---------------------------------------------------------------- POST /api/gdb/cores/upload

// handleCoreUpload takes an upload. Two forms:
//
//   - multipart/form-data, in one request: file parts bundle, or core and binary (libs, beside,
//     options, errorlog optional), and text fields product, version, os, osVersion, arch when the
//     bundle cannot say them. The job starts when the request ends. 202 with the upload.
//   - raw, in pieces, resumable: the body is one piece of one file, and the query says which:
//     ?part=bundle|core|binary|libs|beside|options|errorlog&name=<file name>&offset=<bytes already
//     sent of this file>[&upload=<id>][&done=1][&finish=1][&product=…&version=…]. The first piece
//     comes without upload= and the answer names the upload. A piece whose offset is less than
//     what arrived replaces the rest of the file; more than what arrived is refused (409) with
//     what did arrive, so the sender resumes from there. finish=1 starts the job. 200 with the
//     upload (202 when finish started the job).
func (a *App) handleCoreUpload(w http.ResponseWriter, r *http.Request) {
	user, ok := a.currentUser(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	limit := coreUploadMaxBytes()
	if r.ContentLength > limit {
		writeErr(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("the upload is %s, more than the limit of %s (CORE_UPLOAD_MAX_BYTES)", humanBytes(float64(r.ContentLength)), humanBytes(float64(limit))))
		return
	}
	if err := os.MkdirAll(coreUploadRoot(), 0o700); err != nil {
		writeErr(w, http.StatusInsufficientStorage, "the upload directory cannot be written (CORE_UPLOAD_DIR): "+err.Error())
		return
	}
	if free, ok := coreFreeBytes(coreUploadRoot()); ok && r.ContentLength > 0 && free < r.ContentLength*2 {
		writeErr(w, http.StatusInsufficientStorage, fmt.Sprintf("not enough free space in %s: %s free, the upload is %s and is unpacked beside itself (CORE_UPLOAD_DIR)",
			coreUploadRoot(), humanBytes(float64(free)), humanBytes(float64(r.ContentLength))))
		return
	}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
		a.coreUploadMultipart(w, r, user.Username)
		return
	}
	a.coreUploadPiece(w, r, user.Username)
}

func (a *App) coreUploadMultipart(w http.ResponseWriter, r *http.Request, by string) {
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "not a multipart upload: "+err.Error())
		return
	}
	u, err := newCoreUpload(by)
	if err != nil {
		writeErr(w, http.StatusInsufficientStorage, err.Error())
		return
	}
	fail := func(code int, msg string) {
		coreUploadForget(u.ID)
		writeErr(w, code, msg)
	}
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			fail(http.StatusBadRequest, "the upload was cut off: "+err.Error())
			return
		}
		name := p.FormName()
		if p.FileName() == "" {
			if _, ok := coreUploadFields[name]; ok {
				b, _ := io.ReadAll(io.LimitReader(p, 256))
				u.Fields[name] = strings.TrimSpace(string(b))
			}
			p.Close()
			continue
		}
		key, err := coreUploadFileKey(name, p.FileName())
		if err != nil {
			fail(http.StatusBadRequest, err.Error())
			return
		}
		if _, dup := u.Received[key]; dup {
			fail(http.StatusBadRequest, "two files sent as "+key)
			return
		}
		u.Names[key] = coreQuoteName(path.Base(strings.ReplaceAll(p.FileName(), "\\", "/")))
		if code, err := u.write(key, 0, p, u.Limit-u.receivedTotal()); err != nil {
			fail(code, err.Error())
			return
		}
		u.Complete[key] = true
		p.Close()
	}
	if code, err := a.coreUploadFinish(u); err != nil {
		fail(code, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, u.view())
}

func (a *App) coreUploadPiece(w http.ResponseWriter, r *http.Request, by string) {
	q := r.URL.Query()
	var u *coreUpload
	if id := q.Get("upload"); id != "" {
		if u = coreUploadGet(id); u == nil {
			writeErr(w, http.StatusNotFound, "no such upload (it may have been removed after 48 hours without a piece)")
			return
		}
		if v := u.view(); v.State != "receiving" && !(v.State == "failed" && q.Get("finish") == "1" && q.Get("part") == "") {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "the upload is " + v.State + ", it takes no more pieces", "upload": v})
			return
		}
	}
	if part := q.Get("part"); part != "" {
		key, err := coreUploadFileKey(part, q.Get("name"))
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		offset, err := strconv.ParseInt(firstNonEmpty(q.Get("offset"), "0"), 10, 64)
		if err != nil || offset < 0 {
			writeErr(w, http.StatusBadRequest, "offset must be the number of bytes of this file already sent")
			return
		}
		if u == nil {
			if offset != 0 {
				writeErr(w, http.StatusBadRequest, "a new upload starts at offset 0")
				return
			}
			if u, err = newCoreUpload(by); err != nil {
				writeErr(w, http.StatusInsufficientStorage, err.Error())
				return
			}
		}
		coreUploadsMu.Lock()
		have := u.Received[key]
		others := u.receivedTotal() - have
		busy := u.writing[key]
		coreUploadsMu.Unlock()
		if busy {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "a piece of " + key + " is still being received", "upload": u.view()})
			return
		}
		if offset > have {
			writeJSON(w, http.StatusConflict, map[string]any{"error": fmt.Sprintf("%s has %d bytes, the piece starts at %d: resume from %d", key, have, offset, have), "upload": u.view()})
			return
		}
		if r.ContentLength > 0 && others+offset+r.ContentLength > u.Limit {
			writeErr(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("the upload would be more than the limit of %s (CORE_UPLOAD_MAX_BYTES)", humanBytes(float64(u.Limit))))
			return
		}
		if n := q.Get("name"); n != "" {
			u.Names[key] = coreQuoteName(path.Base(strings.ReplaceAll(n, "\\", "/")))
		}
		if code, err := u.write(key, offset, r.Body, u.Limit-others-offset); err != nil {
			writeJSON(w, code, map[string]any{"error": err.Error(), "upload": u.view()})
			return
		}
		if q.Get("done") == "1" {
			u.set(func(u *coreUpload) { u.Complete[key] = true })
		}
	}
	if u == nil {
		writeErr(w, http.StatusBadRequest, "say part= (and name=, offset=) for a piece, or upload=<id>&finish=1")
		return
	}
	for k := range coreUploadFields {
		if v := q.Get(k); v != "" {
			u.set(func(u *coreUpload) { u.Fields[k] = strings.TrimSpace(v) })
		}
	}
	if q.Get("finish") == "1" {
		if code, err := a.coreUploadFinish(u); err != nil {
			writeJSON(w, code, map[string]any{"error": err.Error(), "upload": u.view()})
			return
		}
		writeJSON(w, http.StatusAccepted, u.view())
		return
	}
	writeJSON(w, http.StatusOK, u.view())
}

// write streams r into the file key from offset, at most room bytes. What arrived stays on disk
// when the connection breaks, so the sender can resume.
func (u *coreUpload) write(key string, offset int64, r io.Reader, room int64) (int, error) {
	coreUploadsMu.Lock()
	if u.writing == nil {
		u.writing = map[string]bool{}
	}
	u.writing[key] = true
	coreUploadsMu.Unlock()
	defer func() {
		coreUploadsMu.Lock()
		delete(u.writing, key)
		coreUploadsMu.Unlock()
		u.save()
	}()
	p := filepath.Join(coreUploadDir(u.ID), "in", key)
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return http.StatusInsufficientStorage, fmt.Errorf("store %s: %v", key, err)
	}
	defer f.Close()
	if err := f.Truncate(offset); err != nil {
		return http.StatusInsufficientStorage, fmt.Errorf("store %s: %v", key, err)
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return http.StatusInternalServerError, err
	}
	coreUploadsMu.Lock()
	u.Received[key] = offset
	u.Complete[key] = false
	coreUploadsMu.Unlock()
	buf := make([]byte, 1<<20)
	lr := &io.LimitedReader{R: r, N: room + 1}
	var since int64
	for {
		n, rerr := lr.Read(buf)
		if n > 0 {
			if lr.N <= 0 {
				return http.StatusRequestEntityTooLarge, fmt.Errorf("the upload is more than the limit of %s (CORE_UPLOAD_MAX_BYTES)", humanBytes(float64(u.Limit)))
			}
			if _, werr := f.Write(buf[:n]); werr != nil {
				return http.StatusInsufficientStorage, fmt.Errorf("store %s: %v (the disk of CORE_UPLOAD_DIR may be full)", key, werr)
			}
			coreUploadsMu.Lock()
			u.Received[key] += int64(n)
			coreUploadsMu.Unlock()
			if since += int64(n); since > 256<<20 {
				since = 0
				u.save()
			}
		}
		if rerr == io.EOF {
			return 0, nil
		}
		if rerr != nil {
			var mbe *http.MaxBytesError
			if errors.As(rerr, &mbe) {
				return http.StatusRequestEntityTooLarge, rerr
			}
			return http.StatusBadRequest, fmt.Errorf("the connection broke after %s of %s: send the rest from there (offset=%d)",
				humanBytes(float64(u.Received[key])), key, u.Received[key])
		}
	}
}

// coreUploadFinish checks that the upload has what it needs and starts the job.
func (a *App) coreUploadFinish(u *coreUpload) (int, error) {
	v := u.view()
	has := func(k string) bool { _, ok := v.Received[k]; return ok && v.Received[k] > 0 }
	switch {
	case has("bundle") && has("core"):
		return http.StatusBadRequest, fmt.Errorf("send a bundle, or a core and its binary, not both")
	case !has("bundle") && !has("core"):
		return http.StatusBadRequest, fmt.Errorf("nothing to unpack: send bundle (the collector's core-bundle-….tar.zst), or core and binary")
	}
	for k, val := range v.Fields {
		re, ok := coreUploadFields[k]
		if !ok || (val != "" && !re.MatchString(val)) {
			return http.StatusBadRequest, fmt.Errorf("%s %q is not one an analysis client can be built as", k, coreQuoteName(val))
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	u.set(func(u *coreUpload) {
		u.State, u.Step, u.Progress, u.Error, u.cancel = "queued", "Starting to unpack", 0, "", cancel
		u.Bundle = has("bundle")
	})
	go a.coreUploadProcess(ctx, u)
	return 0, nil
}

// ---------------------------------------------------------------- the job

type coreUploadErr struct{ msg string }

func (e coreUploadErr) Error() string { return e.msg }

func (a *App) coreUploadProcess(ctx context.Context, u *coreUpload) {
	// One upload is unpacked at a time: "waiting for another" only when another holds the slot
	// (MySQL re-test 4: it was said of the only upload there was).
	select {
	case coreUploadRun <- struct{}{}:
	default:
		u.set(func(u *coreUpload) { u.Step = "Waiting for another upload to be unpacked" })
		select {
		case coreUploadRun <- struct{}{}:
		case <-ctx.Done():
			return
		}
	}
	defer func() { <-coreUploadRun }()
	dir := coreUploadDir(u.ID)
	work, out := filepath.Join(dir, "work"), filepath.Join(dir, "out")
	defer os.RemoveAll(work)
	err := a.coreUploadRunJob(ctx, u, dir)
	if ctx.Err() != nil {
		coreUploadForget(u.ID) // deleted while it ran
		return
	}
	if err != nil {
		os.RemoveAll(out)
		u.set(func(u *coreUpload) {
			u.State, u.Error, u.Finished = "failed", err.Error(), time.Now().UTC().Format(time.RFC3339)
		})
		return
	}
	os.RemoveAll(out)
	os.RemoveAll(filepath.Join(dir, "in"))
	u.set(func(u *coreUpload) {
		u.State, u.Step, u.Progress, u.Finished = "done", "", 100, time.Now().UTC().Format(time.RFC3339)
	})
}

// coreProgressReader counts what is read, for a step's percentage.
type coreProgressReader struct {
	r     io.Reader
	n     int64
	total int64
	tick  func(pct int)
	last  int
}

func (p *coreProgressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.n += int64(n)
	if p.total > 0 {
		if pct := int(p.n * 100 / p.total); pct != p.last && pct <= 100 {
			p.last = pct
			p.tick(pct)
		}
	}
	return n, err
}

// coreCtxReader stops a read when the upload is deleted.
type coreCtxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c coreCtxReader) Read(b []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(b)
}

func (a *App) coreUploadRunJob(ctx context.Context, u *coreUpload, dir string) error {
	in, work, out := filepath.Join(dir, "in"), filepath.Join(dir, "work"), filepath.Join(dir, "out")
	os.RemoveAll(work)
	os.RemoveAll(out)
	cores, libs := filepath.Join(out, "cores"), filepath.Join(out, "libs")
	for _, d := range []string{work, cores, libs} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	v := u.view()
	budget := &coreUnpackBudget{Bytes: coreUploadMaxUnpacked(), Entries: coreUploadMaxEntries}
	step := func(state, title string) {
		u.set(func(u *coreUpload) { u.State, u.Step, u.Progress = state, title, 0 })
	}
	tick := func(pct int) {
		coreUploadsMu.Lock()
		u.Progress = pct
		coreUploadsMu.Unlock()
	}
	// unpack reads one received file through decompression into a tar extraction.
	unpack := func(key, dst string) error {
		f, err := os.Open(filepath.Join(in, key))
		if err != nil {
			return err
		}
		defer f.Close()
		fi, _ := f.Stat()
		pr := &coreProgressReader{r: coreCtxReader{ctx, f}, total: fi.Size(), tick: tick}
		dr, closeD, err := coreDecompress(pr)
		if err != nil {
			return coreUploadErr{fmt.Sprintf("%s (%s) is %v", key, v.Names[key], err)}
		}
		defer closeD()
		if err := os.MkdirAll(dst, 0o755); err != nil {
			return err
		}
		skipped, err := coreUnpackTar(dr, dst, budget)
		u.set(func(u *coreUpload) { u.Skipped += skipped })
		if err != nil {
			return coreUploadErr{fmt.Sprintf("%s (%s): %v", key, v.Names[key], err)}
		}
		return nil
	}

	var coreName, beside string
	if v.Bundle {
		step("unpacking", "Unpacking the bundle")
		b := filepath.Join(work, "bundle")
		if err := unpack("bundle", b); err != nil {
			return err
		}
		root := coreBundleRoot(b)
		corePath := ""
		ents, _ := os.ReadDir(root)
		var named []string
		for _, e := range ents {
			p := filepath.Join(root, e.Name())
			if e.Type().IsRegular() && e.Name() != "MANIFEST" {
				named = append(named, e.Name())
				if coreIsELFCore(p) {
					if corePath != "" {
						return coreUploadErr{"the bundle holds more than one core (" + filepath.Base(corePath) + ", " + e.Name() + "): upload one bundle per core"}
					}
					corePath = p
				}
			}
		}
		if corePath == "" {
			return coreUploadErr{fmt.Sprintf("the bundle holds no ELF core at its top level (files there: %s): is it a bundle made by dbcanvas-core-collect.sh?", strings.Join(coreUploadFirst(named, 8), ", "))}
		}
		coreName = coreUploadCoreName(filepath.Base(corePath))
		if err := os.Rename(corePath, filepath.Join(cores, coreName)); err != nil {
			return err
		}
		beside = filepath.Join(cores, coreName+".beside")
		for _, cand := range []string{filepath.Join(root, "beside"), filepath.Join(root, filepath.Base(corePath)+".beside")} {
			if fi, err := os.Lstat(cand); err == nil && fi.IsDir() {
				if err := os.Rename(cand, beside); err != nil {
					return err
				}
				break
			}
		}
		os.MkdirAll(beside, 0o755)
		if fi, err := os.Lstat(filepath.Join(root, "MANIFEST")); err == nil && fi.Mode().IsRegular() {
			os.Rename(filepath.Join(root, "MANIFEST"), filepath.Join(beside, "bundle-manifest.txt"))
		}
		for _, cand := range []string{"sysroot", "libs"} {
			if fi, err := os.Lstat(filepath.Join(root, cand)); err == nil && fi.IsDir() {
				os.Remove(libs)
				if err := os.Rename(filepath.Join(root, cand), libs); err != nil {
					return err
				}
				break
			}
		}
	} else {
		step("unpacking", "Storing the core")
		coreName = coreUploadCoreName(v.Names["core"])
		if err := coreUnpackFile(ctx, filepath.Join(in, "core"), filepath.Join(cores, coreName), budget, tick); err != nil {
			return err
		}
		if !coreIsELFCore(filepath.Join(cores, coreName)) {
			return coreUploadErr{fmt.Sprintf("%s is not an ELF core file", v.Names["core"])}
		}
		beside = filepath.Join(cores, coreName+".beside")
		if _, ok := v.Received["beside"]; ok {
			step("unpacking", "Unpacking the files beside the core")
			if err := unpack("beside", beside); err != nil {
				return err
			}
			// a tarball of the directory itself rather than of its content
			if r := coreBundleRoot(beside); r != beside {
				tmp := beside + ".tmp"
				os.Rename(r, tmp)
				os.RemoveAll(beside)
				os.Rename(tmp, beside)
			}
		}
		os.MkdirAll(beside, 0o755)
		for k := range v.Received {
			switch {
			case strings.HasPrefix(k, "options--"):
				os.MkdirAll(filepath.Join(beside, "options"), 0o755)
				if err := coreCopyIn(filepath.Join(in, k), filepath.Join(beside, "options", strings.TrimPrefix(k, "options--")), budget); err != nil {
					return err
				}
			case k == "errorlog":
				if err := coreCopyIn(filepath.Join(in, k), filepath.Join(beside, "error.log"), budget); err != nil {
					return err
				}
			}
		}
		if _, ok := v.Received["libs"]; ok {
			step("unpacking", "Unpacking the libraries")
			lw := filepath.Join(work, "libs")
			if err := unpack("libs", lw); err != nil {
				return err
			}
			src := lw
			if fi, err := os.Lstat(filepath.Join(lw, "sysroot")); err == nil && fi.IsDir() {
				src = filepath.Join(lw, "sysroot")
			}
			os.Remove(libs)
			if err := os.Rename(src, libs); err != nil {
				return err
			}
		}
		if _, ok := v.Received["binary"]; ok {
			// The binary goes where the core says the executable was, so the sysroot lookup finds it.
			exe := ""
			if f, err := os.Open(filepath.Join(cores, coreName)); err == nil {
				fi, _ := f.Stat()
				if facts, err := parseCoreFacts(f, fi.Size()); err == nil && strings.HasPrefix(facts.Exe, "/") {
					exe = facts.Exe
				}
				f.Close()
			}
			rel := sanitizeName(firstNonEmpty(v.Names["binary"], "server-binary"))
			if exe != "" {
				if r, err := coreArchivePath(strings.TrimPrefix(exe, "/")); err == nil && r != "" {
					rel = r
				}
			}
			dst := filepath.Join(libs, filepath.FromSlash(rel))
			if err := coreMkdirIn(libs, filepath.Dir(dst)); err != nil {
				return err
			}
			if err := coreCopyIn(filepath.Join(in, "binary"), dst, budget); err != nil {
				return err
			}
			os.Chmod(dst, 0o755)
		}
	}
	if err := gdbSafeCoreName(coreName); err != nil {
		return coreUploadErr{err.Error()}
	}

	step("checking", "Checking the core against the binary and the libraries")
	chk, facts, err := checkUploadedCore(filepath.Join(cores, coreName), libs)
	if err != nil {
		return coreUploadErr{err.Error()}
	}
	masked, err := coreMaskBeside(beside)
	if err != nil {
		return coreUploadErr{"mask the files beside the core: " + err.Error()}
	}
	build, notes := detectUploadBuild(beside, libs, chk, facts)
	host := readKV(filepath.Join(beside, "host.txt"))
	hostName := sanitizeName(firstNonEmpty(host["host"], "server"))
	if len(hostName) > 40 {
		hostName = hostName[:40]
	}
	store := "upload-" + hostName + "-" + strings.TrimPrefix(u.ID, coreUploadIDPrefix)
	root := gdbMountRoot()
	build.CoreDir = path.Join(root, coreCollectSub, store, "cores")
	build.LibDir = path.Join(root, coreCollectSub, store, "libs")
	build.Core = coreName
	build.CoreBytes = chk.Bytes
	nlibs := 0
	filepath.WalkDir(libs, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			nlibs++
		}
		return nil
	})
	build.Libs = chk.Libraries
	detected := build
	notes = append(notes, coreTellBuild(&build, v.Fields)...)
	at := ""
	if t, err := time.Parse("20060102T150405Z", host["collected"]); err == nil {
		at = t.UTC().Format(time.RFC3339)
	}
	u.set(func(u *coreUpload) {
		u.Core, u.Check, u.Build, u.Notes, u.Masked, u.Host, u.At, u.Store, u.Libs, u.Bytes = coreName, chk, &build, notes, masked, host["host"], at, store, nlibs, chk.Bytes
		u.Detected = &detected
		u.BesideOK = coreDirHasFiles(beside)
		u.CoreID = "upload~" + u.ID + "~" + coreName
	})

	step("placing", "Copying to "+path.Join(root, coreCollectSub, store))
	var total int64
	filepath.WalkDir(out, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				total += fi.Size()
			}
		}
		return nil
	})
	var moved int64
	if err := coreUploadPlace(ctx, a, out, store, func(n int64) {
		moved += n
		if total > 0 {
			tick(int(moved * 100 / total))
		}
	}); err != nil {
		return fmt.Errorf("copy to %s: %w", path.Join(root, coreCollectSub, store), err)
	}
	return nil
}

func coreUploadFirst(s []string, n int) []string {
	if len(s) > n {
		return append(s[:n:n], "…")
	}
	if len(s) == 0 {
		return []string{"none"}
	}
	return s
}

func coreDirHasFiles(d string) bool {
	ents, err := os.ReadDir(d)
	return err == nil && len(ents) > 0
}

// coreEngineOfProduct is the engine of an analysis-client product.
func coreEngineOfProduct(p string) string {
	switch p {
	case "ps", "pxc":
		return "mysql"
	case "ppg":
		return "postgres"
	case "psmdb":
		return "mongodb"
	case "valkey":
		return "valkey"
	}
	return ""
}

// coreBundleRoot is the directory a bundle's files are in: the directory itself, or the one
// directory it holds when everything was packed under a top directory.
func coreBundleRoot(d string) string {
	for i := 0; i < 3; i++ {
		ents, err := os.ReadDir(d)
		if err != nil || len(ents) != 1 || !ents[0].IsDir() {
			return d
		}
		switch ents[0].Name() {
		case "beside", "sysroot", "libs", "options", "proc":
			return d
		}
		d = filepath.Join(d, ents[0].Name())
	}
	return d
}

// coreUploadCoreName is the name the core gets in the core directory: the name it came with,
// less a compression suffix, as a safe file name; "core" when it had none.
func coreUploadCoreName(n string) string {
	n = path.Base(strings.ReplaceAll(n, "\\", "/"))
	for _, s := range []string{".zst", ".gz", ".lz4", ".xz"} {
		n = strings.TrimSuffix(n, s)
	}
	n = sanitizeName(n)
	n = strings.TrimLeft(n, ".-")
	if strings.HasSuffix(n, ".beside") || strings.HasSuffix(n, ".readers") {
		n += "-core"
	}
	if len(n) > 120 {
		n = n[:120]
	}
	if n == "" {
		return "core"
	}
	return n
}

// coreUnpackFile stores an uploaded core, decompressed when it is zstd or gzip.
func coreUnpackFile(ctx context.Context, src, dst string, b *coreUnpackBudget, tick func(int)) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, _ := f.Stat()
	pr := &coreProgressReader{r: coreCtxReader{ctx, f}, total: fi.Size(), tick: tick}
	dr, closeD, err := coreDecompress(pr)
	if err != nil {
		return coreUploadErr{"the core is " + err.Error()}
	}
	defer closeD()
	o, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	n, err := coreCopySparse(o, io.LimitReader(dr, b.Bytes+1))
	if cerr := o.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return coreUploadErr{"store the core: " + err.Error()}
	}
	return b.take(n)
}

// coreCopyIn copies a received file into the layout.
func coreCopyIn(src, dst string, b *coreUnpackBudget) error {
	fi, err := os.Stat(src)
	if err != nil {
		return err
	}
	if err := b.take(fi.Size()); err != nil {
		return coreUploadErr{err.Error()}
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return coreWriteFile(dst, in, 0o644, fi.Size())
}

// coreUploadPlace copies the laid-out directory to GDB_MOUNT_ROOT/dbcanvas/<name> through a
// helper container that has the root mounted, as a tar stream through the archive API. It lands
// under a temporary name and is renamed when complete. A var so tests place into a directory.
var coreUploadPlace = func(ctx context.Context, a *App, src, name string, moved func(int64)) error {
	if a.docker == nil {
		return fmt.Errorf("Docker is not available")
	}
	root := gdbMountRoot()
	cid, err := a.docker.ContainerCreate(ctx, ContainerSpec{
		Name:      helperName("coreupload", time.Now().UnixNano()),
		Image:     intranetImage(""),
		Cmd:       []string{"sleep", strconv.Itoa(int(corePrepTimeout.Seconds()))},
		NoRestart: true,
		Binds:     []string{root + ":" + gdbProbeMount},
	})
	if err != nil {
		return fmt.Errorf("create the helper that writes under %s: %w", root, err)
	}
	defer a.docker.ContainerRemove(context.WithoutCancel(ctx), cid)
	if err := a.docker.ContainerStart(ctx, cid); err != nil {
		return fmt.Errorf("start the helper: %w", err)
	}
	store := path.Join(gdbProbeMount, coreCollectSub)
	env := []string{"STORE=" + store, "NAME=" + name}
	if _, err := engScript(ctx, a.docker, cid, `rm -rf "$STORE/.$NAME.incoming" && mkdir -p "$STORE/.$NAME.incoming"`, env); err != nil {
		return err
	}
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(coreTarDir(ctx, src, pw, moved)) }()
	if err := a.docker.PutArchiveStream(ctx, cid, path.Join(store, "."+name+".incoming"), pr); err != nil {
		pr.CloseWithError(err)
		engScript(context.WithoutCancel(ctx), a.docker, cid, `rm -rf "$STORE/.$NAME.incoming"`, env)
		return err
	}
	_, err = engScript(ctx, a.docker, cid, `set -e
[ ! -e "$STORE/$NAME" ] || { echo "$NAME is already there"; exit 1; }
chmod -R a+rX "$STORE/.$NAME.incoming"
mv "$STORE/.$NAME.incoming" "$STORE/$NAME"`, env)
	return err
}

// coreTarDir writes a directory as a tar stream: directories, regular files and (relative)
// links, with plain modes.
func coreTarDir(ctx context.Context, src string, w io.Writer, moved func(int64)) error {
	tw := tar.NewWriter(w)
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, _ := filepath.Rel(src, p)
		if rel == "." {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		h := &tar.Header{Name: filepath.ToSlash(rel), ModTime: fi.ModTime(), Format: tar.FormatPAX}
		switch {
		case d.IsDir():
			h.Typeflag, h.Mode, h.Name = tar.TypeDir, 0o755, h.Name+"/"
		case d.Type()&fs.ModeSymlink != 0:
			t, err := os.Readlink(p)
			if err != nil {
				return err
			}
			h.Typeflag, h.Linkname, h.Mode = tar.TypeSymlink, filepath.ToSlash(t), 0o777
		case d.Type().IsRegular():
			h.Typeflag, h.Size, h.Mode = tar.TypeReg, fi.Size(), 0o644
			if fi.Mode()&0o111 != 0 {
				h.Mode = 0o755
			}
		default:
			return nil
		}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		buf := make([]byte, 1<<20)
		for {
			n, rerr := f.Read(buf)
			if n > 0 {
				if _, werr := tw.Write(buf[:n]); werr != nil {
					return werr
				}
				moved(int64(n))
			}
			if rerr == io.EOF {
				return nil
			}
			if rerr != nil {
				return rerr
			}
		}
	})
	if err != nil {
		return err
	}
	return tw.Close()
}

// ---------------------------------------------------------------- status, list, delete

// GET /api/gdb/uploads → { uploads: [...], limit, unpackedLimit }
func (a *App) handleCoreUploads(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	list := []coreUpload{}
	for _, u := range coreUploadAll() {
		list = append(list, a.coreUploadView(r.Context(), u))
	}
	writeJSON(w, http.StatusOK, map[string]any{"uploads": list, "systems": coreSystems(loadImagesCatalog()), "limit": coreUploadMaxBytes(), "unpackedLimit": coreUploadMaxUnpacked(), "parts": coreUploadPartNames})
}

// GET /api/gdb/uploads/{id}
func (a *App) handleCoreUploadStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	u := coreUploadGet(r.PathValue("id"))
	if u == nil {
		writeErr(w, http.StatusNotFound, "no such upload")
		return
	}
	writeJSON(w, http.StatusOK, a.coreUploadView(r.Context(), u))
}

// coreUploadView is an upload as the page gets it: with whether an analysis client fits its build.
func (a *App) coreUploadView(ctx context.Context, u *coreUpload) coreUpload {
	v := u.view()
	if v.Build != nil && v.State == "done" {
		f := a.coreFitNow(ctx, *v.Build)
		v.Fit = &f
	}
	return v
}

// PATCH /api/gdb/uploads/{id}: the build of an uploaded core is corrected: {product, version,
// major, os, osVersion}, each as it can be told with the upload; one left out or empty is what
// was detected. The core goes back to the state it had before Analyse: what the readers found
// with the other build is dropped, and an analysis client that could not be built for it too.
// Refused while the core is being prepared or read.
func (a *App) handleCoreUploadBuild(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	u := coreUploadGet(r.PathValue("id"))
	if u == nil {
		writeErr(w, http.StatusNotFound, "no such upload")
		return
	}
	var told map[string]string
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&told); err != nil {
		writeErr(w, http.StatusBadRequest, "send the build as a JSON object of strings: product, version, major, os, osVersion")
		return
	}
	for k, val := range told {
		val = strings.TrimSpace(val)
		told[k] = val
		if re, ok := coreUploadFields[k]; !ok || k == "arch" || (val != "" && !re.MatchString(val)) {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("%s %q is not one an analysis client can be built as", coreQuoteName(k), coreQuoteName(val)))
			return
		}
	}
	v := u.view()
	if v.State != "done" || v.Build == nil {
		writeErr(w, http.StatusConflict, "the upload is "+v.State+": its build can be corrected when it is done")
		return
	}
	ids := []string{v.CoreID}
	for _, c := range coreHelpers.collected() {
		if c.CoreDir != v.Build.CoreDir {
			continue
		}
		if a.coreHelperCoreBusy(c) {
			writeErr(w, http.StatusConflict, "the core is being prepared or read: wait until that ends (or cancel its readers), then correct the build")
			return
		}
		ids = append(ids, c.ID)
	}
	base := v.Detected
	if base == nil {
		base = v.Build // uploaded before what was detected was kept
	}
	build := *base
	notes := coreTellBuild(&build, told)
	a.coreHelpersDropDir(path.Dir(v.Build.CoreDir))
	coreForgetResults(ids)
	u.set(func(u *coreUpload) {
		if u.Detected == nil {
			u.Detected = u.Build
		}
		u.Build, u.Fields = &build, told
		kept := u.Notes[:0:0]
		for _, n := range u.Notes {
			if n != coreToldNote {
				kept = append(kept, n)
			}
		}
		u.Notes = append(kept, notes...)
	})
	writeJSON(w, http.StatusOK, a.coreUploadView(r.Context(), u))
}

const coreToldNote = "the build was told by hand"

// coreTellBuild puts what was told over what was detected. An OS told without its version keeps
// the detected version when that is of the same family, and has none otherwise.
func coreTellBuild(build *coreCollected, told map[string]string) []string {
	any := false
	for k, val := range told {
		if val == "" {
			continue
		}
		any = true
		switch k {
		case "product":
			build.Product = val
			build.Engine = coreEngineOfProduct(val)
		case "version":
			build.Version = val
		case "major":
			build.Major = val
		case "arch":
			build.Arch = val
		}
	}
	if id, ver := told["os"], told["osVersion"]; id != "" || ver != "" {
		was, wasVer, _ := strings.Cut(build.ServerOS, " ")
		if was == "" {
			was, wasVer = build.OS, build.OSVersion
		}
		if id == "" {
			id = was
		}
		if ver == "" {
			if a, _ := coreOSOf(id, ""); a != "" && a == build.OS {
				ver = wasVer
			}
		}
		build.ServerOS = strings.TrimSpace(id + " " + ver)
		build.OS, build.OSVersion = coreOSOf(id, ver)
	}
	if told["major"] == "" && (told["version"] != "" || told["product"] != "") && build.Version != "" {
		build.Major = coreMajorOf(build.Product, build.Version)
	}
	if build.Binary == "" && build.Product != "" {
		build.Binary = gdbBinaryNameOf(build.Product)
	}
	if !any {
		return nil
	}
	return []string{coreToldNote}
}

// DELETE /api/gdb/uploads/{id}: an unfinished upload is cancelled and its pieces removed; a
// finished one is removed from GDB_MOUNT_ROOT with what the readers wrote about it, unless an
// analysis client mounts it.
func (a *App) handleCoreUploadDelete(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return
	}
	u := coreUploadGet(r.PathValue("id"))
	if u == nil {
		writeErr(w, http.StatusNotFound, "no such upload")
		return
	}
	v := u.view()
	switch v.State {
	case "queued", "unpacking", "checking":
		if u.cancel != nil {
			u.cancel()
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"cancelled": v.ID})
		return
	case "placing":
		writeErr(w, http.StatusConflict, "the core is being copied to "+gdbMountRoot()+": remove it when that is done")
		return
	case "done":
		clients := a.coreUploadClients(v)
		for _, c := range clients {
			if c.deployed {
				writeErr(w, http.StatusConflict, "this core is mounted by "+c.label+": remove or destroy that analysis client first")
				return
			}
		}
		var ids []string
		if v.Store != "" && coreDirName.MatchString(v.Store) {
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
			err := coreUploadRemoveStore(ctx, a, v.Store)
			cancel()
			if err != nil {
				writeErr(w, http.StatusBadGateway, "remove "+v.Store+": "+err.Error())
				return
			}
			// its records on the hidden analysis clients (corehelper.go)
			for _, c := range coreHelpers.collected() {
				if c.Core == v.Core && strings.HasPrefix(c.CoreDir, path.Join(gdbMountRoot(), coreCollectSub, v.Store)+"/") {
					ids = append(ids, c.ID)
				}
			}
			a.coreHelpersDropDir(path.Join(gdbMountRoot(), coreCollectSub, v.Store))
		}
		ids = append(ids, v.CoreID)
		for _, c := range clients {
			ids = append(ids, coreID{StackID: c.stackID, NodeID: c.nodeID, Core: v.Core}.String())
		}
		coreForgetResults(ids)
	}
	coreUploadForget(v.ID)
	writeJSON(w, http.StatusOK, map[string]any{"removed": v.ID, "store": v.Store})
}

// coreUploadRemoveStore removes an upload's directory under GDB_MOUNT_ROOT/dbcanvas. A var so
// tests remove from a directory.
var coreUploadRemoveStore = func(ctx context.Context, a *App, name string) error {
	_, err := a.coreStore(ctx, `[ -d "$STORE/$NAME" ] || exit 0
rm -rf -- "$STORE/$NAME"`, []string{"NAME=" + name})
	return err
}

// coreForgetResults drops what the readers kept about these cores: their state in memory and
// the host's cache (corereaders_run.go). The copy on an analysis client went with its directory
// or goes with the client.
func coreForgetResults(ids []string) {
	for _, id := range ids {
		if id == "" {
			continue
		}
		coreRunStates.Range(func(k, _ any) bool {
			if strings.HasPrefix(k.(string), id+"@") {
				coreRunStates.Delete(k)
			}
			return true
		})
		if f := coreSecretsForget; f != nil {
			_ = f(id) // the values kept for Reveal (corereaders_secrets.go)
		}
		pre := coreUnsafePath.ReplaceAllString(id, "_") + "@"
		ents, _ := os.ReadDir(coreReaderCacheDir())
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), pre) {
				os.RemoveAll(filepath.Join(coreReaderCacheDir(), e.Name()))
			}
		}
	}
}

// coreUploadForgetStore forgets the upload whose directory was removed by the collected-cores
// list's Remove.
func coreUploadForgetStore(name string) {
	for _, u := range coreUploadAll() {
		if v := u.view(); v.Store == name {
			coreForgetResults([]string{v.CoreID})
			coreUploadForget(v.ID)
		}
	}
}

type coreUploadClient struct {
	stackID  int64
	nodeID   string
	label    string
	deployed bool
}

// coreUploadClients are the analysis clients in the designs that mount this upload's directory.
func (a *App) coreUploadClients(v coreUpload) []coreUploadClient {
	if v.Build == nil || v.Build.CoreDir == "" || a.store == nil {
		return nil
	}
	var out []coreUploadClient
	stacks, _ := a.store.ListStacks()
	for _, s := range stacks {
		st, err := a.store.GetStack(s.ID)
		if err != nil {
			continue
		}
		var doc designDoc
		if json.Unmarshal(st.Design, &doc) != nil {
			continue
		}
		for _, n := range doc.Nodes {
			if n.Type != "linuxclient" || !n.GDBEnabled || path.Clean(n.GDBCoreDir) != v.Build.CoreDir {
				continue
			}
			c := coreUploadClient{stackID: st.ID, nodeID: n.ID, label: st.Name + " · " + n.Label}
			if dep, err := a.store.GetDeployment(st.ID, n.ID); err == nil && dep.ContainerID != "" {
				c.deployed = true
			}
			out = append(out, c)
		}
	}
	return out
}

// ---------------------------------------------------------------- the cores list and Analyse

// coreUploadRef is what an entry of the cores list says about the upload it came from.
type coreUploadRef struct {
	ID         string            `json:"id"`
	Host       string            `json:"host,omitempty"`
	UploadedAt string            `json:"uploadedAt,omitempty"`
	By         string            `json:"by,omitempty"`
	Store      string            `json:"store,omitempty"`
	Check      *coreUploadCheck  `json:"check,omitempty"`
	Build      *coreCollected    `json:"build,omitempty"`
	Fit        *coreFit          `json:"fit,omitempty"`    // whether an analysis client can be built for it
	Fields     map[string]string `json:"fields,omitempty"` // what was told of the build
	Notes      []string          `json:"notes,omitempty"`
	Masked     int               `json:"masked"`
}

// coreUploadEntries marks the cores of the list that came from an upload (how "uploaded"), and
// adds the uploaded cores no analysis client mounts yet, state "new": Analyse builds the client.
func coreUploadEntries(out []coreListEntry, tgts []gdbTarget, reg *coreRegistry) []coreListEntry {
	ups := coreUploadAll()
	if len(ups) == 0 {
		return out
	}
	dirOf := map[string]string{}
	for _, t := range tgts {
		dirOf[fmt.Sprintf("%d/%s", t.StackID, t.NodeID)] = path.Clean(t.CoreDir)
	}
	for _, u := range ups {
		v := u.view()
		if v.State != "done" || v.Build == nil {
			continue
		}
		ref := &coreUploadRef{ID: v.ID, Host: v.Host, UploadedAt: v.Finished, By: v.By, Store: v.Store,
			Check: v.Check, Build: v.Build, Fields: v.Fields, Notes: v.Notes, Masked: v.Masked}
		mounted := false
		for i := range out {
			e := &out[i]
			if firstNonEmpty(e.File, e.Name) == v.Core && (dirOf[fmt.Sprintf("%d/%s", e.StackID, e.NodeID)] == v.Build.CoreDir || (e.dir != "" && e.dir == path.Clean(v.Build.CoreDir))) {
				e.How, e.Upload, mounted = "uploaded", ref, true
			}
		}
		if mounted {
			continue
		}
		e := coreListEntry{ID: v.CoreID, Name: v.Core, Engine: v.Build.Engine, Product: v.Build.Product,
			Version: v.Build.Version, Size: v.Bytes, Node: "upload from " + firstNonEmpty(v.Host, "elsewhere"),
			How: "uploaded", At: firstNonEmpty(v.At, v.Finished), Binary: v.Build.Binary, State: "new",
			Missing: []string{}, Upload: ref}
		if e.Engine == "" {
			e.Engine = "any"
		}
		if v.Check != nil {
			e.Signal, e.Build, e.Missing = v.Check.Signal, v.Check.BinaryBuild, v.Check.Missing
			e.BuildIDMatch = v.Check.BuildIDMatch != nil && *v.Check.BuildIDMatch
			e.Warnings = v.Check.Warnings
			if e.Missing == nil {
				e.Missing = []string{}
			}
		}
		e.Warnings = append(e.Warnings, v.Notes...)
		if reg != nil {
			for _, rd := range reg.Readers {
				if !rd.Hidden && rd.applies(v.Build.Product) {
					e.Readers.Total++
				}
			}
		}
		out = append(out, e)
	}
	return out
}

// coreUploadAnalyseHook builds an analysis client for an uploaded core that no client mounts
// (the automatic client). Until it is set, Analyse says which client the core needs.
var coreUploadAnalyseHook func(a *App, w http.ResponseWriter, r *http.Request, build coreCollected) bool

// coreUploadAnalyse handles Analyse on an uploaded core's id (upload~<upload>~<core>): when an
// analysis client mounts it, the request continues as that client's core; otherwise the
// automatic client builds one, or the answer says what to deploy. It reports whether it answered.
func (a *App) coreUploadAnalyse(w http.ResponseWriter, r *http.Request) bool {
	id := r.PathValue("core")
	if !strings.HasPrefix(id, "upload~") {
		return false
	}
	parts := strings.SplitN(id, "~", 3)
	if _, ok := a.currentUser(r); !ok {
		writeErr(w, http.StatusUnauthorized, "authentication required")
		return true
	}
	var u *coreUpload
	if len(parts) == 3 {
		u = coreUploadGet(parts[1])
	}
	if u == nil {
		writeErr(w, http.StatusNotFound, "no such uploaded core")
		return true
	}
	v := u.view()
	if v.State != "done" || v.Build == nil || v.Core != parts[2] {
		writeErr(w, http.StatusConflict, "the upload is "+v.State)
		return true
	}
	for _, c := range a.coreUploadClients(v) {
		st, err := a.store.GetStack(c.stackID)
		if err != nil {
			continue
		}
		for _, n := range buildDoc(st).Nodes {
			if n.ID == c.nodeID {
				if _, err := a.gdbResolveTarget(st, n); err == nil {
					r.SetPathValue("core", coreID{StackID: c.stackID, NodeID: c.nodeID, Core: v.Core}.String())
					return false
				}
			}
		}
	}
	if f := a.coreFitNow(r.Context(), *v.Build); !f.OK {
		writeJSON(w, http.StatusConflict, map[string]any{"error": f.Text, "fit": f})
		return true
	}
	if coreUploadAnalyseHook != nil {
		return coreUploadAnalyseHook(a, w, r, *v.Build)
	}
	b := v.Build
	writeJSON(w, http.StatusConflict, map[string]any{
		"error": fmt.Sprintf("%s needs an analysis client built for %s %s on %s (%s), mounting %s and %s: add one to a stack, deploy it, then Analyse",
			v.Core, firstNonEmpty(gdbProductLabel(b.Product), "the server"), firstNonEmpty(b.Version, b.Major, "(version unknown)"),
			coreOSName(b.OS, b.OSVersion), firstNonEmpty(b.Arch, "?"), b.CoreDir, b.LibDir),
		"needsClient": true, "where": b})
	return true
}
