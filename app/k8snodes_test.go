package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// k8sMeasured is a fixture with its own metrics read.
func k8sMeasured(t *testing.T, name string) *k8sMoment {
	t.Helper()
	m, raw := k8sFixture(t, name)
	m.Metrics = k8sParseMetrics(m, raw["mpods.json"], raw["mnodes.json"], raw["summary.json"])
	if m.Metrics == nil {
		t.Fatal("no metrics read")
	}
	return m
}

func k8sPodUIDOf(t *testing.T, m *k8sMoment, ns, name string) string {
	t.Helper()
	it := m.find("Pod", ns, name)
	if it == nil {
		t.Fatalf("no pod %s/%s", ns, name)
	}
	return k8sUID(it)
}

func TestK8sNodesQuantities(t *testing.T) {
	for _, c := range []struct {
		in           string
		bytes, milli int64
	}{
		{"100m", 1, 100}, {"1", 1, 1000}, {"1.5", 2, 1500}, {"2Gi", 2 << 30, (2 << 30) * 1000}, {"26629840Ki", 26629840 << 10, 26629840 * 1024000},
		{"6G", 6e9, 6e12}, {"50M", 5e7, 5e10}, {"1k", 1000, 1e6}, {"1e3", 1000, 1e6}, {"2E3", 2000, 2e6}, {"989886n", 1, 1}, {"42832833n", 1, 43},
		{"250u", 1, 1}, {"0", 0, 0}, {"", 0, 0}, {"nonsense", 0, 0}, {"Inf", 0, 0}, {"0x10", 0, 0}, {"1Xi", 0, 0}, {"i", 0, 0}, {"m", 0, 0},
	} {
		if b, m := k8sBytes(c.in), k8sMilli(c.in); b != c.bytes || m != c.milli {
			t.Errorf("%q = %d bytes, %d milli; want %d, %d", c.in, b, m, c.bytes, c.milli)
		}
	}
	for n, want := range map[int64]string{0: "0 B", 900: "900 B", 20 << 20: "20 Mi", 1825361100: "1.7 Gi", 900 << 30: "900 Gi"} {
		if got := k8sMemText(n); got != want {
			t.Errorf("k8sMemText(%d) = %q, want %q", n, got, want)
		}
	}
	for n, want := range map[int64]string{0: "0 CPU", 4: "0.004 CPU", 50: "0.05 CPU", 600: "0.6 CPU", 9000: "9 CPU", 10000: "10 CPU"} {
		if got := k8sCPUText(n); got != want {
			t.Errorf("k8sCPUText(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestK8sNodesPodRequests(t *testing.T) {
	c := func(cpu, mem string) string {
		return `{"resources":{"requests":{"cpu":"` + cpu + `","memory":"` + mem + `"},"limits":{"memory":"` + mem + `"}}}`
	}
	side := func(cpu, mem string) string { return `{"restartPolicy":"Always",` + c(cpu, mem)[1:] }
	for name, x := range map[string]struct{ spec, want, limit string }{
		"containers add up":                 {`{"containers":[` + c("100m", "10") + `,` + c("200m", "20") + `]}`, "300m 30", "30"},
		"a large init container counts":     {`{"containers":[` + c("100m", "10") + `],"initContainers":[` + c("50m", "40") + `,` + c("150m", "5") + `]}`, "150m 40", "40"},
		"a sidecar runs with the rest":      {`{"containers":[` + c("100m", "10") + `],"initContainers":[` + side("50m", "5") + `,` + c("100m", "20") + `]}`, "150m 25", "25"},
		"a later sidecar is not yet up":     {`{"containers":[` + c("10m", "1") + `],"initContainers":[` + c("100m", "20") + `,` + side("50m", "5") + `]}`, "100m 20", "20"},
		"overhead is added":                 {`{"overhead":{"cpu":"250m","memory":"8"},"containers":[` + c("100m", "10") + `]}`, "350m 18", "18"},
		"the pod's own resources stand":     {`{"resources":{"requests":{"cpu":"1"}},"containers":[` + c("100m", "10") + `]}`, "1000m 10", "10"},
		"one unlimited container, no limit": {`{"containers":[` + c("100m", "10") + `,{"name":"x"}]}`, "100m 10", "0"},
	} {
		var s k8sPodSched
		if err := json.Unmarshal([]byte(x.spec), &s); err != nil {
			t.Fatal(err)
		}
		r := k8sPodRequests(&s)
		_, mem := k8sPodLimits(&s)
		if got := fmt.Sprintf("%.0fm %.0f", r["cpu"]*1000, r["memory"]); got != x.want || fmt.Sprint(mem) != x.limit {
			t.Errorf("%s: %s, limit %d; want %s, %s", name, got, mem, x.want, x.limit)
		}
	}
}

func TestK8sNodesMetrics(t *testing.T) {
	m := k8sMeasured(t, "pxc-drained")
	uid := k8sPodUIDOf(t, m, "default", "kpxc-pxc-1")
	if u := m.Metrics.Pods[uid]; u.Mem < 500<<20 || u.CPU == 0 {
		t.Errorf("kpxc-pxc-1 = %+v", u)
	}
	if len(m.Metrics.Containers[uid]) != 3 || len(m.Metrics.Nodes) != 3 {
		t.Errorf("%d containers, %d nodes", len(m.Metrics.Containers[uid]), len(m.Metrics.Nodes))
	}
	if v := m.Metrics.Volumes["default/datadir-kpxc-pxc-1"]; v.VolUsed == 0 || v.VolCap != 527835066368 {
		t.Errorf("volume = %+v", v)
	}
	b := k8sBuildBoard(m)
	if b.MetricsAt == "" || b.Usage[uid].Mem != m.Metrics.Pods[uid].Mem {
		t.Error("the board does not carry the use")
	}
	claim := k8sUID(m.find("PersistentVolumeClaim", "default", "datadir-kpxc-pxc-1"))
	if u := b.Usage[claim]; !u.VolShared || u.VolCap == 0 {
		t.Errorf("a local-path claim is measured by its disk: %+v", u)
	}
	node := b.Usage[k8sUID(m.find("Node", "", "k3d-kpxc-s130-jaime-agent-1"))]
	if node.MemLimit != 26629840<<10 || node.Mem == 0 || node.MemReq == 0 || node.VolCap == 0 {
		t.Errorf("node = %+v", node)
	}
	// A sample goes through the journal as JSON.
	raw, _ := json.Marshal(m.Metrics)
	var back k8sMetrics
	if json.Unmarshal(raw, &back) != nil || back.Pods[uid] != m.Metrics.Pods[uid] || !back.At.Equal(m.Metrics.At) || !strings.HasPrefix(string(raw), `{"at":`) {
		t.Error("a sample does not survive the journal")
	}

	// The kubelets alone give the same pods.
	m2, files := k8sFixture(t, "pxc-drained")
	m2.Metrics = k8sParseMetrics(m2, nil, nil, files["summary.json"])
	if m2.Metrics == nil || m2.Metrics.Pods[uid].Mem < 500<<20 || len(m2.Metrics.Containers[uid]) == 0 || m2.Metrics.Nodes["k3d-kpxc-s130-jaime-agent-0"].Mem == 0 || m2.Metrics.At.IsZero() {
		t.Error("the kubelets' summaries were not enough")
	}
	if k8sParseMetrics(m2, nil, nil) != nil || k8sParseMetrics(m2, []byte("no"), []byte("{}"), []byte("x")) != nil {
		t.Error("nothing read must be nil")
	}
}

func TestK8sNodesReadMetrics(t *testing.T) {
	m, raw := k8sFixture(t, "pxc-drained")
	var sums []json.RawMessage
	if err := json.Unmarshal(raw["summary.json"], &sums); err != nil {
		t.Fatal(err)
	}
	server := func(metrics bool, silent string) func(context.Context, string) ([]byte, error) {
		return func(_ context.Context, path string) ([]byte, error) {
			switch {
			case strings.HasPrefix(path, "/apis/metrics") && !metrics:
				return nil, errors.New("the server could not find the requested resource")
			case strings.HasSuffix(path, "/pods"):
				return raw["mpods.json"], nil
			case strings.HasPrefix(path, "/apis/"):
				return raw["mnodes.json"], nil
			}
			for _, s := range sums {
				var n struct{ Node struct{ NodeName string } }
				json.Unmarshal(s, &n)
				if strings.Contains(path, "/"+n.Node.NodeName+"/proxy/stats/summary") && n.Node.NodeName != silent && silent != "all" {
					return s, nil
				}
			}
			return nil, errors.New("forbidden")
		}
	}
	for _, c := range []struct {
		metrics bool
		silent  string
		note    string
		vols    int
	}{
		{true, "", "", 5}, {false, "", "The metrics server is missing", 5}, {true, "all", "How full the volumes are is not shown", 0},
		{true, "k3d-kpxc-s130-jaime-agent-0", "How full the volumes on k3d-kpxc-s130-jaime-agent-0", 4}, {false, "all", "No use is shown", -1},
	} {
		met, note := k8sReadMetricsWith(context.Background(), server(c.metrics, c.silent), m)
		if (c.note == "") != (note == "") || !strings.HasPrefix(note, c.note) {
			t.Errorf("metrics %v, silent %q: note %q", c.metrics, c.silent, note)
		}
		if (met == nil) != (c.vols < 0) || (met != nil && len(met.Volumes) != c.vols) {
			t.Errorf("metrics %v, silent %q: %+v", c.metrics, c.silent, met)
		}
	}
	if met, note := k8sReadMetrics(context.Background(), nil, m); met != nil || note != "" {
		t.Error("no API: nothing to say")
	}
}

func TestK8sNodesColumns(t *testing.T) {
	m := k8sMeasured(t, "pxc-drained")
	cols := k8sNodeColumns(m)
	if len(cols) != 4 {
		t.Fatalf("%d columns", len(cols))
	}
	a := cols[0]
	if a.Name != "k3d-kpxc-s130-jaime-agent-0" || a.Short != "agent-0" || !a.Cordoned || a.State != "Cordoned" || a.Since != "2026-12-22T23:26:40Z" || !a.Machine {
		t.Errorf("cordoned node = %+v", a)
	}
	if a.Allocatable.CPU != 9000 || a.Allocatable.Mem != 26629840<<10 || a.Allocatable.Pods != 110 || a.Used == nil {
		t.Errorf("sizes = %+v %+v", a.Allocatable, a.Used)
	}
	if h := k8sUID(m.find("PersistentVolumeClaim", "broken", "d-spread-0")); len(a.Holds) != 1 || a.Holds[0] != h {
		t.Errorf("agent-0 holds %v, want the volume of spread-0", a.Holds)
	}
	system := 0
	for _, p := range a.Pods {
		if p.System {
			system++
		}
	}
	if system != 1 || len(a.Pods) != 2 {
		t.Errorf("agent-0 has %d pods, %d of them system", len(a.Pods), system)
	}
	if r := cols[2].Roles; len(r) != 1 || r[0] != "control-plane" {
		t.Errorf("roles = %v", r)
	}
	un := cols[3]
	if !un.Unplaced || un.State != "5 pods" || un.Since == "" {
		t.Fatalf("not placed = %+v", un)
	}
	why := map[string]string{}
	for _, p := range un.Pods {
		why[m.item(p.UID).Metadata.Name] = p.Why
	}
	for pod, want := range map[string]string{"spread-0": "volume on agent-0", "spread-3": "anti-affinity", "too-big": "too little memory", "wrong-node": "node rules", "claim-pending": "volume not ready"} {
		if why[pod] != want {
			t.Errorf("%s: %q, want %q", pod, why[pod], want)
		}
	}
}

func fitTest(t *testing.T, f *k8sFit, node, key string) k8sFitTest {
	t.Helper()
	for _, n := range f.Nodes {
		for _, x := range n.Tests {
			if (n.Short == node || n.Node == node) && x.Key == key {
				return x
			}
		}
	}
	t.Fatalf("no test %s on %s", key, node)
	return k8sFitTest{}
}

func TestK8sNodesFitDrained(t *testing.T) {
	m := k8sMeasured(t, "pxc-drained")
	fit := func(ns, pod string) *k8sFit { return k8sFitOf(m, k8sPodUIDOf(t, m, ns, pod)) }
	const agent0 = "k3d-kpxc-s130-jaime-agent-0"

	f := fit("broken", "spread-0")
	for _, c := range []struct {
		node, key string
		ok        bool
		text      string
	}{{"agent-0", fitSched, false, "cordoned"}, {"agent-0", fitVolume, true, "yes"}, {"agent-1", fitVolume, false, "volume is on agent-0"}, {"agent-1", fitAnti, false, "spread-1 is here"}} {
		if x := fitTest(t, f, c.node, c.key); x.OK != c.ok || x.Text != c.text {
			t.Errorf("spread-0 on %s: %+v", c.node, x)
		}
	}
	if len(f.Fixes) != 1 || f.Fixes[0] != agent0+" is uncordoned" || f.Scheduler == nil || !f.Scheduler.Agrees {
		t.Errorf("spread-0: %q %+v", f.Fixes, f.Scheduler)
	}

	f = fit("broken", "too-big")
	if x := fitTest(t, f, "server-0", fitMemory); x.OK || !strings.HasPrefix(x.Text, "asks 900 Gi, 25") {
		t.Errorf("memory: %+v", x)
	}
	if !f.Scheduler.Agrees || len(f.Fixes) != 1 || !strings.Contains(f.Fixes[0], "larger node") || !strings.Contains(f.Fixes[0], " of memory and ") {
		t.Errorf("too-big: %+v, %q", f.Scheduler, f.Fixes)
	}

	// The scheduler has not looked at this one since the node was cordoned.
	f = fit("broken", "wrong-node")
	if x := fitTest(t, f, "agent-1", fitAffinity); x.OK || x.Text != "no label disk=ssd" {
		t.Errorf("node rules: %+v", x)
	}
	if f.Scheduler.Agrees || !strings.Contains(f.Scheduler.Text, "from before "+agent0+" was cordoned") {
		t.Errorf("wrong-node: %+v", f.Scheduler)
	}
	if len(f.Fixes) != 1 || !strings.HasPrefix(f.Fixes[0], "a node gets the label disk=ssd") {
		t.Errorf("fixes = %q", f.Fixes)
	}

	if f = fit("broken", "spread-3"); !f.Scheduler.Agrees || f.Fixes[0] != agent0+" is uncordoned" {
		t.Errorf("spread-3: %+v, %q", f.Scheduler, f.Fixes)
	}
	if f = fit("broken", "claim-pending"); !f.Scheduler.Agrees || !strings.Contains(strings.Join(f.Fixes, "; "), "storage class named fast-ssd") {
		t.Errorf("claim-pending: %+v, %q", f.Scheduler, f.Fixes)
	}

	// A pod that runs is tried with itself taken out of the count.
	f = fit("default", "kpxc-pxc-0")
	if f.Node != "k3d-kpxc-s130-jaime-agent-1" || f.Scheduler != nil || len(f.Fixes) != 0 || !strings.Contains(f.Lead, "could run on no other node") {
		t.Errorf("kpxc-pxc-0: %+v", f)
	}
	for _, n := range f.Nodes {
		if n.Here != (n.Short == "agent-1") || n.Fits != n.Here {
			t.Errorf("kpxc-pxc-0 on %s: %+v", n.Node, n)
		}
	}
	if f = fit("default", "kpxc-haproxy-0"); !strings.Contains(f.Lead, "could also run on agent-1") {
		t.Errorf("haproxy: %s", f.Lead)
	}
	if k8sFitOf(m, "nothing") != nil {
		t.Error("an unknown pod must give nil")
	}
}

func TestK8sNodesFitBroken(t *testing.T) {
	m := k8sMeasured(t, "pxc-broken")
	for pod, key := range map[string]string{"too-big": fitCPU, "wrong-node": fitAffinity, "spread-3": fitAnti, "claim-pending": fitVolume} {
		f := k8sFitOf(m, k8sPodUIDOf(t, m, "broken", pod))
		for _, n := range f.Nodes {
			if n.Fits || fitTest(t, f, n.Node, key).OK {
				t.Errorf("%s fits %s", pod, n.Node)
			}
		}
		if f.Scheduler == nil || !f.Scheduler.Agrees || len(f.Fixes) == 0 {
			t.Errorf("%s: %+v, %q", pod, f.Scheduler, f.Fixes)
		}
	}
}

func TestK8sNodesSchedulerMessages(t *testing.T) {
	for msg, want := range map[string]string{
		"0/3 nodes are available: 1 node(s) were unschedulable, 2 Insufficient cpu, 2 Insufficient memory. preemption: 0/3 nodes are available: 3 Preemption is not helpful for scheduling.": "map[cpu:2 memory:2 schedulable:1] of 3",
		"0/4 nodes are available: 1 node(s) had taint {node-role.kubernetes.io/master: }, that the pod didn't tolerate, 3 node(s) had volume node affinity conflict.":                        "map[taints:1 volume:3] of 4",
		"0/2 nodes are available: 1 node(s) had untolerated taint {node.kubernetes.io/not-ready: }, 1 Too many pods.":                                                                        "map[pods:1 schedulable:1] of 2",
		"0/3 nodes are available: 3 node(s) didn't match pod anti-affinity rules.":                                                                                                           "map[antiAffinity:3] of 3",
		`0/3 nodes are available: persistentvolumeclaim "d" not found. not found`:                                                                                                            "map[volume:3] of 3",
		"0/3 nodes are available: 3 node(s) didn't match pod topology spread constraints.":                                                                                                   "map[spread:3] of 3",
		"0/2 nodes are available: 2 node(s) are haunted.":                                                                                                                                    "map[] of 2",
		"something else": "map[] of 0",
	} {
		c, n, unread := k8sParseUnschedulable(msg)
		if got := fmt.Sprintf("%v of %d", c, n); got != want {
			t.Errorf("%s\n got %s, want %s", msg, got, want)
		}
		if strings.Contains(msg, "haunted") && len(unread) != 1 {
			t.Error("an unknown reason must be kept")
		}
	}
}

// k8sToy is a small cluster written by hand.
func k8sToy(t *testing.T, objs ...string) *k8sMoment {
	t.Helper()
	m := &k8sMoment{At: time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)}
	for _, o := range objs {
		var it k3dRawItem
		if err := json.Unmarshal([]byte(o), &it); err != nil {
			t.Fatalf("%v in %s", err, o)
		}
		m.Items = append(m.Items, it)
	}
	return m
}

func toyNode(name, extra, labels string) string {
	return `{"kind":"Node","metadata":{"name":"` + name + `","uid":"` + name + `","labels":{"kubernetes.io/hostname":"` + name + `"` + labels + `}},"spec":{` + extra + `},
		"status":{"allocatable":{"cpu":"4","memory":"8Gi","pods":"10"},"capacity":{"cpu":"4","memory":"8Gi","pods":"10"},"conditions":[{"type":"Ready","status":"True"}]}}`
}

func toyPod(name, node, labels, spec string) string {
	n := ""
	if node != "" {
		n = `"nodeName":"` + node + `",`
	}
	return `{"kind":"Pod","metadata":{"namespace":"db","name":"` + name + `","uid":"` + name + `","labels":{` + labels + `},"ownerReferences":[{"kind":"StatefulSet","name":"set","uid":"set","controller":true}]},
		"spec":{` + n + spec + `},"status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}]}}`
}

func TestK8sNodesFitRules(t *testing.T) {
	const small = `"containers":[{"name":"c"}]`
	const big = `"containers":[{"name":"c","resources":{"requests":{"memory":"6Gi","cpu":"1"}}}]`
	const isA = `"app":"a"`
	away := func(key, extra string) string {
		return `"affinity":{"podAntiAffinity":{"requiredDuringSchedulingIgnoredDuringExecution":[{"labelSelector":{"matchLabels":{"app":"a"}},"topologyKey":"` + key + `"` + extra + `}]}},`
	}
	beside := strings.Replace(away("zone", ""), "podAntiAffinity", "podAffinity", 1)
	nodes := []string{toyNode("n1", "", `,"zone":"z1"`), toyNode("n2", "", `,"zone":"z1"`),
		toyNode("n3", `"taints":[{"key":"only","value":"gpu","effect":"NoSchedule"}]`, `,"zone":"z2"`)}
	for _, c := range []struct {
		name, pod, other string
		key              string
		ok               string // which of n1 n2 n3 pass the test
		text             string // on the first node that fails
	}{
		{"memory asked against free", toyPod("p", "", "", big), toyPod("q", "n1", "", big), fitMemory, "n2 n3", "asks 6 Gi, 2 Gi free"},
		{"a finished pod holds nothing", toyPod("p", "", "", big), strings.Replace(toyPod("q", "n1", "", big), `"Running"`, `"Succeeded"`, 1), fitMemory, "n1 n2 n3", ""},
		{"a zone is as wide as its nodes", toyPod("p", "", "", away("zone", "")+small), toyPod("q", "n1", isA, small), fitAnti, "n3", "q is here"},
		{"another namespace is out of reach", toyPod("p", "", "", away("zone", `,"namespaces":["other"]`)+small), toyPod("q", "n1", isA, small), fitAnti, "n1 n2 n3", ""},
		{"all namespaces", toyPod("p", "", "", away("zone", `,"namespaceSelector":{}`)+small), toyPod("q", "n1", isA, small), fitAnti, "n3", "q is here"},
		{"the other pod's rule counts too", toyPod("p", "", isA, small), toyPod("q", "n2", "", away("kubernetes.io/hostname", "")+small), fitAnti, "n1 n3", "q is here"},
		{"a taint", toyPod("p", "", "", small), "", fitTaints, "n1 n2", "only=gpu"},
		{"a taint tolerated", toyPod("p", "", "", `"tolerations":[{"key":"only","operator":"Equal","value":"gpu"}],`+small), "", fitTaints, "n1 n2 n3", ""},
		{"node affinity", toyPod("p", "", "", `"affinity":{"nodeAffinity":{"requiredDuringSchedulingIgnoredDuringExecution":{"nodeSelectorTerms":[{"matchExpressions":[{"key":"zone","operator":"NotIn","values":["z1"]}]}]}}},`+small), "", fitAffinity, "n3", "wants zone not z1"},
		{"beside another pod", toyPod("p", "", "", beside+small), toyPod("q", "n3", isA, small), fitAffinity, "n3", "wants to be beside a pod with app=a"},
		{"the first of its kind may start", toyPod("p", "", isA, beside+small), "", fitAffinity, "n1 n2 n3", ""},
		{"even spread", toyPod("p", "", isA, `"topologySpreadConstraints":[{"maxSkew":1,"topologyKey":"zone","whenUnsatisfiable":"DoNotSchedule","labelSelector":{"matchLabels":{"app":"a"}}}],`+small), toyPod("q", "n1", isA, small), fitSpread, "n3", "1 here, 0 elsewhere"},
		{"a port of the node", toyPod("p", "", "", `"containers":[{"name":"c","ports":[{"hostPort":80}]}]`), toyPod("q", "n2", "", `"containers":[{"name":"c","ports":[{"hostPort":80}]}]`), fitPorts, "n1 n3", "80 is taken by q"},
		{"a device", toyPod("p", "", "", `"containers":[{"name":"c","resources":{"requests":{"gpu":"1"}}}]`), "", fitOther, "", "not enough gpu"},
		{"a claim that is not there", toyPod("p", "", "", `"volumes":[{"name":"d","persistentVolumeClaim":{"claimName":"d"}}],`+small), "", fitVolume, "", "claim d does not exist"},
	} {
		objs := append([]string{c.pod}, nodes...)
		if c.other != "" {
			objs = append(objs, c.other)
		}
		f := k8sFitOf(k8sToy(t, objs...), "p")
		var ok []string
		text := ""
		for _, n := range f.Nodes {
			if x := fitTest(t, f, n.Node, c.key); x.OK {
				ok = append(ok, n.Node)
			} else if text == "" {
				text = x.Text
			}
		}
		if got := strings.Join(ok, " "); got != c.ok || text != c.text {
			t.Errorf("%s: passes on %q (want %q), says %q (want %q)", c.name, got, c.ok, text, c.text)
		}
	}
	// A node that fits while the scheduler says none does.
	m := k8sToy(t, toyNode("n1", "", ""), toyPod("p", "", "", small))
	m.Events = []k8sEvent{{Reason: "FailedScheduling", ObjUID: "p", Kind: "Pod", Name: "p", Namespace: "db", Message: "0/1 nodes are available: 1 Insufficient memory.", Last: "2026-12-23T11:59:00Z"}}
	if f := k8sFitOf(m, "p"); f.Scheduler.Agrees || !strings.Contains(f.Scheduler.Text, "n1 passes") || len(f.Fixes) != 0 {
		t.Errorf("disagreement: %+v", f.Scheduler)
	}
}

func riskOf(rs []k8sRisk, kind string) *k8sRisk {
	for i := range rs {
		if rs[i].Kind == kind {
			return &rs[i]
		}
	}
	return nil
}

func TestK8sNodesRisksFixtures(t *testing.T) {
	rs := k8sLayoutRisks(k8sMeasured(t, "pxc-drained"))
	for _, r := range rs {
		t.Logf("%s | %s | %s", r.Kind, r.Text, r.Detail)
	}
	if r := riskOf(rs, "writes"); r == nil || !strings.Contains(r.Text, "stops writes to kpxc-pxc") || !strings.HasPrefix(r.Detail, "2 of 3 members are ready") {
		t.Errorf("writes = %+v", r)
	}
	if r := riskOf(rs, "volume"); r == nil || len(r.UIDs) != 3 {
		t.Errorf("volume = %+v", r)
	}
	if r := riskOf(rs, "budget"); r == nil || r.Text != "spread has no disruption budget" {
		t.Errorf("budget = %+v", r)
	}
	for name, crew := range map[string]string{"psmdb-ready": "kpsmdb-rs0", "cnpg-ready": "kcnpg"} {
		m := k8sMeasured(t, name)
		rs := k8sLayoutRisks(m)
		r := riskOf(rs, "together")
		if r == nil || !strings.HasPrefix(r.Text, "Every member of "+crew+" runs on k3d-") || !strings.Contains(r.Detail, "all 3 at once") || !strings.Contains(r.Detail, "one node") {
			t.Errorf("%s: %+v", name, r)
		}
		if riskOf(rs, "budget") != nil || riskOf(rs, "volume") != nil || riskOf(rs, "room") != nil {
			t.Errorf("%s: %+v", name, rs)
		}
		if cols := k8sNodeColumns(m); len(cols) != 1 || cols[0].Machine || cols[0].Used == nil {
			t.Errorf("%s: columns %+v", name, cols)
		}
		if vols := k8sVolumeRows(m); len(vols) != 3 || !vols[0].Tied || vols[0].Used == 0 || !vols[0].Shared || vols[0].Class != "local-path" {
			t.Errorf("%s: volumes %+v", name, vols)
		}
	}
}

func TestK8sNodesRisksRules(t *testing.T) {
	const pxc = `"app.kubernetes.io/name":"percona-xtradb-cluster","app.kubernetes.io/component":"pxc","app.kubernetes.io/instance":"c1"`
	const set = `{"kind":"StatefulSet","metadata":{"namespace":"db","name":"set","uid":"set"},"spec":{"replicas":3}}`
	const lim = `"containers":[{"name":"pxc","resources":{"requests":{"memory":"5Gi"},"limits":{"memory":"5Gi"}}},{"name":"logs"}]`
	n1, n2, n3 := toyNode("n1", "", ""), toyNode("n2", "", ""), toyNode("n3", "", "")
	p := func(i int, node string) string { return toyPod(fmt.Sprint("p", i), node, pxc, lim) }

	healthy := k8sToy(t, set, n1, n2, n3, p(0, "n1"), p(1, "n2"), p(2, "n3"))
	rs := k8sLayoutRisks(healthy)
	if riskOf(rs, "writes") != nil || riskOf(rs, "together") != nil || riskOf(rs, "room") != nil {
		t.Errorf("one member per node is fine: %+v", rs)
	}
	two := k8sLayoutRisks(k8sToy(t, set, n1, n2, p(0, "n1"), p(1, "n1"), p(2, "n2")))
	if r := riskOf(two, "writes"); r == nil || r.Text != "Losing n1 now stops writes to c1-pxc" {
		t.Errorf("two on one: %+v", r)
	}
	if r := riskOf(two, "room"); r == nil || !strings.Contains(r.Detail, "10 Gi of memory, and the others have 3 Gi free") {
		t.Errorf("room: %+v", r)
	}
	if r := riskOf(k8sLayoutRisks(k8sToy(t, set, n1, n2, n3, p(0, "n1"), p(1, "n2"))), "writes"); r == nil || r.Text != "Losing n1 or n2 now stops writes to c1-pxc" {
		t.Errorf("one member short: %+v", r)
	}
	if r := riskOf(k8sLayoutRisks(k8sToy(t, set, n1, n2, n3, p(0, "n1"))), "writes"); r == nil || !strings.Contains(r.Text, "short of a majority") {
		t.Errorf("one of three: %+v", r)
	}

	// Memory: 60 % an hour ago, 84 % now.
	at := func(min int, share float64) k8sMetrics {
		u := k8sUsage{Mem: int64(share * 5 * (1 << 30))}
		return k8sMetrics{At: healthy.At.Add(-time.Duration(min) * time.Minute), Pods: map[string]k8sUsage{"p0": u},
			Containers: map[string]map[string]k8sUsage{"p0": {"pxc": u}}}
	}
	for i := 0; i <= 60; i++ {
		healthy.MetricHistory = append(healthy.MetricHistory, at(60-i, 0.60+0.24*float64(i)/60))
	}
	healthy.Metrics = &healthy.MetricHistory[60]
	r := riskOf(k8sLayoutRisks(healthy), "memory")
	if r == nil || !strings.HasPrefix(r.Text, "p0 is at 84 % of its memory limit") || !strings.Contains(r.Detail, "Up from 60 % 60 min earlier") || !strings.Contains(r.Detail, "in about 40 min") {
		t.Errorf("rising: %+v", r)
	}
	if u := k8sUsageOf(healthy)["p0"]; u.MemLimit != 0 || u.Cont != "pxc" || u.ContMemLimit != 5<<30 {
		t.Errorf("a pod with one unlimited container: %+v", u)
	}
	pts := k8sUsagePoints(healthy, "p0", healthy.At.Add(-30*time.Minute).UnixMilli(), 0)
	if len(pts) != 31 || pts[30].Mem != healthy.Metrics.Pods["p0"].Mem {
		t.Errorf("%d points", len(pts))
	}
	for i := range healthy.MetricHistory {
		healthy.MetricHistory[i] = at(60-i, 0.84)
	}
	healthy.Metrics = &healthy.MetricHistory[60]
	if r := riskOf(k8sLayoutRisks(healthy), "memory"); r == nil || !strings.Contains(r.Detail, "not grown") {
		t.Errorf("level: %+v", r)
	}
	healthy.MetricHistory = nil
	if r := riskOf(k8sLayoutRisks(healthy), "memory"); r == nil || !strings.Contains(r.Detail, "not enough samples") {
		t.Errorf("no history: %+v", r)
	}
	if pts := k8sUsagePoints(healthy, "p0", 0, 0); len(pts) != 1 {
		t.Errorf("the reading at hand is one point, got %d", len(pts))
	}

	// Long recordings are thinned and keep their peaks.
	for i := range 2000 {
		s := at(0, 0.5)
		s.At = healthy.At.Add(time.Duration(i-2000) * time.Second)
		if i == 777 {
			s.Pods["p0"] = k8sUsage{Mem: 1 << 40}
		}
		healthy.MetricHistory = append(healthy.MetricHistory, s)
	}
	pts, top := k8sUsagePoints(healthy, "p0", 0, 0), int64(0)
	for _, q := range pts {
		top = max64(top, q.Mem)
	}
	if len(pts) > k8sUsageMaxPoints || top != 1<<40 {
		t.Errorf("%d points, top %d", len(pts), top)
	}

	// Nothing known: nothing said, nothing broken.
	if b := k8sBuildBoard(&k8sMoment{}); len(b.Nodes) != 0 || len(b.Risks) != 0 || len(b.Volumes) != 0 {
		t.Errorf("an empty moment: %+v", b)
	}
}

// The two endpoints over a capture: what fits is worked out, use says why there is none.
func TestK8sNodesHTTP(t *testing.T) {
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "dbcanvas.db"))
	app := newTestApp(t)
	u, _ := app.store.CreateUser("testuser01")
	data, err := os.ReadFile("testdata/cluster-dump-pxc.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	kept, err := app.keepK8sUpload("pxc.tar.gz", data)
	if err != nil {
		t.Fatal(err)
	}
	src := fmt.Sprintf("dump:%d", kept.ID)
	s, _, err := app.k8sSourceOf(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.Moment(context.Background(), 0)
	if err != nil || len(m.ofKind("Pod")) == 0 || len(m.ofKind("Node")) == 0 {
		t.Fatalf("the capture has no pods or nodes: %v", err)
	}
	get := func(h http.HandlerFunc, uid string, out any) int {
		w := httptest.NewRecorder()
		h(w, withPrincipal(httptest.NewRequest("GET", "/?src="+src+"&uid="+url.QueryEscape(uid), nil), principal{User: u}))
		json.Unmarshal(w.Body.Bytes(), out)
		return w.Code
	}
	pod := m.ofKind("Pod")[0]
	var fit k8sFit
	if code := get(app.handleK8sFit, k8sUID(pod), &fit); code != http.StatusOK || fit.Pod != pod.Metadata.Name || len(fit.Nodes) != len(m.ofKind("Node")) {
		t.Errorf("fit: %d %+v", code, fit)
	}
	var use k8sUsageSeries
	if code := get(app.handleK8sUsageHistory, k8sUID(pod), &use); code != http.StatusOK || use.UID != k8sUID(pod) || use.Points == nil || len(use.Points) != 0 {
		t.Errorf("usage: %d %+v", code, use)
	}
	for _, h := range []http.HandlerFunc{app.handleK8sFit, app.handleK8sUsageHistory} {
		if code := get(h, "nothing", &struct{}{}); code != http.StatusNotFound {
			t.Errorf("an unknown object: %d", code)
		}
	}
}
