package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// ksFakeAPI is an API server: lists from a map, watches that stay open and pass on what is pushed.
type ksFakeAPI struct {
	*httptest.Server
	mu      sync.Mutex
	token   string
	deny    map[string]bool // list path → 403
	lists   map[string][]string
	watch   map[string]chan string
	methods map[string]bool
}

const ksCRDPath = "/apis/apiextensions.k8s.io/v1/customresourcedefinitions"

func ksCRD(plural, group, kind string) string {
	return fmt.Sprintf(`{"metadata":{"name":"%s.%s"},"spec":{"group":%q,"names":{"plural":%q,"kind":%q},"versions":[{"name":"v1alpha1","served":true},{"name":"v1","served":true,"storage":true}]}}`, plural, group, group, plural, kind)
}

func newKsFakeAPI(t *testing.T) *ksFakeAPI {
	f := &ksFakeAPI{token: "s3cret-token", deny: map[string]bool{}, lists: map[string][]string{}, watch: map[string]chan string{}, methods: map[string]bool{}}
	for _, r := range k8sWatched {
		f.lists[r.path()] = []string{}
	}
	f.lists["/api/v1/pods"] = []string{`{"metadata":{"name":"db-0","namespace":"pxc","uid":"p0","resourceVersion":"1"},"status":{"phase":"Running"}}`}
	f.lists["/api/v1/services"] = []string{`{"metadata":{"name":"web","namespace":"pxc","uid":"s0","resourceVersion":"1"},"spec":{"type":"ClusterIP"}}`}
	f.lists[ksCRDPath] = []string{ksCRD("perconaxtradbclusters", "pxc.percona.com", "PerconaXtraDBCluster"), ksCRD("services", "serving.knative.dev", "Service"), ksCRD("bgppeers", "metallb.io", "BGPPeer")}
	f.lists["/apis/pxc.percona.com/v1/perconaxtradbclusters"] = []string{`{"metadata":{"name":"cluster1","namespace":"pxc","uid":"c1","resourceVersion":"1"},"status":{"state":"ready"}}`}
	f.lists["/apis/serving.knative.dev/v1/services"] = []string{`{"metadata":{"name":"hello","namespace":"web","uid":"k1","resourceVersion":"1"},"status":{"url":"http://x"}}`}
	f.lists["/apis/metallb.io/v1/bgppeers"] = []string{}
	f.Server = httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *ksFakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.methods[r.Method] = true
	ok, denied := r.Header.Get("Authorization") == "Bearer "+f.token, f.deny[r.URL.Path]
	list, served := f.lists[r.URL.Path]
	if served && f.watch[r.URL.Path] == nil {
		f.watch[r.URL.Path] = make(chan string, 16)
	}
	ch := f.watch[r.URL.Path]
	f.mu.Unlock()
	say := func(code int, msg string) {
		w.WriteHeader(code)
		fmt.Fprintf(w, `{"kind":"Status","message":%q}`, msg)
	}
	switch {
	case !ok:
		say(401, "Unauthorized")
	case r.URL.Path == "/version":
		fmt.Fprint(w, `{"gitVersion":"v1.33.4"}`)
	case r.URL.Path == "/apis":
		fmt.Fprint(w, `{"groups":[{"name":"apps","preferredVersion":{"version":"v1"}},{"name":"pxc.percona.com","preferredVersion":{"version":"v1"}},{"name":"metallb.io","preferredVersion":{"version":"v1"}}]}`)
	case r.URL.Path == "/apis/pxc.percona.com/v1":
		fmt.Fprint(w, `{"resources":[{"name":"perconaxtradbclusters","kind":"PerconaXtraDBCluster","verbs":["get","list","watch"]},{"name":"perconaxtradbclusters/status","kind":"PerconaXtraDBCluster","verbs":["get"]}]}`)
	case r.URL.Path == "/apis/metallb.io/v1":
		fmt.Fprint(w, `{"resources":[{"name":"bgppeers","kind":"BGPPeer","verbs":["get","list","watch"]}]}`)
	case denied:
		say(403, "forbidden")
	case !served:
		say(404, "not found")
	case r.URL.Query().Get("watch") != "":
		w.(http.Flusher).Flush()
		for {
			select {
			case ev := <-ch:
				fmt.Fprintln(w, ev)
				w.(http.Flusher).Flush()
			case <-r.Context().Done():
				return
			}
		}
	default:
		fmt.Fprintf(w, `{"metadata":{"resourceVersion":"5"},"items":[%s]}`, strings.Join(list, ","))
	}
}

func (f *ksFakeAPI) push(path, ev string) {
	f.mu.Lock()
	ch := f.watch[path]
	f.mu.Unlock()
	ch <- ev
}

// kubeconfig is one for this server, with a second context that cannot be used.
func (f *ksFakeAPI) kubeconfig() string {
	ca := base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.Certificate().Raw}))
	return fmt.Sprintf(`apiVersion: v1
kind: Config
current-context: lab
contexts:
- {name: lab, context: {cluster: lab, user: reader}}
- {name: cloud, context: {cluster: cloud, user: sso}}
- {name: files, context: {cluster: files, user: reader}}
- {name: torn, context: {cluster: gone, user: reader}}
- {name: clear, context: {cluster: clear, user: reader}}
clusters:
- {name: lab, cluster: {server: "%s", certificate-authority-data: %s}}
- {name: cloud, cluster: {server: "https://cloud.example.net"}}
- {name: files, cluster: {server: "https://files.example.net", certificate-authority: /home/me/ca.crt}}
- {name: clear, cluster: {server: "http://db.example.net:8080"}}
users:
- {name: reader, user: {token: %s}}
- {name: sso, user: {exec: {command: aws-iam-authenticator, apiVersion: client.authentication.k8s.io/v1}, token: other-secret}}
`, f.URL, ca, f.token)
}

func ksApp(t *testing.T) *App {
	t.Helper()
	t.Setenv("DB_PATH", filepath.Join(t.TempDir(), "dbcanvas.db"))
	a := newTestApp(t)
	if _, err := a.store.CreateUser("owner"); err != nil {
		t.Fatal(err)
	}
	if err := a.store.CreateSession("ks-session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	return a
}

// ksCall runs a handler as the owner. params are path values: "kid", "1", ...
func ksCall(t *testing.T, h http.HandlerFunc, method, target string, body any, params ...string) (int, map[string]any, string) {
	t.Helper()
	var b bytes.Buffer
	if body != nil {
		json.NewEncoder(&b).Encode(body)
	}
	r := httptest.NewRequest(method, target, &b)
	r.AddCookie(&http.Cookie{Name: cookieName, Value: "ks-session"})
	for i := 0; i+1 < len(params); i += 2 {
		r.SetPathValue(params[i], params[i+1])
	}
	w := httptest.NewRecorder()
	h(w, r)
	var out map[string]any
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out, w.Body.String()
}

func TestK8sKubeconfigClusters(t *testing.T) {
	a, f := ksApp(t), newKsFakeAPI(t)
	f.deny["/api/v1/secrets"], f.deny["/api/v1/nodes"] = true, true
	delete(f.lists, "/apis/autoscaling/v2/horizontalpodautoscalers")
	conf := f.kubeconfig()

	code, out, _ := ksCall(t, a.handleK8sClusterContexts, "POST", "/x", map[string]string{"kubeconfig": conf})
	if code != 200 || out["current"] != "lab" {
		t.Fatalf("contexts: %d %v", code, out)
	}
	for _, c := range out["contexts"].([]any) {
		c := c.(map[string]any)
		p, _ := c["problem"].(string)
		want := map[string]string{"lab": "", "cloud": "running a program", "files": "--flatten", "torn": "not in the kubeconfig", "clear": "in the clear"}[c["name"].(string)]
		if (want == "") != (p == "") || !strings.Contains(p, want) {
			t.Errorf("context %v: %q, want %q", c["name"], p, want)
		}
	}

	code, out, text := ksCall(t, a.handleK8sClusterAdd, "POST", "/x", map[string]string{"name": "Lab", "kubeconfig": conf})
	if code != 201 {
		t.Fatalf("add: %d %s", code, text)
	}
	c := out["cluster"].(map[string]any)
	if c["version"] != "v1.33.4" || c["context"] != "lab" || c["src"] != "kc:1" || fmt.Sprint(c["cannot"]) != "[nodes secrets]" {
		t.Errorf("added: %v", c)
	}

	// Neither the answer, the list nor the row shows the sign-in, and only the used context is kept.
	_, _, list := ksCall(t, a.handleK8sClusters, "GET", "/x", nil)
	_, _, srcs := ksCall(t, a.handleK8sSources, "GET", "/x", nil)
	row := rawCol(t, a.store, `SELECT config FROM k8s_clusters WHERE id=1`)
	for _, s := range []string{text, list, srcs, row} {
		if strings.Contains(s, f.token) || strings.Contains(s, "other-secret") || strings.Contains(s, "certificate-authority-data") {
			t.Fatalf("a secret is in %s", s)
		}
	}
	if !strings.HasPrefix(row, "v1:") {
		t.Errorf("not sealed: %.20s", row)
	}
	name, kept, err := a.k8sKubeconfigOf("1")
	if err != nil || name != "Lab" || !bytes.Contains(kept, []byte(f.token)) || bytes.Contains(kept, []byte("other-secret")) || bytes.Contains(kept, []byte("cloud")) {
		t.Errorf("kept %q %v: %s", name, err, kept)
	}

	if code, out, _ = ksCall(t, a.handleK8sClusterAdd, "POST", "/x", map[string]string{"name": "lab", "kubeconfig": conf}); code != 409 {
		t.Errorf("the same name again: %d %v", code, out)
	}
	if code, out, _ = ksCall(t, a.handleK8sClusterUpdate, "PUT", "/x", map[string]string{"name": "Production"}, "kid", "1"); code != 200 || out["cluster"].(map[string]any)["name"] != "Production" {
		t.Errorf("rename: %d %v", code, out)
	}
	if _, kept, _ := a.k8sKubeconfigOf("1"); !bytes.Contains(kept, []byte(f.token)) {
		t.Error("a rename lost the kubeconfig")
	}
	delete(f.deny, "/api/v1/nodes")
	if code, out, _ = ksCall(t, a.handleK8sClusterCheck, "POST", "/x", nil, "kid", "1"); code != 200 || fmt.Sprint(out["cluster"].(map[string]any)["cannot"]) != "[secrets]" {
		t.Errorf("check: %d %v", code, out)
	}
	if code, _, _ = ksCall(t, a.handleK8sClusterDelete, "DELETE", "/x", nil, "kid", "1"); code != 200 {
		t.Errorf("delete: %d", code)
	}
	if _, _, err := a.k8sKubeconfigOf("1"); err == nil {
		t.Error("still there after delete")
	}
	if len(f.methods) != 1 || !f.methods["GET"] {
		t.Errorf("the cluster was sent %v", f.methods)
	}
}

func TestK8sKubeconfigRefusals(t *testing.T) {
	a, f := ksApp(t), newKsFakeAPI(t)
	conf := f.kubeconfig()
	other := httptest.NewTLSServer(http.NotFoundHandler())
	defer other.Close()
	plain := httptest.NewServer(http.NotFoundHandler())
	defer plain.Close()
	dead := httptest.NewTLSServer(http.NotFoundHandler())
	dead.Close()
	ca := func(s string) string { // the lab's authority in front of another server
		return strings.Replace(conf, f.URL, s, 1)
	}
	for _, c := range []struct{ name, conf, context, want string }{
		{"empty", " ", "", "paste a kubeconfig"},
		{"not yaml", "{{{", "", "not a kubeconfig"},
		{"something else", "a: 1", "", "names no cluster"},
		{"no such context", conf, "nope", `no context named "nope"`},
		{"exec", conf, "cloud", "running a program"},
		{"files", conf, "files", "--flatten"},
		{"http to elsewhere", conf, "clear", "in the clear"},
		{"bad token", strings.Replace(conf, "token: s3cret-token", "token: old", 1), "", "does not accept this sign-in"},
		{"not kubernetes", ca(other.URL), "", "404"},
		{"nothing there", ca(dead.URL), "", "nothing listens at 127.0.0.1"},
		{"no https", ca("https" + strings.TrimPrefix(plain.URL, "http")), "", "does not speak https"},
		{"wrong name", ca(strings.Replace(f.URL, "127.0.0.1", "localhost", 1)), "", "is for another name"},
		{"password", strings.Replace(conf, "{token: s3cret-token}", "{username: admin, password: x}", 1), "", "no longer takes"},
	} {
		code, out, _ := ksCall(t, a.handleK8sClusterAdd, "POST", "/x", map[string]string{"name": c.name, "kubeconfig": c.conf, "context": c.context})
		if msg, _ := out["error"].(string); code != 400 || !strings.Contains(msg, c.want) {
			t.Errorf("%s: %d %q, want %q", c.name, code, msg, c.want)
		}
	}
	for p := range f.lists {
		f.deny[p] = true
	}
	if _, out, _ := ksCall(t, a.handleK8sClusterAdd, "POST", "/x", map[string]string{"kubeconfig": conf}); !strings.Contains(fmt.Sprint(out["error"]), "may not list anything") {
		t.Errorf("no access: %v", out)
	}
	if list, _ := a.store.K8sClusters(); len(list) != 0 {
		t.Errorf("a refused cluster was stored: %v", list)
	}
}

// ksRead waits for a message of a kind that satisfies ok.
func ksRead(t *testing.T, v *k8sViewer, what string, ok func(map[string]any) bool) map[string]any {
	t.Helper()
	timeout := time.After(15 * time.Second)
	for {
		select {
		case b, live := <-v.ch:
			if !live {
				t.Fatalf("%s: the watcher let go", what)
			}
			var m map[string]any
			json.Unmarshal(b, &m)
			if ok(m) {
				return m
			}
		case <-timeout:
			t.Fatalf("no %s", what)
		}
	}
}

func ksHas(m map[string]any, uid string) bool {
	list, _ := m["objects"].([]any)
	if b, ok := m["board"].(map[string]any); ok {
		list, _ = b["objects"].([]any)
	}
	for _, o := range list {
		if o.(map[string]any)["uid"] == uid {
			return true
		}
	}
	return false
}

func TestK8sWatchClusterByKubeconfigAndItsOtherKinds(t *testing.T) {
	a, f := ksApp(t), newKsFakeAPI(t)
	if code, out, _ := ksCall(t, a.handleK8sClusterAdd, "POST", "/x", map[string]string{"name": "Lab", "kubeconfig": f.kubeconfig()}); code != 201 {
		t.Fatal(out)
	}
	s, _, err := a.k8sSourceOf(context.Background(), "kc:1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { k8sStopWatchers("") })
	m, err := s.Moment(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if m.find("PerconaXtraDBCluster", "pxc", "cluster1") == nil || m.Operator != "pxc" || m.Namespace != "pxc" {
		t.Fatalf("operator %q in %q, %d objects", m.Operator, m.Namespace, len(m.Items))
	}
	if m.item("k1") != nil {
		t.Fatal("a kind nobody asked for is watched")
	}
	w := s.Watcher()
	v := w.join("me")
	hello := ksRead(t, v, "hello", func(m map[string]any) bool { return m["type"] == "hello" })
	if got := fmt.Sprint(hello["others"]); !strings.Contains(got, "BGPPeer") || !strings.Contains(got, "plural:services") || strings.Contains(got, "PerconaXtraDBCluster") {
		t.Errorf("others: %s", got)
	}

	w.watchKind("nonsense.example.com", true)
	w.watchKind("services.serving.knative.dev", true)
	kinds := ksRead(t, v, "kinds", func(m map[string]any) bool { return m["type"] == "kinds" })
	if fmt.Sprint(kinds["extra"]) != "[services.serving.knative.dev]" {
		t.Errorf("extra: %v", kinds["extra"])
	}
	d := ksRead(t, v, "the kind's objects", func(m map[string]any) bool { return m["type"] == "delta" && ksHas(m, "k1") })
	if e := d["entries"].([]any)[0].(map[string]any); e["op"] != jBase {
		t.Errorf("it was there all along, not added: %v", e)
	}
	// The built-in Service is still there: two kinds of one name do not remove each other.
	if m, _ := s.Moment(context.Background(), 0); m.item("s0") == nil || m.item("k1") == nil {
		t.Error("one of the two Services is missing")
	}
	f.push("/apis/serving.knative.dev/v1/services", `{"type":"ADDED","object":{"metadata":{"name":"two","namespace":"web","uid":"k2","resourceVersion":"6"}}}`)
	d = ksRead(t, v, "a new one", func(m map[string]any) bool { return m["type"] == "delta" && ksHas(m, "k2") })
	if e := d["entries"].([]any)[0].(map[string]any); e["op"] != jAdd {
		t.Errorf("this one is new: %v", e)
	}

	// The choice outlives the watcher.
	k8sStopWatcher("kc:1")
	if s, _, err = a.k8sSourceOf(context.Background(), "kc:1"); err != nil {
		t.Fatal(err)
	}
	if m, err = s.Moment(context.Background(), 0); err != nil || m.item("k1") == nil {
		t.Fatalf("after a restart: %v", err)
	}
	if m.item("k2") != nil {
		t.Error("k2 is not in the list any more, and is still on the board")
	}
	w = s.Watcher()
	v = w.join("me")
	w.watchKind("services.serving.knative.dev", false)
	d = ksRead(t, v, "the kind leaving", func(m map[string]any) bool { return m["type"] == "delta" && m["gone"] != nil })
	e := d["entries"].([]any)[0].(map[string]any)
	if fmt.Sprint(d["gone"]) != "[k1]" || e["op"] != jDel || e["quiet"] != true || e["text"] != k8sNotFollowed {
		t.Errorf("gone %v, entry %v", d["gone"], e)
	}

	// Its operator is removed, and installed again later.
	path := "/apis/pxc.percona.com/v1/perconaxtradbclusters"
	f.mu.Lock()
	list := f.lists[path]
	delete(f.lists, path)
	f.mu.Unlock()
	f.push(path, `{"type":"DELETED","object":`+list[0]+`}`)
	f.push(path, `{"type":"ERROR","object":{"code":410}}`)
	ksRead(t, v, "the cluster going", func(m map[string]any) bool { return m["type"] == "delta" && fmt.Sprint(m["gone"]) == "[c1]" })
	time.Sleep(200 * time.Millisecond) // for the list that answers 404
	f.mu.Lock()
	f.lists[path] = list
	f.mu.Unlock()
	w.poke <- struct{}{}
	ksRead(t, v, "the cluster coming back", func(m map[string]any) bool { return m["type"] == "delta" && ksHas(m, "c1") })

	ksCall(t, a.handleK8sClusterDelete, "DELETE", "/x", nil, "kid", "1")
	if k8sWatchRunning("kc:1") != nil {
		t.Error("the watcher of a deleted cluster runs on")
	}
	if _, err := os.Stat(k8sLiveDir("kc:1")); err == nil {
		t.Error("its recording is still on disk")
	}
	if _, code, err := a.k8sSourceOf(context.Background(), "kc:1"); err == nil || code != 404 {
		t.Errorf("a deleted cluster: %d %v", code, err)
	}
}

// An access that may not list the definitions still finds the operators' kinds.
func TestK8sDiscoverWithoutDefinitions(t *testing.T) {
	f := newKsFakeAPI(t)
	f.deny[ksCRDPath] = true
	api, err := newK8sAPI([]byte(f.kubeconfig()), "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	known, others, err := api.discover(context.Background())
	if err != nil || len(known) != 1 || known[0].Kind != "PerconaXtraDBCluster" || len(others) != 1 || others[0].key() != "bgppeers.metallb.io" {
		t.Errorf("%v %v %v", known, others, err)
	}
}

// With kubectl only (the API server cannot be reached from here) a Kubeadm cluster's custom resources
// are found the same way.
func TestK8sSampledClusterHasItsCustomResources(t *testing.T) {
	a, f := ksApp(t), newKsFakeAPI(t)
	t.Cleanup(func() { k8sStopWatchers("") })
	kubectl := func(_ context.Context, args ...string) (string, error) {
		wrap := func(api, kind string, items []string) (out []string) {
			for _, it := range items {
				out = append(out, fmt.Sprintf(`{"apiVersion":%q,"kind":%q,%s`, api, kind, it[1:]))
			}
			return out
		}
		var items []string
		switch what := args[1]; {
		case what == "customresourcedefinitions":
			items = f.lists[ksCRDPath]
		case strings.HasPrefix(what, "nodes,"):
			items = append(wrap("v1", "Pod", f.lists["/api/v1/pods"]), wrap("v1", "Service", f.lists["/api/v1/services"])...)
		case strings.Contains(what, "perconaxtradbclusters.pxc.percona.com"):
			items = wrap("pxc.percona.com/v1", "PerconaXtraDBCluster", f.lists["/apis/pxc.percona.com/v1/perconaxtradbclusters"])
			if strings.Contains(what, "services.serving.knative.dev") {
				items = append(items, wrap("serving.knative.dev/v1", "Service", f.lists["/apis/serving.knative.dev/v1/services"])...)
			}
		}
		return `{"items":[` + strings.Join(items, ",") + `]}`, nil
	}
	w, err := a.k8sWatch(k8sWatchTarget{ID: "live:9/f", Label: "x", Kubeadm: true, Dir: t.TempDir(), Kubectl: kubectl,
		Connect: func(context.Context) (*k8sAPI, error) { return nil, fmt.Errorf("no route") }})
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := w.now(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if m.Operator != "pxc" || m.item("c1") == nil || m.item("s0") == nil || m.item("k1") != nil {
		t.Errorf("operator %q, %d objects", m.Operator, len(m.Items))
	}
	v := w.join("me")
	w.watchKind("services.serving.knative.dev", true)
	ksRead(t, v, "the kind's objects", func(m map[string]any) bool { return m["type"] == "delta" && ksHas(m, "k1") })
}

func ksUpload(t *testing.T, a *App, h http.HandlerFunc, name string, data []byte) (int, map[string]any) {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	fw, _ := mw.CreateFormFile("file", name)
	fw.Write(data)
	mw.Close()
	r := httptest.NewRequest("POST", "/x", &b)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.AddCookie(&http.Cookie{Name: cookieName, Value: "ks-session"})
	w := httptest.NewRecorder()
	h(w, r)
	var out map[string]any
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func TestK8sUploadsAreKept(t *testing.T) {
	a := ksApp(t)
	pg, err := os.ReadFile("testdata/cluster-dump-pg.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	code, out := ksUpload(t, a, a.handleK3DStatesUpload, "cluster-dump.tar.gz", pg)
	if code != 200 || out["src"] != "dump:1" {
		t.Fatalf("%d %v", code, out["error"])
	}
	d, err := a.store.K8sDump(1)
	if err != nil || d.UploadedAt == "" || d.Operator != "pg" || d.Cluster != "k3d-pg" || d.FileName != "cluster-dump.tar.gz" || d.StackID != 0 {
		t.Errorf("row: %+v %v", d, err)
	}
	if st, err := os.Stat(d.Path); err != nil || st.Size() != int64(len(pg)) || st.Mode().Perm() != 0o600 {
		t.Errorf("file: %v %v", st, err)
	}
	// The same file through the other page is the same capture.
	if code, out = ksUpload(t, a, a.handleOpSummaryUpload, "again.tar.gz", pg); code != 200 || out["dumpId"] != float64(1) {
		t.Errorf("again: %d %v %v", code, out["dumpId"], out["notKept"])
	}
	// Both pages list it, and the old upload: string still opens it.
	if _, out, _ := ksCall(t, a.handleOpSummaryDumps, "GET", "/x", nil); len(out["dumps"].([]any)) != 1 {
		t.Errorf("Operator Summary lists %v", out)
	}
	_, src, _ := ksCall(t, a.handleK8sSources, "GET", "/x", nil)
	if len(src["uploads"].([]any)) != 1 || len(src["captures"].([]any)) != 0 || src["uploadedBytes"] != float64(len(pg)) {
		t.Errorf("sources: %v", src)
	}
	for _, id := range []string{"dump:1", "upload:1"} {
		s, _, err := a.k8sSourceOf(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if m, err := s.Moment(context.Background(), 0); err != nil || m.Operator != "pg" || s.ID != "dump:1" || !strings.HasPrefix(s.Label, "k3d-pg (cluster-dump.tar.gz) · 20") {
			t.Errorf("%s: %v %q", id, err, s.Label)
		}
	}
	if code, _, _ := ksCall(t, a.handleK8sDumpNote, "POST", "/x", map[string]string{"note": " before the failover "}, "did", "1"); code != 200 {
		t.Errorf("note: %d", code)
	}
	if d, _ = a.store.K8sDump(1); d.Note != "before the failover" {
		t.Errorf("note %q", d.Note)
	}
	if code, _, _ := ksCall(t, a.handleK8sDumpNote, "POST", "/x", map[string]string{"note": strings.Repeat("x", 301)}, "did", "1"); code != 400 {
		t.Errorf("a long note: %d", code)
	}

	// What is not kept, and why.
	if code, out = ksUpload(t, a, a.handleK3DStatesUpload, "notes.tar.gz", tarGz(t, map[string]string{"notes.txt": "hello"})); code != 400 || !strings.Contains(fmt.Sprint(out["error"]), "no Kubernetes objects") {
		t.Errorf("a tarball of notes: %d %v", code, out["error"])
	}
	if code, out = ksUpload(t, a, a.handleK3DStatesUpload, "x.gz", []byte("nope")); code != 400 {
		t.Errorf("not an archive: %d %v", code, out)
	}
	was := k8sUploadsMax
	k8sUploadsMax = int64(len(pg)) + 10
	defer func() { k8sUploadsMax = was }()
	small := tarGz(t, map[string]string{"pxc/pods.yaml": "apiVersion: v1\nkind: List\nitems:\n- kind: Pod\n  apiVersion: v1\n  metadata: {name: a}\n"})
	if code, out = ksUpload(t, a, a.handleK3DStatesUpload, "small.tar.gz", small); code != 400 || !strings.Contains(fmt.Sprint(out["error"]), "Delete one") {
		t.Errorf("over the total: %d %v", code, out["error"])
	}
	if code, out = ksUpload(t, a, a.handleOpSummaryUpload, "small.tar.gz", small); code != 200 || !strings.Contains(fmt.Sprint(out["notKept"]), "Delete one") {
		t.Errorf("read but not kept: %d %v", code, out["notKept"])
	}

	// A row whose file is gone can still be deleted.
	os.Remove(d.Path)
	if code, _, _ := ksCall(t, a.handleK8sDumpDelete, "DELETE", "/x", nil, "did", "1"); code != 200 {
		t.Errorf("delete: %d", code)
	}
	if _, _, err := a.k8sSourceOf(context.Background(), "dump:1"); err == nil {
		t.Error("a deleted capture still opens")
	}
	if n, _ := a.store.k8sUploadsSize(); n != 0 {
		t.Errorf("%d bytes still counted", n)
	}
	k8sUploadsMax = was
	if code, out = ksUpload(t, a, a.handleK3DStatesUpload, "cluster-dump_2026-12-22_10-11-12.tar.gz", small); code != 200 || out["capturedAt"] != "2026-12-22T10:11:12Z" {
		t.Errorf("the time from the file's name: %d %v", code, out["capturedAt"])
	}
}

func TestK8sSourceRoutesKeepGuestsFromKubeconfigs(t *testing.T) {
	n := 0
	for _, rt := range apiRoutes() {
		if !strings.HasPrefix(rt.Path, "/api/k8sstates/clusters") || rt.Method == "GET" {
			continue
		}
		n++
		if guestForbidden(rt) == "" {
			t.Errorf("a guest may %s", rt.Pattern())
		}
	}
	if n != 5 {
		t.Errorf("%d routes", n)
	}
}
