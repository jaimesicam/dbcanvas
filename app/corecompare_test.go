package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The fixtures under testdata/corecompare are stored envelopes, as <core>.readers/<rid>.json holds
// them: a MySQL server hung behind an idle session holding a metadata lock, read twice, 41 s
// apart (hang-a, hang-b).

func loadCompareFixture(t *testing.T, dir string) []*coreEnvelope {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("testdata", "corecompare", dir, "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no fixture %s: %v", dir, err)
	}
	sort.Strings(files)
	var out []*coreEnvelope
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var e coreEnvelope
		if err := json.Unmarshal(b, &e); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		out = append(out, &e)
	}
	return out
}

func hangSide(name string) coreCompareSide {
	return coreCompareSide{ID: "3~lc-1~" + name, Name: name, StackID: 3, NodeID: "lc-1", CoreDir: "/srv/cores/dbcanvas/lab-ps1/cores",
		Engine: "mysql", BuildID: "aa11bb22cc33"}
}

func compareHang(t *testing.T) *coreCompare {
	t.Helper()
	c, err := compareCores(coreCompareInput{Side: hangSide("core.mysqld.a"), Envs: loadCompareFixture(t, "hang-a")},
		coreCompareInput{Side: hangSide("core.mysqld.b"), Envs: loadCompareFixture(t, "hang-b")})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func summaryText(c *coreCompare) string {
	var l []string
	for _, s := range c.Summary {
		l = append(l, s.Text)
	}
	return strings.Join(l, "\n")
}

func changesOf(c *coreCompare, rid string) []coreChange {
	for _, r := range c.Readers {
		if r.ID == rid {
			return r.Changes
		}
	}
	return nil
}

func findChange(l []coreChange, kind, subject string) *coreChange {
	for i := range l {
		if l[i].Kind == kind && strings.Contains(l[i].Subject, subject) {
			return &l[i]
		}
	}
	return nil
}

func TestCoreCompareHang(t *testing.T) {
	c := compareHang(t)
	if c.BetweenS == nil || math.Abs(*c.BetweenS-41) > 0.01 {
		t.Fatalf("between: %v", c.BetweenS)
	}
	if !c.SameBuild || !c.SameServer || !c.SameProcess || c.Swapped {
		t.Fatalf("same build/server/process: %+v", c)
	}
	sum := summaryText(c)
	t.Log(sum)
	for _, want := range []string{
		"taken 41 s after core.mysqld.a",
		"The same root persists: conn 9, with 3 behind it then and 5 now, 41 s later: strong evidence of a hang.",
		"still in the same wait 41 s later; the longest: conn 12 still waits on MDL_EXCLUSIVE on shop.orders (on conn 9) 41 s later: 12 s, then 53 s",
		"Nothing moved between the two in mysql.innodb: Current LSN (from log_sys->sn) unchanged at 51200000",
		"History list length grew from 1200 to 1900 (+700, 17.07/s)",
		"2 sessions or threads appeared and 1 went",
	} {
		if !strings.Contains(sum, want) {
			t.Errorf("summary lacks %q", want)
		}
	}
	// Roots: conn 9 persists, significant, with its evidence.
	if len(c.Roots.Persisting) != 1 || c.Roots.Persisting[0].ID != "session:9" || !c.Roots.Persisting[0].Significant ||
		c.Roots.Persisting[0].A.Behind != 3 || c.Roots.Persisting[0].B.Behind != 5 || c.Roots.Persisting[0].Evidence != "mysql.sessions" {
		t.Fatalf("persisting roots: %+v", c.Roots.Persisting)
	}
	if len(c.Roots.New) != 0 || len(c.Roots.Resolved) != 0 {
		t.Fatalf("new/resolved: %+v %+v", c.Roots.New, c.Roots.Resolved)
	}
	// Sessions: 15 and 21 appeared, 20 went; 12 still waits, 41 s more.
	ss := changesOf(c, "mysql.sessions")
	for _, want := range [][2]string{{"appeared", "session:15"}, {"appeared", "session:21"}, {"gone", "session:20"}, {"still_waiting", "session:12"}, {"new_wait", "session:15"}} {
		if findChange(ss, want[0], want[1]) == nil {
			t.Errorf("mysql.sessions: no %s %s in %+v", want[0], want[1], ss)
		}
	}
	if ch := findChange(ss, "still_waiting", "session:12"); ch == nil || ch.Delta == nil || *ch.Delta != 41 {
		t.Errorf("conn 12 waited 41 s more: %+v", ch)
	}
	// Positions: the LSNs and the GTID set stuck, the binlog position too.
	inn := changesOf(c, "mysql.innodb")
	for _, sub := range []string{"Current LSN", "write_lsn", "flushed_to_disk_lsn", "last_checkpoint_lsn"} {
		if findChange(inn, "stuck", sub) == nil {
			t.Errorf("mysql.innodb: %s should be stuck: %+v", sub, inn)
		}
	}
	bl := changesOf(c, "mysql.binlog")
	if findChange(bl, "stuck", "Executed GTID set") == nil || findChange(bl, "stuck", "file / position") == nil {
		t.Errorf("mysql.binlog: GTID set and position stuck: %+v", bl)
	}
	// A fact repeating a section's item is said once; noise (addresses, uptime) is not said.
	for _, ch := range inn {
		if ch.Subject == "facts › redo.current_lsn" || ch.Subject == "facts › history_list" {
			t.Errorf("a fact repeating a section's item: %+v", ch)
		}
		if strings.Contains(ch.Label, "address") {
			t.Errorf("an address compared: %+v", ch)
		}
	}
	for _, ch := range changesOf(c, "any.process") {
		if ch.Label == "uptime" {
			t.Errorf("uptime compared: %+v", ch)
		}
	}
	// Counters with their rate.
	sv := changesOf(c, "mysql.server")
	q := findChange(sv, "moved", "Questions")
	if q == nil || q.Delta == nil || *q.Delta != 410 || q.PerS == nil || math.Abs(*q.PerS-10) > 0.01 {
		t.Errorf("Questions +410, 10/s: %+v", q)
	}
	if q != nil && q.Section != "Status counters" {
		t.Errorf("a section title's count is not part of its key: %q", q.Section)
	}
	// Serialises with the documented keys.
	b, _ := json.Marshal(c)
	for _, k := range []string{`"a":`, `"b":`, `"sameBuild":true`, `"between_s":41`, `"summary":`, `"readers":`, `"roots":{"persisting":`, `"resolved":[]`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("JSON lacks %s", k)
		}
	}
}

func TestCoreCompareSwapsToEarlierFirst(t *testing.T) {
	c, err := compareCores(coreCompareInput{Side: hangSide("core.mysqld.b"), Envs: loadCompareFixture(t, "hang-b")},
		coreCompareInput{Side: hangSide("core.mysqld.a"), Envs: loadCompareFixture(t, "hang-a")})
	if err != nil {
		t.Fatal(err)
	}
	if !c.Swapped || c.A.Name != "core.mysqld.a" || c.BetweenS == nil || *c.BetweenS < 0 {
		t.Fatalf("swap: %v %s %v", c.Swapped, c.A.Name, c.BetweenS)
	}
	if len(c.Roots.Persisting) != 1 {
		t.Fatalf("roots after a swap: %+v", c.Roots)
	}
}

func TestCoreCompareRestartAndBuild(t *testing.T) {
	b := loadCompareFixture(t, "hang-b")
	for _, e := range b {
		if e.Reader == "any.process" {
			e.Facts["process"] = json.RawMessage(`{"pid": 5150}`)
		}
	}
	sb := hangSide("core.mysqld.b")
	sb.BuildID, sb.Version = "ffee00112233", "8.4.14-14"
	sa := hangSide("core.mysqld.a")
	sa.Version = "8.4.13-13"
	c, err := compareCores(coreCompareInput{Side: sa, Envs: loadCompareFixture(t, "hang-a")}, coreCompareInput{Side: sb, Envs: b})
	if err != nil {
		t.Fatal(err)
	}
	if c.SameProcess || c.SameBuild || !c.SameServer {
		t.Fatalf("restart: %+v", c)
	}
	sum := summaryText(c)
	if !strings.Contains(sum, "The server restarted between the cores (pid 4242, then 5150)") || !strings.Contains(sum, "The builds differ (8.4.13-13 and 8.4.14-14)") {
		t.Fatal(sum)
	}
	if len(c.Roots.Persisting)+len(c.Roots.New)+len(c.Roots.Resolved) != 0 {
		t.Fatalf("roots matched across a restart: %+v", c.Roots)
	}
	for _, ch := range changesOf(c, "mysql.sessions") {
		if ch.What == "session" || ch.What == "wait" {
			t.Fatalf("sessions matched across a restart: %+v", ch)
		}
	}
}

func pgEnv(rid, ts, insert, flushed string, xid float64) *coreEnvelope {
	raw := `{"reader":"` + rid + `","ok":true,"facts":{"engine":"postgres"},"time":[{"bound":"lower","ts":"` + ts + `","source":"newest timestamp in shared memory"}],
	"sections":[{"title":"Instance: WAL (XLogCtl)","kind":"kv","items":[{"label":"insert position","value":"` + insert + `","state":"read"},
	{"label":"flushed (pg_current_wal_flush_lsn)","value":"` + flushed + `","state":"read"}]},
	{"title":"Instance: transaction counters","kind":"kv","items":[{"label":"nextXid","value":"` + fmt.Sprintf("%d", int(xid)) + ` (epoch 0)","state":"read"}]}]}`
	var e coreEnvelope
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		panic(err)
	}
	return &e
}

func TestCoreCompareTwoServers(t *testing.T) {
	a := coreCompareInput{Side: coreCompareSide{Name: "core.postgres.1", StackID: 4, NodeID: "lc-1", CoreDir: "/c/dbcanvas/lab-pg1/cores", Engine: "postgres"},
		Envs: []*coreEnvelope{pgEnv("postgres.wal", "2026-12-21T11:00:00Z", "0/3A000060", "0/3A000060", 900)}}
	b := coreCompareInput{Side: coreCompareSide{Name: "core.postgres.2", StackID: 4, NodeID: "lc-2", CoreDir: "/c/dbcanvas/lab-pg2/cores", Engine: "postgres"},
		Envs: []*coreEnvelope{pgEnv("postgres.wal", "2026-12-21T11:00:02Z", "0/3B000000", "0/3A000060", 950)}}
	c, err := compareCores(a, b)
	if err != nil {
		t.Fatal(err)
	}
	if c.SameServer || c.SameBuild {
		t.Fatalf("two servers: %+v", c)
	}
	sum := summaryText(c)
	if !strings.Contains(sum, "different servers (lab-pg1 and lab-pg2)") {
		t.Fatal(sum)
	}
	wal := changesOf(c, "postgres.wal")
	ins := findChange(wal, "ahead", "insert position")
	if ins == nil || ins.Delta == nil || *ins.Delta != float64(0x3B000000-0x3A000060) {
		t.Fatalf("insert position ahead: %+v", wal)
	}
	if findChange(wal, "same", "flushed") == nil || findChange(wal, "ahead", "nextXid") == nil {
		t.Fatalf("flushed same, nextXid ahead: %+v", wal)
	}
	if ins.PerS != nil {
		t.Fatal("no rate between two servers")
	}
}

func TestCoreCompareEngines(t *testing.T) {
	a := coreCompareInput{Side: coreCompareSide{Name: "x", Engine: "mysql"}}
	b := coreCompareInput{Side: coreCompareSide{Name: "y", Engine: "postgres"}}
	if _, err := compareCores(a, b); err == nil || !strings.Contains(err.Error(), "different engines") {
		t.Fatalf("engines: %v", err)
	}
	// No reader in common: said, not an error.
	b.Side.Engine = "mysql"
	c, err := compareCores(a, b)
	if err != nil || !strings.Contains(summaryText(c), "No reader has a result in both cores") || c.BetweenS != nil {
		t.Fatalf("empty: %v %+v", err, c)
	}
}

func TestCoreParseVal(t *testing.T) {
	cases := []struct {
		in    any
		num   float64
		isNum bool
	}{
		{float64(12), 12, true},
		{"0/3A000060", float64(0x3A000060), true},
		{"1/0", float64(1 << 32), true},
		{"3E11FA47-71CA-11E1-9E33-C80AA9429562:1-100:105, 4E11FA47-71CA-11E1-9E33-C80AA9429562:1-5", 106, true},
		{"51200000 (0 bytes not written)", 51200000, true},
		{"12.5 %", 12.5, true},
		{"2026-12-21T10:00:00Z", 0, false},
		{"binlog.000007 / 81234", 0, false},
		{"0x7f12ab340000", 0, false},
	}
	for _, tc := range cases {
		v, ok := coreParseVal(tc.in)
		if !ok || v.isNum != tc.isNum || (tc.isNum && v.num != tc.num) {
			t.Errorf("%v: got %+v", tc.in, v)
		}
	}
	if _, ok := coreParseVal(nil); ok {
		t.Error("nil is no value")
	}
	if n, ok := coreGTIDCount("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee:tag1:1-3"); !ok || n != 3 {
		t.Errorf("tagged GTID: %d %v", n, ok)
	}
}

func TestCoreCompareEndpointValidation(t *testing.T) {
	a := &App{}
	for _, tc := range []struct{ core, with, want string }{
		{"3~lc-1~core.1", "", "with= names the other core"},
		{"3~lc-1~core.1", "3~lc-1~core.1", "not with itself"},
		{"3~lc-1~core.1", "3:lc-1:core.1", "not with itself"},
		{"3~lc-1~core.1", "nonsense", "with: a core is named"},
		{"bad", "3~lc-1~core.2", "a core is named"},
		{"3~lc-1~core.1", "3~lc-1~../etc/passwd", "with:"},
	} {
		r := httptest.NewRequest("GET", "/api/gdb/cores/x/compare?with="+tc.with, nil)
		r.SetPathValue("core", tc.core)
		w := httptest.NewRecorder()
		a.handleCoreCompare(w, r)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%s vs %q: %d %s", tc.core, tc.with, w.Code, w.Body.String())
		}
	}
}

// Valkey re-test V4-1 and V4-2: a busy script read twice, 20 s apart. The cached clocks are not
// counters; the count of counters agrees with the list; the blocked clients' keys are not
// waiters, and their edges make no garbled "keys q:1 still waits on served only by …" sentence.
func TestCoreCompareValkeyBusyScript(t *testing.T) {
	env := func(since float64, ustime, running, cmds float64) []*coreEnvelope {
		nodes := []coreNode{{ID: "client:44", Kind: "session", Label: "client 44 busyscript"}}
		var edges []coreEdge
		for _, q := range []string{"1", "2", "3"} {
			cid, obj := "client:"+q, "obj:keys q:"+q
			nodes = append(nodes, coreNode{ID: cid, Kind: "client", Label: "client " + q + " blpop" + q},
				coreNode{ID: obj, Kind: "object", Label: "keys q:" + q})
			edges = append(edges, coreEdge{From: cid, To: obj, Kind: "lock", Object: "blocked list on q:" + q, Evidence: "valkey.hang"},
				coreEdge{From: obj, To: "client:44", Kind: "client", Object: "served only by the main thread, which is busy: client id 44",
					SinceS: f64(since), Evidence: "valkey.hang"})
		}
		kv := func(title string, items map[string]float64) json.RawMessage {
			type it struct {
				Label string  `json:"label"`
				Value float64 `json:"value"`
			}
			var l []it
			for k, v := range items {
				l = append(l, it{k, v})
			}
			sort.Slice(l, func(i, j int) bool { return l[i].Label < l[j].Label })
			b, _ := json.Marshal(map[string]any{"title": title, "kind": "kv", "items": l})
			return b
		}
		return []*coreEnvelope{
			{Reader: "valkey.hang", OK: true, Graph: &coreGraphPart{Nodes: nodes, Edges: edges}},
			{Reader: "valkey.now", OK: true, Sections: []json.RawMessage{kv("Clocks", map[string]float64{
				"server.ustime": ustime, "server.mstime": ustime / 1000, "server.unixtime": ustime / 1e6,
				"server.cmd_time_snapshot": 1797000000000, "running for at least": running,
				"stat_numcommands": cmds, "total_net_input_bytes": cmds * 10, "stat_numconnections": cmds / 100, "evicted_keys": cmds / 1000})}},
		}
	}
	side := func(name string) coreCompareSide {
		return coreCompareSide{ID: "9~vk~" + name, Name: name, StackID: 9, NodeID: "vk", CoreDir: "/srv/c", Engine: "valkey", BuildID: "b1", PID: 17479}
	}
	c, err := compareCores(coreCompareInput{Side: side("a"), Envs: env(13, 1797000013000000, 13, 1000)},
		coreCompareInput{Side: side("b"), Envs: env(33, 1797000033000000, 33, 2000)})
	if err != nil {
		t.Fatal(err)
	}
	s := summaryText(c)
	for _, bad := range []string{"server.ustime", "server.mstime", "server.unixtime", "keys q:1 still waits", "on served only"} {
		if strings.Contains(s, bad) {
			t.Errorf("%q in the summary:\n%s", bad, s)
		}
	}
	for _, line := range strings.Split(s, "\n") {
		if strings.Contains(line, "counters moved") && !strings.Contains(line, "the 3 that moved most") {
			t.Errorf("the count and the list disagree: %s", line)
		}
	}
	if !strings.Contains(s, "5 counters moved, the 3 that moved most: ") {
		t.Errorf("counters line:\n%s", s)
	}
	if !strings.Contains(s, "3 sessions or threads are still in the same wait") {
		t.Errorf("the blocked clients, not their keys:\n%s", s)
	}
	if len(c.Roots.Persisting) != 1 || c.Roots.Persisting[0].B.Behind != 3 || !strings.Contains(s, "with 3 behind it then and 3 now") {
		t.Errorf("roots %+v\n%s", c.Roots.Persisting, s)
	}
}

// Two cores of one healthy member (PXC re-test 4): a constant (the TLS offset, a position at
// start) is not listed as unchanged, an unchanged Galera view is said in a neutral tone, and a
// progress position that stood still is still hang evidence.
func TestCoreCompareConstantsAndNeutralView(t *testing.T) {
	env := func(rid string, facts map[string]string) *coreEnvelope {
		e := &coreEnvelope{Reader: rid, OK: true, Facts: map[string]json.RawMessage{}}
		for k, v := range facts {
			e.Facts[k] = json.RawMessage(v)
		}
		return e
	}
	between := 7.35
	thr := coreCompareValues(env("mysql.threadmap", map[string]string{"tls_offset": "1840"}), env("mysql.threadmap", map[string]string{"tls_offset": "1840"}), &between, true)
	if len(thr) != 0 {
		t.Errorf("the TLS offset is a constant: %+v", thr)
	}
	st := coreCompareValues(env("galera.state", map[string]string{"position_at_start": `"0000:-1"`, "last_committed": "23025"}),
		env("galera.state", map[string]string{"position_at_start": `"0000:-1"`, "last_committed": "26582"}), &between, true)
	for _, ch := range st {
		if strings.Contains(ch.Label, "start") {
			t.Errorf("a position at start is a constant: %+v", ch)
		}
	}
	viewEnv := func() *coreEnvelope {
		e := env("galera.view", nil)
		e.Sections = []json.RawMessage{json.RawMessage(`{"title":"Current view (wsrep-lib)","kind":"kv","items":[{"label":"view seqno (conf id)","value":6},{"label":"status","value":"Primary"}]}`)}
		return e
	}
	view := coreCompareValues(viewEnv(), viewEnv(), &between, true)
	inn := coreCompareValues(env("mysql.innodb", map[string]string{"current_lsn": "51200000"}), env("mysql.innodb", map[string]string{"current_lsn": "51200000"}), &between, true)
	lines := coreComparePositionLines(&coreCompare{}, map[string][]coreChange{"galera.view": view, "mysql.innodb": inn})
	tones := map[string]string{}
	for _, l := range lines {
		tones[l.Evidence] = l.Tone + " " + l.Text
	}
	if !strings.HasPrefix(tones["galera.view"], "info Unchanged between the two in galera.view") {
		t.Errorf("view: %q (changes %+v)", tones["galera.view"], view)
	}
	if !strings.HasPrefix(tones["mysql.innodb"], "bad Nothing moved") {
		t.Errorf("LSN: %q", tones["mysql.innodb"])
	}
}

// MySQL re-test 4: one counter read by three readers is named once (C-1); a clock offset is not
// compared (C-3); the TLS offset, a constant, is not "nothing moved" (C-2).
func TestCoreCompareCountersOnceClocksAndTLS(t *testing.T) {
	d := 3.0
	mk := func(rid, label string) coreChange {
		return coreChange{Kind: "moved", What: "counter", Label: label, Delta: &d, Evidence: rid,
			Text: label + " grew from 68 to 71 (+3)"}
	}
	lines := coreComparePositionLines(&coreCompare{}, map[string][]coreChange{
		"mysql.innodb":  {mk("mysql.innodb", "History list length")},
		"mysql.server":  {mk("mysql.server", "history_list_length")},
		"mysql.metrics": {mk("mysql.metrics", "History list length (trx_sys)")},
	})
	all := ""
	for _, l := range lines {
		all += l.Text + "\n"
	}
	if strings.Count(all, "History list length") != 1 || !strings.Contains(all, "1 counter moved") {
		t.Errorf("one counter, named once:\n%s", all)
	}
	kv := func(label string, v any) *coreEnvelope {
		raw, _ := json.Marshal(map[string]any{"title": "Clocks", "kind": "kv", "items": []map[string]any{{"label": label, "value": v}}})
		return &coreEnvelope{Reader: "mysql.time", OK: true, Sections: []json.RawMessage{raw}}
	}
	between := 54.0
	if ch := coreCompareValues(kv("Wall − steady offset", "[1797926072.668, ?]"), kv("Wall − steady offset", "[1797926071.251, ?]"), &between, true); len(ch) != 0 {
		t.Errorf("a clock offset compared: %+v", ch)
	}
	if ch := coreCompareValues(kv("gdb's TLS offset of current_thd", "0x8"), kv("gdb's TLS offset of current_thd", "0x8"), &between, true); len(ch) != 0 {
		t.Errorf("the TLS offset listed: %+v", ch)
	}
}
