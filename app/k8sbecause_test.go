package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func k8sNoteOf(m *k8sMoment, notes map[string][]k8sNote, kind, ns, name, note string) *k8sNote {
	it := m.find(kind, ns, name)
	if it == nil {
		return nil
	}
	for i, n := range notes[k8sUID(it)] {
		if n.Kind == note {
			return &notes[k8sUID(it)][i]
		}
	}
	return nil
}

func TestK8sBecause(t *testing.T) {
	const agent0 = "k3d-kpxc-s130-jaime-agent-0"
	for _, c := range []struct{ fixture, kind, ns, name, because string }{
		// The volume of spread-0 is on the cordoned node; its claim and volume are healthy.
		{"pxc-drained", "Pod", "broken", "spread-0", agent0},
		{"pxc-drained", "StatefulSet", "broken", "spread", "spread-0"},
		// Refused everywhere before the cordon already.
		{"pxc-drained", "Pod", "broken", "too-big", ""},
		{"pxc-drained", "Pod", "broken", "spread-3", ""},
		{"pxc-drained", "Node", "", agent0, ""},
		{"pxc-broken", "Pod", "broken", "claim-pending", "no-class"},
		// This claim waits for the pod, so it is not the pod's reason.
		{"pxc-broken", "Pod", "broken", "spread-3", ""},
		{"pxc-broken", "StatefulSet", "broken", "spread", "spread-3"},
		{"pxc-broken", "Deployment", "broken", "crasher", "crasher-5644d874bb-tvg2d"},
		{"pxc-broken", "PersistentVolumeClaim", "broken", "no-class", ""},
		{"pxc-broken", "PodDisruptionBudget", "broken", "probe-fails", "probe-fails"},
		{"pxc-broken", "PerconaXtraDBCluster", "default", "kpxc", "kpxc-pxc"},
		{"pxc-broken", "StatefulSet", "default", "kpxc-pxc", "kpxc-pxc-2"},
	} {
		m, _ := k8sFixture(t, c.fixture)
		if m.find(c.kind, c.ns, c.name) == nil {
			t.Fatalf("%s has no %s %s", c.fixture, c.kind, c.name)
		}
		got := ""
		if n := k8sNoteOf(m, k8sBecauseNotes(m), c.kind, c.ns, c.name, "because"); n != nil {
			got = strings.TrimPrefix(n.Text, "because of ")
			if o := m.object(n.To); o == nil || o.Name != got {
				t.Errorf("%s: %q does not open the object it names", c.name, n.Text)
			}
		}
		if got != c.because {
			t.Errorf("%s %s %s: because of %q, want %q", c.fixture, c.kind, c.name, got, c.because)
		}
	}
}

func TestK8sAffects(t *testing.T) {
	m, _ := k8sFixture(t, "pxc-broken")
	before, _ := json.Marshal(m.objects())
	notes := k8sBecauseNotes(m)
	after, _ := json.Marshal(m.objects())
	if string(before) != string(after) {
		t.Error("the notes changed an object")
	}
	n := k8sNoteOf(m, notes, "Pod", "default", "kpxc-pxc-2", "affects")
	if n == nil || n.N < 2 || !strings.Contains(n.Detail, "PerconaXtraDBCluster kpxc") {
		t.Errorf("kpxc-pxc-2 affects %+v, want its StatefulSet and the cluster", n)
	}
	for uid := range notes {
		if o := m.object(uid); !k8sAlarmed(o) {
			t.Errorf("a healthy object has a note: %s %s", o.Kind, o.Name)
		}
	}
	for _, name := range []string{"psmdb-ready", "cnpg-ready"} {
		m, _ := k8sFixture(t, name)
		if notes := k8sBecauseNotes(m); len(notes) != 0 {
			t.Errorf("%s: a healthy cluster has notes: %v", name, notes)
		}
	}
}

func TestK8sBackupActsOnItsCluster(t *testing.T) {
	m := &k8sMoment{}
	for _, doc := range []string{
		`{"apiVersion":"pxc.percona.com/v1","kind":"PerconaXtraDBCluster","metadata":{"name":"a","namespace":"n","uid":"1"}}`,
		`{"apiVersion":"pxc.percona.com/v1","kind":"PerconaXtraDBCluster","metadata":{"name":"b","namespace":"n","uid":"2"}}`,
		`{"apiVersion":"pxc.percona.com/v1","kind":"PerconaXtraDBClusterBackup","metadata":{"name":"k","namespace":"n","uid":"3"},"spec":{"pxcCluster":"b"}}`,
	} {
		var it k3dRawItem
		if err := json.Unmarshal([]byte(doc), &it); err != nil {
			t.Fatal(err)
		}
		m.Items = append(m.Items, it)
	}
	if e := m.graph(); len(e) != 1 || e[0] != (k8sEdge{"3", "2", edgeActsOn}) {
		t.Errorf("edges %v", e)
	}
}

// K8S_WRITE_BOARDS=1 writes each fixture's board to /tmp/fx/<name>/board.json, for looking at the page.
func TestK8sWriteBoards(t *testing.T) {
	if os.Getenv("K8S_WRITE_BOARDS") != "1" {
		t.Skip("K8S_WRITE_BOARDS is not set")
	}
	for _, name := range []string{"pxc-coming-up", "pxc-broken", "pxc-drained", "psmdb-ready", "cnpg-ready"} {
		m, _ := k8sFixture(t, name)
		doc, err := json.Marshal(k8sBuildBoard(m))
		if err != nil {
			t.Fatal(err)
		}
		os.MkdirAll("/tmp/fx/"+name, 0o755)
		if err := os.WriteFile("/tmp/fx/"+name+"/board.json", doc, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// A pod that cannot finish because its node is gone names the node; one held by its own finalizer
// names nothing.
func TestK8sBecauseOfALostNode(t *testing.T) {
	node := func(ready string) string {
		return `{"apiVersion":"v1","kind":"Node","metadata":{"name":"n1","uid":"n1"},"status":{"conditions":[{"type":"Ready","status":"` + ready + `","reason":"NodeStatusUnknown"}]}}`
	}
	pod := `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"p","namespace":"a","uid":"p","deletionTimestamp":"2026-12-23T00:00:00Z"},"spec":{"nodeName":"n1"},"status":{"phase":"Running"}}`
	for ready, want := range map[string]string{"Unknown": "because of n1", "True": ""} {
		m := whyMoment(t, node(ready), pod)
		notes, got := k8sBecauseNotes(m), ""
		if n := k8sNoteOf(m, notes, "Pod", "a", "p", "because"); n != nil {
			got = n.Text
		}
		if got != want {
			t.Errorf("node Ready=%s: %q, want %q", ready, got, want)
		}
		if n := k8sNoteOf(m, notes, "Node", "", "n1", "affects"); (n != nil) != (want != "") {
			t.Errorf("node Ready=%s: affects %v", ready, n)
		}
	}
}

// A pod's registry secret is one it uses, as a mounted one is.
func TestK8sPullSecretEdge(t *testing.T) {
	var list k3dRawList
	if err := json.Unmarshal([]byte(`{"items":[
		{"kind":"Pod","metadata":{"uid":"1","name":"p","namespace":"n"},"spec":{"imagePullSecrets":[{"name":"regcred"}]}},
		{"kind":"Secret","metadata":{"uid":"2","name":"regcred","namespace":"n"}}]}`), &list); err != nil {
		t.Fatal(err)
	}
	m := &k8sMoment{Items: list.Items}
	if e := m.graph(); len(e) != 1 || e[0] != (k8sEdge{"1", "2", edgeUses}) {
		t.Errorf("edges %v", e)
	}
}
