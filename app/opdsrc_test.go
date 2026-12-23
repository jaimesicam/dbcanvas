package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"go/format"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

// The operators' own sources, and a few of their dependencies', when they are on this machine. A
// small extract of the PXC operator (testdata/opdebug/src) is always there.
var opdSrcTestRef = envOr("OPD_REF", "/home/claude/od/ref")

func opdSrcTestRead(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && (strings.HasSuffix(p, ".go") || filepath.Base(p) == "go.mod" || filepath.Base(p) == "go.mod.txt") {
			b, _ := os.ReadFile(p)
			rel, _ := filepath.Rel(dir, p)
			out[strings.TrimSuffix(filepath.ToSlash(rel), ".txt")] = string(b)
		}
		return nil
	})
	return out
}

var opdSrcTestIx = map[string]*opdSourceIndex{}

// opdSrcTestDeps serves the dependencies there are in /tmp/k8ssrc.
func opdSrcTestDeps(rel string) (map[string]string, error) {
	at := map[string]string{"mod:k8s.io/api@v0.36.1/": "api-0.36.1", "mod:k8s.io/apimachinery@v0.36.1/": "apimachinery-0.36.1",
		"mod:sigs.k8s.io/controller-runtime@v0.24.1/": "controller-runtime-0.24.1"}
	for pre, dir := range at {
		if sub, ok := strings.CutPrefix(rel+"/", pre); ok {
			root := filepath.Join(envOr("OPD_DEPS", "/tmp/k8ssrc"), dir, sub)
			l, err := os.ReadDir(root)
			out := map[string]string{}
			for _, e := range l {
				if strings.HasSuffix(e.Name(), ".go") {
					b, _ := os.ReadFile(filepath.Join(root, e.Name()))
					out[e.Name()] = string(b)
				}
			}
			return out, err
		}
	}
	return nil, os.ErrNotExist
}

func opdSrcTestIndex(t *testing.T, op string) *opdSourceIndex {
	t.Helper()
	if ix := opdSrcTestIx[op]; ix != nil {
		return ix
	}
	dir, ver := map[string]string{"pxc": "percona-xtradb-cluster-operator-1.20.0", "ps": "percona-server-mysql-operator-1.0.0",
		"psmdb": "percona-server-mongodb-operator-1.22.0", "pg": "percona-postgresql-operator-2.8.2"}[op], ""
	if op == "small" {
		dir, ver = filepath.Join("testdata", "opdebug", "src"), "1.20.0"
	} else {
		ver = dir[strings.LastIndex(dir, "-")+1:]
		dir = filepath.Join(opdSrcTestRef, dir)
	}
	files := opdSrcTestRead(t, dir)
	if len(files) == 0 {
		t.Skipf("no source in %s", dir)
	}
	name := op
	if op == "small" {
		name = "pxc"
	}
	ix, err := opdParseSources(name, ver, files)
	if err != nil {
		t.Fatal(err)
	}
	ix.depDir = opdSrcTestDeps
	opdSrcTestIx[op] = ix
	return ix
}

func TestOpdSrcDump(t *testing.T) {
	if os.Getenv("OPD_DUMP") == "" {
		t.Skip("OPD_DUMP is not set")
	}
	for _, op := range []string{"pxc", "ps", "psmdb", "pg"} {
		var a, b runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&a)
		ix := opdSrcTestIndex(t, op)
		runtime.GC()
		runtime.ReadMemStats(&b)
		fmt.Printf("== %s built %v, %d files %d funcs %d texts, %d MB, kinds %v\n", op, ix.Built, len(ix.order), len(ix.funcs), len(ix.texts), (b.HeapAlloc-a.HeapAlloc)>>20, ix.kinds)
		var show func(s []opdStep, in string)
		show = func(s []opdStep, in string) {
			for _, x := range s {
				fmt.Printf("%s%s [%s] %v %s\n", in, x.Name, x.Func, x.Calls, x.Hint)
				if in == "  " {
					names := []string{}
					for _, k := range x.Steps {
						names = append(names, k.Name)
					}
					if len(names) > 0 {
						fmt.Println("      >", strings.Join(names, " · "))
					}
				}
			}
		}
		for _, r := range ix.Reconcilers() {
			fmt.Println(" #", r.Spec, r.Line, r.End, ix.ErrReturns(r.Spec), ix.Results(r.Spec))
			show(ix.StepsOf(r.Spec), "  ")
		}
	}
}

// TestOpdSrcWriteTags writes opdsrctags.go: the fields of Kubernetes' types whose JSON name is not
// what opdSrcJSONName guesses. OPD_TAGS=1 with the modules in OPD_DEPS.
func TestOpdSrcWriteTags(t *testing.T) {
	if os.Getenv("OPD_TAGS") == "" {
		t.Skip("OPD_TAGS is not set")
	}
	ix, err := opdParseSources("pxc", "", map[string]string{"x.go": "package x", "go.mod": "module x\nrequire (\nk8s.io/api v0.36.1\nk8s.io/apimachinery v0.36.1\nsigs.k8s.io/controller-runtime v0.24.1\n)\n"})
	if err != nil {
		t.Fatal(err)
	}
	ix.depDir = opdSrcTestDeps
	opdSrcOddTags = nil
	var b strings.Builder
	b.WriteString("package main\n\n// opdsrctags.go: written by TestOpdSrcWriteTags from k8s.io/api and apimachinery v0.36.1 and controller-runtime v0.24.1.\n// The fields whose JSON name is not the one opdSrcJSONName guesses: \"\" is inlined, \"-\" is not written.\n// It stands in when the dependencies' source is not on the cluster.\nvar opdSrcOddTags = map[string]map[string]string{\n")
	for _, p := range []string{"k8s.io/api/apps/v1", "k8s.io/api/autoscaling/v2", "k8s.io/api/batch/v1", "k8s.io/api/certificates/v1", "k8s.io/api/coordination/v1", "k8s.io/api/core/v1",
		"k8s.io/api/discovery/v1", "k8s.io/api/events/v1", "k8s.io/api/networking/v1", "k8s.io/api/policy/v1", "k8s.io/api/rbac/v1", "k8s.io/api/storage/v1",
		"k8s.io/apimachinery/pkg/apis/meta/v1", "k8s.io/apimachinery/pkg/runtime", "k8s.io/apimachinery/pkg/types", "sigs.k8s.io/controller-runtime/pkg/reconcile"} {
		pkg := ix.pkgAt(p, false)
		if pkg == nil {
			t.Fatal("no source of ", p)
		}
		var rows []string
		for name := range pkg.types {
			m, _ := ix.structTags(p, name)
			for f, tag := range m {
				js := tag.Name
				if tag.Inline {
					js = ""
				} else if tag.Skip {
					js = "-"
				}
				if g := opdGuessTag(f); (g.Inline && js != "") || (!g.Inline && g.Name != js) {
					rows = append(rows, fmt.Sprintf("%q: %q,", name+"."+f, js))
				}
			}
		}
		sort.Strings(rows)
		fmt.Fprintf(&b, "%q: {%s},\n", p, "\n"+strings.Join(rows, "\n")+"\n")
	}
	b.WriteString("}\n")
	out, err := format.Source([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("opdsrctags.go", out, 0o644); err != nil {
		t.Fatal(err)
	}
}

const (
	opdTestPxc = "pkg/controller/pxc/"
	opdTestPxE = "2026-12-23T05:24:30.534Z\tERROR\tReconciler error\t{\"controller\": \"pxc-controller\", \"controllerKind\": \"PerconaXtraDBCluster\", \"PerconaXtraDBCluster\": {\"name\":\"odpxc\",\"namespace\":\"default\"}, \"namespace\": \"default\", \"name\": \"odpxc\", \"reconcileID\": \"d0bb880b-819d-4439-a8b8-afae13aa416b\", \"error\": \"reconcile users: manage sys users: is old password discarded: select User_attributes field: invalid connection\""
	opdTestPxV = ", \"errorVerbose\": \"invalid connection\\nselect User_attributes field\\ngithub.com/percona/percona-xtradb-cluster-operator/pkg/pxc/users.(*Manager).IsOldPassDiscarded\\n\\t/go/src/github.com/percona/percona-xtradb-cluster-operator/pkg/pxc/users/users.go:186\\ngithub.com/percona/percona-xtradb-cluster-operator/pkg/controller/pxc.(*ReconcilePerconaXtraDBCluster).isOldPasswordDiscarded\\n\\t/go/src/github.com/percona/percona-xtradb-cluster-operator/pkg/controller/pxc/users.go:1061\\nsigs.k8s.io/controller-runtime/pkg/internal/controller.(*Controller[...]).Reconcile\\n\\t/go/pkg/mod/sigs.k8s.io/controller-runtime@v0.24.1/pkg/internal/controller/controller.go:221\""
	opdTestPxS = "}\nsigs.k8s.io/controller-runtime/pkg/internal/controller.(*Controller[...]).reconcileHandler\n\t/go/pkg/mod/sigs.k8s.io/controller-runtime@v0.24.1/pkg/internal/controller/controller.go:494"
)

func opdTestKV(kind string) string {
	return "\t{\"controllerKind\": \"" + kind + "\", \"namespace\": \"default\", \"name\": \"od\", \"reconcileID\": \"26f66542-92b3-49b1-b6a9-0f35edffb50a\""
}

// The lines are from the four operators in the lab; want is file:line of the best match, or a piece of its text.
func TestOpdSrcFromLog(t *testing.T) {
	for _, c := range []struct{ op, line, file, text string }{
		{"small", opdTestPxE + opdTestPxV + opdTestPxS, "pkg/pxc/users/users.go", "select User_attributes field"},
		{"small", opdTestPxE + opdTestPxS, "pkg/pxc/users/users.go", "select User_attributes field"},
		{"small", "2026-12-23T04:51:18.172Z\tINFO\tUser monitor: granted privileges" + opdTestKV("PerconaXtraDBCluster") + "}", opdTestPxc + "users.go", "User monitor: granted privileges"},
		{"small", `{"level":"info","ts":1.0,"msg":"monitor user privileges granted","reconcileID":"x"}`, opdTestPxc + "users.go", "monitor user privileges granted"},
		{"small", "get primary pod: dial tcp 10.42.0.12:33062: connect: connection refused", opdTestPxc + "upgrade.go", `"get primary pod"`},
		{"small", "2026-12-23T05:25:07.225Z    INFO    primary pod    {\"pod\": \"x\"}", opdTestPxc + "upgrade.go", `"primary pod"`},
		{"pxc", opdTestPxE + opdTestPxS, "pkg/pxc/users/users.go", "select User_attributes field"},
		{"pxc", "2026-12-23T05:25:07.225Z\tINFO\treconcile replication error" + opdTestKV("PerconaXtraDBCluster") + ", \"err\": \"failed to ensure cluster readonly status: connect to pod odpxc-pxc-0: invalid connection\"}", opdTestPxc + "controller.go", "reconcile replication error"},
		// Lines of other releases: the place they name is another one here.
		{"pxc", `{"level":"error","ts":"2023-05-02T10:11:12.123Z","logger":"controller_perconaxtradbcluster","caller":"pxc/controller.go:221","msg":"sync users","error":"exec syncusers: command terminated with exit code 1"}`, opdTestPxc + "controller.go", "sync users"},
		{"pxc", "2023-05-02T10:11:12.123Z\tERROR\tReconciler error\t{\"controller\": \"pxc-controller\", \"error\": \"x: y\"}\ngithub.com/percona/percona-xtradb-cluster-operator/pkg/controller/pxc.(*ReconcilePerconaXtraDBCluster).deploy\n\t/go/src/github.com/percona/percona-xtradb-cluster-operator/pkg/controller/pxc/controller.go:31", opdTestPxc + "controller.go", ") deploy("},
		{"psmdb", "2026-12-23T04:52:08.540Z\tINFO\todpsmdb-rs0-0 is the writable primary" + opdTestKV("PerconaServerMongoDB") + ", \"replset\": \"rs0\"}", "pkg/controller/perconaservermongodb/mgo.go", "is the writable primary"},
		{"psmdb", "2026-12-23T04:51:37.544Z\tINFO\tPBM\tpbm-agent version" + opdTestKV("PerconaServerMongoDB") + ", \"pod\": \"a\", \"image\": \"b\", \"version\": \"2.15.0\"}", "pkg/controller/perconaservermongodb/pbm.go", `log.Info("pbm-agent version",`},
		{"psmdb", "2026-12-23T04:52:24.887Z\tINFO\tupdate Mongo version to 8.0.32-14 (fetched from db)" + opdTestKV("PerconaServerMongoDB") + "}", "", "fetched from db"},
		{"ps", "2026-12-23T04:56:40.238Z\tINFO\tAssigning primary label to pod odps-mysql-0" + opdTestKV("PerconaServerMySQL") + "}", "pkg/controller/ps/mysql_primary.go", "Assigning primary label to pod %s"},
		{"ps", "2026-12-23T04:55:22.583Z\tINFO\tgetting ready pod: no pod is ready" + opdTestKV("PerconaServerMySQL") + "}", "pkg/topology/topology.go", "getting ready pod"},
		{"ps", "2026-12-23T04:57:59.304Z\tINFO\tgroupReplicationStatus\tNot all MySQL pods are ready" + opdTestKV("PerconaServerMySQL") + ", \"ready\": 2, \"expected\": 3}", "", "Not all MySQL pods are ready"},
		{"ps", "2026-12-23T05:33:04.036Z\tERROR\tReconciler error" + opdTestKV("PerconaServerMySQL") + ", \"error\": \"reconcile: HAProxy: ensure component: failed to ensure statefulset: patch default/odps-haproxy: StatefulSet.apps is invalid: must be less than or equal to cpu limit of 1\"}", "pkg/k8s/utils.go", "patch %v"},
		{"pg", "2026-12-23T04:54:21.130Z\tERROR\tReconciler error" + opdTestKV("PerconaPGCluster") + ", \"error\": \"update status: get app host: get odpg-pgbouncer service: Service \\\"odpg-pgbouncer\\\" not found\"}", "percona/controller/pgcluster/status.go", "get %s service"},
		{"pg", "2026-12-23T04:54:59.186Z\tINFO\tBackup is starting" + opdTestKV("PerconaPGBackup") + ", \"backup\": \"x\", \"cluster\": \"odpg\"}", "percona/controller/pgbackup/controller.go", "Backup is starting"},
		{"pg", `time="2026-01-02T03:04:05Z" level=error msg="unable to fetch PerconaPGCluster" error="boom" version=2.8.2`, "percona/controller/pgcluster/controller.go", "unable to fetch PerconaPGCluster"},
	} {
		t.Run(c.op+" "+c.text, func(t *testing.T) {
			ix := opdSrcTestIndex(t, c.op)
			began := time.Now()
			got, _ := ix.FromLog(c.line)
			took := time.Since(began)
			if len(got) == 0 || !strings.Contains(got[0].File, c.file) || !strings.Contains(got[0].Text, c.text) {
				t.Errorf("want %s %q", c.file, c.text)
			}
			if t.Failed() || testing.Verbose() {
				for _, m := range got {
					t.Logf("%5.1f %-7s %s:%d %s | %s", m.Score, m.Kind, m.File, m.Line, m.Func, m.Text)
				}
			}
			if took > 200*time.Millisecond {
				t.Errorf("took %v", took)
			}
		})
	}
}

func TestOpdSrcReadPlace(t *testing.T) {
	r := opdReadLine("[mysql] 2026/12/23 05:24:30 packets.go:58 read tcp 10.42.0.9:37712->10.42.0.12:3306: i/o timeout")
	if r.Caller != "packets.go:58" || r.Msg != "read tcp 10.42.0.9:37712->10.42.0.12:3306: i/o timeout" {
		t.Errorf("%+v", r)
	}
	for text, want := range map[string]bool{"mc.log(err)": true, `klog.Errorf("error retrieving resource lock %v: %v", x, err)`: true, `logger.V(2).Info("x")`: true, "return err": false, "data := buf[4:]": false} {
		if opdSrcLogs.MatchString(text) != want {
			t.Errorf("%s: %v", text, !want)
		}
	}
}

// "create %s" somewhere must not look like the answer for an error whose words are not here.
func TestOpdSrcFromLogVague(t *testing.T) {
	ix := opdSrcTestIndex(t, "pxc")
	got, _ := ix.FromLog("2026-12-23T05:25:07.225Z\tERROR\tReconciler error\t{\"error\": \"failed to reconcile SSL.Please create your TLS secret manually or setup cert-manager correctly: create ca issuer\"}")
	for _, m := range got {
		if m.Score > 60 && !strings.Contains(m.Text, "SSL") {
			t.Errorf("%+v", m)
		}
	}
}

// at finds the place of a piece of text in a file: the line that holds line, the column of the name in it.
func opdSrcTestAt(t *testing.T, ix *opdSourceIndex, file, line, name string) (int, int) {
	t.Helper()
	for i, l := range strings.Split(ix.files[file].src, "\n") {
		if strings.Contains(l, line) {
			return i + 1, strings.Index(l, name) + 1
		}
	}
	t.Fatalf("no %q in %s", line, file)
	return 0, 0
}

func TestOpdSrcDef(t *testing.T) {
	ctl, upg := opdTestPxc+"controller.go", opdTestPxc+"upgrade.go"
	for _, c := range []struct {
		op, file, line, name string
		want, text           string // file and text of the definition
		approx               bool
	}{
		{"small", ctl, "err = r.deploy(ctx, o)", "deploy", ctl, "func (r *ReconcilePerconaXtraDBCluster) deploy(", false},
		{"small", ctl, "urr, err := r.reconcileUsers(ctx, o, userSecret)", "userSecret", ctl, "userSecret, err :=", false},
		{"small", upg, "primary, err := pxc.GetPrimaryPod(", "GetPrimaryPod", "pkg/pxc/pxc.go", "func GetPrimaryPod(", false},
		{"small", opdTestPxc + "users.go", "discarded, err := um.IsOldPassDiscarded(user)", "IsOldPassDiscarded", "pkg/pxc/users/users.go", "func (m *Manager) IsOldPassDiscarded", false},
		{"small", upg, "pod.Status.PodIP == primary", "primary ||", upg, "primary, err :=", false},
		{"small", ctl, "l := r.lockers.LoadOrCreate(request", "lockers", ctl, "lockers", false},
		{"pxc", ctl, "if o.Spec.ProxySQLEnabled() {", "ProxySQLEnabled", "pkg/apis/pxc/v1/pxc_types.go", "ProxySQLEnabled() bool", false},
		{"pxc", ctl, "if err := r.reconcileHAProxy(ctx, o, userReconcileResult", "haproxyAnnotations", opdTestPxc + "users.go", "haproxyAnnotations", false},
		{"pxc", upg, "cr.Spec.PXC.LivenessInitialDelaySeconds != nil", "LivenessInitialDelaySeconds", "pkg/apis/pxc/v1/pxc_types.go", "LivenessInitialDelaySeconds", false},
		{"pxc", ctl, "case naming.FinalizerDeleteSSL:", "FinalizerDeleteSSL", "pkg/naming/", "FinalizerDeleteSSL", false},
		{"pxc", upg, "for _, pod := range list.Items {", "Items", "mod:k8s.io/api@v0.36.1/core/v1/types.go", "Items []Pod", false},
		{"pxc", upg, "pod.Status.PodIP == primary", "PodIP", "mod:k8s.io/api@v0.36.1/core/v1/types.go", "PodIP string", false},
		{"pxc", ctl, "err := r.client.Get(ctx, request.NamespacedName, o)", "Get", "mod:sigs.k8s.io/controller-runtime@v0.24.1/pkg/client/interfaces.go", "Get(ctx", false},
		{"pg", "internal/controller/postgrescluster/controller.go", "rootCA, err = r.reconcileRootCertificate(ctx, cluster)", "reconcileRootCertificate", "internal/controller/postgrescluster/pki.go", "func (r *Reconciler) reconcileRootCertificate(", false},
		{"psmdb", "pkg/controller/perconaservermongodb/psmdb_controller.go", "err = r.reconcileMongos(ctx, cr)", "reconcileMongos", "pkg/controller/perconaservermongodb/", "reconcileMongos(ctx", false},
	} {
		t.Run(c.op+" "+c.name, func(t *testing.T) {
			ix := opdSrcTestIndex(t, c.op)
			if strings.HasPrefix(c.want, "mod:") && ix.pkgAt("k8s.io/api/core/v1", false) == nil {
				t.Skip("the dependencies are not here")
			}
			line, col := opdSrcTestAt(t, ix, c.file, c.line, c.name)
			began := time.Now()
			got, why, err := ix.Def(c.file, line, col)
			took := time.Since(began)
			if err != nil || len(got) == 0 {
				t.Fatalf("nothing: %v %s", err, why)
			}
			if d := got[0]; !strings.Contains(d.File, c.want) || !strings.Contains(d.Text, c.text) || d.Approx != c.approx {
				t.Errorf("got %+v", got)
			}
			if took > 600*time.Millisecond {
				t.Errorf("took %v", took)
			}
		})
	}
}

func TestOpdSrcFuncs(t *testing.T) {
	ix := opdSrcTestIndex(t, "small")
	full := "github.com/percona/percona-xtradb-cluster-operator/pkg/controller/pxc.(*ReconcilePerconaXtraDBCluster).Reconcile"
	for _, spec := range []string{"pxc.(*ReconcilePerconaXtraDBCluster).Reconcile", full, full + ".func1", full + ".func2.1", full + "-fm", "(*ReconcilePerconaXtraDBCluster).Reconcile",
		"github.com/percona/percona-xtradb-cluster-operator/pkg/controller/pxc.(*ReconcilePerconaXtraDBCluster[go.shape.struct { a/b.C int }]).Reconcile"} {
		if fn := ix.Func(spec); fn == nil || fn.Name != "Reconcile" || fn.Spec != "pxc.(*ReconcilePerconaXtraDBCluster).Reconcile" || fn.File != opdTestPxc+"controller.go" {
			t.Errorf("%s: %+v", spec, fn)
		}
	}
	if fn := ix.Func("pxc.nothing"); fn != nil {
		t.Errorf("nothing is %+v", fn)
	}
	rec := ix.Func("pxc.(*ReconcilePerconaXtraDBCluster).Reconcile")
	if fn := ix.FuncAt(rec.File, rec.Line+40); fn == nil || fn.Name != "Reconcile" {
		t.Errorf("FuncAt: %+v", fn)
	}
	if fn := ix.FuncAt(rec.File, 3); fn != nil {
		t.Errorf("line 3 is in %+v", fn)
	}
	if l := ix.Funcs("smartUp", 5); len(l) == 0 || l[0].Name != "smartUpdate" {
		t.Errorf("smartUp: %+v", l)
	}
	if l := ix.Funcs("rHAP", 5); len(l) == 0 || l[0].Name != "reconcileHAProxy" {
		t.Errorf("rHAP: %+v", l)
	}
	// Two packages of the PostgreSQL operator end the same: the spec says which.
	pg := opdSrcTestIndex(t, "pg")
	seen := map[string]bool{}
	for _, r := range pg.Reconcilers() {
		if seen[r.Spec] {
			t.Errorf("%s is there twice", r.Spec)
		}
		seen[r.Spec] = true
		if fn := pg.Func(r.Spec); fn == nil || fn.File != r.File {
			t.Errorf("%s finds %+v", r.Spec, fn)
		}
	}
	if fn := pg.Func("pgupgrade.(*PGUpgradeReconciler).Reconcile"); fn != nil {
		t.Errorf("an ambiguous name gave %s", fn.Spec)
	}
	if fn := pg.Func("main.main"); fn == nil || fn.File != "cmd/postgres-operator/main.go" {
		t.Errorf("main.main is %+v", fn)
	}
}

func opdSrcTestIDs(s []opdStep) string {
	out := []string{}
	for _, x := range s {
		out = append(out, x.ID)
	}
	return strings.Join(out, " ")
}

func TestOpdSrcSteps(t *testing.T) {
	ix := opdSrcTestIndex(t, "small")
	s := ix.StepsOf("pxc.(*ReconcilePerconaXtraDBCluster).Reconcile")
	if got := opdSrcTestIDs(s); !strings.HasPrefix(got, "deleteCerts deletePXCPods reconcileUsers ") || !strings.HasSuffix(got, " updateStatus") || !strings.Contains(got, " deploy updatePod ") {
		t.Errorf("steps: %s", got)
	}
	for _, x := range s {
		if x.ID == "deploy" && (x.Name != "Deploy" || x.From != "derived" || len(x.Steps) == 0 || x.Steps[0].ID != "deploy/updatePod" || len(x.Calls) != 1) {
			t.Errorf("deploy: %+v", x)
		}
	}
	// Through the function Reconcile hands the pass to.
	ps := opdSrcTestIndex(t, "ps")
	if got := opdSrcTestIDs(ps.StepsOf("ps.(*PerconaServerMySQLReconciler).Reconcile")); !strings.Contains(got, "ensureUserSecrets reconcileUsers ensureTLSSecret") || !strings.HasSuffix(got, " reconcileCRStatus") || strings.Contains(got, "doReconcile") {
		t.Errorf("ps: %s", got)
	}
	// A controller written as functions.
	pg := opdSrcTestIndex(t, "pg")
	if got := opdSrcTestIDs(pg.StepsOf("pgbackup.(*PGBackupReconciler).Reconcile")); got == "" {
		t.Error("pgbackup has no steps")
	} else {
		t.Log(got)
	}
}

func TestOpdSrcTitle(t *testing.T) {
	for in, want := range map[string]string{"reconcileUsers": "Users", "reconcilePersistentVolumes": "Persistent volumes", "reconcileHAProxy": "HAProxy", "deploy": "Deploy",
		"resyncPXCUsersWithProxySQL": "Resync PXC users with ProxySQL", "deletePVCs": "Delete PVCs", "getHostIPs": "Get host IPs", "reconcile": "Reconcile", "reconcilePVCName": "PVC name"} {
		if got := opdSrcTitle(in); got != want {
			t.Errorf("%s is %q, want %q", in, got, want)
		}
	}
}

func TestOpdSrcReturns(t *testing.T) {
	ix := opdSrcTestIndex(t, "small")
	f := ix.files[opdTestPxc+"controller.go"]
	ls := ix.ErrReturns("pxc.(*ReconcilePerconaXtraDBCluster).Reconcile")
	if len(ls) < 20 {
		t.Fatalf("%v", ls)
	}
	for _, l := range ls {
		if s := strings.TrimSpace(f.lineText(l)); !strings.HasPrefix(s, "return ") || strings.HasSuffix(s, ", nil") {
			t.Errorf("%d: %s", l, s)
		}
	}
	if got := ix.Results("pxc.(*ReconcilePerconaXtraDBCluster).Reconcile"); len(got) != 2 || got[0] != "" {
		t.Errorf("results %q", got)
	}
	pg := opdSrcTestIndex(t, "pg")
	if got := pg.Results("internal/controller/pgupgrade.(*PGUpgradeReconciler).Reconcile"); strings.Join(got, ",") != "result,err" {
		t.Errorf("results %q", got)
	}
}

func TestOpdSrcStatement(t *testing.T) {
	ix := opdSrcTestIndex(t, "small")
	upg := opdTestPxc + "upgrade.go"
	at := func(s string) int { l, _ := opdSrcTestAt(t, ix, upg, s, ""); return l }
	get := at("Name:      currentSet.Name,")
	if a, b := ix.Statement(upg, get); a != get-1 || b != get+2 {
		t.Errorf("call over lines: %d-%d, line %d", a, b, get)
	}
	list := at("LabelSelector: labels.SelectorFromSet(sfs.Labels()),")
	if a, b := ix.Statement(upg, list); a != list-5 || b != list+2 {
		t.Errorf("if over lines: %d-%d, line %d", a, b, list)
	}
	one := at("statefulSetChanged := false")
	if a, b := ix.Statement(upg, one); a != one || b != one {
		t.Errorf("one line: %d-%d", a, b)
	}
}

func TestOpdSrcIdents(t *testing.T) {
	ix := opdSrcTestIndex(t, "small")
	for _, c := range []struct{ file, line, want string }{
		{"upgrade.go", "if pod.Status.PodIP == primary || pod.Name == primary {", "pod.Status.PodIP primary pod.Name"},
		{"upgrade.go", "primary, err := pxc.GetPrimaryPod(ctx, r.client, cr)", "primary err ctx r.client cr"},
		{"upgrade.go", "primary = pxc.PodFQDN(pod.Name, currentSet)", "primary pod.Name currentSet"},
		{"controller.go", "err = r.deploy(ctx, o)", "err r ctx o"},
		{"controller.go", "if o.Spec.PXC.Expose.Enabled {", "o.Spec.PXC.Expose.Enabled"},
		{"upgrade.go", "Name:      currentSet.Name,", "currentSet.Name"},
	} {
		l, _ := opdSrcTestAt(t, ix, opdTestPxc+c.file, c.line, "")
		if got := strings.Join(ix.Idents(opdTestPxc+c.file, l), " "); got != c.want {
			t.Errorf("%s: %q, want %q", c.line, got, c.want)
		}
	}
}

func TestOpdSrcTags(t *testing.T) {
	for in, want := range map[string]string{"APIVersion": "apiVersion", "PodIP": "podIP", "ExternalIPs": "externalIPs", "UID": "uid", "IPs": "ips", "ClusterIP": "clusterIP", "NFS": "nfs", "Name": "name", "TLSSecret": "tlsSecret", "S3": "s3"} {
		if got := opdSrcJSONName(in); got != want {
			t.Errorf("%s is %s, want %s", in, got, want)
		}
	}
	check := func(ix *opdSourceIndex, typ, field, want string, sure bool) {
		t.Helper()
		if got, ok := ix.Tag(typ, field); got != want || ok != sure {
			t.Errorf("%s.%s is %q %v, want %q %v", typ, field, got, ok, want, sure)
		}
	}
	small := opdSrcTestIndex(t, "small")
	own := "github.com/percona/percona-xtradb-cluster-operator/pkg/apis/pxc/v1."
	check(small, "*"+own+"PXCBackupStatus", "CompletedAt", "completed", true)
	check(small, own+"PXCBackupStatus", "LastScheduled", "lastscheduled", true)
	check(small, own+"PerconaXtraDBClusterBackup", "TypeMeta", "", true)
	check(small, own+"PerconaXtraDBClusterBackup", "ObjectMeta", "metadata", true)
	check(small, "map[string]string", "PodIP", "podIP", false)
	var none *opdSourceIndex
	check(none, "k8s.io/api/core/v1.Volume", "VolumeSource", "", true)
	check(none, "k8s.io/api/core/v1.PodStatus", "PodIP", "podIP", true)
	check(none, "k8s.io/api/core/v1.ContainerStatus", "LastTerminationState", "lastState", true)
	check(none, "example.com/x.Y", "Zed", "zed", false)
	if small.pkgAt("k8s.io/api/apps/v1", false) != nil { // the same out of the dependencies' source
		check(small, "k8s.io/api/apps/v1.StatefulSetSpec", "Replicas", "replicas", true)
		check(small, "k8s.io/api/core/v1.Volume", "VolumeSource", "", true)
		check(small, "k8s.io/api/core/v1.ContainerStatus", "LastTerminationState", "lastState", true)
		check(small, "k8s.io/apimachinery/pkg/apis/meta/v1.ObjectMeta", "UID", "uid", true)
	}
}

func TestOpdSrcCallers(t *testing.T) {
	ix := opdSrcTestIndex(t, "small")
	callers, calls, fn := ix.Callers("pxc.(*ReconcilePerconaXtraDBCluster).updatePod")
	if fn == nil || len(callers) < 3 {
		t.Fatalf("%+v", callers)
	}
	for _, c := range callers {
		if c.Approx || !strings.Contains(c.Text, "updatePod(") {
			t.Errorf("caller %+v", c)
		}
	}
	found := false
	for _, c := range calls {
		found = found || (c.Func == "pxc.(*ReconcilePerconaXtraDBCluster).smartUpdate" && c.Own && c.File == opdTestPxc+"upgrade.go" && !c.Approx)
	}
	if !found {
		t.Errorf("calls %+v", calls)
	}
	// Through a variable whose type follows from what made it.
	if callers, _, _ = ix.Callers("users.(*Manager).IsOldPassDiscarded"); len(callers) != 1 || callers[0].Approx {
		t.Errorf("IsOldPassDiscarded: %+v", callers)
	}
	for _, op := range []string{"pxc", "ps", "psmdb", "pg"} {
		t.Run(op, func(t *testing.T) {
			ix := opdSrcTestIndex(t, op)
			for _, r := range append(ix.Reconcilers(), ix.Funcs("String", 1)...) {
				began := time.Now()
				a, b, _ := ix.Callers(r.Spec)
				if d := time.Since(began); d > 400*time.Millisecond { // the tests' build is several times slower
					t.Errorf("%s took %v", r.Spec, d)
				}
				own, sure := 0, 0
				for _, c := range b {
					if c.Own {
						own++
					}
					if !c.Approx {
						sure++
					}
				}
				t.Logf("%s: %d callers, %d calls, %d own, %d certain", r.Spec, len(a), len(b), own, sure)
			}
		})
	}
}

func TestOpdSrcSearch(t *testing.T) {
	ix := opdSrcTestIndex(t, "small")
	got, err := ix.Search("smartupdate(", false)
	if err != nil || got.Total < 2 || got.Files[0].Path == "" {
		t.Fatalf("%+v %v", got, err)
	}
	h := got.Files[0].Hits[0]
	if !strings.EqualFold(h.Text[h.Col:h.Col+h.Len], "smartUpdate(") {
		t.Errorf("%+v", h)
	}
	if got, err = ix.Search(`^func \(r \*\w+\) smart`, true); err != nil || got.Total != 1 || got.Files[0].Hits[0].Col != 0 || got.Files[0].Hits[0].Func == "" {
		t.Errorf("%+v %v", got, err)
	}
	if _, err = ix.Search("(", true); err == nil {
		t.Error("a broken expression passes")
	}
	if got, _ = ix.Search("err", false); !got.Cut || got.Total <= opdSrcMaxHits {
		t.Errorf("not cut at %d", got.Total)
	}
	pg := opdSrcTestIndex(t, "pg")
	for _, q := range []string{"reconcile", "zzzz"} {
		began := time.Now()
		got, _ = pg.Search(q, false)
		t.Logf("%s: %d in %v", q, got.Total, time.Since(began))
		if time.Since(began) > 600*time.Millisecond {
			t.Errorf("%s took %v", q, time.Since(began))
		}
	}
}

func TestOpdSrcBuildTime(t *testing.T) {
	for _, op := range []string{"pxc", "ps", "psmdb", "pg"} {
		t.Run(op, func(t *testing.T) {
			if ix := opdSrcTestIndex(t, op); ix.Built > 2*time.Second {
				t.Errorf("%v", ix.Built)
			}
		})
	}
}

// opdSrcEngine runs a node's shell lines here, with the node's directories where the test put them.
type opdSrcEngine struct {
	Engine
	move  *strings.Replacer
	execs *int
	noTar bool
	tars  map[string][]byte
}

func (e opdSrcEngine) Exec(ctx context.Context, _ string, cmd, _ []string) (ExecResult, error) {
	*e.execs++
	line := e.move.Replace(cmd[2])
	if e.noTar && strings.Contains(line, "tar ") {
		return ExecResult{Code: 1, Stderr: "tar: unrecognized option"}, nil
	}
	c := exec.CommandContext(ctx, "sh", "-c", line)
	var out, errs bytes.Buffer
	c.Stdout, c.Stderr = &out, &errs
	c.Run()
	return ExecResult{Stdout: out.String(), Stderr: errs.String(), Code: c.ProcessState.ExitCode()}, nil
}

func (e opdSrcEngine) GetArchiveStream(_ context.Context, _, p string) (io.ReadCloser, error) {
	if b := e.tars[p]; b != nil {
		return io.NopCloser(bytes.NewReader(b)), nil
	}
	return nil, fmt.Errorf("no such path: %s", p)
}

func TestOpdSrcHTTP(t *testing.T) {
	app := newTestApp(t)
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "x.db"))
	u, _ := app.store.CreateUser("owner")
	st, _ := debugTestStack(t, app, u.ID, nil)
	src, deps := t.TempDir(), t.TempDir()
	put := func(p, s string) {
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files := opdSrcTestRead(t, filepath.Join("testdata", "opdebug", "src"))
	for p, s := range files {
		put(filepath.Join(src, p), s)
	}
	put(filepath.Join(src, "vendor", "x", "x.go"), "package x")
	crt := filepath.Join(deps, "mod", "sigs.k8s.io", "controller-runtime@v0.24.1", "pkg")
	put(filepath.Join(crt, "internal", "controller", "controller.go"), "package controller\n\nfunc reconcileHandler() {\n\tlog.Error(err, \"Reconciler error\")\n}\n")
	put(filepath.Join(crt, "client", "interfaces.go"), "package client\n\ntype Client interface {\n\tGet(ctx context.Context, obj Object) error\n}\n")
	n := 0
	eng := opdSrcEngine{execs: &n, move: strings.NewReplacer("/root/percona-xtradb-cluster-operator-1.20.0", src, opdSrcDepRoot, deps)}
	ask := func(h func(*App, http.ResponseWriter, *http.Request), method, q, body string) (int, map[string]any) {
		t.Helper()
		r := httptest.NewRequest(method, "/x?"+q, strings.NewReader(body))
		s := &k8sSource{ID: fmt.Sprintf("live:%d/f1", st.ID), Kind: "live", StackID: st.ID, FrameID: "f1", a: app}
		ctx := withEngine(context.WithValue(r.Context(), k8sSourceKey{}, s), eng)
		r = r.WithContext(context.WithValue(ctx, principalKey{}, principal{User: u}))
		w := httptest.NewRecorder()
		h(app, w, r)
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	esc := url.QueryEscape
	code, got := ask((*App).handleOpdSourceFiles, "GET", "", "")
	if code != 200 || len(got["files"].([]any)) != len(files)-1 || got["startFile"] != "pkg/controller/pxc/controller.go" {
		t.Fatalf("files %d %v", code, got)
	}
	if _, got = ask((*App).handleOpdSourceFiles, "GET", "where=deps", ""); fmt.Sprint(got["files"]) != "[mod:sigs.k8s.io/controller-runtime@v0.24.1/pkg/client/interfaces.go mod:sigs.k8s.io/controller-runtime@v0.24.1/pkg/internal/controller/controller.go]" {
		t.Errorf("deps %v", got)
	}
	if code, got = ask((*App).handleOpdSourceFile, "GET", "path=pkg/pxc/pxc.go", ""); code != 200 || got["content"] != files["pkg/pxc/pxc.go"] {
		t.Errorf("file %d", code)
	}
	for _, p := range []string{"../../etc/passwd", "/etc/passwd", "nope.go"} {
		if code, _ = ask((*App).handleOpdSourceFile, "GET", "path="+esc(p), ""); code != 404 {
			t.Errorf("%s gives %d", p, code)
		}
	}
	if code, got = ask((*App).handleOpdSourceOutline, "GET", "path=pkg/pxc/users/users.go", ""); code != 200 || got["package"] != "users" || len(got["funcs"].([]any)) < 5 || got["imports"].(map[string]any)["errors"] != "github.com/pkg/errors" {
		t.Errorf("outline %d %v", code, got)
	}
	if code, got = ask((*App).handleOpdSourceOutline, "GET", "path="+esc("mod:sigs.k8s.io/controller-runtime@v0.24.1/pkg/client/interfaces.go"), ""); code != 200 || got["package"] != "client" {
		t.Errorf("outline of a dependency %d %v", code, got)
	}
	if code, got = ask((*App).handleOpdSourceSearch, "GET", "where=deps&q="+esc("reconciler ERROR"), ""); code != 200 || got["total"] != 1.0 {
		t.Errorf("search deps %d %v", code, got)
	}
	if code, got = ask((*App).handleOpdSourceSearch, "GET", "q="+esc("get primary pod"), ""); code != 200 || got["total"] != 1.0 {
		t.Errorf("search %d %v", code, got)
	}
	if code, _ = ask((*App).handleOpdSourceSearch, "GET", "re=1&q="+esc("(("), ""); code != 400 {
		t.Errorf("a broken expression gives %d", code)
	}
	if code, got = ask((*App).handleOpdSourceFuncs, "GET", "q=deploy", ""); code != 200 || got["funcs"].([]any)[0].(map[string]any)["name"] != "deploy" {
		t.Errorf("funcs %d %v", code, got)
	}
	ix := opdSrcTestIndex(t, "small")
	line, col := opdSrcTestAt(t, ix, opdTestPxc+"controller.go", "err = r.deploy(ctx, o)", "deploy")
	if code, got = ask((*App).handleOpdSourceDef, "GET", fmt.Sprintf("path=%s&line=%d&col=%d", opdTestPxc+"controller.go", line, col), ""); code != 200 || got["defs"].([]any)[0].(map[string]any)["func"] != "pxc.(*ReconcilePerconaXtraDBCluster).deploy" {
		t.Errorf("def %d %v", code, got)
	}
	if code, got = ask((*App).handleOpdSourceCallers, "GET", "func="+esc("pxc.(*ReconcilePerconaXtraDBCluster).deploy"), ""); code != 200 || len(got["callers"].([]any)) != 1 {
		t.Errorf("callers %d %v", code, got)
	}
	body, _ := json.Marshal(map[string]string{"line": "2026-12-23T05:24:30.534Z\tERROR\tReconciler error\t{\"reconcileID\": \"abc\", \"error\": \"nothing of ours\"}"})
	if code, got = ask((*App).handleOpdSourceFromLog, "POST", "", string(body)); code != 200 || len(got["matches"].([]any)) != 1 || got["matches"].([]any)[0].(map[string]any)["func"] != "controller.reconcileHandler" || got["note"] == "" {
		t.Errorf("a library's line %d %v", code, got)
	}
	if n > 12 {
		t.Errorf("%d trips to the node", n)
	}

	// Another release: kept from an earlier download, with one function changed.
	var tgz bytes.Buffer
	zw := gzip.NewWriter(&tgz)
	old := map[string]string{}
	for p, s := range files {
		old["percona-xtradb-cluster-operator-1.19.0/"+p] = strings.Replace(s, `"get primary pod"`, `"get the primary"`, 1)
	}
	zw.Write(tarTree(t, old))
	zw.Close()
	put(opdSrcTarball("pxc", "1.19.0"), tgz.String())
	dir := t.TempDir()
	put(filepath.Join(dir, versionsFileNameFor(platformArch())), "operators:\n  pxc:\n    latest: 1.20.0\n    versions:\n      - 1.20.0\n      - 1.19.0\n      - 1.18.0\n")
	t.Setenv("VERSIONS_FILE", filepath.Join(dir, "versions.yaml"))
	code, got = ask((*App).handleOpdSourceVersions, "GET", "", "")
	have := []string{}
	if l, ok := got["versions"].([]any); ok {
		for _, v := range l {
			have = append(have, fmt.Sprint(v.(map[string]any)["version"], v.(map[string]any)["have"]))
		}
	}
	if code != 200 || got["current"] != "1.20.0" || strings.Join(have, " ") != "1.18.0false 1.19.0true 1.20.0true" {
		t.Errorf("versions %d %v", code, got)
	}
	code, got = ask((*App).handleOpdSourceOther, "GET", "version=1.19.0&func="+esc("pxc.(*ReconcilePerconaXtraDBCluster).smartUpdate"), "")
	b, _ := got["b"].(map[string]any)
	if code != 200 || b == nil || !strings.Contains(fmt.Sprint(b["text"]), "get the primary") || fmt.Sprint(got["changedIn"]) != "[1.20.0]" || got["same"] != false {
		t.Errorf("other %d how %v same %v changedIn %v", code, got["how"], got["same"], got["changedIn"])
	}
	if code, got = ask((*App).handleOpdSourceOther, "GET", "version=1.19.0&func="+esc("pxc.(*ReconcilePerconaXtraDBCluster).deploy"), ""); code != 200 || got["same"] != true || len(got["changedIn"].([]any)) != 0 {
		t.Errorf("unchanged %d %v %v", code, got["same"], got["changedIn"])
	}
}

// A node whose tar takes no list gives the directory whole.
func TestOpdSrcFetchWhole(t *testing.T) {
	n := 0
	eng := opdSrcEngine{execs: &n, noTar: true, move: strings.NewReplacer(), tars: map[string][]byte{"/root/op-1": tarTree(t, map[string]string{"op-1/": "", "op-1/go.mod": "module x", "op-1/a/a.go": "package a", "op-1/deploy/cr.yaml": "x"})}}
	got, err := (&App{}).opdSrcFetch(withEngine(t.Context(), eng), "c", "/root/op-1")
	if err != nil || len(got) != 2 || got["a/a.go"] != "package a" {
		t.Errorf("%v %v", got, err)
	}
	if _, err = (&App{}).opdSrcFetch(withEngine(t.Context(), eng), "c", "/root/none"); err == nil {
		t.Error("no error for a directory that is not there")
	}
}
