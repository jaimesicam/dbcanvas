package main

import (
	"errors"
	"strings"
	"testing"
)

// One rule for every place that shows a stack's state: what its nodes are doing.
func TestStackStateFromItsNodes(t *testing.T) {
	dep := func(state, progress string) Deployment {
		return Deployment{State: state, Progress: []byte(progress)}
	}
	up, failed := dep(DeployRunning, `{"percent":100}`), dep(DeployError, "")
	building := dep(DeployProvisioning, "")
	configuring := dep(DeployRunning, `{"configuring":true,"configPhase":"the operator is building the cluster"}`)
	warned := dep(DeployRunning, `{"warnings":[{"kind":"keycloak","text":"x","fix":"y"}]}`)
	stopped := dep(DeployStopped, "")
	for _, c := range []struct {
		name   string
		status string
		total  int
		deps   []Deployment
		want   string
	}{
		{"every node up", StackDeployed, 2, []Deployment{up, up}, "running"},
		{"up with a warning", StackDeployed, 2, []Deployment{up, warned}, "running"},
		{"one still built", StackDeployed, 2, []Deployment{up, building}, "deploying"},
		{"one failed, one still built", StackDeployed, 2, []Deployment{failed, building}, "deploying"},
		{"one failed", StackDeployed, 2, []Deployment{up, failed}, "failed"},
		{"one failed, one configuring", StackDeployed, 2, []Deployment{configuring, failed}, "failed"},
		{"an operator still building", StackDeployed, 2, []Deployment{up, configuring}, "configuring"},
		{"a node added to the canvas since", StackDeployed, 3, []Deployment{up, up}, "running"},
		{"some stopped", StackDeployed, 2, []Deployment{up, stopped}, "partial"},
		{"all stopped", StackDeployed, 1, []Deployment{stopped}, "stopped"},
		{"nothing recorded yet", StackDeployed, 2, nil, "deploying"},
		{"a draft", StackDraft, 3, nil, "not deployed"},
		{"expired", StackExpired, 3, nil, "expired"},
	} {
		if got := stackStateOf(c.status, countNodes(c.total, c.deps)); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
	if n := countNodes(3, []Deployment{up, warned, configuring}); n.Running != 3 || n.Warnings != 1 || n.Configuring != 1 {
		t.Errorf("counts = %+v", n)
	}
	if got := configPhase([]Deployment{up, configuring}); got != "the operator is building the cluster" {
		t.Errorf("phase = %q", got)
	}
}

// A sign-in that was skipped stays on the node as a warning, through the phases that follow it,
// and the deploy's result says so.
func TestSkippedSignInIsAWarning(t *testing.T) {
	app, st := waitFixture(t)
	app.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: "a", ContainerID: "c1", State: DeployProvisioning})
	pr := app.pxcNewProg(st.ID, "a")
	pr.signInSkipped(warnKeycloak, errors.New("first reason"), fixDeployAgain)
	pr.signInSkipped(warnKeycloak, errors.New("Keycloak node did not become ready"), fixDeployAgain)
	pr.phase("Running", 100)
	app.store.SetDeploymentState(st.ID, "a", DeployRunning)
	app.replLogln(st.ID, "a", "a later line")

	d, _ := app.store.GetDeployment(st.ID, "a")
	p := progressOf(d)
	if len(p.Warnings) != 1 || p.Warnings[0].Kind != warnKeycloak || !strings.Contains(p.Warnings[0].Text, "did not become ready") || p.Warnings[0].Fix == "" {
		t.Fatalf("warnings = %+v", p.Warnings)
	}
	if !strings.Contains(strings.Join(p.Log, "\n"), "Keycloak OIDC skipped: Keycloak node did not become ready") {
		t.Errorf("log = %v", p.Log)
	}
	done, sev, title, body := deployOutcome("lab", []Deployment{d}, map[string]string{"a": "ps-01"})
	if !done || sev != "warning" || title != "Deployment complete, with warnings" || !strings.Contains(body, "ps-01: Keycloak sign-in is not set up") {
		t.Errorf("outcome = %v %q %q %q", done, sev, title, body)
	}
}

// A deploy finishes a skipped sign-in on a node of its own, and offers it in the preview. It does
// not on a cluster member, on a node that no longer asks for it, or on one that is stopped.
func TestDeployOffersToFinishASkippedSignIn(t *testing.T) {
	kc := []byte(`{"warnings":[{"kind":"keycloak","text":"Keycloak sign-in is not set up: x","fix":"y"}]}`)
	doc := designDoc{Nodes: []designNode{
		{ID: "ps", Type: "ps", Label: "ps-01", EnableOIDC: true},
		{ID: "off", Type: "pg", Label: "pg-01"},
		{ID: "stopped", Type: "pg", Label: "pg-02", EnableOIDC: true},
		{ID: "member", Type: "mysql", Label: "mysql-01", FrameID: "f"},
	}, Frames: []designFrame{{ID: "f", Type: "mysql", Label: "repl"}}}
	deps := []Deployment{
		{NodeID: "ps", ContainerID: "1", State: DeployRunning, Progress: kc},
		{NodeID: "off", ContainerID: "2", State: DeployRunning, Progress: kc},
		{NodeID: "stopped", ContainerID: "3", State: DeployStopped, Progress: kc},
		{NodeID: "member", ContainerID: "4", State: DeployRunning, Progress: kc},
	}
	p := previewDeploy(doc, deps)
	if len(p.Finish) != 1 || p.Finish[0].NodeID != "ps" || !strings.Contains(p.Finish[0].Why, "keeps the data") {
		t.Fatalf("finish = %+v", p.Finish)
	}
	if p.Unchanged != 3 || len(p.Recreate)+len(p.Create)+len(p.Rebuild) != 0 {
		t.Errorf("preview = %+v", p)
	}
}

// A node that was still being configured when DBCanvas stopped is not left "configuring" for good.
func TestRestartEndsConfiguring(t *testing.T) {
	app, st := waitFixture(t)
	app.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: "k", ContainerID: "c", State: DeployRunning})
	app.setConfiguring(st.ID, "k", "the operator is building the cluster")
	app.failInterruptedDeployments()
	d, _ := app.store.GetDeployment(st.ID, "k")
	p := progressOf(d)
	if d.State != DeployRunning || p.Configuring || len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0].Text, "the operator is building the cluster") {
		t.Fatalf("state %s, progress %+v", d.State, p)
	}
}
