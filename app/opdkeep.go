package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// opdkeep.go: what the Operator Debugger keeps on disk, masked.
//
// Every traced pass goes into opdebug/<source>/passes-<ms>.jsonl.gz: one gzip member a pass, so a
// file is read whole with zcat and one pass by its offset. Beside it an .idx names each member; one
// that is missing or short is made again from the file. The oldest files go once the passes of a
// source take more than opdKeepBytes or are older than opdKeepFor.
//
// What somebody kept is a file of its own under kept/, and stays until it is deleted, after the
// stack is gone too. Stops and snapshots nobody kept live in memory, for the session's report.

var (
	opdKeepBytes   int64 = 200 << 20 // the passes of one source. Variables for the tests.
	opdKeepSegment int64 = 8 << 20
)

const (
	opdKeepFor       = 14 * 24 * time.Hour
	opdKeepSegFor    = 24 * time.Hour // a file covers at most this, so that age can take it
	opdKeepLights    = 1000           // passes listed without reading them again
	opdHoldStops     = 200
	opdHoldSnapshots = 50
	opdKeepMaxRecord = 64 << 20

	opdThingPass     = "pass"
	opdThingStop     = "stop"
	opdThingSnapshot = "snapshot"
)

func opdKeepRoot() string {
	return filepath.Join(filepath.Dir(envOr("DB_PATH", "dbcanvas.db")), "opdebug")
}

var opdKeepPlain = regexp.MustCompile(`^[a-z]+:[A-Za-z0-9_-]+(/[A-Za-z0-9_-]+)?$`)

// opdKeepDir is a source's folder. A source that is not made of plain characters goes by its sum.
func opdKeepDir(src string) string {
	name := strings.NewReplacer(":", "-", "/", "-").Replace(src)
	if !opdKeepPlain.MatchString(src) {
		sum := sha256.Sum256([]byte(src))
		name = "src-" + hex.EncodeToString(sum[:8])
	}
	return filepath.Join(opdKeepRoot(), name)
}

// opdKeptThing is one kept pass, stop or snapshot as its file holds it.
type opdKeptThing struct {
	Type      string       `json:"type"`
	ID        string       `json:"id"`
	At        int64        `json:"at"`
	KeptAt    int64        `json:"keptAt"`
	By        string       `json:"by,omitempty"`
	Title     string       `json:"title"`
	SizeBytes int64        `json:"sizeBytes"`
	Pass      *opdPass     `json:"pass,omitempty"` // light in a list
	Stop      *opdStop     `json:"stop,omitempty"`
	Snapshot  *opdSnapshot `json:"snapshot,omitempty"`
}

// opdKeepMeta says whose folder it is, for when the cluster is gone.
type opdKeepMeta struct {
	Src         string `json:"src"`
	Label       string `json:"label"`
	Operator    string `json:"operator,omitempty"`
	OperatorVer string `json:"operatorVer,omitempty"`
	Namespace   string `json:"namespace,omitempty"`
}

type opdKeepSeg struct {
	name  string // passes-<ms>.jsonl.gz
	first int64  // ms the file was begun
	last  int64  // the newest pass in it
	size  int64
}

type opdKeepAt struct {
	seg   string
	off   int64
	n     int64
	start int64
}

type opdKeepStore struct {
	mu     sync.Mutex
	dir    string
	meta   opdKeepMeta
	segs   []opdKeepSeg // oldest first
	at     map[string]opdKeepAt
	lights []*opdPass // newest last, nil until asked for
	kept   map[string]*opdKeptThing
	stops  []*opdStop
	snaps  []*opdSnapshot
}

var (
	opdKeepOpen   = map[string]*opdKeepStore{} // by folder
	opdKeepOpenMu sync.Mutex
)

// opdKeepOf is a source's store. Opening one that has nothing on disk makes nothing on disk.
func opdKeepOf(src string) (*opdKeepStore, error) {
	if src == "" {
		return nil, errors.New("no source")
	}
	dir := opdKeepDir(src)
	opdKeepOpenMu.Lock()
	defer opdKeepOpenMu.Unlock()
	if s := opdKeepOpen[dir]; s != nil {
		return s, nil
	}
	s := &opdKeepStore{dir: dir, meta: opdKeepMeta{Src: src}, at: map[string]opdKeepAt{}, kept: map[string]*opdKeptThing{}}
	if b, err := os.ReadFile(filepath.Join(dir, "source.json")); err == nil {
		json.Unmarshal(b, &s.meta)
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	opdKeepOpen[dir] = s
	return s, nil
}

// opdForgetStack drops what was recorded of a stack's operators. What was kept stays.
func (a *App) opdForgetStack(stackID int64) {
	dirs, _ := filepath.Glob(filepath.Join(opdKeepRoot(), fmt.Sprintf("live-%d-*", stackID)))
	opdKeepOpenMu.Lock()
	defer opdKeepOpenMu.Unlock()
	for _, dir := range dirs {
		if s := opdKeepOpen[dir]; s != nil {
			s.mu.Lock()
			s.segs, s.at, s.lights, s.stops, s.snaps = nil, map[string]opdKeepAt{}, nil, nil, nil
			s.mu.Unlock()
		}
		files, _ := filepath.Glob(filepath.Join(dir, "passes-*"))
		for _, f := range files {
			os.Remove(f)
		}
		if kept, _ := filepath.Glob(filepath.Join(dir, "kept", "*")); len(kept) == 0 {
			os.RemoveAll(dir)
			delete(opdKeepOpen, dir)
		}
	}
}

// ---------------------------------------------------------------- reading what is there

func (s *opdKeepStore) load() error {
	files, _ := filepath.Glob(filepath.Join(s.dir, "passes-*.jsonl.gz"))
	sort.Strings(files)
	for _, f := range files {
		name := filepath.Base(f)
		first, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(name, "passes-"), ".jsonl.gz"), 10, 64)
		if err != nil {
			continue
		}
		seg, err := s.loadSeg(name, first)
		if err != nil {
			return err
		}
		s.segs = append(s.segs, seg)
	}
	kept, _ := filepath.Glob(filepath.Join(s.dir, "kept", "*.json.gz"))
	for _, f := range kept {
		t, err := opdReadKept(f)
		if err != nil {
			continue // one bad file must not hide the others
		}
		s.kept[t.ID] = t.light()
	}
	return nil
}

// loadSeg reads a file's index, and what the index does not hold yet from the file itself. A pass
// that was cut short (DBCanvas was killed while writing it) is cut off.
func (s *opdKeepStore) loadSeg(name string, first int64) (opdKeepSeg, error) {
	seg := opdKeepSeg{name: name, first: first, last: first}
	path := filepath.Join(s.dir, name)
	st, err := os.Stat(path)
	if err != nil {
		return seg, err
	}
	good := int64(0)
	if b, err := os.ReadFile(path + ".idx"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			f := strings.SplitN(l, "\t", 4)
			if len(f) != 4 {
				break
			}
			off, e1 := strconv.ParseInt(f[0], 10, 64)
			n, e2 := strconv.ParseInt(f[1], 10, 64)
			start, e3 := strconv.ParseInt(f[2], 10, 64)
			if e1 != nil || e2 != nil || e3 != nil || off != good || n <= 0 || off+n > st.Size() {
				break
			}
			if f[3] != "" {
				s.at[f[3]] = opdKeepAt{name, off, n, start}
			}
			seg.last, good = max64(seg.last, start), off+n
		}
	}
	if good < st.Size() {
		f, err := os.Open(path)
		if err != nil {
			return seg, err
		}
		defer f.Close()
		var idx strings.Builder
		if good == 0 {
			os.Remove(path + ".idx")
		}
		for good < st.Size() {
			p, n, err := opdReadMember(io.NewSectionReader(f, good, st.Size()-good))
			if err != nil {
				os.Truncate(path, good)
				break
			}
			s.at[p.ID] = opdKeepAt{name, good, n, p.Start}
			fmt.Fprintf(&idx, "%d\t%d\t%d\t%s\n", good, n, p.Start, p.ID)
			seg.last, good = max64(seg.last, p.Start), good+n
		}
		if err := opdRewriteIdx(path+".idx", s.at, name); err != nil {
			return seg, err
		}
	}
	seg.size = good
	return seg, nil
}

// opdRewriteIdx writes a file's index anew. A pass written twice is only in it by its last place,
// so the gaps are named by an empty id.
func opdRewriteIdx(path string, at map[string]opdKeepAt, seg string) error {
	type row struct {
		id string
		p  opdKeepAt
	}
	var rows []row
	for id, p := range at {
		if p.seg == seg {
			rows = append(rows, row{id, p})
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].p.off < rows[j].p.off })
	var b strings.Builder
	next := int64(0)
	for _, r := range rows {
		if r.p.off > next {
			fmt.Fprintf(&b, "%d\t%d\t%d\t\n", next, r.p.off-next, 0)
		}
		fmt.Fprintf(&b, "%d\t%d\t%d\t%s\n", r.p.off, r.p.n, r.p.start, r.id)
		next = r.p.off + r.p.n
	}
	return os.WriteFile(path, []byte(b.String()), 0o600)
}

type opdCountReader struct {
	r *bufio.Reader
	n int64
}

func (c *opdCountReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func (c *opdCountReader) ReadByte() (byte, error) {
	b, err := c.r.ReadByte()
	if err == nil {
		c.n++
	}
	return b, err
}

// opdReadMember reads one pass at the start of r and says how many bytes it took.
func opdReadMember(r io.Reader) (*opdPass, int64, error) {
	c := &opdCountReader{r: bufio.NewReader(r)}
	z, err := gzip.NewReader(c)
	if err != nil {
		return nil, 0, err
	}
	z.Multistream(false)
	b, err := io.ReadAll(io.LimitReader(z, opdKeepMaxRecord))
	if err != nil {
		return nil, 0, err
	}
	var p opdPass
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, 0, err
	}
	return &p, c.n, nil
}

func (s *opdKeepStore) read(p opdKeepAt) (*opdPass, error) {
	f, err := os.Open(filepath.Join(s.dir, p.seg))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out, _, err := opdReadMember(io.NewSectionReader(f, p.off, p.n))
	return out, err
}

func opdReadKept(path string) (*opdKeptThing, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	var t opdKeptThing
	if err := json.NewDecoder(io.LimitReader(z, opdKeepMaxRecord)).Decode(&t); err != nil {
		return nil, err
	}
	if t.ID == "" || (t.Pass == nil && t.Stop == nil && t.Snapshot == nil) {
		return nil, errors.New("not a kept thing")
	}
	if st, err := f.Stat(); err == nil {
		t.SizeBytes = st.Size()
	}
	return &t, nil
}

// ---------------------------------------------------------------- writing

func opdGz(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	z.Write(append(b, '\n'))
	if err := z.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// append writes a pass behind the others. The caller holds the lock.
func (s *opdKeepStore) append(p *opdPass) error {
	if strings.ContainsAny(p.ID, "\t\n") {
		return errors.New("a pass's id has a tab or a line end in it")
	}
	b, err := opdGz(p)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	n := len(s.segs)
	if n == 0 || s.segs[n-1].size >= opdKeepSegment || now-s.segs[n-1].first > opdKeepSegFor.Milliseconds() {
		first := now
		if n > 0 && first <= s.segs[n-1].first {
			first = s.segs[n-1].first + 1
		}
		s.segs = append(s.segs, opdKeepSeg{name: fmt.Sprintf("passes-%013d.jsonl.gz", first), first: first, last: p.Start})
		n++
	}
	seg := &s.segs[n-1]
	path := filepath.Join(s.dir, seg.name)
	if err := opdAppendFile(path, b); err != nil {
		os.Truncate(path, seg.size) // a disk that is full: no half a pass is left
		return err
	}
	at := opdKeepAt{seg.name, seg.size, int64(len(b)), p.Start}
	seg.size += int64(len(b))
	seg.last = max64(seg.last, p.Start)
	s.at[p.ID] = at
	if s.lights != nil {
		s.lights = slices.DeleteFunc(s.lights, func(o *opdPass) bool { return o.ID == p.ID })
		s.lights = append(s.lights, opdKeepLight(p))
		if len(s.lights) > opdKeepLights+opdKeepLights/4 {
			s.lights = slices.Clone(s.lights[len(s.lights)-opdKeepLights:])
		}
	}
	opdAppendFile(path+".idx", []byte(fmt.Sprintf("%d\t%d\t%d\t%s\n", at.off, at.n, at.start, p.ID)))
	s.trim(now)
	return nil
}

func opdAppendFile(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// trim drops the oldest files, never the one that is written to.
func (s *opdKeepStore) trim(now int64) {
	total := int64(0)
	for _, g := range s.segs {
		total += g.size
	}
	gone := map[string]bool{}
	for len(s.segs) > 1 && (total > opdKeepBytes || now-s.segs[0].last > opdKeepFor.Milliseconds()) {
		g := s.segs[0]
		path := filepath.Join(s.dir, g.name)
		os.Remove(path)
		os.Remove(path + ".idx")
		total -= g.size
		gone[g.name] = true
		s.segs = s.segs[1:]
	}
	if len(gone) == 0 {
		return
	}
	for id, p := range s.at {
		if gone[p.seg] {
			delete(s.at, id)
		}
	}
	s.lights = slices.DeleteFunc(s.lights, func(p *opdPass) bool { _, ok := s.at[p.ID]; return !ok })
}

// opdKeepFile is where a kept thing stands. The id names it only by its sum: it may hold anything.
func (s *opdKeepStore) keptFile(typ, id string) string {
	sum := sha256.Sum256([]byte(id))
	return filepath.Join(s.dir, "kept", typ+"-"+hex.EncodeToString(sum[:10])+".json.gz")
}

// keep writes a thing for good. The caller holds the lock.
func (s *opdKeepStore) keep(t *opdKeptThing) error {
	if old := s.kept[t.ID]; old != nil { // written again: whoever kept it first did
		t.KeptAt, t.By = old.KeptAt, old.By
	}
	if t.KeptAt == 0 {
		t.KeptAt = time.Now().UnixMilli()
	}
	b, err := opdGz(t)
	if err != nil {
		return err
	}
	path := s.keptFile(t.Type, t.ID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	t.SizeBytes = int64(len(b))
	s.kept[t.ID] = t.light()
	s.writeMeta()
	return nil
}

func (s *opdKeepStore) writeMeta() {
	if s.meta.Label == "" {
		return
	}
	if b, err := json.Marshal(s.meta); err == nil {
		os.WriteFile(filepath.Join(s.dir, "source.json"), append(b, '\n'), 0o600)
	}
}

// describe records whose folder it is. It is on disk only once something else is.
func (s *opdKeepStore) describe(m opdKeepMeta) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m.Label == "" || m == s.meta {
		return
	}
	s.meta = m
	if _, err := os.Stat(s.dir); err == nil {
		s.writeMeta()
	}
}

// drop deletes a kept thing.
func (s *opdKeepStore) drop(id string) (bool, error) {
	t := s.kept[id]
	if t == nil {
		return false, nil
	}
	if err := os.Remove(s.keptFile(t.Type, id)); err != nil && !os.IsNotExist(err) {
		return false, err
	}
	delete(s.kept, id)
	return true, nil
}

// ---------------------------------------------------------------- light

// opdKeepLight is a pass as a list has it.
func opdKeepLight(p *opdPass) *opdPass {
	l := *p
	l.Steps, l.Calls, l.Log, l.Chain, l.By = nil, nil, nil, nil, nil
	return &l
}

func (t *opdKeptThing) light() *opdKeptThing {
	l := *t
	switch {
	case t.Pass != nil:
		l.Pass = opdKeepLight(t.Pass)
	case t.Stop != nil:
		s := *t.Stop
		s.Values, s.Watches, s.Returned, s.Since = nil, nil, nil, nil
		if len(s.Frames) > 1 {
			s.Frames, s.Cut = s.Frames[:1], true
		}
		l.Stop = &s
	case t.Snapshot != nil:
		s := *t.Snapshot
		s.Groups, s.Edges, s.Next = []opdGoGroup{}, []opdWaitEdge{}, []opdNext{}
		l.Snapshot = &s
	}
	return &l
}

// opdStopID is a stop's name across sessions: each session numbers its stops from 1.
func opdStopID(s *opdStop) string         { return fmt.Sprintf("stop:%d@%d", s.N, s.At) }
func opdSnapshotID(s *opdSnapshot) string { return "snapshot:" + strings.TrimPrefix(s.ID, "snapshot:") }

func opdPassThing(p *opdPass) *opdKeptThing {
	return &opdKeptThing{Type: opdThingPass, ID: p.ID, At: p.Start, Title: strings.TrimSpace(p.Object + ": " + firstNonEmpty(p.Did, "pass")), Pass: p}
}

func opdStopThing(s *opdStop) *opdKeptThing {
	return &opdKeptThing{Type: opdThingStop, ID: opdStopID(s), At: s.At, Title: fmt.Sprintf("Stop %d %s", s.N, opdStopPlace(s)), Stop: s}
}

func opdSnapshotThing(s *opdSnapshot) *opdKeptThing {
	return &opdKeptThing{Type: opdThingSnapshot, ID: opdSnapshotID(s), At: s.At, Title: k8sCutText(firstNonEmpty(s.Verdict, "Snapshot"), 200), Snapshot: s}
}

// opdStopIs: ref is the stop's number or its id, with or without stop: in front.
func opdStopIs(s *opdStop, ref string) bool {
	ref = strings.TrimPrefix(ref, "stop:")
	return ref == strconv.Itoa(s.N) || "stop:"+ref == opdStopID(s)
}

// opdStopPlace says where a stop was: "in pxc.(*Reconcile…).deploy, controller.go:812".
func opdStopPlace(s *opdStop) string {
	for _, own := range []bool{true, false} {
		for _, f := range s.Frames {
			if f.Own == own {
				return "in " + opdShort(f.Name) + ", " + opdCodePlace(f.File, f.Line)
			}
		}
	}
	return "in " + firstNonEmpty(s.Detail, "code with no stack")
}

func opdCodePlace(file string, line int) string {
	if file == "" {
		return ""
	}
	if line <= 0 {
		return file
	}
	return fmt.Sprintf("%s:%d", file, line)
}

// ---------------------------------------------------------------- what the other parts call

// opdKeepPass records a traced pass; kept says for good. One that still runs is recorded when it has ended.
func (a *App) opdKeepPass(src string, p *opdPass, kept bool) error {
	return a.opdKeepPassBy(src, p, kept, "")
}

func (a *App) opdKeepPassBy(src string, p *opdPass, kept bool, by string) error {
	if p == nil || p.ID == "" {
		return errors.New("a pass without an id")
	}
	s, err := opdKeepOf(src)
	if err != nil {
		return err
	}
	m := opdMaskPass(p)
	s.mu.Lock()
	defer s.mu.Unlock()
	kept = kept || s.kept[p.ID] != nil
	if kept {
		m.Kept = true
		t := opdPassThing(m)
		t.By = by
		if err := s.keep(t); err != nil {
			return err
		}
	}
	m.Kept = false
	if m.DurMs < 0 || m.How != "traced" { // Watch reads its passes again; only a traced one would be lost
		return nil
	}
	return s.append(m)
}

// opdKeptPass is a pass from disk, in full.
func (a *App) opdKeptPass(src, id string) *opdPass {
	s, err := opdKeepOf(src)
	if err != nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pass(id)
}

func (s *opdKeepStore) pass(id string) *opdPass {
	if t := s.kept[id]; t != nil && t.Type == opdThingPass {
		if full, err := opdReadKept(s.keptFile(t.Type, id)); err == nil && full.Pass != nil {
			full.Pass.Kept = true
			return full.Pass
		}
	}
	at, ok := s.at[id]
	if !ok || id == "" {
		return nil
	}
	p, err := s.read(at)
	if err != nil {
		return nil
	}
	return p
}

// opdKeptPasses are the newest passes on disk and every one that was kept, newest first, light.
func (a *App) opdKeptPasses(src string) []*opdPass {
	s, err := opdKeepOf(src)
	if err != nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLights()
	out := make([]*opdPass, 0, len(s.lights)+len(s.kept))
	for _, p := range s.lights {
		if s.kept[p.ID] == nil {
			c := *p
			out = append(out, &c)
		}
	}
	for _, t := range s.kept {
		if t.Pass != nil {
			c := *t.Pass
			c.Kept = true
			out = append(out, &c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start > out[j].Start })
	return out
}

func (s *opdKeepStore) loadLights() {
	if s.lights != nil {
		return
	}
	type row struct {
		id string
		at opdKeepAt
	}
	var rows []row
	for id, at := range s.at {
		rows = append(rows, row{id, at})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].at.start < rows[j].at.start })
	if len(rows) > opdKeepLights {
		rows = rows[len(rows)-opdKeepLights:]
	}
	s.lights = []*opdPass{}
	for _, r := range rows {
		if p, err := s.read(r.at); err == nil {
			s.lights = append(s.lights, opdKeepLight(p))
		}
	}
}

// opdKeepStop holds a stop for the session, and for good when kept. It is called again for the
// same stop once it has ended or more of it was opened. One that was kept and neither says so
// itself nor is to be kept is let go; the same goes for a snapshot.
func (a *App) opdKeepStop(src string, st *opdStop, kept bool) error {
	return a.opdKeepStopBy(src, st, kept, "")
}

func (a *App) opdKeepStopBy(src string, st *opdStop, kept bool, by string) error {
	if st == nil {
		return errors.New("no stop")
	}
	s, err := opdKeepOf(src)
	if err != nil {
		return err
	}
	m := opdMaskStop(st)
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.stops, func(o *opdStop) bool { return o.N == m.N && o.At == m.At })
	if i >= 0 {
		s.stops[i] = m
	} else {
		if n := len(s.stops); n > 0 && m.N <= s.stops[n-1].N && m.At > s.stops[n-1].At {
			s.stops = nil // numbered from the start again: another session
		}
		s.stops = append(s.stops, m)
		sort.SliceStable(s.stops, func(i, j int) bool { return s.stops[i].N < s.stops[j].N })
		if n := len(s.stops); n > opdHoldStops {
			s.stops = slices.Clone(s.stops[n-opdHoldStops:])
		}
	}
	kept = kept || st.Kept && s.kept[opdStopID(m)] != nil
	m.Kept = kept
	if kept {
		t := opdStopThing(m)
		t.By = by
		return s.keep(t)
	}
	_, err = s.drop(opdStopID(m))
	return err
}

func (a *App) opdKeepSnapshot(src string, sn *opdSnapshot, kept bool) error {
	return a.opdKeepSnapshotBy(src, sn, kept, "")
}

func (a *App) opdKeepSnapshotBy(src string, sn *opdSnapshot, kept bool, by string) error {
	if sn == nil || sn.ID == "" {
		return errors.New("a snapshot without an id")
	}
	s, err := opdKeepOf(src)
	if err != nil {
		return err
	}
	m := opdMaskSnapshot(sn)
	s.mu.Lock()
	defer s.mu.Unlock()
	kept = kept || sn.Kept && s.kept[opdSnapshotID(m)] != nil
	m.Kept = kept
	if i := slices.IndexFunc(s.snaps, func(o *opdSnapshot) bool { return o.ID == m.ID }); i >= 0 {
		s.snaps[i] = m
	} else if s.snaps = append(s.snaps, m); len(s.snaps) > opdHoldSnapshots {
		s.snaps = slices.Clone(s.snaps[len(s.snaps)-opdHoldSnapshots:])
	}
	if !kept {
		_, err := s.drop(opdSnapshotID(m))
		return err
	}
	t := opdSnapshotThing(m)
	t.By = by
	return s.keep(t)
}

// opdKeptSnapshot is a snapshot that was kept, or is held here since it was taken.
func (a *App) opdKeptSnapshot(src, id string) *opdSnapshot {
	s, err := opdKeepOf(src)
	if err != nil {
		return nil
	}
	return s.snapshot(id)
}

// stop finds a stop by its number (the newest of that number) or by its id.
func (s *opdKeepStore) stop(ref string) *opdStop {
	s.mu.Lock()
	defer s.mu.Unlock()
	is := func(o *opdStop) bool { return opdStopIs(o, ref) }
	for i := len(s.stops) - 1; i >= 0; i-- {
		if is(s.stops[i]) {
			return s.stops[i]
		}
	}
	var best *opdKeptThing
	for _, t := range s.kept {
		if t.Stop != nil && is(t.Stop) && (best == nil || t.At > best.At) {
			best = t
		}
	}
	if best == nil {
		return nil
	}
	if full, err := opdReadKept(s.keptFile(best.Type, best.ID)); err == nil {
		return full.Stop
	}
	return nil
}

func (s *opdKeepStore) snapshot(ref string) *opdSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	ref = strings.TrimPrefix(ref, "snapshot:")
	for _, o := range s.snaps {
		if strings.TrimPrefix(o.ID, "snapshot:") == ref {
			return o
		}
	}
	id := "snapshot:" + ref
	if s.kept[id] == nil {
		return nil
	}
	if full, err := opdReadKept(s.keptFile(opdThingSnapshot, id)); err == nil {
		return full.Snapshot
	}
	return nil
}

// ---------------------------------------------------------------- Activity

// opdLongStop writes a long stop that has ended to its stack's Activity, among the other things
// DBCanvas was asked to do to it: a cluster that behaved oddly later has a record.
func (a *App) opdLongStop(s *opdSession, stop *opdStop, d time.Duration) {
	s.mu.Lock()
	t := s.tgt
	s.mu.Unlock()
	if stop == nil || t.StackID == 0 || a.store == nil {
		return
	}
	until := stop.Until
	if until == 0 {
		until = stop.At + d.Milliseconds()
	}
	a.recordStackEvent(t.StackID, "", "action", "warning",
		fmt.Sprintf("The operator of %s was stopped by the debugger for %s", firstNonEmpty(t.Label, t.FrameID), opdDur(d)),
		fmt.Sprintf("From %s to %s UTC, %s. It managed nothing in that time.", opdClock(stop.At), opdClock(until), opdStopPlace(stop)), stop.By)
}

// opdDur is a length of time in words: 0.4 ms, 380 ms, 4.2 s, 3 min 12 s, 1 h 4 min.
func opdDur(d time.Duration) string {
	switch {
	case d < 0:
		return "not known"
	case d < 10*time.Millisecond:
		return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(d.Microseconds())/1000), ".0") + " ms"
	case d < time.Second:
		return fmt.Sprintf("%d ms", d.Milliseconds())
	case d < time.Minute:
		return strings.TrimSuffix(fmt.Sprintf("%.1f", d.Seconds()), ".0") + " s"
	case d < time.Hour:
		return strings.TrimSuffix(fmt.Sprintf("%d min %d s", int(d.Minutes()), int(d.Seconds())%60), " 0 s")
	}
	return strings.TrimSuffix(fmt.Sprintf("%d h %d min", int(d.Hours()), int(d.Minutes())%60), " 0 min")
}

func opdClock(ms int64) string { return time.UnixMilli(ms).UTC().Format("15:04:05") }

// ---------------------------------------------------------------- masking

// The parts mask what they show. What is written to disk is masked again here, so that one place
// answers for it.

func opdCopyOf[T any](v *T) *T {
	b, _ := json.Marshal(v)
	var out T
	json.Unmarshal(b, &out)
	return &out
}

func opdMaskNamed(name, value string) string {
	if v, ok := k8sMaskValue(name, value).(string); ok {
		return k8sMaskText(v)
	}
	return k8sMasked
}

func opdMaskNameds(l []opdNamed) {
	for i := range l {
		l[i].Value = opdMaskNamed(l[i].Name, l[i].Value)
	}
}

var (
	opdSecretLine = regexp.MustCompile(`^(\s*)([-._a-zA-Z0-9]+): +(\S.*)$`)
	// What a Secret says besides its data. Its other plain keys may be data.
	opdSecretOpen = map[string]bool{"kind": true, "apiVersion": true, "name": true, "namespace": true, "type": true, "uid": true,
		"resourceVersion": true, "generation": true, "creationTimestamp": true, "controller": true, "blockOwnerDeletion": true}
)

// opdMaskDiff masks a difference. Of a Secret only what cannot be data stays: a hunk may not show
// that the lines are under data.
func opdMaskDiff(kind string, l []opdDiffLine) {
	for i := range l {
		if m := opdSecretLine.FindStringSubmatch(l[i].Text); m != nil && kind == "Secret" && !opdSecretOpen[m[2]] {
			l[i].Text = m[1] + m[2] + ": " + k8sMasked
			continue
		}
		l[i].Text = k8sMaskLine(l[i].Text)
	}
}

func opdMaskCalls(l []opdCall) {
	for i := range l {
		c := &l[i]
		c.Text, c.Err, c.Kubectl = k8sMaskText(c.Text), k8sMaskText(c.Err), k8sMaskText(c.Kubectl)
		opdMaskDiff(c.Kind, c.Diff)
		for _, y := range []*string{&c.Before, &c.Sent} {
			if *y == "" {
			} else if c.Kind == "Secret" || c.Kind == "ConfigMap" {
				*y = k8sMaskYAML(*y, c.Kind)
			} else {
				*y = k8sMaskText(*y)
			}
		}
	}
}

func opdMaskSteps(l []opdStepRun) {
	for i := range l {
		l[i].Err = k8sMaskText(l[i].Err)
		opdMaskNameds(l[i].Values)
	}
}

func opdMaskWhy(w *opdWhy) {
	w.Text = k8sMaskText(w.Text)
	for i := range w.Candidates {
		w.Candidates[i] = k8sMaskText(w.Candidates[i])
	}
}

func opdMaskPass(p *opdPass) *opdPass {
	m := opdCopyOf(p)
	m.Did, m.Err, m.Story, m.Returned = k8sMaskText(m.Did), k8sMaskText(m.Err), k8sMaskText(m.Story), k8sMaskText(m.Returned)
	opdMaskWhy(&m.Why)
	opdMaskSteps(m.Steps)
	opdMaskCalls(m.Calls)
	for i := range m.Log {
		l := &m.Log[i]
		l.Msg, l.Raw, l.Err = k8sMaskText(l.Msg), k8sMaskLine(l.Raw), k8sMaskText(l.Err)
		opdMaskNameds(l.KV)
	}
	for i := range m.Chain {
		m.Chain[i].Value = k8sMaskText(m.Chain[i].Value)
	}
	for i := range m.By {
		m.By[i].Text = k8sMaskText(m.By[i].Text)
	}
	return m
}

// opdMaskValues masks values: one marked secret shows nothing, revealed or not.
func opdMaskValues(l []opdValue, secret bool) {
	for i := range l {
		v := &l[i]
		hide := secret || v.Secret
		v.Ref = 0 // there is no process behind a saved value
		if hide {
			v.Secret = true
			if !v.Nil && v.Text != "" {
				v.Text = k8sMasked
			}
			v.Raw, v.Was, v.Edited, v.Rows = "", "", "", nil
		} else {
			masked := opdMaskNamed(v.Name, v.Text)
			v.Secret = masked == k8sMasked && v.Text != k8sMasked
			v.Text = masked
			for _, s := range []*string{&v.Raw, &v.Was, &v.Edited} {
				if *s != "" {
					*s = opdMaskNamed(v.Name, *s)
				}
			}
			for _, r := range v.Rows {
				for j := range r {
					r[j] = k8sMaskText(r[j])
				}
			}
		}
		opdMaskValues(v.Kids, hide)
	}
}

func opdMaskStop(s *opdStop) *opdStop {
	m := opdCopyOf(s)
	m.Detail = k8sMaskText(m.Detail)
	opdMaskValues(m.Values, false)
	opdMaskValues(m.Watches, false)
	opdMaskValues(m.Returned, false)
	opdMaskCalls(m.Since)
	if m.Pass != nil {
		opdMaskWhy(&m.Pass.Why)
		opdMaskSteps(m.Pass.Steps)
	}
	return m
}

func opdMaskSnapshot(s *opdSnapshot) *opdSnapshot {
	m := opdCopyOf(s)
	m.Verdict = k8sMaskText(m.Verdict)
	for i := range m.Groups {
		for j := range m.Groups[i].Rows {
			m.Groups[i].Rows[j].Wait.Text = k8sMaskText(m.Groups[i].Rows[j].Wait.Text)
		}
	}
	for i := range m.Edges {
		m.Edges[i].Text = k8sMaskText(m.Edges[i].Text)
	}
	return m
}
