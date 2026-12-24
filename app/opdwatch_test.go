package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The captures in testdata/opdebug/watch are of the lab's four operators (2026-12-23): /metrics about once
// a second (after the first reading only the lines that changed), the operator's log with the
// kubelet's times, and what the API server's watch said, each with the ms it came. In "ps" the CR
// was annotated, HAProxy went 3 → 2 → 3, and kubectl set a label on its StatefulSet every four seconds,
// which the operator took off again; in "pserr" HAProxy was given requests above its limits.
type opdwCapture struct {
	scrapes []*opdwScrape
	log     []opdwRawLine
	changes []opdwRawLine // ns is in ms here
}

func opdwReadCapture(t testing.TB, name string) *opdwCapture {
	t.Helper()
	f, err := os.Open("testdata/opdebug/watch/" + name + ".tgz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	c := &opdwCapture{}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		switch h.Name {
		case "metrics.txt":
			now := map[string]string{}
			for i, part := range strings.Split(string(b), "### ") {
				if i == 0 {
					continue
				}
				head, body, _ := strings.Cut(part, "\n")
				at, _ := strconv.ParseInt(strings.TrimSpace(head), 10, 64)
				for _, l := range strings.Split(body, "\n") {
					if k := strings.LastIndexByte(l, ' '); k > 0 {
						now[l[:k]] = l[k:]
					}
				}
				var all bytes.Buffer
				for k, v := range now {
					all.WriteString(k + v + "\n")
				}
				s, ok := opdwParseMetrics(all.Bytes(), at)
				if !ok {
					t.Fatal("not metrics")
				}
				c.scrapes = append(c.scrapes, s)
			}
		case "log.txt":
			k8sEachLine(bytes.NewReader(b), 1<<40, func(ns int64, text string) bool {
				c.log = append(c.log, opdwRawLine{ns, text})
				return true
			}, func(string) {})
		case "changes.txt":
			sc := bufio.NewScanner(bytes.NewReader(b))
			sc.Buffer(nil, 16<<20)
			for sc.Scan() {
				at, doc, _ := strings.Cut(sc.Text(), " ")
				ms, _ := strconv.ParseInt(at, 10, 64)
				c.changes = append(c.changes, opdwRawLine{ms, doc})
			}
		}
	}
	return c
}

// opdwReplay feeds a capture to a book the way the watcher does, a tick at a time. see is called after each.
func opdwReplay(t testing.TB, c *opdwCapture, op string, see func(b *opdwBook, now int64, changed []*opdwPass)) *opdwBook {
	t.Helper()
	b := newOpdwBook()
	b.operator(op, "")
	kw := &k8sWatcher{items: map[string]*k3dRawItem{}, events: map[string]k8sEvent{}}
	seq := int64(0)
	var folder opdwFolder
	first := c.scrapes[0].At
	li, ci, si := 0, 0, 0
	for now := first - 1000; now < c.scrapes[len(c.scrapes)-1].At+2000; now += 250 {
		var es []k8sEntry
		for ; ci < len(c.changes) && c.changes[ci].ns <= now; ci++ {
			var w struct {
				Type   string
				Object json.RawMessage
			}
			if err := json.Unmarshal([]byte(c.changes[ci].text), &w); err != nil {
				t.Fatal(err)
			}
			it, err := k8sKeepItem(w.Object, "", "")
			if err != nil {
				t.Fatal(err)
			}
			at := time.UnixMilli(c.changes[ci].ns)
			var fresh []k8sNewEntry
			if w.Type == "DELETED" {
				fresh = kw.applyGone(k8sUID(&it), at)
			} else {
				fresh = kw.applyItem(it, at)
			}
			for _, n := range fresh {
				seq++
				e := n.k8sEntry
				e.Seq = seq
				if w.Type == "ADDED" && c.changes[ci].ns < first+1000 {
					e.Op = jBase
				}
				es = append(es, e)
			}
		}
		b.itemsOf(kw.snapshot(time.UnixMilli(now)))
		for ; li < len(c.log) && c.log[li].ns/1e6 <= now; li++ {
			if l := folder.take(c.log[li].ns, c.log[li].text); l != nil {
				l.pod = "p"
				b.line(l)
			}
		}
		for ; si < len(c.scrapes) && c.scrapes[si].At <= now; si++ {
			b.scrape("p", c.scrapes[si])
		}
		b.entries(es)
		ch := b.finish(now)
		if see != nil {
			see(b, now, ch)
		}
	}
	return b
}

func opdwDump(b *opdwBook, from int64) string {
	var s strings.Builder
	for _, p := range b.passes {
		if p.Start < from {
			continue
		}
		fmt.Fprintf(&s, "%8.2f ±%4d %7.0fms %-7s %-16s %-14s %-8s %-7s [%s] %s | %s | %v | %s\n", float64(p.Start-from)/1000, (p.hi-p.lo)/2, p.DurMs, p.How, p.Controller, p.Object, p.Class, p.Tone,
			p.Why.Kind, opdwCut(p.Why.Text, 90), opdwCut(p.Did, 140), p.Why.Candidates, p.Requeue)
	}
	return s.String()
}

func TestOpdWatchDump(t *testing.T) {
	name := os.Getenv("OPDW")
	if name == "" {
		t.Skip("OPDW=ps to look at one")
	}
	c := opdwReadCapture(t, name)
	b := opdwReplay(t, c, strings.TrimSuffix(name, "err"), nil)
	from := c.scrapes[0].At
	if os.Getenv("OPDW_ALL") != "" {
		from = 1
	}
	fmt.Println(opdwDump(b, from))
	end := c.scrapes[len(c.scrapes)-1].At
	for _, v := range []any{b.tiles(end), b.errors(0), b.loops(end), b.queues()} {
		j, _ := json.MarshalIndent(v, "", " ")
		fmt.Println(string(j))
	}
}

// ---------------------------------------------------------------- the log

func opdwLogOf(t *testing.T, path string) (out []*opdwLine) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f opdwFolder
	for _, text := range strings.Split(string(b), "\n") {
		if l := f.take(1, text); l != nil {
			out = append(out, l)
		}
	}
	return out
}

func opdwHas(t *testing.T, what, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("%s: %q is not in %q", what, w, got)
		}
	}
}

func TestOpdWatchLines(t *testing.T) {
	// PXC's console format; "name" is there twice, and the first is the object.
	l := opdwReadLine(0, `2026-12-23T05:25:10.559Z	INFO	add new job	{"controller": "pxc-controller", "controllerGroup": "pxc.percona.com", "controllerKind": "PerconaXtraDBCluster", "PerconaXtraDBCluster": {"name":"odpxc","namespace":"default"}, "namespace": "default", "name": "odpxc", "reconcileID": "6c7e99a6-77b1-4b6d-b8a8-857828e5904c", "name": "ensure-version/default/odpxc", "schedule": "0 4 * * *"}`)
	if l.Object != "default/odpxc" || l.Controller != "pxc-controller" || l.kind != "PerconaXtraDBCluster" || l.ReconcileID != "6c7e99a6-77b1-4b6d-b8a8-857828e5904c" || l.Msg != "add new job" || l.Level != "info" {
		t.Errorf("%+v", l)
	}
	if got := opdwSays(&l.opdLogLine); got != "add new job (name ensure-version/default/odpxc, schedule 0 4 * * *)" {
		t.Error(got)
	}
	// LOG_STRUCTURED=true: the same as one object, with a secret in it.
	l = opdwReadLine(0, `{"level":"error","ts":1798003470.533,"logger":"users","msg":"Reconciler error","controller":"pxc-controller","controllerKind":"PerconaXtraDBCluster","PerconaXtraDBCluster":{"name":"c","namespace":"n"},"namespace":"n","name":"c","reconcileID":"x","password":"hunter2hunter2","error":"dial root:s3cr3t-pw@tcp(10.0.0.1:3306): refused","stacktrace":"main.main\n\t/go/src/a.go:1"}`)
	if l.Object != "n/c" || l.Logger != "users" || l.Level != "error" || l.trace == "" {
		t.Errorf("%+v", l)
	}
	if all := string(mustJSON(l.opdLogLine)); strings.Contains(all, "hunter2") || strings.Contains(all, "s3cr3t") || strings.Contains(all, "stacktrace") {
		t.Errorf("shown: %s", all)
	}
	opdwHas(t, "error", l.Err, "refused")

	// Percona's PostgreSQL operator: its error's own stack is in the line, zap's follows on the next ones.
	n := 0
	for _, l := range opdwLogOf(t, "testdata/logsummary/kg-pg-restore/operator.log") {
		if l.Msg != "Reconciler error" {
			if strings.HasPrefix(l.Raw, "sigs.k8s.io") || strings.HasPrefix(l.Raw, "\t") {
				t.Fatalf("a stack trace became a line of its own: %s", l.Raw)
			}
			continue
		}
		if n++; n > 1 {
			continue
		}
		opdwHas(t, "folded", l.Raw, "Reconciler error", "\nsigs.k8s.io/controller-runtime/", "controller.go:")
		if strings.Contains(l.Raw, "errorVerbose") {
			t.Error("the trace is there twice")
		}
		if o := opdwOriginOf(l.trace); o != (opdwOrigin{"updateStatus", "pgcluster.(*PGClusterReconciler).getHost", "percona/controller/pgcluster/status.go", 49}) {
			t.Errorf("origin %+v", o)
		}
	}
	if n < 5 {
		t.Errorf("%d errors", n)
	}

	// CloudNativePG writes JSON, Crunchy key=value.
	for path, want := range map[string]string{"kg-cnpg-backup": "cluster", "kg-pgo-failover": "postgrescluster"} {
		b := newOpdwBook()
		b.operator(map[string]string{"cluster": "cnpg", "postgrescluster": "pgo"}[want], "")
		for i, l := range opdwLogOf(t, "testdata/logsummary/"+path+"/operator.log") {
			if ns := k8sOwnTime(l.Raw, time.Time{}); ns > 0 {
				l.At = ns / 1e6
			} else {
				l.At = int64(i)
			}
			b.line(l)
		}
		b.finish(0)
		seen := 0
		for _, p := range b.passes {
			if p.Controller == want && p.ReconcileID != "" && strings.Contains(p.Object, "/") {
				seen++
			}
		}
		if seen < 5 || !b.watches(want, "Pod") || b.watches(want, "Ingress") {
			t.Errorf("%s: %d passes of %s, watches %v", path, seen, want, b.kinds[want])
		}
		if want == "cluster" {
			g := b.errors(0)
			if len(g) == 0 {
				t.Fatal("no errors")
			}
			for _, x := range g {
				if x.Controller == "plugin" && x.File == "internal/controller/plugin_controller.go" {
					return
				}
			}
			t.Errorf("no error says where it is from: %+v", g[0])
		}
	}
}

func TestOpdWatchErrorKey(t *testing.T) {
	a := opdwErrorKey(`get primary: dial tcp 10.42.1.14:33062: i/o timeout on "cluster1-pxc-1" (attempt 3, id 26f6aa11-0000-4000-8000-0123456789ab)`)
	b := opdwErrorKey(`get primary: dial tcp 10.42.0.9:33062: i/o timeout on "cluster1-pxc-0" (attempt 17, id 77d42ceb-4324-4fe9-913b-3b25a413506b)`)
	if a != b || a != `get primary: dial tcp <address>: i/o timeout on "…" (attempt <n>, id <id>)` {
		t.Errorf("%s\n%s", a, b)
	}
	a = opdwErrorKey(`ping mongo: context deadline exceeded, current topology: { Type: ReplicaSetNoPrimary, Servers: [{ Addr: a:27017, Type: Unknown }, ] }`)
	b = opdwErrorKey(`ping mongo: context deadline exceeded, current topology: { Type: ReplicaSetNoPrimary, Servers: [{ Addr: a:27017, Type: RSSecondary, Average RTT: 1234 }, ] }`)
	if a != b || a != "ping mongo: context deadline exceeded, current topology: {…}" {
		t.Errorf("%s\n%s", a, b)
	}
	if got := opdwErrorText(`Service "db-0" not found since 2026-12-23T04:50:33.8Z`); got != `Service "db-<n>" not found since <time>` {
		t.Error(got)
	}
}

// ---------------------------------------------------------------- the metrics

func TestOpdWatchRuns(t *testing.T) {
	text := func(count, sum, errs, active, longest float64, b1, b2, inf float64) []byte {
		return []byte(fmt.Sprintf(`# HELP x
controller_runtime_active_workers{controller="c"} %g
controller_runtime_reconcile_total{controller="c",result="error"} %g
controller_runtime_reconcile_total{controller="c",result="requeue_after"} %g
controller_runtime_reconcile_time_seconds_bucket{controller="c",le="0.1"} %g
controller_runtime_reconcile_time_seconds_bucket{controller="c",le="1"} %g
controller_runtime_reconcile_time_seconds_bucket{controller="c",le="+Inf"} %g
controller_runtime_reconcile_time_seconds_sum{controller="c"} %g
controller_runtime_reconcile_time_seconds_count{controller="c"} %g
workqueue_longest_running_processor_seconds{controller="c",name="c"} %g
`, active, errs, count-errs, b1, b2, inf, sum, count, longest))
	}
	since := map[string]*opdwCtlSince{}
	var was *opdwScrape
	step := func(at int64, b []byte) []opdwRun {
		s, ok := opdwParseMetrics(b, at)
		if !ok {
			t.Fatal("not metrics")
		}
		r := opdwRuns(was, s, since)
		was = s
		return r
	}
	if r := step(1000, text(10, 5, 0, 0, 0, 10, 10, 10)); len(r) != 0 {
		t.Errorf("the first reading made %v", r)
	}
	// Running since 0.3 s, then over: it started between 1.4 and 1.7 s.
	step(2000, text(10, 5, 0, 1, 0.3, 10, 10, 10))
	r := step(3000, text(11, 5.8, 0, 0, 0, 10, 11, 11))
	if len(r) != 1 || math.Abs(r[0].DurMs-800) > 0.01 || r[0].Lo != 1200 || r[0].Hi != 1700 || r[0].Result != "requeue_after" {
		t.Errorf("%+v", r)
	}
	// Two in a second, a short one and a long one: 50 ms and 550 ms in the middle of their buckets.
	r = step(4000, text(13, 6.4, 1, 0, 0, 11, 13, 13))
	if len(r) != 2 || math.Abs(r[0].DurMs+r[1].DurMs-600) > 0.01 || r[0].DurMs > 100 || r[0].Result != "error" || r[1].Hi > 4000 {
		t.Errorf("%+v", r)
	}
	// The operator started again.
	if r = step(5000, text(1, 0.1, 0, 0, 0, 1, 1, 1)); len(r) != 0 {
		t.Errorf("%+v", r)
	}
	if _, ok := opdwParseMetrics([]byte("process_cpu_seconds_total 1\n"), 1); ok {
		t.Error("that is not a controller's")
	}
}

func TestOpdWatchClock(t *testing.T) {
	var c opdwClock
	for i := int64(0); i < 20; i++ {
		our := 1_000_000 + i*1037
		c.saw((our+20)/1000*1000, our, our+40) // the same clock
	}
	if c.ahead() != 0 {
		t.Errorf("%d", c.ahead())
	}
	c = opdwClock{}
	for i := int64(0); i < 20; i++ {
		our := 1_000_000 + i*1037
		c.saw((our+7520)/1000*1000, our, our+40)
	}
	if d := c.ahead(); d < 7400 || d > 7600 {
		t.Errorf("%d, not 7500", d)
	}
}

// ---------------------------------------------------------------- passes, from real operators

func opdwNear(t *testing.T, b *opdwBook, at int64) *opdwPass {
	t.Helper()
	var best *opdwPass
	for _, p := range b.passes {
		if best == nil || k8sAbs(p.Start-at) < k8sAbs(best.Start-at) {
			best = p
		}
	}
	return best
}

func k8sAbs(n int64) int64 { return max(n, -n) }

func TestOpdWatchSizeAndFight(t *testing.T) {
	c := opdwReadCapture(t, "ps")
	b := opdwReplay(t, c, "ps", nil)
	from := c.scrapes[0].At
	var got []string
	loops := 0
	for _, p := range b.passes {
		if p.Start < from {
			continue
		}
		got = append(got, p.Class+": "+p.Why.Kind+": "+p.Why.Text+" => "+p.Did)
		if p.DurMs < 1000 || p.DurMs > 2500 || p.Object != "default/odps" || p.Why.How != "inferred" {
			t.Errorf("%+v", p.opdPass)
		}
		if strings.Contains(p.Did, "metadata.labels.odfight") {
			loops++
			if p.Calls[0].Text == "" || p.Chain[1].How != "inferred" {
				t.Errorf("a change without a name is told as sure: %+v", p.Calls)
			}
		}
	}
	all := strings.Join(got, "\n")
	opdwHas(t, "passes", all,
		"quiet: forced: Forced from DBCanvas (annotation) => No change",
		"changes: change: spec.proxy.haproxy.size 3 → 2 (by kubectl) => Updated StatefulSet odps-haproxy: spec.replicas 3 → 2 and 1 more",
		"changes: change: spec.proxy.haproxy.size 2 → 3 (by kubectl) => Updated StatefulSet odps-haproxy: spec.replicas 2 → 3 and 1 more",
		"change: The operator's own change to PerconaServerMySQL odps",
		"quiet: requeue: Resync, every 5 s => No change")
	if n := strings.Count(all, "spec.proxy.haproxy.size 3 → 2"); n != 1 {
		t.Errorf("one change woke %d passes:\n%s", n, all)
	}
	// 31 passes ended while it was read, by the operator's own count.
	if want := int(c.scrapes[len(c.scrapes)-1].C["ps-controller"].Count - c.scrapes[0].C["ps-controller"].Count); len(got) != want {
		t.Errorf("%d passes, the operator counted %d", len(got), want)
	}
	if loops != 6 {
		t.Errorf("the label was taken off in %d passes", loops)
	}
	end := c.scrapes[len(c.scrapes)-1].At
	l := b.loops(end)
	if len(l) != 1 {
		t.Fatalf("%d loops: %+v", len(l), l)
	}
	if l[0].Field != "metadata.labels.odfight" || l[0].Name != "odps-haproxy" || l[0].Count != 6 || strings.Join(l[0].Managers, " ") != "percona-server-mysql-operator kubectl-label" {
		t.Errorf("%+v", l[0])
	}
	opdwHas(t, "loop", l[0].Text, "StatefulSet odps-haproxy has been updated on", "the MySQL operator and kubectl-label are fighting over metadata.labels.odfight")
	ti := b.tiles(end)
	if ti.PerMin == nil || *ti.PerMin < 8 || *ti.PerMin > 12 || ti.PassP95Of != "ps-controller" || ti.Errors10m != 0 || ti.Queue == nil {
		t.Errorf("%s", mustJSON(ti))
	}
}

func TestOpdWatchErrors(t *testing.T) {
	c := opdwReadCapture(t, "pserr")
	b := opdwReplay(t, c, "ps", nil)
	from, end := c.scrapes[0].At, c.scrapes[len(c.scrapes)-1].At
	var errs []*opdwPass
	for _, p := range b.passes {
		if p.Start > from && p.Class == "errors" {
			errs = append(errs, p)
		}
	}
	if len(errs) != 12 {
		t.Fatalf("%d errors, the operator counted 12", len(errs))
	}
	opdwHas(t, "first", errs[0].Why.Text, "spec.proxy.haproxy.resources", "(by kubectl)")
	opdwHas(t, "second", errs[1].Why.Text, "Retry after an error")
	opdwHas(t, "last", errs[11].Why.Text, "Retry after an error (11 in a row, waits 5.1s)")
	for i, p := range errs {
		if p.ReconcileID == "" || p.DurMs < 300 || p.DurMs > 1000 || p.Did != p.Err || !strings.HasPrefix(p.Requeue, "after ") || p.Tone != "danger" {
			t.Errorf("%+v", p.opdPass)
		}
		if i > 0 && errs[i-1].end() > p.Start+2 {
			t.Errorf("pass %d started before the one before it ended", i)
		}
	}
	g := b.errors(from)
	if len(g) != 1 || g[0].Count != 12 || g[0].Step != "reconcileHAProxy" || g[0].File != "pkg/k8s/utils.go" || len(g[0].Passes) != 12 || g[0].First >= g[0].Last {
		t.Fatalf("%s", mustJSON(g))
	}
	if g[0].Passes[0] != errs[11].ID {
		t.Error("the newest pass is not first")
	}
	if ti := b.tiles(end); ti.Errors10m != 12 || ti.Commonest == "" {
		t.Errorf("%s", mustJSON(ti))
	}
	if l := b.loops(end); len(l) != 0 {
		t.Errorf("errors are no loop: %+v", l)
	}
}

func TestOpdWatchQuiet(t *testing.T) {
	for name, ctl := range map[string]string{"pxc": "pxc-controller", "psmdb": "psmdb-controller", "pg": "perconapgcluster"} {
		c := opdwReadCapture(t, name)
		sent := map[string]int{}
		b := opdwReplay(t, c, name, func(_ *opdwBook, _ int64, ch []*opdwPass) {
			for _, p := range ch {
				sent[p.ID]++
			}
		})
		from := c.scrapes[0].At
		var now []*opdPass
		forced := 0
		for _, p := range b.passes {
			if sent[p.ID] == 0 {
				t.Errorf("%s: nobody was told of %s", name, p.ID)
			}
			if p.Start < from-1000 {
				continue
			}
			now = append(now, &p.opdPass)
			if p.Class != "quiet" || p.Object == "" {
				t.Errorf("%s: %+v", name, p.opdPass)
			}
			if p.Why.Kind == "forced" {
				forced++
				if p.Controller != ctl {
					t.Errorf("%s was forced", p.Controller)
				}
			}
		}
		if forced != 1 {
			t.Errorf("%s: %d passes were forced", name, forced)
		}
		if name == "pg" {
			continue // it runs only when something changed
		}
		if p := b.period(ctl); p != 5000 {
			t.Errorf("%s comes back every %g ms", name, p)
		}
		rows, folded := opdwList(now, opdwFilter{})
		if len(rows) != 3 || folded != len(now)-3 || rows[0].Fold+rows[2].Fold != len(now)-1 || rows[1].Why.Kind != "forced" || len(rows[0].FoldIDs) != rows[0].Fold || rows[0].FoldFrom >= rows[0].Start {
			t.Errorf("%s: %d rows, %d folded of %d: %s", name, len(rows), folded, len(now), mustJSON(rows))
		}
		if rows, _ := opdwList(now, opdwFilter{All: true}); len(rows) != len(now) || rows[0].Fold != 0 {
			t.Errorf("all: %d", len(rows))
		}
		if rows, _ := opdwList(now, opdwFilter{Class: "errors"}); len(rows) != 0 {
			t.Errorf("errors: %d", len(rows))
		}
	}
}

func TestOpdWatchTraced(t *testing.T) {
	c := opdwReadCapture(t, "ps")
	last := opdPass{ID: "t1", How: "traced", Controller: "ps-controller", Object: "default/odps", DurMs: -1}
	b := opdwReplay(t, c, "ps", nil)
	like := opdwNear(t, b, c.scrapes[0].At+30_000)
	n := len(b.passes)
	last.Start = like.Start
	b.takeTraced(last)
	last.DurMs, last.Steps = like.DurMs, []opdStepRun{{Name: "HAProxy", DurUS: 5000}}
	b.takeTraced(last)
	b.finish(like.Start + 5000)
	p := b.byID["t1"]
	if p == nil || len(b.passes) != n || b.byID[like.ID] != nil || len(b.gone) != 1 || !p.run {
		t.Fatalf("%d passes, were %d; gone %v", len(b.passes), n, b.gone)
	}
	opdwHas(t, "why", p.Why.Text, "spec.proxy.haproxy.size 3 → 2")
	if p.ReconcileID != like.ReconcileID || p.How != "traced" || len(b.full(p).Log) == 0 || !strings.Contains(p.Did, "StatefulSet") {
		t.Errorf("%+v", p.opdPass)
	}
	if ti := b.tiles(like.Start + 5000); ti.SlowStep == nil || ti.SlowStep.Name != "HAProxy" {
		t.Errorf("%s", mustJSON(ti))
	}
	// The tracer never saw it return; the operator's log says why.
	last.Err, last.Did, last.Class, last.Tone = opdTraceNoEnd+": a panic went through it, or the markers were off", "", "errors", "danger"
	p.group.failed = &opdwLine{opdLogLine: opdLogLine{Msg: "Reconciler error", Err: "panic: runtime error: nil pointer dereference [recovered]"}}
	b.takeTraced(last)
	b.finish(like.Start + 6000)
	if p.Err != p.group.failed.Err || !strings.Contains(p.Did, "nil pointer") {
		t.Errorf("%q %q", p.Err, p.Did)
	}
}

func TestOpdWatchWithoutMetrics(t *testing.T) {
	c := opdwReadCapture(t, "ps")
	first := c.scrapes[0].At
	for _, s := range c.scrapes {
		s.C = map[string]*opdwCtlMetrics{}
	}
	b := opdwReplay(t, c, "ps", func(b *opdwBook, _ int64, _ []*opdwPass) { b.metrics, b.pods = false, map[string]*opdwPodSeen{} })
	var did []string
	for _, p := range b.passes {
		if p.Start > first {
			did = append(did, p.Why.Text+" => "+p.Did)
		}
	}
	opdwHas(t, "passes", strings.Join(did, "\n"), "Updated StatefulSet odps-haproxy: spec.replicas 3 → 2", "Updated StatefulSet odps-haproxy: spec.replicas 2 → 3")
	if ti := b.tiles(first + 190_000); ti.PerMin != nil || ti.Queue != nil {
		t.Errorf("made up: %s", mustJSON(ti))
	}
}

func TestOpdWatchBounds(t *testing.T) {
	b := newOpdwBook()
	b.operator("pxc", "")
	began := time.Now()
	for i := 0; i < 12_000; i++ {
		id := fmt.Sprintf("id-%d", i)
		b.line(&opdwLine{opdLogLine: opdLogLine{At: int64(i) * 100, Level: "info", Msg: "m", Controller: "pxc-controller", Object: "a/b", ReconcileID: id}, pod: "p"})
		b.line(&opdwLine{opdLogLine: opdLogLine{At: int64(i)*100 + 5, Level: "info", Msg: "n", Controller: "pxc-controller", Object: "a/b", ReconcileID: id}, pod: "p"})
		b.entries([]k8sEntry{{Seq: int64(i + 1), T: int64(i) * 100, Op: jMod, Kind: "Pod", Namespace: "a", Name: "b-0", UID: "u"}})
		if i%10 == 0 {
			b.finish(int64(i) * 100)
			b.fresh = nil
		}
	}
	b.finish(12_000 * 100)
	if len(b.passes) > opdwPassMax*11/10 || len(b.lines) > opdwLineMax*11/10 || len(b.changes) > opdwChangeMax*11/10 || len(b.byID) != len(b.passes) || len(b.groups) != len(b.passes) {
		t.Errorf("%d passes, %d by id, %d groups, %d lines, %d changes", len(b.passes), len(b.byID), len(b.groups), len(b.lines), len(b.changes))
	}
	t.Logf("12000 passes in %v", time.Since(began).Round(time.Millisecond))
	began = time.Now()
	b.tiles(12_000 * 100)
	b.errors(0)
	b.loops(12_000 * 100)
	if d := time.Since(began); d > time.Second {
		t.Errorf("a summary takes %v", d) // a few ms on an idle machine
	}
}

// ---------------------------------------------------------------- finding it

func TestOpdWatchPods(t *testing.T) {
	pod := func(name, containers string) k3dRawItem {
		var it k3dRawItem
		if err := json.Unmarshal([]byte(`{"kind":"Pod","apiVersion":"v1","metadata":{"namespace":"op","name":"`+name+`"},"spec":{"containers":`+containers+`},"status":{"phase":"Running","podIP":"10.42.0.9"}}`), &it); err != nil {
			t.Fatal(err)
		}
		return it
	}
	dep := func(name, more string) k3dRawItem {
		var it k3dRawItem
		json.Unmarshal([]byte(`{"kind":"Deployment","apiVersion":"apps/v1","metadata":{"namespace":"op","name":"`+name+`"`+more+`},"spec":{"replicas":1}}`), &it)
		return it
	}
	m := &k8sMoment{Items: []k3dRawItem{
		dep("percona-xtradb-cluster-operator", ""), pod("percona-xtradb-cluster-operator-56ccf446df-8pwwm", `[{"name":"dbcanvas-debug-watchdog","image":"x:1"},{"name":"percona-xtradb-cluster-operator","image":"percona/percona-xtradb-cluster-operator:1.20.0","args":["exec","/x","--listen=:40000","--","--leader-elect=false"],"ports":[{"name":"delve","containerPort":40000},{"name":"metrics","containerPort":8080}]}]`),
		dep("cnpg-controller-manager", ""), pod("cnpg-controller-manager-6b9f78f594-abcde", `[{"name":"manager","image":"ghcr.io/cloudnative-pg/cloudnative-pg:1.30.0@sha256:12","args":["controller","--metrics-bind-address=:8443","--metrics-secure=true"]}]`),
		dep("everest-operator", ""), pod("everest-operator-7f9d9c7bd4-zzzzz", `[{"name":"kube-rbac-proxy","image":"p:1"},{"name":"manager","image":"everest:1.8","args":["--metrics-bind-address=127.0.0.1:8080"]}]`),
		dep("pgo", ""),
		dep("coredns", ""), pod("percona-xtradb-cluster-operator-notes-1", `[{"name":"a","image":"a"}]`),
	}}
	got := opdwPodsOf(m)
	if len(got) != 4 {
		t.Fatalf("%+v", got)
	}
	by := map[string]opdwPod{}
	for _, p := range got {
		by[p.Op] = p
	}
	if p := by["pxc"]; p.Container != "percona-xtradb-cluster-operator" || p.Version != "1.20.0" || len(p.Metrics) != 1 || p.Metrics[0] != (opdwEndpoint{"http", "8080"}) {
		t.Errorf("%+v", p)
	}
	if p := by["cnpg"]; p.Version != "1.30.0" || p.Metrics[0] != (opdwEndpoint{"https", "8443"}) {
		t.Errorf("%+v", p)
	}
	if p := by["everest"]; p.Container != "manager" || p.NoMetrics == "" {
		t.Errorf("%+v", p)
	}
	if s, why := opdwStateOf(got); s != "missing" || !strings.Contains(why, "pgo has no pod") {
		t.Error(s, why)
	}
	if ns, name := opdwByIP(m, "10.42.0.9"); ns != "op" || name == "" {
		t.Error(ns, name)
	}
}

func TestOpdWatchFieldOwners(t *testing.T) {
	raw := json.RawMessage(`{"metadata":{"managedFields":[{"manager":"op","fieldsV1":{"f:spec":{"f:replicas":{},"f:template":{"f:spec":{"f:containers":{"k:{\"name\":\"db\"}":{".":{},"f:image":{}}}}}}}},
		{"manager":"kubectl-scale","fieldsV1":{"f:spec":{"f:replicas":{}}}},{"manager":"other","fieldsV1":{"f:metadata":{"f:annotations":{"f:percona.com/x":{}}}}}]}}`)
	for path, want := range map[string]string{"spec.replicas": "op kubectl-scale", "metadata.annotations[percona.com/x]": "other", "spec.template.spec.containers[db].image": "op", "spec.none": ""} {
		if got := strings.Join(opdwFieldOwners(raw, path), " "); got != want {
			t.Errorf("%s: %q, not %q", path, got, want)
		}
	}
}

// ---------------------------------------------------------------- the whole of it, on a cluster that is not one

type opdwFakeOperator struct {
	*k8sFakeAPI
	mu     sync.Mutex
	count  int
	refuse int // the status /metrics gets
	lines  chan string
}

func (f *opdwFakeOperator) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasSuffix(r.URL.Path, "/proxy/metrics"):
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.refuse != 0 {
			http.Error(w, "Unauthorized", f.refuse)
			return
		}
		f.count++
		fmt.Fprintf(w, `controller_runtime_active_workers{controller="pxc-controller"} 0
controller_runtime_reconcile_total{controller="pxc-controller",result="requeue_after"} %d
controller_runtime_reconcile_time_seconds_sum{controller="pxc-controller"} %g
controller_runtime_reconcile_time_seconds_count{controller="pxc-controller"} %d
workqueue_depth{controller="pxc-controller",name="pxc-controller"} 2
`, f.count, float64(f.count)*0.01, f.count)
	case strings.HasSuffix(r.URL.Path, "/log"):
		w.(http.Flusher).Flush()
		for {
			select {
			case l := <-f.lines:
				fmt.Fprintln(w, time.Now().UTC().Format(time.RFC3339Nano)+" "+l)
				w.(http.Flusher).Flush()
			case <-r.Context().Done():
				return
			}
		}
	default:
		f.serve(w, r)
	}
}

func TestOpdWatchLive(t *testing.T) {
	was := []time.Duration{opdwIdleStop, opdwScrapeGap, opdwTick, opdwFind, opdwTilesGap}
	opdwIdleStop, opdwScrapeGap, opdwTick, opdwFind, opdwTilesGap = 700*time.Millisecond, 60*time.Millisecond, 20*time.Millisecond, 50*time.Millisecond, 200*time.Millisecond
	defer func() {
		opdwIdleStop, opdwScrapeGap, opdwTick, opdwFind, opdwTilesGap = was[0], was[1], was[2], was[3], was[4]
	}()
	f := &opdwFakeOperator{k8sFakeAPI: newK8sFakeAPI(t), lines: make(chan string, 10)}
	f.kinds = append(f.kinds, k8sResource{"pxc.percona.com", "v1", "perconaxtradbclusters", "PerconaXtraDBCluster"})
	f.Put("PerconaXtraDBCluster", "default", "c1", `{"spec":{"pxc":{"size":3}}}`)
	f.Put("Deployment", "default", "percona-xtradb-cluster-operator", `{"spec":{"replicas":1}}`)
	f.Put("Pod", "default", "percona-xtradb-cluster-operator-56ccf446df-8pwwm", `{"spec":{"containers":[{"name":"percona-xtradb-cluster-operator","image":"p:1.20.0"}]},"status":{"phase":"Running","podIP":"10.42.0.9"}}`)
	srv := httptest.NewServer(f)
	defer srv.Close()

	id := "kc:opdwatch"
	a := newTestApp(t)
	src := &k8sSource{ID: id, Kind: "kc", Label: "a cluster", a: a}
	src.target = &k8sWatchTarget{ID: id, Label: src.Label, Dir: t.TempDir(), Connect: func(context.Context) (*k8sAPI, error) {
		return &k8sAPI{base: srv.URL, hc: &http.Client{}, bearer: "fake-token"}, nil
	}}
	defer k8sStopWatchers(id)

	w, err := a.opdWatcherFor(src)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := a.opdWatcherFor(src); again != w {
		t.Error("two watchers for one cluster")
	}
	var mu sync.Mutex
	got := map[string]int{}
	var pass *opdPass
	stop := w.Subscribe(func(kind string, v any) {
		mu.Lock()
		defer mu.Unlock()
		got[kind]++
		w.Queues() // what a subscriber may do
		if p, ok := v.(*opdPass); ok && p.ReconcileID == "abc" {
			pass = p
		}
	})
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			mu.Lock()
			yes := ok()
			mu.Unlock()
			if yes {
				return
			}
		}
		t.Fatalf("no %s: %v, %s", what, got, mustJSON(w.sources()))
	}
	until("passes", func() bool { return got["pass"] > 3 && got["passes"] > 0 && got["queues"] > 0 })
	f.lines <- `2026-12-23T05:25:10.559Z	ERROR	Reconciler error	{"controller": "pxc-controller", "controllerKind": "PerconaXtraDBCluster", "PerconaXtraDBCluster": {"name":"c1","namespace":"default"}, "namespace": "default", "name": "c1", "reconcileID": "abc", "error": "no \"x\""}`
	until("the line's pass", func() bool { return pass != nil && got["oplog"] > 0 })
	if pass.Object != "default/c1" || pass.Class != "errors" || pass.Err != `no "x"` {
		t.Errorf("%+v", pass)
	}

	ask := func(h func(*App, http.ResponseWriter, *http.Request), query string) (int, map[string]any) {
		r := withPrincipal(httptest.NewRequest("GET", "/x?"+query, nil), principal{User: User{Username: "tester"}})
		rec := httptest.NewRecorder()
		h(a, rec, r.WithContext(context.WithValue(r.Context(), k8sSourceKey{}, src)))
		var out map[string]any
		json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	code, page := ask((*App).handleOpdPasses, "all=1&n=5")
	if code != 200 || len(page["passes"].([]any)) != 5 || len(page["errors"].([]any)) != 1 || page["loops"] == nil {
		t.Errorf("%d %v", code, page)
	}
	if s := string(mustJSON(page["state"])); !strings.Contains(s, `"metrics":true`) || !strings.Contains(s, `"pod":"running"`) || !strings.Contains(s, `"log":true`) {
		t.Error(s)
	}
	if code, p := ask((*App).handleOpdPass, "id="+pass.ID); code != 200 || len(p["log"].([]any)) != 1 || p["story"] == "" {
		t.Errorf("%d %v", code, p)
	}
	if code, _ := ask((*App).handleOpdPass, "id=nope"); code != 404 {
		t.Errorf("%d", code)
	}
	if ns, name := w.PodByIP("10.42.0.9"); ns != "default" || !strings.HasPrefix(name, "percona-") {
		t.Error(ns, name)
	}

	// A change by somebody else is why the next pass runs.
	f.Put("PerconaXtraDBCluster", "default", "c1", `{"spec":{"pxc":{"size":5}}}`)
	until("the change", func() bool {
		return strings.Contains(w.Why("pxc-controller", "default/c1", time.Now().UnixMilli()).Text, "spec.pxc.size 3 → 5") || strings.Contains(string(mustJSON(w.lastWhy())), "spec.pxc.size 3 → 5")
	})

	f.mu.Lock()
	f.refuse = 401
	f.mu.Unlock()
	until("a word on the metrics", func() bool { s := w.sources(); return !s.Metrics && s.MetricsWhy != "" })

	stop()
	select {
	case <-w.done:
	case <-time.After(10 * time.Second):
		t.Fatal("it goes on with nobody reading")
	}
	k8sWatchers.Lock()
	kw := k8sWatchers.m[id]
	k8sWatchers.Unlock()
	kw.mu.Lock()
	defer kw.mu.Unlock()
	if kw.holds != 0 {
		t.Error("it still holds the cluster's watcher")
	}
}

// lastWhy lists why the newest passes ran.
func (w *opdWatcher) lastWhy() (out []string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, p := range w.book.passes[max(0, len(w.book.passes)-100):] {
		out = append(out, p.Why.Text)
	}
	return out
}

// A pass that logged an error and went on is among the errors when it was traced, as when it was not;
// and a run of the metrics that began a while before its first marker was reached is the same pass.
// An operator that goes on after an error writes it at the info level: the pass and the numbers above
// the list say the same about it.
func TestOpdWatchErrorAtInfo(t *testing.T) {
	b := newOpdwBook()
	b.objects = func(string) []string { return nil }
	b.item = func(string) *k3dRawItem { return nil }
	at := int64(1_798_008_888_349)
	line := func(id, msg, err string, after int64) {
		b.line(&opdwLine{opdLogLine: opdLogLine{At: at + after, Level: k8sLevelInfo, Msg: msg, Err: err, Controller: "pxc-controller", Object: "default/cluster1", ReconcileID: id}})
	}
	line("a1", "reconcile replication error", "get primary pxc pod: failed to get proxy connection", 0)
	line("b2", "Created a new mysql key", "", 5000)
	b.finish(at + 30000)
	classes := map[string]string{}
	for _, p := range b.passes {
		classes[p.ReconcileID] = p.Class + " " + p.Tone
	}
	if classes["a1"] != "errors warn" && classes["a1"] != "errors danger" || classes["b2"] != "changes ok" {
		t.Errorf("classes %v", classes)
	}
	if tiles := b.tiles(at + 30000); tiles.Errors10m != 1 || !strings.Contains(tiles.Commonest, "reconcile replication error") {
		t.Errorf("tiles: %d errors, %q", tiles.Errors10m, tiles.Commonest)
	}
}

func TestOpdWatchTracedLate(t *testing.T) {
	b := newOpdwBook()
	b.objects = func(string) []string { return nil }
	b.item = func(string) *k3dRawItem { return nil }
	at := int64(1_798_008_888_349)
	b.takeTraced(opdPass{ID: "t1", How: "traced", Controller: "psmdb-controller", Object: "default/odpsmdb", Start: at, DurMs: 26855, Class: "changes", Tone: "ok", Did: "Updated the status of PerconaServerMongoDB odpsmdb"})
	b.ran("p", []opdwRun{{Controller: "psmdb-controller", Lo: at - 9500, Hi: at - 8500, DurMs: 36944, Result: "requeue_after", At: at + 28800}})
	b.line(&opdwLine{opdLogLine: opdLogLine{At: at + 22000, Level: k8sLevelError, Msg: "FULL CLUSTER CRASH", Err: "ping mongo: context deadline exceeded", Controller: "psmdb-controller", Object: "default/odpsmdb", ReconcileID: "8f75"}})
	b.finish(at + 30000)
	if len(b.passes) != 1 {
		t.Fatalf("%d passes, it was one", len(b.passes))
	}
	p := b.passes[0]
	if p.Class != "errors" || p.Tone != "warn" || p.Err != "" || !strings.Contains(p.Did, "FULL CLUSTER CRASH") || !strings.Contains(p.Did, "Updated the status") {
		t.Errorf("%+v", p.opdPass)
	}
	if g := b.errors(0); len(g) != 1 || !strings.Contains(g[0].Sample, "FULL CLUSTER CRASH") {
		t.Errorf("errors %s", mustJSON(g))
	}
}

// A halted operator says nothing of its queues: what waits is what changed since.
func TestOpdWatchWaiting(t *testing.T) {
	b := newOpdwBook()
	b.operator("psmdb", "")
	b.objects = func(kind string) []string {
		if kind == "PerconaServerMongoDB" {
			return []string{"default/a", "default/b"}
		}
		return nil
	}
	b.item = func(string) *k3dRawItem { return nil }
	e := func(t int64, name string) k8sEntry {
		return k8sEntry{T: t, Op: jMod, Kind: "PerconaServerMongoDB", Namespace: "default", Name: name}
	}
	b.changes = []k8sEntry{e(10, "b"), e(20, "a"), e(30, "a")}
	if q := b.queues(); len(q) != 0 {
		t.Errorf("it runs: %+v", q)
	}
	b.halt = 15
	if q := b.queues(); len(q) != 1 || q[0].Depth != 1 {
		t.Errorf("halted: %+v", q)
	}
}

// After a restart of DBCanvas the operator's log is read from its past: the passes that were traced
// then are not listed a second time from it.
func TestOpdWatchKeptBefore(t *testing.T) {
	b := newOpdwBook()
	b.objects = func(string) []string { return nil }
	b.item = func(string) *k3dRawItem { return nil }
	at := int64(1_798_009_724_063)
	b.takeTraced(opdPass{ID: "t1", How: "traced", Controller: "psmdb-controller", Object: "default/odpsmdb", Start: at, DurMs: 47.5, ReconcileID: "08e9", Class: "errors", Tone: "danger", Err: "wrong psmdb options", Did: "wrong psmdb options"})
	b.line(&opdwLine{opdLogLine: opdLogLine{At: at + 60, Level: k8sLevelError, Msg: "Reconciler error", Err: "wrong psmdb options", Controller: "psmdb-controller", Object: "default/odpsmdb", ReconcileID: "08e9"}})
	b.finish(at + 5000)
	if len(b.passes) != 1 || b.passes[0].group == nil {
		t.Fatalf("%d passes", len(b.passes))
	}
	if g := b.errors(0); len(g) != 1 || g[0].Count != 1 {
		t.Errorf("errors %s", mustJSON(g))
	}
}
