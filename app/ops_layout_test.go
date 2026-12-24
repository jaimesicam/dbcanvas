package main

import "testing"

// The newer collector strips uids and writes events.k8s.io/v1.
func TestOpsNewLayoutEventsAndOwners(t *testing.T) {
	e, ok := k8sParseEvent([]byte(`{"kind":"Event","deprecatedCount":3,"deprecatedFirstTimestamp":"2026-12-23T14:29:52Z","deprecatedLastTimestamp":"2026-12-23T14:29:58Z","deprecatedSource":{"component":"kubelet","host":"n1"},"eventTime":null,"metadata":{"name":"a.1","namespace":"default"},"note":"Back-off","reason":"BackOff","type":"Warning","regarding":{"kind":"Pod","name":"a","namespace":"default","uid":"u"}}`))
	if !ok || e.Count != 3 || e.First != "2026-12-23T14:29:52Z" || e.Last != "2026-12-23T14:29:58Z" || e.Source != "kubelet" || e.Host != "n1" {
		t.Errorf("%+v", e)
	}
	f := opFiles{
		"ns/perconaxtradbclusters.yaml": []byte("apiVersion: v1\nkind: List\nitems:\n- apiVersion: pxc.percona.com/v1\n  kind: PerconaXtraDBCluster\n  metadata:\n    name: c1\n    namespace: ns\n"),
		"ns/statefulsets.yaml":          []byte("apiVersion: v1\nkind: List\nitems:\n- apiVersion: apps/v1\n  kind: StatefulSet\n  metadata:\n    name: c1-pxc\n    namespace: ns\n    ownerReferences:\n    - {kind: PerconaXtraDBCluster, name: c1, uid: x1, controller: true}\n"),
		"ns/pods.yaml":                  []byte("apiVersion: v1\nkind: List\nitems:\n- apiVersion: v1\n  kind: Pod\n  metadata:\n    name: c1-pxc-0\n    namespace: ns\n    ownerReferences:\n    - {kind: StatefulSet, name: c1-pxc, uid: x2, controller: true}\n"),
	}
	c, err := opsOpen("t", f, "2026-12-23T15:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	if o := c.Owner(c.Obj("Pod", "ns", "c1-pxc-0")); o == nil || o.Kind != "PerconaXtraDBCluster" {
		t.Errorf("owner %+v", o)
	}
}
