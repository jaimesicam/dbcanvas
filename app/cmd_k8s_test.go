package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The k8s commands end to end: the real command functions over the control socket, against an App
// with its routes and a watcher that follows a small API server written here.

// cliKubeAPI is a Kubernetes API server with what the watcher asks of one.
type cliKubeAPI struct {
	mu    sync.Mutex
	rv    int
	items map[string]map[string]string // path → name → object
	watch map[string][]chan string
	log   map[string][]cliKubeChange // what a watch from an earlier version is told first
}

type cliKubeChange struct {
	rv   int
	line string
}

// put adds or changes an object, del removes it. doc is the object without its resourceVersion.
func (k *cliKubeAPI) put(path, ns, name, doc string) { k.change("ADDED", path, ns, name, doc) }
func (k *cliKubeAPI) del(path, ns, name string)      { k.change("DELETED", path, ns, name, "") }

func (k *cliKubeAPI) change(op, path, ns, name, doc string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.rv++
	key := ns + "/" + name
	if op == "DELETED" {
		doc = k.items[path][key]
		delete(k.items[path], key)
	} else {
		var m map[string]any
		if err := json.Unmarshal([]byte(doc), &m); err != nil {
			panic(err)
		}
		meta, _ := m["metadata"].(map[string]any)
		if meta == nil {
			meta = map[string]any{}
			m["metadata"] = meta
		}
		meta["name"], meta["uid"], meta["resourceVersion"] = name, "u-"+ns+"-"+name, strconv.Itoa(k.rv)
		meta["creationTimestamp"] = time.Now().Add(-3 * time.Hour).UTC().Format(time.RFC3339)
		if ns != "" {
			meta["namespace"] = ns
		}
		b, _ := json.Marshal(m)
		doc = string(b)
		if k.items[path] == nil {
			k.items[path] = map[string]string{}
		}
		k.items[path][key] = doc
	}
	line := fmt.Sprintf(`{"type":%q,"object":%s}`+"\n", op, doc)
	k.log[path] = append(k.log[path], cliKubeChange{k.rv, line})
	for _, ch := range k.watch[path] {
		ch <- line
	}
}

func (k *cliKubeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if path == "/version" {
		io.WriteString(w, `{"major":"1","minor":"33"}`)
		return
	}
	k.mu.Lock()
	if r.URL.Query().Get("watch") == "" {
		var all []string
		for _, d := range k.items[path] {
			all = append(all, d)
		}
		fmt.Fprintf(w, `{"metadata":{"resourceVersion":"%d"},"items":[%s]}`, k.rv, strings.Join(all, ","))
		k.mu.Unlock()
		return
	}
	ch := make(chan string, 64)
	k.watch[path] = append(k.watch[path], ch)
	from, _ := strconv.Atoi(r.URL.Query().Get("resourceVersion"))
	for _, c := range k.log[path] {
		if c.rv > from {
			ch <- c.line
		}
	}
	k.mu.Unlock()
	w.(http.Flusher).Flush()
	for {
		select {
		case s := <-ch:
			io.WriteString(w, s)
			w.(http.Flusher).Flush()
		case <-r.Context().Done():
			return
		}
	}
}

const (
	cliPods = "/api/v1/pods"
	cliSTS  = "/apis/apps/v1/statefulsets"
	cliEvs  = "/api/v1/events"
)

func cliPod(ready bool) string {
	return fmt.Sprintf(`{"kind":"Pod","spec":{"nodeName":"node-a","containers":[{"name":"db"}]},"status":{"phase":"Running",
	 "containerStatuses":[{"name":"db","ready":%v,"started":true,"state":{"running":{}}}]}}`, ready)
}

func cliSet(ready int) string {
	return fmt.Sprintf(`{"kind":"StatefulSet","spec":{"replicas":2},"status":{"replicas":2,"readyReplicas":%[1]d,"availableReplicas":%[1]d,"updatedReplicas":2}}`, ready)
}

// cliKube is a stack "lab" with the cluster "kube" (two pods and their StatefulSet, the second
// one not ready) and a stack "two" with two clusters.
type cliKube struct {
	*App
	api   *cliKubeAPI
	src   string
	calls []string // what reached the endpoints other files hold
	why   string   // what GET why answers
	serve *httptest.Server
	start func()
}

func cliKubeService(t *testing.T) *cliKube {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("DBCANVAS_DATA", dir)
	t.Setenv("DB_PATH", filepath.Join(dir, "dbcanvas.db"))
	hold, retry := k8sCLIHold, k8sCLIRetry
	k8sCLIHold, k8sCLIRetry = 300*time.Millisecond, 100*time.Millisecond
	t.Cleanup(func() { k8sCLIHold, k8sCLIRetry = hold, retry })

	k := &cliKube{App: newTestApp(t), api: &cliKubeAPI{items: map[string]map[string]string{}, watch: map[string][]chan string{}, log: map[string][]cliKubeChange{}}}
	k.docker = NewDocker(filepath.Join(dir, "no-docker.sock"))
	k.api.put(cliPods, "db", "db-0", cliPod(true))
	k.api.put(cliPods, "db", "db-1", cliPod(false))
	k.api.put(cliPods, "other", "web", cliPod(true))
	k.api.put(cliPods, "db", "web", cliPod(true))
	k.api.put(cliSTS, "db", "db", cliSet(1))
	kube := httptest.NewServer(k.api)
	t.Cleanup(kube.CloseClientConnections)

	st, err := k.store.CreateStack("lab", ttlLongest, nil, []byte(`{"frames":[{"id":"fk","type":"k3d","label":"kube"},{"id":"fp","type":"pxc","label":"pxc"}],
	 "nodes":[{"id":"n1","type":"k3d","label":"k3d-1","frameId":"fk"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := k.store.UpsertDeployment(Deployment{StackID: st.ID, NodeID: "n1", ContainerID: "c1", State: DeployRunning, Config: []byte(`{"role":"server"}`)}); err != nil {
		t.Fatal(err)
	}
	k.store.CreateStack("two", ttlLongest, nil, []byte(`{"frames":[{"id":"f1","type":"k3d","label":"east"},{"id":"f2","type":"kubeadm","label":"west"}]}`))
	k.store.CreateStack("plain", ttlLongest, nil, []byte(`{"frames":[]}`))
	k.src = fmt.Sprintf("live:%d/fk", st.ID)
	k.start = func() {
		conf := fmt.Sprintf(`{"clusters":[{"name":"c","cluster":{"server":%q}}],"users":[{"name":"u","user":{"token":"x"}}]}`, kube.URL)
		if _, err := k.k8sWatch(k8sWatchTarget{ID: k.src, Label: "lab · kube", StackID: st.ID, FrameID: "fk", Dir: k8sLiveDir(k.src),
			Connect: func(context.Context) (*k8sAPI, error) { return newK8sAPI([]byte(conf), "", "", nil) }}); err != nil {
			t.Fatal(err)
		}
	}
	k.start()
	t.Cleanup(func() { k8sStopWatchers("live:") })
	k.listen(t, dir)
	return k
}

// listen serves the App on the control socket, and answers for the endpoints of other files.
func (k *cliKube) listen(t *testing.T, dir string) {
	mux := http.NewServeMux()
	k.registerRoutes(mux)
	kept := map[string]any{"id": 5, "src": "rec:5", "name": "lab at noon", "label": "lab · kube", "from": 1000, "to": 2000, "sizeBytes": 2048, "entries": 3}
	k.serve = httptest.NewUnstartedServer(k.ctlSocketHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/api/k8sstates/")
		switch {
		case r.URL.Path == "/api/system/docker/check":
			writeJSON(w, 200, dockerHealth{Up: true})
		case p == "why":
			k.calls = append(k.calls, "why "+r.URL.Query().Get("uid"))
			io.WriteString(w, k.why)
		case strings.HasPrefix(p, "recordings"):
			b, _ := io.ReadAll(r.Body)
			k.calls = append(k.calls, strings.TrimSpace(r.Method+" "+p+" "+string(b)))
			switch {
			case strings.HasSuffix(p, "/export"):
				w.Header().Set("Content-Disposition", `attachment; filename="../lab.k8srec.tar.gz"`)
				io.WriteString(w, "the recording")
			case r.Method == "GET":
				writeJSON(w, 200, map[string]any{"recordings": []any{kept, map[string]any{"src": "rec:6", "label": "another", "name": "not this one"}}})
			case r.Method == "POST":
				writeJSON(w, 201, kept)
			default:
				writeJSON(w, 200, map[string]any{"deleted": 5})
			}
		default:
			mux.ServeHTTP(w, r)
		}
	})))
	l, err := listenCtlSocket(dir)
	if err != nil {
		t.Fatal(err)
	}
	k.serve.Listener.Close()
	k.serve.Listener = l
	k.serve.Start()
	t.Cleanup(func() { k.serve.CloseClientConnections() })
}

// watched waits until somebody follows the cluster and has its board, for a test that then changes it.
func (k *cliKube) watched(t *testing.T) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if w := k8sWatchRunning(k.src); w != nil && w.keepStatus().Viewers > 0 {
			<-w.first
			time.Sleep(100 * time.Millisecond)
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Error("nobody watches")
}

func TestK8sCLILs(t *testing.T) {
	cliKubeService(t)
	out, errs, code := dexCLIRun(t, "", cliK8s, "ls", "lab")
	if code != 0 || !regexp.MustCompile(`(?m)^KIND +NAMESPACE +NAME +STATE +AGE +NODE +ABOUT$`).MatchString(out) ||
		!regexp.MustCompile(`(?m)^Pod +db +db-0 +healthy +3h +node-a +\S`).MatchString(out) ||
		!regexp.MustCompile(`(?m)^Pod +db +db-1 +changing `).MatchString(out) {
		t.Errorf("ls: %d %q\n%s", code, errs, out)
	}
	out, _, code = dexCLIRun(t, "", cliK8s, "ls", "LAB", "fk", "--problems", "-n", "db")
	if code != 0 || strings.Contains(out, "db-0") || !strings.Contains(out, "db-1") || !strings.Contains(out, "StatefulSet") {
		t.Errorf("problems: %d\n%s", code, out)
	}
	out, _, code = dexCLIRun(t, "", cliK8s, "ls", "lab", "Kube", "--problems", "-n", "other")
	if code != 0 || out != "Nothing is broken or changing in lab · kube.\n" {
		t.Errorf("no problems: %d %q", code, out)
	}
	out, _, code = dexCLIRun(t, "", cliK8s, "ls", "lab", "--problems", "--json")
	var b k8sBoard
	if err := json.Unmarshal([]byte(out), &b); err != nil || code != 0 || len(b.Objects) != 2 || b.Source != "live" {
		t.Errorf("json: %d %v %s", code, err, out)
	}
	for _, x := range []struct{ args, want string }{
		{"ls two", "two has 2 Kubernetes clusters; name one: east, west"},
		{"ls two north", `no Kubernetes cluster "north"; it has: east, west`},
		{"ls two east", "no running K3D server node"},
		{"ls plain", "plain has no Kubernetes cluster"},
		{"ls lab pxc", `no Kubernetes cluster "pxc"; it has: kube`},
		{"ls nowhere", `no stack called "nowhere"`},
	} {
		if out, errs, code := dexCLIRun(t, "", cliK8s, strings.Fields(x.args)...); code != 1 || out != "" || !strings.Contains(errs, x.want) {
			t.Errorf("%s: %d %q %q", x.args, code, out, errs)
		}
	}
}

// A cluster added by kubeconfig stands where a stack does.
func TestK8sCLIAddedCluster(t *testing.T) {
	k := cliKubeService(t)
	if _, err := k.store.db.Exec(`INSERT INTO k8s_clusters (id, name, server, added_at, checked_at) VALUES (3, 'Prod East', 'https://10.0.0.1:6443', '2026-12-23T10:00:00Z', '')`); err != nil {
		t.Fatal(err)
	}
	c := ctl{c: ctlClient(os.Getenv("DBCANVAS_DATA"))}
	for _, ref := range []string{"kc:3", "Prod East", "prod east"} {
		if got, err := c.findK8s(ref, ""); err != nil || got.Src != "kc:3" || got.Label != "Prod East" {
			t.Errorf("%s: %+v %v", ref, got, err)
		}
	}
	if _, err := c.findK8s("kc:3", "fk"); err == nil || !strings.Contains(err.Error(), "leave out") {
		t.Errorf("with a frame: %v", err)
	}
	if _, err := c.findK8s("kc:9", ""); err == nil || !strings.Contains(err.Error(), "no cluster kc:9") {
		t.Errorf("unknown: %v", err)
	}
}

func TestK8sCLIUsage(t *testing.T) {
	for _, args := range []string{"", "nope", "record", "record nope", "ls", "ls a b c", "watch", "watch a --since -1m", "watch a --until soon",
		"watch a --until pod/", "watch a --timeout 1m", "watch a --until ready --no-follow", "why a", "why a b c d", "why a db-0", "why a frame db-0",
		"record start", "record start a --for 10s", "record start a --for 49h", "record stop", "record status a b c", "record export a --since -1m"} {
		err := cliK8s(strings.Fields(args))
		var usage errUsage
		if !errors.As(err, &usage) {
			t.Errorf("k8s %s: %v", args, err)
		}
	}
}

func TestK8sCLIWhy(t *testing.T) {
	k := cliKubeService(t)
	k.why = `{"uid":"u-db-1","lead":"The container db is not ready.","body":"Its readiness probe fails.",
	 "facts":[{"text":"db runs and is not ready","source":"pod status","detail":"started 3 hours ago"}],
	 "fixLead":"It would become ready if","fixes":["the probe on port 3306 answers"],"raw":["Readiness probe failed:\n\u001b[31mrefused"],
	 "log":{"namespace":"db","pod":"db-1","container":"db","previous":true}}`
	out, errs, code := dexCLIRun(t, "", cliK8s, "why", "lab", "pods/db-1")
	want := `Pod db/db-1: changing (Running 0/1)

The container db is not ready.
Its readiness probe fails.

What this rests on:
  - db runs and is not ready (pod status)
    started 3 hours ago

It would become ready if:
  - the probe on port 3306 answers

The messages it was read from:
  Readiness probe failed: [31mrefused

Read next: kubectl logs -n db db-1 -c db --previous
`
	if out = regexp.MustCompile(`^(Pod db/db-1: changing) \(.*\)`).ReplaceAllString(out, "$1 (Running 0/1)"); code != 0 || out != want {
		t.Errorf("why: %d %q\n%s", code, errs, out)
	}
	if len(k.calls) != 1 || k.calls[0] != "why u-db-db-1" {
		t.Error(k.calls)
	}
	out, _, code = dexCLIRun(t, "", cliK8s, "why", "lab", "kube", "sts/db", "--json")
	var y k8sWhy
	if err := json.Unmarshal([]byte(out), &y); err != nil || code != 0 || len(y.Facts) != 1 {
		t.Errorf("json: %d %v %s", code, err, out)
	}
	if _, errs, code = dexCLIRun(t, "", cliK8s, "why", "lab", "pod/web"); code != 1 || !strings.Contains(errs, "in 2 namespaces; choose one with -n: db, other") {
		t.Errorf("two namespaces: %d %q", code, errs)
	}
	k.why = "null"
	if out, _, code = dexCLIRun(t, "", cliK8s, "why", "lab", "po/web", "-n", "other"); code != 0 || !strings.Contains(out, "Pod other/web: healthy") || !strings.Contains(out, "nothing to explain") {
		t.Errorf("healthy: %d %q", code, out)
	}
	if _, errs, code = dexCLIRun(t, "", cliK8s, "why", "lab", "pod/db-9", "-n", "db"); code != 1 || !strings.Contains(errs, "there is no pod/db-9 in namespace db; it has: db-0, db-1, web") {
		t.Errorf("no such pod: %d %q", code, errs)
	}
	if _, errs, code = dexCLIRun(t, "", cliK8s, "why", "lab", "banana/x"); code != 1 || !strings.Contains(errs, "nor anything else of that kind") {
		t.Errorf("no such kind: %d %q", code, errs)
	}
}

func TestK8sCLIKindNames(t *testing.T) {
	for _, x := range [][2]string{{"Pod", "po"}, {"Pod", "PODS"}, {"StatefulSet", "sts"}, {"NetworkPolicy", "networkpolicies"}, {"Ingress", "ingresses"},
		{"PerconaXtraDBCluster", "pxc"}, {"PerconaXtraDBCluster", "perconaxtradbclusters.pxc.percona.com"}, {"PersistentVolumeClaim", "pvc"}} {
		if !k8sCLIIsKind(x[0], x[1]) {
			t.Errorf("%s is not %s", x[1], x[0])
		}
	}
	if k8sCLIIsKind("Pod", "svc") || k8sCLIIsKind("Pod", "") || k8sCLIIsKind("PodDisruptionBudget", "pod") {
		t.Error("too wide")
	}
}

// Changes arrive as lines while the command runs, and --until ends it once the cluster is well.
func TestK8sCLIWatchUntil(t *testing.T) {
	k := cliKubeService(t)
	go func() {
		k.watched(t)
		k.api.put(cliEvs, "db", "ev1", `{"kind":"Event","type":"Warning","reason":"Unhealthy","message":"probe\nfailed","count":4,
		 "involvedObject":{"kind":"Pod","namespace":"db","name":"db-1","uid":"u-db-db-1"},"source":{"component":"kubelet"}}`)
		k.api.put(cliPods, "db", "db-2", cliPod(true))
		k.api.put(cliPods, "other", "web", cliPod(false))
		k.api.del(cliPods, "db", "web")
		time.Sleep(600 * time.Millisecond)
		k.api.put(cliPods, "other", "web", cliPod(true))
		k.api.put(cliPods, "db", "db-1", cliPod(true))
		k.api.put(cliSTS, "db", "db", cliSet(2))
	}()
	out, errs, code := dexCLIRun(t, "", cliK8s, "watch", "lab", "--events", "--until", "ready", "--timeout", "30s")
	if code != 0 {
		t.Errorf("exit %d", code)
	}
	dexCLIWant(t, "stderr", errs, "Watching lab · kube. Ctrl-C ends.", "Ready: nothing is broken or changing.")
	for _, want := range []string{`Pod db/db-1 +warning Unhealthy: probe failed \(4 times\)  by kubelet`, `Pod db/db-2 +appeared`, `Pod db/web +deleted`,
		`Pod other/web +.*Ready 0/1 \(was 1/1\).*, now changing`, `Pod db/db-1 +.*Ready 1/1 \(was 0/1\).*, now healthy`, `StatefulSet db/db +.*2/2 \(was 1/2\)`} {
		if !regexp.MustCompile(`(?m)^\d\d:\d\d:\d\d  ` + want).MatchString(out) {
			t.Errorf("no %s in\n%s", want, out)
		}
	}
	if strings.Contains(out, "db/db-0") {
		t.Errorf("what was there already is not a change:\n%s", out)
	}

	// The same from the recording, as JSON, without the events.
	out, _, code = dexCLIRun(t, "", cliK8s, "watch", "lab", "--no-follow", "--json", "-n", "other")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var e k8sEntry
	if err := json.Unmarshal([]byte(lines[0]), &e); err != nil || code != 0 || len(lines) != 2 || e.Name != "web" || e.Op != jMod || e.Tone != toneWarn {
		t.Errorf("recorded: %d %v\n%s", code, err, out)
	}
	out, errs, code = dexCLIRun(t, "", cliK8s, "watch", "lab", "--no-follow", "--since", "10m")
	if code != 0 || !strings.Contains(out, "db/db-2") || strings.Contains(out, "Unhealthy") || !strings.Contains(errs, "The recording starts at ") {
		t.Errorf("since: %d %q\n%s", code, errs, out)
	}
	// One object, already well.
	if _, errs, code = dexCLIRun(t, "", cliK8s, "watch", "lab", "--until", "sts/db", "--timeout", "30s"); code != 0 || !strings.Contains(errs, "sts/db is ready.") {
		t.Errorf("one object: %d %q", code, errs)
	}
}

func TestK8sCLIWatchTimeout(t *testing.T) {
	cliKubeService(t)
	_, errs, code := dexCLIRun(t, "", cliK8s, "watch", "lab", "--until", "ready", "--timeout", "1500ms")
	if code != 3 {
		t.Errorf("exit %d", code)
	}
	dexCLIWant(t, "timeout", errs, "not ready in time", "Pod db/db-1 is changing: ", "StatefulSet db/db is changing: ")
	if _, errs, code = dexCLIRun(t, "", cliK8s, "watch", "lab", "--until", "job/load", "--timeout", "1500ms"); code != 3 || !strings.Contains(errs, "job/load is not there") {
		t.Errorf("missing: %d %q", code, errs)
	}
	if _, errs, code = dexCLIRun(t, "", cliK8s, "watch", "two", "east"); code != 1 || !strings.Contains(errs, "no running K3D server node") {
		t.Errorf("not running: %d %q", code, errs)
	}
}

// Ctrl-C ends it with success. Losing the connection does not: it goes on where it was, says so,
// and says what was not watched.
func TestK8sCLIWatchAgain(t *testing.T) {
	k := cliKubeService(t)
	go func() {
		k.watched(t)
		k.api.put(cliPods, "db", "first", cliPod(true))
		time.Sleep(500 * time.Millisecond)
		k8sStopWatchers(k.src) // its viewers are let go
		k.api.put(cliPods, "db", "second", cliPod(true))
		time.Sleep(50 * time.Millisecond)
		k.start()
		k.watched(t)
		time.Sleep(800 * time.Millisecond)
		k.api.put(cliPods, "db", "third", cliPod(true))
		time.Sleep(700 * time.Millisecond)
		p, _ := os.FindProcess(os.Getpid())
		p.Signal(os.Interrupt)
	}()
	out, errs, code := dexCLIRun(t, "", cliK8s, "watch", "lab")
	if code != 0 {
		t.Errorf("exit %d", code)
	}
	dexCLIWant(t, "stderr", errs, "The connection to dbcanvas ended; connecting again.")
	if !regexp.MustCompile(`(?s)^[^\n]+Pod db/first +appeared[^\n]*\n[^\n]+not watched until [\d:]+; what changed in between follows\n[^\n]+Pod db/second +appeared[^\n]*\n[^\n]+Pod db/third +appeared[^\n]*\n$`).MatchString(out) {
		t.Errorf("lines:\n%s", out)
	}
}

func TestK8sCLIRecord(t *testing.T) {
	k := cliKubeService(t)
	out, errs, code := dexCLIRun(t, "", cliK8s, "record", "start", "lab", "--for", "8h")
	if code != 0 || !regexp.MustCompile(`^Recording lab · kube until .*\d\d:\d\d:\d\d\.\n$`).MatchString(out) {
		t.Errorf("start: %d %q %q", code, out, errs)
	}
	st := k8sWatchRunning(k.src).keepStatus()
	if left := time.Until(time.UnixMilli(st.Recording.KeepUntil)); !st.Recording.Keep || left < 7*time.Hour || left > 8*time.Hour {
		t.Errorf("kept for %s", left)
	}
	out, _, code = dexCLIRun(t, "", cliK8s, "record", "status", "lab")
	if code != 0 {
		t.Error(code)
	}
	dexCLIWant(t, "status", out, "lab · kube is recorded until ", "The recording holds ", "5 entries", "rec:5", "2.0 KiB", "lab at noon")
	if strings.Contains(out, "rec:6") {
		t.Errorf("another cluster's recording is listed:\n%s", out)
	}
	out, _, _ = dexCLIRun(t, "", cliK8s, "record", "status", "lab", "--json")
	var js struct {
		k8sKeepStatus
		Kept []k8sCLIKept
	}
	if err := json.Unmarshal([]byte(out), &js); err != nil || !js.Running || !js.Recording.Keep || len(js.Kept) != 1 {
		t.Errorf("status json: %v %s", err, out)
	}

	k.calls = nil
	dir := t.TempDir()
	t.Chdir(dir)
	if _, errs, code = dexCLIRun(t, "", cliK8s, "record", "export", "lab", "--name", "noon"); code != 0 || !strings.Contains(errs, "lab.k8srec.tar.gz (13 B)") {
		t.Errorf("export: %d %q", code, errs)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "lab.k8srec.tar.gz")); err != nil || string(b) != "the recording" {
		t.Errorf("the file: %q %v", b, err)
	}
	if len(k.calls) != 3 || !strings.Contains(k.calls[0], `"name":"noon"`) || !strings.Contains(k.calls[0], `"from":0`) || k.calls[1] != "GET recordings/5/export" || k.calls[2] != "DELETE recordings/5" {
		t.Errorf("export calls: %q", k.calls)
	}
	k.calls = nil
	if out, errs, code = dexCLIRun(t, "", cliK8s, "record", "export", "lab", "-o", "-", "--keep", "--since", "30m"); code != 0 || out != "the recording" {
		t.Errorf("export to stdout: %d %q %q", code, out, errs)
	}
	if len(k.calls) != 2 || strings.Contains(k.calls[0], `"from":0,`) {
		t.Errorf("export --keep calls: %q", k.calls)
	}

	if out, _, code = dexCLIRun(t, "", cliK8s, "record", "stop", "lab"); code != 0 || !strings.HasPrefix(out, "Stopped: the recording of lab · kube ends within 10 minutes") {
		t.Errorf("stop: %d %q", code, out)
	}
	if out, _, code = dexCLIRun(t, "", cliK8s, "record", "stop", "lab"); code != 0 || out != "lab · kube was not being kept recording.\n" {
		t.Errorf("stop twice: %d %q", code, out)
	}
	// Asking does not start a watcher; what it wrote is still told.
	k8sStopWatchers("live:")
	out, _, code = dexCLIRun(t, "", cliK8s, "record", "status", "lab")
	if code != 0 || k8sWatchRunning(k.src) != nil {
		t.Errorf("status started a watcher: %d", code)
	}
	dexCLIWant(t, "stopped", out, "lab · kube is not being recorded.", "The recording holds ")
	os.RemoveAll(k8sLiveDir(k.src))
	if _, errs, code = dexCLIRun(t, "", cliK8s, "record", "export", "lab"); code != 1 || !strings.Contains(errs, "nothing is recorded of lab · kube yet; dbcanvas k8s record start lab starts it") {
		t.Errorf("nothing to export: %d %q", code, errs)
	}
}

func TestK8sKeepAPI(t *testing.T) {
	k := cliKubeService(t)
	c := ctl{c: ctlClient(os.Getenv("DBCANVAS_DATA"))}
	for _, x := range []struct {
		body map[string]any
		code int
	}{
		{map[string]any{"src": k.src}, 400},
		{map[string]any{"src": k.src, "on": true, "minutes": 2881}, 400},
		{map[string]any{"src": k.src, "on": true, "minutes": -1}, 400},
		{map[string]any{"src": "dump:99", "on": true}, 404},
		{map[string]any{"on": true}, 400},
		{map[string]any{"src": "live:99/x", "on": true}, 404},
	} {
		err := c.do("POST", "/api/k8sstates/keep", x.body, nil)
		var e *apiError
		if !errors.As(err, &e) || e.Status != x.code {
			t.Errorf("%v: %v", x.body, err)
		}
	}
	var st k8sKeepStatus
	if err := c.do("POST", "/api/k8sstates/keep?src="+k.src, map[string]any{"on": true}, &st); err != nil || !st.Running || !st.Recording.Keep || st.State != "watching" {
		t.Errorf("%+v %v", st, err)
	}
}

func TestK8sCLILine(t *testing.T) {
	at := time.Now().UnixMilli()
	clock := k8sCLITime(at)
	for _, x := range []struct {
		e    k8sEntry
		want string
	}{
		{k8sEntry{Op: jMod, Kind: "Node", Name: "n1", By: "kubectl-cordon", Changes: []k8sChange{{Key: "Cordoned", To: "yes"}, {Key: "Role", From: "worker"}}},
			"  Node n1                                   Cordoned yes (new), Role no longer worker  by kubectl-cordon"},
		{k8sEntry{Op: jMod, Kind: "Node", Name: "n1"}, "  Node n1                                   changed"},
		{k8sEntry{Op: jAdd, Kind: "Pod", Namespace: "a", Name: "p", Tone: toneBad}, "  Pod a/p                                   appeared, broken"},
		{k8sEntry{Op: jNote, Text: "failover", Until: at}, "  note: failover (about " + clock + ")"},
		{k8sEntry{Op: jMark, Text: "a capture was taken"}, "  a capture was taken"},
	} {
		x.e.T = at
		if got := k8sCLILine(x.e); got != clock+x.want {
			t.Errorf("%q, not %q", got, clock+x.want)
		}
	}
	if got := k8sCLITime(at - 40*24*3600*1000); len(got) != len("2006-01-02 15:04:05") {
		t.Error(got)
	}
}

func TestK8sCLIBoardNotes(t *testing.T) {
	b := k8sBoard{At: "2026-12-22T10:00:00Z", Objects: []k3dStateObj{
		{UID: "a", Kind: "Pod", Namespace: "pxc", Name: "c-0", Tone: toneBad, Summary: "0/1 Pending", CreatedAt: "2026-12-22T09:59:00Z"}},
		Roles: map[string]k8sRole{"a": {Text: "Writer"}},
		Notes: map[string][]k8sNote{"a": {{Kind: "because", Text: "because of node-c"}, {Kind: "affects", Text: "affects 3"}}},
		Operations: []k8sOperation{{Title: "Node node-c is being drained", Seen: true, Wait: "Waits for c-0."},
			{Title: "a rolling update of c"}, {Title: "a backup", Seen: true, Ended: 5}}}
	var out strings.Builder
	k8sCLIBoard(&out, k8sCLITarget{Label: "lab · kube"}, b, func(k3dStateObj) bool { return true }, false)
	want := `KIND  NAMESPACE  NAME  STATE   AGE  NODE  ABOUT
Pod   pxc        c-0   broken  60s  -     0/1 Pending; Writer; because of node-c

In progress:
  Node node-c is being drained. Waits for c-0.
  looks like: a rolling update of c
`
	if out.String() != want {
		t.Errorf("%s", out.String())
	}
}

// Seen live: one restart long ago kept --until ready from ever ending.
func TestK8sCLIReadyAfterRestart(t *testing.T) {
	pod := func(phase string) k3dStateObj {
		return k3dStateObj{UID: "a", Kind: "Pod", Name: "p", Tone: toneWarn, Summary: "1/1 Running",
			Props: []k3dProp{{Key: "Phase", Value: "Running", Tone: phase}, {Key: "Restarts", Value: "2", Tone: toneWarn}}}
	}
	w := &k8sCLIWatch{until: "ready", have: true, objs: map[string]k3dStateObj{"a": pod(toneOK)}}
	if !w.isReady() {
		t.Error("a ready pod that restarted is not ready")
	}
	w.objs["a"] = pod(toneWarn)
	if w.isReady() {
		t.Error("a pod that is not ready passes")
	}
}
