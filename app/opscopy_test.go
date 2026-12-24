package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func opsCpLabCase(t testing.TB, name string) *opsCase {
	t.Helper()
	data, err := os.ReadFile(opsLabPath(name + ".tar.gz"))
	if err != nil {
		t.Skip("no lab capture here: ", err)
	}
	f, err := readOpArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	c, err := opsOpen("dump:7", f, "")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func opsCopyFrame(t testing.TB, p *opsCopy) (designDoc, designFrame, map[string]any) {
	t.Helper()
	if !p.OK {
		t.Fatalf("no copy: %s", p.Why)
	}
	sf, err := parseStackFile([]byte(p.File))
	if err != nil {
		t.Fatalf("the file does not parse: %v\n%s", err, p.File)
	}
	if !opsIsCopyFile(sf) {
		t.Fatal("the file does not say it is a copy")
	}
	var doc designDoc
	json.Unmarshal(sf.Design, &doc)
	var spec map[string]any
	for _, f := range doc.Frames {
		if f.Type == "k3d" {
			if err := json.Unmarshal(f.K3DCRSpec, &spec); err != nil {
				t.Fatal(err)
			}
			return doc, f, spec
		}
	}
	t.Fatal("no K3D frame")
	return doc, designFrame{}, nil
}

func opsHasChange(p *opsCopy, key string) *opsChange {
	for i := range p.Changes {
		if p.Changes[i].Key == key {
			return &p.Changes[i]
		}
	}
	return nil
}

// opsNoErrors runs the repository's own checks on the file; what the test machine lacks (Docker, the
// k3d binary, built images) is not the file's fault.
func opsNoErrors(t *testing.T, app *App, p *opsCopy) {
	t.Helper()
	sf, err := parseStackFile([]byte(p.File))
	if err != nil {
		t.Fatal(err)
	}
	plan, design, err := app.planStackFile(context.Background(), sf)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Action != "create" || len(plan.Added) == 0 {
		t.Errorf("plan: %+v", plan)
	}
	var doc designDoc
	json.Unmarshal(design, &doc)
	issues := append([]issue{}, catalogVersionIssues(doc)...)
	cat := loadOperatorCatalog()
	for _, f := range doc.Frames {
		n := 0
		for _, m := range doc.Nodes {
			if m.FrameID == f.ID {
				n++
			}
		}
		issues = append(issues, app.k3dFrameIssues(context.Background(), f, n, cat)...)
		issues = append(issues, seaweedBucketIssues(f.Label, f.SeaweedFSNodeID, f.SeaweedFSBucket, doc)...)
		issues = append(issues, k3dBackupIssues(f, doc)...)
		issues = append(issues, k3dStorageIssues(f, doc)...)
		issues = append(issues, k3dVaultIssues(f, doc, cat, false)...)
		issues = append(issues, k3dPGFeatureIssues(f, doc, cat, false)...)
		issues = append(issues, k3dIssuerIssues(f, doc, cat, false)...)
	}
	for _, n := range doc.Nodes {
		if n.Type == "perfsim" {
			issues = append(issues, perfSimIssues(doc, n)...)
		}
	}
	for _, i := range issues {
		if i.Level == "error" && !strings.Contains(i.Message, "k3d binary") {
			t.Errorf("the validator says: %s", i.Message)
		}
	}
}

func opsCopyApp(t *testing.T) *App {
	app := newTestApp(t)
	app.docker = NewDocker(filepath.Join(t.TempDir(), "no-docker.sock"))
	return app
}

func TestOpsCopyFixtures(t *testing.T) {
	app := opsCopyApp(t)
	for _, name := range opsFixtures {
		c := opsFixture(t, name)
		for _, cl := range c.Clusters() {
			p := opsCopyOf(c, cl.ID, nil, opsMachine{})
			t.Logf("%s %s: ok %v %s %s", name, cl.ID, p.OK, p.Why, p.Says)
			if cl.Obj == nil {
				if p.OK || p.Why == "" {
					t.Errorf("%s: a namespace without a custom resource is copied", cl.ID)
				}
				continue
			}
			_, f, spec := opsCopyFrame(t, p)
			opsNoErrors(t, app, p)
			if k3dCRName(f) != f.Label {
				t.Errorf("the name is changed again by the deploy: %s", f.Label)
			}
			raw, _ := json.Marshal(spec)
			if m := regexp.MustCompile(`(?i)sw-01|pmm-01|credentialsSecret|secretsName|storageClass|pgbackrest-secrets`).FindString(string(raw)); m != "" {
				t.Errorf("%s: %s is still in the copy: %s", name, m, raw)
			}
			// Every field of the capture is on the copy or in the list of changes.
			var was map[string]any
			o, _ := json.Marshal(c.ByRef(cl.Obj).Get("spec"))
			json.Unmarshal(o, &was)
			opsAccounted(t, name, p, was, spec, "")
		}
	}
}

// opsAccounted fails for a field that went without a word.
func opsAccounted(t *testing.T, name string, p *opsCopy, was, now any, at string) {
	said := func(path string) bool {
		for _, ch := range p.Changes {
			for _, x := range ch.Paths {
				x, y := opsNoIndex(x), opsNoIndex(path)
				if x == y || strings.HasPrefix(y, x+".") || strings.HasPrefix(x, y+".") {
					return true
				}
			}
		}
		return false
	}
	switch x := was.(type) {
	case map[string]any:
		n, _ := now.(map[string]any)
		for k, v := range x {
			q := strings.TrimPrefix(at+"."+k, ".")
			if v == nil {
				continue
			}
			if n[k] == nil {
				if m, ok := v.(map[string]any); ok && len(m) == 0 {
					continue
				}
				if l, ok := v.([]any); ok && len(l) == 0 {
					continue
				}
				if !said(q) {
					t.Errorf("%s: %s is gone and nobody says so", name, q)
				}
				continue
			}
			opsAccounted(t, name, p, v, n[k], q)
		}
	case []any:
		n, _ := now.([]any)
		if len(n) != len(x) {
			if !said(at) {
				t.Errorf("%s: %s is shorter and nobody says so", name, at)
			}
			return
		}
		for i := range x {
			opsAccounted(t, name, p, x[i], n[i], at)
		}
	default:
		if opsText1(was) != opsText1(now) && !said(at) {
			t.Errorf("%s: %s is %v instead of %v and nobody says so", name, at, now, was)
		}
	}
}

func opsNoIndex(p string) string { return regexp.MustCompile(`\[[^\]]*\]`).ReplaceAllString(p, "") }

func TestOpsCopyPartial(t *testing.T) {
	c := opsFixture(t, "cluster-dump-partial.tar.gz")
	p := opsCopyOf(c, "default/PerconaXtraDBCluster/cluster1", nil, opsMachine{})
	doc, f, spec := opsCopyFrame(t, p)
	if f.K3DOperatorVer != "1.20.0" || f.K3DOperator != "pxc" || !f.K3DPITR || f.SeaweedFSNodeID == "" || f.PMMNodeID == "" || f.K3DProxy != "haproxy" || f.K3DExposeHAProxy != "loadbalancer" {
		t.Errorf("frame: %+v", f)
	}
	if opsAt(spec, "backup.storages") != nil || opsText1(opsAt(spec, "backup.schedule[0].storageName")) != crStorageName || opsText1(opsAt(spec, "backup.pitr.storageName")) != crStorageName {
		t.Errorf("backup: %v", spec["backup"])
	}
	if opsText1(opsAt(spec, "pxc.volumeSpec.persistentVolumeClaim.resources.requests.storage")) != "5Gi" || opsHasChange(p, "storage") == nil {
		t.Errorf("storage: %v", spec["pxc"])
	}
	types := map[string]int{}
	for _, n := range doc.Nodes {
		types[n.Type]++
	}
	if types["intranet"] != 1 || types["seaweedfs"] != 1 || types["pmm"] != 1 || types["k3d"] != 1 {
		t.Errorf("nodes: %v", types)
	}
	if !strings.HasPrefix(p.File, "# A copy of default/cluster1") || !strings.Contains(p.File, "What was changed, and why") {
		t.Errorf("the file does not say what it is:\n%s", p.File[:300])
	}
	// Without a store and PMM, nothing asks for one.
	o := p.Options
	o.Backup, o.Monitor, o.PerfSim = false, false, true
	p = opsCopyOf(c, p.Cluster, &o, opsMachine{})
	doc, f, spec = opsCopyFrame(t, p)
	if f.SeaweedFSNodeID != "" || f.PMMNodeID != "" || opsText1(opsAt(spec, "backup.pitr.enabled")) != "false" || opsAt(spec, "backup.schedule") != nil || opsText1(opsAt(spec, "pmm.enabled")) != "false" {
		t.Errorf("without a store: %v %v", spec["backup"], spec["pmm"])
	}
	if len(doc.Edges) != 1 || doc.Edges[0].To.Node != "perfsim-01" {
		t.Errorf("edges: %+v", doc.Edges)
	}
	opsNoErrors(t, opsCopyApp(t), p)
}

func TestOpsCopyFitsRequests(t *testing.T) {
	c := opsFixture(t, "cluster-dump.tar.gz") // asks for 200Gi a member
	p := opsCopyOf(c, "demo-db/PerconaXtraDBCluster/cluster1", nil, opsMachine{CPUs: 8, MemGB: 24})
	_, f, spec := opsCopyFrame(t, p)
	if v, _ := opsMemOf(opsAt(spec, "pxc.resources.requests.memory")); v < 128*opsMi || v*3 > float64(f.K3DMemoryGB)*opsGi {
		t.Errorf("memory request %v on %d GiB", opsAt(spec, "pxc.resources"), f.K3DMemoryGB)
	}
	if opsHasChange(p, "fit-memory") == nil || opsHasChange(p, "fit-cpu") != nil {
		t.Errorf("changes: %+v", p.Changes)
	}
}

// A made-up resource with everything K3D cannot be.
const opsHardCR = `{"apiVersion":"v1","kind":"List","items":[
{"apiVersion":"v1","kind":"Node","metadata":{"name":"n1","uid":"n1"},"status":{"nodeInfo":{"kubeletVersion":"v1.29.4-eks-1"}}},
{"apiVersion":"pxc.percona.com/v1","kind":"PerconaXtraDBCluster","metadata":{"name":"orders-production-cluster-eu","namespace":"shop","uid":"u1"},
"spec":{"crVersion":"1.19.1","vaultSecretName":"keyring","secretsName":"s","upgradeOptions":{"apply":"8.0-recommended"},
"pxc":{"size":5,"image":"registry.corp.example:5000/mirror/percona/percona-xtradb-cluster:8.0.42-33.1","schedulerName":"x",
"imagePullSecrets":[{"name":"pull"}],"nodeSelector":{"disk":"nvme"},"tolerations":[{"key":"db","operator":"Exists"}],
"affinity":{"antiAffinityTopologyKey":"topology.kubernetes.io/zone"},"envVarsSecret":"e",
"configuration":"[mysqld]\ninnodb_buffer_pool_size=96G\ngcache.size=8G\nmax_connections=500\nwsrep_sst_auth_password=hunter2\n",
"resources":{"requests":{"memory":"128Gi","cpu":"16"},"limits":{"memory":"128Gi","cpu":"16"}},
"replicationChannels":[{"name":"to-dr","isSource":true}],
"sidecars":[{"name":"agent","image":"corp/agent:1"}],
"volumeSpec":{"persistentVolumeClaim":{"storageClassName":"gp3","resources":{"requests":{"storage":"2Ti"}}}}},
"haproxy":{"enabled":true,"size":3,"exposePrimary":{"enabled":true,"type":"LoadBalancer","annotations":{"aws":"x"},"loadBalancerSourceRanges":["10.0.0.0/8"]}}}}]}`

func opsHardCase(t *testing.T) *opsCase {
	t.Helper()
	y, err := yaml.JSONToYAML([]byte(opsHardCR))
	if err != nil {
		t.Fatal(err)
	}
	c, err := opsOpen("dump:9", opFiles{"shop/perconaxtradbclusters.pxc.percona.com.yaml": y}, "2026-12-01T10:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestOpsCopyHard(t *testing.T) {
	c := opsHardCase(t)
	p := opsCopyOf(c, c.Clusters()[0].ID, nil, opsMachine{CPUs: 8, MemGB: 32})
	_, f, spec := opsCopyFrame(t, p)
	if f.K3DOperatorVer != "1.19.1" || f.Label != "orders-production-clus" {
		t.Errorf("%s %s", f.K3DOperatorVer, f.Label)
	}
	pxc := spec["pxc"].(map[string]any)
	for _, k := range []string{"nodeSelector", "tolerations", "schedulerName", "imagePullSecrets", "envVarsSecret", "replicationChannels", "sidecars"} {
		if pxc[k] != nil {
			t.Errorf("%s is still there", k)
		}
	}
	for _, k := range []string{"place", "secrets", "link", "sidecar", "net", "registry", "limit", "setting", "storage", "upgrade", "vault", "literal", "class", "apart", "name"} {
		if opsHasChange(p, k) == nil {
			t.Errorf("no change %q in the list", k)
		}
	}
	if pxc["image"] != "docker.io/percona/percona-xtradb-cluster:8.0.42-33.1" {
		t.Errorf("image %v", pxc["image"])
	}
	conf := opsText1(pxc["configuration"])
	if strings.Contains(p.File, "hunter2") || !strings.Contains(conf, "max_connections=500") {
		t.Errorf("configuration: %s", conf)
	}
	// 96 of 128 GiB is three quarters, and has to stay so.
	lim, _ := opsMemOf(opsAt(pxc, "resources.limits.memory"))
	m := opsPoolSetting.FindStringSubmatch(conf)
	if m == nil || lim == 0 {
		t.Fatalf("limit %v, configuration %s", lim, conf)
	}
	if r := opsCpUnit(m[2], m[3]) / lim; r < 0.74 || r > 0.76 {
		t.Errorf("the buffer pool is %.2f of its limit", r)
	}
	if s := opsText1(opsAt(pxc, "volumeSpec.persistentVolumeClaim.resources.requests.storage")); s != "16Gi" {
		t.Errorf("a volume of %s cannot hold a gcache of 8G twice", s)
	}
	// With a vault, the frame has an OpenBao node.
	o := p.Options
	o.Vault = true
	p = opsCopyOf(c, p.Cluster, &o, opsMachine{})
	if _, f, _ = opsCopyFrame(t, p); !f.K3DVaultEncryption || f.OpenBaoNodeID == "" {
		t.Errorf("no vault: %+v", f)
	}
}

func TestOpsCopyLab(t *testing.T) {
	l, _ := filepath.Glob(opsLabPath("*.tar.gz"))
	if len(l) == 0 {
		t.Skip("no lab captures here")
	}
	app := opsCopyApp(t)
	for _, f := range l {
		name := strings.TrimSuffix(filepath.Base(f), ".tar.gz")
		c := opsCpLabCase(t, name)
		for _, cl := range c.Clusters() {
			if cl.Obj == nil {
				continue
			}
			p := opsCopyOf(c, cl.ID, nil, opsMachine{})
			_, _, spec := opsCopyFrame(t, p)
			opsNoErrors(t, app, p)
			var was map[string]any
			o, _ := json.Marshal(c.ByRef(cl.Obj).Get("spec"))
			json.Unmarshal(o, &was)
			opsAccounted(t, name, p, was, spec, "")
			t.Logf("%s: %s", name, p.Says)
			if dir := os.Getenv("OPS_COPY_OUT"); dir != "" {
				os.WriteFile(filepath.Join(dir, name+".stack.yaml"), []byte(p.File), 0o644)
			}
		}
	}
}

func TestOpsCopyNearest(t *testing.T) {
	list := []string{"v1.37.3-k3s1", "v1.36.7-k3s1", "v1.36.4-k3s1", "v1.35.11-k3s1", "v1.33.13-k3s1"}
	for want, is := range map[string]string{"v1.36.5+k3s1": "v1.36.4-k3s1", "v1.29.4-eks-1": "v1.33.13-k3s1", "v1.34.2": "v1.35.11-k3s1", "v1.40.0": "v1.37.3-k3s1"} {
		if got, _ := opsNearest(list, want); got != is {
			t.Errorf("nearest to %s: %s, want %s", want, got, is)
		}
	}
	if _, ok := opsNearest(list, "main"); ok {
		t.Error("main is no version")
	}
}

// What the deploy decides goes into the given spec; what cr.yaml merely ships does not.
func TestK3DCRWithSpec(t *testing.T) {
	ship, err := os.ReadFile("testdata/cr-psmdb-1.23.0.yaml")
	if err != nil {
		t.Skip(err)
	}
	none := func(string) {}
	if out, _ := k3dCRWithSpec(ship, designFrame{K3DOperator: "psmdb"}, none); string(out) != string(ship) {
		t.Error("a frame without a spec changes cr.yaml")
	}
	s3 := &crS3{Bucket: "b", Region: "r", EndpointURL: "http://sw:8333", Secret: "x-backup-s3"}
	cr := psmdbTransform(string(ship), psmdbOptions{Name: "x", S3: s3, PMMHost: "pmm:8443"})
	f := designFrame{K3DOperator: "psmdb", PMMNodeID: "p", SeaweedFSNodeID: "s", K3DCRSpec: json.RawMessage(`{"image":"i:1","replsets":[{"name":"rs0","size":5}],"pmm":{"enabled":false,"querySource":"profiler"}}`)}
	out, err := k3dCRWithSpec([]byte(cr), f, none)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]string{"metadata.name": "x", "spec.image": "i:1", "spec.replsets[0].size": "5", "spec.pmm.enabled": "true", "spec.pmm.serverHost": "pmm:8443",
		"spec.pmm.querySource": "profiler", "spec.backup.storages.seaweedfs.s3.bucket": "b", "spec.secrets.users": "x-secrets", "spec.sharding": "", "spec.logcollector": ""} {
		if got := opsText1(opsAt(doc, p)); got != want {
			t.Errorf("%s = %q, want %q", p, got, want)
		}
	}
	f.K3DCRSpec = json.RawMessage(`{"apiVersion":"x","spec":{}}`)
	if l := k3dCRSpecIssues(f); len(l) != 1 || l[0].Level != "error" {
		t.Errorf("a whole object is taken for a spec: %+v", l)
	}
}
