package main

import (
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

// opsKeep puts an archive among the kept captures of an app, as a capture taken here would be.
func opsKeep(t *testing.T, a *App, file, at string, frame string) k8sDump {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "x.tar.gz")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	d := k8sDump{StackID: 7, FrameID: frame, Cluster: "c", Operator: "pxc", CapturedAt: at, SizeBytes: int64(len(data)), Path: p}
	if d.ID, err = a.store.InsertK8sDump(d); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { opsForget(fmt.Sprintf("dump:%d", d.ID)); k8sForgetArchive(p) })
	return d
}

// opsWith opens a kept capture with problems made by hand.
func opsWith(t *testing.T, a *App, d k8sDump, probs ...*opsProblem) *opsCase {
	t.Helper()
	opsForget(fmt.Sprintf("dump:%d", d.ID))
	c, err := a.opsCaseOf(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	delete(c.made, "problems")
	c.mu.Unlock()
	opsMemo(c, "problems", func() []*opsProblem { return probs })
	return c
}

func opsSettle(t *testing.T, a *App) {
	t.Helper()
	for i := 0; ; i++ {
		opsSeenWork.Lock()
		_, on := opsSeenWork.on[a.store]
		opsSeenWork.Unlock()
		if !on {
			return
		}
		if i > 600 {
			t.Fatal("the background reading does not end")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestOpsSeen(t *testing.T) {
	a := newTestApp(t)
	pxc, other := "testdata/cluster-dump-pxc.tar.gz", "testdata/cluster-dump.tar.gz"
	d1 := opsKeep(t, a, pxc, "2026-12-14T09:40:00Z", "f1")
	d2 := opsKeep(t, a, pxc, "2026-12-22T10:02:00Z", "f1")
	d3 := opsKeep(t, a, pxc, "2026-12-22T14:06:00Z", "f1")
	d4 := opsKeep(t, a, other, "2026-12-01T10:00:00Z", "f9")
	prob := func(id, sig, sev string) *opsProblem {
		return &opsProblem{ID: id, Sig: sig, Title: id, Severity: sev, Now: true, Cluster: "default/PerconaXtraDBCluster/k3d-00"}
	}
	opsWith(t, a, d1, prob("a-note", "lint:x", "note"))
	opsWith(t, a, d2, prob("tls-2", "cert:Secret/ssl", "warning"))
	c3 := opsWith(t, a, d3, prob("tls-3", "cert:Secret/ssl", "warning"), prob("oom", "oom:Pod/pxc", "critical"))
	c4, err := a.opsCaseOf(d4.ID)
	if err != nil {
		t.Fatal(err)
	}
	p4 := &opsProblem{ID: "tls-4", Sig: "cert:Secret/ssl@demo-db", Title: "t", Severity: "warning", Cluster: c4.clusters[0].ID}
	opsMemo(c4, "problems", func() []*opsProblem { return []*opsProblem{p4} })
	// Four captures and three places among the open ones: the first is written down before it is let go.
	if err := a.store.opsSeenPut(d1.ID, opsSeenCapture{Clusters: []opsSeenCluster{{Key: opsClusterKey(c3, &c3.clusters[0]), ID: c3.clusters[0].ID, State: "ready"}},
		Problems: []opsSeenProblem{{ID: "a-note", Sig: "lint:x", Severity: "note", Cluster: opsClusterKey(c3, &c3.clusters[0])}}}); err != nil {
		t.Fatal(err)
	}

	probs := c3.Problems()
	a.opsSeenIn(c3, probs)
	opsSettle(t, a)
	if n := len(a.opsSeenMissing()); n != 0 {
		t.Fatalf("%d captures were not read", n)
	}
	a.opsSeenIn(c3, probs)
	seen := probs[0].SeenIn
	if len(seen) != 2 || seen[0].Dump != d2.ID || !seen[0].Same || seen[0].Prob != "tls-2" || seen[1].Dump != d4.ID || seen[1].Same {
		t.Errorf("seen before: %+v", seen)
	}
	if len(probs[1].SeenIn) != 0 {
		t.Errorf("an own problem seen elsewhere: %+v", probs[1].SeenIn)
	}

	// The strip, over HTTP.
	u, err := a.store.CreateUser("ana")
	if err != nil {
		t.Fatal(err)
	}
	r, _ := signedIn(t, a, u, "")
	ask := func(path string, h http.HandlerFunc, into any) (int, string) {
		req := httptest.NewRequest("GET", path, nil)
		for _, ck := range r.Cookies() {
			req.AddCookie(ck)
		}
		w := httptest.NewRecorder()
		h(w, req)
		if into != nil && w.Code == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
				t.Fatal(err)
			}
		}
		return w.Code, w.Body.String()
	}
	var got struct {
		Series  []opsSeries
		Pending int
	}
	if code, body := ask(fmt.Sprintf("/x?src=dump:%d", d3.ID), a.handleOpsSeries, &got); code != 200 || len(got.Series) != 1 {
		t.Fatalf("series: %d %s", code, body)
	}
	s := got.Series[0]
	if len(s.Captures) != 3 || s.Captures[0].Dump != d3.ID || !s.Captures[0].Here || s.Captures[0].Say != "2 problems" || !s.Captures[2].Healthy ||
		s.Captures[2].Say != "healthy, 1 note" || s.LastHealthy != opsMS(d1.CapturedAt) || !strings.HasPrefix(s.Healthy, "Last healthy at 14 Dec 09:40 UTC. The next capture, 22 Dec 10:02 UTC") {
		b, _ := json.MarshalIndent(s, "", " ")
		t.Errorf("%s", b)
	}

	// Compare: the earlier one is before, however it is asked for.
	var cmp opsComparison
	if code, body := ask(fmt.Sprintf("/x?a=dump:%d&b=dump:%d", d3.ID, d2.ID), a.handleOpsCompare, &cmp); code != 200 || cmp.A.Src != fmt.Sprintf("dump:%d", d2.ID) || cmp.Backwards ||
		len(cmp.New) != 1 || len(cmp.Still) != 1 || len(cmp.Rows) != 0 {
		t.Errorf("compare: %d %.900s", code, body)
	}
	if code, _ := ask(fmt.Sprintf("/x?a=dump:%d&b=dump:%d&asked=1", d3.ID, d2.ID), a.handleOpsCompare, &cmp); code != 200 || !cmp.Backwards || cmp.A.Src != fmt.Sprintf("dump:%d", d3.ID) || len(cmp.Gone) != 1 {
		t.Errorf("backwards: %d %+v", code, cmp.A)
	}
	for q, want := range map[string]int{"": 400, "a=dump:1": 400, "a=dump:1&b=dump:1": 400, "a=dump:1&b=dump:99": 404} {
		if code, body := ask("/x?"+q, a.handleOpsCompare, nil); code != want || !strings.Contains(body, "error") {
			t.Errorf("%q: %d %s", q, code, body)
		}
	}
	var known struct {
		Entries int
		Matches []opsKnownMatch
	}
	if code, body := ask(fmt.Sprintf("/x?src=dump:%d", d3.ID), a.handleOpsKnown, &known); code != 200 || known.Entries != len(opsKnownList) || !strings.Contains(body, `"matches":[]`) {
		t.Errorf("known: %d %s", code, body)
	}

	// A capture that is deleted is forgotten, and one that cannot be read does not come round again.
	if err := a.store.DeleteK8sDump(d2.ID); err != nil {
		t.Fatal(err)
	}
	if all, _ := a.store.opsSeenAll(); all[d2.ID] != nil {
		t.Error("the signatures of a deleted capture are still there")
	}
	var left int
	if a.store.db.QueryRow(`SELECT COUNT(*) FROM ops_signatures WHERE dump_id=?`, d2.ID).Scan(&left); left != 0 {
		t.Errorf("%d signatures of a deleted capture", left)
	}
	bad := opsKeep(t, a, "testdata/cluster-dump-pxc.tar.gz", "2026-12-23T00:00:00Z", "f1")
	os.WriteFile(bad.Path, []byte("not an archive"), 0o600)
	a.opsSeenFill()
	opsSettle(t, a)
	if all, _ := a.store.opsSeenAll(); all[bad.ID] == nil || all[bad.ID].Error == "" || len(a.opsSeenMissing()) != 0 {
		t.Errorf("a broken archive: %+v", all[bad.ID])
	}
}

func TestOpsSeriesWords(t *testing.T) {
	cl := opsSeenCluster{Key: "u", ID: "a/X/b"}
	item := func(id int64, at, state string, sev ...string) (k8sDump, *opsSeenRow) {
		r := &opsSeenRow{Clusters: []opsSeenCluster{{Key: "u", ID: "a/X/b", State: state}}}
		for _, s := range sev {
			r.Problems = append(r.Problems, opsSeenProblem{Severity: s, Cluster: "u"})
		}
		return k8sDump{ID: id, CapturedAt: at}, r
	}
	d1, r1 := item(1, "2026-12-01T00:00:00Z", "ready", "critical")
	d2, r2 := item(2, "2026-12-02T00:00:00Z", "initializing")
	d3, r3 := item(3, "2026-12-03T00:00:00Z", "ready")
	for _, c := range []struct {
		dumps []k8sDump
		want  string
	}{
		{[]k8sDump{d1}, "This is the only capture of this cluster, and it is not healthy."},
		{[]k8sDump{d2, d1}, "No capture of this cluster is healthy: the oldest, 1 Dec 00:00 UTC, has problems already."},
		{[]k8sDump{d3, d2, d1}, "Healthy in the newest capture."},
	} {
		s := opsSeriesOf(1, cl, c.dumps, map[int64]*opsSeenRow{1: r1, 2: r2, 3: r3})
		if s.Healthy != c.want {
			t.Errorf("%q, want %q", s.Healthy, c.want)
		}
	}
	if s := opsSeriesOf(1, cl, []k8sDump{d2}, map[int64]*opsSeenRow{2: r2}); s.Captures[0].Healthy || s.Captures[0].Say != "no problem found, initializing" {
		t.Errorf("%+v", s.Captures)
	}
	if s := opsSeriesOf(1, cl, []k8sDump{d2, d1}, map[int64]*opsSeenRow{1: r1}); s.Pending != 1 || len(s.Captures) != 1 {
		t.Errorf("%+v", s)
	}
}

const opsKnownTest = `
known:
  - key: EXAMPLE-1
    url: https://issues.example.org/browse/EXAMPLE-1
    title: An example that a line matches.
    operator: pxc
    versions: ">=1.10.0 <99.0.0"
    log: 'Starting EventSource'
    fixed: 99.0.0
    added: 2026-12-23
    checked: [1.19.0]
  - key: EXAMPLE-2
    url: https://issues.example.org/browse/EXAMPLE-2
    title: An example of a kind of problem.
    operator: pxc
    versions: ">=1.10.0, <99.0.0"
    rule: oom
    added: 2026-12-23
    checked: [1.19.0]
  - key: EXAMPLE-3
    url: https://issues.example.org/browse/EXAMPLE-3
    title: The same kind on releases that are not in the capture.
    operator: pxc
    versions: "<1.0.0"
    rule: oom
    added: 2026-12-23
    checked: [0.9.0]
  - key: EXAMPLE-4
    url: https://issues.example.org/browse/EXAMPLE-4
    title: Another operator's.
    operator: psmdb
    versions: ">=1.0.0"
    rule: oom
    added: 2026-12-23
    checked: [1.19.0]
`

func TestOpsKnown(t *testing.T) {
	if l, err := opsKnownRead(opsKnownYAML); err != nil || len(l) != len(opsKnownList) {
		t.Fatalf("the catalogue cannot be read: %v", err)
	}
	list, err := opsKnownRead([]byte(opsKnownTest))
	if err != nil || len(list) != 4 {
		t.Fatal(err)
	}
	c := opsFixture(t, "cluster-dump-pxc.tar.gz")
	cl := c.clusters[0]
	t.Logf("%s %s", cl.ID, cl.Version)
	probs := []*opsProblem{{ID: "o", Rule: "oom", Cluster: cl.ID}, {ID: "x", Rule: "cert", Cluster: cl.ID, Steps: []opsStep{{Evidence: []opsCite{{Excerpt: []opsLine{{Text: "INFO Starting EventSource {}"}}}}}}}}
	m := opsKnownMatches(c, list, probs)
	if len(m) != 2 || m[0].Key != "EXAMPLE-1" || strings.Join(m[0].Problems, "") != "x" || m[0].Cite == nil || m[0].Cite.File == "" || m[1].Key != "EXAMPLE-2" || strings.Join(m[1].Problems, "") != "o" {
		b, _ := json.MarshalIndent(m, "", " ")
		t.Fatalf("%s", b)
	}
	opsKnownFill(m, probs)
	if len(probs[0].Known) != 1 || !strings.Contains(probs[0].Known[0].Match, "not a diagnosis") || probs[0].Known[0].Checked != "2026-12-23 on 1.19.0" {
		t.Errorf("%+v", probs[0].Known)
	}
	if m := opsKnownMatches(c, list[:2], nil); len(m) != 1 { // a kind of problem that is not there
		t.Errorf("%+v", m)
	}
	c.clusters[0].Version = "" // not known: no match
	if m := opsKnownMatches(c, list, probs); len(m) != 0 {
		t.Errorf("%+v", m)
	}
	for _, bad := range []struct{ from, to, says string }{
		{"https://issues.example.org/browse/EXAMPLE-1", "http://x", "https"}, {"operator: pxc", "operator: oracle", "not one of"}, {`">=1.10.0 <99.0.0"`, `"new ones"`, "not a condition"},
		{"log: 'Starting EventSource'", "", "log pattern or a rule"}, {"'Starting EventSource'", "'('", "log"}, {"'Starting EventSource'", "'.*'", "every line"},
		{"fixed: 99.0.0", "fixed: 98.0.0", "has the fix"}, {"added: 2026-12-23", "added: yesterday", "a day"}, {"checked: [1.19.0]", "checked: []", "checked"}, {"key: EXAMPLE-1", "issue: EXAMPLE-1", "issue"},
	} {
		if _, err := opsKnownRead([]byte(strings.Replace(opsKnownTest, bad.from, bad.to, 1))); err == nil || !strings.Contains(err.Error(), bad.says) {
			t.Errorf("%s: %v", bad.to, err)
		}
	}
	if !opsKnownIn1([]opsKnownRange{{">=", "1.9.0"}, {"<", "1.20.0"}}, "1.10.1") || opsKnownIn1([]opsKnownRange{{">=", "1.9.0"}}, "main") {
		t.Error("versions")
	}
}
