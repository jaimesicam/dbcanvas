package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

// opsLabFiles reads an archive, of testdata or of the lab.
func opsCmpFiles(t testing.TB, file string) opFiles {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	f, err := readOpArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func opsCmpOpen(t testing.TB, src string, f opFiles, at string) *opsCase {
	t.Helper()
	c, err := opsOpen(src, f, at)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

type opsCmpDoc = map[string]any

func opsCmpM(v any, keys ...string) opsCmpDoc {
	m, _ := v.(opsCmpDoc)
	for _, k := range keys {
		next, ok := m[k].(opsCmpDoc)
		if !ok {
			next = opsCmpDoc{}
			m[k] = next
		}
		m = next
	}
	return m
}

// opsCmpEdit is a copy of a capture's files with the objects of a kind passed through f; false drops one.
func opsCmpEdit(t testing.TB, files opFiles, kind string, f func(o opsCmpDoc) bool) opFiles {
	t.Helper()
	out := opFiles{}
	for name, data := range files {
		out[name] = data
		if path.Ext(name) != ".yaml" || !strings.EqualFold(k3dResourceKind(name), kind) {
			continue
		}
		var l opsCmpDoc
		if err := yaml.Unmarshal(data, &l); err != nil {
			t.Fatal(err)
		}
		items, _ := l["items"].([]any)
		kept := []any{}
		for _, it := range items {
			if f(it.(opsCmpDoc)) {
				kept = append(kept, it)
			}
		}
		l["items"] = kept
		b, err := yaml.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		out[name] = b
	}
	return out
}

func opsCmpName(o opsCmpDoc) string { return opsText1(opsCmpM(o, "metadata")["name"]) }

func opsCmpShow(t testing.TB, r *opsComparison) {
	t.Helper()
	t.Logf("%s\n%s\n%s\nimages: %s messages: %s notes: %q pairs %+v", r.Line, r.Plain, r.FirstSay, r.ImagesSay, r.MsgSay, r.Notes, r.Pairs)
	for _, l := range [][]opsCompareProblem{r.New, r.Still, r.Gone} {
		for _, x := range l {
			t.Logf("  %s | %s | %s | %s", x.Sig, x.Severity, x.Title, x.Detail)
		}
		t.Log("  --")
	}
	for i, m := range r.Messages {
		if i < 12 {
			t.Logf("  msg %s %s %.140s %d (%v) → %d (%v)", m.State, m.Level, m.Message, m.A, m.RateA, m.B, m.RateB)
		}
	}
	for i, x := range r.Rows {
		if i == 60 {
			t.Logf("… %d rows", len(r.Rows)+r.Left)
			break
		}
		t.Logf("%-13s %-28s %-45s %q → %q %s set=%v follows=%s at=%s by=%v first=%v %s", x.Cat, x.Obj.Kind+" "+x.Obj.Name, x.Field+" | "+x.In, x.A, x.B, x.Tone, x.Set, x.Follows, time.UnixMilli(x.At).UTC().Format("15:04:05"), x.By, x.First, x.How)
	}
}

func opsCmpRow(r *opsComparison, obj, field string) *opsDiffRow {
	for i := range r.Rows {
		if x := &r.Rows[i]; x.Obj.Name == obj && x.Field == field {
			return x
		}
	}
	return nil
}

// A capture against itself has nothing to say, whatever is in it.
func TestOpsCompareSame(t *testing.T) {
	files := []string{}
	for _, n := range opsFixtures {
		files = append(files, "testdata/"+n)
	}
	lab, _ := filepath.Glob(opsLabPath("*.tar.gz"))
	for _, file := range append(files, lab...) {
		f := opsCmpFiles(t, file)
		r := opsCompare(opsCmpOpen(t, "dump:1", f, ""), opsCmpOpen(t, "dump:2", f, ""), "all", nil, nil)
		if len(r.Rows)+len(r.Images)+len(r.Messages)+len(r.Config)+len(r.Notes) != 0 || r.Settings != 0 || r.Same != "uid" {
			t.Errorf("%s: differs from itself", file)
			opsCmpShow(t, r)
		}
		if !strings.Contains(r.Plain, "no setting changed") {
			t.Errorf("%s: %s", file, r.Plain)
		}
	}
}

func opsCmpLab(t *testing.T, name string) *opsCase {
	file := opsLabPath(name + ".tar.gz")
	if _, err := os.Stat(file); err != nil {
		t.Skip("the lab's captures are not on this machine")
	}
	c := opsCmpOpen(t, "dump:"+name, opsCmpFiles(t, file), "")
	return c
}

// What was done to the lab's clusters between two captures (LAB.md there).
var opsCmpLabSays = map[string]string{
	"ospxc broken1":   "innodb_buffer_pool_size was set to 3G",
	"ospxc broken2":   "no setting changed",
	"ospxc fixed":     "innodb_buffer_pool_size went from 3G to 128M",
	"ospxc crash":     "pxc.autoRecovery went from true to false",
	"ospsmdb broken1": "one setting changed: the image of ospsmdb went from percona/percona-server-mongodb:8.0.32-14 to percona/percona-server-mongodb:8.0.99-1.",
	"ospsmdb broken2": "no setting changed",
	"ospsmdb state4":  "no setting changed. The first change that has a time is Node k3d-ospsmdb-s15-jaime-server-0: spec.unschedulable went from takes new pods to cordoned",
	"ospg broken1":    "one setting changed: instances[fast] was added.",
	"ospg state4":     "no setting changed",
	"osps broken1":    "mysql.resources.requests.cpu went from 250m to 60",
	"osps state4":     "one setting changed: replicas of percona-server-mysql-operator went from 1 to 0.",
}

func TestOpsCompareLab(t *testing.T) {
	for _, n := range []string{"ospxc", "ospsmdb", "ospg", "osps", "oscnpg", "ospgo"} {
		steps := []string{"healthy", "broken1", "broken2", "fixed", "state4"}
		if n == "oscnpg" || n == "ospgo" {
			steps = steps[:2]
		}
		if n == "ospxc" {
			steps = append(steps, "crash")
		}
		for i := 1; i < len(steps); i++ {
			a, b := opsCmpLab(t, n+"-"+steps[i-1]), opsCmpLab(t, n+"-"+steps[i])
			t0 := time.Now()
			r := opsCompare(a, b, "", a.Problems(), b.Problems())
			t.Log("=====", n, steps[i-1], steps[i], time.Since(t0), a.At, b.At)
			opsCmpShow(t, r)
			if !strings.Contains(r.Line, "uid matches") {
				t.Errorf("%s %s: %s", n, steps[i], r.Line)
			}
			if want := opsCmpLabSays[n+" "+steps[i]]; want != "" && !strings.Contains(r.Plain, want) {
				t.Errorf("%s %s says %q, want %q in it", n, steps[i], r.Plain, want)
			}
			if steps[i] == "broken2" && n != "ospxc" && len(r.Rows) != 0 {
				t.Errorf("%s: nothing changed there, and %d rows", n, len(r.Rows))
			}
			if out := os.Getenv("OPS_COMPARE_JSON"); out != "" && n == "ospxc" && i == 1 {
				j, _ := json.Marshal(r)
				os.WriteFile(out, j, 0o644)
			}
		}
	}
}

func TestOpsCompareOther(t *testing.T) {
	a := opsCmpOpen(t, "dump:1", opsCmpFiles(t, "testdata/cluster-dump-partial.tar.gz"), "")
	b := opsCmpOpen(t, "dump:2", opsCmpFiles(t, "testdata/cluster-dump.tar.gz"), "")
	t0 := time.Now()
	r := opsCompare(a, b, "", nil, nil)
	t.Log(time.Since(t0))
	opsCmpShow(t, r)
}

// The mockup's story on a real capture: the custom resource's buffer pool is raised, the ConfigMap and the
// StatefulSet follow, one pod is made again and is killed for memory.
func TestOpsCompareStory(t *testing.T) {
	f := opsCmpFiles(t, "testdata/cluster-dump-pxc.tar.gz")
	at := opsCmpOpen(t, "dump:1", f, "").At
	ts := func(m int) string { return at.Add(time.Duration(m) * time.Minute).UTC().Format(time.RFC3339) }
	conf := func(v string) func(o opsCmpDoc) bool {
		return func(o opsCmpDoc) bool {
			if opsCmpName(o) == "k3d-00" {
				opsCmpM(o, "spec", "pxc")["configuration"] = "[mysqld]\ninnodb_buffer_pool_size=" + v + "\nmax_connections=200\n"
			}
			return true
		}
	}
	fa := opsCmpEdit(t, f, "PerconaXtraDBCluster", conf("1G"))
	fb := opsCmpEdit(t, f, "PerconaXtraDBCluster", func(o opsCmpDoc) bool {
		conf("3G")(o)
		st := opsCmpM(o, "status")
		st["state"] = "initializing"
		st["observedGeneration"] = 2
		opsCmpM(st, "pxc")["ready"] = 2
		st["conditions"] = append(st["conditions"].([]any), opsCmpDoc{"type": "initializing", "status": "True", "lastTransitionTime": ts(68)})
		return true
	})
	fb = opsCmpEdit(t, fb, "StatefulSet", func(o opsCmpDoc) bool {
		if opsCmpName(o) == "k3d-00-pxc" {
			opsCmpM(o, "spec", "template", "metadata", "annotations")["percona.com/configuration-hash"] = "0123456789abcdef"
			st := opsCmpM(o, "status")
			st["updateRevision"], st["readyReplicas"], st["updatedReplicas"] = "k3d-00-pxc-7c4b", 2, 1
			opsCmpM(o, "metadata")["resourceVersion"] = "999999"
		}
		return true
	})
	fb = opsCmpEdit(t, fb, "Pod", func(o opsCmpDoc) bool {
		if opsCmpName(o) == "k3d-00-pxc-2" {
			md := opsCmpM(o, "metadata")
			md["uid"], md["creationTimestamp"] = "11111111-2222-3333-4444-555555555555", ts(70)
			opsCmpM(md, "labels")["controller-revision-hash"] = "k3d-00-pxc-7c4b"
			for _, s := range opsCmpM(o, "status")["containerStatuses"].([]any) {
				if m := s.(opsCmpDoc); m["name"] == "pxc" {
					m["restartCount"], m["ready"] = 14, false
					m["state"] = opsCmpDoc{"waiting": opsCmpDoc{"reason": "CrashLoopBackOff"}}
					m["lastState"] = opsCmpDoc{"terminated": opsCmpDoc{"reason": "OOMKilled", "exitCode": 137, "finishedAt": ts(238)}}
				}
			}
		}
		// The operator's pod under another ReplicaSet's name is the same pod to a reader.
		return true
	})
	a, b := opsCmpOpen(t, "dump:1", fa, ts(0)), opsCmpOpen(t, "dump:2", fb, ts(244))
	probs := func(l ...*opsProblem) []*opsProblem { return l }
	cl := a.clusters[0].ID
	pod := func(n string) *opsRef { return b.Obj("Pod", "default", n).Ref() }
	oom := &opsProblem{ID: "p1", Sig: "oom:Pod/pxc", Rule: "oom", Severity: "critical", Title: "k3d-00-pxc-2 is killed for memory", Cluster: cl, Now: true, Since: at.Add(72 * time.Minute).UnixMilli(), Obj: pod("k3d-00-pxc-2")}
	tls := &opsProblem{ID: "p2", Sig: "cert:Secret/ssl", Rule: "cert", Severity: "warning", Title: "TLS expires and nothing will renew it", Cluster: cl, Now: true}
	pend := &opsProblem{ID: "p3", Sig: "claim:Pod/haproxy", Rule: "claim", Severity: "warning", Title: "k3d-00-haproxy-2 was Pending", Cluster: cl, Now: true, Obj: a.Obj("Pod", "default", "k3d-00-haproxy-2").Ref()}
	t0 := time.Now()
	r := opsCompare(a, b, "", probs(tls, pend), probs(oom, tls))
	t.Log(time.Since(t0))
	opsCmpShow(t, r)
	if r.Settings != 1 || !strings.HasPrefix(r.Plain, "Between the two, one setting changed: innodb_buffer_pool_size went from 1G to 3G.") {
		t.Errorf("account: %s", r.Plain)
	}
	if !r.Rows[0].First || r.Rows[0].Field != "innodb_buffer_pool_size" || !r.Rows[0].By {
		t.Errorf("first: %+v", r.Rows[0])
	}
	if len(r.New) != 1 || len(r.Still) != 1 || len(r.Gone) != 1 || r.New[0].ID != "p1" || r.Gone[0].Src != "dump:1" || r.New[0].Src != "dump:2" {
		t.Errorf("problems: %+v %+v %+v", r.New, r.Still, r.Gone)
	}
	for _, w := range [][4]string{{"k3d-00-pxc-2", "restartCount", "0", "14"}, {"k3d-00-pxc-2", "lastState.terminated.reason", "", "OOMKilled, exit code 137"},
		{"k3d-00-pxc", "status.readyReplicas", "3 of 3", "2 of 3"}, {"k3d-00", "status.state", "ready", "initializing"}} {
		if x := opsCmpRow(r, w[0], w[1]); x == nil || x.A != w[2] || x.B != w[3] {
			t.Errorf("%v: %+v", w, x)
		}
	}
	for _, x := range r.Rows {
		if strings.Contains(strings.ToLower(x.Field), "hash") || strings.Contains(x.Field, "resourceVersion") || strings.Contains(x.Field, "observedGeneration") {
			t.Errorf("noise: %+v", x)
		}
	}
	if c := r.Rows[0].CiteB; c == nil || c.Line == 0 || !strings.Contains(fmt.Sprint(c.Excerpt), "3G") {
		t.Errorf("cite: %+v", c)
	}
	if _, err := json.Marshal(r); err != nil {
		t.Error(err)
	}
	// Backwards the order of time is gone, and nothing is called first.
	if r = opsCompare(b, a, "", nil, nil); r.FirstAt != 0 || strings.Contains(r.FirstSay, "highlighted") || !strings.Contains(r.Plain, "from 3G to 1G") {
		t.Errorf("backwards: %s %s", r.FirstSay, r.Plain)
	}
}

func TestOpsComparePG(t *testing.T) {
	f := opsCmpFiles(t, "testdata/cluster-dump-pg.tar.gz")
	// A new ReplicaSet hash is not a new object: the proxy's pods get other names.
	g := opsCmpEdit(t, f, "Pod", func(o opsCmpDoc) bool {
		md := opsCmpM(o, "metadata")
		if n := opsCmpName(o); strings.HasPrefix(n, "k3d-pg-pgbouncer-") {
			md["name"], md["uid"] = strings.Replace(n, "6f76b9d89c", "5b8c7d9f4x", 1), "new-"+opsText1(md["uid"])
			md["ownerReferences"].([]any)[0].(opsCmpDoc)["name"] = "k3d-pg-pgbouncer-5b8c7d9f4x"
		}
		return true
	})
	g = opsCmpEdit(t, g, "ReplicaSet", func(o opsCmpDoc) bool {
		if n := opsCmpName(o); strings.HasPrefix(n, "k3d-pg-pgbouncer-") {
			md := opsCmpM(o, "metadata")
			md["name"], md["uid"] = strings.Replace(n, "6f76b9d89c", "5b8c7d9f4x", 1), "rs-new"
		}
		return true
	})
	r := opsCompare(opsCmpOpen(t, "dump:1", f, ""), opsCmpOpen(t, "dump:2", g, ""), "", nil, nil)
	opsCmpShow(t, r)
	for _, x := range r.Rows {
		if x.State != "changed" || x.Field != "the pod itself" || x.Was == "" {
			t.Errorf("a new hash became a difference: %+v", x)
		}
	}
	if len(r.Rows) != 3 {
		t.Errorf("%d rows, want the three pods made again", len(r.Rows))
	}
}

func TestOpsCompareHeld(t *testing.T) {
	f := opsCmpFiles(t, "testdata/cluster-dump-pxc.tar.gz")
	g := opFiles{}
	for n, d := range f {
		if k := k3dResourceKind(n); k != "Node" && k != "PersistentVolumeClaim" {
			g[n] = d
		}
	}
	a, b := opsCmpOpen(t, "dump:1", f, ""), opsCmpOpen(t, "dump:2", g, "")
	node := &opsProblem{ID: "n", Sig: "node:Node/", Severity: "critical", Title: "The node is under pressure", Obj: a.Kind("Node")[0].Ref()}
	r := opsCompare(a, b, "", []*opsProblem{node}, nil)
	if len(r.Rows) != 0 || len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "Node, PersistentVolumeClaim") {
		opsCmpShow(t, r)
		t.Error("what a capture does not list was taken for gone")
	}
	if len(r.Gone) != 1 || !r.Gone[0].Unsure || strings.Contains(r.Plain, "Gone:") {
		t.Errorf("gone: %+v, %s", r.Gone, r.Plain)
	}
}

func TestOpsCompareText(t *testing.T) {
	for _, c := range []struct{ a, b, want string }{
		{"[mysqld]\ninnodb-buffer-pool-size = 1G\nsql_mode=x\n", "[mysqld]\n# more\ninnodb_buffer_pool_size=3G\nsql_mode=x\n", "innodb_buffer_pool_size|data[init.cnf] [mysqld]|1G|3G"},
		{"[mysqld]\nskip-name-resolve\n", "[mysqld]\n", "skip-name-resolve|data[init.cnf] [mysqld]|on|"},
		{"net:\n  port: 27017\nstorage:\n  engine: wt\n", "net:\n  port: 27018\nstorage:\n  engine: wt\n", "net.port|data[init.cnf]|27017|27018"},
		{"global\n  maxconn 2048\n", "global\n  maxconn 4096\n", "data[init.cnf]||maxconn 2048|maxconn 4096"},
		{"global\n  maxconn 2048\n", "global\n  maxconn 2048\n  daemon\n", "data[init.cnf]||without it|daemon"},
		{"a = 1\nb = 2\n", "a = 1\nb = 2", ""},
	} {
		var got []string
		for _, d := range opsCmpTextDiff("data[init.cnf]", c.a, c.b) {
			got = append(got, strings.Join([]string{d.field, d.in, d.a, d.b}, "|"))
		}
		if strings.Join(got, "\n") != c.want {
			t.Errorf("%q → %q: %q, want %q", c.a, c.b, got, c.want)
		}
	}
	if !opsCmpMadeUp.MatchString("6f76b9d89c") || opsCmpMadeUp.MatchString("mysql") || opsCmpMadeUp.MatchString("pxc") {
		t.Error("made-up names")
	}
	if got := opsCmpApart(244 * 60000); got != "4 hours 4 minutes" {
		t.Error(got)
	}
}

func TestOpsCompareMessages(t *testing.T) {
	f := opsCmpFiles(t, "testdata/cluster-dump-pxc.tar.gz")
	open := func(src string, groups ...opsMsgGroup) *opsCase {
		c := opsCmpOpen(t, src, f, "")
		opsMemo(c, "operator", func() *opsOperatorView {
			return &opsOperatorView{Operators: []opsOperatorOne{{Kind: "pxc", Groups: groups}}}
		})
		return c
	}
	at := opsCmpOpen(t, "dump:1", f, "").At.UnixMilli()
	h := int64(3600 * 1000)
	r := opsCompare(open("dump:1", opsMsgGroup{Sig: "a", Level: "INFO", Message: "start", Count: 1, First: at - 10*h}, opsMsgGroup{Sig: "b", Level: "ERROR", Message: "conflict", Count: 10, First: at - 5*h},
		opsMsgGroup{Sig: "c", Level: "INFO", Message: "waiting", Count: 3, First: at - 5*h}),
		open("dump:2", opsMsgGroup{Sig: "a", Level: "INFO", Message: "start", Count: 1, First: at - 10*h}, opsMsgGroup{Sig: "b", Level: "ERROR", Message: "conflict", Count: 90, First: at - 5*h},
			opsMsgGroup{Sig: "d", Level: "ERROR", Message: "secret not found", Count: 212, First: at}), "", nil, nil)
	var got []string
	for _, m := range r.Messages {
		got = append(got, m.State+" "+m.Message)
	}
	if !slices.Equal(got, []string{"new secret not found", "rate conflict", "gone waiting"}) || r.MsgSay != "1 new message, 1 no longer there, 1 at another rate." {
		t.Errorf("%q %s", got, r.MsgSay)
	}
	if x := opsCmpRow(r, "log", "distinct errors"); x == nil || x.A != "1" || x.B != "2 (302 lines)" {
		t.Errorf("%+v", x)
	}
}
