package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func withQRLinkDir(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	old := coreReaderCacheDir
	coreReaderCacheDir = func() string { return dir }
	coreQRLinks.Lock()
	coreQRLinks.loaded, coreQRLinks.list = false, nil
	coreQRLinks.Unlock()
	t.Cleanup(func() {
		coreReaderCacheDir = old
		coreQRLinks.Lock()
		coreQRLinks.loaded, coreQRLinks.list = false, nil
		coreQRLinks.Unlock()
	})
}

func TestCoreQRLinkBothWays(t *testing.T) {
	withQRLinkDir(t)
	run := &qrRun{id: "r7", scenario: "ALTER behind an idle holder"}
	c := &qrCard{spec: qrCardSpec{ID: "alter"}, label: "alter", target: qrTargetConn{key: "3/ps-01"},
		sessions: []*qrSession{{serverID: 12}, {serverID: 0}}}
	other := &qrCard{spec: qrCardSpec{ID: "elsewhere"}, label: "elsewhere", target: qrTargetConn{key: "3/ps-02"}, sessions: []*qrSession{{serverID: 99}}}
	run.cards = []*qrCard{c, other}
	tgt := qrFaultTarget{key: "3/ps-01", label: "ps-01", engine: "mysql", stackID: 3, nodeID: "ps-01"}

	// An abort is recorded when it is sent, then again with the core it left.
	l := run.qrCoreLink(tgt, "abort", 41000)
	if len(l.Cards) != 1 || l.Cards[0].ID != "alter" || len(l.Cards[0].Conns) != 1 || l.Cards[0].Conns[0] != 12 {
		t.Fatalf("cards: %+v", l.Cards)
	}
	recordCoreQRLink(l)
	if coreQRLinkFor("/srv/dbcanvas/lab-ps-01/cores", "core.mysqld.4242") != nil {
		t.Fatal("matched before the core was known")
	}
	l.CorePath, l.CoreDir = "/var/lib/mysql/core.mysqld.4242.zst", "/srv/dbcanvas/lab-ps-01/cores"
	recordCoreQRLink(l)
	if n := len(coreQRLinksOfRun("r7")); n != 1 {
		t.Fatalf("the second record replaces the first: %d", n)
	}
	got := coreQRLinkFor("/srv/dbcanvas/lab-ps-01/cores/", "core.mysqld.4242")
	if got == nil || got.RunID != "r7" || got.Core != "core.mysqld.4242" {
		t.Fatalf("core → run: %+v", got)
	}
	want := "Taken by Query Runner run r7 (ALTER behind an idle holder) at 41 s into the run: a fatal core (SIGABRT) of ps-01"
	if got.Text != want {
		t.Fatalf("text: %q", got.Text)
	}
	if coreQRLinkFor("/srv/dbcanvas/lab-ps-02/cores", "core.mysqld.4242") != nil {
		t.Fatal("another server's core of the same name matched")
	}

	// Kept on disk: a restart finds it.
	b, err := os.ReadFile(coreQRLinkFile())
	if err != nil || !strings.Contains(string(b), `"runId": "r7"`) {
		t.Fatalf("not saved: %v %s", err, b)
	}
	coreQRLinks.Lock()
	coreQRLinks.loaded, coreQRLinks.list = false, nil
	coreQRLinks.Unlock()
	if coreQRLinkFor("/srv/dbcanvas/lab-ps-01/cores", "core.mysqld.4242") == nil {
		t.Fatal("not read back")
	}

	// The verdict and the list carry it as takenBy.
	v := coreVerdict{TakenBy: got}
	js, _ := json.Marshal(v)
	if !strings.Contains(string(js), `"takenBy":{"runId":"r7"`) {
		t.Fatal(string(js))
	}
}

func TestCoreQRAnnotate(t *testing.T) {
	withQRLinkDir(t)
	gt := 5000.0
	run := &qrRun{id: "r8", expect: []qrExpect{{Card: "alter", WaitedMs: &qrBound{Gt: &gt}}, {Status: "done"}}}
	run.cards = []*qrCard{
		{spec: qrCardSpec{ID: "alter"}, label: "alter", target: qrTargetConn{key: "3/ps-01"}, sessions: []*qrSession{{serverID: 12}}},
		{spec: qrCardSpec{ID: "holder"}, label: "holder", target: qrTargetConn{key: "3/ps-01"}, sessions: []*qrSession{{serverID: 9}, {serverID: 77}}},
	}
	l := run.qrCoreLink(qrFaultTarget{key: "3/ps-01", label: "ps-01", stackID: 3, nodeID: "ps-01"}, "gcore", 30000)
	if len(l.Expect) != 2 || l.Expect[0].Line != "alter waited ms > 5000" || l.Expect[1].Line != "run ends done" {
		t.Fatalf("expectations recorded: %+v", l.Expect)
	}
	// The run has finished and checked its expectations.
	run.checks = []qrExpectResult{{Line: "alter waited ms > 5000", Card: "alter", Seen: 53000, Pass: true}, {Line: "run ends done", Text: "stopped", Pass: false}}
	qrRegister(run)
	w := mergeCoreWaits(loadCompareFixture(t, "hang-b"))
	a := coreQRAnnotate(&l, w)
	if len(a.Cards[0].Seen) != 1 || a.Cards[0].Seen[0] != "conn 12 waits on MDL_EXCLUSIVE on shop.orders (on conn 9) for 53 s" {
		t.Fatalf("alter: %+v", a.Cards[0].Seen)
	}
	if !strings.HasPrefix(a.Cards[1].Seen[0], "conn 9 is a root: 5 wait behind it") || !strings.Contains(a.Cards[1].Seen[1], "conn 77: not in this core") {
		t.Fatalf("holder: %+v", a.Cards[1].Seen)
	}
	e := a.Expect[0]
	if e.Pass == nil || !*e.Pass || e.Seen != "53000" || len(e.Core) != 1 || !strings.Contains(e.Core[0], "conn 12 waits") {
		t.Fatalf("expectation: %+v", e)
	}
	if a.Expect[1].Pass == nil || *a.Expect[1].Pass || a.Expect[1].Seen != "stopped" || len(a.Expect[1].Core) != 3 {
		t.Fatalf("run expectation: %+v", a.Expect[1])
	}
	if l.Cards[0].Seen != nil {
		t.Fatal("annotating changed the record")
	}
}

// MySQL re-test 4 (Q-1): a run's core read on the stack's hidden analysis client (which mounts
// all of GDB_MOUNT_ROOT) carries takenBy, and the run's takes give its core id.
func TestCoreQRLinkOnHiddenClient(t *testing.T) {
	withQRLinkDir(t)
	app, _, st := newHelperTest(t)
	c := helperCore(st.ID, "core.mysqld.343.1797926764", "8.4.13-13.1", "amd64")
	coreRecordCollected(&c)
	recordCoreQRLink(coreQRLink{RunID: "r9", Kind: "gcore", Server: "ps1", StackID: st.ID, NodeID: "ps1",
		CoreDir: c.CoreDir, Core: c.Core, Text: "Taken by Query Runner run r9"})
	nid := coreHelperNodeID(coreHelperKeyOf(c))
	h := coreHelper{StackID: st.ID, NodeID: nid, Key: coreHelperKeyOf(c), State: "ready", ContainerID: "cid"}
	tgt := coreHelperTarget(st, h)
	if tgt.CoreDir == c.CoreDir {
		t.Fatal("the test needs the hidden client's mount root to differ from the core's directory")
	}
	if got := coreQRLinkFor(coreDirOf(tgt, c.Core), c.Core); got == nil || got.RunID != "r9" {
		t.Errorf("takenBy on the hidden client: %+v", got)
	}
	if e := coreListEntryOf(nil, tgt, gdbCore{Name: c.Core}); e.TakenBy == nil || e.TakenBy.RunID != "r9" {
		t.Errorf("list entry takenBy: %+v", e.TakenBy)
	}
	if id := app.coreIDForDir(c.CoreDir, c.Core); id != c.ID || id == "" {
		t.Errorf("core id for the run's take: %q, want %q", id, c.ID)
	}
}
