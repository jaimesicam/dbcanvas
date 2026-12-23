package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// A read token follows the board; what it sends to change something is refused and said, and a
// revoked one no longer reads.
func TestK8sFollowReadOnly(t *testing.T) {
	a := &App{}
	dir := t.TempDir()
	t.Setenv("DB_PATH", dir+"/t.db")
	store, err := OpenStore(dir + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	a.store = store
	f := newKsFakeAPI(t)
	id, err := a.store.SaveK8sCluster(k8sCluster{Name: "c", Server: f.URL, AddedAt: nowRFC3339(), CheckedAt: nowRFC3339()}, []byte(f.kubeconfig()))
	if err != nil {
		t.Fatal(err)
	}
	c, _ := a.store.K8sCluster(id)
	t.Cleanup(func() { k8sStopWatchers(c.Src) })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.handleK8sStatesWS(w, withPrincipal(r, principal{User: User{ID: 1, Username: "reader"}, Token: &APIToken{Scope: ScopeRead}}))
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, strings.Replace(srv.URL, "http", "ws", 1)+"?src="+c.Src, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	ws.SetReadLimit(8 << 20)
	read := func(want string) map[string]any {
		for {
			_, b, err := ws.Read(ctx)
			if err != nil {
				t.Fatalf("waiting for %s: %v", want, err)
			}
			var m map[string]any
			json.Unmarshal(b, &m)
			if m["type"] == want {
				return m
			}
		}
	}
	read("board")
	for _, cmd := range []string{`{"cmd":"keep","on":true,"minutes":60}`, `{"cmd":"dbreads","on":true}`, `{"cmd":"kind","kind":"bgppeers.metallb.io","on":true}`} {
		ws.Write(ctx, websocket.MessageText, []byte(cmd))
		if m := read("refused"); m["text"] == "" || !strings.Contains(cmd, m["cmd"].(string)) {
			t.Errorf("%s: %v", cmd, m)
		}
	}
	w := k8sWatchRunning(c.Src)
	w.mu.Lock()
	kept, db, extra := w.keepUntil, w.dbOn, len(w.extra)
	w.mu.Unlock()
	if !kept.IsZero() || db || extra != 0 {
		t.Errorf("a reader changed the recorder: kept %v, databases %v, kinds %d", kept, db, extra)
	}
	ws.Write(ctx, websocket.MessageText, []byte(`{"cmd":"look","uid":"p0","view":"owners"}`))
	read("viewers")
	if !(k8sWho{a: a, p: principal{}}).mayWrite() {
		t.Error("the owner may not write")
	}
	if n := a.k8sWatchedUnseen(); n != 0 {
		t.Errorf("%d clusters keep the service up, want none", n)
	}
	w.keep(true, time.Hour)
	if a.k8sWatchedUnseen() != 1 || !a.soloKeepAlive().busy() {
		t.Error("a recording that is to go on does not keep the service up")
	}
}

func TestK8sOldEndpointsMask(t *testing.T) {
	if got := k8sMaskLog("a\n[x] connect password=hunter2 user=root\nb"); strings.Contains(got, "hunter2") || strings.Count(got, "\n") != 2 {
		t.Errorf("log: %q", got)
	}
	secret := "kind: Secret\nmetadata:\n  name: s\ndata:\n  root: aHVudGVyMg==\n"
	for name, s := range map[string]string{
		"one":     k8sMaskYAML(secret, "secret"),
		"no kind": k8sMaskYAML("metadata:\n  name: s\ndata:\n  root: aHVudGVyMg==\n", "secret"),
		"list":    k8sMaskArchiveFile("pxc/secrets.yaml", "items:\n- metadata:\n    name: s\n  data:\n    root: aHVudGVyMg==\n"),
		"several": k8sMaskYAML("kind: Pod\nmetadata:\n  name: p\n---\n"+secret, "Pod"),
		"broken":  k8sMaskArchiveFile("pxc/secrets.yaml", "items: [ {data: {root: aHVudGVyMg=="),
	} {
		if strings.Contains(s, "aHVudGVyMg") {
			t.Errorf("%s: %s", name, s)
		}
	}
	if s := k8sMaskYAML("kind: Pod\nmetadata:\n  name: p\n---\n"+secret, "Pod"); !strings.Contains(s, "name: p\n---\n") {
		t.Errorf("several documents: %s", s)
	}
}

// K3s keeps the whole object it applied in an annotation, packed. A Secret's values are in there.
func TestK8sKeepDropsPackedCopies(t *testing.T) {
	var z bytes.Buffer
	w := gzip.NewWriter(&z)
	w.Write([]byte(`{"kind":"Secret","data":{"root":"aHVudGVyMg=="},"stringData":{"root":"hunter2"}}`))
	w.Close()
	packed := base64.StdEncoding.EncodeToString(z.Bytes())
	raw := `{"apiVersion":"v1","kind":"Secret","metadata":{"name":"s","namespace":"a","annotations":{"objectset.rio.cattle.io/applied":"` + packed +
		`","example.com/copy":"` + packed + `","objectset.rio.cattle.io/hash":"abc"}},"data":{"root":"aHVudGVyMg=="}}`
	it, err := k8sKeepItem([]byte(raw), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if s := string(it.Raw); strings.Contains(s, "H4sI") || strings.Contains(s, "aHVudGVyMg") || !strings.Contains(s, `"abc"`) {
		t.Error(s)
	}
}
