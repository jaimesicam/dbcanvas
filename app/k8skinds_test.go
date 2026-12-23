package main

import (
	"os"
	"strings"
	"testing"
)

func k8sTestObj(t *testing.T, doc string) k3dStateObj {
	t.Helper()
	it, err := k8sKeepItem([]byte(doc), "", "")
	if err != nil {
		t.Fatal(err)
	}
	return k3dStateOf(it)
}

func TestK8sKindRules(t *testing.T) {
	for _, c := range []struct {
		name, doc, tone, summary string
		props                    map[string]string // value, or "tone:value"
	}{
		{"slice ready", `{"apiVersion":"discovery.k8s.io/v1","kind":"EndpointSlice","addressType":"IPv4","metadata":{"name":"s","labels":{"kubernetes.io/service-name":"db"}},
			"ports":[{"name":"mysql","port":3306}],"endpoints":[{"addresses":["10.0.0.1"],"conditions":{"ready":true},"targetRef":{"kind":"Pod","name":"db-0"}}]}`,
			toneOK, "1/1 ready", map[string]string{"Service": "db", "Ready addresses": "ok:1/1", "Ports": "mysql 3306"}},
		{"slice short", `{"apiVersion":"discovery.k8s.io/v1","kind":"EndpointSlice","addressType":"IPv4","metadata":{"name":"s"},
			"endpoints":[{"addresses":["10.0.0.1"],"conditions":{"ready":true}},{"addresses":["10.0.0.2"],"conditions":{"ready":false},"targetRef":{"kind":"Pod","name":"db-1"}},
			{"addresses":["10.0.0.3"],"conditions":{"ready":false,"terminating":true}}]}`,
			toneWarn, "1/3 ready", map[string]string{"Not ready": "warn:db-1", "Leaving": "1"}},
		{"slice empty is not broken", `{"apiVersion":"discovery.k8s.io/v1","kind":"EndpointSlice","addressType":"IPv4","metadata":{"name":"s"},"endpoints":null}`,
			toneOK, "no addresses", nil},
		{"lease", `{"apiVersion":"coordination.k8s.io/v1","kind":"Lease","metadata":{"name":"l"},"spec":{"acquireTime":"2026-12-22T23:27:13.537581Z",
			"holderIdentity":"pxc-operator-5dfb-jtsn7_97e25a34-4669-4d1e-9d8f-837667e4456c","leaseDurationSeconds":15,"leaseTransitions":1,"renewTime":"2026-12-22T23:27:59.629704Z"}}`,
			toneOK, "held by pxc-operator-5dfb-jtsn7", map[string]string{"Holder": "pxc-operator-5dfb-jtsn7", "Renewed": "2026-12-22T23:27:00Z", "Held since": "2026-12-22T23:27:13Z", "Times taken over": "1"}},
		{"lease let go", `{"apiVersion":"coordination.k8s.io/v1","kind":"Lease","metadata":{"name":"l"},"spec":{"holderIdentity":""}}`, toneOK, "not held", nil},
		{"ingress", `{"apiVersion":"networking.k8s.io/v1","kind":"Ingress","metadata":{"name":"i"},"spec":{"ingressClassName":"traefik","tls":[{"secretName":"web-tls"}],
			"rules":[{"host":"pmm.example.net","http":{"paths":[{"path":"/","backend":{"service":{"name":"pmm","port":{"number":443}}}}]}}]},"status":{"loadBalancer":{"ingress":[{"ip":"10.1.1.1"}]}}}`,
			toneOK, "pmm.example.net", map[string]string{"Services": "pmm", "Address": "10.1.1.1", "TLS": "web-tls", "Class": "traefik"}},
		{"policy denies", `{"apiVersion":"networking.k8s.io/v1","kind":"NetworkPolicy","metadata":{"name":"p"},"spec":{"podSelector":{"matchLabels":{"app":"db"}},"policyTypes":["Ingress"]}}`,
			toneOK, "limits incoming traffic", map[string]string{"Applies to": "app=db", "Incoming": "nothing allowed"}},
		{"policy allows all out", `{"apiVersion":"networking.k8s.io/v1","kind":"NetworkPolicy","metadata":{"name":"p"},"spec":{"podSelector":{},"ingress":[{"from":[]}],"egress":[{}],"policyTypes":["Ingress","Egress"]}}`,
			toneOK, "limits incoming and outgoing traffic", map[string]string{"Applies to": "every pod in the namespace", "Incoming": "only what 1 rule allows", "Outgoing": "everything allowed"}},
		{"autoscaler steady", `{"apiVersion":"autoscaling/v2","kind":"HorizontalPodAutoscaler","metadata":{"name":"h"},"spec":{"minReplicas":2,"maxReplicas":5,"scaleTargetRef":{"kind":"Deployment","name":"web"}},
			"status":{"currentReplicas":2,"desiredReplicas":2,"conditions":[{"type":"AbleToScale","status":"True"},{"type":"ScalingActive","status":"True"},{"type":"ScalingLimited","status":"True","reason":"TooFewReplicas"}]}}`,
			toneOK, "2 replicas", map[string]string{"Range": "2 to 5", "Scales": "Deployment/web"}},
		{"autoscaler blind", `{"apiVersion":"autoscaling/v2","kind":"HorizontalPodAutoscaler","metadata":{"name":"h"},"spec":{"maxReplicas":5},
			"status":{"currentReplicas":1,"desiredReplicas":0,"conditions":[{"type":"ScalingActive","status":"False","reason":"FailedGetResourceMetric","message":"no metrics"}]}}`,
			toneBad, "not scaling", map[string]string{"Scaling": "bad:FailedGetResourceMetric no metrics"}},
		{"autoscaler at its top", `{"apiVersion":"autoscaling/v2","kind":"HorizontalPodAutoscaler","metadata":{"name":"h"},"spec":{"maxReplicas":5},
			"status":{"currentReplicas":3,"desiredReplicas":5,"conditions":[{"type":"ScalingLimited","status":"True","reason":"TooManyReplicas"}]}}`,
			toneWarn, "3 → 5 replicas", map[string]string{"Limited": "warn:it wants more than its maximum"}},
		{"storage class", `{"apiVersion":"storage.k8s.io/v1","kind":"StorageClass","metadata":{"name":"local-path","annotations":{"storageclass.kubernetes.io/is-default-class":"true"}},
			"provisioner":"rancher.io/local-path","reclaimPolicy":"Delete","volumeBindingMode":"WaitForFirstConsumer"}`,
			toneOK, "the default", map[string]string{"Provisioner": "rancher.io/local-path", "Makes a volume": "when a pod asks for it", "Can grow": "no"}},
		{"certificate", `{"apiVersion":"cert-manager.io/v1","kind":"Certificate","metadata":{"name":"c"},"spec":{"secretName":"c-tls","dnsNames":["a","b","c","d"],"issuerRef":{"kind":"ClusterIssuer","name":"ca"}},
			"status":{"notAfter":"2027-03-22T00:00:00Z","renewalTime":"2027-02-20T00:00:00Z","conditions":[{"type":"Ready","status":"True","reason":"Ready"}]}}`,
			toneOK, "ready", map[string]string{"Expires": "2027-03-22T00:00:00Z", "Issuer": "ClusterIssuer/ca", "Names": "a, b, c and 1 more"}},
		{"certificate first time", `{"apiVersion":"cert-manager.io/v1","kind":"Certificate","metadata":{"name":"c"},"spec":{},
			"status":{"conditions":[{"type":"Ready","status":"False","reason":"DoesNotExist"},{"type":"Issuing","status":"True"}]}}`, toneWarn, "being issued", nil},
		{"certificate expired", `{"apiVersion":"cert-manager.io/v1","kind":"Certificate","metadata":{"name":"c"},"spec":{},
			"status":{"notAfter":"2026-01-01T00:00:00Z","failedIssuanceAttempts":3,"conditions":[{"type":"Ready","status":"False","reason":"Expired","message":"Certificate expired on 2026"},{"type":"Issuing","status":"True"}]}}`,
			toneBad, "not ready", map[string]string{"Ready": "bad:False Expired", "Failed attempts": "warn:3"}},
		{"request denied", `{"apiVersion":"cert-manager.io/v1","kind":"CertificateRequest","metadata":{"name":"r"},"spec":{},"status":{"conditions":[{"type":"Denied","status":"True","reason":"Policy","message":"no"}]}}`, toneBad, "denied", nil},
		{"request issued", `{"apiVersion":"cert-manager.io/v1","kind":"CertificateRequest","metadata":{"name":"r"},"spec":{},"status":{"conditions":[{"type":"Approved","status":"True"},{"type":"Ready","status":"True","reason":"Issued"}]}}`, toneDone, "issued", nil},
		{"request waiting", `{"apiVersion":"cert-manager.io/v1","kind":"CertificateRequest","metadata":{"name":"r"},"spec":{},"status":{"conditions":[{"type":"Ready","status":"False","reason":"Pending"}]}}`, toneWarn, "waiting", nil},
		{"issuer", `{"apiVersion":"cert-manager.io/v1","kind":"Issuer","metadata":{"name":"i"},"spec":{"ca":{"secretName":"root"}},"status":{"conditions":[{"type":"Ready","status":"True"}]}}`,
			toneOK, "ready", map[string]string{"Kind of issuer": "a certificate authority in a Secret", "Secret": "root"}},
		{"cluster issuer broken", `{"apiVersion":"cert-manager.io/v1","kind":"ClusterIssuer","metadata":{"name":"i"},"spec":{"acme":{}},"status":{"conditions":[{"type":"Ready","status":"False","reason":"ErrRegisterACMEAccount","message":"no route"}]}}`,
			toneBad, "not ready", map[string]string{"Says": "no route"}},
		{"snapshot", `{"apiVersion":"snapshot.storage.k8s.io/v1","kind":"VolumeSnapshot","metadata":{"name":"v"},"spec":{"source":{"persistentVolumeClaimName":"data-0"}},"status":{"readyToUse":true,"restoreSize":"6Gi","creationTime":"2026-12-22T10:00:00Z"}}`,
			toneOK, "ready to use", map[string]string{"Claim": "data-0", "Size": "6Gi", "Taken": "2026-12-22T10:00:00Z"}},
		{"snapshot content", `{"apiVersion":"snapshot.storage.k8s.io/v1","kind":"VolumeSnapshotContent","metadata":{"name":"v"},"spec":{"driver":"d"},"status":{"readyToUse":true,"restoreSize":1073741824,"creationTime":1790000000000000000}}`,
			toneOK, "ready to use", map[string]string{"Driver": "d"}},
		{"snapshot failed", `{"apiVersion":"snapshot.storage.k8s.io/v1","kind":"VolumeSnapshot","metadata":{"name":"v"},"spec":{},"status":{"readyToUse":false,"error":{"message":"no driver"}}}`,
			toneBad, "failed", map[string]string{"Error": "bad:no driver"}},
		{"snapshot begun", `{"apiVersion":"snapshot.storage.k8s.io/v1","kind":"VolumeSnapshot","metadata":{"name":"v"},"spec":{}}`, toneWarn, "being taken", nil},
		// Another API's kind of the same name is read as a custom resource.
		{"knative service", `{"apiVersion":"serving.knative.dev/v1","kind":"Service","metadata":{"name":"v"},"spec":{},"status":{"url":"http://x","conditions":[{"type":"Ready","status":"True"}]}}`,
			toneOK, "1 fields", map[string]string{"url": "http://x"}},

		// The generic reader.
		{"mongodb without sharding is healthy", `{"apiVersion":"psmdb.percona.com/v1","kind":"PerconaServerMongoDB","metadata":{"name":"m"},
			"status":{"state":"ready","ready":3,"size":3,"conditions":[{"type":"sharding","status":"False"}],"replsets":{"rs0":{"ready":2,"size":3,"status":"initializing","members":{}}}}}`,
			toneWarn, "ready", map[string]string{"sharding": "False", "replsets.rs0.status": "warn:initializing", "replsets.rs0.ready": "2"}},
		{"cnpg failing over", `{"apiVersion":"postgresql.cnpg.io/v1","kind":"Cluster","metadata":{"name":"c"},"status":{"phase":"Failing over","instances":3,"readyInstances":2}}`, toneWarn, "Failing over", nil},
		{"cnpg healthy", `{"apiVersion":"postgresql.cnpg.io/v1","kind":"Cluster","metadata":{"name":"c"},"status":{"phase":"Cluster in healthy state"}}`, toneOK, "Cluster in healthy state", nil},
		{"cnpg stuck", `{"apiVersion":"postgresql.cnpg.io/v1","kind":"Cluster","metadata":{"name":"c"},"status":{"phase":"Unable to create required cluster objects"}}`, toneBad, "Unable to create required cluster objects", nil},
		{"backup under way", `{"apiVersion":"pxc.percona.com/v1","kind":"PerconaXtraDBClusterBackup","metadata":{"name":"b"},"status":{"state":"Running"}}`, toneWarn, "Running", nil},
		{"backup done", `{"apiVersion":"psmdb.percona.com/v1","kind":"PerconaServerMongoDBBackup","metadata":{"name":"b"},"status":{"state":"ready"}}`, toneOK, "ready", nil},
		{"backup rejected", `{"apiVersion":"psmdb.percona.com/v1","kind":"PerconaServerMongoDBBackup","metadata":{"name":"b"},"status":{"state":"rejected"}}`, toneBad, "rejected", nil},
		{"restore steps", `{"apiVersion":"pxc.percona.com/v1","kind":"PerconaXtraDBClusterRestore","metadata":{"name":"b"},"status":{"state":"Stopping Cluster"}}`, toneWarn, "Stopping Cluster", nil},
		{"restore begins", `{"apiVersion":"pxc.percona.com/v1","kind":"PerconaXtraDBClusterRestore","metadata":{"name":"b"},"status":{"state":"Point-in-time recovering"}}`, toneWarn, "Point-in-time recovering", nil},
		{"not progressing is fine", `{"apiVersion":"x.io/v1","kind":"Thing","metadata":{"name":"b"},"status":{"state":"ready","conditions":[{"type":"Progressing","status":"False","reason":"Done"},{"type":"Degraded","status":"False","reason":"AsExpected"}]}}`, toneOK, "ready", nil},
	} {
		o := k8sTestObj(t, c.doc)
		if o.Tone != c.tone || o.Summary != c.summary {
			t.Errorf("%s: %q/%q, want %q/%q: %+v", c.name, o.Tone, o.Summary, c.tone, c.summary, o.Props)
		}
		for k, want := range c.props {
			tone, val, toned := strings.Cut(want, ":")
			if _, known := k3dToneRank[tone]; !toned || !known {
				tone, val = "", want
			}
			if p, ok := prop(o, k); !ok || p.Value != val || p.Tone != tone {
				t.Errorf("%s: %s = %+v (there: %v), want %q", c.name, k, p, ok, want)
			}
		}
	}
}

// What the operator says first is what a card has room for.
func TestK8sGenericOrder(t *testing.T) {
	m, _ := k8sFixture(t, "pxc-drained")
	o := m.object(k8sUID(m.find("PerconaXtraDBCluster", "default", "kpxc")))
	var keys []string
	for _, p := range o.Props {
		keys = append(keys, p.Key)
	}
	got := strings.Join(keys, " ")
	if !strings.HasPrefix(got, "State ready size haproxy.status haproxy.ready haproxy.size host pxc.status pxc.ready pxc.size") || strings.Contains(got, "Selector") {
		t.Errorf("order: %s", got)
	}
	if o.Tone != toneWarn {
		t.Errorf("tone %q", o.Tone)
	}
}

func TestK8sFixturesReadHealthy(t *testing.T) {
	for name, at := range map[string][2]string{"psmdb-ready": {"PerconaServerMongoDB", "kpsmdb"}, "cnpg-ready": {"Cluster", "kcnpg"}} {
		m, _ := k8sFixture(t, name)
		o := m.object(k8sUID(m.find(at[0], "default", at[1])))
		if o == nil || o.Tone != toneOK {
			t.Errorf("%s: %+v", name, o)
		}
		for _, k := range []string{"EndpointSlice", "Lease", "StorageClass"} {
			for _, it := range m.ofKind(k) {
				if c := m.object(k8sUID(it)); c.Tone != toneOK || len(c.Props) == 0 {
					t.Errorf("%s: %s/%s = %q %+v", name, k, c.Name, c.Tone, c.Props)
				}
			}
		}
	}
}

func TestK8sOperatorsOf(t *testing.T) {
	for name, want := range map[string]string{"pxc-coming-up": "pxc", "pxc-drained": "pxc", "psmdb-ready": "psmdb", "cnpg-ready": "cnpg"} {
		m, _ := k8sFixture(t, name)
		if got := strings.Join(k8sOperatorsOf(m), " "); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
		// The operator's Deployment is enough when it has no cluster yet.
		var rest []k3dRawItem
		for _, it := range m.Items {
			if k8sOperatorOfGroup(k8sGroupOf(&it)) == "" {
				rest = append(rest, it)
			}
		}
		if got := strings.Join(k8sOperatorsOf(&k8sMoment{Items: rest}), " "); got != want {
			t.Errorf("%s without its cluster: %q, want %q", name, got, want)
		}
		k8sNameOperator(m)
		if m.Operator != want || m.Namespace != "default" {
			t.Errorf("%s: named %q in %q", name, m.Operator, m.Namespace)
		}
	}
	m := &k8sMoment{Operator: "ps"}
	if got := k8sOperatorsOf(m); len(got) != 1 || got[0] != "ps" {
		t.Errorf("the frame's own operator is always listed: %v", got)
	}
	keys, dbs := k8sOperatorsOfCRDs("customresourcedefinition.apiextensions.k8s.io/perconapgclusters.pgv2.percona.com\ncustomresourcedefinition.apiextensions.k8s.io/perconapgbackups.pgv2.percona.com\n" +
		"customresourcedefinition.apiextensions.k8s.io/postgresclusters.postgres-operator.crunchydata.com\ncustomresourcedefinition.apiextensions.k8s.io/certificates.cert-manager.io\ncustomresourcedefinition.apiextensions.k8s.io/clusters.postgresql.cnpg.io\n")
	if strings.Join(keys, " ") != "pg cnpg" || strings.Join(dbs, " ") != "perconapgclusters.pgv2.percona.com clusters.postgresql.cnpg.io" {
		t.Errorf("from definitions: %v %v", keys, dbs)
	}
}

// Older collectors wrote the cluster's own resources into every namespace's folder.
func TestK8sCaptureHoldsEachClusterObjectOnce(t *testing.T) {
	data, err := os.ReadFile("testdata/cluster-dump-pg.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	f, err := readOpArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	m := k8sMomentOfArchive(f, "")
	seen := map[string]int{}
	for i := range m.Items {
		seen[k8sUID(&m.Items[i])]++
	}
	for uid, n := range seen {
		if n > 1 {
			t.Errorf("%s is there %d times", uid, n)
		}
	}
	if sc := m.ofKind("StorageClass"); len(sc) == 0 || sc[0].Metadata.Namespace != "" {
		t.Errorf("storage classes: %d", len(sc))
	}
	if ops := k8sOperatorsOf(m); len(ops) != 1 || ops[0] != "pg" {
		t.Errorf("operators %v", ops)
	}
	for file, want := range map[string]string{"ingresses.networking.k8s.io.yaml": "Ingress", "networkpolicies.networking.k8s.io.yaml": "NetworkPolicy",
		"storageclasses.yaml": "StorageClass", "pods.yaml": "Pod", "certificaterequests.cert-manager.io.yaml": "CertificateRequest", "widgets.x.io.yaml": "Widget"} {
		if got := k3dResourceKind("ns/" + file); got != want {
			t.Errorf("%s → %s, want %s", file, got, want)
		}
	}
}

func TestK8sAnotherAPIsKindDoesNotHideABuiltin(t *testing.T) {
	core, _ := k8sKeepItem([]byte(`{"apiVersion":"v1","kind":"Service","metadata":{"name":"web","namespace":"a","uid":"1"}}`), "", "")
	kn, _ := k8sKeepItem([]byte(`{"apiVersion":"serving.knative.dev/v1","kind":"Service","metadata":{"name":"web","namespace":"a","uid":"2"}}`), "", "")
	for _, items := range [][]k3dRawItem{{core, kn}, {kn, core}} {
		if got := (&k8sMoment{Items: items}).find("Service", "a", "web"); got == nil || got.Metadata.UID != "1" {
			t.Errorf("found %+v", got)
		}
	}
}
