package main

// Statements: the profiler and the slow-operation lines of the log, read as one workload.
//
// The metrics count every operation and name none of them. What names them is recorded in
// two places, which hold the same fields under slightly different names: a line in the log
// for each operation slower than slowms, and a document in <db>.system.profile for each
// one the profiler let through. Log Summary already groups the log's lines by statement
// shape; nothing read the profiler at all. This file reads both into that one digest, says
// how much of the real workload the record covers by setting it against the metrics of the
// same seconds, and can switch the record on for a few minutes and put every setting back.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// msProfileToRecord turns a system.profile document into the record a slow-operation log
// line would have been, so that one digest reads both. The fields are the same; four of
// them are spelled differently.
func msProfileToRecord(doc bson.Raw, line int) (lsMongoRecord, bool) {
	js, err := bson.MarshalExtJSON(doc, false, false)
	if err != nil {
		return lsMongoRecord{}, false
	}
	return msProfileJSONToRecord(js, line)
}

func msProfileJSONToRecord(js []byte, line int) (lsMongoRecord, bool) {
	var attr map[string]json.RawMessage
	if json.Unmarshal(js, &attr) != nil || attr["ns"] == nil || (attr["millis"] == nil && attr["durationMillis"] == nil) {
		return lsMongoRecord{}, false
	}
	rename := map[string]string{"millis": "durationMillis", "numYield": "numYields", "responseLength": "reslen", "client": "remote", "op": "type"}
	for from, to := range rename {
		if v, ok := attr[from]; ok {
			if _, has := attr[to]; !has {
				attr[to] = v
			}
		}
	}
	// Older servers put the statement under "query"; "command" is what the digest reads.
	if _, ok := attr["command"]; !ok {
		if q, ok := attr["query"]; ok {
			attr["command"] = q
		}
	}
	rec := lsMongoRecord{Line: line, Level: "I", Comp: "COMMAND", ID: 51803, Msg: "Slow query", Attr: attr}
	// ts is when the operation ended, as a log line's time is.
	var ts struct {
		Date any `json:"$date"`
	}
	if raw, ok := attr["ts"]; ok && json.Unmarshal(raw, &ts) == nil {
		switch v := ts.Date.(type) {
		case string:
			if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
				rec.TS = float64(t.UnixNano()) / 1e9
				rec.Time = t.UTC().Format("2006-01-02T15:04:05.000Z")
			}
		case map[string]any:
			if s, ok := v["$numberLong"].(string); ok {
				if ms, err := strconv.ParseInt(s, 10, 64); err == nil {
					rec.TS = float64(ms) / 1000
					rec.Time = time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
				}
			}
		case float64:
			rec.TS = v / 1000
		}
	}
	return rec, rec.TS > 0
}

// msIsProfile reports whether a file is an export of system.profile: Extended JSON lines
// or an array (mongoexport, mongosh), or the BSON of a mongodump.
func msIsProfile(f mdFile) bool {
	base := strings.ToLower(filepath.Base(f.Path))
	if strings.Contains(base, "system.profile") {
		return true
	}
	head := f.Data
	if len(head) > 2048 {
		head = head[:2048]
	}
	s := string(head)
	return (strings.HasPrefix(strings.TrimSpace(s), "{") || strings.HasPrefix(strings.TrimSpace(s), "[")) &&
		strings.Contains(s, `"op"`) && strings.Contains(s, `"ns"`) && strings.Contains(s, `"millis"`)
}

// msParseProfile reads an export into records.
func msParseProfile(data []byte) []lsMongoRecord {
	var out []lsMongoRecord
	trim := bytes.TrimSpace(data)
	if len(trim) == 0 {
		return nil
	}
	// BSON: back-to-back documents, each starting with its length.
	if trim[0] != '{' && trim[0] != '[' {
		for off := 0; off+4 <= len(data); {
			n := int(int32(uint32(data[off]) | uint32(data[off+1])<<8 | uint32(data[off+2])<<16 | uint32(data[off+3])<<24))
			if n < 5 || off+n > len(data) {
				break
			}
			if r, ok := msProfileToRecord(bson.Raw(data[off:off+n]), len(out)+1); ok {
				out = append(out, r)
			}
			off += n
		}
		return out
	}
	if trim[0] == '[' {
		var docs []json.RawMessage
		if json.Unmarshal(trim, &docs) == nil {
			for _, d := range docs {
				if r, ok := msProfileJSONToRecord(d, len(out)+1); ok {
					out = append(out, r)
				}
			}
		}
		return out
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		if r, ok := msProfileJSONToRecord(append([]byte(nil), line...), len(out)+1); ok {
			out = append(out, r)
		}
	}
	return out
}

// ---------------------------------------------------------------------------------------
// Where a workspace keeps profiler documents.

func (ws *mdWorkspace) profilePath(key string) string {
	dir, err := mdDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, ws.ID, "profile-"+key+".jsonl")
}

// saveProfile appends profiler documents (Extended JSON, one a line) for a process.
func (ws *mdWorkspace) saveProfile(key string, docs [][]byte, replace bool) error {
	p := ws.profilePath(key)
	if p == "" {
		return fmt.Errorf("no data folder")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	flag := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if replace {
		flag = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	}
	f, err := os.OpenFile(p, flag, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	// What was read from the profiler changes every reading and statement table.
	ws.mu.Lock()
	ws.readings, ws.stmts = nil, nil
	ws.mu.Unlock()
	w := bufio.NewWriter(f)
	for _, d := range docs {
		w.Write(d)
		w.WriteByte('\n')
	}
	return w.Flush()
}

func (ws *mdWorkspace) loadProfile(key string) []lsMongoRecord {
	p := ws.profilePath(key)
	if p == "" {
		return nil
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	return msParseProfile(data)
}

// ---------------------------------------------------------------------------------------
// The workload.

// msNode is one process's statements over a window.
type msNode struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	// Source is where the statements came from: "log", "profiler", or "" for none.
	Source string `json:"source"`
	// Other is what the source that was not used held, for the reader to compare.
	OtherOps int          `json:"otherOps,omitempty"`
	Stats    lsMongoStats `json:"stats"`
	// Threshold is the slowms in force, where the log says.
	SlowMS float64 `json:"slowMs,omitempty"`
	// Coverage sets the record against the metrics of the same window.
	Coverage *msCoverage `json:"coverage,omitempty"`
	From     float64     `json:"from"`
	To       float64     `json:"to"`
}

// msCoverage is how much of what the server did the statements account for.
type msCoverage struct {
	Ops      float64 `json:"ops"`    // operations the metrics counted
	Millis   float64 `json:"millis"` // their total time
	Docs     float64 `json:"docs"`   // documents examined
	OpsPct   float64 `json:"opsPct"` // share recorded
	TimePct  float64 `json:"timePct"`
	DocsPct  float64 `json:"docsPct"`
	Sentence string  `json:"sentence"`
}

// delta is a counter's rise over [from, to].
func (c *fsCapture) delta(name string, from, to float64) float64 {
	_, bk, err := c.buckets([]string{name}, from, to, 1)
	if err != nil || len(bk) == 0 || bk[0].Rate == nil || math.IsNaN(bk[0].Rate[0]) {
		return math.NaN()
	}
	return bk[0].Rate[0] * (to - from)
}

func msInWindow(recs []lsMongoRecord, from, to float64) []lsMongoRecord {
	var out []lsMongoRecord
	for _, r := range recs {
		if r.ID == 51803 && r.TS >= from && r.TS <= to {
			out = append(out, r)
		}
	}
	return out
}

// statements builds each process's workload for a window from whichever of its log and
// its profiler documents recorded more, and never from both: the same operation is in
// each, and adding them would count it twice.
func (ws *mdWorkspace) statements(from, to float64) []msNode {
	if from <= 0 {
		from = ws.From
	}
	if to <= 0 {
		to = ws.To
	}
	ws.restoreLogs()
	key := fmt.Sprintf("%.3f|%.3f", from, to)
	ws.mu.Lock()
	if have, ok := ws.stmts[key]; ok {
		ws.mu.Unlock()
		return have
	}
	ws.mu.Unlock()
	out := make([]msNode, len(ws.Nodes))
	var wg sync.WaitGroup
	for i := range ws.Nodes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			n := &ws.Nodes[i]
			m := msNode{Key: n.Key, Label: n.Label, From: from, To: to}
			use, source, other := ws.slowOps(n, from, to)
			m.Source, m.OtherOps = source, other
			m.Stats, _ = lsMongoScanSlow(use)
			msEnrich(use, &m.Stats, from, to)
			for k := range m.Stats.Digest {
				s := &m.Stats.Digest[k]
				if s.Collscans > 0 && !s.Internal && msUserNS(s.NS) && s.Docs >= 10000 && float64(s.Docs) >= 100*math.Max(1, float64(s.Returned)) {
					filter, sortBy := msFilterOf(s.Op, shParse(s.Shape))
					if fields, ok := msIndexFor(filter, sortBy); ok {
						s.Index = msIndexSpec(fields)
					}
				}
			}
			if c, err := n.capture(); err == nil && len(use) > 0 {
				cv := &msCoverage{}
				for _, k := range []string{"reads", "writes", "commands"} {
					if d := c.delta("serverStatus.opLatencies."+k+".ops", from, to); !math.IsNaN(d) {
						cv.Ops += d
					}
					if d := c.delta("serverStatus.opLatencies."+k+".latency", from, to); !math.IsNaN(d) {
						cv.Millis += d / 1000
					}
				}
				if d := c.delta("serverStatus.metrics.queryExecutor.scannedObjects", from, to); !math.IsNaN(d) {
					cv.Docs = d
				}
				pct := func(part, whole float64) float64 {
					if whole <= 0 {
						return 0
					}
					return math.Min(100, part/whole*100)
				}
				cv.OpsPct, cv.TimePct, cv.DocsPct = pct(float64(m.Stats.Ops), cv.Ops), pct(float64(m.Stats.Millis), cv.Millis), pct(float64(m.Stats.Docs), cv.Docs)
				cv.Sentence = fmt.Sprintf("%s operations recorded. The metrics counted %s in the same span: this record is %s of the operations, %s of their time and %s of the documents examined.",
					fgNum(float64(m.Stats.Ops)), fgNum(cv.Ops), msPct(cv.OpsPct), msPct(cv.TimePct), msPct(cv.DocsPct))
				m.Coverage = cv
			}
			out[i] = m
		}(i)
	}
	wg.Wait()
	ws.mu.Lock()
	if ws.stmts == nil || len(ws.stmts) > 16 {
		ws.stmts = map[string][]msNode{}
	}
	ws.stmts[key] = out
	ws.mu.Unlock()
	return out
}

func msPct(p float64) string {
	switch {
	case p >= 99.5:
		return "all"
	case p >= 10:
		return fmt.Sprintf("%.0f%%", p)
	case p >= 0.1:
		return fmt.Sprintf("%.1f%%", p)
	case p > 0:
		return "under 0.1%"
	}
	return "none"
}

func (a *App) handleMDStatements(w http.ResponseWriter, r *http.Request) {
	ws, ok := a.mdOwned(w, r)
	if !ok {
		return
	}
	from, to := mdWindow(r)
	nodes := ws.statements(from, to)
	a.msIndexNotes(ws, nodes, nil)
	writeJSON(w, http.StatusOK, map[string]any{"nodes": nodes, "captures": msCaptureStates(ws.ID)})
}

// ---------------------------------------------------------------------------------------
// The profiler on a running node.

// msDBProfile is one database's profiling settings.
type msDBProfile struct {
	DB         string  `json:"db"`
	Was        int     `json:"was"`
	SlowMS     int     `json:"slowms"`
	SampleRate float64 `json:"sampleRate"`
	// Held is how many documents system.profile holds and Oldest when its first is from.
	Held   int64   `json:"held"`
	Oldest float64 `json:"oldest,omitempty"`
}

type msNodeProfile struct {
	Key   string        `json:"key"`
	Label string        `json:"label"`
	DBs   []msDBProfile `json:"dbs"`
	Err   string        `json:"err,omitempty"`
	// Router is true for a mongos, which has no profiler: only its log can be lowered.
	Router bool `json:"router,omitempty"`
}

func (a *App) msClient(ctx context.Context, n *mdNode) (*mongo.Client, func(), error) {
	if n.StackID == 0 || n.NodeID == "" {
		return nil, nil, fmt.Errorf("%s was uploaded; there is no running node to ask", n.Label)
	}
	st, err := a.store.GetStack(n.StackID)
	if err != nil {
		return nil, nil, fmt.Errorf("its stack is gone")
	}
	c, ok := a.dbConnFor(st, n.NodeID)
	if !ok {
		return nil, nil, fmt.Errorf("%s is not running", n.Label)
	}
	return a.mongoClientFor(ctx, c)
}

func msUserDBs(ctx context.Context, cl *mongo.Client) ([]string, error) {
	names, err := cl.ListDatabaseNames(ctx, bson.M{"name": bson.M{"$nin": bson.A{"admin", "local", "config"}}})
	sort.Strings(names)
	return names, err
}

func msStatus(ctx context.Context, cl *mongo.Client, db string) msDBProfile {
	p := msDBProfile{DB: db, SampleRate: 1}
	var res struct {
		Was        int     `bson:"was"`
		SlowMS     int     `bson:"slowms"`
		SampleRate float64 `bson:"sampleRate"`
	}
	if cl.Database(db).RunCommand(ctx, bson.D{{Key: "profile", Value: -1}}).Decode(&res) == nil {
		p.Was, p.SlowMS, p.SampleRate = res.Was, res.SlowMS, res.SampleRate
	}
	coll := cl.Database(db).Collection("system.profile")
	if n, err := coll.EstimatedDocumentCount(ctx); err == nil {
		p.Held = n
	}
	if p.Held > 0 {
		var first struct {
			TS time.Time `bson:"ts"`
		}
		if coll.FindOne(ctx, bson.D{}, options.FindOne().SetSort(bson.D{{Key: "$natural", Value: 1}})).Decode(&first) == nil {
			p.Oldest = float64(first.TS.UnixMilli()) / 1000
		}
	}
	return p
}

func (a *App) handleMDProfiling(w http.ResponseWriter, r *http.Request) {
	ws, ok := a.mdOwned(w, r)
	if !ok {
		return
	}
	out := make([]msNodeProfile, 0, len(ws.Nodes))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 6)
	for i := range ws.Nodes {
		n := &ws.Nodes[i]
		if n.NodeID == "" {
			continue
		}
		wg.Add(1)
		go func(n *mdNode) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			np := msNodeProfile{Key: n.Key, Label: n.Label, Router: n.Kind == "mongos", DBs: []msDBProfile{}}
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
			defer cancel()
			cl, closer, err := a.msClient(ctx, n)
			if err != nil {
				np.Err = err.Error()
			} else {
				defer closer()
				if np.Router {
					np.DBs = []msDBProfile{msStatus(ctx, cl, "admin")}
				} else if dbs, err := msUserDBs(ctx, cl); err != nil {
					np.Err = err.Error()
				} else {
					for _, db := range dbs {
						np.DBs = append(np.DBs, msStatus(ctx, cl, db))
					}
				}
			}
			mu.Lock()
			out = append(out, np)
			mu.Unlock()
		}(n)
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	writeJSON(w, http.StatusOK, out)
}

// msReadLimit bounds how many profiler documents are taken from one database.
const msReadLimit = 50000

// msReadProfile copies system.profile of a node's databases into the workspace.
func (a *App) msReadProfile(ctx context.Context, ws *mdWorkspace, n *mdNode, since float64) (int, error) {
	if n.Kind == "mongos" {
		return 0, nil
	}
	cl, closer, err := a.msClient(ctx, n)
	if err != nil {
		return 0, err
	}
	defer closer()
	dbs, err := msUserDBs(ctx, cl)
	if err != nil {
		return 0, err
	}
	var docs [][]byte
	for _, db := range dbs {
		filter := bson.D{}
		if since > 0 {
			filter = bson.D{{Key: "ts", Value: bson.D{{Key: "$gte", Value: time.UnixMilli(int64(since * 1000))}}}}
		}
		cur, err := cl.Database(db).Collection("system.profile").Find(ctx, filter, options.Find().SetLimit(msReadLimit))
		if err != nil {
			continue
		}
		for cur.Next(ctx) {
			// The profiler records DBCanvas's own reads of it; they are not the workload.
			if ns, ok := cur.Current.Lookup("ns").StringValueOK(); ok && strings.HasSuffix(ns, ".system.profile") {
				continue
			}
			if js, err := bson.MarshalExtJSON(cur.Current, false, false); err == nil {
				docs = append(docs, js)
			}
		}
		cur.Close(ctx)
	}
	if err := ws.saveProfile(n.Key, docs, true); err != nil {
		return 0, err
	}
	return len(docs), nil
}

func (a *App) handleMDProfileRead(w http.ResponseWriter, r *http.Request) {
	ws, ok := a.mdOwned(w, r)
	if !ok {
		return
	}
	var in struct {
		Nodes []string `json:"nodes"`
	}
	json.NewDecoder(r.Body).Decode(&in)
	want := map[string]bool{}
	for _, k := range in.Nodes {
		want[k] = true
	}
	type res struct {
		Key  string `json:"key"`
		Docs int    `json:"docs"`
		Err  string `json:"err,omitempty"`
	}
	var out []res
	for i := range ws.Nodes {
		n := &ws.Nodes[i]
		if n.NodeID == "" || n.Kind == "mongos" || (len(want) > 0 && !want[n.Key]) {
			continue
		}
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		docs, err := a.msReadProfile(ctx, ws, n, 0)
		cancel()
		x := res{Key: n.Key, Docs: docs}
		if err != nil {
			x.Err = err.Error()
		}
		out = append(out, x)
	}
	writeJSON(w, http.StatusOK, out)
}

// ---------------------------------------------------------------------------------------
// A capture: lower the threshold or switch the profiler on for a few minutes, then put
// every setting back.

type msRestore struct {
	Node string      `json:"node"`
	Prev msDBProfile `json:"prev"`
}

// msCapture is one running or finished capture.
type msCapture struct {
	ID        string      `json:"id"`
	Workspace string      `json:"workspace"`
	Mode      string      `json:"mode"` // log | collection
	SlowMS    int         `json:"slowms"`
	Sample    float64     `json:"sampleRate"`
	Started   float64     `json:"started"`
	Ends      float64     `json:"ends"`
	Nodes     []string    `json:"nodes"`
	Restore   []msRestore `json:"restore"`
	State     string      `json:"state"` // running | restored | failed
	Note      string      `json:"note,omitempty"`
	Docs      int         `json:"docs,omitempty"`
	cancel    context.CancelFunc
}

var msCaptures = struct {
	sync.Mutex
	m map[string]*msCapture
}{m: map[string]*msCapture{}}

func msCaptureStates(wsID string) []msCapture {
	msCaptures.Lock()
	defer msCaptures.Unlock()
	out := []msCapture{}
	for _, c := range msCaptures.m {
		if c.Workspace == wsID {
			out = append(out, *c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Started > out[j].Started })
	return out
}

// msPending is the file that says a capture changed settings and has not put them back.
// It is written before anything is changed and removed after the restore, so that a
// DBCanvas that stopped in between restores them when it starts again.
func msPendingPath(id string) string {
	dir, err := mdDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "capture-"+id+".json")
}

func (c *msCapture) persist() {
	if p := msPendingPath(c.ID); p != "" {
		os.MkdirAll(filepath.Dir(p), 0o700)
		if b, err := json.Marshal(c); err == nil {
			os.WriteFile(p, b, 0o600)
		}
	}
}

// msSet applies profiling settings to one database.
func msSet(ctx context.Context, cl *mongo.Client, db string, level, slowms int, sample float64) error {
	if sample <= 0 || sample > 1 {
		sample = 1
	}
	return cl.Database(db).RunCommand(ctx, bson.D{{Key: "profile", Value: level}, {Key: "slowms", Value: slowms}, {Key: "sampleRate", Value: sample}}).Err()
}

func (a *App) msRestoreAll(ws *mdWorkspace, c *msCapture) {
	failed := 0
	for _, rs := range c.Restore {
		n := ws.node(rs.Node)
		if n == nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		cl, closer, err := a.msClient(ctx, n)
		if err != nil {
			failed++
			cancel()
			continue
		}
		if msSet(ctx, cl, rs.Prev.DB, rs.Prev.Was, rs.Prev.SlowMS, rs.Prev.SampleRate) != nil {
			failed++
		}
		closer()
		cancel()
	}
	msCaptures.Lock()
	if failed > 0 {
		c.State = "failed"
		c.Note = fmt.Sprintf("%d setting(s) could not be put back: the node was not reachable. They are kept and tried again when DBCanvas next starts.", failed)
	} else {
		c.State = "restored"
	}
	msCaptures.Unlock()
	if failed == 0 {
		if p := msPendingPath(c.ID); p != "" {
			os.Remove(p)
		}
	} else {
		c.persist()
	}
}

// msRecoverPending restores what captures of an earlier run left changed.
func (a *App) msRecoverPending() {
	dir, err := mdDir()
	if err != nil {
		return
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), "capture-") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		c := &msCapture{}
		if err != nil || json.Unmarshal(b, c) != nil {
			continue
		}
		if ws := mdGet(c.Workspace); ws != nil {
			msCaptures.Lock()
			msCaptures.m[c.ID] = c
			msCaptures.Unlock()
			a.msRestoreAll(ws, c)
		}
	}
}

func (a *App) handleMDCapture(w http.ResponseWriter, r *http.Request) {
	ws, ok := a.mdOwned(w, r)
	if !ok {
		return
	}
	var in struct {
		Nodes   []string `json:"nodes"`
		Mode    string   `json:"mode"`
		SlowMS  int      `json:"slowms"`
		Sample  float64  `json:"sampleRate"`
		Seconds int      `json:"seconds"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.Nodes) == 0 {
		writeErr(w, http.StatusBadRequest, "nodes are required")
		return
	}
	if in.Mode != "collection" {
		in.Mode = "log"
	}
	if in.Seconds < 10 {
		in.Seconds = 60
	}
	if in.Seconds > 900 {
		in.Seconds = 900
	}
	if in.SlowMS < 0 {
		in.SlowMS = 0
	}
	if in.Sample <= 0 || in.Sample > 1 {
		in.Sample = 1
	}
	// Every operation into the log with no sampling fills a disk; refuse it.
	if in.SlowMS == 0 && in.Sample > 0.2 {
		writeErr(w, http.StatusBadRequest, "a threshold of 0 ms records every operation: give a sample rate of 0.2 or less with it")
		return
	}
	for _, c := range msCaptureStates(ws.ID) {
		if c.State == "running" {
			writeErr(w, http.StatusConflict, "a capture is already running on this workspace")
			return
		}
	}
	now := float64(time.Now().UnixMilli()) / 1000
	c := &msCapture{ID: fmt.Sprintf("c%d", time.Now().UnixNano()), Workspace: ws.ID, Mode: in.Mode, SlowMS: in.SlowMS, Sample: in.Sample,
		Started: now, Ends: now + float64(in.Seconds), State: "running"}
	level := 0
	if in.Mode == "collection" {
		level = 1
	}
	var errs []string
	for _, key := range in.Nodes {
		n := ws.node(key)
		if n == nil || n.NodeID == "" {
			continue
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		cl, closer, err := a.msClient(ctx, n)
		if err != nil {
			errs = append(errs, n.Label+": "+err.Error())
			cancel()
			continue
		}
		dbs := []string{"admin"}
		// The log threshold is the server's, so one database is enough; the profiler is
		// per database. A router has a log and no profiler.
		if in.Mode == "collection" && n.Kind != "mongos" {
			if dbs, err = msUserDBs(ctx, cl); err != nil {
				errs = append(errs, n.Label+": "+err.Error())
			}
		}
		lvl := level
		if n.Kind == "mongos" {
			lvl = 0
		}
		for _, db := range dbs {
			prev := msStatus(ctx, cl, db)
			c.Restore = append(c.Restore, msRestore{Node: key, Prev: prev})
			c.persist() // before the change, so that it can always be undone
			if err := msSet(ctx, cl, db, lvl, in.SlowMS, in.Sample); err != nil {
				errs = append(errs, n.Label+"/"+db+": "+err.Error())
			}
		}
		c.Nodes = append(c.Nodes, key)
		closer()
		cancel()
	}
	if len(c.Nodes) == 0 {
		a.msRestoreAll(ws, c)
		writeErr(w, http.StatusBadRequest, "no node could be set: "+strings.Join(errs, "; "))
		return
	}
	if len(errs) > 0 {
		c.Note = strings.Join(errs, "; ")
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	msCaptures.Lock()
	msCaptures.m[c.ID] = c
	msCaptures.Unlock()
	go func() {
		select {
		case <-ctx.Done():
		case <-time.After(time.Duration(in.Seconds) * time.Second):
		}
		// Read what the profiler collected before switching it off does not matter (the
		// documents stay), but before the next capture replaces them it does.
		if c.Mode == "collection" {
			total := 0
			for _, key := range c.Nodes {
				if n := ws.node(key); n != nil {
					rctx, rcancel := context.WithTimeout(context.Background(), 60*time.Second)
					docs, _ := a.msReadProfile(rctx, ws, n, c.Started-1)
					rcancel()
					total += docs
				}
			}
			msCaptures.Lock()
			c.Docs = total
			msCaptures.Unlock()
		}
		a.msRestoreAll(ws, c)
	}()
	writeJSON(w, http.StatusOK, c)
}

func (a *App) handleMDCaptureStop(w http.ResponseWriter, r *http.Request) {
	ws, ok := a.mdOwned(w, r)
	if !ok {
		return
	}
	msCaptures.Lock()
	for _, c := range msCaptures.m {
		if c.Workspace == ws.ID && c.State == "running" && c.cancel != nil {
			c.cancel()
		}
	}
	msCaptures.Unlock()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
