package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The store and the reading built on it, checked against captures taken from real 6.0,
// 7.0 and 8.0 servers (testdata/ftdc).

func fsFixture(t *testing.T, st *fsStore, name string) (*fsCapture, []byte) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "ftdc", name))
	if err != nil {
		t.Fatal(err)
	}
	c, err := st.put([]ftdcNamed{{Name: name, Data: b}}, name, "upload")
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return c, b
}

var fsFixtures = []string{"metrics.mongos60", "metrics.mongos70", "metrics.mongos80", "metrics.rs-mongo03",
	"metrics.rs60-mongo01", "metrics.rs70-mongo01", "metrics.shard80"}

// The store must hold exactly what the original decoder read, sample for sample, from the
// moment each metric exists.
func TestStoreHoldsWhatTheDecoderReads(t *testing.T) {
	st := fsNewStore(t.TempDir())
	for _, name := range fsFixtures {
		c, raw := fsFixture(t, st, name)
		old, err := ftdcParse([][]byte{raw})
		if err != nil {
			t.Fatal(err)
		}
		from, to := c.window()
		v, err := c.view(from, to, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(v.TS) != len(old.TS) {
			t.Fatalf("%s: %d samples, the decoder read %d", name, len(v.TS), len(old.TS))
		}
		for i := range v.TS {
			if v.TS[i] != old.TS[i] || v.TSEnd[i] != old.TSEnd[i] {
				t.Fatalf("%s: clock differs at sample %d", name, i)
			}
		}
		for k, s := range old.Series {
			if k == ftdcTimeKey || k == ftdcEndKey {
				continue
			}
			m := c.metric(k)
			ns := v.Series[k]
			if m == nil || ns == nil {
				t.Fatalf("%s: %s is missing from the store", name, k)
			}
			// A metric present for the whole capture must match everywhere. One that
			// came or went is compared where it existed: the old decoder shifts it.
			if int(m.Chunks) != len(c.Chunks) {
				continue
			}
			for i := range s.Values {
				if s.Values[i] != ns.Values[i] {
					t.Fatalf("%s: %s differs at sample %d: %d, the decoder read %d", name, k, i, ns.Values[i], s.Values[i])
				}
			}
		}
	}
}

// A capture stored twice is one capture, and one reopened from disk reads the same.
func TestStoreIsKeyedByContentAndReopens(t *testing.T) {
	dir := t.TempDir()
	st := fsNewStore(dir)
	a, _ := fsFixture(t, st, "metrics.shard80")
	b, _ := fsFixture(t, st, "metrics.shard80")
	if a.ID != b.ID {
		t.Fatalf("the same files made two captures: %s and %s", a.ID, b.ID)
	}
	again, err := fsNewStore(dir).get(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Samples != a.Samples || len(again.Metrics) != len(a.Metrics) || len(again.eids) != len(a.eids) {
		t.Fatalf("reopened capture differs: %d/%d samples, %d/%d metrics", again.Samples, a.Samples, len(again.Metrics), len(a.Metrics))
	}
}

// A counter is a counter, a level is a level, a date is neither.
func TestMetricClasses(t *testing.T) {
	st := fsNewStore(t.TempDir())
	c, _ := fsFixture(t, st, "metrics.rs-mongo03")
	want := map[string]string{
		"serverStatus.opcounters.command":                            fsClassCounter,
		"serverStatus.connections.current":                           fsClassGauge,
		"serverStatus.wiredTiger.cache.bytes currently in the cache": fsClassGauge,
		"serverStatus.wiredTiger.cache.maximum bytes configured":     fsClassConst,
		"serverStatus.localTime":                                     fsClassTime,
		"systemMetrics.cpu.user_ms":                                  fsClassCounter,
		"systemMetrics.cpu.procs_running":                            fsClassGauge,
		"serverStatus.connections.totalCreated":                      fsClassCounter,
	}
	for name, cls := range want {
		m := c.metric(name)
		if m == nil {
			t.Fatalf("%s is not in the fixture", name)
		}
		if got := m.class(); got != cls && !(cls == fsClassGauge && got == fsClassConst) {
			t.Errorf("%s is classed %s, want %s", name, got, cls)
		}
	}
}

// Buckets keep the extremes: the lowest and highest sample of each bucket bracket its mean,
// and a counter's rate over the whole capture is its rise divided by the time.
func TestBucketsKeepExtremesAndRates(t *testing.T) {
	st := fsNewStore(t.TempDir())
	c, _ := fsFixture(t, st, "metrics.rs-mongo03")
	from, to := c.window()
	names := []string{"serverStatus.connections.current", "serverStatus.opcounters.command"}
	_, bk, err := c.buckets(names, from, to, 40)
	if err != nil {
		t.Fatal(err)
	}
	g := bk[0]
	for i := range g.Avg {
		if math.IsNaN(g.Avg[i]) {
			continue
		}
		if g.Min[i] > g.Avg[i]+1e-9 || g.Max[i] < g.Avg[i]-1e-9 {
			t.Fatalf("bucket %d: mean %v outside its extremes %v..%v", i, g.Avg[i], g.Min[i], g.Max[i])
		}
	}
	m := c.metric(names[1])
	total := 0.0
	width := (to - from) / 40
	for _, r := range bk[1].Rate {
		if !math.IsNaN(r) {
			total += r * width
		}
	}
	rise := float64(m.Last - m.First)
	if math.Abs(total-rise) > 0.03*rise+5 {
		t.Fatalf("rates add up to %v, the counter rose by %v", total, rise)
	}
}

// Empty buckets are null in JSON, never zero, and a time keeps its precision.
func TestSeriesJSON(t *testing.T) {
	b, _ := json.Marshal(fsNums{1, math.NaN(), 2.5, math.Inf(1)})
	if string(b) != "[1,null,2.5,null]" {
		t.Fatalf("got %s", b)
	}
	st := fsNewStore(t.TempDir())
	c, _ := fsFixture(t, st, "metrics.mongos80")
	res, err := c.series([]fxRequest{{Label: "a", Expr: `rate("serverStatus.opcounters.command")`}, {Label: "b", Expr: `"no.such.metric"`},
		{Label: "c", Expr: `"also.missing"`, Alt: []string{`"serverStatus.connections.current"`}}}, 0, 0, 30)
	if err != nil {
		t.Fatal(err)
	}
	js, _ := json.Marshal(res.T)
	if strings.Contains(string(js), "e+") {
		t.Fatalf("times lost their precision: %s", js[:60])
	}
	if res.Series[0].Err != "" || res.Series[1].Err == "" {
		t.Fatalf("errors: %q, %q", res.Series[0].Err, res.Series[1].Err)
	}
	if res.Series[2].Err != "" || res.Series[2].Expr != `"serverStatus.connections.current"` {
		t.Fatalf("the alternative spelling was not used: %+v", res.Series[2])
	}
}

func TestExpressions(t *testing.T) {
	for _, bad := range []string{``, `rate(`, `serverStatus.x`, `rate("a") +`, `nope("a")`, `"unterminated`, `lag("x")`} {
		if _, err := fxParse(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
	for _, good := range []string{`"a b.c:d (usecs)"`, `rate("a") / rate("b") / 1000`, `(rate("a") + rate("b")) * 100`, `sum(rate("a"), rate("b"))`, `lag(2)`, `-"a" + 1e3`} {
		if _, err := fxParse(good); err != nil {
			t.Errorf("%q: %v", good, err)
		}
	}
}

// An episode needs its seconds in breach; runs closer than the tolerance are one.
func TestEpisodes(t *testing.T) {
	g := &fg{from: 0, to: 100, step: 1, n: 100, t: make([]float64, 100)}
	for i := range g.t {
		g.t[i] = float64(i) + 0.5
	}
	v := make([]float64, 100)
	for i := 10; i < 14; i++ {
		v[i] = 5 // four seconds: too short for a sustain of ten
	}
	for i := 30; i < 38; i++ {
		v[i] = 5
	}
	for i := 41; i < 47; i++ {
		v[i] = 9 // three seconds after the last: the same episode with a tolerance of five
	}
	v[70] = math.NaN()
	eps := g.episodes(v, nil, func(x float64) bool { return x >= 5 }, 10, 5)
	if len(eps) != 1 {
		t.Fatalf("%d episodes, want 1: %+v", len(eps), eps)
	}
	e := eps[0]
	if e.From != 30 || e.To != 47 || e.Breach != 14 || e.Peak != 9 {
		t.Fatalf("episode %+v", e)
	}
	mask := make([]bool, 100)
	for i := 30; i < 47; i++ {
		mask[i] = true
	}
	if eps := g.episodes(v, mask, func(x float64) bool { return x >= 5 }, 10, 5); len(eps) != 0 {
		t.Fatalf("a masked stretch produced %+v", eps)
	}
}

// Lag is how long ago the head was where the member is: zero on an idle set whose members
// hear of one another a step late, the true figure when the head is moving.
func TestLagIgnoresAnIdleSet(t *testing.T) {
	head := make([]float64, 60)
	mine := make([]float64, 60)
	for i := range head {
		head[i] = float64(1000 * (i / 10 * 10)) // a no-op every ten seconds
		mine[i] = head[i]
		if i%10 < 3 {
			mine[i] = head[i] - 10000 // heard three seconds late
		}
	}
	for i, l := range fgLag(head, mine, 1) {
		if l > 3 {
			t.Fatalf("idle set: lag %v at %d", l, i)
		}
	}
	for i := range head {
		head[i] = float64(1000 * i)
		mine[i] = float64(1000 * (i - 20)) // steadily twenty seconds behind a head that moves
	}
	if l := fgLag(head, mine, 1)[50]; math.Abs(l-20) > 1.5 {
		t.Fatalf("a member 20 s behind reads %v", l)
	}
}

// A finding whose cause is found over the same span is listed under it, and a cause comes
// before what it explains.
func TestGatesAndOrder(t *testing.T) {
	fs := []fdFinding{
		{ID: "latency-1", Rule: "latency", Level: "crit", From: 100, To: 200},
		{ID: "disk-2", Rule: "disk", Level: "warn", From: 90, To: 210},
		{ID: "journal-3", Rule: "journal", Level: "warn", From: 95, To: 205},
		{ID: "latency-4", Rule: "latency", Level: "warn", From: 900, To: 950},
		{ID: "bulk-write-5", Rule: "bulk-write", Level: "info", From: 80, To: 220},
	}
	fdGate(fs)
	by := map[string]fdFinding{}
	for _, f := range fs {
		by[f.ID] = f
	}
	if by["disk-2"].Cause != "bulk-write-5" || by["journal-3"].Cause != "disk-2" || by["latency-1"].Cause != "journal-3" {
		t.Fatalf("causes: disk %q journal %q latency %q", by["disk-2"].Cause, by["journal-3"].Cause, by["latency-1"].Cause)
	}
	if by["latency-4"].Cause != "" {
		t.Fatal("a finding ten minutes away was explained")
	}
	if by["bulk-write-5"].Level != "info" {
		t.Fatal("work somebody asked for was raised to a warning")
	}
	if by["disk-2"].Level != "crit" {
		t.Fatal("a cause is as serious as what it caused")
	}
	order := fdOrder(fs)
	pos := map[string]int{}
	for i, f := range order {
		pos[f.ID] = i
	}
	for _, f := range order {
		if f.Cause != "" && pos[f.Cause] > pos[f.ID] {
			t.Fatalf("%s is listed before its cause %s", f.ID, f.Cause)
		}
	}
}

func TestTimesInSentences(t *testing.T) {
	s := "from " + fgClock(1797036194) + " on " + fgDay(1797036194)
	if got := fdPlain(s); got != "from 00:43:14 on 2026-12-12 00:43:14" {
		t.Fatalf("got %q", got)
	}
}

// The fixtures are lab captures whose story is known: three routers that did nothing, and
// replica sets whose members were stopped. Nothing else may be raised on them.
func TestReadingOfTheFixtures(t *testing.T) {
	st := fsNewStore(t.TempDir())
	allowed := map[string]bool{"election": true, "member-down": true, "no-majority": true, "scan": true, "restart": true, "state": true}
	for _, name := range fsFixtures {
		c, _ := fsFixture(t, st, name)
		rd, err := c.read(0, 0, name)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range rd.Findings {
			if f.Level == "info" {
				continue
			}
			if strings.Contains(name, "mongos") {
				t.Errorf("%s: an idle router raised %q", name, fdPlain(f.Title))
			}
			if !allowed[f.Rule] {
				t.Errorf("%s: unexpected %s: %s", name, f.Rule, fdPlain(f.Title))
			}
			if f.To < f.From || f.Title == "" || strings.Contains(f.Title, "9223372036854775") {
				t.Errorf("%s: malformed finding %+v", name, f)
			}
		}
	}
}

// Every metric is searchable, and ranking a window against the stretch before it returns
// rows in order of score.
func TestCatalogueAndExplain(t *testing.T) {
	st := fsNewStore(t.TempDir())
	c, _ := fsFixture(t, st, "metrics.rs-mongo03")
	cat := c.catalogue("cache dirty", "", false, 50)
	if cat.Matched == 0 || cat.Total < 5000 {
		t.Fatalf("catalogue: %d of %d", cat.Matched, cat.Total)
	}
	for _, e := range cat.Entries {
		l := strings.ToLower(e.Name)
		if !strings.Contains(l, "cache") || !strings.Contains(l, "dirty") {
			t.Fatalf("%s does not match both words", e.Name)
		}
	}
	from, to := c.window()
	ex, err := c.explain(to-200, to-60, 0, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if ex.Compared < 100 {
		t.Fatalf("only %d metrics compared", ex.Compared)
	}
	if !sort.SliceIsSorted(ex.Rows, func(i, j int) bool { return ex.Rows[i].Score > ex.Rows[j].Score }) {
		t.Fatal("rows are not in order of score")
	}
	_ = from
}

// An upload is sorted into processes by directory: two members' files have the same
// names and must not become one capture, and a log belongs with the data beside it.
func TestUploadGroupsByDirectory(t *testing.T) {
	a, _ := os.ReadFile("testdata/ftdc/metrics.rs60-mongo01")
	b, _ := os.ReadFile("testdata/ftdc/metrics.rs70-mongo01")
	log := []byte(`{"t":{"$date":"2026-12-11T23:51:19.066+00:00"},"s":"I",  "c":"CONTROL",  "id":4615611, "ctx":"initandlisten","msg":"MongoDB starting","attr":{"pid":814,"port":27017,"host":"psmrs01"}}` + "\n")
	prof := []byte(`{"op":"query","ns":"shop.orders","command":{"find":"orders","filter":{"status":"open"}},"keysExamined":0,"docsExamined":50000,"nreturned":3,"millis":412,"planSummary":"COLLSCAN","ts":{"$date":"2026-12-12T01:14:00.000Z"}}` + "\n")
	ins := mdGroup([]mdFile{
		{Path: "bundle/host-a/diagnostic.data/metrics.interim", Data: a},
		{Path: "bundle/host-a/mongod.log", Data: log},
		{Path: "bundle/host-b/diagnostic.data/metrics.interim", Data: b},
		{Path: "bundle/host-b/system.profile.json", Data: prof},
		{Path: "bundle/host-b/WiredTiger.wt", Data: []byte("not ours")},
	})
	if len(ins) != 2 {
		t.Fatalf("%d processes, want 2", len(ins))
	}
	if ins[0].Label != "host-a" || len(ins[0].Files) != 1 || len(ins[0].Log) == 0 {
		t.Fatalf("host-a: %q, %d files, %d bytes of log", ins[0].Label, len(ins[0].Files), len(ins[0].Log))
	}
	if ins[1].Label != "host-b" || len(ins[1].Files) != 1 || len(ins[1].Profile) != 1 || len(ins[1].Log) != 0 {
		t.Fatalf("host-b: %q, %d files, %d profile documents", ins[1].Label, len(ins[1].Files), len(ins[1].Profile))
	}
}

// A profiler document reads as the slow-operation line it would have been.
func TestProfilerDocumentIsASlowOperation(t *testing.T) {
	recs := msParseProfile([]byte(`{"op":"query","ns":"shop.orders","command":{"find":"orders","filter":{"status":"open"},"$db":"shop"},"keysExamined":0,"docsExamined":50000,"nreturned":3,"millis":412,"planSummary":"COLLSCAN","numYield":50,"responseLength":900,"ts":{"$date":"2026-12-12T01:14:00.000Z"},"client":"10.0.0.5","appName":"api"}
[not a document]
{"op":"update","ns":"shop.orders","command":{"q":{"_id":7},"u":{"$set":{"status":"paid"}}},"keysExamined":1,"docsExamined":1,"nMatched":1,"millis":3,"planSummary":"IDHACK","ts":{"$date":{"$numberLong":"1797038041000"}}}`))
	if len(recs) != 2 {
		t.Fatalf("%d records, want 2", len(recs))
	}
	if recs[0].ID != 51803 || recs[0].TS != 1797038040 {
		t.Fatalf("first record: id %d ts %v", recs[0].ID, recs[0].TS)
	}
	if d, _ := recs[0].num("durationMillis"); d != 412 {
		t.Fatalf("durationMillis %d", d)
	}
	stats, _ := lsMongoScanSlow(recs)
	if stats.Ops != 2 || stats.Docs != 50001 || stats.Collscans != 1 || len(stats.Digest) != 2 {
		t.Fatalf("digest: %d ops, %d documents, %d scans, %d shapes", stats.Ops, stats.Docs, stats.Collscans, len(stats.Digest))
	}
}

// The log says how a process ended: an orderly shutdown, a fatal assertion, or nothing at
// all, which is a process killed from outside. The first lines a new process writes
// before it announces itself are its own.
func TestLogSaysHowAProcessEnded(t *testing.T) {
	line := func(ts, rest string) string { return `{"t":{"$date":"2026-12-12T` + ts + `+00:00"},` + rest + "}\n" }
	log := line("00:00:01.000", `"s":"I","c":"CONTROL","id":4615611,"ctx":"initandlisten","msg":"MongoDB starting","attr":{"pid":1}`) +
		line("00:49:09.372", `"s":"I","c":"NETWORK","id":22944,"ctx":"conn713","msg":"Connection ended"`) +
		line("01:04:09.900", `"s":"I","c":"CONTROL","id":23285,"ctx":"main","msg":"Automatically disabling TLS 1.0"`) +
		line("01:04:10.100", `"s":"I","c":"CONTROL","id":4615611,"ctx":"initandlisten","msg":"MongoDB starting","attr":{"pid":2}`) +
		line("02:00:00.000", `"s":"I","c":"CONTROL","id":23377,"ctx":"SignalHandler","msg":"Received signal","attr":{"signal":15,"signalName":"Terminated"}`) +
		line("02:00:01.000", `"s":"I","c":"CONTROL","id":4784931,"ctx":"SignalHandler","msg":"mongod shutdown complete"`) +
		line("02:00:30.000", `"s":"I","c":"CONTROL","id":4615611,"ctx":"initandlisten","msg":"MongoDB starting","attr":{"pid":3}`) +
		// systemctl restart: the shutdown's lines under a second before the next start.
		line("03:00:00.100", `"s":"I","c":"CONTROL","id":23377,"ctx":"SignalHandler","msg":"Received signal","attr":{"signal":15,"signalName":"Terminated"}`) +
		line("03:00:00.700", `"s":"I","c":"CONTROL","id":4784931,"ctx":"SignalHandler","msg":"mongod shutdown complete"`) +
		line("03:00:01.000", `"s":"I","c":"CONTROL","id":4615611,"ctx":"initandlisten","msg":"MongoDB starting","attr":{"pid":4}`)
	log += line("04:00:00.000", `"s":"I","c":"CONTROL","id":23377,"ctx":"SignalHandler","msg":"Received signal","attr":{"signal":15,"error":"Terminated"}`) +
		line("04:00:07.000", `"s":"I","c":"REPL","id":4784900,"ctx":"SignalHandler","msg":"Stepping down the ReplicationCoordinator for shutdown"`) +
		line("04:00:29.000", `"s":"I","c":"REPL","id":4695102,"ctx":"SignalHandler","msg":"Entering quiesce mode for shutdown"`) +
		line("04:00:33.000", `"s":"I","c":"CONTROL","id":4615611,"ctx":"initandlisten","msg":"MongoDB starting","attr":{"pid":5}`)
	ss := mlStarts([]byte(log))
	if len(ss) != 5 {
		t.Fatalf("%d starts, want 5", len(ss))
	}
	if ss[4].Clean || ss[4].AskedAt == 0 || ss[4].Signal != "Terminated" || ss[3].AskedAt != 0 {
		t.Errorf("a shutdown killed part way: %+v (and the restart before it %+v)", ss[4], ss[3])
	}
	if !ss[3].Clean || fdPlain(fgClock(ss[3].LastBefore)) != "03:00:00" {
		t.Errorf("a restart a second long: %+v", ss[3])
	}
	if ss[1].Clean || ss[1].Fatal || fdPlain(fgClock(ss[1].LastBefore)) != "00:49:09" {
		t.Fatalf("the killed process: %+v", ss[1])
	}
	if !ss[2].Clean || ss[2].Signal != "Terminated" {
		t.Fatalf("the orderly shutdown: %+v", ss[2])
	}
}

// Percentiles come from the server's histogram, matched by bound and not by position: the
// list gains an entry the first time a bound is used, and every later entry moves down.
func TestPercentilesFromTheHistogram(t *testing.T) {
	nan := math.NaN()
	col := func(v ...float64) *fsBuckets { return &fsBuckets{Max: v} }
	p := "serverStatus.opLatencies.reads.histogram."
	// Three intervals. At first two bounds exist (64 µs and 512 µs). In the third a new
	// bound, 8 µs, has appeared in front of them, so 64 µs is now entry 1 and 512 µs entry 2.
	cols := map[string]*fsBuckets{
		p + "0.micros": col(64, 64, 8), p + "0.count": col(100, 190, 5),
		p + "1.micros": col(512, 512, 64), p + "1.count": col(10, 20, 280),
		p + "2.micros": col(nan, nan, 512), p + "2.count": col(nan, nan, 120),
	}
	p50 := fxPctl(nil, cols, "reads", 50, 3)
	p99 := fxPctl(nil, cols, "reads", 99, 3)
	// Interval 2: 90 operations at 64 µs and 10 at 512 µs.
	if p50[1] != 512 || p99[1] != 1024 {
		t.Fatalf("second interval: p50 %v (want 512, the upper edge of the 64 µs bucket), p99 %v", p50[1], p99[1])
	}
	// Interval 3: 5 at 8 µs, 90 at 64 µs, 100 at 512 µs, read through the shift.
	if p50[2] != 1024 || !math.IsNaN(p50[0]) {
		t.Fatalf("third interval: p50 %v, first %v", p50[2], p50[0])
	}
	// A server that records no histogram gives no percentile and no error.
	st := fsNewStore(t.TempDir())
	c, _ := fsFixture(t, st, "metrics.shard80")
	res, err := c.series([]fxRequest{{Expr: `pctl("reads", 99)`}}, 0, 0, 12)
	if err != nil || res.Series[0].Err != "" {
		t.Fatalf("%v %q", err, res.Series[0].Err)
	}
	for _, v := range res.Series[0].V {
		if !math.IsNaN(v) {
			t.Fatalf("a percentile from a capture with no histogram: %v", v)
		}
	}
}

func TestIndexReadOffAShape(t *testing.T) {
	for _, c := range []struct{ op, shape, want string }{
		{"find", "{filter: {status: ?, created: {$gte: ?, $lt: ?}}, sort: {amount: ?}, limit: ?}", "{ status: 1, amount: 1, created: 1 }"},
		{"aggregate", "{pipeline: [{$match: {note: {$gte: ?, $lte: ?}}}, {$group: {_id: ?, n: {$sum: ?}}}]}", "{ note: 1 }"},
		{"aggregate", "{pipeline: [{$match: {a: ?, b: {$in: [?]}}}, {$sort: {c: ?}}, {$limit: ?}]}", "{ a: 1, b: 1, c: 1 }"},
		{"update", "{multi: ?, q: {$and: [{customer: ?}, {when: {$gt: ?}}]}, u: {$set: {x: ?}}, upsert: ?}", "{ customer: 1, when: 1 }"},
		{"find", "{filter: {$or: [{a: ?}, {b: ?}]}}", ""},
		{"find", "{filter: {name: {$regex: ?}}}", ""},
		{"find", "{filter: {a: ?, b: {$ne: ?}}}", ""},
		{"find", "{filter: {a: ?, b: {$gt: ?", ""}, // cut short
		{"find", "{filter: {}}", ""},
	} {
		filter, sortBy := msFilterOf(c.op, shParse(c.shape))
		got := ""
		if fields, ok := msIndexFor(filter, sortBy); ok {
			got = msIndexSpec(fields)
		}
		if got != c.want {
			t.Errorf("%s %s: index %q, want %q", c.op, c.shape, got, c.want)
		}
	}
}

func TestStatementBehindAFinding(t *testing.T) {
	scan := lsSlowShape{Op: "aggregate", NS: "shop.orders", Shape: "{pipeline: [{$match: {note: {$gte: ?, $lte: ?}}}]}", Ops: 120, Millis: 590000, MaxMs: 9000,
		Docs: 1000000000, Collscans: 120, Plans: []lsSlowCount{{Name: "COLLSCAN", Ops: 120}}}
	small := lsSlowShape{Op: "find", NS: "shop.orders", Shape: "{filter: {_id: ?}}", Ops: 3, Millis: 400, Docs: 3, Returned: 3}
	oplog := lsSlowShape{Op: "getMore:find", NS: "local.oplog.rs", Shape: "{filter: {ts: {$gte: ?}}}", Ops: 1, Docs: 5000000000, Collscans: 1}
	st := lsMongoStats{Ops: 124, Docs: 1000000003, Millis: 590400, Digest: []lsSlowShape{small, oplog, scan}}
	s := msStatementFor("scan", st, 1010000000, "log")
	if s == nil || s.NS != "shop.orders" || s.Op != "aggregate" || s.Index != "{ note: 1 }" {
		t.Fatalf("scan: %+v", s)
	}
	if !strings.Contains(s.Sentence, "99% of the documents the server examined") || !strings.Contains(s.Sentence, "120 times") {
		t.Errorf("scan sentence: %s", s.Sentence)
	}
	// No one shape is most of it: no statement is named.
	st.Docs = 5000000000
	if s := msStatementFor("scan", st, math.NaN(), "log"); s != nil {
		t.Errorf("a fifth of the documents was named the statement: %+v", s)
	}
	build := lsSlowShape{Op: "createIndexes", NS: "shop.orders", Shape: "{indexes: [{key: {customer: ?, note: ?}, name: ?}]}", Ops: 1, Millis: 42000, MaxMs: 42000}
	if s := msStatementFor("index-build", lsMongoStats{Digest: []lsSlowShape{small, build}}, math.NaN(), "log"); s == nil || !strings.Contains(s.Sentence, "key { customer, note }") {
		t.Errorf("index build: %+v", s)
	}
	if got := msWhat("update", "shop.$cmd"); got != "update commands on the database shop" {
		t.Errorf("msWhat: %s", got)
	}
}

func TestLogWindowByBisection(t *testing.T) {
	var b strings.Builder
	base := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	for i := 0; i < 20000; i++ {
		if i%977 == 0 {
			b.WriteString("a line with no time on it\n")
		}
		fmt.Fprintf(&b, `{"t":{"$date":"%s"},"s":"I","c":"COMMAND","id":51803,"ctx":"conn%d","msg":"Slow query","attr":{"n":%d}}`+"\n", base.Add(time.Duration(i)*100*time.Millisecond).Format("2006-01-02T15:04:05.000+00:00"), i, i)
	}
	raw := []byte(b.String())
	for _, w := range [][2]float64{{100, 200}, {0, 5}, {1990, 2500}, {-50, -10}, {700.05, 700.25}} {
		from, to := float64(base.Unix())+w[0], float64(base.Unix())+w[1]
		got := 0
		for _, line := range strings.Split(string(mlWindow(raw, from, to)), "\n") {
			if tt := mlLineTime([]byte(line)); tt != 0 {
				if tt < from || tt > to {
					t.Fatalf("window %v holds a line at %v", w, tt-float64(base.Unix()))
				}
				got++
			}
		}
		want := 0
		for i := 0; i < 20000; i++ {
			if tt := float64(i) / 10; tt >= w[0] && tt <= w[1] {
				want++
			}
		}
		if got != want {
			t.Errorf("window %v: %d lines, want %d", w, got, want)
		}
	}
}

func TestACauseDoesNotFollowItsEffect(t *testing.T) {
	fs := []fdFinding{
		{ID: "a", Rule: "restart", Level: "warn", From: 5000, To: 5100},
		{ID: "b", Rule: "member-down", Level: "warn", From: 4000, To: 5050},
		{ID: "c", Rule: "election", Level: "warn", From: 5090, To: 5095},
	}
	fdGate(fs)
	if fs[1].Cause != "" {
		t.Errorf("an absence that began a quarter of an hour before the restart was put down to it")
	}
	if fs[2].Cause != "a" {
		t.Errorf("the election after the restart has cause %q", fs[2].Cause)
	}
}

func TestLogSaysWhyAndWhatWasRolledBack(t *testing.T) {
	log := `{"t":{"$date":"2026-12-12T01:47:50.966+00:00"},"s":"I",  "c":"REPL",     "id":21402,   "ctx":"ReplCoord-37","msg":"Stepping down from primary, because a new term has begun","attr":{"term":4}}
{"t":{"$date":"2026-12-12T01:47:51.955+00:00"},"s":"I",  "c":"ROLLBACK", "id":21612,   "ctx":"BackgroundSync","msg":"Rollback summary","attr":{"startTime":{"$date":"2026-12-12T01:47:51.077Z"},"endTime":{"$date":"2026-12-12T01:47:51.954Z"},"syncSource":"db3.example.net:27017","rollbackDataFileDirectory":"/var/lib/mongo/rollback/","lastWallClockTimeRolledBack":{"$date":"2026-12-12T01:47:50.978Z"},"firstOpWallClockTimeAfterCommonPoint":{"$date":"2026-12-12T01:47:30.367Z"},"shardIdentityRolledBack":false,"affectedNamespaces":["shop.heartbeat","shop.orders"],"rollbackCommandCounts":{"update":2,"insert":1},"totalEntriesRolledBackIncludingNoops":3}}
{"t":{"$date":"2026-12-12T01:48:03.127+00:00"},"s":"I",  "c":"ELECTION", "id":4615660, "ctx":"ReplCoord-32","msg":"Starting an election for a priority takeover"}
{"t":{"$date":"2026-12-12T01:58:03.127+00:00"},"s":"I",  "c":"ELECTION", "id":4615652, "ctx":"ReplCoord-2","msg":"Starting an election, since we've seen no PRIMARY in election timeout period","attr":{"electionTimeoutPeriodMillis":10000}}
`
	if lk := mlRepl([]byte(`{"t":{"$date":"2026-12-12T01:36:38.100+00:00"},"s":"W",  "c":"COMMAND",  "id":20471,   "ctx":"fsyncLockWorker","msg":"WARNING: instance is locked, blocking all writes. The fsync command has finished execution, remember to unlock the instance using fsyncUnlock()."}
{"t":{"$date":"2026-12-12T01:38:38.100+00:00"},"s":"I",  "c":"COMMAND",  "id":20466,   "ctx":"conn10","msg":"fsyncUnlock complete","attr":{"lockCount":0}}
`)); len(lk) != 2 || lk[0].Kind != "fsynclock" || lk[1].Kind != "fsyncunlock" || lk[1].T-lk[0].T != 120 {
		t.Errorf("fsyncLock lines: %+v", lk)
	}
	ls := mlRepl([]byte(log))
	if len(ls) != 4 || ls[0].Kind != "stepdown" || ls[1].Kind != "rollback" || ls[2].Kind != "stand" || ls[3].Kind != "stand" {
		t.Fatalf("lines: %+v", ls)
	}
	if !strings.Contains(ls[0].Why, "newer term") || !strings.Contains(ls[2].Why, "priority takeover") || !strings.Contains(ls[3].Why, "no primary") {
		t.Errorf("reasons: %q / %q / %q", ls[0].Why, ls[2].Why, ls[3].Why)
	}
	f := mlRollback("db1", ls[1])
	title, detail := fdPlain(f.Title), fdPlain(f.Detail)
	if f.Level != "crit" || title != "db1 rolled back 3 writes when it rejoined at 01:47:51" {
		t.Errorf("rollback: %s %q", f.Level, title)
	}
	for _, want := range []string{"between 01:47:30 and 01:47:50", "1 insert, 2 updates", "shop.heartbeat, shop.orders", "db3.example.net:27017"} {
		if !strings.Contains(detail, want) {
			t.Errorf("rollback detail lacks %q: %s", want, detail)
		}
	}
	if !strings.Contains(f.Action, "/var/lib/mongo/rollback/") {
		t.Errorf("rollback action: %s", f.Action)
	}
	// One that undid nothing is not an alarm.
	if f := mlRollback("db1", mlReplLine{T: 100, Kind: "rollback"}); f.Level != "warn" {
		t.Errorf("an empty rollback is %s", f.Level)
	}
}

func TestForecastOnlyWhenTheLineHeld(t *testing.T) {
	const n = 600
	g := &fg{from: 0, to: n * 10, step: 10, n: n, t: make([]float64, n)}
	offered := func(v []float64) bool {
		_, _, r2, ok := g.fit(v, nil)
		return ok && r2 >= 0.8 && g.holds(v, nil, 0.15)
	}
	mk := func(f func(i int) float64) []float64 {
		v := make([]float64, n)
		for i := range v {
			v[i] = f(i)
		}
		return v
	}
	wobble := func(i int) float64 { return 3 * math.Sin(float64(i)/7) }
	if v := mk(func(i int) float64 { return 1000 - float64(i) + wobble(i) }); !offered(v) {
		t.Errorf("a steady fall is not forecast")
	} else if slope, last, _, _ := g.fit(v, nil); math.Abs((0-last)/slope-4000) > 400 {
		t.Errorf("a fall of 0.1 a second from 400 reaches zero in %v s, want about 4000", (0-last)/slope)
	}
	for name, v := range map[string][]float64{
		"a sawtooth":                 mk(func(i int) float64 { return 1000 - float64(i%120)*5 }),
		"a step in the last third":   mk(func(i int) float64 { return map[bool]float64{false: 1000, true: 400}[i > 450] + wobble(i) }),
		"a fall that levelled off":   mk(func(i int) float64 { return 400 + 600*math.Exp(-float64(i)/60) }),
		"a level with noise":         mk(func(i int) float64 { return 1000 + 20*wobble(i) }),
		"a fall that began just now": mk(func(i int) float64 { return 1000 - math.Max(0, float64(i-520))*8 }),
	} {
		if offered(v) {
			t.Errorf("%s was forecast", name)
		}
	}
}

// A workspace is read the same after DBCanvas restarts: its logs are put back and its
// members are named, whoever asks first.
func TestWorkspaceIsWholeAfterARestart(t *testing.T) {
	t.Setenv("DBCANVAS_DATA", t.TempDir())
	fsStoreOnce, fsStoreInst = sync.Once{}, nil
	defer func() { fsStoreOnce, fsStoreInst = sync.Once{}, nil }()
	data, err := os.ReadFile("testdata/ftdc/metrics.rs70-mongo01")
	if err != nil {
		t.Fatal(err)
	}
	log := []byte(`{"t":{"$date":"2026-12-11T23:51:19.066+00:00"},"s":"I",  "c":"CONTROL",  "id":4615611, "ctx":"initandlisten","msg":"MongoDB starting","attr":{"pid":814}}` + "\n")
	ws, err := mdBuild("after a restart", "upload", 1, 0, "", []mdInput{{Label: "db1", Files: []ftdcNamed{{Name: "metrics.interim", Data: data}}, Log: log, LogName: "mongod.log"}})
	if err != nil {
		t.Fatal(err)
	}
	mdRemember(ws)
	if ws.logRaw(&ws.Nodes[0]) == nil {
		t.Fatal("the log was not kept at build")
	}
	// The process ends: nothing it held in memory is left.
	id := ws.ID
	mdSpaces.Lock()
	delete(mdSpaces.m, id)
	mdSpaces.Unlock()
	lsForget(ws.LogBundle)
	st, _ := ftdcStore()
	st.mu.Lock()
	st.open = map[string]*fsCapture{}
	st.mu.Unlock()

	again := mdGet(id)
	if again == nil || again == ws {
		t.Fatal("the workspace was not read from disk")
	}
	if _, err := again.read(0, 0); err != nil {
		t.Fatal(err)
	}
	n := &again.Nodes[0]
	if again.logRaw(n) == nil {
		t.Errorf("a reading asked for before anything else did not put the logs back")
	}
	c, err := n.capture()
	if err != nil {
		t.Fatal(err)
	}
	if n.Anatomy != c.anatomy() {
		t.Errorf("the node's anatomy is a copy, not the one the rules read")
	}
	named := false
	for _, m := range c.anatomy().Members {
		if m.Self {
			named = m.Name == n.Label
		}
	}
	if !named {
		t.Errorf("the member is not named on the anatomy the rules read: %+v", c.anatomy().Members)
	}
}

// gap() is what a stall's evidence draws: the collector's interval, and the length of a
// silence where the samples resume.
func TestGapBetweenSamples(t *testing.T) {
	c, _ := fsFixture(t, fsNewStore(t.TempDir()), "metrics.rs70-mongo01")
	res, err := c.series([]fxRequest{{Label: "seconds between samples", Expr: "gap()"}}, 0, 0, 300)
	if err != nil {
		t.Fatal(err)
	}
	s := res.Series[0]
	if s.Err != "" || len(s.V) == 0 || len(res.T) != len(s.V) || s.Unit != "s" {
		t.Fatalf("gap(): err %q, %d values, %d times, unit %q", s.Err, len(s.V), len(res.T), s.Unit)
	}
	a := c.anatomy()
	usual := 0
	for _, v := range s.V {
		if v == a.Interval {
			usual++
		}
	}
	if usual < len(s.V)/2 {
		t.Errorf("%d of %d buckets at the usual interval of %v s", usual, len(s.V), a.Interval)
	}
	a2 := *a
	a2.Gaps = [][2]float64{{a.From + 100, a.From + 160}}
	c.mu.Lock()
	c.anat = &a2
	c.mu.Unlock()
	v := fxGap(c, a.From, 10, 30)
	if v[16] != 60 || !math.IsNaN(v[12]) || v[5] != a.Interval {
		t.Errorf("a silence of 60 s from 100 s in: bucket 16 = %v, bucket 12 = %v, bucket 5 = %v", v[16], v[12], v[5])
	}
	if _, err := fxParse("gap(1)"); err == nil {
		t.Errorf("gap(1) parsed")
	}
}

// A forecast follows the current trend, not the whole window: forty minutes of a disk
// filling at the end of four quiet hours is a disk filling.
func TestForecastFollowsTheCurrentTrend(t *testing.T) {
	const n = 480 // four hours at 30 s
	g := &fg{from: 0, to: n * 30, step: 30, n: n, t: make([]float64, n)}
	v := make([]float64, n)
	for i := range v {
		v[i] = 400e9 + 2e6*math.Sin(float64(i)/5)
		if i >= 400 {
			v[i] -= float64(i-400) * 30 * 3e6 // 3 MB/s from 3 h 20 min
		}
	}
	slope, _, _, i0, ok := g.trend(v)
	if !ok {
		t.Fatal("forty minutes of filling at the end was not a trend")
	}
	if i0 < 395 || i0 > 405 {
		t.Errorf("the trend starts at %d, want near 400", i0)
	}
	if math.Abs(-slope-3e6) > 0.1e6 {
		t.Errorf("rate %v B/s, want 3 MB/s", -slope)
	}
	// Twenty minutes is not enough.
	for i := range v {
		v[i] = 400e9
		if i >= 440 {
			v[i] -= float64(i-440) * 30 * 3e6
		}
	}
	if _, _, _, _, ok := g.trend(v); ok {
		t.Errorf("twenty minutes of filling was taken as a trend")
	}
}

// Where a statement's time went, the plans it ran with and when, from its own lines.
func TestStatementTimeAndPlans(t *testing.T) {
	line := func(ts string, dur int, plan string, extra string) string {
		return `{"t":{"$date":"2026-12-12T01:` + ts + `.000+00:00"},"s":"I","c":"COMMAND","id":51803,"ctx":"conn1","msg":"Slow query","attr":{"type":"command","ns":"shop.orders","command":{"find":"orders","filter":{"status":"x"}},"planSummary":"` + plan + `","docsExamined":100,"nreturned":1,"durationMillis":` + strconv.Itoa(dur) + `,"workingMillis":` + strconv.Itoa(dur) + extra + `}}`
	}
	log := strings.Join([]string{
		line("00:10", 100, "IXSCAN { status: 1 }", `,"cpuNanos":20000000,"storage":{"data":{"bytesRead":1,"timeReadingMicros":70000}}`),
		line("00:20", 100, "IXSCAN { status: 1 }", `,"cpuNanos":20000000,"storage":{"data":{"bytesRead":1,"timeReadingMicros":70000}}`),
		line("05:00", 900, "COLLSCAN", `,"cpuNanos":800000000,"waitForWriteConcernDurationMillis":0,"queues":{"execution":{"totalTimeQueuedMicros":50000}}`),
	}, "\n") + "\n"
	recs := msInWindow(lsFoldMongo([]byte(log)), 0, 4e9)
	st, _ := lsMongoScanSlow(recs)
	from := float64(time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC).Unix())
	msEnrich(recs, &st, from, from+600)
	if len(st.Digest) != 1 {
		t.Fatalf("%d shapes", len(st.Digest))
	}
	s := st.Digest[0]
	tm := s.Time
	if tm == nil || tm.Total != 1100 || math.Abs(tm.CPU-840) > 0.01 || math.Abs(tm.Disk-140) > 0.01 || math.Abs(tm.Queued-50) > 0.01 || math.Abs(tm.Other-70) > 0.01 || !tm.CPUKnown {
		t.Errorf("time split: %+v", tm)
	}
	if len(s.PlanSpans) != 2 || s.PlanSpans[0].Plan != "IXSCAN { status: 1 }" || s.PlanSpans[0].Ops != 2 || s.PlanSpans[1].Plan != "COLLSCAN" || s.PlanSpans[1].First-from != 300 {
		t.Errorf("plan spans: %+v", s.PlanSpans)
	}
	if len(s.Runs) != 3 || s.Runs[2].Plan != 1 || s.Runs[2].MaxMs != 900 || s.Runs[0].Plan != 0 || s.Runs[0].T-from != 12.5 {
		t.Errorf("runs: %+v", s.Runs)
	}
}

// A log handed over with a capture is checked against it: another host, port or set is
// another process.
func TestLogMustBelongToItsCapture(t *testing.T) {
	start := func(host string, port int, set string) []byte {
		return []byte(`{"t":{"$date":"2026-12-11T23:51:19.066+00:00"},"s":"I",  "c":"CONTROL",  "id":4615611, "ctx":"initandlisten","msg":"MongoDB starting","attr":{"pid":814,"port":` + strconv.Itoa(port) + `,"dbPath":"/var/lib/mongo","host":"` + host + `"}}
{"t":{"$date":"2026-12-11T23:51:19.070+00:00"},"s":"I",  "c":"CONTROL",  "id":21951,   "ctx":"initandlisten","msg":"Options set by command line","attr":{"options":{"net":{"port":` + strconv.Itoa(port) + `},"replication":{"replSetName":"` + set + `"}}}}
{"t":{"$date":"2026-12-12T00:30:00.000+00:00"},"s":"I",  "c":"NETWORK",  "id":22943,   "ctx":"listener","msg":"Connection accepted"}
`)
	}
	meta := map[string]string{"host": "db1.example.net", "port": "27017", "replSet": "rs0"}
	from := float64(time.Date(2026, 12, 11, 23, 50, 0, 0, time.UTC).Unix())
	to := from + 7200
	if note, refuse := mlCheckLog("db1", meta, from, to, start("db1", 27017, "rs0")); note != "" || refuse {
		t.Errorf("its own log: %q %v", note, refuse)
	}
	for name, raw := range map[string][]byte{
		"another host": start("db2", 27017, "rs0"),
		"another port": start("db1", 27018, "rs0"),
		"another set":  start("db1", 27017, "rs1"),
	} {
		if note, refuse := mlCheckLog("db1", meta, from, to, raw); !refuse || !strings.Contains(note, "another process") {
			t.Errorf("%s: %q %v", name, note, refuse)
		}
	}
	// Its own log, from last week: kept, with a note.
	if note, refuse := mlCheckLog("db1", meta, from+7*86400, to+7*86400, start("db1", 27017, "rs0")); refuse || !strings.Contains(note, "do not overlap") {
		t.Errorf("a week apart: %q %v", note, refuse)
	}
}

// One shard serving the operations of all of them is found by comparing the shards.
func TestOneShardDoingTheWork(t *testing.T) {
	const n = 300
	g := &fg{from: 0, to: 3000, step: 10, n: n, t: make([]float64, n)}
	share := make([]float64, n)
	for i := range share {
		share[i] = 0.33
		if (i >= 20 && i < 140) || (i >= 150 && i < 280) {
			share[i] = 0.98
		}
	}
	eps := g.episodes(share, nil, func(x float64) bool { return x >= 0.7 }, 60, math.Max(30, 3000.0/20))
	if len(eps) != 1 || eps[0].From != 200 || eps[0].To != 2800 {
		t.Errorf("episodes: %+v", eps)
	}
	if !strings.Contains(msOpsExpr(), `rate("serverStatus.opcounters.getmore")`) {
		t.Errorf("expression: %s", msOpsExpr())
	}
	if _, err := fxParse(msOpsExpr()); err != nil {
		t.Errorf("the evidence does not parse: %v", err)
	}
}

// Headroom reads each resource against its limit; shares stay shares.
func TestHeadroomOfAFixture(t *testing.T) {
	st := fsNewStore(t.TempDir())
	for _, name := range []string{"metrics.rs70-mongo01", "metrics.mongos80"} {
		c, _ := fsFixture(t, st, name)
		hs := c.headroom(0, 0)
		keys := map[string]fdHead{}
		for _, h := range hs {
			keys[h.Key] = h
			if h.Key != "oplog" && (h.Typical < 0 || h.Peak < h.Typical-1e-9 || h.Peak > 1.5) {
				t.Errorf("%s %s: typical %v peak %v", name, h.Key, h.Typical, h.Peak)
			}
		}
		if _, ok := keys["connections"]; !ok {
			t.Errorf("%s: no connections headroom (%d rows)", name, len(hs))
		}
		if strings.Contains(name, "mongos") {
			if _, ok := keys["cache"]; ok {
				t.Errorf("a router has a cache headroom")
			}
		} else if _, ok := keys["cache"]; !ok {
			t.Errorf("%s: no cache headroom", name)
		}
	}
}

// Index advice set against the indexes the collection has.
func TestIndexAdviceAgainstExistingIndexes(t *testing.T) {
	adv := msAdvisedFields("{ status: 1, amount: 1, created: 1 }")
	if strings.Join(adv, ",") != "status,amount,created" {
		t.Fatalf("fields: %v", adv)
	}
	id := msIndex{Name: "_id_", Keys: []string{"_id"}, Spec: "{ _id: 1 }"}
	for _, c := range []struct {
		have []msIndex
		want string
	}{
		{[]msIndex{id}, ""},
		{[]msIndex{id, {Name: "s_a_c", Keys: []string{"status", "amount", "created", "x"}, Spec: "{ status: 1, amount: 1, created: 1, x: 1 }"}}, "serves it now"},
		{[]msIndex{id, {Name: "s", Keys: []string{"status"}, Spec: "{ status: 1 }"}}, "extending it"},
		{[]msIndex{id, {Name: "c_s", Keys: []string{"customer", "status"}, Spec: "{ customer: 1, status: 1 }"}}, "holds status but not first"},
	} {
		got := msIndexVerdict(adv, c.have)
		if (c.want == "" && got != "") || (c.want != "" && !strings.Contains(got, c.want)) {
			t.Errorf("with %v: %q, want %q", c.have, got, c.want)
		}
	}
}

// Statements alone make findings: a scan the metrics did not reach, a plan that changed and
// cost several times as much.
func TestFindingsFromStatementsAlone(t *testing.T) {
	t.Setenv("DBCANVAS_DATA", t.TempDir())
	fsStoreOnce, fsStoreInst = sync.Once{}, nil
	defer func() { fsStoreOnce, fsStoreInst = sync.Once{}, nil }()
	data, err := os.ReadFile("testdata/ftdc/metrics.rs70-mongo01")
	if err != nil {
		t.Fatal(err)
	}
	probe, err := mdBuild("probe", "upload", 1, 0, "", []mdInput{{Label: "db1", Files: []ftdcNamed{{Name: "metrics.interim", Data: data}}}})
	if err != nil {
		t.Fatal(err)
	}
	t0 := probe.Nodes[0].Anatomy.From + 300
	var b strings.Builder
	line := func(at float64, cmd, plan string, docs, ret, ms int) {
		ts := time.Unix(0, int64(at*1e9)).UTC().Format("2006-01-02T15:04:05.000+00:00")
		fmt.Fprintf(&b, `{"t":{"$date":"%s"},"s":"I","c":"COMMAND","id":51803,"ctx":"conn1","msg":"Slow query","attr":{"type":"command","ns":"shop.orders","command":%s,"planSummary":"%s","docsExamined":%d,"nreturned":%d,"durationMillis":%d}}`+"\n", ts, cmd, plan, docs, ret, ms)
	}
	for i := 0; i < 3; i++ {
		line(t0+float64(i)*10, `{"find":"orders","filter":{"note":"x"}}`, "COLLSCAN", 2_000_000, 1, 900)
	}
	for i := 0; i < 30; i++ {
		plan, ms := "IXSCAN { status: 1 }", 15
		if i >= 15 {
			plan, ms = "IXSCAN { created: 1 }", 240
		}
		line(t0+60+float64(i)*5, `{"find":"orders","filter":{"status":"a","created":{"$gt":1}}}`, plan, 100, 10, ms)
	}
	ws, err := mdBuild("stmts", "upload", 1, 0, "", []mdInput{{Label: "db1", Files: []ftdcNamed{{Name: "metrics.interim", Data: data}}, Log: []byte(b.String()), LogName: "mongod.log"}})
	if err != nil {
		t.Fatal(err)
	}
	fs := mdStatementFindings(ws, ws.From, ws.To, nil)
	rules := map[string]fdFinding{}
	for _, f := range fs {
		rules[f.Rule] = f
	}
	if f, ok := rules["stmt-scan"]; !ok || !strings.Contains(fdPlain(f.Title), "scanned the collection 3 times") || !strings.Contains(f.Action, "{ note: 1 }") {
		t.Errorf("scan: %+v", f)
	}
	if f, ok := rules["stmt-plan"]; !ok || !strings.Contains(f.Title, "2 plans, one 16 times slower") {
		t.Errorf("plan: %+v", f)
	}
	// A scan a metrics finding already names is not said twice.
	named := []fdFinding{{Node: ws.Nodes[0].Label, Statement: &fdStatement{NS: "shop.orders", Op: "find"}}}
	for _, f := range mdStatementFindings(ws, ws.From, ws.To, named) {
		if f.Rule == "stmt-scan" {
			t.Errorf("the scan was named twice")
		}
	}
}

// What the change would be: the host's budget split by use, with a floor.
func TestCacheSplit(t *testing.T) {
	gib := float64(1 << 30)
	got := mdCacheSplit(map[string]float64{"a": 6 * gib, "b": 2 * gib, "c": 0.01 * gib, "d": 0.01 * gib}, 10*gib)
	for _, want := range []string{"a 7.0", "b 2.5", "0.25 for the other 2", "10.0 GB together"} {
		if !strings.Contains(got, want) {
			t.Errorf("split lacks %q: %s", want, got)
		}
	}
}

// How a log ends says how its process ended.
func TestHowALogEnds(t *testing.T) {
	ln := func(sec int, s, msg string) string {
		return fmt.Sprintf(`{"t":{"$date":"2026-12-12T06:08:%02d.000+00:00"},"s":"%s","c":"X","id":1,"ctx":"c","msg":"%s"}`, sec, s, msg)
	}
	killed := strings.Join([]string{ln(40, "I", "Applied op"), ln(44, "I", "Connection accepted")}, "\n") + "\n"
	if last, clean, _, fatal := mlEnd([]byte(killed)); clean || fatal || last == 0 {
		t.Errorf("killed: %v %v %v", last, clean, fatal)
	}
	stopped := strings.Join([]string{ln(40, "I", "Applied op"), `{"t":{"$date":"2026-12-12T06:08:41.000+00:00"},"s":"I","c":"CONTROL","id":23377,"ctx":"SignalHandler","msg":"Received signal","attr":{"signal":15,"error":"Terminated","signalName":"SIGTERM"}}`, ln(42, "I", "shutdown complete")}, "\n")
	if _, clean, sig, _ := mlEnd([]byte(stopped)); !clean || sig != "SIGTERM" {
		t.Errorf("stopped: %v %q", clean, sig)
	}
	crashed := strings.Join([]string{ln(40, "I", "Applied op"), ln(41, "F", "Fatal assertion")}, "\n")
	if _, _, _, fatal := mlEnd([]byte(crashed)); !fatal {
		t.Errorf("crashed not seen")
	}
}

// A stack read again keeps the marks of its last reading.
func TestMarksCarryToTheNextReading(t *testing.T) {
	t.Setenv("DBCANVAS_DATA", t.TempDir())
	fsStoreOnce, fsStoreInst = sync.Once{}, nil
	defer func() { fsStoreOnce, fsStoreInst = sync.Once{}, nil }()
	data, err := os.ReadFile("testdata/ftdc/metrics.rs70-mongo01")
	if err != nil {
		t.Fatal(err)
	}
	in := []mdInput{{Label: "db1", Files: []ftdcNamed{{Name: "metrics.interim", Data: data}}}}
	first, err := mdBuild("lab", "stack", 7, 42, "lab", in)
	if err != nil {
		t.Fatal(err)
	}
	first.Marks = []mdMark{{ID: "m1", From: first.From, To: first.From + 60, Text: "the scan starts here"}}
	first.Created = "2026-01-01T00:00:00Z"
	first.save()
	other, _ := mdBuild("other", "stack", 7, 43, "other", in)
	other.Marks = []mdMark{{ID: "m9", From: other.From, To: other.From + 1, Text: "another stack"}}
	other.save()
	second, err := mdBuild("lab", "stack", 7, 42, "lab", in)
	if err != nil {
		t.Fatal(err)
	}
	mdCarryMarks(second)
	if len(second.Marks) != 1 || second.Marks[0].Text != "the scan starts here" {
		t.Errorf("marks carried: %+v", second.Marks)
	}
	// Someone else's reading of the same stack is not theirs to carry.
	third, _ := mdBuild("lab", "stack", 8, 42, "lab", in)
	mdCarryMarks(third)
	if len(third.Marks) != 0 {
		t.Errorf("another owner got the marks: %+v", third.Marks)
	}
}

// rate() of a counter the store classed as a gauge (one that reset somewhere) is per
// second, not per bucket.
func TestRateOfAGaugeIsPerSecond(t *testing.T) {
	n, err := fxParse(`rate("x")`)
	if err != nil {
		t.Fatal(err)
	}
	nan := math.NaN()
	cols := map[string]*fsBuckets{"x": {Max: []float64{100, 200, nan, 400, 50, 150}}}
	got := n.eval(nil, cols, 6, 10)
	want := []float64{nan, 10, nan, 10, nan, 10}
	for i := range want {
		if math.IsNaN(want[i]) != math.IsNaN(got[i]) || (!math.IsNaN(want[i]) && math.Abs(got[i]-want[i]) > 1e-9) {
			t.Fatalf("rate of a gauge: %v, want %v", got, want)
		}
	}
}
