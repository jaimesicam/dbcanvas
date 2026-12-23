package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func k8sAlarmApp(t *testing.T) *App {
	st, err := OpenStore(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return &App{store: st}
}

func TestK8sAlarms(t *testing.T) {
	a := k8sAlarmApp(t)
	const src = "live:1/f"
	s := k8sTell(t, "pxc-drained")
	if a.k8sAlarmsWaiting(src) {
		t.Fatal("nobody waits yet")
	}
	add := func(spec k8sAlarmSpec) *k8sAlarm {
		t.Helper()
		if why := spec.check(); why != "" {
			t.Fatal(why)
		}
		al := &k8sAlarm{UserID: 1, Src: src, k8sAlarmSpec: spec}
		al.last, _ = al.value(s.m)
		if err := a.store.K8sAlarmAdd(al); err != nil {
			t.Fatal(err)
		}
		a.k8sAlarmBook().forget()
		return al
	}
	fire := func() string {
		var out []string
		var fresh []k8sEntry
		if n := len(s.m.Recent); n > 0 {
			fresh = s.m.Recent[n-1:]
		}
		for _, al := range a.k8sAlarmsFired(src, s.m, fresh) {
			out = append(out, al.FiredText)
		}
		return strings.Join(out, " / ")
	}
	cr := k8sAlarmSpec{Kind: "property", ObjKind: "PerconaXtraDBCluster", Namespace: "default", Name: "kpxc", Key: "State", When: "is", Value: "ready"}
	al := add(cr)
	k8sWant(t, "words", al.Text, "kpxc: State is ready")
	if !a.k8sAlarmsWaiting(src) {
		t.Error("the watcher must be kept")
	}
	k8sWant(t, "nothing yet", fire(), "")
	// DBCanvas restarts here: the book is read again, and what it last saw is still known.
	k8sAlarmBooks.Delete(a.store)
	s.set("PerconaXtraDBCluster", "default", "kpxc", "status/state", "ready")
	k8sWant(t, "fired", fire(), "kpxc: State is ready.")
	k8sWant(t, "once", fire(), "")
	if a.k8sAlarmsWaiting(src) {
		t.Error("it fired: nothing waits any more")
	}

	add(k8sAlarmSpec{Kind: "tone", ObjKind: "Pod", Namespace: "default", Name: "kpxc-pxc-2", When: "ok"})
	s.ready("default", "kpxc-pxc-2", true)
	k8sWant(t, "tone", fire(), "kpxc-pxc-2 is healthy.")

	add(k8sAlarmSpec{Kind: "object", ObjKind: "pod", Name: "kpxc-haproxy-*", When: "disappears"})
	s.del("Pod", "default", "kpxc-pxc-0")
	k8sWant(t, "another pod", fire(), "")
	s.del("Pod", "default", "kpxc-haproxy-1")
	k8sWant(t, "gone", fire(), "Pod kpxc-haproxy-1 is gone.")

	add(k8sAlarmSpec{Kind: "restart", Repeat: true})
	restart := func(n int) {
		s.set("Pod", "default", "kpxc-haproxy-0", "status/containerStatuses", []any{map[string]any{"name": "haproxy", "ready": true, "restartCount": n, "state": map[string]any{"running": map[string]any{}}}})
	}
	restart(1)
	k8sWant(t, "restart", fire(), "kpxc-haproxy-0 restarted (1 time in all).")
	restart(2)
	k8sWant(t, "not twice in a minute", fire(), "")
	s.wait(2 * time.Minute)
	restart(3)
	k8sWant(t, "again", fire(), "kpxc-haproxy-0 restarted (3 times in all).")

	s.set("StatefulSet", "default", "kpxc-haproxy", "spec/replicas", 1)
	op := s.op(k8sOpScale, "kpxc-haproxy")
	add(k8sAlarmSpec{Kind: "operation", Operation: op.ID, Title: op.Title})
	k8sWant(t, "running", fire(), "")
	s.del("Pod", "default", "kpxc-haproxy-2")
	k8sWant(t, "ended", fire(), "kpxc-haproxy shrank from 3 to 1.")

	for _, bad := range []k8sAlarmSpec{{Kind: "x"}, {Kind: "property", ObjKind: "Pod", Name: "a", Key: "Ready", When: "is"}, {Kind: "restart", Then: "rm"}, {Kind: "object", ObjKind: "Pod", When: "appears", Name: "["}} {
		if bad.check() == "" {
			t.Errorf("accepted: %+v", bad)
		}
	}
}

func TestK8sAlarmsHTTP(t *testing.T) {
	a := k8sAlarmApp(t)
	al := &k8sAlarm{UserID: 7, Src: "kc:gone", k8sAlarmSpec: k8sAlarmSpec{Kind: "restart"}}
	if err := a.store.K8sAlarmAdd(al); err != nil {
		t.Fatal(err)
	}
	call := func(h http.HandlerFunc, method, url string, user int64) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, url, nil)
		if user > 0 {
			r = r.WithContext(context.WithValue(r.Context(), principalKey{}, principal{User: User{ID: user}}))
		}
		w := httptest.NewRecorder()
		h(w, r)
		return w
	}
	if w := call(a.handleK8sAlarms, "GET", "/?src=kc:gone", 0); w.Code != http.StatusUnauthorized {
		t.Error(w.Code)
	}
	if w := call(a.handleK8sAlarms, "GET", "/?src=kc:gone", 7); !strings.Contains(w.Body.String(), "Any pod restarts") || strings.Contains(w.Body.String(), "UserID") {
		t.Error(w.Body.String())
	}
	if w := call(a.handleK8sAlarms, "GET", "/?src=kc:gone", 8); strings.Contains(w.Body.String(), "restarts") {
		t.Error("somebody else's condition is shown")
	}
	if w := call(a.handleK8sAlarmDelete, "DELETE", "/?id=1", 8); w.Code != http.StatusNotFound {
		t.Error("deleted for somebody else")
	}
	// Its cluster was removed: the next look at start-up drops it.
	a.k8sAlarmsResume(context.Background())
	if a.k8sAlarmsWaiting("kc:gone") {
		t.Error("it waits on a cluster that is gone")
	}
}

// The whole way from a change to the bell and the recording, as the watcher calls it.
func TestK8sAlarmFires(t *testing.T) {
	a := k8sAlarmApp(t)
	j, err := openK8sJournal(t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.close()
	w := &k8sWatcher{a: a, j: j, t: k8sWatchTarget{ID: "live:9/f", Label: "lab · cluster-01", StackID: 9}, viewers: map[int64]*k8sViewer{}}
	w.keep(true, time.Hour)
	s := k8sTell(t, "pxc-drained")
	al := &k8sAlarm{UserID: 1, Src: w.t.ID, k8sAlarmSpec: k8sAlarmSpec{Kind: "tone", ObjKind: "StatefulSet", Namespace: "default", Name: "kpxc-pxc", When: "ok", Then: "stop"}}
	al.last, _ = al.value(s.m)
	if err := a.store.K8sAlarmAdd(al); err != nil {
		t.Fatal(err)
	}
	s.set("StatefulSet", "default", "kpxc-pxc", "status/readyReplicas", 3, "status/availableReplicas", 3)
	a.k8sAlarmsCheck(w, nil, s.m, nil)
	list, _ := a.store.ListNotifications(5)
	if len(list) != 1 || list[0].Title != "kpxc-pxc is healthy" || list[0].StackID != 9 || !strings.Contains(list[0].Body, "lab · cluster-01. The recording is not kept") {
		t.Errorf("%+v", list)
	}
	if e := j.all(); len(e) != 1 || e[0].Op != jMark || e[0].UID != k8sUID(s.m.find("StatefulSet", "default", "kpxc-pxc")) {
		t.Errorf("%+v", e)
	}
	if !w.keepUntil.IsZero() {
		t.Error("the recording is still kept going")
	}
	if a.k8sAlarmsWaiting(w.t.ID) {
		t.Error("it fired once and still waits")
	}
}

func TestK8sLabExpects(t *testing.T) {
	s := k8sTell(t, "pxc-drained")
	const x = "drain k3d-kpxc-s130-jaime-agent-0"
	at := k8sMs("2026-12-22T23:26:40Z")
	if seen, since := k8sExpectSeen(s.m, x, at-1000); !seen || since != at {
		t.Error("not seen")
	}
	if seen, _ := k8sExpectSeen(s.m, x, at+1000); seen {
		t.Error("a drain from before the lab counts")
	}
	if k8sLabSeen("live:0/none", []string{x}, 0) != nil {
		t.Error("what nobody watches is not unseen")
	}
}
