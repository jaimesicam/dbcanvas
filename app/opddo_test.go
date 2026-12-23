package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"sigs.k8s.io/yaml"
)

// opdDoFixture is a cluster of the lab as its operator made it (testdata/opddo).
func opdDoFixture(t *testing.T, op string) *opdDoFacts {
	b, err := os.ReadFile("testdata/opddo/" + op + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var l struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(b, &l); err != nil {
		t.Fatal(err)
	}
	img, _ := os.ReadFile("testdata/opddo/" + op + ".images")
	n := "od" + op
	def := opdDoCRs[op]
	f := &opdDoFacts{Op: op, Engine: op, Def: def, Base: "/apis/" + def.Group + "/" + def.Versions[0], NS: "default", Name: n, CR: l.Items[0], Images: opdDoImages(string(img)),
		Secrets: map[string]bool{n + "-secrets": true, n + "-ssl": true, n + "-ssl-internal": true, n + "-cluster-cert": true}, Owned: map[string]bool{},
		UserSec: map[string]string{}, Now: time.Date(2026, 12, 23, 5, 0, 0, 0, time.UTC)}
	switch op {
	case "pxc":
		f.Users = []string{"monitor", "operator", "proxyadmin", "replication", "root", "xtrabackup"}
		f.Pods = []opdDoPod{{n + "-pxc-0", "", "pxc", true, true}, {n + "-pxc-1", "", "pxc", true, true}, {n + "-haproxy-0", "", "haproxy", false, true}}
	case "ps":
		f.Users = []string{"monitor", "root"}
	case "psmdb":
		f.Users = []string{"MONGODB_BACKUP_PASSWORD", "MONGODB_BACKUP_USER", "MONGODB_CLUSTER_MONITOR_PASSWORD", "MONGODB_CLUSTER_MONITOR_USER"}
		f.Pods = []opdDoPod{{n + "-rs0-0", "primary", "mongod", true, true}, {n + "-rs0-1", "secondary", "mongod", true, true}}
	case "pg":
		f.UserSec = map[string]string{"odpg": "odpg-pguser-odpg", "postgres": "odpg-pguser-postgres"}
	}
	return f
}

func opdMustPlan(t *testing.T, f *opdDoFacts, action string, kv ...string) *opdDoPlan {
	t.Helper()
	p, err := f.plan(action, opdArgs(kv...))
	if err != nil {
		t.Fatalf("%s %s %v: %v", f.Op, action, kv, err)
	}
	if p.Says == "" || p.did == "" || len(p.Kubectl) == 0 || len(p.Changes) == 0 || len(p.Then) == 0 {
		t.Errorf("%s %s: %+v", f.Op, action, p)
	}
	return p
}

func TestOpdDoEveryAction(t *testing.T) {
	want := []string{"force", "size", "pause", "pod", "password", "backup", "restore", "config", "certs", "upgrade"}
	for _, op := range []string{"pxc", "ps", "psmdb", "pg"} {
		f := opdDoFixture(t, op)
		got := []string{}
		for _, a := range f.actions() {
			got = append(got, a.ID)
			if a.Label == "" || a.Says == "" {
				t.Errorf("%s: %+v", op, a)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %v", op, got)
		}
		opdMustPlan(t, f, "force")
		opdMustPlan(t, f, "size")
		opdMustPlan(t, f, "pause")
		opdMustPlan(t, f, "password")
		opdMustPlan(t, f, "config", "value", "123")
		opdMustPlan(t, f, "certs")
	}
}

func TestOpdDoLines(t *testing.T) {
	for _, x := range []struct {
		op, action string
		kv         []string
		want       string
	}{
		{"pxc", "force", nil, `kubectl -n default annotate pxc odpxc dbcanvas-debug=1798002000 --overwrite`},
		{"pxc", "size", []string{"size", "5"}, `kubectl -n default patch pxc odpxc --type merge -p '{"spec":{"pxc":{"size":5}}}'`},
		{"pxc", "size", []string{"part", "haproxy", "size", "2"}, `kubectl -n default patch pxc odpxc --type merge -p '{"spec":{"haproxy":{"size":2}}}'`},
		{"psmdb", "size", []string{"size", "5"}, `kubectl -n default patch psmdb odpsmdb --type json -p '[{"op":"test","path":"/spec/replsets/0/name","value":"rs0"},{"op":"add","path":"/spec/replsets/0/size","value":5}]'`},
		{"pg", "size", []string{"size", "2"}, `kubectl -n default patch pg odpg --type json -p '[{"op":"test","path":"/spec/instances/0/name","value":"instance1"},{"op":"add","path":"/spec/instances/0/replicas","value":2}]'`},
		{"ps", "pause", nil, `kubectl -n default patch ps odps --type merge -p '{"spec":{"pause":true}}'`},
		{"pxc", "pod", nil, `kubectl -n default delete pod odpxc-pxc-1 --wait=false`},
		{"psmdb", "pod", []string{"pod", "odpsmdb-rs0-0"}, `kubectl -n default delete pod odpsmdb-rs0-0 --wait=false`},
		{"pxc", "password", nil, `printf %s '{"stringData":{"monitor":"••••••••"}}' | kubectl -n default patch secret odpxc-secrets --type merge --patch-file /dev/stdin`},
		{"pg", "password", []string{"user", "postgres"}, `printf %s '{"data":{"verifier":null},"stringData":{"password":"••••••••"}}' | kubectl -n default patch secret odpg-pguser-postgres --type merge --patch-file /dev/stdin`},
		{"pxc", "config", []string{"name", "max_connections", "value", "251"}, `kubectl -n default patch pxc odpxc --type merge -p '{"spec":{"pxc":{"configuration":"[mysqld]\nmax_connections=251\n"}}}'`},
		{"pg", "config", []string{"name", "max_connections", "value", "151"}, `kubectl -n default patch pg odpg --type merge -p '{"spec":{"patroni":{"dynamicConfiguration":{"postgresql":{"parameters":{"max_connections":151}}}}}}'`},
	} {
		p := opdMustPlan(t, opdDoFixture(t, x.op), x.action, x.kv...)
		if p.Kubectl[0] != x.want {
			t.Errorf("%s %s\n got %s\nwant %s", x.op, x.action, p.Kubectl[0], x.want)
		}
	}
}

func TestOpdDoWhy(t *testing.T) {
	why := func(f *opdDoFacts, id string) string {
		for _, a := range f.actions() {
			if a.ID == id {
				return a.Why
			}
		}
		return "?"
	}
	pxc, ps, psmdb, pg := opdDoFixture(t, "pxc"), opdDoFixture(t, "ps"), opdDoFixture(t, "psmdb"), opdDoFixture(t, "pg")
	if w := why(psmdb, "backup"); !strings.Contains(w, "no backup storage") {
		t.Errorf("psmdb backup: %q", w)
	}
	if _, err := psmdb.plan("backup", nil); err == nil || !strings.Contains(err.Error(), "no backup storage") {
		t.Errorf("psmdb backup: %v", err)
	}
	if w := why(ps, "backup"); !strings.Contains(w, "example") { // S3-BACKUP-BUCKET-NAME-HERE
		t.Errorf("ps backup: %q", w)
	}
	if w := why(pxc, "backup"); w != "" {
		t.Errorf("pxc has a volume to back up to: %q", w)
	}
	for _, f := range []*opdDoFacts{pxc, ps, psmdb, pg} {
		if w := why(f, "restore"); !strings.Contains(w, "no finished backup") {
			t.Errorf("%s restore: %q", f.Op, w)
		}
	}
	for _, f := range []*opdDoFacts{pxc, psmdb} { // both run the newest of theirs
		if w := why(f, "upgrade"); !strings.Contains(w, "newest") {
			t.Errorf("%s upgrade: %q", f.Op, w)
		}
	}
	if w := why(ps, "upgrade"); w != "" { // 8.4, and 9.7 is there
		t.Errorf("ps upgrade: %q", w)
	}
	delete(pxc.Secrets, "odpxc-ssl")
	delete(pxc.Secrets, "odpxc-ssl-internal")
	if w := why(pxc, "certs"); !strings.Contains(w, "no certificate Secret") {
		t.Errorf("pxc certs: %q", w)
	}
	pxc.CR["metadata"].(map[string]any)["deletionTimestamp"] = "2026-12-23T05:00:00Z"
	if why(pxc, "size") == "" || why(pxc, "force") != "" {
		t.Error("a cluster that is being deleted can only be looked at again")
	}
	for _, bad := range [][]string{{"size", "size", "3"}, {"size", "part", "x"}, {"size", "size", "many"}, {"pause", "paused", "false"}, {"pod", "pod", "other-0"}, {"password", "user", "x"},
		{"config", "name", "a b", "value", "1"}, {"config", "value", ""}, {"upgrade", "image", "a b"}, {"nothing"}} {
		if p, err := ps.plan(bad[0], opdArgs(bad[1:]...)); err == nil {
			t.Errorf("%v was planned: %+v", bad, p)
		}
	}
}

func TestOpdDoSizeWarns(t *testing.T) {
	for _, x := range []struct{ op, size, says string }{{"pxc", "4", "even"}, {"pxc", "7", "more than 5"}, {"psmdb", "1", "fewer than 3"}, {"ps", "2", "fewer than 3"}} {
		p := opdMustPlan(t, opdDoFixture(t, x.op), "size", "size", x.size)
		if len(p.Warn) != 1 || !strings.Contains(p.Warn[0], x.says) || !strings.Contains(p.Warn[0], "unsafeFlags") {
			t.Errorf("%s %s: %v", x.op, x.size, p.Warn)
		}
		if p.Undo == nil || p.Undo.Args["size"] != "3" || len(p.Undo.Kubectl) != 1 {
			t.Errorf("%s: undo %+v", x.op, p.Undo)
		}
	}
	f := opdDoFixture(t, "pxc")
	f.CR["spec"].(map[string]any)["unsafeFlags"] = map[string]any{"pxcSize": true}
	if p := opdMustPlan(t, f, "size", "size", "4"); len(p.Warn) != 0 {
		t.Errorf("the flag lifts the limits: %v", p.Warn)
	}
}

func TestOpdDoBackupRestore(t *testing.T) {
	f := opdDoFixture(t, "pxc")
	p := opdMustPlan(t, f, "backup")
	for _, s := range []string{"kind: PerconaXtraDBClusterBackup", "name: odpxc-backup-20261223-050000", "pxcCluster: odpxc", "storageName: fs-pvc", "kubectl -n default create -f -"} {
		if !strings.Contains(p.Kubectl[0], s) {
			t.Errorf("%s is missing in\n%s", s, p.Kubectl[0])
		}
	}
	if p := opdMustPlan(t, f, "backup", "storage", "s3-us-west"); len(p.Warn) != 1 {
		t.Errorf("a storage that cannot work is said: %v", p.Warn)
	}
	b := func(op, name, state, done string, more map[string]any) map[string]any {
		st := map[string]any{"state": state, "completed": done}
		for k, v := range more {
			st[k] = v
		}
		return map[string]any{"metadata": map[string]any{"name": name}, "spec": map[string]any{"pxcCluster": "odpxc", "pgCluster": "odpg", "repoName": "repo1", "storageName": "fs-pvc"}, "status": st}
	}
	f.Backups = []map[string]any{b("pxc", "a", "Succeeded", "2026-12-20T00:00:00Z", nil), b("pxc", "b", "Succeeded", "2026-12-21T00:00:00Z", nil), b("pxc", "c", "Failed", "2026-12-22T00:00:00Z", nil)}
	if p := opdMustPlan(t, f, "restore"); !strings.Contains(p.Kubectl[0], "backupName: b") || len(p.Warn) == 0 {
		t.Errorf("the newest finished one: %s", p.Kubectl[0])
	}
	if _, err := f.plan("restore", opdArgs("backup", "c")); err == nil {
		t.Error("a failed backup was restored")
	}
	g := opdDoFixture(t, "pg")
	g.Backups = []map[string]any{b("pg", "odpg-backup-mg4f-2lxcl", "Succeeded", "2026-12-23T04:57:02Z", map[string]any{"backupName": "20261223-045511F"})}
	if p := opdMustPlan(t, g, "restore"); !strings.Contains(p.Kubectl[0], "--set=20261223-045511F") || !strings.Contains(p.Kubectl[0], "repoName: repo1") {
		t.Errorf("%s", p.Kubectl[0])
	}
}

func TestOpdDoUpgrade(t *testing.T) {
	ps := opdDoFixture(t, "ps")
	p := opdMustPlan(t, ps, "upgrade")
	for _, s := range []string{"percona/percona-server:9.7.2-2.1", "percona/percona-xtrabackup:9.7.1-rc1.1", "percona/percona-mysql-router:9.7.2-2.1"} {
		if !strings.Contains(p.Kubectl[0], s) {
			t.Errorf("%s is missing: %s", s, p.Kubectl[0])
		}
	}
	if len(p.Warn) == 0 || p.Undo != nil {
		t.Errorf("a new major version is one way: %+v", p)
	}
	pg := opdDoFixture(t, "pg")
	p = opdMustPlan(t, pg, "upgrade")
	for _, s := range []string{"kind: PerconaPGUpgrade", "fromPostgresVersion: 18", "toPostgresVersion: 19", "postgresClusterName: odpg", "distribution-postgresql-upgrade:", "toPgBouncerImage: docker.io/", "toPgBackRestImage: docker.io/"} {
		if !strings.Contains(p.Kubectl[0], s) {
			t.Errorf("%s is missing: %s", s, p.Kubectl[0])
		}
	}
	// A minor version behind, the newest of the same major version is the default.
	ps.CR["spec"].(map[string]any)["mysql"].(map[string]any)["image"] = "percona/percona-server:8.4.8-8.1"
	for _, a := range ps.actions() {
		if a.ID == "upgrade" && (a.Fields[0].Default != "percona/percona-server:8.4.11-11.1" || len(a.Fields[0].Options) != 2) {
			t.Errorf("%+v", a.Fields[0])
		}
	}
	for _, x := range []struct {
		a, b string
		less bool
	}{{"8.4.8-8.1", "8.4.11-11.1", true}, {"8.0.46-37.1", "8.4.0-1", true}, {"18.7.1-2", "18.7.1-1", false}} {
		if (opdVersionCmp(x.a, x.b) < 0) != x.less {
			t.Errorf("%s and %s", x.a, x.b)
		}
	}
}

func TestOpdDoOthers(t *testing.T) {
	cr := func(s string) map[string]any {
		var m map[string]any
		if err := json.Unmarshal([]byte(s), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	mk := func(op, engine, body string) *opdDoFacts {
		d := opdDoCRs[op]
		return &opdDoFacts{Op: op, Engine: engine, Def: d, Base: "/apis/" + d.Group + "/" + d.Versions[0], NS: "db", Name: "c", CR: cr(body), Secrets: map[string]bool{"c-app": true, "c-server": true, "c-cluster-cert": true, "c-ssl": true},
			UserSec: map[string]string{"c": "c-pguser-c"}, Now: time.Unix(1798002000, 0)}
	}
	c := mk("cnpg", "pg", `{"metadata":{"name":"c"},"spec":{"instances":3,"imageName":"ghcr.io/cloudnative-pg/postgresql:17.5","postgresql":{"parameters":{"work_mem":"4MB"}}}}`)
	if p := opdMustPlan(t, c, "pause"); p.Kubectl[0] != "kubectl -n db annotate clusters.postgresql.cnpg.io c cnpg.io/hibernation=on --overwrite" || p.Undo.Kubectl[0] == p.Kubectl[0] {
		t.Errorf("%+v", p)
	}
	if p := opdMustPlan(t, c, "config", "name", "max_connections", "value", "151"); !strings.Contains(p.Kubectl[0], `"max_connections":"151"`) {
		t.Errorf("CloudNativePG takes texts: %s", p.Kubectl[0])
	}
	if _, err := c.plan("restore", nil); err == nil {
		t.Error("CloudNativePG restores into a new cluster only")
	}
	opdMustPlan(t, c, "password")
	opdMustPlan(t, c, "certs")
	opdMustPlan(t, c, "upgrade", "image", "ghcr.io/cloudnative-pg/postgresql:17.6")
	g := mk("pgo", "pg", `{"metadata":{"name":"c"},"spec":{"postgresVersion":17,"instances":[{"name":"i1","replicas":2}],"backups":{"pgbackrest":{"repos":[{"name":"repo1","volume":{}}]}}}}`)
	if p := opdMustPlan(t, g, "backup"); len(p.Kubectl) != 2 || !strings.Contains(p.Kubectl[1], "pgbackrest-backup=") {
		t.Errorf("%v", p.Kubectl)
	}
	if p := opdMustPlan(t, g, "pause"); !strings.Contains(p.Kubectl[0], `{"spec":{"shutdown":true}}`) {
		t.Errorf("%v", p.Kubectl)
	}
	opdMustPlan(t, g, "restore")
	opdMustPlan(t, g, "size")
	opdMustPlan(t, g, "config", "value", "10")
	e := mk("everest", "pxc", `{"metadata":{"name":"c"},"spec":{"engine":{"type":"pxc","version":"8.0.36-28.1","replicas":3},"proxy":{"type":"haproxy","replicas":3}}}`)
	e.Users, e.Stores, e.Versions = []string{"root", "monitor"}, []string{"minio"}, []string{"8.0.36-28.1", "8.4.3-3.1"}
	if p := opdMustPlan(t, e, "backup"); !strings.Contains(p.Kubectl[0], "dbClusterName: c") || !strings.Contains(p.Kubectl[0], "backupStorageName: minio") {
		t.Errorf("%s", p.Kubectl[0])
	}
	if p := opdMustPlan(t, e, "upgrade"); !strings.Contains(p.Kubectl[0], `"version":"8.4.3-3.1"`) {
		t.Errorf("%s", p.Kubectl[0])
	}
	if p := opdMustPlan(t, e, "config", "value", "10"); !strings.Contains(p.Kubectl[0], `"config":"[mysqld]\nmax_connections=10\n"`) {
		t.Errorf("%s", p.Kubectl[0])
	}
	if p := opdMustPlan(t, e, "password"); !strings.Contains(p.Kubectl[0], "everest-secrets-c") {
		t.Errorf("%s", p.Kubectl[0])
	}
}

func TestOpdDoIni(t *testing.T) {
	const have = "[client]\nport=3306\n\n[mysqld]\n# mine\nmax-connections = 100\nskip-name-resolve\n\n[sst]\nx=1\n"
	got := opdIniSet(have, "mysqld", "max_connections", "251", false)
	if want := strings.Replace(have, "max-connections = 100", "max_connections=251", 1); got != want {
		t.Errorf("got\n%s", got)
	}
	if got := opdIniSet(have, "mysqld", "wait_timeout", "60", false); !strings.Contains(got, "skip-name-resolve\nwait_timeout=60\n\n[sst]") {
		t.Errorf("got\n%s", got)
	}
	if got := opdIniSet(have, "mysqld", "max_connections", "", true); strings.Contains(got, "connections") || !strings.Contains(got, "# mine\nskip-name-resolve") {
		t.Errorf("got\n%s", got)
	}
	if got := opdIniSet("", "mysqld", "a", "1", false); got != "[mysqld]\na=1\n" {
		t.Errorf("got %q", got)
	}
	if got := opdIniSet("work_mem = 4MB\n", "", "work_mem", "8MB", false); got != "work_mem = 8MB\n" {
		t.Errorf("got %q", got)
	}
	if v, ok := opdIniGet(have, "mysqld", "max_connections"); !ok || v != "100" {
		t.Errorf("read %q %v", v, ok)
	}
	if _, ok := opdIniGet(have, "mysqld", "port"); ok {
		t.Error("port is another section's")
	}
}

func TestOpdDoMongoConf(t *testing.T) {
	f := opdDoFixture(t, "psmdb")
	was := opdDoStr(f.CR, "spec", "replsets", 0, "configuration")
	got, err := opdYAMLSet(was, "operationProfiling.slowOpThresholdMs", "201", false)
	if err != nil || !strings.HasPrefix(got, was) || !strings.HasSuffix(got, "operationProfiling:\n  slowOpThresholdMs: 201\n") {
		t.Errorf("%v\n%s", err, got)
	}
	if v, ok := opdYAMLGet(got, "storage.wiredTiger.engineConfig.cacheSizeGB"); !ok || v != "0.93" {
		t.Errorf("read %q", v)
	}
	if back, _ := opdYAMLSet(got, "operationProfiling.slowOpThresholdMs", "", true); back != was {
		t.Errorf("not put back:\n%s", back)
	}
	if _, err := opdYAMLSet(was, "storage.wiredTiger", "1", false); err == nil {
		t.Error("a section was replaced by a value")
	}
	p := opdMustPlan(t, f, "config", "name", "operationProfiling.slowOpThresholdMs", "value", "201")
	if p.Undo.Args["value"] != "" || !strings.Contains(p.Undo.Says, "out again") || len(p.Undo.Kubectl) != 1 || strings.Contains(p.Undo.Kubectl[0], "operationProfiling") {
		t.Errorf("%+v", p.Undo)
	}
}

// opdDoServer is an API server with a PXC cluster in it that takes changes.
func opdDoServer(t *testing.T) (src *k8sSource, sent *[]string) {
	var mu sync.Mutex
	sent = &[]string{}
	cr, _ := os.ReadFile("testdata/opddo/pxc.json")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			*sent = append(*sent, r.Method+" "+r.URL.Path+" "+r.Header.Get("Content-Type")+" "+string(b))
			mu.Unlock()
			w.Write([]byte("{}"))
			return
		}
		switch r.URL.Path {
		case "/apis/pxc.percona.com/v1/perconaxtradbclusters":
			w.Write(cr)
		case "/api/v1/namespaces/default/secrets":
			w.Write([]byte(`{"items":[{"metadata":{"name":"odpxc-secrets"}},{"metadata":{"name":"odpxc-ssl"}}]}`))
		case "/api/v1/namespaces/default/secrets/odpxc-secrets":
			w.Write([]byte(`{"data":{"monitor":"c2VjcmV0LW9sZA==","root":"c2VjcmV0LW9sZA=="}}`))
		case "/api/v1/namespaces/default/pods":
			w.Write([]byte(`{"items":[{"metadata":{"name":"odpxc-pxc-0","labels":{"app.kubernetes.io/instance":"odpxc","app.kubernetes.io/component":"pxc"}},"status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}]}},
			 {"metadata":{"name":"percona-xtradb-cluster-operator-x","labels":{"app.kubernetes.io/instance":"percona-xtradb-cluster-operator","app.kubernetes.io/component":"operator"}},"status":{"phase":"Running"}}]}`))
		default:
			w.WriteHeader(404)
			w.Write([]byte(`{"message":"not found"}`))
		}
	}))
	t.Cleanup(srv.Close)
	src = &k8sSource{ID: "kc:t", Kind: "kc", target: &k8sWatchTarget{ID: "kc:t-opddo", Connect: func(context.Context) (*k8sAPI, error) {
		return &k8sAPI{base: srv.URL, hc: srv.Client()}, nil
	}}}
	return src, sent
}

func TestOpdDoRunsAtTheAPI(t *testing.T) {
	src, sent := opdDoServer(t)
	a, ctx := &App{}, context.Background()
	f, err := a.opdDoFactsOf(ctx, src, "")
	if err != nil {
		t.Fatal(err)
	}
	if f.Op != "pxc" || f.Name != "odpxc" || len(f.Pods) != 1 || !slices.Equal(f.Users, []string{"monitor", "root"}) || !f.Secrets["odpxc-ssl"] {
		t.Fatalf("%+v", f)
	}
	p, err := a.opdDoDo(ctx, src, "jaime", "password", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(*sent) != 1 || !strings.HasPrefix((*sent)[0], `PATCH /api/v1/namespaces/default/secrets/odpxc-secrets application/merge-patch+json {"stringData":{"monitor":"`) {
		t.Fatalf("%v", *sent)
	}
	body := (*sent)[0]
	pass := body[strings.LastIndex(body, `:"`)+2 : strings.LastIndex(body, `"`)]
	if len(pass) != 24 {
		t.Errorf("the password %q", pass)
	}
	if out := string(mustJSON(p)) + p.did; strings.Contains(out, pass) || !strings.Contains(out, "•••") {
		t.Errorf("the new password is shown: %s", out)
	}
	did, err := a.opdDoRun(ctx, src, "jaime", "size", map[string]string{"size": "5"})
	if err != nil || did != "Changed PXC of PerconaXtraDBCluster odpxc from 3 to 5" {
		t.Errorf("%q %v", did, err)
	}
	if _, err := a.opdDoRun(ctx, src, "jaime", "pod", nil); err != nil || !strings.HasPrefix((*sent)[2], "DELETE /api/v1/namespaces/default/pods/odpxc-pxc-0 ") {
		t.Errorf("%v %v", err, *sent)
	}
	if _, err := a.opdDoRun(ctx, src, "jaime", "backup", nil); err != nil || !strings.HasPrefix((*sent)[3], "POST /apis/pxc.percona.com/v1/namespaces/default/perconaxtradbclusterbackups application/json ") {
		t.Errorf("%v %v", err, *sent)
	}
	if _, err := a.opdDoRun(ctx, src, "jaime", "size", map[string]string{"cluster": "default/other", "size": "5"}); err == nil {
		t.Error("a cluster that is not there was changed")
	}
	if _, err := a.opdDoFactsOf(ctx, &k8sSource{Kind: "dump"}, ""); err == nil {
		t.Error("a capture was changed")
	}
}

func TestOpdDoShapes(t *testing.T) {
	p := opdMustPlan(t, opdDoFixture(t, "pxc"), "size", "size", "4")
	var got struct {
		Kubectl, Changes []string
		Says, Warn       string
		Undo             struct {
			Says, Action string
			Kubectl      []string
			Args         map[string]string
		}
	}
	if err := json.Unmarshal(mustJSON(p), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Changes) != 1 || got.Changes[0] != "spec.pxc.size: 3 → 4" || got.Warn == "" || got.Undo.Action != "size" {
		t.Errorf("%+v", got)
	}
	var args opdDoArgs
	if err := json.Unmarshal([]byte(`{"size":5,"on":true,"x":null,"s":"a"}`), &args); err != nil || args["size"] != "5" || args["on"] != "true" || len(args) != 3 {
		t.Errorf("%v %v", args, err)
	}
	// What is created is what is shown.
	op := opdMustPlan(t, opdDoFixture(t, "pxc"), "backup").ops[0]
	_, in := op.argv()
	var doc map[string]any
	if yaml.Unmarshal(in, &doc) != nil || opdDoStr(doc, "spec", "pxcCluster") != "odpxc" {
		t.Errorf("%s", in)
	}
}
