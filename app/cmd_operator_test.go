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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// The operator commands end to end over the control socket, against the App's own kept things and a
// session that speaks the socket's protocol as docs/API_REFERENCE.md has it.

type cliOpd struct {
	mu      sync.Mutex
	src     string
	calls   []string // what the socket was told, and the POSTs
	state   map[string]any
	passes  []*opdPass // sent once the level is trace
	stop    *opdStop
	polls   int
	recipes string
	real    bool // the App answers everything itself
	a       *App
}

func (k *cliOpd) told(s string) { k.mu.Lock(); k.calls = append(k.calls, s); k.mu.Unlock() }
func (k *cliOpd) said() string  { k.mu.Lock(); defer k.mu.Unlock(); return strings.Join(k.calls, "\n") }

func (k *cliOpd) ws(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx := context.Background()
	send := func(v any) { b, _ := json.Marshal(v); c.Write(ctx, websocket.MessageText, b) }
	state := func() { k.mu.Lock(); s := k.state; k.mu.Unlock(); send(map[string]any{"type": "state", "state": s}) }
	state()
	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			k.told("closed")
			return
		}
		var m map[string]any
		json.Unmarshal(b, &m)
		id, cmd := m["id"], m["cmd"].(string)
		delete(m, "id")
		delete(m, "cmd")
		args, _ := json.Marshal(m)
		k.told(strings.TrimSuffix(cmd+" "+string(args), " {}"))
		k.mu.Lock()
		n := map[string]any{}
		for a, b := range k.state {
			n[a] = b
		}
		var data any
		switch cmd {
		case "level":
			n["level"], n["status"] = m["level"], map[bool]string{true: "watching", false: "running"}[m["level"] == "watch"]
		case "stop":
			data = k.stop
		}
		k.state = n
		passes, stop := k.passes, k.stop
		k.mu.Unlock()
		send(map[string]any{"type": "reply", "id": id, "ok": true, "data": data})
		state()
		if cmd == "level" && m["level"] != "watch" {
			if stop != nil {
				send(map[string]any{"type": "stop", "stop": stop})
			}
			for _, p := range passes {
				send(map[string]any{"type": "pass", "pass": opdKeepLight(p)})
			}
		}
	}
}

func cliOpdService(t *testing.T) *cliOpd {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("DBCANVAS_DATA", dir)
	poll := opdCLIPoll
	opdCLIPoll = 10 * time.Millisecond
	t.Cleanup(func() { opdCLIPoll = poll })
	a, src := opdKeepApp(t)
	a.docker = NewDocker(filepath.Join(dir, "no-docker.sock"))
	k := &cliOpd{a: a, src: src, state: map[string]any{"status": "watching", "level": "watch", "canStep": true, "driver": "v1", "groups": map[string]bool{"api": true, "reads": false},
		"viewers": []any{map[string]any{"id": "v1", "name": "dbcanvas operator", "you": true}}, "trace": map[string]any{"pausedUs": 3100, "sharePct": 0.12}}}
	now := time.Now().Add(-time.Minute).UnixMilli()
	quiet := opdKeepPassOf("p1", now)
	quiet.Class, quiet.Did, quiet.Writes = "quiet", "No change", 0
	running := opdKeepPassOf("p2", now+1000)
	running.DurMs = -1
	k.passes = []*opdPass{quiet, running, opdKeepPassOf("p2", now+1000), opdKeepPassOf("p3", now+2000)}
	a.opdKeepPass(src, k.passes[2], false)
	k.recipes = `{"recipes":[{"id":"why-restart","question":"Why did the operator restart my pods?","level":"trace","trigger":{"action":"config","says":"changes max_connections"},"expect":["one write whose diff names the field"],"unusual":["no write at all"]},
	 {"id":"stuck","question":"Why is it stuck?","level":"watch + snapshot"},{"id":"backup","question":"The backup stays in Starting","level":"step"},{"id":"later","question":"x","why":"needs 1.21"}]}`

	mux := http.NewServeMux()
	a.registerRoutes(mux)
	snap := opdSnapshot{ID: "s1", At: now, Total: 175, PausedUS: 48000, Verdict: "The cluster worker has waited 41 s for MySQL.",
		Groups: []opdGoGroup{{Label: "Workers", Total: 1, Rows: []opdGo{{ID: 412, Name: "pxc worker", Object: "default/odpxc", Count: 1, SinceMs: 41000, Wait: opdWait{Kind: "io", Text: "MySQL on odpxc-pxc-0"}}}}}}
	answers := map[string]func(w http.ResponseWriter, r *http.Request){
		"targets": func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"targets":[{"src":%q,"stackId":1,"stackName":"od-pxc","label":"odpxc-1","operator":"pxc","operatorVer":"1.20.0","level":"step","attached":true},
			 {"src":"live:9/x","stackId":9,"stackName":"other","label":"cn","operator":"cnpg","level":"watch","why":"no debug build of this operator"}]}`, src)
		},
		"passes": func(w http.ResponseWriter, r *http.Request) {
			k.told("passes " + r.URL.RawQuery)
			writeJSON(w, 200, map[string]any{"passes": []*opdPass{opdKeepLight(k.passes[2]), opdKeepLight(quiet)}, "errors": []any{map[string]any{"message": "dial tcp: i/o timeout", "count": 4}}, "loops": []any{}})
		},
		"pass": func(w http.ResponseWriter, r *http.Request) {
			for _, p := range k.passes {
				if p.ID == r.URL.Query().Get("id") && p.DurMs > 0 {
					writeJSON(w, 200, opdMaskPass(p))
					return
				}
			}
			http.NotFound(w, r)
		},
		"snapshot": func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, snap) },
		"recipes": func(w http.ResponseWriter, r *http.Request) {
			if q := r.URL.Query(); q.Get("id") != "" {
				k.told("verdict " + q.Get("id") + " since " + q.Get("since"))
				io.WriteString(w, `{"verdict":{"tone":"warn","says":"It restarted them for a configuration change.","rows":[{"tone":"ok","text":"the diff names configuration-hash","pass":"p2"}]}}`)
				return
			}
			io.WriteString(w, k.recipes)
		},
		"do": func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, `{"actions":[{"id":"size","label":"Change the size","says":"scales the database","fields":[{"name":"size","now":3}]},{"id":"force","label":"Force"}]}`)
		},
		"do/preview": func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, `{"kubectl":["kubectl patch pxc odpxc"],"says":"The size goes from 3 to 5."}`)
		},
		"do/run": func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"says":"The size is 5."}`) },
		"recipes/run": func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, `{"ok":true,"did":"max_connections is 500.","at":1000}`)
		},
		"unmake": func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{}`) },
		"make": func(w http.ResponseWriter, r *http.Request) {
			if k.polls++; k.polls < 4 {
				io.WriteString(w, `{"state":"release","making":true,"status":"running","phase":"Build it with debug information","pct":15,"says":["a","b"]}`)
				return
			}
			io.WriteString(w, `{"state":"debug","status":"done","pct":100,"says":["a"]}`)
		},
		"markers/export": func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "operator: pxc\nmarkers: []\n") },
		"markers/import": func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, `{"added":2,"skipped":[{"func":"x.y","why":"this release has no function of this name"}],"warnings":[],"markers":[]}`)
		},
		"ws": k.ws,
	}
	srv := httptest.NewUnstartedServer(a.ctlSocketHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/system/docker/check" {
			writeJSON(w, 200, dockerHealth{Up: true})
			return
		}
		p := strings.TrimPrefix(r.URL.Path, "/api/opdebug/")
		if r.Method == "POST" {
			b, _ := io.ReadAll(r.Body)
			k.told("POST " + p + " " + string(b))
			r.Body = io.NopCloser(strings.NewReader(string(b)))
		}
		if h := answers[p]; h != nil && p != r.URL.Path && !k.real {
			h(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})))
	l, err := listenCtlSocket(dir)
	if err != nil {
		t.Fatal(err)
	}
	srv.Listener.Close()
	srv.Listener = l
	srv.Start()
	t.Cleanup(srv.CloseClientConnections)
	return k
}

func TestOpdCLIWatch(t *testing.T) {
	k := cliOpdService(t)
	out, errs, code := dexCLIRun(t, "", cliOperator, "ls")
	dexCLIWant(t, "ls", out, "od-pxc", "watch, trace, step", "cnpg", "no debug build")
	if out, _, _ = dexCLIRun(t, "", cliOperator, "ls", "od-pxc"); strings.Contains(out, "cnpg") || code != 0 {
		t.Errorf("one stack: %d %s %s", code, out, errs)
	}
	out, errs, code = dexCLIRun(t, "", cliOperator, "passes", "od-pxc", "--class", "changes", "--object", "default/odpxc")
	if code != 0 || !strings.Contains(k.said(), "class=changes&n=50&object=default%2Fodpxc") {
		t.Errorf("passes: %d %s\n%s", code, errs, k.said())
	}
	dexCLIWant(t, "passes", out, "WHEN", "Updated StatefulSet odpxc-pxc", "ConfigMap odpxc-pxc changed", "412 ms", "p2", "dial tcp: i/o timeout (4 times)")
	out, _, _ = dexCLIRun(t, "", cliOperator, "passes", "od-pxc", "--json")
	var d opdCLIPasses
	if json.Unmarshal([]byte(out), &d) != nil || len(d.Passes) != 2 {
		t.Error("json:", out)
	}
}

func TestOpdCLITrace(t *testing.T) {
	k := cliOpdService(t)
	out, errs, code := dexCLIRun(t, "", cliOperator, "trace", "od-pxc", "odpxc-1", "--until", "change", "--groups", "api,db", "--keep", "--full")
	if code != 0 || strings.Count(out, "default/odpxc  ") != 2 || strings.Contains(out, "p3") {
		t.Errorf("trace: %d %s\n%s", code, errs, out)
	}
	dexCLIWant(t, "trace", out, "No change", "Updated StatefulSet odpxc-pxc", "Update StatefulSet default/odpxc-pxc", "+ percona.com/configuration-hash: bb22")
	dexCLIWant(t, "trace, on the side", errs, "Tracing the operator of od-pxc · odpxc-1", "paused the operator for 3.1 ms")
	want := []string{`groups {"groups":{"api":true,"db":true,"exec":false,"reads":false,"step":false}}`, `level {"level":"trace"}`, `POST pass/keep`,
		`groups {"groups":{"api":true,"reads":false}}`, `level {"level":"watch"}`}
	said, from := k.said(), 0
	for _, w := range want { // in this order
		i := strings.Index(said[from:], w)
		if i < 0 {
			t.Fatalf("no %q after the ones before it in\n%s", w, said)
		}
		from += i
	}
	opdKeepNoSecret(t, "the trace", out)

	out, _, code = dexCLIRun(t, "", cliOperator, "trace", "od-pxc", "--until", "n=3", "--json")
	if l := strings.Split(strings.TrimSpace(out), "\n"); code != 0 || len(l) != 3 || !json.Valid([]byte(l[2])) {
		t.Errorf("n=3: %d\n%s", code, out)
	}
	if _, errs, code = dexCLIRun(t, "", cliOperator, "trace", "od-pxc", "--until", "error", "--for", "100ms"); code != 3 || !strings.Contains(errs, "no pass failed in 100 ms") {
		t.Errorf("not reached: %d %s", code, errs)
	}

	// Somebody else drives; a release build; a stopped operator.
	base := k.state
	with := func(kv map[string]any) {
		k.mu.Lock()
		defer k.mu.Unlock()
		k.state = map[string]any{}
		for a, b := range base {
			k.state[a] = b
		}
		for a, b := range kv {
			k.state[a] = b
		}
		k.calls = nil
	}
	two := []any{map[string]any{"id": "v1", "name": "ana"}, map[string]any{"id": "v2", "name": "dbcanvas operator", "you": true}}
	with(map[string]any{"viewers": two, "status": "running", "level": "step"}) // ana's session
	if _, errs, code = dexCLIRun(t, "", cliOperator, "trace", "od-pxc"); code != 1 || !strings.Contains(errs, "ana is driving") || strings.Contains(k.said(), "level") {
		t.Errorf("driven by another: %d %s %s", code, errs, k.said())
	}
	k.mu.Lock()
	k.calls = nil
	k.mu.Unlock()
	if _, _, code = dexCLIRun(t, "", cliOperator, "trace", "od-pxc", "--take", "--until", "n=1"); code != 0 || !strings.HasPrefix(k.said(), "take") ||
		!strings.Contains(k.said(), `level {"level":"step"}`) || strings.Contains(k.said(), `"watch"`) {
		t.Errorf("taken over: %d %s", code, k.said())
	}
	with(map[string]any{"canStep": false})
	if _, errs, code = dexCLIRun(t, "", cliOperator, "trace", "od-pxc"); code != 1 || !strings.Contains(errs, "dbcanvas operator make") {
		t.Errorf("a release build: %d %s", code, errs)
	}
	with(map[string]any{"status": "stopped"})
	if _, errs, code = dexCLIRun(t, "", cliOperator, "trace", "od-pxc"); code != 1 || !strings.Contains(errs, "is stopped in the debugger") {
		t.Errorf("stopped: %d %s", code, errs)
	}
}

func TestOpdCLIRecipes(t *testing.T) {
	k := cliOpdService(t)
	out, _, _ := dexCLIRun(t, "", cliOperator, "recipes", "od-pxc")
	dexCLIWant(t, "recipes", out, "why-restart", "changes max_connections", "only looks", "not now: needs 1.21")
	if _, errs, code := dexCLIRun(t, "n\n", cliOperator, "run", "od-pxc", "why-restart"); code != 1 || !strings.Contains(errs, "nothing was changed") || strings.Contains(k.said(), "recipes/run") {
		t.Errorf("no: %d %s", code, errs)
	}
	k.state["markers"] = []opdMarker{{ID: "fn:a", Group: "recipe:why-restart"}, {ID: "fn:mine"}}
	out, errs, code := dexCLIRun(t, "y\n", cliOperator, "run", "od-pxc", "why-restart", "--set", "value=500", "--until", "change")
	if code != 0 || !strings.Contains(k.said(), `"args":{"value":"500"},"id":"why-restart"`) || !strings.Contains(k.said(), `unmark {"ids":["fn:a"]}`) {
		t.Errorf("run: %d %s\n%s", code, errs, k.said())
	}
	dexCLIWant(t, "run", out, "Updated StatefulSet", "It restarted them for a configuration change.", "- the diff names configuration-hash (pass p2)")
	dexCLIWant(t, "run, what it asked", k.said(), "verdict why-restart since 1000")
	dexCLIWant(t, "run, on the side", errs, "Why did the operator restart my pods?", "one write whose diff names the field", "no write at all")

	k.calls, k.passes = nil, nil
	out, _, code = dexCLIRun(t, "", cliOperator, "run", "od-pxc", "stuck", "--for", "50ms")
	if code != 0 || strings.Contains(k.said(), "level") || !strings.Contains(out, "waited 41 s") {
		t.Errorf("watch and snapshot: %d %s\n%s", code, k.said(), out)
	}

	// A recipe that stops: the stop is read and kept, and the operator runs on at once.
	k.calls, k.stop = nil, opdMaskStop(opdKeepStopOf(4, time.Now().UnixMilli(), 0))
	out, _, code = dexCLIRun(t, "", cliOperator, "run", "od-pxc", "backup", "--for", "200ms")
	if code != 0 || !strings.Contains(out, "stop 4 in pxc.(*ReconcilePerconaXtraDBCluster).deploy") || !strings.Contains(out, "size = 3") ||
		!strings.Contains(k.said(), `stopKeep {"n":4,"on":true}`+"\ncontinue") {
		t.Errorf("step: %d %s\n%s", code, k.said(), out)
	}
	for args, want := range map[string]string{"run od-pxc nope": "why-restart, stuck", "run od-pxc later": "needs 1.21"} {
		if _, errs, code := dexCLIRun(t, "", cliOperator, strings.Fields(args)...); code != 1 || !strings.Contains(errs, want) {
			t.Errorf("%s: %d %s", args, code, errs)
		}
	}
}

func TestOpdCLIDo(t *testing.T) {
	k := cliOpdService(t)
	out, _, _ := dexCLIRun(t, "", cliOperator, "do", "od-pxc")
	dexCLIWant(t, "do", out, "size (now 3)", "scales the database", "force")
	out, _, code := dexCLIRun(t, "", cliOperator, "do", "od-pxc", "size", "--set", "size=5", "--dry-run")
	if code != 0 || !strings.Contains(out, "  kubectl patch pxc odpxc") || strings.Contains(k.said(), "do/run") {
		t.Errorf("dry run: %d %s", code, out)
	}
	if _, errs, code := dexCLIRun(t, "", cliOperator, "do", "od-pxc", "size", "--set", "size=5"); code != 1 || !strings.Contains(errs, "nothing was changed") {
		t.Errorf("no answer is a no: %d %s", code, errs)
	}
	if out, _, code = dexCLIRun(t, "", cliOperator, "do", "od-pxc", "odpxc-1", "size", "--set", "size=5", "--yes"); code != 0 || !strings.Contains(out, "The size is 5.") ||
		!strings.Contains(k.said(), `POST do/run {"action":"size","args":{"size":"5"},"src":"`+k.src+`"}`) {
		t.Errorf("yes: %d %s\n%s", code, out, k.said())
	}
	if _, errs, code := dexCLIRun(t, "", cliOperator, "do", "od-pxc", "size", "--set", "nodes=5"); code == 0 || !strings.Contains(errs, "it takes: size") {
		t.Error(code, errs)
	}
	if out, errs, code := dexCLIRun(t, "", cliOperator, "make", "od-pxc", "--yes"); code != 0 || !strings.Contains(errs, "15 %  Build it with debug information") || !strings.Contains(out, "runs under the debugger") {
		t.Errorf("make: %d %s %s", code, out, errs)
	}
	if out, _, code := dexCLIRun(t, "y\n", cliOperator, "unmake", "od-pxc"); code != 0 || !strings.Contains(out, "release build again") {
		t.Errorf("unmake: %d %s", code, out)
	}
}

func TestOpdCLIOut(t *testing.T) {
	k := cliOpdService(t)
	file := filepath.Join(t.TempDir(), "r.md")
	if _, errs, code := dexCLIRun(t, "", cliOperator, "report", "od-pxc", "--pass", "p2", "-o", file); code != 0 {
		t.Fatal(code, errs)
	}
	b, _ := os.ReadFile(file)
	dexCLIWant(t, "report", string(b), "# One pass of pxc-controller over default/odpxc")
	if out, _, code := dexCLIRun(t, "", cliOperator, "report", "od-pxc"); code != 0 || !strings.Contains(out, "# Operator debugger session") {
		t.Error("session:", code, out)
	}
	if out, _, code := dexCLIRun(t, "", cliOperator, "snapshot", "od-pxc"); code != 0 || !strings.Contains(out, "MySQL on odpxc-pxc-0") || !strings.Contains(out, "41 s") {
		t.Error("snapshot:", code, out)
	}
	if out, _, _ := dexCLIRun(t, "", cliOperator, "markers", "od-pxc"); out != "operator: pxc\nmarkers: []\n" {
		t.Error("markers:", out)
	}
	if out, _, code := dexCLIRun(t, "markers: []", cliOperator, "markers", "od-pxc", "--import", "-"); code != 0 || !strings.Contains(out, "2 markers added") || !strings.Contains(k.said(), `"yaml":"markers: []"`) {
		t.Error("import:", code, out)
	}
	for _, args := range []string{"", "nope", "passes", "passes a b c", "passes a --class odd", "trace a --until soon", "trace a --until n=0", "trace a --for -1s", "trace a --groups odd", "snapshot",
		"run a", "run a b c d", "run a r --set x", "do", "do a b c d", "do a b c --list", "report a --pass x --stop 1", "markers a -o x --import y", "ls a b"} {
		var usage errUsage
		if err := cliOperator(strings.Fields(args)); !errors.As(err, &usage) {
			t.Errorf("operator %s: %v", args, err)
		}
	}
}

// The commands against the App itself, its routes, its session and a real Delve; only the operator is
// a small one.
func TestOpdCLILive(t *testing.T) {
	addr, _ := opdToyRun(t)
	k := cliOpdService(t)
	k.real = true
	ctx := context.Background()
	src, _, err := k.a.k8sSourceOf(ctx, k.src)
	if err != nil {
		t.Fatal(err)
	}
	s := k.a.opdPeek(src)
	opdToyIs(s, addr)
	t.Cleanup(func() {
		opdToyEnd(s)
		k.a.k8sForgetStack(src.StackID)
	})
	run := func(want int, args ...string) (string, string) {
		t.Helper()
		out, errs, code := dexCLIRun(t, "", cliOperator, args...)
		if code != want {
			t.Fatalf("%v: exit %d, not %d: %s\n%s", args, code, want, errs, out)
		}
		return out, errs
	}
	out, _ := run(0, "ls")
	dexCLIWant(t, "ls", out, "od-pxc", "1.20.0", "watch, trace, step")
	run(0, "passes", "od-pxc")

	out, errs := run(0, "trace", "od-pxc", "--until", "n=3", "--for", "20s", "--keep")
	if strings.Count(out, "default/one")+strings.Count(out, "default/two") < 3 {
		t.Errorf("three passes:\n%s", out)
	}
	dexCLIWant(t, "trace, on the side", errs, "paused the operator for")
	if st := s.state(); st.Level != "watch" || st.Status == opdRunning {
		t.Errorf("after the trace it is %s at %s", st.Status, st.Level)
	}
	out, _ = run(0, "passes", "od-pxc", "--json", "--all")
	dexCLIWant(t, "passes", out, `"traced"`, `"default/one"`)

	out, _ = run(0, "snapshot", "od-pxc", "--keep")
	dexCLIWant(t, "snapshot", out, "goroutines, paused for", "Snapshot s")
	out, _ = run(0, "report", "od-pxc")
	dexCLIWant(t, "report", out, "od-pxc", "Snapshot")

	f := filepath.Join(t.TempDir(), "m.yaml")
	if err := os.WriteFile(f, []byte("kind: OperatorMarkers\noperator: pxc\nmarkers:\n- kind: stop\n  func: ctl.(*R).deploy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(0, "markers", "od-pxc", "--import", f)
	out, _ = run(0, "markers", "od-pxc")
	dexCLIWant(t, "markers", out, "ctl.(*R).deploy")
	run(0, "recipes", "od-pxc")

	// Stopped on the page by somebody: a script does not start, and does not touch it.
	id, _ := s.join("bob", "bob")
	defer s.leave(id)
	if err := s.setLevel(ctx, "step", "bob"); err != nil {
		t.Fatal(err)
	}
	opdUntil(t, s, "the stop", isStopped)
	_, errs = run(1, "trace", "od-pxc")
	dexCLIWant(t, "trace while stopped", errs, "stopped")
	_, errs = run(1, "snapshot", "od-pxc")
	dexCLIWant(t, "snapshot while stopped", errs, "bob has stopped the operator")
	if st := s.state(); st.Status != opdStopped {
		t.Errorf("it is %s", st.Status)
	}
}
