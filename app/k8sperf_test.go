package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// What a change costs from the message to the delta, for a lab and for a large cluster.
func TestK8sRebuildSpeed(t *testing.T) {
	k8sFastWatch(t)
	for _, n := range []int{300, 3000} {
		items := k8sBigCluster(t, n)
		f := newK8sFakeAPI(t)
		target := f.Target(fmt.Sprintf("live:%d/a", n))
		target.Connect = func(ctx context.Context) (*k8sAPI, error) { <-ctx.Done(); return nil, ctx.Err() }
		w := k8sTestWatch(t, target)
		k8sOpenPage(w)
		lists := map[k8sResource][]json.RawMessage{}
		bytes := 0
		for _, it := range items {
			g, v, ok := strings.Cut(it.APIVersion, "/")
			if !ok {
				g, v = "", g
			}
			r := k8sResource{Group: g, Version: v, Kind: it.Kind}
			lists[r] = append(lists[r], it.Raw)
			bytes += len(it.Raw)
		}
		var batch []k8sWatchMsg
		for r, raws := range lists {
			batch = append(batch, k8sWatchMsg{res: r, op: "list", raws: raws, at: time.Now()})
		}
		began := time.Now()
		w.apply(append(batch, k8sWatchMsg{op: "ready", at: time.Now()}))
		first := time.Since(began)
		_, b := k8sNow(t, w)
		if len(b.Objects) < n*9/10 { // heartbeats and the certificate copies are left out
			t.Fatalf("%d objects of %d", len(b.Objects), n)
		}
		var pod k3dRawItem
		for _, it := range items {
			if it.Kind == "Pod" {
				pod = it
			}
		}
		const turns = 30
		began = time.Now()
		for i := 0; i < turns; i++ {
			w.apply([]k8sWatchMsg{{res: k8sResource{Version: "v1", Kind: "Pod"}, op: "add", raws: []json.RawMessage{k8sTouched(pod, i+1)}, at: time.Now()}})
		}
		each := time.Since(began) / turns
		began = time.Now()
		for i := 0; i < turns; i++ {
			k8sBuildBoard(w.snapshot(time.Now()))
		}
		board := time.Since(began) / turns
		t.Logf("%d objects (%.1f MB): first board %v, a change %v, of which the board %v; %d edges", n, float64(bytes)/(1<<20),
			first.Round(time.Millisecond), each.Round(10*time.Microsecond), board.Round(10*time.Microsecond), len(b.Edges))
		// Generous: it guards against a change of order, not against a busy machine.
		if limit := 100*time.Millisecond + time.Duration(n)*500*time.Microsecond; each > limit {
			t.Errorf("%d objects: a change takes %v, more than %v", n, each, limit)
		}
		k8sStopWatchers(target.ID)
	}
}

func BenchmarkK8sKeepItem(b *testing.B) {
	raw := []byte(k8sRunningPod)
	for i := 0; i < b.N; i++ {
		k8sKeepItem(raw, "v1", "Pod")
	}
}

// k8sTestServer serves the endpoints for one source, and says what one answers.
func k8sTestServer(t *testing.T, a *App, src *k8sSource) (base string, get func(path string) string) {
	mux := http.NewServeMux()
	for p, h := range map[string]func(*App, http.ResponseWriter, *http.Request){"board": (*App).handleK8sBoard, "object": (*App).handleK8sObject,
		"entries": (*App).handleK8sEntries, "ws": (*App).handleK8sStatesWS} {
		mux.HandleFunc("/"+p, func(w http.ResponseWriter, r *http.Request) {
			r = withPrincipal(r, principal{User: User{Username: "tester"}})
			h(a, w, r.WithContext(context.WithValue(r.Context(), k8sSourceKey{}, src)))
		})
	}
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s.URL, func(path string) string {
		t.Helper()
		resp, err := http.Get(s.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Errorf("%s: %d %s", path, resp.StatusCode, b)
		}
		return string(b)
	}
}

// Nothing secret comes out anywhere: the board, a delta, an object, the journal, the files.
func TestK8sSecretsStayInside(t *testing.T) {
	k8sFastWatch(t)
	f := newK8sFakeAPI(t)
	value := base64.StdEncoding.EncodeToString([]byte(k8sTestPw + k8sTestPw))
	secret := f.Put("Secret", "db", "s", `{"type":"Opaque","data":{"root":"`+value+`"}}`)
	target := f.Target("live:1/a")
	w := k8sTestWatch(t, target)
	src := &k8sSource{ID: target.ID, Kind: "live", a: w.a, target: &target}
	base, get := k8sTestServer(t, w.a, src)
	var seen bytes.Buffer
	v := w.join("x")
	read := make(chan struct{})
	go func() {
		defer close(read)
		for b := range v.ch {
			seen.Write(b)
		}
	}()
	k8sNow(t, w)
	f.Put("Secret", "db", "new", `{"stringData":{"root":"`+k8sTestPw+`"}}`)
	f.Put("ConfigMap", "db", "conf", `{"data":{"my.cnf":"[client]\npassword=`+k8sTestPw+`","x":"1"}}`)
	f.Put("ConfigMap", "db", "conf", `{"data":{"my.cnf":"[client]\npassword=`+k8sTestPw+`2","x":"2"}}`)
	pod := f.Put("Pod", "db", "p", `{"spec":{"containers":[{"name":"c","command":["mysql","-p`+k8sTestPw+`"],"env":[{"name":"PW_PASSWORD","value":"`+k8sTestPw+`"}]}]}}`)
	f.Event("p.1", "Warning", "Unhealthy", "Pod", "db", "p", pod, "probe failed: mysqladmin -uroot -p"+k8sTestPw+" ping", 1)
	// The values change and nothing else: that is said, not what they are.
	f.Put("Secret", "db", "s", `{"type":"Opaque","data":{"root":"`+value[4:]+`"}}`)
	k8sWaitFor(t, "the lines", func() bool {
		s := k8sTestOps(w)
		return strings.Contains(s, "mod Secret/s") && strings.Contains(s, "event")
	})
	_, to := w.j.span()
	w.rebuild(nil) // the lines are written just before the board
	m, b := k8sNow(t, w)
	c, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(base, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	c.SetReadLimit(1 << 20)
	_, hello, _ := c.Read(context.Background())
	_, board, _ := c.Read(context.Background())
	if !strings.Contains(string(hello), `"type":"hello"`) || !strings.Contains(string(board), `"type":"board"`) {
		t.Errorf("the socket starts with %.100s and %.100s", hello, board)
	}
	out := map[string]string{"socket": string(board), "GET board": get("/board"), "GET entries": get("/entries?quiet=1"), "GET board then": get(fmt.Sprint("/board?at=", to))}
	for i := range m.Items {
		uid := url.QueryEscape(k8sUID(&m.Items[i]))
		out["GET object "+uid] = get("/object?uid=" + uid)
		out["GET object then "+uid] = get(fmt.Sprint("/object?uid=", uid, "&at=", to))
	}
	if s := out["GET object "+secret]; !strings.Contains(s, "***") || !strings.Contains(s, "root:") {
		t.Errorf("the Secret reads %s", s)
	}
	k8sStopWatchers("live:")
	<-read
	out["messages"], out["board"], out["events"] = seen.String(), string(mustJSON(b)), string(mustJSON(m.Events))
	for i := range m.Items {
		out["raw "+m.Items[i].Metadata.Name] = string(m.Items[i].Raw)
	}
	filepath.Walk(target.Dir, func(p string, st os.FileInfo, err error) error {
		if st.IsDir() {
			return nil
		}
		b, _ := os.ReadFile(p)
		if strings.HasSuffix(p, ".bin") {
			z, err := gzip.NewReader(bytes.NewReader(b))
			if err != nil {
				t.Fatal(err)
			}
			b, _ = io.ReadAll(z)
			if len(b) < 500 {
				t.Errorf("only %d bytes of objects", len(b))
			}
		}
		out[filepath.Base(p)] = string(b)
		return nil
	})
	if len(out) < 18 {
		t.Errorf("looked at %d places", len(out))
	}
	for where, s := range out {
		for _, leak := range []string{"hunter2", "Zx9", value[:20], value[8:28]} {
			if strings.Contains(s, leak) {
				t.Errorf("%s holds %s: %.300s", where, leak, s[max(0, strings.Index(s, leak)-100):])
			}
		}
	}
}

// The endpoints, over a cluster added by its kubeconfig and over a kept recording.
func TestK8sStatesEndpoints(t *testing.T) {
	k8sFastWatch(t)
	f := newK8sFakeAPI(t)
	f.Put("Secret", "db", "s", `{"data":{"root":"`+k8sTestPw+`"}}`)
	uid := f.Put("Pod", "default", "a", k8sRunningPod)
	target := f.Target("live:1/a")
	w := k8sTestWatch(t, target)
	k8sNow(t, w)
	live := &k8sSource{ID: target.ID, Kind: "live", a: w.a, target: &target}
	from, _ := w.j.span()
	time.Sleep(20 * time.Millisecond)
	f.Delete("Pod", "default", "a")
	k8sWaitFor(t, "the delete", func() bool { return strings.Contains(k8sTestOps(w), "del Pod/a") })
	ctx := context.Background()
	if m, err := live.Moment(ctx, from); err != nil || m.item(uid) == nil || len(k8sBuildBoard(m).Objects) != 2 {
		t.Errorf("the pod is not there where it was: %v", err)
	}
	if m, err := live.Moment(ctx, 1); err != nil || len(m.Items) != 2 {
		t.Errorf("before the recording: %v, %d objects; it is not an empty cluster", err, len(m.Items))
	}
	if m, err := live.Moment(ctx, 0); err != nil || m.item(uid) != nil {
		t.Errorf("the pod is still there: %v", err)
	}
	if it := live.Journal().itemAt(uid, from); it == nil || !strings.Contains(string(it.Raw), "Running") {
		t.Error("the pod as it was is not found")
	}
	dir := filepath.Join(t.TempDir(), "kept")
	if err := w.j.copyTo(dir, 0, 0); err != nil {
		t.Fatal(err)
	}
	j, err := k8sOpenKept(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Others are opened meanwhile: this one still answers for whoever holds it.
	for i := 0; i < 6; i++ {
		d := filepath.Join(t.TempDir(), "k")
		w.j.copyTo(d, 0, 0)
		if _, err := k8sOpenKept(d); err != nil {
			t.Fatal(err)
		}
		defer k8sCloseKept(d)
	}
	rec := &k8sSource{ID: "rec:1", Kind: "rec", a: w.a, rec: j}
	if m, err := rec.Moment(ctx, from); err != nil || len(m.Items) != 2 {
		t.Errorf("a kept recording lost its objects: %v", err)
	}
	j.close()
}
