package main

import (
	"encoding/json"
	"math/big"
	"os"
	"strings"
	"testing"
	"time"
)

// The values in testdata/opdebug/val came out of Delve: *-cr.json and locals.json from the live
// operators (PXC, Percona Server for MySQL, MongoDB), built.json from a program that holds the types
// the readers know. Addresses are reduced to 1, and every secret in them is an "example-…".

func opdLoadVals(t *testing.T, file string) map[string]dlvVariable {
	t.Helper()
	b, err := os.ReadFile("testdata/opdebug/val/" + file)
	if err != nil {
		t.Fatal(err)
	}
	var list []dlvVariable
	if err := json.Unmarshal(b, &list); err != nil {
		t.Fatal(err)
	}
	out := map[string]dlvVariable{}
	for _, v := range list {
		out[v.Name] = v
	}
	return out
}

var opdTestNow = time.Date(2026, 12, 23, 4, 53, 52, 0, time.UTC)

func opdKidNamed(t *testing.T, v opdValue, path ...string) opdValue {
	t.Helper()
next:
	for _, n := range path {
		for _, k := range v.Kids {
			if k.Name == n {
				v = k
				continue next
			}
		}
		t.Fatalf("%s has no %s", v.Name, n)
	}
	return v
}

func TestOpdValReaders(t *testing.T) {
	vals := opdLoadVals(t, "built.json")
	for k, v := range opdLoadVals(t, "locals.json") {
		vals[k] = v
	}
	for k, v := range opdLoadVals(t, "pxc-cr-d2.json") {
		vals[k] = v
	}
	for _, c := range []struct{ name, text, reader, typ string }{
		{"at", "2026-12-23T04:49:52Z (4m ago)", "time", "metav1.Time"},
		{"zero", "not set", "time", "time.Time"},
		{"zone", "2026-12-23T08:00:00Z (in 3h)", "time", "time.Time"},
		{"wait", "1m30s", "duration", "time.Duration"},
		{"added", "1536Mi", "quantity", "resource.Quantity"},
		{"huge", "12345678901234567890123", "quantity", "resource.Quantity"},
		{"port", "3306", "intstr", "intstr.IntOrString"},
		{"pct", `"25%"`, "intstr", "intstr.IntOrString"},
		{"text", `"wsrep_cluster_size=3"`, "bytes", "[]uint8"},
		{"blob", "000102fffe0909090909090909090909… (18 bytes)", "bytes", "[]uint8"},
		{"pod", "Pod cluster1-pxc-2 · Running", "object", "*corev1.Pod"},
		{"obj", "Pod cluster1-pxc-2 · Running", "object", "*corev1.Pod"}, // behind an interface
		{"gone", "Pod cluster1-pxc-2 · Terminating", "object", "*corev1.Pod"},
		{"sfs", "StatefulSet cluster1-pxc · 2/3 ready", "object", "appsv1.StatefulSet"},
		{"list", "PodList · 3: cluster1-pxc-0, cluster1-pxc-1, cluster1-pxc-2", "object", "corev1.PodList"},
		{"secret", "Secret internal-cluster1 · 2 keys", "object", "*corev1.Secret"},
		{"un", "PerconaServerMongoDB x · initializing", "object", "*unstructured.Unstructured"},
		{"cr", "PerconaXtraDBCluster odpxc · ready", "object", "*pxcv1.PerconaXtraDBCluster"},
		{"key", "default/cluster1", "ref", "types.NamespacedName"},
		{"request", "default/odpsmdb", "ref", "reconcile.Request"},
		{"rr", "run again in 5s", "", "reconcile.Result"},
		{"mu", "locked", "", "sync.Mutex"},
		{"rw", "unlocked", "", "sync.RWMutex"},
		{"once", "done", "", "sync.Once"},
		{"ch", "channel, holds 1 of 4", "", "chan int"},
		{"done", "context, ended: context canceled", "pointer", "*context.cancelCtx"},
		{"nilPod", "nil", "", "*corev1.Pod"},
		{"nilMap", "nil", "", "map[string]string"},
		{"eNil", "nil", "", "error"},
		{"matrix", "1 entry: default/cluster1=1", "", "map[types.NamespacedName]int"},
		{"clusterCondition", "(empty)", "", "psmdbv1.ClusterCondition"},
		{"log", "logger", "", "logr.Logger"},
	} {
		v, ok := vals[c.name]
		if !ok {
			t.Errorf("no value %s", c.name)
			continue
		}
		got := opdRead(v, opdReadOpts{Now: opdTestNow})
		if got.Text != c.text || got.Reader != c.reader || got.Type != c.typ {
			t.Errorf("%s: %q <%s> %s, want %q <%s> %s", c.name, got.Text, got.Reader, got.Type, c.text, c.reader, c.typ)
		}
		if got.V == nil {
			t.Errorf("%s: no V", c.name)
		}
	}
	for _, m := range opdRead(vals["quantities"], opdReadOpts{Depth: 1}).Kids {
		want := map[string]string{"0.5": "500m", "1.1": "1100m", "2.5Gi": "2560Mi", "6000": "6k"}[m.Name]
		if want == "" {
			want = m.Name
		}
		if m.Text != want {
			t.Errorf("quantity %s reads %s", m.Name, m.Text)
		}
	}
}

func TestOpdValQuantityText(t *testing.T) {
	for _, c := range []struct {
		n, scale int64
		format   string
		want     string
	}{
		{6, 9, "DecimalSI", "6G"}, {600, -3, "DecimalSI", "600m"}, {1, 0, "DecimalSI", "1"}, {1000, -3, "DecimalSI", "1"},
		{1 << 30, 0, "BinarySI", "1Gi"}, {1536 << 20, 0, "BinarySI", "1536Mi"}, {1000, 0, "BinarySI", "1k"}, {15, -1, "BinarySI", "1500m"},
		{1, 3, "DecimalExponent", "1e3"}, {12, 2, "DecimalSI", "1200"}, {5, 21, "DecimalSI", "5e21"}, {-3, 0, "DecimalSI", "-3"}, {0, 5, "BinarySI", "0"},
		{2048, 3, "BinarySI", "2000Ki"},
	} {
		if got := opdQuantityText(big.NewInt(c.n), c.scale, c.format); got != c.want {
			t.Errorf("%d e%d %s = %s, want %s", c.n, c.scale, c.format, got, c.want)
		}
	}
}

func TestOpdValTime(t *testing.T) {
	mk := func(wall, ext string) dlvVariable {
		return dlvVariable{Type: "time.Time", Kind: dkStruct, Len: 3, Children: []dlvVariable{
			{Name: "wall", Type: "uint64", Kind: dkUint8, Value: wall}, {Name: "ext", Type: "int64", Kind: dkInt, Value: ext}, {Name: "loc", Type: "*time.Location", Kind: dkPtr, Value: "0"}}}
	}
	at := time.Date(2026, 12, 23, 4, 49, 52, 123456789, time.UTC)
	sec := at.Unix() - opdYear1Unix
	mono := uint64(1)<<63 | uint64(sec-opdWall1885)<<30 | 123456789
	for name, v := range map[string]dlvVariable{
		"monotonic": mk(big.NewInt(0).SetUint64(mono).String(), "987654321"),
		"plain":     mk("123456789", big.NewInt(sec).String()),
	} {
		if got, ok := opdTimeOf(&v); !ok || !got.Equal(at) {
			t.Errorf("%s: %v %v", name, got, ok)
		}
	}
	// Not loaded deep enough for the fields, but Delve's own text is there.
	if got, ok := opdTimeOf(&dlvVariable{Type: "time.Time", Kind: dkStruct, Value: "2026-12-23T05:49:52+01:00, +123"}); !ok || !got.Equal(at.Truncate(time.Second)) {
		t.Error(got, ok)
	}
}

func TestOpdValErrors(t *testing.T) {
	vals := opdLoadVals(t, "built.json")
	refused := "dial: dial tcp 10.42.1.14:33062: connect: connection refused"
	for name, want := range map[string]string{
		"ePlain": `pods "cluster1-pxc-2" not found`,
		"eWrap":  "reconcile users: connect to cluster1: " + refused,
		"eFund":  "fundamental",
		"eMsg":   "outer: inner",
		"eAPI":   `get secret: secrets "internal-cluster1" not found`,
		"eSQL":   "ping: Error 1045 (28000): Access denied for user 'monitor'@'10.42.0.9' (using password: YES)",
		"eMongo": "rs status: (AuthenticationFailed) Authentication failed.",
		"eAgg":   `[pods "cluster1-pxc-2" not found, fundamental]`,
		"eJoin":  `pods "cluster1-pxc-2" not found; fundamental`,
		"eMany":  `pods "cluster1-pxc-2" not found; fundamental`,
		"eTwo":   `both: pods "cluster1-pxc-2" not found and fundamental`,
		"eCtx":   "context deadline exceeded",
		"eDNS":   "lookup cluster1-pxc-0.cluster1-pxc on 10.43.0.10:53: no such host",
		"eURL":   `Get "https://10.43.0.1:443/api": context canceled`,
		"eDSN":   "open mongodb://admin:***@host:27017/admin: refused",
		"eNil":   "",
	} {
		if got := opdErrText(vals[name]); got != want {
			t.Errorf("%s:\n got %s\nwant %s", name, got, want)
		}
		if got := opdRead(vals[name], opdReadOpts{}); want != "" && (got.Text != want || got.Reader != "error") {
			t.Errorf("%s reads %q <%s>", name, got.Text, got.Reader)
		}
	}
	var own []string
	for _, r := range opdRead(vals["eWrap"], opdReadOpts{}).Rows[1:] {
		own = append(own, r[0]+" <"+r[1]+">")
	}
	want := "reconcile users <errors.withMessage>|connect to cluster1 <errors.withMessage>|dial <fmt.wrapError>|dial tcp 10.42.1.14:33062 <net.OpError>|connect <os.SyscallError>|connection refused <syscall.Errno>"
	if got := strings.Join(own, "|"); got != want {
		t.Errorf("layers:\n got %s\nwant %s", got, want)
	}
	// A type nobody knows.
	odd := dlvVariable{Type: "error", Kind: dkInterface, Addr: 1, Children: []dlvVariable{{Type: "example.com/x.Oops", Kind: dkStruct, Addr: 1, Len: 2, Children: []dlvVariable{
		{Name: "Msg", Type: "string", Kind: dkString, Value: "no quorum", Len: 9}, {Name: "Cause", Type: "error", Kind: dkInterface, Children: vals["eFund"].Children}}}}}
	if got := opdErrText(odd); got != "no quorum: fundamental" {
		t.Error(got)
	}
	if got := opdMaskErr("password: example-pw-1"); strings.Contains(got, "example") {
		t.Error(got)
	}
}

func TestOpdValTree(t *testing.T) {
	vals := opdLoadVals(t, "built.json")
	v := vals["pod"]
	got := opdRead(v, opdReadOpts{Depth: 5, Now: opdTestNow, Expr: "pod"})
	if o := got.Object; o == nil || *o != (opdObjRef{"v1", "Pod", "default", "cluster1-pxc-2", "41200"}) {
		t.Errorf("object %+v", got.Object)
	}
	img := opdKidNamed(t, got, "Spec", "Containers", "[0]", "Image")
	if img.Text != `"percona/percona-xtradb-cluster:8.4.8-8.1"` || img.Expr != "pod.Spec.Containers[0].Image" || img.Seg != ".Image" || !img.Edit {
		t.Errorf("%+v", img)
	}
	l := opdKidNamed(t, got, "ObjectMeta", "Labels")
	if l.Text != "app.kubernetes.io/component=pxc, controller-revision-hash=cluster1-pxc-6d9f" || l.Reader != "labels" || l.Kids[0].Seg != `["app.kubernetes.io/component"]` {
		t.Errorf("%+v", l)
	}
	c := opdKidNamed(t, got, "Status", "Conditions")
	if c.Text != "Ready=True, PodScheduled=True" || len(c.Rows) != 3 || c.Rows[1][4] != "2026-12-23T04:49:52Z (4m ago)" {
		t.Errorf("%+v", c)
	}
	for _, x := range []struct{ field, text string }{
		{"Ports", "1 item: mysql 3306/TCP"}, {"VolumeMounts", "1 item: datadir at /var/lib/mysql"}, {"Resources", "requests cpu=600m, memory=1G"},
		{"Env", "3 items: MYSQL_ROOT_PASSWORD=***, CLUSTER_NAME=cluster1, MONITOR_PASSWORD from key monitor of Secret internal-cluster1"},
		{"Command", `5 items: "mysql", "-uroot", -p***, "-e", "select 1"`},
	} {
		if k := opdKidNamed(t, got, "Spec", "Containers", "[0]", x.field); k.Text != x.text {
			t.Errorf("%s: %s", x.field, k.Text)
		}
	}
	// A slice loaded from its 64th element on counts from there; the rest is in More.
	env := *opdFieldOf(opdFollow(opdFieldOf(&v, "Spec", "Containers")).v.Children[0].V(), "Env")
	env.Len = 70
	page := opdRead(env, opdReadOpts{Depth: 1, Offset: 64})
	if page.Kids[0].Name != "[64]" || page.Kids[2].Seg != "[66]" || page.More != 3 {
		t.Errorf("page %s %s more %d", page.Kids[0].Name, page.Kids[2].Seg, page.More)
	}
	// Depth 0 counts.
	if got := opdRead(vals["user"], opdReadOpts{}); got.More != 3 || got.Kids != nil {
		t.Errorf("%+v", got)
	}
	// Through interfaces.
	un := opdRead(vals["un"], opdReadOpts{Depth: 3, Expr: "un"})
	if k := opdKidNamed(t, un, "Object", "status", "state"); k.Expr != `un.Object["status"].(data)["state"]` {
		t.Error(k.Expr)
	}
	if k := opdKidNamed(t, opdRead(vals["eWrap"], opdReadOpts{Depth: 2, Expr: "eWrap"}), "error", "msg"); k.Expr != "eWrap.(data).error.(data).msg" {
		t.Error(k.Expr)
	}
	// What cannot be read, was not loaded, or is not set yet says so.
	if got := opdRead(dlvVariable{Name: "x", Type: "string", Kind: dkString, Unreadable: "input/output error"}, opdReadOpts{}); got.Text != "(cannot be read: input/output error)" {
		t.Error(got.Text)
	}
	cond := opdRead(opdLoadVals(t, "locals.json")["clusterCondition"], opdReadOpts{Depth: 1})
	if k := opdKidNamed(t, cond, "Type"); k.Text != "(not set yet)" {
		t.Error(k.Text)
	}
	d2 := opdRead(opdLoadVals(t, "pxc-cr-d2.json")["cr"], opdReadOpts{Depth: 2})
	if k := opdKidNamed(t, d2, "Status", "Conditions"); k.Text != "3 items" && k.Text != "3 items, not loaded" || k.More != 3 {
		t.Errorf("%q %d", k.Text, k.More)
	}
	sh := dlvVariable{Name: "err", Type: "int", Kind: dkInt, Value: "3", Flags: dfShadowed, Addr: 1}
	if got := opdRead(sh, opdReadOpts{}); !got.Shadowed || !got.Edit {
		t.Errorf("%+v", got)
	}
}

func (v dlvVariable) V() *dlvVariable { return &v }

func TestOpdValMasking(t *testing.T) {
	// Nothing of a secret in any form a value leaves the operator in.
	for _, file := range []string{"built.json", "locals.json", "pxc-cr.json", "psmdb-cr.json", "ps-cr.json"} {
		vals := opdLoadVals(t, file)
		var list []dlvVariable
		for name, v := range vals {
			if file == "built.json" && name == "long" {
				continue
			}
			list = append(list, v)
			doc := opdDoc(v, nil)
			raw := opdDocReveal(v, nil)
			for how, text := range map[string]string{"doc": opdYAMLReveal(doc), "yaml": opdYAMLOf(raw), "json": opdJSONOf(doc), "go": opdGoLiteral(v)} {
				if name != "copied" { // only its value says what it is
					opdNoSecret(t, file+" "+name+" "+how, text)
				}
			}
		}
		b, _ := json.Marshal(opdReadAll(list, opdReadOpts{Depth: 30}))
		opdNoSecret(t, file+" read together", string(b))
	}

	vals := opdLoadVals(t, "built.json")
	s := opdRead(vals["secret"], opdReadOpts{Depth: 2})
	if k := opdKidNamed(t, s, "Data", "root"); k.Text != k8sMasked || !k.Secret || k.Edit {
		t.Errorf("%+v", k)
	}
	// Its data opened on its own, as "children" does.
	data := *opdFieldOf(vals["secret"].V(), "Data")
	data.Name, data.Type, data.RealType = "[0]", "example.com/x.Odd", ""
	if got := opdRead(data, opdReadOpts{Depth: 1, Secret: true}); got.Kids[0].Text != k8sMasked {
		t.Errorf("%+v", got.Kids[0])
	}
	if got := opdRead(vals["secret"], opdReadOpts{Depth: 2, Reveal: true}); opdKidNamed(t, got, "Data", "root").Text != `"example-1secret"` {
		t.Error("reveal hides")
	}
	if got := opdYAMLReveal(opdDocReveal(vals["user"], nil)); !strings.Contains(got, "example-4secret") {
		t.Error(got)
	}
	// Which Secret something reads stays visible.
	cr := opdYAMLOf(opdDoc(opdLoadVals(t, "psmdb-cr.json")["cr"], nil))
	for _, want := range []string{"users: odpsmdb-secrets", "encryptionKey: odpsmdb-mongodb-encryption-key"} {
		if !strings.Contains(cr, want) {
			t.Errorf("no %q in\n%s", want, cr)
		}
	}
	// By name: the operators' own structs and variables.
	str := func(name, val string) dlvVariable {
		return dlvVariable{Name: name, Type: "string", Kind: dkString, Value: val, Len: int64(len(val)), Addr: 1}
	}
	for _, n := range []string{"Pass", "pass", "Password", "Passwd", "pxcPass", "operatorPass", "SecretAccessKey", "SessionToken", "AccountKey", "password", "verifier", "creds", "pw", "token",
		"BearerToken", "PXC_PASS", "passwordHash", "currPass", "apiKey", "RegistrationToken"} {
		if got := opdRead(str(n, "hunter-2x"), opdReadOpts{}); got.Text != k8sMasked || !got.Secret {
			t.Errorf("%s shows %s", n, got.Text)
		}
	}
	for _, n := range []string{"secretName", "passwordSecret", "keyPath", "tokenPath", "passKey", "clusterName", "SecretsName", "CredentialsSecret", "Key"} {
		if got := opdRead(str(n, "hunter-2x"), opdReadOpts{}); got.Secret {
			t.Errorf("%s is hidden", n)
		}
	}
	for in, want := range map[string]string{
		"root:hunter2@tcp(10.0.0.1:3306)/mysql":             "root:***@tcp(10.0.0.1:3306)/mysql",
		"root:hunter2@/mysql":                               "root:***@/mysql",
		"mongodb://admin:hunter2@a:27017,b:27017/?ssl=true": "mongodb://admin:***@a:27017,b:27017/?ssl=true",
		"postgres://u:hunter2@db/app":                       "postgres://u:***@db/app",
		"host=db user=u password=hunter2 dbname=x":          "host=db user=u password=*** dbname=x",
		`{"kind":"Secret","data":{"root":"aHVudGVyMg=="}}`:  "(a Secret, not shown)",
		"ALTER USER 'x'@'%' IDENTIFIED BY 'hunter2'":        "ALTER USER 'x'@'%' IDENTIFIED BY '***'",
	} {
		if got := opdMaskString("", in, false); got != want {
			t.Errorf("%s\n got %s\nwant %s", in, got, want)
		}
	}
	if got := opdMaskString("uri", "mongodb://admin:hunt", true); strings.Contains(got, "hunt") {
		t.Error(got)
	}
}

func opdNoSecret(t *testing.T, where, text string) {
	t.Helper()
	low := strings.ToLower(text)
	for _, bad := range []string{"1secret", "2secret", "3secret", "4secret", "5secret", "6secret", "7secret", "8secret", "9secret", "lab-secret", "example-token",
		opdBase64Of("example-1secret"), opdBase64Of("example-6secret"), opdBase64Of("example-lab-secret-1")} {
		if i := strings.Index(low, strings.ToLower(bad)); i >= 0 {
			t.Errorf("%s: %q in …%s…", where, bad, text[max(0, i-60):min(len(text), i+30)])
		}
	}
}

func opdBase64Of(s string) string {
	b, _ := json.Marshal([]byte(s))
	return strings.Trim(string(b), `"=`)
}

func TestOpdValYAML(t *testing.T) {
	vals := opdLoadVals(t, "built.json")
	want, err := os.ReadFile("testdata/opdebug/val/pod.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if got := opdYAMLOf(opdDoc(vals["pod"], nil)); got != string(want) {
		t.Errorf("pod:\n%s", got)
	}
	for _, c := range []struct {
		file string
		want []string
	}{
		{"pxc-cr.json", []string{"apiVersion: pxc.percona.com/v1\nkind: PerconaXtraDBCluster\nmetadata:\n  creationTimestamp: \"2026-12-23T04:49:52Z\"\n", "\n  crVersion: 1.20.0\n",
			"\n    gracePeriod: 600\n", "\n            storage: 6G\n", "caValidityDuration: 26280h0m0s", "vaultSecretName: odpxc-vault", "\n  state: ready\n", "\n          storageName:"[:1]}},
		{"psmdb-cr.json", []string{"kind: PerconaServerMongoDB\n", "\n  state: ready\n"}},
		{"ps-cr.json", []string{"kind: PerconaServerMySQL\n", "\n  state: ready\n", "\n  mysql:\n"}},
	} {
		start := time.Now()
		got := opdYAMLOf(opdDoc(opdLoadVals(t, c.file)["cr"], nil))
		if d := time.Since(start); d > 200*time.Millisecond {
			t.Errorf("%s took %v", c.file, d)
		}
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: no %q in\n%s", c.file, w, got)
			}
		}
		if strings.Contains(got, "managedFields") || strings.Contains(got, "ObjectMeta") {
			t.Errorf("%s:\n%s", c.file, got)
		}
	}
	// What was not loaded says so rather than being left out.
	doc := opdDoc(opdLoadVals(t, "pxc-cr-d2.json")["cr"], nil)
	if !opdDocCut(doc) || !strings.Contains(opdYAMLOf(doc), "creationTimestamp: (not loaded)") {
		t.Error(opdYAMLOf(doc))
	}
	if opdDocCut(opdDoc(vals["pod"], nil)) {
		t.Error("the pod is whole")
	}
}

func TestOpdValRef(t *testing.T) {
	vals := opdLoadVals(t, "built.json")
	for name, want := range map[string]opdObjRef{
		"sfs": {"apps/v1", "StatefulSet", "default", "cluster1-pxc", "41100"},
		"obj": {"v1", "Pod", "default", "cluster1-pxc-2", "41200"},
		"un":  {"psmdb.percona.com/v1", "PerconaServerMongoDB", "default", "x", ""},
	} {
		if got := opdRefOf(vals[name]); got == nil || *got != want {
			t.Errorf("%s: %+v", name, got)
		}
	}
	for _, n := range []string{"user", "eWrap", "nilPod", "at", "list"} {
		if got := opdRefOf(vals[n]); got != nil {
			t.Errorf("%s is %+v", n, got)
		}
	}
	for imp, want := range map[string]string{
		"k8s.io/api/core/v1": "v1", "k8s.io/api/networking/v1": "networking.k8s.io/v1", "k8s.io/api/rbac/v1": "rbac.authorization.k8s.io/v1",
		"github.com/percona/percona-postgresql-operator/v2/pkg/apis/pgv2.percona.com/v2":                       "pgv2.percona.com/v2",
		"github.com/percona/percona-postgresql-operator/v2/pkg/apis/postgres-operator.crunchydata.com/v1beta1": "postgres-operator.crunchydata.com/v1beta1",
		"github.com/percona/percona-server-mongodb-operator/pkg/apis/psmdb/v1":                                 "psmdb.percona.com/v1",
		"github.com/percona/percona-server-mysql-operator/api/v1":                                              "ps.percona.com/v1",
		"github.com/cert-manager/cert-manager/pkg/apis/certmanager/v1":                                         "cert-manager.io/v1",
		"github.com/cloudnative-pg/cloudnative-pg/api/v1":                                                      "postgresql.cnpg.io/v1",
	} {
		if got := opdAPIVersionOf(imp); got != want {
			t.Errorf("%s: %s", imp, got)
		}
	}
	for in, want := range map[string]string{
		"map[string]*k8s.io/api/core/v1.Pod": "map[string]*corev1.Pod", "gopkg.in/inf%2ev0.Dec": "inf.Dec",
		"sigs.k8s.io/controller-runtime/pkg/internal/controller.(*Controller[go.shape.struct { a/b.C }]).Start": "controller.(*Controller[…]).Start",
		"github.com/percona/percona-postgresql-operator/v2/pkg/apis/pgv2.percona.com/v2.PerconaPGCluster":       "pgv2.PerconaPGCluster",
		"github.com/robfig/cron/v3.Cron": "cron.Cron", "interface {}": "any",
	} {
		if got := opdShortType(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}

func TestOpdValGoLiteral(t *testing.T) {
	vals := opdLoadVals(t, "built.json")
	pod := opdGoLiteral(vals["pod"])
	for _, w := range []string{"&corev1.Pod{\n\tObjectMeta: metav1.ObjectMeta{", "metav1.Time{Time: time.Date(2026, 12, 23, 4, 49, 52, 0, time.UTC)}", `resource.MustParse("600m")`,
		"intstr.FromInt32(3306)", "ptr.To(int64(600))", "ptr.To(true)", `"-p***"`, "&corev1.PersistentVolumeClaimVolumeSource{"} {
		if !strings.Contains(pod, w) {
			t.Errorf("no %q in\n%s", w, pod)
		}
	}
	for name, want := range map[string]string{
		"wait":    "90 * time.Second",
		"user":    "main.SysUser{\n\tName:  \"monitor\",\n\tPass:  \"***\",\n\tHosts: []string{\"%\"},\n}",
		"eMsg":    `errors.New("outer: inner")`,
		"nilPod":  "nil",
		"text":    `[]byte("wsrep_cluster_size=3")`,
		"added":   `resource.MustParse("1536Mi")`,
		"matrix":  "map[types.NamespacedName]int{\n\ttypes.NamespacedName{\n\t\tNamespace: \"default\",\n\t\tName:      \"cluster1\",\n\t}: 1,\n}",
		"cluster": `"cluster1"`,
	} {
		if got := opdGoLiteral(vals[name]); got != want {
			t.Errorf("%s:\n got %s\nwant %s", name, got, want)
		}
	}
}

func TestOpdValChanged(t *testing.T) {
	read := func(name string, edit func(v *dlvVariable), now time.Time) []opdValue {
		v := opdLoadVals(t, "built.json")[name]
		if edit != nil {
			edit(&v)
		}
		return []opdValue{opdRead(v, opdReadOpts{Depth: 4, Now: now})}
	}
	was, now := read("pod", nil, opdTestNow), read("pod", nil, opdTestNow.Add(time.Hour))
	opdMarkChanged(was, now)
	if now[0].Changed {
		t.Error("only the age moved")
	}
	now = read("pod", func(v *dlvVariable) { opdFieldOf(v, "Status", "Phase").Value = "Pending" }, opdTestNow)
	opdMarkChanged(was, now)
	if !now[0].Changed || now[0].Was != "Pod cluster1-pxc-2 · Running" {
		t.Errorf("%v %q", now[0].Changed, now[0].Was)
	}
	if k := opdKidNamed(t, now[0], "Status", "Phase"); !k.Changed || k.Was != `"Running"` {
		t.Errorf("%+v", k)
	}
	if opdKidNamed(t, now[0], "Spec").Changed {
		t.Error("the spec did not change")
	}
	// A hidden value that changed says so, not what it was.
	was, now = read("creds", nil, opdTestNow), read("creds", func(v *dlvVariable) { opdFieldOf(v, "Password").Value = "example-5secreT" }, opdTestNow)
	opdMarkChanged(was, now)
	if k := opdKidNamed(t, now[0], "Password"); !k.Changed || k.Was != "" || k.Text != k8sMasked {
		t.Errorf("%+v", k)
	}
	was, now = read("mu", nil, opdTestNow), read("mu", func(v *dlvVariable) { opdFieldOf(v, "mu", "state").Value = "0" }, opdTestNow)
	opdMarkChanged(was, now)
	if now[0].Changed {
		t.Error("a lock is noise")
	}
	fresh := []opdValue{{Name: "a", Text: "1"}}
	opdMarkChanged(nil, fresh)
	if fresh[0].Changed {
		t.Error("nothing to compare with")
	}
	opdMarkChanged([]opdValue{{Name: "b"}}, fresh)
	if !fresh[0].Changed {
		t.Error("a new variable")
	}
}

func TestOpdValDiffText(t *testing.T) {
	a := "a\nb\nc\nd\ne\nf\ng\nh\ni\nj\nk\nl\nm\nn\n"
	b := strings.Replace(strings.Replace(a, "b\n", "B\n", 1), "l\n", "", 1)
	var got []string
	for _, l := range opdDiffText(a, b) {
		got = append(got, l.Op+l.Text)
	}
	if s := strings.Join(got, "|"); s != " a|-b|+B| c| d| e|@3 lines the same| i| j| k|-l| m| n" {
		t.Error(s)
	}
	if opdDiffText(a, a) != nil {
		t.Error("the same")
	}
}

func TestOpdValSearch(t *testing.T) {
	vals := opdLoadVals(t, "built.json")
	list := opdReadAll([]dlvVariable{vals["pod"], vals["user"], vals["secret"], vals["copied"]}, opdReadOpts{Depth: 9})
	paths := func(q string) string {
		var out []string
		for _, f := range opdValueSearch(list, q) {
			out = append(out, f.Path)
		}
		return strings.Join(out, " ")
	}
	if got := paths("10.42.2.17"); got != "pod.Status.PodIP" {
		t.Error(got)
	}
	if got := paths("containerport"); got != "pod.Spec.Containers[0].Ports[0].ContainerPort" {
		t.Error(got)
	}
	if got := paths("example-"); got != "" {
		t.Error("found in what is hidden:", got)
	}
	if got := paths("***"); got != "" {
		t.Error(got)
	}
	if got := paths("pass"); got != "pod.Spec.Containers[0].Env[0].Name pod.Spec.Containers[0].Env[2].Name user.Pass" {
		t.Error(got)
	}
	if got := paths("root"); !strings.Contains(got, `secret.Data["root"]`) {
		t.Error(got)
	}
}

func TestOpdValCluster(t *testing.T) {
	vals := opdLoadVals(t, "built.json")
	mem := opdDocReveal(vals["pod"], nil)
	live := func(edit func(m map[string]any)) map[string]any {
		b, _ := json.Marshal(mem)
		var m map[string]any
		json.Unmarshal(b, &m)
		m["metadata"].(map[string]any)["managedFields"] = []any{map[string]any{"manager": "kubelet", "time": "2026-12-23T04:53:48Z"}}
		if edit != nil {
			edit(m)
		}
		return m
	}
	text := func(d []opdDiffLine) string {
		var out []string
		for _, l := range d {
			if l.Op == "-" || l.Op == "+" {
				out = append(out, l.Op+strings.TrimSpace(l.Text))
			}
		}
		return strings.Join(out, "|")
	}
	d, says := opdClusterDiff(mem, live(nil), opdTestNow)
	if d != nil || says != "The operator's copy is the object as it is in the cluster." {
		t.Error(text(d), says)
	}
	d, says = opdClusterDiff(mem, live(func(m map[string]any) {
		m["metadata"].(map[string]any)["resourceVersion"] = "41300"
		m["status"].(map[string]any)["containerStatuses"].([]any)[0].(map[string]any)["ready"] = false
	}), opdTestNow)
	if text(d) != "-ready: true|+ready: false" ||
		says != "The operator's copy is older: the cluster's was last changed 4s ago by the kubelet. It differs in status.containerStatuses[pxc].ready (true here, false there)." {
		t.Error(text(d), says)
	}
	_, says = opdClusterDiff(mem, live(func(m map[string]any) { m["metadata"].(map[string]any)["resourceVersion"] = "41300" }), opdTestNow)
	if !strings.HasSuffix(says, "by the kubelet, in nothing but its version.") {
		t.Error(says)
	}
	if _, says = opdClusterDiff(mem, nil, opdTestNow); !strings.HasPrefix(says, "The object is gone") {
		t.Error(says)
	}
	_, says = opdClusterDiff(mem, live(func(m map[string]any) { m["spec"].(map[string]any)["nodeName"] = "node-2" }), opdTestNow)
	if !strings.Contains(says, "changed its copy since: spec.nodeName") {
		t.Error(says)
	}
	// A Secret: that a value differs is said, the values are not.
	sec := opdDocReveal(vals["secret"], nil)
	d, _ = opdClusterDiff(sec, map[string]any{"apiVersion": "v1", "kind": "Secret", "metadata": map[string]any{"name": "internal-cluster1", "namespace": "default", "resourceVersion": "9"},
		"data": map[string]any{"root": opdBase64Of("example-0other1") + "=", "monitor": "bW9uaXRvcg=="}}, opdTestNow)
	if text(d) != "-root: '***'|+root: '*** (another value)'" {
		t.Error(text(d))
	}
	// What was not loaded is not a difference.
	cut := opdDocReveal(opdLoadVals(t, "pxc-cr-d2.json")["cr"], nil)
	b, _ := json.Marshal(opdDocReveal(opdLoadVals(t, "pxc-cr.json")["cr"], nil))
	var whole map[string]any
	json.Unmarshal(b, &whole)
	d, says = opdClusterDiff(cut, whole, opdTestNow)
	if len(d) > 0 || !strings.Contains(says, "Parts that were not loaded are not compared.") {
		t.Error(text(d), says)
	}
}
