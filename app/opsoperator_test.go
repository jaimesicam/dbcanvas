package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func opsOpShow(t *testing.T, v *opsOperatorView) {
	for _, op := range v.Operators {
		t.Logf("## %s %s %s [%s] %d lines %dE %dW\n   %s\n   %s\n   note: %s", op.ID, op.Kind, op.Version, op.Tone, op.Lines, op.Errors, op.Warnings, op.Lead, op.Watches.Text, op.PassNote)
		for _, f := range op.Health {
			t.Logf("   %-14s %-5s %s | %s", f.Label, f.Tone, f.Value, f.Hint)
		}
		for _, p := range op.Passes {
			t.Logf("   pass %s %s/%s [%s] %d/%d+%d every %q gaps %d: %s", p.Controller, p.Obj.Kind, p.Obj.Name, p.Tone, p.Failed, p.Passes, p.Erred, p.Every, len(p.Gaps), p.Text)
			for _, s := range p.Streaks {
				t.Logf("        streak: %s", s.Text)
			}
		}
		for _, o := range op.Owns {
			t.Logf("   owns %s %s %s [%s] %s", o.Obj.Kind, o.Obj.Name, o.State, o.Tone, o.Text)
		}
		for i, g := range op.Groups {
			if i > 45 {
				break
			}
			fr := ""
			if g.Frame != nil {
				fr = fmt.Sprintf(" @%s:%d %s", g.Frame.File, g.Frame.Line, g.Frame.Func)
			}
			t.Logf("   %s x%d %s | %s%s", g.Level, g.Count, opdwCut(g.Message, 260), g.Backoff, fr)
		}
	}
	for _, u := range v.Unserved {
		t.Logf("   UNSERVED %s %s/%s %s: %s", u.Obj.Kind, u.Obj.NS, u.Obj.Name, u.Why, u.Text)
	}
}

// opsOpDump is a capture of nothing but an operator: its objects and its log.
func opsOpDump(t testing.TB, files map[string]string) *opsCase {
	t.Helper()
	f := opFiles{}
	for n, s := range files {
		f[n] = []byte(s)
	}
	c, err := opsOpen("dump:1", f, "")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const opsOpPodYAML = `apiVersion: v1
kind: List
items:
- apiVersion: v1
  kind: Pod
  metadata:
    creationTimestamp: "2026-09-21T18:20:00Z"
    name: %[2]s-7978449844-9wc8k
    namespace: %[1]s
    uid: pod-1
    ownerReferences:
    - apiVersion: apps/v1
      kind: ReplicaSet
      name: %[2]s-7978449844
      uid: rs-1
      controller: true
  spec:
    containers:
    - name: manager
      image: %[3]s
      resources:
        limits:
          memory: 200Mi
  status:
    phase: Running
    containerStatuses:
    - name: manager
      ready: true
      restartCount: %[4]d
      lastState: %[5]s
      state:
        running:
          startedAt: "2026-09-21T18:23:11Z"
`

func opsOpLogCase(t testing.TB, ns, dep, image, log string) *opsCase {
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	return opsOpDump(t, map[string]string{ns + "/pods.yaml": fmt.Sprintf(opsOpPodYAML, ns, dep, image, 0, "{}"), ns + "/" + dep + "-7978449844-9wc8k/manager.log": string(b)})
}

func TestOpsOperatorFixtures(t *testing.T) {
	for _, name := range opsFixtures {
		c := opsFixture(t, name)
		t0 := time.Now()
		v := c.OperatorView()
		t.Logf("==== %s in %s, at %s", name, time.Since(t0), c.At)
		opsOpShow(t, v)
		opsOpSound(t, name, c)
	}
}

// opsOpSound is what holds in every capture.
func opsOpSound(t *testing.T, name string, c *opsCase) {
	t.Helper()
	v := c.OperatorView()
	if len(v.Operators) == 0 {
		t.Errorf("%s: no operator", name)
	}
	b, _ := json.Marshal(v)
	for _, k := range []string{`"groups":null`, `"passes":null`, `"owns":null`, `"health":null`, `"cites":null`, `"ns":null`, `"files":null`, `"unserved":null`} {
		if strings.Contains(string(b), k) {
			t.Errorf("%s: %s", name, k)
		}
	}
	for _, op := range v.Operators {
		seen := map[string]bool{}
		n := 0
		for _, g := range op.Groups {
			if seen[g.ID] {
				t.Errorf("%s: two groups %s", name, g.ID)
			}
			seen[g.ID] = true
			n += g.Count
			sum := 0
			for _, x := range g.Bars {
				sum += x
			}
			if sum != g.Count {
				t.Errorf("%s: the bars of %q hold %d of %d", name, g.Message, sum, g.Count)
			}
			if g.Cite == nil || g.Cite.Line == 0 || g.First == 0 || g.Last < g.First {
				t.Errorf("%s: %q has no line or no time", name, g.Message)
			}
			if g.Obj != nil && len(g.Obj.Name) > 3 && strings.Contains(" "+g.Message+" ", " "+g.Obj.Name+" ") {
				t.Errorf("%s: %q still names %s", name, g.Message, g.Obj.Name)
			}
		}
		if op.Left == 0 && n > op.Lines {
			t.Errorf("%s: %d lines in groups of %d", name, n, op.Lines)
		}
		if op.Lead == "" || op.Tone == "" || op.Version == "" || op.Code == nil {
			t.Errorf("%s: %+v", name, op.Lead)
		}
	}
}

func TestOpsOperatorLab(t *testing.T) {
	dir := opsLabPath("")
	l, _ := filepath.Glob(filepath.Join(dir, "*.tar.gz"))
	if len(l) == 0 {
		t.Skip("no real captures here")
	}
	for _, p := range l {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		f, err := readOpArchive(data)
		if err != nil {
			t.Errorf("%s: %v", p, err)
			continue
		}
		c, err := opsOpen("dump:1", f, "")
		if err != nil {
			t.Errorf("%s: %v", p, err)
			continue
		}
		t0 := time.Now()
		v := c.OperatorView()
		t.Logf("==== %s in %s, at %s", filepath.Base(p), time.Since(t0), c.At)
		opsOpShow(t, v)
		opsOpSound(t, filepath.Base(p), c)
	}
}

func TestOpsOperatorLogs(t *testing.T) {
	const d = "testdata/logsummary/"
	cnpg := opsOpLogCase(t, "cnpg-system", "cnpg-controller-manager", "ghcr.io/cloudnative-pg/cloudnative-pg:1.30.0", d+"kg-cnpg-failover/operator.log")
	pg := opsOpLogCase(t, "default", "percona-postgresql-operator", "percona/percona-postgresql-operator:3.0.0", d+"kg-pg-failover/operator.log")
	pgo := opsOpLogCase(t, "default", "pgo", "registry.developers.crunchydata.com/crunchydata/postgres-operator:ubi9-6.0.3-0", d+"kg-pgo-failover/operator.log")
	ps := opsOpLogCase(t, "default", "percona-server-mysql-operator", "percona/percona-server-mysql-operator:1.2.0", d+"ko-ps-primary-kill/operator.log")
	psmdb := opsOpLogCase(t, "default", "percona-server-mongodb-operator", "percona/percona-server-mongodb-operator:1.23.0", d+"km06-unschedulable/operator.log")
	pxc := opsOpLogCase(t, "default", "percona-xtradb-cluster-operator", "percona/percona-xtradb-cluster-operator:1.20.0", d+"k14-final/operator.log")
	for name, c := range map[string]*opsCase{"cnpg": cnpg, "pg": pg, "pgo": pgo, "ps": ps, "psmdb": psmdb, "pxc": pxc} {
		t.Logf("==== %s", name)
		opsOpShow(t, c.OperatorView())
		opsOpSound(t, name, c)
		if op := c.OperatorView().Operators[0]; op.Kind != name {
			t.Errorf("%s is read as %s", name, op.Kind)
		}
	}
	find := func(c *opsCase, text string) opsMsgGroup {
		for _, g := range c.OperatorView().Operators[0].Groups {
			if strings.Contains(g.Message, text) {
				return g
			}
		}
		t.Errorf("no group with %q", text)
		return opsMsgGroup{}
	}
	g := find(cnpg, "Error while getting server secret for plugin")
	if g.Frame == nil || g.Frame.File != "internal/controller/plugin_controller.go" || g.Frame.Line != 158 || g.Obj == nil || g.Obj.Name != "barman-cloud" || !strings.Contains(g.Message, `Secret "<name>-server-tls" not found`) {
		t.Errorf("%+v %+v", g, g.Frame)
	}
	g = find(pg, "get <name>-pgbouncer service")
	if g.Frame == nil || g.Frame.Line != 49 || g.Obj.Name != "k3d-pg" || g.Count != 9 || len(g.Stack) == 0 {
		t.Errorf("%+v %+v", g, g.Frame)
	}
	if v := pgo.OperatorView().Operators[0]; v.Version != "6.0.3" || v.leads != "leads" {
		t.Errorf("%s %s", v.Version, v.leads)
	}
}

func TestOpsOperatorPace(t *testing.T) {
	at := func(gaps ...int64) []int64 {
		out, x := []int64{1e12}, int64(1e12)
		for _, g := range gaps {
			x += g
			out = append(out, x)
		}
		return out
	}
	for _, x := range []struct {
		gaps []int64
		kind string
		say  string
	}{
		{[]int64{15000, 15020, 14980, 15100, 15000}, "fixed", "every 15 s"},
		{[]int64{5, 10, 20, 41, 80, 161, 322, 640, 1281, 2562, 5120, 10241, 20480, 40960, 81920}, "growing", "with a growing delay, 82 s now"},
		{[]int64{40960, 81920, 5000, 5020, 4990, 5003}, "fixed", "every 5 s"},                                     // it began again
		{[]int64{500000, 1000000, 1000000, 1000100, 1000000, 1000000, 1000000, 1000000}, "fixed", "every 17 min"}, // as far as it goes
		{[]int64{3000, 60000, 8000, 45000, 20000}, "", ""},                                                        // now and then
		{[]int64{15000, 15000}, "", ""}, // too few to say
	} {
		if p := opsPaceOf(at(x.gaps...)); p.Kind != x.kind || p.Say != x.say {
			t.Errorf("%v: %+v, want %s %q", x.gaps, p, x.kind, x.say)
		}
	}
	for ms, want := range map[int64]string{240: "240 ms", 1500: "1.5 s", 15000: "15 s", 82000: "82 s", 250000: "4 min 10 s", 3600000: "60 min", 7500000: "2 h 5 min", 300000000: "3 days"} {
		if got := opsLasts(ms); got != want {
			t.Errorf("%d: %s, want %s", ms, got, want)
		}
	}
}

func TestOpsOperatorClean(t *testing.T) {
	o := &opsRef{Kind: "PerconaXtraDBCluster", NS: "pxc", Name: "cluster1"}
	for in, want := range map[string]string{
		"waiting for pod cluster1-pxc-1":                                   "waiting for pod <name>-pxc-<n>",
		"v1 Endpoints is deprecated in v1.33+; use discovery.k8s.io/v1":    "v1 Endpoints is deprecated in v1.33+; use discovery.k8s.io/v1",
		"dial tcp 10.43.84.112:9090: connect: connection refused":          "dial tcp <address>: connect: connection refused",
		"took 12.5s for 3 members of pxc/cluster1 at 2026-09-21T18:00:00Z": "took <n> for <n> members of <name> at <time>",
		"pod cluster10-pxc-0 of mycluster1":                                "pod cluster10-pxc-<n> of mycluster1",
		`Secret "cluster1-ssl" not found`:                                  `Secret "<name>-ssl" not found`,
		"lookup cluster1-pxc-0.cluster1-pxc.pxc on rs0: no such host":      "lookup <name>-pxc-<n>.<name>-pxc.pxc on rs0: no such host",
		"job xb-cron-cluster1-fs-pvc-20260921000000-372f8 failed":          "job xb-cron-cluster1-fs-pvc-<n>-372f8 failed",
		"reconcile b012ec6b-edfd-43e7-9dbd-70415b764a2b":                   "reconcile <id>",
	} {
		if got := opsOpClean(in, o); got != want {
			t.Errorf("%q\n got %q\nwant %q", in, got, want)
		}
	}
}

// A pass that fails the same way every 15 s until the capture, and the same after it has stopped.
func TestOpsOperatorFailing(t *testing.T) {
	line := func(at time.Time, n int, msg string) string {
		lv, more := "ERROR", `, "error": "get pod: Get \"https://10.0.0.1:443\": pods \"cluster1-pxc-1\" not found"`
		if msg != "Reconciler error" {
			lv, more = "INFO", ""
		}
		return fmt.Sprintf("%s\t%s\t%s\t{\"controller\": \"pxc-controller\", \"controllerGroup\": \"pxc.percona.com\", \"controllerKind\": \"PerconaXtraDBCluster\", \"PerconaXtraDBCluster\": {\"name\":\"cluster1\",\"namespace\":\"pxc\"}, \"namespace\": \"pxc\", \"name\": \"cluster1\", \"reconcileID\": \"00000000-0000-0000-0000-%012d\"%s}\n", at.Format("2006-01-02T15:04:05.000Z"), lv, msg, n, more)
	}
	began := time.Date(2026, 9, 21, 13, 14, 0, 0, time.UTC)
	log := line(began.Add(-time.Minute), 0, "statefulSet was changed, run smart update")
	for i := range 40 {
		log += line(began.Add(time.Duration(i)*15*time.Second), i+1, "Reconciler error")
	}
	pods := fmt.Sprintf(opsOpPodYAML, "pxc", "percona-xtradb-cluster-operator", "percona/percona-xtradb-cluster-operator:1.20.0", 2, `{terminated: {reason: OOMKilled, exitCode: 137, finishedAt: "2026-09-21T13:01:00Z"}}`)
	open := func(log string) *opsCase {
		c := opsOpDump(t, map[string]string{"pxc/pods.yaml": pods, "pxc/percona-xtradb-cluster-operator-7978449844-9wc8k/manager.log": log})
		c.At = began.Add(10 * time.Minute)
		return c
	}
	op := open(log).OperatorView().Operators[0]
	if want := "The operator has failed the same pass for cluster1 since 13:14 UTC, every 15 s."; op.Failing != want || op.Tone != "bad" || !strings.Contains(op.Lead, "restarted 2 times (last: OOMKilled, exit code 137, at 13:01 UTC)") {
		t.Errorf("%q %s %q", op.Failing, op.Tone, op.Lead)
	}
	if g := op.Groups[0]; g.Backoff != "every 15 s" || !g.Ongoing || g.Count != 40 || op.Passes[0].Streaks[0].Group != g.ID {
		t.Errorf("%+v", g)
	}
	// The log ends in the middle of the next pass: it has not failed yet, and has not gone well either.
	cut := log + line(began.Add(10*time.Minute), 41, "statefulSet was changed, run smart update")
	if op = open(cut).OperatorView().Operators[0]; op.Failing == "" || op.Passes[0].Tone != "bad" {
		t.Errorf("a pass that was cut off ends nothing: %q %+v", op.Failing, op.Passes[0])
	}
	op = open(cut + line(began.Add(10*time.Minute+5*time.Second), 41, "Cluster is ready")).OperatorView().Operators[0]
	if op.Failing != "" || op.Passes[0].Streaks[0].Now || !strings.HasSuffix(op.Passes[0].Streaks[0].Text, "A later pass got past it.") {
		t.Errorf("a pass that went well ends it: %q %+v", op.Failing, op.Passes[0])
	}
}

// A large log of which only both ends were read: the lines after the gap have their true numbers.
func TestOpsOperatorSampled(t *testing.T) {
	l := func(n int, s string) string { return fmt.Sprintf("2026-09-21T18:00:%02d.000Z\tINFO\t%s\n", n, s) }
	c := opsOpDump(t, map[string]string{"a/pods.yaml": fmt.Sprintf(opsOpPodYAML, "a", "percona-xtradb-cluster-operator", "percona/percona-xtradb-cluster-operator:1.20.0", 0, "{}"),
		"a/percona-xtradb-cluster-operator-7978449844-9wc8k/manager.log": l(1, "one") + l(2, "two") + "[DBCanvas: lines 3 to 9,000 of this file were not read (1 MB)]\n" + l(3, "after") + l(4, "last")})
	op := c.OperatorView().Operators[0]
	for _, g := range op.Groups {
		want := map[string]int{"one": 1, "two": 2, "after": 9001, "last": 9002}[g.Message]
		if want == 0 || g.Cite.Line != want {
			t.Errorf("%q at %d, want %d", g.Message, g.Cite.Line, want)
		}
		for _, x := range g.Cite.Excerpt {
			if x.N == want && !strings.Contains(x.Text, g.Message) || strings.Contains(x.Text, "DBCanvas") {
				t.Errorf("%q shows %+v", g.Message, x)
			}
		}
	}
}

// What the real broken captures must say, and the healthy ones must not.
func TestOpsOperatorLabSays(t *testing.T) {
	for name, want := range map[string]string{
		"ospxc-broken1": "has failed the same pass for ospxc since 14:41 UTC, every 2 s", "ospxc-broken2": "has failed the same pass for ospxc since 14:41 UTC, every 2 s",
		"ospsmdb-broken2": "waiting for all replicas are ready", "osps-broken2": "waiting for all replicas to be ready",
		"osps-state4": "its Deployment is scaled to 0", "ospxc-healthy": "", "ospsmdb-healthy": "", "osps-healthy": "", "ospg-healthy": "",
	} {
		data, err := os.ReadFile(opsLabPath(name + ".tar.gz"))
		if err != nil {
			continue // only where the real captures are
		}
		f, err := readOpArchive(data)
		if err != nil {
			t.Fatal(err)
		}
		c, err := opsOpen("dump:1", f, "")
		if err != nil {
			t.Fatal(err)
		}
		op := c.OperatorView().Operators[0]
		if want != "" && (!strings.Contains(op.Lead, want) || op.Tone == "good") || want == "" && (op.Tone != "good" || op.Failing != "" || len(op.Waiting) > 0) {
			t.Errorf("%s: %s %s", name, op.Tone, op.Lead)
		}
	}
}

func TestOpsOperatorWatches(t *testing.T) {
	dep := func(env string) string {
		return `apiVersion: v1
kind: List
items:
- apiVersion: apps/v1
  kind: Deployment
  metadata:
    name: percona-xtradb-cluster-operator
    namespace: ops
    uid: dep-1
    creationTimestamp: "2026-09-21T18:20:00Z"
  spec:
    replicas: 0
    template:
      spec:
        containers:
        - name: percona-xtradb-cluster-operator
          image: percona/percona-xtradb-cluster-operator:1.20.0
          env:
          - name: WATCH_NAMESPACE
` + env
	}
	cr := `apiVersion: v1
kind: List
items:
- apiVersion: pxc.percona.com/v1
  kind: PerconaXtraDBCluster
  metadata:
    name: cluster1
    namespace: shop
    uid: cr-1
    generation: 1
  spec:
    crVersion: 1.20.0
- apiVersion: psmdb.percona.com/v1
  kind: PerconaServerMongoDB
  metadata:
    name: docs
    namespace: shop
    uid: cr-2
  spec: {}
  status:
    state: ready
`
	view := func(env string) *opsOperatorView {
		return opsOpDump(t, map[string]string{"ops/deployments.yaml": dep(env), "shop/perconaxtradbclusters.pxc.percona.com.yaml": cr}).OperatorView()
	}
	why := func(v *opsOperatorView) string {
		s := []string{}
		for _, u := range v.Unserved {
			s = append(s, u.Obj.Name+":"+u.Why)
		}
		return strings.Join(s, " ")
	}
	own := view("            valueFrom:\n              fieldRef:\n                fieldPath: metadata.namespace\n")
	if why(own) != "cluster1:not-watched docs:no-operator" || !strings.Contains(own.Unserved[0].Text, "has no status") || own.Unserved[0].Next.Cmd != "kubectl -n ops set env deploy/percona-xtradb-cluster-operator WATCH_NAMESPACE=ops,shop" {
		t.Errorf("its own namespace: %s %+v", why(own), own.Unserved[0])
	}
	if op := own.Operators[0]; op.Tone != "bad" || !strings.Contains(op.Lead, "scaled to 0") || op.Watches.Cite == nil || op.Watches.Cite.Line == 0 {
		t.Errorf("%+v", op)
	}
	if v := view("            value: \"ops, shop\"\n"); why(v) != "docs:no-operator" || len(v.Operators[0].Owns) != 1 {
		t.Errorf("two namespaces: %s", why(v))
	}
	if v := view("            value: \"\"\n"); why(v) != "docs:no-operator" || !v.Operators[0].Watches.All {
		t.Errorf("every namespace: %s", why(v))
	}
}

func TestOpsOperatorSourceKept(t *testing.T) {
	dir := t.TempDir()
	for i, n := range []string{"a.tar.gz", "b.tar.gz", "c.tar.gz"} {
		p := filepath.Join(dir, n)
		opsOpSourceSave(p, make([]byte, 100), 250)
		at := time.Now().Add(time.Duration(i-10) * time.Minute)
		os.Chtimes(p, at, at)
	}
	l, _ := filepath.Glob(dir + "/*")
	if len(l) != 2 || filepath.Base(l[0]) != "b.tar.gz" {
		t.Errorf("%v", l)
	}
}

// With OPS_NET=1 the releases are really fetched. Without, the download must fail and say so.
func TestOpsOperatorCode(t *testing.T) {
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "x.db"))
	c := opsFixture(t, "cluster-dump-pg.tar.gz")
	a := &App{}
	var id string
	for _, g := range c.OperatorView().Operators[0].Groups {
		if strings.Contains(g.Message, "<name>-pgbouncer service") {
			id = g.ID
		}
	}
	if id == "" {
		t.Fatal("no such group")
	}
	if os.Getenv("OPS_NET") == "" {
		was := opsOpSourceHost
		opsOpSourceHost = "http://127.0.0.1:1"
		defer func() { opsOpSourceHost = was }()
		got, ok := a.opsOpCodeOf(context.Background(), c, id)
		if !ok || got.Found || !strings.Contains(got.Note, "could not be downloaded") || got.File != "percona/controller/pgcluster/status.go" || got.Line != 49 {
			t.Errorf("%+v", got)
		}
		return
	}
	for range 2 {
		t0 := time.Now()
		got, _ := a.opsOpCodeOf(context.Background(), c, id)
		b, _ := json.MarshalIndent(got, "", " ")
		t.Logf("%s\n%s", time.Since(t0), b)
	}
	for _, x := range []*opsCase{c, opsFixture(t, "cluster-dump-pxc.tar.gz"), opsFixture(t, "cluster-dump-psmdb.tar.gz"),
		opsOpLogCase(t, "cnpg-system", "cnpg-controller-manager", "ghcr.io/cloudnative-pg/cloudnative-pg:1.30.0", "testdata/logsummary/kg-cnpg-failover/operator.log"),
		opsOpLogCase(t, "default", "pgo", "crunchydata/postgres-operator:ubi9-6.0.3-0", "testdata/logsummary/kg-pgo-failover/operator.log"),
		opsOpLogCase(t, "default", "percona-server-mysql-operator", "percona/percona-server-mysql-operator:1.3.0", "testdata/logsummary/ko-ps-primary-kill/operator.log")} {
		for _, g := range x.OperatorView().Operators[0].Groups {
			got, _ := a.opsOpCodeOf(context.Background(), x, g.ID)
			sure := len(got.Places) > 0 && got.Places[0].Sure
			t.Logf("%-5s %v %v %-90s %s:%d %s", g.Level, got.Found, sure, opdwCut(g.Message, 90), got.File, got.Line, opdwCut(got.Note, 60))
		}
	}
	l, _ := filepath.Glob(opsOpSourceDir() + "/*")
	t.Log(l)
	if len(l) < 5 {
		t.Error("the releases are not kept")
	}
}

// The view the page's smoke test draws: OPS_SMOKE=<dir> writes it from the real capture.
func TestOpsOperatorSmokeData(t *testing.T) {
	dir := os.Getenv("OPS_SMOKE")
	if dir == "" {
		t.Skip("OPS_SMOKE is not set")
	}
	data, err := os.ReadFile(opsLabPath("ospxc-broken1.tar.gz"))
	if err != nil {
		t.Skip(err)
	}
	f, err := readOpArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	c, err := opsOpen("dump:1", f, "2026-12-23T14:43:45Z")
	if err != nil {
		t.Fatal(err)
	}
	v := opsOperatorFor(c, c.OperatorView(), "all")
	v.Operators[0].Groups = v.Operators[0].Groups[:8]
	b, _ := json.MarshalIndent(v, "", " ")
	if err := os.WriteFile(filepath.Join(dir, "ops-operator-view.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "x.db"))
	code, _ := (&App{}).opsOpCodeOf(context.Background(), c, v.Operators[0].Groups[0].ID)
	b, _ = json.MarshalIndent(code, "", " ")
	if err := os.WriteFile(filepath.Join(dir, "ops-operator-code.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
}
