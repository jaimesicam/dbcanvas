package main

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"testing"
	"time"
)

// k8sFixture reads testdata/k8sstates/<name>.tgz: a real cluster as kubectl printed it.
// raw also returns the archive's other files (mpods.json, mnodes.json, summary.json).
func k8sFixture(t *testing.T, name string) (*k8sMoment, map[string][]byte) {
	t.Helper()
	f, err := os.Open("testdata/k8sstates/" + name + ".tgz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	raw := map[string][]byte{}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		raw[h.Name], _ = io.ReadAll(tr)
	}
	var list k3dRawList
	if err := json.Unmarshal(raw["objects.json"], &list); err != nil {
		t.Fatal(err)
	}
	m := &k8sMoment{Source: "live", Items: list.Items, Events: k8sParseEvents(raw["events.json"])}
	// The fixture's own clock: its newest event, so "for 3 minutes" does not grow with the calendar.
	for _, e := range m.Events {
		if at, err := time.Parse(time.RFC3339Nano, e.Last); err == nil && at.After(m.At) {
			m.At = at
		}
	}
	return m, raw
}

func TestK8sGraphFixtures(t *testing.T) {
	m, _ := k8sFixture(t, "pxc-drained")
	has := func(fk, fns, fn, typ, tk, tns, tn string) {
		t.Helper()
		a, b := m.find(fk, fns, fn), m.find(tk, tns, tn)
		if a == nil || b == nil {
			t.Fatalf("missing %s/%s or %s/%s", fk, fn, tk, tn)
		}
		for _, e := range m.graph() {
			if e.From == k8sUID(a) && e.To == k8sUID(b) && e.Type == typ {
				return
			}
		}
		t.Errorf("no edge %s/%s %s %s/%s", fk, fn, typ, tk, tn)
	}
	d := "default"
	has("PerconaXtraDBCluster", d, "kpxc", edgeOwns, "StatefulSet", d, "kpxc-pxc")
	has("StatefulSet", d, "kpxc-pxc", edgeOwns, "Pod", d, "kpxc-pxc-0")
	has("StatefulSet", d, "kpxc-pxc", edgeOwns, "PersistentVolumeClaim", d, "datadir-kpxc-pxc-0")
	has("Pod", d, "kpxc-pxc-0", edgeMounts, "PersistentVolumeClaim", d, "datadir-kpxc-pxc-0")
	has("PodDisruptionBudget", d, "kpxc-pxc", edgeSelects, "Pod", d, "kpxc-pxc-0")
	has("Service", d, "kpxc-haproxy", edgeServes, "Pod", d, "kpxc-haproxy-0")
	has("Deployment", d, "percona-xtradb-cluster-operator", edgeManages, "PerconaXtraDBCluster", d, "kpxc")
	if b := k8sBuildBoard(m); len(b.Objects) != len(m.Items) {
		t.Errorf("board has %d objects of %d", len(b.Objects), len(m.Items))
	}
}
