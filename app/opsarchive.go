package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	kgzip "github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zstd"
)

// opsarchive.go: a cluster-dump is read as a stream, member by member.
//
// What describes the cluster (YAML) is kept whole. Logs share a budget: when they are larger
// together, the largest are kept as their first and last lines with one marker line between, and
// what was left out is on disk in small compressed blocks, so that the file viewer can show any
// line of it under its true number. An archive of 4 GiB opens in a few hundred MB of memory.

// Variables for the tests.
var (
	opsLogBudget  = 56 << 20 // every log together, in memory; under opLogBundleLimit
	opsLogEach    = 16 << 20 // the most of one log, before the budget has a say
	opsLogFloor   = 32 << 10 // and the least
	opsYAMLMax    = 64 << 20 // of one resource file
	opsYAMLBudget = 192 << 20
	opsYAMLLate   = 4 << 20 // of one resource file once that is used up
)

const (
	opsBlockSize = 1 << 20 // of a log on disk, before compression
	opsLongLine  = 64 << 10
	opsLead      = 150 // lines read before a window, so that a key's lines are masked from their begin
	opsWindowN   = 5000
)

// ---------------------------------------------------------------- the marker

// opsGap is what is not in memory of a file: lines From to To, both left out.
type opsGap struct {
	From  int   `json:"from"`
	To    int   `json:"to"`
	Bytes int64 `json:"bytes"`
	at    int   // the marker's place among the lines kept
	begin int   // and in the bytes kept
	end   int
	lines int   // of the whole file
	size  int64 // of the whole file
}

const opsGapWords = "[DBCanvas: lines "

var opsGapRe = regexp.MustCompile(`^(?:# )?\[DBCanvas: lines (\d+) to (\d+) of this file are not read here, (\d+) of (\d+) bytes, (\d+) lines in all\. Open the file to see them\]$`)

func (g *opsGap) marker() string {
	return fmt.Sprintf("%s%d to %d of this file are not read here, %d of %d bytes, %d lines in all. Open the file to see them]", opsGapWords, g.From, g.To, g.Bytes, g.size, g.lines)
}

// opsGapOf finds the marker of a file that was not kept whole, nil for one that was.
func opsGapOf(data []byte) *opsGap {
	for from := 0; ; {
		i := bytes.Index(data[from:], []byte(opsGapWords))
		if i < 0 {
			return nil
		}
		i += from
		from = i + 1
		begin := bytes.LastIndexByte(data[:i], '\n') + 1
		end := len(data)
		if j := bytes.IndexByte(data[i:], '\n'); j >= 0 {
			end = i + j
		}
		m := opsGapRe.FindSubmatch(data[begin:end])
		if m == nil {
			continue
		}
		num := func(k int) int64 { n, _ := strconv.ParseInt(string(m[k]), 10, 64); return n }
		return &opsGap{From: int(num(1)), To: int(num(2)), Bytes: num(3), size: num(4), lines: int(num(5)),
			at: bytes.Count(data[:begin], []byte("\n")) + 1, begin: begin, end: end}
	}
}

// opsUnmarked is a file without the marker's words, for a parser: the line stays, empty, so that the
// lines after it keep their place.
func opsUnmarked(data []byte) []byte {
	g := opsGapOf(data)
	if g == nil {
		return data
	}
	out := make([]byte, 0, len(data)-(g.end-g.begin))
	return append(append(out, data[:g.begin]...), data[g.end:]...)
}

func opsLineCount(data []byte) int {
	n := bytes.Count(data, []byte("\n"))
	if len(data) > 0 && data[len(data)-1] != '\n' {
		n++
	}
	return n
}

// opsEnds is a file as it is kept: whole (tail nil and nothing left out), or its both ends.
type opsEnds struct {
	name       string
	head, tail []byte
	size       int64
	lines      int // of the whole file; known once something is left out
	yaml       bool
}

func (e *opsEnds) kept() int   { return len(e.head) + len(e.tail) }
func (e *opsEnds) whole() bool { return int64(e.kept()) == e.size }

// data is the file with its marker.
func (e *opsEnds) data() []byte {
	if e.whole() {
		return e.head
	}
	g := &opsGap{From: opsLineCount(e.head) + 1, Bytes: e.size - int64(e.kept()), size: e.size, lines: e.lines}
	g.To = max(g.From, e.lines-opsLineCount(e.tail))
	mark := g.marker()
	if e.yaml {
		mark = "# " + mark
	}
	out := make([]byte, 0, e.kept()+len(mark)+2)
	out = append(out, e.head...)
	if len(e.head) > 0 && e.head[len(e.head)-1] != '\n' {
		out = append(out, '\n')
	}
	out = append(append(out, mark...), '\n')
	return append(out, e.tail...)
}

// shrink keeps at most n bytes, half at each end, cut at line ends.
func (e *opsEnds) shrink(n int) {
	if e.kept() <= n {
		return
	}
	if e.whole() {
		e.lines = opsLineCount(e.head)
		e.tail = e.head
	}
	head := opsKeepHead(e.head, n/2)
	e.head, e.tail = bytes.Clone(head), bytes.Clone(opsKeepTail(e.tail, n/2))
}

// opsKeepHead is the first n bytes up to the last line end in them; a line longer than that is cut.
func opsKeepHead(b []byte, n int) []byte {
	if len(b) <= n {
		return b
	}
	b = b[:n]
	if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
		return b[:i+1]
	}
	return b
}

// opsKeepTail is the last n bytes from a line's begin. Of a line longer than that, nothing is kept: its
// begin is in what was left out.
func opsKeepTail(b []byte, n int) []byte {
	if len(b) <= n {
		return b
	}
	b = b[len(b)-n-1:]
	i := bytes.IndexByte(b, '\n')
	if i < 0 {
		return nil
	}
	return b[i+1:]
}

// ---------------------------------------------------------------- reading

func opsIsYAML(name string) bool {
	switch path.Ext(name) {
	case ".yaml", ".yml", ".json":
		return true
	}
	return false
}

type opsReader struct {
	logs     []*opsEnds
	logsKept int
	level    int // the most of one log now
	yamlKept int
	spill    *opsSpill // nil: nothing goes to disk
}

// opsReadStream reads a gzipped collector archive. Paths are kept relative to the cluster-dump/ root
// the collector writes, so an archive that was packed again without it still reads.
func opsReadStream(r io.Reader, spill *opsSpill) (opFiles, error) {
	zr, err := kgzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("not a gzipped archive: %w", err)
	}
	defer zr.Close()
	rd := &opsReader{level: opsLogEach, spill: spill}
	files := map[string]*opsEnds{}
	tr := tar.NewReader(zr)
	var total int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, opsReadErr("read archive", err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		if total += h.Size; total > opArchiveLimit {
			return nil, fmt.Errorf("the archive is larger than %s once unpacked, the most that is read", humanBytes(float64(opArchiveLimit)))
		}
		name := opsMemberName(h.Name)
		if name == "" {
			continue
		}
		if old := files[name]; old != nil { // the last one of a name counts, as when it is unpacked
			rd.logs = slices.DeleteFunc(rd.logs, func(e *opsEnds) bool { return e == old })
			if old.yaml {
				rd.yamlKept -= old.kept()
			} else {
				rd.logsKept -= old.kept()
			}
		}
		if files[name], err = rd.member(name, h.Size, tr); err != nil {
			return nil, opsReadErr("read "+h.Name, err)
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("the archive is empty. Is this a pt-k8s-debug-collector cluster-dump?")
	}
	out := make(opFiles, len(files))
	for name, e := range files {
		out[name] = e.data()
	}
	return out, nil
}

func opsReadErr(what string, err error) error {
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("%s: the archive ends too early. Was it copied or uploaded whole?", what)
	}
	return fmt.Errorf("%s: %w", what, err)
}

func opsMemberName(name string) string {
	name = path.Clean(name)
	if i := strings.Index(name, "cluster-dump/"); i >= 0 {
		name = name[i+len("cluster-dump/"):]
	}
	if name == "." || name == "/" {
		return ""
	}
	return name
}

func (rd *opsReader) member(name string, size int64, r io.Reader) (*opsEnds, error) {
	e := &opsEnds{name: name, size: size, yaml: opsIsYAML(name)}
	most := rd.level
	if e.yaml {
		if most = opsYAMLMax; rd.yamlKept > opsYAMLBudget {
			most = opsYAMLLate
		}
	}
	if size <= int64(most) {
		e.head = make([]byte, size)
		if _, err := io.ReadFull(r, e.head); err != nil {
			return nil, opsEndsEarly(err)
		}
	} else {
		if err := rd.ends(e, most, r); err != nil {
			return nil, err
		}
	}
	if e.yaml {
		rd.yamlKept += e.kept()
		return e, nil
	}
	rd.logs = append(rd.logs, e)
	if rd.logsKept += e.kept(); rd.logsKept > opsLogBudget {
		rd.settle()
	}
	return e, nil
}

func opsEndsEarly(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

// ends reads a file that is not kept whole: its first and last bytes, its lines counted, and all of it
// on its way to disk.
func (rd *opsReader) ends(e *opsEnds, most int, r io.Reader) error {
	w := rd.spill.member(e.name, e.size)
	half := most / 2
	if e.yaml {
		half = most // the end of a list of objects says nothing without its begin
	}
	head := make([]byte, half)
	if _, err := io.ReadFull(r, head); err != nil {
		w.close()
		return opsEndsEarly(err)
	}
	w.write(head)
	n, last := bytes.Count(head, []byte("\n")), head[half-1]
	// The tail is the last half of a buffer twice its size: what falls out of it was counted.
	var tail []byte
	if !e.yaml {
		tail = make([]byte, 0, 2*half)
	}
	chunk := make([]byte, 256<<10)
	left := e.size - int64(half)
	for left > 0 {
		b := chunk[:min(int64(len(chunk)), left)]
		if _, err := io.ReadFull(r, b); err != nil {
			w.close()
			return opsEndsEarly(err)
		}
		left -= int64(len(b))
		n += bytes.Count(b, []byte("\n"))
		last = b[len(b)-1]
		w.write(b)
		if e.yaml {
			continue
		}
		for len(b) > 0 {
			if len(tail) == cap(tail) {
				copy(tail, tail[len(tail)-half:])
				tail = tail[:half]
			}
			k := min(len(b), cap(tail)-len(tail))
			tail = append(tail, b[:k]...)
			b = b[k:]
		}
	}
	w.close()
	if last != '\n' {
		n++
	}
	e.lines = n
	if e.yaml {
		e.head = bytes.Clone(opsWholeItems(head))
		return nil
	}
	e.head = head
	if i := bytes.LastIndexByte(head, '\n'); i >= 0 {
		e.head = head[:i+1]
	}
	e.tail = bytes.Clone(opsKeepTail(tail, min(half, len(tail)-1)))
	return nil
}

// opsWholeItems cuts a Kubernetes List after its last whole object.
func opsWholeItems(b []byte) []byte {
	i := bytes.Index(b, []byte("\nitems:"))
	if bytes.HasPrefix(b, []byte("items:")) {
		i = 0
	}
	if i >= 0 {
		rest := b[i+1:]
		if j := bytes.IndexByte(rest, '\n'); j >= 0 {
			rest = rest[j+1:]
			lead := len(rest) - len(bytes.TrimLeft(rest, " "))
			item := append(append([]byte("\n"), bytes.Repeat([]byte(" "), lead)...), "- "...)
			if k := bytes.LastIndex(b, item); k > i {
				return b[:k+1]
			}
		}
	}
	return opsKeepHead(b, len(b)-1)
}

// settle brings the logs under the budget: the largest are cut to one size, the small stay whole.
func (rd *opsReader) settle() {
	sizes := make([]int, 0, len(rd.logs))
	for _, e := range rd.logs {
		sizes = append(sizes, e.kept())
	}
	rd.level = max(opsLogFloor, min(rd.level, opsLevel(sizes, opsLogBudget*4/5)))
	rd.logsKept = 0
	for _, e := range rd.logs {
		if e.kept() > rd.level {
			if e.whole() { // it is only in memory: on disk before it is cut
				w := rd.spill.member(e.name, e.size)
				w.write(e.head)
				w.close()
			}
			e.shrink(rd.level)
		}
		rd.logsKept += e.kept()
	}
}

// opsLevel is the size at which cutting every larger one makes them fit.
func opsLevel(sizes []int, budget int) int {
	sort.Ints(sizes)
	for i, s := range sizes {
		if s*(len(sizes)-i) > budget {
			return budget / (len(sizes) - i)
		}
		budget -= s
	}
	return opsLogEach
}

// ---------------------------------------------------------------- what was left out, on disk

// opsSpill writes the files that are not kept whole beside the archive, as compressed blocks with an
// index of the line each begins at. A nil one, and one that failed, take everything and write nothing:
// a window is then read from the archive itself, which is only slower.
type opsSpill struct {
	dir     string // the finished place; written at dir + ".part"
	index   opsSpillIndex
	enc     *zstd.Encoder
	n       int // files begun
	failed  error
	jobs    chan func()
	done    chan struct{}
	stopped bool
}

type opsSpillIndex struct {
	Version int                      `json:"version"`
	Archive int64                    `json:"archive"` // its size: another file under the same name is not this one
	Members map[string]*opsSpillFile `json:"members"`
}

type opsSpillFile struct {
	File   string     `json:"file"`
	Size   int64      `json:"size"`
	Blocks []opsPlace `json:"blocks"`
}

// opsPlace is one block: where it is, and the line it begins in.
type opsPlace struct {
	At   int64 `json:"at"`
	Len  int   `json:"len"`
	Line int   `json:"line"`
	Mid  bool  `json:"mid,omitempty"` // inside that line, not at its begin
}

const opsSpillVersion = 1

func opsSpillDir(archive string) string {
	return filepath.Join(filepath.Dir(archive), "opened", filepath.Base(archive))
}

// opsNewSpill prepares the blocks of an archive, nil when they are there already or there is no room.
func opsNewSpill(archive string, size int64) *opsSpill {
	dir := opsSpillDir(archive)
	if opsSpillOf(archive) != nil {
		return nil
	}
	if free, ok := coreFreeBytes(filepath.Dir(archive)); ok && free < 2*size+(1<<30) {
		return nil
	}
	os.RemoveAll(dir)
	os.RemoveAll(dir + ".part")
	if os.MkdirAll(dir+".part", 0o700) != nil {
		return nil
	}
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(1))
	if err != nil {
		return nil
	}
	s := &opsSpill{dir: dir, enc: enc, index: opsSpillIndex{Version: opsSpillVersion, Archive: size, Members: map[string]*opsSpillFile{}},
		jobs: make(chan func(), 2), done: make(chan struct{})}
	go func() {
		defer close(s.done)
		for f := range s.jobs {
			f()
		}
	}()
	return s
}

func (s *opsSpill) stop() {
	if !s.stopped {
		s.stopped = true
		close(s.jobs)
		<-s.done
	}
}

// finish puts the blocks in their place, or removes them when the read failed or there are none.
func (s *opsSpill) finish(read error) {
	if s == nil {
		return
	}
	s.stop()
	part := s.dir + ".part"
	err := errors.Join(read, s.failed)
	if err == nil && len(s.index.Members) > 0 {
		var b []byte
		if b, err = json.Marshal(s.index); err == nil {
			if err = os.WriteFile(filepath.Join(part, "index.json"), b, 0o600); err == nil {
				if err = os.Rename(part, s.dir); err == nil {
					return
				}
			}
		}
	}
	os.RemoveAll(part)
}

type opsSpillWriter struct {
	s    *opsSpill
	f    *os.File
	m    *opsSpillFile
	at   int64
	line int
	mid  bool
	buf  []byte
}

func (s *opsSpill) member(name string, size int64) *opsSpillWriter {
	if s == nil {
		return nil
	}
	s.n++
	w := &opsSpillWriter{s: s, line: 1, m: &opsSpillFile{File: fmt.Sprintf("%d.zst", s.n), Size: size}}
	f, err := os.OpenFile(filepath.Join(s.dir+".part", w.m.File), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		s.jobs <- func() { s.failed = err }
		return nil
	}
	w.f = f
	s.index.Members[name] = w.m
	return w
}

func (w *opsSpillWriter) write(b []byte) {
	if w == nil {
		return
	}
	for len(b) > 0 {
		if w.buf == nil {
			w.buf = make([]byte, 0, opsBlockSize)
		}
		k := min(len(b), opsBlockSize-len(w.buf))
		w.buf = append(w.buf, b[:k]...)
		if b = b[k:]; len(w.buf) == opsBlockSize {
			w.flush()
		}
	}
}

func (w *opsSpillWriter) flush() {
	b := w.buf
	if w.buf = nil; len(b) == 0 {
		return
	}
	p := opsPlace{Line: w.line, Mid: w.mid}
	w.line += bytes.Count(b, []byte("\n"))
	w.mid = b[len(b)-1] != '\n'
	w.s.jobs <- func() {
		if w.s.failed != nil {
			return
		}
		z := w.s.enc.EncodeAll(b, nil)
		p.At, p.Len = w.at, len(z)
		if _, w.s.failed = w.f.Write(z); w.s.failed == nil {
			w.at += int64(len(z))
			w.m.Blocks = append(w.m.Blocks, p)
		}
	}
}

func (w *opsSpillWriter) close() {
	if w == nil {
		return
	}
	w.flush()
	w.s.jobs <- func() {
		if err := w.f.Close(); err != nil && w.s.failed == nil {
			w.s.failed = err
		}
	}
}

// opsSpillOf is an archive's blocks, nil when there are none.
func opsSpillOf(archive string) *opsSpillIndex {
	dir := opsSpillDir(archive)
	b, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err != nil {
		return nil
	}
	var x opsSpillIndex
	if json.Unmarshal(b, &x) != nil || x.Version != opsSpillVersion {
		return nil
	}
	if st, err := os.Stat(archive); err != nil || st.Size() != x.Archive {
		return nil
	}
	now := time.Now()
	os.Chtimes(filepath.Join(dir, "index.json"), now, now) // used: the daily pass leaves it
	return &x
}

// opsBlocks reads a file's blocks one after another.
type opsBlocks struct {
	f      *os.File
	dec    *zstd.Decoder
	blocks []opsPlace
	cur    []byte
}

func (b *opsBlocks) Read(p []byte) (int, error) {
	for len(b.cur) == 0 {
		if len(b.blocks) == 0 {
			return 0, io.EOF
		}
		z := make([]byte, b.blocks[0].Len)
		if _, err := b.f.ReadAt(z, b.blocks[0].At); err != nil {
			return 0, err
		}
		var err error
		if b.cur, err = b.dec.DecodeAll(z, nil); err != nil {
			return 0, err
		}
		b.blocks = b.blocks[1:]
	}
	n := copy(p, b.cur)
	b.cur = b.cur[n:]
	return n, nil
}

// opsRawLines gives every line of a member of an archive on disk from line `from` on, until f answers
// false. A line longer than 64 KiB is cut.
func opsRawLines(archive, name string, from int, f func(n int, line string) bool) error {
	from = max(1, from)
	if x := opsSpillOf(archive); x != nil && x.Members[name] != nil {
		m := x.Members[name]
		file, err := os.Open(filepath.Join(opsSpillDir(archive), m.File))
		if err == nil {
			defer file.Close()
			dec, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1))
			if err != nil {
				return err
			}
			defer dec.Close()
			// The last block in which that line can begin.
			i := sort.Search(len(m.Blocks), func(i int) bool {
				p := m.Blocks[i]
				return p.Line > from || p.Line == from && p.Mid
			}) - 1
			if i = max(0, i); len(m.Blocks) == 0 {
				return nil
			}
			return opsScanLines(&opsBlocks{f: file, dec: dec, blocks: m.Blocks[i:]}, m.Blocks[i].Line, m.Blocks[i].Mid, from, f)
		}
	}
	// Not there: the archive itself, from its begin.
	file, err := os.Open(archive)
	if err != nil {
		return errors.New("the capture's file is missing from storage")
	}
	defer file.Close()
	zr, err := kgzip.NewReader(file)
	if err != nil {
		return err
	}
	defer zr.Close()
	for tr := tar.NewReader(zr); ; {
		h, err := tr.Next()
		if err == io.EOF {
			return errors.New("no such file in this capture")
		}
		if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeReg && opsMemberName(h.Name) == name {
			return opsScanLines(tr, 1, false, from, f)
		}
	}
}

func opsScanLines(r io.Reader, line int, mid bool, from int, f func(n int, line string) bool) error {
	br := bufio.NewReaderSize(r, 256<<10)
	var long []byte
	cut, any := false, false
	for {
		b, err := br.ReadSlice('\n')
		any = any || len(b) > 0
		if want := line >= from && !mid; want && !cut {
			room := opsLongLine - len(long)
			if len(b) > room {
				b, cut = b[:room], true
			}
			long = append(long, b...)
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil && err != io.EOF {
			return err
		}
		if err == io.EOF && !any {
			return nil
		}
		if line >= from && !mid {
			s := strings.TrimSuffix(strings.TrimSuffix(string(long), "\n"), "\r")
			if cut {
				s = strings.ToValidUTF8(s, "") + "…"
			}
			if !f(line, s) {
				return nil
			}
		}
		if err == io.EOF {
			return nil
		}
		long, cut, any, mid = long[:0], false, false, false
		line++
	}
}

// ---------------------------------------------------------------- kept captures

// opsReading is a capture that is being read: whoever asks meanwhile waits for the same one.
type opsReading struct {
	done  chan struct{}
	size  int64
	at    atomic.Int64
	files opFiles
	err   error
}

func (r *opsReading) percent() int {
	if r.size <= 0 {
		return 0
	}
	return int(min(99, 100*r.at.Load()/r.size))
}

type opsCounted struct {
	r io.Reader
	n *atomic.Int64
}

func (c opsCounted) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

// opsReadLarge lets one large archive be read at a time: two would need twice the memory.
var opsReadLarge sync.Mutex

// opsReadArchive reads an archive from disk.
func opsReadArchive(file string, rd *opsReading) (files opFiles, err error) {
	f, err := os.Open(file)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, errors.New("the capture's file is missing from storage")
		}
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if rd == nil {
		rd = &opsReading{}
	}
	rd.size = st.Size()
	if rd.size > 32<<20 {
		opsReadLarge.Lock()
		defer opsReadLarge.Unlock()
	}
	spill := opsNewSpill(file, rd.size)
	defer func() { spill.finish(err) }()
	return opsReadStream(opsCounted{f, &rd.at}, spill)
}

// opsReadDump reads a kept capture from disk.
func opsReadDump(d k8sDump) (opFiles, error) { return k8sArchiveFiles(d.Path) }

// opsOpening says how far the reading of a capture is; ok is false when it is not being read.
func opsOpening(file string) (percent int, ok bool) {
	c := &k8sArchiveCache
	c.Lock()
	defer c.Unlock()
	r := c.reading[file]
	if r == nil {
		return 0, false
	}
	return r.percent(), true
}

// ---------------------------------------------------------------- the lines of an opened capture

func (c *opsCase) gapOf(file string) *opsGap {
	return opsMemo(c, "gaps", func() map[string]*opsGap {
		out := map[string]*opsGap{}
		for name, data := range c.Files {
			if g := opsGapOf(data); g != nil {
				out[name] = g
			}
		}
		return out
	})[file]
}

// TrueLine is the file's own number of the i-th line of c.Lines (from 1); the marker counts as the
// first line that was left out.
func (c *opsCase) TrueLine(file string, i int) int {
	g := c.gapOf(file)
	if g == nil || i <= g.at {
		return i
	}
	return i - g.at + g.To
}

// DataLine is where a line of the file stands in c.Lines; ok is false for one that was left out.
func (c *opsCase) DataLine(file string, n int) (i int, ok bool) {
	g := c.gapOf(file)
	switch {
	case g == nil || n < g.From:
		return n, true
	case n <= g.To:
		return g.at, false
	}
	return n - g.To + g.at, true
}

// FileSize is what a file is in the archive, whatever of it was read.
func (c *opsCase) FileSize(file string) (lines int, bytes int64) {
	if g := c.gapOf(file); g != nil {
		return g.lines, g.size
	}
	return opsLineCount(c.Files[file]), int64(len(c.Files[file]))
}

// opsArchiveSize is the archive unpacked: its files and their bytes.
func opsArchiveSize(c *opsCase) (files int, bytes int64) {
	for name := range c.Files {
		_, n := c.FileSize(name)
		bytes += n
	}
	return len(c.Files), bytes
}

// opsSampledOf says of which files only a part was read, the one with the most left out first.
func opsSampledOf(c *opsCase) []string {
	type part struct {
		name string
		g    *opsGap
	}
	var l []part
	for name := range c.Files {
		if g := c.gapOf(name); g != nil {
			l = append(l, part{name, g})
		}
	}
	sort.Slice(l, func(i, j int) bool {
		if l[i].g.Bytes != l[j].g.Bytes {
			return l[i].g.Bytes > l[j].g.Bytes
		}
		return l[i].name < l[j].name
	})
	out := []string{}
	for _, p := range l {
		size := humanBytes(float64(p.g.size-p.g.Bytes)) + " of " + humanBytes(float64(p.g.size))
		if p.g.To >= p.g.lines {
			out = append(out, fmt.Sprintf("%s: the first %s of %s lines were read (%s)", p.name, opsThousands(p.g.From-1), opsThousands(p.g.lines), size))
			continue
		}
		out = append(out, fmt.Sprintf("%s: the first %s and the last %s of %s lines were read (%s)", p.name,
			opsThousands(p.g.From-1), opsThousands(p.g.lines-p.g.To), opsThousands(p.g.lines), size))
	}
	return out
}

func opsThousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// opsWindowOf is a stretch of a file with its true line numbers.
type opsWindowOf struct {
	Lines []opsLine `json:"lines"`
	From  int       `json:"from"`
	Total int       `json:"total"`
	Bytes int64     `json:"bytes"`
	Gap   *opsGap   `json:"gap,omitempty"` // the lines the page itself did not read
}

// Window is lines from … from+n-1 of a whole file, masked: from memory, or from disk where only the
// ends are in memory.
func (c *opsCase) Window(file string, from, n int) (opsWindowOf, error) {
	w := opsWindowOf{Lines: []opsLine{}, From: max(1, from), Gap: c.gapOf(file)}
	if _, ok := c.Files[file]; !ok {
		return w, errors.New("no such file in this capture")
	}
	n = min(max(1, n), opsWindowN)
	w.Total, w.Bytes = c.FileSize(file)
	if w.From > w.Total {
		return w, nil
	}
	last := min(w.Total, w.From+n-1)
	if g := w.Gap; g == nil || last < g.From || w.From > g.To {
		all := c.Lines(file)
		for k := w.From; k <= last; k++ {
			if i, _ := c.DataLine(file, k); i <= len(all) {
				w.Lines = append(w.Lines, opsLine{N: k, Text: opsCutLine(all[i-1])})
			}
		}
		return w, nil
	}
	err := c.EachLine(file, w.From, func(k int, line string) bool {
		if k <= last {
			w.Lines = append(w.Lines, opsLine{N: k, Text: line})
		}
		return k < last
	})
	return w, err
}

func opsCutLine(s string) string {
	if len(s) <= opsLongLine {
		return s
	}
	return strings.ToValidUTF8(s[:opsLongLine], "") + "…"
}

// EachLine walks a whole file from a line on, masked, until f answers false. What is not in memory
// comes from disk.
func (c *opsCase) EachLine(file string, from int, f func(n int, line string) bool) error {
	from = max(1, from)
	if c.gapOf(file) == nil {
		for i, l := range c.Lines(file) {
			if i+1 >= from && !f(i+1, l) {
				break
			}
		}
		return nil
	}
	if c.Dump == nil || c.Dump.Path == "" {
		return errors.New("these lines were not read, and the archive is not kept here")
	}
	// Masked in batches, each with the lines before it: a private key is known by its first line.
	const batch = 2000
	var raw []string
	first, lead, going := 0, 0, true
	flush := func() {
		masked := opsMaskLines(file, []byte(strings.Join(raw, "\n")+"\n"))
		for i := lead; i < len(masked) && going; i++ {
			if n := first + i; n >= from {
				going = f(n, masked[i])
			}
		}
		keep := raw[max(0, len(raw)-opsLead):]
		first += len(raw) - len(keep)
		raw, lead = slices.Clone(keep), len(keep)
	}
	size := 200 // a window is small, a search is long
	err := opsRawLines(c.Dump.Path, file, from-opsLead, func(n int, line string) bool {
		if first == 0 {
			first = n
		}
		if raw = append(raw, line); len(raw)-lead >= size && n >= from {
			flush()
			size = batch
		}
		return going
	})
	if err == nil && going && len(raw) > lead {
		flush()
	}
	return err
}
