package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// k8sjournal.go: every change of a cluster, kept so the board can be drawn as it was.

// k8sChange is one value that changed on an object.
type k8sChange struct {
	Key  string `json:"key"`            // the card's property, or a spec path ("spec.replicas")
	From string `json:"from,omitempty"` // "" when it was not there
	To   string `json:"to,omitempty"`
	Tone string `json:"tone,omitempty"`
}

// Journal operations.
const (
	jAdd      = "add"      // the object appeared
	jMod      = "mod"      // values changed
	jDel      = "del"      // the object went
	jBase     = "base"     // already there when the recording (or what is left of it) starts
	jEvent    = "event"    // a Kubernetes event
	jGap      = "gap"      // not watched from T to Until
	jBookmark = "bookmark" // a moment somebody named
	jNote     = "note"     // a note pinned to an object or a moment
	jMark     = "mark"     // DBCanvas: an alarm fired, a capture was taken, recording started or stopped
)

// k8sEntry is one line of the journal.
type k8sEntry struct {
	Seq       int64       `json:"seq"`
	T         int64       `json:"t"` // ms
	Op        string      `json:"op"`
	UID       string      `json:"uid,omitempty"`
	Kind      string      `json:"kind,omitempty"`
	Namespace string      `json:"ns,omitempty"`
	Name      string      `json:"name,omitempty"`
	Changes   []k8sChange `json:"changes,omitempty"`
	Tone      string      `json:"tone,omitempty"`    // after
	WasTone   string      `json:"wasTone,omitempty"` // before
	Spec      bool        `json:"spec,omitempty"`    // the spec changed: somebody asked for this
	By        string      `json:"by,omitempty"`      // the field manager that wrote it
	ByText    string      `json:"byText,omitempty"`  // the same in words: "the PXC operator"
	Quiet     bool        `json:"quiet,omitempty"`   // a retry or a counter: folded by default
	Text      string      `json:"text,omitempty"`    // gap, bookmark, note, mark; del: why, when it is not that the object went
	Until     int64       `json:"until,omitempty"`   // gap: its end, ms
	Event     *k8sEvent   `json:"event,omitempty"`   // event
	Ref       string      `json:"ref,omitempty"`     // mark: what it points at, "dump:12"
	Off       int64       `json:"off,omitempty"`     // the object after this change, in the blob file
	Len       int64       `json:"len,omitempty"`
}

// ---------------------------------------------------------------- on disk

// A recording is a folder: journal.jsonl holds the entries in order, objects.bin each changed
// object after its change (gzip members, addressed by offset and length), metrics.jsonl the
// samples of the metrics API. All three only grow; trimming rewrites them.

const (
	k8sKeepFor   = 2 * time.Hour // how much of a recording is kept, unless asked for more
	k8sKeepBytes = 50 << 20
)

//
// An entry's T never runs backwards. What the journal holds of the time before its start (the
// objects and events a trim leaves as the base) is at its first moment; such an event keeps the
// time it was really seen in Until.

type k8sJournal struct {
	mu      sync.Mutex
	dir     string
	ro      bool
	entries []k8sEntry
	samples []k8sMetrics
	seq     int64
	idx     *os.File
	blob    *os.File
	met     *os.File
	blobLen int64
	idxLen  int64
	metLen  int64
	maxAge  time.Duration
	maxSize int64
	cache   k8sItemCache
	marks   []k8sJournalMark
	failed  error // the disk refused a write; the page says so
	missed  *k8sMissed
	write   func(f *os.File, b []byte) (int, error) // for tests: a disk that is full
}

// k8sJournalMark is which entry each object was last written by after the first n entries, so a
// replay does not start from the beginning at every step.
type k8sJournalMark struct {
	n    int
	seq  int64 // of entry n-1: a journal that was rewritten has another there
	last []int32
}

const k8sMarkEvery = 512

// k8sItemCache holds decoded objects by their offset: the ones used last, in two halves, so a full
// one never drops what the board being drawn needs.
type k8sItemCache struct {
	now, old map[int64]*k3dRawItem
	bytes    int
	board    int // what one board takes: the least that is held
}

const k8sItemCacheBytes = 12 << 20

func (c *k8sItemCache) get(off int64) *k3dRawItem {
	if it := c.now[off]; it != nil {
		return it
	}
	it := c.old[off]
	if it != nil {
		c.put(off, it)
	}
	return it
}

func (c *k8sItemCache) put(off int64, it *k3dRawItem) {
	if c.now == nil || c.bytes > max(k8sItemCacheBytes, c.board) {
		c.old, c.now, c.bytes = c.now, map[int64]*k3dRawItem{}, 0
	}
	c.now[off] = it
	c.bytes += len(it.Raw)
}

func (c *k8sItemCache) clear() { *c = k8sItemCache{} }

// openK8sJournal opens or starts the recording in dir. A kept one is opened read-only.
func openK8sJournal(dir string, readOnly bool) (*k8sJournal, error) {
	j := &k8sJournal{dir: dir, ro: readOnly, maxAge: k8sKeepFor, maxSize: k8sKeepBytes}
	flag := os.O_RDWR | os.O_CREATE | os.O_APPEND
	if readOnly {
		flag = os.O_RDONLY
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if !readOnly {
		k8sFinishCut(dir)
	}
	var err error
	if j.idx, err = os.OpenFile(filepath.Join(dir, "journal.jsonl"), flag, 0o600); err != nil {
		return nil, err
	}
	if j.blob, err = os.OpenFile(filepath.Join(dir, "objects.bin"), flag, 0o600); err != nil {
		j.idx.Close()
		return nil, err
	}
	if j.met, err = os.OpenFile(filepath.Join(dir, "metrics.jsonl"), flag, 0o600); err != nil && !readOnly {
		j.idx.Close()
		j.blob.Close()
		return nil, err
	}
	if st, err := j.blob.Stat(); err == nil {
		j.blobLen = st.Size()
	}
	words := k8sWords{}
	j.idxLen = k8sReadLines(j.idx, func(b []byte) bool {
		var e k8sEntry
		if json.Unmarshal(b, &e) != nil || e.Off+e.Len > j.blobLen {
			return false // the line a crash cut short, or one whose object never reached the disk
		}
		words.entry(&e)
		j.entries = append(j.entries, e)
		j.seq = max64(j.seq, e.Seq)
		return true
	})
	if j.met != nil {
		j.metLen = k8sReadLines(j.met, func(b []byte) bool {
			var s k8sMetrics
			if json.Unmarshal(b, &s) != nil {
				return false
			}
			j.samples = append(j.samples, s)
			return true
		})
	}
	if !readOnly {
		j.idx.Truncate(j.idxLen)
		j.met.Truncate(j.metLen)
	}
	return j, nil
}

// k8sWords keeps one copy of the words that repeat on every line.
type k8sWords map[string]string

func (w k8sWords) one(s *string) {
	if *s == "" {
		return
	}
	if had, ok := w[*s]; ok {
		*s = had
		return
	}
	w[*s] = *s
}

func (w k8sWords) entry(e *k8sEntry) {
	for _, s := range []*string{&e.Op, &e.UID, &e.Kind, &e.Namespace, &e.Name, &e.Tone, &e.WasTone, &e.By} {
		w.one(s)
	}
	for i := range e.Changes {
		w.one(&e.Changes[i].Key)
		w.one(&e.Changes[i].Tone)
	}
	if v := e.Event; v != nil {
		for _, s := range []*string{&v.UID, &v.Type, &v.Reason, &v.Source, &v.ObjUID, &v.Kind, &v.Namespace, &v.Name, &v.Message} {
			w.one(s)
		}
	}
}

// k8sReadLines hands each complete line to f until it refuses one, and returns the length read.
func k8sReadLines(f *os.File, take func([]byte) bool) int64 {
	var n int64
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		b, err := r.ReadBytes('\n')
		if err != nil || !take(b) {
			return n
		}
		n += int64(len(b))
	}
}

func (j *k8sJournal) close() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.catchUpLocked(time.Now().UnixMilli())
	j.closeFiles()
}

func (j *k8sJournal) closeFiles() {
	for _, f := range []*os.File{j.idx, j.blob, j.met} {
		if f != nil {
			f.Close()
		}
	}
	j.idx, j.blob, j.met = nil, nil, nil
}

// k8sNewEntry is an entry with the object it leaves behind (nil for one that carries none).
type k8sNewEntry struct {
	k8sEntry
	raw json.RawMessage
}

// add writes entries and returns them numbered.
func (j *k8sJournal) add(in ...k8sNewEntry) []k8sEntry {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.addLocked(in)
}

func (j *k8sJournal) addLocked(in []k8sNewEntry) []k8sEntry {
	if len(in) == 0 || j.ro {
		return nil
	}
	if j.missed != nil {
		j.catchUpLocked(in[len(in)-1].T)
	}
	if j.missed != nil {
		// Still no room. Viewers are told, the recording gets it once there is.
		return j.missLocked(in)
	}
	out, err := j.writeLocked(in)
	if err != nil {
		j.failed = err
		return j.missLocked(in)
	}
	return out
}

// writeLocked numbers entries and puts them on disk and into the list, or changes nothing.
func (j *k8sJournal) writeLocked(in []k8sNewEntry) ([]k8sEntry, error) {
	var blob, idx bytes.Buffer
	out := make([]k8sEntry, 0, len(in))
	seq, last := j.seq, int64(0)
	if k := len(j.entries); k > 0 {
		last = j.entries[k-1].T
	}
	for _, n := range in {
		e := n.k8sEntry
		// Moments are found by halving, so time never runs backwards in here.
		e.T = max64(e.T, last)
		last = e.T
		seq++
		e.Seq = seq
		if len(n.raw) > 0 {
			at := blob.Len()
			z := k8sGzip.Get().(*gzip.Writer)
			z.Reset(&blob)
			z.Write(n.raw)
			z.Close()
			k8sGzip.Put(z)
			e.Off, e.Len = j.blobLen+int64(at), int64(blob.Len()-at)
		}
		b, err := json.Marshal(e)
		if err != nil {
			return nil, err
		}
		idx.Write(append(b, '\n'))
		out = append(out, e)
	}
	if j.blob != nil {
		// Objects first: an entry on disk must never point past them.
		if err := j.append(j.blob, j.blobLen, blob.Bytes()); err != nil {
			return nil, err
		}
		if err := j.append(j.idx, j.idxLen, idx.Bytes()); err != nil {
			j.blob.Truncate(j.blobLen)
			return nil, err
		}
	}
	j.seq = seq
	j.blobLen += int64(blob.Len())
	j.idxLen += int64(idx.Len())
	j.entries = append(j.entries, out...)
	return out, nil
}

// append writes b at the end of a file that is size long. What a full disk took of it is cut off
// again: everything later is found by its offset.
func (j *k8sJournal) append(f *os.File, size int64, b []byte) error {
	if len(b) == 0 {
		return nil
	}
	write := j.write
	if write == nil {
		write = (*os.File).Write
	}
	if _, err := write(f, b); err != nil {
		f.Truncate(size)
		return err
	}
	return nil
}

// ---------------------------------------------------------------- a disk that is full

// k8sMissed is what could not be written: of each object only where it ended up, so an hour
// without room does not fill the memory instead.
type k8sMissed struct {
	from  int64
	order []string
	by    map[string]k8sNewEntry
	n     int64
}

const k8sMissedMax = 5000

func (j *k8sJournal) missLocked(in []k8sNewEntry) []k8sEntry {
	if j.missed == nil {
		j.missed = &k8sMissed{from: in[0].T, by: map[string]k8sNewEntry{}}
	}
	ms := j.missed
	out := make([]k8sEntry, 0, len(in))
	for _, n := range in {
		j.seq++
		n.Seq = j.seq
		out = append(out, n.k8sEntry)
		key := n.UID
		switch n.Op {
		case jEvent:
			key = "event " + n.Event.UID
			if len(ms.order) > k8sMissedMax {
				continue
			}
		case jAdd, jMod, jBase, jDel:
		default: // a bookmark, a note, a gap: each its own
			ms.n++
			key = "line " + strconv.FormatInt(ms.n, 10)
		}
		was, had := ms.by[key]
		if !had {
			ms.order = append(ms.order, key)
		} else if was.Op == jAdd && n.Op == jMod {
			n.Op = jAdd // the recording has not seen it appear yet
		} else if n.Op == jMod && was.Op == jMod {
			n.Changes, n.WasTone = k8sJoinChanges(was.Changes, n.Changes), was.WasTone
			n.Quiet, n.Spec = n.Quiet && was.Quiet, n.Spec || was.Spec
		}
		ms.by[key] = n
	}
	return out
}

func k8sJoinChanges(a, b []k8sChange) []k8sChange {
	out := append([]k8sChange(nil), a...)
	at := map[string]int{}
	for i, c := range out {
		at[c.Key] = i
	}
	for _, c := range b {
		if i, had := at[c.Key]; had {
			out[i].To, out[i].Tone = c.To, c.Tone
		} else {
			out = append(out, c)
		}
	}
	return out
}

// catchUpLocked writes what was missed, after a line that says since when nothing was recorded.
func (j *k8sJournal) catchUpLocked(now int64) {
	ms := j.missed
	if ms == nil || j.blob == nil {
		return
	}
	in := []k8sNewEntry{{k8sEntry{T: ms.from, Op: jGap, Until: max64(now, ms.from), Text: "not recorded: the disk had no room"}, nil}}
	for _, key := range ms.order {
		n := ms.by[key]
		n.T = max64(now, ms.from)
		in = append(in, n)
	}
	if _, err := j.writeLocked(in); err != nil {
		j.failed = err
		return
	}
	j.missed, j.failed = nil, nil
}

var k8sGzip = sync.Pool{New: func() any { w, _ := gzip.NewWriterLevel(nil, gzip.BestSpeed); return w }}

// addSample keeps one reading of the metrics.
func (j *k8sJournal) addSample(s k8sMetrics) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.ro {
		return
	}
	s.Containers = nil
	b, err := json.Marshal(s)
	if err != nil {
		return
	}
	if n := len(j.samples); n > 0 && s.At.Before(j.samples[n-1].At) {
		return // the clock was set back; samples are found by halving
	}
	if j.met != nil {
		if err := j.append(j.met, j.metLen, append(b, '\n')); err != nil {
			j.failed = err
			return
		}
	}
	if j.missed == nil {
		j.failed = nil
	}
	j.metLen += int64(len(b) + 1)
	j.samples = append(j.samples, s)
}

// raw is the object an entry left behind.
func (j *k8sJournal) raw(e k8sEntry) (json.RawMessage, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.rawLocked(e)
}

func (j *k8sJournal) rawLocked(e k8sEntry) (json.RawMessage, error) {
	if e.Len == 0 || j.blob == nil {
		return nil, errors.New("the recording does not hold this object")
	}
	z, err := gzip.NewReader(io.NewSectionReader(j.blob, e.Off, e.Len))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(z)
}

func (j *k8sJournal) itemLocked(e k8sEntry) *k3dRawItem {
	if it := j.cache.get(e.Off); it != nil {
		return it
	}
	b, err := j.rawLocked(e)
	if err != nil {
		return nil
	}
	it := new(k3dRawItem)
	if json.Unmarshal(b, it) != nil {
		return nil
	}
	j.cache.put(e.Off, it)
	return it
}

// itemAt is one object as it was at t (ms), or nil when it was not there.
func (j *k8sJournal) itemAt(uid string, t int64) *k3dRawItem {
	j.mu.Lock()
	defer j.mu.Unlock()
	for i := j.after(t) - 1; i >= 0; i-- {
		if e := j.entries[i]; e.UID == uid {
			switch e.Op {
			case jDel:
				return nil
			case jAdd, jMod, jBase:
				return j.itemLocked(e)
			}
		}
	}
	return nil
}

// after is the index of the first entry later than t.
func (j *k8sJournal) after(t int64) int {
	return sort.Search(len(j.entries), func(i int) bool { return j.entries[i].T > t })
}

// between lists the entries with from <= T <= to; 0 leaves an end open.
func (j *k8sJournal) between(from, to int64) []k8sEntry {
	j.mu.Lock()
	defer j.mu.Unlock()
	a, b := 0, len(j.entries)
	if from > 0 {
		a = j.after(from - 1)
	}
	if to > 0 {
		b = j.after(to)
	}
	if b <= a {
		return nil
	}
	return append([]k8sEntry(nil), j.entries[a:b]...)
}

// span is the first and last moment the recording holds.
func (j *k8sJournal) span() (from, to int64) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(j.entries) == 0 {
		return 0, 0
	}
	return j.entries[0].T, j.entries[len(j.entries)-1].T
}

// k8sEventMemory is how long an event stays on a replayed board: what the API server keeps.
const k8sEventMemory = time.Hour

// k8sMetricsStale is how old a reading of the metrics may be and still be shown as now.
const k8sMetricsStale = 2 * time.Minute

// lastBefore is the entry that says how each object was after the first n entries, in order.
func (j *k8sJournal) lastBefore(n int) []int32 {
	for k := len(j.marks) - 1; k >= 0; k-- {
		if mk := j.marks[k]; mk.n > len(j.entries) || j.entries[mk.n-1].Seq != mk.seq {
			j.marks = j.marks[:k]
		}
	}
	for {
		at := 0
		if k := len(j.marks); k > 0 {
			at = j.marks[k-1].n
		}
		if at+k8sMarkEvery > n {
			break
		}
		at += k8sMarkEvery
		j.marks = append(j.marks, k8sJournalMark{at, j.entries[at-1].Seq, j.lastFrom(len(j.marks)-1, at)})
	}
	return j.lastFrom(sort.Search(len(j.marks), func(i int) bool { return j.marks[i].n > n })-1, n)
}

// lastFrom is lastBefore starting from a mark (-1: from the beginning).
func (j *k8sJournal) lastFrom(mark, n int) []int32 {
	var base []int32
	from := 0
	if mark >= 0 {
		base, from = j.marks[mark].last, j.marks[mark].n
	}
	over := map[string]int32{}
	for i := from; i < n; i++ {
		switch e := &j.entries[i]; e.Op {
		case jAdd, jMod, jBase:
			over[e.UID] = int32(i)
		case jDel:
			over[e.UID] = -1
		}
	}
	if len(over) == 0 && base != nil {
		return base
	}
	out := make([]int32, 0, len(base)+len(over))
	for _, i := range base {
		if _, newer := over[j.entries[i].UID]; !newer {
			out = append(out, i)
		}
	}
	k := len(out)
	for _, i := range over {
		if i >= 0 {
			out = append(out, i)
		}
	}
	added := out[k:]
	sort.Slice(added, func(a, b int) bool { return added[a] < added[b] })
	return out // the ones from the mark are all older
}

// eventsBefore is the last entry of each event still remembered at t, among the first n, in order.
func (j *k8sJournal) eventsBefore(n int, t int64) []int32 {
	oldest := t - k8sEventMemory.Milliseconds()
	seen := map[string]bool{}
	var out []int32
	for i := n - 1; i >= 0 && j.entries[i].T >= oldest; i-- {
		if e := &j.entries[i]; e.Op == jEvent && e.Event != nil && !seen[e.Event.UID] {
			seen[e.Event.UID] = true
			if e.seenAt() >= oldest {
				out = append(out, int32(i))
			}
		}
	}
	slices.Reverse(out)
	return out
}

// seenAt is when an event was read: the base of a trimmed recording holds older ones.
func (e *k8sEntry) seenAt() int64 {
	if e.Until > 0 {
		return e.Until
	}
	return e.T
}

// moment rebuilds the cluster as it was at t (ms).
func (j *k8sJournal) moment(t int64) *k8sMoment {
	j.mu.Lock()
	defer j.mu.Unlock()
	n := j.after(t)
	m := &k8sMoment{At: time.UnixMilli(t), Source: "recording", Recent: j.entries[:n:n]}
	last := j.lastBefore(n)
	m.Items = make([]k3dRawItem, 0, len(last))
	size := 0
	for _, i := range last {
		if it := j.itemLocked(j.entries[i]); it != nil {
			m.Items = append(m.Items, *it)
			size += len(it.Raw)
		}
	}
	j.cache.board = size
	for _, i := range j.eventsBefore(n, t) {
		e := *j.entries[i].Event
		e.seen = j.entries[i].seenAt()
		m.Events = append(m.Events, e)
	}
	k8sSortEvents(m.Events)
	m.MetricHistory = j.samplesTo(m.At)
	if h := m.MetricHistory; len(h) > 0 && m.At.Sub(h[len(h)-1].At) <= k8sMetricsStale {
		m.Metrics = &h[len(h)-1]
	}
	return m
}

// samplesTo is the metric samples up to t, oldest first.
func (j *k8sJournal) samplesTo(t time.Time) []k8sMetrics {
	n := sort.Search(len(j.samples), func(i int) bool { return j.samples[i].At.After(t) })
	return j.samples[:n:n]
}

func (j *k8sJournal) history() []k8sMetrics {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.samples[:len(j.samples):len(j.samples)]
}

// trouble is why the last write did not work, nil once one has.
func (j *k8sJournal) trouble() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.failed
}

// limits is how much is kept, in bytes and back in time.
func (j *k8sJournal) limits() (int64, time.Duration) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.maxSize, j.maxAge
}

func (j *k8sJournal) size() int64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.blobLen + j.idxLen + j.metLen
}

// trim drops what is past the limits. The objects still there at the cut stay, as the base the
// rest is drawn on. It waits until a fifth is over, so it does not rewrite the files all the time.
func (j *k8sJournal) trim(now time.Time) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.catchUpLocked(now.UnixMilli())
	if j.ro || j.blob == nil || len(j.entries) == 0 {
		return nil
	}
	cut := int64(0)
	if j.maxAge > 0 && now.UnixMilli()-j.entries[0].T > j.maxAge.Milliseconds()*6/5 {
		cut = now.Add(-j.maxAge).UnixMilli()
	}
	if j.maxSize > 0 && j.blobLen+j.idxLen+j.metLen > j.maxSize*6/5 {
		cut = max64(cut, j.sizeCut())
	}
	if cut <= j.entries[0].T {
		return nil
	}
	return j.cutLocked(j.dir, cut, 0)
}

// sizeCut is the earliest moment from which on the recording is four fifths of its limit. The
// base takes room too: a cluster whose objects alone are near the limit gets twice their size, or
// every trim would leave it without a past.
func (j *k8sJournal) sizeCut() int64 {
	line := j.idxLen/int64(len(j.entries)) + 1
	sample := int64(0)
	if n := len(j.samples); n > 0 {
		sample = j.metLen / int64(n)
	}
	rest, base := int64(0), int64(0)
	live := map[string]int64{}
	put := func(e *k8sEntry) {
		switch e.Op {
		case jAdd, jMod, jBase:
			base += e.Len + line - live[e.UID]
			live[e.UID] = e.Len + line
		case jDel:
			base -= live[e.UID]
			delete(live, e.UID)
		}
	}
	for i := range j.entries {
		rest += j.entries[i].Len + line
		put(&j.entries[i])
	}
	want := j.maxSize * 4 / 5
	if limit := 2 * base; limit > j.maxSize {
		if want = limit * 4 / 5; j.blobLen+j.idxLen+j.metLen <= limit*6/5 {
			return 0
		}
	}
	base = 0
	clear(live)
	cut, k := int64(0), 0
	for i := range j.entries {
		e := &j.entries[i]
		if i > 0 && e.T > j.entries[i-1].T {
			for k < len(j.samples) && j.samples[k].At.UnixMilli() < e.T {
				k++
			}
			cut = e.T
			if base+rest+sample*int64(len(j.samples)-k) <= want {
				break
			}
		}
		rest -= e.Len + line
		put(e)
	}
	return cut
}

// k8sCutDone is there while a finished copy takes the place of the files: a crash in the middle
// would leave a journal beside another one's objects. Opening finishes what it finds begun.
const k8sCutDone = "cut.done"

var k8sJournalFiles = []string{"objects.bin", "metrics.jsonl", "journal.jsonl"}

func k8sFinishCut(dir string) {
	mark := filepath.Join(dir, k8sCutDone)
	_, err := os.Stat(mark)
	for _, f := range k8sJournalFiles {
		if name := filepath.Join(dir, f); err == nil {
			os.Rename(name+".new", name)
		} else {
			os.Remove(name + ".new")
		}
	}
	os.Remove(mark)
}

// cutLocked rewrites the recording into dir with what happened from cut to end (0: all of it).
// Into its own folder it replaces what is there; elsewhere it makes a copy.
func (j *k8sJournal) cutLocked(dir string, cut, end int64) (err error) {
	if j.blob == nil {
		return errors.New("the recording was closed; try again")
	}
	n, stop := j.after(cut-1), len(j.entries)
	if end > 0 {
		stop = j.after(end)
	}
	n = min(n, stop)
	base := append(append([]int32(nil), j.lastBefore(n)...), j.eventsBefore(n, cut)...)
	slices.Sort(base)
	out := &k8sJournal{dir: dir, maxAge: 0, maxSize: 0}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := func(name string) (*os.File, error) {
		return os.OpenFile(filepath.Join(dir, name+".new"), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	}
	done := false
	defer func() {
		out.closeFiles()
		if !done {
			for _, f := range k8sJournalFiles {
				os.Remove(filepath.Join(dir, f+".new"))
			}
		}
	}()
	if out.idx, err = tmp("journal.jsonl"); err != nil {
		return err
	}
	if out.blob, err = tmp("objects.bin"); err != nil {
		return err
	}
	if out.met, err = tmp("metrics.jsonl"); err != nil {
		return err
	}
	inside := func(t int64) bool { return t >= cut && (end <= 0 || t <= end) }
	objects := bufio.NewWriterSize(out.blob, 1<<20)
	copyOne := func(i int, asBase bool) error {
		e := j.entries[i]
		if e.Len > 0 {
			if _, err := io.Copy(objects, io.NewSectionReader(j.blob, e.Off, e.Len)); err != nil {
				return err
			}
			e.Off = out.blobLen
			out.blobLen += e.Len
		}
		switch {
		case asBase && e.Op == jEvent:
			e.Until, e.T, e.Quiet = e.seenAt(), cut, true
		case asBase:
			e = k8sEntry{Seq: e.Seq, T: cut, Op: jBase, UID: e.UID, Kind: e.Kind, Namespace: e.Namespace, Name: e.Name, Tone: e.Tone, Off: e.Off, Len: e.Len}
		}
		out.entries = append(out.entries, e)
		return nil
	}
	for _, i := range base {
		if err := copyOne(int(i), true); err != nil {
			return err
		}
	}
	for i := 0; i < stop; i++ {
		if e := j.entries[i]; i < n {
			// Time that was not watched is still a gap when the cut falls inside it.
			if e.Op == jGap && e.Until > cut {
				e.T = cut
				if end > 0 {
					e.Until = min64(e.Until, end)
				}
				out.entries = append(out.entries, e)
			}
			continue
		} else if e.saysMoment() && (dir != j.dir || !inside(e.moment())) {
			continue
		}
		if err := copyOne(i, false); err != nil {
			return err
		}
		if e := &out.entries[len(out.entries)-1]; e.Op == jGap && end > 0 {
			e.Until = min64(e.Until, end)
		}
	}
	if err := objects.Flush(); err != nil {
		return err
	}
	if dir != j.dir {
		// In a copy a bookmark stands at the moment it is about, whenever it was written.
		for _, e := range j.entries {
			if e.saysMoment() && inside(e.moment()) {
				e.T, e.Until = e.moment(), 0
				out.entries = append(out.entries, e)
			}
		}
		sort.SliceStable(out.entries, func(a, b int) bool { return out.entries[a].T < out.entries[b].T })
	}
	w := bufio.NewWriter(out.idx)
	for _, e := range out.entries {
		b, _ := json.Marshal(e)
		w.Write(append(b, '\n'))
		out.idxLen += int64(len(b) + 1)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	w = bufio.NewWriter(out.met)
	for _, s := range j.samples {
		if t := s.At.UnixMilli(); t < cut || (end > 0 && t > end) {
			continue
		}
		b, _ := json.Marshal(s)
		w.Write(append(b, '\n'))
		out.metLen += int64(len(b) + 1)
		out.samples = append(out.samples, s)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	for _, f := range []*os.File{out.blob, out.met, out.idx} {
		if err := f.Sync(); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(dir, k8sCutDone), nil, 0o600); err != nil {
		return err
	}
	done = true
	if dir == j.dir {
		j.closeFiles() // Windows does not replace a file that is open
	}
	out.closeFiles()
	k8sFinishCut(dir)
	if dir != j.dir {
		return nil
	}
	for name, f := range map[string]**os.File{"journal.jsonl": &out.idx, "objects.bin": &out.blob, "metrics.jsonl": &out.met} {
		if *f, err = os.OpenFile(filepath.Join(dir, name), os.O_RDWR|os.O_APPEND, 0o600); err != nil {
			j.failed = err
			return err
		}
	}
	j.idx, j.blob, j.met = out.idx, out.blob, out.met
	out.idx, out.blob, out.met = nil, nil, nil
	j.entries, j.samples, j.blobLen, j.idxLen, j.metLen = out.entries, out.samples, out.blobLen, out.idxLen, out.metLen
	j.cache.clear()
	j.marks = nil
	return nil
}

// saysMoment is true for the lines people and DBCanvas write: they are about a moment.
func (e *k8sEntry) saysMoment() bool { return e.Op == jBookmark || e.Op == jNote || e.Op == jMark }

// moment is the time an entry is about.
func (e *k8sEntry) moment() int64 {
	if e.saysMoment() && e.Until > 0 {
		return e.Until
	}
	return e.T
}

// rewriteLocked replaces the lines of the journal; the objects stay where they are. The list is
// always a new one: boards that are being built hold on to the old.
func (j *k8sJournal) rewriteLocked(entries []k8sEntry) error {
	if j.idx == nil {
		return errors.New("the recording was closed; try again")
	}
	name := filepath.Join(j.dir, "journal.jsonl")
	f, err := os.OpenFile(name+".new", os.O_RDWR|os.O_CREATE|os.O_TRUNC|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	var n int64
	w := bufio.NewWriter(f)
	for _, e := range entries {
		b, _ := json.Marshal(e)
		w.Write(append(b, '\n'))
		n += int64(len(b) + 1)
	}
	if err = w.Flush(); err == nil {
		err = f.Sync()
	}
	f.Close()
	if err == nil {
		j.idx.Close() // Windows does not replace a file that is open
		if err = os.Rename(name+".new", name); err == nil {
			j.idxLen, j.entries = n, entries
		}
		var again error
		if j.idx, again = os.OpenFile(name, os.O_RDWR|os.O_APPEND, 0o600); err == nil {
			err = again
		}
	}
	os.Remove(name + ".new")
	return err
}

// insert puts a bookmark or a note into a recording that is no longer growing, at its moment.
func (j *k8sJournal) insert(e k8sEntry) (k8sEntry, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(j.entries) == 0 {
		return e, errors.New("the recording is empty")
	}
	e.T, e.Until = max64(e.moment(), j.entries[0].T), 0
	if last := j.entries[len(j.entries)-1].T; e.T > last {
		e.T = last
	}
	e.Seq = j.seq + 1
	i := j.after(e.T)
	list := make([]k8sEntry, 0, len(j.entries)+1)
	list = append(append(append(list, j.entries[:i]...), e), j.entries[i:]...)
	if err := j.rewriteLocked(list); err != nil {
		return e, err
	}
	j.seq = e.Seq
	return e, nil
}

var (
	errK8sNoEntry   = errors.New("no such line in the journal")
	errK8sNotAWrite = errors.New("only bookmarks and notes can be deleted; the changes are what happened")
)

// remove takes a bookmark or a note out.
func (j *k8sJournal) remove(seq int64) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	for i := range j.entries {
		if e := &j.entries[i]; e.Seq == seq {
			if e.Op != jBookmark && e.Op != jNote {
				return errK8sNotAWrite
			}
			list := make([]k8sEntry, 0, len(j.entries))
			return j.rewriteLocked(append(append(list, j.entries[:i]...), j.entries[i+1:]...))
		}
	}
	return errK8sNoEntry
}

// decoded is the object an entry left behind, nil when it holds none.
func (j *k8sJournal) decoded(e k8sEntry) *k3dRawItem {
	if e.Len == 0 {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.itemLocked(e)
}

// copyTo writes the part between from and to (ms, 0 open) as a recording of its own in dir.
func (j *k8sJournal) copyTo(dir string, from, to int64) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(j.entries) == 0 {
		return errors.New("nothing is recorded yet")
	}
	if from <= 0 || from < j.entries[0].T {
		from = j.entries[0].T
	}
	return j.cutLocked(dir, from, to)
}

// ---------------------------------------------------------------- what changed

// k8sCompareDoc is an object without what changes by itself: versions, heartbeats, renewals.
func k8sCompareDoc(raw json.RawMessage) map[string]any {
	var d map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&d) != nil {
		return nil
	}
	if meta, ok := d["metadata"].(map[string]any); ok {
		delete(meta, "resourceVersion")
		delete(meta, "managedFields")
		delete(meta, "generation")
		if ann, ok := meta["annotations"].(map[string]any); ok {
			delete(ann, "control-plane.alpha.kubernetes.io/leader")
			delete(ann, "endpoints.kubernetes.io/last-change-trigger-time")
			if len(ann) == 0 {
				delete(meta, "annotations")
			}
		}
	}
	if d["kind"] == "Lease" {
		if s, ok := d["spec"].(map[string]any); ok {
			delete(s, "renewTime")
		}
	}
	if st, ok := d["status"].(map[string]any); ok {
		if cs, ok := st["conditions"].([]any); ok {
			for _, c := range cs {
				if m, ok := c.(map[string]any); ok {
					for _, k := range []string{"lastHeartbeatTime", "lastProbeTime", "lastUpdateTime"} {
						delete(m, k)
					}
				}
			}
		}
	}
	return d
}

// k8sFlatten lists a document's values by path: spec.replicas, spec.containers[0].image. List
// items with a name go by it, so a container added in front does not look like all of them changing.
func k8sFlatten(path string, v any, out map[string]string) {
	switch t := v.(type) {
	case map[string]any:
		if len(t) == 0 {
			out[path] = "{}"
		}
		for k, x := range t {
			p := k
			if strings.ContainsAny(k, "./") {
				p = "[" + k + "]"
			} else if path != "" {
				p = "." + k
			}
			k8sFlatten(path+p, x, out)
		}
	case []any:
		if len(t) == 0 {
			out[path] = "[]"
		}
		seen := map[string]bool{}
		for i, x := range t {
			key := strconv.Itoa(i)
			if m, ok := x.(map[string]any); ok {
				for _, id := range []string{"name", "type"} {
					if n, ok := m[id].(string); ok && n != "" && !seen[n] {
						key, seen[n] = n, true
						break
					}
				}
			}
			k8sFlatten(path+"["+key+"]", x, out)
		}
	case nil:
	case string:
		out[path] = t
	default:
		b, _ := json.Marshal(t)
		out[path] = string(b)
	}
}

func k8sPathDiff(prefix string, a, b any, cap int) (out []k8sChange) {
	fa, fb := map[string]string{}, map[string]string{}
	k8sFlatten(prefix, a, fa)
	k8sFlatten(prefix, b, fb)
	var keys []string
	for k, v := range fb {
		if fa[k] != v {
			keys = append(keys, k)
		}
	}
	for k := range fa {
		if _, ok := fb[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for i, k := range keys {
		if i == cap {
			out = append(out, k8sChange{Key: fmt.Sprintf("and %d more", len(keys)-cap)})
			break
		}
		out = append(out, k8sChange{Key: k, From: k8sShort(fa[k]), To: k8sShort(fb[k])})
	}
	return out
}

func k8sShort(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return s
}

// k8sChangesOf compares an object with what it was. ok is false when only heartbeats moved, which
// is not a change worth a line.
func k8sChangesOf(was, now *k3dRawItem) (e k8sEntry, ok bool) {
	e = k8sEntry{Op: jMod, UID: k8sUID(now), Kind: now.Kind, Namespace: now.Metadata.Namespace, Name: now.Metadata.Name}
	a, b := k8sCompareDoc(was.Raw), k8sCompareDoc(now.Raw)
	renewed := k8sSecretRenewed(was, now)
	if reflect.DeepEqual(a, b) && !renewed {
		return e, false
	}
	oa, ob := k3dStateOf(*was), k3dStateOf(*now)
	e.Tone, e.WasTone = ob.Tone, oa.Tone
	before := map[string]string{}
	for _, p := range oa.Props {
		before[p.Key] = p.Value
	}
	for _, p := range ob.Props {
		if v, had := before[p.Key]; !had || v != p.Value {
			e.Changes = append(e.Changes, k8sChange{Key: p.Key, From: k8sShort(v), To: k8sShort(p.Value), Tone: p.Tone})
		}
		delete(before, p.Key)
	}
	for _, p := range oa.Props {
		if v, left := before[p.Key]; left {
			e.Changes = append(e.Changes, k8sChange{Key: p.Key, From: k8sShort(v)})
		}
	}
	// A drain, a lost node and preemption say so on the pod; nothing else tells them from a plain delete.
	if now.Kind == "Pod" {
		if why := k8sDisruption(now); why != "" && k8sDisruption(was) == "" {
			e.Changes = append(e.Changes, k8sChange{Key: "Disruption", To: why})
		}
	}
	if spec := k8sPathDiff("spec", a["spec"], b["spec"], 12); len(spec) > 0 {
		e.Spec = true
		e.Changes = append(e.Changes, spec...)
	}
	for _, k := range []string{"data", "binaryData", "endpoints", "provisioner", "parameters"} {
		e.Changes = append(e.Changes, k8sPathDiff(k, a[k], b[k], 8)...)
	}
	ma, _ := a["metadata"].(map[string]any)
	mb, _ := b["metadata"].(map[string]any)
	for _, k := range []string{"labels", "annotations", "finalizers"} {
		e.Changes = append(e.Changes, k8sPathDiff(k, ma[k], mb[k], 6)...)
	}
	if renewed {
		e.Changes = append(e.Changes, k8sChange{Key: "data", From: "other values", To: "new values"})
	}
	if now.Kind == "Secret" && len(e.Changes) == 0 {
		return e, false
	}
	if len(e.Changes) == 0 {
		// Status fields the card has no row for: counters, times. Kept, folded.
		e.Quiet = true
		e.Changes = k8sPathDiff("status", a["status"], b["status"], 8)
		if len(e.Changes) == 0 {
			return e, false
		}
	}
	if !e.Spec && e.Tone == e.WasTone && !slices.ContainsFunc(e.Changes, func(c k8sChange) bool { return !c.counts() }) {
		e.Quiet = true
	}
	return e, true
}

var k8sCounter = regexp.MustCompile(`(?i)(lsn|gtid|bytes|count|attempts|retries|uptime|seconds|timestamp|generation|xid|opcount)$`)

// counts is true for a value that moves by itself: a time that became a later one, a counter.
func (c k8sChange) counts() bool {
	if c.From == "" || c.To == "" {
		return false
	}
	if k8sCounter.MatchString(c.Key) {
		return true
	}
	_, a := time.Parse(time.RFC3339, c.From)
	_, b := time.Parse(time.RFC3339, c.To)
	return a == nil && b == nil
}

// k8sWrittenBy names the field manager whose write made the difference.
// Kubernetes keeps those times to the second, so two writes in one second look like one: then it is
// the newest writer, if it wrote just now. Being deleted is nobody's write.
func k8sWrittenBy(was, now *k3dRawItem, at time.Time) string {
	type mf struct{ Manager, Operation, Subresource, Time string }
	read := func(it *k3dRawItem) []mf {
		var d struct {
			Metadata struct {
				ManagedFields []mf `json:"managedFields"`
			} `json:"metadata"`
		}
		if it != nil {
			json.Unmarshal(it.Raw, &d)
		}
		return d.Metadata.ManagedFields
	}
	had := map[mf]bool{}
	for _, f := range read(was) {
		had[f] = true
	}
	best, newest := mf{}, mf{}
	for _, f := range read(now) {
		if !had[f] && f.Time >= best.Time {
			best = f
		}
		if f.Time >= newest.Time {
			newest = f
		}
	}
	if best.Manager == "" && (was == nil || was.Metadata.DeletionTimestamp == now.Metadata.DeletionTimestamp) {
		if t, err := time.Parse(time.RFC3339, newest.Time); err == nil && at.Sub(t) < 3*time.Second {
			return newest.Manager
		}
	}
	return best.Manager
}
