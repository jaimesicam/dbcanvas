package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// k8stape builds a journal the way the watcher does, from objects written as maps.
type k8stape struct {
	t     *testing.T
	j     *k8sJournal
	items map[string]*k3dRawItem
	start int64
}

func newK8sTape(t *testing.T, base ...map[string]any) *k8stape {
	j, err := openK8sJournal(filepath.Join(t.TempDir(), "rec"), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(j.close)
	p := &k8stape{t: t, j: j, items: map[string]*k3dRawItem{}, start: time.Now().Add(-30 * time.Minute).Truncate(time.Second).UnixMilli()}
	for _, o := range base {
		it := p.item(o)
		p.items[k8sUID(&it)] = &it
		j.add(k8sNewEntry{k8sEntry{T: p.start, Op: jBase, UID: k8sUID(&it), Kind: it.Kind, Namespace: it.Metadata.Namespace, Name: it.Metadata.Name, Tone: k3dStateOf(it).Tone}, it.Raw})
	}
	return p
}

func (p *k8stape) item(o map[string]any) k3dRawItem {
	p.t.Helper()
	b, _ := json.Marshal(o)
	it, err := k8sKeepItem(b, "v1", "")
	if err != nil {
		p.t.Fatal(err)
	}
	return it
}

// put is an object seen sec seconds in: new, or changed.
func (p *k8stape) put(sec float64, o map[string]any, by string) k8sEntry {
	p.t.Helper()
	it := p.item(o)
	uid, at := k8sUID(&it), p.start+int64(sec*1000)
	was := p.items[uid]
	p.items[uid] = &it
	e := k8sEntry{Op: jAdd, UID: uid, Kind: it.Kind, Namespace: it.Metadata.Namespace, Name: it.Metadata.Name, Tone: k3dStateOf(it).Tone}
	if was != nil {
		var ok bool
		if e, ok = k8sChangesOf(was, &it); !ok {
			p.t.Fatalf("%s did not change", it.Metadata.Name)
		}
	}
	e.T, e.By = at, by
	e.ByText = k8sByText(&e, &it)
	return p.j.add(k8sNewEntry{e, it.Raw})[0]
}

func (p *k8stape) gone(sec float64, uid string) k8sEntry {
	was := p.items[uid]
	delete(p.items, uid)
	return p.j.add(k8sNewEntry{k8sEntry{T: p.start + int64(sec*1000), Op: jDel, UID: uid, Kind: was.Kind, Namespace: was.Metadata.Namespace, Name: was.Metadata.Name, WasTone: k3dStateOf(*was).Tone}, nil})[0]
}

func (p *k8stape) line(sec float64, e k8sEntry) k8sEntry {
	e.T = p.start + int64(sec*1000)
	return p.j.add(k8sNewEntry{e, nil})[0]
}

type obj = map[string]any

func tNode(name string, cordoned bool) obj {
	o := obj{"kind": "Node", "metadata": obj{"name": name, "uid": "u-" + name}, "spec": obj{},
		"status": obj{"conditions": []any{obj{"type": "Ready", "status": "True"}}}}
	if cordoned {
		o["spec"] = obj{"unschedulable": true, "taints": []any{obj{"key": "node.kubernetes.io/unschedulable", "effect": "NoSchedule"}}}
	}
	return o
}

func tPod(name, uid, set, node, phase string, restarts int) obj {
	ready := phase == "Running"
	o := obj{"kind": "Pod", "metadata": obj{"name": name, "namespace": "pxc", "uid": uid,
		"ownerReferences": []any{obj{"kind": "StatefulSet", "name": set, "uid": "u-" + set, "controller": true}}},
		"spec": obj{"nodeName": node}, "status": obj{"phase": phase}}
	if node != "" {
		o["status"].(obj)["containerStatuses"] = []any{obj{"name": "db", "ready": ready, "restartCount": restarts, "state": obj{"running": obj{}}}}
	} else {
		o["status"].(obj)["conditions"] = []any{obj{"type": "PodScheduled", "status": "False", "reason": "Unschedulable", "message": "0/3 nodes are available"}}
	}
	return o
}

func tSet(name string, ready, replicas, gen int, image string) obj {
	return obj{"kind": "StatefulSet", "apiVersion": "apps/v1", "metadata": obj{"name": name, "namespace": "pxc", "uid": "u-" + name, "generation": gen},
		"spec":   obj{"replicas": replicas, "template": obj{"spec": obj{"containers": []any{obj{"name": "db", "image": image}}}}},
		"status": obj{"readyReplicas": ready, "availableReplicas": ready, "replicas": replicas, "observedGeneration": gen}}
}

// drained is a cluster whose node-c is drained at 100 s and a backup made at 300 s.
func drained(t *testing.T) (*k8stape, map[string]k8sEntry) {
	other := tPod("web-0", "u-web-0", "web", "node-a", "Running", 0)
	p := newK8sTape(t, tNode("node-a", false), tNode("node-c", false), tSet("c1-pxc", 3, 3, 1, "pxc:8.0"), tSet("web", 1, 1, 1, "web:1"),
		tPod("c1-pxc-0", "u-p0", "c1-pxc", "node-a", "Running", 0), tPod("c1-pxc-2", "u-p2", "c1-pxc", "node-c", "Running", 0),
		tPod("c1-haproxy-2", "u-h2", "c1-haproxy", "node-c", "Running", 0), other)
	at := map[string]k8sEntry{}
	at["cordon"] = p.put(100, tNode("node-c", true), "kubectl-cordon")
	at["gone"] = p.gone(101, "u-p2")
	p.gone(101, "u-h2")
	at["again"] = p.put(102, tPod("c1-pxc-2", "u-p2b", "c1-pxc", "", "Pending", 0), "k3s")
	at["short"] = p.put(102, tSet("c1-pxc", 2, 3, 1, "pxc:8.0"), "k3s")
	other["metadata"].(obj)["labels"] = obj{"x": "y"}
	p.put(103, other, "kubectl-edit")
	for i := 0; i < 34; i++ {
		p.line(110+float64(i), k8sEntry{Op: jEvent, UID: "u-p2b", Kind: "Pod", Name: "c1-pxc-2", Namespace: "pxc", Quiet: true,
			Event: &k8sEvent{UID: "ev", Type: "Warning", Reason: "FailedScheduling", Message: "no", Count: i + 2, ObjUID: "u-p2b"}})
	}
	p.put(300, obj{"kind": "PerconaXtraDBClusterBackup", "apiVersion": "pxc.percona.com/v1", "metadata": obj{"name": "b1", "namespace": "pxc", "uid": "u-b1"}, "status": obj{"state": "Starting"}}, "percona-xtradb-cluster-operator")
	p.put(302, obj{"kind": "Job", "metadata": obj{"name": "xb-b1", "namespace": "pxc", "uid": "u-xb"}, "status": obj{"active": 1}}, "percona-xtradb-cluster-operator")
	return p, at
}

func TestK8sDiff(t *testing.T) {
	var a, b []string
	for i := 0; i < 40; i++ {
		a = append(a, fmt.Sprintf("line %d", i))
	}
	b = append(b, a...)
	b[20] = "changed"
	b = append(b[:30], append([]string{"new"}, b[30:]...)...)
	d, cut := k8sDiff(strings.Join(a, "\n")+"\n", strings.Join(b, "\n")+"\n")
	var got []string
	for _, l := range d {
		got = append(got, fmt.Sprintf("%s%d", l.Op, l.N))
	}
	want := []string{"fold17", " 18", " 19", " 20", "-21", "+21", " 22", " 23", " 24", "fold3", " 28", " 29", " 30", "+31", " 32", " 33", " 34", "fold7"}
	if cut || !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
	if d, _ := k8sDiff("", "a\nb\n"); len(d) != 2 || d[0].Op != "+" {
		t.Errorf("a new object: %v", d)
	}
	if d, _ := k8sDiff("a\n", "a\n"); len(d) != 1 || d[0].Op != " " {
		t.Errorf("the same: %v", d)
	}
}

func TestK8sByText(t *testing.T) {
	sts := &k3dRawItem{}
	json.Unmarshal([]byte(`{"kind":"Pod","metadata":{"ownerReferences":[{"kind":"StatefulSet","name":"x","controller":true}]}}`), sts)
	cnpg := &k3dRawItem{}
	json.Unmarshal([]byte(`{"kind":"Pod","metadata":{"labels":{"cnpg.io/cluster":"c"}}}`), cnpg)
	for _, c := range []struct {
		e    k8sEntry
		it   *k3dRawItem
		want string
	}{
		{k8sEntry{Op: jAdd, Kind: "Pod", By: "kube-controller-manager"}, sts, "the StatefulSet controller"},
		{k8sEntry{Op: jMod, Kind: "PodDisruptionBudget", By: "kube-controller-manager"}, nil, "the disruption controller"},
		{k8sEntry{Op: jMod, Kind: "Pod", By: "k3s"}, nil, "the kubelet"},
		{k8sEntry{Op: jMod, Kind: "Pod", By: "k3s", Spec: true}, nil, "Kubernetes"},
		{k8sEntry{Op: jAdd, Kind: "Pod", By: "k3s"}, sts, "Kubernetes"},
		{k8sEntry{Op: jMod, Kind: "StatefulSet", By: "percona-xtradb-cluster-operator"}, nil, "the PXC operator"},
		{k8sEntry{Op: jAdd, Kind: "Pod", By: "manager"}, cnpg, "the CloudNativePG operator"},
		{k8sEntry{Op: jMod, Kind: "Node", By: "kubectl-edit"}, nil, "kubectl"},
		{k8sEntry{Op: jMod, Kind: "Node", By: "k3s-supervisor@k3d-x-server-0"}, nil, "K3s"},
		{k8sEntry{Op: jDel, Kind: "Pod"}, nil, ""},
		{k8sEntry{Op: jEvent, Kind: "Pod", Event: &k8sEvent{Source: "default-scheduler"}}, nil, "the scheduler"},
		{k8sEntry{Op: jMod, Kind: "Pod", By: "something-odd"}, nil, "something-odd"},
	} {
		if got := k8sByText(&c.e, c.it); got != c.want {
			t.Errorf("%s %s by %q: %q, want %q", c.e.Op, c.e.Kind, c.e.By, got, c.want)
		}
	}
	// The names real clusters write: none may come out as an unknown word.
	for _, name := range []string{"pxc-drained", "psmdb-ready", "cnpg-ready"} {
		m, _ := k8sFixture(t, name)
		for i := range m.Items {
			it := &m.Items[i]
			var d struct {
				Metadata struct{ ManagedFields []struct{ Manager string } }
			}
			json.Unmarshal(it.Raw, &d)
			for _, f := range d.Metadata.ManagedFields {
				e := k8sEntry{Op: jMod, Kind: it.Kind, By: f.Manager}
				if got := k8sByText(&e, it); got == "" || (got == f.Manager && got != "kubectl") || got == "an operator" {
					t.Errorf("%s: %s %s written by %q reads %q", name, it.Kind, it.Metadata.Name, f.Manager, got)
				}
			}
		}
	}
}

func TestK8sExplain(t *testing.T) {
	p, at := drained(t)
	v, err := k8sExplain(p.j, at["cordon"].Seq)
	if err != nil {
		t.Fatal(err)
	}
	if v.ByText != "kubectl" || v.ChangesBefore != 0 || len(v.Wrote) == 0 || v.Before == "" || v.After == "" {
		t.Errorf("cordon: %+v", v)
	}
	plus := ""
	for _, l := range v.Diff {
		if l.Op == "+" {
			plus += l.Text + "\n"
		}
	}
	if !strings.Contains(plus, "unschedulable: true") {
		t.Errorf("diff misses the cordon:\n%s", plus)
	}
	var said []string
	for _, f := range v.Followed {
		said = append(said, fmt.Sprintf("%d %s | %s", f.After, f.Text, f.Relation))
	}
	all := strings.Join(said, "\n")
	for _, w := range []string{"1000 Pod c1-pxc-2 deleted | runs on it", "2000 StatefulSet c1-pxc: Ready 3/3 → 2/3 | owns Pod c1-pxc-2"} {
		if !strings.Contains(all, w) {
			t.Errorf("followed misses %q:\n%s", w, all)
		}
	}
	if strings.Contains(all, "web-0") {
		t.Errorf("a pod on another node is not related:\n%s", all)
	}
	v, _ = k8sExplain(p.j, at["gone"].Seq)
	if v.After != "" || v.Before == "" || len(v.Diff) == 0 || v.Diff[0].Op != "-" {
		t.Errorf("deleted: before %d after %d", len(v.Before), len(v.After))
	}
	if len(v.Followed) == 0 || v.Followed[0].Relation != "in its place" {
		t.Errorf("the pod made again: %+v", v.Followed)
	}
	if _, err := k8sExplain(p.j, 99999); err == nil {
		t.Error("an unknown line was explained")
	}
}

func TestK8sHistory(t *testing.T) {
	p := newK8sTape(t, tPod("a-0", "u1", "a", "n", "Running", 0), tSet("a", 1, 1, 4, "x:1"))
	p.put(10, tPod("a-0", "u1", "a", "n", "Running", 2), "kubelet")
	s := tSet("a", 1, 2, 5, "x:1")
	s["status"].(obj)["observedGeneration"] = 4
	p.put(11, s, "kubectl")
	p.gone(20, "u1")
	p.put(21, tPod("a-0", "u2", "a", "n", "Running", 0), "kubelet")
	h := k8sHistoryOf(p.j, "u1")
	if h == nil || h.Name != "a-0" || len(h.Moments) != 2 || h.Deleted != p.start+20000 || h.First != p.start {
		t.Fatalf("history: %+v", h)
	}
	if want := []k8sRestarts{{p.start, 0}, {p.start + 10000, 2}}; !reflect.DeepEqual(h.Restarts, want) {
		t.Errorf("restarts %v", h.Restarts)
	}
	if len(h.Others) != 1 || h.Others[0].UID != "u2" || h.Others[0].Deleted != 0 {
		t.Errorf("others %+v", h.Others)
	}
	if g := k8sHistoryOf(p.j, "u-a").Generations; len(g) != 2 || g[1].Generation != 5 || g[1].Observed != 4 {
		t.Errorf("generations %+v", g)
	}
	if k8sHistoryOf(p.j, "nobody") != nil {
		t.Error("an object nobody saw has a history")
	}
}

func TestK8sTimelineAndAway(t *testing.T) {
	p, _ := drained(t)
	v := k8sTimelineOf(p.j, "", "", 0, 0, 50)
	var said []string
	for _, b := range v.Bursts {
		said = append(said, b.Text)
	}
	if want := []string{"node-c drained: 6 changes in 3 s", "backup started"}; !reflect.DeepEqual(said, want) {
		t.Errorf("bursts %q, want %q", said, want)
	}
	if v.Quiet.N != 34 || v.Quiet.Text != "34 scheduling retries" {
		t.Errorf("quiet %+v", v.Quiet)
	}
	add, mod, del, tone := 0, 0, 0, 0
	for _, b := range v.Buckets {
		add, mod, del, tone = add+b.Add, mod+b.Mod, del+b.Del, tone+b.Tone
	}
	if len(v.Buckets) != 50 || add != 3 || mod != 3 || del != 2 || tone != 2 {
		t.Errorf("buckets: %d, add %d mod %d del %d tone %d", len(v.Buckets), add, mod, del, tone)
	}
	w := k8sAwayOf(p.j, p.start+50000)
	if w.Text != "1 node drained, 2 pods deleted, 1 pod cannot be placed, 1 backup started" || w.First == nil || w.First.Name != "node-c" || w.Partial {
		t.Errorf("away: %q %+v", w.Text, w.First)
	}
	if w := k8sAwayOf(p.j, p.start+400000); w.N != 0 || w.Text != "" || w.First != nil {
		t.Errorf("nothing happened: %+v", w)
	}
	if w := k8sAwayOf(p.j, p.start-1000); !w.Partial {
		t.Error("the recording starts later and it does not say so")
	}
	// Operations the board recognised are added once, never twice.
	b := k8sWithOperations(v.Bursts, []k8sOperation{{Kind: "drain", Title: "Draining node-c", Since: p.start + 101000, UID: "u-node-c", Seen: true},
		{Kind: "certificate", Title: "Certificate renewed", Since: p.start + 101000, UID: "u-c1-pxc", Seen: false}}, p.j.all(), p.start, p.start+400000)
	if len(b) != 3 || b[1].Text != "looks like: Certificate renewed" || b[1].N != 1 {
		t.Errorf("with operations: %+v", b)
	}
}

// All kept recordings together have a limit: over it nothing is kept and nothing is left behind.
func TestK8sKeptRoom(t *testing.T) {
	a, _, _ := k8sTimeApp(t)
	p, _ := drained(t)
	_, live := k8sRunning(t, a, p, "live:7/f1")
	k, err := a.k8sKeepWindow(live, p.j, 0, 0, "", "ana")
	if err != nil {
		t.Fatal(err)
	}
	was := k8sKeptMax
	defer func() { k8sKeptMax = was }()
	for _, most := range []int64{k.SizeBytes, k.SizeBytes + 10} {
		k8sKeptMax = most
		var full k8sKeptFull
		if _, err := a.k8sKeepWindow(live, p.j, 0, 0, "one more", "ana"); !errors.As(err, &full) || !strings.Contains(err.Error(), "Delete one") {
			t.Errorf("no room: %v", err)
		}
		if list, _ := a.store.K8sRecordings(); len(list) != 1 {
			t.Errorf("%d recordings", len(list))
		}
		if _, err := os.Stat(k8sKeptDir(2)); !os.IsNotExist(err) {
			t.Error("its folder was left behind")
		}
	}
}

func TestK8sOneStretchForAMoment(t *testing.T) {
	got := k8sOneStretch([]k8sStretch{
		{From: 1000, To: 1000, N: 1, Kind: "cordon", Text: "n cordoned", Tone: toneWarn, UID: "n", Seq: 4},
		{From: 1000, To: 6000, N: 18, Kind: "burst", Text: "18 Pods changed: 18 changes in 5 s", Seq: 5},
		{From: 9000, To: 9000, N: 1, Kind: "scale", Text: "s scaled 3 → 5", UID: "s", Seq: 30},
		{From: 9000, To: 12000, N: 4, Kind: "rolling", Text: "s: rolling update", UID: "s", Seq: 30},
		{From: 9000, To: 9000, N: 1, Kind: "backup", Text: "backup started", UID: "b", Seq: 31},
	})
	var said []string
	for _, b := range got {
		said = append(said, b.Text)
	}
	if want := []string{"n cordoned; 18 changes in 5 s", "s scaled 3 → 5, rolling update", "backup started"}; !reflect.DeepEqual(said, want) {
		t.Errorf("got %q, want %q", said, want)
	}
	if got[0].To != 6000 || got[0].N != 18 || got[0].Seq != 4 || got[1].To != 12000 {
		t.Errorf("%+v", got)
	}
}

func TestK8sBurstNames(t *testing.T) {
	cr := func(state string) obj {
		return obj{"kind": "PerconaXtraDBCluster", "apiVersion": "pxc.percona.com/v1", "metadata": obj{"name": "c1", "namespace": "pxc", "uid": "u-c1"}, "status": obj{"state": state}}
	}
	bk := func(state string) obj {
		return obj{"kind": "PerconaXtraDBClusterBackup", "apiVersion": "pxc.percona.com/v1", "metadata": obj{"name": "b1", "namespace": "pxc", "uid": "u-b1"}, "status": obj{"state": state}}
	}
	p := newK8sTape(t, tNode("n", false), tSet("s", 3, 3, 1, "x:1"), tPod("s-0", "u-s0", "s", "n", "Running", 0), bk("Running"))
	p.put(10, tSet("s", 3, 5, 2, "x:1"), "kubectl")
	p.put(60, tSet("s", 3, 5, 3, "x:2"), "kubectl")
	p.gone(65, "u-s0")
	p.put(66, tPod("s-0", "u-s1", "s", "n", "Running", 0), "k3s")
	p.put(100, tPod("s-0", "u-s1", "s", "n", "Running", 1), "k3s")
	p.put(120, tPod("s-0", "u-s1", "s", "n", "Running", 3), "k3s")
	p.put(200, bk("Succeeded"), "pxc-operator")
	p.put(250, tNode("n", true), "kubectl")
	p.put(280, tNode("n", false), "kubectl")
	p.put(300, cr("initializing"), "kubectl")
	p.line(400, k8sEntry{Op: jMod, UID: "u-c1", Kind: "PerconaXtraDBCluster", Name: "c1", Namespace: "pxc", Changes: []k8sChange{{Key: "Writer", From: "c1-pxc-0", To: "c1-pxc-1"}}})
	for i := 0; i < 9; i++ {
		p.put(500+float64(i), obj{"kind": "ConfigMap", "metadata": obj{"name": fmt.Sprint("m", i), "namespace": "x", "uid": fmt.Sprint("m", i)}}, "helm")
	}
	var said []string
	for _, b := range k8sBurstsOf(p.j, p.j.all(), p.start) {
		said = append(said, b.Text)
	}
	want := []string{"s scaled 3 → 5", "s: rolling update", "s-0 restarted 3 times", "backup finished", "n cordoned: no new pods go there", "n takes new pods again",
		"c1 created", "c1: writes moved to c1-pxc-1", "9 ConfigMaps created: 9 changes in 8 s"}
	if !reflect.DeepEqual(said, want) {
		t.Errorf("got  %q\nwant %q", said, want)
	}
}

func TestK8sJournalMarks(t *testing.T) {
	p, at := drained(t)
	// Written later about an earlier moment, as the watcher does.
	mark := p.line(400, k8sEntry{Op: jBookmark, Until: at["cordon"].T, Text: "drain began"})
	p.line(401, k8sEntry{Op: jNote, Until: p.start + 5000, Text: "too early for the copy"})
	p.line(402, k8sEntry{Op: jGap, Until: p.start + 410000, Text: "not watched"})
	held := p.j.all()
	if err := p.j.remove(at["gone"].Seq); err != errK8sNotAWrite {
		t.Errorf("a change was deleted: %v", err)
	}
	dir := filepath.Join(t.TempDir(), "kept")
	if err := p.j.copyTo(dir, p.start+90000, p.start+406000); err != nil {
		t.Fatal(err)
	}
	k, err := openK8sJournal(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer k.close()
	from, to := k.span()
	if from != p.start+90000 || to != p.start+402000 {
		t.Errorf("span %d..%d", from-p.start, to-p.start)
	}
	var marks []k8sEntry
	for _, e := range k.all() {
		if e.saysMoment() {
			marks = append(marks, e)
		}
		if e.Op == jGap && e.Until != p.start+406000 {
			t.Errorf("the gap goes on past the copy: %+v", e)
		}
	}
	if len(marks) != 1 || marks[0].T != at["cordon"].T || marks[0].Until != 0 || marks[0].Text != "drain began" {
		t.Errorf("marks in the copy: %+v", marks)
	}
	// The gap is still there when the cut falls inside it.
	late := filepath.Join(t.TempDir(), "late")
	if err := p.j.copyTo(late, p.start+405000, 0); err != nil {
		t.Fatal(err)
	}
	if l, err := openK8sJournal(late, true); err != nil {
		t.Fatal(err)
	} else {
		if g := k8sTimelineOf(l, "", "", 0, 0, 5).Gaps; len(g) != 1 || g[0].From != p.start+405000 {
			t.Errorf("gaps after the cut: %+v", g)
		}
		l.close()
	}
	// A note on a kept recording goes to its moment and the board there is the same as before.
	was := len(k.moment(p.start + 101500).Items)
	n, err := k.insert(k8sEntry{Op: jNote, UID: "u-p2b", Kind: "Pod", Name: "c1-pxc-2", T: p.start + 102000, Text: "look here"})
	if err != nil || n.T != p.start+102000 {
		t.Fatalf("insert: %+v %v", n, err)
	}
	if it := k.itemAt("u-p2b", p.start+103000); it == nil {
		t.Error("a note hides the object it is about")
	}
	again, err := openK8sJournal(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer again.close()
	if len(again.all()) != len(k.all()) || len(again.moment(p.start+101500).Items) != was {
		t.Error("the file does not hold what the journal does")
	}
	for i, l := 1, again.all(); i < len(l); i++ {
		if l[i].T < l[i-1].T {
			t.Fatal("time runs backwards")
		}
	}
	if err := k.remove(n.Seq); err != nil {
		t.Error(err)
	}
	// Live: gone from the list, and what was handed out before stays whole.
	if err := p.j.remove(mark.Seq); err != nil {
		t.Fatal(err)
	}
	if held[len(held)-3].Text != "drain began" || len(p.j.all()) != len(held)-1 {
		t.Error("the deletion changed a list already handed out")
	}
	p.line(420, k8sEntry{Op: jBookmark, Text: "after"})
	r, err := openK8sJournal(p.j.dir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer r.close()
	if l := r.all(); len(l) != len(held) || l[len(l)-1].Text != "after" {
		t.Error("writing goes on in the wrong file after a deletion")
	}
}

func TestK8sCompare(t *testing.T) {
	p, at := drained(t)
	c := k8sCompare(p.j.moment(at["cordon"].T-1), p.j.moment(at["short"].T))
	state := map[string]string{}
	for _, o := range c.Objects {
		state[o.Kind+" "+o.Name] = o.State
		if o.Name == "c1-pxc-2" && !o.Recreated {
			t.Error("the pod is another one of the same name")
		}
		if o.Name == "c1-pxc" && (len(o.Changes) == 0 || o.Changes[0].From != "3/3" || o.Changes[0].To != "2/3" || o.WasTone != toneOK) {
			t.Errorf("c1-pxc: %+v", o)
		}
	}
	for k, want := range map[string]string{"Node node-c": "changed", "Node node-a": "same", "Pod c1-pxc-2": "changed", "Pod c1-haproxy-2": "gone", "StatefulSet c1-pxc": "changed"} {
		if state[k] != want {
			t.Errorf("%s is %q, want %q", k, state[k], want)
		}
	}
	if len(c.Entries) != c.Counts["changed"]+c.Counts["added"]+c.Counts["gone"] || c.Entries[0].Seq != 1 {
		t.Errorf("entries %d, counts %v", len(c.Entries), c.Counts)
	}
	// A cluster against itself, and two installations of the same thing.
	a, _ := k8sFixture(t, "pxc-drained")
	b, _ := k8sFixture(t, "pxc-drained")
	if c := k8sCompare(a, b); c.Counts["same"] != len(a.Items) || len(c.Entries) != 0 {
		t.Errorf("the same cluster differs: %v", c.Counts)
	}
	b, _ = k8sFixture(t, "psmdb-ready")
	c = k8sCompare(a, b)
	if c.Counts["added"] == 0 || c.Counts["gone"] == 0 || c.Counts["same"] == 0 {
		t.Errorf("two clusters: %v", c.Counts)
	}
	for _, e := range c.Entries {
		for _, ch := range e.Changes {
			if ch.Key == "Pod IP" || ch.Key == "Cluster IP" {
				t.Errorf("%s: %+v is no difference between two clusters", e.Name, ch)
			}
		}
	}
}

// A capture has every kind of the API server and no Secrets: neither went nor appeared.
func TestK8sCompareCaptureWithLive(t *testing.T) {
	it := func(api, kind, name string) k3dRawItem {
		return k8sFrom(t, map[string]any{"apiVersion": api, "kind": kind, "metadata": map[string]any{"name": name, "namespace": "x", "uid": kind + name}})
	}
	capture := &k8sMoment{At: time.Unix(1000, 0), Items: []k3dRawItem{it("v1", "ServiceAccount", "sa"), it("v1", "ConfigMap", "c"), it("batch/v1", "Job", "old"), it("pxc.percona.com/v1", "PerconaXtraDBClusterBackup", "b")}}
	live := &k8sMoment{At: time.Unix(2000, 0), Items: []k3dRawItem{it("v1", "Secret", "s"), it("v1", "ConfigMap", "c"), it("v1", "Service", "new")}}
	c := k8sCompare(capture, live)
	c.leaveOut(k8sKindsHeld(capture, live))
	if strings.Join(c.LeftOut, ",") != "Secret,ServiceAccount" || c.Counts["added"] != 1 || c.Counts["gone"] != 2 || c.Counts["same"] != 1 || len(c.Entries) != 3 || c.Entries[2].Seq != 3 {
		t.Errorf("left out %v, counts %v, %d entries", c.LeftOut, c.Counts, len(c.Entries))
	}
}

// k8sTimeApp is an App with its own data folder and a user.
func k8sTimeApp(t *testing.T) (*App, User, func(method, url, body string, h func(*App, http.ResponseWriter, *http.Request), out any, path ...string) (int, string)) {
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "x.db"))
	a := newTestApp(t)
	u, err := a.store.CreateUser("ana")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		k8sKeptOpen.Lock()
		defer k8sKeptOpen.Unlock()
		for d, j := range k8sKeptOpen.m {
			j.close()
			delete(k8sKeptOpen.m, d)
		}
	})
	return a, u, func(method, url, body string, h func(*App, http.ResponseWriter, *http.Request), out any, path ...string) (int, string) {
		t.Helper()
		r := caseAs(httptest.NewRequest(method, url, strings.NewReader(body)), u)
		for i := 0; i+1 < len(path); i += 2 {
			r.SetPathValue(path[i], path[i+1])
		}
		w := httptest.NewRecorder()
		h(a, w, r)
		if out != nil && w.Code < 300 {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatalf("%s: %v in %s", url, err, w.Body.String())
			}
		}
		return w.Code, w.Body.String()
	}
}

func upload(t *testing.T, a *App, u User, data []byte) (int, k8sKept, string) {
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	f, _ := mw.CreateFormFile("file", "x.k8srec.tar.gz")
	f.Write(data)
	mw.Close()
	r := caseAs(httptest.NewRequest("POST", "/", &b), u)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	a.handleK8sRecordingImport(w, r)
	var k k8sKept
	json.Unmarshal(w.Body.Bytes(), &k)
	return w.Code, k, w.Body.String()
}

// k8sRunning puts a watcher over the tape in place of one that follows a cluster.
func k8sRunning(t *testing.T, a *App, p *k8stape, id string) (*k8sWatcher, *k8sSource) {
	first := make(chan struct{})
	close(first)
	target := k8sWatchTarget{ID: id, Label: "lab · c1"}
	w := &k8sWatcher{a: a, t: target, j: p.j, first: first, viewers: map[int64]*k8sViewer{}}
	k8sWatchers.Lock()
	k8sWatchers.m[id] = w
	k8sWatchers.Unlock()
	t.Cleanup(func() {
		k8sWatchers.Lock()
		delete(k8sWatchers.m, id)
		k8sWatchers.Unlock()
	})
	return w, &k8sSource{ID: id, Kind: "live", Label: target.Label, a: a, target: &target}
}

func TestK8sKeptRecordings(t *testing.T) {
	a, u, call := k8sTimeApp(t)
	p, at := drained(t)
	w, live := k8sRunning(t, a, p, "live:7/f1")
	v := &k8sViewer{ID: 1, ch: make(chan []byte, 10)}
	w.viewers[1] = v

	// Live: a bookmark and a capture reach viewers, a deletion too.
	bm := w.mark(k8sEntry{T: at["cordon"].T, Op: jBookmark, Text: "drain began"})
	if bm.moment() != at["cordon"].T || !strings.Contains(string(<-v.ch), "drain began") {
		t.Errorf("bookmark: %+v", bm)
	}
	a.k8sMarkCapture(k8sDump{ID: 12, StackID: 7, FrameID: "f1", CapturedAt: time.Now().UTC().Format(time.RFC3339)})
	if msg := string(<-v.ch); !strings.Contains(msg, `"ref":"dump:12"`) || !strings.Contains(msg, `"op":"mark"`) {
		t.Errorf("capture: %s", msg)
	}
	extra := w.mark(k8sEntry{Op: jNote, Text: "oops"})
	<-v.ch
	if err := w.unmark(extra.Seq); err != nil || !strings.Contains(string(<-v.ch), fmt.Sprintf(`"dropped":[%d]`, extra.Seq)) {
		t.Errorf("unmark: %v", err)
	}

	k, err := a.k8sKeepWindow(live, p.j, p.start+50000, 0, "  The drain ", "ana")
	if err != nil {
		t.Fatal(err)
	}
	if k.Name != "The drain" || k.Src != "rec:1" || k.Bookmarks != 1 || k.Entries == 0 || k.From != p.start+50000 || k.SizeBytes == 0 {
		t.Errorf("kept: %+v", k)
	}
	if _, err := a.k8sKeepWindow(live, p.j, 1000, 2000, "", "ana"); err == nil {
		t.Error("a window that is gone was kept")
	}
	q := "/x?src=rec:1"

	// It is a source: board, bookmark, note, delete.
	var b k8sBoard
	if code, body := call("GET", q+fmt.Sprintf("&at=%d", at["short"].T), "", (*App).handleK8sBoard, &b); code != 200 || len(b.Objects) != 7 {
		t.Fatalf("board: %d %d objects %.200s", code, len(b.Objects), body)
	}
	var note k8sEntry
	if code, body := call("POST", q, fmt.Sprintf(`{"uid":"u-p2b","at":%d,"text":"cannot be placed"}`, at["short"].T), (*App).handleK8sNote, &note); code != 201 || note.Name != "c1-pxc-2" || note.By != "ana" || note.T != at["short"].T {
		t.Fatalf("note: %d %s", code, body)
	}
	if got, _ := a.store.K8sRecording(1); got.Bookmarks != 2 {
		t.Errorf("%d bookmarks", got.Bookmarks)
	}
	if code, _ := call("POST", q, `{"text":" "}`, (*App).handleK8sBookmark, nil); code != 400 {
		t.Errorf("an empty bookmark: %d", code)
	}
	if code, _ := call("POST", q, `{"at":5,"text":"x"}`, (*App).handleK8sBookmark, nil); code != 409 {
		t.Errorf("a bookmark before the recording: %d", code)
	}
	if code, _ := call("DELETE", q+fmt.Sprintf("&seq=%d", at["short"].Seq), "", (*App).handleK8sEntryDelete, nil); code != 409 {
		t.Errorf("a change was deleted: %d", code)
	}
	if code, _ := call("DELETE", q+fmt.Sprintf("&seq=%d", note.Seq), "", (*App).handleK8sEntryDelete, nil); code != 200 {
		t.Errorf("delete a note: %d", code)
	}
	if code, _ := call("DELETE", q+fmt.Sprintf("&seq=%d", note.Seq), "", (*App).handleK8sEntryDelete, nil); code != 404 {
		t.Errorf("delete it twice: %d", code)
	}
	var ev k8sEntryView
	if code, _ := call("GET", q+fmt.Sprintf("&seq=%d", at["cordon"].Seq), "", (*App).handleK8sEntry, &ev); code != 200 || len(ev.Followed) == 0 || ev.ByText != "kubectl" {
		t.Errorf("entry: %d %+v", code, ev.Entry)
	}
	var tl k8sTimeline
	if code, _ := call("GET", q+"&n=20", "", (*App).handleK8sSummary, &tl); code != 200 || len(tl.Buckets) != 20 || len(tl.Marks) != 2 || len(tl.Bursts) != 2 {
		t.Errorf("summary: %d %+v", code, tl)
	}

	// The journal as a table.
	_, body := call("GET", q, "", (*App).handleK8sEntriesCSV, nil)
	rows, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	if err != nil || len(rows) < 8 || rows[0][0] != "time (UTC)" || !strings.Contains(body, "Ready 3/3 → 2/3") || strings.Contains(body, "FailedScheduling") {
		t.Errorf("csv: %v %s", err, body)
	}

	// Compare two moments of it.
	var cmp struct {
		SameSource bool
		Counts     map[string]int
		Objects    []map[string]any
	}
	if code, body := call("GET", fmt.Sprintf("/x?a=rec:1&aAt=%d&b=rec:1&bAt=0", p.start+60000), "", (*App).handleK8sCompare, &cmp); code != 200 || !cmp.SameSource || cmp.Counts["gone"] != 1 || cmp.Objects[0]["uid"] == "" {
		t.Errorf("compare: %d %.300s", code, body)
	}

	// Out as one file and in again.
	code, file := call("GET", "/x", "", (*App).handleK8sRecordingExport, nil, "rid", "1")
	if code != 200 {
		t.Fatal(code, file)
	}
	code, in, body := upload(t, a, u, []byte(file))
	if code != 201 || in.ID != 2 || in.Name != "The drain" || in.Entries != k.Entries || in.Bookmarks != 1 || in.Label != "lab · c1" {
		t.Fatalf("import: %d %s", code, body)
	}
	var b2 k8sBoard
	call("GET", fmt.Sprintf("/x?src=rec:2&at=%d", at["short"].T), "", (*App).handleK8sBoard, &b2)
	if !reflect.DeepEqual(b.Objects, b2.Objects) {
		t.Error("the board changed on the way")
	}

	var list struct{ Recordings []k8sKept }
	call("PATCH", "/x", `{"name":"Renamed"}`, (*App).handleK8sRecordingRename, nil, "rid", "2")
	call("GET", "/x", "", (*App).handleK8sRecordings, &list)
	if len(list.Recordings) != 2 || list.Recordings[0].Name != "Renamed" {
		t.Errorf("list: %+v", list)
	}
	if code, _ := call("DELETE", "/x", "", (*App).handleK8sRecordingDelete, nil, "rid", "2"); code != 200 {
		t.Error(code)
	}
	if _, err := os.Stat(k8sKeptDir(2)); !os.IsNotExist(err) {
		t.Error("the files are still there")
	}
	if code, _ := call("GET", "/x?src=rec:2", "", (*App).handleK8sBoard, nil); code != 404 {
		t.Errorf("a deleted recording: %d", code)
	}
}

// k8sTar packs files as an export does.
func k8sTar(files map[string]string) []byte {
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for n, s := range files {
		tw.WriteHeader(&tar.Header{Name: n, Size: int64(len(s)), Mode: 0o600, Typeflag: tar.TypeReg})
		io.WriteString(tw, s)
	}
	tw.Close()
	gz.Close()
	return b.Bytes()
}

func TestK8sImportTrustsNothing(t *testing.T) {
	a, u, _ := k8sTimeApp(t)
	var blob bytes.Buffer
	gz := gzip.NewWriter(&blob)
	gz.Write([]byte(`{"kind":"Secret","metadata":{"name":"s","namespace":"n","uid":"u1"},"data":{"root":"aHVudGVyMg=="}}`))
	gz.Close()
	obj := blob.String()
	meta := `{"format":"` + k8sRecordingFormat + `","name":"x"}`
	line := fmt.Sprintf(`{"seq":9,"t":1000,"op":"base","uid":"u1","kind":"Secret","name":"s","off":0,"len":%d}`, len(obj)) + "\n"
	leak := `{"seq":10,"t":1001,"op":"note","text":"password: hunter2"}` + "\n"
	code, k, body := upload(t, a, u, k8sTar(map[string]string{"meta.json": meta, "objects.bin": obj, "journal.jsonl": line + leak}))
	if code != 201 {
		t.Fatal(code, body)
	}
	j, err := k8sOpenKept(k8sKeptDir(k.ID))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := j.raw(j.all()[0])
	all, _ := json.Marshal(j.all())
	if strings.Contains(string(raw), "aHVudGVyMg") || strings.Contains(string(all), "hunter2") {
		t.Errorf("a secret came through: %s %s", raw, all)
	}
	for name, f := range map[string]map[string]string{
		"another file":  {"meta.json": meta, "objects.bin": obj, "journal.jsonl": line, "../../evil": "x"},
		"no journal":    {"meta.json": meta, "objects.bin": obj},
		"other format":  {"meta.json": `{"format":"zip"}`, "objects.bin": obj, "journal.jsonl": line},
		"empty":         {"meta.json": meta, "objects.bin": obj, "journal.jsonl": ""},
		"past the end":  {"meta.json": meta, "objects.bin": "", "journal.jsonl": line},
		"wrong object":  {"meta.json": meta, "objects.bin": obj, "journal.jsonl": strings.Replace(line, `"u1"`, `"u2"`, 1)},
		"unknown op":    {"meta.json": meta, "objects.bin": obj, "journal.jsonl": strings.Replace(line, `"base"`, `"boom"`, 1)},
		"negative":      {"meta.json": meta, "objects.bin": obj, "journal.jsonl": strings.Replace(line, `"off":0`, `"off":-5`, 1)},
		"not json":      {"meta.json": meta, "objects.bin": obj, "journal.jsonl": "hello\n"},
		"event without": {"meta.json": meta, "objects.bin": obj, "journal.jsonl": `{"seq":1,"t":5,"op":"event"}` + "\n"},
	} {
		if code, _, body := upload(t, a, u, k8sTar(f)); code != 400 {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if code, _, _ := upload(t, a, u, []byte("plain text")); code != 400 {
		t.Error("text was imported")
	}
	if dirs, _ := os.ReadDir(filepath.Join(k8sStatesDir(), "kept")); len(dirs) != 1 {
		t.Errorf("%d folders are left of imports that failed", len(dirs)-1)
	}
	if l, _ := a.store.K8sRecordings(); len(l) != 1 {
		t.Errorf("%d rows", len(l))
	}
}

func TestK8sEvidence(t *testing.T) {
	a, u, call := k8sTimeApp(t)
	p, at := drained(t)
	_, live := k8sRunning(t, a, p, "live:7/f1")
	p.line(350, k8sEntry{Op: jMod, UID: "u-p0", Kind: "Pod", Name: "c1-pxc-0", Namespace: "pxc", Tone: toneBad, WasTone: toneOK, Changes: []k8sChange{{Key: "db", From: "Running", To: "CrashLoopBackOff"}}})
	cid, err := a.store.CaseCreate(u.ID, caseRecord{Title: "Outage", Frames: []caseFrame{}, Nodes: []caseNode{}, Items: []caseItem{}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	// A window of a running cluster is kept first.
	sent, _, err := a.k8sSendEvidence(ctx, u, live, k8sEvidenceReq{Investigation: cid, From: p.start + 90000, To: p.start + 360000, Note: "the drain"})
	if err != nil {
		t.Fatal(err)
	}
	if sent.Recording == nil || sent.Recording.Name != "For Outage" || len(sent.Added) != 1 || sent.Link != fmt.Sprintf("#diagnose/k8s?c=rec:1&at=%d", p.start+90000) {
		t.Errorf("sent: %+v", sent)
	}
	// An object, from the recording that is kept: no second one.
	var one k8sEvidenceSent
	if code, body := call("POST", "/x?src=rec:1", fmt.Sprintf(`{"investigation":%d,"uid":"u-p2b","at":%d}`, cid, at["short"].T), (*App).handleK8sEvidence, &one); code != 201 || one.Recording != nil || !strings.HasSuffix(one.Link, "&o=u-p2b") {
		t.Errorf("object: %d %s", code, body)
	}
	if code, _ := call("POST", "/x?src=rec:1", fmt.Sprintf(`{"investigation":%d,"uid":"nobody","at":%d}`, cid, at["short"].T), (*App).handleK8sEvidence, nil); code != 404 {
		t.Errorf("an unknown object: %d", code)
	}
	if _, code, _ := a.k8sSendEvidence(ctx, u, live, k8sEvidenceReq{Investigation: cid, UID: "nobody"}); code != 404 {
		t.Errorf("an unknown object, live: %d", code)
	}
	if _, code, _ := a.k8sSendEvidence(ctx, u, live, k8sEvidenceReq{Investigation: 99}); code != 404 {
		t.Errorf("no investigation: %d", code)
	}
	if l, _ := a.store.K8sRecordings(); len(l) != 1 {
		t.Errorf("%d recordings: one was kept for evidence that was not added", len(l))
	}

	c, _ := a.store.CaseGet(u.ID, cid)
	if len(c.Items) != 2 || len(c.Nodes) != 0 || c.Nodes == nil || c.Frames == nil { // the page maps over them
		t.Fatalf("%d items, nodes %+v", len(c.Items), c.Nodes)
	}
	it := c.Items[0]
	if it.Medium != medK8sStates || !it.Clock.Fixed || it.Window.From != (p.start+90000)/1000 || it.Window.To != (p.start+360000)/1000 || it.Link == nil || it.Link.Kind != "k8s" {
		t.Errorf("item: %+v", it)
	}
	out := caseRead(&c)
	var said []string
	for _, r := range out.Readings {
		if r.At < p.start/1000 || r.At > p.start/1000+400 {
			t.Errorf("%s is off the clock", r.Title)
		}
		said = append(said, r.Level+" "+r.Title)
	}
	all := strings.Join(said, "\n")
	for _, w := range []string{"warn Kubernetes: node-c drained", "info Kubernetes: backup started", "crit Kubernetes: Pod c1-pxc-0 broke"} {
		if !strings.Contains(all, w) {
			t.Errorf("no %q in\n%s", w, all)
		}
	}
	if len(out.NotRead) != 0 {
		t.Errorf("not read: %v", out.NotRead)
	}
	// It outlives the recording.
	a.k8sDropKept(1)
	c.ID, c.UpdatedAt = cid, c.UpdatedAt+"x"
	if len(caseRead(&c).Readings) != len(out.Readings) {
		t.Error("the evidence went with the recording")
	}
}

func TestK8sTimeOnCaptures(t *testing.T) {
	a, _, call := k8sTimeApp(t)
	file := filepath.Join(t.TempDir(), "dump.tar.gz")
	pods := `{"kind":"PodList","apiVersion":"v1","items":[{"metadata":{"name":"p","namespace":"n","uid":"u"},"status":{"phase":"Running"}}]}`
	if err := os.WriteFile(file, k8sTar(map[string]string{"cluster-dump/n/pods.yaml": pods}), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.InsertK8sDump(k8sDump{Cluster: "c", CapturedAt: "2026-12-01T10:00:00Z", Path: file}); err != nil {
		t.Fatal(err)
	}
	if code, body := call("GET", "/x?src=dump:1&seq=1", "", (*App).handleK8sEntry, nil); code != 409 {
		t.Errorf("entry of a capture: %d %s", code, body)
	}
	var tl k8sTimeline
	if code, body := call("GET", "/x?src=dump:1", "", (*App).handleK8sSummary, &tl); code != 200 || tl.Buckets == nil || !strings.Contains(body, `"gaps":[]`) {
		t.Errorf("summary of a capture: %d %s", code, body)
	}
	if code, body := call("GET", "/x?src=dump:1&since=5", "", (*App).handleK8sAway, nil); code != 200 || !strings.Contains(body, `"first":null`) {
		t.Errorf("away: %d %s", code, body)
	}
	// A capture's moment as evidence needs no recording, and links to the capture.
	cid, err := a.store.CaseCreate(1, caseRecord{Title: "x", Frames: []caseFrame{}, Nodes: []caseNode{}, Items: []caseItem{}})
	if err != nil {
		t.Fatal(err)
	}
	var sent k8sEvidenceSent
	if code, body := call("POST", "/x?src=dump:1", fmt.Sprintf(`{"investigation":%d,"uid":"u"}`, cid), (*App).handleK8sEvidence, &sent); code != 201 || sent.Recording != nil || !strings.HasPrefix(sent.Link, "#diagnose/k8s?c=dump:1&at=") {
		t.Errorf("evidence: %d %s", code, body)
	}
}

// A drain that goes on is not over, whatever left the node so far.
func TestK8sDrainGoesOn(t *testing.T) {
	for ended, want := range map[int64]string{0: "n is being drained: 9 changes in 3 s", 5000: "n drained: 9 changes in 3 s"} {
		b := []k8sStretch{{From: 1000, To: 4000, Kind: "drain", UID: "n", Text: "n drained: 9 changes in 3 s"}}
		k8sSaidByOperations(b, []k8sOperation{{Kind: k8sOpDrain, UID: "n", Since: 1000, Ended: ended}})
		if b[0].Text != want {
			t.Errorf("got %q, want %q", b[0].Text, want)
		}
	}
}
