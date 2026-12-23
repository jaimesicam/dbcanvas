package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A pass as the PXC operator 1.20.0 makes one: its functions, its own log line (LAB.md), a
// ConfigMap change that reaches the StatefulSet.
func opdKeepPassOf(id string, start int64) *opdPass {
	return &opdPass{ID: id, How: "traced", Controller: "pxc-controller", Object: "default/odpxc", Kind: "PerconaXtraDBCluster", Start: start, DurMs: 412.5,
		Why: opdWhy{Text: "ConfigMap odpxc-pxc changed", How: "traced", Kind: "change"}, Did: "Updated StatefulSet odpxc-pxc", Tone: "ok", Class: "changes", Writes: 1,
		ReconcileID: "26f6a1", PausedUS: 3100, Story: "The operator restarted odpxc-pxc-2 because the ConfigMap odpxc-pxc changed.",
		Steps: []opdStepRun{
			{Step: "reconcile", Name: "Reconcile", Func: "pxc.(*ReconcilePerconaXtraDBCluster).Reconcile", DurUS: 412500, File: "pkg/controller/pxc/controller.go", Line: 236},
			{Step: "users", Name: "Users", Func: "pxc.(*ReconcilePerconaXtraDBCluster).reconcileUsers", Depth: 1, StartUS: 40000, DurUS: 60000,
				Values: []opdNamed{{Name: "secretHash", Value: "9f1c"}, {Name: "rootPassword", Value: "hunter2hunter2"}}},
			{Step: "deploy", Name: "Deploy", Func: "pxc.(*ReconcilePerconaXtraDBCluster).deploy", Depth: 1, StartUS: 110000, DurUS: 250000}},
		Calls: []opdCall{
			{ID: "c1", Group: "db", Verb: "Query", Host: "odpxc-pxc-0", Text: "ALTER USER 'monitor'@'%' IDENTIFIED BY 'sup3rs3cret'", Step: "users", StartUS: 50000, DurUS: 1200},
			{ID: "c2", Group: "api", Verb: "Update", Kind: "StatefulSet", NS: "default", Name: "odpxc-pxc", Step: "deploy", StartUS: 200000, DurUS: 21000,
				Func: "pxc.(*ReconcilePerconaXtraDBCluster).deploy", File: "pkg/controller/pxc/controller.go", Line: 812,
				Diff: []opdDiffLine{{Op: "@", Text: "spec.template"}, {Op: " ", Text: "    annotations:"}, {Op: "-", Text: "      percona.com/configuration-hash: aa11"}, {Op: "+", Text: "      percona.com/configuration-hash: bb22"}}},
			{ID: "c3", Group: "api", Verb: "Update", Kind: "Secret", NS: "default", Name: "internal-odpxc", Step: "users", StartUS: 60000, DurUS: 900,
				Diff: []opdDiffLine{{Op: "-", Text: "  root: b2xkcm9vdA=="}, {Op: "+", Text: "  root: bmV3cm9vdA=="}, {Op: " ", Text: "  name: internal-odpxc"}},
				Sent: "apiVersion: v1\nkind: Secret\ndata:\n  root: bmV3cm9vdA==\n"}},
		Log: []opdLogLine{{At: start + 100, Level: "info", Msg: "Password expiration policy updated",
			Raw: "2026-12-23T04:51:18.138Z\tINFO\tPassword expiration policy updated\t{\"controller\": \"pxc-controller\", \"user\": \"operator\", \"password\": \"leakedpw\"}"}},
		Chain:    []opdChain{{Label: "ConfigMap odpxc-pxc edited", How: "read"}, {Label: "configuration-hash", Value: "aa11 | bb22", How: "traced", Call: "c2", File: "pkg/controller/pxc/controller.go", Line: 812}},
		Returned: "Result{RequeueAfter: 5s}, nil"}
}

var opdKeepSecrets = []string{"hunter2", "sup3rs3cret", "bmV3cm9vdA", "b2xkcm9vdA", "leakedpw"}

func opdKeepApp(t *testing.T) (*App, string) {
	t.Helper()
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "dbcanvas.db"))
	a := newTestApp(t)
	a.docker = NewDocker(filepath.Join(t.TempDir(), "no-docker.sock")) // what watches the cluster finds none
	st, err := a.store.CreateStack("od-pxc", ttlLongest, nil, []byte(`{"frames":[{"id":"fk","type":"k3d","label":"odpxc-1"}],"nodes":[{"id":"n1","type":"k3d","label":"k3d-1","frameId":"fk"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	conf := `{"role":"server","operator":"pxc","operatorVer":"1.20.0","namespace":"default","cluster":"odpxc","debugStatus":"listening","debugNodePort":30400,"debugBuildDir":"/go/src/github.com/percona/percona-xtradb-cluster-operator","operatorSrc":"/root/percona-xtradb-cluster-operator-1.20.0"}`
	if err := a.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: "n1", ContainerID: "c1", State: DeployRunning, Config: []byte(conf)}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.CreateUser("ana"); err != nil {
		t.Fatal(err)
	}
	return a, fmt.Sprintf("live:%d/fk", st.ID)
}

// opdKeepAgain forgets what is in memory, as a restart does.
func opdKeepAgain() {
	opdKeepOpenMu.Lock()
	defer opdKeepOpenMu.Unlock()
	clear(opdKeepOpen)
}

func opdKeepNoSecret(t *testing.T, what, text string) {
	t.Helper()
	for _, s := range opdKeepSecrets {
		if strings.Contains(text, s) {
			t.Errorf("%s holds %q", what, s)
		}
	}
}

func TestOpdKeepSurvives(t *testing.T) {
	a, src := opdKeepApp(t)
	now := time.Now().UnixMilli()
	for i := 0; i < 30; i++ {
		if err := a.opdKeepPass(src, opdKeepPassOf(fmt.Sprintf("p%02d", i), now+int64(i)), i == 3); err != nil {
			t.Fatal(err)
		}
	}
	running := opdKeepPassOf("running", now+90)
	running.DurMs = -1
	a.opdKeepPass(src, running, false)
	if a.opdKeptPass(src, "running") != nil {
		t.Error("a pass that has not ended is on disk")
	}
	check := func(when string) {
		t.Helper()
		l := a.opdKeptPasses(src)
		if len(l) != 30 || l[0].ID != "p29" || l[0].Steps != nil || !l[26].Kept || l[25].Kept {
			t.Fatalf("%s: %d passes, first %+v", when, len(l), l[0])
		}
		p := a.opdKeptPass(src, "p07")
		if p == nil || len(p.Steps) != 3 || len(p.Calls) != 3 || p.Log[0].Msg != "Password expiration policy updated" {
			t.Fatalf("%s: %+v", when, p)
		}
		b, _ := json.Marshal(p)
		opdKeepNoSecret(t, when, string(b))
		if !strings.Contains(string(b), "configuration-hash: bb22") || !strings.Contains(string(b), "name: internal-odpxc") {
			t.Errorf("%s: too much is masked: %s", when, b)
		}
	}
	check("at once")
	opdKeepAgain()
	check("after a restart")

	// An index that is gone, and a pass that was cut short.
	files, _ := filepath.Glob(filepath.Join(opdKeepDir(src), "passes-*.gz"))
	if len(files) != 1 {
		t.Fatal(files)
	}
	os.Remove(files[0] + ".idx")
	opdAppendFile(files[0], []byte{0x1f, 0x8b, 8, 0, 0, 0})
	opdKeepAgain()
	check("without its index")
	a.opdKeepPass(src, opdKeepPassOf("p07", now+7), false) // written again
	opdKeepAgain()
	os.WriteFile(files[0]+".idx", nil, 0o600)
	check("with a pass written twice")
	opdKeepAgain()
	check("from the index made for it")
}

func TestOpdKeepBounded(t *testing.T) {
	a, src := opdKeepApp(t)
	size, seg := opdKeepBytes, opdKeepSegment
	defer func() { opdKeepBytes, opdKeepSegment = size, seg }()
	opdKeepBytes, opdKeepSegment = 24<<10, 4<<10
	now := time.Now().UnixMilli()
	a.opdKeepPass(src, opdKeepPassOf("first", now-1), true)
	for i := 0; i < 80; i++ {
		if err := a.opdKeepPass(src, opdKeepPassOf(fmt.Sprintf("p%02d", i), now+int64(i)), false); err != nil {
			t.Fatal(err)
		}
	}
	s, _ := opdKeepOf(src)
	total := int64(0)
	for _, g := range s.segs {
		total += g.size
	}
	if total > opdKeepBytes || len(s.at) >= 80 || len(s.at) < 5 {
		t.Errorf("%d bytes, %d passes in %d files", total, len(s.at), len(s.segs))
	}
	if a.opdKeptPass(src, "p00") != nil || a.opdKeptPass(src, "p79") == nil || a.opdKeptPass(src, "first") == nil {
		t.Error("the oldest go, the newest and the kept stay")
	}
	// Age: a file whose newest pass is too old goes when the next pass comes.
	s.segs[0].last = now - opdKeepFor.Milliseconds() - 1
	n, name := len(s.segs), s.segs[0].name
	a.opdKeepPass(src, opdKeepPassOf("late", now+100), false)
	if _, err := os.Stat(filepath.Join(s.dir, name)); err == nil || len(s.segs) > n {
		t.Error("the old file is still there")
	}
}

func opdKeepStopOf(n int, at, until int64) *opdStop {
	return &opdStop{N: n, At: at, Until: until, Reason: "marker", Goroutine: 412, By: "ana",
		Frames: []opdFrame{{I: 0, Name: "pxc.(*ReconcilePerconaXtraDBCluster).deploy", File: "pkg/controller/pxc/controller.go", Line: 812, HasSource: true, Own: true}},
		Pass:   &opdPassCard{Controller: "pxc-controller", Object: "default/odpxc", Why: opdWhy{Text: "forced", How: "inferred"}, Generation: 4, Observed: 3},
		Values: []opdValue{{Name: "secret", Type: "*v1.Secret", Text: "Secret internal-odpxc", Ref: 7, Kids: []opdValue{{Name: "root", Text: "hunter2hunter2", Secret: true, Raw: "hunter2hunter2"}}},
			{Name: "password", Type: "string", Text: "hunter2hunter2"}, {Name: "size", Type: "int32", Text: "3", Changed: true, Was: "2"}}}
}

func TestOpdKeepStops(t *testing.T) {
	a, src := opdKeepApp(t)
	at := time.Now().Add(-10 * time.Minute).UnixMilli()
	s := opdKeepStopOf(1, at, 0)
	a.opdKeepStop(src, s, false)
	s.Until = at + 192_000
	a.opdKeepStop(src, s, false)
	a.opdLongStop(&opdSession{tgt: k3dDebugTarget{StackID: 1, Label: "odpxc-1"}}, s, 192*time.Second)
	a.opdKeepStop(src, opdKeepStopOf(2, at+200_000, at+204_000), true)
	a.opdKeepSnapshot(src, &opdSnapshot{ID: "s1", At: at, Total: 175, Verdict: "The worker waits."}, true)

	st, _ := a.store.ListStacks()
	evs, _ := a.store.LiveEvents(st[0].ID, 0, 10)
	if len(evs) != 1 || evs[0].Title != "The operator of odpxc-1 was stopped by the debugger for 3 min 12 s" || evs[0].Actor != "ana" || !strings.Contains(evs[0].Detail, "controller.go:812") {
		t.Errorf("activity: %+v", evs)
	}
	k, _ := opdKeepOf(src)
	if got := k.stop("1"); got == nil || got.Until == 0 || got.Values[0].Kids[0].Text != k8sMasked || got.Values[1].Text != k8sMasked || got.Values[2].Was != "2" {
		t.Errorf("stop 1: %+v", got)
	}
	opdKeepAgain()
	k, _ = opdKeepOf(src)
	if k.stop("1") != nil || k.stop("2") == nil || k.stop(fmt.Sprintf("stop:2@%d", at+200_000)) == nil || k.snapshot("s1") == nil {
		t.Error("after a restart only the kept ones are there")
	}
	// The page lets one go by keeping it no more.
	two := *k.stop("2")
	two.Kept = false
	if a.opdKeepStop(src, &two, false); a.opdIsKept(src, opdStopID(&two)) {
		t.Error("a stop that was let go is still kept")
	}
	if a.opdKeptSnapshot(src, "s1") == nil || a.opdKeptSnapshot(src, "s2") != nil {
		t.Error("the kept snapshot")
	}
	// Another session numbers from 1 again.
	a.opdKeepStop(src, opdKeepStopOf(5, at+300_000, 0), false)
	a.opdKeepStop(src, opdKeepStopOf(1, at+400_000, 0), false)
	if len(k.stops) != 1 {
		t.Errorf("%d stops of the session before", len(k.stops)-1)
	}
}

func opdKeepAsk(t *testing.T, a *App, h http.HandlerFunc, method, target, body string) (int, string) {
	t.Helper()
	u, err := a.store.Owner()
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r = r.WithContext(context.WithValue(r.Context(), principalKey{}, principal{User: u}))
	w := httptest.NewRecorder()
	h(w, r)
	return w.Code, w.Body.String()
}

func TestOpdKeepEndpoints(t *testing.T) {
	a, src := opdKeepApp(t)
	now := time.Now().Add(-time.Minute).UnixMilli()
	a.opdKeepPass(src, opdKeepPassOf("p1", now), false)
	a.opdKeepPass(src, opdKeepPassOf("p2", now+5000), false)
	a.opdKeepStop(src, opdKeepStopOf(1, now+6000, now+9000), false)
	a.opdKeepSnapshot(src, &opdSnapshot{ID: "s1", At: now, Total: 175, PausedUS: 48000, Verdict: "The cluster worker has waited 41 s for MySQL.", Tone: "warn",
		Groups: []opdGoGroup{{Purpose: "worker", Label: "Workers", Total: 1, Rows: []opdGo{{ID: 412, Name: "pxc worker", Object: "default/odpxc", Count: 1, SinceMs: 41000,
			Wait: opdWait{Kind: "io", Text: "MySQL on odpxc-pxc-0"}, Frames: []opdFrame{{Name: "net.(*conn).Read", File: "std:net/net.go", Line: 194}}}}}}}, false)
	q := "?src=" + src

	code, out := opdKeepAsk(t, a, a.handleOpdPassReport, "GET", "/x"+q+"&id=p1", "")
	if code != 200 {
		t.Fatalf("report: %d %s", code, out)
	}
	opdKeepNoSecret(t, "the report", out)
	for _, want := range []string{"# One pass of pxc-controller over default/odpxc", "od-pxc · odpxc-1", "PXC", "1.20.0", "## What happened", "## The chain", "configuration-hash: aa11 | bb22 (traced)",
		"## Where the time went", "| 110 ms | 250 ms | 61 % |", "## What the operator sent", "+      percona.com/configuration-hash: bb22", "ALTER USER", "## Values read", "RequeueAfter: 5s",
		"## Operator log during this pass", "By hand", "trace m1 pxc.(*ReconcilePerconaXtraDBCluster).Reconcile", "#diagnose/k8s-debugger?src=live:1/fk&pass=p1"} {
		if !strings.Contains(out, want) {
			t.Errorf("the report has no %q", want)
		}
	}
	if t.Failed() {
		t.Log(out)
	}
	code, out = opdKeepAsk(t, a, a.handleOpdStopReport, "GET", "/x"+q+"&n=1", "")
	opdKeepNoSecret(t, "the stop's report", out)
	for _, want := range []string{"# Stop 1 of the operator", "3 s", "Generation:** 4, the operator has seen 3", "(changed, was 2)", "break m1 /go/src/github.com/percona/percona-xtradb-cluster-operator/pkg/controller/pxc/controller.go:812"} {
		if code != 200 || !strings.Contains(out, want) {
			t.Errorf("stop: %d, no %q in\n%s", code, want, out)
		}
	}
	code, out = opdKeepAsk(t, a, a.handleOpdSessionReport, "GET", "/x"+q, "")
	for _, want := range []string{"2 passes, 1 stop, 1 snapshot", "## Passes", "## Snapshot at", "pxc worker, default/odpxc", "41 s", "## Stop 1 in", "## Pass at"} {
		if code != 200 || !strings.Contains(out, want) {
			t.Errorf("session: %d, no %q in\n%s", code, want, out)
		}
	}

	// Keep, list, let go, delete.
	if code, out = opdKeepAsk(t, a, a.handleOpdPassKeep, "POST", "/x", `{"src":"`+src+`","id":"p1","on":true}`); code != 200 {
		t.Fatal(code, out)
	}
	opdKeepAsk(t, a, a.handleOpdPassKeep, "POST", "/x", `{"src":"`+src+`","stop":1}`)
	var l opdKeptList
	list := func() {
		t.Helper()
		if code, out = opdKeepAsk(t, a, a.handleOpdKept, "GET", "/x"+q, ""); code != 200 || json.Unmarshal([]byte(out), &l) != nil {
			t.Fatal(code, out)
		}
	}
	list()
	if len(l.Kept) != 2 || l.Kept[0].Type != "stop" || l.Kept[1].By != "ana" || l.Kept[1].Pass.Steps != nil || l.Recent.Passes != 2 || l.Limits.Days != 14 {
		t.Errorf("kept: %s", out)
	}
	if code, _ = opdKeepAsk(t, a, a.handleOpdPassKeep, "POST", "/x", `{"src":"`+src+`","id":"p1","on":false}`); code != 200 || a.opdIsKept(src, "p1") || a.opdKeptPass(src, "p1") == nil {
		t.Error("a pass that is let go is still among the recent ones")
	}
	if code, _ = opdKeepAsk(t, a, a.handleOpdKept, "DELETE", "/x"+q+"&id="+l.Kept[0].ID, ""); code != 200 {
		t.Error("delete", code)
	}
	l = opdKeptList{}
	if list(); len(l.Kept) != 0 {
		t.Errorf("still kept: %s", out)
	}
	for _, x := range []struct {
		h                    http.HandlerFunc
		method, target, body string
		code                 int
	}{
		{a.handleOpdPassReport, "GET", "/x" + q + "&id=nope", "", 404}, {a.handleOpdStopReport, "GET", "/x" + q + "&n=9", "", 404},
		{a.handleOpdPassReport, "GET", "/x?id=p1", "", 400}, {a.handleOpdPassReport, "GET", "/x?src=live:99/a&id=p1", "", 404},
		{a.handleOpdPassKeep, "POST", "/x", `{"src":"` + src + `"}`, 400}, {a.handleOpdKept, "DELETE", "/x" + q + "&id=p1", "", 404},
		{a.handleOpdPassCase, "POST", "/x", `{"src":"` + src + `"}`, 400}, {a.handleOpdPassCase, "POST", "/x", `{"src":"` + src + `","ids":["p1"],"caseId":77}`, 404},
	} {
		if code, out := opdKeepAsk(t, a, x.h, x.method, x.target, x.body); code != x.code {
			t.Errorf("%s %s %s: %d %s", x.method, x.target, x.body, code, out)
		}
	}
	w := httptest.NewRecorder()
	if a.handleOpdKept(w, httptest.NewRequest("GET", "/x"+q, nil)); w.Code != 401 {
		t.Error("nobody signed in:", w.Code)
	}
}

// A session that runs gives its own stops, log and markers.
func TestOpdKeepLiveSession(t *testing.T) {
	a, src := opdKeepApp(t)
	now := time.Now().Add(-time.Minute).UnixMilli()
	a.debugSessions.Store(src, &opdSession{src: src, stops: []*opdStop{opdKeepStopOf(1, now, now+3000)}, snaps: []*opdSnapshot{{ID: "s9", At: now, Verdict: "Nothing is stuck."}},
		log: []opdLine{{At: now, Kind: "info", Text: "revealed password=hunter2hunter2", By: "ana"}}})
	code, out := opdKeepAsk(t, a, a.handleOpdSessionReport, "GET", "/x?src="+src, "")
	opdKeepNoSecret(t, "the session's report", out)
	for _, want := range []string{"## Stop 1 in", "Nothing is stuck.", "## Session log", "ana: revealed password=" + k8sMasked} {
		if code != 200 || !strings.Contains(out, want) {
			t.Errorf("%d, no %q in\n%s", code, want, out)
		}
	}
	if code, _ = opdKeepAsk(t, a, a.handleOpdPassKeep, "POST", "/x", `{"src":"`+src+`","id":"stop:1"}`); code != 200 {
		t.Error("keep a stop of the session:", code)
	}
	if code, _ = opdKeepAsk(t, a, a.handleOpdPassKeep, "POST", "/x", `{"src":"`+src+`","snapshot":"s9"}`); code != 200 || !a.opdIsKept(src, "snapshot:s9") {
		t.Error("keep a snapshot of the session:", code)
	}
}

func TestOpdKeepCase(t *testing.T) {
	a, src := opdKeepApp(t)
	now := time.Now().Add(-time.Minute).UnixMilli()
	a.opdKeepPass(src, opdKeepPassOf("p1", now), false)
	a.opdKeepStop(src, opdKeepStopOf(1, now+6000, now+9000), false)
	a.opdKeepSnapshot(src, &opdSnapshot{ID: "s1", At: now + 20000, Total: 175, Verdict: "The cluster worker has waited 41 s for MySQL.", Tone: "warn"}, false)
	code, out := opdKeepAsk(t, a, a.handleOpdPassCase, "POST", "/x", `{"src":"`+src+`","ids":["p1","gone"],"stop":1,"snapshot":"s1","title":"Why it restarted","note":"seen by the customer"}`)
	var sent opdCaseSent
	if json.Unmarshal([]byte(out), &sent); code != 201 || len(sent.Added) != 3 || len(sent.Skipped) != 1 || sent.Title != "Why it restarted" {
		t.Fatal(code, out)
	}
	u, _ := a.store.Owner()
	c, err := a.store.CaseGet(u.ID, sent.CaseID)
	if err != nil || len(c.Items) != 3 {
		t.Fatal(err, c)
	}
	it := c.Items[0]
	if it.Medium != medOperator || it.Link == nil || it.Link.Kind != "operator" || it.Link.Href != "#diagnose/k8s-debugger?src="+src+"&pass=p1" ||
		it.Window.From != now/1000 || !it.Clock.Fixed {
		t.Errorf("item: %+v link %+v", it, it.Link)
	}
	opdKeepNoSecret(t, "the evidence", string(caseItemBytes(c.ID, it)))
	titles := ""
	for _, r := range caseRead(&c).Readings {
		titles += r.Title + "\n"
	}
	for _, want := range []string{"Operator, default/odpxc: Updated StatefulSet odpxc-pxc", "Operator: Update StatefulSet default/odpxc-pxc", "The operator was stopped by a debugger", "What the operator was waiting for", "seen by the customer"} {
		if !strings.Contains(titles, want) {
			t.Errorf("the investigation does not read %q:\n%s", want, titles)
		}
	}
	if !a.opdIsKept(src, "p1") || !a.opdIsKept(src, "snapshot:s1") {
		t.Error("what was sent must be kept, or its link ends")
	}

	// The stack goes: what aged goes with it, what was kept stays and still answers.
	a.opdKeepPass(src, opdKeepPassOf("p2", now), false)
	id := c.ID
	st, _ := a.store.ListStacks()
	a.opdForgetStack(st[0].ID)
	a.store.DeleteStack(st[0].ID)
	opdKeepAgain()
	if a.opdKeptPass(src, "p2") != nil {
		t.Error("a pass nobody kept outlived its stack")
	}
	code, out = opdKeepAsk(t, a, a.handleOpdPassReport, "GET", "/x?src="+src+"&id=p1", "")
	if code != 200 || !strings.Contains(out, "od-pxc · odpxc-1") {
		t.Errorf("the kept pass after its stack: %d %s", code, out)
	}
	code, _ = opdKeepAsk(t, a, a.handleOpdPassCase, "POST", "/x", fmt.Sprintf(`{"src":%q,"ids":["p1"],"caseId":%d}`, src, id))
	if code != 201 {
		t.Error("sent once more:", code)
	}
}

func TestOpdKeepByHand(t *testing.T) {
	tgt := k3dDebugTarget{Operator: "pxc", OperatorVer: "1.20.0", Namespace: "default", CR: "odpxc", Deployment: "percona-xtradb-cluster-operator", NodePort: 30400,
		SrcDir: "/root/percona-xtradb-cluster-operator-1.20.0", BuildDir: "/go/src/github.com/percona/percona-xtradb-cluster-operator", Status: "listening"}
	got := opdByHandFor(tgt, []opdMarker{
		{Kind: "stop", Func: "pxc.(*ReconcilePerconaXtraDBCluster).Reconcile", Object: "default/odpxc", Cond: `o.Spec.Pause`, Hit: "%5"},
		{Kind: "trace", Func: "pxc.(*ReconcilePerconaXtraDBCluster).deploy", Exprs: []string{"cr.Name", "cr.Spec.PXC.Size"}, Object: "default/odpxc"},
		{Kind: "once", File: "pkg/controller/pxc/upgrade.go", Line: 130},
		{Kind: "stop", File: "mod:sigs.k8s.io/controller-runtime@v0.23.1/pkg/client/client.go", Line: 300},
		{Kind: "stop", Watch: "cr.Status.Status"}, {Kind: "stop", Func: "off", Off: true}})
	if len(got) != 3 || got[1].Lang != "dlv" {
		t.Fatalf("%+v", got)
	}
	want := `# percona-xtradb-cluster-operator 1.20.0
# With the release's source beside you, dlv lists it:
#   config substitute-path /go/src/github.com/percona/percona-xtradb-cluster-operator ./percona-xtradb-cluster-operator-1.20.0

# stop at pxc.(*ReconcilePerconaXtraDBCluster).Reconcile, only for default/odpxc, when o.Spec.Pause, hit %5
break m1 pxc.(*ReconcilePerconaXtraDBCluster).Reconcile
condition m1 request.NamespacedName.Name == "odpxc" && request.NamespacedName.Namespace == "default" && (o.Spec.Pause)
condition -hitcount m1 % 5

# read cr.Name, cr.Spec.PXC.Size at pxc.(*ReconcilePerconaXtraDBCluster).deploy, only for default/odpxc
trace m2 pxc.(*ReconcilePerconaXtraDBCluster).deploy
# Only for default/odpxc: the session tells by the pass. Here, add this function's own object to the condition, such as cr.Name == "odpxc".
on m2 print cr.Name
on m2 print cr.Spec.PXC.Size

# stop once at pkg/controller/pxc/upgrade.go:130
break m3 /go/src/github.com/percona/percona-xtradb-cluster-operator/pkg/controller/pxc/upgrade.go:130
condition -hitcount m3 == 1

# stop at mod:sigs.k8s.io/controller-runtime@v0.23.1/pkg/client/client.go:300
break m4 /go/pkg/mod/sigs.k8s.io/controller-runtime@v0.23.1/pkg/client/client.go:300

# stop when cr.Status.Status is written
# Only where cr.Status.Status is in scope, so not from this file. Stopped there:
#   watch -w cr.Status.Status

continue`
	if got[1].Text != want {
		t.Errorf("script:\n%s", got[1].Text)
	}
	for _, w := range []string{"kubectl -n default port-forward deployment/percona-xtradb-cluster-operator 40000:40000 &", "dlv connect 127.0.0.1:40000 --init markers.dlv", ":30400", "exit -c"} {
		if !strings.Contains(got[0].Text, w) {
			t.Errorf("connect has no %q:\n%s", w, got[0].Text)
		}
	}
	if !strings.Contains(got[2].Text, `kubectl -n default annotate pxc odpxc dbcanvas-debug="$(date +%s)" --overwrite`) {
		t.Error(got[2].Text)
	}
	if w := opdByHandFor(k3dDebugTarget{Operator: "cnpg", Namespace: "cnpg-system"}, nil); len(w) != 0 {
		t.Errorf("an operator with no debugger and no known deployment: %+v", w)
	}
	for in, out := range map[string]string{"3": "== 3", "==3": "== 3", "> 10": "> 10"} {
		if g := opdHandHit(in); g != out {
			t.Errorf("%q: %q", in, g)
		}
	}
	for ms, out := range map[time.Duration]string{400 * time.Microsecond: "0.4 ms", 3100 * time.Microsecond: "3.1 ms", 4200 * time.Millisecond: "4.2 s", 192 * time.Second: "3 min 12 s", time.Hour: "1 h", 2 * time.Minute: "2 min"} {
		if g := opdDur(ms); g != out {
			t.Errorf("%v: %q", ms, g)
		}
	}
}
