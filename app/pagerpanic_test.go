package main

import (
	"os/exec"
	"strings"
	"testing"

	"dbcanvas/internal/pagerpanic"
)

// The facts of the last systems check reach the Env every sync judges the bank against,
// for the hosts the cluster still has.
func TestPPFactsApply(t *testing.T) {
	f := &ppFacts{Nodes: map[string]pagerpanic.NodeFacts{
		"cp": {Runtime: "vm", AppArmor: true}, "w1": {Runtime: "vm"}, "gone": {Runtime: "vm"},
	}, Addons: []string{"metrics-server"}}
	env := pagerpanic.Env{ControlPlane: "cp", Workers: []string{"w1", "w2"}}
	f.apply(&env)
	if len(env.Nodes) != 2 || !env.Nodes["cp"].AppArmor || env.Nodes["w1"].Runtime != "vm" {
		t.Errorf("nodes %+v", env.Nodes)
	}
	if _, ok := env.Nodes["gone"]; ok {
		t.Error("a host the cluster no longer has kept its facts")
	}
	if !env.HasAddon("metrics-server") {
		t.Error("the ready add-ons were not applied")
	}
	var none *ppFacts
	none.apply(&env) // a game that never ran a systems check
}

func TestPPNodeRuntime(t *testing.T) {
	if r := ppNodeRuntime(pagerPanicNode{id: limaPrefix + "abc"}); r != pagerpanic.RuntimeVM {
		t.Errorf("a Lima node is %q", r)
	}
	if r := ppNodeRuntime(pagerPanicNode{id: "3f2a9c"}); r != pagerpanic.RuntimeContainer {
		t.Errorf("a container is %q", r)
	}
}

// The leftovers check does not warn about the namespaces of the bank's add-ons.
func TestPPOwnNamespaces(t *testing.T) {
	bank := &pagerpanic.Bank{Addons: []pagerpanic.Addon{{Name: "ingress-nginx", Namespace: "ingress-nginx"}, {Name: "falco", Namespace: "falco"}}}
	cmd := exec.Command("grep", "-v", "-E", "^("+ppOwnNamespaces(bank)+")")
	cmd.Stdin = strings.NewReader("default\nkube-system\ningress-nginx\nfalco\nfalcon\narcade-x\nshop\n")
	out, _ := cmd.Output()
	if got := strings.Fields(string(out)); strings.Join(got, ",") != "falcon,shop" {
		t.Errorf("namespaces warned about: %v", got)
	}
}
