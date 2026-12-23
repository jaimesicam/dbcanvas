package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// k8sLogAPI is an API server holding a fixture's objects and logs made by the test.
type k8sLogAPI struct {
	mu     sync.Mutex
	byKind map[string][]json.RawMessage
	logs   map[string][]string // "ns/pod/container[:previous]" → timestamped lines
	grown  map[string]chan string
	fail   map[string]int
	reads  []string
	srv    *httptest.Server
}

func newK8sLogAPI(t *testing.T, fixture string) *k8sLogAPI {
	f := &k8sLogAPI{byKind: map[string][]json.RawMessage{}, logs: map[string][]string{}, grown: map[string]chan string{}, fail: map[string]int{}}
	if fixture != "" {
		_, raw := k8sFixture(t, fixture)
		for _, name := range []string{"objects.json", "events.json"} {
			var l struct{ Items []json.RawMessage }
			json.Unmarshal(raw[name], &l)
			for _, it := range l.Items {
				var k struct{ Kind string }
				json.Unmarshal(it, &k)
				f.byKind[k.Kind] = append(f.byKind[k.Kind], it)
			}
		}
	}
	f.srv = httptest.NewServer(f)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *k8sLogAPI) refuse(w http.ResponseWriter, code int, msg string) {
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"message": msg})
}

func (f *k8sLogAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if strings.HasSuffix(r.URL.Path, "/log") {
		f.serveLog(w, r)
		return
	}
	if r.URL.Path == "/version" {
		w.Write([]byte("{}"))
		return
	}
	if strings.Contains(r.URL.Path, "kube-node-lease") {
		w.Write([]byte(`{"items":[{"metadata":{"name":"k3d-kpxc-s130-jaime-server-0","managedFields":[{"time":"2026-12-22T23:30:00Z"}]},"spec":{"renewTime":"2026-12-22T23:30:04.250000Z"}},
			{"metadata":{"name":"k3d-kpxc-s130-jaime-agent-0","managedFields":[{"time":"2026-12-22T23:30:00Z"}]},"spec":{"renewTime":"2026-12-22T23:30:00.400000Z"}}]}`))
		return
	}
	if q.Get("watch") != "" {
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		return
	}
	for _, res := range k8sWatched {
		if r.URL.Path == res.path() {
			f.mu.Lock()
			defer f.mu.Unlock()
			items := f.byKind[res.Kind]
			if items == nil {
				items = []json.RawMessage{}
			}
			json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]string{"resourceVersion": "1"}, "items": items})
			return
		}
	}
	if strings.HasSuffix(r.URL.Path, "/customresourcedefinitions") {
		w.Write([]byte(`{"items":[{"spec":{"group":"pxc.percona.com","names":{"plural":"perconaxtradbclusters","kind":"PerconaXtraDBCluster"},"versions":[{"name":"v1","served":true,"storage":true}]}}]}`))
		return
	}
	if strings.HasSuffix(r.URL.Path, "/perconaxtradbclusters") {
		json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]string{"resourceVersion": "1"}, "items": f.byKind["PerconaXtraDBCluster"]})
		return
	}
	f.refuse(w, 404, "the server could not find the requested resource")
}

func (f *k8sLogAPI) serveLog(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	p := strings.Split(strings.Trim(r.URL.Path, "/"), "/") // api v1 namespaces N pods P log
	key := p[3] + "/" + p[5] + "/" + q.Get("container")
	if q.Get("previous") == "true" {
		key += ":previous"
	}
	f.mu.Lock()
	f.reads = append(f.reads, r.URL.RawQuery)
	lines, ok := f.logs[key]
	grow := f.grown[key]
	code := f.fail[key]
	f.mu.Unlock()
	switch {
	case code == 400:
		f.refuse(w, 400, fmt.Sprintf(`container %q in pod %q is waiting to start: PodInitializing`, q.Get("container"), p[5]))
		return
	case !ok && q.Get("previous") == "true":
		f.refuse(w, 400, fmt.Sprintf(`previous terminated container %q in pod %q not found`, q.Get("container"), p[5]))
		return
	case !ok:
		f.refuse(w, 404, fmt.Sprintf(`pods %q not found`, p[5]))
		return
	}
	if s := q.Get("sinceTime"); s != "" {
		at, err := time.Parse(time.RFC3339, s)
		if err != nil {
			f.refuse(w, 400, "bad sinceTime")
			return
		}
		for len(lines) > 0 {
			ts, _ := time.Parse(time.RFC3339Nano, strings.SplitN(lines[0], " ", 2)[0])
			if !ts.IsZero() && !ts.Before(at) {
				break
			}
			lines = lines[1:]
		}
	}
	if n := atoiDef(q.Get("tailLines"), -1); n >= 0 && n < len(lines) {
		lines = lines[len(lines)-n:]
	}
	for _, l := range lines {
		fmt.Fprintln(w, l)
	}
	if q.Get("follow") == "true" && grow != nil {
		w.(http.Flusher).Flush()
		for {
			select {
			case l, open := <-grow:
				if !open {
					return
				}
				fmt.Fprintln(w, l)
				w.(http.Flusher).Flush()
			case <-r.Context().Done():
				return
			}
		}
	}
}

func (f *k8sLogAPI) source(t *testing.T) *k8sSource {
	t.Helper()
	a := &App{}
	id := "kc:" + strings.ReplaceAll(t.Name(), "/", "-")
	s := &k8sSource{ID: id, Kind: "kc", Label: "a cluster", a: a}
	s.target = &k8sWatchTarget{ID: id, Label: s.Label, Dir: t.TempDir(), Connect: func(context.Context) (*k8sAPI, error) {
		return &k8sAPI{base: f.srv.URL, hc: &http.Client{}}, nil
	}}
	t.Cleanup(func() { k8sStopWatchers(id) })
	return s
}

func k8sAsk(t *testing.T, s *k8sSource, params string) *k8sLogPage {
	t.Helper()
	v, err := url.ParseQuery(params)
	if err != nil {
		t.Fatal(err)
	}
	q, err := k8sParseLogQuery(v, s.Files != nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := s.Logs(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < len(p.Rows); i++ {
		if p.Rows[i].T < p.Rows[i-1].T {
			t.Fatalf("out of order at %d: %s after %s", i, p.Rows[i].ID, p.Rows[i-1].ID)
		}
	}
	return p
}

func k8sStampAt(at time.Time) string { return at.UTC().Format(time.RFC3339Nano) }

const (
	k8sTestPXC0 = "default/kpxc-pxc-0/pxc"
	k8sTestPXC1 = "default/kpxc-pxc-1/pxc"
)

func TestK8sLogsPages(t *testing.T) {
	f := newK8sLogAPI(t, "pxc-drained")
	start := time.Date(2026, 12, 22, 23, 24, 0, 0, time.UTC)
	var a, b []string
	for i := 0; i < 1000; i++ {
		at := start.Add(time.Duration(i) * 700 * time.Millisecond)
		a = append(a, k8sStampAt(at)+fmt.Sprintf(" a line %d", i))
		if i%5 == 0 {
			a = append(a, k8sStampAt(at)+fmt.Sprintf(" a twin %d", i)) // the same nanosecond
		}
		b = append(b, k8sStampAt(at.Add(300*time.Millisecond))+fmt.Sprintf(" b line %d", i))
	}
	f.logs[k8sTestPXC0], f.logs[k8sTestPXC1] = a, b
	s := f.source(t)
	src := "sources=" + url.QueryEscape(k8sTestPXC0+","+k8sTestPXC1)

	// Backwards from the newest, every line once.
	seen := map[string]bool{}
	p := k8sAsk(t, s, src+"&limit=150")
	if p.Newer == "" || p.Older == "" || len(p.Rows) > 150 || p.Rows[len(p.Rows)-1].Text != "b line 999" {
		t.Fatalf("newest page: %d rows, older %q newer %q", len(p.Rows), p.Older, p.Newer)
	}
	pages := 0
	for {
		pages++
		for _, r := range p.Rows {
			if seen[r.ID] {
				t.Fatalf("%s twice", r.ID)
			}
			seen[r.ID] = true
		}
		if p.Older == "" || pages > 60 {
			break
		}
		p = k8sAsk(t, s, src+"&limit=150&before="+p.Older)
	}
	if len(seen) != 2200 {
		t.Fatalf("backwards read %d rows of 2200 in %d pages", len(seen), pages)
	}

	// Forwards from the start: the same rows under the same ids.
	n := 0
	p = k8sAsk(t, s, src+"&limit=300&from="+fmt.Sprint(start.UnixMilli()))
	for pages = 0; pages < 60; pages++ {
		for _, r := range p.Rows {
			if !seen[r.ID] {
				t.Fatalf("%s is new", r.ID)
			}
			n++
		}
		if !p.newerSure {
			break
		}
		p = k8sAsk(t, s, src+"&limit=300&after="+p.Newer)
	}
	if n != 2200 {
		t.Fatalf("forwards read %d rows", n)
	}

	// A window, a moment, a search.
	from, to := start.Add(time.Minute).UnixMilli(), start.Add(70*time.Second).UnixMilli()
	p = k8sAsk(t, s, fmt.Sprintf("%s&from=%d&to=%d", src, from, to))
	if len(p.Rows) < 28 || p.Rows[0].T < float64(from) || p.Rows[len(p.Rows)-1].T >= float64(to+1) || p.Older == "" || p.Newer == "" {
		t.Errorf("window: %d rows", len(p.Rows))
	}
	p = k8sAsk(t, s, fmt.Sprintf("%s&limit=20&around=%d", src, from))
	before := 0
	for _, r := range p.Rows {
		if r.T < float64(from) {
			before++
		}
	}
	if before != 10 || len(p.Rows)-before < 10 {
		t.Errorf("around: %d before, %d after", before, len(p.Rows)-before)
	}
	p = k8sAsk(t, s, src+"&q=LINE+7&limit=5000")
	if len(p.Rows) != 222 {
		t.Errorf("search found %d", len(p.Rows))
	}
	p = k8sAsk(t, s, src+"&q=nowhere")
	if len(p.Rows) != 0 || p.Notes[len(p.Notes)-1].Code != "searched" {
		t.Errorf("a search without a match: %+v", p.Notes)
	}
	if p := k8sAsk(t, s, src+"&q="+url.QueryEscape("/b line 99\\d$/")); len(p.Rows) != 10 {
		t.Errorf("regular expression found %d", len(p.Rows))
	}
}

func TestK8sLogsNotes(t *testing.T) {
	f := newK8sLogAPI(t, "pxc-drained")
	now := time.Now()
	f.logs[k8sTestPXC0] = []string{k8sStampAt(now) + " still here"}
	f.logs["default/kpxc-pxc-1/logs:previous"] = []string{"unable to retrieve container logs for containerd://abc"}
	f.logs["default/kpxc-pxc-2/pxc"], f.fail["default/kpxc-pxc-2/pxc"] = nil, 400
	s := f.source(t)
	p := k8sAsk(t, s, "sources="+url.QueryEscape(strings.Join([]string{k8sTestPXC0, "default/kpxc-pxc-0/pxc:previous", "default/kpxc-pxc-1/logs:previous", "default/kpxc-pxc-2/pxc", "default/nobody-0/pxc"}, ",")))
	code := map[string]string{}
	for _, n := range p.Notes {
		code[n.Src] = n.Code
		if strings.Contains(n.Text, "—") {
			t.Errorf("dash in %q", n.Text)
		}
	}
	want := map[string]string{k8sTestPXC0: "rotated", "default/kpxc-pxc-0/pxc:previous": "no-previous", "default/kpxc-pxc-1/logs:previous": "no-previous",
		"default/kpxc-pxc-2/pxc": "waiting", "default/nobody-0/pxc": "gone"}
	for k, c := range want {
		if code[k] != c {
			t.Errorf("%s: note %q, want %q", k, code[k], c)
		}
	}
	if len(p.Rows) != 1 || p.Rows[0].Text != "still here" || p.Rows[0].UID == "" {
		t.Errorf("rows: %+v", p.Rows)
	}
	for _, bad := range []string{"default/x", "default/x/--all", "a/b/../c", "Default/x/y"} {
		if _, err := k8sParseLogSrc(bad, false); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
}

func TestK8sLogsBoardAndClocks(t *testing.T) {
	f := newK8sLogAPI(t, "pxc-drained")
	at := time.Date(2026, 12, 22, 23, 27, 11, 0, time.UTC)
	var lines []string
	for i := 0; i < 10; i++ {
		t0 := at.Add(time.Duration(i)*time.Second + 123*time.Millisecond)
		lines = append(lines, k8sStampAt(t0.Add(40*time.Millisecond))+" "+t0.Format("2006-01-02T15:04:05.000000Z")+" 0 [Note] [MY-000000] [Galera] (9f2c, 'tcp://0.0.0.0:4567') turning message relay requesting off")
	}
	f.logs[k8sTestPXC0] = lines
	s := f.source(t)
	p := k8sAsk(t, s, "events=1&changes=1&sources="+url.QueryEscape(k8sTestPXC0)+fmt.Sprintf("&from=%d&to=%d", at.Add(-5*time.Second).UnixMilli(), at.Add(20*time.Second).UnixMilli()))
	kinds := map[string]int{}
	for _, r := range p.Rows {
		kinds[r.Kind]++
		if r.Kind == "event" && r.NS != "default" && r.NS != "" {
			t.Errorf("an event of namespace %q beside a log of default", r.NS)
		}
	}
	if kinds["log"] != 10 || kinds["event"] == 0 {
		t.Errorf("rows by kind: %v", kinds)
	}
	all := k8sAsk(t, s, "events=1&scope=all&limit=5000")
	rel := k8sAsk(t, s, "events=1&scope=related&limit=5000&sources="+url.QueryEscape(k8sTestPXC0))
	if len(all.Rows) <= len(rel.Rows) || len(rel.Rows) < 12 {
		t.Errorf("all %d, related %d", len(all.Rows), len(rel.Rows))
	}
	if p.Clocks.MaxMs < 40 || p.Clocks.Text == "" {
		t.Errorf("clocks: %+v", p.Clocks)
	}
	c := k8sLeaseClocks([]byte(`{"items":[{"metadata":{"name":"n","managedFields":[{"time":"2026-12-22T23:30:00Z"}]},"spec":{"renewTime":"2026-12-22T23:30:04.250000Z"}}]}`))
	if c["n"].Ms != 3750 {
		t.Errorf("lease clock: %+v", c)
	}
	e := k8sEventClocks([]k8sEvent{{Host: "a", First: "2026-12-22T23:30:09Z", Created: "2026-12-22T23:30:04Z"}, {Host: "a", First: "2026-12-22T23:31:09Z", Created: "2026-12-22T23:31:06Z"}, {Host: "a", First: "2026-12-22T23:32:09Z", Created: "2026-12-22T23:32:04Z"}})
	if e["a"].Ms != 5000 {
		t.Errorf("event clock: %+v", e)
	}
}

func TestK8sLogLineReading(t *testing.T) {
	at := time.Date(2026, 9, 21, 23, 30, 0, 0, time.UTC)
	for _, c := range []struct{ line, level, message, field, stamp string }{
		{"2026-09-21T23:28:38.408Z\tINFO\tsetup\tRuns on\t{\"platform\": \"kubernetes\", \"version\": \"v1\"}", "info", "Runs on", "platform=kubernetes", "23:28:38.408"},
		{"2026-09-21T23:28:38.408Z\tERROR\tReconciler error\t{\"controller\": \"pxc\", \"error\": \"get pod: not found\"}", "error", "Reconciler error", "error=get pod: not found", "23:28:38.408"},
		{`{"level":"info","ts":1790033318.5,"logger":"x","msg":"Reconciling","namespace":"ns"}`, "info", "Reconciling", "namespace=ns", "23:28:38.500"},
		{`{"t":{"$date":"2026-09-21T23:19:55.123+00:00"},"s":"W","c":"REPL","id":21400,"ctx":"conn1","msg":"Not primary","attr":{"term":3,"host":{"a":1}}}`, "warn", "Not primary", `host={"a":1}`, "23:19:55.123"},
		{`{"level":"info","ts":"2026-09-21T23:19:55Z","logger":"postgres","msg":"record","logging_pod":"c-1","record":{"log_time":"x","error_severity":"FATAL","message":"role \"x\" does not exist"}}`, "error", `role "x" does not exist`, "logging_pod=c-1", "23:19:55"},
		{`{"log":"2026-09-21T23:19:55.5Z 0 [Warning] [MY-1] [Server] low\n","file":"/var/lib/mysql/mysqld-error.log"}`, "warn", "2026-09-21T23:19:55.5Z 0 [Warning] [MY-1] [Server] low", "file=/var/lib/mysql/mysqld-error.log", "23:19:55.5"},
		{`{"file":"/data/db/logs/mongod.log","log":"{\"t\":{\"$date\":\"2026-09-21T23:52:26.003+00:00\"},\"s\":\"I\",\"c\":\"NETWORK\",\"id\":1,\"ctx\":\"x\",\"msg\":\"Hello\"}\n"}`, "info", "Hello", "file=/data/db/logs/mongod.log", "23:52:26.003"},
		{`I0921 23:15:43.040262       1 controller.go:887] "Started provisioner" component="x y"`, "info", "Started provisioner", "component=x y", "23:15:43.040262"},
		{`time="2026-09-21T23:15:42Z" level=warning msg="Health \"server\"" port=80`, "warn", `Health "server"`, "port=80", "23:15:42"},
		{`{"time":"21/Sep/2026:23:19:23.272", "message": "haproxy -W"}`, "info", "haproxy -W", "", "23:19:23.272"},
		{`2026-09-21 18:23:37.547 UTC [7] LOG listening on 0.0.0.0:5432`, "info", "", "", "18:23:37.547"},
		{`2026-09-21 18:23:37.547 UTC [7] ERROR:  relation "x" does not exist`, "error", "", "", "18:23:37.547"},
		{`1:M 21 Sep 2026 23:19:23.272 # Out of memory`, "warn", "", "", "23:19:23.272"},
		{`+ exec mysqld --user=mysql`, "info", "", "", ""},
	} {
		row := &k8sLogRow{Text: c.line}
		(&k8sLogReader{now: at}).fill([]*k8sLogRow{row})
		if row.Level != c.level {
			t.Errorf("%s: level %s", c.line, row.Level)
		}
		if c.message == "" {
			if row.JSON != nil {
				t.Errorf("%s: read as structured", c.line)
			}
		} else if row.JSON == nil || row.JSON.Message != c.message {
			t.Errorf("%s: %+v", c.line, row.JSON)
		} else if c.field != "" {
			ok := false
			for _, x := range row.JSON.Fields {
				ok = ok || x.K+"="+x.V == c.field
			}
			if !ok {
				t.Errorf("%s: no field %s in %+v", c.line, c.field, row.JSON.Fields)
			}
		}
		got := ""
		if row.own != 0 {
			got = strings.TrimRight(strings.TrimRight(time.Unix(0, row.own).UTC().Format("15:04:05.000000"), "0"), ".")
		}
		if strings.TrimRight(got, "0.") != strings.TrimRight(c.stamp, "0.") {
			t.Errorf("%s: own time %q, want %q", c.line, got, c.stamp)
		}
	}
}

func TestK8sLogMasking(t *testing.T) {
	for in, bad := range map[string]string{
		`+ mysql -uroot --password=Hunter2! -e x`:                           "Hunter2",
		`{"msg":"connect","password":"Hunter2","user":"a"}`:                 "Hunter2",
		`MYSQL_ROOT_PASSWORD='Hunter2'`:                                     "Hunter2",
		`ALTER USER 'a'@'%' IDENTIFIED BY 'Hunter2'`:                        "Hunter2",
		`mongodb://root:Hunter2@db:27017/`:                                  "Hunter2",
		`Authorization: Bearer Hunter2Hunter2Hunter2`:                       "Hunter2",
		`{"log":"set \"aws_secret_access_key\": \"Hunter2\"\n","file":"x"}`: "Hunter2",
	} {
		row := &k8sLogRow{Text: in}
		(&k8sLogReader{}).fill([]*k8sLogRow{row})
		if b, _ := json.Marshal(row); strings.Contains(string(b), bad) {
			t.Errorf("%s leaks: %s", in, b)
		}
	}
	for _, s := range []string{`Access denied for user 'root'@'10.0.0.1' (using password: YES)`, `waiting for pod cluster1-pxc-2 to be ready`} {
		if k8sMaskLine(s) != s {
			t.Errorf("%q became %q", s, k8sMaskLine(s))
		}
	}
}

func k8sCaptureSource(t *testing.T, name string) *k8sSource {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	f, err := readOpArchive(b)
	if err != nil {
		t.Fatal(err)
	}
	return &k8sSource{ID: "upload:" + t.Name() + name, Kind: "upload", Label: name, path: t.Name() + name, Files: f, a: &App{}}
}

func TestK8sLogsCapture(t *testing.T) {
	s := k8sCaptureSource(t, "cluster-dump-pxc.tar.gz")
	o, err := s.LogSources(context.Background(), "", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if o.Live || !o.Capture || o.Changes || len(o.Preselected) < 5 {
		t.Errorf("offers: %d preselected, %+v", len(o.Preselected), o.Preselected)
	}
	log := "default/k3d-00-pxc-0/var/lib/mysql/mysqld-error.log"
	src := "sources=" + url.QueryEscape(log+",default/k3d-00-pxc-1/logs.txt")
	seen, pages := map[string]bool{}, 0
	read := 0
	p := k8sAsk(t, s, src+"&events=1&limit=700")
	if len(p.Untimed) != 0 || p.Newer != "" {
		t.Errorf("untimed %d, newer %q", len(p.Untimed), p.Newer)
	}
	for {
		for _, r := range p.Rows {
			if seen[r.ID] {
				t.Fatalf("%s twice", r.ID)
			}
			seen[r.ID] = true
			if r.Read != nil {
				read++
			}
			if r.Kind == "log" && r.T < 1.6e12 {
				t.Fatalf("a line at %v: %s", r.T, r.Text)
			}
		}
		if pages++; p.Older == "" || pages > 40 {
			break
		}
		p = k8sAsk(t, s, src+"&events=1&limit=700&before="+p.Older)
	}
	want := strings.Count(string(s.Files[log]), "\n") + strings.Count(string(s.Files["default/k3d-00-pxc-1/logs.txt"]), "\n")
	got := 0
	for id := range seen {
		if strings.Contains(id, "@L") {
			got++
		}
	}
	if got < want-2 || got > want+2 || read < 100 {
		t.Errorf("%d lines of %d in %d pages, %d known to Log Summary", got, want, pages, read)
	}
	p = k8sAsk(t, s, "level=error&limit=5000&sources="+url.QueryEscape(log))
	if len(p.Rows) == 0 || p.Levels["error"] != len(p.Rows) {
		t.Errorf("errors: %v of %d", p.Levels, len(p.Rows))
	}
	if p := k8sAsk(t, s, "sources=default/k3d-00-pxc-0/none.log"); p.Sources[0].State != "gone" {
		t.Errorf("a missing file: %+v", p.Sources)
	}

	inputs, _, err := s.SummaryInputs(context.Background(), &k8sLogQuery{Sources: []k8sLogSrc{{Key: log, NS: "default", Pod: "k3d-00-pxc-0", Container: "var/lib/mysql/mysqld-error.log"}}, Events: true, Scope: "ns"})
	if err != nil || len(inputs) != 2 {
		t.Fatalf("inputs %d, %v", len(inputs), err)
	}
	if b := lsBuild(inputs); b.Sources[0].Flavour != lsFlavourGalera || b.Sources[1].Records == 0 {
		t.Errorf("Log Summary reads %+v", b.Summary)
	}

	// Files without a single time are shown on their own.
	x := k8sCaptureSource(t, "cluster-dump.tar.gz")
	p = k8sAsk(t, x, "sources=demo-db/crasher-6d659c9cc7-dl26f/logs.txt,demo-db/cluster1-pxc-2/logs.txt")
	if len(p.Untimed) != 1 || p.Untimed[0].Total != 2 || len(p.Untimed[0].Rows) != 2 || p.Untimed[0].Rows[0].Text != "connecting to cluster1-pxc" || len(p.Rows) != 0 {
		t.Errorf("untimed: %+v", p.Untimed)
	}
}

// A label must stand at the line it was read from, whichever catalogue wrote it.
func TestK8sLogReadingsStandAtTheirLine(t *testing.T) {
	says := map[string]string{"Patroni: replica, following the leader": "following a leader", "Index build finished": "done building",
		"New replica set config in use": "New replica set config", "Changed sync source": "sync source"}
	for archive, src := range map[string]string{
		"cluster-dump-pxc.tar.gz":   "default/percona-xtradb-cluster-operator-6b5f75f65-p88fn/logs.txt",
		"cluster-dump-psmdb.tar.gz": "default/my-cluster-name-rs0-0/logs.txt",
		"cluster-dump-pg.tar.gz":    "default/k3d-pg-instance1-v45b-0/logs.txt",
	} {
		p := k8sAsk(t, k8sCaptureSource(t, archive), "limit=5000&sources="+src)
		n := 0
		for _, r := range p.Rows {
			if r.Read == nil {
				continue
			}
			n++
			if w := says[r.Read.Label]; w != "" && !strings.Contains(r.Text, w) {
				t.Errorf("%s: %q stands at %.200s", archive, r.Read.Label, r.Text)
			}
		}
		if n < 20 {
			t.Errorf("%s: %d known lines", archive, n)
		}
	}
}

func TestK8sLogSourcesOffered(t *testing.T) {
	f := newK8sLogAPI(t, "pxc-drained")
	s := f.source(t)
	m, err := s.Moment(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	offer := func(kind, ns, name string) *k8sLogOffers {
		it := m.find(kind, ns, name)
		if it == nil {
			t.Fatalf("no %s %s", kind, name)
		}
		o, err := s.LogSources(context.Background(), k8sUID(it), 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	o := offer("Pod", "default", "kpxc-pxc-0")
	if o.Preselected[0] != k8sTestPXC0 || o.Groups[0].Label != "kpxc-pxc" || !o.Groups[0].Related {
		t.Errorf("pod: %v, first group %s", o.Preselected, o.Groups[0].Label)
	}
	has := func(o *k8sLogOffers, part string) bool {
		return strings.Contains(strings.Join(o.Preselected, " "), part)
	}
	if !has(o, k8sTestPXC1) || !has(o, "percona-xtradb-cluster-operator") || has(o, "haproxy") {
		t.Errorf("pod: %v", o.Preselected)
	}
	if o := offer("PerconaXtraDBCluster", "default", "kpxc"); !has(o, "haproxy") || !has(o, k8sTestPXC0) || !has(o, "operator") {
		t.Errorf("cluster: %v", o.Preselected)
	}
	if o := offer("Service", "default", "kpxc-haproxy"); !has(o, "haproxy") || has(o, k8sTestPXC0) {
		t.Errorf("service: %v", o.Preselected)
	}
	if o := offer("PersistentVolumeClaim", "default", "datadir-kpxc-pxc-0"); !has(o, k8sTestPXC0) {
		t.Errorf("claim: %v", o.Preselected)
	}
	for _, g := range o.Groups {
		if g.Operator && g.Label != "percona-xtradb-cluster-operator" {
			t.Errorf("%s is called an operator", g.Label)
		}
	}
}

func TestK8sFindLogCode(t *testing.T) {
	src := "package pxc\n\nfunc (r *R) smartUpdate() error {\n\tlog.Info(\"waiting for pod to be ready\", \"pod\", name)\n\treturn errors.Wrap(err, \"failed to connect to pod\")\n}\n"
	grep := func(w string) ([]k8sCodeMatch, error) {
		var out strings.Builder
		for i, l := range strings.Split(src, "\n") {
			if strings.Contains(l, w) {
				fmt.Fprintf(&out, "./pkg/controller/pxc/upgrade.go:%d:%s\n", i+1, l)
			}
		}
		return k8sGrepMatches(out.String()), nil
	}
	read := func(string) (string, error) { return src, nil }
	for line, want := range map[string]int{
		"2026-09-21T23:28:38.408Z\tINFO\twaiting for pod to be ready\t{\"pod\": \"c-0\"}":                                                 4,
		"2026-09-21T23:28:38.408Z\tERROR\tReconciler error\t{\"error\": \"smart update: failed to connect to pod cluster1-pxc-2: dial\"}": 5,
	} {
		c, err := k8sFindLogCode(line, grep, read)
		if err != nil || !c.Found || c.Matches[0].Line != want || c.Matches[0].Func != "smartUpdate" || c.Snippet == nil {
			t.Errorf("%s: %+v %v", line, c, err)
		}
	}
	if c, _ := k8sFindLogCode("nothing like it", grep, read); c.Found || c.Note == "" {
		t.Errorf("found %+v", c)
	}
}

func TestK8sFollow(t *testing.T) {
	f := newK8sLogAPI(t, "pxc-drained")
	base := time.Now().Add(-time.Second)
	grow := make(chan string, 10)
	f.logs[k8sTestPXC0] = []string{k8sStampAt(base) + " old"}
	f.grown[k8sTestPXC0] = grow
	s := f.source(t)
	wt, err := s.a.k8sWatch(*s.target)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := wt.now(context.Background()); err != nil {
		t.Fatal(err)
	}
	q, err := k8sParseLogQuery(url.Values{"sources": {k8sTestPXC0}, "changes": {"1"}, "after": {fmt.Sprint(base.Add(-time.Millisecond).UnixNano())}}, false)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got, states := make(chan string, 100), make(chan string, 100)
	go k8sFollow(ctx, s, q, wt, 50*time.Millisecond, func(m any) error {
		msg := m.(map[string]any)
		if msg["type"] == "source" {
			states <- msg["state"].(string)
		}
		if msg["type"] == "rows" {
			for _, r := range msg["rows"].([]*k8sLogRow) {
				got <- r.Kind + " " + r.Text
			}
		}
		return nil
	})
	want := func(s string) {
		t.Helper()
		for {
			select {
			case g := <-got:
				if g == s {
					return
				}
				if strings.HasPrefix(g, "log ") {
					t.Fatalf("got %q, want %q", g, s)
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("no %q", s)
			}
		}
	}
	want("log old")
	grow <- k8sStampAt(base.Add(100*time.Millisecond)) + " new"
	want("log new")
	wt.j.add(k8sNewEntry{k8sEntry{T: time.Now().UnixMilli(), Op: jMod, UID: "x", Kind: "StatefulSet", Namespace: "default", Name: "kpxc-pxc", Changes: []k8sChange{{Key: "Ready", From: "3/3", To: "2/3"}}}, nil})
	want("change StatefulSet kpxc-pxc: Ready 3/3 → 2/3")

	// The node ends the stream; the log goes on where it was.
	f.mu.Lock()
	again := make(chan string, 10)
	f.grown[k8sTestPXC0] = again
	f.logs[k8sTestPXC0] = append(f.logs[k8sTestPXC0], k8sStampAt(base.Add(100*time.Millisecond))+" new", k8sStampAt(base.Add(200*time.Millisecond))+" after")
	f.mu.Unlock()
	close(grow)
	want("log after")

	// The container ends and starts again: its log goes on with the new run's lines.
	status := func(id, state string) {
		m, _, _ := wt.now(ctx)
		var doc map[string]any
		json.Unmarshal(m.find("Pod", "default", "kpxc-pxc-0").Raw, &doc)
		doc["metadata"].(map[string]any)["resourceVersion"] = id
		for _, c := range doc["status"].(map[string]any)["containerStatuses"].([]any) {
			if c := c.(map[string]any); c["name"] == "pxc" {
				c["containerID"] = "containerd://" + id
				c["state"] = map[string]any{state: map[string]any{"startedAt": k8sStampAt(base), "reason": "Error", "exitCode": 1}}
			}
		}
		raw, _ := json.Marshal(doc)
		wt.send(ctx, k8sWatchMsg{res: k8sResource{"", "v1", "pods", "Pod"}, op: "add", raws: []json.RawMessage{raw}, at: time.Now()})
	}
	state := func(s string) {
		t.Helper()
		for {
			select {
			case g := <-states:
				if g == s {
					return
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("never %s", s)
			}
		}
	}
	f.mu.Lock()
	delete(f.grown, k8sTestPXC0)
	f.mu.Unlock()
	status("one", "running")
	close(again)
	time.Sleep(500 * time.Millisecond)
	status("one", "terminated")
	state("ended")
	f.mu.Lock()
	f.logs[k8sTestPXC0] = []string{k8sStampAt(base.Add(5*time.Second)) + " second life"}
	f.mu.Unlock()
	status("two", "running")
	want("log second life")
}

func TestK8sEventsGrouped(t *testing.T) {
	m, _ := k8sFixture(t, "pxc-coming-up")
	a := k8sGroupEvents(m, nil, k8sEventAsk{})
	if a.Startup == 0 {
		t.Errorf("startup %d", a.Startup)
	}
	for _, g := range a.Groups {
		if g.Reason == "Unhealthy" && !g.Startup {
			t.Errorf("%s %s counts as a warning", g.Reason, g.Name)
		}
		sum := 0
		for _, n := range g.Buckets {
			sum += n
		}
		if sum != g.Count {
			t.Errorf("%s: the bar holds %d of %d", g.Key, sum, g.Count)
		}
	}
	if a.StartupNote == "" || len(a.Creation) == 0 {
		t.Errorf("%q, %d windows, %d warnings", a.StartupNote, len(a.Creation), a.Warnings)
	}
	for _, o := range m.objects() {
		for _, e := range o.Events {
			if strings.Contains(e.Message, "probe failed") {
				t.Errorf("%s %s shows a probe failure of its start as a warning", o.Kind, o.Name)
			}
		}
	}

	// A probe failure of the start is one in a recording too, after the board has forgotten it.
	var seen []k8sEntry
	for _, e := range m.Events {
		seen = append(seen, k8sEntry{Op: jEvent, T: k8sParseTime(e.Last).UnixMilli(), Event: &e})
	}
	held := m.Events
	m.Events = nil
	if b := k8sGroupEvents(m, seen, k8sEventAsk{}); b.Startup != a.Startup || b.Warnings != a.Warnings || len(b.Groups) != len(a.Groups) || b.From != a.From {
		t.Errorf("from the recording: %d of the start, %d warnings; from the board %d and %d", b.Startup, b.Warnings, a.Startup, a.Warnings)
	}
	m.Events = held

	// A pod that never becomes ready is no start.
	m, _ = k8sFixture(t, "pxc-drained")
	a = k8sGroupEvents(m, nil, k8sEventAsk{NS: map[string]bool{"broken": true}})
	probe := false
	for _, g := range a.Groups {
		if g.Name == "probe-fails" && g.Reason == "Unhealthy" {
			probe = !g.Startup && g.Count == 25 && g.Spread
		}
		if g.NS != "broken" {
			t.Errorf("an event of %s", g.NS)
		}
	}
	if !probe || a.Groups[0].Type != "Warning" {
		t.Errorf("probe-fails is not a warning of 25")
	}

	// With a recording each repeat has its own time.
	e := k8sEvent{UID: "e", Type: "Warning", Reason: "BackOff", Kind: "Pod", Namespace: "n", Name: "p", First: "2026-12-22T10:00:00Z", Last: "2026-12-22T10:00:00Z", Count: 1}
	later := e
	later.Last, later.Count = "2026-12-22T10:09:00Z", 4
	a = k8sGroupEvents(&k8sMoment{At: time.Now(), Events: []k8sEvent{later}}, []k8sEntry{{Op: jEvent, Event: &e}, {Op: jEvent, Event: &later}}, k8sEventAsk{Buckets: 10})
	if g := a.Groups[0]; g.Count != 4 || g.Spread || g.Buckets[0] != 1 || g.Buckets[9] != 3 {
		t.Errorf("recorded repeats: %+v", g)
	}
}

func TestK8sLogEndpoints(t *testing.T) {
	app, cookie := ftdcAuthed(t)
	b, err := os.ReadFile("testdata/cluster-dump-pxc.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DB_PATH", t.TempDir()+"/x.db")
	d, err := app.keepK8sUpload("a dump", b)
	if err != nil {
		t.Fatal(err)
	}
	src := fmt.Sprintf("?src=dump:%d", d.ID)
	log := "default/k3d-00-pxc-0/var/lib/mysql/mysqld-error.log"
	call := func(h http.HandlerFunc, method, q, body string) (int, string) {
		t.Helper()
		r := httptest.NewRequest(method, "/api/k8sstates/x"+src+q, strings.NewReader(body))
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		h(w, r)
		return w.Code, w.Body.String()
	}
	for name, c := range map[string]struct {
		h      http.HandlerFunc
		m, q   string
		body   string
		code   int
		expect []string
	}{
		"stream": {app.handleK8sStream, "GET", "&events=1&limit=50&sources=" + url.QueryEscape(log), "", 200,
			[]string{`"rows":[`, `"older":"`, `"clocks":{`, `"sources":[{"src":`, `"levels":{`, `"notes":[`}},
		"no such level": {app.handleK8sStream, "GET", "&level=loud", "", 400, []string{"level is"}},
		"bad pattern":   {app.handleK8sStream, "GET", "&q=/(/", "", 400, []string{"regular expression"}},
		"sources":       {app.handleK8sLogSources, "GET", "", "", 200, []string{`"capture":true`, `"preselected":["`}},
		"events":        {app.handleK8sEvents, "GET", "&ns=default", "", 200, []string{`"groups":[{"key":`, `"buckets":[`, `"note":"The capture`}},
		"download":      {app.handleK8sStreamDownload, "GET", "&sources=" + url.QueryEscape(log), "", 200, []string{"# source " + log, " " + log + " WARN "}},
		"follow":        {app.handleK8sStreamWS, "GET", "&sources=" + url.QueryEscape(log), "", 400, []string{"only a running cluster"}},
		"code":          {app.handleK8sLogCode, "GET", "&text=hello+there", "", 200, []string{`"found":false`, `"debuggable":false`, `"note":"`}},
		"log summary":   {app.handleK8sToLogSummary, "POST", "", `{"sources":["` + log + `"],"events":true}`, 200, []string{`"link":"#diagnose/logs?bundle=log-`, `"sources":2`}},
		"nothing":       {app.handleK8sToLogSummary, "POST", "", `{"sources":[]}`, 409, []string{"nothing"}},
	} {
		if code, body := call(c.h, c.m, c.q, c.body); code != c.code {
			t.Errorf("%s: %d %.200s", name, code, body)
		} else {
			for _, e := range c.expect {
				if !strings.Contains(body, e) {
					t.Errorf("%s: no %s in %.300s", name, e, body)
				}
			}
		}
	}
}

// A download is every line, over as many pages as it takes.
func TestK8sStreamDownload(t *testing.T) {
	f := newK8sLogAPI(t, "pxc-drained")
	start := time.Date(2026, 12, 22, 23, 24, 0, 0, time.UTC)
	for i := 0; i < 12000; i++ {
		f.logs[k8sTestPXC0] = append(f.logs[k8sTestPXC0], k8sStampAt(start.Add(time.Duration(i)*time.Millisecond))+fmt.Sprintf(" line %d", i))
	}
	s := f.source(t)
	w := httptest.NewRecorder()
	q, _ := k8sParseLogQuery(url.Values{"sources": {k8sTestPXC0}}, false)
	k8sWriteDownload(context.Background(), w, s, q)
	if n := strings.Count(w.Body.String(), "\n2026-12-22T23:24"); n != 12000 {
		t.Errorf("the download holds %d lines", n)
	}
	if !strings.HasPrefix(w.Body.String(), "# a cluster\n# source "+k8sTestPXC0) {
		t.Errorf("it begins %.80q", w.Body.String())
	}
}

// A cluster added by its kubeconfig, read and followed over HTTP.
func TestK8sStreamOverHTTP(t *testing.T) {
	f := newK8sLogAPI(t, "pxc-drained")
	f.logs[k8sTestPXC0] = []string{k8sStampAt(time.Now()) + " hello --password=Hunter2"}
	app, cookie := ftdcAuthed(t)
	t.Setenv("DB_PATH", t.TempDir()+"/x.db")
	conf := `{"current-context":"c","contexts":[{"name":"c","context":{"cluster":"c","user":"u"}}],"clusters":[{"name":"c","cluster":{"server":"` + f.srv.URL + `"}}],"users":[{"name":"u","user":{"token":"x"}}]}`
	id, err := app.store.SaveK8sCluster(k8sCluster{Name: "far", Server: f.srv.URL}, []byte(conf))
	if err != nil {
		t.Fatal(err)
	}
	src := fmt.Sprintf("kc:%d", id)
	t.Cleanup(func() { k8sStopWatchers(src) })
	srv := httptest.NewServer(http.HandlerFunc(app.handleK8sStreamWS))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/?src="+src+"&sources="+url.QueryEscape(k8sTestPXC0),
		&websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {cookie.String()}}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	c.SetReadLimit(1 << 20)
	for first := true; ; first = false {
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if first && !strings.Contains(string(b), `"hello"`) {
			t.Errorf("the first message is %s", b)
		}
		if strings.Contains(string(b), "Hunter2") {
			t.Fatalf("a password went out: %s", b)
		}
		if strings.Contains(string(b), `"text":"hello --password=***"`) {
			return
		}
	}
}
