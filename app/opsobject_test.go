package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// opsEveryCapture runs f on the fixtures and on the lab's captures, where there are any.
func opsEveryCapture(t *testing.T, f func(t *testing.T, name string, c *opsCase)) {
	for _, name := range opsFixtures {
		t.Run(name, func(t *testing.T) { f(t, name, opsFixture(t, name)) })
	}
	dir := os.Getenv("OPS_LAB")
	if dir == "" {
		return
	}
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(p, "gz") {
			return nil
		}
		t.Run(filepath.Base(p), func(t *testing.T) {
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			files, err := readOpArchive(data)
			if err != nil {
				t.Fatal(err)
			}
			c, err := opsOpen("dump:1", files, "")
			if err != nil {
				t.Fatal(err)
			}
			f(t, filepath.Base(p), c)
		})
		return nil
	})
}

func opsQuick(t *testing.T, what string, f func()) {
	t.Helper()
	t0 := time.Now()
	f()
	if d := time.Since(t0); d > 300*time.Millisecond {
		t.Logf("SLOW %s took %s", what, d)
	} else {
		t.Logf("%s in %s", what, d)
	}
}

func TestOpsFindObjects(t *testing.T) {
	var a *App
	opsEveryCapture(t, func(t *testing.T, name string, c *opsCase) {
		var v *opsObjects
		opsQuick(t, "objects", func() { v = a.opsObjects(c, "all") })
		if len(v.Rows) != len(c.Objs) {
			t.Errorf("%d rows for %d objects", len(v.Rows), len(c.Objs))
		}
		if v.Healthy == 0 || v.Healthy == len(v.Rows) && name != "cluster-dump-pg.tar.gz" && strings.HasPrefix(name, "cluster-dump") {
			t.Logf("%d of %d folded", v.Healthy, len(v.Rows))
		}
		for _, r := range v.Rows {
			if r.File == "" || r.Line == 0 {
				t.Errorf("%v has no place", r.Obj)
			}
			if !r.Fold {
				t.Logf("  %-22s %-46s %-24s %-5s node=%-18s note=%q problem=%q", r.Obj.Kind, r.Obj.NS+"/"+r.Obj.Name, r.State, r.Tone, r.Node, r.Note, r.Problem)
			}
			if (r.Tone == "bad" || r.Tone == "warn") && r.Fold {
				t.Errorf("%v is %s and folded", r.Obj, r.Tone)
			}
		}
		for _, i := range v.Images {
			t.Logf("  image %s %s %q in %d", i.Image, i.Tone, i.Note, len(i.Pods))
		}
		for _, cl := range c.Clusters() {
			if n := len(a.opsObjects(c, cl.ID).Rows); n == 0 || n > len(v.Rows) {
				t.Errorf("%s has %d rows", cl.ID, n)
			}
		}
	})
}

func TestOpsFindObject(t *testing.T) {
	var a *App
	opsEveryCapture(t, func(t *testing.T, name string, c *opsCase) {
		worst, slow := time.Duration(0), ""
		for _, o := range c.Objs {
			t0 := time.Now()
			v := a.opsObjectOf(c, *o.Ref())
			if d := time.Since(t0); d > worst {
				worst, slow = d, o.Kind+" "+o.Metadata.Name
			}
			if v == nil || v.Chain[len(v.Chain)-1].Obj.Name != o.Metadata.Name {
				t.Fatalf("%s %s: %+v", o.Kind, o.Metadata.Name, v)
			}
			if !strings.Contains(strings.Join(c.Lines(v.File)[v.Line-1:v.End], "\n"), o.Metadata.Name) {
				t.Errorf("%s is not at %s:%d", o.Metadata.Name, v.File, v.Line)
			}
			for _, e := range v.Events {
				if e.Line == 0 {
					t.Errorf("no line for the event %q", e.Message)
				}
			}
			for _, l := range v.Logs {
				if l.File == "" && l.Missing == "" {
					t.Errorf("%s/%s: neither a log nor why not", o.Metadata.Name, l.Label)
				}
				if l.Error > l.Lines {
					t.Errorf("%s: error at %d of %d", l.File, l.Error, l.Lines)
				}
				if l.File != "" && l.Lines != len(c.Lines(l.File)) {
					t.Errorf("%s: %d lines, shown as %d", l.File, len(c.Lines(l.File)), l.Lines)
				}
			}
			if o.Kind == "Pod" && !opsIsSystem(o) {
				up := []string{}
				for _, r := range v.Chain {
					up = append(up, r.Obj.Kind+"/"+r.Obj.Name)
				}
				t.Logf("%s · opens log %d · %d uses, %d events", strings.Join(up, " > "), v.Log, len(v.Uses), len(v.Events))
				for _, u := range v.Uses {
					if u.Absent {
						t.Logf("    absent %s %s: %s", u.Obj.Kind, u.Obj.Name, u.Note)
					}
				}
				for i, l := range v.Logs {
					t.Logf("    %d %-24s %-28s %6d lines, error %d %q (%s) %s", i, l.Label, l.State, l.Lines, l.Error, opsCut(l.Said, 150), l.Meaning, l.Cmd)
				}
			}
		}
		t.Logf("the slowest object: %s in %s", slow, worst)
	})
}

func TestOpsFindObjectKnown(t *testing.T) {
	var a *App
	c := opsFixture(t, "cluster-dump-pxc.tar.gz")
	v := a.opsObjectOf(c, opsRef{Kind: "Pod", NS: "default", Name: "k3d-00-pxc-0"})
	kinds := []string{}
	for _, r := range v.Chain {
		kinds = append(kinds, r.Obj.Kind)
	}
	if !slices.Equal(kinds, []string{"PerconaXtraDBCluster", "StatefulSet", "Pod"}) {
		t.Error(kinds)
	}
	uses := map[string]bool{}
	for _, u := range v.Uses {
		uses[u.Obj.Kind+"/"+u.How] = true
	}
	for _, want := range []string{"Node/runs on", "PersistentVolumeClaim/mounts", "ConfigMap/uses", "Secret/uses"} {
		if !uses[want] {
			t.Errorf("no %s in %v", want, uses)
		}
	}
	// Secrets are not collected: naming one is no fault, and it can still be opened.
	for _, u := range v.Uses {
		if u.Obj.Kind != "Secret" {
			continue
		}
		if !u.Absent || u.Tone != "none" {
			t.Errorf("%+v", u)
		}
		s := a.opsObjectOf(c, u.Obj)
		if s == nil || s.Absent == "" || len(s.UsedBy) == 0 {
			t.Errorf("the Secret %s: %+v", u.Obj.Name, s)
		}
	}
	if a.opsObjectOf(c, opsRef{Kind: "Secret", NS: "default", Name: "nobody-names-it"}) != nil {
		t.Error("an object nothing names was found")
	}
	// What a problem touches carries it, and folding follows its mark.
	pod := c.Obj("Pod", "default", "k3d-00-pxc-0")
	c.made["problems"] = &opsMade{v: []*opsProblem{{ID: "p1", Title: "T", Severity: "critical", Obj: pod.Ref(), Objs: []opsRef{{Kind: "Node", Name: pod.Str("spec.nodeName")}}}}}
	c.made["problems"].once.Do(func() {})
	delete(c.made, "stands")
	n := 0
	for _, r := range a.opsObjects(c, "all").Rows {
		if r.Prob == "p1" {
			if n++; r.Fold || r.Problem != "T" {
				t.Errorf("%+v", r)
			}
		}
	}
	if n != 2 {
		t.Errorf("%d rows carry the problem", n)
	}
	if v = a.opsObjectOf(c, *pod.Ref()); len(v.Problems) != 1 || !v.Problems[0].Main {
		t.Errorf("%+v", v.Problems)
	}
}

func TestOpsFindStands(t *testing.T) {
	c := opsFixture(t, "cluster-dump.tar.gz")
	for _, x := range []struct{ kind, ns, name, tone string }{
		{"Pod", "demo-db", "cluster1-pxc-0", "good"}, {"Pod", "demo-db", "cluster1-pxc-2", "bad"}, {"Pod", "demo-db", "puller", "bad"},
		{"ConfigMap", "demo-db", "kube-root-ca.crt", "none"}, {"ClusterRole", "", "cluster-admin", "none"},
	} {
		o := c.Obj(x.kind, x.ns, x.name)
		if o == nil {
			t.Errorf("no %s %s", x.kind, x.name)
			continue
		}
		st := c.opsStandOf(o)
		if st.tone != x.tone || (st.why != "") != (x.tone == "bad") {
			t.Errorf("%s %s: %+v, want %s", x.kind, x.name, st, x.tone)
		}
	}
	pod := c.Obj("Pod", "demo-db", "cluster1-pxc-0")
	born, least := c.opsBorn(pod)
	if born != pod.Created() || least {
		t.Error("a creation time that is there is the one")
	}
	pod.Metadata.CreationTimestamp = ""
	if b, least := c.opsBorn(pod); least || b < born || b > born+600000 {
		t.Errorf("a pod's start stands for it: %d and %d", b, born)
	}
}

// What DBCanvas writes beside the collector's files answers what the collector leaves out.
func TestOpsFindSupplement(t *testing.T) {
	var a *App
	data, err := os.ReadFile("testdata/cluster-dump.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	f, err := readOpArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	pod := "crasher-6d659c9cc7-dl26f"
	prev := opsExtraDir + "previous/demo-db/" + pod + "/crasher.log"
	f[prev] = []byte("starting\nFATAL it broke\n")
	f[opsExtraDir+"capture.json"] = []byte(`{"format":1,"steps":[{"name":"secrets","state":"done"}],"previous":[{"ns":"demo-db","pod":"` + pod + `","container":"crasher","file":"` + prev + `"}]}`)
	f[opsExtraDir+"secrets.json"] = []byte(`{"items":[{"ns":"demo-db","name":"cluster1-ssl","keys":["ca.crt","tls.crt"]}]}`)
	f[opsExtraDir+"objects.json"] = []byte(`{"items":[{"kind":"Pod","ns":"demo-db","name":"` + pod + `","managers":[{"manager":"kubelet","operation":"Update"}]}]}`)
	c, err := opsOpen("dump:1", f, "")
	if err != nil {
		t.Fatal(err)
	}
	v := a.opsObjectOf(c, opsRef{Kind: "Pod", NS: "demo-db", Name: pod})
	if i := slices.IndexFunc(v.Logs, func(l opsObjLog) bool { return l.Previous }); i < 0 || v.Logs[i].File != prev || v.Logs[i].Error != 2 || v.Logs[i].Said != "FATAL it broke" {
		t.Errorf("%+v", v.Logs)
	}
	if len(v.Writers) != 1 || v.Writers[0].Manager != "kubelet" {
		t.Errorf("%+v", v.Writers)
	}
	if s := a.opsObjectOf(c, opsRef{Kind: "Secret", NS: "demo-db", Name: "cluster1-ssl"}); s == nil || s.Tone != "good" || !strings.Contains(s.Absent, "ca.crt, tls.crt") {
		t.Errorf("%+v", s)
	}
	// Secrets were read whole now: the one the pod must have and that is not listed is missing.
	n := 0
	for _, u := range a.opsObjectOf(c, opsRef{Kind: "Pod", NS: "demo-db", Name: "cluster1-pxc-0"}).Uses {
		if u.Obj.Name == "cluster1-ssl" && u.Absent {
			t.Errorf("%+v", u)
		}
		if u.Obj.Name == "internal-cluster1" && u.Absent && u.Tone == "bad" {
			n++
		}
	}
	if n != 1 {
		t.Error("a Secret that is needed and absent is not said")
	}
}

func TestOpsFindFile(t *testing.T) {
	opsEveryCapture(t, func(t *testing.T, name string, c *opsCase) {
		var l *opsFileList
		opsQuick(t, "files", func() { l = c.opsFileList() })
		if len(l.Files) != len(c.Files) || l.Read+l.Unread != len(l.Files) {
			t.Errorf("%d files listed of %d", len(l.Files), len(c.Files))
		}
		t.Logf("%d read, %d not, %d bytes", l.Read, l.Unread, l.Bytes)
		seen := map[string]bool{}
		for _, f := range l.Files {
			if f.What == "" || len(f.By) == 0 && f.Why == "" {
				t.Errorf("%s: nothing said of it: %+v", f.Path, f)
			}
			if k := f.Kind + f.Why; !seen[k] {
				seen[k] = true
				t.Logf("  %-11s %-70s %q by %v why %q", f.Kind, f.Path, f.What, f.By, f.Why)
			}
		}
		// A window gives the same lines as the whole file.
		big := ""
		for f, d := range c.Files {
			if len(d) > len(c.Files[big]) {
				big = f
			}
		}
		n := c.opsDoc(big).lines()
		var v *opsFileView
		opsQuick(t, "a window of "+big, func() { v = c.opsFileWindow(big, n/2, 400, false) })
		opsQuick(t, "the same again", func() { v = c.opsFileWindow(big, n/2, 400, false) })
		for f := range c.Files {
			all, d := c.Lines(f), c.opsDoc(f)
			if len(all) != d.lines() {
				t.Fatalf("%s: %d lines and %d", f, len(all), d.lines())
			}
			for i := 1; i <= len(all); i += 1 + len(all)/50 {
				if got := c.opsLine(f, i); got != strings.ToValidUTF8(all[i-1], "�") {
					t.Fatalf("%s:%d %q, want %q", f, i, got, all[i-1])
				}
			}
		}
		for _, r := range v.Rows {
			if len(r.Text) > opsLineMax+4 {
				t.Errorf("line %d is %d long", r.N, len(r.Text))
			}
		}
	})
}

func TestOpsFindSearch(t *testing.T) {
	opsEveryCapture(t, func(t *testing.T, name string, c *opsCase) {
		for _, q := range []string{"error", "a e", "pxc-0", "limits", "no such thing anywhere", "e", `"access denied"`, "192.168"} {
			var r *opsFound
			opsQuick(t, "search "+q, func() { r = c.opsSearch(q, "all", "") })
			opsQuick(t, "again  "+q, func() { r = c.opsSearch(q, "all", "") })
			for _, g := range r.Groups {
				t.Logf("  %-30s %4d in %6d lines", g.Label, g.Total, g.Lines)
				for _, h := range g.Hits {
					for _, l := range h.Lines {
						full := opsFoldCase(c.opsLine(h.File, l.N))
						if !opsHasAll([]byte(full), r.Words) {
							t.Errorf("%s:%d does not hold %q: %q", h.File, l.N, q, full)
						}
					}
				}
			}
			if q == "no such thing anywhere" && r.Total != 0 {
				t.Errorf("%d hits", r.Total)
			}
		}
	})
}

func TestOpsFindSearchKnown(t *testing.T) {
	c := opsFixture(t, "cluster-dump-pxc.tar.gz")
	r := c.opsSearch("k3d-00-pxc-0", "all", "")
	if r.Groups[0].ID != "name" || r.Groups[0].Hits[0].Obj.Name != "k3d-00-pxc-0" {
		t.Errorf("%+v", r.Groups[0])
	}
	if r = c.opsSearch("credentialsSecret k3d-00-backup-s3", "all", ""); !slices.ContainsFunc(r.Groups, func(g opsHitGroup) bool { return g.ID == "yaml:PerconaXtraDBCluster" }) {
		t.Errorf("%+v", r.Groups)
	}
	all := c.opsSearch("wsrep", "all", "log")
	if len(all.Groups) != 1 || len(all.Groups[0].Hits) != all.Groups[0].Total {
		t.Errorf("one group whole: %+v", all.Groups)
	}
	// Cluster roles are written once per namespace: found once.
	r = c.opsSearch("system:controller:attachdetach-controller", "all", "yaml:ClusterRole")
	if len(r.Groups) != 1 || r.Groups[0].Total != 1 {
		t.Errorf("%+v", r.Groups)
	}
}

const opsSecretPods = `apiVersion: v1
items:
- apiVersion: v1
  kind: Pod
  metadata:
    name: a
    namespace: n
  spec:
    containers:
    - env:
      - name: DB_PASSWORD
        value: hunter2seven
      - name: SHOWN
        value: plainvalue
      - name: API_TOKEN
        value: |-
          firstpart
          secondpart

          thirdpart
      - name: AFTER
        value: alsoplain
      name: c
kind: List
`

func TestOpsFindNeverShowsASecret(t *testing.T) {
	c := &opsCase{Files: opFiles{"n/pods.yaml": []byte(opsSecretPods), "n/a/c.log": []byte("start\nconnect password=hunter2seven done\nERROR it broke\n")},
		made: map[string]*opsMade{}, lines: map[string][]string{}, byFile: map[string][]*opsObj{}, Moment: &k8sMoment{}, M: &opModel{}, byRef: map[string]*opsObj{}, byUID: map[string]*opsObj{}}
	text := strings.Join(c.Lines("n/pods.yaml"), "\n")
	for _, s := range []string{"hunter2seven", "firstpart", "secondpart", "thirdpart"} {
		if strings.Contains(text, s) {
			t.Errorf("%s is shown:\n%s", s, text)
		}
		if l, n, _ := c.opsFind("n/pods.yaml", []string{s}, 0, 0, 10); n != 0 {
			t.Errorf("%s is found at %v", s, l)
		}
	}
	for _, s := range []string{"plainvalue", "alsoplain", "name: c"} {
		if !strings.Contains(text, s) {
			t.Errorf("%s is masked:\n%s", s, text)
		}
	}
	if len(c.Lines("n/pods.yaml")) != strings.Count(opsSecretPods, "\n") {
		t.Error("lines were lost")
	}
	if _, n, _ := c.opsFind("n/a/c.log", []string{"hunter2seven"}, 0, 0, 10); n != 0 {
		t.Error("a password in a log is found")
	}
	// In a line as long as the operator's, the part around the word decides.
	c.Files["n/a/long.log"] = []byte(strings.Repeat("some words ", 400) + "password=hunter2seven host=db1 " + strings.Repeat("more words ", 400) + "\n")
	for w, want := range map[string]int{"hunter2seven": 0, "db1": 1, "more": 1} {
		if _, n, _ := c.opsFind("n/a/long.log", []string{w}, 0, 0, 10); n != want {
			t.Errorf("%s is found %d times in the long line, want %d", w, n, want)
		}
	}
	if n, said, _ := c.opsLastError("n/a/c.log"); n != 3 || said != "ERROR it broke" {
		t.Error(n, said)
	}
}
