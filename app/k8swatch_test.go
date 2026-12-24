package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func k8sTestWatch(t testing.TB, target k8sWatchTarget) *k8sWatcher {
	t.Helper()
	w, err := (&App{}).k8sWatch(target)
	if err != nil {
		t.Fatal(err)
	}
	// Cleanups run last first: the watcher stops writing before its folder, made for the target
	// earlier, is deleted.
	t.Cleanup(func() { k8sStopWatcher(target.ID) })
	return w
}

// k8sTestPage is what a browser does with the messages: the board, and the deltas laid over it.
type k8sTestPage struct {
	mu       sync.Mutex
	kinds    []string // the types of the messages, in order
	board    map[string]json.RawMessage
	objects  map[string]json.RawMessage
	entries  []k8sEntry
	statuses []string
	closed   bool
}

func k8sOpenPage(w *k8sWatcher) *k8sTestPage {
	p := &k8sTestPage{objects: map[string]json.RawMessage{}}
	v := w.join("tester")
	go func() {
		for b := range v.ch {
			p.take(b)
		}
		p.mu.Lock()
		p.closed = true
		p.mu.Unlock()
	}()
	return p
}

func (p *k8sTestPage) take(b []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var m map[string]json.RawMessage
	json.Unmarshal(b, &m)
	var typ string
	json.Unmarshal(m["type"], &typ)
	p.kinds = append(p.kinds, typ)
	put := func(raw json.RawMessage) {
		var objs []json.RawMessage
		json.Unmarshal(raw, &objs)
		for _, o := range objs {
			var id struct{ UID string }
			json.Unmarshal(o, &id)
			p.objects[id.UID] = o
		}
	}
	switch typ {
	case "status":
		p.statuses = append(p.statuses, string(m["state"])+" "+string(m["text"]))
	case "board":
		p.objects = map[string]json.RawMessage{}
		json.Unmarshal(m["board"], &p.board)
		put(p.board["objects"])
	case "delta":
		put(m["objects"])
		var gone []string
		json.Unmarshal(m["gone"], &gone)
		for _, uid := range gone {
			delete(p.objects, uid)
		}
		var es []k8sEntry
		json.Unmarshal(m["entries"], &es)
		p.entries = append(p.entries, es...)
		for k, v := range m {
			if k != "type" && k != "at" && k != "objects" && k != "gone" && k != "entries" {
				p.board[k] = v
			}
		}
	}
}

// same says how the page differs from the watcher's board, "" when it does not.
func (p *k8sTestPage) same(w *k8sWatcher) string {
	w.mu.Lock()
	var want map[string]json.RawMessage
	json.Unmarshal(mustJSON(w.board), &want)
	w.mu.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	var objs []json.RawMessage
	json.Unmarshal(want["objects"], &objs)
	if len(objs) != len(p.objects) {
		return fmt.Sprintf("%d objects, the board has %d", len(p.objects), len(objs))
	}
	for _, o := range objs {
		var id struct{ UID string }
		json.Unmarshal(o, &id)
		if string(p.objects[id.UID]) != string(o) {
			return fmt.Sprintf("%s\nis  %s\nnot %s", id.UID, p.objects[id.UID], o)
		}
	}
	for k, v := range want {
		if k == "objects" || k == "at" {
			continue
		}
		if string(p.board[k]) != string(v) {
			return fmt.Sprintf("%s is %s, not %s", k, p.board[k], v)
		}
	}
	return ""
}

func k8sTestOps(w *k8sWatcher) string {
	var out []string
	for _, e := range w.j.between(0, 0) {
		if e.Op == jBase || (e.Op == jEvent && e.Quiet) || e.Op == jMark {
			continue
		}
		s := e.Op + " " + e.Kind + "/" + e.Name
		if e.Op == jEvent {
			s += " " + e.Event.Reason
		}
		out = append(out, strings.TrimSuffix(strings.TrimSuffix(s, "/"), " "))
	}
	return strings.Join(out, ", ")
}

func k8sWatching(w *k8sWatcher) func() bool {
	return func() bool { w.mu.Lock(); defer w.mu.Unlock(); return w.state == "watching" && w.board != nil }
}

func k8sNow(t testing.TB, w *k8sWatcher) (*k8sMoment, *k8sBoard) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	m, b, err := w.now(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return m, b
}

const k8sRunningPod = `{"spec":{"nodeName":"n1","containers":[{"name":"c","image":"i:1"}]},"status":{"phase":"Running","containerStatuses":[{"name":"c","ready":true,"state":{"running":{}}}]}}`

func TestK8sWatchFirstBoard(t *testing.T) {
	k8sFastWatch(t)
	f := newK8sFakeAPI(t)
	f.Put("Node", "", "n1", `{"status":{"conditions":[{"type":"Ready","status":"True"}]}}`)
	pod := f.Put("Pod", "default", "a", k8sRunningPod)
	f.Put("Lease", "kube-node-lease", "n1", `{"spec":{"renewTime":"x"}}`)
	f.Put("ConfigMap", "default", "kube-root-ca.crt", `{}`)
	f.Event("a.1", "Warning", "Unhealthy", "Pod", "default", "a", pod, "probe failed", 3)
	f.set(func() { f.Slow["pods"] = 500 * time.Millisecond })
	began := time.Now()
	w := k8sTestWatch(t, f.Target("live:1/a"))
	p := k8sOpenPage(w)
	_, b := k8sNow(t, w)
	if d := time.Since(began); d < 500*time.Millisecond {
		t.Errorf("the first board came after %v, before the pods had answered", d)
	}
	if len(b.Objects) != 2 {
		t.Errorf("%d objects, want the node and the pod", len(b.Objects))
	}
	k8sWaitFor(t, "the board on the page", func() bool { p.mu.Lock(); defer p.mu.Unlock(); return p.board != nil })
	p.mu.Lock()
	for _, k := range p.kinds {
		if k == "delta" {
			t.Errorf("a delta before the board: %v", p.kinds)
		}
		if k == "board" {
			break
		}
	}
	p.mu.Unlock()
	if s := k8sTestOps(w); s != "" {
		t.Errorf("what was already there is journaled as news: %s", s)
	}
	bases := 0
	for _, e := range w.j.between(0, 0) {
		if e.Op == jBase || e.Op == jEvent {
			bases++
		}
	}
	if bases != 3 {
		t.Errorf("%d base lines, want two objects and an event", bases)
	}
	if f.srv.TLS == nil || f.Watches["pods"] > 1 {
		t.Errorf("%d watches of pods", f.Watches["pods"])
	}
}

func TestK8sWatchJournalsOnce(t *testing.T) {
	k8sFastWatch(t)
	f := newK8sFakeAPI(t)
	f.StreamFor = 70 * time.Millisecond // every stream ends all the time
	node := func(beat string) {
		f.Put("Node", "", "n1", `{"status":{"conditions":[{"type":"Ready","status":"True","lastHeartbeatTime":"`+beat+`"}]}}`)
	}
	node("1")
	f.Put("Lease", "db", "leader", `{"spec":{"holderIdentity":"x","renewTime":"1"}}`)
	f.Put("Endpoints2"[:0]+"ConfigMap", "db", "lock", `{"metadata":{"annotations":{"control-plane.alpha.kubernetes.io/leader":"1"}}}`)
	w := k8sTestWatch(t, f.Target("live:1/a"))
	p := k8sOpenPage(w)
	k8sNow(t, w)
	uid := f.Put("Pod", "default", "a", `{"status":{"phase":"Pending"}}`)
	for i := 0; i < 20; i++ {
		node(fmt.Sprint(i))
		f.Put("Lease", "db", "leader", fmt.Sprintf(`{"spec":{"holderIdentity":"x","renewTime":"%d"}}`, i))
		f.Put("ConfigMap", "db", "lock", fmt.Sprintf(`{"metadata":{"annotations":{"control-plane.alpha.kubernetes.io/leader":"%d"}}}`, i))
		time.Sleep(20 * time.Millisecond)
	}
	k8sWaitFor(t, "the add", func() bool { return strings.Contains(k8sTestOps(w), "add Pod/a") })
	f.Put("Pod", "default", "a", k8sRunningPod)
	k8sWaitFor(t, "the change", func() bool { return strings.Contains(k8sTestOps(w), "mod Pod/a") })
	f.Event("a.1", "Warning", "Unhealthy", "Pod", "default", "a", uid, "probe failed", 1)
	k8sWaitFor(t, "the event", func() bool { return strings.Contains(k8sTestOps(w), "event") })
	f.Delete("Pod", "default", "a")
	k8sWaitFor(t, "the delete", func() bool { return strings.Contains(k8sTestOps(w), "del Pod/a") })
	time.Sleep(200 * time.Millisecond)
	if got, want := k8sTestOps(w), "add Pod/a, mod Pod/a, event Pod/a Unhealthy, del Pod/a"; got != want {
		t.Errorf("journal:\n%s\nwant\n%s", got, want)
	}
	for _, e := range w.j.between(0, 0) {
		if e.Op == jMod && (len(e.Changes) == 0 || !e.Spec || e.Tone != toneOK || e.WasTone != toneWarn) {
			t.Errorf("the change says %+v", e)
		}
	}
	k8sWaitFor(t, "the page to be the board", func() bool { return p.same(w) == "" })
	if n := len(p.entries); n != 4 {
		t.Errorf("viewers got %d lines", n)
	}
	if f.Lists["pods"] != 1 {
		t.Errorf("pods were listed %d times", f.Lists["pods"])
	}
}

func TestK8sWatchOutage(t *testing.T) {
	for _, asEvent := range []bool{false, true} {
		t.Run(fmt.Sprintf("errorEvent=%v", asEvent), func(t *testing.T) {
			k8sFastWatch(t)
			f := newK8sFakeAPI(t)
			f.ErrorEvent = asEvent
			f.Put("Pod", "default", "stays", k8sRunningPod)
			f.Put("Pod", "default", "goes", k8sRunningPod)
			f.Put("Service", "default", "svc", `{}`)
			w := k8sTestWatch(t, f.Target("live:1/a"))
			p := k8sOpenPage(w)
			k8sWaitFor(t, "watching", k8sWatching(w))
			// Too old while the server is there: listed again at once, nothing was missed.
			f.Compact()
			f.EndStreams()
			k8sWaitFor(t, "a second list", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.Lists["pods"] > 1 })
			time.Sleep(100 * time.Millisecond)
			if s := k8sTestOps(w); s != "" {
				t.Fatalf("listing again says %s", s)
			}
			down := time.Now().UnixMilli()
			f.Stop()
			k8sWaitFor(t, "reconnecting", func() bool { w.mu.Lock(); defer w.mu.Unlock(); return w.state == "reconnecting" })
			f.Delete("Pod", "default", "goes")
			f.Put("Pod", "default", "came", k8sRunningPod)
			f.Put("Service", "default", "svc", `{"spec":{"selector":{"a":"b"}}}`)
			f.Compact()
			time.Sleep(500 * time.Millisecond)
			f.Start()
			up := time.Now().UnixMilli()
			k8sWaitFor(t, "watching again", k8sWatching(w))
			k8sWaitFor(t, "what was missed", func() bool { return strings.Count(k8sTestOps(w), ",") >= 3 })
			time.Sleep(100 * time.Millisecond)
			got := strings.Split(k8sTestOps(w), ", ")
			sort.Strings(got[1:])
			if want := []string{"gap", "add Pod/came", "del Pod/goes", "mod Service/svc"}; !reflect.DeepEqual(got, want) {
				t.Errorf("journal %v, want %v", got, want)
			}
			for _, e := range w.j.between(0, 0) {
				if e.Op == jGap && (e.T > down+300 || e.T < down-1000 || e.Until < up) {
					t.Errorf("the gap is %d..%d, the server was away %d..%d", e.T, e.Until, down, up)
				}
			}
			k8sWaitFor(t, "the page to be the board", func() bool { return p.same(w) == "" })
			// And it goes on from there.
			f.Put("Pod", "default", "later", k8sRunningPod)
			k8sWaitFor(t, "a later pod", func() bool { return strings.Contains(k8sTestOps(w), "add Pod/later") })
		})
	}
}

// A node that is paused closes nothing: only a ping that is not answered says it is gone.
func TestK8sWatchFrozen(t *testing.T) {
	k8sFastWatch(t)
	f := newK8sFakeAPI(t)
	f.Put("Pod", "default", "a", k8sRunningPod)
	w := k8sTestWatch(t, f.Target("live:1/a"))
	k8sWaitFor(t, "watching", k8sWatching(w))
	f.Freeze(true)
	k8sWaitFor(t, "noticing", func() bool { w.mu.Lock(); defer w.mu.Unlock(); return w.state == "reconnecting" })
	f.Put("Pod", "default", "b", k8sRunningPod)
	f.Freeze(false)
	k8sWaitFor(t, "watching again", k8sWatching(w))
	k8sWaitFor(t, "the missed pod", func() bool { return strings.Contains(k8sTestOps(w), "add Pod/b") })
	if s := k8sTestOps(w); s != "gap, add Pod/b" {
		t.Error(s)
	}
}

func TestK8sWatchRestart(t *testing.T) {
	k8sFastWatch(t)
	f := newK8sFakeAPI(t)
	f.AddCRD("pxc.percona.com", "v1", "perconaxtradbclusters", "PerconaXtraDBCluster")
	f.Put("PerconaXtraDBCluster", "db", "c1", `{"status":{"state":"ready"}}`)
	a := f.Put("Pod", "default", "a", k8sRunningPod)
	f.Put("Pod", "default", "b", k8sRunningPod)
	f.Event("a.1", "Warning", "Unhealthy", "Pod", "default", "a", a, "probe failed", 1)
	target := f.Target("live:1/a")
	w := k8sTestWatch(t, target)
	k8sWaitFor(t, "watching", k8sWatching(w))
	k8sStopWatchers("live:1/")
	stopped := time.Now().UnixMilli()
	if k8sWatchRunning("live:1/a") != nil {
		t.Fatal("it still runs")
	}
	f.Put("Pod", "default", "a", `{"status":{"phase":"Failed"}}`)
	f.Delete("Pod", "default", "b")
	f.Event("a.1", "Warning", "Unhealthy", "Pod", "default", "a", a, "probe failed", 7)
	f.DropCRD("PerconaXtraDBCluster")
	time.Sleep(400 * time.Millisecond)
	w = k8sTestWatch(t, target)
	_, b := k8sNow(t, w)
	if len(b.Objects) != 1 || b.Objects[0].Tone != toneBad || len(b.Objects[0].Events) != 1 || b.Objects[0].Events[0].Count != 7 {
		t.Errorf("the board after a restart: %+v", b.Objects)
	}
	got := strings.Split(k8sTestOps(w), ", ")
	sort.Strings(got[1:])
	if want := []string{"gap", "del PerconaXtraDBCluster/c1", "del Pod/b", "mod Pod/a"}; !reflect.DeepEqual(got, want) {
		t.Errorf("journal %v, want %v", got, want)
	}
	bases := 0
	for _, e := range w.j.between(0, 0) {
		if e.Op == jBase {
			bases++
		}
		if e.Op == jGap && (e.T > stopped || e.T < stopped-500) {
			t.Errorf("the gap starts at %d, it stopped at %d", e.T, stopped)
		}
	}
	if bases != 3 {
		t.Errorf("%d base lines after a restart", bases)
	}
}

func TestK8sWatchFallback(t *testing.T) {
	k8sFastWatch(t)
	f := newK8sFakeAPI(t)
	f.AddCRD("pxc.percona.com", "v1", "perconaxtradbclusters", "PerconaXtraDBCluster")
	f.Put("PerconaXtraDBCluster", "db", "c1", `{"status":{"state":"ready"}}`)
	f.Put("Secret", "db", "s", `{"data":{"root":"`+k8sTestPw+`"}}`)
	f.Put("Pod", "default", "a", k8sRunningPod)
	// This cluster does not serve one of the kinds.
	f.kinds = append(f.kinds[:18:18], f.kinds[19:]...)
	target := f.Target("live:1/a")
	target.Operator, target.Kubectl = "pxc", f.Kubectl
	var reach atomic.Bool
	connect := target.Connect
	target.Connect = func(ctx context.Context) (*k8sAPI, error) {
		if !reach.Load() {
			return nil, errors.New("no route to host")
		}
		return connect(ctx)
	}
	w := k8sTestWatch(t, target)
	p := k8sOpenPage(w)
	_, b := k8sNow(t, w)
	if len(b.Objects) != 3 {
		t.Errorf("%d objects by kubectl", len(b.Objects))
	}
	state := func(s string) func() bool {
		return func() bool { w.mu.Lock(); defer w.mu.Unlock(); return w.state == s }
	}
	k8sWaitFor(t, "sampling", state("sampling"))
	f.Put("Pod", "default", "b", k8sRunningPod)
	f.Delete("Pod", "default", "a")
	f.Delete("PerconaXtraDBCluster", "db", "c1") // the last of its kind
	k8sWaitFor(t, "the changes", func() bool { return strings.Count(k8sTestOps(w), ",") >= 2 })
	got := strings.Split(k8sTestOps(w), ", ")
	sort.Strings(got)
	if want := []string{"add Pod/b", "del PerconaXtraDBCluster/c1", "del Pod/a"}; !reflect.DeepEqual(got, want) {
		t.Errorf("journal %v, want %v: sampling leaves no gaps", got, want)
	}
	// kubectl fails with half of the cluster in its output: that is not shown to anybody.
	f.set(func() { f.Refuse["kubectl"] = 1 })
	k8sWaitFor(t, "reconnecting", state("reconnecting"))
	w.mu.Lock()
	text := w.text
	w.mu.Unlock()
	if !strings.Contains(text, "secrets is forbidden") || strings.Contains(text, "hunter2") || strings.Contains(text, "{") {
		t.Errorf("the status says %q", text)
	}
	f.set(func() { delete(f.Refuse, "kubectl") })
	reach.Store(true)
	k8sWaitFor(t, "watching", state("watching"))
	f.Put("Pod", "default", "c", k8sRunningPod)
	k8sWaitFor(t, "a watched change", func() bool { return strings.Contains(k8sTestOps(w), "add Pod/c") })
	k8sWaitFor(t, "the page to be the board", func() bool { return p.same(w) == "" })
	reach.Store(false)
	f.Stop()
	k8sWaitFor(t, "sampling again", state("sampling"))
}

func TestK8sWatchKinds(t *testing.T) {
	k8sFastWatch(t)
	f := newK8sFakeAPI(t)
	f.Put("Pod", "default", "a", k8sRunningPod)
	f.Refuse["secrets"], f.Refuse["ingresses"], f.Refuse["leases"] = 403, 404, 500
	w := k8sTestWatch(t, f.Target("live:1/a"))
	k8sWaitFor(t, "watching", k8sWatching(w))
	warnings := func() string {
		w.rebuild(nil)
		_, b := k8sNow(t, w)
		return strings.Join(b.Warnings, "\n")
	}
	if s := warnings(); !strings.Contains(s, "secrets are not shown: this access may not list them") || !strings.Contains(s, "leases cannot be read") || strings.Contains(s, "ingresses") {
		t.Errorf("warnings: %s", s)
	}
	// The access is given and the kind works again: it is on the board and the warning is gone.
	f.Put("Secret", "default", "s", `{"data":{"a":"b"}}`)
	f.set(func() { delete(f.Refuse, "secrets"); delete(f.Refuse, "leases") })
	k8sWaitFor(t, "the secret", func() bool { return strings.Contains(k8sTestOps(w), "add Secret/s") })
	k8sWaitFor(t, "no warnings", func() bool { return warnings() == "" })

	// An operator is installed.
	f.AddCRD("pxc.percona.com", "v1", "perconaxtradbclusters", "PerconaXtraDBCluster")
	f.AddCRD("example.com", "v1", "widgets", "Widget")
	f.Put("PerconaXtraDBCluster", "db", "c1", `{"status":{"state":"initializing"}}`)
	f.Put("Widget", "db", "w1", `{"status":{"state":"ready"}}`)
	k8sWaitFor(t, "the custom resource", func() bool { return strings.Contains(k8sTestOps(w), "add PerconaXtraDBCluster/c1") })
	if strings.Contains(k8sTestOps(w), "Widget") {
		t.Error("a kind nobody asked for is watched")
	}
	w.watchKind("widgets.example.com", true)
	k8sWaitFor(t, "the widget", func() bool { _, b := k8sNow(t, w); return slices.Contains(b.Kinds, "Widget") })
	if strings.Contains(k8sTestOps(w), "add Widget") {
		t.Error("the widget was there all along, and reads as new")
	}
	w.watchKind("widgets.example.com", false)
	k8sWaitFor(t, "the widget to leave", func() bool { return strings.Contains(k8sTestOps(w), "del Widget/w1") })
	for _, e := range w.j.between(0, 0) {
		if e.Op == jDel && (!e.Quiet || e.Text != k8sNotFollowed) {
			t.Errorf("a kind that is not watched any more reads as deleted: %+v", e)
		}
	}
	f.DropCRD("PerconaXtraDBCluster")
	k8sWaitFor(t, "the custom resource to go", func() bool { return strings.Contains(k8sTestOps(w), "del PerconaXtraDBCluster/c1") })
	f.AddCRD("pxc.percona.com", "v1", "perconaxtradbclusters", "PerconaXtraDBCluster")
	f.Put("PerconaXtraDBCluster", "db", "c2", `{}`)
	k8sWaitFor(t, "the operator to be back", func() bool { return strings.Contains(k8sTestOps(w), "add PerconaXtraDBCluster/c2") })
	time.Sleep(400 * time.Millisecond)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Schemas > 6 {
		t.Errorf("the definitions were read whole %d times", f.Schemas)
	}
	if strings.Contains(k8sTestOps(w), "del Secret") || strings.Contains(k8sTestOps(w), "del Pod") {
		t.Error(k8sTestOps(w))
	}
}

// Two groups can have a kind of the same name: a list of one says nothing about the other.
func TestK8sWatchSameKindTwice(t *testing.T) {
	k8sFastWatch(t)
	f := newK8sFakeAPI(t)
	f.AddCRD("serving.percona.com", "v1", "kservices", "Service2")
	f.kinds[len(f.kinds)-1].Kind = "Service"
	w := k8sTestWatch(t, f.Target("live:1/a"))
	k8sWaitFor(t, "watching", k8sWatching(w))
	mk := func(r k8sResource, name string) {
		it, _ := k8sKeepItem([]byte(`{"metadata":{"name":"`+name+`","uid":"`+name+`"}}`), r.apiVersion(), r.Kind)
		w.apply([]k8sWatchMsg{{res: r, op: "add", raws: []json.RawMessage{it.Raw}, at: time.Now()}})
	}
	core, other := k8sResource{"", "v1", "services", "Service"}, f.kinds[len(f.kinds)-1]
	mk(core, "one")
	mk(other, "two")
	w.apply([]k8sWatchMsg{{res: core, op: "list", at: time.Now()}})
	if s := k8sTestOps(w); s != "add Service/one, add Service/two, del Service/one" {
		t.Error(s)
	}
}

func TestK8sWatchViewers(t *testing.T) {
	k8sFastWatch(t)
	f := newK8sFakeAPI(t)
	f.Put("Pod", "default", "a", k8sRunningPod)
	target := f.Target("live:1/a")
	var wg sync.WaitGroup
	got := make([]*k8sWatcher, 8)
	for i := range got {
		wg.Add(1)
		go func() { defer wg.Done(); got[i], _ = (&App{}).k8sWatch(target) }()
	}
	wg.Wait()
	w := got[0]
	for _, x := range got {
		if x != w {
			t.Fatal("two watchers for one cluster")
		}
	}
	p := k8sOpenPage(w)
	slow := w.join("slow") // reads nothing
	k8sNow(t, w)
	if n := f.Lists["pods"]; n != 1 {
		t.Errorf("two viewers listed the pods %d times", n)
	}
	w.look(slow, "x", "nodes")
	for i := 0; i < 600; i++ {
		w.mark(k8sEntry{Op: jNote, Text: "n"})
		if i%50 == 0 {
			time.Sleep(5 * time.Millisecond)
		}
	}
	w.mu.Lock()
	n := len(w.viewers)
	w.mu.Unlock()
	if n != 1 {
		t.Errorf("%d viewers left, the one that reads nothing should be gone", n)
	}
	w.leave(slow) // its page closes afterwards
	k8sWaitFor(t, "the page to be the board", func() bool { return p.same(w) == "" })
	p.mu.Lock()
	if p.closed {
		t.Error("the viewer that keeps up was let go")
	}
	p.mu.Unlock()
}

func TestK8sWatchIdleAndKeep(t *testing.T) {
	k8sFastWatch(t)
	was := k8sIdleStop
	k8sIdleStop = 300 * time.Millisecond
	t.Cleanup(func() { k8sIdleStop = was })
	f := newK8sFakeAPI(t)
	f.Put("Pod", "default", "a", k8sRunningPod)
	target := f.Target("live:1/a")
	w := k8sTestWatch(t, target)
	k8sNow(t, w)
	v := w.join("x")
	time.Sleep(600 * time.Millisecond)
	if k8sWatchRunning(target.ID) != w {
		t.Fatal("it stopped with somebody watching")
	}
	w.leave(v)
	w.keep(true, time.Hour)
	time.Sleep(600 * time.Millisecond)
	if k8sWatchRunning(target.ID) != w {
		t.Fatal("it stopped though it was to keep recording")
	}
	// A restart of DBCanvas does not end it.
	k8sStopWatchers("")
	w = k8sTestWatch(t, target)
	k8sNow(t, w)
	time.Sleep(600 * time.Millisecond)
	w.mu.Lock()
	r := w.recordingLocked()
	w.mu.Unlock()
	if k8sWatchRunning(target.ID) != w || !r.Keep || r.KeepUntil < time.Now().Add(50*time.Minute).UnixMilli() {
		t.Fatalf("after a restart it is not kept: %+v", r)
	}
	w.keep(true, 8*time.Hour)
	if _, age := w.j.limits(); age != 8*time.Hour {
		t.Errorf("kept for eight hours, but only %v back", age)
	}
	w.keep(false, 0)
	k8sWaitFor(t, "the idle stop", func() bool { return k8sWatchRunning(target.ID) == nil })
	if _, ok := k8sReadKeep(target.Dir); ok {
		t.Error("it would start again by itself")
	}
	<-w.done
	// Whoever still holds it is told so, and asking again starts another.
	if v := w.join("late"); func() bool { _, open := <-v.ch; return open }() {
		t.Error("a watcher that stopped takes viewers")
	}
	if w2 := k8sTestWatch(t, target); w2 == w {
		t.Error("the stopped one was handed out")
	}
}

func k8sOpenFiles() int {
	d, _ := os.ReadDir("/proc/self/fd")
	return len(d)
}

func TestK8sWatchLeavesNothing(t *testing.T) {
	k8sFastWatch(t)
	f := newK8sFakeAPI(t)
	f.Put("Pod", "default", "a", k8sRunningPod)
	time.Sleep(50 * time.Millisecond)
	routines, files := runtime.NumGoroutine(), k8sOpenFiles()
	for i := 0; i < 5; i++ {
		w := k8sTestWatch(t, f.Target(fmt.Sprintf("live:%d/a", i)))
		k8sOpenPage(w)
		if i%2 == 0 {
			k8sWaitFor(t, "watching", k8sWatching(w))
		}
	}
	// Stopping while connecting: kubectl hangs, an address that does not answer.
	hang := f.Target("live:9/a")
	hang.Connect = func(ctx context.Context) (*k8sAPI, error) { <-ctx.Done(); return nil, ctx.Err() }
	k8sTestWatch(t, hang)
	sampling := f.Target("live:8/a")
	sampling.Connect = func(ctx context.Context) (*k8sAPI, error) { return nil, errors.New("no") }
	sampling.Kubectl = func(ctx context.Context, _ ...string) (string, error) { <-ctx.Done(); return "", ctx.Err() }
	k8sTestWatch(t, sampling)
	time.Sleep(300 * time.Millisecond)
	done := make(chan struct{})
	go func() { k8sStopWatchers("live:"); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		b := make([]byte, 1<<20)
		t.Fatalf("stopping hangs\n%s", b[:runtime.Stack(b, true)])
	}
	k8sWaitFor(t, fmt.Sprintf("goroutines (%d) and files (%d) as before", routines, files), func() bool {
		return runtime.NumGoroutine() <= routines && k8sOpenFiles() <= files
	})
}

// k8sRandomChange does something to the fake cluster.
func k8sRandomChange(f *k8sFakeAPI, r *rand.Rand, there map[string]bool) {
	name := fmt.Sprintf("p%d", r.Intn(12))
	switch k := r.Intn(10); {
	case k < 6:
		phase := []string{"Pending", "Running", "Failed"}[r.Intn(3)]
		f.Put("Pod", "default", name, fmt.Sprintf(`{"metadata":{"labels":{"app":"a%d"}},"spec":{"nodeName":"n%d"},"status":{"phase":"%s"}}`, r.Intn(2), r.Intn(2), phase))
		there[name] = true
	case k < 8:
		if there[name] {
			f.Delete("Pod", "default", name)
			delete(there, name)
		}
	case k < 9:
		f.Put("Service", "default", "s", fmt.Sprintf(`{"spec":{"selector":{"app":"a%d"}}}`, r.Intn(2)))
	default:
		f.Event(fmt.Sprintf("e%d", r.Intn(5)), "Warning", "Why", "Pod", "default", name, "", fmt.Sprint("m", r.Intn(3)), r.Intn(4)+1)
	}
}

// Whatever happens and however it is watched, the page is the board, the recording replays to the
// board that was, and nothing locks up with everybody calling at once.
func TestK8sWatchStorm(t *testing.T) {
	k8sFastWatch(t)
	f := newK8sFakeAPI(t)
	f.StreamFor = 60 * time.Millisecond
	f.Put("Node", "", "n0", `{}`)
	f.Put("Node", "", "n1", `{}`)
	w := k8sTestWatch(t, f.Target("live:1/a"))
	early := k8sOpenPage(w)
	k8sNow(t, w)
	pages := []*k8sTestPage{early}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	busy := func(do func(r *rand.Rand)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := rand.New(rand.NewSource(time.Now().UnixNano()))
			for {
				select {
				case <-stop:
					return
				case <-time.After(3 * time.Millisecond):
					do(r)
				}
			}
		}()
	}
	busy(func(*rand.Rand) { v := w.join("x"); w.look(v, "u", "owners"); w.leave(v) })
	busy(func(*rand.Rand) { w.keep(true, 3*time.Hour); w.setDBReads(false) })
	busy(func(*rand.Rand) { w.mark(k8sEntry{Op: jBookmark, Text: "b"}); w.rebuild(nil) })
	busy(func(r *rand.Rand) {
		from, to := w.j.span()
		k8sBuildBoard(w.j.moment(from + r.Int63n(to-from+1)))
	})
	busy(func(*rand.Rand) { w.j.trim(time.Now()); w.j.between(0, 0); w.now(context.Background()) })
	r, there := rand.New(rand.NewSource(7)), map[string]bool{}
	for i := 0; i < 400; i++ {
		k8sRandomChange(f, r, there)
		if i%10 == 0 {
			time.Sleep(8 * time.Millisecond)
		}
		switch i {
		case 150:
			pages = append(pages, k8sOpenPage(w))
		case 200:
			f.Compact()
			f.EndStreams()
		case 300:
			f.Stop()
			time.Sleep(200 * time.Millisecond)
			f.Start()
		}
	}
	time.Sleep(300 * time.Millisecond)
	close(stop)
	wg.Wait()
	k8sWaitFor(t, "every pod on the board", func() bool {
		_, b := k8sNow(t, w)
		n := 0
		for _, o := range b.Objects {
			if o.Kind == "Pod" {
				n++
			}
		}
		return n == len(there)
	})
	for i, p := range pages {
		var diff string
		for k := 0; k < 100; k++ {
			if diff = p.same(w); diff == "" {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if diff != "" {
			t.Errorf("page %d: %s", i, diff)
		}
	}
	_, live := k8sNow(t, w)
	replay := k8sBuildBoard(w.j.moment(time.Now().UnixMilli()))
	replay.At, replay.Source, replay.MetricsNote, replay.Warnings = live.At, live.Source, live.MetricsNote, live.Warnings
	if a, b := string(mustJSON(live)), string(mustJSON(replay)); a != b {
		i := 0
		for i < len(a) && i < len(b) && a[i] == b[i] {
			i++
		}
		t.Errorf("replaying now is not now:\n%.500s\n%.500s", a[max(0, i-200):], b[max(0, i-200):])
	}
}
