package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func opsTimeCases(t testing.TB) map[string]*opsCase {
	out := map[string]*opsCase{}
	for _, n := range opsFixtures {
		out[n] = opsFixture(t, n)
	}
	lab, _ := filepath.Glob(os.Getenv("OPS_LAB") + "/*.tar.gz") // real captures, where there are any
	for _, f := range lab {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		files, err := readOpArchive(data)
		if err != nil {
			t.Fatal(err)
		}
		if out[filepath.Base(f)], err = opsOpen("dump:9", files, ""); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func opsAllTime(r *opsTimeRead) *opsTimeline {
	return r.answer(opsTimeAsk{pick: "all", window: "all"}, nil)
}

func opsHas(ms []opsMoment, who, text string) *opsMoment {
	for i := range ms {
		if ms[i].Who == who && strings.Contains(ms[i].Text, text) {
			return &ms[i]
		}
	}
	return nil
}

// What holds of every capture: each moment has a lane, a line that is there, a time inside the
// capture, and no lane says two things of one time.
func TestOpsTimeEveryCapture(t *testing.T) {
	dump := os.Getenv("OPS_TIME_DUMP")
	for name, c := range opsTimeCases(t) {
		t0 := time.Now()
		r := opsTimeOf(c)
		made := time.Since(t0)
		t0 = time.Now()
		tl := opsAllTime(r)
		took := time.Since(t0)
		js, err := json.Marshal(tl)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: %d moments, %d lanes, made in %s, answered in %s, %d KB", name, len(r.moments), len(r.lanes), made, took, len(js)/1024)
		if took > 300*time.Millisecond {
			t.Errorf("%s: an answer took %s", name, took)
		}
		if strings.Contains(string(js), `"lanes":null`) || strings.Contains(string(js), `"around":null`) || strings.Contains(string(js), `"moments":null`) {
			t.Errorf("%s: a list is null", name)
		}
		last := int64(0)
		for i, m := range r.moments {
			if m.N != i || m.At < last || r.laneBy[m.Lane] == nil || m.At > r.End {
				t.Errorf("%s: moment %d is out of place: %+v", name, i, m)
			}
			last = m.At
			if m.Cite == nil || m.Cite.File == "" || m.Cite.Line == 0 {
				t.Errorf("%s: no line for %s: %s", name, m.Who, m.Text)
			}
		}
		for _, l := range r.lanes {
			for i, b := range l.Bars {
				if b.To <= b.From || b.Text == "" {
					t.Errorf("%s: %s has an empty bar %+v", name, l.ID, b)
				}
				if i > 0 && l.Group != "backups" && l.Group != "operator" && b.From < l.Bars[i-1].To {
					t.Errorf("%s: %s says two things at once: %+v and %+v", name, l.ID, l.Bars[i-1], b)
				}
			}
		}
		if dump != "" {
			opsTimeDump(filepath.Join(dump, name+".txt"), r, tl)
			pick := "all"
			if l := c.Clusters(); len(l) == 1 {
				pick = l[0].ID
			}
			js, _ := json.Marshal(r.answer(opsTimeAsk{pick: pick}, nil))
			os.WriteFile(filepath.Join(dump, name+".json"), js, 0o644)
		}
	}
}

func opsTimeDump(file string, r *opsTimeRead, tl *opsTimeline) {
	f, _ := os.Create(file)
	defer f.Close()
	at := func(ms int64) string { return time.UnixMilli(ms).UTC().Format("01-02 15:04:05") }
	fmt.Fprintf(f, "end %s, thin %q\n", at(r.End), r.thin)
	for _, w := range tl.Windows {
		fmt.Fprintf(f, "window %s from %s: %d\n", w.ID, at(w.From), w.N)
	}
	for _, l := range r.lanes {
		fmt.Fprintf(f, "LANE %-10s %s (%s) %s\n", l.Group, l.Label, l.Sub, l.ID)
		for _, b := range l.Bars {
			fmt.Fprintf(f, "      %s to %s %-6s %s\n", at(b.From), at(b.To), b.Tone, b.Text)
		}
	}
	fmt.Fprintf(f, "ORDER %s\n", tl.OrderSay)
	for _, m := range tl.Order {
		fmt.Fprintf(f, "      %s %s: %s\n", at(m.At), m.Who, m.Text)
	}
	fmt.Fprintf(f, "AROUND %s, left %d of the window, %d around\n", at(tl.At), tl.Left, tl.AroundLeft)
	for _, m := range tl.Around {
		fmt.Fprintf(f, "      %s %s: %s\n", at(m.At), m.Who, m.Text)
	}
	for _, m := range r.moments {
		fmt.Fprintf(f, "%s %-9s %-6s x%-3d %-28s %-9s %-34s %s [%s:%d]\n", at(m.At), m.Kind, m.Tone, m.Count, m.Lane, m.Trust, m.Who, m.Text, m.Cite.File, m.Cite.Line)
	}
}

func opsLaneOf(t *testing.T, tl *opsTimeline, label string) opsLane {
	t.Helper()
	i := slices.IndexFunc(tl.Lanes, func(l opsLane) bool { return l.Label == label })
	if i < 0 {
		t.Fatalf("no lane %q", label)
	}
	return tl.Lanes[i]
}

func opsUTC(s string) int64 { return opsMS("2026-09-" + s + "Z") }

// A member asked for more memory than any node has: a rollout, a pod that nothing takes.
func TestOpsTimeRollout(t *testing.T) {
	c := opsFixture(t, "cluster-dump.tar.gz")
	r := opsTimeOf(c)
	tl := r.answer(opsTimeAsk{pick: "all"}, nil)
	m := opsHas(r.moments, "StatefulSet cluster1-pxc", "New revision")
	if m == nil || !strings.Contains(m.Text, "memory request of pxc 600M → 200Gi") || m.Trust != opsInferred || m.At != opsUTC("22T00:56:14") {
		t.Fatalf("the rollout: %+v", m)
	}
	if b := opsLaneOf(t, tl, "cluster1-pxc-2").Bars; len(b) != 1 || b[0].Tone != "bad" || !strings.Contains(b[0].Text, "Insufficient memory") {
		t.Errorf("the pod nothing takes: %+v", b)
	}
	if b := opsLaneOf(t, tl, "cluster1").Bars; len(b) != 4 || b[2].Tone != "good" || b[3].Tone != "warn" || b[3].To != tl.End {
		t.Errorf("the resource's states: %+v", b)
	}
	if b := opsLaneOf(t, tl, "Galera").Bars; b[len(b)-1].Tone != "warn" || !strings.HasPrefix(b[len(b)-1].Text, "Primary, 2 of 3") {
		t.Errorf("Galera: %+v", b[len(b)-1])
	}
	if len(tl.Order) < 3 || len(tl.Order) > 5 || !strings.HasPrefix(tl.Order[0].Text, "SuccessfulDelete") || tl.Order[1].N != m.N || !strings.Contains(tl.Order[2].Text, "Unschedulable") {
		t.Errorf("the order: %+v", tl.Order)
	}
	if !strings.Contains(tl.OrderSay, "14 s before") || !strings.Contains(tl.OrderSay, "caused the other is not") {
		t.Error(tl.OrderSay)
	}
	if tl.At != opsUTC("22T00:56:14") || tl.Window != "1h" {
		t.Errorf("it opens at %d in %q", tl.At, tl.Window)
	}
	// The operator's Deployment was changed, then restarted by hand: each ReplicaSet says when.
	if m := opsHas(r.moments, "Deployment percona-xtradb-cluster-operator", "variable WATCH_NAMESPACE"); m == nil || m.Trust != opsRecorded {
		t.Errorf("%+v", m)
	}
	if opsHas(r.moments, "Deployment percona-xtradb-cluster-operator", "Restarted by hand") == nil {
		t.Error("no restart by hand")
	}
}

// Everything within 30 s of a moment, whatever file it is in, and nothing farther.
func TestOpsTimeAround(t *testing.T) {
	c := opsFixture(t, "cluster-dump.tar.gz")
	at := opsUTC("22T00:56:14")
	tl := opsTimeOf(c).answer(opsTimeAsk{pick: "all", at: at, only: true}, nil)
	files, last := map[string]bool{}, int64(0)
	for _, m := range tl.Around {
		when := max(m.At, m.Then)
		if !m.Going && (when < at-30000 || when > at+30000 || when < last) {
			t.Errorf("out of place: %+v", m)
		}
		if !m.Going {
			last = when
		}
		files[m.Cite.File] = true
		if len(m.Cite.Excerpt) == 0 || !slices.ContainsFunc(m.Cite.Excerpt, func(l opsLine) bool { return l.N == m.Cite.Line && l.Mark != "" }) {
			t.Errorf("no lines for %s: %s (%s:%d)", m.Who, m.Text, m.Cite.File, m.Cite.Line)
		}
	}
	for _, f := range []string{"demo-db/pods.yaml", "demo-db/events.yaml", "demo-db/cluster1-pxc-0/logs.txt", "demo-db/perconaxtradbclusters.pxc.percona.com.yaml"} {
		if !files[f] {
			t.Errorf("nothing from %s: %v", f, files)
		}
	}
	if len(tl.Lanes) != 0 || len(tl.Moments) != 0 {
		t.Error("only=around sends the rest too")
	}
}

// A ConfigMap that was written again keeps its creation time. Its resource version tells it.
func TestOpsTimeReplacedInPlace(t *testing.T) {
	r := opsTimeOf(opsFixture(t, "cluster-dump-pg.tar.gz"))
	m := opsHas(r.moments, "ConfigMap k3d-pg-config", "Replaced in place")
	if m == nil || m.Trust != opsInferred || m.At != opsUTC("21T18:53:24") || !strings.Contains(m.Text, "2956") {
		t.Errorf("%+v", m)
	}
	if m := opsHas(r.moments, "ConfigMap k3d-pg-pgbouncer", "Replaced in place"); m != nil {
		t.Errorf("this one was never written again: %+v", m)
	}
	for _, n := range []string{"cluster-dump-pxc.tar.gz", "cluster-dump-partial.tar.gz"} { // no ConfigMap of theirs
		for _, m := range opsTimeOf(opsFixture(t, n)).moments {
			if m.Kind == "change" {
				t.Errorf("%s: %+v", n, m)
			}
		}
	}
}

// The rollout tells a change of a ConfigMap by the hash its pods carry.
func TestOpsTimeHashOfConfig(t *testing.T) {
	tpl := func(hash, image string) map[string]any {
		return map[string]any{"metadata": map[string]any{"annotations": map[string]any{"percona.com/configuration-hash": hash, "kubectl.kubernetes.io/default-container": "pxc"}},
			"spec": map[string]any{"containers": []any{map[string]any{"name": "pxc", "image": image, "env": []any{map[string]any{"name": "MYSQL_ROOT_PASSWORD", "value": "s3cret" + hash}}}}}}
	}
	words, hashes := opsTemplateDiff(tpl("a", "x:1"), tpl("b", "x:2"))
	if got := strings.Join(words, "; "); got != "percona.com/configuration-hash changed; image of pxc x:1 → x:2; variable MYSQL_ROOT_PASSWORD of pxc changed" {
		t.Error(got)
	}
	if len(hashes) != 1 {
		t.Error(hashes)
	}
	if words, hashes = opsTemplateDiff(tpl("a", "x:1"), tpl("a", "x:1")); len(words)+len(hashes) != 0 {
		t.Error("the same template:", words)
	}
	for k, want := range map[string]string{"percona.com/ssl-internal-hash": "ssl-internal", "checksum/config": "config", "percona.com/last-config-hash": "", "kubectl.kubernetes.io/restartedAt": ""} {
		if got := opsHashOf(k); got != want {
			t.Errorf("%s: %q", k, got)
		}
	}
}

// Before the hour that Kubernetes keeps events the record is thinner, and the page says from when.
func TestOpsTimeThin(t *testing.T) {
	r := opsTimeOf(opsFixture(t, "cluster-dump-psmdb.tar.gz"))
	if r.thin != "Before 23:25 UTC only the logs and the objects' own times speak: Kubernetes keeps events for about an hour." {
		t.Error(r.thin)
	}
	tl := opsAllTime(r)
	if b := opsLaneOf(t, tl, "Events").Bars; len(b) != 1 || b[0].Tone != "none" || b[0].To != r.thinAt {
		t.Errorf("%+v", b)
	}
	if b := opsLaneOf(t, tl, "Backups and Jobs").Bars; len(b) != 5 || b[0].Tone != "good" || b[0].Text != "Backup backup1: ready" {
		t.Errorf("%+v", b)
	}
	if r := opsTimeOf(opsFixture(t, "cluster-dump-partial.tar.gz")); r.thin != "" {
		t.Errorf("a cluster of two minutes: %q", r.thin)
	}
}

// With nothing failing there is no first failure, and no story is told.
func TestOpsTimeOrderOfNothing(t *testing.T) {
	for _, n := range []string{"cluster-dump-pg.tar.gz", "cluster-dump-pxc.tar.gz"} {
		if tl := opsAllTime(opsTimeOf(opsFixture(t, n))); len(tl.Order) != 0 || !strings.HasPrefix(tl.OrderSay, "Nothing is failing") {
			t.Errorf("%s: %s %+v", n, tl.OrderSay, tl.Order)
		}
	}
}

// The order goes by the problem that ranks first and links to it; what is set aside does not count. Two
// records of the same second have no order.
func TestOpsTimeOrderOfProblem(t *testing.T) {
	c := opsFixture(t, "cluster-dump.tar.gz")
	r := opsTimeOf(c)
	pod := func(name string) *opsRef { return c.Obj("Pod", "demo-db", name).Ref() }
	probs := []*opsProblem{
		{ID: "aside", Now: true, Severity: "critical", Since: opsUTC("22T00:56:14"), Obj: pod("cluster1-pxc-2"), Aside: &opsMark{}},
		{ID: "pull", Now: true, Severity: "critical", Since: opsUTC("22T01:00:10"), Obj: pod("puller")},
	}
	tl := r.answer(opsTimeAsk{pick: "all"}, probs)
	if tl.OrderProb != "pull" || !slices.ContainsFunc(tl.Order, func(m opsMoment) bool { return m.Prob == "pull" && m.Who == "puller" }) {
		t.Errorf("%s %+v", tl.OrderProb, tl.Order)
	}
	ms := []opsMoment{{At: 1000, Tone: "change", Kind: "rollout", Obj: &opsRef{Kind: "StatefulSet", Name: "s"}},
		{At: 2000, Tone: "bad", Kind: "exit", Obj: &opsRef{Kind: "Pod", Name: "p"}, N: 1}}
	lanes := []*opsLane{{Group: "pods", Obj: ms[1].Obj, Bars: []opsBar{{From: 1000, To: 3000, Tone: "bad"}}}}
	if o := r.order(ms, lanes, nil); !strings.Contains(o.say, "does not say which came first") {
		t.Error(o.say)
	}
	ms[1].At = 9000
	if o := r.order(ms, lanes, nil); !strings.Contains(o.say, "8 s before") {
		t.Error(o.say)
	}
}

// A cluster is one of several: the others' pods are not on its timeline.
func TestOpsTimePick(t *testing.T) {
	c := opsFixture(t, "cluster-dump-pxc.tar.gz")
	r := opsTimeOf(c)
	id := c.Clusters()[0].ID
	one := r.answer(opsTimeAsk{pick: id, window: "all"}, nil)
	for _, l := range one.Lanes {
		if l.Cluster != "" && l.Cluster != id {
			t.Errorf("%+v", l)
		}
	}
	// A stretch zoomed to has only what is in it.
	from := opsUTC("21T23:28:00")
	z := r.answer(opsTimeAsk{pick: id, from: from, to: from + 120e3}, nil)
	if z.Window != "" || z.Start != from || len(z.Moments) == 0 {
		t.Errorf("%q %d %d", z.Window, z.Start, len(z.Moments))
	}
	for _, m := range z.Moments {
		if m.At > from+120e3 || max(m.At, m.End) < from {
			t.Errorf("%+v", m)
		}
	}
}

// Fluent Bit wraps the server's log in JSON. Its lines keep their numbers.
func TestOpCollectedLog(t *testing.T) {
	log := "+ exec fluent-bit\n" + `{"log":"2026-12-23T14:30:05.0Z 0 [ERROR] [MY-011685] [Repl] x\n","file":"/var/lib/mysql/log/mysqld-error.log"}` + "\n" + `{"log":"other","file":"/var/lib/mysql/innobackup.backup.log"}` + "\n"
	f := opFiles{"a/p/logs.log": []byte(log), "a/p/mysql.log": []byte("x")}
	if got := string(opCollectedLog(f, "a/p/logs.log")); got != "\n2026-12-23T14:30:05.0Z 0 [ERROR] [MY-011685] [Repl] x\n\n" {
		t.Errorf("%q", got)
	}
	f["a/p/var/lib/mysql/mysqld-error.log"] = []byte("y") // it is there as a file: not twice
	if got := string(opCollectedLog(f, "a/p/logs.log")); got != log {
		t.Errorf("%q", got)
	}
	if got := string(opCollectedLog(f, "a/p/mysql.log")); got != "x" {
		t.Errorf("%q", got)
	}
}

// The newer collector writes no creation times: the supplement has them, and who wrote what.
func TestOpsTimeSupplement(t *testing.T) {
	data, err := os.ReadFile("testdata/cluster-dump-pxc.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	f, err := readOpArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	file := "default/statefulsets.yaml"
	var keep []string
	for _, l := range strings.Split(string(f[file]), "\n") {
		if !strings.Contains(l, "creationTimestamp:") {
			keep = append(keep, l)
		}
	}
	f[file] = []byte(strings.Join(keep, "\n"))
	info, _ := json.Marshal(opsCaptureInfo{Format: 1})
	objs, _ := json.MarshalIndent(map[string]any{"items": []opsExtraObj{{APIVersion: "apps/v1", Kind: "StatefulSet", NS: "default", Name: "k3d-00-pxc", Created: "2026-09-21T23:16:58Z",
		Managers: []opsExtraManager{{Manager: "kubectl-edit", Operation: "Update", Time: "2026-09-21T23:30:00Z", Fields: []string{"spec.replicas"}},
			{Manager: "kube-controller-manager", Operation: "Update", Time: "2026-09-21T23:31:00Z"}}}}}, "", " ")
	f[opsExtraDir+"capture.json"], f[opsExtraDir+"objects.json"] = info, objs
	c, err := opsOpen("dump:1", f, "")
	if err != nil {
		t.Fatal(err)
	}
	ms := opsTimeOf(c).moments
	if m := opsHas(ms, "StatefulSet k3d-00-pxc", "Created"); m == nil || m.At != opsUTC("21T23:16:58") || m.Cite.File != opsExtraDir+"objects.json" || m.Cite.Line == 0 {
		t.Errorf("%+v", m)
	}
	if m := opsHas(ms, "StatefulSet k3d-00-pxc", "Last written by kubectl-edit, which holds spec.replicas"); m == nil || m.Trust != opsRecorded || m.Tone != "change" {
		t.Errorf("%+v", m)
	}
	if m := opsHas(ms, "StatefulSet k3d-00-pxc", "kube-controller-manager"); m != nil {
		t.Errorf("Kubernetes' own writes are no change: %+v", m)
	}
	if opsHas(ms, "StatefulSet k3d-00-haproxy", "Created") != nil {
		t.Error("nothing says when this one was made")
	}
}

// PXC's container stays Running and ready after a full cluster crash. The database's lane says otherwise.
func TestOpsTimeFullCrash(t *testing.T) {
	data, err := os.ReadFile("testdata/cluster-dump-pxc.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	f, err := readOpArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"0", "1", "2"} {
		n := "default/k3d-00-pxc-" + p + "/logs.txt"
		f[n] = append(append([]byte{}, f[n]...), []byte("\n######FULL_PXC_CLUSTER_CRASH:k3d-00-pxc-"+p+".k3d-00-pxc######\nIt is k3d-00-pxc-"+p+" node with sequence number (seqno): 6"+p+"\n")...)
	}
	c, err := opsOpen("dump:1", f, "")
	if err != nil {
		t.Fatal(err)
	}
	r := opsTimeOf(c)
	m := opsHas(r.moments, "k3d-00-pxc-1", "Every member went down")
	if m == nil || m.Tone != "bad" || m.Trust != opsInferred || !strings.Contains(m.Text, "Its position is 61") || !strings.HasSuffix(m.Cite.File, "k3d-00-pxc-1/logs.txt") {
		t.Fatalf("%+v", m)
	}
	b := opsLaneOf(t, opsAllTime(r), "Galera").Bars
	if l := b[len(b)-1]; l.Tone != "bad" || !strings.Contains(l.Text, "0 of 3 members in service") || !strings.Contains(l.Text, "full cluster crash") {
		t.Errorf("%+v", l)
	}
}

func TestOpsTimeBeats(t *testing.T) {
	ev := func(ts float64, label, msg, sev string) lsEvent {
		return lsEvent{TS: ts, Label: label, Message: msg, Sev: sev}
	}
	say := func(l []opsTimePhase) string {
		var out []string
		for _, p := range l {
			out = append(out, fmt.Sprintf("%s %d-%d", p.state, p.from/1000, min(p.to/1000, 9999)))
		}
		return strings.Join(out, ", ")
	}
	lead := "Patroni: leader, holding the lock"
	if got := say(opsBeats([]lsEvent{ev(100, lead, "no action", "ok"), ev(110, lead, "no action", "ok"), ev(300, "Patroni: PostgreSQL is not running", "x", "warn")})); got != "leader 100-170, PostgreSQL is not running 300-360" {
		t.Error("a heartbeat holds for a minute:", got)
	}
	if got := say(opsBeats([]lsEvent{ev(10, "a", "database system is ready to accept connections", "ok"), ev(50, "b", "received fast shutdown request", "warn"), ev(51, "b", "database system is shut down", "warn"),
		ev(60, "a", "database system is ready to accept read-only connections", "ok")})); got != "serving 10-50, stopped 50-60, replica 60-9999" {
		t.Error("without Patroni:", got)
	}
}

// What was done to the lab's clusters, as LAB.md tells it. Runs where those captures are.
func TestOpsTimeLab(t *testing.T) {
	dir := os.Getenv("OPS_LAB")
	if dir == "" {
		t.Skip("OPS_LAB is not set")
	}
	open := func(name string) (*opsTimeRead, *opsTimeline) {
		data, err := os.ReadFile(filepath.Join(dir, name+".tar.gz"))
		if err != nil {
			t.Skip(err)
		}
		f, err := readOpArchive(data)
		if err != nil {
			t.Fatal(err)
		}
		c, err := opsOpen("dump:1", f, "")
		if err != nil {
			t.Fatal(err)
		}
		r := opsTimeOf(c)
		return r, r.answer(opsTimeAsk{pick: "all"}, nil)
	}
	last := func(tl *opsTimeline, lane string) opsBar {
		b := opsLaneOf(t, tl, lane).Bars
		if len(b) == 0 {
			t.Fatalf("%s has no bar", lane)
		}
		return b[len(b)-1]
	}
	_, tl := open("ospxc-crash")
	if b := last(tl, "Galera"); b.Tone != "bad" || !strings.Contains(b.Text, "0 of 3") {
		t.Errorf("a full crash: %+v", b)
	}
	r, tl := open("ospxc-broken2")
	if tl.Order[0].At > opsMS("2026-12-23T14:40:50Z") || !strings.Contains(tl.OrderSay, "39 s before") {
		t.Errorf("OOM: %s %+v", tl.OrderSay, tl.Order)
	}
	if m := opsHas(r.moments, "ConfigMap ospxc-pxc", "was created or first filled"); m == nil {
		t.Error("the configuration came with the change")
	}
	r, _ = open("ospxc-fixed")
	if m := opsHas(r.moments, "ConfigMap ospxc-pxc", "was replaced in place"); m == nil || m.Trust != opsInferred {
		t.Errorf("the configuration was changed: %+v", m)
	}
	r, _ = open("ospxc-crash") // all pods were made again: they do not tell when the revision came
	if m := opsHas(r.moments, "StatefulSet ospxc-pxc", "New revision"); m != nil {
		t.Errorf("%+v", m)
	}
	_, tl = open("ospsmdb-state4")
	if tl.Order[0].Who != "k3d-ospsmdb-s15-jaime-server-0" || !strings.Contains(tl.Order[0].Text, "NodeNotSchedulable") {
		t.Errorf("a cordoned node: %+v", tl.Order)
	}
	if b := last(tl, "Replica sets"); b.Tone != "warn" || !strings.Contains(b.Text, "2 of 3") {
		t.Errorf("%+v", b)
	}
	_, tl = open("oscnpg-broken1")
	if b := last(tl, "oscnpg-4"); b.Tone != "bad" {
		t.Errorf("%+v", b)
	}
	for _, n := range []string{"ospxc-healthy", "osps-healthy", "ospsmdb-healthy", "ospg-healthy", "oscnpg-healthy", "ospgo-healthy"} {
		if _, tl = open(n); len(tl.Order) > 0 {
			t.Errorf("%s: %+v", n, tl.Order)
		}
		for _, l := range tl.Lanes {
			if k := len(l.Bars); k > 0 && (l.Group == "database" || l.Group == "pods") && l.Bars[k-1].Tone != "good" {
				t.Errorf("%s: %s ends %+v", n, l.Label, l.Bars[k-1])
			}
		}
	}
}
