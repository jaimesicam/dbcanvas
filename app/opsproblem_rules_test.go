package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

// Small archives made from the real ones: the objects of a fixture without its logs, with one thing
// changed. Every rule has one where it fires and one where it must not.

type opsCapEdit struct {
	t    *testing.T
	f    opFiles
	when string
}

const (
	opsEdPXC  = "k3d-00"
	opsEdWhen = "2026-09-21T23:40:00Z"
)

var opsRaw = map[string]opFiles{} // the fixtures, unpacked once

// opsFrom takes a fixture's objects. Logs and what is not in the namespaces that matter stay behind.
func opsFrom(t *testing.T, name string) *opsCapEdit {
	t.Helper()
	if opsRaw[name] == nil {
		data, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if opsRaw[name], err = readOpArchive(data); err != nil {
			t.Fatal(err)
		}
	}
	e := &opsCapEdit{t: t, f: opFiles{}, when: opsEdWhen}
	for n, b := range opsRaw[name] {
		ns, rest, _ := strings.Cut(n, "/")
		if n == "nodes.yaml" || (ns == "default" || ns == "demo-db") && !strings.Contains(rest, "/") && !strings.HasPrefix(rest, "cluster") && rest != "events.yaml" {
			e.f[n] = b
		}
	}
	return e
}

func (e *opsCapEdit) list(file string, f func(items []any) []any) {
	e.t.Helper()
	doc := map[string]any{"apiVersion": "v1", "kind": "List", "items": []any{}}
	if b := e.f[file]; b != nil {
		if err := yaml.Unmarshal(b, &doc); err != nil {
			e.t.Fatal(file, err)
		}
	}
	items, _ := doc["items"].([]any)
	doc["items"] = f(items)
	b, err := yaml.Marshal(doc)
	if err != nil {
		e.t.Fatal(err)
	}
	e.f[file] = b
}

// set changes fields of one object: path, value, path, value …; a nil value takes the field away.
func (e *opsCapEdit) set(file, name string, kv ...any) *opsCapEdit {
	e.t.Helper()
	hit := false
	e.list(file, func(items []any) []any {
		for _, it := range items {
			m := it.(map[string]any)
			if opsAt(m, "metadata.name") != name {
				continue
			}
			hit = true
			for i := 0; i+1 < len(kv); i += 2 {
				opsPut(m, opsSteps(kv[i].(string)), kv[i+1])
			}
		}
		return items
	})
	if !hit {
		e.t.Fatalf("no %s in %s", name, file)
	}
	return e
}

func opsPut(at any, steps []string, v any) {
	for i, s := range steps {
		last := i == len(steps)-1
		if !strings.HasPrefix(s, "[") {
			m := at.(map[string]any)
			if last {
				if v == nil {
					delete(m, s)
				} else {
					m[s] = v
				}
				return
			}
			if m[s] == nil {
				m[s] = map[string]any{}
			}
			at = m[s]
			continue
		}
		next := opsAt(at, s)
		if next == nil {
			panic("no " + s)
		}
		at = next
	}
}

func (e *opsCapEdit) add(file, text string) *opsCapEdit {
	e.t.Helper()
	var o map[string]any
	if err := yaml.Unmarshal([]byte(text), &o); err != nil {
		e.t.Fatal(err, text)
	}
	e.list(file, func(items []any) []any { return append(items, o) })
	return e
}

func (e *opsCapEdit) drop(file, name string) *opsCapEdit {
	e.list(file, func(items []any) []any {
		return slices.DeleteFunc(items, func(x any) bool { return opsAt(x, "metadata.name") == name })
	})
	return e
}

func (e *opsCapEdit) log(name, text string) *opsCapEdit { e.f[name] = []byte(text); return e }

func (e *opsCapEdit) event(kind, name, reason, msg, first, last string, n int) *opsCapEdit {
	o := map[string]any{"apiVersion": "v1", "kind": "Event", "type": "Warning", "reason": reason, "message": msg, "count": n, "firstTimestamp": first, "lastTimestamp": last,
		"metadata": map[string]any{"name": fmt.Sprintf("%s.%d", name, len(e.f["default/events.yaml"])), "namespace": "default"}, "involvedObject": map[string]any{"kind": kind, "name": name, "namespace": "default"}}
	e.list("default/events.yaml", func(items []any) []any { return append(items, o) })
	return e
}

func (e *opsCapEdit) open() *opsCase {
	e.t.Helper()
	c, err := opsOpen("dump:1", e.f, e.when)
	if err != nil {
		e.t.Fatal(err)
	}
	return c
}

const (
	opsPods = "default/pods.yaml"
	opsSets = "default/statefulsets.yaml"
	opsCRs  = "default/perconaxtradbclusters.pxc.percona.com.yaml"
)

// down makes PXC members not ready, with what stands above them.
func (e *opsCapEdit) down(pods ...string) *opsCapEdit {
	for _, p := range pods {
		e.set(opsPods, p, "status.conditions[type=Ready].status", "False", "status.conditions[type=Ready].lastTransitionTime", "2026-09-21T23:30:00Z", "status.containerStatuses[name=pxc].ready", false)
	}
	left := 3 - len(pods)
	e.set(opsSets, opsEdPXC+"-pxc", "status.readyReplicas", left)
	e.set(opsCRs, opsEdPXC, "status.state", "initializing", "status.pxc.ready", left, "status.pxc.status", "initializing")
	e.set("default/poddisruptionbudgets.yaml", opsEdPXC+"-pxc", "status.currentHealthy", left, "status.disruptionsAllowed", 0)
	return e
}

func (e *opsCapEdit) crash(pod, reason string, code, restarts int) *opsCapEdit {
	end := map[string]any{"terminated": map[string]any{"exitCode": code, "reason": reason, "startedAt": "2026-09-21T23:38:00Z", "finishedAt": "2026-09-21T23:39:00Z"}}
	return e.set(opsPods, pod, "status.containerStatuses[name=pxc].restartCount", restarts, "status.containerStatuses[name=pxc].lastState", end,
		"status.containerStatuses[name=pxc].state", map[string]any{"waiting": map[string]any{"reason": "CrashLoopBackOff", "message": "back-off 5m0s restarting failed container"}})
}

func opsRuleNames(c *opsCase) (out []string) {
	for _, p := range c.Problems() {
		out = append(out, p.Rule)
	}
	return out
}

func opsWant(t *testing.T, c *opsCase, rule string) *opsProblem {
	t.Helper()
	var hit []*opsProblem
	for _, p := range c.Problems() {
		opsSound(t, c, p)
		if p.Rule == rule {
			hit = append(hit, p)
		}
	}
	if len(hit) != 1 {
		t.Fatalf("%s: want one, got %d of %v\n%s", rule, len(hit), opsRuleNames(c), opsDump(c))
	}
	return hit[0]
}

func opsNot(t *testing.T, c *opsCase, rules ...string) {
	t.Helper()
	for _, p := range c.Problems() {
		opsSound(t, c, p)
		if slices.Contains(rules, p.Rule) {
			t.Fatalf("%s must not fire:\n%s", p.Rule, opsDump(c))
		}
	}
}

// opsSound is what holds for every problem.
func opsSound(t *testing.T, c *opsCase, p *opsProblem) {
	t.Helper()
	bad := func(f string, a ...any) { t.Helper(); t.Errorf("%s (%s): "+f, append([]any{p.ID, p.Title}, a...)...) }
	if p.Title == "" || p.Clause == "" || p.Rank == "" || p.Stake == "" || p.Sig == "" || opsSeverityRank[p.Severity] == 0 && p.Severity != "critical" {
		bad("something is empty: %+v", *p)
	}
	if strings.HasSuffix(p.Clause, ".") || strings.Contains(p.Title+p.Clause+p.Rank, "  ") || strings.Contains(p.Title+p.Clause+p.Detail, "—") {
		bad("clause %q rank %q", p.Clause, p.Rank)
	}
	if len(p.Alts) == 0 || len(p.Next) == 0 || p.Test == nil || p.Test.Kind == "" {
		bad("%d alternatives, %d next, test %+v", len(p.Alts), len(p.Next), p.Test)
	}
	if len(p.Steps) == 0 || p.Steps[0].Role != opsCause || len(p.Steps[0].Evidence) == 0 {
		bad("no cause with evidence")
	}
	if strings.ContainsAny(p.ID, " /:@") {
		bad("id")
	}
	for _, s := range p.Steps {
		if s.Trust == opsInferred && s.Rule == "" || s.Trust == opsRecorded && len(s.Evidence) == 0 {
			bad("step %q: %s, rule %q, %d cites", s.Title, s.Trust, s.Rule, len(s.Evidence))
		}
		for _, x := range s.Evidence {
			if len(c.Files[x.File]) == 0 || x.Line < 1 || x.Claim == "" {
				bad("step %q cites %s:%d %q", s.Title, x.File, x.Line, x.Claim)
			}
		}
	}
	ids := map[string]bool{}
	for _, f := range c.Findings() {
		if ids[f.ID] {
			bad("finding %s twice", f.ID)
		}
		ids[f.ID] = true
	}
	for _, id := range p.Explains {
		if !ids[id] {
			bad("explains %s, which is no finding", id)
		}
	}
}

func opsMustHave(t *testing.T, what, s string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(s, w) {
			t.Errorf("%s: %q has no %q", what, s, w)
		}
	}
}

func opsStepTitles(p *opsProblem) string {
	var l []string
	for _, s := range p.Steps {
		l = append(l, s.Role+"/"+s.Trust+": "+s.Title)
	}
	return strings.Join(l, "\n")
}

func opsNextText(p *opsProblem) string {
	var l []string
	for _, n := range p.Next {
		l = append(l, n.Title+" | "+n.Text+" | "+n.Cmd)
	}
	return strings.Join(l, "\n")
}

const opsPXCFix = "cluster-dump-pxc.tar.gz"

func opsPool(size string) string {
	return "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: k3d-00-pxc\n  namespace: default\ndata:\n  init.cnf: |\n    [mysqld]\n    innodb_buffer_pool_size=" + size + "\n"
}

// ---------------------------------------------------------------- memory

func TestOpsProblemMemory(t *testing.T) {
	limit := func(e *opsCapEdit) *opsCapEdit {
		return e.set(opsPods, "k3d-00-pxc-1", "spec.containers[name=pxc].resources", map[string]any{"limits": map[string]any{"memory": "2Gi"}})
	}
	// The setting is larger than the limit.
	c := limit(opsFrom(t, opsPXCFix).down("k3d-00-pxc-1").crash("k3d-00-pxc-1", "OOMKilled", 137, 14)).add("default/configmaps.yaml", opsPool("3G")).open()
	p := opsWant(t, c, "oom-setting")
	opsMustHave(t, "clause", p.Clause, "k3d-00-pxc-1 has restarted 14 times", "buffer pool (3 GiB)", "limit (2 GiB)")
	opsMustHave(t, "rank", p.Rank, "one more loss stops writes")
	opsMustHave(t, "next", opsNextText(p), `kubectl -n default patch pxc k3d-00 --type merge -p '{"spec":{"pxc":{"resources":{"limits":{"memory":"5Gi"}}}}}'`, "a change made on the StatefulSet is put back")
	if p.Stake != opsStakeRedundancy || p.Severity != "critical" || !p.Now {
		t.Errorf("%s %s %v", p.Stake, p.Severity, p.Now)
	}
	if n := len(c.Problems()); n != 1 {
		t.Errorf("one cause, %d problems: %v", n, opsRuleNames(c))
	}
	for _, f := range c.Findings() {
		if f.Severity == "critical" && !slices.Contains(p.Explains, f.ID) {
			t.Errorf("not explained: %s", f.ID)
		}
	}
	// A setting of a quarter of the limit is not the cause: the limit is, and the rest is a question.
	c = limit(opsFrom(t, opsPXCFix).down("k3d-00-pxc-1").crash("k3d-00-pxc-1", "OOMKilled", 137, 14)).add("default/configmaps.yaml", opsPool("512M")).open()
	opsNot(t, c, "oom-setting")
	opsMustHave(t, "detail", opsWant(t, c, "oom").Detail, "25%", "does not explain it")
	// 137 without the reason is a stop by force, not proof of memory.
	c = limit(opsFrom(t, opsPXCFix).down("k3d-00-pxc-1").crash("k3d-00-pxc-1", "Error", 137, 14)).add("default/configmaps.yaml", opsPool("3G")).open()
	opsNot(t, c, "oom", "oom-setting")
	opsWant(t, c, "crash-loop")
	// Nobody was killed yet.
	p = opsWant(t, limit(opsFrom(t, opsPXCFix)).set(opsPods, "k3d-00-pxc-0", "spec.containers[name=pxc].resources", map[string]any{"limits": map[string]any{"memory": "2Gi"}}).add("default/configmaps.yaml", opsPool("3G")).open(), "memory-setting")
	if p.Severity != "warning" {
		t.Error(p.Severity)
	}
	opsNot(t, limit(opsFrom(t, opsPXCFix)).add("default/configmaps.yaml", opsPool("1G")).open(), "memory-setting")
}

func TestOpsProblemMemorySettings(t *testing.T) {
	b := func(c *opsCase) *opsBuild {
		return &opsBuild{c: c, finds: c.Findings(), w: newK8sWhyer(c.Moment), took: map[string]*opsDraft{}, of: map[*opsProblem]*opsDraft{}}
	}
	read := func(c *opsCase, pod string) *opsMemSet {
		x := b(c)
		return x.memory(x.w.podOf(c.Obj("Pod", "default", pod).k3dRawItem))
	}
	if m := read(opsFixture(t, "cluster-dump-psmdb.tar.gz"), "my-cluster-name-rs0-0"); m == nil || m.Bytes != 1<<28 || !m.Auto || len(m.Cites) == 0 || m.Cites[0].Line == 0 {
		t.Errorf("mongod's cache: %+v", m)
	}
	if m := read(opsFixture(t, "cluster-dump-pg.tar.gz"), "k3d-pg-instance1-4l9g-0"); m == nil || m.Bytes != 64<<20 || m.Path == "" {
		t.Errorf("shared_buffers: %+v", m)
	}
	c := opsFrom(t, opsPXCFix).set(opsCRs, opsEdPXC, "spec.pxc.configuration", "[mysqld]\ninnodb-buffer-pool-size = 1536M\n").open()
	if m := read(c, "k3d-00-pxc-0"); m == nil || m.Bytes != 1536<<20 || m.Path != "spec.pxc.configuration" || !strings.Contains(m.Cites[0].Excerpt[2].Text, "1536M") {
		t.Errorf("the buffer pool of the custom resource: %+v", m)
	}
}

// ---------------------------------------------------------------- what is named and not there

func (e *opsCapEdit) refused(pod, msg string) *opsCapEdit {
	return e.set(opsPods, pod, "status.phase", "Pending", "status.containerStatuses[name=pxc].state", map[string]any{"waiting": map[string]any{"reason": "CreateContainerConfigError", "message": msg}},
		"status.containerStatuses[name=pxc].lastState", map[string]any{}, "status.containerStatuses[name=pxc].restartCount", 0)
}

func TestOpsProblemMissingSecret(t *testing.T) {
	msg := `secret "my-env" not found`
	c := opsFrom(t, opsPXCFix).down("k3d-00-pxc-1").refused("k3d-00-pxc-1", msg).event("Pod", "k3d-00-pxc-1", "Failed", "Error: "+msg, "2026-09-21T23:31:00Z", "2026-09-21T23:39:30Z", 40).open()
	p := opsWant(t, c, "secret-absent")
	opsMustHave(t, "steps", opsStepTitles(p), "Secret my-env does not exist", "k3d-00-pxc-1 cannot start", "StatefulSet k3d-00-pxc has 2 of 3")
	if p.Since != opsMS("2026-09-21T23:31:00Z") || p.Test.Kind != "secret-exists" || len(c.Problems()) != 1 {
		t.Errorf("%+v %v", p, opsRuleNames(c))
	}
	// It is in the capture: the kubelet's message is older than the Secret.
	c = opsFrom(t, opsPXCFix).down("k3d-00-pxc-1").refused("k3d-00-pxc-1", msg).add("default/secrets.yaml", "apiVersion: v1\nkind: Secret\nmetadata: {name: my-env, namespace: default}\n").open()
	opsNot(t, c, "secret-absent")
	// A mount that failed before the container started is how every new pod begins.
	c = opsFrom(t, opsPXCFix).event("Pod", "k3d-00-pxc-1", "FailedMount", `MountVolume.SetUp failed for volume "ssl" : secret "k3d-00-ssl" not found`, "2026-09-21T23:19:00Z", "2026-09-21T23:19:02Z", 2).open()
	opsNot(t, c, "secret-absent", "volume-mount")
	// A key that is not in it.
	c = opsFrom(t, opsPXCFix).down("k3d-00-pxc-1").refused("k3d-00-pxc-1", `couldn't find key operator in Secret default/internal-k3d-00`).open()
	opsMustHave(t, "title", opsWant(t, c, "secret-key").Title, "Secret internal-k3d-00 has no key operator")
	// A ConfigMap.
	c = opsFrom(t, opsPXCFix).down("k3d-00-pxc-1").refused("k3d-00-pxc-1", `configmap "tuning" not found`).open()
	opsWant(t, c, "configmap-absent")
}

func TestOpsProblemImage(t *testing.T) {
	c := opsFixture(t, "cluster-dump.tar.gz")
	p := opsWant(t, c, "image-pull")
	opsMustHave(t, "title", p.Title, "puller", "registry.invalid.example/does-not-exist:latest")
	if p.Stake != opsStakeHygiene {
		t.Errorf("a pod outside the cluster ranks as %s", p.Stake)
	}
	// Two members with one image are one problem, and the third says which image worked.
	wait := map[string]any{"waiting": map[string]any{"reason": "ImagePullBackOff", "message": `Back-off pulling image "percona/percona-xtradb-cluster:9.9.9": ErrImagePull: not found`}}
	e := opsFrom(t, opsPXCFix).down("k3d-00-pxc-1", "k3d-00-pxc-2").set(opsCRs, opsEdPXC, "spec.pxc.image", "percona/percona-xtradb-cluster:9.9.9")
	for _, n := range []string{"k3d-00-pxc-1", "k3d-00-pxc-2"} {
		e.set(opsPods, n, "spec.containers[name=pxc].image", "percona/percona-xtradb-cluster:9.9.9", "status.containerStatuses[name=pxc].state", wait, "status.phase", "Pending")
	}
	p = opsWant(t, e.open(), "image-pull")
	opsMustHave(t, "clause", p.Clause, "k3d-00-pxc-1 and k3d-00-pxc-2 cannot start")
	opsMustHave(t, "next", opsNextText(p), `'{"spec":{"pxc":{"image":"percona/percona-xtradb-cluster:8.4.8-8.1"}}}'`)
	opsMustHave(t, "rank", p.Rank, "one of 3 members")
	// A pull that still runs.
	c = opsFrom(t, opsPXCFix).down("k3d-00-pxc-1").set(opsPods, "k3d-00-pxc-1", "status.phase", "Pending", "status.containerStatuses[name=pxc].state", map[string]any{"waiting": map[string]any{"reason": "ContainerCreating"}},
		"status.conditions[type=PodScheduled].lastTransitionTime", "2026-09-21T23:39:00Z").open()
	opsNot(t, c, "image-pull", "slow-start")
	opsWant(t, c, "starting")
}

// ---------------------------------------------------------------- claims and nodes

const opsClaims = "default/persistentvolumeclaims.yaml"

func (e *opsCapEdit) unplaced(pod, msg string) *opsCapEdit {
	return e.set(opsPods, pod, "spec.nodeName", nil, "status", map[string]any{"phase": "Pending", "conditions": []any{
		map[string]any{"type": "PodScheduled", "status": "False", "reason": "Unschedulable", "message": msg, "lastTransitionTime": "2026-09-21T23:31:00Z"}}})
}

func TestOpsProblemClaim(t *testing.T) {
	pend := func(class, reason, msg string) *opsCase {
		return opsFrom(t, opsPXCFix).down("k3d-00-pxc-2").unplaced("k3d-00-pxc-2", "0/1 nodes are available: pod has unbound immediate PersistentVolumeClaims.").
			set(opsClaims, "datadir-k3d-00-pxc-2", "status", map[string]any{"phase": "Pending"}, "spec.storageClassName", class, "spec.volumeName", nil).
			event("PersistentVolumeClaim", "datadir-k3d-00-pxc-2", reason, msg, "2026-09-21T23:31:00Z", "2026-09-21T23:39:00Z", 30).open()
	}
	c := pend("fast", "ProvisioningFailed", `storageclass.storage.k8s.io "fast" not found`)
	p := opsWant(t, c, "storage-class-absent")
	opsMustHave(t, "steps", opsStepTitles(p), "Storage class fast does not exist", "datadir-k3d-00-pxc-2 stays Pending", "k3d-00-pxc-2 waits for it", "StatefulSet k3d-00-pxc has 2 of 3", "PerconaXtraDBCluster k3d-00 is initializing")
	if len(c.Problems()) != 1 {
		t.Error(opsRuleNames(c))
	}
	opsWant(t, pend("local-path", "ProvisioningFailed", "failed to provision volume: not enough free capacity"), "claim-pending")
	// The class waits for the pod: the pod's reason is the reason.
	c = opsFrom(t, opsPXCFix).down("k3d-00-pxc-2").unplaced("k3d-00-pxc-2", "0/1 nodes are available: 1 Insufficient memory.").
		set(opsPods, "k3d-00-pxc-2", "spec.containers[name=pxc].resources", map[string]any{"requests": map[string]any{"memory": "900Gi"}}).
		set(opsClaims, "datadir-k3d-00-pxc-2", "status", map[string]any{"phase": "Pending"}, "spec.volumeName", nil).
		event("PersistentVolumeClaim", "datadir-k3d-00-pxc-2", "WaitForFirstConsumer", "waiting for first consumer to be created before binding", "2026-09-21T23:31:00Z", "2026-09-21T23:39:00Z", 30).open()
	opsNot(t, c, "claim-pending", "storage-class-absent")
	p = opsWant(t, c, "unschedulable")
	opsMustHave(t, "title", p.Title, "asks for 900 GiB of memory", "no node is that large")
	for _, f := range c.Findings() {
		if f.Group == "storage" && !slices.Contains(p.Explains, f.ID) {
			t.Errorf("the claim waits for the pod: %s", f.ID)
		}
	}
}

func TestOpsProblemUnschedulable(t *testing.T) {
	c := opsFixture(t, "cluster-dump.tar.gz")
	p := opsWant(t, c, "unschedulable")
	opsMustHave(t, "clause", p.Clause, "cluster1-pxc-2 has no node, because it asks for 200 GiB of memory")
	opsMustHave(t, "steps", opsStepTitles(p), "consequence/inferred: 0 of 1 node can take it")
	if strings.Contains(opsNextText(p), `"memory":"200Gi"`) {
		t.Error("the advice is what failed")
	}
	// A cordoned node, and the way out.
	node := opsFixture(t, opsPXCFix).Kind("Node")[0].Metadata.Name
	c = opsFrom(t, opsPXCFix).down("k3d-00-pxc-2").unplaced("k3d-00-pxc-2", "0/1 nodes are available: 1 node(s) were unschedulable.").set("nodes.yaml", node, "spec.unschedulable", true).open()
	opsMustHave(t, "next", opsNextText(opsWant(t, c, "unschedulable")), "kubectl uncordon "+node)
	opsNot(t, c, "node-lost", "node-pressure")
	// Members that must not share a node.
	c = opsFrom(t, opsPXCFix).down("k3d-00-pxc-2").unplaced("k3d-00-pxc-2", "0/1 nodes are available: 1 node(s) didn't match pod anti-affinity rules.").
		set(opsCRs, opsEdPXC, "spec.pxc.affinity.antiAffinityTopologyKey", "kubernetes.io/hostname").open()
	opsMustHave(t, "next", opsNextText(opsWant(t, c, "unschedulable")), "Add a node", `"antiAffinityTopologyKey":"none"`)
}

func TestOpsProblemNode(t *testing.T) {
	node := opsFixture(t, opsPXCFix).Kind("Node")[0].Metadata.Name
	c := opsFrom(t, opsPXCFix).down("k3d-00-pxc-0", "k3d-00-pxc-1", "k3d-00-pxc-2").set("nodes.yaml", node, "status.conditions[type=Ready].status", "Unknown", "status.conditions[type=Ready].reason", "NodeStatusUnknown",
		"status.conditions[type=Ready].message", "Kubelet stopped posting node status.", "status.conditions[type=Ready].lastTransitionTime", "2026-09-21T23:29:00Z").open()
	p := opsWant(t, c, "node-lost")
	if p.Stake != opsStakeDown || p.Since != opsMS("2026-09-21T23:29:00Z") || len(c.Problems()) != 1 {
		t.Errorf("%s since %d %v", p.Stake, p.Since, opsRuleNames(c))
	}
	opsMustHave(t, "sig", p.Sig, "node-lost:Node/node")
	opsNot(t, opsFrom(t, opsPXCFix).set("nodes.yaml", node, "spec.unschedulable", true).open(), "node-lost", "node-pressure")
	c = opsFrom(t, opsPXCFix).set("nodes.yaml", node, "status.conditions[type=DiskPressure].status", "True").
		add(opsPods, "apiVersion: v1\nkind: Pod\nmetadata: {name: report-1, namespace: default}\nspec: {nodeName: "+node+", containers: [{name: a, image: b}]}\nstatus: {phase: Failed, reason: Evicted, message: 'The node was low on resource: ephemeral-storage. Threshold quantity: 1Gi'}\n").open()
	p = opsWant(t, c, "node-pressure")
	opsMustHave(t, "steps", opsStepTitles(p), "It evicted 1 pod: report-1")
	opsNot(t, opsFixture(t, opsPXCFix), "node-pressure")
}

func TestOpsProblemMountAndQuota(t *testing.T) {
	start := map[string]any{"waiting": map[string]any{"reason": "ContainerCreating"}}
	e := func(first, last string) *opsCase {
		x := opsFrom(t, opsPXCFix).down("k3d-00-pxc-1").set(opsPods, "k3d-00-pxc-1", "status.phase", "Pending", "status.initContainerStatuses", nil)
		x.list(opsPods, func(items []any) []any {
			for _, it := range items {
				if opsAt(it, "metadata.name") == "k3d-00-pxc-1" {
					for _, s := range opsAt(it, "status.containerStatuses").([]any) {
						s.(map[string]any)["state"], s.(map[string]any)["ready"] = start, false
					}
				}
			}
			return items
		})
		return x.event("Pod", "k3d-00-pxc-1", "FailedAttachVolume", `Multi-Attach error for volume "pvc-1" Volume is already exclusively attached to one node and can't be attached to another`, first, last, 9).open()
	}
	opsWant(t, e("2026-09-21T23:25:00Z", "2026-09-21T23:39:00Z"), "volume-mount")
	opsNot(t, e("2026-09-21T23:39:20Z", "2026-09-21T23:39:40Z"), "volume-mount")
	quota := `create Pod k3d-00-pxc-2 in StatefulSet k3d-00-pxc failed error: pods "k3d-00-pxc-2" is forbidden: exceeded quota: small, requested: limits.memory=2Gi`
	c := opsFrom(t, opsPXCFix).down("k3d-00-pxc-2").drop(opsPods, "k3d-00-pxc-2").set(opsSets, "k3d-00-pxc", "status.replicas", 2).event("StatefulSet", "k3d-00-pxc", "FailedCreate", quota, "2026-09-21T23:30:00Z", "2026-09-21T23:39:00Z", 15).open()
	p := opsWant(t, c, "pod-refused")
	opsMustHave(t, "clause", p.Clause, "the namespace's quota is used up")
	c = opsFrom(t, opsPXCFix).event("StatefulSet", "k3d-00-pxc", "FailedCreate", quota, "2026-09-21T23:30:00Z", "2026-09-21T23:31:00Z", 2).open()
	opsNot(t, c, "pod-refused")
}

// ---------------------------------------------------------------- crashes, disks, probes

func TestOpsProblemCrash(t *testing.T) {
	log := "default/k3d-00-pxc-1/pxc.log"
	e := func(text string) *opsCapEdit {
		return opsFrom(t, opsPXCFix).down("k3d-00-pxc-1").crash("k3d-00-pxc-1", "Error", 1, 6).log(log, text)
	}
	c := e("2026-09-21T23:39:00.1Z 0 [System] [MY-010116] [Server] mysqld starting\n2026-09-21T23:39:00.2Z 0 [ERROR] [MY-000067] [Server] unknown variable 'inodb_flush_method=O_DIRECT'.\n2026-09-21T23:39:00.3Z 0 [ERROR] [MY-010119] [Server] Aborting\n").
		add("default/configmaps.yaml", strings.Replace(opsPool("1G"), "innodb_buffer_pool_size=1G", "inodb_flush_method=O_DIRECT", 1)).open()
	p := opsWant(t, c, "crash-config")
	opsMustHave(t, "title", p.Title, "does not know the setting inodb_flush_method")
	if n := len(p.Steps[0].Evidence); n != 2 {
		t.Errorf("the log and the ConfigMap: %d cites", n)
	}
	p = opsWant(t, e("starting\nit went wrong somewhere\n").open(), "crash-loop")
	opsMustHave(t, "steps", opsStepTitles(p), "ends with exit code 1", "The end of its log")
	p = opsWant(t, e("[ERROR] [MY-012153] [InnoDB] Database page corruption on disk or a failed file read of page 3\n").open(), "crash-corrupt")
	if p.Stake != opsStakeData {
		t.Error(p.Stake)
	}
	// The disk.
	c = e("[ERROR] [MY-012144] [InnoDB] posix_fallocate(): Failed to preallocate data for file ./ibdata1, desired size 65536 bytes. Operating system error number 28. No space left on device\n").open()
	p = opsWant(t, c, "disk-full")
	opsMustHave(t, "steps", opsStepTitles(p), "The disk of k3d-00-pxc-1 is full", "consequence/inferred: k3d-00-pxc-1 does not run")
	if len(c.Problems()) != 1 {
		t.Error(opsRuleNames(c))
	}
	opsNot(t, opsFrom(t, opsPXCFix).log(log, "No space left on device\n").open(), "disk-full") // it is well
	// Restarted by its liveness probe.
	c = e("still recovering\n").event("Pod", "k3d-00-pxc-1", "Unhealthy", "Liveness probe failed: command timed out", "2026-09-21T23:30:00Z", "2026-09-21T23:38:00Z", 9).
		event("Pod", "k3d-00-pxc-1", "Killing", "Container pxc failed liveness probe, will be restarted", "2026-09-21T23:30:00Z", "2026-09-21T23:38:10Z", 3).open()
	opsMustHave(t, "clause", opsWant(t, c, "liveness-kill").Clause, "because the liveness probe fails")
	// One restart, hours ago, and well since: a note among the findings.
	c = opsFixture(t, opsPXCFix)
	opsNot(t, c, "crash-loop", "liveness-kill")
	if !slices.ContainsFunc(c.Findings(), func(f *opsFinding) bool { return f.key == "Restarting" && strings.Contains(f.Title, "operator") }) {
		t.Error("the operator's restart is not said")
	}
	// Pods with generated names have one signature.
	p = opsWant(t, opsFixture(t, "cluster-dump.tar.gz"), "crash-unreachable")
	opsMustHave(t, "sig", p.Sig, "crash-unreachable:Pod/crasher")
	opsMustHave(t, "title", p.Title, "they cannot reach cluster1-pxc")
}

func TestOpsProblemProbe(t *testing.T) {
	log := "default/k3d-00-pxc-1/pxc.log"
	up := "2026-09-21T23:21:00Z 2 [Note] [MY-000000] [WSREP] Synchronized with group, ready for connections\n"
	e := func(text string) *opsCase {
		return opsFrom(t, opsPXCFix).down("k3d-00-pxc-1").log(log, text).event("Pod", "k3d-00-pxc-1", "Unhealthy", "Readiness probe failed: ERROR 1045 (28000): Access denied for user 'monitor'", "2026-09-21T23:30:00Z", "2026-09-21T23:39:30Z", 60).open()
	}
	p := opsWant(t, e(up), "probe-not-database")
	opsMustHave(t, "clause", p.Clause, "answers, but Kubernetes sends no client to it")
	c := e(up + "2026-09-21T23:31:00Z 0 [Note] [WSREP] Received SHUTDOWN: view non-Primary\n")
	opsNot(t, c, "probe-not-database")
	opsWant(t, c, "not-ready")
	// Within the time its own probe allows for a start.
	c = opsFrom(t, opsPXCFix).down("k3d-00-pxc-1").set(opsPods, "k3d-00-pxc-1", "status.containerStatuses[name=pxc].state", map[string]any{"running": map[string]any{"startedAt": "2026-09-21T23:39:30Z"}},
		"status.conditions[type=PodScheduled].lastTransitionTime", "2026-09-21T23:39:00Z").open()
	opsNot(t, c, "not-ready", "probe-not-database")
	opsWant(t, c, "starting")
}

func TestOpsProblemStarting(t *testing.T) {
	c := opsFixture(t, "cluster-dump-partial.tar.gz")
	p := opsWant(t, c, "starting")
	if p.Severity == "critical" || !p.Now {
		t.Errorf("a cluster that comes up is %s", p.Severity)
	}
	opsNot(t, c, "galera-down", "oom-setting", "crash-loop", "secret-absent", "slow-start")
	if q := opsWant(t, c, "oom"); q.Now || q.Severity != "note" { // an init container that finished on its second try
		t.Errorf("%+v", q)
	}
	p = opsWant(t, opsFixture(t, "cluster-dump-psmdb.tar.gz"), "starting")
	opsMustHave(t, "detail", p.Detail, "a restart one by one")
}

func TestOpsProblemDeleting(t *testing.T) {
	e := func(at string) *opsCase {
		return opsFrom(t, opsPXCFix).down("k3d-00-pxc-1").set(opsPods, "k3d-00-pxc-1", "metadata.deletionTimestamp", at, "metadata.finalizers", []any{"example.com/hold"}).open()
	}
	opsWant(t, e("2026-09-21T23:10:00Z"), "stuck-deleting")
	opsNot(t, e("2026-09-21T23:39:00Z"), "stuck-deleting")
}

// ---------------------------------------------------------------- the cluster

func TestOpsProblemGalera(t *testing.T) {
	all := []string{"k3d-00-pxc-0", "k3d-00-pxc-1", "k3d-00-pxc-2"}
	crash := "#####################################################FULL_PXC_CLUSTER_CRASH:%s.k3d-00-pxc.default.svc.cluster.local#####################################################\nYou have the situation of a full PXC cluster crash. In order to restore your PXC cluster, please check the log\nIt is %s node with sequence number (seqno): %d\n"
	e := opsFrom(t, opsPXCFix).down(all...)
	for i, n := range all {
		e.log("default/"+n+"/pxc.log", fmt.Sprintf(crash, n, n, 40+i))
	}
	c := e.open()
	p := opsWant(t, c, "galera-down")
	if p.Stake != opsStakeDown || p.Severity != "critical" || len(c.Problems()) != 1 {
		t.Errorf("%s %v", p.Stake, opsRuleNames(c))
	}
	opsMustHave(t, "next", opsNextText(p), "kill -s USR1 1", "cat /var/lib/mysql/grastate.dat")
	// Two of three down, one serving.
	e = opsFrom(t, opsPXCFix).down(all[1:]...)
	for _, n := range all[1:] {
		e.log("default/"+n+"/pxc.log", "[Note] [Galera] view(view_id(NON_PRIM) non-Primary\n")
	}
	opsNot(t, e.open(), "galera-down")
	// Ready to Kubernetes, and every member waits after a full crash.
	e = opsFrom(t, opsPXCFix).set(opsCRs, opsEdPXC, "spec.pxc.autoRecovery", false, "status.state", "initializing")
	for _, n := range all {
		e.log("default/"+n+"/pxc.log", fmt.Sprintf(crash, n, n, 60))
	}
	p = opsWant(t, e.open(), "galera-down")
	opsMustHave(t, "rank", p.Rank, "no member of k3d-00 serves, although its pods are ready")
	opsMustHave(t, "steps", opsStepTitles(p), "The operator is told not to start it by itself", "Kubernetes calls the pods ready all the same")
	opsMustHave(t, "next", opsNextText(p), "all of them stand at seqno 60, so any will do")
	// The same message, and a start after it: they serve again.
	for _, n := range all {
		e.log("default/"+n+"/pxc.log", fmt.Sprintf(crash, n, n, 60)+"2026-09-21T23:20:00Z 0 [Note] [WSREP] Synchronized with group, ready for connections\n")
	}
	opsNot(t, e.open(), "galera-down")
	// All down, and no word about Galera: nothing is claimed.
	opsNot(t, opsFrom(t, opsPXCFix).down(all...).open(), "galera-down")
	// The saved states: none is safe.
	e = opsFrom(t, opsPXCFix).down(all...)
	for i, n := range all {
		e.log("default/"+n+"/var/lib/mysql/grastate.dat", fmt.Sprintf("# GALERA saved state\nversion: 2.1\nuuid:    b74dedfb-b612-11f1-a114-de62378b55ce\nseqno:   %d\nsafe_to_bootstrap: 0\n", 40+i))
	}
	p = opsWant(t, e.open(), "galera-down")
	opsMustHave(t, "next", opsNextText(p), "Start from k3d-00-pxc-2", "42")
	e.log("default/k3d-00-pxc-2/var/lib/mysql/grastate.dat", "seqno: 42\nsafe_to_bootstrap: 1\n")
	opsNot(t, e.open(), "galera-down")
}

func TestOpsProblemPrimary(t *testing.T) {
	const mongo = "default/perconaservermongodbs.psmdb.percona.com.yaml"
	at := func(n string) string { return "status.replsets.rs0.members.my-cluster-name-rs0-" + n + ".stateStr" }
	e := opsFrom(t, "cluster-dump-psmdb.tar.gz")
	e.when = "2026-09-21T23:54:00Z"
	opsNot(t, e.open(), "no-primary")
	e.set(mongo, "my-cluster-name", at("2"), "SECONDARY")
	p := opsWant(t, e.open(), "no-primary")
	if p.Stake != opsStakeDown {
		t.Error(p.Stake)
	}
}

func TestOpsProblemCerts(t *testing.T) {
	cert := func(end string) string {
		return "ca.crt\nCertificate:\n    Data:\n        Issuer: O=Root CA\n        Validity\n            Not Before: Sep 21 23:16:57 2026 GMT\n            Not After : Sep 20 23:16:57 2029 GMT\n        Subject: O=Root CA\ntls.crt\nCertificate:\n    Data:\n        Issuer: O=Root CA\n        Validity\n            Not After : " + end + "\n        Subject: O=PXC\n"
	}
	e := func(end string) *opsCapEdit { return opsFrom(t, opsPXCFix).log("default/k3d-00-ssl", cert(end)) }
	p := opsWant(t, e("Oct  3 23:16:57 2026 GMT").open(), "cert-ending")
	opsMustHave(t, "clause", p.Clause, "TLS expires in 11 days")
	if p.Stake != opsStakeDeadline || p.Severity != "warning" || p.Cluster == "" {
		t.Errorf("%+v", p)
	}
	opsNot(t, e("Dec 20 23:16:57 2026 GMT").open(), "cert-ending", "cert-expired")
	c := e("Sep 20 23:16:57 2026 GMT").down("k3d-00-pxc-1").crash("k3d-00-pxc-1", "Error", 1, 6).log("default/k3d-00-pxc-1/pxc.log", "[Galera] Failed to establish connection: certificate has expired\n").open()
	p = opsWant(t, c, "cert-expired")
	opsMustHave(t, "steps", opsStepTitles(p), "k3d-00-pxc-1 cannot start or join the others")
	if len(c.Problems()) != 1 {
		t.Error(opsRuleNames(c))
	}
	// Expired, and a pod that is down for another reason: two problems.
	c = e("Sep 20 23:16:57 2026 GMT").down("k3d-00-pxc-1").crash("k3d-00-pxc-1", "OOMKilled", 137, 6).open()
	if p = opsWant(t, c, "cert-expired"); strings.Contains(opsStepTitles(p), "k3d-00-pxc-1") {
		t.Error("the certificate is blamed for a pod that was killed for memory")
	}
	opsWant(t, c, "oom")
}

func TestOpsProblemPausedAndOperator(t *testing.T) {
	c := opsFrom(t, opsPXCFix).set(opsCRs, opsEdPXC, "spec.pause", true, "status.state", "paused").set(opsSets, "k3d-00-pxc", "spec.replicas", 0, "status.readyReplicas", nil).
		drop(opsPods, "k3d-00-pxc-0").drop(opsPods, "k3d-00-pxc-1").drop(opsPods, "k3d-00-pxc-2").open()
	p := opsWant(t, c, "paused")
	opsMustHave(t, "next", opsNextText(p), `'{"spec":{"pause":false}}'`)
	opsNot(t, c, "resource-not-ready", "galera-down")
	opsNot(t, opsFrom(t, opsPXCFix).set(opsCRs, opsEdPXC, "spec.pause", false).open(), "paused")
	c = opsFrom(t, opsPXCFix).set("default/deployments.yaml", "percona-xtradb-cluster-operator", "spec.replicas", 0, "status.readyReplicas", nil).open()
	opsMustHave(t, "clause", opsWant(t, c, "operator-off").Clause, "nobody looks after k3d-00")
	opsNot(t, opsFrom(t, opsPXCFix).open(), "operator-off")
}

func TestOpsProblemOperatorErrors(t *testing.T) {
	pod := opsFixture(t, opsPXCFix).M.Operators[0].Pod
	line := func(at, err string) string {
		return at + "\tERROR\tReconciler error\t{\"controller\": \"pxc-controller\", \"controllerKind\": \"PerconaXtraDBCluster\", \"PerconaXtraDBCluster\": {\"name\":\"k3d-00\",\"namespace\":\"default\"}, \"namespace\": \"default\", \"name\": \"k3d-00\", \"reconcileID\": \"5207a488-bd8d-4723-9111-59777ea1d726\", \"error\": \"" + err + "\"}\n"
	}
	many := func(err string, min int) *opsCase {
		s := ""
		for i := range 12 {
			s += line(fmt.Sprintf("2026-09-21T23:%02d:00.000Z", min+i), err)
		}
		return opsFrom(t, opsPXCFix).set(opsCRs, opsEdPXC, "status.conditions", nil).log("default/"+pod+"/logs.txt", s).open()
	}
	forbidden := `services is forbidden: User \"system:serviceaccount:default:op\" cannot create resource \"services\" in API group \"\"`
	c := many(forbidden, 28)
	p := opsWant(t, c, "operator-error")
	opsMustHave(t, "title", p.Title, "The operator lacks a permission")
	opsMustHave(t, "detail", p.Detail, "12 times since 23:28 UTC")
	if p.Test.Args["name"] != "percona-xtradb-cluster-operator" || p.Test.Args["text"] == "" {
		t.Errorf("%+v", p.Test)
	}
	opsNot(t, many(`Operation cannot be fulfilled on x: the object has been modified; please apply your changes to the latest version`, 28), "operator-error")
	opsNot(t, many(forbidden, 1), "operator-error") // it ended half an hour before the capture
	// A line that says it waits for a pod is part of the pod's problem.
	s := ""
	for i := range 12 {
		s += line(fmt.Sprintf("2026-09-21T23:%02d:00.000Z", 28+i), "smart update: failed to wait pod: pod k3d-00-pxc-1 is in CrashLoopBackOff state")
	}
	c = opsFrom(t, opsPXCFix).down("k3d-00-pxc-1").crash("k3d-00-pxc-1", "Error", 1, 9).log("default/"+pod+"/logs.txt", s).open()
	opsNot(t, c, "operator-error")
	opsMustHave(t, "steps", opsStepTitles(opsWant(t, c, "crash-loop")), "The operator waits for it")
}

func TestOpsProblemNotReady(t *testing.T) {
	c := opsFrom(t, opsPXCFix).set(opsCRs, opsEdPXC, "status.state", "error", "status.message", []any{"something of its own"}).open()
	p := opsWant(t, c, "resource-not-ready")
	if !strings.Contains(opsStepTitles(p), opsMissing) || len(p.Ask) == 0 {
		t.Error("it must say that the cause is not in the capture")
	}
	opsNot(t, opsFrom(t, opsPXCFix).open(), "resource-not-ready")
}

func TestOpsProblemRolloutAndBudget(t *testing.T) {
	half := func(e *opsCapEdit) *opsCapEdit {
		return e.set(opsSets, "k3d-00-pxc", "status.updatedReplicas", 1, "status.updateRevision", "k3d-00-pxc-new")
	}
	c := half(opsFrom(t, opsPXCFix)).set(opsCRs, opsEdPXC, "spec.updateStrategy", "OnDelete").open()
	p := opsWant(t, c, "rollout-half")
	opsMustHave(t, "steps", opsStepTitles(p), "leaves the restart to a person", "still run what was there before")
	c = half(opsFrom(t, opsPXCFix).down("k3d-00-pxc-1").crash("k3d-00-pxc-1", "Error", 1, 9)).open()
	opsNot(t, c, "rollout-half")
	opsMustHave(t, "steps", opsStepTitles(opsWant(t, c, "crash-loop")), "Its rollout stopped at 1 of 3 pods")
	opsNot(t, opsFixture(t, "cluster-dump-psmdb.tar.gz"), "rollout-half") // updated everywhere, and the old revision's name stays
	c = opsFrom(t, opsPXCFix).set(opsPods, "k3d-00-pxc-1", "spec.containers[name=pxc].image", "percona/percona-xtradb-cluster:8.4.7-7.1").open()
	opsWant(t, c, "mixed-images")
	node := c.Kind("Node")[0].Metadata.Name
	const pdb = "default/poddisruptionbudgets.yaml"
	c = opsFrom(t, opsPXCFix).set(pdb, "k3d-00-pxc", "status.disruptionsAllowed", 0, "status.desiredHealthy", 3).open()
	opsWant(t, c, "budget-never")
	c = opsFrom(t, opsPXCFix).set(pdb, "k3d-00-pxc", "status.disruptionsAllowed", 0, "status.desiredHealthy", 3).set("nodes.yaml", node, "spec.unschedulable", true).open()
	opsWant(t, c, "drain-blocked")
	opsNot(t, opsFrom(t, opsPXCFix).open(), "budget-never", "drain-blocked", "mixed-images", "rollout-half")
}

func TestOpsProblemDatabaseSays(t *testing.T) {
	with := func(j opsJoin, e *opsCapEdit) *opsCase {
		c := e.open()
		o := c.Obj("Pod", "default", "k3d-00-pxc-1")
		j.Obj, j.Cites = o.Ref(), []opsCite{c.Cite(o, "metadata.name", "x")}
		opsMemo(c, "db", func() []*opsDBView { return []*opsDBView{{Cluster: c.Clusters()[0].ID, Joins: []opsJoin{j}}} })
		return c
	}
	j := opsJoin{Rule: "ready-not-synced", K8s: "k3d-00-pxc-1 is ready", DB: "Donor/Desynced", Reading: "k3d-00-pxc-1 is ready to Kubernetes and not synced", Tone: "bad"}
	p := opsWant(t, with(j, opsFrom(t, opsPXCFix)), "db-ready-not-synced")
	if len(p.Explains) != 1 {
		t.Error(p.Explains)
	}
	// The pod has a cause of its own: the row is part of that.
	c := with(j, opsFrom(t, opsPXCFix).down("k3d-00-pxc-1").crash("k3d-00-pxc-1", "Error", 1, 9))
	opsNot(t, c, "db-ready-not-synced")
	j.Tone = "good"
	opsNot(t, with(j, opsFrom(t, opsPXCFix)), "db-ready-not-synced")
	j = opsJoin{Rule: "claim-size", K8s: "the claim is 6G", DB: "the data directory is 5.7G", Reading: "k3d-00-pxc-1's disk is about to be full", Tone: "warn"}
	p = opsWant(t, with(j, opsFrom(t, opsPXCFix)), "disk-filling")
	if p.Stake != opsStakeDeadline || p.Test.Kind != "disk-use" {
		t.Errorf("%s %+v", p.Stake, p.Test)
	}
}

// ---------------------------------------------------------------- backups

const opsBaks = "default/perconaxtradbclusterbackups.pxc.percona.com.yaml"

func opsBakYAML(name, state, at, more string) string {
	return "apiVersion: pxc.percona.com/v1\nkind: PerconaXtraDBClusterBackup\nmetadata: {name: " + name + ", namespace: default, creationTimestamp: '" + at + "'}\nspec: {pxcCluster: k3d-00, storageName: seaweedfs}\nstatus: {state: " + state + ", completed: '" + at + "', storageName: seaweedfs" + more + "}\n"
}

func TestOpsProblemBackups(t *testing.T) {
	e := func() *opsCapEdit { return opsFrom(t, opsPXCFix).drop(opsBaks, "backup-diag-1") }
	denied := `, error: "xbcloud: S3 error AccessDenied, StatusCode: 403"`
	c := e().add(opsBaks, opsBakYAML("b1", "Succeeded", "2026-09-18T00:00:00Z", "")).add(opsBaks, opsBakYAML("b2", "Failed", "2026-09-19T00:00:00Z", denied)).add(opsBaks, opsBakYAML("b3", "Failed", "2026-09-20T00:00:00Z", denied)).open()
	p := opsWant(t, c, "backup-failing")
	opsMustHave(t, "clause", p.Clause, "no backup of k3d-00 has succeeded since 18 Sep 00:00 UTC, because the storage refuses the credentials")
	if p.Stake != opsStakeData || p.Severity != "critical" || p.Since != opsMS("2026-09-19T00:00:00Z") || len(p.Explains) != 2 {
		t.Errorf("%s %s %d %v", p.Stake, p.Severity, p.Since, p.Explains)
	}
	opsMustHave(t, "sig", p.Sig, "backup-failing:PerconaXtraDBClusterBackup/backup")
	// It worked later.
	c = e().add(opsBaks, opsBakYAML("b1", "Failed", "2026-09-18T00:00:00Z", denied)).add(opsBaks, opsBakYAML("b2", "Succeeded", "2026-09-19T00:00:00Z", "")).open()
	opsNot(t, c, "backup-failing")
	if p = opsWant(t, c, "backup-once"); p.Now || p.Severity != "note" {
		t.Errorf("%+v", p)
	}
	opsMustHave(t, "title", opsWant(t, e().add(opsBaks, opsBakYAML("b1", "Failed", "2026-09-20T00:00:00Z", "")).open(), "backup-failing").Title, "No backup of k3d-00 has succeeded")
	// Running, as the fixture's is: nothing is wrong.
	opsNot(t, opsFixture(t, opsPXCFix), "backup-failing", "backup-once", "backup-none")
	// Running, and its pod has failed.
	pod := "xb-backup-diag-1-7js4w"
	x := opsFrom(t, opsPXCFix).set(opsPods, pod, "status.phase", "Failed", "status.containerStatuses[name=xtrabackup].state", map[string]any{"terminated": map[string]any{"exitCode": 1, "reason": "Error", "finishedAt": "2026-09-21T23:39:50Z"}}).
		log("default/"+pod+"/xtrabackup.log", "xbcloud: Probe failed. Please check your credentials and endpoint settings.\n")
	p = opsWant(t, x.open(), "backup-failing")
	opsMustHave(t, "steps", opsStepTitles(p), "Backup backup-diag-1 says Running, but 1 of its 1 pod has failed")
	// A restore.
	const res = "default/perconaxtradbclusterrestores.pxc.percona.com.yaml"
	r := "apiVersion: pxc.percona.com/v1\nkind: PerconaXtraDBClusterRestore\nmetadata: {name: r1, namespace: default, creationTimestamp: '2026-09-21T20:00:00Z'}\nspec: {pxcCluster: k3d-00, backupName: b1}\nstatus: {state: Failed}\n"
	opsWant(t, opsFrom(t, opsPXCFix).add(res, r).open(), "restore-failed")
	opsNot(t, opsFrom(t, opsPXCFix).add(res, strings.Replace(r, "Failed", "Succeeded", 1)).open(), "restore-failed")
}

func TestOpsProblemBackupNone(t *testing.T) {
	with := func(tone, state string) *opsCase {
		c := opsFrom(t, opsPXCFix).drop(opsBaks, "backup-diag-1").open()
		id := c.Clusters()[0].ID
		run := opsBackupRun{Cluster: id, State: state}
		opsMemo(c, "backups", func() *opsBackupView {
			return &opsBackupView{Newest: []opsRestorePoint{{Cluster: id, Tone: tone, Text: "No run of the last three days left a backup."}}, Runs: []opsBackupRun{run, run, run}}
		})
		return c
	}
	opsWant(t, with("bad", "missed"), "backup-none")
	opsNot(t, with("good", "missed"), "backup-none")
	opsNot(t, with("bad", "succeeded"), "backup-none")
}

func TestOpsProblemSchedule(t *testing.T) {
	cron := func(off string) string {
		return "apiVersion: batch/v1\nkind: CronJob\nmetadata: {name: k3d-00-repo1-full, namespace: default}\nspec: {schedule: '0 0 * * *', suspend: " + off + "}\nstatus: {lastScheduleTime: '2026-09-15T00:00:00Z'}\n"
	}
	p := opsWant(t, opsFrom(t, opsPXCFix).add("default/cronjobs.yaml", cron("true")).open(), "schedule-suspended")
	if p.Stake != opsStakeData {
		t.Error(p.Stake)
	}
	opsNot(t, opsFrom(t, opsPXCFix).add("default/cronjobs.yaml", cron("false")).open(), "schedule-suspended")
}

// ---------------------------------------------------------------- the lab

func TestOpsProblemLab(t *testing.T) {
	for _, x := range []struct {
		name, when string
		rules      []string
	}{
		{"ospxc-healthy", "2026-12-23T14:39:05Z", nil}, {"osps-healthy", "2026-12-23T14:39:05Z", nil}, {"ospsmdb-healthy", "2026-12-23T14:39:05Z", nil}, {"ospg-healthy", "2026-12-23T14:39:05Z", nil},
		{"ospxc-broken1", "2026-12-23T14:43:45Z", []string{"oom-setting", "secret-absent"}}, {"ospxc-broken2", "2026-12-23T14:54:00Z", []string{"oom-setting", "secret-absent"}},
		{"ospsmdb-broken1", "2026-12-23T14:43:45Z", []string{"image-pull"}}, {"ospsmdb-broken2", "2026-12-23T14:54:00Z", []string{"image-pull"}}, {"ospsmdb-fixed", "2026-12-23T15:01:00Z", nil},
		{"osps-broken1", "2026-12-23T14:43:45Z", []string{"unschedulable"}}, {"osps-broken2", "2026-12-23T14:54:00Z", []string{"unschedulable"}}, {"osps-fixed", "2026-12-23T15:01:00Z", nil},
		{"ospg-broken1", "2026-12-23T14:43:45Z", []string{"storage-class-absent"}}, {"ospg-broken2", "2026-12-23T14:54:00Z", []string{"storage-class-absent"}}, {"ospg-fixed", "2026-12-23T15:01:00Z", []string{"storage-class-absent"}},
		{"ospxc-fixed", "2026-12-23T15:01:00Z", []string{"image-pull"}}, {"ospxc-state4", "2026-12-23T15:08:30Z", []string{"backup-once"}}, {"ospxc-crash", "2026-12-23T15:14:30Z", []string{"galera-down"}},
		{"osps-state4", "2026-12-23T15:08:30Z", []string{"operator-off"}}, {"ospsmdb-state4", "2026-12-23T15:08:30Z", []string{"unschedulable"}}, {"ospg-state4", "2026-12-23T15:08:30Z", []string{"storage-class-absent"}},
		{"oscnpg-healthy", "2026-12-23T15:23:00Z", nil}, {"oscnpg-broken1", "2026-12-23T15:25:30Z", []string{"secret-absent", "storage-class-absent"}},
		{"ospgo-healthy", "2026-12-23T15:32:00Z", nil}, {"ospgo-broken1", "2026-12-23T15:34:30Z", []string{"unschedulable", "image-pull"}},
		{"osshard-healthy", "", nil}, {"osshard-broken1", "", []string{"image-pull"}}, {"oska-young", "", []string{"starting"}}, {"oska-restarts", "", []string{"restarted"}}, {"ospsmdb-rollout", "", []string{"rolling-out"}}, {"osev-rejected", "", []string{"operator-error"}}, {"osev-antiaffinity", "", []string{"unschedulable", "memory-setting"}}, {"ospsa-healthy", "", []string{"restarted-earlier"}}, {"ospsa-crash", "", []string{"starting", "restarted-earlier"}}, {"oska-busy", "", []string{"restarted-earlier", "restarted-earlier", "restarted-earlier"}}, {"osps-crash", "", []string{"group-down"}}, {"osps-crash2", "", []string{"group-down"}}, {"osev-healthy", "", []string{"memory-setting"}}, {"ospg-down", "", []string{"image-pull", "storage-class-absent"}}, {"ospxc-crash-extra", "", []string{"galera-down"}},
	} {
		t.Run(x.name, func(t *testing.T) {
			c := opsPbLab(t, x.name, x.when)
			got := opsRuleNames(c)
			if !slices.Equal(got, x.rules) {
				t.Errorf("want %v, got %v\n%s", x.rules, got, opsDump(c))
			}
			for _, p := range c.Problems() {
				opsSound(t, c, p)
			}
			for _, f := range c.Findings() {
				if x.rules == nil && f.Severity == "critical" {
					t.Errorf("a healthy cluster has the critical finding %s: %s", f.ID, f.Title)
				}
				if f.Severity == "critical" && !slices.ContainsFunc(c.Problems(), func(p *opsProblem) bool { return slices.Contains(p.Explains, f.ID) }) {
					t.Errorf("not explained: %s %s", f.ID, f.Title)
				}
			}
		})
	}
}

// What a problem of the lab's captures says, where it once said too much.
func TestOpsProblemLabWords(t *testing.T) {
	for _, n := range []string{"ospsmdb-broken1", "ospsmdb-broken2", "osshard-broken1"} {
		p := opsWant(t, opsPbLab(t, n, ""), "image-pull")
		opsMustHave(t, n, opsStepTitles(p), "still run the version from before")
	}
	p := opsWant(t, opsPbLab(t, "oska-young", ""), "starting")
	if p.Severity != "note" || p.Stake != opsStakeHygiene {
		t.Errorf("a cluster in its first minutes is %s, %s", p.Severity, p.Stake)
	}
	opsMustHave(t, "title", p.Title, "minimal-cluster was still starting for the first time")
}

func TestOpsProblemLabRollout(t *testing.T) {
	p := opsWant(t, opsPbLab(t, "ospsmdb-rollout", ""), "rolling-out")
	opsMustHave(t, "title", p.Title, "An image change is being rolled out to ospsmdb-rs0: 0 of 3 pods so far, begun ")
	if p.Severity != "note" || p.Since < opsMS("2026-12-23T21:00:00Z") {
		t.Errorf("%s since %d", p.Severity, p.Since)
	}
	p = opsWant(t, opsPbLab(t, "oska-restarts", ""), "restarted")
	opsMustHave(t, "title", p.Title, "minimal-cluster-haproxy-0 restarted twice and is not ready again yet: the last end was at 21:02 UTC with exit code 0")
	p = opsWant(t, opsPbLab(t, "osev-rejected", ""), "operator-error")
	opsMustHave(t, "title", p.Title, "The operator refuses shopdb: HAProxy size must be at least 2")
	q := opsWant(t, opsPbLab(t, "osev-antiaffinity", ""), "unschedulable")
	opsMustHave(t, "title", q.Title, "shopdb-pxc-1 and shopdb-haproxy-1 have no node")
	opsMustHave(t, "next", opsNextText(p), "DatabaseCluster shopdb has it at spec.proxy.replicas", `{"spec":{"proxy":{"replicas":2}}}`)
}

// A claim that is Pending while a pod waits for it is the problem, also where no event says why.
func TestOpsProblemClaimWaits(t *testing.T) {
	wait := func(e *opsCapEdit, claim string) *opsCapEdit {
		e = e.down("k3d-00-pxc-2").set(opsPods, "k3d-00-pxc-2", "spec.nodeName", nil, "status.phase", "Pending", "status.conditions", nil, "status.containerStatuses", nil, "status.initContainerStatuses", nil)
		return e.set("default/persistentvolumeclaims.yaml", "datadir-k3d-00-pxc-2", "status.phase", claim)
	}
	p := opsWant(t, wait(opsFrom(t, opsPXCFix), "Pending").open(), "claim-waits")
	opsMustHave(t, "title", p.Title, "k3d-00-pxc-2 cannot start: its claim datadir-k3d-00-pxc-2 has no volume")
	if p.Test == nil || p.Test.Args["claim"] != "datadir-k3d-00-pxc-2" {
		t.Errorf("%+v", p.Test)
	}
	opsNot(t, wait(opsFrom(t, opsPXCFix), "Bound").open(), "claim-waits")
	// Pending, and no pod waits for it.
	opsNot(t, opsFrom(t, opsPXCFix).set("default/persistentvolumeclaims.yaml", "datadir-k3d-00-pxc-2", "status.phase", "Pending").open(), "claim-waits")
}

// Backups come after a member that is down, and before a deadline; damaged data stays first.
func TestOpsProblemOrder(t *testing.T) {
	mk := func(id, stake string, backups bool) *opsProblem {
		return &opsProblem{ID: id, Stake: stake, Now: true, Severity: "critical", backups: backups}
	}
	l := []*opsProblem{mk("deadline", opsStakeDeadline, false), mk("backup", opsStakeData, true), mk("member", opsStakeRedundancy, false), mk("down", opsStakeDown, false), mk("damaged", opsStakeData, false)}
	opsRank(l)
	got := ""
	for _, p := range l {
		got += p.ID + " "
	}
	if got != "damaged down member backup deadline " {
		t.Error(got)
	}
}

func TestOpsProblemSignatures(t *testing.T) {
	sigs := func(c *opsCase) (out []string) {
		for _, p := range c.Problems() {
			out = append(out, p.Sig)
		}
		slices.Sort(out)
		return out
	}
	for _, n := range []string{"ospxc", "ospsmdb", "osps", "ospg"} {
		a, b := sigs(opsPbLab(t, n+"-broken1", "2026-12-23T14:43:45Z")), sigs(opsPbLab(t, n+"-broken2", "2026-12-23T14:54:00Z"))
		if !slices.Equal(a, b) {
			t.Errorf("%s: %v and ten minutes later %v", n, a, b)
		}
	}
	for in, want := range map[string]string{"crasher-6d659c9cc7-dl26f": "crasher", "percona-xtradb-cluster-operator-5dfbf7b796": "percona-xtradb-cluster-operator", "cluster1-pxc": "cluster1-pxc",
		"cluster1-pxc-2": "cluster1-pxc", "cron-c1-minio-2026122315019-1huut": "cron-c1-minio", "orders-db": "orders-db"} {
		if got := opsStableName(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

// Every finding of the page as it was is still there, by its object: but for what a healthy cluster
// always shows, and the collector's own lines, which are one finding now.
func TestOpsFindingParity(t *testing.T) {
	for _, n := range opsFixtures {
		c := opsFixture(t, n)
		have := map[string][]string{}
		for _, f := range c.Findings() {
			k := ""
			if f.Obj != nil {
				k = f.Obj.NS + "/" + f.Obj.Name
			}
			have[k] = append(have[k], f.Title)
			if f.Group != "collector" && len(f.Evidence) == 0 && f.Group != "log" {
				t.Errorf("%s: %s has no evidence", n, f.ID)
			}
			for _, x := range f.Evidence {
				if x.File == "" || x.Line == 0 {
					t.Errorf("%s: %s cites %+v", n, f.ID, x)
				}
			}
		}
		for _, old := range c.M.Findings {
			switch {
			case strings.HasPrefix(old.Title, "The collector could not"), old.Where == "logs", old.Where == "capture", old.Where == "galera", strings.Contains(old.Title, "no recorded seqno"),
				strings.HasPrefix(old.Title, "Operator error"), strings.HasPrefix(old.Title, "Certificate"), strings.HasPrefix(old.Title, "No "):
				continue // read again with its time, or folded: see opsfinding.go
			}
			if l := have[strings.TrimPrefix(old.Where, "/")]; len(l) == 0 && len(have["/"+old.Where]) == 0 {
				t.Errorf("%s: %q about %s is gone", n, old.Title, old.Where)
			}
		}
	}
}

func TestOpsPatch(t *testing.T) {
	c := opsFixture(t, "cluster-dump-psmdb.tar.gz")
	cr := c.Kind("PerconaServerMongoDB")[0]
	got := opsPatch(cr, "spec.replsets[0].resources.limits.memory", "4Gi")
	if cr.Get("spec.replsets[0].resources") == nil {
		opsMustHave(t, "json patch", got, `[{"op":"add","path":"/spec/replsets/0/resources","value":{"limits":{"memory":"4Gi"}}}]`)
	} else {
		opsMustHave(t, "json patch", got, `"path":"/spec/replsets/0/resources/limits/memory","value":"4Gi"`)
	}
	opsMustHave(t, "command", got, "kubectl -n default patch psmdb my-cluster-name --type json -p '")
	if s := opsShellQuote("it's"); s != `'it'\''s'` {
		t.Error(s)
	}
	if n := opsRoomFor(3 << 30); n != 5<<30 {
		t.Errorf("room for 3 GiB: %d", n)
	}
}

func TestOpsProblemSpeed(t *testing.T) {
	c := opsFixture(t, "cluster-dump.tar.gz")
	c.Findings()
	t0 := time.Now()
	c.Problems()
	if d := time.Since(t0); d > 3*time.Second { // without optimisation, on a machine shared by many
		t.Errorf("the problems took %s", d)
	}
}
