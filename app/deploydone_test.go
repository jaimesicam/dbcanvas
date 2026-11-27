package main

import (
	"strings"
	"testing"
	"time"
)

func TestDeployOutcome(t *testing.T) {
	labels := map[string]string{"a": "primary", "b": "replica"}
	dep := func(id, state, progress string) Deployment {
		d := Deployment{NodeID: id, State: state}
		if progress != "" {
			d.Progress = []byte(progress)
		}
		return d
	}
	for _, tc := range []struct {
		name  string
		deps  []Deployment
		done  bool
		sev   string
		title string
		body  string
	}{
		{"nothing yet", nil, false, "", "", ""},
		{"one still provisioning", []Deployment{dep("a", DeployRunning, ""), dep("b", DeployProvisioning, "")}, false, "", "", ""},
		{"running but configuring", []Deployment{dep("a", DeployRunning, `{"configuring":true}`)}, false, "", "", ""},
		{"all up", []Deployment{dep("a", DeployRunning, `{"percent":100}`), dep("b", DeployRunning, "")},
			true, "success", "Deployment complete", "lab: 2 nodes running."},
		{"one stopped beforehand", []Deployment{dep("a", DeployRunning, ""), dep("b", DeployStopped, "")},
			true, "success", "Deployment complete", "lab: 1 node running, 1 stopped."},
		{"one failed", []Deployment{dep("a", DeployRunning, ""), dep("b", DeployError, ""), dep("c", DeployError, "")},
			true, "error", "Deployment failed", "lab: 2 of 3 nodes failed: replica, c."},
	} {
		done, sev, title, body := deployOutcome("lab", tc.deps, labels)
		if done != tc.done || sev != tc.sev || title != tc.title || body != tc.body {
			t.Errorf("%s: got (%v, %q, %q, %q)", tc.name, done, sev, title, body)
		}
	}
}

// A run that ends reports once, after its last node settles; a cancelled run (a destroy)
// reports nothing.
func TestFinishDeployReportsTheEnd(t *testing.T) {
	poll := deploySettlePoll
	deploySettlePoll = 20 * time.Millisecond
	t.Cleanup(func() { deploySettlePoll = poll })

	app := newTestApp(t)
	st, err := app.store.CreateStack("lab", "2h", nil, []byte(`{"nodes":[{"id":"a","type":"ps","label":"primary"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	app.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: "a", State: DeployProvisioning})

	ended := func() []Notification {
		ns, _ := app.store.ListNotifications(20)
		var out []Notification
		for _, n := range ns {
			if n.StackID == st.ID && strings.HasPrefix(n.Type, "stack.deploy") && n.Type != "stack.deploying" {
				out = append(out, n)
			}
		}
		return out
	}

	run, _ := app.beginDeploy(st.ID)
	app.finishDeploy(st.ID, run)
	time.Sleep(100 * time.Millisecond)
	if got := ended(); len(got) != 0 {
		t.Fatalf("reported before the node settled: %+v", got)
	}
	app.store.SetDeploymentState(st.ID, "a", DeployRunning)
	for i := 0; i < 50 && len(ended()) == 0; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	got := ended()
	if len(got) != 1 || got[0].Title != "Deployment complete" || got[0].Severity != "success" || got[0].Body != "lab: 1 node running." {
		t.Fatalf("notifications = %+v", got)
	}

	// Cancelled: nothing more.
	app.store.SetDeploymentState(st.ID, "a", DeployError)
	run, _ = app.beginDeploy(st.ID)
	run.cancel()
	app.finishDeploy(st.ID, run)
	time.Sleep(100 * time.Millisecond)
	if got := ended(); len(got) != 1 {
		t.Fatalf("a cancelled run reported: %+v", got)
	}
}

// A settled deploy is on the stack's own timeline as well as in the notifications, so Health shows
// it among the failovers and alerts it may explain.
func TestDeployOutcomeOnTimeline(t *testing.T) {
	app := newTestApp(t)
	if _, err := app.store.CreateUser("admin"); err != nil {
		t.Fatal(err)
	}
	st, err := app.store.CreateStack("lab", "2h", nil, []byte(`{"nodes":[{"id":"a","type":"ps","label":"ps-01"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := app.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: "a", State: "running"}); err != nil {
		t.Fatal(err)
	}
	app.reportDeployOutcome(st.ID)
	ev, _ := app.store.LiveEvents(st.ID, 0, 10)
	if len(ev) != 1 || ev[0].Kind != "deploy" || ev[0].Title != "Deployment complete" || ev[0].Severity != "success" {
		t.Fatalf("timeline = %+v", ev)
	}
}
