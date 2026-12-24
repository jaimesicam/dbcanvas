package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// opsFakeEngine is a Docker host with one container: the collector's. What is not faked here panics.
type opsFakeEngine struct {
	Engine
	mu      sync.Mutex
	archive []byte // what the collector writes; nil: nothing
	help    string // what it says to --version and --help
	says    string // its output
	code    int
	spec    ContainerSpec
	ran     []string
	stdin   []byte
	execs   []string // every command, as Docker's events would show them
	removed int
	hold    chan struct{} // the collector ends when it is closed
}

func (f *opsFakeEngine) ImageExists(context.Context, string) (bool, error) { return true, nil }
func (f *opsFakeEngine) ContainerCreate(_ context.Context, s ContainerSpec) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.spec = s
	return "cid", nil
}
func (f *opsFakeEngine) ContainerStart(context.Context, string) error { return nil }
func (f *opsFakeEngine) ContainerRemove(context.Context, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed++
}
func (f *opsFakeEngine) ContainerIP(context.Context, string, string) (string, error) {
	return "172.30.0.9", nil
}
func (f *opsFakeEngine) ExecInput(_ context.Context, _, _ string, cmd, _ []string, in []byte) (ExecResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.execs = append(f.execs, strings.Join(cmd, " "))
	f.stdin = bytes.Clone(in)
	return ExecResult{}, nil
}
func (f *opsFakeEngine) Exec(ctx context.Context, _ string, cmd, _ []string) (ExecResult, error) {
	line := strings.Join(cmd, " ")
	f.mu.Lock()
	f.execs = append(f.execs, line)
	f.mu.Unlock()
	switch {
	case strings.Contains(line, "--help"):
		return ExecResult{Stdout: f.help}, nil
	case strings.Contains(line, "wc -c"):
		return ExecResult{Stdout: "2048\n"}, nil
	case strings.Contains(line, "collector.out"):
		f.mu.Lock()
		f.ran = cmd[4:]
		f.mu.Unlock()
		if f.hold != nil {
			select {
			case <-f.hold:
			case <-ctx.Done():
				return ExecResult{}, ctx.Err()
			}
		}
		if f.archive == nil {
			return ExecResult{Stdout: f.says, Code: 97}, nil
		}
		return ExecResult{Stdout: f.says, Code: f.code}, nil
	case strings.Contains(line, "test -f"), strings.HasPrefix(line, "kubectl"), strings.Contains(line, "getent hosts"):
		return ExecResult{}, nil
	}
	return ExecResult{}, fmt.Errorf("the fake does not know %s", line)
}
func (f *opsFakeEngine) GetArchiveStream(_ context.Context, _, path string) (io.ReadCloser, error) {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	tw.WriteHeader(&tar.Header{Name: filepath.Base(path), Mode: 0o644, Size: int64(len(f.archive))})
	tw.Write(f.archive)
	tw.Close()
	return io.NopCloser(&b), nil
}

const (
	opsHelp37 = "pt-k8s-debug-collector\nVersion 3.7.2\nBuild: v3.7.2 using go1.27\nUsage: pt-k8s-debug-collector [flags]\n --resource=\"auto\"\n --skip-pod-summary  Skip pod summary collection\n --[no-]version-check\n"
	opsHelp36 = "pt-k8s-debug-collector\nVersion 3.6.0\nBuild:  using \nUsage of pt-k8s-debug-collector:\n  -namespace string\n  -resource string\n"
	opsSecret = "sekret-token-0123456789"
)

func opsArchiveOf(t testing.TB, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	tw := tar.NewWriter(zw)
	names := []string{}
	for n := range files {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		if err := tw.WriteHeader(&tar.Header{Name: "cluster-dump/" + n, Mode: 0o644, Size: int64(len(files[n]))}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(files[n]))
	}
	tw.Close()
	zw.Close()
	return b.Bytes()
}

func opsNumbered(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	return b.String()
}

// opsNewLayout is a small archive as percona-toolkit 3.7 writes them.
func opsNewLayout(t testing.TB) []byte {
	pod := func(ns, name string) string {
		return "apiVersion: v1\nitems:\n- apiVersion: v1\n  kind: Pod\n  metadata:\n    name: " + name + "\n    namespace: " + ns + "\nkind: PodList\n"
	}
	return opsArchiveOf(t, map[string]string{
		"errors.txt":                                 "time=2026-12-23T14:39:30Z level=error msg=could not use " + opsSecret + "\n",
		"cluster-scope/nodes.yaml":                   "apiVersion: v1\nitems:\n- apiVersion: v1\n  kind: Node\n  metadata:\n    name: n1\nkind: NodeList\n",
		"db/pods.yaml":                               pod("db", "c1-pxc-0"),
		"db/perconaxtradbclusters.yaml":              "apiVersion: pxc.percona.com/v1\nitems:\n- apiVersion: pxc.percona.com/v1\n  kind: PerconaXtraDBCluster\n  metadata:\n    name: c1\n    namespace: db\nkind: PerconaXtraDBClusterList\n",
		"db/c1-pxc-0/pxc.log":                        opsNumbered(500),
		"db/c1-pxc-0/summary.txt":                    "# Percona Toolkit MySQL Summary Report\n",
		"db/c1-pxc-0/var/lib/mysql/mysqld-error.log": opsNumbered(500),
		"db/c1-ssl":                                  "Certificate:\n",
		"web/pods.yaml":                              pod("web", "shop-0"),
		"web/shop-0/app.log":                         opsNumbered(3),
	})
}

func opsReadBack(t testing.TB, file string) opFiles {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	f, err := readOpArchive(b)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func opsKubeconfigOf(server, user string) string {
	return `apiVersion: v1
kind: Config
current-context: prod
contexts: [{name: prod, context: {cluster: c, user: u}}, {name: other, context: {cluster: c, user: o}}]
clusters: [{name: c, cluster: {server: "` + server + `", certificate-authority-data: ` + base64.StdEncoding.EncodeToString([]byte("x")) + `}}]
users: [{name: u, user: {` + user + `}}, {name: o, user: {token: another-secret-token}}]
`
}

func opsCaptureApp(t *testing.T) *App {
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "dbcanvas.db"))
	opsCollectorSeen.Store(nil)
	return newTestApp(t)
}

func opsGiven(t *testing.T, f *k8sFakeAPI) *opsCaptureTarget {
	t.Helper()
	conf := strings.ReplaceAll(string(f.Kubeconfig()), "fake-token", opsSecret)
	tg, err := opsGivenTarget("kubeconfig:1", "Production", []byte(conf), "")
	if err != nil {
		t.Fatal(err)
	}
	return tg
}

// ---------------------------------------------------------------- the command

func TestOpsCaptureCommand(t *testing.T) {
	v37, v36 := opsReadCollector(opsHelp37), opsReadCollector(opsHelp36)
	if v37 != (opsCollector{Version: "3.7.2", Modern: true, Skip: true, Check: true}) || v36 != (opsCollector{Version: "3.6.0"}) {
		t.Fatalf("%+v %+v", v37, v36)
	}
	one, two := opsCaptureOptions{Namespaces: []string{"db"}, NoSummaries: true}, opsCaptureOptions{Namespaces: []string{"db", "op"}, LogLines: 100}
	for _, c := range []struct {
		v    opsCollector
		o    opsCaptureOptions
		op   string
		want string
		not  int // how many things are done afterwards
	}{
		{v37, opsCaptureOptions{}, "pxc", "--resource pxc --no-version-check", 0},
		{v36, opsCaptureOptions{}, "pg", "--resource pgv2", 0},
		{v37, opsCaptureOptions{}, "pgo", "--resource auto --no-version-check", 0},
		{v36, opsCaptureOptions{}, "pgo", "--resource none", 0},
		{v36, opsCaptureOptions{}, "", "--resource auto", 0},
		{v37, one, "pxc", "--resource pxc --namespace db --skip-pod-summary --no-version-check", 2},
		{v36, one, "pxc", "--resource pxc --namespace db", 2},
		{v37, two, "pxc", "--resource pxc --no-version-check", 3},
		{v37, opsCaptureOptions{Resource: "none"}, "pxc", "--resource none --no-version-check", 0},
	} {
		if got, want := opsCollectLine(c.v, c.o, c.op), "pt-k8s-debug-collector --kubeconfig kubeconfig.yaml "+c.want; got != want {
			t.Errorf("%s %+v:\n got %s\nwant %s", c.v.Version, c.o, got, want)
		}
		if got := opsAfterwards(c.v, c.o); len(got) != c.not {
			t.Errorf("%s %+v: afterwards %q", c.v.Version, c.o, got)
		}
	}
}

func TestOpsCaptureOptions(t *testing.T) {
	o, err := opsCheckOptions(opsCaptureOptions{Namespaces: []string{" web", "db", "", "db"}})
	if err != nil || !slices.Equal(o.Namespaces, []string{"db", "web"}) {
		t.Fatalf("%+v %v", o, err)
	}
	for _, bad := range []opsCaptureOptions{{Namespaces: []string{"--all"}}, {Namespaces: []string{"a;rm -rf /"}}, {Namespaces: []string{"a.b"}},
		{Resource: "pxc/cluster1"}, {LogLines: -1}, {LogLines: opsLogLinesMax + 1}} {
		if _, err := opsCheckOptions(bad); err == nil {
			t.Errorf("%+v was taken", bad)
		}
	}
}

// ---------------------------------------------------------------- the archive

func opsTrim(t *testing.T, data []byte, o opsCaptureOptions, v opsCollector) (opFiles, *opsCaptureInfo, opsTrimmed) {
	t.Helper()
	info := &opsCaptureInfo{Format: opsExtraFormat, Options: o, Cut: []string{}, Warnings: []string{}}
	var b bytes.Buffer
	got, err := opsTrimArchive(&b, bytes.NewReader(data), info, v, map[string][]byte{}, func(s string) string { return strings.ReplaceAll(s, opsSecret, "***") })
	if err != nil {
		t.Fatal(err)
	}
	f, err := readOpArchive(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return f, info, got
}

// Without options every file of a real archive comes through as it was, in both layouts.
func TestOpsCaptureTrimKeepsAll(t *testing.T) {
	for file, op := range map[string]string{"cluster-dump-pxc.tar.gz": "pxc", "cluster-dump-psmdb.tar.gz": "psmdb", "cluster-dump-pg.tar.gz": "pg"} {
		data, err := os.ReadFile("testdata/" + file)
		if err != nil {
			t.Fatal(err)
		}
		was, _ := readOpArchive(data)
		f, info, got := opsTrim(t, data, opsCaptureOptions{}, opsCollector36)
		if len(f) != len(was)+1 || got.operator != op || info.Operator != op || len(info.Cut)+len(info.Warnings) != 0 {
			t.Errorf("%s: %d files of %d, %+v, %+v", file, len(f), len(was), got, info)
		}
		for n, b := range was {
			if n != "errors.txt" && !bytes.Equal(b, f[n]) {
				t.Errorf("%s: %s is not what it was", file, n)
			}
		}
		if _, err := opsOpen("dump:1", f, ""); err != nil {
			t.Errorf("%s cannot be opened: %v", file, err)
		}
	}
}

// The captures DBCanvas took of its own clusters, when they are on this machine.
func TestOpsCaptureTrimLab(t *testing.T) {
	files, _ := filepath.Glob(opsLabPath("*.tar.gz"))
	for _, p := range files {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		was, _ := readOpArchive(data)
		t0 := time.Now()
		f, info, got := opsTrim(t, data, opsCaptureOptions{Namespaces: []string{"default"}, LogLines: 100, NoSummaries: true}, opsCollector37)
		want := strings.TrimPrefix(strings.SplitN(filepath.Base(p), "-", 2)[0], "os")
		switch want = strings.TrimPrefix(want, "mk"); want {
		case "mongo":
			want = "psmdb"
		case "shard": // a sharded MongoDB
			want = "psmdb"
		case "psa": // replication with Orchestrator
			want = "ps"
		case "ev", "ka": // OpenEverest and kubeadm: the databases are in a namespace of their own
			continue
		}
		if got.operator != want || len(info.Warnings) != 0 || f["cluster-scope/nodes.yaml"] == nil || f["default/pods.yaml"] == nil {
			t.Errorf("%s: %+v %q", p, got, info.Warnings)
		}
		n := 0
		for name, b := range f {
			parts := strings.Split(name, "/")
			if parts[0] == "kube-system" || parts[len(parts)-1] == "summary.txt" {
				t.Errorf("%s: %s is still there", p, name)
			}
			if opsIsLogOfContainer(parts) {
				if n++; bytes.Count(b, []byte("\n")) > 100 || !bytes.HasSuffix(was[name], b) {
					t.Errorf("%s: %s is not the end of its log", p, name)
				}
			}
		}
		t.Logf("%s: %d of %d files, %d logs, %s, %q", filepath.Base(p), len(f), len(was), n, time.Since(t0), info.Cut)
	}
}

func TestOpsCaptureTrimCuts(t *testing.T) {
	data := opsNewLayout(t)
	f, info, got := opsTrim(t, data, opsCaptureOptions{Namespaces: []string{"db", "gone"}, NoSummaries: true, LogLines: 10}, opsCollector36)
	for _, gone := range []string{"web/pods.yaml", "web/shop-0/app.log", "db/c1-pxc-0/summary.txt"} {
		if f[gone] != nil {
			t.Errorf("%s is still there", gone)
		}
	}
	if s := string(f["db/c1-pxc-0/pxc.log"]); s != strings.Join(strings.SplitAfter(opsNumbered(500), "\n")[490:], "") {
		t.Errorf("the log: %q", s)
	}
	if string(f["db/c1-pxc-0/var/lib/mysql/mysqld-error.log"]) != opsNumbered(500) || f["db/c1-ssl"] == nil || f["cluster-scope/nodes.yaml"] == nil {
		t.Error("something was cut that should not be")
	}
	if strings.Contains(string(f["errors.txt"]), opsSecret) || got.objects != 3 || got.operator != "pxc" {
		t.Errorf("%s %+v", f["errors.txt"], got)
	}
	if len(info.Cut) != 3 || len(info.Warnings) != 1 || !strings.Contains(info.Warnings[0], "gone") {
		t.Errorf("cut %q, warnings %q", info.Cut, info.Warnings)
	}
	x := opsExtraOf(f)
	if x == nil || x.Info.Options.LogLines != 10 || !slices.Equal(x.Info.Cut, info.Cut) || x.Info.Operator != "pxc" {
		t.Fatalf("capture.json: %+v", x)
	}
	// An archive that ends in the middle keeps what came before.
	var b bytes.Buffer
	raw := opsGunzip(t, data)
	zw := gzip.NewWriter(&b)
	zw.Write(raw[:len(raw)/2])
	zw.Close()
	for _, o := range []opsCaptureOptions{{}, {LogLines: 10}} {
		if f, info, _ = opsTrim(t, b.Bytes(), o, opsCollector37); f["cluster-scope/nodes.yaml"] == nil || f[opsExtraDir+"capture.json"] == nil || len(info.Warnings) != 1 {
			t.Errorf("half an archive: %d files, %q", len(f), info.Warnings)
		}
	}
}

func opsGunzip(t *testing.T, b []byte) []byte {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestOpsCaptureTail(t *testing.T) {
	for _, c := range []struct {
		in         string
		lines, max int
		want       string
		cut        bool
	}{
		{"", 3, 100, "", false}, {"a\nb", 3, 100, "a\nb", false}, {"a\nb\nc\n", 2, 100, "b\nc\n", true}, {"a\nb\nc", 2, 100, "b\nc", true},
		{"aaaa\nbbbb\ncccc\n", 3, 11, "bbbb\ncccc\n", true}, {strings.Repeat("x", 40) + "\nend\n", 5, 20, "end\n", false},
	} {
		got, cut, err := opsTail(bufio.NewReaderSize(strings.NewReader(c.in), 16), c.lines, c.max)
		if err != nil || (string(got) != c.want && c.max != 20) || (cut != c.cut && c.max != 20) || !strings.HasSuffix(string(got), c.want) {
			t.Errorf("%q: %q %v %v", c.in, got, cut, err)
		}
	}
	got, cut, _ := opsTail(bufio.NewReader(strings.NewReader(opsNumbered(20000))), 5000, 1<<30)
	if !cut || !strings.HasPrefix(string(got), "line 15001\n") || strings.Count(string(got), "\n") != 5000 {
		t.Errorf("%.40q %v", got, cut)
	}
}

// ---------------------------------------------------------------- a kubeconfig that is given

func TestOpsCaptureRefusesKubeconfigs(t *testing.T) {
	at := "https://10.0.0.1:6443"
	for name, c := range map[string][2]string{
		"a program":  {opsKubeconfigOf(at, `exec: {command: aws, args: [`+opsSecret+`]}`), "running a program"},
		"a provider": {opsKubeconfigOf(at, `auth-provider: {name: gcp}`), "running a program"},
		"token file": {opsKubeconfigOf(at, `tokenFile: /etc/passwd`), "token file"},
		"key file":   {opsKubeconfigOf(at, `token: `+opsSecret+`, client-key: /root/key`), "certificate files"},
		"password":   {opsKubeconfigOf(at, `username: admin, password: `+opsSecret), "user name and a password"},
		"nothing":    {opsKubeconfigOf(at, ``), "no token and no client certificate"},
		"in the URL": {opsKubeconfigOf("https://admin:"+opsSecret+"@10.0.0.1:6443", `token: abc`), "server address"},
		"http":       {opsKubeconfigOf("http://10.0.0.1:8080", `token: abc`), "http"},
		"no YAML":    {"\t" + opsSecret + ": [", "not a kubeconfig"},
	} {
		_, err := opsGivenTarget("kubeconfig:1", "", []byte(strings.ReplaceAll(c[0], base64.StdEncoding.EncodeToString([]byte("x")), `""`)), "")
		if err == nil || !strings.Contains(err.Error(), c[1]) {
			t.Errorf("%s: %v", name, err)
		} else if strings.Contains(err.Error(), opsSecret) {
			t.Errorf("%s: the error holds the secret: %v", name, err)
		}
	}
}

func TestOpsCaptureLoopback(t *testing.T) {
	conf := strings.ReplaceAll(opsKubeconfigOf("https://127.0.0.1:44321", "token: "+opsSecret), base64.StdEncoding.EncodeToString([]byte("x")), `""`)
	read := func() (*opsCaptureTarget, k8sKubeconfigDoc) {
		tg, err := opsGivenTarget("kubeconfig:1", "", []byte(conf), "")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := tg.conf(t.Context())
		doc, err := k8sReadKubeconfig(b)
		if err != nil {
			t.Fatal(err)
		}
		return tg, doc
	}
	t.Setenv("DBCANVAS_NODE_DIAL", "direct")
	if tg, doc := read(); tg.network != "host" || doc.Clusters[0].Cluster.Server != "https://127.0.0.1:44321" || tg.Label != "prod" {
		t.Errorf("%+v %+v", tg, doc.Clusters)
	}
	t.Setenv("DBCANVAS_NODE_DIAL", "tunnel")
	tg, doc := read()
	if cl := doc.Clusters[0].Cluster; tg.network != "" || len(tg.hosts) != 1 || cl.Server != "https://host.docker.internal:44321" || cl.TLSServerName != "127.0.0.1" {
		t.Errorf("%+v %+v", tg, cl)
	}
	was := conf
	conf = strings.ReplaceAll(conf, "127.0.0.1", "0.0.0.0") // as k3d writes it
	if tg, doc := read(); len(tg.hosts) != 1 || doc.Clusters[0].Cluster.Server != "https://host.docker.internal:44321" || doc.Clusters[0].Cluster.TLSServerName != "0.0.0.0" {
		t.Errorf("%+v %+v", tg, doc.Clusters)
	}
	conf = was
	// Only the context that is used goes along.
	if b, _ := tg.conf(t.Context()); strings.Contains(string(b), "another-secret-token") || !strings.Contains(string(b), opsSecret) {
		t.Error("the kubeconfig in the container is not cut down to its context")
	}
}

func TestOpsCaptureByKubeconfig(t *testing.T) {
	app, f := opsCaptureApp(t), newK8sFakeAPI(t)
	eng := &opsFakeEngine{archive: opsNewLayout(t), help: opsHelp37, says: "warning about " + opsSecret, code: 1}
	d, err := app.opsCaptureNow(withEngine(t.Context(), eng), opsGiven(t, f), opsCaptureOptions{Namespaces: []string{"db"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := "pt-k8s-debug-collector --kubeconfig /dev/shm/kubeconfig.yaml --resource auto --namespace db --no-version-check"; strings.Join(eng.ran, " ") != want {
		t.Errorf("ran %q", eng.ran)
	}
	if !strings.Contains(string(eng.stdin), opsSecret) || eng.removed != 1 || eng.spec.Network == networkName(0) || !eng.spec.NoRestart {
		t.Errorf("stdin %q, removed %d, %+v", eng.stdin, eng.removed, eng.spec)
	}
	if d.Operator != "pxc" || d.Cluster != "Production" || d.StackID != 0 || d.FrameID != "" || d.SizeBytes == 0 {
		t.Errorf("%+v", d)
	}
	st := app.opsJob(opsJobKey("kubeconfig:1"))
	if st.Status != captureDone || st.Dump != d.ID || len(st.Warnings) != 2 || st.Finished == "" {
		t.Errorf("%+v", st)
	}
	files := opsReadBack(t, d.Path)
	x := opsExtraOf(files)
	if x == nil || x.Info.Collector != "3.7.2" || len(x.Info.Steps) != 0 || !strings.HasSuffix(x.Info.Command, "--kubeconfig kubeconfig.yaml --resource auto --namespace db --no-version-check") {
		t.Errorf("%+v", x)
	}
	// The secret is nowhere: not in a command, a state, the archive, the database, nor in a file left behind.
	places := map[string]string{"commands": strings.Join(eng.execs, "\n"), "spec": fmt.Sprintf("%+v", eng.spec), "state": string(mustJSON(st))}
	for n, b := range files {
		places[n] = string(b)
	}
	filepath.WalkDir(filepath.Dir(os.Getenv("DB_PATH")), func(p string, e os.DirEntry, _ error) error {
		if e != nil && !e.IsDir() {
			b, _ := os.ReadFile(p)
			places[p] = string(b)
			if strings.HasSuffix(p, ".tmp") {
				t.Errorf("%s is left behind", p)
			}
		}
		return nil
	})
	for n, s := range places {
		if strings.Contains(s, opsSecret) || strings.Contains(s, base64.StdEncoding.EncodeToString([]byte(opsSecret))) {
			t.Errorf("the token is in %s", n)
		}
	}
	if seen := opsCollectorSeen.Load(); seen == nil || seen.Version != "3.7.2" {
		t.Errorf("the collector was not remembered: %+v", seen)
	}
}

func TestOpsCaptureFailures(t *testing.T) {
	app, f := opsCaptureApp(t), newK8sFakeAPI(t)
	for _, c := range []struct {
		eng  *opsFakeEngine
		want string
	}{
		{&opsFakeEngine{help: opsHelp37, says: "cannot reach it with " + opsSecret}, "wrote no archive"},
		{&opsFakeEngine{help: opsHelp37, archive: opsArchiveOf(t, map[string]string{"errors.txt": "time=1 level=error msg=Unauthorized\n"})}, "Unauthorized"},
		{&opsFakeEngine{help: opsHelp37, archive: []byte("no gzip")}, "read the collector's archive"},
	} {
		_, err := app.opsCaptureNow(withEngine(t.Context(), c.eng), opsGiven(t, f), opsCaptureOptions{})
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), opsSecret) {
			t.Errorf("want %q: %v", c.want, err)
		}
		if st := app.opsJob(opsJobKey("kubeconfig:1")); st.Status != captureError || !strings.Contains(st.Message, c.want) || c.eng.removed != 1 {
			t.Errorf("%+v, removed %d", st, c.eng.removed)
		}
	}
	if l, _ := filepath.Glob(filepath.Join(k8sDumpDir(), "*")); len(l) != 0 {
		t.Errorf("left behind: %q", l)
	}
	if l, _ := filepath.Glob(filepath.Join(k8sDumpDir(), ".*.tmp")); len(l) != 0 {
		t.Errorf("left behind: %q", l)
	}
}

func TestOpsCaptureOneAtATime(t *testing.T) {
	app, f := opsCaptureApp(t), newK8sFakeAPI(t)
	was := opsWatchEvery
	opsWatchEvery = 5 * time.Millisecond
	defer func() { opsWatchEvery = was }()
	eng := &opsFakeEngine{archive: opsNewLayout(t), help: opsHelp37, hold: make(chan struct{})}
	ctx := withEngine(t.Context(), eng)
	if !app.opsStartCapture(ctx, opsGiven(t, f), opsCaptureOptions{}) {
		t.Fatal("it did not start")
	}
	if app.opsStartCapture(ctx, opsGiven(t, f), opsCaptureOptions{}) {
		t.Error("a second one started")
	}
	if _, err := app.opsCaptureNow(ctx, opsGiven(t, f), opsCaptureOptions{}); !errors.Is(err, errOpsCapturing) {
		t.Errorf("%v", err)
	}
	key := opsJobKey("kubeconfig:1")
	opsWait(t, "progress", func() bool { return strings.Contains(app.opsJob(key).Message, "written") })
	close(eng.hold)
	opsWait(t, "the end", func() bool { return app.opsJob(key).Status == captureDone })
	// The bell's entry opens the capture.
	var job string
	opsWait(t, "the notification", func() bool {
		return app.store.db.QueryRow(`SELECT job_id FROM notifications WHERE type='capture.done'`).Scan(&job) == nil
	})
	if want := fmt.Sprintf("dump:%d", app.opsJob(key).Dump); job != want {
		t.Errorf("the notification leads to %q, want %q", job, want)
	}
	app.opsForgetJobs(time.Now())
	if app.opsJob(key).Status != captureDone {
		t.Error("a job that just ended was forgotten")
	}
	app.opsForgetJobs(time.Now().Add(2 * time.Hour))
	if app.opsJob(key).Status != captureIdle {
		t.Error("an old job is kept")
	}
	opsWait(t, "the bell", func() bool { return eng.removed == 1 })
}

func opsWait(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 500; i++ {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("waited for %s", what)
}

// ---------------------------------------------------------------- the clusters of a stack

func TestOpsCaptureKubeadmTarget(t *testing.T) {
	app := opsCaptureApp(t)
	tg := app.opsLiveTarget(Stack{ID: 7, Name: "lab"}, designFrame{ID: "f2", Type: "kubeadm", Label: "kube"}, Deployment{ContainerID: "cp"})
	eng := &opsKubeadmEngine{conf: strings.ReplaceAll(opsKubeconfigOf("https://kube-1.example.net:6443", "token: "+opsSecret), base64.StdEncoding.EncodeToString([]byte("x")), `""`)}
	ctx := withEngine(t.Context(), eng)
	b, err := tg.conf(ctx)
	if err != nil {
		t.Fatal(err)
	}
	doc, _ := k8sReadKubeconfig(b)
	if cl := doc.Clusters[0].Cluster; cl.Server != "https://172.30.0.9:6443" || cl.TLSServerName != "kubernetes" || tg.network != networkName(7) || tg.Kind != "kubeadm" || !tg.ours {
		t.Errorf("%+v %+v", cl, tg)
	}
	if tg.key != k8sCollectKey(7, "f2") || opsJobKey(tg.ID) != tg.key {
		t.Errorf("%s %s", tg.key, opsJobKey(tg.ID))
	}
	eng.not = true
	if _, err := tg.conf(ctx); err == nil || !strings.Contains(err.Error(), "kubeadm init") {
		t.Errorf("%v", err)
	}
}

type opsKubeadmEngine struct {
	opsFakeEngine
	conf string
	not  bool
}

func (f *opsKubeadmEngine) Exec(_ context.Context, _ string, cmd, _ []string) (ExecResult, error) {
	if cmd[0] == "kubectl" {
		return ExecResult{Stdout: f.conf}, nil
	}
	if f.not {
		return ExecResult{Code: 1}, nil
	}
	return ExecResult{}, nil
}

// opsLogAPI answers the logs k8sFakeAPI does not serve, in front of it.
type opsLogAPI struct {
	next http.RoundTripper
	asks []string
	mu   sync.Mutex
}

func (l *opsLogAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	if !strings.HasSuffix(r.URL.Path, "/log") {
		return l.next.RoundTrip(r)
	}
	l.mu.Lock()
	l.asks = append(l.asks, r.URL.String())
	l.mu.Unlock()
	rec := httptest.NewRecorder()
	switch {
	case r.URL.Query().Get("previous") != "true":
		rec.WriteHeader(500)
	case strings.Contains(r.URL.Path, "/c1-pxc-0/"):
		rec.WriteString(opsNumbered(5200) + "password=" + opsSecret + "\nkilled\n")
	default:
		rec.WriteHeader(400)
		rec.WriteString(`{"message":"previous terminated container \"app\" in pod \"shop-0\" not found"}`)
	}
	return rec.Result(), nil
}

func opsExtraFake(t *testing.T) (*k8sFakeAPI, *opsLogAPI, func(context.Context) (*k8sAPI, error)) {
	f := newK8sFakeAPI(t)
	f.AddCRD("pxc.percona.com", "v1", "perconaxtradbclusters", "PerconaXtraDBCluster")
	f.Put("Pod", "db", "c1-pxc-0", `{"spec":{"volumes":[{"name":"datadir","persistentVolumeClaim":{"claimName":"datadir-c1-pxc-0"}},{"name":"tmp"}],
		"containers":[{"name":"logs"},{"name":"pxc","volumeMounts":[{"name":"datadir","mountPath":"/var/lib/mysql"},{"name":"tmp","mountPath":"/tmp"}]}]},"status":{"phase":"Running","containerStatuses":[{"name":"pxc","restartCount":14,"lastState":{"terminated":{"reason":"OOMKilled","exitCode":137,"finishedAt":"2026-12-23T14:00:00Z"}}},{"name":"logs","restartCount":0}]}}`)
	f.Put("Pod", "web", "shop-0", `{"status":{"containerStatuses":[{"name":"app","restartCount":1}]}}`)
	f.Put("Service", "db", "c1-pxc", `{"spec":{"clusterIP":"None"},"metadata":{"managedFields":[{"manager":"operator"}]}}`)
	f.Put("EndpointSlice", "db", "c1-pxc-x", `{"endpoints":[{"addresses":["10.42.0.9"]}]}`)
	f.Put("Secret", "db", "c1-secrets", `{"type":"Opaque","data":{"root":"`+base64.StdEncoding.EncodeToString([]byte(opsSecret))+`","xtrabackup":""},"metadata":{"annotations":{"kubectl.kubernetes.io/last-applied-configuration":"`+opsSecret+`"}}}`)
	f.Put("PerconaXtraDBCluster", "db", "c1", `{"metadata":{"generation":3,"managedFields":[
		{"manager":"kubectl-edit","operation":"Update","time":"2026-12-23T13:00:00Z","fieldsV1":{"f:spec":{"f:pxc":{"f:size":{}}}}},
		{"manager":"percona-xtradb-cluster-operator","operation":"Update","subresource":"status","fieldsV1":{"f:status":{"f:state":{}}}}]}}`)
	logs := &opsLogAPI{}
	return f, logs, func(context.Context) (*k8sAPI, error) {
		api, err := newK8sAPI(f.Kubeconfig(), "", "", nil)
		if err == nil {
			logs.next, api.hc = api.hc.Transport, &http.Client{Transport: logs}
		}
		return api, err
	}
}

func TestOpsCaptureExtra(t *testing.T) {
	_, logs, connect := opsExtraFake(t)
	info := &opsCaptureInfo{Format: opsExtraFormat, Options: opsCaptureOptions{Namespaces: []string{}}}
	var asked []string
	var mu sync.Mutex
	kubectl := func(_ context.Context, args ...string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, strings.Join(args, " "))
		return "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sdb 6000000 5820000 180000 97% /var/lib/mysql\n", nil
	}
	files := opsReadExtra(t.Context(), connect, kubectl, info, k8sMaskLog)
	files[opsExtraDir+"capture.json"] = opsExtraJSON(info)
	if len(asked) != 1 || asked[0] != "exec -n db c1-pxc-0 -c pxc --request-timeout=8s -- df -kP /var/lib/mysql" || !strings.Contains(string(files[opsExtraDir+"db/c1-pxc-0/df.txt"]), "97%") {
		t.Errorf("df: %q", asked)
	}
	for n, b := range files {
		if strings.Contains(string(b), opsSecret) || strings.Contains(string(b), base64.StdEncoding.EncodeToString([]byte(opsSecret))) {
			t.Errorf("a secret is in %s", n)
		}
		if strings.HasSuffix(n, ".yaml") {
			t.Errorf("%s would be read as an object", n)
		}
	}
	x := opsExtraOf(files)
	l := x.Log("db", "c1-pxc-0", "pxc")
	if l == nil || l.Restarts != 14 || l.Reason != "OOMKilled" || l.ExitCode != 137 || !l.Cut || l.Lines != opsExtraLogLines || l.File != opsExtraDir+"previous/db/c1-pxc-0/pxc.log" {
		t.Fatalf("%+v", l)
	}
	if s := string(files[l.File]); !strings.HasSuffix(s, "\nkilled\n") || strings.Count(s, "\n") != opsExtraLogLines {
		t.Errorf("the log ends in %q", lastLines(s, 60))
	}
	if l = x.Log("web", "shop-0", "app"); l == nil || l.File != "" || l.Error != "the node does not keep it any more" {
		t.Errorf("%+v", l)
	}
	if len(logs.asks) != 2 {
		t.Errorf("asked for %q", logs.asks)
	}
	if len(x.Services) != 1 || len(x.Slices) != 1 || strings.Contains(string(x.Services[0]), "managedFields") {
		t.Errorf("%s %s", x.Services, x.Slices)
	}
	s := x.Secret("db", "c1-secrets")
	if s == nil || !slices.Equal(s.Keys, []string{"root", "xtrabackup"}) || !slices.Equal(s.Empty, []string{"xtrabackup"}) || s.Type != "Opaque" {
		t.Errorf("%+v", s)
	}
	o := x.Obj("PerconaXtraDBCluster", "db", "c1")
	if o == nil || o.UID == "" || o.Created == "" || o.Generation != 3 || len(o.Managers) != 2 || o.Managers[0].Manager != "kubectl-edit" ||
		!slices.Equal(o.Managers[0].Fields, []string{"spec.pxc.size"}) || len(o.Managers[1].Fields) != 0 {
		t.Errorf("%+v", o)
	}
	if x.Versions.Kubernetes != "v1.31.0" || !x.Read(opsStepServices, "db") || !x.Read(opsStepPrevious, "db") || x.Read("else", "db") || len(info.Warnings) != 0 {
		t.Errorf("%+v, steps %+v, warnings %q", x.Versions, info.Steps, info.Warnings)
	}
}

// What cannot be read is a warning, and the rest is there.
func TestOpsCaptureExtraNeverFails(t *testing.T) {
	f, _, connect := opsExtraFake(t)
	f.set(func() { f.Refuse["services"] = 403; f.Refuse["configmaps"] = 500 })
	info := &opsCaptureInfo{Options: opsCaptureOptions{Namespaces: []string{"web"}, LogLines: 100}}
	files := opsReadExtra(t.Context(), connect, func(context.Context, ...string) (string, error) { return "", errors.New("no such container") }, info, k8sMaskLog)
	files[opsExtraDir+"capture.json"] = opsExtraJSON(info)
	x := opsExtraOf(files)
	if x.Step(opsStepServices).State != "failed" || x.Read(opsStepServices, "web") || x.Step(opsStepObjects).State != "partly" || x.Step(opsStepSecrets).State != "done" || len(info.Warnings) != 2 {
		t.Errorf("%+v %q", info.Steps, info.Warnings)
	}
	if x.Log("db", "c1-pxc-0", "pxc") != nil || len(x.Secrets) != 0 || x.Obj("Pod", "web", "shop-0") == nil || x.Obj("Pod", "db", "c1-pxc-0") != nil || x.Read(opsStepSecrets, "db") {
		t.Error("the namespaces are not kept to")
	}
	info = &opsCaptureInfo{}
	if files := opsReadExtra(t.Context(), func(context.Context) (*k8sAPI, error) { return nil, errors.New("no address") }, nil, info, k8sMaskLog); len(files) != 0 || len(info.Warnings) != 1 {
		t.Errorf("%d files, %q", len(files), info.Warnings)
	}
	if _, _, err := opsGuard(func() (int, string, error) { var p *opsExtraStep; return p.N, "", nil }); err == nil {
		t.Error("a panic came through")
	}
	was := opsExtraTime
	opsExtraTime = time.Nanosecond
	defer func() { opsExtraTime = was }()
	info = &opsCaptureInfo{}
	if opsReadExtra(t.Context(), connect, nil, info, k8sMaskLog); len(info.Warnings) == 0 {
		t.Error("the time ran out and nobody says so")
	}
}

func TestOpsCaptureLive(t *testing.T) {
	app := opsCaptureApp(t)
	_, _, connect := opsExtraFake(t)
	eng := &opsFakeEngine{archive: opsNewLayout(t), help: opsHelp36}
	tg := &opsCaptureTarget{ID: "live:7/f1", Kind: "k3d", Label: "lab · k3d", Cluster: "k3d-s7", Operator: "pxc", StackID: 7, FrameID: "f1", key: k8sCollectKey(7, "f1"),
		network: networkName(7), ours: true, connect: connect, conf: func(context.Context) ([]byte, error) {
			return []byte(opsKubeconfigOf("https://lb:6443", "token: "+opsSecret)), nil
		}}
	d, err := app.opsCaptureNow(withEngine(t.Context(), eng), tg, opsCaptureOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if d.Cluster != "k3d-s7" || d.StackID != 7 || eng.spec.Network != networkName(7) || strings.Join(eng.ran, " ") != "pt-k8s-debug-collector --kubeconfig /dev/shm/kubeconfig.yaml --resource pxc" {
		t.Errorf("%+v %q", d, eng.ran)
	}
	files := opsReadBack(t, d.Path)
	x := opsExtraOf(files)
	if x.Versions.Collector != "3.6.0" || x.Versions.Kubernetes == "" || len(x.Info.Steps) != 5 || files[x.Log("db", "c1-pxc-0", "pxc").File] == nil {
		t.Errorf("%+v %+v", x.Versions, x.Info.Steps)
	}
	// The supplement is nobody's namespace and nobody's object.
	l := k3dReadArchiveLayout(files)
	if slices.Contains(l.Namespaces, "dbcanvas-extra") || slices.ContainsFunc(l.Resources, func(s string) bool { return strings.HasPrefix(s, opsExtraDir) }) {
		t.Errorf("%q %q", l.Namespaces, l.Resources)
	}
	if dumps, _ := app.store.K8sDumps(7, "f1"); len(dumps) != 1 {
		t.Errorf("%d kept", len(dumps))
	}
}

func TestOpsFieldPaths(t *testing.T) {
	raw := `{"f:metadata":{"f:labels":{".":{},"f:app":{}},"f:finalizers":{".":{},"v:\"delete-pxc-pvc\"":{}}},"f:spec":{"f:replicas":{},"f:containers":{"k:{\"name\":\"pxc\"}":{".":{},"f:image":{},"f:ports":{"k:{\"containerPort\":3306,\"protocol\":\"TCP\"}":{"f:name":{}}}}}}}`
	want := []string{"metadata.finalizers[=delete-pxc-pvc]", "metadata.labels.app", "spec.containers[name=pxc].image", "spec.containers[name=pxc].ports[containerPort=3306].name", "spec.replicas"}
	if got := opsFieldPaths(json.RawMessage(raw)); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

// ---------------------------------------------------------------- the endpoints

func TestOpsCaptureEndpoints(t *testing.T) {
	app, f := opsCaptureApp(t), newK8sFakeAPI(t)
	f.AddCRD("", "v1", "namespaces", "Namespace")
	f.Put("Namespace", "", "kube-system", "")
	f.Put("Namespace", "", "db", "")
	u, err := app.store.CreateUser("cap")
	if err != nil {
		t.Fatal(err)
	}
	eng := &opsFakeEngine{archive: opsNewLayout(t), help: opsHelp37}
	ask := func(h http.HandlerFunc, method, url string, body any) (int, map[string]any) {
		r := httptest.NewRequest(method, url, bytes.NewReader(mustJSON(body)))
		r = withPrincipal(r.WithContext(withEngine(r.Context(), eng)), principal{User: u})
		w := httptest.NewRecorder()
		h(w, r)
		var out map[string]any
		json.Unmarshal(w.Body.Bytes(), &out)
		if strings.Contains(w.Body.String(), "fake-token") {
			t.Errorf("%s answers with the token: %s", url, w.Body)
		}
		return w.Code, out
	}
	conf := string(f.Kubeconfig())
	code, out := ask(app.handleOpsCaptureKubeconfig, "POST", "/", map[string]any{"kubeconfig": conf, "try": true})
	if code != 200 || out["version"] != "v1.31.0" || fmt.Sprint(out["namespaces"]) != "[db kube-system]" || out["problem"] != nil {
		t.Errorf("%d %+v", code, out)
	}
	code, out = ask(app.handleOpsCaptureOptions, "GET", "/?src=kubeconfig&ns=db&nosummaries=1&lines=50", nil)
	cmds, _ := out["commands"].([]any)
	if code != 200 || len(cmds) != 2 || !strings.Contains(string(mustJSON(cmds)), "--namespace db --skip-pod-summary") || fmt.Sprint(out["clusters"]) != "[]" {
		t.Errorf("%d %+v", code, out)
	}
	if _, out = ask(app.handleOpsCaptureOptions, "GET", "/?ns=a%3Bb", nil); out["problem"] == nil || len(out["commands"].([]any)) != 0 {
		t.Errorf("%+v", out)
	}
	if code, out = ask(app.handleOpsCaptureStart, "POST", "/", map[string]any{"src": "kubeconfig", "kubeconfig": opsKubeconfigOf("https://10.0.0.1", "exec: {command: aws}")}); code != 400 {
		t.Errorf("%d %+v", code, out)
	}
	if code, out = ask(app.handleOpsCaptureStart, "POST", "/", map[string]any{"src": "live:99/f1"}); code != 400 {
		t.Errorf("%d %+v", code, out)
	}
	code, out = ask(app.handleOpsCaptureStart, "POST", "/", map[string]any{"src": "kubeconfig", "kubeconfig": conf, "name": "Production", "options": map[string]any{"logLines": 5}})
	job, _ := out["job"].(string)
	if code != http.StatusAccepted || !strings.HasPrefix(job, "kubeconfig:") {
		t.Fatalf("%d %+v", code, out)
	}
	opsWait(t, "the capture", func() bool {
		_, out = ask(app.handleOpsCaptureStatus, "GET", "/?job="+job, nil)
		return out["status"] == "done"
	})
	if out["dump"] == nil || len(out["warnings"].([]any)) != 1 {
		t.Errorf("%+v", out)
	}
	// A cluster that is added to Kubernetes States is there with its name, and never with its sign-in.
	id, err := app.store.SaveK8sCluster(k8sCluster{Name: "Edge", Server: "https://" + f.addr, AddedAt: "x", CheckedAt: "x"}, []byte(conf))
	if err != nil {
		t.Fatal(err)
	}
	src := "kc:" + itoa64(id)
	code, out = ask(app.handleOpsCaptureOptions, "GET", "/?src="+src+"&namespaces=1", nil)
	if code != 200 || !strings.Contains(string(mustJSON(out["clusters"])), `"label":"Edge"`) || fmt.Sprint(out["namespaces"]) != "[db kube-system]" {
		t.Errorf("%d %+v", code, out)
	}
	if code, out = ask(app.handleOpsCaptureStart, "POST", "/", map[string]any{"src": src}); code != http.StatusAccepted || out["job"] != src {
		t.Errorf("%d %+v", code, out)
	}
	opsWait(t, "the capture", func() bool { return app.opsJob(opsJobKey(src)).Status == captureDone })
	// A cluster that does not answer is said at once.
	f.Stop()
	if code, out = ask(app.handleOpsCaptureStart, "POST", "/", map[string]any{"src": src}); code != http.StatusBadGateway || !strings.Contains(fmt.Sprint(out["error"]), "nothing listens") {
		t.Errorf("%d %+v", code, out)
	}
}
