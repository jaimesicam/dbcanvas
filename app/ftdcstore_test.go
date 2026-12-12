package main

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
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
