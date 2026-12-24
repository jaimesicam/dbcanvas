package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// opsFakeCaptures makes every capture asked for end at once with a kept file, or with fail.
func opsFakeCaptures(t *testing.T, a *App) (fail *error, asked *int) {
	t.Helper()
	fail, asked = new(error), new(int)
	was, every := opsTakeCapture, opsTagEvery
	t.Cleanup(func() { opsTakeCapture, opsTagEvery = was, every })
	opsTagEvery = 5 * time.Millisecond
	dir := t.TempDir()
	opsTakeCapture = func(a *App, stack int64, frame string) (bool, error) {
		*asked++
		key := k8sCollectKey(stack, frame)
		if *fail != nil {
			a.captures.Store(key, &captureState{Status: captureError, Message: (*fail).Error()})
			return true, nil
		}
		p := filepath.Join(dir, fmt.Sprintf("%d.tar.gz", *asked))
		os.WriteFile(p, []byte("x"), 0o600)
		if _, err := a.store.InsertK8sDump(k8sDump{StackID: stack, FrameID: frame, Cluster: "lab", CapturedAt: nowRFC3339(), SizeBytes: 1, Path: p}); err != nil {
			t.Error(err)
		}
		a.captures.Store(key, &captureState{Status: captureDone})
		return true, nil
	}
	return fail, asked
}

func opsEventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	for range 400 {
		if f() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Errorf("never: %s", what)
}

func TestOpsWhen(t *testing.T) {
	a := k8sAlarmApp(t)
	const src = "live:1/f"
	s := k8sTell(t, "pxc-drained")
	add := func(spec k8sAlarmSpec) *k8sAlarm {
		t.Helper()
		spec.Then, spec.Repeat = "capture", true
		if why := spec.check(); why != "" {
			t.Fatal(why)
		}
		al := &k8sAlarm{UserID: 1, Src: src, k8sAlarmSpec: spec}
		al.whenLook(s.m)
		if err := a.store.K8sAlarmAdd(al); err != nil {
			t.Fatal(err)
		}
		a.k8sAlarmBook().forget()
		return al
	}
	fire := func() string {
		var out []string
		for _, al := range a.k8sAlarmsFired(src, s.m, nil) {
			out = append(out, al.FiredText)
		}
		return strings.Join(out, " / ")
	}
	state := func(w string) { s.set("PerconaXtraDBCluster", "default", "kpxc", "status/state", w) }

	// A cluster that leaves ready: once, and again only when it was ready between and the pause is over.
	state("ready")
	al := add(k8sAlarmSpec{Kind: "unready", Cool: 30})
	k8sWant(t, "words", al.Text, "A database cluster leaves ready")
	k8sWant(t, "ready", fire(), "")
	k8sAlarmBooks.Delete(a.store) // DBCanvas restarts here
	state("error")
	k8sWant(t, "left", fire(), "kpxc left ready: it says error.")
	k8sWant(t, "still not ready", fire(), "")
	s.wait(time.Hour)
	k8sWant(t, "an hour later", fire(), "")
	state("ready")
	k8sWant(t, "ready again", fire(), "")
	state("initializing")
	k8sWant(t, "left again", fire(), "kpxc left ready: it says initializing.")
	state("ready")
	fire()
	state("error")
	k8sWant(t, "within the pause", fire(), "")
	s.wait(time.Hour)
	state("ready")
	fire()
	s.set("PerconaXtraDBCluster", "default", "kpxc", "spec/pause", true)
	state("paused")
	k8sWant(t, "somebody paused it", fire(), "")

	// More than two restarts, counted from now; through the pause too.
	restart := func(n int) {
		s.set("Pod", "default", "kpxc-haproxy-0", "status/containerStatuses", []any{map[string]any{"name": "haproxy", "ready": true, "restartCount": n, "state": map[string]any{"running": map[string]any{}}}})
	}
	restart(5)
	al = add(k8sAlarmSpec{Kind: "restarts", Name: "kpxc-haproxy-*", More: 2, Cool: 10})
	k8sWant(t, "words", al.Text, "A pod named kpxc-haproxy-* restarts more than 2 times")
	k8sWant(t, "those before", fire(), "")
	restart(7)
	k8sWant(t, "two", fire(), "")
	k8sAlarmBooks.Delete(a.store)
	restart(8)
	k8sWant(t, "three", fire(), "kpxc-haproxy-0 restarted 3 times (8 in all).")
	restart(12)
	k8sWant(t, "within the pause", fire(), "")
	s.wait(11 * time.Minute)
	k8sWant(t, "after it", fire(), "kpxc-haproxy-0 restarted 4 times (12 in all).")
	k8sWant(t, "said", fire(), "")

	if (&k8sAlarmSpec{Kind: "restarts", More: -1}).check() == "" || (&k8sAlarmSpec{Kind: "unready", Cool: 20000}).check() == "" {
		t.Error("accepted")
	}
}

func TestOpsWhenBackup(t *testing.T) {
	item := func(name, state string) k3dRawItem {
		it, err := k8sKeepItem([]byte(fmt.Sprintf(`{"apiVersion":"pxc.percona.com/v1","kind":"PerconaXtraDBClusterBackup","metadata":{"name":%q,"namespace":"pxc","uid":%q,"creationTimestamp":"2026-12-22T10:00:00Z"},"spec":{"pxcCluster":"cluster1","storageName":"s3"},"status":{"state":%q}}`,
			name, name, state)), "", "")
		if err != nil {
			t.Fatal(err)
		}
		return it
	}
	at := time.Date(2026, 12, 22, 11, 0, 0, 0, time.UTC)
	moment := func(items ...k3dRawItem) *k8sMoment { return &k8sMoment{At: at, Items: items} }
	al := &k8sAlarm{k8sAlarmSpec: k8sAlarmSpec{Kind: "backup"}}
	if s := al.whenLook(moment(item("old", "Failed"), item("b1", "Running"))); s != "" {
		t.Errorf("what had failed before: %q", s)
	}
	if s := al.whenLook(moment(item("old", "Failed"), item("b1", "Succeeded"), item("b2", "Running"))); s != "" {
		t.Errorf("one that worked: %q", s)
	}
	if s := al.whenLook(moment(item("old", "Failed"), item("b2", "Failed"))); s != "Backup b2 failed." {
		t.Errorf("%q", s)
	}
	if s := al.whenLook(moment(item("old", "Failed"), item("b2", "Failed"))); s != "" {
		t.Errorf("twice: %q", s)
	}
}

func TestOpsCaptureKeepsItsReason(t *testing.T) {
	a := ksApp(t)
	fail, _ := opsFakeCaptures(t, a)
	if _, err := a.opsCaptureFor(1, "f", opsCaptureWhy{Trigger: "cluster1 left ready.", When: 4}, nil); err != nil {
		t.Fatal(err)
	}
	opsEventually(t, "the capture has its reason", func() bool {
		d, err := a.store.K8sDump(1)
		return err == nil && d.Trigger == "cluster1 left ready." && d.WhenID == 4
	})
	*fail = errors.New("no archive")
	said := make(chan error, 1)
	a.opsCaptureFor(1, "f", opsCaptureWhy{Trigger: "x"}, func(_ *k8sDump, err error) { said <- err })
	if err := <-said; err == nil || err.Error() != "no archive" {
		t.Error(err)
	}
	// The condition's page.
	al := &k8sAlarm{UserID: 1, Src: "live:1/f", k8sAlarmSpec: k8sAlarmSpec{Kind: "unready", Then: "capture", Repeat: true, Cool: 5}}
	a.store.K8sAlarmAdd(al)
	a.store.db.Exec(`UPDATE k8s_dump_about SET when_id=?`, al.ID)
	a.store.K8sAlarmAdd(&k8sAlarm{UserID: 1, Src: "live:1/f", k8sAlarmSpec: k8sAlarmSpec{Kind: "restart"}})
	_, out, _ := ksCall(t, a.handleOpsWhen, "GET", "/x", nil)
	l := out["when"].([]any)
	if len(l) != 1 || l[0].(map[string]any)["taken"] != 1.0 || l[0].(map[string]any)["cluster"] != "a stack that is gone" {
		t.Errorf("%v", out)
	}
	if code, _, _ := ksCall(t, a.handleOpsWhenDelete, "DELETE", "/x", nil, "wid", "2"); code != 404 {
		t.Errorf("another person's condition: %d", code)
	}
	if code, _, _ := ksCall(t, a.handleOpsWhenDelete, "DELETE", "/x", nil, "wid", "1"); code != 200 {
		t.Errorf("%d", code)
	}
	for _, bad := range []map[string]any{{"src": "live:1/f", "kind": "x"}, {"src": "dump:1", "kind": "backup"}, {"src": "live:1/f", "kind": "restarts", "more": 5000}} {
		if code, out, _ := ksCall(t, a.handleOpsWhenAdd, "POST", "/x", bad); code != 400 {
			t.Errorf("%v: %d %v", bad, code, out)
		}
	}
}

func TestOpsSeries(t *testing.T) {
	a := ksApp(t)
	fail, asked := opsFakeCaptures(t, a)
	st, err := a.store.CreateStack("lab", "2h", nil, []byte(`{"nodes":[],"frames":[{"id":"f","type":"k3d","label":"cluster-01"},{"id":"g","type":"group"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	src := fmt.Sprintf("live:%d/f", st.ID)
	start := func(src string, every int, hours float64) (int, map[string]any) {
		code, out, _ := ksCall(t, a.handleOpsRunStart, "POST", "/x", map[string]any{"src": src, "every": every, "hours": hours})
		return code, out
	}
	for _, bad := range []struct {
		src   string
		every int
		hours float64
	}{{src, 1, 1}, {src, 10, 0}, {src, 60, 0.5}, {src, 2, 24}, {src, 60, 400}, {"dump:1", 10, 1}} {
		if code, _ := start(bad.src, bad.every, bad.hours); code != 400 {
			t.Errorf("%+v: %d", bad, code)
		}
	}
	if code, _ := start(fmt.Sprintf("live:%d/g", st.ID), 10, 1); code != 404 {
		t.Errorf("a frame that is no cluster: %d", code)
	}
	code, out := start(src, 10, 1)
	if code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	if r := out["runs"].([]any)[0].(map[string]any); r["of"] != 7.0 || r["cluster"] != "lab · cluster-01" {
		t.Errorf("%v", r)
	}
	if code, _ = start(src, 10, 1); code != 409 {
		t.Errorf("two on one cluster: %d", code)
	}
	run := func() *opsCaptureRun {
		l, err := a.store.opsRuns("")
		if err != nil {
			t.Fatal(err)
		}
		return l[0]
	}
	begun := opsTime(run().StartedAt)
	kept := func(n int) func() bool {
		return func() bool { l, _ := a.opsRunDumps(1); return len(l) == n }
	}
	a.opsRunsTick(begun)
	a.opsRunsTick(begun.Add(9 * time.Minute))
	opsEventually(t, "the first", kept(1))
	a.opsRunsTick(begun.Add(10 * time.Minute))
	opsEventually(t, "the second", kept(2))
	// DBCanvas was away for the third and the fourth: they are not made up for, and the times stay.
	a.opsRunsTick(begun.Add(35 * time.Minute))
	opsEventually(t, "the next", kept(3))
	if r := run(); r.N != 3 || r.Skipped != 1 || !opsTime(r.Next).Equal(begun.Add(40*time.Minute)) {
		t.Errorf("%+v", r)
	}
	*fail = errors.New("the node is down")
	a.opsRunsTick(begun.Add(40 * time.Minute))
	opsEventually(t, "a failed one is counted", func() bool { r := run(); return r.Failed == 1 && r.LastError == "the node is down" })
	*fail = nil
	a.opsRunsTick(begun.Add(50 * time.Minute))
	a.opsRunsTick(begun.Add(60 * time.Minute))
	opsEventually(t, "all", kept(5))
	n := *asked
	a.opsRunsTick(begun.Add(70 * time.Minute))
	if r := run(); r.EndWhy != "done" || r.Next != "" || *asked != n {
		t.Errorf("it goes on: %+v", r)
	}
	if l, _ := a.opsRunDumps(1); len(l) != 5 || l[0].RunN != 1 || l[2].RunN != 3 || !strings.Contains(l[2].Trigger, "every 10 minutes, number 3") {
		t.Errorf("%+v", l)
	}
	if l, _ := a.store.ListNotifications(3); len(l) == 0 || !strings.Contains(l[0].Body, "1 of them failed") {
		t.Errorf("%+v", l)
	}
	// Stopped by hand.
	start(src, 5, 1)
	if code, _, _ := ksCall(t, a.handleOpsRunStop, "POST", "/x", nil, "rid", "2"); code != 200 {
		t.Errorf("stop: %d", code)
	}
	if code, _, _ := ksCall(t, a.handleOpsRunStop, "POST", "/x", nil, "rid", "2"); code != 404 {
		t.Errorf("stop twice: %d", code)
	}
	a.opsRunsTick(time.Now().Add(time.Hour))
	if r := run(); r.N != 0 || r.EndWhy != "stopped" {
		t.Errorf("%+v", r)
	}
}
