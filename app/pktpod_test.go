package main

import (
	"context"
	"strings"
	"testing"
)

// podTapEngine is a Docker host for the taps of a pod: its nodes route a pod's address to ROUTE.
type podTapEngine struct {
	Engine
	route   string
	specs   []ContainerSpec
	removed []string
}

func (e *podTapEngine) Exec(_ context.Context, _ string, cmd, env []string) (ExecResult, error) {
	if cmd[len(cmd)-1] == pktTowardScript && len(env) == 1 && env[0] == "IP=10.42.1.7" {
		return ExecResult{Stdout: e.route}, nil
	}
	return ExecResult{}, nil
}
func (e *podTapEngine) ImageExists(context.Context, string) (bool, error) { return true, nil }
func (e *podTapEngine) ContainerCreate(_ context.Context, s ContainerSpec) (string, error) {
	e.specs = append(e.specs, s)
	return "helper1", nil
}
func (e *podTapEngine) ContainerStart(context.Context, string) error { return nil }
func (e *podTapEngine) ContainerRemove(_ context.Context, id string) {
	e.removed = append(e.removed, id)
}

func TestPktPodTap(t *testing.T) {
	e := &podTapEngine{route: "cni0\n"}
	a := &App{}
	ctx := withEngine(context.Background(), e)

	// A k3s node: the bridge its pods hang on, recorded from a container on its network.
	k3s := &pktTap{NodeType: "k3d", containerID: "k3snode", toward: "10.42.1.7"}
	if err := a.pktPrepareTap(ctx, k3s); err != nil {
		t.Fatal(err)
	}
	if k3s.req.Iface != "cni0" || k3s.containerID != "helper1" || len(e.specs) != 1 || e.specs[0].Network != "container:k3snode" {
		t.Fatalf("tap %+v, containers %+v", k3s, e.specs)
	}
	a.pktDropHelpers(ctx, &pktCapture{Taps: []*pktTap{k3s}})
	if len(e.removed) != 1 || k3s.helper != "" {
		t.Fatalf("removed %v", e.removed)
	}

	// A kubeadm node has a shell and a package manager: tcpdump runs on it.
	e.route = "cali12ab.3\n"
	kube := &pktTap{NodeType: "kubeadm", containerID: "kube1", toward: "10.42.1.7"}
	if err := a.pktPrepareTap(ctx, kube); err != nil {
		t.Fatal(err)
	}
	if kube.req.Iface != "cali12ab.3" || kube.containerID != "kube1" || !pktIfaceName.MatchString(kube.req.Iface) {
		t.Fatalf("tap %+v", kube)
	}

	// A pod on the host's network has the node's own address: the stack interface, found as before.
	e.route = ""
	host := &pktTap{NodeType: "kubeadm", containerID: "kube1", toward: "10.42.1.7"}
	if err := a.pktPrepareTap(ctx, host); err != nil || host.req.Iface != "" {
		t.Fatalf("tap %+v, %v", host, err)
	}
	for _, bad := range []string{"x; reboot", "::1", "10.0.0"} {
		if err := a.pktPrepareTap(ctx, &pktTap{containerID: "kube1", toward: bad}); err == nil {
			t.Errorf("%q was taken for an address", bad)
		}
	}
	e.route = "a b"
	if _, err := a.pktToward(ctx, "kube1", "10.42.1.7"); err == nil || !strings.Contains(err.Error(), "interface") {
		t.Errorf("a strange interface: %v", err)
	}
}
