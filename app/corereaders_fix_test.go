package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// Regression tests for the PostgreSQL / Valkey test report of 2026-12-22 (P-n, V-n).

func rawFacts(kv map[string]string) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for k, v := range kv {
		out[k] = json.RawMessage(v)
	}
	return out
}

// P-4: a live core from the core writer; postgres.backend read si_signo 0 ("signal 0", sender 0).
func TestCoreVerdictLiveSignalZero(t *testing.T) {
	proc := &coreEnvelope{Reader: "any.process", OK: true, Facts: rawFacts(map[string]string{
		"kind_hint": `"snapshot"`, "writer": `{"stopped":1,"threads":1,"at":1797909200.97}`, "process": `{"pid":20917}`})}
	be := &coreEnvelope{Reader: "postgres.backend", OK: true, Facts: rawFacts(map[string]string{
		"signal": `{"no":0,"name":"signal 0","code":0,"sender_pid":0,"sender_uid":0,"self":false}`, "process": `{"pid":20917}`})}
	v := buildCoreVerdict(coreVerdictInput{Envs: []*coreEnvelope{proc, be}, SessionOpen: true, Engine: "postgres"})
	if v.Class != "snapshot" || strings.Contains(v.Headline, "Killed") {
		t.Fatalf("live core: %s %q", v.Class, v.Headline)
	}
	// without the writer's fact (gcore), signal 0 is still no signal
	proc.Facts = rawFacts(map[string]string{"kind_hint": `"snapshot"`})
	v = buildCoreVerdict(coreVerdictInput{Envs: []*coreEnvelope{proc, be}, SessionOpen: true})
	if v.Class != "snapshot" {
		t.Fatalf("gcore: %s %q", v.Class, v.Headline)
	}
	// even a session that reports a signal does not make a writer's live core killed
	proc.Facts = rawFacts(map[string]string{"kind_hint": `"snapshot"`, "writer": `{}`})
	v = buildCoreVerdict(coreVerdictInput{Envs: []*coreEnvelope{proc, be}, SessionOpen: true, SessionSignal: "SIGSTOP"})
	if v.Class != "snapshot" {
		t.Fatalf("writer + session signal: %s %q", v.Class, v.Headline)
	}
}

// V-8: Valkey's crash handler re-raises SIGABRT; any.process takes the sender from the journal.
func TestCoreVerdictValkeyCrashSender(t *testing.T) {
	proc := &coreEnvelope{Reader: "any.process", OK: true, Facts: rawFacts(map[string]string{
		"kind_hint": `"crash"`, "process": `{"pid":17377}`,
		"signal": `{"no":6,"name":"SIGABRT","code":0,"sender_pid":23141,"self":false,"sender_source":"journal.txt: Killed by PID: 23141, UID: 0"}`})}
	v := buildCoreVerdict(coreVerdictInput{Envs: []*coreEnvelope{proc}, Engine: "valkey"})
	if v.Class != "killed" || !strings.Contains(v.Headline, "process 23141") {
		t.Fatalf("%s %q", v.Class, v.Headline)
	}
}

// V-4: valkey.hang's graph for a 188 s busy EVAL: blocked clients wait on keys, the keys and the
// replica ACKs wait on the main thread's executing client: one root, class hang.
func TestCoreVerdictValkeyBusyScript(t *testing.T) {
	var nodes []coreNode
	var edges []coreEdge
	nodes = append(nodes, coreNode{ID: "client:72", Kind: "session", Label: "client 72 busyscript", Doing: "EVAL while true"})
	for i, k := range []string{"q1", "q2", "q3", "q4", "q5"} {
		id := "client:" + string(rune('a'+i))
		obj := "obj:keys {bar}" + k
		nodes = append(nodes, coreNode{ID: id, Kind: "client"}, coreNode{ID: obj, Kind: "object", Label: "keys {bar}" + k})
		edges = append(edges, coreEdge{From: id, To: obj, Kind: "lock"},
			coreEdge{From: obj, To: "client:72", Kind: "client", SinceS: f64(188.6)})
	}
	edges = append(edges, coreEdge{From: "client:w", To: "obj:replica acks at offset 185896", Kind: "replication"},
		coreEdge{From: "obj:replica acks at offset 185896", To: "client:72", Kind: "client", SinceS: f64(188.6)},
		coreEdge{From: "client:slow", To: "peer:10.0.0.1:5", Kind: "network"})
	nodes = append(nodes, coreNode{ID: "peer:10.0.0.1:5", Kind: "peer"})
	hang := &coreEnvelope{Reader: "valkey.hang", OK: true, Graph: &coreGraphPart{Nodes: nodes, Edges: edges}}
	proc := &coreEnvelope{Reader: "any.process", OK: true, Facts: rawFacts(map[string]string{"kind_hint": `"snapshot"`, "writer": `{}`})}
	v := buildCoreVerdict(coreVerdictInput{Envs: []*coreEnvelope{proc, hang}, SessionOpen: true, Engine: "valkey"})
	if v.Class != "hang" || !strings.Contains(v.Headline, "client 72") || len(v.Roots) == 0 || v.Roots[0].ID != "client:72" || v.Roots[0].Behind != 6 { // 6 clients; the keys and the ACK object are not counted (V4-2)
		t.Fatalf("%s %q %+v", v.Class, v.Headline, v.Roots)
	}
}

// P-5: postgres.activity's Lock waits ("holder unknown") make edges when postgres.locks failed,
// and give way to postgres.locks' holder edges when it ran.
func TestMergeCoreWaitsFallbackLockEdges(t *testing.T) {
	obj := "obj:pg lock relation 5/16391/0/0"
	act := env("postgres.activity", []coreNode{{ID: obj, Kind: "object", Label: "relation lock on relation 16391 (db 5)"}}, []coreEdge{
		{From: "backend:20779", To: obj, Kind: "lock", SinceS: f64(29.5), Fallback: true},
		{From: "backend:20856", To: obj, Kind: "lock", SinceS: f64(28.5), Fallback: true},
		{From: "backend:20858", To: obj, Kind: "lock", SinceS: f64(28.5), Fallback: true},
	})
	w := mergeCoreWaits([]*coreEnvelope{act})
	if len(w.Edges) != 3 || len(w.Roots) != 1 || w.Roots[0].ID != obj || w.Roots[0].Behind != 3 {
		t.Fatalf("without postgres.locks: %+v %+v", w.Edges, w.Roots)
	}
	locks := env("postgres.locks", nil, []coreEdge{
		{From: "backend:20779", To: "backend:20772", Kind: "lock", SinceS: f64(29.5)},
		{From: "backend:20856", To: "backend:20779", Kind: "lock", SinceS: f64(28.5)},
		{From: "backend:20858", To: "backend:20779", Kind: "lock", SinceS: f64(28.5)},
	})
	w = mergeCoreWaits([]*coreEnvelope{act, locks})
	if len(w.Edges) != 3 || w.byID[obj] != nil || len(w.Roots) != 1 || w.Roots[0].ID != "backend:20772" || w.Roots[0].Behind != 3 {
		t.Fatalf("with postgres.locks: %+v %+v", w.Edges, w.Roots)
	}
}

// P-7, B14, PXC 8: abort cores are "abort", live ones "live"; the time is the writer's or
// systemd-coredump's, not the collected copy's mtime.
func TestCoreHowAndAt(t *testing.T) {
	sdc := "core.postgres.26.4c1d5e0f8a9b4c2d9e7f6a5b4c3d2e1f.20779.1797909278000000"
	how, at := coreHowAndAt(sdc, "", "2026-12-22T03:14:55Z", "", nil)
	if how != "crash" || at != "2026-12-22T03:14:38Z" {
		t.Errorf("sdc name: %s %s", how, at)
	}
	abrt := &coreEnvelope{Reader: "any.process", Facts: rawFacts(map[string]string{"signal": `{"no":6,"name":"SIGABRT","sender_pid":23897,"self":false}`, "kind_hint": `"crash"`})}
	if how, _ = coreHowAndAt(sdc, "", "", "", []*coreEnvelope{abrt}); how != "abort" {
		t.Errorf("abort: %s", how)
	}
	if s := coreSignalOf([]*coreEnvelope{abrt}); s != "SIGABRT" {
		t.Errorf("signal %q", s)
	}
	live := &coreEnvelope{Reader: "any.process", Facts: rawFacts(map[string]string{"writer": `{"at":1797908232.052}`, "kind_hint": `"snapshot"`})}
	how, at = coreHowAndAt("core.mysqld.23006.1797908232", "", "2026-12-22T02:57:23Z", "", []*coreEnvelope{live})
	if how != "live" || at != "2026-12-22T02:57:12Z" {
		t.Errorf("live: %s %s", how, at)
	}
	if how, _ = coreHowAndAt("core.mysqld.1.2", "SIGSEGV", "", "", nil); how != "crash" {
		t.Errorf("listing signal: %s", how)
	}
	if how, _ = coreHowAndAt("core.mysqld.1.2", "", "", "", nil); how != "live" {
		t.Errorf("nothing known: %s", how)
	}
	// B14 / PXC 8 re-test: a live core no reader has touched (h3: writer 06:12:51.5, collected
	// 06:13:18) is dated by writer.json beside it, and is live
	if how, at = coreHowAndAt("core.mysqld.30111.1797919998", "", "2026-12-22T06:13:18Z", "2026-12-22T06:12:51Z", nil); how != "live" || at != "2026-12-22T06:12:51Z" {
		t.Errorf("writer.json before Analyse: %s %s", how, at)
	}
}

// V-3: Analyse again re-runs readers that failed or read nothing (no types before the donor);
// re-test: also a reader that is not cheap (valkey.keyspace failed) and one that read only part
// of the core (valkey.info: "commandstats: type struct hashtable not found").
func TestCoreAnalyseRerun(t *testing.T) {
	for _, c := range []struct {
		run   *coreRun
		cheap bool
		want  bool
	}{
		{nil, true, true},
		{nil, false, false},
		{&coreRun{State: "running"}, true, false},
		{&coreRun{State: "failed", env: &coreEnvelope{OK: true}}, true, true},
		{&coreRun{State: "done", env: &coreEnvelope{OK: false, Errors: []string{"no types"}}}, true, true},
		{&coreRun{State: "done", env: &coreEnvelope{OK: true}}, true, false},
		{&coreRun{State: "failed", env: &coreEnvelope{OK: false, Errors: []string{"type struct hashtable not found (No struct type named hashtable.)"}}}, false, true},
		{&coreRun{State: "done", env: &coreEnvelope{OK: true, Errors: []string{"commandstats: type struct hashtable not found"}}}, true, true},
		{&coreRun{State: "done", env: &coreEnvelope{OK: true}}, false, false},
	} {
		if got := coreAnalyseRerun(c.run, c.cheap); got != c.want {
			t.Errorf("%+v cheap=%v: %v", c.run, c.cheap, got)
		}
	}
}

// V-7, B6/PXC 9, PXC 7: a 32 ms crossing is not a disagreement; the same bound from several
// readers is listed once; the time sentence cites the reader whose bound it quotes.
func TestCoreTimeSlackDedupeEvidence(t *testing.T) {
	envs := []*coreEnvelope{
		{Reader: "any.process", Time: []coreTimeBound{{Bound: "point", TS: "2026-12-22T03:38:47.886Z", Source: "the DBCanvas core writer's wall clock"}}},
		{Reader: "mysql.errorlog", Time: []coreTimeBound{{Bound: "lower", TS: "2026-12-22T03:30:00Z", Source: "last error log line"}}},
		{Reader: "valkey.info", Time: []coreTimeBound{{Bound: "lower", TS: "2026-12-22T03:38:47.918Z", Source: "server.blocked_last_cron"}}},
		{Reader: "valkey.clients", Time: []coreTimeBound{{Bound: "lower", TS: "2026-12-22T03:38:47.918Z", Source: "server.blocked_last_cron"}}},
	}
	ct := combineCoreTime(envs)
	if ct.Conflict || ct.NowLower != "2026-12-22T03:38:47.886Z" || ct.NowUpper != ct.NowLower {
		t.Fatalf("slack: %+v", ct)
	}
	if len(ct.Events) != 3 {
		t.Errorf("events not deduplicated: %+v", ct.Events)
	}
	if ev := coreTimeEvidence(ct); ev != "any.process" {
		t.Errorf("evidence %q", ev)
	}
	v := buildCoreVerdict(coreVerdictInput{Envs: envs})
	for _, p := range v.Paragraph {
		if strings.HasPrefix(p.Text, "The core was taken") && p.Evidence != "any.process" {
			t.Errorf("time clause evidence %q", p.Evidence)
		}
	}
}

// B1: thread:<lwp> and session:<id> of one server thread are one node (mysql.threadmap).
func TestMergeCoreWaitsThreadSessionAlias(t *testing.T) {
	tm := &coreEnvelope{Reader: "mysql.threadmap", Facts: rawFacts(map[string]string{"threadmap": `{"lwp_session":{"34141":19}}`}),
		Graph: &coreGraphPart{Nodes: []coreNode{{ID: "thread:34141", Kind: "thread", Label: "LWP 34141"}}}}
	sys := env("any.syscalls", []coreNode{{ID: "file:binlog.000002", Kind: "file", Label: "binlog.000002"}},
		[]coreEdge{{From: "thread:34141", To: "file:binlog.000002", Kind: "disk", Object: "write 485 B", SinceS: f64(40)}})
	var gc []coreEdge
	for _, s := range []string{"20", "21", "22", "23", "24", "25", "26"} {
		gc = append(gc, coreEdge{From: "session:" + s, To: "session:19", Kind: "group commit"})
	}
	mdl := env("mysql.binlog", []coreNode{{ID: "session:19", Kind: "session", Label: "conn 19"}}, gc)
	w := mergeCoreWaits([]*coreEnvelope{mdl, sys, tm})
	if w.byID["thread:34141"] != nil {
		t.Fatal("thread node not merged")
	}
	if len(w.Roots) != 1 || w.Roots[0].ID != "session:19" || w.Roots[0].Behind != 7 || len(w.Roots[0].WaitsOn) != 1 {
		t.Fatalf("roots %+v", w.Roots)
	}
	if n := w.byID["session:19"]; n.LWP != 34141 || n.Label != "conn 19" {
		t.Errorf("node %+v", n)
	}
	if s := coreRootSentence(w.Roots[0], w); !strings.Contains(s, "binlog.000002") {
		t.Errorf("sentence %q", s)
	}
}

// V-9 / MongoDB: the by-hand command carries what the app gives the reader.
func TestCoreByHandCommand(t *testing.T) {
	if c := coreByHandCommand(&coreReader{ID: "valkey.clients", Engine: "valkey"}); !strings.HasPrefix(c, "DBC_TYPE_DONOR=") {
		t.Errorf("valkey: %s", c)
	}
	if c := coreByHandCommand(&coreReader{ID: "mongodb.ops", Engine: "mongodb", Needs: "debuginfo"}); !strings.Contains(c, "set debug-file-directory /var/cache/dbcanvas/mongodb-thin/") {
		t.Errorf("mongodb: %s", c)
	}
	if c := coreByHandCommand(&coreReader{ID: "any.threads", Engine: "any"}); c != "gdb -q -batch -nx -ex 'set pagination off' -x any.threads.py BINARY CORE" {
		t.Errorf("any: %s", c)
	}
	// re-test: for a prepared core the command names the client's real donor, not a placeholder
	donor := "/var/cache/dbcanvas/valkey-donor/9.1.5-1.el9-aarch64/valkey-server"
	in := coreReaderInfoFor(&coreReader{ID: "valkey.keyspace", Engine: "valkey"}, "valkey", coreGDBOpts{TypeDonor: donor})
	if in.TypeDonor != donor || !strings.HasPrefix(in.Command, "DBC_TYPE_DONOR="+donor+" gdb ") {
		t.Errorf("valkey for a core: %+v", in)
	}
	if c := coreByHandCommand(&coreReader{ID: "valkey.clients", Engine: "valkey"}); !strings.HasPrefix(c, "DBC_TYPE_DONOR=/var/cache/dbcanvas/valkey-donor/") {
		t.Errorf("valkey placeholder is not where the preparation builds it: %s", c)
	}
	thin := "/var/cache/dbcanvas/mongodb-thin/0123abcd"
	if in := coreReaderInfoFor(&coreReader{ID: "mongodb.ops", Engine: "mongodb", Needs: "debuginfo"}, "psmdb", coreGDBOpts{DebugDir: thin}); in.DebugDir != thin || !strings.Contains(in.Command, "set debug-file-directory "+thin+"'") {
		t.Errorf("mongodb for a core: %+v", in)
	}
}

// Re-test (PG 17.12, Valkey 9.1.5): the abort DBCanvas takes is named as such, never "a watchdog";
// an idle-in-transaction holder is idle, not "running", and its statement's ';' does not double.
func TestCoreVerdictDBCanvasAbortPG(t *testing.T) {
	proc := &coreEnvelope{Reader: "any.process", OK: true, Facts: rawFacts(map[string]string{
		"kind_hint": `"crash"`, "process": `{"pid":20451}`,
		"signal": `{"no":6,"name":"SIGABRT","code":0,"sender_pid":22056,"self":false,"sender_name":"DBCanvas, the abort take"}`})}
	var nodes []coreNode
	var edges []coreEdge
	nodes = append(nodes, coreNode{ID: "backend:20381", Kind: "backend", Label: "pid 20381 holder", Sub: "idle in transaction · Client:ClientRead",
		Doing: "SELECT * FROM qr_lab.t LIMIT 1;", State: "idle"})
	for _, p := range []string{"20451", "20563", "20565"} {
		nodes = append(nodes, coreNode{ID: "backend:" + p, Kind: "backend", Label: "pid " + p, State: "running"})
		edges = append(edges, coreEdge{From: "backend:" + p, To: "backend:20381", Kind: "lock", Object: "AccessExclusiveLock on qr_lab.t", SinceS: f64(31)})
	}
	locks := &coreEnvelope{Reader: "postgres.locks", OK: true, Graph: &coreGraphPart{Nodes: nodes, Edges: edges}}
	v := buildCoreVerdict(coreVerdictInput{Envs: []*coreEnvelope{proc, locks}, Engine: "postgres"})
	text := v.Headline
	for _, p := range v.Paragraph {
		text += " " + p.Text
	}
	if v.Class != "hang-abort" || !strings.Contains(text, "DBCanvas took an abort core") || strings.Contains(text, "watchdog") {
		t.Fatalf("%s %q", v.Class, text)
	}
	if strings.Contains(text, ";;") || strings.Contains(text, "running") || !strings.Contains(text, "is idle in transaction (last statement: SELECT * FROM qr_lab.t LIMIT 1)") {
		t.Errorf("holder wording: %q", text)
	}
	// someone else's SIGABRT is not called a watchdog either
	proc.Facts["signal"] = json.RawMessage(`{"no":6,"name":"SIGABRT","code":0,"sender_pid":4242,"self":false}`)
	v = buildCoreVerdict(coreVerdictInput{Envs: []*coreEnvelope{proc, locks}, Engine: "postgres"})
	text = ""
	for _, p := range v.Paragraph {
		text += " " + p.Text
	}
	if strings.Contains(text, "watchdog") || strings.Contains(text, "DBCanvas") || !strings.Contains(text, "process 4242") {
		t.Errorf("other sender: %q", text)
	}
	// a killed-class DBCanvas abort (no hang) says so in its headline
	v = buildCoreVerdict(coreVerdictInput{Envs: []*coreEnvelope{{Reader: "any.process", OK: true, Facts: rawFacts(map[string]string{
		"kind_hint": `"crash"`, "process": `{"pid":17351}`,
		"signal": `{"no":6,"name":"SIGABRT","code":0,"sender_pid":19906,"self":false,"sender_name":"DBCanvas, the abort take"}`})}}, Engine: "valkey"})
	if !strings.HasPrefix(v.Headline, "DBCanvas took an abort core") {
		t.Errorf("killed headline: %q", v.Headline)
	}
}

// Re-test Valkey crash core: systemd-coredump's name said 1797915636000000 (whole seconds) while
// blocked_last_cron was 05:00:36.321: no "clocks disagree", the upper bound is 05:00:37.
func TestCoreTimeWholeSecondUpper(t *testing.T) {
	envs := []*coreEnvelope{
		{Reader: "any.process", Time: []coreTimeBound{{Bound: "upper", TS: "2026-12-22T05:00:36.000Z",
			Source: "systemd-coredump's timestamp in the file name (core.valkey-server.991.0123456789abcdef0123456789abcdef.17351.1797915636000000.zst)"}}},
		{Reader: "valkey.now", Time: []coreTimeBound{{Bound: "lower", TS: "2026-12-22T05:00:36.321Z", Source: "server.blocked_last_cron"},
			{Bound: "lower", TS: "2026-12-22T05:00:36.262Z", Source: "server.mstime"}}},
	}
	ct := combineCoreTime(envs)
	if ct.Conflict || ct.NowUpper != "2026-12-22T05:00:37.000Z" || ct.NowLower != "2026-12-22T05:00:36.321Z" {
		t.Fatalf("%+v", ct)
	}
	// the reader's own slack (its source names the whole seconds) is not added twice
	envs[0].Time[0] = coreTimeBound{Bound: "upper", TS: "2026-12-22T05:00:37.000Z", Source: "systemd-coredump's timestamp in the file name (x; whole seconds, so up to 1 s later)"}
	if ct = combineCoreTime(envs); ct.NowUpper != "2026-12-22T05:00:37.000Z" {
		t.Fatalf("twice: %+v", ct)
	}
	// the same for a MySQL abort core (any.process gives the bound whatever the engine)
	my := []*coreEnvelope{
		{Reader: "any.process", Time: []coreTimeBound{{Bound: "upper", TS: "2026-12-22T06:10:12.000Z",
			Source: "systemd-coredump's timestamp in the file name (core.mysqld.27.0123456789abcdef0123456789abcdef.30211.1797919812000000.zst)"}}},
		{Reader: "mysql.time", Time: []coreTimeBound{{Bound: "lower", TS: "2026-12-22T06:10:12.418Z", Source: "newest my_time in the core"}}},
	}
	if ct = combineCoreTime(my); ct.Conflict || ct.NowUpper != "2026-12-22T06:10:13.000Z" {
		t.Fatalf("mysql: %+v", ct)
	}
}

// MongoDB re-test: the graph has opid 289794 waiting for write concern beside the lock-manager
// waits; the verdict says so, and a Valkey WAIT (under the busy root) is not repeated.
func TestCoreVerdictMentionsWriteConcern(t *testing.T) {
	nodes := []coreNode{{ID: "obj:mongodb lock manager", Kind: "object", Label: "a lock in the lock manager (types are needed to name the holder)"},
		{ID: "peer:write concern acknowledgements", Kind: "peer", Label: "the replica set members' acknowledgements (write concern)"},
		{ID: "op:289794", Kind: "op", Label: "opid 289794 conn248"}}
	var edges []coreEdge
	for _, op := range []string{"137218", "144386", "151554", "158722"} {
		nodes = append(nodes, coreNode{ID: "op:" + op, Kind: "op", Label: "opid " + op})
		edges = append(edges, coreEdge{From: "op:" + op, To: "obj:mongodb lock manager", Kind: "lock", Object: "waits in the lock manager"})
	}
	edges = append(edges, coreEdge{From: "op:289794", To: "peer:write concern acknowledgements", Kind: "write concern", Object: "waits for write concern", Evidence: "mongodb.hang"})
	hang := &coreEnvelope{Reader: "mongodb.hang", OK: true, Graph: &coreGraphPart{Nodes: nodes, Edges: edges}}
	proc := &coreEnvelope{Reader: "any.process", OK: true, Facts: rawFacts(map[string]string{"kind_hint": `"snapshot"`, "writer": `{}`})}
	v := buildCoreVerdict(coreVerdictInput{Envs: []*coreEnvelope{proc, hang}, Engine: "mongodb"})
	text := ""
	for _, p := range v.Paragraph {
		text += " " + p.Text
	}
	if v.Class != "hang" || !strings.Contains(text, "Also, 1 waits for write concern: op 289794 (opid 289794 conn248), on the replica set members' acknowledgements") {
		t.Fatalf("%s %q", v.Class, text)
	}
	// Valkey: WAIT -> replica ACKs -> busy client: told by the root, not again
	vk := []coreEdge{{From: "client:31", To: "obj:replica acks", Kind: "replication"}, {From: "obj:replica acks", To: "client:64", Kind: "client"},
		{From: "client:1", To: "client:64", Kind: "client"}, {From: "client:2", To: "client:64", Kind: "client"}}
	w := mergeCoreWaits([]*coreEnvelope{env("valkey.hang", []coreNode{{ID: "client:64", Kind: "session"}, {ID: "obj:replica acks", Kind: "object"}}, vk)})
	if c := coreOtherWaits(w, w.Roots); len(c) != 0 {
		t.Errorf("valkey WAIT repeated: %+v", c)
	}
}

// MySQL re-test: an abort for a long semaphore wait, every reader done, the sync array's waits
// known as ranges 0.0 to 146 s: a root and its widest wait are told (not "the wait graph has not
// been read yet"), every clause names its reader, and the tile says up to 146 s, not 0.0 s.
func TestCoreVerdictSemaphoreAbortRanges(t *testing.T) {
	var edges []coreEdge
	nodes := []coreNode{{ID: "thread:9001", Kind: "thread", Label: "LWP 9001"}}
	for i, mx := range []float64{146, 120, 33, 0.4} {
		id := "thread:" + string(rune('1'+i))
		nodes = append(nodes, coreNode{ID: id, Kind: "thread"})
		edges = append(edges, coreEdge{From: id, To: "thread:9001", Kind: "latch", Object: "rw-lock dict_operation_lock", SinceS: f64(0), SinceSMax: f64(mx), Evidence: "mysql.innodb.semaphores"})
	}
	sem := &coreEnvelope{Reader: "mysql.innodb.semaphores", OK: true, Graph: &coreGraphPart{Nodes: nodes, Edges: edges}}
	proc := &coreEnvelope{Reader: "any.process", OK: true, Facts: rawFacts(map[string]string{"kind_hint": `"crash"`, "process": `{"pid":4242}`,
		"signal":    `{"no":6,"name":"SIGABRT","code":-6,"sender_pid":4242,"self":true}`,
		"assertion": `{"file":"srv0srv.cc","line":1888,"text":"[FATAL] Semaphore wait has lasted > 600 seconds"}`})}
	v := buildCoreVerdict(coreVerdictInput{Envs: []*coreEnvelope{proc, sem}, Engine: "mysql"})
	if v.Class != "hang-abort" {
		t.Fatalf("class %s", v.Class)
	}
	for _, p := range v.Paragraph {
		if strings.Contains(p.Text, "has not been read yet") {
			t.Errorf("graph said unread: %q", p.Text)
		}
		if p.Evidence == "" && p.From == "" {
			t.Errorf("clause without evidence: %q", p.Text)
		}
	}
	var tile *coreTile
	for i := range v.Tiles {
		if v.Tiles[i].Key == "longest_wait" {
			tile = &v.Tiles[i]
		}
	}
	if tile == nil || tile.Value != "up to 146 s" {
		t.Errorf("longest wait tile %+v", tile)
	}
	// no graph from any reader that ran: then, and only then, "not read yet", still with evidence
	v = buildCoreVerdict(coreVerdictInput{Envs: []*coreEnvelope{proc}, Engine: "mysql"})
	if !strings.Contains(v.Paragraph[0].Text, "not been read yet") || v.Paragraph[0].Evidence != "any.process" {
		t.Errorf("%+v", v.Paragraph)
	}
}

// PXC re-test round 3: every clause carries a reader on a live core; Galera's aligned monotonic
// stamp yields to systemd-coredump's bound instead of "clocks disagree"; one instant from two
// readers is one source; flow control from this node is told.
func TestCoreVerdictPXCRound3(t *testing.T) {
	proc := &coreEnvelope{Reader: "any.process", OK: true, Facts: rawFacts(map[string]string{"kind_hint": `"snapshot"`, "writer": `{"at":1797919971.5}`})}
	flow := &coreEnvelope{Reader: "galera.flow", OK: true, Facts: rawFacts(map[string]string{
		"flow_control": `{"who":"self","stop_sent":1,"stop_count":1,"queue":3,"upper":2,"paused":0}`})}
	v := buildCoreVerdict(coreVerdictInput{Envs: []*coreEnvelope{flow, proc}, Engine: "galera"})
	text := ""
	for _, p := range v.Paragraph {
		if p.Evidence == "" && p.From == "" {
			t.Errorf("clause without evidence: %q", p.Text)
		}
		text += " " + p.Text
	}
	if v.Class != "snapshot" || !strings.Contains(text, "this node throttles the cluster: its receive queue (3) is at or over the upper limit (2)") {
		t.Errorf("%s %q", v.Class, text)
	}
	// NP abort core: aligned monotonic 06:20:02.467 (inferred), file name 06:20:01 (+1 s), error log 06:20:01.180
	envs := []*coreEnvelope{
		{Reader: "any.process", Time: []coreTimeBound{{Bound: "upper", TS: "2026-12-22T06:20:02.000Z",
			Source: "systemd-coredump's timestamp in the file name (core.mysqld.27.x.4242.1797920401000000; whole seconds, so up to 1 s later)"}}},
		{Reader: "galera.errorlog", Time: []coreTimeBound{{Bound: "lower", TS: "2026-12-22T06:20:02.467Z", Source: "galera.errorlog: newest Galera monotonic stamp, aligned on view 3"}}},
		{Reader: "mysql.errorlog", Time: []coreTimeBound{{Bound: "lower", TS: "2026-12-22T06:20:01.180Z", Source: "newest error-log event in memory"}}},
	}
	ct := combineCoreTime(envs)
	if ct.Conflict || ct.NowLower != "2026-12-22T06:20:01.180Z" || ct.NowUpper != "2026-12-22T06:20:02.000Z" {
		t.Fatalf("set aside: %+v", ct)
	}
	aside := false
	for _, s := range ct.Sources {
		aside = aside || (s.SetAside && s.Inferred)
	}
	if !aside {
		t.Errorf("the aligned stamp is not marked set aside: %+v", ct.Sources)
	}
	// an inferred bound that fits is used
	envs[1].Time[0].TS = "2026-12-22T06:20:01.500Z"
	if ct = combineCoreTime(envs); ct.NowLower != "2026-12-22T06:20:01.500Z" {
		t.Errorf("a fitting inferred bound: %+v", ct)
	}
	// B6: a futex deadline from any.syscalls and mysql.time, 2 ms apart, is one source and one event
	dup := []*coreEnvelope{
		{Reader: "any.syscalls", Time: []coreTimeBound{{Bound: "lower", TS: "2026-12-22T05:22:30.101Z", Source: "futex deadline of LWP 77 minus its timeout"}}},
		{Reader: "mysql.time", Time: []coreTimeBound{{Bound: "lower", TS: "2026-12-22T05:22:30.103Z", Source: "srv_monitor_thread's timed wait, set 1 s before its deadline"}}},
	}
	ct = combineCoreTime(dup)
	if len(ct.Sources) != 1 || len(ct.Events) != 1 || !strings.Contains(ct.Sources[0].Source, "also: srv_monitor") || ct.NowLower != "2026-12-22T05:22:30.103Z" {
		t.Errorf("dedupe: %+v", ct)
	}
}

// MongoDB re-test N-7: once the reduced debug file is there, a result read without types
// (mongodb.hang's "types": false, or its note in results stored before the fact) is read again.
func TestCoreReadWithoutTypes(t *testing.T) {
	hang := &coreRun{State: "done", env: &coreEnvelope{OK: true, Facts: rawFacts(map[string]string{"types": "false"})}}
	if !coreReadWithoutTypes(hang, true) || coreReadWithoutTypes(hang, false) {
		t.Error("types fact")
	}
	old := &coreRun{State: "done", env: &coreEnvelope{OK: true, Notes: []string{"symbols only: threads are not joined to operations (no types)"}}}
	if !coreReadWithoutTypes(old, true) {
		t.Error("stored before the fact")
	}
	typed := &coreRun{State: "done", env: &coreEnvelope{OK: true, Facts: rawFacts(map[string]string{"types": "true"})}}
	if coreReadWithoutTypes(typed, true) || coreReadWithoutTypes(&coreRun{State: "running"}, true) || coreReadWithoutTypes(nil, true) {
		t.Error("a typed, running or missing result is not read again")
	}
}
