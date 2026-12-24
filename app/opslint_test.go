package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

// lintPatched opens a fixture after its files were changed: a real capture with one setting made wrong.
func lintPatched(t testing.TB, name string, change func(f opFiles)) *opsCase {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	f, err := readOpArchive(data)
	if err != nil {
		t.Fatal(err)
	}
	return lintFrom(t, f, change)
}

func lintFrom(t testing.TB, f opFiles, change func(f opFiles)) *opsCase {
	t.Helper()
	if change != nil {
		change(f)
	}
	c, err := opsOpen("dump:1", f, "")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// lintEdit changes the first object of a kind in a file: path → value, nil to take it out.
func lintEdit(t testing.TB, f opFiles, file string, set map[string]any) {
	t.Helper()
	var l map[string]any
	if err := yaml.Unmarshal(f[file], &l); err != nil || len(opsList(l["items"])) == 0 {
		t.Fatalf("%s: %v", file, err)
	}
	items := l["items"].([]any)
	for p, v := range set {
		all := []any{items[0]}
		if rest, ok := strings.CutPrefix(p, "*."); ok { // every object of the file
			p, all = rest, items
		}
		for _, it := range all {
			lintPut(t, it, opsSteps(p), v)
		}
	}
	b, err := yaml.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	f[file] = b
}

func lintPut(t testing.TB, at any, steps []string, v any) {
	t.Helper()
	for i, s := range steps {
		last := i == len(steps)-1
		if strings.HasPrefix(s, "[") {
			if at = opsAt(at, s); at == nil {
				t.Fatalf("no %s in %v", s, steps)
			}
			continue
		}
		m, ok := at.(map[string]any)
		if !ok {
			t.Fatalf("%v is no object at %s", steps, s)
		}
		switch {
		case last && v == nil:
			delete(m, s)
		case last:
			m[s] = v
		default:
			if m[s] == nil {
				m[s] = map[string]any{}
			}
			at = m[s]
		}
	}
}

// opsStatesFiles turns a capture of Kubernetes States' tests (objects.json) into an archive's files.
func opsStatesFiles(t testing.TB, name string) opFiles {
	t.Helper()
	data, err := os.ReadFile("testdata/k8sstates/" + name)
	if err != nil {
		t.Fatal(err)
	}
	z, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	f := opFiles{}
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		if err != nil {
			break
		}
		if filepath.Base(h.Name) != "objects.json" {
			continue
		}
		b, _ := io.ReadAll(r)
		var l struct{ Items []map[string]any }
		if err := json.Unmarshal(b, &l); err != nil {
			t.Fatal(err)
		}
		by := map[string][]any{}
		for _, it := range l.Items {
			md := it["metadata"].(map[string]any)
			delete(md, "managedFields")
			ns, _ := md["namespace"].(string)
			if ns == "" {
				ns = "cluster-scope"
			}
			kind := strings.ToLower(it["kind"].(string))
			file := ns + "/" + kind + "s.yaml"
			if strings.HasSuffix(kind, "class") {
				file = ns + "/" + kind + "es.yaml"
			}
			by[file] = append(by[file], it)
		}
		for file, items := range by {
			y, err := yaml.Marshal(map[string]any{"apiVersion": "v1", "items": items, "kind": "List"})
			if err != nil {
				t.Fatal(err)
			}
			f[file] = y
		}
	}
	return f
}

func opsAddItem(f opFiles, file, item string) {
	if len(f[file]) == 0 {
		f[file] = []byte("apiVersion: v1\nitems:\nkind: List\n")
	}
	f[file] = bytes.Replace(f[file], []byte("items:\n"), []byte("items:\n"+strings.TrimPrefix(item, "\n")), 1)
}

func opsLintIDs(c *opsCase) (out []string) {
	for _, x := range c.Lints() {
		if !slices.Contains(out, x.ID) {
			out = append(out, x.ID)
		}
	}
	return out
}

func opsLintByID(c *opsCase, id string) (out []opsLint) {
	for _, x := range c.Lints() {
		if x.ID == id {
			out = append(out, x)
		}
	}
	return out
}

func opsLintShow(t *testing.T, c *opsCase) {
	for _, x := range c.Lints() {
		at := ""
		if x.Cite != nil {
			at = fmt.Sprintf("%s:%d", x.Cite.File, x.Cite.Line)
		}
		t.Logf("  %s | %s | %s\n      %s = %q, better %q (%s)", x.ID, x.Title, x.Detail, x.Field, x.Value, x.Better, at)
	}
	for _, r := range opsLintAll(c).Rules {
		if r.State == "unjudged" {
			t.Logf("  not judged: %s: %s", r.ID, r.Why)
		}
	}
}

func TestOpsLintMatrixData(t *testing.T) {
	m := opsMatrix()
	if _, err := time.Parse("2006-01-02", m.Read); err != nil {
		t.Error(err)
	}
	seen := map[string]bool{}
	for _, r := range m.Releases {
		k := r.Operator + " " + r.Release
		if seen[k] || len(r.Source) == 0 || !strings.HasPrefix(r.Source[0], "https://raw.githubusercontent.com/") || r.page() == "" {
			t.Errorf("%s: twice, or without a source", k)
		}
		seen[k] = true
		if len(r.versions()) == 0 && len(r.Kubernetes) != 2 {
			t.Errorf("%s says nothing", k)
		}
		for _, tag := range r.Database {
			if opsDBVersion(tag) == "" || opsLintSeries(r.Operator, opsDBVersion(tag)) == "" {
				t.Errorf("%s: %q names no version", k, tag)
			}
		}
		for _, tag := range r.Recommended {
			if !slices.Contains(r.Database, tag) {
				t.Errorf("%s recommends %s and does not offer it", k, tag)
			}
		}
		if len(r.Kubernetes) == 2 && compareVersions(r.Kubernetes[0], r.Kubernetes[1]) > 0 {
			t.Errorf("%s: %v", k, r.Kubernetes)
		}
	}
	for _, x := range []struct{ eng, v string }{{"pxc", "1.20.0"}, {"ps", "1.3.0"}, {"psmdb", "1.23.0"}, {"pg", "3.0.0"}, {"cnpg", "1.30.1"}, {"pgo", "5.8.10"}, {"everest", "1.18.0"}} {
		if opsReleaseOf(x.eng, x.v) == nil {
			t.Errorf("%s %s is not in the matrix", x.eng, x.v)
		}
	}
	if opsReleaseOf("pxc", "9.9.9") != nil || opsReleaseOf("pxc", "") != nil {
		t.Error("a release that is not there gives a judgement")
	}
	// The repository's own cr.yaml of a release is what the data says of it.
	for file, x := range map[string][2]string{"cr-ps-1.3.0.yaml": {"ps", "1.3.0"}, "cr-psmdb-1.23.0.yaml": {"psmdb", "1.23.0"}} {
		b, err := os.ReadFile("testdata/" + file)
		if err != nil {
			t.Fatal(err)
		}
		var cr map[string]any
		if err := yaml.Unmarshal(b, &cr); err != nil {
			t.Fatal(err)
		}
		d := opsDefaultsOf(x[0], x[1])
		for k, v := range d.Set {
			got := opsAt(cr, "spec."+strings.Replace(k, "[]", "[0]", 1))
			if !opsSameValue(got, v) {
				t.Errorf("%s: %s is %v, the data says %v", file, k, got, v)
			}
		}
	}
	if d := opsDefaultsOf("pxc", "1.14.1"); d == nil || d.Set["allowUnsafeConfigurations"] != false || d.Set["crVersion"] != "1.14.1" {
		t.Error("a release is not built on the one before it")
	}
	if d := opsDefaultsOf("pxc", "1.20.0"); d.Set["allowUnsafeConfigurations"] != nil || d.Set["pxc.size"] != 3 {
		t.Errorf("a line that went is still there: %v", d.Set)
	}
}

func TestOpsLintVersions(t *testing.T) {
	for tag, want := range map[string]string{"2.7.0-ppg17.5.2-postgres": "17.5.2", "ubi9-17.12-2647": "17.12", "8.4.8-8.1": "8.4.8-8.1", "8.0.12-4-multi": "8.0.12-4", "19.0-system-trixie": "19.0", "18": "18", "latest": ""} {
		if got := opsDBVersion(tag); got != want {
			t.Errorf("%s: %q, want %q", tag, got, want)
		}
	}
	for tag, want := range map[string]string{"1.20.0": "1.20.0", "v1.30.1": "1.30.1", "ubi9-5.8.10-0": "5.8.10", "main": "", "1.20.0-debug": "1.20.0"} {
		if got := opsVersionOf(tag); got != want {
			t.Errorf("%s: %q, want %q", tag, got, want)
		}
	}
	if opsLintImageTag("docker.io/percona/pxc:8.4.8-8.1@sha256:0f") != "8.4.8-8.1" || opsLintImageTag("host:5000/pxc") != "" {
		t.Error("the tag of an image")
	}
	low, high, what := opsReleaseOf("pxc", "1.20.0").kubeRange("OpenShift")
	if low != "1.31" || high != "1.34" || !strings.Contains(what, "OpenShift 4.18 to 4.21") {
		t.Error(low, high, what)
	}
}

// Every address of the documentation is one of the projects' own.
func TestOpsLintDocs(t *testing.T) {
	ok := regexp.MustCompile(`^https://(docs\.percona\.com|github\.com/(cloudnative-pg|openeverest)|access\.crunchydata\.com|kubernetes\.io)/\S+$`)
	for _, r := range opsLintRules {
		if len(opsLintDocs[r.Topic]) == 0 || r.Says == "" || r.ID == "" {
			t.Errorf("%s has no documentation or no sentence", r.ID)
		}
	}
	for topic, m := range opsLintDocs {
		for eng, u := range m {
			if !ok.MatchString(u) {
				t.Errorf("%s %s: %s", topic, eng, u)
			}
		}
	}
}

// opsLintLabs are the real captures, when they are on this machine.
func opsLintLabs(t *testing.T) map[string]*opsCase {
	out := map[string]*opsCase{}
	files, _ := filepath.Glob(opsLabPath("*.tar.gz"))
	for _, p := range files {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		f, err := readOpArchive(data)
		if err != nil {
			t.Error(err)
			continue
		}
		c, err := opsOpen("dump:1", f, "")
		if err != nil {
			t.Error(p, err)
			continue
		}
		out[strings.TrimSuffix(filepath.Base(p), ".tar.gz")] = c
	}
	return out
}

// Whatever a capture says, a result has its parts, its line shows the claim, and nothing secret leaves.
func opsLintSound(t *testing.T, name string, c *opsCase) {
	t.Helper()
	secret := regexp.MustCompile(`(?i)password\s*[=:]\s*[^\s*"'•<]{3}`)
	for _, x := range c.Lints() {
		if x.ID == "" || x.Title == "" || x.Detail == "" || x.Field == "" || x.Better == "" || x.Doc == "" || x.Obj == nil || x.Severity != "note" || x.Cluster == "" {
			t.Errorf("%s: a part is missing: %+v", name, x)
		}
		if x.Cite == nil || x.Cite.Line == 0 || x.Cite.Claim == "" || len(x.Cite.Excerpt) == 0 {
			t.Errorf("%s: %s cites nothing: %+v", name, x.ID, x.Cite)
		}
		if strings.Contains(x.Title+x.Detail+x.Better, "\u2014") || strings.Contains(x.Title+x.Detail, "%!") {
			t.Errorf("%s: %s", name, x.Title+x.Detail)
		}
	}
	t0 := time.Now()
	v := opsConfigOf(c)
	took := time.Since(t0)
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if secret.Match(b) {
		t.Errorf("%s: a password: %s", name, secret.Find(b))
	}
	for _, one := range v.Clusters {
		lines := c.Lines(c.ByRef(one.Obj).File)
		n := map[string]int{}
		for _, r := range one.Rows {
			n[r.State]++
			key := r.Path[strings.LastIndexAny(r.Path, ".")+1:]
			if i := strings.IndexByte(key, '['); i > 0 {
				key = key[:i]
			}
			if r.Cite != nil && r.Cite.Line > 0 && !strings.Contains(lines[r.Cite.Line-1], key) {
				t.Errorf("%s: %s is not on line %d: %q", name, r.Path, r.Cite.Line, lines[r.Cite.Line-1])
			}
			if r.State == opsRowAbsent && r.Value != "" || r.State != opsRowAbsent && r.Cite == nil || r.Group == "" {
				t.Errorf("%s: %+v", name, r)
			}
		}
		set := 0
		if one.Settings != nil {
			set = len(one.Settings.Rows)
		}
		t.Logf("%s %s: %d rows %v, %d ConfigMaps, %d settings, %d kB in %s; %s", name, one.Cluster, len(one.Rows), n, len(one.Maps), set, len(b)>>10, took, one.Compared)
	}
}

func TestOpsLintReal(t *testing.T) {
	all := opsLintLabs(t)
	for _, n := range opsFixtures {
		all[n] = opsFixture(t, n)
	}
	all["cnpg-ready"] = lintFrom(t, opsStatesFiles(t, "cnpg-ready.tgz"), nil)
	all["pgo"] = lintFrom(t, opsPGOFiles(t), nil)
	all["ps, cr.yaml"] = lintFrom(t, opsPSFiles(t), nil)
	all["everest"] = lintFrom(t, opsEverestFiles(t), nil)
	for _, n := range whySortedKeys(all) {
		t0 := time.Now()
		all[n].Lints()
		t.Logf("== %s (%s)", n, time.Since(t0))
		opsLintShow(t, all[n])
		opsLintSound(t, n, all[n])
	}
}

const (
	lintPXCFile   = "default/perconaxtradbclusters.pxc.percona.com.yaml"
	lintPSMDBFile = "default/perconaservermongodbs.psmdb.percona.com.yaml"
	lintPGFile    = "default/perconapgclusters.pgv2.percona.com.yaml"
	lintCNPGFile  = "default/clusters.yaml"
)

// opsPSFiles is a small capture of Percona Server for MySQL: the release's own cr.yaml, applied.
func opsPSFiles(t testing.TB) opFiles {
	b, err := os.ReadFile("testdata/cr-ps-1.3.0.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var cr map[string]any
	if err := yaml.Unmarshal(b, &cr); err != nil {
		t.Fatal(err)
	}
	lintPut(t, cr, []string{"metadata", "namespace"}, "default")
	lintPut(t, cr, []string{"metadata", "uid"}, "ps-1")
	one := func(items ...any) []byte {
		y, _ := yaml.Marshal(map[string]any{"apiVersion": "v1", "items": items, "kind": "List"})
		return y
	}
	dep := map[string]any{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": map[string]any{"name": "percona-server-mysql-operator", "namespace": "default", "uid": "dep-1"},
		"spec": map[string]any{"template": map[string]any{"spec": map[string]any{"containers": []any{map[string]any{"name": "manager", "image": "percona/percona-server-mysql-operator:1.3.0"}}}}}}
	nodes := []any{}
	for _, n := range []string{"a", "b", "c"} {
		nodes = append(nodes, map[string]any{"apiVersion": "v1", "kind": "Node", "metadata": map[string]any{"name": n, "uid": "node-" + n, "labels": map[string]any{"kubernetes.io/hostname": n}},
			"status": map[string]any{"nodeInfo": map[string]any{"kubeletVersion": "v1.35.2", "osImage": "Ubuntu 24.04"}}})
	}
	return opFiles{"default/perconaservermysqls.yaml": one(cr), "default/deployments.yaml": one(dep), "nodes.yaml": one(nodes...)}
}

// opsEverestFiles is a small capture of OpenEverest with a PXC cluster, its storage and the operators.
func opsEverestFiles(t testing.TB) opFiles {
	f := opsPSFiles(t)
	delete(f, "default/perconaservermysqls.yaml")
	f["default/databaseclusters.yaml"] = []byte(`apiVersion: v1
items:
- apiVersion: everest.percona.com/v1alpha1
  kind: DatabaseCluster
  metadata:
    name: orders
    namespace: default
    uid: dbc-1
  spec:
    backup:
      pitr:
        enabled: true
        backupStorageName: minio
      schedules:
      - backupStorageName: minio
        enabled: true
        name: daily
        schedule: 0 0 * * *
    engine:
      crVersion: 1.20.0
      replicas: 3
      resources:
        cpu: "1"
        memory: 2G
      storage:
        class: standard
        size: 25Gi
      type: pxc
      version: 8.4.8-8.1
    podSchedulingPolicyName: everest-default-mysql
    proxy:
      replicas: 3
      resources:
        cpu: "1"
        memory: 1G
      type: haproxy
  status:
    recommendedCRVersion: 1.20.0
    status: ready
kind: List
`)
	f["default/backupstorages.yaml"] = []byte(`apiVersion: v1
items:
- apiVersion: everest.percona.com/v1alpha1
  kind: BackupStorage
  metadata:
    name: minio
    namespace: default
    uid: bs-1
  spec:
    bucket: backups
    credentialsSecretName: minio-keys
    type: s3
kind: List
`)
	lintEdit(t, f, "default/deployments.yaml", map[string]any{"metadata.name": "percona-xtradb-cluster-operator", "spec.template.spec.containers[0].image": "percona/percona-xtradb-cluster-operator:1.20.0"})
	f["everest-system/deployments.yaml"] = bytes.ReplaceAll(bytes.ReplaceAll(bytes.ReplaceAll(f["default/deployments.yaml"], []byte("percona-xtradb-cluster-operator:1.20.0"), []byte("everest-operator:1.18.0")),
		[]byte("name: percona-xtradb-cluster-operator"), []byte("name: everest-operator")), []byte("namespace: default"), []byte("namespace: everest-system"))
	f["everest-system/deployments.yaml"] = bytes.ReplaceAll(f["everest-system/deployments.yaml"], []byte("dep-1"), []byte("dep-2"))
	return f
}

// opsPGOFiles is Crunchy's operator from a recording of a real cluster: the first state of each object.
func opsPGOFiles(t testing.TB) opFiles {
	data, err := os.ReadFile("testdata/k8sstates/rec-pgo-ops.tgz")
	if err != nil {
		t.Fatal(err)
	}
	z, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	f := opFiles{}
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		if err != nil {
			return f
		}
		kind, ok := strings.CutSuffix(filepath.Base(h.Name), ".watch")
		if !ok || kind == "events" {
			continue
		}
		b, _ := io.ReadAll(r)
		seen := map[string]bool{}
		by := map[string][]any{}
		for _, l := range strings.Split(string(b), "\n") {
			_, l, _ = strings.Cut(l, " ")
			var x struct{ Object map[string]any }
			if json.Unmarshal([]byte(l), &x) != nil || x.Object == nil {
				continue
			}
			md, _ := x.Object["metadata"].(map[string]any)
			ns, name := opsText1(md["namespace"]), opsText1(md["name"])
			if name == "" || seen[ns+"/"+name] {
				continue
			}
			seen[ns+"/"+name] = true
			by[firstNonEmpty(ns, "cluster-scope")] = append(by[firstNonEmpty(ns, "cluster-scope")], x.Object)
		}
		for ns, items := range by {
			y, _ := yaml.Marshal(map[string]any{"apiVersion": "v1", "items": items, "kind": "List"})
			f[ns+"/"+kind+".yaml"] = y
		}
	}
}

// Each rule on a real capture that was changed by one setting: it must fire there, and not before.
func TestOpsLintRulesFire(t *testing.T) {
	type edit map[string]any
	fixture := func(name string) func() opFiles {
		return func() opFiles {
			data, err := os.ReadFile("testdata/" + name)
			if err != nil {
				t.Fatal(err)
			}
			f, err := readOpArchive(data)
			if err != nil {
				t.Fatal(err)
			}
			return f
		}
	}
	bases := map[string]func() opFiles{
		"pxc": fixture("cluster-dump-pxc.tar.gz"), "psmdb": fixture("cluster-dump-psmdb.tar.gz"), "pg": fixture("cluster-dump-pg.tar.gz"),
		"cnpg": func() opFiles { return opsStatesFiles(t, "cnpg-ready.tgz") }, "ps": func() opFiles { return opsPSFiles(t) }, "everest": func() opFiles { return opsEverestFiles(t) }, "pgo": func() opFiles { return opsPGOFiles(t) },
	}
	crs := map[string]string{"pxc": lintPXCFile, "psmdb": lintPSMDBFile, "pg": lintPGFile, "cnpg": lintCNPGFile, "ps": "default/perconaservermysqls.yaml", "everest": "default/databaseclusters.yaml", "pgo": "default/postgresclusters.yaml"}
	const pdbs, deps = "default/poddisruptionbudgets.yaml", "default/deployments.yaml"
	files, plain := map[string]opFiles{}, map[string]*opsCase{}
	for _, x := range []struct {
		base, id string
		file     string // "" the custom resource
		set      edit   // it fires with this …
		quiet    edit   // … and not with this (nil: not on the capture as it is)
		says     string // a piece of its title
		field    string
	}{
		{"pxc", "upgrade-auto", "", edit{"spec.upgradeOptions.apply": "Recommended"}, edit{"spec.upgradeOptions.apply": "Never"}, "Automatic upgrades are on", "spec.upgradeOptions.apply"},
		{"ps", "upgrade-auto", "", edit{"spec.upgradeOptions.apply": "8.4-latest"}, nil, "Automatic", "spec.upgradeOptions.apply"},
		{"psmdb", "upgrade-auto", "", edit{"spec.upgradeOptions.apply": "8.0-recommended"}, edit{"spec.upgradeOptions": nil}, "Automatic", "spec.upgradeOptions.apply"},
		{"pxc", "unsafe-flags", "", edit{"spec.unsafeFlags": map[string]any{"pxcSize": true, "tls": false}}, edit{"spec.unsafeFlags": map[string]any{"pxcSize": false}}, "pxcSize", "spec.unsafeFlags.pxcSize"},
		{"psmdb", "unsafe-flags", "", edit{"spec.allowUnsafeConfigurations": true}, edit{"spec.allowUnsafeConfigurations": false}, "All safety checks", "spec.allowUnsafeConfigurations"},
		{"everest", "unsafe-flags", "", edit{"spec.allowUnsafeConfiguration": true}, nil, "All safety checks", "spec.allowUnsafeConfiguration"},
		{"pxc", "members", "", edit{"spec.pxc.size": 4}, edit{"spec.pxc.size": 5}, "even number of votes: 4", "spec.pxc.size"},
		{"pxc", "members", "", edit{"spec.pxc.size": 1}, nil, "one member", "spec.pxc.size"},
		{"psmdb", "members", "", edit{"spec.replsets[name=rs0].size": 2}, edit{"spec.replsets[name=rs0].size": 2, "spec.replsets[name=rs0].arbiter.enabled": true}, "two members and no arbiter", "spec.replsets[name=rs0].size"},
		{"ps", "members", "", edit{"spec.mysql.size": 4}, edit{"spec.mysql.size": 4, "spec.mysql.clusterType": "async"}, "even number", "spec.mysql.size"},
		{"pg", "members", "", edit{"spec.instances[name=instance1].replicas": 1}, edit{"spec.instances[name=instance1].replicas": 4}, "one member", "spec.instances[name=instance1].replicas"},
		{"cnpg", "members", "", edit{"spec.instances": 2}, nil, "two members", "spec.instances"},
		{"everest", "members", "", edit{"spec.engine.replicas": 2}, nil, "two members", "spec.engine.replicas"},
		{"pgo", "members", "", edit{"spec.instances[name=instance1].replicas": 1}, nil, "one member", "spec.instances[name=instance1].replicas"},
		{"pgo", "paused", "", edit{"spec.shutdown": true}, nil, "The cluster is paused", "spec.shutdown"},
		{"pgo", "paused", "", edit{"spec.paused": true}, nil, "leave this cluster alone", "spec.paused"},
		{"pgo", "backup-no-storage", "", edit{"spec.backups.pgbackrest.repos[0].volume": nil}, nil, "has no place to write to", "spec.backups.pgbackrest.repos[name=repo1]"},
		{"psmdb", "no-limits", "", edit{"spec.replsets[0].resources": nil, "spec.replsets[0].name": "rs1"}, nil, "pods of the replica set rs1 have no memory", "spec.replsets[name=rs1].resources.limits.memory"},
		{"ps", "no-limits", "", edit{"spec.mysql.resources.limits.cpu": nil}, nil, "The mysql pods have no CPU limit", "spec.mysql.resources.limits.cpu"},
		{"everest", "no-limits", "", edit{"spec.engine.resources.memory": nil}, nil, "database pods have no memory limit", "spec.engine.resources.memory"},
		{"ps", "requests-low", "", edit{"spec.mysql.resources.requests.memory": "1Gi"}, nil, "ask for 1Gi memory and may use 8Gi", "spec.mysql.resources.requests.memory"},
		{"ps", "anti-affinity-off", "", edit{"spec.mysql.affinity.antiAffinityTopologyKey": "none"}, nil, "Nothing keeps the mysql pods", "spec.mysql.affinity.antiAffinityTopologyKey"},
		{"ps", "anti-affinity-nodes", "", edit{"spec.mysql.size": 5}, nil, "5 mysql pods must be on different nodes, and there are 3 nodes", "spec.mysql.affinity.antiAffinityTopologyKey"},
		{"ps", "anti-affinity-nodes", "", edit{"spec.mysql.affinity.antiAffinityTopologyKey": "topology.kubernetes.io/zone"}, edit{"spec.mysql.affinity.antiAffinityTopologyKey": "none"}, "must be on different places", "spec.mysql.affinity.antiAffinityTopologyKey"},
		{"pxc", "finalizer-deletes", "", edit{"metadata.finalizers": []any{"percona.com/delete-pxc-pods-in-order", "percona.com/delete-pxc-pvc"}}, edit{"metadata.finalizers": []any{"percona.com/delete-ssl"}}, "deletes its volumes", "metadata.finalizers"},
		{"pg", "finalizer-deletes", "", edit{"metadata.finalizers": []any{"percona.com/delete-backups"}}, nil, "deletes its backups", "metadata.finalizers"},
		{"psmdb", "finalizer-deletes", "", edit{"metadata.finalizers": []any{"percona.com/delete-pitr-chunks"}}, nil, "point-in-time", "metadata.finalizers"},
		{"pxc", "paused", "", edit{"spec.pause": true}, edit{"spec.pause": false}, "paused", "spec.pause"},
		{"cnpg", "paused", "", edit{"metadata.annotations": map[string]any{"cnpg.io/hibernation": "on"}}, nil, "paused", "metadata.annotations.cnpg.io/hibernation"},
		{"everest", "paused", "", edit{"spec.paused": true}, nil, "paused", "spec.paused"},
		{"psmdb", "backup-no-storage", "", edit{"spec.backup.storages": nil}, nil, "switched on and have no storage", "spec.backup.storages"},
		{"pxc", "backup-no-storage", "", edit{"spec.backup.schedule[0].storageName": "gone"}, nil, "a storage that does not exist", "spec.backup.schedule[0].storageName"},
		{"pg", "backup-no-storage", "", edit{"spec.backups.pgbackrest.repos[0].s3": nil}, nil, "has no place to write to", "spec.backups.pgbackrest.repos[name=repo1]"},
		{"everest", "backup-no-storage", "", edit{"spec.backup.schedules[0].backupStorageName": "gone"}, nil, "does not exist", "spec.backup.schedules[0].backupStorageName"},
		{"pxc", "backup-no-secret", "", edit{"spec.backup.storages.seaweedfs.s3.credentialsSecret": nil}, nil, "names no Secret", "spec.backup.storages.seaweedfs.s3.credentialsSecret"},
		{"pg", "backup-no-secret", "", edit{"spec.backups.pgbackrest.configuration": nil}, edit{"spec.backups.pgbackrest.configuration": nil, "spec.backups.pgbackrest.global.repo1-s3-key-type": "auto"}, "names no Secret", "spec.backups.pgbackrest.configuration"},
		{"everest", "backup-no-secret", "default/backupstorages.yaml", edit{"spec.credentialsSecretName": nil}, nil, "names no Secret", "spec.credentialsSecretName"},
		{"pxc", "backup-example", "", edit{"spec.backup.storages.seaweedfs.s3.bucket": "S3-BACKUP-BUCKET-NAME-HERE"}, nil, "still the example", "spec.backup.storages.seaweedfs.s3.bucket"},
		{"pxc", "pitr-no-storage", "", edit{"spec.backup.pitr.storageName": "gone"}, edit{"spec.backup.pitr.storageName": "gone", "spec.backup.pitr.enabled": false}, "a storage that does not exist", "spec.backup.pitr.storageName"},
		{"psmdb", "pitr-no-storage", "", edit{"spec.backup.storages": map[string]any{}}, nil, "no storage", "spec.backup.pitr.enabled"},
		{"ps", "pitr-no-storage", "", edit{"spec.backup.pitr.enabled": true}, nil, "no storage", "spec.backup.pitr.binlogServer.storage"},
		{"everest", "pitr-no-storage", "", edit{"spec.backup.pitr.backupStorageName": nil}, nil, "names no storage", "spec.backup.pitr.backupStorageName"},
		{"pxc", "tls-off", "", edit{"spec.tls.enabled": false}, nil, "TLS is off", "spec.tls.enabled"},
		{"psmdb", "tls-off", "", edit{"spec.tls": map[string]any{"mode": "disabled"}}, edit{"spec.tls": map[string]any{"mode": "preferTLS"}}, "TLS is off", "spec.tls.mode"},
		{"pxc", "budget-nothing", pdbs, edit{"*.spec.maxUnavailable": 0}, edit{"*.status.disruptionsAllowed": 0, "*.status.currentHealthy": 2}, "allows nothing", ""},
		{"pxc", "budget-nothing", pdbs, edit{"*.spec.maxUnavailable": nil, "*.spec.minAvailable": "100%"}, edit{"*.spec.maxUnavailable": nil, "*.spec.minAvailable": "60%"}, "allows nothing", "spec.minAvailable"},
		{"pxc", "budget-everything", pdbs, edit{"*.spec.maxUnavailable": "100%"}, nil, "allows everything", ""},
		{"cnpg", "budget-everything", "", edit{"spec.enablePDB": false}, nil, "no disruption budget", "spec.enablePDB"},
		{"pxc", "crversion-behind", "", edit{"spec.crVersion": "1.16.1"}, nil, "behind the operator", "spec.crVersion"},
		{"psmdb", "crversion-behind", "", edit{"spec.crVersion": "1.24.0"}, nil, "newer than the operator", "spec.crVersion"},
		{"everest", "crversion-behind", "", edit{"spec.engine.crVersion": "1.19.0"}, nil, "behind its operator", "spec.engine.crVersion"},
		{"pxc", "probes-changed", "", edit{"spec.pxc.livenessProbes": map[string]any{"timeoutSeconds": 1, "failureThreshold": 3}}, edit{"spec.pxc.livenessProbes": map[string]any{"timeoutSeconds": 5}}, "liveness probe of the pxc pods", "spec.pxc.livenessProbes.timeoutSeconds"},
		{"psmdb", "probes-changed", "", edit{"spec.replsets[name=rs0].readinessProbe": map[string]any{"periodSeconds": 30}}, edit{"spec.replsets[name=rs0].livenessProbe": map[string]any{"startupDelaySeconds": 7200}}, "readiness probe", ""},
		{"ps", "probes-changed", "", edit{"spec.mysql.startupProbe": map[string]any{"timeoutSeconds": 43200}}, edit{"spec.mysql.startupProbe": map[string]any{"timeoutSeconds": 604800}}, "startup probe", ""},
		{"cnpg", "probes-changed", "", edit{"spec.startDelay": 60}, edit{"spec.startDelay": 3600}, "startup probe", "spec.startDelay"},
		{"pxc", "matrix-kubernetes", "nodes.yaml", edit{"*.status.nodeInfo.kubeletVersion": "v1.29.4"}, nil, "Kubernetes 1.29 is outside", "status.nodeInfo.kubeletVersion"},
		{"pxc", "matrix-kubernetes", "nodes.yaml", edit{"*.status.nodeInfo.kubeletVersion": "v1.36.1-eks-1234"}, edit{"*.status.nodeInfo.kubeletVersion": "v1.31.6", "*.metadata.labels": map[string]any{"node.openshift.io/os_id": "rhel"}}, "Kubernetes 1.36 is outside", ""},
		{"cnpg", "matrix-kubernetes", "cluster-scope/nodes.yaml", edit{"*.status.nodeInfo.kubeletVersion": "v1.30.0"}, nil, "outside what CloudNativePG 1.31 supports", ""},
		{"pxc", "matrix-database", "", edit{"spec.pxc.image": "percona/percona-xtradb-cluster:8.0.20-11.1"}, edit{"spec.pxc.image": "registry.local/pxc:8.0.45-36.1@sha256:00"}, "8.0.20-11.1 of the database is not one", "spec.pxc.image"},
		{"psmdb", "matrix-database", "", edit{"spec.image": "percona/percona-server-mongodb:4.4.24-23"}, edit{"spec.image": "percona/percona-server-mongodb:latest"}, "does not come with version 4.4", "spec.image"},
		{"cnpg", "matrix-database", "", edit{"spec.imageName": "ghcr.io/cloudnative-pg/postgresql:13"}, nil, "does not support PostgreSQL 13", "spec.imageName"},
		{"everest", "matrix-database", "", edit{"spec.engine.version": "5.6.51"}, nil, "does not come with version 5.6", "spec.engine.version"},
		{"everest", "matrix-operator", deps, edit{"spec.template.spec.containers[0].image": "percona/percona-xtradb-cluster-operator:1.15.0"}, nil, "does not come with 1.15.0", ""},
		{"cnpg", "matrix-operator", "cnpg-system/deployments.yaml", edit{"*.spec.template.spec.containers[0].image": "ghcr.io/cloudnative-pg/cloudnative-pg:1.25.1"}, nil, "no longer supported", ""},
	} {
		file := firstNonEmpty(x.file, crs[x.base])
		name := fmt.Sprintf("%s %s %v", x.base, x.id, x.set)
		f := maps.Clone(files[x.base])
		if f == nil {
			f = bases[x.base]()
			files[x.base], plain[x.base] = maps.Clone(f), lintFrom(t, maps.Clone(f), nil)
		}
		lintEdit(t, f, file, x.set)
		c := lintFrom(t, f, nil)
		hits := opsLintByID(c, x.id)
		if len(hits) == 0 {
			t.Errorf("%s: it does not fire; %v", name, opsLintIDs(c))
			opsLintShow(t, c)
			continue
		}
		i := slices.IndexFunc(hits, func(h opsLint) bool {
			return strings.Contains(h.Title, x.says) && (x.field == "" || h.Field == x.field)
		})
		if i < 0 {
			t.Errorf("%s: it says %+v", name, hits)
			continue
		}
		opsLintSound(t, name, c)
		quiet := plain[x.base]
		if x.quiet != nil {
			f = maps.Clone(files[x.base])
			lintEdit(t, f, file, x.quiet)
			quiet = lintFrom(t, f, nil)
		}
		for _, h := range opsLintByID(quiet, x.id) {
			if strings.Contains(h.Title, x.says) {
				t.Errorf("%s: it must not fire with %v: %s", name, x.quiet, h.Title)
			}
		}
	}
}

// A volume that is nearly full on a class that cannot grow; not when the class can, nor when it is empty,
// and no judgement when nobody knows.
func TestOpsLintExpand(t *testing.T) {
	info := func(size string) []byte {
		return []byte("stanza: db\n    status: ok\n        full backup: 20260921-182501F\n            database size: " + size + ", database backup size: " + size + "\n")
	}
	open := func(size, expand string) *opsCase {
		return lintPatched(t, "cluster-dump-pg.tar.gz", func(f opFiles) {
			pod := ""
			for name := range f {
				if p := strings.Split(name, "/"); len(p) == 3 && strings.HasPrefix(p[1], "k3d-pg-instance1-") && p[2] == "logs.txt" {
					pod = p[0] + "/" + p[1]
				}
			}
			if size != "" {
				f[pod+"/pgbackrest-info.log"] = info(size)
			}
			if expand != "" {
				for name := range f {
					if strings.HasSuffix(name, "/storageclasses.yaml") {
						f[name] = bytes.ReplaceAll(f[name], []byte("  provisioner:"), []byte("  allowVolumeExpansion: "+expand+"\n  provisioner:"))
					}
				}
			}
		})
	}
	hits := opsLintByID(open("900.5MB", ""), "storage-no-expand")
	if len(hits) != 1 || !strings.Contains(hits[0].Title, "at least 88% full") || hits[0].Cite.Line == 0 {
		t.Errorf("%+v", hits)
	}
	for _, x := range [][2]string{{"30MB", ""}, {"900MB", "true"}, {"", ""}} {
		c := open(x[0], x[1])
		if hits := opsLintByID(c, "storage-no-expand"); len(hits) > 0 {
			t.Errorf("%v: %+v", x, hits)
		}
		for _, r := range opsLintAll(c).Rules {
			if r.ID == "storage-no-expand" && x[0] == "" && r.State != "unjudged" {
				t.Errorf("nobody knows how full they are, and the rule is %+v", r)
			}
		}
	}
}

// A Secret that somebody complains about is absent, until a pod starts with it; one that nobody mentions is
// not known.
func TestOpsLintSecretAbsent(t *testing.T) {
	event := func(f opFiles, at string) {
		opsAddItem(f, "default/events.yaml", `
- apiVersion: v1
  count: 4
  firstTimestamp: "`+at+`"
  involvedObject:
    kind: Pod
    name: xb-daily-gone
    namespace: default
  kind: Event
  lastTimestamp: "`+at+`"
  message: 'Error: secret "k3d-00-backup-s3" not found'
  metadata:
    name: x.1
    namespace: default
    uid: ev-x
  reason: Failed
  type: Warning
`)
	}
	at := opsFixture(t, "cluster-dump-pxc.tar.gz").At
	hits := opsLintByID(lintPatched(t, "cluster-dump-pxc.tar.gz", func(f opFiles) { event(f, at.UTC().Format(time.RFC3339)) }), "backup-no-secret")
	if len(hits) != 1 || !strings.Contains(hits[0].Title, "k3d-00-backup-s3") || !strings.Contains(hits[0].Title, "does not exist") {
		t.Errorf("%+v", hits)
	}
	// Before the point-in-time recovery pod started with the same Secret: it was made in between.
	if hits := opsLintByID(lintPatched(t, "cluster-dump-pxc.tar.gz", func(f opFiles) { event(f, at.Add(-9*time.Hour).UTC().Format(time.RFC3339)) }), "backup-no-secret"); len(hits) > 0 {
		t.Errorf("%+v", hits)
	}
	if hits := opsLintByID(opsFixture(t, "cluster-dump-pxc.tar.gz"), "backup-no-secret"); len(hits) > 0 {
		t.Errorf("%+v", hits)
	}
	c := lintPatched(t, "cluster-dump-pxc.tar.gz", nil)
	if w := opsSecretThere(c, "default", "nobody-knows"); w.Known {
		t.Errorf("%+v", w)
	}
	if !opsNoSecret.MatchString(`while getting secret cnpg-s3: secrets \"cnpg-s3\" not found`) || opsNoSecret.MatchString(`secrets "x" is forbidden`) {
		t.Error("CloudNativePG's words")
	}
}

func TestOpsConfigRows(t *testing.T) {
	c := lintPatched(t, "cluster-dump-pxc.tar.gz", func(f opFiles) {
		lintEdit(t, f, lintPXCFile, map[string]any{"spec.pxc.gracePeriod": 60, "spec.pxc.configuration": "[mysqld]\nmax_connections=500\n", "spec.users": []any{map[string]any{"name": "app", "password": "hunter2hunter2"}}})
	})
	one := opsConfigOf(c).Clusters[0]
	at := func(p string) opsConfigRow {
		i := slices.IndexFunc(one.Rows, func(r opsConfigRow) bool { return r.Path == p })
		if i < 0 {
			t.Fatalf("no row %s", p)
		}
		return one.Rows[i]
	}
	if r := at("spec.pxc.size"); r.State != opsRowSame || r.Value != "3" || r.Default != "3" || r.From != "cr.yaml of 1.20.0" || r.Group != "database" || r.Later != "" {
		t.Errorf("%+v", r)
	}
	if r := at("spec.pxc.gracePeriod"); r.State != opsRowChanged || r.Default != "600" || r.Applied != "600" {
		t.Errorf("%+v", r)
	}
	if r := at("spec.pxc.resources.requests.memory"); r.State != opsRowAbsent || r.Default != "1G" {
		t.Errorf("%+v", r)
	}
	if r := at("spec.backup.runningDeadlineSeconds"); r.State != opsRowSet || r.Later == "" || r.Default != "" {
		t.Errorf("no default is known for this one: %+v", r)
	}
	if r := at("spec.pxc.configuration"); !r.Long || !strings.Contains(r.Value, "max_connections=500") {
		t.Errorf("%+v", r)
	}
	if r := at("spec.pxc.affinity.antiAffinityTopologyKey"); len(r.Lints) != 1 || r.Default != "kubernetes.io/hostname" {
		t.Errorf("%+v", r)
	}
	if r := at("spec.pxc.resources.limits.memory"); len(r.Lints) != 1 || r.State != opsRowAbsent {
		t.Errorf("a judged field that nobody set has a row: %+v", r)
	}
	b, _ := json.Marshal(one)
	if bytes.Contains(b, []byte("hunter2")) {
		t.Error("a password leaves")
	}
	if one.Settings == nil || len(one.Settings.Pods) != 3 {
		t.Errorf("the summaries of three members: %+v", one.Settings)
	}
	// A release that is not in the data claims no default.
	c = lintPatched(t, "cluster-dump-pxc.tar.gz", func(f opFiles) {
		lintEdit(t, f, lintPXCFile, map[string]any{"spec.crVersion": "9.1.0"})
		f["default/deployments.yaml"] = bytes.ReplaceAll(f["default/deployments.yaml"], []byte("percona-xtradb-cluster-operator:1.20.0"), []byte("percona-xtradb-cluster-operator:main"))
	})
	one = opsConfigOf(c).Clusters[0]
	for _, r := range one.Rows {
		if r.Default != "" || r.State == opsRowSame || r.State == opsRowChanged {
			t.Errorf("a default of an unknown release: %+v", r)
		}
	}
	for _, x := range c.Lints() {
		if strings.HasPrefix(x.ID, "matrix-") {
			t.Errorf("a judgement of an unknown release: %+v", x)
		}
	}
}

func TestOpsConfigMapsAndSettings(t *testing.T) {
	c := lintPatched(t, "cluster-dump-pxc.tar.gz", func(f opFiles) {
		lintEdit(t, f, lintPXCFile, map[string]any{"spec.pxc.configuration": "[mysqld]\nmax_connections=500\n"})
		opsAddItem(f, "default/configmaps.yaml", `
- apiVersion: v1
  data:
    init.cnf: |
      [mysqld]
      max_connections=500
  kind: ConfigMap
  metadata:
    name: k3d-00-pxc
    namespace: default
    uid: cm-1
`)
	})
	one := opsConfigOf(c).Clusters[0]
	i := slices.IndexFunc(one.Maps, func(m opsConfigMap) bool { return m.Obj.Name == "k3d-00-pxc" })
	if i < 0 {
		t.Fatalf("%+v", one.Maps)
	}
	m := one.Maps[i]
	if m.By != "spec.pxc.configuration" || len(m.Parts) != 1 || len(m.Parts[0].Lines) != 2 {
		t.Fatalf("%+v", m)
	}
	for _, l := range m.Parts[0].Lines {
		if got := strings.TrimSpace(c.Lines(m.Parts[0].File)[l.N-1]); got != l.Text {
			t.Errorf("line %d is %q, shown as %q", l.N, got, l.Text)
		}
	}
	for v, want := range map[[2]string]string{{"16384", "8kB"}: "128 MB", {"1024", "MB"}: "1 GB", {"300", "s"}: "300 s", {"-1", "kB"}: "-1", {"5", "16MB"}: "80 MB"} {
		if got := opsPGValue(v[0], v[1]); got != want {
			t.Errorf("%v: %q, want %q", v, got, want)
		}
	}
}
