package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// k8sFakeAPI is an API server for tests: lists and watches over TLS and HTTP/2, with the ways a
// real one misbehaves as fields. Put, Delete and Event change the cluster in it.
//
//	f := newK8sFakeAPI(t)
//	f.Put("Pod", "default", "a", `{"status":{"phase":"Running"}}`)
//	api, _ := newK8sAPI(f.Kubeconfig(), "", "", nil)
type k8sFakeAPI struct {
	t    testing.TB
	addr string
	srv  *httptest.Server
	conf []byte
	net  *k8sFakeNet

	mu      sync.Mutex
	rv      int
	kinds   []k8sResource
	objects map[string]map[string]any // "Pod.|ns/name" → object
	log     []k8sFakeChange
	changed chan struct{} // closed and replaced at every change
	down    chan struct{} // closed when the server goes away
	oldest  int           // a watch from before this version is refused

	StreamFor  time.Duration            // a watch ends after this long; 0: when the client asks
	Bookmarks  time.Duration            // how often; 0: none
	ErrorEvent bool                     // too old is said as an ERROR event and not as 410
	Refuse     map[string]int           // plural → the status its lists and watches get
	Slow       map[string]time.Duration // plural → how long its list takes
	Lists      map[string]int           // plural → how often it was listed
	Watches    map[string]int           // plural → how many are open now
	Schemas    int                      // how often the full definitions were read
}

type k8sFakeChange struct {
	rv   int
	kind string
	typ  string
	obj  map[string]any
}

func newK8sFakeAPI(t testing.TB) *k8sFakeAPI {
	f := &k8sFakeAPI{t: t, rv: 1000, objects: map[string]map[string]any{}, changed: make(chan struct{}), Bookmarks: 50 * time.Millisecond,
		Refuse: map[string]int{}, Slow: map[string]time.Duration{}, Lists: map[string]int{}, Watches: map[string]int{},
		kinds: append([]k8sResource(nil), k8sWatched...)}
	f.Start()
	f.conf = []byte(fmt.Sprintf(`apiVersion: v1
kind: Config
current-context: c
contexts: [{name: c, context: {cluster: c, user: u}}]
clusters: [{name: c, cluster: {server: "https://%s", certificate-authority-data: %s}}]
users: [{name: u, user: {token: fake-token}}]
`, f.addr, base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.srv.Certificate().Raw}))))
	t.Cleanup(f.Stop)
	return f
}

func (f *k8sFakeAPI) Kubeconfig() []byte { return f.conf }

// Start brings the server up, at the address it had before.
func (f *k8sFakeAPI) Start() {
	addr := f.addr
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	var l net.Listener
	var err error
	for i := 0; i < 100; i++ {
		if l, err = net.Listen("tcp", addr); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		f.t.Fatal(err)
	}
	f.addr = l.Addr().String()
	f.net = &k8sFakeNet{Listener: l, thaw: make(chan struct{})}
	close(f.net.thaw)
	f.mu.Lock()
	f.down = make(chan struct{})
	f.mu.Unlock()
	f.srv = httptest.NewUnstartedServer(http.HandlerFunc(f.serve))
	f.srv.Listener.Close()
	f.srv.Listener = f.net
	f.srv.EnableHTTP2 = true
	f.srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	f.srv.StartTLS()
}

// Stop takes the server away: every stream breaks and nothing answers.
func (f *k8sFakeAPI) Stop() {
	if f.srv == nil {
		return
	}
	f.mu.Lock()
	close(f.down)
	f.mu.Unlock()
	f.net.Freeze(false)
	f.srv.CloseClientConnections()
	f.srv.Close()
	f.srv = nil
}

// Freeze stops every byte in both directions with the connections left open: a paused node.
func (f *k8sFakeAPI) Freeze(on bool) { f.net.Freeze(on) }

// Compact forgets the past: watches from before now are refused as too old.
func (f *k8sFakeAPI) Compact() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rv++
	f.oldest = f.rv
	f.log = nil
}

// EndStreams ends every watch that is open.
func (f *k8sFakeAPI) EndStreams() {
	f.mu.Lock()
	defer f.mu.Unlock()
	close(f.down)
	f.down = make(chan struct{})
}

func (f *k8sFakeAPI) set(do func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	do()
}

// AddCRD makes the server serve a custom resource from now on.
func (f *k8sFakeAPI) AddCRD(group, version, plural, kind string) {
	f.set(func() { f.kinds = append(f.kinds, k8sResource{group, version, plural, kind}); f.rv++ })
}

// DropCRD takes a custom resource and its objects away.
func (f *k8sFakeAPI) DropCRD(kind string) {
	f.set(func() {
		for i, r := range f.kinds {
			if r.Kind == kind {
				f.kinds = append(f.kinds[:i:i], f.kinds[i+1:]...)
				break
			}
		}
		for k := range f.objects {
			if strings.HasPrefix(k, kind+".") {
				delete(f.objects, k)
			}
		}
		f.rv++
	})
	f.EndStreams()
}

func (f *k8sFakeAPI) resource(kind string) (k8sResource, bool) {
	for _, r := range f.kinds {
		if r.Kind == kind {
			return r, true
		}
	}
	return k8sResource{}, false
}

// Put creates or replaces an object. body is merged over a skeleton with a name and a uid
// ("<kind>-<name>-<n>", new for an object made again after a delete).
func (f *k8sFakeAPI) Put(kind, ns, name, body string) string {
	var doc map[string]any
	if body == "" {
		body = "{}"
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		f.t.Fatalf("%s: %v", body, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.resource(kind)
	if !ok {
		f.t.Fatalf("the fake does not serve %s", kind)
	}
	key := kind + "." + r.Group + "|" + ns + "/" + name
	f.rv++
	meta, _ := doc["metadata"].(map[string]any)
	if meta == nil {
		meta = map[string]any{}
	}
	typ, uid := "ADDED", fmt.Sprintf("%s-%s-%d", strings.ToLower(kind), name, f.rv)
	if was := f.objects[key]; was != nil {
		typ, uid = "MODIFIED", was["metadata"].(map[string]any)["uid"].(string)
	} else if u, ok := meta["uid"].(string); ok {
		uid = u
	}
	meta["name"], meta["uid"], meta["resourceVersion"] = name, uid, strconv.Itoa(f.rv)
	if ns != "" {
		meta["namespace"] = ns
	}
	if meta["creationTimestamp"] == nil {
		meta["creationTimestamp"] = "2026-12-23T08:00:00Z"
	}
	doc["metadata"], doc["kind"], doc["apiVersion"] = meta, kind, r.apiVersion()
	f.objects[key] = doc
	f.tell(key, typ, doc)
	return uid
}

func (f *k8sFakeAPI) tell(key, typ string, doc map[string]any) {
	f.log = append(f.log, k8sFakeChange{f.rv, key[:strings.Index(key, "|")], typ, doc})
	close(f.changed)
	f.changed = make(chan struct{})
}

func (f *k8sFakeAPI) Delete(kind, ns, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, _ := f.resource(kind)
	key := kind + "." + r.Group + "|" + ns + "/" + name
	was := f.objects[key]
	if was == nil {
		f.t.Fatalf("there is no %s", key)
	}
	delete(f.objects, key)
	f.rv++
	doc := map[string]any{}
	for k, v := range was {
		doc[k] = v
	}
	meta := map[string]any{}
	for k, v := range was["metadata"].(map[string]any) {
		meta[k] = v
	}
	meta["resourceVersion"] = strconv.Itoa(f.rv)
	doc["metadata"] = meta
	f.tell(key, "DELETED", doc)
}

// Event writes a Kubernetes event about an object. The same name again counts it up.
func (f *k8sFakeAPI) Event(name, typ, reason, kind, ns, obj, uid, message string, count int) {
	now := time.Now().UTC().Format(time.RFC3339)
	f.Put("Event", ns, name, string(mustJSON(map[string]any{"type": typ, "reason": reason, "message": message, "count": count, "firstTimestamp": now, "lastTimestamp": now,
		"involvedObject": map[string]any{"kind": kind, "namespace": ns, "name": obj, "uid": uid}, "source": map[string]any{"component": "kubelet"}})))
}

func (f *k8sFakeAPI) items(key string) []any {
	keys := []string{}
	for k := range f.objects {
		if strings.HasPrefix(k, key+"|") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	out := []any{}
	for _, k := range keys {
		out = append(out, f.objects[k])
	}
	return out
}

func (f *k8sFakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	refuse := func(code int, msg string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		w.Write(mustJSON(map[string]any{"kind": "Status", "status": "Failure", "message": msg, "code": code}))
	}
	if r.Header.Get("Authorization") != "Bearer fake-token" {
		refuse(401, "Unauthorized")
		return
	}
	if r.URL.Path == "/version" {
		w.Write([]byte(`{"gitVersion":"v1.31.0"}`))
		return
	}
	if strings.HasSuffix(r.URL.Path, "/customresourcedefinitions") {
		f.definitions(w, r)
		return
	}
	f.mu.Lock()
	var res k8sResource
	for _, x := range f.kinds {
		if x.path() == r.URL.Path {
			res = x
		}
	}
	code, slow, watch := f.Refuse[res.Plural], f.Slow[res.Plural], r.URL.Query().Get("watch") == "1"
	f.mu.Unlock()
	switch {
	case res.Kind == "":
		refuse(404, "the server could not find the requested resource")
	case code != 0:
		refuse(code, res.Plural+" is refused")
	case watch:
		f.watch(w, r, res, refuse)
	default:
		time.Sleep(slow)
		f.mu.Lock()
		f.Lists[res.Plural]++
		items := []any{}
		for _, o := range f.items(res.kindKey()) { // a list's items carry no kind of their own
			c := map[string]any{}
			for k, v := range o.(map[string]any) {
				if k != "kind" && k != "apiVersion" {
					c[k] = v
				}
			}
			items = append(items, c)
		}
		b := mustJSON(map[string]any{"kind": res.Kind + "List", "apiVersion": res.apiVersion(), "metadata": map[string]any{"resourceVersion": strconv.Itoa(f.rv)}, "items": items})
		f.mu.Unlock()
		w.Write(b)
	}
}

func (f *k8sFakeAPI) definitions(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c := f.Refuse["customresourcedefinitions"]; c != 0 {
		w.WriteHeader(c)
		return
	}
	names := strings.Contains(r.Header.Get("Accept"), "PartialObjectMetadataList")
	if !names {
		f.Schemas++
	}
	w.Write(mustJSON(map[string]any{"items": f.crds(names)}))
}

// crds are the definitions, or only their names. Called with mu held.
func (f *k8sFakeAPI) crds(names bool) []any {
	items := []any{}
	for _, x := range f.kinds {
		if k8sBuiltinGroup(x.Group) {
			continue
		}
		it := map[string]any{"metadata": map[string]any{"name": x.Plural + "." + x.Group, "resourceVersion": "1"}}
		if !names {
			it["spec"] = map[string]any{"group": x.Group, "names": map[string]any{"plural": x.Plural, "kind": x.Kind},
				"versions": []any{map[string]any{"name": x.Version, "served": true, "storage": true}}}
		}
		items = append(items, it)
	}
	return items
}

func (f *k8sFakeAPI) watch(w http.ResponseWriter, r *http.Request, res k8sResource, refuse func(int, string)) {
	from, _ := strconv.Atoi(r.URL.Query().Get("resourceVersion"))
	f.mu.Lock()
	down := f.down
	old, asEvent, life, marks := from < f.oldest, f.ErrorEvent, f.StreamFor, f.Bookmarks
	if !old {
		f.Watches[res.Plural]++
	}
	f.mu.Unlock()
	send := func(typ string, obj any) {
		w.Write(append(mustJSON(map[string]any{"type": typ, "object": obj}), '\n'))
		w.(http.Flusher).Flush()
	}
	if old {
		if asEvent {
			send("ERROR", map[string]any{"kind": "Status", "code": 410, "reason": "Expired", "message": "too old resource version"})
		} else {
			refuse(410, "too old resource version")
		}
		return
	}
	defer f.set(func() { f.Watches[res.Plural]-- })
	w.WriteHeader(200)
	w.(http.Flusher).Flush()
	var end <-chan time.Time
	if life > 0 {
		end = time.After(life)
	}
	var mark <-chan time.Time
	if marks > 0 {
		t := time.NewTicker(marks)
		defer t.Stop()
		mark = t.C
	}
	for {
		f.mu.Lock()
		var todo []k8sFakeChange
		for _, c := range f.log {
			if c.rv > from && c.kind == res.kindKey() {
				todo = append(todo, c)
			}
		}
		now, changed := f.rv, f.changed
		f.mu.Unlock()
		for _, c := range todo {
			send(c.typ, c.obj)
		}
		from = now
		select {
		case <-changed:
		case <-mark:
			send("BOOKMARK", map[string]any{"kind": res.Kind, "metadata": map[string]any{"resourceVersion": strconv.Itoa(now)}})
		case <-end:
			return
		case <-down:
			return
		case <-r.Context().Done():
			return
		}
	}
}

// Kubectl answers `kubectl get a,b -A -o json` from the same cluster.
func (f *k8sFakeAPI) Kubectl(ctx context.Context, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	items := []any{}
	if args[1] == "customresourcedefinitions" {
		return string(mustJSON(map[string]any{"items": f.crds(false)})), nil
	}
	for _, name := range strings.Split(args[1], ",") {
		plural, _, _ := strings.Cut(name, ".")
		found := false
		for _, r := range f.kinds {
			if r.Plural == plural {
				found = true
				if f.Refuse[plural] == 0 {
					items = append(items, f.items(r.kindKey())...)
				}
			}
		}
		if !found {
			return "", fmt.Errorf("kubectl %s: error: the server doesn't have a resource type %q", strings.Join(args, " "), plural)
		}
	}
	b := string(mustJSON(map[string]any{"kind": "List", "apiVersion": "v1", "items": items}))
	if f.Refuse["kubectl"] != 0 {
		// What a failed kubectl says holds what it had read.
		return b, errors.New("kubectl get: Error from server (Forbidden): secrets is forbidden\n" + b)
	}
	return b, nil
}

// Target is a cluster to watch, recorded in a folder of the test's own.
func (f *k8sFakeAPI) Target(id string) k8sWatchTarget {
	return k8sWatchTarget{ID: id, Label: "Test cluster", Dir: f.t.TempDir() + "/rec",
		Connect: func(context.Context) (*k8sAPI, error) { return newK8sAPI(f.conf, "", "", nil) }}
}

// k8sFakeNet is a listener whose connections can be frozen.
type k8sFakeNet struct {
	net.Listener
	mu   sync.Mutex
	thaw chan struct{} // closed while the bytes flow
}

func (n *k8sFakeNet) Freeze(on bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	select {
	case <-n.thaw:
		if on {
			n.thaw = make(chan struct{})
		}
	default:
		if !on {
			close(n.thaw)
		}
	}
}

func (n *k8sFakeNet) wait() {
	n.mu.Lock()
	c := n.thaw
	n.mu.Unlock()
	<-c
}

func (n *k8sFakeNet) Accept() (net.Conn, error) {
	c, err := n.Listener.Accept()
	return &k8sFakeConn{c, n}, err
}

type k8sFakeConn struct {
	net.Conn
	n *k8sFakeNet
}

func (c *k8sFakeConn) Read(b []byte) (int, error) {
	k, err := c.Conn.Read(b)
	c.n.wait()
	return k, err
}

func (c *k8sFakeConn) Write(b []byte) (int, error) { c.n.wait(); return c.Conn.Write(b) }

// k8sFastWatch makes the watcher's waits short for one test.
func k8sFastWatch(t testing.TB) {
	type v struct {
		p   *time.Duration
		was time.Duration
	}
	var all []v
	for p, d := range map[*time.Duration]time.Duration{&k8sBatch: 10 * time.Millisecond, &k8sHouseEvery: 50 * time.Millisecond, &k8sGapAfter: 300 * time.Millisecond,
		&k8sDiscoverEvery: 150 * time.Millisecond, &k8sRetryStep: 40 * time.Millisecond, &k8sKindRetry: 150 * time.Millisecond, &k8sProbeEvery: 400 * time.Millisecond,
		&k8sSampleEvery: 100 * time.Millisecond, &k8sMetricEvery: 100 * time.Millisecond, &k8sPingAfter: 300 * time.Millisecond, &k8sPingWait: 300 * time.Millisecond} {
		all = append(all, v{p, *p})
		*p = d
	}
	t.Cleanup(func() {
		k8sStopWatchers("")
		for _, x := range all {
			*x.p = x.was
		}
	})
}

// k8sWaitFor polls until ok or fails the test.
func k8sWaitFor(t testing.TB, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("waited too long: %s", what)
}
