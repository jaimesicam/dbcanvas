package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseCoreTakeRecord(t *testing.T) {
	r := parseCoreTakeRecord("by=dbcanvas\nkind=abort\npid=23060\nsender=29319\nat=1797936000\nsent_ms=1797936000213\n")
	if !r.isAbort() || r.PID != 23060 || r.Sender != 29319 || !r.Precise || r.At.UnixMilli() != 1797936000213 {
		t.Fatalf("%+v", r)
	}
	r = parseCoreTakeRecord("by=dbcanvas\nkind=abort\npid=1\nsender=2\nat=1797936000\n")
	if r.Precise || r.At.Unix() != 1797936000 {
		t.Fatalf("whole seconds: %+v", r)
	}
	if parseCoreTakeRecord("") != nil || (*coreTakeRecord)(nil).isAbort() {
		t.Fatal("no record")
	}
}

// A PXC abort core whose any.process did not name the sender (re-test 4: taken-by.txt was beside
// the core): the verdict names DBCanvas from the record, and its time is bounded from below by the
// moment the signal was sent, not by the last checkpoint (re-test 5: a 319 s span).
func TestCoreVerdictTakeRecord(t *testing.T) {
	sent := time.Date(2026, 12, 22, 10, 37, 52, 200e6, time.UTC)
	take := &coreTakeRecord{By: "dbcanvas", Kind: "abort", PID: 26520, Sender: 31000, At: sent, Precise: true}
	proc := &coreEnvelope{Reader: "any.process", OK: true, Facts: rawFacts(map[string]string{
		"kind_hint": `"crash"`, "process": `{"pid":26520}`,
		"signal":  `{"no":6,"name":"SIGABRT","code":-6,"sender_pid":26520,"self":true}`,
		"cluster": `{"status":"non-Primary"}`}),
		Time: []coreTimeBound{{Bound: "lower", TS: "2026-12-22T10:32:33.000Z", Source: "the last checkpoint"},
			{Bound: "upper", TS: "2026-12-22T10:37:54.000Z", Source: "systemd-coredump's file name"}}} // a whole second: +1 s of slack
	v := buildCoreVerdict(coreVerdictInput{Envs: []*coreEnvelope{proc}, Engine: "galera", Take: take})
	text := v.Headline
	for _, p := range v.Paragraph {
		text += " " + p.Text
	}
	if !strings.Contains(text, "DBCanvas took an abort core: its take, process 31000, sent SIGABRT") {
		t.Errorf("no sender: %s", text)
	}
	if v.Time.NowLower != "2026-12-22T10:37:52.200Z" || v.Time.NowUpper != "2026-12-22T10:37:55.000Z" {
		t.Errorf("time: %+v", v.Time)
	}
	// Without the record: as before.
	v = buildCoreVerdict(coreVerdictInput{Envs: []*coreEnvelope{proc}, Engine: "galera"})
	if strings.Contains(v.Headline+v.Paragraph[len(v.Paragraph)-1].Text, "DBCanvas") || v.Time.NowLower != "2026-12-22T10:32:33.000Z" {
		t.Errorf("without a record: %+v", v)
	}
	// No upper bound read: the record's moment + the writing slack.
	proc.Time = nil
	v = buildCoreVerdict(coreVerdictInput{Envs: []*coreEnvelope{proc}, Engine: "galera", Take: take})
	if v.Time.NowLower != "2026-12-22T10:37:52.200Z" || v.Time.NowUpper != "2026-12-22T10:38:22.200Z" {
		t.Errorf("slack: %+v", v.Time)
	}
}

func TestReadCoreTakeRecordBeside(t *testing.T) {
	dir := t.TempDir()
	core := "core.mysqld.500.0123456789abcdef0123456789abcdef.26520.1797927541000000"
	if readCoreTakeRecord(dir, core) != nil {
		t.Fatal("no file, no record")
	}
	os.MkdirAll(filepath.Join(dir, core+".beside"), 0o755)
	os.WriteFile(filepath.Join(dir, core+".beside", "taken-by.txt"), []byte("by=dbcanvas\nkind=abort\npid=26520\nsender=31000\nat=1797927541\n"), 0o644)
	if r := readCoreTakeRecord(dir, core); !r.isAbort() || r.Sender != 31000 {
		t.Fatalf("%+v", r)
	}
}

// An abort core DBCanvas took is listed how "abort", not "crash" (re-test 5, R-6).
func TestCoreListAbortFromTakeRecord(t *testing.T) {
	dir := t.TempDir()
	core := "core.mysqld.500.0123456789abcdef0123456789abcdef.26520.1797927541000000"
	tgt := gdbTarget{StackID: 9, NodeID: "lc-take", Product: "ps", CoreDir: dir}
	if e := coreListEntryOf(nil, tgt, gdbCore{Name: core, Modified: "2026-12-22T10:37:53Z"}); e.How != "crash" {
		t.Fatalf("without a record: %s", e.How)
	}
	os.MkdirAll(filepath.Join(dir, core+".beside"), 0o755)
	os.WriteFile(filepath.Join(dir, core+".beside", "taken-by.txt"), []byte("by=dbcanvas\nkind=abort\npid=26520\nsender=31000\nat=1797927541\n"), 0o644)
	if e := coreListEntryOf(nil, tgt, gdbCore{Name: core, Modified: "2026-12-22T10:37:53Z"}); e.How != "abort" {
		t.Fatalf("with the record: %s", e.How)
	}
}

// The records are read from the analysis client's /coredumps (cdt7: the host path held none, so an
// abort core was listed as "crash"): one script lists every <core>.beside/taken-by.txt.
func TestCoreTakeRecordsFromClient(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	d := t.TempDir()
	core := "core.mysqld.27.8204a1d9d9014a2081c1ee8e51713e2d.23124.1797947711000000"
	if err := os.MkdirAll(filepath.Join(d, core+".beside"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, core+".beside", "taken-by.txt"), []byte("by=dbcanvas\nkind=abort\npid=23124\nsender=900\nat=1797947710\nsent_ms=1797947710512\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Join(d, "core.live.beside"), 0o755) // no record: not listed
	cmd := exec.Command("sh", "-c", coreTakeRecordsScript)
	d2 := t.TempDir() // a collected core's host directory, not linked into /coredumps yet: named by its path
	other := "core.mysqld.27.aa.4100.1797947800000000"
	_ = os.MkdirAll(filepath.Join(d2, other+".beside"), 0o755)
	_ = os.WriteFile(filepath.Join(d2, other+".beside", "taken-by.txt"), []byte("by=dbcanvas\nkind=abort\npid=4100\nat=1797947799\n"), 0o644)
	cmd.Env = append(os.Environ(), "M="+d, "D="+d2)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	m := parseCoreTakeRecords(string(out))
	if len(m) != 2 || !m[d2+"/"+other].isAbort() || !m[core].isAbort() || !m[core].Precise || m[core].PID != 23124 {
		t.Fatalf("records %+v from:\n%s", m, out)
	}
	coreTakeRecords.Store("ctr-test", coreTakeRecordsAt{m: m, at: time.Now()})
	t.Cleanup(func() { coreTakeRecords.Delete("ctr-test") })
	if r := coreTakeRecordFor(gdbTarget{ContainerID: "ctr-test"}, core); !r.isAbort() {
		t.Errorf("lookup: %+v", r)
	}
}
