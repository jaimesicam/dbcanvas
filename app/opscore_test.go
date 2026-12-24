package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// opsFixture opens one of the archives in testdata ("cluster-dump-pxc.tar.gz").
func opsFixture(t testing.TB, name string) *opsCase {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	f, err := readOpArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	c, err := opsOpen("dump:1", f, "")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

var opsFixtures = []string{"cluster-dump.tar.gz", "cluster-dump-partial.tar.gz", "cluster-dump-pg.tar.gz", "cluster-dump-psmdb.tar.gz", "cluster-dump-pxc.tar.gz"}

func TestOpsCorePlaces(t *testing.T) {
	for _, name := range opsFixtures {
		t0 := time.Now()
		c := opsFixture(t, name)
		t.Logf("%s: %d objects, %d files, clusters %+v, at %s, in %s", name, len(c.Objs), len(c.Files), c.Clusters(), c.At, time.Since(t0))
		for _, o := range c.Objs {
			if o.Line == 0 {
				t.Errorf("%s: %s %s/%s has no line in %q", name, o.Kind, o.Metadata.Namespace, o.Metadata.Name, o.File)
				continue
			}
			ct := c.Cite(o, "metadata.name", "its name")
			if ct.Line < o.Line || ct.Line > o.End || !strings.Contains(strings.Join(c.Lines(o.File)[o.Line-1:o.End], "\n"), o.Metadata.Name) {
				t.Errorf("%s: %s %s is not between %d and %d of %s", name, o.Kind, o.Metadata.Name, o.Line, o.End, o.File)
			}
			for _, l := range ct.Excerpt {
				if l.N == ct.Line && !strings.Contains(l.Text, o.Metadata.Name) {
					t.Errorf("%s: %s %s cites %q", name, o.Kind, o.Metadata.Name, l.Text)
				}
			}
		}
		for f, data := range c.Files {
			if n := strings.Count(strings.TrimSuffix(string(data), "\n"), "\n") + 1; len(data) > 0 && len(c.Lines(f)) != n {
				t.Errorf("%s: %s has %d lines and shows %d", name, f, n, len(c.Lines(f)))
			}
		}
	}
}

func TestOpsCoreCite(t *testing.T) {
	c := opsFixture(t, "cluster-dump-pxc.tar.gz")
	cl := c.Kind("PerconaXtraDBCluster")[0]
	ct := c.Cite(cl, "spec.backup.storages.seaweedfs.s3.credentialsSecret", "the Secret it names")
	if ct.Line == 0 || !strings.Contains(ct.Excerpt[2].Text, "credentialsSecret: k3d-00-backup-s3") || ct.Excerpt[2].Mark != "credentialsSecret: k3d-00-backup-s3" {
		t.Errorf("%+v", ct)
	}
	pod := c.Obj("Pod", "default", "k3d-00-pxc-0")
	if c.Owner(pod) != cl || pod.Str("spec.containers[name=pxc].image") == "" {
		t.Error("the pod's owner or its image")
	}
	ct = c.Cite(pod, "spec.containers[name=pxc].image", "")
	if !strings.Contains(ct.Excerpt[2].Text, "image: ") {
		t.Errorf("%+v", ct)
	}
	if ct = c.Cite(pod, "spec.containers[name=pxc].resources.limits.memory", "no limit"); ct.Line <= pod.Line {
		t.Errorf("an absent field cites what is nearest: %+v", ct)
	}
	if id := c.ClusterOf(pod.Ref()); id != "default/PerconaXtraDBCluster/k3d-00" {
		t.Error(id)
	}
	for _, e := range c.Events(pod) {
		if ct := c.CiteEvent(e, "x"); ct.Line == 0 {
			t.Errorf("no line for the event %q", e.Message)
		}
	}
}

// opsLabPath is a file of the lab: real captures, healthy and broken, that are not in the repository.
// OPS_LAB names their folder; without it no such file is there, and what needs one is skipped.
func opsLabPath(name string) string {
	dir := os.Getenv("OPS_LAB")
	if dir == "" {
		dir = filepath.Join("testdata", "opslab")
	}
	return filepath.Join(dir, name)
}
