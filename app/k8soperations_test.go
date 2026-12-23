package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// k8sTale tells what happens to a cluster step by step: each change goes through the watcher's own
// comparison, so the journal read back here is the one a recording holds.
type k8sTale struct {
	t *testing.T
	m *k8sMoment
	n int64
}

func k8sTell(t *testing.T, fixture string) *k8sTale {
	m, _ := k8sFixture(t, fixture)
	return &k8sTale{t: t, m: m}
}

// wait lets time pass and starts a new moment.
func (s *k8sTale) wait(d time.Duration) {
	s.m = &k8sMoment{At: s.m.At.Add(d), Source: s.m.Source, Items: s.m.Items, Events: s.m.Events, Recent: s.m.Recent, DB: s.m.DB}
}

func (s *k8sTale) stamp(d time.Duration) string { return s.m.At.Add(d).UTC().Format(time.RFC3339) }

func (s *k8sTale) log(e k8sEntry) {
	s.n++
	e.Seq, e.T = s.n, s.m.At.UnixMilli()
	s.m.Recent = append(s.m.Recent, e)
	s.wait(0)
}

func k8sDoc(t *testing.T, it *k3dRawItem) map[string]any {
	var d map[string]any
	if err := json.Unmarshal(it.Raw, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func k8sFrom(t *testing.T, d map[string]any) k3dRawItem {
	b, _ := json.Marshal(d)
	var it k3dRawItem
	if err := json.Unmarshal(b, &it); err != nil {
		t.Fatal(err)
	}
	return it
}

// set changes values by path ("spec.unschedulable", nil removes) and journals the change.
func (s *k8sTale) set(kind, ns, name string, kv ...any) {
	s.t.Helper()
	was := s.m.find(kind, ns, name)
	if was == nil {
		s.t.Fatalf("no %s %s/%s", kind, ns, name)
	}
	old := *was
	d := k8sDoc(s.t, was)
	for i := 0; i < len(kv); i += 2 {
		at := d
		path := strings.Split(kv[i].(string), "/")
		for _, p := range path[:len(path)-1] {
			next, ok := at[p].(map[string]any)
			if !ok {
				next = map[string]any{}
				at[p] = next
			}
			at = next
		}
		if kv[i+1] == nil {
			delete(at, path[len(path)-1])
		} else {
			at[path[len(path)-1]] = kv[i+1]
		}
	}
	now := k8sFrom(s.t, d)
	items := append([]k3dRawItem(nil), s.m.Items...)
	for i := range items {
		if k8sUID(&items[i]) == k8sUID(&old) {
			items[i] = now
		}
	}
	s.m.Items = items
	if e, ok := k8sChangesOf(&old, &now); ok {
		s.log(e)
	}
	s.wait(0)
}

func (s *k8sTale) add(d map[string]any) {
	it := k8sFrom(s.t, d)
	s.m.Items = append(append([]k3dRawItem(nil), s.m.Items...), it)
	s.log(k8sEntry{Op: jAdd, UID: k8sUID(&it), Kind: it.Kind, Namespace: it.Metadata.Namespace, Name: it.Metadata.Name})
}

func (s *k8sTale) del(kind, ns, name string) {
	it := s.m.find(kind, ns, name)
	if it == nil {
		s.t.Fatalf("no %s %s/%s", kind, ns, name)
	}
	uid := k8sUID(it)
	items := []k3dRawItem{}
	for i := range s.m.Items {
		if k8sUID(&s.m.Items[i]) != uid {
			items = append(items, s.m.Items[i])
		}
	}
	s.m.Items = items
	s.log(k8sEntry{Op: jDel, UID: uid, Kind: kind, Namespace: ns, Name: name})
}

// replacePod is a pod deleted and made again by its controller. node "" leaves it unscheduled.
func (s *k8sTale) replacePod(ns, name, node string, ready bool, labels map[string]any) {
	d := k8sDoc(s.t, s.m.find("Pod", ns, name))
	s.del("Pod", ns, name)
	meta := d["metadata"].(map[string]any)
	meta["uid"], meta["creationTimestamp"] = fmt.Sprintf("%s-again-%d", name, s.n), s.stamp(0)
	delete(meta, "deletionTimestamp")
	for k, v := range labels {
		meta["labels"].(map[string]any)[k] = v
	}
	if node == "" {
		delete(d["spec"].(map[string]any), "nodeName")
	} else {
		d["spec"].(map[string]any)["nodeName"] = node
	}
	d["status"] = k8sPodStatusDoc(ready, node != "", s.stamp(0))
	s.add(d)
}

func k8sPodStatusDoc(ready, placed bool, at string) map[string]any {
	st := map[string]any{"phase": "Pending", "conditions": []any{map[string]any{"type": "Ready", "status": "False", "lastTransitionTime": at}}}
	if placed {
		st["phase"] = "Running"
		st["containerStatuses"] = []any{map[string]any{"name": "pxc", "ready": ready, "state": map[string]any{"running": map[string]any{"startedAt": at}}}}
	}
	if ready {
		st["conditions"] = []any{map[string]any{"type": "Ready", "status": "True", "lastTransitionTime": at}}
	}
	return st
}

func (s *k8sTale) ready(ns, name string, yes bool) {
	s.set("Pod", ns, name, "status", k8sPodStatusDoc(yes, true, s.stamp(0)))
}

// op is the one operation of a kind on an object, and fails the test without it.
func (s *k8sTale) op(kind, name string) k8sOperation {
	s.t.Helper()
	for _, o := range k8sOperationsOf(s.m) {
		if o.Kind == kind && o.Name == name {
			return o
		}
	}
	s.t.Fatalf("no %s of %s in %s", kind, name, k8sOpLines(s.m))
	return k8sOperation{}
}

func (s *k8sTale) none(kind, name string) {
	s.t.Helper()
	for _, o := range k8sOperationsOf(s.m) {
		if o.Kind == kind && (name == "" || o.Name == name) {
			s.t.Errorf("unexpected %s: %s | %s | %s", kind, o.Title, o.Step, o.Wait)
		}
	}
}

func k8sOpLines(m *k8sMoment) string {
	var b strings.Builder
	for _, o := range k8sOperationsOf(m) {
		fmt.Fprintf(&b, "\n  %s %s | %s | %s | %s", o.Kind, o.Name, o.Title, o.Step, o.Wait)
	}
	return b.String()
}

func k8sWant(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s\n got: %s\nwant: %s", what, got, want)
	}
}

// A real drain, blocked by a budget, with no journal: the taint says since when, the kubelet's
// events what left.
func TestK8sOperationDrainFixture(t *testing.T) {
	s := k8sTell(t, "pxc-drained")
	node := "k3d-kpxc-s130-jaime-agent-0"
	op := s.op(k8sOpDrain, node)
	t.Log(k8sOpLines(s.m))
	if !op.Seen || op.Ended != 0 || op.Since != k8sMs("2026-12-22T23:26:40Z") {
		t.Errorf("seen %v ended %d since %d", op.Seen, op.Ended, op.Since)
	}
	k8sWant(t, "step", op.Step, "4 evicted, 3 replaced, 1 not placed, 1 left")
	for _, part := range []string{"spread-0 has no node to go to. kpxc-pxc-1 cannot be evicted: the budget kpxc-pxc allows no disruption while kpxc-pxc-2 is not ready."} {
		if !strings.Contains(op.Wait, part) {
			t.Errorf("wait: %s", op.Wait)
		}
	}
	// The DaemonSet's pod stays by design and is not something left to do.
	for _, st := range op.Steps {
		if strings.HasPrefix(st.Text, "speaker-") {
			t.Error("a DaemonSet's pod is counted")
		}
	}
	// The pod that is not ready is not a rolling update, and the healthy workloads are no operation.
	s.none(k8sOpUpdate, "")
	s.none(k8sOpVersion, "")
	s.none(k8sOpScale, "")
	s.none(k8sOpFailover, "")
	if seen, since := k8sOperationSeen(s.m, "drain", node); !seen || since != op.Since {
		t.Error("the lab's question is not answered")
	}
	if seen, _ := k8sOperationSeen(s.m, "drain", "k3d-kpxc-s130-jaime-agent-1"); seen {
		t.Error("a node nobody drained was seen drained")
	}
}

func TestK8sOperationsQuietClusters(t *testing.T) {
	for _, f := range []string{"psmdb-ready", "cnpg-ready"} {
		m, _ := k8sFixture(t, f)
		if ops := k8sOperationsOf(m); len(ops) != 0 {
			t.Errorf("%s: %s", f, k8sOpLines(m))
		}
	}
	if k8sOperationsOf(nil) != nil || k8sRolesOf(nil) != nil {
		t.Error("nil moment")
	}
}

func TestK8sOperationDrainJournal(t *testing.T) {
	s := k8sTell(t, "psmdb-ready")
	node := "k3d-kpsmdb-s132-jaime-server-0"
	s.wait(time.Hour)
	s.set("Node", "", node, "spec/unschedulable", true)
	op := s.op(k8sOpDrain, node)
	if op.Seen || op.Title != node+" is about to be drained" {
		t.Errorf("only cordoned: %+v", op)
	}
	// A pod whose node the journal knows goes, and comes back elsewhere.
	pod := "percona-server-mongodb-operator-7d4d9b6d5-w7w4x"
	s.log(k8sEntry{Op: jMod, Kind: "Pod", UID: k8sUID(s.m.find("Pod", "default", pod)), Namespace: "default", Name: pod, Changes: []k8sChange{{Key: "Node", To: node}}})
	s.wait(5 * time.Second)
	s.replacePod("default", pod, "node-b", true, nil)
	op = s.op(k8sOpDrain, node)
	if !op.Seen || !strings.HasPrefix(op.Step, "1 evicted, 1 replaced, ") {
		t.Errorf("after an eviction: %+v", op)
	}
	s.wait(time.Minute)
	s.set("Node", "", node, "spec/unschedulable", nil)
	op = s.op(k8sOpDrain, node)
	if op.Ended == 0 || !strings.Contains(op.Title, "takes pods again") {
		t.Errorf("uncordoned: %+v", op)
	}
	s.wait(11 * time.Minute)
	s.none(k8sOpDrain, "")
	if seen, _ := k8sOperationSeen(s.m, "drain", node); !seen {
		t.Error("the journal still knows it")
	}
}

func TestK8sOperationSmartUpdate(t *testing.T) {
	s := k8sTell(t, "psmdb-ready")
	s.wait(time.Hour)
	set := s.m.find("StatefulSet", "default", "kpsmdb-rs0")
	conts := k8sDoc(t, set)["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)["containers"].([]any)
	for _, c := range conts {
		if c.(map[string]any)["name"] == "mongod" {
			c.(map[string]any)["image"] = "percona/percona-server-mongodb:8.0.40-15"
		}
	}
	started := s.m.At.UnixMilli()
	s.set("StatefulSet", "default", "kpsmdb-rs0", "spec/template/spec/containers", conts, "status/updateRevision", "new")
	op := s.op(k8sOpVersion, "kpsmdb-rs0")
	k8sWant(t, "title", op.Title, "kpsmdb-rs0 is being updated from 8.0.32-14 to 8.0.40-15")
	k8sWant(t, "step", op.Step, "pod 1 of 3")
	k8sWant(t, "wait", op.Wait, "Next is kpsmdb-rs0-2.")
	// rs0-0 is the primary: the operator takes it last.
	k8sWant(t, "last", op.Steps[2].Text+": "+op.Steps[2].Note, "kpsmdb-rs0-0: takes the writes, so it goes last")
	if op.Since != started || !op.Seen {
		t.Error("start")
	}
	id := op.ID
	rev := map[string]any{"controller-revision-hash": "new"}
	node := "k3d-kpsmdb-s132-jaime-server-0"
	s.wait(20 * time.Second)
	s.replacePod("default", "kpsmdb-rs0-2", node, false, rev)
	op = s.op(k8sOpVersion, "kpsmdb-rs0")
	k8sWant(t, "waiting", op.Wait, "Waiting: kpsmdb-rs0-2 runs, and its container pxc is not ready yet.")
	s.wait(20 * time.Second)
	s.ready("default", "kpsmdb-rs0-2", true)
	s.wait(20 * time.Second)
	s.replacePod("default", "kpsmdb-rs0-1", "", false, rev)
	s.wait(5 * time.Minute)
	op = s.op(k8sOpVersion, "kpsmdb-rs0")
	k8sWant(t, "stuck", op.Wait, "Stuck for 5 min: kpsmdb-rs0-1 has no node to go to.")
	if !op.Stuck || op.ID != id || op.Step != "pod 2 of 3" {
		t.Errorf("%+v", op)
	}
	s.replacePod("default", "kpsmdb-rs0-1", node, true, rev)
	s.wait(20 * time.Second)
	s.replacePod("default", "kpsmdb-rs0-0", node, true, rev)
	op = s.op(k8sOpVersion, "kpsmdb-rs0")
	k8sWant(t, "ended", op.Title, "kpsmdb-rs0 was updated from 8.0.32-14 to 8.0.40-15")
	if op.Ended == 0 || op.Progress != 100 {
		t.Errorf("%+v", op)
	}
}

// Without a journal, two revisions side by side are enough: what a capture shows.
func TestK8sOperationUpdateFromACapture(t *testing.T) {
	s := k8sTell(t, "pxc-drained")
	s.set("StatefulSet", "default", "kpxc-haproxy", "status/updateRevision", "new", "spec/updateStrategy", map[string]any{"type": "RollingUpdate", "rollingUpdate": map[string]any{"partition": 0}})
	s.replacePod("default", "kpxc-haproxy-2", "node-b", true, map[string]any{"controller-revision-hash": "new"})
	s.m.Recent = nil
	s.wait(0)
	op := s.op(k8sOpUpdate, "kpxc-haproxy")
	k8sWant(t, "wait", op.Wait, "Next is kpxc-haproxy-1.")
	k8sWant(t, "step", op.Step, "pod 2 of 3")
	s.set("StatefulSet", "default", "kpxc-haproxy", "spec/updateStrategy", map[string]any{"type": "RollingUpdate", "rollingUpdate": map[string]any{"partition": 2}})
	op = s.op(k8sOpUpdate, "kpxc-haproxy")
	if !op.Stuck || !strings.HasPrefix(op.Wait, "Held by its partition") {
		t.Errorf("partition: %s", op.Wait)
	}
}

func TestK8sOperationOperatorUpgrade(t *testing.T) {
	s := k8sTell(t, "pxc-drained")
	s.wait(time.Hour)
	name := "percona-xtradb-cluster-operator"
	dep := s.m.find("Deployment", "default", name)
	conts := k8sDoc(t, dep)["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)["containers"].([]any)
	conts[0].(map[string]any)["image"] = "percona/percona-xtradb-cluster-operator:1.21.0"
	s.set("Deployment", "default", name, "spec/template/spec/containers", conts, "metadata/annotations", map[string]any{"deployment.kubernetes.io/revision": "2"})
	rs := k8sDoc(t, s.m.find("ReplicaSet", "default", name+"-5dfbf7b796"))
	meta := rs["metadata"].(map[string]any)
	meta["name"], meta["uid"], meta["annotations"] = name+"-new", "rs-new", map[string]any{"deployment.kubernetes.io/revision": "2"}
	s.add(rs)
	op := s.op(k8sOpVersion, name)
	k8sWant(t, "title", op.Title, "The operator "+name+" is being updated from 1.20.0 to 1.21.0")
	k8sWant(t, "step", op.Step, "0 of 1 new pods ready")
}

func TestK8sOperationScale(t *testing.T) {
	s := k8sTell(t, "pxc-drained")
	s.wait(time.Hour)
	s.set("StatefulSet", "default", "kpxc-haproxy", "spec/replicas", 5)
	op := s.op(k8sOpScale, "kpxc-haproxy")
	k8sWant(t, "title", op.Title, "kpxc-haproxy grows from 3 to 5")
	if len(op.Steps) != 2 || op.Steps[0].Text != "kpxc-haproxy-3" || op.Steps[0].State != "todo" {
		t.Errorf("%+v", op.Steps)
	}
	for _, n := range []string{"3", "4"} {
		d := k8sDoc(t, s.m.find("Pod", "default", "kpxc-haproxy-0"))
		meta := d["metadata"].(map[string]any)
		meta["name"], meta["uid"], meta["creationTimestamp"] = "kpxc-haproxy-"+n, "hap-"+n, s.stamp(0)
		d["status"] = k8sPodStatusDoc(true, true, s.stamp(0))
		s.add(d)
	}
	op = s.op(k8sOpScale, "kpxc-haproxy")
	k8sWant(t, "grown", op.Title, "kpxc-haproxy grew from 3 to 5")
	s.set("StatefulSet", "default", "kpxc-haproxy", "status/readyReplicas", 5, "status/updatedReplicas", 5)
	ended := s.op(k8sOpScale, "kpxc-haproxy").Ended
	s.wait(time.Minute)
	// A pod that is replaced later does not start it again.
	s.set("Pod", "default", "kpxc-haproxy-3", "status", k8sPodStatusDoc(true, false, s.stamp(0)))
	op = s.op(k8sOpScale, "kpxc-haproxy")
	if op.Ended == 0 || op.Ended > ended || op.Step != "2 of 2 new pods ready" {
		t.Errorf("a scale that was over began again: %+v", op)
	}
	s.set("Pod", "default", "kpxc-haproxy-3", "status", k8sPodStatusDoc(true, true, s.stamp(0)))
	s.set("StatefulSet", "default", "kpxc-haproxy", "spec/replicas", 4)
	op = s.op(k8sOpScale, "kpxc-haproxy")
	k8sWant(t, "shrinking", op.Wait, "Waiting for 1 pod to stop.")
	s.del("Pod", "default", "kpxc-haproxy-4")
	op = s.op(k8sOpScale, "kpxc-haproxy")
	if op.Ended == 0 || op.Title != "kpxc-haproxy shrank from 5 to 4" {
		t.Errorf("%+v", op)
	}
}

// A rollout that is over stays over when its pods are scaled or deleted afterwards.
func TestK8sOperationRolloutStaysOver(t *testing.T) {
	s := k8sTell(t, "pxc-drained")
	s.wait(time.Hour)
	pod := func(name, rs string) {
		s.add(map[string]any{"apiVersion": "v1", "kind": "Pod", "spec": map[string]any{"nodeName": "node-b"}, "status": k8sPodStatusDoc(true, true, s.stamp(0)),
			"metadata": map[string]any{"name": name, "namespace": "default", "uid": name, "creationTimestamp": s.stamp(0),
				"ownerReferences": []any{map[string]any{"kind": "ReplicaSet", "name": rs, "uid": rs, "controller": true}}}})
	}
	set := func(name, rev string) {
		s.add(map[string]any{"apiVersion": "apps/v1", "kind": "ReplicaSet", "spec": map[string]any{}, "metadata": map[string]any{"name": name, "namespace": "default", "uid": name,
			"creationTimestamp": s.stamp(0), "annotations": map[string]any{"deployment.kubernetes.io/revision": rev},
			"ownerReferences": []any{map[string]any{"kind": "Deployment", "name": "web", "uid": "web", "controller": true}}}})
	}
	tmpl := func(v string) map[string]any {
		return map[string]any{"spec": map[string]any{"containers": []any{map[string]any{"name": "c", "image": "x", "env": []any{map[string]any{"name": "A", "value": v}}}}}}
	}
	s.add(map[string]any{"apiVersion": "apps/v1", "kind": "Deployment", "spec": map[string]any{"replicas": 2, "template": tmpl("1")}, "status": map[string]any{"replicas": 2, "readyReplicas": 2, "updatedReplicas": 2, "availableReplicas": 2},
		"metadata": map[string]any{"name": "web", "namespace": "default", "uid": "web", "creationTimestamp": s.stamp(0), "annotations": map[string]any{"deployment.kubernetes.io/revision": "1"}}})
	set("web-1", "1")
	pod("web-1-a", "web-1")
	pod("web-1-b", "web-1")
	s.wait(time.Minute)
	s.set("Deployment", "default", "web", "spec/template", tmpl("2"), "metadata/annotations", map[string]any{"deployment.kubernetes.io/revision": "2"}, "status/updatedReplicas", 0)
	set("web-2", "2")
	s.wait(5 * time.Second)
	pod("web-2-a", "web-2")
	s.set("Deployment", "default", "web", "status/updatedReplicas", 1, "status/readyReplicas", 3)
	if op := s.op(k8sOpUpdate, "web"); op.Ended != 0 {
		t.Fatalf("%+v", op)
	}
	pod("web-2-b", "web-2")
	s.set("Deployment", "default", "web", "status/updatedReplicas", 2)
	s.set("Deployment", "default", "web", "status/readyReplicas", 2)
	s.del("Pod", "default", "web-1-a")
	s.wait(4 * time.Second)
	s.del("Pod", "default", "web-1-b")
	op := s.op(k8sOpUpdate, "web")
	ended := op.Ended
	if ended != s.m.At.UnixMilli() || op.Step != "2 pods done" {
		t.Fatalf("%+v", op)
	}
	img := func(from, to string) k8sSeen {
		return k8sSeen{k8sChange{Key: "spec.template.spec.containers[c].image", From: from, To: to}, 1}
	}
	for _, x := range []struct {
		burst    []k8sSeen
		from, to string
	}{{[]k8sSeen{img("a:1", "a:2")}, "a:1", "a:2"}, {[]k8sSeen{img("a:1", "a:2"), img("a:2", "a:3")}, "a:1", "a:3"}, {[]k8sSeen{img("a:1", "a:2"), img("a:2", "a:1")}, "a:2", "a:1"}} {
		if from, to := newK8sOps(s.m).imageChange(&k8sUpdateSet{}, x.burst, nil); from != x.from || to != x.to {
			t.Errorf("from %s to %s, want %s to %s", from, to, x.from, x.to)
		}
	}
	s.wait(time.Minute)
	s.set("Pod", "default", "web-2-a", "metadata/deletionTimestamp", s.stamp(0))
	if op = s.op(k8sOpUpdate, "web"); op.Ended != ended || op.Step != "2 pods done" {
		t.Errorf("a rollout that was over began again: %+v", op)
	}
}

func (s *k8sTale) run(kind, name, state string, spec, status map[string]any) {
	st := map[string]any{"state": state}
	for k, v := range status {
		st[k] = v
	}
	sp := map[string]any{"pxcCluster": "kpxc", "storageName": "s3-main"}
	for k, v := range spec {
		sp[k] = v
	}
	s.add(map[string]any{"apiVersion": "pxc.percona.com/v1", "kind": kind, "spec": sp, "status": st,
		"metadata": map[string]any{"name": name, "namespace": "default", "uid": name, "creationTimestamp": s.stamp(0)}})
}

func (s *k8sTale) job(name, owner, ownerKind, podPhase string) {
	s.add(map[string]any{"apiVersion": "batch/v1", "kind": "Job", "spec": map[string]any{}, "status": map[string]any{"active": 1},
		"metadata": map[string]any{"name": name, "namespace": "default", "uid": name, "creationTimestamp": s.stamp(0), "ownerReferences": []any{map[string]any{"kind": ownerKind, "name": owner, "uid": owner, "controller": true}}}})
	s.add(map[string]any{"apiVersion": "v1", "kind": "Pod", "spec": map[string]any{"nodeName": "node-b"}, "status": map[string]any{"phase": podPhase},
		"metadata": map[string]any{"name": name + "-x", "namespace": "default", "uid": name + "-x", "creationTimestamp": s.stamp(0), "ownerReferences": []any{map[string]any{"kind": "Job", "name": name, "uid": name, "controller": true}}}})
}

func TestK8sOperationBackup(t *testing.T) {
	s := k8sTell(t, "pxc-drained")
	for _, n := range []string{"cron-1", "cron-2"} {
		s.run("PerconaXtraDBClusterBackup", n, "Succeeded", nil, map[string]any{"completed": s.stamp(31 * time.Minute)})
		s.wait(12 * time.Hour)
	}
	s.none(k8sOpBackup, "cron-1") // long over
	s.run("PerconaXtraDBClusterBackup", "cron-3", "Starting", nil, nil)
	op := s.op(k8sOpBackup, "cron-3")
	k8sWant(t, "past", op.Past, "Earlier runs took 31 min.")
	k8sWant(t, "asked", op.Wait, "The operator has not started it yet.")
	s.job("xb-cron-3", "cron-3", "PerconaXtraDBClusterBackup", "Running")
	s.set("PerconaXtraDBClusterBackup", "default", "cron-3", "status/state", "Running")
	s.wait(20 * time.Minute)
	op = s.op(k8sOpBackup, "cron-3")
	k8sWant(t, "title", op.Title, "Backup cron-3 is running")
	k8sWant(t, "step", op.Step, "step 3 of 4")
	k8sWant(t, "copying", op.Wait, "Copying the data to s3-main.")
	if op.Progress != 64 {
		t.Errorf("progress %d", op.Progress)
	}
	// Only one card: the Job is the backup's own.
	n := 0
	for _, o := range k8sOperationsOf(s.m) {
		if o.Kind == k8sOpBackup {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d backups:%s", n, k8sOpLines(s.m))
	}
	// The operator's rolling update waits for it.
	s.set("StatefulSet", "default", "kpxc-pxc", "status/updateRevision", "new")
	if op := s.op(k8sOpUpdate, "kpxc-pxc"); !strings.Contains(op.Wait, "when the backup cron-3 has finished") {
		t.Errorf("update: %s", op.Wait)
	}
	s.set("PerconaXtraDBClusterBackup", "default", "cron-3", "status/state", "Failed", "status/error", "no such bucket")
	op = s.op(k8sOpBackup, "cron-3")
	if !op.Failed || op.Ended == 0 || op.Title != "Backup cron-3 failed" || op.Wait != "No such bucket." || op.Steps[len(op.Steps)-1].State != "failed" {
		t.Errorf("%+v", op)
	}
}

func TestK8sOperationRestore(t *testing.T) {
	s := k8sTell(t, "pxc-drained")
	s.wait(time.Hour)
	s.run("PerconaXtraDBClusterRestore", "back", "Stopping Cluster", nil, nil)
	op := s.op(k8sOpRestore, "back")
	k8sWant(t, "title", op.Title, "kpxc is being restored (back)")
	k8sWant(t, "stopping", op.Wait, "Waiting for the cluster's pods to stop.")
	// The pods it stops are part of it, not a scale of their own.
	s.set("StatefulSet", "default", "kpxc-pxc", "spec/replicas", 0)
	s.none(k8sOpScale, "")
	s.set("PerconaXtraDBClusterRestore", "default", "back", "status/state", "Starting Cluster")
	k8sWant(t, "starting", s.op(k8sOpRestore, "back").Step, "step 4 of 4")
	s.wait(time.Minute)
	s.set("PerconaXtraDBClusterRestore", "default", "back", "status/state", "Succeeded")
	op = s.op(k8sOpRestore, "back")
	k8sWant(t, "done", op.Title, "kpxc was restored (back)")
	if op.Ended != s.m.At.UnixMilli() {
		t.Error("it ended when its state said so")
	}
}

// roles journals what the watcher does after each change.
func (s *k8sTale) roles(was map[string]k8sRole) map[string]k8sRole {
	now := k8sRolesOf(s.m)
	for uid, ch := range k8sRoleChanges(was, now) {
		it := s.m.item(uid)
		if it == nil {
			s.t.Fatalf("a role changed on something that is not there: %s", uid)
		}
		s.log(k8sEntry{Op: jMod, UID: uid, Kind: it.Kind, Namespace: it.Metadata.Namespace, Name: it.Metadata.Name, Changes: ch})
	}
	return now
}

func (s *k8sTale) slice(name string, ready map[string]bool, order ...string) {
	eps := []any{}
	for _, p := range order {
		eps = append(eps, map[string]any{"addresses": []any{"10.0.0.1"}, "conditions": map[string]any{"ready": ready[p]}, "targetRef": map[string]any{"kind": "Pod", "name": p}})
	}
	s.set("EndpointSlice", "default", name, "endpoints", eps)
}

func TestK8sOperationFailover(t *testing.T) {
	s := k8sTell(t, "cnpg-ready")
	s.wait(time.Hour)
	r := s.roles(k8sRolesOf(s.m))
	s.ready("default", "kcnpg-1", false)
	s.slice("kcnpg-rw-7q9r8", nil, "kcnpg-1")
	r = s.roles(r)
	s.wait(4 * time.Second)
	op := s.op(k8sOpFailover, "kcnpg")
	k8sWant(t, "open", op.Title+" | "+op.Wait, "No member of kcnpg takes writes | Writes have had nowhere to go for 4 s.")
	s.set("Cluster", "default", "kcnpg", "status/targetPrimary", "kcnpg-2", "status/targetPrimaryTimestamp", s.stamp(0))
	s.wait(4 * time.Second)
	d := k8sDoc(t, s.m.find("Pod", "default", "kcnpg-2"))["metadata"].(map[string]any)["labels"].(map[string]any)
	d["cnpg.io/instanceRole"], d["role"] = "primary", "primary"
	s.set("Pod", "default", "kcnpg-2", "metadata/labels", d)
	s.slice("kcnpg-rw-7q9r8", map[string]bool{"kcnpg-2": true}, "kcnpg-2")
	s.set("Cluster", "default", "kcnpg", "status/currentPrimary", "kcnpg-2")
	r = s.roles(r)
	op = s.op(k8sOpFailover, "kcnpg")
	k8sWant(t, "moved", op.Title, "The writer of kcnpg moved from kcnpg-1 to kcnpg-2")
	k8sWant(t, "gap", op.Wait, "Writes had nowhere to go for 8 s.")
	if op.GapMs != 8000 || op.Ended == 0 || op.From != "kcnpg-1" || op.To != "kcnpg-2" {
		t.Errorf("%+v", op)
	}
	n := 0
	for _, o := range k8sOperationsOf(s.m) {
		if o.Kind == k8sOpFailover {
			n++
		}
	}
	if n != 1 {
		t.Errorf("one failover, %d cards", n)
	}
	_ = r
}

// CloudNativePG says itself that it is changing its primary, which a capture shows too.
func TestK8sOperationSwitchFromStatus(t *testing.T) {
	s := k8sTell(t, "cnpg-ready")
	s.set("Cluster", "default", "kcnpg", "status/targetPrimary", "kcnpg-3")
	op := s.op(k8sOpFailover, "kcnpg")
	k8sWant(t, "title", op.Title, "The writer of kcnpg moves from kcnpg-1 to kcnpg-3")
	k8sWant(t, "wait", op.Wait, "Waiting for kcnpg-3 to be promoted.")
}

func TestK8sOperationRestartLoop(t *testing.T) {
	s := k8sTell(t, "pxc-broken")
	t.Log(k8sOpLines(s.m))
	ops := map[string]k8sOperation{}
	for _, o := range k8sOperationsOf(s.m) {
		if o.Kind == k8sOpLoop {
			ops[k8sBaseName(o.Name)] = o
		}
	}
	oom, ok := ops["oom"]
	if !ok || !strings.HasPrefix(oom.Wait, "In the last run, c was killed for using more memory than its limit.") && !strings.Contains(oom.Wait, "more memory than its limit") {
		t.Errorf("oom: %+v", oom)
	}
	// One that stops: two restarts seen, then ready for more than two minutes.
	s = k8sTell(t, "psmdb-ready")
	st := func(n int) []any {
		return []any{map[string]any{"name": "mongod", "ready": true, "restartCount": n, "state": map[string]any{"running": map[string]any{}},
			"lastState": map[string]any{"terminated": map[string]any{"exitCode": 14, "reason": "Error", "finishedAt": s.stamp(0)}}}}
	}
	s.wait(time.Hour)
	for n := 1; n <= 2; n++ {
		s.wait(time.Minute)
		s.set("Pod", "default", "kpsmdb-rs0-1", "status/containerStatuses", st(n),
			"status/conditions", []any{map[string]any{"type": "Ready", "status": "True", "lastTransitionTime": s.stamp(0)}})
	}
	op := s.op(k8sOpLoop, "kpsmdb-rs0-1")
	k8sWant(t, "loop", op.Title+" | "+op.Step+" | "+op.Wait, "kpsmdb-rs0-1 keeps restarting | 2 restarts | In the last run, mongod ended with exit code 14. Ready again for 0 s.")
	s.wait(3 * time.Minute)
	if op := s.op(k8sOpLoop, "kpsmdb-rs0-1"); op.Ended == 0 || op.Title != "kpsmdb-rs0-1 stopped restarting" {
		t.Errorf("%+v", op)
	}
	// An hour later it is not ready for a moment: that is not the loop going on.
	s.wait(time.Hour)
	s.set("Pod", "default", "kpsmdb-rs0-1", "status/conditions", []any{map[string]any{"type": "Ready", "status": "False", "lastTransitionTime": s.stamp(0)}})
	for _, o := range k8sOperationsOf(s.m) {
		if o.Kind == k8sOpLoop && o.Name == "kpsmdb-rs0-1" {
			t.Errorf("the loop is told again: %+v", o)
		}
	}
}

func TestK8sOperationResize(t *testing.T) {
	s := k8sTell(t, "pxc-drained")
	s.wait(time.Hour)
	for i := range 3 {
		s.set("PersistentVolumeClaim", "default", fmt.Sprintf("datadir-kpxc-pxc-%d", i), "spec/resources/requests/storage", "10G")
	}
	op := s.op(k8sOpResize, "kpxc-pxc")
	k8sWant(t, "title", op.Title, "The volumes of kpxc-pxc grow from 6G to 10G")
	k8sWant(t, "wait", op.Wait, "datadir-kpxc-pxc-0: asked for, not started.")
	s.set("PersistentVolumeClaim", "default", "datadir-kpxc-pxc-0", "status/conditions", []any{map[string]any{"type": "FileSystemResizePending", "status": "True"}})
	if op := s.op(k8sOpResize, "kpxc-pxc"); !strings.Contains(op.Wait, "the file system on it not yet") {
		t.Error(op.Wait)
	}
	s.wait(time.Minute)
	for i := range 3 {
		s.set("PersistentVolumeClaim", "default", fmt.Sprintf("datadir-kpxc-pxc-%d", i), "status/capacity/storage", "10G")
	}
	op = s.op(k8sOpResize, "kpxc-pxc")
	if op.Ended != s.m.At.UnixMilli() || op.Title != "The volumes of kpxc-pxc grew from 6G to 10G" {
		t.Errorf("%+v", op)
	}
}

func TestK8sOperationCertificate(t *testing.T) {
	s := k8sTell(t, "pxc-drained")
	if s.m.find("Secret", "default", "kpxc-ssl") == nil {
		s.add(map[string]any{"apiVersion": "v1", "kind": "Secret", "type": "kubernetes.io/tls", "data": map[string]any{"tls.crt": "MASK-1"},
			"metadata": map[string]any{"name": "kpxc-ssl", "namespace": "default", "uid": "ssl"}})
	}
	s.none(k8sOpCert, "") // a Secret that appears is not one replaced
	s.wait(time.Hour)
	s.set("Secret", "default", "kpxc-ssl", "data", map[string]any{"tls.crt": "MASK-2"})
	op := s.op(k8sOpCert, "kpxc-ssl")
	if op.Ended != 0 || len(op.Steps) < 4 || op.Steps[1].Note != "not restarted since" {
		t.Fatalf("%+v", op)
	}
	for _, st := range op.Steps[1:] {
		s.replacePod("default", st.Text, "node-b", true, nil)
	}
	if op = s.op(k8sOpCert, "kpxc-ssl"); op.Ended == 0 || op.Progress != 100 {
		t.Errorf("%+v", op)
	}
}

func BenchmarkK8sOperations(b *testing.B) {
	m, _ := k8sFixture(&testing.T{}, "pxc-drained")
	for i := range 20000 {
		it := &m.Items[i%len(m.Items)]
		m.Recent = append(m.Recent, k8sEntry{Seq: int64(i), T: m.At.UnixMilli() - int64(20000-i), Op: jMod, UID: k8sUID(it), Kind: it.Kind, Name: it.Metadata.Name, Changes: []k8sChange{{Key: "Ready", From: "1", To: "2"}}})
	}
	for range b.N {
		m.roles = nil
		k8sOperationsOf(m)
	}
}

// Seen live: an operator settling a new cluster read as growth and as a rolling restart.
func TestK8sOperationNewSet(t *testing.T) {
	s := k8sTell(t, "pxc-coming-up")
	op := s.op(k8sOpStart, "kpxc-pxc")
	k8sWant(t, "title", op.Title, "kpxc-pxc starts for the first time")
	if op.Wait == "" || len(op.Steps) != 3 {
		t.Errorf("%+v", op)
	}
	s.none(k8sOpScale, "")
	s.none(k8sOpUpdate, "")
}

// Seen live: a new PXC cluster's first member was replaced before the third was up, and its writer
// went and came back. That is the start, not two failovers.
func TestK8sOperationNewClusterWriter(t *testing.T) {
	s := k8sTell(t, "pxc-coming-up")
	cr := s.m.find("PerconaXtraDBCluster", "default", "kpxc")
	for i, c := range [][2]string{{"none", "kpxc-pxc-0"}, {"kpxc-pxc-0", "kpxc-pxc-1"}, {"kpxc-pxc-1", "kpxc-pxc-0"}} {
		s.wait(time.Duration(i+1) * 10 * time.Second)
		s.m.Recent = append(s.m.Recent, k8sEntry{Seq: int64(1000 + i), T: s.m.At.UnixMilli(), Op: jMod, UID: k8sUID(cr), Kind: cr.Kind, Namespace: "default", Name: "kpxc",
			Changes: []k8sChange{{Key: "Writer", From: c[0], To: c[1]}}})
	}
	s.none(k8sOpFailover, "")
}
