package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Hand-written clusters: what the fixtures do not hold. Their clock stands at whyNow.
const whyNow = "2026-12-22T12:00:00Z"

func whyAt(ago time.Duration) string {
	t, _ := time.Parse(time.RFC3339, whyNow)
	return t.Add(-ago).Format(time.RFC3339)
}

func whyMoment(t *testing.T, objects ...string) *k8sMoment {
	t.Helper()
	m := &k8sMoment{Source: "live"}
	m.At, _ = time.Parse(time.RFC3339, whyNow)
	for _, o := range objects {
		var it k3dRawItem
		if err := json.Unmarshal([]byte(o), &it); err != nil {
			t.Fatalf("%v in %s", err, o)
		}
		if it.Kind == "Event" {
			m.Events = append(m.Events, k8sParseEvents([]byte(o))...)
			continue
		}
		m.Items = append(m.Items, it)
	}
	return m
}

func whyEvent(kind, name, reason, msg string, ago time.Duration) string {
	b, _ := json.Marshal(msg)
	typ := "Warning"
	switch reason {
	case "Pulling", "Pulled", "Scheduled", "Killing", "Created", "Started", "WaitForFirstConsumer", "ExternalProvisioning", "BackOff", "SuccessfulCreate":
		typ = "Normal"
	}
	ns := `"namespace":"db",`
	if kind == "Node" {
		ns = ""
	}
	return fmt.Sprintf(`{"kind":"Event","metadata":{"name":"e-%s-%s-%d","namespace":"db"},"type":%q,"reason":%q,"message":%s,"count":4,"lastTimestamp":%q,"involvedObject":{"kind":%q,%s"name":%q}}`,
		name, reason, ago, typ, reason, b, whyAt(ago), kind, ns, name)
}

func whyNodeDoc(name, spec, ready, extra string) string {
	return fmt.Sprintf(`{"kind":"Node","metadata":{"name":%q,"uid":%q,"labels":{"kubernetes.io/hostname":%q}},"spec":{%s},
"status":{"allocatable":{"cpu":"4","memory":"8Gi","pods":"110"},"conditions":[{"type":"Ready","status":%q,"reason":"NodeStatusUnknown","message":"Kubelet stopped posting node status.","lastTransitionTime":%q,"lastHeartbeatTime":%q}%s]}}`,
		name, "n-"+name, name, spec, ready, whyAt(7*time.Minute), whyAt(8*time.Minute), extra)
}

// whyPodDoc is a pod of namespace db. spec and status are the members of those objects.
func whyPodDoc(name, meta, spec, status string) string {
	if meta != "" {
		meta = "," + meta
	}
	return fmt.Sprintf(`{"kind":"Pod","metadata":{"name":%q,"namespace":"db","uid":%q,"creationTimestamp":%q%s},"spec":{%s},"status":{%s}}`,
		name, "p-"+name, whyAt(10*time.Minute), meta, spec, status)
}

const (
	whyOneCont   = `"containers":[{"name":"db","image":"percona/db:1"}]`
	whyReadyPod  = `"phase":"Running","conditions":[{"type":"Ready","status":"True","lastTransitionTime":"2026-12-22T11:55:00Z"}],"containerStatuses":[{"name":"db","ready":true,"state":{"running":{"startedAt":"2026-12-22T11:50:00Z"}}}]`
	whyUnsched   = `"phase":"Pending","conditions":[{"type":"PodScheduled","status":"False","reason":"Unschedulable","message":%s,"lastTransitionTime":"2026-12-22T11:52:00Z"}]`
	whyWaitingAt = `"phase":"Pending","conditions":[{"type":"PodScheduled","status":"True","lastTransitionTime":"2026-12-22T11:52:00Z"}],"containerStatuses":[{"name":"db","restartCount":%d,"state":{"waiting":{"reason":%q,"message":%s}}%s}]`
)

func whyJSON(s string) string { b, _ := json.Marshal(s); return string(b) }

func whyFor(t *testing.T, m *k8sMoment, kind, ns, name string) *k8sWhy {
	t.Helper()
	it := m.find(kind, ns, name)
	if it == nil {
		t.Fatalf("no %s %s/%s", kind, ns, name)
	}
	y := k8sWhyOf(m, k8sUID(it))
	if y == nil || y.Lead == "" {
		t.Fatalf("%s %s has no reading", kind, name)
	}
	return y
}

func whyText(y *k8sWhy) string {
	b, _ := json.MarshalIndent(y, "", " ")
	return strings.NewReplacer(`\"`, `"`, `\u003c`, "<", `\u003e`, ">", `\u0026`, "&").Replace(string(b))
}

// whyExpect checks the lead exactly, when given, and that every other text is somewhere in the reading.
func whyExpect(t *testing.T, name string, y *k8sWhy, lead string, has ...string) {
	t.Helper()
	if lead != "" && y.Lead != lead {
		t.Errorf("%s: lead\n got  %s\n want %s", name, y.Lead, lead)
	}
	text := whyText(y)
	for _, s := range has {
		if !strings.Contains(text, s) {
			t.Errorf("%s: %q is not in\n%s", name, s, text)
		}
	}
}

// ---------------------------------------------------------------- the fixtures

// Every row of the table that a real cluster showed.
func TestK8sWhyBroken(t *testing.T) {
	m, _ := k8sFixture(t, "pxc-broken")
	const b = "broken"
	for _, c := range []struct {
		kind, name, lead string
		has              []string
	}{
		{"Pod", "too-big", "It asks for 200 CPU and 900 GiB of memory, and no node is that large.",
			[]string{"Scheduler: 0 of 3 nodes can take it", "3 have too little free CPU and memory", "8.9 CPU free, 200 CPU asked for", "event FailedScheduling", "a larger node joins the cluster", fixStart}},
		{"Pod", "wrong-node", "It may only run on a node with the label disk=ssd, and no node has it.", []string{"a node has the label disk=ssd"}},
		{"Pod", "spread-3", "It must not share a node with certain pods, and every node already runs one.", []string{"It already runs spread-0", "It already runs spread-1", "It already runs spread-2"}},
		{"Pod", "claim-pending", "It waits for claim no-class: it asks for storage class fast-ssd, which does not exist.", []string{"local-path is the default", "event ProvisioningFailed ×5, 5 s ago", fixStart}},
		{"Pod", "no-secret", "It cannot start because Secret not-there does not exist.", []string{"event FailedMount ×7", "Secret not-there is made in namespace broken"}},
		{"Pod", "bad-env", "Container c cannot start because Secret not-there does not exist.", []string{"event Failed ×6"}},
		{"Pod", "bad-image", "The registry has no image docker.io/percona/no-such-image:9.9, or gives it only after a login.",
			[]string{"insufficient_scope", "Tried 3 times", "No other pod here uses this image", "a pull secret for docker.io"}},
		{"Pod", "crasher-5644d874bb-tvg2d", "Container c starts and then fails with exit code 3.",
			[]string{"An error code of the program itself. It had run for 2 s", "Restarted 3 times", "The wait is 40 s now", `"previous": true`}},
		{"Pod", "oom", "Container c was killed for using more memory than its limit of 20 MiB.", []string{"Exit code 137, OOMKilled", "a higher memory limit"}},
		{"Pod", "probe-fails", "Container c runs, but its readiness probe fails: replication is not running.", []string{"event Unhealthy ×13", "It runs a shell command every 5 s", fixReady}},
		{"Pod", "wont-go", "It has stopped, but its finalizer example.com/keep-me still holds it.", []string{fixDelete, "Exit code 137"}},
		{"Pod", "fails-wkswh", "Container c failed with exit code 2.", []string{"often wrong options or a missing file"}},
		{"Job", "fails", "The Job gave up after 2 failed tries: container c failed with exit code 2.", []string{"fails-wkswh failed", "It may be tried again once"}},
		{"StatefulSet", "spread", "3 of 4 pods are ready. spread-3: it must not share a node with certain pods, and every node already runs one.", nil},
		{"Deployment", "crasher", "Its pod is not ready. crasher-5644d874bb-tvg2d: container c starts and then fails with exit code 3.", []string{`"container": "c"`}},
		{"PersistentVolumeClaim", "no-class", "It asks for storage class fast-ssd, which does not exist.", []string{"the claim is made again with class local-path", "claim-pending needs it"}},
		{"PersistentVolumeClaim", "waits", "It waits for a pod: its volume is made when one uses it.", nil},
		{"PersistentVolumeClaim", "d-spread-3", "It waits for spread-3 to get a node: its volume is made there.", []string{"another node joins the cluster"}},
		{"Service", "nobody", "It leads nowhere: no pod has the label app=nobody.", nil},
		{"Service", "probe-fails", "It leads nowhere: its only pod is not ready. probe-fails: container c runs, but its readiness probe fails: replication is not running.", nil},
		{"PodDisruptionBudget", "probe-fails", "", []string{"No pod it covers may be taken down now, because 1 is down already", "At least 1 of them must be up", "It holds up a drain of k3d-kpxc-s130-jaime-agent-1"}},
	} {
		y := whyFor(t, m, c.kind, b, c.name)
		whyExpect(t, c.name, y, c.lead, c.has...)
		if y.Healthy {
			t.Errorf("%s is called healthy", c.name)
		}
		if k8sReasonLine(m, y.UID) != y.Lead {
			t.Errorf("%s: the line is not the lead", c.name)
		}
	}
	whyExpect(t, "kpxc", whyFor(t, m, "PerconaXtraDBCluster", "default", "kpxc"),
		"It is initializing: pxc has 2 of 3 ready. kpxc-pxc-2: it is starting: the node pulls image percona/fluentbit:5.0.6-1.",
		"Status last written 7 s ago", "It has seen the last change to the settings", "percona-xtradb-cluster-operator")
	y := whyFor(t, m, "Pod", b, "spread-0")
	if !y.Healthy || k8sReasonLine(m, y.UID) != "" {
		t.Error("a ready pod is not healthy")
	}
	whyExpect(t, "spread-0", y, "Running and ready.", "1 warning from before it was ready", "Claim d-spread-0 is bound")
}

func TestK8sWhyDrained(t *testing.T) {
	m, _ := k8sFixture(t, "pxc-drained")
	node := "k3d-kpxc-s130-jaime-agent-0"
	whyExpect(t, "spread-0", whyFor(t, m, "Pod", "broken", "spread-0"),
		"It is Pending because its data lives on "+node+", which is cordoned.",
		"1 is cordoned and 2 cannot reach its volume", "Set by kubectl", "Claim d-spread-0 → volume pvc-", node+" is uncordoned. Nothing else works")
	whyExpect(t, "spread-3", whyFor(t, m, "Pod", "broken", "spread-3"),
		"No node can take it: 1 is cordoned and 2 already run a pod it must not share a node with.", node+" is uncordoned")
	whyExpect(t, "node", whyFor(t, m, "Node", "", node), "It is cordoned, and a drain of it cannot end: budget kpxc-pxc does not let kpxc-pxc-1 go.",
		"4 pods have left it", "spread-0 waits for this node", "It would take pods again if")
	whyExpect(t, "spread", whyFor(t, m, "StatefulSet", "broken", "spread"), "2 of 4 pods are ready. Not ready: spread-0 and spread-3.", "for spread-0: ")
	// The first probe of a start fails: that is not read as a failure.
	whyExpect(t, "pxc-2", whyFor(t, m, "Pod", "default", "kpxc-pxc-2"), "Container pxc is starting: its readiness probe has not passed yet.",
		"readiness-check.sh every 30 s", "Can't connect to MySQL server on '10.42.0.15:33062' (111)")
	whyExpect(t, "budget", whyFor(t, m, "PodDisruptionBudget", "default", "kpxc-pxc"), "", node+" is cordoned and still has one of its pods")
}

func TestK8sWhyComingUp(t *testing.T) {
	m, _ := k8sFixture(t, "pxc-coming-up")
	y := whyFor(t, m, "StatefulSet", "default", "kpxc-pxc")
	whyExpect(t, "kpxc-pxc", y, "1 of 3 pods are ready. kpxc-pxc-1: it is starting: the node pulls image percona/fluentbit:5.0.6-1.", "1 pod is not made yet")
	if strings.Contains(whyText(y), "new version") {
		t.Error("a first start is read as a rollout")
	}
	whyExpect(t, "kpxc", whyFor(t, m, "PerconaXtraDBCluster", "default", "kpxc"), "", "haproxy has 0 of 3 ready and pxc has 1 of 3 ready", "kpxc-haproxy-1")
}

// Every object of every fixture has a reading, no card with a problem goes without a sentence,
// a healthy cluster has nothing to explain, and no tone moves.
func TestK8sWhyEveryObject(t *testing.T) {
	for _, name := range []string{"pxc-broken", "pxc-drained", "pxc-coming-up", "psmdb-ready", "cnpg-ready", "pg-ready", "psmdb-stuck-initializing", "pxc-drain-blocked", "pxc-notready", "events-mount-pull", "kubeadm-notready-evicted"} {
		m, _ := k8sFixture(t, name)
		tones := map[string]string{}
		for _, o := range m.objects() {
			tones[o.UID] = o.Tone
		}
		board := k8sBuildBoard(m)
		for _, o := range board.Objects {
			if o.Tone != tones[o.UID] {
				t.Errorf("%s: %s changed tone", name, o.Name)
			}
			y := k8sWhyOf(m, o.UID)
			if y == nil || y.Lead == "" || y.Facts == nil {
				t.Fatalf("%s: %s %s has no reading", name, o.Kind, o.Name)
			}
			if o.Tone == toneBad && y.Healthy {
				t.Errorf("%s: %s %s is red and called healthy: %s", name, o.Kind, o.Name, y.Lead)
			}
			if !strings.HasSuffix(y.Lead, ".") || strings.Contains(y.Lead, "..") || strings.Contains(y.Lead, "  ") || strings.Contains(whyText(y), "—") {
				t.Errorf("%s: %s: %q", name, o.Name, y.Lead)
			}
			for _, f := range y.Facts {
				if f.Text == "" || f.Source == "" {
					t.Errorf("%s: %s: a fact without a source: %+v", name, o.Name, f)
				}
				if f.To != "" && m.item(f.To) == nil {
					t.Errorf("%s: %s: a fact leads to nothing: %+v", name, o.Name, f)
				}
			}
			reasons := 0
			for _, n := range board.Notes[o.UID] {
				if n.Kind == "reason" {
					reasons++
				}
			}
			if !y.Healthy != (reasons == 1) {
				t.Errorf("%s: %s %s has %d reasons", name, o.Kind, o.Name, reasons)
			}
			if strings.HasSuffix(name, "-ready") && len(board.Notes[o.UID]) > reasons && o.Name != "kcnpg-primary" {
				for _, n := range board.Notes[o.UID] {
					if n.Kind == "stuck" {
						t.Errorf("%s: %s %s is called stuck: %s", name, o.Kind, o.Name, n.Text)
					}
				}
			}
			if strings.HasSuffix(name, "-ready") && !y.Healthy && o.Name != "kcnpg-primary" {
				t.Errorf("%s: %s %s: %s", name, o.Kind, o.Name, y.Lead)
			}
		}
	}
}

// A sentence on a card must not change by the clock alone: the page would be told every time.
func TestK8sWhyLeadsStandStill(t *testing.T) {
	for _, name := range []string{"pxc-broken", "pxc-drained"} {
		a, _ := k8sFixture(t, name)
		b, _ := k8sFixture(t, name)
		b.At = b.At.Add(3 * time.Second)
		for _, o := range a.objects() {
			if x, y := k8sReasonLine(a, o.UID), k8sReasonLine(b, o.UID); x != y {
				t.Errorf("%s: %q became %q", o.Name, x, y)
			}
		}
	}
	m := &k8sMoment{}
	if k8sWhyOf(m, "nobody") != nil || k8sReasonLine(m, "nobody") != "" || len(k8sStuckNotes(m)) != 0 {
		t.Error("an empty moment")
	}
}

// ---------------------------------------------------------------- the scheduler's wordings

func TestK8sParseSched(t *testing.T) {
	type r struct {
		n         int
		kind, arg string
	}
	for _, c := range []struct {
		ver, msg    string
		free, total int
		want        []r
		pod         string
	}{
		{"1.28", "0/3 nodes are available: 1 node(s) were unschedulable, 2 Insufficient memory. preemption: 0/3 nodes are available: 1 Preemption is not helpful for scheduling, 2 No preemption victims found for incoming pod..", 0, 3,
			[]r{{1, schedCordoned, ""}, {2, schedResource, "memory"}}, ""},
		{"1.28", "0/4 nodes are available: 1 node(s) had untolerated taint {node-role.kubernetes.io/control-plane: }, 3 node(s) had volume node affinity conflict. preemption: 0/4 nodes are available: 4 Preemption is not helpful for scheduling..", 0, 4,
			[]r{{1, schedTaint, "node-role.kubernetes.io/control-plane"}, {3, schedVolume, ""}}, ""},
		{"1.23", "0/3 nodes are available: 1 node(s) had taint {dedicated: db}, that the pod didn't tolerate, 2 node(s) didn't match Pod's node affinity/selector.", 0, 3,
			[]r{{1, schedTaint, "dedicated=db"}, {2, schedLabels, ""}}, ""},
		{"1.30", "0/3 nodes are available: 1 node(s) had untolerated taint {node.kubernetes.io/unreachable: }, 2 node(s) didn't match pod anti-affinity rules. preemption: 0/3 nodes are available: 3 Preemption is not helpful for scheduling.", 0, 3,
			[]r{{1, schedNotReady, "node.kubernetes.io/unreachable"}, {2, schedAnti, ""}}, ""},
		{"1.31", "0/3 nodes are available: 3 node(s) didn't satisfy existing pods anti-affinity rules.", 0, 3, []r{{3, schedAnti, ""}}, ""},
		{"1.31", "0/3 nodes are available: 3 node(s) didn't match pod affinity rules.", 0, 3, []r{{3, schedNear, ""}}, ""},
		{"1.32", "0/6 nodes are available: 2 node(s) didn't match pod topology spread constraints, 1 Too many pods, 1 node(s) didn't have free ports for the requested pod ports, 1 node(s) exceed max volume count, 1 node(s) didn't find available persistent volumes to bind.", 0, 6,
			[]r{{2, schedSpread, ""}, {1, schedPods, ""}, {1, schedPorts, ""}, {1, schedVolMax, ""}, {1, schedNoVolume, ""}}, ""},
		{"1.33", "0/1 nodes are available: 1 Insufficient ephemeral-storage. no new claims to deallocate, preemption: 0/1 nodes are available: 1 No preemption victims found for incoming pod.", 0, 1, []r{{1, schedResource, "ephemeral-storage"}}, ""},
		{"1.35", "0/3 nodes are available: 3 node(s) had untolerated taint(s). preemption: 0/3 nodes are available: 3 Preemption is not helpful for scheduling.", 0, 3, []r{{3, schedTaint, ""}}, ""},
		{"1.37", "0/3 nodes are available: 1 node(s) were unschedulable, 2 node(s) didn't match PersistentVolume's node affinity. preemption: 0/3 nodes are available: 3 Preemption is not helpful for scheduling.", 0, 3,
			[]r{{1, schedCordoned, ""}, {2, schedVolume, ""}}, ""},
		{"1.37", "0/3 nodes are available: pod has unbound immediate PersistentVolumeClaims. not found", 0, 3, nil, "pod has unbound immediate PersistentVolumeClaims. not found"},
		{"1.28", `0/3 nodes are available: persistentvolumeclaim "data-0" not found. preemption: 0/3 nodes are available: 3 Preemption is not helpful for scheduling..`, 0, 3, nil, `persistentvolumeclaim "data-0" not found`},
		{"1.29", "0/2 nodes are available: 2 node(s) were made of glass.", 0, 2, []r{{2, schedOther, ""}}, ""},
		{"any", "no nodes available to schedule pods", 0, 0, nil, ""},
		{"any", "running PreBind plugin: timed out", 0, 0, nil, "running PreBind plugin: timed out"},
	} {
		s := k8sParseSched(c.msg)
		if s.Free != c.free || s.Total != c.total || s.Pod != c.pod || len(s.Reasons) != len(c.want) {
			t.Errorf("%s %q: %+v", c.ver, c.msg, s)
			continue
		}
		for i, w := range c.want {
			if g := s.Reasons[i]; g.N != w.n || g.Kind != w.kind || (w.arg != "" && g.Arg != w.arg) {
				t.Errorf("%s: reason %d is %+v, want %+v", c.ver, i, g, w)
			}
			if p := whySchedPhrase(s.Reasons[i]); !strings.HasPrefix(p, fmt.Sprint(w.n)) || strings.Contains(p, "%!") {
				t.Errorf("phrase %q", p)
			}
		}
	}
}

func TestK8sWhyUnplaced(t *testing.T) {
	big := `"containers":[{"name":"db","resources":{"requests":{"memory":"3Gi","cpu":"500m"}}}]`
	filler := whyPodDoc("filler", "", `"nodeName":"a","containers":[{"name":"x","resources":{"requests":{"memory":"6Gi"}}}]`, whyReadyPod)
	pending := func(name, spec, msg string) string {
		return whyPodDoc(name, "", spec, fmt.Sprintf(whyUnsched, whyJSON(msg)))
	}
	cases := []struct {
		name string
		docs []string
		lead string
		has  []string
	}{
		{"memory in use", []string{whyNodeDoc("a", "", "True", ""), filler, pending("p", big, "0/1 nodes are available: 1 Insufficient memory.")},
			"It asks for 3 GiB of memory, and no node has that much free.", []string{"2 GiB of memory free, 3 GiB of memory asked for", "at most 2 GiB of memory is free on one node", "pods leave a node and give back memory"}},
		{"taint", []string{whyNodeDoc("a", `"taints":[{"key":"dedicated","value":"db","effect":"NoSchedule"}]`, "True", ""), pending("p", whyOneCont, "0/1 nodes are available: 1 node(s) had untolerated taint(s).")},
			"No node can take it: 1 has a taint it does not tolerate.", []string{"It has the taint dedicated=db", "it tolerates the taint dedicated=db, or the taint is taken off"}},
		{"node away", []string{whyNodeDoc("a", `"taints":[{"key":"node.kubernetes.io/unreachable","effect":"NoSchedule"}]`, "Unknown", ""), pending("p", whyOneCont, "0/1 nodes are available: 1 node(s) had untolerated taint {node.kubernetes.io/unreachable: }.")},
			"No node can take it: the only node is not ready.", []string{"a is ready again"}},
		{"missing claim", []string{whyNodeDoc("a", "", "True", ""), pending("p", whyOneCont, `0/1 nodes are available: persistentvolumeclaim "data" not found.`)},
			"It cannot start because claim data does not exist.", []string{"a claim named data is made in namespace db"}},
		{"no node", []string{pending("p", whyOneCont, "no nodes available to schedule pods")}, "No node can take it: the cluster has none to offer.", nil},
		{"gate", []string{whyPodDoc("p", "", whyOneCont+`,"schedulingGates":[{"name":"example.com/quota"}]`, `"phase":"Pending","conditions":[{"type":"PodScheduled","status":"False","reason":"SchedulingGated","message":"Scheduling is blocked due to non-empty scheduling gates"}]`)},
			"It is held back on purpose by the scheduling gate example.com/quota.", nil},
		{"no scheduler", []string{whyPodDoc("p", "", whyOneCont+`,"schedulerName":"mine"`, `"phase":"Pending"`)}, "No scheduler has looked at it yet.", []string{"It asks for the scheduler mine"}},
		{"unknown words", []string{whyNodeDoc("a", "", "True", ""), pending("p", whyOneCont, "0/1 nodes are available: 1 node(s) were made of glass.")}, "No node can take it: 1 for another reason (were made of glass).", []string{"the scheduler may know more"}},
	}
	for _, c := range cases {
		whyExpect(t, c.name, whyFor(t, whyMoment(t, c.docs...), "Pod", "db", "p"), c.lead, c.has...)
	}
}

// The data is on a node that is gone, or full.
func TestK8sWhyVolumeHome(t *testing.T) {
	pv := func(node string) string {
		return `{"kind":"PersistentVolume","metadata":{"name":"pv1","uid":"pv1"},"spec":{"claimRef":{"namespace":"db","name":"data"},"nodeAffinity":{"required":{"nodeSelectorTerms":[{"matchExpressions":[{"key":"kubernetes.io/hostname","operator":"In","values":["` + node + `"]}]}]}}},"status":{"phase":"Bound"}}`
	}
	claim := `{"kind":"PersistentVolumeClaim","metadata":{"name":"data","namespace":"db","uid":"c1"},"spec":{"volumeName":"pv1"},"status":{"phase":"Bound"}}`
	pod := whyPodDoc("p", "", `"volumes":[{"name":"d","persistentVolumeClaim":{"claimName":"data"}}],"containers":[{"name":"db","resources":{"requests":{"memory":"3Gi"}}}]`,
		fmt.Sprintf(whyUnsched, whyJSON("0/2 nodes are available: 1 Insufficient memory, 1 node(s) had volume node affinity conflict.")))
	filler := whyPodDoc("filler", "", `"nodeName":"a","containers":[{"name":"x","resources":{"requests":{"memory":"6Gi"}}}]`, whyReadyPod)
	m := whyMoment(t, whyNodeDoc("a", "", "True", ""), whyNodeDoc("b", "", "True", ""), pv("a"), claim, pod, filler)
	whyExpect(t, "full", whyFor(t, m, "Pod", "db", "p"), "It is Pending because its data lives on a, which has too little free memory.", "a has 3 GiB of memory free. Nothing else works")
	m = whyMoment(t, whyNodeDoc("b", "", "True", ""), pv("a"), claim, pod)
	whyExpect(t, "gone", whyFor(t, m, "Pod", "db", "p"), "It is Pending because its data lives on a, which is no longer in the cluster.", "node a comes back")
	m = whyMoment(t, whyNodeDoc("a", `"unschedulable":true`, "Unknown", ""), whyNodeDoc("b", "", "True", ""), pv("a"), claim, pod)
	whyExpect(t, "away and cordoned", whyFor(t, m, "Pod", "db", "p"), "It is Pending because its data lives on a, which is cordoned.", "a is uncordoned and a is ready again")
}

// ---------------------------------------------------------------- pods with a node

func TestK8sWhyContainers(t *testing.T) {
	a := whyNodeDoc("a", "", "True", "")
	spec := `"nodeName":"a",` + whyOneCont
	waiting := func(restarts int, reason, msg, last string) string {
		return whyPodDoc("p", "", spec, fmt.Sprintf(whyWaitingAt, restarts, reason, whyJSON(msg), last))
	}
	died := func(code int, reason string) string {
		return fmt.Sprintf(`,"lastState":{"terminated":{"exitCode":%d,"reason":%q,"startedAt":%q,"finishedAt":%q}}`, code, reason, whyAt(70*time.Second), whyAt(time.Minute))
	}
	other := whyPodDoc("q", "", `"nodeName":"a",`+whyOneCont, whyReadyPod)
	pull := func(msg string) []string {
		return []string{a, waiting(0, "ImagePullBackOff", `Back-off pulling image "percona/db:1"`, ""), whyEvent("Pod", "p", "Failed", `Failed to pull image "percona/db:1": `+msg, 20*time.Second)}
	}
	const image = "percona/db:1"
	for _, c := range []struct {
		name string
		docs []string
		lead string
		has  []string
	}{
		{"back-off", []string{a, waiting(5, "CrashLoopBackOff", "back-off 2m40s restarting failed container=db pod=p_db(p-p)", died(1, "Error"))},
			"Container db starts and then fails with exit code 1.", []string{"The wait is 2 min now, so it starts again in about 1 min", "Restarted 5 times", "the program reported an error"[4:], `"previous": true`}},
		{"asked to stop", []string{a, waiting(2, "CrashLoopBackOff", "", died(143, "Error"))}, "Container db keeps being stopped: asked to stop (SIGTERM), and it stopped.", nil},
		{"killed", []string{a, waiting(2, "CrashLoopBackOff", "", died(137, "Error"))}, "", []string{"killed by force (SIGKILL)"}},
		{"segfault", []string{a, waiting(2, "CrashLoopBackOff", "", died(139, "Error"))}, "", []string{"SIGSEGV"}},
		{"no command", []string{a, waiting(2, "CrashLoopBackOff", "", died(127, "Error"))}, "Container db cannot run: the command was not found in the image.", nil},
		{"not executable", []string{a, waiting(2, "CrashLoopBackOff", "", died(126, "Error"))}, "Container db cannot run: the command was found but could not be run.", nil},
		{"ends well", []string{a, waiting(2, "CrashLoopBackOff", "", died(0, "Completed"))}, "Container db finishes and is started again: this pod is meant to keep running.", nil},
		{"node out of memory", []string{a, waiting(1, "CrashLoopBackOff", "", died(137, "OOMKilled"))}, "Container db was killed because its node ran out of memory.", []string{"It has no memory limit"}},
		{"liveness", []string{a, waiting(3, "CrashLoopBackOff", "", died(143, "Error")),
			whyEvent("Pod", "p", "Killing", "Container db failed liveness probe, will be restarted", time.Minute), whyEvent("Pod", "p", "Unhealthy", "Liveness probe failed: no answer on 3306", 65*time.Second)},
			"Container db is restarted again and again because its liveness probe fails.", []string{"no answer on 3306"}},
		{"missing key", []string{a, waiting(0, "CreateContainerConfigError", "couldn't find key root in Secret db/passwords", "")},
			"Container db cannot start because Secret passwords has no key root.", []string{"Secret passwords has a key root"}},
		{"missing ConfigMap", []string{a, waiting(0, "CreateContainerConfigError", `configmap "settings" not found`, "")}, "Container db cannot start because ConfigMap settings does not exist.", nil},
		{"the Secret is there now", []string{a, `{"kind":"Secret","metadata":{"name":"s","namespace":"db","uid":"s"},"type":"Opaque"}`, waiting(0, "CreateContainerConfigError", `secret "s" not found`, "")},
			"Container db waits for the node to try again: Secret s exists now.", nil},
		{"bad command", []string{a, waiting(0, "CreateContainerError", `failed to create containerd task: exec: "mysqldd": executable file not found in $PATH: unknown`, "")},
			"Container db cannot start: mysqldd could not be run (executable file not found in $PATH).", nil},

		{"tag", pull(`rpc error: code = NotFound desc = failed to resolve reference "docker.io/percona/db:1": docker.io/percona/db:1: not found`), "The registry has no image " + image + ".", []string{"event Failed ×4, 20 s ago"}},
		{"limit", pull("429 Too Many Requests - Server message: toomanyrequests: You have reached your pull rate limit."), "The registry docker.io does not give out image " + image + " for now: too many pulls from here.", nil},
		{"dns", pull("dial tcp: lookup registry-1.docker.io: no such host"), "The node cannot find registry docker.io by name.", nil},
		{"network", pull("dial tcp 1.2.3.4:443: i/o timeout"), "The node cannot reach registry docker.io.", nil},
		{"tls", pull("tls: failed to verify certificate: x509: certificate signed by unknown authority"), "The node does not trust the certificate of registry docker.io.", nil},
		{"platform", pull("no match for platform in manifest: not found"), "Image " + image + " is not made for this node's processor.", nil},
		{"login", pull("unauthorized: authentication required"), "The registry docker.io wants a login for image " + image + ".", nil},
		{"disk", pull("write /var/lib/x: no space left on device"), "The node has no disk space left for image " + image + ".", nil},
		{"never", []string{a, waiting(0, "ErrImageNeverPull", `Container image "percona/db:1" is not present with pull policy of Never`, "")}, "Image " + image + " is not on the node, and the pod may not pull it.", nil},
		{"another pod has it", append(pull("i/o timeout"), other), "", []string{"Pod q has the same image", "That pod is on the same node"}},

		{"attach", []string{a, waiting(0, "ContainerCreating", "", ""), whyEvent("Pod", "p", "FailedAttachVolume", `Multi-Attach error for volume "pv1" Volume is already used by pod(s) old-0`, 5*time.Second)},
			"It waits for its volume pv1, which is still attached to another node.", []string{"Used by old-0", "old-0 is gone and the volume is detached"}},
		{"attach fails", []string{a, waiting(0, "ContainerCreating", "", ""), whyEvent("Pod", "p", "FailedAttachVolume", `AttachVolume.Attach failed for volume "pv1" : rpc error: code = Internal desc = volume not found`, 5*time.Second)},
			"It cannot start because the node cannot attach its volume pv1: volume not found.", nil},
		{"mount is slow", []string{a, waiting(0, "ContainerCreating", "", ""), whyEvent("Pod", "p", "FailedMount", `Unable to attach or mount volumes: unmounted volumes=[data], unattached volumes=[data]: timed out waiting for the condition`, 5*time.Second)},
			"It waits for the node to mount its volume, which takes too long.", nil},
		{"key in a volume", []string{a, whyPodDoc("p", "", spec+`,"volumes":[{"name":"tls","secret":{"secretName":"certs"}}]`, fmt.Sprintf(whyWaitingAt, 0, "ContainerCreating", `""`, "")),
			whyEvent("Pod", "p", "FailedMount", `MountVolume.SetUp failed for volume "tls" : references non-existent secret key: ca.crt`, 5*time.Second)}, "It cannot start because Secret certs has no key ca.crt.", nil},
		{"network plugin", []string{a, waiting(0, "ContainerCreating", "", ""), whyEvent("Pod", "p", "FailedCreatePodSandBox", `Failed to create pod sandbox: rpc error: code = Unknown desc = plugin type="flannel" failed (add): open /run/flannel/subnet.env: no such file or directory`, 5*time.Second)},
			"It cannot start because the node could not give it a network: no such file or directory.", []string{"network plugin works on a"}},
		{"a mount that worked later", []string{a, waiting(0, "ContainerCreating", "", ""), whyEvent("Pod", "p", "FailedMount", `secret "x" not found`, time.Minute), whyEvent("Pod", "p", "Pulling", `Pulling image "percona/db:1"`, 10*time.Second)},
			"It is starting: the node pulls image " + image + ".", []string{"For 10 s"}},
		{"slow pull", []string{a, waiting(0, "ContainerCreating", "", ""), whyEvent("Pod", "p", "Pulling", `Pulling image "percona/db:1"`, 7*time.Minute)}, "It still waits for the node to pull image " + image + ".", nil},
		{"silent node", []string{a, waiting(0, "ContainerCreating", "", "")}, "It has not started yet, and the node gives no reason.", []string{"kubelet on a"}},
	} {
		y := whyFor(t, whyMoment(t, c.docs...), "Pod", "db", "p")
		whyExpect(t, c.name, y, c.lead, c.has...)
		if y.Healthy || (len(y.Raw) == 0 && c.name != "slow pull" && c.name != "silent node" && c.name != "a mount that worked later" && y.Log == nil) {
			t.Errorf("%s: the message it was read from is not kept", c.name)
		}
	}
}

func TestK8sWhyPodStates(t *testing.T) {
	a, away := whyNodeDoc("a", "", "True", ""), whyNodeDoc("a", `"taints":[{"key":"node.kubernetes.io/unreachable","effect":"NoExecute"}]`, "Unknown", "")
	spec := `"nodeName":"a",` + whyOneCont
	del := func(ago time.Duration, fin string) string {
		return fmt.Sprintf(`"deletionTimestamp":%q,"finalizers":[%s]`, whyAt(ago), fin)
	}
	gone := `"phase":"Failed","reason":"Evicted","message":"The node was low on resource: memory. Threshold quantity: 100Mi, available: 40Mi. Container db was using 900Mi, request is 0, has larger consumption of memory. "`
	init := `"nodeName":"a","initContainers":[{"name":"clone"}],` + whyOneCont
	probe := `"nodeName":"a","containers":[{"name":"db","readinessProbe":{"httpGet":{"path":"/ready","port":8080},"periodSeconds":5,"failureThreshold":3},"startupProbe":{"tcpSocket":{"port":3306},"periodSeconds":10,"failureThreshold":30}}]`
	running := func(started string, ago time.Duration) string {
		return fmt.Sprintf(`"phase":"Running","conditions":[{"type":"Ready","status":"False"}],"containerStatuses":[{"name":"db","ready":false,"started":%s,"state":{"running":{"startedAt":%q}}}]`, started, whyAt(ago))
	}
	for _, c := range []struct {
		name string
		docs []string
		lead string
		has  []string
	}{
		{"evicted", []string{a, whyPodDoc("p", "", spec, gone)}, "It was evicted because a ran low on memory.", []string{"Container db used 900Mi and had asked for 0", "It would not happen again if"}},
		{"refused", []string{a, whyPodDoc("p", "", spec, `"phase":"Failed","reason":"OutOfmemory","message":"Pod was rejected: Node didn't have enough resource: memory"`)}, "Node a refused it: too little free memory.", nil},
		{"shutdown", []string{a, whyPodDoc("p", "", spec, `"phase":"Failed","reason":"Terminated","message":"Pod was terminated in response to imminent node shutdown."`)}, "It was stopped because a shut down.", nil},
		{"node away", []string{away, whyPodDoc("p", "", spec+`,"tolerations":[{"key":"node.kubernetes.io/unreachable","operator":"Exists","effect":"NoExecute","tolerationSeconds":300}]`, whyReadyPod)}, "Its node a does not answer.", []string{"Kubelet stopped posting node status.", "node a is ready again", "Kubernetes deletes it when the node has been away for 5 min"}},
		{"node away, tolerated", []string{away, whyPodDoc("p", "", spec+`,"tolerations":[{"operator":"Exists"}]`, whyReadyPod)}, "Its node a does not answer.", []string{"It stays where it is"}},
		{"terminating on a lost node", []string{away, whyPodDoc("p", del(4*time.Minute, ""), spec, whyReadyPod)}, "It cannot finish because its node a is not ready, so nobody can say that it has stopped.", []string{"a is removed from the cluster"}},
		{"terminating on a node that is gone", []string{whyNodeDoc("b", "", "True", ""), whyPodDoc("p", del(4*time.Minute, ""), spec, whyReadyPod)}, "It cannot finish because its node a is no longer in the cluster.", nil},
		{"shutting down", []string{a, whyPodDoc("p", del(-20*time.Second, ""), spec, whyReadyPod)}, "It is shutting down, within the time it has for that.", []string{"20 s of them left"}},
		{"will not stop", []string{a, whyPodDoc("p", del(4*time.Minute, ""), spec, whyReadyPod)}, "It should have stopped by now, but container db still runs.", []string{"db still runs"}},
		{"counted by a Job", []string{a, whyPodDoc("p", del(time.Minute, `"batch.kubernetes.io/job-tracking"`), spec, `"phase":"Succeeded"`)}, "It has stopped, but its finalizer batch.kubernetes.io/job-tracking still holds it.", []string{"the Job controller counts"}},
		{"init container", []string{a, whyPodDoc("p", "", init, fmt.Sprintf(`"phase":"Pending","initContainerStatuses":[{"name":"clone","state":{"running":{"startedAt":%q}}}],"containerStatuses":[{"name":"db","state":{"waiting":{"reason":"PodInitializing"}}}]`, whyAt(time.Minute)))},
			"It is starting: init container clone runs first.", nil},
		{"init container fails", []string{a, whyPodDoc("p", "", init, `"phase":"Pending","initContainerStatuses":[{"name":"clone","restartCount":2,"state":{"waiting":{"reason":"CrashLoopBackOff"}},"lastState":{"terminated":{"exitCode":1}}}],"containerStatuses":[{"name":"db","state":{"waiting":{"reason":"PodInitializing"}}}]`)},
			"Init container clone starts and then fails with exit code 1.", []string{"The pod's other containers start only when it has finished."}},
		{"startup probe", []string{a, whyPodDoc("p", "", probe, running("false", 2*time.Minute)), whyEvent("Pod", "p", "Unhealthy", "Startup probe failed: dial tcp: connection refused", 5*time.Second)},
			"Container db is starting: its startup probe has not passed yet.", []string{"It connects to port 3306 every 10 s"}},
		{"readiness probe", []string{a, whyPodDoc("p", "", probe, running("true", 2*time.Minute)), whyEvent("Pod", "p", "Unhealthy", "Readiness probe failed: HTTP probe failed with statuscode: 503", 5*time.Second)},
			"Container db runs, but its readiness probe fails: HTTP probe failed with statuscode: 503.", []string{"It asks for /ready on port 8080 every 5 s"}},
		{"readiness gate", []string{a, whyPodDoc("p", "", spec+`,"readinessGates":[{"conditionType":"example.com/lb"}]`, strings.Replace(whyReadyPod, `"status":"True"`, `"status":"False"`, 1))},
			"Its containers are ready, but the readiness gate example.com/lb is not open yet.", nil},
		{"finished", []string{a, whyPodDoc("p", "", spec, `"phase":"Succeeded"`)}, "It ran to its end without an error.", nil},
	} {
		whyExpect(t, c.name, whyFor(t, whyMoment(t, c.docs...), "Pod", "db", "p"), c.lead, c.has...)
	}

	// What the database says belongs to it too.
	m := whyMoment(t, a, whyPodDoc("p", "", probe, running("true", 2*time.Minute)))
	m.DB = map[string]k8sDBReading{"p-p": {At: m.At.Add(-4 * time.Second), Role: "donor", Facts: map[string]string{"state": "Donor/Desynced"}}}
	whyExpect(t, "database", whyFor(t, m, "Pod", "db", "p"), "Container db runs, but its readiness probe has not passed.", "The database says: donor", "state: Donor/Desynced", "the database itself, 4 s ago")
}

// An attached volume names the pod that holds it, and that its node is away.
func TestK8sWhyVolumeHeld(t *testing.T) {
	vol := `"nodeName":%q,"volumes":[{"name":"d","persistentVolumeClaim":{"claimName":"data"}}],` + whyOneCont
	m := whyMoment(t, whyNodeDoc("a", "", "Unknown", ""), whyNodeDoc("b", "", "True", ""),
		`{"kind":"PersistentVolume","metadata":{"name":"pv1","uid":"pv1"},"spec":{"csi":{"driver":"rbd.csi.ceph.com"}},"status":{"phase":"Bound"}}`,
		`{"kind":"PersistentVolumeClaim","metadata":{"name":"data","namespace":"db","uid":"c1"},"spec":{"volumeName":"pv1"},"status":{"phase":"Bound"}}`,
		whyPodDoc("old", "", fmt.Sprintf(vol, "a"), whyReadyPod),
		whyPodDoc("new", "", fmt.Sprintf(vol, "b"), fmt.Sprintf(whyWaitingAt, 0, "ContainerCreating", `""`, "")),
		whyEvent("Pod", "new", "FailedAttachVolume", `Multi-Attach error for volume "pv1" Volume is already exclusively attached to one node and can't be attached to another`, time.Second))
	whyExpect(t, "held", whyFor(t, m, "Pod", "db", "new"), "It waits for the volume of claim data, which is still attached to another node.",
		"Pod old holds it", "On a, which is not ready, so the volume is not let go", "old is gone and the volume is detached from a")
	m.Events[0].Message = `MountVolume.MountDevice failed for volume "pv1" : rpc error`
	m.Events[0].Reason = "FailedMount"
	whyExpect(t, "driver", whyFor(t, m, "Pod", "db", "new"), "It cannot start because the node cannot mount the volume of claim data: rpc error.", "the storage driver rbd.csi.ceph.com works on b")
}

// ---------------------------------------------------------------- the rest of the table

func TestK8sWhyNodes(t *testing.T) {
	m := whyMoment(t, whyNodeDoc("a", "", "Unknown", ""), whyPodDoc("p", "", `"nodeName":"a",`+whyOneCont, whyReadyPod))
	whyExpect(t, "away", whyFor(t, m, "Node", "", "a"), "It has stopped answering: the cluster hears nothing from it any more.", "Kubelet stopped posting node status.", "node condition Ready, 7 min ago", "last heartbeat, 8 min ago", "1 pod is on it")
	low := `,{"type":"DiskPressure","status":"True","reason":"KubeletHasDiskPressure","message":"kubelet has disk pressure","lastTransitionTime":"` + whyAt(time.Minute) + `"}`
	m = whyMoment(t, whyNodeDoc("a", "", "True", low), whyPodDoc("p", "", `"nodeName":"a",`+whyOneCont, `"phase":"Failed","reason":"Evicted","message":"The node was low on resource: ephemeral-storage."`))
	whyExpect(t, "pressure", whyFor(t, m, "Node", "", "a"), "It runs low on disk space, so it takes no new pods and may stop some.", "1 pod has left it", "kubelet has disk pressure")
	whyExpect(t, "evicted", whyFor(t, m, "Pod", "db", "p"), "It was evicted because a ran low on local disk.")
}

func TestK8sWhyStorage(t *testing.T) {
	claim := func(spec, status string) string {
		return `{"kind":"PersistentVolumeClaim","metadata":{"name":"data","namespace":"db","uid":"c1","creationTimestamp":"` + whyAt(6*time.Minute) + `"},"spec":{"resources":{"requests":{"storage":"5Gi"}},` + spec + `},"status":{"phase":"` + status + `"}}`
	}
	class := `{"kind":"StorageClass","metadata":{"name":"fast","uid":"sc"},"provisioner":"rbd.csi.ceph.com","volumeBindingMode":"Immediate"}`
	for _, c := range []struct {
		name string
		docs []string
		lead string
		has  []string
	}{
		{"lost", []string{claim(`"volumeName":"pv9"`, "Lost")}, "Its volume pv9 is gone, and the data on it with it.", nil},
		{"no default", []string{class, claim(`"volumeMode":"Filesystem"`, "Pending"), whyEvent("PersistentVolumeClaim", "data", "FailedBinding", "no persistent volumes available for this claim and no storage class is set", time.Second)},
			"It names no storage class, and the cluster has no default one.", []string{"The cluster has fast", "the claim is made again with class fast"}},
		{"full", []string{class, claim(`"storageClassName":"fast"`, "Pending"), whyEvent("PersistentVolumeClaim", "data", "ProvisioningFailed", `failed to provision volume with StorageClass "fast": rpc error: code = ResourceExhausted desc = insufficient capacity`, time.Second)},
			"The storage has no room for the 5Gi it asks for.", []string{"insufficient capacity"}},
		{"being made", []string{class, claim(`"storageClassName":"fast"`, "Pending"), whyEvent("PersistentVolumeClaim", "data", "ExternalProvisioning", "Waiting for a volume to be created", time.Second)},
			"It waits for rbd.csi.ceph.com to make its volume.", nil},
		{"wrong class without an event", []string{class, claim(`"storageClassName":"slow"`, "Pending")}, "It asks for storage class slow, which does not exist.", nil},
	} {
		whyExpect(t, c.name, whyFor(t, whyMoment(t, c.docs...), "PersistentVolumeClaim", "db", "data"), c.lead, c.has...)
	}
	m := whyMoment(t, `{"kind":"PersistentVolume","metadata":{"name":"pv1","uid":"pv1"},"spec":{"persistentVolumeReclaimPolicy":"Retain","claimRef":{"namespace":"db","name":"old"}},"status":{"phase":"Released"}}`)
	whyExpect(t, "released", whyFor(t, m, "PersistentVolume", "", "pv1"), "Its claim db/old is gone, and the volume was kept with its data.", "its claimRef is taken out")
	// A claim that is deleted while a pod uses it.
	m = whyMoment(t, strings.Replace(claim(`"volumeName":"pv1"`, "Bound"), `"uid":"c1"`, `"uid":"c1","deletionTimestamp":"`+whyAt(time.Minute)+`","finalizers":["kubernetes.io/pvc-protection"]`, 1),
		whyPodDoc("p", "", `"nodeName":"a","volumes":[{"name":"d","persistentVolumeClaim":{"claimName":"data"}}],`+whyOneCont, whyReadyPod))
	whyExpect(t, "protected", whyFor(t, m, "PersistentVolumeClaim", "db", "data"), "It was deleted, but its finalizer kubernetes.io/pvc-protection still holds it.", "no pod uses the claim any more (p does now)")
}

func TestK8sWhyWorkloads(t *testing.T) {
	quota := `pods "web-1" is forbidden: exceeded quota: small, requested: pods=1, used: pods=2, limited: pods=2`
	set := `{"kind":"StatefulSet","metadata":{"name":"web","namespace":"db","uid":"w"},"spec":{"replicas":2},"status":{"replicas":1,"readyReplicas":1,"updatedReplicas":1}}`
	own := `"ownerReferences":[{"kind":"StatefulSet","name":"web","uid":"w"}]`
	m := whyMoment(t, set, whyPodDoc("web-0", own, whyOneCont, whyReadyPod), whyEvent("StatefulSet", "web", "FailedCreate", quota, 3*time.Second))
	whyExpect(t, "quota", whyFor(t, m, "StatefulSet", "db", "web"), "1 of 2 pods are ready. A pod could not be made, because the namespace's quota is used up.", "exceeded quota: small", "event FailedCreate ×4, 3 s ago", "the namespace's quota has room for it")
	dep := `{"kind":"Deployment","metadata":{"name":"web","namespace":"db","uid":"d"},"spec":{"replicas":2},"status":{"replicas":3,"readyReplicas":2,"updatedReplicas":1,"conditions":[{"type":"Progressing","status":"False","reason":"ProgressDeadlineExceeded","message":"ReplicaSet \"web-2\" has timed out progressing.","lastTransitionTime":"` + whyAt(20*time.Minute) + `"}]}}`
	m = whyMoment(t, dep)
	whyExpect(t, "rollout", whyFor(t, m, "Deployment", "db", "web"), "A rollout is under way: 1 of 2 pods has the new version.", "The rollout has stopped making progress.", "Progressing, 20 min ago")
	if n := k8sStuckNotes(m)["d"]; len(n) < 2 || n[0].Text != "Rollout timed out" {
		t.Errorf("notes %+v", n)
	}
	m = whyMoment(t, `{"kind":"Deployment","metadata":{"name":"web","namespace":"db","uid":"d"},"spec":{"replicas":0},"status":{}}`)
	if y := whyFor(t, m, "Deployment", "db", "web"); !y.Healthy || y.Lead != "It is scaled to 0, so it runs no pod." {
		t.Errorf("%+v", y)
	}
	job := func(status string) *k8sMoment {
		return whyMoment(t, `{"kind":"Job","metadata":{"name":"j","namespace":"db","uid":"j","creationTimestamp":"`+whyAt(4*time.Minute)+`"},"spec":{},"status":{`+status+`}}`)
	}
	whyExpect(t, "no pod", whyFor(t, job(""), "Job", "db", "j"), "The Job has no pod.")
	whyExpect(t, "late", whyFor(t, job(`"failed":1,"conditions":[{"type":"Failed","status":"True","reason":"DeadlineExceeded","message":"Job was active longer than specified deadline"}]`), "Job", "db", "j"), "The Job failed: it ran longer than it was allowed to.")
	whyExpect(t, "after a failure", whyFor(t, job(`"failed":1,"succeeded":1`), "Job", "db", "j"), "The Job finished, after 1 failed try.")
}

func TestK8sWhyServices(t *testing.T) {
	svc := func(spec string) string {
		return `{"kind":"Service","metadata":{"name":"s","namespace":"db","uid":"s"},"spec":{` + spec + `},"status":{}}`
	}
	near := whyPodDoc("p", `"labels":{"app":"db","role":"replica"}`, whyOneCont, whyReadyPod)
	m := whyMoment(t, svc(`"selector":{"app":"db","role":"primary"}`), near)
	whyExpect(t, "nearly", whyFor(t, m, "Service", "db", "s"), "It leads nowhere: no pod has the label role=primary.", "Pod p matches all but one label", "It has role=replica")
	m = whyMoment(t, svc(`"type":"LoadBalancer","selector":{"app":"db"}`), near)
	whyExpect(t, "outside", whyFor(t, m, "Service", "db", "s"), "It has no outside address yet: no load balancer gave it one.")
	m = whyMoment(t, svc(`"type":"ExternalName","externalName":"db.example.com"`))
	whyExpect(t, "name", whyFor(t, m, "Service", "db", "s"), "It is another name for db.example.com.")
	m = whyMoment(t, `{"kind":"PodDisruptionBudget","metadata":{"name":"b","namespace":"db","uid":"b"},"spec":{"minAvailable":"100%","selector":{"matchLabels":{"app":"db"}}},"status":{"currentHealthy":1,"desiredHealthy":1,"expectedPods":1,"disruptionsAllowed":0}}`,
		strings.Replace(near, `"spec":{`, `"spec":{"nodeName":"a",`, 1), whyNodeDoc("a", `"unschedulable":true`, "True", ""))
	whyExpect(t, "budget of one", whyFor(t, m, "PodDisruptionBudget", "db", "b"), "It never lets its only pod be taken down.", "At least 100% of them must be up", "a is cordoned and still has one of its pods")
}

func whyCluster(kind, meta, spec, status string) string {
	return fmt.Sprintf(`{"apiVersion":"pxc.percona.com/v1","kind":%q,"metadata":{"name":"c1","namespace":"db","uid":"c1"%s},"spec":{%s},"status":{%s}}`, kind, meta, spec, status)
}

func TestK8sWhyCustom(t *testing.T) {
	const kind = "PerconaXtraDBCluster"
	op := func(ready int) string {
		return fmt.Sprintf(`{"kind":"Deployment","metadata":{"name":"percona-xtradb-cluster-operator","namespace":"db","uid":"op"},"spec":{"replicas":1},"status":{"replicas":1,"updatedReplicas":1,"readyReplicas":%d}}`, ready)
	}
	short := `"state":"initializing","observedGeneration":%d,"pxc":{"ready":1,"size":3,"status":"initializing"}`
	written := func(status time.Duration, spec time.Duration) string {
		return fmt.Sprintf(`,"generation":7,"managedFields":[{"manager":"kubectl","operation":"Update","time":%q},{"manager":"percona-xtradb-cluster-operator","operation":"Update","subresource":"status","time":%q}]`, whyAt(spec), whyAt(status))
	}
	for _, c := range []struct {
		name string
		docs []string
		kind string
		lead string
		has  []string
	}{
		{"operator away", []string{op(0), whyCluster(kind, "", "", fmt.Sprintf(short, 1))}, kind, "Nobody looks after it: its operator percona-xtradb-cluster-operator is not running.", []string{"pxc: 1 of 3 ready", "the operator percona-xtradb-cluster-operator runs again"}},
		{"an error", []string{op(1), whyCluster(kind, "", "", `"state":"error","message":["Error: wrong storage name"],"pxc":{"ready":0,"size":3,"status":"error"}`)}, kind, "It reports an error: wrong storage name.", nil},
		{"paused", []string{op(1), whyCluster(kind, "", `"pause":true`, `"state":"paused"`)}, kind, "It is paused on purpose, so its database pods are stopped.", nil},
		{"not taken in", []string{op(1), whyCluster(kind, written(10*time.Minute, 3*time.Minute), "", `"state":"ready","observedGeneration":6,"pxc":{"ready":3,"size":3,"status":"ready"}`)}, kind,
			"Its operator has not taken in the last change to its settings yet.", []string{"It has seen change 6 of 7 to the settings", "Status last written 10 min ago", "managed fields, 3 min ago"}},
		{"no status", []string{op(1), `{"apiVersion":"pxc.percona.com/v1","kind":"PerconaXtraDBCluster","metadata":{"name":"c1","namespace":"db","uid":"c1"},"spec":{}}`}, kind, "Its operator has not written anything about it yet.", nil},
		{"ready", []string{op(1), whyCluster(kind, "", "", `"state":"ready","pxc":{"ready":3,"size":3,"status":"ready"}`)}, kind, "It is ready.", nil},
		{"failed backup", []string{whyCluster(kind+"Backup", "", "", `"state":"Failed","error":"bucket not found"`)}, kind + "Backup", "The backup failed: bucket not found.", nil},
		{"good backup", []string{whyCluster(kind+"Backup", "", "", `"state":"Succeeded"`)}, kind + "Backup", "The backup finished.", nil},
		{"condition", []string{whyCluster("Certificate", "", "", `"conditions":[{"type":"Ready","status":"False","reason":"DoesNotExist","message":"Issuing certificate as Secret does not exist"}]`)}, "Certificate", "It is not ready: issuing certificate as Secret does not exist.", nil},
		{"waits for its operator to go", []string{op(1), whyCluster(kind, `,"deletionTimestamp":"`+whyAt(time.Minute)+`","finalizers":["percona.com/delete-pxc-pods-in-order"]`, "", `"state":"stopping"`)}, kind,
			"It was deleted, but its finalizer percona.com/delete-pxc-pods-in-order still holds it.", []string{"the operator has stopped the database pods"}},
	} {
		whyExpect(t, c.name, whyFor(t, whyMoment(t, c.docs...), c.kind, "db", "c1"), c.lead, c.has...)
	}
	// Nested members, as the operators for MongoDB and PostgreSQL count them.
	parts := whyParts(map[string]any{"replsets": map[string]any{"rs0": map[string]any{"ready": 2.0, "size": 3.0}}, "postgres": map[string]any{"instances": []any{map[string]any{"name": "00", "ready": 1.0, "size": 1.0}}}, "size": 4.0})
	if len(parts) != 2 || parts[1].name != "rs0" || !parts[1].short() || parts[0].short() {
		t.Errorf("parts %+v", parts)
	}
}

// ---------------------------------------------------------------- stuck

func TestK8sStuckNotes(t *testing.T) {
	stuck := func(m *k8sMoment, uid string) string {
		for _, n := range k8sStuckNotes(m)[uid] {
			if n.Kind == "stuck" {
				return n.Text
			}
		}
		return ""
	}
	want := func(name string, m *k8sMoment, uid, text string) {
		t.Helper()
		if got := stuck(m, uid); got != text {
			t.Errorf("%s: %q, want %q", name, got, text)
		}
	}
	unplaced := whyPodDoc("p", "", whyOneCont, fmt.Sprintf(whyUnsched, whyJSON("0/1 nodes are available: 1 Insufficient memory.")))
	m := whyMoment(t, unplaced)
	want("pending", m, "p-p", "Pending for 8 min")
	m = whyMoment(t, unplaced)
	m.At = m.At.Add(-4 * time.Minute)
	want("pending, but not long", m, "p-p", "")
	want("creating", whyMoment(t, whyPodDoc("p", "", `"nodeName":"a",`+whyOneCont, fmt.Sprintf(whyWaitingAt, 0, "ContainerCreating", `""`, ""))), "p-p", "Starting for 8 min")
	want("terminating", whyMoment(t, whyPodDoc("p", `"deletionTimestamp":"`+whyAt(3*time.Minute)+`"`, whyOneCont, whyReadyPod)), "p-p", "Terminating for 3 min")
	long := func(asked, grace time.Duration) string {
		return whyPodDoc("p", fmt.Sprintf(`"deletionTimestamp":%q,"deletionGracePeriodSeconds":%d`, whyAt(asked-grace), int(grace.Seconds())), whyOneCont, whyReadyPod)
	}
	want("half an hour to stop, asked 6 min ago", whyMoment(t, long(6*time.Minute, 30*time.Minute)), "p-p", "Terminating for 6 min")
	want("half an hour to stop, asked 3 min ago", whyMoment(t, long(3*time.Minute, 30*time.Minute)), "p-p", "")
	want("within its grace period", whyMoment(t, whyPodDoc("p", `"deletionTimestamp":"`+whyAt(-3*time.Minute)+`"`, whyOneCont, whyReadyPod)), "p-p", "")
	want("job", whyMoment(t, `{"kind":"Job","metadata":{"name":"j","namespace":"db","uid":"j","creationTimestamp":"`+whyAt(4*time.Minute)+`"},"spec":{},"status":{}}`), "j", "No pod for 4 min")
	claim := `{"kind":"PersistentVolumeClaim","metadata":{"name":"data","namespace":"db","uid":"c1","creationTimestamp":"` + whyAt(6*time.Minute) + `"},"spec":{},"status":{"phase":"Pending"}}`
	want("claim", whyMoment(t, claim), "c1", "Pending for 6 min")
	want("a claim that waits for a pod", whyMoment(t, claim, whyEvent("PersistentVolumeClaim", "data", "WaitForFirstConsumer", "waiting for first consumer", time.Second)), "c1", "")

	set := `{"kind":"StatefulSet","metadata":{"name":"web","namespace":"db","uid":"w","creationTimestamp":"` + whyAt(time.Hour) + `"},"spec":{"replicas":2},"status":{"replicas":2,"readyReplicas":1,"updatedReplicas":2}}`
	m = whyMoment(t, set)
	want("rollout", m, "w", "No progress for 1 h")
	m.Recent = []k8sEntry{{T: m.At.Add(-time.Minute).UnixMilli(), Op: jMod, UID: "w"}}
	want("a rollout that moves", m, "w", "")

	mf := func(status, spec time.Duration) string {
		return fmt.Sprintf(`,"generation":2,"managedFields":[{"manager":"kubectl","time":%q},{"manager":"op","subresource":"status","time":%q}]`, whyAt(spec), whyAt(status))
	}
	body := `"state":"initializing","observedGeneration":2,"pxc":{"ready":1,"size":3}`
	m = whyMoment(t, whyCluster("PerconaXtraDBCluster", mf(4*time.Minute, time.Hour), "", body))
	want("4 min is not long without knowing the usual", m, "c1", "")
	for i := 10; i >= 4; i-- { // it used to write once a minute... every 20 s
		m.Recent = append(m.Recent, k8sEntry{T: m.At.Add(-4*time.Minute - time.Duration(i-4)*20*time.Second).UnixMilli(), Op: jMod, UID: "c1"})
	}
	want("4 min is 12 of its usual intervals", m, "c1", "Status not written for 4 min")
	want("11 min", whyMoment(t, whyCluster("PerconaXtraDBCluster", mf(11*time.Minute, time.Hour), "", body)), "c1", "Status not written for 11 min")
	want("a ready cluster needs no writing", whyMoment(t, whyCluster("PerconaXtraDBCluster", mf(time.Hour, time.Hour), "", `"state":"ready","observedGeneration":2`)), "c1", "")
	want("a change nobody took in", whyMoment(t, whyCluster("PerconaXtraDBCluster", mf(time.Hour, 3*time.Minute), "", `"state":"ready","observedGeneration":1`)), "c1", "Last change not taken in for 3 min")
	if len(k8sStuckNotes(whyMoment(t, unplaced))["p-p"]) != 2 {
		t.Error("a stuck pod has its note and its reason")
	}
}

// ---------------------------------------------------------------- the endpoint

func TestK8sWhyEndpoint(t *testing.T) {
	app, cookie := ftdcAuthed(t)
	src := url.QueryEscape("upload:" + k3dUploadFixture(t, app, cookie))
	get := func(h http.HandlerFunc, path string, with bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		if with {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h(w, r)
		return w
	}
	var b k8sBoard
	if w := get(app.handleK8sBoard, "/api/k8sstates/board?src="+src, true); json.Unmarshal(w.Body.Bytes(), &b) != nil || len(b.Objects) == 0 {
		t.Fatalf("board %d %s", w.Code, w.Body.String())
	}
	for _, o := range b.Objects {
		w := get(app.handleK8sWhy, "/api/k8sstates/why?src="+src+"&uid="+url.QueryEscape(o.UID), true)
		var y k8sWhy
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &y) != nil || y.UID != o.UID || y.Lead == "" {
			t.Errorf("%s: %d %s", o.Name, w.Code, w.Body.String())
		}
	}
	for path, code := range map[string]int{"src=" + src + "&uid=nobody": 404, "src=" + src: 400, "uid=x": 400, "src=dump:99&uid=x": 404} {
		if w := get(app.handleK8sWhy, "/api/k8sstates/why?"+path, true); w.Code != code {
			t.Errorf("%s: %d, want %d", path, w.Code, code)
		}
	}
	if w := get(app.handleK8sWhy, "/api/k8sstates/why?src="+src+"&uid=x", false); w.Code != http.StatusUnauthorized {
		t.Errorf("without a login: %d", w.Code)
	}
}

// A board is built several times a second while a cluster changes.
func BenchmarkK8sWhyNotes(b *testing.B) {
	t := &testing.T{}
	m, _ := k8sFixture(t, "pxc-broken")
	m.objects()
	m.graph()
	for i := 0; i < b.N; i++ {
		k8sStuckNotes(m)
	}
}

// ---------------------------------------------------------------- what the lab showed

func TestK8sWhyLab(t *testing.T) {
	open := func(name string) *k8sMoment { m, _ := k8sFixture(t, name); return m }
	agent := "k3d-kpxc-s130-jaime-agent-0"

	m := open("pxc-notready") // the operator had not noticed
	whyExpect(t, "a cluster that still says ready", whyFor(t, m, "PerconaXtraDBCluster", "default", "kpxc"),
		"It still says ready, but 2 of its 6 pods are not. kpxc-pxc-1 and kpxc-pxc-2, for the same reason: their node "+agent+" does not answer.", "node "+agent+" is ready again")
	if s := whyText(whyFor(t, m, "PerconaXtraDBCluster", "default", "kpxc")); strings.Contains(s, "invalid connection") {
		t.Error("an error the cluster got over is still told")
	}
	whyExpect(t, "a pod of a StatefulSet there", whyFor(t, m, "Pod", "default", "kpxc-pxc-1"), "Its node "+agent+" does not answer.", "so in 4 min", "A StatefulSet makes the new one only when this one is gone")
	whyExpect(t, "a pod of a DaemonSet there", whyFor(t, m, "Pod", "metallb-system", "speaker-wxzjb"), "", "It stays where it is")
	whyExpect(t, "the node", whyFor(t, m, "Node", "", agent), "It has stopped answering: the cluster hears nothing from it any more.")
	whyExpect(t, "a slice", whyFor(t, m, "EndpointSlice", "default", "kpxc-pxc-xkq7s"), "", "2 of its 3 addresses are not ready, so Service kpxc-pxc sends nothing there")
	whyExpect(t, "a restarted pod", whyFor(t, m, "Pod", "kube-system", "metrics-server-7ff696777f-dj296"), "", "Running and ready. Restarted 3 times, last 23 min ago: killed by force", "Up for ", "keeps the card amber", `"previous": true`)
	notes := k8sStuckNotes(m)
	for _, name := range []string{"kpxc-pxc-1", "speaker-wxzjb"} {
		found := false
		for uid, ns := range notes {
			found = found || (m.item(uid).Metadata.Name == name && m.item(uid).Kind == "Pod" && len(ns) > 0)
		}
		if !found {
			t.Errorf("the green card of %s has no word about its node", name)
		}
	}

	m = open("pxc-drain-blocked")
	whyExpect(t, "a drain that cannot end", whyFor(t, m, "Node", "", agent), "It is cordoned, and a drain of it cannot end: budget kpxc-pxc does not let kpxc-pxc-1 go.",
		"kpxc-pxc-2 is the pod that is down, and it can only start on this node", "The drain would end if")
	whyExpect(t, "its budget", whyFor(t, m, "PodDisruptionBudget", "default", "kpxc-pxc"), "", "and for ever: kpxc-pxc-2")

	m = open("psmdb-stuck-initializing")
	whyExpect(t, "initializing for nothing", whyFor(t, m, "PerconaServerMongoDB", "default", "kpsmdb"), "It says initializing, though all its 3 pods are ready.",
		"2 claims are left of members that were removed", "admin.pbmAgents", `"container": "percona-server-mongodb-operator"`)
	m.At = m.At.Add(6 * time.Minute)
	if n := k8sStuckNotes(m)[k8sUID(m.find("PerconaServerMongoDB", "default", "kpsmdb"))]; len(n) != 2 || n[0].Text != "Not settled for 6 min" {
		t.Errorf("notes %+v", n)
	}
	whyExpect(t, "a claim nobody uses", whyFor(t, m, "PersistentVolumeClaim", "default", "mongod-data-kpsmdb-rs0-4"), "It is bound to its volume.", "StatefulSet kpsmdb-rs0 no longer has")

	m = open("pg-ready") // amber for a feature that is off
	whyExpect(t, "no state word", whyFor(t, m, "PostgresCluster", "default", "kpg"), "All its parts are ready.", "The card is amber for one line of its status", "pg_tde is disabled")

	m = open("kubeadm-notready-evicted")
	pod := whyFor(t, m, "Pod", "calico-system", "calico-typha-594fc6c896-5b75m")
	whyExpect(t, "told to go on a lost node", pod, "It cannot finish because its node kube03 is not ready, so nobody can say that it has stopped.",
		"Kubernetes deleted it because its node was away for too long", "less its grace period, 4 s ago")
	if strings.Contains(whyText(pod), "of them left") {
		t.Error("a node that is away is said to kill its containers in time")
	}
	whyExpect(t, "its node", whyFor(t, m, "Node", "", "kube03"), "", "7 pods were told to go")

	m = open("events-mount-pull")
	for name, lead := range map[string]string{
		"evict-me":           "It was evicted because its scratch volume v grew over its limit of 5Mi.",
		"img-wrong-registry": "The node cannot find registry registry.does-not-exist.example by name.",
		"img-refused":        "The node cannot reach registry 127.0.0.1:5999.",
		"img-no-tag":         "The registry has no image docker.io/library/busybox:no-such-tag.",
		"img-no-access":      "The registry ghcr.io wants a login for image ghcr.io/percona-lab-private/none:1.",
		"img-bad-name":       "Percona/PXC:8.4 is not a valid image name.",
		"img-never":          "Image docker.io/library/alpine:3.1 is not on the node, and the pod may not pull it.",
		"no-command":         "Container c cannot start: /no/such/binary could not be run (no such file or directory).",
		"live-fails":         "Container c is restarted again and again because its startup probe fails.",
		"vol-configmap":      "It cannot start because ConfigMap not-there does not exist.",
		"vol-hostpath":       `It cannot start because the node cannot mount its volume v: path "/no/such/dir" does not exist.`,
		"vol-nfs":            "It cannot start because the node cannot mount its volume v: connection refused.",
		"vol-csi":            "It waits for the node to attach the volume of claim csi, which takes too long.",
	} {
		whyExpect(t, name, whyFor(t, m, "Pod", "evt", name), lead)
	}
}

// Asked for a larger volume, most operators say nothing when the storage cannot grow one.
func TestK8sWhyResizeRefused(t *testing.T) {
	doc := func(want string, changed time.Duration, expand bool) *k8sMoment {
		return whyMoment(t,
			whyCluster("PerconaXtraDBCluster", fmt.Sprintf(`,"generation":2,"managedFields":[{"manager":"kubectl","time":%q}]`, whyAt(changed)),
				`"pxc":{"volumeSpec":{"persistentVolumeClaim":{"resources":{"requests":{"storage":"`+want+`"}}}}}`, `"state":"ready","observedGeneration":2,"pxc":{"ready":1,"size":1,"status":"ready"}`),
			`{"apiVersion":"apps/v1","kind":"StatefulSet","metadata":{"name":"c1-pxc","namespace":"db","uid":"set","ownerReferences":[{"kind":"PerconaXtraDBCluster","name":"c1","uid":"c1"}]},"spec":{"replicas":1},"status":{"replicas":1,"readyReplicas":1}}`,
			whyPodDoc("c1-pxc-0", `"ownerReferences":[{"kind":"StatefulSet","name":"c1-pxc","uid":"set"}]`, `"volumes":[{"name":"d","persistentVolumeClaim":{"claimName":"datadir-c1-pxc-0"}}],`+whyOneCont, whyReadyPod),
			`{"kind":"PersistentVolumeClaim","metadata":{"name":"datadir-c1-pxc-0","namespace":"db","uid":"pvc"},"spec":{"storageClassName":"local-path","volumeName":"pv","resources":{"requests":{"storage":"6G"}}},"status":{"phase":"Bound","capacity":{"storage":"6G"}}}`,
			fmt.Sprintf(`{"apiVersion":"storage.k8s.io/v1","kind":"StorageClass","metadata":{"name":"local-path","uid":"sc"},"provisioner":"rancher.io/local-path","allowVolumeExpansion":%v}`, expand))
	}
	whyExpect(t, "refused", whyFor(t, doc("7G", time.Hour, false), "PerconaXtraDBCluster", "db", "c1"),
		"It is asked for volumes of 7G, but they stay at 6G: storage class local-path cannot grow a volume.", "Claim datadir-c1-pxc-0 still asks for 6G")
	whyExpect(t, "not done", whyFor(t, doc("7G", time.Hour, true), "PerconaXtraDBCluster", "db", "c1"), "It is asked for volumes of 7G, but they stay at 6G.")
	whyExpect(t, "just asked", whyFor(t, doc("7G", time.Minute, false), "PerconaXtraDBCluster", "db", "c1"), "It is ready.")
	whyExpect(t, "nothing asked", whyFor(t, doc("6G", time.Hour, false), "PerconaXtraDBCluster", "db", "c1"), "It is ready.")

	for spec, want := range map[string]map[string]string{
		`{"replsets":[{"name":"rs0","volumeSpec":{"persistentVolumeClaim":{"resources":{"requests":{"storage":"4Gi"}}}}}]}`: {"rs0": "4Gi"},
		`{"instances":[{"name":"instance1","dataVolumeClaimSpec":{"resources":{"requests":{"storage":"2Gi"}}}}]}`:           {"instance1": "2Gi"},
		`{"instances":3,"storage":{"size":"1Gi"}}`: {"": "1Gi"},
	} {
		var m map[string]any
		json.Unmarshal([]byte(spec), &m)
		if got := whySizes(m); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: %v", spec, got)
		}
	}
	m := whyMoment(t, `{"kind":"PersistentVolumeClaim","metadata":{"name":"c","namespace":"db","uid":"c"},"spec":{"volumeName":"pv","resources":{"requests":{"storage":"2Gi"}}},"status":{"phase":"Bound","capacity":{"storage":"1Gi"}}}`,
		whyEvent("PersistentVolumeClaim", "c", "VolumeResizeFailed", "resize volume failed: no space", time.Second))
	whyExpect(t, "a claim that waits to grow", whyFor(t, m, "PersistentVolumeClaim", "db", "c"), "It is bound, and waits to grow from 1Gi to 2Gi.", "no space")
}

func TestK8sWhyBackupsAndRestores(t *testing.T) {
	const kind = "PerconaXtraDBCluster"
	busy := whyCluster(kind, "", "", `"state":"initializing","pxc":{"ready":1,"size":3}`)
	backup := `{"apiVersion":"pxc.percona.com/v1","kind":"PerconaXtraDBClusterBackup","metadata":{"name":"b","namespace":"db","uid":"b","creationTimestamp":"` + whyAt(3*time.Minute) + `"},"spec":{"pxcCluster":"c1"}%s}`
	m := whyMoment(t, busy, fmt.Sprintf(backup, ""))
	whyExpect(t, "refused in silence", whyFor(t, m, kind+"Backup", "db", "b"), "The backup waits: its cluster c1 is not ready.", "An operator starts a backup only on a cluster that is well.", "c1 is ready")
	m = whyMoment(t, busy, fmt.Sprintf(backup, `,"status":{"state":"Running"}`),
		`{"apiVersion":"batch/v1","kind":"Job","metadata":{"name":"xb-b","namespace":"db","uid":"j","ownerReferences":[{"kind":"PerconaXtraDBClusterBackup","name":"b","uid":"b"}]},"spec":{"suspend":true},"status":{}}`)
	whyExpect(t, "suspended", whyFor(t, m, "Job", "db", "xb-b"), "The Job is suspended, so it runs no pod.", "suspends a backup while its cluster is not well", "c1 is ready again")
	m = whyMoment(t, whyCluster(kind, "", `"pause":true`, `"state":"paused"`),
		`{"apiVersion":"pxc.percona.com/v1","kind":"PerconaXtraDBClusterRestore","metadata":{"name":"r","namespace":"db","uid":"r"},"spec":{"pxcCluster":"c1"},"status":{"state":"Restoring"}}`)
	whyExpect(t, "paused for a restore", whyFor(t, m, kind, "db", "c1"), "It is paused for the restore r, so its database pods are stopped.")
	m = whyMoment(t, `{"apiVersion":"postgresql.cnpg.io/v1","kind":"Cluster","metadata":{"name":"pg","namespace":"db","uid":"pg"},"spec":{"instances":3},"status":{"phase":"Failing over","phaseReason":"Failing over from pg-1 to pg-2","instances":3,"readyInstances":3}}`)
	whyExpect(t, "a failover", whyFor(t, m, "Cluster", "db", "pg"), "Failing over: failing over from pg-1 to pg-2.")
}

func TestK8sWhyKinds(t *testing.T) {
	cm := func(kind, name, spec, status string) string {
		return fmt.Sprintf(`{"apiVersion":"cert-manager.io/v1","kind":%q,"metadata":{"name":%q,"namespace":"db","uid":%q},"spec":{%s},"status":{%s}}`, kind, name, "u-"+name, spec, status)
	}
	badCA := cm("Issuer", "ca", `"ca":{"secretName":"root"}`, `"conditions":[{"type":"Ready","status":"False","reason":"ErrGetKeyPair","message":"Error getting keypair for CA issuer: secrets \"root\" not found"}]`)
	cert := cm("Certificate", "tls", `"issuerRef":{"name":"ca"}`, `"conditions":[{"type":"Ready","status":"False","reason":"DoesNotExist","message":"Issuing certificate as Secret does not exist"},{"type":"Issuing","status":"True"}]`)
	m := whyMoment(t, badCA, cert)
	whyExpect(t, "issuer", whyFor(t, m, "Issuer", "db", "ca"), "It cannot sign, because Secret root with its authority does not exist.")
	whyExpect(t, "certificate", whyFor(t, m, "Certificate", "db", "tls"), "The certificate is being issued: its issuer ca is not ready: it cannot sign, because Secret root with its authority does not exist.")
	m = whyMoment(t, cm("Certificate", "tls", `"issuerRef":{"name":"ca"}`, `"notAfter":"2026-12-27T12:00:00Z","conditions":[{"type":"Ready","status":"True"}]`))
	whyExpect(t, "valid certificate", whyFor(t, m, "Certificate", "db", "tls"), "The certificate is there and valid.", "valid for 5 days more")
	m = whyMoment(t, cm("CertificateRequest", "r", "", `"conditions":[{"type":"Ready","status":"False","reason":"Failed","message":"order is invalid"}]`))
	whyExpect(t, "request", whyFor(t, m, "CertificateRequest", "db", "r"), "Signing failed: order is invalid.")

	hpa := func(status string) *k8sMoment {
		return whyMoment(t, `{"apiVersion":"autoscaling/v2","kind":"HorizontalPodAutoscaler","metadata":{"name":"h","namespace":"db","uid":"h"},"spec":{"maxReplicas":4,"scaleTargetRef":{"kind":"Deployment","name":"web"}},"status":{`+status+`}}`)
	}
	whyExpect(t, "no metrics", whyFor(t, hpa(`"currentReplicas":1,"desiredReplicas":0,"conditions":[{"type":"ScalingActive","status":"False","reason":"FailedGetResourceMetric","message":"the HPA was unable to compute the replica count: unable to fetch metrics from resource metrics API"}]`), "HorizontalPodAutoscaler", "db", "h"),
		"It does not scale, because it cannot read how busy the pods of web are.", "the metrics server runs and answers")
	whyExpect(t, "at its maximum", whyFor(t, hpa(`"currentReplicas":4,"desiredReplicas":4,"conditions":[{"type":"ScalingLimited","status":"True","reason":"TooManyReplicas","message":"the desired replica count is more than the maximum replica count"}]`), "HorizontalPodAutoscaler", "db", "h"), "It wants more pods than its maximum of 4.")

	m = whyMoment(t, `{"apiVersion":"networking.k8s.io/v1","kind":"Ingress","metadata":{"name":"i","namespace":"db","uid":"i"},"spec":{"rules":[{"http":{"paths":[{"backend":{"service":{"name":"web"}}}]}}]}}`)
	whyExpect(t, "ingress", whyFor(t, m, "Ingress", "db", "i"), "It sends traffic to Service web, which does not exist.")
	m = whyMoment(t, `{"apiVersion":"snapshot.storage.k8s.io/v1","kind":"VolumeSnapshot","metadata":{"name":"s","namespace":"db","uid":"s"},"spec":{"source":{"persistentVolumeClaimName":"d"}},"status":{"error":{"message":"driver not found","time":"`+whyAt(time.Minute)+`"}}}`)
	whyExpect(t, "snapshot", whyFor(t, m, "VolumeSnapshot", "db", "s"), "It could not be taken: driver not found.", "status.error, 60 s ago")
	m = whyMoment(t, `{"apiVersion":"discovery.k8s.io/v1","kind":"EndpointSlice","metadata":{"name":"e","namespace":"db","uid":"e","labels":{"kubernetes.io/service-name":"web"}},"endpoints":[{"addresses":["10.0.0.9"],"conditions":{"ready":false}},{"addresses":["10.0.0.8"],"conditions":{"ready":true}}]}`)
	whyExpect(t, "bare addresses", whyFor(t, m, "EndpointSlice", "db", "e"), "1 of its 2 addresses is not ready, so Service web sends nothing there.", "10.0.0.9 is not ready")
}

// The same faults on three versions of Kubernetes, each with its own wording, read the same.
func TestK8sWhyAcrossVersions(t *testing.T) {
	lead := func(m *k8sMoment, kind, name string) string {
		for _, it := range m.ofKind(kind) {
			if it.Metadata.Namespace == "broken" && (it.Metadata.Name == name || strings.HasSuffix(name, "-") && strings.HasPrefix(it.Metadata.Name, name)) {
				return strings.ReplaceAll(k8sWhyOf(m, k8sUID(it)).Lead, it.Metadata.Name, name)
			}
		}
		return "no " + kind + " " + name
	}
	want, _ := k8sFixture(t, "pxc-broken")
	for _, version := range []string{"1.33", "1.35"} {
		m, _ := k8sFixture(t, "k8s-"+version+"-broken")
		for _, x := range []struct{ kind, name, has string }{
			{"Pod", "bad-env", "Secret not-there does not exist"}, {"Pod", "bad-image", "The registry has no image"},
			{"Pod", "claim-pending", "fast-ssd, which does not exist"}, {"Pod", "crasher-", "exit code 3"}, {"Pod", "fails-", "exit code 2"},
			{"Pod", "no-secret", "Secret not-there does not exist"}, {"Pod", "oom", "more memory than its limit"},
			{"Pod", "probe-fails", "replication is not running"}, {"Pod", "spread-3", "must not share a node"},
			{"Pod", "too-big", "200 CPU and 900 GiB"}, {"Pod", "wont-go", "finalizer example.com/keep-me"}, {"Pod", "wrong-node", "label disk=ssd"},
			{"PersistentVolumeClaim", "no-class", "does not exist"}, {"PersistentVolumeClaim", "waits", "waits for a pod"},
			{"PersistentVolumeClaim", "d-spread-3", "waits for spread-3"}, {"Job", "fails", "gave up after 2 failed tries"},
			{"PodDisruptionBudget", "probe-fails", "1 is down already"},
		} {
			a, b := lead(want, x.kind, x.name), lead(m, x.kind, x.name)
			if a != b || !strings.Contains(b, x.has) {
				t.Errorf("%s: %s %s\n 1.37 %s\n here %s", version, x.kind, x.name, a, b)
			}
		}
	}
}
