package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func coreTestFS() fstest.MapFS {
	return fstest.MapFS{
		"_lib/base.py":           {Data: []byte("# base\n# requires: (none)\ndef base(): pass\n")},
		"_lib/elfcore.py":        {Data: []byte("# elfcore\n# requires: base\ndef elf(): pass\n")},
		"_lib/tls.py":            {Data: []byte("# tls\n# requires: base, elfcore\ndef tls(): pass\n")},
		"_kit/run-all.sh":        {Data: []byte("#!/bin/sh\necho run\n")},
		"_kit/README":            {Data: []byte("read me\n")},
		"_tools/x.yaml":          {Data: []byte("id: not.a.reader\n")},
		"tests/test_x.py":        {Data: []byte("pass\n")},
		"mysql/mdl.yaml":         {Data: []byte("id: mysql.mdl\ntitle: MDL\nengine: mysql\nproducts: [ps, pxc]\nneeds: debuginfo\ncost: seconds\nafter: [any.threads]\nview: locks\nscript: mdl.py\n")},
		"mysql/mdl.py":           {Data: []byte("# mdl\n# @@LIB:tls@@\nprint('<<DBCANVAS mysql.mdl>> {}')\n")},
		"any/threads.yaml":       {Data: []byte("id: any.threads\ntitle: Threads\nengine: any\nneeds: none\ncost: seconds\nscript: threads.py\n")},
		"any/threads.py":         {Data: []byte("# @@LIB@@\nprint(1)\n")},
		"mysql/slow.yaml":        {Data: []byte("id: mysql.slow\ntitle: Slow\nengine: mysql\ncost: minutes\nscript: slow.py\n")},
		"mysql/slow.py":          {Data: []byte("print(2)\n")},
		"galera/state.yaml":      {Data: []byte("id: galera.state\ntitle: State\nengine: galera\ncost: tens\nscript: state.py\n")},
		"galera/state.py":        {Data: []byte("# @@LIB:base,galera/_galera@@\nprint(3)\n")},
		"galera/test_state.py":   {Data: []byte("def test(): pass\n")},
		"galera/test_state.yaml": {Data: []byte("id: test.state\nengine: galera\nscript: test_state.py\n")},
		"galera/_helper.yaml":    {Data: []byte("id: helper\nengine: galera\nscript: _galera.py\n")},
		"galera/testdata/x.yaml": {Data: []byte("id: td.x\nengine: galera\nscript: x.py\n")},
		"galera/tests/y.yaml":    {Data: []byte("id: td.y\nengine: galera\nscript: y.py\n")},
		"galera/_galera.py":      {Data: []byte("# helper, not a reader\n")},
		"postgres/a.yaml":        {Data: []byte("id: pg.a\ntitle: A\nengine: postgres\ncost: seconds\nscript: a.py\n")},
		"postgres/a.py":          {Data: []byte("print(4)\n")},
		"valkey/hidden.yaml":     {Data: []byte("id: valkey.h\ntitle: H\nengine: valkey\ncost: seconds\nscript: h.py\nhidden: true\n")},
		"valkey/h.py":            {Data: []byte("print(5)\n")},
	}
}

func TestCoreRegistryParseAndInline(t *testing.T) {
	reg, err := loadCoreRegistry(coreTestFS())
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.validateAfter(); err != nil {
		t.Fatal(err)
	}
	if len(reg.Readers) != 6 {
		t.Fatalf("want 6 readers, got %d", len(reg.Readers))
	}
	mdl := reg.get("mysql.mdl")
	if mdl == nil || mdl.Cost != "seconds" || mdl.View != "locks" || len(mdl.Products) != 2 {
		t.Fatalf("mdl parsed wrong: %+v", mdl)
	}
	// @@LIB:tls@@ pulls in what tls requires, dependencies first, and the marker is gone.
	b := mdl.body
	ib, ie, it := strings.Index(b, "def base()"), strings.Index(b, "def elf()"), strings.Index(b, "def tls()")
	if ib < 0 || ie < 0 || it < 0 || !(ib < ie && ie < it) || strings.Contains(b, "@@LIB") {
		t.Fatalf("lib inlining wrong:\n%s", b)
	}
	if strings.Count(b, "def base()") != 1 {
		t.Fatalf("base inlined twice:\n%s", b)
	}
	th := reg.get("any.threads").body
	if !strings.Contains(th, "def base()") || !strings.Contains(th, "def tls()") || strings.Contains(th, "@@LIB@@") {
		t.Fatalf("@@LIB@@ should inline every helper:\n%s", th)
	}
	gs := reg.get("galera.state").body
	if !strings.Contains(gs, "# helper, not a reader") || !strings.Contains(gs, "def base()") || strings.Contains(gs, "def tls()") {
		t.Fatalf("named and per-engine includes:\n%s", gs)
	}
	if strings.Contains(th, "helper, not a reader") {
		t.Fatal("a bare @@LIB@@ inlines only _lib, not engine helpers")
	}
	for _, id := range []string{"test.state", "helper", "td.x", "td.y"} {
		if reg.get(id) != nil {
			t.Fatalf("%s is a test or helper, not a reader", id)
		}
	}
	if reg.get("not.a.reader") != nil {
		t.Fatal("_tools must not be read as readers")
	}
	slow := reg.get("mysql.slow")
	if slow.Needs != "debuginfo" {
		t.Fatalf("needs default: %q", slow.Needs)
	}
	if coreReaderTimeout("seconds") != 60*time.Second || coreReaderTimeout("tens") != 180*time.Second || coreReaderTimeout("minutes") != 600*time.Second {
		t.Fatal("timeouts by cost")
	}
}

func TestCoreRegistryValidation(t *testing.T) {
	cases := map[string]fstest.MapFS{
		"is already used": {"a/x.yaml": {Data: []byte("id: a.x\nengine: any\nscript: x.py\n")}, "a/x.py": {Data: []byte("")},
			"a/y.yaml": {Data: []byte("id: a.x\nengine: any\nscript: x.py\n")}},
		"unknown engine":       {"a/x.yaml": {Data: []byte("id: a.x\nengine: oracle\nscript: x.py\n")}, "a/x.py": {Data: []byte("")}},
		"script x.py":          {"a/x.yaml": {Data: []byte("id: a.x\nengine: any\nscript: x.py\n")}},
		"do not exist in _lib": {"a/x.yaml": {Data: []byte("id: a.x\nengine: any\nscript: x.py\n")}, "a/x.py": {Data: []byte("# @@LIB:nope@@\n")}},
		"unknown cost":         {"a/x.yaml": {Data: []byte("id: a.x\nengine: any\ncost: hours\nscript: x.py\n")}, "a/x.py": {Data: []byte("")}},
		"no id":                {"a/x.yaml": {Data: []byte("engine: any\nscript: x.py\n")}, "a/x.py": {Data: []byte("")}},
	}
	for want, fsys := range cases {
		_, err := loadCoreRegistry(fsys)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want error containing %q, got %v", want, err)
		}
	}
	reg, _ := loadCoreRegistry(fstest.MapFS{"a/x.yaml": {Data: []byte("id: a.x\nengine: any\nafter: [b.y]\nscript: x.py\n")}, "a/x.py": {Data: []byte("")}})
	if err := reg.validateAfter(); err == nil {
		t.Error("after naming a missing reader must be an error")
	}
}

func TestCoreRegistryEmbedded(t *testing.T) {
	reg, err := coreReaders()
	if err != nil {
		t.Fatal(err)
	}
	ex := reg.get("any.example")
	if ex == nil || !ex.Hidden || ex.Needs != "none" {
		t.Fatalf("the fixture reader should be embedded and hidden: %+v", ex)
	}
	for _, id := range coreSetFor(reg, "ps", "cheap") {
		if id == "any.example" {
			t.Fatal("hidden reader in a set")
		}
	}
}

func TestCoreApplyAndSets(t *testing.T) {
	reg, _ := loadCoreRegistry(coreTestFS())
	cheap := coreSetFor(reg, "ps", "cheap")
	if strings.Join(cheap, ",") != "any.threads,mysql.mdl" {
		t.Fatalf("cheap set for ps: %v", cheap)
	}
	all := coreSetFor(reg, "pxc", "all")
	if strings.Join(all, ",") != "any.threads,mysql.mdl,galera.state,mysql.slow" {
		t.Fatalf("all set for pxc: %v", all)
	}
	if reg.get("mysql.mdl").applies("mariadb") {
		t.Fatal("products filter")
	}
	if !reg.get("pg.a").applies("postgresql") || reg.get("pg.a").applies("ps") {
		t.Fatal("engine filter")
	}
	if got := coreSetFor(reg, "valkey", "all"); len(got) != 1 || got[0] != "any.threads" {
		t.Fatalf("hidden reader in valkey set: %v", got)
	}
}

func TestCoreKit(t *testing.T) {
	reg, _ := loadCoreRegistry(coreTestFS())
	b, err := reg.buildCoreKit("galera")
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	files := map[string]string{}
	modes := map[string]int64{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(tr)
		files[h.Name] = string(body)
		modes[h.Name] = h.Mode
	}
	p := "dbcanvas-core-kit-galera/"
	for _, f := range []string{"readers/mysql/mdl.py", "readers/mysql/mdl.yaml", "readers/galera/state.py", "readers/any/threads.py", "readers/INDEX.tsv", "run-all.sh", "README"} {
		if _, ok := files[p+f]; !ok {
			t.Errorf("kit lacks %s (has %v)", f, coreKeysOf(files))
		}
	}
	for f := range files {
		if strings.HasPrefix(f, p+"readers/postgres/") {
			t.Error("postgres reader in a galera kit")
		}
	}
	if !strings.Contains(files[p+"readers/mysql/mdl.py"], "def tls()") {
		t.Error("kit script must have the helpers inlined")
	}
	if modes[p+"run-all.sh"] != 0o755 || modes[p+"README"] != 0o644 {
		t.Errorf("modes: %o %o", modes[p+"run-all.sh"], modes[p+"README"])
	}
	if _, err := reg.buildCoreKit("oracle"); err == nil {
		t.Error("unknown engine")
	}
}

func coreKeysOf(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestParseCoreEnvelopeNoisy(t *testing.T) {
	out := strings.Join([]string{
		"[New LWP 1234]",
		"warning: Can't open file /dev/shm/x during file-backed mapping note processing",
		"<<DBCANVAS mysql.other>> {\"reader\":\"mysql.other\",\"ok\":true}",
		"Reading symbols from /usr/sbin/mysqld...",
		`some note  <<DBCANVAS mysql.mdl>> {"reader":"mysql.mdl","v":1,"ok":true,"took_ms":12,"sections":[{"title":"x","kind":"text","text":"a"}],"graph":{"nodes":[{"id":"thread:1","kind":"thread"}],"edges":[]},"facts":{"threads":3}} trailing junk`,
		"(gdb) ",
	}, "\r\n")
	env, raw, err := parseCoreEnvelope(out, "mysql.mdl")
	if err != nil {
		t.Fatal(err)
	}
	if env.Reader != "mysql.mdl" || !env.OK || env.TookMs != 12 || len(env.Sections) != 1 || env.Graph == nil || len(env.Graph.Nodes) != 1 {
		t.Fatalf("envelope: %+v", env)
	}
	if !json.Valid(raw) || strings.Contains(string(raw), "junk") {
		t.Fatalf("raw: %s", raw)
	}
	_, _, err = parseCoreEnvelope("Python Exception <class 'gdb.error'>: No symbol \"trx_sys\" in current context.\nError occurred in Python", "mysql.mdl")
	if err == nil || !strings.Contains(err.Error(), "No symbol") {
		t.Fatalf("missing line should say what gdb said: %v", err)
	}
	_, _, err = parseCoreEnvelope("<<DBCANVAS mysql.mdl>> {broken", "mysql.mdl")
	if err == nil {
		t.Fatal("broken JSON")
	}
}

func f64(v float64) *float64 { return &v }

func env(rid string, nodes []coreNode, edges []coreEdge) *coreEnvelope {
	return &coreEnvelope{Reader: rid, OK: true, Graph: &coreGraphPart{Nodes: nodes, Edges: edges}}
}

func TestMergeCoreWaitsHoldsAndRoots(t *testing.T) {
	a := env("any.syscalls", []coreNode{
		{ID: "thread:10", Kind: "thread", Label: "log writer"},
		{ID: "file:./#innodb_redo/#ib_redo9", Kind: "file", Label: "./#innodb_redo/#ib_redo9"},
	}, []coreEdge{
		{From: "thread:10", To: "file:./#innodb_redo/#ib_redo9", Kind: "disk", Object: "pwrite64", SinceS: f64(900)},
	})
	b := env("mysql.waits", []coreNode{
		{ID: "thread:10", Sub: "InnoDB", LWP: 10},
		{ID: "obj:LOCK_log", Label: "mysql_bin_log.LOCK_log"},
	}, []coreEdge{
		{From: "thread:20", To: "thread:10", Kind: "condvar", Object: "log_write_up_to", SinceS: f64(30)},
		{From: "thread:21", To: "obj:LOCK_log", Kind: "mutex"},
		{From: "thread:22", To: "obj:LOCK_log", Kind: "mutex", SinceS: f64(40)},
		{From: "thread:20", To: "obj:LOCK_log", Kind: "holds"},
		// duplicate from another reader, longer since
		{From: "thread:20", To: "thread:10", Kind: "condvar", Object: "log_write_up_to", SinceS: f64(31)},
	})
	w := mergeCoreWaits([]*coreEnvelope{a, b})
	if n := w.byID["thread:10"]; n.Label != "log writer" || n.Sub != "InnoDB" || n.LWP != 10 || len(n.Evidence) != 2 {
		t.Fatalf("node merge: %+v", n)
	}
	if w.byID["obj:LOCK_log"] != nil {
		t.Fatal("a held object should collapse onto its holder")
	}
	var toHolder int
	for _, e := range w.Edges {
		if e.Kind == "holds" {
			t.Fatal("holds edges are not wait edges")
		}
		if e.To == "thread:20" && e.Via == "obj:LOCK_log" && e.Object == "mysql_bin_log.LOCK_log" {
			toHolder++
		}
		if e.From == "thread:20" && e.To == "thread:10" && *e.SinceS != 31 {
			t.Fatalf("dedupe keeps the longest since: %v", *e.SinceS)
		}
	}
	if toHolder != 2 || len(w.Holds) != 1 {
		t.Fatalf("collapsed edges: %d, holds %d: %+v", toHolder, len(w.Holds), w.Edges)
	}
	if len(w.Roots) != 1 {
		t.Fatalf("roots: %+v", w.Roots)
	}
	r := w.Roots[0]
	if r.ID != "thread:10" || r.Behind != 3 || r.Direct != 1 || r.LongestS == nil || *r.LongestS != 900 || len(r.WaitsOn) != 1 {
		t.Fatalf("root: %+v", r)
	}
	if strings.Join(w.Filters.Kinds, ",") != "condvar,disk,mutex" {
		t.Fatalf("filters: %v", w.Filters)
	}
	if strings.Join(w.Sources, ",") != "any.syscalls,mysql.waits" {
		t.Fatalf("sources: %v", w.Sources)
	}
}

func TestMergeCoreWaitsCycle(t *testing.T) {
	w := mergeCoreWaits([]*coreEnvelope{env("mysql.mutexes", nil, []coreEdge{
		{From: "thread:1", To: "thread:2", Kind: "mutex"},
		{From: "thread:2", To: "thread:3", Kind: "mutex"},
		{From: "thread:3", To: "thread:1", Kind: "mutex"},
		{From: "thread:4", To: "thread:1", Kind: "mutex", SinceS: f64(5)},
		{From: "thread:5", To: "thread:4", Kind: "mutex"},
		{From: "thread:6", To: "thread:6", Kind: "mutex"},
	})})
	if len(w.Cycles) != 2 {
		t.Fatalf("cycles: %v", w.Cycles)
	}
	var big *coreRoot
	for i := range w.Roots {
		if len(w.Roots[i].Cycle) == 3 {
			big = &w.Roots[i]
		}
	}
	if big == nil || big.Behind != 2 || big.Direct != 1 {
		t.Fatalf("cycle root: %+v", w.Roots)
	}
	for _, r := range w.Roots {
		if len(r.Cycle) == 0 {
			t.Fatalf("no plain roots in a deadlock: %+v", r)
		}
	}
}

// The lab case of spec 17.6: an abort by InnoDB's semaphore monitor, under which three roots: the
// log writer in pwrite on the redo log, the slow-log writer in write, and a session in openat of a
// new temporary tablespace holding the temp-pool latch.
func labHangAbort() []*coreEnvelope {
	t := true
	sig, _ := json.Marshal(coreSignalFact{No: 6, Name: "SIGABRT", SenderPID: 4242, Self: &t})
	as, _ := json.Marshal(coreAssertFact{File: "srv0srv.cc", Line: 2043, Text: "[FATAL] Semaphore wait has lasted > 60 seconds. We intentionally crash the server because it appears to be hung."})
	threads := &coreEnvelope{Reader: "any.threads", OK: true, Facts: map[string]json.RawMessage{
		"signal": sig, "assertion": as, "threads": json.RawMessage("39"),
		"process": json.RawMessage(`{"pid":4242,"exe":"/usr/sbin/mysqld"}`),
	}, Time: []coreTimeBound{{Bound: "upper", TS: "2026-12-19T10:33:55.120Z", Source: "core file written"}}}
	nodes := []coreNode{
		{ID: "thread:25839", Kind: "thread", Label: "InnoDB log writer"},
		{ID: "file:./#innodb_redo/#ib_redo182", Kind: "file", Label: "./#innodb_redo/#ib_redo182"},
		{ID: "thread:33082", Kind: "thread", Label: "session 113"},
		{ID: "file:/var/lib/mysql/slow.log", Kind: "file", Label: "/var/lib/mysql/slow.log"},
		{ID: "thread:51100", Kind: "thread", Label: "session 210"},
		{ID: "file:./#innodb_temp/temp_21.ibt", Kind: "file", Label: "./#innodb_temp/temp_21.ibt"},
		{ID: "obj:slow LOCK_log", Kind: "object", Label: "slow log LOCK_log"},
		{ID: "obj:TEMP_POOL_MANAGER", Kind: "object", Label: "TEMP_POOL_MANAGER"},
	}
	edges := []coreEdge{
		{From: "thread:25839", To: "file:./#innodb_redo/#ib_redo182", Kind: "disk", Object: "pwrite64", SinceS: f64(791)},
		{From: "thread:33082", To: "file:/var/lib/mysql/slow.log", Kind: "disk", Object: "write", SinceS: f64(780)},
		{From: "thread:51100", To: "file:./#innodb_temp/temp_21.ibt", Kind: "syscall", Object: "openat", SinceS: f64(75)},
		{From: "thread:33082", To: "obj:slow LOCK_log", Kind: "holds"},
		{From: "thread:51100", To: "obj:TEMP_POOL_MANAGER", Kind: "holds"},
	}
	for i := 0; i < 8; i++ {
		edges = append(edges, coreEdge{From: "thread:" + string(rune('a'+i)), To: "thread:25839", Kind: "condvar", Object: "log_write_up_to", SinceS: f64(700)})
	}
	for i := 0; i < 7; i++ {
		edges = append(edges, coreEdge{From: "thread:s" + string(rune('a'+i)), To: "obj:slow LOCK_log", Kind: "mutex", SinceS: f64(600)})
	}
	for i := 0; i < 3; i++ {
		edges = append(edges, coreEdge{From: "thread:t" + string(rune('a'+i)), To: "obj:TEMP_POOL_MANAGER", Kind: "latch", SinceS: f64(70)})
	}
	waits := &coreEnvelope{Reader: "mysql.waits", OK: true, Graph: &coreGraphPart{Nodes: nodes, Edges: edges},
		Time: []coreTimeBound{
			{Bound: "lower", TS: "2026-12-19T10:20:41.500Z", Source: "newest session start"},
			{Bound: "lower", TS: "2026-12-19T10:32:43.000Z", Source: "first sync cell reserved"},
			{Bound: "upper", TS: "2026-12-19T10:34:10.000Z", Source: "futex deadline"},
		}}
	return []*coreEnvelope{threads, waits}
}

func TestCoreVerdictHangAbort(t *testing.T) {
	v := buildCoreVerdict(coreVerdictInput{Envs: labHangAbort(), Engine: "mysql",
		Diagnosis: &gdbVerdict{Class: "assertion", Headline: "Assertion in srv_error_monitor_thread"}})
	if v.Class != "hang-abort" {
		t.Fatalf("class %q: %+v", v.Class, v.Paragraph)
	}
	if len(v.Roots) != 3 || v.Roots[0].ID != "thread:25839" || v.Roots[0].Behind != 8 || v.Roots[1].Behind != 7 || v.Roots[2].Behind != 3 {
		t.Fatalf("roots: %+v", v.Roots)
	}
	text := ""
	for _, c := range v.Paragraph {
		text += c.Text + "\n"
	}
	for _, want := range []string{"InnoDB log writer", "pwrite64", "#ib_redo182", "791 s", "slow.log", "temp_21.ibt", "TEMP_POOL_MANAGER", "Semaphore wait", "invisible"} {
		if !strings.Contains(text+v.Headline, want) {
			t.Errorf("paragraph lacks %q:\n%s", want, text)
		}
	}
	// the hang comes first, the abort second
	if strings.Index(text, "log writer") > strings.Index(text, "Semaphore wait") {
		t.Errorf("hang first, abort second:\n%s", text)
	}
	if v.Paragraph[0].Evidence != "mysql.waits" {
		t.Errorf("root clause evidence: %+v", v.Paragraph[0])
	}
	var assertEv string
	for _, c := range v.Paragraph {
		if strings.Contains(c.Text, "Semaphore wait") {
			assertEv = c.Evidence
		}
	}
	if assertEv != "any.threads" {
		t.Errorf("abort clause evidence %q", assertEv)
	}
	// time: max of lower bounds, min of upper bounds
	if v.Time.NowLower != "2026-12-19T10:32:43.000Z" || v.Time.NowUpper != "2026-12-19T10:33:55.120Z" || v.Time.Conflict {
		t.Errorf("time: %+v", v.Time)
	}
	if len(v.Time.Sources) != 4 || v.Time.Sources[0].Reader != "mysql.waits" {
		t.Errorf("time sources: %+v", v.Time.Sources)
	}
	tiles := map[string]string{}
	for _, tl := range v.Tiles {
		tiles[tl.Key] = tl.Value
	}
	if tiles["threads"] != "39" || !strings.HasPrefix(tiles["longest_wait"], "791 s") || !strings.HasPrefix(tiles["roots"], "3") {
		t.Errorf("tiles: %+v", v.Tiles)
	}
}

func TestCoreVerdictSnapshotKilledCluster(t *testing.T) {
	// live core: no signal, no wait with many behind it
	live := &coreEnvelope{Reader: "any.threads", OK: true, Facts: map[string]json.RawMessage{
		"threads": json.RawMessage("12"), "sessions": json.RawMessage(`{"total":5,"running":1,"idle":4}`)},
		Graph: &coreGraphPart{Edges: []coreEdge{{From: "thread:1", To: "thread:2", Kind: "mutex", SinceS: f64(0.1)}}}}
	v := buildCoreVerdict(coreVerdictInput{Envs: []*coreEnvelope{live}, SessionOpen: true})
	if v.Class != "snapshot" {
		t.Fatalf("snapshot: %s %+v", v.Class, v.Paragraph)
	}
	if !strings.Contains(v.Paragraph[len(v.Paragraph)-1].Text, "5 (1 running, 4 idle)") {
		t.Errorf("sessions clause: %+v", v.Paragraph)
	}
	// the same live core with a pile-up is a hang
	var edges []coreEdge
	for i := 0; i < 5; i++ {
		edges = append(edges, coreEdge{From: "session:" + string(rune('1'+i)), To: "session:99", Kind: "metadata lock", SinceS: f64(40)})
	}
	pile := &coreEnvelope{Reader: "mysql.mdl", OK: true, Graph: &coreGraphPart{Edges: edges}}
	v = buildCoreVerdict(coreVerdictInput{Envs: []*coreEnvelope{live, pile}, SessionOpen: true})
	if v.Class != "hang" || !strings.Contains(v.Headline, "session 99") {
		t.Fatalf("hang: %s %q", v.Class, v.Headline)
	}
	// SIGTERM from another process
	killed := &coreEnvelope{Reader: "any.signal", OK: true, Facts: map[string]json.RawMessage{
		"signal":  json.RawMessage(`{"no":15,"name":"SIGTERM","sender_pid":1,"self":false,"sender_name":"systemd"}`),
		"process": json.RawMessage(`{"pid":700}`)}}
	v = buildCoreVerdict(coreVerdictInput{Envs: []*coreEnvelope{killed}, SessionOpen: true, SessionSignal: "SIGTERM"})
	if v.Class != "killed" || !strings.Contains(v.Headline, "process 1 (systemd)") || v.Paragraph[0].Evidence != "any.signal" {
		t.Fatalf("killed: %s %q %+v", v.Class, v.Headline, v.Paragraph)
	}
	// SIGKILL needs no sender
	v = buildCoreVerdict(coreVerdictInput{Envs: []*coreEnvelope{{Reader: "x", OK: true, Facts: map[string]json.RawMessage{"signal": json.RawMessage(`{"no":9}`)}}}})
	if v.Class != "killed" {
		t.Fatalf("sigkill: %s", v.Class)
	}
	// cluster: non-Primary wins over the crash
	cl := &coreEnvelope{Reader: "galera.state", OK: true, Facts: map[string]json.RawMessage{
		"cluster": json.RawMessage(`{"status":"non-Primary","size":1}`), "signal": json.RawMessage(`{"no":6,"name":"SIGABRT","self":true}`)}}
	v = buildCoreVerdict(coreVerdictInput{Envs: []*coreEnvelope{cl}, Engine: "mysql"})
	if v.Class != "cluster" || !strings.Contains(v.Headline, "non-Primary") || v.Paragraph[0].Evidence != "galera.state" {
		t.Fatalf("cluster: %s %q", v.Class, v.Headline)
	}
	tiles := map[string]string{}
	for _, tl := range v.Tiles {
		tiles[tl.Key] = tl.Value
	}
	if tiles["cluster"] != "non-Primary" {
		t.Errorf("cluster tile: %+v", v.Tiles)
	}
}

func TestCoreVerdictKeepsDiagnosis(t *testing.T) {
	d := &gdbVerdict{Class: "null-deref", Headline: "It dereferenced thd, which was 0x0.", Why: "thd was never set."}
	v := buildCoreVerdict(coreVerdictInput{SessionOpen: true, SessionSignal: "SIGSEGV", Diagnosis: d})
	if v.Class != "null-deref" || v.Paragraph[0].From != "diagnosis" || len(v.Paragraph) != 2 {
		t.Fatalf("diagnosis kept: %+v", v)
	}
	v = buildCoreVerdict(coreVerdictInput{})
	if v.Class != "unknown" {
		t.Fatalf("nothing read: %s", v.Class)
	}
}

func TestCombineCoreTime(t *testing.T) {
	envs := []*coreEnvelope{
		{Reader: "a", Time: []coreTimeBound{{Bound: "lower", TS: "2026-12-19T10:00:00Z"}, {Bound: "upper", TS: "2026-12-19T10:10:00.250+00:00"}, {Bound: "lower", TS: "garbage"}}},
		{Reader: "b", Time: []coreTimeBound{{Bound: "lower", TS: "2026-12-19T10:04:51.000Z", Source: "error log"}, {Bound: "upper", TS: "2026-12-19T10:20:45Z"}}},
	}
	ct := combineCoreTime(envs)
	if ct.NowLower != "2026-12-19T10:04:51.000Z" || ct.NowUpper != "2026-12-19T10:10:00.250Z" || ct.SpanS == nil || *ct.SpanS != 309.25 || len(ct.Sources) != 4 {
		t.Fatalf("%+v", ct)
	}
	if s := coreTimeSentence(ct); !strings.Contains(s, "(error log)") {
		t.Errorf("sentence: %s", s)
	}
	// a point pins it; a lower bound after an upper one is a conflict
	ct = combineCoreTime([]*coreEnvelope{{Reader: "c", Time: []coreTimeBound{{Bound: "point", TS: "2026-12-19T10:05:00Z"}}}})
	if ct.NowLower != ct.NowUpper || *ct.SpanS != 0 {
		t.Fatalf("point: %+v", ct)
	}
	ct = combineCoreTime([]*coreEnvelope{{Reader: "c", Time: []coreTimeBound{{Bound: "lower", TS: "2026-12-19T11:00:00Z"}, {Bound: "upper", TS: "2026-12-19T10:00:00Z"}}}})
	if !ct.Conflict {
		t.Fatal("conflict")
	}
}

func TestParseCoreIDAndVars(t *testing.T) {
	id, err := parseCoreID("12~node-3~core.mysqld.1234")
	if err != nil || id.StackID != 12 || id.NodeID != "node-3" || id.Core != "core.mysqld.1234" || id.String() != "12~node-3~core.mysqld.1234" {
		t.Fatalf("%+v %v", id, err)
	}
	for _, bad := range []string{"x~n~c", "12~n", "12~~c", "12~n~..", "12~n~a/b"} {
		if _, err := parseCoreID(bad); err == nil {
			t.Errorf("%q should not parse", bad)
		}
	}
	got := pyAssignments(map[string]string{"DBC_BESIDE": `/x/"y"`, "DBC_ZED": "1", "BAD": "no", "DBC_TEXT": "1"})
	want := `python DBC_TEXT = 0; DBC_BESIDE = "/x/\"y\""; DBC_TYPE_DONOR = None; DBC_CORE_FACTS = None; DBC_SYMBOLS_ONLY = None; DBC_ZED = "1"`
	if got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}
	recs := parseNodeStore("@@FILE any.threads\n{\"reader\":\"any.threads\",\"ok\":true}\n@@FILE bad\n{nope\n")
	if len(recs) != 1 || recs[0].rid != "any.threads" {
		t.Fatalf("%+v", recs)
	}
}

func TestCoreRunQueueAndCache(t *testing.T) {
	dir := t.TempDir()
	old := coreReaderCacheDir
	coreReaderCacheDir = func() string { return dir }
	defer func() { coreReaderCacheDir = old }()

	id := coreID{StackID: 1, NodeID: "n1", Core: "core.1"}
	cs := &coreRunState{id: id, buildID: "abc", runs: map[string]*coreRun{}, vars: map[string]map[string]string{}}
	release := make(chan struct{})
	started := make(chan string, 4)
	var seenVars map[string]string
	cs.run = func(ctx context.Context, rd *coreReader, vars map[string]string) (string, error) {
		started <- rd.ID
		seenVars = vars
		select {
		case <-release:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		return "noise\n<<DBCANVAS any.example>> {\"reader\":\"any.example\",\"v\":1,\"ok\":true,\"facts\":{\"threads\":4}}\n", nil
	}
	drained := make(chan struct{}, 4)
	cs.idle = func() { drained <- struct{}{} }

	q := cs.enqueue([]string{"any.example"}, map[string]string{"DBC_BESIDE": "/b"})
	if len(q) != 1 {
		t.Fatal(q)
	}
	<-started
	cs.mu.Lock()
	st := cs.runs["any.example"].State
	cs.mu.Unlock()
	if st != "running" {
		t.Fatalf("state %s", st)
	}
	if again := cs.enqueue([]string{"any.example"}, nil); len(again) != 0 {
		t.Fatal("a running reader is not queued twice")
	}
	close(release)
	<-drained
	cs.mu.Lock()
	r := cs.runs["any.example"]
	cs.mu.Unlock()
	if r.State != "done" || r.env == nil || r.At == nil || seenVars["DBC_BESIDE"] != "/b" {
		t.Fatalf("after run: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(cs.cacheDir(), "any.example.json")); err != nil {
		t.Fatalf("host cache not written: %v", err)
	}
	// a fresh state for the same core and build reads the cache: instant
	cs2 := coreStateFor(id, "abc")
	if envs := cs2.envelopes(); len(envs) != 1 || envs[0].Reader != "any.example" {
		t.Fatalf("cache reload: %+v", envs)
	}
	// another build of the same core name does not
	if envs := coreStateFor(id, "other").envelopes(); len(envs) != 0 {
		t.Fatal("cache must be keyed by build id")
	}

	// cancel a running reader
	block := make(chan struct{})
	cs.run = func(ctx context.Context, rd *coreReader, vars map[string]string) (string, error) {
		started <- rd.ID
		select {
		case <-block:
		case <-ctx.Done():
		}
		return "", ctx.Err()
	}
	cs.enqueue([]string{"any.example"}, nil)
	<-started
	if !cs.cancelRun("any.example", "cancelled") {
		t.Fatal("cancel")
	}
	<-drained
	cs.mu.Lock()
	r = cs.runs["any.example"]
	cs.mu.Unlock()
	if r.State != "idle" || r.Error != "cancelled" {
		t.Fatalf("after cancel: %+v", r)
	}
	// a failure that printed no line is "failed" with what gdb said
	cs.run = func(ctx context.Context, rd *coreReader, vars map[string]string) (string, error) {
		return "Python Exception <class 'gdb.error'>: No frame selected.", nil
	}
	cs.enqueue([]string{"any.example"}, nil)
	<-drained
	cs.mu.Lock()
	r = cs.runs["any.example"]
	cs.mu.Unlock()
	if r.State != "failed" || !strings.Contains(r.Error, "No frame selected") || r.env == nil {
		t.Fatalf("failure (keeping the earlier result): %+v", r)
	}
}

// TestCoreInlineMatchesReference: the Go inliner's output equals _lib/inline.py's (the reference
// implementation) for every reader that has a marker. Skipped where the real _lib or python3 is
// not present.
func TestCoreInlineMatchesReference(t *testing.T) {
	ref := filepath.Join("core_readers", "_lib", "inline.py")
	if _, err := os.Stat(ref); err != nil {
		t.Skip("no _lib/inline.py in this tree")
	}
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	reg, err := loadCoreRegistry(os.DirFS("core_readers"))
	if reg == nil {
		t.Fatal(err)
	}
	if err != nil {
		t.Logf("(readers left out: %v)", err) // TestCoreRegistryEmbedded fails on these
	}
	n := 0
	for _, rd := range reg.Readers {
		p := filepath.Join("core_readers", rd.Dir, rd.Script)
		raw, _ := os.ReadFile(p)
		m := coreLibMarker.FindStringSubmatch(string(raw))
		if m == nil || strings.Contains(m[1], "/") {
			continue // no marker, or an engine-helper include inline.py does not know
		}
		out, err := exec.Command(py, "-I", ref, p).Output()
		if err != nil {
			t.Fatalf("%s: inline.py: %v", rd.ID, err)
		}
		if string(out) != rd.body {
			t.Errorf("%s: Go inlining differs from inline.py (%d vs %d bytes)", rd.ID, len(rd.body), len(out))
		}
		n++
	}
	t.Logf("%d readers compared", n)
}

// The embedded kit is laid out as its own read-core.sh walks it, with the core writer.
func TestCoreKitEmbeddedLayout(t *testing.T) {
	reg, err := coreReaders()
	if err != nil {
		t.Fatal(err)
	}
	b, err := reg.buildCoreKit("galera")
	if err != nil {
		t.Fatal(err)
	}
	if p := os.Getenv("DBC_KIT_OUT"); p != "" {
		_ = os.WriteFile(p, b, 0o644)
	}
	gz, _ := gzip.NewReader(bytes.NewReader(b))
	tr := tar.NewReader(gz)
	have := map[string]bool{}
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		have[strings.TrimPrefix(h.Name, "dbcanvas-core-kit-galera/")] = true
	}
	for _, f := range []string{"read-core.sh", "dbcanvas-core-collect.sh", "dbcanvas-corewriter.py", "README.md",
		"readers/any/threads.py", "readers/mysql/mdl.py", "readers/mysql/innodb.semaphores.py", "readers/galera/state.py"} {
		if !have[f] {
			t.Errorf("the galera kit lacks %s", f)
		}
	}
}

// PXC re-test 4 (V1): the abort core of a non-Primary member DBCanvas took. The verdict is of
// class cluster and still says who sent the abort (the take's record, read by any.process) and
// when the node left the Primary component and whom it lost (galera.view, galera.errorlog).
func TestCoreVerdictClusterAbortTakenByDBCanvas(t *testing.T) {
	proc := &coreEnvelope{Reader: "any.process", OK: true, Facts: map[string]json.RawMessage{
		"process":   json.RawMessage(`{"pid":26520,"exe":"/usr/sbin/mysqld"}`),
		"signal":    json.RawMessage(`{"no":6,"name":"SIGABRT","code":-6,"self":false,"sender_pid":41234,"sender_name":"DBCanvas, the abort take"}`),
		"kind_hint": json.RawMessage(`"crash"`)}}
	elog := &coreEnvelope{Reader: "galera.errorlog", OK: true, Facts: map[string]json.RawMessage{
		"cluster_events": json.RawMessage(`{"episode_start":"2026-12-22T08:18:17.100Z","non_primary_since":"2026-12-22T08:18:23.630Z"}`)}}
	view := &coreEnvelope{Reader: "galera.view", OK: true, Facts: map[string]json.RawMessage{
		"cluster": json.RawMessage(`{"status":"non-Primary","conf_id":-1,"primary":false,"members":["pxc-3"],"size":1,"last_primary":{"conf_id":5,"members":["pxc-1","pxc-2","pxc-3"]}}`)}}
	v := buildCoreVerdict(coreVerdictInput{Envs: []*coreEnvelope{proc, elog, view}, Engine: "mysql"})
	if v.Class != "cluster" {
		t.Fatalf("class %s", v.Class)
	}
	var texts []string
	ev := map[string]string{}
	for _, c := range v.Paragraph {
		texts = append(texts, c.Text)
		ev[c.Text] = c.Evidence
	}
	all := strings.Join(texts, "\n")
	np := "It was non-Primary since 08:18:23.630 UTC, having lost pxc-1 and pxc-2 (last Primary view 5: pxc-1, pxc-2, pxc-3)."
	if ev[np] != "galera.errorlog" {
		t.Errorf("non-Primary clause missing or without evidence:\n%s", all)
	}
	sent := "Then DBCanvas took an abort core: its take, process 41234, sent SIGABRT."
	if ev[sent] != "any.process" {
		t.Errorf("sender clause missing or without evidence:\n%s", all)
	}
	if strings.Contains(all, "The process then stopped on") {
		t.Errorf("the plain stop sentence is said beside the sender:\n%s", all)
	}
	// A Primary node says nothing of the kind.
	if c := coreNonPrimaryClause(mergeCoreFacts([]*coreEnvelope{{Reader: "galera.view", Facts: map[string]json.RawMessage{
		"cluster": json.RawMessage(`{"status":"Primary","primary":true,"members":["a","b"]}`)}}})); c != nil {
		t.Errorf("primary: %+v", c)
	}
}

// MySQL re-test 4: an idle session in ppoll on its socket is idle, not "running ppoll" (V-1); a
// live core whose widest wait is not yet a hang says what it is, not "no wait has many threads
// behind it" (V-2).
func TestCoreVerdictIdleInPollAndWidestRoot(t *testing.T) {
	w := &coreWaits{byID: map[string]*coreNode{"session:19": {ID: "session:19", Label: "conn 19", Doing: "ppoll(fds 36)"}}}
	s := coreRootSentence(coreRoot{ID: "session:19", Behind: 4, Holds: []string{"MDL on shop.orders"}}, w)
	if strings.Contains(s, "running ppoll") || !strings.Contains(s, "is idle, waiting for its client (ppoll(fds 36))") {
		t.Errorf("idle in ppoll: %s", s)
	}
	w.byID["session:20"] = &coreNode{ID: "session:20", Label: "conn 20", Doing: "ALTER TABLE t ADD c INT"}
	if s := coreRootSentence(coreRoot{ID: "session:20", Behind: 1}, w); !strings.Contains(s, "is running ALTER TABLE") {
		t.Errorf("running: %s", s)
	}
	var snap coreEnvelope
	if err := json.Unmarshal([]byte(`{"reader":"any.process","ok":true,"facts":{"kind_hint":"snapshot"},
		"graph":{"nodes":[{"id":"session:343","label":"conn 343"},{"id":"session:1","label":"conn 1"},{"id":"session:2","label":"conn 2"},{"id":"session:3","label":"conn 3"},{"id":"session:4","label":"conn 4"},{"id":"session:5","label":"conn 5"}],
		"edges":[{"from":"session:1","to":"session:343","kind":"mdl","since_s":2.3},{"from":"session:2","to":"session:343","kind":"mdl","since_s":1},{"from":"session:3","to":"session:343","kind":"mdl","since_s":1},{"from":"session:4","to":"session:343","kind":"mdl","since_s":1},{"from":"session:5","to":"session:343","kind":"mdl","since_s":1}]}}`), &snap); err != nil {
		t.Fatal(err)
	}
	v := buildCoreVerdict(coreVerdictInput{Envs: []*coreEnvelope{&snap}, Engine: "mysql"})
	all := ""
	for _, c := range v.Paragraph {
		all += c.Text + "\n"
	}
	if strings.Contains(all, "no wait has many threads behind it") {
		t.Errorf("contradiction:\n%s", all)
	}
	if v.Class != "snapshot" || !strings.Contains(all, "the widest has 5 behind it, the longest for 2.3 s") {
		t.Errorf("snapshot sentence:\n%s", all)
	}
}

// MySQL re-test 4: "19 of 18 readers": a hidden reader's result (the core facts) is not counted
// as done when it is not counted in the total.
func TestCoreListReadersDoneOfTotal(t *testing.T) {
	reg, err := coreReaders()
	if err != nil || reg == nil {
		t.Skip("no registry")
	}
	hidden := ""
	for _, rd := range reg.Readers {
		if rd.Hidden {
			hidden = rd.ID
			break
		}
	}
	if hidden == "" {
		t.Skip("no hidden reader")
	}
	dir := t.TempDir()
	old := coreReaderCacheDir
	coreReaderCacheDir = func() string { return dir }
	defer func() { coreReaderCacheDir = old }()
	id := coreID{StackID: 77, NodeID: "lc", Core: "core.count"}
	cs := coreStateFor(id, "")
	for _, rid := range []string{hidden, "any.process"} {
		cs.adopt(rid, json.RawMessage(`{"reader":"`+rid+`","v":1,"ok":true}`), time.Now(), false, true)
	}
	e := coreListEntryOf(reg, gdbTarget{StackID: 77, NodeID: "lc", Product: "ps"}, gdbCore{Name: "core.count"})
	if e.Readers.Done != 1 || e.Readers.Done > e.Readers.Total {
		t.Errorf("readers %+v", e.Readers)
	}
}

// MySQL re-test 4: one instant from two readers in other punctuation is said once.
func TestCoreTimeMergedSourceNotRepeated(t *testing.T) {
	a := &coreEnvelope{Reader: "any.syscalls", Time: []coreTimeBound{{Bound: "lower", TS: "2026-12-22T08:00:15.320Z", Source: "earliest pending CLOCK_REALTIME deadline: LWP 23839, futex wait deadline"}}}
	b := &coreEnvelope{Reader: "mysql.time", Time: []coreTimeBound{{Bound: "lower", TS: "2026-12-22T08:00:15.321Z", Source: "earliest pending CLOCK_REALTIME deadline (LWP 23839, futex wait deadline)"}}}
	ct := combineCoreTime([]*coreEnvelope{a, b})
	for _, s := range ct.Sources {
		if strings.Contains(s.Source, "also:") {
			t.Errorf("repeated: %q", s.Source)
		}
	}
}

// mysql.rowlocks lists every locked record, not only those with a waiter: the embedded script
// writes the two record tables the Locks tab reads by title (coreSessions.js) and the
// record_locks fact with what its cap left out, and an envelope carrying them parses whole.
func TestCoreRowlocksEveryRecord(t *testing.T) {
	reg, err := coreReaders()
	if err != nil {
		t.Fatal(err)
	}
	rd := reg.get("mysql.rowlocks")
	if rd == nil {
		t.Fatal("mysql.rowlocks is not embedded")
	}
	for _, want := range []string{
		`"Record lock queues (records with a waiter)"`, `"Record locks held (every locked record)"`,
		`env.fact("record_locks"`, "REC_LOCK_CAP = 2000", `fld(t, "lock")["trx_locks"]`,
	} {
		if !strings.Contains(rd.body, want) {
			t.Errorf("the served mysql.rowlocks has no %s", want)
		}
	}
	out := `<<DBCANVAS mysql.rowlocks>> {"reader":"mysql.rowlocks","v":1,"ok":true,"sections":[` +
		`{"title":"Record locks held (every locked record)","kind":"table","columns":[{"key":"record","label":"Record"}],` +
		`"rows":[{"record":"t.PRIMARY space 3 page 4 heap 2","trx":"trx 10 (conn 1)","mode":"X,REC_NOT_GAP","status":"GRANTED","note":""}]}],` +
		`"facts":{"record_locks":{"records":2500,"listed":2000,"not_listed":500,"cap":2000}},` +
		`"fields":{"record_locks":{"state":"read","why":"500 more locked records not listed (cap 2000 records)"}}}`
	env, _, err := parseCoreEnvelope(out, "mysql.rowlocks")
	if err != nil {
		t.Fatal(err)
	}
	var rf struct {
		Records   int `json:"records"`
		NotListed int `json:"not_listed"`
	}
	if err := json.Unmarshal(env.Facts["record_locks"], &rf); err != nil || rf.Records != 2500 || rf.NotListed != 500 {
		t.Fatalf("record_locks fact: %+v %v", rf, err)
	}
	if len(env.Sections) != 1 || !strings.Contains(string(env.Sections[0]), "every locked record") || env.Fields["record_locks"] == nil {
		t.Fatalf("envelope: %+v", env)
	}
}
