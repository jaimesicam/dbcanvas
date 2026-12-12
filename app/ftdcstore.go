package main

// The FTDC capture store: decode once, read any window.
//
// ftdcParse turns a diagnostic.data directory into one int64 per metric per sample, all in
// memory. Measured on an 8.3 replica-set member: 23 minutes is 1,392 samples of 7,224
// metrics and costs 104 MB and a second; a day is therefore 6.5 GB and a minute, and the
// 200,000-sample ceiling that protects the process is reached at fifteen gigabytes. The
// page built on it then drew every nth point of what it had, which is how a two-second
// stall disappears from a chart of the day it happened in.
//
// The store keeps the files as they were and adds one thing beside them: for every chunk
// (about five minutes), one row holding, for each metric that ever moved, its minimum,
// maximum, last value, sum, largest single rise and fall, and how many samples carried it.
// Memory in use while building is one chunk. A long window is read from those rows — a
// week is two thousand of them — and a short one by decoding just its chunks, and only the
// metrics asked for, straight from the files. Nothing is ever every-nth-pointed: a dip to
// zero for two seconds is in the minimum of whatever bucket it fell in.
//
// Three things the old decoder got wrong are fixed here rather than papered over later:
//
//   - A metric that does not exist yet is ABSENT, not zero. A member that has not joined,
//     a collection not created, a histogram bucket never used: each of those was a column
//     left-padded with zeros, and a zero that then becomes 7 is a spike nobody caused.
//   - The parameters (type 2 documents) are read. The old decoder skipped them.
//   - Chunks whose reference document holds a Decimal128 are no longer refused.

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/binary"
	"encoding/gob"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/bsontype"
	"go.mongodb.org/mongo-driver/bson/primitive"
)

// fsVersion is the store's format and decoder version. A capture written by another
// version is rebuilt from its files, so a decoder fix is never hidden by an old index.
const fsVersion = 3

// fsRecSize is one metric's record in a chunk row: min, max, last (int64), sum (float64),
// largest rise and largest fall between consecutive samples (int64), samples present.
const fsRecSize = 52

// fsMetric is one metric of a capture, with what was learnt about it while reading.
type fsMetric struct {
	Name string
	// Type is the BSON type it arrived as: a date and a counter are both int64 on the
	// wire, and only this tells them apart.
	Type byte
	// EID is its column in the chunk rows, or -1 while it has never changed.
	EID   int32
	First int64
	Last  int64
	Min   int64
	Max   int64
	// Rose and Fell are whether any sample was above or below the one before it.
	Rose, Fell bool
	Chunks     int32
	Samples    int64
	// FirstT and LastT bound when it was present, epoch seconds.
	FirstT, LastT float64
}

// Metric classes. They decide how a metric is drawn (a counter as its rate) and compared.
const (
	fsClassConst   = "constant"
	fsClassCounter = "counter"
	fsClassGauge   = "gauge"
	fsClassTime    = "time"
	fsClassFlag    = "flag"
)

// class is how the metric behaved over the capture.
func (m *fsMetric) class() string {
	switch {
	case bsontype.Type(m.Type) == bson.TypeDateTime || bsontype.Type(m.Type) == bson.TypeTimestamp:
		return fsClassTime
	case m.EID < 0:
		return fsClassConst
	case bsontype.Type(m.Type) == bson.TypeBoolean:
		return fsClassFlag
	case fsGaugeByName(m.Name):
		return fsClassGauge
	case m.Rose && !m.Fell:
		return fsClassCounter
	case m.Rose && fsCounterByName(m.Name):
		// A counter that restarted from zero is still a counter.
		return fsClassCounter
	}
	return fsClassGauge
}

// fsGaugeWords mark a level rather than a running total. A capture of twenty minutes in
// which connections only ever rose would otherwise call them a counter and chart
// "connections per second".
var fsGaugeWords = []string{
	"current", "available", "resident", "virtual", "active", "maximum", "inCache", "in the cache",
	"tracked dirty", "totalTickets", "numTickets", ".out", "queue", "Queue", "percent", "ratio",
	"state", "State", "health", "uptime", "MemTotal", "MemFree", "MemAvailable", "Cached", "Buffers",
	"_kb", "Kb", "size", "Size", "open ", "pinned", "lag", "Lag", "limit", "Limit", "threads",
	"capacity", "free", "Free", "mapped", "allocated", "inUse", "numMembers", "configVersion",
	"term", "priority", "votes", "storageSize", "count", "nindexes", "avgObjSize", "run_queue",
	"procs_", "pingMs", "PingTime", "PoolSize", "inProgress", "InProgress", "retention",
	"concurrentTransactions", "Concurrent", "target", "trigger", "oldest", "pressure.cpu.some.avg",
}

// fsCountWords win over fsGaugeWords: they contain one of its words and are totals.
var fsCountWords = []string{
	"totalCreated", "totalTime", "TotalTime", "Total", "total_", "opcounters", "numRequests",
	"bytesIn", "bytesOut", "physicalBytes", "Micros", "Millis", "serverStatus.metrics.commands.",
	"histogram.", ".ops", "latency", "ctxt", "interrupts", "started", "committed", "aborted",
	"checkpoints", "evicted", "eviction", "read into", "written from", "requested", "acquire",
	"release", "pages read", "pages written", "rolled back", "scanned", "returned", "inserted",
	"updated", "deleted", "killed", "timedOut", "created", "refused", "rejected", "failed",
	"systemMetrics.cpu.", "systemMetrics.disks.", "netstat", "vmstat.pg", "vmstat.pswp",
	"asserts.", "heartbeat", "called", "successful", "Num", "numYields", "conflicts", "retries",
}

// fsGaugeExact are levels whose names would otherwise read as totals.
var fsGaugeExact = []string{"procs_running", "procs_blocked", "num_logical_cores", "num_cpus", "io_in_progress", ".processing", "queueLength", "activeClients", "currentQueue"}

func fsGaugeByName(name string) bool {
	for _, w := range fsGaugeExact {
		if strings.Contains(name, w) {
			return true
		}
	}
	for _, w := range fsCountWords {
		if strings.Contains(name, w) {
			return false
		}
	}
	for _, w := range fsGaugeWords {
		if strings.Contains(name, w) {
			return true
		}
	}
	return false
}

// fsCounterByName recognises the cumulative families whose only falls are restarts.
func fsCounterByName(name string) bool {
	for _, p := range []string{
		"serverStatus.opcounters", "serverStatus.opcountersRepl", "serverStatus.network.bytes",
		"serverStatus.network.numRequests", "serverStatus.metrics.document.", "serverStatus.asserts.",
		"serverStatus.metrics.queryExecutor.", "serverStatus.opLatencies.", "systemMetrics.cpu.",
		"systemMetrics.disks.", "serverStatus.connections.totalCreated", "serverStatus.metrics.commands.",
	} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// fsChunk is one type-1 document: where it is, what it spans, and where its row is.
type fsChunk struct {
	File   int32
	Off    int64
	Len    int32
	T0, T1 float64 // first sample's start, last sample's end; epoch seconds
	N      int32
	Schema int32
	Width  int32 // metrics in its row
	LOff   int64
}

// fsFile is one file of the capture as it sits in raw/.
type fsFile struct {
	Name string
	Size int64
}

// fsParam is one server parameter as a type-2 document recorded it.
type fsParam struct {
	T     float64
	Name  string
	Value string
	// Prev is set when this is a change rather than the first reading.
	Prev    string
	Changed bool
}

// fsCapture is one process's diagnostic data, indexed.
type fsCapture struct {
	Version int
	ID      string
	Label   string
	Source  string // "upload", or "node:<stack>:<node>"
	Created time.Time
	Files   []fsFile
	Chunks  []fsChunk
	// Schemas map a chunk's metric positions to capture-wide metric ids; -1 is a position
	// that is not kept (a wrapped duplicate of a key that also exists unwrapped).
	Schemas [][]int32
	Metrics []fsMetric
	Meta    map[string]string
	// Headers are the times a type-0 document was written: each is a mongod start (or a
	// file rotation, which repeats the header).
	Headers []float64
	Params  []fsParam
	Skipped int
	Samples int64
	Bytes   int64

	dir    string
	byName map[string]int32
	eids   []int32 // row column → metric id
	mu     sync.Mutex
	level  *os.File
	raw    map[int32]*os.File
	anat   *fdAnatomy
}

// ---------------------------------------------------------------------------------------
// BSON, read for values only.

// fsWalk appends the metric values of a BSON document in FTDC's order and returns a hash
// of its structure (every key and type, in order). Two reference documents with the same
// hash have the same metrics in the same positions, which is what lets all but the first
// chunk of a schema skip building seven thousand dotted key strings.
func fsWalk(doc []byte, vals []int64, h uint64) ([]int64, uint64, bool) {
	if len(doc) < 5 {
		return vals, h, false
	}
	n := int(int32(binary.LittleEndian.Uint32(doc)))
	if n < 5 || n > len(doc) {
		return vals, h, false
	}
	p := 4
	end := n - 1
	for p < end {
		typ := doc[p]
		p++
		k := p
		for p < end && doc[p] != 0 {
			p++
		}
		if p >= end {
			return vals, h, false
		}
		for _, c := range doc[k:p] {
			h = (h ^ uint64(c)) * 1099511628211
		}
		h = (h ^ uint64(typ) ^ 0xff00) * 1099511628211
		p++
		rem := end - p
		switch bsontype.Type(typ) {
		case bson.TypeDouble:
			if rem < 8 {
				return vals, h, false
			}
			f := math.Float64frombits(binary.LittleEndian.Uint64(doc[p:]))
			if math.IsNaN(f) || math.IsInf(f, 0) {
				f = 0
			}
			vals = append(vals, int64(f))
			p += 8
		case bson.TypeInt64, bson.TypeDateTime:
			if rem < 8 {
				return vals, h, false
			}
			vals = append(vals, int64(binary.LittleEndian.Uint64(doc[p:])))
			p += 8
		case bson.TypeTimestamp:
			if rem < 8 {
				return vals, h, false
			}
			inc := binary.LittleEndian.Uint32(doc[p:])
			t := binary.LittleEndian.Uint32(doc[p+4:])
			vals = append(vals, int64(t), int64(inc))
			p += 8
		case bson.TypeInt32:
			if rem < 4 {
				return vals, h, false
			}
			vals = append(vals, int64(int32(binary.LittleEndian.Uint32(doc[p:]))))
			p += 4
		case bson.TypeBoolean:
			if rem < 1 {
				return vals, h, false
			}
			vals = append(vals, int64(doc[p]))
			p++
		case bson.TypeDecimal128:
			if rem < 16 {
				return vals, h, false
			}
			lo := binary.LittleEndian.Uint64(doc[p:])
			hi := binary.LittleEndian.Uint64(doc[p+8:])
			vals = append(vals, fsDecimal(hi, lo))
			p += 16
		case bson.TypeEmbeddedDocument, bson.TypeArray:
			if rem < 5 {
				return vals, h, false
			}
			l := int(int32(binary.LittleEndian.Uint32(doc[p:])))
			if l < 5 || l > rem {
				return vals, h, false
			}
			var ok bool
			h = (h ^ 0x7b) * 1099511628211
			vals, h, ok = fsWalk(doc[p:p+l], vals, h)
			if !ok {
				return vals, h, false
			}
			h = (h ^ 0x7d) * 1099511628211
			p += l
		case bson.TypeString, bson.TypeJavaScript, bson.TypeSymbol:
			if rem < 4 {
				return vals, h, false
			}
			p += 4 + int(int32(binary.LittleEndian.Uint32(doc[p:])))
		case bson.TypeBinary:
			if rem < 5 {
				return vals, h, false
			}
			p += 5 + int(int32(binary.LittleEndian.Uint32(doc[p:])))
		case bson.TypeObjectID:
			p += 12
		case bson.TypeNull, bson.TypeUndefined, bson.TypeMinKey, bson.TypeMaxKey:
		case bson.TypeRegex:
			for i := 0; i < 2; i++ {
				for p < end && doc[p] != 0 {
					p++
				}
				p++
			}
		case bson.TypeDBPointer:
			if rem < 4 {
				return vals, h, false
			}
			p += 4 + int(int32(binary.LittleEndian.Uint32(doc[p:]))) + 12
		case bson.TypeCodeWithScope:
			if rem < 4 {
				return vals, h, false
			}
			p += int(int32(binary.LittleEndian.Uint32(doc[p:])))
		default:
			return vals, h, false
		}
		if p > end {
			return vals, h, false
		}
	}
	return vals, h, true
}

// fsDecimal reads a Decimal128 the way mongod stores it in FTDC: as a whole number.
func fsDecimal(hi, lo uint64) int64 {
	d := primitive.NewDecimal128(hi, lo)
	f, err := strconv.ParseFloat(d.String(), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return int64(f)
}

// fsKeys is fsWalk's counterpart that names the metrics: dotted paths and BSON types, in
// the same order. It runs once per schema.
func fsKeys(doc bson.Raw) ([]string, []byte) {
	var keys []string
	var types []byte
	var walk func(prefix string, raw bson.Raw)
	walk = func(prefix string, raw bson.Raw) {
		elems, err := raw.Elements()
		if err != nil {
			return
		}
		for _, e := range elems {
			key := e.Key()
			if prefix != "" {
				key = prefix + "." + key
			}
			v := e.Value()
			switch v.Type {
			case bson.TypeEmbeddedDocument:
				walk(key, v.Document())
			case bson.TypeArray:
				walk(key, bson.Raw(v.Array()))
			case bson.TypeBoolean, bson.TypeInt32, bson.TypeInt64, bson.TypeDouble, bson.TypeDateTime, bson.TypeDecimal128:
				keys, types = append(keys, key), append(types, byte(v.Type))
			case bson.TypeTimestamp:
				keys = append(keys, key, key+".inc")
				types = append(types, byte(v.Type), byte(bson.TypeInt32))
			}
		}
	}
	walk("", doc)
	return keys, types
}

// fsInflate returns a chunk's reference document and its delta stream.
func fsInflate(doc []byte, buf *bytes.Buffer) (ref []byte, deltas []byte, nMetrics, nDeltas int, err error) {
	_, data, ok := bson.Raw(doc).Lookup("data").BinaryOK()
	if !ok || len(data) < 4 {
		return nil, nil, 0, 0, fmt.Errorf("chunk has no data")
	}
	want := int(binary.LittleEndian.Uint32(data[:4]))
	zr, err := zlib.NewReader(bytes.NewReader(data[4:]))
	if err != nil {
		return nil, nil, 0, 0, fmt.Errorf("chunk is not zlib: %w", err)
	}
	defer zr.Close()
	buf.Reset()
	buf.Grow(want + 1)
	if _, err := io.Copy(buf, io.LimitReader(zr, int64(want)+1)); err != nil {
		return nil, nil, 0, 0, fmt.Errorf("inflate: %w", err)
	}
	b := buf.Bytes()
	if len(b) < 4 {
		return nil, nil, 0, 0, fmt.Errorf("chunk too short")
	}
	refLen := int(int32(binary.LittleEndian.Uint32(b)))
	if refLen < 5 || refLen+8 > len(b) {
		return nil, nil, 0, 0, fmt.Errorf("reference document length %d out of range", refLen)
	}
	rest := b[refLen:]
	nMetrics = int(binary.LittleEndian.Uint32(rest[0:4]))
	nDeltas = int(binary.LittleEndian.Uint32(rest[4:8]))
	return b[:refLen], rest[8:], nMetrics, nDeltas, nil
}

// fsWalkDeltas decodes a chunk's delta stream. moved is called for every metric that
// changed inside the chunk, with its values at samples 1..nDeltas in scratch; a metric it
// is not called for held its reference value throughout. That is most of them — on the
// measured captures four in five never change — and a run of zeros that covers a whole
// column is skipped without touching the column.
func fsWalkDeltas(stream []byte, ref []int64, nDeltas int, scratch []int64, moved func(m int, vals []int64)) error {
	pos := 0
	zeros := 0
	for m := range ref {
		if zeros >= nDeltas {
			zeros -= nDeltas
			continue
		}
		cur := ref[m]
		any := false
		for s := 0; s < nDeltas; s++ {
			if zeros > 0 {
				zeros--
				scratch[s] = cur
				continue
			}
			if pos >= len(stream) {
				return fmt.Errorf("delta stream ended inside metric %d sample %d", m, s)
			}
			var v uint64
			if b := stream[pos]; b < 0x80 {
				v = uint64(b)
				pos++
			} else {
				var n int
				v, n = ftdcUvarint(stream[pos:])
				if n <= 0 {
					return fmt.Errorf("delta stream ended inside metric %d sample %d", m, s)
				}
				pos += n
			}
			if v == 0 {
				run, n2 := ftdcUvarint(stream[pos:])
				if n2 <= 0 {
					return fmt.Errorf("zero run-length truncated at metric %d", m)
				}
				pos += n2
				zeros = int(run)
			} else {
				cur += int64(v)
				any = true
			}
			scratch[s] = cur
		}
		if any {
			moved(m, scratch)
		}
	}
	return nil
}

// ---------------------------------------------------------------------------------------
// Building.

type fsBuilder struct {
	c        *fsCapture
	schemaBy map[uint64]int32
	prev     []int64 // last value per metric id
	seenAt   []int32 // chunk a metric id was last present in (+1)
	movedAt  []int32 // chunk an eid's record was computed in (+1)
	recs     []byte  // scratch row, by eid
	ref      []int64
	scratch  []int64
	buf      bytes.Buffer
	level    *bufio.Writer
	loff     int64
	params   map[string]string
	lastT    float64
}

// fsBuild indexes the files in dir/raw into dir. The files are read once, a document at a
// time.
func fsBuild(dir, id, label, source string, names []string) (*fsCapture, error) {
	c := &fsCapture{Version: fsVersion, ID: id, Label: label, Source: source, Created: time.Now(),
		Meta: map[string]string{}, dir: dir, byName: map[string]int32{}}
	lf, err := os.Create(filepath.Join(dir, "level.dat"))
	if err != nil {
		return nil, err
	}
	b := &fsBuilder{c: c, schemaBy: map[uint64]int32{}, level: bufio.NewWriterSize(lf, 1<<20), params: map[string]string{}}
	for i, name := range names {
		path := filepath.Join(dir, "raw", name)
		st, err := os.Stat(path)
		if err != nil {
			lf.Close()
			return nil, err
		}
		c.Files = append(c.Files, fsFile{Name: name, Size: st.Size()})
		c.Bytes += st.Size()
		if err := b.readFile(int32(i), path); err != nil {
			lf.Close()
			return nil, err
		}
	}
	if err := b.level.Flush(); err != nil {
		lf.Close()
		return nil, err
	}
	lf.Close()
	if len(c.Chunks) == 0 {
		return nil, fmt.Errorf("no metric samples found — is this a diagnostic.data file?")
	}
	if err := c.save(); err != nil {
		return nil, err
	}
	c.index()
	return c, nil
}

func (b *fsBuilder) readFile(fi int32, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<20)
	var off int64
	var hdr [4]byte
	var doc []byte
	for {
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return nil // end of file, or a document mongod is still writing
		}
		n := int(int32(binary.LittleEndian.Uint32(hdr[:])))
		if n < 5 || n > 64<<20 {
			return nil
		}
		if cap(doc) < n {
			doc = make([]byte, n)
		}
		doc = doc[:n]
		copy(doc, hdr[:])
		if _, err := io.ReadFull(r, doc[4:]); err != nil {
			return nil
		}
		raw := bson.Raw(doc)
		switch typ, _ := raw.Lookup("type").Int32OK(); typ {
		case 0:
			d := &ftdcData{Meta: b.c.Meta}
			d.readMetadata(raw)
			if t, ok := raw.Lookup("_id").DateTimeOK(); ok {
				b.c.Headers = append(b.c.Headers, float64(t)/1000)
			}
		case 1:
			if err := b.chunk(fi, off, doc); err != nil {
				b.c.Skipped++
			}
		case 2:
			b.parameters(raw)
		}
		off += int64(n)
	}
}

// parameters reads a type-2 document: the server's parameters, in full the first time and
// only what changed after that.
func (b *fsBuilder) parameters(raw bson.Raw) {
	t := b.lastT
	if d, ok := raw.Lookup("_id").DateTimeOK(); ok {
		t = float64(d) / 1000
	}
	doc, ok := raw.Lookup("doc").DocumentOK()
	if !ok {
		return
	}
	first := len(b.params) == 0
	var walk func(prefix string, d bson.Raw, depth int)
	walk = func(prefix string, d bson.Raw, depth int) {
		elems, err := d.Elements()
		if err != nil {
			return
		}
		for _, e := range elems {
			k := e.Key()
			if k == "start" || k == "end" || k == "ok" || k == "$clusterTime" || k == "operationTime" || k == "_id" || k == "clusterParameterTime" {
				continue
			}
			key := k
			if prefix != "" {
				key = prefix + "." + k
			}
			v := e.Value()
			if sub, ok := v.DocumentOK(); ok && depth < 2 {
				walk(key, sub, depth+1)
				continue
			}
			// A list of documents with an _id each (the cluster parameters) is a set of
			// named parameters, not one value.
			if arr, ok := v.ArrayOK(); ok && depth < 2 {
				vals, _ := arr.Values()
				named := len(vals) > 0
				for _, av := range vals {
					d, isDoc := av.DocumentOK()
					if !isDoc {
						named = false
						break
					}
					if _, has := d.Lookup("_id").StringValueOK(); !has {
						named = false
						break
					}
				}
				if named {
					for _, av := range vals {
						d := av.Document()
						id, _ := d.Lookup("_id").StringValueOK()
						walk(key+"."+id, d, depth+1)
					}
					continue
				}
			}
			val := fsParamValue(v)
			old, had := b.params[key]
			if had && old == val {
				continue
			}
			b.params[key] = val
			b.c.Params = append(b.c.Params, fsParam{T: t, Name: key, Value: val, Prev: old, Changed: had && !first})
		}
	}
	walk("", doc, 0)
}

func fsParamValue(v bson.RawValue) string {
	switch v.Type {
	case bson.TypeString:
		return v.StringValue()
	case bson.TypeBoolean:
		return strconv.FormatBool(v.Boolean())
	case bson.TypeInt32:
		return strconv.FormatInt(int64(v.Int32()), 10)
	case bson.TypeInt64:
		return strconv.FormatInt(v.Int64(), 10)
	case bson.TypeDouble:
		return strconv.FormatFloat(v.Double(), 'g', -1, 64)
	}
	s := v.String()
	if len(s) > 240 {
		s = s[:240] + "…"
	}
	return s
}

// schema returns the schema of a reference document, naming its metrics the first time.
func (b *fsBuilder) schema(h uint64, ref []byte, n int) (int32, error) {
	if si, ok := b.schemaBy[h]; ok && len(b.c.Schemas[si]) == n {
		return si, nil
	}
	keys, types := fsKeys(bson.Raw(ref))
	if len(keys) != n {
		return 0, fmt.Errorf("reference document names %d metrics and holds %d", len(keys), n)
	}
	c := b.c
	gids := make([]int32, n)
	// A key under a role wrapper ("common.", "shard.", "router.") is the same metric as
	// the unwrapped one; when both exist the unwrapped one is kept.
	plain := map[string]bool{}
	for _, k := range keys {
		if _, wrapped := ftdcUnwrapRole(k); !wrapped {
			plain[k] = true
		}
	}
	for i, k := range keys {
		name := k
		if flat, wrapped := ftdcUnwrapRole(k); wrapped {
			if plain[flat] {
				gids[i] = -1
				continue
			}
			name = flat
		}
		g, ok := c.byName[name]
		if !ok {
			g = int32(len(c.Metrics))
			c.Metrics = append(c.Metrics, fsMetric{Name: name, Type: types[i], EID: -1})
			c.byName[name] = g
			b.prev = append(b.prev, 0)
			b.seenAt = append(b.seenAt, 0)
		}
		gids[i] = g
	}
	si := int32(len(c.Schemas))
	c.Schemas = append(c.Schemas, gids)
	b.schemaBy[h] = si
	return si, nil
}

func (b *fsBuilder) eid(g int32) int32 {
	m := &b.c.Metrics[g]
	if m.EID < 0 {
		m.EID = int32(len(b.c.eids))
		b.c.eids = append(b.c.eids, g)
		b.movedAt = append(b.movedAt, 0)
	}
	return m.EID
}

func fsPutRec(row []byte, e int32, min, max, last int64, sum float64, dmax, dmin int64, n uint32) {
	p := row[int(e)*fsRecSize:]
	binary.LittleEndian.PutUint64(p[0:], uint64(min))
	binary.LittleEndian.PutUint64(p[8:], uint64(max))
	binary.LittleEndian.PutUint64(p[16:], uint64(last))
	binary.LittleEndian.PutUint64(p[24:], math.Float64bits(sum))
	binary.LittleEndian.PutUint64(p[32:], uint64(dmax))
	binary.LittleEndian.PutUint64(p[40:], uint64(dmin))
	binary.LittleEndian.PutUint32(p[48:], n)
}

// fsRec is one metric's record for one chunk.
type fsRec struct {
	Min, Max, Last int64
	Sum            float64
	DMax, DMin     int64
	N              uint32
}

func fsGetRec(p []byte) fsRec {
	return fsRec{
		Min: int64(binary.LittleEndian.Uint64(p[0:])), Max: int64(binary.LittleEndian.Uint64(p[8:])),
		Last: int64(binary.LittleEndian.Uint64(p[16:])), Sum: math.Float64frombits(binary.LittleEndian.Uint64(p[24:])),
		DMax: int64(binary.LittleEndian.Uint64(p[32:])), DMin: int64(binary.LittleEndian.Uint64(p[40:])),
		N: binary.LittleEndian.Uint32(p[48:]),
	}
}

func (b *fsBuilder) chunk(fi int32, off int64, doc []byte) error {
	ref, stream, nMetrics, nDeltas, err := fsInflate(doc, &b.buf)
	if err != nil {
		return err
	}
	var h uint64 = 14695981039346656037
	var ok bool
	b.ref, h, ok = fsWalk(ref, b.ref[:0], h)
	if !ok || len(b.ref) != nMetrics {
		return fmt.Errorf("chunk declares %d metrics, reference document yields %d", nMetrics, len(b.ref))
	}
	si, err := b.schema(h, ref, nMetrics)
	if err != nil {
		return err
	}
	c := b.c
	gids := c.Schemas[si]
	cn := int32(len(c.Chunks)) + 1
	n := uint32(nDeltas + 1)
	if cap(b.scratch) < nDeltas {
		b.scratch = make([]int64, nDeltas)
	}
	scratch := b.scratch[:nDeltas]

	// The clock first: a chunk with no start time cannot be put on a timeline.
	startIdx, endIdx := -1, -1
	for i, g := range gids {
		if g < 0 {
			continue
		}
		switch c.Metrics[g].Name {
		case ftdcTimeKey:
			startIdx = i
		case ftdcEndKey:
			endIdx = i
		}
		if startIdx >= 0 && endIdx >= 0 {
			break
		}
	}
	if startIdx < 0 || b.ref[startIdx] <= 0 {
		return fmt.Errorf("chunk has no clock")
	}
	t0 := float64(b.ref[startIdx]) / 1000
	t1 := t0
	if endIdx >= 0 && b.ref[endIdx] > b.ref[startIdx] {
		t1 = float64(b.ref[endIdx]) / 1000
	}

	// Reference values: first sight, and a change since the previous chunk's last value.
	for i, g := range gids {
		if g < 0 {
			continue
		}
		v := b.ref[i]
		m := &c.Metrics[g]
		if m.Chunks == 0 {
			m.First, m.Min, m.Max, m.FirstT = v, v, v, t0
		} else if v != b.prev[g] {
			b.eid(g)
			if v > b.prev[g] {
				m.Rose = true
			} else {
				m.Fell = true
			}
		}
		m.Chunks++
		m.Samples += int64(n)
		b.seenAt[g] = cn
	}
	width := len(c.eids)
	// Records for what moved inside the chunk.
	if cap(b.recs) < (width+nMetrics)*fsRecSize {
		b.recs = make([]byte, (width+nMetrics)*fsRecSize*2)
	}
	err = fsWalkDeltas(stream, b.ref, nDeltas, scratch, func(mi int, vals []int64) {
		if mi == startIdx || mi == endIdx {
			last := float64(vals[nDeltas-1]) / 1000
			if mi == endIdx || endIdx < 0 {
				if last > t1 {
					t1 = last
				}
			}
		}
		g := gids[mi]
		if g < 0 {
			return
		}
		m := &c.Metrics[g]
		e := b.eid(g)
		if int(e+1)*fsRecSize > len(b.recs) {
			grown := make([]byte, (int(e)+1024)*fsRecSize)
			copy(grown, b.recs)
			b.recs = grown
		}
		first := b.ref[mi]
		mn, mx := first, first
		sum := float64(first)
		var dmax, dmin int64
		if m.Chunks > 1 {
			if d := first - b.prev[g]; d > 0 {
				dmax = d
			} else {
				dmin = d
			}
		}
		p := first
		for _, v := range vals {
			if v < mn {
				mn = v
			}
			if v > mx {
				mx = v
			}
			sum += float64(v)
			if d := v - p; d > dmax {
				dmax = d
			} else if d < dmin {
				dmin = d
			}
			p = v
		}
		if dmax > 0 {
			m.Rose = true
		}
		if dmin < 0 {
			m.Fell = true
		}
		fsPutRec(b.recs, e, mn, mx, p, sum, dmax, dmin, n)
		b.movedAt[e] = cn
		b.prev[g] = p
		if mn < m.Min {
			m.Min = mn
		}
		if mx > m.Max {
			m.Max = mx
		}
	})
	if err != nil {
		// Undo nothing: the metrics' counts are slightly ahead for a chunk that is then
		// skipped, which is harmless; the chunk itself is not indexed.
		return err
	}
	width = len(c.eids)
	if cap(b.recs) < width*fsRecSize {
		grown := make([]byte, width*fsRecSize)
		copy(grown, b.recs)
		b.recs = grown
	}
	// Everything else in the row: present and unchanged, or absent.
	for i, g := range gids {
		if g < 0 {
			continue
		}
		m := &c.Metrics[g]
		v := b.ref[i]
		if m.EID >= 0 && b.movedAt[m.EID] != cn {
			var dmax, dmin int64
			if m.Chunks > 1 {
				if d := v - b.prev[g]; d > 0 {
					dmax = d
				} else {
					dmin = d
				}
			}
			fsPutRec(b.recs, m.EID, v, v, v, float64(v)*float64(n), dmax, dmin, n)
			b.movedAt[m.EID] = cn
			b.prev[g] = v
			if v < m.Min {
				m.Min = v
			}
			if v > m.Max {
				m.Max = v
			}
		} else if m.EID < 0 {
			b.prev[g] = v
		}
		m.Last = b.prev[g]
		m.LastT = t1
	}
	for e := 0; e < width; e++ {
		if b.movedAt[e] != cn {
			fsPutRec(b.recs, int32(e), 0, 0, 0, 0, 0, 0, 0)
		}
	}
	if _, err := b.level.Write(b.recs[:width*fsRecSize]); err != nil {
		return err
	}
	c.Chunks = append(c.Chunks, fsChunk{File: fi, Off: off, Len: int32(len(doc)), T0: t0, T1: t1,
		N: int32(n), Schema: si, Width: int32(width), LOff: b.loff})
	b.loff += int64(width * fsRecSize)
	c.Samples += int64(n)
	b.lastT = t1
	return nil
}

// ---------------------------------------------------------------------------------------
// Saving and opening.

func (c *fsCapture) save() error {
	tmp := filepath.Join(c.dir, "index.tmp")
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	if err := gob.NewEncoder(w).Encode(c); err != nil {
		f.Close()
		return err
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(c.dir, "index.gob"))
}

func (c *fsCapture) index() {
	c.byName = make(map[string]int32, len(c.Metrics))
	n := 0
	for i := range c.Metrics {
		c.byName[c.Metrics[i].Name] = int32(i)
		if c.Metrics[i].EID >= 0 {
			n++
		}
	}
	c.eids = make([]int32, n)
	for i := range c.Metrics {
		if e := c.Metrics[i].EID; e >= 0 {
			c.eids[e] = int32(i)
		}
	}
	sort.SliceStable(c.Params, func(i, j int) bool { return c.Params[i].T < c.Params[j].T })
}

// fsOpen loads a capture's index. A capture written by another version of the store is
// reported as absent, so the caller rebuilds it.
func fsOpen(dir string) (*fsCapture, error) {
	f, err := os.Open(filepath.Join(dir, "index.gob"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	c := &fsCapture{}
	if err := gob.NewDecoder(bufio.NewReader(f)).Decode(c); err != nil {
		return nil, err
	}
	if c.Version != fsVersion {
		return nil, fmt.Errorf("capture was written by store version %d", c.Version)
	}
	c.dir = dir
	c.index()
	return c, nil
}

func (c *fsCapture) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.level != nil {
		c.level.Close()
		c.level = nil
	}
	for _, f := range c.raw {
		f.Close()
	}
	c.raw = nil
}

func (c *fsCapture) levelFile() (*os.File, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.level == nil {
		f, err := os.Open(filepath.Join(c.dir, "level.dat"))
		if err != nil {
			return nil, err
		}
		c.level = f
	}
	return c.level, nil
}

func (c *fsCapture) rawFile(i int32) (*os.File, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if f := c.raw[i]; f != nil {
		return f, nil
	}
	f, err := os.Open(filepath.Join(c.dir, "raw", c.Files[i].Name))
	if err != nil {
		return nil, err
	}
	if c.raw == nil {
		c.raw = map[int32]*os.File{}
	}
	c.raw[i] = f
	return f, nil
}

// window is the capture's first and last sample time.
func (c *fsCapture) window() (float64, float64) {
	if len(c.Chunks) == 0 {
		return 0, 0
	}
	return c.Chunks[0].T0, c.Chunks[len(c.Chunks)-1].T1
}

// chunkRange is the chunks that overlap [from, to], or ok=false.
func (c *fsCapture) chunkRange(from, to float64) (lo, hi int, ok bool) {
	n := len(c.Chunks)
	lo = sort.Search(n, func(i int) bool { return c.Chunks[i].T1 >= from })
	hi = sort.Search(n, func(i int) bool { return c.Chunks[i].T0 > to }) - 1
	if lo >= n || hi < lo {
		return 0, 0, false
	}
	return lo, hi, true
}

// has reports whether the capture ever carried the metric.
func (c *fsCapture) has(name string) bool {
	_, ok := c.byName[name]
	return ok
}

func (c *fsCapture) metric(name string) *fsMetric {
	if g, ok := c.byName[name]; ok {
		return &c.Metrics[g]
	}
	return nil
}

// ---------------------------------------------------------------------------------------
// Reading.

// fsCol is one metric over a run of samples or chunks.
type fsCol struct {
	G int32
	// Vals is one value per sample (full resolution).
	Vals []int64
	// Absent is true for samples where the metric did not exist; nil when it always did.
	Absent []bool
}

// fsFull is a run of whole chunks decoded at full resolution for chosen metrics.
type fsFull struct {
	TS, TSEnd []float64
	Cols      []fsCol
	// Starts is each chunk's first sample index, with the total appended.
	Starts []int
}

// readFull decodes chunks lo..hi for the metric ids given. Chunks are independent, so they
// are decoded on every core.
func (c *fsCapture) readFull(lo, hi int, gids []int32) (*fsFull, error) {
	out := &fsFull{Starts: make([]int, 0, hi-lo+2)}
	total := 0
	for i := lo; i <= hi; i++ {
		out.Starts = append(out.Starts, total)
		total += int(c.Chunks[i].N)
	}
	out.Starts = append(out.Starts, total)
	out.TS = make([]float64, total)
	out.TSEnd = make([]float64, total)
	out.Cols = make([]fsCol, len(gids))
	for k, g := range gids {
		out.Cols[k] = fsCol{G: g, Vals: make([]int64, total)}
	}
	want := make(map[int32]int, len(gids))
	for k, g := range gids {
		want[g] = k
	}
	startG, okS := c.byName[ftdcTimeKey]
	endG, okE := c.byName[ftdcEndKey]
	if !okS {
		return nil, fmt.Errorf("capture has no clock")
	}
	if !okE {
		endG = -2
	}
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	if workers > hi-lo+1 {
		workers = hi - lo + 1
	}
	var wg sync.WaitGroup
	var emu sync.Mutex
	var firstErr error
	var amu sync.Mutex
	jobs := make(chan int, hi-lo+1)
	for i := lo; i <= hi; i++ {
		jobs <- i
	}
	close(jobs)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var buf bytes.Buffer
			var doc []byte
			var ref []int64
			var scratch []int64
			for ci := range jobs {
				ch := c.Chunks[ci]
				f, err := c.rawFile(ch.File)
				if err == nil {
					if cap(doc) < int(ch.Len) {
						doc = make([]byte, ch.Len)
					}
					doc = doc[:ch.Len]
					_, err = f.ReadAt(doc, ch.Off)
				}
				var refDoc, stream []byte
				var nDeltas int
				if err == nil {
					refDoc, stream, _, nDeltas, err = fsInflate(doc, &buf)
				}
				if err == nil {
					var ok bool
					ref, _, ok = fsWalk(refDoc, ref[:0], 0)
					if !ok || len(ref) != len(c.Schemas[ch.Schema]) || nDeltas+1 != int(ch.N) {
						err = fmt.Errorf("chunk %d no longer matches its index", ci)
					}
				}
				if err != nil {
					emu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					emu.Unlock()
					continue
				}
				gids := c.Schemas[ch.Schema]
				base := out.Starts[ci-lo]
				n := int(ch.N)
				// Columns by position in this chunk, -1 where not wanted.
				present := make([]bool, len(out.Cols))
				sel := map[int]int{}
				sIdx, eIdx := -1, -1
				for i, g := range gids {
					if g < 0 {
						continue
					}
					if g == startG {
						sIdx = i
					}
					if g == endG {
						eIdx = i
					}
					if k, ok := want[g]; ok {
						sel[i] = k
						present[k] = true
						v := ref[i]
						col := out.Cols[k].Vals[base : base+n]
						for s := range col {
							col[s] = v
						}
					}
				}
				for s := 0; s < n; s++ {
					out.TS[base+s] = float64(ref[sIdx]) / 1000
					if eIdx >= 0 {
						out.TSEnd[base+s] = float64(ref[eIdx]) / 1000
					}
				}
				if cap(scratch) < nDeltas {
					scratch = make([]int64, nDeltas)
				}
				err = fsWalkDeltas(stream, ref, nDeltas, scratch[:nDeltas], func(mi int, vals []int64) {
					if mi == sIdx {
						for s, v := range vals {
							out.TS[base+1+s] = float64(v) / 1000
						}
					} else if mi == eIdx {
						for s, v := range vals {
							out.TSEnd[base+1+s] = float64(v) / 1000
						}
					}
					if k, ok := sel[mi]; ok {
						copy(out.Cols[k].Vals[base+1:base+n], vals)
					}
				})
				if err != nil {
					emu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					emu.Unlock()
					continue
				}
				for s := 0; s < n; s++ {
					if out.TSEnd[base+s] < out.TS[base+s] {
						out.TSEnd[base+s] = out.TS[base+s]
					}
				}
				for k, p := range present {
					if p {
						continue
					}
					amu.Lock()
					if out.Cols[k].Absent == nil {
						out.Cols[k].Absent = make([]bool, total)
					}
					a := out.Cols[k].Absent
					amu.Unlock()
					for s := base; s < base+n; s++ {
						a[s] = true
					}
				}
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}

// readRows reads the chunk records of chunks lo..hi for the metric ids given: recs[k][i]
// is metric k in chunk lo+i. A record with N == 0 is a chunk the metric was absent from.
func (c *fsCapture) readRows(lo, hi int, gids []int32) ([][]fsRec, error) {
	lf, err := c.levelFile()
	if err != nil {
		return nil, err
	}
	out := make([][]fsRec, len(gids))
	for k := range out {
		out[k] = make([]fsRec, hi-lo+1)
	}
	// Present-and-constant needs the schema; cache membership per schema.
	inSchema := map[int32]map[int32]bool{}
	member := func(si, g int32) bool {
		m := inSchema[si]
		if m == nil {
			m = map[int32]bool{}
			for _, x := range gids {
				m[x] = false
			}
			for _, x := range c.Schemas[si] {
				if _, ok := m[x]; ok {
					m[x] = true
				}
			}
			inSchema[si] = m
		}
		return m[g]
	}
	// Reading whole rows is one sequential pass; for a few metrics, seek per record.
	whole := len(gids) > 24
	var row []byte
	var one [fsRecSize]byte
	for i := lo; i <= hi; i++ {
		ch := c.Chunks[i]
		if whole {
			need := int(ch.Width) * fsRecSize
			if cap(row) < need {
				row = make([]byte, need)
			}
			row = row[:need]
			if _, err := lf.ReadAt(row, ch.LOff); err != nil && need > 0 {
				return nil, err
			}
		}
		for k, g := range gids {
			m := &c.Metrics[g]
			if m.EID >= 0 && m.EID < ch.Width {
				if whole {
					out[k][i-lo] = fsGetRec(row[int(m.EID)*fsRecSize:])
				} else {
					if _, err := lf.ReadAt(one[:], ch.LOff+int64(m.EID)*fsRecSize); err != nil {
						return nil, err
					}
					out[k][i-lo] = fsGetRec(one[:])
				}
				continue
			}
			// Not moved yet at this chunk: it holds its first value wherever it exists.
			if member(ch.Schema, g) {
				v := m.First
				out[k][i-lo] = fsRec{Min: v, Max: v, Last: v, Sum: float64(v) * float64(ch.N), N: uint32(ch.N)}
			}
		}
	}
	return out, nil
}

// fsFullChunks is how many chunks a window may span and still be read sample by sample.
// Above it the chunk records answer: at five minutes a chunk, that is anything longer
// than about a day.
const fsFullChunks = 360

// view builds the in-memory form the chart builders read, for a window, at no more than
// maxSamples samples. A short window is every sample. A longer one is every kth sample,
// which keeps counters exact (a rate between two kept samples is the true mean rate) and
// shows gauges as they stood at those instants. Past fsFullChunks chunks it is one sample
// per chunk, taken from the chunk records.
//
// A metric that did not exist for part of the window holds its nearest real value there
// instead of zero: a counter then shows no rate where it had no data, where zero-padding
// showed a spike the size of its whole value at the moment it appeared.
func (c *fsCapture) view(from, to float64, maxSamples int) (*ftdcData, error) {
	lo, hi, ok := c.chunkRange(from, to)
	if !ok {
		return nil, fmt.Errorf("no samples in that window")
	}
	d := &ftdcData{Series: map[string]*ftdcSeries{}, Meta: c.Meta, Chunks: hi - lo + 1, Skipped: c.Skipped}
	shared := map[int64][]int64{}
	constant := func(v int64, n int) []int64 {
		if s, ok := shared[v]; ok {
			return s
		}
		s := make([]int64, n)
		if v != 0 {
			for i := range s {
				s[i] = v
			}
		}
		shared[v] = s
		return s
	}
	// Every metric present anywhere in the window.
	inWin := make([]bool, len(c.Metrics))
	seen := map[int32]bool{}
	for i := lo; i <= hi; i++ {
		si := c.Chunks[i].Schema
		if seen[si] {
			continue
		}
		seen[si] = true
		for _, g := range c.Schemas[si] {
			if g >= 0 {
				inWin[g] = true
			}
		}
	}
	if hi-lo+1 > fsFullChunks {
		var gids []int32
		for g := range c.Metrics {
			if inWin[g] {
				gids = append(gids, int32(g))
			}
		}
		rows, err := c.readRows(lo, hi, gids)
		if err != nil {
			return nil, err
		}
		n := hi - lo + 1
		d.TS = make([]float64, n)
		d.TSEnd = make([]float64, n)
		for i := 0; i < n; i++ {
			d.TS[i] = c.Chunks[lo+i].T1
			d.TSEnd[i] = c.Chunks[lo+i].T1
		}
		for k, g := range gids {
			name := c.Metrics[g].Name
			if name == ftdcTimeKey || name == ftdcEndKey {
				continue
			}
			vals := make([]int64, n)
			first := -1
			allSame := true
			for i, r := range rows[k] {
				if r.N == 0 {
					if first >= 0 {
						vals[i] = vals[i-1]
					}
					continue
				}
				if first < 0 {
					first = i
				} else if r.Last != vals[first] {
					allSame = false
				}
				vals[i] = r.Last
			}
			if first < 0 {
				continue
			}
			for i := 0; i < first; i++ {
				vals[i] = vals[first]
			}
			if allSame {
				vals = constant(vals[first], n)
			}
			d.Series[name] = &ftdcSeries{Key: name, Values: vals}
		}
		d.Samples = n
		return d, nil
	}

	// Full resolution, a few chunks at a time so that memory is the output, not the input.
	total := 0
	for i := lo; i <= hi; i++ {
		total += int(c.Chunks[i].N)
	}
	stride := 1
	if maxSamples > 0 && total > maxSamples {
		stride = (total + maxSamples - 1) / maxSamples
	}
	var moving []int32
	for g := range c.Metrics {
		if inWin[g] && c.Metrics[g].EID >= 0 {
			moving = append(moving, int32(g))
		}
	}
	outN := 0
	cols := make([][]int64, len(moving))
	absent := make([][]bool, len(moving))
	const batch = 16
	idx := 0
	for b := lo; b <= hi; b += batch {
		e := b + batch - 1
		if e > hi {
			e = hi
		}
		full, err := c.readFull(b, e, moving)
		if err != nil {
			return nil, err
		}
		for s := range full.TS {
			keep := idx%stride == 0 && full.TS[s] >= from && full.TS[s] <= to
			idx++
			if !keep {
				continue
			}
			d.TS = append(d.TS, full.TS[s])
			d.TSEnd = append(d.TSEnd, full.TSEnd[s])
			for k := range moving {
				cols[k] = append(cols[k], full.Cols[k].Vals[s])
				if a := full.Cols[k].Absent; a != nil && a[s] {
					if absent[k] == nil {
						absent[k] = make([]bool, outN, outN+64)
					}
				}
				if absent[k] != nil {
					a := full.Cols[k].Absent
					absent[k] = append(absent[k], a != nil && a[s])
				}
			}
			outN++
		}
	}
	if outN == 0 {
		return nil, fmt.Errorf("no samples in that window")
	}
	for k, g := range moving {
		name := c.Metrics[g].Name
		if name == ftdcTimeKey || name == ftdcEndKey {
			continue
		}
		vals := cols[k]
		if a := absent[k]; a != nil {
			first := -1
			for i := range vals {
				if !a[i] {
					first = i
					break
				}
			}
			if first < 0 {
				continue
			}
			for i := 0; i < first; i++ {
				vals[i] = vals[first]
			}
			for i := first + 1; i < len(vals); i++ {
				if a[i] {
					vals[i] = vals[i-1]
				}
			}
		}
		d.Series[name] = &ftdcSeries{Key: name, Values: vals}
	}
	for g := range c.Metrics {
		m := &c.Metrics[g]
		if inWin[g] && m.EID < 0 && m.Name != ftdcTimeKey && m.Name != ftdcEndKey {
			d.Series[m.Name] = &ftdcSeries{Key: m.Name, Values: constant(m.First, outN)}
		}
	}
	d.Samples = outN
	return d, nil
}

// ---------------------------------------------------------------------------------------
// Buckets: what a chart draws.

// fsBuckets is one metric reduced to a chart's width: per bucket the lowest, highest and
// mean value, and for a counter its mean and peak rate per second. NaN marks a bucket
// with no data.
type fsBuckets struct {
	Name  string
	Class string
	Min   []float64
	Max   []float64
	Avg   []float64
	// Rate and Peak are per-second; set for counters only.
	Rate []float64
	Peak []float64
	// Res is "samples" or "chunks": what the buckets were built from.
	Res string
}

// buckets reduces metrics to n buckets over [from, to].
func (c *fsCapture) buckets(names []string, from, to float64, n int) ([]float64, []fsBuckets, error) {
	if n < 1 {
		n = 1
	}
	if to <= from {
		return nil, nil, fmt.Errorf("empty window")
	}
	width := (to - from) / float64(n)
	ts := make([]float64, n)
	for i := range ts {
		ts[i] = from + (float64(i)+0.5)*width
	}
	out := make([]fsBuckets, len(names))
	var gids []int32
	var slot []int
	for k, name := range names {
		out[k] = fsBuckets{Name: name}
		g, ok := c.byName[name]
		if !ok {
			continue
		}
		out[k].Class = c.Metrics[g].class()
		gids = append(gids, g)
		slot = append(slot, k)
	}
	nan := func() []float64 {
		v := make([]float64, n)
		for i := range v {
			v[i] = math.NaN()
		}
		return v
	}
	for _, k := range slot {
		out[k].Min, out[k].Max, out[k].Avg = nan(), nan(), nan()
		if out[k].Class == fsClassCounter {
			out[k].Rate, out[k].Peak = nan(), nan()
		}
	}
	lo, hi, ok := c.chunkRange(from, to)
	if !ok || len(gids) == 0 {
		return ts, out, nil
	}
	bucketOf := func(t float64) int {
		b := int((t - from) / width)
		if b < 0 {
			return -1
		}
		if b >= n {
			if t <= to {
				return n - 1
			}
			return -1
		}
		return b
	}
	// spread adds a counter's rise between two samples to every bucket the pair spans, in
	// proportion to the overlap. Two samples a second apart land in one bucket; two either
	// side of a forty-second gap are forty seconds of that rate, not one bucket holding
	// all of it.
	spread := func(o *fsBuckets, rsum, rdt []float64, t0, t1, delta float64) {
		dt := t1 - t0
		// Longer than a minute and a half without a sample is not a late sample, it is
		// no data: the process was down, and nothing is said about that stretch.
		if dt <= 0 || (dt > 90 && dt > 3*width) {
			return
		}
		rate := delta / dt
		b0, b1 := int(math.Floor((t0-from)/width)), int(math.Floor((t1-from)/width))
		if t1 == from+float64(b1)*width && b1 > b0 {
			b1--
		}
		for b := b0; b <= b1; b++ {
			if b < 0 || b >= n {
				continue
			}
			lo, hi := math.Max(t0, from+float64(b)*width), math.Min(t1, from+float64(b+1)*width)
			if hi <= lo {
				continue
			}
			rsum[b] += rate * (hi - lo)
			rdt[b] += hi - lo
			if math.IsNaN(o.Peak[b]) || rate > o.Peak[b] {
				o.Peak[b] = rate
			}
		}
	}
	if hi-lo+1 <= fsFullChunks {
		// One chunk either side, so that the first bucket has a previous value to take a
		// rate from.
		flo := lo
		if flo > 0 {
			flo--
		}
		full, err := c.readFull(flo, hi, gids)
		if err != nil {
			return nil, nil, err
		}
		for j, k := range slot {
			o := &out[k]
			o.Res = "samples"
			col := full.Cols[j]
			cnt := make([]int, n)
			sum := make([]float64, n)
			counter := o.Class == fsClassCounter
			var rsum, rdt []float64
			if counter {
				rsum, rdt = make([]float64, n), make([]float64, n)
			}
			prevOK := false
			var prevV int64
			var prevT float64
			for s, v := range col.Vals {
				if col.Absent != nil && col.Absent[s] {
					prevOK = false
					continue
				}
				t := full.TS[s]
				b := bucketOf(t)
				if b >= 0 {
					f := float64(v)
					if cnt[b] == 0 || f < o.Min[b] {
						o.Min[b] = f
					}
					if cnt[b] == 0 || f > o.Max[b] {
						o.Max[b] = f
					}
					sum[b] += f
					cnt[b]++
				}
				if counter && prevOK && v >= prevV {
					spread(o, rsum, rdt, prevT, full.TSEnd[s], float64(v-prevV))
				}
				prevOK, prevV, prevT = true, v, full.TSEnd[s]
			}
			for b := 0; b < n; b++ {
				if cnt[b] > 0 {
					o.Avg[b] = sum[b] / float64(cnt[b])
				}
				if counter && rdt[b] > 0 {
					o.Rate[b] = rsum[b] / rdt[b]
				}
			}
		}
		return ts, out, nil
	}
	rlo := lo
	if rlo > 0 {
		rlo--
	}
	rows, err := c.readRows(rlo, hi, gids)
	if err != nil {
		return nil, nil, err
	}
	for j, k := range slot {
		o := &out[k]
		o.Res = "chunks"
		counter := o.Class == fsClassCounter
		cnt := make([]float64, n)
		sum := make([]float64, n)
		var rsum, rdt []float64
		if counter {
			rsum, rdt = make([]float64, n), make([]float64, n)
		}
		for i, r := range rows[j] {
			ci := rlo + i
			if r.N == 0 || ci < lo {
				continue
			}
			ch := c.Chunks[ci]
			b := bucketOf((ch.T0 + ch.T1) / 2)
			if b < 0 {
				continue
			}
			if cnt[b] == 0 || float64(r.Min) < o.Min[b] {
				o.Min[b] = float64(r.Min)
			}
			if cnt[b] == 0 || float64(r.Max) > o.Max[b] {
				o.Max[b] = float64(r.Max)
			}
			sum[b] += r.Sum
			cnt[b] += float64(r.N)
			if counter && i > 0 && rows[j][i-1].N > 0 {
				prev := rows[j][i-1]
				if r.Last >= prev.Last {
					spread(o, rsum, rdt, c.Chunks[ci-1].T1, ch.T1, float64(r.Last-prev.Last))
				}
				per := (ch.T1 - ch.T0) / math.Max(1, float64(ch.N-1))
				if per > 0 && r.DMax > 0 {
					p := float64(r.DMax) / per
					if math.IsNaN(o.Peak[b]) || p > o.Peak[b] {
						o.Peak[b] = p
					}
				}
			}
		}
		for b := 0; b < n; b++ {
			if cnt[b] > 0 {
				o.Avg[b] = sum[b] / cnt[b]
			}
			if counter && rdt[b] > 0 {
				o.Rate[b] = rsum[b] / rdt[b]
				if math.IsNaN(o.Peak[b]) || o.Peak[b] < o.Rate[b] {
					o.Peak[b] = o.Rate[b]
				}
			}
		}
	}
	return ts, out, nil
}

// ---------------------------------------------------------------------------------------
// The store: captures on disk under the data folder.

type fsStore struct {
	dir  string
	mu   sync.Mutex
	open map[string]*fsCapture
	// building serialises builds of one id.
	building map[string]*sync.Mutex
}

var (
	fsStoreOnce sync.Once
	fsStoreInst *fsStore
)

// fsBudgetBytes is how much disk the store may hold before the captures least recently
// opened are dropped. Kept captures (a note was given) are never dropped.
const fsBudgetBytes = 4 << 30

func ftdcStore() (*fsStore, error) {
	var err error
	fsStoreOnce.Do(func() {
		var base string
		base, err = dataDir()
		if err != nil {
			return
		}
		fsStoreInst = fsNewStore(filepath.Join(base, "ftdc"))
	})
	if fsStoreInst == nil {
		if err == nil {
			err = fmt.Errorf("the capture store is not available")
		}
		return nil, err
	}
	return fsStoreInst, nil
}

func fsNewStore(dir string) *fsStore {
	return &fsStore{dir: dir, open: map[string]*fsCapture{}, building: map[string]*sync.Mutex{}}
}

// fsIDOf is a capture's id: the hash of its files' names, sizes and content edges. The
// same directory uploaded twice is the same capture and is not decoded twice.
func fsIDOf(files []ftdcNamed) string {
	h := sha256.New()
	for _, f := range files {
		fmt.Fprintf(h, "%s\x00%d\x00", f.Name, len(f.Data))
		if len(f.Data) <= 1<<16 {
			h.Write(f.Data)
		} else {
			h.Write(f.Data[:1<<15])
			h.Write(f.Data[len(f.Data)-(1<<15):])
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:20]
}

func (s *fsStore) lockFor(id string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.building[id]
	if m == nil {
		m = &sync.Mutex{}
		s.building[id] = m
	}
	return m
}

// get opens a stored capture.
func (s *fsStore) get(id string) (*fsCapture, error) {
	if id == "" || strings.ContainsAny(id, "/\\.") {
		return nil, fmt.Errorf("no such capture")
	}
	s.mu.Lock()
	c := s.open[id]
	s.mu.Unlock()
	if c != nil {
		return c, nil
	}
	c, err := fsOpen(filepath.Join(s.dir, id))
	if err != nil {
		return nil, fmt.Errorf("no such capture")
	}
	s.mu.Lock()
	if have := s.open[id]; have != nil {
		c = have
	} else {
		s.open[id] = c
	}
	s.mu.Unlock()
	now := time.Now()
	os.Chtimes(filepath.Join(s.dir, id, "index.gob"), now, now)
	return c, nil
}

// put stores files as a capture and indexes them, or returns the capture they already are.
func (s *fsStore) put(files []ftdcNamed, label, source string) (*fsCapture, error) {
	ftdcSortFiles(files)
	id := fsIDOf(files)
	l := s.lockFor(id)
	l.Lock()
	defer l.Unlock()
	if c, err := s.get(id); err == nil {
		return c, nil
	}
	dir := filepath.Join(s.dir, id)
	os.RemoveAll(dir)
	if err := os.MkdirAll(filepath.Join(dir, "raw"), 0o700); err != nil {
		return nil, err
	}
	names := make([]string, len(files))
	for i, f := range files {
		// Names are made unique and flat: two files called metrics.interim from two
		// directories must not overwrite one another.
		names[i] = fmt.Sprintf("%04d-%s", i, filepath.Base(f.Name))
		if err := os.WriteFile(filepath.Join(dir, "raw", names[i]), f.Data, 0o600); err != nil {
			os.RemoveAll(dir)
			return nil, err
		}
	}
	c, err := fsBuild(dir, id, label, source, names)
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	s.mu.Lock()
	s.open[id] = c
	s.mu.Unlock()
	go s.trim(id)
	return c, nil
}

// remove deletes a stored capture.
func (s *fsStore) remove(id string) error {
	if id == "" || strings.ContainsAny(id, "/\\.") {
		return fmt.Errorf("no such capture")
	}
	s.mu.Lock()
	c := s.open[id]
	delete(s.open, id)
	s.mu.Unlock()
	if c != nil {
		c.close()
	}
	return os.RemoveAll(filepath.Join(s.dir, id))
}

// trim drops the captures least recently opened once the store is over its budget.
func (s *fsStore) trim(keep string) {
	ents, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	type item struct {
		id   string
		size int64
		at   time.Time
	}
	var items []item
	var total int64
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		it := item{id: e.Name()}
		filepath.Walk(filepath.Join(s.dir, e.Name()), func(_ string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() {
				it.size += info.Size()
				if info.Name() == "index.gob" {
					it.at = info.ModTime()
				}
			}
			return nil
		})
		total += it.size
		items = append(items, it)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].at.Before(items[j].at) })
	for _, it := range items {
		if total <= fsBudgetBytes {
			return
		}
		if it.id == keep {
			continue
		}
		if _, err := os.Stat(filepath.Join(s.dir, it.id, "keep")); err == nil {
			continue
		}
		if s.remove(it.id) == nil {
			total -= it.size
		}
	}
}
