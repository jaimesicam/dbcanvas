package main

import (
	"strings"
	"testing"
)

func TestProxyTargetIDs(t *testing.T) {
	id := dexRef{StackID: 6, Shape: dexShapeHAProxy, Target: "haproxy-1", Extra: "write"}.String()
	got, ok := proxySplitTarget(proxyTargetID(id))
	if !ok || got != id {
		t.Fatalf("round trip = %q, %v", got, ok)
	}
	if _, ok := proxySplitTarget("pxc-mwzoadml-3"); ok {
		t.Fatal("a node id read as a proxy target")
	}
	if _, ok := k8sSplitTarget(proxyTargetID(id)); ok {
		t.Fatal("a proxy target read as a Kubernetes one")
	}
	for kind, want := range map[string]bool{"proxysql": true, "pgbouncer": true, "haproxy-write": true, "haproxy-read": true,
		"router-rw": true, "pxc": false, "psmrs": false, "valkeycluster": false, "k8s-pxc": false} {
		if isProxyConnKind(kind) != want {
			t.Errorf("isProxyConnKind(%q) = %v", kind, !want)
		}
	}
}

func TestProxyTargetResolvesOnlyItsOwnStack(t *testing.T) {
	app := newTestApp(t)
	app.store.CreateUser("alice")
	st := seedStack(t, app, "lab")
	// A connection id for another stack, or none at all, is refused before anything is dialled.
	other := dexRef{StackID: st.ID + 1, Shape: dexShapeHAProxy, Target: "haproxy-1", Extra: "write"}.String()
	if _, _, _, _, _, _, err := app.resolveNodeCredsPort(st.ID, proxyTargetID(other)); err == nil {
		t.Fatal("a proxy on another stack resolved")
	}
	if _, _, _, _, _, _, err := app.resolveNodeCredsPort(st.ID, proxyTargetID("garbage")); err == nil || !strings.Contains(err.Error(), "proxy") {
		t.Fatalf("a malformed proxy target: %v", err)
	}
	// Not one of the Packet Inspector's targets: it captures inside a database node.
	for _, tgt := range app.listSQLTargets() {
		if _, ok := proxySplitTarget(tgt.NodeID); ok {
			t.Errorf("a proxy reached listSQLTargets: %s", tgt.NodeID)
		}
	}
}
