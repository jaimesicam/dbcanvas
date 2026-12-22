package main

import (
	"os"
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
