package main

import "testing"

func TestK8sHandoffFacts(t *testing.T) {
	app := newTestApp(t)
	u, err := app.store.CreateUser("hand")
	if err != nil {
		t.Fatal(err)
	}
	st, _ := debugTestStack(t, app, u.ID, func(c *k3dConfig) {
		// As a finished deploy leaves it: without the container's name.
		c.Hostname, c.ClusterName = "k3d-01-1", "cluster1"
	})
	s, _, err := app.k8sSourceOf(t.Context(), "live:"+itoa64(st.ID)+"/f1")
	if err != nil {
		t.Fatal(err)
	}
	f := app.k8sHandoffOf(s)
	if f.Frame != "k3d" || !f.Debug || !f.Editors || !f.PodShell || !f.CanTake || f.Capture != nil ||
		f.Resource != "PerconaXtraDBCluster/pxc/cluster1" || f.Server != "n1" || f.Nodes["k3d-dbcanvas-1-k3d-01-server-0"].NodeID != "n1" {
		t.Fatalf("%+v", f)
	}
	app.captures.Store(k8sCollectKey(st.ID, "f1"), &captureState{Status: captureRunning})
	if f = app.k8sHandoffOf(s); f.Capture == nil || f.Capture.Status != captureRunning {
		t.Fatalf("the running capture is not told: %+v", f.Capture)
	}
	// Anything that is not a cluster of a stack offers nothing that needs one.
	for _, kind := range []string{"kc", "rec", "upload"} {
		if f := app.k8sHandoffOf(&k8sSource{ID: kind + ":1", Kind: kind}); f.CanTake || f.Editors || f.PodShell || f.Debug || len(f.Nodes) > 0 {
			t.Errorf("%s: %+v", kind, f)
		}
	}
	if f := app.k8sHandoffOf(&k8sSource{ID: "dump:12", Kind: "dump"}); f.CaptureID != 12 {
		t.Errorf("dump: %+v", f)
	}
}
