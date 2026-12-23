package main

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The MongoDB operator of the lab, 1.23.1, under the debugger since its deploy, and the ReplicaSet
// of its release build.
func opdTestDeploy(t *testing.T) (debug, releaseRS []byte) {
	t.Helper()
	debug, err := os.ReadFile("testdata/opd/dep-psmdb-deploy-debug.json")
	if err != nil {
		t.Fatal(err)
	}
	releaseRS, err = os.ReadFile("testdata/opd/dep-psmdb-rs-release.json")
	if err != nil {
		t.Fatal(err)
	}
	return debug, releaseRS
}

func opdTestList(items ...[]byte) []byte {
	var raw []json.RawMessage
	for _, i := range items {
		raw = append(raw, i)
	}
	b, _ := json.Marshal(map[string]any{"items": raw})
	return b
}

func TestOpdDepReadOperator(t *testing.T) {
	debug, rs := opdTestDeploy(t)
	o, ok := opdReadOperator(debug)
	if !ok || o.Op != "psmdb" || o.Version != "1.23.1" || o.Container != "percona-server-mongodb-operator" || !o.Patched || o.Replicas != 1 {
		t.Fatalf("%v %+v", ok, o)
	}
	if len(o.Args) != 0 {
		t.Errorf("dlv's arguments and leader election are not the operator's own: %v", o.Args)
	}
	if opdSelector(o.Selector) != "name=percona-server-mongodb-operator" {
		t.Errorf("selector %v", o.Selector)
	}
	if o.Release != nil {
		t.Error("this one was deployed before the release spec was saved")
	}

	r, err := opdRelease(o, opdTestList(rs, debug))
	if err != nil {
		t.Fatal(err)
	}
	var tpl struct {
		Metadata struct{ Labels map[string]string }
		Spec     struct {
			Volumes               []any
			ShareProcessNamespace *bool
			Containers            []struct {
				Command                       []string
				Args                          []string
				LivenessProbe, ReadinessProbe map[string]any
			}
		}
	}
	json.Unmarshal(r.Template, &tpl)
	if len(tpl.Spec.Containers) != 1 || len(tpl.Spec.Volumes) != 0 || tpl.Spec.ShareProcessNamespace != nil ||
		tpl.Spec.Containers[0].Command[0] != "percona-server-mongodb-operator" ||
		tpl.Spec.Containers[0].LivenessProbe == nil || tpl.Spec.Containers[0].ReadinessProbe == nil {
		t.Errorf("not the release's pod: %s", r.Template)
	}
	if _, has := tpl.Metadata.Labels["pod-template-hash"]; has {
		t.Error("the ReplicaSet's own label must not go into the Deployment")
	}
	if _, err := opdRelease(o, opdTestList()); err == nil {
		t.Error("with nothing to go back to it must say so")
	}
}

// Make, then unmake, ends with the very template the Deployment had.
func TestOpdDepPatchAndBack(t *testing.T) {
	_, rs := opdTestDeploy(t)
	// The release Deployment, from its ReplicaSet's template.
	var m map[string]any
	json.Unmarshal(rs, &m)
	m["metadata"] = map[string]any{"name": "psmdb-operator", "namespace": "mongo"}
	spec := m["spec"].(map[string]any)
	delete(spec["template"].(map[string]any)["metadata"].(map[string]any)["labels"].(map[string]any), "pod-template-hash")
	spec["replicas"], spec["strategy"] = 2, map[string]any{"type": "RollingUpdate", "rollingUpdate": map[string]any{"maxSurge": "25%"}}
	spec["template"].(map[string]any)["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)["args"] = []string{"--zap-devel", "--leader-elect"}
	raw, _ := json.Marshal(m)
	o, ok := opdReadOperator(raw)
	if !ok || o.Patched || o.Replicas != 2 || !reflect.DeepEqual(o.Args, []string{"--zap-devel"}) {
		t.Fatalf("%v %+v", ok, o)
	}
	patch, err := opdDebugPatch(o, []string{"--leader-elect=false"})
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Metadata struct{ Annotations map[string]string }
		Spec     struct {
			Replicas int
			Strategy map[string]any
			Template struct {
				Spec struct {
					Containers []struct {
						Name           string
						Args           []string
						Ports          []map[string]any
						LivenessProbe  *any
						ReadinessProbe *any
					}
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(patch), &p); err != nil {
		t.Fatal(err)
	}
	c := p.Spec.Template.Spec.Containers[0]
	if c.Name != "percona-server-mongodb-operator" || !strings.HasSuffix(strings.Join(c.Args, " "), "--continue -- --zap-devel --leader-elect=false") {
		t.Errorf("container %s, args %v", c.Name, c.Args)
	}
	if c.Args[1] != "/dbcanvas-debug/percona-server-mongodb-operator" {
		t.Errorf("the binary has the repository's name whatever the Deployment is called: %v", c.Args)
	}
	if p.Spec.Replicas != 1 || p.Spec.Strategy["type"] != "Recreate" {
		t.Errorf("two copies would run without a lease: %+v", p.Spec)
	}
	if !strings.Contains(patch, `"livenessProbe":null`) || !strings.Contains(patch, `"readinessProbe":null`) {
		t.Error("the probes must be removed, not left out")
	}

	// As the API server would then have it: patched, annotated, and upgraded by somebody since.
	o.Patched, o.Template = true, json.RawMessage(`{}`)
	var saved opdReleaseSpec
	if err := json.Unmarshal([]byte(p.Metadata.Annotations[opdReleaseAnn]), &saved); err != nil {
		t.Fatal(err)
	}
	o.Release = &saved
	r, err := opdRelease(o, nil)
	if err != nil {
		t.Fatal(err)
	}
	first, second := opdRestorePatches(r, true)
	var ops []struct {
		Op, Path string
		Value    any
	}
	if err := json.Unmarshal([]byte(first), &ops); err != nil || len(ops) != 2 {
		t.Fatalf("%v %s", err, first)
	}
	if !reflect.DeepEqual(ops[1].Value, mustRound(t, spec["template"])) {
		t.Error("the restored template is not the one that was there")
	}
	for _, want := range []string{`"maxSurge":"25%"`, `"/spec/replicas","value":2`, `"remove","path":"/metadata/annotations/dbcanvas.io~1release-spec"`} {
		if !strings.Contains(second, want) {
			t.Errorf("no %s in %s", want, second)
		}
	}
	// A second patch must not overwrite what was saved with the debugger's own spec.
	if again, _ := opdDebugPatch(o, nil); strings.Contains(again, opdReleaseAnn) {
		t.Error("the saved release was overwritten")
	}

	o.Image = "percona/percona-server-mongodb-operator:1.24.0"
	if r, _ := opdRelease(o, nil); !strings.Contains(string(r.Template), "operator:1.24.0") {
		t.Error("going back must not undo an upgrade")
	}
}

func mustRound(t *testing.T, v any) any {
	t.Helper()
	b, _ := json.Marshal(v)
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestOpdDepImageOperator(t *testing.T) {
	for img, want := range map[string][2]string{
		"docker.io/percona/percona-postgresql-operator:2.8.2":                            {"pg", "2.8.2"},
		"percona/percona-xtradb-cluster-operator:1.20.0@sha256:ab":                       {"pxc", "1.20.0"},
		"repo.example.net:5000/percona/percona-server-mysql-operator:main":               {"ps", ""},
		"repo.example.net:5000/percona/percona-server-mongodb-operator":                  {"psmdb", ""},
		"ghcr.io/cloudnative-pg/cloudnative-pg:1.28.0":                                   {"cnpg", "1.28.0"},
		"registry.developers.crunchydata.com/crunchydata/postgres-operator:ubi9-5.8.5-0": {"pgo", ""},
		"percona/percona-xtradb-cluster:8.0.42-33.1":                                     {"", ""},
		"quay.io/metallb/controller:v0.14.9":                                             {"", ""},
	} {
		if op, v := opdImageOperator(img); op != want[0] || v != want[1] {
			t.Errorf("%s: %q %q", img, op, v)
		}
	}
}

func TestOpdDepRefusals(t *testing.T) {
	ok := opdOperatorDeploy{Op: "pg", Version: "2.8.2", Replicas: 1}
	if why := opdRefusal(ok); why != "" {
		t.Errorf("refused: %s", why)
	}
	for name, c := range map[string]struct {
		o    opdOperatorDeploy
		want string
	}{
		"cnpg":    {opdOperatorDeploy{Op: "cnpg", Version: "1.28.0", Replicas: 1}, "Helm"},
		"crunchy": {opdOperatorDeploy{Op: "pgo", Replicas: 1}, "Helm"},
		"everest": {opdOperatorDeploy{Op: "everest", Replicas: 1}, "OLM"},
		"olm":     {opdOperatorDeploy{Op: "pxc", Version: "1.20.0", Replicas: 1, OLM: true}, "OLM"},
		"main":    {opdOperatorDeploy{Op: "pxc", Image: "x:main", Replicas: 1}, "names no release"},
		"zero":    {opdOperatorDeploy{Op: "pxc", Version: "1.20.0"}, "scaled to 0"},
	} {
		if why := opdRefusal(c.o); !strings.Contains(why, c.want) {
			t.Errorf("%s: %q", name, why)
		}
	}
	// Watching needs none of this, and the three that can never be debugged are told so.
	for _, op := range []string{"cnpg", "pgo", "everest"} {
		if !strings.Contains(opdOperatorRefusal(op), "watched") {
			t.Errorf("%s: %q", op, opdOperatorRefusal(op))
		}
	}
	debug, _ := opdTestDeploy(t)
	cnpg := []byte(`{"metadata":{"name":"a","namespace":"a"},"spec":{"selector":{},"template":{"spec":{"containers":[{"name":"manager","image":"ghcr.io/cloudnative-pg/cloudnative-pg:1.28.0"}]}}}}`)
	ops, err := opdOperatorsIn(opdTestList(cnpg, debug))
	if err != nil || len(ops) != 2 || ops[0].Op != "psmdb" {
		t.Errorf("the one that can be debugged comes first: %v %+v", err, ops)
	}
	if _, err := opdPick(ops, "a/none", "", ""); err == nil {
		t.Error("an operator that is not there was picked")
	}
	if o, _ := opdPick(ops, "a/a", "", ""); o.Op != "cnpg" {
		t.Error("the one asked for was not picked")
	}
	if _, err := opdPick(nil, "", "", ""); err == nil {
		t.Error("no operator is an error")
	}
}

func TestOpdDepMakeSteps(t *testing.T) {
	states := func(j opdMakeJob) (out string) {
		for _, s := range opdMakeSteps(j) {
			out += s.State[:1]
		}
		return out
	}
	for want, j := range map[string]opdMakeJob{
		"dddfww": {Action: "make", Status: "failed", Percent: 65}, "dddddd": {Action: "make", Status: "done", Percent: 40},
		"wwwwww": {Action: "make", Status: "running"}, "drww": {Action: "unmake", Status: "running", Percent: 20},
	} {
		if got := states(j); got != want {
			t.Errorf("%+v: %s, want %s", j, got, want)
		}
	}
}

func TestOpdDepPickCR(t *testing.T) {
	refs := []string{"other/a", "ns/b", "other/cluster1"}
	for _, c := range [][4]string{{"ns", "cluster1", "cluster1", "other"}, {"ns", "none", "b", "ns"}, {"none", "none", "a", "other"}} {
		if n, ns := opdPickCR(refs, c[0], c[1]); n != c[2] || ns != c[3] {
			t.Errorf("%v: %s/%s", c, ns, n)
		}
	}
	if n, _ := opdPickCR(nil, "ns", "x"); n != "" {
		t.Error("none exists")
	}
}

func opdTestMakeStack(t *testing.T, app *App, frameType string, config any) (Stack, designDoc) {
	t.Helper()
	doc := designDoc{Frames: []designFrame{{ID: "f1", Type: frameType, Label: "kube-01"}},
		Nodes: []designNode{{ID: "n1", Type: frameType, FrameID: "f1", Label: "kube-01-1"}}}
	if frameType == "k3d" {
		doc.Frames[0].K3DOperator = "pxc" // and the designer's option not ticked
	}
	b, _ := json.Marshal(doc)
	st, err := app.store.CreateStack(app.store.FreeStackName("make"), ttlLongest, nil, b)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(config)
	if err := app.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: "n1", ContainerID: "c1", State: DeployRunning, Config: raw, Secrets: json.RawMessage(`{"grafanaPassword":"kept"}`)}); err != nil {
		t.Fatal(err)
	}
	st, _ = app.store.GetStack(st.ID)
	return st, doc
}

// Made on a running cluster, the target resolves although the design never asked; unmade, it does
// not. What else is in the record stays.
func TestOpdDepTargetAfterMake(t *testing.T) {
	made := &opdMade{Operator: "pxc", Version: "1.20.0", Namespace: "pxc", Deployment: "percona-xtradb-cluster-operator",
		SrcDir: "/root/percona-xtradb-cluster-operator-1.20.0", BuildDir: "/go/src/github.com/percona/percona-xtradb-cluster-operator", NodePort: 30400}
	app := newTestApp(t)
	st, doc := opdTestMakeStack(t, app, "k3d", k3dConfig{Role: "server", Cluster: "c", Operator: "pxc", OperatorVer: "1.20.0", Namespace: "pxc", ReplChannel: "stays"})
	if _, err := app.k3dDebugResolveTarget(st, doc, "f1"); err == nil || !strings.Contains(err.Error(), "Make debuggable") {
		t.Fatalf("release build: %v", err)
	}
	why := "left from before"
	src, _, _ := app.k8sSourceOf(t.Context(), "live:"+itoa(int(st.ID))+"/f1")
	if can, making := app.opdCanMake(src, &why); !can || making || why != "" {
		t.Errorf("can: %v %v %q", can, making, why)
	}
	if err := app.opdEditConfig(st.ID, []string{"n1"}, map[string]any{"opdMade": made, "debugStatus": "listening"}); err != nil {
		t.Fatal(err)
	}
	tgt, err := app.k3dDebugResolveTarget(st, doc, "f1")
	if err != nil || tgt.Operator != "pxc" || tgt.CR != "kube-01" || tgt.NodePort != 30400 || tgt.ServerID != "c1" || tgt.Status != "listening" || tgt.SrcDir != made.SrcDir {
		t.Fatalf("%v %+v", err, tgt)
	}
	d, _ := app.store.GetDeployment(st.ID, "n1")
	var cfg k3dConfig
	json.Unmarshal(d.Config, &cfg)
	if cfg.ReplChannel != "stays" || cfg.DebugStatus != "listening" || !strings.Contains(string(d.Secrets), "kept") || d.State != DeployRunning {
		t.Errorf("the rest of the record changed: %+v %s", cfg, d.Secrets)
	}
	if err := app.opdEditConfig(st.ID, []string{"n1"}, map[string]any{"opdMade": nil, "debugStatus": ""}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.k3dDebugResolveTarget(st, doc, "f1"); err == nil {
		t.Error("back on the release build it still resolves")
	}

	// Kubeadm, where the user installed the operator, cluster-wide.
	made.CR, made.CRNamespace = "db1", "team-a"
	st, doc = opdTestMakeStack(t, app, "kubeadm", kubeadmConfig{Role: "control-plane", Cluster: "k", opdConfig: opdConfig{OpdMade: made}})
	if tgt, err = app.k3dDebugResolveTarget(st, doc, "f1"); err != nil || tgt.Cluster != "k" || tgt.CR != "db1" || tgt.CRNamespace != "team-a" || tgt.Namespace != "pxc" {
		t.Errorf("kubeadm: %v %+v", err, tgt)
	}
}

func TestOpdDepMakeInfo(t *testing.T) {
	app := newTestApp(t)
	st, _ := opdTestMakeStack(t, app, "k3d", k3dConfig{Role: "server", Operator: "everest", Namespace: "everest"})
	s, _, err := app.k8sSourceOf(t.Context(), "live:"+itoa(int(st.ID))+"/f1")
	if err != nil {
		t.Fatal(err)
	}
	in := app.opdMakeInfoOf(t.Context(), s)
	var why string
	if can, _ := app.opdCanMake(s, &why); can || !strings.Contains(why, "OLM") {
		t.Errorf("everest can: %q", why)
	}
	if in.Can || in.State != "release" || !strings.Contains(in.Why, "OLM") {
		t.Errorf("everest: %+v", in)
	}

	st, _ = opdTestMakeStack(t, app, "k3d", k3dConfig{Role: "server", Operator: "pxc", OperatorVer: "1.20.0", Namespace: "pxc"})
	src := "live:" + itoa(int(st.ID)) + "/f1"
	s, _, _ = app.k8sSourceOf(t.Context(), src)
	if in = app.opdMakeInfoOf(t.Context(), s); !in.Can || in.CanUndo || in.OperatorVer != "1.20.0" || len(in.Says) == 0 {
		t.Errorf("pxc: %+v", in)
	}
	says := strings.Join(in.Says, " ")
	for _, w := range []string{"pod restarts", "health probes", "leader election"} {
		if !strings.Contains(says, w) {
			t.Errorf("it does not say %q", w)
		}
	}

	// A running job is what both callers see, and the other action has to wait for it.
	j := &opdMakeJob{Action: "make", Status: "running", Phase: "Building", Percent: 15}
	opdMaking.Lock()
	opdMaking.m[src] = j
	opdMaking.Unlock()
	defer func() { opdMaking.Lock(); delete(opdMaking.m, src); opdMaking.Unlock() }()
	if in = app.opdMakeInfoOf(t.Context(), s); !in.Making || in.Can || in.Status != "running" || in.Undo || in.Pct != 15 || len(in.Steps) != 6 || in.Steps[1].State != "done" || in.Steps[2].State != "running" || in.Steps[3].State != "waiting" {
		t.Errorf("running: %+v", in)
	}
	p, err := app.opdPlaceOf(s)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := app.opdMakeStart(p, "make", "", "x", 0); err != nil || got != j {
		t.Errorf("a second make starts nothing: %v", err)
	}
	if _, err := app.opdMakeStart(p, "unmake", "", "x", 0); err == nil {
		t.Error("unmake during make must be refused")
	}
}

// A job a restart cut short more than once is given up, and says so.
func TestOpdDepMakeAgainGivesUp(t *testing.T) {
	app := newTestApp(t)
	st, _ := opdTestMakeStack(t, app, "k3d", k3dConfig{Role: "server", Operator: "pxc",
		opdConfig: opdConfig{OpdJob: &opdMakeJob{Action: "make", Status: "running", Phase: "Building", Tries: 2, StartedAt: 5}}})
	app.opdMakeResume(t.Context())
	for i := 0; ; i++ {
		d, _ := app.store.GetDeployment(st.ID, "n1")
		var c k3dConfig
		json.Unmarshal(d.Config, &c)
		if c.OpdJob.Status == "failed" {
			if !strings.Contains(c.OpdJob.Error, "restarted") || c.OpdJob.EndedAt == 0 || c.OpdJob.StartedAt != 5 {
				t.Errorf("%+v", c.OpdJob)
			}
			return
		}
		if i > 100 {
			t.Fatalf("still %+v", c.OpdJob)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A page that was open before Make debuggable has a session made for a release build: it must learn.
func TestOpdMakeRetarget(t *testing.T) {
	a := &App{}
	s := a.opdSessionFor("live:1/f", k3dDebugTarget{StackID: 1, FrameID: "f", Operator: "pxc"})
	s.ctls = []opdController{{Name: "x"}}
	now := k3dDebugTarget{StackID: 1, FrameID: "f", Operator: "pxc", Status: "listening"}
	if !s.retarget(now) || s.retarget(now) || s.ctls != nil || !s.state().CanStep {
		t.Errorf("%+v", s.state())
	}
	_, ch := s.join("ann", "ann")
	a.k3dDebugForget(1)
	for {
		select {
		case _, live := <-ch:
			if !live {
				return // its page connects again, to the next cluster's session
			}
		case <-time.After(time.Second):
			t.Fatal("the viewer of a destroyed cluster was kept")
		}
	}
}

// The budget and the session each have a lock. Taken in both orders they stop the session, and with
// it the list of operators, for good.
func TestOpdBudgetAndStateLocks(t *testing.T) {
	s := (&App{}).opdSessionFor("live:1/f", k3dDebugTarget{StackID: 1, FrameID: "f"})
	s.budget = newOpdBudget()
	s.budget.Max, s.budget.Rate = 1, 1e9
	s.told = time.Now().Add(time.Hour)
	for i := range 200 {
		s.armed[i] = &opdBP{m: &opdMarker{ID: fmt.Sprint(i), Kind: "trace"}}
	}
	done := make(chan bool)
	stop := time.Now().Add(1500 * time.Millisecond)
	for _, f := range []func(){func() { s.addPaused(time.Microsecond, true) }, func() { s.state() }, func() { s.state() }} {
		go func() {
			for time.Now().Before(stop) {
				f()
			}
			done <- true
		}()
	}
	for range 3 {
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("the session waits for itself")
		}
	}
}

// Delve's newest release can want a newer Go than an older operator is built with, and the golang image
// does not fetch one unless it is told to. Only for Delve: the operator keeps its own.
func TestOpdBuildDelveToolchain(t *testing.T) {
	op, auto, dlv := strings.Index(opdBuildScript, `-o "$OUT/$BIN"`), strings.Index(opdBuildScript, "GOTOOLCHAIN=auto"), strings.Index(opdBuildScript, "go mod init dbcanvas-dlv")
	if op < 0 || auto < op || dlv < auto {
		t.Errorf("the operator is built at %d, the toolchain is freed at %d and Delve begins at %d", op, auto, dlv)
	}
}
