package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// A console opens on a node that is not running yet when its container is: while it is set up,
// and after a set-up that failed. A stopped node, a node whose container is gone, and a node with
// no container yet do not get one, and each says why.
func TestEarlyShellContainer(t *testing.T) {
	name := containerName(7, "n-ps-01")
	running := map[string]string{name: "abc123"}
	cases := []struct {
		what    string
		dep     Deployment
		running map[string]string
		id, why string
	}{
		{"being set up", Deployment{StackID: 7, NodeID: "n-ps-01", State: DeployProvisioning}, running, "abc123", ""},
		{"waiting, container already there", Deployment{StackID: 7, NodeID: "n-ps-01", State: DeployPending}, running, "abc123", ""},
		{"set-up failed, container still up", Deployment{StackID: 7, NodeID: "n-ps-01", State: DeployError}, running, "abc123", ""},
		{"set-up failed, container gone", Deployment{StackID: 7, NodeID: "n-ps-01", State: DeployError}, map[string]string{}, "", "the node's container is not running"},
		{"another node's container", Deployment{StackID: 7, NodeID: "n-ps-02", State: DeployProvisioning}, running, "", "the node's container is not running"},
		{"stopped", Deployment{StackID: 7, NodeID: "n-ps-01", State: DeployStopped}, running, "", "node is not running"},
	}
	for _, c := range cases {
		id, why := earlyShellContainer(c.dep, c.running)
		if id != c.id || why != c.why {
			t.Errorf("%s: got (%q, %q), want (%q, %q)", c.what, id, why, c.id, c.why)
		}
	}
}

// Without Docker to ask, nothing is marked and nothing breaks: the stack is still served.
func TestMarkContainersUpWithoutDocker(t *testing.T) {
	app := newTestApp(t)
	deps := []Deployment{{StackID: 7, NodeID: "n-ps-01", State: DeployProvisioning}}
	app.markContainersUp(context.Background(), Stack{ID: 7}, deps)
	if deps[0].ContainerUp {
		t.Fatal("marked a container up with no Docker to ask")
	}
}

// A node whose image has no shell is never marked: Pager Panic's container is up while the game
// is being set up, and there is nothing in it to open a console with.
func TestShellLessTypes(t *testing.T) {
	for _, typ := range []string{"stocksim", "perfsim", "pagerpanic", "clustercadet", "mclusteradmin"} {
		if !shellLessTypes[typ] {
			t.Errorf("%s has no shell and is not in shellLessTypes", typ)
		}
	}
	for _, typ := range []string{"ps", "pxc", "pg", "psm", "intranet", "pmm", "vnc", "linuxclient", "k3d"} {
		if shellLessTypes[typ] {
			t.Errorf("%s has a shell and is in shellLessTypes", typ)
		}
	}
	st := Stack{ID: 7, Design: []byte(`{"nodes":[{"id":"n-pagerpanic-01","type":"pagerpanic"},{"id":"n-ps-01","type":"ps"}]}`)}
	types := stackNodeTypes(st)
	if types["n-pagerpanic-01"] != "pagerpanic" || types["n-ps-01"] != "ps" {
		t.Fatalf("stackNodeTypes = %v", types)
	}
}

// The console refuses, before the socket opens and in words, a node it cannot open a shell in: one
// whose image has no shell — whatever state it is in — a stopped node, and a node being set up
// whose container is not running.
func TestConsoleRefusals(t *testing.T) {
	app := newTestApp(t)
	u, _ := app.ensureOwner()
	design := `{"nodes":[{"id":"n-pagerpanic-01","type":"pagerpanic"},{"id":"n-ps-01","type":"ps"},{"id":"n-ps-02","type":"ps"}]}`
	st, err := app.store.CreateStack("lab", "2h", nil, []byte(design))
	if err != nil {
		t.Fatal(err)
	}
	app.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: "n-pagerpanic-01", ContainerID: "c1", State: DeployRunning})
	app.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: "n-ps-01", State: DeployProvisioning})
	app.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: "n-ps-02", ContainerID: "c3", State: DeployStopped})
	for _, c := range []struct{ node, want string }{
		{"n-pagerpanic-01", "has no shell"},
		{"n-ps-01", "container is not running"},
		{"n-ps-02", "node is not running"},
	} {
		w := httptest.NewRecorder()
		r := withPrincipal(httptest.NewRequest("GET", "/x", nil), principal{User: u})
		r.SetPathValue("id", strconv.FormatInt(st.ID, 10))
		r.SetPathValue("nid", c.node)
		app.handleNodeTerminal(w, r)
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%s: %d %s, want 409 with %q", c.node, w.Code, strings.TrimSpace(w.Body.String()), c.want)
		}
	}
}
