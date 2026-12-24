package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

// opsDBCase opens an archive of testdata after a change to its files.
func opsDBCase(t testing.TB, name string, change func(f opFiles)) *opsCase {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	f, err := readOpArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	if change != nil {
		change(f)
	}
	c, err := opsOpen("dump:1", f, "")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// opsLab opens a real capture of the lab, where there is one on this machine.
func opsLab(t testing.TB, name string) *opsCase {
	t.Helper()
	data, err := os.ReadFile(opsLabPath(name + ".tar.gz"))
	if err != nil {
		t.Skip("no lab here")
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

// opsEdit changes the objects of a list whose name begins with a prefix.
func opsEdit(t testing.TB, f opFiles, file, prefix string, fn func(o map[string]any)) {
	t.Helper()
	var doc map[string]any
	if err := yaml.Unmarshal(f[file], &doc); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, it := range opsList(doc["items"]) {
		if strings.HasPrefix(opsText1(opsAt(it, "metadata.name")), prefix) {
			fn(it)
			n++
		}
	}
	if n == 0 {
		t.Fatalf("%s has no %s", file, prefix)
	}
	b, err := yaml.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	f[file] = b
}

func opsPodOf(o map[string]any, ct string) map[string]any {
	for _, s := range opsList(opsAt(o, "status.containerStatuses")) {
		if s["name"] == ct {
			return s
		}
	}
	return nil
}

func opsUnready(o map[string]any, ct string) {
	for _, x := range opsList(opsAt(o, "status.conditions")) {
		if x["type"] == "Ready" {
			x["status"] = "False"
		}
	}
	if s := opsPodOf(o, ct); s != nil {
		s["ready"] = false
	}
}

func opsShowView(t testing.TB, v *opsDBView) {
	t.Helper()
	t.Logf("[%s] %s: %s", v.Tone, v.Title, v.Lead)
	for _, m := range v.Members {
		t.Logf("  %s | %s | %s (%s) | %s | pos %q | v %s | %s | %d cites", m.Name, m.Role, m.State, m.Tone, m.Pod, truncate(m.Pos, 60), m.Version, m.How, len(m.Cites))
		for _, x := range m.Cells {
			t.Logf("      %s: %s", x.Label, x.Value)
		}
	}
	for _, g := range v.Groups {
		t.Logf("  group [%s] %s: %s", g.Tone, g.Name, g.Text)
	}
	for _, f := range v.Facts {
		at := ""
		if f.Cite != nil {
			at = fmt.Sprintf("%s:%d", f.Cite.File, f.Cite.Line)
		}
		t.Logf("  fact [%s] %s: %s (%s) %s", f.Tone, f.Label, f.Value, f.Hint, at)
	}
	for _, j := range v.Joins {
		t.Logf("  join [%s] %s %s: %s / %s => %s", j.Tone, j.Rule, j.Obj.Name, j.K8s, j.DB, j.Reading)
		for _, x := range j.Cites {
			t.Logf("      %s %s:%d", x.Claim, x.File, x.Line)
		}
	}
	for _, f := range v.Checks {
		t.Logf("  check [%s] %s: %s | %s", f.Tone, f.Label, f.Value, f.Hint)
	}
	if v.Recover != nil {
		t.Logf("  recover needed=%v from=%q: %s (%d steps)", v.Recover.Needed, v.Recover.From, v.Recover.Why, len(v.Recover.Steps))
		if v.Recover.Needed {
			for _, s := range v.Recover.Steps {
				t.Logf("      - %s | %s\n%s", s.Title, s.Text, s.Cmd)
			}
		}
	}
}

// opsCitesHold checks that every citation of a view leads to a line that is there, and says something.
func opsCitesHold(t testing.TB, c *opsCase, v *opsDBView) {
	t.Helper()
	see := func(where string, x opsCite) {
		if x.Claim == "" || x.File == "" || x.Line < 1 || x.Line > len(c.Lines(x.File)) {
			t.Errorf("%s: citation %+v", where, x)
			return
		}
		for _, l := range x.Excerpt {
			if l.N == x.Line && l.Mark != "" && !strings.Contains(l.Text, l.Mark) {
				t.Errorf("%s: %q is not in line %d of %s: %s", where, l.Mark, x.Line, x.File, l.Text)
			}
		}
	}
	for _, m := range v.Members {
		for _, x := range m.Cites {
			see(m.Name, x)
		}
		for _, f := range m.Cells {
			if f.Cite != nil {
				see(m.Name+" "+f.Label, *f.Cite)
			}
		}
	}
	for _, f := range v.Facts {
		if f.Cite != nil {
			see(f.Label, *f.Cite)
		}
	}
	for _, j := range v.Joins {
		if len(j.Cites) < 2 {
			t.Errorf("%s of %s rests on %d citations", j.Rule, j.Obj.Name, len(j.Cites))
		}
		for _, x := range j.Cites {
			see(j.Rule, x)
		}
	}
}

func opsOneView(t testing.TB, c *opsCase, engine string) *opsDBView {
	t.Helper()
	for _, v := range c.DB() {
		if v.Engine == engine {
			opsShowView(t, v)
			opsCitesHold(t, c, v)
			return v
		}
	}
	t.Fatalf("no %s view", engine)
	return nil
}

func opsHasJoin(v *opsDBView, rule, pod string) *opsJoin {
	for i := range v.Joins {
		if j := &v.Joins[i]; j.Rule == rule && (pod == "" || j.Obj.Name == pod) {
			return j
		}
	}
	return nil
}

func opsFactOf(v *opsDBView, label string) *opsFact {
	for i := range v.Facts {
		if strings.HasPrefix(v.Facts[i].Label, label) {
			return &v.Facts[i]
		}
	}
	return nil
}

func TestOpsMysqlPXCHealthy(t *testing.T) {
	c := opsFixture(t, "cluster-dump-pxc.tar.gz")
	t0 := time.Now()
	v := opsOneView(t, c, "pxc")
	t.Logf("in %s", time.Since(t0))
	if v.Tone != "good" || len(v.Members) != 3 || len(v.Joins) != 0 {
		t.Errorf("tone %s, %d members, joins %+v", v.Tone, len(v.Members), v.Joins)
	}
	for _, m := range v.Members {
		// Member 2 gives the copy of a backup that runs, to an arbitrator: that is normal too.
		if want := map[bool]string{true: "Donor/Desynced", false: "Synced"}[m.Name == "k3d-00-pxc-2"]; m.State != want || m.Tone != "good" || m.Version != "8.4.8-8.1" {
			t.Errorf("%s is %s (%s), version %s", m.Name, m.State, m.Tone, m.Version)
		}
		for _, x := range m.Cells {
			if x.Label == "seqno on disk" && (x.Value != "-1" || !strings.Contains(x.Hint, "Normal")) {
				t.Errorf("%s: %+v", m.Name, x)
			}
		}
	}
	if v.Recover == nil || v.Recover.Needed || v.Recover.From != "" {
		t.Errorf("recover %+v", v.Recover)
	}
	if f := opsFactOf(v, "Primary component"); f == nil || f.Cite == nil {
		t.Errorf("component %+v", f)
	}
	if f := opsFactOf(v, "Last state transfer to k3d-00-pxc-1"); f == nil || !strings.Contains(f.Value, "SST) from k3d-00-pxc-0, complete") {
		t.Errorf("transfer %+v", f)
	}
}

func TestOpsMysqlPXCOneOut(t *testing.T) {
	v := opsOneView(t, opsFixture(t, "cluster-dump.tar.gz"), "pxc")
	if v.Tone != "warn" || !strings.HasPrefix(v.Lead, "2 of 3 members serve.") || opsHasJoin(v, opsJoinMemory, "") != nil || v.Recover == nil || v.Recover.Needed {
		t.Errorf("%s %s %+v", v.Tone, v.Lead, v.Recover)
	}
}

func TestOpsMysqlPXCNotYet(t *testing.T) {
	v := opsOneView(t, opsFixture(t, "cluster-dump-partial.tar.gz"), "pxc")
	if v.Recover != nil || !strings.Contains(v.Lead, "still being created") {
		t.Errorf("%s %+v", v.Lead, v.Recover)
	}
}

// opsCrash makes the healthy fixture a full crash: every member stopped, restarted and waits, as
// pxc-entrypoint.sh of the operator's 1.20.0 writes it.
func opsCrash(t testing.TB, f opFiles, seq [3]int, auto bool) {
	opsEdit(t, f, "default/pods.yaml", "k3d-00-pxc-", func(o map[string]any) {
		opsUnready(o, "pxc")
		opsPodOf(o, "pxc")["state"] = map[string]any{"running": map[string]any{"startedAt": "2026-09-22T01:00:00Z"}}
	})
	for i, n := range seq {
		p := fmt.Sprintf("default/k3d-00-pxc-%d/", i)
		delete(f, p+"summary.txt")
		line := strings.Repeat("#", 53)
		f[p+"logs.txt"] = append(f[p+"logs.txt"], []byte(fmt.Sprintf("2026-09-22T01:00:05.000000Z 0 [Note] [MY-000000] [WSREP] Recovered position: b74dedfb-b612-11f1-a114-de62378b55ce:%d\n"+
			"%sFULL_PXC_CLUSTER_CRASH:k3d-00-pxc-%d%s\nIt is k3d-00-pxc-%d node with sequence number (seqno): %d\n%sLAST_LINE:k3d-00-pxc-%d:b74dedfb-b612-11f1-a114-de62378b55ce:%d:%s\n",
			n, line, i, line, i, n, line, i, n, line))...)
	}
	if !auto {
		opsEdit(t, f, "default/perconaxtradbclusters.pxc.percona.com.yaml", "k3d-00", func(o map[string]any) {
			opsAt(o, "spec.pxc").(map[string]any)["autoRecovery"] = false
		})
	}
}

func opsSteps1(r *opsRecovery) string {
	var s []string
	for _, x := range r.Steps {
		s = append(s, x.Title+"\n"+x.Text+"\n"+x.Cmd)
	}
	return strings.Join(s, "\n")
}

func TestOpsMysqlPXCAllDown(t *testing.T) {
	c := opsDBCase(t, "cluster-dump-pxc.tar.gz", func(f opFiles) { opsCrash(t, f, [3]int{118, 131, 125}, true) })
	v := opsOneView(t, c, "pxc")
	if v.Tone != "bad" || v.Recover == nil || !v.Recover.Needed || v.Recover.From != "k3d-00-pxc-1" || !strings.Contains(v.Recover.Why, "131") {
		t.Fatalf("%s %+v", v.Lead, v.Recover)
	}
	s := opsSteps1(v.Recover)
	for _, w := range []string{"Let the operator do it", "kubectl -n default exec k3d-00-pxc-1 -c pxc -- sh -c 'kill -s USR1 1'", "8.4.8-8.1-debug", "delete pod k3d-00-pxc-0 k3d-00-pxc-2 --force"} {
		if !strings.Contains(s, w) {
			t.Errorf("no %q", w)
		}
	}
	for _, m := range v.Members {
		if m.State != "Waiting to be started" || m.Pos == "" {
			t.Errorf("%+v", m)
		}
	}
	c = opsDBCase(t, "cluster-dump-pxc.tar.gz", func(f opFiles) { opsCrash(t, f, [3]int{131, 131, 131}, false) })
	v = opsOneView(t, c, "pxc")
	if s := opsSteps1(v.Recover); v.Recover.From != "k3d-00-pxc-0" || strings.Contains(s, "Let the operator") || !strings.Contains(s, "autoRecovery is false") {
		t.Errorf("%+v", v.Recover)
	}
}

func TestOpsMysqlPXCPick(t *testing.T) {
	const a, b = "b74dedfb-b612-11f1-a114-de62378b55ce", "c74dedfb-b612-11f1-a114-de62378b55ce"
	ct := &opsCite{}
	mb := func(name, uuid string, seq int64, safe string) *opsPXCMember {
		return &opsPXCMember{name: name, uuid: uuid, seqno: seq, seqKnown: seq >= 0, safe: safe, safeCite: ct, lastTO: -1}
	}
	late := mb("p1", a, -1, "0")
	late.lastTO = 90
	for _, x := range []struct {
		what, from, why string
		l               []*opsPXCMember
	}{
		{"highest", "p1", "7", []*opsPXCMember{mb("p0", a, 5, "0"), mb("p1", a, 7, "0")}},
		{"marked and highest", "p1", "last member to stop", []*opsPXCMember{mb("p0", a, 7, "0"), mb("p1", a, 7, "1")}},
		{"marked and older", "p0", "lose what came after", []*opsPXCMember{mb("p0", a, 9, "0"), mb("p1", a, 7, "1")}},
		{"only marked", "p1", "last member to stop", []*opsPXCMember{mb("p0", a, -1, "0"), mb("p1", a, -1, "1")}},
		{"nothing known", "", "Read it from the logs", []*opsPXCMember{mb("p0", a, -1, "0"), mb("p1", a, -1, "0")}},
		{"two histories", "", "different cluster ids", []*opsPXCMember{mb("p0", a, 9, "0"), mb("p1", b, 7, "0")}},
		{"one unknown", "p0", "check it", []*opsPXCMember{mb("p0", a, 9, "0"), mb("p1", a, -1, "0")}},
		{"one unknown that went on", "", "goes on to position 90", []*opsPXCMember{mb("p0", a, 9, "0"), late}},
	} {
		from, why, _ := opsPXCPick(x.l)
		got := ""
		if from != nil {
			got = from.name
		}
		if got != x.from || !strings.Contains(why, x.why) {
			t.Errorf("%s: %q, %s", x.what, got, why)
		}
	}
}

func TestOpsMysqlPXCLastLine(t *testing.T) {
	for l, want := range map[string][2]string{
		"#####LAST_LINE:c-pxc-0:18:#####":                                      {"", "18"},
		"#####LAST_LINE:c-pxc-0:b74dedfb-b612-11f1-a114-de62378b55ce:-1:#####": {"b74dedfb-b612-11f1-a114-de62378b55ce", "-1"},
	} {
		if m := opsRePXCLast.FindStringSubmatch(l); m == nil || m[2] != want[0] || m[3] != want[1] {
			t.Errorf("%s: %q", l, m)
		}
	}
}

// Ready to Kubernetes and thrown out of the component; up and synced, and not ready.
func TestOpsMysqlJoinsServing(t *testing.T) {
	c := opsDBCase(t, "cluster-dump-pxc.tar.gz", func(f opFiles) {
		p := "default/k3d-00-pxc-2/var/lib/mysql/mysqld-error.log"
		f[p] = append(f[p], []byte("2026-09-21T23:41:20.000000Z 0 [Note] [MY-000000] [Galera] Shifting SYNCED -> OPEN (TO: 90)\n")...)
		opsEdit(t, f, "default/pods.yaml", "k3d-00-pxc-1", func(o map[string]any) { opsUnready(o, "pxc") })
	})
	v := opsOneView(t, c, "pxc")
	if j := opsHasJoin(v, opsJoinServing, "k3d-00-pxc-2"); j == nil || j.Tone != "bad" || j.DB != "Non-primary" {
		t.Errorf("serving %+v", j)
	}
	if j := opsHasJoin(v, opsJoinProbe, "k3d-00-pxc-1"); j == nil || !strings.Contains(j.Reading, "The probe is failing, not the database") {
		t.Errorf("probe %+v", j)
	}
	if len(v.Joins) != 2 {
		t.Errorf("%d joins", len(v.Joins))
	}
	// Another container holds the pod back: not the probe of the database.
	c = opsDBCase(t, "cluster-dump-pxc.tar.gz", func(f opFiles) {
		opsEdit(t, f, "default/pods.yaml", "k3d-00-pxc-1", func(o map[string]any) { opsUnready(o, "pmm-client") })
	})
	if j := opsHasJoin(opsOneView(t, c, "pxc"), opsJoinProbe, "k3d-00-pxc-1"); j == nil || !strings.Contains(j.Reading, "pmm-client") {
		t.Errorf("other container %+v", j)
	}
}

func opsLimit(o map[string]any, ct, res, v string) {
	for _, x := range opsList(opsAt(o, "spec.containers")) {
		if x["name"] == ct {
			r, _ := x["resources"].(map[string]any)
			if r == nil {
				r = map[string]any{}
				x["resources"] = r
			}
			l, _ := r["limits"].(map[string]any)
			if l == nil {
				l = map[string]any{}
				r["limits"] = l
			}
			l[res] = v
		}
	}
}

// The fixture's members run with a buffer pool of 128 MiB and had 2 threads running.
func TestOpsMysqlJoinsLimits(t *testing.T) {
	of := func(mem, cpu string, oom bool, threads string) *opsDBView {
		c := opsDBCase(t, "cluster-dump-pxc.tar.gz", func(f opFiles) {
			opsEdit(t, f, "default/pods.yaml", "k3d-00-pxc-0", func(o map[string]any) {
				opsLimit(o, "pxc", "memory", mem)
				opsLimit(o, "pxc", "cpu", cpu)
				if oom {
					opsPodOf(o, "pxc")["restartCount"] = 14
					opsPodOf(o, "pxc")["lastState"] = map[string]any{"terminated": map[string]any{"reason": "OOMKilled", "exitCode": 137, "finishedAt": "2026-09-21T23:18:00Z"}}
				}
			})
			p := "default/k3d-00-pxc-0/summary.txt"
			f[p] = []byte(strings.Replace(string(f[p]), "2 connected, 2 running", threads, 1))
		})
		return opsOneView(t, c, "pxc")
	}
	v := of("1Gi", "2", false, "2 connected, 2 running")
	if len(v.Joins) != 0 {
		t.Errorf("room enough: %+v", v.Joins)
	}
	// 160M is 160,000,000 bytes: 128 MiB are 84 % of it, and 80 % of 160 MiB.
	if j := opsHasJoin(of("160M", "2", false, "9 connected, 9 running"), opsJoinMemory, ""); j == nil || j.Tone != "warn" || !strings.Contains(j.DB, "84 %") {
		t.Errorf("tight: %+v", j)
	}
	v = of("120Mi", "500m", true, "40 connected, 33 running")
	if j := opsHasJoin(v, opsJoinMemory, ""); j == nil || j.Tone != "bad" || !strings.Contains(j.Reading, "this is the cause") || len(j.Cites) != 3 {
		t.Errorf("killed: %+v", j)
	}
	if j := opsHasJoin(v, opsJoinCPU, ""); j == nil || !strings.Contains(j.K8s, "0.5 CPU") {
		t.Errorf("cpu: %+v", j)
	}
}

func TestOpsMysqlJoinsImageAndDisk(t *testing.T) {
	c := opsDBCase(t, "cluster-dump-pxc.tar.gz", func(f opFiles) {
		opsEdit(t, f, "default/perconaxtradbclusters.pxc.percona.com.yaml", "k3d-00", func(o map[string]any) {
			opsAt(o, "spec.pxc").(map[string]any)["image"] = "percona/percona-xtradb-cluster:8.4.9-9.1"
		})
		opsEdit(t, f, "default/pods.yaml", "k3d-00-pxc-2", func(o map[string]any) {
			for _, x := range opsList(opsAt(o, "spec.containers")) {
				if x["name"] == "pxc" {
					x["image"] = "percona/percona-xtradb-cluster:8.0.42-33.1"
				}
			}
		})
		f["dbcanvas-extra/default/k3d-00-pxc-1/df.txt"] = []byte("Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sdb 6000000 5820000 180000 97% /var/lib/mysql\n")
		p := "default/k3d-00-pxc-0/var/lib/mysql/mysqld-error.log"
		f[p] = append(f[p], []byte("2026-09-21T23:41:20.000000Z 0 [ERROR] [MY-012814] [InnoDB] preallocating 65536 bytes for file ./t.ibd failed with error 28\n")...)
	})
	v := opsOneView(t, c, "pxc")
	if j := opsHasJoin(v, opsJoinVersion, "k3d-00-pxc-0"); j == nil || !strings.Contains(j.Reading, "half-finished upgrade") {
		t.Errorf("upgrade %+v", j)
	}
	if j := opsHasJoin(v, opsJoinVersion, "k3d-00-pxc-2"); j == nil || !strings.Contains(j.K8s, "8.0.42-33.1") {
		t.Errorf("tag %+v", j)
	}
	if j := opsHasJoin(v, opsJoinDisk, "k3d-00-pxc-1"); j == nil || j.Tone != "bad" || !strings.Contains(j.DB, "97 %") {
		t.Errorf("df %+v", j)
	}
	if j := opsHasJoin(v, opsJoinDisk, "k3d-00-pxc-0"); j == nil || !strings.Contains(j.Reading, "The volume is full") {
		t.Errorf("full %+v", j)
	}
}

func TestOpsMysqlWords(t *testing.T) {
	for tag, want := range map[string]string{"8.4.8-8.1": "8.4.8-8.1", "2.8.2-ppg17.7-postgres": "17.7", "ubi9-16.4-2": "16.4-2", "17.5-bookworm": "17.5", "latest": "", "main": "", "7.0.14-8-multi": "7.0.14-8", "v8.0": "8.0"} {
		if got := opsTagVersion(tag); got != want {
			t.Errorf("%s: %q, want %q", tag, got, want)
		}
	}
	for _, x := range []struct {
		a, b string
		want bool
	}{{"8.4.10-10.1", "8.4.10-10", true}, {"8.0", "8.0.46-37.1", true}, {"8.4.8-8.1", "8.4.9-9.1", false}, {"17.7", "17.7", true}, {"8.0.4", "8.0.42", false}} {
		if opsVersionsAgree(x.a, x.b) != x.want {
			t.Errorf("%s and %s", x.a, x.b)
		}
	}
	for img, want := range map[string]string{"percona/x:8.4": "8.4", "localhost:5000/percona/x": "", "a/b@sha256:abc": "", "localhost:5000/a:1.2@sha256:ff": "1.2"} {
		if got := opsImageTag(img); got != want {
			t.Errorf("%s: %q", img, got)
		}
	}
	for s, want := range map[string]int64{"3G": 3 << 30, "128.0M": 128 << 20, "536870912": 1 << 29, "3.000000G": 3 << 30, "{{x}}": 0} {
		if got, _ := opsMySQLSize(s); got != want {
			t.Errorf("%s: %d", s, got)
		}
	}
	m := opsReBufferPool.FindAllStringSubmatch("[mysqld]\n#innodb_buffer_pool_size=1G\n loose-innodb-buffer-pool-size = 2G # x\n", -1)
	if len(m) != 1 || m[0][1] != "2G" {
		t.Errorf("%q", m)
	}
}

// opsMyPSFiles is a small archive around real logs of members of the Percona Server operator.
func opsMyPSFiles(t testing.TB, kind string, logs [3]string, extra string) opFiles {
	f := opFiles{}
	var pods, cr strings.Builder
	fmt.Fprintf(&cr, "apiVersion: v1\nkind: List\nitems:\n- apiVersion: ps.percona.com/v1\n  kind: PerconaServerMySQL\n  metadata:\n    name: k3d-ps\n    namespace: default\n  spec:\n    mysql:\n      clusterType: %s\n      size: 3\n      image: percona/percona-server:8.4.10-10.1\n    secretsName: k3d-ps-secrets\n%s", kind, extra)
	pods.WriteString("apiVersion: v1\nkind: List\nitems:\n")
	for i, l := range logs {
		label := ""
		if i == 0 {
			label = "      mysql.percona.com/primary: \"true\"\n"
		}
		fmt.Fprintf(&pods, "- apiVersion: v1\n  kind: Pod\n  metadata:\n    name: k3d-ps-mysql-%d\n    namespace: default\n    labels:\n      app.kubernetes.io/component: database\n      app.kubernetes.io/instance: k3d-ps\n      app.kubernetes.io/name: mysql\n%s"+
			"  spec:\n    containers:\n    - name: mysql\n      image: percona/percona-server:8.4.10-10.1\n  status:\n    phase: Running\n    conditions:\n    - type: Ready\n      status: \"True\"\n    containerStatuses:\n    - name: mysql\n      ready: true\n      restartCount: 0\n      state:\n        running:\n          startedAt: \"2026-09-21T00:00:00Z\"\n", i, label)
		data := []byte(l)
		if strings.HasSuffix(l, ".err") {
			var err error
			if data, err = os.ReadFile(filepath.Join("testdata/logsummary", l)); err != nil {
				t.Fatal(err)
			}
		}
		f[fmt.Sprintf("default/k3d-ps-mysql-%d/mysql.log", i)] = data
	}
	f["default/pods.yaml"], f["default/perconaservermysqls.yaml"] = []byte(pods.String()), []byte(cr.String())
	return f
}

func opsPSCase(t testing.TB, f opFiles) *opsCase {
	t.Helper()
	c, err := opsOpen("dump:1", f, "2026-09-21T19:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestOpsMysqlPSGroup(t *testing.T) {
	d := "ko-ps-primary-kill/k3d-ps-mysql-"
	// The label is still on member 0; the group elected member 1 after member 0 was killed.
	v := opsOneView(t, opsPSCase(t, opsMyPSFiles(t, "group-replication", [3]string{d + "0.err", d + "1.err", d + "2.err"}, "")), "ps")
	for _, m := range v.Members {
		if m.State != "ONLINE" {
			t.Errorf("%s is %s", m.Name, m.State)
		}
		if len(v.Joins) != 0 {
			t.Errorf("joins %+v", v.Joins)
		}
		if want := map[bool]string{true: "primary", false: "replica"}[m.Name == "k3d-ps-mysql-1"]; m.Role != want {
			t.Errorf("%s is %s", m.Name, m.Role)
		}
	}
	if f := opsFactOf(v, "Primary"); f == nil || f.Tone != "warn" || !strings.Contains(f.Hint, "label is still on k3d-ps-mysql-0") {
		t.Errorf("%+v", f)
	}
	if v.Recover == nil || v.Recover.Needed {
		t.Errorf("%+v", v.Recover)
	}
}

func TestOpsMysqlPSCrash(t *testing.T) {
	const id = "9d951fd2-b5e9-11f1-93b3-26f7251f0d94"
	log := func(n int) string {
		return fmt.Sprintf("2026-09-21T18:50:00.000000Z 0 [Note] [MY-010000] [Server] x\n######FULL_CLUSTER_CRASH:h######\nLatest GTID_EXECUTED on this node is %s:1-%d\n######FULL_CLUSTER_CRASH:h######\n+ exec mysqld\n2026-09-21T18:50:09.000000Z 0 [System] [MY-010931] [Server] /usr/sbin/mysqld: ready for connections. Version: '8.4.10-10'  socket: '/tmp/mysql.sock'  port: 3306\n", id, n)
	}
	v := opsOneView(t, opsPSCase(t, opsMyPSFiles(t, "group-replication", [3]string{log(80), log(95), log(90)}, "")), "ps")
	if v.Tone != "bad" || v.Recover == nil || !v.Recover.Needed || v.Recover.From != "k3d-ps-mysql-1" || !strings.Contains(v.Lead, "Full cluster crash") {
		t.Fatalf("%s %+v", v.Lead, v.Recover)
	}
	if s := opsSteps1(v.Recover); !strings.Contains(s, "exec -it k3d-ps-mysql-1 -c mysql -- mysqlsh") || !strings.Contains(s, "rebootClusterFromCompleteOutage") || !strings.Contains(s, "k3d-ps-secrets") {
		t.Error(s)
	}
	if opsHasJoin(v, opsJoinServing, "k3d-ps-mysql-0") == nil {
		t.Error("ready, and in a full crash: no reading")
	}
}

func TestOpsMysqlPSAsync(t *testing.T) {
	d := "r02-dupkey-conflict/ps-repl-"
	v := opsOneView(t, opsPSCase(t, opsMyPSFiles(t, "async", [3]string{d + "1.err", d + "2.err", d + "3.err"},
		"  status:\n    conditions:\n    - type: ReplicationLagging\n      status: \"True\"\n      message: \"Replicas lag behind the primary by more than orchestrator's ReasonableReplicationLagSeconds: k3d-ps-mysql-2 (37s)\"\n")), "ps")
	broken := 0
	for _, m := range v.Members {
		if m.State == "Replication stopped" {
			broken++
			if opsHasJoin(v, opsJoinServing, m.Name) == nil {
				t.Errorf("%s: ready and broken, no reading", m.Name)
			}
		}
	}
	if broken == 0 {
		t.Error("the duplicate key stopped no replica")
	}
	if f := opsFactOf(v, "Replicas' lag"); f == nil || f.Value != "k3d-ps-mysql-2 is 37 seconds behind" {
		t.Errorf("%+v", f)
	}
	if f := opsFactOf(v, "Orchestrator"); f == nil || f.Value != "not deployed" {
		t.Errorf("%+v", f)
	}
}

// Orchestrator's pods and what they logged of a lost primary. The lines are written by hand after its source.
func TestOpsMysqlPSOrchestrator(t *testing.T) {
	d := "live-ps-repl/ps-repl-"
	f := opsMyPSFiles(t, "async", [3]string{d + "1.err", d + "2.err", d + "3.err"}, "")
	pods := string(f["default/pods.yaml"])
	for i, ready := range []string{"True", "True", "False"} {
		pods += fmt.Sprintf("- apiVersion: v1\n  kind: Pod\n  metadata:\n    name: k3d-ps-orc-%d\n    namespace: default\n    labels:\n      app.kubernetes.io/component: orchestrator\n      app.kubernetes.io/instance: k3d-ps\n"+
			"  spec:\n    containers:\n    - name: orchestrator\n  status:\n    phase: Running\n    conditions:\n    - type: Ready\n      status: \"%s\"\n", i, ready)
	}
	f["default/pods.yaml"] = []byte(pods)
	f["default/k3d-ps-orc-0/orchestrator.log"] = []byte("2026-09-21 18:40:00 DEBUG raft leader is k3d-ps-orc-1.default:10008; state: Follower\n" +
		"2026-09-21 18:41:00 INFO topology_recovery: detected DeadMaster failure on k3d-ps-mysql-0.k3d-ps-mysql.default:3306\n" +
		"2026-09-21 18:41:09 INFO topology_recovery: RecoverDeadMaster: successfully promoted k3d-ps-mysql-1.k3d-ps-mysql.default:3306\n")
	v := opsOneView(t, opsPSCase(t, f), "ps")
	for label, want := range map[string]string{"Orchestrator": "2 of 3 ready", "Orchestrator's leader": "k3d-ps-orc-1", "Orchestrator's last alarm": "DeadMaster", "Last promotion": "k3d-ps-mysql-1"} {
		found := false
		for _, x := range v.Facts {
			found = found || x.Label == label && x.Value == want && x.Cite != nil
		}
		if !found {
			t.Errorf("no %s: %s", label, want)
		}
	}
}

func TestOpsMysqlLabPXC(t *testing.T) {
	v := opsOneView(t, opsLab(t, "ospxc-healthy"), "pxc")
	if v.Tone != "good" || len(v.Joins) != 0 {
		t.Errorf("healthy: %s %+v", v.Tone, v.Joins)
	}
	v = opsOneView(t, opsLab(t, "ospxc-broken1"), "pxc")
	if j := opsHasJoin(v, opsJoinMemory, "ospxc-pxc-2"); j == nil || j.Tone != "bad" || !strings.Contains(j.Reading, "this is the cause") {
		t.Errorf("killed: %+v", j)
	}
	if j := opsHasJoin(v, opsJoinMemory, "ospxc-pxc-0"); j == nil || !strings.Contains(j.Reading, "At its next restart") {
		t.Errorf("waits: %+v", j)
	}
	if v.Recover == nil || v.Recover.Needed || !strings.HasPrefix(v.Lead, "2 of 3") {
		t.Errorf("%s %+v", v.Lead, v.Recover)
	}
	if len(v.Joins) != 3 {
		t.Errorf("%d joins", len(v.Joins))
	}
}

// A real full crash: every pod is Ready, no member serves, and spec.pxc.autoRecovery is false.
func TestOpsMysqlLabPXCCrash(t *testing.T) {
	v := opsOneView(t, opsLab(t, "ospxc-crash"), "pxc")
	if v.Tone != "bad" || v.Recover == nil || !v.Recover.Needed || v.Recover.From != "ospxc-pxc-0" || !strings.Contains(v.Recover.Why, "60") {
		t.Fatalf("%s %+v", v.Lead, v.Recover)
	}
	if s := opsSteps1(v.Recover); !strings.Contains(s, "exec ospxc-pxc-0 -c pxc -- sh -c 'kill -s USR1 1'") || !strings.Contains(s, "autoRecovery is false") {
		t.Error(s)
	}
	for _, m := range v.Members {
		if m.State != "Waiting to be started" || m.Pos != "60" || opsHasJoin(v, opsJoinServing, m.Name) == nil {
			t.Errorf("%+v", m)
		}
	}
}

func TestOpsMysqlLabWell(t *testing.T) {
	for _, n := range []string{"ospxc-fixed", "ospxc-state4", "osps-fixed", "osps-state4"} {
		v := opsOneView(t, opsLab(t, n), map[bool]string{true: "pxc", false: "ps"}[strings.HasPrefix(n, "ospxc")])
		if v.Tone != "good" || len(v.Joins) != 0 || v.Recover == nil || v.Recover.Needed {
			t.Errorf("%s: %s %s %+v", n, v.Tone, v.Lead, v.Joins)
		}
	}
}

func TestOpsMysqlLabPS(t *testing.T) {
	v := opsOneView(t, opsLab(t, "osps-healthy"), "ps")
	if v.Tone != "good" || len(v.Joins) != 0 {
		t.Errorf("healthy: %s %+v", v.Tone, v.Joins)
	}
	v = opsOneView(t, opsLab(t, "osps-broken1"), "ps")
	if v.Tone != "warn" || !strings.HasPrefix(v.Lead, "2 of 3") || len(v.Joins) != 0 {
		t.Errorf("broken: %s %s %+v", v.Tone, v.Lead, v.Joins)
	}
}

// The page's smoke test draws real views. To write them again:
// OPS_DB_JSON=web/smoke/ops-db.json go test -run TestOpsMysqlViewsForSmoke .
func TestOpsMysqlViewsForSmoke(t *testing.T) {
	out := os.Getenv("OPS_DB_JSON")
	if out == "" {
		t.Skip("OPS_DB_JSON is not set")
	}
	d := "ko-ps-primary-kill/k3d-ps-mysql-"
	one := func(c *opsCase, engine string) *opsDBView {
		v := opsOneView(t, c, engine)
		cut := func(l []opsCite) { // the excerpts are long, and one line of each is enough to draw
			for i := range l {
				for _, x := range l[i].Excerpt {
					if x.N == l[i].Line {
						x.Text = truncate(x.Text, 200)
						if !strings.Contains(x.Text, x.Mark) {
							x.Mark = ""
						}
						l[i].Excerpt = []opsLine{x}
						break
					}
				}
			}
		}
		for i := range v.Members {
			cut(v.Members[i].Cites)
			for _, f := range v.Members[i].Cells {
				if f.Cite != nil {
					f.Cite.Excerpt = nil
				}
			}
		}
		for i := range v.Joins {
			cut(v.Joins[i].Cites)
		}
		for _, f := range v.Facts {
			if f.Cite != nil {
				f.Cite.Excerpt = nil
			}
		}
		return v
	}
	b, err := json.MarshalIndent(map[string]*opsDBView{
		"healthy": one(opsFixture(t, "cluster-dump-pxc.tar.gz"), "pxc"),
		"down":    one(opsDBCase(t, "cluster-dump-pxc.tar.gz", func(f opFiles) { opsCrash(t, f, [3]int{118, 131, 125}, true) }), "pxc"),
		"killed":  one(opsLab(t, "ospxc-broken1"), "pxc"),
		"group":   one(opsPSCase(t, opsMyPSFiles(t, "group-replication", [3]string{d + "0.err", d + "1.err", d + "2.err"}, "")), "ps"),
	}, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Every capture of the lab, whatever its engine: a view, its joins with lines that are there, and no
// reading of Kubernetes against the database where the cluster is well.
func TestOpsMysqlLabEveryEngine(t *testing.T) {
	files, _ := filepath.Glob(opsLabPath("*.tar.gz"))
	if len(files) == 0 {
		t.Skip("no lab here")
	}
	for _, f := range files {
		n := strings.TrimSuffix(filepath.Base(f), ".tar.gz")
		c := opsLab(t, n)
		t0 := time.Now()
		views := c.DB()
		t.Logf("%s: %d views in %s", n, len(views), time.Since(t0))
		if len(views) != 1 {
			t.Errorf("%s: %d views", n, len(views))
		}
		for _, v := range views {
			t.Logf("  [%s] %s", v.Tone, v.Lead)
			for _, j := range v.Joins {
				t.Logf("  join [%s] %s %s: %s / %s => %s", j.Tone, j.Rule, j.Obj.Name, j.K8s, j.DB, j.Reading)
				for _, x := range j.Cites {
					if x.File == "" || x.Line < 1 {
						t.Errorf("%s: %s cites %+v", n, j.Rule, x)
					}
				}
			}
			for _, x := range v.Checks {
				t.Logf("  check [%s] %s: %s | %s", x.Tone, x.Label, x.Value, x.Hint)
			}
			if strings.HasSuffix(n, "-healthy") && n != "osev-healthy" && len(v.Joins) > 0 { // OpenEverest really wrote a buffer pool above the limit there
				t.Errorf("%s: %d joins on a healthy cluster", n, len(v.Joins))
			}
		}
	}
}
