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
	if v.Class != "hang" || !strings.Contains(v.Headline, "client 72") || len(v.Roots) == 0 || v.Roots[0].ID != "client:72" || v.Roots[0].Behind != 12 {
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
	how, at := coreHowAndAt(sdc, "", "2026-12-22T03:14:55Z", nil)
	if how != "crash" || at != "2026-12-22T03:14:38Z" {
		t.Errorf("sdc name: %s %s", how, at)
	}
	abrt := &coreEnvelope{Reader: "any.process", Facts: rawFacts(map[string]string{"signal": `{"no":6,"name":"SIGABRT","sender_pid":23897,"self":false}`, "kind_hint": `"crash"`})}
	if how, _ = coreHowAndAt(sdc, "", "", []*coreEnvelope{abrt}); how != "abort" {
		t.Errorf("abort: %s", how)
	}
	if s := coreSignalOf([]*coreEnvelope{abrt}); s != "SIGABRT" {
		t.Errorf("signal %q", s)
	}
	live := &coreEnvelope{Reader: "any.process", Facts: rawFacts(map[string]string{"writer": `{"at":1797908232.052}`, "kind_hint": `"snapshot"`})}
	how, at = coreHowAndAt("core.mysqld.23006.1797908232", "", "2026-12-22T02:57:23Z", []*coreEnvelope{live})
	if how != "live" || at != "2026-12-22T02:57:12Z" {
		t.Errorf("live: %s %s", how, at)
	}
	if how, _ = coreHowAndAt("core.mysqld.1.2", "SIGSEGV", "", nil); how != "crash" {
		t.Errorf("listing signal: %s", how)
	}
	if how, _ = coreHowAndAt("core.mysqld.1.2", "", "", nil); how != "live" {
		t.Errorf("nothing known: %s", how)
	}
}

// V-3: Analyse again re-runs readers that failed or read nothing (no types before the donor).
func TestCoreAnalyseRerun(t *testing.T) {
	for _, c := range []struct {
		run  *coreRun
		want bool
	}{
		{nil, true},
		{&coreRun{State: "running"}, false},
		{&coreRun{State: "failed", env: &coreEnvelope{OK: true}}, true},
		{&coreRun{State: "done", env: &coreEnvelope{OK: false, Errors: []string{"no types"}}}, true},
		{&coreRun{State: "done", env: &coreEnvelope{OK: true}}, false},
	} {
		if got := coreAnalyseRerun(c.run); got != c.want {
			t.Errorf("%+v: %v", c.run, got)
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
}
