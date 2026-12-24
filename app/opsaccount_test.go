package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// opsAccountCases opens the five fixtures and every real capture of the lab that is on this machine.
func opsAccountCases(t *testing.T) (names []string, cases map[string]*opsCase) {
	t.Helper()
	cases = map[string]*opsCase{}
	for _, n := range opsFixtures {
		names, cases[n] = append(names, n), opsFixture(t, n)
	}
	lab, _ := filepath.Glob(opsLabPath("*.tar.gz"))
	for _, n := range lab {
		data, err := os.ReadFile(n)
		if err != nil {
			continue
		}
		f, err := readOpArchive(data)
		if err != nil {
			t.Errorf("%s: %v", n, err)
			continue
		}
		when := "" // LAB.md; a capture with dbcanvas-extra/ knows its own time
		for word, at := range map[string]string{"-healthy": "14:39:35", "-broken1": "14:43:55", "-broken2": "14:54:10", "-fixed": "15:01:00", "-state4": "15:08:30", "-crash.": "15:14:30"} {
			if strings.Contains(n, word) {
				when = "2026-12-23T" + at + "Z"
			}
		}
		for word, at := range map[string]string{"oscnpg-healthy": "15:23:00", "oscnpg-broken1": "15:25:30", "ospgo-healthy": "15:32:00", "ospgo-broken1": "15:34:30",
			"osshard-healthy": "20:10:20", "osshard-broken1": "20:12:40", "oska-young": "20:48:32", "osev-rejected": "21:10:36", "osev-antiaffinity": "21:15:16", "osev-healthy": "21:19:55", "oska-restarts": "21:03:19", "oska-busy": "21:31:00", "ospg-down": "21:21:00", "ospsa-healthy": "21:30:00", "ospsa-crash": "21:31:00", "ospsmdb-rollout": "21:03:01", "ospxc-crash-extra": "20:48:20"} {
			if strings.Contains(n, word) {
				when = "2026-12-23T" + at + "Z"
			}
		}
		c, err := opsOpen("dump:1", f, when)
		if err != nil {
			t.Errorf("%s: %v", n, err)
			continue
		}
		b := filepath.Base(n)
		names, cases[b] = append(names, b), c
	}
	return names, cases
}

var opsAccBadText = regexp.MustCompile(`\.\.|  |%!|\(\)| ,| \.|, \.|—|\bone members\b|undefined|<nil>`)

func opsAccCheckText(t *testing.T, where, s string) {
	t.Helper()
	if m := opsAccBadText.FindString(s); m != "" {
		t.Errorf("%s: %q in %q", where, m, s)
	}
}

func TestOpsAccountReal(t *testing.T) {
	names, cases := opsAccountCases(t)
	for _, n := range names {
		c := cases[n]
		picks := []string{"all"}
		for _, cl := range c.Clusters() {
			picks = append(picks, cl.ID)
		}
		for _, pick := range picks {
			t0 := time.Now()
			a, tiles, folds := opsAccountOf(c, pick), opsTilesOf(c, pick), opsFoldsOf(c, pick)
			t.Logf("== %s [%s] at %s, %s\n%s\n%s\n%s  healthy=%v", n, pick, c.At.UTC().Format(time.RFC3339), time.Since(t0).Round(time.Millisecond), a.Headline, a.Plain, a.Read, a.Healthy)
			opsAccCheckText(t, n, a.Plain)
			opsAccCheckText(t, n, a.Read)
			if a.Plain == "" || a.Headline == "" || !strings.HasSuffix(a.Plain, ".") {
				t.Errorf("%s: %q %q", n, a.Headline, a.Plain)
			}
			joined := ""
			for _, p := range a.Pieces {
				joined += p.T
			}
			if joined != a.Plain {
				t.Errorf("%s: the pieces are not the text", n)
			}
			if len(tiles) != 7 {
				t.Errorf("%s: %d tiles", n, len(tiles))
			}
			for _, k := range tiles {
				t.Logf("   %-12s %-5s %s | %s", k.Label, k.Tone, k.Value, k.Hint)
				opsAccCheckText(t, n+" "+k.Key, k.Value+" "+k.Hint)
				if k.Value == "" || opsAccToneRank[k.Tone] == 0 && k.Tone != "none" {
					t.Errorf("%s: tile %+v", n, k)
				}
			}
			for _, f := range folds {
				t.Logf("   [%s] %s: %s", f.Key, f.Label, f.Text)
			}
		}
	}
	c := cases["cluster-dump.tar.gz"]
	if a := opsAccountOf(c, "all"); a.Healthy || !strings.Contains(a.Plain, "cluster1 is serving on two of three members") {
		t.Error(a.Plain)
	}
	if a := opsAccountOf(cases["cluster-dump-partial.tar.gz"], "all"); a.Healthy || !strings.Contains(a.Plain, "still starting") {
		t.Error(a.Plain)
	}
	for n, want := range map[string]string{ // what each of these must say, with the whole of the page's parts
		"ospxc-crash.tar.gz": "ospxc is not serving", "ospxc-state4.tar.gz": "ospxc is healthy", "ospgo-healthy.tar.gz": "ospgo is healthy", "oska-young.tar.gz": "still starting", "osev-rejected.tar.gz": "shopdb has no pods, because the operator refuses the custom resource: HAProxy size must be at least 2.",
		"ospgo-broken1.tar.gz": "ospgo is serving on one of two members", "oscnpg-broken1.tar.gz": "oscnpg is serving on three of four members", "osps-state4.tar.gz": "osps is serving on all three members. The operator"} {
		if c := cases[n]; c != nil && !strings.Contains(opsAccountOf(c, "all").Plain, want) {
			t.Errorf("%s does not say %q: %s", n, want, opsAccountOf(c, "all").Plain)
		}
	}
	if c := cases["osev-rejected.tar.gz"]; c != nil {
		cl := c.Clusters()
		if len(cl) != 1 || cl[0].Label != "everest/shopdb" || cl[0].Engine != "everest" || cl[0].UnderEngine != "pxc" || cl[0].Under == nil {
			t.Errorf("a DatabaseCluster and what is beneath it are one cluster: %+v", cl)
		}
		if a := opsAccountOf(c, "all"); strings.Contains(a.Headline, "clusters") || strings.Contains(a.Plain, "namespace ") || strings.Count(a.Plain, ".") > 2 {
			t.Errorf("%s\n%s", a.Headline, a.Plain)
		}
		if id := c.ClusterOf(cl[0].Under); id != cl[0].ID {
			t.Errorf("what is beneath belongs to %q", id)
		}
	}
	for _, n := range names {
		switch n { // LAB.md
		case "osshard-healthy.tar.gz": // taken across a change
			continue
		case "osev-healthy.tar.gz": // serves, with a buffer pool larger than its limit: worth its one sentence
			continue
		case "ospsa-healthy.tar.gz": // MetalLB's controller restarted on a busy machine: the problem part calls that a warning
			continue
		}
		if strings.Contains(n, "healthy") && !opsAccountOf(cases[n], "all").Healthy {
			t.Errorf("%s is healthy: %s", n, opsAccountOf(cases[n], "all").Plain)
		}
		if strings.Contains(n, "broken") && opsAccountOf(cases[n], "all").Healthy {
			t.Errorf("%s is broken", n)
		}
	}
}

func TestOpsMissingReal(t *testing.T) {
	names, cases := opsAccountCases(t)
	for _, n := range names {
		c := cases[n]
		cov := opsCoverageOf(c)
		t.Logf("== %s: %s (%d of %d)\n   %s\n   %s", n, cov.Line, cov.Read, cov.Files, cov.Collector, strings.Join(cov.Notes, "\n   "))
		opsAccCheckText(t, n, cov.Line)
		for _, e := range cov.Errors {
			t.Logf("   ERR %s | %s | %s | %s", e.What, e.Why, e.Cost, e.Cmd)
			if e.What == "" || e.Why == "" || e.Cost == "" {
				t.Errorf("%s: %+v", n, e)
			}
		}
		for _, a := range c.Missing() {
			t.Logf("   MISSING %s\n      %s\n      %s\n      %s %s", a.What, a.Why, a.Cost, strings.ReplaceAll(a.Cmd, "\n", "\n      "), a.Get)
			if a.What == "" || a.Why == "" || a.Cost == "" || a.Cmd == "" && a.Get == "" {
				t.Errorf("%s: %+v", n, a)
			}
			opsAccCheckText(t, n, a.What+" "+a.Why+" "+a.Cost)
		}
		if n == "cluster-dump.tar.gz" || strings.HasPrefix(n, "ospxc-broken") {
			t.Log("\n" + opsAskText(c, opsAsksFor(c, nil, "all")))
		}
	}
	has := func(n, word string) bool {
		for _, a := range cases[n].Missing() {
			if strings.Contains(a.What, word) {
				return true
			}
		}
		return false
	}
	if !has("cluster-dump.tar.gz", "Services") || !has("cluster-dump-partial.tar.gz", "logs of") {
		t.Error("the old collector writes no Services, and the partial capture lacks logs")
	}
	for _, n := range names {
		if strings.HasPrefix(n, "os") && has(n, "Services") {
			t.Errorf("%s has Services", n)
		}
	}
}

// ---------------------------------------------------------------- hand-made

var opsAccHandAt = time.Date(2026, 12, 22, 14, 6, 0, 0, time.UTC)

func opsAccHandMS(day, h, m int) int64 {
	return time.Date(2026, 12, day, h, m, 0, 0, time.UTC).UnixMilli()
}

func opsAccHandServe(name string, want, ready int, down ...string) *opsAccServe {
	return &opsAccServe{Cluster: opsCluster{ID: "pxc/PerconaXtraDBCluster/" + name, NS: "pxc", Engine: "pxc", State: "ready", Obj: &opsRef{Kind: "PerconaXtraDBCluster", NS: "pxc", Name: name}},
		Name: name, Want: want, Ready: ready, Down: down, Started: true, Since: opsAccHandMS(22, 13, 14) * int64(min(1, len(down)))}
}

func opsAccHandProblem(id, cluster, clause, stake string) *opsProblem {
	return &opsProblem{ID: id, Sig: id, Severity: "critical", Title: "Title of " + id, Clause: clause, Stake: stake, Now: true, Cluster: "pxc/PerconaXtraDBCluster/" + cluster}
}

func TestOpsAccountHandMade(t *testing.T) {
	oom := opsAccHandProblem("oom", "cluster1", "cluster1-pxc-1 has been killed for memory 14 times since 13:12 UTC, because its buffer pool (3 GB) is larger than its container's limit (2 Gi)", opsStakeRedundancy)
	oom.Explains = []string{"f1", "f2", "f3"}
	backup := opsAccHandProblem("backup", "cluster1", "no backup has succeeded since 19 Dec", opsStakeData)
	backup.Explains = []string{"f4"}
	tls := opsAccHandProblem("tls", "cluster1", "TLS expires in 12 days with nothing set to renew it", opsStakeDeadline)
	tls.Severity, tls.Explains = "warning", []string{"f5"}
	finds := []*opsFinding{{ID: "f1", Severity: "critical"}, {ID: "f2", Severity: "critical"}, {ID: "f3", Severity: "warning"}, {ID: "f4", Severity: "critical"}, {ID: "f5", Severity: "warning"}, {ID: "f6", Severity: "warning", Title: "x"}, {ID: "f7", Severity: "note", Group: "collector"}}
	mark := func(p *opsProblem) *opsProblem {
		q := *p
		q.Aside = &opsMark{Sig: p.Sig, Reason: "lab cluster.", By: "Jaime", At: "2026-12-22T15:00:00Z"}
		return &q
	}
	noClause := &opsProblem{ID: "nc", Severity: "critical", Title: "Pod cluster1-pxc-1 cannot pull its image.", Now: true, Since: opsAccHandMS(22, 13, 30), Stake: opsStakeRedundancy}
	past := &opsProblem{ID: "past", Severity: "warning", Clause: "node-b was out of memory", Since: opsAccHandMS(21, 9, 0), Stake: opsStakeHygiene}
	two := opsAccHandServe("cluster1", 3, 2, "cluster1-pxc-1")
	all := opsAccHandServe("cluster1", 3, 3)
	down := opsAccHandServe("orders", 3, 0, "orders-pxc-0", "orders-pxc-1", "orders-pxc-2")
	ordersOOM := opsAccHandProblem("oom2", "orders", "none of its volumes can be mounted", opsStakeDown)
	good := []opsAccCheck{{opsTile: opsTile{Key: "nodes", Tone: "good"}, say: "its three nodes are Ready and under no pressure"}, {opsTile: opsTile{Key: "backups", Tone: "none"}, blind: "no backup is set up"}}
	certs := []opsAccCheck{{opsTile: opsTile{Key: "certificates", Label: "Certificates", Tone: "warn", Value: "12 days"}, end: time.Date(2027, 1, 3, 14, 6, 0, 0, time.UTC).UnixMilli(), what: "cluster1-ssl"}}
	mongo := opsAccHandServe("m", 3, 1)
	mongo.Sets = []opsAccPart{{Name: "rs0", Want: 3, Ready: 1}}
	front := opsAccHandServe("cluster1", 3, 3)
	front.Fronts = []opsAccPart{{Name: "HAProxy", Want: 2}}
	starting := opsAccHandServe("cluster1", 3, 1)
	starting.Started, starting.Began = false, opsAccHandMS(22, 14, 3)
	paused := opsAccHandServe("cluster1", 0, 0)
	paused.Paused = true

	for _, x := range []struct {
		name    string
		in      opsAccountIn
		want    string
		read    string
		healthy bool
	}{
		{"three", opsAccountIn{Serves: []*opsAccServe{two}, Probs: []*opsProblem{oom, backup, tls}, Finds: finds, Read: 214},
			"cluster1 is serving on two of three members. cluster1-pxc-1 has been killed for memory 14 times since 13:12 UTC, because its buffer pool (3 GB) is larger than its container's limit (2 Gi). Separately, no backup has succeeded since 19 Dec, and TLS expires in 12 days with nothing set to renew it.",
			"Read from 214 files. 5 of 6 findings are explained by the three problems below.", false},
		{"one", opsAccountIn{Serves: []*opsAccServe{two}, Probs: []*opsProblem{oom}, Read: 1},
			"cluster1 is serving on two of three members. cluster1-pxc-1 has been killed for memory 14 times since 13:12 UTC, because its buffer pool (3 GB) is larger than its container's limit (2 Gi).", "Read from 1 file.", false},
		{"a deadline only", opsAccountIn{Serves: []*opsAccServe{all}, Probs: []*opsProblem{tls}, Finds: finds[4:5], Read: 90},
			"cluster1 is serving on all three members. TLS expires in 12 days with nothing set to renew it.", "Read from 90 files. Its one finding is explained by the problem below.", false},
		{"a deadline no problem speaks of", opsAccountIn{Serves: []*opsAccServe{all}, Probs: []*opsProblem{backup}, Checks: certs},
			"cluster1 is serving on all three members. No backup has succeeded since 19 Dec. The nearest deadline is 3 Jan 2027, in 12 days, when the certificate in cluster1-ssl expires.", "", false},
		{"two clusters", opsAccountIn{Serves: []*opsAccServe{two, down, opsAccHandServe("web", 1, 1)}, Probs: []*opsProblem{ordersOOM, oom}},
			"cluster1 is serving on two of three members. cluster1-pxc-1 has been killed for memory 14 times since 13:12 UTC, because its buffer pool (3 GB) is larger than its container's limit (2 Gi). orders is down: none of its three members has been ready since 13:14 UTC. None of its volumes can be mounted. web is serving on its one member, with no problem found.", "", false},
		{"all set aside", opsAccountIn{Serves: []*opsAccServe{all}, Probs: []*opsProblem{mark(backup)}, Finds: finds[3:4], Read: 90},
			"cluster1 is serving on all three members. Nothing else needs attention: the one problem found was set aside by Jaime (lab cluster).", "Read from 90 files. Its one finding is explained by the one set aside.", false},
		{"healthy", opsAccountIn{Serves: []*opsAccServe{all}, Checks: good, Read: 119},
			"cluster1 is healthy: it serves on all three members and its three nodes are Ready and under no pressure; no backup is set up.", "Read from 119 files.", true},
		{"no clause", opsAccountIn{Serves: []*opsAccServe{two}, Probs: []*opsProblem{noClause, past}},
			"cluster1 is serving on two of three members. Pod cluster1-pxc-1 cannot pull its image (since 13:30 UTC). Separately, node-b was out of memory at 21 Dec 09:00 UTC, which was over by the time of the capture.", "", false},
		{"no problem, a member gone", opsAccountIn{Serves: []*opsAccServe{two}, Finds: []*opsFinding{{ID: "a", Severity: "critical", Title: "Pod puller is ErrImagePull"}}, Read: 9},
			"cluster1 is serving on two of three members: cluster1-pxc-1 has not been ready since 13:14 UTC. One critical finding is not part of any problem: pod puller is ErrImagePull.", "Read from 9 files. 1 finding, not part of a problem.", false},
		{"no majority", opsAccountIn{Serves: []*opsAccServe{mongo}}, "m cannot take writes: one of three members of rs0 is up, and electing a primary takes two. No problem was found in it.", "", false},
		{"no proxy", opsAccountIn{Serves: []*opsAccServe{front}}, "cluster1 is serving on all three members, but none of its two HAProxy pods is ready, so clients that connect through HAProxy get no answer. No problem was found in it.", "", false},
		{"starting", opsAccountIn{Serves: []*opsAccServe{starting}}, "cluster1 was still starting when this was taken, 3 minutes after it began: one of three members was ready. No problem was found in it.", "", false},
		{"paused", opsAccountIn{Serves: []*opsAccServe{paused}}, "cluster1 is paused: its resource says so, and none of its members runs. No problem was found in it.", "", false},
		{"nothing", opsAccountIn{Operator: true}, "This capture has an operator and no database cluster for it to run: either none was created, or the collector was not asked for its kind.", "", false},
	} {
		x.in.At = opsAccHandAt
		a := opsAccWriteAccount(x.in)
		if a.Plain != x.want {
			t.Errorf("%s:\n got %s\nwant %s", x.name, a.Plain, x.want)
		}
		if x.read != "" && a.Read != x.read {
			t.Errorf("%s: %s", x.name, a.Read)
		}
		if a.Healthy != x.healthy {
			t.Errorf("%s: healthy %v", x.name, a.Healthy)
		}
		opsAccCheckText(t, x.name, a.Plain+" "+a.Read)
	}
	begun := opsAccHandProblem("st", "cluster1", "cluster1 is still starting", opsStakeDown)
	begun.Rule = "starting"
	if a := opsAccWriteAccount(opsAccountIn{At: opsAccHandAt, Serves: []*opsAccServe{starting}, Probs: []*opsProblem{begun}}); a.Plain != "cluster1 was still starting when this was taken, 3 minutes after it began: one of three members was ready." || a.Pieces[0].Prob != "st" {
		t.Errorf("%+v", a)
	}
	begun.Rule = "galera-down"
	if a := opsAccWriteAccount(opsAccountIn{At: opsAccHandAt, Serves: []*opsAccServe{starting}, Probs: []*opsProblem{begun}}); !strings.HasSuffix(a.Plain, "was ready.") {
		t.Errorf("%+v", a)
	}

	a := opsAccWriteAccount(opsAccountIn{At: opsAccHandAt, Serves: []*opsAccServe{two}, Probs: []*opsProblem{oom, mark(backup)}, Finds: finds, Read: 3})
	if a.Aside != "1 problem set aside by Jaime" || a.Read != "Read from 3 files. 3 of 6 findings are explained by the problem below, 1 by the one set aside." {
		t.Errorf("%q %q", a.Aside, a.Read)
	}
	led := false
	for _, p := range a.Pieces {
		led = led || p.Prob == "oom"
	}
	if !led {
		t.Error("no piece leads to the problem")
	}
	f := opsAccListFolds([]*opsProblem{oom, mark(backup)}, finds, []opsLint{{ID: "l", Title: "Automatic upgrades are on"}, {ID: "m", Title: "used", Prob: "oom"}})
	if len(f) != 3 || f[0].Label != "2 findings not explained" || f[1].Text != "Automatic upgrades are on" || !strings.Contains(f[2].Text, "lab cluster. (Jaime 22 Dec 2026)") {
		t.Errorf("%+v", f)
	}
	// Many problems: four are told, the deadline always among them.
	var many []*opsProblem
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		many = append(many, opsAccHandProblem(n, "cluster1", "part "+n+" fails since 13:00 UTC", opsStakeDown))
	}
	a = opsAccWriteAccount(opsAccountIn{At: opsAccHandAt, Serves: []*opsAccServe{all}, Probs: append(many, tls)})
	if !strings.Contains(a.Plain, "TLS expires in 12 days") || !strings.HasSuffix(a.Plain, "Two more problems are below.") {
		t.Error(a.Plain)
	}
	opsAccCheckText(t, "many", a.Plain)
}

// ---------------------------------------------------------------- the collector's errors

func TestOpsCollectorErrors(t *testing.T) {
	for _, x := range []struct{ in, kind, pod, file, res, why string }{
		{"kubectl port-forward\nsignal: killed", "tunnel", "", "", "", "signal: killed"},
		{"kubectl pxc cluster1-pxc-0\nstderr: ERROR 1045 (28000): Access denied for user 'root'@'localhost'", "summary", "cluster1-pxc-0", "", "", "refused the login"},
		{"kubectl -n demo-db -c logs cp cluster1-pxc-0:var/lib/mysql/grastate.dat /dev/stdout\nerror: exit status 1, stderr: Error from server (BadRequest): container logs is not valid for pod cluster1-pxc-0", "copy", "cluster1-pxc-0", "var/lib/mysql/grastate.dat", "", "does not have"},
		{"kubectl logs a-0 --namespace default --all-containers\nerror: exit status 1, stderr: container \"x\" in pod \"a-0\" is waiting to start: PodInitializing\n, stdout: \n\nmore", "log", "a-0", "", "", "still starting"},
		{"time=2026-12-23T14:43:55Z level=error msg=error while creating summary for default/ospxc-pxc-2: stderr: ERROR 2013 (HY000): Lost connection to server", "summary", "ospxc-pxc-2", "", "", "closed the connection"},
		{"time=2026-12-23T14:43:55Z level=error msg=port forwarding failed: lost connection to pod", "tunnel", "", "", "", "lost"},
		{"kubectl get nodes -o yaml\nError from server (Forbidden): nodes is forbidden: User \"x\" cannot list resource \"nodes\" in API group \"\" at the cluster scope", "list", "", "", "nodes", "not allowed"},
		{"time=2026-12-23T14:39:30Z level=error msg=error while streaming files from pod: command terminated with exit code 2 (stderr: tar: var/lib/mysql/innobackup.move.log: Cannot stat: No such file or directory", "absent", "", "var/lib/mysql/innobackup.move.log", "", "no such file"},
	} {
		b := opsAccErrorBlocks([]byte("\n" + x.in + "\n"))
		if len(b) != 1 {
			t.Errorf("%q: %d entries", x.in, len(b))
			continue
		}
		e := opsAccReadErr(b[0])
		if e.Kind != x.kind || e.Pod != x.pod || e.File != x.file || e.Resource != x.res || !strings.Contains(e.Reason, x.why) {
			t.Errorf("%q: %+v", x.in, e)
		}
	}
}

// The supplement makes the list shorter, and a hostile name cannot leave its place in a command.
func TestOpsMissingExtra(t *testing.T) {
	data, err := os.ReadFile("testdata/cluster-dump.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	f, _ := readOpArchive(data)
	open := func() *opsCase {
		c, err := opsOpen("dump:1", f, "")
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	what := func(c *opsCase) (s string) {
		for _, a := range c.Missing() {
			s += a.What + "\n"
		}
		return s
	}
	before := what(open())
	for _, w := range []string{"containers that ended", "Services", "Who changed"} {
		if !strings.Contains(before, w) {
			t.Errorf("%q is not said to be missing:\n%s", w, before)
		}
	}
	c := open()
	info := opsCaptureInfo{Format: opsExtraFormat, Collector: "3.7.2", Options: opsCaptureOptions{LogLines: 2000}, Steps: []opsExtraStep{{Name: opsStepServices, State: "done"}, {Name: opsStepSecrets, State: "done"}}}
	for _, o := range c.Kind("Pod") {
		if strings.HasPrefix(o.Metadata.Name, "crasher") {
			l := opsExtraLog{NS: "demo-db", Pod: o.Metadata.Name, Container: "crasher", File: opsExtraDir + "previous/demo-db/" + o.Metadata.Name + "/crasher.log"}
			f[l.File] = []byte("exit\n")
			info.Previous = append(info.Previous, l)
		}
	}
	f[opsExtraDir+"capture.json"], _ = json.Marshal(info)
	f[opsExtraDir+"objects.json"] = []byte(`{"items":[{"kind":"ConfigMap","name":"a","managers":[{"manager":"kubectl-edit"}]}]}`)
	after := what(open())
	for _, w := range []string{"ended", "Services", "Who changed", "Which keys"} {
		if strings.Contains(after, w) {
			t.Errorf("%q is in the supplement:\n%s", w, after)
		}
	}
	if v := opsCoverageOf(open()); !strings.Contains(v.Collector, "3.7.2, with what DBCanvas read") || !strings.Contains(strings.Join(v.Notes, " "), "last 2000 lines") {
		t.Errorf("%+v", v)
	}
	if s := opsAccSh("a;rm -rf $(x)'"); s != `'a;rm -rf $(x)'\'''` {
		t.Error(s)
	}
}

// ---------------------------------------------------------------- marks

func TestOpsMarks(t *testing.T) {
	app := newTestApp(t)
	data, err := os.ReadFile("testdata/cluster-dump-pxc.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "a.tar.gz")
	os.WriteFile(file, data, 0o600)
	id, err := app.store.InsertK8sDump(k8sDump{Cluster: "x", CapturedAt: "2026-09-21T23:40:00Z", Path: file})
	if err != nil {
		t.Fatal(err)
	}
	c, err := app.opsCaseOf(id)
	if err != nil {
		t.Fatal(err)
	}
	defer opsForget(c.Src)
	opsMemo(c, "problems", func() []*opsProblem {
		return []*opsProblem{{ID: "p1", Sig: "sig/1", Severity: "warning", Title: "No backups", Stake: opsStakeHygiene, Now: true}}
	})
	if len(c.Problems()) != 1 || c.Problems()[0].ID != "p1" {
		t.Fatal("the problems were made before the test could")
	}
	post := func(body string) (int, string) {
		w := httptest.NewRecorder()
		app.handleOpsMark(w, withPrincipal(httptest.NewRequest("POST", "/api/opsummary/mark", bytes.NewBufferString(body)), principal{User: User{Username: "jaime"}}))
		return w.Code, w.Body.String()
	}
	src := `"src":"` + c.Src + `"`
	for body, code := range map[string]int{`{` + src + `,"sig":"sig/1","on":true}`: 400, `{` + src + `,"sig":"other","on":true,"reason":"x"}`: 404, `{` + src + `,"on":true,"reason":"x"}`: 400} {
		if got, s := post(body); got != code {
			t.Errorf("%s: %d %s", body, got, s)
		}
	}
	if code, s := post(`{` + src + `,"sig":"sig/1","on":true,"reason":" lab  cluster "}`); code != 200 || !strings.Contains(s, `"reason":"lab cluster"`) || !strings.Contains(s, `"by":"jaime"`) {
		t.Errorf("%d %s", code, s)
	}
	a := opsAccountOf(c, "all")
	if a.Aside != "1 problem set aside by jaime" {
		t.Errorf("%+v", a)
	}
	w := httptest.NewRecorder()
	app.handleOpsAsk(w, withPrincipal(httptest.NewRequest("GET", "/api/opsummary/ask?src="+c.Src, nil), principal{User: User{Username: "jaime"}}))
	var ans struct {
		Asks []opsAsk
		Text string
	}
	if json.Unmarshal(w.Body.Bytes(), &ans); w.Code != http.StatusOK || len(ans.Asks) == 0 || !strings.Contains(ans.Text, "kubectl get ") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if code, s := post(`{` + src + `,"sig":"sig/1","on":false}`); code != 200 || !strings.Contains(s, `"aside":[]`) {
		t.Errorf("%d %s", code, s)
	}
	post(`{` + src + `,"sig":"sig/1","on":true,"reason":"again"}`)
	if err := app.store.DeleteK8sDump(id); err != nil {
		t.Fatal(err)
	}
	if l, _ := app.store.opsMarks(id); len(l) != 0 {
		t.Errorf("the marks outlived the capture: %+v", l)
	}
}
